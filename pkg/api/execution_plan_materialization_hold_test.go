package api

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A plan recovery pass of the current term (the retry a deferred sequential
// entry start enqueues, or a project update's ReconcilePendingTests) must not
// mistake a parallel plan this process is materializing for an interrupted
// one. Before the fix such a pass adopted the live materialization, completed
// the run and handed its tests off; the materializer's final transition then
// conflicted, and its rollback failed every test it had created.

func (f *planGateFixture) saveParallelPlan(t *testing.T, id string, entries int) *storage.ExecutionPlan {
	t.Helper()
	scenarioID := f.storePlanGateScenario(t)
	now := time.Now().UTC()
	plan := &storage.ExecutionPlan{ID: id, ProjectID: "plan-gate-project", Name: "Parallel " + id, RunMode: "parallel", CreatedAt: now, UpdatedAt: now}
	for i := 0; i < entries; i++ {
		plan.Entries = append(plan.Entries, storage.ExecutionPlanEntry{Order: i, ScenarioID: scenarioID})
	}
	if saved, err := f.store.SaveExecutionPlanIfLeaseTermHeld(plan, executionLeaseName, f.term.ownerID, f.term.generation); err != nil || !saved {
		t.Fatalf("save plan = (%v, %v)", saved, err)
	}
	return plan
}

func (f *planGateFixture) expectRunStatus(t *testing.T, runID, want string) *storage.ExecutionPlanRun {
	t.Helper()
	run, err := f.store.GetExecutionPlanRun(runID)
	if err != nil || run == nil {
		t.Fatalf("load run %s = %+v (%v)", runID, run, err)
	}
	if run.Status != want {
		t.Fatalf("run %s status = %q, want %q (entries %+v)", runID, run.Status, want, run.Entries)
	}
	return run
}

func (f *planGateFixture) expectNoRolledBackTests(t *testing.T, run *storage.ExecutionPlanRun) {
	t.Helper()
	for _, entry := range run.Entries {
		if entry.Status != "created" || entry.TestID == "" {
			t.Fatalf("entry %+v, want created with its test", entry)
		}
		record, err := f.store.GetTest(entry.TestID)
		if err != nil {
			t.Fatalf("GetTest(%s): %v", entry.TestID, err)
		}
		if record.Status != "QUEUED" || strings.Contains(record.Error, "final transition was not persisted") {
			t.Fatalf("test %s = %s (%q), want QUEUED and not rolled back", entry.TestID, record.Status, record.Error)
		}
	}
}

func TestParallelMaterializationIsNotRecoveredByARecoveryPassOfItsOwnTerm(t *testing.T) {
	for _, tc := range []struct {
		name string
		pass func(f *planGateFixture) error
	}{
		{name: "sequential recovery retry pass", pass: func(f *planGateFixture) error {
			return f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term)
		}},
		{name: "project update reconcile", pass: func(f *planGateFixture) error {
			f.runner.ReconcilePendingTests()
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanGateFixture(t)
			plan := f.saveParallelPlan(t, "parallel-live-"+strings.ReplaceAll(tc.name, " ", "-"), 2)
			hookRan := false
			var passErr error
			f.runner.parallelPlanBeforeFinalTransitionHook = func(runID string) {
				hookRan = true
				if !f.runner.executionPlanRunMaterializationHeld(runID, f.term) {
					t.Errorf("materialization of %s is not held before its final transition", runID)
				}
				passErr = tc.pass(f)
				// The pass left the live anchor alone.
				if run, err := f.store.GetExecutionPlanRun(runID); err != nil || run.Status != "running" {
					t.Errorf("anchor after the recovery pass = %+v (%v), want still running", run, err)
				}
			}
			result, err := f.runner.materializeAndRunExecutionPlan(plan, "", "", "")
			if err != nil {
				t.Fatalf("materialize with a recovery pass inside the window: %v", err)
			}
			if !hookRan {
				t.Fatal("the final-transition hook never ran")
			}
			if passErr != nil {
				t.Fatalf("recovery pass: %v", passErr)
			}
			if result == nil || result.Status != "completed" || result.RunID == "" {
				t.Fatalf("result = %+v, want completed", result)
			}
			run := f.expectRunStatus(t, result.RunID, "completed")
			f.expectNoRolledBackTests(t, run)
			if f.runner.executionPlanRunMaterializationHeld(result.RunID, f.term) {
				t.Fatal("materialization hold outlived the final transition")
			}
		})
	}
}

