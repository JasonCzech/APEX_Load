package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

type debugRecordingFanout struct{ messages chan []byte }

func (b *debugRecordingFanout) Publish(_ context.Context, _ string, data []byte) error {
	b.messages <- append([]byte(nil), data...)
	return nil
}
func (*debugRecordingFanout) Subscribe(context.Context, string) (FanoutSubscription, error) {
	return nil, errors.New("not used")
}

func TestDebuggerWebSocketEvidenceNeverEntersSharedFanout(t *testing.T) {
	hub := NewHub()
	defer hub.Stop()
	bus := &debugRecordingFanout{messages: make(chan []byte, 4)}
	hub.SetFanout(bus, "controller-a", "events")
	hub.BroadcastJSON(map[string]any{"type": "script_debug_event", "project_id": "project-a", "event": map[string]string{"token": "raw-debug-token"}})
	hub.BroadcastScopedJSON("", "project-a", map[string]any{"type": "script_debug_paused", "project_id": "project-a", "session": map[string]string{"secret": "another-token"}})
	hub.BroadcastJSON(map[string]any{"type": "metrics", "project_id": "project-a"})
	hub.fanoutWG.Wait()
	if len(bus.messages) != 1 {
		t.Fatalf("fanout received %d messages, want only ordinary metrics", len(bus.messages))
	}
	if payload := string(<-bus.messages); strings.Contains(payload, "raw-debug-token") || strings.Contains(payload, "another-token") || !strings.Contains(payload, "metrics") {
		t.Fatalf("unexpected shared fanout payload %s", payload)
	}
}

func TestScriptDebugRawSessionsRequireProjectEditor(t *testing.T) {
	server, _ := baselineTestServer(t)
	enableTrustedHeaderAuth(t, server)
	session := retainedDebugHARSession()
	session.ProjectID = storage.DefaultProjectID
	session.FinalReport.FinalVariables = map[string]string{"token": "private-debug-token"}
	server.scriptDebug.sessions[session.ID] = session

	for _, route := range []string{"script-debug", "replay"} {
		for _, suffix := range []string{"", "/export?format=json"} {
			for _, tc := range []struct {
				name, roles string
				want        int
			}{
				{"viewer", storage.DefaultProjectID + "=" + RoleViewer, http.StatusForbidden},
				{"editor", storage.DefaultProjectID + "=" + RoleEditor, http.StatusOK},
				{"foreign editor", "other-project=" + RoleEditor, http.StatusForbidden},
			} {
				t.Run(route+suffix+tc.name, func(t *testing.T) {
					req := httptest.NewRequest(http.MethodGet, "/api/v1/"+route+"/sessions/"+session.ID+suffix, nil)
					req.Header.Set("X-Auth-Request-User", "operator")
					req.Header.Set("X-APEXLoad-Project-Roles", tc.roles)
					response := httptest.NewRecorder()
					server.mux.ServeHTTP(response, req)
					if response.Code != tc.want {
						t.Fatalf("status %d: %s", response.Code, response.Body.String())
					}
					if got := strings.Contains(response.Body.String(), "private-debug-token"); got != (tc.want == http.StatusOK) {
						t.Fatalf("raw token disclosure = %v, status %d", got, response.Code)
					}
				})
			}
		}
	}
}

func TestDebuggerWebSocketFiltersLiveMessages(t *testing.T) {
	hub := NewHub()
	go hub.Run()
	defer hub.Stop()
	var permitted atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.serveProjectWS(w, r, "project-a", func() bool { return true }, func(_ context.Context, projectID string) bool {
			return permitted.Load() && projectID == "project-a"
		}, nil)
	}))
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waitForHubClientCount(t, hub, 1)
	read := func() string {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	debug := map[string]any{"type": "script_debug_event", "project_id": "project-a", "secret": "raw-token"}
	normal := map[string]any{"type": "metrics", "project_id": "project-a"}
	hub.BroadcastJSON(debug)
	hub.BroadcastJSON(normal)
	if got := read(); strings.Contains(got, "raw-token") || !strings.Contains(got, "metrics") {
		t.Fatalf("viewer received %s", got)
	}
	permitted.Store(true)
	hub.BroadcastJSON(debug)
	if got := read(); !strings.Contains(got, "raw-token") {
		t.Fatalf("editor did not receive debug event: %s", got)
	}
	permitted.Store(false)
	hub.BroadcastJSON(debug)
	hub.BroadcastJSON(normal)
	if got := read(); strings.Contains(got, "raw-token") || !strings.Contains(got, "metrics") {
		t.Fatalf("revoked editor received %s", got)
	}
}

