package storage

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// scenarios.project_id (data-model remediation WP4.2): a scenario stores its
// project, every script of a scenario belongs to it, and a scenario with no
// scripts keeps it. Each check runs on SQLite here and on PostgreSQL in
// scenario_project_id_postgres_integration_test.go.

func seedScenarioProjectScripts(t *testing.T, store *SQLiteStore, projectIDs ...string) {
	t.Helper()
	requireProjectFixtures(t, store, projectIDs...)
	for _, projectID := range projectIDs {
		if err := store.SaveScript(&dsl.Script{ID: projectID + "-script", Name: "Script " + projectID, Protocol: "http", ProjectID: projectID}); err != nil {
			t.Fatalf("save the script of %s: %v", projectID, err)
		}
	}
}

func newScenarioProjectScenario(id, projectID string) *Scenario {
	now := time.Now().UTC()
	return &Scenario{ID: id, ProjectID: projectID, Name: "Scenario " + id, Duration: "1m", CreatedAt: now, UpdatedAt: now}
}

func scenarioProjectGroups(scriptIDs ...string) []ScenarioScript {
	groups := make([]ScenarioScript, 0, len(scriptIDs))
	for i, scriptID := range scriptIDs {
		groups = append(groups, ScenarioScript{Order: i, Name: "group " + scriptID, ScriptID: scriptID, VUsers: 1})
	}
	return groups
}

func requireStoredScenarioProject(t *testing.T, store *SQLiteStore, scenarioID, want string) {
	t.Helper()
	var column string
	if err := store.db.QueryRow(`SELECT project_id FROM scenarios WHERE id = ?`, scenarioID).Scan(&column); err != nil {
		t.Fatalf("read scenarios.project_id of %s: %v", scenarioID, err)
	}
	scenario, _, err := store.GetScenario(scenarioID)
	if err != nil {
		t.Fatalf("GetScenario(%s): %v", scenarioID, err)
	}
	if column != want || scenario.ProjectID != want {
		t.Fatalf("scenario %s project: column %q, read %q; want %q", scenarioID, column, scenario.ProjectID, want)
	}
}

func TestCreateScenarioPersistsProjectID(t *testing.T) {
	checkCreateScenarioPersistsProjectID(t, newScenarioRevisionTestStore(t))
}

func checkCreateScenarioPersistsProjectID(t *testing.T, store *SQLiteStore) {
	seedScenarioProjectScripts(t, store, "wp42-create")
	// Named on the write.
	if err := store.SaveScenario(newScenarioProjectScenario("named", "wp42-create"), scenarioProjectGroups("wp42-create-script")); err != nil {
		t.Fatal(err)
	}
	requireStoredScenarioProject(t, store, "named", "wp42-create")
	// Taken from the scripts when the write names none.
	if err := store.SaveScenario(newScenarioProjectScenario("derived", ""), scenarioProjectGroups("wp42-create-script")); err != nil {
		t.Fatal(err)
	}
	requireStoredScenarioProject(t, store, "derived", "wp42-create")
	// The default project for a new scenario with neither.
	if err := store.SaveScenario(newScenarioProjectScenario("defaulted", ""), nil); err != nil {
		t.Fatal(err)
	}
	requireStoredScenarioProject(t, store, "defaulted", DefaultProjectID)
	// Every create path stores it.
	if applied, err := store.CreateScenarioWithDataPoolBindingsIfAbsent(newScenarioProjectScenario("bound", "wp42-create"), nil, nil); err != nil || !applied {
		t.Fatalf("CreateScenarioWithDataPoolBindingsIfAbsent = %v, %v", applied, err)
	}
	requireStoredScenarioProject(t, store, "bound", "wp42-create")
	result, err := store.CreateScenarioAuthoringIfAbsent(newScenarioProjectScenario("authored", "wp42-create"), nil, nil)
	if err != nil || !result.Applied {
		t.Fatalf("CreateScenarioAuthoringIfAbsent = %+v, %v", result, err)
	}
	if result.Snapshot.ProjectID != "wp42-create" || result.Snapshot.Scenario.ProjectID != "wp42-create" {
		t.Fatalf("authoring snapshot project = %q / %q, want wp42-create", result.Snapshot.ProjectID, result.Snapshot.Scenario.ProjectID)
	}
	requireStoredScenarioProject(t, store, "authored", "wp42-create")
	listed, err := store.ListScenarios()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range listed {
		if scenario.ID == "named" && scenario.ProjectID != "wp42-create" {
			t.Fatalf("ListScenarios project of named = %q", scenario.ProjectID)
		}
	}
	// The project is ownership, not authored content: the revision triggers
	// do not watch it.
	if slices.Contains(scenarioAuthoredColumns, "project_id") {
		t.Fatal("scenarioAuthoredColumns names project_id")
	}
}

