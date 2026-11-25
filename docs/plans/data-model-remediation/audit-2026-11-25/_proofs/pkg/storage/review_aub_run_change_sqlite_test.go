package storage

import (
	"testing"
	"time"
)

// Auditor B (WP5.4): TestRunChangeLogRecordsTimeslotSetNullCascade and
// TestRunChangeLogUpsertAndNullTransitions exist for PostgreSQL only. These
// run the same checks on SQLite, where the log is written by row triggers and
// the SET NULL is a foreign-key action.

func reviewAUBSeedRun(t *testing.T, s *SQLiteStore, id string) {
	t.Helper()
	if err := s.SaveTest(&TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: DefaultProjectID, StartTime: time.Now().UTC(), Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewAUBRunChangeLogRecordsTimeslotSetNullCascadeSQLite(t *testing.T) {
	s := openRunChangeLogSQLiteStore(t)
	reviewAUBSeedRun(t, s, "slot-0")
	now := time.Now().UTC()
	if _, err := s.db.Exec(`INSERT INTO capacity_reservations (id, project_id, start_at, end_at, approval_state, created_at, updated_at) VALUES (?, ?, ?, ?, 'pending', ?, ?)`,
		"res-1", DefaultProjectID, now, now.Add(time.Hour), now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE tests SET timeslot_id = 'res-1' WHERE id = ?`, "slot-0"); err != nil {
		t.Fatal(err)
	}
	before, _ := s.GetRunChangeHead()
	if _, err := s.db.Exec(`DELETE FROM capacity_reservations WHERE id = 'res-1'`); err != nil {
		t.Fatal(err)
	}
	var slot *string
	if err := s.db.QueryRow(`SELECT timeslot_id FROM tests WHERE id = 'slot-0'`).Scan(&slot); err != nil || slot != nil {
		t.Fatalf("timeslot_id after the reservation delete = %v (%v), want NULL", slot, err)
	}
	after, _ := s.GetRunChangeHead()
	changes, _ := s.ListRunChangesAfter(before.Revision, 10)
	if after.Revision != before.Revision+1 || len(changes) != 1 || changes[0].TestID != "slot-0" {
		t.Fatalf("SET NULL cascade not logged on SQLite: head %d->%d changes %+v", before.Revision, after.Revision, changes)
	}
}

func TestReviewAUBRunChangeLogUpsertAndNullTransitionsSQLite(t *testing.T) {
	s := openRunChangeLogSQLiteStore(t)
	reviewAUBSeedRun(t, s, "ups-0")
	step := func(label, stmt string, want int64) {
		t.Helper()
		before, _ := s.GetRunChangeHead()
		if _, err := s.db.Exec(stmt, "ups-0"); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		after, _ := s.GetRunChangeHead()
		if got := after.Revision - before.Revision; got != want {
			t.Errorf("%s: revision moved %d, want %d", label, got, want)
		}
	}
	step("set null", `UPDATE tests SET error = NULL WHERE id = ?`, 1)
	step("null to empty", `UPDATE tests SET error = '' WHERE id = ?`, 1)
	step("empty to empty", `UPDATE tests SET error = '' WHERE id = ?`, 0)
	step("upsert tracked", `INSERT INTO tests (id, name, status, project_id, start_time) SELECT id, 'renamed', status, project_id, start_time FROM tests WHERE id = ? ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name`, 1)
	step("upsert untracked", `INSERT INTO tests (id, name, status, project_id, start_time) SELECT id, name, status, project_id, start_time FROM tests WHERE id = ? ON CONFLICT (id) DO UPDATE SET telemetry_checkpoint_json = 'x'`, 0)
	step("delete", `DELETE FROM tests WHERE id = ?`, 1)
}
