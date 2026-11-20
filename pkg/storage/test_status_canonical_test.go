package storage

import (
	"database/sql"
	"errors"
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

func countLoadGeneratingTests(t *testing.T, store *SQLiteStore) int {
	t.Helper()
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	count, err := countExecutingTestsInTransaction(tx)
	if err != nil {
		t.Fatal(err)
	}
	return count
}

// checkCanonicalTestStatuses covers both halves of the canonical form: write
// paths store upper-case trimmed statuses, and the schema phase rewrites rows
// an older build left non-canonical, so the plain comparisons that replaced
// UPPER(TRIM(...)) scans see the same rows. open must return a new store on
// the same database each call.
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

	// Rows an older build wrote without normalising. Only "updated" counts as
	// load-generating until the schema phase runs: the scan is a plain
	// comparison now.
	for id, status := range map[string]any{"legacy-running": " running", "legacy-paused": "Paused ", "legacy-complete": "complete", "legacy-null": nil} {
		if _, err := store.db.Exec(`UPDATE tests SET status = ? WHERE id = ?`, status, id); err != nil {
			t.Fatal(err)
		}
	}
	if got := countLoadGeneratingTests(t, store); got != 1 {
		t.Fatalf("load-generating count before canonicalisation = %d, want 1", got)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store = open()
	defer store.Close()
	want := map[string]string{"saved": "QUEUED", "updated": "RUNNING", "guarded": "FAILED", "legacy-running": "RUNNING", "legacy-paused": "PAUSED", "legacy-complete": "COMPLETE"}
	for id, status := range want {
		if got := readTestStatus(t, store, id); got.String != status {
			t.Fatalf("status of %s after reopen = %q, want %q", id, got.String, status)
		}
	}
	if got := readTestStatus(t, store, "legacy-null"); got.Valid {
		t.Fatalf("NULL status became %q", got.String)
	}
	if got := countLoadGeneratingTests(t, store); got != 3 {
		t.Fatalf("load-generating count after canonicalisation = %d, want 3", got)
	}
	var found int
	if err := store.db.QueryRow(`SELECT 1 FROM tests WHERE status <> UPPER(TRIM(status)) LIMIT 1`).Scan(&found); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("non-canonical probe after reopen = %d, %v; want no rows", found, err)
	}
	// Already canonical: the phase is a no-op.
	if err := store.canonicalizeTestStatuses(); err != nil {
		t.Fatal(err)
	}
}
