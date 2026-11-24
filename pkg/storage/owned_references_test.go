package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// wp45ForeignKeys are the references data-model remediation WP4.5 declared
// in the baseline, with their delete action (owner-approved classification,
// 2026-11-23). The baseline reference test strips them from the frozen
// reference comparison (withoutIntendedObjectChange); the tests below check
// that a fresh database of each dialect enforces each one as declared.
var wp45ForeignKeys = []struct{ table, column, parent, onDelete string }{
	{table: "archive_finalization_jobs", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "archive_refresh_jobs", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "authoring_sessions", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "baseline_comparison_snapshots", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "capacity_reservations", column: "bound_test_id", parent: "tests", onDelete: "SET NULL"},
	{table: "capacity_reservations", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "correlation_rulesets", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "dashboard_definition_revisions", column: "definition_id", parent: "dashboard_definitions", onDelete: "CASCADE"},
	{table: "dashboard_definition_revisions", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "dashboard_definitions", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "entra_graph_refreshes", column: "user_id", parent: "users", onDelete: "CASCADE"},
	{table: "execution_plan_approvals", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "execution_plan_runs", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "execution_plan_schedule_occurrences", column: "approval_id", parent: "execution_plan_approvals", onDelete: "SET NULL"},
	{table: "execution_plan_schedule_occurrences", column: "plan_id", parent: "execution_plans", onDelete: "CASCADE"},
	{table: "execution_plan_schedule_occurrences", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "execution_plan_schedules", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "execution_plan_schedules", column: "release_id", parent: "releases", onDelete: "NO ACTION"},
	{table: "execution_plans", column: "application_id", parent: "applications", onDelete: "NO ACTION"},
	{table: "execution_plans", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "execution_plans", column: "release_id", parent: "releases", onDelete: "NO ACTION"},
	{table: "execution_plans", column: "timeslot_id", parent: "capacity_reservations", onDelete: "NO ACTION"},
	{table: "external_result_imports", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "external_result_imports", column: "release_id", parent: "releases", onDelete: "NO ACTION"},
	{table: "external_result_imports", column: "scenario_id", parent: "scenarios", onDelete: "SET NULL"},
	{table: "fleet_pool_members", column: "pool_id", parent: "fleet_pools", onDelete: "CASCADE"},
	{table: "generator_metadata", column: "fleet_pool_id", parent: "fleet_pools", onDelete: "SET NULL"},
	{table: "github_script_links", column: "script_id", parent: "scripts", onDelete: "CASCADE"},
	{table: "github_sync_jobs", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "grafana_dashboard_snapshots", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "grafana_dashboards", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "grafana_import_sessions", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "live_table_finalizations", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "live_table_finalizations", column: "table_id", parent: "live_tables", onDelete: "CASCADE"},
	{table: "live_table_journal", column: "table_id", parent: "live_tables", onDelete: "CASCADE"},
	{table: "live_tables", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "live_tables", column: "test_id", parent: "tests", onDelete: "CASCADE"},
	{table: "monitoring_collectors", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "object_repositories", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "powerbi_publishes", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "powerbi_publishes", column: "test_id", parent: "tests", onDelete: "CASCADE"},
	{table: "project_live_table_attachments", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "project_live_table_instances", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "provisioning_events", column: "request_id", parent: "provisioning_requests", onDelete: "CASCADE"},
	{table: "provisioning_requests", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "release_sla_waivers", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "reusable_blocks", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "scenario_comparison_policies", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "scenario_data_pool_bindings", column: "project_table_id", parent: "project_live_tables", onDelete: "CASCADE"},
	{table: "scenario_drafts", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "scenario_drafts", column: "scenario_id", parent: "scenarios", onDelete: "CASCADE"},
	{table: "scenario_schedule_approvals", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "scenario_schedule_approvals", column: "scenario_id", parent: "scenarios", onDelete: "CASCADE"},
	{table: "scenario_schedule_occurrences", column: "approval_id", parent: "scenario_schedule_approvals", onDelete: "SET NULL"},
	{table: "scenario_schedule_occurrences", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "scenario_schedule_occurrences", column: "scenario_id", parent: "scenarios", onDelete: "CASCADE"},
	{table: "scenario_schedules", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "scenario_schedules", column: "timeslot_id", parent: "capacity_reservations", onDelete: "NO ACTION"},
	{table: "script_recordings", column: "project_id", parent: "projects", onDelete: "CASCADE"},
	{table: "script_recordings", column: "script_id", parent: "scripts", onDelete: "CASCADE"},
	{table: "tests", column: "timeslot_id", parent: "capacity_reservations", onDelete: "SET NULL"},
	{table: "usage_accounting_snapshots", column: "project_id", parent: "projects", onDelete: "CASCADE"},
}

