# APEX Load data-model remediation: implementation spec

## 1. Context

The schema reached release v92 (165 tables, 1,766 columns, 152 foreign keys, 141 explicit indexes plus 2 created lazily) without an overall data-model plan. An audit of the DDL, the query code and the storage layer found that table design is not what limits scale. Three things are:

1. Every controller start re-issues the whole schema history against a live database.
2. Foreign keys and scope columns are missing indexes.
3. HA followers re-read whole tables into memory, and the schema gives them no change cursor.

Data quality has one structural gap (`scenarios` has no project) and one broad gap (125 references with no constraint). Maintainability cost sits in how the schema is migrated and how the PostgreSQL schema is derived.

This spec turns every audit recommendation into work packages. Priorities, from the owner: PostgreSQL first (SQLite stays supported), scale readiness.

**Fresh install (owner, 2026-11-22).** The new schema starts as a fresh install. Databases from earlier builds are refused with a message, not upgraded; later schema changes ship through a small run-once runner. Phase 3 was rewritten for this, and Phase 4 and 5 schema changes became edits to the baseline with no expand, backfill or contract steps. The earlier Phase 3 branch is kept, uncommitted, only as a salvage source.

**Scope reading.** Every roadmap item is in scope, including the ones the audit marked "later" or "measure first". The changes the audit advised against are listed as non-goals in section 3 with the reason; they are not specified. Say so if any of them should be.

**Detail level.** Design level: what changes, where (file and symbol), behaviour before and after, tests by name and assertion, done-when. No function bodies.

## 2. Baseline facts the cards rely on

Verified by reading code, by introspecting a live SQLite database (migration 89) and a PostgreSQL 16 catalog (migration 84), and by read-only `EXPLAIN`. Paths are relative to the repo root; `ps/` means `pkg/storage/`.

| Fact | Evidence |
|---|---|
| Schema is built by `init()`, which re-runs every step on every start | `ps/sqlite_schema.go:2501-2644` |
| 277 `ALTER TABLE … ADD COLUMN` run each start with no existence check; errors are swallowed by text match | `ps/sqlite_schema.go:2844-2851`, `:2883-2886` |
| Local PostgreSQL log: 1,895 "already exists" errors over 7 starts | `docker logs` of the local stack |
| Each start also runs about 145 `CREATE INDEX IF NOT EXISTS`, 152 `VALIDATE CONSTRAINT`, 4 unconditional `CREATE OR REPLACE FUNCTION`, and about 15 table-scanning backfills | step table in [reference.md](reference.md) §9.1 |
| Version rows are labels recorded after convergence; fingerprint covers SQLite DDL text only | `ps/schema_migrations.go:165-250`, `:284-305` |
| PostgreSQL DDL is the SQLite DDL rewritten at run time; inline foreign keys are stripped and re-derived | `ps/sqlite.go:529-560`, `ps/postgres_foreign_keys.go:33-243` |
| 60 of 152 foreign keys have no index on the child column, on both backends | catalog query; list in [reference.md](reference.md) §9.2 |
| `tests` has no index on `project_id`, `status`, `scenario_id`, `folder_id`, `application_id`, `release_id`, `start_time` | `ps/sqlite_schema.go:2384`, `:2419-2421` |
| `GetTest` (`WHERE id = ? OR ref_key = ?`) is a full scan on SQLite | `ps/sqlite_tests.go:749`; `EXPLAIN QUERY PLAN` |
| `tests` has no `updated_at` or row revision; follower reload re-reads and re-decodes every row | `ps/sqlite_schema.go:712-768`; `pkg/api/persistence.go:719-961` |
| The scheduler content token covers scripts, scenarios and 3 child tables, but the read-path refresh does not use it | `ps/scheduler_content_version.go:13,91`; `pkg/api/persistence.go:325-341` |
| Finished runs read interval rows from the database, not the archive | `pkg/api/tests.go:61-80`, `pkg/api/test_history_cache.go:161` |
| `GET /tests` returns the full `ManagedTest`; the `summary` flag is only echoed | `pkg/api/tests.go:804-1046`, `pkg/api/handlers.go:235-277` |
| `scenarios` has no `project_id`; about 25 functions derive it from scripts | `ps/sqlite_scenarios.go:76-144`; list in [reference.md](reference.md) §9.3 |
| A script's project never changes in place (only the boot backfill writes it) | `ps/sqlite_schema.go:2913`; `ps/sqlite_scripts.go:52-70` |
| Default project id is `unassigned`; 206 `COALESCE(...project_id...)` reads in 52 files | `pkg/config/project.go:4`; grep |
| `report:verdict:<run>` keys in `app_settings` are never deleted | `pkg/api/report_run_verdict.go:24`; `ps/sqlite_tests.go:1872` |
| Six lazy `Ensure*Schema` functions run DDL on request paths; two indexes exist only there | `ps/dynatrace_operations.go:43-48`, `ps/monitor_inspections.go:35-40` |

