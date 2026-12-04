package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestPhase3Migrations107Through110AndSlotGuardsSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phase3_schema.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	for _, version := range []int{107, 108, 109, 110} {
		var count int
		if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&count); err != nil {
			t.Fatalf("query schema_migrations(%d): %v", version, err)
		}
		if count != 1 {
			t.Fatalf("expected migration %d applied once, got %d", version, count)
		}
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	test := &TestRecord{
		ID:        "sqlite-p3-guard",
		ProjectID: DefaultProjectID,
		Name:      "SQLite P3 Guard",
		Status:    "QUEUED",
		StartTime: now,
		Groups:    []any{},
	}
	if err := store.SaveTest(test); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}

	// SQLite triggers must reject worker-slot/grant metadata.
	if _, err := store.db.ExecContext(ctx, `UPDATE tests SET grant_slot = 1 WHERE id = ?`, test.ID); err == nil {
		t.Fatal("expected SQLite trigger to reject tests.grant_slot <> 0")
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE tests SET intended_slot = 1 WHERE id = ?`, test.ID); err == nil {
		t.Fatal("expected SQLite trigger to reject tests.intended_slot <> 0")
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO test_quota_reservations (test_id, project_id, execution_slot, state, reserved_vusers, window_start_at) VALUES (?, ?, 1, 'granted', 5, ?)`, test.ID, DefaultProjectID, now); err == nil {
		t.Fatal("expected SQLite trigger to reject worker test_quota_reservations.execution_slot <> 0")
	}

	// SQLite allows slot-0 reservation rows.
	if _, err := store.db.ExecContext(ctx, `INSERT INTO test_quota_reservations (test_id, project_id, execution_slot, state, reserved_vusers, window_start_at) VALUES (?, ?, 0, 'active', 5, ?)`, test.ID, DefaultProjectID, now); err != nil {
		t.Fatalf("expected SQLite slot-0 reservation insert to succeed: %v", err)
	}
	gotRes, err := store.GetTestQuotaReservation(ctx, test.ID)
	if err != nil {
		t.Fatalf("GetTestQuotaReservation: %v", err)
	}
	if gotRes.ExecutionSlot != 0 || gotRes.State != "active" || gotRes.ReservedVUsers != 5 {
		t.Fatalf("unexpected reservation row: %+v", gotRes)
	}

	// Fleet pools, execution targets, provisioning requests, and intents must block slot <> 0 on SQLite.
	if _, err := store.db.ExecContext(ctx, `INSERT INTO fleet_pools (id, name, execution_slot, created_at, updated_at) VALUES ('p1', 'Pool 1', 1, ?, ?)`, now, now); err == nil {
		t.Fatal("expected SQLite trigger to reject fleet_pools.execution_slot <> 0")
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO execution_targets (id, name, kind, execution_slot, created_at, updated_at) VALUES ('t1', 'Target 1', 'kubernetes', 1, ?, ?)`, now, now); err == nil {
		t.Fatal("expected SQLite trigger to reject execution_targets.execution_slot <> 0")
	}
}

func TestPhase3MigrationQuotaCeilingHelper(t *testing.T) {
	goalJSON, _ := json.Marshal(map[string]any{"max_vusers": 120})
	groupsJSON, _ := json.Marshal([]map[string]any{
		{"name": "g1", "vusers": 10},
		{"name": "g2", "vusers": 10},
		{"name": "obs", "vusers": 4, "role": "observer"},
	})
	assignJSON, _ := json.Marshal(map[string]any{"pool_id": "pool-az", "recovery_spare_vusers": 6})
	ceiling, poolID := computeMigrationQuotaCeilingAndPool(50, string(groupsJSON), string(goalJSON), "", string(assignJSON))
	// goalPeak = 120 + 4 = 124; plus 6 spare = 130.
	if ceiling != 130 || poolID != "pool-az" {
		t.Fatalf("computeMigrationQuotaCeilingAndPool = (%d, %q), want (130, \"pool-az\")", ceiling, poolID)
	}
}

func TestPhase3Slot0StartArchiveCloseAndPostWindowOpsSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phase3_lifecycle.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	acquired, term0, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-1", now, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("TryAcquireSchedulerLeaseTerm: (%v, %v)", acquired, err)
	}

	// Create PRE-EXECUTION test -> placement_state = 'unbound'.
	test := &TestRecord{
		ID:          "slot0-lifecycle-1",
		RefKey:      "RUN-SL0-1",
		ProjectID:   DefaultProjectID,
		Name:        "Slot 0 Lifecycle",
		Status:      "QUEUED",
		TotalVUsers: 25,
		StartTime:   now,
		Groups:      []any{map[string]any{"name": "default", "vusers": 25}},
	}
	if err := store.SaveTest(test); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}

	// SetTestIntendedSlot obeys Primary lease fencing.
	if ok, err := store.SetTestIntendedSlot(ctx, test.ID, 0, "wrong-owner", term0.Generation); err != nil || ok {
		t.Fatalf("expected wrong owner SetTestIntendedSlot to fence: ok=%v err=%v", ok, err)
	}
	if ok, err := store.SetTestIntendedSlot(ctx, test.ID, 0, term0.OwnerID, term0.Generation); err != nil || !ok {
		t.Fatalf("SetTestIntendedSlot failed: ok=%v err=%v", ok, err)
	}

	// Transition QUEUED -> INITIALIZING via standard slot-0 start path stamps placement_state='in_window' + quota reservation.
	test.Status = "INITIALIZING"
	test.ExecutionGeneration = term0.Generation
	if saved, err := store.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(test, ExecutionLeaseName, term0.OwnerID, DefaultDeploymentLeaseName, "", ""); err != nil || !saved {
		t.Fatalf("SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease: (%v, %v)", saved, err)
	}
	loaded, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatalf("GetTest: %v", err)
	}
	if loaded.PlacementState != "in_window" || loaded.ReservedVUsers != 25 {
		t.Fatalf("after slot-0 start: placement_state=%q reserved=%d, want in_window/25", loaded.PlacementState, loaded.ReservedVUsers)
	}
	res, err := store.GetTestQuotaReservation(ctx, test.ID)
	if err != nil {
		t.Fatalf("GetTestQuotaReservation: %v", err)
	}
	if res.State != "active" || res.ReservedVUsers != 25 || res.ExecutionSlot != 0 {
		t.Fatalf("unexpected slot-0 reservation: %+v", res)
	}

	// Baseline pin/unpin must reject an 'in_window' test.
	pinTime := time.Now().UTC()
	if _, _, err := store.SetTestComparisonBaselineIfLeaseHeld(test.ID, &pinTime, ExecutionLeaseName, term0.OwnerID); err == nil {
		t.Fatal("expected baseline pin to fail while test is in_window")
	}

	// Pre-enqueue initial archive job, then mark COMPLETE -> stays 'in_window' until CompleteArchiveFinalization closes window.
	endAt := now.Add(5 * time.Second)
	job := &ArchiveFinalizationJob{
		TestID:    test.ID,
		ProjectID: DefaultProjectID,
		ArchiveRecord: RunArchiveRecord{
			TestID:       test.ID,
			CreatedAt:    now,
			CompletedAt:  endAt,
			ArchivePath:  "/tmp/archive.zip",
			ManifestPath: "/tmp/manifest.json",
		},
	}
	if err := store.SaveArchiveFinalizationJob(job); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob: %v", err)
	}
	if resStatus, err := store.UpdateTestStatusIfActiveAndLeaseHeld(test.ID, "COMPLETE", &endAt, "", ExecutionLeaseName, term0.OwnerID); err != nil || resStatus != TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeld(COMPLETE): %v %v", resStatus, err)
	}
	// Quota reservation must be deleted on terminal status, while placement_state remains 'in_window' due to pending initial job.
	if _, err := store.GetTestQuotaReservation(ctx, test.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected quota reservation deleted on terminal status, got err=%v", err)
	}
	loaded, _ = store.GetTest(test.ID)
	if loaded.PlacementState != "in_window" {
		t.Fatalf("expected placement_state='in_window' with pending initial archive job, got %q", loaded.PlacementState)
	}

	// CompleteArchiveFinalization closes 'in_window' -> 'completed'.
	done, err := store.CompleteArchiveFinalization(test.ID, job.IntentToken, "", &job.ArchiveRecord)
	if err != nil || !done {
		t.Fatalf("CompleteArchiveFinalization: (%v, %v)", done, err)
	}
	loaded, _ = store.GetTest(test.ID)
	if loaded.PlacementState != "completed" {
		t.Fatalf("expected placement_state='completed' after archive finalization, got %q", loaded.PlacementState)
	}

	// Pin and Unpin both succeed on 'completed' under Primary lease.
	held, states, err := store.SetTestComparisonBaselineIfLeaseHeld(test.ID, &pinTime, ExecutionLeaseName, term0.OwnerID)
	if err != nil || !held || len(states) != 1 || !states[0].Pinned {
		t.Fatalf("pin baseline on completed: held=%v states=%+v err=%v", held, states, err)
	}
	held, states, err = store.SetTestComparisonBaselineIfLeaseHeld(test.ID, nil, ExecutionLeaseName, term0.OwnerID)
	if err != nil || !held || len(states) != 1 || states[0].Pinned {
		t.Fatalf("unpin baseline on completed: held=%v states=%+v err=%v", held, states, err)
	}

	// Notes with archive refresh succeed on 'completed'.
	if ok, err := store.CreateTestNoteAndArchiveRefreshIfLeaseHeld(&TestNote{
		ID: "note-1", TestID: test.ID, Body: "post-window note", CreatedBy: "op", UpdatedBy: "op",
	}, ExecutionLeaseName, term0.OwnerID); err != nil || !ok {
		t.Fatalf("CreateTestNoteAndArchiveRefreshIfLeaseHeld: ok=%v err=%v", ok, err)
	}
}

func TestPhase3TerminateExpiredSchedulerLeaseTermSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phase3_terminate.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC()
	// Acquire a live lease for 2s.
	acq, term, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "owner-live", now, 2*time.Second)
	if err != nil || !acq {
		t.Fatalf("TryAcquireSchedulerLeaseTerm: (%v, %v)", acq, err)
	}
	// Unexpired term cannot be terminated.
	terminated, err := store.TerminateExpiredSchedulerLeaseTerm(ctx, ExecutionLeaseName, term.OwnerID, term.Generation, 0)
	if err != nil || terminated {
		t.Fatalf("expected unexpired term not terminated, got (%v, %v)", terminated, err)
	}
	// Force row expiry into the past cleanly using SQLite datetime format matching store.
	expiredAt := time.Now().UTC().Add(-5 * time.Second)
	if _, err := store.db.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = ? WHERE name = ?`, expiredAt, ExecutionLeaseName); err != nil {
		t.Fatalf("expire lease row: %v", err)
	}
	// Huge headroom larger than elapsed expiry refuses termination.
	terminated, err = store.TerminateExpiredSchedulerLeaseTerm(ctx, ExecutionLeaseName, term.OwnerID, term.Generation, 30*time.Second)
	if err != nil || terminated {
		t.Fatalf("expected headroom check to block termination, got (%v, %v)", terminated, err)
	}
	// Exact owner/gen with satisfied headroom succeeds: owner_id cleared, generation += 1, expires_at preserved.
	terminated, err = store.TerminateExpiredSchedulerLeaseTerm(ctx, ExecutionLeaseName, term.OwnerID, term.Generation, time.Second)
	if err != nil || !terminated {
		t.Fatalf("TerminateExpiredSchedulerLeaseTerm: (%v, %v)", terminated, err)
	}
	after, err := store.GetSchedulerLease(ExecutionLeaseName)
	if err != nil {
		t.Fatalf("GetSchedulerLease: %v", err)
	}
	if after.OwnerID != "" || after.Generation != term.Generation+1 {
		t.Fatalf("unexpected lease state after termination: %+v (prev gen %d)", after, term.Generation)
	}
}

