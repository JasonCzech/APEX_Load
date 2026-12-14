package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A standby with one slot reports slot 0 and holds the leader's runs in memory
// for reads. Its shutdown must not try to stop them: the stop fails against the
// lease fence and the standby exited with an error on every rolling restart.
func TestStopActiveTestsOnStandbySkipsLeaderRuns(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	wantErr := errors.New("controller is not the active execution leader")
	store := &failingLifecycleStore{metricsStoreSpy: &metricsStoreSpy{}, err: wantErr}
	runner.testStore = store
	runner.leadership = &executionLeadership{now: time.Now} // holds no term
	if got := runner.runnerExecutionSlot(); got != 0 {
		t.Fatalf("standby slot = %d, want 0 with one slot", got)
	}
	leaderRun := &ManagedTest{ID: "leader-run", Name: "leader-run", Status: "RUNNING", executionSlot: 0}
	runner.tests[leaderRun.ID] = leaderRun

	if err := runner.stopActiveTests(context.Background()); err != nil {
		t.Fatalf("standby stopActiveTests = %v, want nil", err)
	}
	if leaderRun.Status != "RUNNING" {
		t.Fatalf("leader's run status = %s, want RUNNING", leaderRun.Status)
	}
}

// Without durable fencing (stores not shared; tests and development setups) a
// run this process executes is still stopped without a term, as before: only
// runs it merely mirrors are skipped.
func TestStopActiveTestsWithoutFencingStillStopsLocalExecution(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.leadership = &executionLeadership{now: time.Now}
	backend := &lifecycleTransitionBackend{}
	executionCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local := &ManagedTest{
		ID: "local-run", Name: "local-run", Status: "RUNNING",
		executionCtx: executionCtx, cancel: cancel, executionBackend: backend,
	}
	runner.tests[local.ID] = local

	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	err := runner.stopActiveTests(ctx)
	_, stops := backend.counts()
	attempted := stops > 0 || local.Status != "RUNNING" || (err != nil && strings.Contains(err.Error(), local.ID))
	if !attempted {
		t.Fatalf("a run executing in this process was not stopped (err=%v)", err)
	}
}

func shutdownTermLeadership(owner string, generation uint64) *executionLeadership {
	leadership := newExecutionLeadership(nil, owner)
	leadership.mu.Lock()
	leadership.leader.Store(true)
	leadership.leaseOwnerID = owner
	leadership.durableGeneration = generation
	leadership.localLeaseDeadline = time.Now().Add(time.Hour)
	leadership.mu.Unlock()
	return leadership
}

// Under durable fencing, a new leader's shutdown skips runs it has not adopted
// yet (no claimed fence, no runtime here): the stop claims no fence, so it
// could only fail and end the shutdown with an error. It still stops a run
// whose fence it claimed.
func TestStopActiveTestsWithFencingSkipsUnclaimedRuns(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	wantErr := errors.New("save attempted")
	runner.testStore = &failingLifecycleStore{metricsStoreSpy: &metricsStoreSpy{}, err: wantErr}
	runner.leadership = shutdownTermLeadership("ctrl-b/0a/1", 2)
	runner.durableExecutionFence = true
	unadopted := &ManagedTest{ID: "awaiting-adoption", Name: "awaiting-adoption", Status: "RUNNING", executionSlot: 0}
	runner.tests[unadopted.ID] = unadopted

	if err := runner.stopActiveTests(context.Background()); err != nil {
		t.Fatalf("stopActiveTests with an unadopted run = %v, want nil", err)
	}
	if unadopted.Status != "RUNNING" {
		t.Fatalf("unadopted run status = %s, want RUNNING", unadopted.Status)
	}

	stale := &ManagedTest{ID: "earlier-term-run", Name: "earlier-term-run", Status: "RUNNING", executionSlot: 0, executionFence: "ctrl-b/0a/0"}
	runner.tests[stale.ID] = stale
	if err := runner.stopActiveTests(context.Background()); err != nil {
		t.Fatalf("stopActiveTests with a fence from an earlier term = %v, want nil", err)
	}

	claimed := &ManagedTest{ID: "claimed-run", Name: "claimed-run", Status: "RUNNING", executionSlot: 0, executionFence: "ctrl-b/0a/1"}
	runner.tests[claimed.ID] = claimed
	err := runner.stopActiveTests(context.Background())
	if err == nil || !strings.Contains(err.Error(), claimed.ID) {
		t.Fatalf("term holder did not attempt to stop its claimed run: err=%v", err)
	}
	if strings.Contains(err.Error(), unadopted.ID) || strings.Contains(err.Error(), stale.ID) {
		t.Fatalf("stop attempted a run it could not save: %v", err)
	}
}

