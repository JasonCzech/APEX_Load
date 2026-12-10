package api

// Review round 12 regressions for HA-03 and HA-05: the contend gate's
// lead-time checks are side-effect free; a held run answers a repeated stop,
// abort or CI abort idempotently; the hold retry writes a stop recorded under
// tr.mu; and the stop routes' retryable answers.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// refusedWhileLeadingFixture is a controller that verified its key, with the
// background recheck running (the previous key's canary is unrecorded), whose
// active key refuse refuses.
func refusedWhileLeadingFixture(t *testing.T, leadership *executionLeadership) (*Server, *atomic.Bool) {
	t.Helper()
	ctx := context.Background()
	store := leadership.store.(*storage.SQLiteStore)
	installed, previous := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "previous")
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatal(err)
	}
	var refuse, down atomic.Bool
	down.Store(true)
	ring, err := keywrap.NewKeyRingWrapper(toggledRefusalKey{KeyWrapper: installed, refuse: &refuse}, toggledRefusalKey{KeyWrapper: previous, down: &down})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(ring))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store, leadership: leadership}
	server.wrappingKey.recheck, server.wrappingKey.health = 300*time.Millisecond, time.Hour
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("did not contend")
	}
	return server, &refuse
}

// Finding 1: the gate turned a refusal seen while leading into a mismatch on
// every call, so a leader whose key was refused during its recovery, at
// admission, or at a term rotation stepped down. It keeps leading.
func TestRefusalWhileLeadingDoesNotEndLeadershipAtLeadTimeChecks(t *testing.T) {
	t.Run("during recovery", func(t *testing.T) {
		store := testCanaryStore(t)
		leadership := newExecutionLeadership(store, "recovering-leader")
		server, refuse := refusedWhileLeadingFixture(t, leadership)
		release := make(chan struct{})
		var admitted atomic.Bool
		leadership.setOnAcquire(func() { <-release })
		leadership.setOnAdmit(func() { admitted.Store(true) })
		leadership.tick()
		if !leadership.IsLeader() {
			t.Fatal("did not lead")
		}
		t.Cleanup(leadership.relinquish)
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		close(release)
		waitFor(t, "admission", func() bool { return admitted.Load() || !leadership.IsLeader() })
		if !admitted.Load() || !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
			t.Fatalf("admitted %v, leader %v, mismatch %v; want admitted and leading", admitted.Load(), leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
	})
	t.Run("at a term rotation", func(t *testing.T) {
		ctx := context.Background()
		store := testCanaryStore(t)
		leadership := newExecutionLeadership(store, "rotation-leader")
		server, refuse := refusedWhileLeadingFixture(t, leadership)
		leadership.tick()
		t.Cleanup(leadership.relinquish)
		if !leadership.IsAdmitted() {
			t.Fatal("not admitted")
		}
		refuse.Store(true)
		waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
		generation, owner, _, ok := leadership.executionGeneratorClaim()
		if !ok || !leadership.rotateExecutionTerm(ctx, generation, owner, nil) {
			t.Fatal("rotation not attempted")
		}
		waitForLossCallbacks(t, leadership)
		if !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
			t.Fatalf("leader %v, mismatch %v; want leading after the rotation", leadership.IsLeader(), server.wrappingKey.mismatchError())
		}
	})
}

// Finding 2: a repeated CI abort of a held run overwrote its reason and wiped
// the interrupted marker; a repeated operator hard abort prepended a teardown
// note so the pending-ABORTED outcome read as FAILED. A held run answers both
// idempotently and keeps its reason.
func TestRepeatedStopsOfAHeldRunAreIdempotent(t *testing.T) {
	t.Run("CI abort", func(t *testing.T) {
		runner, tests, _, _ := holdRetryFixture(t)
		if err := runner.AbortCIRun("kms-run-00", "timed_out"); err != nil {
			t.Fatalf("first abort: %v", err)
		}
		_, before := heldInterrupted(runner, tests["kms-run-00"])
		if err := runner.AbortCIRun("kms-run-00", "timed_out"); err != nil {
			t.Fatalf("repeated abort: %v", err)
		}
		held, after := heldInterrupted(runner, tests["kms-run-00"])
		record, _ := runner.testStore.GetTest("kms-run-00")
		if !held || after != before || !hasInterruptedDistributedStopReason(record.Error) {
			t.Fatalf("held %v, reason changed %v, stored %q", held, after != before, record.Error)
		}
	})
	t.Run("operator hard abort", func(t *testing.T) {
		runner, tests, _, _ := holdRetryFixture(t)
		actor := testCreationActor{Type: "user", Subject: "ops@example.test"}
		if err := runner.AbortTestAsActor("kms-run-00", actor); err != nil {
			t.Fatalf("first abort: %v", err)
		}
		_, reason := heldInterrupted(runner, tests["kms-run-00"])
		before, _ := interruptedRunOutcome(withoutInterruptedDistributedStopReason(reason))
		if err := runner.AbortTestAsActor("kms-run-00", actor); err != nil {
			t.Fatalf("repeated abort: %v", err)
		}
		time.Sleep(300 * time.Millisecond) // any teardown retry would run now
		held, reason := heldInterrupted(runner, tests["kms-run-00"])
		after, _ := interruptedRunOutcome(withoutInterruptedDistributedStopReason(reason))
		if !held || before != "ABORTED" || after != before || strings.HasPrefix(reason, stopTeardownExternalFenceMessage) {
			t.Fatalf("held %v, outcome %s -> %s, reason %q", held, before, after, reason)
		}
	})
	t.Run("a stop retried after the 503", func(t *testing.T) {
		runner, _, failing, _ := holdRetryFixture(t)
		runner.testStore = &recordFailingHoldStore{failingHoldStore: failing}
		actor := testCreationActor{Type: "user", Subject: "ops@example.test", DisplayName: "Ops"}
		if err := runner.StopTestAsActor("kms-run-00", actor); !errors.Is(err, errRunAdoptionHoldStopRetry) {
			t.Fatalf("first stop = %v", err)
		}
		failing.fail.Store(false)
		waitFor(t, "the retry to write the stopping hold", func() bool {
			record, _ := failing.GetTest("kms-run-00")
			return record.Status == "STOPPING"
		})
		if err := runner.StopTestAsActor("kms-run-00", actor); err != nil {
			t.Fatalf("retried stop: %v", err)
		}
		record, _ := failing.GetTest("kms-run-00")
		if record.StoppedBySubject != actor.Subject || !strings.Contains(record.Error, "pending ABORTED") {
			t.Fatalf("stored by %q, %q; want the stop's actor and outcome", record.StoppedBySubject, record.Error)
		}
	})
}

