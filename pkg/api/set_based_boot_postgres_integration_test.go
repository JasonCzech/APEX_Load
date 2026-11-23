//go:build postgres_integration

package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// openSetBasedBootPostgres opens a store on a fresh PostgreSQL schema, dropped
// when the test ends.
func openSetBasedBootPostgres(t *testing.T) *storage.SQLiteStore {
	t.Helper()
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Fatal("APEXLOAD_TEST_POSTGRES_URL is required for the PostgreSQL set-based boot tests")
	}
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	// Generated letters, digits and underscores only.
	schema := fmt.Sprintf("set_based_boot_%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("invalid PostgreSQL integration URL")
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	query.Set("application_name", schema)
	parsed.RawQuery = query.Encode()
	store, err := storage.NewPostgresStore(parsed.String(), storage.StoreConnectionOptions{MaxOpenConns: 4}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store.SQLiteStore
}

func TestBootQueryCountIsIndependentOfRunCountPostgres(t *testing.T) {
	exerciseBootQueryCountIsIndependentOfRunCount(t, openSetBasedBootPostgres)
}

func TestScenarioLoadQueryCountIsIndependentOfScenarioCountPostgres(t *testing.T) {
	exerciseScenarioLoadQueryCount(t, openSetBasedBootPostgres)
}

func TestSetBasedBootAndReloadMatchPerRowReadsPostgres(t *testing.T) {
	exerciseSetBasedBootAndReloadMatchPerRowReads(t, openSetBasedBootPostgres(t))
}
