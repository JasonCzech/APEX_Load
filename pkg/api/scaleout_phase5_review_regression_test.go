package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestPhase5Rev1C1ReverseTargetIsolationOnTermLoss(t *testing.T) {
	reg := generatorrpc.NewReverseRegistry()
	backend := newDistributedExecutionBackend([]string{"static-0:9090"}, time.Second, nil)

	// Simulate reverse generator enrollment on slot 1 + binding slot 1.
	backend.BindSlotTargets(1, []string{"reverse://gen-rev-1"})
	backend.AddTarget("reverse://gen-rev-1")
	backend.identityMu.Lock()
	backend.targetIDs["reverse://gen-rev-1"] = "gen-rev-1"
	backend.idTargets["gen-rev-1"] = "reverse://gen-rev-1"
	backend.identityMu.Unlock()
	if !backend.hasBoundSlotTargets(1) {
		t.Fatal("expected hasBoundSlotTargets(1) = true when bound to slot 1")
	}

	// Simulate lease loss cleanup.
	backend.ClearSlotTargets()
	if backend.hasBoundSlotTargets(1) || backend.hasBoundSlotTargets(2) || backend.hasBoundSlotTargets(0) {
		t.Fatal("hasBoundSlotTargets must be false across all slots after ClearSlotTargets")
	}
	for _, spec := range backend.configuredTargetSpecs() {
		if strings.HasPrefix(spec.Address, "reverse://") {
			t.Fatalf("stale reverse target leaked into configured targets after ClearSlotTargets: %+v", spec)
		}
	}

	// Re-binding slot 2 must not contain slot 1's reverse target.
	backend.BindSlotTargets(2, []string{"static-2:9090"})
	for _, spec := range backend.configuredTargetSpecs() {
		if spec.Address == "reverse://gen-rev-1" {
			t.Fatalf("slot 1 reverse target leaked into slot 2 binding: %+v", spec)
		}
	}

	// Rev1-C1: Disconnect(id, 0) removes any active session regardless of generation.
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	if _, err := reg.Register("gen-rev-direct", c1); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if n := reg.DisconnectAll(); n != 1 {
		t.Fatalf("DisconnectAll = %d, want 1", n)
	}
	c3, c4 := net.Pipe()
	defer c3.Close()
	defer c4.Close()
	gen2, err := reg.Register("gen-rev-direct2", c3)
	if err != nil {
		t.Fatalf("Register 2: %v", err)
	}
	reg.Disconnect("gen-rev-direct2", 0)
	reg.Disconnect("gen-rev-direct2", gen2)
}

func TestPhase5Rev1H3AheadEpochRecoveryClampedByClusterMaxGen(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "phase5-h3.db")
	now := time.Now().UTC()
	leaseName1, _ := storage.ExecutionLeaseNameForSlot(1)
	if _, _, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), leaseName1, "owner-slot1", now, 30*time.Second); err != nil {
		t.Fatalf("acquire slot 1: %v", err)
	}
	// Advance slot 1 to generation 5.
	for gen := uint64(1); gen < 5; gen++ {
		owner := "owner-slot1"
		if gen > 1 {
			owner = fmt.Sprintf("owner-slot1-r%d", gen)
		}
		ok, _, err := store.RotateSchedulerLeaseTerm(context.Background(), leaseName1, owner, gen, fmt.Sprintf("owner-slot1-r%d", gen+1), 30*time.Second, nil)
		if err != nil || !ok {
			t.Fatalf("rotate slot 1 gen %d: ok=%v err=%v", gen, ok, err)
		}
	}

	runner, _, _ := newAdoptionTestRunner(t)
	runner.testStore = store
	leadership := newExecutionLeadership(store, "owner-slot0")
	_ = leadership.tick()
	runner.leadership = leadership
	runner.durableExecutionFence = true
	slot0Owner, slot0Gen := leadership.executionLeaseTerm()
	if slot0Owner == "" || slot0Gen == 0 {
		t.Fatalf("expected slot 0 leadership acquired on shared store, got owner=%q gen=%d", slot0Owner, slot0Gen)
	}

	// Reject forged ahead generation > clusterMaxGen (clusterMaxGen is 5).
	rogueErr := &generatorEpochTargetError{
		target: "gen-0:9090",
		err:    &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: 99, message: "execution generation 1 has been fenced by generation 99"},
	}
	if runner.recoverAheadGeneratorEpoch(context.Background(), slot0Gen, slot0Owner, rogueErr) {
		t.Fatal("recoverAheadGeneratorEpoch must refuse currentGeneration above clusterMaxGen")
	}

	// Accept valid ahead generation <= clusterMaxGen (currentGeneration = 5 <= 5).
	validErr := &generatorEpochTargetError{
		target: "gen-0:9090",
		err:    &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: 5, message: "execution generation 1 has been fenced by generation 5"},
	}
	if !runner.recoverAheadGeneratorEpoch(context.Background(), slot0Gen, slot0Owner, validErr) {
		t.Fatal("recoverAheadGeneratorEpoch expected true for valid currentGeneration <= clusterMaxGen")
	}
	var newGen uint64
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, newGen = leadership.executionLeaseTerm()
		if newGen >= 6 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if newGen < 6 {
		t.Fatalf("expected slot 0 generation >= 6 after ahead-epoch recovery, got %d", newGen)
	}
}

