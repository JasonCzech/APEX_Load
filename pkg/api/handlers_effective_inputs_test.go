package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestHandleEvaluateScenarioEffectiveInputsEndpointAndRBAC(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	for _, p := range []*storage.Project{
		{ID: "proj-a", Name: "Project A", CreatedAt: now, UpdatedAt: now},
		{ID: "proj-b", Name: "Project B", CreatedAt: now, UpdatedAt: now},
	} {
		if err := store.SaveProject(p); err != nil {
			t.Fatalf("SaveProject(%s): %v", p.ID, err)
		}
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":0"})
	scriptA := httpScriptWithUserParam("scr-a", "Script A")
	scriptA.ProjectID = "proj-a"
	server.runner.StoreScript(scriptA)

	scriptB := httpScriptWithUserParam("scr-b", "Script B")
	scriptB.ProjectID = "proj-b"
	server.runner.StoreScript(scriptB)

	scenarioB, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:      "Scenario B",
		ProjectID: "proj-b",
		Duration:  "1m",
		Groups:    []CreateGroupEntry{{Name: "GroupB", ScriptID: "scr-b", VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("StoreScenario B: %v", err)
	}

	enableTrustedHeaderAuth(t, server)

	send := func(user, projectRoles string, body any) *httptest.ResponseRecorder {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scenarios/effective-inputs", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-Request-User", user)
		if projectRoles != "" {
			req.Header.Set("X-APEXLoad-Project-Roles", projectRoles)
		}
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// Viewer in proj-a succeeds and sees overridden_fields.
	rec := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		ProjectID: "proj-a",
		Groups: []EffectiveInputsGroupRequest{{
			Name:     "Buyers",
			ScriptID: "scr-a",
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {Selection: patchStrPtr("random")},
			},
		}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer draft evaluate = %d body=%s", rec.Code, rec.Body.String())
	}
	var decoded EffectiveInputsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("Unmarshal response: %v", err)
	}
	if !decoded.Editable || len(decoded.Groups) != 1 || len(decoded.Groups[0].Parameters) != 1 {
		t.Fatalf("unexpected decoded response: %+v", decoded)
	}
	if !reflect.DeepEqual(decoded.Groups[0].Parameters[0].OverriddenFields, map[string]string{"selection": "scenario"}) {
		t.Fatalf("OverriddenFields = %+v, want {selection: scenario}", decoded.Groups[0].Parameters[0].OverriddenFields)
	}

	// Empty body (missing project_id & scenario_id) -> 400.
	if emptyRec := send("viewer-a", "proj-a="+RoleViewer, map[string]any{}); emptyRec.Code != http.StatusBadRequest {
		t.Fatalf("empty request status = %d, want 400 body=%s", emptyRec.Code, emptyRec.Body.String())
	}

	// Missing script WITHOUT project_id/scenario_id: project-scoped caller -> 403; global viewer -> 404.
	if missingNoProj := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		Groups: []EffectiveInputsGroupRequest{{Name: "G1", ScriptID: "missing-script"}},
	}); missingNoProj.Code != http.StatusForbidden {
		t.Fatalf("missing script without project (project-only caller) status = %d, want 403 body=%s", missingNoProj.Code, missingNoProj.Body.String())
	}
	globalMissingPayload, _ := json.Marshal(EffectiveInputsRequest{
		Groups: []EffectiveInputsGroupRequest{{Name: "G1", ScriptID: "missing-script"}},
	})
	globalMissingReq := httptest.NewRequest(http.MethodPost, "/api/v1/scenarios/effective-inputs", bytes.NewReader(globalMissingPayload))
	globalMissingReq.Header.Set("Content-Type", "application/json")
	globalMissingReq.Header.Set("X-Auth-Request-User", "global-viewer")
	globalMissingReq.Header.Set("X-APEXLoad-Roles", RoleViewer)
	globalMissingRec := httptest.NewRecorder()
	server.mux.ServeHTTP(globalMissingRec, globalMissingReq)
	if globalMissingRec.Code != http.StatusNotFound {
		t.Fatalf("missing script without project (global viewer) status = %d, want 404 body=%s", globalMissingRec.Code, globalMissingRec.Body.String())
	}

	// Missing script WITH authorized project_id -> 200 with script_unavailable issue.
	missingWithProj := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		ProjectID: "proj-a",
		Groups:    []EffectiveInputsGroupRequest{{Name: "G1", ScriptID: "missing-script"}},
	})
	if missingWithProj.Code != http.StatusOK {
		t.Fatalf("missing script with project status = %d, want 200 body=%s", missingWithProj.Code, missingWithProj.Body.String())
	}
	var missResp EffectiveInputsResponse
	if err := json.Unmarshal(missingWithProj.Body.Bytes(), &missResp); err != nil {
		t.Fatalf("Unmarshal missingWithProj: %v", err)
	}
	if _, ok := hasEffectiveIssue(missResp.Issues, effectiveInputsIssueScript, effectiveInputsSeverityError); !ok {
		t.Fatalf("expected script_unavailable issue, got %+v", missResp.Issues)
	}

	// Cross-project scenario_id while scoped to proj-a -> 404 (no existence oracle).
	if foreignSc := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		ProjectID:  "proj-a",
		ScenarioID: scenarioB.ID,
	}); foreignSc.Code != http.StatusNotFound {
		t.Fatalf("foreign scenario status = %d, want 404 body=%s", foreignSc.Code, foreignSc.Body.String())
	}

	// Viewer in proj-a probing scenarioB without project_id -> 403 forbidden.
	if crossForbidden := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		ScenarioID: scenarioB.ID,
	}); crossForbidden.Code != http.StatusForbidden {
		t.Fatalf("cross-project scenario_id-only status = %d, want 403 body=%s", crossForbidden.Code, crossForbidden.Body.String())
	}

	// Cross-project script_id mixed with project_id -> 400.
	if crossScript := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		ProjectID: "proj-a",
		Groups:    []EffectiveInputsGroupRequest{{Name: "Bad", ScriptID: "scr-b"}},
	}); crossScript.Code != http.StatusBadRequest {
		t.Fatalf("cross-project script status = %d, want 400 body=%s", crossScript.Code, crossScript.Body.String())
	}
}

