//go:build postgres_integration

package storage

import (
	"context"
	"testing"
	"time"
)

// TestReauditPostgresWorkerTermChangesNeverWaitOnPrimaryLeaseRow covers the
// SO-09 residue: while another connection holds slot 0's lease row FOR UPDATE
// (as every primary-fenced write does), a worker's term rotation, idle
// release and grant refusal complete promptly. They take only the shared slot
// guard, like worker acquisitions and renewals.
func TestReauditPostgresWorkerTermChangesNeverWaitOnPrimaryLeaseRow(t *testing.T) {
	pg, scopedURL := newPostgresTestStore(t, "reaudit_worker_term_changes")
	s := pg.SQLiteStore
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	ctx := context.Background()
	awareCtx := WithSlotAwareLease(ctx, true)

	if held, _, err := s.TryAcquireSchedulerLeaseTermContext(awareCtx, ExecutionLeaseName, "reaudit-primary", time.Now().UTC(), 2*time.Minute); err != nil || !held {
		t.Fatalf("acquire slot 0: held=%v err=%v", held, err)
	}
	slot1, _ := ExecutionLeaseNameForSlot(1)
	slot2, _ := ExecutionLeaseNameForSlot(2)
	held1, term1, err := s.TryAcquireSchedulerLeaseTermContext(awareCtx, slot1, "reaudit-worker-1", time.Now().UTC(), 2*time.Minute)
	if err != nil || !held1 || term1 == nil {
		t.Fatalf("acquire slot 1: held=%v err=%v", held1, err)
	}
	held2, term2, err := s.TryAcquireSchedulerLeaseTermContext(awareCtx, slot2, "reaudit-worker-2", time.Now().UTC(), 2*time.Minute)
	if err != nil || !held2 || term2 == nil {
		t.Fatalf("acquire slot 2: held=%v err=%v", held2, err)
	}

	holdTx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin holdTx: %v", err)
	}
	defer func() { _ = holdTx.Rollback() }()
	var owner string
	if err := holdTx.QueryRowContext(ctx, `SELECT owner_id FROM scheduler_leases WHERE name = $1 FOR UPDATE`, ExecutionLeaseName).Scan(&owner); err != nil {
		t.Fatalf("lock slot 0 row FOR UPDATE: %v", err)
	}

	const bound = 2 * time.Second
	start := time.Now()
	refuseCtx, cancel := context.WithTimeout(ctx, bound)
	ok, _, err := s.RefuseGrantedTestsForTerm(refuseCtx, slot1, term1.OwnerID, term1.Generation)
	cancel()
	if err != nil || !ok {
		t.Fatalf("worker grant refusal while slot 0 row locked: ok=%v err=%v (after %s)", ok, err, time.Since(start))
	}

	start = time.Now()
	rotateCtx, cancel := context.WithTimeout(ctx, bound)
	rotated, rotatedTerm, err := s.RotateSchedulerLeaseTerm(rotateCtx, slot1, term1.OwnerID, term1.Generation, "reaudit-worker-1b", 2*time.Minute, nil)
	cancel()
	if err != nil || !rotated || rotatedTerm == nil {
		t.Fatalf("worker term rotation while slot 0 row locked: rotated=%v err=%v (after %s)", rotated, err, time.Since(start))
	}

	start = time.Now()
	releaseCtx, cancel := context.WithTimeout(ctx, bound)
	released, err := s.ReleaseSchedulerLeaseTermIfTestsIdle(releaseCtx, slot2, term2.OwnerID, term2.Generation)
	cancel()
	if err != nil || !released {
		t.Fatalf("worker idle release while slot 0 row locked: released=%v err=%v (after %s)", released, err, time.Since(start))
	}
	_ = holdTx.Rollback()
}