Counts and lists in this spec were regenerated on 2026-11-20 from fresh v92 schemas built from `origin/main` 7439abd6d on SQLite and on PostgreSQL 16. Both backends agree; PostgreSQL has 2 extra columns (`insert_seq` on `audit_events` and `object_activity_events`) and stores all 145 `*_json` columns as `text`. The lint in WP0.1 regenerates every list at head; where a list here disagrees with the lint, the lint wins.

## 3. Non-goals

| Not doing | Reason |
|---|---|
| Converting JSON columns to `jsonb` | Several blobs are matched or compare-and-swapped byte-for-byte (`ps/rca_auto_admission.go:158`, `ps/telemetry_checkpoint.go:70`). WP5.6 promotes the filtered fields instead. |
| Splitting `tests` into header and document tables | PostgreSQL already stores large values out of line. The one justified split (the telemetry checkpoint) is WP5.10, gated on measurement. |
| One declarative table spec rendering both dialects | Transcribing 165 tables to replace a rewriter that works. The fresh baseline keeps the SQLite DDL as its source; migrations after the seal carry explicit per-dialect DDL. |
| Merging the duplicate table families | No query benefit; several carry per-table triggers written twice. Exception: service-account grants (WP4.11). |
| Renaming `tests`, `bruno_*`, `appdynamics_*` | A rename was tried and reverted (`ps/sqlite_import_table_compat.go:133`). WP3.5 documents the real contents instead. |
| Time-partitioning interval summaries; adding a primary key to them | Rows are deleted per run, not per time window. A key is needed only for replication features. |
| `CHECK` constraints for enum columns | On SQLite each change is a table rebuild. WP4.8 gives one status registry instead. |
| Retyping existing integer flags and text timestamps | Low payoff, touches bound values in many queries. Ruling R6 governs new columns only. |
| Shrinking the 198-method `Store` interface | Outside data-structure scope. |

## 4. Rulings

These win over card text where they conflict.

- **R1. Both dialects, PostgreSQL first.** Every schema change ships for both backends in one PR. PostgreSQL behaviour is specified first; SQLite may use a simpler mechanism.
- **R2. Expand, migrate, contract, after the seal only.** Until the baseline is sealed (WP3.7), schema changes edit the baseline directly. After it, a contract step (drop, `NOT NULL`, new constraint, removing a fallback read) ships at least one release after the code stops needing the old shape.
- **R3. Constraints are declared, not deferred.** Constraints live in the baseline and hold from the first row. After the seal, a migration that adds one to a populated table carries the data step that makes existing rows valid; otherwise it fails the start (WP3.2).
- **R4. Blob columns stay `text`.**
- **R5. No table renames.** `tests` means runs. New run-scoped tables are named `run_*` and key on `test_id`.
- **R6. Conventions for new objects only.** Tables plural snake_case. Foreign-key columns `<parent>_id`. Times `*_at`, UTC, `DATETIME`/`TIMESTAMPTZ`. Actors `*_by`. Booleans `BOOLEAN` on PostgreSQL and `INTEGER` on SQLite, never plain integer on both. Floats `DOUBLE PRECISION` on PostgreSQL. JSON columns `*_json`. Indexes `idx_<table>_<columns>`. Constraints `apexload_fk_<table>_<column>`.
- **R7. Every new table declares** a primary key, a scope column (`project_id` or `test_id`) with a foreign key and delete action, and an index leading on each foreign-key child column. The lint accepts no allow-list entry for a new table.
- **R8. The lint allow-list only shrinks.**
- **R9. The default project is `unassigned`.** Never write NULL or `''`.
- **R10. Speed claims need numbers.** Each phase exit check is measured on the seeded fixture from WP0.2.
- **R11. `app_settings` is for singletons, counters and compare-and-swap documents.** Anything keyed by an entity id gets a table.
- **R12. Back up before upgrading.** Nothing is backed up automatically; the runbook says to back up before a release with migrations (WP3.4).
- **R13. New JSON blob families carry a `schema_version` field.**

