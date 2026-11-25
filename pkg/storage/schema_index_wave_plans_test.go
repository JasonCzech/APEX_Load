package storage

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
)

// TestSchemaQueryPlans (data-model remediation WP2.5) asserts, on the seeded
// fixture, that every query the index wave serves reads its index, and does
// not sort where the index supplies the order. SQLite plans these the same at
// any volume, so the ordinary suite runs it on the small fixture; set
// APEXLOAD_SCALE_FIXTURE=M to run it at the size the exit check names. The
// PostgreSQL twin, TestSchemaQueryPlansPostgres
// (schema_index_wave_plans_postgres_integration_test.go), needs volume and
// skips unless the variable is set.
func TestSchemaQueryPlans(t *testing.T) {
	size, _, err := scalefixture.SizeFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	runSchemaQueryPlans(t, newSQLiteScaleFixture(t, size))
}

// schemaQueryPlanCase is one statement a store method runs, with the index
// its plan must read.
type schemaQueryPlanCase struct {
	name   string
	query  string
	args   []any
	index  string
	noSort bool
	// sqliteOnly marks a table the fixture leaves too small for a
	// PostgreSQL plan to mean anything; SQLite plans it the same at any
	// volume.
	sqliteOnly bool
	// postgresIndexes, when set, are the indexes PostgreSQL may read
	// instead of index, and postgresSorts says why PostgreSQL may sort
	// where SQLite reads the order from the index. Both record a cost-based
	// choice at fixture volume, not a missing index.
	postgresIndexes []string
	postgresSorts   string
	// postgresScans says why PostgreSQL cannot use the index for the
	// statement as written; the row is asserted on SQLite only.
	postgresScans string
	// postgresSubplanSorts says why a PostgreSQL plan may sort inside a
	// SubPlan or InitPlan; noSort then holds for the rest of the plan.
	postgresSubplanSorts string
	// sqliteSorts says why SQLite may sort where PostgreSQL reads the order
	// from the index.
	sqliteSorts string
}

func runSchemaQueryPlans(t *testing.T, f *scaleFixture) {
	t.Helper()
	seedIndexWavePlanTables(t, f)
	for _, tc := range schemaQueryPlanCases(t, f) {
		t.Run(tc.name, func(t *testing.T) {
			if tc.sqliteOnly && f.store.db.dialect == storeDialectPostgres {
				t.Skip("the fixture leaves this table empty; PostgreSQL plans it by size, so only SQLite is asserted")
			}
			if tc.postgresScans != "" && f.store.db.dialect == storeDialectPostgres {
				t.Skip("PostgreSQL scans for this statement as written: " + tc.postgresScans)
			}
			postgres := f.store.db.dialect == storeDialectPostgres
			if postgres && len(tc.postgresIndexes) > 0 {
				plan, err := explainStorageQuery(f.store, tc.query, tc.args)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.ContainsFunc(tc.postgresIndexes, plan.usesIndex) {
					t.Fatalf("plan reads none of %v\nplan:\n%s", tc.postgresIndexes, plan.text)
				}
				t.Logf("PostgreSQL plan (may read any of %v):\n%s", tc.postgresIndexes, plan.text)
			} else {
				assertQueryUsesIndex(t, f.store, tc.query, tc.args, tc.index)
			}
			switch {
			case !tc.noSort, postgres && tc.postgresSorts != "", !postgres && tc.sqliteSorts != "":
			case postgres && tc.postgresSubplanSorts != "":
				assertQueryAvoidsSortOutsideSubplans(t, f.store, tc.query, tc.args)
			default:
				assertQueryAvoidsSort(t, f.store, tc.query, tc.args)
			}
		})
	}
}

// typicalProject returns the fixture project whose run count is closest to
// the average, so a plan reflects a typical project rather than the skewed
// largest one.
func typicalProject(f *scaleFixture) scalefixture.ProjectRef {
	best := f.seed.Projects[0]
	want := float64(f.seed.Size.RunsPerProject())
	for _, project := range f.seed.Projects {
		if math.Abs(float64(project.Runs)-want) < math.Abs(float64(best.Runs)-want) {
			best = project
		}
	}
	return best
}

