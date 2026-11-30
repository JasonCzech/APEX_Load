package api

// Review round 5 regressions for HA-03 and HA-05: adoption preparation under a
// slow, throttled or failing key service; claims that never got a slot; and
// the wrapping key check's unverified grace, background recheck and
// readiness reasons.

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

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// slowKeyService is a key service whose every call takes latency (a Key Vault
// RSA unwrap under load).
type slowKeyService struct {
	keywrap.KeyWrapper
	latency time.Duration
}

func (k slowKeyService) wait(ctx context.Context) error {
	select {
	case <-time.After(k.latency):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (k slowKeyService) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	if err := k.wait(ctx); err != nil {
		return keywrap.WrappedKey{}, err
	}
	return k.KeyWrapper.WrapKey(ctx, plaintext, aad)
}

func (k slowKeyService) UnwrapKey(ctx context.Context, wrapped keywrap.WrappedKey, aad []byte) ([]byte, error) {
	if err := k.wait(ctx); err != nil {
		return nil, err
	}
	return k.KeyWrapper.UnwrapKey(ctx, wrapped, aad)
}

// selectiveKeyService fails the calls whose AAD names a run in fail: with a
// throttling error for the first throttle calls of each such run, or always
// when throttle is 0; or, with hang, blocks them until the call's context ends.
type selectiveKeyService struct {
	keywrap.KeyWrapper
	fail     []string
	throttle int
	hang     bool
	mu       sync.Mutex
	calls    map[string]int
}

func (k *selectiveKeyService) intercept(ctx context.Context, aad []byte) error {
	for _, id := range k.fail {
		if !bytes.Contains(aad, []byte(id)) {
			continue
		}
		k.mu.Lock()
		if k.calls == nil {
			k.calls = map[string]int{}
		}
		k.calls[id]++
		n := k.calls[id]
		k.mu.Unlock()
		if k.hang {
			<-ctx.Done()
			return ctx.Err()
		}
		if k.throttle == 0 || n <= k.throttle {
			return errors.New("ThrottlingException: Rate exceeded (429)")
		}
	}
	return nil
}

func (k *selectiveKeyService) callsFor(id string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.calls[id]
}

func (k *selectiveKeyService) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	if err := k.intercept(ctx, aad); err != nil {
		return keywrap.WrappedKey{}, err
	}
	return k.KeyWrapper.WrapKey(ctx, plaintext, aad)
}

func (k *selectiveKeyService) UnwrapKey(ctx context.Context, wrapped keywrap.WrappedKey, aad []byte) ([]byte, error) {
	if err := k.intercept(ctx, aad); err != nil {
		return nil, err
	}
	return k.KeyWrapper.UnwrapKey(ctx, wrapped, aad)
}

// keyServiceAdoptionFixture is runs runs, each on its own generator, adopted by
// a successor whose execution lease is renewed while the test runs.
func keyServiceAdoptionFixture(t *testing.T, runs int) (*TestRunner, map[string]*ManagedTest, []*haAuditGenerator) {
	t.Helper()
	clients := map[string]generatorClient{}
	runTargets := map[string]string{}
	var all []*haAuditGenerator
	for i := range runs {
		g := &haAuditGenerator{name: fmt.Sprintf("gen-%02d:9091", i)}
		clients[g.name] = g
		runTargets[fmt.Sprintf("kms-run-%02d", i)] = g.name
		all = append(all, g)
	}
	t.Cleanup(func() {
		for _, g := range all {
			g.gone.Store(true)
		}
	})
	runner, tests := adoptionRunsOnOwnGenerators(t, clients, runTargets, false)
	// The lease is renewed as in production, so only the adoption budgets
	// bound the pass.
	renewing, stop := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(renewing)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				runner.leadership.tick()
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-renewing
	})
	return runner, tests, all
}

func claimedGenerators(all []*haAuditGenerator) int {
	claimed := 0
	for _, g := range all {
		if g.claims.Load() > 0 {
			claimed++
		}
	}
	return claimed
}

