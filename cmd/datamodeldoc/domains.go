package main

import "github.com/jasonczech/apexload/pkg/storage/schemacatalog"

// The table grouping and the logical references live in
// pkg/storage/schemacatalog so the database browser can use them at runtime;
// the classifications below only shape this document.
type domain = schemacatalog.Domain

type columnRef struct{ table, column string }

var (
	domains     = schemacatalog.Domains
	logicalRefs = schemacatalog.LogicalRefs
	hubColumns  = schemacatalog.HubColumns
)

// notReferences are *_id columns that hold identifiers with no table of their
// own: external system IDs, lease owners, session and attempt tokens, and
// catalogue keys. validate() requires every unmatched *_id column to be here,
// in logicalRefs, or in polymorphicRefs.
var notReferences = map[columnRef]bool{
	// A stopped browser recording session: no table of its own.
	{"browser_recording_save_locators", "recording_id"}: true,
	{"directory_role_mappings", "client_id"}:            true,
	{"directory_role_mappings", "external_id"}:          true,
	{"directory_role_mappings", "tenant_id"}:            true,
	{"entra_graph_sync_requests", "request_id"}:         true,
	{"entra_offboarded_identities", "object_id"}:        true,
	{"entra_offboarded_identities", "tenant_id"}:        true,
	{"user_directory_memberships", "external_id"}:       true,
	{"users", "entra_object_id"}:                        true,
	{"users", "entra_tenant_id"}:                        true,
	// Cloud provider identities.
	{"cloud_connections", "aws_access_key_id"}: true, {"cloud_connections", "aws_account_id"}: true,
	{"cloud_connections", "azure_client_id"}: true, {"cloud_connections", "azure_subscription_id"}: true,
	{"cloud_connections", "azure_tenant_id"}: true, {"cluster_connections", "aws_access_key_id"}: true,
	{"cluster_connections", "azure_client_id"}: true, {"cluster_connections", "azure_tenant_id"}: true,
	{"capacity_instance_intents", "provider_id"}: true, {"generator_metadata", "provider_id"}: true,
	{"provisioning_requests", "provider_operation_id"}: true,
	// IDs in GitHub, Confluence and Power BI.
	{"github_check_links", "check_run_id"}: true, {"github_connections", "github_user_id"}: true,
	{"confluence_connections", "parent_page_id"}: true, {"confluence_connections", "space_id"}: true,
	{"confluence_publications", "page_id"}: true, {"powerbi_publishes", "dataset_id"}: true,
	{"powerbi_publishes", "workspace_id"}: true,
	// Lease owners and controller instances.
	{"deployment_leases", "owner_id"}: true, {"scheduler_leases", "owner_id"}: true,
	{"live_tables", "owner_id"}: true, {"project_live_table_instances", "owner_id"}: true,
	{"run_rendezvous", "owner_id"}: true, {"appdynamics_quota_leases", "executor_id"}: true,
	{"monitor_collection_leases", "instance_id"}: true, {"monitor_management_polls", "instance_id"}: true,
	{"run_monitor_collector_readiness", "instance_id"}: true, {"run_archive_replica_holds", "fleet_id"}: true,
	{"service_accounts", "owner_id"}:                   true,
	{"tests", "grant_owner_id"}:                        true,
	{"controller_scale_state", "retiring_instance_id"}: true,
	// Claim, attempt, grant, session and upload tokens.
	{"github_script_sync_claims", "claim_id"}: true, {"github_script_sync_target_claims", "claim_id"}: true,
	{"dynatrace_scan_reservations", "attempt_id"}: true, {"replay_session_leases", "session_id"}: true,
	{"tests", "grant_id"}: true, {"test_quota_reservations", "grant_id"}: true,
	{"script_debug_runs", "source_session_id"}: true,
	{"analysis_upload_writers", "file_id"}:     true, {"import_assets", "import_id"}: true,
	{"run_monitor_observation_heads", "evidence_trace_id"}: true,
	// Reserved: the API only ever clears it.
	{"capacity_reservations", "approval_id"}: true,
	// Keys into built-in catalogues or JSON documents.
	{"scenarios", "workload_shape_id"}: true, {"fleet_pools", "runtime_profile_id"}: true,
	{"releases", "group_id"}: true, {"feature_acceptance_records", "requirement_id"}: true,
	{"scenarios", "telemetry_acceptance_policy_id"}: true, {"scenarios", "telemetry_budget_policy_id"}: true,
	{"tests", "telemetry_acceptance_policy_id"}: true, {"tests", "telemetry_budget_policy_id"}: true,
	{"test_telemetry_policy_segments", "policy_id"}: true,
	// A client's retry key, unique per run.
	{"test_telemetry_policy_segments", "request_id"}: true,
}

