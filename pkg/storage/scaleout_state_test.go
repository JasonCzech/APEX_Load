package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckScaleOutDisableBlockersSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "scaleout_state.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	blockers, err := store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext(empty): %v", err)
	}
	if blockers.Any() || blockers.Summary() != "" {
		t.Fatalf("expected no blockers on fresh store, got %+v (%q)", blockers, blockers.Summary())
	}

	// A slot-0 instance and slot-0 active test must NOT block disabling scale-out.
	slot0 := 0
	if _, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:            "ctrl-primary",
		ProcessNonce:  "nonce-p",
		InternalAddr:  "127.0.0.1:8080",
		ExecutionSlot: &slot0,
		State:         "accepting",
	}, time.Minute); err != nil {
		t.Fatalf("upsert slot-0 instance: %v", err)
	}
	blockers, err = store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext(slot0): %v", err)
	}
	if blockers.Any() {
		t.Fatalf("slot-0 instance must not block disabling scale-out: %+v", blockers)
	}

	// A live worker-slot instance (execution_slot >= 1) MUST block disabling scale-out.
	slot1 := 1
	if _, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:            "ctrl-worker",
		ProcessNonce:  "nonce-w",
		InternalAddr:  "127.0.0.1:8081",
		ExecutionSlot: &slot1,
		State:         "accepting",
	}, time.Minute); err != nil {
		t.Fatalf("upsert slot-1 instance: %v", err)
	}
	blockers, err = store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext(slot1): %v", err)
	}
	if !blockers.Any() || !blockers.LiveWorkerInstances || !strings.Contains(blockers.Summary(), "live worker controller instances") {
		t.Fatalf("expected LiveWorkerInstances blocker, got %+v (%q)", blockers, blockers.Summary())
	}
}

// TestScaleOutDisableBlockersIgnoreStaleWorkerLeaseUntil: worker_lease_until
// is no longer written (migration 115), so a leftover value on slot 0's row
// does not block turning scale-out off.
func TestScaleOutDisableBlockersIgnoreStaleWorkerLeaseUntil(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "scaleout_state_wlu.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	if held, _, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "wlu-primary", time.Now().UTC(), time.Minute); err != nil || !held {
		t.Fatalf("acquire slot 0: held=%v err=%v", held, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE scheduler_leases SET worker_lease_until = ? WHERE name = ?`, time.Now().UTC().Add(time.Hour), ExecutionLeaseName); err != nil {
		t.Fatalf("set stale worker_lease_until: %v", err)
	}
	blockers, err := store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext: %v", err)
	}
	if blockers.LiveWorkerLeases {
		t.Fatalf("a stale worker_lease_until on slot 0's row blocked disabling scale-out: %+v", blockers)
	}
}
