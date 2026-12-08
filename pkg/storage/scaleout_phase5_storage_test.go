package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPhase5SQLiteLiveTablesSlotGuardAndDisableBlockers(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phase5.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	rec := &TestRecord{
		ID:        "run-lt-guard",
		RefKey:    "run-lt-guard",
		Name:      "lt-guard",
		ProjectID: DefaultProjectID,
		StartTime: now,
		StartedAt: &now,
		Status:    "RUNNING",
		Groups:    []any{},
	}
	if err := store.SaveTest(rec); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO live_tables (
		id, test_id, project_id, run_incarnation, alias, profile, durability, state,
		seed_digest, seed_metadata, owner_lease_name, owner_id, owner_generation,
		revision, checkpoint_revision, created_at, updated_at, initial_checkpoint_hash,
		checkpoint_payload, checkpoint_hash, journal_bytes, journal_count)
		VALUES ('lt-worker', ?, ?, 'inc-1', 'users', 'queue', 'durable', 'open',
			'', '{}', 'controller-execution-slot-1', 'owner-1', 1,
			1, 0, ?, ?, '', '', '', 0, 0)`,
		rec.ID, DefaultProjectID, now, now); err == nil {
		t.Fatal("expected SQLite trigger to reject live_tables with worker owner_lease_name")
	}

	// Primary live_tables row must not trigger OpenWorkerLiveTables blocker.
	if _, err := store.db.ExecContext(ctx, `INSERT INTO live_tables (
		id, test_id, project_id, run_incarnation, alias, profile, durability, state,
		seed_digest, seed_metadata, owner_lease_name, owner_id, owner_generation,
		revision, checkpoint_revision, created_at, updated_at, initial_checkpoint_hash,
		checkpoint_payload, checkpoint_hash, journal_bytes, journal_count)
		VALUES ('lt-primary', ?, ?, 'inc-1', 'users', 'queue', 'durable', 'open',
			'', '{}', 'controller-execution-leader', 'owner-0', 1,
			1, 0, ?, ?, '', '', '', 0, 0)`,
		rec.ID, DefaultProjectID, now, now); err != nil {
		t.Fatalf("insert primary live_table: %v", err)
	}
	blockers, err := store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext: %v", err)
	}
	if blockers.OpenWorkerLiveTables || blockers.WorkerQuotaReservations || blockers.Any() {
		t.Fatalf("expected zero blockers for slot-0 live_table, got %+v", blockers)
	}
}

func TestPhase5DeleteTestIfLeaseHeldFencesGrantedTests(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phase5_delete.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	held, term, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-1", now, time.Minute)
	if err != nil || !held {
		t.Fatalf("acquire primary lease: held=%v err=%v", held, err)
	}
	rec := &TestRecord{
		ID:        "granted-delete-fence",
		RefKey:    "granted-delete-fence",
		Name:      "granted-delete-fence",
		ProjectID: DefaultProjectID,
		StartTime: now,
		Status:    "QUEUED",
		Groups:    []any{},
	}
	if err := store.SaveTest(rec); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	// Simulate an active worker grant before slot execution_slot flips (status=QUEUED,
	// placement_state='granted', grant_slot=1, execution_slot=0).
	if _, err := store.db.ExecContext(ctx, `UPDATE tests SET placement_state = 'granted', grant_owner_id = 'worker-1', grant_generation = 1, grant_id = 'grant-1' WHERE id = ?`, rec.ID); err != nil {
		t.Fatalf("mark granted: %v", err)
	}

	preCheck, err := store.CheckTestDeletionAllowedForSlot(rec.ID, 0)
	if err != nil {
		t.Fatalf("CheckTestDeletionAllowedForSlot: %v", err)
	}
	if preCheck != LeaseFencedDeleteActive {
		t.Fatalf("expected LeaseFencedDeleteActive for granted QUEUED test, got %v", preCheck)
	}

	delRes, err := store.DeleteTestIfLeaseHeld(rec.ID, ExecutionLeaseName, term.OwnerID)
	if err != nil {
		t.Fatalf("DeleteTestIfLeaseHeld: %v", err)
	}
	if delRes != LeaseFencedDeleteActive {
		t.Fatalf("expected LeaseFencedDeleteActive, got %v", delRes)
	}
	if _, err := store.GetTest(rec.ID); err != nil {
		t.Fatalf("granted test must remain present after fenced delete, GetTest err=%v", err)
	}
}

func TestPhase5LeaseFencedFleetMutationsAndRotateAtLeast(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phase5_fleet_fencing.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	held1, term1, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "owner-1", now, time.Minute)
	if err != nil || !held1 {
		t.Fatalf("acquire term 1: %v", err)
	}
	if err := store.SaveFleetPool(&FleetPool{
		ID:            "pool-1",
		Name:          "pool-1",
		CloudProvider: CloudProviderAWS,
		Status:        "active",
	}); err != nil {
		t.Fatalf("SaveFleetPool: %v", err)
	}

	// Rotate term at least to generation 10 (skipping ahead cleanly).
	rotated, term2, err := store.RotateSchedulerLeaseTermAtLeast(ctx, ExecutionLeaseName, term1.OwnerID, term1.Generation, "owner-2", time.Minute, nil, 10)
	if err != nil || !rotated || term2.Generation != 10 {
		t.Fatalf("RotateSchedulerLeaseTermAtLeast: rotated=%v term=%+v err=%v", rotated, term2, err)
	}

	// Stale owner-1/gen-1 must be refused by all newly fenced mutations.
	req := &ProvisioningRequest{
		ID:           "req-stale",
		FleetPoolID:  "pool-1",
		DesiredCount: 2,
	}
	held, created, err := store.CreateProvisioningRequestIfAbsentIfLeaseTermHeld(ctx, ExecutionLeaseName, term1.OwnerID, term1.Generation, req)
	if err != nil || held || created {
		t.Fatalf("expected stale CreateProvisioningRequest to return held=false created=false, got held=%v created=%v err=%v", held, created, err)
	}
	target := "10.0.0.1:9090"
	held, _, err = store.PatchGeneratorMetadataIfLeaseTermHeld(ctx, ExecutionLeaseName, term1.OwnerID, term1.Generation, "gen-1", GeneratorMetadataPatch{Target: &target})
	if err != nil || held {
		t.Fatalf("expected stale PatchGeneratorMetadata to return held=false, got held=%v err=%v", held, err)
	}
	held, err = store.DeleteGeneratorMetadataIfLeaseTermHeld(ctx, ExecutionLeaseName, term1.OwnerID, term1.Generation, "gen-1")
	if err != nil || held {
		t.Fatalf("expected stale DeleteGeneratorMetadata to return held=false, got held=%v err=%v", held, err)
	}

	// Active term2 succeeds.
	held, created, err = store.CreateProvisioningRequestIfAbsentIfLeaseTermHeld(ctx, ExecutionLeaseName, term2.OwnerID, term2.Generation, req)
	if err != nil || !held || !created {
		t.Fatalf("expected active CreateProvisioningRequest to succeed, got held=%v created=%v err=%v", held, created, err)
	}
	held, meta, err := store.PatchGeneratorMetadataIfLeaseTermHeld(ctx, ExecutionLeaseName, term2.OwnerID, term2.Generation, "gen-1", GeneratorMetadataPatch{Target: &target})
	if err != nil || !held || meta == nil || meta.Target != target {
		t.Fatalf("expected active PatchGeneratorMetadata to succeed, got held=%v meta=%+v err=%v", held, meta, err)
	}
	held, err = store.DeleteGeneratorMetadataIfLeaseTermHeld(ctx, ExecutionLeaseName, term2.OwnerID, term2.Generation, "gen-1")
	if err != nil || !held {
		t.Fatalf("expected active DeleteGeneratorMetadata to succeed, got held=%v err=%v", held, err)
	}
	if _, err := store.GetGeneratorMetadata("gen-1"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "no rows") {
		t.Fatalf("expected gen-1 deleted, got %v", err)
	}
}
