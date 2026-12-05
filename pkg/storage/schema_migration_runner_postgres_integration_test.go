//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// PostgreSQL tests of the migration runner (WP3.2). Every test works in
// schemas of its own named w32_*, dropped afterwards.

// w32PostgresSchema creates a schema named w32_<label>_<n> and drops it after
// the test.
func w32PostgresSchema(t *testing.T, admin *sql.DB, label string) string {
	t.Helper()
	name := fmt.Sprintf("w32_%s_%d", label, time.Now().UnixNano())
	if _, err := admin.Exec("CREATE SCHEMA " + quotePostgresIdentifier(name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(name) + " CASCADE"); err != nil {
			t.Errorf("drop %s: %v", name, err)
		}
	})
	return name
}

// w32PostgresURL is a URL whose search_path is a new w32_ schema.
func w32PostgresURL(t *testing.T, label string) string {
	t.Helper()
	admin, databaseURL := baselinePostgresAdmin(t)
	return postgresURLWithSearchPath(t, databaseURL, w32PostgresSchema(t, admin, label))
}

func postgresMigrationOpener(t *testing.T, label string) migrationStoreOpener {
	t.Helper()
	scoped := w32PostgresURL(t, label)
	return postgresMigrationOpenerFor(t, scoped, label)
}

func postgresMigrationOpenerFor(t *testing.T, scoped, label string) migrationStoreOpener {
	return migrationStoreOpener{
		dialect: storeDialectPostgres,
		open: func() (*SQLiteStore, func(), error) {
			store, err := NewPostgresStore(scoped, StoreConnectionOptions{}, false)
			if err != nil {
				return nil, nil, err
			}
			return store.SQLiteStore, func() { _ = store.Close() }, nil
		},
		raw:    func(t *testing.T) *sql.DB { return openRawPostgres(t, scoped) },
		second: func(t *testing.T) migrationStoreOpener { return postgresMigrationOpener(t, label+"_2") },
	}
}

func TestPostgresMigrationsRunExactlyOnce(t *testing.T) {
	scoped := w32PostgresURL(t, "run_once")
	exerciseMigrationsRunExactlyOnce(t, postgresMigrationOpenerFor(t, scoped, "run_once"), func() []QueryEvent { return reopenPostgresStoreObserved(t, scoped) }, "PostgreSQL")
}

func TestPostgresMigrationFailureRollsBackAndLeavesLedgerUnchanged(t *testing.T) {
	exerciseMigrationFailureRollsBack(t, postgresMigrationOpener(t, "failure"))
}

func TestPostgresFreshInstallRunsBaselineThenMigrations(t *testing.T) {
	exerciseFreshInstallRunsBaselineThenMigrations(t, postgresMigrationOpener(t, "fresh"))
}

func TestPostgresMigrationStatementsAreSentAsWritten(t *testing.T) {
	exerciseMigrationStatementsAreSentAsWritten(t, postgresMigrationOpener(t, "verbatim"))
}

