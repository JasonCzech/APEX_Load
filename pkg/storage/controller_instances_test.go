package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage/schemacatalog"
)

func TestControllerInstancesStoreLifecycle(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "controller_instances.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	slot0 := 0
	slot1 := 1

	first, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:                "ctrl-a",
		ProcessNonce:      "nonce-a1",
		InternalAddr:      "10.0.0.11:8080",
		BuildVersion:      "0.1.0",
		BuildCommit:       "abc1234",
		ExecutionSlot:     &slot1,
		State:             "accepting",
		WrappingKeyStatus: "healthy",
		LoadScoreMilli:    250,
		LoadComponents:    map[string]float64{"cpu": 0.25, "heap": 0.1},
	}, 20*time.Second)
	if err != nil {
		t.Fatalf("upsert first: %v", err)
	}
	if first.StartedAt.IsZero() || first.ExpiresAt.Sub(first.HeartbeatAt) != 20*time.Second {
		t.Fatalf("unexpected timestamps: %+v", first)
	}

	// Same nonce keeps StartedAt; higher load updates score and components.
	second, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:                "ctrl-a",
		ProcessNonce:      "nonce-a1",
		InternalAddr:      "10.0.0.11:8080",
		BuildVersion:      "0.1.0",
		BuildCommit:       "abc1234",
		ExecutionSlot:     &slot1,
		State:             "saturated",
		WrappingKeyStatus: "healthy",
		LoadScoreMilli:    850,
		LoadComponents:    map[string]float64{"cpu": 0.85},
	}, 20*time.Second)
	if err != nil {
		t.Fatalf("upsert second: %v", err)
	}
	if !second.StartedAt.Equal(first.StartedAt) {
		t.Fatalf("StartedAt changed across same-nonce refresh: got %v, want %v", second.StartedAt, first.StartedAt)
	}

	// Second instance on slot 0, plus a standby with nil slot.
	if _, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:                "ctrl-0",
		ProcessNonce:      "nonce-0",
		InternalAddr:      "10.0.0.10:8080",
		ExecutionSlot:     &slot0,
		State:             "accepting",
		WrappingKeyStatus: "healthy",
		LoadScoreMilli:    100,
	}, 20*time.Second); err != nil {
		t.Fatalf("upsert ctrl-0: %v", err)
	}
	if _, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:                "ctrl-standby",
		ProcessNonce:      "nonce-s",
		InternalAddr:      "10.0.0.12:8080",
		State:             "standby",
		WrappingKeyStatus: "unconfigured",
	}, 20*time.Second); err != nil {
		t.Fatalf("upsert ctrl-standby: %v", err)
	}

	live, err := store.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		t.Fatalf("ListLiveControllerInstancesContext: %v", err)
	}
	if len(live) != 3 {
		t.Fatalf("live count = %d, want 3", len(live))
	}
	if live[0].ID != "ctrl-0" || live[1].ID != "ctrl-a" || live[2].ID != "ctrl-standby" {
		t.Fatalf("unexpected ordering: %v, %v, %v", live[0].ID, live[1].ID, live[2].ID)
	}
	if live[1].LoadScoreMilli != 850 || live[1].LoadComponents["cpu"] != 0.85 {
		t.Fatalf("unexpected load on ctrl-a: %+v", live[1])
	}

	// Expiry judged by DB clock: insert a short-lived row directly in the past.
	if _, err := store.db.ExecContext(ctx, `UPDATE controller_instances SET expires_at = ? WHERE id = ?`, time.Now().UTC().Add(-time.Minute), "ctrl-standby"); err != nil {
		t.Fatalf("expire ctrl-standby: %v", err)
	}
	live, err = store.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		t.Fatalf("ListLiveControllerInstancesContext after expiry: %v", err)
	}
	if len(live) != 2 {
		t.Fatalf("live count after expiry = %d, want 2", len(live))
	}

	// Wrong nonce cannot delete a replaced process's row; matching nonce deletes it.
	if err := store.DeleteControllerInstanceContext(ctx, "ctrl-a", "wrong-nonce"); err != nil {
		t.Fatalf("delete wrong nonce: %v", err)
	}
	live, err = store.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		t.Fatalf("list after wrong-nonce delete: %v", err)
	}
	if len(live) != 2 {
		t.Fatalf("wrong nonce deleted row: live=%d", len(live))
	}
	if err := store.DeleteControllerInstanceContext(ctx, "ctrl-a", "nonce-a1"); err != nil {
		t.Fatalf("delete matching nonce: %v", err)
	}
	live, err = store.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		t.Fatalf("list after matching-nonce delete: %v", err)
	}
	if len(live) != 1 || live[0].ID != "ctrl-0" {
		t.Fatalf("unexpected remaining live instances: %+v", live)
	}

	// Verify DB pool stats and schema catalog redaction for process_nonce.
	stats := store.DatabasePoolStats()
	if stats.PrimaryOpen < 1 {
		t.Fatalf("PrimaryOpen = %d, want >= 1", stats.PrimaryOpen)
	}
	if got := schemacatalog.ClassifyColumn("controller_instances", "process_nonce", "TEXT"); got != schemacatalog.ColumnRedacted {
		t.Fatalf("process_nonce class = %q, want redacted", got)
	}

	// Duplicate live controller ID from a different internal address must be rejected while unexpired,
	// whereas restarting on the same internal_addr or after expiration is permitted.
	if _, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:           "ctrl-0",
		ProcessNonce: "nonce-duplicate-pod",
		InternalAddr: "10.0.0.99:8080",
		State:        "accepting",
	}, 20*time.Second); !errors.Is(err, ErrDuplicateControllerInstanceID) {
		t.Fatalf("duplicate live controller ID upsert err = %v, want ErrDuplicateControllerInstanceID", err)
	}
	if _, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:           "ctrl-0",
		ProcessNonce: "nonce-same-addr-restart",
		InternalAddr: "10.0.0.10:8080",
		State:        "accepting",
	}, 20*time.Second); err != nil {
		t.Fatalf("same-address restart upsert err = %v, want nil", err)
	}
}
