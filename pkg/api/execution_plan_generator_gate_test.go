package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Review round 1, M1: execution-plan starts honour the HA-20 start gate. While
// no generator accepts the term an entry's staged test stays QUEUED and is
// re-driven later; it is never failed for it.

type planGateFixture struct {
	runner     *TestRunner
	store      *storage.SQLiteStore
	leadership *executionLeadership
	backend    *executionBackendSpy
	term       executionLeaseTerm
	closed     atomic.Bool
}

func newPlanGateFixture(t *testing.T) *planGateFixture {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "plan-gate.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	leadership := newExecutionLeadership(store, "plan-gate")
	leadership.tick()
	if !leadership.IsAdmitted() {
		t.Fatal("leadership was not admitted")
	}
	t.Cleanup(leadership.relinquish)
	f := &planGateFixture{store: store, leadership: leadership, backend: &executionBackendSpy{called: make(chan string, 8)}}
	f.runner = NewTestRunner(2, NewHub(), store, WithExecutionLeadership(leadership), WithExecutionBackend(f.backend))
	f.closed.Store(true)
	f.runner.generatorAvailabilityOverride = func() error {
		if f.closed.Load() {
			return &noUsableGeneratorError{targets: 2, generation: 1}
		}
		return nil
	}
	const projectID = "plan-gate-project"
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: projectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	storeExecutionPlanTermScript(t, f.runner, "plan-gate-script", projectID)
	if f.term, err = f.runner.captureExecutionLeaseTerm(); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *planGateFixture) stage(t *testing.T, testID, materializationKey string, link ...*TestExecutionPlanLink) {
	t.Helper()
	request := executionPlanTermCreateRequest("staged "+testID, "plan-gate-script", "plan-gate-project")
	request.MaterializationKey = materializationKey
	if len(link) > 0 {
		request.ExecutionPlan = link[0]
	}
	if _, err := f.runner.createTestWithIDAndTerm(request, false, testID, f.term); err != nil {
		t.Fatalf("stage %s: %v", testID, err)
	}
}

func (f *planGateFixture) storedStatus(t *testing.T, testID string) string {
	t.Helper()
	record, err := f.store.GetTest(testID)
	if err != nil {
		t.Fatal(err)
	}
	return record.Status
}

func TestExecutionPlanStartWaitsForAUsableGenerator(t *testing.T) {
	f := newPlanGateFixture(t)
	f.stage(t, "plan-gate-direct", "plan-gate-direct-key")
	if err := f.runner.startExecutionPlanTestWithTerm("plan-gate-direct", f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("plan start with no usable generator = %v, want errNoUsableGenerator", err)
	}
	if status := f.storedStatus(t, "plan-gate-direct"); status != "QUEUED" {
		t.Fatalf("staged test = %s, want QUEUED", status)
	}
	select {
	case id := <-f.backend.called:
		t.Fatalf("backend started %s with no usable generator", id)
	case <-time.After(50 * time.Millisecond):
	}
	f.closed.Store(false)
	if err := f.runner.startExecutionPlanTestWithTerm("plan-gate-direct", f.term); err != nil {
		t.Fatalf("plan start once a generator is usable: %v", err)
	}
}

// materializedParallelRun persists a completed parallel plan run whose one
// entry is "created" with its staged test QUEUED, as materialization leaves
// it just before the queue handoff.
func (f *planGateFixture) materializedParallelRun(t *testing.T, runID string) (*storage.ExecutionPlanRun, string) {
	t.Helper()
	testID := executionPlanEntryTestID(runID, 0, 1)
	key := executionPlanEntryMaterializationKey(runID, 0, 1)
	now := time.Now().UTC()
	plan := &storage.ExecutionPlan{ID: "parallel-gate-plan", ProjectID: "plan-gate-project", Name: "Parallel gate", RunMode: "parallel", CreatedAt: now, UpdatedAt: now}
	if saved, err := f.store.SaveExecutionPlanIfLeaseTermHeld(plan, executionLeaseName, f.term.ownerID, f.term.generation); err != nil || !saved {
		t.Fatalf("save plan = (%v, %v)", saved, err)
	}
	run := &storage.ExecutionPlanRun{
		ID: runID, PlanID: plan.ID, ProjectID: plan.ProjectID, RunMode: "parallel", Status: "running",
		Entries:   []storage.ExecutionPlanRunEntry{{Order: 1, ScenarioID: "scenario-a", TestID: testID, Status: "created", RunName: plan.Name, MaterializationKey: key}},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(run, f.term); err != nil || !created {
		t.Fatalf("persist materialization anchor = (%v, %v)", created, err)
	}
	f.stage(t, testID, key, &TestExecutionPlanLink{PlanID: plan.ID, PlanName: plan.Name, PlanRunID: runID, EntryOrder: 1})
	run.Status = "completed"
	completedAt := atMicrosecond(time.Now().UTC())
	run.UpdatedAt, run.CompletedAt = completedAt, &completedAt
	if err := f.runner.persistExecutionPlanRunDurableWithTerm(run, f.term); err != nil {
		t.Fatalf("persist completed materialization: %v", err)
	}
	return run, testID
}

func (f *planGateFixture) storedEntry(t *testing.T, runID string) (string, storage.ExecutionPlanRunEntry) {
	t.Helper()
	stored, err := f.store.GetExecutionPlanRun(runID)
	if err != nil || stored == nil || len(stored.Entries) != 1 {
		t.Fatalf("load run %s = %+v (%v)", runID, stored, err)
	}
	return stored.Status, stored.Entries[0]
}

func (f *planGateFixture) expectStarted(t *testing.T, testID string) {
	t.Helper()
	select {
	case id := <-f.backend.called:
		if id != testID {
			t.Fatalf("backend started %s, want %s", id, testID)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%s was never started", testID)
	}
}

func TestParallelExecutionPlanAdmissionRetriesWithoutAUsableGenerator(t *testing.T) {
	f := newPlanGateFixture(t)
	run, testID := f.materializedParallelRun(t, "exec-plan-run-parallel-gate")
	err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term)
	if !errors.Is(err, errNoUsableGenerator) || !durableBackgroundRetryable(err) {
		t.Fatalf("parallel admission with no usable generator = %v, want a retryable errNoUsableGenerator", err)
	}
	if status := f.storedStatus(t, testID); status != "QUEUED" {
		t.Fatalf("staged test = %s, want QUEUED", status)
	}
	if status, entry := f.storedEntry(t, run.ID); status != "completed" || entry.Status != "created" || entry.Detail != executionPlanEntryAwaitingGenerator {
		t.Fatalf("durable run after a deferred admission = %s / %+v, want completed / created and marked waiting", status, entry)
	}
	f.closed.Store(false)
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); err != nil {
		t.Fatalf("parallel admission once a generator is usable: %v", err)
	}
	f.expectStarted(t, testID)
	if _, entry := f.storedEntry(t, run.ID); entry.Status != "created" || entry.Detail != "" {
		t.Fatalf("entry after its start = %+v, want created with the waiting marker cleared", entry)
	}
}

