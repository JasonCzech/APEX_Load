//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestPhase5PostgresMixedVersionCleanupAndDisableBlockers(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase5_mixed_cleanup")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 1. Live slot-0 primary lease + worker quota reservation blocks disable & V113 non-slot-aware takeover.
	held0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-1", now, time.Minute)
	if err != nil || !held0 {
		t.Fatalf("acquire slot 0: %v", err)
	}
	held1, term1, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker-1", now, time.Minute)
	if err != nil || !held1 {
		t.Fatalf("acquire slot 1: %v", err)
	}
	rec := &TestRecord{
		ID:        "pg-mixed-completed",
		RefKey:    "pg-mixed-completed",
		Name:      "pg-mixed-completed",
		ProjectID: DefaultProjectID,
		StartTime: now,
		StartedAt: &now,
		Status:    "COMPLETE",
		Groups:    []any{},
	}
	if err := s.SaveTest(rec); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE tests SET execution_slot = 1, placement_state = 'completed', grant_slot = 0 WHERE id = ? AND set_config('apexload.slot_aware', '1', true) = '1'`, rec.ID); err != nil {
		t.Fatalf("mark test completed on slot 1: %v", err)
	}
	// Seed an expired slot-1 replay session tombstone and an orphaned slot-1 quota reservation.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO replay_session_leases (session_id, owner_token, project_id, state, generation, execution_slot, execution_lease_owner, expires_at, updated_at)
		SELECT 'sess-exp-slot1', 'tok-1', ?, 'retained', 1, 1, 'worker-1', clock_timestamp() - INTERVAL '1 minute', clock_timestamp()
		WHERE set_config('apexload.slot_aware', '1', true) = '1'`, DefaultProjectID); err != nil {
		t.Fatalf("seed expired slot1 session: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO test_quota_reservations (test_id, project_id, execution_slot, state, reserved_vusers, pool_id, window_start_at, created_at, updated_at)
		SELECT ?, ?, 1, 'active', 25, '', clock_timestamp(), clock_timestamp(), clock_timestamp()
		WHERE set_config('apexload.slot_aware', '1', true) = '1'`, rec.ID, DefaultProjectID); err != nil {
		t.Fatalf("seed worker quota reservation: %v", err)
	}

	// Release slot 1 and clear worker_lease_until so only worker quota reservation remains.
	if err := s.ReleaseSchedulerLease(term1.Name, term1.OwnerID); err != nil {
		t.Fatalf("release slot 1: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE scheduler_leases SET worker_lease_until = NULL, expires_at = clock_timestamp() - INTERVAL '1 second' WHERE name IN (?, ?) AND set_config('apexload.slot_aware', '1', true) = '1'`,
		ExecutionLeaseName, term1.Name); err != nil {
		t.Fatalf("expire leases: %v", err)
	}
	blockers, err := s.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext: %v", err)
	}
	if !blockers.WorkerQuotaReservations {
		t.Fatalf("expected WorkerQuotaReservations blocker, got %+v", blockers)
	}
	// Clean the worker quota reservation (as a slot-aware session) and verify non-slot-aware DELETE on expired slot-1 replay session and completed slot-1 test succeeds!
	if _, err := s.db.ExecContext(ctx, `DELETE FROM test_quota_reservations WHERE test_id = ? AND set_config('apexload.slot_aware', '1', true) = '1'`, rec.ID); err != nil {
		t.Fatalf("delete quota reservation: %v", err)
	}
	if _, err := s.db.db.ExecContext(ctx, `UPDATE scheduler_leases SET owner_id = 'legacy-owner', generation = generation + 1, expires_at = clock_timestamp() + INTERVAL '30 seconds' WHERE name = 'controller-execution-leader'`); err != nil {
		t.Fatalf("expected non-slot-aware takeover to succeed after blockers cleared: %v", err)
	}
	if _, err := s.db.db.ExecContext(ctx, `DELETE FROM replay_session_leases WHERE expires_at <= clock_timestamp()`); err != nil {
		t.Fatalf("expected non-slot-aware purge of expired slot-1 replay session to succeed: %v", err)
	}
	if _, err := s.db.db.ExecContext(ctx, `DELETE FROM tests WHERE id = $1`, rec.ID); err != nil {
		t.Fatalf("expected non-slot-aware delete of completed slot-1 test to succeed: %v", err)
	}
	_ = term0
}

