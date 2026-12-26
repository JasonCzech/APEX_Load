// Package schemacatalog is the hand-maintained metadata about the
// controller's own tables that the schema itself cannot express: which product
// domain each table belongs to, which ID columns refer to another table without
// a FOREIGN KEY, and which columns hold secret material that must never leave
// the controller. cmd/datamodeldoc renders it into docs/DATA_MODEL.md and the
// admin database browser (pkg/storage table_browser.go) enforces it at runtime.
package schemacatalog

// Domain groups related tables. docs/DATA_MODEL.md draws one diagram and one
// reference table per domain, and the admin database browser lists tables
// under these headings. Every table in the schema must belong to exactly one
// domain: cmd/datamodeldoc's tests fail when a migration adds a table that is
// not listed here, and the database browser shows only tables listed here.
type Domain struct {
	Title   string
	Summary string
	Tables  []string
}

// Domains is the ordered table grouping.
var Domains = []Domain{
	{
		Title:   "Tenancy, identity & access",
		Summary: "Each domain has at most one application repository, which holds the domain's repository categories. A project belongs to a domain and is the scope for almost every other table. A role binding grants a user (user_role_bindings) or a service account (service_account_role_bindings) a role on one scope, named by scope_type (`global`, `domain`, `application_repository` or `project`) and scope_id; a service account's API scopes are rows in the order they were saved.",
		Tables: []string{"domains", "application_repositories", "repository_categories", "projects", "domain_feature_policies",
			"users", "user_role_bindings", "service_accounts", "service_account_role_bindings", "service_account_scopes", "local_auth_credentials", "local_auth_sessions",
			"entra_auth_runtime", "entra_login_attempts", "entra_sessions", "entra_offboarded_identities",
			"directory_role_mappings", "directory_role_mapping_grants", "user_directory_observations",
			"user_directory_memberships", "entra_graph_refreshes", "entra_graph_sync_requests",
			"local_auth_runtime", "project_secrets", "project_secret_provider_metadata", "business_key_project_keys"},
	},
	{
		Title:   "Applications, releases & library",
		Summary: "An application groups its releases. Scripts and scenarios are assigned to an application and, optionally, to specific releases. Runs and imported external results record the application and release they belong to.",
		Tables: []string{"applications", "application_secrets", "application_secret_provider_metadata", "releases", "release_sla_waivers",
			"script_library_assignments", "script_library_assignments_releases", "scenario_library_assignments",
			"scenario_library_assignments_releases", "external_result_imports"},
	},
	{
		Title:   "Script authoring & import",
		Summary: "A script belongs to a project and can sit in a project folder; scripts outside any folder have no folder_id. A script's DSL body (configuration, parameters, data sources, init, actions and teardown) is stored in columns of its own row. Recordings, import receipts and Bruno source revisions record where a script came from. script_data_pool_links holds one row per dataset that links a shared data pool, and scripts.import_source the import source the metadata names; both are copies kept in step with the script's JSON on every write, for the filters that would otherwise scan it.",
		Tables: []string{"folders", "scripts", "script_data_pool_links", "script_recordings", "browser_recording_save_locators", "reusable_blocks", "correlation_rulesets", "object_repositories",
			"authoring_sessions", "authoring_mutation_receipts", "import_assets", "direct_import_receipts",
			"bruno_source_artifacts", "bruno_source_revisions", "bruno_native_import_batches", "grafana_import_sessions",
			"protected_source_secret_sessions", "replay_session_leases", "replay_artifact_receipts", "script_debug_runs"},
	},
	{
		Title:   "Scenarios & test data",
		Summary: "A scenario belongs to the project in its project_id, and every script in its ordered scenario_scripts groups belongs to that project too; a scenario with no scripts keeps its project. Shared data pools and project live tables are bound to a scenario through scenario_data_pool_bindings.",
		Tables: []string{"scenarios", "scenario_scripts", "scenario_drafts", "scenario_comparison_policies", "scenario_data_pool_bindings",
			"monitor_bindings", "shared_data_pools", "shared_data_pool_rows", "project_live_tables",
			"project_live_table_instances", "project_live_table_attachments", "project_live_table_journal",
			"project_live_table_operator_receipts"},
	},
	{
		Title:   "Scheduling, plans & capacity",
		Summary: "Scenario schedules and execution plan schedules each produce occurrences, and an occurrence may wait for an approval before it starts a run. Capacity reservations are the timeslots that runs, execution plans and scenario schedules point at through timeslot_id.",
		Tables: []string{"scenario_schedules", "scenario_schedule_occurrences", "scenario_schedule_approvals", "execution_plans",
			"execution_plan_runs", "execution_plan_approvals", "execution_plan_schedules",
			"execution_plan_schedule_occurrences", "capacity_reservations", "capacity_approval_locks", "scheduler_leases",
			"scheduler_content_revision", "start_admission_revision"},
	},
	{
		Title:   "Runs & results",
		Summary: "A run is a row in tests. It references its scenario, release and application, and also keeps a copy of the groups, pools, goals and plan it started with, so later edits to the scenario do not change its history. Interval summaries are the per-interval metrics written while the run is live. Telemetry policy segments record each policy change made while a run is live, in order, without rewriting earlier ones. Triggers on tests append a run_change_log row, stamped with the run_change_revision counter, for every insert, delete and change other than a telemetry checkpoint; HA followers read it to refresh only the runs that changed. Its test_id has no constraint because a delete entry outlives the run. A run's report commentary, verdict and working report draft live in run_report_annotations and run_report_verdicts; report_definitions holds a project's saved report templates. report_auto_outputs queues the reports those templates generate when a run's archive is first committed, one row per run, template and format, and records each row's attempts, last error and archive file; its definition_id has no constraint because a row outlives a deleted template (it is then abandoned).",
		Tables: []string{"tests", "test_history", "test_interval_summaries", "test_notes", "run_annotations", "preparations",
			"run_rendezvous", "threshold_evaluations", "threshold_incidents", "baseline_comparison_snapshots",
			"usage_accounting_snapshots", "test_telemetry_policy_segments", "run_report_annotations", "run_report_verdicts",
			"report_definitions", "report_auto_outputs", "run_change_revision", "run_change_log", "test_quota_reservations"},
	},
	{
		Title:   "Run analysis & live state",
		Summary: "Root-cause analyses are revisioned per run, with critiques and evidence revisions; the hypothesis index holds what each concluded, for comparing the runs of a scenario. Verdicts are what analysts said of an analysis, and accepted causes what a project has accepted until a day. Run live tables hold shared mutable data while a run executes, journal every change, and can be finalized into a shared data pool.",
		Tables: []string{"rca_analyses", "rca_critiques", "rca_evidence_revisions", "rca_auto_admissions", "rca_hypothesis_index", "rca_verdicts", "rca_accepted_causes", "runtime_secret_provisioning_attempts",
			"live_tables", "live_table_journal", "live_table_finalizations"},
	},
	{
		Title:   "Run archives, evidence & notifications",
		Summary: "When a run ends, its raw results are written to an archive in file or object storage and indexed by run_archives. Finalization, refresh and cleanup are durable job rows for a run, so they resume after a controller restart. Cleanup jobs are written when retention expires a run's archive, when a refresh replaces an archive version, and when a run or its project is deleted. Their test_id has no constraint because a job can outlive the tests row, or, for imported results, name a run that was never in tests.",
		Tables: []string{"run_archives", "archive_finalization_jobs", "archive_refresh_jobs", "archive_cleanup_jobs",
			"archive_version_cleanup_jobs", "run_archive_collection_intents", "run_archive_failures",
			"run_archive_replica_holds", "run_evidence_receipts", "telemetry_notification_events",
			"telemetry_notification_deliveries", "telemetry_notification_publications", "run_notification_claims"},
	},
	{
		Title:   "Execution infrastructure",
		Summary: "An execution target runs on a cloud or Kubernetes cluster connection. A fleet pool draws generators from a target, and generator_metadata holds one row per generator. Provisioning requests and capacity instance intents track scale-up work.",
		Tables: []string{"cloud_connections", "cluster_connections", "execution_targets", "domain_deployment_targets",
			"domain_execution_target_allowlist", "fleet_pools", "fleet_pool_members", "generator_metadata",
			"reverse_generator_owners", "provisioning_requests", "provisioning_events", "capacity_instance_intents",
			"pod_capacity_reservations", "fleet_alert_acks", "deployment_leases", "controller_instances",
			"controller_scale_state", "controller_slot_guard_state"},
	},
	{
		Title:   "Monitoring collection",
		Summary: "Monitoring collectors poll monitor sources. During a run, run_monitor_jobs schedule collection, each batch records one poll (a digest, a sample count and the key of the stored artifact), and observation heads track the latest point of each series.",
		Tables: []string{"monitoring_collectors", "monitor_sources", "monitor_management_polls", "monitor_collection_leases",
			"run_monitor_jobs", "run_monitor_batches", "run_monitor_observation_heads", "run_monitor_sessions",
			"run_monitor_collector_readiness", "dynatrace_scan_reservations"},
	},
	{
		Title:   "APM & observability connections",
		Summary: "Per-project connections to Dynatrace, Elastic and Prometheus, and the Grafana and native dashboards a project has imported or defined. AppDynamics monitoring is retired: appdynamics_connections preserves historical records only, while the other appdynamics_* tables hold current data of other integrations (see the notes below). Inspections and operations are durable records of the calls made through a connection.",
		Tables: []string{"dynatrace_connections", "dynatrace_operations", "appdynamics_connections", "appdynamics_inspections",
			"appdynamics_quota_pools", "appdynamics_quota_leases", "elk_connections", "elastic_inspections",
			"prometheus_connections", "grafana_dashboards", "grafana_dashboard_snapshots", "dashboard_definitions",
			"dashboard_definition_revisions"},
	},
	{
		Title:   "GitHub integration",
		Summary: "A user's GitHub connection and the GitHub App installations drive script links, two-way sync targets and their claims, and the check runs posted for run results.",
		Tables: []string{"github_connections", "github_connection_revocations", "github_app_installations", "github_script_links",
			"github_script_sync_targets", "github_script_sync_claims", "github_script_sync_target_claims",
			"github_script_sync_target_owners", "github_sync_jobs", "github_check_intents", "github_check_links",
			"github_webhook_deliveries"},
	},
	{
		Title:   "Publishing & offline analysis",
		Summary: "Confluence and Power BI publications send run results out. Analysis imports bring external result files in for offline analysis, and feature evaluation jobs score acceptance requirements against results.",
		Tables: []string{"confluence_connections", "confluence_publications", "powerbi_publishes", "analysis_definitions",
			"analysis_imports", "analysis_attempt_journal", "analysis_upload_writers", "analysis_cleanup_jobs",
			"feature_evaluation_jobs", "feature_acceptance_records"},
	},
	{
		Title:   "Audit, lifecycle & system",
		Summary: "Audit and activity events point at any resource by resource type and ID, so they carry no foreign keys. Archiving a script or scenario writes an object_archive_states row rather than changing the object's own row; the row counts only while its incarnation matches the object's created_at. Releases and shared data pools archive through their own archived_at column. A deleted run keeps its project in deleted_test_identities, so its ID cannot be reused in another project.",
		Tables: []string{"audit_events", "object_activity_events", "object_archive_states",
			"deleted_test_identities", "admin_support_requests", "app_settings", "schema_migrations"},
	},
}

