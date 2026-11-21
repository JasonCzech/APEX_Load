package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// Schema lint rules. Each one is a property of the live catalog, checked on a
// freshly migrated database of each dialect:
//
//	L1 every foreign key's child columns are a leading prefix of a non-partial
//	   index, the primary key, or a unique constraint
//	L2 every project_id column leads some non-partial index (or the primary key)
//	L3 no non-unique index duplicates, or is a leading prefix of, another index
//	   or unique constraint on the same table with the same predicate (keys
//	   match only when column and sort direction both match)
//	L4 every project_id and test_id column has a foreign key
//	L5 every table has a primary key
//	L6 every index created by CREATE INDEX is declared in schemaIndexes or the
//	   table DDL (schemaCreateTableStatementsFor)
//	L7 SQLite and PostgreSQL agree on tables, columns, column type family and
//	   nullability, primary keys, index names, foreign keys and delete actions
//	   (PostgreSQL-only check: schema_lint_postgres_integration_test.go)
const (
	schemaLintRuleForeignKeyIndex = "L1"
	schemaLintRuleProjectIndex    = "L2"
	schemaLintRuleRedundantIndex  = "L3"
	schemaLintRuleScopeForeignKey = "L4"
	schemaLintRulePrimaryKey      = "L5"
	schemaLintRuleDeclaredIndex   = "L6"
	schemaLintRuleDialectParity   = "L7"
)

var schemaLintRules = []string{
	schemaLintRuleForeignKeyIndex, schemaLintRuleProjectIndex, schemaLintRuleRedundantIndex,
	schemaLintRuleScopeForeignKey, schemaLintRulePrimaryKey, schemaLintRuleDeclaredIndex,
	schemaLintRuleDialectParity,
}

// schemaLintKey names one finding. Subject formats per rule:
//
//	L1 table.col[,col]   foreign-key child columns
//	L2 table.project_id
//	L3 table.index
//	L4 table.column
//	L5 table
//	L6 table.index
//	L7 aspect:table[.name] where aspect is table, column, type, nullable,
//	   primary_key, index or foreign_key
type schemaLintKey struct {
	rule    string
	subject string
}

func (k schemaLintKey) String() string { return k.rule + " " + k.subject }

type schemaLintFinding struct {
	schemaLintKey
	detail string
}

// schemaLintAllowanceCounts records the size of each rule's allow-list. R8:
// the allow-list only shrinks, so lowering a constant here — together with
// deleting the allowance whose finding was fixed — is the only permitted edit.
// Raising one, or swapping one allowance for another under the same count, is
// a schema-review decision outside this lint; R7 forbids any allowance for a
// table newer than schemaLintBaselineTables.
var schemaLintAllowanceCounts = map[string]int{
	schemaLintRuleForeignKeyIndex: 60,
	schemaLintRuleProjectIndex:    48,
	schemaLintRuleRedundantIndex:  6,
	schemaLintRuleScopeForeignKey: 57,
	schemaLintRulePrimaryKey:      2,
	schemaLintRuleDeclaredIndex:   2,
	schemaLintRuleDialectParity:   14,
}

// schemaLintBaselineTables freezes the 165 tables of schema release v92, the
// release the allow-list was first recorded against. R7: a table created after
// it gets no allowance for any rule, so a finding on a table outside this set
// fails even when an allowance names it, and every allowance must name a
// table in this set. New tables must never be added here — that would make
// them eligible for allowances — so a lint finding on a new table is fixed in
// the schema instead. The set may shrink only when a baseline table is
// dropped, and then schemaLintBaselineTableCount drops with it.
var schemaLintBaselineTables = stringSet(
	"analysis_attempt_journal", "analysis_cleanup_jobs", "analysis_definitions", "analysis_imports",
	"analysis_upload_writers", "app_settings", "appdynamics_connections", "appdynamics_inspections",
	"appdynamics_quota_leases", "appdynamics_quota_pools", "application_repositories",
	"application_secret_provider_metadata", "application_secrets", "applications", "archive_cleanup_jobs",
	"archive_finalization_jobs", "archive_refresh_jobs", "archive_version_cleanup_jobs", "audit_events",
	"authoring_mutation_receipts", "authoring_sessions", "baseline_comparison_snapshots", "bruno_native_import_batches",
	"bruno_source_artifacts", "bruno_source_revisions", "business_key_project_keys", "capacity_approval_locks",
	"capacity_instance_intents", "capacity_reservations", "cloud_connections", "cluster_connections",
	"confluence_connections", "confluence_publications", "correlation_rulesets", "dashboard_definition_revisions",
	"dashboard_definitions", "deleted_test_identities", "deployment_leases", "direct_import_receipts",
	"domain_deployment_targets", "domain_execution_target_allowlist", "domain_feature_policies", "domains",
	"dynatrace_connections", "dynatrace_operations", "dynatrace_scan_reservations", "elastic_inspections",
	"elk_connections", "execution_plan_approvals", "execution_plan_runs", "execution_plan_schedule_occurrences",
	"execution_plan_schedules", "execution_plans", "execution_targets", "external_result_imports",
	"feature_acceptance_records", "feature_evaluation_jobs", "fleet_alert_acks", "fleet_pool_members", "fleet_pools",
	"folders", "generator_metadata", "github_app_installations", "github_check_intents", "github_check_links",
	"github_connection_revocations", "github_connections", "github_script_links", "github_script_sync_claims",
	"github_script_sync_target_claims", "github_script_sync_target_owners", "github_script_sync_targets",
	"github_sync_jobs", "github_webhook_deliveries", "grafana_dashboard_snapshots", "grafana_dashboards",
	"grafana_import_sessions", "import_assets", "live_table_finalizations", "live_table_journal", "live_tables",
	"local_auth_credentials", "local_auth_runtime", "local_auth_sessions", "monitor_bindings",
	"monitor_collection_leases", "monitor_management_polls", "monitor_sources", "monitoring_collectors",
	"object_activity_events", "object_activity_migrations", "object_archive_states", "object_repositories",
	"pod_capacity_reservations", "powerbi_publishes", "preparations", "project_live_table_attachments",
	"project_live_table_instances", "project_live_table_journal", "project_live_table_operator_receipts",
	"project_live_tables", "project_secret_provider_metadata", "project_secrets", "projects", "prometheus_connections",
	"protected_source_secret_sessions", "provisioning_events", "provisioning_requests", "rca_analyses", "rca_critiques",
	"rca_evidence_revisions", "release_sla_waivers", "releases", "replay_artifact_receipts", "replay_session_leases",
	"repository_categories", "reusable_blocks", "reverse_generator_owners", "run_annotations",
	"run_archive_collection_intents", "run_archive_failures", "run_archive_replica_holds", "run_archives",
	"run_evidence_receipts", "run_monitor_batches", "run_monitor_collector_readiness", "run_monitor_jobs",
	"run_monitor_observation_heads", "run_monitor_sessions", "run_rendezvous", "runtime_secret_provisioning_attempts",
	"scenario_comparison_policies", "scenario_data_pool_bindings", "scenario_drafts", "scenario_library_assignments",
	"scenario_library_assignments_releases", "scenario_schedule_approvals", "scenario_schedule_occurrences",
	"scenario_schedules", "scenario_scripts", "scenarios", "scheduler_content_revision", "scheduler_leases",
	"schema_migrations", "script_library_assignments", "script_library_assignments_releases", "script_recordings",
	"scripts", "service_accounts", "shared_data_pool_rows", "shared_data_pools", "start_admission_revision",
	"telemetry_notification_deliveries", "telemetry_notification_events", "telemetry_notification_publications",
	"test_history", "test_interval_summaries", "test_notes", "test_telemetry_policy_segments", "tests",
	"threshold_evaluations", "threshold_incidents", "usage_accounting_snapshots", "user_role_bindings", "users",
)

