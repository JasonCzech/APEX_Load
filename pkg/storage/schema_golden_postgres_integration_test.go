//go:build postgres_integration

package storage

import (
	"slices"
	"strings"
	"testing"
)

// PostgreSQL tests of the golden catalog, the drift report and repair mode
// (WP3.3).

func TestPostgresSchemaHeadCatalogIsCurrent(t *testing.T) {
	store := openPostgresBootStore(t, w32PostgresURL(t, "head_catalog"))
	t.Cleanup(func() { _ = store.Close() })
	assertSchemaHeadCatalogIsCurrent(t, store.SQLiteStore)
}

func TestPostgresSchemaHeadCatalogFreshnessCatchesAChange(t *testing.T) {
	store := openPostgresBootStore(t, w32PostgresURL(t, "head_negative"))
	t.Cleanup(func() { _ = store.Close() })
	assertSchemaHeadCatalogFreshnessCatchesAChange(t, store.SQLiteStore)
}

// TestPostgresSchemaDriftIsReportedAndRepaired: a dropped index, a dropped
// tracking trigger, a dropped trigger function (with its triggers) and an
// unexpected table. Without repair mode a dropped function is refused (the
// counters would not move); the index and the trigger alone are drift. In
// repair mode the start re-creates the function, its triggers and the
// trigger, builds the index online, and reports only the table.
func TestPostgresSchemaDriftIsReportedAndRepaired(t *testing.T) {
	scoped := w32PostgresURL(t, "drift_repair")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	raw := openRawPostgres(t, scoped)
	const index, trigger = "idx_tests_status_start_time", "apexload_scheduler_content_scenarios"
	postgresEdgeExec(t, raw,
		`DROP INDEX `+index,
		`DROP TRIGGER `+trigger+` ON scenarios`,
		`CREATE TABLE stray_drift_probe (id TEXT PRIMARY KEY)`)
	store := openPostgresBootStore(t, scoped)
	status, err := store.SchemaStatus()
	closePostgresStore(t, store)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(driftKeys(status.Drift), "\n")
	for _, want := range []string{"missing index tests " + index, "missing trigger scenarios " + trigger, "unexpected table stray_drift_probe "} {
		if !strings.Contains(got, want) {
			t.Errorf("drift lacks %q:\n%s", want, got)
		}
	}

	postgresEdgeExec(t, raw, `DROP FUNCTION apexload_bump_script_placement_revision() CASCADE`)
	refusal := openPostgresExpectingRefusal(t, scoped, SchemaRefusalTriggerFunctionsChanged)
	if !strings.Contains(refusal.Remedy, schemaRepairEnv+"=1") {
		t.Fatalf("remedy for a missing function = %q, want the repair mode", refusal.Remedy)
	}

	t.Setenv(schemaRepairEnv, "1")
	store = openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	status, err = store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if got := driftKeys(status.Drift); !slices.Equal(got, []string{"unexpected table stray_drift_probe "}) {
		t.Fatalf("drift after repair mode = %v", got)
	}
	if present, valid := postgresIndexValidity(t, raw, index); !present || !valid {
		t.Fatalf("repaired index present=%t valid=%t", present, valid)
	}
	if problems, err := store.postgresTriggerFunctionProblems(); err != nil || len(problems) != 0 {
		t.Fatalf("trigger functions after repair = %v, %v", problems, err)
	}
	if drift, err := store.schemaTrackingDrift(); err != nil || len(drift) != 0 {
		t.Fatalf("tracking drift after repair = %v, %v", drift, err)
	}
	// Without repair mode the next start is clean, and quiet.
	t.Setenv(schemaRepairEnv, "")
	postgresEdgeExec(t, raw, `DROP TABLE stray_drift_probe`)
	assertQuietRestart(t, "PostgreSQL", reopenPostgresStoreObserved(t, scoped))
}

// TestPostgresReadOnlyLoginInRepairModeReportsOnly: repair mode with a login
// that may only read changes nothing and still reports the drift.
func TestPostgresReadOnlyLoginInRepairModeReportsOnly(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := w32PostgresSchema(t, admin, "readonly_repair")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	const index = "idx_tests_status_start_time"
	postgresEdgeExec(t, admin, `DROP INDEX `+quotePostgresIdentifier(schema)+`.`+index)
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	t.Setenv(schemaRepairEnv, "1")
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("read-only login in repair mode: %v", err)
	}
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if got := driftKeys(status.Drift); !slices.Equal(got, []string{"missing index tests " + index}) {
		t.Fatalf("drift = %v", got)
	}
	if present, _ := postgresIndexValidity(t, openRawPostgres(t, scoped), index); present {
		t.Fatal("a read-only login repaired the index")
	}
}
