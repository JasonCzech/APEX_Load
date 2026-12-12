package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/kubeops"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestR5EndpointPublisherDoesNotCacheNil(t *testing.T) {
	srv, _ := newTimeslotServer(t)
	calls := 0
	var dummyPub ExecutionEndpointPublisher = &noopEndpointPublisher{}
	srv.activeEndpointPublisherFactory = func(slot int) ExecutionEndpointPublisher {
		calls++
		if calls == 1 {
			return nil
		}
		return dummyPub
	}
	if pub := srv.endpointPublisherForSlot(3); pub != nil {
		t.Fatalf("first endpointPublisherForSlot(3) = %v, want nil", pub)
	}
	if pub := srv.endpointPublisherForSlot(3); pub != dummyPub {
		t.Fatalf("second endpointPublisherForSlot(3) = %v, want non-nil after retrying", pub)
	}
}

type noopEndpointPublisher struct{}

func (n *noopEndpointPublisher) Publish(_ context.Context, _ string, _ uint64) error { return nil }
func (n *noopEndpointPublisher) Clear(_ context.Context, _ string, _ uint64) error   { return nil }

func (l *executionLeadership) generationSnapshot() uint64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.durableGeneration
}

func TestR5SO21MemberSlotValidationAndSO43AsymmetricQuarantine(t *testing.T) {
	srv, rawStore := newTimeslotServer(t)
	st := rawStore.(*storage.SQLiteStore)
	srv.scaleOutEnabled = true
	srv.scaleOutMaxSlots = 4

	// SO-21: Seed cached inventory on slot 0 and ensure slot 1 pool creation/patch citing it fails 409.
	srv.runner.setLiveSlotForTest(0)
	srv.runner.liveInventoryMu.Lock()
	srv.runner.liveInventory = []GeneratorInventoryEntry{{GeneratorID: "gen-slot0-disc", Target: "10.72.0.10:9090"}}
	srv.runner.liveInventoryAt = time.Now().UTC()
	srv.runner.liveInventoryMu.Unlock()

	if _, err := srv.validateCandidatePoolMembersForSlot(1, []*storage.FleetPoolMember{
		{ID: "m1", PoolID: "p-s1", GeneratorID: "gen-slot0-disc", Status: "ready"},
	}, "p-s1", ""); err == nil {
		t.Fatal("SO-21: expected slot-1 pool citing slot-0 live generator ID to fail validation")
	}

	// Medium 2: Pool's own existing DB members are exempted by excludePoolID even when live
	// inventory entry omits FleetPoolID (missing generator_metadata.fleet_pool_id).
	if err := st.CreateFleetPoolWithMembers(&storage.FleetPool{
		ID: "p-s0-rebind", Name: "Pool S0 Rebind", CloudProvider: "static", ExecutionSlot: 0, Status: "active",
	}, []*storage.FleetPoolMember{
		{ID: "m-own-rebind", PoolID: "p-s0-rebind", GeneratorID: "gen-slot0-disc", Target: "10.72.0.10:9090", Status: "ready"},
	}); err != nil {
		t.Fatalf("CreateFleetPoolWithMembers(p-s0-rebind): %v", err)
	}
	if _, err := srv.validateCandidatePoolMembersForSlot(1, []*storage.FleetPoolMember{
		{ID: "m-own-rebind", PoolID: "p-s0-rebind", GeneratorID: "gen-slot0-disc", Status: "ready"},
	}, "p-s0-rebind", ""); err != nil {
		t.Fatalf("SO-21 Medium 2: rebinding pool p-s0-rebind with its own existing member should succeed without generator_metadata.fleet_pool_id: %v", err)
	}

	// Medium 1: writeComputeConnectionError maps ErrFleetPoolRebindPoolBusy to 409 Conflict.
	busyRec := httptest.NewRecorder()
	writeComputeConnectionError(busyRec, storage.ErrFleetPoolRebindPoolBusy)
	if busyRec.Code != http.StatusConflict {
		t.Fatalf("writeComputeConnectionError(ErrFleetPoolRebindPoolBusy) = %d, want 409", busyRec.Code)
	}

	// Also reverse_generator_owners pointing to slot 0 blocks pool creation on slot 1,
	// unless excludeTargetID exempts a co-migrating target or !scaleOutEnabled.
	if err := st.CreateExecutionTarget(&storage.ExecutionTarget{
		ID: "et-rev-s0", Name: "ET Rev S0", Kind: storage.ExecutionTargetStatic, Region: "local",
		ConnectivityMode: storage.ConnectivityReverse, StandingOwner: storage.CapacityOwnerExternal,
		BurstOwner: storage.CapacityOwnerDisabled, ArchiveMode: storage.ArchiveModeControllerPull,
		ExecutionSlot: 0, Status: "active", EnrollmentTokenHash: strings.Repeat("a", 64),
		Static: &storage.StaticExecutionTargetSpec{Targets: []string{"10.72.9.9:9090"}},
	}); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	if claimed, err := st.ClaimReverseGeneratorIdentity("et-rev-s0", "rev-gen-s0"); err != nil || !claimed {
		t.Fatalf("ClaimReverseGeneratorIdentity: (%v, %v)", claimed, err)
	}
	if _, err := srv.validateCandidatePoolMembersForSlot(1, []*storage.FleetPoolMember{
		{ID: "m2", PoolID: "p-s1", GeneratorID: "rev-gen-s0", Status: "ready"},
	}, "p-s1", ""); err == nil {
		t.Fatal("SO-21: expected slot-1 pool referencing slot-0 reverse generator to fail")
	}
	if _, err := srv.validateCandidatePoolMembersForSlot(1, []*storage.FleetPoolMember{
		{ID: "m2", PoolID: "p-s1", GeneratorID: "rev-gen-s0", Status: "ready"},
	}, "p-s1", "et-rev-s0"); err != nil {
		t.Fatalf("SO-21: co-migrating pool+target with excludeTargetID should succeed, got %v", err)
	}
	srv.scaleOutEnabled = false
	if _, err := srv.validateCandidatePoolMembersForSlot(1, []*storage.FleetPoolMember{
		{ID: "m1", PoolID: "p-s1", GeneratorID: "gen-slot0-disc", Status: "ready"},
	}, "p-s1", ""); err != nil {
		t.Fatalf("Invariant 9: validateCandidatePoolMembersForSlot must short-circuit when !scaleOutEnabled: %v", err)
	}
	srv.scaleOutEnabled = true

	// SO-43: Worker overlap against slot 0 APEXLOAD_GENERATORS / slot-0 DB target must NOT brick
	// slot 0 partition nor poison part0.otherSlotAddresses, while worker slot 1 keeps reporting the conflict.
	srv.rawGeneratorTargets = []string{"10.73.0.{slot}:9090"}
	if err := st.CreateExecutionTarget(&storage.ExecutionTarget{
		ID: "et-db-slot0-overlap", Name: "ET DB S0 Overlap", Kind: storage.ExecutionTargetStatic, Region: "local",
		ConnectivityMode: storage.ConnectivityDirect, StandingOwner: storage.CapacityOwnerExternal,
		BurstOwner: storage.CapacityOwnerDisabled, ArchiveMode: storage.ArchiveModeControllerPull,
		ExecutionSlot: 0, Status: "active",
		Static: &storage.StaticExecutionTargetSpec{Targets: []string{"10.73.0.1:9090"}},
	}); err != nil {
		t.Fatalf("CreateExecutionTarget(overlap): %v", err)
	}
	part0, err := srv.computeSlotTargetPartition(0)
	if err != nil {
		t.Fatalf("computeSlotTargetPartition(0): %v", err)
	}
	if len(part0.conflicts) != 0 {
		t.Fatalf("SO-43: slot 0 should quarantine worker overlap without failing slot 0, got conflicts=%v", part0.conflicts)
	}
	if _, poisoned := part0.otherSlotAddresses["10.73.0.1:9090"]; poisoned {
		t.Fatal("SO-43: part0.otherSlotAddresses must not include slot 0's own DB target 10.73.0.1:9090")
	}
	b0 := newDistributedExecutionBackend(nil, 2*time.Second, nil)
	srv.runner.setExecutionBackend(b0)
	srv.runner.setLiveSlotForTest(0)
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("bindAndValidateSlotGeneratorTargets(0): %v", err)
	}
	foundOwnEnv, foundOwnDB := false, false
	for _, spec := range b0.configuredTargetSpecs() {
		if spec.Address == "10.73.0.0:9090" {
			foundOwnEnv = true
		}
		if spec.Address == "10.73.0.1:9090" {
			foundOwnDB = true
		}
	}
	if !foundOwnEnv || !foundOwnDB {
		t.Fatalf("SO-43: expected slot 0 to retain both its env and DB targets despite worker overlap, got %+v", b0.configuredTargetSpecs())
	}
	part1, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("computeSlotTargetPartition(1): %v", err)
	}
	if len(part1.conflicts) != 0 || len(part1.yieldConflicts) == 0 {
		t.Fatalf("SO-43: worker slot 1 must report, not fail on, its overlap with slot 0's target: conflicts=%v reported=%v", part1.conflicts, part1.yieldConflicts)
	}
	for _, target := range part1.staticTargets {
		if canonicalGeneratorTargetKey(target) == canonicalGeneratorTargetKey("10.73.0.1:9090") {
			t.Fatalf("SO-43: worker slot 1 must refuse the generator slot 0 keeps, got %v", part1.staticTargets)
		}
	}
}

