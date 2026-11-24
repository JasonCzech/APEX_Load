package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Scripts-only runs get their project's scenario when they are created
// (scripts_only_run_scenario.go). These tests replace the restart-repair
// tests of builds before the baseline (TestLegacyHierarchyMigrationIsProjectScoped
// and TestLegacyGlobalScenarioMigrationRepairsProjectScopedReferences): the
// scenario is still project-scoped and shared by a project's runs of one
// name, but it is set at the run's first commit and never rewritten after.

func scriptsOnlyGroups(scriptID string) []any {
	return []any{map[string]any{"name": "checkout", "script_id": scriptID, "vusers": 3, "ramp_up": "10s", "role": "load"}}
}

func seedScriptsOnlyProject(t *testing.T, store *SQLiteStore, projectID string) string {
	t.Helper()
	requireProjectFixtures(t, store, projectID)
	scriptID := "script-" + projectID
	if err := store.SaveScript(&dsl.Script{ID: scriptID, Name: "Checkout " + projectID, ProjectID: projectID}); err != nil {
		t.Fatal(err)
	}
	return scriptID
}

func exerciseScriptsOnlyRunScenarios(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	projects := []string{"scripts-only-a", "scripts-only-b"}
	scenarioOf := map[string]string{}
	for _, projectID := range projects {
		scriptID := seedScriptsOnlyProject(t, store, projectID)
		run := &TestRecord{ID: "run-" + projectID, Name: "Nightly smoke", ProjectID: projectID, Status: "QUEUED", StartTime: now, Duration: int64(2 * time.Minute), Groups: scriptsOnlyGroups(scriptID)}
		if err := store.SaveTest(run); err != nil {
			t.Fatalf("save scripts-only run in %s: %v", projectID, err)
		}
		want := legacyScenarioID(projectID, "Nightly smoke")
		if run.ScenarioID != want {
			t.Fatalf("saved run's scenario = %q, want %q", run.ScenarioID, want)
		}
		stored, err := store.GetTest(run.ID)
		if err != nil || stored.ScenarioID != want {
			t.Fatalf("stored run scenario = %#v, %v; want %s", stored, err, want)
		}
		scenario, groups, err := store.GetScenario(want)
		if err != nil {
			t.Fatalf("scenario of the scripts-only run: %v", err)
		}
		if scenario.Name != "Nightly smoke" || scenario.ProjectID != projectID || scenario.Duration != "2m0s" || len(groups) != 1 || groups[0].ScriptID != scriptID || groups[0].VUsers != 3 || groups[0].RampUp != "10s" {
			t.Fatalf("scenario %+v with groups %+v does not follow the run", scenario, groups)
		}
		scenarioOf[projectID] = want
	}
	if scenarioOf[projects[0]] == scenarioOf[projects[1]] {
		t.Fatal("two projects' scripts-only runs of one name share a scenario")
	}

	// A second run of the same name in the project shares its scenario; one
	// created through CreateTestIfAbsent too.
	second := &TestRecord{ID: "run-again", Name: "Nightly smoke", ProjectID: projects[0], Status: "QUEUED", StartTime: now, Groups: scriptsOnlyGroups("script-" + projects[0])}
	if created, err := store.CreateTestIfAbsent(second); err != nil || !created {
		t.Fatalf("CreateTestIfAbsent = %v, %v", created, err)
	}
	if second.ScenarioID != scenarioOf[projects[0]] {
		t.Fatalf("second run's scenario = %q, want the project's %q", second.ScenarioID, scenarioOf[projects[0]])
	}

	// A save of an existing run that names no scenario keeps the run's.
	again := &TestRecord{ID: "run-" + projects[0], Name: "Nightly smoke", ProjectID: projects[0], Status: "COMPLETE", StartTime: now, Groups: scriptsOnlyGroups("script-" + projects[0])}
	if err := store.SaveTest(again); err != nil {
		t.Fatal(err)
	}
	if stored, err := store.GetTest(again.ID); err != nil || stored.ScenarioID != scenarioOf[projects[0]] {
		t.Fatalf("scenario after a save that names none = %#v, %v", stored, err)
	}

	// A run without scripts gets no scenario; one with a scenario keeps it.
	empty := &TestRecord{ID: "run-no-scripts", Name: "Empty", ProjectID: projects[1], Status: "QUEUED", StartTime: now, Groups: []any{}}
	if err := store.SaveTest(empty); err != nil {
		t.Fatal(err)
	}
	if stored, err := store.GetTest(empty.ID); err != nil || stored.ScenarioID != "" {
		t.Fatalf("a run without scripts got scenario %#v, %v", stored, err)
	}
	// Neither does one whose groups name a script snapshot that is not a
	// stored script (a CI run), or another project's script.
	for id, scriptID := range map[string]string{"run-snapshot": "not-a-stored-script", "run-other-project": "script-" + projects[0]} {
		run := &TestRecord{ID: id, Name: "Nightly smoke", ProjectID: projects[1], Status: "QUEUED", StartTime: now, Groups: scriptsOnlyGroups(scriptID)}
		if err := store.SaveTest(run); err != nil {
			t.Fatalf("save %s: %v", id, err)
		}
		if run.ScenarioID != "" {
			t.Fatalf("%s got scenario %q", id, run.ScenarioID)
		}
	}
}

func TestScriptsOnlyRunsGetTheirProjectScenarioWhenCreated(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	exerciseScriptsOnlyRunScenarios(t, store)
}

// A start never rewrites a run's scenario: a row written without one (by
// direct SQL; every store write links it) stays without one.
func TestRestartDoesNotRewriteARunsScenario(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-rewrite.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := store.db.Exec(`INSERT INTO tests (id, name, status, project_id, duration_ns, start_time, groups_json, runtime_settings_json, goal_config_json)
		VALUES ('raw-run', 'Raw', 'RUNNING', ?, ?, ?, '[{"script_id":"s"}]', '{}', '{}')`, DefaultProjectID, int64(time.Minute), now); err != nil {
		t.Fatal(err)
	}
	store = reopenBaselineStore(t, path, store)
	var scenarioID sql.NullString
	var scenarios int
	if err := store.db.QueryRow(`SELECT scenario_id FROM tests WHERE id = 'raw-run'`).Scan(&scenarioID); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM scenarios`).Scan(&scenarios); err != nil {
		t.Fatal(err)
	}
	if scenarioID.Valid || scenarios != 0 {
		t.Fatalf("restart rewrote the run's scenario to %#v (%d scenarios)", scenarioID, scenarios)
	}
}
