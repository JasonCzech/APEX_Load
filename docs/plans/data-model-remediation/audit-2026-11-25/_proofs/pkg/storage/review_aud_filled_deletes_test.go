package storage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// Audit D: run every delete entry point on a database in which every table
// holds one row that names the same id ("aud-1") in every reference column.
// The test only reports (t.Log); the auditor reads the output.

const audID = "aud-1"

// audColumnOverrides are values the generic filler cannot guess (CHECK
// constraints, statuses the delete paths read).
var audColumnOverrides = map[string]any{
	"tests.status":                               "COMPLETED",
	"capacity_reservations.approval_state":       "pending",
	"projects.domain_id":                         audID,
	"github_script_sync_claims.expires_at":       time.Unix(0, 0).UTC(),
	"authoring_mutation_receipts.state":          "complete",
	"direct_import_receipts.state":               "complete",
	"directory_role_mapping_grants.scope_type":   "project",
	"directory_role_mappings.source_type":        "group",
	"feature_acceptance_records.result":          "passed",
	"feature_evaluation_jobs.state":              "ready",
	"replay_artifact_receipts.state":             "ready",
	"replay_session_leases.state":                "retained",
	"run_change_log.op":                          "upsert",
	"run_evidence_receipts.state":                "published",
	"admin_support_requests.severity":            "normal",
	"scenario_schedule_occurrences.status":       "materialized",
	"execution_plan_schedule_occurrences.status": "materialized",
	"execution_plan_runs.status":                 "completed",
	"admin_support_requests.category":            "bug",
	"directory_role_mapping_grants.role":         "viewer",
	"directory_role_mappings.client_id":          "",
	"user_directory_observations.availability":   "complete",
	"user_directory_observations.kind":           "token_group",
}

func audValueFor(dialect storeDialect, table string, column CatalogColumn) any {
	if v, ok := audColumnOverrides[table+"."+column.Name]; ok {
		return v
	}
	kind := strings.ToLower(column.Type)
	name := strings.ToLower(column.Name)
	switch {
	case strings.Contains(kind, "bool"):
		if dialect == storeDialectPostgres {
			return false
		}
		return 0
	case strings.Contains(kind, "int"), strings.Contains(kind, "real"), strings.Contains(kind, "double"), strings.Contains(kind, "numeric"), strings.Contains(kind, "float"):
		return 1
	case strings.Contains(kind, "time"), strings.Contains(kind, "date"):
		return time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	case strings.Contains(kind, "blob"), strings.Contains(kind, "bytea"):
		return []byte("x")
	case strings.Contains(kind, "json"):
		return "{}"
	}
	if strings.HasSuffix(name, "_json") || name == "payload" || name == "settings" || name == "config" || strings.HasSuffix(name, "_payload") {
		return "{}"
	}
	return audID
}

// audFill inserts one row per table, parents first. It returns the tables it
// could not fill, with the error.
func audFill(t *testing.T, store *SQLiteStore) (filled map[string]bool, failed map[string]string) {
	t.Helper()
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	filled = map[string]bool{}
	failed = map[string]string{}
	names := catalog.TableNames()
	pending := map[string]bool{}
	for _, name := range names {
		pending[name] = true
	}
	placeholder := func(i int) string {
		return "?"
	}
	insert := func(table *CatalogTable) error {
		fkParent := map[string]string{}
		for _, fk := range table.ForeignKeys {
			for _, column := range fk.Columns {
				fkParent[column] = fk.ParentTable
			}
		}
		var columns, marks []string
		var args []any
		for i, column := range table.Columns {
			var value any
			if _, ok := audColumnOverrides[table.Name+"."+column.Name]; ok {
				value = audColumnOverrides[table.Name+"."+column.Name]
			} else if parent, ok := fkParent[column.Name]; ok {
				switch {
				case parent == table.Name && column.Nullable:
					value = nil
				case parent != table.Name && !filled[parent] && column.Nullable:
					value = nil
				default:
					value = audID
				}
			} else {
				value = audValueFor(store.db.dialect, table.Name, column)
			}
			columns = append(columns, column.Name)
			marks = append(marks, placeholder(i))
			args = append(args, value)
		}
		_, err := store.db.Exec(`INSERT INTO `+table.Name+` (`+strings.Join(columns, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`, args...)
		return err
	}
	for progress := true; progress && len(pending) > 0; {
		progress = false
		for _, name := range names {
			if !pending[name] {
				continue
			}
			table := catalog.Table(name)
			ready := true
			for _, fk := range table.ForeignKeys {
				if fk.ParentTable == name || !pending[fk.ParentTable] {
					continue
				}
				for _, column := range fk.Columns {
					if c := table.Column(column); c == nil || !c.Nullable {
						ready = false
					}
				}
			}
			if !ready {
				continue
			}
			delete(pending, name)
			progress = true
			if err := insert(table); err != nil {
				failed[name] = err.Error()
				continue
			}
			filled[name] = true
		}
	}
	for name := range pending {
		failed[name] = "foreign-key cycle"
	}
	// Point the nullable keys left NULL (their parent came later) at aud-1.
	for _, name := range names {
		if !filled[name] {
			continue
		}
		table := catalog.Table(name)
		for _, fk := range table.ForeignKeys {
			if fk.ParentTable == name || !filled[fk.ParentTable] {
				continue
			}
			for _, column := range fk.Columns {
				if _, err := store.db.Exec(`UPDATE ` + name + ` SET ` + column + ` = 'aud-1' WHERE ` + column + ` IS NULL`); err != nil {
					failed[name+"."+column] = "fixup: " + err.Error()
				}
			}
		}
	}
	return filled, failed
}

func audCounts(t *testing.T, store *SQLiteStore) map[string]int {
	t.Helper()
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, name := range catalog.TableNames() {
		var n int
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM ` + name).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", name, err)
		}
		counts[name] = n
	}
	return counts
}