func TestPhase5PostgresPatchGeneratorMetadataCapacityRankOrderNoDeadlock(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase5_rank_order_4a_4c")
	s := pg.SQLiteStore
	now := time.Now().UTC().Truncate(time.Microsecond)

	held, term, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-owner", now, time.Minute)
	if err != nil || !held {
		t.Fatalf("acquire lease: %v", err)
	}
	if err := s.CreateExecutionTarget(&ExecutionTarget{
		ID:               "et-lock-order",
		Name:             "et-lock-order",
		Kind:             ExecutionTargetStatic,
		Region:           "local",
		ConnectivityMode: "direct",
		StandingOwner:    "apex",
		BurstOwner:       "disabled",
		ArchiveMode:      "controller_pull",
		Static:           &StaticExecutionTargetSpec{Targets: []string{"10.1.0.2:9090"}},
		Status:           "active",
		ExecutionSlot:    0,
	}); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	if err := s.SaveFleetPool(&FleetPool{
		ID:                "pool-lock-order",
		Name:              "pool-lock-order",
		CloudProvider:     CloudProviderAWS,
		Status:            "active",
		ExecutionTargetID: "et-lock-order",
	}); err != nil {
		t.Fatalf("SaveFleetPool: %v", err)
	}
	req := &ProvisioningRequest{
		ID:                "req-lock-order",
		AttemptToken:      "attempt-1",
		FleetPoolID:       "pool-lock-order",
		ExecutionTargetID: "et-lock-order",
		Status:            "pending",
		DesiredCount:      1,
	}
	if err := s.SaveProvisioningRequest(req); err != nil {
		t.Fatalf("SaveProvisioningRequest: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	poolID := "pool-lock-order"
	target := "10.1.0.2:9090"
	for i := range 8 {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			_, patchErr := s.PatchGeneratorMetadataIfCapacityAttemptHeld("gen-lock-order", GeneratorMetadataPatch{
				Target:         &target,
				FleetPoolID:    &poolID,
				FleetPoolIDSet: true,
			}, req.ID, req.AttemptToken, term.Name, term.OwnerID, term.Generation)
			if patchErr != nil {
				errCh <- patchErr
			}
		}(i)
		go func(idx int) {
			defer wg.Done()
			suffix := string(rune('a' + idx))
			_, intentErr := s.CreateCapacityInstanceIntentIfLeaseTermHeld(&CapacityInstanceIntent{
				ID:                    "intent-" + suffix,
				ExecutionTargetID:     "et-lock-order",
				ProvisioningRequestID: req.ID,
				FleetPoolID:           poolID,
				ClientToken:           "client-" + suffix,
				LaunchNonce:           "nonce-" + suffix,
				GeneratorID:           "gen-intent-" + suffix,
				ProviderID:            "i-" + suffix,
				State:                 CapacityIntentPlanned,
			}, req.ID, req.AttemptToken, term.Name, term.OwnerID, term.Generation)
			if intentErr != nil {
				errCh <- intentErr
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent Rank 4a/4c operation failed (possible deadlock): %v", e)
	}
}

func TestPhase5PostgresWorkerSlotNewRowStartsAboveClusterMaxGen(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase5_slot_max_gen")
	s := pg.SQLiteStore
	now := time.Now().UTC().Truncate(time.Microsecond)

	held0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "p-1", now, time.Minute)
	if err != nil || !held0 {
		t.Fatalf("acquire slot 0: %v", err)
	}
	rotated, term0, err := s.RotateSchedulerLeaseTermAtLeast(context.Background(), ExecutionLeaseName, term0.OwnerID, term0.Generation, "p-2", time.Minute, nil, 9)
	if err != nil || !rotated || term0.Generation != 9 {
		t.Fatalf("rotate slot 0 to 9: rotated=%v term=%+v err=%v", rotated, term0, err)
	}
	// Brand-new worker slot 2 row must initialize > clusterMaxGen (10), not 1.
	held2, term2, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-2", "w-2", now, time.Minute)
	if err != nil || !held2 {
		t.Fatalf("acquire slot 2: %v", err)
	}
	if term2.Generation <= 9 {
		t.Fatalf("expected brand-new worker slot 2 generation > 9, got %d", term2.Generation)
	}
	// Missing worker slot seeded via CreateExecutionTarget (ensureWorkerSlotLeasesExistBeforeTx)
	// must also start strictly above clusterMaxGen, never equal to it.
	if err := s.CreateExecutionTarget(&ExecutionTarget{
		ID:            "pg-r6-slot4-target",
		Name:          "PG R6 Slot 4",
		Kind:          ExecutionTargetStatic,
		Region:        "eastus2",
		Static:        &StaticExecutionTargetSpec{Targets: []string{"gen-r6-4:9090"}},
		ExecutionSlot: 4,
		CreatedAt:     now,
		UpdatedAt:     now,
	}); err != nil {
		t.Fatalf("CreateExecutionTarget(slot 4): %v", err)
	}
	slot4Lease, _ := ExecutionLeaseNameForSlot(4)
	lease4, err := s.GetSchedulerLease(slot4Lease)
	if err != nil || lease4 == nil {
		t.Fatalf("GetSchedulerLease(slot 4): lease=%+v err=%v", lease4, err)
	}
	if lease4.Generation <= term2.Generation {
		t.Fatalf("expected CreateExecutionTarget seeded slot 4 generation > %d, got %d", term2.Generation, lease4.Generation)
	}
}

func TestPhase5PostgresWorkerQuotaFencingWindowClampAndHighestSlot(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase5_worker_quota_high_slot")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	held0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "p-0", now, time.Minute)
	if err != nil || !held0 {
		t.Fatalf("acquire slot 0: %v", err)
	}
	slot3Lease, _ := ExecutionLeaseNameForSlot(3)
	held3, term3, err := s.TryAcquireSchedulerLeaseTerm(slot3Lease, "w-3", now, time.Minute)
	if err != nil || !held3 {
		t.Fatalf("acquire slot 3: %v", err)
	}
	win10 := now.Add(10 * time.Minute)
	win30 := now.Add(30 * time.Minute)
	run := &TestRecord{
		ID: "pg-r5-q-high", ProjectID: DefaultProjectID, Name: "PG R5 Quota & Slot 3",
		Status: "QUEUED", TotalVUsers: 4, Duration: int64(10 * time.Minute),
		StartTime: now, CapacityWindowEndAt: &win10,
	}
	if err := s.SaveTest(run); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if held, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID: run.ID, RefKey: run.RefKey, ProjectID: DefaultProjectID, StartTime: now,
		TargetSlot: 3, GrantOwnerID: term3.OwnerID, GrantGeneration: term3.Generation,
		GrantID: "grant-pg-r5-3", ReservedVUsers: 4, WindowStartAt: now, WindowEndAt: &win10,
		GlobalMaxConcurrentTests: 10,
	}); err != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
	}
	// Real SQL HighestActiveWorkerSlotContext picks up grant_slot=3.
	if highest, err := s.HighestActiveWorkerSlotContext(ctx); err != nil || highest != 3 {
		t.Fatalf("HighestActiveWorkerSlotContext(granted) = (%d, %v), want (3, nil)", highest, err)
	}
	// Accept onto slot 3 -> in_window.
	loaded, err := s.GetTest(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	loaded.Status = "SHAKEOUT"
	if ok, err := s.SaveTestStartWithGrantAcceptance(loaded, slot3Lease, term3.OwnerID, TestStartGrantAcceptance{
		GrantID: "grant-pg-r5-3", ExpectedGeneration: term3.Generation,
	}, DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
		t.Fatalf("SaveTestStartWithGrantAcceptance: ok=%v err=%v", ok, err)
	}
	// Resize worker fence rejects zero/mismatched term, accepts matching term3.
	if held, _, err := s.ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, run.ID, 0, term3.Generation, 6, nil); !held || !errors.Is(err, ErrTestQuotaReservationConflict) {
		t.Fatalf("expected slot 0 rejected: held=%v err=%v", held, err)
	}
	if held, _, err := s.ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, run.ID, 3, term3.Generation+1, 6, nil); !held || !errors.Is(err, ErrTestQuotaReservationConflict) {
		t.Fatalf("expected stale gen rejected: held=%v err=%v", held, err)
	}
	if held, res, err := s.ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, run.ID, 3, term3.Generation, 6, &win30); err != nil || !held || res.ReservedVUsers != 6 {
		t.Fatalf("matching worker resize: held=%v res=%+v err=%v", held, res, err)
	}
	// Persist tests.capacity_window_end_at = win30, then verify stale win10 rollback cannot move window_end_at backward.
	loaded, _ = s.GetTest(run.ID)
	loaded.CapacityWindowEndAt = &win30
	if ok, err := s.SaveTestIfLeaseHeld(loaded, slot3Lease, term3.OwnerID); err != nil || !ok {
		t.Fatalf("SaveTestIfLeaseHeld(win30): ok=%v err=%v", ok, err)
	}
	held, rel, err := s.ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, run.ID, 3, term3.Generation, 4, 4, &win10, true)
	if err != nil || !held || rel == nil || rel.ReservedVUsers != 4 || rel.WindowEndAt == nil || !rel.WindowEndAt.Equal(win30) {
		t.Fatalf("expected window_end_at clamped at win30 (%v), got held=%v rel=%+v err=%v", win30, held, rel, err)
	}

	// Mark run COMPLETE (zero active runs/reservations remaining), verify slot drops to 0, then enqueue an initial
	// archive_finalization_jobs row on slot 3 and confirm HighestActiveWorkerSlotContext returns 3.
	if resStatus, err := s.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(run.ID, "COMPLETE", &now, "", "", slot3Lease, term3.OwnerID); err != nil || resStatus != TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatus(COMPLETE): res=%v err=%v", resStatus, err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM test_quota_reservations WHERE test_id = ?`, run.ID); err != nil {
		t.Fatalf("delete quota reservation: %v", err)
	}
	if highest, err := s.HighestActiveWorkerSlotContext(ctx); err != nil || highest != 0 {
		t.Fatalf("HighestActiveWorkerSlotContext(idle before pending archive) = (%d, %v), want (0, nil)", highest, err)
	}
	if err := s.SaveArchiveFinalizationJob(&ArchiveFinalizationJob{TestID: run.ID, ProjectID: DefaultProjectID}); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob: %v", err)
	}
	if highest, err := s.HighestActiveWorkerSlotContext(ctx); err != nil || highest != 3 {
		t.Fatalf("HighestActiveWorkerSlotContext(pending archive) = (%d, %v), want (3, nil)", highest, err)
	}
}