func TestZeroScriptScenarioKeepsItsProject(t *testing.T) {
	checkZeroScriptScenarioKeepsItsProject(t, newScenarioRevisionTestStore(t))
}

func checkZeroScriptScenarioKeepsItsProject(t *testing.T, store *SQLiteStore) {
	seedScenarioProjectScripts(t, store, "wp42-zero", "wp42-other")
	if err := store.SaveScenario(newScenarioProjectScenario("empty", "wp42-zero"), nil); err != nil {
		t.Fatal(err)
	}
	requireStoredScenarioProject(t, store, "empty", "wp42-zero")
	snapshot, err := store.GetScenarioAuthoringSnapshot("empty")
	if err != nil || snapshot.ProjectID != "wp42-zero" {
		t.Fatalf("authoring snapshot of a scenario with no scripts = %+v, %v; want project wp42-zero", snapshot, err)
	}
	// An update that names no project keeps it.
	if err := store.SaveScenario(newScenarioProjectScenario("empty", ""), nil); err != nil {
		t.Fatal(err)
	}
	requireStoredScenarioProject(t, store, "empty", "wp42-zero")
	// Its project's scripts can be added (before WP4.2 the scenario read as
	// the default project's and this was refused), and removed again.
	if err := store.SaveScenario(newScenarioProjectScenario("empty", ""), scenarioProjectGroups("wp42-zero-script")); err != nil {
		t.Fatalf("add the project's script to a scenario with no scripts: %v", err)
	}
	if err := store.SaveScenario(newScenarioProjectScenario("empty", ""), nil); err != nil {
		t.Fatal(err)
	}
	requireStoredScenarioProject(t, store, "empty", "wp42-zero")
	// Another project's script is refused.
	if err := store.SaveScenario(newScenarioProjectScenario("empty", ""), scenarioProjectGroups("wp42-other-script")); !errors.Is(err, ErrScenarioScriptProjectMismatch) {
		t.Fatalf("another project's script in a scenario with no scripts: %v, want ErrScenarioScriptProjectMismatch", err)
	}
	requireStoredScenarioProject(t, store, "empty", "wp42-zero")
	// A run of its project may name it.
	run := &TestRecord{ID: "wp42-zero-run", Name: "Run", ProjectID: "wp42-zero", ScenarioID: "empty", Status: "QUEUED", StartTime: time.Now().UTC()}
	if err := store.SaveTest(run); err != nil {
		t.Fatalf("a run of the scenario's project naming a scenario with no scripts: %v", err)
	}
	other := &TestRecord{ID: "wp42-other-run", Name: "Run", ProjectID: "wp42-other", ScenarioID: "empty", Status: "QUEUED", StartTime: time.Now().UTC()}
	if err := store.SaveTest(other); err == nil || !strings.Contains(err.Error(), `belongs to project "wp42-zero"`) {
		t.Fatalf("a run of another project naming the scenario: %v", err)
	}
}

func TestScenarioScriptsMustMatchScenarioProject(t *testing.T) {
	checkScenarioScriptsMustMatchScenarioProject(t, newScenarioRevisionTestStore(t))
}