// wp45AddedIndexes are the indexes WP4.5 added so that every new key's child
// column leads an index (lint L1).
var wp45AddedIndexes = []struct{ table, index string }{
	{table: "entra_graph_refreshes", index: "idx_entra_graph_refreshes_user_id"},
	{table: "execution_plan_schedule_occurrences", index: "idx_execution_plan_schedule_occurrences_approval_id"},
	{table: "execution_plan_schedule_occurrences", index: "idx_execution_plan_schedule_occurrences_plan_id"},
	{table: "execution_plan_schedules", index: "idx_execution_plan_schedules_release_id"},
	{table: "execution_plans", index: "idx_execution_plans_application_id"},
	{table: "execution_plans", index: "idx_execution_plans_release_id"},
	{table: "execution_plans", index: "idx_execution_plans_timeslot_id"},
	{table: "external_result_imports", index: "idx_external_result_imports_release_id"},
	{table: "external_result_imports", index: "idx_external_result_imports_scenario_id"},
	{table: "scenario_data_pool_bindings", index: "idx_scenario_data_pool_bindings_project_table_id"},
	{table: "scenario_drafts", index: "idx_scenario_drafts_scenario_id"},
	{table: "scenario_schedule_approvals", index: "idx_scenario_schedule_approvals_scenario_id"},
	{table: "scenario_schedule_occurrences", index: "idx_scenario_schedule_occurrences_approval_id"},
	{table: "scenario_schedule_occurrences", index: "idx_scenario_schedule_occurrences_scenario_id"},
	{table: "scenario_schedules", index: "idx_scenario_schedules_timeslot_id"},
	{table: "script_recordings", index: "idx_script_recordings_project_id"},
}

// seedReferenceProjects stores the named projects: since WP4.5 a project-
// owned row's project_id references projects.
func seedReferenceProjects(t testing.TB, s *SQLiteStore, ids ...string) {
	t.Helper()
	now := time.Now().UTC()
	for _, id := range ids {
		if id == DefaultProjectID {
			continue
		}
		if err := s.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("SaveProject(%s): %v", id, err)
		}
	}
}

// seedReferenceReservation stores a pending capacity reservation, for tests
// whose run, schedule or plan names a timeslot: since WP4.5 the pointer
// references capacity_reservations.
func seedReferenceReservation(t testing.TB, s *SQLiteStore, id, projectID string) {
	t.Helper()
	now := time.Now().UTC()
	if err := s.SaveCapacityReservation(&CapacityReservation{ID: id, ProjectID: projectID, StartAt: now, EndAt: now.Add(time.Hour), ApprovalState: "pending"}); err != nil {
		t.Fatalf("SaveCapacityReservation(%s): %v", id, err)
	}
}

// TestUpgradedSchemaEnforcesEveryDeclaredForeignKey: a fresh database holds
// every foreign key the schema declares, with its declared delete action and
// validated, and the WP4.5 keys are among them.
func TestUpgradedSchemaEnforcesEveryDeclaredForeignKey(t *testing.T) {
	testSchemaEnforcesEveryDeclaredForeignKey(t, openSchemaLintSQLiteStore(t))
}