func TestHandleGetTestInputsEndpoint(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "proj-a", Name: "Project A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":0"})
	script := httpScriptWithUserParam("scr-test", "Test Flow")
	script.ProjectID = "proj-a"
	server.runner.StoreScript(script)

	test, err := server.runner.CreateTest(CreateTestRequest{
		Name:      "Queued Inputs Test",
		ProjectID: "proj-a",
		Duration:  "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: "scr-test",
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {Selection: patchStrPtr("random")},
			},
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	enableTrustedHeaderAuth(t, server)

	getInputs := func(testID, user, roles string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/inputs", nil)
		req.Header.Set("X-Auth-Request-User", user)
		if roles != "" {
			req.Header.Set("X-APEXLoad-Project-Roles", roles)
		}
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// Viewer in proj-a gets 200 with editable=true and non-empty group revision.
	rec := getInputs(test.ID, "viewer-a", "proj-a="+RoleViewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /tests/{id}/inputs = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp EffectiveInputsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Unmarshal GET response: %v", err)
	}
	if !resp.Editable || len(resp.Groups) != 1 || strings.TrimSpace(resp.Groups[0].Revision) == "" {
		t.Fatalf("unexpected GET inputs response: %+v", resp)
	}

	// Viewer in proj-b -> 403 forbidden.
	if forbidden := getInputs(test.ID, "viewer-b", "proj-b="+RoleViewer); forbidden.Code != http.StatusForbidden {
		t.Fatalf("cross-project viewer GET status = %d, want 403", forbidden.Code)
	}

	// Unknown id: project-only caller -> 403; global admin -> 404.
	if projOnlyUnknown := getInputs("non-existent-test", "viewer-a", "proj-a="+RoleViewer); projOnlyUnknown.Code != http.StatusForbidden {
		t.Fatalf("unknown test GET (project-only caller) status = %d, want 403", projOnlyUnknown.Code)
	}
	globalUnknownReq := httptest.NewRequest(http.MethodGet, "/api/v1/tests/non-existent-test/inputs", nil)
	globalUnknownReq.Header.Set("X-Auth-Request-User", "admin")
	globalUnknownReq.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
	globalUnknownRec := httptest.NewRecorder()
	server.mux.ServeHTTP(globalUnknownRec, globalUnknownReq)
	if globalUnknownRec.Code != http.StatusNotFound {
		t.Fatalf("unknown test GET (global admin) status = %d, want 404", globalUnknownRec.Code)
	}

	// Trimmed terminal run with no retained inputs -> 409 conflict.
	server.runner.mu.Lock()
	managed := server.runner.tests[test.ID]
	managed.Status = "completed"
	managed.initialArchiveProvenance = nil
	managed.Groups[0].script = nil
	managed.Groups[0].baseScript = nil
	server.runner.mu.Unlock()

	if trimmed := getInputs(test.ID, "viewer-a", "proj-a="+RoleViewer); trimmed.Code != http.StatusConflict {
		t.Fatalf("trimmed terminal run status = %d, want 409 body=%s", trimmed.Code, trimmed.Body.String())
	}
}