## 5. Executor rules

- Merge `origin/main` before every build or test run (AGENTS.md, Testing Policy).
- Every change ships tests for SQLite and PostgreSQL. PostgreSQL tests use the `postgres_integration` build tag and `APEXLOAD_TEST_POSTGRES_URL`; run them with `scripts/ci-local.sh --postgres`.
- Until WP3.1 lands, a schema change appends a `schemaReleases` entry with the new fingerprint (`ps/schema_migrations.go:30`). After WP3.1 and until the seal (WP3.7), it edits the baseline and its goldens. After the seal, it is a migration (WP3.2).
- After any schema change run `go generate ./pkg/storage`; classify new `*_id` columns in `cmd/datamodeldoc/domains.go`.
- After a `Store` interface change regenerate `pkg/api/store_overlay_test.go` (`cmd/storeoverlay`). After a route change run `go generate ./pkg/api`.
- A column added to `scripts` or `scenarios` must be considered for `scriptAuthoredColumns` / `scenarioAuthoredColumns` (`ps/script_content_revision_tracking.go:10`, `ps/scenario_content_revision_tracking.go:10`). Adding it there changes installed triggers on next boot.
- One PR per row of the PR map in section 6. Do not combine.
- Follow the AGENTS.md commit policy: independent adversarial review before each commit.
- **Stop and report** instead of improvising when a cited symbol has moved, a count differs by more than 10%, or a card's stop condition fires.

## 6. Phases and PR map

Sizes: S about a day, M a few days, L a week or more.

