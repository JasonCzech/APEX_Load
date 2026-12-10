package api

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Final review: a plan start or materialization answers with an error only
// once that answer holds durably; otherwise it answers with the run.

// M1: a parallel materialization whose lease stays unreadable past the
// registration backoff cannot write the abandonment marker, and recovery
// continues the unmarked anchor once the lease can be read again: the run
// executes, so the materialization answers with it (accepted, still running,
// no entry counted created). Before the fix it answered with an error while
// the run went on to execute.
func TestParallelMaterializationWhoseLeaseStaysUnreadableAnswersWithTheRun(t *testing.T) {
	f := newPlanGateFixture(t)
	f.closed.Store(false)
	leases := f.flakyLeaseReads()
	plan := f.saveParallelPlan(t, "parallel-lease-stays-unreadable", 2)
	runID := ""
	f.runner.parallelPlanBeforeFinalTransitionHook = func(id string) {
		runID = id
		leases.failing.Store(true)
	}
	result, err := f.runner.materializeAndRunExecutionPlan(plan, "", "", "")
	if err != nil {
		leases.failing.Store(false)
		t.Fatalf("materialization whose lease stayed unreadable = %v, want the run (recovery continues it)", err)
	}
	if result == nil || result.RunID != runID || result.Status != "running" || result.Created != 0 {
		leases.failing.Store(false)
		t.Fatalf("accepted answer = %+v, want run %s running with nothing counted created", result, runID)
	}
	if f.runner.parallelMaterializationAbandoned(runID) {
		t.Fatal("a run answered as accepted was marked abandoned")
	}
	leases.failing.Store(false)
	run, _ := f.store.GetExecutionPlanRun(runID)
	if run == nil {
		t.Fatal("the accepted run has no row")
	}
	want := map[string]bool{}
	for _, entry := range run.Entries {
		want[entry.TestID] = true
	}
	for range run.Entries {
		select {
		case id := <-f.backend.called:
			if !want[id] {
				t.Fatalf("backend started %s, want one of %v", id, want)
			}
			delete(want, id)
		case <-time.After(10 * time.Second):
			t.Fatalf("the accepted run's tests %v were never started", want)
		}
	}
	f.expectRunStatus(t, runID, "completed")
}

// lostAnchorReplyStore commits the first create of runID and reports it
// failed, then fails reads of that run: failNext times, or while failing is
// set.
type lostAnchorReplyStore struct {
	*storage.SQLiteStore
	runID    string
	lost     atomic.Bool
	failNext atomic.Int32
	failing  atomic.Bool
}

var errInjectedRunRead = errors.New("injected run read failure")

func (s *lostAnchorReplyStore) CreateExecutionPlanRunIfAbsentAndLeaseTermHeld(run *storage.ExecutionPlanRun, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	created, err := s.SQLiteStore.CreateExecutionPlanRunIfAbsentAndLeaseTermHeld(run, leaseName, leaseOwnerID, leaseGeneration)
	if err == nil && created && run.ID == s.runID && s.lost.CompareAndSwap(false, true) {
		return false, errors.New("injected lost create reply")
	}
	return created, err
}

// executionPlanRunWritesCanCommitUnseen: a lost reply is what a networked
// database (PostgreSQL) can do; SQLite cannot.
func (s *lostAnchorReplyStore) executionPlanRunWritesCanCommitUnseen() bool { return true }

func (s *lostAnchorReplyStore) GetExecutionPlanRun(id string) (*storage.ExecutionPlanRun, error) {
	if id == s.runID && s.lost.Load() && (s.failing.Load() || s.failNext.Add(-1) >= 0) {
		return nil, errInjectedRunRead
	}
	return s.SQLiteStore.GetExecutionPlanRun(id)
}

