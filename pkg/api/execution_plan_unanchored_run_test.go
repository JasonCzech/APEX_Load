package api

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Review round 6: a start or materialization answers "accepted" only for a run
// that exists or may exist, and a final transition whose outcome is unknown
// still hands its tests off once the lease can be read again.

// refusedRunCreateStore refuses every create of runID while refusing is set,
// as SQLite does when the disk is full, the database is read only or the busy
// timeout passes: the write did not commit.
type refusedRunCreateStore struct {
	*storage.SQLiteStore
	runID    string
	refusing atomic.Bool
}

var errInjectedRunCreate = errors.New("injected run create failure: database or disk is full")

func (s *refusedRunCreateStore) CreateExecutionPlanRunIfAbsentAndLeaseTermHeld(run *storage.ExecutionPlanRun, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	if run != nil && run.ID == s.runID && s.refusing.Load() {
		return false, errInjectedRunCreate
	}
	return s.SQLiteStore.CreateExecutionPlanRunIfAbsentAndLeaseTermHeld(run, leaseName, leaseOwnerID, leaseGeneration)
}

// unseenCommitRunCreateStore is refusedRunCreateStore on a database whose
// failed write may have committed unseen (PostgreSQL: the reply was lost).
type unseenCommitRunCreateStore struct {
	*refusedRunCreateStore
}

func (s *unseenCommitRunCreateStore) executionPlanRunWritesCanCommitUnseen() bool { return true }

func (f *planGateFixture) refuseRunCreates(runID string) *refusedRunCreateStore {
	store := &refusedRunCreateStore{SQLiteStore: f.store, runID: runID}
	store.refusing.Store(true)
	f.runner.execPlanRunStore = store
	return store
}

func (f *planGateFixture) expectNoRun(t *testing.T, runID string) {
	t.Helper()
	if run, err := f.store.GetExecutionPlanRun(runID); err == nil && run != nil {
		t.Fatalf("run %s = %+v, want no row", runID, run)
	}
}

// M1: on SQLite a failed anchor create did not commit, and when the closed
// record cannot be written either no row of the run exists. Before the fix
// the start answered "accepted" (2xx, a run id that 404s) and a scheduled
// occurrence was recorded materialized and started, so it was never
// materialized again.
func TestRunWhoseAnchorCreateFailsOnSQLiteAnswersWithTheError(t *testing.T) {
	t.Run("parallel", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-run-refused-parallel"
		f.refuseRunCreates(runID)
		plan := f.saveParallelPlan(t, "parallel-refused-anchor", 1)
		result, err := f.runner.materializeAndRunExecutionPlanWithRunIDAndTerm(plan, "", "", "", runID, f.term)
		if !errors.Is(err, errExecutionPlanRunNotAnchored) || !errors.Is(err, errInjectedRunCreate) {
			t.Fatalf("materialization whose anchor was never written = (%+v, %v), want the create's error", result, err)
		}
		f.expectNoRun(t, runID)
	})
	t.Run("sequential", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-run-refused-sequential"
		f.refuseRunCreates(runID)
		plan := f.saveSequentialPlan(t, "sequential-refused-anchor", 1)
		run, err := f.runner.startExecutionPlanRunWithIDAndTerm(plan, "", "", "", runID, f.term)
		if !errors.Is(err, errExecutionPlanRunNotAnchored) || !errors.Is(err, errInjectedRunCreate) {
			t.Fatalf("start whose anchor was never written = (%+v, %v), want the create's error", run, err)
		}
		f.expectNoRun(t, runID)
	})
	t.Run("scheduled: the occurrence stays materializing and is materialized again", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-run-refused-scheduled"
		store := f.refuseRunCreates(runID)
		plan := f.saveParallelPlan(t, "parallel-refused-scheduled", 1)
		schedule := &storage.ExecutionPlanSchedule{ID: "refused-scheduled", PlanID: plan.ID, ProjectID: plan.ProjectID}
		now := time.Now().UTC()
		occurrence := &storage.ExecutionPlanScheduleOccurrence{ID: "refused-scheduled-occurrence", ScheduleID: schedule.ID, PlanID: plan.ID, PlannedAt: now, Status: "materializing", RunID: runID, Revision: 1}
		err := f.runner.materializeClaimedExecutionPlanScheduleOccurrence(schedule, occurrence, now, f.term)
		if !errors.Is(err, errExecutionPlanRunNotAnchored) {
			t.Fatalf("scheduled materialization whose anchor was never written = %v, want the create's error", err)
		}
		if occurrence.Status != "materializing" || occurrence.RunID != runID {
			t.Fatalf("occurrence = %+v, want still materializing run %s", occurrence, runID)
		}
		f.expectNoRun(t, runID)
		// The next sweep materializes it under the same run id.
		store.refusing.Store(false)
		result, err := f.runner.materializeAndRunExecutionPlanWithRunIDAndTerm(plan, "", "", "", runID, f.term)
		if err != nil || result == nil || result.RunID != runID {
			t.Fatalf("materialization again = (%+v, %v), want run %s", result, err, runID)
		}
		f.expectStarted(t, executionPlanEntryTestID(runID, 0, 0))
	})
}

