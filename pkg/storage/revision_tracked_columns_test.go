package storage

import (
	"database/sql"
	"path/filepath"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// baselineTableColumnNames are a table's columns as the baseline alone (no
// migration) creates them on SQLite, sorted.
func baselineTableColumnNames(t *testing.T, table string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range schemaCreateTableStatementsFor(storeDialectSQLite) {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("build the baseline tables: %v", err)
		}
	}
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(columns) == 0 {
		t.Fatalf("the baseline has no table %s", table)
	}
	sort.Strings(columns)
	return columns
}

func sortedCopy(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

// TestBaselineRevisionTableColumnsAreTheBaselines: the frozen column list of
// each scheduler-content and start-admission table is every column the
// baseline gives it, so a no-op update is told from a real one on every
// baseline column (audit M6), and each tracked table has a list.
func TestBaselineRevisionTableColumnsAreTheBaselines(t *testing.T) {
	tracked := append(append([]string(nil), schedulerContentRevisionTables()...), startAdmissionRevisionTables()...)
	for _, entry := range baselineRevisionTableColumns {
		if got := sortedCopy(entry.columns); !slices.Equal(got, baselineTableColumnNames(t, entry.table)) {
			t.Errorf("%s: frozen columns %v, the baseline builds %v", entry.table, got, baselineTableColumnNames(t, entry.table))
		}
		if !slices.Contains(tracked, entry.table) {
			t.Errorf("%s has a frozen column list but no revision tracks it", entry.table)
		}
	}
	for _, table := range tracked {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Errorf("tracked table %s has no frozen column list: %v", table, recovered)
				}
			}()
			baselineRevisionColumnsOf(table)
		}()
	}
}

// TestTrackedColumnListsMatchTheSealedBaseline: the content-revision
// triggers are sealed baseline text built from the baseline* copies (audit
// M4), so a column a migration adds to scripts, scenarios or a scenario child
// table is not tracked by them. Tracking one needs migration-declared trigger
// support (deferred, AGENTS.md "Schema Changes"); until it exists the head
// lists stay the baseline's, and the writer that changes such a column also
// changes an authored column in the same UPDATE, or mints the row's
// content_revision itself, so followers and the authoring nonce see it.
func TestTrackedColumnListsMatchTheSealedBaseline(t *testing.T) {
	for name, pair := range map[string][2][]string{
		"scriptAuthoredColumns":          {scriptAuthoredColumns, baselineScriptAuthoredColumns[:]},
		"scenarioAuthoredColumns":        {scenarioAuthoredColumns, baselineScenarioAuthoredColumns[:]},
		"scenarioGroupAuthoredColumns":   {scenarioGroupAuthoredColumns, baselineScenarioGroupAuthoredColumns[:]},
		"scenarioPoolAuthoredColumns":    {scenarioPoolAuthoredColumns, baselineScenarioPoolAuthoredColumns[:]},
		"scenarioMonitorAuthoredColumns": {scenarioMonitorAuthoredColumns, baselineScenarioMonitorAuthoredColumns[:]},
	} {
		if !slices.Equal(pair[0], pair[1]) {
			t.Errorf("%s %v differs from the sealed baseline's %v: the content-revision triggers track only the baseline's columns; "+
				"tracking a new column needs migration-declared trigger support (deferred, AGENTS.md \"Schema Changes\"), "+
				"meanwhile its writers change an authored column or mint content_revision in the same UPDATE", name, pair[0], pair[1])
		}
	}
}

// TestPostSealColumnClassificationKeepsTheSeal (audit 2026-11-25 M4, the
// AUA and AUC seal-list proofs in their corrected form): classifying a column
// a migration adds in any head list (authored, run-change tracked or ignored)
// leaves both sealed baseline fingerprints unchanged; only the frozen
// baseline copies feed them.
func TestPostSealColumnClassificationKeepsTheSeal(t *testing.T) {
	lists := map[string]*[]string{
		"scriptAuthoredColumns":          &scriptAuthoredColumns,
		"scenarioAuthoredColumns":        &scenarioAuthoredColumns,
		"scenarioGroupAuthoredColumns":   &scenarioGroupAuthoredColumns,
		"scenarioPoolAuthoredColumns":    &scenarioPoolAuthoredColumns,
		"scenarioMonitorAuthoredColumns": &scenarioMonitorAuthoredColumns,
		"runChangeTrackedColumns":        &runChangeTrackedColumns,
		"runChangeIgnoredColumns":        &runChangeIgnoredColumns,
	}
	for name, list := range lists {
		saved := *list
		*list = append(append([]string(nil), saved...), "added_by_migration_101")
		for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
			if got := computeBaselineFingerprint(dialect); got != sealedBaselineFingerprints[dialect] {
				t.Errorf("%s: adding a column to %s changes the sealed baseline fingerprint (%s -> %s)", dialect, name, sealedBaselineFingerprints[dialect], got)
			}
		}
		*list = saved
	}
}

// TestLockOnlyUpdatesMoveNoRevision (audit 2026-11-25 M6, the AUD token-bump
// proof): saving a run that has a scenario takes a lock-only no-op UPDATE of
// the scenario (validateScenarioProjectPlacement); it must move neither the
// scheduler content token followers gate their script and scenario reload on
// nor the start admission revision. A real change still moves both.
func TestLockOnlyUpdatesMoveNoRevision(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "token.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	exerciseLockOnlyUpdatesMoveNoRevision(t, store)
}

func exerciseLockOnlyUpdatesMoveNoRevision(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.SaveScript(&dsl.Script{ID: "tok-script", Name: "s", Protocol: "http", ProjectID: DefaultProjectID}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScenario(&Scenario{ID: "tok-scenario", Name: "sc", ProjectID: DefaultProjectID, Duration: "1m", CreatedAt: now, UpdatedAt: now},
		[]ScenarioScript{{ScriptID: "tok-script", Name: "s", VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	run := &TestRecord{ID: "tok-run", Name: "run", ProjectID: DefaultProjectID, ScenarioID: "tok-scenario", Status: "RUNNING", StartTime: now, Groups: []any{}}
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	revisions := func() (string, int64) {
		t.Helper()
		token, err := store.SchedulerContentVersion()
		if err != nil {
			t.Fatal(err)
		}
		admission, err := store.StartAdmissionRevision()
		if err != nil {
			t.Fatal(err)
		}
		return token, admission
	}
	beforeToken, beforeAdmission := revisions()
	run.Status = "STOPPING"
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`UPDATE scenarios SET updated_at = updated_at WHERE id = 'tok-scenario'`,
		`UPDATE scripts SET id = id WHERE id = 'tok-script'`,
		`UPDATE scenario_scripts SET name = name WHERE scenario_id = 'tok-scenario'`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if token, admission := revisions(); token != beforeToken || admission != beforeAdmission {
		t.Fatalf("a run save and lock-only updates moved the scheduler content token %s -> %s and the start admission revision %d -> %d; no script, scenario, schedule or binding changed",
			beforeToken, token, beforeAdmission, admission)
	}
	if _, err := store.db.Exec(`UPDATE scenarios SET duration = '2m' WHERE id = 'tok-scenario'`); err != nil {
		t.Fatal(err)
	}
	if token, admission := revisions(); token == beforeToken || admission == beforeAdmission {
		t.Fatalf("a real scenario change left the scheduler content token %s and the start admission revision %d unchanged", token, admission)
	}
}