func TestR5SO42ClearsEnrolledTargetsAndDisconnectsReverseOnSlotChange(t *testing.T) {
	srv, rawStore := newTimeslotServer(t)
	st := rawStore.(*storage.SQLiteStore)
	srv.scaleOutEnabled = true
	srv.scaleOutMaxSlots = 3
	srv.reverseGenerators = generatorrpc.NewReverseRegistry()

	et0 := &storage.ExecutionTarget{
		ID: "et-rev-0", Name: "Rev 0", Kind: storage.ExecutionTargetStatic, Region: "local",
		ConnectivityMode: storage.ConnectivityReverse, StandingOwner: storage.CapacityOwnerExternal,
		BurstOwner: storage.CapacityOwnerDisabled, ArchiveMode: storage.ArchiveModeControllerPull,
		ExecutionSlot: 0, Status: "active", EnrollmentTokenHash: strings.Repeat("b", 64),
		Static: &storage.StaticExecutionTargetSpec{Targets: []string{"10.74.9.9:9090"}},
	}
	if err := st.CreateExecutionTarget(et0); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}

	b := newDistributedExecutionBackend(nil, 2*time.Second, nil)
	b.BindSlotTargets(0, []string{"10.74.0.1:9090"})
	b.AddTarget("reverse://gen-s0-rev")
	srv.runner.setExecutionBackend(b)

	// Simulate an active reverse session for slot 0's execution target.
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	srv.addReverseTargetSession(et0.ID, "gen-s0-rev")
	_, _ = srv.reverseGenerators.Register("gen-s0-rev", c1)

	// Move controller runner onto slot 1 and call bindAndValidateSlotGeneratorTargets(1).
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("bindAndValidateSlotGeneratorTargets(1): %v", err)
	}
	for _, spec := range b.configuredTargetSpecs() {
		if strings.Contains(spec.Address, "gen-s0-rev") {
			t.Fatalf("SO-42: stale reverse target %q survived slot transition 0->1", spec.Address)
		}
	}
	if ids := srv.reverseTargetSessionIDs(et0.ID); len(ids) != 0 {
		t.Fatalf("SO-42: expected reverseTargetSessions for slot-0 target disconnected, got %v", ids)
	}
}

