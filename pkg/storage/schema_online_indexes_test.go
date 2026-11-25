package storage

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Index wave tests (data-model remediation WP2.1-WP2.4) that need no
// PostgreSQL server. The PostgreSQL builder tests are in
// schema_online_indexes_postgres_integration_test.go; the plan tests at
// fixture volume in schema_index_wave_plans_test.go.

func schemaIndexTable(t *testing.T, index schemaIndex) string {
	t.Helper()
	match := createIndexIfNotExistsPattern.FindStringSubmatch(index.query)
	if match == nil {
		t.Fatalf("%s is not a CREATE INDEX IF NOT EXISTS statement", index.name)
	}
	if strings.ToLower(match[1]) != index.name {
		t.Fatalf("%s creates index %s", index.name, match[1])
	}
	return strings.ToLower(match[2])
}

// TestSchemaIndexesOnLargeTablesAreOnline: every index added from the index
// wave on is online exactly when its table is one a live install can hold
// millions of rows in, so a later change cannot add a plain build there.
func TestSchemaIndexesOnLargeTablesAreOnline(t *testing.T) {
	before := map[string]bool{}
	for _, index := range schemaIndexesBeforeIndexWave {
		before[index.name] = true
		if index.online {
			t.Errorf("%s predates the online builder but is marked online", index.name)
		}
	}
	for _, index := range schemaIndexes {
		table := schemaIndexTable(t, index)
		if before[index.name] {
			continue
		}
		if want := schemaOnlineIndexTables[table]; index.online != want {
			t.Errorf("%s on %s: online = %t, want %t (schemaOnlineIndexTables)", index.name, table, index.online, want)
		}
	}
	if len(schemaIndexes) != len(schemaIndexesBeforeIndexWave)+len(schemaIndexWave)+len(schemaIndexesAfterIndexWave) {
		t.Fatalf("schemaIndexes has %d entries, want %d before the wave plus %d wave plus %d after", len(schemaIndexes), len(schemaIndexesBeforeIndexWave), len(schemaIndexWave), len(schemaIndexesAfterIndexWave))
	}
}

// TestSchemaIndexWaveNamesFollowR6 checks the convention for new indexes:
// idx_<table>_<columns>, the key columns in order.
func TestSchemaIndexWaveNamesFollowR6(t *testing.T) {
	// The key list follows ON <table>; a partial index has its WHERE after it.
	keyColumns := regexp.MustCompile(`(?i)\bON\s+[a-z_][a-z0-9_]*\s*\(([^)]*)\)`)
	checkedIndexes := append(append([]schemaIndex(nil), schemaIndexWave...), schemaIndexesAfterIndexWave...)
	for _, index := range checkedIndexes {
		table := schemaIndexTable(t, index)
		match := keyColumns.FindStringSubmatch(index.query)
		if match == nil {
			t.Errorf("%s: cannot read its key columns", index.name)
			continue
		}
		var columns []string
		for _, key := range strings.Split(match[1], ",") {
			columns = append(columns, strings.Fields(key)[0])
		}
		if want := "idx_" + table + "_" + strings.Join(columns, "_"); index.name != want {
			t.Errorf("index %s: want the name %s (R6)", index.name, want)
		}
		if len(index.name) > 63 {
			t.Errorf("index %s exceeds PostgreSQL's 63-byte identifier limit", index.name)
		}
	}
}

// TestSchemaMigrationIndexNamesFollowR6 extends the R6 convention
// (idx_<table>_<columns>, key columns in order) to every index a registered
// migration creates, on both dialects.
func TestSchemaMigrationIndexNamesFollowR6(t *testing.T) {
	create := regexp.MustCompile(`(?is)CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?([a-z0-9_]+)\s+ON\s+([a-z0-9_]+)\s*\(([^)]*)\)`)
	for _, migration := range schemaMigrations {
		for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
			for _, statement := range migration.statements(dialect) {
				for _, m := range create.FindAllStringSubmatch(statement, -1) {
					var columns []string
					for _, key := range strings.Split(m[3], ",") {
						columns = append(columns, strings.Fields(key)[0])
					}
					if want := "idx_" + m[2] + "_" + strings.Join(columns, "_"); m[1] != want {
						t.Errorf("migration %d (%s) index %s: want %s (R6)", migration.version, dialect, m[1], want)
					}
					if len(m[1]) > 63 {
						t.Errorf("migration %d index %s exceeds PostgreSQL's 63-byte identifier limit", migration.version, m[1])
					}
				}
			}
		}
	}
}

