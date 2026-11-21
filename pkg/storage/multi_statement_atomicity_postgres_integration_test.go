//go:build postgres_integration

package storage

import (
	"os"
	"testing"
)

func postgresFailpoint(t *testing.T, store *SQLiteStore, table, kind string) func() {
	t.Helper()
	name := "failpoint_" + table
	if _, err := store.db.Exec(`CREATE OR REPLACE FUNCTION ` + name + `() RETURNS TRIGGER AS $body$BEGIN RAISE EXCEPTION 'failpoint'; END;$body$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("install failpoint function on %s: %v", table, err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER ` + name + ` BEFORE ` + kind + ` ON ` + table + ` FOR EACH STATEMENT EXECUTE FUNCTION ` + name + `()`); err != nil {
		t.Fatalf("install failpoint trigger on %s: %v", table, err)
	}
	return func() {
		if _, err := store.db.Exec(`DROP TRIGGER ` + name + ` ON ` + table); err != nil {
			t.Fatalf("remove failpoint on %s: %v", table, err)
		}
	}
}

func openPostgresListScopeStore(t *testing.T, label string) *SQLiteStore {
	t.Helper()
	databaseURL := os.Getenv("APEXLOAD_TEST_POSTGRES_URL")
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	store, err := NewPostgresStore(postgresIsolatedSchema(t, databaseURL, label), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store.SQLiteStore
}

func TestPostgresListFunctionsRejectEmptyProjectID(t *testing.T) {
	assertListFunctionsRejectEmptyProjectID(t, openPostgresListScopeStore(t, "list_scope"))
}

func TestPostgresListProjectScopeReadsEveryProjectOrOne(t *testing.T) {
	assertListProjectScopeReadsEveryProjectOrOne(t, openPostgresListScopeStore(t, "list_scope_rows"))
}

func TestPostgresStorageWritesRejectAllProjectsProjectID(t *testing.T) {
	assertStorageWritesRejectAllProjectsProjectID(t, openPostgresListScopeStore(t, "sentinel_writes"))
}

func TestPostgresDeleteAuditEventsBeforeIsAtomic(t *testing.T) {
	assertDeleteAuditEventsBeforeIsAtomic(t, openPostgresListScopeStore(t, "audit_prune"), postgresFailpoint)
}

func TestPostgresClaimConfluencePublicationLeavesNoRowWhenClaimFails(t *testing.T) {
	assertClaimConfluencePublicationLeavesNoRowWhenClaimFails(t, openPostgresListScopeStore(t, "confluence_claim"), postgresFailpoint)
}
