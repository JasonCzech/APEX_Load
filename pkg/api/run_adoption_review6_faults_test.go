package api

// Review round 6 regressions for HA-03 and HA-05: the shared preparation
// window (no pass retried for ever, no fixed attempt count), permanent
// key-service refusals, runs held when every run's key service fails (round 8
// removed the hand-off), late committed-evacuation promotion, live-table
// budget accounting, and the wrapping key recheck (a rebind during an outage,
// a mismatch while leading).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
)

// refusingKeyService refuses, for good, every call whose AAD names a run in
// refuse (a disabled key, or a permission removed), and counts the calls; with
// transient it fails them as an outage instead. Without refuse it applies to
// every call.
type refusingKeyService struct {
	keywrap.KeyWrapper
	refuse    []string
	transient bool
	mu        sync.Mutex
	calls     map[string]int
}

func (k *refusingKeyService) intercept(aad []byte) error {
	match := len(k.refuse) == 0
	id := "*"
	for _, candidate := range k.refuse {
		if bytes.Contains(aad, []byte(candidate)) {
			match, id = true, candidate
		}
	}
	if !match {
		return nil
	}
	k.mu.Lock()
	if k.calls == nil {
		k.calls = map[string]int{}
	}
	k.calls[id]++
	k.mu.Unlock()
	if k.transient {
		return errors.New("key service unreachable: dial tcp: i/o timeout")
	}
	return fmt.Errorf("Azure Key Vault unwrapkey returned 403: %w", keywrap.ErrKeyServiceRefused)
}

func (k *refusingKeyService) callsFor(id string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.calls[id]
}

func (k *refusingKeyService) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	if err := k.intercept(aad); err != nil {
		return keywrap.WrappedKey{}, err
	}
	return k.KeyWrapper.WrapKey(ctx, plaintext, aad)
}

func (k *refusingKeyService) UnwrapKey(ctx context.Context, wrapped keywrap.WrappedKey, aad []byte) ([]byte, error) {
	if err := k.intercept(aad); err != nil {
		return nil, err
	}
	return k.KeyWrapper.UnwrapKey(ctx, wrapped, aad)
}

func heldInterrupted(runner *TestRunner, test *ManagedTest) (bool, string) {
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	return interruptedDistributedRunLocked(test), test.Error
}

// H1: a lone run whose preparation took more than the old 5 s per-run budget
// was never prepared, and "no run could be prepared" retried the pass for
// ever. It is adopted within the shared window.
func TestRunAdoptionLoneSlowRunIsAdoptedWithinTheWindow(t *testing.T) {
	runner, tests, all := keyServiceAdoptionFixture(t, 1)
	runner.continuityKeyWrapper = slowKeyService{KeyWrapper: runner.continuityKeyWrapper, latency: 2600 * time.Millisecond}
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("Phase A: %v", err)
	}
	if finish, present := adoptionPending(runner, tests["kms-run-00"]); !present || finish != "" || claimedGenerators(all) != 1 {
		t.Fatalf("lone slow run = pending %v %q, %d generators claimed; want adopted", present, finish, claimedGenerators(all))
	}
}

// H1: a run that cannot be prepared within the window is held (the
// classifier ends it FAILED once its generators prove it stopped), and the
// pass completes: it is never retried for it.
func TestRunAdoptionRunSlowerThanTheWindowIsHeldAndRecoveryCompletes(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 1)
	runner.continuityKeyWrapper = slowKeyService{KeyWrapper: runner.continuityKeyWrapper, latency: runAdoptionPrepBudget * 3 / 4}
	started := time.Now()
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("Phase A was not completed for a run slower than the window: %v", err)
	}
	if elapsed := time.Since(started); elapsed > runAdoptionPrepBudget+runAdoptionStepFloor {
		t.Errorf("Phase A took %s", elapsed.Round(time.Millisecond))
	}
	held, reason := heldInterrupted(runner, tests["kms-run-00"])
	if !held || !strings.Contains(reason, errRunAdoptionPrepDeadline.Error()) || !strings.Contains(reason, "pending FAILED cleanup proof") {
		t.Fatalf("slow run = held %v, reason %q; want held, to end FAILED", held, reason)
	}
}

// M2: a throttle that clears on the fifth call is retried until it clears,
// while the window lasts: the run is adopted, not held.
func TestRunAdoptionThrottleIsRetriedUntilTheWindowEnds(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 3)
	throttled := &selectiveKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: []string{"kms-run-01"}, throttle: 4}
	runner.continuityKeyWrapper = throttled
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatal(err)
	}
	if held, reason := heldInterrupted(runner, tests["kms-run-01"]); held {
		t.Fatalf("a run whose throttle cleared inside the window was held after %d calls: %q", throttled.callsFor("kms-run-01"), reason)
	}
	if finish, present := adoptionPending(runner, tests["kms-run-01"]); !present || finish != "" {
		t.Fatalf("throttled run = pending %v %q", present, finish)
	}
}

