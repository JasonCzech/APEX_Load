package api

import (
	"errors"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Review round 4: what a plan start or materialization answers must agree
// with what becomes of its run. An error answer means nothing of the run
// executes; a run that executes is answered with the run.

// M1: a parallel materialization that cannot read the lease at its final
// transition (the term may still be current) gives up. Once a reread confirms
// its term (here the lease is readable again after 300 ms, inside the
// backoff) it marks the run abandoned and answers with an error, so the run
// must be rolled back, not continued. Before the fix the recovery pass its
// deferred cleanup asked for completed the run and started its tests. (A lease
// that stays unreadable is answered with the run instead:
// TestParallelMaterializationWhoseLeaseStaysUnreadableAnswersWithTheRun.)
func TestParallelMaterializationThatCannotReadItsLeaseIsRolledBack(t *testing.T) {
	f := newPlanGateFixture(t)
	// Generators are usable: a run handed to the queue would start.
	f.closed.Store(false)
	writes := f.recordRunWrites()
	leases := f.flakyLeaseReads()
	plan := f.saveParallelPlan(t, "parallel-lease-unreadable", 2)
	runID := ""
	f.runner.parallelPlanBeforeFinalTransitionHook = func(id string) {
		runID = id
		leases.failing.Store(true)
		time.AfterFunc(300*time.Millisecond, func() { leases.failing.Store(false) })
	}
	result, err := f.runner.materializeAndRunExecutionPlan(plan, "", "", "")
	leases.failing.Store(false)
	if err == nil {
		t.Fatalf("materialization that could not read its lease answered %+v, want an error", result)
	}
	if runID == "" {
		t.Fatal("the final-transition hook never ran")
	}
	waitForCondition(t, 10*time.Second, func() bool {
		run, err := f.store.GetExecutionPlanRun(runID)
		return err == nil && run != nil && run.Status != "running"
	}, "the abandoned run to be closed")
	writes.expectNeverCompleted(t, runID)
	f.expectRolledBack(t, runID)
}

// failingStagedEndStore refuses to end a staged test while failing is set, as
// a test store that is briefly unavailable would.
type failingStagedEndStore struct {
	*storage.SQLiteStore
	failing bool
}

var errInjectedStagedEnd = errors.New("injected staged test end failure")

func (s *failingStagedEndStore) UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(id, materializationKey, status string, endTime *time.Time, errStr, leaseName, leaseOwnerID string, leaseGeneration uint64) (storage.TestStatusTransitionResult, error) {
	if s.failing {
		return "", errInjectedStagedEnd
	}
	return s.SQLiteStore.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(id, materializationKey, status, endTime, errStr, leaseName, leaseOwnerID, leaseGeneration)
}

func (s *failingStagedEndStore) UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(id, materializationKey, status string, endTime *time.Time, errStr, summary, leaseName, leaseOwnerID string, leaseGeneration uint64) (storage.TestStatusTransitionResult, error) {
	if s.failing {
		return "", errInjectedStagedEnd
	}
	return s.SQLiteStore.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(id, materializationKey, status, endTime, errStr, summary, leaseName, leaseOwnerID, leaseGeneration)
}

// L2: the abandonment mark is made durable before a rollback ends any staged
// test, so a rollback that stops part-way is finished as a rollback by a
// controller that never saw the in-memory mark (here: the mark forgotten, as
// after a takeover). Before the fix that controller completed the run.
func TestARollbackThatStopsPartWayIsFinishedWithoutTheInMemoryMark(t *testing.T) {
	f := newPlanGateFixture(t)
	f.closed.Store(false)
	writes := f.recordRunWrites()
	runID := "exec-plan-run-abandoned-durably"
	anchor := f.parallelAnchor(t, runID, 2)
	first := anchor.Entries[0]
	f.stage(t, first.TestID, first.MaterializationKey)
	tests := &failingStagedEndStore{SQLiteStore: f.store, failing: true}
	f.runner.testStore = tests
	f.runner.markParallelMaterializationAbandoned(runID)
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); !errors.Is(err, errInjectedStagedEnd) {
		t.Fatalf("rollback with a staged test that cannot be ended = %v, want the injected failure", err)
	}
	marked := f.expectRunStatus(t, runID, "running")
	if marked.TransitionToken != abandonedParallelMaterializationTransitionToken {
		t.Fatalf("anchor after a rollback that stopped part-way carries token %q, want the abandonment marker", marked.TransitionToken)
	}
	// Another controller: no in-memory mark, the test store available again.
	f.runner.forgetParallelMaterializationAbandoned(runID)
	tests.failing = false
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery of a durably marked run: %v", err)
	}
	f.expectRolledBack(t, runID)
	if _, ok := f.runner.GetTestSummary(anchor.Entries[1].TestID); ok {
		t.Fatal("recovery created a test for an entry of a durably abandoned run")
	}
	writes.expectNeverCompleted(t, runID)
}