// schemaLintAllowances are the reviewed exceptions, each with the reason it
// stands. Both dialects share one list: L1-L6 entries must fire identically on
// SQLite (TestSchemaLintSQLite) and PostgreSQL (TestSchemaLintPostgres). L7
// entries describe a known dialect difference, deliberate or a gap awaiting a
// work package, and only the PostgreSQL integration test can see them fire.
var schemaLintAllowances = map[schemaLintKey]string{
	// L1: foreign keys with no index on the child columns (reference.md 9.2).
	{schemaLintRuleForeignKeyIndex, "analysis_definitions.project_id"}:                       "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "appdynamics_connections.project_id"}:                    "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "appdynamics_inspections.project_id"}:                    "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "applications.project_id"}:                               "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "baseline_comparison_snapshots.test_id"}:                 "baseline comparison reads scan snapshots by run; WP2.4 adds (test_id, created_at DESC)",
	{schemaLintRuleForeignKeyIndex, "bruno_native_import_batches.raw_artifact_id"}:           "deleting a import artifact scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "bruno_native_import_batches.sanitized_artifact_id"}:     "deleting a import artifact scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "bruno_source_revisions.parent_revision_id"}:             "deleting an import revision scans revisions for its children; WP2.4 adds (parent_revision_id)",
	{schemaLintRuleForeignKeyIndex, "bruno_source_revisions.raw_artifact_id"}:                "deleting a import artifact scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "bruno_source_revisions.sanitized_artifact_id"}:          "deleting a import artifact scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "confluence_connections.project_id"}:                     "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "confluence_publications.project_id"}:                    "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "domain_deployment_targets.default_execution_target_id"}: "deleting a execution target scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "domain_execution_target_allowlist.execution_target_id"}: "deleting a execution target scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "dynatrace_operations.project_id"}:                       "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "elastic_inspections.project_id"}:                        "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "execution_plan_approvals.plan_id"}:                      "deleting a execution plan scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "execution_plan_schedules.plan_id"}:                      "deleting a execution plan scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "execution_targets.cloud_connection_id"}:                 "deleting a cloud connection scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "execution_targets.cluster_connection_id"}:               "deleting a cluster connection scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "external_result_imports.application_id"}:                "application delete scans external result imports; WP2.4 adds (application_id)",
	{schemaLintRuleForeignKeyIndex, "folders.parent_id"}:                                     "deleting a folder scans folders for its children; WP2.4 adds (parent_id)",
	{schemaLintRuleForeignKeyIndex, "folders.project_id"}:                                    "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "monitor_bindings.project_id"}:                           "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "preparations.project_id"}:                               "secret reference checks scan preparations by project; WP2.4 adds (project_id, state)",
	{schemaLintRuleForeignKeyIndex, "projects.category_id"}:                                  "deleting a repository category scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "projects.domain_id"}:                                    "deleting a domain scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "rca_analyses.project_id"}:                               "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "rca_critiques.project_id"}:                              "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "rca_critiques.test_id"}:                                 "RCA critique reads scan critiques by run; WP2.4 adds (test_id)",
	{schemaLintRuleForeignKeyIndex, "rca_evidence_revisions.project_id"}:                     "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "release_sla_waivers.release_id"}:                        "deleting a release scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "releases.application_id"}:                               "deleting a application scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "repository_categories.domain_id"}:                       "deleting a domain scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "repository_categories.repository_id"}:                   "deleting a application repository scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "run_annotations.project_id"}:                            "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "run_archive_collection_intents.project_id"}:             "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "run_archive_failures.project_id"}:                       "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "run_archive_replica_holds.project_id"}:                  "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "run_monitor_collector_readiness.project_id"}:            "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "run_monitor_sessions.project_id"}:                       "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "run_rendezvous.project_id"}:                             "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "scenario_library_assignments.application_id"}:           "deleting a application scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "scenario_library_assignments_releases.release_id"}:      "deleting a release scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "scenario_schedule_approvals.schedule_id"}:               "deleting a scenario schedule scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "scenario_schedules.last_run_test_id"}:                   "run delete clears last_run_test_id by scanning schedules; WP2.4 adds (last_run_test_id)",
	{schemaLintRuleForeignKeyIndex, "scenario_schedules.release_id"}:                         "release delete scans schedules for children; WP2.4 adds (release_id)",
	{schemaLintRuleForeignKeyIndex, "scenario_schedules.scenario_id"}:                        "ListScenarioSchedules and scenario delete scan schedules; WP2.4 adds (scenario_id, created_at)",
	{schemaLintRuleForeignKeyIndex, "scenario_scripts.script_id"}:                            "deleting a script scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "script_library_assignments.application_id"}:             "deleting a application scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "script_library_assignments_releases.release_id"}:        "deleting a release scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "scripts.folder_id"}:                                     "folder delete scans scripts for children; WP2.4 adds (folder_id)",
	{schemaLintRuleForeignKeyIndex, "scripts.project_id"}:                                    "ListScriptAuthoringSnapshots and project delete scan scripts by project; WP2.4 adds (project_id, created_at DESC, id)",
	{schemaLintRuleForeignKeyIndex, "telemetry_notification_events.project_id"}:              "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "telemetry_notification_publications.project_id"}:        "deleting a project scans this table for child rows; WP2.4 adds a single-column index",
	{schemaLintRuleForeignKeyIndex, "tests.application_id"}:                                  "application delete and project run counts scan every run; WP2.4 adds (application_id)",
	{schemaLintRuleForeignKeyIndex, "tests.folder_id"}:                                       "folder delete scans every run for children; WP2.4 adds (folder_id)",
	{schemaLintRuleForeignKeyIndex, "tests.project_id"}:                                      "ListTests and the project-delete subqueries scan runs by project; WP2.4 adds (project_id, start_time DESC, id)",
	{schemaLintRuleForeignKeyIndex, "tests.release_id"}:                                      "release delete scans every run for children; WP2.4 adds (release_id)",
	{schemaLintRuleForeignKeyIndex, "tests.scenario_id"}:                                     "scenario delete and the scenario run counts scan every run; WP2.4 adds (scenario_id)",

	// L2: project_id columns that lead no non-partial index.
	{schemaLintRuleProjectIndex, "analysis_cleanup_jobs.project_id"}:               "project delete leaves these rows (retainedAfterProjectDeletionTables); WP2.4 adds (project_id) only if a project-scoped read needs it",
	{schemaLintRuleProjectIndex, "analysis_definitions.project_id"}:                "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "appdynamics_connections.project_id"}:             "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "appdynamics_inspections.project_id"}:             "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "applications.project_id"}:                        "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "archive_cleanup_jobs.project_id"}:                "project delete leaves these rows (retainedAfterProjectDeletionTables); WP2.4 adds (project_id) only if a project-scoped read needs it",
	{schemaLintRuleProjectIndex, "archive_finalization_jobs.project_id"}:           "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "archive_refresh_jobs.project_id"}:                "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "archive_version_cleanup_jobs.project_id"}:        "project delete leaves these rows (retainedAfterProjectDeletionTables); WP2.4 adds (project_id) only if a project-scoped read needs it",
	{schemaLintRuleProjectIndex, "authoring_sessions.project_id"}:                  "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "baseline_comparison_snapshots.project_id"}:       "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "confluence_publications.project_id"}:             "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "confluence_connections.project_id"}:              "only the partial idx_confluence_auto_project (auto_publish) leads it, which the per-project list cannot use; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "deleted_test_identities.project_id"}:             "project delete leaves these rows (retainedAfterProjectDeletionTables); WP2.4 adds (project_id) only if a project-scoped read needs it",
	{schemaLintRuleProjectIndex, "dynatrace_operations.project_id"}:                "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "elastic_inspections.project_id"}:                 "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "execution_plan_approvals.project_id"}:            "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "execution_plan_runs.project_id"}:                 "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "execution_plan_schedules.project_id"}:            "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "external_result_imports.project_id"}:             "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "folders.project_id"}:                             "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "github_sync_jobs.project_id"}:                    "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "live_table_finalizations.project_id"}:            "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "live_tables.project_id"}:                         "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "monitor_bindings.project_id"}:                    "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "powerbi_publishes.project_id"}:                   "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "preparations.project_id"}:                        "secret reference checks scan preparations by project; WP2.4 adds (project_id, state)",
	{schemaLintRuleProjectIndex, "project_live_table_instances.project_id"}:        "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "provisioning_requests.project_id"}:               "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "rca_analyses.project_id"}:                        "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "rca_critiques.project_id"}:                       "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "rca_evidence_revisions.project_id"}:              "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "release_sla_waivers.project_id"}:                 "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "run_annotations.project_id"}:                     "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "run_archive_collection_intents.project_id"}:      "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "run_archive_failures.project_id"}:                "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "run_archive_replica_holds.project_id"}:           "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "run_monitor_collector_readiness.project_id"}:     "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "run_monitor_sessions.project_id"}:                "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "run_rendezvous.project_id"}:                      "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "scenario_comparison_policies.project_id"}:        "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "scenario_schedule_approvals.project_id"}:         "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "scenario_schedules.project_id"}:                  "deleteProjectGraphTx deletes these rows by project_id, scanning the table; WP2.4 adds (project_id)",
	{schemaLintRuleProjectIndex, "script_recordings.project_id"}:                   "project delete reaches recordings through script_id; project-scoped reads scan the table; WP2.4 adds (project_id) or records why not",
	{schemaLintRuleProjectIndex, "scripts.project_id"}:                             "ListScriptAuthoringSnapshots and project delete scan scripts by project; WP2.4 adds (project_id, created_at DESC, id)",
	{schemaLintRuleProjectIndex, "telemetry_notification_events.project_id"}:       "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "telemetry_notification_publications.project_id"}: "same gap as its L1 project foreign key: project delete and project-scoped reads scan the table; WP2.4 indexes it",
	{schemaLintRuleProjectIndex, "tests.project_id"}:                               "ListTests and the project-delete subqueries scan runs by project; WP2.4 adds (project_id, start_time DESC, id)",

	// L3: redundant non-unique indexes (WP2.2).
	{schemaLintRuleRedundantIndex, "bruno_source_artifacts.idx_bruno_artifacts_project_hash"}:                                   "identical to the table UNIQUE on the same columns; WP2.2 drops it",
	{schemaLintRuleRedundantIndex, "dynatrace_connections.idx_dynatrace_connections_project"}:                                   "leading prefix of UNIQUE(project_id, name); WP2.2 drops it",
	{schemaLintRuleRedundantIndex, "elk_connections.idx_elk_connections_project"}:                                               "leading prefix of UNIQUE(project_id, name); WP2.2 drops it",
	{schemaLintRuleRedundantIndex, "execution_plan_schedule_occurrences.idx_execution_plan_schedule_occurrences_schedule_time"}: "identical to UNIQUE(schedule_id, planned_at); WP2.2 drops it",
	{schemaLintRuleRedundantIndex, "fleet_pool_members.idx_fleet_pool_members_pool"}:                                            "leading prefix of UNIQUE(pool_id, generator_id); WP2.2 drops it",
	{schemaLintRuleRedundantIndex, "scenario_schedule_occurrences.idx_scenario_schedule_occurrences_schedule_time"}:             "identical to UNIQUE(schedule_id, planned_at); WP2.2 drops it",

	// L4: project_id / test_id with no foreign key. Seeded from
	// retainedAfterProjectDeletionTables, retainedAfterTestDeletionTables
	// (sqlite_deletion_graph_coverage_test.go) and cmd/datamodeldoc logicalRefs.
	{schemaLintRuleScopeForeignKey, "analysis_attempt_journal.project_id"}:            "Exact writer/publication proof survives project deletion; retained after project delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "analysis_cleanup_jobs.project_id"}:               "Physical analytics cleanup must outlive project metadata; retained after project delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "analysis_upload_writers.project_id"}:             "Exact upload owners survive project deletion; retained after project delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "archive_cleanup_jobs.project_id"}:                "physical archive cleanup job that must outlive its project, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "archive_cleanup_jobs.test_id"}:                   "physical archive cleanup job that must outlive its run, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "archive_finalization_jobs.project_id"}:           "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "archive_refresh_jobs.project_id"}:                "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "archive_version_cleanup_jobs.project_id"}:        "physical archive cleanup job that must outlive its project, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "archive_version_cleanup_jobs.test_id"}:           "physical archive cleanup job that must outlive its run, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "audit_events.project_id"}:                        "immutable governance evidence that outlives its project, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "authoring_sessions.project_id"}:                  "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "baseline_comparison_snapshots.project_id"}:       "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "capacity_instance_intents.test_id"}:              "capacity intent outlives its run until the instance is released, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "capacity_reservations.project_id"}:               "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "correlation_rulesets.project_id"}:                "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "dashboard_definition_revisions.project_id"}:      "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "dashboard_definitions.project_id"}:               "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "deleted_test_identities.project_id"}:             "Written by the delete itself so a deleted run's ID never moves to another project; retained after project delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "deleted_test_identities.test_id"}:                "Written by deleteTestGraphTx so a deleted run's ID never moves to another project; retained after run delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "execution_plan_approvals.project_id"}:            "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "execution_plan_runs.project_id"}:                 "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "execution_plan_schedule_occurrences.project_id"}: "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "execution_plan_schedules.project_id"}:            "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "execution_plans.project_id"}:                     "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "external_result_imports.project_id"}:             "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "github_check_intents.test_id"}:                   "run delete applies a guard before removing these rows (deleteTestGraphTx); WP4.5 stop condition, owner decides",
	{schemaLintRuleScopeForeignKey, "github_check_links.test_id"}:                     "run delete applies a guard before removing these rows (deleteTestGraphTx); WP4.5 stop condition, owner decides",
	{schemaLintRuleScopeForeignKey, "github_sync_jobs.project_id"}:                    "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "grafana_dashboard_snapshots.project_id"}:         "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "grafana_dashboards.project_id"}:                  "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "grafana_import_sessions.project_id"}:             "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "live_table_finalizations.project_id"}:            "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "live_tables.project_id"}:                         "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "live_tables.test_id"}:                            "run-owned; deleteTestGraphTx removes the rows explicitly; WP4.5 pre-classifies test_id as cascade",
	{schemaLintRuleScopeForeignKey, "monitoring_collectors.project_id"}:               "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "object_activity_events.project_id"}:              "Safe activity history follows audit retention independently of project deletion; retained after project delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "object_repositories.project_id"}:                 "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "pod_capacity_reservations.test_id"}:              "Reconciler also drains claims whose test record has been deleted; retained after run delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "powerbi_publishes.project_id"}:                   "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "powerbi_publishes.test_id"}:                      "run-owned; deleteTestGraphTx removes the rows explicitly; WP4.5 pre-classifies test_id as cascade",
	{schemaLintRuleScopeForeignKey, "project_live_table_attachments.project_id"}:      "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "project_live_table_attachments.test_id"}:         "Detached bounded retry tombstones are reconciled by the project service; retained after run delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "project_live_table_instances.project_id"}:        "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "provisioning_requests.project_id"}:               "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "release_sla_waivers.project_id"}:                 "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "replay_artifact_receipts.project_id"}:            "Exact-generation cleanup and unknown writers outlive their project; retained after project delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "replay_session_leases.project_id"}:               "lease outlives its project (project delete only expires it), so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "reusable_blocks.project_id"}:                     "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "run_evidence_receipts.test_id"}:                  "Tombstoned in deleteTestGraphTx; they outlive the run so a late upload is refused; retained after run delete, so no foreign key (WP4.5: leave)",
	{schemaLintRuleScopeForeignKey, "runtime_secret_provisioning_attempts.test_id"}:   "run-owned; deleteTestGraphTx removes the rows explicitly; WP4.5 pre-classifies test_id as cascade",
	{schemaLintRuleScopeForeignKey, "scenario_comparison_policies.project_id"}:        "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "scenario_drafts.project_id"}:                     "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "scenario_schedule_approvals.project_id"}:         "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "scenario_schedule_occurrences.project_id"}:       "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "scenario_schedules.project_id"}:                  "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "script_recordings.project_id"}:                   "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",
	{schemaLintRuleScopeForeignKey, "usage_accounting_snapshots.project_id"}:          "project-owned; deleteProjectGraphTx removes the rows explicitly and nothing constrains project_id; WP4.5 classifies it",

	// L5: tables with no primary key.
	{schemaLintRulePrimaryKey, "test_history"}:            "per-run metric points read and trimmed by test_id and time, never addressed by row; no key needed",
	{schemaLintRulePrimaryKey, "test_interval_summaries"}: "interval rows are deleted per run, not per row; README non-goal: no key until replication needs one",

	// L6: indexes created only on request paths (see schemaLintRunLazySchemaDDL).
	{schemaLintRuleDeclaredIndex, "dynatrace_operations.idx_dynatrace_operations_poll"}:       "created only by EnsureDynatraceOperationSchema on a request path; WP0.5 moves it into schemaIndexes",
	{schemaLintRuleDeclaredIndex, "appdynamics_inspections.idx_appdynamics_inspections_poll"}: "created only by EnsureMonitorInspectionSchema on a request path; WP0.5 moves it into schemaIndexes",

	// L7: deliberate or known SQLite/PostgreSQL differences.
	{schemaLintRuleDialectParity, "column:audit_events.insert_seq=postgres-only"}:                           "PostgreSQL-only insertion-order tiebreak (ensurePostgresInsertSeq); SQLite rowid already numbers rows in insertion order",
	{schemaLintRuleDialectParity, "column:object_activity_events.insert_seq=postgres-only"}:                 "PostgreSQL-only insertion-order tiebreak (ensurePostgresInsertSeq); SQLite rowid already numbers rows in insertion order",
	{schemaLintRuleDialectParity, "type:scenario_scripts.transaction_response_time_sla_ms=float8/float4"}:   "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.avg_response_ms=float8/float4"}:             "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.controller_fanout_lag_ms=float8/float4"}:    "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.error_pct=float8/float4"}:                   "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.generator_processing_lag_ms=float8/float4"}: "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.p50_ms=float8/float4"}:                      "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.p90_ms=float8/float4"}:                      "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.p95_ms=float8/float4"}:                      "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.p99_ms=float8/float4"}:                      "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.sample_age_ms=float8/float4"}:               "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.tps=float8/float4"}:                         "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
	{schemaLintRuleDialectParity, "type:test_interval_summaries.transport_lag_ms=float8/float4"}:            "SQLite REAL is an 8-byte float but the rewriter leaves PostgreSQL REAL (4-byte); parity gap with no work package yet",
}