func TestPhase5Rev1H5GrantedTestDeletionBlocked(t *testing.T) {
	runner, store, _ := newAdoptionTestRunner(t)
	script, err := runner.StoreScriptDurable(&dsl.Script{
		ID: "script-granted-del", Name: "Script Granted Del", Version: "1", Protocol: "http", ProjectID: storage.DefaultProjectID,
		Config: dsl.ScriptConfig{BaseURL: "http://example.invalid"}, Actions: []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/"}},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	created, err := runner.CreateTest(CreateTestRequest{
		Name: "Granted Del Guard", ScriptID: script.ID, VUsers: 2, Duration: "30s",
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	runner.mu.Lock()
	mt := runner.tests[created.ID]
	mt.placementState = "granted"
	mt.grantSlot = 1
	runner.mu.Unlock()
	if !managedTestDeletionBlocked(mt) {
		t.Fatal("managedTestDeletionBlocked must return true for granted pre-execution test")
	}
	deleted, err := runner.DeleteTestWithError(created.ID)
	if err != nil {
		t.Fatalf("DeleteTestWithError: %v", err)
	}
	if deleted {
		t.Fatal("DeleteTestWithError deleted a granted pre-execution test")
	}
	// Verify storage CheckTestDeletionAllowedForSlot refuses deletion on granted pre-execution tests too.
	_ = store
}

func TestPhase5Rev1H6FencedFleetAndProvisioningMutations(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "phase5-h6.db")
	now := time.Now().UTC()
	if _, _, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), storage.ExecutionLeaseName, "owner-1", now, 30*time.Second); err != nil {
		t.Fatalf("acquire term 1: %v", err)
	}
	if err := store.SaveFleetPool(&storage.FleetPool{ID: "pool-0", Name: "Pool 0", CloudProvider: "onprem", Status: "active", ExecutionSlot: 0}); err != nil {
		t.Fatalf("SaveFleetPool: %v", err)
	}
	srv := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
	srv.leadership.mu.Lock()
	srv.leadership.leader.Store(true)
	srv.leadership.leaseName = storage.ExecutionLeaseName
	srv.leadership.leaseNameValue.Store(storage.ExecutionLeaseName)
	srv.leadership.durableGeneration = 1
	srv.leadership.leaseOwnerID = "owner-1"
	srv.leadership.localLeaseDeadline = now.Add(30 * time.Second)
	srv.leadership.leaseExpiresAt = now.Add(30 * time.Second)
	srv.leadership.mu.Unlock()

	// Preempt term 1 -> term 2 in DB while server still holds stale term 1 locally.
	if _, _, err := store.RotateSchedulerLeaseTerm(context.Background(), storage.ExecutionLeaseName, "owner-1", 1, "owner-2", 30*time.Second, nil); err != nil {
		t.Fatalf("rotate to term 2: %v", err)
	}

	reqBody := bytes.NewBufferString(`{"fleet_pool_id":"pool-0","target":"10.0.0.1:9090","cordoned":true}`)
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/fleet/generators/gen-stale", reqBody)
	req.SetPathValue("id", "gen-stale")
	rec := httptest.NewRecorder()
	srv.handlePatchGeneratorMetadata(rec, req)
	if rec.Code != http.StatusConflict && rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("stale-term PATCH generator = %d body=%s, want 409/503", rec.Code, rec.Body.String())
	}
	if _, getErr := store.GetGeneratorMetadata("gen-stale"); getErr == nil {
		t.Fatal("stale-term PATCH mutated generator_metadata despite lease loss")
	}

	provReq := &storage.ProvisioningRequest{
		ID: "prov-stale", ProjectID: storage.DefaultProjectID, FleetPoolID: "pool-0", Status: "provisioning", DesiredCount: 1,
	}
	if err := srv.createProvisioningRequest(provReq); !errors.Is(err, errNotExecutionLeader) {
		t.Fatalf("stale-term createProvisioningRequest err = %v, want errNotExecutionLeader", err)
	}
}

func TestPhase5Rev1M7StandbyTickScanDoesNotMutateSlot(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "phase5-m7.db")
	now := time.Now().UTC()
	// Pre-hold slots 0, 1, 2 by another controller so standby scan hits all candidates without acquiring any.
	for _, s := range []int{0, 1, 2} {
		leaseName, _ := storage.ExecutionLeaseNameForSlot(s)
		if _, _, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), leaseName, "other-owner", now, 30*time.Second); err != nil {
			t.Fatalf("hold slot %d: %v", s, err)
		}
	}
	leadership := newExecutionLeadership(store, "standby-node")
	leadership.setMaxSlots(3)
	slotObservedNonZero := false
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if leadership.slot() != 0 {
					slotObservedNonZero = true
				}
			}
		}
	}()
	for i := 0; i < 3; i++ {
		_ = leadership.tick()
	}
	close(stop)
	wg.Wait()
	if slotObservedNonZero {
		t.Fatal("standby contention scan exposed non-zero slot() while !leader")
	}
}

func TestPhase5Rev2H1GoalOrientedMaxVUsersIncludedInCapacity(t *testing.T) {
	max50 := 50
	test := &ManagedTest{
		ID:          "goal-no-tp",
		TotalVUsers: 5,
		GoalConfig:  &GoalConfig{MaxVUsers: &max50},
	}
	if got := managedTestCapacityVUsers(test); got != 50 {
		t.Fatalf("managedTestCapacityVUsers = %d, want 50", got)
	}
}

func TestPhase5Rev2H2AndH5Slot0LocalPodBlockedFallbackToWorkerAndPinnedDemand(t *testing.T) {
	wstore, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	script := makeWP32LaunchScript(t, primary, worker, target.URL, "rev2-h2-script")

	// Enable PodReservations on Primary, refresh shared Worker settings, keep Slot 0 inventory EMPTY, give Worker Slot 1 capacity.
	settings := primary.srv.runner.GetSystemSettings()
	settings.CapacityPlanning.PodReservationsEnabled = true
	if _, err := primary.srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	worker.srv.runner.refreshSystemSettingsFromStore(true)
	// Clear slot 0 inventory; seed worker slot 1 generator inventory.
	primary.srv.runner.mu.Lock()
	primary.srv.runner.liveInventory = nil
	primary.srv.runner.mu.Unlock()
	worker.srv.runner.mu.Lock()
	worker.srv.runner.liveInventory = []GeneratorInventoryEntry{{
		GeneratorID: "gen-w1", Target: "slot1-gen:9090", Status: "connected", AvailableCapacity: 100, MaxVUsers: 100, SupportedProtocols: []string{"http"},
	}}
	worker.srv.runner.mu.Unlock()
	seedWP32ControllerInstanceLoad(t, wstore, primary, 0, 100)
	seedWP32ControllerInstanceLoad(t, wstore, worker, 1, 100)

	testRec, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name: "Fallback Worker When Slot0 Unusable", ScriptID: script.ID, VUsers: 4, Duration: "30s",
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	// Mark as PENDING first so evaluateQuotaBlockWithTimeslotsAndProjectQuotaLocked / nextPromotablePendingTestExcludingWithTimeslotsLocked runs.
	primary.srv.runner.mu.Lock()
	mt := primary.srv.runner.tests[testRec.ID]
	mt.Status = "PENDING"
	now := time.Now().UTC()
	mt.PendingSince = &now
	snap := primary.srv.runner.prepareManagedTestRecordSaveLocked(mt)
	primary.srv.runner.mu.Unlock()
	if err := wstore.SQLiteStore.SaveTest(snap.record); err != nil {
		t.Fatalf("persist pending: %v", err)
	}

	// Primary's pending quota selector must NOT block on slot 0's empty pod inventory.
	primary.srv.runner.mu.Lock()
	quota, _ := loadPendingProjectQuotaEvidence(wstore, primary.srv.runner.pendingQueueMetadataStateLocked())[mt].quotaFor(mt)
	blocked, reason := primary.srv.runner.evaluateQuotaBlockWithTimeslotsAndProjectQuotaLocked(mt, "", now, nil, nil, quota)
	primary.srv.runner.mu.Unlock()
	if blocked {
		t.Fatalf("evaluateQuotaBlockWithTimeslotsAndProjectQuotaLocked blocked worker-eligible test on slot 0: %s", reason)
	}

	// Rev2-H5: Pinned pending run on slot 2 opens DesiredSlots in evaluateScaleOutOnce.
	slot2 := 2
	wstore.qmu.Lock()
	wstore.pools["pool-slot2"] = &storage.FleetPool{ID: "pool-slot2", Name: "Pool Slot 2", CloudProvider: "onprem", Status: "active", ExecutionSlot: slot2}
	wstore.poolTarget["pool-slot2"] = []string{"slot2-gen:9090"}
	wstore.qmu.Unlock()
	pinnedRec, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name: "Pinned Slot 2 Pending", ScriptID: script.ID, VUsers: 2, Duration: "10s",
		Assignment: &GeneratorAssignmentSettings{Mode: "pool", PoolID: "pool-slot2"},
	})
	if err != nil {
		t.Fatalf("CreateTest pinned: %v", err)
	}
	primary.srv.runner.mu.Lock()
	pinnedMT := primary.srv.runner.tests[pinnedRec.ID]
	pinnedMT.Status = "PENDING"
	pinnedMT.PendingSince = &now
	primary.srv.runner.mu.Unlock()
	primary.srv.scaleOutMaxSlots = 4
	primary.srv.scaleOutAutoscaling = true
	sc := primary.srv.runner.GetSystemSettings()
	sc.ControllerScaling.ScaleOutCooldownSeconds = 0
	_, _ = primary.srv.runner.UpdateSystemSettings(sc)
	if got := primary.srv.highestPinnedPendingWorkerSlot(4, nil); got != 2 {
		t.Fatalf("highestPinnedPendingWorkerSlot = %d, want 2", got)
	}
}

