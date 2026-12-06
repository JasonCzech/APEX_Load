package storage

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestControllerScaleStateSQLiteSeedAndGuards(t *testing.T) {
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	state, err := store.GetControllerScaleStateContext(ctx)
	if err != nil {
		t.Fatalf("GetControllerScaleStateContext: %v", err)
	}
	if state.DesiredSlots != 1 || state.HeldDesiredReplicas != 0 || state.IsActive() {
		t.Fatalf("unexpected seeded state: %+v", state)
	}
	if len(state.DrainingSlots) != 0 || len(state.ManualDrainSlots) != 0 || len(state.RetiredSlots) != 0 {
		t.Fatalf("expected empty slot slices, got %+v", state)
	}

	ok, lease, err := store.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, "primary-owner", time.Now(), 30*time.Second)
	if err != nil || !ok {
		t.Fatalf("TryAcquireSchedulerLeaseTermContext: ok=%v err=%v", ok, err)
	}

	// Saving idle state under Primary lease works on SQLite.
	held, saved, err := store.SaveControllerScaleStateIfPrimaryLeaseHeld(ctx, lease.OwnerID, lease.Generation, ControllerScaleState{
		DesiredSlots: 1,
	})
	if err != nil || !held || saved.DesiredSlots != 1 {
		t.Fatalf("SaveControllerScaleStateIfPrimaryLeaseHeld(idle) = (%v, %+v, %v)", held, saved, err)
	}

	// Stale Primary generation returns held=false without mutating.
	held, _, err = store.SaveControllerScaleStateIfPrimaryLeaseHeld(ctx, lease.OwnerID, lease.Generation+99, ControllerScaleState{
		DesiredSlots: 1,
	})
	if err != nil || held {
		t.Fatalf("stale SaveControllerScaleStateIfPrimaryLeaseHeld = (%v, %v), want (false, nil)", held, err)
	}

	// Non-idle scale-out state is blocked on SQLite by trigger guard.
	_, _, err = store.SaveControllerScaleStateIfPrimaryLeaseHeld(ctx, lease.OwnerID, lease.Generation, ControllerScaleState{
		DesiredSlots: 2,
	})
	if err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Fatalf("expected SQLite slot guard error on desired_slots=2, got: %v", err)
	}

	// CheckWorkerSlotEmptinessContext validates slot bounds and reads empty state.
	if _, err := store.CheckWorkerSlotEmptinessContext(ctx, 0); err == nil {
		t.Fatalf("expected error for slot 0 emptiness check")
	}
	emptiness, err := store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(1): %v", err)
	}
	if !emptiness.WorkEmpty() || emptiness.LiveLease {
		t.Fatalf("expected empty worker slot 1 on fresh SQLite store, got %+v", emptiness)
	}
	if !(WorkerSlotEmptiness{Slot: 1, FleetPools: 2, ExecutionTargets: 1}).WorkEmpty() {
		t.Fatalf("static fleet pools / execution targets must not block WorkEmpty()")
	}
	if (WorkerSlotEmptiness{Slot: 1, ActiveTests: 1}).WorkEmpty() ||
		(WorkerSlotEmptiness{Slot: 1, PendingGrants: 1}).WorkEmpty() ||
		(WorkerSlotEmptiness{Slot: 1, PendingArchives: 1}).WorkEmpty() ||
		(WorkerSlotEmptiness{Slot: 1, ActiveSessions: 1}).WorkEmpty() ||
		(WorkerSlotEmptiness{Slot: 1, OpenLiveTables: 1}).WorkEmpty() {
		t.Fatalf("runtime work fields must keep WorkEmpty() false")
	}
}
