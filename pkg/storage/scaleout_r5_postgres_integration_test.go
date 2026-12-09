//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func TestPostgresR5Q3RebindFixedModeSO41UnpooledAndBatchPools(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "r5_q3_rebind")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "r5-primary", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	slot1Lease, _ := ExecutionLeaseNameForSlot(1)
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(slot1Lease, "r5-worker-1", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}

	// SO-20: While another transaction holds worker slot 1's lease row FOR UPDATE,
	// creating an execution target and fleet pool on slot 1 must not block on it.
	lockTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	var lockedOwner string
	if err := lockTx.QueryRowContext(ctx, `SELECT owner_id FROM scheduler_leases WHERE name = ? FOR UPDATE`, slot1Lease).Scan(&lockedOwner); err != nil {
		_ = lockTx.Rollback()
		t.Fatalf("lock slot 1 lease: %v", err)
	}
	doneCreate := make(chan error, 1)
	go func() {
		et1 := &ExecutionTarget{
			ID: "r5-et-s1-noblock", Name: "R5 ET S1", Kind: ExecutionTargetStatic, Region: "local",
			ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
			ExecutionSlot: 1, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.55.1.1:9090"}},
		}
		if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et1); cErr != nil || !held {
			doneCreate <- errors.Join(cErr, errors.New("CreateExecutionTargetIfLeaseHeld failed"))
			return
		}
		pool1 := &FleetPool{
			ID: "r5-pool-s1-noblock", Name: "R5 Pool S1", CloudProvider: "static",
			ExecutionTargetID: et1.ID, ExecutionSlot: 1, Status: "active", CreatedAt: now, UpdatedAt: now,
		}
		if held, pErr := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, pool1, []*FleetPoolMember{
			{ID: "r5-mem-1", PoolID: pool1.ID, GeneratorID: "gen-r5-1", Target: "10.55.1.1:9090", Status: "ready", JoinedAt: now},
		}); pErr != nil || !held {
			doneCreate <- errors.Join(pErr, errors.New("CreateFleetPoolWithMembersIfLeaseHeld failed"))
			return
		}
		doneCreate <- nil
	}()
	select {
	case cErr := <-doneCreate:
		if cErr != nil {
			_ = lockTx.Rollback()
			t.Fatalf("SO-20 non-blocking create on held slot 1 failed: %v", cErr)
		}
	case <-time.After(5 * time.Second):
		_ = lockTx.Rollback()
		t.Fatal("SO-20 create on slot 1 blocked waiting on live worker lease FOR UPDATE")
	}
	_ = lockTx.Rollback()

	// Creating target + pool on unowned/expired worker slot 2 advances slot 2's
	// generation while locking Rank 1 -> Rank 2 -> Rank 4 cleanly (SO-20 H1).
	slot2Lease, _ := ExecutionLeaseNameForSlot(2)
	et2 := &ExecutionTarget{
		ID: "r5-et-s2-unowned", Name: "R5 ET S2", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		ExecutionSlot: 2, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.55.2.1:9090"}},
	}
	if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et2); cErr != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld(slot 2 unowned): held=%v err=%v", held, cErr)
	}
	s2AfterTarget, foundS2, s2Err := s.SchedulerLeaseStateContext(ctx, slot2Lease)
	if s2Err != nil || !foundS2 || s2AfterTarget.Generation <= term1.Generation {
		t.Fatalf("expected unowned slot 2 generation advanced past %d on create, got %+v err=%v", term1.Generation, s2AfterTarget, s2Err)
	}
	pool2 := &FleetPool{
		ID: "r5-pool-s2-unowned", Name: "R5 Pool S2", CloudProvider: "static",
		ExecutionTargetID: et2.ID, ExecutionSlot: 2, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, pErr := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, pool2, nil); pErr != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld(slot 2 unowned): held=%v err=%v", held, pErr)
	}
	s2AfterPool, foundS2, s2Err := s.SchedulerLeaseStateContext(ctx, slot2Lease)
	if s2Err != nil || !foundS2 || s2AfterPool.Generation <= s2AfterTarget.Generation {
		t.Fatalf("expected unowned slot 2 generation advanced again on pool create (%d -> %d), err=%v", s2AfterTarget.Generation, s2AfterPool.Generation, s2Err)
	}

	// Create empty pool on slot 0 to verify ListFleetPools batch loading too.
	emptyPool := &FleetPool{
		ID: "r5-pool-empty", Name: "R5 Empty Pool", CloudProvider: "static",
		ExecutionSlot: 0, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, cErr := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, emptyPool, nil); cErr != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld(empty): held=%v err=%v", held, cErr)
	}
	pools, err := s.ListFleetPools(0, 0)
	if err != nil {
		t.Fatalf("ListFleetPools: %v", err)
	}
	foundPopulated, foundEmpty := false, false
	for _, p := range pools {
		if p.ID == "r5-pool-s1-noblock" {
			foundPopulated = true
			if len(p.Members) != 1 || p.Members[0].GeneratorID != "gen-r5-1" {
				t.Fatalf("batch ListFleetPools members for r5-pool-s1-noblock = %+v, want 1", p.Members)
			}
		}
		if p.ID == "r5-pool-empty" {
			foundEmpty = true
			if p.Members == nil || len(p.Members) != 0 {
				t.Fatalf("batch ListFleetPools empty pool Members = %#v, want non-nil empty slice", p.Members)
			}
		}
	}
	if !foundPopulated || !foundEmpty {
		t.Fatalf("ListFleetPools missing expected pools: populated=%v empty=%v", foundPopulated, foundEmpty)
	}

	// SO-20 Q3 fixed mode: move slot 0 target+pool -> live held idle slot 1, then -> back to slot 0.
	etMove := &ExecutionTarget{
		ID: "r5-et-move", Name: "R5 Move ET", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		ExecutionSlot: 0, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.55.0.2:9090"}},
	}
	if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, etMove); cErr != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld(etMove): (%v, %v)", held, cErr)
	}
	poolMove := &FleetPool{
		ID: "r5-pool-move", Name: "R5 Move Pool", CloudProvider: "static",
		ExecutionTargetID: etMove.ID, ExecutionSlot: 0, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, cErr := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, poolMove, nil); cErr != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld(poolMove): (%v, %v)", held, cErr)
	}

	// SO-41: Active unpooled run on slot 0 must block moving poolMove off slot 0!
	unpooled := &TestRecord{
		ID: "r5-unpooled-s0", ProjectID: DefaultProjectID, Name: "R5 Unpooled S0",
		Status: "RUNNING", StartTime: now, Groups: []any{}, ExecutionSlot: 0, ExecutionGeneration: term0.Generation,
	}
	if err := s.SaveTest(unpooled); err != nil {
		t.Fatalf("SaveTest(unpooled): %v", err)
	}
	if held, rErr := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolMove.ID, 1, nil, term0.OwnerID, term0.Generation); !held || !errors.Is(rErr, ErrFleetPoolRebindPoolBusy) {
		t.Fatalf("SO-41 rebind with unpooled running test = (%v, %v), want (true, ErrFleetPoolRebindPoolBusy)", held, rErr)
	}
	unpooled.Status = "COMPLETE"
	completedAt := now.Add(time.Second)
	unpooled.EndTime = &completedAt
	if err := s.SaveTest(unpooled); err != nil {
		t.Fatalf("complete unpooled test: %v", err)
	}

	// Now rebind 0 -> live held idle slot 1 succeeds and fast-forwards slot 1 generation preserving owner_id!
	if held, rErr := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolMove.ID, 1, nil, term0.OwnerID, term0.Generation); !held || rErr != nil {
		t.Fatalf("Q3 rebind 0 -> held idle slot 1 = (%v, %v), want (true, nil)", held, rErr)
	}
	s1After, found, err := s.SchedulerLeaseStateContext(ctx, slot1Lease)
	if err != nil || !found || s1After.OwnerID != term1.OwnerID || s1After.Generation <= max(term0.Generation, term1.Generation) {
		t.Fatalf("expected slot 1 fast-forwarded with preserved owner %q and gen > max(%d,%d), got %+v err=%v",
			term1.OwnerID, term0.Generation, term1.Generation, s1After, err)
	}

	// Rebind back 1 -> 0 fast-forwards slot 0 generation past cluster max preserving slot 0 owner_id!
	if held, rErr := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolMove.ID, 0, nil, term0.OwnerID, term0.Generation); !held || rErr != nil {
		t.Fatalf("Q3 rebind held idle slot 1 -> 0 = (%v, %v), want (true, nil)", held, rErr)
	}
	s0After, found, err := s.SchedulerLeaseStateContext(ctx, ExecutionLeaseName)
	if err != nil || !found || s0After.OwnerID != term0.OwnerID || s0After.Generation <= s1After.Generation {
		t.Fatalf("expected slot 0 fast-forwarded gen > %d with preserved owner %q, got %+v err=%v", s1After.Generation, term0.OwnerID, s0After, err)
	}
}

