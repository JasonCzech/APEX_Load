//go:build postgres_integration

package storage

import (
	"context"
	"testing"
	"time"
)

func TestCheckScaleOutDisableBlockersPostgres(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "scaleout_disable_blockers")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	held0, _, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-owner", now, time.Minute)
	if err != nil || !held0 {
		t.Fatalf("acquire primary lease: held=%v err=%v", held0, err)
	}
	blockers, err := s.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext(primary only): %v", err)
	}
	if blockers.Any() {
		t.Fatalf("primary lease alone must not block disabling scale-out: %+v", blockers)
	}

	// Acquire a worker slot lease -> LiveWorkerLeases must trigger.
	held1, _, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker-owner", now, time.Minute)
	if err != nil || !held1 {
		t.Fatalf("acquire worker lease: held=%v err=%v", held1, err)
	}
	blockers, err = s.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext(worker lease): %v", err)
	}
	if !blockers.LiveWorkerLeases {
		t.Fatalf("expected LiveWorkerLeases blocker, got %+v", blockers)
	}
	if err := s.ReleaseSchedulerLease("controller-execution-slot-1", "worker-owner"); err != nil {
		t.Fatalf("release worker lease: %v", err)
	}
	// Clear recorded worker_lease_until on slot 0 to simulate expired worker window.
	if _, err := s.db.ExecContext(ctx, `UPDATE scheduler_leases SET worker_lease_until = NULL WHERE name = ?`, ExecutionLeaseName); err != nil {
		t.Fatalf("clear worker_lease_until: %v", err)
	}

	// Create a queued worker-slot test -> ActiveOrBoundTests must trigger.
	rec := &TestRecord{
		ID:        "run-worker-queued",
		RefKey:    "run-worker-queued",
		Name:      "worker-queued",
		ProjectID: DefaultProjectID,
		StartTime: now,
		StartedAt: &now,
		Status:    "QUEUED",
		Groups:    []any{},
	}
	if err := s.SaveTest(rec); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if ok, err := s.SetTestExecutionSlot(ctx, rec.ID, 1); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot: ok=%v err=%v", ok, err)
	}
	blockers, err = s.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext(worker queued test): %v", err)
	}
	if !blockers.ActiveOrBoundTests {
		t.Fatalf("expected ActiveOrBoundTests blocker for queued worker test, got %+v", blockers)
	}
}
