package api

import (
	"encoding/json"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// storeLayeringScenario stores a scenario whose root runtime row sets think
// time, pacing, an env value used in the request target and a redaction rule.
func storeLayeringScenario(t *testing.T, server *Server) *StoredScenario {
	t.Helper()
	script := httpScript("layer-root", "Root")
	script.Actions[0].Target = "/{{env.REGION}}"
	server.runner.StoreScript(script)
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Layered root defaults", Duration: "1m",
		RuntimeSettings: &RuntimeSettingsOverride{
			ThinkTime:      &dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 250},
			Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 100},
			Env:            map[string]string{"REGION": "east"},
			RedactionRules: []engine.RedactionRule{{Name: "ssn", Pattern: `\d{3}-\d{2}-\d{4}`, Replacement: "[SSN]"}},
		},
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "layer-root", VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	return scenario
}

func createPlanEntryTest(t *testing.T, server *Server, scenarioID, raw string) *ManagedTest {
	t.Helper()
	entry := storage.ExecutionPlanEntry{ScenarioID: scenarioID, RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema}
	if raw != "" {
		entry.RuntimeOverrides = json.RawMessage(raw)
	}
	req, err := buildPlanEntryCreateRequest("plan", storage.DefaultProjectID, nil, entry)
	if err != nil {
		t.Fatalf("buildPlanEntryCreateRequest(%s): %v", raw, err)
	}
	test, err := server.runner.CreateTest(req)
	if err != nil {
		t.Fatalf("CreateTest(%s): %v", raw, err)
	}
	return test
}

func TestPlanEntryPartialRuntimeRowLayersOverScenarioRoot(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	scenario := storeLayeringScenario(t, server)

	test := createPlanEntryTest(t, server, scenario.ID, `{"pacing":{"type":"fixed_delay","delay_ms":700},"override_fields":["pacing.type","pacing.delay_ms"]}`)
	group := test.Groups[0]
	if got := group.script.Config.ThinkTime; got.Type != "fixed" || got.MeanMs != 250 {
		t.Errorf("scenario think time lost under a pacing-only entry row: %+v", got)
	}
	if got := group.script.Config.Pacing; got.DelayMs != 700 {
		t.Errorf("entry pacing not applied: %+v", got)
	}
	if target := group.script.Actions[0].Target; target != "/east" {
		t.Errorf("scenario env lost: target = %q", target)
	}
	if len(group.redactionRules) == 0 {
		t.Errorf("scenario redaction rule lost")
	}
}

func TestPlanEntryV1RuntimeRowReplacesOnlyItsSections(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	scenario := storeLayeringScenario(t, server)

	// A v1 row (no override_fields) replaces each section it carries whole.
	test := createPlanEntryTest(t, server, scenario.ID, `{"pacing":{"type":"fixed_delay","delay_ms":700}}`)
	group := test.Groups[0]
	if got := group.script.Config.Pacing; got.DelayMs != 700 {
		t.Errorf("entry pacing section not applied: %+v", got)
	}
	if got := group.script.Config.ThinkTime; got.MeanMs != 250 {
		t.Errorf("scenario think time lost under a v1 pacing row: %+v", got)
	}
	if target := group.script.Actions[0].Target; target != "/east" {
		t.Errorf("scenario env lost: target = %q", target)
	}
}

func TestPlanEntryEmptyRuntimeRowIsNoOverride(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	scenario := storeLayeringScenario(t, server)

	for _, raw := range []string{`{}`, `null`} {
		test := createPlanEntryTest(t, server, scenario.ID, raw)
		group := test.Groups[0]
		if got := group.script.Config.ThinkTime; got.MeanMs != 250 {
			t.Errorf("%s: scenario think time lost: %+v", raw, got)
		}
		if got := group.script.Config.Pacing; got.DelayMs != 100 {
			t.Errorf("%s: scenario pacing lost: %+v", raw, got)
		}
		if target := group.script.Actions[0].Target; target != "/east" {
			t.Errorf("%s: scenario env lost: target = %q", raw, target)
		}
	}
}

func TestDirectCreateTestRuntimeSettingsStillReplaceScenarioRoot(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	scenario := storeLayeringScenario(t, server)

	// Run-only editors submit a complete clone; their row replaces the root.
	test, err := server.runner.CreateTest(CreateTestRequest{
		ScenarioID:      scenario.ID,
		RuntimeSettings: &RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 700}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if got := test.Groups[0].script.Config.ThinkTime; got.MeanMs == 250 {
		t.Errorf("a direct runtime_settings row must replace the scenario root, think time = %+v", got)
	}
}

// A plan saved with an entry row that sets fields the scenario root also sets
// reaches the compiled run with the entry's values winning field by field,
// while root fields the row does not name (in the same section and in others)
// survive.
func TestSavedPlanEntryOverrideWinsOverScenarioRootInTheCompiledRun(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	scenario := storeLayeringScenario(t, server)

	row := `{"pacing":{"delay_ms":900},"env":{"REGION":"west"},"override_fields":["pacing.delay_ms","env.REGION"]}`
	plan := &storage.ExecutionPlan{
		Name: "plan",
		Entries: []storage.ExecutionPlanEntry{{
			ScenarioID: scenario.ID, RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema,
			RuntimeOverrides: json.RawMessage(row),
		}},
	}
	if status, message := server.validateExecutionPlan(plan); status != 0 {
		t.Fatalf("validateExecutionPlan(%s) = (%d, %q), want accepted", row, status, message)
	}
	test := createPlanEntryTest(t, server, scenario.ID, string(plan.Entries[0].RuntimeOverrides))
	group := test.Groups[0]
	if got := group.script.Config.Pacing; got.DelayMs != 900 || got.Type != "fixed_delay" {
		t.Errorf("pacing = %+v, want the entry's delay over the root's type", got)
	}
	if target := group.script.Actions[0].Target; target != "/west" {
		t.Errorf("entry env did not win over the scenario root: target = %q", target)
	}
	if got := group.script.Config.ThinkTime; got.Type != "fixed" || got.MeanMs != 250 {
		t.Errorf("scenario think time lost under the entry row: %+v", got)
	}
	if len(group.redactionRules) == 0 {
		t.Errorf("scenario redaction rule lost under the entry row")
	}
}
