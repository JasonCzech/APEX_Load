package api

// Review round 10 regressions for HA-03 and HA-05: one registered, shutdown-
// tracked hold retry per run that a later pass of the term does not race; an
// operator stop of a run whose hold is still being written; transient store
// errors while restoring a run's state; and the wrapping key check's refusals
// (under a rebind, while leading, masked by a ring on the first check).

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

// holdRetryFixture defers kms-run-00 (another key sealed it) while its hold
// write fails, so its hold retry is registered; kms-run-01 is adopted.
func holdRetryFixture(t *testing.T) (*TestRunner, map[string]*ManagedTest, *failingHoldStore, keywrap.KeyWrapper) {
	t.Helper()
	runner, tests, _ := keyServiceAdoptionFixture(t, 2)
	base := runner.testStore.(*storage.SQLiteStore)
	failing := &failingHoldStore{SQLiteStore: base, runID: "kms-run-00"}
	failing.fail.Store(true)
	runner.testStore = failing
	key := runner.continuityKeyWrapper
	runner.continuityKeyWrapper = scriptedKeyService{KeyWrapper: key,
		fail: map[string]error{"kms-run-00": fmt.Errorf("%w: sealed by another key", keywrap.ErrUnwrapAuthentication)}}
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if !runner.runAdoptionHoldPending(tests["kms-run-00"]) {
		t.Fatal("no hold retry registered for the deferred run")
	}
	return runner, tests, failing, key
}

// M1: a later pass of the same term (recovery retried after a later step
// failed) adopted the run whose hold was still being written, and the retry
// then held it anyway, tearing the adopted runtime down. The later pass now
// leaves the run to its hold: it is held, not adopted.
func TestHoldRetryIsNotRacedByALaterPass(t *testing.T) {
	runner, tests, failing, key := holdRetryFixture(t)
	runner.continuityKeyWrapper = key // the key service is right again
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if _, present := adoptionPending(runner, tests["kms-run-00"]); present {
		t.Fatal("a later pass adopted a run whose hold is still being written")
	}
	failing.fail.Store(false)
	waitFor(t, "the hold to be written", func() bool {
		held, _ := heldInterrupted(runner, tests["kms-run-00"])
		return held
	})
	waitFor(t, "the retry to end", func() bool { return !runner.runAdoptionHoldPending(tests["kms-run-00"]) })
}

// M1: there is one retry per run, it stops writing once the run has an
// adoption pending (or a runtime), and shutdown ends and waits for it.
func TestHoldRetryIsSingleStopsWhenNotWantedAndIsTrackedByShutdown(t *testing.T) {
	t.Run("one per run, and not written once the run is adopted", func(t *testing.T) {
		runner, tests, failing, _ := holdRetryFixture(t)
		test := tests["kms-run-00"]
		term, err := runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		runner.startRunAdoptionHoldRetry(test, term, errors.New("again"), false, "")
		runner.runAdoptionHoldMu.Lock()
		entries := len(runner.runAdoptionHolds)
		runner.runAdoptionHoldMu.Unlock()
		if entries != 1 {
			t.Fatalf("%d hold retries for one run", entries)
		}
		runner.mu.Lock()
		test.adoptedResume = &adoptedRunResume{}
		runner.mu.Unlock()
		t.Cleanup(func() {
			runner.mu.Lock()
			test.adoptedResume = nil
			runner.mu.Unlock()
		})
		failing.fail.Store(false)
		waitFor(t, "the retry to end", func() bool { return !runner.runAdoptionHoldPending(test) })
		if held, reason := heldInterrupted(runner, test); held {
			t.Fatalf("the retry held a run with an adoption pending: %q", reason)
		}
	})
	t.Run("shutdown ends and waits for it", func(t *testing.T) {
		runner, tests, _, _ := holdRetryFixture(t)
		runner.beginShutdown()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := runner.waitRunAdoptionHoldRetries(ctx); err != nil {
			t.Fatalf("shutdown did not end the hold retry: %v", err)
		}
		if runner.runAdoptionHoldPending(tests["kms-run-00"]) {
			t.Fatal("the hold retry is still registered after shutdown")
		}
	})
}