// M2: a sequential start whose anchor create committed although its reply and
// the reads that reconcile it failed. Before the fix the start answered with
// an error and nothing came back for the anchor until a recovery pass
// launched it.
func TestSequentialStartWhoseAnchorCreateReplyIsLost(t *testing.T) {
	// The run cannot be read while the start answers: the anchor may exist,
	// and recovery launches it, so the start answers with the run.
	t.Run("reads stay failing: the start answers with the run, which recovery launches", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-run-lost-anchor-reply-accepted"
		store := &lostAnchorReplyStore{SQLiteStore: f.store, runID: runID}
		store.failing.Store(true)
		f.runner.execPlanRunStore = store
		plan := f.saveSequentialPlan(t, "sequential-lost-anchor-reply-accepted", 1)
		run, err := f.runner.startExecutionPlanRunWithIDAndTerm(plan, "", "", "", runID, f.term)
		if err != nil {
			t.Fatalf("start whose anchor reply was lost = %v, want the run", err)
		}
		if run == nil || run.ID != runID || run.Status != "running" {
			t.Fatalf("start answered %+v, want the running run", run)
		}
		store.failing.Store(false)
		f.expectStarted(t, executionPlanEntryTestID(runID, 0, 0))
	})
	// The run can be read again by the time the start gives up: it closes the
	// anchor durably and answers with the error, and nothing of it launches.
	t.Run("reads recover: the start closes the run and answers with the error", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-run-lost-anchor-reply-withdrawn"
		store := &lostAnchorReplyStore{SQLiteStore: f.store, runID: runID}
		// Every read the create makes to reconcile its lost reply fails.
		store.failNext.Store(durableTransitionAttempts)
		f.runner.execPlanRunStore = store
		plan := f.saveSequentialPlan(t, "sequential-lost-anchor-reply-withdrawn", 1)
		if run, err := f.runner.startExecutionPlanRunWithIDAndTerm(plan, "", "", "", runID, f.term); err == nil {
			t.Fatalf("start answered %+v, want the create's error", run)
		}
		closed := f.expectRunStatus(t, runID, "failed")
		if closed.Entries[0].Status != "skipped" || closed.TransitionToken != interruptedParallelExecutionPlanTransitionToken {
			t.Fatalf("closed run = %+v, want its entry skipped and the interrupted token", closed)
		}
		if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
			t.Fatalf("recovery: %v", err)
		}
		select {
		case id := <-f.backend.called:
			t.Fatalf("a run whose start answered with an error launched %s", id)
		case <-time.After(300 * time.Millisecond):
		}
		f.expectRunStatus(t, runID, "failed")
	})
	// Parallel: the same lost reply with the run readable again leaves a
	// closed record (the anchor rolled back), never a running anchor.
	t.Run("parallel: reads recover, the run is rolled back", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		plan := f.saveParallelPlan(t, "parallel-lost-anchor-reply", 1)
		runID := "exec-plan-run-lost-parallel-anchor-reply"
		store := &lostAnchorReplyStore{SQLiteStore: f.store, runID: runID}
		store.failNext.Store(durableTransitionAttempts)
		f.runner.execPlanRunStore = store
		if result, err := f.runner.materializeAndRunExecutionPlanWithRunIDAndTerm(plan, "", "", "", runID, f.term); err == nil {
			t.Fatalf("materialization answered %+v, want the create's error", result)
		}
		if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
			t.Fatalf("recovery: %v", err)
		}
		f.expectRolledBack(t, runID)
	})
}

// M3: Stop plan on an interrupted parallel run (its anchor still running,
// one entry staged, one not yet created). Before the fix Stop plan aborted
// only the staged test, and recovery then created the other entry's test and
// started it after the plan was stopped.
func TestStopPlanOnAnInterruptedParallelRunStopsTheWholeRun(t *testing.T) {
	f := newPlanGateFixture(t)
	f.closed.Store(false)
	runID := "exec-plan-run-stopped-while-interrupted"
	anchor := f.parallelAnchor(t, runID, 2)
	first, second := anchor.Entries[0], anchor.Entries[1]
	f.stage(t, first.TestID, first.MaterializationKey)
	view, err := f.runner.StopExecutionPlanRun(anchor.PlanID, runID, testCreationActor{Type: "user", Subject: "user:alice", DisplayName: "Alice"})
	if err != nil {
		t.Fatalf("Stop plan on an interrupted run: %v", err)
	}
	if view == nil || view.Outcome != "stopped" || view.Active {
		t.Fatalf("Stop plan answered %+v, want the run stopped", view)
	}
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery after Stop plan: %v", err)
	}
	select {
	case id := <-f.backend.called:
		t.Fatalf("%s started after the plan was stopped", id)
	case <-time.After(300 * time.Millisecond):
	}
	run := f.expectRunStatus(t, runID, "halted")
	for _, entry := range run.Entries {
		if entry.Status != "skipped" || !entry.Stopped || entry.Detail != "plan stopped by Alice" {
			t.Fatalf("entry of the stopped run = %+v, want skipped and stopped by Alice", entry)
		}
	}
	if status := f.storedStatus(t, first.TestID); status != "ABORTED" {
		t.Fatalf("staged test of the stopped run = %s, want ABORTED", status)
	}
	if _, ok := f.runner.GetTestSummary(second.TestID); ok {
		t.Fatal("a test was created for an entry of a stopped run")
	}
}