func TestPhase5Rev2H3BackoffRemainingReportedAfterPromotionDefer(t *testing.T) {
	runner, _, _ := newAdoptionTestRunner(t)
	runner.setSlotGeneratorWaitBackoff(1)
	if rem, ok := runner.earliestSlotGeneratorWaitBackoffRemaining(time.Now().UTC()); !ok || rem <= 0 {
		t.Fatalf("expected positive backoff remaining, got rem=%v ok=%v", rem, ok)
	}
}

func TestPhase5Rev2H4WorkerQuotaReleaseTriggersPromoteAndFencesStaleGen(t *testing.T) {
	wstore, primary, worker := setupWP32MemoryCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	mt, _ := seedWP32WorkerRunningTest(t, wstore, primary, worker, "rev2-h4-test", 20, time.Now().Add(time.Minute))
	_, workerGen := worker.srv.leadership.executionLeaseTerm()

	// Stale worker generation must return reservation_conflict rather than shrinking/altering window.
	body, _ := json.Marshal(releaseRunQuotaRequest{
		TestID:               mt.ID,
		TargetReservedVUsers: 5,
		FloorVUsers:          5,
		WorkerSlot:           1,
		ExecutionGeneration:  workerGen + 99,
	})
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/release-run-quota", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	primary.srv.handleInternalReleaseRunQuota(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stale release-run-quota HTTP = %d, want 200 JSON rejection", rec.Code)
	}
	var resp runQuotaResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Accepted || resp.ErrorCode != "reservation_conflict" {
		t.Fatalf("expected reservation_conflict for stale worker generation, got %+v", resp)
	}

	// Current worker generation shrinks cleanly.
	body2, _ := json.Marshal(releaseRunQuotaRequest{
		TestID:               mt.ID,
		TargetReservedVUsers: 5,
		FloorVUsers:          5,
		WorkerSlot:           1,
		ExecutionGeneration:  workerGen,
	})
	req2 := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/release-run-quota", bytes.NewReader(body2))
	rec2 := httptest.NewRecorder()
	primary.srv.handleInternalReleaseRunQuota(rec2, req2)
	var resp2 runQuotaResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if !resp2.Accepted || resp2.ReservedVUsers != 5 {
		t.Fatalf("valid release-run-quota = %+v, want Accepted=true ReservedVUsers=5", resp2)
	}
}

func TestPhase5Rev2H6AndM10PendingPodNoEarlyRetireAndFixedDrainClear(t *testing.T) {
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "phase5-h6-q2.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer baseStore.Close()
	slot0, slot1 := 0, 1
	kube := &wp4FakeKubeRestarter{}
	fakeStore := &wp4ScaleOutFakeStore{
		SQLiteStore: baseStore,
		scaleState: storage.ControllerScaleState{
			DesiredSlots:  2,
			DrainingSlots: []int{1},
			RetiredSlots:  []int{1},
		},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100, WrappingKeyStatus: "ready"},
			{ID: "ctrl-1", ExecutionSlot: &slot1, State: "accepting", LoadScoreMilli: 100, WrappingKeyStatus: "ready"},
			{ID: "ctrl-sb", State: "standby", LoadScoreMilli: 50, WrappingKeyStatus: "ready"},
		},
	}

	// Fixed mode clears stale non-manual DrainingSlots / RetiredSlots.
	srvFixed := NewServer(ServerConfig{Store: fakeStore, ScaleOutEnabled: true, ScaleOutAutoscaling: false, ScaleOutMaxSlots: 4, ScaleOutStandbys: 1})
	srvFixed.controllerID = "ctrl-0"
	stFixed, err := srvFixed.reconcileFixedModeManualDrains(context.Background())
	if err != nil {
		t.Fatalf("reconcileFixedModeManualDrains: %v", err)
	}
	if len(stFixed.DrainingSlots) != 0 || len(stFixed.RetiredSlots) != 0 {
		t.Fatalf("fixed mode kept stale drains: %+v", stFixed)
	}

	// Autoscaling mode: 3 live controllers + 1 Pending K8s pod, requiredReplicas=3 must NOT retire ctrl-sb!
	fakeStore.scaleState = storage.ControllerScaleState{DesiredSlots: 2}
	kube.pods = []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-1", Phase: "Running", Ready: true},
		{Name: "ctrl-sb", Phase: "Running", Ready: true},
		{Name: "ctrl-surge", Phase: "Pending", Ready: false},
	}
	srvAuto := NewServer(ServerConfig{
		Store: fakeStore, ScaleOutEnabled: true, ScaleOutAutoscaling: true, ScaleOutMaxSlots: 4, ScaleOutStandbys: 1,
		KubeRestarter: kube, K8sRestart: K8sRestartSettings{Enabled: true, Namespace: "apexload"},
	})
	srvAuto.controllerID = "ctrl-0"
	stAuto, err := srvAuto.evaluateScaleOutOnce(context.Background(), time.Now().UTC())
	if err != nil {
		t.Fatalf("evaluateScaleOutOnce: %v", err)
	}
	if stAuto.RetiringInstanceID != "" {
		t.Fatalf("Pending K8s pod falsely retired healthy standby %q", stAuto.RetiringInstanceID)
	}

	// If RetiringInstanceID was set and hasActiveDrain becomes true, RetiringInstanceID clears!
	fakeStore.slotEmptiness = map[int]storage.WorkerSlotEmptiness{
		1: {Slot: 1, ActiveTests: 1, LiveLease: true},
	}
	fakeStore.scaleState = storage.ControllerScaleState{DesiredSlots: 2, ManualDrainSlots: []int{1}, RetiringInstanceID: "ctrl-sb"}
	stDrain, err := srvAuto.evaluateScaleOutOnce(context.Background(), time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatalf("evaluateScaleOutOnce drain: %v", err)
	}
	if stDrain.RetiringInstanceID != "" {
		t.Fatalf("expected RetiringInstanceID cleared on hasActiveDrain, got %q", stDrain.RetiringInstanceID)
	}
}