// L3: until its hold landed, a deferred run was RUNNING with no runtime, and
// an operator stop failed ("distributed generator target is not recorded").
// The stop is recorded on the pending hold, which holds the run as stopping:
// it ends ABORTED once its generators confirm they stopped.
func TestOperatorStopOfARunWhoseHoldIsPendingEndsItAborted(t *testing.T) {
	runner, tests, failing, _ := holdRetryFixture(t)
	if err := runner.StopTest("kms-run-00"); err != nil {
		t.Fatalf("stop of a run whose hold is pending: %v", err)
	}
	failing.fail.Store(false)
	waitFor(t, "the hold to be written", func() bool {
		held, _ := heldInterrupted(runner, tests["kms-run-00"])
		return held
	})
	_, reason := heldInterrupted(runner, tests["kms-run-00"])
	if !strings.Contains(reason, "pending ABORTED cleanup proof") {
		t.Fatalf("held reason = %q; want the stop's ABORTED outcome", reason)
	}
}

// outageLiveTableStore fails listing a run's live tables while fail is set (a
// metadata store failing over).
type outageLiveTableStore struct {
	*storage.SQLiteStore
	fail atomic.Bool
}

func (s *outageLiveTableStore) ListLiveTablesForRun(ctx context.Context, runID, projectID string) ([]storage.LiveTableRecord, error) {
	if s.fail.Load() {
		return nil, errors.New("pq: the database system is in recovery mode")
	}
	return s.SQLiteStore.ListLiveTablesForRun(ctx, runID, projectID)
}

// P1: a transient store error restoring a run's live tables ended the run
// FAILED as "adoption checkpoint is unusable". It is a store outage the
// preparation retries until the window ends, and then holds the run; an
// answer about the state itself (missing, fenced, closed, corrupt) is not.
func TestTransientStoreErrorRestoringRunStateIsRetried(t *testing.T) {
	runner, store, test := newLiveRuntimeFixture(t, "durable", "discard")
	failing := &outageLiveTableStore{SQLiteStore: store}
	failing.fail.Store(true)
	runner.dataPoolStore = failing
	term, err := runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.restoreLiveTables(context.Background(), test, term); !errors.Is(err, errRunAdoptionStoreUnavailable) {
		t.Fatalf("restore during a store outage = %v; want a retryable store outage", err)
	}
	// The preparation's retry: the store is back on the third attempt.
	attempts := 0
	ctx, cancel := context.WithTimeout(context.Background(), runAdoptionPrepBudget)
	defer cancel()
	err = retryRunAdoptionKeyAccess(ctx, func() error {
		attempts++
		if attempts == 3 {
			failing.fail.Store(false)
		}
		return runner.restoreLiveTables(ctx, test, term)
	})
	if err != nil || attempts != 3 {
		t.Fatalf("retried restore = %v after %d attempts; want success on the third", err, attempts)
	}
	for _, definitive := range []error{storage.ErrLiveTableFenced, storage.ErrLiveTableClosed, storage.ErrLiveTableCorrupt} {
		if errors.Is(runAdoptionStoreError(definitive), errRunAdoptionStoreUnavailable) {
			t.Errorf("%v reads as a store outage", definitive)
		}
	}
}