// ColumnRef names one column of one table.
type ColumnRef struct{ Table, Column string }

// LogicalRefs are *_id columns that the storage code joins on without a
// FOREIGN KEY constraint, mapped to the table they hold IDs of. Nothing keeps
// the referenced row in place, so it may be missing.
var LogicalRefs = map[ColumnRef]string{
	{"analysis_attempt_journal", "import_id"}:                "analysis_imports",
	{"analysis_upload_writers", "import_id"}:                 "analysis_imports",
	{"appdynamics_inspections", "connection_id"}:             "appdynamics_connections",
	{"appdynamics_inspections", "collector_id"}:              "monitoring_collectors",
	{"dynatrace_operations", "connection_id"}:                "dynatrace_connections",
	{"dynatrace_operations", "collector_id"}:                 "monitoring_collectors",
	{"elastic_inspections", "connection_id"}:                 "elk_connections",
	{"elastic_inspections", "collector_id"}:                  "monitoring_collectors",
	{"archive_cleanup_jobs", "test_id"}:                      "tests",
	{"archive_version_cleanup_jobs", "test_id"}:              "tests",
	{"capacity_instance_intents", "execution_target_id"}:     "execution_targets",
	{"capacity_instance_intents", "fleet_pool_id"}:           "fleet_pools",
	{"capacity_instance_intents", "test_id"}:                 "tests",
	{"capacity_instance_intents", "provisioning_request_id"}: "provisioning_requests",
	{"capacity_instance_intents", "generator_id"}:            "generator_metadata",
	{"capacity_reservations", "scenario_id"}:                 "scenarios",
	{"confluence_publications", "connection_id"}:             "confluence_connections",
	{"report_auto_outputs", "definition_id"}:                 "report_definitions",
	{"direct_import_receipts", "scenario_id"}:                "scenarios",
	{"execution_plan_approvals", "run_id"}:                   "execution_plan_runs",
	{"execution_plan_runs", "plan_id"}:                       "execution_plans",
	{"execution_plan_schedule_occurrences", "run_id"}:        "execution_plan_runs",
	{"execution_plan_schedules", "last_run_run_id"}:          "execution_plan_runs",
	{"fleet_pool_members", "generator_id"}:                   "generator_metadata",
	{"fleet_pools", "cluster_id"}:                            "cluster_connections",
	{"fleet_pools", "execution_target_id"}:                   "execution_targets",
	{"fleet_pools", "domain_id"}:                             "domains",
	{"github_check_intents", "test_id"}:                      "tests",
	{"github_check_intents", "installation_id"}:              "github_app_installations",
	{"github_check_links", "test_id"}:                        "tests",
	{"github_check_links", "script_id"}:                      "scripts",
	{"github_check_links", "summary_analysis_id"}:            "rca_analyses",
	{"github_connection_revocations", "user_id"}:             "users",
	{"github_connections", "user_id"}:                        "users",
	{"live_table_finalizations", "output_pool_id"}:           "shared_data_pools",
	{"monitor_collection_leases", "source_id"}:               "monitor_sources",
	{"monitor_collection_leases", "collector_id"}:            "monitoring_collectors",
	{"monitor_collection_leases", "poll_id"}:                 "monitor_management_polls",
	{"monitor_management_polls", "source_id"}:                "monitor_sources",
	{"monitor_management_polls", "collector_id"}:             "monitoring_collectors",
	{"pod_capacity_reservations", "test_id"}:                 "tests",
	{"project_live_table_attachments", "table_id"}:           "project_live_tables",
	{"project_live_table_attachments", "test_id"}:            "tests",
	{"project_live_tables", "current_instance_id"}:           "project_live_table_instances",
	{"provisioning_requests", "fleet_pool_id"}:               "fleet_pools",
	{"provisioning_requests", "execution_target_id"}:         "execution_targets",
	{"reverse_generator_owners", "generator_id"}:             "generator_metadata",
	{"reverse_generator_owners", "execution_target_id"}:      "execution_targets",
	{"run_evidence_receipts", "test_id"}:                     "tests",
	{"run_change_log", "test_id"}:                            "tests",
	{"run_monitor_batches", "management_poll_id"}:            "monitor_management_polls",
	{"run_monitor_jobs", "collector_id"}:                     "monitoring_collectors",
	{"run_monitor_jobs", "source_id"}:                        "monitor_sources",
	{"scenario_schedules", "pending_approval_id"}:            "scenario_schedule_approvals",
	{"telemetry_notification_publications", "event_id"}:      "telemetry_notification_events",
	{"test_quota_reservations", "pool_id"}:                   "fleet_pools",
}

// HubColumns are reference columns named after a tenancy table. Where a table
// has one without a FOREIGN KEY, it still holds that table's IDs.
var HubColumns = map[string]string{"project_id": "projects", "domain_id": "domains"}
