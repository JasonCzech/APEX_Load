# Phase 2. Index wave

Paths are relative to the repository root; `ps/` means `pkg/storage/`. Rulings R1–R13 and the executor rules are in [README.md](README.md) and win over card text.

## WP2.1 Online index builder · M · PR 2A

- **Extend** `schemaIndex` (`ps/sqlite_schema.go:2337`) with an `online` flag, and add a `schemaDroppedIndexes` list.
- **PostgreSQL:** after `init()` returns and the advisory lock is released, a background routine builds missing `online` indexes one at a time with `CREATE INDEX CONCURRENTLY`. Before each build it checks `pg_index.indisvalid` and drops a leftover invalid index. It uses its own session with no lock or statement timeout, and a try-lock so only one replica builds. Failure is logged and retried next start; it never fails startup.
- **SQLite:** `online` is ignored; indexes are built in `init()`.
- **Status:** `SchemaStatus` (`ps/schema_migrations.go:150`) gains `pending_indexes`.
- **Online set:** any new index on `tests`, `test_interval_summaries`, `test_history`, `audit_events`, `object_activity_events`, `shared_data_pool_rows`, `run_monitor_jobs`, `run_monitor_batches`, `scripts`.
- **Stop condition:** with TimescaleDB enabled, concurrent builds on a hypertable behave differently. Build plainly there and flag it for verification on a live TimescaleDB.
- **Tests:** `TestOnlineIndexBuilderRepairsInvalidIndex`; `TestOnlineIndexBuilderRunsOutsideTheInitializationLock`; `TestStartupSucceedsWhileIndexesArePending`.

## WP2.2 Drop dead and duplicate indexes · S · PR 2A

| Index | Why |
|---|---|
| `idx_tests_browser_baseline_inventory` | Hard-codes project `'default'`; no query can match (`:2419`) |
| `idx_bruno_artifacts_project_hash` | Identical to a `UNIQUE` (`:2454`, `:640`) |
| `idx_scenario_schedule_occurrences_schedule_time` | Identical to a `UNIQUE` (`:2400`, `:390`) |
| `idx_execution_plan_schedule_occurrences_schedule_time` | Identical to a `UNIQUE` (`:2404`, `:1671`) |
| `idx_fleet_pool_members_pool` | Prefix of a `UNIQUE` (`:2424`, `:1497`) |
| `idx_dynatrace_connections_project`, `idx_elk_connections_project` | Prefix of `UNIQUE(project_id, name)` |

Remove each from `schemaIndexes`, add it to `schemaDroppedIndexes`, and drop it only when the catalog shows it (concurrently on PostgreSQL). Precedent: `ps/sqlite_import_table_compat.go:210-214`. Lint L3 count goes to 0.

## WP2.3 Indexed ref-key lookups · S · PR 2A

- **Where:** `GetTestContext` (`ps/sqlite_tests.go:748`), `ps/browser_resource_archive_identity.go:33`, `readScriptAuthoringSnapshotByRefKeyTx` (`ps/script_content_revision.go:168`), `GetScenarioAuthoringSnapshotByRefKey` (`ps/scenario_content_revision.go:273`).
- **Before:** the partial unique indexes (`ps/sqlite_schema.go:2382-2384`) cannot be used, because the queries do not repeat the index predicate. SQLite scans; PostgreSQL scans under a generic plan.
- **After:** ref-key lookups repeat the predicate (`ref_key` not null and not empty), which lets both planners use the index (`EXPLAIN` checked on SQLite). The id-or-ref-key lookup becomes two indexed steps: by id, then by ref key.
- **Behaviour change:** when one string is both a run's id and another run's ref key, the id match wins. State this in the function comment.
- **Tests:** plan assertions for all four; `TestGetTestPrefersIDOverRefKey`.

## WP2.4 Index wave · M · PR 2B · new release

Rules: every index serves a foreign key or a named query; composite where a known query filters and sorts; nothing on `telemetry_checkpoint_*` (written per metrics batch). The lint output at head is authoritative; the table is the starting point.

| Table | Index columns | Serves |
|---|---|---|
| `tests` | `(project_id, start_time DESC, id)` | `ListTests` (`ps/sqlite_tests.go:912`); project-delete subqueries; key to `projects` |
| `tests` | `(status, start_time DESC)` | `ListTestsByStatus` (`:1018`), used on failover |
| `tests` | `(scenario_id)`, `(folder_id)`, `(application_id)`, `(release_id)` | Parent deletes; counts at `ps/sqlite_scenarios.go:547`, `ps/sqlite_projects.go:2242` |
| `scripts` | `(project_id, created_at DESC, id)`, `(folder_id)` | `ListScriptAuthoringSnapshots` (`ps/script_content_revision.go:228`) |
| `scenario_schedules` | `(scenario_id, created_at)`, `(release_id)`, `(last_run_test_id)` | `ListScenarioSchedules` (`ps/sqlite_schedules.go:531`); run delete (`ps/sqlite_tests.go:1878`) |
| `preparations` | `(project_id, state)` | Reference checks (`ps/elastic_secret_references.go:82`) |
| `baseline_comparison_snapshots` | `(test_id, created_at DESC)` | `ps/baseline_comparisons.go:55` |
| `object_activity_events` | `(created_at)` | Retention delete (`ps/sqlite_auth.go:1685`) |
| `capacity_reservations` | `(start_at, end_at)` | Cross-project time range (`ps/sqlite_timeslots.go:103`) |
| `project_live_table_attachments` | `(table_id)` | Maintenance sweep (`ps/project_live_table_maintenance.go:15`) |
| `external_result_imports` | `(project_id, created_at DESC, id)`, `(application_id)` | `ps/sqlite_archives.go:519-547` |
| `authoring_sessions` | `(project_id, updated_at DESC)` | `ps/sqlite_scripts.go:932` |
| `github_sync_jobs` | `(project_id, created_at DESC)` | `ps/sqlite_github.go:1702` |
| `github_webhook_deliveries` | `(received_at DESC)` | `ps/sqlite_github.go:1773` |
| `usage_accounting_snapshots` | `(generated_at DESC, created_at DESC)` | `ps/sqlite_usage.go:62` |
| `shared_data_pool_rows` | `(pool_id, id)` | `ps/sqlite_datapools.go:1016` |
| `rca_critiques` | `(test_id)` | `ps/rca_analyses.go:603` |
| Remaining unindexed foreign keys | single column each | Section 9.2 |
| Remaining tables with `project_id` not leading an index | `(project_id)`, or an allowance with a reason | Lint L2 |

## WP2.5 Plan tests and exit benchmark · S · PR 2B

- `TestSchemaQueryPlans` (table-driven, M fixture, both dialects): one row per query named in WP2.4, asserting index use and no sort where the index supplies order.
- Re-run WP0.2. Record project delete, script delete, `ListTests(project)`, tick write and `SaveTest` latency, and the HOT update ratio for `tests`.
- **Done when:** exit checks in the README PR map hold; lint L1 and L2 allowances are empty or each carries a reason.