// M2: with APEXLOAD_WRAPPING_KEY_REBIND set, a refused active key was not
// recognised (the rebind path's seal was not classified), so the controller
// contended unverified. It does not contend, the refusal does not use up the
// rebind, and the rebind is applied once the key is usable.
func TestRefusedActiveKeyWithRebindDoesNotContendOrUseTheRebind(t *testing.T) {
	t.Setenv(wrappingKeyRebindEnvVar, "1")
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
	select {
	case <-contended:
		t.Fatal("a refused active key contended under a rebind")
	case <-time.After(1500 * time.Millisecond):
	}
	check := server.metadataStoreReadiness(ctx)
	server.wrappingKey.mu.Lock()
	used := server.wrappingKey.rebindUsed
	server.wrappingKey.mu.Unlock()
	if check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_refused" || !strings.Contains(check.Message, wrappingKeyRebindEnvVar+" is set") || used {
		t.Fatalf("readiness = %+v, rebind used %v", check, used)
	}
	refuse.Store(false)
	select {
	case ok := <-contended:
		if !ok {
			t.Fatal("did not contend once the key was usable")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still refusing after the key became usable")
	}
	server.wrappingKey.mu.Lock()
	used = server.wrappingKey.rebindUsed
	server.wrappingKey.mu.Unlock()
	if !used {
		t.Fatal("the rebind was not applied once the key was usable")
	}
}

// M3: a refusal the background recheck sees while the controller leads is
// treated like the periodic check's: readiness is degraded
// (wrapping_key_refused), no mismatch is recorded, and the controller keeps
// leading and marks nothing for hand-off.
func TestRefusalSeenByTheRecheckWhileLeadingOnlyDegradesReadiness(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	installed, previous := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "previous")
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatal(err)
	}
	var refuse, down atomic.Bool
	down.Store(true)
	ring, err := keywrap.NewKeyRingWrapper(toggledRefusalKey{KeyWrapper: installed, refuse: &refuse}, toggledRefusalKey{KeyWrapper: previous, down: &down})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(ring))
	t.Cleanup(runner.beginShutdown)
	leadership := newExecutionLeadership(store, "recheck-leader")
	server := &Server{runner: runner, store: store, leadership: leadership}
	server.wrappingKey.recheck, server.wrappingKey.health = 20*time.Millisecond, time.Hour
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) || server.wrappingKey.checkStatus().previousUnrecorded == 0 {
		t.Fatal("want the controller contending with its previous key's canary unrecorded (the recheck running)")
	}
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("did not lead")
	}
	t.Cleanup(leadership.relinquish)
	refuse.Store(true)
	waitFor(t, "readiness to report the refusal", func() bool {
		return server.metadataStoreReadiness(ctx).Details["reason"] == "wrapping_key_refused"
	})
	time.Sleep(200 * time.Millisecond) // several more rechecks
	if !leadership.IsLeader() || server.wrappingKey.mismatchError() != nil {
		t.Fatalf("leader %v, mismatch %v; want leading and no mismatch", leadership.IsLeader(), server.wrappingKey.mismatchError())
	}
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusDegraded {
		t.Fatalf("readiness = %+v; want degraded while leading", check)
	}
	refuse.Store(false)
	waitFor(t, "the refusal to clear", func() bool {
		return server.metadataStoreReadiness(ctx).Details["reason"] != "wrapping_key_refused"
	})
}

// Lease review L1: on a first check (no canary yet), a ring whose active key
// is refused and whose previous key cannot be reached read as an outage (the
// ring join masks the refusal), so the controller contended unverified. The
// active key is tried alone first: its refusal is seen.
func TestFirstCheckSeesTheActiveKeysRefusalThroughARing(t *testing.T) {
	ctx := context.Background()
	installed, previous := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "previous")
	store := testCanaryStore(t)
	sealContinueRuns(t, store, installed, map[string]string{"active-run": "RUNNING"})
	var refuse, down atomic.Bool
	refuse.Store(true)
	down.Store(true)
	ring, err := keywrap.NewKeyRingWrapper(toggledRefusalKey{KeyWrapper: installed, refuse: &refuse}, toggledRefusalKey{KeyWrapper: previous, down: &down})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(ring))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	if err := verifyInstallationWrappingKeyWithProbe(ctx, store, ring, false, server.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyRefused) {
		t.Fatalf("first check = %v; want the active key's refusal", err)
	}
}