| Phase | PR | Work packages | Depends on | Exit check |
|---|---|---|---|---|
| 0. Guard and measure | 0A | WP0.1 | – | Lint green on both backends; allow-list counts recorded |
| | 0B | WP0.2 | 0A | Baseline numbers committed |
| | 0C | WP0.3, WP0.4 | – | Slow-query log visible; pool bounded by default |
| | 0D | WP0.5, WP0.6 | 0A | No DDL on request paths; trim touches only its own run |
| 1. Quiet boot | 1 | WP1.1–WP1.5 | 0A, 0C | Up-to-date restart issues 0 DDL and 0 swallowed errors |
| 2. Index wave | 2A | WP2.1–WP2.3 | 1 | Dead and duplicate indexes gone; run lookup indexed on SQLite |
| | 2B | WP2.4, WP2.5 | 2A, 0B | Unindexed-key allow-list empty or justified; project delete ≥10× faster at 100k runs; tick write latency within 5% |
| 3. Fresh baseline | 3A | WP3.1 | 1 | Empty database built in one step; older databases refused unchanged; catalog equals a fresh install of main minus upgrade-only objects |
| | 3B | WP3.2, WP3.3 | 3A | Runner proven with test migrations; drift reported at boot |
| | 3C | WP3.4, WP3.5 | 3A | One column list per core table; docs updated |
| | 3D | WP3.6 | 3A | All float columns are 8-byte on PostgreSQL |
| | 3E | WP3.7 | every Phase 4 and 5 schema PR | Baseline fingerprint frozen |
| 4. Ownership and integrity | 4A | WP4.2 | 2B, 3A | `scenarios.project_id` is `NOT NULL` with a key; no derivation outside write validation |
| | 4B | WP4.3 | 3A | `app_settings` size independent of run count |
| | 4C | WP4.4 | 2B | Merged (#423) |
| | 4D | WP4.1 | 4A, 3A | `project_id` `NOT NULL` on the listed tables; no `COALESCE(project_id` reads |
| | 4E | WP4.5, WP4.6, WP4.7 | 4D, 3A | Deletion coverage green for 5 roots; domain delete atomic |
| | 4F | WP4.8 | – | Merged (#408) |
| | 4G | WP4.9, WP4.10, WP4.12, WP4.13 | – | – |
| | 4H | WP4.11 | 3A | Grants stored as rows; JSON grant columns gone |
| 5. Read path at scale | 5A | WP5.1, WP5.2 | 0B | Boot query count constant in run count; idle follower refresh is one read |
| | 5B | WP5.3 | 3A | Finished runs load without interval rows |
| | 5C | WP5.4 | 5A, 3A | Follower refresh reads rows in proportion to changes |
| | 5D | WP5.6 | 3A | No JSON `LIKE` prefilter outside the allow-list |
| | 5E | WP5.7, WP5.8 | 5B | Interval table bounded by retention; audit deletes batched |
| | 5F | WP5.5, WP5.9, WP5.10 | measurements from 0B | Decided by recorded numbers |

WP5.1 has no schema and may ship right after Phase 0.

## 7. Work packages

| File | Phase |
|---|---|
| [phase-0.md](phase-0.md) | Phase 0. Guard rails and measurement |
| [phase-1.md](phase-1.md) | Phase 1. Quiet boot |
| [phase-2.md](phase-2.md) | Phase 2. Index wave |
| [phase-3.md](phase-3.md) | Phase 3. Migration runner |
| [phase-4.md](phase-4.md) | Phase 4. Ownership and integrity |
| [phase-5.md](phase-5.md) | Phase 5. Read path at scale |
| [reference.md](reference.md) | Reference tables (section 9): `init()` steps, unindexed keys, ownership lists, test helpers, guard tests, writers |

## 8. Decisions for the owner

The spec assumes the default in each row.

| # | Decision | Default assumed |
|---|---|---|
| D1 | Scenarios whose scripts span projects | No longer applies: fresh install, and the write invariant refuses them |
| D2 | Losing the self-repair of converge-on-every-start | Accept it; WP3.3 reports drift at boot and repair mode re-creates missing indexes, triggers and functions |
| D3 | Secrets left in external providers when a project is deleted | Leave them and record an audit event |
| D4 | Targets that decide whether WP5.5 is built | Boot under 30 seconds and follower memory under 1 GB at 100k runs |
| D5 | Retention period for interval rows of archived runs | Ship switched off |
| D6 | Whether the "all recommendations" scope includes any non-goal in section 3 | No |
| D7 | When the baseline is sealed (WP3.7) | **Decided by the owner, 2026-11-22:** after the last Phase 4 and Phase 5 schema PR merges |

## 10. Risks

1. **No upgrade from older databases.** By owner decision, a database from a build before the new schema is refused; its data is not carried over. There is also no down-migration after the seal. Mitigations: the refusal changes nothing in the old database; the runbook says to back up before upgrading (R12).
2. **Loss of self-repair** once the schema is built once. Mitigation: drift report and repair mode (WP3.3).
3. **HA cut-over.** All replicas must move to the new schema together, on a new database; older builds refuse it before any DDL. After the seal, rolling upgrades follow R2, lock timeout and retry on DDL (WP1.5) and online index builds (WP2.1).
4. **Stale followers** if the change log misses a write. Mitigation: periodic full reconcile and full reload on leadership (WP5.4).
5. **SQLite cannot alter constraints.** Before the seal this costs nothing, because constraints are declared in the baseline. After it, a constraint change is a table rebuild the migration author writes, carrying triggers and indexes.
6. **TimescaleDB.** Concurrent index builds and the trim behave differently on hypertables; nothing here was verified on a live TimescaleDB.
7. **Non-owner database logins.** Some installs run with a login that does not own the tables (`ps/insertion_order.go:145-162`); new DDL classes can fail there. Every DDL step logs the statement class and table on failure.
8. **Spending the budget on tidiness.** Phases 0–2 and WP5.1–5.4 carry the scale benefit; Phase 4 carries the quality benefit. The rest is maintainability.

## 11. Verification of this spec

Checked on 2026-11-20 against `origin/main` 7439abd6d:

- **Citations.** 219 file references and 90 symbol references were checked: file exists, line within the file, symbol within 25 lines of the cited line or the function enclosing it. Two wrong citations were fixed. The four files Phase 0 creates are, as expected, absent.
- **Counts and lists.** Regenerated from fresh v92 schemas on SQLite and PostgreSQL 16. Every list in [reference.md](reference.md) and every lint count in WP0.1 matched both backends.
- Statements marked "suspected" stay marked until a test proves them: the TimescaleDB trim, the import-asset leak, the cross-project scenario delete failure.
- Not verified anywhere in this spec: production data volumes, real workload statistics, live TimescaleDB behaviour.
