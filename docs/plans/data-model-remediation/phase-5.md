# Phase 5. Read path at scale

Paths are relative to the repository root; `ps/` means `pkg/storage/`. Rulings R1–R13 and the executor rules are in [README.md](README.md) and win over card text.

**Fresh install (2026-11-22).** New tables and columns in this phase are baseline edits (WP3.1, WP3.7), not migrations; promoted columns are maintained by their writers from the first row, with no backfill.

## WP5.1 Token-gated script and scenario refresh · S · PR 5A · no schema

- **Where:** `refreshScriptsForHARead` (`pkg/api/script.go:1117`), `refreshScenariosForHARead` (`pkg/api/scenario.go:1124`).
- **Before:** a full reload whenever the 250 ms window has passed, and unthrottled from 15 forced callers.
- **After:** both first read `SchedulerContentVersion` (`ps/scheduler_content_version.go:13`) and return when it equals the last applied token; the logic exists at `pkg/api/persistence.go:325-341`. A forced call forces the token check, not the reload.
- **Stop condition:** the token covers `scripts`, `scenarios`, `scenario_scripts`, `scenario_schedules`, `scenario_data_pool_bindings` (`:91`). List every table the two reloads read. Any table not covered (for example `monitor_bindings`, library assignments) is added to the trigger list or excluded from the short-circuit.
- **Tests:** `TestContentRefreshSkipsReloadWhenTokenUnchanged`; one behavioural test per covered table that a change triggers a reload.

## WP5.2 Set-based boot and reload · M · PR 5A

- **New batched store reads**, 500 ids per statement (precedent `ListTestCapacityBindings`, `ps/sqlite_tests.go:763`): run archives by run ids; latest history point by run ids; scenario scripts and data-pool bindings by scenario ids. Reuse `ListAllScenarioSchedules` (`ps/sqlite_schedules.go:539`).
- **Callers:** `loadStoredTests` (`pkg/api/persistence.go:622`), `reloadStoredTestSnapshotLocked` (`:719`), `loadStoredScenarios` (`:196`), `reloadStoredScenariosApplied` (`:230`). Stop calling `GetScenario` per row; `ListScenarios` already returns the same columns.
- **Test** `TestBootQueryCountIsIndependentOfRunCount`: statement counts at 10 and at 1,000 runs differ only by chunking.

## WP5.3 Persist the finished-run summary · M · PR 5B

- **Before:** a finished run's `live_metrics` and sparkline are rebuilt on every boot and reload from interval rows (`GetHistoryLimit`, then `compactTerminalManagedTestLocked`, `pkg/api/persistence.go:~1736`).
- **After:** one new column, `tests.terminal_summary_json`, written once in the save that records the terminal status. Boot and reload read it from the row. A baseline edit; there are no older rows to fall back for.
- **Tests:** `TestTerminalSummaryWrittenOnceAtTerminalTransition`; `TestBootUsesTerminalSummaryWithoutHistoryQuery`.

## WP5.4 Run change log for incremental follower sync · L · PR 5C · design review before coding

- **Schema:** singleton `run_change_revision(id, revision)` and `run_change_log(revision, test_id, op, changed_at)`.
- **Triggers on `tests`**, following the scheduler token (`ps/scheduler_content_version.go:76-124`): on PostgreSQL a deferred constraint trigger that bumps the singleton once per transaction and writes one log row per changed run; on SQLite plain row triggers. The update trigger fires only when a tracked column changes. It ignores `telemetry_checkpoint_json` and `telemetry_checkpoint_revision` (written per metrics batch) and the lock-only no-op updates listed in [reference.md](reference.md) §9.6.
- **Why it has no gaps:** on PostgreSQL the singleton row lock is taken at commit, so revision order equals commit order. SQLite has one writer.
- **Reader:** `reloadStoredTestSnapshotLocked` keeps a cursor, reads log rows past it, fetches the changed runs by id in chunks, and applies them through the existing per-record path (`applyStoredManagedTestSnapshot`, `pkg/api/persistence.go:1033`; identity rules at `:995`). Delete entries go through the existing vanished-run handling.
- **Full reload stays for:** a cursor older than the log horizon, a store without the capability, leadership acquisition (`pkg/api/testexecution.go:2812-2852`), and a periodic reconcile (default 5 minutes).
- **Pruning:** the leader deletes log rows older than 24 hours in batches.
- **Tests:** `TestRunChangeLogRecordsStateChangesNotCheckpoints`; `TestFollowerAppliesOnlyChangedRuns` (statement count); `TestFollowerFallsBackToFullReloadPastHorizon`; `TestConcurrentWritersProduceOrderedRevisions` (PostgreSQL integration); `TestDeletedRunDisappearsFromFollower`.

## WP5.5 Run summary read · L · PR 5F · gated

- **Gate 1:** after WP5.2 and WP5.4, re-measure boot time and memory at 100k runs. Proceed only if either misses the target agreed in decision D4.
- **Gate 2:** list which `ManagedTest` fields the dashboard run list, `apexctl`, the MCP server and `pkg/api/handlers_scenarios.go:616` read from `GET /tests`. The owner confirms the list.
- **Then:** a storage read selecting only those columns, skipping the 17 JSON blobs in `testSelectColumns` (`ps/sqlite_tests.go:809`). The existing `summary` flag (`pkg/api/handlers.go:235-277`) starts returning the reduced shape; the default stays full for one release. Followers hold finished runs as summaries and load the full row by id for detail. Regenerate the OpenAPI document and TypeScript contract.

