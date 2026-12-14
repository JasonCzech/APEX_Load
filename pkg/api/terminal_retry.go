package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// archiveFinalizeRetryMaxDelay caps the backoff of a run's archive
// publication retry. Publication fails for as long as the object store is
// unreachable; a one-second ceiling turned each such run into a steady upload
// attempt, warning and database write every second (local certification test
// T21: 243 attempts in a five-minute outage). The archive finalization outbox
// sweep (archiveFinalizationRetryInterval) is the durable backstop.
const archiveFinalizeRetryMaxDelay = 30 * time.Second

// terminalRetryMaxDelay is the backoff ceiling for one kind of terminal
// transition. State transitions keep the short execution-plan ceiling: the run's
// visible outcome waits on them.
func terminalRetryMaxDelay(transition string) time.Duration {
	if transition == "archive_finalize" {
		return archiveFinalizeRetryMaxDelay
	}
	return executionPlanRetryMaxDelay
}

// enqueueTerminalRetry keeps a single reconciliation worker per test. The
// operation must be idempotent and re-check current in-memory state before
// applying side effects; completeTestRun, failTestBeforeRun, and the scheduled
// pre-launch failure transition all satisfy that contract. Workers run only on
// the execution leader and stop after shutdown admission closes.
func (tr *TestRunner) enqueueTerminalRetry(testID, transition string, operation func() error) {
	tr.enqueueTerminalRetryForTerms(testID, transition, operation, nil)
}

// enqueueTermFencedRetry is like enqueueTerminalRetry, additionally binding the
// background worker to the originating execution lease term when durable fencing is active.
func (tr *TestRunner) enqueueTermFencedRetry(testID, transition string, operation func() error) {
	leaseTerms, ok := tr.optionalCurrentLeaseTerms()
	if !ok {
		return
	}
	tr.enqueueTerminalRetryForTerms(testID, transition, operation, leaseTerms)
}

func (tr *TestRunner) enqueueTerminalRetryForTerms(testID, transition string, operation func() error, leaseTerms []executionLeaseTerm) {
	tr.enqueueTerminalRetryForTermsWithOnStop(testID, transition, operation, leaseTerms, nil)
}

func (tr *TestRunner) enqueueTerminalRetryForTermsWithOnStop(
	testID, transition string,
	operation func() error,
	leaseTerms []executionLeaseTerm,
	onAbortedRetry func(),
) {
	if tr == nil || testID == "" || operation == nil || !tr.executionSlotRetryAdmissibleLockFree(leaseTerms...) {
		if onAbortedRetry != nil {
			onAbortedRetry()
		}
		return
	}
	if !tr.beginTerminalRetry(testID) {
		return
	}
	go func() {
		defer tr.endTerminalRetry(testID)
		delay := executionPlanRetryInitialDelay
		for tr.executionSlotRetryAllowed(leaseTerms...) {
			if !tr.waitExecutionSlotRetry(delay, leaseTerms...) {
				if onAbortedRetry != nil {
					onAbortedRetry()
				}
				return
			}
			if err := operation(); err == nil {
				return
			} else {
				slog.Warn("terminal transition retry failed", "test_id", testID, "transition", transition, "error", err)
				if !durableBackgroundRetryable(err) {
					if onAbortedRetry != nil {
						onAbortedRetry()
					}
					return
				}
			}
			delay = min(delay*2, terminalRetryMaxDelay(transition))
		}
		if onAbortedRetry != nil {
			onAbortedRetry()
		}
	}()
}

func shakeoutOutcomePersistRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errNotExecutionLeader) ||
		errors.Is(err, errStoredTestTransitionFenced) ||
		errors.Is(err, errStoredTestMissing) ||
		errors.Is(err, storage.ErrTestStartIdentityChanged) {
		return false
	}
	if strings.Contains(strings.ToLower(err.Error()), "no longer applies") {
		return false
	}
	// A closed connection is a write that did not land, not a verdict on the
	// outcome (SO-27). Dropping the retained outcome would leave the run in
	// SHAKEOUT holding its reservation, with nothing left to resume it, so keep
	// it: the retry loop stops at shutdown or term end, and the next placement
	// sweep or term resumes it. A closed database stays non-retryable: the
	// store closes only after the runner shuts down and never reopens, so a
	// retry could only spin until the process exits (L6).
	if errors.Is(err, sql.ErrConnDone) {
		return true
	}
	return durableBackgroundRetryable(err)
}

func durableBackgroundRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errNotExecutionLeader) && !errors.Is(err, errStartAdmissionEvidenceStale) {
		return false
	}
	if errors.Is(err, sql.ErrConnDone) {
		return false
	}
	if errors.Is(err, errExecutionPlanRunConflict) {
		return false
	}
	message := strings.ToLower(err.Error())
	return !strings.Contains(message, "database is closed") && !strings.Contains(message, "sql: database is closed")
}

func (tr *TestRunner) beginTerminalRetry(testID string) bool {
	tr.terminalRetryMu.Lock()
	defer tr.terminalRetryMu.Unlock()
	if tr.terminalRetrying == nil {
		tr.terminalRetrying = make(map[string]struct{})
	}
	if _, exists := tr.terminalRetrying[testID]; exists {
		return false
	}
	tr.terminalRetrying[testID] = struct{}{}
	return true
}

func (tr *TestRunner) endTerminalRetry(testID string) {
	tr.terminalRetryMu.Lock()
	delete(tr.terminalRetrying, testID)
	tr.terminalRetryMu.Unlock()
}

func (tr *TestRunner) enqueueTestCompletionRetry(test *ManagedTest, finalStatus string, endTime time.Time, finalError string, archiveRecord *storage.RunArchiveRecord) {
	tr.enqueueTestCompletionRetryWithPendingPromotion(test, finalStatus, endTime, finalError, archiveRecord, true)
}

func completionTerminalRetryKey(test *ManagedTest, leaseTerms []executionLeaseTerm) string {
	if test == nil {
		return ""
	}
	if len(leaseTerms) > 0 {
		return fmt.Sprintf("complete:%s:%p:%s:%d", test.ID, test, leaseTerms[0].ownerID, leaseTerms[0].generation)
	}
	return fmt.Sprintf("complete:%s:%p", test.ID, test)
}

func (tr *TestRunner) enqueueTestCompletionRetryWithPendingPromotion(test *ManagedTest, finalStatus string, endTime time.Time, finalError string, archiveRecord *storage.RunArchiveRecord, promotePending bool) {
	tr.enqueueTestCompletionRetryWithPendingPromotionForTerms(test, finalStatus, endTime, finalError, archiveRecord, promotePending, nil)
}

func (tr *TestRunner) enqueueTestCompletionRetryWithPendingPromotionForTerms(test *ManagedTest, finalStatus string, endTime time.Time, finalError string, archiveRecord *storage.RunArchiveRecord, promotePending bool, leaseTerms []executionLeaseTerm) {
	if test == nil {
		return
	}
	cleanup := func() {
		if tr == nil {
			return
		}
		tr.mu.Lock()
		if cur := tr.tests[test.ID]; cur == test && !isTerminalTestStatus(cur.Status) {
			releasePassiveOperationTokenLocked(cur)
			releasePassiveExecutionFenceLocked(cur)
			if cur.StartedAt == nil {
				cur.executionFence = ""
				cur.executionGeneration = 0
			}
		}
		tr.mu.Unlock()
	}
	if tr == nil {
		return
	}
	if len(leaseTerms) == 0 {
		terms, ok := tr.optionalCurrentLeaseTerms()
		if !ok {
			cleanup()
			return
		}
		leaseTerms = terms
	}
	retryKey := completionTerminalRetryKey(test, leaseTerms)
	tr.enqueueTerminalRetryForTermsWithOnStop(retryKey, finalStatus, func() error {
		return tr.completeTestRunWithPendingPromotion(test, finalStatus, endTime, finalError, archiveRecord, promotePending)
	}, leaseTerms, cleanup)
}

func preRunFailureTerminalRetryKey(test *ManagedTest, leaseTerms []executionLeaseTerm) string {
	if test == nil {
		return ""
	}
	if len(leaseTerms) > 0 {
		return fmt.Sprintf("pre-run-fail:%s:%p:%s:%d", test.ID, test, leaseTerms[0].ownerID, leaseTerms[0].generation)
	}
	return fmt.Sprintf("pre-run-fail:%s:%p", test.ID, test)
}

