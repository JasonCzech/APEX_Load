package storage

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// updateSchemaHeadCatalog regenerates testdata/schema-head.<dialect>.json,
// the golden catalogs of a fresh database at head (WP3.3): the sealed
// baseline plus every migration in schemaMigrations. The baseline is sealed
// (WP3.7), so the catalogs move only with migrations: run it after adding
// one, for both dialects, and commit the regenerated files with it:
//
//	go test ./pkg/storage -run 'TestSchemaHeadCatalogIsCurrent$' -update-schema-head-catalog
//	APEXLOAD_TEST_POSTGRES_URL=... go test -tags postgres_integration ./pkg/storage \
//		-run 'TestPostgresSchemaHeadCatalogIsCurrent$' -update-schema-head-catalog
var updateSchemaHeadCatalog = flag.Bool("update-schema-head-catalog", false, "rewrite testdata/schema-head.*.json from a fresh database at head")

func schemaHeadCatalogPath(dialect storeDialect) string {
	name := "sqlite"
	if dialect == storeDialectPostgres {
		name = "postgres"
	}
	return filepath.Join("testdata", "schema-head."+name+".json")
}

func renderSchemaHeadCatalog(t *testing.T, store *SQLiteStore) []byte {
	t.Helper()
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatalf("the online builder did not settle before the head catalog was rendered: %v", err)
	}
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data, err := marshalSchemaGoldenCatalog(goldenCatalogFromLive(catalog, currentSchemaRelease(store.db.dialect)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// schemaHeadCatalogMismatch is what the freshness test checks, as a
// message ("" when current): the catalog of store, rendered, must equal the
// golden catalog the binary embeds (the file go:embed compiled in, which is
// what every start compares with), and comparing the two must report no
// difference. The second check is the one a start relies on; the byte check
// also catches what the comparison ignores (column order is the only thing).
func schemaHeadCatalogMismatch(t *testing.T, store *SQLiteStore) string {
	t.Helper()
	data := renderSchemaHeadCatalog(t, store)
	embedded := schemaHeadSQLiteCatalogJSON
	if store.db.dialect == storeDialectPostgres {
		embedded = schemaHeadPostgresCatalogJSON
	}
	golden, err := parseSchemaGoldenCatalog(embedded)
	if err != nil {
		return "the embedded golden catalog does not parse: " + err.Error()
	}
	live, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var problems []string
	if drift := compareSchemaCatalogs(golden.catalog(), live, schemaCompareOptions{}); len(drift) != 0 {
		problems = append(problems, "the comparison reports "+strings.Join(driftKeys(drift), "; "))
	}
	if head := currentSchemaRelease(store.db.dialect); golden.Version != head.Version || golden.Fingerprint != head.Fingerprint {
		problems = append(problems, fmt.Sprintf("it describes version %d (%s), the head is %d (%s)", golden.Version, golden.Fingerprint, head.Version, head.Fingerprint))
	}
	if !bytes.Equal(embedded, data) {
		problems = append(problems, "the rendered catalog differs from it byte for byte")
	}
	if len(problems) == 0 {
		return ""
	}
	return fmt.Sprintf("%s is stale for a fresh %s database at head (%s). Regenerate it with -update-schema-head-catalog (see updateSchemaHeadCatalog) and review the diff",
		schemaHeadCatalogPath(store.db.dialect), store.db.dialect, strings.Join(problems, "; "))
}

// assertSchemaHeadCatalogIsCurrent is the freshness test of a golden
// catalog: schemaHeadCatalogMismatch finds nothing, and the store that built
// the database recorded no drift.
func assertSchemaHeadCatalogIsCurrent(t *testing.T, store *SQLiteStore) {
	t.Helper()
	if *updateSchemaHeadCatalog {
		data := renderSchemaHeadCatalog(t, store)
		path := schemaHeadCatalogPath(store.db.dialect)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%d bytes); rebuild the test binary to embed it", path, len(data))
		return
	}
	if mismatch := schemaHeadCatalogMismatch(t, store); mismatch != "" {
		t.Fatal(mismatch)
	}
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Drift) != 0 {
		t.Fatalf("a fresh %s database reports drift from its own golden catalog: %v", store.db.dialect, status.Drift)
	}
}

func TestSchemaHeadCatalogIsCurrent(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "head.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertSchemaHeadCatalogIsCurrent(t, store)
}

// assertSchemaHeadCatalogFreshnessCatchesAChange is the negative control of
// the freshness test: after one added column the freshness check fails, and
// its comparison names the column.
func assertSchemaHeadCatalogFreshnessCatchesAChange(t *testing.T, store *SQLiteStore) {
	t.Helper()
	if mismatch := schemaHeadCatalogMismatch(t, store); mismatch != "" {
		t.Fatalf("before the change: %s", mismatch)
	}
	if _, err := store.db.Exec(`ALTER TABLE scripts ADD COLUMN drift_probe TEXT`); err != nil {
		t.Fatal(err)
	}
	mismatch := schemaHeadCatalogMismatch(t, store)
	if !strings.Contains(mismatch, "unexpected column scripts drift_probe") || !strings.Contains(mismatch, "byte for byte") {
		t.Fatalf("an added column was not reported by the freshness check: %q", mismatch)
	}
}

