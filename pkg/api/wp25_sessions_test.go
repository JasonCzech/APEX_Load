package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jasonczech/apexload/pkg/dsl"
	_ "github.com/jasonczech/apexload/pkg/protocol/builtin"
	"github.com/jasonczech/apexload/pkg/storage"
)

func setupWP25Cluster(t *testing.T, configureAuth func(*AuthSettings)) (store *multiSlotMemoryLeaseStore, keyPath string, primary, worker, standby *wp24TestNode) {
	t.Helper()
	store = newMultiSlotMemoryLeaseStore(t, "wp25.db")
	dir := t.TempDir()
	keyPath = filepath.Join(dir, "peer.json")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x81}, 32), bytes.Repeat([]byte{0x82}, 32))

	primary = startWP24ControllerNode(t, store, "wp25-primary", keyPath)
	worker = startWP24ControllerNode(t, store, "wp25-worker-1", keyPath)
	standby = startWP24ControllerNode(t, store, "wp25-standby", keyPath)
	for _, srv := range []*Server{primary.srv, worker.srv, standby.srv} {
		go srv.hub.Run()
	}
	t.Cleanup(func() {
		for _, srv := range []*Server{primary.srv, worker.srv, standby.srv} {
			if srv.scriptDebug != nil {
				srv.scriptDebug.Close()
			}
			if srv.browserReplay != nil {
				srv.browserReplay.Close()
			}
			if srv.hub != nil {
				srv.hub.Stop()
			}
		}
	})

	acquireAndAwaitWP24Slot(t, primary, 0)
	acquireAndAwaitWP24Slot(t, worker, 1)
	standby.srv.leadership.setContendGate(func() bool { return false })

	if configureAuth != nil {
		settings := primary.srv.runner.GetSystemSettings()
		configureAuth(&settings.Auth)
		if _, err := primary.srv.runner.UpdateSystemSettings(settings); err != nil {
			t.Fatalf("UpdateSystemSettings(primary): %v", err)
		}
		primary.srv.captureStartupAuthSettings()
		worker.srv.runner.refreshSystemSettingsFromStore(true)
		worker.srv.captureStartupAuthSettings()
		standby.srv.runner.refreshSystemSettingsFromStore(true)
		standby.srv.captureStartupAuthSettings()
	}

	ctx := context.Background()
	for _, srv := range []*Server{primary.srv, worker.srv, standby.srv} {
		if err := srv.registerControllerInstanceOnce(ctx); err != nil {
			t.Fatalf("registerControllerInstanceOnce(%s): %v", srv.controllerID, err)
		}
	}
	return store, keyPath, primary, worker, standby
}

func upsertWP25InstanceRecord(t *testing.T, store storage.Store, srv *Server, slot *int, state string, loadMilli int64) {
	t.Helper()
	registry, ok := store.(controllerInstanceStore)
	if !ok {
		t.Fatal("store does not implement controllerInstanceStore")
	}
	if _, err := registry.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID:                srv.controllerID,
		ProcessNonce:      srv.processNonce,
		InternalAddr:      srv.controllerInternalAddress(),
		BuildVersion:      "2.5.0-test",
		BuildCommit:       "wp25test",
		ExecutionSlot:     slot,
		State:             state,
		WrappingKeyStatus: "healthy",
		LoadScoreMilli:    loadMilli,
	}, 30*time.Second); err != nil {
		t.Fatalf("UpsertControllerInstanceContext(%s): %v", srv.controllerID, err)
	}
}

func saveWP25TrustedUsers(t *testing.T, store *multiSlotMemoryLeaseStore, projectID string) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: "WP25 Project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject(%s): %v", projectID, err)
	}
	users := []struct {
		id, subject, scopeType, scopeID, role string
	}{
		{"u-wp25-admin", "admin@example.com", "global", "", RoleSystemAdmin},
		{"u-wp25-editor", "editor@example.com", "project", projectID, RoleEditor},
		{"u-wp25-viewer", "viewer@example.com", "project", projectID, RoleViewer},
	}
	for _, u := range users {
		if err := store.SaveUser(&storage.User{
			ID:          u.id,
			Subject:     u.subject,
			DisplayName: u.subject,
			Email:       u.subject,
			Active:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			t.Fatalf("SaveUser(%s): %v", u.subject, err)
		}
		if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{
			ID:        "bind-" + u.id,
			UserID:    u.id,
			ScopeType: u.scopeType,
			ScopeID:   u.scopeID,
			Role:      u.role,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveUserRoleBinding(%s): %v", u.subject, err)
		}
	}
}

