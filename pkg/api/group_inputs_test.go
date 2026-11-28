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
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

func httpScriptWithUserParam(id, name string) *dsl.Script {
	script := httpScript(id, name)
	script.Parameters = []dsl.Parameter{
		{
			Name:      "user",
			Type:      "list",
			Values:    []string{"a", "b"},
			Selection: "sequential",
			Update:    "each_iteration",
		},
	}
	return script
}

func TestCreateTestAppliesScenarioThenRunParameterOverrides(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.StoreScript(httpScriptWithUserParam("script-1", "Checkout"))

	scenario, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "Smoke",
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

	test, err := runner.CreateTest(CreateTestRequest{
		Name:       "Run with overrides",
		Duration:   "1m",
		ScenarioID: scenario.ID,
		Groups: []CreateGroupEntry{
			{
				Name:     "Buyers",
				ScriptID: "script-1",
				VUsers:   1,
				ParameterOverrides: map[string]dsl.ParameterPatch{
					"user": {Update: patchStrPtr("once")},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	if len(test.Groups) != 1 || test.Groups[0].script == nil || len(test.Groups[0].script.Parameters) != 1 {
		t.Fatalf("unexpected compiled groups: %#v", test.Groups)
	}
	param := test.Groups[0].script.Parameters[0]
	if param.Selection != "random" || param.Update != "once" {
		t.Fatalf("compiled parameter = %+v, want selection=random update=once", param)
	}
	wantSources := map[string]string{"selection": "scenario", "update": "run"}
	if got := test.Groups[0].ParameterOverrideSources["user"]; !reflect.DeepEqual(got, wantSources) {
		t.Fatalf("ParameterOverrideSources[user] = %#v, want %#v", got, wantSources)
	}

	stored, ok := runner.GetScript("script-1")
	if !ok || stored == nil || stored.Script == nil || len(stored.Script.Parameters) != 1 {
		t.Fatalf("missing stored script")
	}
	if stored.Script.Parameters[0].Selection != "sequential" || stored.Script.Parameters[0].Update != "each_iteration" {
		t.Fatalf("library script mutated in place: %+v", stored.Script.Parameters[0])
	}
}

func TestCreateTestRejectsOverrideForMissingParameter(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.StoreScript(httpScriptWithUserParam("script-1", "Checkout"))

	scenario, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "Stale override scenario",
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
		t.Fatalf("StoreScenario: %v", err)
	}

	_, err = runner.CreateTest(CreateTestRequest{
		Name:       "Should fail",
		Duration:   "1m",
		ScenarioID: scenario.ID,
	})
	if err == nil || !strings.Contains(err.Error(), "names a parameter the script no longer has") {
		t.Fatalf("CreateTest error = %v, want missing parameter message", err)
	}
}

func TestCreateTestRejectsCredentialShapedOverride(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	script := httpScript("script-cred", "Auth")
	script.Parameters = []dsl.Parameter{
		{
			Name:      "api_token",
			Type:      "list",
			Values:    []string{"safe-default"},
			Selection: "sequential",
			Update:    "once",
		},
	}
	runner.StoreScript(script)

	_, err := runner.CreateTest(CreateTestRequest{
		Name:     "Cred override",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{
				Name:     "Buyers",
				ScriptID: "script-cred",
				VUsers:   1,
				ParameterOverrides: map[string]dsl.ParameterPatch{
					"api_token": {Values: &[]string{"x"}},
				},
			},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "credential-shaped") || !strings.Contains(err.Error(), "not parameter overrides") {
		t.Fatalf("CreateTest error = %v, want credential-shaped + not parameter overrides", err)
	}
}

func TestPlanEntryParameterOverridesAddressGroupsByEffectiveName(t *testing.T) {
	t.Run("scenario groups read back as script names", func(t *testing.T) {
		runner := NewTestRunner(1, NewHub(), nil)
		runner.StoreScript(httpScriptWithUserParam("script-checkout", "Checkout"))
		runner.StoreScript(httpScriptWithUserParam("script-search", "Search"))

		scenario, err := runner.StoreScenario(CreateScenarioRequest{
			Name:     "Two unnamed groups",
			Duration: "1m",
			Groups: []CreateGroupEntry{
				{ScriptID: "script-checkout", VUsers: 1},
				{ScriptID: "script-search", VUsers: 1},
			},
		})
		if err != nil {
			t.Fatalf("StoreScenario: %v", err)
		}
		if len(scenario.Scripts) != 2 || scenario.Scripts[0].Name != "Checkout" || scenario.Scripts[1].Name != "Search" {
			t.Fatalf("unexpected scenario script names: %#v", scenario.Scripts)
		}

		req := CreateTestRequest{
			Name:       "Plan run",
			Duration:   "1m",
			ScenarioID: scenario.ID,
			planEntryParameterOverrides: map[string]map[string]dsl.ParameterPatch{
				"  checkout ": {
					"user": {Selection: patchStrPtr("random")},
				},
			},
		}
		test, err := runner.CreateTest(req)
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		if got := test.Groups[0].script.Parameters[0].Selection; got != "random" {
			t.Fatalf("group[0] selection = %q, want random", got)
		}
		if got := test.Groups[0].ParameterOverrideSources["user"]["selection"]; got != "plan_entry" {
			t.Fatalf("group[0] source = %q, want plan_entry", got)
		}
		if got := test.Groups[1].script.Parameters[0].Selection; got != "sequential" {
			t.Fatalf("group[1] selection = %q, want sequential", got)
		}

		badReq := CreateTestRequest{
			Name:       "Plan run bad group",
			Duration:   "1m",
			ScenarioID: scenario.ID,
			planEntryParameterOverrides: map[string]map[string]dsl.ParameterPatch{
				"Nope": {
					"user": {Selection: patchStrPtr("random")},
				},
			},
		}
		if _, err := runner.CreateTest(badReq); err == nil || !strings.Contains(err.Error(), `names group "Nope"`) {
			t.Fatalf("CreateTest error = %v, want names group \"Nope\"", err)
		}
	})

	t.Run("direct CreateTest blank-named groups use (#1) suffix", func(t *testing.T) {
		runner := NewTestRunner(1, NewHub(), nil)
		runner.StoreScript(httpScriptWithUserParam("script-checkout", "Checkout"))
		runner.StoreScript(httpScriptWithUserParam("script-search", "Search"))

		test, err := runner.CreateTest(CreateTestRequest{
			Name:     "Direct blank groups",
			Duration: "1m",
			Groups: []CreateGroupEntry{
				{ScriptID: "script-checkout", VUsers: 1},
				{ScriptID: "script-search", VUsers: 1},
			},
			planEntryParameterOverrides: map[string]map[string]dsl.ParameterPatch{
				"checkout (#1)": {
					"user": {Selection: patchStrPtr("random")},
				},
			},
		})
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		if got := test.Groups[0].script.Parameters[0].Selection; got != "random" {
			t.Fatalf("group[0] selection = %q, want random", got)
		}
		if got := test.Groups[0].ParameterOverrideSources["user"]["selection"]; got != "plan_entry" {
			t.Fatalf("group[0] source = %q, want plan_entry", got)
		}
	})
}

func TestRevisedCopyKeepsParameterOverridesAndPreStartEdits(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.StoreScript(httpScriptWithUserParam("script-1", "Checkout"))

	scenario, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "Revision scenario",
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

	sourceTest, err := runner.CreateTest(CreateTestRequest{
		Name:       "Original queued run",
		Duration:   "1m",
		ScenarioID: scenario.ID,
	})
	if err != nil {
		t.Fatalf("CreateTest original: %v", err)
	}

	view, err := runner.GetTestGroupParametersView(sourceTest.ID, "Buyers")
	if err != nil {
		t.Fatalf("GetTestGroupParametersView: %v", err)
	}
	editedParams := cloneScriptParameters(view.Parameters)
	editedParams[0].Update = "once"
	if _, err := runner.UpdateTestGroupParameters(sourceTest.ID, "Buyers", view.Revision, editedParams); err != nil {
		t.Fatalf("UpdateTestGroupParameters: %v", err)
	}
	sourceTest, _ = runner.GetTest(sourceTest.ID)

	revised, err := runner.CreateTest(CreateTestRequest{
		Name:                 "Revised queued run",
		Duration:             "1m",
		RevisionSourceTestID: sourceTest.ID,
		Groups: []CreateGroupEntry{
			{
				Name:                     "Buyers",
				ScriptID:                 "script-1",
				VUsers:                   1,
				RevisionSourceGroupIndex: patchIntPtr(0),
				RuntimeSettings: &RuntimeSettingsOverride{
					ThinkTime: &dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 250},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTest revised: %v", err)
	}

	revisedParam := revised.Groups[0].script.Parameters[0]
	if revisedParam.Selection != "random" || revisedParam.Update != "once" {
		t.Fatalf("revised parameter = %+v, want selection=random update=once", revisedParam)
	}
	if !reflect.DeepEqual(revised.Groups[0].ParameterOverrides, sourceTest.Groups[0].ParameterOverrides) {
		t.Fatalf("revised ParameterOverrides = %#v, want %#v", revised.Groups[0].ParameterOverrides, sourceTest.Groups[0].ParameterOverrides)
	}
	if !reflect.DeepEqual(revised.Groups[0].ParameterOverrideSources, sourceTest.Groups[0].ParameterOverrideSources) {
		t.Fatalf("revised ParameterOverrideSources = %#v, want %#v", revised.Groups[0].ParameterOverrideSources, sourceTest.Groups[0].ParameterOverrideSources)
	}
}

func TestReplaceBoundScriptDataSources(t *testing.T) {
	tests := []struct {
		name         string
		sources      []dsl.DataSource
		bindings     []storage.ScenarioDataPoolBinding
		shared       []dsl.DataSource
		params       []dsl.Parameter
		wantKept     []string
		wantReplaced []string
		wantReplErr  string
		wantColErr   string
	}{
		{
			name:         "case-insensitive read-only binding replaces script csv",
			sources:      []dsl.DataSource{{Name: "Users", Type: "csv", FirstRowHeader: true, InlineData: "id,email\n9,z@example.test\n"}},
			bindings:     []storage.ScenarioDataPoolBinding{{PoolID: "p1", Alias: "users", AccessMode: "read_only"}},
			shared:       []dsl.DataSource{{Name: "users", Type: "csv", FirstRowHeader: true, Columns: []string{"id", "email"}}},
			wantReplaced: []string{"Users"},
		},
		{
			name:        "binding cannot replace file data source",
			sources:     []dsl.DataSource{{Name: "payload", Type: "file", InlineData: "abc"}},
			bindings:    []storage.ScenarioDataPoolBinding{{PoolID: "p1", Alias: "payload", AccessMode: "read_only"}},
			wantReplErr: `cannot replace script data source "payload"`,
		},
		{
			name:         "missing parameter column rejected",
			sources:      []dsl.DataSource{{Name: "users", Type: "csv"}},
			bindings:     []storage.ScenarioDataPoolBinding{{PoolID: "p1", Alias: "users", AccessMode: "read_only"}},
			shared:       []dsl.DataSource{{Name: "users", Type: "csv", Columns: []string{"id"}}},
			params:       []dsl.Parameter{{Name: "user_email", Type: "file", DataSource: "users", Column: "email"}},
			wantReplaced: []string{"users"},
			wantColErr:   `has no column "email"`,
		},
		{
			name:         "live binding rejects file parameter",
			sources:      []dsl.DataSource{{Name: "users", Type: "csv"}},
			bindings:     []storage.ScenarioDataPoolBinding{{PoolID: "p1", Alias: "users", AccessMode: "live"}},
			params:       []dsl.Parameter{{Name: "user_email", Type: "file", DataSource: "users", Column: "email"}},
			wantReplaced: []string{"users"},
			wantColErr:   `is a live table`,
		},
		{
			name:         "live binding allowed with template data reads only",
			sources:      []dsl.DataSource{{Name: "users", Type: "csv"}},
			bindings:     []storage.ScenarioDataPoolBinding{{PoolID: "p1", Alias: "users", AccessMode: "live"}},
			wantReplaced: []string{"users"},
		},
		{
			name:     "unmatched binding keeps script sources",
			sources:  []dsl.DataSource{{Name: "other", Type: "csv", Columns: []string{"id"}}},
			bindings: []storage.ScenarioDataPoolBinding{{PoolID: "p1", Alias: "users", AccessMode: "read_only"}},
			shared:   []dsl.DataSource{{Name: "users", Type: "csv", Columns: []string{"id"}}},
			wantKept: []string{"other"},
		},
		{
			name:         "shared source without explicit binding slice still replaces script source",
			sources:      []dsl.DataSource{{Name: "Users", Type: "csv"}},
			shared:       []dsl.DataSource{{Name: "users", Type: "csv", Columns: []string{"id"}}},
			wantReplaced: []string{"Users"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kept, replaced, err := replaceBoundScriptDataSources(tc.sources, tc.bindings, tc.shared)
			if tc.wantReplErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantReplErr) {
					t.Fatalf("replaceBoundScriptDataSources err = %v, want %q", err, tc.wantReplErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("replaceBoundScriptDataSources unexpected err = %v", err)
			}
			gotKept := make([]string, len(kept))
			for i, src := range kept {
				gotKept[i] = src.Name
			}
			if !reflect.DeepEqual(gotKept, tc.wantKept) && !(len(gotKept) == 0 && len(tc.wantKept) == 0) {
				t.Fatalf("kept = %#v, want %#v", gotKept, tc.wantKept)
			}
			if len(kept) > 0 && len(tc.sources) > 0 && &kept[0] == &tc.sources[0] {
				t.Fatal("kept slices must be cloned and not alias input sources")
			}
			if !reflect.DeepEqual(replaced, tc.wantReplaced) {
				t.Fatalf("replaced = %#v, want %#v", replaced, tc.wantReplaced)
			}

			colErr := validateBoundParameterColumns(tc.params, tc.bindings, tc.shared)
			if tc.wantColErr != "" {
				if colErr == nil || !strings.Contains(colErr.Error(), tc.wantColErr) {
					t.Fatalf("validateBoundParameterColumns err = %v, want %q", colErr, tc.wantColErr)
				}
				return
			}
			if colErr != nil {
				t.Fatalf("validateBoundParameterColumns unexpected err = %v", colErr)
			}
		})
	}
}

func TestCreateTestBindingReplacesScriptDataSource(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{
		ID:        "pool-users",
		Name:      "Users",
		Columns:   []string{"id", "email"},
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
		ID:       "script-replace-users",
		Name:     "Users Flow",
		Protocol: "http",
		Version:  "1.0.0",
		DataSources: []dsl.DataSource{{
			Name:           "Users",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "id,email\n9,z@example.test\n",
		}},
		Actions: []dsl.Action{{Name: "Open", Type: "GET", Target: "/u/{{data.users.id}}"}},
	})

	test, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Binding replace test",
		Duration: "1m",
		DataPools: []storage.ScenarioDataPoolBinding{{
			PoolID:            "pool-users",
			Alias:             "users",
			AccessMode:        "read_only",
			SelectionStrategy: "sequential",
		}},
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-replace-users", VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	group := test.Groups[0]
	if len(group.script.DataSources) != 1 || group.script.DataSources[0].Name != "users" || !strings.Contains(group.script.DataSources[0].InlineData, "a@example.test") {
		t.Fatalf("group.script.DataSources = %#v, want single pool-backed source 'users' with a@example.test", group.script.DataSources)
	}
	if !reflect.DeepEqual(group.ReplacedScriptSources, []string{"Users"}) {
		t.Fatalf("group.ReplacedScriptSources = %#v, want [Users]", group.ReplacedScriptSources)
	}
	if group.baseScript == nil || len(group.baseScript.DataSources) != 1 || group.baseScript.DataSources[0].Name != "Users" {
		t.Fatalf("group.baseScript.DataSources = %#v, want original script source 'Users'", group.baseScript)
	}
}

func TestIntroducedValidationIssuesIgnoresIndexShift(t *testing.T) {
	before := []string{`data_sources[2] "x": bad`}
	after := []string{`data_sources[1] "x": bad`, `parameters[0] "u": new`}
	got := introducedValidationIssues(before, after)
	want := []string{`parameters[0] "u": new`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("introducedValidationIssues() = %#v, want %#v", got, want)
	}
}

func TestCreateTestValidatesOverriddenParameterWithoutRuntimeSettings(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	script := httpScript("script-file-param", "Checkout")
	script.DataSources = []dsl.DataSource{{
		Name:           "users",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "c\n1\n",
	}}
	script.Parameters = []dsl.Parameter{{
		Name:       "user",
		Type:       "file",
		DataSource: "users",
		Column:     "c",
		Selection:  "sequential",
	}}
	runner.StoreScript(script)

	scenario, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "Clean scenario for run-layer override",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: script.ID,
			VUsers:   1,
		}},
	})
	if err != nil {
		t.Fatalf("StoreScenario returned unexpected error: %v", err)
	}

	// Test scenario-backed run override on CreateTest without RuntimeSettings.
	_, err = runner.CreateTest(CreateTestRequest{
		Name:       "Scenario invalid param override",
		ScenarioID: scenario.ID,
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: script.ID,
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {DataSource: patchStrPtr("nowhere"), Column: patchStrPtr("c")},
			},
		}},
	})
	if err == nil || !strings.Contains(err.Error(), `data_source "nowhere" does not exist`) {
		t.Fatalf("scenario-backed CreateTest err = %v, want data_source \"nowhere\" does not exist", err)
	}

	// Test direct run override on CreateTest without RuntimeSettings.
	_, err = runner.CreateTest(CreateTestRequest{
		Name:     "Direct invalid param override",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: script.ID,
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {DataSource: patchStrPtr("nowhere"), Column: patchStrPtr("c")},
			},
		}},
	})
	if err == nil || !strings.Contains(err.Error(), `data_source "nowhere" does not exist`) {
		t.Fatalf("CreateTest err = %v, want data_source \"nowhere\" does not exist", err)
	}
}

