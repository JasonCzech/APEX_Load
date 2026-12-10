package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// reviewAUCFixed are values a CHECK or an application guard needs.
var reviewAUCFixed = map[string]any{
	"admin_support_requests.category": "bug", "admin_support_requests.severity": "normal", "admin_support_requests.source": "mcp",
	"admin_support_requests.status": "open", "admin_support_requests.delivery_status": "pending", "admin_support_requests.reporter_type": "user",
	"authoring_mutation_receipts.state": "pending", "direct_import_receipts.state": "pending",
	"directory_role_mapping_grants.scope_type": "project", "directory_role_mapping_grants.role": "viewer",
	"directory_role_mappings.source_type": "group", "directory_role_mappings.client_id": "",
	"entra_auth_runtime.id": "current", "feature_acceptance_records.result": "passed", "feature_evaluation_jobs.state": "ready",
	"replay_artifact_receipts.state": "ready", "replay_session_leases.state": "active", "run_evidence_receipts.state": "accepted",
	"user_directory_observations.availability": "complete", "user_directory_observations.kind": "token_group",
	"tests.status":    "COMPLETED",
	"scripts.actions": "[]", "scripts.init": "[]", "scripts.teardown": "[]", "scripts.data_sources": "[]", "scripts.parameters": "[]", "scripts.config": "{}",
	"scenario_schedule_occurrences.status": "materialized", "execution_plan_schedule_occurrences.status": "materialized",
}

// reviewAUCPrep are statements run after the populate, so an application
// guard does not stop the delete before its foreign keys are exercised.
var reviewAUCPrep = map[string][]string{
	"DeleteProject":             {`DELETE FROM analysis_attempt_journal`, `DELETE FROM analysis_upload_writers`, `DELETE FROM analysis_imports`},
	"DeleteScript":              {`DELETE FROM scenario_scripts`},
	"DeleteScenario":            {`UPDATE tests SET scenario_id = NULL`},
	"DeleteDataPool":            {`DELETE FROM scenario_data_pool_bindings`, `DELETE FROM script_data_pool_links`},
	"DeleteCapacityReservation": {`UPDATE capacity_reservations SET approval_state = 'rejected', bound_test_id = NULL`, `UPDATE scenario_schedules SET timeslot_id = NULL`, `UPDATE execution_plans SET timeslot_id = NULL`},
	"DeleteFolder":              {`UPDATE scripts SET folder_id = NULL`, `UPDATE tests SET folder_id = NULL`},
	"DeleteApplication":         {`DELETE FROM script_library_assignments_releases`, `DELETE FROM scenario_library_assignments_releases`, `DELETE FROM script_library_assignments`, `DELETE FROM scenario_library_assignments`},
	"DeleteRelease":             {`DELETE FROM script_library_assignments_releases`, `DELETE FROM scenario_library_assignments_releases`},
	"DeleteDomain":              {`DELETE FROM analysis_attempt_journal`, `DELETE FROM analysis_upload_writers`, `DELETE FROM analysis_imports`},
}

var reviewAUCSkipTables = map[string]bool{
	"schema_migrations": true, "run_change_log": true, "run_change_revision": true, "scheduler_content_revision": true, "start_admission_revision": true,
}

