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

func TestSlotAwareLeaseQueryAndFinishedProvisioningRequests(t *testing.T) {
	if !slotAwareLeaseFromContext(context.Background()) {
		t.Fatal("default slotAwareLeaseFromContext must be true")
	}
	if slotAwareLeaseFromContext(WithSlotAwareLease(context.Background(), false)) {
		t.Fatal("WithSlotAwareLease(false) must return false")
	}
	if !slotAwareLeaseFromContext(WithSlotAwareLease(context.Background(), true)) {
		t.Fatal("WithSlotAwareLease(true) must return true")
	}

	qTrue := postgresSchedulerLeaseUpsertQuery(true)
	qFalse := postgresSchedulerLeaseUpsertQuery(false)
	if !strings.Contains(qTrue, "set_config('apexload.slot_aware', '1', true) = '1'") {
		t.Fatalf("slotAware=true query missing '1': %s", qTrue)
	}
	if !strings.Contains(qFalse, "set_config('apexload.slot_aware', '0', true) = '0'") || strings.Contains(qFalse, "'1'") {
		t.Fatalf("slotAware=false query did not switch to '0': %s", qFalse)
	}
	if strings.Count(qTrue, "?") != strings.Count(qFalse, "?") {
		t.Fatalf("placeholder mismatch: true=%d false=%d", strings.Count(qTrue, "?"), strings.Count(qFalse, "?"))
	}

	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	// Seed worker-slot provisioning_requests rows on this isolated :memory:
	// test store to verify the finished-status predicate in SQLite as well.
	if _, err := store.db.Exec(`DROP TRIGGER IF EXISTS apexload_provisioning_requests_slot_guard_insert`); err != nil {
		t.Fatalf("drop SQLite test trigger: %v", err)
	}

	now := time.Now().UTC()
	insertReq := func(id, status string) {
		t.Helper()
		_, execErr := store.db.Exec(`INSERT INTO provisioning_requests (
				id, revision, attempt_token, fleet_pool_id, project_id, status, desired_count,
				observed_count, ready_count, pending_count, draining_count, failed_count,
				execution_slot, created_at, updated_at, completed_at)
			VALUES (?, 1, ?, 'pool-1', ?, ?, 1, 1, 1, 0, 0, 0, 1, ?, ?, ?)`,
			id, id+"-tok", DefaultProjectID, status, now, now, now)
		if execErr != nil {
			t.Fatalf("insert provisioning_requests(%s,%s): %v", id, status, execErr)
		}
	}

	ctx := context.Background()
	for i, status := range []string{"success", "failed", "not_configured", "cancelled", "timed_out"} {
		insertReq(strings.ReplaceAll(status, "_", "-")+"-"+string(rune('a'+i)), status)
	}
	emptiness, err := store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext: %v", err)
	}
	if emptiness.ProvisioningReqs != 0 || !emptiness.WorkEmpty() {
		t.Fatalf("finished provisioning_requests must not block emptiness: %+v", emptiness)
	}
	blockers, err := store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext: %v", err)
	}
	if blockers.ActiveWorkerCapacityIntents || blockers.Any() {
		t.Fatalf("finished provisioning_requests must not block scale-out disable: %+v", blockers)
	}

	insertReq("active-prov-1", "pending")
	emptiness, err = store.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(active): %v", err)
	}
	if emptiness.ProvisioningReqs != 1 || emptiness.WorkEmpty() {
		t.Fatalf("active provisioning_requests must block emptiness: %+v", emptiness)
	}
	blockers, err = store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext(active): %v", err)
	}
	if !blockers.ActiveWorkerCapacityIntents || !blockers.Any() {
		t.Fatalf("active provisioning_requests must block scale-out disable: %+v", blockers)
	}
}

func TestSchedulerLeaseSlotAwareContextHonored(t *testing.T) {
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctxFalse := WithSlotAwareLease(context.Background(), false)
	acquired, lease, err := store.TryAcquireSchedulerLeaseTermContext(ctxFalse, ExecutionLeaseName, "owner-non-scaleout", time.Time{}, 10*time.Second)
	if err != nil || !acquired || lease == nil {
		t.Fatalf("acquire slotAware=false = (%v, %+v, %v)", acquired, lease, err)
	}
	if lease.SlotAware {
		t.Fatalf("expected lease.SlotAware=false when WithSlotAwareLease(ctx, false), got true")
	}
	var storedSlotAware int
	if err := store.db.QueryRow(`SELECT COALESCE(slot_aware, 0) FROM scheduler_leases WHERE name = ?`, ExecutionLeaseName).Scan(&storedSlotAware); err != nil {
		t.Fatalf("read stored slot_aware: %v", err)
	}
	if storedSlotAware != 0 {
		t.Fatalf("stored slot_aware after false acquire = %d, want 0", storedSlotAware)
	}
	if err := store.ReleaseSchedulerLeaseContext(ctxFalse, ExecutionLeaseName, "owner-non-scaleout"); err != nil {
		t.Fatalf("ReleaseSchedulerLeaseContext: %v", err)
	}

	ctxTrue := WithSlotAwareLease(context.Background(), true)
	acquired, lease, err = store.TryAcquireSchedulerLeaseTermContext(ctxTrue, ExecutionLeaseName, "owner-scaleout", time.Time{}, 10*time.Second)
	if err != nil || !acquired || lease == nil {
		t.Fatalf("acquire slotAware=true = (%v, %+v, %v)", acquired, lease, err)
	}
	if !lease.SlotAware {
		t.Fatalf("expected lease.SlotAware=true when WithSlotAwareLease(ctx, true), got false")
	}
}
