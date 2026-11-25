package storage

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestPostgresForeignKeySpecsCoverDeclaredSchema(t *testing.T) {
	specs, err := postgresForeignKeySpecs()
	if err != nil {
		t.Fatalf("postgresForeignKeySpecs returned error: %v", err)
	}
	// WP5.6 added script_data_pool_links' three keys and saved debug runs added script_debug_runs' two keys (229 before).
	if got, want := len(specs), 234; got != want {
		t.Fatalf("foreign key count = %d, want %d", got, want)
	}

	byColumn := make(map[string]postgresForeignKeySpec, len(specs))
	constraintNames := make(map[string]string, len(specs))
	for _, spec := range specs {
		key := spec.table + "." + spec.column
		if _, exists := byColumn[key]; exists {
			t.Fatalf("duplicate foreign key for %s", key)
		}
		byColumn[key] = spec
		name := postgresForeignKeyConstraintName(spec)
		if len(name) > 63 {
			t.Fatalf("constraint name %q is longer than PostgreSQL's 63-byte limit", name)
		}
		if previous, exists := constraintNames[name]; exists {
			t.Fatalf("constraint name %q collides for %s and %s", name, previous, key)
		}
		constraintNames[name] = key
	}

	for key, want := range map[string]string{
		"directory_role_mapping_grants.mapping_id":              "directory_role_mappings.id",
		"entra_sessions.user_id":                                "users.id",
		"user_directory_memberships.user_id":                    "users.id",
		"user_directory_observations.user_id":                   "users.id",
		"telemetry_notification_publications.test_id":           "tests.id",
		"test_telemetry_policy_segments.test_id":                "tests.id",
		"telemetry_notification_publications.project_id":        "projects.id",
		"telemetry_notification_events.test_id":                 "tests.id",
		"telemetry_notification_events.project_id":              "projects.id",
		"telemetry_notification_deliveries.event_id":            "telemetry_notification_events.id",
		"project_live_tables.project_id":                        "projects.id",
		"project_live_table_instances.table_id":                 "project_live_tables.id",
		"project_live_table_journal.instance_id":                "project_live_table_instances.id",
		"project_live_table_attachments.instance_id":            "project_live_table_instances.id",
		"project_live_table_operator_receipts.instance_id":      "project_live_table_instances.id",
		"run_rendezvous.run_id":                                 "tests.id",
		"run_rendezvous.project_id":                             "projects.id",
		"monitor_collection_leases.project_id":                  "projects.id",
		"monitor_management_polls.project_id":                   "projects.id",
		"appdynamics_quota_leases.resource_key":                 "appdynamics_quota_pools.resource_key",
		"prometheus_connections.project_id":                     "projects.id",
		"appdynamics_connections.project_id":                    "projects.id",
		"appdynamics_inspections.project_id":                    "projects.id",
		"dynatrace_operations.project_id":                       "projects.id",
		"dynatrace_scan_reservations.job_id":                    "run_monitor_jobs.id",
		"run_monitor_observation_heads.job_id":                  "run_monitor_jobs.id",
		"rca_evidence_revisions.test_id":                        "tests.id",
		"rca_evidence_revisions.project_id":                     "projects.id",
		"rca_analyses.test_id":                                  "tests.id",
		"rca_analyses.project_id":                               "projects.id",
		"run_annotations.test_id":                               "tests.id",
		"run_annotations.project_id":                            "projects.id",
		"run_archive_replica_holds.test_id":                     "tests.id",
		"run_archive_replica_holds.project_id":                  "projects.id",
		"run_archive_collection_intents.test_id":                "tests.id",
		"run_archive_collection_intents.project_id":             "projects.id",
		"run_archive_failures.test_id":                          "tests.id",
		"run_archive_failures.project_id":                       "projects.id",
		"threshold_evaluations.test_id":                         "tests.id",
		"threshold_evaluations.project_id":                      "projects.id",
		"threshold_incidents.test_id":                           "tests.id",
		"threshold_incidents.project_id":                        "projects.id",
		"domain_feature_policies.domain_id":                     "domains.id",
		"applications.project_id":                               "projects.id",
		"execution_targets.cloud_connection_id":                 "cloud_connections.id",
		"execution_targets.cluster_connection_id":               "cluster_connections.id",
		"domain_deployment_targets.domain_id":                   "domains.id",
		"domain_deployment_targets.default_cluster_id":          "cluster_connections.id",
		"domain_deployment_targets.default_execution_target_id": "execution_targets.id",
		"domain_execution_target_allowlist.domain_id":           "domains.id",
		"domain_execution_target_allowlist.execution_target_id": "execution_targets.id",
		"bruno_source_artifacts.project_id":                     "projects.id",
		"bruno_source_revisions.raw_artifact_id":                "bruno_source_artifacts.id",
		"bruno_source_revisions.sanitized_artifact_id":          "bruno_source_artifacts.id",
		"bruno_source_revisions.script_id":                      "scripts.id",
		"bruno_native_import_batches.project_id":                "projects.id",
		"bruno_native_import_batches.raw_artifact_id":           "bruno_source_artifacts.id",
		"bruno_native_import_batches.sanitized_artifact_id":     "bruno_source_artifacts.id",
		"direct_import_receipts.project_id":                     "projects.id",
		"scripts.folder_id":                                     "folders.id",
		"tests.application_id":                                  "applications.id",
		"tests.scenario_id":                                     "scenarios.id",
		"archive_finalization_jobs.test_id":                     "tests.id",
		"execution_plan_schedule_occurrences.schedule_id":       "execution_plan_schedules.id",
		"github_check_intents.project_id":                       "projects.id",
		"github_script_sync_claims.project_id":                  "projects.id",
		"github_script_sync_claims.script_id":                   "scripts.id",
		"github_script_sync_target_claims.project_id":           "projects.id",
		"github_script_sync_target_claims.script_id":            "scripts.id",
		"github_script_sync_target_claims.target_key":           "github_script_sync_targets.target_key",
		"github_script_sync_target_owners.project_id":           "projects.id",
		"github_script_sync_target_owners.script_id":            "scripts.id",
		"github_script_sync_target_owners.target_key":           "github_script_sync_targets.target_key",
		"import_assets.project_id":                              "projects.id",
		"project_secrets.project_id":                            "projects.id",
		"elastic_inspections.project_id":                        "projects.id",
		"elk_connections.project_id":                            "projects.id",
		"confluence_connections.project_id":                     "projects.id",
		"confluence_publications.project_id":                    "projects.id",
		"confluence_publications.test_id":                       "tests.id",
		"protected_source_secret_sessions.project_id":           "projects.id",
		"runtime_secret_provisioning_attempts.project_id":       "projects.id",
		"baseline_comparison_snapshots.test_id":                 "tests.id",
		"scenario_comparison_policies.scenario_id":              "scenarios.id",
		"grafana_dashboard_snapshots.test_id":                   "tests.id",
		"local_auth_credentials.user_id":                        "users.id",
		"local_auth_sessions.user_id":                           "users.id",
		"admin_support_requests.project_id":                     "projects.id",
		"admin_support_requests.test_id":                        "tests.id",
		"admin_support_requests.script_id":                      "scripts.id",
		"script_debug_runs.project_id":                          "projects.id",
		"script_debug_runs.script_id":                           "scripts.id",
	} {
		got, ok := byColumn[key]
		if !ok {
			t.Errorf("missing foreign key for %s", key)
			continue
		}
		if target := got.references + "." + got.refColumn; target != want {
			t.Errorf("foreign key %s targets %s, want %s", key, target, want)
		}
	}
	if _, exists := byColumn["monitor_management_polls.id"]; exists {
		t.Error("management poll identity must not reference a project or run identity")
	}
	if got := byColumn["project_live_table_operator_receipts.instance_id"].onDelete; got != "CASCADE" {
		t.Errorf("operator receipt instance ON DELETE = %q, want CASCADE", got)
	}
	if got := byColumn["elk_connections.project_id"].onDelete; got != "CASCADE" {
		t.Errorf("elk_connections.project_id on delete = %q, want CASCADE", got)
	}
	if got := byColumn["user_role_bindings.user_id"].onDelete; got != "CASCADE" {
		t.Errorf("user role binding ON DELETE = %q, want CASCADE", got)
	}
	for _, key := range []string{"local_auth_credentials.user_id", "local_auth_sessions.user_id", "run_archive_collection_intents.test_id", "run_archive_collection_intents.project_id", "run_archive_replica_holds.test_id", "run_archive_replica_holds.project_id", "script_debug_runs.project_id", "script_debug_runs.script_id"} {
		if got := byColumn[key].onDelete; got != "CASCADE" {
			t.Errorf("%s ON DELETE = %q, want CASCADE", key, got)
		}
	}
	for _, key := range []string{"admin_support_requests.project_id", "admin_support_requests.test_id", "admin_support_requests.script_id"} {
		if got := byColumn[key].onDelete; got != "SET NULL" {
			t.Errorf("%s ON DELETE = %q, want SET NULL", key, got)
		}
	}
}

