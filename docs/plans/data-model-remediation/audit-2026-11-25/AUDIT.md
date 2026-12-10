# Data-model remediation — end-of-program audit

Date: 2026-11-25 · Audited: main `0104924bf` (all 30 program PRs, #404–#459) against the plan in this folder and the
owner decisions in `decisions/`. "Before" state: `6880bc30d`.

## Verdict

- **Completeness:** every work package is implemented as amended, or deferred by the owner (WP5.5, WP5.10, and the
  migration hardening cut from #440). No card is missing. A handful are partial in small ways (listed under Low).
- **Correctness:** no High finding. **Seven Medium findings**, all confirmed by failing proof tests or by two auditors
  independently. The built schema itself is sound on both dialects: 184 tables, 232 foreign keys, all indexes and types
  match between SQLite and PostgreSQL and match the approved foreign-key classification.
- **The baseline was sealed today.** Four schema items are cheap to fix by reopening the seal now and expensive as
  migrations later (section 3).

## 1. How it was audited

| Auditor | Scope | Method |
|---|---|---|
| A | Phases 0–3, card by card | Read code; ~185 guard tests on both dialects; seeded restart; PostgreSQL dump-and-restore |
| B | Phases 4–5, card by card | Read code; all 125 rows of the FK classification against both schemas; card tests on both dialects |
| C | Final schema as built | Fresh SQLite and PostgreSQL databases; live catalogs compared; 15 deletes on a fully populated database |
| D | Cross-PR interactions | ~35 real storage entry points under concurrent stress on PostgreSQL; 18 deletes on a full database |

Full gates on merged main (CI has not run since #438):

| Gate | Result |
|---|---|
| `go build ./...`, `go vet` (storage, api, cmd) | pass |
| `go generate` drift (storage, api) | none |
| `./pkg/storage/...` SQLite, full | pass |
| `./pkg/storage/...` PostgreSQL, full | pass |
| `./pkg/api` full (three chunks) and sub-packages | pass |
| `./cmd/... ./desktop/...` | pass except `cmd/openapits` `TestDashboardHookRoutesHaveGeneratedOpenAPIBindings` (`useScriptApi.ts:396`, known, from dashboard work outside this program) |
| `./pkg/api` PostgreSQL tests (`-tags postgres_integration -run Postgres`) | pass |

Proof tests for every finding are saved in `_proofs/` (same relative paths as the repository).

## 2. Medium findings

**M1. PostgreSQL deadlock: writers that lock a run first, against project delete.** (Auditor D; introduced by WP4.5)
WP4.5 gave `archive_refresh_jobs`, `archive_finalization_jobs` and similar tables a foreign key to `projects`. Their
writers lock the run row first, then insert the project-keyed row (which key-shares the project). Project delete locks
the project, then every run. Adding or editing a note on a run, or an archive finalize/refresh, while its project is
deleted aborts one side with a deadlock error. Proven for `CreateTestNoteAndArchiveRefresh`, `BumpArchiveRefreshJob`,
`SaveArchiveFinalizationJob`; about ten more writers have the same shape by reading (finalization rebinding/completion,
archive collection and failure records, Grafana snapshots, telemetry notification enqueue, SLA waiver save, import-source
retain). Fix: key-share the owning project first in each (`keyShareOwningProjectFirst`).
Proof: `_proofs/pkg/storage/review_aud_project_delete_deadlock_postgres_integration_test.go`.

**M2. The two retention tasks can delete both copies of a run's history.** (Auditors B and D; WP5.7)
Archive retention filters out pruned runs once, when it plans. If interval-row retention prunes a run between that plan
and the run's archive delete, the archive is deleted too: no rows, no archive, permanent 503. Fix: re-check
`interval_rows_pruned_at` under the archive fence before each archive delete (or make the store delete conditional on it).
Proofs: `_proofs/pkg/api/review_aub_archive_retention_race_test.go`, `review_aud_retention_race_test.go`.

**M3. Interval-row retention permanently loses the latency probe series.** (Auditor B; WP5.7; owner call)
Database interval rows carry per-interval latency probes (DNS, connect, TLS, first byte) that feed the route-latency
chart. The archive has no field for them. The runbook says so in one sentence, but the plan assumed the archive holds
everything the rows do, and this loss was never put to the owner. Options: archive the latency field and prune only runs
whose archive has it, or accept the loss. Proof: `_proofs/pkg/api/review_aub_pruned_latency_test.go`.

**M4. The seal makes a documented step impossible.** (Auditors A and C; WP3.7)
`AGENTS.md` tells a migration author to add a new `scripts`/`scenarios` column to the authored-column lists, and a test
forces every new `tests` column into the run-change tracked or ignored list. Those lists generate sealed trigger text, so
adding a name changes the sealed fingerprints. The only edit that passes every guard is "ignored", which hides the
column from HA followers. A migration cannot replace the trigger function either: the start check would refuse the
database. Fix: freeze baseline copies of the three lists for the fingerprint, and say in `AGENTS.md` that tracking a new
column needs the deferred migration-declared trigger support.
Proofs: `_proofs/pkg/storage/review_aua_seal_lists_test.go`, `review_auc_seal_test.go`.

**M5. The PostgreSQL query-plan guard never runs in any gate.** (Auditor A; WP2.5)
`TestSchemaQueryPlansPostgres` skips unless `APEXLOAD_SCALE_FIXTURE` is M or L; neither CI nor `scripts/ci-local.sh`
sets it. Run by hand it passes (41 rows). Fix: set it for that test in the PostgreSQL job — a CI workflow change, which
needs the owner's OK.

**M6. Every run save moves the script/scenario content token.** (Auditor D; WP5.1 × run saves)
`validateScenarioProjectPlacement` takes its lock with a no-op `UPDATE scenarios`, and the content triggers bump on any
update. So saving any run that has a scenario bumps the content token and the start-admission revision; followers then
reload all scripts and scenarios. WP5.1's gate only helps while no such run is saved. Fix: bump only when a column
differs, or take the lock without an UPDATE (trigger text is sealed: needs the reseal or a migration).
Proof: `_proofs/pkg/storage/review_aud_token_bump_test.go`.

**M7. Two reservation binds still deadlock with project delete.** (Auditor D; pre-existing TODO, now reproduced)
`BindCapacityReservationToTest` and `CreateTestAndBindCapacityReservation*` lock the reservation before the project.
Fix: key-share the project first. (The same TODO lists schedule update and reservation reject; those did not deadlock.)

## 3. Cheap now, expensive after real installs (reopen the seal?)

All change the sealed baseline, so each needs either a reseal now (developer databases recreated once more) or a
migration later.

1. `tests.scenario_auto_assigned` is a true/false value stored as `bigint` on PostgreSQL — the only boolean added by the
   program that is not `BOOLEAN` there. Retyping later means `ALTER COLUMN TYPE` on the busiest table.
2. Interval-row retention has no index or marker on `tests`: its two candidate queries scan the table and re-probe every
   already-pruned run each pass. An index on `tests` after the seal is a blocking build (online builds for migrations
   are deferred).
3. M6's fix (content triggers bump only on a real change) edits sealed trigger text.
4. Naming: `rca_auto_admissions.start_time` / `end_time` should end in `_at` (R6).
5. Optional: write-only `updated_at` / `updated_by` on the two report tables; six Entra index names outside the naming
   rule (not this program's work).

## 4. Low findings

- Drift report blind spots: a trigger re-created with different events or `UPDATE OF` list, a no-op SQLite trigger body,
  and all 56 CHECK constraints go unreported; a comment claims more. (C)
- A SQLite DSN can turn foreign keys off and nothing refuses it; run delete then leaves rows in eight tables now that
  cascades replaced manual deletes. (C)
- `object_archive_states` rows are never deleted with their script, scenario or project (polymorphic table, outside the
  coverage walk). (D)
- `SaveCapacityReservation`'s upsert can move a reservation to another project (no API path does). (B)
- Execution-plan timeslots are project-checked only in the API, not in storage as schedules are. (C)
- Reservation retention rolls back its whole batch when one reservation becomes referenced mid-statement; retried next
  pass. (D)
- WP3.5: two inline 16-column script `UPDATE` lists remain (`updateScriptConditional`, `CommitGitHubScriptImport`). (A)
- `DeleteApplication`'s reference count still scans `tests` on PostgreSQL. (A)
- Tests on one dialect only: WP5.4 follower tests and WP5.1 refresh tests (SQLite); two run-change tests (PostgreSQL).
  Ports pass. (B)
- R8: the L7 allow-list grew 2 → 4 (PostgreSQL-only keyset indexes from WP5.8) with no recorded decision; #443 merged
  with that lint red until #446. Justified; record it. (A)
- WP0.2 exit check "baseline numbers committed": the plan, numbers and decisions exist only in this untracked folder. (A)
- Lint L7 does not compare CHECKs, defaults or trigger shape (compared by hand: they match). (C)
- False or stale comments: five handlers say a `project_id` has no foreign key; `orphan_audit.go` header;
  `query_observability.go` (metrics hookup that does not exist); `schema_lint_test.go:152`; `schema_boot_test.go:41`;
  the guard-test note on `reconcileQueuedScenarioScheduleOccurrenceForTest`. (A, B, D)
- R11: one per-recording `app_settings` family (`browserRecordingSaveLocatorKey`) and run-sequence keys remain;
  pre-existing, outside WP4.3. (B, C)

## 5. Sound deviations from the plan (no action)

- Restart statement budgets are 45 (SQLite) and 53 (PostgreSQL), not "fewer than 40"; measured 35 and 50.
- Phase 2 exit: project delete is 3.4× faster, not 10× (accepted earlier).
- WP2.3 uses one statement with the id ranked first rather than two lookups.
- WP4.4's audit skips retained and polymorphic references by design.
- WP4.5: `scenario_schedules.last_run_test_id` keeps NO ACTION (delete paths clear it by hand).
- WP4.7 reuses `analysis_cleanup_jobs` for import-asset cleanup; WP4.11 adds `service_account_scopes`.
- WP5.3 "provisional" summaries; WP5.7 deletes in 5,000-row chunks after a stamp.

## 6. Confirmed sound (highlights)

- SQLite ↔ PostgreSQL parity: tables, columns, types, keys, delete actions, indexes; 12 float columns are 8-byte; no
  4-byte integers; 354 `timestamptz`.
- Foreign keys match all 125 rows of the approved classification; the four omitted keys' reason holds in the code.
- Sealed fingerprints, golden catalogs, index-name list and the frozen reference agree; no intended-change list hides a
  difference.
- Deletes on a fully populated database succeed on both dialects with identical effects; no raw foreign-key refusal;
  late tables go with their parent.
- 26,256 concurrent operations across ~35 entry points with no deadlock when project delete is not involved; singleton
  lock order (scheduler → admission → run change) holds everywhere traced.
- A seeded restart issues no DDL and no writes; a PostgreSQL dump-and-restore starts at the baseline with no drift.
- WP4.1: no writer can store a NULL or empty project in the 20 required tables.

## 7. Not verified

TimescaleDB; PostgreSQL versions other than 16; L-size fixture runs; cross-project populated deletes; the "by reading"
writers in M1.
