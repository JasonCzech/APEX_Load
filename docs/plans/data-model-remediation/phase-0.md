# Phase 0. Guard rails and measurement

Paths are relative to the repository root; `ps/` means `pkg/storage/`. Rulings R1–R13 and the executor rules are in [README.md](README.md) and win over card text.

## WP0.1 Schema catalog reader and lint · M · PR 0A

- **New production file `ps/schema_catalog.go`.** A dialect-neutral snapshot type: tables → columns (name, type, nullable, default, primary-key position), foreign keys (columns, parent, delete action), indexes (name, columns, unique, partial, expression), triggers. Two loaders: SQLite through `pragma_table_info`, `pragma_foreign_key_list`, `pragma_index_list/info` (extend what `cmd/datamodeldoc/main.go:64-144` reads with delete action and non-unique, partial and expression indexes); PostgreSQL through `pg_constraint`, `pg_index`, `pg_attribute`, `information_schema.columns`. It is production code because WP1 reuses it.
- **New tests** `ps/schema_lint_test.go` (SQLite) and `ps/schema_lint_postgres_integration_test.go`. Rules:
  - L1: every foreign key's child columns are a leading prefix of a non-partial index, primary key or unique constraint.
  - L2: every `project_id` column leads some index.
  - L3: no non-unique index duplicates or is a leading prefix of another index or unique constraint on the same table.
  - L4: every `project_id` and `test_id` column has a foreign key, or an allowance with a reason.
  - L5: every table has a primary key, or an allowance.
  - L6: every index in the live catalog is declared in `schemaIndexes` or the table DDL.
  - L7: SQLite and PostgreSQL catalogs agree on tables, columns, index names, foreign keys and delete actions.
- **Allow-list** `schemaLintAllowances`: rule + `table.column` → reason. Two guard tests: the count per rule equals a recorded constant, and every allowance still fires (pattern: `assertDeletionDeclarationsUsed`, `ps/sqlite_deletion_graph_coverage_test.go:300`). Seed L4 from `retainedAfterProjectDeletionTables` (`:47`), `retainedAfterTestDeletionTables` (`:71`) and `logicalRefs` (`cmd/datamodeldoc/domains.go:123`).
- **Expected first counts** (regenerate at head): L1 60, L2 47, L3 6, L5 2 (`test_history`, `test_interval_summaries`), L6 2 (the lazy-only indexes).
- **Done when:** both lint tests pass in the existing PostgreSQL CI job (`.github/workflows/ci.yml:1124-1158`) and the counts are recorded in the PR description.

## WP0.2 Seeded-volume fixture, benchmarks and plan assertions · M · PR 0B

- **Fixture** `ps/scale_fixture_test.go`: deterministic synthetic data inserted with bulk SQL, sized by `APEXLOAD_SCALE_FIXTURE` = `S` (1k runs, CI default), `M` (10k), `L` (100k runs, 200 projects, 2k scripts, 500 scenarios, 3,600 interval rows for 200 runs and 60 for the rest, 1M audit events). Works on both dialects through the fixture helpers in [reference.md](reference.md) §9.4.
- **Benchmarks** (both dialects): store reopen on a current database; `ListTests("")`; `ListTests(project)`; `GetTest` by id and by ref key; `DeleteTest`; project delete; script delete; one `SaveHistory` tick; `ListScripts("")`; audit insert; audit retention delete. In `pkg/api`: boot load and scenario reload.
- **Plan assertion helper** usable from any storage test: given a query and an index name, pass when the plan uses it. SQLite reads `EXPLAIN QUERY PLAN` detail (precedent `ps/object_activity_index_test.go:94`); PostgreSQL reads `EXPLAIN (FORMAT JSON)` after `ANALYZE`. A second helper fails on a sort node where an ordering index is expected (precedent `ps/monitor_object_cleanup_retention_test.go:211-216`).
- **PostgreSQL run simulation**: 10 minutes of ticks and checkpoints against one run, recording `n_tup_upd`, `n_tup_hot_upd` and dead tuples for `tests` from `pg_stat_user_tables`. WP5.10 decides on this.
- **Done when:** baseline numbers for S, M and L on both dialects are committed as a Markdown table next to this spec.

## WP0.3 Query timing in the dialect wrapper · S · PR 0C

