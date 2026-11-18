//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The bound values column round-trips on PostgreSQL, and a database opened
// before it existed (schema v91) gains it on the next open.
func TestPostgresSecretBoundValuesMigrationAndRoundTrip(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if url == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schema := fmt.Sprintf("apexload_secret_bound_values_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quotePostgresIdentifier(schema)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+quotePostgresIdentifier(schema)+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	scopedURL := postgresIntegrationURLWithSearchPath(t, url, schema)
	first, err := NewPostgresStore(scopedURL, StoreConnectionOptions{MaxOpenConns: 4}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the pre-v92 shape: the column is absent.
	for _, table := range []string{"project_secrets", "project_secret_provider_metadata", "application_secrets", "application_secret_provider_metadata"} {
		if _, err := admin.ExecContext(ctx, "ALTER TABLE "+quotePostgresIdentifier(schema)+"."+table+" DROP COLUMN bound_values_json"); err != nil {
			t.Fatal(err)
		}
	}
	first.Close()
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{MaxOpenConns: 4}, false)
	if err != nil {
		t.Fatalf("reopen a database without the bound values column: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	seedBoundValuesStore(t, store.SQLiteStore)
	exerciseSecretCipherBoundValues(t, store.SQLiteStore)
	exerciseSecretMetadataBoundValues(t, store.SQLiteStore)
}