// Finding 2: the classifier finds the pending-proof marker behind any note
// prepended to it, and keeps the note.
func TestInterruptedRunOutcomeFindsTheMarkerBehindANote(t *testing.T) {
	reason := stopTeardownExternalFenceMessage + "; " + adoptedRunPendingAbortedProofPrefix + "operator stop"
	status, prior := interruptedRunOutcome(reason)
	if status != "ABORTED" || !strings.Contains(prior, "operator stop") || !strings.HasPrefix(prior, stopTeardownExternalFenceMessage) {
		t.Fatalf("outcome = %s, %q", status, prior)
	}
	if status, _ := interruptedRunOutcome("remote VUser state is uncertain"); status != "FAILED" {
		t.Fatalf("no marker = %s", status)
	}
}

// blockingRecordHoldStore blocks the stop path's STOPPING record write of one
// run until release, then fails it.
type blockingRecordHoldStore struct {
	*failingHoldStore
	release chan struct{}
	entered chan struct{}
	once    atomic.Bool
}

func (s *blockingRecordHoldStore) block(test *storage.TestRecord) bool {
	if test.ID == s.runID && test.Status == "STOPPING" && s.once.CompareAndSwap(false, true) {
		close(s.entered)
		<-s.release
		return true
	}
	return false
}

func (s *blockingRecordHoldStore) SaveTestWithRunMonitors(test *storage.TestRecord, leaseName, leaseOwner string, terminal bool) (bool, error) {
	if s.block(test) {
		return false, errors.New("statement timed out")
	}
	return s.SQLiteStore.SaveTestWithRunMonitors(test, leaseName, leaseOwner, terminal)
}

func (s *blockingRecordHoldStore) SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	if s.block(test) {
		return false, errors.New("statement timed out")
	}
	return s.SQLiteStore.SaveTestIfLeaseHeld(test, leaseName, leaseOwnerID)
}

// Finding 3: the retry read its detail before the stop's failed write
// recorded the stop, then wrote the hold without it. The stop is recorded
// before its write, and the retry reads it under tr.mu: the run is held as
// stopped.
func TestHoldRetryWritesAStopRecordedDuringItsAttempt(t *testing.T) {
	runner, tests, failing, _ := holdRetryFixture(t)
	store := &blockingRecordHoldStore{failingHoldStore: failing, release: make(chan struct{}), entered: make(chan struct{})}
	runner.testStore = store
	done := make(chan error, 1)
	go func() {
		done <- runner.StopTestAsActor("kms-run-00", testCreationActor{Type: "user", Subject: "ops@example.test"})
	}()
	<-store.entered
	time.Sleep(1500 * time.Millisecond) // a retry attempt fires and waits on tr.mu
	failing.fail.Store(false)
	close(store.release)
	if err := <-done; !errors.Is(err, errRunAdoptionHoldStopRetry) {
		t.Fatalf("stop = %v", err)
	}
	waitFor(t, "the hold", func() bool { held, _ := heldInterrupted(runner, tests["kms-run-00"]); return held })
	_, reason := heldInterrupted(runner, tests["kms-run-00"])
	if outcome, _ := interruptedRunOutcome(withoutInterruptedDistributedStopReason(reason)); outcome != "ABORTED" {
		t.Fatalf("an operator-stopped run was held to end %s: %q", outcome, reason)
	}
	if record, _ := failing.GetTest("kms-run-00"); record.StoppedBySubject != "ops@example.test" {
		t.Fatalf("stopped by %q; want the stop's actor", record.StoppedBySubject)
	}
}

// Finding 5: a stop or abort that reached a replica that is not the execution
// leader answers 503, like one whose hold could not be recorded yet (which also
// sends Retry-After).
func TestStopErrorsThatAreRetryableAnswer503(t *testing.T) {
	for _, tc := range []struct {
		err        error
		status     int
		retryAfter bool
	}{
		{err: errRunAdoptionHoldStopRetry, status: http.StatusServiceUnavailable, retryAfter: true},
		// HA-11: the not-leader answer carries Retry-After too.
		{err: errNotExecutionLeader, status: http.StatusServiceUnavailable, retryAfter: true},
		{err: errors.New("test is COMPLETE and cannot be stopped"), status: http.StatusBadRequest},
	} {
		recorder := httptest.NewRecorder()
		writeStopError(recorder, tc.err)
		if recorder.Code != tc.status || (recorder.Header().Get("Retry-After") != "") != tc.retryAfter {
			t.Errorf("%v: %d (Retry-After %q); want %d", tc.err, recorder.Code, recorder.Header().Get("Retry-After"), tc.status)
		}
	}
}