func startPausedDebugHTTPTarget(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"path":"`+r.URL.Path+`"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestWP25SessionPlacementLoadTieBreakerAndHopAvoidance(t *testing.T) {
	store, _, primary, worker, _ := setupWP25Cluster(t, nil)
	targetSrv := startPausedDebugHTTPTarget(t)
	ctx := context.Background()

	slot0 := 0
	slot1 := 1
	// Equal load (100 milli) between primary (slot 0) and worker (slot 1): tie-breaker must prefer worker slot >= 1.
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "accepting", 100)
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 100)

	startDebug := func(via *wp24TestNode) string {
		body, _ := json.Marshal(ScriptDebugStartRequest{
			StartPaused: true,
			Script: &dsl.Script{
				Name:     "WP25 Debug Placement",
				Version:  "1.0.0",
				Protocol: "http",
				Config:   dsl.ScriptConfig{BaseURL: targetSrv.URL},
				Actions: []dsl.Action{
					{Name: "step-1", Type: "request", Method: "GET", Target: "/one"},
					{Name: "step-2", Type: "request", Method: "GET", Target: "/two"},
				},
			},
		})
		req, _ := http.NewRequest(http.MethodPost, via.http.URL+"/api/v1/scripts/debug/sessions", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST debug/sessions: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST debug/sessions status = %d %s", resp.StatusCode, raw)
		}
		var out ScriptDebugStartResponse
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode debug start: %v", err)
		}
		return out.DebugSessionID
	}

	sid1 := startDebug(primary)
	_, wantWorkerOwner, _ := worker.srv.leadership.executionLeaseTermWithName()
	info1, err := store.LookupReplaySessionLeaseContext(ctx, sid1)
	if err != nil || !info1.Exists || info1.ExecutionSlot != 1 || info1.ExecutionLeaseOwner != wantWorkerOwner {
		t.Fatalf("sid1 lease info = %+v (err=%v), want slot=1 owner=%q", info1, err, wantWorkerOwner)
	}
	if _, ok := worker.srv.scriptDebug.Get(sid1); !ok {
		t.Fatalf("expected sid1 hosted in worker.srv.scriptDebug")
	}
	if _, ok := primary.srv.scriptDebug.Get(sid1); ok {
		t.Fatalf("did not expect sid1 hosted on primary.srv.scriptDebug")
	}
	// Stop cleanly to free slot.
	stopReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/script-debug/sessions/"+sid1+"/stop", nil)
	stopResp, err := http.DefaultClient.Do(stopReq)
	if err != nil || stopResp.StatusCode != http.StatusOK {
		t.Fatalf("stop sid1 = (%v, %v)", stopResp, err)
	}
	_ = stopResp.Body.Close()

	// Classic replay route also places on worker when worker has equal/lower load.
	replayBody, _ := json.Marshal(ReplayScriptRequest{
		ReplaySessionID: "",
		Script: &dsl.Script{
			Name:     "WP25 Classic Replay Placement",
			Version:  "1.0.0",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: targetSrv.URL},
			Actions:  []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/replay"}},
		},
	})
	replayReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts/replay", bytes.NewReader(replayBody))
	replayReq.Header.Set("Content-Type", "application/json")
	replayResp, err := http.DefaultClient.Do(replayReq)
	if err != nil {
		t.Fatalf("POST /scripts/replay: %v", err)
	}
	replayRaw, _ := io.ReadAll(replayResp.Body)
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /scripts/replay = %d %s", replayResp.StatusCode, replayRaw)
	}

	// Higher load on worker (700 > 100 on primary) selects primary slot 0.
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 700)
	sid2 := startDebug(worker)
	info2, err := store.LookupReplaySessionLeaseContext(ctx, sid2)
	if err != nil || !info2.Exists || info2.ExecutionSlot != 0 {
		t.Fatalf("sid2 lease info with worker load 700 > primary 100 = %+v (err=%v), want slot=0", info2, err)
	}
	if _, ok := primary.srv.scriptDebug.Get(sid2); !ok {
		t.Fatalf("expected sid2 hosted on primary when primary has lower load")
	}

	// Saturated worker (even with load 50 < primary 100) is skipped in favor of accepting primary.
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "saturated", 50)
	sid3 := startDebug(primary)
	info3, err := store.LookupReplaySessionLeaseContext(ctx, sid3)
	if err != nil || !info3.Exists || info3.ExecutionSlot != 0 {
		t.Fatalf("sid3 lease info with saturated worker = %+v (err=%v), want slot=0", info3, err)
	}

	// Hop == 1 create request executes locally on receiving accepting target even if another slot has lower load.
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "accepting", 600)
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 100)
	hopBody, _ := json.Marshal(ScriptDebugStartRequest{
		StartPaused: true,
		Script: &dsl.Script{
			Name:     "WP25 Hop1 Local Create",
			Version:  "1.0.0",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: targetSrv.URL},
			Actions:  []dsl.Action{{Name: "step-1", Type: "request", Method: "GET", Target: "/hop1"}},
		},
	})
	hopReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts/debug/sessions", bytes.NewReader(hopBody))
	hopReq.Header.Set("Content-Type", "application/json")
	hopReq.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
	if err := worker.srv.signPeerRequest(hopReq, "10.0.0.5", "http", time.Now().UTC()); err != nil {
		t.Fatalf("signPeerRequest: %v", err)
	}
	hopResp, err := http.DefaultClient.Do(hopReq)
	if err != nil {
		t.Fatalf("hop==1 create: %v", err)
	}
	hopRaw, _ := io.ReadAll(hopResp.Body)
	_ = hopResp.Body.Close()
	if hopResp.StatusCode != http.StatusOK {
		t.Fatalf("hop==1 create = %d %s", hopResp.StatusCode, hopRaw)
	}
	var hopOut ScriptDebugStartResponse
	_ = json.Unmarshal(hopRaw, &hopOut)
	info4, _ := store.LookupReplaySessionLeaseContext(ctx, hopOut.DebugSessionID)
	if !info4.Exists || info4.ExecutionSlot != 0 {
		t.Fatalf("hop==1 create lease info = %+v, want local execution_slot=0", info4)
	}
}