// setupReauditWorkerShakeout opens a private PostgreSQL store with a primary
// on slot 0 and a worker on slot 1 whose granted run sits in SHAKEOUT.
func setupReauditWorkerShakeout(t *testing.T, schema string) (*SQLiteStore, *SchedulerLease, *SchedulerLease, *TestRecord) {
	t.Helper()
	pg, _ := newPostgresTestStore(t, schema)
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	slot1, _ := ExecutionLeaseNameForSlot(1)
	acq0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "reaudit-reclaim-primary", now, 2*time.Minute)
	if err != nil || !acq0 {
		t.Fatalf("acquire slot 0: %v %v", acq0, err)
	}
	acq1, term1, err := s.TryAcquireSchedulerLeaseTerm(slot1, "reaudit-reclaim-worker", now, 2*time.Minute)
	if err != nil || !acq1 {
		t.Fatalf("acquire slot 1: %v %v", acq1, err)
	}
	run := &TestRecord{
		ID:          "reaudit-reclaim-run",
		RefKey:      "RR-1",
		ProjectID:   DefaultProjectID,
		Name:        "Reclaim Run",
		Status:      "QUEUED",
		TotalVUsers: 2,
		StartTime:   now,
		Groups:      []any{map[string]any{"name": "g", "vusers": 2}},
	}
	if err := s.SaveTest(run); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if granted, _, err := s.IssueTestStartGrantIfLeaseHeld(ctx, term0.OwnerID, term0.Generation, TestStartGrantInput{
		TestID:          run.ID,
		RefKey:          run.RefKey,
		ProjectID:       DefaultProjectID,
		StartTime:       run.StartTime,
		TargetSlot:      1,
		GrantOwnerID:    term1.OwnerID,
		GrantGeneration: term1.Generation,
		GrantID:         "reaudit-grant-1",
		ReservedVUsers:  2,
		WindowStartAt:   now,
	}); err != nil || !granted {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: granted=%v err=%v", granted, err)
	}
	loaded, err := s.GetTest(run.ID)
	if err != nil {
		t.Fatalf("GetTest: %v", err)
	}
	loaded.Status = "SHAKEOUT"
	if ok, err := s.SaveTestStartWithGrantAcceptance(loaded, slot1, term1.OwnerID, TestStartGrantAcceptance{
		GrantID:            "reaudit-grant-1",
		ExpectedGeneration: term1.Generation,
	}, DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
		t.Fatalf("SaveTestStartWithGrantAcceptance(SHAKEOUT): ok=%v err=%v", ok, err)
	}

	return s, term0, term1, run
}

// TestReauditPostgresPrimaryReclaimsWorkerShakeoutOnlyAfterTermEnded covers
// SO-65: the primary does not terminalize a worker's SHAKEOUT row while the
// worker's term has merely expired (its owner can still renew it in place);
// once TerminateExpiredSchedulerLeaseTerm ends the term, it does.
func TestReauditPostgresPrimaryReclaimsWorkerShakeoutOnlyAfterTermEnded(t *testing.T) {
	s, term0, term1, run := setupReauditWorkerShakeout(t, "reaudit_reclaim_after_term_end")
	ctx := context.Background()
	slot1, _ := ExecutionLeaseNameForSlot(1)

	// The worker's lease expires but nobody ends or replaces the term.
	if err := s.ReleaseSchedulerLease(slot1, term1.OwnerID); err != nil {
		t.Fatalf("expire worker lease: %v", err)
	}
	endTime := time.Now().UTC()
	res, err := s.UpdateTestStatusIfActiveAndLeaseHeld(run.ID, "FAILED", &endTime, "worker lost slot", ExecutionLeaseName, term0.OwnerID)
	if err != nil {
		t.Fatalf("reclaim while term merely expired: %v", err)
	}
	if res != TestStatusTransitionFenced {
		t.Fatalf("reclaim while worker term merely expired = %q, want fenced (the worker can still revive its term)", res)
	}
	if got, _ := s.GetTest(run.ID); got == nil || got.Status != "SHAKEOUT" {
		t.Fatalf("worker SHAKEOUT row changed before its term ended: %+v", got)
	}

	terminated, err := s.TerminateExpiredSchedulerLeaseTerm(ctx, slot1, term1.OwnerID, term1.Generation, 0)
	if err != nil || !terminated {
		t.Fatalf("TerminateExpiredSchedulerLeaseTerm: terminated=%v err=%v", terminated, err)
	}
	res, err = s.UpdateTestStatusIfActiveAndLeaseHeld(run.ID, "FAILED", &endTime, "worker lost slot", ExecutionLeaseName, term0.OwnerID)
	if err != nil || res != TestStatusTransitionUpdated {
		t.Fatalf("reclaim after the worker term ended = %q err=%v, want updated", res, err)
	}
	if got, _ := s.GetTest(run.ID); got == nil || got.Status != "FAILED" {
		t.Fatalf("worker SHAKEOUT row not reclaimed after its term ended: %+v", got)
	}
}