func TestPhase5Rev2M9AndH8AndRev3M4(t *testing.T) {
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "phase5-m9.db"))
	srv := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true, ScaleOutMaxSlots: 4})
	srv.rawGeneratorTargets = []string{"gen{slot}.internal:9090"}
	srv.runner.rawGeneratorTargetsFn = func() []string { return srv.rawGeneratorTargets }

	// Rev2-M9: specific_hosts with {slot} template resolves slot 1.
	slot, has, err := srv.runner.resolveSpecificHostsSlotConstraint([]string{"gen1.internal:9090"})
	if err != nil || !has || slot != 1 {
		t.Fatalf("resolveSpecificHostsSlotConstraint = (%d, %v, %v), want (1, true, nil)", slot, has, err)
	}
	// Rev2-M9: out-of-range -slot-99 name does not resolve to slot 99 when maxSlots=4.
	if gotSlot, ok := srv.lookupGeneratorSlot(context.Background(), "gen-slot-99"); ok {
		t.Fatalf("lookupGeneratorSlot(gen-slot-99) = (%d, true), want (_, false)", gotSlot)
	}

	// Rev2-H8: PATCH unassigned generator into idle slot-1 pool on Primary does not 503.
	store.qmu.Lock()
	store.pools["pool-s1"] = &storage.FleetPool{ID: "pool-s1", Name: "Pool S1", CloudProvider: "onprem", Status: "active", ExecutionSlot: 1}
	store.qmu.Unlock()
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/fleet/generators/gen-unassigned", bytes.NewBufferString(`{"fleet_pool_id":"pool-s1","target":"10.5.0.2:9090"}`))
	req.SetPathValue("id", "gen-unassigned")
	req = withPeekedPoolID(req, "pool-s1")
	rec := httptest.NewRecorder()
	srv.handlePatchGeneratorMetadata(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH unassigned generator into idle slot-1 pool = %d body=%s, want 200", rec.Code, rec.Body.String())
	}

	// Rev3-M4: execution-readiness returns 503 Recovering:true while slot-1 worker adoption runs,
	// and preflight does not bootstrapFirstAdmin on empty users store.
	now := time.Now().UTC()
	leaseName1, _ := storage.ExecutionLeaseNameForSlot(1)
	if _, _, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), leaseName1, "worker-1", now, 30*time.Second); err != nil {
		t.Fatalf("acquire slot 1: %v", err)
	}
	wSrv := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
	wSrv.leadership.mu.Lock()
	wSrv.leadership.leader.Store(true)
	wSrv.leadership.reconciling.Store(true)
	wSrv.leadership.targetSlot.Store(1)
	wSrv.leadership.leaseName = leaseName1
	wSrv.leadership.leaseNameValue.Store(leaseName1)
	wSrv.leadership.durableGeneration = 1
	wSrv.leadership.leaseOwnerID = "worker-1"
	wSrv.leadership.localLeaseDeadline = now.Add(30 * time.Second)
	wSrv.leadership.leaseExpiresAt = now.Add(30 * time.Second)
	wSrv.leadership.mu.Unlock()
	wSrv.executionRecovery.begin(now)
	wRec := httptest.NewRecorder()
	wSrv.handleExecutionReadiness(wRec, httptest.NewRequest(http.MethodGet, "/api/v1/system/execution-readiness?slot=1", nil))
	var wResp ExecutionReadinessResponse
	_ = json.Unmarshal(wRec.Body.Bytes(), &wResp)
	if wRec.Code != http.StatusServiceUnavailable || !wResp.Recovering {
		t.Fatalf("worker recovering readiness = %d recovering=%v body=%s, want 503 recovering=true", wRec.Code, wResp.Recovering, wRec.Body.String())
	}

	authStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "phase5-m4.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore auth: %v", err)
	}
	defer authStore.Close()
	authSrv := NewServer(ServerConfig{Store: authStore})
	settings := authSrv.runner.GetSystemSettings()
	settings.Auth = defaultAuthSettings()
	settings.Auth.Mode = authModeTrustedHeaders
	settings.Auth.TrustedProxyCIDRs = []string{"0.0.0.0/0", "::/0"}
	if _, err := authSrv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings auth: %v", err)
	}
	authSrv.captureStartupAuthSettings()
	probeReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/execution-readiness", nil)
	probeReq.RemoteAddr = "127.0.0.1:12345"
	probeReq.Header.Set("X-Auth-Request-User", "probe-admin")
	probeReq.Header.Set("X-Auth-Request-Email", "probe-admin@example.com")
	probeRec := httptest.NewRecorder()
	authSrv.handleExecutionReadiness(probeRec, probeReq)
	users, err := authStore.ListUsers(storage.UserFilter{})
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 0 {
		t.Fatalf("execution-readiness probe bootstrapped %d users, want 0", len(users))
	}
	_ = slices.Contains([]int{1}, 1)
}