// The admission retry is bound to the term that deferred it, and the
// generators refusing that term is what precedes an in-place term rotation
// (HA-20). The entry is re-driven under the rotated term.
func TestParallelExecutionPlanEntryWaitingForAGeneratorIsResumedUnderTheNextTerm(t *testing.T) {
	f := newPlanGateFixture(t)
	run, testID := f.materializedParallelRun(t, "exec-plan-run-parallel-rotation")
	// The ordinary handoff: deferred, with a retry worker bound to this term.
	f.runner.handoffParallelExecutionPlanTestsWithTerm(run, f.term)
	if _, entry := f.storedEntry(t, run.ID); entry.Detail != executionPlanEntryAwaitingGenerator {
		t.Fatalf("entry after a deferred handoff = %+v, want marked waiting", entry)
	}
	if !f.leadership.rotateExecutionTerm(context.Background(), f.term.generation, f.term.ownerID, nil) {
		t.Fatal("term rotation did not commit")
	}
	// The rotated term is admitted once its acquisition callbacks have run.
	var next executionLeaseTerm
	waitForCondition(t, 5*time.Second, func() bool {
		term, err := f.runner.captureExecutionLeaseTerm()
		next = term
		return err == nil && term != f.term
	}, "the rotated term to be admitted")
	// Generators accept the new term; the old term's worker is fenced out.
	f.closed.Store(false)
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(next); err != nil {
		t.Fatalf("plan recovery under the new term: %v", err)
	}
	f.expectStarted(t, testID)
	waitForCondition(t, 5*time.Second, func() bool {
		_, entry := f.storedEntry(t, run.ID)
		return entry.Status == "created" && entry.Detail == ""
	}, "the waiting marker to clear")
}

// A staged parallel test whose handoff was never refused for want of a
// generator is not started by that re-drive.
func TestParallelExecutionPlanResumeLeavesUnmarkedEntriesAlone(t *testing.T) {
	f := newPlanGateFixture(t)
	_, testID := f.materializedParallelRun(t, "exec-plan-run-parallel-unmarked")
	f.closed.Store(false)
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("plan recovery: %v", err)
	}
	select {
	case id := <-f.backend.called:
		t.Fatalf("recovery started %s, whose handoff was never deferred", id)
	case <-time.After(300 * time.Millisecond):
	}
	if status := f.storedStatus(t, testID); status != "QUEUED" {
		t.Fatalf("staged test = %s, want QUEUED", status)
	}
}

// twoEntryParallelRun persists a completed parallel plan run with two
// "created" entries whose staged tests are QUEUED.
func (f *planGateFixture) twoEntryParallelRun(t *testing.T, runID string) (*storage.ExecutionPlanRun, []string) {
	t.Helper()
	now := time.Now().UTC()
	plan := &storage.ExecutionPlan{ID: "parallel-two-plan", ProjectID: "plan-gate-project", Name: "Parallel two", RunMode: "parallel", CreatedAt: now, UpdatedAt: now}
	if saved, err := f.store.SaveExecutionPlanIfLeaseTermHeld(plan, executionLeaseName, f.term.ownerID, f.term.generation); err != nil || !saved {
		t.Fatalf("save plan = (%v, %v)", saved, err)
	}
	ids := []string{executionPlanEntryTestID(runID, 0, 1), executionPlanEntryTestID(runID, 1, 2)}
	keys := []string{executionPlanEntryMaterializationKey(runID, 0, 1), executionPlanEntryMaterializationKey(runID, 1, 2)}
	run := &storage.ExecutionPlanRun{
		ID: runID, PlanID: plan.ID, ProjectID: plan.ProjectID, RunMode: "parallel", Status: "running",
		Entries: []storage.ExecutionPlanRunEntry{
			{Order: 1, ScenarioID: "scenario-a", TestID: ids[0], Status: "created", RunName: plan.Name, MaterializationKey: keys[0]},
			{Order: 2, ScenarioID: "scenario-b", TestID: ids[1], Status: "created", RunName: plan.Name, MaterializationKey: keys[1]},
		},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(run, f.term); err != nil || !created {
		t.Fatalf("persist anchor = (%v, %v)", created, err)
	}
	for i := range ids {
		f.stage(t, ids[i], keys[i], &TestExecutionPlanLink{PlanID: plan.ID, PlanName: plan.Name, PlanRunID: runID, EntryOrder: i + 1})
	}
	run.Status = "completed"
	completedAt := atMicrosecond(time.Now().UTC())
	run.UpdatedAt, run.CompletedAt = completedAt, &completedAt
	if err := f.runner.persistExecutionPlanRunDurableWithTerm(run, f.term); err != nil {
		t.Fatal(err)
	}
	return run, ids
}

// A retry pass for a waiting entry does not judge a sibling admitted by an
// earlier pass: that sibling ending FAILED at run time is its own outcome,
// not an admission failure of the plan run.
func TestParallelExecutionPlanRetryDoesNotRejudgeAdmittedSiblings(t *testing.T) {
	f := newPlanGateFixture(t)
	run, ids := f.twoEntryParallelRun(t, "exec-plan-run-parallel-sibling")
	// The fleet becomes unusable in the middle of the handoff: one start is
	// admitted, the other deferred.
	var calls atomic.Int32
	f.runner.generatorAvailabilityOverride = func() error {
		if calls.Add(1) == 1 {
			return nil
		}
		return &noUsableGeneratorError{targets: 2, generation: 1}
	}
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	var started string
	select {
	case started = <-f.backend.called:
	case <-time.After(5 * time.Second):
		t.Fatal("no entry admitted")
	}
	waiting := ids[0]
	if started == ids[0] {
		waiting = ids[1]
	}
	// The admitted sibling later fails at run time.
	ranAt := time.Now().UTC()
	f.runner.mu.Lock()
	f.runner.tests[started].Status = "FAILED"
	f.runner.tests[started].Error = "threshold breached"
	f.runner.tests[started].StartedAt = &ranAt
	f.runner.mu.Unlock()
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("retry with no usable generator = %v, want a deferral", err)
	}
	stored, err := f.store.GetExecutionPlanRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != "completed" || f.storedStatus(t, waiting) != "QUEUED" {
		t.Fatalf("after the retry: run %s, waiting test %s; want completed and QUEUED", stored.Status, f.storedStatus(t, waiting))
	}
	for _, entry := range stored.Entries {
		if entry.Status != "created" {
			t.Fatalf("entry %s = %+v, want still created", entry.TestID, entry)
		}
	}
	f.runner.generatorAvailabilityOverride = func() error { return nil }
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); err != nil {
		t.Fatalf("retry once a generator is usable: %v", err)
	}
	f.expectStarted(t, waiting)
}

