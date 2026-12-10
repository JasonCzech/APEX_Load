# Phase 3. Fresh baseline and migration runner

Paths are relative to the repository root; `ps/` means `pkg/storage/`. Rulings R1–R13 and the executor rules are in [README.md](README.md) and win over card text.

**Scope change, 2026-11-22 (owner).** The new schema starts as a fresh install. Databases created by earlier builds are refused, not upgraded. This replaces the earlier Phase 3: the frozen legacy baseline, the deferred-constraint pass, the SQLite rebuild helper, automatic backups and boot-step retirement are no longer built. The owner's answers:

- An older database is refused with a message, and nothing in it is changed.
- Later schema changes ship through a small run-once runner (WP3.2).
- Useful parts of the earlier Phase 3 branch are salvaged; the branch itself is left untouched until the owner says to delete it.

**Salvage source.** The uncommitted worktree `.claude/worktrees/phase3-migration-runner` (branch `claude/data-model-phase3-migration-runner`). Carry over only: the golden catalog generator and its freshness test, the boot-time drift comparison and `SchemaStatus.drift`, the dashboard schema-status view in `DatabaseBrowserPage.tsx`, and the AGENTS.md "Schema changes" section as a starting draft. Do not carry over the SQL tokenizer, the registry validators and replay simulations, the rebuild helper, the backup code, the constraint pass, boot-step retirement or the integer-widening code. New work starts from `origin/main` on a new branch.

## WP3.1 Fresh baseline · L · PR 3A

- **One schema per table.** Each `CREATE TABLE` in `schemaCreateTableStatements` absorbs every column that `schemaColumnMigrations` adds to it today, with the same type, default and nullability. Indexes stay in `schemaIndexes`. Triggers and functions are installed as part of creation. The PostgreSQL DDL is still produced by the rewriter, and PostgreSQL foreign keys are still added from `postgresForeignKeySpecs` (`ps/postgres_foreign_keys.go:33`); this PR changes no table shape.
- **Remove upgrade-only code.** Everything that exists only to bring an older database forward:
  - `schemaColumnMigrations` and `applyOptionalSchemaMigrations`;
  - the `schemaReleases` history and `schemaConvergenceFingerprint` (`ps/schema_migrations.go`);
  - `ensureCompatibleImportPhysicalTableLayout` and the import-table compatibility repairs (`ps/sqlite_import_table_compat.go`);
  - the conditional type changes (`ensurePostgresImportArtifactSizeBigint`, the PostgreSQL branch of `ensureLiveTableOptionalSeedBindings`, the scheduler-lease bigint migration, the lazy-schema timestamp repairs from WP0.5);
  - the one-way boot backfills and repairs gated by `schema_backfills` (steps 10, 11, 14, 18, 20–28, 30, 31, the `UPDATE` scans in 33, and 34 of [reference.md](reference.md) §9.1), the `schema_backfills` table, and `ensureLegacyScenariosTx` with its startup legacy-scenario check;
  - `object_activity_migrations` and any other ad-hoc ledger whose entries only repair old rows;
  - the upgrade tests and old-shape fixtures that exercise the removed code.
  
  Keep what a fresh database needs: creating the default project and legacy application rows (seed rows, written once at creation), the trigger and function installers, `ensurePostgresForeignKeys`, and the content-revision validation scans (steps 7, 8, 38 and 39), which check data rather than repair a shape. The PR description lists every removed function and test, with a count.
- **Implemented 2026-11-22:** 289 column migrations, of which 36 columns were missing from their `CREATE TABLE`. Kept on every start under the stop condition, because current write paths still need them: the Kubernetes execution-target projection, release groups, `RepairLegacyScriptRecordings`, the fleet pool pointer realignment, `ensureLegacyScenariosTx`, and the optional TimescaleDB setup.
- **Stop condition.** If a step cannot be classified as upgrade-only or fresh-install from its code and comments, stop and report it rather than guess. A step that also repairs state current write paths can still create is not upgrade-only.
- **Ledger.** Keep the `schema_migrations` table. A fresh database gets one row: version 100, name `baseline`, and a fingerprint over the baseline as each dialect builds it (table, index, trigger and function DDL after rewriting, plus the PostgreSQL foreign-key specs). Version 100 is deliberately above the last legacy release (97, `entra-directory-auth`).
- **Start-up decision**, taken before any DDL, on both dialects:
  - **Empty** (no application tables in the database or, on PostgreSQL, in the configured schema): build the baseline and write the ledger row. On SQLite this is one transaction. On PostgreSQL it runs under the existing initialization lock in one transaction; DDL is transactional there. A failure leaves the database empty.
  - **At the baseline** (row 100 present, fingerprint matches): no DDL. Run pending migrations (WP3.2).
  - **Anything else is refused** and nothing is changed: ledger rows 1–97 (a database from a build before the new schema); application tables without a ledger; a row-100 fingerprint that does not match (a database built from an earlier draft of the baseline, see WP3.7); a version above the binary's (kept from today). The message names what was found and says what to do: point the controller at a new, empty database (or PostgreSQL schema). It never suggests deleting the old one.
