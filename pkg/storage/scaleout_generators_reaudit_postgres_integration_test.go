//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestPostgresLiveExecutionLeaseGenerationsSkipsDeadLineages: SO-55 decides by
// the live execution lease rows; released and expired rows are dead lineages.
func TestPostgresLiveExecutionLeaseGenerationsSkipsDeadLineages(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "so55_live_leases")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC()
	if ok, _, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "so55-primary", now, 2*time.Minute); err != nil || !ok {
		t.Fatalf("acquire slot 0: %v %v", ok, err)
	}
	slot1, _ := ExecutionLeaseNameForSlot(1)
	slot2, _ := ExecutionLeaseNameForSlot(2)
	ok, term1, err := s.TryAcquireSchedulerLeaseTerm(slot1, "so55-worker-1", now, 2*time.Minute)
	if err != nil || !ok {
		t.Fatalf("acquire slot 1: %v %v", ok, err)
	}
	if ok, _, err := s.TryAcquireSchedulerLeaseTerm(slot2, "so55-worker-2", now, 2*time.Minute); err != nil || !ok {
		t.Fatalf("acquire slot 2: %v %v", ok, err)
	}
	if err := s.ReleaseSchedulerLease(slot2, "so55-worker-2"); err != nil {
		t.Fatalf("release slot 2: %v", err)
	}
	// Unrelated lease rows are never execution lineages.
	if ok, _, err := s.TryAcquireSchedulerLeaseTerm("scenario-scheduler", "sched", now, 2*time.Minute); err != nil || !ok {
		t.Fatalf("acquire scenario-scheduler: %v %v", ok, err)
	}
	live, err := s.LiveExecutionLeaseGenerationsContext(ctx)
	if err != nil {
		t.Fatalf("LiveExecutionLeaseGenerationsContext: %v", err)
	}
	got := map[string]uint64{}
	for _, row := range live {
		got[row.Name] = row.Generation
	}
	if len(got) != 2 || got[ExecutionLeaseName] == 0 || got[slot1] != term1.Generation {
		t.Fatalf("live execution leases = %v, want slot 0 and slot 1 (gen %d) only", got, term1.Generation)
	}
	expireTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := expireTx.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
		_ = expireTx.Rollback()
		t.Fatalf("slot-aware session: %v", err)
	}
	if _, err := expireTx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - INTERVAL '1 second' WHERE name = ?`, slot1); err != nil {
		_ = expireTx.Rollback()
		t.Fatalf("expire slot 1: %v", err)
	}
	if err := expireTx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	live, err = s.LiveExecutionLeaseGenerationsContext(ctx)
	if err != nil || len(live) != 1 || live[0].Name != ExecutionLeaseName {
		t.Fatalf("after slot 1 expired live = %+v err=%v, want slot 0 only", live, err)
	}
}

// TestPostgresSO57RebindToSlot0AdvancesOnlyWhenSafe: returning a pool to slot
// 0 advances slot 0 past the source slot's generation inside the
// primary-fenced transaction, keeps the holder's owner token, refuses (409
// class) while slot 0 has a load-generating run the in-place advance would
// fence, and leaves slot 0's generation alone when it already outranks the
// source.
func TestPostgresSO57RebindToSlot0AdvancesOnlyWhenSafe(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "so57_slot0_rebind")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	ok, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "so57-primary", now, 2*time.Minute)
	if err != nil || !ok {
		t.Fatalf("acquire slot 0: %v %v", ok, err)
	}
	slot1, _ := ExecutionLeaseNameForSlot(1)
	ok, term1, err := s.TryAcquireSchedulerLeaseTerm(slot1, "so57-worker-1", now, 2*time.Minute)
	if err != nil || !ok {
		t.Fatalf("acquire slot 1: %v %v", ok, err)
	}
	if term1.Generation <= term0.Generation {
		t.Fatalf("worker slot generation %d should start above slot 0's %d", term1.Generation, term0.Generation)
	}
	newPool := func(id string) *FleetPool {
		pool := &FleetPool{ID: id, Name: id, CloudProvider: "static", ExecutionSlot: 1, Status: "active", CreatedAt: now, UpdatedAt: now}
		if held, err := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, pool, nil); err != nil || !held {
			t.Fatalf("create pool %s: held=%v err=%v", id, held, err)
		}
		return pool
	}
	poolA := newPool("so57-pool-a")
	poolB := newPool("so57-pool-b")

	running := &TestRecord{ID: "so57-run-s0", ProjectID: DefaultProjectID, Name: "so57", Status: "RUNNING", StartTime: now, Groups: []any{}, ExecutionSlot: 0, ExecutionGeneration: term0.Generation}
	if err := s.SaveTest(running); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	held, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolA.ID, 0, nil, term0.OwnerID, term0.Generation)
	if !held || !errors.Is(err, ErrFleetPoolRebindPoolBusy) {
		t.Fatalf("rebind 1 -> busy slot 0 = (%v, %v), want (true, ErrFleetPoolRebindPoolBusy)", held, err)
	}
	// The operator learns why and what to do (review LOW-5).
	for _, want := range []string{"slot 0", "1 active run(s)", "from slot 1", "retry the move"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("busy-slot-0 refusal %q must mention %q", err.Error(), want)
		}
	}
	s0, _, err := s.SchedulerLeaseStateContext(ctx, ExecutionLeaseName)
	if err != nil || s0.Generation != term0.Generation || s0.OwnerID != term0.OwnerID {
		t.Fatalf("refused rebind changed slot 0 lease: %+v err=%v", s0, err)
	}
	if pool, err := s.GetFleetPool(poolA.ID); err != nil || pool.ExecutionSlot != 1 {
		t.Fatalf("refused rebind moved the pool: %+v err=%v", pool, err)
	}

	completedAt := now.Add(time.Second)
	running.Status, running.EndTime = "COMPLETE", &completedAt
	if err := s.SaveTest(running); err != nil {
		t.Fatalf("complete run: %v", err)
	}
	if held, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolA.ID, 0, nil, term0.OwnerID, term0.Generation); !held || err != nil {
		t.Fatalf("rebind 1 -> idle slot 0 = (%v, %v), want (true, nil)", held, err)
	}
	s0, _, err = s.SchedulerLeaseStateContext(ctx, ExecutionLeaseName)
	if err != nil || s0.OwnerID != term0.OwnerID || s0.Generation <= term1.Generation {
		t.Fatalf("slot 0 after rebind = %+v err=%v, want owner %q and generation > %d", s0, err, term0.OwnerID, term1.Generation)
	}
	advanced := s0.Generation

	// Slot 0 now outranks slot 1: moving pool B needs no advance, so a busy
	// slot 0 accepts it and keeps its generation.
	running2 := &TestRecord{ID: "so57-run-s0-2", ProjectID: DefaultProjectID, Name: "so57-2", Status: "RUNNING", StartTime: now, Groups: []any{}, ExecutionSlot: 0, ExecutionGeneration: advanced}
	if err := s.SaveTest(running2); err != nil {
		t.Fatalf("SaveTest 2: %v", err)
	}
	if held, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, poolB.ID, 0, nil, term0.OwnerID, advanced); !held || err != nil {
		t.Fatalf("rebind 1 -> slot 0 already above = (%v, %v), want (true, nil)", held, err)
	}
	s0, _, err = s.SchedulerLeaseStateContext(ctx, ExecutionLeaseName)
	if err != nil || s0.Generation != advanced {
		t.Fatalf("slot 0 generation changed to %d (want %d) though it already outranked the source; err=%v", s0.Generation, advanced, err)
	}
}