// A materialization this process began under an earlier term is not shielded
// from the next term's recovery: its writes are fenced, so only that recovery
// can close the run. The old materializer must then step aside without
// rolling the recovered run back, and answer with the run, which executes
// (review round 4, M1: before, it answered errNotExecutionLeader).
func TestParallelMaterializationOfAnEndedTermIsRecoveredByTheNextTerm(t *testing.T) {
	f := newPlanGateFixture(t)
	plan := f.saveParallelPlan(t, "parallel-rotated", 1)
	var next executionLeaseTerm
	var passErr error
	f.runner.parallelPlanBeforeFinalTransitionHook = func(runID string) {
		if !f.leadership.rotateExecutionTerm(context.Background(), f.term.generation, f.term.ownerID, nil) {
			t.Error("term rotation did not commit")
			return
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			term, err := f.runner.captureExecutionLeaseTerm()
			if err == nil && term != f.term {
				next = term
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if next == (executionLeaseTerm{}) {
			t.Error("the rotated term was never admitted")
			return
		}
		if !f.runner.executionPlanRunMaterializationHeld(runID, f.term) || f.runner.executionPlanRunMaterializationHeld(runID, next) {
			t.Error("the hold must belong to the term the materialization started under")
		}
		passErr = f.runner.recoverSequentialExecutionPlanRunsWithTerm(next)
	}
	result, err := f.runner.materializeAndRunExecutionPlan(plan, "", "", "")
	if err != nil {
		t.Fatalf("materialize across a term rotation = %v, want the run the next term finished", err)
	}
	if next == (executionLeaseTerm{}) {
		t.FailNow()
	}
	if result == nil || result.RunID == "" || result.Status != "completed" {
		t.Fatalf("materialize across a term rotation answered %+v, want the run as the next term completed it", result)
	}
	if passErr != nil && !errors.Is(passErr, errNoUsableGenerator) {
		t.Fatalf("recovery under the rotated term: %v", passErr)
	}
	runs, err := f.store.ListExecutionPlanRuns(plan.ID, 0, 0)
	if err != nil || len(runs) != 1 {
		t.Fatalf("plan runs = %+v (%v), want exactly one", runs, err)
	}
	run := f.expectRunStatus(t, runs[0].ID, "completed")
	f.expectNoRolledBackTests(t, run)
}

func TestExecutionPlanRunMaterializationHoldIsCountedPerTermAndIdempotent(t *testing.T) {
	tr := &TestRunner{}
	termA := executionLeaseTerm{ownerID: "a", generation: 1}
	termB := executionLeaseTerm{ownerID: "a", generation: 2}
	first := tr.holdExecutionPlanRunMaterialization(" run-1 ", termA)
	second := tr.holdExecutionPlanRunMaterialization("run-1", termA)
	if !tr.executionPlanRunMaterializationHeld("run-1", termA) {
		t.Fatal("run-1 not held under its term")
	}
	if tr.executionPlanRunMaterializationHeld("run-1", termB) || tr.executionPlanRunMaterializationHeld("run-2", termA) {
		t.Fatal("a hold must cover only its own run and term")
	}
	first()
	first()
	if !tr.executionPlanRunMaterializationHeld("run-1", termA) {
		t.Fatal("a repeated release dropped the second hold")
	}
	second()
	if tr.executionPlanRunMaterializationHeld("run-1", termA) || len(tr.planMaterializing) != 0 {
		t.Fatalf("holds left after every release: %+v", tr.planMaterializing)
	}
	tr.holdExecutionPlanRunMaterialization("", termA)()
	if len(tr.planMaterializing) != 0 {
		t.Fatal("an empty run id was registered")
	}
}

// Releasing the hold makes the run recoverable again: an anchor whose
// materialization ended without its final transition is closed by the next
// pass of the same term, as after a crash.
func TestParallelAnchorIsRecoveredOnceItsMaterializationHoldIsReleased(t *testing.T) {
	f := newPlanGateFixture(t)
	runID := "exec-plan-run-parallel-abandoned"
	testID := executionPlanEntryTestID(runID, 0, 1)
	key := executionPlanEntryMaterializationKey(runID, 0, 1)
	now := time.Now().UTC()
	release := f.runner.holdExecutionPlanRunMaterialization(runID, f.term)
	anchor := &storage.ExecutionPlanRun{
		ID: runID, PlanID: "parallel-abandoned-plan", ProjectID: "plan-gate-project", RunMode: "parallel", Status: "running",
		Entries:   []storage.ExecutionPlanRunEntry{{Order: 1, ScenarioID: "scenario-a", TestID: testID, Status: "pending", RunName: "Abandoned", MaterializationKey: key}},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(anchor, f.term); err != nil || !created {
		t.Fatalf("create anchor = (%v, %v)", created, err)
	}
	f.stage(t, testID, key)
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery while held: %v", err)
	}
	f.expectRunStatus(t, runID, "running")
	release()
	_ = f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term)
	run := f.expectRunStatus(t, runID, "completed")
	if run.Entries[0].Status != "created" || run.Entries[0].TestID != testID {
		t.Fatalf("recovered entry = %+v, want created", run.Entries[0])
	}
}

// A sequential start holds its run from the anchor write until its state is
// registered; a recovery pass of the same term in that window must not
// rehydrate and launch the run a second time.
func TestSequentialRunHeldByItsStartIsNotRehydratedByRecovery(t *testing.T) {
	f := newPlanGateFixture(t)
	scenarioID := f.storePlanGateScenario(t)
	now := time.Now().UTC()
	runID := "exec-plan-run-sequential-held"
	release := f.runner.holdExecutionPlanRunMaterialization(runID, f.term)
	run := &storage.ExecutionPlanRun{
		ID: runID, PlanID: "sequential-held-plan", ProjectID: "plan-gate-project", RunMode: "sequential", Status: "running",
		Entries:   []storage.ExecutionPlanRunEntry{{Order: 0, ScenarioID: scenarioID, Status: "pending", RunName: "Held", MaterializationKey: executionPlanEntryMaterializationKey(runID, 0, 0)}},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(run, f.term); err != nil || !created {
		t.Fatalf("create anchor = (%v, %v)", created, err)
	}
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery while held: %v", err)
	}
	f.runner.seqMu.Lock()
	_, rehydrated := f.runner.seqPlanRuns[runID]
	f.runner.seqMu.Unlock()
	if rehydrated {
		t.Fatal("recovery rehydrated a run its start still holds")
	}
	if stored := f.expectRunStatus(t, runID, "running"); stored.Entries[0].Status != "pending" {
		t.Fatalf("held run entry = %+v, want still pending", stored.Entries[0])
	}
	release()
	// Unheld, the run is an interrupted one and recovery launches its entry
	// (the start is deferred: no generator is usable).
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil && !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("recovery after release: %v", err)
	}
	if stored := f.expectRunStatus(t, runID, "running"); stored.Entries[0].Status != "running" || stored.Entries[0].TestID == "" {
		t.Fatalf("released run entry = %+v, want claimed by recovery", stored.Entries[0])
	}
}