- **Older builds against a new database.** Builds from before this PR check the ledger first and refuse a version above their own before running any DDL (`ensureSchemaMigrationLedger`, `ps/schema_migrations.go:270-284`, step 1 of `init()`). Confirm once by starting a build of that same `origin/main` commit against a new-schema database on each dialect, and record the message in the PR description.
- **HA.** Every replica of a deployment must run a build with the new schema against the same new database. A rolling upgrade from an older build is not possible; the runbook says so (WP3.4).
- **Tests:**
  - `TestBaselineMatchesMainFreshInstall` (both dialects): the catalog of a fresh database equals the catalog of a fresh install of the `origin/main` commit this PR branches from (recorded in the PR description), captured once into `ps/testdata/`, except for a listed set of removed objects (`schema_backfills`, removed ledgers). Column order may differ; everything else must match.
  - `TestEmptyDatabaseGetsTheBaselineAtomically`: a failure injected partway through creation leaves no tables and no ledger row.
  - `TestStartRefusesPreBaselineDatabase` (ledger rows 1–97), `TestStartRefusesTablesWithoutLedger`, `TestStartRefusesBaselineFingerprintMismatch`: each leaves the database byte-for-byte unchanged on SQLite and the catalog unchanged on PostgreSQL, and the message names the cause.
  - `TestUpToDateRestartIssuesNoDDL` keeps passing.
  - `TestPostgresConcurrentInitialization`: several controllers starting on an empty database produce one baseline.

## WP3.2 Small run-once runner · M · PR 3B

- **Registry:** an append-only list after the baseline, starting at 101. Each migration has a version, a name, explicit SQLite statements, explicit PostgreSQL statements (sent without rewriting), an optional Go data step that receives the transaction, and a fingerprint over its own content.
- **Execution:** for each pending version in order, one transaction: statements, data step, ledger row, commit. A failure rolls back that migration, leaves the ledger unchanged and fails the start with the migration's name and the failing statement.
- **Checks kept:** contiguity, identity mismatch, and refusal of a database newer than the binary.
- **Pending is not foreign.** WP3.1 classifies a ledger that differs from the build's as `foreign_ledger`, which offers desktop Start fresh. Once the registry has entries, a ledger that is the baseline plus a prefix of the registry is "pending migrations": it is migrated, never refused and never offered Start fresh. Add a test for it.
- **Indexes:** a migration's index on a large table may be marked `online`; on PostgreSQL it goes to the Phase 2 background builder (`CREATE INDEX CONCURRENTLY`) and does not hold the ledger row back. WP3.1 left the builder with no producer and removed its 8 PostgreSQL tests; this card reconnects it and restores that coverage from git history.
- **Not built:** deferred constraints, a rebuild helper, automatic backups, boot-step retirement, statement classification, catalog-diff guards. The migration author is responsible for existing rows: a new constraint on a populated table either ships with a data step that makes the rows valid, or fails the start. A SQLite constraint change writes its own rebuild statements. AGENTS.md (WP3.4) says this.
- **Registry is empty** until the baseline is sealed (WP3.7). Before that, schema changes edit the baseline.
- **Tests** (with test-only registries, in tables named `planned_*` so they never collide with real tables):
  - `TestMigrationsRunExactlyOnce`: a reopen issues no migration statements.
  - `TestMigrationFailureRollsBackAndLeavesLedgerUnchanged` (both dialects).
  - `TestSchemaMigrationFingerprintsMatch`.
  - `TestFreshInstallRunsBaselineThenMigrations`: a fresh database ends at the last migration.

