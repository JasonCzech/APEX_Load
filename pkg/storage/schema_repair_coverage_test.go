package storage

import (
	"path/filepath"
	"strings"
	"testing"
)

// Repair mode covers the whole baseline: every declared object, the inline
// indexes of the project live tables included (PR 3B review round 5). The
// PostgreSQL versions are in schema_repair_coverage_postgres_integration_test.go.

// TestBaselineIndexesAndTriggersAreAllDeclared: every explicit index and
// every trigger of each dialect's golden catalog is declared (what repair
// mode re-creates and the online builder rebuilds).
func TestBaselineIndexesAndTriggersAreAllDeclared(t *testing.T) {
	for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
		golden, err := schemaGoldenCatalogFor(dialect)
		if err != nil {
			t.Fatal(err)
		}
		declared := map[string]bool{}
		for _, index := range declaredSchemaIndexes(dialect) {
			declared["index:"+index.table+"."+index.name] = true
		}
		for _, routine := range declaredSchemaRoutines(dialect) {
			if routine.kind == "trigger" {
				declared["trigger:"+routine.table+"."+strings.ToLower(routine.name)] = true
			}
		}
		for _, table := range golden.Tables {
			for _, index := range table.Indexes {
				if index.Origin == CatalogIndexOriginCreateIndex && !declared["index:"+table.Name+"."+index.Name] {
					t.Errorf("%s: baseline index %s.%s is not declared: repair mode cannot re-create it", dialect, table.Name, index.Name)
				}
			}
			for _, trigger := range table.Triggers {
				if !declared["trigger:"+table.Name+"."+strings.ToLower(trigger.Name)] {
					t.Errorf("%s: baseline trigger %s.%s is not declared", dialect, table.Name, trigger.Name)
				}
			}
		}
	}
}

// TestSQLiteRepairRecreatesEveryDeclaredObject: every declared index and
// trigger of a fresh database dropped, one repair-mode start, then no drift.
func TestSQLiteRepairRecreatesEveryDeclaredObject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "all.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, routine := range declaredSchemaRoutines(storeDialectSQLite) {
		if _, err := store.db.Exec(`DROP TRIGGER IF EXISTS "` + routine.name + `"`); err != nil {
			t.Fatalf("drop trigger %s: %v", routine.name, err)
		}
	}
	for _, index := range declaredSchemaIndexes(storeDialectSQLite) {
		if _, err := store.db.Exec(`DROP INDEX IF EXISTS "` + index.name + `"`); err != nil {
			t.Fatalf("drop index %s: %v", index.name, err)
		}
	}
	_ = store.Close()
	before, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range before.Drift {
		if !item.Repairable {
			t.Errorf("not repairable before repair: %s", item)
		}
	}
	t.Setenv(schemaRepairEnv, "1")
	_ = reopenSQLiteForDrift(t, path)
	t.Setenv(schemaRepairEnv, "")
	after, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Drift) != 0 {
		t.Fatalf("drift after repair:\n%s", strings.Join(driftKeys(after.Drift), "\n"))
	}
}

// TestSQLiteRepairModeRecreatesALiveTableIndex: a dropped index of the
// project live tables (created inline with its table) is re-created by a
// repair-mode start like any other baseline index.
func TestSQLiteRepairModeRecreatesALiveTableIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repair.db")
	openAndCloseSQLite(t, path)
	if _, err := sqliteMigrationOpener(path).raw(t).Exec(`DROP INDEX idx_project_live_tables_project`); err != nil {
		t.Fatal(err)
	}
	t.Setenv(schemaRepairEnv, "1")
	status, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range status.Drift {
		t.Errorf("after repair mode: %s (repairable=%t)", item, item.Repairable)
	}
}

// TestSQLiteMissingIndexWhoseNameIsTakenIsNotRepairable: a missing baseline
// index whose name another table's index holds is not marked repairable
// (repair mode's IF NOT EXISTS would do nothing), and the detail says why.
func TestSQLiteMissingIndexWhoseNameIsTakenIsNotRepairable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "taken.db")
	openAndCloseSQLite(t, path)
	raw := sqliteMigrationOpener(path).raw(t)
	for _, statement := range []string{`DROP INDEX idx_tests_status_start_time`, `CREATE INDEX idx_tests_status_start_time ON scripts(name)`} {
		if _, err := raw.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	status, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range status.Drift {
		if item.Kind == "index" && item.Table == "tests" && item.Problem == "missing" {
			found = true
			if item.Repairable || !strings.Contains(item.Detail, "name is taken by an existing index on scripts") {
				t.Errorf("drift %+v: want not repairable, naming the other index", item)
			}
		}
	}
	if !found {
		t.Fatalf("the missing index is not in the drift: %v", status.Drift)
	}
}
