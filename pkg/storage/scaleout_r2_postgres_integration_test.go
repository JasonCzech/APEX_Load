//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// TestR2PostgresWorkerLeaseDecoupledFromSlot0RowLock verifies SO-09: while a
// transaction holds `scheduler_leases WHERE name = 'controller-execution-leader' FOR UPDATE`,
// worker slots 1 and 2 can acquire and renew their leases concurrently via
// controller_slot_guard_state FOR SHARE without blocking on slot 0.
func TestR2PostgresWorkerLeaseDecoupledFromSlot0RowLock(t *testing.T) {
	pg, scopedURL := newPostgresTestStore(t, "r2_worker_lease_decoupled")
	s := pg.SQLiteStore
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	ctx := context.Background()

	heldP, termP, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "r2-primary-0", time.Now().UTC(), 2*time.Minute)
	if err != nil || !heldP {
		t.Fatalf("acquire slot 0: held=%v err=%v", heldP, err)
	}
	defer func() { _ = s.ReleaseSchedulerLease(ExecutionLeaseName, termP.OwnerID) }()

	// Hold an exclusive FOR UPDATE lock on the slot-0 lease row.
	holdTx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin holdTx: %v", err)
	}
	defer func() { _ = holdTx.Rollback() }()
	var lockedOwner string
	if err := holdTx.QueryRowContext(ctx, `SELECT owner_id FROM scheduler_leases WHERE name = $1 FOR UPDATE`, ExecutionLeaseName).Scan(&lockedOwner); err != nil {
		t.Fatalf("lock slot 0 row FOR UPDATE: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, tc := range []struct {
		slot  int
		owner string
	}{
		{slot: 1, owner: "r2-worker-1"},
		{slot: 2, owner: "r2-worker-2"},
	} {
		wg.Add(1)
		go func(slot int, owner string) {
			defer wg.Done()
			leaseName, err := ExecutionLeaseNameForSlot(slot)
			if err != nil {
				errs <- err
				return
			}
			attemptCtx, cancel := context.WithTimeout(WithSlotAwareLease(ctx, true), 2*time.Second)
			defer cancel()
			start := time.Now()
			acquired, term, err := s.TryAcquireSchedulerLeaseTermContext(attemptCtx, leaseName, owner, time.Now().UTC(), time.Minute)
			if err != nil || !acquired || term == nil {
				errs <- errors.New("worker initial acquire failed while slot 0 row locked")
				return
			}
			// Renew under the same held lock.
			renewed, _, err := s.TryAcquireSchedulerLeaseTermContext(attemptCtx, leaseName, owner, time.Now().UTC(), time.Minute)
			if err != nil || !renewed {
				errs <- errors.New("worker renewal failed while slot 0 row locked")
				return
			}
			if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
				errs <- errors.New("worker lease acquire+renew blocked unexpectedly long on slot 0 lock")
			}
		}(tc.slot, tc.owner)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	_ = holdTx.Rollback()

	// Non-slot-aware slot-0 acquisition must still be refused while worker leases exist.
	rawLeaseSQL := `INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation)
		VALUES ($1, $2, clock_timestamp(), clock_timestamp() + INTERVAL '1 minute', clock_timestamp(), 1)
		ON CONFLICT (name) DO UPDATE SET owner_id = EXCLUDED.owner_id, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at, generation = scheduler_leases.generation + 1`
	if _, rawErr := rawDB.ExecContext(ctx, rawLeaseSQL, ExecutionLeaseName, "raw-non-slot-aware"); rawErr == nil {
		t.Fatal("raw non-slot-aware slot-0 write succeeded while active worker leases existed")
	}
	_ = s.ReleaseSchedulerLease("controller-execution-slot-1", "r2-worker-1")
	_ = s.ReleaseSchedulerLease("controller-execution-slot-2", "r2-worker-2")
}

// TestR2PostgresSavepointRollbackRedeclaresSlotAwareness verifies SO-26:
// rolling back to a SAVEPOINT resets tx.slotAwareDeclared so the subsequent
// slot-guarded retry re-declares apexload.slot_aware = '1'.
func TestR2PostgresSavepointRollbackRedeclaresSlotAwareness(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "r2_savepoint_slot_aware")
	s := pg.SQLiteStore
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.SaveTest(&TestRecord{
		ID:          "r2-savepoint-test",
		ProjectID:   DefaultProjectID,
		Name:        "SO-26 Savepoint Test",
		Status:      "COMPLETE",
		StartTime:   now,
		TotalVUsers: 1,
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if ok, err := s.SetTestExecutionSlot(ctx, "r2-savepoint-test", 1); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot: ok=%v err=%v", ok, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE tests SET placement_state = 'unbound' WHERE id = ? AND set_config('apexload.slot_aware', '1', true) = '1'`, "r2-savepoint-test"); err != nil {
		t.Fatalf("reset placement_state to unbound: %v", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SAVEPOINT r2_sp`); err != nil {
		t.Fatalf("SAVEPOINT: %v", err)
	}
	// First slot-guarded DML inside savepoint sets tx.slotAwareDeclared = true.
	if _, err := tx.ExecContext(ctx, `UPDATE tests SET name = ? WHERE id = ?`, "Inside savepoint", "r2-savepoint-test"); err != nil {
		t.Fatalf("update inside savepoint: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT r2_sp`); err != nil {
		t.Fatalf("ROLLBACK TO SAVEPOINT: %v", err)
	}
	if tx.slotAwareDeclared {
		t.Fatal("tx.slotAwareDeclared remained true after ROLLBACK TO SAVEPOINT")
	}
	// Retry touching a worker-slot row must re-declare slot awareness and succeed.
	if _, err := tx.ExecContext(ctx, `UPDATE tests SET name = ? WHERE id = ?`, "After savepoint rollback", "r2-savepoint-test"); err != nil {
		t.Fatalf("slot-guarded write after savepoint rollback failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
}

func TestR2PostgresControllerScaleStateRevisionAndCAS(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "r2_scale_state_cas")
	checkR2ControllerScaleStateRevisionAndCAS(t, pg.SQLiteStore, context.Background())
}
