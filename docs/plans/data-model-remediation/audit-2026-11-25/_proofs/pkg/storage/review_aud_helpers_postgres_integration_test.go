//go:build postgres_integration

package storage

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// openAUDStore opens a PostgreSQL store on a fresh schema named aud_<label>_<n>
// (dropped afterwards). Its sessions carry their own application_name, so
// waitForLockWaiters counts only this store's lock waits.
func openAUDStore(t *testing.T, label string) *PostgresStore {
	t.Helper()
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("aud_%s_%d", label, time.Now().UnixNano())
	if _, err := admin.Exec("CREATE SCHEMA " + quotePostgresIdentifier(schema)); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	name := "race_" + schema
	if len(name) > 63 {
		name = name[:63]
	}
	query.Set("application_name", name)
	parsed.RawQuery = query.Encode()
	store, err := NewPostgresStore(parsed.String(), StoreConnectionOptions{}, false)
	if err != nil {
		_, _ = admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(schema) + " CASCADE")
		admin.Close()
		t.Fatalf("open PostgreSQL store: %v", err)
	}
	t.Cleanup(func() {
		_ = store.Close()
		if _, err := admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(schema) + " CASCADE"); err != nil {
			t.Errorf("drop %s: %v", schema, err)
		}
		admin.Close()
	})
	return store
}

func TestReviewAUDFilledDeletesPostgres(t *testing.T) {
	audRunFilledDeletes(t, func(t *testing.T, label string) *SQLiteStore {
		return openAUDStore(t, label).SQLiteStore
	})
}