// M2 / design: runs the window ends before they begin are held without a
// key-service call, runs it cuts short are held, the rest are adopted, and
// the pass completes.
func TestRunAdoptionRunsTheWindowDoesNotReachAreHeld(t *testing.T) {
	// One worker per run, at most runAdoptionPrepWorkers (64). With 2 or 3
	// calls of 3 s a run, the first 64 fit the window, the next 64 are cut
	// short, and the rest never start.
	const runs = 2*runAdoptionPrepWorkers + 12
	runner, tests, _ := keyServiceAdoptionFixture(t, runs)
	counted := &countingSlowKeyService{slowKeyService: slowKeyService{KeyWrapper: runner.continuityKeyWrapper, latency: 3 * time.Second}}
	runner.continuityKeyWrapper = counted
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("Phase A: %v", err)
	}
	adopted, held, untouched := 0, 0, 0
	for id, test := range tests {
		if finish, present := adoptionPending(runner, test); present && finish == "" {
			adopted++
			continue
		}
		if ok, _ := heldInterrupted(runner, test); ok {
			held++
			if counted.callsFor(id) == 0 {
				untouched++
			}
			continue
		}
		t.Errorf("run %s is neither adopted nor held", id)
	}
	if adopted != runAdoptionPrepWorkers || held != runs-runAdoptionPrepWorkers || untouched == 0 {
		t.Fatalf("adopted %d, held %d (%d without a key call); want %d adopted and the rest held", adopted, held, untouched, runAdoptionPrepWorkers)
	}
}

type countingSlowKeyService struct {
	slowKeyService
	mu    sync.Mutex
	calls map[string]int
}

func (k *countingSlowKeyService) note(aad []byte) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.calls == nil {
		k.calls = map[string]int{}
	}
	// Longest IDs first: kms-run-10 is a prefix of kms-run-100.
	for i := 999; i >= 0; i-- {
		id := fmt.Sprintf("kms-run-%02d", i)
		if bytes.Contains(aad, []byte(id)) {
			k.calls[id]++
			return
		}
	}
}

func (k *countingSlowKeyService) callsFor(id string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.calls[id]
}

func (k *countingSlowKeyService) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	k.note(aad)
	return k.slowKeyService.WrapKey(ctx, plaintext, aad)
}

func (k *countingSlowKeyService) UnwrapKey(ctx context.Context, wrapped keywrap.WrappedKey, aad []byte) ([]byte, error) {
	k.note(aad)
	return k.slowKeyService.UnwrapKey(ctx, wrapped, aad)
}

// H1 / design rule 3: a key the key service refuses for good (Azure 403/404,
// AWS DisabledException and the like) is not retried: that run is held as a
// key mismatch for the run while the others are adopted.
func TestRunAdoptionPermanentKeyRefusalHoldsThatRunAtOnce(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 3)
	refusing := &refusingKeyService{KeyWrapper: runner.continuityKeyWrapper, refuse: []string{"kms-run-01"}}
	runner.continuityKeyWrapper = refusing
	started := time.Now()
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > runAdoptionPrepBudget/2 {
		t.Errorf("Phase A took %s: a permanent refusal was retried", elapsed.Round(time.Millisecond))
	}
	if calls := refusing.callsFor("kms-run-01"); calls != 1 {
		t.Errorf("the refused run made %d key-service calls, want 1", calls)
	}
	held, reason := heldInterrupted(runner, tests["kms-run-01"])
	if !held || !strings.Contains(reason, "could not be adopted") || !strings.Contains(reason, errRunAdoptionKeyRefused.Error()) {
		t.Fatalf("refused run = held %v, reason %q", held, reason)
	}
	for _, id := range []string{"kms-run-00", "kms-run-02"} {
		if finish, present := adoptionPending(runner, tests[id]); !present || finish != "" {
			t.Errorf("run %s = pending %v %q, want adopted", id, present, finish)
		}
	}
}