func TestFreshSQLiteSchemaEnforcesEveryDeclaredForeignKey(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	specs, err := postgresForeignKeySpecs()
	if err != nil {
		t.Fatal(err)
	}
	actual := make(map[string]bool, len(specs))
	tables := make(map[string]bool)
	for _, spec := range specs {
		tables[spec.table] = true
	}
	for table := range tables {
		rows, err := store.db.Query("PRAGMA foreign_key_list(" + table + ")")
		if err != nil {
			t.Fatalf("foreign_key_list(%s): %v", table, err)
		}
		for rows.Next() {
			var id, sequence int
			var referencedTable, column, refColumn, onUpdate, onDelete, match string
			if err := rows.Scan(&id, &sequence, &referencedTable, &column, &refColumn, &onUpdate, &onDelete, &match); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			actual[fmt.Sprintf("%s.%s->%s.%s", table, column, referencedTable, refColumn)] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		rows.Close()
	}
	for _, spec := range specs {
		key := fmt.Sprintf("%s.%s->%s.%s", spec.table, spec.column, spec.references, spec.refColumn)
		if !actual[key] {
			t.Errorf("fresh SQLite schema is missing %s", key)
		}
	}
}

func TestPostgresForeignKeyStatementsAreFencedAndValidated(t *testing.T) {
	spec := postgresForeignKeySpec{
		table:      "execution_plan_schedule_occurrences",
		column:     "schedule_id",
		references: "execution_plan_schedules",
		refColumn:  "id",
	}
	add := postgresAddForeignKeyStatement(spec)
	for _, fragment := range []string{
		"pg_constraint",
		"pg_get_constraintdef",
		"constraint_matches",
		`confrelid = 'execution_plan_schedules'::regclass`,
		`confdeltype = 'a'`,
		`confupdtype = 'a'`,
		`confmatchtype = 's'`,
		`NOT constraint_row.condeferrable`,
		`NOT constraint_row.condeferred`,
		`DROP CONSTRAINT`,
		"EXCEPTION WHEN duplicate_object",
		"FOREIGN KEY (\"schedule_id\")",
		"REFERENCES \"execution_plan_schedules\" (\"id\")",
		"NOT VALID",
		"END;\n$apexload$;",
	} {
		if !strings.Contains(add, fragment) {
			t.Errorf("add statement missing %q:\n%s", fragment, add)
		}
	}
	validate := postgresValidateForeignKeyStatement(spec)
	if !strings.Contains(validate, "VALIDATE CONSTRAINT") || !strings.Contains(validate, `ALTER TABLE "execution_plan_schedule_occurrences"`) {
		t.Fatalf("validation statement = %q", validate)
	}
}
