package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// M1: runs started with scale-out off carry no quota ledger row; the slot-0
// backfill writes it (admission figure first, else the stored workload's
// ceiling), idempotently and only under the slot-0 term, skips a run whose
// row cannot be written, and a scale-out slot-0 start (and, on PostgreSQL, a
// worker grant) then counts it.
func TestSlotZeroQuotaLedgerBackfillSQLite(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "m1-backfill.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	runSlotZeroQuotaLedgerBackfillScenario(t, s, false, func(t *testing.T) {
		if _, err := s.db.ExecContext(context.Background(), `CREATE TRIGGER m1_backfill_fail_one BEFORE INSERT ON test_quota_reservations
			WHEN NEW.test_id = '`+slotZeroBackfillFailingRunID+`' BEGIN SELECT RAISE(ABORT, 'm1 injected failure'); END`); err != nil {
			t.Fatalf("install the failing-insert trigger: %v", err)
		}
	})
}

// slotZeroBackfillFailingRunID names the run whose ledger insert a test
// trigger refuses.
const slotZeroBackfillFailingRunID = "t-m1-bad"

func runSlotZeroQuotaLedgerBackfillScenario(t *testing.T, s *SQLiteStore, workerGrant bool, installFailingInsert func(*testing.T)) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	const projID = "proj-m1-backfill"
	if err := s.SaveProject(&Project{ID: projID, Name: "M1 backfill", Settings: ProjectSettings{MaxVUsers: 10, MaxConcurrentTests: 5}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	heldP, termP, err := s.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, "m1-primary/n0/1", now, 2*time.Minute)
	if err != nil || !heldP {
		t.Fatalf("acquire slot 0: held=%v err=%v", heldP, err)
	}
	defer func() { _ = s.ReleaseSchedulerLease(ExecutionLeaseName, termP.OwnerID) }()
	newRecord := func(id string, vusers int) *TestRecord {
		return &TestRecord{
			ID: id, RefKey: "ref-" + id, ProjectID: projID, Name: id, Status: "PENDING", StartTime: now,
			TotalVUsers: vusers, Duration: 60, Groups: []any{map[string]any{"name": "g1", "vusers": vusers}},
			ExecutionGeneration: termP.Generation,
		}
	}
	noRow := func(id, label string) {
		t.Helper()
		if q, qErr := s.GetTestQuotaReservation(ctx, id); !errors.Is(qErr, sql.ErrNoRows) {
			t.Fatalf("%s: ledger row of %s = (%+v, %v), want none", label, id, q, qErr)
		}
	}
	placement := func(id string) string {
		t.Helper()
		var state string
		if err := s.db.QueryRowContext(ctx, `SELECT placement_state FROM tests WHERE id = ?`, id).Scan(&state); err != nil {
			t.Fatalf("placement of %s: %v", id, err)
		}
		return state
	}
	// Runs started with scale-out off (t-m1-b by a single controller, with
	// no execution lease; both starts set placement 'in_window'), and one
	// still pending.
	for _, run := range []struct {
		id     string
		vusers int
	}{{"t-m1-a", 6}, {"t-m1-b", 2}, {slotZeroBackfillFailingRunID, 1}} {
		rec := newRecord(run.id, run.vusers)
		if err := s.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest(%s): %v", run.id, err)
		}
		rec.Status, rec.SkipQuotaLedgerOnStart = "INITIALIZING", true
		if run.id == "t-m1-b" {
			if sErr := s.SaveTestStartIfNoDeploymentLease(rec, DefaultDeploymentLeaseName, "", ""); sErr != nil {
				t.Fatalf("unfenced scale-out off start of %s: %v", run.id, sErr)
			}
		} else if saved, sErr := s.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(rec, ExecutionLeaseName, termP.OwnerID, DefaultDeploymentLeaseName, "", ""); sErr != nil || !saved {
			t.Fatalf("scale-out off start of %s: saved=%v err=%v", run.id, saved, sErr)
		}
		noRow(run.id, "scale-out off start")
		if got := placement(run.id); got != "in_window" {
			t.Fatalf("placement of %s after a scale-out off start = %q, want in_window", run.id, got)
		}
	}
	if err := s.SaveTest(newRecord("t-m1-pending", 2)); err != nil {
		t.Fatalf("SaveTest(pending): %v", err)
	}
	// Legacy safety net: a running row left 'unbound' outside the standard
	// save paths is backfilled too.
	if err := s.SaveTest(newRecord("t-m1-legacy", 1)); err != nil {
		t.Fatalf("SaveTest(legacy): %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE tests SET status = 'RUNNING', placement_state = 'unbound', execution_slot = 0 WHERE id = ?`, "t-m1-legacy"); err != nil {
		t.Fatalf("write the legacy unbound running row: %v", err)
	}
	if got := placement("t-m1-legacy"); got != "unbound" {
		t.Fatalf("fixture: legacy placement = %q, want unbound", got)
	}
	installFailingInsert(t)

	// Another term writes nothing.
	if held, n, bErr := s.BackfillSlotZeroQuotaReservationsIfLeaseHeld(ctx, termP.OwnerID, termP.Generation+1, nil); held || n != 0 || bErr != nil {
		t.Fatalf("backfill under a stale term = (%v, %d, %v), want (false, 0, nil)", held, n, bErr)
	}
	noRow("t-m1-a", "stale-term backfill")

	// t-m1-a was admitted on 7 VUsers; t-m1-b and t-m1-legacy reserve their
	// stored ceilings; t-m1-bad's insert fails and is skipped, not fatal.
	held, n, err := s.BackfillSlotZeroQuotaReservationsIfLeaseHeld(ctx, termP.OwnerID, termP.Generation, map[string]int{"t-m1-a": 7})
	if err != nil || !held || n != 3 {
		t.Fatalf("backfill = (%v, %d, %v), want (true, 3, nil)", held, n, err)
	}
	expect := func(id string, want int) {
		t.Helper()
		q, qErr := s.GetTestQuotaReservation(ctx, id)
		if qErr != nil || q.ReservedVUsers != want || q.ExecutionSlot != 0 || q.State != "active" || q.ProjectID != projID {
			t.Fatalf("ledger row of %s = (%+v, %v), want an active slot-0 row of %d VUsers", id, q, qErr, want)
		}
		if rec, gErr := s.GetTest(id); gErr != nil || rec.ReservedVUsers != want {
			t.Fatalf("tests.reserved_vusers of %s = (%+v, %v), want %d", id, rec, gErr, want)
		}
	}
	expect("t-m1-a", 7)
	expect("t-m1-b", 2)
	expect("t-m1-legacy", 1)
	noRow("t-m1-pending", "backfill")
	noRow(slotZeroBackfillFailingRunID, "backfill with a failing insert")
	if rec, err := s.GetTest(slotZeroBackfillFailingRunID); err != nil || rec.ReservedVUsers != 0 {
		t.Fatalf("skipped run tests.reserved_vusers = (%+v, %v), want 0", rec, err)
	}

	// Idempotent: an existing row is never changed.
	if held, n, bErr := s.BackfillSlotZeroQuotaReservationsIfLeaseHeld(ctx, termP.OwnerID, termP.Generation, map[string]int{"t-m1-a": 9}); bErr != nil || !held || n != 0 {
		t.Fatalf("second backfill = (%v, %d, %v), want (true, 0, nil)", held, n, bErr)
	}
	expect("t-m1-a", 7)

	// The project now holds 10 of 10 VUsers in the ledger.
	next := newRecord("t-m1-next", 1)
	if err := s.SaveTest(next); err != nil {
		t.Fatalf("SaveTest(next): %v", err)
	}
	next.Status, next.EnforceQuotaOnStart = "INITIALIZING", true
	if _, sErr := s.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(next, ExecutionLeaseName, termP.OwnerID, DefaultDeploymentLeaseName, "", ""); !errors.Is(sErr, ErrTestQuotaExceeded) {
		t.Fatalf("scale-out slot-0 start past the backfilled runs = %v, want ErrTestQuotaExceeded", sErr)
	}
	if !workerGrant {
		return
	}
	workerLease, err := ExecutionLeaseNameForSlot(1)
	if err != nil {
		t.Fatal(err)
	}
	heldW, termW, err := s.TryAcquireSchedulerLeaseTermContext(ctx, workerLease, "m1-worker-1/n1/1", now, 2*time.Minute)
	if err != nil || !heldW {
		t.Fatalf("acquire slot 1: held=%v err=%v", heldW, err)
	}
	defer func() { _ = s.ReleaseSchedulerLease(workerLease, termW.OwnerID) }()
	worker := newRecord("t-m1-worker", 1)
	worker.ExecutionGeneration = 0
	if err := s.SaveTest(worker); err != nil {
		t.Fatalf("SaveTest(worker): %v", err)
	}
	if _, _, gErr := s.IssueTestStartGrantIfLeaseHeld(ctx, termP.OwnerID, termP.Generation, TestStartGrantInput{
		TestID: worker.ID, ProjectID: projID, TargetSlot: 1,
		GrantOwnerID: termW.OwnerID, GrantGeneration: termW.Generation, GrantID: "grant-m1-worker", ReservedVUsers: 1,
	}); !errors.Is(gErr, ErrTestQuotaExceeded) {
		t.Fatalf("worker grant past the backfilled runs = %v, want ErrTestQuotaExceeded", gErr)
	}
}
