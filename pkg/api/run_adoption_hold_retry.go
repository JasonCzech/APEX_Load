package api

import (
	"context"
	"log/slog"
	"time"
)

// runAdoptionHoldRetry is a Phase A hold whose first write failed, retried in
// the background (startRunAdoptionHoldRetry). There is at most one per run.
// While it is registered under a term this process still holds:
//   - later Phase A passes of that term skip the run (adoptOrphanedRuns): the
//     pass that deferred it offered it to no generator, so its generators may
//     already be fenced, and only the hold, resolved by the settle loop or an
//     attestation, can end it safely;
//   - an operator stop or CI abort of the run is recorded on the retry
//     (requestRunAdoptionHoldStop), so the hold ends it ABORTED.
//
// It writes only under its own term's fence, and only while the run still has
// no runtime, no adoption pending and no hold.
type runAdoptionHoldRetry struct {
	test     *ManagedTest
	term     executionLeaseTerm
	cause    error
	stopping bool
	reason   string
	// stopRequested and stopReason (a CI abort reason, or empty for an
	// operator stop) are set by requestRunAdoptionHoldStop; guarded by
	// runAdoptionHoldMu.
	stopRequested bool
	stopReason    string
	wake          chan struct{}
}

// detailLocked is the hold reason to write; the caller holds
// runAdoptionHoldMu.
func (r *runAdoptionHoldRetry) detailLocked() string {
	if r.stopRequested {
		return keyMismatchHoldReason(true, r.stopReason, r.cause)
	}
	return keyMismatchHoldReason(r.stopping, r.reason, r.cause)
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
		detail := entry.detailLocked()
		tr.runAdoptionHoldMu.Unlock()
		err := tr.holdInterruptedDistributedRunUnder(entry.test, detail, &entry.term, runAdoptionHoldWantedLocked)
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

// requestRunAdoptionHoldStop records an operator stop (abortReason empty) or
// CI abort of test on its pending hold retry, which then writes the hold at
// once as a stopping run: the classifier ends it ABORTED once its generators
// confirm they stopped, or an administrator attests it. It reports whether a
// retry took the request.
func (tr *TestRunner) requestRunAdoptionHoldStop(test *ManagedTest, abortReason string) bool {
	tr.runAdoptionHoldMu.Lock()
	entry := tr.runAdoptionHolds[test.ID]
	if entry == nil || entry.test != test {
		tr.runAdoptionHoldMu.Unlock()
		return false
	}
	entry.stopRequested, entry.stopReason = true, abortReason
	tr.runAdoptionHoldMu.Unlock()
	select {
	case entry.wake <- struct{}{}:
	default:
	}
	return true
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