// Round 8 rule (no key-fault hand-off): when every run's key service fails
// (a missing workload identity, a network policy, a disabled key), the runs
// are held, the pass completes, and the controller keeps leading: a key fault
// never blocks admission, and the epoch keeper claims as usual.
func TestRunAdoptionKeyFaultForEveryRunHoldsThemAndRecoveryCompletes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transient bool
		within    time.Duration
	}{
		{name: "a key the service refuses", within: runAdoptionPrepBudget / 2},
		{name: "a key service this controller cannot reach", transient: true, within: runAdoptionPrepBudget + runAdoptionStepFloor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, tests, _ := keyServiceAdoptionFixture(t, 3)
			runner.continuityKeyWrapper = &refusingKeyService{KeyWrapper: runner.continuityKeyWrapper, transient: tc.transient}
			started := time.Now()
			if err := runner.adoptOrphanedRuns(); err != nil {
				t.Fatalf("Phase A = %v, want the runs held and recovery complete", err)
			}
			if elapsed := time.Since(started); elapsed > tc.within {
				t.Errorf("Phase A took %s", elapsed.Round(time.Millisecond))
			}
			if !runner.leadership.IsLeader() {
				t.Fatal("the controller stepped down for a key fault")
			}
			for id, test := range tests {
				if held, reason := heldInterrupted(runner, test); !held || !strings.Contains(reason, "pending FAILED cleanup proof") {
					t.Errorf("run %s = held %v, reason %q; want held, to end FAILED", id, held, reason)
				}
			}
		})
	}
}

// Round 8 rule: a run whose key material the controller's key does not open
// is held as a mismatch, whether or not the controller's own key is verified.
func TestRunAdoptionKeyThatOpensNoRunHoldsThem(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 2)
	runner.continuityKeyWrapper = testWrappingKey(t, 9, "wrong")
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("Phase A = %v", err)
	}
	for id, test := range tests {
		if held, reason := heldInterrupted(runner, test); !held || !strings.Contains(reason, errRunAdoptionKeyMismatch.Error()) {
			t.Errorf("run %s = held %v, reason %q; want held as a mismatch", id, held, reason)
		}
	}
}

// M1: a committed-evacuation run whose preparation the window ended (the
// promotion's context expired) is unavailable, held on its own, never a
// fatal error that abandons the pass for every run.
func TestLateCommittedEvacuationPromotionIsUnavailableNotFatal(t *testing.T) {
	tr, store, test, generation, owner, token, previous, next := evacuationCheckpointFixture(t)
	tr.armRunContinuity(context.Background(), test, generation, owner, token, previous)
	guard, err := tr.beginRunEvacuationCheckpoint(context.Background(), test, generation, owner, "gen-a", token, previous, next, runEvacuationCapacity{})
	if err != nil {
		t.Fatal(err)
	}
	if guard, err = tr.markRunEvacuationStaged(context.Background(), test, guard, generation, owner, []string{"gen-b"}, runEvacuationStagedTiming{}); err != nil {
		t.Fatal(err)
	}
	if guard, err = tr.markRunEvacuationSourceFenced(context.Background(), test, guard, generation, owner); err != nil {
		t.Fatal(err)
	}
	if _, err = tr.markRunEvacuationReplacementCommitted(context.Background(), test, guard, generation, owner); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseSchedulerLease(executionLeaseName, owner); err != nil {
		t.Fatal(err)
	}
	successor := newExecutionLeadership(store, "late-promotion-successor")
	successor.tick()
	newOwner, newGeneration := successor.executionLeaseTerm()
	tr.leadership = successor
	b := newDistributedExecutionBackend([]string{"gen-b"}, time.Second, func(context.Context, string) (generatorClient, error) { return nil, errors.New("unused") })
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancel()
	prep := tr.prepareRunAdoptionCandidate(ctx, b, test, newGeneration, newOwner)
	tr.mu.RLock()
	journal := interruptedRunEvacuation(test.continuityCheckpoint)
	tr.mu.RUnlock()
	if prep.fatal != nil || !errors.Is(prep.unavailable, errRunAdoptionPrepDeadline) || !journal {
		t.Fatalf("late promotion = fatal %v, unavailable %v, journal %v; want an unavailable run still under its journal", prep.fatal, prep.unavailable, journal)
	}
}

