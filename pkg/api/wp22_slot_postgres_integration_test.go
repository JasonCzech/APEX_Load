//go:build postgres_integration

package api

import (
	"context"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestWP22MultiSlotContenderAndRegistryPostgres(t *testing.T) {
	store := openSetBasedBootPostgres(t)

	s1 := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
	})
	s1.controllerID = "pg-ctrl-0"
	s1.setBoundAddr("127.0.0.1:19080")

	s2 := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
	})
	s2.controllerID = "pg-ctrl-1"
	s2.setBoundAddr("127.0.0.1:19081")

	s3 := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
	})
	s3.controllerID = "pg-ctrl-standby"
	s3.setBoundAddr("127.0.0.1:19082")

	t.Cleanup(func() {
		s1.leadership.relinquish()
		s2.leadership.relinquish()
		s3.leadership.relinquish()
	})

	s1.leadership.tick()
	if !s1.leadership.IsLeader() || s1.leadership.slot() != 0 {
		t.Fatalf("s1 expected slot 0, got leader=%v slot=%d", s1.leadership.IsLeader(), s1.leadership.slot())
	}
	s2.leadership.tick()
	if !s2.leadership.IsLeader() || s2.leadership.slot() != 1 {
		t.Fatalf("s2 expected slot 1, got leader=%v slot=%d", s2.leadership.IsLeader(), s2.leadership.slot())
	}
	s3.leadership.tick()
	if s3.leadership.IsLeader() {
		t.Fatalf("s3 standby unexpectedly acquired slot %d", s3.leadership.slot())
	}

	ctx := context.Background()
	for _, srv := range []*Server{s1, s2, s3} {
		if err := srv.registerControllerInstanceOnce(ctx); err != nil {
			t.Fatalf("registerControllerInstanceOnce(%s): %v", srv.controllerID, err)
		}
	}
	rows, err := store.ListLiveControllerInstancesContext(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatalf("ListLiveControllerInstancesContext = %+v err=%v", rows, err)
	}
	slots := map[string]*int{}
	for _, row := range rows {
		slots[row.ID] = row.ExecutionSlot
	}
	if slots["pg-ctrl-0"] == nil || *slots["pg-ctrl-0"] != 0 {
		t.Fatalf("pg-ctrl-0 slot = %v, want 0", slots["pg-ctrl-0"])
	}
	if slots["pg-ctrl-1"] == nil || *slots["pg-ctrl-1"] != 1 {
		t.Fatalf("pg-ctrl-1 slot = %v, want 1", slots["pg-ctrl-1"])
	}
	if slots["pg-ctrl-standby"] != nil {
		t.Fatalf("pg-ctrl-standby slot = %v, want nil", slots["pg-ctrl-standby"])
	}

	// Verify both leases are distinct rows in PostgreSQL scheduler_leases.
	lease0, err := store.GetSchedulerLease(storage.ExecutionLeaseName)
	if err != nil || lease0 == nil {
		t.Fatalf("GetSchedulerLease(slot0): %v", err)
	}
	lease1, err := store.GetSchedulerLease("controller-execution-slot-1")
	if err != nil || lease1 == nil {
		t.Fatalf("GetSchedulerLease(slot1): %v", err)
	}
	if lease0.OwnerID == lease1.OwnerID {
		t.Fatalf("slot 0 and slot 1 share owner %q", lease0.OwnerID)
	}

	// Relinquishing slot 0 lets standby promote to slot 0 first.
	s1.leadership.relinquish()
	s3.leadership.tick()
	if !s3.leadership.IsLeader() || s3.leadership.slot() != 0 {
		t.Fatalf("s3 expected slot 0 takeover, got leader=%v slot=%d", s3.leadership.IsLeader(), s3.leadership.slot())
	}
}
