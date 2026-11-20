package api

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	if decoded.Groups[0].Revision != "" {
		t.Fatalf("draft Group.Revision = %q, want empty", decoded.Groups[0].Revision)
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

	// Cross-project script_id (or ref key) mixed with project_id -> answered
	// exactly as a missing one: 200 with script_unavailable (no existence
	// oracle).
	storedForeign, ok := server.runner.GetScript("scr-b")
	if !ok {
		t.Fatal("expected scr-b stored")
	}
	for _, foreignID := range []string{"scr-b", storedForeign.RefKey} {
		crossScript := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
			ProjectID: "proj-a",
			Groups:    []EffectiveInputsGroupRequest{{Name: "G1", ScriptID: foreignID}},
		})
		if crossScript.Code != http.StatusOK {
			t.Fatalf("cross-project script %q status = %d, want 200 as for a missing one, body=%s", foreignID, crossScript.Code, crossScript.Body.String())
		}
		var crossResp EffectiveInputsResponse
		if err := json.Unmarshal(crossScript.Body.Bytes(), &crossResp); err != nil {
			t.Fatalf("Unmarshal crossScript: %v", err)
		}
		if issue, ok := hasEffectiveIssue(crossResp.Issues, effectiveInputsIssueScript, effectiveInputsSeverityError); !ok || issue.Message != fmt.Sprintf("script %q is unavailable", foreignID) {
			t.Fatalf("cross-project script %q issues = %+v, want only script_unavailable", foreignID, crossResp.Issues)
		}
		if len(crossResp.Groups) != 1 || crossResp.Groups[0].ScriptName != "" || len(crossResp.Groups[0].Parameters) != 0 {
			t.Fatalf("cross-project script %q disclosed its group: %+v", foreignID, crossResp.Groups)
		}
	}

	// RefKey resolution & fail-closed missing-before-own checks (H1).
	storedA, ok := server.runner.GetScript("scr-a")
	if !ok || strings.TrimSpace(storedA.RefKey) == "" {
		t.Fatalf("expected scr-a RefKey populated, got %+v", storedA)
	}
	storedB, ok := server.runner.GetScript("scr-b")
	if !ok || strings.TrimSpace(storedB.RefKey) == "" {
		t.Fatalf("expected scr-b RefKey populated, got %+v", storedB)
	}
	if ownRefRec := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		Groups: []EffectiveInputsGroupRequest{{Name: "OwnRef", ScriptID: storedA.RefKey}},
	}); ownRefRec.Code != http.StatusOK {
		t.Fatalf("own RefKey without project_id status = %d, want 200 body=%s", ownRefRec.Code, ownRefRec.Body.String())
	}
	if foreignRefRec := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		Groups: []EffectiveInputsGroupRequest{{Name: "ForeignRef", ScriptID: storedB.RefKey}},
	}); foreignRefRec.Code != http.StatusForbidden {
		t.Fatalf("foreign RefKey without project_id status = %d, want 403 body=%s", foreignRefRec.Code, foreignRefRec.Body.String())
	}
	if mixedMissingRec := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		Groups: []EffectiveInputsGroupRequest{
			{Name: "Missing", ScriptID: "does-not-exist-in-a"},
			{Name: "Own", ScriptID: "scr-a"},
		},
	}); mixedMissingRec.Code != http.StatusForbidden {
		t.Fatalf("missing script before own script without project_id status = %d, want 403 body=%s", mixedMissingRec.Code, mixedMissingRec.Body.String())
	}
	if mixedRefRec := send("viewer-a", "proj-a="+RoleViewer, EffectiveInputsRequest{
		Groups: []EffectiveInputsGroupRequest{
			{Name: "Own", ScriptID: "scr-a"},
			{Name: "ForeignRef", ScriptID: storedB.RefKey},
		},
	}); mixedRefRec.Code != http.StatusForbidden {
		// As for a missing script after an own one (above), not a 400
		// that tells a foreign ref key apart from an unused one.
		t.Fatalf("own + foreign RefKey without project_id status = %d, want 403 body=%s", mixedRefRec.Code, mixedRefRec.Body.String())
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
	for _, p := range resp.Groups[0].Parameters {
		if p.Script != nil {
			t.Fatalf("created run parameter %q retained Script baseline %+v, want nil", p.Name, p.Script)
		}
	}
	paramReq := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+test.ID+"/groups/Buyers/parameters", nil)
	paramReq.Header.Set("X-Auth-Request-User", "viewer-a")
	paramReq.Header.Set("X-APEXLoad-Project-Roles", "proj-a="+RoleViewer)
	paramRec := httptest.NewRecorder()
	server.mux.ServeHTTP(paramRec, paramReq)
	if paramRec.Code != http.StatusOK {
		t.Fatalf("GET /tests/{id}/groups/Buyers/parameters = %d body=%s", paramRec.Code, paramRec.Body.String())
	}
	var paramView struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(paramRec.Body.Bytes(), &paramView); err != nil {
		t.Fatalf("Unmarshal parameters response: %v", err)
	}
	if paramView.Revision != resp.Groups[0].Revision {
		t.Fatalf("group parameters revision = %q, inputs revision = %q; want exact match", paramView.Revision, resp.Groups[0].Revision)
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

func TestHandleTestInputsRoundTripsParametersWithCredentials(t *testing.T) {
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
	script := &dsl.Script{
		ID:        "scr-h2",
		ProjectID: "proj-a",
		Name:      "H2 Roundtrip Flow",
		Protocol:  "http",
		Version:   "1.0.0",
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
		Parameters: []dsl.Parameter{
			{
				Name:      "user",
				Type:      "list",
				Values:    []string{"u1", "u2"},
				Selection: "sequential",
				Update:    "once",
			},
			{
				Name:      "auth_header",
				Type:      "list",
				Values:    []string{"Bearer supersecret-token-value-123456"},
				Selection: "sequential",
				Update:    "once",
			},
			{
				Name:      "db_url",
				Type:      "list",
				Values:    []string{"postgres://readonly"},
				Selection: "sequential",
				Update:    "once",
			},
		},
		Actions: []dsl.Action{{
			Name:   "Call",
			Type:   "GET",
			Target: "https://example.test/{{param.user}}?d={{param.db_url}}",
			Headers: map[string]string{
				"Authorization": "{{param.auth_header}}",
			},
		}},
	}
	server.runner.StoreScript(script)

	test, err := server.runner.CreateTest(CreateTestRequest{
		Name:      "H2 Roundtrip Run",
		ProjectID: "proj-a",
		Duration:  "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: "scr-h2",
			VUsers:   1,
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+test.ID+"/inputs", nil)
	getRec := httptest.NewRecorder()
	server.mux.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /tests/{id}/inputs = %d body=%s", getRec.Code, getRec.Body.String())
	}
	var got EffectiveInputsResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("Unmarshal GET /inputs: %v", err)
	}
	if len(got.Groups) != 1 || len(got.Groups[0].Parameters) != 3 {
		t.Fatalf("unexpected GET /inputs groups: %+v", got.Groups)
	}

	byName := make(map[string]dsl.Parameter, 3)
	paramsForPut := make([]dsl.Parameter, 0, 3)
	for _, p := range got.Groups[0].Parameters {
		byName[p.Name] = p.Effective
		eff := p.Effective
		if eff.Name == "user" {
			eff.Selection = "random"
		}
		paramsForPut = append(paramsForPut, eff)
	}
	if want := []string{"Bearer " + maskedScriptSecret}; !reflect.DeepEqual(byName["auth_header"].Values, want) {
		t.Fatalf("auth_header effective values = %v, want %v", byName["auth_header"].Values, want)
	}
	if want := []string{"postgres://readonly"}; !reflect.DeepEqual(byName["db_url"].Values, want) {
		t.Fatalf("db_url effective values = %v, want %v (must not mask non-secret credential-named param)", byName["db_url"].Values, want)
	}

	putBody, err := json.Marshal(map[string]any{
		"expected_revision": got.Groups[0].Revision,
		"parameters":        paramsForPut,
	})
	if err != nil {
		t.Fatal(err)
	}
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/tests/"+test.ID+"/groups/Buyers/parameters", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	server.mux.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /parameters round-trip failed status = %d body=%s", putRec.Code, putRec.Body.String())
	}

	// Verify underlying runtime secret was preserved and db_url stayed intact.
	server.runner.mu.RLock()
	updated := server.runner.tests[test.ID]
	var savedAuth, savedDB []string
	var savedUserSel string
	for _, p := range updated.Groups[0].script.Parameters {
		switch p.Name {
		case "user":
			savedUserSel = p.Selection
		case "auth_header":
			savedAuth = append([]string(nil), p.Values...)
		case "db_url":
			savedDB = append([]string(nil), p.Values...)
		}
	}
	server.runner.mu.RUnlock()
	if savedUserSel != "random" {
		t.Fatalf("user selection = %q, want random", savedUserSel)
	}
	if !reflect.DeepEqual(savedAuth, []string{"Bearer supersecret-token-value-123456"}) {
		t.Fatalf("auth_header runtime value overwritten: %v", savedAuth)
	}
	if !reflect.DeepEqual(savedDB, []string{"postgres://readonly"}) {
		t.Fatalf("db_url runtime value = %v, want [postgres://readonly]", savedDB)
	}

	// Attempting to overwrite auth_header with a new literal credential via PUT must still be rejected.
	var updatedResp struct {
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal(putRec.Body.Bytes(), &updatedResp)
	badParams := make([]dsl.Parameter, 0, len(paramsForPut))
	for _, p := range paramsForPut {
		if p.Name == "auth_header" {
			p.Values = []string{"Bearer another-literal-secret-123456"}
		}
		badParams = append(badParams, p)
	}
	badBody, _ := json.Marshal(map[string]any{
		"expected_revision": updatedResp.Revision,
		"parameters":        badParams,
	})
	badReq := httptest.NewRequest(http.MethodPut, "/api/v1/tests/"+test.ID+"/groups/Buyers/parameters", bytes.NewReader(badBody))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	server.mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected literal Bearer write on PUT /parameters rejected with 400, got %d body=%s", badRec.Code, badRec.Body.String())
	}
}
