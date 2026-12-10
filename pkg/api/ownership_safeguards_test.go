package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

type spyGeneratorClient struct {
	raceFakeGeneratorClient
	epochClaims atomic.Int64
	stopCalls   atomic.Int64
	pauseCalls  atomic.Int64
	scaleCalls  atomic.Int64
	durCalls    atomic.Int64
}

func (c *spyGeneratorClient) ClaimRunSupervision(_ context.Context, claim generatorrpc.RunSupervisionClaim) (generatorrpc.RunSupervisionResult, error) {
	if claim.ExecutionGeneration > 0 {
		c.epochClaims.Add(1)
	}
	return generatorrpc.RunSupervisionResult{Accepted: true}, nil
}

func (c *spyGeneratorClient) StopTest(context.Context, string, bool) (generatorrpc.StopResult, error) {
	c.stopCalls.Add(1)
	return generatorrpc.StopResult{Acknowledged: true}, nil
}

func (c *spyGeneratorClient) SetPaused(context.Context, generatorrpc.PauseControl) (generatorrpc.PauseResult, error) {
	c.pauseCalls.Add(1)
	return generatorrpc.PauseResult{Accepted: true, CurrentPaused: true}, nil
}

func (c *spyGeneratorClient) AdjustVUsers(context.Context, generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	c.scaleCalls.Add(1)
	return generatorrpc.AdjustmentResult{Accepted: true}, nil
}

func (c *spyGeneratorClient) AdjustDuration(context.Context, generatorrpc.DurationAdjustment) (generatorrpc.DurationResult, error) {
	c.durCalls.Add(1)
	return generatorrpc.DurationResult{Accepted: true}, nil
}

// TestWorkerSlotRunnerIsolation verifies at the TestRunner layer that a worker
// slot's reconciliation, adoption, interrupted-run resolution, continuity
// handoff, and epoch keeper never act on slot-0 runs or broadcast global epoch
// claims to generators.
func TestWorkerSlotRunnerIsolation(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	primaryLeadership := newExecutionLeadership(store, "controller-primary")
	primaryLeadership.tick()
	if !primaryLeadership.IsLeader() {
		t.Fatal("primary failed to acquire slot 0 leadership")
	}
	_, gen0 := primaryLeadership.executionLeaseTerm()

	workerLeadership := newSlotExecutionLeadership(store, "controller-worker-1", 1)
	workerBackend := newDistributedExecutionBackend([]string{"gen-primary:9091"}, 200*1e6, func(context.Context, string) (generatorClient, error) {
		t.Error("slot-1 runner dialed primary's generator during isolation test")
		return &spyGeneratorClient{}, nil
	})
	workerRunner := NewTestRunner(10, NewHub(), store,
		WithExecutionLeadership(workerLeadership),
		WithExecutionBackend(workerBackend),
		WithRunContinuityKeyWrapper(testContinuityWrapper(t)),
	)
	t.Cleanup(workerRunner.beginShutdown)

	if workerRunner.executionLeaseName() != "controller-execution-slot-1" || workerRunner.runnerExecutionSlot() != 1 {
		t.Fatalf("worker lease/slot = (%q, %d), want (controller-execution-slot-1, 1)", workerRunner.executionLeaseName(), workerRunner.runnerExecutionSlot())
	}
	if targets := workerBackend.generatorEpochKeeperTargets(); targets != nil {
		t.Fatalf("worker generatorEpochKeeperTargets() = %v, want nil", targets)
	}

	token := bytes.Repeat([]byte{7}, generatorrpc.RunSupervisionTokenSize)
	sealed, err := sealRunSupervisionToken(context.Background(), workerRunner.continuityKeyWrapper, "primary-running-run", 0, token)
	if err != nil {
		t.Fatalf("seal token: %v", err)
	}
	checkpoint, _ := json.Marshal(runContinuityCheckpoint{
		Version:               runContinuityCheckpointVersion,
		ExecutionGeneration:   gen0,
		ExecutionLeaseOwnerID: "primary-owner",
		RunSupervisionToken:   sealed,
		Shards:                map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: "gen-primary:9091", VUsers: 5}}},
	})
	primaryRun := &ManagedTest{
		ID:                         "primary-running-run",
		RefKey:                     "primary-running-run",
		Name:                       "primary-running-run",
		ProjectID:                  storage.DefaultProjectID,
		Status:                     "RUNNING",
		executionSlot:              0,
		executionGeneration:        gen0,
		durableExecutionGeneration: gen0,
		Assignment:                 &GeneratorAssignmentSettings{FailoverPolicy: failoverPolicyContinue},
		Error:                      interruptedDistributedStopReason,
	}
	setContinuityCheckpointLocked(primaryRun, string(checkpoint))

	workerRunner.mu.Lock()
	workerRunner.tests[primaryRun.ID] = primaryRun
	workerRunner.mu.Unlock()

	if err := workerRunner.reconcileStoredActiveTest(primaryRun); err != nil {
		t.Fatalf("reconcileStoredActiveTest foreign slot: %v", err)
	}
	if primaryRun.Status != "RUNNING" {
		t.Fatalf("worker reconcile changed primary run status to %s, want RUNNING", primaryRun.Status)
	}
	if workerRunner.isRunAdoptionCandidate(primaryRun) {
		t.Fatal("worker treated slot-0 run as adoption candidate")
	}

	stoppingForeign := *primaryRun
	stoppingForeign.Status = "STOPPING"
	workerRunner.mu.Lock()
	workerRunner.tests[stoppingForeign.ID] = &stoppingForeign
	interrupted := workerRunner.interruptedDistributedRunsLocked()
	workerRunner.mu.Unlock()
	if len(interrupted) != 0 {
		t.Fatalf("worker listed %d foreign interrupted runs, want 0", len(interrupted))
	}

	if marked := workerRunner.markContinuityHandoff(gen0); marked != 0 {
		t.Fatalf("worker markContinuityHandoff marked %d foreign-slot runs, want 0", marked)
	}

	// setExecutionBackend must also wire distributed.executionSlot so slot >= 1 keeps epoch keeper targets nil.
	reboundBackend := newDistributedExecutionBackend([]string{"gen-primary:9091"}, 200*time.Millisecond, nil)
	workerRunner.setExecutionBackend(reboundBackend)
	if targets := reboundBackend.generatorEpochKeeperTargets(); targets != nil {
		t.Fatalf("rebound worker generatorEpochKeeperTargets() = %v, want nil", targets)
	}

	// Foreign RUNNING, preparedWaiting, and evacuating runs in tr.tests must not block worker idle release,
	// term rotation, shutdown stops, leadership-loss teardown, or evacuation recovery.
	evacCheckpoint, _ := json.Marshal(map[string]any{
		"version":              runContinuityCheckpointVersion,
		"execution_generation": gen0,
		"evacuation":           map[string]any{"generation": gen0, "targets": []string{"gen-primary:9091"}},
	})
	workerRunner.mu.Lock()
	workerRunner.tests["foreign-active"] = &ManagedTest{
		ID:            "foreign-active",
		Name:          "foreign-active",
		ProjectID:     storage.DefaultProjectID,
		Status:        "RUNNING",
		executionSlot: 0,
	}
	workerRunner.tests["foreign-prepared"] = &ManagedTest{
		ID:              "foreign-prepared",
		Name:            "foreign-prepared",
		ProjectID:       storage.DefaultProjectID,
		Status:          "INITIALIZING",
		executionSlot:   0,
		preparedWaiting: true,
	}
	foreignEvac := &ManagedTest{
		ID:            "foreign-evac",
		Name:          "foreign-evac",
		ProjectID:     storage.DefaultProjectID,
		Status:        "STOPPING",
		executionSlot: 0,
	}
	setContinuityCheckpointLocked(foreignEvac, string(evacCheckpoint))
	workerRunner.tests[foreignEvac.ID] = foreignEvac
	if !workerRunner.fleetIdleForExecutionTermReleaseLocked() {
		workerRunner.mu.Unlock()
		t.Fatal("fleetIdleForExecutionTermReleaseLocked returned false for foreign-slot tests")
	}
	_, _, _, prepared, _, ok := workerRunner.termRotationRunsWithPreparedLocked(gen0, nil)
	workerRunner.mu.Unlock()
	if !ok || len(prepared) != 0 {
		t.Fatalf("termRotationRunsWithPreparedLocked with only foreign runs = ok:%v prepared:%d, want ok:true prepared:0", ok, len(prepared))
	}
	if err := workerRunner.recoverInterruptedRunEvacuation(foreignEvac); err != nil {
		t.Fatalf("recoverInterruptedRunEvacuation foreign slot = %v, want nil", err)
	}
	if err := workerRunner.stopActiveTests(context.Background()); err != nil {
		t.Fatalf("stopActiveTests ignored foreign slots should return nil, got: %v", err)
	}
	if err := workerRunner.teardownActiveTestsAfterLeadershipLoss(context.Background(), gen0); err != nil {
		t.Fatalf("teardownActiveTestsAfterLeadershipLoss returned %v", err)
	}
	workerRunner.mu.RLock()
	foreignStatusAfter := workerRunner.tests["foreign-active"].Status
	workerRunner.mu.RUnlock()
	if foreignStatusAfter != "RUNNING" {
		t.Fatalf("worker shutdown/teardown mutated foreign test status to %s, want RUNNING", foreignStatusAfter)
	}
}

