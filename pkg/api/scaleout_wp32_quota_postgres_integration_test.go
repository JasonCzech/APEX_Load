//go:build postgres_integration

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestScaleOutWP32PostgresQuotaResizeRollbackAndQ4Constraints(t *testing.T) {
	store, primary, worker, _ := setupWP24PostgresCluster(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	windowEnd := now.Add(6 * time.Minute)

	script := &dsl.Script{
		ID:        "wp32-pg-script",
		Name:      "WP32 PG Script",
		Version:   "1",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://example.invalid"},
		Actions:   []dsl.Action{{Name: "get", Type: "request", Method: "GET", Target: "/"}},
	}
	storedScript, err := primary.srv.runner.StoreScriptDurable(script)
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	for _, node := range []*wp24TestNode{primary, worker} {
		node.srv.runner.mu.Lock()
		node.srv.runner.scripts[storedScript.ID] = storedScript
		node.srv.runner.mu.Unlock()
	}

	testID := "wp32-pg-run"
	rec := &storage.TestRecord{
		ID:          testID,
		RefKey:      "WP32-PG-1",
		ProjectID:   storage.DefaultProjectID,
		Name:        "WP32 PG Quota Run",
		Status:      "QUEUED",
		TotalVUsers: 10,
		Duration:    int64(5 * time.Minute),
		StartTime:   now,
		Groups: encodeStoredGroups([]TestGroup{
			{Name: "buyers", ScriptID: script.ID, Protocol: "http", VUsers: 6, RuntimeState: "running", script: script, baseScript: script},
			{Name: "browsers", ScriptID: script.ID, Protocol: "http", VUsers: 4, RuntimeState: "running", script: script, baseScript: script},
		}),
	}
	if err := store.SaveTest(rec); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}

	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("primary term: %v", err)
	}
	wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("worker term: %v", err)
	}

	held, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID:          testID,
		RefKey:          rec.RefKey,
		ProjectID:       storage.DefaultProjectID,
		StartTime:       now,
		TargetSlot:      1,
		GrantOwnerID:    wTerm.ownerID,
		GrantGeneration: wTerm.generation,
		GrantID:         "grant-pg-wp32",
		ReservedVUsers:  20,
		WindowStartAt:   now,
		WindowEndAt:     &windowEnd,
	})
	if err != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, err)
	}

	acceptRec := *rec
	acceptRec.Status = "INITIALIZING"
	acceptRec.ExecutionSlot = 1
	acceptRec.PlacementState = "in_window"
	acceptRec.ReservedVUsers = 20
	acceptRec.CapacityWindowStartAt = &now
	acceptRec.CapacityWindowEndAt = &windowEnd
	held, err = store.SaveTestStartWithGrantAcceptance(&acceptRec, "controller-execution-slot-1", wTerm.ownerID, storage.TestStartGrantAcceptance{
		GrantID:            "grant-pg-wp32",
		ExpectedGeneration: wTerm.generation,
	}, storage.DefaultDeploymentLeaseName, "", "")
	if err != nil || !held {
		t.Fatalf("SaveTestStartWithGrantAcceptance: held=%v err=%v", held, err)
	}

	resStatus, err := store.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(testID, "RUNNING", nil, "", "", "controller-execution-slot-1", wTerm.ownerID)
	if err != nil || resStatus != storage.TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatus(RUNNING): res=%v err=%v", resStatus, err)
	}
	durable, err := store.GetTest(testID)
	if err != nil || durable == nil {
		t.Fatalf("GetTest: %v", err)
	}
	durable.StartedAt = &now
	_, _ = store.SaveTestIfLeaseHeld(durable, "controller-execution-slot-1", wTerm.ownerID)
	durable, _ = store.GetTest(testID)

	backend := &wp32RuntimeControlBackend{}
	worker.srv.runner.setExecutionBackend(backend)

	managed := managedTestFromRecord(durable)
	managed.StartedAt = &now
	managed.executionFence = wTerm.ownerID
	managed.executionGeneration = wTerm.generation
	managed.durableExecutionGeneration = wTerm.generation
	managed.remoteActivated = true
	managed.CapacityWindowStartAt = &now
	managed.CapacityWindowEndAt = &windowEnd
	_ = worker.srv.runner.restoreManagedTestRuntimeAndRepair(managed)

	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[managed.ID] = managed
	worker.srv.runner.observeAndIndexRefKeyLocked(managed.RefKey, managed.ID)
	worker.srv.runner.mu.Unlock()

	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[managed.ID] = managedTestFromRecord(durable)
	primary.srv.runner.observeAndIndexRefKeyLocked(managed.RefKey, managed.ID)
	primary.srv.runner.mu.Unlock()

	// Scale above reserved ceiling via HTTP PATCH -> reserve-run-quota on Primary PG.
	body, _ := json.Marshal(map[string]any{"group": "buyers", "target_vusers": 21})
	req, _ := http.NewRequest(http.MethodPatch, worker.http.URL+"/api/v1/tests/"+testID+"/vusers", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PATCH vusers: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH vusers status = %d, want 200", resp.StatusCode)
	}

	quotaRow, err := store.GetTestQuotaReservation(ctx, testID)
	if err != nil || quotaRow.ReservedVUsers != 25 || quotaRow.State != "active" || quotaRow.ExecutionSlot != 1 {
		t.Fatalf("PG GetTestQuotaReservation = %+v err=%v", quotaRow, err)
	}

	// Backend failure rolls back quota reservation in PG via release-run-quota.
	backend.mu.Lock()
	backend.failNextScale = errors.New("injected pg backend fail")
	backend.mu.Unlock()
	if err := worker.srv.runner.ScaleVUsers(testID, "buyers", 28); err == nil || !strings.Contains(err.Error(), "injected") {
		t.Fatalf("expected injected backend error, got %v", err)
	}
	quotaAfterRollback, err := store.GetTestQuotaReservation(ctx, testID)
	if err != nil || quotaAfterRollback.ReservedVUsers != 25 {
		t.Fatalf("PG quota after rollback = %+v, want ReservedVUsers=25 (err=%v)", quotaAfterRollback, err)
	}

	// Real PostgreSQL fleet pool with execution_slot=1 enforces Q4 on POST /api/v1/tests.
	poolID := "pg-pool-slot-1"
	pool := &storage.FleetPool{
		ID:            poolID,
		Name:          "PG Slot 1 Pool",
		CloudProvider: "static",
		Status:        "active",
		ExecutionSlot: 1,
	}
	if err := store.SaveFleetPool(pool); err != nil {
		t.Fatalf("SaveFleetPool: %v", err)
	}
	if err := store.SaveGeneratorMetadata(&storage.GeneratorMetadata{
		GeneratorID: "pg-gen-slot1",
		Target:      "apexload-generator-slot-1-0:9090",
		FleetPoolID: &poolID,
	}); err != nil {
		t.Fatalf("SaveGeneratorMetadata: %v", err)
	}
	if _, err := store.CreateProjectLiveTable(ctx, storage.ProjectLiveTableCreate{
		Definition: storage.ProjectLiveTableDefinition{
			ID:                "pg-dp-project-live",
			ProjectID:         storage.DefaultProjectID,
			Name:              "PG Live Pool",
			CurrentInstanceID: "pg-dp-project-live-inst",
			RetentionDays:     7,
			Config:            storage.ProjectLiveTableConfig{Profile: "native_queue", Columns: []string{"id"}, MaxReceipts: 100},
		},
		Instance: storage.ProjectLiveTableInstance{
			ID:           "pg-dp-project-live-inst",
			TableID:      "pg-dp-project-live",
			ProjectID:    storage.DefaultProjectID,
			SeedDigest:   "seed",
			SeedMetadata: `{"version":1}`,
		},
		Checkpoint: []byte(`{"rows":[]}`),
	}, storage.LiveTableExecutionTerm{
		LeaseName:  storage.ExecutionLeaseName,
		OwnerID:    pTerm.ownerID,
		Generation: pTerm.generation,
	}); err != nil {
		t.Fatalf("CreateProjectLiveTable: %v", err)
	}
	q4Status, _, q4Body := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests", CreateTestRequest{
		Name:     "PG Q4 Live Pool Test",
		ScriptID: script.ID,
		VUsers:   2,
		Duration: "2m",
		DataPools: []storage.ScenarioDataPoolBinding{
			{Alias: "q", ProjectTableID: "pg-dp-project-live", AccessMode: "live", SelectionStrategy: "next", Scope: "project"},
		},
		Assignment: &GeneratorAssignmentSettings{
			Mode:   generatorAssignmentModeAuto,
			PoolID: poolID,
		},
	})
	if q4Status != http.StatusConflict {
		t.Fatalf("PG Q4 CreateTest status = %d body=%s, want 409", q4Status, string(q4Body))
	}
}

