package api

// HA-01 (HA/failover audit 2026-11-27): on an involuntary loss of the
// execution lease (watchdog or renewal-error step-down) the old leader sent
// every run a tokenized Stop, continue-policy runs included; the outcome was
// right only because the generators' epoch had lapsed first. Every loss path
// now hands adoptable continue-policy runs of the ended term to the next
// leader, as the graceful path does, and stops the rest as before.

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func fakeClientCounts(client *startupLifecycleFakeClient) (stops, closes int) {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.stopped, client.closed
}

// newLossHandoffServer is an HA server whose runner can adopt: distributed
// execution, a continuity key wrapper and the durable fence.
func newLossHandoffServer(t *testing.T, store *storage.SQLiteStore) *Server {
	t.Helper()
	server := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true})
	server.runner.continuityKeyWrapper = testContinuityWrapper(t)
	server.runner.execution = newDistributedExecutionBackend([]string{"gen-a:9091"}, 200*time.Millisecond, func(context.Context, string) (generatorClient, error) {
		return nil, errors.New("generator unreachable")
	})
	if !server.runner.runAdoptionEnabled() {
		t.Fatal("test setup must enable run adoption")
	}
	return server
}

func addRuns(runner *TestRunner, tests ...*ManagedTest) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for _, test := range tests {
		runner.tests[test.ID] = test
	}
}

// The watchdog steps down a leader whose renewals stopped landing: the
// continue-policy run is detached without a Stop, the fail-policy run is still
// stopped.
func TestWatchdogLeaseLossHandsOffContinueRunsWithoutStopping(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := newLossHandoffServer(t, store)
	// No renewal lands before the local deadline: only the watchdog ends the term.
	server.leadership.ttl = 1500 * time.Millisecond
	server.leadership.renew = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		server.leadership.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	waitForCondition(t, 5*time.Second, server.isExecutionLeader, "admission")
	_, generation := server.leadership.executionLeaseTerm()
	continueClient := &startupLifecycleFakeClient{accept: true}
	failClient := &startupLifecycleFakeClient{accept: true}
	continueRun, continueCtx := armedContinueRun("continue", generation, continueClient)
	failRun, _ := armedContinueRun("fail-policy", generation, failClient)
	failRun.Assignment = &GeneratorAssignmentSettings{}
	addRuns(server.runner, continueRun, failRun)

	waitForCondition(t, 10*time.Second, func() bool {
		_, closes := fakeClientCounts(continueClient)
		_, failCloses := fakeClientCounts(failClient)
		return closes == 1 && failCloses == 1
	}, "the watchdog step-down's teardown")
	if stops, _ := fakeClientCounts(continueClient); stops != 0 {
		t.Fatalf("HA-01: the watchdog step-down sent %d stops to a continue-policy run a successor can adopt, want 0", stops)
	}
	if stops, _ := fakeClientCounts(failClient); stops != 1 {
		t.Fatalf("fail-policy run stops after the watchdog step-down = %d, want 1", stops)
	}
	if continueCtx.Err() == nil {
		t.Fatal("the old leader must stop supervising the handed-off run")
	}
	server.runner.mu.RLock()
	defer server.runner.mu.RUnlock()
	if continueRun.continuityHandoff || continueRun.remoteClientsByTarget != nil || continueRun.Status != "RUNNING" {
		t.Fatalf("handed-off run after teardown: mark=%v clients=%v status=%s, want detached and RUNNING for the successor",
			continueRun.continuityHandoff, continueRun.remoteClientsByTarget, continueRun.Status)
	}
}

// renewalFailingLeaseStore answers renewals with an error once failing is set.
type renewalFailingLeaseStore struct {
	*storage.SQLiteStore
	failing atomic.Bool
}

func (s *renewalFailingLeaseStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	if s.failing.Load() {
		return false, nil, errors.New("connection refused")
	}
	return s.SQLiteStore.TryAcquireSchedulerLeaseTermContext(ctx, name, ownerID, now, ttl)
}