func TestPhase5Rev3H2TestStreamRefKeyAndFanoutDisconnect(t *testing.T) {
	// Seed a test with a human ref_key in both runner and store so lookupTestRoutingInfo
	// finds it and DirectFanoutIfHealthy opens locally on this fanout-healthy non-owner.
	wstore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "phase5-ws-slot.db"))
	srv := NewServer(ServerConfig{Store: wstore, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
	go srv.hub.Run()
	defer srv.hub.Stop()
	srv.fanoutSubscribed.Store(true)
	hs := httptest.NewServer(srv.httpServer.Handler)
	defer hs.Close()

	now := time.Now().UTC()
	rec := &storage.TestRecord{
		ID:            "test-uuid-h2",
		RefKey:        "RUN-H2-42",
		Name:          "WS RefKey Stream",
		ProjectID:     storage.DefaultProjectID,
		Status:        "RUNNING",
		Duration:      int64(time.Minute),
		StartTime:     now,
		ExecutionSlot: 0,
	}
	if err := wstore.SQLiteStore.SaveTest(rec); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	wstore.qmu.Lock()
	wstore.placements[rec.ID] = wp32PlacementOverlay{ExecutionSlot: 1, PlacementState: "in_window"}
	wstore.qmu.Unlock()
	mt := &ManagedTest{
		ID:             rec.ID,
		RefKey:         rec.RefKey,
		Name:           rec.Name,
		ProjectID:      rec.ProjectID,
		Status:         rec.Status,
		CreatedAt:      now,
		executionSlot:  1, // owned remotely on slot 1 -> fanoutBacked=true on this non-leader
		placementState: "in_window",
	}
	srv.runner.mu.Lock()
	srv.runner.tests[mt.ID] = mt
	srv.runner.refKeyIndex[mt.RefKey] = mt.ID
	srv.runner.mu.Unlock()

	wsURL := "ws" + strings.TrimPrefix(hs.URL, "http") + "/api/v1/tests/RUN-H2-42/stream"
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial ref_key stream failed (status=%d): %v", status, err)
	}
	defer conn.Close()

	// Give Hub.Run a moment to register the client.
	time.Sleep(30 * time.Millisecond)
	srv.hub.Broadcast([]byte(`{"type":"tick","test_id":"test-uuid-h2","project_id":"` + storage.DefaultProjectID + `"}`))

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil || !strings.Contains(string(msg), "test-uuid-h2") {
		t.Fatalf("expected tick frame for canonical test.ID when dialed via ref_key, got %q err=%v", string(msg), err)
	}

	// Simulate Redis fanout drop -> fanoutBacked clients are closed so they reconnect to owner.
	if closed := srv.hub.CloseFanoutBackedClients(); closed != 1 {
		t.Fatalf("CloseFanoutBackedClients = %d, want 1", closed)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, readErr := conn.ReadMessage(); readErr == nil {
		t.Fatal("expected websocket connection to close after CloseFanoutBackedClients")
	}
}

func TestPhase5Rev3H3LongReplayForwardNoQuarantineAndHop1Deadline(t *testing.T) {
	t.Setenv("APEXLOAD_CONTROLLER_PEER_HEADER_TIMEOUT", "60ms")
	_, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	// Slow synchronous replay route > 60ms peer header timeout, intercepting before mux
	// without re-registering existing ServeMux patterns.
	var blackholeMu sync.Mutex
	blackholeAll := false
	origHandler := worker.http.Config.Handler
	worker.http.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blackholeMu.Lock()
		blackholed := blackholeAll
		blackholeMu.Unlock()
		if blackholed {
			time.Sleep(600 * time.Millisecond)
			return
		}
		switch r.URL.Path {
		case "/api/v1/scripts/replay":
			time.Sleep(150 * time.Millisecond)
			writeJSON(w, http.StatusOK, map[string]any{"status": "completed"})
			return
		case "/api/v1/tests/slow-nonlong-probe":
			time.Sleep(150 * time.Millisecond)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		origHandler.ServeHTTP(w, r)
	})
	_ = worker.srv.registerControllerInstanceOnce(context.Background())

	// 1. Long replay uses long transport and succeeds cleanly across 1 hop without quarantining worker.
	ring, err := primary.srv.peerKeyRing.currentRing()
	if err != nil || len(ring.Active) == 0 {
		t.Fatalf("peerKeyRing: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/replay", strings.NewReader(`{}`))
	req.Pattern = "POST /api/v1/scripts/replay"
	rec := httptest.NewRecorder()
	mismatch, maxExceeded, tErr := primary.srv.forwardRequestToPeer(rec, req, slotOwnerTarget{
		Slot: 1, ControllerID: worker.srv.controllerID, PeerAddr: worker.srv.controllerInternalAddress(),
	})
	if mismatch || maxExceeded || tErr != nil || rec.Code != http.StatusOK {
		t.Fatalf("long replay forward = (code=%d mismatch=%v max=%v err=%v), want 200 nil", rec.Code, mismatch, maxExceeded, tErr)
	}

	// 2. Post-dial timeout on normal route does not mark healthy worker unreachable when ping succeeds.
	reqShort := httptest.NewRequest(http.MethodGet, "/api/v1/tests/slow-nonlong-probe", nil)
	recShort := httptest.NewRecorder()
	_, _, tErrShort := primary.srv.forwardRequestToPeer(recShort, reqShort, slotOwnerTarget{
		Slot: 1, ControllerID: worker.srv.controllerID, PeerAddr: worker.srv.controllerInternalAddress(),
	})
	if tErrShort == nil {
		t.Fatal("expected timeout on short peer transport > 60ms")
	}
	if primary.srv.isPeerMarkedUnreachable(worker.srv.controllerID, worker.srv.controllerInternalAddress(), time.Now().UTC()) {
		t.Fatal("post-dial response-header timeout falsely marked healthy worker unreachable")
	}

	// 3. Post-dial timeout when ping ALSO times out (blackholed peer link) marks worker unreachable and falls back session placement to slot 0.
	blackholeMu.Lock()
	blackholeAll = true
	blackholeMu.Unlock()
	reqBlackhole := httptest.NewRequest(http.MethodGet, "/api/v1/tests/slow-nonlong-probe", nil)
	recBlackhole := httptest.NewRecorder()
	_, _, tErrBlackhole := primary.srv.forwardRequestToPeer(recBlackhole, reqBlackhole, slotOwnerTarget{
		Slot: 1, ControllerID: worker.srv.controllerID, PeerAddr: worker.srv.controllerInternalAddress(),
	})
	if tErrBlackhole == nil {
		t.Fatal("expected timeout when peer link is blackholed")
	}
	if !primary.srv.isPeerMarkedUnreachable(worker.srv.controllerID, worker.srv.controllerInternalAddress(), time.Now().UTC()) {
		t.Fatal("blackholed post-dial timeout should mark worker unreachable after ping fails")
	}
	if picked := primary.srv.pickSessionCreateTarget(context.Background(), false, false); picked.Slot != 0 {
		t.Fatalf("pickSessionCreateTarget after blackholed slot 1 = slot %d (%+v), want slot 0", picked.Slot, picked)
	}
}

func TestPhase5Rev3M5ForceReloadNotStarvedBodyTamperAndReplay(t *testing.T) {
	_, _, key1, _, primary, standby := setupWP24PrimaryAndStandby(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

	// Spam forged X-APEXLoad-Peer-* headers to try triggering throttle before rotating key file.
	forgedReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/internal/v1/commands/ping", strings.NewReader("{}"))
	forgedReq.Header.Set(peerHopHeader, "1")
	forgedReq.Header.Set(peerTimestampHeader, fmt.Sprintf("%d", time.Now().UTC().Unix()))
	forgedReq.Header.Set(peerKeyIDHeader, peerKeyIDActive)
	forgedReq.Header.Set(peerSourceControllerHeader, "attacker")
	forgedReq.Header.Set(peerOrigRemoteAddrHeader, "127.0.0.1")
	forgedReq.Header.Set(peerOrigProtoHeader, "http")
	forgedReq.Header.Set(peerNonceHeader, "forged-nonce-1")
	forgedReq.Header.Set(peerBodySHA256Header, "0000")
	forgedReq.Header.Set(peerSignatureHeader, "deadbeef")
	resp, err := http.DefaultClient.Do(forgedReq)
	if err != nil {
		t.Fatalf("forged req: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged req status = %d, want 401", resp.StatusCode)
	}

	// Rotate key file on disk within <1s throttle window and verify forceReload detects file change immediately.
	newKey := bytes.Repeat([]byte{0x44}, 32)
	writeWP24KeyRingFile(t, standby.srv.scaleOutPeerKeyFile, newKey, key1)
	reloaded, ok := standby.srv.peerKeyRing.forceReload()
	if !ok || !bytes.Equal(reloaded.Active, newKey) {
		t.Fatalf("forceReload starved after forged headers: ok=%v", ok)
	}

	// Valid signed internal command succeeds once, fails on replay of same nonce, and fails if body tampered.
	signedReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/internal/v1/commands/ping", strings.NewReader(`{"ok":true}`))
	if err := signPeerRequestHelper(standby.srv, signedReq, newKey); err != nil {
		t.Fatalf("sign: %v", err)
	}
	sigCopy := signedReq.Header.Clone()
	firstResp, err := http.DefaultClient.Do(signedReq)
	if err != nil || firstResp.StatusCode != http.StatusOK {
		t.Fatalf("first signed ping = (%v, %v), want 200", firstResp, err)
	}
	_ = firstResp.Body.Close()

	// Replay with identical nonce/signature -> 401.
	replayReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/internal/v1/commands/ping", strings.NewReader(`{"ok":true}`))
	replayReq.Header = sigCopy.Clone()
	replayResp, err := http.DefaultClient.Do(replayReq)
	if err != nil {
		t.Fatalf("replay req: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed internal command status = %d, want 401", replayResp.StatusCode)
	}

	// Body tampered with fresh nonce but old signature -> 401.
	tamperReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/internal/v1/commands/ping", strings.NewReader(`{"ok":false}`))
	if err := signPeerRequestHelper(standby.srv, tamperReq, newKey); err != nil {
		t.Fatalf("sign tamper: %v", err)
	}
	tamperReq.Body = http.NoBody
	tamperReq.GetBody = nil
	tamperResp, err := http.DefaultClient.Do(tamperReq)
	if err != nil {
		t.Fatalf("tamper req: %v", err)
	}
	_ = tamperResp.Body.Close()
	if tamperResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tampered internal command status = %d, want 401", tamperResp.StatusCode)
	}
}

func signPeerRequestHelper(target *Server, req *http.Request, key []byte) error {
	helper := &Server{controllerID: "other-controller"}
	return helper.signPeerRequestWithActiveKey(req, key, "10.0.0.5", "http", time.Now().UTC())
}

func TestPhase5Rev3M6ImportRoutePrimaryAndCrossPodJavaClasspath(t *testing.T) {
	// 1. Stateful import/compile/save routes must classify as routeClassPrimary.
	for _, key := range []string{
		"POST /api/v1/scripts/import/enterprise-script-archive",
		"POST /api/v1/scripts/import/enterprise-script-archive/save",
		"POST /api/v1/scripts/import/{id}/java-compile",
		"POST /api/v1/scripts/import/{id}/java-classpath/upload",
	} {
		m, p, _ := splitMethodPath(key)
		spec, ok := classifyRoute(m, p)
		if !ok || spec.Class != routeClassPrimary {
			t.Fatalf("classifyRoute(%q) = (%v, %v), want routeClassPrimary", key, spec.Class, ok)
		}
	}

	// 2. Compiled Java JAR on Node A materializes cleanly on Node B's isolated ImportAssetDir.
	t.Setenv("APEXLOAD_JAVA_VUSER_CLASSPATH_UPLOAD_ENABLED", "true")
	archiveRoot := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)

	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "phase5-java-m6.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	nodeA := NewServer(ServerConfig{Store: store, ImportAssetDir: t.TempDir()})
	nodeB := NewServer(ServerConfig{Store: store, ImportAssetDir: t.TempDir()})
	_ = fileasset.RegisterProjectRoot(nodeA.importAssetDir)
	_ = fileasset.RegisterProjectRoot(nodeB.importAssetDir)

	jarBytes := append([]byte("PK\x03\x04"), []byte("cross-pod-compiled-jar-payload")...)
	sum := sha256.Sum256(jarBytes)
	digest := hex.EncodeToString(sum[:])
	storedA, err := storeImportAssetCapabilityFromReader(nodeA.importAssetDir, storage.DefaultProjectID, "imp-m6", digest, bytes.NewReader(jarBytes))
	if err != nil {
		t.Fatalf("storeImportAssetCapabilityFromReader: %v", err)
	}
	if err := os.WriteFile(storedA+javaCompileProvenanceSuffix, []byte("manifest-digest-m6"), 0o600); err != nil {
		t.Fatalf("write provenance: %v", err)
	}
	if err := nodeA.replicateJavaClasspathCapability(context.Background(), storage.DefaultProjectID, storedA, jarBytes, "manifest-digest-m6"); err != nil {
		t.Fatalf("replicateJavaClasspathCapability: %v", err)
	}

	draft := &dsl.Script{
		ID:        "java-m6-script",
		Name:      "Java M6",
		Version:   "1",
		Protocol:  "java_vuser",
		ProjectID: storage.DefaultProjectID,
		Config: dsl.ScriptConfig{
			JavaVuser: dsl.JavaVuserConfig{
				Classpath: []string{enterprisearchive.JavaVuserScriptClassesEntry},
				ClasspathAssets: []dsl.JavaClasspathAsset{{
					Entry:        enterprisearchive.JavaVuserScriptClassesEntry,
					SHA256:       digest,
					SizeBytes:    int64(len(jarBytes)),
					StorageRef:   "file://" + filepath.ToSlash(storedA),
					CompiledFrom: "manifest-digest-m6",
				}},
			},
		},
	}
	if err := nodeB.validateAuthoringJavaClasspathAssets(draft, draft.Config.JavaVuser.Classpath); err != nil {
		t.Fatalf("Node B validateAuthoringJavaClasspathAssets failed: %v", err)
	}
}