// L2: the in-memory mark of a run that another path closed is dropped by the
// next recovery pass instead of being kept for the life of the process; the
// mark of a run still running is kept.
func TestRecoveryDropsTheAbandonmentMarkOfARunClosedElsewhere(t *testing.T) {
	f := newPlanGateFixture(t)
	closed, _ := f.materializedParallelRun(t, "exec-plan-run-closed-elsewhere")
	f.runner.markParallelMaterializationAbandoned(closed.ID)
	runningID := "exec-plan-run-still-materializing"
	f.parallelAnchor(t, runningID, 1)
	release := f.runner.holdExecutionPlanRunMaterialization(runningID, f.term)
	defer release()
	f.runner.markParallelMaterializationAbandoned(runningID)
	f.runner.markParallelMaterializationAbandoned("exec-plan-run-never-anchored")
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery: %v", err)
	}
	if f.runner.parallelMaterializationAbandoned(closed.ID) {
		t.Fatal("the mark of a run another path closed outlived the recovery pass")
	}
	if f.runner.parallelMaterializationAbandoned("exec-plan-run-never-anchored") {
		t.Fatal("the mark of a run with no row outlived the recovery pass")
	}
	if !f.runner.parallelMaterializationAbandoned(runningID) {
		t.Fatal("the mark of a run still running was dropped")
	}
}

