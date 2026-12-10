//go:build postgres_integration

package storage

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPostgresPhase4ControllerScaleStateAndEmptiness(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "phase4_scale_state")
	store := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	seeded, err := store.GetControllerScaleStateContext(ctx)
	if err != nil {
		t.Fatalf("GetControllerScaleStateContext(seed): %v", err)
	}
	if seeded.DesiredSlots != 1 || seeded.HeldDesiredReplicas != 0 || seeded.IsActive() {
		t.Fatalf("unexpected seeded state: %+v", seeded)
	}

	ok, term0, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-p4", now, 2*time.Minute)
	if err != nil || !ok {
		t.Fatalf("TryAcquireSchedulerLeaseTerm(primary): ok=%v err=%v", ok, err)
	}

	// Stale generation cannot write controller_scale_state.
	held, _, err := store.SaveControllerScaleStateIfPrimaryLeaseHeld(ctx, term0.OwnerID, term0.Generation+1, ControllerScaleState{
		DesiredSlots: 2,
	})
	if err != nil || held {
		t.Fatalf("stale SaveControllerScaleStateIfPrimaryLeaseHeld = (%v, %v), want (false, nil)", held, err)
	}

	scaleOutAt := time.Date(2026, 12, 5, 19, 0, 0, 0, time.UTC)
	desired := ControllerScaleState{
		DesiredSlots:        3,
		HeldDesiredReplicas: 4,
		DrainingSlots:       []int{2, 2, 0},
		ManualDrainSlots:    []int{1},
		RetiredSlots:        []int{3},
		RetiringInstanceID:  "ctrl-pod-2",
		LastScaleOutAt:      &scaleOutAt,
	}
	held, saved, err := store.SaveControllerScaleStateIfPrimaryLeaseHeld(ctx, term0.OwnerID, term0.Generation, desired)
	if err != nil || !held {
		t.Fatalf("SaveControllerScaleStateIfPrimaryLeaseHeld: held=%v err=%v", held, err)
	}
	if saved.DesiredSlots != 3 || saved.HeldDesiredReplicas != 4 ||
		len(saved.DrainingSlots) != 1 || saved.DrainingSlots[0] != 2 ||
		len(saved.ManualDrainSlots) != 1 || saved.ManualDrainSlots[0] != 1 ||
		len(saved.RetiredSlots) != 1 || saved.RetiredSlots[0] != 3 ||
		saved.RetiringInstanceID != "ctrl-pod-2" {
		t.Fatalf("unexpected saved state: %+v", saved)
	}

	reloaded, err := store.GetControllerScaleStateContext(ctx)
	if err != nil {
		t.Fatalf("GetControllerScaleStateContext(reload): %v", err)
	}
	if reloaded.DesiredSlots != 3 || reloaded.RetiringInstanceID != "ctrl-pod-2" ||
		reloaded.LastScaleOutAt == nil || !reloaded.LastScaleOutAt.Equal(scaleOutAt) {
		t.Fatalf("unexpected reloaded state: %+v", reloaded)
	}

	// Non-slot-aware direct SQL cannot tamper with controller_scale_state or hijack Primary.
	if _, err := store.db.db.ExecContext(ctx, `UPDATE controller_scale_state SET desired_slots = 1 WHERE id = 1`); err == nil {
		t.Fatalf("expected non-slot-aware update on controller_scale_state to fail")
	}
	if _, err := store.db.db.ExecContext(ctx, `
		INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, generation, updated_at, slot_aware)
		VALUES ('controller-execution-leader', 'old-controller', clock_timestamp(), clock_timestamp() + interval '30 seconds', 999999, clock_timestamp(), FALSE)
		ON CONFLICT (name) DO UPDATE
		SET owner_id = EXCLUDED.owner_id,
		    expires_at = EXCLUDED.expires_at,
		    generation = EXCLUDED.generation,
		    slot_aware = FALSE
	`); err == nil {
		t.Fatalf("expected non-slot-aware primary lease takeover to fail while controller_scale_state is active")
	}

	// CheckScaleOutDisableBlockersContext reports ControllerScaleStateActive while non-idle.
	blockers, err := store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext: %v", err)
	}
	if !blockers.ControllerScaleStateActive || !strings.Contains(blockers.Summary(), "autoscaling") {
		t.Fatalf("expected ControllerScaleStateActive blocker, got %+v (%q)", blockers, blockers.Summary())
	}

	// Reset scale state to idle and verify CheckScaleOutDisableBlockersContext clears it.
	held, _, err = store.SaveControllerScaleStateIfPrimaryLeaseHeld(ctx, term0.OwnerID, term0.Generation, DefaultControllerScaleState())
	if err != nil || !held {
		t.Fatalf("SaveControllerScaleStateIfPrimaryLeaseHeld(reset): held=%v err=%v", held, err)
	}
	blockers, err = store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext(reset): %v", err)
	}
	if blockers.Any() {
		t.Fatalf("expected zero blockers after reset, got %+v", blockers)
	}

	// Verify CheckWorkerSlotEmptinessContext catches worker lease, targets, grants, quota, active runs, and completion.
	lease1Name, err := ExecutionLeaseNameForSlot(1)
	if err != nil {
		t.Fatalf("ExecutionLeaseNameForSlot(1): %v", err)
	}
	ok, term1, err := store.TryAcquireSchedulerLeaseTerm(lease1Name, "worker-1", now, 2*time.Minute)
	if err != nil || !ok {
		t.Fatalf("TryAcquireSchedulerLeaseTerm(slot 1): ok=%v err=%v", ok, err)
	}
	emptiness, err := store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(lease only): %v", err)
	}
	if !emptiness.WorkEmpty() || !emptiness.LiveLease {
		t.Fatalf("expected WorkEmpty=true LiveLease=true, got %+v", emptiness)
	}

	proj := &Project{
		ID:        "p4-empty-proj",
		Name:      "Phase4 Empty Project",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	et := &ExecutionTarget{
		ID:               "et-slot-1",
		Name:             "Slot 1 Target",
		Kind:             ExecutionTargetStatic,
		Region:           "local",
		ConnectivityMode: ConnectivityDirect,
		StandingOwner:    CapacityOwnerApex,
		BurstOwner:       CapacityOwnerDisabled,
		ArchiveMode:      ArchiveModeControllerPull,
		ExecutionSlot:    1,
		Status:           "active",
		Static:           &StaticExecutionTargetSpec{Targets: []string{"10.42.1.10:9090"}},
	}
	if heldET, err := store.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et); err != nil || !heldET {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld: held=%v err=%v", heldET, err)
	}
	emptiness, err = store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(execution_target): %v", err)
	}
	if !emptiness.WorkEmpty() || emptiness.ExecutionTargets != 1 {
		t.Fatalf("expected ExecutionTargets=1 while WorkEmpty() stays true for static target bindings, got %+v", emptiness)
	}
	if heldDel, deleted, err := store.DeleteExecutionTargetIfUnreferencedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, et.ID); err != nil || !heldDel || !deleted {
		t.Fatalf("DeleteExecutionTargetIfUnreferencedIfLeaseHeld: held=%v deleted=%v err=%v", heldDel, deleted, err)
	}

	testID := fmt.Sprintf("t-p4-slot1-%d", time.Now().UnixNano())
	run := &TestRecord{
		ID:          testID,
		RefKey:      "P4-1",
		ProjectID:   proj.ID,
		Name:        "Slot 1 Active Run",
		Status:      "QUEUED",
		TotalVUsers: 10,
		StartTime:   now,
		Groups:      []any{map[string]any{"name": "g", "vusers": 10}},
	}
	if err := store.SaveTest(run); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if granted, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID:                   testID,
		RefKey:                   run.RefKey,
		ProjectID:                proj.ID,
		StartTime:                now,
		TargetSlot:               1,
		GrantOwnerID:             term1.OwnerID,
		GrantGeneration:          term1.Generation,
		GrantID:                  "grant-p4-1",
		ReservedVUsers:           10,
		WindowStartAt:            now,
		GlobalMaxConcurrentTests: 4,
	}); err != nil || !granted {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: granted=%v err=%v", granted, err)
	}
	emptiness, err = store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(pending grant): %v", err)
	}
	if emptiness.WorkEmpty() || emptiness.PendingGrants != 1 || emptiness.QuotaReservations != 0 {
		t.Fatalf("expected PendingGrants=1 QuotaReservations=0, got %+v", emptiness)
	}

	loaded, err := store.GetTest(testID)
	if err != nil {
		t.Fatalf("GetTest: %v", err)
	}
	loaded.Status = "SHAKEOUT"
	if accepted, err := store.SaveTestStartWithGrantAcceptance(loaded, lease1Name, term1.OwnerID, TestStartGrantAcceptance{
		GrantID:            "grant-p4-1",
		ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); err != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance: accepted=%v err=%v", accepted, err)
	}
	emptiness, err = store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(running): %v", err)
	}
	if emptiness.WorkEmpty() || emptiness.ActiveTests != 1 || emptiness.PendingGrants != 0 || emptiness.QuotaReservations != 1 {
		t.Fatalf("expected ActiveTests=1 PendingGrants=0 QuotaReservations=1, got %+v", emptiness)
	}

	// Complete run cleanly and release idle lease.
	endAt := now.Add(5 * time.Second)
	job := &ArchiveFinalizationJob{
		TestID:    testID,
		ProjectID: proj.ID,
		ArchiveRecord: RunArchiveRecord{
			TestID:       testID,
			CreatedAt:    now,
			CompletedAt:  endAt,
			ArchivePath:  "/archive/p4.zip",
			ManifestPath: "/archive/p4.manifest.json",
		},
	}
	if err := store.SaveArchiveFinalizationJob(job); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob: %v", err)
	}
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(testID, "COMPLETE", &endAt, "", lease1Name, term1.OwnerID); err != nil || res != TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeld: %v %v", res, err)
	}
	emptiness, err = store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(pending archive): %v", err)
	}
	if emptiness.WorkEmpty() || emptiness.PendingArchives != 1 {
		t.Fatalf("expected PendingArchives=1 during in_window archive finalization, got %+v", emptiness)
	}
	if completed, err := store.CompleteArchiveFinalization(testID, job.IntentToken, "", &job.ArchiveRecord); err != nil || !completed {
		t.Fatalf("CompleteArchiveFinalization: %v %v", completed, err)
	}

	idleReleased, err := store.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, lease1Name, term1.OwnerID, term1.Generation)
	if err != nil || !idleReleased {
		t.Fatalf("ReleaseSchedulerLeaseTermIfTestsIdle: (%v, %v)", idleReleased, err)
	}
	emptiness, err = store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(after cleanup): %v", err)
	}
	if !emptiness.WorkEmpty() || emptiness.LiveLease {
		t.Fatalf("expected WorkEmpty=true LiveLease=false after cleanup, got %+v", emptiness)
	}
}