func (tr *TestRunner) setLiveSlotForTest(slot int) {
	if tr == nil {
		return
	}
	if tr.leadership == nil {
		now := time.Now()
		tr.leadership = &executionLeadership{
			maxSlots:        3,
			scaleOutEnabled: true,
			ttl:             30 * time.Second,
			now:             time.Now,
			lastConfirmed:   now,
		}
		tr.leadership.leader.Store(true)
	}
	tr.leadership.mu.Lock()
	tr.leadership.localLeaseDeadline = time.Now().Add(30 * time.Second)
	tr.leadership.leader.Store(true)
	tr.leadership.setTargetSlotLocked(slot)
	tr.leadership.mu.Unlock()
}

func TestR5SO44GrantedMetricsRefKeyScopeAndSO22ArchiveHold(t *testing.T) {
	now := time.Now().UTC()
	tests := []*ManagedTest{
		{ID: "t-granted-w1", Status: "QUEUED", placementState: "granted", executionSlot: 0, grantSlot: 1, intendedSlot: 1, Groups: []TestGroup{{VUsers: 25}}},
		{ID: "t-queued-w2", Status: "QUEUED", placementState: "unbound", executionSlot: 0, grantSlot: 0, intendedSlot: 2, Groups: []TestGroup{{VUsers: 10}}},
		{ID: "t-s0-run", Status: "RUNNING", placementState: "in_window", executionSlot: 0, Groups: []TestGroup{{VUsers: 5}}},
	}
	s0 := filterTestsForSlotScalingSignals(tests, 0, now)
	if len(s0) != 1 || s0[0].ID != "t-s0-run" {
		t.Fatalf("SO-44 slot 0 filtered = %+v, want only t-s0-run", s0)
	}
	s1 := filterTestsForSlotScalingSignals(tests, 1, now)
	if len(s1) != 1 || s1[0].ID != "t-granted-w1" {
		t.Fatalf("SO-44 slot 1 filtered = %+v, want t-granted-w1", s1)
	}
	s2 := filterTestsForSlotScalingSignals(tests, 2, now)
	if len(s2) != 1 || s2[0].ID != "t-queued-w2" {
		t.Fatalf("SO-44 Recovery Low 1 slot 2 filtered = %+v, want t-queued-w2", s2)
	}

	// Recovery Low 2: backfillTestRefKeys on Primary must skip rows owned by worker slots.
	st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "refkey-scope.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()
	if err := st.SaveTest(&storage.TestRecord{ID: "rk-s0", ProjectID: storage.DefaultProjectID, Name: "S0", Status: "COMPLETE", StartTime: now, EndTime: &now, Groups: []any{}}); err != nil {
		t.Fatalf("SaveTest(rk-s0): %v", err)
	}
	if err := st.SaveTest(&storage.TestRecord{ID: "rk-s1", ProjectID: storage.DefaultProjectID, Name: "S1", Status: "COMPLETE", StartTime: now, EndTime: &now, Groups: []any{}}); err != nil {
		t.Fatalf("SaveTest(rk-s1): %v", err)
	}
	tr := NewTestRunner(10, NewHub(), st)
	tr.scaleOutEnabled = true
	tr.scaleOutMaxSlots = 2
	tr.mu.Lock()
	tr.tests["rk-s0"] = &ManagedTest{ID: "rk-s0", ProjectID: storage.DefaultProjectID, Status: "COMPLETE", CreatedAt: now, executionSlot: 0}
	tr.tests["rk-s1"] = &ManagedTest{ID: "rk-s1", ProjectID: storage.DefaultProjectID, Status: "COMPLETE", CreatedAt: now, executionSlot: 1, placementState: "in_window"}
	tr.mu.Unlock()
	tr.backfillTestRefKeys()
	tr.mu.RLock()
	rk0 := tr.tests["rk-s0"].RefKey
	rk1 := tr.tests["rk-s1"].RefKey
	tr.mu.RUnlock()
	if rk0 == "" {
		t.Fatal("Recovery Low 2: expected Primary to backfill slot-0 RefKey")
	}
	if rk1 != "" {
		t.Fatalf("Recovery Low 2: expected Primary NOT to write slot-1 RefKey unfenced, got %q", rk1)
	}

	// SO-22: archiveReplicaHoldForTargets uses fleetIDForSlot for worker slots.
	t.Setenv("APEXLOAD_FLEET_ID", "apex-prod")
	tr.leadership = newExecutionLeadership(nil, "w2")
	tr.leadership.setTargetSlotLocked(2)
	oldAt := now.Add(-time.Second)
	tr.liveInventoryMu.Lock()
	tr.liveInventory = []GeneratorInventoryEntry{{
		Target: "gen-w2:9090",
		PodPlacement: &GeneratorPodPlacement{
			Name:      "apexload-generator-slot-2-0",
			Namespace: "apexload",
			UID:       "pod-uid-2",
			Ready:     true,
			scaleLimit: kubeops.StatefulSetAutoscalingLimit{
				Namespace:       "apexload",
				Workload:        "apexload-generator-slot-2",
				WorkloadUID:     "sts-uid-2",
				MaximumReplicas: 10,
				ObservedAt:      oldAt,
			},
		},
	}}
	tr.liveInventoryAt = time.Now().UTC()
	tr.liveInventoryMu.Unlock()
	hold, err := tr.archiveReplicaHoldForTargets([]string{"gen-w2:9090"})
	if err != nil {
		t.Fatalf("SO-22 archiveReplicaHoldForTargets(slot 2) err = %v, want nil (fleetIDForSlot match)", err)
	}
	if hold.fleet != "apex-prod-slot-2" || hold.workloadUID != "sts-uid-2" || hold.floor != 1 {
		t.Fatalf("SO-22 hold = %+v, want fleet=apex-prod-slot-2 workload=sts-uid-2 floor=1", hold)
	}
}

