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

func TestPhase3Round1StorageFixesSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phase3_r1_fixes.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	acq, term0, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "owner-r1-0", now, time.Minute)
	if err != nil || !acq {
		t.Fatalf("TryAcquireSchedulerLeaseTerm: (%v, %v)", acq, err)
	}

	// Finding 1: SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease enforces EnforceQuotaOnStart and does not double-count SHAKEOUT -> INITIALIZING.
	proj, err := store.GetProject(DefaultProjectID)
	if err != nil || proj == nil {
		t.Fatalf("GetProject: %v", err)
	}
	proj.Settings.MaxConcurrentTests = 1
	proj.Settings.MaxVUsers = 10
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	t1 := &TestRecord{
		ID: "r1-q-1", RefKey: "R1Q-1", ProjectID: DefaultProjectID, Name: "R1 Q1",
		Status: "SHAKEOUT", TotalVUsers: 8, StartTime: now, Groups: []any{},
		ExecutionGeneration:      term0.Generation,
		EnforceQuotaOnStart:      true,
		GlobalMaxConcurrentTests: 5,
	}
	if err := store.SaveTest(&TestRecord{
		ID: t1.ID, RefKey: t1.RefKey, ProjectID: DefaultProjectID, Name: t1.Name,
		Status: "QUEUED", TotalVUsers: 8, StartTime: now, Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest(t1): %v", err)
	}
	t2 := &TestRecord{
		ID: "r1-q-2", RefKey: "R1Q-2", ProjectID: DefaultProjectID, Name: "R1 Q2",
		Status: "QUEUED", TotalVUsers: 4, StartTime: now, Groups: []any{},
	}
	if err := store.SaveTest(t2); err != nil {
		t.Fatalf("SaveTest(t2): %v", err)
	}
	saved, err := store.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(t1, ExecutionLeaseName, term0.OwnerID, DefaultDeploymentLeaseName, "", "")
	if err != nil || !saved {
		t.Fatalf("SaveTestStart(t1 SHAKEOUT): saved=%v err=%v", saved, err)
	}
	// Transition same test SHAKEOUT -> INITIALIZING must not double-count its 8 VUsers against MaxVUsers=10.
	t1Init := *t1
	t1Init.Status = "INITIALIZING"
	if saved, err := store.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(&t1Init, ExecutionLeaseName, term0.OwnerID, DefaultDeploymentLeaseName, "", ""); err != nil || !saved {
		t.Fatalf("SaveTestStart(t1 INITIALIZING self non-double-count): saved=%v err=%v", saved, err)
	}
	// Second concurrent start on Slot 0 must fail with ErrTestQuotaExceeded!
	t2Start := *t2
	t2Start.Status = "INITIALIZING"
	t2Start.ExecutionGeneration = term0.Generation
	t2Start.EnforceQuotaOnStart = true
	t2Start.GlobalMaxConcurrentTests = 5
	if saved, err := store.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(&t2Start, ExecutionLeaseName, term0.OwnerID, DefaultDeploymentLeaseName, "", ""); !errors.Is(err, ErrTestQuotaExceeded) || saved {
		t.Fatalf("expected ErrTestQuotaExceeded for concurrent t2, got saved=%v err=%v", saved, err)
	}
	// Approved over-quota execution plan ('quota_burst') bypasses settings.MaxVUsers when within ApprovedPeakVUsers.
	burstTest := &TestRecord{
		ID: "r1-burst-1", RefKey: "R1B-1", ProjectID: DefaultProjectID, Name: "R1 Burst",
		Status: "QUEUED", TotalVUsers: 25, StartTime: now, Groups: []any{},
		ExecutionPlanApproval: map[string]any{
			"id": "appr-1", "plan_id": "plan-1", "plan_content_hash": "hash-1",
			"policy": "quota_burst", "status": "approved", "approved_peak_vusers": 25,
		},
	}
	if err := store.SaveTest(burstTest); err != nil {
		t.Fatalf("SaveTest(burstTest): %v", err)
	}
	proj.Settings.MaxConcurrentTests = 3
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject(concurrency=3): %v", err)
	}
	burstStart := *burstTest
	burstStart.Status = "INITIALIZING"
	burstStart.ExecutionGeneration = term0.Generation
	burstStart.EnforceQuotaOnStart = true
	burstStart.GlobalMaxConcurrentTests = 5
	if saved, err := store.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(&burstStart, ExecutionLeaseName, term0.OwnerID, DefaultDeploymentLeaseName, "", ""); err != nil || !saved {
		t.Fatalf("expected approved quota_burst run to bypass project MaxVUsers=10, got saved=%v err=%v", saved, err)
	}

	// Finding 3: UpdateExecutionTargetIfUnchanged tracks execution_slot changes in placementChanged (detecting bound pool references even on SQLite).
	target := &ExecutionTarget{
		ID: "et-r1-slot", Name: "ET R1 Slot", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0,
		Static:        &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9191"}},
	}
	if err := store.CreateExecutionTarget(target); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	refPool := &FleetPool{ID: "pool-r1-ref", Name: "Pool R1 Ref", CloudProvider: "static", Status: "active", ExecutionTargetID: target.ID}
	if err := store.SaveFleetPool(refPool); err != nil {
		t.Fatalf("SaveFleetPool(ref): %v", err)
	}
	target.ExecutionSlot = 2
	if updated, err := store.UpdateExecutionTargetIfUnchanged(target, target.UpdatedAt); !errors.Is(err, ErrExecutionTargetReferenced) || updated {
		t.Fatalf("expected ErrExecutionTargetReferenced when changing execution_slot of bound target, got updated=%v err=%v", updated, err)
	}

	// Finding 4: UpdateFleetPoolAndRebindSlotIfLeaseHeld atomic stale check + shared target rejection.
	sharedET := &ExecutionTarget{
		ID: "et-shared-r1", Name: "ET Shared R1", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0,
		Static:        &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9292"}},
	}
	if err := store.CreateExecutionTarget(sharedET); err != nil {
		t.Fatalf("CreateExecutionTarget(shared): %v", err)
	}
	poolA := &FleetPool{ID: "pool-r1-a", Name: "Pool R1 A", CloudProvider: "static", Status: "active", ExecutionTargetID: sharedET.ID}
	poolB := &FleetPool{ID: "pool-r1-b", Name: "Pool R1 B", CloudProvider: "static", Status: "active", ExecutionTargetID: sharedET.ID}
	if err := store.SaveFleetPool(poolA); err != nil {
		t.Fatalf("SaveFleetPool(A): %v", err)
	}
	if err := store.SaveFleetPool(poolB); err != nil {
		t.Fatalf("SaveFleetPool(B): %v", err)
	}
	staleTime := poolA.UpdatedAt.Add(-time.Minute)
	held, okUpdate, err := store.UpdateFleetPoolAndRebindSlotIfLeaseHeld(ctx, 0, poolA, nil, false, staleTime, nil, term0.OwnerID, term0.Generation)
	if err != nil || !held || okUpdate {
		t.Fatalf("expected stale expectedUpdatedAt to return (true, false, nil), got (%v, %v, %v)", held, okUpdate, err)
	}
	gotA, _ := store.GetFleetPool(poolA.ID)
	if gotA.ExecutionSlot != 0 {
		t.Fatalf("expected pool A to remain on slot 0 after stale rebind, got %d", gotA.ExecutionSlot)
	}
}

