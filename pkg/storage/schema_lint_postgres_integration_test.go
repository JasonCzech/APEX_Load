//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"os"
	"slices"
	"testing"
)

// openSchemaLintPostgresStore migrates a fresh PostgreSQL store in a schema of
// its own, runs the request-path lazy DDL (see schemaLintRunLazySchemaDDL), and
// skips when no integration database is configured. Run with:
//
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' go test -tags postgres_integration \
//		./pkg/storage -run 'SchemaLint|SchemaCatalog'
func openSchemaLintPostgresStore(t *testing.T, label string) *PostgresStore {
	t.Helper()
	databaseURL := os.Getenv("APEXLOAD_TEST_POSTGRES_URL")
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	store, err := NewPostgresStore(postgresIsolatedSchema(t, databaseURL, label), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("open PostgreSQL store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	schemaLintRunLazySchemaDDL(t, store.SQLiteStore)
	return store
}

// TestSchemaLintPostgres runs L1-L6 against a freshly migrated PostgreSQL
// schema with the same allow-list as SQLite, then L7 against a SQLite catalog
// of the same build.
func TestSchemaLintPostgres(t *testing.T) {
	store := openSchemaLintPostgresStore(t, "schema_lint")
	postgresCatalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertSchemaLintBaselineTablesPresent(t, postgresCatalog)
	findings := schemaLintCatalogFindings(postgresCatalog, schemaLintDeclaredIndexes(storeDialectPostgres))
	assertSchemaLintFindingsAllowed(t, "PostgreSQL", findings,
		schemaLintRuleForeignKeyIndex, schemaLintRuleProjectIndex, schemaLintRuleRedundantIndex,
		schemaLintRuleScopeForeignKey, schemaLintRulePrimaryKey, schemaLintRuleDeclaredIndex)

	sqliteCatalog, err := openSchemaLintSQLiteStore(t).LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertSchemaLintFindingsAllowed(t, "SQLite vs PostgreSQL", schemaLintParityFindings(sqliteCatalog, postgresCatalog),
		schemaLintRuleDialectParity)
}

// TestSchemaCatalogPostgresReadsKeysIndexesAndTriggers pins the PostgreSQL
// loader to facts the DDL declares, one per catalog feature.
func TestSchemaCatalogPostgresReadsKeysIndexesAndTriggers(t *testing.T) {
	databaseURL := os.Getenv("APEXLOAD_TEST_POSTGRES_URL")
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	// The store's search_path names its own schema first and a second schema
	// after it, so objects in the second schema are visible to unqualified
	// lookups and to current_schemas(); only current_schema() excludes them.
	primaryURL := postgresIsolatedSchema(t, databaseURL, "schema_catalog")
	secondaryURL := postgresIsolatedSchema(t, databaseURL, "schema_catalog_other")
	primary, secondary := postgresSearchPath(t, primaryURL), postgresSearchPath(t, secondaryURL)
	store, err := NewPostgresStore(postgresIntegrationURLWithSearchPath(t, databaseURL, primary+","+secondary), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("open PostgreSQL store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	schemaLintRunLazySchemaDDL(t, store.SQLiteStore)

	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertSchemaCatalogFacts(t, catalog)
	if catalog.Dialect != string(storeDialectPostgres) {
		t.Fatalf("dialect = %q", catalog.Dialect)
	}
	// The isolated schema holds the full schema: every baseline table, and
	// exactly the tables a SQLite store of the same build has (tables newer
	// than the baseline included).
	assertSchemaLintBaselineTablesPresent(t, catalog)
	sqliteCatalog, err := openSchemaLintSQLiteStore(t).LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := catalog.TableNames(), sqliteCatalog.TableNames(); !slices.Equal(got, want) {
		t.Fatalf("PostgreSQL tables %v differ from SQLite tables %v", got, want)
	}
	var current string
	var visible int
	if err := store.db.QueryRow(`SELECT current_schema(), array_length(current_schemas(false), 1)`).Scan(&current, &visible); err != nil {
		t.Fatal(err)
	}
	if current != primary || visible < 2 {
		t.Fatalf("current_schema = %q with %d schemas on the path, want %q and both isolated schemas", current, visible, primary)
	}

	// Decoys in the second schema: a table of its own, and a same-named copy
	// of a primary-schema table with an extra column, index and foreign key.
	secondaryDB, err := sql.Open("pgx", secondaryURL)
	if err != nil {
		t.Fatal(err)
	}
	defer secondaryDB.Close()
	for _, statement := range []string{
		`CREATE TABLE schema_catalog_decoy (id TEXT PRIMARY KEY)`,
		`CREATE TABLE test_history (test_id TEXT REFERENCES schema_catalog_decoy(id), decoy_column TEXT)`,
		`CREATE INDEX schema_catalog_decoy_index ON test_history (decoy_column)`,
	} {
		if _, err := secondaryDB.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	reloaded, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Table("schema_catalog_decoy") != nil {
		t.Fatal("catalog read a table from a later search_path schema")
	}
	history := reloaded.Table("test_history")
	if history.Column("decoy_column") != nil || history.Index("schema_catalog_decoy_index") != nil || len(history.ForeignKeys) != 1 ||
		history.ForeignKeys[0].ParentTable != "tests" {
		t.Fatalf("catalog merged a same-named table from a later search_path schema: %+v", history)
	}
	if !slices.Equal(reloaded.TableNames(), catalog.TableNames()) {
		t.Fatal("catalog table set changed after another schema was modified")
	}
}