// A schedule sweep that finds its occurrence's run held by a materialization of
// this term leaves both alone instead of closing the run as interrupted.
func TestScheduleOccurrenceRecoveryLeavesAHeldParallelRunAlone(t *testing.T) {
	f := newPlanGateFixture(t)
	runID := "exec-plan-run-scheduled-held"
	now := time.Now().UTC()
	release := f.runner.holdExecutionPlanRunMaterialization(runID, f.term)
	defer release()
	anchor := &storage.ExecutionPlanRun{
		ID: runID, PlanID: "scheduled-held-plan", ProjectID: "plan-gate-project", RunMode: "parallel", Status: "running",
		Entries:   []storage.ExecutionPlanRunEntry{{Order: 0, ScenarioID: "scenario-a", Status: "pending"}},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(anchor, f.term); err != nil || !created {
		t.Fatalf("create anchor = (%v, %v)", created, err)
	}
	schedule := &storage.ExecutionPlanSchedule{ID: "scheduled-held", PlanID: anchor.PlanID, ProjectID: anchor.ProjectID}
	occurrence := &storage.ExecutionPlanScheduleOccurrence{ID: "scheduled-held-occurrence", ScheduleID: schedule.ID, PlanID: anchor.PlanID, Status: "materializing", RunID: runID}
	if err := f.runner.recoverExecutionPlanScheduleOccurrence(schedule, occurrence, now, f.term); err != nil {
		t.Fatalf("occurrence recovery of a held run: %v", err)
	}
	f.expectRunStatus(t, runID, "running")
	if occurrence.Status != "materializing" {
		t.Fatalf("occurrence = %+v, want untouched", occurrence)
	}
}

// When the final transition's outcome is unknown the record retry owns the
// run's next write, so the hold moves to it and lasts until it exits.
func TestExecutionPlanRunRecordRetryKeepsTheHoldUntilItExits(t *testing.T) {
	f := newPlanGateFixture(t)
	runID := "exec-plan-run-record-hold"
	now := time.Now().UTC()
	anchor := &storage.ExecutionPlanRun{
		ID: runID, PlanID: "record-hold-plan", ProjectID: "plan-gate-project", RunMode: "parallel", Status: "running",
		Entries:   []storage.ExecutionPlanRunEntry{{Order: 0, ScenarioID: "scenario-a", Status: "skipped"}},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(anchor, f.term); err != nil || !created {
		t.Fatalf("create anchor = (%v, %v)", created, err)
	}
	final := cloneExecutionPlanRunRecord(anchor)
	final.Status, final.TransitionToken, final.CompletedAt = "completed", "", &now
	committed := make(chan struct{})
	f.runner.enqueueExecutionPlanRunRecordRetryHoldingWithTerm(final, func() { close(committed) }, f.term, f.runner.holdExecutionPlanRunMaterialization(runID, f.term))
	if !f.runner.executionPlanRunMaterializationHeld(runID, f.term) {
		t.Fatal("the record retry does not hold the run while it is pending")
	}
	select {
	case <-committed:
	case <-time.After(5 * time.Second):
		t.Fatal("the record retry never committed")
	}
	waitForCondition(t, 5*time.Second, func() bool {
		return !f.runner.executionPlanRunMaterializationHeld(runID, f.term)
	}, "the record retry to release its hold")
	f.expectRunStatus(t, runID, "completed")

	// A retry that cannot start releases the hold at once.
	ended := executionLeaseTerm{ownerID: f.term.ownerID, generation: f.term.generation + 100}
	released := false
	f.runner.enqueueExecutionPlanRunRecordRetryHoldingWithTerm(final, nil, ended, func() { released = true })
	if !released {
		t.Fatal("a retry that never started kept its hold")
	}
}

func (f *planGateFixture) saveSequentialPlan(t *testing.T, id string, entries int) *storage.ExecutionPlan {
	t.Helper()
	scenarioID := f.storePlanGateScenario(t)
	now := time.Now().UTC()
	plan := &storage.ExecutionPlan{ID: id, ProjectID: "plan-gate-project", Name: "Sequential " + id, RunMode: "sequential", CreatedAt: now, UpdatedAt: now}
	for i := 0; i < entries; i++ {
		plan.Entries = append(plan.Entries, storage.ExecutionPlanEntry{Order: i, ScenarioID: scenarioID})
	}
	if saved, err := f.store.SaveExecutionPlanIfLeaseTermHeld(plan, executionLeaseName, f.term.ownerID, f.term.generation); err != nil || !saved {
		t.Fatalf("save plan = (%v, %v)", saved, err)
	}
	return plan
}

// rotateTerm rotates the execution term in place and returns the new one,
// once it is admitted. permitted names active tests the rotation may leave
// running.
func (f *planGateFixture) rotateTerm(t *testing.T, permitted ...string) executionLeaseTerm {
	t.Helper()
	if !f.leadership.rotateExecutionTerm(context.Background(), f.term.generation, f.term.ownerID, permitted) {
		t.Fatal("term rotation did not commit")
	}
	var next executionLeaseTerm
	waitForCondition(t, 5*time.Second, func() bool {
		term, err := f.runner.captureExecutionLeaseTerm()
		next = term
		return err == nil && term != f.term
	}, "the rotated term to be admitted")
	return next
}

func (f *planGateFixture) sequentialState(runID string) *seqPlanRunState {
	f.runner.seqMu.Lock()
	defer f.runner.seqMu.Unlock()
	return f.runner.seqPlanRuns[runID]
}

// A sequential start whose term ends between its anchor write and its
// in-memory registration must not register the run under the ended term:
// such state is never advanced (its writes are fenced) and, before the fix,
// made the next term's recovery skip the run, which then stayed running until
// a restart. (The other order, the next term recovering the run before the
// start registers, was refused by the start before that fix too, so it is not
// tested here.)
//
// The next term resumes the run, so the start answers with it: an error would
// tell the caller the run failed while it executes (review round 4, M1).
func TestSequentialStartAcrossATermRotationIsResumedByTheNextTerm(t *testing.T) {
	f := newPlanGateFixture(t)
	plan := f.saveSequentialPlan(t, "sequential-rotated-registered-first", 1)
	runID := "exec-plan-run-sequential-rotated-registered-first"
	var next executionLeaseTerm
	f.runner.sequentialPlanBeforeRegisterHook = func(string) { next = f.rotateTerm(t) }
	run, err := f.runner.startExecutionPlanRunWithIDAndTerm(plan, "", "", "", runID, f.term)
	if err != nil {
		t.Fatalf("start across a rotation = %v, want the run (the next term resumes it)", err)
	}
	if run == nil || run.ID != runID || run.Status != "running" {
		t.Fatalf("start across a rotation answered %+v, want the running run", run)
	}
	if st := f.sequentialState(runID); st != nil && st.leaseTerm == f.term {
		t.Fatal("the start registered its run under the ended term")
	}
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(next); err != nil && !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("recovery under the rotated term: %v", err)
	}
	if stored := f.expectRunStatus(t, runID, "running"); stored.Entries[0].Status != "running" || stored.Entries[0].TestID == "" {
		t.Fatalf("entry after the rotated term's recovery = %+v, want claimed", stored.Entries[0])
	}
}

// A sequential run this process started (and registered) before an in-place
// rotation is taken over by the next term's recovery; before the fix its
// ended-term state was skipped, and its test's terminal hook no longer
// advanced the run.
func TestSequentialRunRegisteredBeforeARotationIsResumedByTheNextTerm(t *testing.T) {
	for _, tc := range []struct {
		name string
		take func(f *planGateFixture, runID string, next executionLeaseTerm) error
	}{
		{name: "recovery pass", take: func(f *planGateFixture, _ string, next executionLeaseTerm) error {
			return f.runner.recoverSequentialExecutionPlanRunsWithTerm(next)
		}},
		{name: "rehydration replaces the ended term's state", take: func(f *planGateFixture, runID string, next executionLeaseTerm) error {
			run, err := f.store.GetExecutionPlanRun(runID)
			if err != nil {
				return err
			}
			action, claimed, err := f.runner.rehydrateSequentialExecutionPlanRun(run, next)
			if err != nil {
				return err
			}
			if !claimed {
				return errors.New("rehydration did not claim the run")
			}
			f.runner.finishSequentialRecoveryAction(action.runID, next)
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanGateFixture(t)
			f.closed.Store(false)
			plan := f.saveSequentialPlan(t, "sequential-before-rotation-"+strings.ReplaceAll(tc.name, " ", "-"), 2)
			runID := "exec-plan-run-before-rotation-" + strings.ReplaceAll(tc.name, " ", "-")
			if _, err := f.runner.startExecutionPlanRunWithIDAndTerm(plan, "", "", "", runID, f.term); err != nil {
				t.Fatalf("start: %v", err)
			}
			testID := executionPlanEntryTestID(runID, 0, 0)
			f.expectStarted(t, testID)
			if st := f.sequentialState(runID); st == nil || st.leaseTerm != f.term {
				t.Fatalf("run state before the rotation = %+v", st)
			}
			next := f.rotateTerm(t, testID)
			if _, ok := f.runner.executionPlanTestLeaseTerm(testID); ok {
				t.Fatal("the ended term still owns the test")
			}
			if err := tc.take(f, runID, next); err != nil {
				t.Fatalf("take over under the rotated term: %v", err)
			}
			if st := f.sequentialState(runID); st == nil || st.leaseTerm != next || st.cursor != 0 {
				t.Fatalf("run state after the take-over = %+v, want the rotated term's at entry 0", st)
			}
			if term, ok := f.runner.executionPlanTestLeaseTerm(testID); !ok || term != next {
				t.Fatalf("test lease term = (%+v, %v), want the rotated term", term, ok)
			}
		})
	}
}

// Late cleanup by a pass of an ended term never drops the state a later
// term registered.
func TestEndedTermRecoveryCleanupLeavesTheCurrentTermsStateAlone(t *testing.T) {
	tr := &TestRunner{seqPlanRuns: map[string]*seqPlanRunState{}, seqPlanByTest: map[string]string{}}
	ended := executionLeaseTerm{ownerID: "a", generation: 1}
	current := executionLeaseTerm{ownerID: "a", generation: 2}
	tr.seqPlanRuns["run-1"] = &seqPlanRunState{runID: "run-1", leaseTerm: current, recovering: true}
	tr.seqPlanByTest["test-1"] = "run-1"
	tr.finishSequentialRecoveryAction("run-1", ended)
	tr.discardRehydratedSequentialPlanRun("run-1", ended)
	st := tr.seqPlanRuns["run-1"]
	if st == nil || !st.recovering || tr.seqPlanByTest["test-1"] != "run-1" {
		t.Fatalf("state after an ended term's cleanup = %+v, mapping %v", st, tr.seqPlanByTest)
	}
	tr.finishSequentialRecoveryAction("run-1", current)
	if st.recovering {
		t.Fatal("the owning term could not finish its recovery")
	}
	tr.discardRehydratedSequentialPlanRun("run-1", current)
	if len(tr.seqPlanRuns) != 0 || len(tr.seqPlanByTest) != 0 {
		t.Fatalf("state left after the owning term discarded it: %+v %v", tr.seqPlanRuns, tr.seqPlanByTest)
	}
}

// A materialization that gives up with its anchor still running (here its
// final transition and rollback both lose to another write, and the record
// retry it hands the rollback to exits on the conflict) asks for a recovery
// pass once its hold is gone. Before the fix a same-term pass that skipped
// the held run had already ended, and the anchor stayed running.
//
// The caller was told the run failed, so the pass rolls it back: before that
// fix it found the rolled-back tests by their keys, counted every entry
// created, completed the run and handed its tests to the queue.
func TestParallelMaterializationThatGivesUpAsksForARecoveryPass(t *testing.T) {
	f := newPlanGateFixture(t)
	// Generators are usable: a run handed to the queue would start.
	f.closed.Store(false)
	writes := f.recordRunWrites()
	plan := f.saveParallelPlan(t, "parallel-gives-up", 2)
	var passErr error
	f.runner.parallelPlanBeforeFinalTransitionHook = func(runID string) {
		// A same-term pass while the run is held skips it.
		passErr = f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term)
		run, err := f.store.GetExecutionPlanRun(runID)
		if err != nil || run == nil {
			t.Errorf("load anchor: %+v (%v)", run, err)
			return
		}
		run.UpdatedAt = time.Now().UTC()
		run.TransitionToken = ""
		if err := f.runner.persistExecutionPlanRunDurableWithTerm(run, f.term); err != nil {
			t.Errorf("concurrent anchor write: %v", err)
		}
	}
	_, err := f.runner.materializeAndRunExecutionPlan(plan, "", "", "")
	if err == nil {
		t.Fatal("materialization whose final transition conflicted succeeded")
	}
	if passErr != nil {
		t.Fatalf("recovery pass while held: %v", passErr)
	}
	runs, listErr := f.store.ListExecutionPlanRuns(plan.ID, 0, 0)
	if listErr != nil || len(runs) != 1 {
		t.Fatalf("plan runs = %+v (%v), want exactly one", runs, listErr)
	}
	runID := runs[0].ID
	waitForCondition(t, 5*time.Second, func() bool {
		run, err := f.store.GetExecutionPlanRun(runID)
		return err == nil && run != nil && run.Status != "running"
	}, "a recovery pass to close the abandoned anchor")
	if f.runner.executionPlanRunMaterializationHeld(runID, f.term) {
		t.Fatal("the hold outlived the record retry")
	}
	writes.expectNeverCompleted(t, runID)
	f.expectRolledBack(t, runID)
}