// In a pass over a run with entries waiting, a sibling admitted by an earlier
// pass that then failed before it ran (during initialization, which a
// generator lapse makes likely) is not judged again: the run is not failed
// for it and the waiting entry is not terminalized.
func TestParallelExecutionPlanRetryDoesNotJudgeASiblingThatFailedBeforeRunning(t *testing.T) {
	f := newPlanGateFixture(t)
	run, ids := f.twoEntryParallelRun(t, "exec-plan-run-parallel-unrecorded")
	var calls atomic.Int32
	f.runner.generatorAvailabilityOverride = func() error {
		if calls.Add(1) == 1 {
			return nil
		}
		return &noUsableGeneratorError{targets: 2, generation: 1}
	}
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	var started string
	select {
	case started = <-f.backend.called:
	case <-time.After(5 * time.Second):
		t.Fatal("no entry admitted")
	}
	waiting := ids[0]
	if started == ids[0] {
		waiting = ids[1]
	}
	f.runner.mu.Lock()
	f.runner.tests[started].Status = "FAILED"
	f.runner.tests[started].Error = "generator lapsed during initialization"
	f.runner.mu.Unlock()
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("retry with no usable generator = %v, want a deferral", err)
	}
	stored, err := f.store.GetExecutionPlanRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != "completed" || stored.Entries[0].Status != "created" || stored.Entries[1].Status != "created" || f.storedStatus(t, waiting) != "QUEUED" {
		t.Fatalf("after the retry: run %s %+v, waiting test %s; want completed, both entries created, waiting test QUEUED", stored.Status, stored.Entries, f.storedStatus(t, waiting))
	}
	// Once nothing waits any more, the never-run failure is judged and the
	// run settled from all of its entries (review r4, R4-2b).
	f.runner.generatorAvailabilityOverride = func() error { return nil }
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term); err != nil {
		t.Fatalf("pass admitting the waiting entry: %v", err)
	}
	f.expectStarted(t, waiting)
	stored, err = f.store.GetExecutionPlanRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range stored.Entries {
		want := "created"
		if entry.TestID == started {
			want = "failed"
		}
		if entry.Status != want {
			t.Fatalf("entry %s = %+v, want %s", entry.TestID, entry, want)
		}
	}
	if stored.Status != "failed" || stored.CompletedAt == nil {
		t.Fatalf("run once nothing waits = %s (completed at %v), want failed", stored.Status, stored.CompletedAt)
	}
}

// An entry that failed while siblings waited is reflected in the run once
// the last waiting entry leaves, even when it leaves through Stop plan
// (review r4, R4-2a).
func TestParallelExecutionPlanRunIsSettledWhenTheLastWaitingEntryIsStopped(t *testing.T) {
	f := newPlanGateFixture(t)
	run, ids := f.twoEntryParallelRun(t, "exec-plan-run-parallel-settle")
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	// One waiting test is aborted while it waits: only its entry fails.
	f.runner.mu.Lock()
	f.runner.tests[ids[0]].Status = "ABORTED"
	f.runner.mu.Unlock()
	stored, _ := f.store.GetExecutionPlanRun(run.ID)
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("retry = %v, want a deferral", err)
	}
	stored, _ = f.store.GetExecutionPlanRun(run.ID)
	if stored.Status != "completed" || stored.Entries[0].Status != "failed" {
		t.Fatalf("while an entry waits = %s %+v, want completed with entry 0 failed", stored.Status, stored.Entries)
	}
	// The other waiting entry is stopped: nothing waits any more.
	f.runner.markParallelPlanRunStopped(stored, []string{ids[1]}, "execution plan stopped")
	f.runner.mu.Lock()
	f.runner.tests[ids[1]].Status = "ABORTED"
	f.runner.mu.Unlock()
	stored, _ = f.store.GetExecutionPlanRun(run.ID)
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term); err != nil {
		t.Fatalf("pass after the stop: %v", err)
	}
	stored, _ = f.store.GetExecutionPlanRun(run.ID)
	if stored.Status != "failed" {
		t.Fatalf("run after the last waiting entry was stopped = %s %+v, want failed", stored.Status, stored.Entries)
	}
}

