package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// A realistic registry (create a table, add a plain index, a data step) on
// both dialects: a fresh install and a database migrated one migration per
// start end with the same schema. The PostgreSQL version is in
// schema_migration_runner_postgres_integration_test.go.

func realisticRegistry() []schemaMigration {
	return []schemaMigration{
		{version: 101, name: "planned-extra",
			sqlite:   []string{`CREATE TABLE planned_extra (id TEXT PRIMARY KEY, note TEXT NOT NULL DEFAULT '')`},
			postgres: []string{`CREATE TABLE planned_extra (id TEXT PRIMARY KEY, note TEXT NOT NULL DEFAULT '')`}},
		{version: 102, name: "planned-extra-note-index",
			sqlite:   []string{`CREATE INDEX idx_planned_extra_note ON planned_extra(note)`},
			postgres: []string{`CREATE INDEX idx_planned_extra_note ON planned_extra(note)`}},
		{version: 103, name: "planned-extra-seed", dataStep: "seed planned_extra",
			data: func(ctx context.Context, tx schemaMigrationTx) error {
				insert := `INSERT INTO planned_extra (id, note) VALUES (?, ?)`
				if tx.Dialect() == storeDialectPostgres {
					insert = `INSERT INTO planned_extra (id, note) VALUES ($1, $2)`
				}
				_, err := tx.ExecContext(ctx, insert, "seeded", "by the data step")
				return err
			}},
	}
}

// exerciseRealisticRegistry installs the registry fresh, and separately
// migrates a database one migration per start; then compares the two.
func exerciseRealisticRegistry(t *testing.T, fresh, stepwise migrationStoreOpener) {
	registry := realisticRegistry()
	if err := validateSchemaMigrations(registry); err != nil {
		t.Fatalf("the realistic registry does not validate: %v", err)
	}
	withSchemaMigrations(t)
	_, closeStore := mustOpenMigrationStore(t, stepwise)
	closeStore()
	for i := range registry {
		withSchemaMigrations(t, registry[:i+1]...)
		store, closeStore := mustOpenMigrationStore(t, stepwise)
		status, err := store.SchemaStatus()
		closeStore()
		if err != nil || status.AppliedVersion != registry[i].version {
			t.Fatalf("after migration %d: %+v, %v", registry[i].version, status, err)
		}
	}
	withSchemaMigrations(t, registry...)
	freshStore, closeFresh := mustOpenMigrationStore(t, fresh)
	defer closeFresh()
	stepStore, closeStep := mustOpenMigrationStore(t, stepwise)
	defer closeStep()
	freshCatalog, err := freshStore.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	stepCatalog, err := stepStore.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if table := freshCatalog.Table("planned_extra"); table == nil || table.Index("idx_planned_extra_note") == nil {
		t.Fatalf("planned_extra after a fresh install = %+v", table)
	}
	golden := goldenCatalogFromLive(freshCatalog, currentSchemaRelease(fresh.dialect))
	if drift := compareSchemaCatalogs(golden.catalog(), stepCatalog, schemaCompareOptions{}); len(drift) != 0 {
		t.Fatalf("a database migrated step by step differs from a fresh install: %s", strings.Join(driftKeys(drift), "; "))
	}
	for _, opener := range []migrationStoreOpener{fresh, stepwise} {
		if got := migrationCountRows(t, opener.raw(t), `SELECT COUNT(*) FROM planned_extra WHERE id = 'seeded'`); got != 1 {
			t.Fatalf("%s: rows the data step wrote = %d", opener.dialect, got)
		}
	}
}

func TestRealisticRegistryFreshAndStepwiseAgree(t *testing.T) {
	dir := t.TempDir()
	exerciseRealisticRegistry(t, sqliteMigrationOpener(filepath.Join(dir, "fresh.db")), sqliteMigrationOpener(filepath.Join(dir, "stepwise.db")))
}
