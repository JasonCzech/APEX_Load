package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

func postRawJSON(server *Server, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	return resp
}

func storeOverridePayloadScript(t *testing.T, server *Server, protocolName string) *StoredScript {
	t.Helper()
	stored := server.runner.StoreScript(&dsl.Script{
		Name: "Override payload target", Version: "1.0.0", Protocol: protocolName,
		Config:  dsl.ScriptConfig{BaseURL: "https://stored.example.test"},
		Actions: []dsl.Action{{Name: "step-1", Type: "GET", Method: "GET", Target: "/items/{{env.HOST}}"}},
	})
	if stored == nil {
		t.Fatal("StoreScript returned nil")
	}
	return stored
}

// A listed env key with no env entry would blank {{env.KEY}}; the start is
// refused. An explicit empty string is still a value.
func TestDebugStartRejectsListedEnvKeyWithoutValue(t *testing.T) {
	protocolName := registerReplayAPIProtocol(t, func(action *protocol.Action) (*protocol.Result, error) {
		return &protocol.Result{StatusCode: 200, Success: true}, nil
	})
	server := NewServer(ServerConfig{})
	stored := storeOverridePayloadScript(t, server, protocolName)
	path := "/api/v1/scripts/" + stored.ID + "/debug/sessions"

	missing := postRawJSON(server, path, `{"replay_session_id":"77777777-7777-4777-8777-777777777771","runtime_overrides":{"override_fields":["env.HOST"]}}`)
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), "env.HOST") {
		t.Fatalf("listed env key without value: %d %s", missing.Code, missing.Body.String())
	}
	caseVariant := postRawJSON(server, path, `{"replay_session_id":"77777777-7777-4777-8777-777777777772","runtime_overrides":{"override_fields":["env.HOST"],"env":{"host":"x"}}}`)
	if caseVariant.Code != http.StatusBadRequest {
		t.Fatalf("env names are case-sensitive; a case-variant entry is not the listed key: %d %s", caseVariant.Code, caseVariant.Body.String())
	}
	empty := postRawJSON(server, path, `{"replay_session_id":"77777777-7777-4777-8777-777777777773","runtime_overrides":{"override_fields":["env.HOST"],"env":{"HOST":""}}}`)
	if empty.Code != http.StatusOK {
		t.Fatalf("explicit empty env value: %d %s", empty.Code, empty.Body.String())
	}
}

// Unknown keys inside runtime_overrides are refused on every replay and debug
// start route, while the top-level body stays tolerant.
func TestReplayAndDebugStartsRejectUnknownRuntimeOverrideKeys(t *testing.T) {
	protocolName := registerReplayAPIProtocol(t, func(action *protocol.Action) (*protocol.Result, error) {
		return &protocol.Result{StatusCode: 200, Success: true}, nil
	})
	server := NewServer(ServerConfig{})
	stored := storeOverridePayloadScript(t, server, protocolName)
	routes := []string{
		"/api/v1/scripts/" + stored.ID + "/debug/sessions",
		"/api/v1/scripts/" + stored.ID + "/replay/sessions",
		"/api/v1/scripts/" + stored.ID + "/replay",
	}
	for _, route := range routes {
		misspelled := postRawJSON(server, route, `{"runtime_overrides":{"base_ur":"https://typo.example.test"}}`)
		if misspelled.Code != http.StatusBadRequest || !strings.Contains(misspelled.Body.String(), "base_ur") {
			t.Fatalf("%s misspelled top-level override key: %d %s", route, misspelled.Code, misspelled.Body.String())
		}
		misplaced := postRawJSON(server, route, `{"runtime_overrides":{"override_fields":["browser.user_agent"],"browser":{"user_agent":"X"}}}`)
		if misplaced.Code != http.StatusBadRequest || !strings.Contains(misplaced.Body.String(), "user_agent") {
			t.Fatalf("%s value under the compact browser key: %d %s", route, misplaced.Code, misplaced.Body.String())
		}
	}
	tolerant := postRawJSON(server, "/api/v1/scripts/"+stored.ID+"/replay",
		`{"a_future_top_level_field":true,"runtime_overrides":{"override_fields":["env.HOST"],"env":{"HOST":"ok"}}}`)
	if tolerant.Code != http.StatusOK {
		t.Fatalf("unknown top-level field must stay tolerated: %d %s", tolerant.Code, tolerant.Body.String())
	}
}