func testSchemaEnforcesEveryDeclaredForeignKey(t *testing.T, s *SQLiteStore) {
	t.Helper()
	catalog, err := s.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	specs, err := postgresForeignKeySpecs()
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]postgresForeignKeySpec{}
	for _, spec := range specs {
		declared[spec.table+"."+spec.column] = spec
		table := catalog.Table(spec.table)
		if table == nil {
			t.Errorf("table %s of a declared foreign key is missing", spec.table)
			continue
		}
		want := spec.onDelete
		if want == "" {
			want = "NO ACTION"
		}
		found := false
		for _, key := range table.ForeignKeys {
			if len(key.Columns) != 1 || key.Columns[0] != spec.column {
				continue
			}
			found = true
			if key.ParentTable != spec.references || len(key.ParentColumns) != 1 || key.ParentColumns[0] != spec.refColumn {
				t.Errorf("%s.%s references %s(%v), want %s(%s)", spec.table, spec.column, key.ParentTable, key.ParentColumns, spec.references, spec.refColumn)
			}
			if key.OnDelete != want {
				t.Errorf("%s.%s ON DELETE %s, want %s", spec.table, spec.column, key.OnDelete, want)
			}
			if key.NotValid || key.Deferrable {
				t.Errorf("%s.%s is not valid or deferrable: %+v", spec.table, spec.column, key)
			}
		}
		if !found {
			t.Errorf("%s.%s: the declared foreign key to %s is not in the database", spec.table, spec.column, spec.references)
		}
	}
	for _, key := range wp45ForeignKeys {
		spec, ok := declared[key.table+"."+key.column]
		action := spec.onDelete
		if action == "" {
			action = "NO ACTION"
		}
		if !ok || spec.references != key.parent || action != key.onDelete {
			t.Errorf("WP4.5 key %s.%s -> %s ON DELETE %s is not declared as approved (got %+v)", key.table, key.column, key.parent, key.onDelete, spec)
		}
	}
}

