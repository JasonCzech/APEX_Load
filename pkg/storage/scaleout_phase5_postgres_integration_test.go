//go:build postgres_integration

package storage

import (
	"context"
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
}
