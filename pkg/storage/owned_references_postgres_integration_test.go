//go:build postgres_integration

package storage

import (
	"testing"
	"time"
)

// The WP4.5 owned-reference tests on a freshly built PostgreSQL schema of
// their own. Run with:
//
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' go test -tags postgres_integration \
//		./pkg/storage -run 'DeclaredForeignKey|Timeslot|EmptyPointers'

func TestUpgradedSchemaEnforcesEveryDeclaredForeignKeyPostgres(t *testing.T) {
	testSchemaEnforcesEveryDeclaredForeignKey(t, openSchemaLintPostgresStore(t, "wp45_keys").SQLiteStore)
}

func TestTimeslotReferencesRefuseReservationDeletePostgres(t *testing.T) {
	testTimeslotReferencesRefuseReservationDelete(t, openSchemaLintPostgresStore(t, "wp45_timeslot_delete").SQLiteStore)
}

func TestTimeslotPointerRefusesAMissingReservationPostgres(t *testing.T) {
	testTimeslotPointerRefusesAMissingReservation(t, openSchemaLintPostgresStore(t, "wp45_timeslot_missing").SQLiteStore)
}

func TestEmptyPointersAreStoredAsNullPostgres(t *testing.T) {
	testEmptyPointersAreStoredAsNull(t, openSchemaLintPostgresStore(t, "wp45_empty_pointers").SQLiteStore)
}

func TestScheduleTimeslotMustBeTheSchedulesProjectsPostgres(t *testing.T) {
	testScheduleTimeslotMustBeTheSchedulesProjects(t, openSchemaLintPostgresStore(t, "wp45_cross_slot").SQLiteStore)
}

// TestPostgresScheduleTimeslotBindDoesNotDeadlockRunDelete: the schedule bind
// key-shares its timeslot's reservation before it locks the scenario row.
// Run delete locks the run's reservations FOR UPDATE and then the auto
// scenario FOR UPDATE, so a bind holding the scenario while waiting for the
// reservation would deadlock with it.
func TestPostgresScheduleTimeslotBindDoesNotDeadlockRunDelete(t *testing.T) {
	store := openRaceStore(t, "wp45_slot_order")
	const projectID = "wp45-slot-order"
	scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, projectID)
	run := scriptsOnlyRun("wp45-slot-order-1", "Raced", projectID, scriptID)
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	bound := run.ID
	if err := store.SaveCapacityReservation(&CapacityReservation{ID: "wp45-slot", ProjectID: projectID, StartAt: start, EndAt: start.Add(time.Hour), BoundTestID: &bound}); err != nil {
		t.Fatal(err)
	}
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	// The bind's first locks, in its order: the project, then the
	// reservation. Run delete then waits for the reservation, before it
	// reaches the scenario the bind locks next.
	if err := keyShareOwningProjectFirst(tx, projectID); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := tx.QueryRow(`SELECT id FROM capacity_reservations WHERE id = ? FOR KEY SHARE`, "wp45-slot").Scan(&id); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- store.DeleteTest(run.ID) }()
	waitForLockWaiters(t, store, 1)
	now := time.Now().UTC()
	bindErr := bindScenarioScheduleParent(tx, &ScenarioSchedule{ID: "wp45-slot-sched", ScenarioID: run.ScenarioID, ProjectID: projectID,
		Name: "s", CronExpr: "0 * * * *", TimeslotID: "wp45-slot", Enabled: true, CreatedAt: now, UpdatedAt: now})
	_ = tx.Rollback()
	var deleteErr error
	select {
	case deleteErr = <-deleted:
	case <-time.After(20 * time.Second):
		t.Fatal("DeleteTest did not finish")
	}
	if bindErr != nil || deleteErr != nil {
		t.Fatalf("schedule bind = %v, DeleteTest = %v; want neither to fail", bindErr, deleteErr)
	}
}