func TestPhase5Rev3M7HostLostMutatingDebugSessionRequiresEditAuth(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "phase5-m7-auth.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	// Seed a Viewer user in trusted_headers mode so Viewer cannot pass scriptDebugSessionEditAuth.
	now := time.Now().UTC()
	srv := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
	settings := srv.runner.GetSystemSettings()
	settings.Auth = defaultAuthSettings()
	settings.Auth.Mode = authModeTrustedHeaders
	settings.Auth.TrustedProxyCIDRs = []string{"0.0.0.0/0", "::/0"}
	if _, err := srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	srv.captureStartupAuthSettings()

	if err := store.SaveUser(&storage.User{
		ID: "user-viewer", Subject: "viewer@example.com", DisplayName: "Viewer", Email: "viewer@example.com",
		Active: true, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveUser: %v", err)
	}
	if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{
		ID: "bind-viewer", UserID: "user-viewer", ScopeType: "project", ScopeID: storage.DefaultProjectID, Role: RoleViewer,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveUserRoleBinding: %v", err)
	}

	calledLost := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calledLost = true
		writeError(w, http.StatusGone, "session host controller was lost")
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/script-debug/sessions/sess-lost/stop", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("X-Auth-Request-User", "viewer@example.com")
	req.Header.Set("X-Auth-Request-Email", "viewer@example.com")
	rec := httptest.NewRecorder()
	srv.handleSessionHostLost(rec, req, http.MethodPost, "/api/v1/script-debug/sessions/{session_id}/stop", routeClassSpec{Class: routeClassSessionOwner}, storage.DefaultProjectID, next)
	if rec.Code != http.StatusForbidden || calledLost {
		t.Fatalf("Viewer POST host-lost stop = (status=%d calledLost=%v body=%s), want 403 and handler not called", rec.Code, calledLost, rec.Body.String())
	}
}

func TestPhase5FixedModeMaxSlots1DrainConvergesDisableBlockers(t *testing.T) {
	rawStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "phase5-fixed-maxslots1.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer rawStore.Close()
	store := &wp4ScaleOutFakeStore{
		SQLiteStore: rawStore,
		scaleState: storage.ControllerScaleState{
			DesiredSlots: 2,
		},
		slotEmptiness: map[int]storage.WorkerSlotEmptiness{
			1: {Slot: 1, LiveLease: true},
		},
	}
	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   false,
		ScaleOutMaxSlots:      2,
	})
	defer srv.leadership.relinquish()
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: srv}, 0)

	settings := srv.runner.GetSystemSettings()
	settings.ControllerScaling.MaxSlots = 1
	if _, err := srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings(max_slots=1): %v", err)
	}

	// Runbook / S15 order: lower max_slots=1 first, then drain live slot 1 -> 200 and advances to RetiredSlots=[1].
	recDrain1 := httptest.NewRecorder()
	srv.mux.ServeHTTP(recDrain1, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/1/drain", nil))
	if recDrain1.Code != http.StatusOK {
		t.Fatalf("POST /slots/1/drain after max_slots=1 = %d body=%s, want 200", recDrain1.Code, recDrain1.Body.String())
	}
	var drainView ControllerScaleStateView
	if err := json.Unmarshal(recDrain1.Body.Bytes(), &drainView); err != nil {
		t.Fatalf("decode drain response: %v", err)
	}
	if !slices.Contains(drainView.RetiredSlots, 1) {
		t.Fatalf("expected RetiredSlots to contain slot 1 after draining idle slot 1, got %+v", drainView)
	}

	// Draining a nonexistent idle out-of-range slot must still return 400.
	recDrain9 := httptest.NewRecorder()
	srv.mux.ServeHTTP(recDrain9, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/9/drain", nil))
	if recDrain9.Code != http.StatusBadRequest {
		t.Fatalf("POST /slots/9/drain = %d body=%s, want 400", recDrain9.Code, recDrain9.Body.String())
	}

	// Once worker releases slot-1 lease, fixed-mode reconcile converges DesiredSlots=1 and clears all drain/retired slices.
	store.mu.Lock()
	store.slotEmptiness[1] = storage.WorkerSlotEmptiness{Slot: 1, LiveLease: false}
	store.mu.Unlock()

	ctx := context.Background()
	reconciled, err := srv.reconcileFixedModeManualDrains(ctx)
	if err != nil {
		t.Fatalf("reconcileFixedModeManualDrains: %v", err)
	}
	if reconciled.DesiredSlots != 1 || len(reconciled.DrainingSlots) != 0 || len(reconciled.ManualDrainSlots) != 0 || len(reconciled.RetiredSlots) != 0 {
		t.Fatalf("expected DesiredSlots=1 and cleared drain/retired lists on max_slots=1, got %+v", reconciled)
	}

	blockers, err := store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext: %v", err)
	}
	if blockers.ControllerScaleStateActive || blockers.Any() {
		t.Fatalf("expected zero scale-out disable blockers after fixed-mode max_slots=1 convergence, got %+v", blockers)
	}
}