// runWriteRecorder records the status of every run write that committed.
type runWriteRecorder struct {
	*storage.SQLiteStore
	mu       sync.Mutex
	statuses map[string][]string
}

func (s *runWriteRecorder) CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run *storage.ExecutionPlanRun, expectedRevision int64, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	updated, err := s.SQLiteStore.CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run, expectedRevision, leaseName, leaseOwnerID, leaseGeneration)
	if err == nil && updated {
		s.mu.Lock()
		s.statuses[run.ID] = append(s.statuses[run.ID], run.Status)
		s.mu.Unlock()
	}
	return updated, err
}

func (f *planGateFixture) recordRunWrites() *runWriteRecorder {
	recorder := &runWriteRecorder{SQLiteStore: f.store, statuses: make(map[string][]string)}
	f.runner.execPlanRunStore = recorder
	return recorder
}

// expectNeverCompleted checks that runID was never recorded completed, not
// even before a later write failed it (a completed write consumes the run's
// approval, records its schedule occurrence materialized and announces it).
func (s *runWriteRecorder) expectNeverCompleted(t *testing.T, runID string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, status := range s.statuses[runID] {
		if status == "completed" {
			t.Fatalf("run %s was recorded completed (writes %v)", runID, s.statuses[runID])
		}
	}
}

