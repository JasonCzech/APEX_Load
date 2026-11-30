package api

// Review round 9 regressions for HA-03 and HA-05: a promoted evacuation held
// where the settle loop and attestation reach it, a failed hold write retried
// without a new pass, the preparation workers sized to the candidates, and the
// wrapping key check's refused active key, periodic reachability check and
// unusable active-run tokens.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// H1: a committed evacuation that Phase A promotes, and whose key material
// then cannot be opened, was held as an interrupted evacuation although its
// checkpoint is no longer a journal: the hold was dropped, and the run stayed
// RUNNING with no runtime, out of reach of the settle loop and the
// attestation. It is held as an interrupted run.
func TestPromotedEvacuationWithUnopenableKeyIsHeldWithinReach(t *testing.T) {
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
	successor := newExecutionLeadership(store, "promotion-successor")
	successor.tick()
	newOwner, newGeneration := successor.executionLeaseTerm()
	tr.leadership = successor
	tr.continuityKeyWrapper = scriptedKeyService{KeyWrapper: tr.continuityKeyWrapper,
		fail: map[string]error{test.ID: fmt.Errorf("%w: sealed by another key", keywrap.ErrUnwrapAuthentication)}}
	b := newDistributedExecutionBackend([]string{"gen-b"}, time.Second, func(context.Context, string) (generatorClient, error) { return nil, errors.New("unused") })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prep := tr.prepareRunAdoptionCandidate(ctx, b, test, newGeneration, newOwner)
	if !errors.Is(prep.unavailable, errRunAdoptionKeyMismatch) {
		t.Fatalf("prep = fatal %v, unavailable %v", prep.fatal, prep.unavailable)
	}
	if err := tr.holdDeferredRunAdoption(prep, executionLeaseTerm{ownerID: newOwner, generation: newGeneration}); err != nil {
		t.Fatal(err)
	}
	tr.mu.RLock()
	journal, held, status := interruptedRunEvacuation(test.continuityCheckpoint), interruptedDistributedRunLocked(test), test.Status
	tr.mu.RUnlock()
	record, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatal(err)
	}
	// interruptedDistributedRunLocked is what the settle loop resolves and
	// what POST .../interrupted-stop/resolve accepts.
	if journal || !held || status != "STOPPING" || record.Status != "STOPPING" || !hasInterruptedDistributedStopReason(record.Error) {
		t.Fatalf("promoted run = journal %v, held %v, status %s (stored %s, %q); want held where the settle loop and attestation reach it", journal, held, status, record.Status, record.Error)
	}
}

// failingHoldStore fails the lease-fenced STOPPING writes of one run while
// fail is set (a metadata store that is restarting).
type failingHoldStore struct {
	*storage.SQLiteStore
	runID string
	fail  atomic.Bool
}

func (s *failingHoldStore) UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status string, endTime *time.Time, errStr, summary, leaseName, leaseOwnerID string) (storage.TestStatusTransitionResult, error) {
	if id == s.runID && status == "STOPPING" && s.fail.Load() {
		return "", errors.New("database is restarting")
	}
	return s.SQLiteStore.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status, endTime, errStr, summary, leaseName, leaseOwnerID)
}

func (s *failingHoldStore) UpdateTestStatusIfActiveAndLeaseHeld(id, status string, endTime *time.Time, errStr, leaseName, leaseOwnerID string) (storage.TestStatusTransitionResult, error) {
	if id == s.runID && status == "STOPPING" && s.fail.Load() {
		return "", errors.New("database is restarting")
	}
	return s.SQLiteStore.UpdateTestStatusIfActiveAndLeaseHeld(id, status, endTime, errStr, leaseName, leaseOwnerID)
}