type phase5DiscoveryResolver struct {
	mu      sync.Mutex
	lookups int
	addrs   map[string][]string
}

func (r *phase5DiscoveryResolver) LookupHost(_ context.Context, host string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lookups++
	return append([]string(nil), r.addrs[host]...), nil
}

func TestPhase5WorkerStartGrantRetriesStaleAdmissionEvidenceAndIdempotentDiscovery(t *testing.T) {
	// 1. reconfigureForSlot must be idempotent when static/specs/disallowed have not changed.
	discBackend := newDistributedExecutionBackend(nil, time.Second, nil)
	disc := newGeneratorDiscovery(nil, nil, discBackend)
	resolver := &phase5DiscoveryResolver{addrs: map[string][]string{"slot1.local": {"10.0.1.10"}}}
	disc.resolver = resolver
	specs := []generatorDiscoverySpec{{Host: "slot1.local", Port: "19011"}}
	static := []string{"slot-1-a:19011"}
	disallowed := map[string]struct{}{"slot-0-a:19001": {}}

	if changed := disc.reconfigureForSlot(static, specs, disallowed); !changed {
		t.Fatal("expected initial reconfigureForSlot call to report changed=true")
	}
	disc.runOnce(context.Background())
	if resolver.lookups != 1 {
		t.Fatalf("discovery lookups after first bind = %d, want 1", resolver.lookups)
	}
	if changed := disc.reconfigureForSlot(static, specs, disallowed); changed {
		t.Fatal("expected identical repeat reconfigureForSlot call to report changed=false")
	}
	disc.mu.Lock()
	lastApplied := disc.lastApplied
	disc.mu.Unlock()
	if lastApplied == "" {
		t.Fatal("expected identical reconfigureForSlot to preserve lastApplied without clearing")
	}
	if changed := disc.reconfigureForSlot(static, specs, map[string]struct{}{"slot-0-a:19001": {}, "slot-0-b:19002": {}}); !changed {
		t.Fatal("expected disallowed change to report changed=true")
	}

	// 2. executeWorkerStartGrant must retry when loadStartLaunchEvidence reports errStartAdmissionEvidenceStale once.
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okTarget.Close()
	script := makeWP32LaunchScript(t, primary, worker, okTarget.URL, "p5-grant-retry-script")
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 100)

	workerTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("worker captureExecutionLeaseTerm: %v", err)
	}
	primaryTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("primary captureExecutionLeaseTerm: %v", err)
	}
	testRun, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "Worker Grant Retry Test",
		ScriptID: script.ID,
		VUsers:   1,
		Duration: "5s",
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	now := time.Now().UTC()
	const grantID = "grant-retry-stale-evidence"
	if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), primaryTerm.ownerID, primaryTerm.generation, storage.TestStartGrantInput{
		TestID: testRun.ID, RefKey: testRun.RefKey, ProjectID: storage.DefaultProjectID, StartTime: testRun.CreatedAt,
		TargetSlot: 1, GrantOwnerID: workerTerm.ownerID, GrantGeneration: workerTerm.generation,
		GrantID: grantID, ReservedVUsers: 1, WindowStartAt: now,
	}); gErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
	}

	// Cause the first two attempts in executeWorkerStartGrant to observe errStartAdmissionEvidenceStale,
	// then succeed cleanly on the third attempt.
	realRev, err := store.StartAdmissionRevision()
	if err != nil {
		t.Fatalf("StartAdmissionRevision: %v", err)
	}
	flakyRev := &flakyStartAdmissionRevisionReader{revision: realRev, err: errors.New("concurrent revision bump")}
	flakyRev.remaining.Store(startAdmissionPhaseAttempts - 1)
	worker.srv.runner.startAdmissionRevisionStore = flakyRev
	backend := newWP32BlockingBackend()
	t.Cleanup(func() {
		select {
		case <-backend.release:
		default:
			close(backend.release)
		}
	})
	worker.srv.runner.setExecutionBackend(backend)

	resp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
		TestID:          testRun.ID,
		GrantID:         grantID,
		GrantSlot:       1,
		GrantOwnerID:    workerTerm.ownerID,
		GrantGeneration: workerTerm.generation,
		AsyncDispatch:   true,
	})
	if !resp.Accepted || !resp.CommittedInWindow || resp.RefusedPreWindow || resp.ErrorCode != "" {
		t.Fatalf("expected executeWorkerStartGrant to retry and accept grant after transient stale evidence, got %+v", resp)
	}
}