// audSurvivors lists, after a delete, the tables that still hold a row
// naming aud-1 in one of the given columns.
func audSurvivors(t *testing.T, store *SQLiteStore, columns ...string) []string {
	t.Helper()
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, name := range catalog.TableNames() {
		table := catalog.Table(name)
		for _, column := range columns {
			if table.Column(column) == nil {
				continue
			}
			var n int
			if err := store.db.QueryRow(`SELECT COUNT(*) FROM `+name+` WHERE `+column+` = ?`, audID).Scan(&n); err != nil {
				continue
			}
			if n > 0 {
				out = append(out, name+"."+column)
			}
		}
	}
	sort.Strings(out)
	return out
}

type audDeleteCase struct {
	name string
	pre  []string
	// unblock statements are run one at a time after each refusal, in order.
	unblock []string
	run     func(store *SQLiteStore) error
	columns []string
	rootSQL string
}

func audDeleteCases() []audDeleteCase {
	return []audDeleteCase{
		{name: "project", pre: []string{`DELETE FROM analysis_attempt_journal`, `DELETE FROM analysis_upload_writers`, `DELETE FROM analysis_upload_writer_objects`, `DELETE FROM analysis_imports`}, run: func(s *SQLiteStore) error { return s.DeleteProject(audID) }, columns: []string{"project_id"}, rootSQL: `SELECT COUNT(*) FROM projects WHERE id = 'aud-1'`},
		{name: "run", run: func(s *SQLiteStore) error { return s.DeleteTest(audID) }, columns: []string{"test_id", "run_id", "bound_test_id", "last_run_test_id"}, rootSQL: `SELECT COUNT(*) FROM tests WHERE id = 'aud-1'`},
		{name: "scenario", pre: []string{`UPDATE tests SET scenario_id = NULL`}, run: func(s *SQLiteStore) error { return s.DeleteScenario(audID) }, columns: []string{"scenario_id"}, rootSQL: `SELECT COUNT(*) FROM scenarios WHERE id = 'aud-1'`},
		{name: "script", pre: []string{`DELETE FROM scenario_scripts`}, run: func(s *SQLiteStore) error { return s.DeleteScript(audID) }, columns: []string{"script_id"}, rootSQL: `SELECT COUNT(*) FROM scripts WHERE id = 'aud-1'`},
		{name: "schedule", run: func(s *SQLiteStore) error { return s.DeleteScenarioSchedule(audID) }, columns: []string{"schedule_id"}, rootSQL: `SELECT COUNT(*) FROM scenario_schedules WHERE id = 'aud-1'`},
		{name: "schedule-guarded", run: func(s *SQLiteStore) error {
			result, err := s.DeleteScenarioScheduleGuarded(audID)
			if err == nil && result != ScheduleDeleteDeleted {
				return fmt.Errorf("guarded result %v", result)
			}
			return err
		}, columns: []string{"schedule_id"}, rootSQL: `SELECT COUNT(*) FROM scenario_schedules WHERE id = 'aud-1'`},
		{name: "execution-plan", run: func(s *SQLiteStore) error { return s.DeleteExecutionPlan(audID) }, columns: []string{"plan_id"}, rootSQL: `SELECT COUNT(*) FROM execution_plans WHERE id = 'aud-1'`},
		{name: "execution-plan-guarded", run: func(s *SQLiteStore) error {
			result, err := s.DeleteExecutionPlanGuarded(audID)
			if err == nil {
				return fmt.Errorf("guarded result %v", result)
			}
			return err
		}, columns: []string{"plan_id"}, rootSQL: `SELECT COUNT(*) FROM execution_plans WHERE id = 'aud-1'`},
		{name: "plan-schedule", run: func(s *SQLiteStore) error { return s.DeleteExecutionPlanSchedule(audID) }, columns: []string{"schedule_id"}, rootSQL: `SELECT COUNT(*) FROM execution_plan_schedules WHERE id = 'aud-1'`},
		{name: "data-pool", pre: []string{`DELETE FROM scenario_data_pool_bindings`, `DELETE FROM script_data_pool_links`}, run: func(s *SQLiteStore) error { return s.DeleteDataPool(audID) }, columns: []string{"pool_id"}, rootSQL: `SELECT COUNT(*) FROM shared_data_pools WHERE id = 'aud-1'`},
		{name: "service-account", run: func(s *SQLiteStore) error { return s.DeleteServiceAccount(audID) }, columns: []string{"service_account_id"}, rootSQL: `SELECT COUNT(*) FROM service_accounts WHERE id = 'aud-1'`},
		{name: "reservation", pre: []string{`UPDATE capacity_reservations SET bound_test_id = NULL`}, run: func(s *SQLiteStore) error { return s.DeleteCapacityReservation(audID) }, columns: []string{"timeslot_id"}, rootSQL: `SELECT COUNT(*) FROM capacity_reservations WHERE id = 'aud-1'`},
		{name: "dashboard", run: func(s *SQLiteStore) error {
			ok, err := s.DeleteDashboardDefinitionIfRevision(audID, audID, 1)
			if err == nil && !ok {
				return fmt.Errorf("not deleted")
			}
			return err
		}, columns: []string{"definition_id"}, rootSQL: `SELECT COUNT(*) FROM dashboard_definitions WHERE id = 'aud-1'`},
		{name: "user", run: func(s *SQLiteStore) error { return s.DeleteUser(audID) }, columns: []string{"user_id"}, rootSQL: `SELECT COUNT(*) FROM users WHERE id = 'aud-1'`},
		{name: "application", pre: []string{`DELETE FROM script_library_assignments`, `DELETE FROM scenario_library_assignments`}, run: func(s *SQLiteStore) error { return s.DeleteApplication(audID) }, columns: []string{"application_id"}, rootSQL: `SELECT COUNT(*) FROM applications WHERE id = 'aud-1'`},
		{name: "release", run: func(s *SQLiteStore) error { return s.DeleteRelease(audID) }, columns: []string{"release_id"}, rootSQL: `SELECT COUNT(*) FROM releases WHERE id = 'aud-1'`},
		{name: "domain", pre: []string{`UPDATE projects SET domain_id = 'default' WHERE id = 'aud-1'`}, run: func(s *SQLiteStore) error { return s.DeleteDomain(audID) }, columns: []string{"domain_id"}, rootSQL: `SELECT COUNT(*) FROM domains WHERE id = 'aud-1'`},
		{name: "folder", pre: []string{`UPDATE scripts SET folder_id = NULL`, `UPDATE tests SET folder_id = NULL`}, run: func(s *SQLiteStore) error { return s.DeleteFolder(audID) }, columns: []string{"folder_id", "parent_id"}, rootSQL: `SELECT COUNT(*) FROM folders WHERE id = 'aud-1'`},
	}
}