// L2: a run prepared again under the same term (a later pass) replaces its
// own registration; counting both against its new reservation failed a
// healthy run with "memory budget is exhausted".
func TestLiveTableRestoreUnderTheSameTermIsNotCountedTwice(t *testing.T) {
	runner, _, test := newLiveRuntimeFixture(t, "durable", "discard")
	term, err := runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.restoreLiveTables(context.Background(), test, term); err != nil {
		t.Fatal(err)
	}
	own := runner.liveRun(test.ID)
	if own == nil || own.term != term {
		t.Fatalf("restored registration = %+v", own)
	}
	// Another run of the project takes the rest of its budget but this run's.
	runner.liveTablesMu.Lock()
	runner.liveTables["neighbour"] = &runLiveTables{projectID: test.ProjectID, budget: liveTableProjectBudget - 2*own.budget + 1}
	runner.liveTablesMu.Unlock()
	t.Cleanup(func() {
		runner.liveTablesMu.Lock()
		delete(runner.liveTables, "neighbour")
		runner.liveTablesMu.Unlock()
	})
	if err := runner.restoreLiveTables(context.Background(), test, term); err != nil {
		t.Fatalf("restoring the run again under its term: %v", err)
	}
	runner.liveTablesMu.Lock()
	reserved := runner.liveTablesRecoveryReserved
	runner.liveTablesMu.Unlock()
	if reserved != 0 {
		t.Fatalf("%d bytes still reserved after the restore", reserved)
	}
}

// M3: a rebind requested on a start whose key service was out for the
// transient grace is applied by the background check once the key service
// answers: the key the operator meant to adopt becomes the installation's.
func TestRebindRequestedDuringAnOutageIsAppliedWhenTheKeyServiceAnswers(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(ctx, store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	t.Setenv(wrappingKeyRebindEnvVar, "1")
	var down atomic.Bool
	down.Store(true)
	newKey := testWrappingKey(t, 2, "replacement")
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(sealingOutageKey{outageKey{KeyWrapper: newKey, down: &down}}))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	server.wrappingKey.recheck, server.wrappingKey.grace = 50*time.Millisecond, 300*time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("did not contend")
	}
	down.Store(false)
	waitFor(t, "the rebind to be applied", func() bool {
		return verifyInstallationWrappingKey(ctx, store, newKey, false) == nil
	})
	if err := server.wrappingKey.mismatchError(); err != nil {
		t.Fatalf("the rebound key was recorded as a mismatch: %v", err)
	}
	if check := server.metadataStoreReadiness(ctx); check.Details["reason"] != "wrapping_key_rebind_set" {
		t.Fatalf("readiness = %+v", check)
	}
}

// sealingOutageKey is outageKey whose sealing fails too while down.
type sealingOutageKey struct{ outageKey }

func (k sealingOutageKey) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	if k.down.Load() {
		return keywrap.WrappedKey{}, errors.New("key service unreachable")
	}
	return k.KeyWrapper.WrapKey(ctx, plaintext, aad)
}

// M3: a mismatch the background check finds while the controller leads
// makes it step down, and it does not contend again until a check accepts
// its key; readiness names a set rebind override even while not ready.
func TestBackgroundMismatchWhileLeadingStepsDownUntilTheKeyIsAccepted(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(ctx, store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	var down atomic.Bool
	down.Store(true)
	wrong := testWrappingKey(t, 2, "wrong")
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(outageKey{KeyWrapper: wrong, down: &down}))
	t.Cleanup(runner.beginShutdown)
	leadership := newExecutionLeadership(store, "unverified-leader")
	server := &Server{runner: runner, store: store, leadership: leadership}
	server.wrappingKey.recheck, server.wrappingKey.grace = 50*time.Millisecond, 300*time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("did not contend after the transient grace")
	}
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("did not lead")
	}
	down.Store(false)
	waitFor(t, "the controller to step down", func() bool { return !leadership.IsLeader() })
	if !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyMismatch) {
		t.Fatalf("mismatch = %v", server.wrappingKey.mismatchError())
	}
	// Past the cooldown, it still does not contend while its key is refused.
	leadership.mu.Lock()
	leadership.acquireNotBefore = time.Time{}
	leadership.mu.Unlock()
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("a controller whose key the installation refuses contended again")
	}
	t.Setenv(wrappingKeyRebindEnvVar, "1")
	server.wrappingKey.mu.Lock()
	server.wrappingKey.rebindSet = true
	server.wrappingKey.mu.Unlock()
	if check := server.metadataStoreReadiness(ctx); check.Details["reason"] != "wrapping_key_mismatch" || !strings.Contains(check.Message, wrappingKeyRebindEnvVar+" is set") {
		t.Fatalf("readiness = %+v; want the mismatch, naming the set rebind", check)
	}
	// The installation accepts the key (an operator rebinds it elsewhere):
	// the next background check clears the mismatch and it contends again.
	if err := verifyInstallationWrappingKey(ctx, store, wrong, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the background check to accept the key", func() bool { return server.wrappingKey.mismatchError() == nil })
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("the controller did not contend again once its key was accepted")
	}
	leadership.relinquish()
}