func TestDebuggerWebSocketDeliveryRechecksProjectEditor(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "debug-ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	for _, id := range []string{"project-a", "project-b"} {
		if err := store.SaveProject(&storage.Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	user := &storage.User{ID: "debug-user", Subject: "debug-user", Active: true, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveUser(user); err != nil {
		t.Fatal(err)
	}
	binding := &storage.UserRoleBinding{ID: "debug-binding", UserID: user.ID, ScopeType: "project", ScopeID: "project-a", Role: RoleViewer, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveUserRoleBinding(binding); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetUserBySubject(user.Subject)
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store})
	enableTrustedHeaderAuth(t, server)
	req := withAuthenticatedContext(httptest.NewRequest(http.MethodGet, "/api/v1/ws?project_id=project-a", nil), authResolution{User: authenticatedUserFromStoredUser(stored)})
	authorize := server.websocketScopedAuthorizer(req)
	client := &Client{debugAuthorized: func(_ context.Context, projectID string) bool { return authorize(projectID, true) }}
	debug := newHubBroadcast([]byte(`{"type":"script_debug_event","project_id":"project-a","event":{"value":"secret"}}`))
	other := newHubBroadcast([]byte(`{"type":"script_debug_event","project_id":"project-b","event":{"value":"secret"}}`))
	normal := newHubBroadcast([]byte(`{"type":"metrics","project_id":"project-a"}`))
	if !authorize("project-a", false) || client.mayDeliverMessage(debug) || !client.mayDeliverMessage(normal) {
		t.Fatal("viewer must receive ordinary events but not raw debugger events")
	}
	if err := store.DeleteUserRoleBinding(binding.ID); err != nil {
		t.Fatal(err)
	}
	binding.ID = "debug-editor-binding"
	binding.Role = RoleEditor
	if err := store.SaveUserRoleBinding(binding); err != nil {
		t.Fatal(err)
	}
	if !client.mayDeliverMessage(debug) || client.mayDeliverMessage(other) {
		t.Fatal("editor should receive only debugger events for authorized projects")
	}
	if err := store.DeleteUserRoleBinding(binding.ID); err != nil {
		t.Fatal(err)
	}
	if client.mayDeliverMessage(debug) {
		t.Fatal("raw queued event was delivered after role revocation")
	}
	if (&Client{}).mayDeliverMessage(debug) {
		t.Fatal("a connection without a debug authorizer must fail closed")
	}
}

func TestDebuggerWebSocketHonorsDevPreviewProject(t *testing.T) {
	server := NewServer(ServerConfig{})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/ws", nil)
	request.Header.Set(devViewHeader, devViewModeUser)
	request.Header.Set(devProjectIDHeader, "project-a")
	authorize := server.websocketScopedAuthorizer(request)
	if !authorize("project-a", true) || authorize("project-b", true) || authorize("", true) {
		t.Fatal("dev user preview must receive raw events only for its selected editor project")
	}
	request.Header.Set(devViewHeader, devViewModeAdmin)
	admin := server.websocketScopedAuthorizer(request)
	if !admin("project-a", true) || !admin("project-b", true) {
		t.Fatal("dev admin preview should retain its unrestricted access")
	}
}

func TestDebuggerWebSocketTrustedHeaderBootstrapEndsWhenUserIsOnboarded(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "bootstrap-ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store})
	enableTrustedHeaderAuth(t, server)
	identity := &AuthenticatedUser{Subject: "bootstrap", GlobalRoles: map[string]struct{}{RoleEditor: {}}}
	request := withAuthenticatedContext(httptest.NewRequest(http.MethodGet, "/api/v1/ws", nil), authResolution{User: identity})
	authorize := server.websocketScopedAuthorizer(request)
	if !authorize("project-a", true) {
		t.Fatal("non-production bootstrap editor was rejected")
	}
	now := time.Now().UTC()
	if err := store.SaveUser(&storage.User{ID: "onboarded", Subject: "onboarded", Active: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if authorize("project-a", true) {
		t.Fatal("bootstrap socket retained access after onboarding closed the window")
	}
}

func TestDebuggerWebSocketOIDCBootstrapChecksExpiryAndOnboarding(t *testing.T) {
	t.Setenv("APEXLOAD_OIDC_CLIENT_SECRET", "test-client-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", "test-session-secret")
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "bootstrap-oidc-ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store})
	enableOIDCAuth(t, server, "http://127.0.0.1:9999")
	now := time.Now().UTC()
	identity := &AuthenticatedUser{Subject: "oidc-bootstrap", SessionScoped: true, SessionExpiresAt: now.Add(time.Hour), GlobalRoles: map[string]struct{}{RoleEditor: {}}}
	authorizer := func(user *AuthenticatedUser) func(string, bool) bool {
		request := withAuthenticatedContext(httptest.NewRequest(http.MethodGet, "/api/v1/ws", nil), authResolution{User: user})
		return server.websocketScopedAuthorizer(request)
	}
	if !authorizer(identity)("project-a", true) {
		t.Fatal("unexpired development OIDC bootstrap editor was rejected")
	}
	expired := *identity
	expired.SessionExpiresAt = now.Add(-time.Second)
	if authorizer(&expired)("project-a", true) {
		t.Fatal("expired OIDC session retained access")
	}
	missingExpiry := *identity
	missingExpiry.SessionExpiresAt = time.Time{}
	if authorizer(&missingExpiry)("project-a", true) {
		t.Fatal("OIDC session without expiry retained bootstrap access")
	}
	if err := store.SaveUser(&storage.User{ID: "onboarded", Subject: "onboarded", Active: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if authorizer(identity)("project-a", true) {
		t.Fatal("OIDC bootstrap socket retained access after onboarding")
	}
}

func TestScriptDebugSavedRunConcurrencyDisclosure(t *testing.T) {
	server, _ := newSavedRunsTestServer(t)
	stored, err := server.runner.StoreScriptDurable(&dsl.Script{
		ID:        "saved-conc-disclosure-script",
		Name:      "Conc Disclosure",
		Version:   "1",
		Protocol:  "http",
		ProjectID: "proj-a",
		Actions:   []dsl.Action{{Name: "Step", Type: "request", Method: "GET", Target: "https://internal.invalid/items"}},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}

	now := time.Now().UTC()
	redactionCfg, err := engine.NewRedactionConfig([]engine.RedactionRule{{Name: "acct", Pattern: `acct-\d{4}`, Replacement: "[ACCT]"}})
	if err != nil {
		t.Fatalf("NewRedactionConfig: %v", err)
	}
	redactionCfg = engine.WithSecretValueRedaction(redactionCfg, []string{"ultra-secret-conc-value"})
	vu0 := 0
	retention := newConcurrencyRetentionBuffer(64, 512<<10, 32, 64, 512<<10)
	failEv, _ := retention.recordEvent("conc-discl-1", engine.ReplayActionEvent{
		EventID: "ev-conc-discl-1", Phase: "action", ActionIndex: 0, ActionName: "Step", ActionType: "request",
		Method: "GET", Target: "https://internal.invalid/items?s=ultra-secret-conc-value", StatusCode: 500,
		ErrorMessage: "failed ultra-secret-conc-value acct-5566", Success: false, StartedAt: now, CompletedAt: now, VUserID: &vu0,
	}, true)
	retention.appendLog("debug", "error", "http", "log ultra-secret-conc-value acct-5566", "", &vu0, 1, &failEv, now)

	sess := &ScriptDebugSession{
		ID: "conc-discl-1", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "concurrency", Status: ScriptDebugFailed,
		Protocol: "http", Group: "Conc Disclosure-debug", LogLevel: "debug", terminalFenceEstablished: true,
		resolvedContentRevision: stored.ContentRevision, StartedAt: &now, CompletedAt: &now, concurrencyRetention: retention,
		Concurrency: &ScriptDebugSessionConcurrency{
			Config: ScriptDebugConcurrencyOptions{VUsers: 3, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
			Summary: &ScriptDebugConcurrencySummary{
				Schema: defaultScriptDebugConcurrencySummarySchema, Outcome: "failed",
				Config:   ScriptDebugConcurrencyOptions{VUsers: 3, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
				ScriptID: stored.ID, ScriptName: "Conc Disclosure", StartedAt: &now, CompletedAt: &now, ElapsedMs: 120,
				VUsers:     ScriptDebugConcurrencyVUserStats{Planned: 3, Started: 3, PeakActive: 3},
				Iterations: ScriptDebugConcurrencyIterationStats{Expected: 3, Started: 3, Completed: 3, Passed: 2, Failed: 1},
				Totals:     ScriptDebugConcurrencyTotals{Requests: 3, RequestFailures: 1, ErrorRate: 0.33},
				Requests: []ScriptDebugConcurrencyMetricRow{{
					Name: "GET https://api.example.test?t=ultra-secret-conc-value", Phase: "action", Count: 3, Failures: 1,
				}},
				VUserRows: []ScriptDebugConcurrencyVUserRow{{
					VUserID: 0, Sampled: true, InitFailed: true,
					InitError: "init failed acct-5566 ultra-secret-conc-value",
				}},
				ErrorGroups: []ScriptDebugConcurrencyErrorGroup{{
					Class: "http_5xx", Phase: "action", Action: "Step", StatusCode: 500,
					Message: "failed ultra-secret-conc-value acct-5566", Count: 1, VUsersAffected: []int{0}, SampleEventIDs: []string{"ev-conc-discl-1"},
				}},
			},
		},
	}
	sess.concurrencySink = newScriptDebugConcurrencySink(server.scriptDebug, sess, 3, 1, now, 0, "debug", redactionCfg, retention)
	server.scriptDebug.mu.Lock()
	server.scriptDebug.sessions[sess.ID] = sess
	server.scriptDebug.mu.Unlock()

	saveResp := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/conc-discl-1/save", "editor-a", "proj-a=editor", map[string]any{"name": "Saved Conc"})
	if saveResp.Code != http.StatusCreated {
		t.Fatalf("save concurrency = %d %s", saveResp.Code, saveResp.Body.String())
	}
	var savedOut ScriptDebugSavedRunSaveResponse
	if err := json.Unmarshal(saveResp.Body.Bytes(), &savedOut); err != nil {
		t.Fatalf("decode saveOut: %v", err)
	}

	// Viewer can list & read header+summary on GET /runs/{run_id} (without evidence/client_context or unredacted secrets).
	viewerMeta := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+savedOut.Run.ID, "viewer-a", "proj-a=viewer", nil)
	if viewerMeta.Code != http.StatusOK {
		t.Fatalf("viewer get concurrency meta = %d %s", viewerMeta.Code, viewerMeta.Body.String())
	}
	var parsedMeta struct {
		Run struct {
			Summary       json.RawMessage `json:"summary"`
			Evidence      json.RawMessage `json:"evidence"`
			ClientContext json.RawMessage `json:"client_context"`
		} `json:"run"`
	}
	metaBody := viewerMeta.Body.String()
	if err := json.Unmarshal(viewerMeta.Body.Bytes(), &parsedMeta); err != nil {
		t.Fatalf("decode viewer meta: %v", err)
	}
	if len(parsedMeta.Run.Evidence) > 0 || len(parsedMeta.Run.ClientContext) > 0 {
		t.Fatalf("viewer concurrency meta leaked evidence/client_context: %s", metaBody)
	}
	if len(parsedMeta.Run.Summary) == 0 || strings.Contains(metaBody, "ultra-secret-conc-value") || strings.Contains(metaBody, "acct-5566") {
		t.Fatalf("viewer concurrency meta missing summary or leaked secret: %s", metaBody)
	}

	// Viewer must be denied on evidence, JSON export, CSV export, and delete.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/scripts/" + stored.ID + "/debug/runs/" + savedOut.Run.ID + "/evidence"},
		{http.MethodGet, "/api/v1/scripts/" + stored.ID + "/debug/runs/" + savedOut.Run.ID + "/export?format=json"},
		{http.MethodGet, "/api/v1/scripts/" + stored.ID + "/debug/runs/" + savedOut.Run.ID + "/export?format=csv"},
		{http.MethodDelete, "/api/v1/scripts/" + stored.ID + "/debug/runs/" + savedOut.Run.ID},
	} {
		r := doSavedRunTrustedReq(t, server, tc.method, tc.path, "viewer-a", "proj-a=viewer", nil)
		if r.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// Foreign-project editor cannot access summary, evidence, export, or delete.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/scripts/" + stored.ID + "/debug/runs/" + savedOut.Run.ID},
		{http.MethodGet, "/api/v1/scripts/" + stored.ID + "/debug/runs/" + savedOut.Run.ID + "/evidence"},
		{http.MethodGet, "/api/v1/scripts/" + stored.ID + "/debug/runs/" + savedOut.Run.ID + "/export?format=csv"},
		{http.MethodDelete, "/api/v1/scripts/" + stored.ID + "/debug/runs/" + savedOut.Run.ID},
	} {
		r := doSavedRunTrustedReq(t, server, tc.method, tc.path, "editor-b", "proj-b=editor", nil)
		if r.Code != http.StatusForbidden && r.Code != http.StatusNotFound {
			t.Fatalf("foreign editor %s %s = %d, want 403/404", tc.method, tc.path, r.Code)
		}
	}
}

func TestScriptDebugSavedRunSlashIDAccessControl(t *testing.T) {
	server, store := newSavedRunsTestServer(t)
	stored, err := server.runner.StoreScriptDurable(&dsl.Script{
		ID:        "saved/slash-script",
		Name:      "Slash Script",
		Version:   "1",
		Protocol:  "http",
		ProjectID: "proj-a",
		Actions:   []dsl.Action{{Name: "Step", Type: "request", Method: "GET", Target: "https://internal.invalid/items"}},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	now := time.Now().UTC()
	_, _, err = store.SaveScriptDebugRun(context.Background(), storage.ScriptDebugRun{
		ScriptDebugRunMeta: storage.ScriptDebugRunMeta{
			ScriptDebugRunHeader: storage.ScriptDebugRunHeader{
				ID:                    "run/slash-1",
				ProjectID:             "proj-a",
				ScriptID:              stored.ID,
				SourceSessionID:       "sess-slash-rbac",
				Name:                  "Slash Run",
				Mode:                  storage.ScriptDebugRunModeSingle,
				Outcome:               "passed",
				Protocol:              "http",
				ScriptContentRevision: stored.ContentRevision,
				VUsers:                1,
				StopMode:              "iterations",
				Iterations:            1,
				DurationMS:            15,
				StartedAt:             now,
				CompletedAt:           now,
				Header:                json.RawMessage(`{"outcome":"passed","passed_actions":1,"failed_actions":0}`),
				EvidenceBytes:         48,
				CreatedBy:             "editor-a",
				CreatedAt:             now,
				ExpiresAt:             now.Add(24 * time.Hour),
			},
			Config: json.RawMessage(`{"group":"default","iterations":1}`),
		},
		Evidence:      json.RawMessage(`{"session":{"id":"sess-slash-rbac","status":"completed"}}`),
		ClientContext: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("SaveScriptDebugRun: %v", err)
	}

	readKey := "sa-read-slash-key"
	keySum := sha256.Sum256([]byte(readKey))
	if err := store.SaveServiceAccount(&storage.ServiceAccount{
		ID:           "sa-read-slash",
		Name:         "Read SA Slash",
		KeyHash:      fmt.Sprintf("%x", keySum[:]),
		Active:       true,
		ProjectRoles: map[string][]string{"proj-a": {RoleEditor}},
		Scopes:       []string{"read"},
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("SaveServiceAccount: %v", err)
	}

	basePath := "/api/v1/scripts/saved%2Fslash-script/debug/runs/run%2Fslash-1"
	for _, p := range []string{
		basePath + "/evidence",
		basePath + "/%65vidence",
		basePath + "/export?format=json",
	} {
		viewerResp := doSavedRunTrustedReq(t, server, http.MethodGet, p, "viewer-a", "proj-a=viewer", nil)
		if viewerResp.Code != http.StatusForbidden {
			t.Fatalf("viewer %s = %d, want 403 (%s)", p, viewerResp.Code, viewerResp.Body.String())
		}
		saReq := httptest.NewRequest(http.MethodGet, p, nil)
		saReq.Header.Set("X-APEXLoad-API-Key", readKey)
		saResp := httptest.NewRecorder()
		server.mux.ServeHTTP(saResp, saReq)
		if saResp.Code != http.StatusForbidden {
			t.Fatalf("read-SA %s = %d, want 403 (%s)", p, saResp.Code, saResp.Body.String())
		}
		editorResp := doSavedRunTrustedReq(t, server, http.MethodGet, p, "editor-a", "proj-a=editor", nil)
		if editorResp.Code != http.StatusOK || !strings.Contains(editorResp.Body.String(), "sess-slash-rbac") {
			t.Fatalf("editor %s = %d (%s)", p, editorResp.Code, editorResp.Body.String())
		}
	}
}