func TestPostgresMigrationsAndDriftTogether(t *testing.T) {
	exerciseMigrationsAndDriftTogether(t, postgresMigrationOpener(t, "mixed"), func(db *sql.DB) {
		if _, err := db.Exec(`DROP INDEX idx_tests_status_start_time`); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPostgresCrashMidMigrationLeavesTheLedgerUnchanged(t *testing.T) {
	if spec := os.Getenv(migrationCrashChildEnv); spec != "" {
		runMigrationCrashChild(spec)
		return
	}
	scoped := w32PostgresURL(t, "crash")
	exerciseCrashMidMigration(t, "TestPostgresCrashMidMigrationLeavesTheLedgerUnchanged", postgresMigrationOpenerFor(t, scoped, "crash"), scoped)
}

// TestPostgresPendingMigrationsAreNotAForeignLedger: a schema at 101 with
// 102 and 103 pending is migrated, under the initialization lock.
func TestPostgresPendingMigrationsAreNotAForeignLedger(t *testing.T) {
	opener := postgresMigrationOpener(t, "pending")
	withSchemaMigrations(t, plannedItemsMigration())
	_, closeStore := mustOpenMigrationStore(t, opener)
	closeStore()
	withSchemaMigrations(t, plannedRegistry(nil)...)
	store, closeStore := mustOpenMigrationStore(t, opener)
	defer closeStore()
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	if got := ledgerVersions(t, opener.raw(t)); fmt.Sprint(got) != "[100 101 102 103]" {
		t.Fatalf("ledger = %v", got)
	}
}

// TestPostgresLedgerRefusalsAreKeptWithARegistry: the WP3.1 refusals with a
// registry installed, each leaving the catalog and the ledger as they were.
func TestPostgresLedgerRefusalsAreKeptWithARegistry(t *testing.T) {
	registry := plannedRegistry(nil)
	fingerprint102 := schemaMigrationFingerprint(registry[1], storeDialectPostgres)
	for _, tc := range []struct {
		name       string
		statements []string
		cause      SchemaRefusalCause
		detail     string
	}{
		{"newer build", []string{`INSERT INTO schema_migrations VALUES (104, 'future', 'x', now())`}, SchemaRefusalNewerBuild, "newer than supported version 103"},
		{"applied migration changed", []string{`UPDATE schema_migrations SET fingerprint = 'edited' WHERE version = 101`}, SchemaRefusalFingerprintMismatch, "different draft of that migration"},
		{"gap", []string{`DELETE FROM schema_migrations WHERE version = 101`, `INSERT INTO schema_migrations VALUES (102, 'planned-items-status', '` + fingerprint102 + `', now())`}, SchemaRefusalForeignLedger, "without version 101"},
		{"null name", []string{`ALTER TABLE schema_migrations ALTER COLUMN name DROP NOT NULL`, `UPDATE schema_migrations SET name = NULL WHERE version = 101`}, SchemaRefusalForeignLedger, "without a version, name or fingerprint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opener := postgresMigrationOpener(t, "refusal")
			withSchemaMigrations(t, plannedItemsMigration())
			_, closeStore := mustOpenMigrationStore(t, opener)
			closeStore()
			raw := opener.raw(t)
			postgresEdgeExec(t, raw, tc.statements...)
			ledger := migrationCountRows(t, raw, `SELECT COUNT(*) FROM schema_migrations`)
			withSchemaMigrations(t, registry...)
			_, _, err := opener.open()
			var refusal *SchemaRefusalError
			if !errors.As(err, &refusal) || refusal.Cause != tc.cause || !strings.Contains(refusal.Detail, tc.detail) {
				t.Fatalf("start = %v, want a %s refusal with %q", err, tc.cause, tc.detail)
			}
			if got := migrationCountRows(t, raw, `SELECT COUNT(*) FROM schema_migrations`); got != ledger {
				t.Fatalf("the ledger went from %d to %d rows", ledger, got)
			}
			if _, err := raw.Exec(`SELECT status FROM planned_items`); err == nil {
				t.Fatal("a refused start ran migration 102")
			}
		})
	}
}

// TestPostgresConcurrentStartsMigrateOnce: controllers starting together on
// a schema with pending migrations apply each one once, under the
// initialization lock; every start succeeds.
func TestPostgresConcurrentStartsMigrateOnce(t *testing.T) {
	opener := postgresMigrationOpener(t, "race")
	withSchemaMigrations(t)
	_, closeStore := mustOpenMigrationStore(t, opener)
	closeStore()
	var runs atomic.Int32
	slow := plannedStatusMigration(&runs)
	data := slow.data
	slow.data = func(ctx context.Context, tx schemaMigrationTx) error {
		time.Sleep(200 * time.Millisecond)
		return data(ctx, tx)
	}
	withSchemaMigrations(t, plannedItemsMigration(), slow, plannedStatusIndexMigration())
	const starts = 4
	var wg sync.WaitGroup
	errs := make(chan error, starts)
	for range starts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			store, closeStore, err := opener.open()
			if err == nil {
				_ = store
				closeStore()
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent start failed: %v", err)
		}
	}
	raw := opener.raw(t)
	if got := ledgerVersions(t, raw); fmt.Sprint(got) != "[100 101 102 103]" {
		t.Fatalf("ledger = %v", got)
	}
	if runs.Load() != 1 || migrationCountRows(t, raw, `SELECT COUNT(*) FROM planned_items`) != 1 {
		t.Fatalf("the data step ran %d times", runs.Load())
	}
	if present, valid := postgresIndexValidity(t, raw, "idx_planned_items_status"); !present || !valid {
		t.Fatalf("migration 103's index present=%t valid=%t", present, valid)
	}
}

// TestPostgresPendingMigrationsWithAReadOnlyLoginFailClearly: a login that
// may only read, on a schema with pending migrations, is refused as
// pending_migrations_read_only (no Start fresh) and changes nothing; a
// login that does not own the schema is refused the same way.
func TestPostgresPendingMigrationsWithAReadOnlyLoginFailClearly(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := w32PostgresSchema(t, admin, "readonly_pending")
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	withSchemaMigrations(t, plannedItemsMigration())
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	withSchemaMigrations(t, plannedRegistry(nil)...)
	for _, grants := range [][]string{nil, {"GRANT CREATE ON SCHEMA " + q + " TO " + role,
		"GRANT INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA " + q + " TO " + role,
		"GRANT USAGE, UPDATE ON ALL SEQUENCES IN SCHEMA " + q + " TO " + role}} {
		postgresEdgeExec(t, admin, grants...)
		if grants == nil {
			// A login that may only read: read-only, refused.
			refusal := openPostgresExpectingRefusal(t, postgresURLAs(t, scoped, role), SchemaRefusalPendingMigrationsReadOnly)
			if refusal.StartsFreshInstead() || !strings.Contains(refusal.Detail, "102 planned-items-status") || !strings.Contains(refusal.Detail, "may only read") {
				t.Fatalf("refusal = %+v", refusal)
			}
		} else {
			// A login that writes rows but does not own the tables is not
			// read-only: the error names the missing privilege.
			store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
			if store != nil {
				_ = store.Close()
			}
			var refusal *SchemaRefusalError
			if err == nil || errors.As(err, &refusal) || !strings.Contains(err.Error(), "needs a privilege this login lacks") || !strings.Contains(err.Error(), "SQLSTATE 42501") {
				t.Fatalf("non-owner login with pending migrations = %v", err)
			}
		}
		if got := ledgerVersions(t, openRawPostgres(t, scoped)); fmt.Sprint(got) != "[100 101]" {
			t.Fatalf("ledger = %v", got)
		}
	}
	// The owner migrates it; then the read-only login opens it.
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, admin, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("the login after the owner migrated: %v", err)
	}
	closePostgresStore(t, store)
}

// TestPostgresRealisticRegistryFreshAndStepwiseAgree: the realistic
// registry on PostgreSQL, fresh and one migration per start.
func TestPostgresRealisticRegistryFreshAndStepwiseAgree(t *testing.T) {
	exerciseRealisticRegistry(t, postgresMigrationOpener(t, "realistic_fresh"), postgresMigrationOpener(t, "realistic_stepwise"))
}

// TestPostgresUpToDateRestartWithMigrationsIssuesNoDDL: the Phase 1 exit
// test at a head with migrations.
func TestPostgresUpToDateRestartWithMigrationsIssuesNoDDL(t *testing.T) {
	scoped := w32PostgresURL(t, "quiet_head")
	withSchemaMigrations(t, plannedRegistry(nil)...)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	assertQuietRestart(t, "PostgreSQL", reopenPostgresStoreObserved(t, scoped))
}

func TestPostgresRetireScenarioBindingsMigrationDeletesRows(t *testing.T) {
	exerciseRetireScenarioBindingsMigration(t, postgresMigrationOpener(t, "retire_bindings"))
}