// When the run fails as a whole, a waiting entry whose test was not loaded
// in that pass fails too, and a failed run is never re-driven (review r4,
// R4-2c).
func TestParallelExecutionPlanCascadeFailsAWaitingEntryThatWasNotLoaded(t *testing.T) {
	f := newPlanGateFixture(t)
	run, ids := f.twoEntryParallelRun(t, "exec-plan-run-parallel-cascade")
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	// Entry 1's test is not loaded (its row is still QUEUED); entry 0's start
	// fails for a real reason.
	f.runner.mu.Lock()
	unloaded := f.runner.tests[ids[1]]
	delete(f.runner.tests, ids[1])
	f.runner.mu.Unlock()
	f.runner.generatorAvailabilityOverride = func() error { return errors.New("admission rejected") }
	stored, _ := f.store.GetExecutionPlanRun(run.ID)
	_ = f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term)
	stored, _ = f.store.GetExecutionPlanRun(run.ID)
	if stored.Status != "failed" || stored.Entries[0].Status != "failed" || stored.Entries[1].Status != "failed" || stored.Entries[1].Detail == executionPlanEntryAwaitingGenerator {
		t.Fatalf("run after the cascade = %s %+v, want failed with both entries failed", stored.Status, stored.Entries)
	}
	// Even with the test loaded again and a usable generator, nothing of the
	// failed run is started.
	f.runner.mu.Lock()
	f.runner.tests[ids[1]] = unloaded
	f.runner.mu.Unlock()
	f.runner.generatorAvailabilityOverride = func() error { return nil }
	if err := f.runner.resumeParallelExecutionPlanRunsAwaitingGenerator(f.term); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-f.backend.called:
		t.Fatalf("a failed run's entry %s was started", id)
	case <-time.After(300 * time.Millisecond):
	}
}

// A waiting entry whose test is not loaded but whose row has started is not
// failed as deleted: its outcome is its own (review r4, R4-3).
func TestParallelExecutionPlanWaitingEntryWithAStartedUnloadedRowIsNotFailed(t *testing.T) {
	f := newPlanGateFixture(t)
	run, testID := f.materializedParallelRun(t, "exec-plan-run-parallel-unloaded-started")
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	record, err := f.store.GetTest(testID)
	if err != nil {
		t.Fatal(err)
	}
	record.Status = "RUNNING"
	if err := f.store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	f.runner.mu.Lock()
	delete(f.runner.tests, testID)
	f.runner.mu.Unlock()
	stored, _ := f.store.GetExecutionPlanRun(run.ID)
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term); err != nil {
		t.Fatalf("pass with the started row: %v", err)
	}
	status, entry := f.storedEntry(t, run.ID)
	if status != "completed" || entry.Status != "created" || entry.Detail != "" {
		t.Fatalf("after the pass = %s %+v, want completed, created and unmarked", status, entry)
	}
}

// Admits one entry and defers the other; returns (admitted, waiting).
func (f *planGateFixture) admitOneDeferOne(t *testing.T, run *storage.ExecutionPlanRun, ids []string) (string, string) {
	t.Helper()
	var calls atomic.Int32
	f.runner.generatorAvailabilityOverride = func() error {
		if calls.Add(1) == 1 {
			return nil
		}
		return &noUsableGeneratorError{targets: 2, generation: 1}
	}
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	var started string
	select {
	case started = <-f.backend.called:
	case <-time.After(5 * time.Second):
		t.Fatal("no entry admitted")
	}
	if started == ids[0] {
		return ids[0], ids[1]
	}
	return ids[1], ids[0]
}

// A waiting test started by hand between a retry pass's classification and
// its own start is not judged by that pass: it keeps running and the run is
// not failed (review r3, R3-1).
func TestParallelExecutionPlanRetryLeavesATestStartedByHandAlone(t *testing.T) {
	f := newPlanGateFixture(t)
	run, testID := f.materializedParallelRun(t, "exec-plan-run-parallel-manual-race")
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	f.closed.Store(false)
	var once sync.Once
	f.runner.beforeExecutionPlanStartMutation = func() {
		once.Do(func() {
			if err := f.runner.StartTest(testID); err != nil {
				t.Errorf("manual start: %v", err)
			}
		})
	}
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); err != nil {
		t.Fatalf("retry racing a manual start: %v", err)
	}
	f.expectStarted(t, testID)
	status, entry := f.storedEntry(t, run.ID)
	f.runner.mu.RLock()
	memory := f.runner.tests[testID].Status
	f.runner.mu.RUnlock()
	if status != "completed" || entry.Status != "created" || entry.Detail != "" || f.storedStatus(t, testID) == "FAILED" || memory == "FAILED" {
		t.Fatalf("after the race: run %s entry %+v, test durable %s memory %s; want completed, created and unmarked, test not failed", status, entry, f.storedStatus(t, testID), memory)
	}
}

// Once every waiting entry is admitted, a sibling whose test was dropped from
// memory after it started does not keep the retry failing (review r3, R3-2).
func TestParallelExecutionPlanRetryFinishesWhenAnAdmittedSiblingIsGone(t *testing.T) {
	f := newPlanGateFixture(t)
	run, ids := f.twoEntryParallelRun(t, "exec-plan-run-parallel-gone")
	admitted, _ := f.admitOneDeferOne(t, run, ids)
	f.runner.mu.Lock()
	delete(f.runner.tests, admitted)
	f.runner.mu.Unlock()
	f.runner.generatorAvailabilityOverride = func() error { return nil }
	stored, _ := f.store.GetExecutionPlanRun(run.ID)
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term); err != nil {
		t.Fatalf("pass admitting the last waiting entry: %v", err)
	}
	stored, _ = f.store.GetExecutionPlanRun(run.ID)
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term); err != nil {
		t.Fatalf("pass with every entry admitted: %v", err)
	}
}

// A waiting test started by hand that ran to COMPLETE before the next pass is
// not failed by it (review r3, R3-3).
func TestParallelExecutionPlanRetryDoesNotFailAWaitingTestThatRan(t *testing.T) {
	f := newPlanGateFixture(t)
	run, ids := f.twoEntryParallelRun(t, "exec-plan-run-parallel-ran")
	_, waiting := f.admitOneDeferOne(t, run, ids)
	ranAt := time.Now().UTC()
	f.runner.mu.Lock()
	f.runner.tests[waiting].Status = "COMPLETE"
	f.runner.tests[waiting].StartedAt = &ranAt
	f.runner.mu.Unlock()
	stored, _ := f.store.GetExecutionPlanRun(run.ID)
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term); err != nil {
		t.Fatalf("pass after the waiting test ran: %v", err)
	}
	stored, _ = f.store.GetExecutionPlanRun(run.ID)
	for _, entry := range stored.Entries {
		if entry.Status != "created" || entry.Detail != "" {
			t.Fatalf("entry %+v, want created and unmarked", entry)
		}
	}
	if stored.Status != "completed" {
		t.Fatalf("run = %s, want completed", stored.Status)
	}
}