// L4: a hold that could not be written aborted the whole pass, re-running
// every run's key calls in a fresh window. The pass completes, the others are
// adopted, and the hold is written in the background once the store answers.
func TestFailedHoldWriteIsRetriedWithoutANewPass(t *testing.T) {
	runner, tests, _ := keyServiceAdoptionFixture(t, 2)
	base, ok := runner.testStore.(*storage.SQLiteStore)
	if !ok {
		t.Fatalf("fixture store is %T", runner.testStore)
	}
	failing := &failingHoldStore{SQLiteStore: base, runID: "kms-run-00"}
	failing.fail.Store(true)
	runner.testStore = failing
	runner.continuityKeyWrapper = scriptedKeyService{KeyWrapper: runner.continuityKeyWrapper,
		fail: map[string]error{"kms-run-00": fmt.Errorf("%w: sealed by another key", keywrap.ErrUnwrapAuthentication)}}
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("a hold write that failed aborted the pass: %v", err)
	}
	if finish, present := adoptionPending(runner, tests["kms-run-01"]); !present || finish != "" {
		t.Fatalf("the other run = pending %v %q, want adopted", present, finish)
	}
	failing.fail.Store(false)
	waitFor(t, "the background retry to write the hold", func() bool {
		held, _ := heldInterrupted(runner, tests["kms-run-00"])
		return held
	})
	if record, err := base.GetTest("kms-run-00"); err != nil || record.Status != "STOPPING" || !hasInterruptedDistributedStopReason(record.Error) {
		t.Fatalf("stored hold = %+v, %v", record, err)
	}
}

// M3: a slow but healthy key service (2 s a call) held runs beyond 16 x
// floor(10 s / (calls x latency)). One worker per candidate, up to 64, prepares
// all 48 within the window.
func TestSlowHealthyKeyServicePreparesEveryRun(t *testing.T) {
	const runs = 48
	runner, tests, _ := keyServiceAdoptionFixture(t, runs)
	runner.continuityKeyWrapper = slowKeyService{KeyWrapper: runner.continuityKeyWrapper, latency: 2 * time.Second}
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("Phase A: %v", err)
	}
	held := 0
	for id, test := range tests {
		if finish, present := adoptionPending(runner, test); !present || finish != "" {
			held++
			t.Logf("run %s not adopted", id)
		}
	}
	if held != 0 {
		t.Fatalf("%d of %d runs not adopted with a healthy key service at 2 s a call", held, runs)
	}
}

// toggledRefusalKey refuses every call for good (keywrap.ErrKeyServiceRefused)
// while refuse is set, and fails them as an outage while down is set.
type toggledRefusalKey struct {
	keywrap.KeyWrapper
	refuse, down *atomic.Bool
}

func (k toggledRefusalKey) fault() error {
	switch {
	case k.refuse != nil && k.refuse.Load():
		return fmt.Errorf("AWS KMS Decrypt returned 400 (AccessDeniedException): %w", keywrap.ErrKeyServiceRefused)
	case k.down != nil && k.down.Load():
		return errors.New("dial tcp: i/o timeout")
	}
	return nil
}

func (k toggledRefusalKey) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	if err := k.fault(); err != nil {
		return keywrap.WrappedKey{}, err
	}
	return k.KeyWrapper.WrapKey(ctx, plaintext, aad)
}

func (k toggledRefusalKey) UnwrapKey(ctx context.Context, wrapped keywrap.WrappedKey, aad []byte) ([]byte, error) {
	if err := k.fault(); err != nil {
		return nil, err
	}
	return k.KeyWrapper.UnwrapKey(ctx, wrapped, aad)
}

// M2: an active key its key service refuses for good at start-up (Access
// Denied, Disabled, Key Vault 403) was retried as an outage, so the controller
// contended unverified after the grace and then held every run. It does not
// contend: readiness is not ready (wrapping_key_refused), the check is
// repeated with a backoff, and the controller contends once its key is usable.
func TestRefusedActiveKeyAtStartUpDoesNotContend(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	installed := testWrappingKey(t, 1, "installed")
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatal(err)
	}
	var refuse atomic.Bool
	refuse.Store(true)
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(toggledRefusalKey{KeyWrapper: installed, refuse: &refuse}))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	server.wrappingKey.recheck, server.wrappingKey.grace = 50*time.Millisecond, 300*time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	contended := make(chan bool, 1)
	go func() { contended <- server.awaitInstallationWrappingKey(runCtx) }()
	// Well past the transient grace.
	select {
	case <-contended:
		t.Fatal("a controller whose active key is refused by its key service contended")
	case <-time.After(1200 * time.Millisecond):
	}
	check := server.metadataStoreReadiness(ctx)
	if check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_refused" || server.wrappingKey.checkStatus().unverified {
		t.Fatalf("readiness = %+v", check)
	}
	refuse.Store(false) // the permission is granted
	select {
	case ok := <-contended:
		if !ok {
			t.Fatal("did not contend once the key was usable")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still refusing after the key became usable")
	}
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusReady {
		t.Fatalf("readiness once usable = %+v", check)
	}
}