// L4: when an entry's start fails and the run's in-memory state is already
// gone, the test's mapping to the run is dropped, as every other drop of an
// entry's mapping does. Before the fix it was kept, pointing at a run nothing
// tracks any more.
func TestAFailedEntryStartDropsItsMappingWhenTheRunStateIsGone(t *testing.T) {
	f := newPlanGateFixture(t)
	f.closed.Store(false)
	scenarioID := f.storePlanGateScenario(t)
	runID := "exec-plan-run-start-failed-state-gone"
	testID := executionPlanEntryTestID(runID, 0, 0)
	now := time.Now().UTC()
	run := &storage.ExecutionPlanRun{
		ID: runID, PlanID: runID + "-plan", ProjectID: "plan-gate-project", RunMode: "sequential", Status: "running",
		Entries:   []storage.ExecutionPlanRunEntry{{Order: 0, ScenarioID: scenarioID, Status: "pending", RunName: "State gone", MaterializationKey: executionPlanEntryMaterializationKey(runID, 0, 0)}},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(run, f.term); err != nil || !created {
		t.Fatalf("create anchor = (%v, %v)", created, err)
	}
	f.provisionalState(t, runID, f.term)
	f.runner.generatorAvailabilityOverride = func() error { return errors.New("injected start refusal") }
	f.runner.beforeExecutionPlanStartMutation = func() {
		f.runner.seqMu.Lock()
		delete(f.runner.seqPlanRuns, runID)
		f.runner.seqMu.Unlock()
	}
	_ = f.runner.launchNextPlanEntryWithTerm(runID, f.term)
	f.runner.seqMu.Lock()
	mapped, ok := f.runner.seqPlanByTest[testID]
	f.runner.seqMu.Unlock()
	if ok {
		t.Fatalf("test %s still maps to run %s after its start failed with the run's state gone", testID, mapped)
	}
}

// L5: a staged run a user stopped before it started, found by recovery of an
// interrupted materialization, fails its entry with the user's stop (not as
// though its materialization had ended it), while the run's other entries
// are created and started; the schedule occurrence of such a run is recorded
// materialized, since its other entries run.
func TestParallelRecoveryRecordsAStagedRunAUserStoppedAndRunsTheOthers(t *testing.T) {
	f := newPlanGateFixture(t)
	f.closed.Store(false)
	runID := "exec-plan-run-user-stopped-staged"
	anchor := f.parallelAnchor(t, runID, 2)
	first, second := anchor.Entries[0], anchor.Entries[1]
	f.stage(t, first.TestID, first.MaterializationKey)
	if err := f.runner.AbortTest(first.TestID); err != nil {
		t.Fatalf("abort the staged run: %v", err)
	}
	if status := f.storedStatus(t, first.TestID); status != "ABORTED" {
		t.Fatalf("staged run after the user's abort = %s, want ABORTED", status)
	}
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery: %v", err)
	}
	f.expectStarted(t, second.TestID)
	run := f.expectRunStatus(t, runID, "failed")
	if run.Entries[0].Status != "failed" || run.Entries[0].Detail == "" || run.Entries[0].Detail == "staged run ended ABORTED before its materialization was recorded" {
		t.Fatalf("entry of the stopped staged run = %+v, want failed with the user's stop", run.Entries[0])
	}
	if run.Entries[1].Status != "created" || run.Entries[1].TestID != second.TestID {
		t.Fatalf("other entry = %+v, want created", run.Entries[1])
	}
	if !recoveredParallelExecutionPlanRunMaterialized(run) {
		t.Fatalf("a recovered run whose other entries run is not recorded materialized: %+v", run)
	}
}

func TestRecoveredParallelExecutionPlanRunMaterialized(t *testing.T) {
	created := storage.ExecutionPlanRunEntry{Status: "created", TestID: "test-a"}
	failed := storage.ExecutionPlanRunEntry{Status: "failed", TestID: "test-b"}
	for _, tc := range []struct {
		name string
		run  *storage.ExecutionPlanRun
		want bool
	}{
		{name: "nil run"},
		{name: "completed", run: &storage.ExecutionPlanRun{Status: "completed", Entries: []storage.ExecutionPlanRunEntry{created}}, want: true},
		{name: "completed with every entry skipped", run: &storage.ExecutionPlanRun{Status: "completed"}, want: true},
		{name: "failed with an entry handed off", run: &storage.ExecutionPlanRun{Status: "failed", Entries: []storage.ExecutionPlanRunEntry{failed, created}}, want: true},
		{name: "failed with nothing handed off", run: &storage.ExecutionPlanRun{Status: "failed", Entries: []storage.ExecutionPlanRunEntry{failed}}},
		{name: "rolled back", run: &storage.ExecutionPlanRun{Status: "failed", TransitionToken: interruptedParallelExecutionPlanTransitionToken, Entries: []storage.ExecutionPlanRunEntry{created}}},
		{name: "completed but not reconstructed", run: &storage.ExecutionPlanRun{Status: "completed", TransitionToken: interruptedParallelExecutionPlanTransitionToken}},
		{name: "still running", run: &storage.ExecutionPlanRun{Status: "running", Entries: []storage.ExecutionPlanRunEntry{created}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recoveredParallelExecutionPlanRunMaterialized(tc.run); got != tc.want {
				t.Fatalf("materialized = %v, want %v", got, tc.want)
			}
		})
	}
}