// M1, unknown outcome: where a failed create may have committed unseen (a
// fenced PostgreSQL write whose reply was lost), a run that cannot be seen
// may exist and recovery would continue it, so the answer stays "accepted".
func TestRunWhoseAnchorCreateOutcomeIsUnknownAnswersWithTheRun(t *testing.T) {
	t.Run("parallel", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-run-unseen-parallel"
		refused := &refusedRunCreateStore{SQLiteStore: f.store, runID: runID}
		refused.refusing.Store(true)
		f.runner.execPlanRunStore = &unseenCommitRunCreateStore{refusedRunCreateStore: refused}
		plan := f.saveParallelPlan(t, "parallel-unseen-anchor", 1)
		result, err := f.runner.materializeAndRunExecutionPlanWithRunIDAndTerm(plan, "", "", "", runID, f.term)
		if err != nil || result == nil || result.RunID != runID || result.Status != "running" {
			t.Fatalf("materialization whose anchor create outcome is unknown = (%+v, %v), want run %s accepted", result, err, runID)
		}
	})
	t.Run("sequential", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-run-unseen-sequential"
		refused := &refusedRunCreateStore{SQLiteStore: f.store, runID: runID}
		refused.refusing.Store(true)
		f.runner.execPlanRunStore = &unseenCommitRunCreateStore{refusedRunCreateStore: refused}
		plan := f.saveSequentialPlan(t, "sequential-unseen-anchor", 1)
		run, err := f.runner.startExecutionPlanRunWithIDAndTerm(plan, "", "", "", runID, f.term)
		if err != nil || run == nil || run.ID != runID || run.Status != "running" {
			t.Fatalf("start whose anchor create outcome is unknown = (%+v, %v), want run %s accepted", run, err, runID)
		}
	})
}

// lostFinalReplyStore commits a parallel run's final transition and reports
// it failed, after which the run cannot be read and the execution lease
// cannot be read (the term may still be current) until healed.
type lostFinalReplyStore struct {
	*storage.SQLiteStore
	leases       *flakyLeaseReadStore
	lost         atomic.Bool
	readsFailing atomic.Bool
}

func (s *lostFinalReplyStore) CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run *storage.ExecutionPlanRun, expectedRevision int64, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	updated, err := s.SQLiteStore.CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run, expectedRevision, leaseName, leaseOwnerID, leaseGeneration)
	if err == nil && updated && run.Status != "running" && s.lost.CompareAndSwap(false, true) {
		s.readsFailing.Store(true)
		s.leases.failing.Store(true)
		return false, errors.New("injected lost final transition reply")
	}
	return updated, err
}

func (s *lostFinalReplyStore) GetExecutionPlanRun(id string) (*storage.ExecutionPlanRun, error) {
	if s.readsFailing.Load() {
		return nil, errInjectedRunRead
	}
	return s.SQLiteStore.GetExecutionPlanRun(id)
}

func (s *lostFinalReplyStore) heal() {
	s.readsFailing.Store(false)
	s.leases.failing.Store(false)
}

// M2: the final transition committed, its reply and the reconciling read
// were lost, and the lease could not be read: the materialization answers
// "accepted" and hands the final transition to its record retry. Before the
// fix the retry gave up at once on the unreadable lease and asked for a
// recovery pass, which lists running runs only and skipped the completed one:
// its staged tests stayed QUEUED for ever.
func TestParallelFinalTransitionWithUnknownOutcomeHandsItsTestsOff(t *testing.T) {
	f := newPlanGateFixture(t)
	f.closed.Store(false)
	store := &lostFinalReplyStore{SQLiteStore: f.store, leases: f.flakyLeaseReads()}
	f.runner.execPlanRunStore = store
	plan := f.saveParallelPlan(t, "parallel-lost-final-reply", 2)
	result, err := f.runner.materializeAndRunExecutionPlan(plan, "", "", "")
	if err != nil || result == nil || result.Status != "running" {
		store.heal()
		t.Fatalf("materialization whose final reply was lost = (%+v, %v), want the run accepted", result, err)
	}
	if !store.lost.Load() {
		t.Fatal("the final transition's reply was never lost")
	}
	// The lease stays unreadable for a while; the retry keeps the run.
	time.Sleep(300 * time.Millisecond)
	if !f.runner.executionPlanRunMaterializationHeld(result.RunID, f.term) {
		store.heal()
		t.Fatal("the record retry gave up while the lease could not be read")
	}
	store.heal()
	want := map[string]bool{executionPlanEntryTestID(result.RunID, 0, 0): true, executionPlanEntryTestID(result.RunID, 1, 1): true}
	for range 2 {
		select {
		case id := <-f.backend.called:
			if !want[id] {
				t.Fatalf("backend started %s, want one of %v", id, want)
			}
			delete(want, id)
		case <-time.After(10 * time.Second):
			t.Fatalf("the committed run's tests %v were never started", want)
		}
	}
	f.expectRunStatus(t, result.RunID, "completed")
	waitForCondition(t, 5*time.Second, func() bool {
		return !f.runner.executionPlanRunMaterializationHeld(result.RunID, f.term)
	}, "the record retry to release its hold")
}
