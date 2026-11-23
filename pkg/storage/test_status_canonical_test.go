package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteCanonicalTestStatuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "canonical-status.db")
	checkCanonicalTestStatuses(t, func() *SQLiteStore {
		store, err := NewSQLiteStore(path)
		if err != nil {
			t.Fatal(err)
		}
		return store
	})
}

func readTestStatus(t *testing.T, store *SQLiteStore, id string) sql.NullString {
	t.Helper()
	var status sql.NullString
	if err := store.db.QueryRow(`SELECT status FROM tests WHERE id = ?`, id).Scan(&status); err != nil {
		t.Fatalf("read status of %s: %v", id, err)
	}
	return status
}

// checkCanonicalTestStatuses checks that write paths store upper-case trimmed
// statuses, so the plain comparisons that replaced UPPER(TRIM(...)) scans see
// the rows they should. open returns a new store.
func checkCanonicalTestStatuses(t *testing.T, open func() *SQLiteStore) {
	t.Helper()
	store := open()
	now := time.Now().UTC()
	for _, id := range []string{"saved", "updated", "guarded", "legacy-running", "legacy-paused", "legacy-complete", "legacy-null"} {
		if err := store.SaveTest(&TestRecord{ID: id, Name: id, Status: " queued ", ProjectID: DefaultProjectID, StartTime: now}); err != nil {
			t.Fatalf("save %s: %v", id, err)
		}
	}
	if got := readTestStatus(t, store, "saved"); got.String != "QUEUED" {
		t.Fatalf("SaveTest stored status %q, want QUEUED", got.String)
	}
	if err := store.UpdateTestStatus("updated", "running ", nil, ""); err != nil {
		t.Fatal(err)
	}
	if got := readTestStatus(t, store, "updated"); got.String != "RUNNING" {
		t.Fatalf("UpdateTestStatus stored status %q, want RUNNING", got.String)
	}
	end := now.Add(time.Minute)
	if result, err := store.UpdateTestStatusIfActive("guarded", " failed", &end, "boom"); err != nil || result != TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActive = %q, %v", result, err)
	}
	if got := readTestStatus(t, store, "guarded"); got.String != "FAILED" {
		t.Fatalf("UpdateTestStatusIfActive stored status %q, want FAILED", got.String)
	}
	// The guard compares the stored status to the normalised target, so a
	// differently spelled repeat of the same terminal write still lands, and
	// a terminal row refuses a different target.
	if result, err := store.UpdateTestStatusIfActive("guarded", "failed", &end, "boom"); err != nil || result != TestStatusTransitionUpdated {
		t.Fatalf("repeated terminal write = %q, %v; want updated", result, err)
	}
	if result, err := store.UpdateTestStatusIfActive("guarded", "COMPLETE", &end, ""); err != nil || result != TestStatusTransitionFenced {
		t.Fatalf("terminal row moved to another status = %q, %v; want fenced", result, err)
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}
