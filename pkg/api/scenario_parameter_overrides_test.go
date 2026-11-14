package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestStoreScenarioKeepsValidParameterOverrides(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.StoreScript(httpScriptWithUserParam("script-1", "Checkout"))

	created, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "Valid override scenario",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{
				Name:     "Buyers",
				ScriptID: "script-1",
				VUsers:   1,
				ParameterOverrides: map[string]dsl.ParameterPatch{
					"user": {Selection: patchStrPtr("random")},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	got, ok := runner.GetScenario(created.ID)
	if !ok || len(got.Scripts) != 1 {
		t.Fatalf("GetScenario = (%#v, %v)", got, ok)
	}
	patch, exists := got.Scripts[0].ParameterOverrides["user"]
	if !exists || patch.Selection == nil || *patch.Selection != "random" {
		t.Fatalf("stored ParameterOverrides[user] = %+v, want selection=random", patch)
	}
}

func TestStoreScenarioRejectsInvalidOverrideValue(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.StoreScript(httpScriptWithUserParam("script-1", "Checkout"))

	_, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "Invalid override value",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{
				Name:     "Buyers",
				ScriptID: "script-1",
				VUsers:   1,
				ParameterOverrides: map[string]dsl.ParameterPatch{
					"user": {Selection: patchStrPtr("sometimes")},
				},
			},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "selection must be sequential, random, or unique") {
		t.Fatalf("StoreScenario error = %v, want selection validation message", err)
	}
}

func TestStoreScenarioRejectsNonOverridableField(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.StoreScript(httpScriptWithUserParam("script-1", "Checkout"))

	raw := `{
		"name": "Non-overridable field",
		"duration": "1m",
		"groups": [{
			"name": "Buyers",
			"script_id": "script-1",
			"vusers": 1,
			"parameter_overrides": {
				"user": {"type": "file"}
			}
		}]
	}`
	var req CreateScenarioRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if _, err := runner.StoreScenario(req); err == nil || !strings.Contains(err.Error(), "type cannot be overridden") {
		t.Fatalf("StoreScenario error = %v, want 'type cannot be overridden'", err)
	}
}

func TestScenarioSaveWarnsForUnknownParameter(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	server.runner.StoreScript(httpScriptWithUserParam("script-1", "Checkout"))

	body, err := json.Marshal(CreateScenarioRequest{
		Name:     "Warn unknown parameter",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{
				Name:     "Buyers",
				ScriptID: "script-1",
				VUsers:   1,
				ParameterOverrides: map[string]dsl.ParameterPatch{
					"gone": {Selection: patchStrPtr("random")},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scenarios", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/scenarios status = %d, want 201, body=%s", resp.Code, resp.Body.String())
	}
	var decoded struct {
		InputWarnings []EffectiveInputsIssue `json:"input_warnings"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("Unmarshal response: %v", err)
	}
	if len(decoded.InputWarnings) != 1 || decoded.InputWarnings[0].Code != "unknown_parameter" {
		t.Fatalf("input_warnings = %#v, want 1 warning with code=unknown_parameter", decoded.InputWarnings)
	}
}

func TestGetScenarioWarnsAfterScriptParameterRemoved(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	server.runner.StoreScript(httpScriptWithUserParam("script-1", "Checkout"))

	created, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Stale warning on GET",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{
				Name:     "Buyers",
				ScriptID: "script-1",
				VUsers:   1,
				ParameterOverrides: map[string]dsl.ParameterPatch{
					"user": {Selection: patchStrPtr("random")},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	// Remove the parameter from the underlying script after the scenario is saved.
	server.runner.StoreScript(httpScript("script-1", "Checkout"))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/scenarios/"+created.ID, nil)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/scenarios/%s status = %d, want 200, body=%s", created.ID, resp.Code, resp.Body.String())
	}
	var decoded struct {
		InputWarnings []EffectiveInputsIssue `json:"input_warnings"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("Unmarshal response: %v", err)
	}
	if len(decoded.InputWarnings) != 1 || decoded.InputWarnings[0].Code != "unknown_parameter" {
		t.Fatalf("GET input_warnings = %#v, want 1 warning with code=unknown_parameter", decoded.InputWarnings)
	}
}