// A waiting entry that Stop plan stopped is left to the stop: it is no longer
// marked waiting and a later pass does not fail the run for it.
func TestParallelExecutionPlanStoppedWaitingEntryIsNotJudged(t *testing.T) {
	f := newPlanGateFixture(t)
	run, testID := f.materializedParallelRun(t, "exec-plan-run-parallel-stopped")
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	stored, _ := f.store.GetExecutionPlanRun(run.ID)
	f.runner.markParallelPlanRunStopped(stored, []string{testID}, "execution plan stopped")
	stored, _ = f.store.GetExecutionPlanRun(run.ID)
	if !stored.Entries[0].Stopped || stored.Entries[0].Detail == executionPlanEntryAwaitingGenerator {
		t.Fatalf("stopped entry = %+v, want stopped and no longer marked waiting", stored.Entries[0])
	}
	f.runner.mu.Lock()
	f.runner.tests[testID].Status = "ABORTED"
	f.runner.mu.Unlock()
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term); err != nil {
		t.Fatalf("pass after the stop: %v", err)
	}
	stored, _ = f.store.GetExecutionPlanRun(run.ID)
	if stored.Status != "completed" || stored.Entries[0].Status != "created" {
		t.Fatalf("run after the stop = %s %+v, want completed with the stopped entry untouched", stored.Status, stored.Entries)
	}
}

// Only a start found not startable (the test was started elsewhere) is set
// aside; another start error that leaves the test past QUEUED (here a
// shutdown that left it INITIALIZING) is this pass's admission failure, as
// before (review r4, N2).
func TestParallelExecutionPlanOwnFailedStartIsNotMistakenForAStartElsewhere(t *testing.T) {
	f := newPlanGateFixture(t)
	run, testID := f.materializedParallelRun(t, "exec-plan-run-parallel-own-failure")
	f.runner.generatorAvailabilityOverride = func() error {
		f.runner.mu.Lock()
		f.runner.tests[testID].Status = "INITIALIZING"
		f.runner.mu.Unlock()
		return errors.New("runner is shutting down")
	}
	_ = f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term)
	status, entry := f.storedEntry(t, run.ID)
	if status != "failed" || entry.Status != "failed" {
		t.Fatalf("after the failed start = %s %+v, want the entry and run failed", status, entry)
	}
}

// Review round 3, L2: a waiting test started by hand that has already run to
// a terminal status by the time the pass's own start finds it not startable
// was started elsewhere: its outcome is its own, and the run is not failed.
func TestParallelExecutionPlanRetryLeavesAFinishedHandStartedTestAlone(t *testing.T) {
	f := newPlanGateFixture(t)
	run, testID := f.materializedParallelRun(t, "exec-plan-run-parallel-hand-finished")
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	f.closed.Store(false)
	var once sync.Once
	f.runner.beforeExecutionPlanStartMutation = func() {
		once.Do(func() {
			ranAt := time.Now().UTC()
			f.runner.mu.Lock()
			f.runner.tests[testID].Status = "COMPLETE"
			f.runner.tests[testID].StartedAt = &ranAt
			f.runner.mu.Unlock()
		})
	}
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); err != nil {
		t.Fatalf("retry racing a hand start that finished: %v", err)
	}
	status, entry := f.storedEntry(t, run.ID)
	if status != "completed" || entry.Status != "created" || entry.Detail != "" {
		t.Fatalf("after the race = %s %+v, want completed, created and unmarked", status, entry)
	}
}

// A retry error made only of deferred starts backs off quietly; any other
// error among them keeps the ordinary cadence and warning (review r3, R3-5).
func TestExecutionPlanOnlyDeferredStartsSeparatesRealErrors(t *testing.T) {
	deferredErr := fmt.Errorf("admit: %w", &noUsableGeneratorError{targets: 1, generation: 1})
	if !executionPlanOnlyDeferredStarts(errors.Join(deferredErr, fmt.Errorf("%w: renewing", storage.ErrSchedulerLeaseLocalDeadline))) {
		t.Fatal("deferred starts only were not recognized")
	}
	if executionPlanOnlyDeferredStarts(errors.Join(deferredErr, errors.New("database is locked"))) {
		t.Fatal("a real error among deferred starts was hidden")
	}
	if executionPlanOnlyDeferredStarts(nil) {
		t.Fatal("nil is not a deferred start")
	}
	// A single wrapper around a mixed join is not all-deferred.
	if executionPlanOnlyDeferredStarts(fmt.Errorf("recover: %w", errors.Join(deferredErr, errors.New("database is locked")))) {
		t.Fatal("a wrapped mixed join counted as deferred")
	}
	// The start path's bare join around the headroom refusal, and the
	// store's annotation of a statement the deadline ended, are deferred.
	if !executionPlanOnlyDeferredStarts(errors.Join(errStartAdmissionEvidenceStale, storage.ErrSchedulerLeaseLocalDeadline)) {
		t.Fatal("the start path's headroom refusal is not deferred")
	}
	if !executionPlanOnlyDeferredStarts(fmt.Errorf("persist: %w", &storage.LocalDeadlineError{Cause: context.DeadlineExceeded})) {
		t.Fatal("the store's deadline annotation is not deferred")
	}
	// Review round 3, L1: a join that merely contains the bare sentinel next
	// to a real failure (another plan run's) is not deferred only, nor is an
	// untyped "%w: %w" pairing of the sentinel with a real cause.
	real := fmt.Errorf("persist execution-plan entry failure: %w", errors.New("disk I/O error"))
	var recoveryErr error
	recoveryErr = errors.Join(recoveryErr, real)
	recoveryErr = errors.Join(recoveryErr, storage.ErrSchedulerLeaseLocalDeadline)
	if executionPlanOnlyDeferredStarts(recoveryErr) || executionPlanOnlyDeferredStarts(errors.Join(real, storage.ErrSchedulerLeaseLocalDeadline)) {
		t.Fatal("join(real, ErrSchedulerLeaseLocalDeadline) classified as deferred only")
	}
	if executionPlanOnlyDeferredStarts(fmt.Errorf("%w: %w", storage.ErrSchedulerLeaseLocalDeadline, real)) {
		t.Fatal("an untyped pairing of the sentinel with a real error classified as deferred only")
	}
	if !testexec.IsNotStartableError(fmt.Errorf("start: %w", testexec.StartableTestStatusError("INITIALIZING"))) || testexec.IsNotStartableError(errors.New("test is INITIALIZING")) {
		t.Fatal("IsNotStartableError misclassifies")
	}
}

