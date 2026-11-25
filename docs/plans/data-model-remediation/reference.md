# Reference tables

Paths are relative to the repository root; `ps/` means `pkg/storage/`. Rulings R1–R13 and the executor rules are in [README.md](README.md) and win over card text.

## 9.1 `init()` steps (`ps/sqlite_schema.go:2501-2644`)

| # | Step | Each start today | Phase 1 treatment |
|---|---|---|---|
| 2 | `ensureCompatibleImportPhysicalTableLayout` | `COUNT(*)` on import tables; drop-index loop | Catalog guard |
| 3 | `CREATE TABLE` loop | every statement | WP1.2 |
| 4 | `ALTER … size_bytes TYPE BIGINT` (PostgreSQL) | unconditional | WP1.3 |
| 5 | Column migrations | 277 `ALTER` | WP1.1 |
| 6 | `ensureLiveTableOptionalSeedBindings` | unconditional `ALTER` on PostgreSQL | WP1.3 |
| 7, 8 | Content-revision validation | full scan of `scripts`, `scenarios` | Keep |
| 10, 11, 14 | Execution-target and release backfills | table scans | Marker |
| 15, 16 | Scheduler and admission trigger installers | `CREATE OR REPLACE FUNCTION` | WP1.3 |
| 18 | `backfillDataPoolRowPagingState` | re-matches empty pools | Marker |
| 20–28 | Import, GitHub, script-id, recording, ruleset, archive-token, fleet repairs | scans; step 22 scans all scripts | Marker |
| 29 | `schemaIndexes` loop | about 145 statements | WP1.2 |
| 30, 31 | `schema_version` backfills | scans `test_interval_summaries`, `run_archives` | Marker |
| 33 | `ensureDefaultProject` | 6 `UPDATE` scans | Marker for the scans |
| 34 | `ensureLegacyApplication` | per-project loop with `UPDATE tests` | Marker |
| 35 | `ensurePostgresForeignKeys` | 152 blocks + 152 `VALIDATE` | WP1.3 |
| 38, 39 | Script and scenario revision tracking | function replace; full scans | WP1.3; scans kept |
| 40 | `recordSchemaReleases` | 92 inserts | Skip when all present |

## 9.2 Foreign keys with no child index (v92, both backends; 60 total)

- **To `projects` (25):** `analysis_definitions`, `appdynamics_connections`, `appdynamics_inspections`, `applications`, `confluence_connections`, `confluence_publications`, `dynatrace_operations`, `elastic_inspections`, `folders`, `monitor_bindings`, `preparations`, `rca_analyses`, `rca_critiques`, `rca_evidence_revisions`, `run_annotations`, `run_archive_collection_intents`, `run_archive_failures`, `run_archive_replica_holds`, `run_monitor_collector_readiness`, `run_monitor_sessions`, `run_rendezvous`, `scripts`, `telemetry_notification_events`, `telemetry_notification_publications`, `tests`.
- **To `applications` (5):** `external_result_imports`, `releases`, `scenario_library_assignments`, `script_library_assignments`, `tests`.
- **To `releases` (5):** `release_sla_waivers`, `scenario_library_assignments_releases`, `scenario_schedules`, `script_library_assignments_releases`, `tests`.
- **To `bruno_source_artifacts` (4):** raw and sanitized artifact ids on `bruno_native_import_batches` and `bruno_source_revisions`.
- **To `tests` (3):** `baseline_comparison_snapshots`, `rca_critiques`, `scenario_schedules.last_run_test_id`.
- **To `folders` (3):** `folders.parent_id`, `scripts`, `tests`.
- **Two each:** `execution_plans` (approvals, schedules); `execution_targets` (`domain_deployment_targets.default_execution_target_id`, `domain_execution_target_allowlist`); `domains` (`projects`, `repository_categories`); `scenarios` (`scenario_schedules`, `tests`).
- **One each:** `bruno_source_revisions.parent_revision_id`; `execution_targets.cluster_connection_id`; `execution_targets.cloud_connection_id`; `projects.category_id`; `repository_categories.repository_id`; `scenario_schedule_approvals.schedule_id`; `scenario_scripts.script_id`.