// M1 (HA-03): with a key service that takes 300 ms a call, 30 runs were
// prepared one after another under the claims' 15 s context: the pass
// expired before any generator was claimed, and every retry repeated it.
// Preparation is now concurrent and has a deadline of its own.
func TestRunAdoptionKeyServiceLatencyDoesNotExhaustThePass(t *testing.T) {
	const runs = 30
	runner, tests, all := keyServiceAdoptionFixture(t, runs)
	runner.continuityKeyWrapper = slowKeyService{KeyWrapper: runner.continuityKeyWrapper, latency: 300 * time.Millisecond}
	started := time.Now()
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("Phase A after %s: %v", time.Since(started).Round(time.Millisecond), err)
	}
	elapsed := time.Since(started)
	if claimed := claimedGenerators(all); claimed != runs {
		t.Errorf("%d of %d generators were claimed", claimed, runs)
	}
	for id, test := range tests {
		if finish, present := adoptionPending(runner, test); !present || finish != "" {
			t.Errorf("run %s = pending %v %q, want adopted", id, present, finish)
		}
	}
	if elapsed > runAdoptionPrepBudget {
		t.Errorf("Phase A took %s for %d runs at 300 ms a key-service call: preparation is not concurrent", elapsed.Round(time.Millisecond), runs)
	}
}

// M1: a throttled key-service call is retried for the run that hit it; it
// neither aborts the pass nor costs any run its adoption.
func TestRunAdoptionThrottledKeyServiceIsRetriedPerRun(t *testing.T) {
	const runs = 6
	runner, tests, all := keyServiceAdoptionFixture(t, runs)
	throttled := &selectiveKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: []string{"kms-run-01", "kms-run-04"}, throttle: 3}
	runner.continuityKeyWrapper = throttled
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("one throttled call aborted the pass for every run: %v", err)
	}
	if claimed := claimedGenerators(all); claimed != runs {
		t.Errorf("%d of %d generators were claimed", claimed, runs)
	}
	for id, test := range tests {
		if finish, present := adoptionPending(runner, test); !present || finish != "" {
			t.Errorf("run %s = pending %v %q, want adopted", id, present, finish)
		}
	}
	for _, id := range throttled.fail {
		if calls := throttled.callsFor(id); calls < 4 {
			t.Errorf("run %s made %d key-service calls, want its throttled call retried", id, calls)
		}
	}
}

// M1: a run whose key service stays unavailable through the preparation
// window is held on its own, as a run whose key material can never be opened
// is; the other runs are adopted in the same pass. (Round 6: it is retried
// until the window ends, not a fixed number of times.)
func TestRunAdoptionOneRunsKeyOutageHoldsOnlyThatRun(t *testing.T) {
	const runs = 4
	runner, tests, all := keyServiceAdoptionFixture(t, runs)
	down := &selectiveKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: []string{"kms-run-02"}}
	runner.continuityKeyWrapper = down
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("one run's key outage aborted the pass for every run: %v", err)
	}
	// At most a second between attempts: about 10 + over a 10 s window.
	if calls := down.callsFor("kms-run-02"); calls < int(runAdoptionPrepBudget/runAdoptionKeyRetryMaxDelay) {
		t.Errorf("the unavailable run made %d key-service calls; want it retried until the window ended", calls)
	}
	for id, test := range tests {
		if id == "kms-run-02" {
			runner.mu.RLock()
			held, resume, reason := interruptedDistributedRunLocked(test), test.adoptedResume, test.Error
			runner.mu.RUnlock()
			if !held || resume != nil || !strings.Contains(reason, "could not be adopted") || !strings.Contains(reason, "ThrottlingException") {
				t.Errorf("unavailable run = held %v, pending %+v, reason %q; want held as interrupted", held, resume, reason)
			}
			continue
		}
		if finish, present := adoptionPending(runner, test); !present || finish != "" {
			t.Errorf("run %s = pending %v %q, want adopted", id, present, finish)
		}
	}
	for _, g := range all {
		for _, offered := range g.offeredRuns() {
			if offered == "kms-run-02" {
				t.Errorf("%s was offered the held run", g.name)
			}
		}
	}
	if claimed := claimedGenerators(all); claimed != runs-1 {
		t.Errorf("%d generators were claimed, want the %d of the adopted runs", claimed, runs-1)
	}
}