// Deleting one waiting test fails only its entry; its sibling still starts.
func TestParallelExecutionPlanDeletedWaitingTestDoesNotBlockSiblings(t *testing.T) {
	f := newPlanGateFixture(t)
	run, ids := f.twoEntryParallelRun(t, "exec-plan-run-parallel-deleted")
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(run, f.term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("first handoff = %v, want a deferral", err)
	}
	if deleted, err := f.runner.DeleteTestDurable(ids[0]); err != nil || !deleted {
		t.Fatalf("delete a waiting test = (%v, %v)", deleted, err)
	}
	f.closed.Store(false)
	stored, err := f.store.GetExecutionPlanRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runner.handoffParallelExecutionPlanTestsOnceWithTerm(stored, f.term); err != nil {
		t.Fatalf("retry after the deletion: %v", err)
	}
	f.expectStarted(t, ids[1])
	stored, err = f.store.GetExecutionPlanRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Entries[0].Status != "failed" || stored.Entries[1].Status != "created" || stored.Entries[1].Detail != "" || stored.Status != "failed" {
		t.Fatalf("run after the deletion = %s %+v, want failed with only the deleted entry failed", stored.Status, stored.Entries)
	}
}

// A start refused inside the fence headroom while the term goes on is
// deferred like one refused for want of a generator: the entry is not failed.
func TestExecutionPlanStartInsideTheFenceHeadroomIsDeferred(t *testing.T) {
	if !executionPlanStartDeferred(errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("%w: %w", storage.ErrSchedulerLeaseLocalDeadline, context.DeadlineExceeded))) {
		t.Fatal("a start refused inside the fence headroom is not deferred")
	}
	if executionPlanStartDeferred(errNotExecutionLeader) || executionPlanStartDeferred(errStartAdmissionEvidenceStale) {
		t.Fatal("a fenced or stale start is deferred")
	}
}

