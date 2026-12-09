//go:build postgres_integration

package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	_ "github.com/jasonczech/apexload/pkg/protocol/builtin"
	"github.com/jasonczech/apexload/pkg/storage"
)

func openWP25PostgresStore(t *testing.T) (*storage.SQLiteStore, *sql.DB) {
	t.Helper()
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Fatal("APEXLOAD_TEST_POSTGRES_URL is required")
	}
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("phase2_exit_%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		_, _ = admin.ExecContext(cctx, "DROP SCHEMA "+schema+" CASCADE")
		_ = admin.Close()
	})
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	query.Set("application_name", schema)
	parsed.RawQuery = query.Encode()
	scopedURL := parsed.String()
	pgStore, err := storage.NewPostgresStore(scopedURL, storage.StoreConnectionOptions{MaxOpenConns: 6}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pgStore.Close() })
	rawDB, err := sql.Open("pgx", scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })
	return pgStore.SQLiteStore, rawDB
}

func TestPhase2ExitPostgresWorkerSessionsPrimaryFailoverWorkerLossAndScenario21(t *testing.T) {
	store, pgSQL := openWP25PostgresStore(t)
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.json")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x91}, 32), bytes.Repeat([]byte{0x92}, 32))

	startPGNode := func(id string, maxSlots int) *wp24TestNode {
		t.Helper()
		t.Setenv("APEXLOAD_CONTROLLER_ID", id)
		srv := NewServer(ServerConfig{
			Addr:                  "127.0.0.1:0",
			Store:                 store,
			HAExecutionLeadership: true,
			ScaleOutEnabled:       true,
			ScaleOutMaxSlots:      maxSlots,
			ScaleOutStandbys:      1,
			ScaleOutPeerKeyFile:   keyPath,
			ScaleOutPeerScheme:    "http",
			AllowedOrigins:        []string{"https://dashboard.example"},
		})
		srv.captureStartupAuthSettings()
		go srv.hub.Run()
		hs := httptest.NewServer(srv.httpServer.Handler)
		srv.setBoundAddr(strings.TrimPrefix(hs.URL, "http://"))
		t.Cleanup(func() {
			if srv.scriptDebug != nil {
				srv.scriptDebug.Close()
			}
			if srv.browserReplay != nil {
				srv.browserReplay.Close()
			}
			if srv.hub != nil {
				srv.hub.Stop()
			}
			if srv.leadership != nil {
				srv.leadership.relinquish()
			}
			hs.Close()
		})
		return &wp24TestNode{srv: srv, http: hs}
	}

	primary := startPGNode("phase2-pg-primary", 2)
	worker := startPGNode("phase2-pg-worker-1", 2)
	standby := startPGNode("phase2-pg-standby", 2)

	// Register all three instances first so fixed-mode standby reserve sees standby capacity.
	ctx := context.Background()
	for _, srv := range []*Server{primary.srv, worker.srv, standby.srv} {
		if err := srv.registerControllerInstanceOnce(ctx); err != nil {
			t.Fatalf("registerControllerInstanceOnce(%s): %v", srv.controllerID, err)
		}
	}

	acquireAndAwaitWP24Slot(t, primary, 0)
	acquireAndAwaitWP24Slot(t, worker, 1)
	// Hold standby until we intentionally simulate primary failover.
	standby.srv.leadership.setContendGate(func() bool { return false })

	for _, srv := range []*Server{primary.srv, worker.srv} {
		if err := srv.registerControllerInstanceOnce(ctx); err != nil {
			t.Fatalf("refreshControllerInstance(%s): %v", srv.controllerID, err)
		}
	}
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer targetSrv.Close()

	// 1. Session created via primary places on worker slot 1 and persists worker slot + owner in PostgreSQL.
	startBody, _ := json.Marshal(ScriptDebugStartRequest{
		StartPaused: true,
		ProjectID:   storage.DefaultProjectID,
		Script: &dsl.Script{
			Name:      "Phase2 PG Worker Session",
			Version:   "1.0.0",
			Protocol:  "http",
			ProjectID: storage.DefaultProjectID,
			Config:    dsl.ScriptConfig{BaseURL: targetSrv.URL},
			Actions: []dsl.Action{
				{Name: "a1", Type: "request", Method: "GET", Target: "/a1"},
				{Name: "a2", Type: "request", Method: "GET", Target: "/a2"},
			},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts/debug/sessions", bytes.NewReader(startBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST debug/sessions: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST debug/sessions = %d %s", resp.StatusCode, raw)
	}
	var started ScriptDebugStartResponse
	_ = json.Unmarshal(raw, &started)
	sid := started.DebugSessionID

	_, wantWorkerOwner, _ := worker.srv.leadership.executionLeaseTermWithName()
	info, err := store.LookupReplaySessionLeaseContext(ctx, sid)
	if err != nil || !info.Exists || info.ExecutionSlot != 1 || info.ExecutionLeaseOwner != wantWorkerOwner {
		t.Fatalf("PG session lease info = %+v (err=%v), want slot=1 owner=%q", info, err, wantWorkerOwner)
	}
	if _, ok := worker.srv.scriptDebug.Get(sid); !ok {
		t.Fatalf("expected session %s hosted on worker", sid)
	}

	// 2. Scenario 21 (non-slot-aware SQL session + CheckScaleOutDisableBlockersContext):
	// A raw PostgreSQL transaction without SET LOCAL apexload.slot_aware = '1' must be rejected from acquiring slot 0.
	blockers, err := store.CheckScaleOutDisableBlockersContext(ctx)
	if err != nil {
		t.Fatalf("CheckScaleOutDisableBlockersContext: %v", err)
	}
	if !blockers.Any() || !blockers.LiveWorkerLeases || !blockers.ActiveWorkerSessions {
		t.Fatalf("expected active worker lease + session blockers, got %+v", blockers)
	}

	// Verify DB trigger rejects non-slot-aware acquisition of controller-execution-leader while slot 1 is live/active.
	rawTx, err := pgSQL.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx raw: %v", err)
	}
	_, triggerErr := rawTx.ExecContext(ctx, `
		INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation)
		VALUES ('controller-execution-leader', 'old-build-owner', NOW(), NOW() + INTERVAL '30 seconds', NOW(), 99)
		ON CONFLICT (name) DO UPDATE SET owner_id = EXCLUDED.owner_id, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at, generation = scheduler_leases.generation + 1
	`)
	_ = rawTx.Rollback()
	if triggerErr == nil || !strings.Contains(triggerErr.Error(), "non-slot-aware controller") {
		t.Fatalf("expected Scenario 21 DB trigger error for non-slot-aware leader write, got %v", triggerErr)
	}

	// 3. Load tests still run ONLY on primary slot 0 (workers reject run creation / only primary creates slot 0 runs).
	storedTestScript, storeScriptErr := primary.srv.runner.StoreScriptDurable(&dsl.Script{
		ID:        "phase2-exit-load-script",
		Name:      "Phase2 Load Script",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: targetSrv.URL},
		Actions:   []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/load"}},
	})
	if storeScriptErr != nil {
		t.Fatalf("StoreScriptDurable: %v", storeScriptErr)
	}
	testReqBody := fmt.Sprintf(`{"name":"Phase2 Primary Only Test","duration":"1s","groups":[{"name":"g1","script_id":%q,"vusers":1}]}`, storedTestScript.ID)
	testReq, _ := http.NewRequest(http.MethodPost, worker.http.URL+"/api/v1/tests", strings.NewReader(testReqBody))
	testReq.Header.Set("Content-Type", "application/json")
	testResp, err := http.DefaultClient.Do(testReq)
	if err != nil {
		t.Fatalf("POST /api/v1/tests via worker: %v", err)
	}
	testRaw, _ := io.ReadAll(testResp.Body)
	_ = testResp.Body.Close()
	if testResp.StatusCode != http.StatusCreated && testResp.StatusCode != http.StatusAccepted && testResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/tests via worker = %d %s", testResp.StatusCode, testRaw)
	}
	var createdTest struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(testRaw, &createdTest)
	if createdTest.ID == "" {
		t.Fatalf("missing test ID in %s", testRaw)
	}
	rec, slotErr := store.GetTest(createdTest.ID)
	if slotErr != nil || rec == nil || rec.ExecutionSlot != 0 {
		t.Fatalf("GetTest(%s).ExecutionSlot = (%+v, %v), want 0 (primary only in Phase 2)", createdTest.ID, rec, slotErr)
	}
	if _, ok := primary.srv.runner.GetTestSummary(createdTest.ID); !ok {
		t.Fatalf("expected test %s on primary runner", createdTest.ID)
	}
	// Stop test cleanly.
	stopTestReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/tests/"+createdTest.ID+"/stop", nil)
	if stResp, stErr := http.DefaultClient.Do(stopTestReq); stErr == nil {
		_ = stResp.Body.Close()
	}

	// 4. Primary loss and standby takeover of slot 0: active session on worker slot 1 survives and stays controllable.
	primary.srv.leadership.relinquish()
	standby.srv.leadership.setContendGate(nil)
	acquireAndAwaitWP24Slot(t, standby, 0)
	if err := standby.srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("register new primary: %v", err)
	}
	// New primary forwards session step/get cleanly to surviving worker slot 1.
	stepReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/script-debug/sessions/"+sid+"/step", strings.NewReader(`{}`))
	stepReq.Header.Set("Content-Type", "application/json")
	stepResp, err := http.DefaultClient.Do(stepReq)
	if err != nil {
		t.Fatalf("POST step via new primary: %v", err)
	}
	stepRaw, _ := io.ReadAll(stepResp.Body)
	_ = stepResp.Body.Close()
	if stepResp.StatusCode != http.StatusOK {
		t.Fatalf("worker session control after primary failover = %d %s, want 200", stepResp.StatusCode, stepRaw)
	}

	// 5. Worker loss (ungraceful crash + expired worker slot lease): requests return 410 Gone (code: "session_host_lost") and new primary sweep frees ID.
	worker.http.Close()
	worker.srv.leadership.setContendGate(func() bool { return false })
	if err := store.ReleaseSchedulerLeaseContext(ctx, "controller-execution-slot-1", wantWorkerOwner); err != nil {
		t.Fatalf("expire worker slot 1 lease in PG: %v", err)
	}
	standby.srv.invalidateSlotPeerCache(1)
	getDeadReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/script-debug/sessions/"+sid, nil)
	getDeadResp, err := http.DefaultClient.Do(getDeadReq)
	if err != nil {
		t.Fatalf("GET dead-worker session: %v", err)
	}
	deadRaw, _ := io.ReadAll(getDeadResp.Body)
	_ = getDeadResp.Body.Close()
	if getDeadResp.StatusCode != http.StatusGone || !strings.Contains(string(deadRaw), `"session_host_lost"`) {
		t.Fatalf("GET dead-worker session = %d %s, want 410 session_host_lost", getDeadResp.StatusCode, deadRaw)
	}

	// New primary sweeps dead worker session rows in PG and frees the session ID.
	swept, sweepErr := standby.srv.sweepDeadSlotReplaySessionLeases(ctx)
	if sweepErr != nil || swept != 1 {
		t.Fatalf("sweepDeadSlotReplaySessionLeases(PG) = (%d, %v), want (1, nil)", swept, sweepErr)
	}
	sweptInfo, err := store.LookupReplaySessionLeaseContext(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	if sweptInfo.Exists {
		t.Fatalf("expected swept session %s removed in PG, still exists: %+v", sid, sweptInfo)
	}
}
