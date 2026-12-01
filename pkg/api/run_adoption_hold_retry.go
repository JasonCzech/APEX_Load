package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// runAdoptionHoldRetry is a Phase A hold whose first write failed, retried in
// the background (startRunAdoptionHoldRetry). There is at most one per run.
// While it is registered under a term this process still holds:
//   - later Phase A passes of that term skip the run (adoptOrphanedRuns): the
//     pass that deferred it offered it to no generator, so its generators may
//     already be fenced, and only the hold, resolved by the settle loop or an
//     attestation, can end it safely;
//   - an operator stop or CI abort of the run writes the hold at once, as a
//     stopping run (stopRunWithPendingHoldLocked); when that write fails the
//     caller gets a retryable error and the stop is also left on the retry.
//
// It writes only under its own term's fence, and only while the run still has
// no runtime, no adoption pending and no hold.
type runAdoptionHoldRetry struct {
	test     *ManagedTest
	term     executionLeaseTerm
	cause    error
	stopping bool
	reason   string
	// stopRequested, stopReason (a CI abort reason, or empty for an operator
	// stop) and actor (who stopped it) are set by stopRunWithPendingHoldLocked
	// before it writes; guarded by runAdoptionHoldMu.
	stopRequested bool
	stopReason    string
	actor         testCreationActor
	wake          chan struct{}
}

// detailLocked is the hold reason to write; the caller holds
// runAdoptionHoldMu.
func (r *runAdoptionHoldRetry) detailLocked() string {
	if r.stopRequested {
		return runAdoptionHoldStopDetail(r.reason, r.stopReason, r.cause)
	}
	return keyMismatchHoldReason(r.stopping, r.reason, r.cause)
}

// runAdoptionHoldStopDetail is the hold reason of a run stopped while its hold
// was pending, decided as the ordinary stop path decides it: an operator stop
// keeps the run's own reason (a run already stopping keeps its decided
// outcome, a fail-closed FAILED included; a running run becomes an operator
// stop, ABORTED), and a CI abort records "ci abort reason: <reason>". A
// FAILED outcome a successor already decided (the reason is in pending-proof
// or interrupted-hold form, as holdUnboundRunAdoption registers a failed
// adoption's hold) survives a CI abort as it survives an operator stop: the
// run's reason is kept and the CI reason follows it as extra detail, so an
// adoption failure is not reported to CI as an abort. A reason not yet
// decided (a fail-closed stopping reason the deferred hold registers as the
// run recorded it) is replaced by the CI abort's, as the ordinary stop path
// replaces it.
func runAdoptionHoldStopDetail(reason, abortReason string, cause error) string {
	if abortReason == "" {
		return keyMismatchHoldReason(true, reason, cause)
	}
	ciReason := "ci abort reason: " + abortReason
	decided := hasInterruptedDistributedStopReason(reason) || strings.Contains(reason, strings.TrimSpace(adoptedRunPendingFailedProofPrefix))
	if outcome, _ := interruptedRunDecidedOutcome("STOPPING", reason); decided && outcome == "FAILED" {
		ciDetail := boundedtext.TruncateUTF8(scrub.Value(ciReason, scrub.Policy{}), maxAdoptedRunStopErrorBytes)
		kept := keyMismatchHoldReason(true, reason, cause)
		if strings.Contains(kept, strings.TrimSpace(adoptedRunPendingFailedProofPrefix)) {
			return kept + "; " + ciDetail
		}
		// A held row with no recorded outcome (it ends FAILED on every path):
		// the outcome is written out, so the CI reason that now follows
		// cannot be read as the run's own.
		if kept == "" {
			return adoptedRunPendingFailedProofPrefix + ciDetail
		}
		return adoptedRunPendingFailedProofPrefix + kept + "; " + ciDetail
	}
	return keyMismatchHoldReason(true, ciReason, cause)
}

// startRunAdoptionHoldRetry registers a hold retry for test under term unless
// one is registered for the same run object and term, replacing a retry of
// another term or object (which then ends). Shutdown waits for it
// (waitRunAdoptionHoldRetries).
func (tr *TestRunner) startRunAdoptionHoldRetry(test *ManagedTest, term executionLeaseTerm, cause error, stopping bool, reason string) {
	tr.runAdoptionHoldMu.Lock()
	defer tr.runAdoptionHoldMu.Unlock()
	if tr.runAdoptionHoldStopped {
		return
	}
	if existing := tr.runAdoptionHolds[test.ID]; existing != nil && existing.test == test && existing.term == term {
		return
	}
	entry := &runAdoptionHoldRetry{test: test, term: term, cause: cause, stopping: stopping, reason: reason, wake: make(chan struct{}, 1)}
	if tr.runAdoptionHolds == nil {
		tr.runAdoptionHolds = make(map[string]*runAdoptionHoldRetry)
	}
	tr.runAdoptionHolds[test.ID] = entry
	if tr.runAdoptionHoldStop == nil {
		tr.runAdoptionHoldStop = make(chan struct{})
	}
	stop := tr.runAdoptionHoldStop
	tr.runAdoptionHoldWG.Add(1)
	go tr.retryRunAdoptionHold(entry, stop)
}