func (tr *TestRunner) enqueuePreRunFailureRetryForTerms(test *ManagedTest, message string, leaseTerms []executionLeaseTerm) {
	if test == nil {
		return
	}
	cleanup := func() {
		if tr == nil {
			return
		}
		tr.mu.Lock()
		if cur := tr.tests[test.ID]; cur == test && !isTerminalTestStatus(cur.Status) {
			if cur.cancel != nil {
				cur.cancel()
				cur.cancel = nil
			}
			cur.executionCtx = nil
			releasePassiveOperationTokenLocked(cur)
			releasePassiveExecutionFenceLocked(cur)
			if cur.StartedAt == nil {
				cur.executionFence = ""
				cur.executionGeneration = 0
			}
		}
		tr.mu.Unlock()
	}
	if tr == nil {
		return
	}
	if len(leaseTerms) == 0 {
		terms, ok := tr.optionalCurrentLeaseTerms()
		if !ok {
			cleanup()
			return
		}
		leaseTerms = terms
	}
	retryKey := preRunFailureTerminalRetryKey(test, leaseTerms)
	tr.enqueueTerminalRetryForTermsWithOnStop(retryKey, "FAILED before run", func() error {
		return tr.failTestBeforeRun(test, message)
	}, leaseTerms, cleanup)
}

func (tr *TestRunner) enqueueRunArchiveRecordRetry(test *ManagedTest, archiveRecord *storage.RunArchiveRecord) {
	tr.enqueueRunArchiveFinalizationRetry(test, archiveRecord, false)
}

func (tr *TestRunner) enqueueRunArchiveFinalizationRetry(test *ManagedTest, archiveRecord *storage.RunArchiveRecord, persistArtifacts bool) {
	if tr == nil || test == nil || archiveRecord == nil {
		return
	}
	record := *archiveRecord
	tr.enqueueTerminalRetry("archive:"+test.ID, "archive_finalize", func() error {
		unlockArchiveCommit := tr.lockArchiveCommitFence(test.ID)
		defer unlockArchiveCommit()

		tr.mu.RLock()
		current := tr.tests[test.ID]
		if current == nil || current != test {
			tr.mu.RUnlock()
			return nil
		}
		terminal := isTerminalTestStatus(current.Status)
		tr.mu.RUnlock()
		if !terminal {
			return fmt.Errorf("test %s is not durably terminal yet", test.ID)
		}
		publishCtx, cancel := context.WithTimeout(context.Background(), archiveFinalizationAttemptTimeout)
		defer cancel()
		return tr.finalizeRunArchiveDurablyUnderFence(publishCtx, test, &record, persistArtifacts)
	})
}

func (tr *TestRunner) optionalCurrentLeaseTerms() ([]executionLeaseTerm, bool) {
	if tr == nil {
		return nil, false
	}
	if !tr.durableExecutionFence {
		return nil, true
	}
	term, err := tr.captureExecutionLeaseTerm()
	if err != nil || !term.valid() {
		return nil, false
	}
	return []executionLeaseTerm{term}, true
}

// executionSlotRetryAdmissibleLockFree checks leadership, optional lease-term
// validity, and beginShutdown() without acquiring tr.mu so callers already
// holding tr.mu.Lock() can enqueue background retries safely.
func (tr *TestRunner) executionSlotRetryAdmissibleLockFree(leaseTerms ...executionLeaseTerm) bool {
	if tr == nil || !tr.holdsExecutionLeadership() {
		return false
	}
	if len(leaseTerms) > 0 && tr.executionLeaseTermEnded(leaseTerms[0]) {
		return false
	}
	select {
	case <-tr.shutdownDone():
		return false
	default:
		return true
	}
}

// executionSlotRetryAllowed reports whether a background retry owned by the
// runner's current execution slot may continue (unlike executionPlanRetryAllowed,
// it allows worker slots 1..N holding their own lease in addition to slot 0).
func (tr *TestRunner) executionSlotRetryAllowed(leaseTerms ...executionLeaseTerm) bool {
	if !tr.executionSlotRetryAdmissibleLockFree(leaseTerms...) {
		return false
	}
	tr.mu.RLock()
	shuttingDown := tr.shuttingDown
	tr.mu.RUnlock()
	return !shuttingDown
}

func (tr *TestRunner) waitExecutionSlotRetry(delay time.Duration, leaseTerms ...executionLeaseTerm) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-tr.shutdownDone():
		return false
	}
	return tr.executionSlotRetryAllowed(leaseTerms...)
}