func TestPhase3Round2StorageFixesSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phase3_r2.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "p3-r2-primary", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}

	// Finding 2 & 12 (SQLite): Verify RebindIdleFleetPoolSlotIfLeaseHeld / CreateFleetPoolWithMembers check project_live_tables & target slot inside tx cleanly without SQLite pool deadlocks.
	targetSlot0 := &ExecutionTarget{
		ID: "r2-et-0", Name: "R2 ET 0", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0, Static: &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9501"}},
	}
	if err := store.CreateExecutionTarget(targetSlot0); err != nil {
		t.Fatalf("CreateExecutionTarget(0): %v", err)
	}
	pool := &FleetPool{
		ID: "r2-pool-live", Name: "R2 Pool Live", CloudProvider: "static", Status: "active",
		ExecutionSlot: 0, ExecutionTargetID: targetSlot0.ID,
	}
	if err := store.CreateFleetPoolWithMembers(pool, nil); err != nil {
		t.Fatalf("CreateFleetPoolWithMembers(valid): %v", err)
	}
	// Missing target must fail lockAndVerifyExecutionTargetSlotTx cleanly inside tx.
	if err := store.CreateFleetPoolWithMembers(&FleetPool{
		ID: "r2-pool-missing-et", Name: "R2 Pool Missing ET", CloudProvider: "static", Status: "active",
		ExecutionSlot: 0, ExecutionTargetID: "non-existent-et",
	}, nil); err == nil {
		t.Fatal("expected missing execution target error on CreateFleetPoolWithMembers")
	}
	// Trigger guard prevents slot 1 in SQLite; PostgreSQL suite exercises full cross-slot Finding 2 + 12.
	poolReloaded, err := store.GetFleetPool(pool.ID)
	if err != nil {
		t.Fatalf("GetFleetPool: %v", err)
	}
	if held, _, err := store.UpdateFleetPoolAndRebindSlotIfLeaseHeld(ctx, 0, poolReloaded, nil, false, poolReloaded.UpdatedAt, nil, term0.OwnerID, term0.Generation); err != nil || !held {
		t.Fatalf("expected UpdateFleetPoolAndRebindSlotIfLeaseHeld(slot=0) on SQLite to succeed, got held=%v err=%v", held, err)
	}
}
