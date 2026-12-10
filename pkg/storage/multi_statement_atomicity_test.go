package storage

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// failpointInstaller makes every statement of the named kind ("DELETE" or
// "UPDATE") on table fail, and returns a func that removes the failpoint.
type failpointInstaller func(t *testing.T, store *SQLiteStore, table, kind string) (remove func())

func sqliteFailpoint(t *testing.T, store *SQLiteStore, table, kind string) func() {
	t.Helper()
	name := "failpoint_" + table
	if _, err := store.db.Exec(`CREATE TRIGGER ` + name + ` BEFORE ` + kind + ` ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'failpoint'); END`); err != nil {
		t.Fatalf("install failpoint on %s: %v", table, err)
	}
	return func() {
		if _, err := store.db.Exec(`DROP TRIGGER ` + name); err != nil {
			t.Fatalf("remove failpoint on %s: %v", table, err)
		}
	}
}

func TestDeleteAuditEventsBeforeIsAtomic(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "audit-prune.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertDeleteAuditEventsBeforeIsAtomic(t, store, sqliteFailpoint)
}

func assertDeleteAuditEventsBeforeIsAtomic(t *testing.T, store *SQLiteStore, failpoint failpointInstaller) {
	t.Helper()
	old := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	if err := store.SaveAuditEvent(&AuditEvent{ID: "prune-audit", Action: "script.create", ActorType: "user", ActorSubject: "user:a", ResourceType: "script", ResourceID: "s1", Status: "success", CreatedAt: old}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveObjectActivity(&ObjectActivityEvent{ID: "prune-activity", ProjectID: DefaultProjectID, ResourceType: "script", ResourceID: "s1", ResourceName: "S1", Action: "create", ActorType: "user", ActorSubject: "user:a", Status: "success", CreatedAt: old}); err != nil {
		t.Fatal(err)
	}
	countRows := func(table string) int {
		t.Helper()
		var n int
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	cutoff := time.Now().UTC().Add(-24 * time.Hour)

	remove := failpoint(t, store, "audit_events", "DELETE")
	if pruned, err := store.DeleteAuditEventsBefore(t.Context(), cutoff); err == nil {
		t.Fatalf("prune with failing audit delete = %d, nil; want an error", pruned)
	}
	if got := countRows("object_activity_events"); got != 1 {
		t.Fatalf("object activity rows after failed prune = %d, want 1 (rolled back with the audit delete)", got)
	}
	if got := countRows("audit_events"); got != 1 {
		t.Fatalf("audit rows after failed prune = %d, want 1", got)
	}
	remove()

	pruned, err := store.DeleteAuditEventsBefore(t.Context(), cutoff)
	if err != nil || pruned != 1 {
		t.Fatalf("prune = %d, %v; want 1 audit row", pruned, err)
	}
	if a, o := countRows("audit_events"), countRows("object_activity_events"); a != 0 || o != 0 {
		t.Fatalf("rows after prune: audit %d, activity %d; want 0 and 0", a, o)
	}
}

func TestClaimConfluencePublicationLeavesNoRowWhenClaimFails(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "confluence-claim.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertClaimConfluencePublicationLeavesNoRowWhenClaimFails(t, store, sqliteFailpoint)
}

func assertClaimConfluencePublicationLeavesNoRowWhenClaimFails(t *testing.T, store *SQLiteStore, failpoint failpointInstaller) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.SaveProject(&Project{ID: "claim-project", Name: "Claim", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&TestRecord{ID: "claim-run", ProjectID: "claim-project", Name: "Run", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}

	remove := failpoint(t, store, "confluence_publications", "UPDATE")
	if _, claimed, err := store.ClaimConfluencePublication("claim-run", "claim-project", "claim-connection", "editor", true); err == nil {
		t.Fatalf("claim with failing update = claimed %v, nil error; want an error", claimed)
	}
	if p, err := store.GetConfluencePublication("claim-run", "claim-connection"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("publication after failed claim = %#v, %v; want sql.ErrNoRows (no queued row left behind)", p, err)
	}
	if pending, err := store.ListPendingConfluencePublications(10); err != nil || len(pending) != 0 {
		t.Fatalf("pending publications after failed claim = %#v, %v; want none", pending, err)
	}
	remove()

	p, claimed, err := store.ClaimConfluencePublication("claim-run", "claim-project", "claim-connection", "editor", true)
	if err != nil || !claimed || p == nil || p.Status != "publishing" || p.Attempts != 1 {
		t.Fatalf("claim = %#v, %v, %v; want a publishing claim on attempt 1", p, claimed, err)
	}
	if _, claimed, err := store.ClaimConfluencePublication("claim-run", "claim-project", "claim-connection", "editor", true); err != nil || claimed {
		t.Fatalf("second claim = %v, %v; want not claimed", claimed, err)
	}
}
