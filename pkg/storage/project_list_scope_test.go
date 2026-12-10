package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// projectScopedListCalls is every project-filtered list function whose empty
// project id used to mean "all projects" (reference.md §9.3), plus the public
// wrappers that pass their project argument straight through to one of them.
func projectScopedListCalls(s *SQLiteStore) []struct {
	name string
	call func(projectID string) error
} {
	from := time.Now().UTC().Add(-time.Hour)
	to := from.Add(2 * time.Hour)
	ignore := func(_ any, err error) error { return err }
	return []struct {
		name string
		call func(projectID string) error
	}{
		{"ListReusableBlocks", func(p string) error { return ignore(s.ListReusableBlocks(p)) }},
		{"ListExecutionPlans", func(p string) error { return ignore(s.ListExecutionPlans(p, 0, 0)) }},
		{"ListCorrelationRulesets", func(p string) error { return ignore(s.ListCorrelationRulesets(p, 0, 0)) }},
		{"listAuthoringSessions", func(p string) error { return ignore(s.listAuthoringSessions(p, 0, 0)) }},
		{"ListCapacityReservations", func(p string) error { return ignore(s.ListCapacityReservations(p, 0, 0)) }},
		{"ListCapacityReservationsByTimeRange", func(p string) error { return ignore(s.ListCapacityReservationsByTimeRange(p, from, to)) }},
		{"ListTests", func(p string) error { return ignore(s.ListTests(p, nil)) }},
		{"ListTestsMentioningRuntimeText", func(p string) error { return ignore(s.ListTestsMentioningRuntimeText(p, []string{"needle"})) }},
		{"ListObjectRepositories", func(p string) error { return ignore(s.ListObjectRepositories(p, 0, 0)) }},
		{"ListScriptAuthoringSnapshots", func(p string) error { return ignore(s.ListScriptAuthoringSnapshots(p, nil)) }},
		{"ListMonitoringCollectors", func(p string) error { return ignore(s.ListMonitoringCollectors(p, 0, 0)) }},
		{"ListExecutionPlanScheduleOccurrencesByTimeRange", func(p string) error {
			return ignore(s.ListExecutionPlanScheduleOccurrencesByTimeRange(p, from, to))
		}},
		{"ListGitHubSyncJobs", func(p string) error { return ignore(s.ListGitHubSyncJobs(p, 10)) }},
		{"ListUsageAccountingSnapshots", func(p string) error { return ignore(s.ListUsageAccountingSnapshots(p, 10, 0)) }},
		{"ListGrafanaDashboards", func(p string) error { return ignore(s.ListGrafanaDashboards(p, 0, 0)) }},
		{"ListScenarioScheduleOccurrencesByTimeRange", func(p string) error {
			return ignore(s.ListScenarioScheduleOccurrencesByTimeRange(p, from, to))
		}},
		{"listDataPools", func(p string) error { return ignore(s.listDataPools(false, p)) }},
		{"ListElasticInspections", func(p string) error { return ignore(s.ListElasticInspections(p, "collector", 10)) }},
		{"ListDynatraceOperations", func(p string) error { return ignore(s.ListDynatraceOperations(p, "collector", 10)) }},
		{"listProviderInspections", func(p string) error {
			return ignore(s.listProviderInspections(p, "collector", "prometheus", 10))
		}},
		// Wrappers that forward the project argument unchanged.
		{"ListScripts", func(p string) error { return ignore(s.ListScripts(p, nil)) }},
		{"ListAuthoringSessions", func(p string) error { return ignore(s.ListAuthoringSessions(p)) }},
		{"ListAuthoringSessionsPage", func(p string) error { return ignore(s.ListAuthoringSessionsPage(p, 10, 0)) }},
		{"ListDataPoolEntries", func(p string) error { return ignore(s.ListDataPoolEntries(false, p)) }},
		{"ListPrometheusInspections", func(p string) error { return ignore(s.ListPrometheusInspections(p, "collector", 10)) }},
	}
}

func TestListFunctionsRejectEmptyProjectID(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "list-scope.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertListFunctionsRejectEmptyProjectID(t, store)
}