// storePlanGateScenario stores a scenario over the fixture's script.
func (f *planGateFixture) storePlanGateScenario(t *testing.T) string {
	t.Helper()
	scenario, err := f.runner.StoreScenario(CreateScenarioRequest{
		Name: "plan gate", ProjectID: "plan-gate-project", Duration: "30s",
		Groups: []CreateGroupEntry{{Name: "G", ScriptID: "plan-gate-script", VUsers: 1, RampUp: "1s"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return scenario.ID
}

// A sequential entry whose start is refused keeps its claim and QUEUED test
// and starts once a generator is usable; the plan run is not failed.
func TestSequentialExecutionPlanEntryWaitsForAUsableGenerator(t *testing.T) {
	f := newPlanGateFixture(t)
	scenarioID := f.storePlanGateScenario(t)
	plan := &storage.ExecutionPlan{
		ID: "sequential-launch-gate", ProjectID: "plan-gate-project", Name: "Sequential launch gate", RunMode: "sequential",
		Entries: []storage.ExecutionPlanEntry{{Order: 0, ScenarioID: scenarioID}},
	}
	run, err := f.runner.StartExecutionPlanRun(plan, "", "")
	if err != nil {
		t.Fatalf("StartExecutionPlanRun with no usable generator: %v", err)
	}
	testID := executionPlanEntryTestID(run.ID, 0, 0)
	select {
	case id := <-f.backend.called:
		t.Fatalf("backend started %s with no usable generator", id)
	case <-time.After(300 * time.Millisecond):
	}
	if status := f.storedStatus(t, testID); status != "QUEUED" {
		t.Fatalf("staged test = %s, want QUEUED", status)
	}
	if status, entry := f.storedEntry(t, run.ID); status != "running" || entry.Status != "running" || entry.TestID != testID {
		t.Fatalf("plan run with a deferred start = %s / %+v, want running with the entry claimed", status, entry)
	}
	f.closed.Store(false)
	f.expectStarted(t, testID)
}

// A deferred launch inside a recovery retry pass hands its run back to that
// same worker, which must run another pass rather than exit.
func TestSequentialExecutionPlanRecoveryRetryRerunsAfterAnInPassDeferral(t *testing.T) {
	f := newPlanGateFixture(t)
	scenarioID := f.storePlanGateScenario(t)
	now := time.Now().UTC()
	plan := &storage.ExecutionPlan{ID: "sequential-rerun-gate", ProjectID: "plan-gate-project", Name: "Sequential rerun gate", RunMode: "sequential", CreatedAt: now, UpdatedAt: now}
	if saved, err := f.store.SaveExecutionPlanIfLeaseTermHeld(plan, executionLeaseName, f.term.ownerID, f.term.generation); err != nil || !saved {
		t.Fatalf("save plan = (%v, %v)", saved, err)
	}
	runID := "exec-plan-run-sequential-rerun"
	// Entry 0 finished; entry 1 is not yet claimed (a controller stopped right
	// after recording the completion).
	run := &storage.ExecutionPlanRun{
		ID: runID, PlanID: plan.ID, ProjectID: plan.ProjectID, RunMode: "sequential", Status: "running",
		Entries: []storage.ExecutionPlanRunEntry{
			{Order: 0, ScenarioID: scenarioID, Status: "complete", TestID: executionPlanEntryTestID(runID, 0, 0), RunName: plan.Name, MaterializationKey: executionPlanEntryMaterializationKey(runID, 0, 0)},
			{Order: 1, ScenarioID: scenarioID, Status: "pending", RunName: plan.Name, MaterializationKey: executionPlanEntryMaterializationKey(runID, 1, 1)},
		},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(run, f.term); err != nil || !created {
		t.Fatalf("persist run = (%v, %v)", created, err)
	}
	f.runner.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(f.term)
	testID := executionPlanEntryTestID(runID, 1, 1)
	waitForCondition(t, 5*time.Second, func() bool {
		record, err := f.store.GetTest(testID)
		return err == nil && record != nil && record.Status == "QUEUED"
	}, "entry 1 to be staged")
	// Let the worker finish the pass in which the launch was deferred.
	time.Sleep(300 * time.Millisecond)
	f.closed.Store(false)
	f.expectStarted(t, testID)
}

func TestSequentialExecutionPlanRecoveryRetriesWithoutAUsableGenerator(t *testing.T) {
	f := newPlanGateFixture(t)
	now := time.Now().UTC()
	plan := &storage.ExecutionPlan{ID: "sequential-gate-plan", ProjectID: "plan-gate-project", Name: "Sequential gate", RunMode: "sequential", CreatedAt: now, UpdatedAt: now}
	if saved, err := f.store.SaveExecutionPlanIfLeaseTermHeld(plan, executionLeaseName, f.term.ownerID, f.term.generation); err != nil || !saved {
		t.Fatalf("save plan = (%v, %v)", saved, err)
	}
	runID := "exec-plan-run-sequential-gate"
	testID := executionPlanEntryTestID(runID, 0, 3)
	key := executionPlanEntryMaterializationKey(runID, 0, 3)
	run := &storage.ExecutionPlanRun{
		ID: runID, PlanID: plan.ID, ProjectID: plan.ProjectID, RunMode: "sequential", Status: "running",
		Entries:   []storage.ExecutionPlanRunEntry{{Order: 3, ScenarioID: "scenario-a", TestID: testID, Status: "running", RunName: plan.Name, MaterializationKey: key}},
		CreatedAt: now, UpdatedAt: now,
	}
	if created, err := f.runner.createExecutionPlanRunDurableWithTerm(run, f.term); err != nil || !created {
		t.Fatalf("persist claimed run = (%v, %v)", created, err)
	}
	f.stage(t, testID, key)
	// The entry was claimed and its test staged but not started (the orchestrator
	// handed it to recovery, or the controller restarted).
	f.runner.discardRehydratedSequentialPlanRun(runID, f.term)
	err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term)
	if !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("recovery with no usable generator = %v, want errNoUsableGenerator", err)
	}
	if status := f.storedStatus(t, testID); status != "QUEUED" {
		t.Fatalf("staged test = %s, want QUEUED", status)
	}
	stored, getErr := f.store.GetExecutionPlanRun(runID)
	if getErr != nil || stored.Status != "running" || stored.Entries[0].Status != "running" {
		t.Fatalf("plan run after a deferred start = %+v (%v), want still running", stored, getErr)
	}
	f.closed.Store(false)
	if err := f.runner.recoverSequentialExecutionPlanRunsWithTerm(f.term); err != nil {
		t.Fatalf("recovery once a generator is usable: %v", err)
	}
	select {
	case id := <-f.backend.called:
		if id != testID {
			t.Fatalf("backend started %s, want %s", id, testID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the recovered entry was never started")
	}
}

// A replay of a preparation no run is bound to (the binding is in memory
// only: after a restart or takeover) would start the prepare-only run itself,
// so it is refused like a new start while no generator is usable, and the
// preparation stays "preparing" for the client's retry.
func TestPreparationReplayThatWouldStartTheRunHonoursTheGeneratorGate(t *testing.T) {
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
	server, _ := newTimeslotServer(t)
	backend := &joinedLocalExecutionBackend{done: make(chan struct{})}
	WithExecutionBackend(backend)(server.runner)
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "prepare-unbound-script", Name: "prepare unbound", Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: "prepare unbound", ProjectID: "proj-a", ScriptID: script.ID, VUsers: 1, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		server.runner.mu.Lock()
		if current := server.runner.tests[run.ID]; current != nil && current.cancel != nil {
			current.cancel()
		}
		server.runner.mu.Unlock()
	})
	revision, err := server.runner.preparationRevision(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	term, err := server.runner.captureExecutionLeaseTerm()
	if err != nil {
		term = executionLeaseTerm{}
	}
	store, ok := server.store.(storage.PreparationStore)
	if !ok {
		t.Fatal("store has no preparations")
	}
	now := time.Now().UTC()
	// The preparation row of an earlier request, with no run bound to it.
	existing, err := store.CreatePreparation(storage.Preparation{ID: "prepare-unbound", TestID: run.ID, ProjectID: "proj-a", ExecutionRevision: revision, IdempotencyKey: "prepare-unbound-key", OwnerFence: term.ownerID, CreatedAt: now, ExpiresAt: now.Add(30 * time.Minute)})
	if err != nil || existing.State != "preparing" {
		t.Fatalf("seed preparation = %+v (%v)", existing, err)
	}
	server.runner.generatorAvailabilityOverride = func() error { return &noUsableGeneratorError{targets: 1, generation: 1} }
	reply := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+run.ID+"/preparation", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "prepare-unbound-key")
	server.mux.ServeHTTP(reply, request)
	if reply.Code != http.StatusServiceUnavailable || reply.Header().Get("Retry-After") == "" {
		t.Fatalf("unbound replay with no usable generator = %d %s, want 503 with Retry-After", reply.Code, reply.Body.String())
	}
	// It never prepared anything: discarded, so it blocks no other
	// preparation and holds no monitor references until its TTL.
	if stored, err := store.GetPreparation(existing.ID); err == nil {
		t.Fatalf("preparation after the refused replay = %+v, want discarded", stored)
	}
	server.runner.mu.RLock()
	status, bound := server.runner.tests[run.ID].Status, server.runner.tests[run.ID].preparationID
	server.runner.mu.RUnlock()
	if status != "QUEUED" || bound != "" {
		t.Fatalf("test after the refused replay = %s bound to %q, want QUEUED and unbound", status, bound)
	}
	// The client's same-key retry once a generator is usable creates a
	// fresh preparation and starts it.
	server.runner.generatorAvailabilityOverride = func() error { return nil }
	retry := httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+run.ID+"/preparation", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "prepare-unbound-key")
	server.mux.ServeHTTP(retry, request)
	if retry.Code != http.StatusAccepted || !strings.Contains(retry.Body.String(), `"state":"preparing"`) {
		t.Fatalf("same-key retry with a usable generator = %d %s, want 202 preparing", retry.Code, retry.Body.String())
	}
}

// A preparation created without an Idempotency-Key and refused by the second
// gate check (the gate closed between the two checks) is discarded, not left
// "preparing" under a server-minted key the client never learns: the client's
// retry once generators are usable is accepted (review round 2, L-b).
func TestPreparationWithoutAKeyRefusedAtTheSecondGateDoesNotBlockTheRetry(t *testing.T) {
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
	server, _ := newTimeslotServer(t)
	backend := &joinedLocalExecutionBackend{done: make(chan struct{})}
	WithExecutionBackend(backend)(server.runner)
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "prepare-nokey-script", Name: "prepare nokey", Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: "prepare nokey", ProjectID: "proj-a", ScriptID: script.ID, VUsers: 1, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		server.runner.mu.Lock()
		if current := server.runner.tests[run.ID]; current != nil && current.cancel != nil {
			current.cancel()
		}
		server.runner.mu.Unlock()
	})
	var calls atomic.Int32
	server.runner.generatorAvailabilityOverride = func() error {
		if calls.Add(1) == 1 {
			return nil
		}
		return &noUsableGeneratorError{targets: 1, generation: 1}
	}
	post := func() *httptest.ResponseRecorder {
		reply := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+run.ID+"/preparation", strings.NewReader(`{}`))
		request.Header.Set("Content-Type", "application/json")
		server.mux.ServeHTTP(reply, request)
		return reply
	}
	if first := post(); first.Code != http.StatusServiceUnavailable {
		t.Fatalf("first = %d %s, want 503", first.Code, first.Body.String())
	}
	server.runner.generatorAvailabilityOverride = nil
	if second := post(); second.Code != http.StatusAccepted {
		t.Fatalf("retry once generators are usable = %d %s, want 202", second.Code, second.Body.String())
	}
}

