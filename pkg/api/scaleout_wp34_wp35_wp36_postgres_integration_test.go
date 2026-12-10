//go:build postgres_integration

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/elastic"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestScaleOutWP34WP35WP36PostgresPoolRebindSequentialPlanAndMonitorIsolation(t *testing.T) {
	store, primary, worker, _ := setupWP24PostgresCluster(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 1. ExecutionTarget (slot 0 + slot 1) & FleetPool inheritance/mismatch + Q3 fenced pool rebind on real PostgreSQL.
	if status, _, body := doJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/system/execution-targets", map[string]any{
		"id":                "pg-et-slot1",
		"name":              "PG Target Slot 1",
		"kind":              storage.ExecutionTargetStatic,
		"execution_slot":    1,
		"connectivity_mode": storage.ConnectivityDirect,
		"standing_owner":    storage.CapacityOwnerExternal,
		"burst_owner":       storage.CapacityOwnerDisabled,
		"archive_mode":      storage.ArchiveModeControllerPull,
		"static":            map[string]any{"targets": []string{"10.88.1.1:9090"}},
	}); status != http.StatusCreated {
		t.Fatalf("create et slot 1: status=%d body=%s", status, string(body))
	}
	status, _, body := doJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/fleet/pools", map[string]any{
		"name":                "PG Pool Inherit Slot 1",
		"cloud_provider":      "static",
		"execution_target_id": "pg-et-slot1",
		"min_generators":      0,
		"max_generators":      2,
	})
	if status != http.StatusCreated {
		t.Fatalf("create inherited slot-1 pool: status=%d body=%s", status, string(body))
	}
	var inheritedPool storage.FleetPool
	if err := json.Unmarshal(body, &inheritedPool); err != nil {
		t.Fatalf("unmarshal inheritedPool: %v", err)
	}
	if inheritedPool.ExecutionSlot != 1 {
		t.Fatalf("inheritedPool.ExecutionSlot = %d, want 1", inheritedPool.ExecutionSlot)
	}

	if status, _, body := doJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/system/execution-targets", map[string]any{
		"id":                "pg-et-slot0",
		"name":              "PG Target Slot 0",
		"kind":              storage.ExecutionTargetStatic,
		"execution_slot":    0,
		"connectivity_mode": storage.ConnectivityDirect,
		"standing_owner":    storage.CapacityOwnerExternal,
		"burst_owner":       storage.CapacityOwnerDisabled,
		"archive_mode":      storage.ArchiveModeControllerPull,
		"static":            map[string]any{"targets": []string{"10.88.0.1:9090"}},
	}); status != http.StatusCreated {
		t.Fatalf("create et slot 0: status=%d body=%s", status, string(body))
	}
	status, _, body = doJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/fleet/pools", map[string]any{
		"name":                "PG Rebind Pool",
		"cloud_provider":      "static",
		"execution_target_id": "pg-et-slot0",
		"min_generators":      0,
		"max_generators":      2,
	})
	if status != http.StatusCreated {
		t.Fatalf("create pool: status=%d body=%s", status, string(body))
	}
	var pool storage.FleetPool
	if err := json.Unmarshal(body, &pool); err != nil {
		t.Fatalf("unmarshal pool: %v", err)
	}
	if pool.ExecutionSlot != 0 {
		t.Fatalf("pool.ExecutionSlot = %d, want 0", pool.ExecutionSlot)
	}

	// Q3 (SO-20) fenced pool rebind on real PostgreSQL: slot 1 is held idle by worker -> 200 (fast-forwards slot 1);
	// rebinding to slot 2 and back to slot 0 also succeeds and fast-forwards target slot lease generations.
	if status, _, body := doJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/system/execution-targets", map[string]any{
		"id":                "pg-et-slot1-rebind",
		"name":              "PG Target Slot 1 Rebind",
		"kind":              storage.ExecutionTargetStatic,
		"execution_slot":    1,
		"connectivity_mode": storage.ConnectivityDirect,
		"standing_owner":    storage.CapacityOwnerExternal,
		"burst_owner":       storage.CapacityOwnerDisabled,
		"archive_mode":      storage.ArchiveModeControllerPull,
		"static":            map[string]any{"targets": []string{"10.88.1.2:9090"}},
	}); status != http.StatusCreated {
		t.Fatalf("create et slot 1 rebind: status=%d body=%s", status, string(body))
	}
	slot1LeaseName, _ := storage.ExecutionLeaseNameForSlot(1)
	slot1BeforeRebind, _, _ := store.SchedulerLeaseStateContext(context.Background(), slot1LeaseName)
	if status, _, body := doJSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/fleet/pools/"+pool.ID, map[string]any{
		"name":                pool.Name,
		"cloud_provider":      "static",
		"execution_slot":      1,
		"execution_target_id": "pg-et-slot1-rebind",
		"min_generators":      0,
		"max_generators":      2,
	}); status != http.StatusOK {
		t.Fatalf("expected 200 rebinding idle pool to held idle slot 1, got status=%d body=%s", status, string(body))
	}
	slot1AfterRebind, _, _ := store.SchedulerLeaseStateContext(context.Background(), slot1LeaseName)
	if slot1AfterRebind.Generation <= slot1BeforeRebind.Generation {
		t.Fatalf("expected slot 1 lease generation > %d after Q3 rebind onto held idle slot 1, got %+v", slot1BeforeRebind.Generation, slot1AfterRebind)
	}
	if status, _, body := doJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/system/execution-targets", map[string]any{
		"id":                "pg-et-slot2-rebind",
		"name":              "PG Target Slot 2 Rebind",
		"kind":              storage.ExecutionTargetStatic,
		"execution_slot":    2,
		"connectivity_mode": storage.ConnectivityDirect,
		"standing_owner":    storage.CapacityOwnerExternal,
		"burst_owner":       storage.CapacityOwnerDisabled,
		"archive_mode":      storage.ArchiveModeControllerPull,
		"static":            map[string]any{"targets": []string{"10.88.2.2:9090"}},
	}); status != http.StatusCreated {
		t.Fatalf("create et slot 2 rebind: status=%d body=%s", status, string(body))
	}
	status, _, body = doJSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/fleet/pools/"+pool.ID, map[string]any{
		"name":                pool.Name,
		"cloud_provider":      "static",
		"execution_slot":      2,
		"execution_target_id": "pg-et-slot2-rebind",
		"min_generators":      0,
		"max_generators":      2,
	})
	if status != http.StatusOK {
		t.Fatalf("rebind pool to vacant slot 2: status=%d body=%s", status, string(body))
	}
	var rebound storage.FleetPool
	if err := json.Unmarshal(body, &rebound); err != nil {
		t.Fatalf("unmarshal rebound pool: %v", err)
	}
	if rebound.ExecutionSlot != 2 {
		t.Fatalf("rebound.ExecutionSlot = %d, want 2", rebound.ExecutionSlot)
	}

	// 2. Verify per-slot direct run monitor polling & Elastic continuation cleanup on real PostgreSQL.
	elk := &storage.ELKConnection{
		ID: "pg-elk-36", ProjectID: storage.DefaultProjectID, Name: "PG ELK 36",
		Enabled: true, CollectionMode: "direct",
		Config:           elastic.Config{Endpoint: "https://pg-elk.example.invalid", Product: "elasticsearch", AuthType: "api_key"},
		APIKeySecretName: "PG_ELK_API_KEY",
	}
	if err := store.CreateELKConnection(elk); err != nil {
		t.Fatalf("CreateELKConnection: %v", err)
	}
	if ok, err := store.UpdateElasticConnectionHealth(elk.ID, elk.ProjectID, elk.Revision, "connected", "", elastic.Capabilities{Product: "elasticsearch", Version: "8.14.0", DSL: true, PIT: true, Logs: true}, now); err != nil || !ok {
		t.Fatalf("UpdateElasticConnectionHealth: ok=%v err=%v", ok, err)
	}
	src, err := store.SaveMonitorSource(storage.MonitorSource{
		ID: "pg-mon-src-36", ProjectID: storage.DefaultProjectID, Name: "PG Mon 36", Pack: "elastic",
		Enabled: true, ExecutorMode: "direct", ConnectionID: elk.ID,
		Elastic: &elastic.Selection{ProjectID: storage.DefaultProjectID, Indices: []string{"logs-*"}, Logs: true},
	}, 0)
	if err != nil {
		t.Fatalf("SaveMonitorSource: %v", err)
	}
	workerRunID := "pg-wp36-worker-run"
	_, owner0, gen0 := primary.srv.leadership.executionLeaseTermWithName()
	leaseName1, owner1, gen1 := worker.srv.leadership.executionLeaseTermWithName()
	sampleGroups := []any{TestGroup{Name: "g1", ScriptID: "pg-wp36-script", Protocol: "http", VUsers: 1}}
	if err := store.SaveTest(&storage.TestRecord{
		ID:              workerRunID,
		RefKey:          "PG-WP36-1",
		ProjectID:       storage.DefaultProjectID,
		Name:            "PG Worker Run",
		Status:          "QUEUED",
		TotalVUsers:     1,
		StartTime:       now,
		Groups:          sampleGroups,
		MonitorBindings: &storage.MonitorBindings{Sources: []storage.MonitorBinding{{SourceID: src.ID, Required: true}}},
	}); err != nil {
		t.Fatalf("SaveTest(workerRun): %v", err)
	}
	grantWindowEnd := now.Add(10 * time.Minute)
	if granted, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, owner0, gen0, storage.TestStartGrantInput{
		TestID: workerRunID, RefKey: "PG-WP36-1", ProjectID: storage.DefaultProjectID, StartTime: now,
		TargetSlot: 1, GrantOwnerID: owner1, GrantGeneration: gen1, GrantID: "grant-" + workerRunID,
		ReservedVUsers: 1, WindowStartAt: now, WindowEndAt: &grantWindowEnd, GlobalMaxConcurrentTests: 10,
	}); err != nil || !granted {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(%s): granted=%v err=%v", workerRunID, granted, err)
	}
	rec, err := store.GetTest(workerRunID)
	if err != nil || rec == nil {
		t.Fatalf("GetTest(%s): %v", workerRunID, err)
	}
	rec.Status = "INITIALIZING"
	if accepted, err := store.SaveTestStartWithGrantAcceptance(rec, leaseName1, owner1, storage.TestStartGrantAcceptance{
		GrantID: "grant-" + workerRunID, ExpectedGeneration: gen1,
	}, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance: accepted=%v err=%v", accepted, err)
	}
	if rec, err = store.GetTest(workerRunID); err != nil || rec == nil {
		t.Fatalf("GetTest(%s): %v", workerRunID, err)
	}
	rec.Status = "RUNNING"
	if saved, err := store.SaveTestIfLeaseHeld(rec, leaseName1, owner1); err != nil || !saved {
		t.Fatalf("SaveTestIfLeaseHeld(%s RUNNING): saved=%v err=%v", workerRunID, saved, err)
	}

	jobs, err := store.StartRunMonitors(storage.DefaultProjectID, workerRunID, "", now, now.Add(time.Hour))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("StartRunMonitors: jobs=%+v err=%v", jobs, err)
	}
	slot0Jobs, err := store.PollDirectRunMonitorJobsForSlot(now, 0)
	if err != nil || len(slot0Jobs) != 0 {
		t.Fatalf("PG PollDirectRunMonitorJobsForSlot(0) = %+v, err=%v", slot0Jobs, err)
	}
	slot1Jobs, err := store.PollDirectRunMonitorJobsForSlot(now, 1)
	if err != nil || len(slot1Jobs) != 1 || slot1Jobs[0].ID != jobs[0].ID {
		t.Fatalf("PG PollDirectRunMonitorJobsForSlot(1) = %+v, err=%v", slot1Jobs, err)
	}
	until := jobs[0].StartedAt.Add(10 * time.Second)
	cursor := &analysis.ProviderContinuation{
		QueryID: elastic.QuerySignalDefinitions(*src.Elastic)[0].QueryID,
		PITID:   "pg-wp36-pit-1", WindowFrom: jobs[0].StartedAt, WindowUntil: until, KeepAliveUntil: now.Add(2 * time.Minute),
	}
	workerTerm, termErr := worker.srv.runner.captureExecutionLeaseTerm()
	if termErr != nil {
		t.Fatalf("captureExecutionLeaseTerm(worker): %v", termErr)
	}
	if err := worker.srv.ingestExpandedElasticBatch(ctx, jobs[0], 0, storage.ProviderMonitorBatch{
		QueryFromUTC: jobs[0].StartedAt, QueryUntilUTC: until,
		Progress: &analysis.ProviderProgress{TotalQueries: 1, Continuation: cursor},
	}, workerTerm); err != nil {
		t.Fatalf("ingestExpandedElasticBatch: %v", err)
	}
	if err := store.StopRunMonitors(storage.DefaultProjectID, workerRunID, until); err != nil {
		t.Fatalf("StopRunMonitors: %v", err)
	}
	if c0, _, err := store.ListElasticContinuationCleanupJobsForSlot(storage.DefaultProjectID, workerRunID, "", 16, 0); err != nil || len(c0) != 0 {
		t.Fatalf("PG ListElasticContinuationCleanupJobsForSlot(0) = %+v, err=%v", c0, err)
	}
	if c1, _, err := store.ListElasticContinuationCleanupJobsForSlot(storage.DefaultProjectID, workerRunID, "", 16, 1); err != nil || len(c1) != 1 {
		t.Fatalf("PG ListElasticContinuationCleanupJobsForSlot(1) = %+v, err=%v", c1, err)
	}

	// 3. Sequential execution plan cross-slot advancement against real PostgreSQL.
	script, err := primary.srv.runner.StoreScriptDurable(&dsl.Script{
		ID: "pg-wp36-script", Name: "PG WP36 Script", Version: "1", Protocol: "http", ProjectID: storage.DefaultProjectID,
		Config:  dsl.ScriptConfig{BaseURL: "https://example.invalid"},
		Actions: []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/"}},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	scn := &storage.Scenario{
		ID: "pg-wp36-scn", ProjectID: storage.DefaultProjectID, Name: "PG WP36 Scn", Duration: "1m",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.SaveScenario(scn, []storage.ScenarioScript{{ScenarioID: scn.ID, ScriptID: script.ID, VUsers: 1}}); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}
	if err := primary.srv.runner.refreshSchedulerContentForHASweep(); err != nil {
		t.Fatalf("refreshSchedulerContentForHASweep: %v", err)
	}
	leaseTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("captureExecutionLeaseTerm: %v", err)
	}
	entry0ID := executionPlanEntryTestID("pg-seq-run-1", 0, 0)
	if err := store.SaveTest(&storage.TestRecord{
		ID:                 entry0ID,
		RefKey:             "PG-SEQ-0",
		MaterializationKey: executionPlanEntryMaterializationKey("pg-seq-run-1", 0, 0),
		ProjectID:          storage.DefaultProjectID,
		Name:               "PG Entry 0",
		Status:             "QUEUED",
		TotalVUsers:        1,
		StartTime:          now.Add(-time.Minute),
		Groups:             sampleGroups,
	}); err != nil {
		t.Fatalf("SaveTest entry 0: %v", err)
	}
	if granted, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, owner0, gen0, storage.TestStartGrantInput{
		TestID: entry0ID, RefKey: "PG-SEQ-0", ProjectID: storage.DefaultProjectID, StartTime: now.Add(-time.Minute),
		TargetSlot: 1, GrantOwnerID: owner1, GrantGeneration: gen1, GrantID: "grant-" + entry0ID,
		ReservedVUsers: 1, WindowStartAt: now, WindowEndAt: &grantWindowEnd, GlobalMaxConcurrentTests: 10,
	}); err != nil || !granted {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(%s): granted=%v err=%v", entry0ID, granted, err)
	}
	entry0Rec, err := store.GetTest(entry0ID)
	if err != nil || entry0Rec == nil {
		t.Fatalf("GetTest(%s): %v", entry0ID, err)
	}
	entry0Rec.Status = "INITIALIZING"
	if accepted, err := store.SaveTestStartWithGrantAcceptance(entry0Rec, leaseName1, owner1, storage.TestStartGrantAcceptance{
		GrantID: "grant-" + entry0ID, ExpectedGeneration: gen1,
	}, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance(entry0): accepted=%v err=%v", accepted, err)
	}
	endedAt := now.UTC()
	if trRes, err := store.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(entry0ID, "COMPLETE", &endedAt, "", "", leaseName1, owner1); err != nil || trRes != storage.TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatus(entry0->COMPLETE): res=%v err=%v", trRes, err)
	}
	seqRun := &storage.ExecutionPlanRun{
		ID:        "pg-seq-run-1",
		PlanID:    "pg-seq-plan-1",
		ProjectID: storage.DefaultProjectID,
		Status:    "running",
		RunMode:   "sequential",
		Entries: []storage.ExecutionPlanRunEntry{
			{Order: 0, PlanName: "Step 0", ScenarioID: scn.ID, Status: "running", TestID: entry0ID, MaterializationKey: executionPlanEntryMaterializationKey("pg-seq-run-1", 0, 0)},
			{Order: 1, PlanName: "Step 1", ScenarioID: scn.ID, Status: "pending", MaterializationKey: executionPlanEntryMaterializationKey("pg-seq-run-1", 1, 1)},
		},
	}
	if _, err := store.CreateExecutionPlanRunIfAbsent(seqRun); err != nil {
		t.Fatalf("CreateExecutionPlanRunIfAbsent: %v", err)
	}
	latestSeq, err := store.GetExecutionPlanRun(seqRun.ID)
	if err != nil || latestSeq == nil {
		t.Fatalf("GetExecutionPlanRun: %v", err)
	}
	primary.srv.runner.seqMu.Lock()
	primary.srv.runner.seqPlanRuns[seqRun.ID] = &seqPlanRunState{
		runID: seqRun.ID, planID: seqRun.PlanID, planName: "PG Seq Plan", projectID: seqRun.ProjectID,
		status: "running", cursor: 0, revision: latestSeq.Revision,
		entries:   []storage.ExecutionPlanEntry{{Order: 0, ScenarioID: scn.ID}, {Order: 1, ScenarioID: scn.ID}},
		statuses:  latestSeq.Entries,
		leaseTerm: leaseTerm,
	}
	primary.srv.runner.seqPlanByTest[entry0ID] = seqRun.ID
	primary.srv.runner.seqMu.Unlock()

	primary.srv.runner.reconcileSequentialExecutionPlansFromStore()
	gotRun, err := store.GetExecutionPlanRun(seqRun.ID)
	if err != nil || gotRun == nil {
		t.Fatalf("GetExecutionPlanRun: %v", err)
	}
	if gotRun.Entries[0].Status != "complete" || gotRun.Entries[1].TestID == "" {
		t.Fatalf("expected PG sequential run to advance to entry 1, got %+v", gotRun.Entries)
	}
}
