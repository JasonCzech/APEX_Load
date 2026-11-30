package api

// Review round 13 regressions for HA-03 and HA-05: a refusal seen during a
// rotation's own loss cleanup, the settle loop woken by a retried stop hold,
// project live tables' key, store and validation failures, a held run's
// actor write that fails, and the CI abort route's documented answers.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Lease review Medium: a refusal the background recheck saw while a term
// rotation's own loss cleanup drained (IsLeader false while pendingLoss > 0)
// was recorded as a mismatch, and the rotated term stepped down. Holding the
// leader bit counts as leading, decided under the leadership's lock.
func TestRefusalDuringARotationsLossCleanupKeepsTheLeadership(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	leadership := newExecutionLeadership(store, "rotation-loss-leader")
	server, refuse := refusedWhileLeadingFixture(t, leadership)
	inLoss := make(chan struct{}, 4)
	releaseLoss := make(chan struct{})
	var armed atomic.Bool
	leadership.setOnLoss(func() {
		if armed.Load() {
			inLoss <- struct{}{}
			<-releaseLoss
		}
	})
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsAdmitted() {
		t.Fatal("not admitted")
	}
	armed.Store(true)
	generation, owner, _, ok := leadership.executionGeneratorClaim()
	if !ok || !leadership.rotateExecutionTerm(ctx, generation, owner, nil) {
		t.Fatal("rotation not attempted")
	}
	<-inLoss
	armed.Store(false)
	refuse.Store(true)
	waitFor(t, "the recheck to see the refusal", func() bool {
		return server.wrappingKey.leadingRefusal() != nil || server.wrappingKey.mismatchError() != nil
	})
	close(releaseLoss)
	waitForLossCallbacks(t, leadership)
	time.Sleep(200 * time.Millisecond)
	if !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
		t.Fatalf("leader %v, mismatch %v; want the rotated term leading", leadership.IsLeader(), server.wrappingKey.mismatchError())
	}
}

// Adoption Medium 1: the stop hold the background retry wrote after a 503
// never woke the settle loop, which had gone idle.
func TestRetriedStopHoldWakesTheSettleLoop(t *testing.T) {
	runner, tests, failing, _ := holdRetryFixture(t)
	runner.testStore = &recordFailingHoldStore{failingHoldStore: failing}
	var woken atomic.Int32
	wake := func() { woken.Add(1) }
	runner.interruptedRunHeldHook.Store(&wake)
	if err := runner.StopTestAsActor("kms-run-00", testCreationActor{Type: "user", Subject: "ops@example.test"}); !errors.Is(err, errRunAdoptionHoldStopRetry) {
		t.Fatalf("first stop = %v", err)
	}
	failing.fail.Store(false)
	waitFor(t, "the hold", func() bool { held, _ := heldInterrupted(runner, tests["kms-run-00"]); return held })
	waitFor(t, "the settle loop to be woken", func() bool { return woken.Load() > 0 })
}

// failingProjectTableStore fails reading project live table definitions
// while fail is set (a metadata store failing over).
type failingProjectTableStore struct {
	*storage.SQLiteStore
	fail atomic.Bool
}

func (s *failingProjectTableStore) GetProjectLiveTable(ctx context.Context, project, id string) (*storage.ProjectLiveTableDefinition, error) {
	if s.fail.Load() {
		return nil, errors.New("pq: the database system is in recovery mode")
	}
	return s.SQLiteStore.GetProjectLiveTable(ctx, project, id)
}

