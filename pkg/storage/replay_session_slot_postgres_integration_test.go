//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestReplaySessionSlotGuardsSweepAndIdleReleasePostgres(t *testing.T) {
	pg, scopedURL := newPostgresTestStore(t, "replay_session_slot_guards")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Acquire primary slot 0 and two worker slots (1 and 2).
	ok0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary/nonce/1", now, time.Minute)
	if err != nil || !ok0 {
		t.Fatalf("acquire slot 0: ok=%v err=%v", ok0, err)
	}
	ok1, term1, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker1/nonce/2", now, time.Minute)
	if err != nil || !ok1 {
		t.Fatalf("acquire slot 1: ok=%v err=%v", ok1, err)
	}
	ok2, term2, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-2", "worker2/nonce/3", now, time.Minute)
	if err != nil || !ok2 {
		t.Fatalf("acquire slot 2: ok=%v err=%v", ok2, err)
	}

	// Worker 1 holds one active session and one retained artifact session; worker 2 holds one active session.
	if res, err := s.TryAcquireReplaySessionLeaseWithSlot(ctx, "pg-sess-w1-active", "tok-w1a", DefaultProjectID, time.Minute, 100, 10, 1, term1.OwnerID); err != nil || res != ReplaySessionLeaseAcquired {
		t.Fatalf("acquire w1 active: res=%v err=%v", res, err)
	}
	if res, err := s.TryAcquireReplaySessionLeaseWithSlot(ctx, "pg-sess-w1-retained", "tok-w1r", DefaultProjectID, time.Minute, 100, 10, 1, term1.OwnerID); err != nil || res != ReplaySessionLeaseAcquired {
		t.Fatalf("acquire w1 retained: res=%v err=%v", res, err)
	}
	if retained, err := s.RetainReplaySessionLease(ctx, "pg-sess-w1-retained", "tok-w1r", DefaultProjectID, time.Minute); err != nil || !retained {
		t.Fatalf("retain w1 retained: retained=%v err=%v", retained, err)
	}
	if res, err := s.TryAcquireReplaySessionLeaseWithSlot(ctx, "pg-sess-w2-active", "tok-w2a", DefaultProjectID, time.Minute, 100, 10, 2, term2.OwnerID); err != nil || res != ReplaySessionLeaseAcquired {
		t.Fatalf("acquire w2 active: res=%v err=%v", res, err)
	}

	// Lookup returns exact slot and lease owner.
	info1, err := s.LookupReplaySessionLeaseContext(ctx, "pg-sess-w1-active")
	if err != nil || !info1.Exists || info1.Expired || info1.ExecutionSlot != 1 || info1.ExecutionLeaseOwner != term1.OwnerID {
		t.Fatalf("LookupReplaySessionLeaseContext(w1) = (%+v, %v)", info1, err)
	}

	// CheckScaleOutDisableBlockersContext must report ActiveWorkerSessions.
	blockers, err := s.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext: %v", err)
	}
	if !blockers.ActiveWorkerSessions {
		t.Fatalf("expected ActiveWorkerSessions=true, got %+v", blockers)
	}

	// ReleaseSchedulerLeaseTermIfTestsIdle must block on slot 1 while pg-sess-w1-active is live.
	if released1, err := s.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, "controller-execution-slot-1", term1.OwnerID, term1.Generation); err != nil || released1 {
		t.Fatalf("ReleaseSchedulerLeaseTermIfTestsIdle(slot 1 with active session) = (%v, %v), want (false, nil)", released1, err)
	}
	// While worker 1's slot lease is live, its retained session keeps CheckWorkerSlotEmptinessContext
	// non-empty and appears in HighestActiveWorkerSlotContext (SO-38).
	empRetainedLive, err := s.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(1 with live worker retained session): %v", err)
	}
	if empRetainedLive.ActiveSessions != 2 || empRetainedLive.WorkEmpty() {
		t.Fatalf("expected live worker active+retained sessions to keep slot 1 non-empty, got %+v", empRetainedLive)
	}
	if highest, highErr := s.HighestActiveWorkerSlotContext(ctx); highErr != nil || highest != 2 {
		t.Fatalf("HighestActiveWorkerSlotContext while worker 1/2 live = (%d, %v), want (2, nil)", highest, highErr)
	}

	// Same-process in-place term rotation (worker1/nonce/2 -> worker1/nonce/3) must
	// keep active+retained sessions owned by worker 1 across emptiness, highest-slot,
	// dead-slot sweep, and idle release checks.
	rotated1, rotTerm1, rotErr := s.RotateSchedulerLeaseTerm(ctx, "controller-execution-slot-1", term1.OwnerID, term1.Generation, "worker1/nonce/3", time.Minute, nil)
	if rotErr != nil || !rotated1 {
		t.Fatalf("RotateSchedulerLeaseTerm(slot 1) = (%v, %v)", rotated1, rotErr)
	}
	term1 = rotTerm1
	empRotated, err := s.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil || empRotated.ActiveSessions != 2 || empRotated.WorkEmpty() {
		t.Fatalf("CheckWorkerSlotEmptinessContext(slot 1 after rotation) = (%+v, %v), want ActiveSessions=2", empRotated, err)
	}
	if swept, err := s.SweepDeadSlotReplaySessionLeasesContext(ctx); err != nil || swept != 0 {
		t.Fatalf("sweep after same-process term rotation = (%d, %v), want (0, nil)", swept, err)
	}
	// Even if only the retained session remains, idle release must stay blocked for the same process.
	if releasedActive, relErr := s.ReleaseReplaySessionLease(ctx, "pg-sess-w1-active", "tok-w1a", DefaultProjectID); relErr != nil || !releasedActive {
		t.Fatalf("ReleaseReplaySessionLease(pg-sess-w1-active) = (%v, %v)", releasedActive, relErr)
	}
	if idleRetainedBlocked, relErr := s.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, "controller-execution-slot-1", term1.OwnerID, term1.Generation); relErr != nil || idleRetainedBlocked {
		t.Fatalf("ReleaseSchedulerLeaseTermIfTestsIdle(slot 1 with live retained session) = (%v, %v), want (false, nil)", idleRetainedBlocked, relErr)
	}
	if res, err := s.TryAcquireReplaySessionLeaseWithSlot(ctx, "pg-sess-w1-active", "tok-w1a", DefaultProjectID, time.Minute, 100, 10, 1, term1.OwnerID); err != nil || res != ReplaySessionLeaseAcquired {
		t.Fatalf("re-acquire w1 active: res=%v err=%v", res, err)
	}

	// Sweep while both workers are alive must keep all three sessions.
	if swept, err := s.SweepDeadSlotReplaySessionLeasesContext(ctx); err != nil || swept != 0 {
		t.Fatalf("sweep with live workers = (%d, %v), want (0, nil)", swept, err)
	}

	// Raw non-slot-aware session update/delete on slot 1 row MUST be refused by Postgres trigger.
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	if _, err := rawDB.ExecContext(ctx, `UPDATE replay_session_leases SET expires_at = expires_at + interval '1 minute' WHERE session_id = $1`, "pg-sess-w1-active"); err == nil {
		t.Fatal("expected non-slot-aware UPDATE on worker replay_session_leases row to fail")
	}

	// Release worker 1 and sweep: must delete pg-sess-w1-active, keep pg-sess-w1-retained (retained tombstone), and keep pg-sess-w2-active (slot 2 still live).
	if err := s.ReleaseSchedulerLease("controller-execution-slot-1", term1.OwnerID); err != nil {
		t.Fatalf("release slot 1: %v", err)
	}
	swept, err := s.SweepDeadSlotReplaySessionLeasesContext(ctx)
	if err != nil || swept != 1 {
		t.Fatalf("SweepDeadSlotReplaySessionLeasesContext = (%d, %v), want (1, nil)", swept, err)
	}
	afterW1A, err := s.LookupReplaySessionLeaseContext(ctx, "pg-sess-w1-active")
	if err != nil || afterW1A.Exists {
		t.Fatalf("dead worker active session should be freed, got (%+v, %v)", afterW1A, err)
	}
	if tomb, okTomb := s.LookupSweptReplaySessionTombstone("pg-sess-w1-active"); !okTomb || tomb.ProjectID != DefaultProjectID || tomb.ExecutionSlot != 1 {
		t.Fatalf("expected swept tombstone for dead worker session, got (%+v, %t)", tomb, okTomb)
	}
	afterW1R, err := s.LookupReplaySessionLeaseContext(ctx, "pg-sess-w1-retained")
	if err != nil || !afterW1R.Exists || afterW1R.State != replaySessionStateRetained {
		t.Fatalf("retained tombstone on dead worker must survive sweep, got (%+v, %v)", afterW1R, err)
	}
	afterW2A, err := s.LookupReplaySessionLeaseContext(ctx, "pg-sess-w2-active")
	if err != nil || !afterW2A.Exists || afterW2A.ExecutionSlot != 2 {
		t.Fatalf("live worker slot 2 session must survive sweep, got (%+v, %v)", afterW2A, err)
	}

	// Raw non-slot-aware slot-0 acquisition MUST be refused while an active worker session exists (even after worker leases expire and worker_lease_until is cleared).
	if err := s.ReleaseSchedulerLease("controller-execution-slot-2", term2.OwnerID); err != nil {
		t.Fatalf("release slot 2: %v", err)
	}
	clearTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin clear worker_lease_until tx: %v", err)
	}
	if _, err := clearTx.ExecContext(ctx, `UPDATE scheduler_leases SET worker_lease_until = NULL WHERE name = ?`, ExecutionLeaseName); err != nil {
		_ = clearTx.Rollback()
		t.Fatalf("clear worker_lease_until: %v", err)
	}
	if err := clearTx.Commit(); err != nil {
		t.Fatalf("commit clear worker_lease_until: %v", err)
	}
	if err := s.ReleaseSchedulerLease(ExecutionLeaseName, term0.OwnerID); err != nil {
		t.Fatalf("release slot 0: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `UPDATE scheduler_leases SET owner_id = 'old-build', acquired_at = clock_timestamp(), expires_at = clock_timestamp() + interval '1 minute', updated_at = clock_timestamp() WHERE name = $1`, ExecutionLeaseName); err == nil {
		t.Fatal("expected non-slot-aware slot-0 acquisition to fail while worker-owned active session exists")
	}

	// Once worker 1 & worker 2 leases are released and active sessions are swept,
	// worker 1's retained tombstone no longer holds slot 1 non-empty or pins
	// HighestActiveWorkerSlotContext (SO-11 / SO-38 dead-worker interaction),
	// even though the retained row remains intact for local artifact fallback.
	if _, sweepErr := s.SweepDeadSlotReplaySessionLeasesContext(ctx); sweepErr != nil {
		t.Fatalf("SweepDeadSlotReplaySessionLeasesContext(after slot 2 release): %v", sweepErr)
	}
	empRetainedDead, err := s.CheckWorkerSlotEmptinessContext(ctx, 1)
	if err != nil {
		t.Fatalf("CheckWorkerSlotEmptinessContext(1 with dead worker retained session): %v", err)
	}
	if empRetainedDead.ActiveSessions != 0 || !empRetainedDead.WorkEmpty() {
		t.Fatalf("expected dead worker retained tombstone to leave slot 1 empty, got %+v", empRetainedDead)
	}
	if highestDead, highErr := s.HighestActiveWorkerSlotContext(ctx); highErr != nil || highestDead != 0 {
		t.Fatalf("HighestActiveWorkerSlotContext after both workers released = (%d, %v), want (0, nil)", highestDead, highErr)
	}

	// Acquiring a worker-slot session without holding the slot lease must fail inside the TX.
	if res, acqErr := s.TryAcquireReplaySessionLeaseWithSlot(ctx, "pg-sess-no-slot", "tok-no-slot", DefaultProjectID, time.Minute, 100, 10, 1, "stale-worker/1"); !errors.Is(acqErr, ErrReplaySessionSlotNotOwned) || res != ReplaySessionLeaseSlotNotOwned {
		t.Fatalf("TryAcquireReplaySessionLeaseWithSlot without slot lease = (%v, %v), want (%v, ErrReplaySessionSlotNotOwned)", res, acqErr, ReplaySessionLeaseSlotNotOwned)
	}

	// Retained slot-1 delete via ReleaseRetainedReplaySessionLease works cleanly on PostgreSQL (storeTx sets slot_aware='1').
	okRel, err := s.ReleaseRetainedReplaySessionLease(ctx, "pg-sess-w1-retained", "tok-w1r", DefaultProjectID)
	if err != nil || !okRel {
		t.Fatalf("ReleaseRetainedReplaySessionLease = (%v, %v), want (true, nil)", okRel, err)
	}
}