// expectRolledBack checks that a parallel run ended failed with no entry
// created, every staged test ended FAILED, and nothing was started.
func (f *planGateFixture) expectRolledBack(t *testing.T, runID string) {
	t.Helper()
	run := f.expectRunStatus(t, runID, "failed")
	for _, entry := range run.Entries {
		if entry.Status != "failed" {
			t.Fatalf("entry %+v of a rolled-back run, want failed", entry)
		}
		if record, err := f.store.GetTest(entry.TestID); err == nil && record != nil && record.Status != "FAILED" {
			t.Fatalf("staged test %s of a rolled-back run = %s, want FAILED", entry.TestID, record.Status)
		}
	}
	select {
	case id := <-f.backend.called:
		t.Fatalf("a rolled-back run started %s", id)
	case <-time.After(200 * time.Millisecond):
	}
	if f.runner.parallelMaterializationAbandoned(runID) {
		t.Fatal("the abandonment mark outlived the run's rollback")
	}
}

// parallelAnchor writes a running parallel anchor whose entries are pending
// with their deterministic test ids, as a materialization leaves it before
// its final transition.
func (f *planGateFixture) parallelAnchor(t *testing.T, runID string, entries int) *storage.ExecutionPlanRun {
	t.Helper()
	scenarioID := f.storePlanGateScenario(t)
	now := time.Now().UTC()
	anchor := &storage.ExecutionPlanRun{
		ID: runID, PlanID: runID + "-plan", ProjectID: "plan-gate-project", RunMode: "parallel", Status: "running",
		CreatedAt: now, UpdatedAt: now,
	}
	for i := 0; i < entries; i++ {
		anchor.Entries = append(anchor.Entries, storage.ExecutionPlanRunEntry{
			Order: i, ScenarioID: scenarioID, Status: "pending", RunName: "Anchored",
			TestID: executionPlanEntryTestID(runID, i, i), MaterializationKey: executionPlanEntryMaterializationKey(runID, i, i),
		})
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(anchor, f.term); err != nil || !created {
		t.Fatalf("create anchor = (%v, %v)", created, err)
	}
	return anchor
}

// A materialization that gives up inside its entry loop (a test it created
// fails its post-create check and cannot be ended) returns an error with that
// test still QUEUED and the later entries never created. Before the fix the
// recovery pass it asks for created the remaining tests, completed the run
// and started all of them, although the caller was told the run failed and
// may retry it under a new run id.
func TestRecoveryRollsBackAParallelMaterializationThisProcessAbandoned(t *testing.T) {
	f := newPlanGateFixture(t)
	f.closed.Store(false)
	writes := f.recordRunWrites()
	runID := "exec-plan-run-parallel-abandoned-in-loop"
	anchor := f.parallelAnchor(t, runID, 2)
	first := anchor.Entries[0]
	f.stage(t, first.TestID, first.MaterializationKey)
	f.runner.markParallelMaterializationAbandoned(runID)
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery of an abandoned materialization: %v", err)
	}
	f.expectRolledBack(t, runID)
	run := f.expectRunStatus(t, runID, "failed")
	if run.Entries[0].Detail != abandonedParallelMaterializationDetail || run.TransitionToken != interruptedParallelExecutionPlanTransitionToken {
		t.Fatalf("rolled-back run = %+v, want the abandonment detail and the interrupted token", run)
	}
	if status := f.storedStatus(t, first.TestID); status != "FAILED" {
		t.Fatalf("the abandoned entry's QUEUED test = %s, want FAILED", status)
	}
	if _, ok := f.runner.GetTestSummary(anchor.Entries[1].TestID); ok {
		t.Fatal("recovery created a test for an entry the abandoned materialization never reached")
	}
	writes.expectNeverCompleted(t, runID)
}