func TestPostgresR5PodCapacityAndArchiveFencing(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "r5_pod_and_archive")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "r5-p0", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	slot1Lease, _ := ExecutionLeaseNameForSlot(1)
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(slot1Lease, "r5-w1", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}

	// SO-28: Reserve pod capacity for worker test, delete test row, then releasing -> released must succeed!
	wTest := &TestRecord{
		ID: "r5-pod-deleted", ProjectID: DefaultProjectID, Name: "R5 Pod Deleted",
		Status: "COMPLETE", StartTime: now, EndTime: &now, Groups: []any{},
		ExecutionSlot: 1, IntendedSlot: 1, ExecutionGeneration: term1.Generation,
	}
	if err := s.SaveTest(wTest); err != nil {
		t.Fatalf("SaveTest(wTest): %v", err)
	}
	if ok, sErr := s.SetTestExecutionSlot(ctx, wTest.ID, 1); sErr != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(wTest, 1): (%v, %v)", ok, sErr)
	}
	budget := protocol.CapacityVector{CPUCores: 8, MemoryMB: 16000, NetworkMbps: 800, VUsers: 100, Protocols: map[string]float64{"http": 100}}
	claim := PodCapacityReservation{
		ModelVersion:  protocol.CapacityReservationModel,
		ReservationID: "res-r5-1",
		Target:        "10.55.9.9:9090",
		TestID:        wTest.ID,
		Incarnation:   "inc-1",
		Generation:    term1.Generation,
		Demand:        protocol.CapacityVector{VUsers: 5},
		Budget:        budget,
		GroupPeaks:    map[string]int32{"http": 5},
		State:         "allocated",
	}
	if err := s.ReservePodCapacity([]PodCapacityReservation{claim}, slot1Lease, term1.OwnerID, term1.Generation); err != nil {
		t.Fatalf("ReservePodCapacity: %v", err)
	}
	if _, err := s.db.Exec(`DELETE FROM tests WHERE id = ?`, wTest.ID); err != nil {
		t.Fatalf("delete worker test row: %v", err)
	}
	if err := s.TransitionPodCapacity(claim.Target, wTest.ID, claim.Incarnation, claim.ReservationID, "releasing", slot1Lease, term1.OwnerID, term1.Generation); err != nil {
		t.Fatalf("SO-28 TransitionPodCapacity(releasing) on deleted worker test failed: %v", err)
	}
	if err := s.TransitionPodCapacity(claim.Target, wTest.ID, claim.Incarnation, claim.ReservationID, "released", slot1Lease, term1.OwnerID, term1.Generation); err != nil {
		t.Fatalf("SO-28 TransitionPodCapacity(released) on deleted worker test failed: %v", err)
	}

	// SO-29 & SO-31: Closed window at terminal write (placement_state = 'completed') on worker slot 1
	// still lets slot 1 persist fenced orphan intent, mark failure fenced, and complete archive!
	archTest := &TestRecord{
		ID: "r5-arch-closed-win", ProjectID: DefaultProjectID, Name: "R5 Closed Window Archive",
		Status: "COMPLETE", StartTime: now, EndTime: &now, Groups: []any{},
		ExecutionSlot: 1, IntendedSlot: 1, ExecutionGeneration: term1.Generation,
		PlacementState: "completed",
	}
	if err := s.SaveTest(archTest); err != nil {
		t.Fatalf("SaveTest(archTest): %v", err)
	}
	if ok, sErr := s.SetTestExecutionSlot(ctx, archTest.ID, 1); sErr != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(archTest, 1): (%v, %v)", ok, sErr)
	}
	endAt := now.Add(5 * time.Second)
	archTest.EndTime = &endAt
	if err := s.SaveTest(archTest); err != nil {
		t.Fatalf("SaveTest(archTest end): %v", err)
	}
	reloadedArch, err := s.GetTest(archTest.ID)
	if err != nil || reloadedArch.ExecutionSlot != 1 || reloadedArch.PlacementState != "completed" {
		t.Fatalf("expected archTest on slot 1 with placement_state=completed, got %+v err=%v", reloadedArch, err)
	}
	manifestBytes, _ := json.Marshal(map[string]any{"test_id": archTest.ID, "status": "COMPLETE"})
	_ = manifestBytes
	job := &ArchiveFinalizationJob{
		TestID:    archTest.ID,
		ProjectID: DefaultProjectID,
		ArchiveRecord: RunArchiveRecord{
			TestID:         archTest.ID,
			ArchivePath:    "/tmp/nonexistent-r5-arch",
			ManifestPath:   "/tmp/nonexistent-r5-arch/manifest.json",
			ManifestSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			CreatedAt:      archTest.StartTime,
			CompletedAt:    *archTest.EndTime,
		},
	}
	// Stale owner must fail SaveArchiveFinalizationJobIfOrphanIfLeaseHeld (SO-31).
	if held, created, err := s.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(job, slot1Lease, "stale-worker"); err != nil || held || created {
		t.Fatalf("stale SaveArchiveFinalizationJobIfOrphanIfLeaseHeld = (%v, %v, %v), want (false, false, nil)", held, created, err)
	}
	held, created, err := s.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(job, slot1Lease, term1.OwnerID)
	if err != nil || !held || !created {
		t.Fatalf("SO-29/SO-31 SaveArchiveFinalizationJobIfOrphanIfLeaseHeld = (%v, %v, %v), want (true, true, nil)", held, created, err)
	}
	// Duplicate call under valid lease must report held=true, created=false (SO-31).
	if dupHeld, dupCreated, dupErr := s.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(job, slot1Lease, term1.OwnerID); dupErr != nil || !dupHeld || dupCreated {
		t.Fatalf("duplicate SaveArchiveFinalizationJobIfOrphanIfLeaseHeld = (%v, %v, %v), want (true, false, nil)", dupHeld, dupCreated, dupErr)
	}
	// Stale lease on MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld must return held=false (SO-31).
	if held, fErr := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(archTest.ID, job.IntentToken, errors.New("boom"), now, slot1Lease, "stale-worker"); fErr != nil || held {
		t.Fatalf("stale MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld = (%v, %v), want (false, nil)", held, fErr)
	}
	if held, fErr := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(archTest.ID, job.IntentToken, errors.New("transient"), now, slot1Lease, term1.OwnerID); fErr != nil || !held {
		t.Fatalf("valid MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld = (%v, %v), want (true, nil)", held, fErr)
	}
	runIncarnation, err := TestRunIncarnation(reloadedArch.InitialProvenance)
	if err != nil {
		t.Fatalf("TestRunIncarnation: %v", err)
	}
	completed, err := s.completeArchiveFinalization(archTest.ID, job.IntentToken, "", &job.ArchiveRecord, &ArchiveFinalizationRunIdentity{
		ProjectID:           DefaultProjectID,
		RunIncarnation:      runIncarnation,
		ExecutionGeneration: reloadedArch.ExecutionGeneration,
		Status:              "COMPLETE",
		StartTime:           reloadedArch.StartTime,
		EndTime:             *reloadedArch.EndTime,
		LeaseName:           slot1Lease,
		LeaseOwner:          term1.OwnerID,
	}, nil)
	if err != nil || !completed {
		t.Fatalf("SO-29 completeArchiveFinalization on closed window = (%v, %v), want (true, nil)", completed, err)
	}

	// SO-30: Vacant worker slot terminal in_window test can be released or moved by Primary.
	if err := s.ReleaseSchedulerLease(slot1Lease, term1.OwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease(slot 1): %v", err)
	}
	vacantTest := &TestRecord{
		ID: "r5-vacant-inwindow", ProjectID: DefaultProjectID, Name: "R5 Vacant InWindow",
		Status: "COMPLETE", StartTime: now, EndTime: &endAt, Groups: []any{},
		ExecutionSlot: 1, IntendedSlot: 1, ExecutionGeneration: term1.Generation,
	}
	if err := s.SaveTest(vacantTest); err != nil {
		t.Fatalf("SaveTest(vacantTest): %v", err)
	}
	if ok, sErr := s.SetTestExecutionSlot(ctx, vacantTest.ID, 1); sErr != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(vacantTest, 1): (%v, %v)", ok, sErr)
	}
	forceInWindow := func(testID string) {
		tx, txErr := s.db.Begin()
		if txErr != nil {
			t.Fatalf("begin force in_window: %v", txErr)
		}
		defer tx.Rollback()
		if s.db.dialect == storeDialectPostgres {
			if _, err := tx.Exec(`SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
				t.Fatalf("set slot_aware: %v", err)
			}
		}
		if _, err := tx.Exec(`UPDATE tests SET placement_state = 'in_window' WHERE id = ?`, testID); err != nil {
			t.Fatalf("force in_window: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit force in_window: %v", err)
		}
	}
	forceInWindow(vacantTest.ID)
	held, released, hasArchiveJob, relErr := s.ReleaseVacantWorkerTerminalPlacementIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, vacantTest.ID, 1)
	if relErr != nil || !held || !released || hasArchiveJob {
		t.Fatalf("ReleaseVacantWorkerTerminalPlacementIfLeaseHeld = (%v, %v, %v, %v), want (true, true, false, nil)", held, released, hasArchiveJob, relErr)
	}
	reloaded, err := s.GetTest(vacantTest.ID)
	if err != nil || reloaded.PlacementState != "completed" {
		t.Fatalf("expected released PlacementState=completed, got %+v err=%v", reloaded, err)
	}

	// SO-30/M7: MoveTestIfLeaseHeld preserves placement_state='in_window' when
	// unfinished archive collection intent exists, and releases to 'completed' once clean.
	vacantUnfinished := &TestRecord{
		ID: "r5-vacant-move-unfinished", ProjectID: DefaultProjectID, Name: "R5 Vacant Move Unfinished",
		Status: "RUNNING", StartTime: now, Groups: []any{},
		ExecutionSlot: 1, IntendedSlot: 1, ExecutionGeneration: term1.Generation,
	}
	if err := s.SaveTest(vacantUnfinished); err != nil {
		t.Fatalf("SaveTest(vacantUnfinished): %v", err)
	}
	if ok, sErr := s.SetTestExecutionSlot(ctx, vacantUnfinished.ID, 1); sErr != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(vacantUnfinished, 1): (%v, %v)", ok, sErr)
	}
	if _, ok, pErr := s.PrepareRunArchiveCollection(vacantUnfinished.ID, DefaultProjectID, now, map[string]string{
		"10.0.0.1:9090": "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
	}, "", ""); pErr != nil || !ok {
		t.Fatalf("PrepareRunArchiveCollection: ok=%v err=%v", ok, pErr)
	}
	vacantUnfinished.Status = "COMPLETE"
	vacantUnfinished.EndTime = &endAt
	if err := s.SaveTest(vacantUnfinished); err != nil {
		t.Fatalf("SaveTest(vacantUnfinished complete): %v", err)
	}
	forceInWindow(vacantUnfinished.ID)
	if err := s.SaveFolder(&Folder{ID: "f-r5", ProjectID: DefaultProjectID, Category: "results", Name: "Folder R5"}); err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}
	folderID := "f-r5"
	if held, moveErr := s.MoveTestIfLeaseHeld(vacantUnfinished.ID, &folderID, ExecutionLeaseName, term0.OwnerID); moveErr != nil || !held {
		t.Fatalf("SO-30 MoveTestIfLeaseHeld with unfinished archive = (%v, %v), want (true, nil)", held, moveErr)
	}
	afterUnfinishedMove, err := s.GetTest(vacantUnfinished.ID)
	if err != nil || afterUnfinishedMove.PlacementState != "in_window" || afterUnfinishedMove.FolderID == nil || *afterUnfinishedMove.FolderID != folderID {
		t.Fatalf("expected unfinished archive move to keep placement_state='in_window', got %+v err=%v", afterUnfinishedMove, err)
	}

	// Clean vacant terminal in_window worker test releases to 'completed' on MoveTestIfLeaseHeld
	// AND allows Primary note create/update/delete when worker slot is vacant (SO-30 H2).
	vacantMove := &TestRecord{
		ID: "r5-vacant-move", ProjectID: DefaultProjectID, Name: "R5 Vacant Move",
		Status: "COMPLETE", StartTime: now, EndTime: &endAt, Groups: []any{},
		ExecutionSlot: 1, IntendedSlot: 1, ExecutionGeneration: term1.Generation,
	}
	if err := s.SaveTest(vacantMove); err != nil {
		t.Fatalf("SaveTest(vacantMove): %v", err)
	}
	if ok, sErr := s.SetTestExecutionSlot(ctx, vacantMove.ID, 1); sErr != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(vacantMove, 1): (%v, %v)", ok, sErr)
	}
	forceInWindow(vacantMove.ID)
	note := &TestNote{
		ID: "n-r5-vacant", TestID: vacantMove.ID, Body: "primary note on vacant worker",
		CreatedAt: now, UpdatedAt: now,
	}
	if held, nErr := s.CreateTestNoteAndArchiveRefreshIfLeaseHeld(note, ExecutionLeaseName, term0.OwnerID); nErr != nil || !held {
		t.Fatalf("SO-30 H2 CreateTestNoteAndArchiveRefreshIfLeaseHeld on vacant terminal in_window = (%v, %v), want (true, nil)", held, nErr)
	}
	loadedNote, err := s.GetTestNote(note.ID)
	if err != nil || loadedNote == nil {
		t.Fatalf("GetTestNote(%q): %v", note.ID, err)
	}
	loadedNote.Body = "updated primary note"
	if held, updated, uErr := s.UpdateTestNoteAndArchiveRefreshIfUnchangedAndLeaseHeld(loadedNote, loadedNote.UpdatedAt, ExecutionLeaseName, term0.OwnerID); uErr != nil || !held || !updated {
		t.Fatalf("SO-30 H2 UpdateTestNoteAndArchiveRefreshIfUnchangedAndLeaseHeld = (%v, %v, %v), want (true, true, nil)", held, updated, uErr)
	}
	if held, dErr := s.DeleteTestNoteAndArchiveRefreshIfLeaseHeld(note.ID, vacantMove.ID, ExecutionLeaseName, term0.OwnerID); dErr != nil || !held {
		t.Fatalf("SO-30 H2 DeleteTestNoteAndArchiveRefreshIfLeaseHeld = (%v, %v), want (true, nil)", held, dErr)
	}
	if held, moveErr := s.MoveTestIfLeaseHeld(vacantMove.ID, &folderID, ExecutionLeaseName, term0.OwnerID); moveErr != nil || !held {
		t.Fatalf("SO-30 MoveTestIfLeaseHeld on vacant terminal in_window = (%v, %v), want (true, nil)", held, moveErr)
	}
	afterCleanMove, err := s.GetTest(vacantMove.ID)
	if err != nil || afterCleanMove.PlacementState != "completed" {
		t.Fatalf("expected clean vacant move to set placement_state='completed', got %+v err=%v", afterCleanMove, err)
	}
	// SO-29 L8: If slot 1 becomes held again and a slot-1 completed test has no initial archive job,
	// Primary must NOT create an initial archive job while worker slot 1 is live.
	_, term1Reacq, acqErr := s.TryAcquireSchedulerLeaseTerm(slot1Lease, "w1-reacq", time.Now().UTC(), 30*time.Second)
	if acqErr != nil || term1Reacq.OwnerID == "" {
		t.Fatalf("reacquire slot1: %v", acqErr)
	}
	l8Job := &ArchiveFinalizationJob{
		TestID: vacantMove.ID, ProjectID: DefaultProjectID,
		ArchiveRecord: RunArchiveRecord{
			TestID: vacantMove.ID, ArchivePath: "/tmp/l8", ManifestPath: "/tmp/l8/m.json",
			CreatedAt: vacantMove.StartTime, CompletedAt: *vacantMove.EndTime,
		},
	}
	if held, created, jErr := s.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(l8Job, ExecutionLeaseName, term0.OwnerID); jErr != nil || held || created {
		t.Fatalf("SO-29 L8 primary initial archive job on active worker completed test = (%v, %v, %v), want (false, false, nil)", held, created, jErr)
	}
	if _, err := s.GetArchiveFinalizationJob("missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unexpected GetArchiveFinalizationJob err: %v", err)
	}
}