// reviewAUCPopulate inserts one synthetic row into every table, each foreign
// key pointing at the synthetic parent, and returns the inserted values.
func reviewAUCPopulate(t *testing.T, s *SQLiteStore) map[string]map[string]any {
	t.Helper()
	catalog, err := s.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	inserted := map[string]map[string]any{}
	now := time.Now().UTC().Truncate(time.Second)
	value := func(table *CatalogTable, column CatalogColumn) any {
		if fixed, ok := reviewAUCFixed[table.Name+"."+column.Name]; ok {
			return fixed
		}
		typ := strings.ToLower(column.Type)
		switch {
		case strings.Contains(typ, "int"):
			return 1
		case strings.Contains(typ, "bool"):
			return true
		case strings.Contains(typ, "real"), strings.Contains(typ, "double"):
			return 1.5
		case strings.Contains(typ, "date"), strings.Contains(typ, "timestamp"):
			return now
		case strings.Contains(typ, "bytea"), strings.Contains(typ, "blob"):
			return []byte("x")
		}
		if column.PrimaryKeyPosition > 0 || column.Name == "id" {
			return "auc-" + table.Name + "-" + column.Name
		}
		if column.Name == "project_id" && inserted["projects"] != nil {
			return inserted["projects"]["id"]
		}
		if column.Name == "test_id" && inserted["tests"] != nil {
			return inserted["tests"]["id"]
		}
		if strings.HasSuffix(column.Name, "_json") {
			return "{}"
		}
		return "auc-" + column.Name
	}
	type patch struct {
		table, column string
		key           CatalogForeignKey
	}
	var patches []patch
	pending := map[string]bool{}
	for _, name := range catalog.TableNames() {
		if !reviewAUCSkipTables[name] {
			pending[name] = true
		}
	}
	relaxed := false
	for len(pending) > 0 {
		progressed := false
		names := make([]string, 0, len(pending))
		for name := range pending {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			table := catalog.Table(name)
			ready := true
			for _, key := range table.ForeignKeys {
				column := table.Column(key.Columns[0])
				optional := relaxed && column.Nullable && column.PrimaryKeyPosition == 0
				if key.ParentTable != name && !optional && inserted[key.ParentTable] == nil && !reviewAUCSkipTables[key.ParentTable] {
					ready = false
				}
			}
			// Logical parents first, so project_id / test_id without a key resolve.
			if name != "projects" && name != "domains" && name != "repository_categories" && name != "application_repositories" && inserted["projects"] == nil && table.Column("project_id") != nil {
				ready = false
			}
			if name != "tests" && table.Column("test_id") != nil && inserted["tests"] == nil && pending["tests"] {
				ready = false
			}
			if !ready {
				continue
			}
			row := map[string]any{}
			var columns []string
			var args []any
			for _, column := range table.Columns {
				var v any
				var fk *CatalogForeignKey
				for i := range table.ForeignKeys {
					if table.ForeignKeys[i].Columns[0] == column.Name {
						fk = &table.ForeignKeys[i]
					}
				}
				switch {
				case fk != nil && fk.ParentTable == name:
					v = nil
				case fk != nil && inserted[fk.ParentTable] != nil:
					v = inserted[fk.ParentTable][fk.ParentColumns[0]]
				case fk != nil:
					v = nil
					patches = append(patches, patch{name, column.Name, *fk})
				default:
					v = value(table, column)
				}
				row[column.Name] = v
				columns = append(columns, column.Name)
				args = append(args, v)
			}
			query := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, name, strings.Join(columns, ", "), strings.TrimSuffix(strings.Repeat("?, ", len(columns)), ", "))
			if _, err := s.db.Exec(query, args...); err != nil {
				t.Fatalf("populate %s: %v", name, err)
			}
			inserted[name] = row
			delete(pending, name)
			progressed = true
			if relaxed {
				break
			}
		}
		if !progressed && relaxed {
			t.Fatalf("populate: no table is ready among %v", names)
		}
		relaxed = !progressed
	}
	for _, p := range patches {
		table := catalog.Table(p.table)
		var where []string
		var args []any
		args = append(args, inserted[p.key.ParentTable][p.key.ParentColumns[0]])
		for _, pk := range table.PrimaryKey {
			where = append(where, pk+" = ?")
			args = append(args, inserted[p.table][pk])
		}
		if _, err := s.db.Exec(`UPDATE `+p.table+` SET `+p.column+` = ? WHERE `+strings.Join(where, " AND "), args...); err != nil {
			t.Fatalf("patch %s.%s: %v", p.table, p.column, err)
		}
		inserted[p.table][p.column] = args[0]
	}
	return inserted
}

func reviewAUCCounts(t *testing.T, s *SQLiteStore) map[string]int {
	t.Helper()
	catalog, err := s.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, name := range catalog.TableNames() {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[name] = n
	}
	return counts
}

type reviewAUCDelete struct {
	name string
	run  func(s *SQLiteStore, rows map[string]map[string]any) error
}

func reviewAUCID(rows map[string]map[string]any, table string) string {
	return fmt.Sprint(rows[table]["id"])
}