## 9.3 Ownership

**Scenario-project derivation sites that switch to the column (WP4.2):** `storedScenarioProjectIDTx` (`ps/sqlite_scenarios.go:107`), `validateScenarioDataPoolProjectsTx` (`:735`), `scenarioAuthoringProjectIDTx` (`ps/scenario_content_revision.go:98`), the lock helpers at `:356`, `:369`, `:400`, `updateScenarioAuthoringIfCurrent` (`:538`), `ps/library_assignments.go:204`, `validateScenarioProjectPlacement` (`ps/sqlite_tests.go:506`), `bindScenarioScheduleParent` (`ps/sqlite_schedules.go:448`), `guardScenarioWriterTx` (`ps/scenario_writer_guard.go:52`), the project-delete subquery (`ps/sqlite_projects.go:1648`); in `pkg/api`: `scenarioProjectIDFromScriptsLocked` (`persistence.go:600`), `buildStoredScenarioFromPartsLocked` (`:520`), `storeScenarioLockedWithSources` (`scenario.go:552,694`), `resolveScenarioProjectID` (`access_resolvers.go:606`), `resolveProjectIDFromScenarioScripts` (`:651`), `resolveScenarioValidationContextProjectID` (`handlers_scenarios.go:432`).

**`COALESCE` forms over `project_id` (WP4.1), 206 in total:** `COALESCE(project_id` 136; `COALESCE(NULLIF(project_id` 28; `COALESCE(<alias>.project_id` 20; `COALESCE(NULLIF(<alias>.project_id` 22. The fallback is `''`, a bound parameter, or the literal `'unassigned'`; one dead index uses `'default'`. Most affected files: `sqlite_projects.go` 18, `sqlite_schema.go` 15, `sqlite_schedules.go` 14, `sqlite_tests.go` 13, `sqlite_recordings.go` 13, `sqlite_scripts.go` 10.

**List functions where empty means all projects (WP4.9):** `ListReusableBlocks`, `ListExecutionPlans`, `ListCorrelationRulesets`, `listAuthoringSessions`, `ListCapacityReservations`, `ListCapacityReservationsByTimeRange`, `ListTests`, `ListTestsMentioningRuntimeText`, `ListObjectRepositories`, `ListScriptAuthoringSnapshots`, `ListMonitoringCollectors`, `ListExecutionPlanScheduleOccurrencesByTimeRange`, `ListGitHubSyncJobs`, `ListUsageAccountingSnapshots`, `ListGrafanaDashboards`, `ListScenarioScheduleOccurrencesByTimeRange`, `listDataPools`, `ListElasticInspections`, `ListDynatraceOperations`, `listProviderInspections`.

**`project_id` with no constraint, not retained (WP4.5):** `script_recordings`, `scenario_schedules`, `execution_plans`, `baseline_comparison_snapshots`, `scenario_comparison_policies`, `release_sla_waivers`, `scenario_schedule_occurrences`, `scenario_schedule_approvals`, `archive_finalization_jobs`, `archive_refresh_jobs`, `github_sync_jobs`, `powerbi_publishes`, `usage_accounting_snapshots`, `external_result_imports`, `authoring_sessions`, `capacity_reservations`, `provisioning_requests`, `execution_plan_runs`, `execution_plan_schedules`, `execution_plan_approvals`, `execution_plan_schedule_occurrences`, `object_repositories`, `correlation_rulesets`, `monitoring_collectors`, `reusable_blocks`, `scenario_drafts`, `grafana_dashboards`, `grafana_import_sessions`, `dashboard_definitions`, `dashboard_definition_revisions`, `grafana_dashboard_snapshots`, `project_live_table_instances`, `project_live_table_attachments`, `live_tables`, `live_table_finalizations`.