func scalarString(t *testing.T, f *scaleFixture, query string, args ...any) string {
	t.Helper()
	var value string
	if err := f.store.db.QueryRow(query, args...).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

func schemaQueryPlanCases(t *testing.T, f *scaleFixture) []schemaQueryPlanCase {
	t.Helper()
	project := typicalProject(f).ID
	run := f.seed.SampleRuns[0]
	scenario := scalarString(t, f, `SELECT t.scenario_id FROM tests t JOIN scenarios s ON s.id = t.scenario_id
		WHERE t.project_id = ? AND s.ref_key IS NOT NULL AND s.ref_key <> '' ORDER BY t.id LIMIT 1`, project)
	application := scalarString(t, f, `SELECT application_id FROM tests WHERE project_id = ? AND application_id IS NOT NULL LIMIT 1`, project)
	release := scalarString(t, f, `SELECT release_id FROM tests WHERE project_id = ? AND release_id IS NOT NULL LIMIT 1`, project)
	script := scalarString(t, f, `SELECT id FROM scripts WHERE project_id = ? LIMIT 1`, project)
	scriptRef := scalarString(t, f, `SELECT ref_key FROM scripts WHERE id = ?`, script)
	scenarioRef := scalarString(t, f, `SELECT ref_key FROM scenarios WHERE id = ?`, scenario)
	activeStatuses := []any{"QUEUED", "PENDING", "INITIALIZING", "STARTING", "RUNNING", "PAUSED", "STOPPING", "SHAKEOUT"}
	statusPlaceholders := strings.TrimSuffix(strings.Repeat("?, ", len(activeStatuses)), ", ")
	windowStart := f.seed.Epoch.Add(-729 * 24 * time.Hour)
	// Keyset cursors part way down each history, as a reader paging it holds.
	auditCursor := scalarString(t, f, `SELECT id FROM audit_events WHERE project_id = ? ORDER BY `+f.store.db.dialect.newestFirst("")+` LIMIT 1 OFFSET 50`, project)
	activityCursor := scalarString(t, f, `SELECT id FROM object_activity_events WHERE project_id = ? ORDER BY `+f.store.db.dialect.newestFirst("")+` LIMIT 1 OFFSET 50`, project)
	listQuery := func(query string, args []any, found bool, err error) (string, []any) {
		t.Helper()
		if err != nil || !found {
			t.Fatalf("list query: found %t, %v", found, err)
		}
		return query, args
	}
	auditList := func(filter AuditEventFilter) string {
		query, _ := listQuery(f.store.auditEventsListQuery(filter))
		return query
	}
	auditArgs := func(filter AuditEventFilter) []any {
		_, args := listQuery(f.store.auditEventsListQuery(filter))
		return args
	}
	activityList := func(filter ObjectActivityFilter) string {
		query, _ := listQuery(f.store.objectActivityListQuery(filter))
		return query
	}
	activityArgs := func(filter ObjectActivityFilter) []any {
		_, args := listQuery(f.store.objectActivityListQuery(filter))
		return args
	}
	retentionCandidates, retentionStatusArgs := intervalRowRetentionCandidatesQuery()
	return []schemaQueryPlanCase{
		// tests. Each statement is the one the named method builds.
		{name: "ListTests(project)", query: testSelectColumns() + ` FROM tests WHERE project_id = ? ORDER BY start_time DESC`, args: []any{project}, index: "idx_tests_project_id_start_time_id", noSort: true,
			postgresSorts: "the fixture loads runs in start-time order, so a project's ~200 runs at M lie clustered in the heap: PostgreSQL reads them through the index with a bitmap scan and sorts them in memory, cheaper than an ordered index scan of scattered rows"},
		{name: "DeleteProject: tests of the project", query: `DELETE FROM tests WHERE project_id = ?`, args: []any{project}, index: "idx_tests_project_id_start_time_id"},
		{name: "DeleteProject: interval rows of the project's runs", query: `DELETE FROM test_interval_summaries WHERE test_id IN (SELECT id FROM tests WHERE project_id = ?)`, args: []any{project}, index: "idx_tests_project_id_start_time_id"},
		{name: "ListTestsByStatus", query: testSelectColumns() + ` FROM tests WHERE status IN (` + statusPlaceholders + `) ORDER BY start_time DESC`, args: activeStatuses, index: "idx_tests_status_start_time"},
		// Interval-row retention (WP5.7): neither list reads the pruned runs.
		{name: "ListIntervalRowRetentionCandidates", query: retentionCandidates, args: joinArgs(retentionStatusArgs, []any{f.seed.Epoch, 1000}), index: "idx_tests_status_end_time_id"},
		{name: "ListPrunedRunsWithIntervalRows", query: prunedRunsWithIntervalRowsQuery, args: []any{1000}, index: "idx_tests_interval_rows_pruned_at_id", noSort: true},
		{name: "DeleteScenario run count", query: `SELECT COUNT(*) FROM tests WHERE scenario_id = ?`, args: []any{scenario}, index: "idx_tests_scenario_id"},
		{name: "DeleteFolder run count", query: `SELECT COUNT(*) FROM tests WHERE folder_id = ?`, args: []any{"folder-plan"}, index: "idx_tests_folder_id"},
		// The run terms of the reference counts in sqlite_projects.go, as written.
		{name: "DeleteApplication run count", query: `SELECT COUNT(*) FROM tests WHERE application_id = ? OR release_id IN (SELECT id FROM releases WHERE application_id = ?)`, args: []any{application, application}, index: "idx_tests_application_id",
			postgresScans: "the OR with an IN (subquery) term becomes a hashed SubPlan filter, which no index or BitmapOr can serve; the indexes serve the foreign-key checks and this count only on SQLite until the statement is rewritten"},
		{name: "DeleteApplication run count: release branch", query: `SELECT COUNT(*) FROM tests WHERE application_id = ? OR release_id IN (SELECT id FROM releases WHERE application_id = ?)`, args: []any{application, application}, index: "idx_tests_release_id",
			postgresScans: "the OR with an IN (subquery) term becomes a hashed SubPlan filter, which no index or BitmapOr can serve; the indexes serve the foreign-key checks and this count only on SQLite until the statement is rewritten"},
		{name: "ArchiveRelease and DeleteRelease run count", query: `SELECT COUNT(*) FROM tests WHERE release_id IN (SELECT id FROM releases WHERE project_id = ? AND COALESCE(NULLIF(group_id, ''), id) = ?)`, args: []any{project, release}, index: "idx_tests_release_id"},
		// WP2.3 ref-key lookups.
		{name: "GetTestContext by ref key", query: getTestByIDOrRefKeyQuery, args: []any{run.RefKey, run.RefKey}, index: "idx_tests_ref_key"},
		{name: "GetTestContext by id", query: getTestByIDOrRefKeyQuery, args: []any{run.ID, run.ID}, index: "idx_tests_ref_key"},
		{name: "ReadBrowserResourceArchiveIdentityContext", query: browserResourceArchiveIdentityQuery, args: []any{run.RefKey, run.RefKey}, index: "idx_tests_ref_key"},
		{name: "readScriptAuthoringSnapshotByRefKeyTx", query: scriptAuthoringByRefKeyQuery, args: []any{scriptRef}, index: "idx_scripts_ref_key"},
		{name: "GetScenarioAuthoringSnapshotByRefKey", query: scenarioAuthoringByRefKeyQuery, args: []any{scenarioRef}, index: "idx_scenarios_ref_key"},
		// scripts and the library.
		{name: "ListScriptAuthoringSnapshots(project)", query: `SELECT ` + scriptSelectColumns(f.store.db.dialect) + ` FROM scripts WHERE project_id = ? ORDER BY created_at DESC, id`, args: []any{project}, index: "idx_scripts_project_id_created_at_id", noSort: true,
			postgresSorts: "a project holds about ten scripts at M and forty at L: PostgreSQL reads them through the index and sorts them in memory, which costs less than an ordered index scan",
			// WP5.6: idx_scripts_project_id_import_source also leads on
			// project_id and is the smaller index, so a plan that sorts may read it.
			postgresIndexes: []string{"idx_scripts_project_id_created_at_id", "idx_scripts_project_id_import_source"}},
		{name: "DeleteFolder script count", query: `SELECT COUNT(*) FROM scripts WHERE folder_id = ?`, args: []any{"folder-plan"}, index: "idx_scripts_folder_id"},
		{name: "scenarios using a script", query: `SELECT DISTINCT scenario_id FROM scenario_scripts WHERE script_id = ?`, args: []any{script}, index: "idx_scenario_scripts_script_id"},
		// Tables seedIndexWavePlanTables fills.
		{name: "ListScenarioSchedules", query: `SELECT id, created_at FROM scenario_schedules WHERE scenario_id = ? ORDER BY created_at ASC`, args: []any{scenario}, index: "idx_scenario_schedules_scenario_id_created_at", noSort: true},
		{name: "VisitBaselineComparisons", query: `SELECT id, payload, created_at FROM baseline_comparison_snapshots WHERE project_id = ? AND test_id = ? ORDER BY created_at DESC LIMIT ?`, args: []any{run.ProjectID, run.ID, 20}, index: "idx_baseline_comparison_snapshots_test_id_created_at", noSort: true},
		{name: "DeleteAuditEventsBefore bound: object activity", query: auditRetentionBoundQuery(f.store.db.dialect, objectActivityTable), args: []any{windowStart}, index: "idx_object_activity_events_created_at"},
		{name: "DeleteAuditEventsBefore: object activity", query: auditRetentionDeleteStatement(f.store.db.dialect, objectActivityTable, 2, false), args: []any{windowStart, windowStart, windowStart}, index: "idx_object_activity_events_created_at"},
		{name: "DeleteAuditEventsBefore tie: object activity", query: auditRetentionDeleteStatement(f.store.db.dialect, objectActivityTable, 2, true), args: []any{windowStart, windowStart, windowStart}, index: "idx_object_activity_events_created_at"},
		{name: "DeleteAuditEventsBefore bound: audit events", query: auditRetentionBoundQuery(f.store.db.dialect, auditEventsTable), args: []any{windowStart}, index: "idx_audit_events_created"},
		{name: "DeleteAuditEventsBefore: audit events", query: auditRetentionDeleteStatement(f.store.db.dialect, auditEventsTable, 2, false), args: []any{windowStart, windowStart, windowStart}, index: "idx_audit_events_created"},
		{name: "DeleteAuditEventsBefore tie: audit events", query: auditRetentionDeleteStatement(f.store.db.dialect, auditEventsTable, 2, true), args: []any{windowStart, windowStart, windowStart}, index: "idx_audit_events_created"},
		{name: "ListAuditEvents", query: auditList(AuditEventFilter{Limit: 51}), args: auditArgs(AuditEventFilter{Limit: 51}), index: "idx_audit_events_created", noSort: true},
		{name: "ListAuditEvents after cursor", query: auditList(AuditEventFilter{Limit: 51, AfterID: auditCursor}), args: auditArgs(AuditEventFilter{Limit: 51, AfterID: auditCursor}), index: "idx_audit_events_created", noSort: true},
		{name: "ListAuditEvents(project) after cursor", query: auditList(AuditEventFilter{Limit: 51, ProjectID: project, AfterID: auditCursor}), args: auditArgs(AuditEventFilter{Limit: 51, ProjectID: project, AfterID: auditCursor}), index: "idx_audit_events_project_created", noSort: true,
			postgresSorts: "a filtered read uses its filter index, which ends at created_at: PostgreSQL sorts only rows that tie on created_at (Incremental Sort) and still starts at the cursor; giving every filter index insert_seq is for the deferred audit index diet to decide"},
		{name: "ListObjectActivity(project)", query: activityList(ObjectActivityFilter{ProjectID: project, Limit: 51}), args: activityArgs(ObjectActivityFilter{ProjectID: project, Limit: 51}), index: "idx_object_activity_scope_time", noSort: true,
			postgresIndexes: []string{"idx_object_activity_scope_time", "idx_object_activity_events_created_at"},
			postgresSorts:   "the fixture deals activity rows to its fifty projects in turn, so a project's newest page lies among the table's newest few thousand rows: PostgreSQL costs a backward scan of the created_at index plus a sort of created_at ties a little under the backward scan of idx_object_activity_scope_time, which it reads after a cursor (next case)",
			sqliteSorts:     "idx_object_activity_scope_time keeps id between created_at and the rowid, so SQLite sorts rows that tie on created_at (LAST TERM OF ORDER BY) after seeking the project"},
		{name: "ListObjectActivity(project) after cursor", query: activityList(ObjectActivityFilter{ProjectID: project, Limit: 51, AfterID: activityCursor}), args: activityArgs(ObjectActivityFilter{ProjectID: project, Limit: 51, AfterID: activityCursor}), index: "idx_object_activity_scope_time", noSort: true,
			postgresSubplanSorts: "the deleted flag is a LIMIT 1 lookup per returned row over one object's history, through idx_object_activity_resource_time",
			sqliteSorts:          "idx_object_activity_scope_time keeps id between created_at and the rowid, so SQLite sorts rows that tie on created_at (LAST TERM OF ORDER BY) after seeking the cursor"},
		{name: "DataPoolRowsRevision", query: `SELECT id, COALESCE(status, ''), COALESCE(version, 1), data_json FROM shared_data_pool_rows WHERE pool_id = ? ORDER BY id ASC`, args: []any{indexWavePlanPoolID(0)}, index: "idx_shared_data_pool_rows_pool_id_id", noSort: true,
			postgresIndexes: []string{"idx_shared_data_pool_rows_pool_id_id", "idx_shared_data_pool_rows_pool_created_id"},
			postgresSorts:   "with 400 rows per pool PostgreSQL reads them through either pool_id index and sorts in memory; the (pool_id, id) order pays off for SQLite and for pools of many thousands of rows"},
		{name: "ListExternalResultImports(project)", query: `SELECT id, provider, name, created_at FROM external_result_imports WHERE 1 = 1 AND project_id = ? ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, args: []any{project, 100, 0}, index: "idx_external_result_imports_project_id_created_at_id", noSort: true},
		{name: "listAuthoringSessions(project)", query: `SELECT id, updated_at FROM authoring_sessions WHERE project_id = ? ORDER BY updated_at DESC LIMIT ? OFFSET ?`, args: []any{project, 50, 0}, index: "idx_authoring_sessions_project_id_updated_at", noSort: true},
		{name: "ListGitHubSyncJobs(project)", query: `SELECT id, created_at FROM github_sync_jobs WHERE project_id = ? ORDER BY created_at DESC LIMIT ?`, args: []any{project, 50}, index: "idx_github_sync_jobs_project_id_created_at", noSort: true},
		{name: "ListGitHubWebhookDeliveries", query: `SELECT delivery_id, received_at FROM github_webhook_deliveries ORDER BY received_at DESC LIMIT ?`, args: []any{50}, index: "idx_github_webhook_deliveries_received_at", noSort: true},
		{name: "ListUsageAccountingSnapshots", query: `SELECT id, project_id, generated_at, payload_json, created_at FROM usage_accounting_snapshots ORDER BY generated_at DESC, created_at DESC LIMIT ? OFFSET ?`, args: []any{100, 0}, index: "idx_usage_accounting_snapshots_generated_at_created_at", noSort: true},
		{name: "ListCapacityReservationsByTimeRange", query: capacityReservationSelect + ` WHERE start_at < ? AND end_at > ? ORDER BY start_at ASC`, args: []any{windowStart.Add(24 * time.Hour), windowStart}, index: "idx_capacity_reservations_start_at_end_at", noSort: true},
		// WP5.6 promoted fields: the three rewritten reads, and the monitor
		// source check on the existing source_id column.
		{name: "ListProjectDataPoolScriptLinks", query: projectDataPoolScriptLinksQuery(f.store.db.dialect), args: []any{project}, index: "idx_script_data_pool_links_project_id"},
		{name: "DeleteDataPool linking scripts", query: scriptsLinkingDataPoolQuery, args: []any{indexWavePlanPoolID(1)}, index: "idx_script_data_pool_links_pool_id"},
		{name: "ListImportedScriptIdentities", query: importedScriptIdentitiesQuery(f.store.db.dialect), args: []any{project, "jmeter"}, index: "idx_scripts_project_id_import_source"},
		{name: "PollDynatraceCancellationJobs", query: dynatraceCancellationJobsQuery, args: dynatraceCancellationJobsArgs(f.seed.Epoch, 100), index: "idx_run_monitor_jobs_pack_has_provider_cursor_expires_at_id", noSort: true,
			postgresSorts: "about 200 of 20,000 jobs at M are Dynatrace jobs holding a cursor: PostgreSQL reads them through the index with a bitmap scan and sorts them in memory, cheaper than an ordered index scan"},
		{name: "monitorResourceInUseTx source", query: monitorSourceJobInUseQuery, args: joinArgs([]any{project, indexWavePlanMonitorSourceID(1)}, monitorJobLiveArgs), index: "idx_monitor_jobs_source"},
		// Tables the fixture leaves empty: SQLite only.
		{name: "deleteRCAForTestTx critiques", query: `DELETE FROM rca_critiques WHERE test_id = ?`, args: []any{run.ID}, index: "idx_rca_critiques_test_id", sqliteOnly: true},
		{name: "ListProjectLiveTableMaintenance attachment probe", query: `SELECT 1 FROM project_live_table_attachments a WHERE a.table_id = ? AND a.state = 'detached'`, args: []any{"table-plan"}, index: "idx_project_live_table_attachments_table_id", sqliteOnly: true},
		{name: "secret references: preparations of a project", query: `SELECT p.payload, p.state FROM preparations p WHERE p.project_id = ? AND p.state IN ('preparing','ready')`, args: []any{project}, index: "idx_preparations_project_id_state", sqliteOnly: true},
		{name: "application reference count: schedules", query: `SELECT COUNT(*) FROM scenario_schedules WHERE release_id IN (SELECT id FROM releases WHERE application_id = ?)`, args: []any{application}, index: "idx_scenario_schedules_release_id"},
		{name: "DeleteTest: schedules that last ran it", query: `UPDATE scenario_schedules SET last_run_test_id = NULL WHERE last_run_test_id = ?`, args: []any{run.ID}, index: "idx_scenario_schedules_last_run_test_id"},
	}
}

func indexWavePlanPoolID(n int) string { return fmt.Sprintf("plan-pool-%03d", n) }

func indexWavePlanMonitorSourceID(n int) string { return fmt.Sprintf("plan-source-%03d", n) }

// seedPromotedFieldPlanTables (WP5.6) gives the promoted fields their
// volume: about half the fixture's scripts name an import source, link rows
// spread over the scripts and the plan pools, and monitor jobs spread over
// packs, sources and expiry times with a cursor on one in a hundred.
func seedPromotedFieldPlanTables(t *testing.T, f *scaleFixture, rowsPerTable int, runs []string, at func(int) time.Time) {
	t.Helper()
	type scriptRef struct{ id, project string }
	var scripts []scriptRef
	rows, err := f.store.db.Query(`SELECT id, project_id FROM scripts ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var ref scriptRef
		if err := rows.Scan(&ref.id, &ref.project); err != nil {
			t.Fatal(err)
		}
		scripts = append(scripts, ref)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	for n, script := range scripts {
		source := []any{"jmeter", "har", nil, nil}[n%4]
		if _, err := f.store.db.Exec(`UPDATE scripts SET import_source = ? WHERE id = ?`, source, script.id); err != nil {
			t.Fatal(err)
		}
	}
	var seeded [][]any
	for n := range rowsPerTable {
		script := scripts[n%len(scripts)]
		seeded = append(seeded, []any{script.id, n / len(scripts), script.project, indexWavePlanPoolID(n % 50), "dataset"})
	}
	planBulkInsert(t, f, "script_data_pool_links", []string{"script_id", "ordinal", "project_id", "pool_id", "alias"}, seeded)

	packs := []string{"prometheus", "elastic", "appdynamics", "dynatrace"}
	states := []string{"collecting", "reconciling", "stopped", "incomplete"}
	seeded = nil
	for n := range rowsPerTable {
		run := runs[n%len(runs)]
		seeded = append(seeded, []any{fmt.Sprintf("plan-job-%06d", n), DefaultProjectID, run, "", states[n%len(states)], at(n), "{}",
			indexWavePlanMonitorSourceID(n % 200), packs[n%len(packs)], n%100 == 3, false})
	}
	planBulkInsert(t, f, "run_monitor_jobs", []string{"id", "project_id", "test_id", "collector_id", "state", "expires_at", "payload", "source_id", "pack", "has_provider_cursor", "retired_continuations_pending"}, seeded)
	// The project of each job is its run's, as startRunMonitorsTx writes it.
	if _, err := f.store.db.Exec(`UPDATE run_monitor_jobs SET project_id = (SELECT project_id FROM tests WHERE tests.id = run_monitor_jobs.test_id) WHERE id LIKE 'plan-job-%'`); err != nil {
		t.Fatal(err)
	}
}

// planBulkInsert writes rows into table in multi-row INSERTs.
func planBulkInsert(t *testing.T, f *scaleFixture, table string, columns []string, rows [][]any) {
	t.Helper()
	const batch = 200
	placeholders := "(" + strings.TrimSuffix(strings.Repeat("?, ", len(columns)), ", ") + ")"
	for start := 0; start < len(rows); start += batch {
		end := min(start+batch, len(rows))
		var args []any
		values := make([]string, 0, end-start)
		for _, row := range rows[start:end] {
			values = append(values, placeholders)
			args = append(args, row...)
		}
		statement := `INSERT INTO ` + table + ` (` + strings.Join(columns, ", ") + `) VALUES ` + strings.Join(values, ", ")
		if _, err := f.store.db.Exec(statement, args...); err != nil {
			t.Fatalf("seed %s: %v", table, err)
		}
	}
}

// seedIndexWavePlanTables gives the tables the WP0.2 fixture leaves empty
// enough rows (about 20,000 each, spread over projects, runs, scenarios and
// two years) for PostgreSQL to plan their queries as it would at volume.
func seedIndexWavePlanTables(t *testing.T, f *scaleFixture) {
	t.Helper()
	// About 20,000 rows per table at M and above, two per run at S.
	rowsPerTable := min(20_000, 2*f.seed.Size.Runs)
	projects := f.seed.Projects
	at := func(n int) time.Time {
		return f.seed.Epoch.Add(-time.Duration(rowsPerTable-n) * (2 * 365 * 24 * time.Hour / time.Duration(rowsPerTable)))
	}
	project := func(n int) string { return projects[n%len(projects)].ID }
	var runs []string
	rows, err := f.store.db.Query(`SELECT id FROM tests ORDER BY id LIMIT ?`, rowsPerTable/2)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	var scenarios []string
	rows, err = f.store.db.Query(`SELECT id FROM scenarios ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		scenarios = append(scenarios, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()

	var seeded [][]any
	for n := range rowsPerTable {
		seeded = append(seeded, []any{fmt.Sprintf("plan-oae-%06d", n), project(n), "test", fmt.Sprintf("run-%d", n%997), "run", "test.start", "user", at(n), "success", "{}"})
	}
	planBulkInsert(t, f, "object_activity_events", []string{"id", "project_id", "resource_type", "resource_id", "resource_name", "action", "actor_subject", "created_at", "status", "payload"}, seeded)

	seeded = nil
	for n, run := range runs {
		for k := range 2 {
			seeded = append(seeded, []any{fmt.Sprintf("plan-bcs-%06d-%d", n, k), DefaultProjectID, run, "{}", at(2*n + k)})
		}
	}
	planBulkInsert(t, f, "baseline_comparison_snapshots", []string{"id", "project_id", "test_id", "payload", "created_at"}, seeded)
	// The project of each snapshot is its run's, as SaveBaselineComparison
	// writes it.
	if _, err := f.store.db.Exec(`UPDATE baseline_comparison_snapshots SET project_id = (SELECT project_id FROM tests WHERE tests.id = baseline_comparison_snapshots.test_id) WHERE id LIKE 'plan-bcs-%'`); err != nil {
		t.Fatal(err)
	}

	seeded = nil
	perScenario := max(1, rowsPerTable/10/len(scenarios))
	for n, scenario := range scenarios {
		for k := range perScenario {
			seeded = append(seeded, []any{fmt.Sprintf("plan-sched-%04d-%03d", n, k), scenario, project(n), "schedule", "0 * * * *", at(n*perScenario + k), at(n*perScenario + k)})
		}
	}
	planBulkInsert(t, f, "scenario_schedules", []string{"id", "scenario_id", "project_id", "name", "cron_expr", "created_at", "updated_at"}, seeded)

	const pools = 50
	seeded = nil
	for n := range pools {
		seeded = append(seeded, []any{indexWavePlanPoolID(n), fmt.Sprintf("Plan pool %d", n), project(n), at(n), at(n)})
	}
	planBulkInsert(t, f, "shared_data_pools", []string{"id", "name", "project_id", "created_at", "updated_at"}, seeded)
	seeded = nil
	for n := range rowsPerTable {
		seeded = append(seeded, []any{fmt.Sprintf("plan-row-%06d", n), indexWavePlanPoolID(n % pools), `{"k":"v"}`, at(n), at(n)})
	}
	planBulkInsert(t, f, "shared_data_pool_rows", []string{"id", "pool_id", "data_json", "created_at", "updated_at"}, seeded)

	for _, table := range []struct {
		name    string
		columns []string
		row     func(n int) []any
	}{
		{"external_result_imports", []string{"id", "provider", "name", "project_id", "created_at"}, func(n int) []any {
			return []any{fmt.Sprintf("plan-eri-%06d", n), "jmeter", "import", project(n), at(n)}
		}},
		{"authoring_sessions", []string{"id", "project_id", "source", "name", "status", "created_at", "updated_at", "last_accessed_at"}, func(n int) []any {
			return []any{fmt.Sprintf("plan-as-%06d", n), project(n), "har", "session", "draft", at(n), at(n), at(n)}
		}},
		{"github_sync_jobs", []string{"id", "project_id", "kind", "status", "created_at", "updated_at"}, func(n int) []any {
			return []any{fmt.Sprintf("plan-gsj-%06d", n), project(n), "import", "complete", at(n), at(n)}
		}},
		{"github_webhook_deliveries", []string{"delivery_id", "event", "status", "received_at"}, func(n int) []any {
			return []any{fmt.Sprintf("plan-gwd-%06d", n), "push", "processed", at(n)}
		}},
		{"usage_accounting_snapshots", []string{"id", "project_id", "generated_at", "payload_json", "created_at"}, func(n int) []any {
			return []any{fmt.Sprintf("plan-uas-%06d", n), project(n), at(n), "{}", at(n)}
		}},
		{"capacity_reservations", []string{"id", "project_id", "start_at", "end_at", "created_at", "updated_at"}, func(n int) []any {
			return []any{fmt.Sprintf("plan-cr-%06d", n), project(n), at(n), at(n).Add(2 * time.Hour), at(n), at(n)}
		}},
	} {
		seeded = nil
		for n := range rowsPerTable {
			seeded = append(seeded, table.row(n))
		}
		planBulkInsert(t, f, table.name, table.columns, seeded)
	}
	seedPromotedFieldPlanTables(t, f, rowsPerTable, runs, at)
	seedIntervalRowRetentionPlanState(t, f)
}

// seedIntervalRowRetentionPlanState gives the runs the state interval-row
// retention leaves on a long-lived install: all but the newest tenth of the
// finished runs pruned and their deletion finished, and a few stamped runs
// whose deletion a stopped pass left open.
func seedIntervalRowRetentionPlanState(t *testing.T, f *scaleFixture) {
	t.Helper()
	var finished int
	if err := f.store.db.QueryRow(`SELECT COUNT(*) FROM tests WHERE end_time IS NOT NULL`).Scan(&finished); err != nil {
		t.Fatal(err)
	}
	pruned := finished * 9 / 10
	// Every finished run has its complete archive, pruned or not, so a plan
	// that drove from run_archives would read the whole pruned history.
	if _, err := f.store.db.Exec(`INSERT INTO run_archives (test_id, archive_path, manifest_path, interval_summary_count, created_at, completed_at)
		SELECT id, '/archive/' || id, '/archive/' || id || '/manifest.json', 1, end_time, end_time FROM tests WHERE end_time IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.Exec(`UPDATE tests SET interval_rows_pruned_at = end_time, interval_rows_deleted_at = end_time
		WHERE id IN (SELECT id FROM tests WHERE end_time IS NOT NULL ORDER BY end_time, id LIMIT ?)`, pruned); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.Exec(`UPDATE tests SET interval_rows_deleted_at = NULL
		WHERE id IN (SELECT id FROM tests WHERE interval_rows_deleted_at IS NOT NULL ORDER BY end_time DESC, id LIMIT 3)`); err != nil {
		t.Fatal(err)
	}
}
