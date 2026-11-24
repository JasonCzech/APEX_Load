package storage

// Edge cases of the drift report, repair mode and the read-only refusal on
// SQLite found in review (PR 3B), kept as regression tests.

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadOnlyPendingWithBrokenTrackingIsTheReadOnlyRefusal: a read-only
// open with pending migrations is refused as pending_migrations_read_only
// even when a tracking trigger is missing (repair mode is not its remedy).
func TestReadOnlyPendingWithBrokenTrackingIsTheReadOnlyRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ro.db")
	withSchemaMigrations(t, plannedItemsMigration())
	openAndCloseSQLite(t, path)
	raw := sqliteMigrationOpener(path).raw(t)
	var trigger string
	if err := raw.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name = 'scripts' ORDER BY name LIMIT 1`).Scan(&trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DROP TRIGGER ` + trigger); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	withSchemaMigrations(t, plannedRegistry(nil)...)
	store, err := NewSQLiteStore("file:" + path + "?mode=ro")
	if store != nil {
		_ = store.Close()
		t.Fatal("opened")
	}
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != SchemaRefusalPendingMigrationsReadOnly {
		t.Fatalf("read-only start with pending migrations and a dropped trigger (%s) = %v, want pending_migrations_read_only", trigger, err)
	}
	if strings.Contains(refusal.Detail, "101 planned-items") {
		t.Fatalf("the refusal lists an applied migration: %s", refusal.Detail)
	}
}

// TestSQLiteRepairReportsANameTakenElsewhereAsAFailure: repair mode's
// CREATE INDEX IF NOT EXISTS is a no-op when the name is taken on another
// table; that is recorded as a failure (not "re-created"), and the drift
// entry is not marked repairable.
func TestSQLiteRepairReportsANameTakenElsewhereAsAFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repair-taken.db")
	openAndCloseSQLite(t, path)
	raw := sqliteMigrationOpener(path).raw(t)
	const name = "idx_tests_project_id_start_time_id"
	for _, statement := range []string{`DROP INDEX ` + name, `CREATE INDEX ` + name + ` ON projects(id)`} {
		if _, err := raw.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	logs := captureSlogForTest(t)
	t.Setenv(schemaRepairEnv, "1")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, `"msg":"schema repair: re-created"`) && strings.Contains(line, name) {
			t.Errorf("repair logged the no-op as re-created: %s", line)
		}
	}
	found := false
	for _, item := range store.SchemaDriftReport() {
		if item.Name == name && item.Problem == "missing" {
			found = true
			if item.Repairable || !strings.Contains(item.Detail, "taken by an existing index on projects") {
				t.Errorf("drift %+v: want not repairable, naming the other index", item)
			}
		}
	}
	if !found {
		t.Errorf("the missing index is not in the drift: %v", store.SchemaDriftReport())
	}
}

func openAndCloseSQLite(t *testing.T, path string) {
	t.Helper()
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
}

// TestSQLiteColumnCollationChangeIsDrift: a column whose collation changed
// is reported (the collation is read from the column clause).
func TestSQLiteColumnCollationChangeIsDrift(t *testing.T) {
	path := filepath.Join(t.TempDir(), "colcoll.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	var create string
	if err := store.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'github_connections'`).Scan(&create); err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(create, "github_login TEXT", "github_login TEXT COLLATE NOCASE", 1)
	if changed == create {
		t.Fatalf("column not found in %s", create)
	}
	execOnStore(t, store, `PRAGMA writable_schema = ON`)
	if _, err := store.db.Exec(`UPDATE sqlite_master SET sql = ? WHERE type = 'table' AND name = 'github_connections'`, changed); err != nil {
		t.Fatal(err)
	}
	execOnStore(t, store, `PRAGMA writable_schema = OFF`)
	_ = store.Close()
	status, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(driftKeys(status.Drift), "\n"); got != "changed column github_connections github_login" {
		t.Fatalf("drift = %q", got)
	}
}

// TestTimescaleExclusionDoesNotHideAnOperatorsIndex: PostgreSQL names an
// unnamed index <table>_<columns>_idx; on a hypertable only TimescaleDB's
// own <table>_<time>_idx (and space forms) are excused.
func TestTimescaleExclusionDoesNotHideAnOperatorsIndex(t *testing.T) {
	want := &SchemaCatalog{Tables: map[string]*CatalogTable{"test_interval_summaries": {Name: "test_interval_summaries",
		Columns: []CatalogColumn{{Name: "timestamp", Type: "timestamp with time zone"}, {Name: "test_id", Type: "text"}}}}}
	got := &SchemaCatalog{Tables: map[string]*CatalogTable{"test_interval_summaries": {Name: "test_interval_summaries",
		Columns: []CatalogColumn{{Name: "timestamp", Type: "timestamp with time zone"}, {Name: "test_id", Type: "text"}},
		Indexes: []CatalogIndex{
			{Name: "test_interval_summaries_timestamp_idx", Columns: []string{"timestamp"}, Descending: []bool{true}, Origin: CatalogIndexOriginCreateIndex},
			{Name: "test_interval_summaries_test_id_timestamp_idx", Columns: []string{"test_id", "timestamp"}, Unique: true, Origin: CatalogIndexOriginCreateIndex},
		}}}}
	drift := compareSchemaCatalogs(want, got, schemaCompareOptions{hypertables: map[string]string{"test_interval_summaries": "timestamp"}})
	if keys := strings.Join(driftKeys(drift), "\n"); keys != "unexpected index test_interval_summaries test_interval_summaries_test_id_timestamp_idx" {
		t.Fatalf("drift = %q", keys)
	}
	// A space dimension's own index is excused.
	got.Tables["test_interval_summaries"].Indexes[1] = CatalogIndex{Name: "test_interval_summaries_test_id_timestamp_idx", Columns: []string{"test_id", "timestamp"}, Origin: CatalogIndexOriginCreateIndex}
	drift = compareSchemaCatalogs(want, got, schemaCompareOptions{hypertables: map[string]string{"test_interval_summaries": "timestamp"},
		hypertableSpaces: map[string][]string{"test_interval_summaries": {"test_id"}}})
	if len(drift) != 0 {
		t.Fatalf("drift with the space dimension = %v", driftKeys(drift))
	}
}

// TestSQLiteRestartsReportNoDrift: fresh, restart, repair-mode restart,
// restart: no drift and no refusal.
func TestSQLiteRestartsReportNoDrift(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	for i, repair := range []string{"", "", "1", ""} {
		t.Setenv(schemaRepairEnv, repair)
		store, err := NewSQLiteStore(path)
		if err != nil {
			t.Fatalf("start %d (repair=%q): %v", i, repair, err)
		}
		if drift := store.SchemaDriftReport(); len(drift) != 0 {
			t.Errorf("start %d (repair=%q): drift %v", i, repair, drift)
		}
		_ = store.Close()
	}
}