func audRunFilledDeletes(t *testing.T, open func(t *testing.T, label string) *SQLiteStore) {
	only := os.Getenv("AUD_ONLY")
	for i, c := range audDeleteCases() {
		if only != "" && only != c.name {
			continue
		}
		c := c
		t.Run(c.name, func(t *testing.T) {
			store := open(t, fmt.Sprintf("fill%d", i))
			filled, failed := audFill(t, store)
			if i == 0 || only != "" {
				var names []string
				for name, reason := range failed {
					names = append(names, name+": "+reason)
				}
				sort.Strings(names)
				t.Logf("filled %d tables; NOT filled %d:\n\t%s", len(filled), len(failed), strings.Join(names, "\n\t"))
			}
			for _, statement := range strings.Split(os.Getenv("AUD_PRE_"+strings.ToUpper(strings.ReplaceAll(c.name, "-", "_"))), ";") {
				if strings.TrimSpace(statement) == "" {
					continue
				}
				if _, err := store.db.Exec(statement); err != nil {
					t.Logf("pre statement %q: %v", statement, err)
				}
			}
			for _, statement := range c.pre {
				if _, err := store.db.Exec(statement); err != nil {
					t.Logf("pre statement %q: %v", statement, err)
				}
			}
			before := audCounts(t, store)
			err := c.run(store)
			var rootLeft int
			_ = store.db.QueryRow(c.rootSQL).Scan(&rootLeft)
			after := audCounts(t, store)
			var gone []string
			for name, n := range before {
				if after[name] < n {
					gone = append(gone, name)
				}
			}
			sort.Strings(gone)
			t.Logf("DELETE %s: err=%v rootLeft=%d\n  removed rows from %d tables: %s\n  still naming aud-1 in %v: %s",
				c.name, err, rootLeft, len(gone), strings.Join(gone, " "), c.columns, strings.Join(audSurvivors(t, store, c.columns...), " "))
		})
	}
}

func TestReviewAUDFilledDeletesSQLite(t *testing.T) {
	audRunFilledDeletes(t, func(t *testing.T, label string) *SQLiteStore {
		store, err := NewSQLiteStore(filepath.Join(t.TempDir(), label+".db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	})
}