// TestWorkerSlotLeaseTermAndTimeslotHandlers verifies worker-slot lease-term checks
// against scheduler_leases, timeslot bind/release fencing, and slot-0 rejection on
// preparations and foreign interrupted-run resolution.
func TestWorkerSlotLeaseTermAndTimeslotHandlers(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Pre-seed a worker-slot scheduler_leases row via a slot-aware primary+slot test harness:
	// Note SQLite triggers block slot >= 1 rows in scheduler_leases/tests, so test TestRunner's
	// leaseTerm checks and timeslot lease-term calls with a slot-aware mock lease reader/reservation store
	// or real primary/slot lease on slot 0 vs worker slot!
	// Specifically validate executionLeaseTermState queries tr.executionLeaseName() ("controller-execution-slot-2"),
	// and handlers reject slot != 0 on /preparation and wrong-slot interrupted-stop/resolve.
	leaseReader := &stubSlotLeaseTermStore{
		SQLiteStore: store,
		leases: map[string]*storage.SchedulerLease{
			"controller-execution-leader": {
				Name:       "controller-execution-leader",
				OwnerID:    "primary-owner",
				Generation: 10,
				SlotAware:  true,
			},
			"controller-execution-slot-2": {
				Name:       "controller-execution-slot-2",
				OwnerID:    "worker2-owner",
				Generation: 3,
				SlotAware:  true,
			},
		},
	}
	workerLeadership := newSlotExecutionLeadership(leaseReader, "worker2-owner", 2)
	workerLeadership.tick()
	if !workerLeadership.IsLeader() || !workerLeadership.IsAdmitted() {
		t.Fatal("workerLeadership failed to acquire slot 2 lease on stub store")
	}
	workerRunner := NewTestRunner(10, NewHub(), leaseReader,
		WithExecutionLeadership(workerLeadership),
	)
	workerRunner.durableExecutionFence = true
	workerRunner.testStore = leaseReader
	workerRunner.reservationStore = leaseReader
	t.Cleanup(workerRunner.beginShutdown)

	term, err := workerRunner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("captureExecutionLeaseTerm: %v", err)
	}
	if !workerRunner.executionLeaseTermCurrent(term) {
		t.Fatal("executionLeaseTermCurrent(slot=2) = false, want true (must query controller-execution-slot-2, not slot 0)")
	}
	if workerRunner.executionLeaseTermEnded(term) {
		t.Fatal("executionLeaseTermEnded(slot=2) = true, want false")
	}

	// Save & bind a timeslot on slot 2 -> must pass "controller-execution-slot-2", not executionLeaseName.
	now := time.Now().UTC()
	if err := store.SaveCapacityReservation(&storage.CapacityReservation{
		ID:            "res-slot2",
		ProjectID:     storage.DefaultProjectID,
		StartAt:       now,
		EndAt:         now.Add(time.Hour),
		ApprovalState: "approved",
		CreatedAt:     now,
		UpdatedAt:     now,
	}); err != nil {
		t.Fatalf("SaveCapacityReservation: %v", err)
	}
	if err := store.SaveTest(&storage.TestRecord{
		ID:        "test-slot2",
		RefKey:    "test-slot2",
		Name:      "test-slot2",
		ProjectID: storage.DefaultProjectID,
		Status:    "QUEUED",
		StartTime: now,
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if _, res, err := workerRunner.BindCapacityTimeslot("res-slot2", "test-slot2"); err != nil || res != storage.CapacityBindingBound {
		t.Fatalf("BindCapacityTimeslot(slot=2) = (%v, %v), want Bound", res, err)
	}
	if err := workerRunner.releaseCapacityReservationBinding("test-slot2", "res-slot2"); err != nil {
		t.Fatalf("releaseCapacityReservationBinding(slot=2) = %v, want nil", err)
	}
	if leaseReader.lastBindLease != "controller-execution-slot-2" || leaseReader.lastClearLease != "controller-execution-slot-2" {
		t.Fatalf("timeslot lease names = (bind=%q, clear=%q), want both controller-execution-slot-2", leaseReader.lastBindLease, leaseReader.lastClearLease)
	}

	// Runtime override secret attempt recovery scheduling must be a no-op on worker slots.
	workerRunner.scheduleRuntimeOverrideSecretAttempt("attempt-ignored", time.Now().UTC().Add(time.Minute))
	workerRunner.scheduleRuntimeOverrideSecretAttemptReconciliation()
	workerRunner.secretRecovery.mu.Lock()
	workerTimerArmed := workerRunner.secretRecovery.timer != nil
	workerRunner.secretRecovery.mu.Unlock()
	if workerTimerArmed {
		t.Fatal("worker slot armed runtime override secret recovery timer, want no timer")
	}

	// Handler guards: handlePreparation refuses slot != 0 with 409; handleResolveInterruptedRun refuses foreign slot with 409.
	srv := &Server{
		store:       store,
		runner:      workerRunner,
		leadership:  workerLeadership,
		haExecution: true,
	}
	foreignRun := &ManagedTest{
		ID:            "foreign-stopped",
		RefKey:        "foreign-stopped",
		Name:          "foreign-stopped",
		ProjectID:     storage.DefaultProjectID,
		Status:        "STOPPING",
		executionSlot: 0,
		Assignment:    &GeneratorAssignmentSettings{FailoverPolicy: failoverPolicyContinue},
		Error:         interruptedDistributedStopReason,
	}
	workerRunner.mu.Lock()
	workerRunner.tests[foreignRun.ID] = foreignRun
	workerRunner.mu.Unlock()

	prepReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/test-slot2/preparation", strings.NewReader(`{}`))
	prepReq.SetPathValue("id", "test-slot2")
	prepW := httptest.NewRecorder()
	srv.handlePreparation(prepW, prepReq)
	if prepW.Code != http.StatusConflict {
		t.Fatalf("handlePreparation on slot 2 status = %d body=%s, want 409", prepW.Code, prepW.Body.String())
	}

	resolveBody, _ := json.Marshal(map[string]string{"attestation": interruptedRunResolutionAttestation})
	resolveReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/foreign-stopped/interrupted-stop/resolve", bytes.NewReader(resolveBody))
	resolveReq.SetPathValue("id", "foreign-stopped")
	resolveW := httptest.NewRecorder()
	srv.handleResolveInterruptedRun(resolveW, resolveReq)
	if resolveW.Code != http.StatusConflict {
		t.Fatalf("handleResolveInterruptedRun for slot-0 test on slot 2 = %d body=%s, want 409", resolveW.Code, resolveW.Body.String())
	}
}

type stubSlotLeaseTermStore struct {
	*storage.SQLiteStore
	leases         map[string]*storage.SchedulerLease
	lastBindLease  string
	lastClearLease string
}

func (s *stubSlotLeaseTermStore) TryAcquireSchedulerLeaseTermContext(_ context.Context, name, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	return s.TryAcquireSchedulerLeaseTerm(name, ownerID, now, ttl)
}

func (s *stubSlotLeaseTermStore) TryAcquireSchedulerLeaseTerm(name, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	if l, ok := s.leases[name]; ok {
		copy := *l
		copy.OwnerID = ownerID
		copy.ExpiresAt = now.Add(ttl)
		copy.UpdatedAt = now
		s.leases[name] = &copy
		out := copy
		return true, &out, nil
	}
	return s.SQLiteStore.TryAcquireSchedulerLeaseTerm(name, ownerID, now, ttl)
}

func (s *stubSlotLeaseTermStore) TryAcquireSchedulerLease(name, ownerID string, now time.Time, ttl time.Duration) (bool, error) {
	ok, _, err := s.TryAcquireSchedulerLeaseTerm(name, ownerID, now, ttl)
	return ok, err
}

func (s *stubSlotLeaseTermStore) GetSchedulerLease(name string) (*storage.SchedulerLease, error) {
	if l, ok := s.leases[name]; ok {
		copy := *l
		return &copy, nil
	}
	return s.SQLiteStore.GetSchedulerLease(name)
}

func (s *stubSlotLeaseTermStore) BindCapacityReservationToTestWithWindowIfLeaseHeld(id, testID string, updatedAt, windowStart, windowEnd time.Time, leaseName, leaseOwnerID string) (storage.CapacityBindingResult, error) {
	s.lastBindLease = leaseName
	l := s.leases[leaseName]
	if l == nil || l.OwnerID != leaseOwnerID {
		return storage.CapacityBindingFenced, nil
	}
	return s.SQLiteStore.BindCapacityReservationToTestWithWindow(id, testID, updatedAt, windowStart, windowEnd)
}

func (s *stubSlotLeaseTermStore) ClearCapacityReservationBindingAndTestIfLeaseHeld(id, testID string, updatedAt time.Time, leaseName, leaseOwnerID string) (storage.CapacityBindingReleaseResult, error) {
	s.lastClearLease = leaseName
	l := s.leases[leaseName]
	if l == nil || l.OwnerID != leaseOwnerID {
		return storage.CapacityBindingReleaseFenced, nil
	}
	cleared, err := s.SQLiteStore.ClearCapacityReservationBinding(id, testID, updatedAt)
	if err != nil {
		return "", err
	}
	if cleared {
		return storage.CapacityBindingReleased, nil
	}
	return storage.CapacityBindingAlreadyReleased, nil
}

func TestWorkerSlotSecretRetirementDeferralAndCapacitySweep(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	primaryLeadership := newExecutionLeadership(store, "controller-primary")
	primaryLeadership.tick()
	if !primaryLeadership.IsLeader() {
		t.Fatal("primary failed to acquire slot 0 leadership")
	}

	primaryOwner, primaryGen := primaryLeadership.executionLeaseTerm()
	leaseReader := &stubSlotLeaseTermStore{
		SQLiteStore: store,
		leases: map[string]*storage.SchedulerLease{
			"controller-execution-leader": {
				Name:       "controller-execution-leader",
				OwnerID:    primaryOwner,
				Generation: primaryGen,
				SlotAware:  true,
			},
			"controller-execution-slot-2": {
				Name:       "controller-execution-slot-2",
				OwnerID:    "worker2-owner",
				Generation: 2,
				SlotAware:  true,
			},
		},
	}
	workerLeadership := newSlotExecutionLeadership(leaseReader, "worker2-owner", 2)
	workerLeadership.tick()
	if !workerLeadership.IsLeader() {
		t.Fatal("workerLeadership failed to acquire slot 2")
	}

	scenSecret := runtimeOverrideSecretPrefix + "s1"
	testSecret := runtimeOverrideSecretPrefix + "t1"
	secretStore := &runtimeProjectionSecretStore{
		values: map[string]string{
			storage.DefaultProjectID + "/" + scenSecret: "v1",
			storage.DefaultProjectID + "/" + testSecret: "v2",
		},
		creators: map[string]string{
			storage.DefaultProjectID + "/" + scenSecret: "runtime-scenario:scen-1:attempt:att-1",
			storage.DefaultProjectID + "/" + testSecret: "runtime-test:test-1:attempt:att-2",
		},
	}
	workerRunner := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(workerLeadership))
	workerRunner.projectSecretStore = secretStore
	t.Cleanup(workerRunner.beginShutdown)

	// Worker slot must defer both scenario and test retirements to slot 0 instead of retiring locally.
	workerRunner.retireRuntimeOverrideSecrets(storage.DefaultProjectID, map[string]struct{}{scenSecret: {}}, "scenario", "scen-1", systemTestCreationActor("test"), "scenario_update", nil)
	workerRunner.retireRuntimeOverrideSecrets(storage.DefaultProjectID, map[string]struct{}{testSecret: {}}, "test", "test-1", systemTestCreationActor("test"), "test_deleted", nil)

	secretStore.mu.Lock()
	_, scenStillPresent := secretStore.values[storage.DefaultProjectID+"/"+scenSecret]
	_, testStillPresent := secretStore.values[storage.DefaultProjectID+"/"+testSecret]
	secretStore.mu.Unlock()
	if !scenStillPresent || !testStillPresent {
		t.Fatalf("worker deleted governed secrets locally (scenStillPresent=%v testStillPresent=%v), want deferred to slot 0", scenStillPresent, testStillPresent)
	}
	if hits := workerRunner.retiredRuntimeSecrets.retired(storage.DefaultProjectID, map[string]struct{}{scenSecret: {}, testSecret: {}}, time.Now().UTC()); len(hits) != 0 {
		t.Fatalf("worker recorded local retired secrets %v, want empty", hits)
	}

	attempts, err := store.ListRuntimeSecretProvisioningAttempts()
	if err != nil || len(attempts) != 2 {
		t.Fatalf("ListRuntimeSecretProvisioningAttempts = %+v (len=%d err=%v), want 2", attempts, len(attempts), err)
	}
	if err := workerRunner.reconcileExpiredRuntimeOverrideSecretAttempts(time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("worker reconcileExpiredRuntimeOverrideSecretAttempts: %v", err)
	}
	attemptsAfterWorker, err := store.ListRuntimeSecretProvisioningAttempts()
	if err != nil || len(attemptsAfterWorker) != 2 {
		t.Fatalf("worker consumed deferred secret attempts (%d left), want 2 kept for slot 0", len(attemptsAfterWorker))
	}

	// Primary slot 0 drains the deferred attempts, retires both unreferenced secrets, and records them in slot 0's local log.
	primaryRunner := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(primaryLeadership))
	primaryRunner.projectSecretStore = secretStore
	t.Cleanup(primaryRunner.beginShutdown)
	for _, attempt := range attempts {
		if err := primaryRunner.reconcileRuntimeOverrideSecretAttempt(attempt); err != nil {
			t.Fatalf("primary reconcileRuntimeOverrideSecretAttempt(%s): %v", attempt.Actor, err)
		}
	}
	secretStore.mu.Lock()
	_, scenAfter := secretStore.values[storage.DefaultProjectID+"/"+scenSecret]
	_, testAfter := secretStore.values[storage.DefaultProjectID+"/"+testSecret]
	secretStore.mu.Unlock()
	if scenAfter || testAfter {
		t.Fatalf("slot 0 failed to retire deferred secrets (scenAfter=%v testAfter=%v)", scenAfter, testAfter)
	}
	if hits := primaryRunner.retiredRuntimeSecrets.retired(storage.DefaultProjectID, map[string]struct{}{scenSecret: {}, testSecret: {}}, time.Now().UTC()); len(hits) != 2 {
		t.Fatalf("slot 0 retired log = %v, want both secrets recorded", hits)
	}

	// In Phase 3 (WP3.1/WP3.3), recoverExecutionLeadership on a worker slot arms
	// capacitySweep for that slot's term, and reconcileOrphanedCapacityForTerm
	// marks foreign-slot pools ready without sweeping their provider instances.
	workerServer := &Server{
		store:       store,
		runner:      workerRunner,
		leadership:  workerLeadership,
		haExecution: true,
		executionRecoveryStep: func() error {
			return nil
		},
	}
	workerServer.recoverExecutionLeadership()
	if ready, _ := workerServer.capacitySweep.poolReady("pool-1"); ready {
		t.Fatal("expected worker recoverExecutionLeadership to arm capacitySweep before post-admit reconciliation")
	}
	_, workerGen := workerLeadership.executionLeaseTerm()
	if err := workerServer.reconcileOrphanedCapacityForTerm(context.Background(), workerGen); err != nil {
		t.Fatalf("worker reconcileOrphanedCapacityForTerm: %v", err)
	}
	if ready, reason := workerServer.capacitySweep.poolReady("pool-1"); !ready {
		t.Fatalf("worker capacitySweep.poolReady after reconciliation = (false, %q), want (true, \"\")", reason)
	}
}