func assertListFunctionsRejectEmptyProjectID(t *testing.T, store *SQLiteStore) {
	t.Helper()
	calls := projectScopedListCalls(store)
	if got := len(calls); got != 25 {
		t.Fatalf("list call table has %d entries, want the 20 list functions and 5 wrappers", got)
	}
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			for _, empty := range []string{"", "   "} {
				if err := tc.call(empty); !errors.Is(err, ErrProjectScopeRequired) {
					t.Fatalf("%s(%q) error = %v, want ErrProjectScopeRequired", tc.name, empty, err)
				}
			}
			if err := tc.call(AllProjects); err != nil {
				t.Fatalf("%s(AllProjects) error = %v", tc.name, err)
			}
			if err := tc.call(DefaultProjectID); err != nil {
				t.Fatalf("%s(%q) error = %v", tc.name, DefaultProjectID, err)
			}
		})
	}
}

// TestStorageWritesRejectAllProjectsProjectID: the list sentinel can never be
// stored as a row's project, neither as a project itself (which would satisfy
// every foreign key and owned-project lock) nor in a table whose project_id
// has no foreign key.
func TestStorageWritesRejectAllProjectsProjectID(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "sentinel-writes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertStorageWritesRejectAllProjectsProjectID(t, store)
}

func assertStorageWritesRejectAllProjectsProjectID(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	for _, sentinel := range []string{AllProjects, " * "} {
		writes := []struct {
			name  string
			write func() error
		}{
			{"SaveProject", func() error {
				return store.SaveProject(&Project{ID: sentinel, Name: "all", CreatedAt: now, UpdatedAt: now})
			}},
			{"SaveCapacityReservation", func() error {
				return store.SaveCapacityReservation(&CapacityReservation{ID: "slot", ProjectID: sentinel, StartAt: now, EndAt: now.Add(time.Hour)})
			}},
			{"UpdateCapacityReservationDetails", func() error {
				return store.UpdateCapacityReservationDetails(&CapacityReservation{ID: "slot", ProjectID: sentinel, StartAt: now, EndAt: now.Add(time.Hour), UpdatedAt: now}, false)
			}},
			{"SaveExecutionPlan", func() error {
				return store.SaveExecutionPlan(&ExecutionPlan{ID: "plan", ProjectID: sentinel, Name: "p"})
			}},
			{"SaveUsageAccountingSnapshot", func() error {
				return store.SaveUsageAccountingSnapshot(&UsageAccountingSnapshot{ID: "usage", ProjectID: sentinel, PayloadJSON: "{}"})
			}},
			{"SaveAuthoringSession", func() error { return store.SaveAuthoringSession(&AuthoringSession{ID: "session", ProjectID: sentinel}) }},
			{"CreateAuthoringSession", func() error {
				_, err := store.CreateAuthoringSession(&AuthoringSession{ID: "session", ProjectID: sentinel})
				return err
			}},
			{"CompareAndSwapAuthoringSession", func() error {
				_, err := store.CompareAndSwapAuthoringSession(&AuthoringSession{ID: "session", ProjectID: sentinel}, now, "draft")
				return err
			}},
			{"SaveScenarioSchedule", func() error {
				return store.SaveScenarioSchedule(&ScenarioSchedule{ID: "schedule", ScenarioID: "scenario", ProjectID: sentinel, Name: "s", CronExpr: "0 1 * * *"})
			}},
			// Occurrences take their project from the parent schedule, which
			// refuses the sentinel here.
			{"SaveExecutionPlanSchedule", func() error {
				return store.SaveExecutionPlanSchedule(&ExecutionPlanSchedule{ID: "plan-schedule", PlanID: "plan", ProjectID: sentinel, Name: "s", CronExpr: "0 * * * *"})
			}},
			// Owned-project-lock writers refuse it before touching projects.
			{"CreateMonitoringCollector", func() error {
				return store.CreateMonitoringCollector(&MonitoringCollector{ID: "collector", ProjectID: sentinel, Name: "c"})
			}},
			{"SaveObjectRepository", func() error {
				return store.SaveObjectRepository(&ObjectRepository{ID: "repo", ProjectID: sentinel, Name: "r"})
			}},
		}
		for _, tc := range writes {
			if err := tc.write(); !errors.Is(err, ErrAllProjectsNotAProjectID) {
				t.Fatalf("%s(project %q) error = %v, want ErrAllProjectsNotAProjectID", tc.name, sentinel, err)
			}
		}
	}
	if reservations, err := store.ListCapacityReservations(AllProjects, 0, 0); err != nil || len(reservations) != 0 {
		t.Fatalf("reservations after refused writes = %#v, %v; want none", reservations, err)
	}
}

