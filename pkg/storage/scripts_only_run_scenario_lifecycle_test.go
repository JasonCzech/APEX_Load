package storage

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// The life of a scripts-only run's auto scenario: recorded on the run,
// linked again under a new name, deleted with its last run unless edited,
// never left on the caller's record by a save that did not commit.

func scriptsOnlyRun(id, name, projectID, scriptID string) *TestRecord {
	return &TestRecord{ID: id, Name: name, ProjectID: projectID, Status: "QUEUED", StartTime: time.Now().UTC().Truncate(time.Millisecond), Duration: int64(time.Minute), Groups: scriptsOnlyGroups(scriptID)}
}

// The run records that its scenario was auto-assigned, and reads it back.
func TestAutoAssignedScenarioIsRecordedOnTheRun(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	scriptID := seedScriptsOnlyProject(t, store, "auto-flag")
	run := scriptsOnlyRun("auto-flag-1", "Smoke", "auto-flag", scriptID)
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetTest(run.ID)
	if err != nil || !run.ScenarioAutoAssigned || !stored.ScenarioAutoAssigned || stored.ScenarioID != run.ScenarioID {
		t.Fatalf("saved %+v, stored %+v, %v", run, stored, err)
	}
	// A later save that names no scenario keeps both.
	stored.ScenarioID, stored.ScenarioAutoAssigned = "", false
	if err := store.SaveTest(stored); err != nil {
		t.Fatal(err)
	}
	if again, err := store.GetTest(run.ID); err != nil || !again.ScenarioAutoAssigned || again.ScenarioID != run.ScenarioID {
		t.Fatalf("after a save naming no scenario: %+v, %v", again, err)
	}
	if ScenarioChosenByRun(stored.ScenarioID, true) || !ScenarioChosenByRun("s", false) || ScenarioChosenByRun("", false) {
		t.Fatal("ScenarioChosenByRun")
	}
}

// A revision that inherited the auto scenario of its source under another
// name is linked to the scenario of its own name.
func TestRenamedRevisionWithAnInheritedAutoScenarioLinksAgain(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	scriptID := seedScriptsOnlyProject(t, store, "auto-rename")
	source := scriptsOnlyRun("auto-rename-1", "Nightly", "auto-rename", scriptID)
	if err := store.SaveTest(source); err != nil {
		t.Fatal(err)
	}
	revision := scriptsOnlyRun("auto-rename-2", "Nightly renamed", "auto-rename", scriptID)
	revision.ScenarioID, revision.ScenarioAutoAssigned = source.ScenarioID, true
	if err := store.SaveTest(revision); err != nil {
		t.Fatal(err)
	}
	if want := legacyScenarioID("auto-rename", "Nightly renamed"); revision.ScenarioID != want || !revision.ScenarioAutoAssigned {
		t.Fatalf("revision scenario = %q (auto %t), want %q", revision.ScenarioID, revision.ScenarioAutoAssigned, want)
	}
}