func TestR5SO29ClosedWindowProducerFailsInsteadOfSilentNilAndSO30NotesRouting(t *testing.T) {
	// SO-30 route classification: notes routes must use terminalTestInWindowPreferSlotFallbackPrimary.
	for _, routeKey := range []string{
		"DELETE /api/v1/tests/{id}/notes/{note_id}",
		"PATCH /api/v1/tests/{id}/notes/{note_id}",
		"POST /api/v1/tests/{id}/notes",
	} {
		spec, ok := routeClassificationTable[routeKey]
		if !ok {
			t.Fatalf("missing route classification %s", routeKey)
		}
		if spec.TerminalPolicy != terminalTestInWindowPreferSlotFallbackPrimary {
			t.Fatalf("route %s TerminalPolicy = %v, want terminalTestInWindowPreferSlotFallbackPrimary", routeKey, spec.TerminalPolicy)
		}
	}

	// SO-29: Synchronous producer call with wrong slot must return an error, never nil.
	st, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "so29.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.SaveTest(&storage.TestRecord{
		ID: "so29-test", ProjectID: storage.DefaultProjectID, Name: "SO29",
		Status: "COMPLETE", StartTime: now, EndTime: &now, Groups: []any{},
		ExecutionSlot: 0, PlacementState: "completed",
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	archiveDir := t.TempDir()
	job := &storage.ArchiveFinalizationJob{
		TestID: "so29-test", ProjectID: storage.DefaultProjectID, IntentToken: "tok-1",
		ArchiveRecord: storage.RunArchiveRecord{
			TestID: "so29-test", ArchivePath: archiveDir, ManifestPath: filepath.Join(archiveDir, "manifest.json"),
			CreatedAt: now, CompletedAt: now,
		},
	}
	if err := st.SaveArchiveFinalizationJob(job); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob: %v", err)
	}
	if err := os.WriteFile(job.ArchiveRecord.ManifestPath, []byte(`{"test_id":"so29-test"}`), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	tr := NewTestRunner(10, NewHub(), st)
	tr.leadership = newExecutionLeadership(nil, "worker-1")
	tr.leadership.setTargetSlotLocked(1) // worker slot 1 trying to finalize slot-0 owned test synchronously
	liveTest := &ManagedTest{ID: "so29-test", ProjectID: storage.DefaultProjectID, Status: "COMPLETE", CreatedAt: now, EndedAt: &now}
	if err := tr.processArchiveFinalizationJobUnderSourceFence(context.Background(), job, liveTest); err == nil {
		t.Fatal("SO-29: expected wrong-slot synchronous producer archive call to return error, not nil")
	}

	// Unused sync import keepalive if needed:
	_ = errors.New
	_ = sync.Mutex{}
}