// Without an abandonment mark (a materialization of another process), a
// staged test that has already ended was ended by its materialization: its
// entry fails instead of being counted as created.
func TestParallelRecoveryDoesNotCountAnEndedStagedTestAsCreated(t *testing.T) {
	f := newPlanGateFixture(t)
	writes := f.recordRunWrites()
	runID := "exec-plan-run-parallel-ended-staged-test"
	anchor := f.parallelAnchor(t, runID, 1)
	entry := anchor.Entries[0]
	f.stage(t, entry.TestID, entry.MaterializationKey)
	if err := f.runner.failExecutionPlanStagedTestWithTerm(entry.TestID, "rolled back by its materialization", f.term, entry.MaterializationKey); err != nil {
		t.Fatalf("end the staged test: %v", err)
	}
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery: %v", err)
	}
	run := f.expectRunStatus(t, runID, "failed")
	if run.Entries[0].Status != "failed" || run.Entries[0].Detail != "rolled back by its materialization" {
		t.Fatalf("entry of an ended staged test = %+v, want failed with the test's error", run.Entries[0])
	}
	writes.expectNeverCompleted(t, runID)
}

// heldOnReadRunStore takes a materialization hold on the run the first time it
// is read, as a materialization that starts between occurrence recovery's
// first hold check and its read of the run would.
type heldOnReadRunStore struct {
	*storage.SQLiteStore
	runner  *TestRunner
	runID   string
	term    executionLeaseTerm
	release func()
}

func (s *heldOnReadRunStore) GetExecutionPlanRun(id string) (*storage.ExecutionPlanRun, error) {
	if id == s.runID && s.release == nil {
		s.release = s.runner.holdExecutionPlanRunMaterialization(id, s.term)
	}
	return s.SQLiteStore.GetExecutionPlanRun(id)
}