## WP3.3 Golden catalogs and drift report · S · PR 3B · salvaged

- **Golden catalogs** `ps/testdata/schema-head.sqlite.json` and `schema-head.postgres.json`, generated and checked by a freshness test. The PostgreSQL file makes the real PostgreSQL schema reviewable in diffs.
- **At boot:** compare the live catalog to the golden one. Differences are logged and exposed as `SchemaStatus.drift`; they do not block startup. The dashboard database page shows them.
- **Repair mode** (`APEXLOAD_SCHEMA_REPAIR=1`): re-create missing indexes, triggers and functions from the baseline and migrations. Anything else is reported only. The backfill re-runs it controlled before are removed in WP3.1.

## WP3.4 Contributor and operator documentation · S · PR 3C

- AGENTS.md "Schema changes" section:
  - Before the seal (WP3.7): edit the baseline, update the goldens, recreate your dev database.
  - After the seal: one migration with per-dialect DDL, the Go struct and column constant, `cmd/datamodeldoc` classification, authored-column lists.
  - The author handles existing rows (WP3.2).
- `docs/ENTERPRISE_PLATFORM_RUNBOOK.md:417-424`:
  - Databases created before the new schema cannot be upgraded; start the new build on a new, empty database.
  - All replicas move together.
  - No release can be rolled back across a schema version without a restore.
  - Back up before upgrading; nothing is backed up automatically.
- `cmd/datamodeldoc`: per-table notes rendered into `docs/DATA_MODEL.md` saying what misnamed tables hold (`appdynamics_inspections` and `appdynamics_quota_*` hold Prometheus data; `bruno_*` hold all imports; `tests` holds runs).

## WP3.5 One column list per core table · M · PR 3C

- **Problem:** the `scripts` column list is repeated at about 12 sites in 7 files, `scenarios` at 8, `projects` at 5, and `tests` has two 54-column inserts (`ps/sqlite_tests.go:138`, `:213`).
- **After:** one column constant and one scan helper per table, following `testSelectColumns` (`ps/sqlite_tests.go:809`) and `liveTableColumns` (`ps/live_tables.go:114`) and `projectTableColumns` (`ps/project_live_table_sql.go:15`). Replace the inline copies at `ps/sqlite_scripts.go:59,65,144,362`, `ps/sqlite_bruno_imports.go:202,225`, `ps/sqlite_github.go:883,946`, `ps/sqlite_script_id_backfill.go:125`, `ps/sqlite_import_source_retention.go:232`, `ps/sqlite_scenarios.go:190,272,341,395,411`, `ps/sqlite_projects.go:1369,1422,1437,1453`. Some of these sites may be removed in WP3.1; re-check them at head.
- No behaviour change. Existing tests are the guard.

## WP3.6 Eight-byte floats on PostgreSQL · S · PR 3D · baseline edit

- **Found by:** WP0.1's parity rule L7. The DDL rewriter leaves `REAL` unchanged, and PostgreSQL `real` is a 4-byte float (about 7 significant digits); SQLite stores 8 bytes.
- **Columns (12):** the 11 metric columns of `test_interval_summaries` (throughput, the percentile columns, error rate, the lag columns) and `scenario_scripts.transaction_response_time_sla_ms`. The L7 allow-list names them.
- **After:** the rewriter maps `REAL` to `DOUBLE PRECISION`, so the baseline creates 8-byte floats. SQLite is unchanged. No table rewrite or lock concern, because no existing database is converted.
- **Tests:** `TestPostgresFloatColumnsAreEightByte` (catalog check); a round-trip test that a value such as 123456.789 survives a write and read; the L7 allowances for these 12 are removed.

## WP3.7 Seal the baseline · S · PR 3E

- **Until sealed**, every schema PR in Phases 3–5 edits the baseline directly. Each edit changes the row-100 fingerprint, so a developer database built from an earlier draft is refused (WP3.1) and must be recreated. No migration code is written for these changes.
- **Seal** after the last Phase 4 and Phase 5 schema PR merges (decision D7, owner, 2026-11-22). Sealing pins the baseline fingerprint in `TestBaselineFingerprintIsFrozen`; from then on, any edit to the baseline fails that test with a message pointing at the migration registry (WP3.2).
