# Phase 4. Ownership and integrity

Paths are relative to the repository root; `ps/` means `pkg/storage/`. Rulings R1–R13 and the executor rules are in [README.md](README.md) and win over card text.

**Fresh install (2026-11-22).** Schema changes in this phase edit the baseline (WP3.1, WP3.7). There are no expand, backfill, dual-write or contract steps, and no existing rows to repair: constraints are declared in `CREATE TABLE` and hold from the first row.

## WP4.1 One spelling of the default project, `NOT NULL` · L · PR 4D

- **Tables:** `applications`, `releases`, `scripts`, `tests`, `shared_data_pools`, `script_recordings`, `scenario_schedules`, `execution_plans`.
- **Baseline:** `project_id` is `NOT NULL` with a not-empty check on these tables. Write paths set `unassigned` where they write NULL or `''` today; `releases.project_id` is written from its application and `scenario_schedules.project_id` from its scenario (after WP4.2).
- **Read switch:** per table, replace `COALESCE(project_id, '')` and `COALESCE(NULLIF(project_id, ''), ?)` with the bare column. 206 sites in 52 files; variants are in [reference.md](reference.md) §9.3.
- **Guard test** `TestNoProjectIDCoalesceOnNormalisedTables`: parses storage sources and fails on a `COALESCE` over `project_id` for a listed table. `TestProjectIDRejectsNullAndEmpty` (both dialects) for each listed table.
- **Also:** un-wrap the predicates that defeat `(project_id, planned_at)` indexes (`ps/sqlite_schedules.go:1206-1208`, `ps/sqlite_execution_plan_schedules.go:972`).

## WP4.2 `scenarios.project_id` · L · PR 4A

- **Baseline:** `project_id TEXT NOT NULL` with a foreign key to `projects`, an index `(project_id, updated_at DESC)`, and a `ProjectID` field on `storage.Scenario` (`ps/storage.go:854`). Keep it out of `scenarioAuthoredColumns`.
- **No backfill.** Decision D1 (scenarios whose scripts span projects) no longer applies: the write invariant below means such a scenario cannot be stored.
- **Write paths set the column:** `saveScenarioTx` (`ps/sqlite_scenarios.go:177`), `createScenarioWithBindingsTx` (`:265`), `updateScenarioWithDataPoolBindings` (`:302`), `createScenarioAuthoringIfAbsent` (`ps/scenario_content_revision.go:460`), `updateScenarioAuthoredRowTx` (`:647`). The request's `project_id` (`pkg/api/runner.go:2635`) is now stored.
- **Invariant, checked on every scenario and scenario-script write:** each script's project equals the scenario's. `projectIDForScenarioScriptsTx` (`ps/sqlite_scenarios.go:76`) and `scenarioRequestedProjectIDTx` (`ps/scenario_content_revision.go:321`) remain as the validators.
- **Read switch:** the derivation sites in [reference.md](reference.md) §9.3 read the column.
- **Behaviour changes:**
  - A scenario created with no scripts keeps its project. Today storage says `unassigned` and the API cache says empty.
  - Project delete (`ps/sqlite_projects.go:1648`) selects scenarios by column, so zero-script scenarios are deleted with their project.
  - Project delete also removes scenario-script rows of quarantined scenarios that point at the project's scripts. Without this the script delete at `:1793` would fail on the foreign key (suspected today).
- **Tests:** `TestZeroScriptScenarioKeepsItsProject`; `TestProjectDeleteRemovesZeroScriptScenarios`; `TestScenarioScriptsMustMatchScenarioProject`; `TestCreateScenarioPersistsProjectID`; resolver tests in `pkg/api`.

## WP4.3 Per-run `app_settings` families become tables · M · PR 4B

| New table | Replaces key | Key and columns | Value today |
|---|---|---|---|
| `run_report_annotations` | `report:annotations:<run>:<profile>` | `(test_id, profile)`; `payload_json`, `updated_at`, `updated_by` | `ReportAnnotations` (`pkg/api/report_annotations.go:30`) |
| `run_report_verdicts` | `report:verdict:<run>` | `test_id`; `payload_json`, `updated_at`, `updated_by` | `runReportVerdict` (`pkg/api/report_run_verdict.go:16`) |
| `run_notification_claims` | `run:notifications:<run>:<kind>` | `(test_id, kind)`; `claimed_at`, `marker` | timestamp text or the outbox marker |
| `rca_auto_admissions` | `run:notifications:<run>:rca-auto-admission:v1` | `test_id`; `project_id`, `incarnation`, `start_time`, `end_time`, `token`, `version` | `RCAAutoAdmission` (`ps/rca_auto_admission.go:14`) |

