package api

import (
	"errors"
	"strings"
	"testing"
)

// A failed adoption's hold that holdUnboundRunAdoption could not write is
// retried with the reason it decided, in pending-proof form (FAILED for a
// running run). A stop recorded on that pending hold keeps a decided FAILED
// outcome whether it is an operator stop or a CI abort; the CI abort's reason
// follows as extra detail. A reason not yet decided (the deferred hold
// registers the run's own) is decided by the stop, as before.
func TestStopOnAPendingFailedAdoptionHoldKeepsFailedForACIAbort(t *testing.T) {
	cause := errors.New("generator gen-1 did not confirm the run")
	failedAdoption := interruptedDistributedHoldMessage(keyMismatchHoldReason(false, "", cause))
	abortedProof := interruptedDistributedHoldMessage(keyMismatchHoldReason(true, "", cause))
	for _, tc := range []struct {
		name, reason, abort string
		want, wantCIDetail  string
	}{
		{name: "operator stop of a failed adoption", reason: failedAdoption, want: "FAILED"},
		{name: "CI abort of a failed adoption", reason: failedAdoption, abort: "cancelled", want: "FAILED", wantCIDetail: "ci abort reason: cancelled"},
		{name: "CI abort of a held run with no recorded outcome", reason: interruptedDistributedStopReason, abort: "timed_out", want: "FAILED", wantCIDetail: "ci abort reason: timed_out"},
		{name: "CI abort of a decided ABORTED stop", reason: abortedProof, abort: "timed_out", want: "ABORTED", wantCIDetail: "ci abort reason: timed_out"},
		{name: "CI abort of a deferred running run", abort: "cancelled", want: "ABORTED", wantCIDetail: "ci abort reason: cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := &runAdoptionHoldRetry{reason: tc.reason, cause: cause, stopRequested: true, stopReason: tc.abort}
			detail := entry.detailLocked()
			outcome, prior := interruptedRunOutcome(detail)
			if outcome != tc.want {
				t.Fatalf("outcome = %s for %q; want %s", outcome, detail, tc.want)
			}
			if tc.wantCIDetail != "" && !strings.Contains(prior, tc.wantCIDetail) {
				t.Fatalf("decided reason %q dropped the CI abort's %q", prior, tc.wantCIDetail)
			}
			// The next term decides the held run alike.
			if next, _ := stoppingRunAdoptionOutcome(interruptedDistributedHoldMessage(detail)); next != tc.want {
				t.Fatalf("next term's outcome for %q = %s; want %s", detail, next, tc.want)
			}
		})
	}
}

// End to end: a CI abort of a run whose failed adoption's hold is pending
// (registered as holdUnboundRunAdoption registers it) is written as a FAILED
// hold carrying the CI reason, not as an aborted run.
func TestCIAbortOfARunWhoseFailedAdoptionHoldIsPendingEndsItFailed(t *testing.T) {
	runner, tests, failing, _ := holdRetryFixture(t)
	test := tests["kms-run-00"]
	runner.runAdoptionHoldMu.Lock()
	entry := runner.runAdoptionHolds[test.ID]
	if entry == nil {
		runner.runAdoptionHoldMu.Unlock()
		t.Fatal("fixture: no hold retry registered")
	}
	entry.reason = interruptedDistributedHoldMessage(keyMismatchHoldReason(false, "", entry.cause))
	runner.runAdoptionHoldMu.Unlock()
	if err := runner.AbortCIRun(test.ID, "cancelled"); err != nil && !errors.Is(err, errRunAdoptionHoldStopRetry) {
		t.Fatalf("CI abort of a run whose hold is pending: %v", err)
	}
	failing.fail.Store(false)
	waitFor(t, "the hold to be written", func() bool {
		held, _ := heldInterrupted(runner, test)
		return held
	})
	_, reason := heldInterrupted(runner, test)
	outcome, prior := interruptedRunOutcome(withoutInterruptedDistributedStopReason(reason))
	if outcome != "FAILED" || !strings.Contains(prior, "ci abort reason: cancelled") {
		t.Fatalf("held reason = %q decides %s (%q); want FAILED with the CI reason as detail", reason, outcome, prior)
	}
}