// A renewal-error step-down (the store refuses renewals until the local
// deadline passes) hands off the same way.
func TestRenewalErrorLeaseLossHandsOffContinueRunsWithoutStopping(t *testing.T) {
	sqlite, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlite.Close() })
	store := &renewalFailingLeaseStore{SQLiteStore: sqlite}
	runner := NewTestRunner(10, NewHub(), sqlite, WithRunContinuityKeyWrapper(testContinuityWrapper(t)))
	leadership := newExecutionLeadership(store, "renewal-error-controller")
	leadership.ttl = 300 * time.Millisecond
	runner.leadership = leadership
	runner.durableExecutionFence = true
	t.Cleanup(runner.beginShutdown)
	runner.execution = newDistributedExecutionBackend([]string{"gen-a:9091"}, 200*time.Millisecond, func(context.Context, string) (generatorClient, error) {
		return nil, errors.New("generator unreachable")
	})
	lost := make(chan uint64, 2)
	leadership.setOnTermLoss(func(lostGeneration uint64) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := runner.teardownActiveTestsAfterLeadershipLoss(ctx, lostGeneration); err != nil {
			t.Errorf("teardown: %v", err)
		}
		lost <- lostGeneration
	})
	leadership.tick()
	_, generation := leadership.executionLeaseTerm()
	if generation == 0 {
		t.Fatal("the controller did not acquire the lease")
	}
	continueClient := &startupLifecycleFakeClient{accept: true}
	failClient := &startupLifecycleFakeClient{accept: true}
	continueRun, _ := armedContinueRun("continue", generation, continueClient)
	failRun, _ := armedContinueRun("fail-policy", generation, failClient)
	failRun.Assignment = &GeneratorAssignmentSettings{}
	addRuns(runner, continueRun, failRun)

	store.failing.Store(true)
	time.Sleep(leadership.ttl + 50*time.Millisecond)
	leadership.tick() // the renewal fails after the local deadline: step down
	select {
	case got := <-lost:
		if got != generation {
			t.Fatalf("loss cleanup got generation %d, want the ended term's %d", got, generation)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the renewal-error step-down ran no loss cleanup")
	}
	if stops, closes := fakeClientCounts(continueClient); stops != 0 || closes != 1 {
		t.Fatalf("HA-01: continue-policy run after a renewal-error step-down = stop:%d close:%d, want 0/1", stops, closes)
	}
	if stops, _ := fakeClientCounts(failClient); stops != 1 {
		t.Fatalf("fail-policy run stops = %d, want 1", stops)
	}
}