func TestCreateTestWithBindingsKeepsPreExistingScriptIssues(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{
		ID:        "pool-legacy",
		Name:      "Legacy Users",
		Columns:   []string{"email"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{
		ID:        "row-1",
		PoolID:    "pool-legacy",
		Data:      map[string]string{"email": "one@example.test"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPoolRow: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	// Parameter intentionally omits Type to carry a pre-existing script issue.
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-legacy-issue",
		Name:     "Legacy",
		Protocol: "http",
		Version:  "1.0.0",
		Parameters: []dsl.Parameter{{
			Name:       "email",
			DataSource: "users",
			Column:     "email",
		}},
		Actions: []dsl.Action{{Name: "Open", Type: "GET", Target: "/"}},
	})

	if _, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Legacy script with binding",
		Duration: "1m",
		DataPools: []storage.ScenarioDataPoolBinding{{
			PoolID:            "pool-legacy",
			Alias:             "users",
			AccessMode:        "read_only",
			SelectionStrategy: "sequential",
		}},
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-legacy-issue", VUsers: 1}},
	}); err != nil {
		t.Fatalf("CreateTest failed on pre-existing script issue with binding: %v", err)
	}
}

func TestCreateTestProtectsImportProvenAndBearerCredentialParameters(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	script := httpScript("script-protected-creds", "Protected Creds")
	script.Metadata = &dsl.ScriptMetadata{
		Import: &dsl.ImportMetadata{
			Preserved: map[string]any{
				dsl.ImportPreservedCredentialParameterNamesKey: []string{"customer_label"},
			},
		},
	}
	script.Parameters = []dsl.Parameter{
		{
			Name:      "customer_label",
			Type:      "list",
			Values:    []string{"cust-abc-123"},
			Selection: "sequential",
			Update:    "once",
		},
		{
			Name:      "legacy_hdr",
			Type:      "list",
			Values:    []string{"Bearer supersecret123"},
			Selection: "sequential",
			Update:    "once",
		},
	}
	runner.StoreScript(script)

	// Safe sibling field overrides must still succeed on protected parameters.
	if _, err := runner.CreateTest(CreateTestRequest{
		Name:     "Safe sibling override",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: script.ID,
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"customer_label": {Selection: patchStrPtr("random")},
				"legacy_hdr":     {Selection: patchStrPtr("random")},
			},
		}},
	}); err != nil {
		t.Fatalf("CreateTest with safe sibling overrides failed: %v", err)
	}

	scen, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "Safe scenario sibling override",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: script.ID,
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"customer_label": {Selection: patchStrPtr("random")},
				"legacy_hdr":     {Selection: patchStrPtr("random")},
			},
		}},
	})
	if err != nil {
		t.Fatalf("StoreScenario with safe sibling overrides failed: %v", err)
	}

	for _, tc := range []struct {
		name  string
		param string
	}{
		{name: "import-proven neutral parameter", param: "customer_label"},
		{name: "legacy bearer neutral parameter", param: "legacy_hdr"},
	} {
		t.Run(tc.name+"/scenario_and_plan_entry", func(t *testing.T) {
			if _, err := runner.StoreScenario(CreateScenarioRequest{
				Name:     "Rejected scenario override " + tc.param,
				Duration: "1m",
				Groups: []CreateGroupEntry{{
					Name:     "Buyers",
					ScriptID: script.ID,
					VUsers:   1,
					ParameterOverrides: map[string]dsl.ParameterPatch{
						tc.param: {Values: &[]string{"neutral-replacement"}},
					},
				}},
			}); err == nil {
				t.Fatalf("expected StoreScenario to reject value override on credential parameter %q", tc.param)
			}
			if err := runner.planEntryParameterOverrideError(storage.ExecutionPlanEntry{
				ScenarioID: scen.ID,
				ParameterOverrides: map[string]map[string]dsl.ParameterPatch{
					"Buyers": {
						tc.param: {Values: &[]string{"neutral-replacement"}},
					},
				},
			}); err == nil {
				t.Fatalf("expected planEntryParameterOverrideError to reject value override on credential parameter %q", tc.param)
			}
		})
		t.Run(tc.name, func(t *testing.T) {
			if _, err := runner.CreateTest(CreateTestRequest{
				Name:     "Blocked value override " + tc.param,
				Duration: "1m",
				Groups: []CreateGroupEntry{{
					Name:     "Buyers",
					ScriptID: script.ID,
					VUsers:   1,
					ParameterOverrides: map[string]dsl.ParameterPatch{
						tc.param: {Values: &[]string{"neutral-replacement"}},
					},
				}},
			}); err == nil || !strings.Contains(err.Error(), "protected by credential redaction") {
				t.Fatalf("CreateTest(%s values override) = %v, want credential redaction protection error", tc.param, err)
			}

			resp, err := runner.EvaluateEffectiveInputs(EffectiveInputsRequest{
				Groups: []EffectiveInputsGroupRequest{{
					Name:     "Buyers",
					ScriptID: script.ID,
					ParameterOverrides: map[string]dsl.ParameterPatch{
						tc.param: {Values: &[]string{"neutral-replacement"}},
					},
				}},
			}, nil)
			if err != nil {
				t.Fatalf("EvaluateEffectiveInputs(%s): %v", tc.param, err)
			}
			var found bool
			for _, iss := range resp.Issues {
				if iss.Code == effectiveInputsIssueCred && iss.Parameter == tc.param && iss.Field == "values" && iss.Severity == effectiveInputsSeverityError {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected credential_shaped error with field=values for %s, got %+v", tc.param, resp.Issues)
			}
		})
	}
}