func TestPostgresPrimaryReclaimsDeadWorkerInWindowButFencesLiveWorker(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "r11_dead_worker_reclaim")
	store := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	primaryLeaseName, err := ExecutionLeaseNameForSlot(0)
	if err != nil {
		t.Fatal(err)
	}
	workerLeaseName, err := ExecutionLeaseNameForSlot(1)
	if err != nil {
		t.Fatal(err)
	}
	ok, term0, err := store.TryAcquireSchedulerLeaseTerm(primaryLeaseName, "primary-reclaim", now, 2*time.Minute)
	if err != nil || !ok {
		t.Fatalf("TryAcquireSchedulerLeaseTerm(primary): ok=%v err=%v", ok, err)
	}
	ok, term1, err := store.TryAcquireSchedulerLeaseTerm(workerLeaseName, "worker-reclaim-1", now, 2*time.Minute)
	if err != nil || !ok {
		t.Fatalf("TryAcquireSchedulerLeaseTerm(worker): ok=%v err=%v", ok, err)
	}

	proj := &Project{
		ID:        "proj-r11-reclaim",
		Name:      "R11 Reclaim",
		CreatedAt: now,
	}
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	matTest := &TestRecord{
		ID:                 "t-pg-mat-inwindow",
		RefKey:             "R11-1",
		ProjectID:          proj.ID,
		Name:               "PG Mat in-window",
		Status:             "QUEUED",
		TotalVUsers:        5,
		StartTime:          now,
		Groups:             []any{map[string]any{"name": "g", "vusers": 5}},
		MaterializationKey: "pg-plan/entry-0",
	}
	leaseTest := &TestRecord{
		ID:          "t-pg-lease-inwindow",
		RefKey:      "R11-2",
		ProjectID:   proj.ID,
		Name:        "PG Lease in-window",
		Status:      "QUEUED",
		TotalVUsers: 5,
		StartTime:   now,
		Groups:      []any{map[string]any{"name": "g", "vusers": 5}},
	}
	superseded := &TestRecord{
		ID:          "t-pg-superseded-gen-inwindow",
		RefKey:      "R11-3",
		ProjectID:   proj.ID,
		Name:        "PG Superseded gen",
		Status:      "QUEUED",
		TotalVUsers: 5,
		StartTime:   now,
		Groups:      []any{map[string]any{"name": "g", "vusers": 5}},
	}
	runningWorker := &TestRecord{
		ID:                 "t-pg-running-inwindow",
		RefKey:             "R13-4",
		ProjectID:          proj.ID,
		Name:               "PG Running in-window",
		Status:             "QUEUED",
		TotalVUsers:        5,
		StartTime:          now,
		Groups:             []any{map[string]any{"name": "g", "vusers": 5}},
		MaterializationKey: "pg-plan/running-entry",
	}
	targetStatus := map[string]string{
		matTest.ID:       "SHAKEOUT",
		leaseTest.ID:     "SHAKEOUT",
		superseded.ID:    "INITIALIZING",
		runningWorker.ID: "INITIALIZING",
	}
	for _, rec := range []*TestRecord{matTest, leaseTest, superseded, runningWorker} {
		if err := store.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest(%s): %v", rec.ID, err)
		}
		grantID := "grant-" + rec.ID
		granted, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
			TestID:                   rec.ID,
			RefKey:                   rec.RefKey,
			ProjectID:                proj.ID,
			StartTime:                now,
			TargetSlot:               1,
			GrantOwnerID:             term1.OwnerID,
			GrantGeneration:          term1.Generation,
			GrantID:                  grantID,
			ReservedVUsers:           5,
			WindowStartAt:            now,
			GlobalMaxConcurrentTests: 10,
		})
		if err != nil || !granted {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld(%s): granted=%v err=%v", rec.ID, granted, err)
		}
		loaded, err := store.GetTest(rec.ID)
		if err != nil {
			t.Fatalf("GetTest(%s): %v", rec.ID, err)
		}
		loaded.Status = targetStatus[rec.ID]
		accepted, err := store.SaveTestStartWithGrantAcceptance(loaded, workerLeaseName, term1.OwnerID, TestStartGrantAcceptance{
			GrantID:            grantID,
			ExpectedGeneration: term1.Generation,
		}, DefaultDeploymentLeaseName, "", "")
		if err != nil || !accepted {
			t.Fatalf("SaveTestStartWithGrantAcceptance(%s): accepted=%v err=%v", rec.ID, accepted, err)
		}
	}
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(runningWorker.ID, "RUNNING", nil, "", workerLeaseName, term1.OwnerID); err != nil || res != TestStatusTransitionUpdated {
		t.Fatalf("promote worker run to RUNNING = (%q, %v), want (%q, nil)", res, err, TestStatusTransitionUpdated)
	}

	endedAt := now.Add(time.Second)
	matRes, err := store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(
		matTest.ID, matTest.MaterializationKey, "FAILED", &endedAt, "premature reclaim",
		primaryLeaseName, term0.OwnerID, term0.Generation,
	)
	if err != nil || matRes != TestStatusTransitionFenced {
		t.Fatalf("live worker mat transition = (%q, %v), want (%q, nil)", matRes, err, TestStatusTransitionFenced)
	}
	leaseRes, err := store.UpdateTestStatusIfActiveAndLeaseHeld(
		leaseTest.ID, "FAILED", &endedAt, "premature reclaim", primaryLeaseName, term0.OwnerID,
	)
	if err != nil || leaseRes != TestStatusTransitionFenced {
		t.Fatalf("live worker lease transition = (%q, %v), want (%q, nil)", leaseRes, err, TestStatusTransitionFenced)
	}

	// A released (merely expired) worker term is NOT ended: its owner keeps
	// owner_id + generation and could still renew in place, so inside the
	// fence headroom the Primary's reclaim stays fenced (SO-65).
	if err := store.ReleaseSchedulerLease(workerLeaseName, term1.OwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease: %v", err)
	}
	matRes, err = store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(
		matTest.ID, matTest.MaterializationKey, "FAILED", &endedAt, "premature reclaim",
		primaryLeaseName, term0.OwnerID, term0.Generation,
	)
	if err != nil || matRes != TestStatusTransitionFenced {
		t.Fatalf("released-in-headroom worker mat transition = (%q, %v), want (%q, nil)", matRes, err, TestStatusTransitionFenced)
	}
	leaseRes, err = store.UpdateTestStatusIfActiveAndLeaseHeld(
		leaseTest.ID, "FAILED", &endedAt, "premature reclaim", primaryLeaseName, term0.OwnerID,
	)
	if err != nil || leaseRes != TestStatusTransitionFenced {
		t.Fatalf("released-in-headroom worker lease transition = (%q, %v), want (%q, nil)", leaseRes, err, TestStatusTransitionFenced)
	}

	// Past the fence headroom on the PostgreSQL clock the Primary's reclaim
	// ends the worker term itself (owner cleared, generation advanced) and
	// then reclaims matTest; leaseTest follows on the ended term.
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatalf("begin expire lease tx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL apexload.slot_aware = '1'`); err != nil {
		tx.Rollback()
		t.Fatalf("set slot_aware: %v", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE scheduler_leases SET expires_at = clock_timestamp() - interval '10 seconds' WHERE name = $1`,
		workerLeaseName,
	); err != nil {
		tx.Rollback()
		t.Fatalf("expire worker lease: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit expire lease tx: %v", err)
	}

	matRes, err = store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(
		matTest.ID, matTest.MaterializationKey, "FAILED", &endedAt, "orphaned worker shakeout",
		primaryLeaseName, term0.OwnerID, term0.Generation,
	)
	if err != nil || matRes != TestStatusTransitionUpdated {
		t.Fatalf("expired worker mat transition = (%q, %v), want (%q, nil)", matRes, err, TestStatusTransitionUpdated)
	}
	var endedOwner string
	var endedGen int64
	if err := store.db.QueryRow(`SELECT COALESCE(owner_id, ''), generation FROM scheduler_leases WHERE name = ?`, workerLeaseName).Scan(&endedOwner, &endedGen); err != nil {
		t.Fatalf("read ended worker lease: %v", err)
	}
	if endedOwner != "" || endedGen != int64(term1.Generation)+1 {
		t.Fatalf("worker term after reclaim = (owner %q, gen %d), want ended (\"\", %d)", endedOwner, endedGen, int64(term1.Generation)+1)
	}
	leaseRes, err = store.UpdateTestStatusIfActiveAndLeaseHeld(
		leaseTest.ID, "FAILED", &endedAt, "orphaned worker shakeout", primaryLeaseName, term0.OwnerID,
	)
	if err != nil || leaseRes != TestStatusTransitionUpdated {
		t.Fatalf("ended worker term lease transition = (%q, %v), want (%q, nil)", leaseRes, err, TestStatusTransitionUpdated)
	}

	// Acquire a new worker generation on slot 1 and ensure Primary can reclaim an older generation row.
	ok, term2, err := store.TryAcquireSchedulerLeaseTerm(workerLeaseName, "worker-reclaim-2", time.Now().UTC(), 2*time.Minute)
	if err != nil || !ok || term2.Generation <= term1.Generation {
		t.Fatalf("TryAcquireSchedulerLeaseTerm(worker-2): ok=%v term2=%+v err=%v", ok, term2, err)
	}
	leaseRes, err = store.UpdateTestStatusIfActiveAndLeaseHeld(
		superseded.ID, "FAILED", &endedAt, "superseded generation reclaim", primaryLeaseName, term0.OwnerID,
	)
	if err != nil || leaseRes != TestStatusTransitionUpdated {
		t.Fatalf("superseded gen lease reclaim = (%q, %v), want (%q, nil)", leaseRes, err, TestStatusTransitionUpdated)
	}
	// Primary must NEVER kill an in_window RUNNING run even when its slot generation was superseded (adoption preserves RUNNING runs).
	runningMatRes, err := store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld(
		runningWorker.ID, runningWorker.MaterializationKey, "FAILED", &endedAt, "must not reclaim RUNNING",
		primaryLeaseName, term0.OwnerID, term0.Generation,
	)
	if err != nil || runningMatRes != TestStatusTransitionFenced {
		t.Fatalf("Primary reclaim on RUNNING worker run (mat) = (%q, %v), want (%q, nil)", runningMatRes, err, TestStatusTransitionFenced)
	}
	runningLeaseRes, err := store.UpdateTestStatusIfActiveAndLeaseHeld(
		runningWorker.ID, "FAILED", &endedAt, "must not reclaim RUNNING", primaryLeaseName, term0.OwnerID,
	)
	if err != nil || runningLeaseRes != TestStatusTransitionFenced {
		t.Fatalf("Primary reclaim on RUNNING worker run (lease) = (%q, %v), want (%q, nil)", runningLeaseRes, err, TestStatusTransitionFenced)
	}
	runningUnchangedRes, err := store.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(
		runningWorker.ID, "RUNNING", nil, "", "", primaryLeaseName, term0.OwnerID,
	)
	if err != nil || runningUnchangedRes != TestStatusTransitionUnchanged {
		t.Fatalf("Primary idempotent RUNNING on worker run = (%q, %v), want (%q, nil)", runningUnchangedRes, err, TestStatusTransitionUnchanged)
	}
	emptiness, err := store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext: %v", err)
	}
	if emptiness.ActiveTests != 1 || emptiness.QuotaReservations != 1 {
		t.Fatalf("expected ActiveTests=1 QuotaReservations=1 (only live RUNNING test preserved) after Primary reclaim, got %+v", emptiness)
	}

	// Even when the worker lease is released and a worker-launched run is transitioned
	// directly to a terminal state still carrying in_window, UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary
	// must NOT overwrite error/summary or run terminal side effects via the pre-execution worker reclaim path.
	if err := store.ReleaseSchedulerLease(workerLeaseName, term2.OwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease(term2): %v", err)
	}
	txPostLaunch, err := store.db.Begin()
	if err != nil {
		t.Fatalf("begin post-launch setup tx: %v", err)
	}
	if _, err := txPostLaunch.Exec(`SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
		_ = txPostLaunch.Rollback()
		t.Fatalf("set_config apexload.slot_aware: %v", err)
	}
	if _, err := txPostLaunch.Exec(`UPDATE tests SET status = 'FAILED', error = 'worker-original-error' WHERE id = $1`, runningWorker.ID); err != nil {
		_ = txPostLaunch.Rollback()
		t.Fatalf("mark runningWorker FAILED in-window: %v", err)
	}
	if err := txPostLaunch.Commit(); err != nil {
		t.Fatalf("commit post-launch setup tx: %v", err)
	}
	matPostLaunchRes, err := store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(
		runningWorker.ID, runningWorker.MaterializationKey, "FAILED", &endedAt, "primary-must-not-overwrite", "",
		primaryLeaseName, term0.OwnerID, term0.Generation,
	)
	if err != nil || matPostLaunchRes != TestStatusTransitionUnchanged {
		t.Fatalf("Primary reclaim on post-launch terminal worker run (mat FAILED) = (%q, %v), want (%q, nil)", matPostLaunchRes, err, TestStatusTransitionUnchanged)
	}
	matPostLaunchAbortRes, err := store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(
		runningWorker.ID, runningWorker.MaterializationKey, "ABORTED", &endedAt, "primary-must-not-abort", "",
		primaryLeaseName, term0.OwnerID, term0.Generation,
	)
	if err != nil || matPostLaunchAbortRes != TestStatusTransitionFenced {
		t.Fatalf("Primary reclaim on post-launch terminal worker run (mat ABORTED) = (%q, %v), want (%q, nil)", matPostLaunchAbortRes, err, TestStatusTransitionFenced)
	}
	postRow, err := store.GetTest(runningWorker.ID)
	if err != nil || postRow == nil || postRow.Error != "worker-original-error" || postRow.PlacementState != "in_window" || postRow.Status != "FAILED" {
		t.Fatalf("expected post-launch row untouched (status='FAILED', error='worker-original-error', placement='in_window'), got %+v (err=%v)", postRow, err)
	}

	// Idempotent terminal retry on a placement_state='completed' worker-slot row must return Unchanged (not Fenced) for both worker slot 1 and Primary slot 0.
	if _, _, err := store.TryAcquireSchedulerLeaseTerm(workerLeaseName, term2.OwnerID+"-retry", time.Now().UTC(), 2*time.Minute); err != nil {
		t.Fatalf("re-acquire worker lease for completed retry check: %v", err)
	}
	txComp, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := txComp.Exec(`SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
		_ = txComp.Rollback()
		t.Fatal(err)
	}
	if _, err := txComp.Exec(`UPDATE tests SET placement_state = 'completed' WHERE id = $1`, runningWorker.ID); err != nil {
		_ = txComp.Rollback()
		t.Fatal(err)
	}
	if err := txComp.Commit(); err != nil {
		t.Fatal(err)
	}
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(runningWorker.ID, "FAILED", &endedAt, "worker-original-error", workerLeaseName, term2.OwnerID+"-retry"); err != nil || res != TestStatusTransitionUnchanged {
		t.Fatalf("completed worker retry (lease, slot 1) = (%q, %v), want %q", res, err, TestStatusTransitionUnchanged)
	}
	if res, err := store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(runningWorker.ID, runningWorker.MaterializationKey, "FAILED", &endedAt, "worker-original-error", "", primaryLeaseName, term0.OwnerID, term0.Generation); err != nil || res != TestStatusTransitionUnchanged {
		t.Fatalf("completed worker retry (mat, slot 0) = (%q, %v), want %q", res, err, TestStatusTransitionUnchanged)
	}
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(runningWorker.ID, "ABORTED", &endedAt, "wrong-terminal", workerLeaseName, term2.OwnerID+"-retry"); err != nil || res != TestStatusTransitionFenced {
		t.Fatalf("completed worker mismatched terminal status = (%q, %v), want %q", res, err, TestStatusTransitionFenced)
	}
}
