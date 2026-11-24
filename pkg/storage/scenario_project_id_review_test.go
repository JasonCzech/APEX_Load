package storage

import (
	"errors"
	"testing"
	"time"
)

// Placements of a zero-script scenario follow its
// stored project, and a write naming a project that does not exist fails
// cleanly on the FK/lock rather than writing a row.
func TestZeroScriptScenarioPlacementsFollowItsProject(t *testing.T) {
	store := newScenarioRevisionTestStore(t)
	seedScenarioProjectScripts(t, store, "wp42r-x", "wp42r-y")
	if err := store.SaveScenario(newScenarioProjectScenario("wp42r-empty", "wp42r-x"), nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	schedule := &ScenarioSchedule{ID: "wp42r-sched", ScenarioID: "wp42r-empty", Name: "nightly", CronExpr: "0 0 * * *", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveScenarioSchedule(schedule); err != nil {
		t.Fatalf("schedule on zero-script scenario: %v", err)
	}
	var scheduleProject string
	if err := store.db.QueryRow(`SELECT project_id FROM scenario_schedules WHERE id = ?`, "wp42r-sched").Scan(&scheduleProject); err != nil || scheduleProject != "wp42r-x" {
		t.Fatalf("schedule project = %q, %v; want wp42r-x", scheduleProject, err)
	}
	// A run of another project may not name it.
	run := &TestRecord{ID: "wp42r-run-y", Name: "Run", ProjectID: "wp42r-y", Status: "QUEUED", StartTime: now, ScenarioID: "wp42r-empty"}
	if err := store.SaveTest(run); err == nil {
		t.Fatal("a run of wp42r-y named wp42r-x's scenario")
	}
	// A new scenario naming a project that does not exist is refused.
	err := store.SaveScenario(newScenarioProjectScenario("wp42r-ghost", "wp42r-missing"), nil)
	if err == nil || !errors.Is(err, ErrOwnedProjectNotFound) {
		t.Fatalf("scenario in a missing project: %v", err)
	}
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM scenarios WHERE id = 'wp42r-ghost'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("ghost scenario rows = %d, %v", count, err)
	}
	// Deleting the project removes the schedule and the zero-script scenario.
	if err := store.DeleteProject("wp42r-x"); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM scenarios WHERE id = 'wp42r-empty'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("zero-script scenario after delete = %d, %v", count, err)
	}
}