// A replay of an unbound preparation an ended execution term left behind is
// answered with a fresh preparation of the current term: the stale one is
// fenced by its term and could neither prepare nor be cancelled (review r4,
// R4-1).
func TestPreparationReplayOfAnEndedTermsPreparationStartsAFreshOne(t *testing.T) {
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
	server, rawStore := newTimeslotServer(t)
	leaseStore, ok := rawStore.(*storage.SQLiteStore)
	if !ok {
		t.Fatal("timeslot server store is not a SQLiteStore")
	}
	leadership := newExecutionLeadership(leaseStore, "prepare-stale")
	leadership.tick()
	if !leadership.IsAdmitted() {
		t.Fatal("leadership was not admitted")
	}
	// Not relinquished in cleanup: the server's shutdown, which runs after
	// this test's cleanups, still writes as the leader.
	WithExecutionLeadership(leadership)(server.runner)
	backend := &joinedLocalExecutionBackend{done: make(chan struct{})}
	WithExecutionBackend(backend)(server.runner)
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "prepare-stale-script", Name: "prepare stale", Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: "prepare stale", ProjectID: "proj-a", ScriptID: script.ID, VUsers: 1, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		server.runner.mu.Lock()
		if current := server.runner.tests[run.ID]; current != nil && current.cancel != nil {
			current.cancel()
		}
		server.runner.mu.Unlock()
	})
	revision, err := server.runner.preparationRevision(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	term, err := server.runner.captureExecutionLeaseTerm()
	if err != nil || term.ownerID == "" || server.runner.leadership == nil {
		t.Fatalf("server has no execution term (%+v, %v)", term, err)
	}
	store := server.store.(storage.PreparationStore)
	now := time.Now().UTC()
	stale, err := store.CreatePreparation(storage.Preparation{ID: "prepare-stale", TestID: run.ID, ProjectID: "proj-a", ExecutionRevision: revision, IdempotencyKey: "prepare-stale-key", OwnerFence: term.ownerID, CreatedAt: now, ExpiresAt: now.Add(30 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	// The term rotates (HA-20) before the client retries.
	if !server.runner.leadership.rotateExecutionTerm(context.Background(), term.generation, term.ownerID, nil) {
		t.Fatal("term rotation did not commit")
	}
	waitForCondition(t, 5*time.Second, func() bool {
		next, err := server.runner.captureExecutionLeaseTerm()
		return err == nil && next != term
	}, "the rotated term to be admitted")
	reply := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+run.ID+"/preparation", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "prepare-stale-key")
	server.mux.ServeHTTP(reply, request)
	if reply.Code != http.StatusAccepted || strings.Contains(reply.Body.String(), `"id":"`+stale.ID+`"`) {
		t.Fatalf("replay after the term rotated = %d %s, want 202 with a fresh preparation", reply.Code, reply.Body.String())
	}
	if old, err := store.GetPreparation(stale.ID); err == nil {
		t.Fatalf("stale preparation = %+v, want discarded", old)
	}
}

// A preparation create replayed with its Idempotency-Key is answered from
// the existing preparation, not refused for want of a generator; a new one is
// refused with 503 and Retry-After.
func TestPreparationReplayIsAnsweredFromTheReplayWhileNoGeneratorIsUsable(t *testing.T) {
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
	server, _ := newTimeslotServer(t)
	backend := &joinedLocalExecutionBackend{done: make(chan struct{})}
	WithExecutionBackend(backend)(server.runner)
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "prepare-gate-script", Name: "prepare gate", Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: "prepare gate", ProjectID: "proj-a", ScriptID: script.ID, VUsers: 1, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		server.runner.mu.Lock()
		if current := server.runner.tests[run.ID]; current != nil && current.cancel != nil {
			current.cancel()
		}
		server.runner.mu.Unlock()
	})
	path := "/api/v1/tests/" + run.ID + "/preparation"
	post := func(key string) *httptest.ResponseRecorder {
		reply := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", key)
		server.mux.ServeHTTP(reply, request)
		return reply
	}
	first := post("prepare-gate-key")
	if first.Code != http.StatusAccepted {
		t.Fatalf("first preparation create = %d %s", first.Code, first.Body.String())
	}
	server.runner.generatorAvailabilityOverride = func() error { return &noUsableGeneratorError{targets: 1, generation: 1} }
	replay := post("prepare-gate-key")
	if replay.Code == http.StatusServiceUnavailable {
		t.Fatalf("replay of an existing preparation was refused: %s", replay.Body.String())
	}
	fresh := post("prepare-gate-other-key")
	if fresh.Code != http.StatusServiceUnavailable || fresh.Header().Get("Retry-After") == "" || !strings.Contains(fresh.Body.String(), "load_generators_unavailable") {
		t.Fatalf("new preparation with no usable generator = %d %v %s, want 503 with Retry-After", fresh.Code, fresh.Header(), fresh.Body.String())
	}
}
