package api

import (
	"reflect"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestScenarioRuntimeSettingsReportBlocksOverridesThatCannotApply(t *testing.T) {
	script := &dsl.Script{ID: "script-1", Name: "checkout", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://script.example"}}
	scenario := &StoredScenario{
		ID:   "scenario-1",
		Name: "Report scenario",
		Scripts: []ScenarioScriptRef{{
			Name: "buyers", ScriptID: script.ID, VUsers: 1,
			RuntimeSettings: &RuntimeSettingsOverride{BaseURL: "https://override.example", OverrideFields: []string{"base_url", "no_such_section.value"}},
		}},
	}
	report := runtimeSettingsReportForScenario(scenario.ID, scenario, map[string]*StoredScript{script.ID: {Name: "checkout", Script: script}})
	var finding *RuntimeSettingsFinding
	for i := range report.Findings {
		if report.Findings[i].ID == "runtime_overrides_not_applicable" {
			finding = &report.Findings[i]
		}
	}
	if finding == nil || finding.Group != "buyers" || finding.Severity != "blocker" {
		t.Fatalf("findings = %+v, want a blocker naming group buyers", report.Findings)
	}
	if report.Status != "blocked" {
		t.Fatalf("report status = %q, want blocked", report.Status)
	}
	if want := buildValidationRuntimeSettingsParity(script); !reflect.DeepEqual(report.Entries, want) {
		t.Fatalf("entries = %+v, want the stored script's %+v", report.Entries, want)
	}
}

// A scenario whose stored runtime row this build cannot decode is refused on
// every run, so its report blocks instead of calling it executable.
func TestScenarioRuntimeSettingsReportBlocksAnUnusableStoredRow(t *testing.T) {
	script := &dsl.Script{ID: "script-1", Name: "checkout", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://script.example"}}
	scenario := &StoredScenario{
		ID:                    "scenario-1",
		Name:                  "Report scenario",
		Scripts:               []ScenarioScriptRef{{Name: "buyers", ScriptID: script.ID, VUsers: 1}},
		RuntimeSettingsIssues: []string{"scenario runtime settings could not be read: json: cannot unmarshal string into Go struct field"},
	}
	report := runtimeSettingsReportForScenario(scenario.ID, scenario, map[string]*StoredScript{script.ID: {Name: "checkout", Script: script}})
	if report.Status != "blocked" {
		t.Fatalf("report status = %q (%s), want blocked", report.Status, report.Summary)
	}
	found := false
	for _, finding := range report.Findings {
		if finding.ID == "stored_runtime_settings_unusable" && finding.Severity == "blocker" {
			found = true
		}
	}
	if !found {
		t.Fatalf("findings = %+v, want a blocker for the unusable stored row", report.Findings)
	}
}