// M1: a run whose preparation outlasts the preparation deadline is held as a
// run whose key material could not be opened in time, never classified as a
// key-service failure, and the claims still get their whole budget.
func TestRunAdoptionPreparationDeadlineIsNotKeyAccess(t *testing.T) {
	const runs = 3
	runner, tests, _ := keyServiceAdoptionFixture(t, runs)
	hanging := &selectiveKeyService{KeyWrapper: runner.continuityKeyWrapper, fail: []string{"kms-run-00"}, hang: true}
	runner.continuityKeyWrapper = hanging
	started := time.Now()
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("a run whose preparation hung aborted the pass: %v", err)
	}
	if elapsed := time.Since(started); elapsed > runAdoptionPrepBudget+runAdoptionStepFloor {
		t.Errorf("Phase A took %s", elapsed.Round(time.Millisecond))
	}
	if calls := hanging.callsFor("kms-run-00"); calls != 1 {
		t.Errorf("the hung run was retried %d times: an expired preparation is not a key-service failure", calls-1)
	}
	runner.mu.RLock()
	held, reason := interruptedDistributedRunLocked(tests["kms-run-00"]), tests["kms-run-00"].Error
	runner.mu.RUnlock()
	if !held || !strings.Contains(reason, errRunAdoptionPrepDeadline.Error()) || strings.Contains(reason, errRunAdoptionKeyAccess.Error()) {
		t.Errorf("hung run = held %v, reason %q; want held for the preparation deadline", held, reason)
	}
	for _, id := range []string{"kms-run-01", "kms-run-02"} {
		if finish, present := adoptionPending(runner, tests[id]); !present || finish != "" {
			t.Errorf("run %s = pending %v %q, want adopted", id, present, finish)
		}
	}
}