// seedTimeslotReferences stores a project, a scenario, a reservation and a
// schedule and an execution plan that both name the reservation as their
// timeslot.
func seedTimeslotReferences(t *testing.T, s *SQLiteStore) (reservationID string) {
	t.Helper()
	now := time.Now().UTC()
	if err := s.SaveProject(&Project{ID: "slot-project", Name: "Slots", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	script := &dsl.Script{ID: "slot-script", Name: "Slots", Protocol: "http", ProjectID: "slot-project"}
	if err := s.SaveScript(script); err != nil {
		t.Fatal(err)
	}
	scenario := &Scenario{ID: "slot-scenario", Name: "Slots", ProjectID: "slot-project", Duration: "1m", CreatedAt: now, UpdatedAt: now}
	if err := s.SaveScenario(scenario, []ScenarioScript{{ScriptID: script.ID, VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	reservation := &CapacityReservation{ID: "slot-1", ProjectID: "slot-project", StartAt: now.Add(-48 * time.Hour), EndAt: now.Add(-47 * time.Hour), ApprovalState: "pending"}
	if err := s.SaveCapacityReservation(reservation); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScenarioSchedule(&ScenarioSchedule{ID: "slot-schedule", ScenarioID: scenario.ID, ProjectID: "slot-project", Name: "Nightly", CronExpr: "0 1 * * *", Timezone: "UTC", TimeslotID: reservation.ID, Enabled: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	timeslot := reservation.ID
	if err := s.SaveExecutionPlan(&ExecutionPlan{ID: "slot-plan", ProjectID: "slot-project", Name: "Plan", RunMode: "sequential", TimeslotID: &timeslot, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return reservation.ID
}

// TestTimeslotReferencesRefuseReservationDelete: schedules and execution
// plans keep their timeslot with NO ACTION (owner decision 2026-11-23). The
// reservation delete answers ErrCapacityReservationReferenced, the database
// itself refuses a bare delete, and retention keeps an ended or rejected
// reservation while it is named. Once the schedule and plan drop it, the
// delete succeeds.
func TestTimeslotReferencesRefuseReservationDelete(t *testing.T) {
	testTimeslotReferencesRefuseReservationDelete(t, openTimeslotStore(t))
}

func testTimeslotReferencesRefuseReservationDelete(t *testing.T, s *SQLiteStore) {
	t.Helper()
	id := seedTimeslotReferences(t, s)
	if err := s.DeleteCapacityReservation(id); !errors.Is(err, ErrCapacityReservationReferenced) {
		t.Fatalf("DeleteCapacityReservation = %v, want ErrCapacityReservationReferenced", err)
	}
	if _, err := s.db.Exec(`DELETE FROM capacity_reservations WHERE id = ?`, id); err == nil || !isForeignKeyConstraintErr(err) {
		t.Fatalf("bare reservation delete = %v, want a foreign-key refusal", err)
	}
	// The reservation ended two days ago: retention leaves it while named.
	if pruned, err := s.DeleteCapacityReservationsEndedBefore(time.Now().UTC()); err != nil || pruned != 0 {
		t.Fatalf("DeleteCapacityReservationsEndedBefore = %d, %v; want 0, nil while a schedule and plan name it", pruned, err)
	}
	if _, err := s.UpdateCapacityReservationApprovalState(id, []string{"pending"}, "rejected", time.Now().UTC().Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if pruned, err := s.DeleteRejectedCapacityReservationsBefore(time.Now().UTC()); err != nil || pruned != 0 {
		t.Fatalf("DeleteRejectedCapacityReservationsBefore = %d, %v; want 0, nil while named", pruned, err)
	}
	if got, err := s.GetCapacityReservation(id); err != nil || got == nil {
		t.Fatalf("reservation after refused deletes = %v, %v; want it kept", got, err)
	}

	schedule, err := s.GetScenarioSchedule("slot-schedule")
	if err != nil || schedule == nil {
		t.Fatalf("GetScenarioSchedule = %v, %v", schedule, err)
	}
	schedule.TimeslotID = ""
	if err := s.SaveScenarioSchedule(schedule); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCapacityReservation(id); !errors.Is(err, ErrCapacityReservationReferenced) {
		t.Fatalf("DeleteCapacityReservation with the plan still naming it = %v, want ErrCapacityReservationReferenced", err)
	}
	plan, err := s.GetExecutionPlan("slot-plan")
	if err != nil || plan == nil {
		t.Fatalf("GetExecutionPlan = %v, %v", plan, err)
	}
	plan.TimeslotID = nil
	if err := s.SaveExecutionPlan(plan); err != nil {
		t.Fatal(err)
	}
	if pruned, err := s.DeleteRejectedCapacityReservationsBefore(time.Now().UTC()); err != nil || pruned != 1 {
		t.Fatalf("DeleteRejectedCapacityReservationsBefore once unreferenced = %d, %v; want 1, nil", pruned, err)
	}
}

// TestScheduleTimeslotMustBeTheSchedulesProjects: a scenario schedule may
// name only a reservation of its own project, on every write path (create,
// update, CAS and the schedule-with-approval write). Otherwise the NO ACTION
// key would let one project block another project's reservation and project
// deletes.
func TestScheduleTimeslotMustBeTheSchedulesProjects(t *testing.T) {
	testScheduleTimeslotMustBeTheSchedulesProjects(t, openTimeslotStore(t))
}

func testScheduleTimeslotMustBeTheSchedulesProjects(t *testing.T, s *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	seedReferenceProjects(t, s, "slot-a", "slot-b")
	script := &dsl.Script{ID: "slot-a-script", Name: "A", Protocol: "http", ProjectID: "slot-a"}
	if err := s.SaveScript(script); err != nil {
		t.Fatal(err)
	}
	scenario := &Scenario{ID: "slot-a-scenario", Name: "A", ProjectID: "slot-a", Duration: "1m", CreatedAt: now, UpdatedAt: now}
	if err := s.SaveScenario(scenario, []ScenarioScript{{ScriptID: script.ID, VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	seedReferenceReservation(t, s, "slot-of-b", "slot-b")
	seedReferenceReservation(t, s, "slot-of-a", "slot-a")
	schedule := func(id, slot string) *ScenarioSchedule {
		return &ScenarioSchedule{ID: id, ScenarioID: scenario.ID, ProjectID: "slot-a", Revision: 1, Name: id, CronExpr: "0 1 * * *", TimeslotID: slot, Enabled: true, CreatedAt: now, UpdatedAt: now}
	}
	for _, slot := range []string{"slot-of-b", "no-such-slot"} {
		if err := s.SaveScenarioSchedule(schedule("cross-save", slot)); !errors.Is(err, ErrScheduleTimeslotInvalid) {
			t.Errorf("SaveScenarioSchedule(%s) = %v, want ErrScheduleTimeslotInvalid", slot, err)
		}
		if _, err := s.CreateScenarioScheduleIfAbsent(schedule("cross-create", slot)); !errors.Is(err, ErrScheduleTimeslotInvalid) {
			t.Errorf("CreateScenarioScheduleIfAbsent(%s) = %v, want ErrScheduleTimeslotInvalid", slot, err)
		}
		withApproval := schedule("cross-approval", slot)
		withApproval.PendingApprovalID = "cross-approval-1"
		approval := &ScenarioScheduleApproval{ID: "cross-approval-1", ScheduleID: withApproval.ID, ScenarioID: scenario.ID, ProjectID: "slot-a", ScheduleRevision: 1, Policy: "manual", Status: "pending", RequestedAt: now, CreatedAt: now, UpdatedAt: now}
		if _, err := s.SaveScenarioScheduleWithApproval(withApproval, approval, 0); !errors.Is(err, ErrScheduleTimeslotInvalid) {
			t.Errorf("SaveScenarioScheduleWithApproval(%s) = %v, want ErrScheduleTimeslotInvalid", slot, err)
		}
	}
	own := schedule("own-slot", "slot-of-a")
	if _, err := s.CreateScenarioScheduleIfAbsent(own); err != nil {
		t.Fatalf("schedule naming its own project's reservation: %v", err)
	}
	moved := *own
	moved.TimeslotID = "slot-of-b"
	if _, err := s.UpdateScenarioScheduleIfRevision(&moved, own.Revision); !errors.Is(err, ErrScheduleTimeslotInvalid) {
		t.Errorf("UpdateScenarioScheduleIfRevision onto another project's slot = %v, want ErrScheduleTimeslotInvalid", err)
	}
	if err := s.DeleteCapacityReservation("slot-of-b"); err != nil {
		t.Errorf("project B cannot delete its own reservation: %v", err)
	}
	if err := s.DeleteProject("slot-b"); err != nil {
		t.Errorf("DeleteProject(slot-b) = %v", err)
	}
}

// TestScheduleUpdateKeepsUnchangedRejectedTimeslotAndClears: the timeslot
// check is about the reservation's existence and project, not its approval:
// a schedule whose own reservation was since rejected still updates with the
// timeslot unchanged (the sweep's CAS path), clearing the timeslot is
// accepted, and the reservation can then be deleted.
func TestScheduleUpdateKeepsUnchangedRejectedTimeslotAndClears(t *testing.T) {
	s := openTimeslotStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	seedReferenceProjects(t, s, "rejected-a")
	if err := s.SaveScript(&dsl.Script{ID: "rejected-script", Name: "A", Protocol: "http", ProjectID: "rejected-a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScenario(&Scenario{ID: "rejected-scenario", Name: "A", ProjectID: "rejected-a", Duration: "1m", CreatedAt: now, UpdatedAt: now},
		[]ScenarioScript{{ScriptID: "rejected-script", VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	seedReferenceReservation(t, s, "rejected-slot", "rejected-a")
	schedule := &ScenarioSchedule{ID: "rejected-sched", ScenarioID: "rejected-scenario", ProjectID: "rejected-a", Revision: 1, Name: "s", CronExpr: "0 1 * * *", TimeslotID: "rejected-slot", Enabled: true, CreatedAt: now, UpdatedAt: now}
	if created, err := s.CreateScenarioScheduleIfAbsent(schedule); err != nil || !created {
		t.Fatalf("create = %v, %v", created, err)
	}
	if changed, err := s.UpdateCapacityReservationApprovalState("rejected-slot", []string{"pending"}, "rejected", now.Add(time.Second)); err != nil || !changed {
		t.Fatalf("reject = %v, %v", changed, err)
	}
	next := *schedule
	next.Name = "renamed"
	if ok, err := s.UpdateScenarioScheduleIfRevision(&next, schedule.Revision); err != nil || !ok {
		t.Fatalf("update with unchanged rejected timeslot = %v, %v", ok, err)
	}
	cleared := next
	cleared.TimeslotID = ""
	if ok, err := s.UpdateScenarioScheduleIfRevision(&cleared, next.Revision); err != nil || !ok {
		t.Fatalf("update clearing the timeslot = %v, %v", ok, err)
	}
	if err := s.DeleteCapacityReservation("rejected-slot"); err != nil {
		t.Fatalf("delete the unlinked reservation: %v", err)
	}
}

// TestTimeslotPointerRefusesAMissingReservation: a schedule or plan cannot
// name a reservation that does not exist.
func TestTimeslotPointerRefusesAMissingReservation(t *testing.T) {
	testTimeslotPointerRefusesAMissingReservation(t, openTimeslotStore(t))
}

func testTimeslotPointerRefusesAMissingReservation(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedTimeslotReferences(t, s)
	schedule, err := s.GetScenarioSchedule("slot-schedule")
	if err != nil || schedule == nil {
		t.Fatalf("GetScenarioSchedule = %v, %v", schedule, err)
	}
	schedule.TimeslotID = "no-such-slot"
	if err := s.SaveScenarioSchedule(schedule); !errors.Is(err, ErrScheduleTimeslotInvalid) {
		t.Fatalf("SaveScenarioSchedule naming a missing timeslot = %v, want ErrScheduleTimeslotInvalid", err)
	}
	// The plan's API validates the slot (validateExecutionPlanTimeslot);
	// storage leaves it to the key.
	plan, err := s.GetExecutionPlan("slot-plan")
	if err != nil || plan == nil {
		t.Fatalf("GetExecutionPlan = %v, %v", plan, err)
	}
	missing := "no-such-slot"
	plan.TimeslotID = &missing
	if err := s.SaveExecutionPlan(plan); !isForeignKeyConstraintErr(err) || !errors.Is(err, ErrReferenceConflict) {
		t.Fatalf("SaveExecutionPlan naming a missing timeslot = %v, want a reference conflict", err)
	}
}

// TestEmptyPointersAreStoredAsNull: writers bind NULL, not ”, for an empty
// optional pointer, so the pointer's foreign key accepts the row and a
// read gives "" back.
func TestEmptyPointersAreStoredAsNull(t *testing.T) {
	testEmptyPointersAreStoredAsNull(t, openTimeslotStore(t))
}

func testEmptyPointersAreStoredAsNull(t *testing.T, s *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	if err := s.SaveProject(&Project{ID: "null-project", Name: "Nulls", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	script := &dsl.Script{ID: "null-script", Name: "Nulls", Protocol: "http", ProjectID: "null-project"}
	if err := s.SaveScript(script); err != nil {
		t.Fatal(err)
	}
	scenario := &Scenario{ID: "null-scenario", Name: "Nulls", ProjectID: "null-project", Duration: "1m", CreatedAt: now, UpdatedAt: now}
	if err := s.SaveScenario(scenario, []ScenarioScript{{ScriptID: script.ID, VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	empty := " "
	writes := []struct {
		name  string
		write func() error
	}{
		{"scenario schedule", func() error {
			return s.SaveScenarioSchedule(&ScenarioSchedule{ID: "null-schedule", ScenarioID: scenario.ID, ProjectID: "null-project", Name: "n", CronExpr: "0 1 * * *", Enabled: true, CreatedAt: now, UpdatedAt: now})
		}},
		{"scenario schedule occurrence", func() error {
			return s.SaveScenarioScheduleOccurrence(&ScenarioScheduleOccurrence{ID: "null-occurrence", ScheduleID: "null-schedule", ScenarioID: scenario.ID, ProjectID: "null-project", PlannedAt: now, Status: "skipped", CreatedAt: now, UpdatedAt: now})
		}},
		{"execution plan", func() error {
			return s.SaveExecutionPlan(&ExecutionPlan{ID: "null-plan", ProjectID: "null-project", Name: "n", RunMode: "sequential", TimeslotID: &empty, CreatedAt: now, UpdatedAt: now})
		}},
		{"execution plan schedule", func() error {
			return s.SaveExecutionPlanSchedule(&ExecutionPlanSchedule{ID: "null-plan-schedule", PlanID: "null-plan", ProjectID: "null-project", Name: "n", CronExpr: "0 1 * * *", Enabled: true, CreatedAt: now, UpdatedAt: now})
		}},
		{"external result import", func() error {
			_, err := s.CreateExternalResultImportIfAbsent(&ExternalResultImport{ID: "null-import", Provider: "jmeter", Name: "n", ProjectID: "null-project", CreatedAt: now})
			return err
		}},
		{"generator metadata", func() error {
			return s.SaveGeneratorMetadata(&GeneratorMetadata{GeneratorID: "null-generator", FleetPoolID: &empty})
		}},
		{"capacity reservation", func() error {
			return s.SaveCapacityReservation(&CapacityReservation{ID: "null-reservation", ProjectID: "null-project", StartAt: now, EndAt: now.Add(time.Hour), ApprovalState: "pending", BoundTestID: &empty})
		}},
	}
	for _, write := range writes {
		if err := write.write(); err != nil {
			t.Fatalf("%s with empty pointers: %v", write.name, err)
		}
	}
	for _, check := range []struct{ table, column, id string }{
		{"scenario_schedules", "timeslot_id", "null-schedule"},
		{"scenario_schedules", "pending_approval_id", "null-schedule"},
		{"scenario_schedule_occurrences", "approval_id", "null-occurrence"},
		{"execution_plans", "timeslot_id", "null-plan"},
		{"execution_plans", "application_id", "null-plan"},
		{"execution_plans", "release_id", "null-plan"},
		{"execution_plan_schedules", "release_id", "null-plan-schedule"},
		{"external_result_imports", "release_id", "null-import"},
		{"external_result_imports", "scenario_id", "null-import"},
		{"generator_metadata", "fleet_pool_id", "null-generator"},
		{"capacity_reservations", "bound_test_id", "null-reservation"},
	} {
		key := "id"
		if check.table == "generator_metadata" {
			key = "generator_id"
		}
		var nulls int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM `+check.table+` WHERE `+key+` = ? AND `+check.column+` IS NULL`, check.id).Scan(&nulls); err != nil {
			t.Fatal(err)
		}
		if nulls != 1 {
			t.Errorf("%s.%s of %s is not NULL", check.table, check.column, check.id)
		}
	}
	if got, err := s.GetScenarioSchedule("null-schedule"); err != nil || got == nil || got.TimeslotID != "" || got.PendingApprovalID != "" {
		t.Fatalf("schedule read back = %+v, %v; want empty pointers", got, err)
	}
}
