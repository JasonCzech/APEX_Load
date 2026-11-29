package api

// Regression tests for review round 4 of the HA-03/HA-05/HA-07 fixes (M1,
// M2, L3, L4, L5 and the first canary's bootstrap rule).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/keywrap"
)

// M1 (HA-03): far more hung runs than any bound on concurrent steps; every
// healthy run is still secured at once.
func TestRunAdoptionManyHungRunsDoNotDelaySecuringTheOthers(t *testing.T) {
	const hungRuns = 96
	clients := map[string]generatorClient{}
	runTargets := map[string]string{}
	var all, healthy []*haAuditGenerator
	for i := range hungRuns {
		hung := &hangingCapacityGenerator{&haAuditGenerator{name: fmt.Sprintf("gen-hung-%02d:9091", i)}}
		clients[hung.name] = hung
		runTargets[fmt.Sprintf("r4b-hung-%02d", i)] = hung.name
		all = append(all, hung.haAuditGenerator)
	}
	for i := range 4 {
		g := &haAuditGenerator{name: fmt.Sprintf("gen-ok-%d:9091", i)}
		clients[g.name] = g
		runTargets[fmt.Sprintf("r4b-ok-%d", i)] = g.name
		all = append(all, g)
		healthy = append(healthy, g)
	}
	t.Cleanup(func() {
		for _, g := range all {
			g.gone.Store(true)
		}
	})
	runner, tests := adoptionRunsOnOwnGenerators(t, clients, runTargets, true)
	runner.execution.(*distributedExecutionBackend).enableRunSupervision(time.Minute, 10*time.Second)
	started := time.Now()
	elapsed := haAuditRunBounded(t, "adoptOrphanedRuns", runner.adoptOrphanedRuns)
	var worst time.Duration
	for i, g := range healthy {
		if finish, present := adoptionPending(runner, tests[fmt.Sprintf("r4b-ok-%d", i)]); !present || finish != "" {
			t.Errorf("healthy run on %s = pending %v %q", g.name, present, finish)
		}
		secured := g.calls(&g.supervisionClaims)
		if len(secured) == 0 {
			t.Errorf("%s was never secured", g.name)
			continue
		}
		worst = max(worst, secured[0].at.Sub(started))
	}
	if worst > 3*time.Second {
		t.Errorf("a healthy run was secured %s after the takeover, behind %d hung runs", worst.Round(time.Millisecond), hungRuns)
	}
	if elapsed > 2*podCapacityAdoptionCallTimeout {
		t.Errorf("Phase A took %s with %d hung runs", elapsed.Round(time.Millisecond), hungRuns)
	}
}

// sealGate is a key whose sealing fails until opened (a new KMS key whose
// Encrypt permission is not granted yet).
type sealGate struct {
	keywrap.KeyWrapper
	open *atomic.Bool
}

func (k sealGate) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	if !k.open.Load() {
		return keywrap.WrappedKey{}, errors.New("AccessDeniedException")
	}
	return k.KeyWrapper.WrapKey(ctx, plaintext, aad)
}

