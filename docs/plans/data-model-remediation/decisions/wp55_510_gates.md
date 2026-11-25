# WP5.5 and WP5.10: what has been measured and what you must confirm

**WP5.5 (run summary read)** is gated twice:

1. Boot time or follower memory at 100k runs still misses decision D4 (boot under 30 s, follower under 1 GB) after WP5.2 and WP5.4.
2. You confirm the list of fields that run-list readers use.

**WP5.10** moves the telemetry checkpoint out of `tests` only if `tests` shows a HOT ratio below 0.9 or dead tuples above twice the live tuples.

**What has been measured**

| Measure | Where | Result |
|---|---|---|
| Baseline at 100k runs (L), PostgreSQL | `docs/plans/data-model-remediation/baseline.md`, commit e3531ef6e | follower boot 81.9 s (one iteration), 30.5 GB allocated during boot |
| Boot at M (10k runs) after WP5.2 | PR #420 | PostgreSQL 7.8 → 3.9 s; SQLite 4.7 → 4.1 s |
| Boot at L after WP5.2 | — | **not measured** |
| Store reopen at L after Phase 1 | PR #417 | 18.3 s → 0.14 s (store reopen, not boot) |
| Follower memory | — | **never measured.** The fixture reports only total allocation (`b.ReportAllocs`), not retained heap or RSS |
| HOT ratio on `tests` | run simulation (`TestPostgresRunSimulation`, `pkg/storage/scale_fixture_postgres_integration_test.go`) | 92–100% at every size; `n_dead_tup` ≤ 52 |

The HOT result does not meet the WP5.10 trigger. But that simulation used a synthetic 4 KB checkpoint and compressed 600 ticks into 30 s. The real checkpoint size was never measured.

**What would have to be measured**

- **Gate 1 is blocked.** WP5.3 and WP5.4 are not on main, and the gate needs them first. After they merge:
  - an L boot re-run on PostgreSQL;
  - a retained-heap measurement (`runtime.ReadMemStats` after GC) of a booted follower.
- **WP5.10:** a real checkpoint byte size, several generators writing per batch, and the 10-minute run.
- **Audit-index drop:** `pg_stat_user_indexes` from a real install over 30 days. No install exists yet, so that item cannot proceed.

**Fields that readers of `GET /tests` use (please confirm)**

- **Dashboard:**
  - `id`, `name`, `status`, `ref_key`, `project_id`, `application_id`, `release_id`, `scenario_id`;
  - `created_at`, `started_at`, `ended_at`, `pending_since`, `scheduled_start_at`;
  - `duration`, `total_vusers`, `queue_position`, `error`, `script_name`, `stopped_by_subject`, `baseline_pinned`, `baseline_pinned_at`;
  - plus four heavier fields:
    - slim `groups` (name, script_id, script_name, count);
    - `live_metrics` for active runs;
    - slim `archive` (whether present, transaction_count, ref_key);
    - `runtime_settings` (a browser-summary fallback, `DashboardPage:1071`).
  - Seven views already send `summary=true`.
  - The dashboard and results field lists were found partly by text search. Treat them as a draft.
- **MCP `apex_list_runs`:** id, name, status, created_at, started_at, ended_at, release_id. MCP `run_list` and `list_tests` pass the full JSON through to the agent.
- **apexctl:** never lists runs.
- **`pkg/api/handlers_scenarios.go:616`:** not a reader. It is a second endpoint (`GET /scenarios/{id}/results`) that returns the same shape.

**Implication.** A reduced shape must keep slim `groups`, `live_metrics` and `archive`.

- `groups_json` is a storage blob, so the storage read cannot skip it.
- `live_metrics` and `archive` are not columns.

The response is served from memory (`pkg/api/tests.go:805`). The saving therefore comes only if followers hold summaries.

**Questions for you**
1. Is the field list above complete? Can `runtime_settings` and the full-JSON MCP tools move to `GET /tests/{id}`?
2. Keep the D4 targets (30 s, 1 GB)?
3. Approve adding a retained-heap boot benchmark and a real-checkpoint-size probe (test-only)?

**Recommended default:** defer WP5.5 and WP5.10. Add the two measurements now. Re-measure at L after WP5.3 and WP5.4, and build WP5.5 only if D4 is missed. Close the audit-index item as "needs a real install".

**Alternatives:**
- Build WP5.5 now as a response-only `summary=true` shape (no storage change). This cuts payload size, not follower memory.
- Drop WP5.5 entirely if the L re-measure meets D4.
