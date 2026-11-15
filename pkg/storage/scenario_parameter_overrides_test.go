package storage

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func strPtrTest(v string) *string { return &v }

func TestScenarioScriptParameterOverridesRoundTrip(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.SaveScript(&dsl.Script{
		ID:        "script-po-1",
		ProjectID: DefaultProjectID,
		Name:      "po-script",
		Protocol:  "http",
	}); err != nil {
		t.Fatal(err)
	}

	vals := []string{"a", "b"}
	wantOverrides := map[string]dsl.ParameterPatch{
		"user": {
			Selection: strPtrTest("unique"),
			Values:    &vals,
		},
	}

	scn := &Scenario{ID: "scn-po-1", Name: "PO Scenario", Duration: "1m"}
	groups := []ScenarioScript{
		{
			Order:              0,
			Name:               "WithOverrides",
			ScriptID:           "script-po-1",
			VUsers:             1,
			ParameterOverrides: wantOverrides,
		},
		{
			Order:    1,
			Name:     "WithoutOverrides",
			ScriptID: "script-po-1",
			VUsers:   1,
		},
	}
	if err := store.SaveScenario(scn, groups); err != nil {
		t.Fatal(err)
	}

	gotScn, gotGroups, err := store.GetScenario("scn-po-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotScn == nil || len(gotGroups) != 2 {
		t.Fatalf("unexpected scenario read: scn=%v len=%d", gotScn, len(gotGroups))
	}

	wantJSON, _ := json.Marshal(wantOverrides)
	gotJSON, _ := json.Marshal(gotGroups[0].ParameterOverrides)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("ParameterOverrides = %s, want %s", gotJSON, wantJSON)
	}
	if gotGroups[1].ParameterOverrides != nil {
		t.Fatalf("expected second group ParameterOverrides == nil, got %+v", gotGroups[1].ParameterOverrides)
	}
}

func TestScenarioParameterOverrideEditMintsContentRevision(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.SaveScript(&dsl.Script{
		ID:        "script-po-rev",
		ProjectID: DefaultProjectID,
		Name:      "po-rev-script",
		Protocol:  "http",
	}); err != nil {
		t.Fatal(err)
	}

	scn := &Scenario{ID: "scn-po-rev", Name: "PO Rev Scenario", Duration: "1m"}
	groups := []ScenarioScript{
		{
			Order:    0,
			Name:     "Buyers",
			ScriptID: "script-po-rev",
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {Selection: strPtrTest("sequential")},
			},
		},
	}
	if err := store.SaveScenario(scn, groups); err != nil {
		t.Fatal(err)
	}
	snap1, err := store.GetScenarioAuthoringSnapshot("scn-po-rev")
	if err != nil {
		t.Fatal(err)
	}

	// Edit one field of the override -> content revision must change.
	groups[0].ParameterOverrides["user"] = dsl.ParameterPatch{Selection: strPtrTest("random")}
	if err := store.SaveScenario(scn, groups); err != nil {
		t.Fatal(err)
	}
	snap2, err := store.GetScenarioAuthoringSnapshot("scn-po-rev")
	if err != nil {
		t.Fatal(err)
	}
	if snap2.ContentRevision == snap1.ContentRevision {
		t.Fatalf("expected content revision to change when ParameterOverrides changed (%s)", snap2.ContentRevision)
	}

	// Updating scenario_scripts.parameter_overrides_json with an unchanged value must not rotate revision.
	if _, err := store.db.Exec(`UPDATE scenario_scripts SET parameter_overrides_json = parameter_overrides_json WHERE scenario_id = ?`, "scn-po-rev"); err != nil {
		t.Fatal(err)
	}
	snap3, err := store.GetScenarioAuthoringSnapshot("scn-po-rev")
	if err != nil {
		t.Fatal(err)
	}
	if snap3.ContentRevision != snap2.ContentRevision {
		t.Fatalf("expected unchanged parameter_overrides_json update revision %s to stay %s", snap3.ContentRevision, snap2.ContentRevision)
	}

	// Updating scenario_scripts.parameter_overrides_json to a new value directly must rotate revision.
	if _, err := store.db.Exec(`UPDATE scenario_scripts SET parameter_overrides_json = ? WHERE scenario_id = ?`, `{"user":{"selection":"unique"}}`, "scn-po-rev"); err != nil {
		t.Fatal(err)
	}
	snap4, err := store.GetScenarioAuthoringSnapshot("scn-po-rev")
	if err != nil {
		t.Fatal(err)
	}
	if snap4.ContentRevision == snap3.ContentRevision {
		t.Fatalf("expected direct parameter_overrides_json update to rotate content revision")
	}
}