func TestSchemaHeadCatalogFreshnessCatchesAChange(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "head.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertSchemaHeadCatalogFreshnessCatchesAChange(t, store)
}

func TestSchemaGoldenCatalogRoundTrips(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "head.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	live, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data, err := marshalSchemaGoldenCatalog(goldenCatalogFromLive(live, currentSchemaRelease(storeDialectSQLite)))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseSchemaGoldenCatalog(data)
	if err != nil {
		t.Fatal(err)
	}
	if drift := compareSchemaCatalogs(parsed.catalog(), live, schemaCompareOptions{}); len(drift) != 0 {
		t.Fatalf("a catalog differs from its own golden form: %v", drift)
	}
}

func driftKeys(drift []SchemaDrift) []string {
	keys := make([]string, len(drift))
	for i, difference := range drift {
		keys[i] = difference.Problem + " " + difference.Kind + " " + difference.Table + " " + difference.Name
	}
	return keys
}

func reopenSQLiteForDrift(t *testing.T, path string) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestSchemaDriftIsReportedAtBootAndNeverBlocksStartup: an unexpected table,
// an index with the right name and the wrong key, an unexpected trigger and
// a dropped index are each reported, and the start continues; repair mode
// re-creates only the dropped index and reports the rest.
func TestSchemaDriftIsReportedAtBootAndNeverBlocksStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drift.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE stray_drift_probe (id TEXT PRIMARY KEY)`,
		`DROP INDEX idx_scripts_folder_id`,
		`CREATE INDEX idx_scripts_folder_id ON scripts (project_id)`,
		`CREATE TRIGGER stray_drift_trigger AFTER INSERT ON projects BEGIN SELECT 1; END`,
		`DROP INDEX idx_tests_status_start_time`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reported := []string{
		"changed index scripts idx_scripts_folder_id",
		"unexpected trigger projects stray_drift_trigger",
		"unexpected table stray_drift_probe ",
	}
	missing := "missing index tests idx_tests_status_start_time"
	status, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(driftKeys(status.Drift), "\n")
	for _, key := range append(reported, missing) {
		if !strings.Contains(got, key) {
			t.Errorf("drift lacks %q:\n%s", key, got)
		}
	}
	if len(status.Drift) != len(reported)+1 {
		t.Errorf("%d differences, want %d:\n%s", len(status.Drift), len(reported)+1, got)
	}
	for _, item := range status.Drift {
		if item.Repairable != (item.Kind == "index" && item.Problem == "missing") {
			t.Errorf("%s: repairable = %t", item, item.Repairable)
		}
	}
	t.Setenv(schemaRepairEnv, "1")
	status, err = reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	got = strings.Join(driftKeys(status.Drift), "\n")
	if strings.Contains(got, missing) || len(status.Drift) != len(reported) {
		t.Fatalf("drift after repair mode:\n%s\nwant only:\n%s", got, strings.Join(reported, "\n"))
	}
}

// TestSchemaStatusDriftIsEmptyOnAFreshDatabase is the negative control: a
// fresh database at head reports no drift, and SchemaStatus never returns a
// nil list.
func TestSchemaStatusDriftIsEmptyOnAFreshDatabase(t *testing.T) {
	status, err := reopenSQLiteForDrift(t, filepath.Join(t.TempDir(), "fresh.db")).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status.Drift == nil || len(status.Drift) != 0 {
		t.Fatalf("fresh drift = %#v", status.Drift)
	}
}

// TestSchemaRepairModeRecreatesMissingTriggers: a dropped tracking trigger
// is drift (missing, repairable) and a changed one is drift too; repair mode
// re-creates the dropped one and leaves the changed one as it is.
func TestSchemaRepairModeRecreatesMissingTriggers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "triggers.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	const dropped, changed = "apexload_scheduler_content_scripts_INSERT", "apexload_script_content_insert"
	for _, statement := range []string{
		`DROP TRIGGER ` + dropped,
		`DROP TRIGGER ` + changed,
		`CREATE TRIGGER ` + changed + ` AFTER INSERT ON scripts BEGIN SELECT 1; END`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	_ = store.Close()
	status, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(driftKeys(status.Drift), "\n")
	if !strings.Contains(got, "missing trigger scripts "+dropped) || !strings.Contains(got, "changed tracking  "+changed) {
		t.Fatalf("drift before repair:\n%s", got)
	}
	t.Setenv(schemaRepairEnv, "1")
	repaired := reopenSQLiteForDrift(t, path)
	status, err = repaired.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	got = strings.Join(driftKeys(status.Drift), "\n")
	if strings.Contains(got, dropped) || !strings.Contains(got, "changed tracking  "+changed) {
		t.Fatalf("drift after repair (the dropped trigger re-created, the changed one reported):\n%s", got)
	}
	var text string
	if err := repaired.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = ?`, changed).Scan(&text); err != nil || !strings.Contains(text, "SELECT 1") {
		t.Fatalf("repair mode replaced the changed trigger: %q, %v", text, err)
	}
}

