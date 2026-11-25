# Phase 1. Quiet boot

Paths are relative to the repository root; `ps/` means `pkg/storage/`. Rulings R1–R13 and the executor rules are in [README.md](README.md) and win over card text.

One PR, one release. Goal: restarting a controller on an up-to-date database issues no DDL and no full-table writes.

## WP1.1 Catalog preflight for column migrations · S

- **Where:** `applyOptionalSchemaMigrations` (`ps/sqlite_schema.go:2844`).
- **After:** load the catalog once (WP0.1) and skip every migration whose `table.column` exists. Keep `isDuplicateColumnErr` as a fallback for a race between replicas.
- **Guard test** `TestColumnMigrationNamesMatchTheirStatements`: every entry's `name` is `table.column` and matches the table and column in its `ALTER`.

## WP1.2 Skip existing tables and indexes · S

- **Where:** the `CREATE TABLE` loop (`:2511-2515`), `dataPoolRowsPageIndex` (`:2567`), the `schemaIndexes` loop (`:2606-2610`).
- **After:** issue only statements whose table or index is missing from the catalog. On PostgreSQL even a no-op `CREATE INDEX IF NOT EXISTS` takes a lock that blocks writers.

## WP1.3 Conditional type changes, constraints and functions · S

- The unconditional `ALTER COLUMN size_bytes TYPE BIGINT` (`:2516-2520`) and the PostgreSQL branch of `ensureLiveTableOptionalSeedBindings` (`ps/live_table_bindings.go:28-31`) gain catalog guards.
- `ensurePostgresForeignKeys` (`ps/postgres_foreign_keys.go:217`): one catalog query for all `apexload_fk_*` constraints; run the add block only for a missing or mismatched constraint; run `VALIDATE` only where `convalidated` is false.
- The four trigger installers (`ps/scheduler_content_version.go:25`, `ps/start_admission_revision.go:19`, `ps/script_content_revision_tracking.go:151`, `ps/scenario_content_revision_tracking.go:205`): compare stored function source to the expected text before `CREATE OR REPLACE FUNCTION`. Two of them already do this for triggers.

## WP1.4 Run-once markers for boot backfills · M

- **New table** `schema_backfills(name PRIMARY KEY, completed_at)`.
- **Gate** each one-way legacy repair behind a marker named after its fingerprint phase: steps 10, 11, 14, 18, 20–28, 30, 31, the six `UPDATE` scans in step 33, and step 34 of the table in [reference.md](reference.md) §9.1. A step runs when its marker is absent and writes the marker in the same transaction where it has one.
- **Qualification rule:** a step may be gated only if current write paths cannot re-create the state it repairs. The executor records, per step, the write path that guarantees this. Steps 7, 8, 38 and 39 (content-revision validation scans) stay unconditional for now.
- **Escape hatch:** `APEXLOAD_SCHEMA_REPAIR=1` ignores markers for one start.
- **Tests:** `TestBackfillsRunOnceThenSkip`; `TestSchemaRepairModeRerunsBackfills`; per-step upgrade tests that already exist must still pass from an old-shape fixture.

## WP1.5 Initialization lock hygiene on PostgreSQL · S

- **Where:** `initializePostgres` and `withPostgresInitializationLock` (`ps/postgres_initialization.go:17-40`).
- **After:** the pinned session sets a 5-second `lock_timeout`; a DDL statement that times out is retried with backoff and logged with its table. The peers' wait for the advisory lock becomes configurable (`APEXLOAD_DATABASE_INIT_TIMEOUT`, default 10 minutes) and logs every 15 seconds.
- **Test** `TestPostgresInitializationRetriesOnLockTimeout` (integration): another session holds a lock on a table that needs a new column; init completes after release, and a concurrent read on that table is never blocked longer than the timeout.

**Phase exit test** `TestUpToDateRestartIssuesNoDDL` (both dialects): reopen a current database with the WP0.3 observer attached; assert zero statements starting with `ALTER`, `CREATE`, `DROP` or containing `VALIDATE CONSTRAINT`, zero swallowed errors, and fewer than 40 statements in total.
