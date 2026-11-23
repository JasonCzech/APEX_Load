//go:build postgres_integration

package storage

import (
	"os"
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