func checkScenarioScriptsMustMatchScenarioProject(t *testing.T, store *SQLiteStore) {
	seedScenarioProjectScripts(t, store, "wp42-p1", "wp42-p2")
	requireMismatch := func(label string, err error) {
		t.Helper()
		if !errors.Is(err, ErrScenarioScriptProjectMismatch) || !strings.Contains(err.Error(), `"wp42-p2-script"`) {
			t.Fatalf("%s: %v, want ErrScenarioScriptProjectMismatch naming wp42-p2-script", label, err)
		}
	}
	foreign := scenarioProjectGroups("wp42-p2-script")
	requireMismatch("SaveScenario", store.SaveScenario(newScenarioProjectScenario("cross", "wp42-p1"), foreign))
	requireMismatch("SaveScenarioWithDataPoolBindings", store.SaveScenarioWithDataPoolBindings(newScenarioProjectScenario("cross", "wp42-p1"), foreign, nil))
	_, err := store.CreateScenarioWithDataPoolBindingsIfAbsent(newScenarioProjectScenario("cross", "wp42-p1"), foreign, nil)
	requireMismatch("CreateScenarioWithDataPoolBindingsIfAbsent", err)
	_, err = store.CreateScenarioAuthoringIfAbsent(newScenarioProjectScenario("cross", "wp42-p1"), foreign, nil)
	requireMismatch("CreateScenarioAuthoringIfAbsent", err)
	if err := store.SaveScenario(newScenarioProjectScenario("cross", ""), scenarioProjectGroups("wp42-p1-script", "wp42-p2-script")); err == nil {
		t.Fatal("a scenario whose scripts span two projects was stored")
	}
	if _, _, err := store.GetScenario("cross"); err == nil {
		t.Fatal("a refused create stored the scenario")
	}

	// An existing scenario of wp42-p1.
	result, err := store.CreateScenarioAuthoringIfAbsent(newScenarioProjectScenario("owned", "wp42-p1"), scenarioProjectGroups("wp42-p1-script"), nil)
	if err != nil || !result.Applied {
		t.Fatalf("create owned = %+v, %v", result, err)
	}
	current := result.Snapshot
	requireMismatch("SaveScenario update", store.SaveScenario(newScenarioProjectScenario("owned", ""), foreign))
	_, err = store.UpdateScenarioWithDataPoolBindingsIfUnchanged(newScenarioProjectScenario("owned", ""), foreign, nil, current.Scenario.UpdatedAt)
	requireMismatch("UpdateScenarioWithDataPoolBindingsIfUnchanged", err)
	expected := ScenarioAuthoringPrecondition{ProjectID: current.ProjectID, ContentRevision: current.ContentRevision, CreatedAt: current.Scenario.CreatedAt}
	_, err = store.UpdateScenarioAuthoringIfCurrent(newScenarioProjectScenario("owned", ""), foreign, nil, expected)
	requireMismatch("UpdateScenarioAuthoringIfCurrent", err)
	// The project never changes, with or without scripts.
	if err := store.SaveScenario(newScenarioProjectScenario("owned", "wp42-p2"), foreign); err == nil || !strings.Contains(err.Error(), "ownership cannot change") {
		t.Fatalf("move a scenario to another project: %v", err)
	}
	if err := store.SaveScenario(newScenarioProjectScenario("owned", "wp42-p2"), nil); err == nil || !strings.Contains(err.Error(), "ownership cannot change") {
		t.Fatalf("move a scenario to another project by dropping its scripts: %v", err)
	}
	requireStoredScenarioProject(t, store, "owned", "wp42-p1")
	if _, groups, err := store.GetScenario("owned"); err != nil || len(groups) != 1 || groups[0].ScriptID != "wp42-p1-script" {
		t.Fatalf("refused writes changed the scenario's groups: %+v, %v", groups, err)
	}
	if after := requireScenarioAuthoring(t, store, "owned"); after.ContentRevision != current.ContentRevision {
		t.Fatal("refused writes changed the scenario's content revision")
	}
	// A draft of another project may not name the scenario, on create or on
	// update.
	crossDraft := &ScenarioDraft{ID: "wp42-cross-draft", ProjectID: "wp42-p2", ScenarioID: "owned", Name: "Draft", Document: "{}"}
	if err := store.CreateScenarioDraft(crossDraft); !errors.Is(err, ErrScenarioDraftScenarioProject) {
		t.Fatalf("create a draft naming another project's scenario: %v", err)
	}
	draft := &ScenarioDraft{ID: "wp42-draft", ProjectID: "wp42-p2", Name: "Draft", Document: "{}"}
	if err := store.CreateScenarioDraft(draft); err != nil {
		t.Fatal(err)
	}
	draft.ScenarioID = "owned"
	if _, err := store.UpdateScenarioDraftIfRevision(draft, draft.Revision); !errors.Is(err, ErrScenarioDraftScenarioProject) {
		t.Fatalf("update a draft to name another project's scenario: %v", err)
	}
	own := &ScenarioDraft{ID: "wp42-own-draft", ProjectID: "wp42-p1", ScenarioID: "owned", Name: "Draft", Document: "{}"}
	if err := store.CreateScenarioDraft(own); err != nil {
		t.Fatalf("a draft of the scenario's project: %v", err)
	}
}