// M3: a running anchor Stop plan marked, whose close did not happen yet (the
// controller stopped, or the close failed), is closed as stopped by recovery:
// the "other entries run" rule for a single stopped staged test does not
// apply to a stopped plan.
func TestRecoveryClosesAStoppedInterruptedParallelRunAsStopped(t *testing.T) {
	f := newPlanGateFixture(t)
	f.closed.Store(false)
	runID := "exec-plan-run-stop-marked"
	anchor := f.parallelAnchor(t, runID, 2)
	first, second := anchor.Entries[0], anchor.Entries[1]
	f.stage(t, first.TestID, first.MaterializationKey)
	stored, err := f.store.GetExecutionPlanRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range stored.Entries {
		stored.Entries[i].Stopped = true
		stored.Entries[i].Detail = "plan stopped by Bob"
	}
	stored.TransitionToken = ""
	if err := f.runner.persistExecutionPlanRunDurableWithTerm(stored, f.term); err != nil {
		t.Fatalf("mark the anchor stopped: %v", err)
	}
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery: %v", err)
	}
	select {
	case id := <-f.backend.called:
		t.Fatalf("%s started although the plan was stopped", id)
	case <-time.After(300 * time.Millisecond):
	}
	run := f.expectRunStatus(t, runID, "halted")
	if run.Entries[0].Detail != "plan stopped by Bob" || run.Entries[1].Status != "skipped" {
		t.Fatalf("closed run = %+v, want both entries skipped with the stop", run.Entries)
	}
	if status := f.storedStatus(t, first.TestID); status != "ABORTED" {
		t.Fatalf("staged test = %s, want ABORTED", status)
	}
	if _, ok := f.runner.GetTestSummary(second.TestID); ok {
		t.Fatal("recovery created a test for an entry of a stopped run")
	}
}

// L6: a parallel run that failed with nothing handed to the queue was rolled
// back, whatever token its last write carried; its schedule occurrence is
// recorded failed, not materialized.
func TestScheduleRecoveryRecordsARolledBackParallelRunFailedWhateverItsToken(t *testing.T) {
	store, plan, schedule, now := newExecutionPlanScheduleRecoveryFixture(t, "parallel")
	runID := "exec-plan-run-rolled-back-random-token"
	occurrence := saveMaterializingExecutionPlanOccurrence(t, store, schedule, runID, now)
	completedAt := now.Add(-30 * time.Second)
	if err := store.SaveExecutionPlanRun(&storage.ExecutionPlanRun{
		ID: runID, PlanID: plan.ID, ProjectID: plan.ProjectID, RunMode: "parallel", Status: "failed", TransitionToken: "random-token",
		Entries:   []storage.ExecutionPlanRunEntry{{Order: 0, ScenarioID: "scenario-a", TestID: "test-rolled-back", Status: "failed", Detail: "rolled back"}},
		CreatedAt: now.Add(-time.Minute), UpdatedAt: completedAt, CompletedAt: &completedAt,
	}); err != nil {
		t.Fatalf("SaveExecutionPlanRun: %v", err)
	}
	runner := NewTestRunner(1, NewHub(), store)
	if err := runner.runDueExecutionPlanScheduleOnce(schedule, now); err != nil {
		t.Fatalf("runDueExecutionPlanScheduleOnce: %v", err)
	}
	recovered, err := store.GetExecutionPlanScheduleOccurrenceByScheduleAndPlannedAt(schedule.ID, occurrence.PlannedAt)
	if err != nil {
		t.Fatalf("GetExecutionPlanScheduleOccurrenceByScheduleAndPlannedAt: %v", err)
	}
	if recovered.Status != "failed" || recovered.ReasonCode != "materialization_interrupted" {
		t.Fatalf("occurrence of a rolled-back run = %+v, want failed", recovered)
	}
}

// L9: a run accepted while it is still being finished counts no entry as
// created.
func TestMaterializeResultCountsOnlyCreatedEntries(t *testing.T) {
	anchor := &storage.ExecutionPlanRun{ID: "run", RunMode: "parallel", Status: "running", Entries: []storage.ExecutionPlanRunEntry{
		{TestID: "a", Status: "pending"}, {Status: "skipped"},
	}}
	if result := executionPlanMaterializeResultFromRun(anchor); result.Created != 0 {
		t.Fatalf("accepted anchor counted %d created entries, want 0", result.Created)
	}
	anchor.Entries[0].Status = "created"
	if result := executionPlanMaterializeResultFromRun(anchor); result.Created != 1 {
		t.Fatalf("created entries = %d, want 1", result.Created)
	}
}
