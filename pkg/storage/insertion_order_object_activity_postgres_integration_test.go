//go:build postgres_integration

package storage

import (
	"os"
	"strings"
	"testing"
)

// TestPostgresObjectActivityTiesListInInsertionOrder runs the shared object
// activity tie-order checks on a fresh schema, then upgrades a schema holding
// object activity from before insert_seq together with audit events that were
// never copied into object activity, some from before the audit insert_seq,
// which the first start backfills. The ownership fallback is the shared
// insertSeqTable path, covered for audit_events by
// TestPostgresAuditEventTiesListInInsertionOrder. Run with:
//
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' go test -tags postgres_integration \
//		./pkg/storage -run TestPostgresObjectActivityTiesListInInsertionOrder
func TestPostgresObjectActivityTiesListInInsertionOrder(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	t.Run("fresh", func(t *testing.T) {
		warnings := captureInsertSeqWarnings(t)
		store, err := NewPostgresStore(postgresIsolatedSchema(t, databaseURL, "activity_fresh"), StoreConnectionOptions{}, false)
		if err != nil {
			t.Fatalf("NewPostgresStore returned error: %v", err)
		}
		defer store.Close()
		if state, err := store.inspectPostgresInsertSeq(objectActivityTable); err != nil || !state.linked || state.sequenceOwner != state.tableOwner {
			t.Fatalf("fresh object activity sequence state = %+v (err=%v), want linked and owned by the table owner", state, err)
		}
		if got := warnings(); len(got) != 0 {
			t.Fatalf("fresh install logged insert_seq warnings: %+v", got)
		}
		checkObjectActivityTiesListInInsertionOrder(t, store.SQLiteStore)
	})
}