- All four reference `tests` with cascading delete.
- **Storage:** typed methods replace the generic setting calls at `pkg/api/report_annotations.go:127,210,228`, `pkg/api/report_run_verdict.go:31-91`, `ps/run_notification_claims.go:21`, `ps/telemetry_notification_outbox.go:174-182`, `ps/rca_auto_admission.go:63-165`. Compare-and-swap keeps its stored-text comparison. The admission list becomes a keyset scan on `test_id`, replacing the `LIKE` scan (`:108`). A claim for a deleted run fails on the foreign key, replacing the hand-written existence check.
- **Remove** the prefix deletes at `ps/sqlite_tests.go:1872-1877` and `ps/sqlite_projects.go:1704-1708`; the cascading keys replace them. No key is migrated and no fallback read is kept.
- **Tests:** `TestRunFamiliesNeverWriteAppSettings`; `TestReportAnnotationCompareAndSwapPreserved`; `TestNotificationClaimAfterRunDeleteIsRefused`; `TestRCAAdmissionKeysetPaging`; `TestRunDeleteCascadesReportRows`.

## WP4.4 Orphan audit · M · PR 4C · merged (#423)

- **Fresh install:** once WP4.5 declares a reference's key, the audit and its repair policy for that reference are removed. The audit remains for references that stay unconstrained (polymorphic or retained) and for the WP4.12 checks.

- **Read-only checker** returning, per reference, the count of child rows whose parent is missing and up to five sample ids. It covers every reference WP4.5 will constrain and uses the Phase 2 indexes.
- **Surfaces:** a warning summary at boot (never fatal) and an admin endpoint that returns the findings. A second admin action repairs a named reference, dry-run by default, using the policy recorded for it in WP4.5 (delete the child row, or clear the reference).
- **Tests:** `TestOrphanAuditFindsSeededOrphans`; `TestOrphanRepairDryRunChangesNothing`; `TestOrphanRepairAppliesThePolicy`.

## WP4.5 Constrain owned references · L · PR 4E

- **First deliverable, reviewed by the owner before any DDL:** a classification of every unconstrained reference (79 `logicalRefs`, plus `project_id` and `test_id` columns from [reference.md](reference.md) §9.3) into cascade, no action, set null, or leave with a reason.
- **Pre-classified:**
  - Leave: every table in the two retained lists (`ps/sqlite_deletion_graph_coverage_test.go:47,71`), the polymorphic and non-reference columns (`pkg/storage/schemacatalog/domains.go`). This includes `runtime_secret_provisioning_attempts.test_id` (corrected 2026-11-21, WP4.4 review). It is polymorphic: by `resource_type` it holds a run id, a scenario id, or a `retire:<uuid>` retirement id. It is also written before its parent exists, because leader recovery uses it to roll back or retire provider credentials. A foreign key would break every scenario and retirement journal insert, and a delete repair would strand provider credentials.
  - Cascade: `project_id` on tables project delete already hard-deletes; `test_id` on `powerbi_publishes`, `live_tables`; `live_table_journal.table_id`; `provisioning_events.request_id`; `dashboard_definition_revisions.definition_id`.
  - Set null: optional pointers such as `scenario_schedules.timeslot_id`, `pending_approval_id`, `last_run_test_id`.
  - Stop condition: `github_check_links` and `github_check_intents`, where run delete applies a guard (`ps/sqlite_tests.go:1752-1810`).
