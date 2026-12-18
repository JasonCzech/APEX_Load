//go:build postgres_integration

package storage

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// A schedule create naming the auto scenario, racing the delete of its last
// run: its parent bind waits for the scenario row and then reports the race
// (ErrScenarioDeletedConcurrently, the handler's 409), not a scenario that
// "does not exist".
func TestPostgresScheduleCreateRacingTheAutoScenarioDeleteIsAConflict(t *testing.T) {
	store := openRaceStore(t, "sched_race")
	scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, "sched-race")
	run := scriptsOnlyRun("sched-race-1", "Raced", "sched-race", scriptID)
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	done := runDuringTheAutoScenarioDelete(t, store, func() error {
		_, err := store.CreateScenarioScheduleIfAbsent(&ScenarioSchedule{ID: "sched-race-schedule", ScenarioID: run.ScenarioID, ProjectID: "sched-race",
			Name: "s", CronExpr: "* * * * *", Enabled: true, CreatedAt: now, UpdatedAt: now})
		return err
	})
	if err := store.DeleteTest(run.ID); err != nil {
		t.Fatal(err)
	}
	var writeErr error
	select {
	case writeErr = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the write did not finish")
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM scenarios WHERE id = ?`, run.ScenarioID); n != 0 {
		t.Fatalf("setup: the auto scenario was kept (write err %v)", writeErr)
	}
	if !errors.Is(writeErr, ErrScenarioDeletedConcurrently) {
		t.Fatalf("schedule create = %v, want ErrScenarioDeletedConcurrently", writeErr)
	}
}

// DeleteProject against every writer that takes the scenario use lock (and
// the schedule-child writers, which take none): no deadlock, whichever
// arrives first. DeleteProject locks the project row, then deletes schedule
// occurrences, approvals and schedules, then scenario_scripts (whose
// trigger locks the scenarios), then drafts, plans, plan runs, reservations
// and imports, and the scenarios last. So a writer that locks the scenario
// before a draft, plan or receipt row uses its order; a reservation writer
// locks the project row first; a schedule-child writer locks no scenario.
// Each case holds a row DeleteProject reaches while the writer arrives.
func TestPostgresProjectDeleteDoesNotDeadlockWithScenarioFirstWriters(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(time.Hour)
	type writerCase struct {
		// blocker is the row the holder keeps locked: a plan row
		// (reached after the scenarios are locked) or the schedule row
		// (reached before).
		blocker string
		prepare func(t *testing.T, store *PostgresStore, projectID, scenarioID string, schedule *ScenarioSchedule) func() error
	}
	const planBlocker = `SELECT id FROM execution_plans WHERE id = 'projdel-blocker' FOR UPDATE`
	const scheduleBlocker = `SELECT id FROM scenario_schedules WHERE id = 'projdel-schedule' FOR UPDATE`
	for name, w := range map[string]writerCase{
		"draft update": {planBlocker, func(t *testing.T, store *PostgresStore, projectID, scenarioID string, _ *ScenarioSchedule) func() error {
			draft := &ScenarioDraft{ID: "projdel-draft", ProjectID: projectID, Name: "d", Document: "{}"}
			if err := store.CreateScenarioDraft(draft); err != nil {
				t.Fatal(err)
			}
			return func() error {
				draft.ScenarioID = scenarioID
				_, err := store.UpdateScenarioDraftIfRevision(draft, 1)
				return err
			}
		}},
		"execution plan CAS": {planBlocker, func(t *testing.T, store *PostgresStore, projectID, scenarioID string, _ *ScenarioSchedule) func() error {
			plan := &ExecutionPlan{ID: "projdel-plan-cas", ProjectID: projectID, Name: "p"}
			if _, err := store.CreateExecutionPlanIfAbsent(plan); err != nil {
				t.Fatal(err)
			}
			return func() error {
				plan.Entries = []ExecutionPlanEntry{{Order: 1, ScenarioID: scenarioID}}
				_, err := store.CompareAndSwapExecutionPlan(plan, 1)
				return err
			}
		}},
		"reservation update": {planBlocker, func(t *testing.T, store *PostgresStore, projectID, scenarioID string, _ *ScenarioSchedule) func() error {
			if err := store.SaveCapacityReservation(&CapacityReservation{ID: "projdel-slot", ProjectID: projectID, StartAt: start, EndAt: start.Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
			current, err := store.GetCapacityReservation("projdel-slot")
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				current.ScenarioID = &scenarioID
				return store.UpdateCapacityReservationDetails(current, false)
			}
		}},
		"occurrence create": {scheduleBlocker, func(t *testing.T, store *PostgresStore, _, _ string, schedule *ScenarioSchedule) func() error {
			return func() error {
				_, err := store.CreateScenarioScheduleOccurrenceIfAbsent(&ScenarioScheduleOccurrence{ID: "projdel-occurrence", ScheduleID: schedule.ID,
					PlannedAt: now, Status: "pending", CreatedAt: now, UpdatedAt: now})
				return err
			}
		}},
		"occurrence claim": {scheduleBlocker, func(t *testing.T, store *PostgresStore, _, _ string, schedule *ScenarioSchedule) func() error {
			return func() error {
				_, err := store.ClaimScenarioScheduleOccurrenceIfCurrent(&ScenarioScheduleOccurrence{ID: "projdel-occurrence-2", ScheduleID: schedule.ID,
					ScheduleRevision: schedule.Revision, PlannedAt: now.Add(time.Minute), Status: "pending", CreatedAt: now, UpdatedAt: now})
				return err
			}
		}},
		// Since WP4.5 scenario_schedules.project_id is a key, so the
		// schedule insert key-shares the project; the bind takes that lock
		// before the scenario row (keyShareOwningProjectFirst).
		"schedule create": {planBlocker, func(t *testing.T, store *PostgresStore, projectID, scenarioID string, _ *ScenarioSchedule) func() error {
			return func() error {
				_, err := store.CreateScenarioScheduleIfAbsent(&ScenarioSchedule{ID: "projdel-schedule-2", ScenarioID: scenarioID, ProjectID: projectID,
					Name: "s2", CronExpr: "* * * * *", Enabled: true, CreatedAt: now, UpdatedAt: now})
				return err
			}
		}},
		"execution plan schedule create": {planBlocker, func(t *testing.T, store *PostgresStore, projectID, _ string, _ *ScenarioSchedule) func() error {
			return func() error {
				_, err := store.CreateExecutionPlanScheduleIfAbsent(&ExecutionPlanSchedule{ID: "projdel-plan-schedule", PlanID: "projdel-blocker", ProjectID: projectID,
					Name: "ps", CronExpr: "* * * * *", Enabled: true, CreatedAt: now, UpdatedAt: now})
				return err
			}
		}},
		"approval save": {scheduleBlocker, func(t *testing.T, store *PostgresStore, _, _ string, schedule *ScenarioSchedule) func() error {
			return func() error {
				return store.SaveScenarioScheduleApproval(&ScenarioScheduleApproval{ID: "projdel-approval", ScheduleID: schedule.ID,
					Policy: "manual", Status: "pending", RequestedAt: now, CreatedAt: now, UpdatedAt: now})
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			store := openRaceStore(t, "projdel")
			const projectID = "projdel"
			scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, projectID)
			if err := store.SaveScenario(&Scenario{ID: "projdel-scenario", Name: "s", Duration: "1m", CreatedAt: now},
				[]ScenarioScript{{ScriptID: scriptID, VUsers: 1}}); err != nil {
				t.Fatal(err)
			}
			schedule := &ScenarioSchedule{ID: "projdel-schedule", ScenarioID: "projdel-scenario", ProjectID: projectID,
				Name: "s", CronExpr: "* * * * *", Enabled: true, CreatedAt: now, UpdatedAt: now}
			if err := store.SaveScenarioSchedule(schedule); err != nil {
				t.Fatal(err)
			}
			write := w.prepare(t, store, projectID, "projdel-scenario", schedule)
			if _, err := store.CreateExecutionPlanIfAbsent(&ExecutionPlan{ID: "projdel-blocker", ProjectID: projectID, Name: "b"}); err != nil {
				t.Fatal(err)
			}
			holder, err := store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holder.Rollback() }()
			var id string
			if err := holder.QueryRow(w.blocker).Scan(&id); err != nil {
				t.Fatal(err)
			}
			deleted := make(chan error, 1)
			go func() { deleted <- store.DeleteProject(projectID) }()
			waitForLockWaiters(t, store, 1)
			wrote := make(chan error, 1)
			go func() { wrote <- write() }()
			// The writer either waits on a lock too, or finishes on its own
			// (a claim whose schedule no longer qualifies writes nothing).
			writeDone, writeErr := false, error(nil)
			for deadline := time.Now().Add(10 * time.Second); !writeDone; {
				select {
				case writeErr = <-wrote:
					writeDone = true
					continue
				default:
				}
				if raceStoreLockWaiters(t, store) >= 2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the write neither waited nor finished")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err := holder.Rollback(); err != nil {
				t.Fatal(err)
			}
			var deleteErr error
			for pending := 1 + map[bool]int{false: 1, true: 0}[writeDone]; pending > 0; pending-- {
				select {
				case deleteErr = <-deleted:
				case writeErr = <-wrote:
				case <-time.After(20 * time.Second):
					t.Fatal("timed out")
				}
			}
			for _, err := range []error{deleteErr, writeErr} {
				if err != nil && strings.Contains(err.Error(), "deadlock") {
					t.Fatalf("deadlock: project delete %v, write %v", deleteErr, writeErr)
				}
			}
			if deleteErr != nil {
				t.Fatalf("project delete: %v", deleteErr)
			}
		})
	}
}

// A scenario created between the owner lookup and the scenario UPDATE must
// never be bound without first locking its project. Hold the optional slot
// to expose that gap deterministically on the old path.
func TestPostgresScheduleCannotBindLateScenario(t *testing.T) {
	store := openRaceStore(t, "sched_late")
	const project = "late-project"
	script := seedScriptsOnlyProject(t, store.SQLiteStore, project)
	start := time.Now().UTC().Add(time.Hour)
	if err := store.SaveCapacityReservation(&CapacityReservation{ID: "slot", ProjectID: project, StartAt: start, EndAt: start.Add(time.Hour), ApprovalState: "pending"}); err != nil {
		t.Fatal(err)
	}
	holder, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	var slot string
	if err := holder.QueryRow("SELECT id FROM capacity_reservations WHERE id = ? FOR UPDATE", "slot").Scan(&slot); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- store.SaveScenarioSchedule(&ScenarioSchedule{ID: "schedule", ScenarioID: "late", ProjectID: project, TimeslotID: slot, Name: "s", CronExpr: "0 * * * *", Timezone: "UTC"})
	}()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), `scenario "late" does not exist`) {
				t.Fatalf("schedule save = %v, want missing scenario", err)
			}
			return
		case <-deadline:
			t.Fatal("schedule save did not finish")
		case <-time.After(20 * time.Millisecond):
			if raceStoreLockWaiters(t, store) == 0 {
				continue
			}
			if err := store.SaveScenario(&Scenario{ID: "late", ProjectID: project, Name: "late", Duration: "1m"}, []ScenarioScript{{ScriptID: script, Name: "s", VUsers: 1}}); err != nil {
				t.Fatal(err)
			}
			if err := holder.Rollback(); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				t.Fatalf("schedule reached slot lock without a parent project, late save returned %v", err)
			case <-deadline:
				t.Fatal("schedule save remained blocked")
			}
		}
	}
}
