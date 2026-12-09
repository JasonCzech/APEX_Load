//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestPostgresPhase3GrantAcceptanceInlineShakeoutAndQuotaLifecycle(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_grant_quota")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	leaseName1, err := ExecutionLeaseNameForSlot(1)
	if err != nil {
		t.Fatalf("ExecutionLeaseNameForSlot(1): %v", err)
	}
	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "pg-p3-primary", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(leaseName1, "pg-p3-worker1", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}

	proj := &Project{
		ID:   "proj-p3-quota",
		Name: "Phase 3 Quota Project",
		Settings: ProjectSettings{
			MaxConcurrentTests: 1,
			MaxVUsers:          20,
			PoolQuotas: map[string]PoolProjectQuota{
				"pool-1": {MaxConcurrentTests: 1, MaxVUsers: 20},
			},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	run1 := &TestRecord{
		ID:          "p3-grant-run-1",
		RefKey:      "P3-1",
		ProjectID:   proj.ID,
		Name:        "Grant Run 1",
		Status:      "QUEUED",
		TotalVUsers: 10,
		StartTime:   now,
		Groups:      []any{map[string]any{"name": "g", "vusers": 10}},
	}
	run2 := &TestRecord{
		ID:          "p3-grant-run-2",
		RefKey:      "P3-2",
		ProjectID:   proj.ID,
		Name:        "Grant Run 2",
		Status:      "QUEUED",
		TotalVUsers: 10,
		StartTime:   now.Add(time.Second),
		Groups:      []any{map[string]any{"name": "g", "vusers": 10}},
	}
	if err := s.SaveTest(run1); err != nil {
		t.Fatalf("SaveTest(run1): %v", err)
	}
	if err := s.SaveTest(run2); err != nil {
		t.Fatalf("SaveTest(run2): %v", err)
	}

	// 1. Issue grant on slot 1 under Primary term0.
	winEnd := now.Add(5 * time.Minute)
	granted, qRes, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID:                   run1.ID,
		RefKey:                   run1.RefKey,
		ProjectID:                proj.ID,
		StartTime:                run1.StartTime,
		TargetSlot:               1,
		GrantOwnerID:             term1.OwnerID,
		GrantGeneration:          term1.Generation,
		GrantID:                  "grant-pg-1",
		ReservedVUsers:           10,
		PoolID:                   "pool-1",
		RecommendedGenerators:    []string{"gen-slot1-a"},
		WindowStartAt:            now,
		WindowEndAt:              &winEnd,
		GlobalMaxConcurrentTests: 4,
	})
	if err != nil || !granted || qRes == nil || qRes.State != "granted" {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(run1): granted=%v qRes=%+v err=%v", granted, qRes, err)
	}

	// Second concurrent grant violates MaxConcurrentTests=1 -> ErrTestQuotaExceeded.
	granted2, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID:          run2.ID,
		RefKey:          run2.RefKey,
		ProjectID:       proj.ID,
		StartTime:       run2.StartTime,
		TargetSlot:      1,
		GrantOwnerID:    term1.OwnerID,
		GrantGeneration: term1.Generation,
		GrantID:         "grant-pg-2",
		ReservedVUsers:  10,
		PoolID:          "pool-1",
		WindowStartAt:   now,
	})
	if !granted2 || !errors.Is(err, ErrTestQuotaExceeded) {
		t.Fatalf("expected ErrTestQuotaExceeded for run2, got granted=%v err=%v", granted2, err)
	}

	// 2. Worker slot 1 accepts grant into SHAKEOUT.
	loaded1, err := s.GetTest(run1.ID)
	if err != nil {
		t.Fatalf("GetTest(run1): %v", err)
	}
	if loaded1.PlacementState != "granted" || loaded1.ExecutionSlot != 0 || loaded1.GrantSlot != 1 {
		t.Fatalf("unexpected granted test state: %+v", loaded1)
	}
	loaded1.Status = "SHAKEOUT"
	if ok, err := s.SaveTestStartWithGrantAcceptance(loaded1, leaseName1, term1.OwnerID, TestStartGrantAcceptance{
		GrantID:            "grant-pg-1",
		ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
		t.Fatalf("SaveTestStartWithGrantAcceptance(SHAKEOUT): ok=%v err=%v", ok, err)
	}
	loaded1, _ = s.GetTest(run1.ID)
	if loaded1.PlacementState != "in_window" || loaded1.ExecutionSlot != 1 || loaded1.ExecutionGeneration != term1.Generation {
		t.Fatalf("unexpected SHAKEOUT test state after acceptance: %+v", loaded1)
	}
	qAfterAccept, err := s.GetTestQuotaReservation(ctx, run1.ID)
	if err != nil || qAfterAccept.State != "active" || qAfterAccept.ExecutionSlot != 1 {
		t.Fatalf("expected active quota reservation on slot 1, got %+v err=%v", qAfterAccept, err)
	}

	// 3. Inline shakeout -> INITIALIZING clears grant metadata while retaining 'in_window'.
	loaded1.Status = "INITIALIZING"
	startedAt := now.Add(time.Second)
	loaded1.StartedAt = &startedAt
	if ok, err := s.SaveTestStartInlineShakeoutLaunch(loaded1, leaseName1, term1.OwnerID, TestStartInlineShakeoutLaunch{
		GrantID:            "grant-pg-1",
		ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
		t.Fatalf("SaveTestStartInlineShakeoutLaunch: ok=%v err=%v", ok, err)
	}
	loaded1, _ = s.GetTest(run1.ID)
	if loaded1.GrantID != "" || loaded1.GrantSlot != 0 || loaded1.PlacementState != "in_window" {
		t.Fatalf("expected grant metadata cleared on INITIALIZING, got %+v", loaded1)
	}

	// 4. Resize quota up to 16 OK, 25 exceeds MaxVUsers=20, then release down with floor 13.
	newEnd := winEnd.Add(2 * time.Minute)
	if held, resized, err := s.ResizeTestQuotaReservationIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, run1.ID, 16, &newEnd); err != nil || !held || resized.ReservedVUsers != 16 {
		t.Fatalf("ResizeTestQuotaReservationIfLeaseHeld(16): held=%v resized=%+v err=%v", held, resized, err)
	}
	if held, _, err := s.ResizeTestQuotaReservationIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, run1.ID, 25, nil); !held || !errors.Is(err, ErrTestQuotaExceeded) {
		t.Fatalf("expected ErrTestQuotaExceeded for 25 vusers, got held=%v err=%v", held, err)
	}
	if held, released, err := s.ReleaseTestQuotaReservationFloorIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, run1.ID, 10, 13, &winEnd, true); err != nil || !held || released.ReservedVUsers != 13 || released.WindowEndAt == nil || !released.WindowEndAt.Equal(winEnd) {
		t.Fatalf("ReleaseTestQuotaReservationFloorIfLeaseHeld: held=%v released=%+v err=%v", held, released, err)
	}

	// 5. Enqueue initial archive job, finish run on slot 1, then complete archive to close window -> 'completed'.
	endAt := now.Add(10 * time.Second)
	job := &ArchiveFinalizationJob{
		TestID:    run1.ID,
		ProjectID: proj.ID,
		ArchiveRecord: RunArchiveRecord{
			TestID:       run1.ID,
			CreatedAt:    now,
			CompletedAt:  endAt,
			ArchivePath:  "/archive/run1.zip",
			ManifestPath: "/archive/run1.manifest.json",
		},
	}
	if err := s.SaveArchiveFinalizationJob(job); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob: %v", err)
	}
	if res, err := s.UpdateTestStatusIfActiveAndLeaseHeld(run1.ID, "COMPLETE", &endAt, "", leaseName1, term1.OwnerID); err != nil || res != TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeld: %v %v", res, err)
	}
	if _, err := s.GetTestQuotaReservation(ctx, run1.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected quota reservation deleted on COMPLETE, got err=%v", err)
	}
	loaded1, _ = s.GetTest(run1.ID)
	if loaded1.PlacementState != "in_window" {
		t.Fatalf("expected placement_state='in_window' while initial archive job pending, got %q", loaded1.PlacementState)
	}

	// Primary move/baseline must still be blocked while worker archive window is open.
	pinTime := time.Now().UTC()
	if _, _, err := s.SetTestComparisonBaselineIfLeaseHeld(run1.ID, &pinTime, ExecutionLeaseName, term0.OwnerID); err == nil {
		t.Fatal("expected baseline pin blocked while placement_state='in_window'")
	}

	// CompleteArchiveFinalization closes 'in_window' -> 'completed'.
	if ok, err := s.CompleteArchiveFinalization(run1.ID, job.IntentToken, "", &job.ArchiveRecord); err != nil || !ok {
		t.Fatalf("CompleteArchiveFinalization: %v %v", ok, err)
	}
	loaded1, _ = s.GetTest(run1.ID)
	if loaded1.PlacementState != "completed" {
		t.Fatalf("expected placement_state='completed', got %q", loaded1.PlacementState)
	}

	// Primary post-window operations succeed now.
	if held, _, err := s.SetTestComparisonBaselineIfLeaseHeld(run1.ID, &pinTime, ExecutionLeaseName, term0.OwnerID); err != nil || !held {
		t.Fatalf("SetTestComparisonBaselineIfLeaseHeld on completed failed: held=%v err=%v", held, err)
	}
	if held, err := s.MoveTestIfLeaseHeld(run1.ID, nil, ExecutionLeaseName, term0.OwnerID); err != nil || !held {
		t.Fatalf("MoveTestIfLeaseHeld on completed failed: held=%v err=%v", held, err)
	}

	// Worker lease can now be released cleanly (after cleanup of post-window refresh jobs, none exist).
	idleReleased, err := s.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, leaseName1, term1.OwnerID, term1.Generation)
	if err != nil || !idleReleased {
		t.Fatalf("ReleaseSchedulerLeaseTermIfTestsIdle after archive close: (%v, %v)", idleReleased, err)
	}
}