// A run executing here is attempted under the term even before its fence is
// recorded: only runs without a runtime are judged by their fence.
func TestStopActiveTestsWithFencingAttemptsLocalRunWithoutFence(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.testStore = &failingLifecycleStore{metricsStoreSpy: &metricsStoreSpy{}, err: errors.New("save attempted")}
	runner.leadership = shutdownTermLeadership("ctrl-b/0a/1", 2)
	runner.durableExecutionFence = true
	executionCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local := &ManagedTest{ID: "starting-run", Name: "starting-run", Status: "INITIALIZING", executionCtx: executionCtx, cancel: cancel}
	runner.tests[local.ID] = local

	err := runner.stopActiveTests(context.Background())
	if err == nil || !strings.Contains(err.Error(), local.ID) {
		t.Fatalf("term holder did not attempt to stop a run executing here: err=%v", err)
	}
}

// The production standby: durable fencing, no term, the leader's runs held in
// memory (one RUNNING, one STOPPING). Nothing is attempted, so no save and no
// backend stop of the leader's run.
func TestStopActiveTestsWithFencingStandbyTouchesNothing(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.testStore = &failingLifecycleStore{metricsStoreSpy: &metricsStoreSpy{}, err: errors.New("save attempted")}
	runner.leadership = &executionLeadership{now: time.Now}
	runner.durableExecutionFence = true
	backend := &lifecycleTransitionBackend{}
	runner.setExecutionBackend(backend)
	runner.tests["leader-running"] = &ManagedTest{ID: "leader-running", Name: "leader-running", Status: "RUNNING"}
	runner.tests["leader-stopping"] = &ManagedTest{ID: "leader-stopping", Name: "leader-stopping", Status: "STOPPING"}

	if err := runner.stopActiveTests(context.Background()); err != nil {
		t.Fatalf("standby stopActiveTests = %v, want nil", err)
	}
	if _, stops := backend.counts(); stops != 0 {
		t.Fatalf("backend StopTest calls = %d, want 0 for the leader's runs", stops)
	}
}

// Without fencing too, a standby must not send a backend stop for the leader's
// STOPPING run (that status is not saved again, so only the backend is called).
func TestStopActiveTestsOnStandbySkipsLeaderStoppingRun(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.leadership = &executionLeadership{now: time.Now}
	backend := &lifecycleTransitionBackend{}
	runner.setExecutionBackend(backend)
	runner.tests["leader-stopping"] = &ManagedTest{ID: "leader-stopping", Name: "leader-stopping", Status: "STOPPING"}

	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err := runner.stopActiveTests(ctx); err != nil {
		t.Fatalf("standby stopActiveTests = %v, want nil", err)
	}
	if _, stops := backend.counts(); stops != 0 {
		t.Fatalf("backend StopTest calls = %d, want 0 for the leader's STOPPING run", stops)
	}
}

// Under durable fencing, once this process holds no term nothing can be saved,
// even for a run it still executes: the leadership-loss teardown owns it. The
// shutdown must not cancel it or fail.
func TestStopActiveTestsWithFencingAndNoTermLeavesRunsToTeardown(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.testStore = &failingLifecycleStore{metricsStoreSpy: &metricsStoreSpy{}, err: errors.New("save attempted")}
	ended := shutdownTermLeadership("ctrl-a/0a/1", 1)
	ended.mu.Lock()
	ended.localLeaseDeadline = time.Now().Add(-time.Second) // the term ended
	ended.mu.Unlock()
	runner.leadership = ended
	runner.durableExecutionFence = true
	backend := &lifecycleTransitionBackend{}
	executionCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local := &ManagedTest{
		ID: "term-lost-run", Name: "term-lost-run", Status: "RUNNING", executionFence: "ctrl-a/0a/1",
		executionCtx: executionCtx, cancel: cancel, executionBackend: backend,
	}
	runner.tests[local.ID] = local

	if err := runner.stopActiveTests(context.Background()); err != nil {
		t.Fatalf("stopActiveTests after losing the term = %v, want nil", err)
	}
	if _, stops := backend.counts(); stops != 0 {
		t.Fatalf("backend StopTest calls = %d, want 0", stops)
	}
	select {
	case <-executionCtx.Done():
		t.Fatal("shutdown cancelled a run it could not save a stop for")
	default:
	}
}