// polymorphicRefs name any resource by a type column plus this ID column.
var polymorphicRefs = map[columnRef]bool{
	{"directory_role_mapping_grants", "scope_id"}:  true,
	{"audit_events", "resource_id"}:                true,
	{"object_activity_events", "resource_id"}:      true,
	{"object_archive_states", "resource_id"}:       true,
	{"authoring_mutation_receipts", "resource_id"}: true,
	{"user_role_bindings", "scope_id"}:             true,
	{"service_account_role_bindings", "scope_id"}:  true,
	{"analysis_cleanup_jobs", "resource_id"}:       true,
	{"feature_evaluation_jobs", "subject_id"}:      true,
	// resource_type says what test_id holds: a run ID (test), a scenario ID
	// (scenario) or a retirement token (scenario_retirement). The journal is
	// written before the run exists.
	{"runtime_secret_provisioning_attempts", "test_id"}: true,
	{"admin_support_requests", "reporter_id"}:           true,
}

// quietHubs are referenced from nearly every domain. Their edges are drawn only
// inside their own domain; elsewhere the column still shows as a foreign key.
var quietHubs = map[string]bool{"projects": true, "users": true, "domains": true}

// spineEdge is one relationship in the overview diagram: table.column holds
// the ID of parent. A spine edge must exist in the schema, except jsonOnly
// edges, which the run carries inside a JSON column.
type spineEdge struct {
	table, column, parent string
	jsonOnly              bool
}

var spine = []spineEdge{
	{"projects", "domain_id", "domains", false},
	{"folders", "project_id", "projects", false},
	{"scripts", "folder_id", "folders", false},
	{"scripts", "project_id", "projects", false},
	{"applications", "project_id", "projects", false},
	{"releases", "application_id", "applications", false},
	{"scenario_scripts", "script_id", "scripts", false},
	{"scenario_scripts", "scenario_id", "scenarios", false},
	{"tests", "scenario_id", "scenarios", false},
	{"tests", "release_id", "releases", false},
	{"tests", "timeslot_id", "capacity_reservations", false},
	{"scenario_schedules", "scenario_id", "scenarios", false},
	{"scenario_schedules", "last_run_test_id", "tests", false},
	{"test_interval_summaries", "test_id", "tests", false},
	{"run_archives", "test_id", "tests", false},
	{"rca_analyses", "test_id", "tests", false},
	{"run_monitor_jobs", "test_id", "tests", false},
	{"tests", "assignment_json", "fleet_pools", true},
	{"fleet_pools", "execution_target_id", "execution_targets", false},
	{"generator_metadata", "fleet_pool_id", "fleet_pools", false},
	{"execution_targets", "cluster_connection_id", "cluster_connections", false},
	{"execution_targets", "cloud_connection_id", "cloud_connections", false},
}

// tableNotes say what a table holds when its name says something else
// (data-model remediation WP3.4). The names stay as they are (a rename was
// tried and reverted), so the document says what the rows are instead. Each
// note is rendered under its domain's table; validate() requires the table
// to exist.
var tableNotes = map[string]string{
	"tests":                       "Holds runs: one row per run of a scenario (or of scripts run on their own), with its status, timing and frozen settings. A test definition is a scenario.",
	"bruno_source_artifacts":      "Despite the name, holds the retained source files of every import format, not only Bruno; `source_format` says which.",
	"bruno_source_revisions":      "Despite the name, holds the import source history of scripts from every import format, not only Bruno, one row per import or re-import; `source_format` says which.",
	"bruno_native_import_batches": "Bruno only: the receipt of one native Bruno collection import, which can create several scripts.",
	"appdynamics_inspections":     "Despite the name, holds the inspections (connection tests, discovery and previews) of Prometheus connections. AppDynamics monitoring is retired: rows whose `provider` is `appdynamics` are historical records only.",
	"appdynamics_quota_pools":     "Despite the name, holds the shared request-quota pools of the Prometheus, Elastic and Dynatrace integrations, one per monitored account; no AppDynamics data.",
	"appdynamics_quota_leases":    "Despite the name, holds the executors admitted to each pool in `appdynamics_quota_pools` by the Prometheus, Elastic and Dynatrace integrations; no AppDynamics data.",
}
