package storage

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestRetireScenarioBindingsMigrationDeletesRows(t *testing.T) {
	exerciseRetireScenarioBindingsMigration(t, sqliteMigrationOpener(filepath.Join(t.TempDir(), "retire.db")))
}

// exerciseRetireScenarioBindingsMigration seeds scenario data bindings on a
// database before migration 107, then opens it at head: migration 107 deletes
// the rows, records itself, advances the bound scenario's content revision
// and leaves the pool deletable.
func exerciseRetireScenarioBindingsMigration(t *testing.T, opener migrationStoreOpener) {
	t.Helper()
	full := append([]schemaMigration(nil), schemaMigrations...)
	idx := slices.IndexFunc(full, func(m schemaMigration) bool {
		return m.name == "retire-scenario-data-pool-bindings"
	})
	if idx < 0 {
		t.Fatalf("missing retire-scenario-data-pool-bindings migration in %d entries", len(full))
	}
	withSchemaMigrations(t, full[:idx]...)
	store, closeStore := mustOpenMigrationStore(t, opener)
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	if err := store.SaveDataPool(&SharedDataPool{ID: "retire-pool", Name: "Retire pool", ProjectID: DefaultProjectID, CreatedAt: now}); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	for _, id := range []string{"retire-bound", "retire-plain"} {
		var bindings []ScenarioDataPoolBinding
		if id == "retire-bound" {
			bindings = []ScenarioDataPoolBinding{{ID: "retire-binding", PoolID: "retire-pool", Alias: "customers", AccessMode: "read_only", SelectionStrategy: "sequential"}}
		}
		if err := store.SaveScenarioWithDataPoolBindings(&Scenario{ID: id, Name: id, Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil, bindings); err != nil {
			t.Fatalf("SaveScenarioWithDataPoolBindings(%s): %v", id, err)
		}
	}
	closeStore()

	raw := opener.raw(t)
	revision := func(id string) string {
		t.Helper()
		query := `SELECT content_revision FROM scenarios WHERE id = ?`
		if opener.dialect == storeDialectPostgres {
			query = `SELECT content_revision FROM scenarios WHERE id = $1`
		}
		var value string
		if err := raw.QueryRow(query, id).Scan(&value); err != nil {
			t.Fatalf("content_revision(%s): %v", id, err)
		}
		return value
	}
	boundBefore, plainBefore := revision("retire-bound"), revision("retire-plain")

	withSchemaMigrations(t, full...)
	store, closeStore = mustOpenMigrationStore(t, opener)
	defer closeStore()
	if got := migrationCountRows(t, raw, `SELECT COUNT(*) FROM scenario_data_pool_bindings`); got != 0 {
		t.Fatalf("binding rows after the migration = %d", got)
	}
	if got := migrationCountRows(t, raw, `SELECT COUNT(*) FROM schema_migrations WHERE version = 107`); got != 1 {
		t.Fatalf("ledger rows for 107 = %d", got)
	}
	if after := revision("retire-bound"); after == boundBefore {
		t.Fatalf("the bound scenario's content revision did not advance (%s)", after)
	}
	if after := revision("retire-plain"); after != plainBefore {
		t.Fatalf("an unbound scenario's content revision changed: %s → %s", plainBefore, after)
	}
	if err := store.DeleteDataPool("retire-pool"); err != nil {
		t.Fatalf("DeleteDataPool after the migration: %v", err)
	}
}

// A stray binding row (written by an older controller during a rolling
// upgrade) does not block deleting its pool: it goes with the pool.
func TestDeleteDataPoolRemovesStrayScenarioBindings(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "stray.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	if err := store.SaveDataPool(&SharedDataPool{ID: "stray-pool", Name: "Stray", ProjectID: DefaultProjectID, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScenarioWithDataPoolBindings(&Scenario{ID: "stray-scenario", Name: "Stray", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil,
		[]ScenarioDataPoolBinding{{ID: "stray-binding", PoolID: "stray-pool", Alias: "customers", AccessMode: "read_only", SelectionStrategy: "sequential"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDataPool("stray-pool"); err != nil {
		t.Fatalf("DeleteDataPool with a stray binding: %v", err)
	}
	if bindings, err := store.ListScenarioDataPoolBindings("stray-scenario"); err != nil || len(bindings) != 0 {
		t.Fatalf("stray binding left behind: %v %+v", err, bindings)
	}
}
