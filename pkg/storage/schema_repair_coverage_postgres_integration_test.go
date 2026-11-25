//go:build postgres_integration

package storage

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// PostgreSQL versions of schema_repair_coverage_test.go, the read-only
// refusal deciding first, and one difference per problem. Every test works
// in a schema of its own named w32_*, dropped afterwards.

// TestPostgresRepairRecreatesEveryDeclaredObject: every declared function
// (with its triggers), trigger and index dropped, one repair-mode start,
// then no drift and nothing pending.
func TestPostgresRepairRecreatesEveryDeclaredObject(t *testing.T) {
	scoped := w32PostgresURL(t, "repair_all")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	raw := openRawPostgres(t, scoped)
	for _, routine := range declaredSchemaRoutines(storeDialectPostgres) {
		if routine.kind == "function" {
			postgresEdgeExec(t, raw, `DROP FUNCTION IF EXISTS `+quotePostgresIdentifier(routine.name)+`() CASCADE`)
		}
	}
	for _, routine := range declaredSchemaRoutines(storeDialectPostgres) {
		if routine.kind == "trigger" {
			postgresEdgeExec(t, raw, `DROP TRIGGER IF EXISTS `+quotePostgresIdentifier(routine.name)+` ON `+quotePostgresIdentifier(routine.table))
		}
	}
	for _, index := range declaredSchemaIndexes(storeDialectPostgres) {
		postgresEdgeExec(t, raw, `DROP INDEX IF EXISTS `+quotePostgresIdentifier(index.name))
	}
	t.Setenv(schemaRepairEnv, "1")
	store := openPostgresBootStore(t, scoped)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatalf("builder: %v", err)
	}
	closePostgresStore(t, store)
	t.Setenv(schemaRepairEnv, "")
	store = openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Drift) != 0 || len(status.PendingIndexes) != 0 {
		t.Fatalf("after repair: drift=\n%s\npending=%v", strings.Join(driftKeys(status.Drift), "\n"), status.PendingIndexes)
	}
}

// TestPostgresRepairModeRecreatesALiveTableIndex: a dropped project
// live-table index is re-created in repair mode.
func TestPostgresRepairModeRecreatesALiveTableIndex(t *testing.T) {
	scoped := w32PostgresURL(t, "livetable")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, openRawPostgres(t, scoped), `DROP INDEX idx_project_live_tables_project`)
	t.Setenv(schemaRepairEnv, "1")
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range status.Drift {
		t.Errorf("after repair mode: %s (repairable=%t)", item, item.Repairable)
	}
}

// TestPostgresDroppedInsertSeqDefaultIsOneDifference: one problem is one
// difference (the golden comparison and the tracking check do not both
// report it).
func TestPostgresDroppedInsertSeqDefaultIsOneDifference(t *testing.T) {
	scoped := w32PostgresURL(t, "insertseq")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, openRawPostgres(t, scoped), `ALTER TABLE audit_events ALTER COLUMN insert_seq DROP DEFAULT`)
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	var mentions []string
	for _, item := range status.Drift {
		if strings.Contains(item.String(), "insert_seq") {
			mentions = append(mentions, item.String())
		}
	}
	if len(mentions) != 1 {
		t.Errorf("a dropped default is %d differences:\n%s", len(mentions), strings.Join(mentions, "\n"))
	}
}

// TestPostgresReadOnlyLoginPendingWithMissingFunctionIsTheReadOnlyRefusal: a
// login that may only read, with a pending migration and a missing tracking
// function, is refused as pending_migrations_read_only, decided first.
func TestPostgresReadOnlyLoginPendingWithMissingFunctionIsTheReadOnlyRefusal(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := w32PostgresSchema(t, admin, "ro_function")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	withSchemaMigrations(t, plannedItemsMigration())
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, openRawPostgres(t, scoped), `DROP FUNCTION apexload_bump_script_placement_revision() CASCADE`)
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	withSchemaMigrations(t, plannedRegistry(nil)...)
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != SchemaRefusalPendingMigrationsReadOnly {
		t.Fatalf("read-only login, pending, missing function: %v, want pending_migrations_read_only", err)
	}
}

// TestPostgresRepairRunsBeforePendingMigrations: in repair mode a missing
// tracking function is re-created before the pending migrations run.
func TestPostgresRepairRunsBeforePendingMigrations(t *testing.T) {
	scoped := w32PostgresURL(t, "repair_first")
	withSchemaMigrations(t)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	raw := openRawPostgres(t, scoped)
	const function = "apexload_bump_script_placement_revision"
	postgresEdgeExec(t, raw, `DROP FUNCTION `+function+`() CASCADE`)
	withSchemaMigrations(t, plannedItemsMigration())
	var presentDuringMigration bool
	migrationTestHook = func(version int, step string) error {
		if version == 101 && step == "statement 1 of 4" {
			return raw.QueryRow(`SELECT to_regprocedure(quote_ident(current_schema()) || '.` + function + `()') IS NOT NULL`).Scan(&presentDuringMigration)
		}
		return nil
	}
	t.Cleanup(func() { migrationTestHook = nil })
	t.Setenv(schemaRepairEnv, "1")
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	if !presentDuringMigration {
		t.Fatal("the missing function was not re-created before the pending migration ran")
	}
	if got := ledgerVersions(t, raw); fmt.Sprint(got) != "[100 101]" {
		t.Fatalf("ledger = %v", got)
	}
}
