//go:build postgres_integration

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestR5PostgresQ3FixedModeRebindAndSO43DBPoolQuarantine(t *testing.T) {
	store, primary, worker, _ := setupWP24PostgresCluster(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	term0, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("capture slot 0 term: %v", err)
	}
	et := &storage.ExecutionTarget{
		ID: "r5-pg-et", Name: "R5 PG ET", Kind: storage.ExecutionTargetStatic, Region: "local",
		ConnectivityMode: storage.ConnectivityDirect, StandingOwner: storage.CapacityOwnerExternal,
		BurstOwner: storage.CapacityOwnerDisabled, ArchiveMode: storage.ArchiveModeControllerPull,
		ExecutionSlot: 0, Status: "active", Static: &storage.StaticExecutionTargetSpec{Targets: []string{"10.71.0.1:9090"}},
	}
	if held, cErr := store.CreateExecutionTargetIfLeaseHeld(ctx, term0.ownerID, term0.generation, et); cErr != nil || !held {
		t.Fatalf("CreateExecutionTargetIfLeaseHeld: held=%v err=%v", held, cErr)
	}
	pool := &storage.FleetPool{
		ID: "r5-pg-pool", Name: "R5 PG Pool", CloudProvider: "static",
		ExecutionTargetID: et.ID, ExecutionSlot: 0, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if held, pErr := store.CreateFleetPoolWithMembersIfLeaseHeld(ctx, term0.ownerID, term0.generation, pool, nil); pErr != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld: held=%v err=%v", held, pErr)
	}

	// Rebind 0 -> held idle worker slot 1 over HTTP PUT (SO-20 fixed mode).
	status, _, body := wp34DoJSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/fleet/pools/"+pool.ID, map[string]any{
		"name":                pool.Name,
		"cloud_provider":      "static",
		"execution_slot":      1,
		"execution_target_id": et.ID,
		"min_generators":      0,
		"max_generators":      2,
	})
	if status != http.StatusOK {
		t.Fatalf("PUT rebind 0->held slot 1 = %d body=%s, want 200", status, string(body))
	}
	slot1GenAfter := worker.srv.leadership.generationSnapshot()
	slot1LeaseName, _ := storage.ExecutionLeaseNameForSlot(1)
	slot1DB, _, _ := store.SchedulerLeaseStateContext(ctx, slot1LeaseName)
	if slot1GenAfter <= term0.generation || slot1GenAfter != slot1DB.Generation {
		t.Fatalf("expected worker in-memory generation %d synced to DB generation %d (> %d)", slot1GenAfter, slot1DB.Generation, term0.generation)
	}

	// Rebind back held idle slot 1 -> slot 0 over HTTP PUT: slot 0 fast-forwards and preserves leadership!
	status, _, body = wp34DoJSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/fleet/pools/"+pool.ID, map[string]any{
		"name":                pool.Name,
		"cloud_provider":      "static",
		"execution_slot":      0,
		"execution_target_id": et.ID,
		"min_generators":      0,
		"max_generators":      2,
	})
	if status != http.StatusOK {
		t.Fatalf("PUT rebind held slot 1->0 = %d body=%s, want 200", status, string(body))
	}
	slot0GenAfter := primary.srv.leadership.generationSnapshot()
	slot0DB, _, _ := store.SchedulerLeaseStateContext(ctx, storage.ExecutionLeaseName)
	if slot0GenAfter <= slot1GenAfter || slot0GenAfter != slot0DB.Generation {
		t.Fatalf("expected slot 0 in-memory generation %d synced to DB %d (> %d)", slot0GenAfter, slot0DB.Generation, slot1GenAfter)
	}

	// SO-43: Worker DB pool overlapping slot 0 APEXLOAD_GENERATORS must NOT brick slot 0 partition,
	// while worker slot 1 keeps reporting the conflict.
	primary.srv.rawGeneratorTargets = []string{"10.73.0.5:9090"}
	worker.srv.rawGeneratorTargets = []string{"10.73.0.5:9090"}
	termNow, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("capture slot 0 term for SO-43: %v", err)
	}
	if held, cErr := store.CreateFleetPoolWithMembersIfLeaseHeld(ctx, termNow.ownerID, termNow.generation, &storage.FleetPool{
		ID: "pool-bad-overlap", Name: "Bad Overlap Pool", CloudProvider: "static", ExecutionSlot: 1, Status: "active", CreatedAt: now, UpdatedAt: now,
	}, []*storage.FleetPoolMember{
		{ID: "m-bad", PoolID: "pool-bad-overlap", GeneratorID: "g-bad", Target: "10.73.0.5:9090", Status: "ready", JoinedAt: now},
	}); cErr != nil || !held {
		t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld(bad-overlap): (%v, %v)", held, cErr)
	}
	part0, err := primary.srv.computeSlotTargetPartition(0)
	if err != nil {
		t.Fatalf("computeSlotTargetPartition(0): %v", err)
	}
	if len(part0.conflicts) != 0 {
		t.Fatalf("SO-43: slot 0 should quarantine worker overlap without failing slot 0, got conflicts=%v", part0.conflicts)
	}
	if _, poisoned := part0.otherSlotAddresses["10.73.0.5:9090"]; poisoned {
		t.Fatal("SO-43: part0.otherSlotAddresses must not include slot 0's own target 10.73.0.5:9090")
	}
	if err := primary.srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("bindAndValidateSlotGeneratorTargets(0): %v", err)
	}
	if dist, ok := primary.srv.runner.getExecutionBackend().(*distributedExecutionBackend); ok && dist != nil {
		found := false
		for _, spec := range dist.configuredTargetSpecs() {
			if spec.Address == "10.73.0.5:9090" {
				found = true
			}
		}
		if !found {
			t.Fatalf("SO-43: expected primary backend to retain 10.73.0.5:9090 despite worker pool overlap, got %+v", dist.configuredTargetSpecs())
		}
	}
	part1, err := worker.srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("computeSlotTargetPartition(1): %v", err)
	}
	// The worker refuses the overlapping member (reported, not failing its
	// bind) and excludes it.
	if len(part1.conflicts) != 0 || len(part1.yieldConflicts) == 0 || slices.Contains(part1.staticTargets, "10.73.0.5:9090") {
		t.Fatalf("SO-43: worker slot 1 partition conflicts=%v reported=%v static=%v; want the overlap with slot 0's env target reported and the member refused", part1.conflicts, part1.yieldConflicts, part1.staticTargets)
	}
	if _, excluded := part1.otherSlotAddresses["10.73.0.5:9090"]; !excluded {
		t.Fatal("SO-43: worker slot 1 must exclude slot 0's 10.73.0.5:9090")
	}

	// SO-30 H2: Primary (slot 0) handles POST/PATCH/DELETE notes over HTTP on a vacant
	// worker slot-2 terminal in_window test without 409/423 rejection.
	vacantRun := &storage.TestRecord{
		ID: "so30-vacant-note-run", ProjectID: storage.DefaultProjectID, Name: "Vacant Note Run",
		Status: "COMPLETE", StartTime: now, EndTime: &now, Groups: []any{},
		ExecutionSlot: 2, IntendedSlot: 2, PlacementState: "in_window",
	}
	if err := store.SaveTest(vacantRun); err != nil {
		t.Fatalf("SaveTest(vacantRun): %v", err)
	}
	if ok, sErr := store.SetTestExecutionSlot(ctx, vacantRun.ID, 2); sErr != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(vacantRun, 2): (%v, %v)", ok, sErr)
	}
	status, _, body = wp34DoJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+vacantRun.ID+"/notes", map[string]any{
		"body": "vacant worker note",
	})
	if status != http.StatusCreated {
		t.Fatalf("SO-30 H2 POST notes on vacant terminal in_window = %d (%s), want 201", status, string(body))
	}
	var createdNote storage.TestNote
	if err := json.Unmarshal(body, &createdNote); err != nil {
		t.Fatalf("decode created note: %v", err)
	}
	status, _, body = wp34DoJSONRequest(t, http.MethodPatch, primary.http.URL+"/api/v1/tests/"+vacantRun.ID+"/notes/"+createdNote.ID, map[string]any{
		"body": "edited vacant worker note",
	})
	if status != http.StatusOK {
		t.Fatalf("SO-30 H2 PATCH notes on vacant terminal in_window = %d (%s), want 200", status, string(body))
	}
	status, _, body = wp34DoJSONRequest(t, http.MethodDelete, primary.http.URL+"/api/v1/tests/"+vacantRun.ID+"/notes/"+createdNote.ID, nil)
	if status != http.StatusOK {
		t.Fatalf("SO-30 H2 DELETE notes on vacant terminal in_window = %d (%s), want 200", status, string(body))
	}
}