- **Mechanism:** declare each key in the baseline: inline in the SQLite `CREATE TABLE`, and in `postgresForeignKeySpecs` for PostgreSQL with the existing naming function (`ps/postgres_foreign_keys.go:116`). No `NOT VALID`, no rebuild, no orphan gating.
- **Dependencies:** an index on every new child column (lint L1); for a `project_id` key, WP4.1's write-path change for that table first, because a write of `''` would violate the key.
- **Follow-through:** remove constrained entries from `logicalRefs` (the generator's rule 4 forces this); update the pinned count in `TestPostgresForeignKeySpecsCoverDeclaredSchema`; remove the WP4.4 audit entry and repair policy for each constrained reference.
- **Later, optional:** `fleet_pools` uses `''` for "no domain" so that no constraint can apply (`ps/sqlite_schema.go:2270-2285`). Converting to NULL plus a constraint is a separate card once the rest has landed.

## WP4.6 One delete policy · M · PR 4E

- **Cascade** the non-cascading keys of pure children of `tests` whose manual delete is a plain delete by run: `test_history`, `test_notes`, `test_interval_summaries`, `test_telemetry_policy_segments`, `grafana_dashboard_snapshots`. Remove only those manual lines. Tombstones, cleanup enqueues, detaches and guards stay in `deleteTestGraphTx` and `deleteProjectGraphTx`.
- **Extend deletion coverage** to three more roots: scripts (`ps/script_content_revision.go:354-445`), scenarios (`ps/sqlite_scenarios.go:514-571`), domains (`ps/sqlite_projects.go:183-236`), each with a manual list and the source check used today (`assertFunctionMutatesDeclaredTables`, `:149`).
- **Fix what that exposes:**
  - Scenario delete does not remove `scenario_drafts` rows for the scenario.
  - Domain delete is two transactions: the handler deletes target rows first (`pkg/api/handlers_domains.go:219`). Move the deletes of `domain_execution_target_allowlist` and `domain_deployment_targets` into `DeleteDomain`.
- **PostgreSQL coverage test** (`:117`) gains the stale-declaration and source checks the SQLite one has.
- **Tests:** `TestDeleteDomainIsAtomic`; `TestScenarioDeleteRemovesDrafts`; the extended coverage tests.

## WP4.7 External resources on delete · S–M · PR 4E

- **Import assets.** Suspected leak: project delete removes `import_assets` rows (`ps/sqlite_projects.go:1690`) but nothing deletes the stored objects. Step 1 is a test that proves or refutes it. If proven, record the object keys in the same transaction and delete them after commit through an outbox, following the archive cleanup pattern (`ps/sqlite_tests.go:1784-1797`).
- **External secrets.** Azure Key Vault and AWS Secrets Manager providers have no delete (`pkg/secretstore`), so values outlive their project. Default per decision D3: leave them, and write an audit event naming what was left.

## WP4.8 Status registry · M · PR 4F

- **Problem:** "terminal" is three values at six SQL sites and five at `ps/threshold_incidents.go:137,165,238`; "active" has four variants; SQL compares case-sensitively while `pkg/runcontract/run.go:78-84` does not.
- **After:** `pkg/runcontract` exports the named sets, and a storage helper turns a set into placeholders and arguments. Every status list in SQL uses it. The executor first lists every literal set found and maps each to a named set; a site whose set differs on purpose gets its own named set with a comment.
- **Canonical form:** write paths upper-case and trim `tests.status`; no existing rows to convert. Then the wrapped scans at `ps/deployment_lease.go:493` and `ps/sqlite_idle_execution_lease.go:15` become plain comparisons that can use the status index.
- **Guard test** `TestStatusSetsComeFromTheRegistry`: fails on an `IN (...)` literal containing known status words in storage sources.

## WP4.9 Explicit all-projects reads · S · PR 4G

- **Problem:** in 20 list functions an empty project id means "all projects" ([reference.md](reference.md) §9.3), while `normalizeProjectID("")` elsewhere means the default project.
- **After:** a named sentinel for "all projects"; these functions reject an empty id. Boot loaders and schedulers pass the sentinel.
- **Test:** `TestListFunctionsRejectEmptyProjectID`.

## WP4.10 Checked saves where siblings have them · S · PR 4G

- `SaveReusableBlock` (`ps/sqlite_reusable_blocks.go:60`) and `SaveMonitoringCollector` (`ps/sqlite_monitoring_collectors.go:57`) overwrite with no version check. Add if-unchanged variants matching object repositories and correlation rulesets, and use them from the API handlers.

## WP4.11 Service-account grants as rows · M · PR 4H

- **Baseline:** new table `service_account_role_bindings`, mirroring `user_role_bindings` (`ps/sqlite_schema.go:1191`): service account (cascading key), role, scope type, scope id; index on scope type and id. Scope id is polymorphic and stays unconstrained. The five JSON grant columns (`:1167-1171`) are removed from `service_accounts`.
- **After:** writes and authorization reads use the rows. Project and domain delete remove bindings by scope instead of rewriting JSON in every service account (`ps/sqlite_projects.go:1640-1645`, `:1811-1846`). The API shape of a service account does not change.
- **Tests:** `TestServiceAccountGrantsRoundTripAsRows`; `TestProjectDeleteRemovesServiceAccountBindings`; existing authorization tests.

## WP4.12 Checks for facts stored twice · S · PR 4G

Add three report-only checks to the audit of WP4.4: `releases.project_id` equals its application's; `tests.timeslot_id` agrees with `capacity_reservations.bound_test_id`; `shared_data_pools.row_count` equals the row count. No schema change.

## WP4.13 Multi-statement writes without a transaction · S · PR 4G

Verify, then wrap where a partial write is observable: `DeleteAuditEventsBefore` (`ps/sqlite_auth.go:1684`), `SaveComparisonPolicy` (`ps/baseline_comparisons.go:81`), `SaveRunAnnotations` (`ps/run_annotations.go:59`), `ClaimConfluencePublication` (`ps/sqlite_confluence.go:117`), `CompareAndSwapSetting` (`ps/sqlite_settings.go:111`). Stop condition: if `CompareAndSwapSetting` is two independent statements, report before changing it.
