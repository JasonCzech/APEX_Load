//go:build postgres_integration

package storage

import (
	"math/rand"
	"testing"
	"time"
)

// A schedule update that points last_run_test_id at a run must key-share the
// run before it locks the schedule row. Run writers lock the run and then its
// parent schedule (occurrence reconciliation on status changes, saves and
// deletes); the schedule update used to hold the schedule row while its
// foreign-key check waited for the run, which deadlocked with them.
func TestPostgresScheduleUpdateKeySharesLastRunBeforeLockingTheSchedule(t *testing.T) {
	store := openRaceStore(t, "race_schedrun")
	s := store.SQLiteStore
	const project = "sched-run"
	ops := map[string]func(*rand.Rand) error{}
	for _, op := range projectDeleteStressOps(s, project) {
		ops[op.name] = op.run
	}
	seed := rand.New(rand.NewSource(1))
	for _, name := range []string{"saveProject", "saveScriptEach", "saveScenarioPlain", "saveRunEach"} {
		if err := ops[name](seed); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	scenario, schedule, run := project+"-sc1", project+"-sch1", project+"-t1"
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.SaveScenarioSchedule(&ScenarioSchedule{ID: schedule, ScenarioID: scenario, ProjectID: project, Name: "n", CronExpr: "0 * * * *", Timezone: "UTC", Enabled: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}
	current, err := s.GetScenarioSchedule(schedule)
	if err != nil || current == nil {
		t.Fatalf("load schedule: %v %+v", err, current)
	}

	// A run writer holds the run's row, as a status change or delete does
	// before it reconciles the run's schedule occurrence.
	writer, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	var locked string
	if err := writer.QueryRow(`SELECT id FROM tests WHERE id = ? FOR UPDATE`, run).Scan(&locked); err != nil {
		t.Fatalf("lock the run: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		expected := current.Revision
		current.Revision++
		current.LastRunTestID = run
		current.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
		_, err := s.UpdateScenarioScheduleIfRevision(current, expected)
		done <- err
	}()
	// The schedule update now waits for the run, and must hold no schedule
	// row while it does.
	waitForLockWaiters(t, store, 1)
	if _, err := writer.Exec(`SET LOCAL lock_timeout = '5s'`); err != nil {
		t.Fatal(err)
	}
	if err := writer.QueryRow(`SELECT id FROM scenario_schedules WHERE id = ? FOR UPDATE`, schedule).Scan(&locked); err != nil {
		t.Fatalf("the run writer could not lock the schedule while the schedule update waited for the run: %v", err)
	}
	if err := writer.Commit(); err != nil {
		t.Fatalf("commit the run writer: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("schedule update: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the schedule update did not finish after the run writer committed")
	}
	after, err := s.GetScenarioSchedule(schedule)
	if err != nil || after == nil || after.LastRunTestID != run {
		t.Fatalf("schedule after update: %v %+v", err, after)
	}
}