func TestProjectDeleteRemovesZeroScriptScenarios(t *testing.T) {
	checkProjectDeleteRemovesZeroScriptScenarios(t, newScenarioRevisionTestStore(t))
}

func checkProjectDeleteRemovesZeroScriptScenarios(t *testing.T, store *SQLiteStore) {
	seedScenarioProjectScripts(t, store, "wp42-gone", "wp42-kept")
	for _, write := range []struct {
		id, projectID string
		groups        []ScenarioScript
	}{
		{"gone-empty", "wp42-gone", nil},
		{"gone-scripted", "wp42-gone", scenarioProjectGroups("wp42-gone-script")},
		{"kept-scripted", "wp42-kept", scenarioProjectGroups("wp42-kept-script")},
		{"kept-empty", "wp42-kept", nil},
	} {
		if err := store.SaveScenario(newScenarioProjectScenario(write.id, write.projectID), write.groups); err != nil {
			t.Fatalf("save %s: %v", write.id, err)
		}
	}
	// A group row of another project's scenario naming the deleted
	// project's script: supported writes refuse it, so it is written raw.
	if _, err := store.db.Exec(`INSERT INTO scenario_scripts (scenario_id, sort_order, name, script_id, vusers) VALUES (?, ?, ?, ?, ?)`,
		"kept-scripted", 1, "foreign group", "wp42-gone-script", 1); err != nil {
		t.Fatal(err)
	}
	// The orphan audit reports it (report only).
	_, checks := runOrphanAudit(t, store)
	if check := checks["fact:scenario_scripts.script_id"]; check.Error != "" || check.Repair != OrphanRepairReportOnly || check.Count != 1 || !slices.Equal(check.SampleIDs, []string{"kept-scripted"}) {
		t.Fatalf("orphan audit of the cross-project group row = %+v", check)
	}
	if err := store.DeleteProject("wp42-gone"); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	for _, id := range []string{"gone-empty", "gone-scripted"} {
		var count int
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM scenarios WHERE id = ?`, id).Scan(&count); err != nil || count != 0 {
			t.Fatalf("scenario %s after its project's delete: count %d, %v", id, count, err)
		}
	}
	var stray int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM scenario_scripts WHERE script_id = ?`, "wp42-gone-script").Scan(&stray); err != nil || stray != 0 {
		t.Fatalf("group rows naming the deleted project's script: %d, %v", stray, err)
	}
	requireStoredScenarioProject(t, store, "kept-empty", "wp42-kept")
	requireStoredScenarioProject(t, store, "kept-scripted", "wp42-kept")
	if _, groups, err := store.GetScenario("kept-scripted"); err != nil || len(groups) != 1 || groups[0].ScriptID != "wp42-kept-script" {
		t.Fatalf("the other project's scenario groups = %+v, %v", groups, err)
	}
}