// L5: a generator whose claim never got a slot before the pass ended was
// reported as answered with no client and no error, so its runs dialled it
// again out of band. It is now unanswered, with the reason.
func TestRunAdoptionClaimWithoutASlotIsNotAnAnswer(t *testing.T) {
	const silent = 150 // far more than the claim slots
	byTarget := map[string][]generatorrpc.RunAdoption{}
	var targets []string
	for i := range silent {
		target := fmt.Sprintf("silent-%03d", i)
		targets = append(targets, target)
		byTarget[target] = []generatorrpc.RunAdoption{{TestID: "run-" + target}}
	}
	var dials atomic.Int32
	b := newDistributedExecutionBackend(targets, time.Second, func(context.Context, string) (generatorClient, error) {
		dials.Add(1)
		return &silentClaimClient{hang: true}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	results := b.claimRunAdoptions(ctx, byTarget, 4, "owner", time.Now().Add(time.Minute))
	var answered, budget int
	for target, result := range results {
		if result.err == nil || result.client != nil {
			answered++
			t.Logf("%s = client %v, err %v", target, result.client != nil, result.err)
			continue
		}
		if strings.Contains(result.err.Error(), "pass budget was exhausted") {
			budget++
			if !runAdoptionClaimUnanswered(result.err) {
				t.Errorf("%s: %v is not an unanswered claim", target, result.err)
			}
		}
	}
	if len(results) != silent || answered != 0 {
		t.Fatalf("%d of %d silent generators were reported answered (%d results)", answered, silent, len(results))
	}
	if budget == 0 || int(dials.Load())+budget != silent {
		t.Errorf("%d claims reported the exhausted budget, %d targets were dialled; want every undialled target to report it", budget, dials.Load())
	}
	// No step re-dials such a target out of band.
	retried := 0
	pass := newRunAdoptionDials(b)
	defer pass.close()
	before := dials.Load()
	for target, result := range results {
		if !strings.Contains(result.err.Error(), "pass budget was exhausted") {
			continue
		}
		if _, err := b.retainRunAdoptionTarget(context.Background(), results, pass, target); err == nil {
			retried++
		}
	}
	if retried != 0 || dials.Load() != before {
		t.Errorf("%d unclaimed targets were retained, %d dialled again", retried, dials.Load()-before)
	}
}

// outageKey fails every unwrap while down (a key service that cannot be
// reached).
type outageKey struct {
	keywrap.KeyWrapper
	down *atomic.Bool
}

func (k outageKey) UnwrapKey(ctx context.Context, wrapped keywrap.WrappedKey, aad []byte) ([]byte, error) {
	if k.down.Load() {
		return nil, errors.New("key service unreachable")
	}
	return k.KeyWrapper.UnwrapKey(ctx, wrapped, aad)
}

// L1: phase 1 of a rotation on a controller whose active key service was out
// for the transient grace contended unverified, never recorded the new key's
// canary, and reported ready, so the gate before phase 2 passed although phase
// 2 was then refused everywhere. It is now degraded (wrapping_key_unverified)
// until the check completes in the background, which records the canary.
func TestUnverifiedPhaseOneIsSurfacedAndCompletedInTheBackground(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	oldKey, newKey := testWrappingKey(t, 1, "old"), testWrappingKey(t, 2, "new")
	if err := verifyInstallationWrappingKey(ctx, store, oldKey, false); err != nil {
		t.Fatal(err)
	}
	var down atomic.Bool
	down.Store(true)
	phase1, _ := keywrap.NewKeyRingWrapper(outageKey{KeyWrapper: oldKey, down: &down}, newKey)
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(phase1))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	server.wrappingKey.recheck, server.wrappingKey.grace = 50*time.Millisecond, 300*time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("did not contend after the transient grace")
	}
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusDegraded || check.Details["reason"] != "wrapping_key_unverified" {
		t.Fatalf("readiness while unverified = %+v", check)
	}
	down.Store(false) // the key service is back
	waitFor(t, "the background check to complete", func() bool {
		status := server.wrappingKey.checkStatus()
		return !status.unverified && status.previousUnrecorded == 0
	})
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusReady {
		t.Fatalf("readiness once verified = %+v", check)
	}
	phase2, _ := keywrap.NewKeyRingWrapper(newKey, oldKey)
	if err := verifyInstallationWrappingKey(ctx, store, phase2, false); err != nil {
		t.Fatalf("phase 2 after the background check: %v", err)
	}
}

// L1: a key the outage hid that the installation refuses is recorded as a
// mismatch by the background check. (Round 6: the check then goes on, so a
// key the installation accepts later lets the controller contend again.)
func TestUnverifiedWrongKeyIsRecordedAsAMismatchInTheBackground(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(ctx, store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	var down atomic.Bool
	down.Store(true)
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(outageKey{KeyWrapper: testWrappingKey(t, 2, "wrong"), down: &down}))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	server.wrappingKey.recheck, server.wrappingKey.grace = 50*time.Millisecond, 300*time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("did not contend after the transient grace")
	}
	down.Store(false)
	waitFor(t, "the background check to record the mismatch", func() bool {
		return errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyMismatch)
	})
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_mismatch" {
		t.Fatalf("readiness = %+v", check)
	}
	server.wrappingKey.mu.Lock()
	retrying := server.wrappingKey.retrying
	server.wrappingKey.mu.Unlock()
	if !retrying {
		t.Fatal("the background check stopped at the mismatch")
	}
}

