package storage

// Index wave (data-model remediation Phase 2, WP2.2 and WP2.4).
//
// Every index here serves a foreign key (the child side of a delete or an
// ON DELETE action, schema lint L1) or a named query; the comment on each
// names it. A project_id index also serves the project-delete statements in
// deleteProjectGraphTx and project-scoped reads (lint L2). Composite indexes
// follow the filter, then the sort, of the query they serve.
//
// Nothing here indexes a column that a running test rewrites on every
// metrics batch: tests.telemetry_checkpoint_json and
// telemetry_checkpoint_revision change on each SaveTelemetryCheckpoint, and an
// index on either would end the HOT updates PostgreSQL makes of that row
// today (WP0.2 run simulation). Every tests column indexed below changes only
// on a lifecycle write (create, status change, placement).
//
// online marks an index on a table that can be large on a live install
// (schemaOnlineIndexTables). On PostgreSQL, when such a table already exists,
// init() leaves the index to the online builder (schema_online_indexes.go),
// which creates it with CREATE INDEX CONCURRENTLY after startup. On SQLite,
// and for a table this init() created, it is created in init() like every
// other index.
var schemaIndexWave = []schemaIndex{
	// tests (runs).
	{name: "idx_tests_project_id_start_time_id", online: true, query: `CREATE INDEX IF NOT EXISTS idx_tests_project_id_start_time_id ON tests(project_id, start_time DESC, id)`}, // ListTests(project) in start-time order; the tests IN (SELECT id FROM tests WHERE project_id = ?) subqueries of deleteProjectGraphTx; FK tests.project_id
	{name: "idx_tests_status_start_time", online: true, query: `CREATE INDEX IF NOT EXISTS idx_tests_status_start_time ON tests(status, start_time DESC)`},                       // ListTestsByStatus (failover and reconcile)
	{name: "idx_tests_scenario_id", online: true, query: `CREATE INDEX IF NOT EXISTS idx_tests_scenario_id ON tests(scenario_id)`},                                               // FK tests.scenario_id; the run count in DeleteScenario
	{name: "idx_tests_folder_id", online: true, query: `CREATE INDEX IF NOT EXISTS idx_tests_folder_id ON tests(folder_id)`},                                                     // FK tests.folder_id; the run count in DeleteFolder
	{name: "idx_tests_application_id", online: true, query: `CREATE INDEX IF NOT EXISTS idx_tests_application_id ON tests(application_id)`},                                      // FK tests.application_id (the check when an application is deleted); the run count in DeleteApplication on SQLite (PostgreSQL scans for that OR-subquery statement as written)
	{name: "idx_tests_release_id", online: true, query: `CREATE INDEX IF NOT EXISTS idx_tests_release_id ON tests(release_id)`},                                                  // FK tests.release_id; the run counts in ArchiveRelease and DeleteRelease, and in DeleteApplication on SQLite
	// scripts.
	{name: "idx_scripts_project_id_created_at_id", online: true, query: `CREATE INDEX IF NOT EXISTS idx_scripts_project_id_created_at_id ON scripts(project_id, created_at DESC, id)`}, // ListScriptAuthoringSnapshots(project) ORDER BY created_at DESC, id; FK scripts.project_id
	{name: "idx_scripts_folder_id", online: true, query: `CREATE INDEX IF NOT EXISTS idx_scripts_folder_id ON scripts(folder_id)`},                                                     // FK scripts.folder_id; the script count in DeleteFolder
	// Other large tables.
	{name: "idx_object_activity_events_created_at", online: true, query: `CREATE INDEX IF NOT EXISTS idx_object_activity_events_created_at ON object_activity_events(created_at)`}, // retention delete in DeleteAuditEventsBefore
	{name: "idx_shared_data_pool_rows_pool_id_id", online: true, query: `CREATE INDEX IF NOT EXISTS idx_shared_data_pool_rows_pool_id_id ON shared_data_pool_rows(pool_id, id)`},   // DataPoolRowsRevision ORDER BY id

	// Composite indexes for named queries.
	{name: "idx_scenario_schedules_scenario_id_created_at", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedules_scenario_id_created_at ON scenario_schedules(scenario_id, created_at)`},                                      // ListScenarioSchedules; FK scenario_schedules.scenario_id
	{name: "idx_preparations_project_id_state", query: `CREATE INDEX IF NOT EXISTS idx_preparations_project_id_state ON preparations(project_id, state)`},                                                                          // secret reference checks (elastic_secret_references.go); FK preparations.project_id
	{name: "idx_baseline_comparison_snapshots_test_id_created_at", query: `CREATE INDEX IF NOT EXISTS idx_baseline_comparison_snapshots_test_id_created_at ON baseline_comparison_snapshots(test_id, created_at DESC)`},            // VisitBaselineComparisons; FK baseline_comparison_snapshots.test_id
	{name: "idx_capacity_reservations_start_at_end_at", query: `CREATE INDEX IF NOT EXISTS idx_capacity_reservations_start_at_end_at ON capacity_reservations(start_at, end_at)`},                                                  // ListCapacityReservationsByTimeRange across projects
	{name: "idx_project_live_table_attachments_table_id", query: `CREATE INDEX IF NOT EXISTS idx_project_live_table_attachments_table_id ON project_live_table_attachments(table_id)`},                                             // ListProjectLiveTableMaintenance EXISTS probe
	{name: "idx_external_result_imports_project_id_created_at_id", query: `CREATE INDEX IF NOT EXISTS idx_external_result_imports_project_id_created_at_id ON external_result_imports(project_id, created_at DESC, id DESC)`},      // ListExternalResultImports(project) ORDER BY created_at DESC, id DESC
	{name: "idx_authoring_sessions_project_id_updated_at", query: `CREATE INDEX IF NOT EXISTS idx_authoring_sessions_project_id_updated_at ON authoring_sessions(project_id, updated_at DESC)`},                                    // listAuthoringSessions(project) ORDER BY updated_at DESC
	{name: "idx_github_sync_jobs_project_id_created_at", query: `CREATE INDEX IF NOT EXISTS idx_github_sync_jobs_project_id_created_at ON github_sync_jobs(project_id, created_at DESC)`},                                          // ListGitHubSyncJobs(project) ORDER BY created_at DESC
	{name: "idx_github_webhook_deliveries_received_at", query: `CREATE INDEX IF NOT EXISTS idx_github_webhook_deliveries_received_at ON github_webhook_deliveries(received_at DESC)`},                                              // ListGitHubWebhookDeliveries ORDER BY received_at DESC
	{name: "idx_usage_accounting_snapshots_generated_at_created_at", query: `CREATE INDEX IF NOT EXISTS idx_usage_accounting_snapshots_generated_at_created_at ON usage_accounting_snapshots(generated_at DESC, created_at DESC)`}, // ListUsageAccountingSnapshots across projects
	{name: "idx_rca_critiques_test_id", query: `CREATE INDEX IF NOT EXISTS idx_rca_critiques_test_id ON rca_critiques(test_id)`},                                                                                                   // deleteRCAForTestTx; FK rca_critiques.test_id

	// Foreign-key child columns (schema lint L1) that no query above leads on.
	{name: "idx_scenario_schedules_release_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedules_release_id ON scenario_schedules(release_id)`},                                                                         // FK scenario_schedules.release_id; release reference counts
	{name: "idx_scenario_schedules_last_run_test_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedules_last_run_test_id ON scenario_schedules(last_run_test_id)`},                                                       // FK scenario_schedules.last_run_test_id; run and project delete clear it
	{name: "idx_scenario_schedule_approvals_schedule_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedule_approvals_schedule_id ON scenario_schedule_approvals(schedule_id)`},                                           // FK scenario_schedule_approvals.schedule_id
	{name: "idx_scenario_scripts_script_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_scripts_script_id ON scenario_scripts(script_id)`},                                                                                  // FK scenario_scripts.script_id; the owned-scenario subquery of deleteProjectGraphTx
	{name: "idx_bruno_native_import_batches_raw_artifact_id", query: `CREATE INDEX IF NOT EXISTS idx_bruno_native_import_batches_raw_artifact_id ON bruno_native_import_batches(raw_artifact_id)`},                               // FK bruno_native_import_batches.raw_artifact_id
	{name: "idx_bruno_native_import_batches_sanitized_artifact_id", query: `CREATE INDEX IF NOT EXISTS idx_bruno_native_import_batches_sanitized_artifact_id ON bruno_native_import_batches(sanitized_artifact_id)`},             // FK bruno_native_import_batches.sanitized_artifact_id
	{name: "idx_bruno_source_revisions_parent_revision_id", query: `CREATE INDEX IF NOT EXISTS idx_bruno_source_revisions_parent_revision_id ON bruno_source_revisions(parent_revision_id)`},                                     // FK bruno_source_revisions.parent_revision_id
	{name: "idx_bruno_source_revisions_raw_artifact_id", query: `CREATE INDEX IF NOT EXISTS idx_bruno_source_revisions_raw_artifact_id ON bruno_source_revisions(raw_artifact_id)`},                                              // FK bruno_source_revisions.raw_artifact_id
	{name: "idx_bruno_source_revisions_sanitized_artifact_id", query: `CREATE INDEX IF NOT EXISTS idx_bruno_source_revisions_sanitized_artifact_id ON bruno_source_revisions(sanitized_artifact_id)`},                            // FK bruno_source_revisions.sanitized_artifact_id
	{name: "idx_domain_deployment_targets_default_execution_target_id", query: `CREATE INDEX IF NOT EXISTS idx_domain_deployment_targets_default_execution_target_id ON domain_deployment_targets(default_execution_target_id)`}, // FK domain_deployment_targets.default_execution_target_id
	{name: "idx_domain_execution_target_allowlist_execution_target_id", query: `CREATE INDEX IF NOT EXISTS idx_domain_execution_target_allowlist_execution_target_id ON domain_execution_target_allowlist(execution_target_id)`}, // FK domain_execution_target_allowlist.execution_target_id
	{name: "idx_execution_plan_approvals_plan_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_approvals_plan_id ON execution_plan_approvals(plan_id)`},                                                                // FK execution_plan_approvals.plan_id
	{name: "idx_execution_plan_schedules_plan_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_schedules_plan_id ON execution_plan_schedules(plan_id)`},                                                                // FK execution_plan_schedules.plan_id
	{name: "idx_execution_targets_cloud_connection_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_targets_cloud_connection_id ON execution_targets(cloud_connection_id)`},                                                 // FK execution_targets.cloud_connection_id
	{name: "idx_execution_targets_cluster_connection_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_targets_cluster_connection_id ON execution_targets(cluster_connection_id)`},                                           // FK execution_targets.cluster_connection_id
	{name: "idx_external_result_imports_application_id", query: `CREATE INDEX IF NOT EXISTS idx_external_result_imports_application_id ON external_result_imports(application_id)`},                                              // FK external_result_imports.application_id
	{name: "idx_folders_parent_id", query: `CREATE INDEX IF NOT EXISTS idx_folders_parent_id ON folders(parent_id)`},                                                                                                             // FK folders.parent_id; the child count in DeleteFolder
	{name: "idx_projects_category_id", query: `CREATE INDEX IF NOT EXISTS idx_projects_category_id ON projects(category_id)`},                                                                                                    // FK projects.category_id
	{name: "idx_projects_domain_id", query: `CREATE INDEX IF NOT EXISTS idx_projects_domain_id ON projects(domain_id)`},                                                                                                          // FK projects.domain_id
	{name: "idx_release_sla_waivers_release_id", query: `CREATE INDEX IF NOT EXISTS idx_release_sla_waivers_release_id ON release_sla_waivers(release_id)`},                                                                      // FK release_sla_waivers.release_id; release reference counts
	{name: "idx_releases_application_id", query: `CREATE INDEX IF NOT EXISTS idx_releases_application_id ON releases(application_id)`},                                                                                           // FK releases.application_id (the unique index on it is partial)
	{name: "idx_repository_categories_domain_id", query: `CREATE INDEX IF NOT EXISTS idx_repository_categories_domain_id ON repository_categories(domain_id)`},                                                                   // FK repository_categories.domain_id
	{name: "idx_repository_categories_repository_id", query: `CREATE INDEX IF NOT EXISTS idx_repository_categories_repository_id ON repository_categories(repository_id)`},                                                       // FK repository_categories.repository_id
	{name: "idx_scenario_library_assignments_application_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_library_assignments_application_id ON scenario_library_assignments(application_id)`},                               // FK scenario_library_assignments.application_id
	{name: "idx_scenario_library_assignments_releases_release_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_library_assignments_releases_release_id ON scenario_library_assignments_releases(release_id)`},                // FK scenario_library_assignments_releases.release_id
	{name: "idx_script_library_assignments_application_id", query: `CREATE INDEX IF NOT EXISTS idx_script_library_assignments_application_id ON script_library_assignments(application_id)`},                                     // FK script_library_assignments.application_id
	{name: "idx_script_library_assignments_releases_release_id", query: `CREATE INDEX IF NOT EXISTS idx_script_library_assignments_releases_release_id ON script_library_assignments_releases(release_id)`},                      // FK script_library_assignments_releases.release_id

	// project_id (schema lint L1 for the tables whose project_id has a foreign
	// key, L2 for all): the project-delete statements of deleteProjectGraphTx
	// and the RESTRICT checks deleting a projects row makes.
	{name: "idx_analysis_definitions_project_id", query: `CREATE INDEX IF NOT EXISTS idx_analysis_definitions_project_id ON analysis_definitions(project_id)`},
	{name: "idx_appdynamics_connections_project_id", query: `CREATE INDEX IF NOT EXISTS idx_appdynamics_connections_project_id ON appdynamics_connections(project_id)`},
	{name: "idx_appdynamics_inspections_project_id", query: `CREATE INDEX IF NOT EXISTS idx_appdynamics_inspections_project_id ON appdynamics_inspections(project_id)`},
	{name: "idx_applications_project_id", query: `CREATE INDEX IF NOT EXISTS idx_applications_project_id ON applications(project_id)`},
	{name: "idx_archive_finalization_jobs_project_id", query: `CREATE INDEX IF NOT EXISTS idx_archive_finalization_jobs_project_id ON archive_finalization_jobs(project_id)`},
	{name: "idx_archive_refresh_jobs_project_id", query: `CREATE INDEX IF NOT EXISTS idx_archive_refresh_jobs_project_id ON archive_refresh_jobs(project_id)`},
	{name: "idx_baseline_comparison_snapshots_project_id", query: `CREATE INDEX IF NOT EXISTS idx_baseline_comparison_snapshots_project_id ON baseline_comparison_snapshots(project_id)`},
	{name: "idx_confluence_connections_project_id", query: `CREATE INDEX IF NOT EXISTS idx_confluence_connections_project_id ON confluence_connections(project_id)`},
	{name: "idx_confluence_publications_project_id", query: `CREATE INDEX IF NOT EXISTS idx_confluence_publications_project_id ON confluence_publications(project_id)`},
	{name: "idx_dynatrace_operations_project_id", query: `CREATE INDEX IF NOT EXISTS idx_dynatrace_operations_project_id ON dynatrace_operations(project_id)`},
	{name: "idx_elastic_inspections_project_id", query: `CREATE INDEX IF NOT EXISTS idx_elastic_inspections_project_id ON elastic_inspections(project_id)`},
	{name: "idx_execution_plan_approvals_project_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_approvals_project_id ON execution_plan_approvals(project_id)`},
	{name: "idx_execution_plan_runs_project_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_runs_project_id ON execution_plan_runs(project_id)`},
	{name: "idx_execution_plan_schedules_project_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_schedules_project_id ON execution_plan_schedules(project_id)`},
	{name: "idx_folders_project_id", query: `CREATE INDEX IF NOT EXISTS idx_folders_project_id ON folders(project_id)`},
	{name: "idx_live_table_finalizations_project_id", query: `CREATE INDEX IF NOT EXISTS idx_live_table_finalizations_project_id ON live_table_finalizations(project_id)`},
	{name: "idx_live_tables_project_id", query: `CREATE INDEX IF NOT EXISTS idx_live_tables_project_id ON live_tables(project_id)`},
	{name: "idx_monitor_bindings_project_id", query: `CREATE INDEX IF NOT EXISTS idx_monitor_bindings_project_id ON monitor_bindings(project_id)`},
	{name: "idx_powerbi_publishes_project_id", query: `CREATE INDEX IF NOT EXISTS idx_powerbi_publishes_project_id ON powerbi_publishes(project_id)`},
	{name: "idx_project_live_table_instances_project_id", query: `CREATE INDEX IF NOT EXISTS idx_project_live_table_instances_project_id ON project_live_table_instances(project_id)`},
	{name: "idx_provisioning_requests_project_id", query: `CREATE INDEX IF NOT EXISTS idx_provisioning_requests_project_id ON provisioning_requests(project_id)`},
	{name: "idx_rca_analyses_project_id", query: `CREATE INDEX IF NOT EXISTS idx_rca_analyses_project_id ON rca_analyses(project_id)`},
	{name: "idx_rca_critiques_project_id", query: `CREATE INDEX IF NOT EXISTS idx_rca_critiques_project_id ON rca_critiques(project_id)`},
	{name: "idx_rca_evidence_revisions_project_id", query: `CREATE INDEX IF NOT EXISTS idx_rca_evidence_revisions_project_id ON rca_evidence_revisions(project_id)`},
	{name: "idx_release_sla_waivers_project_id", query: `CREATE INDEX IF NOT EXISTS idx_release_sla_waivers_project_id ON release_sla_waivers(project_id)`},
	{name: "idx_run_annotations_project_id", query: `CREATE INDEX IF NOT EXISTS idx_run_annotations_project_id ON run_annotations(project_id)`},
	{name: "idx_run_archive_collection_intents_project_id", query: `CREATE INDEX IF NOT EXISTS idx_run_archive_collection_intents_project_id ON run_archive_collection_intents(project_id)`},
	{name: "idx_run_archive_failures_project_id", query: `CREATE INDEX IF NOT EXISTS idx_run_archive_failures_project_id ON run_archive_failures(project_id)`},
	{name: "idx_run_archive_replica_holds_project_id", query: `CREATE INDEX IF NOT EXISTS idx_run_archive_replica_holds_project_id ON run_archive_replica_holds(project_id)`},
	{name: "idx_run_monitor_collector_readiness_project_id", query: `CREATE INDEX IF NOT EXISTS idx_run_monitor_collector_readiness_project_id ON run_monitor_collector_readiness(project_id)`},
	{name: "idx_run_monitor_sessions_project_id", query: `CREATE INDEX IF NOT EXISTS idx_run_monitor_sessions_project_id ON run_monitor_sessions(project_id)`},
	{name: "idx_run_rendezvous_project_id", query: `CREATE INDEX IF NOT EXISTS idx_run_rendezvous_project_id ON run_rendezvous(project_id)`},
	{name: "idx_scenario_comparison_policies_project_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_comparison_policies_project_id ON scenario_comparison_policies(project_id)`},
	{name: "idx_scenario_schedule_approvals_project_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedule_approvals_project_id ON scenario_schedule_approvals(project_id)`},
	{name: "idx_scenario_schedules_project_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedules_project_id ON scenario_schedules(project_id)`},
	{name: "idx_telemetry_notification_events_project_id", query: `CREATE INDEX IF NOT EXISTS idx_telemetry_notification_events_project_id ON telemetry_notification_events(project_id)`},
	{name: "idx_telemetry_notification_publications_project_id", query: `CREATE INDEX IF NOT EXISTS idx_telemetry_notification_publications_project_id ON telemetry_notification_publications(project_id)`},
}

// schemaOnlineIndexTables are the tables a live install can hold millions of
// rows in. Every index the index wave or a later change adds on one of them
// is online (TestSchemaIndexesOnLargeTablesAreOnline).
var schemaOnlineIndexTables = stringSetOf(
	"tests", "test_interval_summaries", "test_history", "audit_events", "object_activity_events",
	"shared_data_pool_rows", "run_monitor_jobs", "run_monitor_batches", "scripts",
)

// schemaDroppedIndex is an index an earlier release created that this one
// removes. init() drops it only when the catalog shows it: on SQLite in
// init(), on PostgreSQL through the online builder with DROP INDEX
// CONCURRENTLY. coveredBy names what serves every query the index served.
type schemaDroppedIndex struct {
	name      string
	table     string
	coveredBy string
}

// schemaDroppedIndexes (WP2.2) are dead or duplicate indexes.
var schemaDroppedIndexes = []schemaDroppedIndex{
	// Keyed on COALESCE(NULLIF(project_id, ''), 'default'), but the default
	// project is 'unassigned': no query can match it. The browser baseline
	// query reads idx_tests_browser_baseline_inventory_v2.
	{name: "idx_tests_browser_baseline_inventory", table: "tests", coveredBy: "idx_tests_browser_baseline_inventory_v2"},
	// Identical to the table's UNIQUE(project_id, artifact_kind, sha256).
	{name: "idx_bruno_artifacts_project_hash", table: "bruno_source_artifacts", coveredBy: "UNIQUE(project_id, artifact_kind, sha256)"},
	// Identical to the table's UNIQUE(schedule_id, planned_at).
	{name: "idx_scenario_schedule_occurrences_schedule_time", table: "scenario_schedule_occurrences", coveredBy: "UNIQUE(schedule_id, planned_at)"},
	{name: "idx_execution_plan_schedule_occurrences_schedule_time", table: "execution_plan_schedule_occurrences", coveredBy: "UNIQUE(schedule_id, planned_at)"},
	// Leading prefix of the table's UNIQUE(pool_id, generator_id).
	{name: "idx_fleet_pool_members_pool", table: "fleet_pool_members", coveredBy: "UNIQUE(pool_id, generator_id)"},
	// Leading prefix of the table's UNIQUE(project_id, name).
	{name: "idx_dynatrace_connections_project", table: "dynatrace_connections", coveredBy: "UNIQUE(project_id, name)"},
	{name: "idx_elk_connections_project", table: "elk_connections", coveredBy: "UNIQUE(project_id, name)"},
}

func stringSetOf(values ...string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}