**`test_id` with no constraint, not retained:** `github_check_links`, `github_check_intents`, `powerbi_publishes`, `live_tables`. Not a run reference: `runtime_secret_provisioning_attempts.test_id`, which is polymorphic (run, scenario or retirement id, by `resource_type`) and written before its parent (WP4.5 "Leave").

## 9.4 PostgreSQL test helpers to reuse

`postgresIsolatedSchema` (`ps/insertion_order_audit_postgres_integration_test.go:538`) and `postgresIntegrationURLWithSearchPath` (`ps/postgres_scheduler_generation_integration_test.go:127`). There is no single shared helper; about 52 files create their own schema. WP0.2 should add one and use it for all new tests.

## 9.5 Existing guard tests that must keep passing

`TestSchemaReleaseFingerprintIsCurrent` (replaced by the frozen-baseline test in WP3.1), `TestSQLiteSchemaStatusRecordsConvergenceIdempotently`, `TestSchemaLedgerRejectsNewerAndChangedReleases`, `TestControllerBeforePartialOverrideRowsRefusesADatabaseThatMayHoldThem` (`ps/schema_migrations_test.go`); `TestPostgresForeignKeySpecsCoverDeclaredSchema`, `TestFreshSQLiteSchemaEnforcesEveryDeclaredForeignKey` (`ps/postgres_foreign_keys_test.go`); `TestStorageQueriesGoThroughTheDialectWrapper` (`ps/store_context_api_test.go:167`); `TestSQLiteDeletionGraphsCoverOwnedTables`, `TestPostgresDeletionGraphsCoverOwnedTables`; `TestPostgresConcurrentInitialization`; `TestGroupingCoversTheSchema`, `TestCommittedDocIsFresh` (`cmd/datamodeldoc/main_test.go`).

## 9.6 Writers

**`scripts` content writers (WP5.6):** `SaveScript` (`ps/sqlite_scripts.go:67`), `createScriptAuthoringIfAbsent` (`:144`), `updateScriptConditional` (`:362`), `upsertBrunoImportScriptTx` (`ps/sqlite_bruno_imports.go:201,226`), `CommitGitHubScriptImport` (`ps/sqlite_github.go:947`), `backfillOneBlankScriptID` (`ps/sqlite_script_id_backfill.go:123`).

**`run_monitor_jobs.payload` writers (WP5.6):** `startRunMonitorsTx` (`ps/run_monitors.go:518`), `finishRunMonitorLoadTx` (`ps/provider_run_monitors.go:133`), `AcceptProviderMonitorBatch` (`:350,722`), `CloseExpiredProviderMonitors` (`:809`), `CompleteLegacyPrometheusFlush` (`ps/prometheus_scrape_coverage.go:96`), `RecordDynatraceRunTraceIDsFencedContext` (`ps/dynatrace_run_traces.go:150`), `ClearElasticContinuation` (`ps/elastic_continuation_cleanup.go:157`), `ClearDynatraceCancellationCursorFenced` (`ps/dynatrace_cancellation.go:74`), `RetireAppDynamicsMonitoring` (`ps/monitor_retirement.go:111`), `ReserveDynatraceScanFenced` (`ps/dynatrace_scan_budgets.go:82`).

**`tests` updates the change trigger must ignore (WP5.4):** `SaveTelemetryCheckpoint` (`ps/telemetry_checkpoint.go:68`); the lock-only updates `lockExistingTestPlacement` (`ps/sqlite_tests.go:473`), `lockTelemetryNotificationRun` (`ps/telemetry_notification_outbox.go:105`), `rcaAutoAdmissionIdentity` (`ps/rca_auto_admission.go:35`), and the `status = status` lock in `TransitionTestFromShakeout` (`ps/test_shakeout_transition.go:102`).
