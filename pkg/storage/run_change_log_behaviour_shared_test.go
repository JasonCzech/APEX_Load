package storage

import (
	"testing"
	"time"
)

// Run change log behaviour shared by both dialects: on PostgreSQL the log is
// written by statement triggers and the SET NULL is an RI action UPDATE; on
// SQLite by row triggers and a foreign-key action.

func seedRunChangeRun(t *testing.T, s *SQLiteStore, id string) {
	t.Helper()
	if err := s.SaveTest(&TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: DefaultProjectID, StartTime: time.Now().UTC(), Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
}

// exerciseRunChangeLogRecordsTimeslotSetNullCascade: deleting a capacity
// reservation clears tests.timeslot_id through ON DELETE SET NULL, and that
// change is logged.
func exerciseRunChangeLogRecordsTimeslotSetNullCascade(t *testing.T, s *SQLiteStore) {
	t.Helper()
	const id = "slot-0"
	seedRunChangeRun(t, s, id)
	now := time.Now().UTC()
	if _, err := s.db.Exec(`INSERT INTO capacity_reservations (id, project_id, start_at, end_at, approval_state, created_at, updated_at) VALUES (?, ?, ?, ?, 'pending', ?, ?)`,
		"res-1", DefaultProjectID, now, now.Add(time.Hour), now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE tests SET timeslot_id = 'res-1' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	before, _ := s.GetRunChangeHead()
	if _, err := s.db.Exec(`DELETE FROM capacity_reservations WHERE id = 'res-1'`); err != nil {
		t.Fatal(err)
	}
	var slot *string
	if err := s.db.QueryRow(`SELECT timeslot_id FROM tests WHERE id = ?`, id).Scan(&slot); err != nil || slot != nil {
		t.Fatalf("timeslot_id after the reservation delete = %v (%v), want NULL", slot, err)
	}
	after, _ := s.GetRunChangeHead()
	changes, _ := s.ListRunChangesAfter(before.Revision, 10)
	if after.Revision != before.Revision+1 || len(changes) != 1 || changes[0].TestID != id {
		t.Fatalf("SET NULL cascade not logged: head %d->%d changes %+v", before.Revision, after.Revision, changes)
	}
}

// exerciseRunChangeLogUpsertAndNullTransitions: ON CONFLICT DO UPDATE of a
// tracked column logs; NULL -> ” logs; ” -> ” does not; an upsert that
// sets only an untracked column does not.
func exerciseRunChangeLogUpsertAndNullTransitions(t *testing.T, s *SQLiteStore) {
	t.Helper()
	const id = "ups-0"
	seedRunChangeRun(t, s, id)
	step := func(label, stmt string, want int64) {
		t.Helper()
		before, _ := s.GetRunChangeHead()
		if _, err := s.db.Exec(stmt, id); err != nil {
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

func TestRunChangeLogRecordsTimeslotSetNullCascadeSQLite(t *testing.T) {
	exerciseRunChangeLogRecordsTimeslotSetNullCascade(t, openRunChangeLogSQLiteStore(t))
}

func TestRunChangeLogUpsertAndNullTransitionsSQLite(t *testing.T) {
	exerciseRunChangeLogUpsertAndNullTransitions(t, openRunChangeLogSQLiteStore(t))
}