func TestCreateTestAppliesThreeParameterOverrideLayers(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	script := &dsl.Script{
		ID:       "script-3layer",
		Name:     "ThreeLayer",
		Version:  "1",
		Protocol: "http",
		Parameters: []dsl.Parameter{{
			Name:      "user",
			Type:      "list",
			Values:    []string{"script-a", "script-b"},
			Selection: "sequential",
			Update:    "each_iteration",
		}},
		Actions: []dsl.Action{{Name: "Get", Type: "GET", Target: "https://example.test/?u={{param.user}}"}},
	}
	runner.StoreScript(script)

	scenario, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "Three layer scenario",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: script.ID,
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {
					Values:    &[]string{"scn-1", "scn-2"},
					Selection: patchStrPtr("unique"),
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	test, err := runner.CreateTest(CreateTestRequest{
		Name:       "Three layer run",
		Duration:   "1m",
		ScenarioID: scenario.ID,
		planEntryParameterOverrides: map[string]map[string]dsl.ParameterPatch{
			"Buyers": {
				"user": {Selection: patchStrPtr("random")},
			},
		},
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: script.ID,
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {Update: patchStrPtr("once")},
			},
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if len(test.Groups) != 1 || test.Groups[0].script == nil {
		t.Fatalf("unexpected groups: %+v", test.Groups)
	}
	p := test.Groups[0].script.Parameters[0]
	if !reflect.DeepEqual(p.Values, []string{"scn-1", "scn-2"}) || p.Selection != "random" || p.Update != "once" {
		t.Fatalf("effective param = %+v, want values=[scn-1 scn-2] selection=random update=once", p)
	}
	wantSources := map[string]string{
		"values":    parameterPatchLayerScenario,
		"selection": parameterPatchLayerPlanEntry,
		"update":    parameterPatchLayerRun,
	}
	if !reflect.DeepEqual(test.Groups[0].ParameterOverrideSources["user"], wantSources) {
		t.Fatalf("ParameterOverrideSources = %+v, want %+v", test.Groups[0].ParameterOverrideSources["user"], wantSources)
	}
}

func TestCreateTestRevisionWithRequestOverridesAndLiveBindingSurvivesRecompile(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{
		ID:        "pool-live",
		ProjectID: storage.DefaultProjectID,
		Name:      "Live Pool",
		Schema:    map[string]string{"id": "string"},
		Columns:   []string{"id"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}

	script := &dsl.Script{
		ID:        "script-rev-live",
		ProjectID: storage.DefaultProjectID,
		Name:      "LiveRev",
		Version:   "1",
		Protocol:  "http",
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
		Parameters: []dsl.Parameter{{
			Name:      "user",
			Type:      "list",
			Values:    []string{"a", "b"},
			Selection: "sequential",
			Update:    "each_iteration",
		}},
		DataSources: []dsl.DataSource{{
			Name:           "queue",
			Type:           "csv",
			InlineData:     "id\n1\n",
			FirstRowHeader: true,
		}},
		Actions: []dsl.Action{{
			Name:   "Step",
			Type:   "GET",
			Target: "https://example.test/{{data.queue.id}}?u={{param.user}}",
		}},
	}
	server.runner.StoreScript(script)

	paddedGroup := "  Buyers  "
	sourceTest, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Source live queued test",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     paddedGroup,
			ScriptID: script.ID,
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {Selection: patchStrPtr("random")},
			},
		}},
		DataPools: []storage.ScenarioDataPoolBinding{{
			Alias:             "queue",
			PoolID:            "pool-live",
			AccessMode:        "live",
			SelectionStrategy: "pop",
			LiveOptions:       &storage.LiveTableOptions{Columns: []string{"id"}},
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest source: %v", err)
	}
	if len(sourceTest.Groups) != 1 || sourceTest.Groups[0].Name != paddedGroup {
		t.Fatalf("sourceTest Group Name = %q, want %q", sourceTest.Groups[0].Name, paddedGroup)
	}
	if !reflect.DeepEqual(sourceTest.Groups[0].ReplacedScriptSources, []string{"queue"}) {
		t.Fatalf("ReplacedScriptSources = %v, want [queue]", sourceTest.Groups[0].ReplacedScriptSources)
	}

	rtView, err := server.runner.GetTestGroupRuntimeSettingsView(sourceTest.ID, paddedGroup)
	if err != nil {
		t.Fatalf("GetTestGroupRuntimeSettingsView: %v", err)
	}
	if _, err := server.runner.UpdateTestGroupRuntimeSettings(sourceTest.ID, paddedGroup, rtView.Revision, &RuntimeSettingsOverride{
		ThinkTime: &dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 250},
	}, []string{"think_time"}); err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
	}

	afterRT, _ := server.runner.GetTest(sourceTest.ID)
	if afterRT.Groups[0].Name != paddedGroup {
		t.Fatalf("after runtime recompile Name = %q, want %q", afterRT.Groups[0].Name, paddedGroup)
	}
	if !reflect.DeepEqual(afterRT.Groups[0].ReplacedScriptSources, []string{"queue"}) {
		t.Fatalf("after runtime recompile ReplacedScriptSources = %v, want [queue]", afterRT.Groups[0].ReplacedScriptSources)
	}
	effAfterRT, err := server.runner.GetTestEffectiveInputs(sourceTest.ID, store)
	if err != nil {
		t.Fatalf("GetTestEffectiveInputs after runtime recompile: %v", err)
	}
	if len(effAfterRT.Groups[0].Data) != 1 || effAfterRT.Groups[0].Data[0].Source != "live_table" || !effAfterRT.Groups[0].Data[0].ReplacesScriptSource {
		t.Fatalf("live binding data need did not survive recompile: %+v", effAfterRT.Groups[0].Data)
	}

	// Revision copy that supplies NEW request overrides keeps inherited selection and adds new update override.
	revised, err := server.runner.CreateTest(CreateTestRequest{
		Name:                 "Revised with extra request overrides",
		Duration:             "1m",
		RevisionSourceTestID: sourceTest.ID,
		Groups: []CreateGroupEntry{{
			Name:                     paddedGroup,
			ScriptID:                 script.ID,
			VUsers:                   1,
			RevisionSourceGroupIndex: patchIntPtr(0),
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {Update: patchStrPtr("once")},
			},
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest revised with extra overrides: %v", err)
	}
	p := revised.Groups[0].script.Parameters[0]
	if p.Selection != "random" || p.Update != "once" {
		t.Fatalf("revised parameter = %+v, want selection=random update=once", p)
	}
	if revised.Groups[0].ParameterOverrideSources["user"]["selection"] != parameterPatchLayerRun || revised.Groups[0].ParameterOverrideSources["user"]["update"] != parameterPatchLayerRun {
		t.Fatalf("revised sources = %+v, want selection=run update=run", revised.Groups[0].ParameterOverrideSources["user"])
	}
}

func TestSaveScenarioAndExecutionPlanRejectCredentialShapedOverrides(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	script := &dsl.Script{
		ID:        "script-cred-save",
		ProjectID: storage.DefaultProjectID,
		Name:      "CredSave",
		Version:   "1",
		Protocol:  "http",
		Parameters: []dsl.Parameter{{
			Name:   "api_token",
			Type:   "list",
			Values: []string{"initial-secret-token-value"},
		}},
		Actions: []dsl.Action{{Name: "Get", Type: "GET", Target: "https://example.test/?t={{param.api_token}}"}},
	}
	server.runner.StoreScript(script)

	if _, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Blocked credential scenario",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: script.ID,
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"api_token": {Values: &[]string{"override-secret-value"}},
			},
		}},
	}); err == nil || !strings.Contains(err.Error(), "credential-shaped") {
		t.Fatalf("StoreScenario credential override err = %v, want credential-shaped error", err)
	}

	validScenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Clean scenario for plan test",
		Duration: "1m",
		Groups:   []CreateGroupEntry{{Name: "Buyers", ScriptID: script.ID, VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("StoreScenario valid: %v", err)
	}

	planPayload, err := json.Marshal(storage.ExecutionPlan{
		Name:    "Cred override plan",
		RunMode: "parallel",
		Entries: []storage.ExecutionPlanEntry{{
			Order:      0,
			ScenarioID: validScenario.ID,
			ParameterOverrides: map[string]map[string]dsl.ParameterPatch{
				"Buyers": {
					"api_token": {Values: &[]string{"override-secret-value"}},
				},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/execution-plans", bytes.NewReader(planPayload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	server.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "credential-shaped") {
		t.Fatalf("POST /api/v1/execution-plans status=%d body=%s, want 400 credential-shaped error", rec.Code, rec.Body.String())
	}
}

// The run-creation binding column check agrees with the engine, which reads
// a column exactly: a parameter column the bound data pool spells in another
// letter case is refused, naming the data pool's spelling.
func TestValidateBoundParameterColumnsMatchesTheEngineExactly(t *testing.T) {
	scriptSources := []dsl.DataSource{{Name: "users", Type: "csv", FirstRowHeader: true, Delimiter: ",", InlineData: "Username\nscript-user\n"}}
	bindings := []storage.ScenarioDataPoolBinding{{PoolID: "p1", Alias: "users", AccessMode: "read_only"}}
	shared := []dsl.DataSource{dataPoolCSVSource("users", "sequential", "username\nalice\nbob\n", []string{"username"})}
	kept, replaced, err := replaceBoundScriptDataSources(scriptSources, bindings, shared)
	if err != nil || len(replaced) != 1 {
		t.Fatalf("replaceBoundScriptDataSources = %v, %v", replaced, err)
	}
	dp, err := engine.NewDataProvider(append(kept, shared...))
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}
	if _, ok := dp.GetColumnValues("users", "Username"); ok {
		t.Fatal("precondition: the engine reads columns exactly")
	}

	cased := []dsl.Parameter{{Name: "login", Type: "list", DataSource: "users", Column: "Username"}}
	err = validateBoundParameterColumns(cased, bindings, shared)
	if err == nil || !strings.Contains(err.Error(), `but the data pool spells it "username"`) {
		t.Fatalf("validateBoundParameterColumns(Username) = %v, want a refusal naming the data pool's spelling", err)
	}
	exact := []dsl.Parameter{{Name: "login", Type: "list", DataSource: "users", Column: "username"}}
	if err := validateBoundParameterColumns(exact, bindings, shared); err != nil {
		t.Fatalf("validateBoundParameterColumns(username) = %v, want nil", err)
	}
	if _, ok := dp.GetColumnValues("users", "username"); !ok {
		t.Fatal("the engine should read the column the check accepted")
	}

	omittedCased := []dsl.Parameter{{Name: "login", Type: "", DataSource: "users", Column: "Username"}}
	err = validateBoundParameterColumns(omittedCased, bindings, shared)
	if err == nil || !strings.Contains(err.Error(), `but the data pool spells it "username"`) {
		t.Fatalf("validateBoundParameterColumns(Type=\"\", Username) = %v, want spelling refusal", err)
	}

	liveBindings := []storage.ScenarioDataPoolBinding{{PoolID: "p1", Alias: "users", AccessMode: "live"}}
	err = validateBoundParameterColumns([]dsl.Parameter{{Name: "login", Type: "", DataSource: "users", Column: "username"}}, liveBindings, nil)
	if err == nil || !strings.Contains(err.Error(), "as a list parameter") {
		t.Fatalf("validateBoundParameterColumns(Type=\"\", live) = %v, want 'as a list parameter'", err)
	}

	omittedParams := []dsl.Parameter{{Name: "login", Type: "", DataSource: "users", Column: "username"}}
	needs, issues := evaluateBindingDataNeeds(
		nil,
		storage.DefaultProjectID,
		"Buyers",
		&dsl.Script{
			Name:       "OmittedTypeNeed",
			Protocol:   "http",
			Parameters: omittedParams,
		},
		omittedParams,
		[]layeredDataBinding{{layer: parameterPatchLayerScenario, binding: storage.ScenarioDataPoolBinding{PoolID: "p1", Alias: "users", AccessMode: "live"}}},
		nil,
		nil,
		false,
		true,
		dataPoolLinkMode{},
	)
	if len(needs) != 1 || needs[0].Alias != "users" || !reflect.DeepEqual(needs[0].Columns, []string{"username"}) {
		t.Fatalf("evaluateBindingDataNeeds(Type=\"\") needs = %+v, want users[username]", needs)
	}
	if len(issues) != 1 || !strings.Contains(issues[0].Message, "as a list parameter") {
		t.Fatalf("evaluateBindingDataNeeds(Type=\"\") issues = %+v, want 'as a list parameter'", issues)
	}
}
