package storage

import (
	"path/filepath"
	"testing"
)

// TestReviewAUCSQLiteForeignKeysOffIsAccepted: a database path that carries
// _pragma=foreign_keys(OFF) opens without complaint, and a run delete then
// leaves the rows its cascading keys were to remove (WP4.3 / WP4.6 removed
// the manual deletes).
func TestReviewAUCSQLiteForeignKeysOffIsAccepted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auc.db") + "?_pragma=foreign_keys(OFF)"
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("store refused the path (good): %v", err)
	}
	defer store.Close()
	var on int
	if err := store.db.QueryRow(`PRAGMA foreign_keys`).Scan(&on); err != nil {
		t.Fatal(err)
	}
	rows := reviewAUCPopulate(t, store)
	if err := store.DeleteTest(reviewAUCID(rows, "tests")); err != nil {
		t.Fatalf("delete: %v", err)
	}
	var leftovers []string
	for _, table := range []string{"test_history", "test_interval_summaries", "test_notes", "run_report_annotations", "run_report_verdicts", "run_notification_claims", "rca_auto_admissions", "test_telemetry_policy_segments"} {
		var n int
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE test_id = ?`, reviewAUCID(rows, "tests")).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			leftovers = append(leftovers, table)
		}
	}
	drift := store.SchemaDriftReport()
	if on == 0 && len(leftovers) > 0 {
		t.Errorf("PRAGMA foreign_keys = %d; the start accepted it and reported %d drift entries; after DeleteTest the run's rows remain in %v", on, len(drift), leftovers)
	}
}

// TestReviewAUCSQLiteRunChangeTriggerBodyDriftIsNotReported: the run change
// update trigger replaced by one that tracks a single column is not drift.
func TestReviewAUCSQLiteRunChangeTriggerBodyDriftIsNotReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auc.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`DROP TRIGGER apexload_run_change_update`,
		`CREATE TRIGGER apexload_run_change_update AFTER UPDATE OF ref_key ON tests BEGIN SELECT 1; END`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()
	store, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if drift := store.SchemaDriftReport(); len(drift) == 0 {
		t.Errorf("a run change trigger that logs nothing is not reported as drift")
	} else {
		t.Logf("drift: %v", drift)
	}
}