// Reviewer note: the background recheck is a server background task, so
// shutdown waits for it; it backs off while it fails, and it is not started for
// a full canary set, which only a rebind clears.
func TestWrappingKeyBackgroundRecheckIsBoundedAndTracked(t *testing.T) {
	ctx := context.Background()
	t.Run("tracked by shutdown, and backs off", func(t *testing.T) {
		store := testCanaryStore(t)
		oldKey := testWrappingKey(t, 1, "old")
		if err := verifyInstallationWrappingKey(ctx, store, oldKey, false); err != nil {
			t.Fatal(err)
		}
		var open atomic.Bool
		var seals atomic.Int32
		never := countingSealGate{sealGate: sealGate{KeyWrapper: testWrappingKey(t, 2, "new"), open: &open}, attempts: &seals}
		ring, _ := keywrap.NewKeyRingWrapper(oldKey, never)
		runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(ring))
		t.Cleanup(runner.beginShutdown)
		server := &Server{runner: runner, store: store}
		server.wrappingKey.recheck = 20 * time.Millisecond
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		if !server.awaitInstallationWrappingKey(runCtx) {
			t.Fatal("the active key was refused")
		}
		seals.Store(0)
		time.Sleep(1200 * time.Millisecond)
		// Without backoff: one attempt every 20 ms, about 60.
		if attempts := seals.Load(); attempts == 0 || attempts > 12 {
			t.Errorf("%d recheck attempts in 1.2 s at a 20 ms interval; want them backed off", attempts)
		}
		short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		defer stop()
		if err := server.waitForBackground(short); err == nil {
			t.Fatal("shutdown did not wait for the running recheck")
		}
		cancel()
		if err := server.waitForBackground(ctx); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("not started for a full set", func(t *testing.T) {
		store := testCanaryStore(t)
		oldKey := testWrappingKey(t, 1, "old")
		if err := verifyInstallationWrappingKey(ctx, store, oldKey, false); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < maxInstallationKeyCanaries-1; i++ {
			typo, _ := keywrap.NewKeyRingWrapper(oldKey, testWrappingKey(t, byte(10+i), "typo"))
			if err := verifyInstallationWrappingKey(ctx, store, typo, false); err != nil {
				t.Fatal(err)
			}
		}
		ring, _ := keywrap.NewKeyRingWrapper(oldKey, testWrappingKey(t, 200, "next"))
		runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(ring))
		t.Cleanup(runner.beginShutdown)
		server := &Server{runner: runner, store: store}
		server.wrappingKey.recheck = 20 * time.Millisecond
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		if !server.awaitInstallationWrappingKey(runCtx) {
			t.Fatal("the active key was refused")
		}
		server.wrappingKey.mu.Lock()
		retrying, status := server.wrappingKey.retrying, server.wrappingKey.status
		server.wrappingKey.mu.Unlock()
		if retrying || !status.canarySetFull {
			t.Fatalf("full set: retrying %v, status %+v; want surfaced and not retried", retrying, status)
		}
	})
}

// countingSealGate counts seal attempts of a sealGate.
type countingSealGate struct {
	sealGate
	attempts *atomic.Int32
}

func (k countingSealGate) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	k.attempts.Add(1)
	return k.sealGate.WrapKey(ctx, plaintext, aad)
}

// L3: readiness names one reason; a set rebind override is not hidden by a
// previous key whose canary is not recorded, and the message names both.
func TestWrappingKeyReadinessReasonsArePrioritized(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	server := &Server{store: store}
	server.wrappingKey.rebindSet = true
	server.wrappingKey.status = wrappingKeyCheckStatus{previousUnrecorded: 1, unverified: true}
	check := server.metadataStoreReadiness(ctx)
	if check.Status != readinessStatusDegraded || check.Details["reason"] != "wrapping_key_rebind_set" ||
		!strings.Contains(check.Message, wrappingKeyRebindEnvVar+" is set") || !strings.Contains(check.Message, "not verified") || !strings.Contains(check.Message, "canary is not recorded") {
		t.Fatalf("readiness = %+v", check)
	}
	server.wrappingKey.rebindSet = false
	if check := server.metadataStoreReadiness(ctx); check.Details["reason"] != "wrapping_key_unverified" || !strings.Contains(check.Message, "canary is not recorded") {
		t.Fatalf("readiness = %+v", check)
	}
	server.wrappingKey.status = wrappingKeyCheckStatus{previousUnrecorded: 1, canarySetFull: true}
	if check := server.metadataStoreReadiness(ctx); check.Details["reason"] != "wrapping_key_canary_set_full" {
		t.Fatalf("readiness = %+v", check)
	}
}