// TestReadOnlyStoreInRepairModeReportsOnly: repair mode on a read-only
// database file changes nothing and still reports the drift.
func TestReadOnlyStoreInRepairModeReportsOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "readonly.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`DROP INDEX idx_tests_status_start_time`); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	if err := makeReadOnly(t, path); err != nil {
		t.Skip(err)
	}
	// The database file itself is compared: SQLite may leave an empty -wal
	// and a -shm beside a read-only WAL file, as any read-only start does.
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(schemaRepairEnv, "1")
	status, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(driftKeys(status.Drift), "\n"); got != "missing index tests idx_tests_status_start_time" {
		t.Fatalf("drift = %q", got)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("repair mode changed a read-only database (%v)", err)
	}
	if wal, err := os.Stat(path + "-wal"); err == nil && wal.Size() != 0 {
		t.Fatalf("repair mode wrote %d bytes to the -wal of a read-only database", wal.Size())
	}
}

// TestSchemaDriftIgnoresWhatTimescaleDBOwns: on a hypertable the extra index
// and trigger TimescaleDB adds and its NOT NULL time column are not drift;
// the same differences on any other table are (negative control).
func TestSchemaDriftIgnoresWhatTimescaleDBOwns(t *testing.T) {
	want := &SchemaCatalog{Tables: map[string]*CatalogTable{}}
	for _, name := range []string{"test_interval_summaries", "tests"} {
		want.Tables[name] = &CatalogTable{Name: name, Columns: []CatalogColumn{{Name: "timestamp", Type: "timestamp with time zone", Nullable: true}}}
	}
	got := &SchemaCatalog{Tables: map[string]*CatalogTable{}}
	for _, name := range []string{"test_interval_summaries", "tests"} {
		got.Tables[name] = &CatalogTable{Name: name, Columns: []CatalogColumn{{Name: "timestamp", Type: "timestamp with time zone"}},
			Indexes:  []CatalogIndex{{Name: name + "_timestamp_idx", Columns: []string{"timestamp"}, Descending: []bool{true}, Origin: CatalogIndexOriginCreateIndex}},
			Triggers: []string{"ts_insert_blocker"}}
	}
	drift := compareSchemaCatalogs(want, got, schemaCompareOptions{hypertables: map[string]string{"test_interval_summaries": "timestamp"}})
	if gotKeys := strings.Join(driftKeys(drift), "\n"); gotKeys != "changed column tests timestamp\nunexpected index tests tests_timestamp_idx\nunexpected trigger tests ts_insert_blocker" {
		t.Fatalf("drift = %s", gotKeys)
	}
}

// TestGoldenCatalogOfAnotherHeadIsNotCompared: a golden catalog for another
// version or fingerprint gives one unverified entry, never a list of false
// differences.
func TestGoldenCatalogOfAnotherHeadIsNotCompared(t *testing.T) {
	withSchemaGolden(t, storeDialectSQLite, schemaGoldenCatalog{Dialect: "sqlite", Version: baselineSchemaVersion, Fingerprint: "other"})
	status, err := reopenSQLiteForDrift(t, filepath.Join(t.TempDir(), "other.db")).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Drift) != 1 || status.Drift[0].Kind != "catalog" || status.Drift[0].Problem != "unverified" {
		t.Fatalf("drift = %v", status.Drift)
	}
}

// withSchemaGolden installs golden as the golden catalog of dialect for one
// test.
func withSchemaGolden(t *testing.T, dialect storeDialect, golden schemaGoldenCatalog) {
	t.Helper()
	previous := schemaGoldenCatalogFor
	schemaGoldenCatalogFor = func(d storeDialect) (schemaGoldenCatalog, error) {
		if d == dialect {
			return golden, nil
		}
		return previous(d)
	}
	t.Cleanup(func() { schemaGoldenCatalogFor = previous })
}

// withGoldenOf installs the catalog of store, at its head, as the golden
// catalog of its dialect: for tests with their own migration registry.
func withGoldenOf(t *testing.T, store *SQLiteStore) {
	t.Helper()
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	withSchemaGolden(t, store.db.dialect, goldenCatalogFromLive(catalog, currentSchemaRelease(store.db.dialect)))
}