// L7: after verification the controller kept reporting ready although it had
// lost access to its key. A periodic check seals and opens with the active key;
// while it fails readiness is degraded (wrapping_key_unreachable), and it
// clears once the key works again. Leadership is not touched.
func TestActiveWrappingKeyPeriodicCheckDegradesReadiness(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	installed := testWrappingKey(t, 1, "installed")
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatal(err)
	}
	var down atomic.Bool
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(toggledRefusalKey{KeyWrapper: installed, down: &down}))
	t.Cleanup(runner.beginShutdown)
	leadership := newExecutionLeadership(store, "watched-leader")
	server := &Server{runner: runner, store: store, leadership: leadership}
	server.wrappingKey.recheck, server.wrappingKey.health = 20*time.Millisecond, 100*time.Millisecond
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("the installation's key was refused")
	}
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("did not lead")
	}
	t.Cleanup(leadership.relinquish)
	down.Store(true)
	waitFor(t, "readiness to report the unreachable key", func() bool {
		return server.metadataStoreReadiness(ctx).Details["reason"] == "wrapping_key_unreachable"
	})
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusDegraded || !strings.Contains(check.Message, "would hold continue-policy runs") {
		t.Fatalf("readiness = %+v", check)
	}
	if !leadership.IsLeader() {
		t.Fatal("the periodic check affected leadership")
	}
	down.Store(false)
	waitFor(t, "readiness to clear", func() bool { return server.metadataStoreReadiness(ctx).Status == readinessStatusReady })
}

// L8: on the first start after an upgrade (no canary yet), a wrong active key
// whose ring's previous key (the real one) its key service refuses opened
// nothing and refused nothing, so it recorded the first canary. An active
// run's token no key can open counts as evidence: nothing is recorded, and
// the controller refuses to lead (wrapping_key_unverified_sealed_data). An
// ended run's unusable token alone stays skipped.
func TestUnusableActiveRunTokenRefusesTheFirstCanary(t *testing.T) {
	ctx := context.Background()
	installed, wrong := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "wrong")
	var refuse atomic.Bool
	refuse.Store(true)
	ring, err := keywrap.NewKeyRingWrapper(wrong, toggledRefusalKey{KeyWrapper: installed, refuse: &refuse})
	if err != nil {
		t.Fatal(err)
	}
	newServer := func(t *testing.T, store *storage.SQLiteStore) *Server {
		runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(ring), WithExecutionLeadership(newExecutionLeadership(store, "upgraded")))
		t.Cleanup(runner.beginShutdown)
		return &Server{runner: runner, store: store}
	}
	recorded := func(store *storage.SQLiteStore) bool {
		raw, _ := store.GetSetting(installationWrappingKeyCanariesSetting)
		return raw != ""
	}
	t.Run("an active run's token", func(t *testing.T) {
		store := testCanaryStore(t)
		sealContinueRuns(t, store, installed, map[string]string{"active-run": "RUNNING"})
		server := newServer(t, store)
		err := verifyInstallationWrappingKeyWithProbe(ctx, store, ring, false, server.installationSealedDataProbe)
		if !errors.Is(err, errInstallationWrappingKeyUnverified) || recorded(store) {
			t.Fatalf("first check = %v, recorded %v; want unverified sealed data and nothing recorded", err, recorded(store))
		}
	})
	t.Run("an ended run's token alone", func(t *testing.T) {
		store := testCanaryStore(t)
		sealContinueRuns(t, store, installed, map[string]string{"ended-run": "COMPLETE"})
		server := newServer(t, store)
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, ring, false, server.installationSealedDataProbe); err != nil || !recorded(store) {
			t.Fatalf("first check = %v, recorded %v; want the ended run skipped", err, recorded(store))
		}
	})
}