func TestPostgresPhase3PreChangeRefusalRotationAndTerminateExpiredLease(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_lease_refusal")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	leaseName1, _ := ExecutionLeaseNameForSlot(1)
	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-refuse", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(leaseName1, "worker-refuse-a", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}

	run := &TestRecord{
		ID:          "p3-refuse-run",
		RefKey:      "REF-1",
		ProjectID:   DefaultProjectID,
		Name:        "Refuse Run",
		Status:      "QUEUED",
		TotalVUsers: 5,
		StartTime:   now,
		Groups:      []any{},
	}
	if err := s.SaveTest(run); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}

	if granted, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID:          run.ID,
		TargetSlot:      1,
		GrantOwnerID:    term1.OwnerID,
		GrantGeneration: term1.Generation,
		GrantID:         "grant-refuse-1",
		ReservedVUsers:  5,
		WindowStartAt:   now,
	}); err != nil || !granted {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: %v %v", granted, err)
	}

	// Primary cannot void same-term grant without verified peer refusal.
	if held, voided, err := s.VoidTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, run.ID, "grant-refuse-1", false); !held || voided || !errors.Is(err, ErrTestGrantConflict) {
		t.Fatalf("expected ErrTestGrantConflict voiding live same-term grant without peer refusal, got held=%v voided=%v err=%v", held, voided, err)
	}

	// Worker rotates lease term -> atomically refuses its unaccepted grant before rotation!
	rotated, term1b, err := s.RotateSchedulerLeaseTerm(ctx, leaseName1, term1.OwnerID, term1.Generation, "worker-refuse-b", 2*time.Minute, nil)
	if err != nil || !rotated || term1b == nil {
		t.Fatalf("RotateSchedulerLeaseTerm: rotated=%v err=%v", rotated, err)
	}
	afterRotate, _ := s.GetTest(run.ID)
	if afterRotate.PlacementState != "unbound" || afterRotate.GrantID != "" {
		t.Fatalf("expected grant atomically refused on RotateSchedulerLeaseTerm, got %+v", afterRotate)
	}
	if _, err := s.GetTestQuotaReservation(ctx, run.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected quota reservation deleted on rotation refusal, got err=%v", err)
	}

	// Issue grant g2 to term1b, simulate worker crash (row expired), terminate exact term, then Primary voids cleanly.
	if granted, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID:          run.ID,
		TargetSlot:      1,
		GrantOwnerID:    term1b.OwnerID,
		GrantGeneration: term1b.Generation,
		GrantID:         "grant-refuse-2",
		ReservedVUsers:  5,
		WindowStartAt:   now,
	}); err != nil || !granted {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(g2): %v %v", granted, err)
	}
	expTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin expire tx: %v", err)
	}
	if _, err := expTx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - INTERVAL '5 seconds' WHERE name = ?`, leaseName1); err != nil {
		_ = expTx.Rollback()
		t.Fatalf("expire slot 1 lease: %v", err)
	}
	if err := expTx.Commit(); err != nil {
		t.Fatalf("commit expire tx: %v", err)
	}
	if termDone, err := s.TerminateExpiredSchedulerLeaseTerm(ctx, leaseName1, term1b.OwnerID, term1b.Generation, time.Second); err != nil || !termDone {
		t.Fatalf("TerminateExpiredSchedulerLeaseTerm: (%v, %v)", termDone, err)
	}
	if held, voided, err := s.VoidTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, run.ID, "grant-refuse-2", false); err != nil || !held || !voided {
		t.Fatalf("VoidTestStartGrantIfLeaseHeld after termination: held=%v voided=%v err=%v", held, voided, err)
	}
	afterVoid, _ := s.GetTest(run.ID)
	if afterVoid.PlacementState != "unbound" || afterVoid.GrantID != "" || afterVoid.ReservedVUsers != 0 {
		t.Fatalf("expected unbound clean test after void, got %+v", afterVoid)
	}
}

func TestPostgresPhase3RebindIdleFleetPoolSlotAndV110V111Guards(t *testing.T) {
	pg, dsn := newPostgresTestStore(t, "phase3_q3_rebind")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-q3", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}

	target := &ExecutionTarget{
		ID:        "target-q3",
		Name:      "Target Q3",
		Kind:      ExecutionTargetStatic,
		Region:    "eastus2",
		Static:    &StaticExecutionTargetSpec{Targets: []string{"gen-q3:9090"}},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.CreateExecutionTarget(target); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	pool := &FleetPool{
		ID:                "pool-q3",
		Name:              "Pool Q3",
		CloudProvider:     "static",
		ExecutionTargetID: target.ID,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := s.CreateFleetPoolWithMembers(pool, nil); err != nil {
		t.Fatalf("CreateFleetPoolWithMembers: %v", err)
	}

	// Q4: live tables on a referencing project block moving pool off slot 0.
	nonTermPoolRun := &TestRecord{
		ID:         "q4-run-1",
		ProjectID:  DefaultProjectID,
		Name:       "Q4 Guard Run",
		Status:     "QUEUED",
		StartTime:  now,
		Groups:     []any{},
		Assignment: map[string]any{"mode": "fleet_pool", "pool_id": pool.ID},
	}
	if err := s.SaveTest(nonTermPoolRun); err != nil {
		t.Fatalf("SaveTest(q4-run-1): %v", err)
	}
	if held, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, pool.ID, 1, func(string) (bool, error) { return true, nil }, term0.OwnerID, term0.Generation); !held || !errors.Is(err, ErrFleetPoolRebindLiveTablesRequirePrimary) {
		t.Fatalf("expected Q4 ErrFleetPoolRebindLiveTablesRequirePrimary, got held=%v err=%v", held, err)
	}

	// Rebind pool from slot 0 -> slot 1 when project has no live tables.
	if held, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, pool.ID, 1, func(string) (bool, error) { return false, nil }, term0.OwnerID, term0.Generation); err != nil || !held {
		t.Fatalf("RebindIdleFleetPoolSlotIfLeaseHeld(0->1): held=%v err=%v", held, err)
	}
	gotPool, err := s.GetFleetPool(pool.ID)
	if err != nil || gotPool.ExecutionSlot != 1 {
		t.Fatalf("expected pool bound to slot 1, got %+v err=%v", gotPool, err)
	}
	gotTarget, err := s.GetExecutionTarget(target.ID)
	if err != nil || gotTarget.ExecutionSlot != 1 {
		t.Fatalf("expected exclusive target bound to slot 1, got %+v err=%v", gotTarget, err)
	}
	leaseName1, _ := ExecutionLeaseNameForSlot(1)
	slot1Lease, err := s.GetSchedulerLease(leaseName1)
	if err != nil || slot1Lease.Generation < 1 || slot1Lease.OwnerID != "" {
		t.Fatalf("expected bumped generation & cleared owner on slot 1 lease, got %+v err=%v", slot1Lease, err)
	}

	// Non-slot-aware session must be blocked from acquiring Primary while a worker-slot fleet pool exists (v110 guard).
	if err := s.ReleaseSchedulerLease(ExecutionLeaseName, term0.OwnerID); err != nil {
		t.Fatalf("release primary lease: %v", err)
	}
	rawDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open raw pgx: %v", err)
	}
	defer rawDB.Close()
	if _, err := rawDB.ExecContext(ctx, `UPDATE scheduler_leases SET owner_id = 'legacy', acquired_at = clock_timestamp(), expires_at = clock_timestamp() + INTERVAL '1 minute' WHERE name = $1`, ExecutionLeaseName); err == nil {
		t.Fatal("expected v110 trigger to block non-slot-aware Primary takeover while fleet_pools.execution_slot > 0 exists")
	}

	// Re-acquire Primary cleanly with slot-aware store, then rebind pool back 1 -> 0.
	acq0b, term0b, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-q3-2", time.Now().UTC(), 2*time.Minute)
	if err != nil || !acq0b {
		t.Fatalf("re-acquire slot 0: %v %v", acq0b, err)
	}
	if held, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, pool.ID, 0, nil, term0b.OwnerID, term0b.Generation); err != nil || !held {
		t.Fatalf("RebindIdleFleetPoolSlotIfLeaseHeld(1->0): held=%v err=%v", held, err)
	}
	gotPool, _ = s.GetFleetPool(pool.ID)
	gotTarget, _ = s.GetExecutionTarget(target.ID)
	if gotPool.ExecutionSlot != 0 || gotTarget.ExecutionSlot != 0 {
		t.Fatalf("expected pool & target back on slot 0, got pool=%d target=%d", gotPool.ExecutionSlot, gotTarget.ExecutionSlot)
	}
}

func TestPostgresPhase3RequeueShakeoutRevertAndArchiveFailureExhaustion(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_requeue_exhaust")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	leaseName1, _ := ExecutionLeaseNameForSlot(1)
	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "p3-rev-p", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(leaseName1, "p3-rev-w", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}

	// Case A: Shakeout -> QUEUED revert transitions 'in_window' -> 'bound_idle' and clears grant/quota.
	runA := &TestRecord{
		ID:          "p3-shake-revert",
		RefKey:      "REV-A",
		ProjectID:   DefaultProjectID,
		Name:        "Shakeout Revert",
		Status:      "QUEUED",
		TotalVUsers: 8,
		StartTime:   now,
		Groups:      []any{},
	}
	if err := s.SaveTest(runA); err != nil {
		t.Fatalf("SaveTest(runA): %v", err)
	}
	if ok, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID: runA.ID, TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation,
		GrantID: "grant-rev-a", ReservedVUsers: 8, WindowStartAt: now,
	}); err != nil || !ok {
		t.Fatalf("issue grant A: %v %v", ok, err)
	}
	loadedA, _ := s.GetTest(runA.ID)
	loadedA.Status = "SHAKEOUT"
	if ok, err := s.SaveTestStartWithGrantAcceptance(loadedA, leaseName1, term1.OwnerID, TestStartGrantAcceptance{
		GrantID: "grant-rev-a", ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
		t.Fatalf("accept grant A: %v %v", ok, err)
	}
	resA, err := s.TransitionTestFromShakeout(TestShakeoutTransition{
		ID: runA.ID, RefKey: runA.RefKey, ProjectID: DefaultProjectID, StartTime: now,
		Status: "QUEUED", ExecutionLeaseName: leaseName1, ExecutionLeaseOwnerID: term1.OwnerID, ExecutionLeaseGeneration: term1.Generation,
	})
	if err != nil || resA != TestStatusTransitionUpdated {
		t.Fatalf("TransitionTestFromShakeout: (%v, %v)", resA, err)
	}
	loadedA, _ = s.GetTest(runA.ID)
	if loadedA.PlacementState != "bound_idle" || loadedA.ExecutionSlot != 1 || loadedA.IntendedSlot != 1 ||
		loadedA.GrantSlot != 0 || loadedA.GrantOwnerID != "" || loadedA.GrantGeneration != 0 ||
		loadedA.GrantID != "" || loadedA.ReservedVUsers != 0 {
		t.Fatalf("expected bound_idle clean runA after shakeout revert, got %+v", loadedA)
	}
	if _, err := s.GetTestQuotaReservation(ctx, runA.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected quota deleted after shakeout revert, got %v", err)
	}
	resARepeat, err := s.TransitionTestFromShakeout(TestShakeoutTransition{
		ID: runA.ID, RefKey: runA.RefKey, ProjectID: DefaultProjectID, StartTime: now,
		Status: "QUEUED", ExecutionLeaseName: leaseName1, ExecutionLeaseOwnerID: term1.OwnerID, ExecutionLeaseGeneration: term1.Generation,
	})
	if err != nil || resARepeat != TestStatusTransitionUnchanged {
		t.Fatalf("idempotent !releaseSlot TransitionTestFromShakeout: (%v, %v), want unchanged", resARepeat, err)
	}

	// Case A2: Shakeout -> PENDING with ReleaseSlotPlacement transitions back to unbound/slot 0 and stays idempotent on repeat.
	runRel := &TestRecord{
		ID:          "p3-shake-release",
		RefKey:      "REV-A2",
		ProjectID:   DefaultProjectID,
		Name:        "Shakeout Slot Release",
		Status:      "QUEUED",
		TotalVUsers: 4,
		StartTime:   now.Add(500 * time.Millisecond),
		Groups:      []any{},
	}
	if err := s.SaveTest(runRel); err != nil {
		t.Fatalf("SaveTest(runRel): %v", err)
	}
	if ok, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID: runRel.ID, TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation,
		GrantID: "grant-rev-a2", ReservedVUsers: 4, WindowStartAt: now,
	}); err != nil || !ok {
		t.Fatalf("issue grant A2: %v %v", ok, err)
	}
	loadedRel, _ := s.GetTest(runRel.ID)
	loadedRel.Status = "SHAKEOUT"
	if ok, err := s.SaveTestStartWithGrantAcceptance(loadedRel, leaseName1, term1.OwnerID, TestStartGrantAcceptance{
		GrantID: "grant-rev-a2", ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
		t.Fatalf("accept grant A2: %v %v", ok, err)
	}
	pendingRelAt := now.Add(time.Second)
	resRel, err := s.TransitionTestFromShakeout(TestShakeoutTransition{
		ID: runRel.ID, RefKey: runRel.RefKey, ProjectID: DefaultProjectID, StartTime: runRel.StartTime,
		Status: "PENDING", PendingSince: &pendingRelAt,
		ExecutionLeaseName: leaseName1, ExecutionLeaseOwnerID: term1.OwnerID, ExecutionLeaseGeneration: term1.Generation,
		ReleaseSlotPlacement: true,
	})
	if err != nil || resRel != TestStatusTransitionUpdated {
		t.Fatalf("TransitionTestFromShakeout(ReleaseSlotPlacement): (%v, %v)", resRel, err)
	}
	loadedRel, _ = s.GetTest(runRel.ID)
	if loadedRel.ExecutionSlot != 0 || loadedRel.ExecutionGeneration != 0 || loadedRel.IntendedSlot != 0 ||
		loadedRel.PlacementState != "unbound" || loadedRel.Status != "PENDING" ||
		loadedRel.GrantSlot != 0 || loadedRel.GrantOwnerID != "" || loadedRel.GrantGeneration != 0 ||
		loadedRel.GrantID != "" || loadedRel.ReservedVUsers != 0 {
		t.Fatalf("expected unbound slot 0 clean PENDING after ReleaseSlotPlacement, got %+v", loadedRel)
	}
	if _, err := s.GetTestQuotaReservation(ctx, runRel.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected quota deleted after ReleaseSlotPlacement, got %v", err)
	}
	resRelRepeat, err := s.TransitionTestFromShakeout(TestShakeoutTransition{
		ID: runRel.ID, RefKey: runRel.RefKey, ProjectID: DefaultProjectID, StartTime: runRel.StartTime,
		Status: "PENDING", PendingSince: &pendingRelAt,
		ExecutionLeaseName: leaseName1, ExecutionLeaseOwnerID: term1.OwnerID, ExecutionLeaseGeneration: term1.Generation,
		ReleaseSlotPlacement: true,
	})
	if err != nil || resRelRepeat != TestStatusTransitionUnchanged {
		t.Fatalf("idempotent TransitionTestFromShakeout(ReleaseSlotPlacement): (%v, %v), want unchanged", resRelRepeat, err)
	}
	if ok, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID: runRel.ID, TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation,
		GrantID: "grant-rev-a2-regrant", ReservedVUsers: 4, WindowStartAt: now.Add(2 * time.Second),
	}); err != nil || !ok {
		t.Fatalf("re-grant runRel after ReleaseSlotPlacement: %v %v", ok, err)
	}
	resRelStaleAfterGrant, err := s.TransitionTestFromShakeout(TestShakeoutTransition{
		ID: runRel.ID, RefKey: runRel.RefKey, ProjectID: DefaultProjectID, StartTime: runRel.StartTime,
		Status: "PENDING", PendingSince: &pendingRelAt,
		ExecutionLeaseName: leaseName1, ExecutionLeaseOwnerID: term1.OwnerID, ExecutionLeaseGeneration: term1.Generation,
		ReleaseSlotPlacement: true,
	})
	if err != nil || resRelStaleAfterGrant != TestStatusTransitionFenced {
		t.Fatalf("stale worker retry after re-grant: (%v, %v), want fenced", resRelStaleAfterGrant, err)
	}
	resSlot0GrantedRetry, err := s.TransitionTestFromShakeout(TestShakeoutTransition{
		ID: runRel.ID, RefKey: runRel.RefKey, ProjectID: DefaultProjectID, StartTime: runRel.StartTime,
		Status: "PENDING", PendingSince: &pendingRelAt,
		ExecutionLeaseName: ExecutionLeaseName, ExecutionLeaseOwnerID: term0.OwnerID, ExecutionLeaseGeneration: term0.Generation,
	})
	if err != nil || resSlot0GrantedRetry != TestStatusTransitionFenced {
		t.Fatalf("stale slot-0 !releaseSlot retry while granted: (%v, %v), want fenced", resSlot0GrantedRetry, err)
	}

	// Case B: INITIALIZING -> PENDING requeueBeforePodWork reverts capacity_reservations + 'bound_idle' + deletes quota.
	runB := &TestRecord{
		ID:          "p3-init-requeue",
		RefKey:      "REV-B",
		ProjectID:   DefaultProjectID,
		Name:        "Init Requeue",
		Status:      "QUEUED",
		TotalVUsers: 12,
		StartTime:   now.Add(time.Second),
		Groups:      []any{},
	}
	if err := s.SaveTest(runB); err != nil {
		t.Fatalf("SaveTest(runB): %v", err)
	}
	if ok, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID: runB.ID, TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation,
		GrantID: "grant-rev-b", ReservedVUsers: 12, WindowStartAt: now,
	}); err != nil || !ok {
		t.Fatalf("issue grant B: %v %v", ok, err)
	}
	loadedB, _ := s.GetTest(runB.ID)
	loadedB.Status = "INITIALIZING"
	if ok, err := s.SaveTestStartWithGrantAcceptance(loadedB, leaseName1, term1.OwnerID, TestStartGrantAcceptance{
		GrantID: "grant-rev-b", ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
		t.Fatalf("accept grant B: %v %v", ok, err)
	}
	pendingAt := now.Add(2 * time.Second)
	resB, err := s.TransitionTestToPending(TestPendingTransition{
		ID: runB.ID, RefKey: runB.RefKey, ProjectID: DefaultProjectID, StartTime: runB.StartTime,
		ExpectedStatus: "INITIALIZING", PendingSince: pendingAt,
		ExecutionLeaseName: leaseName1, ExecutionLeaseOwnerID: term1.OwnerID, ExecutionLeaseGeneration: term1.Generation,
	})
	if err != nil || resB != TestStatusTransitionUpdated {
		t.Fatalf("TransitionTestToPending(INITIALIZING->PENDING): (%v, %v)", resB, err)
	}
	loadedB, _ = s.GetTest(runB.ID)
	if loadedB.PlacementState != "bound_idle" || loadedB.Status != "PENDING" || loadedB.ReservedVUsers != 0 {
		t.Fatalf("expected PENDING bound_idle zero quota after requeue, got %+v", loadedB)
	}

	// Case C: SaveRunArchiveFailure closes 'in_window' -> 'completed' when no archive job or collection intent remains.
	if ok, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID: runB.ID, TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation,
		GrantID: "grant-rev-c", ReservedVUsers: 12, WindowStartAt: now,
	}); err != nil || !ok {
		t.Fatalf("issue grant C: %v %v", ok, err)
	}
	loadedB, _ = s.GetTest(runB.ID)
	loadedB.Status = "INITIALIZING"
	startedB := now.Add(3 * time.Second)
	loadedB.StartedAt = &startedB
	if ok, err := s.SaveTestStartWithGrantAcceptance(loadedB, leaseName1, term1.OwnerID, TestStartGrantAcceptance{
		GrantID: "grant-rev-c", ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
		t.Fatalf("accept grant C: %v %v", ok, err)
	}
	// Pre-create initial job, transition to FAILED -> stays in_window -> DeleteArchiveFinalizationJobIfLeaseHeld closes window -> SaveRunArchiveFailure leaves completed.
	endC := now.Add(10 * time.Second)
	jobC := &ArchiveFinalizationJob{
		TestID:    runB.ID,
		ProjectID: DefaultProjectID,
		ArchiveRecord: RunArchiveRecord{
			TestID: runB.ID, CreatedAt: runB.StartTime, CompletedAt: endC,
			ArchivePath: "/tmp/c.zip", ManifestPath: "/tmp/c.json",
		},
	}
	if err := s.SaveArchiveFinalizationJob(jobC); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob(C): %v", err)
	}
	if res, err := s.UpdateTestStatusIfActiveAndLeaseHeld(runB.ID, "FAILED", &endC, "boom", leaseName1, term1.OwnerID); err != nil || res != TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeld(FAILED): %v %v", res, err)
	}
	if held, deleted, err := s.DeleteArchiveFinalizationJobIfLeaseHeld(runB.ID, jobC.IntentToken, leaseName1, term1.OwnerID); err != nil || !held || !deleted {
		t.Fatalf("DeleteArchiveFinalizationJobIfLeaseHeld: held=%v deleted=%v err=%v", held, deleted, err)
	}
	loadedB, _ = s.GetTest(runB.ID)
	if loadedB.PlacementState != "completed" {
		t.Fatalf("expected placement_state='completed' after initial job cancel, got %q", loadedB.PlacementState)
	}
	// Primary can now delete the terminal completed worker run cleanly.
	delRes, err := s.DeleteTestIfLeaseHeld(runB.ID, ExecutionLeaseName, term0.OwnerID)
	if err != nil || delRes != LeaseFencedDeleteDeleted {
		t.Fatalf("DeleteTestIfLeaseHeld(completed): %v %v", delRes, err)
	}
}

func TestPostgresPhase3TerminateExpiredLease55P03EvictionRetry(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_55p03_evict")
	s := pg.SQLiteStore
	ctx := context.Background()
	leaseName1, _ := ExecutionLeaseNameForSlot(1)

	acq0, _, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "p3-evict-primary", time.Now().UTC(), 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	acq, term, err := s.TryAcquireSchedulerLeaseTerm(leaseName1, "hung-worker-owner", time.Now().UTC(), 1*time.Second)
	if err != nil || !acq {
		t.Fatalf("acquire slot 1: %v %v", acq, err)
	}
	// Open a fenced transaction holding FOR UPDATE on controller-execution-slot-1 until after deadline.
	unregister := s.RegisterSchedulerLeaseLocalDeadline(localDeadlineFor(leaseName1, term.OwnerID, time.Now().Add(150*time.Millisecond)))
	defer unregister()
	hungTx, err := s.beginExecutionLeaseTermTransactionContext(ctx, leaseName1, term.OwnerID, term.Generation)
	if err != nil || hungTx == nil {
		t.Fatalf("begin hungTx: %v", err)
	}
	defer hungTx.Rollback()

	// Wait past the 150ms local deadline AND 1s lease expiry while hungTx still holds FOR UPDATE,
	// forcing TerminateExpiredSchedulerLeaseTerm to hit 55P03, evict outside TX, and retry cleanly.
	time.Sleep(1200 * time.Millisecond)
	terminated, err := s.TerminateExpiredSchedulerLeaseTerm(ctx, leaseName1, term.OwnerID, term.Generation, 0)
	if err != nil || !terminated {
		t.Fatalf("TerminateExpiredSchedulerLeaseTerm with 55P03 eviction: terminated=%v err=%v", terminated, err)
	}
}

func TestPostgresPhase3Round1Slot0StartVsGrantQuotaRaceAndMetadata(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_r1_quota_meta")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	leaseName1, _ := ExecutionLeaseNameForSlot(1)
	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "p3-r1-p", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(leaseName1, "p3-r1-w", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}

	proj, err := s.GetProject(DefaultProjectID)
	if err != nil || proj == nil {
		t.Fatalf("GetProject: %v", err)
	}
	proj.Settings.MaxConcurrentTests = 1
	if err := s.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	runGrant := &TestRecord{
		ID: "pg-r1-grant", RefKey: "PGR1-1", ProjectID: DefaultProjectID, Name: "PG R1 Grant",
		Status: "QUEUED", TotalVUsers: 5, StartTime: now, Groups: []any{},
	}
	runLocal := &TestRecord{
		ID: "pg-r1-local", RefKey: "PGR1-2", ProjectID: DefaultProjectID, Name: "PG R1 Local",
		Status: "QUEUED", TotalVUsers: 5, StartTime: now.Add(time.Second), Groups: []any{},
	}
	if err := s.SaveTest(runGrant); err != nil {
		t.Fatalf("SaveTest(runGrant): %v", err)
	}
	if err := s.SaveTest(runLocal); err != nil {
		t.Fatalf("SaveTest(runLocal): %v", err)
	}

	// Grant stamps PersistStartMetadata atomically AND claims project concurrency=1 in test_quota_reservations.
	held, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID: runGrant.ID, RefKey: runGrant.RefKey, ProjectID: DefaultProjectID, StartTime: now,
		TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation,
		GrantID: "pg-grant-meta-1", ReservedVUsers: 5, WindowStartAt: now,
		PersistStartMetadata: true,
		StartAuthorization:   map[string]any{"grant_start_options": map[string]any{"grant_id": "pg-grant-meta-1", "skip_launch_window_preflight": true}},
		StartedBySubject:     "alice@example.com",
		StartedByDisplayName: "Alice",
	})
	if err != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
	}
	gotGrant, err := s.GetTest(runGrant.ID)
	if err != nil || gotGrant.StartedBySubject != "alice@example.com" || gotGrant.StartedByDisplayName != "Alice" || gotGrant.StartAuthorization == nil {
		t.Fatalf("expected PersistStartMetadata stamped on PG row, got %+v err=%v", gotGrant, err)
	}

	// Concurrent Slot-0 start in Postgres must fail with ErrTestQuotaExceeded!
	localStart := *runLocal
	localStart.Status = "INITIALIZING"
	localStart.ExecutionGeneration = term0.Generation
	localStart.EnforceQuotaOnStart = true
	localStart.GlobalMaxConcurrentTests = 10
	if saved, err := s.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(&localStart, ExecutionLeaseName, term0.OwnerID, DefaultDeploymentLeaseName, "", ""); !errors.Is(err, ErrTestQuotaExceeded) || saved {
		t.Fatalf("expected PG ErrTestQuotaExceeded for Slot-0 start while grant active, got saved=%v err=%v", saved, err)
	}

	// Finding 3 (PG): UpdateExecutionTargetIfUnchanged persists execution_slot 0 -> 2 and enforces reference guard.
	et := &ExecutionTarget{
		ID: "pg-et-r1-slot", Name: "PG ET R1 Slot", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0,
		Static:        &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9191"}},
	}
	if err := s.CreateExecutionTarget(et); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	et.ExecutionSlot = 2
	if updated, err := s.UpdateExecutionTargetIfUnchanged(et, et.UpdatedAt); err != nil || !updated {
		t.Fatalf("UpdateExecutionTargetIfUnchanged(0->2): updated=%v err=%v", updated, err)
	}
	loadedET, err := s.GetExecutionTarget(et.ID)
	if err != nil || loadedET.ExecutionSlot != 2 {
		t.Fatalf("expected persisted PG ExecutionSlot=2, got %+v err=%v", loadedET, err)
	}

	// Finding 4 (PG): UpdateFleetPoolAndRebindSlotIfLeaseHeld atomic stale check + shared target rejection.
	if err := s.ReleaseSchedulerLease(leaseName1, term1.OwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease(slot1): %v", err)
	}
	sharedET := &ExecutionTarget{
		ID: "pg-et-shared-r1", Name: "PG ET Shared R1", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0,
		Static:        &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9292"}},
	}
	if err := s.CreateExecutionTarget(sharedET); err != nil {
		t.Fatalf("CreateExecutionTarget(shared): %v", err)
	}
	poolA := &FleetPool{ID: "pg-pool-r1-a", Name: "PG Pool R1 A", CloudProvider: "static", Status: "active", ExecutionTargetID: sharedET.ID}
	poolB := &FleetPool{ID: "pg-pool-r1-b", Name: "PG Pool R1 B", CloudProvider: "static", Status: "active", ExecutionTargetID: sharedET.ID}
	if err := s.SaveFleetPool(poolA); err != nil {
		t.Fatalf("SaveFleetPool(A): %v", err)
	}
	if err := s.SaveFleetPool(poolB); err != nil {
		t.Fatalf("SaveFleetPool(B): %v", err)
	}
	held, okUpd, err := s.UpdateFleetPoolAndRebindSlotIfLeaseHeld(ctx, 1, poolA, nil, false, poolA.UpdatedAt.Add(-time.Minute), nil, term0.OwnerID, term0.Generation)
	if err != nil || !held || okUpd {
		t.Fatalf("expected PG stale expectedUpdatedAt -> (true, false, nil), got (%v, %v, %v)", held, okUpd, err)
	}
	if _, _, err := s.UpdateFleetPoolAndRebindSlotIfLeaseHeld(ctx, 1, poolA, nil, false, poolA.UpdatedAt, nil, term0.OwnerID, term0.Generation); !errors.Is(err, ErrFleetPoolRebindPoolBusy) {
		t.Fatalf("expected ErrFleetPoolRebindPoolBusy on shared execution target in PG, got %v", err)
	}
}

func TestPostgresPhase3Round2ConcurrencySlotGuardAndGenerations(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_r2_pg")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "p3-r2-p", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	// Advance slot-0 generation to >= 15 before starting worker rebind tests.
	for i := 0; i < 14; i++ {
		nextOwner := fmt.Sprintf("p3-r2-p-%d", i+1)
		rotated, nextLease, rErr := s.RotateSchedulerLeaseTerm(ctx, ExecutionLeaseName, term0.OwnerID, term0.Generation, nextOwner, 2*time.Minute, nil)
		if rErr != nil || !rotated {
			t.Fatalf("RotateSchedulerLeaseTerm(%d): rotated=%v err=%v", i, rotated, rErr)
		}
		term0 = nextLease
	}

	// Finding 1: 6 concurrent Slot-0 SaveTestWithStartLease(EnforceQuotaOnStart=true) in the same project must NOT hit 40P01 deadlock.
	proj, err := s.GetProject(DefaultProjectID)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	proj.Settings.MaxConcurrentTests = 10
	proj.Settings.MaxVUsers = 100
	if err := s.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	const n = 6
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("pg-r2-conc-%d", i)
		if err := s.SaveTest(&TestRecord{
			ID: id, RefKey: fmt.Sprintf("PGR2-%d", i), ProjectID: DefaultProjectID,
			Name: id, Status: "QUEUED", TotalVUsers: 2, StartTime: now, Groups: []any{},
		}); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	startBarrier := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("pg-r2-conc-%d", idx)
			<-startBarrier
			saved, sErr := s.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(&TestRecord{
				ID: id, RefKey: fmt.Sprintf("PGR2-%d", idx), ProjectID: DefaultProjectID,
				Name: id, Status: "INITIALIZING", TotalVUsers: 2, StartTime: now, Groups: []any{},
				ExecutionGeneration: term0.Generation, EnforceQuotaOnStart: true, GlobalMaxConcurrentTests: 10,
			}, ExecutionLeaseName, term0.OwnerID, DefaultDeploymentLeaseName, "", "")
			if sErr != nil {
				errs <- fmt.Errorf("%s: %w", id, sErr)
			} else if !saved {
				errs <- fmt.Errorf("%s: saved=false", id)
			}
		}(i)
	}
	close(startBarrier)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("Finding 1 concurrent PG start failed: %v", e)
	}
	// Mark concurrent slot-0 unpooled runs COMPLETE (with placement_state='completed') before rebinding slot-0 pools/targets (SO-41).
	for i := 0; i < n; i++ {
		if _, updErr := s.db.Exec(`UPDATE tests SET status = 'COMPLETE', placement_state = 'completed', end_time = ? WHERE id = ?`, now, fmt.Sprintf("pg-r2-conc-%d", i)); updErr != nil {
			t.Fatalf("complete pg-r2-conc-%d: %v", i, updErr)
		}
	}

	// Finding 5: Pool rebind slot 0 (gen>=15) -> slot 1 -> slot 2, plus ExecutionTarget slot 0 -> slot 3 keep generation strictly monotonic across slot 0 and worker slots.
	et := &ExecutionTarget{
		ID: "pg-r2-et", Name: "PG R2 ET", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0, Static: &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9601"}},
	}
	if err := s.CreateExecutionTarget(et); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	pool := &FleetPool{ID: "pg-r2-pool", Name: "PG R2 Pool", CloudProvider: "static", Status: "active", ExecutionTargetID: et.ID, ExecutionSlot: 0}
	if err := s.CreateFleetPoolWithMembers(pool, nil); err != nil {
		t.Fatalf("CreateFleetPoolWithMembers: %v", err)
	}
	if held, rErr := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, pool.ID, 1, nil, term0.OwnerID, term0.Generation); rErr != nil || !held {
		t.Fatalf("RebindIdleFleetPoolSlotIfLeaseHeld(0->1): held=%v err=%v", held, rErr)
	}
	ln1, _ := ExecutionLeaseNameForSlot(1)
	l1, _, _ := s.SchedulerLeaseStateContext(ctx, ln1)
	if l1.Generation <= term0.Generation {
		t.Fatalf("Finding 5: slot 1 generation=%d must exceed slot 0 gen=%d", l1.Generation, term0.Generation)
	}
	if held, rErr := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, pool.ID, 2, nil, term0.OwnerID, term0.Generation); rErr != nil || !held {
		t.Fatalf("RebindIdleFleetPoolSlotIfLeaseHeld(1->2): held=%v err=%v", held, rErr)
	}
	ln2, _ := ExecutionLeaseNameForSlot(2)
	l2, _, _ := s.SchedulerLeaseStateContext(ctx, ln2)
	if l2.Generation <= l1.Generation {
		t.Fatalf("Finding 5: slot 2 generation=%d must exceed slot 1 gen=%d", l2.Generation, l1.Generation)
	}
	etAlone := &ExecutionTarget{
		ID: "pg-r2-et-alone", Name: "PG R2 ET Alone", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0, Static: &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9602"}},
	}
	if err := s.CreateExecutionTarget(etAlone); err != nil {
		t.Fatalf("CreateExecutionTarget(alone): %v", err)
	}
	etAlone.ExecutionSlot = 3
	if okUpd, uErr := s.UpdateExecutionTargetIfUnchanged(etAlone, etAlone.UpdatedAt); uErr != nil || !okUpd {
		t.Fatalf("UpdateExecutionTargetIfUnchanged(0->3): ok=%v err=%v", okUpd, uErr)
	}
	ln3, _ := ExecutionLeaseNameForSlot(3)
	l3, _, _ := s.SchedulerLeaseStateContext(ctx, ln3)
	if l3.Generation <= l2.Generation {
		t.Fatalf("Finding 5: slot 3 generation=%d must exceed slot 2 gen=%d", l3.Generation, l2.Generation)
	}

	// Finding 7: Slot-0 SaveTestWithStartLease cannot steal a test bound_idle or in_window on worker slot 1.
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(ln1, "p3-r2-w1", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}
	boundWorkerRun := &TestRecord{
		ID: "pg-r2-worker-inwin", RefKey: "PGR2-W1", ProjectID: DefaultProjectID,
		Name: "Worker InWindow", Status: "QUEUED", TotalVUsers: 1, StartTime: now, Groups: []any{},
	}
	if err := s.SaveTest(boundWorkerRun); err != nil {
		t.Fatalf("SaveTest(worker): %v", err)
	}
	if held, _, gErr := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID: boundWorkerRun.ID, RefKey: boundWorkerRun.RefKey, ProjectID: DefaultProjectID, StartTime: now,
		TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation, GrantID: "g-r2-f7", ReservedVUsers: 1, WindowStartAt: now,
	}); gErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
	}
	workerStart := *boundWorkerRun
	workerStart.Status = "INITIALIZING"
	workerStart.ExecutionGeneration = term1.Generation
	if saved, sErr := s.SaveTestStartWithGrantAcceptance(&workerStart, ln1, term1.OwnerID, TestStartGrantAcceptance{
		GrantID: "g-r2-f7", ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); sErr != nil || !saved {
		t.Fatalf("SaveTestStartWithGrantAcceptance: saved=%v err=%v", saved, sErr)
	}
	stealStart := *boundWorkerRun
	stealStart.Status = "INITIALIZING"
	stealStart.ExecutionGeneration = term0.Generation
	if saved, sErr := s.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(&stealStart, ExecutionLeaseName, term0.OwnerID, DefaultDeploymentLeaseName, "", ""); sErr != nil || saved {
		t.Fatalf("Finding 7: expected slot-0 start on worker in_window run to be fenced (saved=false, err=nil), got saved=%v err=%v", saved, sErr)
	}
	gotW, _ := s.GetTest(boundWorkerRun.ID)
	if gotW.ExecutionSlot != 1 || gotW.PlacementState != "in_window" {
		t.Fatalf("Finding 7: expected execution_slot=1/in_window preserved, got slot=%d state=%q", gotW.ExecutionSlot, gotW.PlacementState)
	}

	// Finding 12: CreateFleetPoolWithMembers rejects pool referencing ExecutionTarget from a different slot,
	// and Finding 2: RebindIdleFleetPoolSlotIfLeaseHeld detects project_live_tables inside tx cleanly.
	if err := s.CreateFleetPoolWithMembers(&FleetPool{
		ID: "pg-r2-pool-mismatch", Name: "PG R2 Mismatch", CloudProvider: "static", Status: "active",
		ExecutionSlot: 0, ExecutionTargetID: etAlone.ID, // etAlone is on slot 3!
	}, nil); !errors.Is(err, ErrFleetPoolRebindPoolBusy) {
		t.Fatalf("Finding 12: expected ErrFleetPoolRebindPoolBusy on mismatched CreateFleetPoolWithMembers, got %v", err)
	}
	etLive := &ExecutionTarget{
		ID: "pg-r2-et-live", Name: "PG R2 ET Live", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0, Static: &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9603"}},
	}
	if err := s.CreateExecutionTarget(etLive); err != nil {
		t.Fatalf("CreateExecutionTarget(etLive): %v", err)
	}
	poolLive := &FleetPool{
		ID: "pg-r2-pool-live", Name: "PG R2 Pool Live", CloudProvider: "static", Status: "active",
		ExecutionSlot: 0, ExecutionTargetID: etLive.ID,
	}
	if err := s.CreateFleetPoolWithMembers(poolLive, nil); err != nil {
		t.Fatalf("CreateFleetPoolWithMembers(poolLive): %v", err)
	}
	if _, err := s.CreateProjectLiveTable(ctx, ProjectLiveTableCreate{
		Definition: ProjectLiveTableDefinition{
			ID: "pg-r2-live-tbl", ProjectID: DefaultProjectID, Name: "PG R2 Live Table",
			CurrentInstanceID: "pg-r2-live-inst", RetentionDays: 7,
			Config: ProjectLiveTableConfig{Profile: "native_queue", Columns: []string{"id"}, MaxReceipts: 50},
		},
		Instance: ProjectLiveTableInstance{
			ID: "pg-r2-live-inst", TableID: "pg-r2-live-tbl", ProjectID: DefaultProjectID,
			SeedDigest: "digest", SeedMetadata: `{"v":1}`,
		},
		Checkpoint: []byte(`{"rows":[]}`),
	}, LiveTableExecutionTerm{LeaseName: ExecutionLeaseName, OwnerID: term0.OwnerID, Generation: term0.Generation}); err != nil {
		t.Fatalf("CreateProjectLiveTable: %v", err)
	}
	if err := s.SaveTest(&TestRecord{
		ID: "pg-r2-queued-live", RefKey: "PGR2-LIVE", ProjectID: DefaultProjectID, Name: "Queued Live",
		Status: "QUEUED", StartTime: now, Groups: []any{}, Assignment: map[string]any{"pool_id": poolLive.ID},
	}); err != nil {
		t.Fatalf("SaveTest(queuedLive): %v", err)
	}
	if _, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolLive.ID, 4, nil, term0.OwnerID, term0.Generation); !errors.Is(err, ErrFleetPoolRebindLiveTablesRequirePrimary) {
		t.Fatalf("Finding 2(PG): expected ErrFleetPoolRebindLiveTablesRequirePrimary from inside tx, got %v", err)
	}
}

func TestPostgresPhase3Round3ConcurrencyAndLifecycleFixes(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_r3_fixes")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "pg-r3-primary", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	// Raise slot 0 generation to 7 so we verify cluster-wide MAX(generation) fast-forward on direct Create*.
	for i := 0; i < 6; i++ {
		if err := s.ReleaseSchedulerLease(ExecutionLeaseName, term0.OwnerID); err != nil {
			t.Fatalf("release slot 0(%d): %v", i, err)
		}
		acq0, term0, err = s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, fmt.Sprintf("pg-r3-primary-%d", i), now.Add(time.Duration(i+1)*time.Second), 2*time.Minute)
		if err != nil || !acq0 {
			t.Fatalf("reacquire slot 0(%d): %v %v", i, err, acq0)
		}
	}

	// Finding 5: CreateExecutionTarget & CreateFleetPoolWithMembers on inactive slot >= 1 fast-forward lease generation past cluster max.
	etNew := &ExecutionTarget{
		ID: "pg-r3-et-direct", Name: "PG R3 ET Direct", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 2, Static: &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9701"}},
	}
	if held, err := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, etNew); err != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld: held=%v err=%v", held, err)
	}
	ln2, _ := ExecutionLeaseNameForSlot(2)
	l2, exists2, _ := s.SchedulerLeaseStateContext(ctx, ln2)
	if !exists2 || l2.Generation <= term0.Generation {
		t.Fatalf("Finding 5(ET): expected slot 2 gen > cluster max %d, got exists=%v gen=%d", term0.Generation, exists2, l2.Generation)
	}
	poolNew := &FleetPool{
		ID: "pg-r3-pool-direct", Name: "PG R3 Pool Direct", CloudProvider: "static", Status: "active",
		ExecutionSlot: 3,
	}
	if held, err := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, poolNew, nil); err != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld: held=%v err=%v", held, err)
	}
	ln3, _ := ExecutionLeaseNameForSlot(3)
	l3, exists3, _ := s.SchedulerLeaseStateContext(ctx, ln3)
	if !exists3 || l3.Generation <= l2.Generation {
		t.Fatalf("Finding 5(Pool): expected slot 3 gen > %d, got exists=%v gen=%d", l2.Generation, exists3, l3.Generation)
	}

	// Finding 5 (active slot preservation): If slot 1 IS already active, CreateExecutionTarget on slot 1 must NOT expire/clobber slot 1 lease.
	ln1, _ := ExecutionLeaseNameForSlot(1)
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(ln1, "pg-r3-w1", now.Add(10*time.Second), 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}
	etOnActive := &ExecutionTarget{
		ID: "pg-r3-et-active1", Name: "PG R3 Active Slot 1", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 1, Static: &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9702"}},
	}
	if held, err := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, etOnActive); err != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld(active slot 1): held=%v err=%v", held, err)
	}
	l1After, _, _ := s.SchedulerLeaseStateContext(ctx, ln1)
	if l1After.OwnerID != term1.OwnerID || l1After.Generation != term1.Generation || l1After.Expired {
		t.Fatalf("Finding 5(active slot preservation): expected active slot 1 untouched (%+v), got %+v", term1, l1After)
	}

	// Finding 1: Stale Primary generation rejected on UpdateExecutionTargetIfUnchangedIfLeaseHeld, and
	// concurrent UpdateExecutionTargetIfUnchangedIfLeaseHeld vs RebindIdleFleetPoolSlotIfLeaseHeld never 40P01 deadlock.
	etRace := &ExecutionTarget{
		ID: "pg-r3-et-race", Name: "PG R3 ET Race", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0, Static: &StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9703"}},
	}
	if err := s.CreateExecutionTarget(etRace); err != nil {
		t.Fatalf("CreateExecutionTarget(etRace): %v", err)
	}
	etRace.ExecutionSlot = 4
	if held, _, err := s.UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation-1, etRace, etRace.UpdatedAt); err != nil || held {
		t.Fatalf("Finding 1: expected stale Primary gen rejected with held=false, got held=%v err=%v", held, err)
	}
	poolRace := &FleetPool{
		ID: "pg-r3-pool-race", Name: "PG R3 Pool Race", CloudProvider: "static", Status: "active", ExecutionSlot: 0,
	}
	if err := s.CreateFleetPoolWithMembers(poolRace, nil); err != nil {
		t.Fatalf("CreateFleetPoolWithMembers(poolRace): %v", err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		etCopy := *etRace
		etCopy.ExecutionSlot = 4
		_, _, uErr := s.UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, &etCopy, etCopy.UpdatedAt)
		if uErr != nil && !errors.Is(uErr, ErrExecutionTargetReferenced) {
			errs <- fmt.Errorf("UpdateExecutionTargetIfUnchangedIfLeaseHeld: %w", uErr)
		}
	}()
	go func() {
		defer wg.Done()
		_, rErr := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolRace.ID, 5, nil, term0.OwnerID, term0.Generation)
		if rErr != nil {
			errs <- fmt.Errorf("RebindIdleFleetPoolSlotIfLeaseHeld: %w", rErr)
		}
	}()
	wg.Wait()
	close(errs)
	for cErr := range errs {
		t.Fatalf("Finding 1 concurrent Rank 1->Rank 2->Rank 4 deadlock/error: %v", cErr)
	}

	// Finding 4: CreateTestNoteAndArchiveRefreshIfLeaseHeld on slot 1 in_window BEFORE run_archives exists
	// persists archive_refresh_jobs, and CompleteArchiveFinalization(refreshToken="") preserves it + closes completed.
	r4Test := &TestRecord{
		ID: "pg-r3-f4-run", RefKey: "PGR3-F4", ProjectID: DefaultProjectID, Name: "PG R3 F4",
		Status: "QUEUED", StartTime: now, Groups: []any{},
	}
	if err := s.SaveTest(r4Test); err != nil {
		t.Fatalf("SaveTest(f4): %v", err)
	}
	if held, _, gErr := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID: r4Test.ID, RefKey: r4Test.RefKey, ProjectID: DefaultProjectID, StartTime: now,
		TargetSlot: 1, GrantOwnerID: term1.OwnerID, GrantGeneration: term1.Generation, GrantID: "g-r3-f4", ReservedVUsers: 1, WindowStartAt: now,
	}); gErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(f4): held=%v err=%v", held, gErr)
	}
	r4Start := *r4Test
	r4Start.Status = "INITIALIZING"
	endTime := now.Add(time.Second)
	r4Start.ExecutionGeneration = term1.Generation
	if saved, sErr := s.SaveTestStartWithGrantAcceptance(&r4Start, ln1, term1.OwnerID, TestStartGrantAcceptance{
		GrantID: "g-r3-f4", ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); sErr != nil || !saved {
		t.Fatalf("SaveTestStartWithGrantAcceptance(f4): saved=%v err=%v", saved, sErr)
	}
	finJob := &ArchiveFinalizationJob{
		TestID: r4Test.ID, ProjectID: DefaultProjectID, IntentToken: "pg-r3-fin-1",
		ArchiveRecord: RunArchiveRecord{TestID: r4Test.ID, ArchivePath: "/archive/r3", ManifestPath: "/archive/r3/manifest.json", CreatedAt: now, CompletedAt: endTime},
	}
	if err := s.SaveArchiveFinalizationJob(finJob); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob: %v", err)
	}
	if res, uErr := s.UpdateTestStatusIfActiveAndLeaseHeld(r4Test.ID, "COMPLETE", &endTime, "", ln1, term1.OwnerID); uErr != nil || res != TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeld(COMPLETE): res=%+v err=%v", res, uErr)
	}
	if ok, nErr := s.CreateTestNoteAndArchiveRefreshIfLeaseHeld(&TestNote{
		ID: "pg-r3-note-inwin", TestID: r4Test.ID, Body: "pg inwin note before archive commit",
		CreatedBy: "op", UpdatedBy: "op", CreatedAt: now, UpdatedAt: endTime,
	}, ln1, term1.OwnerID); nErr != nil || !ok {
		t.Fatalf("CreateTestNoteAndArchiveRefreshIfLeaseHeld(slot1 in_window): ok=%v err=%v", ok, nErr)
	}
	rJob, rErr := s.GetArchiveRefreshJob(r4Test.ID)
	if rErr != nil || rJob == nil {
		t.Fatalf("Finding 4(PG): expected archive_refresh_jobs row before run_archives, got (%+v, %v)", rJob, rErr)
	}
	if okFin, fErr := s.CompleteArchiveFinalization(r4Test.ID, finJob.IntentToken, "", &finJob.ArchiveRecord); fErr != nil || !okFin {
		t.Fatalf("CompleteArchiveFinalization: ok=%v err=%v", okFin, fErr)
	}
	gotAfterFin, _ := s.GetTest(r4Test.ID)
	if gotAfterFin == nil || gotAfterFin.PlacementState != "completed" {
		t.Fatalf("Finding 4(PG): expected placement_state='completed', got %+v", gotAfterFin)
	}
	rJobAfterFin, rAfterErr := s.GetArchiveRefreshJob(r4Test.ID)
	if rAfterErr != nil || rJobAfterFin == nil || rJobAfterFin.IntentToken != rJob.IntentToken {
		t.Fatalf("Finding 4(PG): expected CompleteArchiveFinalization to preserve refresh job (%s), got (%+v, %v)", rJob.IntentToken, rJobAfterFin, rAfterErr)
	}
}

func TestPostgresPhase3Round4ExecutionTargetDeleteFencingAndCapacityRefs(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_r4_et_delete")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "pg-r4-primary", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	et := &ExecutionTarget{
		ID: "pg-r4-et-del", Name: "PG R4 Delete Target", Kind: "static", Region: "local",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 1, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.44.0.1:9090"}},
	}
	if held, err := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et); err != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld: held=%v err=%v", held, err)
	}
	pool := &FleetPool{
		ID: "pg-r4-pool", Name: "PG R4 Pool", CloudProvider: "static", ExecutionTargetID: et.ID, ExecutionSlot: 1,
		DesiredSize: 1, MaxSize: 2, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, err := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, pool, nil); err != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld: held=%v err=%v", held, err)
	}
	// Stale Primary owner must be fenced BEFORE checking/deleting execution target.
	held, deleted, dErr := s.DeleteExecutionTargetIfUnreferencedIfLeaseHeld(ctx, "stale-owner", term0.Generation, et.ID)
	if dErr != nil || held || deleted {
		t.Fatalf("stale delete = (%v, %v, %v), want (false, false, nil)", held, deleted, dErr)
	}
	if err := s.DeleteFleetPool(pool.ID); err != nil {
		t.Fatalf("DeleteFleetPool: %v", err)
	}

	// Insert active provisioning_requests + capacity_instance_intents referencing the deleted pool and active execution target.
	if err := s.SaveProvisioningRequest(&ProvisioningRequest{
		ID: "pg-r4-prov", FleetPoolID: pool.ID, ExecutionTargetID: et.ID, ExecutionSlot: 1,
		Status: "provisioning", DesiredCount: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProvisioningRequest: %v", err)
	}
	if err := s.CreateCapacityInstanceIntent(&CapacityInstanceIntent{
		ID: "pg-r4-intent", ExecutionTargetID: et.ID, FleetPoolID: pool.ID, ExecutionSlot: 1,
		ProvisioningRequestID: "pg-r4-prov", ClientToken: "pg-r4-tok", LaunchNonce: "pg-r4-nonce",
		GeneratorID: "pg-r4-gen", State: CapacityIntentLaunching, ArchiveState: CapacityArchivePending,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateCapacityInstanceIntent: %v", err)
	}

	// Active provisioning_requests + creating intent must block both DeleteExecutionTarget and slot-changing UpdateExecutionTarget.
	etUpd, err := s.GetExecutionTarget(et.ID)
	if err != nil {
		t.Fatalf("GetExecutionTarget: %v", err)
	}
	etMove := *etUpd
	etMove.ExecutionSlot = 2
	held, updated, uErr := s.UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, &etMove, etUpd.UpdatedAt)
	if !held || updated || !errors.Is(uErr, ErrExecutionTargetReferenced) {
		t.Fatalf("update with active provisioning/intent = (%v, %v, %v), want (true, false, ErrExecutionTargetReferenced)", held, updated, uErr)
	}
	held, deleted, dErr = s.DeleteExecutionTargetIfUnreferencedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et.ID)
	if dErr != nil || !held || deleted {
		t.Fatalf("delete with active capacity refs = (%v, %v, %v), want (true, false, nil)", held, deleted, dErr)
	}

	// Mark provisioning_requests terminal ('failed'), leaving only active capacity_instance_intent -> still blocked.
	if err := s.SaveProvisioningRequest(&ProvisioningRequest{
		ID: "pg-r4-prov", FleetPoolID: pool.ID, ExecutionTargetID: et.ID, ExecutionSlot: 1,
		Status: "failed", DesiredCount: 1, CreatedAt: now, UpdatedAt: now.Add(time.Second),
	}); err != nil {
		t.Fatalf("SaveProvisioningRequest(failed): %v", err)
	}
	held, deleted, dErr = s.DeleteExecutionTargetIfUnreferencedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et.ID)
	if dErr != nil || !held || deleted {
		t.Fatalf("delete with active intent only = (%v, %v, %v), want (true, false, nil)", held, deleted, dErr)
	}

	// Terminate intent -> delete must now succeed under valid Primary lease.
	intent, err := s.GetCapacityInstanceIntent("pg-r4-intent")
	if err != nil {
		t.Fatalf("GetCapacityInstanceIntent: %v", err)
	}
	intent.State = CapacityIntentTerminated
	if ok, err := s.UpdateCapacityInstanceIntentIfUnchanged(intent, intent.UpdatedAt); err != nil || !ok {
		t.Fatalf("UpdateCapacityInstanceIntentIfUnchanged: ok=%v err=%v", ok, err)
	}
	held, deleted, dErr = s.DeleteExecutionTargetIfUnreferencedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et.ID)
	if dErr != nil || !held || !deleted {
		t.Fatalf("delete after terminal capacity refs = (%v, %v, %v), want (true, true, nil)", held, deleted, dErr)
	}
}

func TestPostgresPhase3Round5SourceSlotMoveAndFencing(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_r5_fencing")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "pg-r5-primary", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	if err := s.ReleaseSchedulerLease(ExecutionLeaseName, term0.OwnerID); err != nil {
		t.Fatalf("release slot 0: %v", err)
	}
	acq0, term0, err = s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "pg-r5-primary-2", now, 2*time.Minute)
	if err != nil || !acq0 || term0.Generation < 2 {
		t.Fatalf("reacquire slot 0: acq=%v term=%+v err=%v", acq0, term0, err)
	}
	slot1Lease, _ := ExecutionLeaseNameForSlot(1)
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(slot1Lease, "pg-r5-worker-1", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}

	// Create an unpooled execution target in worker slot 1.
	et := &ExecutionTarget{
		ID: "pg-r5-et-move", Name: "PG R5 Move Target", Kind: "static", Region: "local",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 1, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.45.0.1:9090"}},
	}
	if held, err := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et); err != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld: held=%v err=%v", held, err)
	}

	// Q3 (SO-20): Moving idle target FROM held worker slot 1 -> slot 0 succeeds in fixed mode,
	// preserving slot 0 ownership while fast-forwarding slot 0's lease generation past cluster max.
	etLoaded, err := s.GetExecutionTarget(et.ID)
	if err != nil {
		t.Fatalf("GetExecutionTarget: %v", err)
	}
	etToSlot0 := *etLoaded
	etToSlot0.ExecutionSlot = 0
	held, updated, uErr := s.UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, &etToSlot0, etLoaded.UpdatedAt)
	if !held || !updated || uErr != nil {
		t.Fatalf("move from held idle slot 1 -> 0 = (%v, %v, %v), want (true, true, nil)", held, updated, uErr)
	}
	fastForwardedSlot0, lErr := s.GetSchedulerLease(ExecutionLeaseName)
	if lErr != nil || fastForwardedSlot0 == nil || fastForwardedSlot0.Generation <= max(term0.Generation, term1.Generation) || fastForwardedSlot0.OwnerID != term0.OwnerID {
		t.Fatalf("expected slot 0 fast-forwarded generation > max(%d,%d) with preserved owner %q, got %+v (err=%v)", term0.Generation, term1.Generation, term0.OwnerID, fastForwardedSlot0, lErr)
	}
	term0.Generation = fastForwardedSlot0.Generation
	// Also verify releasing slot 1 and moving another target slot 1 -> 0 rotates dormant slot 1's generation.
	etLoaded, _ = s.GetExecutionTarget(et.ID)
	etBackTo1 := *etLoaded
	etBackTo1.ExecutionSlot = 1
	held, updated, uErr = s.UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, &etBackTo1, etLoaded.UpdatedAt)
	if !held || !updated || uErr != nil {
		t.Fatalf("move slot 0 -> held idle slot 1 = (%v, %v, %v), want (true, true, nil)", held, updated, uErr)
	}
	slot1LeaseRefreshed, _ := s.GetSchedulerLease(slot1Lease)
	if err := s.ReleaseSchedulerLease(slot1Lease, term1.OwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease(slot 1): %v", err)
	}
	etLoaded, _ = s.GetExecutionTarget(et.ID)
	etToSlot0 = *etLoaded
	etToSlot0.ExecutionSlot = 0
	held, updated, uErr = s.UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, &etToSlot0, etLoaded.UpdatedAt)
	if !held || !updated || uErr != nil {
		t.Fatalf("move from idle slot 1 -> 0 = (%v, %v, %v), want (true, true, nil)", held, updated, uErr)
	}
	rotatedLease, lErr := s.GetSchedulerLease(slot1Lease)
	if lErr != nil || rotatedLease == nil || rotatedLease.Generation <= slot1LeaseRefreshed.Generation {
		t.Fatalf("expected slot 1 generation rotated > %d after move away, got %+v (err=%v)", slot1LeaseRefreshed.Generation, rotatedLease, lErr)
	}
	term0LeaseNow, _ := s.GetSchedulerLease(ExecutionLeaseName)
	term0.Generation = term0LeaseNow.Generation

	// reverse_generator_owners blocks DeleteExecutionTargetIfUnreferencedIfLeaseHeld and placement UpdateExecutionTarget.
	if claimed, cErr := s.ClaimReverseGeneratorIdentity(et.ID, "rev-gen-r5"); cErr != nil || !claimed {
		t.Fatalf("ClaimReverseGeneratorIdentity: claimed=%v err=%v", claimed, cErr)
	}
	etAfterMove, _ := s.GetExecutionTarget(et.ID)
	etBackToSlot1 := *etAfterMove
	etBackToSlot1.ExecutionSlot = 1
	held, updated, uErr = s.UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, &etBackToSlot1, etAfterMove.UpdatedAt)
	if !held || updated || !errors.Is(uErr, ErrExecutionTargetReferenced) {
		t.Fatalf("update with reverse_generator_owners = (%v, %v, %v), want (true, false, ErrExecutionTargetReferenced)", held, updated, uErr)
	}
	held, deleted, dErr := s.DeleteExecutionTargetIfUnreferencedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et.ID)
	if dErr != nil || !held || deleted {
		t.Fatalf("delete with reverse_generator_owners = (%v, %v, %v), want (true, false, nil)", held, deleted, dErr)
	}
	if _, delErr := s.db.Exec(`DELETE FROM reverse_generator_owners WHERE generator_id = ?`, "rev-gen-r5"); delErr != nil {
		t.Fatalf("cleanup reverse_generator_owners: %v", delErr)
	}

	// ClusterConnection delete blocks when child execution_target has execution_slot > 0.
	cluster := &ClusterConnection{
		ID: "pg-r5-cluster", Name: "PG R5 Cluster", Kind: ClusterKindInCluster,
		Namespace: "apexload", TLSMode: ClusterTLSSystemRoots, AuthMode: ClusterAuthInCluster, Status: "active",
	}
	if held, cErr := s.CreateClusterConnectionIfLeaseHeld(ctx, "stale-owner", term0.Generation, cluster); cErr != nil || held {
		t.Fatalf("stale CreateClusterConnectionIfLeaseHeld = (%v, %v), want (false, nil)", held, cErr)
	}
	if held, cErr := s.CreateClusterConnectionIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, cluster); cErr != nil || !held {
		t.Fatalf("CreateClusterConnectionIfLeaseHeld = (%v, %v), want (true, nil)", held, cErr)
	}
	etSlot1Cluster := &ExecutionTarget{
		ID: "pg-r5-cluster-et", Name: "PG R5 Cluster Slot 1 ET", Kind: "kubernetes", ClusterConnectionID: cluster.ID,
		Region: "local", ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 1, Status: "active",
	}
	if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, etSlot1Cluster); cErr != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld(cluster child slot 1): held=%v err=%v", held, cErr)
	}
	// Stale Primary generation on DeleteClusterConnectionIfLeaseHeld must return held=false; valid Primary lease must return deleted=false due to child slot > 0.
	if held, del, cErr := s.DeleteClusterConnectionIfLeaseHeld(ctx, term0.OwnerID, term0.Generation-1, cluster.ID); cErr != nil || held || del {
		t.Fatalf("stale DeleteClusterConnectionIfLeaseHeld = (%v, %v, %v), want (false, false, nil)", held, del, cErr)
	}
	if held, del, cErr := s.DeleteClusterConnectionIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, cluster.ID); cErr != nil || !held || del {
		t.Fatalf("delete cluster with slot-1 target = (%v, %v, %v), want (true, false, nil)", held, del, cErr)
	}

	// CloudConnection and FleetPool *IfLeaseHeld reject stale Primary lease terms.
	cloud := &CloudConnection{
		ID: "pg-r5-cloud", Name: "PG R5 Cloud", Provider: CloudProviderAWS, AuthMode: CloudAuthAWSAmbient,
		AWSPartition: AWSPartitionCommercial, AWSAccountID: "123456789012", AWSRegion: "us-east-1", Status: "active",
	}
	if held, cErr := s.CreateCloudConnectionIfLeaseHeld(ctx, "stale-owner", term0.Generation, cloud); cErr != nil || held {
		t.Fatalf("stale CreateCloudConnectionIfLeaseHeld = (%v, %v), want (false, nil)", held, cErr)
	}
	if held, cErr := s.CreateCloudConnectionIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, cloud); cErr != nil || !held {
		t.Fatalf("CreateCloudConnectionIfLeaseHeld = (%v, %v), want (true, nil)", held, cErr)
	}
	if held, del, dErr := s.DeleteCloudConnectionIfUnreferencedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation-1, cloud.ID); dErr != nil || held || del {
		t.Fatalf("stale DeleteCloudConnectionIfUnreferencedIfLeaseHeld = (%v, %v, %v), want (false, false, nil)", held, del, dErr)
	}
	pool := &FleetPool{
		ID: "pg-r5-pool", Name: "PG R5 Pool", CloudProvider: "static", ExecutionSlot: 0, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, pErr := s.SaveFleetPoolIfLeaseHeld(ctx, "stale-owner", term0.Generation, pool); pErr != nil || held {
		t.Fatalf("stale SaveFleetPoolIfLeaseHeld = (%v, %v), want (false, nil)", held, pErr)
	}
	if held, pErr := s.SaveFleetPoolIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, pool); pErr != nil || !held {
		t.Fatalf("SaveFleetPoolIfLeaseHeld = (%v, %v), want (true, nil)", held, pErr)
	}
	savedPool, _ := s.GetFleetPool(pool.ID)
	savedPool.Name = "PG R5 Pool Updated"
	if held, upd, uErr := s.UpdateFleetPoolIfUnchangedIfLeaseHeld(ctx, "stale-owner", term0.Generation, savedPool, nil, false, savedPool.UpdatedAt); uErr != nil || held || upd {
		t.Fatalf("stale UpdateFleetPoolIfUnchangedIfLeaseHeld = (%v, %v, %v), want (false, false, nil)", held, upd, uErr)
	}
	if held, dErr := s.DeleteFleetPoolIfLeaseHeld(ctx, "stale-owner", term0.Generation, pool.ID); dErr != nil || held {
		t.Fatalf("stale DeleteFleetPoolIfLeaseHeld = (%v, %v), want (false, nil)", held, dErr)
	}
	if held, dErr := s.DeleteFleetPoolIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, pool.ID); dErr != nil || !held {
		t.Fatalf("DeleteFleetPoolIfLeaseHeld = (%v, %v), want (true, nil)", held, dErr)
	}
}

func TestPostgresPhase3Round6FencingAndDisjointness(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_r6_fencing")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "pg-r6-primary", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	if err := s.ReleaseSchedulerLease(ExecutionLeaseName, term0.OwnerID); err != nil {
		t.Fatalf("release slot 0: %v", err)
	}
	acq0, term0, err = s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "pg-r6-primary-2", now, 2*time.Minute)
	if err != nil || !acq0 || term0.Generation < 2 {
		t.Fatalf("reacquire slot 0: acq=%v term=%+v err=%v", acq0, term0, err)
	}
	slot1Lease, _ := ExecutionLeaseNameForSlot(1)
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(slot1Lease, "pg-r6-worker-1", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}

	// SO-20 (Q3): rebinding idle pool + exclusive target off held idle slot 1 -> 0 succeeds and fast-forwards slot 0.
	etMove := &ExecutionTarget{
		ID: "pg-r6-et-pool", Name: "PG R6 Pool Target", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		ExecutionSlot: 1, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.46.0.10:9090"}},
	}
	if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, etMove); cErr != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld: held=%v err=%v", held, cErr)
	}
	poolMove := &FleetPool{
		ID: "pg-r6-pool-move", Name: "PG R6 Move Pool", CloudProvider: "static",
		ExecutionTargetID: etMove.ID, ExecutionSlot: 1, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, cErr := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, poolMove, nil); cErr != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld: held=%v err=%v", held, cErr)
	}
	if held, rErr := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolMove.ID, 0, nil, term0.OwnerID, term0.Generation); rErr != nil || !held {
		t.Fatalf("rebind held idle slot 1 -> 0 = (%v, %v), want (true, nil)", held, rErr)
	}
	slot0AfterRebind, lErr0 := s.GetSchedulerLease(ExecutionLeaseName)
	if lErr0 != nil || slot0AfterRebind == nil || slot0AfterRebind.Generation <= max(term0.Generation, term1.Generation) {
		t.Fatalf("expected slot 0 generation > max(%d,%d) after Q3 rebind to slot 0, got %+v (err=%v)", term0.Generation, term1.Generation, slot0AfterRebind, lErr0)
	}
	term0.Generation = slot0AfterRebind.Generation
	if err := s.ReleaseSchedulerLease(slot1Lease, term1.OwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease(slot 1): %v", err)
	}
	if held, rErr := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolMove.ID, 1, nil, term0.OwnerID, term0.Generation); rErr != nil || !held {
		t.Fatalf("rebind slot 0 -> vacant slot 1 = (%v, %v), want (true, nil)", held, rErr)
	}
	if held, rErr := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolMove.ID, 0, nil, term0.OwnerID, term0.Generation); rErr != nil || !held {
		t.Fatalf("rebind idle slot 1 -> 0 = (%v, %v), want (true, nil)", held, rErr)
	}
	rotated1, err := s.GetSchedulerLease(slot1Lease)
	if err != nil || rotated1 == nil || rotated1.Generation <= term1.Generation {
		t.Fatalf("expected slot 1 lease generation > %d after move off slot 1, got %+v (err=%v)", term1.Generation, rotated1, err)
	}
	slot0AfterSecondRebind, _ := s.GetSchedulerLease(ExecutionLeaseName)
	term0.Generation = slot0AfterSecondRebind.Generation

	// Finding 4: SaveFleetPoolIfLeaseHeld rejects slot changes on existing pools and rotates slot 2 on fresh insert.
	loadedMove, err := s.GetFleetPool(poolMove.ID)
	if err != nil {
		t.Fatalf("GetFleetPool: %v", err)
	}
	loadedMove.ExecutionSlot = 2
	if held, sErr := s.SaveFleetPoolIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, loadedMove); !held || !errors.Is(sErr, ErrFleetPoolPlacementChanged) {
		t.Fatalf("SaveFleetPoolIfLeaseHeld changing slot = (%v, %v), want (true, ErrFleetPoolPlacementChanged)", held, sErr)
	}
	poolSlot2 := &FleetPool{
		ID: "pg-r6-pool-slot2", Name: "PG R6 Pool Slot 2", CloudProvider: "static",
		ExecutionSlot: 2, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, sErr := s.SaveFleetPoolIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, poolSlot2); sErr != nil || !held {
		t.Fatalf("SaveFleetPoolIfLeaseHeld fresh slot 2 = (%v, %v), want (true, nil)", held, sErr)
	}
	slot2Lease, _ := ExecutionLeaseNameForSlot(2)
	if l2, lErr := s.GetSchedulerLease(slot2Lease); lErr != nil || l2 == nil || l2.Generation < 2 {
		t.Fatalf("expected slot 2 lease initialized & rotated on fresh SaveFleetPoolIfLeaseHeld, got %+v (err=%v)", l2, lErr)
	}

	// Finding 8b: cross-slot static generator address collisions fail inside Rank 4 TX.
	etCollide := &ExecutionTarget{
		ID: "pg-r6-et-collide", Name: "PG R6 Collide", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		ExecutionSlot: 1, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.46.0.10:9090"}},
	}
	if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, etCollide); !held || !errors.Is(cErr, ErrCrossSlotGeneratorTargetOverlap) {
		t.Fatalf("cross-slot static collision = (%v, %v), want (true, ErrCrossSlotGeneratorTargetOverlap)", held, cErr)
	}

	// Finding 3: DomainDeploymentTarget *IfLeaseHeld fencing.
	if err := s.SaveDomain(&Domain{ID: "pg-r6-domain", Name: "PG R6 Domain"}); err != nil {
		t.Fatalf("SaveDomain: %v", err)
	}
	dt := &DomainDeploymentTarget{DomainID: "pg-r6-domain", Provider: DeploymentProviderKubernetes}
	if held, saved, uErr := s.UpsertDomainDeploymentTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation-1, dt, time.Time{}); uErr != nil || held || saved {
		t.Fatalf("stale UpsertDomainDeploymentTargetIfUnchangedIfLeaseHeld = (%v, %v, %v), want (false, false, nil)", held, saved, uErr)
	}
	if held, saved, uErr := s.UpsertDomainDeploymentTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, dt, time.Time{}); uErr != nil || !held || !saved {
		t.Fatalf("UpsertDomainDeploymentTargetIfUnchangedIfLeaseHeld = (%v, %v, %v), want (true, true, nil)", held, saved, uErr)
	}
	if held, dErr := s.DeleteDomainDeploymentTargetIfLeaseHeld(ctx, "stale-owner", term0.Generation, dt.DomainID); dErr != nil || held {
		t.Fatalf("stale DeleteDomainDeploymentTargetIfLeaseHeld = (%v, %v), want (false, nil)", held, dErr)
	}
	if held, dErr := s.DeleteDomainDeploymentTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, dt.DomainID); dErr != nil || !held {
		t.Fatalf("DeleteDomainDeploymentTargetIfLeaseHeld = (%v, %v), want (true, nil)", held, dErr)
	}

	// Finding 10b: ClaimReverseGeneratorIdentityIfTargetExists refuses deleted targets with sql.ErrNoRows.
	revTarget := &ExecutionTarget{
		ID: "pg-r6-rev-target", Name: "PG R6 Reverse", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityReverse, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		ExecutionSlot: 0, Status: "active", EnrollmentTokenHash: "hash", Static: &StaticExecutionTargetSpec{Targets: []string{"10.46.0.99:9090"}},
	}
	if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, revTarget); cErr != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld(reverse): held=%v err=%v", held, cErr)
	}
	if held, del, dErr := s.DeleteExecutionTargetIfUnreferencedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, revTarget.ID); dErr != nil || !held || !del {
		t.Fatalf("DeleteExecutionTargetIfUnreferencedIfLeaseHeld: (%v, %v, %v)", held, del, dErr)
	}
	if claimed, cErr := s.ClaimReverseGeneratorIdentityIfTargetExists(revTarget.ID, "r6-orphan-gen"); !errors.Is(cErr, sql.ErrNoRows) || claimed {
		t.Fatalf("ClaimReverseGeneratorIdentityIfTargetExists after delete = (%v, %v), want (false, sql.ErrNoRows)", claimed, cErr)
	}
}

func TestPostgresPhase3Round7Regressions(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase3_round7")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "pg-r7-primary", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}

	stringPtr := func(v string) *string { return &v }

	// Medium 5 & Medium 8: Uninitialized worker slots 1 & 2 + SaveFleetPoolIfLeaseHeld bound to execution target.
	etS0 := &ExecutionTarget{
		ID: "pg-r7-et-s0", Name: "PG R7 ET S0", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		ExecutionSlot: 0, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.47.0.55:9090"}},
	}
	if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, etS0); cErr != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld(s0): (%v, %v)", held, cErr)
	}
	etS1 := &ExecutionTarget{
		ID: "pg-r7-et-s1", Name: "PG R7 ET S1", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		ExecutionSlot: 1, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.47.1.55:9090"}},
	}
	if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, etS1); cErr != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld(s1): (%v, %v)", held, cErr)
	}
	poolS0Save := &FleetPool{
		ID: "pg-r7-pool-save", Name: "PG R7 Save Pool", CloudProvider: "static",
		ExecutionTargetID: etS0.ID, ExecutionSlot: 0, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, sErr := s.SaveFleetPoolIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, poolS0Save); sErr != nil || !held {
		t.Fatalf("Medium 8: SaveFleetPoolIfLeaseHeld = (%v, %v), want (true, nil)", held, sErr)
	}

	// High 4 & Low 9b: empty member.Target falls back to generator_metadata.target and normalizes dns:// trailing dot.
	if _, pErr := s.PatchGeneratorMetadata("gen-r7-dns", GeneratorMetadataPatch{
		Target: stringPtr("dns://gen-r7.local.:9090"),
	}); pErr != nil {
		t.Fatalf("PatchGeneratorMetadata(gen-r7-dns): %v", pErr)
	}
	poolDNSS0 := &FleetPool{
		ID: "pg-r7-dns-s0", Name: "PG R7 DNS S0", CloudProvider: "static",
		ExecutionSlot: 0, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, cErr := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, poolDNSS0, []*FleetPoolMember{
		{ID: "pg-r7-m-s0", PoolID: poolDNSS0.ID, GeneratorID: "gen-r7-dns", Target: "", Status: "ready", JoinedAt: now},
	}); cErr != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld(dns s0): (%v, %v)", held, cErr)
	}
	poolDNSS2 := &FleetPool{
		ID: "pg-r7-dns-s2", Name: "PG R7 DNS S2", CloudProvider: "static",
		ExecutionSlot: 2, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, cErr := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, poolDNSS2, []*FleetPoolMember{
		{ID: "pg-r7-m-s2", PoolID: poolDNSS2.ID, GeneratorID: "gen-r7-dns-2", Target: "dns://gen-r7.local:9090", Status: "ready", JoinedAt: now},
	}); !held || !errors.Is(cErr, ErrCrossSlotGeneratorTargetOverlap) {
		t.Fatalf("High 4/Low 9b: dns trailing-dot empty-target collision = (%v, %v), want (true, ErrCrossSlotGeneratorTargetOverlap)", held, cErr)
	}

	// High 4: PatchGeneratorMetadata checks pool resolved via fleet_pool_members when generator_metadata.fleet_pool_id is NULL.
	if _, mErr := s.db.ExecContext(ctx, `UPDATE generator_metadata SET fleet_pool_id = NULL WHERE generator_id = ?`, "gen-r7-dns"); mErr != nil {
		t.Fatalf("clear fleet_pool_id: %v", mErr)
	}
	if _, pErr := s.PatchGeneratorMetadata("gen-r7-dns", GeneratorMetadataPatch{
		Target: stringPtr("10.47.1.55:9090"),
	}); !errors.Is(pErr, ErrCrossSlotGeneratorTargetOverlap) {
		t.Fatalf("High 4: PatchGeneratorMetadata via fleet_pool_members = %v, want ErrCrossSlotGeneratorTargetOverlap", pErr)
	}

	// Medium 5 & High 1: rebinding across uninitialized worker slot 2, plus concurrent slot rebind returns error rather than nil.
	poolRebind := &FleetPool{
		ID: "pg-r7-rebind", Name: "PG R7 Rebind", CloudProvider: "static",
		ExecutionSlot: 1, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, cErr := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, poolRebind, nil); cErr != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld(rebind): (%v, %v)", held, cErr)
	}
	var wg sync.WaitGroup
	helds := make([]bool, 2)
	errs := make([]error, 2)
	targets := []int{0, 2}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			helds[idx], errs[idx] = s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolRebind.ID, targets[idx], nil, term0.OwnerID, term0.Generation)
		}(i)
	}
	wg.Wait()
	win0 := helds[0] && errs[0] == nil
	win1 := helds[1] && errs[1] == nil
	if !win0 && !win1 {
		t.Fatalf("expected one concurrent RebindIdleFleetPoolSlotIfLeaseHeld to succeed, got held=%v err=%v", helds, errs)
	}
	if win0 && win1 {
		t.Fatalf("High 1: expected loser concurrent RebindIdleFleetPoolSlotIfLeaseHeld to fail or report !held, got held=%v err=%v", helds, errs)
	}
	if win0 {
		if latest0, ok0, lErr0 := s.SchedulerLeaseStateContext(ctx, ExecutionLeaseName); lErr0 == nil && ok0 {
			term0.Generation = latest0.Generation
		}
	}

	// Medium 6: ClusterConnection deletion locks child targets vs ClaimReverseGeneratorIdentityIfTargetExists.
	cluster := &ClusterConnection{
		ID: "pg-r7-cluster", Name: "PG R7 Cluster", Kind: ClusterKindInCluster,
		Namespace: "apexload", TLSMode: ClusterTLSSystemRoots, AuthMode: ClusterAuthInCluster, Status: "active",
	}
	if err := s.CreateClusterConnection(cluster); err != nil {
		t.Fatalf("CreateClusterConnection: %v", err)
	}
	childET := &ExecutionTarget{
		ID: "pg-r7-cluster-et", Name: "PG R7 Cluster ET", Kind: ExecutionTargetKubernetes, Region: "local",
		ClusterConnectionID: cluster.ID, ConnectivityMode: ConnectivityReverse,
		StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		ExecutionSlot: 0, Status: "active", EnrollmentTokenHash: "hash",
	}
	if held, cErr := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, childET); cErr != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld(childET): (%v, %v)", held, cErr)
	}
	if held, del, dErr := s.DeleteClusterConnectionIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, cluster.ID); dErr != nil || !held || !del {
		t.Fatalf("Medium 6: DeleteClusterConnectionIfLeaseHeld = (%v, %v, %v)", held, del, dErr)
	}
	if claimed, cErr := s.ClaimReverseGeneratorIdentityIfTargetExists(childET.ID, "r7-rev-orphan"); !errors.Is(cErr, sql.ErrNoRows) || claimed {
		t.Fatalf("Medium 6: ClaimReverseGeneratorIdentityIfTargetExists = (%v, %v), want (false, sql.ErrNoRows)", claimed, cErr)
	}
}