// Adoption Medium 2: every acquire failure of a project live table read as a
// store outage, retried for the whole window. Each class is its own: a key
// that cannot open it is a key mismatch (held at once), a key service that
// cannot answer is retried as key access, a store that cannot answer is a
// store outage, and the store's answers about the table are neither.
func TestProjectLiveTableAcquireFailuresAreClassified(t *testing.T) {
	ctx := context.Background()
	t.Run("a key that cannot open it", func(t *testing.T) {
		runner, store, d := newProjectTableFixture(t)
		runner.beginShutdown()
		replacement := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(testWrappingKey(t, 9, "test")))
		t.Cleanup(replacement.beginShutdown)
		calls := 0
		window, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		err := retryRunAdoptionKeyAccess(window, func() error {
			calls++
			_, err := replacement.projectLiveTableService().acquire(window, d.ProjectID, d.ID, "")
			return err
		})
		if !errors.Is(err, errRunAdoptionKeyMismatch) || errors.Is(err, errRunAdoptionStoreUnavailable) || calls != 1 {
			t.Fatalf("acquire = %v after %d calls; want a key mismatch, not retried", err, calls)
		}
	})
	t.Run("a key service that cannot answer", func(t *testing.T) {
		runner, store, d := newProjectTableFixture(t)
		key := runner.continuityKeyWrapper
		runner.beginShutdown()
		var down atomic.Bool
		down.Store(true)
		replacement := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(outageKey{KeyWrapper: key, down: &down}))
		t.Cleanup(replacement.beginShutdown)
		_, err := replacement.projectLiveTableService().acquire(ctx, d.ProjectID, d.ID, "")
		if !errors.Is(err, errRunAdoptionKeyAccess) || errors.Is(err, errRunAdoptionStoreUnavailable) {
			t.Fatalf("acquire = %v; want retryable key access", err)
		}
	})
	t.Run("a store that cannot answer", func(t *testing.T) {
		runner, store, d := newProjectTableFixture(t)
		key := runner.continuityKeyWrapper
		runner.beginShutdown()
		failing := &failingProjectTableStore{SQLiteStore: store}
		failing.fail.Store(true)
		replacement := NewTestRunner(10, NewHub(), failing, WithRunContinuityKeyWrapper(key))
		t.Cleanup(replacement.beginShutdown)
		_, err := replacement.projectLiveTableService().acquire(ctx, d.ProjectID, d.ID, "")
		if !errors.Is(err, errRunAdoptionStoreUnavailable) {
			t.Fatalf("acquire = %v; want a store outage", err)
		}
	})
	t.Run("the store's answer about the table", func(t *testing.T) {
		runner, _, d := newProjectTableFixture(t)
		_, err := runner.projectLiveTableService().acquire(ctx, d.ProjectID, d.ID, "another-instance")
		if !errors.Is(err, storage.ErrLiveTableConflict) || errors.Is(err, errRunAdoptionStoreUnavailable) || errors.Is(err, errRunAdoptionKeyAccess) {
			t.Fatalf("acquire = %v; want the conflict as it is", err)
		}
	})
	if errors.Is(runAdoptionKeyMarker(fmt.Errorf("x: %w", keywrap.ErrEnvelopeUnusable)), errRunAdoptionKeyAccess) {
		t.Fatal("an unusable envelope reads as key access")
	}
}

// actorFailingStore fails every full record write of one run while fail is set.
type actorFailingStore struct {
	*failingHoldStore
}

func (s *actorFailingStore) SaveTestWithRunMonitors(test *storage.TestRecord, leaseName, leaseOwner string, terminal bool) (bool, error) {
	if test.ID == s.runID && s.fail.Load() {
		return false, errors.New("database is restarting")
	}
	return s.SQLiteStore.SaveTestWithRunMonitors(test, leaseName, leaseOwner, terminal)
}

func (s *actorFailingStore) SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	if test.ID == s.runID && s.fail.Load() {
		return false, errors.New("database is restarting")
	}
	return s.SQLiteStore.SaveTestIfLeaseHeld(test, leaseName, leaseOwnerID)
}

// Adoption Low 1: recording who stopped an already-held run answered 400 (409
// for a CI abort) when the store failed; the hold and its outcome were
// untouched, so it is a retryable 503.
func TestHeldRunActorWriteFailureIsRetryable(t *testing.T) {
	runner, tests, failing, _ := holdRetryFixture(t)
	if err := runner.StopTest("kms-run-00"); err != nil {
		t.Fatalf("first stop: %v", err)
	}
	_, before := heldInterrupted(runner, tests["kms-run-00"])
	runner.testStore = &actorFailingStore{failingHoldStore: failing}
	err := runner.StopTestAsActor("kms-run-00", testCreationActor{Type: "user", Subject: "late@example.test"})
	if !errors.Is(err, errRunAdoptionHoldStopRetry) {
		t.Fatalf("stop with the actor write failing = %v; want retryable", err)
	}
	recorder := httptest.NewRecorder()
	writeStopError(recorder, err)
	if recorder.Code != http.StatusServiceUnavailable || recorder.Header().Get("Retry-After") == "" {
		t.Fatalf("answered %d (Retry-After %q)", recorder.Code, recorder.Header().Get("Retry-After"))
	}
	held, after := heldInterrupted(runner, tests["kms-run-00"])
	if !held || after != before || tests["kms-run-00"].StoppedBySubject != "" {
		t.Fatalf("held %v, reason changed %v, actor %q", held, after != before, tests["kms-run-00"].StoppedBySubject)
	}
}

// Lease review Low 1: the CI abort route answers other abort failures 409, as
// documented, and its 503 carries Retry-After.
func TestCIAbortRouteDocumentsItsAnswers(t *testing.T) {
	contract := inferredRouteContract{Responses: map[string]oasResponse{}}
	applyRunStopRetryContract(discoveredRoute{Method: http.MethodPost, Path: "/api/v1/ci/runs/{id}/abort"}, &contract)
	if _, ok := contract.Responses["409"]; !ok {
		t.Fatal("409 undocumented")
	}
	if _, ok := contract.Responses["400"]; ok {
		t.Fatal("400 documented for the CI abort route")
	}
	if _, ok := contract.Responses["503"].Headers["Retry-After"]; !ok {
		t.Fatal("503 Retry-After undocumented")
	}
	stop := inferredRouteContract{Responses: map[string]oasResponse{}}
	applyRunStopRetryContract(discoveredRoute{Method: http.MethodPost, Path: "/api/v1/tests/{id}/stop"}, &stop)
	if _, ok := stop.Responses["400"]; !ok {
		t.Fatal("400 undocumented for the stop route")
	}
}