// retryRunAdoptionHold writes entry's hold, backing off from
// executionPlanRetryInitialDelay up to runAdoptionHoldRetryMaxDelay (at once
// after a stop request), until it is written or no longer wanted, the retry
// is replaced, its term is no longer this process's, or the runner shuts down.
func (tr *TestRunner) retryRunAdoptionHold(entry *runAdoptionHoldRetry, stop <-chan struct{}) {
	defer tr.runAdoptionHoldWG.Done()
	defer tr.forgetRunAdoptionHold(entry)
	defer func() {
		tr.runAdoptionHoldMu.Lock()
		stopped := entry.stopRequested
		tr.runAdoptionHoldMu.Unlock()
		tr.mu.RLock()
		held := interruptedDistributedRunLocked(entry.test) || isTerminalTestStatus(entry.test.Status)
		tr.mu.RUnlock()
		if stopped && !held {
			// The caller was told to retry; a later stop takes the
			// ordinary path, or the next term holds the run.
			slog.Warn("a run's interrupted hold retry ended with a stop request it could not write", "test_id", entry.test.ID)
		}
	}()
	delay := executionPlanRetryInitialDelay
	for {
		timer := time.NewTimer(delay)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-entry.wake:
			timer.Stop()
		case <-timer.C:
		}
		delay = min(2*delay, runAdoptionHoldRetryMaxDelay)
		if !tr.runAdoptionHoldRegistered(entry) || !tr.executionLeaseTermLocallyCurrent(entry.term) {
			return
		}
		tr.runAdoptionHoldMu.Lock()
		stopped := entry.stopRequested
		tr.runAdoptionHoldMu.Unlock()
		var err error
		if stopped {
			tr.mu.Lock()
			err = tr.writeRunAdoptionStopHoldLocked(entry)
			held := err == nil && interruptedDistributedRunLocked(entry.test)
			tr.mu.Unlock()
			if held {
				tr.notifyInterruptedRunHeld()
			}
		} else {
			// The detail is read under tr.mu: a stop recorded meanwhile is
			// written by the stop's own path (with its actor) instead.
			err = tr.holdInterruptedDistributedRunUnder(entry.test, func() (string, bool) {
				tr.runAdoptionHoldMu.Lock()
				defer tr.runAdoptionHoldMu.Unlock()
				return entry.detailLocked(), !entry.stopRequested
			}, &entry.term, runAdoptionHoldWantedLocked)
			if errors.Is(err, errInterruptedHoldDeferred) {
				delay = executionPlanRetryInitialDelay
				continue
			}
		}
		if err == nil {
			return
		}
		slog.Warn("could not record a run's interrupted hold; retrying", "test_id", entry.test.ID, "error", err, "retry_in", delay)
	}
}

// runAdoptionHoldWantedLocked reports whether a Phase A hold is still wanted
// for test: it has no runtime, no adoption pending, and no hold. The caller
// holds tr.mu.
func runAdoptionHoldWantedLocked(test *ManagedTest) bool {
	return test.executionCtx == nil && test.adoptedResume == nil && !interruptedDistributedRunLocked(test)
}

func (tr *TestRunner) runAdoptionHoldRegistered(entry *runAdoptionHoldRetry) bool {
	tr.runAdoptionHoldMu.Lock()
	defer tr.runAdoptionHoldMu.Unlock()
	return tr.runAdoptionHolds[entry.test.ID] == entry
}

func (tr *TestRunner) forgetRunAdoptionHold(entry *runAdoptionHoldRetry) {
	tr.runAdoptionHoldMu.Lock()
	defer tr.runAdoptionHoldMu.Unlock()
	if tr.runAdoptionHolds[entry.test.ID] == entry {
		delete(tr.runAdoptionHolds, entry.test.ID)
	}
}