func TestPhase3CapacityInstanceIntentLeaseTermFencingSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phase3_intents.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC().Truncate(time.Millisecond)
	pool := &FleetPool{ID: "pool-slot0", Name: "Pool Slot 0", Status: "active", DesiredSize: 1}
	if err := store.SaveFleetPool(pool); err != nil {
		t.Fatalf("SaveFleetPool: %v", err)
	}
	req := &ProvisioningRequest{
		ID:           "req-slot0",
		FleetPoolID:  pool.ID,
		Revision:     1,
		AttemptToken: "attempt-1",
		Status:       "provisioning",
		DesiredCount: 1,
	}
	if err := store.SaveProvisioningRequest(req); err != nil {
		t.Fatalf("SaveProvisioningRequest: %v", err)
	}
	acquired, term0, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "owner-0", now, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("TryAcquireSchedulerLeaseTerm: (%v, %v)", acquired, err)
	}

	intent := &CapacityInstanceIntent{
		ID:                    "intent-lease-fence-1",
		ExecutionTargetID:     "target-0",
		FleetPoolID:           pool.ID,
		ProvisioningRequestID: req.ID,
		ClientToken:           "client-1",
		LaunchNonce:           "nonce-1",
		GeneratorID:           "gen-fence-1",
		State:                 CapacityIntentPlanned,
	}
	// Wrong generation must fence create.
	created, err := store.CreateCapacityInstanceIntentIfLeaseTermHeld(intent, req.ID, req.AttemptToken, ExecutionLeaseName, term0.OwnerID, term0.Generation+1)
	if err != nil || created {
		t.Fatalf("expected stale generation create to be fenced, got (%v, %v)", created, err)
	}
	// Missing fleet pool must fence create.
	missingPoolIntent := *intent
	missingPoolIntent.FleetPoolID = "missing-pool"
	created, err = store.CreateCapacityInstanceIntentIfLeaseTermHeld(&missingPoolIntent, req.ID, req.AttemptToken, ExecutionLeaseName, term0.OwnerID, term0.Generation)
	if err != nil || created {
		t.Fatalf("expected missing pool create to be fenced, got (%v, %v)", created, err)
	}
	// Valid lease term + pool slot creates intent.
	created, err = store.CreateCapacityInstanceIntentIfLeaseTermHeld(intent, req.ID, req.AttemptToken, ExecutionLeaseName, term0.OwnerID, term0.Generation)
	if err != nil || !created {
		t.Fatalf("CreateCapacityInstanceIntentIfLeaseTermHeld: (%v, %v)", created, err)
	}

	// UpdateCapacityInstanceIntentIfLeaseTermHeld rejects stale lease generation and accepts valid generation.
	stale := *intent
	stale.State = CapacityIntentTerminating
	updated, err := store.UpdateCapacityInstanceIntentIfLeaseTermHeld(&stale, intent.UpdatedAt, ExecutionLeaseName, term0.OwnerID, term0.Generation+1)
	if err != nil || updated {
		t.Fatalf("expected stale generation update to be fenced, got (%v, %v)", updated, err)
	}
	valid := *intent
	valid.State = CapacityIntentTerminating
	updated, err = store.UpdateCapacityInstanceIntentIfLeaseTermHeld(&valid, intent.UpdatedAt, ExecutionLeaseName, term0.OwnerID, term0.Generation)
	if err != nil || !updated {
		t.Fatalf("UpdateCapacityInstanceIntentIfLeaseTermHeld: (%v, %v)", updated, err)
	}
}
