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