type spyObjectRepoCASStore struct {
	*stubSlotLeaseTermStore
	mu              sync.Mutex
	lastLeaseName   string
	lastLeaseOwner  string
	lastGeneration  uint64
	updateCallCount int
}

func (s *spyObjectRepoCASStore) UpdateObjectRepositoryIfUnchangedContextAndLeaseTermHeld(ctx context.Context, repo *storage.ObjectRepository, expectedUpdatedAt time.Time, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	s.mu.Lock()
	s.lastLeaseName = leaseName
	s.lastLeaseOwner = leaseOwnerID
	s.lastGeneration = leaseGeneration
	s.updateCallCount++
	s.mu.Unlock()
	if l := s.leases[leaseName]; l == nil || l.OwnerID != leaseOwnerID || l.Generation != leaseGeneration {
		return false, nil
	}
	return s.SQLiteStore.UpdateObjectRepositoryIfUnchangedContext(ctx, repo, expectedUpdatedAt)
}

func newWorkerSlotTestHarness(t *testing.T, slot int) (*Server, *spyGeneratorClient, *stubSlotLeaseTermStore, *runtimeProjectionSecretStore) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.SaveProject(&storage.Project{ID: storage.DefaultProjectID, Name: "Default", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	leaseName, err := storage.ExecutionLeaseNameForSlot(slot)
	if err != nil {
		t.Fatalf("ExecutionLeaseNameForSlot(%d): %v", slot, err)
	}
	leaseReader := &stubSlotLeaseTermStore{
		SQLiteStore: store,
		leases: map[string]*storage.SchedulerLease{
			storage.ExecutionLeaseName: {Name: storage.ExecutionLeaseName, OwnerID: "primary-owner", Generation: 5, SlotAware: true},
			leaseName:                  {Name: leaseName, OwnerID: "worker-owner", Generation: 9, SlotAware: true},
		},
	}
	leadership := newSlotExecutionLeadership(leaseReader, "worker-owner", slot)
	leadership.tick()
	if !leadership.IsLeader() || !leadership.IsAdmitted() {
		t.Fatalf("worker leadership failed to acquire %s", leaseName)
	}
	spy := &spyGeneratorClient{}
	backend := newDistributedExecutionBackend([]string{"gen-slot:9091"}, 200*time.Millisecond, func(context.Context, string) (generatorClient, error) {
		return spy, nil
	})
	secrets := &runtimeProjectionSecretStore{
		values:       map[string]string{},
		creators:     map[string]string{},
		attemptStore: store,
	}
	runner := NewTestRunner(10, NewHub(), leaseReader,
		WithExecutionLeadership(leadership),
		WithExecutionBackend(backend),
		WithRunContinuityKeyWrapper(testContinuityWrapper(t)),
	)
	runner.durableExecutionFence = true
	runner.testStore = leaseReader
	runner.scenarioStore = store
	runner.projectSecretStore = secrets
	runner.secretAttemptStore = store
	t.Cleanup(runner.beginShutdown)
	srv := &Server{
		store:              store,
		runner:             runner,
		leadership:         leadership,
		haExecution:        true,
		projectSecretStore: secrets,
	}
	return srv, spy, leaseReader, secrets
}

// TestWorkerSlotLiveTablesRendezvousAndSelfHeal verifies Round 5 Findings 1 & 5:
// liveStorageTerm and selfHealRepositoryCASUpdater use the worker slot's lease
// name, while project-scoped live-table mutations refuse worker slots (409).
func TestWorkerSlotLiveTablesRendezvousAndSelfHeal(t *testing.T) {
	srv, _, leaseReader, _ := newWorkerSlotTestHarness(t, 2)
	term, err := srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("captureExecutionLeaseTerm: %v", err)
	}
	gotTerm := srv.runner.liveStorageTerm(term)
	if gotTerm.LeaseName != "controller-execution-slot-2" || gotTerm.OwnerID != term.ownerID || gotTerm.Generation != term.generation {
		t.Fatalf("liveStorageTerm(slot 2) = %+v, want LeaseName=controller-execution-slot-2", gotTerm)
	}

	// Project live tables are primary-only in R1 -> 409 Conflict on slot 2.
	body := `{"name":"proj-tbl","profile":"native_queue","columns":["a"],"max_rows":10,"max_bytes":4096}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+storage.DefaultProjectID+"/live-tables", strings.NewReader(body))
	req.SetPathValue("id", storage.DefaultProjectID)
	w := httptest.NewRecorder()
	srv.handleCreateProjectLiveTable(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("handleCreateProjectLiveTable on slot 2 status = %d body=%s, want 409", w.Code, w.Body.String())
	}

	// selfHealRepositoryCASUpdater on slot 2 passes controller-execution-slot-2.
	spyStore := &spyObjectRepoCASStore{stubSlotLeaseTermStore: leaseReader}
	srv.store = spyStore
	srv.leadership.store = spyStore
	now := time.Now().UTC().Truncate(time.Microsecond)
	repo := &storage.ObjectRepository{
		ID:        "object-repo-slot2",
		ProjectID: storage.DefaultProjectID,
		Name:      "Repo",
		Objects: []storage.RepositoryObject{{
			LogicalName: "Btn",
			Candidates:  []storage.RepositoryObjectCandidate{{Kind: "css", Value: "#btn", Confidence: 50}},
		}},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := srv.store.SaveObjectRepository(repo); err != nil {
		t.Fatalf("SaveObjectRepository: %v", err)
	}
	ctx, cancel := srv.runner.executionOperationContext(context.Background())
	defer cancel()
	srv.persistSelfHealToRepository(ctx, storage.DefaultProjectID, &dsl.Script{
		ProjectID: storage.DefaultProjectID,
		Actions: []dsl.Action{{
			Name:      "Btn",
			Type:      "browser_click",
			ObjectRef: repo.ID + ":Btn",
			Metadata:  resolvedObjectRefMetadata(repo.ID, "Btn"),
		}},
	}, &engine.ReplayReport{
		Events: []engine.ReplayActionEvent{healEventWithObjectRef("Btn", repo.ID, "Btn", "#healed", "css", 99)},
	})
	spyStore.mu.Lock()
	calls, leaseUsed := spyStore.updateCallCount, spyStore.lastLeaseName
	spyStore.mu.Unlock()
	if calls != 1 || leaseUsed != "controller-execution-slot-2" {
		t.Fatalf("selfHealRepositoryCASUpdater calls=%d leaseName=%q, want 1 / controller-execution-slot-2", calls, leaseUsed)
	}
}

// TestWorkerSlotControlAndPrimaryEndpointGuards verifies Round 5 Findings 3 & 4:
// cross-slot run controls and primary-only endpoints return 409 Conflict with
// zero generator RPCs, zero local fence corruption, zero secret/ref-key burn,
// and zero external GitHub check calls.
func TestWorkerSlotControlAndPrimaryEndpointGuards(t *testing.T) {
	srv, spy, leaseReader, secrets := newWorkerSlotTestHarness(t, 2)
	script := &dsl.Script{
		ID:       "s-slot0",
		Name:     "S0",
		Protocol: "http",
		Actions:  []dsl.Action{{Name: "hit", Type: "request", Target: "http://127.0.0.1/"}},
	}
	srv.runner.StoreScript(script)

	now := time.Now().UTC().Truncate(time.Microsecond)
	slot0ID := "run-owned-by-slot0"
	slot0Run := &ManagedTest{
		ID:                  slot0ID,
		RefKey:              slot0ID,
		Name:                slot0ID,
		ProjectID:           storage.DefaultProjectID,
		Status:              "RUNNING",
		ScenarioMode:        "vuser_driven",
		Duration:            2 * time.Minute,
		DurationStr:         "2m0s",
		CreatedAt:           now,
		StartedAt:           &now,
		TotalVUsers:         5,
		executionSlot:       0,
		executionFence:      "slot0-fence-keep",
		executionGeneration: 4,
		distributedTestRuntime: distributedTestRuntime{
			remoteTarget:          "gen-slot0:9091",
			remoteClient:          spy,
			remoteGroupTargets:    map[string]string{"g1": "gen-slot0:9091"},
			remoteClientsByTarget: map[string]generatorClient{"gen-slot0:9091": spy},
		},
		Groups: []TestGroup{{
			Name:       "g1",
			ScriptID:   script.ID,
			VUsers:     5,
			baseScript: script,
			script:     script,
		}},
	}
	slot0GoalID := "goal-owned-by-slot0"
	slot0Goal := &ManagedTest{
		ID:            slot0GoalID,
		RefKey:        slot0GoalID,
		Name:          slot0GoalID,
		ProjectID:     storage.DefaultProjectID,
		Status:        "RUNNING",
		ScenarioMode:  "goal_oriented",
		Duration:      2 * time.Minute,
		DurationStr:   "2m0s",
		CreatedAt:     now,
		StartedAt:     &now,
		executionSlot: 0,
		Groups:        []TestGroup{{Name: "g1", ScriptID: script.ID, VUsers: 5, baseScript: script, script: script}},
	}
	slot0PausedID := "paused-owned-by-slot0"
	slot0Paused := &ManagedTest{
		ID:            slot0PausedID,
		RefKey:        slot0PausedID,
		Name:          slot0PausedID,
		ProjectID:     storage.DefaultProjectID,
		Status:        "PAUSED",
		Duration:      2 * time.Minute,
		DurationStr:   "2m0s",
		CreatedAt:     now,
		StartedAt:     &now,
		PausedAt:      &now,
		executionSlot: 0,
		distributedTestRuntime: distributedTestRuntime{
			remoteTarget:          "gen-slot0:9091",
			remoteClient:          spy,
			remoteGroupTargets:    map[string]string{"g1": "gen-slot0:9091"},
			remoteClientsByTarget: map[string]generatorClient{"gen-slot0:9091": spy},
		},
		Groups: []TestGroup{{Name: "g1", ScriptID: script.ID, VUsers: 5, baseScript: script, script: script}},
	}
	srv.runner.mu.Lock()
	srv.runner.tests[slot0ID] = slot0Run
	srv.runner.tests[slot0GoalID] = slot0Goal
	srv.runner.tests[slot0PausedID] = slot0Paused
	srv.runner.mu.Unlock()
	if err := leaseReader.SaveTest(&storage.TestRecord{
		ID:                  slot0ID,
		RefKey:              slot0ID,
		Name:                slot0ID,
		ProjectID:           storage.DefaultProjectID,
		Status:              "RUNNING",
		ScenarioMode:        "vuser_driven",
		TotalVUsers:         5,
		StartTime:           now,
		StartedAt:           &now,
		ExecutionGeneration: 4,
		Groups: []any{TestGroup{
			Name:     "g1",
			ScriptID: script.ID,
			VUsers:   5,
		}},
	}); err != nil {
		t.Fatalf("SaveTest(%s): %v", slot0ID, err)
	}

	doReq := func(method, path, body string, pathIDs map[string]string, fn http.HandlerFunc) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for k, v := range pathIDs {
			req.SetPathValue(k, v)
		}
		w := httptest.NewRecorder()
		fn(w, req)
		return w
	}

	// Cross-slot active-run controls must all return 409 Conflict with zero side effects.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
		ids    map[string]string
		fn     http.HandlerFunc
	}{
		{"pause", http.MethodPost, "/api/v1/tests/" + slot0ID + "/pause", "", map[string]string{"id": slot0ID}, srv.handlePauseTest},
		{"resume", http.MethodPost, "/api/v1/tests/" + slot0PausedID + "/resume", "", map[string]string{"id": slot0PausedID}, srv.handleResumeTest},
		{"stop", http.MethodPost, "/api/v1/tests/" + slot0ID + "/stop", "", map[string]string{"id": slot0ID}, srv.handleStopTest},
		{"scale", http.MethodPost, "/api/v1/tests/" + slot0ID + "/vusers", `{"group":"g1","target_vusers":8}`, map[string]string{"id": slot0ID}, srv.handleScaleVUsers},
		{"duration", http.MethodPost, "/api/v1/tests/" + slot0ID + "/duration", `{"duration":"5m"}`, map[string]string{"id": slot0ID}, srv.handleAdjustDuration},
		{"goal", http.MethodPost, "/api/v1/tests/" + slot0GoalID + "/goal-target", `{"group":"g1","target_tps":25}`, map[string]string{"id": slot0GoalID}, srv.handleUpdateGoalTarget},
		{"preview_adjust", http.MethodPost, "/api/v1/tests/" + slot0ID + "/runtime-adjustment/preview", `{"duration":"4m"}`, map[string]string{"id": slot0ID}, srv.handlePreviewRuntimeAdjustment},
		{"group_rt_settings", http.MethodPut, "/api/v1/tests/" + slot0ID + "/groups/g1/runtime-settings", `{"expected_revision":"r1","fields":["iterations"],"runtime_settings":{"iterations":3}}`, map[string]string{"id": slot0ID, "group": "g1"}, srv.handleUpdateTestGroupRuntimeSettings},
		{"group_params", http.MethodPut, "/api/v1/tests/" + slot0ID + "/groups/g1/parameters", `{"expected_revision":"r1","parameters":[]}`, map[string]string{"id": slot0ID, "group": "g1"}, srv.handleUpdateTestGroupParameters},
	} {
		w := doReq(tc.method, tc.path, tc.body, tc.ids, tc.fn)
		if w.Code != http.StatusConflict {
			t.Fatalf("%s cross-slot status = %d body=%s, want 409", tc.name, w.Code, w.Body.String())
		}
	}
	if spy.pauseCalls.Load() != 0 || spy.scaleCalls.Load() != 0 || spy.durCalls.Load() != 0 || spy.stopCalls.Load() != 0 {
		t.Fatalf("cross-slot controls dispatched generator RPCs: pause=%d scale=%d dur=%d stop=%d", spy.pauseCalls.Load(), spy.scaleCalls.Load(), spy.durCalls.Load(), spy.stopCalls.Load())
	}
	if slot0Run.executionFence != "slot0-fence-keep" || slot0Run.executionGeneration != 4 || slot0Run.Status != "RUNNING" {
		t.Fatalf("cross-slot stop mutated local cached state: fence=%q gen=%d status=%q", slot0Run.executionFence, slot0Run.executionGeneration, slot0Run.Status)
	}
	if audits, err := srv.store.ListAuditEvents(storage.AuditEventFilter{ProjectID: storage.DefaultProjectID, Limit: 20}); err != nil || len(audits) != 0 {
		t.Fatalf("cross-slot controls created audit events (%+v, err=%v), want 0", audits, err)
	}

	// Primary-only endpoints on slot 2 must fail closed with 409 before external secrets/ref-key/GitHub checks.
	createBody := `{"script_id":"s-slot0","vusers":1,"duration":"1m","runtime_settings":{"env":{"TOK":"secret-val"}}}`
	wCreate := doReq(http.MethodPost, "/api/v1/tests", createBody, nil, srv.handleCreateTest)
	if wCreate.Code != http.StatusConflict {
		t.Fatalf("handleCreateTest on slot 2 status = %d body=%s, want 409", wCreate.Code, wCreate.Body.String())
	}
	if secrets.createCalls != 0 {
		t.Fatalf("handleCreateTest on slot 2 provisioned %d secrets before 409, want 0", secrets.createCalls)
	}
	if attempts, err := leaseReader.ListRuntimeSecretProvisioningAttempts(); err != nil || len(attempts) != 0 {
		t.Fatalf("handleCreateTest on slot 2 created secret attempts (%d, err=%v), want 0", len(attempts), err)
	}

	var githubCalls atomic.Int64
	ghStub := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		githubCalls.Add(1)
		rw.WriteHeader(http.StatusOK)
	}))
	defer ghStub.Close()
	ciMeta, err := encodeCIRunMetadata(ciRunMetadata{
		SchemaVersion: ciRunSchemaVersion,
		PublishCheck:  true,
		Source:        ciRunSource{Provider: "github", ServerURL: ghStub.URL, APIURL: ghStub.URL, Repository: "org/repo", RunID: "99"},
	})
	if err != nil {
		t.Fatalf("encodeCIRunMetadata: %v", err)
	}
	ciID := "ci-slot0-complete"
	endAt := now.Add(time.Minute)
	if err := srv.store.SaveTest(&storage.TestRecord{
		ID: ciID, RefKey: ciID, Name: ciID, ProjectID: storage.DefaultProjectID,
		Status: "COMPLETE", MaterializationKey: ciMeta, StartTime: now, EndTime: &endAt, Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest CI: %v", err)
	}
	wDelTest := doReq(http.MethodDelete, "/api/v1/tests/"+ciID, "", map[string]string{"id": ciID}, srv.handleDeleteTest)
	if wDelTest.Code != http.StatusConflict {
		t.Fatalf("handleDeleteTest for slot-0 CI run on slot 2 status = %d body=%s, want 409", wDelTest.Code, wDelTest.Body.String())
	}
	if githubCalls.Load() != 0 {
		t.Fatalf("handleDeleteTest on slot 2 called GitHub Check API %d times before 409, want 0", githubCalls.Load())
	}

	wDelProj := doReq(http.MethodDelete, "/api/v1/projects/"+storage.DefaultProjectID, "", map[string]string{"id": storage.DefaultProjectID}, srv.handleDeleteProject)
	if wDelProj.Code != http.StatusConflict {
		t.Fatalf("handleDeleteProject on slot 2 status = %d body=%s, want 409", wDelProj.Code, wDelProj.Body.String())
	}
	wPlanRun := doReq(http.MethodPost, "/api/v1/execution-plans/plan-1/run", "{}", map[string]string{"id": "plan-1"}, srv.handleMaterializeAndRunExecutionPlan)
	if wPlanRun.Code != http.StatusConflict {
		t.Fatalf("handleMaterializeAndRunExecutionPlan on slot 2 status = %d body=%s, want 409", wPlanRun.Code, wPlanRun.Body.String())
	}
	wResolveOcc := doReq(http.MethodPost, "/api/v1/scenarios/sc1/schedules/sch1/occurrences/occ1/resolve", `{"action":"skip"}`, map[string]string{"id": "sc1", "schedule_id": "sch1", "occurrence_id": "occ1"}, srv.handleResolveScenarioScheduleOccurrence)
	if wResolveOcc.Code != http.StatusConflict {
		t.Fatalf("handleResolveScenarioScheduleOccurrence on slot 2 status = %d body=%s, want 409", wResolveOcc.Code, wResolveOcc.Body.String())
	}
}

// TestCrossSlotHAReadRefreshAndMetricsFallback verifies Round 5 Finding 2:
// when primary (slot 0) and a worker (slot 2) both hold their slot leases on a
// shared database and LiveStateStore, refreshTestsForHARead keeps foreign-slot
// runs up to date without clobbering own-slot runs, and GetTestSummary /
// GetTestMetricsWindowContext observe status transitions and foreign LiveMetrics.
func TestCrossSlotHAReadRefreshAndMetricsFallback(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC().Truncate(time.Microsecond)

	primaryLead := newExecutionLeadership(store, "primary-own")
	primaryLead.tick()
	leases := &stubSlotLeaseTermStore{
		SQLiteStore: store,
		leases: map[string]*storage.SchedulerLease{
			"controller-execution-slot-2": {Name: "controller-execution-slot-2", OwnerID: "worker2-own", Generation: 2, SlotAware: true},
		},
	}
	workerLead := newSlotExecutionLeadership(leases, "worker2-own", 2)
	workerLead.tick()
	if !primaryLead.IsAdmitted() || !workerLead.IsAdmitted() {
		t.Fatal("failed to acquire primary/worker leadership")
	}

	liveState := newMemoryCacheBackend(cacheRuntimeConfig{KeyPrefix: "unit-cross-slot:"})
	primaryRunner := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(primaryLead))
	primaryRunner.setLiveStateStore(liveState)
	t.Cleanup(primaryRunner.beginShutdown)

	workerRunner := NewTestRunner(10, NewHub(), leases, WithExecutionLeadership(workerLead))
	workerRunner.testStore = leases
	workerRunner.setLiveStateStore(liveState)
	t.Cleanup(workerRunner.beginShutdown)

	// Persist slot-0 RUNNING run and keep an authoritative in-memory projection on worker for slot-2.
	if err := store.SaveTest(&storage.TestRecord{
		ID: "run-s0", RefKey: "run-s0", Name: "Slot0 Run", ProjectID: storage.DefaultProjectID,
		StartTime: now, StartedAt: &now, Status: "RUNNING", ExecutionGeneration: 1, Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	ownCtx, ownCancel := context.WithCancel(context.Background())
	t.Cleanup(ownCancel)
	workerOwn := &ManagedTest{
		ID: "run-s2-mem", RefKey: "run-s2-mem", Name: "WorkerOwnInMem", ProjectID: storage.DefaultProjectID,
		Status: "RUNNING", executionSlot: 2, executionFence: workerLead.executionFenceToken(),
		executionCtx: ownCtx, cancel: ownCancel, CreatedAt: now, StartedAt: &now,
	}
	workerRunner.mu.Lock()
	workerRunner.tests[workerOwn.ID] = workerOwn
	workerRunner.mu.Unlock()

	_ = liveState.SetRunSnapshot(context.Background(), RunLiveStateSnapshot{
		TestID:      "run-s0",
		UpdatedAt:   now,
		LiveMetrics: &LiveMetrics{Timestamp: now, ActiveVUsers: 77, TPS: 310.0},
	}, time.Minute)

	// Worker read refresh learns run-s0 while keeping its own-slot in-memory run-s2-mem intact.
	workerRunner.haTestRefresh.expire()
	listed := workerRunner.ListTests()
	foundS0, foundOwn := false, false
	for _, item := range listed {
		if item.ID == "run-s0" && item.Status == "RUNNING" {
			foundS0 = true
		}
		if item.ID == workerOwn.ID && item.Name == "WorkerOwnInMem" {
			foundOwn = true
		}
	}
	if !foundS0 || !foundOwn {
		t.Fatalf("worker ListTests after cross-slot refresh: foundS0=%v foundOwn=%v", foundS0, foundOwn)
	}
	if win, ok, err := workerRunner.GetTestMetricsWindowContext(context.Background(), "run-s0", nil, 10); err != nil || !ok || win.LiveMetrics == nil || win.LiveMetrics.ActiveVUsers != 77 {
		t.Fatalf("worker GetTestMetricsWindowContext(run-s0) = (ok=%v err=%v live=%+v), want ActiveVUsers=77", ok, err, win)
	}

	// Primary completes run-s0; worker GetTestSummary must immediately see COMPLETE (even before next 250ms list refresh).
	end := now.Add(2 * time.Second)
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld("run-s0", "COMPLETE", &end, "", storage.ExecutionLeaseName, primaryLead.executionFenceToken()); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("primary complete run-s0 = %v %v", res, err)
	}
	if snap, ok := workerRunner.GetTestSummary("run-s0"); !ok || snap.Status != "COMPLETE" {
		t.Fatalf("worker GetTestSummary(run-s0) = (%v, status=%q), want COMPLETE", ok, snap.Status)
	}

	// Cache-miss GetTest (includeHistory=true) on an uncached active foreign-slot run
	// must also populate LiveMetrics from shared LiveStateStore (Round 7 MEDIUM-1).
	uncachedID := "run-s0-uncached"
	if err := store.SaveTest(&storage.TestRecord{
		ID: uncachedID, RefKey: uncachedID, Name: "Uncached Slot0", ProjectID: storage.DefaultProjectID,
		StartTime: now, StartedAt: &now, Status: "RUNNING", ExecutionGeneration: 1, Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest(%s): %v", uncachedID, err)
	}
	_ = liveState.SetRunSnapshot(context.Background(), RunLiveStateSnapshot{
		TestID:      uncachedID,
		UpdatedAt:   now,
		LiveMetrics: &LiveMetrics{Timestamp: now, ActiveVUsers: 91, TPS: 415.0},
	}, time.Minute)
	gotUncached, ok := workerRunner.GetTest(uncachedID)
	if !ok || gotUncached == nil || gotUncached.LiveMetrics == nil || gotUncached.LiveMetrics.ActiveVUsers != 91 {
		t.Fatalf("worker GetTest(%s) on cache miss = (ok=%v live=%+v), want ActiveVUsers=91", uncachedID, ok, gotUncached)
	}

	// Without shared liveState, cached foreign active runs must still advance LiveMetrics
	// on GetTestSummary and GetTestMetricsWindowContext from stored interval history (Round 8 LOW-1).
	noLiveID := "run-s0-hist-only"
	t1 := now.Add(time.Second)
	t2 := now.Add(2 * time.Second)
	if err := store.SaveTest(&storage.TestRecord{
		ID: noLiveID, RefKey: noLiveID, Name: "HistoryFallback", ProjectID: storage.DefaultProjectID,
		StartTime: now, StartedAt: &now, Status: "RUNNING", ExecutionGeneration: 1, Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest(%s): %v", noLiveID, err)
	}
	if err := store.SaveHistory(noLiveID, t1, &LiveMetrics{Timestamp: t1, ActiveVUsers: 11, TPS: 10.0}); err != nil {
		t.Fatalf("SaveHistory(t1): %v", err)
	}
	// Cache initial t1 point on workerRunner while liveState misses noLiveID.
	if snap, ok := workerRunner.GetTestSummary(noLiveID); !ok || snap.LiveMetrics == nil || snap.LiveMetrics.ActiveVUsers != 11 {
		t.Fatalf("initial GetTestSummary(%s) = (%v, %+v), want ActiveVUsers=11", noLiveID, ok, snap)
	}
	if err := store.SaveHistory(noLiveID, t2, &LiveMetrics{Timestamp: t2, ActiveVUsers: 29, TPS: 85.0}); err != nil {
		t.Fatalf("SaveHistory(t2): %v", err)
	}
	if snap, ok := workerRunner.GetTestSummary(noLiveID); !ok || snap.LiveMetrics == nil || snap.LiveMetrics.ActiveVUsers != 29 {
		t.Fatalf("updated GetTestSummary(%s) = (%v, %+v), want ActiveVUsers=29", noLiveID, ok, snap)
	}
	if win, ok, err := workerRunner.GetTestMetricsWindowContext(context.Background(), noLiveID, nil, 10); err != nil || !ok || win.LiveMetrics == nil || win.LiveMetrics.ActiveVUsers != 29 {
		t.Fatalf("updated GetTestMetricsWindowContext(%s) = (ok=%v err=%v live=%+v), want ActiveVUsers=29", noLiveID, ok, err, win)
	}
}

// TestWorkerSlotExecutionPlanScheduleApprovalAndFleetGuards verifies Round 6
// Findings HIGH-1 & MEDIUM-1: Execution Plan CRUD, schedules, approvals, and
// fleet generator drain/cordon/evacuate & pool-allocation endpoints enforce
// slot-0 primary leadership with 409 Conflict and zero store mutations.
func TestWorkerSlotExecutionPlanScheduleApprovalAndFleetGuards(t *testing.T) {
	srv, _, leaseReader, _ := newWorkerSlotTestHarness(t, 2)
	now := time.Now().UTC().Truncate(time.Microsecond)

	plan := &storage.ExecutionPlan{
		ID:        "plan-s0",
		ProjectID: storage.DefaultProjectID,
		Name:      "Primary Plan",
		RunMode:   "parallel",
		Status:    "draft",
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := leaseReader.SaveExecutionPlan(plan); err != nil {
		t.Fatalf("SaveExecutionPlan: %v", err)
	}
	sched := &storage.ExecutionPlanSchedule{
		ID:        "sched-s0",
		PlanID:    plan.ID,
		ProjectID: storage.DefaultProjectID,
		Name:      "Nightly",
		CronExpr:  "0 * * * *",
		Enabled:   true,
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := leaseReader.SaveExecutionPlanSchedule(sched); err != nil {
		t.Fatalf("SaveExecutionPlanSchedule: %v", err)
	}
	approval := &storage.ExecutionPlanApproval{
		ID:          "appr-s0",
		PlanID:      plan.ID,
		ProjectID:   storage.DefaultProjectID,
		Policy:      "manual",
		Status:      "pending",
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := leaseReader.SaveExecutionPlanApproval(approval); err != nil {
		t.Fatalf("SaveExecutionPlanApproval: %v", err)
	}

	// Service-layer primary checks fail directly with errPrimarySlotRequired.
	svc := srv.executionPlanDomainService()
	if _, err := svc.CaptureMutationFence(); !errors.Is(err, errPrimarySlotRequired) {
		t.Fatalf("CaptureMutationFence err = %v, want errPrimarySlotRequired", err)
	}
	if _, err := svc.CreateSchedule(plan.ID, CreateExecutionPlanScheduleRequest{Name: "S", CronExpr: "* * * * *"}, testCreationActor{}); !errors.Is(err, errPrimarySlotRequired) {
		t.Fatalf("CreateSchedule err = %v, want errPrimarySlotRequired", err)
	}
	if _, _, err := svc.UpdateSchedule(plan.ID, sched.ID, CreateExecutionPlanScheduleRequest{Name: "S2", CronExpr: "* * * * *"}, testCreationActor{}); !errors.Is(err, errPrimarySlotRequired) {
		t.Fatalf("UpdateSchedule err = %v, want errPrimarySlotRequired", err)
	}
	if _, err := svc.DeleteSchedule(plan.ID, sched.ID); !errors.Is(err, errPrimarySlotRequired) {
		t.Fatalf("DeleteSchedule err = %v, want errPrimarySlotRequired", err)
	}
	if _, _, err := svc.ResolveApproval(plan.ID, approval.ID, true, "op", "ok"); !errors.Is(err, errPrimarySlotRequired) {
		t.Fatalf("ResolveApproval err = %v, want errPrimarySlotRequired", err)
	}

	doReq := func(method, path, body string, ids map[string]string, fn http.HandlerFunc) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for k, v := range ids {
			req.SetPathValue(k, v)
		}
		w := httptest.NewRecorder()
		fn(w, req)
		return w
	}

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
		ids    map[string]string
		fn     http.HandlerFunc
	}{
		{"create_plan", http.MethodPost, "/api/v1/execution-plans", `{"name":"P2"}`, nil, srv.handleCreateExecutionPlan},
		{"update_plan", http.MethodPut, "/api/v1/execution-plans/" + plan.ID, `{"name":"Mutated","revision":1}`, map[string]string{"id": plan.ID}, srv.handleUpdateExecutionPlan},
		{"delete_plan", http.MethodDelete, "/api/v1/execution-plans/" + plan.ID, "", map[string]string{"id": plan.ID}, srv.handleDeleteExecutionPlan},
		{"create_plan_schedule", http.MethodPost, "/api/v1/execution-plans/" + plan.ID + "/schedules", `{"name":"S2","cron_expr":"* * * * *"}`, map[string]string{"id": plan.ID}, srv.handleCreateExecutionPlanSchedule},
		{"update_plan_schedule", http.MethodPut, "/api/v1/execution-plans/" + plan.ID + "/schedules/" + sched.ID, `{"name":"S2","cron_expr":"* * * * *","expected_revision":1}`, map[string]string{"id": plan.ID, "schedule_id": sched.ID}, srv.handleUpdateExecutionPlanSchedule},
		{"delete_plan_schedule", http.MethodDelete, "/api/v1/execution-plans/" + plan.ID + "/schedules/" + sched.ID, "", map[string]string{"id": plan.ID, "schedule_id": sched.ID}, srv.handleDeleteExecutionPlanSchedule},
		{"approve_plan_approval", http.MethodPost, "/api/v1/execution-plans/" + plan.ID + "/approvals/" + approval.ID + "/approve", `{}`, map[string]string{"id": plan.ID, "approval_id": approval.ID}, srv.handleApproveExecutionPlanApproval},
		{"reject_plan_approval", http.MethodPost, "/api/v1/execution-plans/" + plan.ID + "/approvals/" + approval.ID + "/reject", `{}`, map[string]string{"id": plan.ID, "approval_id": approval.ID}, srv.handleRejectExecutionPlanApproval},
		{"fleet_drain_state", http.MethodPost, "/api/v1/fleet/drain", `{"target":"gen-slot:9091","drain_state":"draining"}`, nil, srv.handleSetGeneratorDrainState},
		{"fleet_cordon", http.MethodPost, "/api/v1/fleet/generators/gen-1/cordon", "", map[string]string{"id": "gen-1"}, srv.handleCordonGenerator},
		{"fleet_uncordon", http.MethodPost, "/api/v1/fleet/generators/gen-1/uncordon", "", map[string]string{"id": "gen-1"}, srv.handleUncordonGenerator},
		{"fleet_drain", http.MethodPost, "/api/v1/fleet/generators/gen-1/drain", "", map[string]string{"id": "gen-1"}, srv.handleDrainGenerator},
		{"fleet_evacuate", http.MethodPost, "/api/v1/fleet/generators/gen-1/evacuate", `{}`, map[string]string{"id": "gen-1"}, srv.handleEvacuateGenerator},
		{"fleet_pool_allocation", http.MethodPut, "/api/v1/fleet/pools/pool-1/allocation", `{}`, map[string]string{"id": "pool-1"}, srv.handleUpdateFleetPoolAllocation},
	} {
		w := doReq(tc.method, tc.path, tc.body, tc.ids, tc.fn)
		if w.Code != http.StatusConflict {
			t.Fatalf("%s on slot 2 returned %d (%s), want 409", tc.name, w.Code, w.Body.String())
		}
	}

	gotPlan, err := leaseReader.GetExecutionPlan(plan.ID)
	if err != nil || gotPlan == nil || gotPlan.Name != "Primary Plan" {
		t.Fatalf("plan mutated on slot 2: %+v err=%v", gotPlan, err)
	}
	gotSched, err := leaseReader.GetExecutionPlanSchedule(sched.ID)
	if err != nil || gotSched == nil || gotSched.Name != "Nightly" {
		t.Fatalf("schedule mutated on slot 2: %+v err=%v", gotSched, err)
	}
	gotAppr, err := leaseReader.GetExecutionPlanApproval(approval.ID)
	if err != nil || gotAppr == nil || gotAppr.Status != "pending" {
		t.Fatalf("approval mutated on slot 2: %+v err=%v", gotAppr, err)
	}
	if state := srv.currentGeneratorLifecycleState("gen-1", "gen-slot:9091"); state != "active" && state != "" {
		t.Fatalf("generator drain state mutated on slot 2: %q", state)
	}
	// Round 7 LOW-2 & LOW-3 checks.
	if err := srv.reconcileProvisioningRequests(context.Background()); err != nil {
		t.Fatalf("worker reconcileProvisioningRequests err = %v, want nil", err)
	}
	if reason := testGroupSettingsFailureReason(errWrongExecutionSlot); reason != "wrong_execution_slot" {
		t.Fatalf("testGroupSettingsFailureReason(errWrongExecutionSlot) = %q, want wrong_execution_slot", reason)
	}
}

// TestPrimaryDeleteActiveWorkerCIRunAndOwnSlotTerminalRefresh verifies Round 6
// Findings HIGH-2 & HIGH-3:
//   - slot 0 DELETE on an active (QUEUED) slot-1 CI run returns 409 Conflict with 0 GitHub calls;
//   - worker HA read refresh converges metadata updates (BaselinePinned, FolderID) on own-slot runs
//     and prunes finished own-slot runs deleted from durable storage by slot 0.
func TestPrimaryDeleteActiveWorkerCIRunAndOwnSlotTerminalRefresh(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC().Truncate(time.Microsecond)

	primaryLead := newExecutionLeadership(store, "primary-del")
	primaryLead.tick()
	leases := &stubSlotLeaseTermStore{
		SQLiteStore: store,
		leases: map[string]*storage.SchedulerLease{
			"controller-execution-slot-2": {Name: "controller-execution-slot-2", OwnerID: "worker2-own", Generation: 2, SlotAware: true},
		},
	}
	workerLead := newSlotExecutionLeadership(leases, "worker2-own", 2)
	workerLead.tick()
	if !primaryLead.IsAdmitted() || !workerLead.IsAdmitted() {
		t.Fatal("failed to acquire primary/worker leadership")
	}

	var githubCalls atomic.Int64
	ghStub := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		githubCalls.Add(1)
		rw.WriteHeader(http.StatusOK)
	}))
	defer ghStub.Close()

	ciMeta, err := encodeCIRunMetadata(ciRunMetadata{
		SchemaVersion: ciRunSchemaVersion,
		PublishCheck:  true,
		Source:        ciRunSource{Provider: "github", ServerURL: ghStub.URL, APIURL: ghStub.URL, Repository: "org/repo", RunID: "55"},
	})
	if err != nil {
		t.Fatalf("encodeCIRunMetadata: %v", err)
	}

	queuedID := "queued-worker-ci"
	terminalOwnID := "term-own-slot2"
	activeOwnID := "active-own-slot2"
	for _, rec := range []*storage.TestRecord{
		{
			ID: queuedID, RefKey: queuedID, Name: queuedID, ProjectID: storage.DefaultProjectID,
			MaterializationKey: ciMeta, Status: "QUEUED", StartTime: now,
			Groups: []any{},
		},
		{
			ID: terminalOwnID, RefKey: terminalOwnID, Name: terminalOwnID, ProjectID: storage.DefaultProjectID,
			Status: "COMPLETE", StartTime: now, EndTime: &now,
			Groups: []any{},
		},
		{
			ID: activeOwnID, RefKey: activeOwnID, Name: activeOwnID, ProjectID: storage.DefaultProjectID,
			Status: "RUNNING", StartTime: now,
			Groups: []any{},
		},
	} {
		if err := store.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest(%s): %v", rec.ID, err)
		}
	}

	primaryRunner := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(primaryLead))
	primaryRunner.durableExecutionFence = true
	t.Cleanup(primaryRunner.beginShutdown)
	primarySrv := &Server{store: store, runner: primaryRunner, leadership: primaryLead, haExecution: true}

	// Inject queuedID with ExecutionSlot=2 into primary cache/DB (SQLite stores slot via in-memory/snapshot projection).
	primaryRunner.mu.Lock()
	primaryRunner.tests[queuedID] = &ManagedTest{
		ID: queuedID, RefKey: queuedID, Name: queuedID, ProjectID: storage.DefaultProjectID,
		MaterializationKey: ciMeta, Status: "QUEUED", executionSlot: 2, placementState: "in_window", CreatedAt: now,
	}
	primaryRunner.mu.Unlock()
	// Also test GetTest returning slot-2 via cache/DB when store has executionSlot: force delete via primarySrv.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/tests/"+queuedID, nil)
	delReq.SetPathValue("id", queuedID)
	delW := httptest.NewRecorder()
	// Also test deleting a COMPLETE worker-slot CI run while archive work is still active -> 409 with 0 GitHub calls (Round 7 HIGH-1).
	completeCIID := "complete-worker-ci-archive"
	if err := store.SaveTest(&storage.TestRecord{
		ID: completeCIID, RefKey: completeCIID, Name: completeCIID, ProjectID: storage.DefaultProjectID,
		MaterializationKey: ciMeta, Status: "COMPLETE", StartTime: now, EndTime: &now,
		Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest(%s): %v", completeCIID, err)
	}
	primaryRunner.testStore = &slotOverrideTestStore{
		Store:             store,
		slotByID:          map[string]int{queuedID: 2, completeCIID: 2},
		blockedDeleteByID: map[string]storage.LeaseFencedDeleteResult{completeCIID: storage.LeaseFencedDeleteActive},
	}
	primarySrv.handleDeleteTest(delW, delReq)
	if delW.Code != http.StatusConflict {
		t.Fatalf("primary DELETE on active worker-slot CI run = %d (%s), want 409", delW.Code, delW.Body.String())
	}
	delCompleteReq := httptest.NewRequest(http.MethodDelete, "/api/v1/tests/"+completeCIID, nil)
	delCompleteReq.SetPathValue("id", completeCIID)
	delCompleteW := httptest.NewRecorder()
	primarySrv.handleDeleteTest(delCompleteW, delCompleteReq)
	if delCompleteW.Code != http.StatusConflict {
		t.Fatalf("primary DELETE on COMPLETE worker-slot CI run with active archive = %d (%s), want 409", delCompleteW.Code, delCompleteW.Body.String())
	}
	if githubCalls.Load() != 0 {
		t.Fatalf("primary DELETE on active/unfinished worker-slot CI runs made %d GitHub calls before 409, want 0", githubCalls.Load())
	}

	// Worker runner caches terminalOwnID and activeOwnID as slot-2 ownSlot runs.
	workerStore := &slotOverrideTestStore{Store: leases, slotByID: map[string]int{
		queuedID:      2,
		terminalOwnID: 2,
		activeOwnID:   2,
	}}
	workerRunner := NewTestRunner(10, NewHub(), workerStore, WithExecutionLeadership(workerLead))
	t.Cleanup(workerRunner.beginShutdown)
	workerRunner.mu.Lock()
	workerRunner.tests[terminalOwnID] = &ManagedTest{
		ID: terminalOwnID, RefKey: terminalOwnID, Name: terminalOwnID, ProjectID: storage.DefaultProjectID,
		Status: "COMPLETE", executionSlot: 2, placementState: "completed",
		CreatedAt: now, EndedAt: &now,
	}
	workerRunner.tests[activeOwnID] = &ManagedTest{
		ID: activeOwnID, RefKey: activeOwnID, Name: activeOwnID, ProjectID: storage.DefaultProjectID,
		Status: "RUNNING", executionSlot: 2, placementState: "in_window",
		CreatedAt: now, StartedAt: &now,
	}
	workerRunner.mu.Unlock()

	// Peer updates BaselinePinned on terminalOwnID and FolderID on both in DB.
	folderA := "folder-alpha"
	if err := store.SaveFolder(&storage.Folder{
		ID: folderA, ProjectID: storage.DefaultProjectID, Name: "Alpha", Category: "general",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveFolder(%s): %v", folderA, err)
	}
	pinnedAt := now.Add(time.Second)
	for _, id := range []string{terminalOwnID, activeOwnID} {
		rec, err := store.GetTest(id)
		if err != nil {
			t.Fatalf("GetTest(%s): %v", id, err)
		}
		rec.FolderID = &folderA
		if id == terminalOwnID {
			rec.BaselinePinned = true
			rec.BaselinePinnedAt = &pinnedAt
		}
		if err := store.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest update(%s): %v", id, err)
		}
	}

	workerRunner.haTestRefresh.expire()
	listed := workerRunner.ListTests()
	byID := map[string]*ManagedTest{}
	for _, item := range listed {
		byID[item.ID] = item
	}
	if got := byID[terminalOwnID]; !got.BaselinePinned || got.FolderID == nil || *got.FolderID != folderA {
		t.Fatalf("terminal ownSlot run did not converge metadata on ListTests: pinned=%v folder=%v", got.BaselinePinned, got.FolderID)
	}
	if got := byID[activeOwnID]; got.FolderID == nil || *got.FolderID != folderA {
		t.Fatalf("non-terminal ownSlot run did not converge FolderID on ListTests: folder=%v", got.FolderID)
	}
	if snap, ok := workerRunner.GetTestSummary(terminalOwnID); !ok || !snap.BaselinePinned || snap.FolderID == nil || *snap.FolderID != folderA {
		t.Fatalf("GetTestSummary(%s) metadata = (ok=%v pinned=%v folder=%v), want pinned/folderA", terminalOwnID, ok, snap.BaselinePinned, snap.FolderID)
	}

	// Primary deletes finished terminalOwnID -> worker ListTests prunes it instead of keeping a ghost.
	res, err := store.DeleteTestIfLeaseHeld(terminalOwnID, storage.ExecutionLeaseName, primaryLead.executionFenceToken())
	if err != nil || res != storage.LeaseFencedDeleteDeleted {
		t.Fatalf("DeleteTestIfLeaseHeld(%s) = (%v, %v), want deleted", terminalOwnID, res, err)
	}
	workerRunner.haTestRefresh.expire()
	for _, item := range workerRunner.ListTests() {
		if item.ID == terminalOwnID {
			t.Fatalf("deleted terminal ownSlot run %s remained as a ghost in worker ListTests", terminalOwnID)
		}
	}
}

type slotOverrideTestStore struct {
	storage.Store
	slotByID          map[string]int
	blockedDeleteByID map[string]storage.LeaseFencedDeleteResult
}

func (s *slotOverrideTestStore) CheckTestDeletionAllowedForSlot(id string, slot int) (storage.LeaseFencedDeleteResult, error) {
	if res, ok := s.blockedDeleteByID[id]; ok {
		return res, nil
	}
	if checker, ok := s.Store.(testSlotDeletePreflightStore); ok {
		return checker.CheckTestDeletionAllowedForSlot(id, slot)
	}
	return storage.LeaseFencedDeleteDeleted, nil
}

func (s *slotOverrideTestStore) GetTest(id string) (*storage.TestRecord, error) {
	rec, err := s.Store.GetTest(id)
	if err == nil && rec != nil {
		s.applySlotOverride(rec)
	}
	return rec, err
}

func (s *slotOverrideTestStore) ListTests(projectID string, folderID *string) ([]*storage.TestRecord, error) {
	recs, err := s.Store.ListTests(projectID, folderID)
	if err == nil {
		s.stampSlots(recs)
	}
	return recs, err
}

func (s *slotOverrideTestStore) applySlotOverride(rec *storage.TestRecord) {
	if rec == nil {
		return
	}
	if slot, ok := s.slotByID[rec.ID]; ok {
		rec.ExecutionSlot = slot
		if slot >= 1 && (rec.PlacementState == "" || rec.PlacementState == "unbound") {
			if isTerminalTestStatus(rec.Status) {
				rec.PlacementState = "completed"
			} else {
				rec.PlacementState = "in_window"
			}
		}
	}
}

func (s *slotOverrideTestStore) stampSlots(recs []*storage.TestRecord) {
	for _, rec := range recs {
		s.applySlotOverride(rec)
	}
}

func (s *slotOverrideTestStore) GetRunChangeHead() (storage.RunChangeHead, error) {
	return s.Store.(runChangeLogReader).GetRunChangeHead()
}

func (s *slotOverrideTestStore) ListRunChangesAfter(after int64, limit int) ([]storage.RunChange, error) {
	return s.Store.(runChangeLogReader).ListRunChangesAfter(after, limit)
}

func (s *slotOverrideTestStore) GetTestsByIDs(ids []string) ([]*storage.TestRecord, error) {
	recs, err := s.Store.(runChangeLogReader).GetTestsByIDs(ids)
	if err == nil {
		s.stampSlots(recs)
	}
	return recs, err
}