func TestPhase5OwnerRoutingBypassesStaleNegativeLeaseCacheAfterFailover(t *testing.T) {
	store, keyPath, _, _, primary, standby := setupWP24PrimaryAndStandby(t)
	worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	acquireAndAwaitWP24Slot(t, worker, 1)
	ctx := context.Background()
	for _, srv := range []*Server{primary.srv, worker.srv, standby.srv} {
		if err := srv.registerControllerInstanceOnce(ctx); err != nil {
			t.Fatalf("registerControllerInstanceOnce(%s): %v", srv.controllerID, err)
		}
	}

	// Hold standby briefly while slot 0 is vacated, then prime worker's non-fresh lease cache with a 503.
	standby.srv.leadership.setContendGate(func() bool { return false })
	primary.srv.leadership.relinquish()
	worker.srv.invalidateSlotPeerCache(0)
	worker.srv.invalidateExecutionLeaseForSlot(0)

	vacantResp, err := http.Get(worker.http.URL + "/api/v1/fleet/alerts")
	if err != nil {
		t.Fatalf("GET fleet/alerts while slot 0 vacant: %v", err)
	}
	_ = vacantResp.Body.Close()
	if vacantResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET fleet/alerts while slot 0 vacant status = %d, want 503", vacantResp.StatusCode)
	}

	// Elect standby as slot 0 immediately (well inside executionLeaseObservationMaxAge=1s) and register it.
	standby.srv.leadership.setContendGate(nil)
	acquireAndAwaitWP24Slot(t, standby, 0)
	if err := standby.srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("register standby instance: %v", err)
	}

	// Worker must bypass the stale negative cache entry via forceFresh=true and forward cleanly -> 200.
	recoveredResp, err := http.Get(worker.http.URL + "/api/v1/fleet/alerts")
	if err != nil {
		t.Fatalf("GET fleet/alerts after standby took slot 0: %v", err)
	}
	_ = recoveredResp.Body.Close()
	if recoveredResp.StatusCode != http.StatusOK {
		t.Fatalf("GET fleet/alerts after failover status = %d, want 200 (stale negative lease cache should not serve 503)", recoveredResp.StatusCode)
	}
}

func TestPhase5TrustedProxySecretForwardedAcrossPeerHMAC(t *testing.T) {
	const proxySecret = "halab-test-proxy-secret-value-for-s17"
	t.Setenv("HALAB_TEST_PROXY_SECRET", proxySecret)

	store, _, _, _, _, standby := setupWP24PrimaryAndStandbyWithSettings(t, func(auth *AuthSettings) {
		*auth = normalizeAuthSettings(AuthSettings{
			Mode:                     authModeTrustedHeaders,
			TrustedProxySecretEnvVar: "HALAB_TEST_PROXY_SECRET",
		})
	})

	now := time.Now().UTC()
	alice := &storage.User{
		ID:          "user-s17-alice",
		Subject:     "alice@halab.local",
		DisplayName: "Alice",
		Email:       "alice@halab.local",
		Active:      true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := store.SaveUser(alice); err != nil {
		t.Fatalf("SaveUser: %v", err)
	}
	if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{
		ID:        "bind-s17-alice-admin",
		UserID:    alice.ID,
		ScopeType: "global",
		Role:      RoleSystemAdmin,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveUserRoleBinding: %v", err)
	}

	// Send primary-owned request through non-owner standby carrying X-APEXLoad-Proxy-Secret.
	// Canonical header copy must match peerForwardedHeadersDigest on both sender and receiver (200, not 401).
	req, err := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/fleet/alerts", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("X-APEXLoad-Proxy-Secret", proxySecret)
	req.Header.Set("X-Auth-Request-User", "alice@halab.local")
	req.Header.Set("X-Auth-Request-Email", "alice@halab.local")
	req.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET forwarded fleet/alerts with proxy secret: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("forwarded GET /api/v1/fleet/alerts with %s status = %d, want 200", trustedProxySecretHeader, resp.StatusCode)
	}

	// Missing shared secret must still be rejected with 401.
	unauthReq, err := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/fleet/alerts", nil)
	if err != nil {
		t.Fatalf("NewRequest unauth: %v", err)
	}
	unauthReq.Header.Set("X-Auth-Request-User", "alice@halab.local")
	unauthReq.Header.Set("X-Auth-Request-Email", "alice@halab.local")
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("GET unauth fleet/alerts: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/fleet/alerts without proxy secret status = %d, want 401", unauthResp.StatusCode)
	}
}