// schemaLintDeclaredIndexPattern names the index a CREATE INDEX statement makes.
var schemaLintDeclaredIndexPattern = regexp.MustCompile(`(?i)\bCREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_][a-z0-9_]*)`)

// schemaLintDeclaredIndexes returns every index name the boot schema declares:
// the table DDL list, the column migrations, schemaIndexes and the data-pool
// paging index init() creates ahead of its backfill. The lazy Ensure*Schema
// functions are deliberately not sources — DDL on a request path is exactly
// what L6 reports.
func schemaLintDeclaredIndexes(dialect storeDialect) map[string]struct{} {
	var statements []string
	statements = append(statements, schemaCreateTableStatementsFor(dialect)...)
	for _, migration := range schemaColumnMigrations() {
		statements = append(statements, migration.statement(dialect))
	}
	for _, index := range schemaIndexes {
		statements = append(statements, index.query)
	}
	statements = append(statements, dataPoolRowsPageIndex.query)
	declared := map[string]struct{}{}
	for _, statement := range statements {
		for _, match := range schemaLintDeclaredIndexPattern.FindAllStringSubmatch(statement, -1) {
			declared[strings.ToLower(match[1])] = struct{}{}
		}
	}
	return declared
}

// schemaLintRunLazySchemaDDL runs every Ensure*Schema function that request
// paths call before touching their tables.
//
// L6 and lazily created indexes: idx_dynatrace_operations_poll and
// idx_appdynamics_inspections_poll are created only by
// EnsureDynatraceOperationSchema / EnsureMonitorInspectionSchema on a request
// path, so a freshly opened database does not have them while every installation
// that has served those requests does. The lint models a database that has
// served traffic — it runs the lazy DDL first — so those indexes appear in the
// catalog, L6 reports them as undeclared, and their allowances document the gap
// until WP0.5 moves them into schemaIndexes. Running the lazy DDL also keeps the
// L1-L5 findings stable whether or not those request paths ran.
func schemaLintRunLazySchemaDDL(t *testing.T, store *SQLiteStore) {
	t.Helper()
	for name, ensure := range map[string]func() error{
		"EnsureDynatraceOperationSchema":   store.EnsureDynatraceOperationSchema,
		"EnsureMonitorInspectionSchema":    store.EnsureMonitorInspectionSchema,
		"EnsureElasticInspectionSchema":    store.EnsureElasticInspectionSchema,
		"EnsurePrometheusInspectionSchema": store.EnsurePrometheusInspectionSchema,
		"EnsurePrometheusSchema":           store.EnsurePrometheusSchema,
		"ensureMonitorQuotaSchema":         store.ensureMonitorQuotaSchema,
	} {
		if err := ensure(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// schemaLintCatalogFindings evaluates L1-L6 on one catalog.
func schemaLintCatalogFindings(catalog *SchemaCatalog, declaredIndexes map[string]struct{}) []schemaLintFinding {
	var findings []schemaLintFinding
	add := func(rule, subject, detail string) {
		findings = append(findings, schemaLintFinding{schemaLintKey{rule, subject}, detail})
	}
	for _, name := range catalog.TableNames() {
		table := catalog.Tables[name]
		// L1
		for _, foreignKey := range table.ForeignKeys {
			if !schemaLintKeyCovered(table, foreignKey.Columns) {
				add(schemaLintRuleForeignKeyIndex, name+"."+strings.Join(foreignKey.Columns, ","),
					fmt.Sprintf("foreign key to %s has no index leading on its columns", foreignKey.ParentTable))
			}
		}
		// L2
		if table.Column("project_id") != nil && !schemaLintColumnLeadsIndex(table, "project_id") {
			add(schemaLintRuleProjectIndex, name+".project_id", "no non-partial index or key leads on project_id")
		}
		// L3
		for _, index := range table.Indexes {
			if covering := schemaLintRedundantWith(table, index); covering != "" {
				add(schemaLintRuleRedundantIndex, name+"."+index.Name, "redundant with "+covering)
			}
		}
		// L4
		for _, column := range []string{"project_id", "test_id"} {
			if table.Column(column) != nil && !schemaLintHasForeignKey(table, column) {
				add(schemaLintRuleScopeForeignKey, name+"."+column, column+" has no foreign key")
			}
		}
		// L5
		if len(table.PrimaryKey) == 0 {
			add(schemaLintRulePrimaryKey, name, "table has no primary key")
		}
		// L6
		for _, index := range table.Indexes {
			if index.Origin != CatalogIndexOriginCreateIndex {
				continue
			}
			if _, ok := declaredIndexes[strings.ToLower(index.Name)]; !ok {
				add(schemaLintRuleDeclaredIndex, name+"."+index.Name, "index is not declared in schemaIndexes or the table DDL")
			}
		}
	}
	return findings
}

// schemaLintKeyCandidates returns every index-like structure that can serve a
// lookup on the table: its indexes plus the primary key (a SQLite rowid
// primary key has no separate index entry).
func schemaLintKeyCandidates(table *CatalogTable) []CatalogIndex {
	candidates := append([]CatalogIndex(nil), table.Indexes...)
	if len(table.PrimaryKey) > 0 {
		candidates = append(candidates, CatalogIndex{Name: "PRIMARY KEY", Columns: table.PrimaryKey, Unique: true, Origin: CatalogIndexOriginPrimaryKey})
	}
	return candidates
}

func schemaLintKeyCovered(table *CatalogTable, columns []string) bool {
	want := append([]string(nil), columns...)
	sort.Strings(want)
	for _, candidate := range schemaLintKeyCandidates(table) {
		if candidate.Partial || len(candidate.Columns) < len(want) {
			continue
		}
		lead := append([]string(nil), candidate.Columns[:len(want)]...)
		sort.Strings(lead)
		if strings.Join(lead, "\x00") == strings.Join(want, "\x00") {
			return true
		}
	}
	return false
}

// schemaLintColumnLeadsIndex reports whether a non-partial index or key leads
// on the column. A partial index serves only queries that repeat its
// predicate, so it cannot serve a plain `WHERE project_id = ?`.
func schemaLintColumnLeadsIndex(table *CatalogTable, column string) bool {
	for _, candidate := range schemaLintKeyCandidates(table) {
		if !candidate.Partial && len(candidate.Columns) > 0 && candidate.Columns[0] == column {
			return true
		}
	}
	return false
}

// schemaLintRedundantWith names the index or key that makes a non-unique index
// redundant: same predicate and the index's keys are a leading prefix of (or
// equal to) the other's, where two keys match only if column and sort
// direction both match. Of two identical non-unique indexes only the later
// name is reported. Expression indexes are never compared.
func schemaLintRedundantWith(table *CatalogTable, index CatalogIndex) string {
	if index.Unique || index.Expression {
		return ""
	}
	for _, other := range schemaLintKeyCandidates(table) {
		if other.Name == index.Name || other.Expression || other.Partial != index.Partial || other.Predicate != index.Predicate {
			continue
		}
		if len(index.Columns) > len(other.Columns) || !slices.Equal(schemaLintKeys(index), schemaLintKeys(other)[:len(index.Columns)]) {
			continue
		}
		if len(index.Columns) == len(other.Columns) && !other.Unique && index.Name < other.Name {
			continue
		}
		return other.Name
	}
	return ""
}

// schemaLintKeys renders each index key as its column (or "<expr>") with a
// " DESC" suffix when it sorts descending.
func schemaLintKeys(index CatalogIndex) []string {
	keys := make([]string, len(index.Columns))
	for k, column := range index.Columns {
		if column == "" {
			column = "<expr>"
		}
		if k < len(index.Descending) && index.Descending[k] {
			column += " DESC"
		}
		keys[k] = column
	}
	return keys
}

func schemaLintHasForeignKey(table *CatalogTable, column string) bool {
	for _, foreignKey := range table.ForeignKeys {
		for _, child := range foreignKey.Columns {
			if child == column {
				return true
			}
		}
	}
	return false
}

// schemaLintTypeFamily folds a column type onto the storage family it has on
// its dialect, so L7 compares what each engine stores rather than spelling.
//
//   - SQLite INTEGER is always 64-bit and the rewriter widens every DDL INTEGER
//     to BIGINT, so SQLite integers and PostgreSQL bigint are "int64"; a
//     PostgreSQL integer/smallint is "int32" and does not match.
//   - SQLite REAL is an 8-byte float ("float8"); PostgreSQL real is 4-byte
//     ("float4") and does not match, double precision does.
//   - Times: SQLite has no zone-aware/naive distinction, and R6 makes every
//     time UTC, so any SQLite time spelling (DATETIME, TIMESTAMP, ...) is
//     "timestamptz" — the PostgreSQL type the rewriter gives DATETIME. A
//     PostgreSQL timestamp without time zone is "timestamp_naive" and does
//     not match (the defect WP0.5 repairs); DATE is "date" on both sides.
//   - The rewriter turns a fixed set of SQLite INTEGER flags into PostgreSQL
//     BOOLEAN, which R6 sanctions ("BOOLEAN on PostgreSQL and INTEGER on
//     SQLite"), so PostgreSQL boolean is "int64" here too.
func schemaLintTypeFamily(dialect, declared string) string {
	value := strings.ToLower(strings.TrimSpace(declared))
	if open := strings.IndexByte(value, '('); open >= 0 {
		value = strings.TrimSpace(value[:open])
	}
	if dialect == string(storeDialectPostgres) {
		switch value {
		case "bigint", "boolean":
			return "int64"
		case "integer", "smallint":
			return "int32"
		case "double precision":
			return "float8"
		case "real":
			return "float4"
		case "text", "character varying", "character":
			return "text"
		case "timestamp with time zone":
			return "timestamptz"
		case "timestamp without time zone":
			return "timestamp_naive"
		case "date":
			return "date"
		case "bytea":
			return "blob"
		default:
			return value
		}
	}
	// SQLite: the column-affinity rules, with DATETIME and BOOLEAN given their
	// intended family instead of NUMERIC affinity.
	switch {
	case value == "":
		return "untyped"
	case strings.Contains(value, "int"), strings.Contains(value, "bool"):
		return "int64"
	case strings.Contains(value, "char"), strings.Contains(value, "clob"), strings.Contains(value, "text"):
		return "text"
	case strings.Contains(value, "blob"), value == "bytea":
		// BYTEA is the PostgreSQL spelling some DDL uses on both dialects;
		// SQLite gives it NUMERIC affinity, which stores blob values unchanged.
		return "blob"
	case strings.Contains(value, "real"), strings.Contains(value, "float"), strings.Contains(value, "double"):
		return "float8"
	case strings.Contains(value, "datetime"), strings.Contains(value, "timestamp"):
		return "timestamptz"
	case value == "date":
		return "date"
	default:
		return value
	}
}

// schemaLintParityFindings evaluates L7 between a SQLite and a PostgreSQL
// catalog of the same release. Every subject ends in "=<discriminator>" naming
// the observed difference (the side that has the object, or SQLite/PostgreSQL
// values), so an allowance covers that exact difference and a later drift of
// the same object to another shape fires anew.
//
// Not compared: column defaults, partial-index predicates and expression-key
// text. SQLite keeps each as the source text it was written in while
// PostgreSQL stores a deparsed form (added casts such as ”::text, extra
// parentheses, TRUE for 1), and no normalisation of the two is reliable
// enough to gate on. The partial and expression flags are compared instead.
func schemaLintParityFindings(sqliteCatalog, postgresCatalog *SchemaCatalog) []schemaLintFinding {
	var findings []schemaLintFinding
	add := func(aspect, subject, discriminator, detail string) {
		findings = append(findings, schemaLintFinding{schemaLintKey{schemaLintRuleDialectParity, aspect + ":" + subject + "=" + discriminator}, detail})
	}
	onlyOn := func(sqlitePresent bool) string {
		if sqlitePresent {
			return "sqlite-only"
		}
		return "postgres-only"
	}
	names := map[string]struct{}{}
	for name := range sqliteCatalog.Tables {
		names[name] = struct{}{}
	}
	for name := range postgresCatalog.Tables {
		names[name] = struct{}{}
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	for _, name := range sorted {
		lite, pg := sqliteCatalog.Tables[name], postgresCatalog.Tables[name]
		if lite == nil || pg == nil {
			add("table", name, onlyOn(lite != nil), "table exists on one dialect only")
			continue
		}
		for _, column := range lite.Columns {
			other := pg.Column(column.Name)
			if other == nil {
				add("column", name+"."+column.Name, onlyOn(true), "column exists on SQLite only")
				continue
			}
			if l, p := schemaLintTypeFamily(sqliteCatalog.Dialect, column.Type), schemaLintTypeFamily(postgresCatalog.Dialect, other.Type); l != p {
				add("type", name+"."+column.Name, l+"/"+p, fmt.Sprintf("SQLite %q vs PostgreSQL %q", column.Type, other.Type))
			}
			// A PostgreSQL primary key implies NOT NULL; SQLite only enforces it
			// for INTEGER PRIMARY KEY. Compare declared nullability elsewhere.
			if column.PrimaryKeyPosition == 0 && other.PrimaryKeyPosition == 0 && column.Nullable != other.Nullable {
				add("nullable", name+"."+column.Name, schemaLintNullability(column.Nullable)+"/"+schemaLintNullability(other.Nullable),
					"SQLite/PostgreSQL nullability differs")
			}
		}
		for _, column := range pg.Columns {
			if lite.Column(column.Name) == nil {
				add("column", name+"."+column.Name, onlyOn(false), "column exists on PostgreSQL only")
			}
		}
		if l, p := strings.Join(lite.PrimaryKey, ","), strings.Join(pg.PrimaryKey, ","); l != p {
			add("primary_key", name, "("+l+")/("+p+")", "SQLite/PostgreSQL primary keys differ")
		}
		// UNIQUE constraints are named by each engine (sqlite_autoindex_* vs
		// *_key), so they are matched by their key list.
		liteUnique, pgUnique := schemaLintUniqueConstraints(lite), schemaLintUniqueConstraints(pg)
		for keys := range liteUnique {
			if !pgUnique[keys] {
				add("unique", name+"."+keys, onlyOn(true), "UNIQUE constraint exists on SQLite only")
			}
		}
		for keys := range pgUnique {
			if !liteUnique[keys] {
				add("unique", name+"."+keys, onlyOn(false), "UNIQUE constraint exists on PostgreSQL only")
			}
		}
		liteIndexes, pgIndexes := schemaLintCreatedIndexes(lite), schemaLintCreatedIndexes(pg)
		for indexName, index := range liteIndexes {
			other, ok := pgIndexes[indexName]
			if !ok {
				add("index", name+"."+indexName, onlyOn(true), "index exists on SQLite only")
				continue
			}
			if l, p := schemaLintDescribeIndex(index), schemaLintDescribeIndex(other); l != p {
				add("index", name+"."+indexName, l+"/"+p, "SQLite/PostgreSQL index shape differs")
			}
		}
		for indexName := range pgIndexes {
			if _, ok := liteIndexes[indexName]; !ok {
				add("index", name+"."+indexName, onlyOn(false), "index exists on PostgreSQL only")
			}
		}
		liteKeys, pgKeys := schemaLintForeignKeysByColumns(lite), schemaLintForeignKeysByColumns(pg)
		for columns, key := range liteKeys {
			other, ok := pgKeys[columns]
			if !ok {
				add("foreign_key", name+"."+columns, onlyOn(true), "foreign key exists on SQLite only")
				continue
			}
			if l, p := schemaLintDescribeForeignKey(key), schemaLintDescribeForeignKey(other); l != p {
				add("foreign_key", name+"."+columns, l+"/"+p, "SQLite/PostgreSQL foreign key differs")
			}
		}
		for columns := range pgKeys {
			if _, ok := liteKeys[columns]; !ok {
				add("foreign_key", name+"."+columns, onlyOn(false), "foreign key exists on PostgreSQL only")
			}
		}
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].subject < findings[j].subject })
	return findings
}

func schemaLintNullability(nullable bool) string {
	if nullable {
		return "NULL"
	}
	return "NOT NULL"
}

// schemaLintCreatedIndexes keeps CREATE INDEX indexes only. Constraint-backed
// indexes carry engine-chosen names (sqlite_autoindex_* vs *_pkey / *_key);
// L7 compares them through the primary key and schemaLintUniqueConstraints.
func schemaLintCreatedIndexes(table *CatalogTable) map[string]CatalogIndex {
	out := map[string]CatalogIndex{}
	for _, index := range table.Indexes {
		if index.Origin == CatalogIndexOriginCreateIndex {
			out[index.Name] = index
		}
	}
	return out
}

// schemaLintUniqueConstraints returns the key lists of a table's UNIQUE
// constraints (not CREATE UNIQUE INDEX, which L7 compares by name).
func schemaLintUniqueConstraints(table *CatalogTable) map[string]bool {
	out := map[string]bool{}
	for _, index := range table.Indexes {
		if index.Origin == CatalogIndexOriginUnique {
			out[strings.Join(schemaLintKeys(index), ",")] = true
		}
	}
	return out
}

// schemaLintDescribeIndex is the comparable shape of an index: its keys with
// direction, uniqueness, and the partial and expression flags.
func schemaLintDescribeIndex(index CatalogIndex) string {
	shape := "(" + strings.Join(schemaLintKeys(index), ",") + ")"
	if index.Unique {
		shape += " unique"
	}
	if index.Partial {
		shape += " partial"
	}
	if index.Expression {
		shape += " expression"
	}
	return shape
}

func schemaLintDescribeForeignKey(key CatalogForeignKey) string {
	return fmt.Sprintf("%s(%s) ON DELETE %s", key.ParentTable, strings.Join(key.ParentColumns, ","), key.OnDelete)
}

func schemaLintForeignKeysByColumns(table *CatalogTable) map[string]CatalogForeignKey {
	out := map[string]CatalogForeignKey{}
	for _, key := range table.ForeignKeys {
		out[strings.Join(key.Columns, ",")] = key
	}
	return out
}

// assertSchemaLintFindingsAllowed fails on every finding of the given rules
// without an allowance, and on every allowance of those rules that no longer
// fires (a stale allowance must be deleted and its rule's count lowered).
func assertSchemaLintFindingsAllowed(t *testing.T, label string, findings []schemaLintFinding, rules ...string) {
	t.Helper()
	verdict := checkSchemaLintFindings(findings, schemaLintAllowances, schemaLintBaselineTables, rules...)
	for _, duplicate := range verdict.duplicates {
		t.Errorf("%s: duplicate lint finding %s", label, duplicate)
	}
	if len(verdict.newTable) > 0 {
		t.Errorf("%s: %d schema lint findings are on tables newer than the v92 baseline; R7 accepts no allowance for a new table, so fix the schema:\n\t%s",
			label, len(verdict.newTable), strings.Join(verdict.newTable, "\n\t"))
	}
	if len(verdict.unallowed) > 0 {
		t.Errorf("%s: %d schema lint findings have no allowance; fix the schema (the allow-list only shrinks, R8):\n\t%s",
			label, len(verdict.unallowed), strings.Join(verdict.unallowed, "\n\t"))
	}
	if len(verdict.stale) > 0 {
		t.Errorf("%s: %d schema lint allowances no longer fire; delete them and lower schemaLintAllowanceCounts (R8):\n\t%s",
			label, len(verdict.stale), strings.Join(verdict.stale, "\n\t"))
	}
}

type schemaLintVerdict struct {
	duplicates, newTable, unallowed, stale []string
}

// checkSchemaLintFindings classifies findings of the given rules against an
// allow-list and the frozen table baseline. A finding on a table outside the
// baseline is reported as newTable whether or not an allowance names it (R7);
// otherwise it needs an allowance. An in-scope allowance that did not fire is
// stale.
func checkSchemaLintFindings(findings []schemaLintFinding, allowances map[schemaLintKey]string, baseline map[string]struct{}, rules ...string) schemaLintVerdict {
	inScope := map[string]bool{}
	for _, rule := range rules {
		inScope[rule] = true
	}
	var verdict schemaLintVerdict
	fired := map[schemaLintKey]bool{}
	for _, finding := range findings {
		if fired[finding.schemaLintKey] {
			verdict.duplicates = append(verdict.duplicates, finding.schemaLintKey.String())
		}
		fired[finding.schemaLintKey] = true
		described := fmt.Sprintf("%s (%s)", finding.schemaLintKey, finding.detail)
		if _, old := baseline[schemaLintSubjectTable(finding.schemaLintKey)]; !old {
			verdict.newTable = append(verdict.newTable, described)
			continue
		}
		if _, ok := allowances[finding.schemaLintKey]; !ok {
			verdict.unallowed = append(verdict.unallowed, described)
		}
	}
	for key := range allowances {
		if inScope[key.rule] && !fired[key] {
			verdict.stale = append(verdict.stale, key.String())
		}
	}
	sort.Strings(verdict.duplicates)
	sort.Strings(verdict.newTable)
	sort.Strings(verdict.unallowed)
	sort.Strings(verdict.stale)
	return verdict
}

// schemaLintSubjectTable extracts the table a finding or allowance is about:
// the subject without an L7 "aspect:" prefix, up to the first '.' or '='.
func schemaLintSubjectTable(key schemaLintKey) string {
	subject := key.subject
	if key.rule == schemaLintRuleDialectParity {
		if colon := strings.IndexByte(subject, ':'); colon >= 0 {
			subject = subject[colon+1:]
		}
	}
	if end := strings.IndexAny(subject, ".="); end >= 0 {
		subject = subject[:end]
	}
	return subject
}

func openSchemaLintSQLiteStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "schema-lint.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	schemaLintRunLazySchemaDDL(t, store)
	return store
}

// TestSchemaLintSQLite runs L1-L6 against a freshly migrated SQLite database.
func TestSchemaLintSQLite(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertSchemaLintBaselineTablesPresent(t, catalog)
	findings := schemaLintCatalogFindings(catalog, schemaLintDeclaredIndexes(storeDialectSQLite))
	assertSchemaLintFindingsAllowed(t, "SQLite", findings,
		schemaLintRuleForeignKeyIndex, schemaLintRuleProjectIndex, schemaLintRuleRedundantIndex,
		schemaLintRuleScopeForeignKey, schemaLintRulePrimaryKey, schemaLintRuleDeclaredIndex)
}

// schemaLintBaselineTableCount is the size of schemaLintBaselineTables: 165 at
// v92 and never more. It may only be lowered, together with removing a
// dropped table from the baseline.
const schemaLintBaselineTableCount = 165

// TestSchemaLintBaselineNeverGrows pins the frozen baseline. Growing it would
// let a new table carry allowances, which R7 forbids.
func TestSchemaLintBaselineNeverGrows(t *testing.T) {
	const v92Tables = 165
	if schemaLintBaselineTableCount > v92Tables {
		t.Errorf("schemaLintBaselineTableCount = %d exceeds the %d tables of v92; new tables must never be added to the baseline (R7/R8) — fix the lint finding instead",
			schemaLintBaselineTableCount, v92Tables)
	}
	if got := len(schemaLintBaselineTables); got != schemaLintBaselineTableCount {
		t.Errorf("schemaLintBaselineTables has %d tables, recorded %d; new tables must never be added to the baseline (R7/R8) — fix the lint finding instead. Remove a table only when it is dropped, and lower the count with it",
			got, schemaLintBaselineTableCount)
	}
}

// assertSchemaLintBaselineTablesPresent fails when a baseline table is
// missing from the live catalog: a dropped table leaves the baseline with it.
func assertSchemaLintBaselineTablesPresent(t *testing.T, catalog *SchemaCatalog) {
	t.Helper()
	var missing []string
	for table := range schemaLintBaselineTables {
		if catalog.Table(table) == nil {
			missing = append(missing, table)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("%s catalog lacks baseline tables %v; remove a dropped table from schemaLintBaselineTables and lower schemaLintBaselineTableCount",
			catalog.Dialect, missing)
	}
}

// TestSchemaLintAllowanceCountsAreRecorded pins each rule's allow-list size, so
// growing an allow-list is a visible decision (R8), and rejects placeholder
// reasons.
func TestSchemaLintAllowanceCountsAreRecorded(t *testing.T) {
	known := map[string]bool{}
	for _, rule := range schemaLintRules {
		known[rule] = true
	}
	counts := map[string]int{}
	for key, reason := range schemaLintAllowances {
		if !known[key.rule] {
			t.Errorf("allowance %s names an unknown rule", key)
		}
		counts[key.rule]++
		if _, ok := schemaLintBaselineTables[schemaLintSubjectTable(key)]; !ok {
			t.Errorf("allowance %s names table %q outside the v92 baseline; R7 allows no allowance for a new table",
				key, schemaLintSubjectTable(key))
		}
		trimmed := strings.TrimSpace(reason)
		if len(trimmed) < 20 || strings.Contains(strings.ToUpper(trimmed), "TODO") || strings.Contains(trimmed, "\n") {
			t.Errorf("allowance %s needs a real one-line reason, got %q", key, reason)
		}
	}
	for _, rule := range schemaLintRules {
		if counts[rule] != schemaLintAllowanceCounts[rule] {
			t.Errorf("rule %s has %d allowances, recorded %d; the allow-list only shrinks (R8) — update the recorded count only alongside a reviewed change",
				rule, counts[rule], schemaLintAllowanceCounts[rule])
		}
	}
	if len(schemaLintAllowanceCounts) != len(schemaLintRules) {
		t.Errorf("schemaLintAllowanceCounts covers %d rules, want %d", len(schemaLintAllowanceCounts), len(schemaLintRules))
	}
}

func schemaLintFindingKeys(findings []schemaLintFinding) []string {
	keys := make([]string, 0, len(findings))
	for _, finding := range findings {
		keys = append(keys, finding.schemaLintKey.String())
	}
	sort.Strings(keys)
	return keys
}

// TestSchemaLintRulesFlagSyntheticViolations pins every L1-L6 rule, and the
// cases each must not flag, on a hand-built catalog independent of the schema.
func TestSchemaLintRulesFlagSyntheticViolations(t *testing.T) {
	index := func(name string, unique bool, columns ...string) CatalogIndex {
		return CatalogIndex{Name: name, Columns: columns, Unique: unique, Origin: CatalogIndexOriginCreateIndex}
	}
	partial := func(i CatalogIndex, predicate string) CatalogIndex {
		i.Partial, i.Predicate = true, predicate
		return i
	}
	expression := index("idx_children_expr", false, "", "name")
	expression.Expression = true
	expressionTwin := expression
	expressionTwin.Name = "idx_children_expr_twin"
	catalog := &SchemaCatalog{Dialect: "synthetic", Tables: map[string]*CatalogTable{
		"children": {
			Name: "children",
			Columns: []CatalogColumn{{Name: "id", PrimaryKeyPosition: 1}, {Name: "project_id"}, {Name: "test_id"},
				{Name: "parent_id"}, {Name: "other_id"}, {Name: "pair_a"}, {Name: "pair_b"}, {Name: "name"}, {Name: "created_at"}},
			PrimaryKey: []string{"id"},
			ForeignKeys: []CatalogForeignKey{
				{Columns: []string{"project_id"}, ParentTable: "projects", OnDelete: "CASCADE"}, // covered by idx_children_project
				{Columns: []string{"parent_id"}, ParentTable: "parents", OnDelete: "NO ACTION"}, // L1: no index
				{Columns: []string{"other_id"}, ParentTable: "others", OnDelete: "NO ACTION"},   // L1: only partial indexes
				{Columns: []string{"pair_b", "pair_a"}, ParentTable: "pairs"},                   // covered in any column order
				{Columns: []string{"id"}, ParentTable: "identities"},                            // covered by the primary key
			},
			Indexes: []CatalogIndex{
				index("idx_children_project", false, "project_id", "created_at"),
				index("idx_children_project_only", false, "project_id"),          // L3: prefix of idx_children_project
				index("idx_children_project_unique", true, "project_id", "name"), // unique: never L3
				partial(index("idx_children_other", false, "other_id"), "other_id <> ''"),
				partial(index("idx_children_other_wider", false, "other_id", "name"), "other_id <> ''"), // makes idx_children_other L3
				partial(index("idx_children_other_elsewhere", false, "other_id"), "name <> ''"),         // other predicate: not L3
				index("idx_children_pair", false, "pair_a", "pair_b"),
				index("idx_children_pair_twin", false, "pair_a", "pair_b"), // L3: duplicate, later name reported
				expression, expressionTwin, // expression indexes are never compared
				index("idx_children_undeclared", false, "name", "created_at"), // L6
				{Name: "children_pkey", Columns: []string{"id"}, Unique: true, Origin: CatalogIndexOriginPrimaryKey},
				index("idx_children_id", false, "id"), // L3: prefix of the primary key
				index("idx_children_sorted", false, "created_at", "name"),
				index("idx_children_created", false, "created_at"), // L3: prefix of idx_children_sorted
				{Name: "idx_children_created_desc", Columns: []string{"created_at"}, Descending: []bool{true},
					Origin: CatalogIndexOriginCreateIndex}, // other direction: not L3
			},
		},
		"keyless": { // L5; L2 and L4 (only a partial index leads project_id)
			Name:    "keyless",
			Columns: []CatalogColumn{{Name: "project_id"}, {Name: "test_id"}},
			Indexes: []CatalogIndex{partial(index("idx_keyless_project", false, "project_id"), "project_id <> ''")},
			ForeignKeys: []CatalogForeignKey{
				{Columns: []string{"test_id"}, ParentTable: "tests", OnDelete: "CASCADE"}, // L1
			},
		},
		"bare": { // project_id with a foreign key but no index: L1 and L2
			Name:        "bare",
			Columns:     []CatalogColumn{{Name: "id", PrimaryKeyPosition: 1}, {Name: "project_id"}},
			PrimaryKey:  []string{"id"},
			ForeignKeys: []CatalogForeignKey{{Columns: []string{"project_id"}, ParentTable: "projects"}},
		},
	}}
	declared := map[string]struct{}{}
	for _, table := range catalog.Tables {
		for _, i := range table.Indexes {
			if i.Name != "idx_children_undeclared" {
				declared[i.Name] = struct{}{}
			}
		}
	}
	got := schemaLintFindingKeys(schemaLintCatalogFindings(catalog, declared))
	want := []string{
		"L1 bare.project_id",
		"L1 children.other_id",
		"L1 children.parent_id",
		"L1 keyless.test_id",
		"L2 bare.project_id",
		"L2 keyless.project_id",
		"L3 children.idx_children_created",
		"L3 children.idx_children_id",
		"L3 children.idx_children_other",
		"L3 children.idx_children_pair_twin",
		"L3 children.idx_children_project_only",
		"L4 children.test_id",
		"L4 keyless.project_id",
		"L5 keyless",
		"L6 children.idx_children_undeclared",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("findings:\n got %v\nwant %v", got, want)
	}
}

// TestSchemaLintParityFlagsSyntheticDifferences pins L7, including the
// normalisations it applies (boolean flags, primary-key nullability,
// constraint index names, BYTEA) and the storage widths it does not forgive.
func TestSchemaLintParityFlagsSyntheticDifferences(t *testing.T) {
	sqliteCatalog := &SchemaCatalog{Dialect: string(storeDialectSQLite), Tables: map[string]*CatalogTable{
		"shared": {
			Name: "shared",
			Columns: []CatalogColumn{
				{Name: "id", Type: "TEXT", Nullable: true, PrimaryKeyPosition: 1}, // SQLite TEXT PRIMARY KEY may be NULL
				{Name: "flag", Type: "INTEGER"}, {Name: "count", Type: "INTEGER"}, {Name: "ratio", Type: "REAL"},
				{Name: "wide", Type: "REAL"}, {Name: "at", Type: "DATETIME"}, {Name: "payload", Type: "BYTEA"},
				{Name: "note", Type: "TEXT", Nullable: true}, {Name: "lite_only", Type: "TEXT"},
				{Name: "naive_at", Type: "TIMESTAMP"}, {Name: "day", Type: "DATE"}, {Name: "day_as_time", Type: "DATETIME"},
			},
			PrimaryKey: []string{"id"},
			ForeignKeys: []CatalogForeignKey{
				{Columns: []string{"note"}, ParentTable: "notes", ParentColumns: []string{"id"}, OnDelete: "CASCADE"},
				{Columns: []string{"count"}, ParentTable: "counts", ParentColumns: []string{"id"}, OnDelete: "NO ACTION"},
			},
			Indexes: []CatalogIndex{
				{Name: "sqlite_autoindex_shared_1", Columns: []string{"id"}, Unique: true, Origin: CatalogIndexOriginPrimaryKey},
				{Name: "idx_shared_same", Columns: []string{"note"}, Origin: CatalogIndexOriginCreateIndex},
				{Name: "idx_shared_changed", Columns: []string{"note", "at"}, Origin: CatalogIndexOriginCreateIndex},
				{Name: "idx_shared_lite", Columns: []string{"at"}, Origin: CatalogIndexOriginCreateIndex},
				{Name: "idx_shared_dir", Columns: []string{"at"}, Origin: CatalogIndexOriginCreateIndex},
				// UNIQUE constraints: (note) on both under engine-chosen names,
				// (count, at) on SQLite only.
				{Name: "sqlite_autoindex_shared_2", Columns: []string{"note"}, Unique: true, Origin: CatalogIndexOriginUnique},
				{Name: "sqlite_autoindex_shared_3", Columns: []string{"count", "at"}, Unique: true, Origin: CatalogIndexOriginUnique},
			},
		},
		"lite_table": {Name: "lite_table"},
	}}
	postgresCatalog := &SchemaCatalog{Dialect: string(storeDialectPostgres), Tables: map[string]*CatalogTable{
		"shared": {
			Name: "shared",
			Columns: []CatalogColumn{
				{Name: "id", Type: "text", PrimaryKeyPosition: 1},
				{Name: "flag", Type: "boolean"}, {Name: "count", Type: "integer"}, {Name: "ratio", Type: "real"},
				{Name: "wide", Type: "double precision"}, {Name: "at", Type: "timestamp with time zone"}, {Name: "payload", Type: "bytea"},
				{Name: "note", Type: "text"}, {Name: "pg_only", Type: "bigint"},
				// A SQLite TIMESTAMP left unrewritten is a naive timestamp on
				// PostgreSQL: flagged. DATE matches DATE; DATETIME is not DATE.
				{Name: "naive_at", Type: "timestamp without time zone"}, {Name: "day", Type: "date"}, {Name: "day_as_time", Type: "date"},
			},
			PrimaryKey: []string{"id"},
			ForeignKeys: []CatalogForeignKey{
				{Name: "apexload_fk_shared_note", Columns: []string{"note"}, ParentTable: "notes", ParentColumns: []string{"id"}, OnDelete: "NO ACTION"},
				{Name: "apexload_fk_shared_wide", Columns: []string{"wide"}, ParentTable: "wides", ParentColumns: []string{"id"}, OnDelete: "NO ACTION"},
			},
			Indexes: []CatalogIndex{
				{Name: "shared_pkey", Columns: []string{"id"}, Unique: true, Origin: CatalogIndexOriginPrimaryKey},
				{Name: "idx_shared_same", Columns: []string{"note"}, Origin: CatalogIndexOriginCreateIndex},
				{Name: "idx_shared_changed", Columns: []string{"note"}, Origin: CatalogIndexOriginCreateIndex},
				{Name: "idx_shared_pg", Columns: []string{"at"}, Origin: CatalogIndexOriginCreateIndex},
				{Name: "idx_shared_dir", Columns: []string{"at"}, Descending: []bool{true}, Origin: CatalogIndexOriginCreateIndex},
				{Name: "shared_note_key", Columns: []string{"note"}, Unique: true, Origin: CatalogIndexOriginUnique},
				{Name: "shared_payload_key", Columns: []string{"payload"}, Unique: true, Origin: CatalogIndexOriginUnique},
			},
		},
		"pg_table": {Name: "pg_table"},
	}}
	got := schemaLintFindingKeys(schemaLintParityFindings(sqliteCatalog, postgresCatalog))
	want := []string{
		"L7 column:shared.lite_only=sqlite-only",
		"L7 column:shared.pg_only=postgres-only",
		"L7 foreign_key:shared.count=sqlite-only",
		"L7 foreign_key:shared.note=notes(id) ON DELETE CASCADE/notes(id) ON DELETE NO ACTION",
		"L7 foreign_key:shared.wide=postgres-only",
		"L7 index:shared.idx_shared_changed=(note,at)/(note)",
		"L7 index:shared.idx_shared_dir=(at)/(at DESC)",
		"L7 index:shared.idx_shared_lite=sqlite-only",
		"L7 index:shared.idx_shared_pg=postgres-only",
		"L7 nullable:shared.note=NULL/NOT NULL",
		"L7 table:lite_table=sqlite-only",
		"L7 table:pg_table=postgres-only",
		"L7 type:shared.count=int64/int32",
		"L7 type:shared.day_as_time=timestamptz/date",
		"L7 type:shared.naive_at=timestamptz/timestamp_naive",
		"L7 type:shared.ratio=float8/float4",
		"L7 unique:shared.count,at=sqlite-only",
		"L7 unique:shared.payload=postgres-only",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("findings:\n got %v\nwant %v", got, want)
	}
}

// TestSchemaLintRejectsAllowancesForNewTables pins the R7/R8 guards: a
// finding on a table outside the baseline fails even when an allowance names
// it, a baseline finding needs its exact allowance, and an allowance that does
// not fire is stale.
func TestSchemaLintRejectsAllowancesForNewTables(t *testing.T) {
	finding := func(rule, subject string) schemaLintFinding {
		return schemaLintFinding{schemaLintKey{rule, subject}, "synthetic"}
	}
	findings := []schemaLintFinding{
		finding(schemaLintRulePrimaryKey, "brand_new"),                                      // new table, allowance present
		finding(schemaLintRuleForeignKeyIndex, "brand_new.owner_id"),                        // new table, no allowance
		finding(schemaLintRuleDialectParity, "column:brand_new.flag=postgres-only"),         // new table via an L7 subject
		finding(schemaLintRuleForeignKeyIndex, "old_table.parent_id"),                       // allowed
		finding(schemaLintRuleProjectIndex, "old_table.project_id"),                         // not allowed
		finding(schemaLintRuleDialectParity, "type:old_table.ratio=int64/float4"),           // drifted from the allowed shape
		finding(schemaLintRuleForeignKeyIndex, "old_table.parent_id"),                       // duplicate
		finding(schemaLintRuleScopeForeignKey, "old_table.test_id"),                         // allowed
		finding(schemaLintRuleDeclaredIndex, "old_table.idx_old_table_lazy"),                // out of scope rule, allowed
		finding(schemaLintRuleRedundantIndex, "old_table.idx_old_table_dup"),                // out of scope rule, not allowed
		finding(schemaLintRuleDialectParity, "unique:old_table.name=sqlite-only"),           // allowed
		finding(schemaLintRuleDialectParity, "table:another_new_table=postgres-only"),       // new table via L7 table subject
		finding(schemaLintRuleDialectParity, "nullable:old_table.note=NULL/NOT NULL"),       // allowed
		finding(schemaLintRulePrimaryKey, "old_table"),                                      // allowed
		finding(schemaLintRuleScopeForeignKey, "old_table.project_id"),                      // allowed
		finding(schemaLintRuleForeignKeyIndex, "old_table.a,b"),                             // composite, allowed
		finding(schemaLintRuleProjectIndex, "brand_new.project_id"),                         // new table
		finding(schemaLintRuleScopeForeignKey, "brand_new.test_id"),                         // new table
		finding(schemaLintRuleDialectParity, "foreign_key:old_table.x=postgres-only"),       // not allowed
		finding(schemaLintRuleDialectParity, "index:old_table.idx_old_table_x=sqlite-only"), // allowed
	}
	allowances := map[schemaLintKey]string{
		{schemaLintRulePrimaryKey, "brand_new"}:                                      "would excuse a new table",
		{schemaLintRuleForeignKeyIndex, "old_table.parent_id"}:                       "reviewed",
		{schemaLintRuleForeignKeyIndex, "old_table.a,b"}:                             "reviewed",
		{schemaLintRuleScopeForeignKey, "old_table.test_id"}:                         "reviewed",
		{schemaLintRuleScopeForeignKey, "old_table.project_id"}:                      "reviewed",
		{schemaLintRuleDeclaredIndex, "old_table.idx_old_table_lazy"}:                "reviewed",
		{schemaLintRulePrimaryKey, "old_table"}:                                      "reviewed",
		{schemaLintRuleDialectParity, "type:old_table.ratio=float8/float4"}:          "reviewed, but the column drifted",
		{schemaLintRuleDialectParity, "unique:old_table.name=sqlite-only"}:           "reviewed",
		{schemaLintRuleDialectParity, "nullable:old_table.note=NULL/NOT NULL"}:       "reviewed",
		{schemaLintRuleDialectParity, "index:old_table.idx_old_table_x=sqlite-only"}: "reviewed",
		{schemaLintRuleForeignKeyIndex, "old_table.gone_id"}:                         "stale",
	}
	verdict := checkSchemaLintFindings(findings, allowances, stringSet("old_table"),
		schemaLintRuleForeignKeyIndex, schemaLintRuleProjectIndex, schemaLintRuleScopeForeignKey,
		schemaLintRulePrimaryKey, schemaLintRuleDialectParity)
	strip := func(described []string) []string {
		out := make([]string, len(described))
		for i, value := range described {
			out[i] = strings.TrimSuffix(value, " (synthetic)")
		}
		return out
	}
	check := func(name string, got, want []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %v\nwant %v", name, got, want)
		}
	}
	check("newTable", strip(verdict.newTable), []string{
		"L1 brand_new.owner_id",
		"L2 brand_new.project_id",
		"L4 brand_new.test_id",
		"L5 brand_new",
		"L7 column:brand_new.flag=postgres-only",
		"L7 table:another_new_table=postgres-only",
	})
	check("unallowed", strip(verdict.unallowed), []string{
		"L2 old_table.project_id",
		"L3 old_table.idx_old_table_dup",
		"L7 foreign_key:old_table.x=postgres-only",
		"L7 type:old_table.ratio=int64/float4",
	})
	check("stale", verdict.stale, []string{
		"L1 old_table.gone_id",
		"L7 type:old_table.ratio=float8/float4",
	})
	check("duplicates", verdict.duplicates, []string{"L1 old_table.parent_id"})
}