## WP5.6 Promote filtered JSON fields · M · PR 5D

| Promotion | Replaces | Maintained by |
|---|---|---|
| Table `script_data_pool_links` (script with cascading key, project, pool reference, alias) | `dataPoolLinkPrefilter` and its two readers (`ps/sqlite_datapool_script_links.go:33,113,177`) | One helper called from the six script writers ([reference.md](reference.md) §9.6) |
| Column `scripts.import_source`, index `(project_id, import_source)` | `ListImportedScriptIdentities` (`ps/imported_script_identities.go:29-36`) | Same writers, plus `activateImportSourceRevision` (`ps/sqlite_bruno_imports.go:474`) |
| Columns on `run_monitor_jobs`: `pack`, `has_provider_cursor`, `retired_continuations_pending` | `PollDynatraceCancellationJobs` (`ps/dynatrace_cancellation.go:14-18`); `elasticCleanupReadyPredicate` (`ps/elastic_continuation_cleanup.go:56-61`), which runs on every collector poll | One payload-write helper used by all ten payload writers ([reference.md](reference.md) §9.6), deriving the columns from the payload so they cannot drift |

- `monitorResourceInUseTx` (`ps/monitor_resource_references.go:11`) switches to the existing `source_id` column and `idx_monitor_jobs_source`.
- Read the comment on the v91 marker `scriptDataPoolLinksPhase` (`ps/schema_migrations.go:136-141`) before designing the link table; it belongs to the linked-datasets work.
- **Stay as text scans, on an allow-list:** runtime "mentions" (`ps/sqlite_tests.go:959`, `ps/scenario_runtime_mentions.go:21`), incident search (`ps/threshold_incidents.go:181`). (The startup legacy-scenario check is removed in WP3.1.)
- **Tests:** `TestScriptDataPoolLinksFollowEveryScriptWriter`; `TestRunMonitorJobDerivedColumnsMatchPayload` after each writer; `TestNoJSONLikePrefiltersOutsideAllowList`; plan assertions for the three rewritten queries.

## WP5.7 Interval-row retention · L · PR 5E · default off

Finished runs read interval rows from the database today, so retention needs two steps first.

1. WP5.3, so lists and boot no longer need the rows.
2. **Archive-backed reads.** When a run is finished, its archive is complete and its rows have been pruned, these read the archive's interval file (`pkg/api/archive_writer.go:161-162`): `GetTestMetricsWindow` (`pkg/api/tests.go:61-80`), `attachStoredTerminalHistory` (`pkg/api/test_history_cache.go:161`), and the native-evidence, dependency and byte-series handlers. Archive adjunct refresh (`pkg/api/archive_interval_distributions.go:190`, `pkg/api/archive_joint_intervals.go:322`) re-reads database rows, so a pruned run is marked not refreshable.
3. **Retention task** on the leader (pattern: `startAuditRetentionCadence`, `pkg/api/audit_retention.go:92`): delete interval rows of finished runs with a completed archive older than `APEXLOAD_INTERVAL_ROW_RETENTION_DAYS` (default 0, off), one run per statement, a bounded number of runs per pass. Record `tests.interval_rows_pruned_at`.

- **Tests:** `TestPrunedRunServesMetricsFromArchive` for each endpoint; `TestRetentionSkipsRunsWithoutCompleteArchive`; `TestRetentionIsOffByDefault`.

## WP5.8 Audit and activity · M · PR 5E

- **Batched retention.** `DeleteAuditEventsBefore` (`ps/sqlite_auth.go:1684`) deletes at most 5,000 rows per statement, oldest first, each batch in its own transaction, for both tables.
- **Keyset paging.** `ListAuditEvents` (`:1700`) and `ListObjectActivity` (`ps/object_activity.go:111`) accept an "after" cursor next to offset. On PostgreSQL the order includes `insert_seq` (`ps/insertion_order.go:43`); add an index that supplies it only if the plan test shows a sort at M size.
- **Index diet, deferred.** `audit_events` has six secondary indexes. Decide which to drop from `pg_stat_user_indexes` on a real install. `TestSQLiteSchemaIncludesAuditFilterIndexes` (`ps/sqlite_test.go:761`) pins three of them.
- **Tests:** `TestAuditRetentionDeletesInBatches`; `TestAuditKeysetPagingMatchesOffsetPaging`.

## WP5.9 Authorization lookup query count · S · PR 5F

- `getUserByQuery` runs two statements on every OIDC and trusted-header request (`ps/sqlite_auth.go:1623-1632`; `pkg/api/auth_resolution.go:74-118`). Make it one joined read. No caching, so revocation stays immediate.
- `ListUsers` reads bindings once per user (`:1153-1159`). Batch by user id.

## WP5.10 Measure-first items · PR 5F

| Item | Do it when |
|---|---|
| Move the telemetry checkpoint to `run_telemetry_checkpoints`, keyed by run with a cascading key (written per metrics batch at `ps/telemetry_checkpoint.go:68`) | The WP0.2 run simulation shows a HOT ratio under 0.9 for `tests`, or dead tuples above twice live tuples |
| Primary key on `test_interval_summaries` | Logical replication or a TimescaleDB feature needs it |
| Drop audit indexes | Real-install statistics show zero scans over at least 30 days |