// Deleting the last run using an unedited auto scenario deletes the
// scenario in the same transaction, so the run's script can be deleted.
func TestDeletingTheLastRunDeletesItsUneditedAutoScenario(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	scriptID := seedScriptsOnlyProject(t, store, "auto-orphan")
	first := scriptsOnlyRun("auto-orphan-1", "Try it", "auto-orphan", scriptID)
	second := scriptsOnlyRun("auto-orphan-2", "Try it", "auto-orphan", scriptID)
	for _, run := range []*TestRecord{first, second} {
		if err := store.SaveTest(run); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.DeleteTest(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.GetScenario(first.ScenarioID); err != nil {
		t.Fatalf("the auto scenario went while another run used it: %v", err)
	}
	if err := store.DeleteTest(second.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.GetScenario(first.ScenarioID); err == nil {
		t.Fatal("the unedited auto scenario outlived its last run")
	}
	if err := store.DeleteScript(scriptID); err != nil {
		t.Fatalf("delete the script after its only runs were deleted: %v", err)
	}
}

// An auto scenario somebody edited, archived or regrouped stays when its
// last run is deleted.
func TestEditedAutoScenarioOutlivesItsLastRun(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, store *SQLiteStore, scenarioID string){
		"edited": func(t *testing.T, store *SQLiteStore, scenarioID string) {
			scenario, groups, err := store.GetScenario(scenarioID)
			if err != nil {
				t.Fatal(err)
			}
			scenario.Duration = "5m"
			if err := store.SaveScenario(scenario, groups); err != nil {
				t.Fatal(err)
			}
		},
		"archived": func(t *testing.T, store *SQLiteStore, scenarioID string) {
			scenario, _, err := store.GetScenario(scenarioID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.SetObjectArchived("scenario", scenarioID, scenario.UpdatedAt, true); err != nil {
				t.Fatal(err)
			}
		},
		"filed under an application and release": func(t *testing.T, store *SQLiteStore, scenarioID string) {
			if err := store.SaveApplication(&Application{ID: "auto-kept-app", Name: "App", ProjectID: "auto-kept"}); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveRelease(&Release{ID: "auto-kept-rel", Name: "R1", ApplicationID: "auto-kept-app"}); err != nil {
				t.Fatal(err)
			}
			app := "auto-kept-app"
			if _, _, err := store.ReplaceLibraryAssignment("scenario", scenarioID, "auto-kept", &app, []string{"auto-kept-rel"}, 0); err != nil {
				t.Fatal(err)
			}
		},
		"named by an execution plan": func(t *testing.T, store *SQLiteStore, scenarioID string) {
			plan := &ExecutionPlan{ID: "auto-kept-plan", ProjectID: "auto-kept", Name: "Plan", RunMode: "sequential",
				Entries: []ExecutionPlanEntry{{Order: 1, ScenarioID: scenarioID, ScenarioName: "Kept"}}}
			if err := store.SaveExecutionPlan(plan); err != nil {
				t.Fatal(err)
			}
		},
		"archived, updated_at unchanged": func(t *testing.T, store *SQLiteStore, scenarioID string) {
			insertRowNamingScenario(t, store, "object_archive_states", map[string]any{"resource_type": "scenario", "resource_id": scenarioID})
			scenario, _, err := store.GetScenario(scenarioID)
			if err != nil || !scenario.UpdatedAt.Equal(scenario.CreatedAt) {
				t.Fatalf("setup: the archive row changed updated_at (%v, %v)", scenario, err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := openSchemaLintSQLiteStore(t)
			scriptID := seedScriptsOnlyProject(t, store, "auto-kept")
			run := scriptsOnlyRun("auto-kept-1", "Kept", "auto-kept", scriptID)
			if err := store.SaveTest(run); err != nil {
				t.Fatal(err)
			}
			change(t, store, run.ScenarioID)
			if err := store.DeleteTest(run.ID); err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.GetScenario(run.ScenarioID); err != nil {
				t.Fatalf("the %s auto scenario was deleted with its last run: %v", name, err)
			}
		})
	}
}

// A save or create that does not commit leaves the caller's record as it
// was: a create that finds the run already there, and a lease-fenced save.
func TestUncommittedSavesKeepTheCallersScenario(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	scriptID := seedScriptsOnlyProject(t, store, "auto-keep")
	existing := scriptsOnlyRun("auto-keep-1", "Smoke", "auto-keep", scriptID)
	if err := store.SaveTest(existing); err != nil {
		t.Fatal(err)
	}
	again := scriptsOnlyRun("auto-keep-1", "Smoke", "auto-keep", scriptID)
	if created, err := store.CreateTestIfAbsent(again); err != nil || created {
		t.Fatalf("create of an existing run = %v, %v", created, err)
	}
	if again.ScenarioID != "" || again.ScenarioAutoAssigned {
		t.Fatalf("a create that found the run left %q (auto %t) on the record", again.ScenarioID, again.ScenarioAutoAssigned)
	}
	fenced := scriptsOnlyRun("auto-keep-2", "Other", "auto-keep", scriptID)
	if saved, err := store.SaveTestIfLeaseHeld(fenced, "no-such-lease", "nobody"); saved || err != nil {
		t.Fatalf("fenced save = %v, %v", saved, err)
	}
	if fenced.ScenarioID != "" || fenced.ScenarioAutoAssigned {
		t.Fatalf("a fenced save left %q on the record", fenced.ScenarioID)
	}
}

// insertRowNamingScenario writes a row of table with the given column
// values and a placeholder in every other NOT NULL column without a default,
// with foreign keys off: the use rules read the rows, not their parents.
func insertRowNamingScenario(t *testing.T, store *SQLiteStore, table string, values map[string]any) {
	t.Helper()
	rows, err := store.db.Query(`SELECT name, type, "notnull", dflt_value FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatal(err)
	}
	var columns []string
	var args []any
	for rows.Next() {
		var name, kind string
		var notNull bool
		var dflt sql.NullString
		if err := rows.Scan(&name, &kind, &notNull, &dflt); err != nil {
			t.Fatal(err)
		}
		if value, ok := values[name]; ok {
			columns, args = append(columns, name), append(args, value)
			continue
		}
		if !notNull || dflt.Valid {
			continue
		}
		var value any = "placeholder-" + name
		switch kind := strings.ToUpper(kind); {
		case strings.Contains(kind, "INT"), strings.Contains(kind, "REAL"), strings.Contains(kind, "NUM"):
			value = 1
		case strings.Contains(kind, "DATE"), strings.Contains(kind, "TIME"):
			value = time.Now().UTC()
		}
		columns, args = append(columns, name), append(args, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if _, err := store.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = store.db.Exec(`PRAGMA foreign_keys = ON`) }()
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(columns)), ", ")
	if _, err := store.db.Exec(`INSERT INTO `+table+` (`+strings.Join(columns, ", ")+`) VALUES (`+placeholders+`)`, args...); err != nil {
		t.Fatalf("insert into %s: %v", table, err)
	}
}

// Every use the rule counts keeps the auto scenario when its last run is
// deleted, one table at a time: dropping any table from scenarioUses, or the
// check, fails here.
func TestEveryScenarioUseKeepsTheAutoScenario(t *testing.T) {
	for _, use := range scenarioUses {
		t.Run(use.table, func(t *testing.T) {
			store := openSchemaLintSQLiteStore(t)
			scriptID := seedScriptsOnlyProject(t, store, "auto-use")
			run := scriptsOnlyRun("auto-use-1", "Used", "auto-use", scriptID)
			if err := store.SaveTest(run); err != nil {
				t.Fatal(err)
			}
			values := map[string]any{use.column: run.ScenarioID}
			// Columns a CHECK constraint restricts.
			if use.table == "direct_import_receipts" {
				values["state"] = "pending"
			}
			insertRowNamingScenario(t, store, use.table, values)
			// The rule must keep it by itself, not only because a foreign key
			// stops the delete.
			attempted := false
			autoScenarioDeleteTestHook = func(string) { attempted = true }
			t.Cleanup(func() { autoScenarioDeleteTestHook = nil })
			if err := store.DeleteTest(run.ID); err != nil {
				t.Fatal(err)
			}
			if attempted {
				t.Fatalf("the rule tried to delete an auto scenario a row of %s names", use.table)
			}
			if _, _, err := store.GetScenario(run.ScenarioID); err != nil {
				t.Fatalf("a row of %s naming the auto scenario did not keep it: %v", use.table, err)
			}
		})
	}
}

// Every table that names a scenario is a use, or is listed here with why it
// is not, so a new table cannot be forgotten.
func TestScenarioUsesCoverEveryTableNamingAScenario(t *testing.T) {
	notUses := map[string]string{
		"tests":                               "the runs themselves: the rule counts them first",
		"scenario_scripts":                    "the scenario's own groups, deleted with it",
		"telemetry_notification_publications": "delivery history, which keeps the scenario id of a run it reported",
	}
	listed := map[string]bool{}
	for _, use := range scenarioUses {
		listed[use.table+"."+use.column] = true
	}
	store := openSchemaLintSQLiteStore(t)
	for _, table := range baselineTableNames(storeDialectSQLite) {
		rows, err := store.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatal(err)
		}
		var named []string
		for rows.Next() {
			var column string
			if err := rows.Scan(&column); err != nil {
				t.Fatal(err)
			}
			if column == "scenario_id" {
				named = append(named, column)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		foreign, err := store.db.Query(`SELECT "from" FROM pragma_foreign_key_list(?) WHERE "table" = 'scenarios'`, table)
		if err != nil {
			t.Fatal(err)
		}
		for foreign.Next() {
			var column string
			if err := foreign.Scan(&column); err != nil {
				t.Fatal(err)
			}
			named = append(named, column)
		}
		if err := foreign.Err(); err != nil {
			t.Fatal(err)
		}
		foreign.Close()
		for _, column := range named {
			if _, exempt := notUses[table]; !exempt && !listed[table+"."+column] {
				t.Errorf("%s.%s names a scenario but is not in scenarioUses (nor listed as not a use)", table, column)
			}
		}
	}
	if !listed["scenario_library_assignments_releases.item_id"] {
		t.Error("the library placement's releases are not a use")
	}
	// Scenarios named inside JSON have no column to find: the documented
	// list must hold both entry tables, each with its reason.
	jsonUses := map[string]bool{}
	for _, use := range scenarioJSONUses {
		if use.reason == "" {
			t.Errorf("%s.%s has no reason", use.table, use.column)
		}
		jsonUses[use.table+"."+use.column] = true
	}
	for _, want := range []string{"execution_plans.entries_json", "execution_plan_runs.entries_json"} {
		if !jsonUses[want] {
			t.Errorf("%s names scenarios but is not in scenarioJSONUses", want)
		}
	}
}

// Each JSON use keeps the auto scenario: a plan entry, a plan run's pending
// or running entry, and entries that cannot be decoded (counted as naming
// it). A plan run's finished entry does not.
func TestScenarioJSONUsesKeepTheAutoScenario(t *testing.T) {
	for name, tc := range map[string]struct {
		table, entries string
		kept           bool
	}{
		"plan entry":               {"execution_plans", `[{"order":1,"scenario_id":"%s"}]`, true},
		"undecodable plan entries": {"execution_plans", `{"not":"a list"`, true},
		"pending plan run entry":   {"execution_plan_runs", `[{"order":1,"scenario_id":"%s","status":"pending"}]`, true},
		"running plan run entry":   {"execution_plan_runs", `[{"order":1,"scenario_id":"%s","status":"running"}]`, true},
		"undecodable run entries":  {"execution_plan_runs", `[{"order":"one"}]`, true},
		"finished plan run entry":  {"execution_plan_runs", `[{"order":1,"scenario_id":"%s","status":"complete"}]`, false},
		"another scenario's entry": {"execution_plans", `[{"order":1,"scenario_id":"other"}]`, false},
	} {
		t.Run(name, func(t *testing.T) {
			store := openSchemaLintSQLiteStore(t)
			scriptID := seedScriptsOnlyProject(t, store, "auto-json")
			run := scriptsOnlyRun("auto-json-1", "Json", "auto-json", scriptID)
			if err := store.SaveTest(run); err != nil {
				t.Fatal(err)
			}
			entries := tc.entries
			if strings.Contains(entries, "%s") {
				entries = strings.ReplaceAll(entries, "%s", run.ScenarioID)
			}
			insertRowNamingScenario(t, store, tc.table, map[string]any{"project_id": "auto-json", "entries_json": entries})
			if err := store.DeleteTest(run.ID); err != nil {
				t.Fatal(err)
			}
			_, _, err := store.GetScenario(run.ScenarioID)
			if kept := err == nil; kept != tc.kept {
				t.Fatalf("kept = %t, want %t (%v)", kept, tc.kept, err)
			}
		})
	}
}

// Every write path that changes a scenario's groups or scripts stamps
// updated_at, which is what tells an edited auto scenario from an unedited
// one.
func TestScenarioWritesStampUpdatedAt(t *testing.T) {
	for name, write := range map[string]func(store *SQLiteStore, scenario *Scenario, groups []ScenarioScript) error{
		"SaveScenario": func(store *SQLiteStore, scenario *Scenario, groups []ScenarioScript) error {
			return store.SaveScenario(scenario, groups)
		},
		"SaveScenarioWithDataPoolBindings": func(store *SQLiteStore, scenario *Scenario, groups []ScenarioScript) error {
			return store.SaveScenarioWithDataPoolBindings(scenario, groups, nil)
		},
		"UpdateScenarioWithDataPoolBindingsIfUnchanged": func(store *SQLiteStore, scenario *Scenario, groups []ScenarioScript) error {
			ok, err := store.UpdateScenarioWithDataPoolBindingsIfUnchanged(scenario, groups, nil, scenario.UpdatedAt)
			if err == nil && !ok {
				return errors.New("not updated")
			}
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := openSchemaLintSQLiteStore(t)
			scriptID := seedScriptsOnlyProject(t, store, "auto-stamp")
			run := scriptsOnlyRun("auto-stamp-1", "Stamped", "auto-stamp", scriptID)
			if err := store.SaveTest(run); err != nil {
				t.Fatal(err)
			}
			scenario, groups, err := store.GetScenario(run.ScenarioID)
			if err != nil || !scenario.UpdatedAt.Equal(scenario.CreatedAt) {
				t.Fatalf("setup: %v, %v", scenario, err)
			}
			time.Sleep(5 * time.Millisecond)
			groups[0].VUsers = 7
			if err := write(store, scenario, groups); err != nil {
				t.Fatal(err)
			}
			after, _, err := store.GetScenario(run.ScenarioID)
			if err != nil || after.UpdatedAt.Equal(after.CreatedAt) {
				t.Fatalf("%s changed the groups without stamping updated_at: %+v, %v", name, after, err)
			}
		})
	}
}

// Two same-name runs with different scripts share one auto scenario; when
// both are deleted the unedited scenario goes too, whichever run was last.
func TestUneditedAutoScenarioGoesWhenTheLastRunUsedOtherScripts(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	first := seedScriptsOnlyProject(t, store, "auto-two")
	if err := store.SaveScript(&dsl.Script{ID: "auto-two-other", Name: "Other", ProjectID: "auto-two"}); err != nil {
		t.Fatal(err)
	}
	a := scriptsOnlyRun("auto-two-1", "Smoke", "auto-two", first)
	b := scriptsOnlyRun("auto-two-2", "Smoke", "auto-two", "auto-two-other")
	for _, run := range []*TestRecord{a, b} {
		if err := store.SaveTest(run); err != nil {
			t.Fatal(err)
		}
	}
	if a.ScenarioID != b.ScenarioID {
		t.Fatalf("setup: not shared: %s %s", a.ScenarioID, b.ScenarioID)
	}
	for _, run := range []*TestRecord{a, b} {
		if err := store.DeleteTest(run.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.GetScenario(a.ScenarioID); err == nil {
		t.Fatal("the never-edited auto scenario outlived all its runs")
	}
	if err := store.DeleteScript(first); err != nil {
		t.Fatalf("delete the first run's script: %v", err)
	}
}