// M2: phase 1 of a rotation whose new key cannot seal its canary yet is
// accepted (the active key is the installation's) but surfaced: readiness is
// degraded with wrapping_key_previous_unrecorded, and the canary is retried in
// the background until it is recorded, after which phase 2 is accepted.
func TestPreviousKeyCanaryThatCannotBeRecordedIsSurfacedAndRetried(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	oldKey, newKey := testWrappingKey(t, 1, "old"), testWrappingKey(t, 2, "new")
	if err := verifyInstallationWrappingKey(ctx, store, oldKey, false); err != nil {
		t.Fatal(err)
	}
	var open atomic.Bool
	phase1, _ := keywrap.NewKeyRingWrapper(oldKey, sealGate{KeyWrapper: newKey, open: &open})
	status, err := verifyInstallationWrappingKeyStatus(ctx, store, phase1, false, nil)
	if err != nil || status.previousUnrecorded != 1 {
		t.Fatalf("phase 1 with a key that cannot seal = %+v, %v; want accepted and one previous key unrecorded", status, err)
	}

	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(phase1))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	server.wrappingKey.recheck = 50 * time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("the installation's active key was refused in phase 1")
	}
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusDegraded || check.Details["reason"] != "wrapping_key_previous_unrecorded" {
		t.Fatalf("readiness with the new key's canary unrecorded = %+v", check)
	}
	open.Store(true) // the permission is granted
	waitFor(t, "the previous key's canary to be recorded", func() bool { return server.wrappingKey.checkStatus().previousUnrecorded == 0 })
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusReady {
		t.Fatalf("readiness once recorded = %+v", check)
	}
	phase2, _ := keywrap.NewKeyRingWrapper(newKey, oldKey)
	if err := verifyInstallationWrappingKey(ctx, store, phase2, false); err != nil {
		t.Fatalf("phase 2 after the retried canary: %v", err)
	}
}

// L3: a full canary set is surfaced (readiness reason, log), and a rebind with
// the intended keys configured resets it to their canaries.
func TestFullWrappingKeyCanarySetIsSurfacedAndResetByARebind(t *testing.T) {
	ctx := context.Background()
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
	newKey := testWrappingKey(t, 200, "new")
	phase1, _ := keywrap.NewKeyRingWrapper(oldKey, newKey)
	logs := captureLogs(t)
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(phase1))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	server.wrappingKey.recheck = time.Hour
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("phase 1 refused")
	}
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusDegraded || check.Details["reason"] != "wrapping_key_canary_set_full" {
		t.Fatalf("readiness with a full set = %+v", check)
	}
	if !strings.Contains(logs.String(), "canary set is full") {
		t.Fatalf("the full set was not logged:\n%s", logs.String())
	}
	// The rebind, with the intended keys configured.
	if err := verifyInstallationWrappingKey(ctx, store, phase1, true); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	raw, _ := store.GetSetting(installationWrappingKeyCanariesSetting)
	var set installationKeyCanaries
	if err := json.Unmarshal([]byte(raw), &set); err != nil || len(set.Canaries) != 2 {
		t.Fatalf("set after the rebind = %d canaries (%v), want the active and previous keys'", len(set.Canaries), err)
	}
	phase2, _ := keywrap.NewKeyRingWrapper(newKey, oldKey)
	if err := verifyInstallationWrappingKey(ctx, store, phase2, false); err != nil {
		t.Fatalf("phase 2 after the reset: %v", err)
	}
}

// L4: a row an earlier controller held with the marker alone (no recorded
// outcome) ends FAILED on every path.
func TestLegacyHeldRowClassifiesAlikeOnEveryPath(t *testing.T) {
	for _, legacy := range []string{
		legacyInterruptedDistributedStopReason,
		interruptedDistributedStopReason,
		"ci abort reason: pipeline cancelled; " + interruptedDistributedStopReason,
		"earlier failure; " + legacyInterruptedDistributedStopReason,
	} {
		adopted, _ := stoppingRunAdoptionOutcome(legacy)
		settled, _ := interruptedRunOutcome(withoutInterruptedDistributedStopReason(withoutEvacuationIntervention(legacy)))
		held := keyMismatchHoldReason(true, legacy, errors.New("wrong key"))
		heldFinal, _ := interruptedRunOutcome(held)
		heldNextTerm, _ := stoppingRunAdoptionOutcome(held + "; " + interruptedDistributedStopReason)
		if adopted != "FAILED" || settled != "FAILED" || heldFinal != "FAILED" || heldNextTerm != "FAILED" {
			t.Errorf("%q: adoption %s, settle loop %s, key-mismatch hold %s (next term %s); want FAILED", legacy, adopted, settled, heldFinal, heldNextTerm)
		}
	}
}

