//go:build postgres_integration

package api

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func setupWP24PostgresCluster(t *testing.T) (store *storage.SQLiteStore, primary, worker, standby *wp24TestNode) {
	t.Helper()
	store = openSetBasedBootPostgres(t)
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.json")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x61}, 32), bytes.Repeat([]byte{0x62}, 32))

	primary = startWP24ControllerNode(t, store, "pg-primary", keyPath)
	worker = startWP24ControllerNode(t, store, "pg-worker-1", keyPath)
	standby = startWP24ControllerNode(t, store, "pg-standby", keyPath)

	acquireAndAwaitWP24Slot(t, primary, 0)
	acquireAndAwaitWP24Slot(t, worker, 1)
	standby.srv.leadership.setContendGate(func() bool { return false })

	ctx := context.Background()
	for _, srv := range []*Server{primary.srv, worker.srv, standby.srv} {
		if err := srv.registerControllerInstanceOnce(ctx); err != nil {
			t.Fatalf("register %s: %v", srv.controllerID, err)
		}
	}
	return store, primary, worker, standby
}

func TestWP24PostgresWorkerRoutingTerminalCrossSlotAndRetry503(t *testing.T) {
	store, primary, worker, standby := setupWP24PostgresCluster(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	storedScript, err := worker.srv.runner.StoreScriptDurable(&dsl.Script{
		ID:        "wp24-pg-script",
		Name:      "WP24 PG Script",
		Version:   "1",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://example.invalid"},
		Actions: []dsl.Action{
			{Name: "hit", Type: "request", Method: "GET", Target: "/"},
		},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.scripts[storedScript.ID] = storedScript
	primary.srv.runner.mu.Unlock()
	standby.srv.runner.mu.Lock()
	standby.srv.runner.scripts[storedScript.ID] = storedScript
	standby.srv.runner.mu.Unlock()
	sampleGroups := []any{
		TestGroup{
			Name:       "g1",
			ScriptID:   storedScript.ID,
			ScriptName: storedScript.Script.Name,
			Protocol:   "http",
			VUsers:     1,
		},
	}

	// 1. Seed an active worker-slot (slot 1) run with a valid ref_key.
	activeID := "pg-wp24-active-1"
	activeRef := "DEF-RUN-20261203-24"
	if err := store.SaveTest(&storage.TestRecord{
		ID:          activeID,
		RefKey:      activeRef,
		ProjectID:   storage.DefaultProjectID,
		Name:        "Active Worker Run",
		Status:      "RUNNING",
		StartTime:   now,
		TotalVUsers: 1,
		Groups:      sampleGroups,
	}); err != nil {
		t.Fatalf("SaveTest(active): %v", err)
	}
	if ok, err := store.SetTestExecutionSlot(ctx, activeID, 1); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(active): ok=%v err=%v", ok, err)
	}
	managedGroups := []TestGroup{
		{
			Name:       "g1",
			ScriptID:   storedScript.ID,
			ScriptName: storedScript.Script.Name,
			Protocol:   "http",
			VUsers:     1,
		},
	}
	activeManaged := &ManagedTest{ID: activeID, RefKey: activeRef, ProjectID: storage.DefaultProjectID, Name: "Active Worker Run", Status: "RUNNING", CreatedAt: now, TotalVUsers: 1, Groups: managedGroups, executionSlot: 1}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.scripts[storedScript.ID] = storedScript
	primary.srv.runner.tests[activeID] = activeManaged
	primary.srv.runner.refKeyIndex[activeRef] = activeID
	primary.srv.runner.mu.Unlock()
	worker.srv.runner.mu.Lock()
	worker.srv.runner.scripts[storedScript.ID] = storedScript
	worker.srv.runner.tests[activeID] = &ManagedTest{ID: activeID, RefKey: activeRef, ProjectID: storage.DefaultProjectID, Name: "Active Worker Run", Status: "RUNNING", CreatedAt: now, TotalVUsers: 1, Groups: managedGroups, executionSlot: 1}
	worker.srv.runner.refKeyIndex[activeRef] = activeID
	worker.srv.runner.mu.Unlock()

	// Non-owner primary hitting its own mux directly on an active worker run returns 409 X-APEXLoad-Owner-Mismatch internally,
	// whereas through HTTP hop == 0 on standby it routes to worker (409 for active move without leaking X-APEXLoad-Owner-Mismatch).
	recDirect := httptest.NewRecorder()
	reqDirect := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+activeID+"/errors/evidence?signature=sig1", nil)
	reqDirect.SetPathValue("id", activeID)
	primary.srv.handleGetLiveErrorEvidence(recDirect, reqDirect)
	if recDirect.Code != http.StatusConflict || recDirect.Header().Get(ownerMismatchHeader) != "1" {
		t.Fatalf("direct wrong-slot errors/evidence = %d mismatch=%q, want 409 mismatch=1", recDirect.Code, recDirect.Header().Get(ownerMismatchHeader))
	}

	// Standby routes active test errors/evidence by ref_key -> worker (200 {"evidence": []}), zero header leak.
	respEv, err := http.Get(standby.http.URL + "/api/v1/tests/" + activeRef + "/errors/evidence?signature=timeout")
	if err != nil {
		t.Fatalf("GET active errors/evidence by ref_key: %v", err)
	}
	_ = respEv.Body.Close()
	if respEv.StatusCode != http.StatusOK {
		t.Fatalf("GET active errors/evidence status = %d, want 200", respEv.StatusCode)
	}
	if respEv.Header.Get(ownerMismatchHeader) != "" {
		t.Fatalf("leaked %s on HTTP response", ownerMismatchHeader)
	}

	// 2. Active worker-slot PATCH /move through standby forwards to worker and returns 409 ErrMoveActiveWorkerTest (without X-APEXLoad-Owner-Mismatch leak).
	moveReq, _ := http.NewRequest(http.MethodPatch, standby.http.URL+"/api/v1/tests/"+activeID+"/move", strings.NewReader(`{"folder_id":null}`))
	moveReq.Header.Set("Content-Type", "application/json")
	moveResp, err := http.DefaultClient.Do(moveReq)
	if err != nil {
		t.Fatalf("PATCH move active: %v", err)
	}
	_ = moveResp.Body.Close()
	if moveResp.StatusCode != http.StatusConflict || moveResp.Header.Get(ownerMismatchHeader) != "" {
		t.Fatalf("PATCH move active = %d mismatch=%q, want 409 clean", moveResp.StatusCode, moveResp.Header.Get(ownerMismatchHeader))
	}

	// 3. Seed terminal worker-slot run + closed durable live table -> test finalize live, adopt on slot 0, reclaim on revived worker, plus terminal move & delete on slot 0!
	termID := "pg-wp24-term-1"
	if err := store.SaveTest(&storage.TestRecord{
		ID:              termID,
		ProjectID:       storage.DefaultProjectID,
		Name:            "Terminal Worker Live Table",
		Status:          "RUNNING",
		StartTime:       now,
		RuntimeSettings: map[string]any{},
		TotalVUsers:     1,
		Groups:          sampleGroups,
	}); err != nil {
		t.Fatalf("SaveTest(term): %v", err)
	}
	if ok, err := store.SetTestExecutionSlot(ctx, termID, 1); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(term): ok=%v err=%v", ok, err)
	}
	// Mark terminal in DB under worker's slot 1 lease.
	leaseName1, leaseOwner1, leaseGen1 := worker.srv.leadership.executionLeaseTermWithName()
	lease1 := storage.LiveTableExecutionTerm{
		LeaseName:  leaseName1,
		OwnerID:    leaseOwner1,
		Generation: leaseGen1,
	}
	endTime := now.Add(time.Second)
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(termID, "COMPLETE", &endTime, "", lease1.LeaseName, lease1.OwnerID); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeld(term): res=%v err=%v", res, err)
	}

	// Terminal cross-slot PATCH /move routed through worker -> forwards to slot 0 primary and succeeds (Scenario 24).
	termMoveReq, _ := http.NewRequest(http.MethodPatch, worker.http.URL+"/api/v1/tests/"+termID+"/move", strings.NewReader(`{"folder_id":null}`))
	termMoveReq.Header.Set("Content-Type", "application/json")
	termMoveResp, err := http.DefaultClient.Do(termMoveReq)
	if err != nil {
		t.Fatalf("PATCH move terminal via worker: %v", err)
	}
	_ = termMoveResp.Body.Close()
	if termMoveResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH move terminal via worker status = %d, want 200", termMoveResp.StatusCode)
	}

	// Seed dead-worker terminal CI run under worker's slot 1 lease before worker drops.
	ciMeta, err := encodeCIRunMetadata(ciRunMetadata{SchemaVersion: ciRunSchemaVersion, Source: ciRunSource{Provider: "github", Repository: "org/repo", RunID: "99"}})
	if err != nil {
		t.Fatalf("encodeCIRunMetadata: %v", err)
	}
	ciID := "pg-wp24-ci-term"
	if err := store.SaveTest(&storage.TestRecord{
		ID:                 ciID,
		ProjectID:          storage.DefaultProjectID,
		Name:               "Dead Worker CI",
		Status:             "RUNNING",
		StartTime:          now,
		MaterializationKey: ciMeta,
		TotalVUsers:        1,
		Groups:             sampleGroups,
	}); err != nil {
		t.Fatalf("SaveTest(ci): %v", err)
	}
	if ok, err := store.SetTestExecutionSlot(ctx, ciID, 1); err != nil || !ok {
		t.Fatal(err)
	}
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(ciID, "COMPLETE", &endTime, "", lease1.LeaseName, lease1.OwnerID); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("mark CI run terminal: res=%v err=%v", res, err)
	}

	// Worker loss while active run is on slot 1: standby converts 409/absent slot 1 to 503 owner_controller_unavailable (Retry-After: 1).
	worker.srv.leadership.relinquish()
	standby.srv.invalidateSlotPeerCache(1)
	stopReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/tests/"+activeID+"/stop", strings.NewReader("{}"))
	stopReq.Header.Set("Content-Type", "application/json")
	stopResp, err := http.DefaultClient.Do(stopReq)
	if err != nil {
		t.Fatalf("POST stop missing worker: %v", err)
	}
	stopBody, _ := io.ReadAll(stopResp.Body)
	_ = stopResp.Body.Close()
	if stopResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(stopBody), "owner_controller_unavailable") {
		t.Fatalf("missing worker response = %d %s, want 503 owner_controller_unavailable", stopResp.StatusCode, stopBody)
	}
	if stopResp.Header.Get("Retry-After") != "1" || stopResp.Header.Get(ownerMismatchHeader) != "" {
		t.Fatalf("missing worker headers Retry-After=%q mismatch=%q", stopResp.Header.Get("Retry-After"), stopResp.Header.Get(ownerMismatchHeader))
	}

	// Dead-worker terminal CI abort returns idempotent 200 on primary (routed through standby).
	ciAbortReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/ci/runs/"+ciID+"/abort", strings.NewReader(`{}`))
	ciAbortReq.Header.Set("Content-Type", "application/json")
	ciAbortResp, err := http.DefaultClient.Do(ciAbortReq)
	if err != nil {
		t.Fatalf("POST dead-worker CI abort: %v", err)
	}
	_ = ciAbortResp.Body.Close()
	if ciAbortResp.StatusCode != http.StatusOK {
		t.Fatalf("POST dead-worker CI abort status = %d, want 200", ciAbortResp.StatusCode)
	}

	// Terminal DELETE on retired/dead slot 1 test routes to slot 0 primary and succeeds (Scenario 24).
	delReq, _ := http.NewRequest(http.MethodDelete, standby.http.URL+"/api/v1/tests/"+termID, nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE terminal worker run: %v", err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE terminal worker run status = %d, want 200", delResp.StatusCode)
	}
}