var reviewAUCDeletes = []reviewAUCDelete{
	{"DeleteProject", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteProject(reviewAUCID(r, "projects"))
	}},
	{"DeleteTest", func(s *SQLiteStore, r map[string]map[string]any) error { return s.DeleteTest(reviewAUCID(r, "tests")) }},
	{"DeleteScript", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteScript(reviewAUCID(r, "scripts"))
	}},
	{"DeleteScenario", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteScenario(reviewAUCID(r, "scenarios"))
	}},
	{"DeleteDataPool", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteDataPool(reviewAUCID(r, "shared_data_pools"))
	}},
	{"DeleteUser", func(s *SQLiteStore, r map[string]map[string]any) error { return s.DeleteUser(reviewAUCID(r, "users")) }},
	{"DeleteServiceAccount", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteServiceAccount(reviewAUCID(r, "service_accounts"))
	}},
	{"DeleteExecutionPlan", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteExecutionPlan(reviewAUCID(r, "execution_plans"))
	}},
	{"DeleteScenarioSchedule", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteScenarioSchedule(reviewAUCID(r, "scenario_schedules"))
	}},
	{"DeleteCapacityReservation", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteCapacityReservation(reviewAUCID(r, "capacity_reservations"))
	}},
	{"DeleteFolder", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteFolder(reviewAUCID(r, "folders"))
	}},
	{"DeleteApplication", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteApplication(reviewAUCID(r, "applications"))
	}},
	{"DeleteRelease", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteRelease(reviewAUCID(r, "releases"))
	}},
	{"DeleteDomain", func(s *SQLiteStore, r map[string]map[string]any) error {
		if err := s.DeleteProject(reviewAUCID(r, "projects")); err != nil {
			return fmt.Errorf("project first: %w", err)
		}
		return s.DeleteDomain(reviewAUCID(r, "domains"))
	}},
	{"DeleteFleetPool", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteFleetPool(reviewAUCID(r, "fleet_pools"))
	}},
	{"DeleteMonitoringCollector", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteMonitoringCollector(reviewAUCID(r, "monitoring_collectors"))
	}},
	{"DeleteObjectRepository", func(s *SQLiteStore, r map[string]map[string]any) error {
		return s.DeleteObjectRepository(reviewAUCID(r, "object_repositories"))
	}},
}

func reviewAUCRunDeletes(t *testing.T, open func(t *testing.T) *SQLiteStore) {
	for _, entry := range reviewAUCDeletes {
		t.Run(entry.name, func(t *testing.T) {
			s := open(t)
			rows := reviewAUCPopulate(t, s)
			for _, statement := range reviewAUCPrep[entry.name] {
				if _, err := s.db.Exec(statement); err != nil {
					t.Fatalf("prep %s: %v", statement, err)
				}
			}
			before := reviewAUCCounts(t, s)
			err := entry.run(s, rows)
			after := reviewAUCCounts(t, s)
			var changed []string
			for name, n := range before {
				if after[name] != n {
					changed = append(changed, fmt.Sprintf("%s:%d->%d", name, n, after[name]))
				}
			}
			sort.Strings(changed)
			// Rows that still name a deleted parent.
			catalog, _ := s.LoadSchemaCatalog(context.Background())
			var dangling []string
			for _, name := range catalog.TableNames() {
				table := catalog.Table(name)
				for _, column := range table.Columns {
					for parent, pk := range map[string]string{"projects": "id", "tests": "id", "scripts": "id", "scenarios": "id", "shared_data_pools": "id", "users": "id", "service_accounts": "id", "execution_plans": "id", "scenario_schedules": "id", "capacity_reservations": "id", "folders": "id", "domains": "id", "fleet_pools": "id", "monitoring_collectors": "id", "object_repositories": "id", "applications": "id", "releases": "id"} {
						if name == parent || after[parent] == before[parent] || !strings.Contains(strings.ToLower(column.Type), "text") {
							continue
						}
						var n int
						if err := s.db.QueryRow(`SELECT COUNT(*) FROM `+name+` WHERE `+column.Name+` = ?`, rows[parent][pk]).Scan(&n); err == nil && n > 0 {
							dangling = append(dangling, fmt.Sprintf("%s.%s->%s", name, column.Name, parent))
						}
					}
				}
			}
			t.Logf("DANGLING %s: %s", entry.name, strings.Join(dangling, " "))
			var left []string
			for name, n := range after {
				if n > 0 && before[name] == n {
					left = append(left, name)
				}
			}
			sort.Strings(left)
			t.Logf("RESULT %s err=%v\n  changed: %s\n  unchanged-with-rows: %s", entry.name, err, strings.Join(changed, " "), strings.Join(left, " "))
		})
	}
}

func TestReviewAUCPopulatedDeletesSQLite(t *testing.T) {
	reviewAUCRunDeletes(t, func(t *testing.T) *SQLiteStore {
		store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "auc.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	})
}