// L5: a target the claims did not reach (a completed participant) is dialled
// once for the pass, however many runs list it; each run keeps its own
// handle on that transport.
func TestRunAdoptionDialsAnUnclaimedTargetOncePerPass(t *testing.T) {
	runner, store, _ := newAdoptionTestRunner(t)
	active, _ := newTestGeneratorRPCClient(t, "active", 10)
	done, _ := newTestGeneratorRPCClient(t, "done", 10)
	var mu sync.Mutex
	dials := map[string]int{}
	backend := newDistributedExecutionBackend([]string{"gen-a:9091", "gen-done:9091"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		mu.Lock()
		defer mu.Unlock()
		dials[target]++
		if target == "gen-done:9091" {
			return &retainingAdoptionClient{Client: done}, nil
		}
		return &retainingAdoptionClient{Client: active}, nil
	})
	runner.execution = backend
	var runs []*ManagedTest
	for i := range 3 {
		test := storedContinueRun(t, runner, store, fmt.Sprintf("shares-done-%d", i), "continue")
		checkpoint, _, _ := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
		checkpoint.Shards["ga"] = append(checkpoint.Shards["ga"], GeneratorShardSummary{Group: "ga", Target: "gen-done:9091", VUsers: 5})
		checkpoint.CompletedTargets = []string{"gen-done:9091"}
		encoded, _ := json.Marshal(checkpoint)
		setStoredAdoptionTestCheckpoint(t, runner, store, test, string(encoded))
		runner.tests[test.ID] = test
		runs = append(runs, test)
	}
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	doneDials := dials["gen-done:9091"]
	mu.Unlock()
	if doneDials != 1 {
		t.Fatalf("gen-done was dialled %d times for one pass, want once", doneDials)
	}
	handles := map[generatorClient]bool{}
	for _, run := range runs {
		handle := run.remoteClientsByTarget["gen-done:9091"]
		if handle == nil || handles[handle] {
			t.Fatalf("run %s has no handle of its own on gen-done: %v", run.ID, handle)
		}
		handles[handle] = true
	}
	// Closing one run's resources leaves the others' transport working.
	backend.closeRemoteResources(runner, runs[0])
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := runs[1].remoteClientsByTarget["gen-done:9091"].DistributeScript(ctx, generatorrpc.Script{ID: "shared-done", Content: []byte(`{"name":"shared-done"}`)}); err != nil {
		t.Fatalf("another run's handle stopped working: %v", err)
	}
	for _, run := range runs[1:] {
		backend.closeRemoteResources(runner, run)
	}
}

// The first canary's bootstrap rule: sealed data exists and none of it opens
// with any configured key, stale data included, so nothing is recorded and
// readiness says why; when some of it opens, a refusal of stale data only
// warns.
func TestFirstWrappingKeyCanaryOverSealedDataNoneOfWhichOpens(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	installed, other := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "other")
	wrapped, err := installed.WrapKey(ctx, make([]byte, 32), []byte(authoringReceiptCredentialKeyAAD))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.CompareAndSwapSetting(authoringReceiptCredentialKeySetting, "", haAuditMarshalJSON(t, wrapped)); err != nil || !ok {
		t.Fatal(err)
	}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(other), WithExecutionLeadership(newExecutionLeadership(store, "starting")))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	runCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("a key that opens none of the installation's sealed data recorded the first canary")
	}
	if !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyUnverified) {
		t.Fatalf("recorded mismatch = %v", server.wrappingKey.mismatchError())
	}
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_unverified_sealed_data" {
		t.Fatalf("readiness = %+v", check)
	}
	if raw, _ := store.GetSetting(installationWrappingKeyCanariesSetting); raw != "" {
		t.Fatal("a canary was recorded")
	}
	// The correct key records it.
	right := &Server{runner: NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(installed), WithExecutionLeadership(newExecutionLeadership(store, "right"))), store: store}
	t.Cleanup(right.runner.beginShutdown)
	if err := verifyInstallationWrappingKeyWithProbe(ctx, store, installed, false, right.installationSealedDataProbe); err != nil {
		t.Fatalf("the installation's key: %v", err)
	}
}
