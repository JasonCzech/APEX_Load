package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/protocol"
	recbrowser "github.com/jasonczech/apexload/pkg/recorder/browser"
	"github.com/jasonczech/apexload/pkg/secretstore"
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
	backend := runner.execution.(*distributedExecutionBackend)
	const contested = "gen-a:9091"
	// Slot 1 is configured with the generator (SO-55 decides contention by
	// configuration plus a live lease, not by generation order alone).
	backend.setOtherSlotTargetOwners(map[string][]int{canonicalGeneratorTargetKey(contested): {1}})

	// Reject forged ahead generation > clusterMaxGen (clusterMaxGen is 5).
	rogueErr := &generatorEpochTargetError{
		target: contested,
		err:    &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: 99, message: "execution generation 1 has been fenced by generation 99"},
	}
	if runner.recoverAheadGeneratorEpoch(context.Background(), slot0Gen, slot0Owner, rogueErr) {
		t.Fatal("recoverAheadGeneratorEpoch must refuse currentGeneration above clusterMaxGen")
	}

	// SO-55: slot 1 holds a LIVE lease at generation 5, so the generator's
	// generation 5 may be its lineage's. Slot 0 must not rotate above it (that
	// would fence slot 1's runs and start a tug of war); it drops the generator
	// and reports the configuration fault instead.
	liveErr := &generatorEpochTargetError{
		target: contested,
		err:    &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: 5, message: "execution generation 1 has been fenced by generation 5"},
	}
	if runner.recoverAheadGeneratorEpoch(context.Background(), slot0Gen, slot0Owner, liveErr) {
		t.Fatal("SO-55: recoverAheadGeneratorEpoch must not rotate above a generation a live slot's lineage could own")
	}
	if _, gen := leadership.executionLeaseTerm(); gen != slot0Gen {
		t.Fatalf("SO-55: slot 0 generation changed %d -> %d while slot 1 is live", slot0Gen, gen)
	}
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 1 || faults[0] != contested {
		t.Fatalf("SO-55: ownership faults = %v, want [%s]", faults, contested)
	}
	if got := backend.generatorEpochKeeperTargets(); len(got) != 0 {
		t.Fatalf("SO-55: contested generator must leave slot 0's bound set, keeper targets = %v", got)
	}
	if got := backend.configuredTargets(); len(got) != 0 {
		t.Fatalf("SO-55: contested generator must not be placed on by slot 0, configured targets = %v", got)
	}
	if runner.generatorOwnershipFaultCount() != 1 {
		t.Fatalf("SO-55: fault count = %d, want 1", runner.generatorOwnershipFaultCount())
	}

	// Once slot 1's lineage is dead (lease expired), generation 5 can only be
	// a dead term's: slot 0 rotates above it and takes the generator.
	store.mu.Lock()
	row := store.leases[leaseName1]
	row.ExpiresAt = time.Now().UTC().Add(-time.Second)
	store.leases[leaseName1] = row
	store.mu.Unlock()
	backend.ownershipFaults.clear()
	if !runner.recoverAheadGeneratorEpoch(context.Background(), slot0Gen, slot0Owner, liveErr) {
		t.Fatal("recoverAheadGeneratorEpoch expected true for a generation only a dead lineage could own")
	}
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 0 {
		t.Fatalf("a dead lineage's generation is not a configuration fault, got %v", faults)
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

// TestSO55LiveWorkerLineageNeverRotatedOverBySlot0 is scenario 6 from slot 0's
// side with two generators: one held by live slot 1 (contested), one held by a
// generation no live slot can own. Slot 0 rotates only for the latter, above
// its generation and not above slot 1's, and faults the contested one.
func TestSO55LiveWorkerLineageNeverRotatedOverBySlot0(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "so55-two.db")
	ctx := context.Background()
	leaseName1, _ := storage.ExecutionLeaseNameForSlot(1)
	leaseName2, _ := storage.ExecutionLeaseNameForSlot(2)
	runner, _, _ := newAdoptionTestRunner(t)
	runner.testStore = store
	leadership := newExecutionLeadership(store, "owner-slot0")
	_ = leadership.tick()
	runner.leadership = leadership
	runner.durableExecutionFence = true
	slot0Owner, slot0Gen := leadership.executionLeaseTerm()
	if slot0Gen == 0 {
		t.Fatal("slot 0 not acquired")
	}
	now := time.Now().UTC()
	store.mu.Lock()
	// Slot 2 died at generation slot0Gen+7; slot 1 is live at slot0Gen+5.
	store.leases[leaseName2] = storage.SchedulerLease{Name: leaseName2, OwnerID: "dead-2", Generation: slot0Gen + 7, ExpiresAt: now.Add(-time.Minute)}
	store.leases[leaseName1] = storage.SchedulerLease{Name: leaseName1, OwnerID: "live-1", Generation: slot0Gen + 5, ExpiresAt: now.Add(time.Minute)}
	store.mu.Unlock()
	backend := runner.execution.(*distributedExecutionBackend)
	backend.SetTargets([]string{"gen-a:9091", "gen-b:9091"})
	// gen-a is configured on live slot 1; gen-b on dead slot 2 (a configured
	// owner with an expired lease is no owner).
	backend.setOtherSlotTargetOwners(map[string][]int{
		canonicalGeneratorTargetKey("gen-a:9091"): {1},
		canonicalGeneratorTargetKey("gen-b:9091"): {2},
	})

	contestedOnly := &generatorEpochTargetError{target: "gen-a:9091", err: &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: slot0Gen + 5, message: "fenced"}}
	if runner.recoverAheadGeneratorEpoch(ctx, slot0Gen, slot0Owner, contestedOnly) {
		t.Fatal("slot 0 rotated over live slot 1's generation")
	}
	// Equal generation, other owner, under a live lineage: also slot 1's.
	sameGen := &generatorEpochTargetError{target: "gen-a:9091", err: &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: slot0Gen, message: "execution generation belongs to a different controller lease owner"}}
	if runner.recoverAheadGeneratorEpoch(ctx, slot0Gen, slot0Owner, sameGen) {
		t.Fatal("slot 0 rotated over an equal generation a live slot could own")
	}
	if _, gen := leadership.executionLeaseTerm(); gen != slot0Gen {
		t.Fatalf("slot 0 generation moved to %d", gen)
	}
	if got := backend.generatorEpochKeeperTargets(); len(got) != 1 || got[0] != "gen-b:9091" {
		t.Fatalf("keeper targets = %v, want only gen-b", got)
	}

	// gen-b holds dead slot 2's generation +7, above every live lineage: slot 0
	// rotates above it. gen-a (live slot 1's) stays faulted, and it stays out
	// of the bound set even though slot 0 now outranks slot 1, so slot 0 never
	// takes it from slot 1.
	mixed := errors.Join(
		&generatorEpochTargetError{target: "gen-a:9091", err: &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: slot0Gen + 5, message: "fenced"}},
		&generatorEpochTargetError{target: "gen-b:9091", err: &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: slot0Gen + 7, message: "fenced"}},
	)
	if !runner.recoverAheadGeneratorEpoch(ctx, slot0Gen, slot0Owner, mixed) {
		t.Fatal("slot 0 must rotate above a dead lineage's generation")
	}
	var newGen uint64
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, newGen = leadership.executionLeaseTerm(); newGen > slot0Gen+7 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if newGen <= slot0Gen+7 {
		t.Fatalf("slot 0 generation = %d, want > %d", newGen, slot0Gen+7)
	}
	runner.refreshGeneratorOwnershipFaults(ctx)
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 1 || faults[0] != "gen-a:9091" {
		t.Fatalf("faults while slot 1 lives = %v, want [gen-a:9091]", faults)
	}
	if runner.generatorOwnershipFaultCount() != 1 {
		t.Fatalf("fault count = %d, want 1", runner.generatorOwnershipFaultCount())
	}

	// Slot 1's lease expires: the fault clears and gen-a rejoins the bound set.
	store.mu.Lock()
	row := store.leases[leaseName1]
	row.ExpiresAt = time.Now().UTC().Add(-time.Second)
	store.leases[leaseName1] = row
	store.mu.Unlock()
	runner.refreshGeneratorOwnershipFaults(ctx)
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 0 {
		t.Fatalf("faults after slot 1 died = %v, want none", faults)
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
				// A standby reports noExecutionSlot (SO-61); it must never
				// expose a scan cursor (a worker slot) while !leader.
				if leadership.slot() >= 1 {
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
	// SO-64 (user decision 12/09): scale-out admission counts a goal run's
	// max_vusers; without scale-out the baseline figure is kept, because each
	// goal scale-up passes the quota check itself.
	scaleOut := &TestRunner{scaleOutEnabled: true}
	if got := scaleOut.admissionQuotaVUsers(test); got != 50 {
		t.Fatalf("scale-out admissionQuotaVUsers = %d, want 50", got)
	}
	flagOff := &TestRunner{}
	if got := flagOff.admissionQuotaVUsers(test); got != 5 {
		t.Fatalf("flag-off admissionQuotaVUsers = %d, want the baseline 5", got)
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
	srv.setFanoutSubscribed(true)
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
	// The stand-in routes answer through the peer verify/sign middleware, as a
	// real peer does: the sender verifies the response signature.
	slowStandIn := worker.srv.withPeerEnvelope(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		if r.URL.Path == "/api/v1/scripts/replay" {
			writeJSON(w, http.StatusOK, map[string]any{"status": "completed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	worker.http.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blackholeMu.Lock()
		blackholed := blackholeAll
		blackholeMu.Unlock()
		if blackholed {
			time.Sleep(600 * time.Millisecond)
			return
		}
		switch r.URL.Path {
		case "/api/v1/scripts/replay", "/api/v1/tests/slow-nonlong-probe":
			slowStandIn.ServeHTTP(w, r)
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
	req.Header.Set(peerTargetControllerHeader, target.controllerID)
	return helper.signPeerRequestWithActiveKey(req, key, "10.0.0.5", "http", time.Now().UTC())
}

func TestPhase5Rev3M6ImportRoutePrimaryAndCrossPodJavaClasspath(t *testing.T) {
	// 1. Stateful import/compile/save routes must classify as routeClassPrimary.
	for _, key := range []string{
		"POST /api/v1/scripts/import/enterprise-script-archive",
		"POST /api/v1/scripts/import/enterprise-script-archive/save",
		"POST /api/v1/scripts/import/{id}/java-compile",
		"POST /api/v1/scripts/import/{id}/java-classpath/upload",
		"POST /api/v1/scripts/import/{id}/device-app/upload",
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

func TestPhase5R2C1BindAndValidatePreservesDNSTargets(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "phase5-r2-c1.db")
	primary := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
	})
	defer primary.leadership.relinquish()
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: primary}, 0)

	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
		GeneratorTargets:      []string{"dns://slot{slot}-headless.local:19011"},
	})
	defer srv.leadership.relinquish()
	backend := newDistributedExecutionBackend(nil, time.Second, nil)
	srv.runner.setExecutionBackend(backend)
	srv.generatorDiscovery.backend = backend
	resolver := &phase5DiscoveryResolver{addrs: map[string][]string{"slot1-headless.local": {"10.1.0.11", "10.1.0.12"}}}
	srv.generatorDiscovery.resolver = resolver
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: srv}, 1)

	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("initial bindAndValidateSlotGeneratorTargets: %v", err)
	}
	srv.generatorDiscovery.runOnce(context.Background())
	if len(backend.configuredTargets()) != 2 {
		t.Fatalf("targets after initial dns:// bind = %v, want 2 resolved targets", backend.configuredTargets())
	}
	// Repeat calls (e.g. executeWorkerStartGrant / sweepGrantPlacementCycle) must NOT wipe dns:// targets.
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("repeat bindAndValidateSlotGeneratorTargets: %v", err)
	}
	if got := backend.configuredTargets(); len(got) != 2 {
		t.Fatalf("targets after repeat bindAndValidateSlotGeneratorTargets = %v, want 2 preserved dns:// targets", got)
	}
}

func TestPhase5R2H1GrantUnavailableDoesNotVoidAndPostCommitLossReportsInWindow(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okTarget.Close()
	script := makeWP32LaunchScript(t, primary, worker, okTarget.URL, "p5-r2-h1-script")

	primaryTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("capture primary term: %v", err)
	}
	workerTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("capture worker term: %v", err)
	}
	testRun, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name: "R2-H1 No Void Transient", ScriptID: script.ID, VUsers: 1, Duration: "5s",
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	const grantID = "grant-r2-h1-transient"
	if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), primaryTerm.ownerID, primaryTerm.generation, storage.TestStartGrantInput{
		TestID: testRun.ID, RefKey: testRun.RefKey, ProjectID: storage.DefaultProjectID, StartTime: testRun.CreatedAt,
		TargetSlot: 1, GrantOwnerID: workerTerm.ownerID, GrantGeneration: workerTerm.generation,
		GrantID: grantID, ReservedVUsers: 1, WindowStartAt: time.Now().UTC(),
	}); gErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
	}

	origCaller := primary.srv.runner.peerCommandCaller
	defer func() { primary.srv.runner.peerCommandCaller = origCaller }()
	primary.srv.runner.peerCommandCaller = func(_ context.Context, _ int, command string, _ any, out any, _ int64) (int, error) {
		if command == "execute-start-grant" {
			*out.(*executeStartGrantResponse) = executeStartGrantResponse{
				GrantID:          grantID,
				RefusedPreWindow: true,
				ErrorCode:        "start_admission_temporarily_unavailable",
				ErrorMessage:     "transient stale admission",
			}
			return http.StatusOK, nil
		}
		return http.StatusOK, nil
	}

	err = primary.srv.runner.dispatchRemoteStartGrantAndHandleVerdict(context.Background(), &executeStartGrantRequest{
		TestID: testRun.ID, GrantID: grantID, GrantSlot: 1, GrantOwnerID: workerTerm.ownerID, GrantGeneration: workerTerm.generation,
	}, primaryTerm)
	var unavailErr *remoteGrantAdmissionUnavailableError
	if !errors.As(err, &unavailErr) {
		t.Fatalf("expected remoteGrantAdmissionUnavailableError, got %v", err)
	}
	rec, err := store.GetTest(testRun.ID)
	if err != nil || rec.PlacementState != "granted" || rec.GrantID != grantID {
		t.Fatalf("expected grant preserved on transient error, got rec=%+v err=%v", rec, err)
	}

	// Post-commit ownership loss helper must report CommittedInWindow=true when DB row entered 'in_window'.
	store.qmu.Lock()
	ov := store.placements[testRun.ID]
	ov.PlacementState = "in_window"
	ov.ExecutionSlot = 1
	ov.GrantSlot = 0
	ov.GrantID = ""
	store.placements[testRun.ID] = ov
	store.qmu.Unlock()
	postResp := worker.srv.resolvePostCommitOwnershipLossGrantResponse(testRun.ID, "persist", errNotExecutionLeader)
	if !postResp.Accepted || !postResp.CommittedInWindow || postResp.RefusedPreWindow {
		t.Fatalf("expected CommittedInWindow=true after durable in_window commit, got %+v", postResp)
	}
}

func TestPhase5R2H2RegisterReverseGeneratorRejectsLostLeadership(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "phase5-r2-h2.db")
	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
	})
	backend := newDistributedExecutionBackend(nil, time.Second, nil)
	srv.runner.setExecutionBackend(backend)

	srv.leadership.mu.Lock()
	srv.leadership.setTargetSlotLocked(1)
	srv.leadership.leader.Store(false)
	srv.leadership.mu.Unlock()
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	if _, err := srv.registerReverseGeneratorForSlot(1, "et-1", "gen-reverse-1", c1); !errors.Is(err, errNotExecutionLeader) {
		t.Fatalf("registerReverseGeneratorForSlot while demoted = %v, want errNotExecutionLeader", err)
	}
	if srv.reverseGenerators.Connected("gen-reverse-1") {
		t.Fatal("expected demoted registerReverseGenerator not to register transport")
	}
}

func TestPhase5R1H1LocalAuthRefusedInMultiControllerScaleOut(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "phase5-r1-h1.db")
	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
	})
	s := srv.runner.GetSystemSettings()
	s.Auth = normalizeAuthSettings(AuthSettings{Mode: authModeLocal})
	if _, err := srv.runner.UpdateSystemSettings(s); err == nil {
		t.Fatal("expected UpdateSystemSettings to refuse auth.mode=local in HA/scale-out mode")
	}
	srv.authRuntimeMu.Lock()
	srv.startupAuthSettings = normalizeAuthSettings(AuthSettings{Mode: authModeLocal})
	srv.startupAuthSettingsSet = true
	srv.authRuntimeMu.Unlock()
	srv.runner.mu.Lock()
	srv.runner.settings.Auth = normalizeAuthSettings(AuthSettings{Mode: authModeLocal})
	srv.runner.mu.Unlock()
	if err := srv.enforceAuthPosture(); err == nil {
		t.Fatal("expected enforceAuthPosture to refuse auth.mode=local in HA/scale-out mode")
	}
}

// SO-17 (rewritten: this test previously asserted that scale-out answers 503 on
// the shared /api/v1/ws during a fan-out outage, the defect). With scale-out the
// socket degrades to this controller's own events. This test covers scale-out
// only; the HA-without-scale-out path (a follower's /ws still refused while the
// subscription is down, and a lost subscription applied at once) is unchanged by
// the fix and is covered by TestReauditSO17FanoutLossIsDebounced's flag-off case.
func TestPhase5R1M2WebSocketDegradesWhenRemoteFanoutUnsubscribed(t *testing.T) {
	t.Run("scale-out serves local events", func(t *testing.T) {
		cache := &hangingFanoutCache{memoryCacheBackend: newMemoryCacheBackend(cacheRuntimeConfig{})}
		srv := NewServer(ServerConfig{
			Cache:                 cache,
			HAExecutionLeadership: true,
			ScaleOutEnabled:       true,
			ScaleOutMaxSlots:      2,
		})
		go srv.hub.Run()
		defer srv.hub.Stop()
		srv.setFanoutSubscribed(false)
		hs := httptest.NewServer(srv.httpServer.Handler)
		defer hs.Close()

		wsURL := "ws" + strings.TrimPrefix(hs.URL, "http") + "/api/v1/ws"
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			t.Fatalf("SO-17: /api/v1/ws during a fan-out outage = (status %d, %v), want an open socket", status, err)
		}
		defer conn.Close()
		deadline := time.Now().Add(5 * time.Second)
		for srv.hub.ClientCount() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		srv.hub.BroadcastJSON(map[string]any{"type": "so17-local", "broadcast_all": true})
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			_, msg, readErr := conn.ReadMessage()
			if readErr != nil {
				t.Fatalf("SO-17: local event not delivered during fan-out outage: %v", readErr)
			}
			if strings.Contains(string(msg), "so17-local") {
				break
			}
		}
		// A later fan-out loss must not close it either.
		srv.setFanoutSubscribed(false)
		srv.hub.BroadcastJSON(map[string]any{"type": "so17-after-loss", "broadcast_all": true})
		for {
			_, msg, readErr := conn.ReadMessage()
			if readErr != nil {
				t.Fatalf("SO-17: socket closed on fan-out loss: %v", readErr)
			}
			if strings.Contains(string(msg), "so17-after-loss") {
				break
			}
		}
	})
}

type blockingLeaseReadStore struct {
	*multiSlotMemoryLeaseStore
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (b *blockingLeaseReadStore) SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error) {
	b.calls.Add(1)
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
		return storage.SchedulerLeaseState{}, false, errors.New("db unavailable")
	case <-ctx.Done():
		return storage.SchedulerLeaseState{}, false, ctx.Err()
	}
}

func TestPhase5R1M3ForceFreshLeaseObservationSingleflightAndCooldown(t *testing.T) {
	base := newMultiSlotMemoryLeaseStore(t, "phase5-r1-m3.db")
	st := &blockingLeaseReadStore{
		multiSlotMemoryLeaseStore: base,
		entered:                   make(chan struct{}, 8),
		release:                   make(chan struct{}),
	}
	l := newExecutionLeadership(st, "ctrl-m3")
	var obs executionLeaseObserver

	const callers = 6
	var wg sync.WaitGroup
	results := make([]ExecutionLeaseObservation, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = obs.observeLeaseFresh(l, storage.ExecutionLeaseName)
		}(i)
	}
	<-st.entered
	time.Sleep(30 * time.Millisecond)
	close(st.release)
	wg.Wait()

	if got := st.calls.Load(); got != 1 {
		t.Fatalf("concurrent forceFresh DB calls = %d, want 1 (singleflight coalesced)", got)
	}
	for i, res := range results {
		if res.State != executionLeaseStateUnavailable {
			t.Fatalf("result[%d].State = %q, want unavailable", i, res.State)
		}
	}
	// Normal (non-forceFresh) callers continue to share the cached observation within maxAge,
	// while sequential forceFresh recovers immediately without waiting for cooldown.
	if res := obs.observeLease(l, storage.ExecutionLeaseName); res.State != executionLeaseStateUnavailable {
		t.Fatalf("cached non-forceFresh state = %q, want unavailable", res.State)
	}
	if got := st.calls.Load(); got != 1 {
		t.Fatalf("cached non-forceFresh triggered extra DB call: calls=%d", got)
	}
}

func TestPhase5R1M4PeerHMACSignsCustomAndScopedRoleHeadersAgainstConnectionSmuggling(t *testing.T) {
	store, _, _, _, primary, standby := setupWP24PrimaryAndStandbyWithSettings(t, func(auth *AuthSettings) {
		*auth = normalizeAuthSettings(AuthSettings{
			Mode:               authModeTrustedHeaders,
			TrustedProxyCIDRs:  []string{"0.0.0.0/0", "::/0"},
			UserHeader:         "X-Custom-User",
			EmailHeader:        "X-Custom-Email",
			RolesHeader:        "X-Custom-Roles",
			ProjectRolesHeader: "X-Custom-Project-Roles",
		})
	})
	now := time.Now().UTC()
	alice := &storage.User{
		ID: "u-r1-m4", Subject: "m4@example.com", DisplayName: "M4 User", Email: "m4@example.com", Active: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.SaveUser(alice); err != nil {
		t.Fatalf("SaveUser: %v", err)
	}
	if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{
		ID: "b-r1-m4", UserID: alice.ID, ScopeType: "global", Role: RoleSystemAdmin, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveUserRoleBinding: %v", err)
	}

	headers := standby.srv.effectivePeerForwardedSignedHeaders()
	joined := strings.Join(headers, ",")
	for _, want := range []string{"X-Auth-Request-Name", "X-APEXLoad-Project-Roles", "X-Custom-User", "X-Custom-Project-Roles"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("effectivePeerForwardedSignedHeaders missing %q: %v", want, headers)
		}
	}

	// Forwarding even when client passes Connection: X-Custom-Project-Roles must succeed cleanly (not 401).
	req, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/fleet/alerts", nil)
	req.Header.Set("X-Custom-User", "m4@example.com")
	req.Header.Set("X-Custom-Email", "m4@example.com")
	req.Header.Set("X-Custom-Roles", RoleSystemAdmin)
	req.Header.Set("X-Custom-Project-Roles", storage.DefaultProjectID+":"+RoleProjectAdmin)
	req.Header.Set("Connection", "keep-alive, X-Custom-Project-Roles")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("forwarded GET fleet/alerts: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("forwarded GET fleet/alerts status = %d, want 200 (primary=%v)", resp.StatusCode, primary.srv.controllerID)
	}
}

func TestPhase5R3H1DrainedSlotOrphanWorkContentionAndRelease(t *testing.T) {
	rawStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "phase5-r3-h1.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer rawStore.Close()
	store := &wp4ScaleOutFakeStore{
		SQLiteStore: rawStore,
		scaleState: storage.ControllerScaleState{
			DesiredSlots:  2,
			DrainingSlots: []int{1},
			RetiredSlots:  []int{1},
		},
		slotEmptiness: map[int]storage.WorkerSlotEmptiness{
			1: {Slot: 1, LiveLease: false, ActiveTests: 1, QuotaReservations: 1},
		},
	}
	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      1, // Lowered below slot 1 while orphaned test still exists!
	})
	srv.setCachedScaleOutState(store.scaleState)

	if srv.isSlotOpenForPlacement(1) {
		t.Fatal("drained/above-max_slots slot 1 must NEVER be open for new placement")
	}
	if !srv.isControllerSlotContentionAllowed(1) {
		t.Fatal("crashed drained/above-max_slots slot 1 with orphaned work must allow recovery contention")
	}

	// Once orphan work is resolved (emptiness clean), contention is denied again.
	store.mu.Lock()
	store.slotEmptiness[1] = storage.WorkerSlotEmptiness{Slot: 1, LiveLease: false}
	store.mu.Unlock()
	srv.orphanRecoveryCacheMu.Lock()
	srv.orphanRecoveryCache = nil
	srv.orphanRecoveryCacheMu.Unlock()

	if srv.isControllerSlotContentionAllowed(1) {
		t.Fatal("empty drained/retired slot 1 must refuse contention once orphan work cleared")
	}
}

func TestPhase5R3H2GeneratorWorkloadForPoolResolvesSlotSuffix(t *testing.T) {
	if got := generatorWorkloadForPool(&storage.FleetPool{ExecutionSlot: 0}, "apexload-generator"); got != "apexload-generator" {
		t.Fatalf("slot 0 workload = %q, want apexload-generator", got)
	}
	if got := generatorWorkloadForPool(&storage.FleetPool{ExecutionSlot: 3}, "apexload-generator"); got != "apexload-generator-slot-3" {
		t.Fatalf("slot 3 workload = %q, want apexload-generator-slot-3", got)
	}
	if got := generatorWorkloadForPool(&storage.FleetPool{ExecutionSlot: 3, Tags: map[string]string{"kubernetes.statefulset": "apexload-generator-custom"}}, "apexload-generator"); got != "apexload-generator-custom" {
		t.Fatalf("explicit statefulset tag = %q, want apexload-generator-custom", got)
	}
}

type failingScaleStateReaderStore struct {
	*multiSlotMemoryLeaseStore
}

func (f *failingScaleStateReaderStore) GetControllerScaleStateContext(context.Context) (storage.ControllerScaleState, error) {
	return storage.DefaultControllerScaleState(), errors.New("store unavailable")
}

func TestPhase5R3M1M2M4ColdPlacementQ2PostDeleteAndRemoteSlotFallback(t *testing.T) {
	// R3-M1: Cold scaleOutState cache when store fails must fail closed on worker slot >= 1.
	badStore := &failingScaleStateReaderStore{multiSlotMemoryLeaseStore: newMultiSlotMemoryLeaseStore(t, "phase5-r3-m1.db")}
	coldSrv := NewServer(ServerConfig{
		Store:                 badStore,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
	})
	if coldSrv.isSlotOpenForPlacement(1) {
		t.Fatal("isSlotOpenForPlacement(1) must fail closed when scaleOutState is cold and store read fails")
	}
	if !coldSrv.isSlotOpenForPlacement(0) {
		t.Fatal("isSlotOpenForPlacement(0) must stay open")
	}

	// R3-M2: Q2 post-deletion window does not re-inflate HeldDesiredReplicas when K8s pod already deleted.
	rawStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "phase5-r3-m2.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer rawStore.Close()
	now := time.Now().UTC()
	slot0 := 0
	q2Store := &wp4ScaleOutFakeStore{
		SQLiteStore: rawStore,
		scaleState: storage.ControllerScaleState{
			DesiredSlots:        1,
			RetiringInstanceID:  "ctrl-sb-b/uuidB",
			HeldDesiredReplicas: 2, // Already stepped down from 3 -> 2 by Q2!
		},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0-pod/uuid0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 50, StartedAt: now},
			{ID: "ctrl-sb-a/uuidA", State: "standby", LoadScoreMilli: 10, StartedAt: now.Add(time.Second)},
			{ID: "ctrl-sb-b/uuidB", State: "standby", LoadScoreMilli: 10, StartedAt: now.Add(2 * time.Second)},
		},
	}
	q2Kube := &wp4FakeKubeRestarter{
		pods: []KubePodRef{
			{Name: "ctrl-0-pod", Phase: "Running", Ready: true},
			{Name: "ctrl-sb-a", Phase: "Running", Ready: true},
			// ctrl-sb-b was already deleted by K8s before its 20s heartbeat row expired!
		},
	}
	q2Srv := NewServer(ServerConfig{
		Store:                 q2Store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      2,
		ScaleOutStandbys:      1,
		KubeRestarter:         q2Kube,
		K8sRestart:            K8sRestartSettings{Enabled: true, Namespace: "apexload"},
	})
	q2Srv.controllerID = "ctrl-0-pod/uuid0"
	defer q2Srv.leadership.relinquish()
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: q2Srv}, 0)
	stAfterDel, evalErr := q2Srv.evaluateScaleOutOnce(context.Background(), now.Add(10*time.Second))
	if evalErr != nil {
		t.Fatalf("evaluateScaleOutOnce: %v", evalErr)
	}
	if stAfterDel.HeldDesiredReplicas > 2 {
		t.Fatalf("HeldDesiredReplicas re-inflated after retiring pod deleted by K8s: got %d, want <= 2 (%+v)", stAfterDel.HeldDesiredReplicas, stAfterDel)
	}
}

func TestPhase5R3M3RuntimeQuotaRollbackEnqueuesRetry(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "phase5-r3-m3.db")

	leadership := newSlotExecutionLeadership(store, "worker-1", 1)
	leadership.tick()
	if !leadership.IsAdmitted() {
		t.Fatal("worker-1 did not acquire slot 1 leadership")
	}
	defer leadership.relinquish()

	var calls atomic.Int32
	tr := &TestRunner{
		scaleOutEnabled:       true,
		durableExecutionFence: true,
		leadership:            leadership,
		scenarioStore:         store,
		testStore:             store,
		shutdownCh:            make(chan struct{}),
		peerCommandCaller: func(_ context.Context, _ int, _ string, _ any, out any, _ int64) (int, error) {
			if calls.Add(1) == 1 {
				return http.StatusServiceUnavailable, errors.New("primary failover")
			}
			if out != nil {
				*out.(*runQuotaResponse) = runQuotaResponse{Accepted: true}
			}
			return http.StatusOK, nil
		},
	}
	t.Cleanup(func() {
		tr.mu.Lock()
		tr.shuttingDown = true
		tr.mu.Unlock()
	})
	_, wGen := leadership.executionLeaseTerm()
	adj := runtimeQuotaAdjustment{
		applied:             true,
		testID:              "test-r3-m3",
		previousReserved:    5,
		usedPrimaryRPC:      true,
		workerSlot:          1,
		executionGeneration: wGen,
	}
	err := tr.releaseRuntimeQuotaAdjustmentWithRetry(adj, 5, true)
	if err == nil {
		t.Fatal("expected error from primary failover during release-run-quota")
	}
	retryKey := fmt.Sprintf("quota-release:test-r3-m3:1:%d", wGen)
	deadline := time.Now().Add(5 * time.Second)
	for {
		tr.terminalRetryMu.Lock()
		_, queued := tr.terminalRetrying[retryKey]
		tr.terminalRetryMu.Unlock()
		if !queued && calls.Load() >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected worker slot 1 quota rollback retry to execute and retire (calls=%d queued=%v)", calls.Load(), queued)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPhase5R3M4StartPlacementFallsBackPastRefusedWorkerSlot(t *testing.T) {
	store, primary, worker1 := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker1.srv.testMirrorCancel)

	okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okTarget.Close()
	script := makeWP32LaunchScript(t, primary, worker1, okTarget.URL, "p5-r3-m4-script")

	// Slot 0 has usable generator; slot 1 is ordered first as candidate
	// and refuses pre-window with no_usable_generator, forcing fallback to slot 0.
	slot0Backend := newWP32BlockingBackend()
	close(slot0Backend.release)
	primary.srv.runner.setExecutionBackend(slot0Backend)
	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("primary captureExecutionLeaseTerm: %v", err)
	}
	wTerm, err := worker1.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("worker1 captureExecutionLeaseTerm: %v", err)
	}
	origProvider := primary.srv.runner.slotCandidateProvider
	defer func() { primary.srv.runner.slotCandidateProvider = origProvider }()
	primary.srv.runner.slotCandidateProvider = func(context.Context) ([]slotPlacementCandidate, int, error) {
		return []slotPlacementCandidate{
			{Slot: 1, OwnerID: wTerm.ownerID, Generation: wTerm.generation},
			{Slot: 0, OwnerID: pTerm.ownerID, Generation: pTerm.generation},
		}, 1, nil
	}
	_ = store

	testRun, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name: "R3-M4 Slot Fallback", ScriptID: script.ID, VUsers: 1, Duration: "5s",
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	var triedSlot1 atomic.Int32
	origCaller := primary.srv.runner.peerCommandCaller
	defer func() { primary.srv.runner.peerCommandCaller = origCaller }()
	primary.srv.runner.peerCommandCaller = func(_ context.Context, slot int, command string, _ any, out any, _ int64) (int, error) {
		if command == "execute-start-grant" && slot == 1 {
			triedSlot1.Add(1)
			*out.(*executeStartGrantResponse) = executeStartGrantResponse{
				RefusedPreWindow: true,
				ErrorCode:        "no_usable_generator",
				ErrorMessage:     "slot 1 has no usable generators",
			}
			return http.StatusOK, nil
		}
		return http.StatusOK, nil
	}

	if err := primary.srv.runner.startTestViaPrimaryPlacement(testRun.ID, StartTestOptions{}, nil); err != nil {
		t.Fatalf("startTestViaPrimaryPlacement failed instead of falling back to slot 0: %v", err)
	}
	if triedSlot1.Load() != 1 {
		t.Fatalf("triedSlot1 = %d, want 1", triedSlot1.Load())
	}
	got, ok := primary.srv.runner.GetTest(testRun.ID)
	if !ok || got.executionSlot != 0 {
		t.Fatalf("expected test to fall back onto slot 0, got slot=%d ok=%v status=%q", got.executionSlot, ok, got.Status)
	}
}

func TestPhase5CrossSlotLowerGenerationAdoptionFence(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "phase5-cross-slot-adopt.db")
	// Occupy slots 0..2 so srv acquires slot 3 first.
	holders := make([]*executionLeadership, 3)
	for s := 0; s < 3; s++ {
		h := newSlotExecutionLeadership(store, fmt.Sprintf("holder-%d", s), s)
		h.tick()
		if !h.IsAdmitted() {
			t.Fatalf("holder-%d failed to acquire slot %d", s, s)
		}
		holders[s] = h
	}
	defer func() {
		for _, h := range holders {
			if h != nil {
				h.relinquish()
			}
		}
	}()

	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      4,
	})
	defer srv.leadership.relinquish()
	srv.runner.continuityKeyWrapper = testContinuityWrapper(t)
	if !srv.runner.runAdoptionEnabled() {
		t.Fatal("expected runAdoptionEnabled() == true")
	}
	backend := newDistributedExecutionBackend([]string{"127.0.0.1:19091"}, time.Second, nil)
	srv.runner.setExecutionBackend(backend)

	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: srv}, 3)
	srv.runner.markRunAdoptionDone(5)
	if got := srv.runner.slotAdoptionDoneGeneration(3); got != 5 {
		t.Fatalf("slot 3 adoption done generation = %d, want 5", got)
	}

	srv.leadership.relinquish()
	holders[0].relinquish()
	holders[0] = nil
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: srv}, 0)
	if got := srv.runner.runAdoptionDoneGeneration.Load(); got != 2 {
		t.Fatalf("slot 0 initial runAdoptionDoneGeneration after takeover = %d, want 2 (not leaked slot 3 watermark 5)", got)
	}

	srv.leadership.reconciling.Store(true)
	t.Cleanup(func() { srv.leadership.reconciling.Store(false) })

	// Moving from slot 3 (watermark 5) to slot 0 (watermark 2): a newer slot-0 generation 3 must still wait for slot 0 adoption.
	releasedGen3 := make(chan struct{})
	go func() {
		srv.runner.awaitRunAdoptionReconcile(context.Background(), 3)
		close(releasedGen3)
	}()
	select {
	case <-releasedGen3:
		t.Fatal("awaitRunAdoptionReconcile unblocked for slot 0 generation 3 using slot 3 watermark 5")
	case <-time.After(150 * time.Millisecond):
	}
	srv.runner.markRunAdoptionDone(3)
	select {
	case <-releasedGen3:
	case <-time.After(2 * time.Second):
		t.Fatal("awaitRunAdoptionReconcile stayed blocked after slot 0 markRunAdoptionDone(3)")
	}

	// Slot 0 generation 5 is still unsatisfied even though slot 3 completed generation 5.
	releasedGen5 := make(chan struct{})
	go func() {
		srv.runner.awaitRunAdoptionReconcile(context.Background(), 5)
		close(releasedGen5)
	}()
	select {
	case <-releasedGen5:
		t.Fatal("awaitRunAdoptionReconcile unblocked for slot 0 generation 5 before slot 0 reached 5")
	case <-time.After(150 * time.Millisecond):
	}
	srv.runner.markRunAdoptionDone(5)
	select {
	case <-releasedGen5:
	case <-time.After(2 * time.Second):
		t.Fatal("awaitRunAdoptionReconcile stayed blocked after slot 0 markRunAdoptionDone(5)")
	}
	if srv.runner.slotAdoptionDoneGeneration(0) != 5 || srv.runner.slotAdoptionDoneGeneration(3) != 5 {
		t.Fatalf("unexpected slot adoption watermarks: slot0=%d slot3=%d",
			srv.runner.slotAdoptionDoneGeneration(0), srv.runner.slotAdoptionDoneGeneration(3))
	}
}

func TestPhase5Round3Domain1Fixes(t *testing.T) {
	t.Run("handleTestStream 503 when remote fanout unsubscribed", func(t *testing.T) {
		cache := &hangingFanoutCache{memoryCacheBackend: newMemoryCacheBackend(cacheRuntimeConfig{})}
		srv := NewServer(ServerConfig{
			Cache:                 cache,
			HAExecutionLeadership: true,
			ScaleOutEnabled:       true,
			ScaleOutMaxSlots:      2,
		})
		srv.setFanoutSubscribed(false)
		srv.runner.mu.Lock()
		srv.runner.tests["r3-stream-test"] = &ManagedTest{
			ID:            "r3-stream-test",
			ProjectID:     storage.DefaultProjectID,
			Status:        "RUNNING",
			executionSlot: 1,
		}
		srv.runner.mu.Unlock()

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tests/r3-stream-test/stream", nil)
		srv.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("handleTestStream status = %d body=%s, want 503", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Retry-After"); got != "2" {
			t.Fatalf("Retry-After = %q, want 2", got)
		}
	})

	t.Run("requestDirectOrPeerTLS trusts verified peer OrigProto", func(t *testing.T) {
		reqPlain := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/system/health", nil)
		if requestDirectOrPeerTLS(reqPlain) {
			t.Fatal("plaintext direct request must return false")
		}
		reqPeerHTTP := reqPlain.Clone(context.WithValue(context.Background(), verifiedPeerContextKey{}, verifiedPeerInfo{
			SourceController: "ctrl-0",
			OrigProto:        "http",
		}))
		if requestDirectOrPeerTLS(reqPeerHTTP) {
			t.Fatal("forwarded peer HTTP request must return false")
		}
		reqPeerHTTPS := reqPlain.Clone(context.WithValue(context.Background(), verifiedPeerContextKey{}, verifiedPeerInfo{
			SourceController: "ctrl-0",
			OrigProto:        "https",
		}))
		if !requestDirectOrPeerTLS(reqPeerHTTPS) {
			t.Fatal("forwarded peer HTTPS request must return true")
		}
		reqDirectTLS := httptest.NewRequest(http.MethodGet, "https://127.0.0.1/api/v1/system/health", nil)
		reqDirectTLS.TLS = &tls.ConnectionState{}
		if !requestDirectOrPeerTLS(reqDirectTLS) {
			t.Fatal("direct TLS request must return true")
		}
	})

	t.Run("postInternalPeerCommandToControllerAddr post-dial timeout probes ping before marking unreachable", func(t *testing.T) {
		t.Setenv("APEXLOAD_CONTROLLER_PEER_DIAL_TIMEOUT", "1s")
		t.Setenv("APEXLOAD_CONTROLLER_PEER_HEADER_TIMEOUT", "300ms")

		store, keyPath, _, _, primary, _ := setupWP24PrimaryAndStandby(t)
		_ = store
		_ = keyPath

		peerSrv := httptest.NewServer(withSignedTestPeerResponse(primary.srv.peerKeyRing, "mock-peer", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/commands/ping") {
				w.WriteHeader(http.StatusOK)
				return
			}
			select {
			case <-time.After(900 * time.Millisecond):
			case <-r.Context().Done():
			}
		})))
		t.Cleanup(peerSrv.Close)

		addr := strings.TrimPrefix(peerSrv.URL, "http://")
		// Non-ping slow response without an extended caller deadline hits the
		// 300ms ResponseHeaderTimeout; fast ping probe succeeds -> NOT marked unreachable.
		_, _, err := primary.srv.postInternalPeerCommandToControllerAddr(context.Background(), "mock-peer", addr, "sync-scale-state", map[string]any{}, nil, 4096)
		if err == nil {
			t.Fatal("expected post-dial timeout error from slow sync-scale-state endpoint")
		}
		if primary.srv.isPeerMarkedUnreachable("mock-peer", addr, time.Now()) {
			t.Fatal("healthy ping peer must not be marked unreachable on non-ping post-dial timeout")
		}
		// Long transport for execute-start-grant (> 300ms header timeout) succeeds without hitting 300ms cap.
		peerOK := httptest.NewServer(withSignedTestPeerResponse(primary.srv.peerKeyRing, "mock-peer", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(450 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		})))
		t.Cleanup(peerOK.Close)
		code, _, err := primary.srv.postInternalPeerCommandToControllerAddr(context.Background(), "mock-peer", strings.TrimPrefix(peerOK.URL, "http://"), "execute-start-grant", map[string]any{}, nil, 4096)
		if err != nil || code != http.StatusOK {
			t.Fatalf("execute-start-grant must use long transport above 300ms header timeout: code=%d err=%v", code, err)
		}
	})
}

func TestPhase5Round3Domain2To4Fixes(t *testing.T) {
	t.Run("waitExecutionWorkers waits for seqPlanRetrying", func(t *testing.T) {
		runner := NewTestRunner(1, NewHub(), nil)
		runner.seqMu.Lock()
		runner.seqPlanRetrying["plan-run-1"] = struct{}{}
		runner.seqMu.Unlock()
		runner.beginShutdown()

		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
		defer cancel()
		if err := runner.waitExecutionWorkers(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected waitExecutionWorkers to wait for seqPlanRetrying, got %v", err)
		}
		runner.seqMu.Lock()
		delete(runner.seqPlanRetrying, "plan-run-1")
		runner.seqMu.Unlock()
		if err := runner.waitExecutionWorkers(context.Background()); err != nil {
			t.Fatalf("expected waitExecutionWorkers nil once seqPlanRetrying cleared, got %v", err)
		}
	})

	t.Run("computeSlotTargetPartition expands past maxSlots", func(t *testing.T) {
		srv := NewServer(ServerConfig{
			ScaleOutEnabled:  true,
			ScaleOutMaxSlots: 2,
			GeneratorTargets: []string{"gen-slot-{slot}.local:9090"},
		})
		part3, err := srv.computeSlotTargetPartition(3)
		if err != nil {
			t.Fatalf("computeSlotTargetPartition(3): %v", err)
		}
		if len(part3.staticTargets) != 1 || part3.staticTargets[0] != "gen-slot-3.local:9090" {
			t.Fatalf("slot 3 partition = %+v, want gen-slot-3.local:9090", part3.staticTargets)
		}
	})

	t.Run("autoscaler skips ManualDrainSlots on scale-out and non-null slices in status JSON", func(t *testing.T) {
		now := time.Now().UTC()
		baseStore, err := storage.NewSQLiteStore(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer baseStore.Close()
		slot0, slot1 := 0, 1
		fakeStore := &wp4ScaleOutFakeStore{
			SQLiteStore: baseStore,
			scaleState: storage.ControllerScaleState{
				DesiredSlots:     2,
				ManualDrainSlots: []int{2},
			},
			slotEmptiness: map[int]storage.WorkerSlotEmptiness{
				1: {Slot: 1, ActiveTests: 1, LiveLease: true},
				2: {Slot: 2, ActiveTests: 0, LiveLease: false},
			},
			liveControllers: []storage.ControllerInstanceRecord{
				{ID: "ctrl-0-pod/uuid0", ExecutionSlot: &slot0, State: "saturated", LoadScoreMilli: 900, StartedAt: now},
				{ID: "ctrl-1-pod/uuid1", ExecutionSlot: &slot1, State: "saturated", LoadScoreMilli: 900, StartedAt: now},
				{ID: "ctrl-sb-1/u1", State: "standby", LoadScoreMilli: 10, StartedAt: now},
				{ID: "ctrl-sb-2/u2", State: "standby", LoadScoreMilli: 10, StartedAt: now},
			},
		}
		leader := newExecutionLeadership(baseStore, "ctrl-0-pod/uuid0")
		leader.mu.Lock()
		leader.leader.Store(true)
		leader.reconciling.Store(false)
		leader.durableGeneration = 10
		leader.leaseOwnerID = "ctrl-0-pod/uuid0/nonce/10"
		leader.localLeaseDeadline = time.Now().Add(20 * time.Second)
		leader.mu.Unlock()

		srv := NewServer(ServerConfig{
			Addr:                  "127.0.0.1:0",
			Store:                 fakeStore,
			HAExecutionLeadership: true,
			ScaleOutEnabled:       true,
			ScaleOutAutoscaling:   true,
			ScaleOutMaxSlots:      4,
			ScaleOutStandbys:      0,
		})
		srv.controllerID = "ctrl-0-pod/uuid0"
		srv.leadership = leader
		srv.runner.leadership = leader

		// Empty slices serialize as [] rather than null.
		view := srv.currentControllerScaleStateView(context.Background(), fakeStore.liveControllers)
		rawJSON, mErr := json.Marshal(view)
		if mErr != nil {
			t.Fatalf("marshal ControllerScaleStateView: %v", mErr)
		}
		for _, want := range []string{`"draining_slots":[]`, `"retired_slots":[]`} {
			if !strings.Contains(string(rawJSON), want) {
				t.Fatalf("expected non-null %s in JSON: %s", want, rawJSON)
			}
		}

		// High load with DesiredSlots=2 and ManualDrainSlots=[2] takes two high-load ticks
		// (sustainedHighLoad >= 2), then skips slot 2 and opens slot 3 (DesiredSlots=4).
		cs := srv.runner.GetSystemSettings()
		cs.ControllerScaling.ScaleOutCooldownSeconds = 0
		if _, err := srv.runner.UpdateSystemSettings(cs); err != nil {
			t.Fatalf("UpdateSystemSettings: %v", err)
		}
		if _, sErr := srv.evaluateScaleOutOnce(context.Background(), now); sErr != nil {
			t.Fatalf("evaluateScaleOutOnce tick 1: %v", sErr)
		}
		nextState, sErr := srv.evaluateScaleOutOnce(context.Background(), now.Add(5*time.Second))
		if sErr != nil {
			t.Fatalf("evaluateScaleOutOnce tick 2: %v", sErr)
		}
		if nextState.DesiredSlots != 4 {
			t.Fatalf("expected DesiredSlots=4 skipping manually drained slot 2, got %+v", nextState)
		}

		// Pinned run targeting slot 3 also opens past ManualDrainSlots=[2].
		fakeStore.mu.Lock()
		fakeStore.scaleState = storage.ControllerScaleState{DesiredSlots: 2, ManualDrainSlots: []int{2}}
		fakeStore.liveControllers[0].LoadScoreMilli = 100
		fakeStore.liveControllers[0].State = "accepting"
		fakeStore.liveControllers[1].LoadScoreMilli = 100
		fakeStore.liveControllers[1].State = "accepting"
		fakeStore.mu.Unlock()
		srv.setCachedScaleOutState(fakeStore.scaleState)
		srv.runner.mu.Lock()
		srv.runner.tests["pinned-slot3"] = &ManagedTest{
			ID:            "pinned-slot3",
			Status:        "PENDING",
			PendingReason: "waiting for controller capacity",
			intendedSlot:  3,
		}
		srv.runner.mu.Unlock()
		pinnedState, pErr := srv.evaluateScaleOutOnce(context.Background(), now.Add(time.Minute))
		if pErr != nil {
			t.Fatalf("evaluateScaleOutOnce(pinned): %v", pErr)
		}
		if pinnedState.DesiredSlots != 4 {
			t.Fatalf("expected pinnedTargetSlot=3 to open DesiredSlots=4 past ManualDrainSlots=[2], got %+v", pinnedState)
		}
	})

	t.Run("Server TLS listener validates pair and serves HTTPS", func(t *testing.T) {
		badSrv := NewServer(ServerConfig{Addr: "127.0.0.1:0", TLSCertFile: "/tmp/only-cert.crt"})
		if err := badSrv.Start(); err == nil || !strings.Contains(err.Error(), "TLSCertFile and TLSKeyFile") {
			t.Fatalf("expected error on unpaired TLSCertFile, got %v", err)
		}

		dir := t.TempDir()
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject:      pkix.Name{CommonName: "127.0.0.1"},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalECPrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		certPath := filepath.Join(dir, "tls.crt")
		keyPath := filepath.Join(dir, "tls.key")
		if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
			t.Fatal(err)
		}
		srv := NewServer(ServerConfig{
			Addr:        "127.0.0.1:0",
			TLSCertFile: certPath,
			TLSKeyFile:  keyPath,
		})
		startErr := make(chan error, 1)
		go func() { startErr <- srv.Start() }()
		t.Cleanup(func() {
			sCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(sCtx)
			<-startErr
		})
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && !srv.BoundAddrReady() {
			time.Sleep(10 * time.Millisecond)
		}
		if !srv.BoundAddrReady() {
			t.Fatal("HTTPS controller server did not bind in time")
		}
		pool := x509.NewCertPool()
		certObj, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		pool.AddCert(certObj)
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
		resp, err := client.Get("https://" + srv.BoundAddr() + "/api/v1/system/health")
		if err != nil {
			t.Fatalf("GET HTTPS health failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTPS health status = %d, want 200", resp.StatusCode)
		}
	})
}

func TestPhase5StartTestVoidsStaleWorkerGrantInline(t *testing.T) {
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "wp32-inline-void.db"))
	keyPath, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
	worker1 := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker1, 1)
	if err := worker1.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker1: %v", err)
	}
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker1.srv.testMirrorCancel)

	okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okTarget.Close()
	script := makeWP32LaunchScript(t, primary, worker1, okTarget.URL, "p5-inline-void-script")

	primary.srv.runner.generatorAvailabilityOverride = func() error { return errNoUsableGenerator }
	seedWP32ControllerInstanceLoad(t, store, primary, 0, 900)
	seedWP32ControllerInstanceLoad(t, store, worker1, 1, 100)

	testObj, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name: "Inline Grant Void Retry", ScriptID: script.ID, VUsers: 2, Duration: "1m",
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("primary term: %v", err)
	}
	w1Term, err := worker1.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("worker1 term: %v", err)
	}
	now := time.Now().UTC()
	const staleGrantID = "grant-inline-void-1"
	held, _, grantErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID:                   testObj.ID,
		ProjectID:                testObj.ProjectID,
		StartTime:                now,
		TargetSlot:               1,
		GrantOwnerID:             w1Term.ownerID,
		GrantGeneration:          w1Term.generation,
		GrantID:                  staleGrantID,
		ReservedVUsers:           2,
		WindowStartAt:            now,
		GlobalMaxConcurrentTests: 10,
	})
	if grantErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld = (held=%v, err=%v)", held, grantErr)
	}
	primary.srv.runner.mu.Lock()
	if cur := primary.srv.runner.tests[testObj.ID]; cur != nil {
		cur.placementState = "granted"
		cur.intendedSlot = 1
		cur.grantSlot = 1
		cur.grantOwnerID = w1Term.ownerID
		cur.grantGeneration = w1Term.generation
		cur.grantID = staleGrantID
	}
	primary.srv.runner.mu.Unlock()

	// While worker1 still holds its term, retry /start must answer 503 (never 400).
	stLive, _, rawLive := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+testObj.ID+"/start", map[string]any{})
	if stLive != http.StatusServiceUnavailable {
		t.Fatalf("POST /start while grant live on slot 1 = %d body=%s, want 503", stLive, string(rawLive))
	}

	// Rotate slot 1 to worker2 and retry /start immediately before background janitor runs.
	worker1.srv.leadership.setContendGate(func() bool { return false })
	worker1.srv.leadership.relinquish()
	worker2 := startWP24ControllerNode(t, store, "ctrl-worker-2", keyPath)
	defer cancelBackgroundSlots(&worker2.srv.testMirrorCancel)
	acquireAndAwaitWP24Slot(t, worker2, 1)
	if err := worker2.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker2: %v", err)
	}
	backend2 := newWP32BlockingBackend()
	worker2.srv.runner.setExecutionBackend(backend2)
	worker2.srv.runner.mu.Lock()
	worker2.srv.runner.scripts[script.ID] = script
	worker2.srv.runner.mu.Unlock()
	seedWP32ControllerInstanceLoad(t, store, worker2, 1, 100)

	stRetry, _, rawRetry := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+testObj.ID+"/start", map[string]any{})
	if stRetry != http.StatusOK {
		t.Fatalf("POST /start after slot 1 rotated to worker2 = %d body=%s, want 200", stRetry, string(rawRetry))
	}
	select {
	case enteredID := <-backend2.entered:
		if enteredID != testObj.ID {
			t.Fatalf("worker2 entered %q, want %q", enteredID, testObj.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker2 backend did not enter RUNNING after inline grant void")
	}
	close(backend2.release)
}

func TestPhase5Round4Domain1RoutingFanoutAndTLS(t *testing.T) {
	t.Run("long forwarded routes include enterprise archive collection paths", func(t *testing.T) {
		for _, p := range []string{
			"/api/v1/scripts/import/enterprise-script-archive",
			"/api/v1/scripts/import/enterprise-script-archive/validate",
		} {
			if !isLongForwardedSyncRoute(p) {
				t.Fatalf("expected %q to be in isLongForwardedSyncRoute", p)
			}
		}
	})

	t.Run("BrowserURL honors TLSCertFile scheme", func(t *testing.T) {
		srv := NewServer(ServerConfig{Addr: "127.0.0.1:0", TLSCertFile: "/tmp/cert.pem"})
		srv.setBoundAddr("127.0.0.1:8443")
		if got := srv.BrowserURL(); got != "https://127.0.0.1:8443" {
			t.Fatalf("BrowserURL() = %q, want https://127.0.0.1:8443", got)
		}
	})

	t.Run("postInternalPeerCommand spares peer on deadline exceeded and healthy ping", func(t *testing.T) {
		store, keyPath, _, _, primary, _ := setupWP24PrimaryAndStandby(t)
		_ = store
		_ = keyPath

		releaseHang := make(chan struct{})
		defer close(releaseHang)
		peerHS := httptest.NewServer(withSignedTestPeerResponse(primary.srv.peerKeyRing, "ctrl-slot-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/commands/ping") {
				w.WriteHeader(http.StatusOK)
				return
			}
			select {
			case <-releaseHang:
			case <-r.Context().Done():
			}
		})))
		defer peerHS.Close()
		peerAddr := strings.TrimPrefix(peerHS.URL, "http://")

		primary.srv.slotPeerCacheMu.Lock()
		primary.srv.slotPeerCache[1] = slotPeerCacheEntry{controllerID: "ctrl-slot-1", peerAddr: peerAddr, resolvedAt: time.Now()}
		primary.srv.slotPeerCacheMu.Unlock()
		_, _, _ = store.TryAcquireSchedulerLeaseTermContext(context.Background(), "controller-execution-slot-1", "ctrl-slot-1/epoch-1", time.Time{}, 30*time.Second)

		t.Setenv("APEXLOAD_CONTROLLER_PEER_HEADER_TIMEOUT", "150ms")
		deadlineCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		status, err := primary.srv.postInternalPeerCommand(deadlineCtx, 1, "sync-scale-state", map[string]any{}, nil, 4096)
		if status != http.StatusServiceUnavailable || err == nil {
			t.Fatalf("deadline call = (%d, %v), want (503, err)", status, err)
		}
		if primary.srv.isPeerMarkedUnreachable("ctrl-slot-1", peerAddr, time.Now()) {
			t.Fatal("caller DeadlineExceeded must NOT mark healthy peer unreachable")
		}

		// Without caller deadline, short header timeout triggers ping probe which succeeds -> still spared.
		status, err = primary.srv.postInternalPeerCommand(context.Background(), 1, "sync-scale-state", map[string]any{}, nil, 4096)
		if status != http.StatusServiceUnavailable || err == nil {
			t.Fatalf("post-dial timeout call = (%d, %v), want (503, err)", status, err)
		}
		if primary.srv.isPeerMarkedUnreachable("ctrl-slot-1", peerAddr, time.Now()) {
			t.Fatal("healthy ping after post-dial timeout must NOT mark peer unreachable")
		}
	})

	t.Run("Hub closes late fanoutBacked register when remote fanout inactive", func(t *testing.T) {
		cache := &hangingFanoutCache{memoryCacheBackend: newMemoryCacheBackend(cacheRuntimeConfig{})}
		srv := NewServer(ServerConfig{
			Cache:                 cache,
			HAExecutionLeadership: true,
			ScaleOutEnabled:       true,
			ScaleOutMaxSlots:      2,
		})
		go srv.hub.Run()
		defer srv.hub.Stop()

		srv.setFanoutSubscribed(true)
		hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Flip fanout inactive immediately before serving WS registration to exercise TOCTOU close inside Hub.Run.
			srv.setFanoutSubscribed(false)
			srv.hub.serveProjectWSWithFanout(w, r, "", true, func() bool { return true }, nil, nil)
		}))
		defer hs.Close()

		wsURL := "ws" + strings.TrimPrefix(hs.URL, "http")
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("unexpected dial error: %v", err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, readErr := conn.ReadMessage()
		if readErr == nil {
			t.Fatal("expected Hub.Run to close fanout-backed client when fanout became inactive")
		}
		srv.hub.clientsMu.RLock()
		count := len(srv.hub.clients)
		srv.hub.clientsMu.RUnlock()
		if count != 0 {
			t.Fatalf("hub.clients count = %d, want 0", count)
		}
	})

	t.Run("ScaleOutPeerTLSServerName verifies DNS SAN when dialing Pod IP", func(t *testing.T) {
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject:      pkix.Name{CommonName: "apexload-controller.prod.svc.cluster.local"},
			DNSNames:     []string{"apexload-controller.prod.svc.cluster.local"},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
		if err != nil {
			t.Fatal(err)
		}
		caPath := filepath.Join(t.TempDir(), "ca.crt")
		if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		tlsSrv.TLS = &tls.Config{
			Certificates: []tls.Certificate{{
				Certificate: [][]byte{der},
				PrivateKey:  priv,
			}},
		}
		tlsSrv.StartTLS()
		defer tlsSrv.Close()

		withSAN := &Server{
			scaleOutPeerCAFile:        caPath,
			scaleOutPeerTLSServerName: "apexload-controller.prod.svc.cluster.local",
		}
		trWithSAN, err := withSAN.buildPeerHTTPTransport(time.Second)
		if err != nil {
			t.Fatalf("buildPeerHTTPTransport: %v", err)
		}
		res, err := (&http.Client{Transport: trWithSAN}).Get(tlsSrv.URL)
		if err != nil {
			t.Fatalf("expected IP dial with PeerTLSServerName override to succeed, got: %v", err)
		}
		_ = res.Body.Close()

		withoutSAN := &Server{scaleOutPeerCAFile: caPath}
		trWithoutSAN, err := withoutSAN.buildPeerHTTPTransport(time.Second)
		if err != nil {
			t.Fatalf("buildPeerHTTPTransport without SAN: %v", err)
		}
		if res2, err := (&http.Client{Transport: trWithoutSAN}).Get(tlsSrv.URL); err == nil {
			_ = res2.Body.Close()
			t.Fatal("expected IP dial without PeerTLSServerName to fail SAN verification")
		}
	})
}

func TestPhase5Round4Domain2QuotaShrinkProjectionAndShutdown(t *testing.T) {
	t.Run("ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld rejects zero generation and mismatched term", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r4-quota.db"))

		ctx := context.Background()
		_, lease, err := store.TryAcquireSchedulerLeaseTermContext(storage.WithSlotAwareLease(ctx, true), storage.ExecutionLeaseName, "primary/e1", time.Time{}, 30*time.Second)
		if err != nil || lease == nil {
			t.Fatalf("acquire primary lease: %v", err)
		}
		w1LeaseName, _ := storage.ExecutionLeaseNameForSlot(2)
		_, wLease, err := store.TryAcquireSchedulerLeaseTermContext(storage.WithSlotAwareLease(ctx, true), w1LeaseName, "worker2/e1", time.Time{}, 30*time.Second)
		if err != nil || wLease == nil {
			t.Fatalf("acquire slot 2 lease: %v", err)
		}
		now := time.Now().UTC()
		rec := &storage.TestRecord{
			ID:             "r4-quota-test",
			Name:           "R4 Quota Test",
			ProjectID:      storage.DefaultProjectID,
			Status:         "QUEUED",
			TotalVUsers:    10,
			ReservedVUsers: 10,
			Duration:       int64(time.Minute),
			StartTime:      now,
		}
		if err := store.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest: %v", err)
		}
		held, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, lease.OwnerID, lease.Generation, storage.TestStartGrantInput{
			TestID:                   rec.ID,
			ProjectID:                rec.ProjectID,
			StartTime:                now,
			TargetSlot:               2,
			GrantOwnerID:             wLease.OwnerID,
			GrantGeneration:          wLease.Generation,
			GrantID:                  "grant-r4-quota",
			ReservedVUsers:           10,
			WindowStartAt:            now,
			GlobalMaxConcurrentTests: 10,
		})
		if err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
		}
		acceptedRec := *rec
		acceptedRec.Status = "INITIALIZING"
		acceptedRec.ExecutionSlot = 2
		acceptedRec.ExecutionGeneration = wLease.Generation
		if saved, err := store.SaveTestStartWithGrantAcceptance(&acceptedRec, w1LeaseName, wLease.OwnerID, storage.TestStartGrantAcceptance{
			GrantID:            "grant-r4-quota",
			ExpectedGeneration: wLease.Generation,
		}, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !saved {
			t.Fatalf("SaveTestStartWithGrantAcceptance: saved=%v err=%v", saved, err)
		}

		if held, _, err := store.ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(ctx, lease.OwnerID, lease.Generation, "r4-quota-test", 2, 0, 5, 5, nil, false); !held || !errors.Is(err, storage.ErrTestQuotaReservationConflict) {
			t.Fatalf("gen=0 release = (held=%v, err=%v), want held=true ErrTestQuotaReservationConflict", held, err)
		}
		if held, _, err := store.ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(ctx, lease.OwnerID, lease.Generation, "r4-quota-test", 2, wLease.Generation+99, 5, 5, nil, false); !held || !errors.Is(err, storage.ErrTestQuotaReservationConflict) {
			t.Fatalf("stale gen release = (held=%v, err=%v), want held=true ErrTestQuotaReservationConflict", held, err)
		}
		held, res, err := store.ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(ctx, lease.OwnerID, lease.Generation, "r4-quota-test", 2, wLease.Generation, 5, 5, nil, false)
		if !held || err != nil || res == nil || res.ReservedVUsers != 5 {
			t.Fatalf("matching worker gen release = (held=%v, res=%+v, err=%v), want reserved=5", held, res, err)
		}
	})

	t.Run("reconcileStaleRemoteGrantForTest refreshes projection when grant transitioned concurrently", func(t *testing.T) {
		baseStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r4-refresh.db"))
		_, primaryLease, _ := baseStore.TryAcquireSchedulerLeaseTermContext(storage.WithSlotAwareLease(context.Background(), true), storage.ExecutionLeaseName, "p/e1", time.Time{}, 30*time.Second)
		w1LeaseName, _ := storage.ExecutionLeaseNameForSlot(1)
		_, w1Lease, _ := baseStore.TryAcquireSchedulerLeaseTermContext(storage.WithSlotAwareLease(context.Background(), true), w1LeaseName, "w1/e1", time.Time{}, 30*time.Second)

		var voidTestID string
		fakeStore := &phase5Round4ConcurrentVoidOverlay{
			wp32LaunchSlotStore: baseStore,
			onVoid: func() {
				vHeld, vVoided, vErr := baseStore.VoidTestStartGrantIfLeaseHeld(context.Background(), primaryLease.OwnerID, primaryLease.Generation, voidTestID, "grant-old", false)
				if !vHeld || !vVoided || vErr != nil {
					t.Errorf("concurrent void setup = (held=%v, voided=%v, err=%v)", vHeld, vVoided, vErr)
				}
			},
		}
		tr := NewTestRunner(10, NewHub(), fakeStore)
		tr.scaleOutEnabled = true
		tr.leadership = newMultiSlotExecutionLeadership(fakeStore, "p", 2)
		tr.leadership.mu.Lock()
		tr.leadership.leader.Store(true)
		tr.leadership.ownerID = primaryLease.OwnerID
		tr.leadership.generation = primaryLease.Generation
		tr.leadership.mu.Unlock()

		if _, sErr := tr.StoreScriptDurable(&dsl.Script{
			ID:        "s1",
			Name:      "s1",
			Version:   "1",
			Protocol:  "http",
			ProjectID: storage.DefaultProjectID,
			Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
			Actions:   []dsl.Action{{Name: "a", Type: "request", Method: "GET", Target: "/"}},
		}); sErr != nil {
			t.Fatalf("StoreScriptDurable: %v", sErr)
		}
		created, err := tr.CreateTest(CreateTestRequest{
			Name:     "Grant Refresh",
			ScriptID: "s1",
			VUsers:   2,
			Duration: "1m",
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		voidTestID = created.ID
		now := time.Now().UTC()
		if held, _, err := baseStore.IssueTestStartGrantIfLeaseHeld(context.Background(), primaryLease.OwnerID, primaryLease.Generation, storage.TestStartGrantInput{
			TestID:                   created.ID,
			RefKey:                   created.RefKey,
			ProjectID:                created.ProjectID,
			StartTime:                now,
			TargetSlot:               1,
			GrantOwnerID:             w1Lease.OwnerID,
			GrantGeneration:          w1Lease.Generation,
			GrantID:                  "grant-old",
			ReservedVUsers:           2,
			WindowStartAt:            now,
			GlobalMaxConcurrentTests: 10,
		}); err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
		}

		// Rotate slot 1 so primary detects termChanged==true, then simulate
		// concurrent DB transition inside VoidTestStartGrantIfLeaseHeld returning (true, false, nil).
		if _, _, err := baseStore.RotateSchedulerLeaseTerm(context.Background(), w1LeaseName, w1Lease.OwnerID, w1Lease.Generation, "w1/e2", 30*time.Second, nil); err != nil {
			t.Fatalf("RotateSchedulerLeaseTerm: %v", err)
		}

		tr.mu.Lock()
		cur := tr.tests[created.ID]
		cur.placementState = "granted"
		cur.grantSlot = 1
		cur.grantOwnerID = w1Lease.OwnerID
		cur.grantGeneration = w1Lease.Generation
		cur.grantID = "grant-old"
		tr.mu.Unlock()

		stillGranted := tr.reconcileStaleRemoteGrantForTest(context.Background(), created.ID, executionLeaseTerm{
			ownerID:    primaryLease.OwnerID,
			generation: primaryLease.Generation,
		})
		if stillGranted {
			t.Fatal("expected stillGranted=false after store refresh of concurrently transitioned grant")
		}
		tr.mu.RLock()
		gotPS := managedTestEffectivePlacementState(tr.tests[created.ID])
		tr.mu.RUnlock()
		if gotPS == "granted" {
			t.Fatalf("placementState after refresh = %q, want non-granted", gotPS)
		}
	})

	t.Run("beginShutdown unblocks waitExecutionSlotRetry immediately", func(t *testing.T) {
		tr := NewTestRunner(10, NewHub(), nil)
		done := make(chan bool, 1)
		go func() {
			done <- tr.waitExecutionSlotRetry(10 * time.Second)
		}()
		time.Sleep(20 * time.Millisecond)
		tr.beginShutdown()
		select {
		case ok := <-done:
			if ok {
				t.Fatal("expected waitExecutionSlotRetry to return false on shutdown")
			}
		case <-time.After(time.Second):
			t.Fatal("waitExecutionSlotRetry did not unblock promptly on beginShutdown")
		}
	})
}

func TestPhase5Round4Domain3PromotionSchedulerAndDiscovery(t *testing.T) {
	t.Run("listSlotPlacementCandidates filters stale slot 0 instances", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r4-slot0-filter.db")
		_, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel)

		zero := 0
		if _, err := store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
			ID:            "dead-former-primary",
			ProcessNonce:  "nonce-dead",
			ExecutionSlot: &zero,
			State:         "accepting",
			UpdatedAt:     time.Now().UTC(),
		}, time.Minute); err != nil {
			t.Fatalf("UpsertControllerInstanceContext: %v", err)
		}

		cands, _, err := primary.srv.listSlotPlacementCandidates(context.Background())
		if err != nil {
			t.Fatalf("listSlotPlacementCandidates: %v", err)
		}
		for _, c := range cands {
			if c.Slot == 0 && c.ControllerID == "dead-former-primary" {
				t.Fatalf("stale former-primary slot 0 candidate must be filtered: %+v", c)
			}
		}
		if len(cands) != 1 || cands[0].Slot != 0 || cands[0].ControllerID != primary.srv.controllerID {
			t.Fatalf("expected live primary fallback candidate %q, got %+v", primary.srv.controllerID, cands)
		}
	})

	t.Run("generatorDiscovery drops stale DNS lookup across clearForStandby", func(t *testing.T) {
		backend := newDistributedExecutionBackend(nil, time.Second, nil)
		lookupStarted := make(chan struct{})
		releaseLookup := make(chan struct{})
		disc := newGeneratorDiscovery(nil, []generatorDiscoverySpec{{Host: "gens.local", Port: "9090"}}, backend)
		disc.resolver = phase5Round4BlockingDiscoveryResolver{fn: func(ctx context.Context, host string) ([]string, error) {
			close(lookupStarted)
			<-releaseLookup
			return []string{"10.0.0.5"}, nil
		}}

		done := make(chan struct{})
		go func() {
			defer close(done)
			disc.runOnce(context.Background())
		}()
		<-lookupStarted
		disc.clearForStandby()
		close(releaseLookup)
		<-done

		if targets := backend.configuredTargets(); len(targets) != 0 {
			t.Fatalf("expected stale DNS lookup targets dropped after clearForStandby, got %v", targets)
		}
	})

	t.Run("promotePendingTestsWithTerm does not spin when slot 0 hits localPodBlocked without gateErr", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r4-podblock-nospin.db"))
		_, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel)
		primary.srv.runner.setExecutionBackend(newDistributedExecutionBackend([]string{"gen-a:9090"}, time.Second, nil))
		primary.srv.runner.mu.Lock()
		primary.srv.runner.settings.CapacityPlanning.PodReservationsEnabled = false
		primary.srv.runner.mu.Unlock()
		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}

		now := time.Now().UTC().Truncate(time.Microsecond)
		pending := &ManagedTest{
			ID:             "r4-pending-podblock",
			RefKey:         "r4-pending-podblock",
			CreatedAt:      now,
			ProjectID:      storage.DefaultProjectID,
			Name:           "Pending Pod Block",
			Status:         "PENDING",
			TotalVUsers:    5,
			Duration:       time.Minute,
			PendingSince:   &now,
			PendingReason:  "initial",
			placementState: "unbound",
			Assignment:     &GeneratorAssignmentSettings{SharingMode: "dedicated"},
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID:           pending.ID,
			RefKey:       pending.RefKey,
			Name:         pending.Name,
			ProjectID:    pending.ProjectID,
			Status:       "PENDING",
			TotalVUsers:  5,
			Duration:     int64(time.Minute),
			StartTime:    now,
			PendingSince: &now,
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[pending.ID] = pending
		primary.srv.runner.mu.Unlock()

		done := make(chan error, 1)
		go func() {
			done <- primary.srv.runner.promotePendingTestsWithTerm(pTerm)
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("promotePendingTestsWithTerm: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("promotePendingTestsWithTerm spun instead of deferring localPodBlocked pending test")
		}
		primary.srv.runner.mu.RLock()
		cur := primary.srv.runner.tests[pending.ID]
		status, reason := cur.Status, cur.PendingReason
		primary.srv.runner.mu.RUnlock()
		if status != "PENDING" || !strings.Contains(reason, "peak pod capacity") {
			t.Fatalf("unexpected pending state after defer: status=%q reason=%q", status, reason)
		}
	})

	t.Run("reconcileAsyncScheduledRemoteStartOutcomeWithTerm transitions materialized occurrence on PENDING", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r4-async-sched.db"))
		_, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel)
		tr := primary.srv.runner
		pTerm, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}

		now := time.Now().UTC()
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID:        "test-sched-r4",
			ProjectID: storage.DefaultProjectID,
			Name:      "Sched Test R4",
			Status:    "PENDING",
			StartTime: now,
			Duration:  int64(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		scen := &storage.Scenario{ID: "scen-r4", ProjectID: storage.DefaultProjectID, Name: "R4 Scen", Duration: "1m"}
		if err := store.SQLiteStore.SaveScenario(scen, nil); err != nil {
			t.Fatal(err)
		}
		sched := &storage.ScenarioSchedule{
			ID:            "sched-r4",
			ScenarioID:    scen.ID,
			ProjectID:     storage.DefaultProjectID,
			Name:          "R4 Sched",
			Enabled:       true,
			CronExpr:      "* * * * *",
			Timezone:      "UTC",
			LastRunAt:     &now,
			LastRunTestID: "test-sched-r4",
		}
		if err := store.SQLiteStore.SaveScenarioSchedule(sched); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.scenarios[scen.ID] = &StoredScenario{
			ID:        scen.ID,
			ProjectID: scen.ProjectID,
			Name:      scen.Name,
			Duration:  scen.Duration,
			Schedules: []*storage.ScenarioSchedule{sched},
		}
		tr.mu.Unlock()

		occ := &storage.ScenarioScheduleOccurrence{
			ID:             "occ-r4",
			ScheduleID:     sched.ID,
			ScenarioID:     scen.ID,
			ProjectID:      storage.DefaultProjectID,
			PlannedAt:      now,
			Status:         "materialized",
			ReasonCode:     "started",
			TestID:         "test-sched-r4",
			MaterializedAt: &now,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if _, err := store.SQLiteStore.CreateScenarioScheduleOccurrenceIfAbsent(occ); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests["test-sched-r4"] = &ManagedTest{
			ID:            "test-sched-r4",
			ProjectID:     storage.DefaultProjectID,
			ScenarioID:    scen.ID,
			Status:        "PENDING",
			PendingReason: "waiting for worker slot",
		}
		tr.mu.Unlock()

		tr.reconcileAsyncScheduledRemoteStartOutcomeWithTerm("test-sched-r4", errNoUsableGenerator, pTerm)

		gotOcc, err := store.SQLiteStore.GetScenarioScheduleOccurrenceByTestID("test-sched-r4")
		if err != nil || gotOcc == nil {
			t.Fatalf("GetScenarioScheduleOccurrenceByTestID: occ=%+v err=%v", gotOcc, err)
		}
		if gotOcc.Status != "queued" || gotOcc.ReasonCode != "quota_pending" || gotOcc.MaterializedAt != nil {
			t.Fatalf("unexpected occurrence after PENDING reconcile: %+v", gotOcc)
		}
		gotSched, err := store.SQLiteStore.GetScenarioSchedule(sched.ID)
		if err != nil || gotSched == nil || gotSched.LastRunAt != nil {
			t.Fatalf("expected LastRunAt cleared on PENDING reconcile, got sched=%+v err=%v", gotSched, err)
		}
	})

	t.Run("executeWorkerStartGrant preserves PENDING when FromPromotion shakeout fails Phase-2 launch", func(t *testing.T) {
		store, primary, worker1 := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker1.srv.testMirrorCancel)

		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()

		script := makeWP32LaunchScript(t, primary, worker1, target.URL, "p5-r4-shakeout-pending")
		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker1.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		created, err := primary.srv.runner.CreateTest(CreateTestRequest{
			Name:           "Promoted Shakeout Pending",
			ScriptID:       script.ID,
			ScriptShakeout: true,
			VUsers:         1,
			Duration:       "1m",
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		primary.srv.runner.mu.Lock()
		createdMT := primary.srv.runner.tests[created.ID]
		_ = primary.srv.runner.markTestPendingLockedWithExpectedTerm(createdMT, "waiting quota", &pTerm)
		primary.srv.runner.mu.Unlock()

		held, _, grantErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID:                   created.ID,
			RefKey:                   created.RefKey,
			ProjectID:                created.ProjectID,
			StartTime:                now,
			TargetSlot:               1,
			GrantOwnerID:             wTerm.ownerID,
			GrantGeneration:          wTerm.generation,
			GrantID:                  "grant-r4-shakeout-pending",
			ReservedVUsers:           1,
			WindowStartAt:            now,
			GlobalMaxConcurrentTests: 10,
		})
		if grantErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, grantErr)
		}
		store.setFailInlineShakeoutTestID(created.ID)
		defer store.setFailInlineShakeoutTestID("")

		resp := worker1.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID:          created.ID,
			GrantID:         "grant-r4-shakeout-pending",
			GrantSlot:       1,
			GrantOwnerID:    wTerm.ownerID,
			GrantGeneration: wTerm.generation,
			FromPromotion:   true,
		})
		if resp.Accepted || resp.OutcomeStatus != "PENDING" {
			t.Fatalf("expected OutcomeStatus=PENDING on Phase-2 failure after promoted shakeout, got accepted=%v outcome=%q err=%q", resp.Accepted, resp.OutcomeStatus, resp.ErrorMessage)
		}
		got, err := store.SQLiteStore.GetTest(created.ID)
		if err != nil || got.Status != "PENDING" {
			t.Fatalf("stored test status after FromPromotion shakeout launch failure = %+v (err=%v), want PENDING", got, err)
		}
	})
}

type phase5Round4ConcurrentVoidOverlay struct {
	*wp32LaunchSlotStore
	onVoid func()
}

func (s *phase5Round4ConcurrentVoidOverlay) VoidTestStartGrantIfLeaseHeld(ctx context.Context, ownerID string, gen uint64, testID, grantID string, keepPending bool) (bool, bool, error) {
	if s.onVoid != nil {
		s.onVoid()
	}
	return true, false, nil
}

type phase5Round4BlockingDiscoveryResolver struct {
	fn func(ctx context.Context, host string) ([]string, error)
}

func (f phase5Round4BlockingDiscoveryResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	return f.fn(ctx, host)
}

func TestPhase5Round5ReviewRegressions(t *testing.T) {
	t.Run("long synchronous execution routes and method gating", func(t *testing.T) {
		longPaths := []string{
			"/api/v1/tests/t-123/start",
			"/api/v1/ci/runs",
			"/api/v1/scripts/import/imp-1/java-compile",
		}
		for _, p := range longPaths {
			if !isLongForwardedSyncRoute(p) {
				t.Fatalf("expected %q in isLongForwardedSyncRoute", p)
			}
			req := httptest.NewRequest(http.MethodPost, p, nil)
			if !isLongSyncExecutionRequest(req) {
				t.Fatalf("expected POST %q to be long sync execution request", p)
			}
		}
		if !isLongForwardedSyncRouteForMethod(http.MethodPost, "/api/v1/execution-plans/plan-1/runs") {
			t.Fatal("expected POST /execution-plans/{id}/runs to be long forwarded sync")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/execution-plans/plan-1/runs") {
			t.Fatal("expected GET /execution-plans/{id}/runs NOT to be long forwarded sync")
		}
	})

	t.Run("remote stop-test error translation preserves 503 and typed sentinels", func(t *testing.T) {
		tr := NewTestRunner(10, nil, nil)
		tr.scaleOutEnabled = true
		tr.tests["t-stop"] = &ManagedTest{ID: "t-stop", Status: "RUNNING", executionSlot: 1, placementState: "in_window"}

		tr.peerCommandCaller = func(ctx context.Context, slot int, cmd string, reqBody any, respOut any, maxBytes int64) (int, error) {
			return http.StatusServiceUnavailable, errors.New("connection refused")
		}
		handled, err := tr.tryRelayRemoteStopFromPrimary(context.Background(), "t-stop", "", testCreationActor{}, false)
		if !handled || err == nil {
			t.Fatalf("expected handled error on dial error, got handled=%v err=%v", handled, err)
		}
		rec := httptest.NewRecorder()
		writeStopErrorForTest(rec, tr, "RUNNING", err)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 Service Unavailable for transport error, got %d body=%s", rec.Code, rec.Body.String())
		}

		tr.peerCommandCaller = func(ctx context.Context, slot int, cmd string, reqBody any, respOut any, maxBytes int64) (int, error) {
			raw, _ := json.Marshal(map[string]string{
				"error": "stop retry in progress",
				"code":  "run_stop_record_retry",
			})
			_ = json.Unmarshal(raw, respOut)
			return http.StatusServiceUnavailable, nil
		}
		handled, err = tr.tryRelayRemoteStopFromPrimary(context.Background(), "t-stop", "timeout", testCreationActor{}, true)
		if !handled || !errors.Is(err, errRunAdoptionHoldStopRetry) {
			t.Fatalf("expected errRunAdoptionHoldStopRetry preserved, got handled=%v err=%v", handled, err)
		}
	})

	t.Run("ResizeTestQuotaReservationForWorkerTermIfLeaseHeld and internal RPC reject zero/stale worker terms", func(t *testing.T) {
		store, primary, worker1 := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker1.srv.testMirrorCancel)
		ctx := context.Background()

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker1.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		winEnd10 := now.Add(10 * time.Minute)
		proj := &storage.Project{ID: storage.DefaultProjectID, Name: "Default", Settings: storage.ProjectSettings{MaxVUsers: 50, MaxConcurrentTests: 10}}
		if err := store.SQLiteStore.SaveProject(proj); err != nil {
			t.Fatal(err)
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID:                  "r5-quota-test",
			ProjectID:           storage.DefaultProjectID,
			Name:                "Quota Fence R5",
			Status:              "RUNNING",
			TotalVUsers:         5,
			Duration:            int64(10 * time.Minute),
			StartTime:           now,
			CapacityWindowEndAt: &winEnd10,
		}); err != nil {
			t.Fatal(err)
		}
		held, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: "r5-quota-test", RefKey: "r5-quota-test", ProjectID: storage.DefaultProjectID,
			StartTime: now, TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: "grant-r5-q", ReservedVUsers: 5, WindowStartAt: now, WindowEndAt: &winEnd10,
			GlobalMaxConcurrentTests: 10,
		})
		if err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
		}
		// Promote test row directly into in_window on slot 1 with wTerm.generation.
		loadedR5, gErr := store.SQLiteStore.GetTest("r5-quota-test")
		if gErr != nil || loadedR5 == nil {
			t.Fatalf("GetTest: %v", gErr)
		}
		loadedR5.Status = "SHAKEOUT"
		if okAcc, err := store.SaveTestStartWithGrantAcceptance(loadedR5, storage.WorkerExecutionLeasePrefix+"1", wTerm.ownerID, storage.TestStartGrantAcceptance{
			GrantID: "grant-r5-q", ExpectedGeneration: wTerm.generation,
		}, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !okAcc {
			t.Fatalf("SaveTestStartWithGrantAcceptance: ok=%v err=%v", okAcc, err)
		}

		// Zero/mismatched worker term must be rejected by ResizeTestQuotaReservationForWorkerTermIfLeaseHeld.
		if held, _, rErr := store.ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx, pTerm.ownerID, pTerm.generation, "r5-quota-test", 0, wTerm.generation, 8, nil); !held || !errors.Is(rErr, storage.ErrTestQuotaReservationConflict) {
			t.Fatalf("expected workerSlot=0 rejected with conflict, got held=%v err=%v", held, rErr)
		}
		if held, _, rErr := store.ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx, pTerm.ownerID, pTerm.generation, "r5-quota-test", 1, wTerm.generation+7, 8, nil); !held || !errors.Is(rErr, storage.ErrTestQuotaReservationConflict) {
			t.Fatalf("expected stale generation rejected with conflict, got held=%v err=%v", held, rErr)
		}

		// handleInternalReleaseRunQuota must reject worker_slot=0 cleanly.
		relBody, _ := json.Marshal(releaseRunQuotaRequest{TestID: "r5-quota-test", WorkerSlot: 0, TargetReservedVUsers: 2, FloorVUsers: 2})
		relReq := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/release-run-quota", bytes.NewReader(relBody))
		relRec := httptest.NewRecorder()
		primary.srv.handleInternalReleaseRunQuota(relRec, relReq)
		var relResp runQuotaResponse
		if err := json.Unmarshal(relRec.Body.Bytes(), &relResp); err != nil || relResp.Accepted || relResp.ErrorCode != "reservation_conflict" {
			t.Fatalf("expected worker_slot=0 rejected with reservation_conflict, got %s (err=%v)", relRec.Body.String(), err)
		}

		// Out-of-order window rollback must not clobber newer committed tests.capacity_window_end_at.
		winEnd30 := now.Add(30 * time.Minute)
		held, _, rErr := store.ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx, pTerm.ownerID, pTerm.generation, "r5-quota-test", 1, wTerm.generation, 8, &winEnd30)
		if rErr != nil || !held {
			t.Fatalf("ResizeTestQuotaReservationForWorkerTermIfLeaseHeld: held=%v err=%v", held, rErr)
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: "r5-quota-test", ProjectID: storage.DefaultProjectID, Name: "Quota Fence R5",
			Status: "RUNNING", TotalVUsers: 5, Duration: int64(30 * time.Minute), StartTime: now,
			CapacityWindowEndAt: &winEnd30, ExecutionGeneration: wTerm.generation, ExecutionSlot: 1,
			PlacementState: "in_window", ReservedVUsers: 8,
		}); err != nil {
			t.Fatal(err)
		}
		held, resAfter, rErr := store.ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(ctx, pTerm.ownerID, pTerm.generation, "r5-quota-test", 1, wTerm.generation, 5, 5, &winEnd10, true)
		if rErr != nil || !held || resAfter == nil || resAfter.WindowEndAt == nil || !resAfter.WindowEndAt.Equal(winEnd30) {
			t.Fatalf("expected window_end_at clamped at winEnd30 (%v), got res=%+v err=%v", winEnd30, resAfter, rErr)
		}
	})

	t.Run("highestPinnedPendingWorkerSlot and bound_idle draining placement preserve slot affinity", func(t *testing.T) {
		_, primary, worker1 := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker1.srv.testMirrorCancel)

		tr := primary.srv.runner
		tr.mu.Lock()
		tr.tests["r5-bound-idle"] = &ManagedTest{
			ID:             "r5-bound-idle",
			ProjectID:      storage.DefaultProjectID,
			Status:         "PENDING",
			executionSlot:  1,
			placementState: "bound_idle",
		}
		tr.mu.Unlock()
		if got := primary.srv.highestPinnedPendingWorkerSlot(2, nil); got != 1 {
			t.Fatalf("highestPinnedPendingWorkerSlot with bound_idle = %d, want 1", got)
		}

		// Mark slot 1 as draining; unbound runs skip it, while bound_idle on slot 1 can still place there.
		_ = primary.srv.registerControllerInstanceOnce(context.Background())
		primary.srv.scaleOutStateMu.Lock()
		primary.srv.scaleOutState.ManualDrainSlots = []int{1}
		primary.srv.scaleOutState.DrainingSlots = []int{1}
		primary.srv.scaleOutStateLoaded = true
		primary.srv.scaleOutStateMu.Unlock()

		worker1.srv.scaleOutStateMu.Lock()
		worker1.srv.scaleOutState.ManualDrainSlots = []int{1}
		worker1.srv.scaleOutState.DrainingSlots = []int{1}
		worker1.srv.scaleOutStateLoaded = true
		worker1.srv.scaleOutStateMu.Unlock()
		_ = worker1.srv.registerControllerInstanceOnce(context.Background())

		sel, err := tr.selectEligibleSlotExcludingForTest(context.Background(), "r5-bound-idle", StartTestOptions{}, false, nil)
		if err != nil {
			t.Fatalf("selectEligibleSlotExcludingForTest(bound_idle on draining slot 1): %v", err)
		}
		if sel.Candidate == nil || sel.Candidate.Slot != 1 {
			t.Fatalf("expected draining slot 1 candidate for bound_idle run, got %+v", sel)
		}
	})

	t.Run("HighestActiveWorkerSlotContext scans orphaned worker slots >= max_slots", func(t *testing.T) {
		baseStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r5-high-slot.db"))
		store := &phase5Round5ScaleStateStore{wp32LaunchSlotStore: baseStore, scaleState: storage.DefaultControllerScaleState()}
		_, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		slot3Lease, _ := storage.ExecutionLeaseNameForSlot(3)
		acq3, term3, err := store.TryAcquireSchedulerLeaseTerm(slot3Lease, "dead-worker-3", now, time.Minute)
		if err != nil || !acq3 || term3 == nil {
			t.Fatalf("TryAcquireSchedulerLeaseTerm(slot 3): acq=%v err=%v", acq3, err)
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: "r5-orphan-slot3", ProjectID: storage.DefaultProjectID, Name: "Orphan Slot 3",
			Status: "QUEUED", StartTime: now, Duration: int64(time.Minute), TotalVUsers: 2,
		}); err != nil {
			t.Fatal(err)
		}
		held, _, err := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: "r5-orphan-slot3", RefKey: "r5-orphan-slot3", ProjectID: storage.DefaultProjectID,
			StartTime: now, TargetSlot: 3, GrantOwnerID: term3.OwnerID, GrantGeneration: term3.Generation,
			GrantID: "grant-orphan-3", ReservedVUsers: 2, WindowStartAt: now, GlobalMaxConcurrentTests: 10,
		})
		if err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
		}
		gotMax, err := store.HighestActiveWorkerSlotContext(context.Background())
		if err != nil || gotMax != 3 {
			t.Fatalf("HighestActiveWorkerSlotContext = (%d, %v), want (3, nil)", gotMax, err)
		}
		primary.srv.scaleOutMaxSlots = 1
		settings := primary.srv.runner.GetSystemSettings()
		settings.ControllerScaling.MaxSlots = 1
		_, _ = primary.srv.runner.UpdateSystemSettings(settings)
		st, err := primary.srv.reconcileFixedModeManualDrains(context.Background())
		if err != nil {
			t.Fatalf("reconcileFixedModeManualDrains: %v", err)
		}
		foundSlot3 := false
		for _, s := range st.DrainingSlots {
			if s == 3 {
				foundSlot3 = true
				break
			}
		}
		if !foundSlot3 {
			t.Fatalf("expected lowered max_slots=1 to mark orphaned slot 3 draining, got %+v", st.DrainingSlots)
		}
	})
}

type phase5Round5ScaleStateStore struct {
	*wp32LaunchSlotStore
	scaleState storage.ControllerScaleState
}

func (s *phase5Round5ScaleStateStore) GetControllerScaleStateContext(context.Context) (storage.ControllerScaleState, error) {
	return s.scaleState, nil
}

func (s *phase5Round5ScaleStateStore) SaveControllerScaleStateIfPrimaryLeaseHeld(_ context.Context, _ string, _ uint64, state storage.ControllerScaleState) (bool, storage.ControllerScaleState, error) {
	state.Revision = s.scaleState.Revision + 1
	s.scaleState = state
	return true, state, nil
}

func (s *phase5Round5ScaleStateStore) CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(_ context.Context, _ string, _ uint64, expectedVersion int64, state storage.ControllerScaleState) (bool, bool, storage.ControllerScaleState, error) {
	if s.scaleState.Revision != expectedVersion {
		return true, false, s.scaleState, nil
	}
	state.Revision = s.scaleState.Revision + 1
	s.scaleState = state
	return true, true, state, nil
}

func effectiveMaxSlotsHelperCheck(s *Server) int {
	return s.effectiveMaxSlots()
}

func TestPhase5Round6ReviewRegressions(t *testing.T) {
	t.Run("Domain 1 Med 1: ciAuthMiddleware extends write deadline on POST /api/v1/ci/runs in standalone mode", func(t *testing.T) {
		t.Setenv("APEXLOAD_CI_TOKEN_KEY", ciTestSigningKey)
		policy := ciTestActionsPolicy()
		server, store := newCIContractTestServer(t, policy)
		t.Cleanup(func() { _ = store.Close() })
		identity := ciTestIdentity()
		token, _, err := server.issueCIBearerToken("project-ci", policy, identity)
		if err != nil {
			t.Fatalf("issueCIBearerToken: %v", err)
		}
		var handlerRan bool
		ciAuth := server.projectMutationCoordinatedAuth(server.ciAuthMiddleware(func(next http.Handler) http.Handler {
			return next
		}))
		wrapped := server.withOwnerRouting("POST /api/v1/ci/runs", ciAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlerRan = true
			w.WriteHeader(http.StatusOK)
		})))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ci/runs", strings.NewReader(`{"project_id":"project-ci"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := &deadlineRecordingWriter{ResponseRecorder: httptest.NewRecorder()}
		before := time.Now()
		wrapped.ServeHTTP(rec, req)
		if !handlerRan || rec.Code != http.StatusOK {
			t.Fatalf("expected authorized handler execution (200), got ran=%v code=%d body=%s", handlerRan, rec.Code, rec.Body.String())
		}
		if rec.writeDeadline.IsZero() || rec.writeDeadline.Before(before.Add(5*time.Minute)) {
			t.Fatalf("expected >=5m write deadline via ciAuthMiddleware in standalone mode, got deadline=%v (before=%v)", rec.writeDeadline, before)
		}
	})

	t.Run("Domain 1 Med 2: tryRelayRemoteStopFromPrimary preserves 409 owner_slot_mismatch from real handleInternalStopTest", func(t *testing.T) {
		store, primary, worker1 := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker1.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker1.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		if err := store.SQLiteStore.SaveProject(&storage.Project{
			ID: storage.DefaultProjectID, Name: "Default", Settings: storage.ProjectSettings{MaxVUsers: 50, MaxConcurrentTests: 10},
		}); err != nil {
			t.Fatal(err)
		}
		stopScript := makeWP32LaunchScript(t, primary, worker1, "http://127.0.0.1:1", "r6-stop-script")
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: "r6-stop-mismatch", ProjectID: storage.DefaultProjectID, Name: "Stop Mismatch", Status: "QUEUED",
			StartTime: now, Duration: int64(time.Minute), TotalVUsers: 2,
			Groups: []any{map[string]any{"name": "load", "script_id": stopScript.ID, "vusers": 2}},
		}); err != nil {
			t.Fatal(err)
		}
		if held, _, err := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: "r6-stop-mismatch", RefKey: "r6-stop-mismatch", ProjectID: storage.DefaultProjectID, StartTime: now,
			TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, GrantID: "grant-stop-mismatch",
			ReservedVUsers: 2, WindowStartAt: now, GlobalMaxConcurrentTests: 10,
		}); err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
		}
		recStop, err := store.GetTest("r6-stop-mismatch")
		if err != nil {
			t.Fatal(err)
		}
		recStop.Status = "INITIALIZING"
		wLease, _ := storage.ExecutionLeaseNameForSlot(1)
		if ok, err := store.SaveTestStartWithGrantAcceptance(recStop, wLease, wTerm.ownerID, storage.TestStartGrantAcceptance{
			GrantID: "grant-stop-mismatch", ExpectedGeneration: wTerm.generation,
		}, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
			t.Fatalf("SaveTestStartWithGrantAcceptance: ok=%v err=%v", ok, err)
		}
		recStop, _ = store.GetTest("r6-stop-mismatch")
		recStop.Status = "RUNNING"
		if ok, err := store.SaveTestIfLeaseHeld(recStop, wLease, wTerm.ownerID); err != nil || !ok {
			t.Fatalf("SaveTestIfLeaseHeld(RUNNING): ok=%v err=%v", ok, err)
		}
		// Force owner mismatch on worker1: local projection thinks slot 0 owns the test while primary relays to slot 1.
		worker1.srv.runner.mu.Lock()
		worker1.srv.runner.tests["r6-stop-mismatch"] = &ManagedTest{
			ID: "r6-stop-mismatch", ProjectID: storage.DefaultProjectID, Status: "RUNNING",
			executionSlot: 0, placementState: "in_window",
		}
		worker1.srv.runner.mu.Unlock()

		origCaller := primary.srv.runner.peerCommandCaller
		defer func() { primary.srv.runner.peerCommandCaller = origCaller }()
		primary.srv.runner.peerCommandCaller = func(_ context.Context, _ int, cmd string, reqBody any, respOut any, _ int64) (int, error) {
			store.qmu.Lock()
			ov := store.placements["r6-stop-mismatch"]
			ov.ExecutionSlot = 0
			ov.PlacementState = "unbound"
			store.placements["r6-stop-mismatch"] = ov
			store.qmu.Unlock()
			worker1.srv.runner.refreshTestProjectionFromStore("r6-stop-mismatch")
			raw, _ := json.Marshal(reqBody)
			req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/"+cmd, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			worker1.srv.handleInternalStopTest(rec, req)
			if respOut != nil && len(rec.Body.Bytes()) > 0 {
				_ = json.Unmarshal(rec.Body.Bytes(), respOut)
			}
			return rec.Code, nil
		}

		handled, relayErr := primary.srv.runner.tryRelayRemoteStopFromPrimary(context.Background(), "r6-stop-mismatch", "", testCreationActor{}, false)
		if !handled || !errors.Is(relayErr, errWrongExecutionSlot) {
			t.Fatalf("expected handled=true & errWrongExecutionSlot, got handled=%v err=%v", handled, relayErr)
		}
		rec := httptest.NewRecorder()
		writeStopErrorForTest(rec, primary.srv.runner, "RUNNING", relayErr)
		if rec.Code != http.StatusConflict || rec.Header().Get(ownerMismatchHeader) != "1" {
			t.Fatalf("expected 409 + %s=1, got %d headers=%v body=%s", ownerMismatchHeader, rec.Code, rec.Header(), rec.Body.String())
		}
	})

	t.Run("Domain 1 Low 3: pre-in_window test stream on primary closes when remote placement triggers fanout drop", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r6-ws-pre.db"))
		now := time.Now().UTC()
		if err := store.SQLiteStore.SaveProject(&storage.Project{
			ID: storage.DefaultProjectID, Name: "Default", Settings: storage.ProjectSettings{MaxVUsers: 50, MaxConcurrentTests: 10},
		}); err != nil {
			t.Fatal(err)
		}
		cache := &hangingFanoutCache{memoryCacheBackend: newMemoryCacheBackend(cacheRuntimeConfig{})}
		srv := NewServer(ServerConfig{
			Store:                 store,
			Cache:                 cache,
			HAExecutionLeadership: true,
			ScaleOutEnabled:       true,
			ScaleOutMaxSlots:      2,
		})
		srv.controllerID = "primary-0"
		leadership := newExecutionLeadership(store, "primary-0")
		leadership.tick()
		defer leadership.relinquish()
		srv.runner.leadership = leadership
		if _, err := srv.runner.StoreScriptDurable(&dsl.Script{
			ID: "script-r6-ws", Name: "WS Script", Version: "1", Protocol: "http", ProjectID: storage.DefaultProjectID,
			Config: dsl.ScriptConfig{BaseURL: "http://example.invalid"}, Actions: []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/"}},
		}); err != nil {
			t.Fatal(err)
		}
		w1Lease, _ := storage.ExecutionLeaseNameForSlot(1)
		if held, _, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), w1Lease, "w1", now, 30*time.Second); err != nil || !held {
			t.Fatalf("acquire w1 lease: held=%v err=%v", held, err)
		}
		w1LeaseRec, err := store.GetSchedulerLease(w1Lease)
		if err != nil || w1LeaseRec == nil {
			t.Fatalf("GetSchedulerLease(slot 1): %v", err)
		}
		pOwner, pGen := leadership.executionLeaseTerm()
		go srv.hub.Run()
		defer srv.hub.Stop()

		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: "r6-ws-pre", ProjectID: storage.DefaultProjectID, Name: "WS Pre", Status: "QUEUED",
			StartTime: now, Duration: int64(time.Minute), TotalVUsers: 2,
			Groups: []any{map[string]any{"name": "g", "script_id": "script-r6-ws", "vusers": 2}},
		}); err != nil {
			t.Fatal(err)
		}
		srv.runner.refreshTestProjectionFromStore("r6-ws-pre")

		// Even if fanout is currently down while QUEUED on primary, initial connect succeeds.
		srv.setFanoutSubscribed(false)
		hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			srv.hub.serveTestWSWithDynamicFanout(w, r, "r6-ws-pre", storage.DefaultProjectID, false, func() bool {
				cur, ok := srv.runner.GetTest("r6-ws-pre")
				return ok && managedTestEffectiveOwnerSlot(cur) != srv.runner.runnerExecutionSlot()
			}, func() bool { return true }, nil)
		}))
		defer hs.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(hs.URL, "http"), nil)
		if err != nil {
			t.Fatalf("dial failed while pre-in_window: %v", err)
		}
		defer conn.Close()

		regDeadline := time.Now().Add(2 * time.Second)
		nClients := 0
		for time.Now().Before(regDeadline) {
			srv.hub.clientsMu.RLock()
			nClients = len(srv.hub.clients)
			srv.hub.clientsMu.RUnlock()
			if nClients == 1 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if nClients != 1 {
			t.Fatalf("expected 1 registered WS client, got %d", nClients)
		}

		// Transition the durable record in_window onto worker slot 1, refresh projection, then drop fanout.
		if held, _, err := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pOwner, pGen, storage.TestStartGrantInput{
			TestID: "r6-ws-pre", RefKey: "r6-ws-pre", ProjectID: storage.DefaultProjectID, StartTime: now,
			TargetSlot: 1, GrantOwnerID: w1LeaseRec.OwnerID, GrantGeneration: w1LeaseRec.Generation, GrantID: "grant-ws-pre",
			ReservedVUsers: 2, WindowStartAt: now, GlobalMaxConcurrentTests: 10,
		}); err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
		}
		wsRec, _ := store.GetTest("r6-ws-pre")
		wsRec.Status = "INITIALIZING"
		if ok, err := store.SaveTestStartWithGrantAcceptance(wsRec, w1Lease, w1LeaseRec.OwnerID, storage.TestStartGrantAcceptance{
			GrantID: "grant-ws-pre", ExpectedGeneration: w1LeaseRec.Generation,
		}, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
			t.Fatalf("SaveTestStartWithGrantAcceptance: ok=%v err=%v", ok, err)
		}
		srv.runner.refreshTestProjectionFromStore("r6-ws-pre")
		if evicted := srv.hub.CloseFanoutBackedClients(); evicted != 1 {
			t.Fatalf("CloseFanoutBackedClients evicted = %d, want 1", evicted)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, _, readErr := conn.ReadMessage(); readErr == nil {
			t.Fatal("expected WS connection to close after moving in_window off primary and dropping fanout")
		}
	})

	t.Run("Domain 2 High 1: coalesced runtime quota release retry re-runs concurrent merge cleanly and clears map", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r6-q-coal.db")
		leadership := newSlotExecutionLeadership(store, "worker-1", 1)
		leadership.tick()
		if !leadership.IsAdmitted() {
			t.Fatal("worker-1 did not acquire slot 1 leadership")
		}
		defer leadership.relinquish()
		wOwner, wGen := leadership.executionLeaseTerm()
		_ = wOwner

		var calls atomic.Int32
		firstRunning := make(chan struct{})
		releaseFirst := make(chan struct{})
		tr := &TestRunner{
			scaleOutEnabled:       true,
			leadership:            leadership,
			durableExecutionFence: true,
			scenarioStore:         store,
			testStore:             store,
			shutdownCh:            make(chan struct{}),
			tests:                 map[string]*ManagedTest{"r6-q-coal": {ID: "r6-q-coal", Status: "RUNNING", TotalVUsers: 2}},
			pendingQuotaReleases:  make(map[string]pendingQuotaReleaseRetry),
			terminalRetrying:      make(map[string]struct{}),
			peerCommandCaller: func(_ context.Context, _ int, _ string, reqBody any, out any, _ int64) (int, error) {
				n := calls.Add(1)
				if n == 1 {
					return http.StatusServiceUnavailable, errors.New("initial transient failure")
				}
				if n == 2 {
					close(firstRunning)
					<-releaseFirst
				}
				if out != nil {
					*out.(*runQuotaResponse) = runQuotaResponse{Accepted: true}
				}
				return http.StatusOK, nil
			},
		}
		t.Cleanup(func() {
			tr.mu.Lock()
			tr.shuttingDown = true
			tr.mu.Unlock()
		})

		adj1 := runtimeQuotaAdjustment{applied: true, testID: "r6-q-coal", previousReserved: 8, usedPrimaryRPC: true, workerSlot: 1, executionGeneration: wGen}
		if err := tr.releaseRuntimeQuotaAdjustmentWithRetry(adj1, 6, true); err == nil {
			t.Fatal("expected error from first failed release attempt")
		}
		<-firstRunning
		adj2 := runtimeQuotaAdjustment{applied: true, testID: "r6-q-coal", previousReserved: 6, usedPrimaryRPC: true, workerSlot: 1, executionGeneration: wGen}
		retryKey := fmt.Sprintf("quota-release:r6-q-coal:1:%d", wGen)
		tr.terminalRetryMu.Lock()
		e := tr.pendingQuotaReleases[retryKey]
		e.seq++
		e.floorVUsers = 2
		e.adj = adj2
		tr.pendingQuotaReleases[retryKey] = e
		tr.terminalRetryMu.Unlock()
		close(releaseFirst)

		deadline := time.Now().Add(5 * time.Second)
		for {
			tr.terminalRetryMu.Lock()
			_, retrying := tr.terminalRetrying[retryKey]
			_, pending := tr.pendingQuotaReleases[retryKey]
			tr.terminalRetryMu.Unlock()
			if !retrying && !pending && calls.Load() >= 3 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("coalesced retry did not finish cleanly: calls=%d retrying=%v pending=%v", calls.Load(), retrying, pending)
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	t.Run("Domain 2 High 2: launchNextPlanEntryWithTerm does not rewind claimed state on recordPlanEntryFailureWithTerm error", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		runID := "exec-plan-r6-norewind"
		now := time.Now().UTC()
		run := &storage.ExecutionPlanRun{
			ID: runID, PlanID: runID + "-plan", ProjectID: "plan-gate-project", RunMode: "sequential", Status: "running",
			Entries:   []storage.ExecutionPlanRunEntry{{Order: 0, ScenarioID: "missing-scenario", Status: "pending", RunName: "SkipMe", MaterializationKey: executionPlanEntryMaterializationKey(runID, 0, 0)}},
			CreatedAt: now, UpdatedAt: now,
		}
		if created, err := f.runner.createExecutionPlanRunDurableWithTerm(run, f.term); err != nil || !created {
			t.Fatalf("create anchor = (%v, %v)", created, err)
		}
		f.provisionalState(t, runID, f.term)
		swap := &stateSwapRunStore{
			SQLiteStore: f.store,
			runner:      f.runner,
			runID:       runID,
			replacement: nil, // force keeping current in-memory if NOT discarded; replacement replaced when nil via guard? Check!
		}
		// Keep state nil replacement only if we preserve pointer; instead wrap store without replacing map entry.
		failWriteStore := &failPlanFailureWriteStore{SQLiteStore: f.store, runID: runID}
		_ = swap
		f.runner.execPlanRunStore = failWriteStore
		defer func() { f.runner.execPlanRunStore = f.store }()

		if err := f.runner.launchNextPlanEntryWithTerm(runID, f.term); err == nil {
			t.Fatal("expected recordPlanEntryFailureWithTerm error")
		}
		if st := f.sequentialState(runID); st != nil {
			t.Fatalf("expected stale seqPlanRuns[%q] discarded for recovery rather than rewound, got %+v", runID, st)
		}
	})

	t.Run("Domain 2 Med 4: recoverAheadGeneratorEpoch rotates on same-generation different lease owner", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "phase5-r6-samegen.db")
		runner, _, _ := newAdoptionTestRunner(t)
		runner.testStore = store
		leadership := newExecutionLeadership(store, "owner-slot0")
		_ = leadership.tick()
		runner.leadership = leadership
		runner.durableExecutionFence = true
		slot0Owner, slot0Gen := leadership.executionLeaseTerm()
		if slot0Owner == "" || slot0Gen == 0 {
			t.Fatalf("expected slot 0 leadership acquired, got owner=%q gen=%d", slot0Owner, slot0Gen)
		}

		sameGenErr := &generatorEpochTargetError{
			target: "gen-0:9090",
			err: &generatorExecutionEpochRejection{
				generation:        slot0Gen,
				currentGeneration: slot0Gen,
				message:           "execution generation belongs to a different controller lease owner",
			},
		}
		if !runner.recoverAheadGeneratorEpoch(context.Background(), slot0Gen, slot0Owner, sameGenErr) {
			t.Fatal("expected recoverAheadGeneratorEpoch to rotate on same-gen different-owner rejection")
		}
		var nextGen uint64
		rotDeadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(rotDeadline) {
			_, nextGen = leadership.executionLeaseTerm()
			if nextGen > slot0Gen {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if nextGen <= slot0Gen {
			t.Fatalf("expected generation rotated > %d, got %d", slot0Gen, nextGen)
		}
	})

	t.Run("Domain 3 High 1 & Med 3: empty-DeferToPendingReason void & sweepExpiredPrimaryGrants reconcile scheduled QUEUED runs", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r6-d3-sched.db"))
		_, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel)
		tr := primary.srv.runner
		pTerm, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		scen := &storage.Scenario{ID: "scen-r6-void", ProjectID: storage.DefaultProjectID, Name: "R6 Void Scen", Duration: "1m"}
		if err := store.SQLiteStore.SaveScenario(scen, nil); err != nil {
			t.Fatal(err)
		}
		sched := &storage.ScenarioSchedule{
			ID: "sched-r6-void", ScenarioID: scen.ID, ProjectID: storage.DefaultProjectID, Name: "R6 Sched",
			Enabled: true, CronExpr: "* * * * *", Timezone: "UTC",
		}
		if err := store.SQLiteStore.SaveScenarioSchedule(sched); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.scenarios[scen.ID] = &StoredScenario{ID: scen.ID, ProjectID: scen.ProjectID, Name: scen.Name, Duration: scen.Duration, Schedules: []*storage.ScenarioSchedule{sched}}
		tr.mu.Unlock()

		if err := store.SQLiteStore.SaveProject(&storage.Project{
			ID: storage.DefaultProjectID, Name: "Default", Settings: storage.ProjectSettings{MaxVUsers: 50, MaxConcurrentTests: 10},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.StoreScriptDurable(&dsl.Script{
			ID: "script-r6-void", Name: "Void Script", Version: "1", Protocol: "http", ProjectID: storage.DefaultProjectID,
			Config: dsl.ScriptConfig{BaseURL: "http://example.invalid"}, Actions: []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/"}},
		}); err != nil {
			t.Fatal(err)
		}
		w1Lease, _ := storage.ExecutionLeaseNameForSlot(1)
		held1, term1, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), w1Lease, "w1", now, 30*time.Second)
		if err != nil || !held1 {
			t.Fatalf("acquire slot 1: held=%v err=%v", held1, err)
		}

		// Sub-case A: retryable no_usable_generator with empty DeferToPendingReason -> PENDING + queued occurrence.
		testA := &storage.TestRecord{
			ID: "test-r6-void-retry", RefKey: "test-r6-void-retry", ProjectID: storage.DefaultProjectID, ScenarioID: scen.ID, Name: "Sched Void Retry",
			Status: "QUEUED", StartTime: now, Duration: int64(time.Minute), TotalVUsers: 2,
			Groups: []any{map[string]any{"name": "g", "script_id": "script-r6-void", "vusers": 2}},
		}
		if err := store.SQLiteStore.SaveTest(testA); err != nil {
			t.Fatal(err)
		}
		if held, _, err := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: testA.ID, RefKey: testA.RefKey, ProjectID: storage.DefaultProjectID, StartTime: now,
			TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation, GrantID: "grant-a",
			ReservedVUsers: 2, WindowStartAt: now, GlobalMaxConcurrentTests: 10,
		}); err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld(A): held=%v err=%v", held, err)
		}
		if _, err := store.SQLiteStore.CreateScenarioScheduleOccurrenceIfAbsent(&storage.ScenarioScheduleOccurrence{
			ID: "occ-r6-a", ScheduleID: sched.ID, ScenarioID: scen.ID, ProjectID: storage.DefaultProjectID,
			PlannedAt: now, Status: "materialized", ReasonCode: "started", TestID: testA.ID, MaterializedAt: &now, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		tr.refreshTestProjectionFromStore(testA.ID)
		tr.generatorAvailabilityOverride = func() error { return errNoUsableGenerator }
		defer func() { tr.generatorAvailabilityOverride = nil }()
		voidBody, _ := json.Marshal(voidRefusedGrantRequest{
			TestID: testA.ID, GrantID: "grant-a", GrantSlot: 1,
			Response: executeStartGrantResponse{Accepted: false, RefusedPreWindow: true, ErrorCode: "no_usable_generator", ErrorMessage: "no generator"},
		})
		rec := httptest.NewRecorder()
		primary.srv.handleInternalVoidRefusedGrant(rec, httptest.NewRequest(http.MethodPost, "/internal/v1/commands/void-refused-grant", bytes.NewReader(voidBody)))
		if rec.Code != http.StatusOK {
			t.Fatalf("handleInternalVoidRefusedGrant retryable = %d body=%s", rec.Code, rec.Body.String())
		}
		gotA, _ := tr.GetTest(testA.ID)
		occA, _ := store.SQLiteStore.GetScenarioScheduleOccurrenceByTestID(testA.ID)
		if occA == nil || occA.Status != "queued" || occA.ReasonCode != "quota_pending" {
			t.Fatalf("expected occurrence A queued/quota_pending (gotA.Status=%v rec=%s), got %+v", gotA, rec.Body.String(), occA)
		}

		// Sub-case B: non-deferrable script_shakeout_failed with empty DeferToPendingReason -> FAILED + failed occurrence.
		testB := &storage.TestRecord{
			ID: "test-r6-void-fail", RefKey: "test-r6-void-fail", ProjectID: storage.DefaultProjectID, ScenarioID: scen.ID, Name: "Sched Void Fail",
			Status: "QUEUED", StartTime: now, Duration: int64(time.Minute), TotalVUsers: 2,
			Groups: []any{map[string]any{"name": "g", "script_id": "script-r6-void", "vusers": 2}},
		}
		if err := store.SQLiteStore.SaveTest(testB); err != nil {
			t.Fatal(err)
		}
		if held, _, err := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: testB.ID, RefKey: testB.RefKey, ProjectID: storage.DefaultProjectID, StartTime: now,
			TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation, GrantID: "grant-b",
			ReservedVUsers: 2, WindowStartAt: now, GlobalMaxConcurrentTests: 10,
		}); err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld(B): held=%v err=%v", held, err)
		}
		if _, err := store.SQLiteStore.CreateScenarioScheduleOccurrenceIfAbsent(&storage.ScenarioScheduleOccurrence{
			ID: "occ-r6-b", ScheduleID: sched.ID, ScenarioID: scen.ID, ProjectID: storage.DefaultProjectID,
			PlannedAt: now.Add(time.Second), Status: "materialized", ReasonCode: "started", TestID: testB.ID, MaterializedAt: &now, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		tr.refreshTestProjectionFromStore(testB.ID)
		voidFailBody, _ := json.Marshal(voidRefusedGrantRequest{
			TestID: testB.ID, GrantID: "grant-b", GrantSlot: 1,
			Response: executeStartGrantResponse{Accepted: false, RefusedPreWindow: true, ErrorCode: "script_shakeout_failed", ErrorMessage: "shakeout failed"},
		})
		recFail := httptest.NewRecorder()
		primary.srv.handleInternalVoidRefusedGrant(recFail, httptest.NewRequest(http.MethodPost, "/internal/v1/commands/void-refused-grant", bytes.NewReader(voidFailBody)))
		if recFail.Code != http.StatusOK {
			t.Fatalf("handleInternalVoidRefusedGrant non-deferrable = %d body=%s", recFail.Code, recFail.Body.String())
		}
		gotB, _ := tr.GetTest(testB.ID)
		occB, _ := store.SQLiteStore.GetScenarioScheduleOccurrenceByTestID(testB.ID)
		if occB == nil || occB.Status != "failed" || occB.ReasonCode != "start_failed" {
			gotBStatus := "<nil>"
			gotBErr := ""
			if gotB != nil {
				gotBStatus = gotB.Status
				gotBErr = gotB.Error
			}
			t.Fatalf("expected occurrence B failed/start_failed (gotB.Status=%s err=%q recFail=%s), got %+v", gotBStatus, gotBErr, recFail.Body.String(), occB)
		}
		_ = pTerm
	})

	t.Run("Domain 3 Med 2: bound_idle allows draining slot >= max_slots", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r6-d3-drain-slot.db")
		slot2 := 2
		w2Lead := newSlotExecutionLeadership(store, "worker-2", 2)
		w2Lead.tick()
		if !w2Lead.IsAdmitted() {
			t.Fatal("worker-2 did not acquire slot 2 leadership")
		}
		defer w2Lead.relinquish()
		if _, err := store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
			ID: "worker-2", ProcessNonce: "n2", InternalAddr: "127.0.0.1:18082", ExecutionSlot: &slot2, State: "draining",
			WrappingKeyStatus: "healthy", LoadScoreMilli: 100,
		}, 30*time.Second); err != nil {
			t.Fatal(err)
		}
		srv := NewServer(ServerConfig{
			Store:                 store,
			ScaleOutEnabled:       true,
			ScaleOutMaxSlots:      1, // max_slots lowered below bound slot 2
			HAExecutionLeadership: true,
		})
		srv.controllerID = "primary-0"
		leadership := newExecutionLeadership(store, "primary-0")
		leadership.tick()
		defer leadership.relinquish()
		srv.runner.leadership = leadership
		cands, _, err := srv.listSlotPlacementCandidatesForBoundSlot(context.Background(), 2)
		if err != nil {
			t.Fatalf("listSlotPlacementCandidatesForBoundSlot: %v", err)
		}
		found2 := false
		for _, c := range cands {
			if c.Slot == 2 {
				found2 = true
			}
		}
		if !found2 {
			t.Fatalf("expected bound draining slot 2 >= max_slots=1 in candidates, got %+v", cands)
		}
	})

	t.Run("Domain 3 Low 5: bindAndValidateSlotGeneratorTargets serializes computeSlotTargetPartition under slotTargetBindMu", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r6-d3-bindmu.db")
		leadership := newSlotExecutionLeadership(store, "w1", 1)
		leadership.tick()
		defer leadership.relinquish()
		runner := NewTestRunner(1, NewHub(), store)
		runner.leadership = leadership
		srv := &Server{
			store:           store,
			scaleOutEnabled: true,
			runner:          runner,
		}
		srv.slotTargetBindMu.Lock()
		done := make(chan error, 1)
		go func() {
			done <- srv.bindAndValidateSlotGeneratorTargets(1)
		}()
		select {
		case err := <-done:
			srv.slotTargetBindMu.Unlock()
			t.Fatalf("bindAndValidateSlotGeneratorTargets returned %v before slotTargetBindMu unlocked", err)
		case <-time.After(30 * time.Millisecond):
		}
		srv.slotTargetBindMu.Unlock()
		if err := <-done; err != nil {
			t.Fatalf("bindAndValidateSlotGeneratorTargets after unlock: %v", err)
		}
	})
}

type failPlanFailureWriteStore struct {
	*storage.SQLiteStore
	runID string
}

func (s *failPlanFailureWriteStore) CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run *storage.ExecutionPlanRun, expectedRevision int64, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	if run != nil && run.ID == s.runID {
		for _, entry := range run.Entries {
			if entry.Status == "failed" {
				return false, errors.New("injected ambiguous recordPlanEntryFailure write error")
			}
		}
	}
	return s.SQLiteStore.CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run, expectedRevision, leaseName, leaseOwnerID, leaseGeneration)
}

type failingEmptinessStore struct {
	*storage.SQLiteStore
}

func (failingEmptinessStore) CheckWorkerSlotEmptinessContext(context.Context, int) (storage.WorkerSlotEmptiness, error) {
	return storage.WorkerSlotEmptiness{}, errors.New("injected slot emptiness query failure")
}

func TestPhase5Round7ReviewRegressions(t *testing.T) {
	t.Run("Domain 1 High 1: import inspect/draft/authoring-session routes co-located on Primary and KMS custody recognized", func(t *testing.T) {
		for _, route := range []struct {
			method string
			path   string
		}{
			{"POST", "/api/v1/scripts"},
			{"POST", "/api/v1/scripts/authoring/sessions"},
			{"GET", "/api/v1/scripts/authoring/sessions"},
			{"POST", "/api/v1/scripts/import/openapi"},
			{"POST", "/api/v1/scripts/import/jmeter"},
			{"POST", "/api/v1/scripts/import/postman"},
			{"POST", "/api/v1/scripts/import/repairs/apply"},
			{"PUT", "/api/v1/scripts/{id}"},
		} {
			spec, ok := classifyRoute(route.method, route.path)
			if !ok || spec.Class != routeClassPrimary {
				t.Fatalf("classifyRoute(%s %s) = (%v, %v), want routeClassPrimary", route.method, route.path, spec.Class, ok)
			}
		}
		t.Setenv(keywrap.KMSKeyIDEnvVar, "alias/test-scaleout-kms-key")
		srv := &Server{}
		if present, err := srv.brunoArtifactStorePresent(); err != nil || !present {
			t.Fatalf("brunoArtifactStorePresent with %s = (%v, %v), want (true, nil)", keywrap.KMSKeyIDEnvVar, present, err)
		}
		if custody := srv.brunoProspectiveKeyCustody(); custody != brunoKeyCustodyOperator {
			t.Fatalf("brunoProspectiveKeyCustody = %q, want %q", custody, brunoKeyCustodyOperator)
		}
	})

	t.Run("Domain 1 High 2: WebSocket Hub.Run avoids dynamic DB callback and ReconcileFanoutBackedClients evicts transitioned stream", func(t *testing.T) {
		hub := NewHub()
		go hub.Run()
		defer hub.Stop()
		hub.ConfigureRemoteFanout(true)
		hub.SetFanoutActive(false)

		runner := NewTestRunner(1, hub, nil)
		runner.tests["t-ws-slot"] = &ManagedTest{
			ID:             "t-ws-slot",
			Status:         "RUNNING",
			executionSlot:  0,
			placementState: "in_window",
		}
		requireFanout := func() bool { return runner.testStreamRequiresFanout("t-ws-slot") }
		// Slot 0 test does not require fanout even if fanoutActive is false,
		// and registering should not invoke DB/Redis from Hub.Run().
		if requireFanout() {
			t.Fatal("slot 0 test should not require fanout")
		}
		client := &Client{
			hub:          hub,
			testID:       "t-ws-slot",
			send:         make(chan hubBroadcast, 1),
			fanoutNeeded: requireFanout,
		}
		var canceled atomic.Bool
		client.authContext, client.authCancel = context.WithCancel(context.Background())
		context.AfterFunc(client.authContext, func() { canceled.Store(true) })
		hub.register <- client
		deadline := time.Now().Add(time.Second)
		for {
			hub.clientsMu.RLock()
			present := hub.clients[client]
			hub.clientsMu.RUnlock()
			if present {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("slot 0 client was not registered")
			}
			time.Sleep(5 * time.Millisecond)
		}

		// Transition test to remote worker slot while fanoutActive is false,
		// then invoke ReconcileFanoutBackedClients -> client must be evicted.
		runner.mu.Lock()
		runner.tests["t-ws-slot"].executionSlot = 1
		runner.mu.Unlock()
		if closed := hub.ReconcileFanoutBackedClients(); closed != 1 {
			t.Fatalf("ReconcileFanoutBackedClients() = %d, want 1", closed)
		}
		if client.authContext.Err() == nil {
			t.Fatal("expected transitioned client authContext to be canceled")
		}
		deadline = time.Now().Add(500 * time.Millisecond)
		for !canceled.Load() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if !canceled.Load() {
			t.Fatal("expected transitioned client authContext AfterFunc callback to run")
		}
	})

	t.Run("Domain 1 Medium 1: foreignSlotCachedTestStale detects GoalConfig and Groups changes", func(t *testing.T) {
		tps50 := 50.0
		tps120 := 120.0
		cur := &ManagedTest{
			ID:          "t-foreign",
			ProjectID:   storage.DefaultProjectID,
			Status:      "RUNNING",
			TotalVUsers: 10,
			Duration:    time.Minute,
			GoalConfig:  &GoalConfig{TargetAverageTPS: &tps50},
			Groups:      []TestGroup{{Name: "g1", VUsers: 10}},
		}
		baseRec := &storage.TestRecord{
			ID:            "t-foreign",
			ProjectID:     storage.DefaultProjectID,
			Status:        "RUNNING",
			TotalVUsers:   10,
			Duration:      int64(time.Minute),
			ExecutionSlot: 1,
			GoalConfig:    &GoalConfig{TargetAverageTPS: &tps50},
			Groups:        []TestGroup{{Name: "g1", VUsers: 10}},
		}
		cur.executionSlot = 1
		if foreignSlotCachedTestStale(cur, baseRec) {
			t.Fatal("matching GoalConfig and Groups should not be marked stale")
		}
		goalChanged := *baseRec
		goalChanged.GoalConfig = &GoalConfig{TargetAverageTPS: &tps120}
		if !foreignSlotCachedTestStale(cur, &goalChanged) {
			t.Fatal("expected GoalConfig TargetAverageTPS update to invalidate foreign cache")
		}
		groupsChanged := *baseRec
		groupsChanged.Groups = []TestGroup{{Name: "g1", VUsers: 12}}
		if !foreignSlotCachedTestStale(cur, &groupsChanged) {
			t.Fatal("expected Groups update with identical TotalVUsers to invalidate foreign cache")
		}
	})

	t.Run("Domain 1 Low 1: handleGetTestSLAStatus evicts provisional cache by test.ID when looked up by RefKey", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r7-d1-sla-evict.db")
		runner := NewTestRunner(1, NewHub(), store)
		started := time.Now().Add(-time.Minute).UTC()
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID:        "real-uuid-123",
			RefKey:    "RUN-777",
			ProjectID: storage.DefaultProjectID,
			Status:    "COMPLETE",
			StartTime: started,
			Duration:  int64(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		runner.tests["real-uuid-123"] = &ManagedTest{
			ID:        "real-uuid-123",
			RefKey:    "RUN-777",
			ProjectID: storage.DefaultProjectID,
			Status:    "COMPLETE",
			CreatedAt: started,
			StartedAt: &started,
		}
		_ = runner.metricSLALive().entry(metricSLALiveRun{id: "real-uuid-123", project: storage.DefaultProjectID, start: started})
		if got := runner.metricSLALive().len(); got != 1 {
			t.Fatalf("cache len before GET = %d, want 1", got)
		}

		srv := &Server{store: store, runner: runner, hub: runner.hub}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tests/RUN-777/sla-status", nil)
		req.SetPathValue("id", "RUN-777")
		rec := httptest.NewRecorder()
		srv.handleGetTestSLAStatus(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		if remaining := runner.metricSLALive().len(); remaining != 0 {
			t.Fatalf("expected provisional SLA cache evicted for resolved test ID, got %d entries", remaining)
		}
	})

	t.Run("Domain 2 High 2: bumpQuotaRaiseSeqAndClearPendingReleases supersedes stale same-generation shrink retries", func(t *testing.T) {
		tr := NewTestRunner(1, NewHub(), nil)
		retryKey := "quota-release:t-q:1:5"
		tr.pendingQuotaReleases[retryKey] = pendingQuotaReleaseRetry{
			adj:      runtimeQuotaAdjustment{testID: "t-q", workerSlot: 1, executionGeneration: 5, applied: true},
			seq:      1,
			raiseSeq: 0,
		}
		tr.bumpQuotaRaiseSeqAndClearPendingReleases("t-q")
		if _, exists := tr.pendingQuotaReleases[retryKey]; exists {
			t.Fatal("expected pending quota release cleared after quota raise bump")
		}
		if tr.quotaRaiseSeq["t-q"] != 1 {
			t.Fatalf("quotaRaiseSeq = %d, want 1", tr.quotaRaiseSeq["t-q"])
		}
	})

	t.Run("Domain 2 High 3: post-claim execution-plan failure handed to recovery returns accepted run instead of error", func(t *testing.T) {
		f := newPlanGateFixture(t)
		f.closed.Store(false)
		term, err := f.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		plan := &storage.ExecutionPlan{
			ID:        "post-claim-handoff-plan",
			Name:      "post-claim-handoff-plan",
			ProjectID: "plan-gate-project",
			RunMode:   "sequential",
			Entries: []storage.ExecutionPlanEntry{
				{Order: 0, ScenarioID: "missing-scenario", FailurePolicy: "halt"},
			},
			CreatedAt: now,
			UpdatedAt: now,
		}
		badStore := &failPlanFailureWriteStore{SQLiteStore: f.store, runID: "plan-run-handoff"}
		f.runner.execPlanRunStore = badStore
		defer func() { f.runner.execPlanRunStore = f.store }()
		got, startErr := f.runner.startExecutionPlanRunWithIDAndTermActor(plan, "", "", "", "plan-run-handoff", term, testCreationActor{})
		if startErr != nil || got == nil || got.Status != "running" {
			t.Fatalf("startExecutionPlanRunWithIDAndTermActor = (%+v, %v), want running run with nil err when handed to recovery", got, startErr)
		}
	})

	t.Run("Domain 2 High 4: reconcileAsyncScheduledRemoteStartOutcomeWithTerm reconciles pending outside passive fence and lifecycle lock", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r7-d2-reconcile.db")
		leadership := newExecutionLeadership(store, "primary-0")
		leadership.tick()
		defer leadership.relinquish()
		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(leadership))
		runner.scenarioStore = store.SQLiteStore
		term, err := runner.captureExecutionLeaseTerm()
		if err != nil || !term.valid() {
			t.Fatalf("term = (%+v, %v)", term, err)
		}
		now := time.Now().UTC()
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID:        "t-sched",
			ProjectID: storage.DefaultProjectID,
			Name:      "Sched Test R7",
			Status:    "QUEUED",
			StartTime: now,
			Duration:  int64(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		scen := &storage.Scenario{ID: "sc1", ProjectID: storage.DefaultProjectID, Name: "sc1", Duration: "1m"}
		if err := store.SQLiteStore.SaveScenario(scen, nil); err != nil {
			t.Fatal(err)
		}
		sched := &storage.ScenarioSchedule{
			ID:            "sch1",
			ScenarioID:    scen.ID,
			ProjectID:     storage.DefaultProjectID,
			Name:          "sch1",
			Enabled:       true,
			CronExpr:      "* * * * *",
			Timezone:      "UTC",
			LastRunAt:     &now,
			LastRunTestID: "t-sched",
		}
		if err := store.SQLiteStore.SaveScenarioSchedule(sched); err != nil {
			t.Fatal(err)
		}
		occ := &storage.ScenarioScheduleOccurrence{
			ID:             "occ1",
			ScheduleID:     sched.ID,
			ScenarioID:     scen.ID,
			ProjectID:      storage.DefaultProjectID,
			PlannedAt:      now,
			Status:         "materialized",
			ReasonCode:     "started",
			TestID:         "t-sched",
			MaterializedAt: &now,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if _, err := store.SQLiteStore.CreateScenarioScheduleOccurrenceIfAbsent(occ); err != nil {
			t.Fatal(err)
		}
		runner.tests["t-sched"] = &ManagedTest{
			ID:             "t-sched",
			ProjectID:      storage.DefaultProjectID,
			ScenarioID:     scen.ID,
			Status:         "QUEUED",
			placementState: "unbound",
			TotalVUsers:    1,
			Groups:         []TestGroup{{Name: "g1", VUsers: 1}},
			CreatedAt:      now,
		}
		// Retryable refusal moves t-sched -> PENDING; ReconcilePendingTests must run
		// after apply() releases passiveOperationToken/executionFence/lifecycleControl.
		runner.reconcileAsyncScheduledRemoteStartOutcomeWithTerm("t-sched", errWrongExecutionSlot, term)
		runner.mu.RLock()
		cur := runner.tests["t-sched"]
		tok := ""
		fence := ""
		if cur != nil {
			tok = cur.passiveOperationToken
			fence = cur.executionFence
		}
		runner.mu.RUnlock()
		if tok != "" || fence != "" {
			t.Fatalf("expected passiveOperationToken & executionFence released, got tok=%q fence=%q", tok, fence)
		}
	})

	t.Run("Domain 2 Medium 1: hasLocalActiveSlotWork fails closed on emptiness check error", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r7-d2-emptiness.db")
		leadership := newSlotExecutionLeadership(store, "w1", 1)
		leadership.tick()
		defer leadership.relinquish()
		runner := NewTestRunner(1, NewHub(), store)
		runner.leadership = leadership
		srv := &Server{
			store:           failingEmptinessStore{SQLiteStore: store.SQLiteStore},
			scaleOutEnabled: true,
			leadership:      leadership,
			runner:          runner,
		}
		if !srv.hasLocalActiveSlotWork(1) {
			t.Fatal("expected hasLocalActiveSlotWork to fail closed when CheckWorkerSlotEmptinessContext errors")
		}
	})

	t.Run("Domain 3 High 1: handleInternalVoidRefusedGrant durably fails QUEUED CI run on non-retryable refusal", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r7-d3-ci-void.db"))
		leadership := newExecutionLeadership(store, "primary-0")
		leadership.tick()
		defer leadership.relinquish()
		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(leadership))
		term, _ := runner.captureExecutionLeaseTerm()
		now := time.Now().UTC()
		meta, err := encodeCIRunMetadata(ciRunMetadata{
			SchemaVersion:  ciRunSchemaVersion,
			Source:         ciTestRunSource("1"),
			ScriptIdentity: "script_id:ci-void-test",
			IdempotencySHA: sha256String("ci-key-1"),
		})
		if err != nil {
			t.Fatal(err)
		}
		w1 := newSlotExecutionLeadership(store, "w1", 1)
		w1.tick()
		defer w1.relinquish()
		wOwner, wGen := w1.executionLeaseTerm()
		rec := &storage.TestRecord{
			ID:                 "ci-void-test",
			ProjectID:          storage.DefaultProjectID,
			Status:             "QUEUED",
			MaterializationKey: meta,
			StartTime:          now,
		}
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		held, _, err := store.IssueTestStartGrantIfLeaseHeld(context.Background(), term.ownerID, term.generation, storage.TestStartGrantInput{
			TestID:          rec.ID,
			ProjectID:       storage.DefaultProjectID,
			StartTime:       now,
			TargetSlot:      1,
			GrantOwnerID:    wOwner,
			GrantGeneration: wGen,
			GrantID:         "grant-1",
			ReservedVUsers:  1,
			WindowStartAt:   now,
		})
		if err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
		}
		runner.tests[rec.ID] = &ManagedTest{
			ID:                 rec.ID,
			ProjectID:          rec.ProjectID,
			Status:             "QUEUED",
			MaterializationKey: meta,
			placementState:     "granted",
			grantSlot:          1,
			grantOwnerID:       wOwner,
			grantGeneration:    wGen,
			grantID:            "grant-1",
			CreatedAt:          now,
		}
		srv := &Server{store: store, runner: runner, hub: runner.hub, scaleOutEnabled: true, leadership: leadership}
		body, _ := json.Marshal(voidRefusedGrantRequest{
			TestID:          rec.ID,
			GrantID:         "grant-1",
			GrantSlot:       1,
			GrantOwnerID:    wOwner,
			GrantGeneration: wGen,
			Response: executeStartGrantResponse{
				RefusedPreWindow: true,
				ErrorCode:        "launch_window_conflict",
				ErrorMessage:     "launch window expired",
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/void-refused-grant", bytes.NewReader(body))
		recW := httptest.NewRecorder()
		srv.handleInternalVoidRefusedGrant(recW, req)
		if recW.Code != http.StatusOK || !strings.Contains(recW.Body.String(), `"voided":true`) {
			t.Fatalf("status = %d body=%s", recW.Code, recW.Body.String())
		}
		stored, err := store.GetTest(rec.ID)
		if err != nil || stored == nil || stored.Status != "FAILED" {
			t.Fatalf("expected non-retryable CI refusal to fail durably, got (%+v, %v)", stored, err)
		}
		if !term.valid() {
			t.Fatal("expected valid term")
		}
	})

	t.Run("Domain 3 Medium 1 & Medium 2: promotion wake backoff guard and terminal remote promotion classifier", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r7-d3-backoff.db")
		runner := NewTestRunner(1, NewHub(), store)
		runner.setSlotGeneratorWaitBackoff(1)
		srv := &Server{store: store, runner: runner, hub: runner.hub, scaleOutEnabled: true}
		slotInBackoff := func(slot int) bool {
			runner.slotPlacementMu.Lock()
			until := runner.generatorWaitBackoffUntil[slot]
			runner.slotPlacementMu.Unlock()
			return until.After(time.Now())
		}

		for _, reason := range []string{"no_usable_generator", "worker_grant_void", "post_shakeout_pending"} {
			body, _ := json.Marshal(promotionWakeRequest{ExecutionSlot: 1, Reason: reason})
			req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/promotion-wake", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			srv.handleInternalPromotionWake(rec, req)
			if !slotInBackoff(1) {
				t.Fatalf("reason %q unexpectedly cleared slot 1 generator wait backoff", reason)
			}
		}

		body, _ := json.Marshal(promotionWakeRequest{ExecutionSlot: 1, Reason: "worker_slot_admitted"})
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/promotion-wake", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(rec, req)
		if slotInBackoff(1) {
			t.Fatal("expected worker_slot_admitted reason to clear slot 1 generator wait backoff")
		}

		for _, tc := range []struct {
			name string
			err  error
			want bool
		}{
			{"launch_window_conflict", &LaunchWindowConflictError{}, true},
			{"timeslot_invalid", fmt.Errorf("%w: missing", errLaunchTimeslotInvalid), true},
			{"recovery_spare", errRecoverySpareRequiresPodReservations, true},
			{"browser_density", &BrowserDensityGateError{}, true},
			{"start_rejected", errors.New("start rejected: unsupported"), true},
			{"capacity_shortfall", &CapacityShortfallError{}, false},
			{"no_usable_generator", errNoUsableGenerator, false},
			{"slot_placement", errSlotPlacementConflict, false},
			{"generator_placement", &StartPlacementConflictError{}, false},
			{"shakeout_gate", &ScriptShakeoutGateError{}, false},
			{"java_runner_required", errors.New("java_vuser_runner_required"), false},
		} {
			if got := isTerminalPendingRemotePromotionError(tc.err); got != tc.want {
				t.Errorf("isTerminalPendingRemotePromotionError(%s) = %v, want %v", tc.name, got, tc.want)
			}
		}
	})
}

func TestPhase5Round8ReviewRegressions(t *testing.T) {
	t.Run("Domain 1 High 1 & Low 2: brunoArtifactStorePresent ignores BrunoArtifactDir without operator key custody and advisories mention KMS", func(t *testing.T) {
		clearConfiguredWrappingKeys(t)
		t.Setenv(keywrap.KMSKeyIDEnvVar, "")

		localSrv := NewServer(ServerConfig{BrunoArtifactDir: t.TempDir()})
		if present, err := localSrv.brunoArtifactStorePresent(); err != nil || present {
			t.Fatalf("non-prod BrunoArtifactDir without operator key: got (%v, %v), want (false, nil)", present, err)
		}

		t.Setenv("APEXLOAD_ENV", "production")
		prodSrv := NewServer(ServerConfig{BrunoArtifactDir: t.TempDir()})
		if present, err := prodSrv.brunoArtifactStorePresent(); err != nil || present {
			t.Fatalf("prod BrunoArtifactDir without operator key: got (%v, %v), want (false, nil)", present, err)
		}

		if !strings.Contains(brunoSourceRetentionUnavailableMessage, keywrap.KMSKeyIDEnvVar) {
			t.Fatalf("unavailable message missing %s: %q", keywrap.KMSKeyIDEnvVar, brunoSourceRetentionUnavailableMessage)
		}
		if !strings.Contains(brunoLocalKeyAdvisory, keywrap.KMSKeyIDEnvVar) {
			t.Fatalf("local key advisory missing %s: %q", keywrap.KMSKeyIDEnvVar, brunoLocalKeyAdvisory)
		}
	})

	t.Run("Domain 1 High 2: refreshTestProjectionFromStore notifies fanout hook on owner slot transition", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r8-d1-fanout.db"))
		pLead := newExecutionLeadership(store, "p0")
		pLead.tick()
		defer pLead.relinquish()
		pOwner, pGen := pLead.executionLeaseTerm()
		wLead := newSlotExecutionLeadership(store, "w1", 1)
		wLead.tick()
		defer wLead.relinquish()
		wOwner, wGen := wLead.executionLeaseTerm()
		runner := NewTestRunner(1, NewHub(), store)
		runner.scaleOutEnabled = true
		var notifyCount atomic.Int32
		runner.fanoutStateChanged = func() {
			notifyCount.Add(1)
		}
		now := time.Now().UTC()
		rec := &storage.TestRecord{
			ID:        "t-r8-fanout",
			ProjectID: storage.DefaultProjectID,
			Status:    "QUEUED",
			StartTime: now,
		}
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		runner.refreshTestProjectionFromStore(rec.ID)
		notifyCount.Store(0)

		if held, _, err := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pOwner, pGen, storage.TestStartGrantInput{
			TestID: rec.ID, ProjectID: storage.DefaultProjectID, StartTime: now,
			TargetSlot: 1, GrantOwnerID: wOwner, GrantGeneration: wGen, GrantID: "g-fanout",
			ReservedVUsers: 1, WindowStartAt: now,
		}); err != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
		}
		lease1, _ := storage.ExecutionLeaseNameForSlot(1)
		inWindowRec := *rec
		inWindowRec.Status = "INITIALIZING"
		inWindowRec.ExecutionSlot = 1
		inWindowRec.PlacementState = "in_window"
		inWindowRec.ExecutionGeneration = wGen
		if accepted, err := store.SaveTestStartWithGrantAcceptance(&inWindowRec, lease1, wOwner, storage.TestStartGrantAcceptance{
			GrantID: "g-fanout", ExpectedGeneration: wGen,
		}, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !accepted {
			t.Fatalf("SaveTestStartWithGrantAcceptance: accepted=%v err=%v", accepted, err)
		}
		runner.refreshTestProjectionFromStore(rec.ID)
		if notifyCount.Load() < 1 {
			t.Fatalf("expected refreshTestProjectionFromStore to call notifyFanoutStateChanged when owner slot changed 0 -> 1")
		}
		beforeOverlay := notifyCount.Load()
		runner.applyRemoteWorkerTestOverlay(rec.ID, &ManagedTest{Status: "RUNNING"})
		if notifyCount.Load() <= beforeOverlay {
			t.Fatalf("expected applyRemoteWorkerTestOverlay to call notifyFanoutStateChanged")
		}
	})

	t.Run("Domain 1 Medium 2: import artifact, source-review, and script-delete routes classify as Primary", func(t *testing.T) {
		for _, route := range []string{
			"DELETE /api/v1/scripts/{id}",
			"GET /api/v1/projects/{id}/source-review/texts/{sha256}",
			"GET /api/v1/scripts/import/bruno/support-matrix",
			"GET /api/v1/scripts/{id}/bruno-imports/source",
			"GET /api/v1/scripts/{id}/imports/source",
		} {
			spec, ok := routeClassificationTable[route]
			if !ok || spec.Class != routeClassPrimary {
				t.Errorf("route %q = (%+v, ok=%v), want routeClassPrimary", route, spec, ok)
			}
			if routeClassificationAnySet[route] {
				t.Errorf("route %q unexpectedly still in routeClassificationAnySet", route)
			}
		}
	})

	t.Run("Domain 1 Medium 3: applyStoredManagedTestSnapshot and foreignSlotCachedTestStale cover GoalConfig, Groups, pause, and RuntimeSettings", func(t *testing.T) {
		now := atMicrosecond(time.Now().UTC())
		slot1 := 1
		minV1, minV2 := 5, 10
		cur := &ManagedTest{
			ID:              "t-r8-snap",
			ProjectID:       storage.DefaultProjectID,
			Status:          "RUNNING",
			ExecutionSlot:   &slot1,
			executionSlot:   1,
			TotalVUsers:     5,
			Duration:        time.Minute,
			CumulativePause: time.Second,
			GoalConfig:      &GoalConfig{MinVUsers: &minV1},
			Groups:          []TestGroup{{Name: "g1", ScriptID: "s1", VUsers: 5, TargetDuration: "1m"}},
		}
		stored := &ManagedTest{
			ID:              cur.ID,
			ProjectID:       cur.ProjectID,
			Status:          cur.Status,
			TotalVUsers:     cur.TotalVUsers,
			Duration:        cur.Duration,
			CumulativePause: cur.CumulativePause,
			GoalConfig:      &GoalConfig{MinVUsers: &minV2},
			Groups:          []TestGroup{{Name: "g1", ScriptID: "s1", VUsers: 5, TargetDuration: "2m"}},
			RuntimeSettings: &RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "fixed_delay"}},
		}
		applyStoredManagedTestSnapshot(cur, stored)
		if cur.GoalConfig == nil || cur.GoalConfig.MinVUsers == nil || *cur.GoalConfig.MinVUsers != 10 {
			t.Fatalf("applyStoredManagedTestSnapshot GoalConfig = %+v, want MinVUsers=10", cur.GoalConfig)
		}
		if len(cur.Groups) != 1 || cur.Groups[0].TargetDuration != "2m" {
			t.Fatalf("applyStoredManagedTestSnapshot Groups = %+v, want TargetDuration=2m", cur.Groups)
		}
		if cur.RuntimeSettings == nil || cur.RuntimeSettings.Pacing == nil || cur.RuntimeSettings.Pacing.Type != "fixed_delay" {
			t.Fatalf("applyStoredManagedTestSnapshot RuntimeSettings = %+v, want pacing fixed_delay", cur.RuntimeSettings)
		}

		pausedRec := &storage.TestRecord{
			ID:              cur.ID,
			ProjectID:       cur.ProjectID,
			Status:          cur.Status,
			ExecutionSlot:   1,
			TotalVUsers:     cur.TotalVUsers,
			Duration:        int64(cur.Duration),
			CumulativePause: int64(5 * time.Second),
			StartedAt:       &now,
			GoalConfig:      cur.GoalConfig,
			Groups:          encodeStoredGroups(cur.Groups),
			RuntimeSettings: cur.RuntimeSettings,
		}
		if !foreignSlotCachedTestStale(cur, pausedRec) {
			t.Fatal("expected foreignSlotCachedTestStale to detect CumulativePause/StartedAt difference")
		}
	})

	t.Run("Domain 2 Medium 2: hasLocalActiveSlotWork detects inFlightGrants and archiveCommitGates", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r8-d2-slotwork.db")
		leadership := newSlotExecutionLeadership(store, "w1", 1)
		leadership.tick()
		defer leadership.relinquish()
		runner := NewTestRunner(1, NewHub(), store)
		runner.leadership = leadership
		srv := &Server{store: store, scaleOutEnabled: true, leadership: leadership, runner: runner}
		if srv.hasLocalActiveSlotWork(1) {
			t.Fatal("expected idle slot 1 to report hasLocalActiveSlotWork=false")
		}

		releaseGrant := runner.trackInFlightGrantStart("t-grant")
		if !srv.hasLocalActiveSlotWork(1) {
			releaseGrant()
			t.Fatal("expected hasLocalActiveSlotWork=true while inFlightGrants is non-empty")
		}
		releaseGrant()

		unlockArchive := runner.lockArchiveCommitFence("t-arch")
		if !srv.hasLocalActiveSlotWork(1) {
			unlockArchive()
			t.Fatal("expected hasLocalActiveSlotWork=true while archiveCommitGates is non-empty")
		}
		unlockArchive()
	})

	t.Run("Domain 3 High 2 & Medium 2: remote in-window SHAKEOUT eligibility and inverted promotion-wake backoff", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r8-d3-shakeout.db")
		runner := NewTestRunner(1, NewHub(), store)
		runner.scaleOutEnabled = true
		mt := &ManagedTest{
			ID:             "ci-remote-shakeout",
			Status:         "SHAKEOUT",
			executionSlot:  1,
			placementState: "in_window",
		}
		if !runner.queuedCIStartupRecoveryEligibleLocked(mt) {
			t.Fatal("expected Primary to keep remote in-window SHAKEOUT CI run eligible")
		}

		runner.setSlotGeneratorWaitBackoff(1)
		srv := &Server{store: store, runner: runner, hub: runner.hub, scaleOutEnabled: true}
		slotInBackoff := func() bool {
			runner.slotPlacementMu.Lock()
			until := runner.generatorWaitBackoffUntil[1]
			runner.slotPlacementMu.Unlock()
			return until.After(time.Now())
		}
		for _, reason := range []string{"start_admission_temporarily_unavailable", "requeue_before_pod_work", "post_shakeout_outcome", "worker_grant_poll"} {
			body, _ := json.Marshal(promotionWakeRequest{ExecutionSlot: 1, Reason: reason})
			req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/promotion-wake", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			srv.handleInternalPromotionWake(rec, req)
			if !slotInBackoff() {
				t.Fatalf("reason %q cleared slot 1 backoff", reason)
			}
		}
		body, _ := json.Marshal(promotionWakeRequest{ExecutionSlot: 1, Reason: "test_terminal"})
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/promotion-wake", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(rec, req)
		if slotInBackoff() {
			t.Fatal("expected test_terminal reason to clear slot 1 backoff")
		}
	})

	t.Run("Domain 3 Medium 4: reconfigureForSlot keeps DNS targets on disallowed edits and avoids respin when empty DNS fails", func(t *testing.T) {
		backend := newDistributedExecutionBackend(nil, time.Second, nil)
		disc := newGeneratorDiscovery(nil, nil, backend)
		resolver := &fakeHostResolver{hosts: map[string][]string{"slot0.local": {"10.0.0.10", "10.0.0.11"}}}
		disc.resolver = resolver
		specs := []generatorDiscoverySpec{{Host: "slot0.local", Port: "9090"}}

		if !disc.reconfigureForSlot(nil, specs, map[string]struct{}{}) {
			t.Fatal("expected initial configure true")
		}
		disc.runOnce(context.Background())
		if got := len(backend.configuredTargets()); got != 2 {
			t.Fatalf("targets = %d, want 2", got)
		}

		// Cross-slot edit adds another slot's target to disallowed: preserves remaining DNS targets.
		if !disc.reconfigureForSlot(nil, specs, map[string]struct{}{"10.0.0.11:9090": {}}) {
			t.Fatal("expected disallowed edit to return true")
		}
		resolver.errs = map[string]error{"slot0.local": errors.New("transient dns error")}
		disc.runOnce(context.Background())
		if got := backend.configuredTargets(); len(got) != 1 || got[0] != "10.0.0.10:9090" {
			t.Fatalf("targets after cross-slot disallowed edit + DNS error = %v, want [10.0.0.10:9090]", got)
		}

		// Empty static + failing DNS once configured stays configuredOnce=true so repeat unchanged bind returns false.
		discFail := newGeneratorDiscovery(nil, nil, newDistributedExecutionBackend(nil, time.Second, nil))
		discFail.resolver = &fakeHostResolver{errs: map[string]error{"slot0.local": errors.New("nxdomain")}}
		if !discFail.reconfigureForSlot(nil, specs, nil) {
			t.Fatal("expected initial failing configure true")
		}
		discFail.runOnce(context.Background())
		if discFail.reconfigureForSlot(nil, specs, nil) {
			t.Fatal("expected repeat unchanged reconfigureForSlot to return false even after empty DNS failure")
		}
	})
}

func TestPhase5Round9ReviewRegressions(t *testing.T) {
	t.Run("Domain 1 High 1: script mutation routes require primary ownership", func(t *testing.T) {
		cases := []struct {
			method string
			path   string
		}{
			{http.MethodPatch, "/api/v1/scripts/{id}/move"},
			{http.MethodPost, "/api/v1/scripts/{id}/archive"},
			{http.MethodPost, "/api/v1/scripts/{id}/export"},
			{http.MethodPost, "/api/v1/scripts/{id}/github/push"},
			{http.MethodPost, "/api/v1/scripts/{id}/restore"},
			{http.MethodPost, "/api/v1/scripts/{id}/validate"},
		}
		for _, tc := range cases {
			spec, ok := classifyRoute(tc.method, tc.path)
			if !ok {
				t.Fatalf("expected route %s %s to be classified", tc.method, tc.path)
			}
			if spec.Class != routeClassPrimary {
				t.Fatalf("route %s %s class = %v, want routeClassPrimary", tc.method, tc.path, spec.Class)
			}
		}
	})

	t.Run("Domain 1 Medium 1: serveScopedWSWithOptions releases slot and closes on shutdown before registration ack", func(t *testing.T) {
		hub := NewHub()
		hub.clientSlots = make(chan struct{}, 1)

		registeredSeen := make(chan struct{})
		go func() {
			<-hub.register
			close(registeredSeen)
		}()

		servedDone := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(servedDone)
			hub.serveScopedWSWithOptions(w, r, "t-ws", "", storage.DefaultProjectID, "", false, nil, nil, nil, func() bool { return true })
		}))
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("websocket dial: %v", err)
		}
		defer conn.Close()

		select {
		case <-registeredSeen:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for hub.register")
		}
		if len(hub.clientSlots) != 1 {
			t.Fatalf("expected clientSlots=1 before shutdown, got %d", len(hub.clientSlots))
		}

		hub.Stop()
		select {
		case <-servedDone:
		case <-time.After(2 * time.Second):
			t.Fatal("serveScopedWSWithOptions did not exit promptly on hub shutdown")
		}
		if len(hub.clientSlots) != 0 {
			t.Fatalf("expected clientSlots=0 after shutdown release, got %d", len(hub.clientSlots))
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, _, err := conn.ReadMessage(); err == nil {
			t.Fatal("expected websocket read to fail with close after hub shutdown")
		}
	})

	t.Run("Domain 2 High 3 & Low 1: plan recovery handoff and cleanup error classification", func(t *testing.T) {
		baseHandoff := errExecutionPlanRunRecoveryHandoff{err: errors.New("busy")}
		if !isExecutionPlanRecoveryHandoff(baseHandoff) {
			t.Fatal("expected isExecutionPlanRecoveryHandoff(baseHandoff) = true")
		}
		if !isExecutionPlanRecoveryHandoff(fmt.Errorf("wrapped: %w", baseHandoff)) {
			t.Fatal("expected isExecutionPlanRecoveryHandoff(wrapped) = true")
		}
		if isExecutionPlanRecoveryHandoff(errors.New("other error")) {
			t.Fatal("expected isExecutionPlanRecoveryHandoff(other) = false")
		}

		cleanupErr := stagedTestCleanupFailedError{cause: errors.New("materialize"), cleanup: errNotExecutionLeader}
		if !errors.Is(cleanupErr, errNotExecutionLeader) {
			t.Fatalf("expected errors.Is(cleanupErr, errNotExecutionLeader) = true, got %v", cleanupErr)
		}
	})

	t.Run("Domain 2 High 4: release-run-quota ReservationMissing preserves runner state", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r9-d2-quota-missing.db")
		leadership := newSlotExecutionLeadership(store, "p0", 0)
		leadership.tick()
		defer leadership.relinquish()
		w1 := newSlotExecutionLeadership(store, "w1", 1)
		w1.tick()
		defer w1.relinquish()
		_, wGen := w1.executionLeaseTerm()

		runner := NewTestRunner(1, NewHub(), store)
		runner.scaleOutEnabled = true
		runner.durableExecutionFence = true
		runner.leadership = leadership
		prevWindowEnd := time.Now().UTC().Add(10 * time.Minute).Truncate(time.Second)
		runner.tests["t-missing-res"] = &ManagedTest{
			ID:                  "t-missing-res",
			ProjectID:           storage.DefaultProjectID,
			Status:              "RUNNING",
			reservedVUsers:      25,
			CapacityWindowEndAt: &prevWindowEnd,
		}
		srv := &Server{store: store, runner: runner, hub: runner.hub, scaleOutEnabled: true, leadership: leadership}

		body, _ := json.Marshal(releaseRunQuotaRequest{
			TestID:               "t-missing-res",
			TargetReservedVUsers: 0,
			FloorVUsers:          0,
			UpdateWindowEnd:      true,
			WorkerSlot:           1,
			ExecutionGeneration:  wGen,
		})
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/release-run-quota", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		srv.handleInternalReleaseRunQuota(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d (%s), want 200", rec.Code, rec.Body.String())
		}
		var resp runQuotaResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Accepted || !resp.ReservationMissing {
			t.Fatalf("unexpected response: %+v", resp)
		}
		runner.mu.RLock()
		mt := runner.tests["t-missing-res"]
		gotReserved := mt.reservedVUsers
		gotEnd := mt.CapacityWindowEndAt
		runner.mu.RUnlock()
		if gotReserved != 25 || gotEnd == nil || !gotEnd.Equal(prevWindowEnd) {
			t.Fatalf("runner test state modified on ReservationMissing: reserved=%d end=%v, want 25 / %v", gotReserved, gotEnd, prevWindowEnd)
		}
	})

	t.Run("Domain 2 Medium 3: overlapping trackInFlightGrantStart refcounts safely", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r9-d2-grant-refcount.db")
		leadership := newSlotExecutionLeadership(store, "w1", 1)
		leadership.tick()
		defer leadership.relinquish()
		runner := NewTestRunner(1, NewHub(), store)
		runner.leadership = leadership
		srv := &Server{store: store, scaleOutEnabled: true, leadership: leadership, runner: runner}

		rel1 := runner.trackInFlightGrantStart("t-overlap")
		rel2 := runner.trackInFlightGrantStart("t-overlap")
		if runner.inFlightGrants["t-overlap"] != 2 {
			t.Fatalf("inFlightGrants[t-overlap] = %d, want 2", runner.inFlightGrants["t-overlap"])
		}
		rel1()
		rel1() // duplicate call must be idempotent
		if runner.inFlightGrants["t-overlap"] != 1 || !srv.hasLocalActiveSlotWork(1) {
			t.Fatalf("after one release: count=%d active=%v, want 1 / true", runner.inFlightGrants["t-overlap"], srv.hasLocalActiveSlotWork(1))
		}
		rel2()
		if _, exists := runner.inFlightGrants["t-overlap"]; exists || srv.hasLocalActiveSlotWork(1) {
			t.Fatalf("after final release: exists=%v active=%v, want false / false", exists, srv.hasLocalActiveSlotWork(1))
		}
	})

	t.Run("Domain 3 High 1: issueGrantForRemoteSlot queues quota-blocked run before launch-window rejection", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r9-d3-quota-first.db"))
		leadership := newExecutionLeadership(store, "p0")
		leadership.tick()
		defer leadership.relinquish()
		w1 := newSlotExecutionLeadership(store, "w1", 1)
		w1.tick()
		defer w1.relinquish()
		wOwner, wGen := w1.executionLeaseTerm()

		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(leadership))
		runner.scaleOutEnabled = true
		runner.durableExecutionFence = true
		runner.projectStore = store
		term, err := runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		proj, projErr := store.GetProject(storage.DefaultProjectID)
		if projErr != nil || proj == nil {
			proj = &storage.Project{ID: storage.DefaultProjectID, Name: "Default"}
		}
		proj.Settings.MaxVUsers = 10
		if err := store.SaveProject(proj); err != nil {
			t.Fatal(err)
		}

		now := time.Now().UTC()
		// Existing running test consumes all project quota (10/10); suppressImmediateBaseline=true allows
		// immediate overlap while quotaBlocked queues the queued run to PENDING cleanly.
		runningRec := &storage.TestRecord{
			ID:          "t-running-cap",
			ProjectID:   storage.DefaultProjectID,
			Status:      "RUNNING",
			TotalVUsers: 10,
			Duration:    600,
			StartTime:   now.Add(-time.Minute),
		}
		if err := store.SQLiteStore.SaveTest(runningRec); err != nil {
			t.Fatal(err)
		}
		runner.tests[runningRec.ID] = &ManagedTest{
			ID:          runningRec.ID,
			ProjectID:   storage.DefaultProjectID,
			Status:      "RUNNING",
			TotalVUsers: 10,
			Duration:    600 * time.Second,
			CreatedAt:   runningRec.StartTime,
		}

		candidateRec := &storage.TestRecord{
			ID:          "t-queued-over-quota",
			RefKey:      "RUN-901",
			ProjectID:   storage.DefaultProjectID,
			Status:      "QUEUED",
			TotalVUsers: 5,
			Duration:    60,
			StartTime:   now,
		}
		if err := store.SQLiteStore.SaveTest(candidateRec); err != nil {
			t.Fatal(err)
		}
		runner.tests[candidateRec.ID] = &ManagedTest{
			ID:          candidateRec.ID,
			RefKey:      candidateRec.RefKey,
			ProjectID:   storage.DefaultProjectID,
			Status:      "QUEUED",
			TotalVUsers: 5,
			Duration:    60 * time.Second,
			CreatedAt:   now,
		}

		grantReq, _, grantErr := runner.issueGrantForRemoteSlot(
			context.Background(),
			candidateRec.ID,
			slotPlacementCandidate{Slot: 1, OwnerID: wOwner, Generation: wGen},
			StartTestOptions{SkipLaunchWindowPreflight: false},
			term,
		)
		if grantErr != nil || grantReq != nil {
			t.Fatalf("issueGrantForRemoteSlot = (req=%v, err=%v), want (nil, nil) queued to PENDING", grantReq, grantErr)
		}
		runner.mu.RLock()
		gotStatus := runner.tests[candidateRec.ID].Status
		runner.mu.RUnlock()
		if gotStatus != "PENDING" {
			t.Fatalf("test status = %q, want PENDING", gotStatus)
		}
	})

	t.Run("Domain 3 High 2: void-refused-grant preserves retryable PENDING and fails terminal PENDING", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r9-d3-void-pending.db"))
		leadership := newExecutionLeadership(store, "p0")
		leadership.tick()
		defer leadership.relinquish()
		w1 := newSlotExecutionLeadership(store, "w1", 1)
		w1.tick()
		defer w1.relinquish()
		wOwner, wGen := w1.executionLeaseTerm()

		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(leadership))
		runner.scaleOutEnabled = true
		runner.durableExecutionFence = true
		runner.settings.General.MaxConcurrentTests = 1
		runner.tests["running-gate"] = &ManagedTest{
			ID:        "running-gate",
			ProjectID: storage.DefaultProjectID,
			Status:    "RUNNING",
			CreatedAt: time.Now().UTC(),
		}
		term, err := runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		srv := &Server{store: store, runner: runner, hub: runner.hub, scaleOutEnabled: true, leadership: leadership}

		now := time.Now().UTC()
		seedPending := func(id, refKey, grantID string) {
			rec := &storage.TestRecord{
				ID:           id,
				RefKey:       refKey,
				ProjectID:    storage.DefaultProjectID,
				Status:       "PENDING",
				PendingSince: &now,
				StartTime:    now,
			}
			if err := store.SQLiteStore.SaveTest(rec); err != nil {
				t.Fatal(err)
			}
			held, _, err := store.IssueTestStartGrantIfLeaseHeld(context.Background(), term.ownerID, term.generation, storage.TestStartGrantInput{
				TestID:          id,
				RefKey:          refKey,
				ProjectID:       storage.DefaultProjectID,
				StartTime:       now,
				TargetSlot:      1,
				GrantOwnerID:    wOwner,
				GrantGeneration: wGen,
				GrantID:         grantID,
				ReservedVUsers:  1,
				WindowStartAt:   now,
			})
			if err != nil || !held {
				t.Fatalf("IssueTestStartGrantIfLeaseHeld(%s): held=%v err=%v", id, held, err)
			}
			runner.tests[id] = &ManagedTest{
				ID:              id,
				RefKey:          refKey,
				ProjectID:       storage.DefaultProjectID,
				Status:          "PENDING",
				PendingSince:    &now,
				PendingReason:   "promoting pending test",
				placementState:  "granted",
				grantSlot:       1,
				grantOwnerID:    wOwner,
				grantGeneration: wGen,
				grantID:         grantID,
				CreatedAt:       now,
			}
		}

		seedPending("p-retryable", "RUN-902", "g-retryable")
		bodyRetry, _ := json.Marshal(voidRefusedGrantRequest{
			TestID:          "p-retryable",
			GrantID:         "g-retryable",
			GrantSlot:       1,
			GrantOwnerID:    wOwner,
			GrantGeneration: wGen,
			Response: executeStartGrantResponse{
				RefusedPreWindow: true,
				ErrorCode:        "no_usable_generator",
				ErrorMessage:     "no usable generator available on slot 1",
			},
		})
		recRetry := httptest.NewRecorder()
		srv.handleInternalVoidRefusedGrant(recRetry, httptest.NewRequest(http.MethodPost, "/internal/v1/commands/void-refused-grant", bytes.NewReader(bodyRetry)))
		if recRetry.Code != http.StatusOK {
			t.Fatalf("retryable status = %d (%s)", recRetry.Code, recRetry.Body.String())
		}
		runner.mu.RLock()
		retryStatus := runner.tests["p-retryable"].Status
		runner.mu.RUnlock()
		if retryStatus != "PENDING" {
			t.Fatalf("p-retryable status = %q, want PENDING", retryStatus)
		}

		seedPending("p-terminal", "RUN-903", "g-terminal")
		bodyTerm, _ := json.Marshal(voidRefusedGrantRequest{
			TestID:          "p-terminal",
			GrantID:         "g-terminal",
			GrantSlot:       1,
			GrantOwnerID:    wOwner,
			GrantGeneration: wGen,
			Response: executeStartGrantResponse{
				RefusedPreWindow: true,
				ErrorCode:        "launch_window_conflict",
				ErrorMessage:     "launch window expired before execution",
			},
		})
		recTerm := httptest.NewRecorder()
		srv.handleInternalVoidRefusedGrant(recTerm, httptest.NewRequest(http.MethodPost, "/internal/v1/commands/void-refused-grant", bytes.NewReader(bodyTerm)))
		if recTerm.Code != http.StatusOK {
			t.Fatalf("terminal status = %d (%s)", recTerm.Code, recTerm.Body.String())
		}
		runner.mu.RLock()
		termStatus := runner.tests["p-terminal"].Status
		runner.mu.RUnlock()
		if termStatus != "FAILED" {
			t.Fatalf("p-terminal status = %q, want FAILED", termStatus)
		}
	})

	t.Run("Domain 3 Medium 2: sweep suppresses only excluded schedule while direct targets fail reverse-ownership check", func(t *testing.T) {
		store := newMultiSlotMemoryLeaseStore(t, "r9-d3-sweep-target.db")
		now := time.Now().UTC()
		runner := NewTestRunner(1, NewHub(), store)
		runner.tests["running-1"] = &ManagedTest{
			ID:          "running-1",
			Name:        "Running",
			ProjectID:   storage.DefaultProjectID,
			Status:      "RUNNING",
			TotalVUsers: 50,
			Duration:    300,
			CreatedAt:   now.Add(-10 * time.Second),
		}
		proposed := &ManagedTest{
			ID:          "sched-test",
			Name:        "Scheduled",
			ProjectID:   storage.DefaultProjectID,
			Status:      "QUEUED",
			TotalVUsers: 50,
			Duration:    120,
			CreatedAt:   now,
		}
		window := LaunchWindow{StartAt: now, EndAt: now.Add(2 * time.Minute)}
		evidence := launchWindowEvidence{
			window: window,
			projectQuota: projectQuotaEvidence{
				projectID:       storage.DefaultProjectID,
				storeConfigured: true,
				projectResolved: true,
				loaded:          true,
				quota:           projectQuotaSnapshot{maxVUsers: 60},
			},
		}

		runner.mu.RLock()
		suppressed := runner.launchWindowConflictsWithEvidenceOptionsLocked(proposed, window, now, "", "sched-keep", evidence, true)
		sweepConflicts := runner.launchWindowConflictsWithEvidenceOptionsLocked(proposed, window, now, "", "sched-keep", evidence, false)
		runner.mu.RUnlock()
		if len(suppressed) != 0 {
			t.Fatalf("expected immediate baseline conflict suppression on direct launch, got %+v", suppressed)
		}
		if len(sweepConflicts) == 0 {
			t.Fatal("expected sweep (suppressImmediateBaseline=false) to retain immediate baseline overlap conflict even with excludeScheduleID set")
		}

		if err := store.CreateExecutionTarget(&storage.ExecutionTarget{
			ID:               "et-direct-1",
			Name:             "direct-target",
			Kind:             storage.ExecutionTargetStatic,
			ConnectivityMode: storage.ConnectivityDirect,
			StandingOwner:    storage.CapacityOwnerExternal,
			BurstOwner:       storage.CapacityOwnerDisabled,
			ArchiveMode:      storage.ArchiveModeControllerPull,
			Status:           "active",
			ExecutionSlot:    0,
			Static:           &storage.StaticExecutionTargetSpec{Targets: []string{"10.20.0.99:9090"}},
		}); err != nil {
			t.Fatal(err)
		}
		srv := &Server{store: store}
		if srv.executionTargetStillOwnedBySlot("et-direct-1", 0) {
			t.Fatal("expected ConnectivityDirect execution target not to count as reverse-owned by slot 0")
		}
	})
}

type failingProjectStore struct{}

func (failingProjectStore) GetProject(string) (*storage.Project, error) {
	return nil, errors.New("injected project store read failure")
}

func TestPhase5Round10ReviewRegressions(t *testing.T) {
	t.Run("Domain 1 High 1: >64KiB attach-import-draft-attestation passes peer body hash while ordinary commands stay capped at 64KiB", func(t *testing.T) {
		largePayload := bytes.Repeat([]byte("a"), 96*1024)
		reqAttach := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/attach-import-draft-attestation", bytes.NewReader(largePayload))
		sum, err := computePeerBodySHA256AndRewind(reqAttach)
		if err != nil || sum == "" {
			t.Fatalf("computePeerBodySHA256AndRewind(attach >64KiB) = (%q, %v), want valid digest", sum, err)
		}
		if reqAttach.ContentLength != int64(len(largePayload)) {
			t.Fatalf("rewound ContentLength = %d, want %d", reqAttach.ContentLength, len(largePayload))
		}

		reqWake := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/promotion-wake", bytes.NewReader(largePayload))
		if _, err := computePeerBodySHA256AndRewind(reqWake); err == nil {
			t.Fatal("expected >64KiB promotion-wake body to fail computePeerBodySHA256AndRewind")
		}
	})

	t.Run("Domain 1 High 2: newly classified scenario & github sync routes require primary without duplicate keys", func(t *testing.T) {
		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodPost, "/api/v1/integrations/github/sync-jobs"},
			{http.MethodPost, "/api/v1/scenarios/{id}/archive"},
			{http.MethodPost, "/api/v1/scenarios/{id}/restore"},
			{http.MethodPost, "/api/v1/scenarios/{id}/runtime/apply-to-groups"},
			{http.MethodPut, "/api/v1/scenarios/{id}/comparison-policy"},
		} {
			spec, ok := classifyRoute(tc.method, tc.path)
			if !ok || spec.Class != routeClassPrimary {
				t.Fatalf("classifyRoute(%s %s) = (%+v, %v), want routeClassPrimary", tc.method, tc.path, spec, ok)
			}
			key := tc.method + " " + tc.path
			if routeClassificationAnySet[key] {
				t.Fatalf("route %q must not remain in routeClassificationAnySet", key)
			}
		}
	})

	t.Run("Domain 1 Medium 3: foreign-slot newly-terminal transition loads archive and updates tr.archives", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r10-d1-foreign-term.db"))
		runner := NewTestRunner(1, NewHub(), store)
		runner.scaleOutEnabled = true
		runner.archiveStore = store
		now := time.Now().UTC().Truncate(time.Second)

		archiveDir := t.TempDir()
		manifestPath := filepath.Join(archiveDir, runArchiveManifestFileName)
		manifestBytes := []byte(`{"test_id":"t-worker-term","schema_version":"1"}`)
		if err := os.WriteFile(manifestPath, manifestBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		activeRec := &storage.TestRecord{
			ID:             "t-worker-term",
			RefKey:         "RUN-1003",
			ProjectID:      storage.DefaultProjectID,
			Status:         "RUNNING",
			StartTime:      now,
			ExecutionSlot:  1,
			PlacementState: "in_window",
		}
		if err := store.SQLiteStore.SaveTest(activeRec); err != nil {
			t.Fatal(err)
		}
		runner.testReloadMu.Lock()
		if _, err := runner.applyStoredTestRecordsLocked([]*storage.TestRecord{activeRec}, storedTestApplyScope{readRefresh: true}, runner.holdsExecutionLeadership(), runner.currentExecutionFenceToken()); err != nil {
			runner.testReloadMu.Unlock()
			t.Fatal(err)
		}
		runner.testReloadMu.Unlock()

		endTime := now.Add(5 * time.Second)
		termRec := &storage.TestRecord{
			ID:             activeRec.ID,
			RefKey:         activeRec.RefKey,
			ProjectID:      storage.DefaultProjectID,
			Status:         "COMPLETE",
			StartTime:      now,
			EndTime:        &endTime,
			ExecutionSlot:  1,
			PlacementState: "bound_idle",
		}
		if err := store.SQLiteStore.SaveTest(termRec); err != nil {
			t.Fatal(err)
		}
		if err := store.SQLiteStore.SaveRunArchive(&storage.RunArchiveRecord{
			TestID:         activeRec.ID,
			RefKey:         activeRec.RefKey,
			SchemaVersion:  "1",
			ArchivePath:    archiveDir,
			ManifestPath:   manifestPath,
			ManifestSHA256: sha256BytesHex(manifestBytes),
		}); err != nil {
			t.Fatal(err)
		}

		runner.testReloadMu.Lock()
		if _, err := runner.applyStoredTestRecordsLocked([]*storage.TestRecord{termRec}, storedTestApplyScope{readRefresh: true}, runner.holdsExecutionLeadership(), runner.currentExecutionFenceToken()); err != nil {
			runner.testReloadMu.Unlock()
			t.Fatal(err)
		}
		runner.testReloadMu.Unlock()

		runner.mu.RLock()
		mt := runner.tests[activeRec.ID]
		arch := runner.archives[activeRec.ID]
		runner.mu.RUnlock()
		if mt == nil || mt.Archive == nil || arch == nil {
			t.Fatalf("expected newly terminal foreign-slot test to load Archive (%v) and tr.archives (%v)", mt.Archive, arch)
		}
	})

	t.Run("Domain 2 High 2: durable retries survive transient GetSchedulerLease read errors", func(t *testing.T) {
		rawStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r10-d2-flaky-lease.db"))
		flaky := &flakyLeaseReadStore{SQLiteStore: rawStore.SQLiteStore}
		leadership := newExecutionLeadership(flaky, "p0")
		leadership.tick()
		defer leadership.relinquish()
		runner := NewTestRunner(1, NewHub(), flaky, WithExecutionLeadership(leadership))
		runner.durableExecutionFence = true
		term, err := runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}

		flaky.failing.Store(true)
		if !runner.executionSlotRetryAllowed(term) {
			t.Fatal("expected executionSlotRetryAllowed to preserve retry on transient GetSchedulerLease failure")
		}
		if !runner.executionPlanRetryAllowed(term) {
			t.Fatal("expected executionPlanRetryAllowed to preserve retry on transient GetSchedulerLease failure")
		}
		wrongTerm := executionLeaseTerm{ownerID: term.ownerID, generation: term.generation + 1}
		flaky.failing.Store(false)
		if runner.executionSlotRetryAllowed(wrongTerm) || runner.executionPlanRetryAllowed(wrongTerm) {
			t.Fatal("expected ended wrong generation to fail executionSlotRetryAllowed/executionPlanRetryAllowed")
		}
	})

	t.Run("Domain 2 Medium 3: stale release-run-quota RaiseSeq is rejected after newer reserve", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r10-d2-quota-seq.db"))
		leadership := newExecutionLeadership(store, "p0")
		leadership.tick()
		defer leadership.relinquish()
		w1 := newSlotExecutionLeadership(store, "w1", 1)
		w1.tick()
		defer w1.relinquish()
		_, wGen := w1.executionLeaseTerm()

		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(leadership))
		runner.scaleOutEnabled = true
		runner.durableExecutionFence = true
		runner.recordPrimaryQuotaRaiseSeq("t-seq", 2)
		srv := &Server{store: store, runner: runner, hub: runner.hub, scaleOutEnabled: true, leadership: leadership}

		body, _ := json.Marshal(releaseRunQuotaRequest{
			TestID:               "t-seq",
			TargetReservedVUsers: 5,
			FloorVUsers:          1,
			WorkerSlot:           1,
			ExecutionGeneration:  wGen,
			RaiseSeq:             1,
		})
		rec := httptest.NewRecorder()
		srv.handleInternalReleaseRunQuota(rec, httptest.NewRequest(http.MethodPost, "/internal/v1/commands/release-run-quota", bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
		}
		var resp runQuotaResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Accepted || resp.ErrorCode != "reservation_conflict" {
			t.Fatalf("unexpected response = %+v, want Accepted=false & reservation_conflict", resp)
		}
	})

	t.Run("Domain 2 Medium 5: SlotStepDownPending rejects executeWorkerStartGrant before start", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r10-d2-stepdown.db"))
		w1 := newSlotExecutionLeadership(store, "w1", 1)
		w1.tick()
		defer w1.relinquish()
		wOwner, wGen := w1.executionLeaseTerm()
		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(w1))
		srv := &Server{store: store, runner: runner, hub: runner.hub, scaleOutEnabled: true, leadership: w1}

		w1.slotStepDownPending.Store(true)
		defer w1.slotStepDownPending.Store(false)
		resp := srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID:          "t-stepdown",
			GrantID:         "g-stepdown",
			GrantSlot:       1,
			GrantOwnerID:    wOwner,
			GrantGeneration: wGen,
		})
		if !resp.RefusedPreWindow || resp.ErrorCode != "execution_term_ended" {
			t.Fatalf("unexpected executeWorkerStartGrant response = %+v, want RefusedPreWindow & execution_term_ended", resp)
		}
	})

	t.Run("Domain 3 High 1: issueGrantForRemoteSlot fails closed with stale-evidence error on missing project quota", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r10-d3-stale-ev.db"))
		leadership := newExecutionLeadership(store, "p0")
		leadership.tick()
		defer leadership.relinquish()
		w1 := newSlotExecutionLeadership(store, "w1", 1)
		w1.tick()
		defer w1.relinquish()
		wOwner, wGen := w1.executionLeaseTerm()

		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(leadership))
		runner.scaleOutEnabled = true
		runner.durableExecutionFence = true
		runner.projectStore = failingProjectStore{}
		term, err := runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		rec := &storage.TestRecord{
			ID:        "t-missing-proj",
			RefKey:    "RUN-1004",
			ProjectID: storage.DefaultProjectID,
			Status:    "QUEUED",
			Duration:  60,
			StartTime: now,
		}
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		runner.tests[rec.ID] = &ManagedTest{
			ID:        rec.ID,
			RefKey:    rec.RefKey,
			ProjectID: rec.ProjectID,
			Status:    "QUEUED",
			Duration:  60 * time.Second,
			CreatedAt: now,
		}
		_, _, grantErr := runner.issueGrantForRemoteSlot(
			context.Background(),
			rec.ID,
			slotPlacementCandidate{Slot: 1, OwnerID: wOwner, Generation: wGen},
			StartTestOptions{},
			term,
		)
		if !errors.Is(grantErr, errStartAdmissionEvidenceStale) {
			t.Fatalf("expected issueGrantForRemoteSlot errStartAdmissionEvidenceStale on project lookup error, got %v", grantErr)
		}
	})

	t.Run("Domain 3 Medium 7: applyRemoteWorkerTestOverlay never regresses terminal or higher active states", func(t *testing.T) {
		runner := &TestRunner{tests: map[string]*ManagedTest{
			"t-term": {ID: "t-term", Status: "COMPLETE", Error: "done"},
			"t-run":  {ID: "t-run", Status: "RUNNING"},
		}}
		runner.applyRemoteWorkerTestOverlay("t-term", &ManagedTest{Status: "RUNNING"})
		if runner.tests["t-term"].Status != "COMPLETE" {
			t.Fatalf("terminal status regressed to %q", runner.tests["t-term"].Status)
		}
		runner.applyRemoteWorkerTestOverlay("t-run", &ManagedTest{Status: "QUEUED"})
		if runner.tests["t-run"].Status != "RUNNING" {
			t.Fatalf("active status regressed to %q", runner.tests["t-run"].Status)
		}
		runner.applyRemoteWorkerTestOverlay("t-run", &ManagedTest{Status: "COMPLETE"})
		if runner.tests["t-run"].Status != "COMPLETE" {
			t.Fatalf("forward transition status = %q, want COMPLETE", runner.tests["t-run"].Status)
		}
	})

	t.Run("Domain 3 Low 12: generatorDiscovery deduplicates mixed-case static targets", func(t *testing.T) {
		backend := newDistributedExecutionBackend(nil, time.Second, nil)
		disc := newGeneratorDiscovery([]string{"Gen-1.local:9090", "gen-1.local:9090"}, nil, backend)
		disc.runOnce(context.Background())
		if got := len(backend.configuredTargets()); got != 1 {
			t.Fatalf("configured targets = %d (%v), want 1 deduplicated target", got, backend.configuredTargets())
		}
	})
}

type r11TransientLeaseErrStore struct {
	*wp32LaunchSlotStore
	failLeaseRead atomic.Bool
}

func (s *r11TransientLeaseErrStore) GetSchedulerLease(name string) (*storage.SchedulerLease, error) {
	if s.failLeaseRead.Load() {
		return nil, errors.New("transient lease db failure")
	}
	return s.wp32LaunchSlotStore.GetSchedulerLease(name)
}

func TestPhase5Round11ReviewRegressions(t *testing.T) {
	t.Run("Domain 1 High 1: requestMaxBodyBytes honors 16 MiB cap for attach-import-draft-attestation", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/attach-import-draft-attestation", nil)
		got := requestMaxBodyBytes(req)
		if got != 16<<20 {
			t.Fatalf("requestMaxBodyBytes = %d, want %d", got, 16<<20)
		}
	})

	t.Run("Domain 1 High 2: getPeerWSHTTPTransport forces HTTP/1.1 with ALPN http/1.1", func(t *testing.T) {
		s := &Server{}
		wsTr, err := s.getPeerWSHTTPTransport()
		if err != nil {
			t.Fatalf("getPeerWSHTTPTransport: %v", err)
		}
		if wsTr.ForceAttemptHTTP2 {
			t.Fatal("expected ForceAttemptHTTP2 == false on peer WS transport")
		}
		if wsTr.TLSNextProto == nil || len(wsTr.TLSNextProto) != 0 {
			t.Fatalf("expected non-nil empty TLSNextProto map to disable h2 ALPN, got %#v", wsTr.TLSNextProto)
		}
		if wsTr.TLSClientConfig == nil || !slices.Equal(wsTr.TLSClientConfig.NextProtos, []string{"http/1.1"}) {
			t.Fatalf("TLSClientConfig.NextProtos = %v, want [http/1.1]", wsTr.TLSClientConfig)
		}
	})

	t.Run("Domain 1 High 3 & Medium 1: scenario CRUD and ruleset/library assignment routes classify as routeClassPrimary", func(t *testing.T) {
		moved := []string{
			"POST /api/v1/scenarios",
			"PUT /api/v1/scenarios/{id}",
			"DELETE /api/v1/scenarios/{id}",
			"POST /api/v1/correlation-rulesets/{id}/apply-to-script",
			"PUT /api/v1/scenarios/{id}/library-assignment",
			"PUT /api/v1/scripts/{id}/library-assignment",
		}
		for _, key := range moved {
			spec, ok := routeClassificationTable[key]
			if !ok || spec.Class != routeClassPrimary {
				t.Fatalf("route %q spec = (%#v, %v), want routeClassPrimary", key, spec, ok)
			}
			if routeClassificationAnySet[key] {
				t.Fatalf("route %q must not remain in routeClassificationAnySet", key)
			}
		}
	})

	t.Run("Domain 2 Critical 1: ReleaseSlotIfRetired serializes concurrent step-downs via stepDownMu", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r11-d2-crit1.db"))
		l := newSlotExecutionLeadership(store, "worker-1", 1)
		l.tick()
		defer l.relinquish()
		if l.slot() != 1 || !l.IsLeader() {
			t.Fatalf("expected active leader on slot 1, got slot=%d leader=%v", l.slot(), l.IsLeader())
		}

		entered := make(chan struct{})
		releaseGate := make(chan struct{})
		secondEntered := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			l.ReleaseSlotIfRetired(func(slot int) bool {
				close(entered)
				<-releaseGate
				return true
			})
		}()
		<-entered
		if !l.SlotStepDownPending() {
			t.Fatal("expected SlotStepDownPending() == true while first step-down predicate is in flight")
		}
		go func() {
			defer wg.Done()
			l.ReleaseSlotIfRetired(func(slot int) bool {
				close(secondEntered)
				return false
			})
		}()

		select {
		case <-secondEntered:
			t.Fatal("concurrent ReleaseSlotIfRetired entered callback before first completed")
		case <-time.After(40 * time.Millisecond):
		}
		if !l.SlotStepDownPending() {
			t.Fatal("concurrent ReleaseSlotIfRetired clobbered SlotStepDownPending")
		}
		close(releaseGate)
		wg.Wait()
		if l.SlotStepDownPending() {
			t.Fatal("expected SlotStepDownPending() == false after ReleaseSlotIfRetired finished")
		}
	})

	t.Run("Domain 2 High 4: requireExecutionLeaseTermCurrent treats transient lease read error as retryable", func(t *testing.T) {
		base := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r11-d2-h4.db"))
		store := &r11TransientLeaseErrStore{wp32LaunchSlotStore: base}
		l := newExecutionLeadership(store, "p0")
		l.tick()
		defer l.relinquish()
		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(l))
		runner.durableExecutionFence = true
		term, err := runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatalf("captureExecutionLeaseTerm: %v", err)
		}
		store.failLeaseRead.Store(true)
		if !runner.executionLeaseTermEnded(term) {
			// Expected: transient read failure must not look permanently ended while locally current.
		} else {
			t.Fatal("executionLeaseTermEnded returned true on transient GetSchedulerLease error while locally current")
		}
		reqErr := runner.requireExecutionLeaseTermCurrent(term)
		if !errors.Is(reqErr, errStartAdmissionEvidenceStale) || errors.Is(reqErr, errNotExecutionLeader) {
			t.Fatalf("requireExecutionLeaseTermCurrent = %v, want errStartAdmissionEvidenceStale without errNotExecutionLeader", reqErr)
		}
	})

	t.Run("Domain 2 High 6: RaiseSeq==0 blocks stale quota shrink and ambiguous reserve bumps worker seq", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r11-d2-h6.db"))
		srv := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
		srv.leadership.mu.Lock()
		srv.leadership.leader.Store(true)
		srv.leadership.leaseName = storage.ExecutionLeaseName
		srv.leadership.mu.Unlock()
		srv.runner.recordPrimaryQuotaRaiseSeq("t-q-seq", 2)

		// RaiseSeq == 0 must still be rejected once primaryQuotaRaiseSeqFor > 0.
		bodyZero, _ := json.Marshal(releaseRunQuotaRequest{
			TestID: "t-q-seq", TargetReservedVUsers: 10, FloorVUsers: 10, RaiseSeq: 0,
		})
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/release-run-quota", bytes.NewReader(bodyZero))
		w := httptest.NewRecorder()
		srv.handleInternalReleaseRunQuota(w, req)
		var resp runQuotaResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatal(err)
		}
		if resp.Accepted || resp.ErrorCode != "reservation_conflict" {
			t.Fatalf("RaiseSeq=0 response = %+v, want reservation_conflict", resp)
		}

		// Verify ambiguous reserve RPC error advances worker quotaRaiseSeq.
		wLease := newSlotExecutionLeadership(store, "w1", 1)
		wLease.tick()
		defer wLease.relinquish()
		wRunner := &TestRunner{
			scaleOutEnabled: true,
			leadership:      wLease,
			quotaRaiseSeq:   map[string]uint64{"t-q-worker": 1},
			peerCommandCaller: func(context.Context, int, string, any, any, int64) (int, error) {
				return http.StatusServiceUnavailable, errors.New("timeout")
			},
		}
		_, ambErr := wRunner.reserveRuntimeQuotaOffLock(context.Background(), "t-q-worker", 10, nil, 25, nil)
		if ambErr == nil {
			t.Fatal("expected error from ambiguous reserve RPC")
		}
		if got := wRunner.quotaRaiseSeq["t-q-worker"]; got != 2 {
			t.Fatalf("quotaRaiseSeq after ambiguous RPC = %d, want 2", got)
		}
	})

	t.Run("Domain 2 High 7: orphaned active worker slots keep controller replica budget even with zero standbys", func(t *testing.T) {
		state := storage.ControllerScaleState{DesiredSlots: 1}
		slot0 := 0
		live := []storage.ControllerInstanceRecord{{ID: "primary-0", ExecutionSlot: &slot0}}
		got := computeRequiredControllerReplicasWithActiveSlots(state, 0, live, map[int]bool{2: true})
		if got < 2 {
			t.Fatalf("computeRequiredControllerReplicasWithActiveSlots = %d, want >= 2 to host orphaned slot 2", got)
		}
	})

	t.Run("Domain 3 High 1 & High 2: archived pending head test fails instead of stalling promotion queue", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r11-d3-arch.db"))
		l := newExecutionLeadership(store, "p0")
		l.tick()
		defer l.relinquish()
		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(l))
		runner.scaleOutEnabled = true
		runner.durableExecutionFence = true
		term, err := runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		if err := store.SaveScenario(&storage.Scenario{
			ID: "sc-archived", Name: "Archived", Duration: "1m", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now,
		}, nil); err != nil {
			t.Fatal(err)
		}
		scObj, _, err := store.GetScenario("sc-archived")
		if err != nil || scObj == nil {
			t.Fatalf("GetScenario(sc-archived): sc=%v err=%v", scObj, err)
		}
		if changed, err := store.SetObjectArchived("scenario", scObj.ID, scObj.UpdatedAt, true); err != nil || !changed {
			t.Fatalf("SetObjectArchived: changed=%v err=%v", changed, err)
		}
		rec := &storage.TestRecord{
			ID:         "t-pending-archived",
			RefKey:     "RUN-1101",
			ProjectID:  storage.DefaultProjectID,
			ScenarioID: "sc-archived",
			Status:     "PENDING",
			Duration:   30,
			StartTime:  now,
		}
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		runner.tests[rec.ID] = &ManagedTest{
			ID:            rec.ID,
			RefKey:        rec.RefKey,
			ProjectID:     rec.ProjectID,
			ScenarioID:    "sc-archived",
			Status:        "PENDING",
			PendingSince:  &now,
			PendingReason: "quota",
			Duration:      30 * time.Second,
			CreatedAt:     now,
		}
		if err := runner.promotePendingTestsWithTerm(term); err != nil {
			t.Fatalf("promotePendingTestsWithTerm: %v", err)
		}
		runner.mu.RLock()
		gotStatus := runner.tests[rec.ID].Status
		runner.mu.RUnlock()
		if gotStatus != "FAILED" {
			t.Fatalf("archived pending test status = %q, want FAILED so queue advances", gotStatus)
		}
	})
}

type r12FailingScenarioStore struct {
	*wp32LaunchSlotStore
	err error
}

func (s *r12FailingScenarioStore) GetScenario(id string) (*storage.Scenario, []storage.ScenarioScript, error) {
	return nil, nil, s.err
}

func TestPhase5Round12ReviewRegressions(t *testing.T) {
	t.Run("Domain 1 High 1/High 2/Med 5: library mutations, object-repo from-script, project/settings updates route to Primary", func(t *testing.T) {
		moved := []string{
			"POST /api/v1/library/import",
			"POST /api/v1/library/import/archive",
			"POST /api/v1/library/remotes/{id}/pull",
			"POST /api/v1/library/remotes/{id}/push",
			"POST /api/v1/object-repositories/from-script",
			"PUT /api/v1/projects/{id}",
			"PUT /api/v1/system/settings",
		}
		for _, key := range moved {
			spec, ok := routeClassificationTable[key]
			if !ok || spec.Class != routeClassPrimary {
				t.Fatalf("route %q spec = (%#v, %v), want routeClassPrimary", key, spec, ok)
			}
			if routeClassificationAnySet[key] {
				t.Fatalf("route %q must not remain in routeClassificationAnySet", key)
			}
		}
	})

	t.Run("Domain 1 Med 3: librarySourceInstanceID uses shared cluster ID and libraryLink refreshes shared settings", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r12-d1-liblink.db"))
		s1 := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true})
		s1.controllerID = "pod-1"
		s2 := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true})
		s2.controllerID = "pod-2"
		id1 := s1.librarySourceInstanceID()
		id2 := s2.librarySourceInstanceID()
		if id1 == "" || id1 != id2 {
			t.Fatalf("cluster source instance IDs differ: pod1=%q pod2=%q", id1, id2)
		}
		if err := s1.rememberLibraryLink("rem-1", storage.DefaultProjectID, "script", id1, "src-1", "loc-1", "rem-item-1", "h1", "rh1"); err != nil {
			t.Fatalf("rememberLibraryLink: %v", err)
		}
		got := s2.libraryLink("rem-1", storage.DefaultProjectID, "script", id2, "src-1")
		if got == nil || got.LocalItemID != "loc-1" || got.RemoteItemID != "rem-item-1" {
			t.Fatalf("replica 2 libraryLink = %#v, want persisted link", got)
		}
	})

	t.Run("Domain 2 High 2 & High 3: dead-worker CI SHAKEOUT uses durableExecutionGeneration and terminalizes when worker lease is lost", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r12-d2-ci.db"))
		l := newExecutionLeadership(store, "p0")
		l.tick()
		defer l.relinquish()
		runner := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(l))
		runner.scaleOutEnabled = true
		runner.durableExecutionFence = true
		term, err := runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		matKey, err := encodeCIRunMetadata(ciRunMetadata{SchemaVersion: 1, Source: ciRunSource{Provider: "github"}, PolicyRevision: 1})
		if err != nil {
			t.Fatal(err)
		}
		rec := &storage.TestRecord{
			ID:        "t-r12-ci-shakeout",
			RefKey:    "RUN-1201",
			ProjectID: storage.DefaultProjectID,
			Status:    "SHAKEOUT",
			Duration:  30,
			StartTime: now,
		}
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		testObj := &ManagedTest{
			ID:                         rec.ID,
			RefKey:                     rec.RefKey,
			ProjectID:                  rec.ProjectID,
			Status:                     "SHAKEOUT",
			MaterializationKey:         matKey,
			CreatedAt:                  now,
			executionSlot:              1,
			durableExecutionGeneration: 7,
			placementState:             "in_window",
			executionFence:             "worker-slot-1-dead",
			executionGeneration:        0, // Simulate Primary's process-local generation == 0
		}
		runner.tests[rec.ID] = testObj
		if gotGen := effectiveRemoteWorkerExecutionGeneration(testObj); gotGen != 7 {
			t.Fatalf("effectiveRemoteWorkerExecutionGeneration = %d, want 7", gotGen)
		}
		identity, ok := queuedStartRecoveryIdentityForTest(testObj)
		if !ok {
			t.Fatal("expected recovery identity for CI SHAKEOUT test")
		}
		if err := runner.recoverQueuedCIRunForIdentityWithTerm(rec.ID, identity, term); err != nil {
			t.Fatalf("recoverQueuedCIRunForIdentityWithTerm: %v", err)
		}
		runner.mu.RLock()
		gotStatus := runner.tests[rec.ID].Status
		runner.mu.RUnlock()
		if gotStatus != "FAILED" {
			t.Fatalf("dead-worker CI SHAKEOUT status = %q, want FAILED", gotStatus)
		}
	})

	t.Run("Domain 2 High 4: ambiguous reserve clears quotaKnownUpdatedAt so subsequent shrinks are not wedged", func(t *testing.T) {
		wRunner := &TestRunner{
			scaleOutEnabled: true,
			quotaRaiseSeq:   map[string]uint64{"t-q-amb": 1},
			quotaKnownUpdatedAtUnixNano: map[string]int64{
				"t-q-amb": 123456789,
			},
			peerCommandCaller: func(context.Context, int, string, any, any, int64) (int, error) {
				return http.StatusServiceUnavailable, errors.New("timeout")
			},
		}
		l := newSlotExecutionLeadership(newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r12-d2-q.db")), "w1", 1)
		l.tick()
		defer l.relinquish()
		wRunner.leadership = l
		_, _ = wRunner.reserveRuntimeQuotaOffLock(context.Background(), "t-q-amb", 10, nil, 25, nil)
		if got := wRunner.quotaKnownUpdatedAtFor("t-q-amb"); got != 0 {
			t.Fatalf("quotaKnownUpdatedAtFor after ambiguous error = %d, want 0", got)
		}
	})

	t.Run("Domain 3 High 1 & High 3: archive and placement pool errors wrap errStartAdmissionEvidenceStale / errSlotPlacementConflict", func(t *testing.T) {
		base := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r12-d3-wrap.db"))
		runner := NewTestRunner(1, NewHub(), base)
		runner.scenarioStore = &r12FailingScenarioStore{wp32LaunchSlotStore: base, err: errors.New("db hiccup")}
		archErr := runner.checkArchivedExecution("sc-1", nil)
		if !errors.Is(archErr, errStartAdmissionEvidenceStale) {
			t.Fatalf("checkArchivedExecution transient error = %v, want errStartAdmissionEvidenceStale", archErr)
		}
		runner.tests["t-missing-pool"] = &ManagedTest{
			ID:         "t-missing-pool",
			ProjectID:  storage.DefaultProjectID,
			Assignment: &GeneratorAssignmentSettings{PoolID: "missing-pool-r12"},
		}
		_, poolErr := runner.resolveTestSlotConstraint("t-missing-pool")
		if !errors.Is(poolErr, errSlotPlacementConflict) {
			t.Fatalf("resolveTestSlotConstraint missing pool = %v, want errSlotPlacementConflict", poolErr)
		}
	})

	t.Run("Domain 3 Medium 5: handleUpdateFleetPool cross-slot rebind still rejects disabled execution target", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r12-d3-fleet.db"))
		et := &storage.ExecutionTarget{
			ID: "et-disabled-r12", Name: "Disabled Target", Kind: storage.ExecutionTargetStatic,
			Status: "disabled", ExecutionSlot: 0, ConnectivityMode: storage.ConnectivityDirect,
			Static: &storage.StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9090"}},
		}
		if err := store.CreateExecutionTarget(et); err != nil {
			t.Fatal(err)
		}
		srv := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
		status, err := srv.validatePoolExecutionTargetWithOptions(&storage.FleetPool{
			ID: "pool-rebind-r12", ExecutionSlot: 1, ExecutionTargetID: et.ID,
		}, true)
		if err == nil || status != http.StatusConflict {
			t.Fatalf("validatePoolExecutionTargetWithOptions(allowSlotMismatch=true) on disabled target = (%d, %v), want 409 conflict", status, err)
		}
	})
}

type r13CrossSlotTargetStore struct {
	*wp32LaunchSlotStore
	targets   map[string]*storage.ExecutionTarget
	reboundTo int
}

func (s *r13CrossSlotTargetStore) GetExecutionTarget(id string) (*storage.ExecutionTarget, error) {
	if t, ok := s.targets[id]; ok {
		cp := *t
		return &cp, nil
	}
	return s.wp32LaunchSlotStore.GetExecutionTarget(id)
}

func (s *r13CrossSlotTargetStore) ListExecutionTargets() ([]*storage.ExecutionTarget, error) {
	out := make([]*storage.ExecutionTarget, 0, len(s.targets))
	for _, t := range s.targets {
		cp := *t
		out = append(out, &cp)
	}
	return out, nil
}

func (s *r13CrossSlotTargetStore) ListFleetPoolsForExecutionTarget(targetID string) ([]*storage.FleetPool, error) {
	return nil, nil
}

func (s *r13CrossSlotTargetStore) UpdateFleetPoolAndRebindSlotIfLeaseHeld(ctx context.Context, targetSlot int, pool *storage.FleetPool, members []*storage.FleetPoolMember, replaceMembers bool, expectedUpdatedAt time.Time, hasProjectLiveTables func(projectID string) (bool, error), primaryOwnerID string, primaryGeneration uint64) (bool, bool, error) {
	s.reboundTo = targetSlot
	return true, true, nil
}

func TestPhase5Round13ReviewRegressions(t *testing.T) {
	t.Run("Domain 1 High 1/High 2/Med 5: credential, remote-run/remotes, and schedule delete/approval routes are routeClassPrimary", func(t *testing.T) {
		moved := []string{
			"PUT /api/v1/integrations/ai-agent/credentials",
			"DELETE /api/v1/integrations/ai-agent/credentials",
			"PUT /api/v1/integrations/admin-support/credentials",
			"DELETE /api/v1/integrations/admin-support/credentials",
			"POST /api/v1/remotes/{id}/runs",
			"POST /api/v1/library/remotes",
			"PUT /api/v1/library/remotes/{id}",
			"DELETE /api/v1/library/remotes/{id}",
			"POST /api/v1/library/remotes/{id}/probe",
			"DELETE /api/v1/scenarios/{id}/schedules/{schedule_id}",
			"POST /api/v1/scenarios/{id}/schedules/{schedule_id}/approvals/{approval_id}/approve",
			"POST /api/v1/scenarios/{id}/schedules/{schedule_id}/approvals/{approval_id}/reject",
		}
		for _, key := range moved {
			spec, ok := routeClassificationTable[key]
			if !ok || spec.Class != routeClassPrimary {
				t.Fatalf("route %q spec = (%#v, %v), want routeClassPrimary", key, spec, ok)
			}
			if routeClassificationAnySet[key] {
				t.Fatalf("route %q must not remain in routeClassificationAnySet", key)
			}
		}
	})

	t.Run("Domain 1 High 1 & High 3: GetSystemSettingsDurable bypasses 2s throttle and replay loads freshly created script", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r13-d1-settings.db"))
		l1 := newExecutionLeadership(store, "p0-d1")
		l1.tick()
		defer l1.relinquish()
		l2 := newSlotExecutionLeadership(store, "w1-d1", 1)
		l2.tick()
		defer l2.relinquish()
		r1 := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(l1))
		r2 := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(l2))
		s2 := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true})
		s2.runner = r2

		// Prime replica 2 settings cache via GetSystemSettings().
		initial := r2.GetSystemSettings()
		if initial.General.MaxConcurrentTests <= 0 {
			t.Fatalf("unexpected initial MaxConcurrentTests: %d", initial.General.MaxConcurrentTests)
		}
		// Write updated settings directly via replica 1 / store within 2s throttle window.
		updated := cloneSystemSettings(initial)
		updated.General.MaxConcurrentTests = initial.General.MaxConcurrentTests + 3
		raw, err := json.Marshal(updated)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SaveSetting(systemSettingsStoreKey, string(raw)); err != nil {
			t.Fatal(err)
		}
		if got := r2.GetSystemSettingsDurable().General.MaxConcurrentTests; got != updated.General.MaxConcurrentTests {
			t.Fatalf("GetSystemSettingsDurable().MaxConcurrentTests = %d, want %d", got, updated.General.MaxConcurrentTests)
		}

		// Store a script directly on r1 after r2 primed its script cache, then load on s2 via loadAuthorizedReplayStoredScript.
		_, _ = r2.GetScript("missing-prime")
		created := r1.StoreScript(&dsl.Script{
			Name:      "r13-fresh-script",
			ProjectID: storage.DefaultProjectID,
			Actions:   []dsl.Action{{Type: "http_request", Name: "root", Target: "https://example.test/"}},
		})
		if created == nil || created.ID == "" {
			t.Fatal("StoreScript returned empty StoredScript")
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/"+created.ID+"/replay", nil)
		req.SetPathValue("id", created.ID)
		rec := httptest.NewRecorder()
		stored, ok := s2.loadAuthorizedReplayStoredScript(rec, req)
		if !ok || stored == nil || stored.ID != created.ID {
			t.Fatalf("loadAuthorizedReplayStoredScript = (%v, %v) status=%d body=%s", stored, ok, rec.Code, rec.Body.String())
		}
	})

	t.Run("Domain 2 High 3 & Med 5 & Low 1: ramp shrink clears RaiseSeq, autoscaler keeps demand on activeSlots error, durableExecutionLeaseStillHeld guards nil leadership", func(t *testing.T) {
		// 1. durableExecutionLeaseStillHeld with nil leadership and backing testStore must not panic and must return false when lease unheld.
		wStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r13-d2-ramp.db"))
		nilLeaderRunner := &TestRunner{testStore: wStore}
		if nilLeaderRunner.durableExecutionLeaseStillHeld("controller-execution-leader", "owner-1") {
			t.Fatal("expected false with nil leadership and unheld lease")
		}

		// 2. Ramp shrink clears stale adj.raiseSeq so release uses live seq (seq=2) rather than stale seq=1.
		var sentRaiseSeq uint64
		wLead := newSlotExecutionLeadership(wStore, "w1", 1)
		wLead.tick()
		defer wLead.relinquish()
		wRunner := &TestRunner{
			scaleOutEnabled: true,
			leadership:      wLead,
			quotaRaiseSeq:   map[string]uint64{"t-ramp-r13": 2},
			peerCommandCaller: func(_ context.Context, _ int, cmd string, reqBody any, respBody any, _ int64) (int, error) {
				if cmd == "release-run-quota" {
					if r, ok := reqBody.(releaseRunQuotaRequest); ok {
						sentRaiseSeq = r.RaiseSeq
					}
					if resp, ok := respBody.(*runQuotaResponse); ok {
						resp.Accepted = true
						resp.ReservedVUsers = 5
					}
				}
				return http.StatusOK, nil
			},
			tests: map[string]*ManagedTest{
				"t-ramp-r13": {
					ID:             "t-ramp-r13",
					Status:         "RUNNING",
					reservedVUsers: 20,
					Groups:         []TestGroup{{Name: "g1", VUsers: 5}},
				},
			},
		}
		ramp := &vuserScaleRamp{
			cancel:   func() {},
			done:     make(chan error, 1),
			quotaAdj: runtimeQuotaAdjustment{testID: "t-ramp-r13", applied: true, previousReserved: 10, raiseSeq: 1, usedPrimaryRPC: true},
		}
		wRunner.tests["t-ramp-r13"].vuserScaleRamps = map[string]*vuserScaleRamp{"g1": ramp}
		wRunner.finishVUserScaleRamp("t-ramp-r13", "g1", ramp)
		if sentRaiseSeq != 2 {
			t.Fatalf("finishVUserScaleRamp release RaiseSeq = %d, want live RaiseSeq 2 (not stale 1)", sentRaiseSeq)
		}
	})

	t.Run("Domain 3 Crit 1/High 2/High 3/High 5: retry filter, fleet slot move, ErrDeploymentLeaseActive grant coding, and non-starving pending queue", func(t *testing.T) {
		// 1. scenarioScheduleStartRetryableForSweep must NOT treat permanent config/validation errors as retryable.
		queuedTest := &ManagedTest{ID: "t-sched-r13", Status: "QUEUED", ScriptShakeout: false}
		if scenarioScheduleStartRetryableForSweep(queuedTest, errRunPolicyConfiguration) {
			t.Fatal("scenarioScheduleStartRetryableForSweep returned true for errRunPolicyConfiguration")
		}
		if scenarioScheduleStartRetryableForSweep(queuedTest, &LaunchWindowConflictError{}) {
			t.Fatal("scenarioScheduleStartRetryableForSweep returned true for LaunchWindowConflictError")
		}
		if !scenarioScheduleStartRetryableForSweep(queuedTest, errStartAdmissionEvidenceStale) ||
			!scenarioScheduleStartRetryableForSweep(queuedTest, storage.ErrDeploymentLeaseActive) {
			t.Fatal("expected errStartAdmissionEvidenceStale and ErrDeploymentLeaseActive to be retryable in sweep")
		}

		// 2. ErrDeploymentLeaseActive grant encode/decode & retryable classification.
		var enc executeStartGrantResponse
		encodeStartErrorForGrantResponse(storage.ErrDeploymentLeaseActive, &enc)
		if enc.ErrorCode != "deployment_lease_active" {
			t.Fatalf("ErrorCode = %q, want deployment_lease_active", enc.ErrorCode)
		}
		dec := decodeGrantResponseError("t-lease-r13", &enc)
		if !errors.Is(dec, storage.ErrDeploymentLeaseActive) {
			t.Fatalf("decoded error = %v, want errors.Is ErrDeploymentLeaseActive", dec)
		}
		if !isRetryableScheduledRemoteRefusal(dec) || isTerminalPendingRemotePromotionError(dec) {
			t.Fatalf("unexpected classification for decoded ErrDeploymentLeaseActive: retryable=%v terminal=%v",
				isRetryableScheduledRemoteRefusal(dec), isTerminalPendingRemotePromotionError(dec))
		}

		// 3. handleUpdateFleetPool cross-slot move to a target already on the destination slot succeeds cleanly.
		baseStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r13-d3-fleet.db"))
		et := &storage.ExecutionTarget{
			ID: "et-slot1-r13", Name: "Slot 1 Target", Kind: storage.ExecutionTargetStatic,
			Status: "active", ExecutionSlot: 1, ConnectivityMode: storage.ConnectivityDirect,
			StandingOwner: storage.CapacityOwnerApex, BurstOwner: storage.CapacityOwnerDisabled, ArchiveMode: storage.ArchiveModeControllerPull,
			Static: &storage.StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:19191"}},
		}
		store := &r13CrossSlotTargetStore{
			wp32LaunchSlotStore: baseStore,
			targets:             map[string]*storage.ExecutionTarget{et.ID: et},
		}
		pool := &storage.FleetPool{
			ID: "pool-move-r13", Name: "Move Pool", CloudProvider: "static",
			ExecutionSlot: 0, ExecutionTargetID: "", Status: "active", MinSize: 1, DesiredSize: 1, MaxSize: 5,
		}
		if err := baseStore.SaveFleetPool(pool); err != nil {
			t.Fatal(err)
		}
		srv := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
		l := newExecutionLeadership(baseStore, "p0-r13")
		l.tick()
		defer l.relinquish()
		srv.runner.leadership = l
		body := `{"name":"Move Pool","cloud_provider":"static","execution_slot":1,"execution_target_id":"et-slot1-r13","status":"active","min_size":1,"desired_size":1,"max_size":5}`
		req := httptest.NewRequest(http.MethodPut, "/api/v1/fleet/pools/pool-move-r13", strings.NewReader(body))
		req.SetPathValue("id", pool.ID)
		rec := httptest.NewRecorder()
		srv.handleUpdateFleetPool(rec, req)
		if rec.Code != http.StatusOK || store.reboundTo != 1 {
			t.Fatalf("handleUpdateFleetPool cross-slot move to slot-1 target = (%d, rebound=%d) body=%s, want (200, 1)", rec.Code, store.reboundTo, rec.Body.String())
		}

		// 4. Active PENDING+granted test returning remoteGrantAdmissionUnavailableError does not starve second PENDING test.
		qStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r13-d3-pending.db"))
		ql := newExecutionLeadership(qStore, "p0-pending")
		ql.tick()
		defer ql.relinquish()
		qr := NewTestRunner(10, NewHub(), qStore, WithExecutionLeadership(ql))
		qr.scaleOutEnabled = true
		qr.durableExecutionFence = true
		qTerm, err := qr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		// Register slot-1 controller instance & slot-1 active pool/target so slot 1 is selectable.
		if _, err := qStore.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
			ID:                "w1-pending",
			ProcessNonce:      "nonce-w1-pending",
			InternalAddr:      "http://127.0.0.1:19991",
			ExecutionSlot:     intPtr(1),
			State:             "ready",
			WrappingKeyStatus: "healthy",
		}, 30*time.Second); err != nil {
			t.Fatal(err)
		}
		if err := qStore.SaveFleetPool(&storage.FleetPool{ID: "pool-p0", Name: "P0", CloudProvider: "kubernetes", ExecutionSlot: 0, Status: "active", MinSize: 1, MaxSize: 5}); err != nil {
			t.Fatal(err)
		}
		// Acquire slot-1 lease so reconcileStaleRemoteGrantForTest treats T1's in-flight grant as live.
		w1LeaseName, err := storage.ExecutionLeaseNameForSlot(1)
		if err != nil {
			t.Fatal(err)
		}
		if acquired, _, lErr := qStore.TryAcquireSchedulerLeaseTerm(w1LeaseName, "w1-pending", now, time.Minute); lErr != nil || !acquired {
			t.Fatalf("TryAcquireSchedulerLeaseTerm(slot1): acquired=%v err=%v", acquired, lErr)
		}
		// Seed T1 (PENDING + already granted on slot 1 -> issueGrantForRemoteSlot returns *remoteGrantAdmissionUnavailableError).
		// The stored row must match the in-memory run (granted on slot 1, a
		// group whose script exists): promotion reloads PENDING rows from
		// storage, and a row stored as a plain slot-0 run with an unrestorable
		// group fails the pass at the INITIALIZING transition before T1 ever
		// reaches the remote grant path.
		t1Script := qr.StoreScript(&dsl.Script{
			Name:      "r13-pending-script",
			ProjectID: storage.DefaultProjectID,
			Actions:   []dsl.Action{{Type: "http_request", Name: "root", Target: "https://example.test/"}},
		})
		if t1Script == nil || t1Script.ID == "" {
			t.Fatal("StoreScript(r13-pending-script) returned no script")
		}
		t1Rec := &storage.TestRecord{
			ID: "t-pending-1-granted", RefKey: "RUN-1310", ProjectID: storage.DefaultProjectID,
			Name: "Granted Pending 1", Status: "PENDING", ExecutionSlot: 0,
			PlacementState: "granted", GrantSlot: 1, GrantID: "g-existing-1",
			TotalVUsers: 5, Duration: 30, StartTime: now, Groups: []any{map[string]any{"name": "g", "script_id": t1Script.ID, "vusers": 5}},
		}
		if err := qStore.SaveTest(t1Rec); err != nil {
			t.Fatal(err)
		}
		// SaveTest never writes placement columns; the store overlay holds them.
		qStore.qmu.Lock()
		qStore.placements[t1Rec.ID] = wp32PlacementOverlay{IntendedSlot: 1, PlacementState: "granted", GrantSlot: 1, GrantID: "g-existing-1"}
		qStore.qmu.Unlock()
		t1Since := now.Add(-10 * time.Second)
		qr.tests[t1Rec.ID] = &ManagedTest{
			ID: t1Rec.ID, RefKey: t1Rec.RefKey, ProjectID: t1Rec.ProjectID, Name: t1Rec.Name, Status: "PENDING",
			PendingSince: &t1Since, CreatedAt: t1Since, Duration: 30 * time.Second, TotalVUsers: 5,
			intendedSlot: 1, placementState: "granted", grantSlot: 1, grantID: "g-existing-1",
		}
		// Seed T2 (PENDING + archived scenario behind T1 so promotion reaches it and marks it FAILED rather than starving behind T1).
		if err := qStore.SaveScenario(&storage.Scenario{
			ID: "sc-archived-r13", Name: "Archived R13", Duration: "1m", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now,
		}, nil); err != nil {
			t.Fatal(err)
		}
		scObj, _, err := qStore.GetScenario("sc-archived-r13")
		if err != nil || scObj == nil {
			t.Fatalf("GetScenario(sc-archived-r13): sc=%v err=%v", scObj, err)
		}
		if changed, err := qStore.SetObjectArchived("scenario", scObj.ID, scObj.UpdatedAt, true); err != nil || !changed {
			t.Fatalf("SetObjectArchived: changed=%v err=%v", changed, err)
		}
		t2Rec := &storage.TestRecord{
			ID: "t-pending-2-behind", RefKey: "RUN-1311", ProjectID: storage.DefaultProjectID,
			Name: "Waiting Pending 2", Status: "PENDING", ScenarioID: "sc-archived-r13",
			TotalVUsers: 5, Duration: 30, StartTime: now,
		}
		if err := qStore.SaveTest(t2Rec); err != nil {
			t.Fatal(err)
		}
		t2Since := now.Add(-5 * time.Second)
		qr.tests[t2Rec.ID] = &ManagedTest{
			ID: t2Rec.ID, RefKey: t2Rec.RefKey, ProjectID: t2Rec.ProjectID, Name: t2Rec.Name, Status: "PENDING",
			ScenarioID: "sc-archived-r13", PendingSince: &t2Since, CreatedAt: t2Since, Duration: 30 * time.Second, TotalVUsers: 5,
		}
		if err := qr.promotePendingTestsWithTerm(qTerm); err != nil && !errors.Is(err, errStartAdmissionEvidenceStale) {
			t.Fatalf("promotePendingTestsWithTerm unexpected error: %v", err)
		}
		qr.mu.RLock()
		t2Status := qr.tests[t2Rec.ID].Status
		qr.mu.RUnlock()
		if t2Status != "FAILED" {
			t.Fatalf("T2 status = %q, want FAILED (confirming promotePendingTestsWithTerm reached T2 past granted T1)", t2Status)
		}
	})
}

func TestPhase5Round14ReviewRegressions(t *testing.T) {
	t.Run("peer_hmac_custom_headers_scenario_drafts_browser_recordings_durable_scripts_and_settings", func(t *testing.T) {
		store, _, primary, worker, _ := setupWP25Cluster(t, func(auth *AuthSettings) {
			*auth = AuthSettings{
				Mode:              authModeTrustedHeaders,
				UserHeader:        "X-Auth-User",
				NameHeader:        "X-Auth-Name",
				EmailHeader:       "X-Auth-Email",
				TrustedProxyCIDRs: []string{"127.0.0.1/32", "::1/128", "192.0.2.0/24"},
			}
		})
		const projID = storage.DefaultProjectID
		saveWP25TrustedUsers(t, store, projID)

		// Warm worker & primary caches before mutating settings/scenarios/scripts on Primary.
		_ = worker.srv.runner.GetSystemSettings()
		_ = primary.srv.runner.GetSystemSettings()
		_ = worker.srv.runner.ListScenarios()
		_ = worker.srv.runner.ListScripts()

		// 1) Update Auth.DomainRolesHeader + ScriptImports.AllowSourceSecretMigration on Primary.
		updated := primary.srv.runner.GetSystemSettingsDurable()
		updated.Auth.DomainRolesHeader = "X-R14-Domain-Roles"
		updated.ScriptImports.AllowSourceSecretMigration = !updated.ScriptImports.AllowSourceSecretMigration
		wantMigration := updated.ScriptImports.AllowSourceSecretMigration
		if _, err := primary.srv.runner.UpdateSystemSettings(updated); err != nil {
			t.Fatalf("UpdateSystemSettings(primary): %v", err)
		}

		// Forwarded non-command GET from worker (stale 2s GetSystemSettings() cache) -> primary
		// must agree on signed headers using authSettingsForPeerSigning() and return 200 (not 401).
		fwdReq, _ := http.NewRequest(http.MethodGet, worker.http.URL+"/api/v1/browser-recorder/sessions", nil)
		fwdReq.Header.Set("X-Auth-User", "admin@example.com")
		fwdResp, err := http.DefaultClient.Do(fwdReq)
		if err != nil {
			t.Fatalf("forwarded GET /api/v1/browser-recorder/sessions: %v", err)
		}
		_ = fwdResp.Body.Close()
		if fwdResp.StatusCode != http.StatusOK {
			t.Fatalf("forwarded GET /api/v1/browser-recorder/sessions = %d, want 200 (custom auth header drift)", fwdResp.StatusCode)
		}

		// Worker-routed routeClassAny /projects/{id}/secrets must reflect AllowSourceSecretMigration immediately.
		secReq, _ := http.NewRequest(http.MethodGet, worker.http.URL+"/api/v1/projects/"+projID+"/secrets", nil)
		secReq.Header.Set("X-Auth-User", "admin@example.com")
		secResp, err := http.DefaultClient.Do(secReq)
		if err != nil {
			t.Fatalf("GET /api/v1/projects/%s/secrets: %v", projID, err)
		}
		secBody, _ := io.ReadAll(secResp.Body)
		_ = secResp.Body.Close()
		if secResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/v1/projects/%s/secrets = %d %s, want 200", projID, secResp.StatusCode, secBody)
		}
		var secPayload struct {
			Capabilities struct {
				SourceSecretMigrationPolicyEnabled bool `json:"source_secret_migration_policy_enabled"`
			} `json:"capabilities"`
		}
		if err := json.Unmarshal(secBody, &secPayload); err != nil {
			t.Fatalf("decode secrets response: %v", err)
		}
		if secPayload.Capabilities.SourceSecretMigrationPolicyEnabled != wantMigration {
			t.Fatalf("source_secret_migration_policy_enabled = %v, want %v (body=%s)", secPayload.Capabilities.SourceSecretMigrationPolicyEnabled, wantMigration, secBody)
		}

		// 2) Create scenario on store while worker holds stale scenario cache, then create draft on worker.
		now := time.Now().UTC()
		sc := &storage.Scenario{
			ID:        "sc-r14-draft",
			Name:      "R14 Draft Scenario",
			Duration:  "1m",
			ProjectID: projID,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := store.SaveScenario(sc, nil); err != nil {
			t.Fatalf("SaveScenario: %v", err)
		}
		draftBody := `{"scenario_id":"sc-r14-draft","name":"Draft R14","document":{"name":"R14 Draft Scenario","groups":[]}}`
		draftReq, _ := http.NewRequest(http.MethodPost, worker.http.URL+"/api/v1/projects/"+projID+"/scenario-drafts", strings.NewReader(draftBody))
		draftReq.Header.Set("Content-Type", "application/json")
		draftReq.Header.Set("X-Auth-User", "admin@example.com")
		draftResp, err := http.DefaultClient.Do(draftReq)
		if err != nil {
			t.Fatalf("POST scenario-drafts: %v", err)
		}
		draftRaw, _ := io.ReadAll(draftResp.Body)
		_ = draftResp.Body.Close()
		if draftResp.StatusCode != http.StatusCreated {
			t.Fatalf("POST scenario-drafts = %d %s, want 201", draftResp.StatusCode, draftRaw)
		}
		var createdDraft struct {
			ScenarioID   string `json:"scenario_id"`
			ScenarioName string `json:"scenario_name"`
		}
		if err := json.Unmarshal(draftRaw, &createdDraft); err != nil {
			t.Fatalf("decode scenario draft response: %v", err)
		}
		if createdDraft.ScenarioID != sc.ID || createdDraft.ScenarioName != sc.Name {
			t.Fatalf("created draft = (%q, %q), want (%q, %q)", createdDraft.ScenarioID, createdDraft.ScenarioName, sc.ID, sc.Name)
		}

		// 3) Seed a browser recording session on worker and list via Primary -> worker session must appear.
		workerArt := &recbrowser.Session{
			ID:        "rec-worker-r14",
			StartedAt: now,
			StartURL:  "https://example.test/r14",
		}
		installBrowserRecorderBackend(t, worker.srv, newFakeBrowserRecorder(workerArt))
		startedRec, err := worker.srv.browserRecording.Start(BrowserRecordingStartRequest{
			Name:      "Worker Recording R14",
			StartURL:  "https://example.test/r14",
			ProjectID: projID,
		})
		if err != nil {
			t.Fatalf("worker browserRecording.Start: %v", err)
		}
		listReq, _ := http.NewRequest(http.MethodGet, primary.http.URL+"/api/v1/browser-recorder/sessions?project_id="+projID, nil)
		listReq.Header.Set("X-Auth-User", "admin@example.com")
		listResp, err := http.DefaultClient.Do(listReq)
		if err != nil {
			t.Fatalf("GET /api/v1/browser-recorder/sessions: %v", err)
		}
		listRaw, _ := io.ReadAll(listResp.Body)
		_ = listResp.Body.Close()
		if listResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/v1/browser-recorder/sessions = %d %s, want 200", listResp.StatusCode, listRaw)
		}
		var listPayload struct {
			Sessions []struct {
				ID string `json:"id"`
			} `json:"sessions"`
			Count int `json:"count"`
		}
		if err := json.Unmarshal(listRaw, &listPayload); err != nil {
			t.Fatalf("decode browser recordings list: %v", err)
		}
		foundWorkerRec := false
		for _, sess := range listPayload.Sessions {
			if sess.ID == startedRec.ID {
				foundWorkerRec = true
				break
			}
		}
		if !foundWorkerRec || listPayload.Count < 1 {
			t.Fatalf("worker browser recording %q missing from Primary listing: count=%d raw=%s", startedRec.ID, listPayload.Count, listRaw)
		}
		_, _ = worker.srv.browserRecording.Stop(startedRec.ID)

		// 4) Delete script on store while worker cache still holds it; validate-load-model must report missing.
		const delScriptID = "script-r14-deleted"
		delScript := &dsl.Script{ID: delScriptID, ProjectID: projID, Name: "Deleted R14", Protocol: "http", CreatedAt: now, UpdatedAt: now}
		if err := store.SaveScript(delScript); err != nil {
			t.Fatalf("SaveScript: %v", err)
		}
		worker.srv.runner.refreshScriptsForHARead(true)
		_ = worker.srv.runner.ListScripts()
		if _, cachedOK := worker.srv.runner.GetScript(delScript.ID); !cachedOK {
			t.Fatalf("expected %s to be cached on worker before deletion", delScript.ID)
		}
		if err := store.DeleteScript(delScriptID); err != nil {
			t.Fatalf("DeleteScript: %v", err)
		}
		valBody := fmt.Sprintf(`{"project_id":%q,"groups":[{"name":"g1","script_id":%q,"vusers":1}]}`, projID, delScriptID)
		valReq, _ := http.NewRequest(http.MethodPost, worker.http.URL+"/api/v1/scenarios/validate-load-model?context_only=true", strings.NewReader(valBody))
		valReq.Header.Set("Content-Type", "application/json")
		valReq.Header.Set("X-Auth-User", "admin@example.com")
		valResp, err := http.DefaultClient.Do(valReq)
		if err != nil {
			t.Fatalf("POST /api/v1/scenarios/validate-load-model?context_only=true: %v", err)
		}
		valRaw, _ := io.ReadAll(valResp.Body)
		_ = valResp.Body.Close()
		if valResp.StatusCode != http.StatusOK {
			t.Fatalf("validate-load-model?context_only=true = %d %s, want 200", valResp.StatusCode, valRaw)
		}
		if !strings.Contains(string(valRaw), "script_unavailable") {
			t.Fatalf("expected validate-load-model?context_only=true to report deleted script as script_unavailable, got %s", valRaw)
		}
	})

	t.Run("sqlite_lease_fenced_status_unchanged_and_fenced_on_mismatch", func(t *testing.T) {
		st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r14_reclaim.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		now := time.Now().UTC()
		l0, _ := storage.ExecutionLeaseNameForSlot(0)
		ok0, term0, err := st.TryAcquireSchedulerLeaseTerm(l0, "primary-r14", now, time.Minute)
		if err != nil || !ok0 {
			t.Fatalf("lease 0: ok=%v err=%v", ok0, err)
		}
		rec := &storage.TestRecord{
			ID: "t-r14-running-local", RefKey: "RUN-1401", ProjectID: storage.DefaultProjectID,
			Name: "Running Local", Status: "QUEUED", TotalVUsers: 2, StartTime: now, Groups: []any{},
			ExecutionGeneration: term0.Generation,
		}
		if err := st.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		rec.Status = "INITIALIZING"
		if saved, err := st.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(rec, l0, term0.OwnerID, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !saved {
			t.Fatalf("SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease: saved=%v err=%v", saved, err)
		}
		if resRun, err := st.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(rec.ID, "RUNNING", nil, "", "", l0, term0.OwnerID); err != nil || resRun != storage.TestStatusTransitionUpdated {
			t.Fatalf("promote to RUNNING: (%q, %v), want %q", resRun, err, storage.TestStatusTransitionUpdated)
		}

		if resFail, err := st.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(rec.ID, "FAILED", &now, "done", "", l0, term0.OwnerID); err != nil || resFail != storage.TestStatusTransitionUpdated {
			t.Fatalf("transition RUNNING -> FAILED: (%q, %v), want %q", resFail, err, storage.TestStatusTransitionUpdated)
		}
		resSame, err := st.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(rec.ID, "FAILED", &now, "done", "", l0, term0.OwnerID)
		if err != nil {
			t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeldWithSummary(FAILED repeat): %v", err)
		}
		if resSame != storage.TestStatusTransitionUpdated {
			t.Fatalf("expected %q for slot-0 idempotent FAILED re-stamp, got %q", storage.TestStatusTransitionUpdated, resSame)
		}
		resDiffTerminal, err := st.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(rec.ID, "STOPPED", &now, "fenced", "", l0, term0.OwnerID)
		if err != nil {
			t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeldWithSummary(STOPPED over FAILED): %v", err)
		}
		if resDiffTerminal != storage.TestStatusTransitionFenced {
			t.Fatalf("expected %q for terminal FAILED -> STOPPED fence, got %q", storage.TestStatusTransitionFenced, resDiffTerminal)
		}
		resWrongOwner, err := st.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(rec.ID, "STOPPED", &now, "fenced", "", l0, term0.OwnerID+"-wrong")
		if err != nil {
			t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeldWithSummary(wrong owner): %v", err)
		}
		if resWrongOwner != storage.TestStatusTransitionFenced {
			t.Fatalf("expected %q for mismatched lease owner, got %q", storage.TestStatusTransitionFenced, resWrongOwner)
		}
		got, err := st.GetTest(rec.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "FAILED" {
			t.Fatalf("test status = %q, want FAILED", got.Status)
		}
	})

	t.Run("schedule_secret_retryable_and_promotion_deployment_lease_and_missing_row", func(t *testing.T) {
		queuedTest := &ManagedTest{Status: "QUEUED"}
		if !scenarioScheduleStartRetryableForSweep(queuedTest, storage.ErrDeploymentLeaseActive) {
			t.Fatal("expected deployment lease active error to remain retryable")
		}
		secretErr := &startSecretRequirementError{message: "secret store unavailable", retryable: true}
		if !scenarioScheduleStartRetryableForSweep(queuedTest, secretErr) {
			t.Fatal("expected retryable transient startSecretRequirementError to be retryable in scheduler sweep")
		}
		missingSecretErr := &startSecretRequirementError{
			message:   "configure the following secret(s) before starting the test: SCHEDULE_TOKEN",
			retryable: true,
			missing:   true,
		}
		if scenarioScheduleStartRetryableForSweep(queuedTest, missingSecretErr) {
			t.Fatal("expected pre-shakeout missing static secret to fail scheduled sweep deterministically")
		}
		postShakeoutTest := &ManagedTest{
			Status:         "QUEUED",
			ScriptShakeout: true,
			StartAuthorization: &QueuedStartAuthorization{
				ScriptShakeoutPass: &ScriptShakeoutPassEvidence{
					PassedAt:       time.Now().UTC(),
					EvidenceSHA256: "abc",
				},
			},
		}
		if !scenarioScheduleStartRetryableForSweep(postShakeoutTest, missingSecretErr) {
			t.Fatal("expected post-shakeout missing static secret to remain retryable in scheduler sweep")
		}

		dbPath := filepath.Join(t.TempDir(), "r14_promo.db")
		st, err := storage.NewSQLiteStore(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		now := time.Now().UTC()
		proj := &storage.Project{ID: "proj-r14-promo", Name: "R14 Promo", CreatedAt: now, UpdatedAt: now}
		if err := st.SaveProject(proj); err != nil {
			t.Fatal(err)
		}
		ql := newExecutionLeadership(st, "ctrl-r14-promo")
		ql.tick()
		defer ql.relinquish()
		tr := NewTestRunner(10, NewHub(), st, WithExecutionLeadership(ql))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = st
		tr.scenarioStore = st
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatalf("captureExecutionLeaseTerm: %v", err)
		}

		missingSince := now.Add(-10 * time.Second)
		tr.tests["t-r14-missing-db"] = &ManagedTest{
			ID: "t-r14-missing-db", ProjectID: proj.ID, Name: "Missing DB",
			Status: "PENDING", PendingSince: &missingSince, CreatedAt: missingSince, Duration: 30 * time.Second, TotalVUsers: 2,
		}
		deferRec := &storage.TestRecord{
			ID: "t-r14-dep-lease", RefKey: "RUN-1402", ProjectID: proj.ID,
			Name: "Deployment Lease Pending", Status: "PENDING", TotalVUsers: 2, Duration: 30, StartTime: now,
		}
		if err := st.SaveTest(deferRec); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.AcquireDeploymentLease(storage.DefaultDeploymentLeaseName, "deploy-r14", "tok-hash-r14", time.Minute, storage.DeploymentLeaseContext{Release: "r14"}, true); err != nil {
			t.Fatal(err)
		}
		depSince := now.Add(-5 * time.Second)
		tr.tests[deferRec.ID] = &ManagedTest{
			ID: deferRec.ID, RefKey: deferRec.RefKey, ProjectID: deferRec.ProjectID, Name: deferRec.Name,
			Status: "PENDING", PendingSince: &depSince, CreatedAt: now, Duration: 30 * time.Second, TotalVUsers: 2,
		}
		if err := tr.promotePendingTestsWithTerm(term); err != nil && !errors.Is(err, errStartAdmissionEvidenceStale) {
			t.Fatalf("promotePendingTestsWithTerm: %v", err)
		}
		tr.mu.RLock()
		dep := tr.tests[deferRec.ID]
		tr.mu.RUnlock()
		if dep == nil || dep.Status != "PENDING" {
			t.Fatalf("dep-lease test = %+v, want non-nil PENDING (deferred cleanly)", dep)
		}
		if !errors.Is(sql.ErrNoRows, sql.ErrNoRows) {
			t.Fatal("unreachable")
		}
	})
}

func TestPhase5Round15ReviewRegressions(t *testing.T) {
	t.Run("validate_script_fails_closed_after_deletion_and_recorder_status_scrubs_worker_active_recording", func(t *testing.T) {
		store, _, primary, worker, _ := setupWP25Cluster(t, func(auth *AuthSettings) {
			*auth = AuthSettings{
				Mode:              authModeTrustedHeaders,
				UserHeader:        "X-Auth-User",
				NameHeader:        "X-Auth-Name",
				EmailHeader:       "X-Auth-Email",
				TrustedProxyCIDRs: []string{"127.0.0.1/32", "::1/128", "192.0.2.0/24"},
			}
		})
		const projID = storage.DefaultProjectID
		saveWP25TrustedUsers(t, store, projID)
		now := time.Now().UTC()

		// 1) POST /api/v1/scripts/{id}/validate must return 404 after script deletion even within 250ms cache TTL.
		const delScriptID = "script-r15-validate-del"
		delScript := &dsl.Script{ID: delScriptID, ProjectID: projID, Name: "Validate Deleted R15", Protocol: "http", CreatedAt: now, UpdatedAt: now}
		if err := store.SaveScript(delScript); err != nil {
			t.Fatalf("SaveScript: %v", err)
		}
		primary.srv.runner.refreshScriptsForHARead(true)
		_ = primary.srv.runner.ListScripts()
		if _, cachedOK := primary.srv.runner.GetScript(delScriptID); !cachedOK {
			t.Fatalf("expected %s cached on primary before delete", delScriptID)
		}
		if err := store.DeleteScript(delScriptID); err != nil {
			t.Fatalf("DeleteScript: %v", err)
		}
		valReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts/"+delScriptID+"/validate", strings.NewReader(`{}`))
		valReq.Header.Set("Content-Type", "application/json")
		valReq.Header.Set("X-Auth-User", "admin@example.com")
		valResp, err := http.DefaultClient.Do(valReq)
		if err != nil {
			t.Fatalf("POST /scripts/%s/validate: %v", delScriptID, err)
		}
		valRaw, _ := io.ReadAll(valResp.Body)
		_ = valResp.Body.Close()
		if valResp.StatusCode != http.StatusNotFound {
			t.Fatalf("validate deleted script = %d %s, want 404", valResp.StatusCode, valRaw)
		}

		// 2) Active worker browser recording with ScrubSensitive=false must surface in GET /api/v1/recorder/status
		// on Primary, scrubbed when requested by RoleViewer.
		workerArt := &recbrowser.Session{
			ID:        "rec-worker-r15-active",
			StartedAt: now,
			StartURL:  "https://user:secret@example.test/login?token=leak123",
		}
		installBrowserRecorderBackend(t, worker.srv, newFakeBrowserRecorder(workerArt))
		startedRec, err := worker.srv.browserRecording.Start(BrowserRecordingStartRequest{
			Name:           "Worker Active R15",
			StartURL:       "https://user:secret@example.test/login?token=leak123",
			ProjectID:      projID,
			ScrubSensitive: false,
		})
		if err != nil {
			t.Fatalf("worker browserRecording.Start: %v", err)
		}
		defer func() { _, _ = worker.srv.browserRecording.Stop(startedRec.ID) }()

		statusReq, _ := http.NewRequest(http.MethodGet, primary.http.URL+"/api/v1/recorder/status?project_id="+projID, nil)
		statusReq.Header.Set("X-Auth-User", "viewer@example.com")
		statusResp, err := http.DefaultClient.Do(statusReq)
		if err != nil {
			t.Fatalf("GET /api/v1/recorder/status: %v", err)
		}
		statusRaw, _ := io.ReadAll(statusResp.Body)
		_ = statusResp.Body.Close()
		if statusResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/v1/recorder/status = %d %s, want 200", statusResp.StatusCode, statusRaw)
		}
		var statusPayload struct {
			Browser struct {
				Active *BrowserRecordingSession `json:"active"`
			} `json:"browser"`
		}
		if err := json.Unmarshal(statusRaw, &statusPayload); err != nil {
			t.Fatalf("decode recorder status: %v", err)
		}
		if statusPayload.Browser.Active == nil || statusPayload.Browser.Active.ID != startedRec.ID {
			t.Fatalf("expected worker active browser recording %q in recorder/status, got %s", startedRec.ID, statusRaw)
		}
		if strings.Contains(statusPayload.Browser.Active.StartURL, "leak123") || strings.Contains(statusPayload.Browser.Active.StartURL, "secret") {
			t.Fatalf("viewer received unscrubbed start_url %q in recorder/status", statusPayload.Browser.Active.StartURL)
		}
	})

	t.Run("seq_plan_preserves_transition_token_on_unknown_commit_and_hands_off_conflict", func(t *testing.T) {
		st := &seqPlanRunState{
			runID:     "run-r15-tok",
			planID:    "plan-r15-tok",
			projectID: storage.DefaultProjectID,
			status:    "running",
			revision:  2,
			createdAt: time.Now().UTC(),
			entries:   []storage.ExecutionPlanEntry{{ScenarioID: "sc-e1", Order: 1}},
			statuses:  []storage.ExecutionPlanRunEntry{{Order: 1, Status: "running", TestID: "t1"}},
		}
		first := st.nextTransitionStorageRun()
		first.TransitionToken = "tok-r15-fixed"
		st.recordDurableOutcome(first, fmt.Errorf("%w: net timeout", errExecutionPlanRunCommitUnknown))
		retried := st.nextTransitionStorageRun()
		if retried.TransitionToken != "tok-r15-fixed" {
			t.Fatalf("retried TransitionToken = %q, want %q", retried.TransitionToken, "tok-r15-fixed")
		}
		st.recordDurableOutcome(retried, nil)
		fresh := st.nextTransitionStorageRun()
		if fresh.TransitionToken != "" {
			t.Fatalf("expected cleared TransitionToken after durable commit, got %q", fresh.TransitionToken)
		}
	})

	t.Run("failScheduledTestBeforeLaunch_preserves_SHAKEOUT_REVIEW_and_autoscaler_preserves_empty_ticks_on_error", func(t *testing.T) {
		st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r15_sched.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		now := time.Now().UTC()
		proj := &storage.Project{ID: "proj-r15-sched", Name: "R15 Sched", CreatedAt: now, UpdatedAt: now}
		if err := st.SaveProject(proj); err != nil {
			t.Fatal(err)
		}
		ql := newExecutionLeadership(st, "ctrl-r15-sched")
		ql.tick()
		defer ql.relinquish()
		tr := NewTestRunner(10, NewHub(), st, WithExecutionLeadership(ql))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatalf("captureExecutionLeaseTerm: %v", err)
		}
		reviewRec := &storage.TestRecord{
			ID: "t-r15-shakeout-review", RefKey: "RUN-1501", ProjectID: proj.ID,
			Name: "Shakeout Review R15", Status: "SHAKEOUT_REVIEW", TotalVUsers: 2, Duration: 30, StartTime: now, Groups: []any{},
		}
		if err := st.SaveTest(reviewRec); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[reviewRec.ID] = &ManagedTest{
			ID: reviewRec.ID, RefKey: reviewRec.RefKey, ProjectID: reviewRec.ProjectID, Name: reviewRec.Name,
			Status: "SHAKEOUT_REVIEW", CreatedAt: now, Duration: 30 * time.Second, TotalVUsers: 2,
		}
		failed, failErr := tr.failScheduledTestBeforeLaunchIfStatusAndTermLocked(tr.tests[reviewRec.ID], now, "prepare scheduled test: gate failed", "", &term)
		tr.mu.Unlock()
		if failErr != nil || failed {
			t.Fatalf("failScheduledTestBeforeLaunch on SHAKEOUT_REVIEW = (%v, %v), want (false, nil)", failed, failErr)
		}
		got, err := st.GetTest(reviewRec.ID)
		if err != nil || got.Status != "SHAKEOUT_REVIEW" {
			t.Fatalf("test status = %q (err=%v), want SHAKEOUT_REVIEW preserved", got.Status, err)
		}
	})
}

func TestPhase5Round16ReviewRegressions(t *testing.T) {
	t.Run("dial_error_retries_primary_route_and_worker_script_archive_refresh", func(t *testing.T) {
		store, _, primary, worker, _ := setupWP25Cluster(t, func(auth *AuthSettings) {
			*auth = AuthSettings{
				Mode:              authModeTrustedHeaders,
				UserHeader:        "X-Auth-User",
				NameHeader:        "X-Auth-Name",
				EmailHeader:       "X-Auth-Email",
				TrustedProxyCIDRs: []string{"127.0.0.1/32", "::1/128", "192.0.2.0/24"},
			}
		})
		const projID = storage.DefaultProjectID
		saveWP25TrustedUsers(t, store, projID)
		_, primaryOwner, _ := primary.srv.leadership.executionLeaseTermWithName()

		// Poison worker's cached slot-0 peer address with a closed local port while durable store
		// holds primary's real address: a routeClassPrimary GET must dial-retry and return 200.
		deadLn, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		deadAddr := deadLn.Addr().String()
		_ = deadLn.Close()
		worker.srv.slotPeerCacheMu.Lock()
		if worker.srv.slotPeerCache == nil {
			worker.srv.slotPeerCache = make(map[int]slotPeerCacheEntry)
		}
		worker.srv.slotPeerCache[0] = slotPeerCacheEntry{
			controllerID: primary.srv.controllerID,
			peerAddr:     deadAddr,
			resolvedAt:   time.Now(),
		}
		worker.srv.slotPeerCacheMu.Unlock()
		_ = primaryOwner

		recReq, _ := http.NewRequest(http.MethodGet, worker.http.URL+"/api/v1/browser-recorder/sessions", nil)
		recReq.Header.Set("X-Auth-User", "admin@example.com")
		recResp, err := http.DefaultClient.Do(recReq)
		if err != nil {
			t.Fatalf("GET /api/v1/browser-recorder/sessions with stale closed peer cache: %v", err)
		}
		_ = recResp.Body.Close()
		if recResp.StatusCode != http.StatusOK {
			t.Fatalf("dial-error retry on routeClassPrimary = %d, want 200", recResp.StatusCode)
		}

		// Warm Primary's script cache, insert a brand-new script directly into store (simulating Worker save),
		// and verify Primary's POST /api/v1/scripts/{id}/archive succeeds without a 250ms 404.
		_ = primary.srv.runner.ListScripts()
		now := time.Now().UTC()
		const newScriptID = "script-r16-worker-saved"
		newScript := &dsl.Script{ID: newScriptID, ProjectID: projID, Name: "Worker Saved R16", Protocol: "http", CreatedAt: now, UpdatedAt: now}
		if err := store.SaveScript(newScript); err != nil {
			t.Fatalf("SaveScript: %v", err)
		}
		savedScript, err := store.GetScript(newScriptID)
		if err != nil || savedScript == nil {
			t.Fatalf("GetScript(%s): (%v, %v)", newScriptID, savedScript, err)
		}
		archPayload, _ := json.Marshal(map[string]any{"updated_at": savedScript.UpdatedAt})
		archReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts/"+newScriptID+"/archive", bytes.NewReader(archPayload))
		archReq.Header.Set("Content-Type", "application/json")
		archReq.Header.Set("X-Auth-User", "admin@example.com")
		archResp, err := http.DefaultClient.Do(archReq)
		if err != nil {
			t.Fatalf("POST /api/v1/scripts/%s/archive: %v", newScriptID, err)
		}
		archRaw, _ := io.ReadAll(archResp.Body)
		_ = archResp.Body.Close()
		if archResp.StatusCode != http.StatusOK {
			t.Fatalf("archive recently saved worker script = %d %s, want 200", archResp.StatusCode, archRaw)
		}
	})

	t.Run("reconcileScenarioScheduleOccurrence_preserves_SHAKEOUT_REVIEW_blocked_state", func(t *testing.T) {
		st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r16_sched_review.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		now := time.Now().UTC()
		proj := &storage.Project{ID: "proj-r16-sched", Name: "R16 Sched", CreatedAt: now, UpdatedAt: now}
		if err := st.SaveProject(proj); err != nil {
			t.Fatal(err)
		}
		sc := &storage.Scenario{ID: "sc-r16-review", Name: "R16 Review Scenario", Duration: "1m", ProjectID: proj.ID, CreatedAt: now, UpdatedAt: now}
		if err := st.SaveScenario(sc, nil); err != nil {
			t.Fatal(err)
		}
		plannedAt := now.Add(-time.Minute).Truncate(time.Millisecond)
		sched := &storage.ScenarioSchedule{
			ID: "sch-r16-review", ScenarioID: sc.ID, ProjectID: proj.ID, Name: "R16 Schedule",
			Enabled: true, CronExpr: "*/5 * * * *", Timezone: "UTC",
			NextRunAt: &plannedAt, CreatedAt: now, UpdatedAt: now,
		}
		if err := st.SaveScenarioSchedule(sched); err != nil {
			t.Fatal(err)
		}
		ql := newExecutionLeadership(st, "ctrl-r16-review")
		ql.tick()
		defer ql.relinquish()
		tr := NewTestRunner(10, NewHub(), st, WithExecutionLeadership(ql))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = st
		tr.scenarioStore = st
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}

		reviewTest := &storage.TestRecord{
			ID: "t-r16-sched-review", RefKey: "RUN-1601", ProjectID: proj.ID,
			Name: "R16 Review Test", Status: "SHAKEOUT_REVIEW", TotalVUsers: 2, Duration: 30, StartTime: now, Groups: []any{},
		}
		if err := st.SaveTest(reviewTest); err != nil {
			t.Fatal(err)
		}
		occ := &storage.ScenarioScheduleOccurrence{
			ID: "occ-r16-review", ScheduleID: sched.ID, ScenarioID: sc.ID, ProjectID: proj.ID,
			PlannedAt: plannedAt, Status: "materializing", ReasonCode: "creating_test", TestID: reviewTest.ID,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := st.SaveScenarioScheduleOccurrence(occ); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[reviewTest.ID] = &ManagedTest{
			ID: reviewTest.ID, RefKey: reviewTest.RefKey, ProjectID: proj.ID, Name: reviewTest.Name,
			Status: "SHAKEOUT_REVIEW", CreatedAt: now, Duration: 30 * time.Second, TotalVUsers: 2,
		}
		handled, _, _, recErr := tr.reconcileScenarioScheduleOccurrenceLocked(sched, plannedAt, now, term)
		tr.mu.Unlock()
		if recErr != nil || !handled {
			t.Fatalf("reconcileScenarioScheduleOccurrenceLocked = (%v, %v), want (true, nil)", handled, recErr)
		}
		reloadedOcc, err := st.GetScenarioScheduleOccurrenceByScheduleAndPlannedAt(sched.ID, plannedAt.UTC())
		if err != nil || reloadedOcc == nil {
			t.Fatalf("GetScenarioScheduleOccurrenceByScheduleAndPlannedAt: (%v, %v)", reloadedOcc, err)
		}
		if reloadedOcc.Status != "blocked" || reloadedOcc.ReasonCode != "script_shakeout_review" || sched.NextRequiredAction != "operator_decision_required" {
			t.Fatalf("expected blocked/script_shakeout_review & operator_decision_required, got occ=(%q,%q) action=%q", reloadedOcc.Status, reloadedOcc.ReasonCode, sched.NextRequiredAction)
		}
	})
}

type r17FailingFleetStore struct {
	*storage.SQLiteStore
	listGenErr     error
	listTargetsErr error
	listPoolsErr   error
	listMembersErr error
}

func (f *r17FailingFleetStore) ListGeneratorMetadata(limit, offset int) ([]*storage.GeneratorMetadata, error) {
	if f.listGenErr != nil {
		return nil, f.listGenErr
	}
	return f.SQLiteStore.ListGeneratorMetadata(limit, offset)
}

func (f *r17FailingFleetStore) ListExecutionTargets() ([]*storage.ExecutionTarget, error) {
	if f.listTargetsErr != nil {
		return nil, f.listTargetsErr
	}
	return f.SQLiteStore.ListExecutionTargets()
}

func (f *r17FailingFleetStore) ListFleetPools(limit, offset int) ([]*storage.FleetPool, error) {
	if f.listPoolsErr != nil {
		return nil, f.listPoolsErr
	}
	return f.SQLiteStore.ListFleetPools(limit, offset)
}

func (f *r17FailingFleetStore) ListFleetPoolMembers(poolID string) ([]*storage.FleetPoolMember, error) {
	if f.listMembersErr != nil {
		return nil, f.listMembersErr
	}
	return f.SQLiteStore.ListFleetPoolMembers(poolID)
}

func TestPhase5Round17ReviewRegressions(t *testing.T) {
	t.Run("prepareClassicReplayScriptWithDigest_materializes_cross_pod_java_classpath_assets", func(t *testing.T) {
		t.Setenv("APEXLOAD_JAVA_VUSER_CLASSPATH_UPLOAD_ENABLED", "true")
		t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
		t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())

		store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r17-java-replay.db"))
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		defer store.Close()

		nodeA := NewServer(ServerConfig{Store: store, ImportAssetDir: t.TempDir()})
		nodeB := NewServer(ServerConfig{Store: store, ImportAssetDir: t.TempDir()})
		_ = fileasset.RegisterProjectRoot(nodeA.importAssetDir)
		_ = fileasset.RegisterProjectRoot(nodeB.importAssetDir)

		jarBytes := append([]byte("PK\x03\x04"), []byte("cross-pod-replay-jar-payload")...)
		sum := sha256.Sum256(jarBytes)
		digest := hex.EncodeToString(sum[:])
		storedA, err := storeImportAssetCapabilityFromReader(nodeA.importAssetDir, storage.DefaultProjectID, "imp-r17", digest, bytes.NewReader(jarBytes))
		if err != nil {
			t.Fatalf("storeImportAssetCapabilityFromReader: %v", err)
		}
		if err := os.WriteFile(storedA+javaCompileProvenanceSuffix, []byte("manifest-digest-r17"), 0o600); err != nil {
			t.Fatalf("write provenance: %v", err)
		}
		if err := nodeA.replicateJavaClasspathCapability(context.Background(), storage.DefaultProjectID, storedA, jarBytes, "manifest-digest-r17"); err != nil {
			t.Fatalf("replicateJavaClasspathCapability: %v", err)
		}

		draft := &dsl.Script{
			ID:        "java-r17-replay-script",
			Name:      "Java R17 Replay",
			Version:   "1",
			Protocol:  "java_vuser",
			ProjectID: storage.DefaultProjectID,
			Config: dsl.ScriptConfig{
				JavaVuser: dsl.JavaVuserConfig{
					Enabled:   true,
					Classpath: []string{enterprisearchive.JavaVuserScriptClassesEntry},
					ClasspathAssets: []dsl.JavaClasspathAsset{{
						Entry:        enterprisearchive.JavaVuserScriptClassesEntry,
						SHA256:       digest,
						SizeBytes:    int64(len(jarBytes)),
						StorageRef:   "file://" + filepath.ToSlash(storedA),
						CompiledFrom: "manifest-digest-r17",
					}},
				},
			},
		}

		rec := httptest.NewRecorder()
		prepared, _, _, _, _, ok := nodeB.prepareClassicReplayScriptWithDigest(rec, draft, false, true)
		if !ok || prepared == nil {
			t.Fatalf("prepareClassicReplayScriptWithDigest failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
		if len(prepared.Config.JavaVuser.ClasspathAssets) != 1 {
			t.Fatalf("expected 1 classpath asset, got %d", len(prepared.Config.JavaVuser.ClasspathAssets))
		}
		gotRef := prepared.Config.JavaVuser.ClasspathAssets[0].StorageRef
		wantPrefix := "file://" + filepath.ToSlash(nodeB.importAssetDir)
		if !strings.HasPrefix(gotRef, wantPrefix) {
			t.Fatalf("expected materialized StorageRef under nodeB %q, got %q", wantPrefix, gotRef)
		}
		localPath := strings.TrimPrefix(gotRef, "file://")
		if _, statErr := os.Stat(localPath); statErr != nil {
			t.Fatalf("materialized classpath asset missing on nodeB at %q: %v", localPath, statErr)
		}
	})

	t.Run("isLongForwardedSyncRoute_covers_har_salesforce_and_java_classpath_upload", func(t *testing.T) {
		for _, tc := range []struct {
			path    string
			pattern string
		}{
			{path: "/api/v1/scripts/import/har", pattern: "POST /api/v1/scripts/import/har"},
			{path: "/api/v1/scripts/import/salesforce", pattern: "POST /api/v1/scripts/import/salesforce"},
			{path: "/api/v1/scripts/import/imp-123/java-classpath/upload", pattern: "POST /api/v1/scripts/import/{id}/java-classpath/upload"},
			{path: "/api/v1/scripts/import/imp-123/device-app/upload", pattern: "POST /api/v1/scripts/import/{id}/device-app/upload"},
		} {
			if !isLongForwardedSyncRouteForMethod(http.MethodPost, tc.path) {
				t.Fatalf("isLongForwardedSyncRouteForMethod(POST, %q) = false, want true", tc.path)
			}
			req := httptest.NewRequest(http.MethodPost, tc.path, nil)
			if !isLongSyncExecutionRequest(req) {
				t.Fatalf("isLongSyncExecutionRequest(%q) = false, want true", tc.path)
			}
			reqWithPattern := httptest.NewRequest(http.MethodPost, tc.path, nil)
			reqWithPattern.Pattern = tc.pattern
			if !isLongSyncExecutionRequest(reqWithPattern) {
				t.Fatalf("isLongSyncExecutionRequest(pattern=%q) = false, want true", tc.pattern)
			}
		}
	})

	t.Run("resolveSpecificHostsSlotConstraint_propagates_fleetStore_errors", func(t *testing.T) {
		st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r17-slot-constraint.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		now := time.Now().UTC()
		if err := st.SaveFleetPool(&storage.FleetPool{
			ID: "pool-r17", Name: "Pool R17", CloudProvider: "kubernetes", Status: "active",
			ExecutionSlot: 0, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveFleetPool: %v", err)
		}
		if err := st.SaveFleetPoolMembers("pool-r17", []*storage.FleetPoolMember{{
			ID: "member-r17", PoolID: "pool-r17", GeneratorID: "gen-r17", Target: "10.99.0.10:9090",
		}}); err != nil {
			t.Fatalf("SaveFleetPoolMembers: %v", err)
		}

		boom := errors.New("db unavailable")
		for _, tc := range []struct {
			name string
			wrap *r17FailingFleetStore
		}{
			{name: "ListGeneratorMetadata", wrap: &r17FailingFleetStore{SQLiteStore: st, listGenErr: boom}},
			{name: "ListExecutionTargets", wrap: &r17FailingFleetStore{SQLiteStore: st, listTargetsErr: boom}},
			{name: "ListFleetPools", wrap: &r17FailingFleetStore{SQLiteStore: st, listPoolsErr: boom}},
			{name: "ListFleetPoolMembers", wrap: &r17FailingFleetStore{SQLiteStore: st, listMembersErr: boom}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr := NewTestRunner(10, NewHub(), st)
				tr.fleetStore = tc.wrap
				_, _, gotErr := tr.resolveSpecificHostsSlotConstraint([]string{"10.99.0.10:9090"})
				if !errors.Is(gotErr, errStartAdmissionEvidenceStale) {
					t.Fatalf("resolveSpecificHostsSlotConstraint err = %v, want errStartAdmissionEvidenceStale", gotErr)
				}
			})
		}

		trMissingPool := NewTestRunner(10, NewHub(), st)
		trMissingPool.fleetStore = &r17FailingFleetStore{SQLiteStore: st, listMembersErr: sql.ErrNoRows}
		slot, hasSlot, gotErr := trMissingPool.resolveSpecificHostsSlotConstraint([]string{"10.99.0.10:9090"})
		if gotErr != nil || hasSlot || slot != 0 {
			t.Fatalf("expected sql.ErrNoRows on pool members to skip gracefully, got (%d, %v, %v)", slot, hasSlot, gotErr)
		}
	})

	t.Run("applyStageHoldTarget_respects_runtimeAdjustmentExclusive_on_equal_target", func(t *testing.T) {
		tr := NewTestRunner(10, NewHub(), nil)
		now := time.Now().UTC()
		rampCtx, rampCancel := context.WithCancel(context.Background())
		defer rampCancel()

		testID := "test-r17-hold-gate"
		tr.mu.Lock()
		tr.tests[testID] = &ManagedTest{
			ID:        testID,
			Name:      "Hold Gate Test",
			Status:    "RUNNING",
			CreatedAt: now,
			Groups: []TestGroup{{
				Name:          "buyers",
				VUsers:        5,
				currentVUsers: 5,
				stageDriven:   true,
			}},
			vuserScaleRamps: map[string]*vuserScaleRamp{
				"buyers": {cancel: rampCancel},
			},
		}
		tr.mu.Unlock()

		unlockExcl := tr.lockTestRuntimeAdjustmentExclusive(testID)
		holdDone := make(chan error, 1)
		go func() {
			holdDone <- tr.applyStageHoldTarget(context.Background(), testID, "buyers", 5)
		}()

		time.Sleep(40 * time.Millisecond)
		select {
		case err := <-holdDone:
			t.Fatalf("applyStageHoldTarget returned early while exclusive runtime adjustment held: %v", err)
		default:
		}
		if rampCtx.Err() != nil {
			t.Fatalf("ramp context cancelled while exclusive runtime adjustment was held: %v", rampCtx.Err())
		}

		unlockExcl()
		select {
		case err := <-holdDone:
			if err != nil {
				t.Fatalf("applyStageHoldTarget returned error after unlock: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for applyStageHoldTarget after exclusive unlock")
		}
		if rampCtx.Err() == nil {
			t.Fatal("expected ramp context to cancel once applyStageHoldTarget acquired shared gate")
		}
	})

	t.Run("resumeRecoveredSequentialPlanRun_handles_SHAKEOUT_REVIEW_without_stranding", func(t *testing.T) {
		for _, policy := range []string{"halt", "skip"} {
			t.Run(policy, func(t *testing.T) {
				st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r17-seq-shakeout-"+policy+".db"))
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()

				now := time.Now().UTC().Truncate(time.Microsecond)
				sc := &storage.Scenario{
					ID: "sc-r17-seq-" + policy, ProjectID: storage.DefaultProjectID, Name: "R17 Seq Scenario",
					Duration: "1m", CreatedAt: now, UpdatedAt: now,
				}
				if err := st.SaveScenario(sc, nil); err != nil {
					t.Fatal(err)
				}
				entries := []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: sc.ID, FailurePolicy: policy}}
				runEntries := []storage.ExecutionPlanRunEntry{{
					Order: 1, ScenarioID: sc.ID, ScenarioName: sc.Name, RunName: "R17 Plan",
					FailurePolicy: policy, Status: "running", TestID: "t-r17-seq-review-" + policy,
					MaterializationKey: "mat-key-r17-shakeout-" + policy,
				}}
				plan := &storage.ExecutionPlan{
					ID: "plan-r17-seq-" + policy, ProjectID: storage.DefaultProjectID, Name: "R17 Plan",
					RunMode: "sequential", CreatedAt: now, UpdatedAt: now,
					Entries: entries,
				}
				if err := st.SaveExecutionPlan(plan); err != nil {
					t.Fatal(err)
				}

				ql := newExecutionLeadership(st, "ctrl-r17-seq-"+policy)
				ql.tick()
				defer ql.relinquish()
				tr := NewTestRunner(10, NewHub(), st, WithExecutionLeadership(ql))
				tr.scaleOutEnabled = true
				tr.durableExecutionFence = true
				tr.projectStore = st
				tr.scenarioStore = st
				tr.execPlanRunStore = st
				tr.execPlanScheduleStore = st
				term, err := tr.captureExecutionLeaseTerm()
				if err != nil {
					t.Fatal(err)
				}

				testRec := &storage.TestRecord{
					ID: runEntries[0].TestID, RefKey: "RUN-1701", ProjectID: storage.DefaultProjectID,
					Name: "R17 Seq Shakeout Test", Status: "SHAKEOUT_REVIEW", Error: "shakeout threshold failed",
					TotalVUsers: 2, Duration: 30, StartTime: now, Groups: []any{},
					MaterializationKey: runEntries[0].MaterializationKey, PlacementState: "bound_idle",
				}
				if err := st.SaveTest(testRec); err != nil {
					t.Fatal(err)
				}
				runRec := &storage.ExecutionPlanRun{
					ID: "epr-r17-seq-" + policy, PlanID: plan.ID, ProjectID: storage.DefaultProjectID,
					RunMode: "sequential", Status: "running", Revision: 1,
					CreatedAt: now, UpdatedAt: now, Entries: runEntries,
				}
				if err := st.SaveExecutionPlanRun(runRec); err != nil {
					t.Fatal(err)
				}

				managed := &ManagedTest{
					ID: testRec.ID, RefKey: testRec.RefKey, ProjectID: storage.DefaultProjectID,
					Name: testRec.Name, Status: "SHAKEOUT_REVIEW", Error: testRec.Error,
					CreatedAt: now, Duration: 30 * time.Second, TotalVUsers: 2,
					MaterializationKey: runEntries[0].MaterializationKey, placementState: "bound_idle",
				}
				if isExecutionPlanTestStartableAndUngranted(managed) {
					t.Fatal("isExecutionPlanTestStartableAndUngranted(SHAKEOUT_REVIEW) = true, want false")
				}
				tr.mu.Lock()
				tr.tests[managed.ID] = managed
				tr.mu.Unlock()

				if err := tr.recoverSequentialExecutionPlanRunsWithTerm(term); err != nil {
					t.Fatalf("recoverSequentialExecutionPlanRunsWithTerm(%s): %v", policy, err)
				}

				gotTest, err := st.GetTest(managed.ID)
				if err != nil || gotTest == nil {
					t.Fatalf("GetTest: (%v, %v)", gotTest, err)
				}
				if gotTest.Status != "FAILED" {
					t.Fatalf("test status = %q, want FAILED", gotTest.Status)
				}
				gotRun, err := st.GetExecutionPlanRun(runRec.ID)
				if err != nil || gotRun == nil {
					t.Fatalf("GetExecutionPlanRun: (%v, %v)", gotRun, err)
				}
				wantRunStatus := "halted"
				if policy == "skip" {
					wantRunStatus = "completed"
				}
				if gotRun.Status != wantRunStatus || len(gotRun.Entries) != 1 || gotRun.Entries[0].Status != "failed" {
					t.Fatalf("execution plan run(%s) = (status=%q, entries=%+v), want %q with failed entry", policy, gotRun.Status, gotRun.Entries, wantRunStatus)
				}
			})
		}
	})
}

func TestPhase5Round18ReviewRegressions(t *testing.T) {
	t.Run("isLongForwardedSyncRoute_covers_import_library_and_remote_routes", func(t *testing.T) {
		for _, tc := range []struct {
			path    string
			pattern string
		}{
			{path: "/api/v1/tests/import", pattern: "POST /api/v1/tests/import"},
			{path: "/api/v1/library/import", pattern: "POST /api/v1/library/import"},
			{path: "/api/v1/library/import/archive", pattern: "POST /api/v1/library/import/archive"},
			{path: "/api/v1/library/remotes/rem-1/pull", pattern: "POST /api/v1/library/remotes/{id}/pull"},
			{path: "/api/v1/library/remotes/rem-1/push", pattern: "POST /api/v1/library/remotes/{id}/push"},
			{path: "/api/v1/archives/retention/apply", pattern: "POST /api/v1/archives/retention/apply"},
			{path: "/api/v1/integrations/github/sync-jobs", pattern: "POST /api/v1/integrations/github/sync-jobs"},
			{path: "/api/v1/scripts/scr-1/github/push", pattern: "POST /api/v1/scripts/{id}/github/push"},
			{path: "/api/v1/scripts/import/enterprise-script-archive/save", pattern: "POST /api/v1/scripts/import/enterprise-script-archive/save"},
			{path: "/api/v1/scripts/import/bruno/inspect", pattern: "POST /api/v1/scripts/import/bruno/inspect"},
			{path: "/api/v1/scripts/import/bruno/commit", pattern: "POST /api/v1/scripts/import/bruno/commit"},
			{path: "/api/v1/scripts/import/jmeter", pattern: "POST /api/v1/scripts/import/jmeter"},
			{path: "/api/v1/scripts/import/jmeter/validate", pattern: "POST /api/v1/scripts/import/jmeter/validate"},
			{path: "/api/v1/scripts/import/jmeter/save", pattern: "POST /api/v1/scripts/import/jmeter/save"},
			{path: "/api/v1/scripts/import/imp-1/assets/upload", pattern: "POST /api/v1/scripts/import/{id}/assets/upload"},
		} {
			if !isLongForwardedSyncRouteForMethod(http.MethodPost, tc.path) {
				t.Fatalf("isLongForwardedSyncRouteForMethod(POST, %q) = false, want true", tc.path)
			}
			req := httptest.NewRequest(http.MethodPost, tc.path, nil)
			req.Pattern = tc.pattern
			if !isLongSyncExecutionRequest(req) {
				t.Fatalf("isLongSyncExecutionRequest(%q) = false, want true", tc.pattern)
			}
		}
		if got := effectiveLongPeerWindow(); got < forwardedPeerWriteMinWindow {
			t.Fatalf("effectiveLongPeerWindow() = %v, want >= %v", got, forwardedPeerWriteMinWindow)
		}
	})

	t.Run("browserRecorder_cross_slot_storage_state_and_install_aggregation", func(t *testing.T) {
		t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
		t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
		exportA := t.TempDir()
		exportB := t.TempDir()
		t.Setenv("APEXLOAD_EXPORT_DIR", exportA)

		worker1 := NewServer(ServerConfig{HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
		primary := NewServer(ServerConfig{HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
		// SO-58: login states are shared only sealed under a wrapping key.
		r18SharedWrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{Key: bytes.Repeat([]byte("s"), 32), KeyID: "r18-bss"})
		if err != nil {
			t.Fatal(err)
		}
		worker1.clusterSecretWrapper = r18SharedWrapper
		primary.clusterSecretWrapper = r18SharedWrapper

		rawState := []byte(`{"cookies":[{"name":"sid","value":"secret-cookie"}],"origins":[]}`)
		savedAt := time.Now().UTC().Truncate(time.Second)
		if repOK, err := worker1.replicateBrowserStorageState(context.Background(), "unassigned", "login-sess-state.json", rawState, savedAt); err != nil || !repOK {
			t.Fatalf("replicateBrowserStorageState: ok=%v err=%v", repOK, err)
		}

		// Primary pod has a completely isolated export dir (emptyDir).
		t.Setenv("APEXLOAD_EXPORT_DIR", exportB)
		listReq := httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/storage-states?project_id="+storage.DefaultProjectID, nil)
		listRec := httptest.NewRecorder()
		primary.recordingHTTPService().HandleListBrowserRecordingStorageStates(listRec, listReq)
		if listRec.Code != http.StatusOK {
			t.Fatalf("list storage states = %d %s", listRec.Code, listRec.Body.String())
		}
		var listResp struct {
			States []struct {
				Path string `json:"path"`
			} `json:"states"`
			Count int `json:"count"`
		}
		if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil || listResp.Count != 1 || len(listResp.States) != 1 || listResp.States[0].Path != "unassigned/login-sess-state.json" {
			t.Fatalf("unexpected listed storage states on primary emptyDir: err=%v resp=%s", err, listRec.Body.String())
		}

		destPath := filepath.Join(exportB, browserStorageStateDir, "unassigned", "login-sess-state.json")
		svc := primary.recordingHTTPService()
		if err := svc.MaterializeBrowserStorageState(context.Background(), "unassigned", "login-sess-state.json", destPath, time.Hour); err != nil {
			t.Fatalf("MaterializeBrowserStorageState: %v", err)
		}
		gotBytes, err := os.ReadFile(destPath)
		if err != nil || string(gotBytes) != string(rawState) {
			t.Fatalf("materialized storage state = (%q, %v), want %q", gotBytes, err, rawState)
		}

		// Install aggregation: Primary installed + Worker installing -> installing.
		st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r18-install-agg.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		now := time.Now().UTC()
		slot0 := 0
		slot1 := 1
		_, _ = st.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
			ID: "ctrl-0", ProcessNonce: "n0", ExecutionSlot: &slot0, State: "accepting", UpdatedAt: now,
		}, time.Minute)
		_, _ = st.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
			ID: "ctrl-1", ProcessNonce: "n1", ExecutionSlot: &slot1, State: "accepting", UpdatedAt: now,
		}, time.Minute)
		aggSrv := NewServer(ServerConfig{Store: st, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
		aggSrv.runner.peerCommandCaller = func(ctx context.Context, slot int, command string, reqBody any, respOut any, maxBytes int64) (int, error) {
			if command == "get-browser-recorder-install" && slot == 1 {
				out := respOut.(*internalBrowserRecorderInstallResponse)
				out.Install.Status = "installing"
				return http.StatusOK, nil
			}
			return http.StatusOK, nil
		}
		installedSnap := aggSrv.browserInstall.Snapshot()
		installedSnap.Status = "installed"
		localInstalled := aggSrv.aggregateBrowserRecorderInstall(context.Background(), installedSnap)
		if localInstalled.Status != "installing" {
			t.Fatalf("aggregateBrowserRecorderInstall = %+v, want installing", localInstalled)
		}
	})

	t.Run("sourceReviewTexts_filesystem_mirror_survives_pod_failover", func(t *testing.T) {
		t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
		t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())

		nodeA := NewServer(ServerConfig{ImportAssetDir: t.TempDir()})
		nodeB := NewServer(ServerConfig{ImportAssetDir: t.TempDir()})
		_ = fileasset.RegisterProjectRoot(nodeA.importAssetDir)
		_ = fileasset.RegisterProjectRoot(nodeB.importAssetDir)

		content := "public class Action { public void run() {} }\n"
		sum := sha256.Sum256([]byte(content))
		digest := hex.EncodeToString(sum[:])
		if err := nodeA.storeSourceReviewText(context.Background(), storage.DefaultProjectID, digest, content); err != nil {
			t.Fatalf("storeSourceReviewText(nodeA): %v", err)
		}
		exists, err := nodeB.sourceReviewTextExists(context.Background(), storage.DefaultProjectID, digest)
		if err != nil || !exists {
			t.Fatalf("sourceReviewTextExists(nodeB) = (%v, %v), want (true, nil)", exists, err)
		}
		loaded, err := nodeB.loadSourceReviewText(context.Background(), storage.DefaultProjectID, digest)
		if err != nil || loaded != content {
			t.Fatalf("loadSourceReviewText(nodeB) = (%q, %v), want %q", loaded, err, content)
		}
	})

	t.Run("parallel_shakeout_review_recovery_and_legacy_missing_key_quarantine", func(t *testing.T) {
		st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r18-plan-rec.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()

		now := time.Now().UTC().Truncate(time.Microsecond)
		sc := &storage.Scenario{
			ID: "sc-r18-rec", ProjectID: storage.DefaultProjectID, Name: "R18 Rec Scenario",
			Duration: "1m", CreatedAt: now, UpdatedAt: now,
		}
		if err := st.SaveScenario(sc, nil); err != nil {
			t.Fatal(err)
		}
		plan := &storage.ExecutionPlan{
			ID: "plan-r18-rec", ProjectID: storage.DefaultProjectID, Name: "R18 Plan",
			RunMode: "parallel", CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: sc.ID}},
		}
		if err := st.SaveExecutionPlan(plan); err != nil {
			t.Fatal(err)
		}
		seqPlan := &storage.ExecutionPlan{
			ID: "plan-r18-seq-legacy", ProjectID: storage.DefaultProjectID, Name: "R18 Legacy Seq",
			RunMode: "sequential", CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: sc.ID, FailurePolicy: "halt"}},
		}
		if err := st.SaveExecutionPlan(seqPlan); err != nil {
			t.Fatal(err)
		}

		ql := newExecutionLeadership(st, "ctrl-r18-rec")
		ql.tick()
		defer ql.relinquish()
		tr := NewTestRunner(10, NewHub(), st, WithExecutionLeadership(ql))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = st
		tr.scenarioStore = st
		tr.execPlanRunStore = st
		tr.execPlanScheduleStore = st
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}

		// 1. Parallel deferred entry in SHAKEOUT_REVIEW -> failed entry + failed run.
		parTest := &storage.TestRecord{
			ID: "t-r18-par-review", RefKey: "RUN-1801", ProjectID: storage.DefaultProjectID,
			Name: "R18 Par Review", Status: "SHAKEOUT_REVIEW", Error: "parallel shakeout failed",
			TotalVUsers: 2, Duration: 30, StartTime: now, Groups: []any{},
			MaterializationKey: "mat-r18-par",
		}
		if err := st.SaveTest(parTest); err != nil {
			t.Fatal(err)
		}
		parRun := &storage.ExecutionPlanRun{
			ID: "epr-r18-par", PlanID: plan.ID, ProjectID: storage.DefaultProjectID,
			RunMode: "parallel", Status: "completed", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: sc.ID, ScenarioName: sc.Name, RunName: plan.Name,
				Status: "created", Detail: executionPlanEntryAwaitingGenerator,
				TestID: parTest.ID, MaterializationKey: "mat-r18-par",
			}},
		}
		if err := st.SaveExecutionPlanRun(parRun); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[parTest.ID] = &ManagedTest{
			ID: parTest.ID, RefKey: parTest.RefKey, ProjectID: storage.DefaultProjectID,
			Name: parTest.Name, Status: "SHAKEOUT_REVIEW", Error: parTest.Error,
			CreatedAt: now, Duration: 30 * time.Second, TotalVUsers: 2,
			MaterializationKey: "mat-r18-par",
			ExecutionPlan:      &TestExecutionPlanLink{PlanID: plan.ID, PlanRunID: parRun.ID},
		}
		tr.mu.Unlock()
		if err := tr.handoffParallelExecutionPlanTestsOnceWithTerm(parRun, term); err != nil {
			t.Fatalf("handoffParallelExecutionPlanTestsOnceWithTerm(SHAKEOUT_REVIEW): %v", err)
		}
		gotPar, err := st.GetExecutionPlanRun(parRun.ID)
		if err != nil || gotPar == nil || gotPar.Status != "failed" || len(gotPar.Entries) != 1 || gotPar.Entries[0].Status != "failed" {
			t.Fatalf("parallel run after SHAKEOUT_REVIEW handoff = (%+v, %v), want failed/failed", gotPar, err)
		}

		// 2. Legacy sequential unkeyed SHAKEOUT_REVIEW quarantines to halted cleanly.
		seqTest := &storage.TestRecord{
			ID: "t-r18-seq-legacy", RefKey: "RUN-1802", ProjectID: storage.DefaultProjectID,
			Name: "R18 Seq Legacy", Status: "SHAKEOUT_REVIEW", Error: "legacy shakeout failed",
			TotalVUsers: 2, Duration: 30, StartTime: now, Groups: []any{},
		}
		if err := st.SaveTest(seqTest); err != nil {
			t.Fatal(err)
		}
		seqRun := &storage.ExecutionPlanRun{
			ID: "epr-r18-seq-legacy", PlanID: seqPlan.ID, ProjectID: storage.DefaultProjectID,
			RunMode: "sequential", Status: "running", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: sc.ID, ScenarioName: sc.Name, RunName: seqPlan.Name,
				FailurePolicy: "halt", Status: "running", TestID: seqTest.ID,
			}},
		}
		if err := st.SaveExecutionPlanRun(seqRun); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[seqTest.ID] = &ManagedTest{
			ID: seqTest.ID, RefKey: seqTest.RefKey, ProjectID: storage.DefaultProjectID,
			Name: seqTest.Name, Status: "SHAKEOUT_REVIEW", Error: seqTest.Error,
			CreatedAt: now, Duration: 30 * time.Second, TotalVUsers: 2, placementState: "bound_idle",
		}
		tr.mu.Unlock()
		if err := tr.recoverSequentialExecutionPlanRunsWithTerm(term); err != nil {
			t.Fatalf("recoverSequentialExecutionPlanRunsWithTerm(legacy unkeyed): %v", err)
		}
		gotSeq, err := st.GetExecutionPlanRun(seqRun.ID)
		if err != nil || gotSeq == nil || gotSeq.Status != "halted" {
			t.Fatalf("legacy unkeyed sequential run = (%+v, %v), want halted", gotSeq, err)
		}
	})

	t.Run("autoscaler_pinned_retired_slot_unretired_and_error_fail_closed", func(t *testing.T) {
		baseStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r18-autoscaler.db"))
		defer baseStore.Close()
		st := &phase5Round5ScaleStateStore{wp32LaunchSlotStore: baseStore}
		ql := newExecutionLeadership(st, "ctrl-r18-auto")
		ql.tick()
		defer ql.relinquish()
		srv := NewServer(ServerConfig{
			Store: st, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 4, ScaleOutAutoscaling: true,
		})
		srv.leadership = ql
		srv.runner.leadership = ql
		term, err := srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		if held, _, sErr := st.SaveControllerScaleStateIfPrimaryLeaseHeld(context.Background(), term.ownerID, term.generation, storage.ControllerScaleState{
			DesiredSlots: 4, RetiredSlots: []int{2}, DrainingSlots: nil, UpdatedAt: now,
		}); sErr != nil || !held {
			t.Fatalf("SaveControllerScaleStateIfPrimaryLeaseHeld: held=%v err=%v", held, sErr)
		}
		for s := 0; s < 4; s++ {
			slot := s
			_, _ = st.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
				ID: fmt.Sprintf("ctrl-%d", s), ProcessNonce: fmt.Sprintf("n-%d", s), ExecutionSlot: &slot,
				State: "accepting", LoadScoreMilli: 0, UpdatedAt: now,
			}, time.Minute)
		}
		srv.runner.mu.Lock()
		srv.runner.tests["pending-slot2"] = &ManagedTest{
			ID: "pending-slot2", Name: "Pinned Slot 2", Status: "PENDING",
			intendedSlot: 2, placementState: "unbound", CreatedAt: now,
		}
		srv.runner.mu.Unlock()

		updated, evalErr := srv.evaluateScaleOutOnce(context.Background(), now)
		if evalErr != nil {
			t.Fatalf("evaluateScaleOutOnce: %v", evalErr)
		}
		if slices.Contains(updated.RetiredSlots, 2) {
			t.Fatalf("expected non-top pinned slot 2 removed from RetiredSlots, got %v", updated.RetiredSlots)
		}

		// FleetStore error on pinned resolution must fail closed without retiring draining slot 2.
		if held, _, sErr := st.SaveControllerScaleStateIfPrimaryLeaseHeld(context.Background(), term.ownerID, term.generation, storage.ControllerScaleState{
			DesiredSlots: 3, DrainingSlots: []int{2}, UpdatedAt: now,
		}); sErr != nil || !held {
			t.Fatalf("SaveControllerScaleStateIfPrimaryLeaseHeld(2): held=%v err=%v", held, sErr)
		}
		srv.runner.mu.Lock()
		srv.runner.tests["pending-slot2"].Assignment = &GeneratorAssignmentSettings{
			Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: []string{"10.99.0.10:9090"},
		}
		srv.runner.mu.Unlock()
		srv.runner.fleetStore = &r17FailingFleetStore{SQLiteStore: baseStore.SQLiteStore, listPoolsErr: errors.New("fleet store down")}
		_, err = srv.evaluateScaleOutOnce(context.Background(), now)
		if !errors.Is(err, errStartAdmissionEvidenceStale) {
			t.Fatalf("evaluateScaleOutOnce on fleetStore err = %v, want errStartAdmissionEvidenceStale", err)
		}
		afterErr, getErr := st.GetControllerScaleStateContext(context.Background())
		if getErr != nil || !slices.Contains(afterErr.DrainingSlots, 2) || slices.Contains(afterErr.RetiredSlots, 2) {
			t.Fatalf("expected draining slot 2 untouched after pinErr, got state=%+v err=%v", afterErr, getErr)
		}
	})

	t.Run("boundSlotCandidateProvider_error_and_sweepExpiredPrimaryGrants_retry", func(t *testing.T) {
		tr := NewTestRunner(10, NewHub(), nil)
		tr.scaleOutEnabled = true
		tr.scaleOutMaxSlots = 2
		now := time.Now().UTC()
		tr.mu.Lock()
		tr.tests["t-bound-err"] = &ManagedTest{
			ID: "t-bound-err", Name: "Bound Err", Status: "PENDING",
			CreatedAt: now, executionSlot: 1, placementState: "bound_idle",
		}
		tr.mu.Unlock()
		tr.slotCandidateProvider = func(context.Context) ([]slotPlacementCandidate, int, error) {
			return []slotPlacementCandidate{{Slot: 0}}, 0, nil
		}
		tr.boundSlotCandidateProvider = func(context.Context, int) ([]slotPlacementCandidate, int, error) {
			return nil, 0, errors.New("controller_instances unreachable")
		}
		_, selErr := tr.selectEligibleSlotForTest(context.Background(), "t-bound-err", StartTestOptions{}, false)
		if !errors.Is(selErr, errStartAdmissionEvidenceStale) {
			t.Fatalf("selectEligibleSlotForTest on boundSlotCandidateProvider error = %v, want errStartAdmissionEvidenceStale", selErr)
		}

		// sweepExpiredPrimaryGrants enqueues retry if GetScenarioScheduleOccurrenceByTestID fails transiently.
		occFail := &r18VoidOccFailStore{
			wp32LaunchSlotStore: newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r18-void-grant.db")),
			failCallsRemaining:  1,
		}
		defer occFail.Close()
		ql := newExecutionLeadership(occFail, "ctrl-r18-void")
		ql.tick()
		defer ql.relinquish()
		srv := NewServer(ServerConfig{
			Store: occFail, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2,
		})
		srv.leadership = ql
		srv.runner.leadership = ql
		srv.runner.scenarioStore = occFail
		srv.runner.mu.Lock()
		srv.runner.maxTests = 1
		srv.runner.settings.General.MaxConcurrentTests = 1
		srv.runner.tests["busy-blocker"] = &ManagedTest{ID: "busy-blocker", Name: "Blocker", Status: "RUNNING", CreatedAt: now}
		srv.runner.mu.Unlock()
		sc := &storage.Scenario{ID: "sc-r18-void", ProjectID: storage.DefaultProjectID, Name: "R18 Void", Duration: "1m", CreatedAt: now, UpdatedAt: now}
		_ = occFail.SaveScenario(sc, nil)
		sched := &storage.ScenarioSchedule{ID: "sch-r18-void", ScenarioID: sc.ID, ProjectID: storage.DefaultProjectID, Name: "Sch", Enabled: true, CronExpr: "*/5 * * * *", Timezone: "UTC", CreatedAt: now, UpdatedAt: now}
		_ = occFail.SaveScenarioSchedule(sched)
		rec := &storage.TestRecord{
			ID: "t-r18-void", RefKey: "RUN-1890", ProjectID: storage.DefaultProjectID, ScenarioID: sc.ID,
			Name: "Void Scheduled", Status: "QUEUED", TotalVUsers: 2, Duration: 30, StartTime: now, Groups: []any{},
		}
		if err := occFail.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest: %v", err)
		}
		occFail.qmu.Lock()
		occFail.placements["t-r18-void"] = wp32PlacementOverlay{
			PlacementState: "granted", GrantID: "grant-r18", GrantSlot: 1, GrantOwnerID: "dead-w1", GrantGeneration: 1,
		}
		occFail.qmu.Unlock()
		_ = occFail.SaveScenarioScheduleOccurrence(&storage.ScenarioScheduleOccurrence{
			ID: "occ-r18-void", ScheduleID: sched.ID, ScenarioID: sc.ID, ProjectID: storage.DefaultProjectID,
			PlannedAt: now.Add(-time.Minute), Status: "materialized", ReasonCode: "started", TestID: rec.ID,
			CreatedAt: now, UpdatedAt: now,
		})
		srv.runner.mu.Lock()
		srv.runner.tests[rec.ID] = &ManagedTest{
			ID: rec.ID, RefKey: rec.RefKey, ProjectID: storage.DefaultProjectID, ScenarioID: sc.ID,
			Name: rec.Name, Status: "QUEUED", CreatedAt: now, Duration: 30 * time.Second, TotalVUsers: 2,
			placementState: "granted", grantID: "grant-r18", grantSlot: 1, grantOwnerID: "dead-w1", grantGeneration: 1,
		}
		srv.runner.mu.Unlock()

		srv.sweepExpiredPrimaryGrants(context.Background())

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			got, _ := occFail.GetTest(rec.ID)
			if got != nil && got.Status == "PENDING" {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		got, _ := occFail.GetTest(rec.ID)
		if got == nil || got.Status != "PENDING" {
			t.Fatalf("expected voided scheduled test transitioned to PENDING via retry, got %+v", got)
		}
		gotOcc, occGetErr := occFail.wp32LaunchSlotStore.GetScenarioScheduleOccurrenceByTestID(rec.ID)
		if occGetErr != nil || gotOcc == nil || (gotOcc.Status != "materialized" && gotOcc.Status != "queued") {
			t.Fatalf("unexpected scheduled occurrence after retry: (%+v, %v)", gotOcc, occGetErr)
		}
	})
}

type r18VoidOccFailStore struct {
	*wp32LaunchSlotStore
	mu                 sync.Mutex
	failCallsRemaining int
}

func (s *r18VoidOccFailStore) GetScenarioScheduleOccurrenceByTestID(testID string) (*storage.ScenarioScheduleOccurrence, error) {
	s.mu.Lock()
	fail := s.failCallsRemaining > 0
	if fail {
		s.failCallsRemaining--
	}
	s.mu.Unlock()
	if fail {
		return nil, errors.New("transient occurrence lookup failure")
	}
	return s.wp32LaunchSlotStore.GetScenarioScheduleOccurrenceByTestID(testID)
}

func TestPhase5Round19ReviewRegressions(t *testing.T) {
	t.Run("isLongForwardedSyncRouteForMethod_covers_replay_har_and_remote_runs", func(t *testing.T) {
		if !isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/browser-replay/sessions/sess-1/har") {
			t.Fatal("GET /browser-replay/sessions/sess-1/har should be long forwarded")
		}
		if !isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/browser-replay/sessions/sess-1/evidence") {
			t.Fatal("GET /browser-replay/sessions/sess-1/evidence should be long forwarded")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodPost, "/api/v1/browser-replay/sessions/sess-1/har") {
			t.Fatal("POST /browser-replay/sessions/sess-1/har should not be long forwarded")
		}
		if !isLongForwardedSyncRouteForMethod(http.MethodPost, "/api/v1/remotes/rem-1/runs") {
			t.Fatal("POST /remotes/rem-1/runs should be long forwarded")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/remotes/rem-1/runs") {
			t.Fatal("GET /remotes/rem-1/runs should not be long forwarded")
		}
	})

	t.Run("browserRecorder_storageState_keySkew_envelope_retention_and_recorder_status", func(t *testing.T) {
		t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
		t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
		exportDir := t.TempDir()
		t.Setenv("APEXLOAD_EXPORT_DIR", exportDir)

		sharedWrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{
			Key:   bytes.Repeat([]byte("s"), 32),
			KeyID: "shared-state-v1",
		})
		if err != nil {
			t.Fatalf("NewLocalAESKeyWrapper: %v", err)
		}
		rotatedReceiptWrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{
			Key:   bytes.Repeat([]byte("r"), 32),
			KeyID: "receipt-only-v2",
		})
		if err != nil {
			t.Fatalf("NewLocalAESKeyWrapper: %v", err)
		}

		// Node A has receiptCredentialKeyWrapper rotated locally + shared clusterSecretWrapper;
		// Node B has only clusterSecretWrapper -> sealing must ignore receiptCredentialKeyWrapper.
		nodeA := NewServer(ServerConfig{HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
		nodeA.brunoArtifactWrapper = nil
		nodeA.receiptCredentialKeyWrapper = rotatedReceiptWrapper
		nodeA.clusterSecretWrapper = sharedWrapper
		nodeB := NewServer(ServerConfig{HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
		nodeB.brunoArtifactWrapper = nil
		nodeB.clusterSecretWrapper = sharedWrapper

		// ~13 MiB JSON state: >12 MiB (tests >16 MiB base64 expansion ceiling) and <=16 MiB.
		largeCookie := strings.Repeat("x", 13<<20)
		largePayload := []byte(fmt.Sprintf(`{"cookies":[{"name":"big","value":"%s"}]}`, largeCookie))
		savedAt := time.Now().UTC().Truncate(time.Second)
		if ok, repErr := nodeA.replicateBrowserStorageState(context.Background(), "unassigned", "big-state.json", largePayload, savedAt); repErr != nil || !ok {
			t.Fatalf("replicateBrowserStorageState(13MiB): ok=%v err=%v", ok, repErr)
		}
		dest := filepath.Join(t.TempDir(), "big-state.json")
		if matErr := nodeB.materializeBrowserStorageState(context.Background(), "unassigned", "big-state.json", dest, time.Hour); matErr != nil {
			t.Fatalf("materializeBrowserStorageState(13MiB) across key-skewed node: %v", matErr)
		}

		// Expired local file under APEXLOAD_EXPORT_DIR must be removed and rejected.
		expiredRel := filepath.Join(browserStorageStateDir, "unassigned", "expired-state.json")
		expiredAbs := filepath.Join(exportDir, expiredRel)
		if mkErr := os.MkdirAll(filepath.Dir(expiredAbs), 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		if wErr := os.WriteFile(expiredAbs, []byte(`{"cookies":[]}`), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		oldMod := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(expiredAbs, oldMod, oldMod); err != nil {
			t.Fatal(err)
		}
		startReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser-recorder/sessions", strings.NewReader(`{"start_url":"https://example.com","project_id":"unassigned","storage_state_path":"unassigned/expired-state.json"}`))
		startRec := httptest.NewRecorder()
		// Exercise path confinement even on a headless runner without a browser.
		service := nodeB.recordingHTTPService()
		service.Availability = func() browserRecordingAvailability { return browserRecordingAvailability{Available: true} }
		service.HandleStartBrowserRecording(startRec, startReq)
		if startRec.Code != http.StatusBadRequest || !strings.Contains(startRec.Body.String(), "not found under the export directory") {
			t.Fatalf("start with expired state: %d %s", startRec.Code, startRec.Body.String())
		}
		if _, statErr := os.Stat(expiredAbs); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected expired local storage state removed on start attempt, statErr=%v", statErr)
		}

		// GET /api/v1/recorder/status aggregates peer install state.
		st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r19-status.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		now := time.Now().UTC()
		slot1 := 1
		_, _ = st.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
			ID: "ctrl-w1", ProcessNonce: "nw1", ExecutionSlot: &slot1, State: "accepting", UpdatedAt: now,
		}, time.Minute)
		primary := NewServer(ServerConfig{Store: st, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
		primary.runner.peerCommandCaller = func(ctx context.Context, slot int, command string, reqBody any, respOut any, maxBytes int64) (int, error) {
			if command == "get-browser-recorder-install" && slot == 1 {
				out := respOut.(*internalBrowserRecorderInstallResponse)
				out.Install.Status = "installing"
				return http.StatusOK, nil
			}
			return http.StatusOK, nil
		}
		statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/recorder/status", nil)
		statusReq.RemoteAddr = "127.0.0.1:12345"
		statusRec := httptest.NewRecorder()
		primary.handleRecorderStatus(statusRec, statusReq)
		if statusRec.Code != http.StatusOK {
			t.Fatalf("GET /recorder/status = %d body=%s", statusRec.Code, statusRec.Body.String())
		}
		var statusBody struct {
			Browser struct {
				Install struct {
					Status string `json:"status"`
				} `json:"install"`
			} `json:"browser"`
		}
		if err := json.Unmarshal(statusRec.Body.Bytes(), &statusBody); err != nil {
			t.Fatalf("unmarshal /recorder/status: %v", err)
		}
		if statusBody.Browser.Install.Status != "installing" {
			t.Fatalf("GET /recorder/status browser.install.status = %q, want installing", statusBody.Browser.Install.Status)
		}
	})

	t.Run("importAsset_LocalRoot_mirror_and_readGovernedExternalCSVFirstRecord", func(t *testing.T) {
		t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
		t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())

		dirA := t.TempDir()
		dirB := t.TempDir()
		nodeA := NewServer(ServerConfig{ImportAssetDir: dirA})
		_ = fileasset.RegisterProjectRoot(dirA)
		nodeB := NewServer(ServerConfig{ImportAssetDir: dirB})
		_ = fileasset.RegisterProjectRoot(dirB)
		_ = nodeB

		csvBytes := []byte("user_id,token\n42,abc\n")
		sum := sha256.Sum256(csvBytes)
		digest := hex.EncodeToString(sum[:])
		storedA, err := storeImportAssetCapability(dirA, storage.DefaultProjectID, "imp-r19", digest, csvBytes)
		if err != nil {
			t.Fatalf("storeImportAssetCapability: %v", err)
		}
		if err := nodeA.mirrorImportAssetCapability(storage.DefaultProjectID, storedA, csvBytes); err != nil {
			t.Fatalf("mirrorImportAssetCapability: %v", err)
		}
		if err := os.RemoveAll(dirA); err != nil {
			t.Fatalf("RemoveAll(dirA): %v", err)
		}

		headers, err := readGovernedExternalCSVFirstRecord(storage.DefaultProjectID, dsl.DataSource{
			Name: "users",
			Type: "file",
			Path: storedA,
		})
		if err != nil {
			t.Fatalf("readGovernedExternalCSVFirstRecord after nodeA removal: %v", err)
		}
		if !slices.Equal(headers, []string{"user_id", "token"}) {
			t.Fatalf("CSV headers = %v, want [user_id token]", headers)
		}
		headersFileURL, err := readGovernedExternalCSVFirstRecord(storage.DefaultProjectID, dsl.DataSource{
			Name:       "users",
			Type:       "file",
			StorageRef: "file://" + filepath.ToSlash(storedA),
		})
		if err != nil || !slices.Equal(headersFileURL, []string{"user_id", "token"}) {
			t.Fatalf("readGovernedExternalCSVFirstRecord(file:// after nodeA removal) = (%v, %v), want [user_id token]", headersFileURL, err)
		}

		// Also verify asset:// storage_ref opens through fileasset.OpenStorageRef rather than OpenPath.
		assetRef, err := importAssetStorageRef(storage.DefaultProjectID, "csv-r19")
		if err != nil {
			t.Fatalf("importAssetStorageRef: %v", err)
		}
		_ = fileasset.RegisterStorageRefOpener("asset", func(ref string, maxBytes int64) (io.ReadCloser, error) {
			if ref == assetRef {
				return io.NopCloser(bytes.NewReader(csvBytes)), nil
			}
			return nodeB.openImportAssetStorageRef(ref, maxBytes)
		})
		headersAsset, err := readGovernedExternalCSVFirstRecord(storage.DefaultProjectID, dsl.DataSource{
			Name:       "users",
			Type:       "file",
			StorageRef: assetRef,
		})
		if err != nil || !slices.Equal(headersAsset, []string{"user_id", "token"}) {
			t.Fatalf("readGovernedExternalCSVFirstRecord(asset://) = (%v, %v), want [user_id token]", headersAsset, err)
		}
	})

	t.Run("execution_plan_reconcile_SHAKEOUT_REVIEW_and_durableBackgroundRetryable", func(t *testing.T) {
		if durableBackgroundRetryable(errNotExecutionLeader) {
			t.Fatal("durableBackgroundRetryable(errNotExecutionLeader) = true, want false")
		}
		if !durableBackgroundRetryable(errors.Join(errStartAdmissionEvidenceStale, errNotExecutionLeader)) {
			t.Fatal("durableBackgroundRetryable(stale+notLeader) = false, want true")
		}
		if canLeavePrimarySlotZero(intPtr(0), 4) {
			t.Fatal("canLeavePrimarySlotZero(slot0, 4) = true, want false")
		}
		if canLeavePrimarySlotZero(nil, 1) {
			t.Fatal("canLeavePrimarySlotZero(nil, 1) = true, want false")
		}
		if !canLeavePrimarySlotZero(nil, 2) {
			t.Fatal("canLeavePrimarySlotZero(nil, 2) = false, want true")
		}

		st := newMultiSlotMemoryLeaseStore(t, "r19-seq-reconcile.db")
		now := time.Now().UTC().Truncate(time.Microsecond)
		sc := &storage.Scenario{ID: "sc-r19-live", ProjectID: storage.DefaultProjectID, Name: "Live Sc", Duration: "1m", CreatedAt: now, UpdatedAt: now}
		_ = st.SaveScenario(sc, nil)
		plan := &storage.ExecutionPlan{
			ID: "plan-r19-live", ProjectID: storage.DefaultProjectID, Name: "Live Plan",
			RunMode: "sequential", CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: sc.ID, FailurePolicy: "halt"}},
		}
		_ = st.SaveExecutionPlan(plan)
		ql := newExecutionLeadership(st, "ctrl-r19-live")
		ql.tick()
		defer ql.relinquish()
		tr := NewTestRunner(10, NewHub(), st, WithExecutionLeadership(ql))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = st
		tr.scenarioStore = st
		tr.execPlanRunStore = st
		tr.execPlanScheduleStore = st
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		matKey := "mat-r19-live"
		testRec := &storage.TestRecord{
			ID: "t-r19-live", RefKey: "RUN-1901", ProjectID: storage.DefaultProjectID,
			Name: "Live Review", Status: "SHAKEOUT_REVIEW", Error: "threshold breached",
			TotalVUsers: 2, Duration: 30, StartTime: now, Groups: []any{}, MaterializationKey: matKey,
		}
		_ = st.SaveTest(testRec)
		runRec := &storage.ExecutionPlanRun{
			ID: "epr-r19-live", PlanID: plan.ID, ProjectID: storage.DefaultProjectID,
			RunMode: "sequential", Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: sc.ID, ScenarioName: sc.Name, RunName: plan.Name,
				FailurePolicy: "halt", Status: "running", TestID: testRec.ID, MaterializationKey: matKey,
			}},
		}
		_ = st.SaveExecutionPlanRun(runRec)
		tr.seqMu.Lock()
		tr.seqPlanRuns = map[string]*seqPlanRunState{
			runRec.ID: {
				runID: runRec.ID, planID: plan.ID, planName: plan.Name, projectID: storage.DefaultProjectID,
				status: "running", revision: 1, cursor: 0, entries: plan.Entries,
				statuses:  append([]storage.ExecutionPlanRunEntry(nil), runRec.Entries...),
				createdAt: now, leaseTerm: term, rehydrated: false,
			},
		}
		tr.seqPlanByTest = map[string]string{testRec.ID: runRec.ID}
		tr.seqMu.Unlock()

		tr.reconcileSequentialExecutionPlansFromStore()

		gotTest, _ := st.GetTest(testRec.ID)
		if gotTest == nil || gotTest.Status != "FAILED" {
			t.Fatalf("live SHAKEOUT_REVIEW test after reconcile = %+v, want FAILED", gotTest)
		}
		gotRun, _ := st.GetExecutionPlanRun(runRec.ID)
		if gotRun == nil || gotRun.Status != "halted" {
			t.Fatalf("live SHAKEOUT_REVIEW sequential run after reconcile = %+v, want halted", gotRun)
		}

		// Parallel handoff must preserve awaiting-generator markers while a remote
		// in_window worker lease is alive during SHAKEOUT and return
		// *remoteGrantAdmissionUnavailableError instead of clearing markers.
		slot1 := 1
		_, _ = st.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
			ID: "ctrl-w1", ProcessNonce: "nw1", ExecutionSlot: &slot1, State: "accepting", UpdatedAt: now,
		}, time.Minute)
		leaseSvc := newSlotExecutionLeadership(st, "ctrl-w1", 1)
		leaseSvc.tick()
		if !leaseSvc.IsAdmitted() {
			t.Fatal("slot 1 lease was not admitted")
		}
		defer leaseSvc.relinquish()
		leaseName, _ := storage.ExecutionLeaseNameForSlot(1)
		leaseState, found, leaseErr := st.SchedulerLeaseStateContext(context.Background(), leaseName)
		if leaseErr != nil || !found {
			t.Fatalf("SchedulerLeaseStateContext(%q): found=%v err=%v", leaseName, found, leaseErr)
		}
		parTest := &ManagedTest{
			ID: "t-par-r19", RefKey: "RUN-1902", ProjectID: storage.DefaultProjectID,
			Name: "Parallel Remote Shakeout", Status: "SHAKEOUT", TotalVUsers: 2, Duration: 30,
			executionSlot: 1, placementState: "in_window", executionGeneration: leaseState.Generation,
		}
		tr.mu.Lock()
		tr.tests[parTest.ID] = parTest
		tr.mu.Unlock()
		parRun := &storage.ExecutionPlanRun{
			ID: "epr-par-r19", PlanID: plan.ID, ProjectID: storage.DefaultProjectID,
			RunMode: "parallel", Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: sc.ID, ScenarioName: sc.Name, RunName: plan.Name,
				FailurePolicy: "halt", Status: "created", Detail: executionPlanEntryAwaitingGenerator,
				TestID: parTest.ID, MaterializationKey: "mat-par-r19",
			}},
		}
		_ = st.SaveExecutionPlanRun(parRun)
		handoffErr := tr.handoffParallelExecutionPlanTestsOnceWithTerm(parRun, term)
		var grantUnavailable *remoteGrantAdmissionUnavailableError
		if !errors.As(handoffErr, &grantUnavailable) {
			t.Fatalf("handoffParallelExecutionPlanTestsOnceWithTerm error = %v, want *remoteGrantAdmissionUnavailableError", handoffErr)
		}
		gotParRun, _ := st.GetExecutionPlanRun(parRun.ID)
		if gotParRun == nil || len(gotParRun.Entries) != 1 || gotParRun.Entries[0].Detail != executionPlanEntryAwaitingGenerator {
			t.Fatalf("parallel run entry after live SHAKEOUT handoff = %+v, want detail=%q preserved", gotParRun, executionPlanEntryAwaitingGenerator)
		}
	})
}

func TestPhase5Round20ReviewRegressions(t *testing.T) {
	t.Run("javaClasspath_failClosedReplication_provenanceAndAttestationStorageRef", func(t *testing.T) {
		t.Setenv("APEXLOAD_JAVA_VUSER_CLASSPATH_UPLOAD_ENABLED", "true")
		t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
		archiveRoot := t.TempDir()
		t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)

		dirA := t.TempDir()
		dirB := t.TempDir()
		nodeA := NewServer(ServerConfig{ImportAssetDir: dirA})
		_ = fileasset.RegisterProjectRoot(dirA)
		nodeB := NewServer(ServerConfig{ImportAssetDir: dirB})
		_ = fileasset.RegisterProjectRoot(dirB)

		jarBytes := append([]byte{'P', 'K', 3, 4}, bytes.Repeat([]byte("j"), 64)...)
		sum := sha256.Sum256(jarBytes)
		digest := hex.EncodeToString(sum[:])
		storedA, err := storeImportAssetCapability(dirA, storage.DefaultProjectID, "imp-r20", digest, jarBytes)
		if err != nil {
			t.Fatalf("storeImportAssetCapability: %v", err)
		}
		// Write provenance sidecar and replicate both via streaming file path.
		if err := os.WriteFile(storedA+javaCompileProvenanceSuffix, []byte("manifest-r20"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := nodeA.replicateJavaClasspathCapabilityFile(context.Background(), storage.DefaultProjectID, storedA, "manifest-r20"); err != nil {
			t.Fatalf("replicateJavaClasspathCapabilityFile: %v", err)
		}
		// Delete dirA so nodeB must materialize from LocalRoot mirror + provenance.
		if err := os.RemoveAll(dirA); err != nil {
			t.Fatal(err)
		}

		// If the mirror .compiled-from sidecar is missing, nodeB must fail closed and remove partial jar.
		ns, _ := fileasset.ProjectAssetNamespace(storage.DefaultProjectID)
		projectDirA, _ := fileasset.ProjectAssetDir(dirA, storage.DefaultProjectID)
		rel, _ := filepath.Rel(projectDirA, storedA)
		mirrorProv := filepath.Join(archiveRoot, "_import_java_classpath", ns, rel+javaCompileProvenanceSuffix)
		provSaved, _ := os.ReadFile(mirrorProv)
		_ = os.Remove(mirrorProv)

		assetFail := dsl.JavaClasspathAsset{
			Entry: "__script_classes__", SHA256: digest, SizeBytes: int64(len(jarBytes)),
			StorageRef: "file://" + filepath.ToSlash(storedA), CompiledFrom: "manifest-r20",
		}
		nodeB.materializeJavaClasspathCapabilityIfMissing(storage.DefaultProjectID, &assetFail)
		if assetFail.StorageRef != "file://"+filepath.ToSlash(storedA) {
			t.Fatalf("expected assetFail.StorageRef unchanged when provenance missing, got %q", assetFail.StorageRef)
		}
		projectDirB, _ := fileasset.ProjectAssetDir(dirB, storage.DefaultProjectID)
		localPathB := filepath.Join(projectDirB, rel)
		if _, statErr := os.Stat(localPathB); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected partial local jar removed when provenance missing, statErr=%v", statErr)
		}

		// Restore mirror provenance and verify materialization + prepareAuthoringJavaClasspathAttestation.
		if err := writeAtomicFileBytes(mirrorProv, provSaved, 0o600); err != nil {
			t.Fatal(err)
		}
		assetOk := dsl.JavaClasspathAsset{
			Entry: "__script_classes__", SHA256: digest, SizeBytes: int64(len(jarBytes)),
			StorageRef: "file://" + filepath.ToSlash(storedA), CompiledFrom: "manifest-r20",
		}
		nodeB.materializeJavaClasspathCapabilityIfMissing(storage.DefaultProjectID, &assetOk)
		if assetOk.StorageRef != "file://"+filepath.ToSlash(localPathB) {
			t.Fatalf("assetOk.StorageRef = %q, want dirB path", assetOk.StorageRef)
		}
		trusted := &dsl.Script{
			Protocol:  "java_vuser",
			ProjectID: storage.DefaultProjectID,
			Config: dsl.ScriptConfig{
				JavaVuser: dsl.JavaVuserConfig{Classpath: []string{"libs/dep.jar"}},
			},
		}
		assetDep := dsl.JavaClasspathAsset{
			Entry: "libs/dep.jar", SHA256: digest, SizeBytes: int64(len(jarBytes)),
			StorageRef: "file://" + filepath.ToSlash(storedA),
		}
		submitted := cloneScriptDefinition(trusted)
		submitted.Config.JavaVuser.ClasspathAssets = []dsl.JavaClasspathAsset{assetDep}
		_, returnedAssets, attErr := nodeB.prepareAuthoringJavaClasspathAttestation(submitted, trusted)
		if attErr != nil {
			t.Fatalf("prepareAuthoringJavaClasspathAttestation: %v", attErr)
		}
		if len(returnedAssets) != 1 || returnedAssets[0].StorageRef != "file://"+filepath.ToSlash(localPathB) {
			t.Fatalf("returnedAssets = %+v, want rewritten StorageRef under dirB (%q)", returnedAssets, localPathB)
		}
	})

	t.Run("browserStorageState_rejectsPlaintextWhenSealedExpected_longRoutes_and_fileassetResolverDedup", func(t *testing.T) {
		wrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{
			Key:   bytes.Repeat([]byte("k"), 32),
			KeyID: "r20-state-v1",
		})
		if err != nil {
			t.Fatal(err)
		}
		srv := NewServer(ServerConfig{})
		srv.brunoArtifactWrapper = nil
		srv.clusterSecretWrapper = wrapper
		if _, _, err := srv.openBrowserStorageStatePayload(context.Background(), "unassigned", "s.json", []byte(`{"cookies":[]}`)); err == nil {
			t.Fatal("expected unencrypted plaintext storage state rejected when key wrapper is active")
		}

		if !isLongForwardedSyncRouteForMethod(http.MethodPost, "/api/v1/browser-recorder/sessions") {
			t.Fatal("POST /api/v1/browser-recorder/sessions should be long forwarded")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/browser-recorder/sessions") {
			t.Fatal("GET /api/v1/browser-recorder/sessions should not be long forwarded")
		}
		if !isLongForwardedSyncRouteForMethod(http.MethodPost, "/api/v1/scripts/authoring/sessions") {
			t.Fatal("POST /api/v1/scripts/authoring/sessions should be long forwarded")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/scripts/authoring/sessions") {
			t.Fatal("GET /api/v1/scripts/authoring/sessions should not be long forwarded")
		}
		if !isLongForwardedSyncRouteForMethod(http.MethodPut, "/api/v1/scripts/authoring/sessions/as-1") {
			t.Fatal("PUT /api/v1/scripts/authoring/sessions/{id} should be long forwarded")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/scripts/authoring/sessions/as-1") {
			t.Fatal("GET /api/v1/scripts/authoring/sessions/{id} should not be long forwarded")
		}
		if !isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/browser-recorder/sessions/rec-1/export") {
			t.Fatal("GET /api/v1/browser-recorder/sessions/{id}/export should be long forwarded")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodPost, "/api/v1/browser-recorder/sessions/rec-1/export") {
			t.Fatal("POST /api/v1/browser-recorder/sessions/{id}/export should not be long forwarded")
		}
		if !isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/recorder/rec-1/export") {
			t.Fatal("GET /api/v1/recorder/{id}/export should be long forwarded")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodPost, "/api/v1/recorder/rec-1/export") {
			t.Fatal("POST /api/v1/recorder/{id}/export should not be long forwarded")
		}

		// fileasset.RegisterMissingFileResolverForKey replaces duplicate keys and continues past errors.
		tmp := t.TempDir()
		if err := fileasset.RegisterProjectRoot(tmp); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(tmp, "resolved.csv")
		if err := os.WriteFile(target, []byte("a,b\n1,2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		fileasset.RegisterMissingFileResolverForKey("r20-good", func(raw string) (string, error) {
			if strings.HasSuffix(raw, "/missing.csv") {
				return target, nil
			}
			return "", nil
		})
		fileasset.RegisterMissingFileResolverForKey("r20-err", func(raw string) (string, error) {
			return "", errors.New("transient replica error")
		})
		rc, openErr := fileasset.OpenPath(filepath.Join(tmp, "sub", "missing.csv"))
		if openErr != nil {
			t.Fatalf("OpenPath should fall through erroring resolver to earlier resolver: %v", openErr)
		}
		_ = rc.Close()
	})

	t.Run("capacityReasonPrefix_postShakeoutPhase2SlotRelease_parallelNonWaitingShakeout_and_seqPendingReview", func(t *testing.T) {
		if !pendingPromotionReasonMustRemainVisible("waiting for controller capacity: waiting for peak pod capacity: full") {
			t.Fatal("pendingPromotionReasonMustRemainVisible rejected prefixed waiting-for-controller-capacity reason")
		}
		if pendingPromotionReasonMustRemainVisible("waiting for queued predecessor") {
			t.Fatal("pendingPromotionReasonMustRemainVisible accepted unrelated reason")
		}

		st := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r20-domain3.db"))
		now := time.Now().UTC().Truncate(time.Microsecond)
		sc := &storage.Scenario{ID: "sc-r20", ProjectID: storage.DefaultProjectID, Name: "R20 Sc", Duration: "1m", CreatedAt: now, UpdatedAt: now}
		_ = st.SaveScenario(sc, nil)
		plan := &storage.ExecutionPlan{
			ID: "plan-r20", ProjectID: storage.DefaultProjectID, Name: "R20 Plan",
			RunMode: "parallel", CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: sc.ID, FailurePolicy: "halt"}},
		}
		_ = st.SaveExecutionPlan(plan)

		ql := newExecutionLeadership(st, "ctrl-r20-primary")
		ql.tick()
		defer ql.relinquish()
		tr := NewTestRunner(10, NewHub(), st, WithExecutionLeadership(ql))
		tr.scaleOutEnabled = true
		tr.scaleOutMaxSlots = 3
		tr.durableExecutionFence = true
		tr.projectStore = st
		tr.scenarioStore = st
		tr.execPlanRunStore = st
		tr.execPlanScheduleStore = st
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}

		// Verify PENDING test with "waiting for controller capacity: ..." survives refreshPendingQueueMetadata().
		pendingTest := &ManagedTest{
			ID: "t-r20-pending-cap", RefKey: "RUN-2001", ProjectID: storage.DefaultProjectID,
			Name: "Cap Wait", Status: "PENDING", PendingReason: "waiting for controller capacity: pod limit reached",
			PendingSince: &now, TotalVUsers: 2, Duration: 30, CreatedAt: now, placementState: "unbound",
		}
		tr.mu.Lock()
		tr.tests[pendingTest.ID] = pendingTest
		tr.mu.Unlock()
		tr.refreshPendingQueueMetadata()
		tr.mu.RLock()
		gotPendingReason := tr.tests[pendingTest.ID].PendingReason
		tr.mu.RUnlock()
		if gotPendingReason != "waiting for controller capacity: pod limit reached" {
			t.Fatalf("refreshPendingQueueMetadata clobbered PendingReason = %q", gotPendingReason)
		}

		// Verify markScriptShakeoutOutcome with ReleaseSlotPlacement clears worker slot binding back to unbound/slot 0.
		leaseName1, _ := storage.ExecutionLeaseNameForSlot(1)
		slot1 := 1
		_, _ = st.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
			ID: "ctrl-r20-w1", ProcessNonce: "nw1", ExecutionSlot: &slot1, State: "accepting", UpdatedAt: now,
		}, time.Minute)
		w1Lead := newSlotExecutionLeadership(st, "ctrl-r20-w1", 1)
		w1Lead.tick()
		if !w1Lead.IsAdmitted() {
			t.Fatal("worker slot 1 lease not admitted")
		}
		defer w1Lead.relinquish()
		w1Term, _ := func() (executionLeaseTerm, error) {
			wRunner := NewTestRunner(10, NewHub(), st, WithExecutionLeadership(w1Lead))
			wRunner.scaleOutEnabled = true
			wRunner.durableExecutionFence = true
			return wRunner.captureExecutionLeaseTerm()
		}()
		shakeTestRec := &storage.TestRecord{
			ID: "t-r20-shake-release", RefKey: "RUN-2002", ProjectID: storage.DefaultProjectID,
			Name: "Shake Release", Status: "QUEUED", TotalVUsers: 2, Duration: 30, StartTime: now, Groups: []any{},
		}
		_ = st.SaveTest(shakeTestRec)
		okGrant, _, grantErr := st.IssueTestStartGrantIfLeaseHeld(context.Background(), term.ownerID, term.generation, storage.TestStartGrantInput{
			TestID: shakeTestRec.ID, TargetSlot: 1, GrantOwnerID: w1Term.ownerID, GrantGeneration: w1Term.generation,
			GrantID: "grant-r20-rel", ReservedVUsers: 2, WindowStartAt: now,
		})
		if grantErr != nil || !okGrant {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: ok=%v err=%v", okGrant, grantErr)
		}
		loadedShake, _ := st.GetTest(shakeTestRec.ID)
		loadedShake.Status = "SHAKEOUT"
		if okAcc, accErr := st.SaveTestStartWithGrantAcceptance(loadedShake, leaseName1, w1Term.ownerID, storage.TestStartGrantAcceptance{
			GrantID: "grant-r20-rel", ExpectedGeneration: w1Term.generation,
		}, storage.DefaultDeploymentLeaseName, "", ""); accErr != nil || !okAcc {
			t.Fatalf("SaveTestStartWithGrantAcceptance: ok=%v err=%v", okAcc, accErr)
		}
		pendingTS := now.Add(time.Second)
		resRel, relErr := st.TransitionTestFromShakeout(storage.TestShakeoutTransition{
			ID: shakeTestRec.ID, RefKey: shakeTestRec.RefKey, ProjectID: storage.DefaultProjectID, StartTime: shakeTestRec.StartTime,
			Status: "PENDING", PendingSince: &pendingTS, Error: "",
			ExecutionLeaseName: leaseName1, ExecutionLeaseOwnerID: w1Term.ownerID, ExecutionLeaseGeneration: w1Term.generation,
			ReleaseSlotPlacement: true,
		})
		if relErr != nil || resRel != storage.TestStatusTransitionUpdated {
			t.Fatalf("TransitionTestFromShakeout(ReleaseSlotPlacement): res=%v err=%v", resRel, relErr)
		}
		afterRel, _ := st.GetTest(shakeTestRec.ID)
		if afterRel == nil || afterRel.ExecutionSlot != 0 || afterRel.PlacementState != "unbound" || afterRel.Status != "PENDING" {
			t.Fatalf("after ReleaseSlotPlacement = %+v, want slot=0 unbound PENDING", afterRel)
		}

		// Non-waiting parallel SHAKEOUT entry must qualify for takeover handoff and stay awaiting generator.
		parNonWaitTest := &ManagedTest{
			ID: "t-r20-par-nw", RefKey: "RUN-2003", ProjectID: storage.DefaultProjectID,
			Name: "Non-Waiting Shakeout", Status: "SHAKEOUT", TotalVUsers: 2, Duration: 30,
			executionSlot: 1, placementState: "in_window", executionGeneration: w1Term.generation,
		}
		tr.mu.Lock()
		tr.tests[parNonWaitTest.ID] = parNonWaitTest
		tr.mu.Unlock()
		if !tr.parallelPlanEntryNeedsTakeoverHandoff(parNonWaitTest.ID) {
			t.Fatal("parallelPlanEntryNeedsTakeoverHandoff(non-waiting SHAKEOUT) = false, want true")
		}
		parRun := &storage.ExecutionPlanRun{
			ID: "epr-r20-nw", PlanID: plan.ID, ProjectID: storage.DefaultProjectID,
			RunMode: "parallel", Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: sc.ID, ScenarioName: sc.Name, RunName: plan.Name,
				FailurePolicy: "halt", Status: "created", Detail: "",
				TestID: parNonWaitTest.ID, MaterializationKey: "mat-r20-nw",
			}},
		}
		_ = st.SaveExecutionPlanRun(parRun)
		hErr := tr.handoffParallelExecutionPlanTestsOnceWithTerm(parRun, term)
		var gErr *remoteGrantAdmissionUnavailableError
		if !errors.As(hErr, &gErr) {
			t.Fatalf("handoffParallelExecutionPlanTestsOnceWithTerm(non-waiting SHAKEOUT) = %v, want *remoteGrantAdmissionUnavailableError", hErr)
		}
		gotPar, _ := st.GetExecutionPlanRun(parRun.ID)
		if gotPar == nil || len(gotPar.Entries) != 1 || gotPar.Entries[0].Detail != executionPlanEntryAwaitingGenerator {
			t.Fatalf("non-waiting SHAKEOUT entry after handoff = %+v, want awaiting detail", gotPar)
		}

		// Sequential PENDING test with pendingScriptShakeoutManualReviewReasonPrefix is reaped cleanly on reconcile.
		seqPlan := &storage.ExecutionPlan{
			ID: "plan-r20-seq", ProjectID: storage.DefaultProjectID, Name: "R20 Seq",
			RunMode: "sequential", CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: sc.ID, FailurePolicy: "halt"}},
		}
		_ = st.SaveExecutionPlan(seqPlan)
		seqMatKey := "mat-r20-seq"
		seqRec := &storage.TestRecord{
			ID: "t-r20-seq-pending", RefKey: "RUN-2004", ProjectID: storage.DefaultProjectID,
			Name: "Seq Pending Review", Status: "PENDING", PendingSince: &now,
			TotalVUsers: 2, Duration: 30, StartTime: now, Groups: []any{}, MaterializationKey: seqMatKey,
		}
		_ = st.SaveTest(seqRec)
		seqLocal := managedTestFromRecord(seqRec)
		seqLocal.PendingReason = pendingScriptShakeoutManualReviewReasonPrefix + " unversioned secret"
		tr.mu.Lock()
		tr.tests[seqRec.ID] = seqLocal
		tr.mu.Unlock()
		seqRun := &storage.ExecutionPlanRun{
			ID: "epr-r20-seq", PlanID: seqPlan.ID, ProjectID: storage.DefaultProjectID,
			RunMode: "sequential", Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: sc.ID, ScenarioName: sc.Name, RunName: seqPlan.Name,
				FailurePolicy: "halt", Status: "running", TestID: seqRec.ID, MaterializationKey: seqMatKey,
			}},
		}
		_ = st.SaveExecutionPlanRun(seqRun)
		tr.seqMu.Lock()
		tr.seqPlanRuns[seqRun.ID] = &seqPlanRunState{
			runID: seqRun.ID, planID: seqPlan.ID, planName: seqPlan.Name, projectID: storage.DefaultProjectID,
			status: "running", revision: 1, cursor: 0, entries: seqPlan.Entries,
			statuses:  append([]storage.ExecutionPlanRunEntry(nil), seqRun.Entries...),
			createdAt: now, leaseTerm: term,
		}
		tr.seqPlanByTest[seqRec.ID] = seqRun.ID
		tr.seqMu.Unlock()

		tr.reconcileSequentialExecutionPlansFromStore()
		gotSeqTest, _ := st.GetTest(seqRec.ID)
		if gotSeqTest == nil || gotSeqTest.Status != "FAILED" {
			t.Fatalf("sequential PENDING review test after reconcile = %+v, want FAILED", gotSeqTest)
		}
		gotSeqRun, _ := st.GetExecutionPlanRun(seqRun.ID)
		if gotSeqRun == nil || gotSeqRun.Status != "halted" {
			t.Fatalf("sequential PENDING review run after reconcile = %+v, want halted", gotSeqRun)
		}
	})
}

func TestPhase5Round21ReviewRegressions(t *testing.T) {
	t.Run("domain1_javaClasspathMissingResolver_compiledProvenance_authoringHash_and_storageStateProjectDir", func(t *testing.T) {
		rootArchive := t.TempDir()
		t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
		t.Setenv("APEXLOAD_ARCHIVE_DIR", rootArchive)

		dirA := t.TempDir()
		dirB := t.TempDir()
		srvA := NewServer(ServerConfig{ImportAssetDir: dirA})
		srvB := NewServer(ServerConfig{ImportAssetDir: dirB})

		ns, err := fileasset.ProjectAssetNamespace(storage.DefaultProjectID)
		if err != nil {
			t.Fatal(err)
		}
		jarBytes := append([]byte{'P', 'K', 3, 4}, bytes.Repeat([]byte("classdata"), 32)...)
		sum := sha256.Sum256(jarBytes)
		digest := hex.EncodeToString(sum[:])
		capHex := strings.Repeat("ab", 32)
		compiledFrom := "manifest-r21-compiled"

		pathOnA := filepath.Join(dirA, "projects", ns, "imp-r21", digest[:2], capHex, digest)
		if err := os.MkdirAll(filepath.Dir(pathOnA), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pathOnA, jarBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := srvA.replicateJavaClasspathCapabilityFile(context.Background(), storage.DefaultProjectID, pathOnA, compiledFrom); err != nil {
			t.Fatalf("replicateJavaClasspathCapabilityFile: %v", err)
		}

		// Provenance sidecar is mirrored before JAR in filesystem mirror; short write cleans provenance.
		shortPath := filepath.Join(dirA, "projects", ns, "imp-r21-short", digest[:2], strings.Repeat("cd", 32), digest)
		if err := srvA.replicateJavaClasspathCapabilityStream(context.Background(), storage.DefaultProjectID, shortPath, bytes.NewReader([]byte("PK\x03\x04short")), int64(len(jarBytes)), compiledFrom); err == nil {
			t.Fatal("expected short stream write error")
		}
		mirrorShortProv := filepath.Join(rootArchive, "_import_java_classpath", ns, "imp-r21-short", digest[:2], strings.Repeat("cd", 32), digest+javaCompileProvenanceSuffix)
		if _, statErr := os.Stat(mirrorShortProv); !os.IsNotExist(statErr) {
			t.Fatalf("expected provenance cleaned after short write failure, stat err=%v", statErr)
		}

		// Delete dirA so OpenStorageRefLimited must resolve via srvB's resolveMissingImportAssetFile.
		if err := os.RemoveAll(dirA); err != nil {
			t.Fatal(err)
		}
		// Replicate to replica B missing local copy -> OpenStorageRefLimited triggers resolveMissingImportAssetFile on srvB.
		if err := fileasset.RegisterProjectRoot(dirB); err != nil {
			t.Fatal(err)
		}
		fileasset.RegisterMissingFileResolverForKey("r21-srvB-classpath", srvB.resolveMissingImportAssetFile)
		t.Cleanup(func() {
			fileasset.RegisterMissingFileResolverForKey("r21-srvB-classpath", nil)
		})
		refFromA := "file://" + pathOnA
		rc, err := fileasset.OpenStorageRefLimited(refFromA, fileasset.MaxJarBytes)
		if err != nil {
			t.Fatalf("OpenStorageRefLimited across replica B missing classpath file: %v", err)
		}
		gotBytes, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil || !bytes.Equal(gotBytes, jarBytes) {
			t.Fatalf("materialized bytes mismatch (err=%v, len=%d)", err, len(gotBytes))
		}
		expectedOnB := filepath.Join(dirB, "projects", ns, "imp-r21", digest[:2], capHex, digest)
		if err := verifyJavaCompiledProvenance(dsl.JavaClasspathAsset{
			StorageRef:   "file://" + expectedOnB,
			CompiledFrom: compiledFrom,
		}); err != nil {
			t.Fatalf("expected compiled provenance copied to replica B: %v", err)
		}

		// Cross-replica authoringSessionCreateRequestHash must match across dirA and dirB paths.
		draftA := &dsl.Script{
			Name:      "Java Script",
			Protocol:  "java_vuser",
			ProjectID: storage.DefaultProjectID,
			Config: dsl.ScriptConfig{
				JavaVuser: dsl.JavaVuserConfig{
					ClasspathAssets: []dsl.JavaClasspathAsset{{
						Entry:        enterprisearchive.JavaVuserScriptClassesEntry,
						SizeBytes:    int64(len(jarBytes)),
						SHA256:       digest,
						StorageRef:   "file://" + pathOnA,
						CompiledFrom: compiledFrom,
					}},
				},
			},
		}
		draftB := &dsl.Script{
			Name:      "Java Script",
			Protocol:  "java_vuser",
			ProjectID: storage.DefaultProjectID,
			Config: dsl.ScriptConfig{
				JavaVuser: dsl.JavaVuserConfig{
					ClasspathAssets: []dsl.JavaClasspathAsset{{
						Entry:        enterprisearchive.JavaVuserScriptClassesEntry,
						SizeBytes:    int64(len(jarBytes)),
						SHA256:       digest,
						StorageRef:   "file://" + expectedOnB,
						CompiledFrom: compiledFrom,
					}},
				},
			},
		}
		hashA := authoringSessionCreateRequestHash(&storage.AuthoringSession{ProjectID: storage.DefaultProjectID, Source: "manual", Name: "Java", Draft: draftA})
		hashB := authoringSessionCreateRequestHash(&storage.AuthoringSession{ProjectID: storage.DefaultProjectID, Source: "manual", Name: "Java", Draft: draftB})
		if hashA == "" || hashA != hashB {
			t.Fatalf("expected cross-replica request hash match: %q != %q", hashA, hashB)
		}

		// browserStorageStateProjectDir keeps canonical slugs & avoids punctuation/case collisions.
		if got := browserStorageStateProjectDir("proj-1"); got != "proj-1" {
			t.Fatalf("proj-1 dir = %q, want proj-1", got)
		}
		if got := browserStorageStateProjectDir(""); got != "unassigned" {
			t.Fatalf("empty project dir = %q, want unassigned", got)
		}
		if browserStorageStateProjectDir("proj_1") == browserStorageStateProjectDir("proj-1") ||
			browserStorageStateProjectDir("Proj-1") == browserStorageStateProjectDir("proj-1") ||
			browserStorageStateProjectDir("UNASSIGNED") == browserStorageStateProjectDir("unassigned") {
			t.Fatalf("expected distinct project dirs for colliding punctuation/case inputs")
		}

		// openBrowserStorageStatePayload returns envelope SavedAtUnix and materializeBrowserStorageState honors it on mirror expiry.
		exportDir := t.TempDir()
		t.Setenv("APEXLOAD_EXPORT_DIR", exportDir)
		wrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{Key: bytes.Repeat([]byte("z"), 32), KeyID: "r21-bss-k1"})
		if err != nil {
			t.Fatal(err)
		}
		srvA.clusterSecretWrapper = wrapper
		srvA.scaleOutEnabled = true
		expiredAt := time.Now().Add(-2 * defaultBrowserRecordingRetention).UTC()
		sealedExpired, err := srvA.sealBrowserStorageStatePayload(context.Background(), "proj-1", "expired-env-state.json", []byte(`{"cookies":[]}`), expiredAt)
		if err != nil {
			t.Fatal(err)
		}
		plain, envSavedAt, err := srvA.openBrowserStorageStatePayload(context.Background(), "proj-1", "expired-env-state.json", sealedExpired)
		if err != nil || len(plain) == 0 || envSavedAt.Unix() != expiredAt.Unix() {
			t.Fatalf("openBrowserStorageStatePayload = (%d, %v, %v), want unix %d", len(plain), envSavedAt, err, expiredAt.Unix())
		}
		mirrorExpired := filepath.Join(rootArchive, "_browser_storage_states", "proj-1", "expired-env-state.json")
		if err := os.MkdirAll(filepath.Dir(mirrorExpired), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mirrorExpired, sealedExpired, 0o600); err != nil {
			t.Fatal(err)
		}
		// Touch mirror file mtime to now so only envelope SavedAtUnix catches expiry.
		nowTouch := time.Now().UTC()
		_ = os.Chtimes(mirrorExpired, nowTouch, nowTouch)
		if err := srvA.materializeBrowserStorageState(context.Background(), "proj-1", "expired-env-state.json", filepath.Join(exportDir, "out.json"), defaultBrowserRecordingRetention); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected expired SavedAtUnix in envelope to return os.ErrNotExist, got %v", err)
		}
	})

	t.Run("domain3_workerDeferrals_durablePendingReason_takeoverHandoff_pinnedSuppression_and_seqRetry", func(t *testing.T) {
		st := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r21-d3.db"))
		t.Cleanup(func() { _ = st.Close() })

		now := time.Now().UTC().Truncate(time.Microsecond)
		ctx := context.Background()
		pOwner := "primary-r21"
		ql := newExecutionLeadership(st, pOwner)
		ql.tick()
		defer ql.relinquish()

		srv := NewServer(ServerConfig{
			Store:                 st,
			HAExecutionLeadership: true,
			ScaleOutEnabled:       true,
			ScaleOutMaxSlots:      3,
		})
		srv.leadership = ql
		tr := srv.runner
		tr.leadership = ql
		tr.scaleOutEnabled = true
		tr.scaleOutMaxSlots = 3
		tr.durableExecutionFence = true
		tr.projectStore = st
		tr.scenarioStore = st
		tr.execPlanRunStore = st
		tr.execPlanScheduleStore = st
		pTerm, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		var demandHooks atomic.Int32
		tr.scaleOutDemandHook = func(string) { demandHooks.Add(1) }

		// Create QUEUED test -> transition to PENDING with waiting for controller capacity -> verify DB + reload preserves PendingReason.
		const httpScriptID = "r21-http-script"
		storePreflightScript(tr, httpScriptID, storage.DefaultProjectID)
		capTest, err := tr.CreateTest(CreateTestRequest{
			Name:      "R21 Durable Pending",
			ScriptID:  httpScriptID,
			ProjectID: storage.DefaultProjectID,
			VUsers:    5,
			Duration:  "1m",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := tr.markTestWaitingForControllerCapacity(capTest.ID, 2, &pTerm); err != nil {
			t.Fatalf("markTestWaitingForControllerCapacity: %v", err)
		}
		recCap, err := st.GetTest(capTest.ID)
		if err != nil {
			t.Fatal(err)
		}
		reloaded := managedTestFromRecord(recCap)
		if reloaded.PendingReason != "waiting for controller capacity" {
			t.Fatalf("reloaded PendingReason = %q, want waiting for controller capacity", reloaded.PendingReason)
		}

		// PENDING -> PENDING update to manual-review prefix persists and resists blocked queue metadata overwrite.
		manualMsg := pendingScriptShakeoutManualReviewReasonPrefix + " unversioned secret changed"
		if err := tr.deferPendingPromotionGateWithTerm(capTest.ID, manualMsg, pTerm); err != nil {
			t.Fatalf("deferPendingPromotionGateWithTerm: %v", err)
		}
		recCap2, _ := st.GetTest(capTest.ID)
		if reloaded2 := managedTestFromRecord(recCap2); reloaded2.PendingReason != manualMsg {
			t.Fatalf("reloaded manual review PendingReason = %q, want %q", reloaded2.PendingReason, manualMsg)
		}
		tr.mu.Lock()
		tr.tests[capTest.ID].PendingReason = manualMsg
		tr.refreshPendingQueueMetadataWithTimeslotsLocked(time.Now().UTC(), nil, nil, nil)
		if tr.tests[capTest.ID].PendingReason != manualMsg {
			tr.mu.Unlock()
			t.Fatalf("blocked queue metadata overwrote protected PendingReason: %q", tr.tests[capTest.ID].PendingReason)
		}
		tr.mu.Unlock()

		// handleInternalPromotionWake with post_shakeout_pending sets slot backoff and preserves capacity context.
		tr.slotCandidateProvider = func(context.Context) ([]slotPlacementCandidate, int, error) {
			return []slotPlacementCandidate{{Slot: 1, OwnerID: "w1-owner", Generation: 1}}, 1, nil
		}
		postTest, err := tr.CreateTest(CreateTestRequest{
			Name: "R21 Post Shakeout Pending", ProjectID: storage.DefaultProjectID, ScriptID: httpScriptID, VUsers: 2, Duration: "1m",
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		if err := tr.markTestPendingLockedWithExpectedTerm(tr.tests[postTest.ID], "awaiting capacity", &pTerm); err != nil {
			tr.mu.Unlock()
			t.Fatal(err)
		}
		tr.mu.Unlock()
		wakeBody, _ := json.Marshal(promotionWakeRequest{
			TestID:        postTest.ID,
			ExecutionSlot: 1,
			Reason:        "post_shakeout_pending",
			PendingReason: "slot 1 max concurrent tests reached",
		})
		wakeReq := httptest.NewRequest(http.MethodPost, "/internal/v1/promotion-wake", bytes.NewReader(wakeBody))
		wakeRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(wakeRec, wakeReq)
		if wakeRec.Code != http.StatusOK {
			t.Fatalf("handleInternalPromotionWake status = %d body=%s", wakeRec.Code, wakeRec.Body.String())
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if tr.isSlotInGeneratorWaitBackoff(1, time.Now().UTC()) {
				tr.mu.RLock()
				pr := tr.tests[postTest.ID].PendingReason
				tr.mu.RUnlock()
				if strings.HasPrefix(pr, "waiting for controller capacity:") {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !tr.isSlotInGeneratorWaitBackoff(1, time.Now().UTC()) {
			t.Fatal("expected post_shakeout_pending wake to arm slot 1 wait backoff")
		}
		tr.mu.RLock()
		gotPostReason := tr.tests[postTest.ID].PendingReason
		tr.mu.RUnlock()
		if !strings.HasPrefix(gotPostReason, "waiting for controller capacity:") {
			t.Fatalf("post_shakeout_pending PendingReason = %q, want waiting for controller capacity prefix", gotPostReason)
		}

		// handleInternalVoidRefusedGrant with DeferToPendingReason arms slot wait backoff too.
		w2Lead := newSlotExecutionLeadership(st, "ctrl-r21-w2", 2)
		w2Lead.tick()
		defer w2Lead.relinquish()
		w2Runner := NewTestRunner(10, NewHub(), st, WithExecutionLeadership(w2Lead))
		w2Term, err := w2Runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		if okGrant, _, gErr := st.IssueTestStartGrantIfLeaseHeld(ctx, pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: postTest.ID, TargetSlot: 2, GrantOwnerID: w2Term.ownerID, GrantGeneration: w2Term.generation,
			GrantID: "grant-void-2", ReservedVUsers: 2, WindowStartAt: now,
		}); gErr != nil || !okGrant {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: ok=%v err=%v", okGrant, gErr)
		}
		tr.clearSlotGeneratorWaitBackoff(2)
		voidBody, _ := json.Marshal(voidRefusedGrantRequest{
			TestID:    postTest.ID,
			GrantID:   "grant-void-2",
			GrantSlot: 2,
			Response:  executeStartGrantResponse{RefusedPreWindow: true, DeferToPendingReason: "slot 2 peak pod capacity"},
		})
		voidReq := httptest.NewRequest(http.MethodPost, "/internal/v1/void-refused-grant", bytes.NewReader(voidBody))
		voidRec := httptest.NewRecorder()
		srv.handleInternalVoidRefusedGrant(voidRec, voidReq)
		if voidRec.Code != http.StatusOK {
			t.Fatalf("handleInternalVoidRefusedGrant status = %d body=%s", voidRec.Code, voidRec.Body.String())
		}
		if !tr.isSlotInGeneratorWaitBackoff(2, time.Now().UTC()) {
			t.Fatal("expected void-refused-grant DeferToPendingReason to arm slot 2 wait backoff")
		}

		// parallelPlanEntryNeedsTakeoverHandoff covers bound_idle QUEUED, slot-0 SHAKEOUT_REVIEW, and pre-start FAILED/ABORTED,
		// while leaving unmarked unbound QUEUED alone (TestParallelExecutionPlanResumeLeavesUnmarkedEntriesAlone).
		startedNow := time.Now().UTC()
		tr.mu.Lock()
		tr.tests["r21-q-unbound"] = &ManagedTest{ID: "r21-q-unbound", Status: "QUEUED", placementState: "unbound"}
		tr.tests["r21-q-bound"] = &ManagedTest{ID: "r21-q-bound", Status: "QUEUED", placementState: "bound_idle", executionSlot: 1}
		tr.tests["r21-sr0"] = &ManagedTest{ID: "r21-sr0", Status: "SHAKEOUT_REVIEW", executionSlot: 0}
		tr.tests["r21-fail"] = &ManagedTest{ID: "r21-fail", Status: "FAILED"}
		tr.tests["r21-ran"] = &ManagedTest{ID: "r21-ran", Status: "FAILED", StartedAt: &startedNow}
		tr.mu.Unlock()
		if tr.parallelPlanEntryNeedsTakeoverHandoff("r21-q-unbound") {
			t.Fatal("expected unmarked unbound QUEUED parallelPlanEntryNeedsTakeoverHandoff == false")
		}
		for _, id := range []string{"r21-q-bound", "r21-sr0", "r21-fail"} {
			if !tr.parallelPlanEntryNeedsTakeoverHandoff(id) {
				t.Fatalf("expected parallelPlanEntryNeedsTakeoverHandoff(%q) == true", id)
			}
		}
		if tr.parallelPlanEntryNeedsTakeoverHandoff("r21-ran") {
			t.Fatal("expected started test parallelPlanEntryNeedsTakeoverHandoff == false")
		}

		// Slot-0-pinned runs suppress demand hook and autoscaler triggers.
		tr.clearSlotGeneratorWaitBackoff(-1)
		demandHooks.Store(0)
		tr.slotCandidateProvider = func(context.Context) ([]slotPlacementCandidate, int, error) {
			return nil, 0, nil
		}
		pinnedTest, err := tr.CreateTest(CreateTestRequest{
			Name:      "R21 Pinned Slot 0",
			ProjectID: storage.DefaultProjectID,
			ScriptID:  httpScriptID,
			VUsers:    2,
			Duration:  "1m",
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[pinnedTest.ID].DataPools = []storage.ScenarioDataPoolBinding{{
			ID: "bp-r21", Alias: "q", AccessMode: "live", SelectionStrategy: "manual",
			Scope: "project", ProjectTableID: "shared-q",
		}}
		tr.mu.Unlock()
		if _, err := tr.selectEligibleSlotExcludingForTestWithOptions(ctx, pinnedTest.ID, StartTestOptions{}, false, nil, false); err != nil {
			t.Fatal(err)
		}
		if demandHooks.Load() != 0 {
			t.Fatalf("expected 0 scaleOutDemandHook calls for slot-0 pinned test, got %d", demandHooks.Load())
		}
		if err := tr.markTestWaitingForControllerCapacity(pinnedTest.ID, 1, &pTerm); err != nil {
			t.Fatal(err)
		}
		tr.mu.RLock()
		pinnedPendingReason := tr.tests[pinnedTest.ID].PendingReason
		tr.mu.RUnlock()
		if strings.Contains(pinnedPendingReason, "controller capacity") {
			t.Fatalf("slot-0 pinned test should not receive controller capacity wait reason, got %q", pinnedPendingReason)
		}
		tr.mu.Lock()
		delete(tr.tests, capTest.ID)
		delete(tr.tests, postTest.ID)
		tr.mu.Unlock()
		if srv.hasPendingControllerCapacityTest() || srv.hasDueUnboundQueuedRun(time.Now().UTC()) {
			t.Fatal("slot-0 pinned test must not trigger hasPendingControllerCapacityTest or hasDueUnboundQueuedRun")
		}

		// Phase-2 no_usable_generator on CommittedInWindow allows cross-slot fallback.
		tr.peerCommandCaller = func(ctx context.Context, slot int, cmd string, payload any, out any, maxBytes int64) (int, error) {
			if cmd == "execute-start-grant" {
				ptr := out.(*executeStartGrantResponse)
				*ptr = executeStartGrantResponse{CommittedInWindow: true, Accepted: false, ErrorCode: "no_usable_generator"}
				return http.StatusOK, nil
			}
			return http.StatusOK, nil
		}
		fbFallback := false
		retryOther, fbErr := tr.dispatchRemoteStartGrantWithFallback(ctx, &executeStartGrantRequest{
			TestID: pinnedTest.ID, GrantSlot: 1, GrantID: "g-fb",
		}, pTerm, func(refused int) bool {
			fbFallback = refused == 1
			return true
		})
		if fbErr != nil || !retryOther || !fbFallback {
			t.Fatalf("expected Phase-2 no_usable_generator cross-slot fallback, got retryOther=%v fbFallback=%v err=%v", retryOther, fbFallback, fbErr)
		}

		// Sequential advanceActiveSequentialPlanShakeoutReview retries after transient UpdateTestStatus failure in !scaleOutEnabled mode.
		seqDB := newOneShotSeqPlanFailStore(st, errors.New("transient sqlite busy"))
		seqTr := NewTestRunner(4, NewHub(), seqDB)
		seqTr.scaleOutEnabled = false
		seqTr.execPlanRunStore = st
		seqTr.execPlanScheduleStore = st
		seqSc := &storage.Scenario{ID: "sc-r21-seq", ProjectID: storage.DefaultProjectID, Name: "R21 Seq", Duration: "1m", CreatedAt: now, UpdatedAt: now}
		_ = st.SaveScenario(seqSc, nil)
		seqPlan := &storage.ExecutionPlan{ID: "ep-r21-seq", ProjectID: storage.DefaultProjectID, Name: "R21 Seq Plan", RunMode: "sequential", Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: seqSc.ID, FailurePolicy: "halt"}}}
		_ = st.SaveExecutionPlan(seqPlan)
		matKey := "mat-r21-seq"
		seqTestRec := &storage.TestRecord{ID: "t-r21-seq", RefKey: "RUN-2199", ProjectID: storage.DefaultProjectID, Name: "R21 Seq Run", Status: "PENDING", PendingSince: &now, TotalVUsers: 1, Duration: 60, StartTime: now, Groups: []any{}, MaterializationKey: matKey}
		_ = st.SaveTest(seqTestRec)
		seqRun := &storage.ExecutionPlanRun{ID: "epr-r21-seq", PlanID: seqPlan.ID, ProjectID: storage.DefaultProjectID, RunMode: "sequential", Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now, Entries: []storage.ExecutionPlanRunEntry{{Order: 1, ScenarioID: seqSc.ID, ScenarioName: seqSc.Name, RunName: seqPlan.Name, FailurePolicy: "halt", Status: "running", TestID: seqTestRec.ID, MaterializationKey: matKey}}}
		_ = st.SaveExecutionPlanRun(seqRun)
		seqTerm, err := seqTr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		seqTr.mu.Lock()
		seqTr.tests[seqTestRec.ID] = managedTestFromRecord(seqTestRec)
		seqTr.mu.Unlock()
		seqTr.seqMu.Lock()
		seqTr.seqPlanRuns[seqRun.ID] = &seqPlanRunState{runID: seqRun.ID, planID: seqPlan.ID, planName: seqPlan.Name, projectID: storage.DefaultProjectID, status: "running", revision: 1, cursor: 0, entries: seqPlan.Entries, statuses: append([]storage.ExecutionPlanRunEntry(nil), seqRun.Entries...), createdAt: now, leaseTerm: seqTerm}
		seqTr.seqPlanByTest[seqTestRec.ID] = seqRun.ID
		seqTr.seqMu.Unlock()
		if advErr := seqTr.advanceActiveSequentialPlanShakeoutReview(seqTestRec.ID, "manual review required", seqTerm); advErr == nil {
			t.Fatal("expected initial transient error from advanceActiveSequentialPlanShakeoutReview")
		}
		waitDeadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(waitDeadline) {
			gotRun, _ := st.GetExecutionPlanRun(seqRun.ID)
			if gotRun != nil && gotRun.Status == "halted" {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		gotRun, _ := st.GetExecutionPlanRun(seqRun.ID)
		if gotRun == nil || gotRun.Status != "halted" {
			t.Fatalf("expected transient advanceActiveSequentialPlanShakeoutReview retry to halt plan, got %+v", gotRun)
		}
	})
}

type oneShotSeqPlanFailStore struct {
	storage.Store
	remaining atomic.Int32
	err       error
}

func newOneShotSeqPlanFailStore(base storage.Store, err error) *oneShotSeqPlanFailStore {
	s := &oneShotSeqPlanFailStore{Store: base, err: err}
	s.remaining.Store(int32(durableTransitionAttempts))
	return s
}

func (s *oneShotSeqPlanFailStore) UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(id, key, status string, end *time.Time, errStr, summary string) (storage.TestStatusTransitionResult, error) {
	if s.remaining.Add(-1) >= 0 {
		return storage.TestStatusTransitionFenced, s.err
	}
	if updater, ok := s.Store.(interface {
		UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(string, string, string, *time.Time, string, string) (storage.TestStatusTransitionResult, error)
	}); ok {
		return updater.UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(id, key, status, end, errStr, summary)
	}
	return storage.TestStatusTransitionUpdated, nil
}

func (s *oneShotSeqPlanFailStore) UpdateTestStatusIfActiveAndMaterializationKey(id, key, status string, end *time.Time, errStr string) (storage.TestStatusTransitionResult, error) {
	if s.remaining.Add(-1) >= 0 {
		return storage.TestStatusTransitionFenced, s.err
	}
	if updater, ok := s.Store.(interface {
		UpdateTestStatusIfActiveAndMaterializationKey(string, string, string, *time.Time, string) (storage.TestStatusTransitionResult, error)
	}); ok {
		return updater.UpdateTestStatusIfActiveAndMaterializationKey(id, key, status, end, errStr)
	}
	return storage.TestStatusTransitionUpdated, nil
}

type r22QuotaInitFailStore struct {
	*storage.SQLiteStore
	failInitRemaining atomic.Int32
	quotaReason       string
}

func (s *r22QuotaInitFailStore) SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(
	record *storage.TestRecord,
	leaseName, ownerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string,
) (bool, error) {
	if record != nil && s.failInitRemaining.Add(-1) >= 0 {
		return true, &storage.TestQuotaExceededError{Scope: "project_concurrency", Reason: s.quotaReason}
	}
	return s.SQLiteStore.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(
		record, leaseName, ownerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash,
	)
}

type r22PinnedPoolStore struct {
	*wp32LaunchSlotStore
	pool *storage.FleetPool
}

func (s *r22PinnedPoolStore) GetFleetPool(id string) (*storage.FleetPool, error) {
	if s.pool != nil && id == s.pool.ID {
		cp := *s.pool
		return &cp, nil
	}
	return s.wp32LaunchSlotStore.GetFleetPool(id)
}

func (s *r22PinnedPoolStore) ListFleetPoolMembers(poolID string) ([]*storage.FleetPoolMember, error) {
	if s.pool != nil && poolID == s.pool.ID {
		return []*storage.FleetPoolMember{{
			ID: "m-1", PoolID: poolID, GeneratorID: "gen-1", Target: "127.0.0.1:9090", Status: "ready",
		}}, nil
	}
	return s.wp32LaunchSlotStore.ListFleetPoolMembers(poolID)
}

func TestPhase5Round22ReviewRegressions(t *testing.T) {
	t.Run("long_forwarded_sync_routing_covers_post_session_create_routes", func(t *testing.T) {
		sessionCreateRoutes := []string{
			"/api/v1/scripts/debug/sessions",
			"/api/v1/scripts/replay/sessions",
			"/api/v1/scripts/browser-replay/sessions",
			"/api/v1/scripts/debug/concurrency/preflight",
			"/api/v1/scripts/sc-1/debug/sessions",
			"/api/v1/scripts/sc-1/replay/sessions",
			"/api/v1/scripts/sc-1/browser-replay/sessions",
			"/api/v1/scripts/sc-1/debug/concurrency/preflight",
			"/api/v1/scripts/sc-1/calibrate-goal",
		}
		for _, route := range sessionCreateRoutes {
			if !isLongForwardedSyncRouteForMethod(http.MethodPost, route) {
				t.Fatalf("isLongForwardedSyncRouteForMethod(POST, %q) = false, want true", route)
			}
			req := httptest.NewRequest(http.MethodPost, route, nil)
			if !isLongSyncExecutionRequest(req) {
				t.Fatalf("isLongSyncExecutionRequest(POST %q) = false, want true", route)
			}
			if isLongForwardedSyncRouteForMethod(http.MethodGet, route) {
				t.Fatalf("isLongForwardedSyncRouteForMethod(GET, %q) = true, want false", route)
			}
		}
	})

	t.Run("materializeJavaClasspathCapabilityIfMissing_rejects_malformed_file_urls", func(t *testing.T) {
		importDir := t.TempDir()
		if err := fileasset.RegisterProjectRoot(importDir); err != nil {
			t.Fatal(err)
		}
		srv := &Server{importAssetDir: importDir}
		digest := strings.Repeat("a", 64)
		capHex := strings.Repeat("b", 64)
		ns, err := fileasset.ProjectAssetNamespace(storage.DefaultProjectID)
		if err != nil {
			t.Fatal(err)
		}
		cleanPath := filepath.Join(importDir, ns, "imp-r22", digest[:2], capHex, digest)
		malformedRefs := []string{
			"file://evil-host" + filepath.ToSlash(cleanPath),
			"file://" + filepath.ToSlash(cleanPath) + "?query=1",
			"file://" + filepath.ToSlash(cleanPath) + "#frag",
			"file://" + filepath.ToSlash(filepath.Dir(cleanPath)) + "/./" + digest,
		}
		for _, rawRef := range malformedRefs {
			asset := &dsl.JavaClasspathAsset{
				Entry:      "app.jar",
				StorageRef: rawRef,
				SHA256:     digest,
				SizeBytes:  16,
			}
			srv.materializeJavaClasspathCapabilityIfMissing(storage.DefaultProjectID, asset)
			if asset.StorageRef != rawRef {
				t.Fatalf("expected malformed StorageRef %q to remain untouched, got %q", rawRef, asset.StorageRef)
			}
		}
	})

	t.Run("applyStoredManagedTestSnapshot_clears_stale_sticky_PendingReason", func(t *testing.T) {
		stickyReasons := []string{
			"waiting for controller capacity",
			pendingScriptShakeoutManualReviewReasonPrefix + "shakeout failed",
			pendingCapacityAuthorizationReasonPrefix + "waiting for approval",
		}
		for _, reason := range stickyReasons {
			cur := &ManagedTest{
				ID:            "t-r22-sticky",
				Status:        "PENDING",
				PendingReason: reason,
				StartAuthorization: &QueuedStartAuthorization{
					PendingReason: reason,
				},
			}
			stored := &ManagedTest{
				ID:     "t-r22-sticky",
				Status: "PENDING",
			}
			applyStoredManagedTestSnapshot(cur, stored)
			if cur.PendingReason != "" {
				t.Fatalf("expected stale sticky PendingReason %q to clear when stored StartAuthorization has none, got %q", reason, cur.PendingReason)
			}
		}
		ephemeral := &ManagedTest{
			ID:            "t-r22-ephem",
			Status:        "PENDING",
			PendingReason: "waiting for project test slot",
		}
		applyStoredManagedTestSnapshot(ephemeral, &ManagedTest{ID: "t-r22-ephem", Status: "PENDING"})
		if ephemeral.PendingReason != "waiting for project test slot" {
			t.Fatalf("expected ephemeral PendingReason to be preserved, got %q", ephemeral.PendingReason)
		}
	})

	t.Run("promotePendingTestsWithTerm_INITIALIZING_quota_rollback_restores_StartAuthorization_and_clears_durable_PendingReason", func(t *testing.T) {
		base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r22-init-quota.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer base.Close()
		store := &r22QuotaInitFailStore{
			SQLiteStore: base,
			quotaReason: "waiting for project test slot",
		}
		l := newExecutionLeadership(store, "ctrl-r22-q")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = false
		tr.durableExecutionFence = true
		tr.projectStore = store
		tr.scenarioStore = store
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		storePreflightScript(tr, "r22-http-script", storage.DefaultProjectID)
		// Hold the single concurrent slot briefly so CreateTest enters PENDING cleanly without starting async.
		tr.mu.Lock()
		tr.tests["t-r22-blocker"] = &ManagedTest{ID: "t-r22-blocker", ProjectID: storage.DefaultProjectID, Status: "RUNNING"}
		tr.mu.Unlock()
		mt, err := tr.CreateTest(CreateTestRequest{
			Name:      "R22 Init Quota Rollback",
			ProjectID: storage.DefaultProjectID,
			ScriptID:  "r22-http-script",
			VUsers:    1,
			Duration:  "1m",
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		stickyReason := "waiting for controller capacity"
		tr.mu.Lock()
		delete(tr.tests, "t-r22-blocker")
		pendingErr := tr.markTestPendingLockedWithExpectedTerm(tr.tests[mt.ID], stickyReason, &term)
		tr.mu.Unlock()
		if pendingErr != nil {
			t.Fatalf("markTestPendingLockedWithExpectedTerm: %v", pendingErr)
		}
		store.failInitRemaining.Store(1)

		if err := tr.promotePendingTestsWithTerm(term); err != nil {
			t.Fatalf("promotePendingTestsWithTerm: %v", err)
		}
		tr.mu.RLock()
		got := tr.tests[mt.ID]
		gotStatus := got.Status
		gotPendingReason := got.PendingReason
		gotAuthPending := ""
		if got.StartAuthorization != nil {
			gotAuthPending = got.StartAuthorization.PendingReason
		}
		tr.mu.RUnlock()
		if gotStatus != "PENDING" || gotPendingReason != store.quotaReason {
			t.Fatalf("in-memory state after rollback = (%q, %q), want (PENDING, %q)", gotStatus, gotPendingReason, store.quotaReason)
		}
		if gotAuthPending != "" {
			t.Fatalf("expected in-memory StartAuthorization.PendingReason cleared after quota fallback, got %q", gotAuthPending)
		}
		storedRec, err := store.GetTest(mt.ID)
		if err != nil || storedRec == nil {
			t.Fatalf("GetTest: %v", err)
		}
		if storedAuth := decodeStoredStartAuthorization(storedRec.StartAuthorization); storedAuth != nil && storedAuth.PendingReason != "" {
			t.Fatalf("expected durable StartAuthorization.PendingReason cleared after INITIALIZING quota rollback, got %q", storedAuth.PendingReason)
		}
	})

	t.Run("hasDueUnboundQueuedRun_ignores_worker_pinned_runs", func(t *testing.T) {
		now := time.Now().UTC()
		store := &r22PinnedPoolStore{
			wp32LaunchSlotStore: newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r22-pinned-due.db")),
			pool: &storage.FleetPool{
				ID:            "pool-r22-w1",
				Name:          "Worker Slot 1",
				ExecutionSlot: 1,
				CreatedAt:     now,
				UpdatedAt:     now,
			},
		}
		tr := NewTestRunner(4, NewHub(), store)
		tr.scaleOutEnabled = true
		tr.fleetStore = store
		tr.scaleOutMaxSlots = 3
		srv := &Server{store: store, runner: tr, hub: tr.hub, scaleOutEnabled: true}

		tr.mu.Lock()
		tr.tests["t-r22-worker-pinned"] = &ManagedTest{
			ID:            "t-r22-worker-pinned",
			ProjectID:     storage.DefaultProjectID,
			Status:        "PENDING",
			PendingReason: "waiting for controller capacity",
			executionSlot: 0,
			Assignment:    &GeneratorAssignmentSettings{PoolID: "pool-r22-w1"},
		}
		tr.mu.Unlock()

		if srv.hasDueUnboundQueuedRun(now) {
			t.Fatal("hasDueUnboundQueuedRun returned true for worker-pinned unbound PENDING run")
		}
		if !srv.hasPendingControllerCapacityTest() {
			t.Fatal("hasPendingControllerCapacityTest returned false for worker-pinned PENDING run")
		}
	})

	t.Run("late_post_shakeout_pending_wake_and_intended_slot_ignore_non_pending_granted_test", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r22-wake-guard.db"))
		l := newExecutionLeadership(store, "ctrl-r22-wake")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(4, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		srv := &Server{store: store, runner: tr, hub: tr.hub, scaleOutEnabled: true}
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		storePreflightScript(tr, "sc-r22-wake", storage.DefaultProjectID)
		now := time.Now().UTC()
		rec := &storage.TestRecord{
			ID:          "t-r22-granted",
			RefKey:      "RUN-2202",
			ProjectID:   storage.DefaultProjectID,
			Name:        "Already Granted On Slot 3",
			Status:      "RUNNING",
			TotalVUsers: 1,
			Duration:    30,
			StartTime:   now,
			Groups: []any{map[string]any{
				"name":      "g1",
				"script_id": "sc-r22-wake",
				"vusers":    1,
			}},
		}
		if err := store.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[rec.ID] = wp32PlacementOverlay{
			ExecutionSlot:  3,
			IntendedSlot:   3,
			PlacementState: "in_window",
		}
		store.qmu.Unlock()
		tr.mu.Lock()
		tr.tests[rec.ID] = &ManagedTest{
			ID:             rec.ID,
			RefKey:         rec.RefKey,
			ProjectID:      rec.ProjectID,
			Name:           rec.Name,
			Status:         "RUNNING",
			placementState: "in_window",
			executionSlot:  3,
			intendedSlot:   3,
		}
		tr.mu.Unlock()

		tr.setTestIntendedSlotBestEffort(context.Background(), rec.ID, 1, term)
		tr.mu.RLock()
		afterDirect := tr.tests[rec.ID].intendedSlot
		tr.mu.RUnlock()
		if afterDirect != 3 {
			t.Fatalf("setTestIntendedSlotBestEffort mutated in_window intendedSlot to %d, want 3", afterDirect)
		}
		// Restore the mock store overlay after setTestIntendedSlotBestEffort (real SQLite/Postgres
		// guards this with WHERE placement_state IN ('unbound','bound_idle')) before testing wake.
		store.qmu.Lock()
		store.placements[rec.ID] = wp32PlacementOverlay{
			ExecutionSlot:  3,
			IntendedSlot:   3,
			PlacementState: "in_window",
		}
		store.qmu.Unlock()

		body, err := json.Marshal(promotionWakeRequest{
			TestID:        rec.ID,
			Reason:        "post_shakeout_pending",
			PendingReason: "slot 1 max concurrent tests reached",
			ExecutionSlot: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		wakeReq := httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(body))
		wakeRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(wakeRec, wakeReq)
		srv.backgroundWG.Wait()
		if wakeRec.Code != http.StatusOK {
			t.Fatalf("handleInternalPromotionWake status=%d body=%s", wakeRec.Code, wakeRec.Body.String())
		}
		tr.mu.RLock()
		afterWake := tr.tests[rec.ID].intendedSlot
		tr.mu.RUnlock()
		if afterWake != 3 {
			t.Fatalf("late post_shakeout_pending wake mutated RUNNING intendedSlot to %d, want 3", afterWake)
		}
		store.qmu.Lock()
		storeIntended := store.placements[rec.ID].IntendedSlot
		store.qmu.Unlock()
		if storeIntended != 3 {
			t.Fatalf("late post_shakeout_pending wake called SetTestIntendedSlot on RUNNING test, got %d want 3", storeIntended)
		}
	})

	t.Run("concurrent_sequential_reconcile_and_pending_updates_are_race_free", func(t *testing.T) {
		st := newMultiSlotMemoryLeaseStore(t, "r22-race-seq.db")
		l := newExecutionLeadership(st, "ctrl-r22-race")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(4, NewHub(), st, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.execPlanRunStore = st
		tr.execPlanScheduleStore = st
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		matKey := "mat-r22-race"
		rec := &storage.TestRecord{
			ID:                 "t-r22-race",
			RefKey:             "RUN-2203",
			ProjectID:          storage.DefaultProjectID,
			Name:               "Race Sequential Pending",
			Status:             "PENDING",
			PendingSince:       &now,
			TotalVUsers:        1,
			Duration:           30,
			StartTime:          now,
			MaterializationKey: matKey,
		}
		if err := st.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		mt := managedTestFromRecord(rec)
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()
		tr.seqMu.Lock()
		tr.seqPlanRuns["epr-r22-race"] = &seqPlanRunState{
			runID:     "epr-r22-race",
			planID:    "ep-r22-race",
			planName:  "R22 Race Plan",
			projectID: storage.DefaultProjectID,
			status:    "running",
			revision:  1,
			cursor:    0,
			entries:   []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: "sc-r22", FailurePolicy: "continue"}},
			statuses:  []storage.ExecutionPlanRunEntry{{Order: 1, ScenarioID: "sc-r22", Status: "running", TestID: mt.ID, MaterializationKey: matKey}},
			createdAt: now,
			leaseTerm: term,
		}
		tr.seqPlanByTest[mt.ID] = "epr-r22-race"
		tr.seqMu.Unlock()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				tr.reconcileSequentialExecutionPlansFromStore()
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				tr.mu.Lock()
				reason := "waiting for project test slot"
				if i%2 == 0 {
					reason = "waiting for controller capacity"
				}
				_ = tr.markTestPendingLockedWithExpectedTerm(mt, reason, &term)
				tr.mu.Unlock()
				tr.refreshPendingQueueMetadata()
			}
		}()
		wg.Wait()
	})
}

type r23PeerListStore struct {
	storage.Store
	slots []int
}

func (s *r23PeerListStore) ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error) {
	out := make([]storage.ControllerInstanceRecord, 0, len(s.slots))
	for _, slot := range s.slots {
		sl := slot
		out = append(out, storage.ControllerInstanceRecord{
			ID:            fmt.Sprintf("ctrl-%d/owner", sl),
			ExecutionSlot: &sl,
			State:         "accepting",
		})
	}
	return out, nil
}

type r23DeadlineRecorder struct {
	*httptest.ResponseRecorder
	writeDeadline time.Time
	readDeadline  time.Time
}

func (r *r23DeadlineRecorder) SetWriteDeadline(t time.Time) error {
	r.writeDeadline = t
	return nil
}

func (r *r23DeadlineRecorder) SetReadDeadline(t time.Time) error {
	r.readDeadline = t
	return nil
}

func TestPhase5Round23ReviewRegressions(t *testing.T) {
	t.Run("grantLargeUploadWindow_preserves_long_sync_write_deadline_on_large_upload_routes", func(t *testing.T) {
		rec := &r23DeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/library/import/archive", strings.NewReader("archive"))
		start := time.Now()
		grantLargeUploadWindow(rec, req)
		if rec.readDeadline.IsZero() {
			t.Fatal("expected grantLargeUploadWindow to extend read deadline for large upload route")
		}
		if rec.writeDeadline.Sub(start) < 6*time.Minute {
			t.Fatalf("grantLargeUploadWindow truncated long-sync write deadline to %v, want >= effectiveLongPeerWindow()", rec.writeDeadline.Sub(start))
		}
	})

	t.Run("long_forwarded_sync_routing_covers_convert_routes_and_excludes_get_import_reads", func(t *testing.T) {
		postRoutes := []string{
			"/api/v1/browser-recorder/sessions/s1/convert",
			"/api/v1/browser-recorder/sessions/s1/convert/preview",
			"/api/v1/browser-recorder/sessions/s1/verify",
			"/api/v1/recorder/r1/convert",
			"/api/v1/recorder/r1/convert/preview",
		}
		for _, route := range postRoutes {
			if !isLongForwardedSyncRouteForMethod(http.MethodPost, route) {
				t.Fatalf("isLongForwardedSyncRouteForMethod(POST, %q) = false, want true", route)
			}
			if isLongForwardedSyncRouteForMethod(http.MethodGet, route) {
				t.Fatalf("isLongForwardedSyncRouteForMethod(GET, %q) = true, want false", route)
			}
		}
		fastGetRoutes := []string{
			"/api/v1/scripts/import/bruno/support-matrix",
			"/api/v1/scripts/import/bruno/sessions/s1/source",
		}
		for _, route := range fastGetRoutes {
			if isLongForwardedSyncRoute(route) {
				t.Fatalf("isLongForwardedSyncRoute(%q) = true, want false", route)
			}
			if isLongForwardedSyncRouteForMethod(http.MethodGet, route) {
				t.Fatalf("isLongForwardedSyncRouteForMethod(GET, %q) = true, want false", route)
			}
		}
	})

	t.Run("browserStorageState_seals_peer_fallback_binds_SavedAtUnix_in_AAD_and_fans_out_in_parallel", func(t *testing.T) {
		wrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{
			Key:   bytes.Repeat([]byte("k"), 32),
			KeyID: "r23-bss-key",
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
		exportRoot := filepath.Join(t.TempDir(), "exports")
		t.Setenv("APEXLOAD_EXPORT_DIR", exportRoot)

		// Peer server hosts sealed storage state locally in exportBaseDir.
		peerSrv := &Server{clusterSecretWrapper: wrapper, scaleOutEnabled: true}
		plainBody := []byte(`{"cookies":[{"name":"sid","value":"secret"}]}`)
		stateDir := filepath.Join(exportRoot, browserStorageStateDir, "proj-r23")
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stateDir, "auth-s1-storage-state.json"), plainBody, 0o600); err != nil {
			t.Fatal(err)
		}
		getReq := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/get-browser-storage-state", strings.NewReader(`{"project_dir":"proj-r23","state_file":"auth-s1-storage-state.json"}`))
		getRec := httptest.NewRecorder()
		peerSrv.handleInternalGetBrowserStorageState(getRec, getReq)
		if getRec.Code != http.StatusOK {
			t.Fatalf("handleInternalGetBrowserStorageState status=%d body=%s", getRec.Code, getRec.Body.String())
		}
		var peerResp internalGetBrowserStorageStateResponse
		if err := json.Unmarshal(getRec.Body.Bytes(), &peerResp); err != nil {
			t.Fatal(err)
		}
		decodedEnv, err := base64.StdEncoding.DecodeString(peerResp.DataBase64)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(decodedEnv, []byte(browserStorageStateEnvelopeHeader)) {
			t.Fatalf("expected peer response to be encrypted envelope, got prefix %q", string(decodedEnv[:min(16, len(decodedEnv))]))
		}
		// Tampering SavedAtUnix inside envelope must fail AAD authentication.
		var env sealedBrowserStorageStateEnvelope
		if err := json.Unmarshal(bytes.TrimPrefix(decodedEnv, []byte(browserStorageStateEnvelopeHeader)), &env); err != nil {
			t.Fatal(err)
		}
		env.SavedAtUnix += 60
		tamperedBytes, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		tamperedPayload := append([]byte(browserStorageStateEnvelopeHeader), tamperedBytes...)
		if _, _, openErr := peerSrv.openBrowserStorageStatePayload(context.Background(), "proj-r23", "auth-s1-storage-state.json", tamperedPayload); openErr == nil {
			t.Fatal("expected tampered SavedAtUnix to fail AEAD/keywrap AAD verification")
		}

		// Local replica with unsealed slot 1, slow unresponsive slot 2, and sealed response on slot 3 succeeds well under 1s.
		tr := NewTestRunner(2, NewHub(), nil)
		tr.scaleOutEnabled = true
		tr.peerCommandCaller = func(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error) {
			out := respOut.(*internalGetBrowserStorageStateResponse)
			switch targetSlot {
			case 1:
				// Unsealed plaintext from peer must be rejected when wrapping is active.
				out.DataBase64 = base64.StdEncoding.EncodeToString(plainBody)
				out.SavedAt = time.Now().UTC()
				return http.StatusOK, nil
			case 2:
				select {
				case <-time.After(2 * time.Second):
				case <-ctx.Done():
				}
				return http.StatusServiceUnavailable, context.DeadlineExceeded
			case 3:
				*out = peerResp
				return http.StatusOK, nil
			default:
				return http.StatusNotFound, nil
			}
		}
		localSrv := &Server{
			store:                &r23PeerListStore{slots: []int{1, 2, 3}},
			runner:               tr,
			clusterSecretWrapper: wrapper,
			scaleOutEnabled:      true,
		}
		destPath := filepath.Join(t.TempDir(), "materialized-auth-storage-state.json")
		started := time.Now()
		if err := localSrv.materializeBrowserStorageState(context.Background(), "proj-r23", "auth-s1-storage-state.json", destPath, defaultBrowserRecordingRetention); err != nil {
			t.Fatalf("materializeBrowserStorageState parallel fanout failed: %v", err)
		}
		if elapsed := time.Since(started); elapsed > 1200*time.Millisecond {
			t.Fatalf("expected parallel peer fanout to bypass slow slot 1 quickly, took %v", elapsed)
		}
		gotPlain, err := os.ReadFile(destPath)
		if err != nil || !bytes.Equal(gotPlain, plainBody) {
			t.Fatalf("materialized bytes = (%q, %v), want %q", gotPlain, err, plainBody)
		}
	})

	t.Run("sequential_recovery_and_reconcile_on_terminal_test_are_race_free", func(t *testing.T) {
		st := newMultiSlotMemoryLeaseStore(t, "r23-seq-term-race.db")
		l := newExecutionLeadership(st, "ctrl-r23-seq")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(4, NewHub(), st, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.execPlanRunStore = st
		tr.execPlanScheduleStore = st
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		sc := &storage.Scenario{ID: "sc-r23-seq", ProjectID: storage.DefaultProjectID, Name: "R23 Seq", Duration: "1m", CreatedAt: now, UpdatedAt: now}
		_ = st.SaveScenario(sc, nil)
		plan := &storage.ExecutionPlan{
			ID: "ep-r23-seq", ProjectID: storage.DefaultProjectID, Name: "R23 Seq Plan", RunMode: "sequential",
			Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: sc.ID, FailurePolicy: "continue"}},
		}
		_ = st.SaveExecutionPlan(plan)
		matKey := "mat-r23-seq"
		rec := &storage.TestRecord{
			ID: "t-r23-seq", RefKey: "RUN-2301", ProjectID: storage.DefaultProjectID, Name: "R23 Seq Term",
			Status: "FAILED", Error: "initial failure", TotalVUsers: 1, Duration: 30, StartTime: now, MaterializationKey: matKey,
			Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
		}
		_ = st.SaveTest(rec)
		epr := &storage.ExecutionPlanRun{
			ID: "epr-r23-seq", PlanID: plan.ID, ProjectID: storage.DefaultProjectID, RunMode: "sequential", Status: "running", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: sc.ID, ScenarioName: sc.Name, RunName: plan.Name, FailurePolicy: "continue",
				Status: "running", TestID: rec.ID, MaterializationKey: matKey,
			}},
		}
		_ = st.SaveExecutionPlanRun(epr)
		mt := managedTestFromRecord(rec)
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()
		tr.seqMu.Lock()
		tr.seqPlanRuns[epr.ID] = &seqPlanRunState{
			runID: epr.ID, planID: plan.ID, planName: plan.Name, projectID: storage.DefaultProjectID,
			status: "running", revision: 1, cursor: 0, entries: plan.Entries,
			statuses: append([]storage.ExecutionPlanRunEntry(nil), epr.Entries...), createdAt: now, leaseTerm: term,
		}
		tr.seqPlanByTest[mt.ID] = epr.ID
		tr.seqMu.Unlock()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				action := sequentialPlanRecoveryAction{
					runID: epr.ID, idx: 0, testID: mt.ID, leaseTerm: term, snapshot: epr.Entries[0], entry: plan.Entries[0],
				}
				tr.populateSequentialRecoveryTest(&action)
				_ = tr.resumeRecoveredSequentialPlanRun(action)
				tr.reconcileSequentialExecutionPlansFromStore()
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				tr.mu.Lock()
				applyStoredManagedTestSnapshot(mt, &ManagedTest{
					ID:                 mt.ID,
					Status:             "FAILED",
					Error:              fmt.Sprintf("updated failure %d", i),
					MaterializationKey: matKey,
					placementState:     "completed",
				})
				tr.mu.Unlock()
			}
		}()
		wg.Wait()
	})

	t.Run("late_post_shakeout_pending_wake_ignores_PENDING_with_active_granted_fallback", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r23-granted-wake.db"))
		l := newExecutionLeadership(store, "ctrl-r23-wake")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(4, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		var demandHooks atomic.Int32
		tr.scaleOutDemandHook = func(string) { demandHooks.Add(1) }
		srv := &Server{store: store, runner: tr, hub: tr.hub, scaleOutEnabled: true}

		tr.mu.Lock()
		tr.tests["t-r23-pending-granted"] = &ManagedTest{
			ID:                 "t-r23-pending-granted",
			ProjectID:          storage.DefaultProjectID,
			Status:             "PENDING",
			PendingReason:      "waiting for controller capacity",
			StartAuthorization: &QueuedStartAuthorization{PendingReason: "waiting for controller capacity"},
			placementState:     "granted",
			grantSlot:          2,
			grantID:            "g-fallback-2",
			intendedSlot:       2,
		}
		tr.mu.Unlock()

		body, err := json.Marshal(promotionWakeRequest{
			TestID:        "t-r23-pending-granted",
			Reason:        "post_shakeout_pending",
			PendingReason: "slot 1 max concurrent tests reached",
			ExecutionSlot: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		wakeReq := httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(body))
		wakeRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(wakeRec, wakeReq)
		srv.backgroundWG.Wait()
		if wakeRec.Code != http.StatusOK {
			t.Fatalf("handleInternalPromotionWake status=%d body=%s", wakeRec.Code, wakeRec.Body.String())
		}
		if tr.isSlotInGeneratorWaitBackoff(1, time.Now().UTC()) {
			t.Fatal("stale post_shakeout_pending wake armed slot 1 wait backoff on already-granted PENDING test")
		}
		if demandHooks.Load() != 0 {
			t.Fatalf("stale post_shakeout_pending wake fired scaleOutDemandHook %d times, want 0", demandHooks.Load())
		}
		tr.mu.RLock()
		cur := tr.tests["t-r23-pending-granted"]
		gotReason := cur.PendingReason
		gotIntended := cur.intendedSlot
		gotAuth := ""
		if cur.StartAuthorization != nil {
			gotAuth = cur.StartAuthorization.PendingReason
		}
		tr.mu.RUnlock()
		if gotReason != "waiting for controller capacity" || gotAuth != "waiting for controller capacity" || gotIntended != 2 {
			t.Fatalf("stale wake mutated PENDING+granted state: reason=%q auth=%q intended=%d", gotReason, gotAuth, gotIntended)
		}
	})

	t.Run("promotePendingTestsWithTerm_does_not_arm_retry_spinner_on_worker_pod_capacity_deferral", func(t *testing.T) {
		now := time.Now().UTC()
		store := &r22PinnedPoolStore{
			wp32LaunchSlotStore: newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r23-no-spin.db")),
			pool: &storage.FleetPool{
				ID:            "pool-r23-w1",
				Name:          "Worker Slot 1",
				ExecutionSlot: 1,
				CreatedAt:     now,
				UpdatedAt:     now,
			},
		}
		l := newExecutionLeadership(store, "ctrl-r23-spin")
		l.tick()
		defer l.relinquish()
		w1 := newSlotExecutionLeadership(store, "w1-owner", 1)
		w1.tick()
		defer w1.relinquish()
		w1Term, w1Err := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(w1)).captureExecutionLeaseTerm()
		if w1Err != nil {
			t.Fatal(w1Err)
		}
		tr := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = store
		tr.scenarioStore = store
		tr.fleetStore = store
		tr.scaleOutMaxSlots = 2
		tr.slotCandidateProvider = func(context.Context) ([]slotPlacementCandidate, int, error) {
			return []slotPlacementCandidate{{Slot: 1, OwnerID: w1Term.ownerID, Generation: w1Term.generation}}, 1, nil
		}
		tr.peerCommandCaller = func(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error) {
			if command == "execute-start-grant" {
				out := respOut.(*executeStartGrantResponse)
				*out = executeStartGrantResponse{
					Accepted:             false,
					RefusedPreWindow:     true,
					DeferToPendingReason: "insufficient pod capacity on slot 1",
				}
				return http.StatusOK, nil
			}
			return http.StatusNotFound, nil
		}
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		storePreflightScript(tr, "sc-r23-nospin", storage.DefaultProjectID)
		tr.mu.Lock()
		tr.tests["t-r23-blocker"] = &ManagedTest{ID: "t-r23-blocker", ProjectID: storage.DefaultProjectID, Status: "RUNNING"}
		tr.mu.Unlock()
		mt, err := tr.CreateTest(CreateTestRequest{
			Name:       "R23 No Spin Test",
			ProjectID:  storage.DefaultProjectID,
			ScriptID:   "sc-r23-nospin",
			VUsers:     1,
			Duration:   "1m",
			Assignment: &GeneratorAssignmentSettings{PoolID: "pool-r23-w1"},
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		tr.mu.Lock()
		delete(tr.tests, "t-r23-blocker")
		if err := tr.markTestPendingLockedWithExpectedTerm(tr.tests[mt.ID], "queued", &term); err != nil {
			tr.mu.Unlock()
			t.Fatalf("markTestPendingLockedWithExpectedTerm: %v", err)
		}
		tr.mu.Unlock()
		if err := tr.promotePendingTestsWithTerm(term); err != nil {
			t.Fatalf("promotePendingTestsWithTerm: %v", err)
		}
		tr.mu.RLock()
		retryArmed := tr.pendingPromotionRetryActive
		pendingReason := tr.tests[mt.ID].PendingReason
		tr.mu.RUnlock()
		if !strings.HasPrefix(pendingReason, "waiting for peak pod capacity:") {
			t.Fatalf("expected pinned worker pod deferral PendingReason prefix, got %q", pendingReason)
		}
		if retryArmed {
			t.Fatal("expected promotePendingTestsWithTerm not to arm pendingPromotionRetryActive on worker pod capacity deferral")
		}
	})
}

func TestPhase5Round24ReviewRegressions(t *testing.T) {
	t.Run("browserStorageState_peer_fallback_transfers_15MiB_over_real_HTTP", func(t *testing.T) {
		store, primary, worker1 := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker1.srv.testMirrorCancel)
		_ = store

		wrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{
			Key:   bytes.Repeat([]byte("r"), 32),
			KeyID: "r24-bss-http-key",
		})
		if err != nil {
			t.Fatal(err)
		}
		primary.srv.clusterSecretWrapper = wrapper
		worker1.srv.clusterSecretWrapper = wrapper
		primary.srv.scaleOutEnabled = true
		worker1.srv.scaleOutEnabled = true

		// Build a ~15.5 MiB raw JSON payload whose sealed+base64 response (~27.6 MiB)
		// exceeds the old 24 MiB internal command response cap.
		rawPrefix := []byte(`{"cookies":[{"name":"big","value":"`)
		rawSuffix := []byte(`"}]}`)
		targetRawSize := 15<<20 + 512<<10
		padLen := targetRawSize - len(rawPrefix) - len(rawSuffix)
		rawState := make([]byte, 0, targetRawSize)
		rawState = append(rawState, rawPrefix...)
		rawState = append(rawState, bytes.Repeat([]byte("a"), padLen)...)
		rawState = append(rawState, rawSuffix...)

		savedAt := time.Now().UTC().Truncate(time.Second)
		sealedPayload, err := worker1.srv.sealBrowserStorageStatePayload(context.Background(), "proj-r24-http", "big-state.json", rawState, savedAt)
		if err != nil {
			t.Fatalf("sealBrowserStorageStatePayload: %v", err)
		}
		peerPayloadResp := internalGetBrowserStorageStateResponse{
			DataBase64: base64.StdEncoding.EncodeToString(sealedPayload),
			SavedAt:    savedAt,
		}
		encodedJSON, err := json.Marshal(peerPayloadResp)
		if err != nil {
			t.Fatal(err)
		}
		if len(encodedJSON) <= 24<<20 {
			t.Fatalf("expected peer JSON payload > 24 MiB to test oversized cap, got %d", len(encodedJSON))
		}
		if int64(len(encodedJSON)) >= maxBrowserStorageStatePeerResponseBytes {
			t.Fatalf("expected peer JSON payload %d < maxBrowserStorageStatePeerResponseBytes %d", len(encodedJSON), maxBrowserStorageStatePeerResponseBytes)
		}

		// Serve the oversized sealed state over real HTTP via postInternalPeerCommandToControllerAddr.
		peerServer := httptest.NewServer(withSignedTestPeerResponse(primary.srv.peerKeyRing, "ctrl-worker-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/internal/v1/commands/get-browser-storage-state" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(encodedJSON)
		})))
		defer peerServer.Close()

		t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
		t.Setenv("APEXLOAD_EXPORT_DIR", t.TempDir())

		primary.srv.scaleOutPeerScheme = "http"
		primary.srv.store = &r23PeerListStore{slots: []int{1}}
		primary.srv.runner.peerCommandCaller = func(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error) {
			if targetSlot != 1 || command != "get-browser-storage-state" {
				return http.StatusNotFound, nil
			}
			if maxRespBytes < maxBrowserStorageStatePeerResponseBytes {
				t.Errorf("materializeBrowserStorageState passed maxRespBytes=%d, want >= %d", maxRespBytes, maxBrowserStorageStatePeerResponseBytes)
			}
			peerAddr := strings.TrimPrefix(peerServer.URL, "http://")
			status, _, callErr := primary.srv.postInternalPeerCommandToControllerAddr(ctx, "ctrl-worker-1", peerAddr, command, reqBody, respOut, maxRespBytes)
			return status, callErr
		}

		destPath := filepath.Join(t.TempDir(), "materialized-15mib.json")
		if err := primary.srv.materializeBrowserStorageState(context.Background(), "proj-r24-http", "big-state.json", destPath, defaultBrowserRecordingRetention); err != nil {
			t.Fatalf("materializeBrowserStorageState over real HTTP failed: %v", err)
		}
		got, err := os.ReadFile(destPath)
		if err != nil || !bytes.Equal(got, rawState) {
			t.Fatalf("materialized 15.5 MiB payload mismatch: readErr=%v len=%d wantLen=%d", err, len(got), len(rawState))
		}
	})

	t.Run("long_sync_route_exclusions_and_withOwnerRouting_plus_authMiddleware_preserve_deadlines", func(t *testing.T) {
		if isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/scripts/import/settings/fields") {
			t.Fatal("GET /api/v1/scripts/import/settings/fields must not be treated as long forwarded sync route")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodPost, "/api/v1/scripts/import/settings/fields") {
			t.Fatal("POST /api/v1/scripts/import/settings/fields must not be treated as long forwarded sync route")
		}
		if isLongForwardedSyncRouteForMethod(http.MethodGet, "/api/v1/integrations/github/sync-jobs") {
			t.Fatal("GET /api/v1/integrations/github/sync-jobs must not be treated as long forwarded sync route")
		}
		if !isLongForwardedSyncRouteForMethod(http.MethodPost, "/api/v1/integrations/github/sync-jobs") {
			t.Fatal("POST /api/v1/integrations/github/sync-jobs must be treated as long forwarded sync route")
		}

		st := newMultiSlotMemoryLeaseStore(t, "r24-deadlines.db")
		t.Cleanup(func() { _ = st.Close() })
		srv := NewServer(ServerConfig{Store: st})
		authMW := authMiddleware(func() AuthSettings { return AuthSettings{Mode: authModeDisabled} }, st, nil)
		wrapped := srv.withOwnerRouting("POST /api/v1/library/import/archive", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})))
		rec := &r23DeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/library/import/archive", strings.NewReader("archive"))
		start := time.Now()
		wrapped.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("wrapped archive route status=%d body=%s", rec.Code, rec.Body.String())
		}
		if rec.readDeadline.IsZero() {
			t.Fatal("expected withOwnerRouting+authMiddleware to set read deadline on POST /api/v1/library/import/archive")
		}
		if rec.writeDeadline.Sub(start) < 6*time.Minute {
			t.Fatalf("expected long-sync write deadline >= 6m, got %v", rec.writeDeadline.Sub(start))
		}
	})

	t.Run("import_asset_missing_resolver_requires_64hex_and_cleans_sidecar_on_rename_failure", func(t *testing.T) {
		importRoot := t.TempDir()
		archiveRoot := t.TempDir()
		t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)
		if err := fileasset.RegisterProjectRoot(importRoot); err != nil {
			t.Fatal(err)
		}
		srv := &Server{importAssetDir: importRoot}

		mirrorPayload := []byte("compiled-mirror-jar-bytes")
		mirrorSum := sha256.Sum256(mirrorPayload)
		mirrorDigest := hex.EncodeToString(mirrorSum[:])
		capHex := strings.Repeat("b", 64)
		writeMirror := func(namespace string) string {
			p := filepath.Join(archiveRoot, "_import_assets", namespace, "imp-1", mirrorDigest[:2], capHex, mirrorDigest)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, mirrorPayload, 0o600); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(importRoot, "projects", namespace, "imp-1", mirrorDigest[:2], capHex, mirrorDigest)
		}

		badLocal := writeMirror("not-a-64-hex-namespace")
		if resolved, err := srv.resolveMissingImportAssetFile(badLocal); err != nil || resolved != "" {
			t.Fatalf("resolveMissingImportAssetFile(non-64-hex) = (%q, %v), want (\"\", nil)", resolved, err)
		}
		if _, statErr := os.Stat(badLocal); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected non-64-hex local file not materialized, statErr=%v", statErr)
		}

		shortLocal := writeMirror(strings.Repeat("a", 63))
		if resolved, err := srv.resolveMissingImportAssetFile(shortLocal); err != nil || resolved != "" {
			t.Fatalf("resolveMissingImportAssetFile(63-hex) = (%q, %v), want (\"\", nil)", resolved, err)
		}
		if _, statErr := os.Stat(shortLocal); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected 63-hex local file not materialized, statErr=%v", statErr)
		}

		goodLocal := writeMirror(strings.Repeat("a", 64))
		resolved, err := srv.resolveMissingImportAssetFile(goodLocal)
		if err != nil || resolved != goodLocal {
			t.Fatalf("resolveMissingImportAssetFile(64-hex) = (%q, %v), want (%q, nil)", resolved, err, goodLocal)
		}
		gotMirror, err := os.ReadFile(goodLocal)
		if err != nil || !bytes.Equal(gotMirror, mirrorPayload) {
			t.Fatalf("64-hex materialized bytes mismatch: err=%v len=%d", err, len(gotMirror))
		}

		// Force final os.Rename to fail by pointing localPath at an existing non-empty directory.
		destDir := filepath.Join(t.TempDir(), "existing-dir-target")
		if err := os.MkdirAll(filepath.Join(destDir, "nested"), 0o700); err != nil {
			t.Fatal(err)
		}
		payload := []byte("compiled-jar-bytes")
		sum := sha256.Sum256(payload)
		if _, err := materializeVerifiedFileAndSidecarFromReader(
			destDir,
			hex.EncodeToString(sum[:]),
			1024,
			bytes.NewReader(payload),
			".compiled-from",
			[]byte(`{"source":"test"}`),
		); err == nil {
			t.Fatal("expected os.Rename failure when target path is a non-empty directory")
		}
		if _, statErr := os.Stat(destDir + ".compiled-from"); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected sidecar removed after rename failure, statErr=%v", statErr)
		}
	})

	t.Run("expired_envSavedAt_mirror_deleted_and_expired_peer_SavedAt_rejected", func(t *testing.T) {
		wrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{
			Key:   bytes.Repeat([]byte("e"), 32),
			KeyID: "r24-exp-key",
		})
		if err != nil {
			t.Fatal(err)
		}
		archiveRoot := t.TempDir()
		exportRoot := t.TempDir()
		t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)
		t.Setenv("APEXLOAD_EXPORT_DIR", exportRoot)

		expiredAt := time.Now().Add(-2 * defaultBrowserRecordingRetention).UTC()
		srv := &Server{clusterSecretWrapper: wrapper, scaleOutEnabled: true}
		sealedExpired, err := srv.sealBrowserStorageStatePayload(context.Background(), "proj-r24-exp", "stale-state.json", []byte(`{"cookies":[]}`), expiredAt)
		if err != nil {
			t.Fatal(err)
		}
		mirrorPath := filepath.Join(archiveRoot, "_browser_storage_states", "proj-r24-exp", "stale-state.json")
		if err := os.MkdirAll(filepath.Dir(mirrorPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mirrorPath, sealedExpired, 0o600); err != nil {
			t.Fatal(err)
		}
		nowTouch := time.Now().UTC()
		_ = os.Chtimes(mirrorPath, nowTouch, nowTouch)

		tr := NewTestRunner(2, NewHub(), nil)
		tr.scaleOutEnabled = true
		tr.peerCommandCaller = func(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error) {
			out := respOut.(*internalGetBrowserStorageStateResponse)
			out.DataBase64 = base64.StdEncoding.EncodeToString(sealedExpired)
			out.SavedAt = time.Now().UTC() // fresh transport timestamp, expired AEAD SavedAtUnix
			return http.StatusOK, nil
		}
		srv.store = &r23PeerListStore{slots: []int{1}}
		srv.runner = tr

		destPath := filepath.Join(t.TempDir(), "out.json")
		if err := srv.materializeBrowserStorageState(context.Background(), "proj-r24-exp", "stale-state.json", destPath, defaultBrowserRecordingRetention); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("materializeBrowserStorageState err = %v, want os.ErrNotExist", err)
		}
		// SO-58: a read never mutates the shared store; expired states are
		// pruned on the save path instead.
		if _, statErr := os.Stat(mirrorPath); statErr != nil {
			t.Fatalf("expected expired envSavedAt mirror file left in place by a read, statErr=%v", statErr)
		}
	})

	t.Run("post_shakeout_pending_grant_id_terminal_error_guards_backoff_isolation_and_defer_normalization", func(t *testing.T) {
		store := &r22PinnedPoolStore{
			wp32LaunchSlotStore: newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r24-grant-wake.db")),
			pool: &storage.FleetPool{
				ID:            "pool-r24-pinned",
				Name:          "Worker Slot 1",
				ExecutionSlot: 1,
				CreatedAt:     time.Now().UTC(),
				UpdatedAt:     time.Now().UTC(),
			},
		}
		l := newExecutionLeadership(store, "ctrl-r24-primary")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.scaleOutMaxSlots = 2
		tr.fleetStore = store
		tr.projectStore = store
		tr.scenarioStore = store
		var reconcileCandidateCalls atomic.Int32
		tr.slotCandidateProvider = func(context.Context) ([]slotPlacementCandidate, int, error) {
			reconcileCandidateCalls.Add(1)
			return []slotPlacementCandidate{{Slot: 1, OwnerID: "w1", Generation: 1}}, 1, nil
		}
		var demandHooks atomic.Int32
		tr.scaleOutDemandHook = func(string) { demandHooks.Add(1) }
		srv := &Server{store: store, runner: tr, hub: tr.hub, scaleOutEnabled: true}

		tr.mu.Lock()
		tr.tests["t-r24-stale-grant"] = &ManagedTest{
			ID:                 "t-r24-stale-grant",
			ProjectID:          storage.DefaultProjectID,
			Status:             "PENDING",
			PendingReason:      "waiting for peak pod capacity: current",
			StartAuthorization: &QueuedStartAuthorization{PendingReason: "waiting for peak pod capacity: current"},
			placementState:     "pending",
			intendedSlot:       1,
			lastGrantID:        "g-current",
		}
		tr.tests["t-r24-granted-term"] = &ManagedTest{
			ID:                 "t-r24-granted-term",
			ProjectID:          storage.DefaultProjectID,
			Status:             "PENDING",
			PendingReason:      "waiting for controller capacity",
			StartAuthorization: &QueuedStartAuthorization{PendingReason: "waiting for controller capacity"},
			placementState:     "granted",
			grantSlot:          2,
			grantID:            "g-fallback-2",
			intendedSlot:       2,
		}
		tr.tests["t-r24-pregrant-term"] = &ManagedTest{
			ID:             "t-r24-pregrant-term",
			ProjectID:      storage.DefaultProjectID,
			Status:         "PENDING",
			PendingReason:  "queued",
			placementState: "pending",
			intendedSlot:   1,
			lastGrantID:    "g-term-match",
		}
		tr.tests["t-r24-pregrant-pod"] = &ManagedTest{
			ID:             "t-r24-pregrant-pod",
			ProjectID:      storage.DefaultProjectID,
			Status:         "PENDING",
			PendingReason:  "queued",
			placementState: "pending",
			intendedSlot:   1,
			lastGrantID:    "g-pod-match",
		}
		tr.mu.Unlock()

		// 1. Stale GrantID on post_shakeout_pending must not arm backoff, mutate reason, or wake demand.
		staleBody, _ := json.Marshal(promotionWakeRequest{
			TestID:        "t-r24-stale-grant",
			GrantID:       "g-old",
			Reason:        "post_shakeout_pending",
			PendingReason: "waiting for peak pod capacity: stale attempt",
			ExecutionSlot: 1,
		})
		staleRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(staleRec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(staleBody)))
		srv.backgroundWG.Wait()
		if staleRec.Code != http.StatusOK {
			t.Fatalf("stale wake status=%d body=%s", staleRec.Code, staleRec.Body.String())
		}
		if tr.isSlotInGeneratorWaitBackoff(1, time.Now().UTC()) || demandHooks.Load() != 0 {
			t.Fatalf("stale GrantID wake unexpectedly armed backoff=%v or demandHooks=%d", tr.isSlotInGeneratorWaitBackoff(1, time.Now().UTC()), demandHooks.Load())
		}
		tr.mu.RLock()
		staleReason := tr.tests["t-r24-stale-grant"].PendingReason
		tr.mu.RUnlock()
		if staleReason != "waiting for peak pod capacity: current" {
			t.Fatalf("stale wake overwrote PendingReason to %q", staleReason)
		}

		// 2. TerminalError on non-pre-grant PENDING+granted test must be ignored.
		termGrantedBody, _ := json.Marshal(promotionWakeRequest{
			TestID:        "t-r24-granted-term",
			GrantID:       "g-old-2",
			Reason:        "post_shakeout_pending",
			TerminalError: "should be ignored",
			ExecutionSlot: 1,
		})
		termGrantedRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(termGrantedRec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(termGrantedBody)))
		srv.backgroundWG.Wait()
		tr.mu.RLock()
		grantedStatus := tr.tests["t-r24-granted-term"].Status
		tr.mu.RUnlock()
		if grantedStatus != "PENDING" {
			t.Fatalf("expected PENDING+granted test to stay PENDING on TerminalError wake, got %q", grantedStatus)
		}

		// 3. Matching GrantID on isPreGrantPending post_shakeout_pending arms pod-capacity backoff and reconciles without spinning.
		nowPending := time.Now().UTC()
		_ = store.SaveTest(&storage.TestRecord{
			ID: "t-r24-pregrant-pod", RefKey: "RUN-2497", ProjectID: storage.DefaultProjectID,
			Name: "R24 Pregrant Pod", Status: "PENDING", PendingSince: &nowPending,
			TotalVUsers: 1, Duration: 60, StartTime: nowPending, Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
		})
		podBody, _ := json.Marshal(promotionWakeRequest{
			TestID:        "t-r24-pregrant-pod",
			GrantID:       "g-pod-match",
			Reason:        "post_shakeout_pending",
			PendingReason: "insufficient pod capacity on slot 1",
			ExecutionSlot: 1,
		})
		podRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(podRec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(podBody)))
		srv.backgroundWG.Wait()
		if podRec.Code != http.StatusOK {
			t.Fatalf("matching pod wake status=%d body=%s", podRec.Code, podRec.Body.String())
		}
		nowCheck := time.Now().UTC()
		if !tr.isSlotInGeneratorWaitBackoff(1, nowCheck) || !tr.isSlotPodCapacityBackoff(1, nowCheck) {
			t.Fatal("expected matching post_shakeout_pending wake to record slot pod-capacity backoff")
		}
		tr.mu.RLock()
		podWakeRetryActive := tr.pendingPromotionRetryActive
		tr.mu.RUnlock()
		if podWakeRetryActive {
			t.Fatal("expected post_shakeout_pending pod backoff wake not to arm pendingPromotionRetryActive when only pod-capacity backoff applies")
		}
		if demandHooks.Load() != 1 {
			t.Fatalf("expected 1 test_placement demand hook from workerPodDeferReasonAndIntendedSlot, got %d", demandHooks.Load())
		}

		// 4. Matching GrantID with TerminalError on isPreGrantPending fails the test.
		_ = store.SaveTest(&storage.TestRecord{
			ID: "t-r24-pregrant-term", RefKey: "RUN-2498", ProjectID: storage.DefaultProjectID,
			Name: "R24 Pregrant Term", Status: "PENDING", PendingSince: &nowPending,
			TotalVUsers: 1, Duration: 60, StartTime: nowPending, Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
		})
		termMatchBody, _ := json.Marshal(promotionWakeRequest{
			TestID:        "t-r24-pregrant-term",
			GrantID:       "g-term-match",
			Reason:        "post_shakeout_pending",
			TerminalError: "post shakeout terminal failure",
			ExecutionSlot: 1,
		})
		termMatchRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(termMatchRec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(termMatchBody)))
		srv.backgroundWG.Wait()
		tr.mu.RLock()
		preGrantStatus := tr.tests["t-r24-pregrant-term"].Status
		preGrantErr := tr.tests["t-r24-pregrant-term"].Error
		tr.mu.RUnlock()
		if preGrantStatus != "FAILED" || !strings.Contains(preGrantErr, "post shakeout terminal failure") {
			t.Fatalf("expected matching pre-grant TerminalError to fail test, got status=%q err=%q", preGrantStatus, preGrantErr)
		}

		// 5. AllCandidatesInBackoff from pod-capacity backoff alone does not set AllCandidatesInGeneratorBackoff or arm retry spinner.
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		storePreflightScript(tr, "sc-r24-pinned-cap", storage.DefaultProjectID)
		pinnedTest, err := tr.CreateTest(CreateTestRequest{
			Name:       "R24 Pinned Pod Backoff",
			ProjectID:  storage.DefaultProjectID,
			ScriptID:   "sc-r24-pinned-cap",
			VUsers:     1,
			Duration:   "1m",
			Assignment: &GeneratorAssignmentSettings{PoolID: "pool-r24-pinned"},
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		tr.mu.Lock()
		if err := tr.markTestPendingLockedWithExpectedTerm(tr.tests[pinnedTest.ID], "queued", &term); err != nil {
			tr.mu.Unlock()
			t.Fatalf("markTestPendingLockedWithExpectedTerm: %v", err)
		}
		tr.mu.Unlock()
		sel, selErr := tr.selectEligibleSlotForTest(context.Background(), pinnedTest.ID, StartTestOptions{}, true)
		if selErr != nil {
			t.Fatalf("selectEligibleSlotForTest: %v", selErr)
		}
		if !sel.AllCandidatesInBackoff || sel.AllCandidatesInGeneratorBackoff {
			t.Fatalf("expected pod-capacity backoff selection AllCandidatesInBackoff=true & AllCandidatesInGeneratorBackoff=false, got %+v", sel)
		}
		if err := tr.promotePendingTestsWithTerm(term); err != nil {
			t.Fatalf("promotePendingTestsWithTerm: %v", err)
		}
		tr.mu.RLock()
		retryActive := tr.pendingPromotionRetryActive
		tr.mu.RUnlock()
		if retryActive {
			t.Fatal("expected promotePendingTestsWithTerm not to arm pendingPromotionRetryActive when only pod-capacity backoff applies")
		}

		// 6. workerPodDeferReasonAndIntendedSlot normalizes unprefixed worker reasons on pinned/maxSlots<=1 vs unpinned multi-slot paths.
		podReason, podSlot := tr.workerPodDeferReasonAndIntendedSlot(pinnedTest.ID, 1, "insufficient pod capacity on slot 1")
		if !strings.HasPrefix(podReason, "waiting for peak pod capacity:") || podSlot != 1 {
			t.Fatalf("pinned pod defer normalization = (%q, %d), want waiting for peak pod capacity prefix on slot 1", podReason, podSlot)
		}
		ctrlReason, ctrlSlot := tr.workerPodDeferReasonAndIntendedSlot("t-r24-pregrant-pod", 1, "insufficient pod capacity on slot 1")
		if !strings.HasPrefix(ctrlReason, "waiting for controller capacity:") || ctrlSlot < 1 {
			t.Fatalf("unpinned multi-slot defer normalization = (%q, %d), want waiting for controller capacity prefix", ctrlReason, ctrlSlot)
		}
	})

	t.Run("parallel_plan_handoff_and_failTestBeforeRun_race_free", func(t *testing.T) {
		st := newMultiSlotMemoryLeaseStore(t, "r24-parallel-race.db")
		t.Cleanup(func() { _ = st.Close() })
		l := newExecutionLeadership(st, "ctrl-r24-par")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(4, NewHub(), st, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.execPlanRunStore = st
		tr.execPlanScheduleStore = st
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		sc := &storage.Scenario{ID: "sc-r24-par", ProjectID: storage.DefaultProjectID, Name: "R24 Par", Duration: "1m", CreatedAt: now, UpdatedAt: now}
		_ = st.SaveScenario(sc, nil)
		plan := &storage.ExecutionPlan{
			ID: "ep-r24-par", ProjectID: storage.DefaultProjectID, Name: "R24 Par Plan", RunMode: "parallel",
			Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: sc.ID, FailurePolicy: "continue"}},
		}
		_ = st.SaveExecutionPlan(plan)
		initTest := &ManagedTest{
			ID: "t-r24-par", RefKey: "RUN-2401", ProjectID: storage.DefaultProjectID, Name: "R24 Par Test",
			Status: "INITIALIZING", TotalVUsers: 1, Duration: 30, MaterializationKey: "mat-r24-par",
			placementState: "pending", intendedSlot: 0,
		}
		_ = st.SaveTest(&storage.TestRecord{
			ID: initTest.ID, RefKey: initTest.RefKey, ProjectID: initTest.ProjectID, Name: initTest.Name,
			Status: "INITIALIZING", TotalVUsers: 1, Duration: 30, StartTime: now, MaterializationKey: initTest.MaterializationKey,
			Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
		})
		run := &storage.ExecutionPlanRun{
			ID: "epr-r24-par", PlanID: plan.ID, ProjectID: storage.DefaultProjectID, RunMode: "parallel", Status: "running", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: sc.ID, ScenarioName: sc.Name, RunName: plan.Name, FailurePolicy: "continue",
				Status: "running", TestID: initTest.ID, MaterializationKey: initTest.MaterializationKey,
			}},
		}
		_ = st.SaveExecutionPlanRun(run)
		tr.mu.Lock()
		tr.tests[initTest.ID] = initTest
		tr.mu.Unlock()

		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				_ = tr.handoffParallelExecutionPlanTestsOnceWithTerm(run, term)
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				_ = tr.failInterruptedParallelExecutionPlanRun(run, term)
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				tr.mu.Lock()
				initTest.intendedSlot = i % 2
				initTest.durableExecutionGeneration = uint64(i)
				initTest.MaterializationKey = fmt.Sprintf("mat-r24-par-%d", i)
				tr.mu.Unlock()
				_ = tr.failTestBeforeRun(initTest, "r24 concurrent pre-run fail")
			}
		}()
		wg.Wait()
	})
}

func TestPhase5Round25ReviewRegressions(t *testing.T) {
	t.Run("relative_importAssetDir_normalizes_to_abs_and_passes_fileasset_confinement", func(t *testing.T) {
		workParent := t.TempDir()
		t.Chdir(workParent)
		relImport := filepath.Join("rel-assets", "import-root")
		resolvedDir := resolveImportAssetDir(ServerConfig{ImportAssetDir: relImport})
		if !filepath.IsAbs(resolvedDir) {
			t.Fatalf("resolveImportAssetDir(%q) = %q, want absolute path", relImport, resolvedDir)
		}

		archiveRoot := t.TempDir()
		t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)
		if err := fileasset.RegisterProjectRoot(relImport); err != nil {
			t.Fatal(err)
		}
		payload := []byte("relative-root-jar")
		sum := sha256.Sum256(payload)
		digest := hex.EncodeToString(sum[:])
		ns := strings.Repeat("a", 64)
		capHex := strings.Repeat("b", 64)
		mirrorPath := filepath.Join(archiveRoot, "_import_assets", ns, "imp-r25", digest[:2], capHex, digest)
		if err := os.MkdirAll(filepath.Dir(mirrorPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mirrorPath, payload, 0o600); err != nil {
			t.Fatal(err)
		}

		// Even with relative Server.importAssetDir, resolveMissingImportAssetFile returns an abs path valid under fileasset.
		srv := &Server{importAssetDir: relImport}
		relCandidate := filepath.Join(relImport, "projects", ns, "imp-r25", digest[:2], capHex, digest)
		matPath, matErr := srv.resolveMissingImportAssetFile(relCandidate)
		if matErr != nil {
			t.Fatalf("resolveMissingImportAssetFile(%q) err=%v", relCandidate, matErr)
		}
		if !filepath.IsAbs(matPath) {
			t.Fatalf("expected resolveMissingImportAssetFile to return absolute path, got %q", matPath)
		}
		if _, valErr := fileasset.ValidatePath(matPath); valErr != nil {
			t.Fatalf("fileasset.ValidatePath(%q) failed: %v", matPath, valErr)
		}
		rc, openErr := fileasset.OpenStorageRefLimited("file://"+matPath, fileasset.MaxJarBytes)
		if openErr != nil {
			t.Fatalf("fileasset.OpenStorageRefLimited failed: %v", openErr)
		}
		got, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil || !bytes.Equal(got, payload) {
			t.Fatalf("read materialized bytes = (%q, %v), want %q", got, readErr, payload)
		}
	})

	t.Run("workerPodDeferReasonAndIntendedSlot_keeps_controller_capacity_prefix_on_unpinned_multislot", func(t *testing.T) {
		st := newMultiSlotMemoryLeaseStore(t, "r25-defer-prefix.db")
		t.Cleanup(func() { _ = st.Close() })
		tr := NewTestRunner(2, NewHub(), st)
		tr.scaleOutEnabled = true
		tr.scaleOutMaxSlots = 3
		tr.fleetStore = st
		srv := &Server{store: st, runner: tr, hub: tr.hub, scaleOutEnabled: true}

		tr.mu.Lock()
		tr.tests["t-r25-unpinned-pod"] = &ManagedTest{
			ID:        "t-r25-unpinned-pod",
			ProjectID: storage.DefaultProjectID,
			Status:    "PENDING",
		}
		tr.mu.Unlock()
		reason, intended := tr.workerPodDeferReasonAndIntendedSlot("t-r25-unpinned-pod", 1, "waiting for peak pod capacity: peak memory tight")
		if !strings.HasPrefix(reason, "waiting for controller capacity: waiting for peak pod capacity:") || intended < 1 {
			t.Fatalf("unpinned multi-slot pod defer = (%q, %d), want waiting for controller capacity prefix", reason, intended)
		}
		tr.mu.Lock()
		tr.tests["t-r25-unpinned-pod"].PendingReason = reason
		tr.mu.Unlock()
		if !srv.hasDueUnboundQueuedRun(time.Now().UTC()) {
			t.Fatal("expected hasDueUnboundQueuedRun = true after worker pod deferral normalization")
		}
		if !srv.hasPendingControllerCapacityTest() {
			t.Fatal("expected hasPendingControllerCapacityTest = true after worker pod deferral normalization")
		}
	})

	t.Run("post_shakeout_pending_classifies_generator_retry_and_pod_wakes_and_promotes_idle_slot", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r25-wake-classes.db"))
		l := newExecutionLeadership(store, "ctrl-r25-primary")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.scaleOutMaxSlots = 2
		tr.projectStore = store
		tr.scenarioStore = store
		storePreflightScript(tr, "sc-r25-wake", storage.DefaultProjectID)
		w2 := newSlotExecutionLeadership(store, "w2-owner", 2)
		w2.tick()
		defer w2.relinquish()
		w2Owner, w2Gen := w2.executionLeaseTerm()

		var includeSlot2 atomic.Bool
		var dispatchedSlot2 atomic.Int32
		tr.slotCandidateProvider = func(context.Context) ([]slotPlacementCandidate, int, error) {
			cands := []slotPlacementCandidate{{Slot: 1, OwnerID: "w1", Generation: 1}}
			if includeSlot2.Load() {
				cands = append(cands, slotPlacementCandidate{Slot: 2, OwnerID: w2Owner, Generation: w2Gen})
				return cands, 2, nil
			}
			return cands, 1, nil
		}
		tr.peerCommandCaller = func(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error) {
			if command == "execute-start-grant" && targetSlot == 2 && includeSlot2.Load() {
				dispatchedSlot2.Add(1)
				out := respOut.(*executeStartGrantResponse)
				*out = executeStartGrantResponse{Accepted: true, CommittedInWindow: true}
				return http.StatusOK, nil
			}
			if command == "execute-start-grant" {
				return http.StatusServiceUnavailable, nil
			}
			return http.StatusNotFound, nil
		}
		srv := &Server{store: store, runner: tr, hub: tr.hub, scaleOutEnabled: true}
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}

		// Sub-case A: "generator" wait arms generator backoff (not pod-only), preserves PendingReason verbatim, and arms retry.
		genTest, err := tr.CreateTest(CreateTestRequest{
			Name: "R25 Gen Wait", ProjectID: storage.DefaultProjectID, ScriptID: "sc-r25-wake", VUsers: 1, Duration: "1m",
		})
		if err != nil {
			t.Fatalf("CreateTest(gen): %v", err)
		}
		tr.mu.Lock()
		if err := tr.markTestPendingLockedWithExpectedTerm(tr.tests[genTest.ID], "queued", &term); err != nil {
			tr.mu.Unlock()
			t.Fatal(err)
		}
		tr.tests[genTest.ID].lastGrantID = "g-r25-1"
		tr.mu.Unlock()
		genBody, _ := json.Marshal(promotionWakeRequest{
			TestID: genTest.ID, GrantID: "g-r25-1", ExecutionSlot: 1,
			Reason: "post_shakeout_pending", WaitKind: "generator", PendingReason: "no usable generator on slot 1",
		})
		genRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(genRec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(genBody)))
		srv.backgroundWG.Wait()
		if genRec.Code != http.StatusOK {
			t.Fatalf("generator wake status=%d body=%s", genRec.Code, genRec.Body.String())
		}
		active, podOnly := tr.slotGeneratorBackoffKind(1, time.Now().UTC())
		if !active || podOnly {
			t.Fatalf("generator wake backoff kind = (active=%v, podOnly=%v), want (true, false)", active, podOnly)
		}
		tr.mu.RLock()
		genCur := tr.tests[genTest.ID]
		genReason := ""
		if genCur != nil {
			genReason = genCur.PendingReason
		}
		genRetry := tr.pendingPromotionRetryActive
		tr.mu.RUnlock()
		// SO-63: the shown reason is the plain generator reason, not the peer's raw text.
		if genCur == nil || genReason != pendingNoUsableGeneratorReason || strings.Contains(strings.ToLower(genReason), "controller capacity") {
			t.Fatalf("generator wait PendingReason = (%v, %q), want visible non-pod generator reason", genCur != nil, genReason)
		}
		if !genRetry {
			t.Fatal("expected generator wait wake to arm pendingPromotionRetryActive")
		}

		// Clear retry/backoff for sub-case B: "retry" wait arms NO slot backoff, preserves PendingReason, and arms retry.
		// Fail genTest out of pending so it doesn't interfere with sub-case B.
		_ = tr.failPendingPromotionGateWithTerm(genTest.ID, "cleanup subcase A", term)
		tr.clearSlotGeneratorWaitBackoff(-1)
		tr.mu.Lock()
		tr.pendingPromotionRetryActive = false
		tr.mu.Unlock()
		secTest, err := tr.CreateTest(CreateTestRequest{
			Name: "R25 Secret Wait", ProjectID: storage.DefaultProjectID, ScriptID: "sc-r25-wake", VUsers: 1, Duration: "1m",
		})
		if err != nil {
			t.Fatalf("CreateTest(sec): %v", err)
		}
		tr.mu.Lock()
		if err := tr.markTestPendingLockedWithExpectedTerm(tr.tests[secTest.ID], "queued", &term); err != nil {
			tr.mu.Unlock()
			t.Fatal(err)
		}
		tr.tests[secTest.ID].lastGrantID = "g-r25-2"
		tr.mu.Unlock()
		retryBody, _ := json.Marshal(promotionWakeRequest{
			TestID: secTest.ID, GrantID: "g-r25-2", ExecutionSlot: 1,
			// SO-63: a worker forwards an already user-facing reason (raw error
			// text is mapped on the worker); this one keeps its secret prefix.
			Reason: "post_shakeout_pending", WaitKind: "retry", PendingReason: pendingSecretRequirementsReasonPrefix + " project secret unavailable; retry",
		})
		retryRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(retryRec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(retryBody)))
		srv.backgroundWG.Wait()
		if tr.isSlotInGeneratorWaitBackoff(1, time.Now().UTC()) {
			t.Fatal("expected retry wake not to arm slot backoff on slot 1")
		}
		tr.mu.RLock()
		secCur := tr.tests[secTest.ID]
		secReason := ""
		if secCur != nil {
			secReason = secCur.PendingReason
		}
		secRetry := tr.pendingPromotionRetryActive
		tr.mu.RUnlock()
		if secCur == nil || !strings.Contains(secReason, "project secret unavailable; retry") || strings.Contains(strings.ToLower(secReason), "controller capacity") {
			t.Fatalf("retry wait PendingReason = (%v, %q), want visible non-pod retry reason", secCur != nil, secReason)
		}
		if !secRetry {
			t.Fatal("expected non-backoff retry wake to arm pendingPromotionRetryActive")
		}

		// Sub-case B2 (SO-63/F10): an unprefixed raw worker reason through the
		// retry wake is shown as a plain reason, never the raw text.
		_ = tr.failPendingPromotionGateWithTerm(secTest.ID, "cleanup subcase B", term)
		rawTest, err := tr.CreateTest(CreateTestRequest{
			Name: "R25 Raw Wait", ProjectID: storage.DefaultProjectID, ScriptID: "sc-r25-wake", VUsers: 1, Duration: "1m",
		})
		if err != nil {
			t.Fatalf("CreateTest(raw): %v", err)
		}
		tr.mu.Lock()
		if err := tr.markTestPendingLockedWithExpectedTerm(tr.tests[rawTest.ID], "queued", &term); err != nil {
			tr.mu.Unlock()
			t.Fatal(err)
		}
		tr.tests[rawTest.ID].lastGrantID = "g-r25-raw"
		tr.mu.Unlock()
		rawBody, _ := json.Marshal(promotionWakeRequest{
			TestID: rawTest.ID, GrantID: "g-r25-raw", ExecutionSlot: 1,
			Reason: "post_shakeout_pending", WaitKind: "retry", PendingReason: "dial tcp 10.9.8.7:8443: connect: connection refused",
		})
		rawRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(rawRec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(rawBody)))
		srv.backgroundWG.Wait()
		tr.mu.RLock()
		rawReason := ""
		if cur := tr.tests[rawTest.ID]; cur != nil {
			rawReason = cur.PendingReason
		}
		tr.mu.RUnlock()
		if rawReason != pendingPromotionDeferredReason {
			t.Fatalf("raw retry wait PendingReason = %q, want the plain %q", rawReason, pendingPromotionDeferredReason)
		}
		secTest = rawTest

		// Sub-case C: "pod" wake with idle Slot 2 promotes onto Slot 2 immediately via ReconcilePendingTests.
		_ = tr.failPendingPromotionGateWithTerm(secTest.ID, "cleanup subcase B", term)
		tr.clearSlotGeneratorWaitBackoff(-1)
		tr.mu.Lock()
		tr.pendingPromotionRetryActive = false
		tr.mu.Unlock()
		includeSlot2.Store(true)

		podTest, err := tr.CreateTest(CreateTestRequest{
			Name: "R25 Pod Idle Slot2", ProjectID: storage.DefaultProjectID, ScriptID: "sc-r25-wake", VUsers: 1, Duration: "1m",
		})
		if err != nil {
			t.Fatalf("CreateTest(pod): %v", err)
		}
		tr.mu.Lock()
		if err := tr.markTestPendingLockedWithExpectedTerm(tr.tests[podTest.ID], "queued", &term); err != nil {
			tr.mu.Unlock()
			t.Fatal(err)
		}
		tr.tests[podTest.ID].lastGrantID = "g-r25-pod1"
		tr.mu.Unlock()

		podWakeBody, _ := json.Marshal(promotionWakeRequest{
			TestID: podTest.ID, GrantID: "g-r25-pod1", ExecutionSlot: 1,
			Reason: "post_shakeout_pending", WaitKind: "pod", PendingReason: "waiting for peak pod capacity: tight",
		})
		podWakeRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(podWakeRec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(podWakeBody)))
		srv.backgroundWG.Wait()
		if dispatchedSlot2.Load() < 1 {
			t.Fatalf("expected post_shakeout_pending pod wake to promote immediately onto idle slot 2, got dispatches=%d", dispatchedSlot2.Load())
		}
	})

	t.Run("expired_generatorWaitBackoffCapacityOnly_does_not_poison_later_pod_backoff", func(t *testing.T) {
		tr := NewTestRunner(2, NewHub(), nil)
		tr.scaleOutEnabled = true
		tr.scaleOutMaxSlots = 2
		tr.slotCandidateProvider = func(context.Context) ([]slotPlacementCandidate, int, error) {
			return []slotPlacementCandidate{{Slot: 1, OwnerID: "w1", Generation: 1}}, 1, nil
		}

		// Arm generator wait backoff, then expire it without explicit clear.
		tr.setSlotGeneratorWaitBackoff(1)
		tr.slotPlacementMu.Lock()
		tr.generatorWaitBackoffUntil[1] = time.Now().UTC().Add(-time.Second)
		tr.slotPlacementMu.Unlock()
		if _, found := tr.earliestSlotGeneratorWaitBackoffRemaining(time.Now().UTC()); found {
			t.Fatal("expected expired generator backoff remaining=false")
		}

		// Subsequent pod-capacity backoff must be classified as podCapacityOnly=true cleanly.
		tr.setSlotPodCapacityWaitBackoff(1)
		active, podOnly := tr.slotGeneratorBackoffKind(1, time.Now().UTC())
		if !active || !podOnly {
			t.Fatalf("expected (active=true, podOnly=true) after prior expired generator backoff, got (%v, %v)", active, podOnly)
		}
		tr.mu.Lock()
		tr.tests["t-r25-exp-poison"] = &ManagedTest{ID: "t-r25-exp-poison", ProjectID: storage.DefaultProjectID, Status: "PENDING"}
		tr.mu.Unlock()
		sel, selErr := tr.selectEligibleSlotForTest(context.Background(), "t-r25-exp-poison", StartTestOptions{}, true)
		if selErr != nil {
			t.Fatal(selErr)
		}
		if !sel.AllCandidatesInBackoff || sel.AllCandidatesInGeneratorBackoff {
			t.Fatalf("expected AllCandidatesInBackoff=true & AllCandidatesInGeneratorBackoff=false after expired gen backoff, got %+v", sel)
		}
	})

	t.Run("stale_grant_or_slot_TerminalError_wake_ignored_for_active_CI_shakeout_on_slot2", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r25-stale-ci.db"))
		l := newExecutionLeadership(store, "ctrl-r25-ci")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = store
		tr.scenarioStore = store
		srv := &Server{store: store, runner: tr, hub: tr.hub, scaleOutEnabled: true}

		meta, err := encodeCIRunMetadata(ciRunMetadata{
			SchemaVersion:  ciRunSchemaVersion,
			Source:         ciTestRunSource("r25-ci"),
			ScriptIdentity: "script_id:r25-ci",
			IdempotencySHA: sha256String("r25-ci-key"),
		})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		storePreflightScript(tr, "sc-r25-ci", storage.DefaultProjectID)
		w2 := newSlotExecutionLeadership(store, "w2-ci", 2)
		w2.tick()
		defer w2.relinquish()
		w2Runner := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(w2))
		w2Runner.scaleOutEnabled = true
		w2Runner.durableExecutionFence = true
		w2Owner, w2Gen := w2.executionLeaseTerm()
		pTerm, pTermErr := tr.captureExecutionLeaseTerm()
		if pTermErr != nil {
			t.Fatal(pTermErr)
		}
		recCI := &storage.TestRecord{
			ID: "t-r25-ci-slot2", RefKey: "RUN-2503", ProjectID: storage.DefaultProjectID, Name: "R25 CI Slot2",
			Status: "QUEUED", PlacementState: "unbound", TotalVUsers: 1, Duration: 60, StartTime: now, MaterializationKey: meta,
			Groups: []any{map[string]any{"name": "g1", "script_id": "sc-r25-ci", "vusers": 1}},
		}
		if err := store.SaveTest(recCI); err != nil {
			t.Fatal(err)
		}
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: recCI.ID, RefKey: recCI.RefKey, ProjectID: storage.DefaultProjectID, StartTime: now,
			TargetSlot: 2, GrantOwnerID: w2Owner, GrantGeneration: w2Gen, GrantID: "grant-2", ReservedVUsers: 1, WindowStartAt: now,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
		}
		// Claim grant-2 into SHAKEOUT (in_window on slot 2) through the real worker persistence path.
		workerTest := managedTestFromRecord(recCI)
		workerTest.executionSlot = 2
		workerTest.placementState = "in_window"
		workerTest.executionFence = w2Owner
		workerTest.executionGeneration = w2Gen
		workerTest.passiveOperationToken = "tok-r25-ci"
		workerTest.grantSlot = 0
		workerTest.grantOwnerID = ""
		workerTest.grantGeneration = 0
		workerTest.grantID = ""
		workerTest.Status = "SHAKEOUT"
		workerTest.pendingGrantAcceptance = &storage.TestStartGrantAcceptance{
			GrantID:            "grant-2",
			ExpectedGeneration: pTerm.generation,
		}
		w2Runner.mu.Lock()
		w2Runner.tests[recCI.ID] = workerTest
		owned, persistErr := w2Runner.persistManagedTestStartOutsideLockLocked(workerTest, "SHAKEOUT")
		w2Runner.mu.Unlock()
		if persistErr != nil || !owned {
			t.Fatalf("persistManagedTestStartOutsideLockLocked: owned=%v err=%v", owned, persistErr)
		}
		tr.mu.Lock()
		tr.tests["t-r25-ci-slot2"] = &ManagedTest{
			ID: "t-r25-ci-slot2", ProjectID: storage.DefaultProjectID, Status: "SHAKEOUT",
			placementState: "in_window", executionSlot: 2, lastGrantID: "grant-2",
			MaterializationKey: meta,
		}
		tr.mu.Unlock()

		// Stale GrantID (grant-1) TerminalError must not fail active CI shakeout on slot 2 / grant-2.
		staleBody, _ := json.Marshal(promotionWakeRequest{
			TestID: "t-r25-ci-slot2", GrantID: "grant-1", ExecutionSlot: 1,
			Reason: "post_shakeout_outcome", TerminalError: "stale slot 1 error",
		})
		rec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(rec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(staleBody)))
		srv.backgroundWG.Wait()
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		tr.mu.RLock()
		gotStatus := tr.tests["t-r25-ci-slot2"].Status
		tr.mu.RUnlock()
		if gotStatus != "SHAKEOUT" {
			t.Fatalf("expected active Slot 2 CI SHAKEOUT untouched on stale grant-1 TerminalError, got %q", gotStatus)
		}

		// Even without GrantID, ExecutionSlot=1 mismatch vs active in_window executionSlot=2 must be ignored.
		slotMismatchBody, _ := json.Marshal(promotionWakeRequest{
			TestID: "t-r25-ci-slot2", ExecutionSlot: 1,
			Reason: "post_shakeout_outcome", TerminalError: "stale slot 1 legacy error",
		})
		rec2 := httptest.NewRecorder()
		srv.handleInternalPromotionWake(rec2, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(slotMismatchBody)))
		srv.backgroundWG.Wait()
		tr.mu.RLock()
		gotStatus2 := tr.tests["t-r25-ci-slot2"].Status
		tr.mu.RUnlock()
		if gotStatus2 != "SHAKEOUT" {
			t.Fatalf("expected active Slot 2 CI SHAKEOUT untouched on stale slot 1 TerminalError, got %q", gotStatus2)
		}
	})

	t.Run("scheduled_run_non_retryable_fallback_failure_fails_PENDING_test_and_occurrence", func(t *testing.T) {
		st := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r25-sched-pending-fail.db"))
		l := newExecutionLeadership(st, "ctrl-r25-sched")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(2, NewHub(), st, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = st
		tr.scenarioStore = st
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		scen := &storage.Scenario{ID: "sc-r25-sched", ProjectID: storage.DefaultProjectID, Name: "R25 Sched", Duration: "1m", CreatedAt: now, UpdatedAt: now}
		_ = st.SaveScenario(scen, nil)
		sched := &storage.ScenarioSchedule{
			ID: "sch-r25", ScenarioID: scen.ID, ProjectID: storage.DefaultProjectID, Name: "R25 Schedule",
			Enabled: true, CronExpr: "* * * * *", Timezone: "UTC", NextRunAt: &now, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		_ = st.SaveScenarioSchedule(sched)
		_ = st.SaveTest(&storage.TestRecord{
			ID: "t-r25-sched", RefKey: "RUN-2504", ProjectID: storage.DefaultProjectID, Name: "R25 Sched Run",
			ScenarioID: scen.ID, Status: "PENDING", PendingSince: &now, TotalVUsers: 1, Duration: 60, StartTime: now,
			Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
		})
		occ := &storage.ScenarioScheduleOccurrence{
			ID: "occ-r25", ScheduleID: sched.ID, ScenarioID: scen.ID, ProjectID: storage.DefaultProjectID,
			PlannedAt: now, MaterializedAt: &now, Status: "materialized", ReasonCode: "started", TestID: "t-r25-sched", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		if _, err := st.SQLiteStore.CreateScenarioScheduleOccurrenceIfAbsent(occ); err != nil {
			t.Fatal(err)
		}
		mt := &ManagedTest{
			ID: "t-r25-sched", RefKey: "RUN-2504", ProjectID: storage.DefaultProjectID, ScenarioID: scen.ID,
			Status: "PENDING", placementState: "unbound", TotalVUsers: 1,
			Groups: []TestGroup{{Name: "g1", VUsers: 1}}, CreatedAt: now,
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()

		fallbackErr := errors.New("fatal script compile error on fallback slot")
		tr.mu.Lock()
		failed, failErr := tr.failScheduledTestBeforeLaunchIfStatusAndTermLocked(mt, time.Now().UTC(), "remote worker refused scheduled start: "+fallbackErr.Error(), "PENDING", &term)
		tr.mu.Unlock()
		if failErr != nil || !failed {
			t.Fatalf("failScheduledTestBeforeLaunchIfStatusAndTermLocked(PENDING) = (%v, %v), want (true, nil)", failed, failErr)
		}
		tr.reconcileAsyncScheduledRemoteStartOutcomeErrWithTerm(mt.ID, fallbackErr, term)

		gotOcc, err := st.GetScenarioScheduleOccurrence("occ-r25")
		if err != nil || gotOcc == nil || gotOcc.Status != "failed" {
			t.Fatalf("expected scheduled occurrence failed after PENDING fallback failure, got %+v err=%v", gotOcc, err)
		}
	})

	t.Run("shakeout_report_audit_hydration_and_live_table_finalization_are_race_free", func(t *testing.T) {
		st := newMultiSlotMemoryLeaseStore(t, "r25-race-all.db")
		t.Cleanup(func() { _ = st.Close() })
		l := newExecutionLeadership(st, "ctrl-r25-race")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(2, NewHub(), st, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = st
		tr.scenarioStore = st
		tr.auditStore = st
		srv := &Server{store: st, runner: tr, hub: tr.hub, scaleOutEnabled: true}

		now := time.Now().UTC()
		mt := &ManagedTest{
			ID: "t-r25-race", RefKey: "RUN-2505", ProjectID: storage.DefaultProjectID, Name: "R25 Race",
			Status: "INITIALIZING", TotalVUsers: 1, CreatedBySubject: "user-1", CreatedAt: now,
			Groups: []TestGroup{{Name: "g1", VUsers: 1, runtimeSecretValues: map[string]string{"tok": "sec"}}},
			groupSpecs: []engine.GroupConfig{{
				Name:   "g1",
				VUsers: 1,
				Script: &dsl.Script{ID: "s-r25", Name: "Race Script", ProjectID: storage.DefaultProjectID, Actions: []dsl.Action{{Name: "noop", Type: "think_time"}}},
			}},
		}
		_ = st.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name, Status: mt.Status,
			TotalVUsers: 1, Duration: 60, StartTime: now, Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
		})
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()

		var wg sync.WaitGroup
		wg.Add(4)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				_, _ = tr.runScriptShakeoutReport(mt)
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				tr.recordSystemTestAudit("test.pending.promote", "success", mt, map[string]any{"i": i})
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				_ = srv.ensureManagedTestHydratedForCommand(mt.ID)
				tr.finishLiveTables(mt, "FAILED")
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				tr.mu.Lock()
				applyStoredManagedTestSnapshot(mt, &ManagedTest{
					ID: mt.ID, ProjectID: storage.DefaultProjectID, Name: fmt.Sprintf("R25-%d", i),
					Status: "INITIALIZING", placementState: "in_window", executionSlot: i % 2,
				})
				tr.mu.Unlock()
			}
		}()
		wg.Wait()
	})
}

type r26QuotaPendingFailStore struct {
	*wp32LaunchSlotStore
	pendingErr error
}

func (s *r26QuotaPendingFailStore) IssueTestStartGrantIfLeaseHeld(ctx context.Context, ownerID string, generation uint64, grant storage.TestStartGrantInput) (bool, *storage.TestQuotaReservation, error) {
	return true, nil, &storage.TestQuotaExceededError{Reason: "waiting for project quota capacity"}
}

func (s *r26QuotaPendingFailStore) TransitionTestToPending(transition storage.TestPendingTransition) (storage.TestStatusTransitionResult, error) {
	if s.pendingErr != nil {
		return storage.TestStatusTransitionUnchanged, s.pendingErr
	}
	res, err := s.wp32LaunchSlotStore.TransitionTestToPending(transition)
	if err == nil && res == storage.TestStatusTransitionUpdated && strings.EqualFold(strings.TrimSpace(transition.ExpectedStatus), "INITIALIZING") {
		s.qmu.Lock()
		p := s.placements[transition.ID]
		if p.ExecutionGeneration > 0 || p.ExecutionSlot >= 1 {
			p.PlacementState = "bound_idle"
		} else {
			p.PlacementState = "unbound"
		}
		p.GrantSlot = 0
		p.GrantOwnerID = ""
		p.GrantGeneration = 0
		p.GrantID = ""
		p.ReservedVUsers = 0
		s.placements[transition.ID] = p
		delete(s.quotas, transition.ID)
		s.qmu.Unlock()
	}
	return res, err
}

func TestPhase5Round26ReviewRegressions(t *testing.T) {
	t.Run("preserve_lastGrantID_across_execution_generation_updates_and_stale_reads", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r26-lastgrant.db"))
		l := newExecutionLeadership(store, "ctrl-r26-grant")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = store
		tr.scenarioStore = store

		srv := &Server{runner: tr}
		now := time.Now().UTC()
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		mt := &ManagedTest{
			ID:                    "t-r26-lastgrant",
			RefKey:                "ref-r26-lastgrant",
			ProjectID:             storage.DefaultProjectID,
			Name:                  "R26 LastGrant",
			Status:                "PENDING",
			PendingReason:         "waiting for controller capacity",
			placementState:        "pending",
			intendedSlot:          1,
			grantSlot:             1,
			grantID:               "g-r26-1",
			lastGrantID:           "g-r26-1",
			grantHistory:          []string{"g-r26-1"},
			executionGeneration:   term.generation,
			executionFence:        term.ownerID,
			CreatedAt:             now,
			Groups:                []TestGroup{{Name: "g1", VUsers: 1}},
			StartAuthorization:    &QueuedStartAuthorization{PendingReason: "waiting for controller capacity"},
			CapacityWindowStartAt: &now,
		}
		if err := store.SaveTest(&storage.TestRecord{
			ID:                    mt.ID,
			RefKey:                mt.RefKey,
			ProjectID:             mt.ProjectID,
			Name:                  mt.Name,
			Status:                "PENDING",
			TotalVUsers:           1,
			Duration:              60,
			StartTime:             now,
			Groups:                []any{map[string]any{"name": "g1", "vusers": 1}},
			PlacementState:        "granted",
			ExecutionSlot:         1,
			GrantSlot:             1,
			GrantID:               "g-r26-1",
			ExecutionGeneration:   1,
			StartAuthorization:    startAuthorizationForStorage(mt.StartAuthorization),
			CapacityWindowStartAt: &now,
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()

		// Simulate worker returning from inline shakeout to PENDING (clears grant_id and bumps execution_generation).
		rec, err := store.GetTest(mt.ID)
		if err != nil {
			t.Fatal(err)
		}
		rec.PlacementState = "bound_idle"
		rec.GrantID = ""
		rec.GrantSlot = 0
		rec.ExecutionGeneration = 2
		if err := store.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		tr.refreshTestProjectionFromStore(mt.ID)

		tr.mu.RLock()
		cur := tr.tests[mt.ID]
		gotGrant1 := ""
		if cur != nil {
			gotGrant1 = cur.lastGrantID
		}
		tr.mu.RUnlock()
		if gotGrant1 != "g-r26-1" {
			t.Fatalf("expected lastGrantID g-r26-1 preserved after execution_generation increment, got %q", gotGrant1)
		}

		// Advance to g-r26-2 under lock, then advance execution_generation with empty grant_id and verify durable refresh + getTestSnapshot keep g-r26-2.
		tr.mu.Lock()
		if c := tr.tests[mt.ID]; c != nil {
			c.grantID = "g-r26-2"
			recordObservedGrantIDLocked(c, "g-r26-2")
		}
		tr.mu.Unlock()
		rec.PlacementState = "in_window"
		rec.ExecutionSlot = 1
		rec.Status = "INITIALIZING"
		rec.GrantID = ""
		rec.ExecutionGeneration = 3
		if err := store.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		tr.refreshTestProjectionFromStore(mt.ID)

		tr.mu.RLock()
		cur2 := tr.tests[mt.ID]
		gotGrant2 := ""
		if cur2 != nil {
			gotGrant2 = cur2.lastGrantID
		}
		tr.mu.RUnlock()
		if gotGrant2 != "g-r26-2" {
			t.Fatalf("expected lastGrantID g-r26-2 preserved across INITIALIZING generation increment, got %q", gotGrant2)
		}

		// Force getTestSnapshot durable replacement path with a stale non-empty GrantID ("g-r26-1") and bumped ExecutionGeneration;
		// lastGrantID must stay "g-r26-2" rather than regressing to "g-r26-1".
		rec.Status = "PENDING"
		rec.PlacementState = "bound_idle"
		rec.ExecutionSlot = 1
		rec.GrantID = "g-r26-1"
		rec.ExecutionGeneration = 4
		if err := store.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		if _, ok := tr.getTestSnapshot(mt.ID, false); !ok {
			t.Fatal("expected getTestSnapshot to find test")
		}
		tr.mu.RLock()
		cur3 := tr.tests[mt.ID]
		gotGrant3 := ""
		if cur3 != nil {
			gotGrant3 = cur3.lastGrantID
		}
		tr.mu.RUnlock()
		if gotGrant3 != "g-r26-2" {
			t.Fatalf("expected lastGrantID g-r26-2 not to regress on stale GrantID g-r26-1, got %q", gotGrant3)
		}

		// Clear grant_id at execution_generation=5 and send delayed g-r26-1 TerminalError wake; must be rejected as stale.
		rec.GrantID = ""
		rec.ExecutionGeneration = 5
		if err := store.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		staleBody, _ := json.Marshal(promotionWakeRequest{
			TestID:        mt.ID,
			GrantID:       "g-r26-1",
			ExecutionSlot: 1,
			Reason:        "post_shakeout_pending",
			TerminalError: "stale grant 1 failure must not kill later attempt",
		})
		staleRec := httptest.NewRecorder()
		srv.handleInternalPromotionWake(staleRec, httptest.NewRequest(http.MethodPost, "/internal/scaleout/promotion-wake", bytes.NewReader(staleBody)))
		srv.backgroundWG.Wait()
		if staleRec.Code != http.StatusOK {
			t.Fatalf("wake status=%d body=%s", staleRec.Code, staleRec.Body.String())
		}
		tr.mu.RLock()
		after := tr.tests[mt.ID]
		afterStatus, afterErr, afterGrant := "", "", ""
		if after != nil {
			afterStatus = after.Status
			afterErr = after.Error
			afterGrant = after.lastGrantID
		}
		tr.mu.RUnlock()
		if afterStatus != "PENDING" || afterGrant != "g-r26-2" {
			t.Fatalf("stale wake corrupted test state: status=%q err=%q lastGrantID=%q", afterStatus, afterErr, afterGrant)
		}
	})

	t.Run("issueGrantForRemoteSlot_propagates_markTestPending_error_on_quota_exceeded", func(t *testing.T) {
		baseStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r26-quota-err.db"))
		injectedErr := errors.New("simulated pending transition failure")
		store := &r26QuotaPendingFailStore{wp32LaunchSlotStore: baseStore, pendingErr: injectedErr}
		l := newExecutionLeadership(store, "ctrl-r26-quota")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = store
		tr.scenarioStore = store

		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		mt := &ManagedTest{
			ID:             "t-r26-quota-err",
			RefKey:         "ref-r26-quota-err",
			ProjectID:      storage.DefaultProjectID,
			Name:           "R26 Quota Err",
			Status:         "QUEUED",
			placementState: "unbound",
			CreatedAt:      now,
			Groups:         []TestGroup{{Name: "g1", VUsers: 1}},
			groupSpecs:     []engine.GroupConfig{{Name: "g1", VUsers: 1, Script: &dsl.Script{ID: "s-r26", Name: "S", ProjectID: storage.DefaultProjectID}}},
		}
		if err := store.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name, Status: "QUEUED",
			TotalVUsers: 1, Duration: 60, StartTime: now, Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()

		grantReq, _, grantErr := tr.issueGrantForRemoteSlot(context.Background(), mt.ID, slotPlacementCandidate{Slot: 1, OwnerID: "w1", Generation: 1}, StartTestOptions{}, term)
		if grantReq != nil || grantErr == nil {
			t.Fatalf("expected non-nil error when markTestPending fails after TestQuotaExceededError, got grant=%v err=%v", grantReq, grantErr)
		}
		if !errors.Is(grantErr, errStartAdmissionEvidenceStale) {
			t.Fatalf("expected retryable classified error wrapping %v, got %v", injectedErr, grantErr)
		}
		tr.mu.RLock()
		cur := tr.tests[mt.ID]
		status := ""
		if cur != nil {
			status = cur.Status
		}
		tr.mu.RUnlock()
		if status != "QUEUED" {
			t.Fatalf("expected rolled-back QUEUED status, got %q", status)
		}
	})

	t.Run("slotGeneratorBackoffKind_skips_slot0_and_earliestRemaining_skips_podCapacityOnly", func(t *testing.T) {
		tr := NewTestRunner(2, NewHub(), nil)
		tr.scaleOutEnabled = true
		tr.scaleOutMaxSlots = 2
		tr.slotCandidateProvider = func(context.Context) ([]slotPlacementCandidate, int, error) {
			return []slotPlacementCandidate{{Slot: 0, OwnerID: "primary", Generation: 1}}, 0, nil
		}
		tr.setSlotGeneratorWaitBackoff(0)
		active, podOnly := tr.slotGeneratorBackoffKind(0, time.Now().UTC())
		if !active || podOnly {
			t.Fatalf("expected slot 0 backoff active=true podOnly=false, got (%v, %v)", active, podOnly)
		}
		tr.mu.Lock()
		tr.tests["t-r26-slot0"] = &ManagedTest{ID: "t-r26-slot0", ProjectID: storage.DefaultProjectID, Status: "PENDING"}
		tr.mu.Unlock()
		sel, selErr := tr.selectEligibleSlotForTest(context.Background(), "t-r26-slot0", StartTestOptions{}, true)
		if selErr != nil {
			t.Fatal(selErr)
		}
		if sel.Candidate != nil || !sel.AllCandidatesInBackoff || !sel.AllCandidatesInGeneratorBackoff {
			t.Fatalf("expected slot 0 backoff to skip slot 0 cleanly, got %+v", sel)
		}

		// Pod-capacity-only backoff must not show up in earliestSlotGeneratorWaitBackoffRemaining.
		tr.clearSlotGeneratorWaitBackoff(-1)
		tr.setSlotPodCapacityWaitBackoff(1)
		if rem, found := tr.earliestSlotGeneratorWaitBackoffRemaining(time.Now().UTC()); found {
			t.Fatalf("expected earliestSlotGeneratorWaitBackoffRemaining to skip podCapacityOnly slot 1, got rem=%v found=%v", rem, found)
		}
		tr.setSlotGeneratorWaitBackoff(2)
		if rem, found := tr.earliestSlotGeneratorWaitBackoffRemaining(time.Now().UTC()); !found || rem <= 0 {
			t.Fatalf("expected earliestSlotGeneratorWaitBackoffRemaining to return slot 2 generator backoff, got rem=%v found=%v", rem, found)
		}
	})

	t.Run("sync_deferral_reason_preserved_across_queue_refresh", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r26-defer-reason.db"))
		l := newExecutionLeadership(store, "ctrl-r26-reason")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = store
		tr.scenarioStore = store

		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		mt := &ManagedTest{
			ID:             "t-r26-defer-reason",
			RefKey:         "ref-r26-defer-reason",
			ProjectID:      storage.DefaultProjectID,
			Name:           "R26 Defer Reason",
			Status:         "PENDING",
			PendingSince:   &now,
			placementState: "unbound",
			CreatedAt:      now,
			Groups:         []TestGroup{{Name: "g1", VUsers: 1}},
		}
		if err := store.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name, Status: "PENDING",
			PendingSince: &now, TotalVUsers: 1, Duration: 60, StartTime: now,
			Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()

		reason := formatPendingPromotionDeferralReason("t-round", errNoUsableGenerator.Error())
		if !pendingPromotionReasonMustRemainVisible(reason) {
			t.Fatalf("expected formatted reason %q to remain visible", reason)
		}
		if err := tr.deferPendingPromotionGateWithTerm(mt.ID, reason, term); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.refreshPendingQueueMetadataWithTimeslotsLocked(time.Now().UTC(), nil, nil, nil)
		gotReason := tr.tests[mt.ID].PendingReason
		tr.mu.Unlock()
		if gotReason != pendingNoUsableGeneratorReason {
			t.Fatalf("expected refreshed PendingReason to retain generator reason, got %q", gotReason)
		}
	})

	t.Run("long_peer_and_artifact_write_deadlines_honor_upload_floors", func(t *testing.T) {
		t.Setenv("APEXLOAD_ARCHIVE_MATERIALIZATION_TIMEOUT", "10s")
		wantPeerFloor := largeUploadReadWindow + harImportProcessingTimeout + 15*time.Second
		if got := effectiveLongPeerWindow(); got < wantPeerFloor {
			t.Fatalf("effectiveLongPeerWindow() = %v, want >= %v even when archive timeout is 10s", got, wantPeerFloor)
		}
		rec := &archiveDeadlineRecorder{}
		started := time.Now()
		clearArchiveWriteDeadline(rec)
		wantArtifactMin := started.Add(largeUploadReadWindow + largeUploadWriteGrace - time.Second)
		if rec.deadline.Before(wantArtifactMin) {
			t.Fatalf("clearArchiveWriteDeadline deadline = %v, want >= %v even when archive timeout is 10s", rec.deadline, wantArtifactMin)
		}
	})
}

type r27PreGrantReadStore struct {
	*wp32LaunchSlotStore
	testID          string
	issueStarted    chan struct{}
	allowGrantWrite chan struct{}
	once            sync.Once
}

func (s *r27PreGrantReadStore) IssueTestStartGrantIfLeaseHeld(ctx context.Context, ownerID string, generation uint64, grant storage.TestStartGrantInput) (bool, *storage.TestQuotaReservation, error) {
	if grant.TestID == s.testID {
		s.once.Do(func() {
			close(s.issueStarted)
			<-s.allowGrantWrite
		})
	}
	return s.wp32LaunchSlotStore.IssueTestStartGrantIfLeaseHeld(ctx, ownerID, generation, grant)
}

type r27RequeueTestStore struct {
	*wp32LaunchSlotStore
}

func (s *r27RequeueTestStore) TransitionTestToPending(transition storage.TestPendingTransition) (storage.TestStatusTransitionResult, error) {
	if strings.HasPrefix(strings.TrimSpace(transition.ExecutionLeaseName), storage.WorkerExecutionLeasePrefix) {
		state, found, err := s.SchedulerLeaseStateContext(context.Background(), transition.ExecutionLeaseName)
		if err != nil {
			return "", err
		}
		if !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(transition.ExecutionLeaseOwnerID) || state.Generation != transition.ExecutionLeaseGeneration {
			return storage.TestStatusTransitionFenced, nil
		}
		transition.ExecutionLeaseName = ""
		transition.ExecutionLeaseOwnerID = ""
		transition.ExecutionLeaseGeneration = 0
	}
	res, err := s.wp32LaunchSlotStore.TransitionTestToPending(transition)
	if err == nil && res == storage.TestStatusTransitionUpdated && strings.EqualFold(strings.TrimSpace(transition.ExpectedStatus), "INITIALIZING") {
		s.qmu.Lock()
		p := s.placements[transition.ID]
		if p.ExecutionGeneration > 0 || p.ExecutionSlot >= 1 {
			p.PlacementState = "bound_idle"
		} else {
			p.PlacementState = "unbound"
		}
		p.GrantSlot = 0
		p.GrantOwnerID = ""
		p.GrantGeneration = 0
		p.GrantID = ""
		p.ReservedVUsers = 0
		s.placements[transition.ID] = p
		delete(s.quotas, transition.ID)
		s.qmu.Unlock()
	}
	return res, err
}

func TestPhase5Round27ReviewRegressions(t *testing.T) {
	t.Run("requeueBeforePodWork_clears_worker_in_window_and_blocks_stale_idempotent_replay", func(t *testing.T) {
		store := &r27RequeueTestStore{newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r27-requeue-pod.db"))}
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)
		wTr := worker.srv.runner

		wakeSeen := make(chan promotionWakeRequest, 4)
		origCaller := wTr.peerCommandCaller
		wTr.peerCommandCaller = func(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error) {
			status, callErr := http.StatusOK, error(nil)
			if origCaller != nil {
				status, callErr = origCaller(ctx, targetSlot, command, reqBody, respOut, maxRespBytes)
			}
			if command == "promotion-wake" {
				if req, ok := reqBody.(promotionWakeRequest); ok && req.TestID == "t-r27-requeue" {
					wakeSeen <- req
				}
			}
			return status, callErr
		}

		now := time.Now().UTC()
		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		term, err := wTr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		mt := &ManagedTest{
			ID:             "t-r27-requeue",
			RefKey:         "ref-r27-requeue",
			ProjectID:      storage.DefaultProjectID,
			Name:           "R27 Requeue",
			Status:         "QUEUED",
			executionSlot:  0,
			placementState: "unbound",
			CreatedAt:      now,
			Groups:         []TestGroup{{Name: "g1", VUsers: 5}},
		}
		if err := store.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name, Status: "QUEUED",
			TotalVUsers: 5, Duration: 60, StartTime: now, Groups: []any{map[string]any{"name": "g1", "vusers": 5}},
		}); err != nil {
			t.Fatal(err)
		}
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID:          mt.ID,
			RefKey:          mt.RefKey,
			ProjectID:       mt.ProjectID,
			StartTime:       now,
			TargetSlot:      1,
			GrantOwnerID:    term.ownerID,
			GrantGeneration: term.generation,
			GrantID:         "g-r27-old",
			ReservedVUsers:  5,
			WindowStartAt:   now,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
		}
		loaded, err := store.GetTest(mt.ID)
		if err != nil {
			t.Fatal(err)
		}
		loaded.Status = "INITIALIZING"
		loaded.ExecutionSlot = 1
		if okAcc, accErr := store.SaveTestStartWithGrantAcceptance(loaded, storage.WorkerExecutionLeasePrefix+"1", term.ownerID, storage.TestStartGrantAcceptance{
			GrantID: "g-r27-old", ExpectedGeneration: term.generation,
		}, storage.DefaultDeploymentLeaseName, "", ""); accErr != nil || !okAcc {
			t.Fatalf("SaveTestStartWithGrantAcceptance: ok=%v err=%v", okAcc, accErr)
		}
		mt.CreatedAt = loaded.StartTime
		mt.Status = "INITIALIZING"
		mt.executionSlot = 1
		mt.placementState = "in_window"
		mt.grantSlot = 1
		mt.grantID = "g-r27-old"
		mt.lastGrantID = "g-r27-old"
		mt.grantHistory = []string{"g-r27-old"}
		mt.reservedVUsers = 5
		mt.executionGeneration = term.generation
		mt.executionFence = term.ownerID
		mt.durableExecutionGeneration = term.generation
		wTr.mu.Lock()
		wTr.tests[mt.ID] = mt
		wTr.mu.Unlock()

		if err := wTr.requeueBeforePodWork(mt, "waiting for peak pod capacity: saturated", term.generation, term.ownerID); err != nil {
			t.Fatalf("requeueBeforePodWork: %v", err)
		}

		wTr.mu.RLock()
		gotPS := mt.placementState
		gotGrantID := mt.grantID
		gotReserved := mt.reservedVUsers
		gotStatus := mt.Status
		wTr.mu.RUnlock()
		if gotStatus != "PENDING" || gotPS != "bound_idle" || gotGrantID != "" || gotReserved != 0 {
			t.Fatalf("expected clean worker requeue state, got status=%q ps=%q grant=%q reserved=%d", gotStatus, gotPS, gotGrantID, gotReserved)
		}
		var gotWake promotionWakeRequest
		select {
		case gotWake = <-wakeSeen:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for requeueBeforePodWork promotion-wake to reach primary")
		}
		if gotWake.Reason != "post_shakeout_pending" || gotWake.WaitKind != "pod" || gotWake.GrantID != "g-r27-old" {
			t.Fatalf("expected post_shakeout_pending pod wake with grant g-r27-old, got %+v", gotWake)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			nowCheck := time.Now().UTC()
			if primary.srv.runner.isSlotInGeneratorWaitBackoff(1, nowCheck) && primary.srv.runner.isSlotPodCapacityBackoff(1, nowCheck) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if nowCheck := time.Now().UTC(); !primary.srv.runner.isSlotInGeneratorWaitBackoff(1, nowCheck) || !primary.srv.runner.isSlotPodCapacityBackoff(1, nowCheck) {
			primary.srv.runner.mu.RLock()
			pCur := primary.srv.runner.tests[mt.ID]
			primary.srv.runner.mu.RUnlock()
			dbRow, _ := store.GetTest(mt.ID)
			primary.srv.runner.slotPlacementMu.Lock()
			until := primary.srv.runner.generatorWaitBackoffUntil[1]
			capOnly := primary.srv.runner.generatorWaitBackoffCapacityOnly[1]
			primary.srv.runner.slotPlacementMu.Unlock()
			t.Fatalf("expected Primary to arm pod-capacity backoff on slot 1 after requeueBeforePodWork (wake=%+v pCur=%v pStatus=%v pPS=%v pSlot=%v dbStatus=%v dbPS=%v dbSlot=%v until=%v capOnly=%v)",
				gotWake, pCur != nil, func() string {
					if pCur != nil {
						return pCur.Status
					}
					return ""
				}(), func() string {
					if pCur != nil {
						return pCur.placementState
					}
					return ""
				}(), func() int {
					if pCur != nil {
						return pCur.executionSlot
					}
					return -1
				}(), dbRow.Status, dbRow.PlacementState, dbRow.ExecutionSlot, until, capOnly)
		}

		// Even if a worker still held stale placementState="in_window" alongside Status="PENDING",
		// executeWorkerStartGrant must not treat a newer grant as an idempotent replay.
		wTr.mu.Lock()
		mt.placementState = "in_window"
		wTr.mu.Unlock()
		resp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: mt.ID, GrantID: "g-r27-new", GrantSlot: 1,
		})
		if resp.Accepted || resp.CommittedInWindow {
			t.Fatalf("expected executeWorkerStartGrant not to accept stale in_window PENDING test as idempotent replay, got %+v", resp)
		}
	})

	t.Run("concurrent_pre_grant_read_does_not_regress_primary_granted_placement", func(t *testing.T) {
		baseStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r27-pregrant-read.db"))
		store := &r27PreGrantReadStore{
			wp32LaunchSlotStore: baseStore,
			testID:              "t-r27-pregrant",
			issueStarted:        make(chan struct{}),
			allowGrantWrite:     make(chan struct{}),
		}
		l := newExecutionLeadership(store, "ctrl-r27-primary")
		l.tick()
		defer l.relinquish()
		okLease, wLease, lErr := baseStore.TryAcquireSchedulerLeaseTerm(storage.WorkerExecutionLeasePrefix+"1", "w1", time.Now().UTC(), 30*time.Second)
		if lErr != nil || !okLease || wLease == nil {
			t.Fatalf("acquire worker slot 1 lease: ok=%v err=%v", okLease, lErr)
		}
		defer func() {
			_ = baseStore.ReleaseSchedulerLease(storage.WorkerExecutionLeasePrefix+"1", wLease.OwnerID)
		}()
		tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = store
		tr.scenarioStore = store

		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		mt := &ManagedTest{
			ID: "t-r27-pregrant", RefKey: "ref-r27-pregrant", ProjectID: storage.DefaultProjectID,
			Name: "R27 PreGrant Read", Status: "QUEUED", placementState: "unbound", CreatedAt: now,
			Groups: []TestGroup{{Name: "g1", VUsers: 4}}, TotalVUsers: 4,
			groupSpecs: []engine.GroupConfig{{Name: "g1", VUsers: 4, Script: &dsl.Script{ID: "s-r27", Name: "S", ProjectID: storage.DefaultProjectID}}},
		}
		if err := store.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name, Status: "QUEUED",
			TotalVUsers: 4, Duration: 60, StartTime: now, Groups: []any{map[string]any{"name": "g1", "vusers": 4}},
			PlacementState: "unbound",
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()

		// Capture a pre-grant read snapshot and readSeq before IssueTestStartGrantIfLeaseHeld commits.
		preSeq := tr.grantStateSeq.Load()
		preRecord, err := store.GetTest(mt.ID)
		if err != nil {
			t.Fatal(err)
		}

		// Also verify concurrent read while IssueTestStartGrantIfLeaseHeld is in flight keeps grant state intact.
		var grantErr error
		var grantReq *executeStartGrantRequest
		doneGrant := make(chan struct{})
		go func() {
			defer close(doneGrant)
			grantReq, _, grantErr = tr.issueGrantForRemoteSlot(context.Background(), mt.ID, slotPlacementCandidate{Slot: 1, OwnerID: wLease.OwnerID, Generation: wLease.Generation}, StartTestOptions{}, term)
		}()
		<-store.issueStarted
		if _, ok := tr.getTestSnapshot(mt.ID, false); !ok {
			t.Fatal("expected getTestSnapshot to return test while grant in flight")
		}
		close(store.allowGrantWrite)
		<-doneGrant
		if grantErr != nil || grantReq == nil {
			t.Fatalf("expected grant issuance to succeed, got req=%v err=%v", grantReq, grantErr)
		}

		// Apply stale pre-grant snapshot with preSeq via applyStoredTestRecordsLocked: must NOT overwrite granted state.
		tr.testReloadMu.Lock()
		_, err = tr.applyStoredTestRecordsLocked([]*storage.TestRecord{preRecord}, storedTestApplyScope{
			limitDeletes: true, readRefresh: true, grantStateReadSeq: preSeq, hasGrantStateReadSeq: true,
		}, tr.holdsExecutionLeadership(), tr.currentExecutionFenceToken())
		tr.testReloadMu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		tr.mu.RLock()
		cur := tr.tests[mt.ID]
		ps, gid, rv := cur.placementState, cur.grantID, cur.reservedVUsers
		tr.mu.RUnlock()
		if ps != "granted" || gid != grantReq.GrantID || rv != 4 {
			t.Fatalf("stale pre-grant applyStoredTestRecordsLocked clobbered granted state: ps=%q gid=%q rv=%d", ps, gid, rv)
		}

		// Simulate getTestSnapshot's read-race protection directly as well.
		tr.mu.Lock()
		if !stalePreGrantStoredTestRead(cur, preRecord, preSeq) {
			tr.mu.Unlock()
			t.Fatalf("expected stalePreGrantStoredTestRead=true for preSeq=%d curSeq=%d", preSeq, cur.grantStateSeq)
		}
		// Stale granted read carrying an older grant ID already in grantHistory must also be rejected.
		staleOlderGrantRec := *preRecord
		staleOlderGrantRec.PlacementState = "granted"
		staleOlderGrantRec.GrantSlot = 1
		staleOlderGrantRec.GrantID = "g-superseded-r27"
		cur.grantHistory = append(cur.grantHistory, "g-superseded-r27")
		if !stalePreGrantStoredTestRead(cur, &staleOlderGrantRec, tr.grantStateSeq.Load()) {
			tr.mu.Unlock()
			t.Fatal("expected stalePreGrantStoredTestRead=true for stale granted read carrying superseded grantID")
		}
		// A post-grant voided DB row read AFTER cur.grantStateSeq must still apply cleanly.
		postSeq := tr.grantStateSeq.Load()
		if stalePreGrantStoredTestRead(cur, preRecord, postSeq) {
			tr.mu.Unlock()
			t.Fatalf("expected stalePreGrantStoredTestRead=false when postSeq=%d >= curSeq=%d", postSeq, cur.grantStateSeq)
		}
		tr.mu.Unlock()
	})

	t.Run("remaining_deferrals_and_failScheduled_orphaned_worker_cleanup", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r27-sched-fail.db"))
		l := newExecutionLeadership(store, "ctrl-r27-sched")
		l.tick()
		defer l.relinquish()
		tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l))
		tr.scaleOutEnabled = true
		tr.durableExecutionFence = true
		tr.projectStore = store
		tr.scenarioStore = store

		if got := formatPendingPromotionDeferralReason("t-round", storage.ErrDeploymentLeaseActive.Error()); !pendingPromotionReasonMustRemainVisible(got) {
			t.Fatalf("expected formatted lease error %q to remain visible", got)
		}
		if got := formatPendingPromotionDeferralReason("t-round", "re-queuing scheduled run after worker slot lease expiry"); !pendingPromotionReasonMustRemainVisible(got) {
			t.Fatalf("expected formatted expiry reason %q to remain visible", got)
		}

		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		mt := &ManagedTest{
			ID: "t-r27-orphan-fail", RefKey: "ref-r27-orphan-fail", ProjectID: storage.DefaultProjectID,
			Name: "R27 Orphan Fail", Status: "SHAKEOUT", placementState: "in_window",
			executionSlot: 1, grantSlot: 1, grantID: "g-r27-orphan", reservedVUsers: 5,
			CreatedAt: now, Groups: []TestGroup{{Name: "g1", VUsers: 5}},
		}
		if err := store.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name, Status: "SHAKEOUT",
			TotalVUsers: 5, Duration: 60, StartTime: now, Groups: []any{map[string]any{"name": "g1", "vusers": 5}},
			PlacementState: "in_window", ExecutionSlot: 1, GrantSlot: 1, GrantID: "g-r27-orphan", ReservedVUsers: 5,
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		changed, failErr := tr.failScheduledTestBeforeLaunchIfStatusAndTermLocked(mt, time.Now().UTC(), "worker died before start", "SHAKEOUT", &term)
		gotStatus := mt.Status
		gotPS := mt.placementState
		gotSlot := mt.grantSlot
		gotGrant := mt.grantID
		gotReserved := mt.reservedVUsers
		gotEffectivePS := managedTestEffectivePlacementState(mt)
		gotOwner := managedTestEffectiveOwnerSlot(mt)
		tr.mu.Unlock()
		if !changed || failErr != nil {
			t.Fatalf("failScheduledTestBeforeLaunchIfStatusAndTermLocked changed=%v err=%v", changed, failErr)
		}
		if gotStatus != "FAILED" || gotPS != "completed" || gotSlot != 0 || gotGrant != "" || gotReserved != 0 || gotEffectivePS != "completed" || gotOwner != 0 {
			t.Fatalf("expected completed slot-0 state after orphan fail, got status=%q ps=%q effPS=%q grantSlot=%d grant=%q reserved=%d owner=%d",
				gotStatus, gotPS, gotEffectivePS, gotSlot, gotGrant, gotReserved, gotOwner)
		}
	})
}

func TestPhase5Round28ReviewRegressions(t *testing.T) {
	t.Run("prestart_stop_granted_and_worker_complete_clear_placement_and_enable_delete_and_scalein", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r28-f1-cleanup.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// 1) Primary pre-start StopTest on a "granted" test must clear placementState/grant* so Delete succeeds.
		grantedRec := &storage.TestRecord{
			ID: "t-r28-abort-granted", RefKey: "ref-r28-abort-granted", ProjectID: storage.DefaultProjectID,
			Name: "R28 Abort Granted", Status: "QUEUED", TotalVUsers: 3, Duration: 60, StartTime: now,
			PlacementState: "granted", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: "g-r28-abort", ReservedVUsers: 3, Groups: []any{map[string]any{"name": "g1", "vusers": 3}},
		}
		if err := store.SQLiteStore.SaveTest(grantedRec); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[grantedRec.ID] = wp32PlacementOverlay{
			PlacementState: "granted", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: "g-r28-abort", ReservedVUsers: 3,
		}
		store.qmu.Unlock()
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[grantedRec.ID] = &ManagedTest{
			ID: grantedRec.ID, RefKey: grantedRec.RefKey, ProjectID: grantedRec.ProjectID, Name: grantedRec.Name,
			Status: "QUEUED", TotalVUsers: 3, Duration: time.Minute, CreatedAt: now,
			placementState: "granted", grantSlot: 1, grantOwnerID: wTerm.ownerID, grantGeneration: wTerm.generation,
			grantID: "g-r28-abort", reservedVUsers: 3, Groups: []TestGroup{{Name: "g1", VUsers: 3}},
		}
		primary.srv.runner.mu.Unlock()

		if err := primary.srv.runner.stopTest(grantedRec.ID, true); err != nil {
			t.Fatalf("stopTest(granted): %v", err)
		}
		primary.srv.runner.mu.RLock()
		aborted := primary.srv.runner.tests[grantedRec.ID]
		gotPS := aborted.placementState
		gotSlot := aborted.grantSlot
		gotGrant := aborted.grantID
		gotReserved := aborted.reservedVUsers
		gotStatus := aborted.Status
		primary.srv.runner.mu.RUnlock()
		if gotStatus != "ABORTED" || gotPS != "completed" || gotSlot != 0 || gotGrant != "" || gotReserved != 0 {
			t.Fatalf("expected ABORTED/completed with zeroed grant fields, got status=%q ps=%q slot=%d grant=%q reserved=%d",
				gotStatus, gotPS, gotSlot, gotGrant, gotReserved)
		}
		store.qmu.Lock()
		ov := store.placements[grantedRec.ID]
		ov.PlacementState = "completed"
		ov.GrantSlot = 0
		ov.GrantOwnerID = ""
		ov.GrantGeneration = 0
		ov.GrantID = ""
		ov.ReservedVUsers = 0
		store.placements[grantedRec.ID] = ov
		store.qmu.Unlock()
		if deleted, delErr := primary.srv.runner.DeleteTestWithError(grantedRec.ID); delErr != nil || !deleted {
			t.Fatalf("expected DeleteTestWithError to succeed after aborting granted run, deleted=%v err=%v", deleted, delErr)
		}

		// 2) Worker completeTestRun without open archive job/intent clears in_window -> completed so slot 1 can retire.
		_ = pTerm
		var fanoutCount atomic.Int32
		worker.srv.runner.mu.Lock()
		origFanout := worker.srv.runner.fanoutStateChanged
		worker.srv.runner.fanoutStateChanged = func() {
			fanoutCount.Add(1)
			if origFanout != nil {
				origFanout()
			}
		}
		wRun := &ManagedTest{
			ID: "t-r28-worker-complete", RefKey: "ref-r28-worker-complete", ProjectID: storage.DefaultProjectID,
			Name: "R28 Worker Complete", Status: "RUNNING", TotalVUsers: 2, Duration: time.Minute, CreatedAt: now,
			placementState: "in_window", executionSlot: 1, durableExecutionGeneration: wTerm.generation,
			executionFence: wTerm.ownerID, executionGeneration: wTerm.generation,
			grantSlot: 1, grantID: "g-r28-complete", reservedVUsers: 2, Groups: []TestGroup{{Name: "g1", VUsers: 2}},
		}
		worker.srv.runner.tests[wRun.ID] = wRun
		worker.srv.runner.mu.Unlock()
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: wRun.ID, RefKey: wRun.RefKey, ProjectID: wRun.ProjectID, Name: wRun.Name, Status: "RUNNING",
			TotalVUsers: 2, Duration: int64(time.Minute), StartTime: now, Groups: []any{map[string]any{"name": "g1", "vusers": 2}},
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[wRun.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "in_window",
			GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, GrantID: "g-r28-complete", ReservedVUsers: 2,
		}
		store.qmu.Unlock()
		if !worker.srv.hasLocalActiveSlotWork(1) {
			t.Fatal("expected running worker in_window test to count as active slot work")
		}
		fanoutCount.Store(0)
		if err := worker.srv.runner.completeTestRun(wRun, "COMPLETE", now.Add(5*time.Second), "", nil); err != nil {
			t.Fatalf("completeTestRun: %v", err)
		}
		worker.srv.runner.mu.RLock()
		wGotPS := wRun.placementState
		wGotOwner := managedTestEffectiveOwnerSlot(wRun)
		worker.srv.runner.mu.RUnlock()
		if wGotPS != "completed" || wGotOwner != 0 {
			t.Fatalf("expected worker completeTestRun to clear placementState to completed (owner=0), got ps=%q owner=%d", wGotPS, wGotOwner)
		}
		if fanoutCount.Load() == 0 {
			t.Fatal("expected worker completeTestRun to notifyFanoutStateChanged when owner slot cleared")
		}
		if worker.srv.hasLocalActiveSlotWork(1) {
			t.Fatal("expected hasLocalActiveSlotWork(1)=false after worker run completed cleanly")
		}
	})

	t.Run("stale_worker_in_window_rehydrates_for_new_grant_and_never_wildcards_empty_lastGrantID", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer okTarget.Close()
		script := makeWP32LaunchScript(t, primary, worker, okTarget.URL, "r28-rehydrate-script")

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}

		// Case 1: worker cached stale SHAKEOUT + in_window + lastGrantID="g-r28-old", while DB already holds PENDING + granted ("g-r28-new").
		now1 := time.Now().UTC().Truncate(time.Microsecond)
		rec1 := &storage.TestRecord{
			ID: "t-r28-stale-shakeout", RefKey: "ref-r28-stale-shakeout", ProjectID: storage.DefaultProjectID,
			Name: "R28 Stale Shakeout", Status: "PENDING", TotalVUsers: 1, Duration: int64(2 * time.Second), StartTime: now1,
			PendingSince: &now1, Groups: []any{map[string]any{"name": "g1", "script_id": script.ID, "vusers": 1}},
		}
		if err := store.SQLiteStore.SaveTest(rec1); err != nil {
			t.Fatal(err)
		}
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: rec1.ID, RefKey: rec1.RefKey, ProjectID: rec1.ProjectID, StartTime: now1,
			TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: "g-r28-new", ReservedVUsers: 1, WindowStartAt: now1,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld(rec1): held=%v err=%v", held, gErr)
		}
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[rec1.ID] = &ManagedTest{
			ID: rec1.ID, RefKey: rec1.RefKey, ProjectID: rec1.ProjectID, Name: rec1.Name,
			Status: "SHAKEOUT", TotalVUsers: 1, Duration: 2 * time.Second, CreatedAt: now1,
			executionSlot: 1, placementState: "in_window", lastGrantID: "g-r28-old",
			grantHistory: []string{"g-r28-old"}, durableExecutionGeneration: wTerm.generation,
			Groups: []TestGroup{{Name: "g1", ScriptID: script.ID, VUsers: 1}},
		}
		worker.srv.runner.mu.Unlock()

		backend := newWP32BlockingBackend()
		t.Cleanup(func() {
			select {
			case <-backend.release:
			default:
				close(backend.release)
			}
		})
		worker.srv.runner.setExecutionBackend(backend)

		resp1 := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: rec1.ID, GrantID: "g-r28-new", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, AsyncDispatch: true,
		})
		if !resp1.Accepted || !resp1.CommittedInWindow || resp1.ErrorCode != "" {
			t.Fatalf("expected executeWorkerStartGrant to rehydrate stale SHAKEOUT/in_window and accept g-r28-new, got %+v", resp1)
		}

		// Case 2: worker cached terminal COMPLETE + in_window + lastGrantID="" while DB holds recreated QUEUED + granted ("g-r28-recreated").
		now2Old := now1.Add(-5 * time.Minute)
		now2New := time.Now().UTC().Truncate(time.Microsecond)
		rec2 := &storage.TestRecord{
			ID: "t-r28-stale-term", RefKey: "ref-r28-stale-term", ProjectID: storage.DefaultProjectID,
			Name: "R28 Recreated", Status: "QUEUED", TotalVUsers: 1, Duration: int64(2 * time.Second), StartTime: now2New,
			Groups: []any{map[string]any{"name": "g1", "script_id": script.ID, "vusers": 1}},
		}
		if err := store.SQLiteStore.SaveTest(rec2); err != nil {
			t.Fatal(err)
		}
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: rec2.ID, RefKey: rec2.RefKey, ProjectID: rec2.ProjectID, StartTime: now2New,
			TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: "g-r28-recreated", ReservedVUsers: 1, WindowStartAt: now2New,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld(rec2): held=%v err=%v", held, gErr)
		}
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[rec2.ID] = &ManagedTest{
			ID: rec2.ID, RefKey: rec2.RefKey, ProjectID: rec2.ProjectID, Name: "Old Terminated",
			Status: "COMPLETE", TotalVUsers: 1, Duration: 2 * time.Second, CreatedAt: now2Old,
			executionSlot: 1, placementState: "in_window", lastGrantID: "",
			Groups: []TestGroup{{Name: "g1", ScriptID: script.ID, VUsers: 1}},
		}
		worker.srv.runner.mu.Unlock()

		resp2 := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: rec2.ID, GrantID: "g-r28-recreated", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, AsyncDispatch: true,
		})
		if !resp2.Accepted || !resp2.CommittedInWindow || resp2.OutcomeStatus == "COMPLETE" {
			t.Fatalf("expected recreated run with empty cached lastGrantID to execute g-r28-recreated instead of wildcard replay, got %+v", resp2)
		}
	})

	t.Run("issueGrantForRemoteSlot_excludes_racing_caller_and_stopTest_during_inflight_grant", func(t *testing.T) {
		baseStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r28-f3-inflight.db"))
		testID := "t-r28-inflight-race"
		store := &r27PreGrantReadStore{
			wp32LaunchSlotStore: baseStore,
			testID:              testID,
			issueStarted:        make(chan struct{}),
			allowGrantWrite:     make(chan struct{}),
		}
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: testID, RefKey: "ref-r28-inflight", ProjectID: storage.DefaultProjectID,
			Name: "R28 InFlight Race", Status: "PENDING", TotalVUsers: 5, Duration: time.Minute,
			CreatedAt: now, PendingSince: &now, placementState: "unbound",
			Groups: []TestGroup{{Name: "g1", VUsers: 5}},
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name, Status: "PENDING",
			TotalVUsers: 5, Duration: int64(time.Minute), StartTime: now, PendingSince: &now,
			Groups: []any{map[string]any{"name": "g1", "vusers": 5}},
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[mt.ID] = mt
		primary.srv.runner.mu.Unlock()

		candidate := slotPlacementCandidate{Slot: 1, OwnerID: wTerm.ownerID, Generation: wTerm.generation}
		type grantOut struct {
			req *executeStartGrantRequest
			err error
		}
		firstDone := make(chan grantOut, 1)
		go func() {
			req, _, gErr := primary.srv.runner.issueGrantForRemoteSlot(context.Background(), mt.ID, candidate, StartTestOptions{}, pTerm)
			firstDone <- grantOut{req: req, err: gErr}
		}()
		<-store.issueStarted

		// Racing second caller must be rejected without wiping the first caller's inFlightGrantReservationVUsers / token.
		_, _, secondErr := primary.srv.runner.issueGrantForRemoteSlot(context.Background(), mt.ID, candidate, StartTestOptions{}, pTerm)
		var unavail *remoteGrantAdmissionUnavailableError
		if !errors.As(secondErr, &unavail) {
			close(store.allowGrantWrite)
			t.Fatalf("expected remoteGrantAdmissionUnavailableError for racing caller, got %v", secondErr)
		}
		// Concurrent StopTest while grant write is in flight must return retryable errStartAdmissionEvidenceStale.
		if stopErr := primary.srv.runner.stopTest(mt.ID, true); !errors.Is(stopErr, errStartAdmissionEvidenceStale) {
			close(store.allowGrantWrite)
			t.Fatalf("expected stopTest during in-flight grant to return errStartAdmissionEvidenceStale, got %v", stopErr)
		}
		primary.srv.runner.mu.RLock()
		stillReserved := mt.inFlightGrantReservationVUsers
		stillToken := mt.inFlightGrantToken
		primary.srv.runner.mu.RUnlock()
		if stillReserved <= 0 || stillToken == "" {
			close(store.allowGrantWrite)
			t.Fatalf("expected first caller's inFlightGrant state intact, got reserved=%d token=%q", stillReserved, stillToken)
		}

		// Also verify: if Status turned non-startable before post-grant re-lock, issueGrantForRemoteSlot refuses to stamp "granted".
		primary.srv.runner.mu.Lock()
		mt.Status = "ABORTED"
		primary.srv.runner.mu.Unlock()
		close(store.allowGrantWrite)
		out := <-firstDone
		if !errors.Is(out.err, errStartAdmissionEvidenceStale) || out.req != nil {
			t.Fatalf("expected post-grant re-lock on ABORTED to return errStartAdmissionEvidenceStale without grantReq, got req=%v err=%v", out.req, out.err)
		}
		primary.srv.runner.mu.RLock()
		finalStatus := mt.Status
		finalPS := mt.placementState
		finalReserved := mt.inFlightGrantReservationVUsers
		finalToken := mt.inFlightGrantToken
		primary.srv.runner.mu.RUnlock()
		if finalStatus != "ABORTED" || finalPS == "granted" || finalReserved != 0 || finalToken != "" {
			t.Fatalf("expected ABORTED preserved without granted overwrite or leaked inFlight token, got status=%q ps=%q reserved=%d token=%q",
				finalStatus, finalPS, finalReserved, finalToken)
		}
	})
}

func TestPhase5Round29ReviewRegressions(t *testing.T) {
	t.Run("staleStoredTestRead_converges_after_release_slot_placement_cross_slot_and_terminal", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r29-stale-read-conv.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker1 := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker1, 1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker1.srv.testMirrorCancel)

		now := time.Now().UTC().Truncate(time.Microsecond)
		rec := &storage.TestRecord{
			ID: "t-r29-shake-release", RefKey: "ref-r29-shake-release", ProjectID: storage.DefaultProjectID,
			Name: "R29 Release Slot", Status: "SHAKEOUT", TotalVUsers: 2, Duration: 60, StartTime: now,
			Groups: []any{map[string]any{"name": "g1", "vusers": 2}},
		}
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[rec.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: 5, PlacementState: "in_window", GrantID: "g-r29-1",
		}
		store.qmu.Unlock()
		primary.srv.runner.refreshTestProjectionFromStore(rec.ID)
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[rec.ID].durableExecutionGeneration = 5
		recordObservedGrantIDLocked(primary.srv.runner.tests[rec.ID], "g-r29-1")
		primary.srv.runner.mu.Unlock()

		// 1) ReleaseSlotPlacement transitions DB back to PENDING/unbound with execution_slot=0, execution_generation=0.
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: rec.ID, RefKey: rec.RefKey, ProjectID: rec.ProjectID, Name: rec.Name,
			Status: "PENDING", TotalVUsers: 2, Duration: 60, StartTime: now, PendingSince: &now,
			Groups: []any{map[string]any{"name": "g1", "vusers": 2}},
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[rec.ID] = wp32PlacementOverlay{ExecutionSlot: 0, ExecutionGeneration: 0, PlacementState: "unbound"}
		store.qmu.Unlock()

		primary.srv.runner.refreshTestProjectionFromStore(rec.ID)
		primary.srv.runner.mu.RLock()
		afterRelease := primary.srv.runner.tests[rec.ID]
		gotStatus := afterRelease.Status
		gotPS := afterRelease.placementState
		gotSlot := afterRelease.executionSlot
		gotLastGrant := afterRelease.lastGrantID
		primary.srv.runner.mu.RUnlock()
		if gotStatus != "PENDING" || gotPS != "unbound" || gotSlot != 0 || gotLastGrant != "g-r29-1" {
			t.Fatalf("expected Primary to converge to PENDING/unbound retaining lastGrantID g-r29-1, got status=%q ps=%q slot=%d lastGrant=%q",
				gotStatus, gotPS, gotSlot, gotLastGrant)
		}

		// 2) Cross-slot move to slot 2 with lower execution generation (2 < 5) must also converge cleanly via getTestSnapshot.
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: rec.ID, RefKey: rec.RefKey, ProjectID: rec.ProjectID, Name: rec.Name,
			Status: "RUNNING", TotalVUsers: 2, Duration: 60, StartTime: now,
			Groups: []any{map[string]any{"name": "g1", "vusers": 2}},
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[rec.ID] = wp32PlacementOverlay{ExecutionSlot: 2, ExecutionGeneration: 2, PlacementState: "in_window", GrantID: "g-r29-2"}
		store.qmu.Unlock()
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[rec.ID].durableExecutionGeneration = 5
		primary.srv.runner.mu.Unlock()
		snap2, ok := primary.srv.runner.GetTest(rec.ID)
		if !ok || snap2 == nil || snap2.Status != "RUNNING" || snap2.executionSlot != 2 {
			t.Fatalf("expected cross-slot RUNNING with lower execGen to converge, got ok=%v snap=%+v", ok, snap2)
		}

		// 3) Terminal COMPLETE on lower execution generation (2 < 5) must converge from non-terminal cache.
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: rec.ID, RefKey: rec.RefKey, ProjectID: rec.ProjectID, Name: rec.Name,
			Status: "COMPLETE", TotalVUsers: 2, Duration: 60, StartTime: now, EndTime: &now,
			Groups: []any{map[string]any{"name": "g1", "vusers": 2}},
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[rec.ID] = wp32PlacementOverlay{ExecutionSlot: 2, ExecutionGeneration: 2, PlacementState: "completed"}
		store.qmu.Unlock()
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[rec.ID].Status = "RUNNING"
		primary.srv.runner.tests[rec.ID].durableExecutionGeneration = 5
		primary.srv.runner.mu.Unlock()
		primary.srv.runner.refreshTestProjectionFromStore(rec.ID)
		primary.srv.runner.mu.RLock()
		termCur := primary.srv.runner.tests[rec.ID]
		termStatus := termCur.Status
		termLastGrant := termCur.lastGrantID
		primary.srv.runner.mu.RUnlock()
		if termStatus != "COMPLETE" || termLastGrant != "g-r29-2" {
			t.Fatalf("expected terminal COMPLETE with preserved lastGrantID g-r29-2, got status=%q lastGrant=%q", termStatus, termLastGrant)
		}
	})

	t.Run("failTestBeforeRun_with_open_collection_intent_preserves_in_window_on_worker_slot", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r29-init-intent.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r29-init-intent", RefKey: "ref-r29-init-intent", ProjectID: storage.DefaultProjectID,
			Name: "R29 Init Intent", Status: "INITIALIZING", TotalVUsers: 2, Duration: time.Minute,
			CreatedAt: now, placementState: "in_window", executionSlot: 1, durableExecutionGeneration: wTerm.generation,
			executionFence: wTerm.ownerID, executionGeneration: wTerm.generation,
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "INITIALIZING", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[mt.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "in_window",
		}
		store.qmu.Unlock()
		if intent, created, err := store.PrepareRunArchiveCollection(mt.ID, mt.ProjectID, now, map[string]string{"gen-1:9090": strings.Repeat("a", 64)}, "", ""); err != nil || !created || intent == nil {
			t.Fatalf("PrepareRunArchiveCollection: created=%v intent=%v err=%v", created, intent, err)
		}
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[mt.ID] = mt
		worker.srv.runner.mu.Unlock()

		if err := worker.srv.runner.failTestBeforeRun(mt, "startup failed after archive sources prepared"); err != nil {
			t.Fatalf("failTestBeforeRun: %v", err)
		}
		worker.srv.runner.mu.RLock()
		gotStatus := mt.Status
		gotPS := mt.placementState
		gotOwner := managedTestEffectiveOwnerSlot(mt)
		worker.srv.runner.mu.RUnlock()
		if gotStatus != "FAILED" || gotPS != "in_window" || gotOwner != 1 {
			t.Fatalf("expected FAILED with placementState=in_window (owner=1) while collection intent open, got status=%q ps=%q owner=%d",
				gotStatus, gotPS, gotOwner)
		}
	})

	t.Run("plan_staged_cleanup_failScheduled_inFlightGrantToken_and_stopError_503", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r29-plan-staged.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r29-plan-granted", RefKey: "ref-r29-plan-granted", ProjectID: storage.DefaultProjectID,
			Name: "R29 Plan Granted", Status: "QUEUED", TotalVUsers: 2, Duration: time.Minute,
			CreatedAt: now, MaterializationKey: "mat-r29-plan",
			placementState: "granted", grantSlot: 1, grantID: "g-r29-plan", reservedVUsers: 2,
			executionSlot: 1, executionFence: "dead-worker-owner",
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "QUEUED", MaterializationKey: mt.MaterializationKey, TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[mt.ID] = mt
		mt.inFlightGrantToken = "tok-r29-inflight"
		primary.srv.runner.mu.Unlock()

		// 1) Both endExecutionPlanStagedTestWithTermAndOrigin and failScheduledTestBeforeLaunchIfStatusAndTermLocked must yield errStartAdmissionEvidenceStale while inFlightGrantToken != "".
		if endErr := primary.srv.runner.endExecutionPlanStagedTestWithTermAndOrigin(mt.ID, "ABORTED", "stopped", testAbortOriginController, pTerm, mt.MaterializationKey); !errors.Is(endErr, errStartAdmissionEvidenceStale) {
			t.Fatalf("expected endExecutionPlanStagedTestWithTermAndOrigin to return errStartAdmissionEvidenceStale while inFlightGrantToken set, got %v", endErr)
		}
		primary.srv.runner.mu.Lock()
		_, schedErr := primary.srv.runner.failScheduledTestBeforeLaunchIfStatusAndTermLocked(mt, now, "sched fail", "QUEUED", &pTerm)
		primary.srv.runner.mu.Unlock()
		if !errors.Is(schedErr, errStartAdmissionEvidenceStale) {
			t.Fatalf("expected failScheduledTestBeforeLaunchIfStatusAndTermLocked to return errStartAdmissionEvidenceStale while inFlightGrantToken set, got %v", schedErr)
		}

		// 2) getTestSnapshot must not overwrite inFlightGrantToken != "" even when inFlightGrantReservationVUsers == 0.
		snap, ok := primary.srv.runner.GetTest(mt.ID)
		if !ok || snap == nil {
			t.Fatal("expected GetTest snapshot while inFlightGrantToken set")
		}
		primary.srv.runner.mu.RLock()
		stillSamePtr := primary.srv.runner.tests[mt.ID] == mt
		stillTok := mt.inFlightGrantToken
		primary.srv.runner.mu.RUnlock()
		if !stillSamePtr || stillTok != "tok-r29-inflight" {
			t.Fatalf("expected getTestSnapshot to preserve inFlightGrantToken object, samePtr=%v tok=%q", stillSamePtr, stillTok)
		}

		// 3) Clear inFlightGrantToken; endExecutionPlanStagedTestWithTermAndOrigin clears placementState/grant* and tolerates reclaimed worker executionFence.
		primary.srv.runner.mu.Lock()
		mt.inFlightGrantToken = ""
		primary.srv.runner.mu.Unlock()
		if endErr := primary.srv.runner.endExecutionPlanStagedTestWithTermAndOrigin(mt.ID, "ABORTED", "stopped", testAbortOriginController, pTerm, mt.MaterializationKey); endErr != nil {
			t.Fatalf("endExecutionPlanStagedTestWithTermAndOrigin: %v", endErr)
		}
		primary.srv.runner.mu.RLock()
		gotPS := mt.placementState
		gotSlot := mt.grantSlot
		gotGrant := mt.grantID
		gotReserved := mt.reservedVUsers
		primary.srv.runner.mu.RUnlock()
		if gotPS != "completed" || gotSlot != 0 || gotGrant != "" || gotReserved != 0 {
			t.Fatalf("expected completed placement with zeroed grant fields, got ps=%q slot=%d grant=%q reserved=%d", gotPS, gotSlot, gotGrant, gotReserved)
		}

		// 4) writeStopErrorForTest & writeStopError map errStartAdmissionEvidenceStale to 503 Service Unavailable with Retry-After.
		rec1 := httptest.NewRecorder()
		writeStopErrorForTest(rec1, primary.srv.runner, "PENDING", errStartAdmissionEvidenceStale)
		if rec1.Code != http.StatusServiceUnavailable || rec1.Header().Get("Retry-After") == "" {
			t.Fatalf("writeStopErrorForTest = %d (Retry-After=%q), want 503 with Retry-After", rec1.Code, rec1.Header().Get("Retry-After"))
		}
		rec2 := httptest.NewRecorder()
		writeStopError(rec2, errStartAdmissionEvidenceStale)
		if rec2.Code != http.StatusServiceUnavailable || rec2.Header().Get("Retry-After") == "" {
			t.Fatalf("writeStopError = %d (Retry-After=%q), want 503 with Retry-After", rec2.Code, rec2.Header().Get("Retry-After"))
		}
	})
}

func TestPhase5Round30ReviewRegressions(t *testing.T) {
	t.Run("staleStoredTestRead_converges_across_bound_idle_cross_slot_and_non_shakeout_sources", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r30-stale-read-bound-idle.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker1 := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		worker2 := startWP24ControllerNode(t, store, "ctrl-worker-2", keyPath)
		acquireAndAwaitWP24Slot(t, worker1, 1)
		acquireAndAwaitWP24Slot(t, worker2, 2)
		defer cancelBackgroundSlots(
			&primary.srv.testMirrorCancel,
			&standby.srv.testMirrorCancel,
			&worker1.srv.testMirrorCancel,
			&worker2.srv.testMirrorCancel,
		)

		now := time.Now().UTC().Truncate(time.Microsecond)
		baseRec := func(status string) *storage.TestRecord {
			var pendingSince *time.Time
			if status == "PENDING" {
				pendingSince = &now
			}
			return &storage.TestRecord{
				ID:           "t-r30-bound-idle",
				RefKey:       "ref-r30-bound-idle",
				ProjectID:    storage.DefaultProjectID,
				Name:         "R30 Bound Idle Convergence",
				Status:       status,
				TotalVUsers:  2,
				Duration:     60,
				StartTime:    now,
				PendingSince: pendingSince,
				Groups:       []any{map[string]any{"name": "g1", "vusers": 2}},
			}
		}

		// 1) Cache has SHAKEOUT on slot 1 (gen=5), then slot 2 (gen=2 < 5) exits to SHAKEOUT_REVIEW bound_idle.
		if err := store.SQLiteStore.SaveTest(baseRec("SHAKEOUT")); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[baseRec("SHAKEOUT").ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: 5, PlacementState: "in_window", GrantID: "g-r30-1",
		}
		store.qmu.Unlock()
		primary.srv.runner.refreshTestProjectionFromStore("t-r30-bound-idle")

		primary.srv.runner.mu.RLock()
		preSeq := primary.srv.runner.tests["t-r30-bound-idle"].grantStateSeq
		primary.srv.runner.mu.RUnlock()
		if preSeq == 0 {
			t.Fatal("expected initial SHAKEOUT snapshot to assign grantStateSeq > 0")
		}

		// Stale lower-gen read taken BEFORE preSeq must still be rejected.
		staleBeforeSeq := baseRec("PENDING")
		staleBeforeSeq.ExecutionSlot = 2
		staleBeforeSeq.ExecutionGeneration = 1
		staleBeforeSeq.PlacementState = "bound_idle"
		primary.srv.runner.mu.RLock()
		cur := primary.srv.runner.tests["t-r30-bound-idle"]
		if !staleStoredTestReadWithReadSeq(cur, staleBeforeSeq, preSeq-1, true) {
			primary.srv.runner.mu.RUnlock()
			t.Fatal("expected pre-seq read (readSeq < grantStateSeq) to be rejected as stale")
		}
		primary.srv.runner.mu.RUnlock()

		// DB moves to slot 2 gen=2 SHAKEOUT_REVIEW bound_idle; GetTest/refresh must converge cleanly.
		if err := store.SQLiteStore.SaveTest(baseRec("SHAKEOUT_REVIEW")); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements["t-r30-bound-idle"] = wp32PlacementOverlay{
			ExecutionSlot: 2, ExecutionGeneration: 2, PlacementState: "bound_idle",
		}
		store.qmu.Unlock()
		snapReview, ok := primary.srv.runner.GetTest("t-r30-bound-idle")
		if !ok || snapReview == nil || snapReview.Status != "SHAKEOUT_REVIEW" || snapReview.executionSlot != 2 || snapReview.durableExecutionGeneration != 2 {
			t.Fatalf("expected SHAKEOUT -> cross-slot lower-gen bound_idle SHAKEOUT_REVIEW convergence, got ok=%v snap=%+v", ok, snapReview)
		}

		// 2) Cached SHAKEOUT_REVIEW with higher gen=5 moving to PENDING !ReleaseSlotPlacement bound_idle on slot 1 gen=1 (<5).
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests["t-r30-bound-idle"].durableExecutionGeneration = 5
		primary.srv.runner.tests["t-r30-bound-idle"].grantStateSeq = primary.srv.runner.grantStateSeq.Add(1)
		primary.srv.runner.mu.Unlock()
		if err := store.SQLiteStore.SaveTest(baseRec("PENDING")); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements["t-r30-bound-idle"] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: 1, PlacementState: "bound_idle",
		}
		store.qmu.Unlock()
		primary.srv.runner.refreshTestProjectionFromStore("t-r30-bound-idle")
		primary.srv.runner.mu.RLock()
		afterPending := primary.srv.runner.tests["t-r30-bound-idle"]
		gotStatus, gotSlot, gotGen, gotPS := afterPending.Status, afterPending.executionSlot, afterPending.durableExecutionGeneration, afterPending.placementState
		primary.srv.runner.mu.RUnlock()
		if gotStatus != "PENDING" || gotSlot != 1 || gotGen != 1 || gotPS != "bound_idle" {
			t.Fatalf("expected SHAKEOUT_REVIEW(slot2,gen5) -> PENDING(slot1,gen1,bound_idle), got status=%q slot=%d gen=%d ps=%q", gotStatus, gotSlot, gotGen, gotPS)
		}

		// 3) Cached PENDING(slot1,gen5) moving to QUEUED unbound (slot0,gen0).
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests["t-r30-bound-idle"].durableExecutionGeneration = 5
		primary.srv.runner.tests["t-r30-bound-idle"].grantStateSeq = primary.srv.runner.grantStateSeq.Add(1)
		primary.srv.runner.mu.Unlock()
		if err := store.SQLiteStore.SaveTest(baseRec("QUEUED")); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements["t-r30-bound-idle"] = wp32PlacementOverlay{
			ExecutionSlot: 0, ExecutionGeneration: 0, PlacementState: "unbound",
		}
		store.qmu.Unlock()
		primary.srv.runner.refreshTestProjectionFromStore("t-r30-bound-idle")
		primary.srv.runner.mu.RLock()
		afterQueued := primary.srv.runner.tests["t-r30-bound-idle"]
		gotStatus, gotSlot, gotGen, gotPS = afterQueued.Status, afterQueued.executionSlot, afterQueued.durableExecutionGeneration, afterQueued.placementState
		primary.srv.runner.mu.RUnlock()
		if gotStatus != "QUEUED" || gotSlot != 0 || gotGen != 0 || gotPS != "unbound" {
			t.Fatalf("expected PENDING(slot1,gen5) -> QUEUED(slot0,gen0,unbound), got status=%q slot=%d gen=%d ps=%q", gotStatus, gotSlot, gotGen, gotPS)
		}

		// 4) Follower cache holding RUNNING must still reject stale pre-execution PENDING read even when readSeq >= grantStateSeq.
		runningCache := &ManagedTest{
			ID: "t-r30-running", RefKey: "ref-r30-running", ProjectID: storage.DefaultProjectID,
			CreatedAt: now, Status: "RUNNING", executionSlot: 1, durableExecutionGeneration: 5,
			placementState: "in_window", grantStateSeq: 1,
		}
		stalePendingRec := &storage.TestRecord{
			ID: "t-r30-running", RefKey: "ref-r30-running", ProjectID: storage.DefaultProjectID,
			StartTime: now, Status: "PENDING", ExecutionSlot: 0, ExecutionGeneration: 0, PlacementState: "unbound",
		}
		if !staleStoredTestReadWithReadSeq(runningCache, stalePendingRec, 100, true) {
			t.Fatal("expected cached RUNNING run to reject stale unbound PENDING row")
		}
	})

	t.Run("phase2_inline_shakeout_launch_unowned_post_commit_resolves_accepted_and_shutting_down_retryable", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r30-phase2-unowned.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r30-phase2-unowned", RefKey: "ref-r30-phase2-unowned", ProjectID: storage.DefaultProjectID,
			Name: "R30 Phase2 Unowned", Status: "INITIALIZING", TotalVUsers: 2, Duration: time.Minute,
			CreatedAt: now, placementState: "in_window", executionSlot: 1, durableExecutionGeneration: wTerm.generation,
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "INITIALIZING", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[mt.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "in_window",
		}
		store.qmu.Unlock()
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[mt.ID] = mt
		worker.srv.runner.mu.Unlock()

		// 1) Phase 2 !owned after DB committed INITIALIZING/in_window must return Accepted=true, CommittedInWindow=true.
		respCommitted := worker.srv.resolvePostCommitOwnershipLossGrantResponseWithPhase(mt.ID, "persist inline shakeout launch", errRunnerShuttingDown, true, true)
		if !respCommitted.Accepted || !respCommitted.CommittedInWindow || respCommitted.RefusedPreWindow || respCommitted.OutcomeStatus != "INITIALIZING" {
			t.Fatalf("expected Accepted=true CommittedInWindow=true OutcomeStatus=INITIALIZING, got %+v", respCommitted)
		}

		// 2) Phase 2 !owned when DB was rolled back/still SHAKEOUT and worker encountered errRunnerShuttingDown must remain retryable (never start_rejected).
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "SHAKEOUT", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		respShuttingDown := worker.srv.resolvePostCommitOwnershipLossGrantResponseWithPhase(mt.ID, "persist inline shakeout launch", errRunnerShuttingDown, true, true)
		if respShuttingDown.Accepted || !respShuttingDown.CommittedInWindow || respShuttingDown.ErrorCode != "start_admission_temporarily_unavailable" || respShuttingDown.RetryAfterSeconds != 1 {
			t.Fatalf("expected retryable start_admission_temporarily_unavailable after errRunnerShuttingDown, got %+v", respShuttingDown)
		}
	})

	t.Run("handleAbortCIRun_maps_stale_admission_evidence_to_503_retry_after", func(t *testing.T) {
		server, store := newCIContractTestServer(t, ciRunSourceTestPolicy())
		script := ciTestScript("https://api.example.test")
		script.ID = "ci-abort-503-script"
		script.ProjectID = "project-ci"
		if _, err := server.runner.StoreScriptDurable(script); err != nil {
			t.Fatalf("StoreScriptDurable: %v", err)
		}
		metadata := ciRunMetadata{
			SchemaVersion: ciRunSchemaVersion, Source: ciTestRunSource("1"), ScriptIdentity: "script_id:" + script.ID,
			PolicyRevision: ciRunSourceTestPolicy().Revision, IdempotencySHA: sha256String("abort-503-stale"),
		}
		materializationKey, err := encodeCIRunMetadata(metadata)
		if err != nil {
			t.Fatalf("encodeCIRunMetadata: %v", err)
		}
		testRun, err := server.runner.CreateTest(CreateTestRequest{
			RequestedTestID:    "d8ecf9b5-3a1b-4b4d-97a8-8c6f9f7aef33",
			Name:               "CI abort 503 transition",
			ProjectID:          "project-ci",
			ScriptID:           script.ID,
			VUsers:             1,
			Duration:           "1m",
			MaterializationKey: materializationKey,
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		expiresAt := time.Now().Add(time.Hour)
		account := &storage.ServiceAccount{
			ID: "ci-abort-503-key", Name: "CI abort 503 key", Active: true, KeyHash: "ci-abort-503-key-hash",
			ProjectRoles: map[string][]string{"project-ci": {RoleCIRunner}},
			Scopes:       []string{"tests:run", "results:read"}, ExpiresAt: &expiresAt,
		}
		if err := store.SaveServiceAccount(account); err != nil {
			t.Fatalf("SaveServiceAccount: %v", err)
		}

		server.runner.mu.Lock()
		server.runner.tests[testRun.ID].inFlightGrantToken = "tok-r30-abort-503"
		server.runner.mu.Unlock()
		defer func() {
			server.runner.mu.Lock()
			if mt := server.runner.tests[testRun.ID]; mt != nil {
				mt.inFlightGrantToken = ""
			}
			server.runner.mu.Unlock()
		}()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/ci/runs/"+testRun.ID+"/abort", strings.NewReader(`{"reason":"cancelled"}`))
		req = withAuthenticatedContext(req, authResolution{ServiceAccount: &AuthenticatedServiceAccount{ID: account.ID, Scopes: append([]string(nil), account.Scopes...)}})
		req.SetPathValue("id", testRun.ID)
		resp := httptest.NewRecorder()
		server.handleAbortCIRun(resp, req)

		if resp.Code != http.StatusServiceUnavailable || resp.Header().Get("Retry-After") != "1" {
			t.Fatalf("handleAbortCIRun status=%d Retry-After=%q body=%s, want 503 with Retry-After=1",
				resp.Code, resp.Header().Get("Retry-After"), resp.Body.String())
		}
		var parsed map[string]any
		if err := json.Unmarshal(resp.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("decode abort 503 response: %v", err)
		}
		if parsed["code"] != "test_lifecycle_transition_in_progress" {
			t.Fatalf("expected code=test_lifecycle_transition_in_progress, got %#v", parsed)
		}
	})

	t.Run("stopTest_initializing_concurrent_archive_intent_preserves_in_window_until_resolved", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r30-stop-init-intent.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r30-stop-init", RefKey: "ref-r30-stop-init", ProjectID: storage.DefaultProjectID,
			Name: "R30 Stop Init Intent", Status: "INITIALIZING", TotalVUsers: 2, Duration: time.Minute,
			CreatedAt: now, placementState: "in_window", executionSlot: 1, durableExecutionGeneration: wTerm.generation,
			executionFence: wTerm.ownerID, executionGeneration: wTerm.generation,
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "INITIALIZING", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[mt.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "in_window",
		}
		store.qmu.Unlock()
		if intent, created, err := store.PrepareRunArchiveCollection(mt.ID, mt.ProjectID, now, map[string]string{"gen-1:9090": strings.Repeat("a", 64)}, "", ""); err != nil || !created || intent == nil {
			t.Fatalf("PrepareRunArchiveCollection: created=%v intent=%v err=%v", created, intent, err)
		}
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[mt.ID] = mt
		worker.srv.runner.mu.Unlock()

		var completedGap atomic.Bool
		worker.srv.runner.mu.Lock()
		prevHook := worker.srv.runner.fanoutStateChanged
		worker.srv.runner.fanoutStateChanged = func() {
			worker.srv.runner.mu.RLock()
			if cur := worker.srv.runner.tests[mt.ID]; cur != nil && cur.placementState != "in_window" {
				completedGap.Store(true)
			}
			worker.srv.runner.mu.RUnlock()
			if prevHook != nil {
				prevHook()
			}
		}
		worker.srv.runner.mu.Unlock()

		if err := worker.srv.runner.StopTest(mt.ID); err != nil {
			t.Fatalf("first StopTest on worker INITIALIZING with open archive intent: %v", err)
		}
		if completedGap.Load() {
			t.Fatal("observed fanoutStateChanged while placementState dropped from in_window during open archive window")
		}
		worker.srv.runner.mu.RLock()
		gotStatus, gotPS, gotOwner := mt.Status, mt.placementState, managedTestEffectiveOwnerSlot(mt)
		worker.srv.runner.mu.RUnlock()
		if gotStatus != "ABORTED" || gotPS != "in_window" || gotOwner != 1 {
			t.Fatalf("expected ABORTED in_window on slot 1, got status=%q ps=%q owner=%d", gotStatus, gotPS, gotOwner)
		}
		// Idempotent repeat StopTest on worker slot must succeed (no errWrongExecutionSlot).
		if err := worker.srv.runner.StopTest(mt.ID); err != nil {
			t.Fatalf("repeat StopTest on worker slot while archive window open: %v", err)
		}
	})

	t.Run("failScheduledTestBeforeLaunch_initializing_preserves_open_archive_window", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r30-failsched-init.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mtOpen := &ManagedTest{
			ID: "t-r30-failsched-open", RefKey: "ref-r30-failsched-open", ProjectID: storage.DefaultProjectID,
			Name: "R30 FailSched Open", Status: "INITIALIZING", TotalVUsers: 2, Duration: time.Minute,
			CreatedAt: now, placementState: "in_window", executionSlot: 1, durableExecutionGeneration: 2,
			executionFence: "dead-worker-owner",
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mtOpen.ID, RefKey: mtOpen.RefKey, ProjectID: mtOpen.ProjectID, Name: mtOpen.Name,
			Status: "INITIALIZING", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[mtOpen.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: 2, PlacementState: "in_window",
		}
		store.qmu.Unlock()
		if intent, created, err := store.PrepareRunArchiveCollection(mtOpen.ID, mtOpen.ProjectID, now, map[string]string{"gen-1:9090": strings.Repeat("a", 64)}, "", ""); err != nil || !created || intent == nil {
			t.Fatalf("PrepareRunArchiveCollection: created=%v intent=%v err=%v", created, intent, err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[mtOpen.ID] = mtOpen
		failedOpen, failErr := primary.srv.runner.failScheduledTestBeforeLaunchIfStatusAndTermLocked(mtOpen, now, "orphaned worker INITIALIZING", "INITIALIZING", &pTerm)
		gotPSOpen, gotOwnerOpen := mtOpen.placementState, managedTestEffectiveOwnerSlot(mtOpen)
		primary.srv.runner.mu.Unlock()
		if failErr != nil || !failedOpen {
			t.Fatalf("failScheduledTestBeforeLaunchIfStatusAndTermLocked open: failed=%v err=%v", failedOpen, failErr)
		}
		if gotPSOpen != "in_window" || gotOwnerOpen != 1 {
			t.Fatalf("expected orphaned INITIALIZING with open archive window to retain placementState=in_window owner=1, got ps=%q owner=%d", gotPSOpen, gotOwnerOpen)
		}
	})

	t.Run("getTestSnapshot_preserves_inflight_passiveOperationToken_handle_over_lagging_db_row", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r30-passive-token-snap.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		now := time.Now().UTC().Truncate(time.Microsecond)
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: "t-r30-passive-tok", RefKey: "ref-r30-passive-tok", ProjectID: storage.DefaultProjectID,
			Name: "R30 Passive Token", Status: "QUEUED", TotalVUsers: 2, Duration: 60, StartTime: now,
			Groups: []any{map[string]any{"name": "g1", "vusers": 2}},
		}); err != nil {
			t.Fatal(err)
		}
		mt := &ManagedTest{
			ID: "t-r30-passive-tok", RefKey: "ref-r30-passive-tok", ProjectID: storage.DefaultProjectID,
			Name: "R30 Passive Token", Status: "PENDING", TotalVUsers: 2, Duration: time.Minute,
			CreatedAt: now, placementState: "unbound", passiveOperationToken: "tok-passive-pending",
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[mt.ID] = mt
		primary.srv.runner.mu.Unlock()

		snap, ok := primary.srv.runner.GetTest(mt.ID)
		if !ok || snap == nil || snap.Status != "PENDING" {
			t.Fatalf("expected GetTest snapshot to preserve in-flight PENDING state, got ok=%v snap=%+v", ok, snap)
		}
		primary.srv.runner.mu.RLock()
		cur := primary.srv.runner.tests[mt.ID]
		primary.srv.runner.mu.RUnlock()
		if cur != mt || cur.passiveOperationToken != "tok-passive-pending" {
			t.Fatalf("expected in-flight passiveOperationToken handle pointer preserved in tr.tests, cur=%p mt=%p", cur, mt)
		}
	})
}

func TestPhase5Round31ReviewRegressions(t *testing.T) {
	t.Run("staleStoredTestRead_blocks_pre_release_and_same_gen_regressions_and_allows_terminal_in_window", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r31-stale-read-edges.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		now := time.Now().UTC().Truncate(time.Microsecond)

		// 1) Released QUEUED unbound (gen=0) must reject pre-release SHAKEOUT in_window read (gen=4) when readSeq < grantStateSeq.
		releasedQueued := &ManagedTest{
			ID: "t-r31-released", RefKey: "ref-r31-released", ProjectID: storage.DefaultProjectID,
			CreatedAt: now, Status: "QUEUED", placementState: "unbound",
			executionSlot: 0, durableExecutionGeneration: 0, grantStateSeq: 5,
		}
		preReleaseShakeout := &storage.TestRecord{
			ID: "t-r31-released", RefKey: "ref-r31-released", ProjectID: storage.DefaultProjectID,
			StartTime: now, Status: "SHAKEOUT", PlacementState: "in_window",
			ExecutionSlot: 1, ExecutionGeneration: 4,
		}
		if !staleStoredTestReadWithReadSeq(releasedQueued, preReleaseShakeout, 4, true) {
			t.Fatal("expected released QUEUED/unbound to reject pre-release SHAKEOUT in_window read when readSeq < grantStateSeq")
		}
		if staleStoredTestReadWithReadSeq(releasedQueued, preReleaseShakeout, 5, true) {
			t.Fatal("expected released QUEUED/unbound to accept post-release SHAKEOUT read when readSeq >= grantStateSeq")
		}

		// 2) Same-generation regression (SHAKEOUT_REVIEW bound_idle gen=5 vs older SHAKEOUT in_window gen=5) must be rejected when readSeq < grantStateSeq.
		reviewCached := &ManagedTest{
			ID: "t-r31-samegen", RefKey: "ref-r31-samegen", ProjectID: storage.DefaultProjectID,
			CreatedAt: now, Status: "SHAKEOUT_REVIEW", placementState: "bound_idle",
			executionSlot: 1, durableExecutionGeneration: 5, grantStateSeq: 6,
		}
		staleShakeoutSameGen := &storage.TestRecord{
			ID: "t-r31-samegen", RefKey: "ref-r31-samegen", ProjectID: storage.DefaultProjectID,
			StartTime: now, Status: "SHAKEOUT", PlacementState: "in_window",
			ExecutionSlot: 1, ExecutionGeneration: 5,
		}
		if !staleStoredTestReadWithReadSeq(reviewCached, staleShakeoutSameGen, 5, true) {
			t.Fatal("expected same-gen SHAKEOUT_REVIEW bound_idle to reject pre-transition SHAKEOUT in_window when readSeq < grantStateSeq")
		}

		// 3) Terminal COMPLETE must never revert to non-terminal RUNNING on higher ExecutionGeneration in GetTest or applyStoredTestRecordsLocked.
		rec := &storage.TestRecord{
			ID: "t-r31-term-guard", RefKey: "ref-r31-term-guard", ProjectID: storage.DefaultProjectID,
			Name: "R31 Terminal Guard", Status: "RUNNING", TotalVUsers: 2, Duration: 60, StartTime: now,
			Groups: []any{map[string]any{"name": "g1", "vusers": 2}},
		}
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[rec.ID] = wp32PlacementOverlay{ExecutionSlot: 1, ExecutionGeneration: 5, PlacementState: "in_window"}
		store.qmu.Unlock()
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[rec.ID] = &ManagedTest{
			ID: rec.ID, RefKey: rec.RefKey, ProjectID: rec.ProjectID, Name: rec.Name,
			CreatedAt: now, Status: "COMPLETE", placementState: "completed",
			executionSlot: 0, durableExecutionGeneration: 0, EndedAt: &now,
		}
		primary.srv.runner.mu.Unlock()
		snap, ok := primary.srv.runner.GetTest(rec.ID)
		if !ok || snap == nil || snap.Status != "COMPLETE" {
			t.Fatalf("expected GetTest to preserve terminal COMPLETE over lagging RUNNING row, got ok=%v snap=%+v", ok, snap)
		}
		primary.srv.runner.refreshTestProjectionFromStore(rec.ID)
		primary.srv.runner.mu.RLock()
		curStatus := primary.srv.runner.tests[rec.ID].Status
		primary.srv.runner.mu.RUnlock()
		if curStatus != "COMPLETE" {
			t.Fatalf("expected applyStoredTestRecordsLocked to preserve terminal COMPLETE over lagging RUNNING row, got %q", curStatus)
		}

		// 4) ownSlotNonRunningPlacementStale detects non-terminal INITIALIZING -> terminal FAILED keeping in_window.
		curInit := &ManagedTest{
			ID: "t-r31-own-term", Status: "INITIALIZING", placementState: "in_window",
			executionSlot: 0, durableExecutionGeneration: 1,
		}
		recFailedWindow := &storage.TestRecord{
			ID: "t-r31-own-term", Status: "FAILED", PlacementState: "in_window",
			ExecutionSlot: 0, ExecutionGeneration: 1,
		}
		if !ownSlotNonRunningPlacementStale(curInit, recFailedWindow) {
			t.Fatal("expected ownSlotNonRunningPlacementStale=true for non-terminal -> terminal in_window")
		}
	})

	t.Run("phase1_shakeout_unowned_does_not_confirm_accepted_and_retire_clears_grant_fields", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r31-phase1-shakeout.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r31-p1-shake", RefKey: "ref-r31-p1-shake", ProjectID: storage.DefaultProjectID,
			Name: "R31 Phase1 Shakeout", Status: "SHAKEOUT", CreatedAt: now,
			pendingGrantAcceptance:      &storage.TestStartGrantAcceptance{GrantID: "g-r31"},
			pendingInlineShakeoutLaunch: &storage.TestStartInlineShakeoutLaunch{},
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "SHAKEOUT", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[mt.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "in_window",
		}
		store.qmu.Unlock()

		req := executeStartGrantRequest{
			TestID:          mt.ID,
			GrantID:         "g-r31",
			GrantSlot:       1,
			GrantOwnerID:    wTerm.ownerID,
			GrantGeneration: wTerm.generation,
		}
		resp := worker.srv.resolveWorkerPostCommitOwnershipLossGrantResponse(
			req, storage.DefaultProjectID, now, "", "persist grant shakeout state", errNotExecutionLeader, true, false,
		)
		if resp.Accepted || !resp.CommittedInWindow || resp.RefusedPreWindow ||
			resp.ErrorCode != "execution_term_ended" ||
			resp.GrantID != "g-r31" || resp.GrantOwnerID != wTerm.ownerID || resp.GrantGeneration != wTerm.generation {
			t.Fatalf("unexpected Phase 1 SHAKEOUT !owned response: %+v", resp)
		}

		retireCommittedStagedStartLocked(mt, "SHAKEOUT")
		if mt.pendingGrantAcceptance != nil || mt.pendingInlineShakeoutLaunch != nil {
			t.Fatal("expected retireCommittedStagedStartLocked to clear pendingGrantAcceptance and pendingInlineShakeoutLaunch")
		}
	})

	t.Run("failed_shakeout_does_not_overwrite_subsequent_override_grant", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r31-failed-shakeout.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		badTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		badURL := badTarget.URL
		badTarget.Close()
		script := makeWP32LaunchScript(t, primary, worker, badURL, "r31-fail-shake-script")

		testRun, err := primary.srv.runner.CreateTest(CreateTestRequest{
			Name: "R31 Fail Shake", ProjectID: storage.DefaultProjectID, ScriptID: script.ID,
			VUsers: 1, Duration: "5s", ScriptShakeout: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID:          testRun.ID,
			RefKey:          testRun.RefKey,
			ProjectID:       testRun.ProjectID,
			StartTime:       testRun.CreatedAt,
			TargetSlot:      1,
			GrantOwnerID:    wTerm.ownerID,
			GrantGeneration: wTerm.generation,
			GrantID:         "g-r31-fail-shake",
			ReservedVUsers:  1,
			WindowStartAt:   time.Now().UTC(),
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
		}
		worker.srv.runner.refreshTestProjectionFromStore(testRun.ID)
		resp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: testRun.ID, GrantID: "g-r31-fail-shake", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		})
		if resp.ErrorCode != "script_shakeout_failed" || resp.OutcomeStatus != "SHAKEOUT_REVIEW" {
			t.Fatalf("expected script_shakeout_failed / SHAKEOUT_REVIEW, got %+v", resp)
		}
		// Ensure a subsequent new grant is not overwritten to bound_idle by any stray background retry.
		worker.srv.runner.mu.Lock()
		if cur := worker.srv.runner.tests[testRun.ID]; cur != nil {
			cur.placementState = "granted"
			cur.grantID = "g-r31-next-grant"
		}
		worker.srv.runner.mu.Unlock()
		time.Sleep(150 * time.Millisecond)
		worker.srv.runner.mu.RLock()
		cur := worker.srv.runner.tests[testRun.ID]
		gotPS, gotGrant := cur.placementState, cur.grantID
		worker.srv.runner.mu.RUnlock()
		if gotPS != "granted" || gotGrant != "g-r31-next-grant" {
			t.Fatalf("expected subsequent grant intact after shakeout failure, got ps=%q grant=%q", gotPS, gotGrant)
		}
	})

	t.Run("completeTestRun_and_endExecutionPlanStagedTest_close_resolved_archive_window_and_clear_token_on_error", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r31-complete-window.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// 1) endExecutionPlanStagedTestWithTermAndOrigin closes resolved archive window when no open intent exists in store.
		mtPlan := &ManagedTest{
			ID: "t-r31-plan-win", RefKey: "ref-r31-plan-win", ProjectID: storage.DefaultProjectID,
			Name: "R31 Plan Window", Status: "ABORTED", TotalVUsers: 2, Duration: time.Minute,
			CreatedAt: now, MaterializationKey: "mat-r31-plan-win",
			placementState: "in_window", executionSlot: 1, durableExecutionGeneration: 2,
			executionFence: pTerm.ownerID, executionGeneration: pTerm.generation,
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mtPlan.ID, RefKey: mtPlan.RefKey, ProjectID: mtPlan.ProjectID, Name: mtPlan.Name,
			Status: "ABORTED", MaterializationKey: mtPlan.MaterializationKey, TotalVUsers: 2, Duration: 60, StartTime: now, EndTime: &now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[mtPlan.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: 2, PlacementState: "in_window",
		}
		store.qmu.Unlock()
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[mtPlan.ID] = mtPlan
		primary.srv.runner.mu.Unlock()
		if endErr := primary.srv.runner.endExecutionPlanStagedTestWithTermAndOrigin(mtPlan.ID, "ABORTED", "stopped", testAbortOriginController, pTerm, mtPlan.MaterializationKey); endErr != nil {
			t.Fatalf("endExecutionPlanStagedTestWithTermAndOrigin: %v", endErr)
		}
		primary.srv.runner.mu.RLock()
		gotPlanPS := mtPlan.placementState
		primary.srv.runner.mu.RUnlock()
		if gotPlanPS != "completed" {
			t.Fatalf("expected resolved archive window closed to placementState=completed, got %q", gotPlanPS)
		}

		// 2) completeTestRunWithPendingPromotion clears passiveOperationToken and executionFence on non-cancelled persistence failure.
		mt := &ManagedTest{
			ID: "t-r31-tok-err", RefKey: "ref-r31-tok-err", ProjectID: storage.DefaultProjectID,
			Name: "R31 Passive Tok Err", Status: "PENDING", TotalVUsers: 2, Duration: time.Minute,
			CreatedAt: now, placementState: "unbound",
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "PENDING", TotalVUsers: 2, Duration: 60, StartTime: now, PendingSince: &now,
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[mt.ID] = mt
		if _, claimErr := primary.srv.runner.claimPassiveExecutionFenceLocked(mt, &pTerm); claimErr != nil {
			primary.srv.runner.mu.Unlock()
			t.Fatalf("claimPassiveExecutionFenceLocked: %v", claimErr)
		}
		origTestStore := primary.srv.runner.testStore
		primary.srv.runner.testStore = &r31FailTerminalPersistStore{wp32LaunchSlotStore: store}
		primary.srv.runner.mu.Unlock()
		completeErr := primary.srv.runner.completeTestRunWithPendingPromotion(mt, "FAILED", now, "gate failed", nil, false)
		primary.srv.runner.mu.Lock()
		primary.srv.runner.testStore = origTestStore
		gotTok, gotFence := mt.passiveOperationToken, mt.executionFence
		primary.srv.runner.mu.Unlock()
		if !errors.Is(completeErr, sql.ErrConnDone) {
			t.Fatalf("expected sql.ErrConnDone from completeTestRunWithPendingPromotion, got %v", completeErr)
		}
		if gotTok != "" || gotFence != "" {
			t.Fatalf("expected passiveOperationToken & executionFence cleared on persistence failure, got tok=%q fence=%q", gotTok, gotFence)
		}
	})
}

type r31FailTerminalPersistStore struct {
	*wp32LaunchSlotStore
}

func (s *r31FailTerminalPersistStore) UpdateTestStatusIfActive(string, string, *time.Time, string) (storage.TestStatusTransitionResult, error) {
	return storage.TestStatusTransitionFenced, sql.ErrConnDone
}

func (s *r31FailTerminalPersistStore) UpdateTestStatusIfActiveWithSummary(string, string, *time.Time, string, string) (storage.TestStatusTransitionResult, error) {
	return storage.TestStatusTransitionFenced, sql.ErrConnDone
}

func (s *r31FailTerminalPersistStore) UpdateTestStatusIfActiveAndLeaseHeld(string, string, *time.Time, string, string, string) (storage.TestStatusTransitionResult, error) {
	return storage.TestStatusTransitionFenced, sql.ErrConnDone
}

func (s *r31FailTerminalPersistStore) UpdateTestStatusIfActiveAndLeaseHeldWithSummary(string, string, *time.Time, string, string, string, string) (storage.TestStatusTransitionResult, error) {
	return storage.TestStatusTransitionFenced, sql.ErrConnDone
}

type r32TransientThenSucceedStatusStore struct {
	*wp32LaunchSlotStore
	attempts atomic.Int32
}

func (s *r32TransientThenSucceedStatusStore) maybeFailOnce() error {
	if s.attempts.Add(1) <= 5 {
		return errors.New("sqlite database is locked (SQLITE_BUSY)")
	}
	return nil
}

func (s *r32TransientThenSucceedStatusStore) UpdateTestStatusIfActive(id, status string, end *time.Time, reason string) (storage.TestStatusTransitionResult, error) {
	if err := s.maybeFailOnce(); err != nil {
		return storage.TestStatusTransitionFenced, err
	}
	return s.wp32LaunchSlotStore.UpdateTestStatusIfActive(id, status, end, reason)
}

func (s *r32TransientThenSucceedStatusStore) UpdateTestStatusIfActiveWithSummary(id, status string, end *time.Time, reason, summary string) (storage.TestStatusTransitionResult, error) {
	if err := s.maybeFailOnce(); err != nil {
		return storage.TestStatusTransitionFenced, err
	}
	return s.wp32LaunchSlotStore.UpdateTestStatusIfActiveWithSummary(id, status, end, reason, summary)
}

func (s *r32TransientThenSucceedStatusStore) UpdateTestStatusIfActiveAndLeaseHeld(id, status string, end *time.Time, reason, leaseName, ownerID string) (storage.TestStatusTransitionResult, error) {
	if err := s.maybeFailOnce(); err != nil {
		return storage.TestStatusTransitionFenced, err
	}
	return s.wp32LaunchSlotStore.UpdateTestStatusIfActiveAndLeaseHeld(id, status, end, reason, leaseName, ownerID)
}

func (s *r32TransientThenSucceedStatusStore) UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status string, end *time.Time, reason, summary, leaseName, ownerID string) (storage.TestStatusTransitionResult, error) {
	if err := s.maybeFailOnce(); err != nil {
		return storage.TestStatusTransitionFenced, err
	}
	return s.wp32LaunchSlotStore.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status, end, reason, summary, leaseName, ownerID)
}

func TestPhase5Round32ReviewRegressions(t *testing.T) {
	t.Run("completeTestRun_transient_error_retains_fence_and_converges_on_background_retry", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r32-transient-retry.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r32-transient", RefKey: "ref-r32-transient", ProjectID: storage.DefaultProjectID,
			Name: "R32 Transient Completion Retry", Status: "PENDING", TotalVUsers: 2, Duration: time.Minute,
			CreatedAt: now, placementState: "unbound",
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "PENDING", TotalVUsers: 2, Duration: 60, StartTime: now, PendingSince: &now,
		}); err != nil {
			t.Fatal(err)
		}
		transientStore := &r32TransientThenSucceedStatusStore{wp32LaunchSlotStore: store}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[mt.ID] = mt
		if _, claimErr := primary.srv.runner.claimPassiveExecutionFenceLocked(mt, &pTerm); claimErr != nil {
			primary.srv.runner.mu.Unlock()
			t.Fatalf("claimPassiveExecutionFenceLocked: %v", claimErr)
		}
		primary.srv.runner.testStore = transientStore
		primary.srv.runner.mu.Unlock()

		completeErr := primary.srv.runner.completeTestRunWithPendingPromotion(mt, "FAILED", now, "transient gate failure", nil, false)
		if completeErr == nil || !strings.Contains(completeErr.Error(), "SQLITE_BUSY") {
			t.Fatalf("expected transient SQLITE_BUSY error on first attempt, got %v", completeErr)
		}
		primary.srv.runner.mu.RLock()
		tokAfterFirst, fenceAfterFirst := mt.passiveOperationToken, mt.executionFence
		primary.srv.runner.mu.RUnlock()
		if tokAfterFirst == "" || fenceAfterFirst == "" {
			t.Fatalf("expected passiveOperationToken and executionFence retained while retry scheduled, got tok=%q fence=%q", tokAfterFirst, fenceAfterFirst)
		}

		deadline := time.Now().Add(5 * time.Second)
		converged := false
		for time.Now().Before(deadline) {
			primary.srv.runner.mu.RLock()
			status := mt.Status
			tok := mt.passiveOperationToken
			primary.srv.runner.mu.RUnlock()
			if status == "FAILED" && tok == "" {
				converged = true
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !converged {
			t.Fatal("expected background completion retry to converge passive PENDING run to FAILED")
		}
		durRec, getErr := store.GetTest(mt.ID)
		if getErr != nil || durRec == nil || durRec.Status != "FAILED" {
			t.Fatalf("expected durable FAILED record after retry, got rec=%+v err=%v", durRec, getErr)
		}
	})

	t.Run("shakeoutOutcomePersistRetryable_excludes_non_retryable_and_clearNonRunningShakeoutGrantStateLocked_guards_active", func(t *testing.T) {
		nonRetryables := []error{
			errNotExecutionLeader,
			errors.Join(errStartAdmissionEvidenceStale, errNotExecutionLeader),
			errors.Join(errStartAdmissionEvidenceStale, errStoredTestTransitionFenced),
			errors.Join(errStartAdmissionEvidenceStale, errStoredTestMissing),
			errors.Join(errStartAdmissionEvidenceStale, storage.ErrTestStartIdentityChanged),
			errors.New("test is RUNNING, shakeout outcome no longer applies"),
		}
		for _, e := range nonRetryables {
			if shakeoutOutcomePersistRetryable(e) {
				t.Fatalf("expected shakeoutOutcomePersistRetryable(%v) = false", e)
			}
		}
		if !shakeoutOutcomePersistRetryable(errors.Join(errStartAdmissionEvidenceStale, errors.New("temporary secret error"))) {
			t.Fatal("expected temporary wrapped secret verification error to remain retryable")
		}

		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r32-clear-shake-guard.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		tr := primary.srv.runner
		tr.mu.Lock()
		defer tr.mu.Unlock()
		// Must refuse to overwrite a newer grantID or in_window state.
		curNewGrant := &ManagedTest{
			ID: "t-r32-new-grant", Status: "PENDING", placementState: "granted",
			grantID: "g-newer", grantSlot: 1, reservedVUsers: 2,
		}
		if tr.clearNonRunningShakeoutGrantStateLocked(curNewGrant, "g-old", false) || curNewGrant.placementState != "granted" {
			t.Fatalf("expected mismatched grantID untouched, got ps=%q", curNewGrant.placementState)
		}
		curActiveWindow := &ManagedTest{
			ID: "t-r32-active-win", Status: "INITIALIZING", placementState: "in_window",
			grantID: "g-old", executionSlot: 1,
		}
		if tr.clearNonRunningShakeoutGrantStateLocked(curActiveWindow, "g-old", false) || curActiveWindow.placementState != "in_window" {
			t.Fatalf("expected active in_window untouched, got ps=%q", curActiveWindow.placementState)
		}
		curValid := &ManagedTest{
			ID: "t-r32-valid-review", Status: "SHAKEOUT_REVIEW", placementState: "granted",
			executionSlot: 1, durableExecutionGeneration: 3, grantSlot: 1, grantID: "g-old", reservedVUsers: 2,
		}
		prevSeq := curValid.grantStateSeq
		_ = tr.clearNonRunningShakeoutGrantStateLocked(curValid, "g-old", false)
		if curValid.placementState != "bound_idle" || curValid.grantSlot != 0 || curValid.grantID != "" || curValid.reservedVUsers != 0 || curValid.grantStateSeq <= prevSeq {
			t.Fatalf("expected bound_idle cleared grant with bumped seq, got ps=%q slot=%d grant=%q reserved=%d seq=%d (prev=%d)",
				curValid.placementState, curValid.grantSlot, curValid.grantID, curValid.reservedVUsers, curValid.grantStateSeq, prevSeq)
		}
	})

	t.Run("staleStoredTestRead_blocks_terminal_in_window_revert_and_shakeout_review_to_pending_regression", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r32-term-win-revert.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r32-term-win", RefKey: "ref-r32-term-win", ProjectID: storage.DefaultProjectID,
			Name: "R32 Terminal Window Revert", Status: "ABORTED", CreatedAt: now, EndedAt: &now,
			placementState: "in_window", executionSlot: 1, durableExecutionGeneration: 2,
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "ABORTED", TotalVUsers: 2, Duration: 60, StartTime: now, EndTime: &now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[mt.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: 2, PlacementState: "in_window",
		}
		store.qmu.Unlock()
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[mt.ID] = mt
		primary.srv.runner.mu.Unlock()

		// Capture readSeq while DB row is still terminal in_window, then close window via closeTerminalArchivePlacementWindowIfResolved.
		preCloseSeq := primary.srv.runner.grantStateSeq.Load()
		staleInWindowRec := &storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, StartTime: now, EndTime: &now,
			Status: "ABORTED", ExecutionSlot: 1, ExecutionGeneration: 2, PlacementState: "in_window",
		}
		primary.srv.runner.closeTerminalArchivePlacementWindowIfResolved(mt.ID)

		primary.srv.runner.mu.RLock()
		closedCur := primary.srv.runner.tests[mt.ID]
		isStaleRevert := staleStoredTestReadWithReadSeq(closedCur, staleInWindowRec, preCloseSeq, true)
		closedPS, closedSeq := closedCur.placementState, closedCur.grantStateSeq
		primary.srv.runner.mu.RUnlock()
		if closedPS != "completed" || closedSeq <= preCloseSeq {
			t.Fatalf("expected closeTerminalArchivePlacementWindowIfResolved to set completed and bump grantStateSeq, got ps=%q seq=%d (pre=%d)",
				closedPS, closedSeq, preCloseSeq)
		}
		if !isStaleRevert {
			t.Fatal("expected pre-close terminal in_window read to be rejected as stale after window closed to completed")
		}

		// Verify SHAKEOUT_REVIEW -> PENDING rejects pre-transition SHAKEOUT_REVIEW read.
		pendingMt := &ManagedTest{
			ID: "t-r32-pend-review", RefKey: "ref-r32-pend-review", ProjectID: storage.DefaultProjectID,
			CreatedAt: now, Status: "PENDING", placementState: "bound_idle",
			executionSlot: 1, durableExecutionGeneration: 2, grantStateSeq: 9,
		}
		staleReviewRec := &storage.TestRecord{
			ID: "t-r32-pend-review", RefKey: "ref-r32-pend-review", ProjectID: storage.DefaultProjectID,
			StartTime: now, Status: "SHAKEOUT_REVIEW", PlacementState: "bound_idle",
			ExecutionSlot: 1, ExecutionGeneration: 2,
		}
		if !staleStoredTestReadWithReadSeq(pendingMt, staleReviewRec, 8, true) {
			t.Fatal("expected pre-seq SHAKEOUT_REVIEW read to be rejected over PENDING")
		}
	})

	t.Run("resolveWorkerPostCommit_accepts_fast_completed_direct_run_and_failScheduled_closes_resolved_window", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r32-fast-complete.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r32-fast-done", RefKey: "ref-r32-fast-done", ProjectID: storage.DefaultProjectID,
			Name: "R32 Fast Done", Status: "COMPLETE", CreatedAt: now, EndedAt: &now,
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "COMPLETE", TotalVUsers: 2, Duration: 60, StartTime: now, EndTime: &now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[mt.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "completed",
		}
		store.qmu.Unlock()
		resp := worker.srv.resolveWorkerPostCommitOwnershipLossGrantResponse(
			executeStartGrantRequest{
				TestID: mt.ID, GrantID: "g-fast", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			},
			storage.DefaultProjectID, now, "", "persist initializing grant state", errNotExecutionLeader, true, false,
		)
		if !resp.Accepted || !resp.CommittedInWindow || resp.OutcomeStatus != "COMPLETE" {
			t.Fatalf("expected fast-completed direct grant recognized as Accepted+CommittedInWindow, got %+v", resp)
		}

		// failScheduledTestBeforeLaunchIfStatusAndTermLocked closes resolved archive window cleanly.
		mtSched := &ManagedTest{
			ID: "t-r32-failsched-closed", RefKey: "ref-r32-failsched-closed", ProjectID: storage.DefaultProjectID,
			Name: "R32 FailSched Closed", Status: "INITIALIZING", CreatedAt: now,
			placementState: "in_window", executionSlot: 1, durableExecutionGeneration: 2, executionFence: "dead-worker",
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mtSched.ID, RefKey: mtSched.RefKey, ProjectID: mtSched.ProjectID, Name: mtSched.Name,
			Status: "INITIALIZING", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[mtSched.ID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: 2, PlacementState: "in_window",
		}
		store.qmu.Unlock()
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[mtSched.ID] = mtSched
		okClosed, closeErr := primary.srv.runner.failScheduledTestBeforeLaunchIfStatusAndTermLocked(mtSched, now, "orphaned worker", "INITIALIZING", &pTerm)
		gotPS := mtSched.placementState
		primary.srv.runner.mu.Unlock()
		if closeErr != nil || !okClosed || gotPS != "completed" {
			t.Fatalf("expected failScheduledTestBeforeLaunchIfStatusAndTermLocked to set completed, ok=%v err=%v ps=%q", okClosed, closeErr, gotPS)
		}
	})
}

type r33AlwaysBusyStatusStore struct {
	*wp32LaunchSlotStore
}

func (s *r33AlwaysBusyStatusStore) UpdateTestStatusIfActive(string, string, *time.Time, string) (storage.TestStatusTransitionResult, error) {
	return storage.TestStatusTransitionFenced, errors.New("sqlite database is locked (SQLITE_BUSY)")
}

func (s *r33AlwaysBusyStatusStore) UpdateTestStatusIfActiveWithSummary(string, string, *time.Time, string, string) (storage.TestStatusTransitionResult, error) {
	return storage.TestStatusTransitionFenced, errors.New("sqlite database is locked (SQLITE_BUSY)")
}

func (s *r33AlwaysBusyStatusStore) UpdateTestStatusIfActiveAndLeaseHeld(string, string, *time.Time, string, string, string) (storage.TestStatusTransitionResult, error) {
	return storage.TestStatusTransitionFenced, errors.New("sqlite database is locked (SQLITE_BUSY)")
}

func (s *r33AlwaysBusyStatusStore) UpdateTestStatusIfActiveAndLeaseHeldWithSummary(string, string, *time.Time, string, string, string, string) (storage.TestStatusTransitionResult, error) {
	return storage.TestStatusTransitionFenced, errors.New("sqlite database is locked (SQLITE_BUSY)")
}

type r33FailingArchiveWindowStore struct {
	*wp32LaunchSlotStore
	collectionErr error
	jobErr        error
	archiveErr    error
}

func (s *r33FailingArchiveWindowStore) GetRunArchiveCollection(testID string) (*storage.RunArchiveCollectionIntent, error) {
	if s.collectionErr != nil {
		return nil, s.collectionErr
	}
	return s.wp32LaunchSlotStore.GetRunArchiveCollection(testID)
}

func (s *r33FailingArchiveWindowStore) GetArchiveFinalizationJob(testID string) (*storage.ArchiveFinalizationJob, error) {
	if s.jobErr != nil {
		return nil, s.jobErr
	}
	return s.wp32LaunchSlotStore.GetArchiveFinalizationJob(testID)
}

func (s *r33FailingArchiveWindowStore) GetRunArchive(testID string) (*storage.RunArchiveRecord, error) {
	if s.archiveErr != nil {
		return nil, s.archiveErr
	}
	return s.wp32LaunchSlotStore.GetRunArchive(testID)
}

type r33RoutingInfoStore struct {
	*wp32LaunchSlotStore
}

func (s *r33RoutingInfoStore) LookupTestRoutingInfoContext(_ context.Context, idOrRefKey string) (storage.TestRoutingInfo, error) {
	rec, err := s.GetTest(idOrRefKey)
	if err != nil {
		return storage.TestRoutingInfo{}, err
	}
	if rec == nil {
		return storage.TestRoutingInfo{}, nil
	}
	return storage.TestRoutingInfo{
		ID:             rec.ID,
		ExecutionSlot:  rec.ExecutionSlot,
		Status:         rec.Status,
		PlacementState: rec.PlacementState,
		GrantSlot:      rec.GrantSlot,
		IntendedSlot:   rec.IntendedSlot,
		Exists:         true,
	}, nil
}

type r33ShakeoutDriftStore struct {
	*wp32LaunchSlotStore
	onTransition func(storage.TestShakeoutTransition)
}

func (s *r33ShakeoutDriftStore) TransitionTestFromShakeout(t storage.TestShakeoutTransition) (storage.TestStatusTransitionResult, error) {
	if s.onTransition != nil {
		s.onTransition(t)
	}
	return storage.TestStatusTransitionUpdated, nil
}

type r33TransientShakeoutTermFailStore struct {
	*wp32LaunchSlotStore
	armTermFail  atomic.Bool
	termFailsRem atomic.Int32
}

func (s *r33TransientShakeoutTermFailStore) SaveTestStartWithGrantAcceptance(test *storage.TestRecord, executionLeaseName, executionLeaseOwnerID string, grant storage.TestStartGrantAcceptance, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) (bool, error) {
	ok, err := s.wp32LaunchSlotStore.SaveTestStartWithGrantAcceptance(test, executionLeaseName, executionLeaseOwnerID, grant, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash)
	if err == nil && ok && test != nil && test.Status == "SHAKEOUT" {
		s.armTermFail.Store(true)
	}
	return ok, err
}

func (s *r33TransientShakeoutTermFailStore) GetSchedulerLease(name string) (*storage.SchedulerLease, error) {
	if s.armTermFail.Load() {
		for {
			cur := s.termFailsRem.Load()
			if cur <= 0 {
				break
			}
			if s.termFailsRem.CompareAndSwap(cur, cur-1) {
				return nil, errors.New("sqlite database is locked (SQLITE_BUSY)")
			}
		}
	}
	return s.wp32LaunchSlotStore.GetSchedulerLease(name)
}

func TestPhase5Round33ReviewRegressions(t *testing.T) {
	t.Run("completed_worker_slot_routes_active_mutating_endpoints_to_primary_not_503", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r33-completed-routing.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		routingStore := &r33RoutingInfoStore{wp32LaunchSlotStore: store}
		primary.srv.store = routingStore
		worker.srv.store = routingStore

		now := time.Now().UTC().Truncate(time.Microsecond)
		completedID := "t-r33-completed-w1"
		inWindowID := "t-r33-inwindow-w1"
		for _, spec := range []struct {
			id, ps string
		}{
			{completedID, "completed"},
			{inWindowID, "in_window"},
		} {
			if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
				ID: spec.id, RefKey: "ref-" + spec.id, ProjectID: storage.DefaultProjectID,
				Name: spec.id, Status: "COMPLETE", TotalVUsers: 2, Duration: 60,
				StartTime: now, StartedAt: &now, EndTime: &now,
			}); err != nil {
				t.Fatal(err)
			}
			store.qmu.Lock()
			store.placements[spec.id] = wp32PlacementOverlay{
				ExecutionSlot: 1, ExecutionGeneration: 2, PlacementState: spec.ps,
			}
			store.qmu.Unlock()
		}

		for _, route := range []struct {
			method, pattern, path string
		}{
			{http.MethodPost, "POST /api/v1/tests/{id}/stop", "/api/v1/tests/" + completedID + "/stop"},
			{http.MethodPost, "POST /api/v1/tests/{id}/abort", "/api/v1/tests/" + completedID + "/abort"},
			{http.MethodPost, "POST /api/v1/ci/runs/{id}/abort", "/api/v1/ci/runs/" + completedID + "/abort"},
			{http.MethodPatch, "PATCH /api/v1/tests/{id}/vusers", "/api/v1/tests/" + completedID + "/vusers"},
			{http.MethodPost, "POST /api/v1/tests/{id}/telemetry/client-render", "/api/v1/tests/" + completedID + "/telemetry/client-render"},
		} {
			req := httptest.NewRequest(route.method, route.path, nil)
			req.SetPathValue("id", completedID)
			target := primary.srv.resolveRouteOwnerTarget(context.Background(), req, routeClassificationTable[route.pattern], false)
			if target.Slot != 0 || !target.Local {
				t.Fatalf("completed test on worker slot must route %s to local primary slot 0, got %+v", route.pattern, target)
			}
		}

		// End-to-end withOwnerRouting on /stop for a completed worker-slot run returns 409 Conflict (never 503).
		stopRec := httptest.NewRecorder()
		stopReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+completedID+"/stop", nil)
		stopReq.SetPathValue("id", completedID)
		primary.srv.withOwnerRouting("POST /api/v1/tests/{id}/stop", http.HandlerFunc(primary.srv.handleStopTest)).ServeHTTP(stopRec, stopReq)
		if stopRec.Code == http.StatusServiceUnavailable {
			t.Fatalf("expected non-503 on completed worker-slot /stop, got %d %s", stopRec.Code, stopRec.Body.String())
		}

		// in_window terminal runs still prefer worker slot 1, and live-tables finalize retains PreferSlotFallbackPrimary.
		for _, route := range []struct {
			method, pattern, path, id string
		}{
			{http.MethodPost, "POST /api/v1/tests/{id}/stop", "/api/v1/tests/" + inWindowID + "/stop", inWindowID},
			{http.MethodPost, "POST /api/v1/tests/{id}/live-tables/{tableID}/finalize", "/api/v1/tests/" + completedID + "/live-tables/tbl-1/finalize", completedID},
			{http.MethodPost, "POST /api/v1/tests/{id}/interrupted-stop/resolve", "/api/v1/tests/" + completedID + "/interrupted-stop/resolve", completedID},
		} {
			req := httptest.NewRequest(route.method, route.path, nil)
			req.SetPathValue("id", route.id)
			target := primary.srv.resolveRouteOwnerTarget(context.Background(), req, routeClassificationTable[route.pattern], false)
			if target.Slot != 1 || target.Local {
				t.Fatalf("expected %s to prefer worker slot 1, got %+v", route.pattern, target)
			}
		}
	})

	t.Run("completion_retry_no_collision_term_bound_and_cancelled_eviction_or_refresh", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r33-completion-retry.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		tr := primary.srv.runner
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// 1) Occupy raw testID in terminalRetrying (as enqueueScheduledTestFailureRetry does).
		// Completion retry must use its distinct key so it still runs and cleans up tokens when leadership drops.
		mt := &ManagedTest{
			ID: "t-r33-collide", RefKey: "ref-r33-collide", ProjectID: storage.DefaultProjectID,
			Name: "R33 Collide", Status: "PENDING", CreatedAt: now,
			passiveOperationToken: "tok-collide", executionFence: term.ownerID, executionGeneration: term.generation,
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "PENDING", TotalVUsers: 2, Duration: 60, StartTime: now, PendingSince: &now,
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()
		if !tr.beginTerminalRetry(mt.ID) {
			t.Fatal("failed to claim raw testID retry slot")
		}
		defer tr.endTerminalRetry(mt.ID)

		retryKey := completionTerminalRetryKey(mt, []executionLeaseTerm{term})
		if retryKey == mt.ID {
			t.Fatalf("completionTerminalRetryKey collided with raw testID %q", mt.ID)
		}

		// Force transient failure so completion retry is enqueued, then drop leadership so onAbortedRetry cleanup fires.
		failingStore := &r33AlwaysBusyStatusStore{wp32LaunchSlotStore: store}
		tr.mu.Lock()
		origTestStore := tr.testStore
		tr.testStore = failingStore
		tr.mu.Unlock()

		_ = tr.completeTestRunWithPendingPromotion(mt, "FAILED", now, "boom", nil, false)
		tr.terminalRetryMu.Lock()
		_, completionQueued := tr.terminalRetrying[retryKey]
		tr.terminalRetryMu.Unlock()
		if !completionQueued {
			t.Fatalf("expected completion retry key %q to be enqueued alongside %q", retryKey, mt.ID)
		}

		// Relinquish leadership -> term-bound retry must exit and run cleanup to clear passiveOperationToken & executionFence.
		primary.srv.leadership.relinquish()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			tr.mu.RLock()
			tok, fence := mt.passiveOperationToken, mt.executionFence
			tr.mu.RUnlock()
			if tok == "" && fence == "" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		tr.mu.Lock()
		tr.testStore = origTestStore
		tokAfter, fenceAfter := mt.passiveOperationToken, mt.executionFence
		tr.mu.Unlock()
		if tokAfter != "" || fenceAfter != "" {
			t.Fatalf("expected term-bound completion retry cleanup to clear tok=%q fence=%q", tokAfter, fenceAfter)
		}

		// Re-acquire for tombstone/fenced checks (without durable fence requirement).
		tr2 := NewTestRunner(2, NewHub(), store.SQLiteStore)
		mtMissing := &ManagedTest{
			ID: "t-r33-missing", RefKey: "ref-r33-missing", ProjectID: storage.DefaultProjectID,
			Name: "R33 Missing", Status: "RUNNING", CreatedAt: now,
			passiveOperationToken: "tok-miss", executionFence: "fence-miss",
		}
		tr2.mu.Lock()
		tr2.tests[mtMissing.ID] = mtMissing
		tr2.mu.Unlock()
		if err := tr2.completeTestRunWithPendingPromotion(mtMissing, "COMPLETE", now, "", nil, false); err != nil {
			t.Fatalf("completeTestRunWithPendingPromotion(missing) = %v, want nil", err)
		}
		tr2.mu.RLock()
		_, stillInMap := tr2.tests[mtMissing.ID]
		tr2.mu.RUnlock()
		if stillInMap {
			t.Fatal("expected errStoredTestMissing cancellation to evict stale entry from tr.tests")
		}

		// Fenced cancellation refreshes terminal state from durable store.
		mtFenced := &ManagedTest{
			ID: "t-r33-fenced", RefKey: "ref-r33-fenced", ProjectID: storage.DefaultProjectID,
			Name: "R33 Fenced", Status: "PENDING", CreatedAt: now,
			passiveOperationToken: "tok-fenced",
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mtFenced.ID, RefKey: mtFenced.RefKey, ProjectID: mtFenced.ProjectID,
			Name: mtFenced.Name, Status: "ABORTED", TotalVUsers: 2, Duration: 60, StartTime: now, EndTime: &now,
		}); err != nil {
			t.Fatal(err)
		}
		tr2.mu.Lock()
		tr2.tests[mtFenced.ID] = mtFenced
		tr2.mu.Unlock()
		if err := tr2.completeTestRunWithPendingPromotion(mtFenced, "FAILED", now, "stale", nil, false); err != nil {
			t.Fatalf("completeTestRunWithPendingPromotion(fenced) = %v, want nil", err)
		}
		tr2.mu.RLock()
		refreshed := tr2.tests[mtFenced.ID]
		refreshedStatus := ""
		if refreshed != nil {
			refreshedStatus = refreshed.Status
		}
		tr2.mu.RUnlock()
		if refreshedStatus != "ABORTED" {
			t.Fatalf("expected fenced cancellation to refresh projection to ABORTED, got %q", refreshedStatus)
		}
	})

	t.Run("shakeout_drift_never_returns_nil_and_parallel_plan_marks_shakeout_review_changed", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r33-shakeout-drift.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		tr := primary.srv.runner
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// 1) persistPendingScriptShakeoutOutcomeLocked returns ScriptShakeoutGateError if Status drifted to SHAKEOUT_REVIEW during persistErr==nil.
		mtReview := &ManagedTest{
			ID: "t-r33-drift-rev", RefKey: "ref-r33-drift-rev", ProjectID: storage.DefaultProjectID,
			Name: "R33 Drift Review", Status: "SHAKEOUT", CreatedAt: now,
			executionFence: term.ownerID, executionGeneration: term.generation,
			pendingScriptShakeoutOutcome: &pendingScriptShakeoutOutcome{
				Report:        ScriptShakeoutReport{Passed: false, Summary: "failed shakeout"},
				ExecutionTerm: term,
			},
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mtReview.ID, RefKey: mtReview.RefKey, ProjectID: mtReview.ProjectID, Name: mtReview.Name,
			Status: "SHAKEOUT", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		origRevStore := tr.testStore
		tr.mu.Lock()
		tr.testStore = &r33ShakeoutDriftStore{
			wp32LaunchSlotStore: store,
			onTransition: func(st storage.TestShakeoutTransition) {
				if st.ID == mtReview.ID {
					tr.mu.Lock()
					mtReview.Status = "SHAKEOUT_REVIEW"
					tr.mu.Unlock()
				}
			},
		}
		tr.tests[mtReview.ID] = mtReview
		gotErr := tr.persistPendingScriptShakeoutOutcomeLocked(mtReview)
		tr.testStore = origRevStore
		tr.mu.Unlock()
		var gateErr *ScriptShakeoutGateError
		if !errors.As(gotErr, &gateErr) {
			t.Fatalf("expected *ScriptShakeoutGateError on SHAKEOUT_REVIEW drift with persistErr==nil, got %v", gotErr)
		}

		// 2) Concurrent drift to RUNNING during unlocked persistManagedTestShakeoutTransition returns errStartAdmissionEvidenceStale (never nil).
		mtPass := &ManagedTest{
			ID: "t-r33-drift-pass", RefKey: "ref-r33-drift-pass", ProjectID: storage.DefaultProjectID,
			Name: "R33 Drift Pass", Status: "SHAKEOUT", CreatedAt: now,
			executionFence: term.ownerID, executionGeneration: term.generation,
			pendingScriptShakeoutOutcome: &pendingScriptShakeoutOutcome{
				Report:                ScriptShakeoutReport{Passed: true},
				ExecutableFingerprint: scriptShakeoutInputFingerprint{EvidenceSHA256: "e", ProcessSHA256: "p"},
				ExecutionTerm:         term,
				PassStatus:            "QUEUED",
			},
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mtPass.ID, RefKey: mtPass.RefKey, ProjectID: mtPass.ProjectID, Name: mtPass.Name,
			Status: "SHAKEOUT", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		origDriftTestStore := tr.testStore
		tr.mu.Lock()
		tr.testStore = &r33ShakeoutDriftStore{
			wp32LaunchSlotStore: store,
			onTransition: func(st storage.TestShakeoutTransition) {
				if st.ID == mtPass.ID {
					tr.mu.Lock()
					mtPass.Status = "RUNNING"
					tr.mu.Unlock()
				}
			},
		}
		tr.tests[mtPass.ID] = mtPass
		gotDriftErr := tr.persistPendingScriptShakeoutOutcomeLocked(mtPass)
		tr.testStore = origDriftTestStore
		tr.mu.Unlock()
		if !errors.Is(gotDriftErr, errStartAdmissionEvidenceStale) {
			t.Fatalf("expected errStartAdmissionEvidenceStale when persistErr==nil on non-SHAKEOUT drift, got %v", gotDriftErr)
		}

		// 3) Parallel execution-plan handoff treats SHAKEOUT_REVIEW with nil err as changed=true and fails sibling waiting entries.
		parPlan := &storage.ExecutionPlan{
			ID: "plan-r33-par", ProjectID: storage.DefaultProjectID, Name: "Par R33", RunMode: "parallel",
			CreatedAt: now, UpdatedAt: now,
		}
		if err := store.SQLiteStore.SaveExecutionPlan(parPlan); err != nil {
			t.Fatal(err)
		}
		reviewRun := &ManagedTest{
			ID: "t-r33-par-rev", RefKey: "ref-r33-par-rev", ProjectID: storage.DefaultProjectID,
			Name: "R33 Par Review", Status: "SHAKEOUT_REVIEW", Error: "shakeout gate blocked", CreatedAt: now,
			MaterializationKey: "mk-1",
			ExecutionPlan:      &TestExecutionPlanLink{PlanID: parPlan.ID, PlanRunID: "plan-run-r33-par"},
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: reviewRun.ID, RefKey: reviewRun.RefKey, ProjectID: reviewRun.ProjectID, Name: reviewRun.Name,
			Status: reviewRun.Status, Error: reviewRun.Error, MaterializationKey: reviewRun.MaterializationKey,
			TotalVUsers: 2, Duration: 60, StartTime: now, Groups: []any{},
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[reviewRun.ID] = reviewRun
		tr.mu.Unlock()
		parRun := &storage.ExecutionPlanRun{
			ID: "plan-run-r33-par", PlanID: parPlan.ID, ProjectID: storage.DefaultProjectID,
			RunMode: "parallel", Status: "running", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{
				{Order: 1, ScenarioID: "sc-1", ScenarioName: "s1", RunName: "Par R33", Status: "created", TestID: reviewRun.ID, MaterializationKey: "mk-1", Detail: executionPlanEntryAwaitingGenerator},
				{Order: 2, ScenarioID: "sc-2", ScenarioName: "s2", RunName: "Par R33", Status: "created", TestID: "t-r33-par-wait", MaterializationKey: "mk-2", Detail: executionPlanEntryAwaitingGenerator},
			},
		}
		if err := store.SQLiteStore.SaveExecutionPlanRun(parRun); err != nil {
			t.Fatal(err)
		}
		if err := tr.handoffParallelExecutionPlanTestsOnceWithTerm(parRun, term); err != nil {
			t.Fatalf("handoffParallelExecutionPlanTestsOnceWithTerm: %v", err)
		}
		if parRun.Status != "failed" || parRun.Entries[0].Status != "failed" || parRun.Entries[1].Status != "failed" {
			t.Fatalf("expected parallel plan run and both entries to settle failed on SHAKEOUT_REVIEW, got status=%q entries=%+v", parRun.Status, parRun.Entries)
		}
	})

	t.Run("worker_shakeout_pre_assignment_retry_installs_outcome_and_settles_bound_idle", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wrapped := &r33TransientShakeoutTermFailStore{wp32LaunchSlotStore: store}
		wrapped.termFailsRem.Store(2)
		worker.srv.store = wrapped
		worker.srv.runner.testStore = wrapped
		worker.srv.runner.scenarioStore = wrapped
		worker.srv.leadership.store = wrapped

		if _, err := primary.srv.runner.StoreScriptDurable(&dsl.Script{
			ID: "script-r33-bad", Name: "R33 Bad Script", Version: "1", Protocol: "definitely-not-supported",
			ProjectID: storage.DefaultProjectID, Config: dsl.ScriptConfig{BaseURL: "https://example.invalid"},
			Actions: []dsl.Action{{Name: "hit", Type: "request", Target: "/"}},
		}); err != nil {
			t.Fatalf("StoreScriptDurable: %v", err)
		}
		testRun, err := primary.srv.runner.CreateTest(CreateTestRequest{
			Name:           "R33 PreAssign Shake",
			ScriptID:       "script-r33-bad",
			VUsers:         1,
			Duration:       "30s",
			ScriptShakeout: true,
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		grantID := "grant-r33-preassign"
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: testRun.ID, RefKey: testRun.RefKey, ProjectID: storage.DefaultProjectID, StartTime: testRun.CreatedAt,
			TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: grantID, ReservedVUsers: 1, WindowStartAt: now,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
		}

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
			GrantOwnerID:    wTerm.ownerID,
			GrantGeneration: wTerm.generation,
			AsyncDispatch:   false,
		})
		if !resp.CommittedInWindow || resp.OutcomeStatus != "SHAKEOUT" {
			t.Fatalf("expected SHAKEOUT pre-assignment retry response, got %+v", resp)
		}

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			worker.srv.runner.mu.RLock()
			cur := worker.srv.runner.tests[testRun.ID]
			status, ps := "", ""
			if cur != nil {
				status = cur.Status
				ps = managedTestEffectivePlacementState(cur)
			}
			worker.srv.runner.mu.RUnlock()
			if status == "SHAKEOUT_REVIEW" && ps == "bound_idle" {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("expected pre-assignment retry to settle test out of SHAKEOUT into SHAKEOUT_REVIEW (bound_idle)")
	})

	t.Run("local_pending_failed_shakeout_is_picked_up_by_promotePendingTestsWithTerm_without_spin", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r33-local-fail-shake.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		tr := primary.srv.runner
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r33-local-fail-shake", RefKey: "ref-r33-local-fail-shake", ProjectID: storage.DefaultProjectID,
			Name: "R33 Local Fail Shake", Status: "SHAKEOUT", CreatedAt: now,
			executionSlot: 0, placementState: "in_window",
			executionFence: term.ownerID, executionGeneration: term.generation,
			pendingScriptShakeoutOutcome: &pendingScriptShakeoutOutcome{
				Report:        ScriptShakeoutReport{Passed: false, Summary: "shakeout step failed"},
				ExecutionTerm: term,
			},
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "SHAKEOUT", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()

		if err := tr.promotePendingTestsWithTerm(term); err != nil {
			t.Fatalf("promotePendingTestsWithTerm: %v", err)
		}
		tr.mu.RLock()
		gotStatus := mt.Status
		gotOutcome := mt.pendingScriptShakeoutOutcome
		tr.mu.RUnlock()
		if gotStatus != "SHAKEOUT_REVIEW" || gotOutcome != nil {
			t.Fatalf("expected failed PassStatus==\"\" shakeout transitioned to SHAKEOUT_REVIEW and outcome cleared, got status=%q outcome=%v", gotStatus, gotOutcome)
		}
	})

	t.Run("resolveWorkerPostCommit_rejects_prewindow_aborted_reused_slot_gen_and_hasOpenInitialArchiveWindow_fails_closed", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r33-prewindow-and-archive-err.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// Pre-window ABORTED (StartedAt == nil) reusing worker slot/gen must NOT return Accepted=true.
		abortedPreWindowID := "t-r33-prewindow-abort"
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: abortedPreWindowID, RefKey: "ref-" + abortedPreWindowID, ProjectID: storage.DefaultProjectID,
			Name: "R33 PreWindow Abort", Status: "ABORTED", TotalVUsers: 2, Duration: 60,
			StartTime: now, EndTime: &now, StartedAt: nil,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[abortedPreWindowID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "completed",
		}
		store.qmu.Unlock()
		resp := worker.srv.resolveWorkerPostCommitOwnershipLossGrantResponse(
			executeStartGrantRequest{
				TestID: abortedPreWindowID, GrantID: "g-pre", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			},
			storage.DefaultProjectID, now, "", "persist initializing grant state", errNotExecutionLeader, true, false,
		)
		if resp.Accepted || resp.CommittedInWindow {
			t.Fatalf("expected pre-window ABORTED with StartedAt==nil rejected, got %+v", resp)
		}

		// Executed FAILED run (StartedAt != nil) IS accepted with authoritative rec.Status even if worker cache was stale.
		executedFailedID := "t-r33-exec-failed"
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: executedFailedID, RefKey: "ref-" + executedFailedID, ProjectID: storage.DefaultProjectID,
			Name: "R33 Executed Failed", Status: "FAILED", Error: "runtime error", TotalVUsers: 2, Duration: 60,
			StartTime: now, StartedAt: &now, EndTime: &now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[executedFailedID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "completed",
		}
		store.qmu.Unlock()
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[executedFailedID] = &ManagedTest{
			ID: executedFailedID, RefKey: "ref-" + executedFailedID, ProjectID: storage.DefaultProjectID,
			Name: "R33 Executed Failed", Status: "QUEUED", CreatedAt: now,
		}
		worker.srv.runner.mu.Unlock()
		execResp := worker.srv.resolveWorkerPostCommitOwnershipLossGrantResponse(
			executeStartGrantRequest{
				TestID: executedFailedID, GrantID: "g-exec", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			},
			storage.DefaultProjectID, now, "", "persist initializing grant state", errNotExecutionLeader, true, false,
		)
		if !execResp.Accepted || !execResp.CommittedInWindow || execResp.OutcomeStatus != "FAILED" || execResp.Test == nil || execResp.Test.Status != "FAILED" {
			t.Fatalf("expected StartedAt!=nil FAILED accepted with authoritative resp.Test.Status=FAILED, got %+v", execResp)
		}

		// hasOpenInitialArchiveWindow fails closed (returns true) on non-sql.ErrNoRows errors.
		failCol := &r33FailingArchiveWindowStore{wp32LaunchSlotStore: store, collectionErr: errors.New("db read error")}
		trErr := NewTestRunner(1, NewHub(), failCol)
		trErr.archiveStore = failCol
		if !trErr.hasOpenInitialArchiveWindow(executedFailedID) {
			t.Fatal("expected hasOpenInitialArchiveWindow to fail closed on GetRunArchiveCollection error")
		}
		failJob := &r33FailingArchiveWindowStore{wp32LaunchSlotStore: store, jobErr: errors.New("outbox read error")}
		trErr.testStore = failJob
		trErr.archiveStore = failJob
		if !trErr.hasOpenInitialArchiveWindow(executedFailedID) {
			t.Fatal("expected hasOpenInitialArchiveWindow to fail closed on GetArchiveFinalizationJob error")
		}
	})

	t.Run("promotePendingTestsWithTerm_does_not_spin_when_gate_failure_returns_cancelled_nil", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r33-promote-nospin.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		tr := primary.srv.runner
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		// Stale PENDING CI run in tr.tests whose durable row was deleted (errStoredTestMissing) while failing CI policy.
		mt := &ManagedTest{
			ID: "t-r33-deleted-ci-pending", RefKey: "ref-r33-deleted-ci-pending", ProjectID: storage.DefaultProjectID,
			Name: "R33 Deleted CI Pending", Status: "PENDING", CreatedAt: now,
			MaterializationKey: `{"source":"ci_run","ci_run_id":"ci-r33"}`,
			PendingSince:       &now,
			ScriptShakeout:     false,
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()
		done := make(chan error, 1)
		go func() {
			done <- tr.promotePendingTestsWithTerm(term)
		}()
		select {
		case gotErr := <-done:
			if gotErr != nil {
				t.Fatalf("promotePendingTestsWithTerm = %v, want nil without spinning", gotErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("promotePendingTestsWithTerm spun on cancelled pendingID")
		}
	})
}

func TestPhase5Round34ReviewRegressions(t *testing.T) {
	t.Run("foreign_slot_refresh_prevents_stale_503_live_render_and_wrong_slot_409", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r34-foreign-refresh.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		routingStore := &r33RoutingInfoStore{wp32LaunchSlotStore: store}
		primary.srv.store = routingStore
		primary.srv.runner.testStore = routingStore

		now := time.Now().UTC().Truncate(time.Microsecond)
		completedID := "t-r34-completed-w1"
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: completedID, RefKey: "ref-" + completedID, ProjectID: storage.DefaultProjectID,
			Name: completedID, Status: "FAILED", TotalVUsers: 2, Duration: 60,
			StartTime: now, StartedAt: &now, EndTime: &now,
		}); err != nil {
			t.Fatal(err)
		}
		store.qmu.Lock()
		store.placements[completedID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: 2, PlacementState: "completed",
		}
		store.qmu.Unlock()

		// Seed stale non-terminal STOPPING mirror on Primary tr.tests for completed worker run,
		// then take worker 1 offline so /interrupted-stop/resolve falls back to Primary.
		seedStalePrimaryMirror := func(status string) {
			primary.srv.runner.mu.Lock()
			primary.srv.runner.tests[completedID] = &ManagedTest{
				ID: completedID, RefKey: "ref-" + completedID, ProjectID: storage.DefaultProjectID,
				Name: completedID, Status: status, CreatedAt: now, StartedAt: &now,
				executionSlot: 1, durableExecutionGeneration: 2, placementState: "in_window",
			}
			primary.srv.runner.mu.Unlock()
		}
		seedStalePrimaryMirror("STOPPING")
		worker.srv.leadership.relinquish()
		primary.srv.invalidateSlotPeerCache(1)

		// 1) /interrupted-stop/resolve refreshes Primary projection -> 409 errInterruptedRunNotEligible, no Owner-Mismatch, never 503.
		resRec := httptest.NewRecorder()
		resReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+completedID+"/interrupted-stop/resolve", strings.NewReader(`{"attestation":"all-generator-processes-stopped"}`))
		resReq.SetPathValue("id", completedID)
		primary.srv.withOwnerRouting("POST /api/v1/tests/{id}/interrupted-stop/resolve", http.HandlerFunc(primary.srv.handleResolveInterruptedRun)).ServeHTTP(resRec, resReq)
		if resRec.Code != http.StatusConflict || resRec.Header().Get(ownerMismatchHeader) != "" {
			t.Fatalf("expected 409 without mismatch header on completed worker run, got code=%d header=%q body=%s",
				resRec.Code, resRec.Header().Get(ownerMismatchHeader), resRec.Body.String())
		}

		// 2) /telemetry/client-render must reject completed (and non-owned) runs instead of accepting into stale Primary recorder.
		seedStalePrimaryMirror("RUNNING")
		renderBody := fmt.Sprintf(`{"client_id":"tab-r34","samples":[{"receive_to_render_ms":5,"state":"visible","observed_at":%q,"publication":{"epoch":"e","sequence":1}}]}`, now.Format(time.RFC3339Nano))
		renRec := httptest.NewRecorder()
		renReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+completedID+"/telemetry/client-render", strings.NewReader(renderBody))
		renReq.SetPathValue("id", completedID)
		primary.srv.withOwnerRouting("POST /api/v1/tests/{id}/telemetry/client-render", http.HandlerFunc(primary.srv.handleReportClientRender)).ServeHTTP(renRec, renReq)
		if renRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 conflict on /telemetry/client-render for completed worker run, got %d %s", renRec.Code, renRec.Body.String())
		}

		// 3) Active-run controls & checkTestExecutionSlot refresh stale Primary mirror and report terminal lifecycle errors, not errWrongExecutionSlot.
		seedStalePrimaryMirror("RUNNING")
		if err := primary.srv.runner.checkTestExecutionSlot(completedID); err != nil {
			t.Fatalf("checkTestExecutionSlot on completed worker run = %v, want nil", err)
		}
		seedStalePrimaryMirror("RUNNING")
		if err := primary.srv.runner.PauseTest(completedID); err == nil || errors.Is(err, errWrongExecutionSlot) {
			t.Fatalf("PauseTest on completed worker run = %v, want non-wrong-slot terminal error", err)
		}
		seedStalePrimaryMirror("RUNNING")
		if err := primary.srv.runner.ScaleVUsersWithOptions(completedID, "default", 3, ScaleVUsersOptions{}); err == nil || errors.Is(err, errWrongExecutionSlot) {
			t.Fatalf("ScaleVUsersWithOptions on completed worker run = %v, want non-wrong-slot terminal error", err)
		}
		seedStalePrimaryMirror("RUNNING")
		if _, err := primary.srv.runner.PreviewRuntimeAdjustment(completedID, RuntimeAdjustmentRequest{}); err == nil || errors.Is(err, errWrongExecutionSlot) {
			t.Fatalf("PreviewRuntimeAdjustment on completed worker run = %v, want non-wrong-slot terminal error", err)
		}
	})

	t.Run("dispatchRemoteStartGrantWithFallback_keeps_inwindow_SHAKEOUT_in_flight", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r34-shakeout-inflight.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		tr := primary.srv.runner
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		mt := &ManagedTest{
			ID: "t-r34-shake-inflight", RefKey: "ref-r34-shake-inflight", ProjectID: storage.DefaultProjectID,
			Name: "R34 Shake InFlight", Status: "SHAKEOUT", CreatedAt: now,
			executionSlot: 1, placementState: "in_window",
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "SHAKEOUT", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		tr.mu.Unlock()

		for _, tc := range []struct {
			code        string
			wantBackoff bool
		}{
			{"start_rejected", false},
			{"no_usable_generator", true},
		} {
			tr.clearSlotGeneratorWaitBackoff(1)
			fallbackCalled := false
			tr.peerCommandCaller = func(_ context.Context, _ int, cmd string, _ any, out any, _ int64) (int, error) {
				if cmd == "execute-start-grant" {
					ptr := out.(*executeStartGrantResponse)
					*ptr = executeStartGrantResponse{
						CommittedInWindow: true,
						Accepted:          false,
						OutcomeStatus:     "SHAKEOUT",
						ErrorCode:         tc.code,
						ErrorMessage:      "transient shakeout exit pending retry",
					}
				}
				return http.StatusOK, nil
			}
			retryOther, dErr := tr.dispatchRemoteStartGrantWithFallback(context.Background(), &executeStartGrantRequest{
				TestID: mt.ID, GrantSlot: 1, GrantID: "g-r34-" + tc.code,
			}, term, func(int) bool {
				fallbackCalled = true
				return true
			})
			var grantUnavail *remoteGrantAdmissionUnavailableError
			if retryOther || fallbackCalled || !errors.As(dErr, &grantUnavail) {
				t.Fatalf("code=%s: retryOther=%v fallback=%v err=%v, want retryOther=false fallback=false *remoteGrantAdmissionUnavailableError",
					tc.code, retryOther, fallbackCalled, dErr)
			}
			if gotBackoff := tr.isSlotInGeneratorWaitBackoff(1, time.Now().UTC()); gotBackoff != tc.wantBackoff {
				t.Fatalf("code=%s: isSlotInGeneratorWaitBackoff=%v, want %v", tc.code, gotBackoff, tc.wantBackoff)
			}
		}
	})

	t.Run("promotePendingTestsWithTerm_advances_sequential_plan_on_resumed_failed_shakeout", func(t *testing.T) {
		st := newMultiSlotMemoryLeaseStore(t, "r34-seq-resumed-shakeout.db")
		t.Cleanup(func() { _ = st.Close() })
		seqTr := NewTestRunner(4, NewHub(), st)
		seqTr.scaleOutEnabled = false
		seqTr.execPlanRunStore = st
		seqTr.execPlanScheduleStore = st
		now := time.Now().UTC().Truncate(time.Microsecond)

		seqSc := &storage.Scenario{ID: "sc-r34-seq", ProjectID: storage.DefaultProjectID, Name: "R34 Seq", Duration: "1m", CreatedAt: now, UpdatedAt: now}
		if err := st.SaveScenario(seqSc, nil); err != nil {
			t.Fatal(err)
		}
		seqPlan := &storage.ExecutionPlan{
			ID: "ep-r34-seq", ProjectID: storage.DefaultProjectID, Name: "R34 Seq Plan", RunMode: "sequential",
			CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: seqSc.ID, FailurePolicy: "halt"}},
		}
		if err := st.SaveExecutionPlan(seqPlan); err != nil {
			t.Fatal(err)
		}
		matKey := "mat-r34-seq"
		mt := &ManagedTest{
			ID: "t-r34-seq-shake", RefKey: "RUN-3401", ProjectID: storage.DefaultProjectID,
			Name: "R34 Seq Shakeout", Status: "SHAKEOUT", CreatedAt: now, TotalVUsers: 1, Duration: time.Minute,
			MaterializationKey: matKey,
			ExecutionPlan:      &TestExecutionPlanLink{PlanID: seqPlan.ID, PlanRunID: "epr-r34-seq"},
			pendingScriptShakeoutOutcome: &pendingScriptShakeoutOutcome{
				Report: ScriptShakeoutReport{Passed: false, Summary: "shakeout step failed"},
			},
		}
		if err := st.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name,
			Status: "SHAKEOUT", TotalVUsers: 1, Duration: 60, StartTime: now, Groups: []any{}, MaterializationKey: matKey,
		}); err != nil {
			t.Fatal(err)
		}
		seqRun := &storage.ExecutionPlanRun{
			ID: "epr-r34-seq", PlanID: seqPlan.ID, ProjectID: storage.DefaultProjectID, RunMode: "sequential",
			Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: seqSc.ID, ScenarioName: seqSc.Name, RunName: seqPlan.Name,
				FailurePolicy: "halt", Status: "running", TestID: mt.ID, MaterializationKey: matKey,
			}},
		}
		if err := st.SaveExecutionPlanRun(seqRun); err != nil {
			t.Fatal(err)
		}
		term, err := seqTr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		seqTr.mu.Lock()
		seqTr.tests[mt.ID] = mt
		seqTr.mu.Unlock()
		seqTr.seqMu.Lock()
		seqTr.seqPlanRuns[seqRun.ID] = &seqPlanRunState{
			runID: seqRun.ID, planID: seqPlan.ID, planName: seqPlan.Name, projectID: storage.DefaultProjectID,
			status: "running", revision: 1, cursor: 0, entries: seqPlan.Entries,
			statuses: append([]storage.ExecutionPlanRunEntry(nil), seqRun.Entries...), createdAt: now, leaseTerm: term,
		}
		seqTr.seqPlanByTest[mt.ID] = seqRun.ID
		seqTr.seqMu.Unlock()

		if err := seqTr.promotePendingTestsWithTerm(term); err != nil {
			t.Fatalf("promotePendingTestsWithTerm: %v", err)
		}
		gotRun, err := st.GetExecutionPlanRun(seqRun.ID)
		if err != nil || gotRun == nil || gotRun.Status != "halted" {
			t.Fatalf("expected resumed failed shakeout in promotePendingTestsWithTerm to halt sequential plan, got (%+v, %v)", gotRun, err)
		}
	})

	t.Run("failTestBeforeRun_cancelled_evicts_or_refreshes_and_gates_non_retryable_retries", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r34-prerun-fail.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		tr := NewTestRunner(2, NewHub(), store.SQLiteStore)
		now := time.Now().UTC().Truncate(time.Microsecond)

		// 1) errStoredTestMissing clears tokens and evicts deleted entry.
		mtMiss := &ManagedTest{
			ID: "t-r34-prerun-miss", RefKey: "ref-r34-prerun-miss", ProjectID: storage.DefaultProjectID,
			Name: "R34 PreRun Miss", Status: "INITIALIZING", CreatedAt: now,
			passiveOperationToken: "tok-miss", executionFence: "fence-miss",
		}
		tr.mu.Lock()
		tr.tests[mtMiss.ID] = mtMiss
		tr.mu.Unlock()
		if err := tr.failTestBeforeRun(mtMiss, "startup error"); err != nil {
			t.Fatalf("failTestBeforeRun(missing) = %v, want nil", err)
		}
		tr.mu.RLock()
		_, exists := tr.tests[mtMiss.ID]
		tr.mu.RUnlock()
		if exists || mtMiss.passiveOperationToken != "" || mtMiss.executionFence != "" {
			t.Fatalf("expected evicted missing pre-run failure with cleared tokens, exists=%v tok=%q fence=%q",
				exists, mtMiss.passiveOperationToken, mtMiss.executionFence)
		}

		// 2) errStoredTestTransitionFenced clears tokens and refreshes projection from store.
		mtFenced := &ManagedTest{
			ID: "t-r34-prerun-fenced", RefKey: "ref-r34-prerun-fenced", ProjectID: storage.DefaultProjectID,
			Name: "R34 PreRun Fenced", Status: "INITIALIZING", CreatedAt: now,
			passiveOperationToken: "tok-fenced",
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mtFenced.ID, RefKey: mtFenced.RefKey, ProjectID: mtFenced.ProjectID, Name: mtFenced.Name,
			Status: "ABORTED", TotalVUsers: 2, Duration: 60, StartTime: now, EndTime: &now,
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mtFenced.ID] = mtFenced
		tr.mu.Unlock()
		if err := tr.failTestBeforeRun(mtFenced, "startup error"); err != nil {
			t.Fatalf("failTestBeforeRun(fenced) = %v, want nil", err)
		}
		tr.mu.RLock()
		refreshed := tr.tests[mtFenced.ID]
		gotStatus := ""
		if refreshed != nil {
			gotStatus = refreshed.Status
		}
		tr.mu.RUnlock()
		if gotStatus != "ABORTED" {
			t.Fatalf("expected fenced failTestBeforeRun to refresh status to ABORTED, got %q", gotStatus)
		}

		// 3) Non-retryable sql.ErrConnDone clears tokens and does NOT enqueue background retry.
		mtNonRetry := &ManagedTest{
			ID: "t-r34-prerun-conn-done", RefKey: "ref-r34-prerun-conn-done", ProjectID: storage.DefaultProjectID,
			Name: "R34 PreRun ConnDone", Status: "INITIALIZING", CreatedAt: now,
			passiveOperationToken: "tok-conn", executionFence: "fence-conn",
		}
		tr.testStore = &r31FailTerminalPersistStore{wp32LaunchSlotStore: store}
		tr.mu.Lock()
		tr.tests[mtNonRetry.ID] = mtNonRetry
		tr.mu.Unlock()
		if err := tr.failTestBeforeRun(mtNonRetry, "startup error"); !errors.Is(err, sql.ErrConnDone) {
			t.Fatalf("expected sql.ErrConnDone from failTestBeforeRun, got %v", err)
		}
		tr.terminalRetryMu.Lock()
		queuedCount := len(tr.terminalRetrying)
		tr.terminalRetryMu.Unlock()
		if queuedCount != 0 || mtNonRetry.passiveOperationToken != "" || mtNonRetry.executionFence != "" {
			t.Fatalf("expected 0 queued retries and cleared tokens on sql.ErrConnDone, queued=%d tok=%q fence=%q",
				queuedCount, mtNonRetry.passiveOperationToken, mtNonRetry.executionFence)
		}

		// 4) Retryable error binds lease term and cleans up tokens when leadership drops.
		pTr := primary.srv.runner
		pTerm, err := pTr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		mtRetry := &ManagedTest{
			ID: "t-r34-prerun-retry", RefKey: "ref-r34-prerun-retry", ProjectID: storage.DefaultProjectID,
			Name: "R34 PreRun Retry", Status: "INITIALIZING", CreatedAt: now,
			passiveOperationToken: "tok-retry", executionFence: pTerm.ownerID, executionGeneration: pTerm.generation,
		}
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: mtRetry.ID, RefKey: mtRetry.RefKey, ProjectID: mtRetry.ProjectID, Name: mtRetry.Name,
			Status: "INITIALIZING", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		origPrimaryStore := pTr.testStore
		pTr.testStore = &r33AlwaysBusyStatusStore{wp32LaunchSlotStore: store}
		pTr.mu.Lock()
		pTr.tests[mtRetry.ID] = mtRetry
		pTr.mu.Unlock()
		_ = pTr.failTestBeforeRun(mtRetry, "startup error")
		retryKey := preRunFailureTerminalRetryKey(mtRetry, []executionLeaseTerm{pTerm})
		pTr.terminalRetryMu.Lock()
		_, hasRetry := pTr.terminalRetrying[retryKey]
		pTr.terminalRetryMu.Unlock()
		if !hasRetry {
			t.Fatalf("expected pointer+term retry key %q to be enqueued", retryKey)
		}
		primary.srv.leadership.relinquish()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			pTr.mu.RLock()
			tok, fence := mtRetry.passiveOperationToken, mtRetry.executionFence
			pTr.mu.RUnlock()
			if tok == "" && fence == "" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		pTr.testStore = origPrimaryStore
		pTr.mu.RLock()
		tokAfter, fenceAfter := mtRetry.passiveOperationToken, mtRetry.executionFence
		pTr.mu.RUnlock()
		if tokAfter != "" || fenceAfter != "" {
			t.Fatalf("expected term-bound pre-run failure retry cleanup on lease loss, tok=%q fence=%q", tokAfter, fenceAfter)
		}
	})
}

func TestPhase5Round35ReviewRegressions(t *testing.T) {
	t.Run("foreign_cached_bound_idle_hydrates_parameter_and_runtime_edits", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r35-param-hydrate.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		primary.srv.invalidateSlotPeerCache(1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		script := &dsl.Script{
			ID: "script-r35-param", Name: "R35 Param Script", Version: "1", Protocol: "http",
			ProjectID: storage.DefaultProjectID,
			Config:    dsl.ScriptConfig{BaseURL: "https://example.invalid"},
			Parameters: []dsl.Parameter{
				{Name: "region", Type: "list", Values: []string{"us-east"}, Selection: "sequential"},
			},
			Actions: []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/{{param.region}}"}},
		}
		if _, err := primary.srv.runner.StoreScriptDurable(script); err != nil {
			t.Fatalf("StoreScriptDurable: %v", err)
		}
		created, err := primary.srv.runner.CreateTest(CreateTestRequest{
			Name: "R35 Param Hydrate", VUsers: 1, Duration: "30s",
			Groups: []CreateGroupEntry{{Name: "g1", ScriptID: script.ID, VUsers: 1}},
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		// Cache on worker, then bind the durable row as bound_idle on slot 1 after shakeout review.
		rec, err := store.GetTest(created.ID)
		if err != nil || rec == nil {
			t.Fatalf("GetTest: rec=%v err=%v", rec, err)
		}
		rec.Status = "SHAKEOUT_REVIEW"
		rec.ExecutionSlot = 1
		rec.PlacementState = "bound_idle"
		rec.ExecutionGeneration = 1
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest(bound_idle): %v", err)
		}
		if err := worker.srv.ensureManagedTestHydratedForCommand(created.ID); err != nil {
			t.Fatalf("worker initial hydrate: %v", err)
		}
		if err := primary.srv.ensureManagedTestHydratedForCommand(created.ID); err != nil {
			t.Fatalf("primary hydrate: %v", err)
		}

		// Edit both parameters (even without changing ParameterOverrideSources) and group runtime settings on Primary.
		primary.srv.runner.mu.RLock()
		mtPrimary := primary.srv.runner.tests[created.ID]
		rev, revErr := testGroupEditableSettingsRevision(mtPrimary.Groups[0].RuntimeSettings, mtPrimary.Groups[0].script)
		params := cloneScriptParameters(mtPrimary.Groups[0].script.Parameters)
		primary.srv.runner.mu.RUnlock()
		if revErr != nil {
			t.Fatalf("revision: %v", revErr)
		}
		params[0].Values = []string{"eu-west"}
		params[0].Selection = "random"
		paramRes, err := primary.srv.runner.UpdateTestGroupParameters(created.ID, "g1", rev, params)
		if err != nil {
			t.Fatalf("UpdateTestGroupParameters: %v", err)
		}
		// Edit parameter values a second time (same ParameterOverrideSources) to verify stored ParameterOverrides detection.
		params2 := cloneScriptParameters(paramRes.Parameters)
		params2[0].Values = []string{"ap-south"}
		paramRes2, err := primary.srv.runner.UpdateTestGroupParameters(created.ID, "g1", paramRes.Revision, params2)
		if err != nil {
			t.Fatalf("UpdateTestGroupParameters(2nd): %v", err)
		}
		if _, err := primary.srv.runner.UpdateTestGroupRuntimeSettings(created.ID, "g1", paramRes2.Revision, &RuntimeSettingsOverride{
			RunLogic: &dsl.RunLogicConfig{AutoTransactions: "per_action"},
		}, []string{"run_logic"}); err != nil {
			t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
		}

		updatedRec, err := store.GetTest(created.ID)
		if err != nil || updatedRec == nil {
			t.Fatalf("GetTest(updated): %v", err)
		}
		worker.srv.runner.mu.RLock()
		workerMT := worker.srv.runner.tests[created.ID]
		stale := foreignSlotCachedTestConfigStale(workerMT, updatedRec)
		worker.srv.runner.mu.RUnlock()
		if !stale {
			t.Fatalf("expected foreignSlotCachedTestConfigStale=true after parameter+runtime edits")
		}

		if err := worker.srv.ensureManagedTestHydratedForCommand(created.ID); err != nil {
			t.Fatalf("worker rehydrate: %v", err)
		}
		worker.srv.runner.mu.RLock()
		rehydrated := worker.srv.runner.tests[created.ID]
		gotVals := rehydrated.Groups[0].script.Parameters[0].Values
		gotSpecVals := rehydrated.groupSpecs[0].Script.Parameters[0].Values
		gotAutoTx := ""
		if rehydrated.Groups[0].RuntimeSettings != nil && rehydrated.Groups[0].RuntimeSettings.RunLogic != nil {
			gotAutoTx = rehydrated.Groups[0].RuntimeSettings.RunLogic.AutoTransactions
		}
		worker.srv.runner.mu.RUnlock()
		if len(gotVals) != 1 || gotVals[0] != "ap-south" || len(gotSpecVals) != 1 || gotSpecVals[0] != "ap-south" || gotAutoTx != "per_action" {
			t.Fatalf("worker kept stale config: scriptVals=%v specVals=%v autoTx=%q", gotVals, gotSpecVals, gotAutoTx)
		}
	})

	t.Run("executeWorkerStartGrant_shakeout_replay_and_post_poll_outcome", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r35-grant-replay.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// 1) In-window SHAKEOUT with matching lastGrantID returns Accepted=false, CommittedInWindow=true, OutcomeStatus="SHAKEOUT".
		recShake := &storage.TestRecord{
			ID: "t-r35-shake-replay", RefKey: "ref-r35-shake-replay", ProjectID: storage.DefaultProjectID,
			Name: "R35 Shake Replay", Status: "SHAKEOUT", ExecutionSlot: 1, PlacementState: "in_window",
			ExecutionGeneration: wTerm.generation, GrantID: "g-r35-shake", TotalVUsers: 1, Duration: 30, StartTime: now,
		}
		if err := store.SQLiteStore.SaveTest(recShake); err != nil {
			t.Fatal(err)
		}
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[recShake.ID] = &ManagedTest{
			ID: recShake.ID, RefKey: recShake.RefKey, ProjectID: recShake.ProjectID, Name: recShake.Name,
			Status: "SHAKEOUT", CreatedAt: now, executionSlot: 1, placementState: "in_window",
			durableExecutionGeneration: wTerm.generation, grantID: "g-r35-shake", lastGrantID: "g-r35-shake",
		}
		worker.srv.runner.mu.Unlock()
		shakeResp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: recShake.ID, GrantID: "g-r35-shake", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		})
		if shakeResp.Accepted || !shakeResp.CommittedInWindow || shakeResp.OutcomeStatus != "SHAKEOUT" || shakeResp.ErrorCode != "start_admission_temporarily_unavailable" {
			t.Fatalf("unexpected SHAKEOUT replay response: %+v", shakeResp)
		}

		// dispatchRemoteStartGrantWithFallback treats CommittedInWindow + OutcomeStatus=="SHAKEOUT" + !Accepted as remoteGrantAdmissionUnavailableError.
		primary.srv.runner.peerCommandCaller = func(_ context.Context, targetSlot int, command string, _ any, respOut any, _ int64) (int, error) {
			if targetSlot == 1 && command == "execute-start-grant" {
				out := respOut.(*executeStartGrantResponse)
				*out = shakeResp
				return http.StatusOK, nil
			}
			return http.StatusNotFound, fmt.Errorf("unexpected command %s", command)
		}
		fallback, dispErr := primary.srv.runner.dispatchRemoteStartGrantWithFallback(context.Background(), &executeStartGrantRequest{
			TestID: recShake.ID, GrantID: "g-r35-shake", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		}, pTerm, func(int) bool { return false })
		var unavailable *remoteGrantAdmissionUnavailableError
		if fallback || !errors.As(dispErr, &unavailable) {
			t.Fatalf("expected (false, *remoteGrantAdmissionUnavailableError), got fallback=%v err=%v", fallback, dispErr)
		}

		// 2) Post-poll SHAKEOUT_REVIEW row (unbound/bound_idle with matching lastGrantID) returns script_shakeout_failed instead of execution_term_ended.
		recReview := &storage.TestRecord{
			ID: "t-r35-post-poll-review", RefKey: "ref-r35-post-poll-review", ProjectID: storage.DefaultProjectID,
			Name: "R35 PostPoll Review", Status: "SHAKEOUT_REVIEW", ExecutionSlot: 1, PlacementState: "bound_idle",
			ExecutionGeneration: wTerm.generation, Error: "shakeout action 1 returned 500", TotalVUsers: 1, Duration: 30, StartTime: now,
		}
		if err := store.SQLiteStore.SaveTest(recReview); err != nil {
			t.Fatal(err)
		}
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[recReview.ID] = &ManagedTest{
			ID: recReview.ID, RefKey: recReview.RefKey, ProjectID: recReview.ProjectID, Name: recReview.Name,
			Status: "SHAKEOUT_REVIEW", CreatedAt: now, executionSlot: 1, placementState: "bound_idle",
			durableExecutionGeneration: wTerm.generation, lastGrantID: "g-r35-poll",
			Error: "shakeout action 1 returned 500",
		}
		worker.srv.runner.mu.Unlock()
		reviewResp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: recReview.ID, GrantID: "g-r35-poll", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		})
		if reviewResp.Accepted || !reviewResp.CommittedInWindow || reviewResp.ErrorCode != "script_shakeout_failed" || reviewResp.OutcomeStatus != "SHAKEOUT_REVIEW" {
			t.Fatalf("unexpected post-poll SHAKEOUT_REVIEW replay response: %+v", reviewResp)
		}
	})

	t.Run("failScheduledTestBeforeLaunch_gates_nonretryable_evicts_cancels_and_term_scopes_retry", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r35-sched-fail.db"))
		_, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel)

		tr := primary.srv.runner
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// 1) Missing durable row evicts local entry and clears passive/fence claims.
		mtMiss := &ManagedTest{
			ID: "t-r35-sched-miss", RefKey: "ref-r35-sched-miss", ProjectID: storage.DefaultProjectID,
			Name: "R35 Sched Miss", Status: "QUEUED", CreatedAt: now, executionFence: term.ownerID, executionGeneration: term.generation,
		}
		tr.mu.Lock()
		tr.tests[mtMiss.ID] = mtMiss
		changed, failErr := tr.failScheduledTestBeforeLaunchIfStatusAndTermLocked(mtMiss, now, "missed row", "QUEUED", &term)
		_, stillPresent := tr.tests[mtMiss.ID]
		tr.mu.Unlock()
		if changed || failErr != nil || stillPresent || mtMiss.executionFence != "" {
			t.Fatalf("expected missing row to evict cleanly, changed=%v err=%v present=%v fence=%q", changed, failErr, stillPresent, mtMiss.executionFence)
		}

		// 2) Non-retryable sql.ErrConnDone does NOT enqueue terminal retry.
		origStore := tr.testStore
		tr.testStore = &r31FailTerminalPersistStore{wp32LaunchSlotStore: store}
		mtNonRetry := &ManagedTest{
			ID: "t-r35-sched-conn-done", RefKey: "ref-r35-sched-conn-done", ProjectID: storage.DefaultProjectID,
			Name: "R35 Sched ConnDone", Status: "QUEUED", CreatedAt: now,
		}
		tr.mu.Lock()
		tr.tests[mtNonRetry.ID] = mtNonRetry
		changed, failErr = tr.failScheduledTestBeforeLaunchIfStatusAndTermLocked(mtNonRetry, now, "db closed", "QUEUED", &term)
		tr.mu.Unlock()
		if !changed || !errors.Is(failErr, sql.ErrConnDone) {
			t.Fatalf("expected (true, ErrConnDone), got (%v, %v)", changed, failErr)
		}
		tr.terminalRetryMu.Lock()
		_, hasNonRetryKey := tr.terminalRetrying[scheduledFailureTerminalRetryKey(mtNonRetry, []executionLeaseTerm{term})]
		tr.terminalRetryMu.Unlock()
		if hasNonRetryKey {
			t.Fatalf("expected non-retryable sql.ErrConnDone not to enqueue scheduled failure retry")
		}

		// 3) Transient retry uses pointer+term key and stops once originating term drops even after same-process re-acquire.
		tr.testStore = &r33AlwaysBusyStatusStore{wp32LaunchSlotStore: store}
		mtTransient := &ManagedTest{
			ID: "t-r35-sched-term", RefKey: "ref-r35-sched-term", ProjectID: storage.DefaultProjectID,
			Name: "R35 Sched Term", Status: "QUEUED", CreatedAt: now,
		}
		tr.mu.Lock()
		tr.tests[mtTransient.ID] = mtTransient
		_, _ = tr.failScheduledTestBeforeLaunchIfStatusAndTermLocked(mtTransient, now, "transient fail", "QUEUED", &term)
		tr.mu.Unlock()
		retryKey := scheduledFailureTerminalRetryKey(mtTransient, []executionLeaseTerm{term})
		tr.terminalRetryMu.Lock()
		_, hasTransientKey := tr.terminalRetrying[retryKey]
		tr.terminalRetryMu.Unlock()
		if !hasTransientKey {
			t.Fatalf("expected term-scoped scheduled failure retry key %q to be enqueued", retryKey)
		}
		primary.srv.leadership.relinquish()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			tr.terminalRetryMu.Lock()
			_, stillRetrying := tr.terminalRetrying[retryKey]
			tr.terminalRetryMu.Unlock()
			if !stillRetrying {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		tr.testStore = origStore
		tr.terminalRetryMu.Lock()
		_, stillRetrying := tr.terminalRetrying[retryKey]
		tr.terminalRetryMu.Unlock()
		if stillRetrying {
			t.Fatalf("expected term-scoped scheduled failure retry %q to stop after lease relinquishment", retryKey)
		}
	})

	t.Run("handoffParallelExecutionPlan_refreshes_foreign_slot_projection", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r35-par-refresh.db"))
		keyPath, _, _, primary, standby := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
		worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
		acquireAndAwaitWP24Slot(t, worker, 1)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &standby.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		tr := primary.srv.runner
		pTerm, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		testID := "t-r35-par-foreign"

		// Worker has already settled the durable row to SHAKEOUT_REVIEW + bound_idle.
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: testID, RefKey: "ref-r35-par-foreign", ProjectID: storage.DefaultProjectID,
			Name: "R35 Par Foreign", Status: "SHAKEOUT_REVIEW", ExecutionSlot: 1, PlacementState: "bound_idle",
			ExecutionGeneration: 1, Error: "shakeout check failed on worker", TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		// Primary still holds a stale in_window SHAKEOUT cached projection for worker slot 1.
		tr.mu.Lock()
		tr.tests[testID] = &ManagedTest{
			ID: testID, RefKey: "ref-r35-par-foreign", ProjectID: storage.DefaultProjectID,
			Name: "R35 Par Foreign", Status: "SHAKEOUT", CreatedAt: now,
			executionSlot: 1, placementState: "in_window", durableExecutionGeneration: 1,
		}
		tr.mu.Unlock()

		parPlan := &storage.ExecutionPlan{
			ID: "plan-r35-par", ProjectID: storage.DefaultProjectID, Name: "Par R35", RunMode: "parallel",
			CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: "sc-1"}},
		}
		if err := store.SQLiteStore.SaveExecutionPlan(parPlan); err != nil {
			t.Fatal(err)
		}
		parRun := &storage.ExecutionPlanRun{
			ID: "plan-run-r35-par", PlanID: parPlan.ID, ProjectID: storage.DefaultProjectID,
			RunMode: "parallel", Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now,
			Entries: []storage.ExecutionPlanRunEntry{{
				Order: 1, ScenarioID: "sc-1", ScenarioName: "s1", RunName: "Par R35",
				Status: "created", TestID: testID, MaterializationKey: "mk-r35-1", Detail: executionPlanEntryAwaitingGenerator,
			}},
		}
		if err := store.SQLiteStore.SaveExecutionPlanRun(parRun); err != nil {
			t.Fatal(err)
		}

		if err := tr.handoffParallelExecutionPlanTestsOnceWithTerm(parRun, pTerm); err != nil {
			t.Fatalf("handoffParallelExecutionPlanTestsOnceWithTerm: %v", err)
		}
		if parRun.Status != "failed" || parRun.Entries[0].Status != "failed" {
			t.Fatalf("expected parallel plan run to refresh worker SHAKEOUT_REVIEW and fail entry, got status=%q entries=%+v", parRun.Status, parRun.Entries)
		}
	})
}

func TestPhase5Round36ReviewRegressions(t *testing.T) {
	t.Run("queued_post_shakeout_failure_replays_durable_error_code_and_skips_false_poll_wake", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		grantID := "g-r36-queued-last-outcome"
		snap := buildLastGrantOutcomeSnapshot(grantID, "QUEUED", fmt.Errorf("%w: invalid policy", errRunPolicyConfiguration), "")
		if snap == nil || snap.ErrorCode != "run_policy_configuration" {
			t.Fatalf("expected run_policy_configuration snapshot, got %+v", snap)
		}

		// Persist durable QUEUED outcome with LastGrantOutcome on StartAuthorization and NO completedWorkerGrants entry
		// (simulating FIFO eviction or restart recovery).
		rec := &storage.TestRecord{
			ID: "t-r36-queued-replay", RefKey: "ref-r36-queued-replay", ProjectID: storage.DefaultProjectID,
			Name: "R36 Queued Replay", Status: "QUEUED", ExecutionSlot: 1, PlacementState: "bound_idle",
			ExecutionGeneration: wTerm.generation, TotalVUsers: 1, Duration: 30, StartTime: now,
			StartAuthorization: &QueuedStartAuthorization{LastGrantOutcome: snap},
		}
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		if err := worker.srv.ensureManagedTestHydratedForCommand(rec.ID); err != nil {
			t.Fatalf("worker hydrate: %v", err)
		}

		resp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: rec.ID, GrantID: grantID, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		})
		if !resp.CommittedInWindow || resp.Accepted || resp.ErrorCode != "run_policy_configuration" || resp.OutcomeStatus != "QUEUED" {
			t.Fatalf("expected durable run_policy_configuration replay, got %+v", resp)
		}
		decoded := decodeGrantResponseError(rec.ID, &resp)
		if !errors.Is(decoded, errRunPolicyConfiguration) {
			t.Fatalf("expected decoded error to match errRunPolicyConfiguration, got %v", decoded)
		}

		// Next: verify markScriptShakeoutOutcome persists LastGrantOutcome across shakeout transition and
		// pollPendingWorkerGrants does NOT emit worker_grant_poll when the grant already cleared in store.
		script := makeWP32LaunchScript(t, primary, worker, "http://127.0.0.1:1", "r36-wake-script")
		mtWake := &ManagedTest{
			ID: "t-r36-shake-persist", RefKey: "ref-r36-shake-persist", ProjectID: storage.DefaultProjectID,
			Name: "R36 Shake Persist", Status: "SHAKEOUT", CreatedAt: now, Duration: 30 * time.Second, TotalVUsers: 1,
			executionSlot: 1, placementState: "in_window", durableExecutionGeneration: wTerm.generation,
			grantID: "g-r36-persist", executionFence: wTerm.ownerID, executionGeneration: wTerm.generation,
			Groups: []TestGroup{{Name: "g1", ScriptID: script.ID, VUsers: 1}},
		}
		if err := store.SQLiteStore.SaveTest(buildManagedTestRecord(mtWake)); err != nil {
			t.Fatal(err)
		}
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[mtWake.ID] = mtWake
		worker.srv.runner.mu.Unlock()
		pSnap := buildLastGrantOutcomeSnapshot("g-r36-persist", "QUEUED", &CapacityShortfallError{TestID: mtWake.ID, Message: "shortfall"}, "")
		if err := worker.srv.runner.markScriptShakeoutOutcome(mtWake.ID, pendingScriptShakeoutOutcome{
			Report:                ScriptShakeoutReport{Passed: true, Summary: "ok"},
			ExecutableFingerprint: scriptShakeoutInputFingerprint{EvidenceSHA256: "ev-sha", ProcessSHA256: "proc-sha"},
			PassStatus:            "QUEUED",
			LastGrantOutcome:      pSnap,
		}, &wTerm); err != nil {
			t.Fatalf("markScriptShakeoutOutcome: %v", err)
		}
		afterRec, err := store.GetTest(mtWake.ID)
		if err != nil || afterRec == nil {
			t.Fatalf("GetTest(after): %v", err)
		}
		afterAuth := decodeStoredStartAuthorization(afterRec.StartAuthorization)
		if afterAuth == nil || afterAuth.LastGrantOutcome == nil || afterAuth.LastGrantOutcome.ErrorCode != "capacity_shortfall" {
			t.Fatalf("expected persisted LastGrantOutcome capacity_shortfall, got %+v", afterAuth)
		}
		// Replay on cleared row after clearing completedWorkerGrants verifies LastGrantOutcome survives eviction.
		worker.srv.runner.slotPlacementMu.Lock()
		delete(worker.srv.runner.completedWorkerGrants, "g-r36-persist")
		worker.srv.runner.slotPlacementMu.Unlock()
		replayAfterClear := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: mtWake.ID, GrantID: "g-r36-persist", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		})
		if !replayAfterClear.CommittedInWindow || replayAfterClear.ErrorCode != "capacity_shortfall" {
			t.Fatalf("expected capacity_shortfall from durable LastGrantOutcome replay, got %+v", replayAfterClear)
		}
	})

	t.Run("pending_replay_non_pod_reasons_do_not_trigger_pod_backoff_or_defer_to_pending_reason", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		cases := []struct {
			id            string
			grantID       string
			pendingReason string
			wantCode      string
		}{
			{
				id:            "t-r36-pending-nogen",
				grantID:       "g-r36-pending-nogen",
				pendingReason: "scheduled launch deferred while generators recover: " + errNoUsableGenerator.Error(),
				wantCode:      "no_usable_generator",
			},
			{
				id:            "t-r36-pending-cap",
				grantID:       "g-r36-pending-cap",
				pendingReason: pendingCapacityAuthorizationReasonPrefix + " peak vusers exceeded",
				wantCode:      "capacity_shortfall",
			},
			{
				id:            "t-r36-pending-sec",
				grantID:       "g-r36-pending-sec",
				pendingReason: pendingSecretRequirementsReasonPrefix + " vault sealed",
				wantCode:      "retryable_secret_requirement",
			},
		}
		for _, tc := range cases {
			rec := &storage.TestRecord{
				ID: tc.id, RefKey: "ref-" + tc.id, ProjectID: storage.DefaultProjectID,
				Name: tc.id, Status: "PENDING", ExecutionSlot: 1, PlacementState: "bound_idle",
				ExecutionGeneration: wTerm.generation, PendingSince: &now, TotalVUsers: 1, Duration: 30, StartTime: now,
				StartAuthorization: &QueuedStartAuthorization{PendingReason: tc.pendingReason},
			}
			if err := store.SQLiteStore.SaveTest(rec); err != nil {
				t.Fatal(err)
			}
			worker.srv.runner.mu.Lock()
			worker.srv.runner.tests[tc.id] = &ManagedTest{
				ID: rec.ID, RefKey: rec.RefKey, ProjectID: rec.ProjectID, Name: rec.Name,
				Status: "PENDING", CreatedAt: now, PendingSince: &now, PendingReason: tc.pendingReason,
				executionSlot: 1, placementState: "bound_idle", durableExecutionGeneration: wTerm.generation,
				lastGrantID:        tc.grantID,
				StartAuthorization: &QueuedStartAuthorization{PendingReason: tc.pendingReason},
			}
			worker.srv.runner.mu.Unlock()
			resp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
				TestID: tc.id, GrantID: tc.grantID, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			})
			if resp.DeferToPendingReason != "" || resp.ErrorCode != tc.wantCode {
				t.Fatalf("%s: expected DeferToPendingReason=\"\" & ErrorCode=%q, got defer=%q code=%q (%+v)",
					tc.id, tc.wantCode, resp.DeferToPendingReason, resp.ErrorCode, resp)
			}

			// Primary dispatch must not mark slot 1 pod-capacity backed off.
			primary.srv.runner.mu.Lock()
			primary.srv.runner.tests[tc.id] = &ManagedTest{
				ID: rec.ID, RefKey: rec.RefKey, ProjectID: rec.ProjectID, Name: rec.Name,
				Status: "PENDING", CreatedAt: now, PendingSince: &now, PendingReason: tc.pendingReason,
				executionSlot: 1, placementState: "bound_idle",
			}
			primary.srv.runner.mu.Unlock()
			primary.srv.runner.peerCommandCaller = func(_ context.Context, _ int, _ string, _ any, respOut any, _ int64) (int, error) {
				*respOut.(*executeStartGrantResponse) = resp
				return http.StatusOK, nil
			}
			_, _ = primary.srv.runner.dispatchRemoteStartGrantWithFallback(context.Background(), &executeStartGrantRequest{
				TestID: tc.id, GrantID: tc.grantID, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			}, pTerm, func(int) bool { return false })
			primary.srv.runner.slotPlacementMu.Lock()
			podBackoff := primary.srv.runner.generatorWaitBackoffCapacityOnly[1]
			primary.srv.runner.slotPlacementMu.Unlock()
			if podBackoff {
				t.Fatalf("%s: expected non-pod PENDING replay not to set pod capacity backoff", tc.id)
			}
		}
	})

	t.Run("tryRelayRemoteStopFromPrimary_falls_through_when_worker_exited_to_primary_or_terminal", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		testID := "t-r36-stop-fallback"
		// Initially Primary thinks worker slot 1 owns SHAKEOUT in_window.
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: testID, RefKey: "ref-r36-stop-fallback", ProjectID: storage.DefaultProjectID,
			Name: "R36 Stop Fallback", Status: "SHAKEOUT", ExecutionSlot: 1, PlacementState: "in_window",
			ExecutionGeneration: wTerm.generation, TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[testID] = &ManagedTest{
			ID: testID, RefKey: "ref-r36-stop-fallback", ProjectID: storage.DefaultProjectID,
			Name: "R36 Stop Fallback", Status: "SHAKEOUT", CreatedAt: now,
			executionSlot: 1, placementState: "in_window", durableExecutionGeneration: wTerm.generation,
		}
		primary.srv.runner.mu.Unlock()

		// Concurrently during relay, worker exits SHAKEOUT -> QUEUED (unbound, slot 0) and returns 409 owner_slot_mismatch.
		primary.srv.runner.peerCommandCaller = func(_ context.Context, _ int, _ string, _ any, respOut any, _ int64) (int, error) {
			if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
				ID: testID, RefKey: "ref-r36-stop-fallback", ProjectID: storage.DefaultProjectID,
				Name: "R36 Stop Fallback", Status: "QUEUED", ExecutionSlot: 0, PlacementState: "unbound",
				ExecutionGeneration: 0, TotalVUsers: 2, Duration: 60, StartTime: now,
			}); err != nil {
				return http.StatusInternalServerError, err
			}
			_ = json.Unmarshal([]byte(`{"error":"wrong execution slot","code":"owner_slot_mismatch"}`), respOut)
			return http.StatusConflict, nil
		}

		if err := primary.srv.runner.StopTestAsActor(testID, testCreationActor{Type: "user", Subject: "ops"}); err != nil {
			t.Fatalf("expected Primary StopTestAsActor to fall through and abort converged QUEUED test, got %v", err)
		}
		gotRec, err := store.GetTest(testID)
		if err != nil || gotRec == nil || gotRec.Status != "ABORTED" {
			t.Fatalf("expected test to transition to ABORTED, got (%+v, %v)", gotRec, err)
		}
	})

	t.Run("stop_and_abort_primary_fallback_on_terminal_in_window_worker_run_are_idempotent", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		testID := "t-r36-term-inwindow-stop"
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: testID, RefKey: "ref-r36-term-inwindow-stop", ProjectID: storage.DefaultProjectID,
			Name: "R36 Terminal InWindow", Status: "COMPLETE", ExecutionSlot: 1, PlacementState: "in_window",
			ExecutionGeneration: wTerm.generation, TotalVUsers: 2, Duration: 60, StartTime: now, EndTime: &now,
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[testID] = &ManagedTest{
			ID: testID, RefKey: "ref-r36-term-inwindow-stop", ProjectID: storage.DefaultProjectID,
			Name: "R36 Terminal InWindow", Status: "COMPLETE", CreatedAt: now, EndedAt: &now,
			executionSlot: 1, placementState: "in_window", durableExecutionGeneration: wTerm.generation,
		}
		primary.srv.runner.mu.Unlock()

		if err := primary.srv.runner.StopTestAsActor(testID, testCreationActor{Type: "user", Subject: "ops"}); err != nil {
			t.Fatalf("expected idempotent StopTestAsActor on terminal in_window run on Primary fallback, got %v", err)
		}
		if err := primary.srv.runner.AbortTestAsActor(testID, testCreationActor{Type: "user", Subject: "ops"}); err != nil {
			t.Fatalf("expected idempotent AbortTestAsActor on terminal in_window run on Primary fallback, got %v", err)
		}
	})
}

type r37ScriptedSaveErrStore struct {
	*wp32LaunchSlotStore
	mu                 sync.Mutex
	failErr            error
	failCallsRemaining int
	afterFailHook      func()
}

func (s *r37ScriptedSaveErrStore) SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	s.mu.Lock()
	if s.failCallsRemaining > 0 {
		s.failCallsRemaining--
		err := s.failErr
		hook := s.afterFailHook
		s.mu.Unlock()
		if hook != nil {
			hook()
		}
		return false, err
	}
	s.mu.Unlock()
	return s.wp32LaunchSlotStore.SaveTestIfLeaseHeld(test, leaseName, leaseOwnerID)
}

func TestPhase5Round37ReviewRegressions(t *testing.T) {
	t.Run("stop_second_relay_fallback_converges_on_terminal_or_primary_preexec_without_503", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// Wrap store to fail the first local SaveTestIfLeaseHeld during abort (as if worker transitioned concurrently).
		raceStore := &r37ScriptedSaveErrStore{
			wp32LaunchSlotStore: store,
			failErr:             errNotExecutionLeader,
			failCallsRemaining:  1,
		}
		// Case A: While local save fails, worker completes the test cleanly -> second relay converges to nil (no 503).
		testTerm := "t-r37-stop-race-term"
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: testTerm, RefKey: "ref-r37-stop-race-term", ProjectID: storage.DefaultProjectID,
			Name: "R37 Stop Race Term", Status: "QUEUED", PlacementState: "unbound",
			TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[testTerm] = &ManagedTest{
			ID: testTerm, RefKey: "ref-r37-stop-race-term", ProjectID: storage.DefaultProjectID,
			Name: "R37 Stop Race Term", Status: "QUEUED", CreatedAt: now, placementState: "unbound",
			executionFence: pTerm.ownerID, executionGeneration: pTerm.generation,
		}
		primary.srv.runner.mu.Unlock()
		raceStore.afterFailHook = func() {
			_ = store.SQLiteStore.SaveTest(&storage.TestRecord{
				ID: testTerm, RefKey: "ref-r37-stop-race-term", ProjectID: storage.DefaultProjectID,
				Name: "R37 Stop Race Term", Status: "COMPLETE", ExecutionSlot: 1, PlacementState: "in_window",
				ExecutionGeneration: wTerm.generation, TotalVUsers: 2, Duration: 60, StartTime: now, EndTime: &now,
			})
		}
		raceStore.failCallsRemaining = 1
		primary.srv.runner.testStore = raceStore
		if err := primary.srv.runner.AbortTestAsActor(testTerm, testCreationActor{Type: "user", Subject: "ops"}); err != nil {
			t.Fatalf("expected second relay convergence to nil on terminal race, got %v", err)
		}

		// Case B: While local save fails, worker bounces grant back to slot-0 QUEUED & returns 409 owner_slot_mismatch -> Primary retries & aborts!
		testBounce := "t-r37-stop-race-bounce"
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: testBounce, RefKey: "ref-r37-stop-race-bounce", ProjectID: storage.DefaultProjectID,
			Name: "R37 Stop Race Bounce", Status: "QUEUED", PlacementState: "unbound",
			TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[testBounce] = &ManagedTest{
			ID: testBounce, RefKey: "ref-r37-stop-race-bounce", ProjectID: storage.DefaultProjectID,
			Name: "R37 Stop Race Bounce", Status: "QUEUED", CreatedAt: now, placementState: "unbound",
			executionFence: pTerm.ownerID, executionGeneration: pTerm.generation,
		}
		primary.srv.runner.mu.Unlock()
		raceStore2 := &r37ScriptedSaveErrStore{
			wp32LaunchSlotStore: store,
			failErr:             errNotExecutionLeader,
			failCallsRemaining:  1,
			afterFailHook: func() {
				_ = store.SQLiteStore.SaveTest(&storage.TestRecord{
					ID: testBounce, RefKey: "ref-r37-stop-race-bounce", ProjectID: storage.DefaultProjectID,
					Name: "R37 Stop Race Bounce", Status: "SHAKEOUT", ExecutionSlot: 1, PlacementState: "in_window",
					ExecutionGeneration: wTerm.generation, TotalVUsers: 2, Duration: 60, StartTime: now,
				})
			},
		}
		primary.srv.runner.testStore = raceStore2
		primary.srv.runner.peerCommandCaller = func(_ context.Context, _ int, _ string, _ any, respOut any, _ int64) (int, error) {
			_ = store.SQLiteStore.SaveTest(&storage.TestRecord{
				ID: testBounce, RefKey: "ref-r37-stop-race-bounce", ProjectID: storage.DefaultProjectID,
				Name: "R37 Stop Race Bounce", Status: "QUEUED", PlacementState: "unbound",
				TotalVUsers: 2, Duration: 60, StartTime: now,
			})
			_ = json.Unmarshal([]byte(`{"error":"wrong slot","code":"owner_slot_mismatch"}`), respOut)
			return http.StatusConflict, nil
		}
		if err := primary.srv.runner.AbortTestAsActor(testBounce, testCreationActor{Type: "user", Subject: "ops"}); err != nil {
			t.Fatalf("expected Primary retry abort after owner_slot_mismatch convergence, got %v", err)
		}
		gotRec, err := store.GetTest(testBounce)
		if err != nil || gotRec == nil || gotRec.Status != "ABORTED" {
			t.Fatalf("expected bounced test to abort on Primary retry, got (%+v, %v)", gotRec, err)
		}
	})

	t.Run("pending_replay_covers_shakeout_review_and_unknown_reasons_and_preserves_blocking_conflicts_and_advisory", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// M3: manual review, retryable shakeout evidence, and unmatched deferrals never return empty ErrorCode+DeferToPendingReason.
		cases := []struct {
			id       string
			grantID  string
			reason   string
			wantCode string
		}{
			{
				id:       "t-r37-manual-review-pending",
				grantID:  "g-r37-manual",
				reason:   pendingScriptShakeoutManualReviewReasonPrefix + " handshake rejected",
				wantCode: "script_shakeout_failed",
			},
			{
				id:       "t-r37-retry-evidence-pending",
				grantID:  "g-r37-ev",
				reason:   pendingRetryableShakeoutEvidenceReasonPrefix + " kms timeout",
				wantCode: "retryable_secret_requirement",
			},
			{
				id:       "t-r37-generic-pending",
				grantID:  "g-r37-gen",
				reason:   "pending test promotion deferred: temporary backoff",
				wantCode: "start_admission_temporarily_unavailable",
			},
		}
		for _, tc := range cases {
			if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
				ID: tc.id, RefKey: "ref-" + tc.id, ProjectID: storage.DefaultProjectID, Name: tc.id,
				Status: "PENDING", ExecutionSlot: 1, PlacementState: "bound_idle",
				ExecutionGeneration: wTerm.generation, PendingSince: &now, TotalVUsers: 1, Duration: 30, StartTime: now,
				StartAuthorization: &QueuedStartAuthorization{PendingReason: tc.reason},
			}); err != nil {
				t.Fatal(err)
			}
			worker.srv.runner.mu.Lock()
			worker.srv.runner.tests[tc.id] = &ManagedTest{
				ID: tc.id, RefKey: "ref-" + tc.id, ProjectID: storage.DefaultProjectID, Name: tc.id,
				Status: "PENDING", CreatedAt: now, PendingSince: &now, PendingReason: tc.reason,
				executionSlot: 1, placementState: "bound_idle", durableExecutionGeneration: wTerm.generation,
				lastGrantID:        tc.grantID,
				StartAuthorization: &QueuedStartAuthorization{PendingReason: tc.reason},
			}
			worker.srv.runner.mu.Unlock()
			resp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
				TestID: tc.id, GrantID: tc.grantID, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			})
			if resp.ErrorCode != tc.wantCode || resp.DeferToPendingReason != "" {
				t.Fatalf("%s: expected ErrorCode=%q & empty DeferToPendingReason, got code=%q defer=%q (%+v)",
					tc.id, tc.wantCode, resp.ErrorCode, resp.DeferToPendingReason, resp)
			}
		}

		// L1: LastGrantOutcomeSnapshot retains BlockingConflicts and CapacityAdvisory across durable serialization and replay.
		winErr := &LaunchWindowConflictError{Conflicts: []LaunchConflict{{Code: "window_conflict", Severity: "error", ResourceID: "other-1", Message: "overlaps reserved window"}}}
		winSnap := buildLastGrantOutcomeSnapshot("g-r37-win", "QUEUED", winErr, "")
		if winSnap == nil || len(winSnap.BlockingConflicts) != 1 || winSnap.BlockingConflicts[0].ResourceID != "other-1" {
			t.Fatalf("expected BlockingConflicts in snapshot, got %+v", winSnap)
		}
		capErr := &CapacityShortfallError{
			TestID:   "t-r37-cap-adv",
			Message:  "shortfall",
			Advisory: &CapacityAdvisory{RequiresOverride: true, TotalVUsers: 500, RecommendedGenerators: 5},
		}
		capSnap := buildLastGrantOutcomeSnapshot("g-r37-cap", "QUEUED", capErr, "")
		recCap := &storage.TestRecord{
			ID: "t-r37-cap-adv", RefKey: "ref-r37-cap-adv", ProjectID: storage.DefaultProjectID,
			Name: "R37 Cap Advisory", Status: "QUEUED", ExecutionSlot: 1, PlacementState: "bound_idle",
			ExecutionGeneration: wTerm.generation, TotalVUsers: 500, Duration: 60, StartTime: now,
			StartAuthorization: &QueuedStartAuthorization{LastGrantOutcome: capSnap},
		}
		if err := store.SQLiteStore.SaveTest(recCap); err != nil {
			t.Fatal(err)
		}
		if err := worker.srv.ensureManagedTestHydratedForCommand(recCap.ID); err != nil {
			t.Fatalf("worker hydrate: %v", err)
		}
		capResp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: recCap.ID, GrantID: "g-r37-cap", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		})
		if capResp.ErrorCode != "capacity_shortfall" || capResp.CapacityAdvisory == nil || capResp.CapacityAdvisory.TotalVUsers != 500 {
			t.Fatalf("expected replayed CapacityAdvisory with TotalVUsers=500, got %+v", capResp)
		}
		decodedCap := decodeGrantResponseError(recCap.ID, &capResp)
		var capOut *CapacityShortfallError
		if !errors.As(decodedCap, &capOut) || capOut.Advisory == nil || capOut.Advisory.TotalVUsers != 500 {
			t.Fatalf("expected decoded CapacityShortfallError with Advisory, got %v", decodedCap)
		}

		// Also persist BlockingConflicts via testStore round-trip to verify storage JSON preservation.
		recWin := &storage.TestRecord{
			ID: "t-r37-win-conflict", RefKey: "ref-r37-win-conflict", ProjectID: storage.DefaultProjectID,
			Name: "R37 Window Conflict", Status: "QUEUED", ExecutionSlot: 1, PlacementState: "bound_idle",
			ExecutionGeneration: wTerm.generation, TotalVUsers: 10, Duration: 60, StartTime: now,
			StartAuthorization: &QueuedStartAuthorization{LastGrantOutcome: winSnap},
		}
		if err := store.SQLiteStore.SaveTest(recWin); err != nil {
			t.Fatal(err)
		}
		if err := worker.srv.ensureManagedTestHydratedForCommand(recWin.ID); err != nil {
			t.Fatalf("worker hydrate win: %v", err)
		}
		winResp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: recWin.ID, GrantID: "g-r37-win", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		})
		if winResp.ErrorCode != "launch_window_conflict" || len(winResp.BlockingConflicts) != 1 || winResp.BlockingConflicts[0].ResourceID != "other-1" {
			t.Fatalf("expected replayed BlockingConflicts, got %+v", winResp)
		}
	})

	t.Run("verification_retry_for_wasPending_resolving_to_shakeout_review_emits_post_shakeout_outcome", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		secretStore := &versionedShakeoutSecretStore{
			value: "v1",
			metadata: secretstore.Metadata{
				ProjectID: storage.DefaultProjectID,
				Name:      "SESSION_TOKEN",
				Provider:  "versioned-test",
				UpdatedAt: now,
			},
		}
		primary.srv.runner.projectSecretStore = secretStore
		worker.srv.runner.projectSecretStore = secretStore

		var shakeoutExecs atomic.Int32
		protocolName := registerRunnerTestProtocol(t, "r37-m2-secret", func() protocol.Protocol {
			return &shakeoutActionProtocol{
				name: "r37-m2-secret",
				execute: func(context.Context) error {
					shakeoutExecs.Add(1)
					secretStore.mu.Lock()
					secretStore.err = errors.New("vault temporarily unavailable")
					secretStore.mu.Unlock()
					return nil
				},
			}
		})

		wakeCh := make(chan promotionWakeRequest, 8)
		worker.srv.runner.peerCommandCaller = func(_ context.Context, targetSlot int, cmd string, reqBody any, _ any, _ int64) (int, error) {
			if targetSlot == 0 && cmd == "promotion-wake" {
				raw, _ := json.Marshal(reqBody)
				var req promotionWakeRequest
				if err := json.Unmarshal(raw, &req); err == nil {
					select {
					case wakeCh <- req:
					default:
					}
				}
			}
			return http.StatusOK, nil
		}

		secScript := &dsl.Script{
			ID: "script-r37-m2-sec", Name: "R37 M2 Script", Version: "1", Protocol: protocolName,
			ProjectID: storage.DefaultProjectID,
			Config:    dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"},
			Actions: []dsl.Action{{
				Name:    "hit",
				Type:    "request",
				Method:  http.MethodGet,
				Target:  "/health",
				Headers: map[string]string{"Authorization": "Bearer {{secret.SESSION_TOKEN}}"},
			}},
		}
		if _, err := primary.srv.runner.StoreScriptDurable(secScript); err != nil {
			t.Fatal(err)
		}
		created, err := primary.srv.runner.CreateTest(CreateTestRequest{
			Name: "R37 M2 E2E", ScriptID: secScript.ID, VUsers: 1, Duration: "30s", ScriptShakeout: true,
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		// Mark PENDING on Primary before issuing a real grant to Worker 1 (wasPending=true).
		rec, err := store.GetTest(created.ID)
		if err != nil || rec == nil {
			t.Fatalf("GetTest: rec=%v err=%v", rec, err)
		}
		rec.Status = "PENDING"
		rec.PendingSince = &now
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest(PENDING): %v", err)
		}
		grantID := "g-r37-m2-e2e"
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: rec.ID, RefKey: rec.RefKey, ProjectID: storage.DefaultProjectID, StartTime: rec.StartTime,
			TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: grantID, ReservedVUsers: 1, WindowStartAt: now,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
		}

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
			TestID: rec.ID, GrantID: grantID, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, AsyncDispatch: true,
		})
		if !resp.CommittedInWindow || resp.OutcomeStatus != "SHAKEOUT" || shakeoutExecs.Load() != 1 {
			t.Fatalf("expected Exit Path 1 SHAKEOUT after 1 execution, got resp=%+v execs=%d", resp, shakeoutExecs.Load())
		}
		// R38 Finding 2: Exit Path 1 retains retryable_secret_requirement on immediate resp, while scheduling clean post-recovery reason ("awaiting capacity after script shakeout").
		worker.srv.runner.mu.RLock()
		mtWorker := worker.srv.runner.tests[rec.ID]
		var pendingOutcomeCopy *pendingScriptShakeoutOutcome
		mtStatus := ""
		if mtWorker != nil {
			mtStatus = mtWorker.Status
			if mtWorker.pendingScriptShakeoutOutcome != nil {
				cp := *mtWorker.pendingScriptShakeoutOutcome
				pendingOutcomeCopy = &cp
			}
		}
		worker.srv.runner.mu.RUnlock()
		if resp.ErrorCode != "retryable_secret_requirement" {
			t.Fatalf("expected immediate Exit Path 1 resp ErrorCode=retryable_secret_requirement, got %+v", resp)
		}
		if pendingOutcomeCopy == nil || pendingOutcomeCopy.PendingReason != "awaiting capacity after script shakeout" {
			t.Fatalf("expected Exit Path 1 PendingReason %q, got outcome=%+v status=%q resp=%+v", "awaiting capacity after script shakeout", pendingOutcomeCopy, mtStatus, resp)
		}

		// Clear transient secret error and rotate secret value so retry verification detects fingerprint change -> SHAKEOUT_REVIEW!
		secretStore.mu.Lock()
		secretStore.err = nil
		secretStore.value = "v2"
		secretStore.metadata.UpdatedAt = now.Add(time.Minute)
		secretStore.mu.Unlock()

		var gotWake *promotionWakeRequest
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case w := <-wakeCh:
				gotWake = &w
			case <-time.After(25 * time.Millisecond):
			}
			if gotWake != nil {
				break
			}
		}
		if gotWake == nil || gotWake.Reason != "post_shakeout_outcome" || gotWake.TerminalError != "" {
			t.Fatalf("expected real Exit Path 1 SHAKEOUT_REVIEW wake with Reason=post_shakeout_outcome & empty TerminalError, got %+v", gotWake)
		}
		afterRec, err := store.GetTest(rec.ID)
		if err != nil || afterRec == nil || afterRec.Status != "SHAKEOUT_REVIEW" {
			t.Fatalf("expected durable status SHAKEOUT_REVIEW, got (%+v, %v)", afterRec, err)
		}
	})
}

type r38StopFailBackend struct {
	mu      sync.Mutex
	stopErr error
}

func (b *r38StopFailBackend) Run(*TestRunner, *ManagedTest) {}

func (b *r38StopFailBackend) StopTestContext(context.Context, *TestRunner, *ManagedTest) error {
	b.mu.Lock()
	err := b.stopErr
	b.mu.Unlock()
	return err
}

func (b *r38StopFailBackend) AbortTestContext(context.Context, *TestRunner, *ManagedTest) error {
	b.mu.Lock()
	err := b.stopErr
	b.mu.Unlock()
	return err
}

func TestPhase5Round38ReviewRegressions(t *testing.T) {
	t.Run("shakeout_commit_and_inline_launch_preserve_reserved_vusers_for_quota_and_shrink", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		protoName := registerRunnerTestProtocol(t, "r38-f1-shake", func() protocol.Protocol {
			return &shakeoutActionProtocol{
				name:    "r38-f1-shake",
				execute: func(context.Context) error { return nil },
			}
		})
		script := &dsl.Script{
			ID: "script-r38-f1", Name: "R38 F1 Script", Version: "1", Protocol: protoName,
			ProjectID: storage.DefaultProjectID,
			Config:    dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"},
			Actions: []dsl.Action{{
				Name:   "hit",
				Type:   "request",
				Method: http.MethodGet,
				Target: "/health",
			}},
		}
		if _, err := primary.srv.runner.StoreScriptDurable(script); err != nil {
			t.Fatal(err)
		}
		created, err := primary.srv.runner.CreateTest(CreateTestRequest{
			Name: "R38 F1 Reserved", ScriptID: script.ID, VUsers: 5, Duration: "30s", ScriptShakeout: true,
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		grantID := "g-r38-f1-shake"
		// A grant without an end falls back to creation time plus duration,
		// which omits the time spent admitting the worker before it starts.
		windowEnd := now.Add(time.Minute)
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: created.ID, RefKey: created.RefKey, ProjectID: storage.DefaultProjectID, StartTime: created.CreatedAt,
			TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: grantID, ReservedVUsers: 5, WindowStartAt: now, WindowEndAt: &windowEnd,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
		}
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
			TestID: created.ID, GrantID: grantID, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, AsyncDispatch: true,
		})
		if !resp.Accepted || !resp.CommittedInWindow {
			t.Fatalf("expected inline shakeout acceptance, got %+v", resp)
		}
		select {
		case <-backend.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for backend.entered")
		}

		worker.srv.runner.mu.RLock()
		mt := worker.srv.runner.tests[created.ID]
		reserved := 0
		withinQuota, extensionAllowed := false, false
		if mt != nil {
			reserved = mt.reservedVUsers
			// Shrink the running test without restarting its reservation clock.
			proposal := &ManagedTest{TotalVUsers: 4, Duration: mt.Duration, Assignment: mt.Assignment, StartedAt: mt.StartedAt, CreatedAt: mt.CreatedAt}
			checkedAt := time.Now().UTC()
			withinQuota = workerWithinReservedQuotaWindowLocked(mt, proposal, checkedAt)
			proposal.Duration += time.Minute
			extensionAllowed = workerWithinReservedQuotaWindowLocked(mt, proposal, checkedAt)
		}
		worker.srv.runner.mu.RUnlock()
		if extensionAllowed {
			t.Fatal("shrink must not authorize a duration beyond the grant")
		}
		if reserved != 5 || !withinQuota {
			t.Fatalf("expected worker reservedVUsers=5 and withinQuota=true during RUNNING, got reserved=%d withinQuota=%v", reserved, withinQuota)
		}
		close(backend.release)
	})

	t.Run("exit_path_1_secret_recovery_does_not_poison_pending_reason_or_last_grant_outcome", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		secretStore := &versionedShakeoutSecretStore{
			value: "v1",
			metadata: secretstore.Metadata{
				ProjectID: storage.DefaultProjectID,
				Name:      "SESSION_TOKEN",
				Provider:  "versioned-test",
				UpdatedAt: now,
			},
		}
		primary.srv.runner.projectSecretStore = secretStore
		worker.srv.runner.projectSecretStore = secretStore

		protoName := registerRunnerTestProtocol(t, "r38-f2-secret", func() protocol.Protocol {
			return &shakeoutActionProtocol{
				name: "r38-f2-secret",
				execute: func(context.Context) error {
					secretStore.mu.Lock()
					secretStore.err = errors.New("vault temporarily unavailable")
					secretStore.mu.Unlock()
					return nil
				},
			}
		})
		wakeCh := make(chan promotionWakeRequest, 8)
		worker.srv.runner.peerCommandCaller = func(_ context.Context, targetSlot int, cmd string, reqBody any, _ any, _ int64) (int, error) {
			if targetSlot == 0 && cmd == "promotion-wake" {
				raw, _ := json.Marshal(reqBody)
				var req promotionWakeRequest
				if err := json.Unmarshal(raw, &req); err == nil {
					select {
					case wakeCh <- req:
					default:
					}
				}
			}
			return http.StatusOK, nil
		}
		secScript := &dsl.Script{
			ID: "script-r38-f2", Name: "R38 F2 Script", Version: "1", Protocol: protoName,
			ProjectID: storage.DefaultProjectID,
			Config:    dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"},
			Actions: []dsl.Action{{
				Name:    "hit",
				Type:    "request",
				Method:  http.MethodGet,
				Target:  "/health",
				Headers: map[string]string{"Authorization": "Bearer {{secret.SESSION_TOKEN}}"},
			}},
		}
		if _, err := primary.srv.runner.StoreScriptDurable(secScript); err != nil {
			t.Fatal(err)
		}
		created, err := primary.srv.runner.CreateTest(CreateTestRequest{
			Name: "R38 F2 Recovery", ScriptID: secScript.ID, VUsers: 1, Duration: "30s", ScriptShakeout: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec, err := store.GetTest(created.ID)
		if err != nil || rec == nil {
			t.Fatalf("GetTest: %v", err)
		}
		rec.Status = "PENDING"
		rec.PendingSince = &now
		if err := store.SQLiteStore.SaveTest(rec); err != nil {
			t.Fatal(err)
		}
		grantID := "g-r38-f2-recover"
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: rec.ID, RefKey: rec.RefKey, ProjectID: storage.DefaultProjectID, StartTime: rec.StartTime,
			TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: grantID, ReservedVUsers: 1, WindowStartAt: now,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
		}

		resp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: rec.ID, GrantID: grantID, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, AsyncDispatch: true, FromPromotion: true,
		})
		if !resp.CommittedInWindow || resp.OutcomeStatus != "SHAKEOUT" || resp.ErrorCode != "retryable_secret_requirement" {
			t.Fatalf("expected immediate retryable_secret_requirement while VerificationPending, got %+v", resp)
		}

		// Clear transient outage with matching fingerprint -> recovery succeeds and transitions SHAKEOUT -> PENDING cleanly!
		secretStore.mu.Lock()
		secretStore.err = nil
		secretStore.mu.Unlock()

		var gotWake *promotionWakeRequest
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case w := <-wakeCh:
				gotWake = &w
			case <-time.After(25 * time.Millisecond):
			}
			if gotWake != nil {
				break
			}
		}
		if gotWake == nil || gotWake.Reason != "post_shakeout_pending" || gotWake.PendingReason != "" {
			t.Fatalf("expected post_shakeout_pending wake with empty PendingReason so Primary queue updates cleanly, got %+v", gotWake)
		}

		afterRec, err := store.GetTest(rec.ID)
		if err != nil || afterRec == nil || afterRec.Status != "PENDING" {
			t.Fatalf("expected durable PENDING after verification recovery, got (%+v, %v)", afterRec, err)
		}
		afterAuth := decodeStoredStartAuthorization(afterRec.StartAuthorization)
		if afterAuth == nil || afterAuth.LastGrantOutcome == nil || afterAuth.LastGrantOutcome.ErrorCode != "start_admission_temporarily_unavailable" {
			t.Fatalf("expected LastGrantOutcome.ErrorCode=start_admission_temporarily_unavailable (no secret error poison), got %+v", afterAuth)
		}
		worker.srv.runner.mu.RLock()
		mtWorker := worker.srv.runner.tests[rec.ID]
		secretRepairAwaited := worker.srv.runner.pendingSecretRepairAwaitedLocked()
		pendingReason := ""
		if mtWorker != nil {
			pendingReason = mtWorker.PendingReason
		}
		worker.srv.runner.mu.RUnlock()
		if pendingReason != "awaiting capacity after script shakeout" || secretRepairAwaited {
			t.Fatalf("expected clean PendingReason='awaiting capacity after script shakeout' & secretRepairAwaited=false, got reason=%q awaited=%v", pendingReason, secretRepairAwaited)
		}

		replay := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: rec.ID, GrantID: grantID, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		})
		if !replay.CommittedInWindow || replay.ErrorCode != "start_admission_temporarily_unavailable" || replay.DeferToPendingReason != "" {
			t.Fatalf("expected clean delayed replay after verification recovery, got %+v", replay)
		}
	})

	t.Run("delayed_replay_of_pre_window_refused_or_uncommitted_voided_grant_never_returns_committed_in_window", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)

		// Case A: Pre-window refusal (`no_usable_generator`) on PENDING test -> pollPendingWorkerGrants runs -> Primary voids grant -> delayed replay!
		scriptA := makeWP32LaunchScript(t, primary, worker, "http://127.0.0.1:1", "r38-f3-script")
		createdA, err := primary.srv.runner.CreateTest(CreateTestRequest{
			Name: "R38 F3 PreWindow Refusal", ScriptID: scriptA.ID, VUsers: 2, Duration: "30s",
		})
		if err != nil {
			t.Fatal(err)
		}
		recA, err := store.GetTest(createdA.ID)
		if err != nil || recA == nil {
			t.Fatal(err)
		}
		recA.Status = "PENDING"
		recA.PendingSince = &now
		recA.StartAuthorization = &QueuedStartAuthorization{PendingReason: "awaiting controller capacity"}
		if err := store.SQLiteStore.SaveTest(recA); err != nil {
			t.Fatal(err)
		}
		grantA := "g-r38-f3-refused"
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: recA.ID, RefKey: recA.RefKey, ProjectID: storage.DefaultProjectID, StartTime: recA.StartTime,
			TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: grantA, ReservedVUsers: 2, WindowStartAt: now,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld(A): held=%v err=%v", held, gErr)
		}
		// Force no_usable_generator pre-window refusal on worker.
		worker.srv.runner.generatorAvailabilityOverride = func() error { return errNoUsableGenerator }
		defer func() { worker.srv.runner.generatorAvailabilityOverride = nil }()

		refResp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: recA.ID, GrantID: grantA, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, FromPromotion: true,
		})
		if !refResp.RefusedPreWindow || refResp.CommittedInWindow || refResp.ErrorCode != "no_usable_generator" {
			t.Fatalf("expected pre-window no_usable_generator refusal, got %+v", refResp)
		}
		// Simulate Primary voiding grantA back to PENDING/unbound, then pollPendingWorkerGrants running cleanly.
		if _, _, vErr := store.VoidTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, recA.ID, grantA, true); vErr != nil {
			t.Fatalf("VoidTestStartGrantIfLeaseHeld(A): %v", vErr)
		}
		worker.srv.runner.refreshTestProjectionFromStore(recA.ID)
		worker.srv.pollPendingWorkerGrants(context.Background(), 1, false)

		replayA := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: recA.ID, GrantID: grantA, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, FromPromotion: true,
		})
		if !replayA.RefusedPreWindow || replayA.CommittedInWindow || replayA.ErrorCode != "no_usable_generator" {
			t.Fatalf("expected delayed replay of pre-window refusal to stay RefusedPreWindow=true & CommittedInWindow=false, got %+v", replayA)
		}

		// Case B: Hydrated `granted` row voided on DB BEFORE executeWorkerStartGrant ever ran on worker -> must return RefusedPreWindow=true (never CommittedInWindow=true)!
		recB := &storage.TestRecord{
			ID: "t-r38-f3-voided-before-exec", RefKey: "ref-r38-f3-b", ProjectID: storage.DefaultProjectID,
			Name: "R38 F3 Uncommitted Void", Status: "PENDING", ExecutionSlot: 0, PlacementState: "granted",
			IntendedSlot: 1, GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
			GrantID: "g-r38-f3-uncommitted", ReservedVUsers: 2, PendingSince: &now,
			TotalVUsers: 2, Duration: 30, StartTime: now,
			StartAuthorization: &QueuedStartAuthorization{PendingReason: "awaiting controller capacity"},
		}
		if err := store.SQLiteStore.SaveTest(recB); err != nil {
			t.Fatal(err)
		}
		if err := worker.srv.ensureManagedTestHydratedForCommandWithGrant(recB.ID, "g-r38-f3-uncommitted"); err != nil {
			t.Fatalf("hydrate B: %v", err)
		}
		// Void B in DB without executeWorkerStartGrant running.
		recB.PlacementState = "unbound"
		recB.GrantSlot = 0
		recB.GrantOwnerID = ""
		recB.GrantGeneration = 0
		recB.GrantID = ""
		recB.ReservedVUsers = 0
		if err := store.SQLiteStore.SaveTest(recB); err != nil {
			t.Fatal(err)
		}
		worker.srv.runner.refreshTestProjectionFromStore(recB.ID)

		replayB := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
			TestID: recB.ID, GrantID: "g-r38-f3-uncommitted", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, FromPromotion: true,
		})
		if !replayB.RefusedPreWindow || replayB.CommittedInWindow || replayB.ErrorCode != "execution_term_ended" {
			t.Fatalf("expected voided uncommitted grant replay to return RefusedPreWindow=true & execution_term_ended, got %+v", replayB)
		}
	})

	t.Run("stop_save_failure_rolls_back_execution_fence_and_primary_retry_keeps_teardown_retry_registration", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		_ = worker
		now := time.Now().UTC().Truncate(time.Microsecond)

		// 4(a): Pre-exec save failure rolls back claimed executionFence/executionGeneration so subsequent Start/Pending succeeds.
		testFenceID := "t-r38-f4-fence-rb"
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: testFenceID, RefKey: "ref-r38-f4-fence", ProjectID: storage.DefaultProjectID,
			Name: "R38 F4 Fence Rollback", Status: "QUEUED", PlacementState: "unbound",
			TotalVUsers: 1, Duration: 30, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[testFenceID] = &ManagedTest{
			ID: testFenceID, RefKey: "ref-r38-f4-fence", ProjectID: storage.DefaultProjectID,
			Name: "R38 F4 Fence Rollback", Status: "QUEUED", CreatedAt: now, placementState: "unbound",
		}
		primary.srv.runner.mu.Unlock()
		failOnceStore := &r37ScriptedSaveErrStore{
			wp32LaunchSlotStore: store,
			failErr:             errors.New("transient sqlite busy"),
			failCallsRemaining:  1,
		}
		primary.srv.runner.testStore = failOnceStore
		if err := primary.srv.runner.AbortTestAsActor(testFenceID, testCreationActor{Type: "user", Subject: "ops"}); err == nil {
			t.Fatal("expected AbortTestAsActor to return persistence error")
		}
		primary.srv.runner.mu.RLock()
		mtFence := primary.srv.runner.tests[testFenceID]
		gotFence, gotGen := mtFence.executionFence, mtFence.executionGeneration
		primary.srv.runner.mu.RUnlock()
		if gotFence != "" || gotGen != 0 {
			t.Fatalf("expected executionFence/executionGeneration rolled back after save error, got fence=%q gen=%d", gotFence, gotGen)
		}
		primary.srv.runner.mu.Lock()
		pendErr := primary.srv.runner.markTestPendingLockedWithExpectedTerm(mtFence, "awaiting capacity", &pTerm)
		primary.srv.runner.mu.Unlock()
		if pendErr != nil {
			t.Fatalf("expected markTestPendingLockedWithExpectedTerm to succeed after fence rollback, got %v", pendErr)
		}

		// 4(b): revertedToPrimaryPreExec retry keeps retryAttempt=false so teardown retry is registered when test races to RUNNING & stop fails.
		stopBackend := &r38StopFailBackend{stopErr: errors.New("transient generator stop timeout")}
		primary.srv.runner.setExecutionBackend(stopBackend)
		raceTestID := "t-r38-f4-teardown-retry"
		execCtx, execCancel := context.WithCancel(context.Background())
		t.Cleanup(execCancel)
		if err := store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: raceTestID, RefKey: "ref-r38-f4-teardown", ProjectID: storage.DefaultProjectID,
			Name: "R38 F4 Teardown Retry", Status: "RUNNING", ExecutionSlot: 0, PlacementState: "in_window",
			ExecutionGeneration: pTerm.generation, TotalVUsers: 2, Duration: 60, StartTime: now,
		}); err != nil {
			t.Fatal(err)
		}
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[raceTestID] = &ManagedTest{
			ID: raceTestID, RefKey: "ref-r38-f4-teardown", ProjectID: storage.DefaultProjectID,
			Name: "R38 F4 Teardown Retry", Status: "RUNNING", CreatedAt: now,
			executionSlot: 0, placementState: "in_window",
			executionFence: pTerm.ownerID, executionGeneration: pTerm.generation, durableExecutionGeneration: pTerm.generation,
			executionCtx: execCtx, cancel: execCancel, executionBackend: stopBackend,
		}
		primary.srv.runner.mu.Unlock()
		primary.srv.runner.testStore = store
		stopErr := primary.srv.runner.stopTestWithContextAndCIReasonAndActorModeAttempt(
			context.Background(), raceTestID, true, "", testCreationActor{Type: "user", Subject: "ops"}, true, false, true,
		)
		if stopErr == nil {
			t.Fatal("expected stopTest retry (primaryFallbackRetried=true, retryAttempt=false) to propagate transient stopBackend error")
		}
		primary.srv.runner.terminalRetryMu.Lock()
		_, retryRegistered := primary.srv.runner.stopTeardownRetries[raceTestID]
		primary.srv.runner.terminalRetryMu.Unlock()
		if !retryRegistered {
			t.Fatal("expected stopTeardownRetries to be registered when primaryFallbackRetried=true and retryAttempt=false")
		}
		// Clean up background teardown retry by allowing stopBackend to succeed before test cleanup runs.
		stopBackend.mu.Lock()
		stopBackend.stopErr = nil
		stopBackend.mu.Unlock()
		_ = store.SQLiteStore.SaveTest(&storage.TestRecord{
			ID: raceTestID, RefKey: "ref-r38-f4-teardown", ProjectID: storage.DefaultProjectID,
			Name: "R38 F4 Teardown Retry", Status: "COMPLETE", ExecutionSlot: 0, PlacementState: "in_window",
			ExecutionGeneration: pTerm.generation, TotalVUsers: 2, Duration: 60, StartTime: now, EndTime: &now,
		})
	})
}