// runAdoptionHoldPending reports a hold retry registered for test under a
// term this process still holds. The caller must not hold tr.mu.
func (tr *TestRunner) runAdoptionHoldPending(test *ManagedTest) bool {
	tr.runAdoptionHoldMu.Lock()
	entry := tr.runAdoptionHolds[test.ID]
	tr.runAdoptionHoldMu.Unlock()
	return entry != nil && entry.test == test && tr.executionLeaseTermLocallyCurrent(entry.term)
}

// errRunAdoptionHoldStopRetry answers a stop of a run whose interrupted hold
// is pending when the stopping hold could not be written: the caller retries
// (HTTP 503 with Retry-After).
var errRunAdoptionHoldStopRetry = errors.New("the run's interrupted hold could not be recorded yet; retry the stop")

// stopRunWithPendingHoldLocked stops test, whose Phase A hold is still being
// written by a retry, by writing that hold now as a stopping run under the
// retry's term fence, with the stopped-by actor in the same write; the
// classifier ends it ABORTED (or keeps a decided FAILED) once its generators
// confirm they stopped. It reports whether it handled the stop: it does not
// when no retry of this term is pending for the run, the hold is no longer
// wanted, or the retries are shut down, and the ordinary stop path runs. A
// write that fails returns errRunAdoptionHoldStopRetry and leaves the stop on
// the retry. The caller holds tr.mu; held reports a hold written now.
func (tr *TestRunner) stopRunWithPendingHoldLocked(test *ManagedTest, abortReason string, actor testCreationActor) (handled, held bool, err error) {
	tr.runAdoptionHoldMu.Lock()
	entry := tr.runAdoptionHolds[test.ID]
	stopped := tr.runAdoptionHoldStopped
	tr.runAdoptionHoldMu.Unlock()
	if entry == nil || entry.test != test || stopped || !runAdoptionHoldWantedLocked(test) || !tr.executionLeaseTermLocallyCurrent(entry.term) {
		return false, false, nil
	}
	// Recorded before the write: a retry that writes meanwhile (it waits for
	// tr.mu) writes the stop, never the hold without it.
	tr.runAdoptionHoldMu.Lock()
	entry.stopRequested, entry.stopReason, entry.actor = true, abortReason, actor
	tr.runAdoptionHoldMu.Unlock()
	writeErr := tr.writeRunAdoptionStopHoldLocked(entry)
	select {
	case entry.wake <- struct{}{}:
	default:
	}
	if writeErr != nil {
		return true, false, fmt.Errorf("%w: %w", errRunAdoptionHoldStopRetry, writeErr)
	}
	return true, interruptedDistributedRunLocked(test), nil
}

// writeRunAdoptionStopHoldLocked writes entry's run held as a stopping run,
// with its stop's actor, in one record write under the hold's term fence, as
// long as the hold is still wanted. The caller holds tr.mu.
func (tr *TestRunner) writeRunAdoptionStopHoldLocked(entry *runAdoptionHoldRetry) error {
	test := entry.test
	if tr.tests[test.ID] != test || !runAdoptionStatus(test.Status) || !runAdoptionHoldWantedLocked(test) {
		return nil
	}
	if err := tr.claimTestExecutionFenceWithTerm(test, entry.term); err != nil {
		return err
	}
	tr.runAdoptionHoldMu.Lock()
	detail, actor := entry.detailLocked(), entry.actor
	tr.runAdoptionHoldMu.Unlock()
	previousStatus, previousError := test.Status, test.Error
	actorSnapshot, actorChanged := applyTestStoppedByActor(test, actor)
	test.Status, test.Error = "STOPPING", interruptedDistributedHoldMessage(detail)
	if err := tr.saveManagedTestRecord(test); err != nil {
		test.Status, test.Error = previousStatus, previousError
		if actorChanged {
			restoreTestStoppedByActor(test, actorSnapshot)
		}
		return err
	}
	return nil
}

// stopRunAdoptionHoldRetries ends every hold retry; none starts afterwards.
func (tr *TestRunner) stopRunAdoptionHoldRetries() {
	tr.runAdoptionHoldMu.Lock()
	defer tr.runAdoptionHoldMu.Unlock()
	if tr.runAdoptionHoldStopped {
		return
	}
	tr.runAdoptionHoldStopped = true
	if tr.runAdoptionHoldStop != nil {
		close(tr.runAdoptionHoldStop)
	}
}

// waitRunAdoptionHoldRetries waits, bounded by ctx, for the hold retries to
// end (stopRunAdoptionHoldRetries ends them).
func (tr *TestRunner) waitRunAdoptionHoldRetries(ctx context.Context) error {
	if tr == nil {
		return nil
	}
	done := make(chan struct{})
	go func() {
		tr.runAdoptionHoldWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