func TestR5Section5TwoSlotGeneratorClaimConflictAndAcquisitionOverlap(t *testing.T) {
	// Section 5 (Generators): two slots attempting to claim one generator — higher
	// generation fences the lower generation, and stale low generation is rejected.
	svc := generatorrpc.NewService("r5-shared-gen", 10, generatorrpc.WithExecutionEpochStatePath(filepath.Join(t.TempDir(), "epoch.json")))

	ack1, err := svc.ClaimExecutionEpoch(context.Background(), &pb.ExecutionEpochClaim{
		ExecutionGeneration:   3,
		ExecutionLeaseOwnerId: "controller-slot-1/n/1",
		LeaseTtlMilliseconds:  30000,
	})
	if err != nil || !ack1.GetAccepted() {
		t.Fatalf("slot 1 claim gen=3 failed: ack=%+v err=%v", ack1, err)
	}
	ack2, err := svc.ClaimExecutionEpoch(context.Background(), &pb.ExecutionEpochClaim{
		ExecutionGeneration:   8,
		ExecutionLeaseOwnerId: "controller-slot-2/n/1",
		LeaseTtlMilliseconds:  30000,
	})
	if err != nil || !ack2.GetAccepted() || ack2.GetCurrentGeneration() != 8 {
		t.Fatalf("slot 2 higher-gen claim gen=8 failed: ack=%+v err=%v", ack2, err)
	}
	staleAck, err := svc.ClaimExecutionEpoch(context.Background(), &pb.ExecutionEpochClaim{
		ExecutionGeneration:   3,
		ExecutionLeaseOwnerId: "controller-slot-1/n/1",
		LeaseTtlMilliseconds:  30000,
	})
	if err != nil || staleAck.GetAccepted() || staleAck.GetCurrentGeneration() != 8 {
		t.Fatalf("expected lower slot 1 gen=3 fenced behind gen=8, got ack=%+v err=%v", staleAck, err)
	}

	// Section 5 (Generators): bindAndValidateSlotGeneratorTargets overlap check at slot acquisition:
	// slot 1 refuses the target it shares with slot 0 and binds (SO-43), while slot 0 logs and keeps it.
	srv, _ := newTimeslotServer(t)
	srv.scaleOutEnabled = true
	srv.scaleOutMaxSlots = 3
	srv.rawGeneratorTargets = []string{"10.75.0.{slot}:9090", "10.75.0.1:9090"}
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("SO-43: slot 1 must refuse the target it shares with slot 0 and bind, got %v", err)
	}
	part1, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("computeSlotTargetPartition(1): %v", err)
	}
	if len(part1.staticTargets) != 0 || len(part1.yieldConflicts) == 0 {
		t.Fatalf("SO-43: slot 1 must refuse 10.75.0.1:9090 (slot 0 keeps it): targets=%v reported=%v", part1.staticTargets, part1.yieldConflicts)
	}
	srv.runner.setLiveSlotForTest(0)
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("expected bindAndValidateSlotGeneratorTargets(0) to keep slot 0 target despite worker conflict: %v", err)
	}
}