// sealContinueRuns stores continue-policy runs (ID -> status) whose tokens
// key sealed, through one controller that then goes away. An ended run is
// stored as a row written before terminal runs retired their checkpoint
// (HA-16): it keeps its sealed token, as such rows do after an upgrade, since
// no migration rewrites them. (sealRetiredRun stores one ended since.)
func sealContinueRuns(t *testing.T, store *storage.SQLiteStore, key keywrap.KeyWrapper, runs map[string]string) {
	t.Helper()
	sealer := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(key))
	leadership := newExecutionLeadership(store, "sealer")
	leadership.tick()
	sealer.leadership, sealer.durableExecutionFence = leadership, true
	for id, status := range runs {
		test := storedContinueRun(t, sealer, store, id, "continue")
		if status != "RUNNING" {
			ended := time.Now().UTC()
			if err := store.UpdateTestStatus(id, status, &ended, ""); err != nil {
				t.Fatal(err)
			}
			writePreRetireContinuityCheckpoint(t, store, id, test.continuityCheckpoint)
		}
	}
	owner, _ := leadership.executionLeaseTerm()
	sealer.beginShutdown()
	if err := store.ReleaseSchedulerLease(executionLeaseName, owner); err != nil {
		t.Fatal(err)
	}
}

// L4 (owner decision): the authoring receipt key alone never refuses a key: it
// is sealed once, so an installation that replaced its key after it was
// created, with no run sealed since, would refuse leadership everywhere. It
// only warns; a refused run token with nothing opening still refuses.
func TestAuthoringReceiptKeyAloneNeverRefusesTheFirstCanary(t *testing.T) {
	ctx := context.Background()
	installed, replacement := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "replacement")
	newServer := func(t *testing.T, store *storage.SQLiteStore, key keywrap.KeyWrapper) *Server {
		runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(key), WithExecutionLeadership(newExecutionLeadership(store, "starting")))
		t.Cleanup(runner.beginShutdown)
		return &Server{runner: runner, store: store}
	}
	sealReceipt := func(t *testing.T, store *storage.SQLiteStore) {
		wrapped, err := installed.WrapKey(ctx, make([]byte, 32), []byte(authoringReceiptCredentialKeyAAD))
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := store.CompareAndSwapSetting(authoringReceiptCredentialKeySetting, "", haAuditMarshalJSON(t, wrapped)); err != nil || !ok {
			t.Fatal(err)
		}
	}
	t.Run("the receipt key alone: recorded, with a warning", func(t *testing.T) {
		logs := captureLogs(t)
		store := testCanaryStore(t)
		sealReceipt(t, store)
		server := newServer(t, store, replacement)
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if !server.awaitInstallationWrappingKey(runCtx) {
			t.Fatalf("the receipt key alone refused the replacement key: %v", server.wrappingKey.mismatchError())
		}
		if raw, _ := store.GetSetting(installationWrappingKeyCanariesSetting); raw == "" || !strings.Contains(logs.String(), "cannot open some older sealed data") {
			t.Fatalf("canary %q, log:\n%s", raw, logs.String())
		}
	})
	t.Run("the receipt key and an ended run's token, none opens: refused", func(t *testing.T) {
		store := testCanaryStore(t)
		sealReceipt(t, store)
		sealContinueRuns(t, store, installed, map[string]string{"ended-run": "COMPLETE"})
		server := newServer(t, store, replacement)
		runCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		if server.awaitInstallationWrappingKey(runCtx) {
			t.Fatal("a key no run token opens recorded the first canary")
		}
		if !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyUnverified) {
			t.Fatalf("recorded mismatch = %v", server.wrappingKey.mismatchError())
		}
	})
}
