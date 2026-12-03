//go:build postgres_integration

package storage

import (
	"context"
	"testing"
	"time"
)

func TestPostgresControllerInstancesStoreLifecycle(t *testing.T) {
	store, _ := newPostgresTestStore(t, "controller_instances")
	ctx := context.Background()

	slot0 := 0
	first, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:                "pg-ctrl-0",
		ProcessNonce:      "pg-nonce-1",
		InternalAddr:      "10.1.0.10:8080",
		BuildVersion:      "0.1.0",
		BuildCommit:       "deadbeef",
		ExecutionSlot:     &slot0,
		State:             "accepting",
		WrappingKeyStatus: "healthy",
		LoadScoreMilli:    120,
		LoadComponents:    map[string]float64{"cpu": 0.12},
	}, 20*time.Second)
	if err != nil {
		t.Fatalf("upsert pg-ctrl-0: %v", err)
	}
	if first.ExpiresAt.Sub(first.HeartbeatAt) != 20*time.Second {
		t.Fatalf("unexpected ttl span: %v", first.ExpiresAt.Sub(first.HeartbeatAt))
	}

	second, err := store.UpsertControllerInstanceContext(ctx, ControllerInstanceRecord{
		ID:                "pg-ctrl-0",
		ProcessNonce:      "pg-nonce-2",
		InternalAddr:      "10.1.0.10:8080",
		ExecutionSlot:     &slot0,
		State:             "saturated",
		WrappingKeyStatus: "healthy",
		LoadScoreMilli:    900,
	}, 20*time.Second)
	if err != nil {
		t.Fatalf("upsert pg-ctrl-0 new nonce: %v", err)
	}
	if second.StartedAt.Before(first.StartedAt) {
		t.Fatalf("new nonce StartedAt went backwards: %v < %v", second.StartedAt, first.StartedAt)
	}

	live, err := store.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		t.Fatalf("ListLiveControllerInstancesContext: %v", err)
	}
	if len(live) != 1 || live[0].ID != "pg-ctrl-0" || live[0].LoadScoreMilli != 900 {
		t.Fatalf("unexpected live instances: %+v", live)
	}

	stats := store.DatabasePoolStats()
	if !stats.HasLeasePool || stats.PrimaryMaxOpen <= 0 || stats.LeaseMaxOpen <= 0 {
		t.Fatalf("unexpected Postgres DatabasePoolStats: %+v", stats)
	}
}