// TestListProjectScopeReadsEveryProjectOrOne pins the meaning of AllProjects
// and of an explicit id on the two occurrence windows, which used to turn an
// empty id into the default project (so no caller could read every project),
// and on ListTests, the boot loader's read.
func TestListProjectScopeReadsEveryProjectOrOne(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "list-scope-rows.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertListProjectScopeReadsEveryProjectOrOne(t, store)
}

func assertListProjectScopeReadsEveryProjectOrOne(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"scope-alpha", "scope-beta"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveTest(&TestRecord{ID: "scope-run-alpha", ProjectID: "scope-alpha", Name: "a", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&TestRecord{ID: "scope-run-beta", ProjectID: "scope-beta", Name: "b", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	script := &dsl.Script{ID: "scope-script", Name: "Scope", Protocol: "http", ProjectID: "scope-alpha"}
	if err := store.SaveScript(script); err != nil {
		t.Fatal(err)
	}
	scenario := &Scenario{ID: "scope-scenario", Name: "Scope", Duration: "5m", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveScenario(scenario, []ScenarioScript{{ScriptID: script.ID, VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	schedule := &ScenarioSchedule{ID: "scope-schedule", ScenarioID: scenario.ID, ProjectID: "scope-alpha", Name: "Nightly", CronExpr: "0 1 * * *", Timezone: "UTC", Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveScenarioSchedule(schedule); err != nil {
		t.Fatal(err)
	}
	planned := now.Add(30 * time.Minute)
	if err := store.SaveScenarioScheduleOccurrence(&ScenarioScheduleOccurrence{
		ID: "scope-occurrence", ScheduleID: schedule.ID, ScenarioID: scenario.ID, ProjectID: "scope-alpha",
		ScheduleRevision: schedule.Revision, PlannedAt: planned, Status: "pending", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	plan := &ExecutionPlan{ID: "scope-plan", ProjectID: "scope-alpha", Name: "Scope", RunMode: "sequential", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveExecutionPlan(plan); err != nil {
		t.Fatal(err)
	}
	planSchedule := &ExecutionPlanSchedule{ID: "scope-plan-schedule", PlanID: plan.ID, ProjectID: "scope-alpha", Name: "Scope", CronExpr: "0 * * * *", Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveExecutionPlanSchedule(planSchedule); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveExecutionPlanScheduleOccurrence(&ExecutionPlanScheduleOccurrence{
		ID: "scope-plan-occurrence", ScheduleID: planSchedule.ID, PlanID: plan.ID, ProjectID: "scope-alpha",
		PlannedAt: planned, Status: "pending", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	tests, err := store.ListTests(AllProjects, nil)
	if err != nil || len(tests) != 2 {
		t.Fatalf("ListTests(AllProjects) = %d rows, %v; want both projects' runs", len(tests), err)
	}
	tests, err = store.ListTests("scope-beta", nil)
	if err != nil || len(tests) != 1 || tests[0].ID != "scope-run-beta" {
		t.Fatalf("ListTests(scope-beta) = %#v, %v; want only scope-run-beta", tests, err)
	}

	from, to := now, now.Add(time.Hour)
	for _, tc := range []struct {
		projectID string
		want      int
	}{{AllProjects, 1}, {"scope-alpha", 1}, {DefaultProjectID, 0}, {"scope-beta", 0}} {
		occurrences, err := store.ListScenarioScheduleOccurrencesByTimeRange(tc.projectID, from, to)
		if err != nil || len(occurrences) != tc.want {
			t.Fatalf("ListScenarioScheduleOccurrencesByTimeRange(%q) = %d rows, %v; want %d", tc.projectID, len(occurrences), err, tc.want)
		}
		planOccurrences, err := store.ListExecutionPlanScheduleOccurrencesByTimeRange(tc.projectID, from, to)
		if err != nil || len(planOccurrences) != tc.want {
			t.Fatalf("ListExecutionPlanScheduleOccurrencesByTimeRange(%q) = %d rows, %v; want %d", tc.projectID, len(planOccurrences), err, tc.want)
		}
	}
}
