package api

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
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