// The handoff rule applied by the teardown itself, for every run kind.
func TestLeadershipLossTeardownHandsOffOnlyRunsAdoptableUnderTheEndedTerm(t *testing.T) {
	runner, _, leadership := newAdoptionTestRunner(t)
	_, generation := leadership.executionLeaseTerm()
	type runCase struct {
		test     *ManagedTest
		client   *startupLifecycleFakeClient
		wantStop bool
	}
	newCase := func(id string, armed uint64, wantStop bool, adjust func(*ManagedTest)) runCase {
		client := &startupLifecycleFakeClient{accept: true}
		test, _ := armedContinueRun(id, armed, client)
		if adjust != nil {
			adjust(test)
		}
		return runCase{test: test, client: client, wantStop: wantStop}
	}
	cases := []runCase{
		newCase("adoptable", generation, false, nil),
		newCase("fail-policy", generation, true, func(test *ManagedTest) { test.Assignment = &GeneratorAssignmentSettings{} }),
		// An adoption in flight whose checkpoint was not re-armed for this
		// term yet: the successor cannot prove the token the generators hold.
		newCase("armed-for-older-term", generation-1, true, nil),
		newCase("stopping", generation, true, func(test *ManagedTest) { test.Status = "STOPPING" }),
		newCase("finalizing", generation, true, func(test *ManagedTest) { test.remoteFinalizing = true }),
		newCase("evacuating", generation, true, func(test *ManagedTest) {
			test.continuityCheckpoint = `{"version":2,"source":"gen-a:9091","phase":"prepared"}`
		}),
		// A voluntary path's own selection (a rotation's handed-over runs, a
		// graceful mark) is kept even when the rule alone would stop it.
		newCase("marked-before-loss", generation-1, false, func(test *ManagedTest) { test.continuityHandoff = true }),
	}
	staleMark := &ManagedTest{ID: "stale-mark", Status: "COMPLETE", continuityHandoff: true}
	tests := []*ManagedTest{staleMark}
	for _, c := range cases {
		tests = append(tests, c.test)
	}
	addRuns(runner, tests...)
	if !interruptedRunEvacuation(cases[5].test.continuityCheckpoint) {
		t.Fatal("fixture: the evacuating case needs a journal interruptedRunEvacuation accepts")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runner.teardownActiveTestsAfterLeadershipLoss(ctx, generation); err != nil {
		t.Fatalf("teardown: %v", err)
	}
	for _, c := range cases {
		stops, closes := fakeClientCounts(c.client)
		wantStops := 0
		if c.wantStop {
			wantStops = 1
		}
		if stops != wantStops || closes != 1 {
			t.Errorf("%s: stop:%d close:%d, want stop:%d close:1", c.test.ID, stops, closes, wantStops)
		}
	}
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	for _, test := range tests {
		if test.continuityHandoff {
			t.Errorf("%s keeps a handoff mark after the loss teardown; a mark must never reach a later term", test.ID)
		}
	}
}

// Without the ended term's generation, or without run adoption, the teardown
// stops every run nothing marked, as before.
func TestLeadershipLossTeardownStopsContinueRunsWhenAdoptionIsImpossible(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lost    func(generation uint64) uint64
		disable func(*TestRunner)
	}{
		{name: "unknown term", lost: func(uint64) uint64 { return 0 }},
		{name: "adoption disabled", lost: func(g uint64) uint64 { return g }, disable: func(runner *TestRunner) { runner.continuityKeyWrapper = nil }},
		{name: "local execution", lost: func(g uint64) uint64 { return g }, disable: func(runner *TestRunner) { runner.execution = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, _, leadership := newAdoptionTestRunner(t)
			_, generation := leadership.executionLeaseTerm()
			client := &startupLifecycleFakeClient{accept: true}
			test, _ := armedContinueRun("continue", generation, client)
			addRuns(runner, test)
			if tc.disable != nil {
				tc.disable(runner)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := runner.teardownActiveTestsAfterLeadershipLoss(ctx, tc.lost(generation)); err != nil {
				t.Fatalf("teardown: %v", err)
			}
			if stops, _ := fakeClientCounts(client); stops != 1 {
				t.Fatalf("stops = %d, want 1", stops)
			}
		})
	}
}

// A lease lost while acquire-time recovery is still adopting runs: the loss
// cleanup waits for the recovery callback, then hands the adopted
// continue-policy run on without a stop (its checkpoint is armed for the
// ended term) and stops the fail-policy run.
func TestLeaseLossDuringInFlightAdoptionHandsOffAfterRecoveryReturns(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := newLossHandoffServer(t, store)
	server.leadership.ttl = time.Second
	recoveryEntered := make(chan struct{})
	releaseRecovery := make(chan struct{})
	var recoveryReturned atomic.Bool
	var enterOnce sync.Once
	server.executionRecoveryStep = func() error {
		enterOnce.Do(func() { close(recoveryEntered) })
		<-releaseRecovery
		recoveryReturned.Store(true)
		return nil
	}
	server.leadership.tick()
	defer server.leadership.relinquish()
	select {
	case <-recoveryEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("acquire-time recovery did not start")
	}
	_, generation := server.leadership.executionLeaseTerm()
	adoptedClient := &startupLifecycleFakeClient{accept: true}
	failClient := &startupLifecycleFakeClient{accept: true}
	adopted, _ := armedContinueRun("adopted", generation, adoptedClient)
	failRun, _ := armedContinueRun("fail-policy", generation, failClient)
	failRun.Assignment = &GeneratorAssignmentSettings{}
	addRuns(server.runner, adopted, failRun)

	// The term lapses locally while recovery is still running.
	waitForCondition(t, 5*time.Second, func() bool { return !server.leadership.IsLeader() }, "the local deadline to end the term")
	time.Sleep(100 * time.Millisecond)
	if _, closes := fakeClientCounts(adoptedClient); closes != 0 {
		t.Fatal("the loss cleanup ran before the in-flight recovery callback returned")
	}
	close(releaseRecovery)
	waitForCondition(t, 5*time.Second, func() bool {
		_, closes := fakeClientCounts(adoptedClient)
		_, failCloses := fakeClientCounts(failClient)
		return closes == 1 && failCloses == 1
	}, "the loss teardown after recovery returned")
	if !recoveryReturned.Load() {
		t.Fatal("teardown finished before recovery returned")
	}
	if stops, _ := fakeClientCounts(adoptedClient); stops != 0 {
		t.Fatalf("HA-01: a run adopted under the ended term got %d stops, want 0", stops)
	}
	if stops, _ := fakeClientCounts(failClient); stops != 1 {
		t.Fatalf("fail-policy run stops = %d, want 1", stops)
	}
}

// A loss racing an in-place term rotation: whichever ends the term, the
// rotation's handed-over runs are not stopped and the others are, and the
// loss cleanup is given the ended term's generation, never the rotated one.
func TestLossCleanupGetsTheEndedTermsGenerationAcrossARotation(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	leadership := newExecutionLeadership(store, "rotation-loss")
	defer leadership.relinquish()
	var mu sync.Mutex
	var lostGenerations []uint64
	leadership.setOnTermLoss(func(g uint64) {
		mu.Lock()
		lostGenerations = append(lostGenerations, g)
		mu.Unlock()
	})
	lossCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(lostGenerations)
	}
	leadership.tick()
	owner, generation := leadership.executionLeaseTerm()
	if generation == 0 {
		t.Fatal("the controller did not acquire the lease")
	}
	if !leadership.rotateExecutionTerm(context.Background(), generation, owner, nil) {
		t.Fatal("the rotation did not end the term")
	}
	waitForCondition(t, 5*time.Second, func() bool { return lossCount() == 1 }, "the rotation's loss cleanup")
	_, rotated := leadership.executionLeaseTerm()
	// Now the rotated term is lost too, as by the watchdog.
	leadership.mu.Lock()
	leadership.transitionToFollowerLocked()
	leadership.mu.Unlock()
	waitForCondition(t, 5*time.Second, func() bool { return lossCount() == 2 }, "the rotated term's loss cleanup")
	mu.Lock()
	defer mu.Unlock()
	if rotated != generation+1 || lostGenerations[0] != generation || lostGenerations[1] != rotated {
		t.Fatalf("loss cleanups got generations %v (rotated term %d), want [%d %d]", lostGenerations, rotated, generation, generation+1)
	}
}