func TestOnlineIndexCreateStatement(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
		plain bool
		want  string
	}{
		{"concurrent", `CREATE INDEX IF NOT EXISTS idx_tests_status_start_time ON tests(status, start_time DESC)`, false,
			`CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_tests_status_start_time ON tests(status, start_time DESC)`},
		{"unique partial", `CREATE UNIQUE INDEX IF NOT EXISTS idx_tests_ref_key ON tests(ref_key) WHERE ref_key IS NOT NULL AND ref_key != ''`, false,
			`CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_tests_ref_key ON tests(ref_key) WHERE ref_key IS NOT NULL AND ref_key != ''`},
		{"plain on a hypertable", `CREATE INDEX IF NOT EXISTS idx_x ON test_interval_summaries(test_id)`, true,
			`CREATE INDEX IF NOT EXISTS idx_x ON test_interval_summaries(test_id)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := onlineIndexCreateStatement(tc.query, tc.plain)
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	if _, err := onlineIndexCreateStatement(`ALTER TABLE tests ADD COLUMN x TEXT`, false); err == nil {
		t.Fatal("a non-index statement was accepted")
	}
	if got := onlineIndexDropStatement("idx_a", false); got != `DROP INDEX CONCURRENTLY IF EXISTS "idx_a"` {
		t.Fatalf("drop = %q", got)
	}
	if got := onlineIndexDropStatement("idx_a", true); got != `DROP INDEX IF EXISTS "idx_a"` {
		t.Fatalf("plain drop = %q", got)
	}
	// Every online index renders for the builder.
	for _, index := range schemaIndexes {
		if !index.online {
			continue
		}
		if _, err := onlineIndexCreateStatement(index.query, false); err != nil {
			t.Errorf("%s: %v", index.name, err)
		}
	}
}

func TestOnlineSchemaTableIsHypertable(t *testing.T) {
	store := &SQLiteStore{timescaleDB: true}
	if !store.onlineSchemaTableIsHypertable("test_interval_summaries") {
		t.Fatal("test_interval_summaries is a hypertable when TimescaleDB is on")
	}
	if store.onlineSchemaTableIsHypertable("tests") {
		t.Fatal("tests is not a hypertable")
	}
	store.timescaleDB = false
	if store.onlineSchemaTableIsHypertable("test_interval_summaries") {
		t.Fatal("no table is a hypertable when TimescaleDB is off")
	}
	// No online index is on a hypertable today; a new one would take the
	// plain path, which is unverified on a live TimescaleDB (WP2.1).
	for _, index := range schemaIndexes {
		for _, hypertable := range timescaleHypertables {
			if index.online && schemaIndexTable(t, index) == hypertable.table {
				t.Errorf("online index %s is on hypertable %s: verify its plain build on a live TimescaleDB first", index.name, hypertable.table)
			}
		}
	}
}

func assertIndexWaveShape(t *testing.T, store *SQLiteStore) {
	t.Helper()
	catalog, err := store.LoadSchemaCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	present := map[string]CatalogIndex{}
	for _, table := range catalog.Tables {
		for _, index := range table.Indexes {
			present[index.Name] = index
		}
	}
	for _, index := range schemaIndexWave {
		if got, ok := present[index.name]; !ok {
			t.Errorf("%s is missing", index.name)
		} else if got.Invalid {
			t.Errorf("%s is invalid", index.name)
		}
	}
}

// assertGetTestPrefersIDOverRefKey stores run "shadow" whose ref key is the
// id of run "owner", saving the shadow first so a single id-or-ref-key scan
// in insertion order would meet it before the owner. GetTest must return the
// owner for that string (WP2.3: the id match wins) and still resolve the
// shadow by its ref key.
func assertGetTestPrefersIDOverRefKey(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	for _, run := range []*TestRecord{
		{ID: "shadow-run", ProjectID: DefaultProjectID, Name: "Shadow", Status: "COMPLETE", StartTime: now},
		{ID: "owner-run", ProjectID: DefaultProjectID, Name: "Owner", Status: "COMPLETE", StartTime: now.Add(time.Second)},
	} {
		if err := store.SaveTest(run); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`UPDATE tests SET ref_key = ? WHERE id = ?`, "owner-run", "shadow-run"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetTest("owner-run")
	if err != nil || got.ID != "owner-run" {
		t.Fatalf("GetTest(owner-run) = %+v, %v; want the run whose id it is", got, err)
	}
	got, err = store.GetTestContext(t.Context(), "owner-run")
	if err != nil || got.ID != "owner-run" {
		t.Fatalf("GetTestContext(owner-run) = %+v, %v; want the run whose id it is", got, err)
	}
	var ownerRefKey string
	if err := store.db.QueryRow(`SELECT ref_key FROM tests WHERE id = ?`, "owner-run").Scan(&ownerRefKey); err != nil {
		t.Fatal(err)
	}
	if ownerRefKey != "" {
		if got, err := store.GetTest(ownerRefKey); err != nil || got.ID != "owner-run" {
			t.Fatalf("GetTest(%s) = %+v, %v; want owner-run by its ref key", ownerRefKey, got, err)
		}
	}
	if got, err := store.GetTest("shadow-run"); err != nil || got.ID != "shadow-run" {
		t.Fatalf("GetTest(shadow-run) = %+v, %v", got, err)
	}
	for _, missing := range []string{"", "  ", "no-such-run"} {
		if got, err := store.GetTest(missing); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("GetTest(%q) = %+v, %v; want sql.ErrNoRows", missing, got, err)
		}
	}
}

func TestGetTestPrefersIDOverRefKey(t *testing.T) {
	assertGetTestPrefersIDOverRefKey(t, openSchemaLintSQLiteStore(t))
}

// sqlitePlanDetails returns the EXPLAIN QUERY PLAN detail lines of query.
func sqlitePlanDetails(t *testing.T, store *SQLiteStore, query string, args ...any) string {
	t.Helper()
	rows, err := store.db.Query(`EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		t.Fatalf("explain: %v\n%s", err, query)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(details, "\n")
}

// TestRefKeyLookupsUseTheirIndexesSQLite (WP2.3): each ref-key lookup reads
// its partial unique index and no lookup scans its table. SQLite plans these
// the same at any volume; schema_index_wave_plans_test.go checks
// both dialects on the seeded fixture.
func TestRefKeyLookupsUseTheirIndexesSQLite(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	for _, tc := range refKeyLookupPlanCases() {
		t.Run(tc.name, func(t *testing.T) {
			plan := sqlitePlanDetails(t, store, tc.query, tc.args...)
			for _, index := range tc.indexes {
				if !regexp.MustCompile(`USING (COVERING )?INDEX ` + index + `\b`).MatchString(plan) {
					t.Errorf("plan does not use %s:\n%s", index, plan)
				}
			}
			if regexp.MustCompile(`(?m)^SCAN (tests|scripts|scenarios)\b`).MatchString(plan) {
				t.Errorf("plan scans a table:\n%s", plan)
			}
		})
	}
}

type refKeyLookupPlanCase struct {
	name    string
	query   string
	args    []any
	indexes []string
}

// refKeyLookupPlanCases are the four lookups of WP2.3 with the index each
// must read. The id probes read the primary key, whose index name differs by
// dialect, so only the ref-key index is listed.
func refKeyLookupPlanCases() []refKeyLookupPlanCase {
	return []refKeyLookupPlanCase{
		{"GetTestContext", getTestByIDOrRefKeyQuery, []any{"run-ref", "run-ref"}, []string{"idx_tests_ref_key"}},
		{"ReadBrowserResourceArchiveIdentityContext", browserResourceArchiveIdentityQuery, []any{"run-ref", "run-ref"}, []string{"idx_tests_ref_key"}},
		{"readScriptAuthoringSnapshotByRefKeyTx", scriptAuthoringByRefKeyQuery, []any{"script-ref"}, []string{"idx_scripts_ref_key"}},
		{"GetScenarioAuthoringSnapshotByRefKey", scenarioAuthoringByRefKeyQuery, []any{"scenario-ref"}, []string{"idx_scenarios_ref_key"}},
	}
}