- **Where:** the six context methods on `storeDB` and the six on `storeTx` (`ps/sqlite.go:411-421`, `:443-465`). Every statement already passes through them.
- **After:** each call is timed. At or above a threshold (`APEXLOAD_DB_SLOW_QUERY_MS`, default 250) it logs `slog.Warn` with duration and the first 160 characters of the rewritten statement. Arguments are never logged.
- **Observer hook:** an optional package-level callback receiving statement text, duration and error class, so `pkg/api` can feed a Prometheus histogram without `pkg/storage` importing a metrics client. Tests use the same hook to count statements (WP1, WP5.2).
- **Rewrite cache:** memoise `rewriteSQL` output for PostgreSQL in a bounded map (statements under 4 KB, at most 5,000 entries), because the regex pipeline runs on every statement today.
- **Tests:** `TestSlowQueryLogOmitsArguments`; `TestQueryObserverSeesEveryStatement`; `TestRewriteCacheReturnsIdenticalSQL` over every statement the storage tests issue.

## WP0.4 PostgreSQL connection defaults · S · PR 0C

- **Where:** `NewPostgresStore` and `applyConnectionOptions` (`ps/sqlite.go:314-362`).
- **Before:** pool unbounded unless `APEXLOAD_DATABASE_MAX_OPEN_CONNS` is set; no session parameters.
- **After:** when unset, max open 20, max idle 5, idle time 5 minutes. Session parameters added to the connection config when the DSN does not already set them: `application_name=apexload-controller`, `idle_in_transaction_session_timeout=10min`. `statement_timeout` and a global `lock_timeout` stay off by default and become opt-in env vars, because long deletes and project locks legitimately wait.
- **Edge case:** tests pass `search_path` through the DSN; it must survive.
- **Tests:** `TestPostgresPoolDefaultsApplyWhenUnset`; `TestPostgresSessionParametersRespectDSNOverrides` (integration, reads `SHOW`).

## WP0.5 Remove lazy DDL · S · PR 0D · new release

- **Delete** the bodies and call sites of `ensureMonitorQuotaSchema` (`ps/monitor_quotas.go:12`), `EnsureElasticInspectionSchema` (`ps/elastic_inspections.go:51`), `EnsureDynatraceOperationSchema` (`ps/dynatrace_operations.go:43`), `EnsureMonitorInspectionSchema` (`ps/monitor_inspections.go:35`), `EnsurePrometheusInspectionSchema` (`ps/prometheus_inspections.go:27`), `EnsurePrometheusSchema` (`ps/sqlite_prometheus_connections.go:13`). Remove them from their interfaces and from the API callers (`pkg/api/elastic_inspections.go:57`, `pkg/api/prometheus_connections_inspections.go:57,185`, `pkg/api/prometheus_connections.go:151`).
- **Move** `idx_dynatrace_operations_poll` and `idx_appdynamics_inspections_poll` into `schemaIndexes`.
- **PostgreSQL repair:** a guarded block converts any `timestamp without time zone` column on `prometheus_connections` and the two `appdynamics_quota_*` tables to `timestamptz` (pattern: `postgresSchedulerLeaseGenerationBigintMigration`, `ps/sqlite_schema.go:2858`).
- **Tests:** lint L6 allowance count drops to 0; the 21 former call sites still pass their existing tests.

## WP0.6 Cutoff-based interval trim · S · PR 0D

- **Where:** `trimPersistedTestHistory` and `SaveHistory` (`ps/sqlite_tests.go:1904-2058`).
- **Before:** every insert is followed by a trim that selects row ids past offset 3,600. The PostgreSQL form deletes by `ctid` with no run filter on the outer statement, which is unsafe on a TimescaleDB hypertable (suspected; `ctid` repeats across chunks).
- **After:** one dialect-neutral statement: delete this run's rows older than the timestamp of its 3,600th-newest row. Both planners use `idx_test_interval_summaries_test_time` for it (`EXPLAIN` checked). Run it every 60th insert per run and once when the run ends. Retained rows are at most 3,660.
- **Edge cases:** rows sharing the cutoff timestamp are kept. The per-run insert counter is in memory; after a restart the first trim simply runs at the next multiple.
- **Tests:** `TestTrimPersistedHistoryOnlyTouchesItsOwnRun` (two runs, both dialects); `TestSaveHistoryTrimsOnEverySixtiethInsert`; `TestTrimKeepsAtMostLimitPlusBatch`.