func TestScheduleOccurrenceRecoveryRechecksTheHoldAfterReadingTheRun(t *testing.T) {
	f := newPlanGateFixture(t)
	runID := "exec-plan-run-scheduled-held-late"
	now := time.Now().UTC()
	anchor := &storage.ExecutionPlanRun{
		ID: runID, PlanID: "scheduled-held-late-plan", ProjectID: "plan-gate-project", RunMode: "parallel", Status: "running",
		Entries:   []storage.ExecutionPlanRunEntry{{Order: 0, ScenarioID: "scenario-a", Status: "pending"}},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(anchor, f.term); err != nil || !created {
		t.Fatalf("create anchor = (%v, %v)", created, err)
	}
	store := &heldOnReadRunStore{SQLiteStore: f.store, runner: f.runner, runID: runID, term: f.term}
	f.runner.execPlanRunStore = store
	defer func() {
		f.runner.execPlanRunStore = f.store
		if store.release != nil {
			store.release()
		}
	}()
	schedule := &storage.ExecutionPlanSchedule{ID: "scheduled-held-late", PlanID: anchor.PlanID, ProjectID: anchor.ProjectID}
	occurrence := &storage.ExecutionPlanScheduleOccurrence{ID: "scheduled-held-late-occurrence", ScheduleID: schedule.ID, PlanID: anchor.PlanID, Status: "materializing", RunID: runID}
	if err := f.runner.recoverExecutionPlanScheduleOccurrence(schedule, occurrence, now, f.term); err != nil {
		t.Fatalf("occurrence recovery of a run held after the first check: %v", err)
	}
	if store.release == nil {
		t.Fatal("the run was never read")
	}
	f.expectRunStatus(t, runID, "running")
	if occurrence.Status != "materializing" {
		t.Fatalf("occurrence = %+v, want untouched", occurrence)
	}
}

// sequentialRunAwaitingAdvance anchors a running sequential row whose first
// entry is complete and whose second is still pending, as a run whose
// advancement retry has not launched its next entry yet leaves it.
func (f *planGateFixture) sequentialRunAwaitingAdvance(t *testing.T, runID string) {
	t.Helper()
	scenarioID := f.storePlanGateScenario(t)
	now := time.Now().UTC()
	run := &storage.ExecutionPlanRun{
		ID: runID, PlanID: runID + "-plan", ProjectID: "plan-gate-project", RunMode: "sequential", Status: "running",
		Entries: []storage.ExecutionPlanRunEntry{
			{Order: 0, ScenarioID: scenarioID, Status: "complete", RunName: "Awaiting", MaterializationKey: executionPlanEntryMaterializationKey(runID, 0, 0)},
			{Order: 1, ScenarioID: scenarioID, Status: "pending", RunName: "Awaiting", MaterializationKey: executionPlanEntryMaterializationKey(runID, 1, 1)},
		},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(run, f.term); err != nil || !created {
		t.Fatalf("create anchor = (%v, %v)", created, err)
	}
}

// provisionalState registers runID's state under term as the acquire-time
// recovery pass leaves it while admission is still closed.
func (f *planGateFixture) provisionalState(t *testing.T, runID string, term executionLeaseTerm) {
	t.Helper()
	run, err := f.store.GetExecutionPlanRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	action, claimed, err := f.runner.rehydrateSequentialExecutionPlanRun(run, term)
	if err != nil || !claimed {
		t.Fatalf("rehydrate = (%v, %v)", claimed, err)
	}
	f.runner.finishSequentialRecoveryAction(action.runID, term)
}

// Retry workers are keyed by their term. Before the fix an ended term's
// advancement worker, still sleeping after an in-place rotation, made the
// next term's on-admit recovery skip the run as retry-owned; the worker then
// woke, found its term ended and exited, and the run stayed running with
// nothing driving it. The same key also refused the next term's own retry.
func TestAnEndedTermsRetryWorkerDoesNotOwnTheRunUnderTheNextTerm(t *testing.T) {
	t.Run("on-admit recovery resumes the run", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-run-ended-term-retry-recovery"
		f.sequentialRunAwaitingAdvance(t, runID)
		endedKey := executionPlanRunAdvanceRetryKey(runID, f.term)
		if !f.runner.beginExecutionPlanRetry(endedKey) {
			t.Fatal("could not register the ended term's worker")
		}
		defer f.runner.endExecutionPlanRetry(endedKey)
		next := f.rotateTerm(t)
		f.provisionalState(t, runID, next)
		if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(next); err != nil {
			t.Fatalf("on-admit recovery: %v", err)
		}
		f.expectStarted(t, executionPlanEntryTestID(runID, 1, 1))
		if stored := f.expectRunStatus(t, runID, "running"); stored.Entries[1].Status != "running" {
			t.Fatalf("next entry after on-admit recovery = %+v, want running", stored.Entries[1])
		}
	})
	t.Run("the next term's own retry is not refused", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-run-ended-term-retry-advance"
		f.sequentialRunAwaitingAdvance(t, runID)
		finishedTest := "ended-term-finished-test"
		for _, key := range []string{executionPlanRunAdvanceRetryKey(runID, f.term), executionPlanTestAdvanceRetryKey(finishedTest, f.term)} {
			if !f.runner.beginExecutionPlanRetry(key) {
				t.Fatalf("could not register the ended term's worker %s", key)
			}
			defer f.runner.endExecutionPlanRetry(key)
		}
		next := f.rotateTerm(t)
		f.provisionalState(t, runID, next)
		action := sequentialPlanRecoveryAction{runID: runID, leaseTerm: next, test: &ManagedTest{ID: finishedTest}}
		if f.runner.sequentialRecoveryActionHasOwnedRetry(action) {
			t.Fatal("the ended term's workers were counted as owning the next term's recovery action")
		}
		f.runner.enqueueExecutionPlanRunAdvanceRetryWithTerm(runID, next)
		f.expectStarted(t, executionPlanEntryTestID(runID, 1, 1))
	})
}

// flakyLeaseReadStore fails the execution lease read the runner makes to
// confirm a term: failNext times, or while failing is set.
type flakyLeaseReadStore struct {
	*storage.SQLiteStore
	failNext atomic.Int32
	failing  atomic.Bool
}

func (s *flakyLeaseReadStore) GetSchedulerLease(name string) (*storage.SchedulerLease, error) {
	if s.failing.Load() || s.failNext.Add(-1) >= 0 {
		return nil, errors.New("injected lease read failure")
	}
	return s.SQLiteStore.GetSchedulerLease(name)
}

func (f *planGateFixture) flakyLeaseReads() *flakyLeaseReadStore {
	store := &flakyLeaseReadStore{SQLiteStore: f.store}
	f.runner.scenarioStore = store
	return store
}

// A lease read that fails when a sequential start registers its run is not
// proof that the term ended. Before the fix the start returned 503 and
// released its hold while the term was still current, and nothing came back
// for the running anchor.
func TestSequentialStartThatCannotConfirmItsTermAtRegistration(t *testing.T) {
	t.Run("a read that fails once does not refuse the start", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		store := f.flakyLeaseReads()
		plan := f.saveSequentialPlan(t, "sequential-lease-read-once", 1)
		runID := "exec-plan-run-lease-read-once"
		f.runner.sequentialPlanBeforeRegisterHook = func(string) { store.failNext.Store(1) }
		if _, err := f.runner.startExecutionPlanRunWithIDAndTerm(plan, "", "", "", runID, f.term); err != nil {
			t.Fatalf("start with one failed lease read: %v", err)
		}
		f.expectStarted(t, executionPlanEntryTestID(runID, 0, 0))
	})
	// Review round 4, M1: the run a start cannot register is still launched,
	// by the recovery pass the start asks for, so the start answers with the
	// run. Before the fix it answered errNotExecutionLeader (a 503 the caller
	// retries under a new run id) while that pass launched the run anyway.
	t.Run("an unregistered start hands the run to recovery and answers with it", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		store := f.flakyLeaseReads()
		plan := f.saveSequentialPlan(t, "sequential-lease-unreadable", 1)
		runID := "exec-plan-run-lease-unreadable"
		f.runner.sequentialPlanBeforeRegisterHook = func(string) { store.failing.Store(true) }
		run, err := f.runner.startExecutionPlanRunWithIDAndTerm(plan, "", "", "", runID, f.term)
		if err != nil {
			t.Fatalf("start while the lease cannot be read = %v, want the run", err)
		}
		if run == nil || run.ID != runID || run.Status != "running" || run.Entries[0].Status != "pending" {
			t.Fatalf("start while the lease cannot be read answered %+v, want the running anchor", run)
		}
		if f.runner.executionPlanRunMaterializationHeld(runID, f.term) {
			t.Fatal("the refused start kept its hold")
		}
		store.failing.Store(false)
		f.expectStarted(t, executionPlanEntryTestID(runID, 0, 0))
		if st := f.sequentialState(runID); st == nil || st.leaseTerm != f.term {
			t.Fatalf("run state after recovery = %+v, want this term's", st)
		}
	})
	// Review round 4, L3: the registration rereads the lease with a backoff
	// of up to about 1.5 s, not three reads 10 ms apart, so a read that fails
	// for a few hundred milliseconds (a SQLite busy lock, a PostgreSQL blip)
	// does not hand the start to recovery: the start launches its own run.
	t.Run("a lease read that fails for a few hundred milliseconds does not refuse the start", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		store := f.flakyLeaseReads()
		plan := f.saveSequentialPlan(t, "sequential-lease-read-blip", 1)
		runID := "exec-plan-run-lease-read-blip"
		f.runner.sequentialPlanBeforeRegisterHook = func(string) { store.failNext.Store(5) }
		run, err := f.runner.startExecutionPlanRunWithIDAndTerm(plan, "", "", "", runID, f.term)
		if err != nil {
			t.Fatalf("start with five failed lease reads: %v", err)
		}
		if run == nil || run.Entries[0].Status != "running" || run.Entries[0].TestID == "" {
			t.Fatalf("start with five failed lease reads answered %+v, want its first entry launched by the start", run)
		}
		if st := f.sequentialState(runID); st == nil || st.rehydrated {
			t.Fatalf("run state = %+v, want the start's own registration", st)
		}
		f.expectStarted(t, executionPlanEntryTestID(runID, 0, 0))
	})
}

