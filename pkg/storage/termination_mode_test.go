package storage

import (
	"testing"
	"time"
)

func TestTerminationModeSQLiteDefaultsAcrossRestart(t *testing.T) {
	path := t.TempDir() + "/termination.db"
	s, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScenario(&Scenario{ID: "legacy", Name: "Legacy", Duration: "1m"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	legacy, _, err := s.GetScenario("legacy")
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Duration != "1m" {
		t.Fatalf("legacy=%+v", legacy)
	}
	if err := s.SaveScenario(&Scenario{ID: "finite", Name: "Finite", TerminationMode: "iterations"}, nil); err != nil {
		t.Fatal(err)
	}
	finite, _, err := s.GetScenario("finite")
	if err != nil || finite.TerminationMode != "iterations" || finite.Duration != "" {
		t.Fatalf("finite=%+v err=%v", finite, err)
	}
	checkTerminationModeColumnDefaults(t, s)
}

// checkTerminationModeColumnDefaults checks the baseline's column defaults:
// a scenario or run row written without a termination mode reads back as
// "duration".
func checkTerminationModeColumnDefaults(t *testing.T, s *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := s.db.Exec(`INSERT INTO scenarios (id, project_id, name, duration, created_at, updated_at) VALUES ('defaulted', 'unassigned', 'Defaulted', '1m', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	defaulted, _, err := s.GetScenario("defaulted")
	if err != nil || defaulted.TerminationMode != "duration" {
		t.Fatalf("scenario without a termination mode = %+v, %v; want duration", defaulted, err)
	}
	if _, err := s.db.Exec(`INSERT INTO tests (id, name, status, project_id, total_vusers, duration_ns, start_time, groups_json, runtime_settings_json, goal_config_json)
		VALUES ('defaulted-run', 'Defaulted', 'COMPLETE', ?, 1, ?, ?, '[]', '{}', '{}')`, DefaultProjectID, int64(time.Minute), now); err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := s.db.QueryRow(`SELECT termination_mode FROM tests WHERE id = 'defaulted-run'`).Scan(&mode); err != nil || mode != "duration" {
		t.Fatalf("run without a termination mode = %q, %v; want duration", mode, err)
	}
}