// TestReauditPostgresPrimaryEndsDeadWorkerTermPastHeadroom covers SO-65
// liveness: a worker that died with a SHAKEOUT row on a slot nobody
// re-acquires (scale-in retired it) must not leave the row stuck. Once the
// term has stayed expired past the fence headroom, the primary's ordinary
// terminalization ends the term itself and reclaims the row. It never waits
// on the worker's lease row: while another transaction holds that row it
// stays fenced and returns promptly.
func TestReauditPostgresPrimaryEndsDeadWorkerTermPastHeadroom(t *testing.T) {
	s, term0, term1, run := setupReauditWorkerShakeout(t, "reaudit_end_dead_worker_term")
	ctx := context.Background()
	slot1, _ := ExecutionLeaseNameForSlot(1)
	backdateTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin backdate tx: %v", err)
	}
	if _, err := backdateTx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - interval '10 seconds' WHERE name = ?`, slot1); err != nil {
		_ = backdateTx.Rollback()
		t.Fatalf("backdate worker lease: %v", err)
	}
	if err := backdateTx.Commit(); err != nil {
		t.Fatalf("commit backdate tx: %v", err)
	}

	holdTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin holdTx: %v", err)
	}
	if _, err := holdTx.ExecContext(ctx, `SELECT name FROM scheduler_leases WHERE name = ? FOR UPDATE`, slot1); err != nil {
		_ = holdTx.Rollback()
		t.Fatalf("lock worker lease row: %v", err)
	}
	endTime := time.Now().UTC()
	start := time.Now()
	res, err := s.UpdateTestStatusIfActiveAndLeaseHeld(run.ID, "FAILED", &endTime, "worker lost slot", ExecutionLeaseName, term0.OwnerID)
	_ = holdTx.Rollback()
	if err != nil || res != TestStatusTransitionFenced || time.Since(start) > 2*time.Second {
		t.Fatalf("terminalize while worker lease row is locked = (%q, %v) after %s, want fenced promptly", res, err, time.Since(start))
	}

	res, err = s.UpdateTestStatusIfActiveAndLeaseHeld(run.ID, "FAILED", &endTime, "worker lost slot", ExecutionLeaseName, term0.OwnerID)
	if err != nil || res != TestStatusTransitionUpdated {
		t.Fatalf("terminalize dead worker run past headroom = (%q, %v), want updated", res, err)
	}
	if got, _ := s.GetTest(run.ID); got == nil || got.Status != "FAILED" {
		t.Fatalf("dead worker SHAKEOUT row not terminalized: %+v", got)
	}
	state, found, err := s.SchedulerLeaseStateContext(ctx, slot1)
	if err != nil || !found {
		t.Fatalf("SchedulerLeaseStateContext: found=%v err=%v", found, err)
	}
	if state.OwnerID != "" || state.Generation != term1.Generation+1 {
		t.Fatalf("worker term after terminalization = %+v, want ended (no owner, generation %d)", state, term1.Generation+1)
	}
}
