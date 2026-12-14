//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

// remainderLockRow holds a row lock in its own transaction until release is
// called, standing in for another controller's long write.
func remainderLockRow(t *testing.T, s *SQLiteStore, query string, arg any) (release func()) {
	t.Helper()
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	var got string
	if err := tx.QueryRowContext(context.Background(), query, arg).Scan(&got); err != nil {
		_ = tx.Rollback()
		t.Fatalf("lock row: %v", err)
	}
	released := false
	release = func() {
		if !released {
			released = true
			_ = tx.Rollback()
		}
	}
	t.Cleanup(release)
	return release
}

// remainderWithin runs fn and fails the test (releasing the lock first so fn
// can finish) when it does not return within 5 s.
func remainderWithin(t *testing.T, what string, release func(), fn func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		if err != nil {
			release()
			t.Fatalf("%s: %v", what, err)
		}
	case <-time.After(5 * time.Second):
		release()
		<-done
		t.Fatalf("%s blocked on a lock it must not take", what)
	}
}

// TestPostgresUnfencedPoolAndTargetWritesSkipSlot0Lease (ledger 4.4
// generator Low): the unfenced writes scale-out off uses (creating a pool or
// an execution target, and updating a target without a slot change) take no
// lock on slot 0's lease row. With scale-out off every pool and target is on
// slot 0 and these writes were lease-free before scale-out (invariant 9). The
// fenced variants (scale-out on) still lock it through the Primary fence.
func TestPostgresUnfencedPoolAndTargetWritesSkipSlot0Lease(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "remainder_slot0_lock")
	s := pg.SQLiteStore
	now := time.Now().UTC().Truncate(time.Microsecond)
	if acquired, _, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "rem-primary", now, 2*time.Minute); err != nil || !acquired {
		t.Fatalf("acquire slot 0: %v %v", acquired, err)
	}
	release := remainderLockRow(t, s, `SELECT owner_id FROM scheduler_leases WHERE name = ? FOR UPDATE`, ExecutionLeaseName)

	remainderWithin(t, "pool create on slot 0", release, func() error {
		return s.CreateFleetPoolWithMembers(&FleetPool{ID: "rem-pool-s0", Name: "rem-pool-s0", CloudProvider: "static", Status: "active"},
			[]*FleetPoolMember{{ID: "rem-m-s0", PoolID: "rem-pool-s0", GeneratorID: "rem-g-s0", Target: "10.97.0.1:9090", Status: "ready", JoinedAt: now}})
	})
	target := &ExecutionTarget{
		ID: "rem-et-s0", Name: "rem-et-s0", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.97.0.2:9090"}},
	}
	remainderWithin(t, "execution target create on slot 0", release, func() error { return s.CreateExecutionTarget(target) })
	remainderWithin(t, "execution target update without a slot change", release, func() error {
		target.Description = "renamed"
		updated, err := s.UpdateExecutionTargetIfUnchanged(target, target.UpdatedAt)
		if err == nil && !updated {
			err = errors.New("not updated")
		}
		return err
	})
}