// The classic stored-script replay takes the same revision pin as the
// session routes.
func TestClassicReplayStoredScriptPinsExpectedContentRevision(t *testing.T) {
	var targets []string
	protocolName := registerReplayAPIProtocol(t, func(action *protocol.Action) (*protocol.Result, error) {
		targets = append(targets, action.Target)
		return &protocol.Result{StatusCode: 200, Success: true}, nil
	})
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "replay-revision.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	server := NewServer(ServerConfig{Store: store})
	first, err := server.runner.CreateScriptAuthoringDurable(&dsl.Script{
		ID: "replay-revision-script", Name: "Replay revision", Version: "1.0.0", Protocol: protocolName,
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://stored.example.test"},
		Actions:   []dsl.Action{{Name: "step-1", Type: "GET", Method: "GET", Target: "/r1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	revised := *first.Script
	revised.Actions = []dsl.Action{{Name: "step-1", Type: "GET", Method: "GET", Target: "/r2"}}
	second, _, err := server.runner.UpdateScriptAuthoringDurable(first.ID, &revised, scriptAuthoringPrecondition(first))
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/scripts/" + first.ID + "/replay"
	stale := authoringAPIRequest(t, server, http.MethodPost, path, map[string]any{"expected_content_revision": first.ContentRevision}, "")
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), scriptDebugRevisionChangedCode) {
		t.Fatalf("classic replay at a superseded revision: %d %s", stale.Code, stale.Body.String())
	}
	if len(targets) != 0 {
		t.Fatalf("a refused replay executed %v", targets)
	}
	current := authoringAPIRequest(t, server, http.MethodPost, path, map[string]any{"expected_content_revision": second.ContentRevision}, "")
	if current.Code != http.StatusOK {
		t.Fatalf("classic replay at the current revision: %d %s", current.Code, current.Body.String())
	}
	if strings.Join(targets, ",") != "/r2" {
		t.Fatalf("executed targets = %v, want the pinned revision", targets)
	}
}

// A benign session override on an approved Java VUser script keeps the
// approval valid on the prepared clone (the debug and replay routes share
// this step).
func TestReplayOrDebugBenignOverrideKeepsJavaVuserApproval(t *testing.T) {
	server := newJavaVuserGovernanceServer(t, "project-java-override")
	approved := approveCombinedJavaVuserThroughAPI(t, server, "project-java-override")
	script := approved.Script.Script
	if conflict := server.runner.javaVuserApprovalConflict(script); conflict != "" {
		t.Fatalf("approved script already conflicts: %s", conflict)
	}
	resp := httptest.NewRecorder()
	clone, _, _, ok := server.applyReplayOrDebugRuntimeOverrides(resp, approved.Script.ID, script, script, &RuntimeSettingsOverride{
		ThinkTime:      &dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 250},
		OverrideFields: []string{"think_time"},
	}, nil)
	if !ok {
		t.Fatalf("benign override refused: %d %s", resp.Code, resp.Body.String())
	}
	if clone.Config.ThinkTime.MeanMs != 250 {
		t.Fatalf("override not applied: %#v", clone.Config.ThinkTime)
	}
	if conflict := server.runner.javaVuserApprovalConflict(clone); conflict != "" {
		t.Fatalf("approval conflict after a benign override = %q, want none", conflict)
	}
	if conflict := server.runner.javaVuserApprovalConflict(script); conflict != "" {
		t.Fatalf("stored approved script now conflicts: %s", conflict)
	}
}