// stateSwapRunStore fails the write that records an entry's failure and, as
// if the next term's recovery had just replaced the run's state from its
// durable row, installs replacement first. The write runs with seqMu held.
type stateSwapRunStore struct {
	*storage.SQLiteStore
	runner      *TestRunner
	runID       string
	replacement *seqPlanRunState
	swapped     bool
}

func (s *stateSwapRunStore) CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run *storage.ExecutionPlanRun, expectedRevision int64, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	if run.ID == s.runID && !s.swapped {
		for _, entry := range run.Entries {
			if entry.Status == "failed" {
				s.swapped = true
				s.runner.seqPlanRuns[s.runID] = s.replacement
				return false, errors.New("injected failure-record write error")
			}
		}
	}
	return s.SQLiteStore.CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run, expectedRevision, leaseName, leaseOwnerID, leaseGeneration)
}

// When an entry's failure cannot be recorded, the launch rewinds its claim in
// memory. Before the fix it did so in whatever state was registered for the
// run, including state the next term had registered since, rewinding that
// term's cursor and entry (and re-mapping its test) and stalling the run.
func TestAFailedEntryRecordOnlyRewindsItsOwnTermsState(t *testing.T) {
	for _, tc := range []struct {
		name          string
		validScenario bool
	}{
		{name: "the entry's test cannot be created"},
		{name: "the entry's test cannot be started", validScenario: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanGateFixture(t)
			f.closed.Store(false)
			scenarioID := "missing-scenario"
			if tc.validScenario {
				scenarioID = f.storePlanGateScenario(t)
			}
			f.runner.generatorAvailabilityOverride = func() error { return errors.New("injected start refusal") }
			runID := "exec-plan-run-failure-record-" + strings.ReplaceAll(tc.name, " ", "-")
			testID := executionPlanEntryTestID(runID, 0, 0)
			now := time.Now().UTC()
			run := &storage.ExecutionPlanRun{
				ID: runID, PlanID: runID + "-plan", ProjectID: "plan-gate-project", RunMode: "sequential", Status: "running",
				Entries:   []storage.ExecutionPlanRunEntry{{Order: 0, ScenarioID: scenarioID, Status: "pending", RunName: "Rewind", MaterializationKey: executionPlanEntryMaterializationKey(runID, 0, 0)}},
				CreatedAt: now, UpdatedAt: now,
			}
			if created, err := f.runner.createExecutionPlanRunDurableWithTerm(run, f.term); err != nil || !created {
				t.Fatalf("create anchor = (%v, %v)", created, err)
			}
			f.provisionalState(t, runID, f.term)
			otherTerm := executionLeaseTerm{ownerID: f.term.ownerID, generation: f.term.generation + 1}
			replacement := &seqPlanRunState{
				runID: runID, planID: run.PlanID, leaseTerm: otherTerm, status: "running", cursor: 0, timeslotUsed: true,
				statuses: []storage.ExecutionPlanRunEntry{{Order: 0, ScenarioID: scenarioID, Status: "running", TestID: "next-term-test"}},
			}
			swap := &stateSwapRunStore{SQLiteStore: f.store, runner: f.runner, runID: runID, replacement: replacement}
			f.runner.execPlanRunStore = swap
			defer func() { f.runner.execPlanRunStore = f.store }()
			if err := f.runner.launchNextPlanEntryWithTerm(runID, f.term); err == nil {
				t.Fatal("a launch whose failure record was not written succeeded")
			}
			if !swap.swapped {
				t.Fatal("the entry's failure was never recorded")
			}
			f.runner.seqMu.Lock()
			defer f.runner.seqMu.Unlock()
			if replacement.cursor != 0 || !replacement.timeslotUsed || replacement.statuses[0].Status != "running" || replacement.statuses[0].TestID != "next-term-test" {
				t.Fatalf("the next term's state was rewound: cursor %d, timeslotUsed %v, entry %+v", replacement.cursor, replacement.timeslotUsed, replacement.statuses[0])
			}
			if mapped, ok := f.runner.seqPlanByTest[testID]; ok {
				t.Fatalf("the ended term mapped its test %s to run %s in the next term's state", testID, mapped)
			}
		})
	}
}