func TestScaleOutWP32PostgresRound1TargetSlotUpdateAndPoolRebind(t *testing.T) {
	store, primary, _, _ := setupWP24PostgresCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel)

	// Finding 3 (PG HTTP PUT): ExecutionTarget slot update 0 -> 2 persists durably.
	target := &storage.ExecutionTarget{
		ID: "pg-r1-target-a", Name: "PG R1 Target A", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0,
		Static:        &storage.StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9401"}},
	}
	if err := store.CreateExecutionTarget(target); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	putStatus, _, putBody := doWP32JSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/system/execution-targets/"+target.ID, ExecutionTargetRequest{
		Name:             target.Name,
		Kind:             target.Kind,
		Region:           target.Region,
		ConnectivityMode: "direct",
		StandingOwner:    "apex",
		BurstOwner:       "disabled",
		ArchiveMode:      "controller_pull",
		ExecutionSlot:    ptrInt(2),
		Static:           target.Static,
		UpdatedAt:        target.UpdatedAt,
	})
	if putStatus != http.StatusOK {
		t.Fatalf("PG PUT target slot 0->2 = %d body=%s, want 200", putStatus, string(putBody))
	}
	loadedT, err := store.GetExecutionTarget(target.ID)
	if err != nil || loadedT.ExecutionSlot != 2 {
		t.Fatalf("expected persisted PG ExecutionSlot=2, got %+v err=%v", loadedT, err)
	}

	// Move back 2 -> 0 for exclusive pool rebind test.
	putBackStatus, _, putBackBody := doWP32JSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/system/execution-targets/"+target.ID, ExecutionTargetRequest{
		Name: target.Name, Kind: target.Kind, Region: target.Region,
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: ptrInt(0), Static: target.Static, UpdatedAt: loadedT.UpdatedAt,
	})
	if putBackStatus != http.StatusOK {
		t.Fatalf("PG PUT target slot 2->0 = %d body=%s", putBackStatus, string(putBackBody))
	}

	// Finding 4 (PG HTTP PUT): shared target rejects rebind (409); stale updated_at rolls back atomically; exclusive 0 -> 2 moves pool + target atomically!
	pool1 := &storage.FleetPool{ID: "pg-r1-pool-1", Name: "PG R1 Pool 1", CloudProvider: "static", Status: "active", ExecutionTargetID: target.ID, ExecutionSlot: 0}
	pool2 := &storage.FleetPool{ID: "pg-r1-pool-2", Name: "PG R1 Pool 2", CloudProvider: "static", Status: "active", ExecutionTargetID: target.ID, ExecutionSlot: 0}
	if err := store.SaveFleetPool(pool1); err != nil {
		t.Fatalf("SaveFleetPool(1): %v", err)
	}
	if err := store.SaveFleetPool(pool2); err != nil {
		t.Fatalf("SaveFleetPool(2): %v", err)
	}
	p1, _ := store.GetFleetPool(pool1.ID)
	sharedStatus, _, sharedBody := doWP32JSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/fleet/pools/"+pool1.ID, map[string]any{
		"name":                p1.Name,
		"cloud_provider":      "static",
		"status":              "active",
		"execution_target_id": target.ID,
		"execution_slot":      2,
		"updated_at":          p1.UpdatedAt,
	})
	if sharedStatus != http.StatusConflict {
		t.Fatalf("expected 409 rebinding pool with shared target in PG, got %d body=%s", sharedStatus, string(sharedBody))
	}

	_ = store.DeleteFleetPool(pool2.ID)
	p1, _ = store.GetFleetPool(pool1.ID)
	staleStatus, _, _ := doWP32JSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/fleet/pools/"+pool1.ID, map[string]any{
		"name":                p1.Name,
		"cloud_provider":      "static",
		"status":              "active",
		"execution_target_id": target.ID,
		"execution_slot":      2,
		"updated_at":          p1.UpdatedAt.Add(-time.Minute),
	})
	if staleStatus != http.StatusConflict {
		t.Fatalf("expected 409 on stale updated_at pool rebind in PG, got %d", staleStatus)
	}
	p1AfterStale, _ := store.GetFleetPool(pool1.ID)
	if p1AfterStale.ExecutionSlot != 0 {
		t.Fatalf("expected atomic rollback leaving pool slot=0 after 409 in PG, got %d", p1AfterStale.ExecutionSlot)
	}

	okStatus, _, okBody := doWP32JSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/fleet/pools/"+pool1.ID, map[string]any{
		"name":                p1AfterStale.Name,
		"cloud_provider":      "static",
		"status":              "active",
		"execution_target_id": target.ID,
		"execution_slot":      2,
		"updated_at":          p1AfterStale.UpdatedAt,
	})
	if okStatus != http.StatusOK {
		t.Fatalf("expected 200 exclusive pool rebind 0->2 in PG, got %d body=%s", okStatus, string(okBody))
	}
	p1Moved, _ := store.GetFleetPool(pool1.ID)
	tMoved, _ := store.GetExecutionTarget(target.ID)
	if p1Moved.ExecutionSlot != 2 || tMoved.ExecutionSlot != 2 {
		t.Fatalf("expected atomic move of pool & target to slot 2, got pool=%d target=%d", p1Moved.ExecutionSlot, tMoved.ExecutionSlot)
	}
}