// TestPostgresRebindBetweenIdleSlotsIgnoresBusySlots (SO-20/SO-57 remainder,
// ledger 4.4 generator Low): moving a pool, or a static execution target,
// between two idle worker slots neither reads nor locks the runs of another,
// busy slot. Before, every non-terminal test row was locked while the lease
// locks were held, so a busy slot's long write stalled the move (and the
// move stalled that slot's lease renewals).
func TestPostgresRebindBetweenIdleSlotsIgnoresBusySlots(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "remainder_rebind_scope")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	acquired, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "rem-primary", now, 2*time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquire slot 0: %v %v", acquired, err)
	}
	for _, slot := range []int{1, 2, 3} {
		name, _ := ExecutionLeaseNameForSlot(slot)
		if ok, _, err := s.TryAcquireSchedulerLeaseTerm(name, "rem-worker", now, 2*time.Minute); err != nil || !ok {
			t.Fatalf("acquire slot %d: %v %v", slot, ok, err)
		}
	}
	pool := &FleetPool{ID: "rem-pool-s1", Name: "rem-pool-s1", CloudProvider: "static", ExecutionSlot: 1, Status: "active", CreatedAt: now, UpdatedAt: now}
	if held, err := s.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, pool,
		[]*FleetPoolMember{{ID: "rem-m-s1", PoolID: pool.ID, GeneratorID: "rem-g-s1", Target: "10.97.1.1:9090", Status: "ready", JoinedAt: now}}); err != nil || !held {
		t.Fatalf("create slot 1 pool: %v %v", held, err)
	}
	target := &ExecutionTarget{
		ID: "rem-et-s1", Name: "rem-et-s1", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		ExecutionSlot: 1, Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.97.1.2:9090"}},
	}
	if held, err := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, target); err != nil || !held {
		t.Fatalf("create slot 1 target: %v %v", held, err)
	}
	busy := &TestRecord{ID: "rem-busy-s3", ProjectID: DefaultProjectID, Name: "busy slot 3", Status: "RUNNING", StartTime: now, Groups: []any{}, ExecutionSlot: 3}
	if err := s.SaveTest(busy); err != nil {
		t.Fatalf("save slot 3 run: %v", err)
	}
	release := remainderLockRow(t, s, `SELECT id FROM tests WHERE id = ? FOR UPDATE`, busy.ID)

	remainderWithin(t, "pool rebind slot 1 -> 2 while slot 3 is busy", release, func() error {
		held, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, pool.ID, 2, nil, term0.OwnerID, term0.Generation)
		if err == nil && !held {
			err = errors.New("primary lease not held")
		}
		return err
	})
	remainderWithin(t, "execution target slot change 1 -> 2 while slot 3 is busy", release, func() error {
		current, err := s.GetExecutionTarget(target.ID)
		if err != nil {
			return err
		}
		current.ExecutionSlot = 2
		held, updated, err := s.UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, current, current.UpdatedAt)
		if err == nil && (!held || !updated) {
			err = errors.New("not updated")
		}
		return err
	})
	var slot int
	if err := s.db.QueryRowContext(ctx, `SELECT execution_slot FROM fleet_pools WHERE id = ?`, pool.ID).Scan(&slot); err != nil || slot != 2 {
		t.Fatalf("pool slot = %d (%v), want 2", slot, err)
	}
}

// TestPostgresExecutionTargetSlotChangeWaitsForUnpooledRuns (SO-41): an
// unpooled run uses every configured target of its slot, so a static
// execution target cannot leave the slot while one is active there.
func TestPostgresExecutionTargetSlotChangeWaitsForUnpooledRuns(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "remainder_target_unpooled")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	acquired, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "rem-primary", now, 2*time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquire slot 0: %v %v", acquired, err)
	}
	target := &ExecutionTarget{
		ID: "rem-et-unpooled", Name: "rem-et-unpooled", Kind: ExecutionTargetStatic, Region: "local",
		ConnectivityMode: ConnectivityDirect, StandingOwner: CapacityOwnerApex, BurstOwner: CapacityOwnerDisabled, ArchiveMode: ArchiveModeControllerPull,
		Status: "active", Static: &StaticExecutionTargetSpec{Targets: []string{"10.97.2.1:9090"}},
	}
	if held, err := s.CreateExecutionTargetIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, target); err != nil || !held {
		t.Fatalf("create target: %v %v", held, err)
	}
	run := &TestRecord{ID: "rem-unpooled-s0", ProjectID: DefaultProjectID, Name: "unpooled", Status: "RUNNING", StartTime: now, Groups: []any{}, ExecutionGeneration: term0.Generation}
	if err := s.SaveTest(run); err != nil {
		t.Fatalf("save run: %v", err)
	}
	move := func() (bool, error) {
		current, err := s.GetExecutionTarget(target.ID)
		if err != nil {
			return false, err
		}
		current.ExecutionSlot = 1
		_, updated, err := s.UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, current, current.UpdatedAt)
		return updated, err
	}
	if updated, err := move(); updated || !errors.Is(err, ErrFleetPoolRebindPoolBusy) {
		t.Fatalf("SO-41 target slot change with an unpooled run on its slot = (%v, %v), want ErrFleetPoolRebindPoolBusy", updated, err)
	}
	run.Status = "COMPLETE"
	ended := now.Add(time.Second)
	run.EndTime = &ended
	if err := s.SaveTest(run); err != nil {
		t.Fatalf("complete run: %v", err)
	}
	if updated, err := move(); !updated || err != nil {
		t.Fatalf("target slot change once slot 0 is idle = (%v, %v)", updated, err)
	}
	var slot int
	if err := s.db.QueryRowContext(ctx, `SELECT execution_slot FROM execution_targets WHERE id = ?`, target.ID).Scan(&slot); err != nil && !errors.Is(err, sql.ErrNoRows) || slot != 1 {
		t.Fatalf("target slot = %d (%v), want 1", slot, err)
	}
}