// TestPostgresPlanApprovalSaveDoesNotDeadlockProjectDelete: an approval save
// on the store itself runs in a transaction that key-shares the project
// first, so with project delete holding the project and deleting the plans,
// the save waits instead of holding the plan's key share (PostgreSQL checks
// the plan_id key before the project_id key).
func TestPostgresPlanApprovalSaveDoesNotDeadlockProjectDelete(t *testing.T) {
	store := openRaceStore(t, "wp45_plan_approval")
	const projectID = "wp45-plan-approval"
	seedReferenceProjects(t, store.SQLiteStore, projectID)
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.SaveExecutionPlan(&ExecutionPlan{ID: "wp45-plan", ProjectID: projectID, Name: "p", RunMode: "sequential", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	// Project delete's first lock, then (below) its plan delete.
	if _, err := tx.Exec(`SELECT id FROM projects WHERE id = ? FOR UPDATE`, projectID); err != nil {
		t.Fatal(err)
	}
	saved := make(chan error, 1)
	go func() {
		saved <- store.SaveExecutionPlanApproval(&ExecutionPlanApproval{ID: "wp45-approval", PlanID: "wp45-plan", Policy: "manual", Status: "pending", RequestedAt: now, CreatedAt: now, UpdatedAt: now})
	}()
	waitForLockWaiters(t, store, 1)
	_, deleteErr := tx.Exec(`DELETE FROM execution_plans WHERE project_id = ?`, projectID)
	_ = tx.Rollback()
	var saveErr error
	select {
	case saveErr = <-saved:
	case <-time.After(20 * time.Second):
		t.Fatal("approval save did not finish")
	}
	if deleteErr != nil || saveErr != nil {
		t.Fatalf("project-delete order = %v, approval save = %v; want no deadlock", deleteErr, saveErr)
	}
}

// TestPostgresScheduleBindDoesNotDeadlockProjectDelete: the schedule writer's
// parent bind key-shares the project before it locks the scenario row, so a
// project delete arriving between the bind and the insert waits for the
// writer instead of deadlocking with it (the insert's project_id key would
// otherwise wait on the delete while the writer holds the scenario).
func TestPostgresScheduleBindDoesNotDeadlockProjectDelete(t *testing.T) {
	store := openRaceStore(t, "wp45_sched_bind")
	const projectID = "wp45-sched-bind"
	now := time.Now().UTC().Truncate(time.Second)
	scriptID := seedScriptsOnlyProject(t, store.SQLiteStore, projectID)
	if err := store.SaveScenario(&Scenario{ID: "wp45-bind-scenario", Name: "s", Duration: "1m", CreatedAt: now},
		[]ScenarioScript{{ScriptID: scriptID, VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	schedule := &ScenarioSchedule{ID: "wp45-bind-schedule", ScenarioID: "wp45-bind-scenario", ProjectID: projectID,
		Name: "s", CronExpr: "* * * * *", Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := bindScenarioScheduleParent(tx, schedule); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- store.DeleteProject(projectID) }()
	waitForLockWaiters(t, store, 1)
	_, writeErr := tx.Exec(`INSERT INTO scenario_schedules (id, scenario_id, project_id, revision, name, cron_expr, enabled, created_at, updated_at) VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?)`,
		schedule.ID, schedule.ScenarioID, schedule.ProjectID, schedule.Name, schedule.CronExpr, true, now, now)
	if writeErr == nil {
		writeErr = tx.Commit()
	}
	var deleteErr error
	select {
	case deleteErr = <-deleted:
	case <-time.After(20 * time.Second):
		t.Fatal("project delete did not finish")
	}
	if writeErr != nil || deleteErr != nil {
		t.Fatalf("schedule write %v, project delete %v; want both to succeed in turn", writeErr, deleteErr)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM scenario_schedules WHERE id = ?`, schedule.ID); n != 0 {
		t.Fatal("the project's schedule outlived its project")
	}
}
