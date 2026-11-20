package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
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

func TestGetScenarioReportsStaleErrorOverrideInInputWarnings(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	initialScript := httpScriptWithUserParam("script-stale-err", "Checkout")
	initialScript.Parameters = append(initialScript.Parameters, dsl.Parameter{
		Name:      "legacy",
		Type:      "list",
		Values:    []string{"v1"},
		Selection: "sequential",
	})
	server.runner.StoreScript(initialScript)

	created, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Stale error + warning on GET",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: initialScript.ID,
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user":   {Selection: patchStrPtr("random")},
				"legacy": {Selection: patchStrPtr("random")},
			},
		}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	// Mutate script: remove "legacy" (warning) and change "user" to uuid (selection becomes invalid error).
	mutated := httpScript("script-stale-err", "Checkout")
	mutated.Parameters = []dsl.Parameter{{Name: "user", Type: "uuid"}}
	server.runner.StoreScript(mutated)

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
	var sawError, sawWarning bool
	for _, iss := range decoded.InputWarnings {
		if iss.Severity == effectiveInputsSeverityError && iss.Parameter == "user" {
			sawError = true
		}
		if iss.Severity == effectiveInputsSeverityWarning && iss.Code == dsl.ParameterPatchUnknownParameter && iss.Parameter == "legacy" {
			sawWarning = true
		}
	}
	if !sawError || !sawWarning {
		t.Fatalf("GET input_warnings = %#v, want both user error and legacy unknown_parameter warning", decoded.InputWarnings)
	}
}

func TestStoreScenarioRejectsBindingReplacingFileSource(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{
		ID:        "pool-payload",
		Name:      "Payload",
		Columns:   []string{"id"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-file-source",
		Name:     "Upload",
		Protocol: "http",
		Version:  "1.0.0",
		DataSources: []dsl.DataSource{{
			Name:       "payload",
			Type:       "file",
			InlineData: "x",
		}},
		Actions: []dsl.Action{{Name: "Post", Type: "POST", Target: "/upload", Body: "{{file.payload}}"}},
	})

	_, err = server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Reject file replace",
		Duration: "1m",
		DataPools: []storage.ScenarioDataPoolBinding{{
			PoolID:            "pool-payload",
			Alias:             "payload",
			AccessMode:        "read_only",
			SelectionStrategy: "sequential",
		}},
		Groups: []CreateGroupEntry{{Name: "Uploaders", ScriptID: "script-file-source", VUsers: 1}},
	})
	if err == nil || !strings.Contains(err.Error(), `cannot replace script data source "payload"`) {
		t.Fatalf("StoreScenario err = %v, want file source replacement error", err)
	}
}

func TestStoreScenarioRejectsReplacementMissingParameterColumn(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{
		ID:        "pool-users",
		Name:      "Users",
		Columns:   []string{"id"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{
		ID:        "row-1",
		PoolID:    "pool-users",
		Data:      map[string]string{"id": "1"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPoolRow: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-users-email",
		Name:     "Users Email",
		Protocol: "http",
		Version:  "1.0.0",
		DataSources: []dsl.DataSource{{
			Name:           "users",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "email\nx@example.test\n",
		}},
		Parameters: []dsl.Parameter{{
			Name:       "user_email",
			Type:       "file",
			DataSource: "users",
			Column:     "email",
			Selection:  "sequential",
		}},
		Actions: []dsl.Action{{Name: "Open", Type: "GET", Target: "/?e={{param.user_email}}"}},
	})

	_, err = server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Missing column save",
		Duration: "1m",
		DataPools: []storage.ScenarioDataPoolBinding{{
			PoolID:            "pool-users",
			Alias:             "users",
			AccessMode:        "read_only",
			SelectionStrategy: "sequential",
		}},
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-users-email", VUsers: 1}},
	})
	if err == nil || !strings.Contains(err.Error(), `has no column "email"`) {
		t.Fatalf("StoreScenario err = %v, want missing column \"email\" error", err)
	}
}

func TestStoreScenarioAcceptsReplacementWhenHintIsStale(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{
		ID:        "pool-users",
		Name:      "Users",
		Columns:   []string{"id"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{
		ID:        "row-1",
		PoolID:    "pool-users",
		Data:      map[string]string{"id": "1", "email": "a@example.test"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPoolRow: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-users-email",
		Name:     "Users Email",
		Protocol: "http",
		Version:  "1.0.0",
		DataSources: []dsl.DataSource{{
			Name:           "users",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "email\nx@example.test\n",
		}},
		Parameters: []dsl.Parameter{{
			Name:       "user_email",
			Type:       "file",
			DataSource: "users",
			Column:     "email",
			Selection:  "sequential",
		}},
		Actions: []dsl.Action{{Name: "Open", Type: "GET", Target: "/?e={{param.user_email}}"}},
	})

	if _, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Stale hint save",
		Duration: "1m",
		DataPools: []storage.ScenarioDataPoolBinding{{
			PoolID:            "pool-users",
			Alias:             "users",
			AccessMode:        "read_only",
			SelectionStrategy: "sequential",
		}},
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-users-email", VUsers: 1}},
	}); err != nil {
		t.Fatalf("StoreScenario unexpected error: %v", err)
	}
}

func TestMaskStoredScenarioMasksSensitiveParameterOverrides(t *testing.T) {
	scenario := &StoredScenario{
		ID:       "scn-mask",
		Name:     "Masked overrides",
		Duration: "1m",
		Scripts: []ScenarioScriptRef{{
			ScriptID: "script-1",
			Name:     "Buyers",
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"api_token": {
					Selection: patchStrPtr("random"),
					Values:    &[]string{"raw-token-1", "{{secret.api_key}}"},
				},
				"custom_header": {
					Values: &[]string{"Bearer supersecret", "plain-ok"},
					Format: patchStrPtr("Bearer inline-secret"),
				},
				"user": {
					Values: &[]string{"alice"},
				},
			},
		}},
	}

	masked := maskStoredScenario(scenario)
	if masked == nil || len(masked.Scripts) != 1 {
		t.Fatalf("masked scenario invalid: %+v", masked)
	}
	ov := masked.Scripts[0].ParameterOverrides
	if ov["api_token"].Selection == nil || *ov["api_token"].Selection != "random" {
		t.Fatalf("safe sibling field Selection was altered: %+v", ov["api_token"])
	}
	if vals := *ov["api_token"].Values; vals[0] != scrub.Redacted || vals[1] != "{{secret.api_key}}" {
		t.Fatalf("api_token Values = %v, want [%s {{secret.api_key}}]", vals, scrub.Redacted)
	}
	if vals := *ov["custom_header"].Values; vals[0] != scrub.Redacted || vals[1] != "plain-ok" {
		t.Fatalf("custom_header Values = %v, want [%s plain-ok]", vals, scrub.Redacted)
	}
	// Only values are masked: a non-value field says how values are made,
	// and the save path never refuses one, so a masked read of it could
	// not be saved again.
	if ov["custom_header"].Format == nil || *ov["custom_header"].Format != "Bearer inline-secret" {
		t.Fatalf("custom_header Format = %v, want it kept as authored", ov["custom_header"].Format)
	}
	if vals := *ov["user"].Values; vals[0] != "alice" {
		t.Fatalf("non-sensitive user Values = %v, want [alice]", vals)
	}
	// Original stored scenario must not be mutated.
	if (*scenario.Scripts[0].ParameterOverrides["api_token"].Values)[0] != "raw-token-1" {
		t.Fatalf("maskStoredScenario mutated input in place")
	}
}
