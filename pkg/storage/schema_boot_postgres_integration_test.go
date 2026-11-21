//go:build postgres_integration

package storage

import (
	"os"
	"strings"
	"testing"
)

func postgresBootTestURL(t *testing.T, label string) string {
	t.Helper()
	databaseURL := os.Getenv("APEXLOAD_TEST_POSTGRES_URL")
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	return postgresIsolatedSchema(t, databaseURL, label)
}

func openPostgresBootStore(t *testing.T, scopedURL string) *PostgresStore {
	t.Helper()
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("open PostgreSQL store: %v", err)
	}
	return store
}

func reopenPostgresStoreObserved(t *testing.T, scopedURL string) []QueryEvent {
	t.Helper()
	var store *PostgresStore
	events := captureBootStatements(t, func() { store = openPostgresBootStore(t, scopedURL) })
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	return events
}

// TestPostgresUpToDateRestartIssuesNoDDL is the Phase 1 exit test on
// PostgreSQL.
func TestPostgresUpToDateRestartIssuesNoDDL(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "quiet_restart")
	if err := openPostgresBootStore(t, scopedURL).Close(); err != nil {
		t.Fatal(err)
	}
	assertQuietRestart(t, "PostgreSQL", reopenPostgresStoreObserved(t, scopedURL))
}

func postgresBootOpener(scopedURL string) bootOpener {
	return func(t *testing.T) (*SQLiteStore, func()) {
		t.Helper()
		store := openPostgresBootStore(t, scopedURL)
		return store.SQLiteStore, func() {
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestPostgresBackfillsRunOnceThenSkip(t *testing.T) {
	exerciseBackfillsRunOnceThenSkip(t, postgresBootOpener(postgresBootTestURL(t, "markers")))
}

func TestPostgresSchemaRepairModeRerunsBackfills(t *testing.T) {
	open := postgresBootOpener(postgresBootTestURL(t, "repair"))
	before := exerciseBackfillsRunOnceThenSkip(t, open)
	exerciseSchemaRepairModeRerunsBackfills(t, open, before)
}

// postgresOldShapeStatements extend the SQLite old shape with what only
// PostgreSQL steps repair: narrowed integer and timestamp types, a NOT NULL
// pool_id, a missing and an unvalidated foreign key, and edited trigger
// functions.
func postgresOldShapeStatements(t *testing.T) []string {
	t.Helper()
	specs, err := postgresForeignKeySpecs()
	if err != nil {
		t.Fatal(err)
	}
	missing, unvalidated := specs[0], specs[1]
	return []string{
		`DROP TABLE schema_backfills`,
		`DELETE FROM schema_migrations WHERE version = 94`,
		`ALTER TABLE run_monitor_collector_readiness DROP COLUMN capabilities_json`,
		`DROP INDEX idx_shared_data_pool_rows_pool_created_id`,
		`DROP INDEX ` + schemaIndexes[0].name,
		`DROP INDEX idx_fleet_pool_members_generator`,
		`ALTER TABLE bruno_source_artifacts ALTER COLUMN size_bytes TYPE INTEGER`,
		`ALTER TABLE scenario_data_pool_bindings ALTER COLUMN pool_id SET NOT NULL`,
		`ALTER TABLE scheduler_leases ALTER COLUMN generation TYPE INTEGER`,
		`ALTER TABLE prometheus_connections ALTER COLUMN created_at TYPE TIMESTAMP`,
		`ALTER TABLE ` + quotePostgresIdentifier(missing.table) + ` DROP CONSTRAINT ` + quotePostgresIdentifier(postgresForeignKeyConstraintName(missing)),
		`ALTER TABLE ` + quotePostgresIdentifier(unvalidated.table) + ` DROP CONSTRAINT ` + quotePostgresIdentifier(postgresForeignKeyConstraintName(unvalidated)),
		`ALTER TABLE ` + quotePostgresIdentifier(unvalidated.table) + ` ADD CONSTRAINT ` + quotePostgresIdentifier(postgresForeignKeyConstraintName(unvalidated)) +
			` FOREIGN KEY (` + quotePostgresIdentifier(unvalidated.column) + `) REFERENCES ` + quotePostgresIdentifier(unvalidated.references) +
			` (` + quotePostgresIdentifier(unvalidated.refColumn) + `)` + map[bool]string{true: " ON DELETE " + unvalidated.onDelete, false: ""}[unvalidated.onDelete != ""] + ` NOT VALID`,
		strings.Replace(postgresSchedulerContentRevisionFunctionSQL(), "RETURN NEW;", "RETURN NEW; -- edited", 1),
		strings.Replace(postgresScriptRevisionFunctionSQL(postgresScriptRevisionFunctions()[0]), "RETURN NEW;", "RETURN NEW; -- edited", 1),
		// Same source, changed attributes: step 16 must still replace it.
		`ALTER FUNCTION apexload_bump_start_admission_revision() SECURITY DEFINER SET search_path = pg_catalog`,
		// Step 15 has both an edited function and a missing trigger; step 16
		// only the attribute change above, so its one-read probe must see it.
		`DROP TRIGGER apexload_scheduler_content_scripts ON scripts`,
		`DROP TRIGGER apexload_scenario_content_parent ON scenarios`,
		`UPDATE projects SET domain_id = NULL WHERE id = 'unassigned'`,
	}
}

func TestPostgresUpgradeFromOldShapeConverges(t *testing.T) {
	fresh := openPostgresBootStore(t, postgresBootTestURL(t, "upgrade_fresh"))
	t.Cleanup(func() { _ = fresh.Close() })
	open := postgresBootOpener(postgresBootTestURL(t, "upgrade_old"))
	_, closeStore := open(t)
	closeStore()
	exerciseUpgradeFromOldShape(t, open, fresh.SQLiteStore, postgresOldShapeStatements(t))
}

func TestPostgresFreshSchemaMatchesFixture(t *testing.T) {
	store := openPostgresBootStore(t, postgresBootTestURL(t, "fresh_fixture"))
	t.Cleanup(func() { _ = store.Close() })
	assertFreshSchemaMatchesFixture(t, store.SQLiteStore)
}