func TestWP25CrossInstanceSessionControlBodyPeekAndPerSessionWS(t *testing.T) {
	store, _, primary, worker, standby := setupWP25Cluster(t, func(auth *AuthSettings) {
		*auth = AuthSettings{
			Mode:              authModeTrustedHeaders,
			UserHeader:        "X-Auth-User",
			NameHeader:        "X-Auth-Name",
			EmailHeader:       "X-Auth-Email",
			TrustedProxyCIDRs: []string{"127.0.0.1/32", "::1/128", "192.0.2.0/24"},
		}
	})
	const projectID = "proj-wp25"
	saveWP25TrustedUsers(t, store, projectID)

	slot0 := 0
	slot1 := 1
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "accepting", 100)
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 100)

	targetSrv := startPausedDebugHTTPTarget(t)
	scriptDef := &dsl.Script{
		ID:        "wp25-script-1",
		Name:      "WP25 Stored Script",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: projectID,
		Config:    dsl.ScriptConfig{BaseURL: targetSrv.URL},
		Actions: []dsl.Action{
			{Name: "one", Type: "request", Method: "GET", Target: "/one"},
			{Name: "two", Type: "request", Method: "GET", Target: "/two"},
			{Name: "three", Type: "request", Method: "GET", Target: "/three"},
		},
	}
	stored, err := primary.srv.runner.StoreScriptDurable(scriptDef)
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	for _, srv := range []*Server{worker.srv, standby.srv} {
		srv.runner.mu.Lock()
		srv.runner.scripts[stored.ID] = stored
		srv.runner.mu.Unlock()
	}

	digest, err := scriptCorrelationActionGraphDigest(stored.Script)
	if err != nil {
		t.Fatalf("scriptCorrelationActionGraphDigest: %v", err)
	}
	saveEncryptedRecordingTestBaseline(t, primary.srv, stored.ID, digest, 1, []storage.ScriptRecordingObservation{
		{ID: 1, RequestURL: targetSrv.URL + "/one", ResponseBody: `{"ok":true}`},
	})

	doEditorReq := func(node *wp24TestNode, method, path, body string, subject string) (int, []byte) {
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, node.http.URL+path, rdr)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-Auth-User", subject)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s (%s): %v", method, path, node.srv.controllerID, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, raw
	}

	// Start paused session through standby -> placed on worker slot 1.
	startPayload, _ := json.Marshal(ScriptDebugStartRequest{StartPaused: true, ProjectID: projectID})
	code, raw := doEditorReq(standby, http.MethodPost, "/api/v1/scripts/"+stored.ID+"/debug/sessions", string(startPayload), "editor@example.com")
	if code != http.StatusOK {
		t.Fatalf("start debug session via standby = %d %s", code, raw)
	}
	var started ScriptDebugStartResponse
	if err := json.Unmarshal(raw, &started); err != nil {
		t.Fatalf("decode start response: %v", err)
	}
	sid := started.DebugSessionID
	if _, ok := worker.srv.scriptDebug.Get(sid); !ok {
		t.Fatalf("expected session %s on worker", sid)
	}

	// Open per-session WS stream directly on worker AND relayed via standby as editor.
	dialDebugWS := func(node *wp24TestNode, path, subject string) (*websocket.Conn, *http.Response, error) {
		wsURL := "ws" + strings.TrimPrefix(node.http.URL, "http") + path
		hdr := http.Header{}
		hdr.Set("X-Auth-User", subject)
		hdr.Set("Origin", "https://dashboard.example")
		return websocket.DefaultDialer.Dial(wsURL, hdr)
	}

	// Viewer must be refused 403 on per-session debug stream.
	_, viewerResp, viewerErr := dialDebugWS(standby, "/api/v1/script-debug/sessions/"+sid+"/events", "viewer@example.com")
	if viewerErr == nil || viewerResp == nil || viewerResp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer /events = (%v, %+v), want 403", viewerErr, viewerResp)
	}

	wsDirect, respDirect, err := dialDebugWS(worker, "/api/v1/script-debug/sessions/"+sid+"/events", "editor@example.com")
	if err != nil {
		t.Fatalf("editor direct /events failed (resp=%+v): %v", respDirect, err)
	}
	defer wsDirect.Close()

	wsRelayed, respRelayed, err := dialDebugWS(standby, "/api/v1/script-debug/sessions/"+sid+"/events", "editor@example.com")
	if err != nil {
		t.Fatalf("editor relayed /events via standby failed (resp=%+v): %v", respRelayed, err)
	}
	defer wsRelayed.Close()

	// Shared /api/v1/ws must NOT deliver script_debug_* messages.
	wsShared, respShared, err := dialDebugWS(worker, "/api/v1/ws?project_id="+projectID, "editor@example.com")
	if err != nil {
		t.Fatalf("editor /api/v1/ws failed (resp=%+v): %v", respShared, err)
	}
	defer wsShared.Close()

	readMsgType := func(conn *websocket.Conn, timeout time.Duration) (string, map[string]any, error) {
		_ = conn.SetReadDeadline(time.Now().Add(timeout))
		_, data, err := conn.ReadMessage()
		if err != nil {
			return "", nil, err
		}
		var env map[string]any
		_ = json.Unmarshal(data, &env)
		tp, _ := env["type"].(string)
		return tp, env, nil
	}

	// Ensure all three WebSocket connections are registered with worker's hub before emitting session events.
	regDeadline := time.Now().Add(2 * time.Second)
	for worker.srv.hub.ClientCount() < 3 && time.Now().Before(regDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// Another session's debug event must never leak onto sid's stream.
	worker.srv.hub.BroadcastScopedJSON("", projectID, map[string]any{
		"type":             "script_debug_paused",
		"debug_session_id": "other-unrelated-session",
		"project_id":       projectID,
	})
	// Now emit real step/resume/pause commands across primary/standby/worker!
	// Use GET -> wait paused -> step -> wait paused -> resume -> wait completion.
	waitPaused := func(via *wp24TestNode, minLogs int) {
		deadline := time.Now().Add(3 * time.Second)
		for {
			st, b := doEditorReq(via, http.MethodGet, "/api/v1/script-debug/sessions/"+sid, "", "editor@example.com")
			if st != http.StatusOK {
				t.Fatalf("GET session via %s = %d %s", via.srv.controllerID, st, b)
			}
			var sr ScriptDebugSessionResponse
			if err := json.Unmarshal(b, &sr); err == nil && sr.Session != nil && sr.Session.Status == "paused" && len(sr.Session.Logs) >= minLogs {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for session %s paused (minLogs=%d) via %s: %s", sid, minLogs, via.srv.controllerID, b)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitPaused(primary, 0)
	var preStep ScriptDebugSessionResponse
	_, preRaw := doEditorReq(primary, http.MethodGet, "/api/v1/script-debug/sessions/"+sid, "", "editor@example.com")
	_ = json.Unmarshal(preRaw, &preStep)
	minAfterStep := 1
	if preStep.Session != nil {
		minAfterStep = len(preStep.Session.Logs) + 1
	}
	if st, b := doEditorReq(standby, http.MethodPost, "/api/v1/script-debug/sessions/"+sid+"/step", `{}`, "editor@example.com"); st != http.StatusOK {
		t.Fatalf("POST /step via %s = %d %s", standby.srv.controllerID, st, b)
	}
	waitPaused(primary, minAfterStep)
	if st, b := doEditorReq(primary, http.MethodPost, "/api/v1/script-debug/sessions/"+sid+"/resume", "", "editor@example.com"); st != http.StatusOK {
		t.Fatalf("POST /resume via %s = %d %s", primary.srv.controllerID, st, b)
	}

	// Verify both direct and relayed /events streams receive sid's script_debug_* event and never the unrelated session.
	for name, conn := range map[string]*websocket.Conn{"direct": wsDirect, "relayed": wsRelayed} {
		gotForSID := false
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			tp, env, rErr := readMsgType(conn, 400*time.Millisecond)
			if rErr != nil {
				break
			}
			dsid, _ := env["debug_session_id"].(string)
			if dsid == "other-unrelated-session" {
				t.Fatalf("%s /events leaked unrelated session message: %+v", name, env)
			}
			if strings.HasPrefix(tp, "script_debug_") && dsid == sid {
				gotForSID = true
				break
			}
		}
		if !gotForSID {
			t.Fatalf("%s /events did not receive any script_debug_* event for %s", name, sid)
		}
	}

	// Shared /api/v1/ws must receive ZERO script_debug_* messages.
	if tp, env, rErr := readMsgType(wsShared, 250*time.Millisecond); rErr == nil && strings.HasPrefix(tp, "script_debug_") {
		t.Fatalf("/api/v1/ws unexpectedly delivered %s: %+v", tp, env)
	}

	// Wait for the resumed debug session to reach terminal state and drain any pre-revocation
	// events already in the WebSocket TCP receive buffer before revoking the editor role.
	waitDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitDeadline) {
		st, b := doEditorReq(standby, http.MethodGet, "/api/v1/script-debug/sessions/"+sid, "", "editor@example.com")
		if st == http.StatusOK && (strings.Contains(string(b), `"completed"`) || strings.Contains(string(b), `"failed"`) || strings.Contains(string(b), `"stopped"`)) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	for {
		if _, _, drainErr := readMsgType(wsDirect, 100*time.Millisecond); drainErr != nil {
			break
		}
	}

	// Revoking editor role stops debug stream delivery on next broadcast check.
	if err := store.DeleteUserRoleBinding("bind-u-wp25-editor"); err != nil {
		t.Fatalf("DeleteUserRoleBinding: %v", err)
	}
	worker.srv.hub.BroadcastScopedJSON("", projectID, map[string]any{
		"type":             "script_debug_event",
		"debug_session_id": sid,
		"project_id":       projectID,
	})
	deadline := time.Now().Add(2 * time.Second)
	closedAfterRevoke := false
	for time.Now().Before(deadline) {
		tp, env, rErr := readMsgType(wsDirect, 250*time.Millisecond)
		if rErr != nil {
			closedAfterRevoke = true
			break
		}
		if tp == "script_debug_event" {
			t.Fatalf("revoked editor still received script_debug_event: %+v", env)
		}
	}
	if !closedAfterRevoke {
		t.Fatalf("expected direct /events WS to close after editor role revocation")
	}

	// Restore editor role, then test POST /scripts/{id}/diagnose-replay via standby.
	if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{
		ID:        "bind-u-wp25-editor",
		UserID:    "u-wp25-editor",
		ScopeType: "project",
		ScopeID:   projectID,
		Role:      RoleEditor,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("restore editor role: %v", err)
	}

	// Request goes to standby -> peeks replay_session_id -> resolves owner slot 1 (worker) -> diagnoses against worker evidence.
	diagBody := fmt.Sprintf(`{"replay_session_id":%q}`, sid)
	diagCode, diagRaw := doEditorReq(standby, http.MethodPost, "/api/v1/scripts/"+stored.ID+"/diagnose-replay", diagBody, "editor@example.com")
	if diagCode != http.StatusOK {
		t.Fatalf("POST diagnose-replay via standby = %d %s, want 200", diagCode, diagRaw)
	}
}

func TestWP25HostLossRetainedFallbackSweepCapsAndRecorderPinning(t *testing.T) {
	archiveRoot := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)

	store, _, primary, worker, standby := setupWP25Cluster(t, func(auth *AuthSettings) {
		*auth = AuthSettings{
			Mode:              authModeTrustedHeaders,
			UserHeader:        "X-Auth-User",
			NameHeader:        "X-Auth-Name",
			EmailHeader:       "X-Auth-Email",
			TrustedProxyCIDRs: []string{"127.0.0.1/32", "::1/128", "192.0.2.0/24"},
		}
	})
	const projectID = "proj-wp25-sec"
	saveWP25TrustedUsers(t, store, projectID)

	slot0 := 0
	slot1 := 1
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "accepting", 100)
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 100)
	targetSrv := startPausedDebugHTTPTarget(t)

	// 1. Proxy recorder routes remain pinned to primary slot 0 (P6).
	for _, via := range []*wp24TestNode{worker, standby, primary} {
		req, _ := http.NewRequest(http.MethodGet, via.http.URL+"/api/v1/recorder/status?project_id="+projectID, nil)
		req.Header.Set("X-Auth-User", "editor@example.com")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET recorder/status via %s: %v", via.srv.controllerID, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET recorder/status via %s status = %d, want 200", via.srv.controllerID, resp.StatusCode)
		}
	}

	// 2. Durable retained browser-replay session on worker survives worker loss and remains readable via standby (RetainedReadLocalFallback).
	harDir := t.TempDir()
	harPath := publishFakeReplayHAR(t, harDir, "wp25-retained", "retained-native-wp25")
	protoName := registerReplayHARProtocol(t, harDir, func() []string { return []string{harPath} }, nil)
	on := true
	if _, err := worker.srv.browserReplay.Start("", &dsl.Script{
		Name:      "WP25 Retained Browser Replay",
		Protocol:  protoName,
		Version:   "1.0.0",
		ProjectID: projectID,
		Actions:   []dsl.Action{{Name: "open", Type: "browser_navigate", Target: "/"}},
	}, BrowserReplayStartRequest{ReplaySessionID: "wp25-retained-br", RecordHAR: &on}); err != nil {
		t.Fatalf("worker browserReplay.Start: %v", err)
	}
	termBR := waitBrowserReplayTerminal(t, worker.srv.browserReplay, "wp25-retained-br", 10*time.Second)
	if termBR.ArtifactDurability() != "durable" {
		t.Fatalf("worker artifact durability = %q, want durable", termBR.ArtifactDurability())
	}

	// 3. Create one live session on primary (slot 0) and one live paused debug session on worker (slot 1).
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "saturated", 900)
	startOnPrimaryBody, _ := json.Marshal(ScriptDebugStartRequest{
		StartPaused: true,
		ProjectID:   projectID,
		Script: &dsl.Script{
			Name:      "WP25 Primary Live",
			Version:   "1.0.0",
			Protocol:  "http",
			ProjectID: projectID,
			Config:    dsl.ScriptConfig{BaseURL: targetSrv.URL},
			Actions:   []dsl.Action{{Name: "p1", Type: "request", Method: "GET", Target: "/p"}},
		},
	})
	pReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts/debug/sessions", bytes.NewReader(startOnPrimaryBody))
	pReq.Header.Set("Content-Type", "application/json")
	pReq.Header.Set("X-Auth-User", "editor@example.com")
	pResp, err := http.DefaultClient.Do(pReq)
	if err != nil || pResp.StatusCode != http.StatusOK {
		t.Fatalf("start primary session: (%v, %v)", pResp, err)
	}
	var primaryStart ScriptDebugStartResponse
	_ = json.NewDecoder(pResp.Body).Decode(&primaryStart)
	_ = pResp.Body.Close()

	// Switch worker back to accepting at equal load so next session lands on worker slot 1.
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 100)
	wReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts/debug/sessions", bytes.NewReader(startOnPrimaryBody))
	wReq.Header.Set("Content-Type", "application/json")
	wReq.Header.Set("X-Auth-User", "editor@example.com")
	wResp, err := http.DefaultClient.Do(wReq)
	if err != nil || wResp.StatusCode != http.StatusOK {
		t.Fatalf("start worker session: (%v, %v)", wResp, err)
	}
	var workerStart ScriptDebugStartResponse
	_ = json.NewDecoder(wResp.Body).Decode(&workerStart)
	_ = wResp.Body.Close()
	workerSID := workerStart.DebugSessionID
	if _, ok := worker.srv.scriptDebug.Get(workerSID); !ok {
		t.Fatalf("expected workerSID %s on worker", workerSID)
	}

	// Simulate ungraceful worker host loss (SIGKILL / pod eviction + slot lease expiry):
	// active session leases stay in storage until the primary's dead-slot sweep reclaims them.
	_, wantWorkerOwner, _ := worker.srv.leadership.executionLeaseTermWithName()
	worker.http.Close()
	worker.srv.leadership.setContendGate(func() bool { return false })
	if err := store.ReleaseSchedulerLeaseContext(context.Background(), "controller-execution-slot-1", wantWorkerOwner); err != nil {
		t.Fatalf("expire worker slot 1 lease: %v", err)
	}
	primary.srv.invalidateSlotPeerCache(1)
	standby.srv.invalidateSlotPeerCache(1)

	// Unauthenticated caller must receive 401 (never 410 existence oracle).
	unauthReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/script-debug/sessions/"+workerSID, nil)
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated dead-worker session GET = %d, want 401", unauthResp.StatusCode)
	}

	// Viewer must receive 403 (scriptDebugSessionViewAuth requires editor+; never 410).
	viewerReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/script-debug/sessions/"+workerSID, nil)
	viewerReq.Header.Set("X-Auth-User", "viewer@example.com")
	viewerResp, err := http.DefaultClient.Do(viewerReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = viewerResp.Body.Close()
	if viewerResp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer dead-worker session GET = %d, want 403", viewerResp.StatusCode)
	}

	// Authorized editor receives 410 Gone with code="session_host_lost".
	edReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/script-debug/sessions/"+workerSID, nil)
	edReq.Header.Set("X-Auth-User", "editor@example.com")
	edResp, err := http.DefaultClient.Do(edReq)
	if err != nil {
		t.Fatal(err)
	}
	edBody, _ := io.ReadAll(edResp.Body)
	_ = edResp.Body.Close()
	if edResp.StatusCode != http.StatusGone || !strings.Contains(string(edBody), `"session_host_lost"`) {
		t.Fatalf("editor dead-worker session GET = %d %s, want 410 session_host_lost", edResp.StatusCode, edBody)
	}

	// Transient lease lookup unavailability must return retryable 503, NEVER 410.
	origStore := standby.srv.store
	origLeadStore := standby.srv.leadership.store
	unavailStore := &unavailableSchedulerLeaseTestStore{multiSlotMemoryLeaseStore: store}
	standby.srv.store = unavailStore
	standby.srv.leadership.store = unavailStore
	standby.srv.invalidateSlotPeerCache(1)
	unavailReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/script-debug/sessions/"+workerSID, nil)
	unavailReq.Header.Set("X-Auth-User", "editor@example.com")
	unavailResp, err := http.DefaultClient.Do(unavailReq)
	standby.srv.store = origStore
	standby.srv.leadership.store = origLeadStore
	if err != nil {
		t.Fatal(err)
	}
	unavailBody, _ := io.ReadAll(unavailResp.Body)
	_ = unavailResp.Body.Close()
	if unavailResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("transient lease lookup unavailability = %d %s, want 503 (never 410)", unavailResp.StatusCode, unavailBody)
	}
	// Retained durable browser-replay reads still succeed locally with 200 after worker loss.
	for _, tc := range []struct {
		suffix  string
		subject string
	}{
		{"", "viewer@example.com"},
		{"/har", "editor@example.com"},
		{"/evidence", "editor@example.com"},
	} {
		rReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/browser-replay/sessions/wp25-retained-br"+tc.suffix, nil)
		rReq.Header.Set("X-Auth-User", tc.subject)
		rResp, err := http.DefaultClient.Do(rReq)
		if err != nil {
			t.Fatalf("GET retained %s: %v", tc.suffix, err)
		}
		_ = rResp.Body.Close()
		if rResp.StatusCode != http.StatusOK {
			t.Fatalf("GET retained %s status = %d, want 200", tc.suffix, rResp.StatusCode)
		}
	}
	// Retained durable browser-replay session is also loaded locally by browser-to-http/preview
	// (never failing with "browser replay session not found" or 410).
	retPreviewReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/scripts/browser-to-http/preview", strings.NewReader(fmt.Sprintf(`{"project_id":%q,"replay_session_id":"wp25-retained-br"}`, projectID)))
	retPreviewReq.Header.Set("Content-Type", "application/json")
	retPreviewReq.Header.Set("X-Auth-User", "editor@example.com")
	retPreviewResp, err := http.DefaultClient.Do(retPreviewReq)
	if err != nil {
		t.Fatal(err)
	}
	retPreviewRaw, _ := io.ReadAll(retPreviewResp.Body)
	_ = retPreviewResp.Body.Close()
	if retPreviewResp.StatusCode == http.StatusGone || strings.Contains(string(retPreviewRaw), "browser replay session not found") || !strings.Contains(string(retPreviewRaw), "requires replay network entries") {
		t.Fatalf("POST browser-to-http/preview on retained session = %d %s, expected retained resolution", retPreviewResp.StatusCode, retPreviewRaw)
	}

	// Finding #4 (Round 2): ownerRoutingResponseWriter in stripHeaderOnly mode preserves 409 status
	// while stripping X-APEXLoad-Owner-Mismatch.
	rec409 := httptest.NewRecorder()
	stripWriter := &ownerRoutingResponseWriter{w: rec409, stripHeaderOnly: true}
	writeOwnerSlotMismatchConflict(stripWriter, "conflict still surfaces")
	if rec409.Code != http.StatusConflict || rec409.Header().Get(ownerMismatchHeader) != "" || !strings.Contains(rec409.Body.String(), "conflict still surfaces") {
		t.Fatalf("stripHeaderOnly 409 writer = code:%d hdr:%q body:%q", rec409.Code, rec409.Header().Get(ownerMismatchHeader), rec409.Body.String())
	}

	// Finding #6: unauthorized HAR export on a dead worker session must return 404 (not 403 or 410),
	// while an authorized editor receives 410 session_host_lost.
	harViewerReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/script-debug/sessions/"+workerSID+"/export?format=har", nil)
	harViewerReq.Header.Set("X-Auth-User", "viewer@example.com")
	harViewerResp, err := http.DefaultClient.Do(harViewerReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = harViewerResp.Body.Close()
	if harViewerResp.StatusCode != http.StatusNotFound {
		t.Fatalf("viewer dead-worker HAR export = %d, want 404 (masked)", harViewerResp.StatusCode)
	}
	harEdReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/script-debug/sessions/"+workerSID+"/export?format=har", nil)
	harEdReq.Header.Set("X-Auth-User", "editor@example.com")
	harEdResp, err := http.DefaultClient.Do(harEdReq)
	if err != nil {
		t.Fatal(err)
	}
	harEdBody, _ := io.ReadAll(harEdResp.Body)
	_ = harEdResp.Body.Close()
	if harEdResp.StatusCode != http.StatusGone || !strings.Contains(string(harEdBody), `"session_host_lost"`) {
		t.Fatalf("editor dead-worker HAR export = %d %s, want 410 session_host_lost", harEdResp.StatusCode, harEdBody)
	}

	// Finding #2: /browser-recorder/sessions/{id}/storage-state requires browserRecordingSessionEditAuth (editor+);
	// a viewer must receive 403 while an editor receives 410 session_host_lost.
	const deadRecSID = "wp25-dead-rec-storage"
	if res, lErr := store.TryAcquireReplaySessionLeaseWithSlot(context.Background(), deadRecSID, "dead-rec-owner", projectID, time.Minute, maxReplaySessionReservations, maxReplaySessionReservationsPerProject, 1, wantWorkerOwner); lErr != nil || res != storage.ReplaySessionLeaseAcquired {
		t.Fatalf("seed dead browser recorder lease = (%v, %v), want Acquired", res, lErr)
	}
	ssViewerReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/browser-recorder/sessions/"+deadRecSID+"/storage-state", nil)
	ssViewerReq.Header.Set("X-Auth-User", "viewer@example.com")
	ssViewerResp, err := http.DefaultClient.Do(ssViewerReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = ssViewerResp.Body.Close()
	if ssViewerResp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer dead-worker recorder storage-state = %d, want 403", ssViewerResp.StatusCode)
	}
	ssEdReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/browser-recorder/sessions/"+deadRecSID+"/storage-state", nil)
	ssEdReq.Header.Set("X-Auth-User", "editor@example.com")
	ssEdResp, err := http.DefaultClient.Do(ssEdReq)
	if err != nil {
		t.Fatal(err)
	}
	ssEdBody, _ := io.ReadAll(ssEdResp.Body)
	_ = ssEdResp.Body.Close()
	if ssEdResp.StatusCode != http.StatusGone || !strings.Contains(string(ssEdBody), `"session_host_lost"`) {
		t.Fatalf("editor dead-worker recorder storage-state = %d %s, want 410 session_host_lost", ssEdResp.StatusCode, ssEdBody)
	}
	// Transitioning deadRecSID to state=retained without a durable save locator OR a durable replay
	// artifact receipt must still yield 410 session_host_lost on /convert, /browser-replay, and preview.
	if _, retErr := store.RetainReplaySessionLease(context.Background(), deadRecSID, "dead-rec-owner", projectID, time.Minute); retErr != nil {
		t.Fatalf("retain dead recorder lease: %v", retErr)
	}
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/browser-recorder/sessions/" + deadRecSID + "/convert", `{}`},
		{http.MethodGet, "/api/v1/browser-replay/sessions/" + deadRecSID, ""},
		{http.MethodPost, "/api/v1/scripts/browser-to-http/preview", fmt.Sprintf(`{"project_id":%q,"replay_session_id":%q}`, projectID, deadRecSID)},
	} {
		var bodyReader io.Reader
		if tc.body != "" {
			bodyReader = strings.NewReader(tc.body)
		}
		req, _ := http.NewRequest(tc.method, standby.http.URL+tc.path, bodyReader)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-User", "editor@example.com")
		resp, reqErr := http.DefaultClient.Do(req)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusGone || !strings.Contains(string(raw), `"session_host_lost"`) {
			t.Fatalf("%s %s on retained non-durable dead session = %d %s, want 410 session_host_lost", tc.method, tc.path, resp.StatusCode, raw)
		}
	}
	if released, relErr := store.ReleaseRetainedReplaySessionLease(context.Background(), deadRecSID, "dead-rec-owner", projectID); relErr != nil || !released {
		t.Fatalf("release dead retained recorder lease = (%v, %v), want (true, nil)", released, relErr)
	}

	// Finding #1 (Round 4): transient GetReplayArtifactReceipt errors on a retained dead-worker
	// session return retryable 503 (never 410 or 404).
	if standby.srv.replayArtifacts != nil {
		origReceiptStore := standby.srv.replayArtifacts.store
		standby.srv.replayArtifacts.store = &unavailableArtifactReceiptTestStore{replayArtifactRuntimeStore: origReceiptStore}
		standby.srv.invalidateSlotPeerCache(1)
		artReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/browser-replay/sessions/wp25-retained-br", nil)
		artReq.Header.Set("X-Auth-User", "viewer@example.com")
		artResp, artErr := http.DefaultClient.Do(artReq)
		standby.srv.replayArtifacts.store = origReceiptStore
		if artErr != nil {
			t.Fatal(artErr)
		}
		_ = artResp.Body.Close()
		if artResp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("transient GetReplayArtifactReceipt error = %d, want 503", artResp.StatusCode)
		}
	}

	// Finding #3: POST /api/v1/support/requests must fall back locally on dead-worker replay_session_id
	// (no 410 block and no cross-project 410/403 oracle).
	supportBody := fmt.Sprintf(`{"title":"Need help","description":"Worker died","category":"bug","replay_session_id":%q}`, workerSID)
	supportSpec, _ := classifyRoute("POST", "/api/v1/support/requests")
	supportProbeReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/support/requests", strings.NewReader(supportBody))
	supportTarget := standby.srv.resolveSessionOwnerTarget(context.Background(), withPeekedReplaySessionID(supportProbeReq, workerSID), supportSpec, true)
	if !supportTarget.Local || supportTarget.SessionHostLost {
		t.Fatalf("support/requests dead-worker target = %+v, want Local=true SessionHostLost=false", supportTarget)
	}
	supportHTTPReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/support/requests", strings.NewReader(supportBody))
	supportHTTPReq.Header.Set("Content-Type", "application/json")
	supportHTTPReq.Header.Set("X-Auth-User", "editor@example.com")
	supportHTTPResp, err := http.DefaultClient.Do(supportHTTPReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = supportHTTPResp.Body.Close()
	if supportHTTPResp.StatusCode == http.StatusGone || supportHTTPResp.StatusCode == http.StatusForbidden {
		t.Fatalf("POST support/requests dead-worker status = %d, must not return 410 or 403", supportHTTPResp.StatusCode)
	}

	// Finding #4: PeeksReplaySessionID routes authorize against the request/script project, never the
	// leaked session's project, and cross-project dead session IDs behave identically to nonexistent ones.
	const otherProjectID = "proj-wp25-other"
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: otherProjectID, Name: "Other WP25 Project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject(other): %v", err)
	}
	if err := store.SaveUser(&storage.User{ID: "u-wp25-other-ed", Subject: "other-editor@example.com", DisplayName: "other-editor", Email: "other-editor@example.com", Active: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveUser(other): %v", err)
	}
	if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{ID: "bind-wp25-other-ed", UserID: "u-wp25-other-ed", ScopeType: "project", ScopeID: otherProjectID, Role: RoleEditor, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveUserRoleBinding(other): %v", err)
	}
	saveScriptForProj := func(id, proj string) *StoredScript {
		stored, sErr := primary.srv.runner.StoreScriptDurable(&dsl.Script{
			ID:        id,
			Name:      id,
			Version:   "1.0.0",
			Protocol:  "http",
			ProjectID: proj,
			Config:    dsl.ScriptConfig{BaseURL: targetSrv.URL},
			Actions:   []dsl.Action{{Name: "one", Type: "request", Method: "GET", Target: "/one"}},
		})
		if sErr != nil {
			t.Fatalf("StoreScriptDurable(%s): %v", id, sErr)
		}
		standby.srv.runner.mu.Lock()
		standby.srv.runner.scripts[stored.ID] = stored
		standby.srv.runner.mu.Unlock()
		return stored
	}
	sameScript := saveScriptForProj("wp25-sec-same-script", projectID)
	otherScript := saveScriptForProj("wp25-sec-other-script", otherProjectID)

	doPeekReq := func(subject, urlStr, body string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, urlStr, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-User", subject)
		resp, reqErr := http.DefaultClient.Do(req)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(raw)
	}

	diagWorkerBody := fmt.Sprintf(`{"replay_session_id":%q}`, workerSID)
	diagMissingBody := `{"replay_session_id":"nonexistent-wp25-session"}`
	if stCross, rawCross := doPeekReq("other-editor@example.com", standby.http.URL+"/api/v1/scripts/"+otherScript.ID+"/diagnose-replay", diagWorkerBody); stCross != http.StatusNotFound {
		t.Fatalf("cross-project diagnose-replay on dead session = %d %s, want 404 (no 403/410 oracle)", stCross, rawCross)
	} else if stMiss, _ := doPeekReq("other-editor@example.com", standby.http.URL+"/api/v1/scripts/"+otherScript.ID+"/diagnose-replay", diagMissingBody); stCross != stMiss {
		t.Fatalf("cross-project diagnose-replay status=%d differed from nonexistent=%d", stCross, stMiss)
	}
	if stViewer, _ := doPeekReq("viewer@example.com", standby.http.URL+"/api/v1/scripts/"+sameScript.ID+"/diagnose-replay", diagWorkerBody); stViewer != http.StatusForbidden {
		t.Fatalf("same-project viewer diagnose-replay = %d, want 403", stViewer)
	}
	if stEd, rawEd := doPeekReq("editor@example.com", standby.http.URL+"/api/v1/scripts/"+sameScript.ID+"/diagnose-replay", diagWorkerBody); stEd != http.StatusGone || !strings.Contains(rawEd, `"session_host_lost"`) {
		t.Fatalf("same-project editor diagnose-replay = %d %s, want 410 session_host_lost", stEd, rawEd)
	}

	previewCrossBody := fmt.Sprintf(`{"project_id":%q,"replay_session_id":%q}`, otherProjectID, workerSID)
	previewMissingBody := fmt.Sprintf(`{"project_id":%q,"replay_session_id":"nonexistent-wp25-session"}`, otherProjectID)
	previewSameBody := fmt.Sprintf(`{"project_id":%q,"replay_session_id":%q}`, projectID, workerSID)
	if stCross, rawCross := doPeekReq("other-editor@example.com", standby.http.URL+"/api/v1/scripts/browser-to-http/preview", previewCrossBody); stCross != http.StatusBadRequest {
		t.Fatalf("cross-project browser-to-http/preview on dead session = %d %s, want 400 (no 403/410 oracle)", stCross, rawCross)
	} else if stMiss, _ := doPeekReq("other-editor@example.com", standby.http.URL+"/api/v1/scripts/browser-to-http/preview", previewMissingBody); stCross != stMiss {
		t.Fatalf("cross-project browser-to-http/preview status=%d differed from nonexistent=%d", stCross, stMiss)
	}
	if stViewer, _ := doPeekReq("viewer@example.com", standby.http.URL+"/api/v1/scripts/browser-to-http/preview", previewSameBody); stViewer != http.StatusForbidden {
		t.Fatalf("same-project viewer browser-to-http/preview = %d, want 403", stViewer)
	}
	if stEd, rawEd := doPeekReq("editor@example.com", standby.http.URL+"/api/v1/scripts/browser-to-http/preview", previewSameBody); stEd != http.StatusGone || !strings.Contains(rawEd, `"session_host_lost"`) {
		t.Fatalf("same-project editor browser-to-http/preview = %d %s, want 410 session_host_lost", stEd, rawEd)
	}

	// Primary's dead-slot sweep frees dead worker's session ID while leaving primary's live session untouched.
	swept, sweepErr := primary.srv.sweepDeadSlotReplaySessionLeases(context.Background())
	if sweepErr != nil || swept != 1 {
		t.Fatalf("sweepDeadSlotReplaySessionLeases = (%d, %v), want (1, nil)", swept, sweepErr)
	}
	infoDead, err := store.LookupReplaySessionLeaseContext(context.Background(), workerSID)
	if err != nil {
		t.Fatal(err)
	}
	if infoDead.Exists {
		t.Fatalf("expected dead worker session %s swept, still exists: %+v", workerSID, infoDead)
	}
	infoLive, err := store.LookupReplaySessionLeaseContext(context.Background(), primaryStart.DebugSessionID)
	if err != nil || !infoLive.Exists || infoLive.Expired {
		t.Fatalf("expected primary session %s preserved after dead-worker sweep, got %+v (err=%v)", primaryStart.DebugSessionID, infoLive, err)
	}
	_, wantPrimaryOwner, _ := primary.srv.leadership.executionLeaseTermWithName()
	// Confirm freed session ID can be re-acquired.
	if res, err := store.TryAcquireReplaySessionLeaseWithSlot(context.Background(), workerSID, "new-owner", projectID, 30*time.Second, 1024, 100, 0, wantPrimaryOwner); err != nil || res != storage.ReplaySessionLeaseAcquired {
		t.Fatalf("re-acquire swept session ID = (%v, %v), want Acquired", res, err)
	}
	_, _ = store.ReleaseReplaySessionLease(context.Background(), workerSID, "new-owner", projectID)

	// 4. Per-project & global session caps hold across slots.
	const capProject = "proj-wp25-cap"
	var releases []func()
	for i := 0; i < maxReplaySessionReservationsPerProject; i++ {
		_, rel, _, capErr := worker.srv.reserveReplaySessionID("", capProject)
		if capErr != nil {
			t.Fatalf("reserve project slot %d failed: %v", i, capErr)
		}
		releases = append(releases, rel)
	}
	if _, _, _, capErr := primary.srv.reserveReplaySessionID("", capProject); !errors.Is(capErr, errReplaySessionProjectCapacity) {
		t.Fatalf("primary exceed per-project cap = %v, want errReplaySessionProjectCapacity", capErr)
	}
	for _, rel := range releases {
		rel()
	}

	// Seed remaining global cap across independent projects via durable leases, then verify cross-slot enforcement.
	var globalSeeds []struct{ id, owner, proj string }
	// Account for any already-active rows in SQLite.
	needed := maxReplaySessionReservations
	// Probe active count by filling until ReplaySessionLeaseGlobalCapacity is hit cleanly.
	for i := 0; i < maxReplaySessionReservations+10; i++ {
		id := fmt.Sprintf("global-cap-%d", i)
		proj := fmt.Sprintf("gproj-%d", i/50)
		owner := fmt.Sprintf("owner-%d", i)
		res, seedErr := store.TryAcquireReplaySessionLeaseWithSlot(context.Background(), id, owner, proj, time.Minute, maxReplaySessionReservations, maxReplaySessionReservationsPerProject, 0, wantPrimaryOwner)
		if seedErr != nil {
			t.Fatalf("seed global lease %d: %v", i, seedErr)
		}
		if res == storage.ReplaySessionLeaseGlobalCapacity {
			break
		}
		if res != storage.ReplaySessionLeaseAcquired {
			t.Fatalf("unexpected seed result at %d: %v", i, res)
		}
		globalSeeds = append(globalSeeds, struct{ id, owner, proj string }{id, owner, proj})
		_ = needed
	}
	if _, _, _, gErr := primary.srv.reserveReplaySessionID("", "fresh-global-project"); !errors.Is(gErr, errReplaySessionCapacity) {
		t.Fatalf("primary exceed global cap = %v, want errReplaySessionCapacity", gErr)
	}
	for _, s := range globalSeeds {
		_, _ = store.ReleaseReplaySessionLease(context.Background(), s.id, s.owner, s.proj)
	}
}

type unavailableSchedulerLeaseTestStore struct {
	*multiSlotMemoryLeaseStore
}

func (s *unavailableSchedulerLeaseTestStore) SchedulerLeaseStateContext(_ context.Context, _ string) (storage.SchedulerLeaseState, bool, error) {
	return storage.SchedulerLeaseState{}, false, errors.New("simulated database timeout")
}

type unavailableArtifactReceiptTestStore struct {
	replayArtifactRuntimeStore
}

func (s *unavailableArtifactReceiptTestStore) GetReplayArtifactReceipt(_ context.Context, _, _ string) (*storage.ReplayArtifactReceipt, error) {
	return nil, errors.New("simulated artifact receipt timeout")
}
