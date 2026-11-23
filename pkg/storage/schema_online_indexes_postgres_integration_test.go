//go:build postgres_integration

package storage

import (
	"database/sql"
	"slices"
	"testing"
)

// PostgreSQL tests of the online index builder (WP2.1) and the index wave
// (WP2.2-WP2.4). Each opens stores on its own schema.

func openRawPostgres(t *testing.T, scopedURL string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func pendingIndexNames(t *testing.T, store *PostgresStore) []string {
	t.Helper()
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, pending := range status.PendingIndexes {
		names = append(names, pending.Action+":"+pending.Name)
	}
	return names
}

func closePostgresStore(t *testing.T, store *PostgresStore) {
	t.Helper()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestPostgresFreshDatabaseHasNoPendingIndexes: init() builds online indexes
// on the tables it creates, so a fresh store starts no builder.
func TestPostgresFreshDatabaseHasNoPendingIndexes(t *testing.T) {
	store := openPostgresBootStore(t, postgresBootTestURL(t, "online_fresh"))
	defer closePostgresStore(t, store)
	if got := pendingIndexNames(t, store); len(got) != 0 {
		t.Fatalf("fresh database pending indexes = %v", got)
	}
	store.onlineSchema.mu.Lock()
	started := store.onlineSchema.cancel != nil
	store.onlineSchema.mu.Unlock()
	if started {
		t.Fatal("a fresh database started the online builder")
	}
	assertIndexWaveShape(t, store.SQLiteStore)
}

func TestPostgresGetTestPrefersIDOverRefKey(t *testing.T) {
	store := openPostgresBootStore(t, postgresBootTestURL(t, "get_test_id_first"))
	defer closePostgresStore(t, store)
	assertGetTestPrefersIDOverRefKey(t, store.SQLiteStore)
}

// TestPostgresRestartAtBaselineLeavesAMissingIndexPending: a restart at the
// baseline issues no DDL, so an index dropped by hand is not rebuilt; the
// schema status reports it and the online builder does not start.
func TestPostgresRestartAtBaselineLeavesAMissingIndexPending(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "online_drift")
	closePostgresStore(t, openPostgresBootStore(t, scopedURL))
	const name = "idx_tests_status_start_time"
	if _, err := openRawPostgres(t, scopedURL).Exec(`DROP INDEX ` + name); err != nil {
		t.Fatal(err)
	}
	store := openPostgresBootStore(t, scopedURL)
	defer closePostgresStore(t, store)
	if got := pendingIndexNames(t, store); !slices.Equal(got, []string{"create:" + name}) {
		t.Fatalf("pending indexes after the restart = %v", got)
	}
	store.onlineSchema.mu.Lock()
	started := store.onlineSchema.cancel != nil
	store.onlineSchema.mu.Unlock()
	if started {
		t.Fatal("a restart at the baseline started the online builder")
	}
}
