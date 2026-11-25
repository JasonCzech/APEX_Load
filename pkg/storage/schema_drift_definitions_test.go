package storage

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// driftHas reports whether the report lists a difference of kind on table
// (and name, when given).
func driftHas(drift []SchemaDrift, kind, table, name, problem string) bool {
	return slices.ContainsFunc(drift, func(d SchemaDrift) bool {
		return d.Kind == kind && d.Table == table && (name == "" || d.Name == name) && d.Problem == problem
	})
}

// TestSQLiteTriggerAndCheckDriftIsReported (audit 2026-11-25, the AUC drift
// proof): the run change update trigger re-created to track one column and
// log nothing, and a table rebuilt without its CHECK, are drift.
func TestSQLiteTriggerAndCheckDriftIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drift.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if drift := store.SchemaDriftReport(); len(drift) != 0 {
		t.Fatalf("a fresh database reports drift: %v", drift)
	}
	for _, statement := range []string{
		`DROP TRIGGER apexload_run_change_update`,
		`CREATE TRIGGER apexload_run_change_update AFTER UPDATE OF ref_key ON tests BEGIN SELECT 1; END`,
		// run_change_log has no foreign key into it, so it can be rebuilt
		// without its op CHECK (legacy_alter_table keeps the run change
		// triggers naming run_change_log, not the renamed table).
		`PRAGMA legacy_alter_table = ON`,
		`ALTER TABLE run_change_log RENAME TO run_change_log_old`,
		`CREATE TABLE run_change_log (revision BIGINT NOT NULL, test_id TEXT NOT NULL, op TEXT NOT NULL, changed_at DATETIME NOT NULL, PRIMARY KEY (revision, test_id))`,
		`DROP TABLE run_change_log_old`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	store.Close()
	store, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	drift := store.SchemaDriftReport()
	if !driftHas(drift, "trigger", "tests", "apexload_run_change_update", "changed") {
		t.Errorf("a run change trigger that logs nothing is not reported as a changed trigger: %v", drift)
	}
	if !driftHas(drift, "check", "run_change_log", "", "missing") {
		t.Errorf("a dropped CHECK is not reported: %v", drift)
	}
}

// TestReopenedFreshDatabaseHasNoDrift: a fresh SQLite install (baseline plus
// every migration) reopened reports no drift, trigger definitions and CHECK
// constraints compared.
func TestReopenedFreshDatabaseHasNoDrift(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reopen.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if drift := store.SchemaDriftReport(); len(drift) != 0 {
		t.Fatalf("a reopened fresh database reports drift: %v", drift)
	}
}

func TestSQLiteCheckClauses(t *testing.T) {
	got := sqliteCheckClauses(`CREATE TABLE t (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		check_count INTEGER,
		note TEXT DEFAULT 'CHECK (x)',
		op TEXT NOT NULL CHECK(op IN ('a', 'b)')),
		CONSTRAINT positive CHECK ( check_count >= 0 ))`)
	want := []string{"CHECK (id = 1)", "CHECK (op IN ('a', 'b)'))", "CHECK ( check_count >= 0 )"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("checks = %q, want %q", got, want)
	}
}
