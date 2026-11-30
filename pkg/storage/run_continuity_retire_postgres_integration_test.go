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

func TestPostgresTerminalTransitionRetiresContinuityCheckpoint(t *testing.T) {
	store := newContinuityRetirePostgresStore(t)
	checkTerminalTransitionRetiresContinuityCheckpoint(t, store)
	checkTerminalSaveRetiresRecoveryState(t, store)
	checkTerminalMetadataSaveLeavesRecoveryStateAlone(t, store)
}

func TestPostgresMaterializationStatusWriteReportsTheTransitionOnce(t *testing.T) {
	checkMaterializationStatusWriteReportsTheTransitionOnce(t, newContinuityRetirePostgresStore(t))
}

// newContinuityRetirePostgresStore is a store on a schema of its own, dropped
// when the test ends.
func newContinuityRetirePostgresStore(t *testing.T) *SQLiteStore {
	t.Helper()
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("apexload_continuity_retire_%d", time.Now().UnixNano())
	quoted := quotePostgresIdentifier(schema)
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+quoted); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer db.Close()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if _, err := db.ExecContext(cleanupCtx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	store, err := NewPostgresStore(postgresIntegrationURLWithSearchPath(t, databaseURL, schema), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Registered after the schema's drop, so it runs first.
	t.Cleanup(func() { _ = store.Close() })
	return store.SQLiteStore
}
