package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/importartifact"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

func doSavedRunTrustedReq(t *testing.T, server *Server, method, path, user, projectRoles string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		bodyReader = bytes.NewReader(raw)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, bodyReader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		req.Header.Set("X-Auth-Request-User", user)
	}
	if projectRoles != "" {
		req.Header.Set("X-APEXLoad-Project-Roles", projectRoles)
	}
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	return resp
}

func newSavedRunsTestServer(t *testing.T) (*Server, *storage.SQLiteStore) {
	t.Helper()
	t.Setenv("APEXLOAD_WRAPPING_MASTER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32)))
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "saved-runs-api.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC()
	for _, projectID := range []string{"proj-a", "proj-b"} {
		if err := store.SaveProject(&storage.Project{ID: projectID, Name: projectID, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("SaveProject(%s): %v", projectID, err)
		}
	}
	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x42}, 32)})
	if err != nil {
		t.Fatalf("NewLocalAESKeyWrapper: %v", err)
	}
	server := NewServer(ServerConfig{
		Store:                store,
		MaxConcurrent:        4,
		Addr:                 ":0",
		BrunoArtifactWrapper: wrapper,
	})
	enableTrustedHeaderAuth(t, server)
	return server, store
}

func TestScriptDebugSavedRunHeaderParityWithDashboard(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "saved_debug_run_header_fixture.json"))
	if err != nil {
		t.Fatalf("ReadFile fixture: %v", err)
	}
	var fixture struct {
		Expected struct {
			Outcome       string `json:"outcome"`
			PassedActions int    `json:"passed_actions"`
			FailedActions int    `json:"failed_actions"`
			ElapsedMS     int64  `json:"elapsed_ms"`
		} `json:"expected"`
		Session ScriptDebugSession `json:"session"`
		Report  engine.ReplayReport `json:"report"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("Unmarshal fixture: %v", err)
	}
	fixture.Session.FinalReport = &fixture.Report
	header := ComputeSingleUserSavedRunHeader(&fixture.Session, 1, ScriptDebugTrimmedCounts{})
	if header.Outcome != fixture.Expected.Outcome ||
		header.PassedActions != fixture.Expected.PassedActions ||
		header.FailedActions != fixture.Expected.FailedActions ||
		header.ElapsedMS != fixture.Expected.ElapsedMS {
		t.Fatalf("ComputeSingleUserSavedRunHeader = %+v, want %+v", header, fixture.Expected)
	}
}

func TestScriptDebugSavedRunEnvCapParsing(t *testing.T) {
	t.Setenv("APEXLOAD_DEBUG_SAVED_RUN_MAX_BYTES", "")
	if got := resolveScriptDebugSavedRunMaxBytes(); got != 4<<20 {
		t.Fatalf("default cap = %d, want %d", got, 4<<20)
	}
	for _, invalid := range []string{"invalid", "0", "-42"} {
		t.Setenv("APEXLOAD_DEBUG_SAVED_RUN_MAX_BYTES", invalid)
		if got := resolveScriptDebugSavedRunMaxBytes(); got != 4<<20 {
			t.Fatalf("cap(%q) = %d, want default %d", invalid, got, 4<<20)
		}
	}
	t.Setenv("APEXLOAD_DEBUG_SAVED_RUN_MAX_BYTES", "1048576")
	if got := resolveScriptDebugSavedRunMaxBytes(); got != 1048576 {
		t.Fatalf("cap(1MiB) = %d, want 1048576", got)
	}
	t.Setenv("APEXLOAD_DEBUG_SAVED_RUN_MAX_BYTES", "33554432")
	if got := resolveScriptDebugSavedRunMaxBytes(); got != 16<<20 {
		t.Fatalf("clamped cap = %d, want %d", got, 16<<20)
	}
}

func TestScriptDebugSavedRunClientContextValidation(t *testing.T) {
	valid := `{
		"script_name": "Checkout",
		"target": "https://shop.example/api",
		"failure_policy": "Stop on error",
		"iterations": 2,
		"data_source_count": 1,
		"capture": "diagnostic",
		"network_trace": true,
		"ignore_think_time": false,
		"after_failure": "stop",
		"seed_variable_names": ["token", "tenant"],
		"runtime_override_paths": ["http.timeout", "iterations"],
		"transactions": [
			{
				"key": "tx-1",
				"name": "Pay",
				"kind": "transaction",
				"mode": "sequence",
				"phase": "action",
				"loopDepth": 0,
				"location": {"phase": "action", "actionIndex": 0, "path": []},
				"children": []
			}
		],
		"inputs": [{"name": "users", "source": "csv", "selection": "sequential", "startRow": 1}]
	}`
	if normalized, err := validateSavedRunClientContext(json.RawMessage(valid)); err != nil || len(normalized) == 0 {
		t.Fatalf("valid client_context rejected: err=%v", err)
	}

	for _, badCase := range []struct {
		name string
		raw  string
	}{
		{"seed variable values forbidden", `{"seed_variable_names":["a"],"variables":{"a":"secret-val"}}`},
		{"breakpoints forbidden", `{"breakpoints":[{"phase":"action","action_index":0}]}`},
		{"live_table_seeds forbidden", `{"live_table_seeds":[]}`},
		{"runtime_overrides values forbidden", `{"runtime_overrides":{"http":{"timeout":"5s"}}}`},
		{"unknown note key forbidden", `{"note":"free-text note"}`},
		{"oversized client context", `{"target":"` + strings.Repeat("a", storage.MaxSavedDebugRunClientContextBytes+1) + `"}`},
		{"invalid capture", `{"capture":"raw"}`},
	} {
		t.Run(badCase.name, func(t *testing.T) {
			if _, err := validateSavedRunClientContext(json.RawMessage(badCase.raw)); err == nil {
				t.Fatalf("%s unexpectedly accepted", badCase.name)
			}
		})
	}
}

func TestScriptDebugSavedRunSingleUserLifecycleDisclosureAndMasking(t *testing.T) {
	server, store := newSavedRunsTestServer(t)

	// Store project secret under proj-a.
	secretResp := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/projects/proj-a/secrets", "admin-a", "proj-a=project_admin", map[string]any{
		"secrets": []map[string]string{{"name": "API_TOKEN", "value": "SECRET-TOKEN-9911"}},
	})
	if secretResp.Code != http.StatusOK && secretResp.Code != http.StatusCreated {
		t.Fatalf("seed project secret failed: %d %s", secretResp.Code, secretResp.Body.String())
	}

	const basicPass = "BASIC-SECRET-2233"
	basicSecretResp := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/projects/proj-a/secrets", "admin-a", "proj-a=project_admin", map[string]any{
		"secrets": []map[string]string{{"name": "BASIC_PW", "value": basicPass}},
	})
	if basicSecretResp.Code != http.StatusOK && basicSecretResp.Code != http.StatusCreated {
		t.Fatalf("seed basic secret failed: %d %s", basicSecretResp.Code, basicSecretResp.Body.String())
	}

	basicComposite := base64.StdEncoding.EncodeToString([]byte("svc-user:" + basicPass))
	protocolName := registerReplayAPIProtocol(t, func(action *protocol.Action) (*protocol.Result, error) {
		return &protocol.Result{
			ActionName: action.Name,
			Success:    action.Name != "Failing Step",
			StatusCode: 200,
			ErrorMessage: func() string {
				if action.Name == "Failing Step" {
					return "internal error at target https://internal.invalid/secret?v=SECRET-TOKEN-9911"
				}
				return ""
			}(),
		}, nil
	})

	stored, err := server.runner.StoreScriptDurable(&dsl.Script{
		ID:        "saved-run-script-a",
		Name:      "Checkout Debug",
		Version:   "1",
		Protocol:  protocolName,
		ProjectID: "proj-a",
		Config:    dsl.ScriptConfig{BaseURL: "https://internal.invalid"},
		Actions: []dsl.Action{
			{
				Name:    "Get Token",
				Type:    "request",
				Method:  "GET",
				Target:  "https://internal.invalid/login?runtime=literal-query-value",
				Headers: map[string]string{"Authorization": "Bearer {{secret.API_TOKEN}}", "X-Literal-Header": "literal-runtime-header-visible"},
				Auth:    &dsl.AuthConfig{Type: "basic", Username: "svc-user", Password: "{{secret.BASIC_PW}}"},
			},
			{
				Name:   "Failing Step",
				Type:   "request",
				Method: "POST",
				Target: "https://internal.invalid/secret-target",
				Body:   "payload={{var.seed_name}}",
			},
		},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}

	startResp := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/scripts/"+stored.ID+"/debug/sessions", "editor-a", "proj-a=editor", map[string]any{
		"variables": map[string]string{"seed_name": "visible-runtime-var"},
	})
	if startResp.Code != http.StatusOK {
		t.Fatalf("start debug session = %d %s", startResp.Code, startResp.Body.String())
	}
	var started ScriptDebugStartResponse
	if err := json.Unmarshal(startResp.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode start response: %v", err)
	}
	waitForScriptDebugStatus(t, server.scriptDebug, started.DebugSessionID, ScriptDebugFailed)

	clientCtx := map[string]any{
		"script_name":            "Checkout Debug",
		"target":                 "https://internal.invalid",
		"failure_policy":         "Stop on error",
		"iterations":             1,
		"data_source_count":      0,
		"capture":                "diagnostic",
		"seed_variable_names":    []string{"seed_name"},
		"runtime_override_paths": []string{"http.timeout"},
	}

	// Viewer cannot save.
	viewerSave := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+started.DebugSessionID+"/save", "viewer-a", "proj-a=viewer", map[string]any{
		"name":           "Viewer attempt",
		"client_context": clientCtx,
	})
	if viewerSave.Code != http.StatusForbidden {
		t.Fatalf("viewer save = %d, want 403", viewerSave.Code)
	}

	// Foreign-project editor cannot save.
	foreignSave := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+started.DebugSessionID+"/save", "editor-b", "proj-b=editor", map[string]any{
		"name":           "Foreign attempt",
		"client_context": clientCtx,
	})
	if foreignSave.Code != http.StatusForbidden && foreignSave.Code != http.StatusNotFound {
		t.Fatalf("foreign editor save = %d, want 403/404", foreignSave.Code)
	}

	// Editor saves -> 201 Created.
	saveResp := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+started.DebugSessionID+"/save", "editor-a", "proj-a=editor", map[string]any{
		"name":           "Baseline save",
		"note":           "Captured after reproducing 500",
		"client_context": clientCtx,
	})
	if saveResp.Code != http.StatusCreated {
		t.Fatalf("editor save = %d %s, want 201", saveResp.Code, saveResp.Body.String())
	}
	var saveOut ScriptDebugSavedRunSaveResponse
	if err := json.Unmarshal(saveResp.Body.Bytes(), &saveOut); err != nil {
		t.Fatalf("decode saveOut: %v", err)
	}
	if !saveOut.Created || saveOut.Run.ScriptID != stored.ID || saveOut.Run.ScriptContentRevision != stored.ContentRevision || saveOut.Run.ScriptContentHash == "" {
		t.Fatalf("unexpected saveOut: %+v", saveOut)
	}

	// Double-save idempotency -> 200 OK with same ID.
	secondSave := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+started.DebugSessionID+"/save", "editor-a", "proj-a=editor", map[string]any{
		"name":           "Duplicate attempt",
		"client_context": clientCtx,
	})
	if secondSave.Code != http.StatusOK {
		t.Fatalf("second save = %d %s, want 200", secondSave.Code, secondSave.Body.String())
	}
	var secondOut ScriptDebugSavedRunSaveResponse
	if err := json.Unmarshal(secondSave.Body.Bytes(), &secondOut); err != nil {
		t.Fatalf("decode secondOut: %v", err)
	}
	if secondOut.Created || secondOut.Run.ID != saveOut.Run.ID {
		t.Fatalf("idempotent save = (%+v), want id=%s created=false", secondOut, saveOut.Run.ID)
	}

	// Viewer reads list & detail: must NOT see evidence, client context, single-user targets, error messages, runtime values, or secrets.
	viewerList := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/scripts/"+stored.ID+"/debug/runs", "viewer-a", "proj-a=viewer", nil)
	if viewerList.Code != http.StatusOK {
		t.Fatalf("viewer list = %d %s", viewerList.Code, viewerList.Body.String())
	}
	viewerDetail := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+saveOut.Run.ID, "viewer-a", "proj-a=viewer", nil)
	if viewerDetail.Code != http.StatusOK {
		t.Fatalf("viewer detail = %d %s", viewerDetail.Code, viewerDetail.Body.String())
	}
	for _, body := range []string{viewerList.Body.String(), viewerDetail.Body.String()} {
		for _, forbidden := range []string{"evidence\"", "client_context", "internal.invalid", "literal-query-value", "literal-runtime-header-visible", "visible-runtime-var", "SECRET-TOKEN-9911", basicPass, basicComposite, "internal error at target"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("viewer disclosure leaked %q in %s", forbidden, body)
			}
		}
	}

	// Viewer rejected from /evidence, /export, DELETE.
	for _, reqSpec := range []struct{ method, suffix string }{
		{http.MethodGet, "/evidence"},
		{http.MethodGet, "/export"},
		{http.MethodDelete, ""},
	} {
		resp := doSavedRunTrustedReq(t, server, reqSpec.method, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+saveOut.Run.ID+reqSpec.suffix, "viewer-a", "proj-a=viewer", nil)
		if resp.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s = %d, want 403", reqSpec.method, reqSpec.suffix, resp.Code)
		}
	}

	// Foreign editor rejected across list, get, evidence, export, delete.
	for _, reqSpec := range []struct{ method, suffix string }{
		{http.MethodGet, ""},
		{http.MethodGet, "/" + saveOut.Run.ID},
		{http.MethodGet, "/" + saveOut.Run.ID + "/evidence"},
		{http.MethodGet, "/" + saveOut.Run.ID + "/export"},
		{http.MethodDelete, "/" + saveOut.Run.ID},
	} {
		resp := doSavedRunTrustedReq(t, server, reqSpec.method, "/api/v1/scripts/"+stored.ID+"/debug/runs"+reqSpec.suffix, "editor-b", "proj-b=editor", nil)
		if resp.Code != http.StatusForbidden && resp.Code != http.StatusNotFound {
			t.Fatalf("foreign %s %s = %d, want 403/404", reqSpec.method, reqSpec.suffix, resp.Code)
		}
	}

	// Read-only service account ("read" scope) can read list/detail but NOT /evidence or /export.
	apiKey := "sa-read-saved-runs-key"
	keySum := sha256.Sum256([]byte(apiKey))
	if err := store.SaveServiceAccount(&storage.ServiceAccount{
		ID:           "sa-read-only",
		Name:         "Read SA",
		KeyHash:      fmt.Sprintf("%x", keySum[:]),
		Active:       true,
		ProjectRoles: map[string][]string{"proj-a": {RoleEditor}},
		Scopes:       []string{"read"},
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveServiceAccount: %v", err)
	}
	for _, deniedSuffix := range []string{"/evidence", "/export"} {
		saReq := httptest.NewRequest(http.MethodGet, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+saveOut.Run.ID+deniedSuffix, nil)
		saReq.Header.Set("X-APEXLoad-API-Key", apiKey)
		saResp := httptest.NewRecorder()
		server.mux.ServeHTTP(saResp, saReq)
		if saResp.Code != http.StatusForbidden {
			t.Fatalf("read-scoped SA GET %s = %d, want 403", deniedSuffix, saResp.Code)
		}
	}

	// Editor reads /evidence: keeps literal runtime values, masks secret-store value with [REDACTED].
	evidenceResp := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+saveOut.Run.ID+"/evidence", "editor-a", "proj-a=editor", nil)
	if evidenceResp.Code != http.StatusOK {
		t.Fatalf("editor evidence = %d %s", evidenceResp.Code, evidenceResp.Body.String())
	}
	evidenceBody := evidenceResp.Body.String()
	if !strings.Contains(evidenceBody, "literal-query-value") || !strings.Contains(evidenceBody, "literal-runtime-header-visible") || !strings.Contains(evidenceBody, "visible-runtime-var") {
		t.Fatalf("editor evidence dropped non-secret runtime values: %s", evidenceBody)
	}
	if !strings.Contains(evidenceBody, "[REDACTED]") || strings.Contains(evidenceBody, "SECRET-TOKEN-9911") || strings.Contains(evidenceBody, basicPass) || strings.Contains(evidenceBody, basicComposite) {
		t.Fatalf("secret-store value not properly masked in saved evidence: %s", evidenceBody)
	}

	// Editor CSV export on single-user -> 409 Conflict; JSON export -> 200 OK without leaking raw secret.
	csvExport := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+saveOut.Run.ID+"/export?format=csv", "editor-a", "proj-a=editor", nil)
	if csvExport.Code != http.StatusConflict {
		t.Fatalf("single-user csv export = %d, want 409", csvExport.Code)
	}
	jsonExport := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+saveOut.Run.ID+"/export?format=json", "editor-a", "proj-a=editor", nil)
	if jsonExport.Code != http.StatusOK {
		t.Fatalf("single-user json export = %d %s", jsonExport.Code, jsonExport.Body.String())
	}
	if !strings.Contains(jsonExport.Body.String(), `"apexload.script_debug_saved_export.v1"`) || strings.Contains(jsonExport.Body.String(), "SECRET-TOKEN-9911") {
		t.Fatalf("unexpected json export body: %s", jsonExport.Body.String())
	}

	// Verify audit trail records save, two evidence reads (/evidence + /export), and delete.
	delResp := doSavedRunTrustedReq(t, server, http.MethodDelete, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+saveOut.Run.ID, "editor-a", "proj-a=editor", nil)
	if delResp.Code != http.StatusNoContent {
		t.Fatalf("editor delete = %d %s, want 204", delResp.Code, delResp.Body.String())
	}
	afterDel := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+saveOut.Run.ID, "editor-a", "proj-a=editor", nil)
	if afterDel.Code != http.StatusNotFound {
		t.Fatalf("get after delete = %d, want 404", afterDel.Code)
	}

	audits, err := store.ListAuditEvents(storage.AuditEventFilter{ProjectID: "proj-a", Limit: 50})
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	actionCounts := map[string]int{}
	for _, ev := range audits {
		actionCounts[ev.Action]++
	}
	if actionCounts["script_debug.run.save"] != 2 || actionCounts["script_debug.run.evidence_read"] != 2 || actionCounts["script_debug.run.delete"] != 1 {
		t.Fatalf("audit action counts = %+v, want save=2 evidence_read=2 delete=1", actionCounts)
	}
}

func TestScriptDebugSavedRunSaveConflictStates(t *testing.T) {
	server, store := newSavedRunsTestServer(t)
	now := time.Now().UTC()
	stored, err := server.runner.StoreScriptDurable(&dsl.Script{
		ID:        "conflict-script-a",
		Name:      "Conflict Script",
		Version:   "1",
		Protocol:  "http",
		ProjectID: "proj-a",
		Actions:   []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "http://127.0.0.1:1"}},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}

	installSession := func(id string, s *ScriptDebugSession) {
		server.scriptDebug.mu.Lock()
		server.scriptDebug.sessions[id] = s
		server.scriptDebug.mu.Unlock()
	}
	finishedReport := &engine.ReplayReport{Group: "g", Protocol: "http", StartedAt: now, CompletedAt: now, Success: true, ScriptHash: "sha256:h", Events: []engine.ReplayActionEvent{}}

	cases := []struct {
		name    string
		session *ScriptDebugSession
	}{
		{"active running session", &ScriptDebugSession{ID: "c-running", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "script_debug", Status: ScriptDebugRunning, FinalReport: finishedReport}},
		{"active paused session", &ScriptDebugSession{ID: "c-paused", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "script_debug", Status: ScriptDebugPaused, FinalReport: finishedReport}},
		{"unfenced completed session", &ScriptDebugSession{ID: "c-unfenced", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "script_debug", Status: ScriptDebugCompleted, terminalFenceEstablished: false, FinalReport: finishedReport}},
		{"draft script session", &ScriptDebugSession{ID: "c-draft", ProjectID: "proj-a", ScriptID: "", Mode: "script_debug", Status: ScriptDebugCompleted, terminalFenceEstablished: true, FinalReport: finishedReport}},
		{"replay session not savable", &ScriptDebugSession{ID: "c-replay", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "replay", Status: ScriptDebugCompleted, terminalFenceEstablished: true, FinalReport: finishedReport}},
		{"runtime evidence unavailable", &ScriptDebugSession{ID: "c-unavail", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "script_debug", Status: ScriptDebugCompleted, terminalFenceEstablished: true, RuntimeEvidenceUnavailable: true, FinalReport: finishedReport}},
		{"missing single-user report", &ScriptDebugSession{ID: "c-noreport", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "script_debug", Status: ScriptDebugFailed, terminalFenceEstablished: true, FinalReport: nil}},
		{"PR 5a concurrency save not enabled", &ScriptDebugSession{ID: "c-conc", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "concurrency", Status: ScriptDebugCompleted, terminalFenceEstablished: true}},
	}
	for _, tc := range cases {
		installSession(tc.session.ID, tc.session)
		resp := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+tc.session.ID+"/save", "editor-a", "proj-a=editor", map[string]any{"name": tc.name})
		if resp.Code != http.StatusConflict {
			t.Fatalf("%s = %d %s, want 409", tc.name, resp.Code, resp.Body.String())
		}
	}

	// Fill 20 saved runs via store, then verify 21st save via HTTP returns 409 while idempotent save of run 1 returns 200.
	for i := 1; i <= storage.MaxSavedDebugRunsPerScript; i++ {
		sessID := fmt.Sprintf("cap-sess-%02d", i)
		if _, _, err := store.SaveScriptDebugRun(t.Context(), storage.ScriptDebugRun{
			ScriptDebugRunMeta: storage.ScriptDebugRunMeta{
				ScriptDebugRunHeader: storage.ScriptDebugRunHeader{
					ID: fmt.Sprintf("cap-run-%02d", i), ProjectID: "proj-a", ScriptID: stored.ID, SourceSessionID: sessID,
					Name: sessID, Mode: storage.ScriptDebugRunModeSingle, Outcome: "passed", Protocol: "http",
					VUsers: 1, Iterations: 1, Header: json.RawMessage(`{"outcome":"passed"}`), CreatedAt: now, ExpiresAt: now.Add(time.Hour),
				},
			},
			Evidence: json.RawMessage(`{"session":{"id":"` + sessID + `"}}`),
		}); err != nil {
			t.Fatalf("seed cap run %d: %v", i, err)
		}
	}
	installSession("c-21", &ScriptDebugSession{ID: "c-21", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "script_debug", Status: ScriptDebugCompleted, terminalFenceEstablished: true, StartedAt: &now, CompletedAt: &now, FinalReport: finishedReport})
	overCapResp := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/c-21/save", "editor-a", "proj-a=editor", map[string]any{"name": "21st"})
	if overCapResp.Code != http.StatusConflict {
		t.Fatalf("21st save over cap = %d %s, want 409", overCapResp.Code, overCapResp.Body.String())
	}
	installSession("cap-sess-01", &ScriptDebugSession{ID: "cap-sess-01", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "script_debug", Status: ScriptDebugCompleted, terminalFenceEstablished: true, StartedAt: &now, CompletedAt: &now, FinalReport: finishedReport})
	idempResp := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/cap-sess-01/save", "editor-a", "proj-a=editor", map[string]any{"name": "re-save 1"})
	if idempResp.Code != http.StatusOK {
		t.Fatalf("idempotent save at cap = %d %s, want 200", idempResp.Code, idempResp.Body.String())
	}
}

func TestScriptDebugSavedRunSingleUserTrimCascade(t *testing.T) {
	now := time.Now().UTC()
	bigScreenshot := strings.Repeat("S", 30000)
	bigHTML := strings.Repeat("<html>", 5000)
	bigNetBody := strings.Repeat("N", 20000)
	bigPassBody := strings.Repeat("P", 12000)
	bigFailBody := strings.Repeat("F", 2500)

	makeRichSession := func() *ScriptDebugSession {
		rawOut := make([]string, 80)
		for i := range rawOut {
			rawOut[i] = strings.Repeat("R", 200)
		}
		var logs []ScriptDebugLogEntry
		for i := 0; i < 40; i++ {
			logs = append(logs, ScriptDebugLogEntry{ID: fmt.Sprintf("dbg-%d", i), Level: "debug", Category: "http", Message: strings.Repeat("D", 200), Timestamp: now})
		}
		logs = append(logs, ScriptDebugLogEntry{ID: "err-1", Level: "error", Category: "http", Message: "failure log MUST stay longest", Timestamp: now})

		snapPass := &protocol.ErrorSnapshot{
			RequestMethod:    "GET",
			RequestURL:       "/pass",
			ResponseStatus:   200,
			HTML:             bigHTML,
			ScreenshotBase64: bigScreenshot,
			NetworkEntries: []protocol.NetworkEntry{{
				URL:         "/asset.js",
				Method:      "GET",
				StatusCode:  200,
				RequestBody: bigNetBody,
				HAR:         &protocol.ReplayHARExchange{StartedAt: now, RequestBody: &protocol.ReplayHARBody{Text: bigNetBody}, ResponseBody: &protocol.ReplayHARBody{Text: bigNetBody}},
			}},
		}
		passEv1 := engine.ReplayActionEvent{
			EventID: "pass-1", EventIndex: 0, ActionIndex: 0, Phase: "action", ActionName: "Pass 1", ActionType: "request",
			Success: true, StartedAt: now, CompletedAt: now, Body: bigPassBody, HTML: bigHTML, Screenshot: bigScreenshot, Snapshot: snapPass,
		}
		passEv2 := engine.ReplayActionEvent{
			EventID: "pass-2", EventIndex: 1, ActionIndex: 1, Phase: "action", ActionName: "Pass 2", ActionType: "request",
			Success: true, StartedAt: now, CompletedAt: now, Body: bigPassBody,
		}
		failEv := engine.ReplayActionEvent{
			EventID: "fail-1", EventIndex: 2, ActionIndex: 2, Phase: "action", ActionName: "Fail", ActionType: "request",
			Success: false, StatusCode: 500, ErrorMessage: "server failure", StartedAt: now, CompletedAt: now, Body: bigFailBody,
		}
		return &ScriptDebugSession{
			ID: "trim-sess", ProjectID: "proj-a", ScriptID: "script-trim", Mode: "script_debug", Status: ScriptDebugFailed,
			terminalFenceEstablished: true, Protocol: "browser", StartedAt: &now, CompletedAt: &now,
			Logs: logs, RawOutput: rawOut,
			FinalReport: &engine.ReplayReport{
				Group: "g", Protocol: "browser", StartedAt: now, CompletedAt: now, Success: false,
				Events:    []engine.ReplayActionEvent{passEv1, passEv2, failEv},
				Snapshots: []*protocol.ErrorSnapshot{snapPass},
			},
		}
	}

	fullBytes, noTrim, err := trimSingleUserEvidenceToCap(makeRichSession(), 10<<20)
	if err != nil || noTrim.any() {
		t.Fatalf("uncapped trim = (%v, %+v)", err, noTrim)
	}

	// Stage 1: cap just below full size strips screenshots while preserving HTML & network bodies.
	step1Limit := len(fullBytes) - len(bigScreenshot)
	step1Bytes, step1Counts, err := trimSingleUserEvidenceToCap(makeRichSession(), step1Limit)
	if err != nil || len(step1Bytes) > step1Limit {
		t.Fatalf("step 1 trim err=%v len=%d limit=%d", err, len(step1Bytes), step1Limit)
	}
	if step1Counts.Screenshots == 0 || step1Counts.HTML != 0 || step1Counts.NetworkBodies != 0 {
		t.Fatalf("step 1 trimmed wrong stages: %+v", step1Counts)
	}

	// Strict tight cap (20 KiB): strips screenshots, HTML, network bodies, raw output, debug logs, compacts/drops passing before touching failed event + error log.
	tightLimit := 20 << 10
	tightBytes, tightCounts, err := trimSingleUserEvidenceToCap(makeRichSession(), tightLimit)
	if err != nil || len(tightBytes) > tightLimit {
		t.Fatalf("tight trim err=%v len=%d limit=%d", err, len(tightBytes), tightLimit)
	}
	if tightCounts.Screenshots == 0 || tightCounts.HTML == 0 || tightCounts.NetworkBodies == 0 || tightCounts.RawOutputLines == 0 || tightCounts.DebugLogs == 0 {
		t.Fatalf("expected early trim stages to run before event trimming: %+v", tightCounts)
	}
	var decoded scriptDebugSavedSessionPayload
	if err := json.Unmarshal(tightBytes, &decoded); err != nil {
		t.Fatalf("decode trimmed evidence: %v", err)
	}
	hasFailure := false
	for _, ev := range decoded.Session.FinalReport.Events {
		if ev.EventID == "fail-1" {
			hasFailure = true
		}
	}
	if !hasFailure {
		t.Fatalf("failed event dropped while larger passing budget could be sacrificed: %+v", tightCounts)
	}
}

func TestScriptDebugSavedRunJanitorPruneLeaderOnly(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "janitor.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "proj-a", Name: "proj-a", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScript(&dsl.Script{ID: "jan-script", Name: "Jan", ProjectID: "proj-a"}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		id  string
		exp time.Time
	}{
		{"jan-expired-follower", now.Add(-time.Hour)},
		{"jan-expired-leader", now.Add(-time.Hour)},
		{"jan-live", now.Add(time.Hour)},
	} {
		if _, _, err := store.SaveScriptDebugRun(t.Context(), storage.ScriptDebugRun{
			ScriptDebugRunMeta: storage.ScriptDebugRunMeta{
				ScriptDebugRunHeader: storage.ScriptDebugRunHeader{
					ID: item.id, ProjectID: "proj-a", ScriptID: "jan-script", SourceSessionID: "sess-" + item.id,
					Name: item.id, Mode: storage.ScriptDebugRunModeSingle, Outcome: "passed", Protocol: "http",
					VUsers: 1, Iterations: 1, Header: json.RawMessage(`{"outcome":"passed"}`), CreatedAt: now.Add(-91 * 24 * time.Hour), ExpiresAt: item.exp,
				},
			},
			Evidence: json.RawMessage(`{"session":{"id":"x"}}`),
		}); err != nil {
			t.Fatalf("seed %s: %v", item.id, err)
		}
	}

	// Follower HA replica must NOT physically delete expired rows.
	follower := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true})
	follower.scriptDebug.PruneExpired()
	if err := store.DeleteScriptDebugRun(t.Context(), "proj-a", "jan-script", "jan-expired-follower"); err != nil {
		t.Fatalf("follower unexpectedly pruned expired row: DeleteScriptDebugRun err=%v", err)
	}

	// Single-leader server physically deletes remaining expired row while leaving live row.
	leader := NewServer(ServerConfig{Store: store, HAExecutionLeadership: false})
	leader.scriptDebug.PruneExpired()
	if err := store.DeleteScriptDebugRun(t.Context(), "proj-a", "jan-script", "jan-expired-leader"); err != storage.ErrScriptDebugRunNotFound {
		t.Fatalf("expected leader prune to remove jan-expired-leader, DeleteScriptDebugRun err=%v", err)
	}
	if gotLive, err := store.GetScriptDebugRunMeta(t.Context(), "proj-a", "jan-script", "jan-live"); err != nil || gotLive.ID != "jan-live" {
		t.Fatalf("leader prune removed live run: (%+v, %v)", gotLive, err)
	}
}

func TestScriptDebugSavedRunHeaderPreservedAfterTrimAndSnapshotsPrunedFirstAndUTF8Name(t *testing.T) {
	server, _ := newSavedRunsTestServer(t)
	now := time.Now().UTC()
	utf8ScriptName := strings.Repeat("日本語テスト", 45) // > 256 bytes with multibyte runes
	stored, err := server.runner.StoreScriptDurable(&dsl.Script{
		ID:        "script-utf8-trim",
		Name:      utf8ScriptName,
		Version:   "1",
		Protocol:  "http",
		ProjectID: "proj-a",
		Actions:   []dsl.Action{{Name: "Step", Type: "request", Method: "GET", Target: "http://127.0.0.1:1"}},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	t.Setenv("APEXLOAD_DEBUG_SAVED_RUN_MAX_BYTES", "65536")

	var events []engine.ReplayActionEvent
	for i := 0; i < 6; i++ {
		events = append(events, engine.ReplayActionEvent{
			EventID: fmt.Sprintf("pass-%d", i), EventIndex: i, ActionIndex: 0, Phase: "action", ActionName: "Pass", ActionType: "request",
			Success: true, StatusCode: 200, StartedAt: now, CompletedAt: now, Body: strings.Repeat("P", 18000),
		})
	}
	events = append(events, engine.ReplayActionEvent{
		EventID: "fail-1", EventIndex: 6, ActionIndex: 0, Phase: "action", ActionName: "Fail", ActionType: "request",
		Success: false, StatusCode: 500, ErrorMessage: "boom", StartedAt: now, CompletedAt: now, Body: "err",
	})
	server.scriptDebug.mu.Lock()
	server.scriptDebug.sessions["sess-pretrim"] = &ScriptDebugSession{
		ID: "sess-pretrim", ProjectID: "proj-a", ScriptID: stored.ID, Mode: "script_debug", Status: ScriptDebugFailed,
		terminalFenceEstablished: true, Protocol: "http", StartedAt: &now, CompletedAt: &now,
		FinalReport: &engine.ReplayReport{Group: "g", Protocol: "http", StartedAt: now, CompletedAt: now, Success: false, Events: events},
	}
	server.scriptDebug.mu.Unlock()

	saveResp := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/sess-pretrim/save", "editor-a", "proj-a=editor", map[string]any{})
	if saveResp.Code != http.StatusCreated {
		t.Fatalf("save pre-trim/utf8 status = %d %s", saveResp.Code, saveResp.Body.String())
	}
	var saved ScriptDebugSavedRunSaveResponse
	if err := json.Unmarshal(saveResp.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode save resp: %v", err)
	}
	if saved.Run.Name == "" || len(saved.Run.Name) > maxSavedDebugRunNameLen || !utf8.ValidString(saved.Run.Name) {
		t.Fatalf("invalid default UTF-8 run name: len=%d valid=%v %q", len(saved.Run.Name), utf8.ValidString(saved.Run.Name), saved.Run.Name)
	}
	var hdr ScriptDebugSingleUserHeader
	if err := json.Unmarshal(saved.Run.Header, &hdr); err != nil {
		t.Fatalf("decode header: %v", err)
	}
	if !hdr.EvidenceTrimmed || hdr.PassedActions != 6 || hdr.FailedActions != 1 {
		t.Fatalf("expected pre-trim counts preserved after trimming (6 pass, 1 fail), got %+v", hdr)
	}

	// Verify metadata-heavy passing FinalReport.Snapshots (no bodies/HTML/screenshots) prune BEFORE error logs & failed events,
	// duplicate events across FinalReport.Events + session.Events aren't double-counted, and surviving Snapshot strips record counts.
	var resources []protocol.ResourceSnapshot
	for i := 0; i < 60; i++ {
		resources = append(resources, protocol.ResourceSnapshot{RequestURL: fmt.Sprintf("https://cdn.example.test/asset-%02d/%s", i, strings.Repeat("x", 200)), ResponseStatus: 200, ResponseBodyState: "omitted"})
	}
	passSnapAttached := &protocol.ErrorSnapshot{RequestMethod: "GET", RequestURL: "/pass-attached", ResponseStatus: 200, Resources: resources}
	passSnapOrphan := &protocol.ErrorSnapshot{RequestMethod: "GET", RequestURL: "/pass-orphan", ResponseStatus: 200, Resources: resources}
	dupPassEv := engine.ReplayActionEvent{
		EventID: "dup-pass", EventIndex: 0, ActionIndex: 0, Phase: "action", ActionName: "Pass", ActionType: "request",
		Success: true, Screenshot: strings.Repeat("S", 256), Snapshot: passSnapAttached, StartedAt: now, CompletedAt: now,
	}
	failEv := engine.ReplayActionEvent{
		EventID: "fail-keep", EventIndex: 1, ActionIndex: 1, Phase: "action", ActionName: "Fail", ActionType: "request",
		Success: false, StatusCode: 500, ErrorMessage: "must survive", StartedAt: now, CompletedAt: now,
	}
	metaSession := &ScriptDebugSession{
		ID: "snap-meta", ProjectID: "proj-a", ScriptID: "script-trim", Mode: "script_debug", Status: ScriptDebugFailed,
		terminalFenceEstablished: true, Protocol: "browser", StartedAt: &now, CompletedAt: &now,
		Events: []engine.ReplayActionEvent{dupPassEv},
		Logs:   []ScriptDebugLogEntry{{ID: "err-log", Level: "error", Category: "http", Message: "keep me", Timestamp: now}},
		FinalReport: &engine.ReplayReport{
			Group: "g", Protocol: "browser", StartedAt: now, CompletedAt: now, Success: false,
			Events:    []engine.ReplayActionEvent{dupPassEv, failEv},
			Snapshots: []*protocol.ErrorSnapshot{passSnapAttached, passSnapOrphan},
		},
	}
	capBytes := 6 << 10
	trimmedBytes, trimCounts, err := trimSingleUserEvidenceToCap(metaSession, capBytes)
	if err != nil || len(trimmedBytes) > capBytes {
		t.Fatalf("trim meta snapshot session failed: err=%v len=%d counts=%+v", err, len(trimmedBytes), trimCounts)
	}
	if trimCounts.Screenshots != 1 || trimCounts.Snapshots < 2 || trimCounts.DroppedFailedEvents != 0 || trimCounts.DroppedLogs != 0 {
		t.Fatalf("expected screenshots=1 (no double-count), snapshots>=2 pruned before failed events/logs, got %+v", trimCounts)
	}
	if !trimCounts.any() {
		t.Fatalf("expected trimCounts.any() true")
	}

	// Surviving unattached failure snapshot stripped at final fallback must also set Snapshots count > 0.
	failSnapOnly := &ScriptDebugSession{
		ID: "snap-fail-only", ProjectID: "proj-a", ScriptID: "script-trim", Mode: "script_debug", Status: ScriptDebugFailed,
		terminalFenceEstablished: true, Protocol: "browser", StartedAt: &now, CompletedAt: &now,
		FinalReport: &engine.ReplayReport{
			Group: "g", Protocol: "browser", StartedAt: now, CompletedAt: now, Success: false,
			Snapshots: []*protocol.ErrorSnapshot{{RequestMethod: "GET", RequestURL: "/fail-unattached", ResponseStatus: 500, Resources: resources}},
		},
	}
	_, failSnapCounts, err := trimSingleUserEvidenceToCap(failSnapOnly, 2<<10)
	if err != nil {
		t.Fatalf("trim surviving unattached snapshot: %v", err)
	}
	if failSnapCounts.Snapshots != 1 || !failSnapCounts.any() {
		t.Fatalf("expected surviving snapshot strip to increment Snapshots=1, got %+v", failSnapCounts)
	}
}

func TestScriptDebugSavedRunSaveRequestDecoding(t *testing.T) {
	server, _ := newSavedRunsTestServer(t)
	stored, err := server.runner.StoreScriptDurable(&dsl.Script{
		ID:        "saved-run-script-decode",
		Name:      "Decode Guard",
		Version:   "1",
		Protocol:  "http",
		ProjectID: "proj-a",
		Actions: []dsl.Action{
			{Name: "OK", Type: "request", Method: "GET", Target: "https://internal.invalid/ok"},
		},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}

	now := time.Now().UTC()
	server.scriptDebug.mu.Lock()
	server.scriptDebug.sessions["sess-decode"] = &ScriptDebugSession{
		ID:                       "sess-decode",
		ProjectID:                stored.ProjectID,
		ScriptID:                 stored.ID,
		Mode:                     "script_debug",
		Status:                   ScriptDebugCompleted,
		Protocol:                 "http",
		Group:                    "Decode Guard-debug",
		terminalFenceEstablished: true,
		resolvedContentRevision:  stored.ContentRevision,
		StartedAt:                &now,
		CompletedAt:              &now,
		FinalReport: &engine.ReplayReport{
			Group:       "Decode Guard-debug",
			Protocol:    "http",
			Success:     true,
			StartedAt:   now,
			CompletedAt: now,
		},
	}
	server.scriptDebug.mu.Unlock()

	doRawSave := func(rawBody string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/script-debug/sessions/sess-decode/save", strings.NewReader(rawBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-Request-User", "editor-a")
		req.Header.Set("X-APEXLoad-Project-Roles", "proj-a=editor")
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	if resp := doRawSave(`{"name":"x","unknown_field":true}`); resp.Code != http.StatusBadRequest {
		t.Fatalf("unknown field save = %d %s, want 400", resp.Code, resp.Body.String())
	}
	if resp := doRawSave(`{"name":"x"}{"trailing":1}`); resp.Code != http.StatusBadRequest {
		t.Fatalf("trailing JSON save = %d %s, want 400", resp.Code, resp.Body.String())
	}

	oversized := `{"name":"x","note":"` + strings.Repeat("a", maxSaveDebugRunRequestBytes) + `"}`
	if resp := doRawSave(oversized); resp.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized save = %d %s, want 413", resp.Code, resp.Body.String())
	}

	emptyResp := doRawSave("")
	if emptyResp.Code != http.StatusCreated {
		t.Fatalf("empty body save = %d %s, want 201", emptyResp.Code, emptyResp.Body.String())
	}
	var out ScriptDebugSavedRunSaveResponse
	if err := json.Unmarshal(emptyResp.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode empty body save response: %v", err)
	}
	if !out.Created || !strings.HasPrefix(out.Run.Name, "Decode Guard") {
		t.Fatalf("expected default run name starting with script name, got %+v", out)
	}
}
