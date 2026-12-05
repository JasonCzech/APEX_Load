# Live data tables at runtime

A live table is either declared by a script (a `live_table` data source) or bound explicitly with `access_mode: "live"` on an execution plan entry or run (scenarios carry no data bindings). Existing `read_only` data-pool bindings keep their run snapshot behavior. By default, a live binding creates one shared runtime table per run and alias; all admitted groups and load generators use that table. Another run gets another table. Explicit [project scope](PROJECT_LIVE_TABLES.md) instead shares a durable project-owned instance across admitted runs. A value already copied into a VUser variable remains a snapshot until another table action reads it.

This guide describes the implemented runtime contract. The generated [DSL action reference](DSL_ACTION_REFERENCE.md) and [API endpoint catalog](api-endpoint-catalog.json) provide the complete authoring and HTTP field references. Shared columns (`vts_columns` in the existing wire contract) is an independent native positional data model. Native authoring does not depend on LoadRunner or an external VTS server. See [LoadRunner VTS migration and import boundary](#loadrunner-vts-migration-and-import-boundary) for supported behavior and blocked source calls.

## Declaring a live table in a script

A script declares a live table as a data source of type `live_table`. The declaration names the data the table steps and `{{data.<name>.<column>}}` references read, and how the table is provided:

```json
{
  "name": "work",
  "type": "live_table",
  "pool_id": "<seed data pool id>",
  "pool_name": "Work queue",
  "live_table": {
    "scope": "run",
    "selection": "lease",
    "profile": "native_queue",
    "end_mode": "discard"
  }
}
```

`scope: "run"` (the default) creates a table for each run, seeded from `pool_id` (`seed_policy: "current_at_start"`, the default) or empty with the source's `columns` (`seed_policy: "empty"`). `scope: "project"` links a [project live table](PROJECT_LIVE_TABLES.md) by `live_table.project_table_id`; only `selection`, `empty_policy`, `wait_ms` and `operation_timeout_ms` apply to it. The other `live_table` fields are the run binding's `live_options` described below, with the same defaults and limits. `original_seed` names a run, so a script cannot declare it; supply it with a run-level binding instead.

When a test is created, each declaration becomes a run binding and is removed from the compiled script. An execution plan entry or run binding with the same name (compared case-insensitively) overrides the declaration. A run has one table per data name, so scripts in the same run that declare one name must declare it identically, and no other script of the run may hold its own dataset of that name; creation refuses the run otherwise, naming both scripts. The run starter, not the script author, authorizes saving a run's changes to a data pool; saving a script that newly declares `write_back` or `save_as_new` also requires permission to manage data pools, and a script that arrives by import or sync never switches either on.

## Binding and starting data

A producer-first binding can be authored without a source pool:

```json
{
  "pool_id": "",
  "alias": "work",
  "access_mode": "live",
  "selection_strategy": "manual",
  "live_options": {
    "profile": "native_queue",
    "seed_policy": "empty",
    "columns": ["job_id", "payload"],
    "durability": "memory",
    "end_mode": "discard"
  }
}
```

`current_at_start` seeds from a permitted data pool at the launch boundary. `empty` requires declared columns. `original_seed`, with `seed_run_id`, requests the retained original seed of an accessible prior run; availability and encryption requirements are checked at start. Choose “Original seed from a prior run” in the live binding and enter its source run ID, retaining the same alias. The existing revision workflow applies to queued, never-started runs: it preserves their explicit binding choices, including current-at-start intent. There is no completed-run copy workflow. An explicitly authored original-seed binding preserves its source lineage. Final mutated rows are not silently used as a new seed.

When a live binding's alias equals a script data source's name (compared case-insensitively), the binding replaces that source for the run. Saves and launches refuse replacements where the script source is a `file` source or where a `file` parameter reads a column the bound table lacks. The run manifest records `replaces_script_source: true`.

`native_queue` uses server-assigned stable record identities, record versions, and optional leases. `vts_columns` uses one-based positions and independent column cells. An absent cell and a present empty string remain distinct. Leases and write-back are restricted to the native profile.

The default iteration strategy is `manual`, which acquires no automatic row. The other strategies run before target actions:

| Strategy | Behavior |
| --- | --- |
| `next` | Read the next row using the shared sequential cursor; rows can be reused. |
| `pop` | Remove the next row permanently from this run. A lost generator can leave its external processing outcome unknown. |
| `lease` | Acquire a native work item, renew its lease during execution, acknowledge a successful iteration, and release a failed iteration. |

Automatic row values use `{{data.work.job_id}}`. For a work queue (`native_queue`) the row's identity is also available as `{{data.work.record_id}}` and `{{data.work.record_version}}`, for a later `update` or `clear`; a table column with one of those names keeps its own value. Every iteration clears earlier values for live aliases before acquisition. An empty source defaults to an error. `empty_policy: "skip"` skips target actions for that iteration and releases any acquisitions already obtained from other bindings; polling is bounded. `empty_policy: "wait"` requires a positive `wait_ms` of at most 60 seconds and fails when that wait expires. The operation timeout must cover the wait.

## Explicit operations

A producer pushes string values:

```json
{
  "name": "Publish work",
  "type": "live_table",
  "params": {
    "alias": "work",
    "operation": "push",
    "values": {"job_id": "{{var.created_id}}", "payload": "ready"},
    "result_prefix": "published"
  }
}
```

A consumer can lease and later acknowledge explicitly:

```json
[
  {"name":"Acquire work","type":"live_table","params":{"alias":"work","operation":"lease","result_prefix":"claim","wait_ms":5000}},
  {"name":"Acknowledge work","type":"live_table","params":{"alias":"work","operation":"ack","lease_ref":"claim"}}
]
```

Place the required target processing between those actions. An explicit acknowledgment is an authored decision; automatic iteration acknowledgment instead follows the iteration success result, including failures encountered while `continue_on_error` is enabled. A lease does not make external side effects exactly once. Use a stable business idempotency key supported by the target system, or reconcile retries in the script. Expired leases may be redelivered, and repeated unsuccessful deliveries are bounded by the configured quarantine limit.

Explicit results appear under `{{var.claim.values.job_id}}`. Metadata includes `.status`, `.revision`, `.record_id`, `.record_version`, and `.count`. Bounded multi-row, column-cell, and column-name outputs use JSON strings in `.rows`, `.cells`, and `.columns`. Empty results and errors clear prior output fields; absent fields never retain an earlier row's value. `on_empty: "skip"` permits an empty action result and sets its status; downstream script logic must inspect that status. `on_condition: "skip"` similarly permits a failed comparison.

A native `update` requires `record_id`, a positive decimal-string `expected_version` (templates are allowed), and `values`. This prevents replacing a newer version unknowingly. A shared-column positional update uses `position` and optional expected cell values. A native `clear` takes the same `record_id` and `expected_version`; a shared-column `clear` uses `position` and optional expected cell values. `clear` blanks the selected cells (all cells when `columns` is omitted); it does not remove them. `increment` requires one selected integer column and rejects signed 64-bit overflow. `read_column` supports a one-based starting `position` and bounded `limit`. The operation catalog also includes `read`, `next`, `pop`, `renew`, `release`, `clear`, `rotate`, and `create_column`; profile restrictions remain enforced by the table service.

Lease tokens are private runtime capabilities. They are referenced through a static `lease_ref`, never placed in variables or result evidence. Explicit acquisitions are local to their VUser execution lane; a `control_parallel` branch must acknowledge or release its own acquisition. Remaining explicit leases are released when the branch, iteration, or VUser exits. Parallel branches use independent operation lanes so a waiting consumer does not block a producer. Branch lanes retain their increasing sequence across iterations, keeping the retry identity set bounded by the execution structure. Renewal uses an independent lane and coordinates with settlement for the same acquisition.

## Failure, bounds, and disclosure

The engine supplies operation identities from an admitted assignment incarnation, VUser identity, execution lane, and increasing sequence. A lost response is retried with the identical operation identity. Exact retry receipts are available only while the table is actively serving, including a recovered serving table, and within its retry window; closing a table ends that retry contract. An unresolved outcome blocks further target actions and table operations for that VUser; it never triggers a fresh consume under a new sequence. A lost lease also prevents later target actions and successful iteration acknowledgment. An already in-flight external operation may still have an uncertain outcome.

In the script editor, a `live_table` step is edited by operation: choose a plain verb (for example **Read a row by ID or position**, **Add a row**, **Lease a row**, **Acknowledge a lease**) and the form shows only the fields that operation takes, with the record ID or position choice, the lease and record outputs of earlier steps as suggestions, and the empty-table and failed-condition policies in words. Switching operation lists the fields it would remove before removing them. A field an operation does not take is listed with a Remove button, never dropped. The form comes from the controller's action catalog, whose operations are tested against the validator. `params.delta` accepts a JSON integer or a decimal string (`"9007199254740993"`), so values past 2^53 keep their precision.

Aliases and selected columns are static identifiers. Unknown parameters, irrelevant operation fields, invalid types, and unbounded values are rejected. Table identities, transport credentials, and lease tokens cannot be authored in the DSL. Managed secret references and resolved managed secret values cannot be stored or compared through live-table actions. Pool data can still contain sensitive test values and must be treated accordingly.

The run view uses scoped, value-free WebSocket notifications to refresh counts, with polling as a fallback. It shows sample time and distinguishes connecting, reconnecting, stale, recovering, empty, and closed states. Notifications received during a slow request coalesce into one later refresh. The view does not automatically retrieve row values. After a run ends, its report's **Execution** section keeps the live-table status, raw inspection, and any pending finalization controls available, even if the run has no results archive. Preview is an explicit, bounded, revision-specific request. Values are cleared when the revision changes, the run changes, connectivity is lost, or access fails. Export is also explicit. Saving final output requires data-pool management permission.

Run reports retain table identity, profile, record counts, revision, and finalization outcome without row values or lease capabilities. Table operation count, errors, unknown outcomes, and latency are separate from target request metrics. Controller timing includes waits and commits and excludes transport time. These operation statistics cover the current serving controller interval and reset after controller adoption. Separately, bounded retained controller-side evidence records waits and their actual elapsed component, empty outcomes, capacity rejections, unknown operation attempts, and recovery gaps. Up to 16 value-free event groups survive checkpoints; missing or truncated observations are explicit. Recovery gaps bound missing observations since the checkpoint, not exact outage duration. Transport failures that never reach the controller are not included in these controller-side counters; generator-loss evidence remains separate. Pop-attempt uncertainty does not establish that a record was removed or processed by the target. Exact lease redelivery counts are journaled with table state. RCA treats capacity rejection and unknown outcomes as harness concerns; expected waits and empty queues alone do not imply target failure.

## Recovery and finalization

Memory mode defaults to discarding runtime changes. Controller loss can lose its runtime data and fails continuity. Durable mode requires configured encrypted recovery storage and supported ownership fencing; start validation fails when those dependencies are unavailable. Durable operation timeouts must allow the recovery window (at least 65 seconds; the normalized default is 120 seconds). Controller continuation is supported only when every live binding is durable. The replacement restores tables before rotating generator ownership and reconnecting the channel; a retained receipt resolves the original operation without another consume. A memory-only or mixed memory/durable run must use fail-on-controller-loss.

`discard`, `save_as_new`, and native `write_back` are separate finalization policies. Save-as-new requires an output pool name. Saved outputs must fit the existing data-pool execution limits; oversized output remains available for export instead of creating an unusable pool. Write-back checks the admitted source identity and revision again; a changed, archived, or deleted source produces a conflict instead of overwriting it. A conflict can be recovered explicitly by saving the retained final output as a new pool. Persistence and pool changes remain permission checked and version guarded at the controller/storage boundary.

If a controller stops partway through durable finalization, recovery freezes the entire run's tables and closes any remaining active table within the adoption budget, with bounded retries if necessary. It preserves already committed output outcomes and does not automatically write back the remaining output. This data cleanup does not resume generators or replace the existing requirement to prove that generators have stopped. A persisted discard remains nonrecoverable even when the controller stopped before recording its separate finalization result.

## Replay and unmanaged execution

The script editor’s debugger and replay controls offer an explicit live-table sandbox seed editor. The classic replay, debugger, unified replay and browser replay APIs accept bounded `live_table_seeds`; `engine.ReplayScript` accepts the equivalent `LiveTableSeeds` for isolated in-memory tables. These contain only alias, profile, columns, and rows. Every replay constructs fresh table identities and has no source-pool finalization capability. Seeds are session-only: switching script/project clears them, and saving replay profiles does not persist row values. A script that declares live tables needs no hand-made seed: each declaration the request does not seed becomes an isolated table with the declared columns, the active rows of its seed data pool up to 256 rows (values only), or the columns of its project live table with no rows; a hand-made seed of the same name wins and takes the declaration's selection and empty policy where it leaves them unset. Multi-VUser debug runs do not support live tables; use a script shakeout run. Access uses current data-view and domain capability checks, and managed-secret values are rejected. This supports explicit `live_table` actions; an unseeded live action fails before execution. A replayed `live_table` event's `extractions` are the variables the step left under its `result_prefix` (status, revision, record ID and version, count and row values; never a lease token), scrubbed like any other extraction. The direct unmanaged engine/CLI execution path also rejects live-table actions without an admitted runtime. It never converts them to ordinary snapshot reads.

A script that declares live tables replays against isolated copies derived from its declarations (see the replay workflow); a project live table's rows and a run's tables are never read. Scenario-level automatic iteration selection is a managed-run contract. A standalone script replay does not infer it from `{{data.alias.column}}` references; callers must provide an appropriate isolated replay workflow rather than attach a running test's table.

## Admission and operating limits

Live tables use the `data.live_tables` domain capability and require an explicit `access_mode: "live"` binding or a script declaration. Scripts with declarations save and import while the capability is off; runs that need them are refused. Existing domains retain their normal shared-data behavior. Distributed participants must advertise `live_tables_v1`; startup fails before committing work when a selected generator lacks it. Configure the existing wrapping-key provider (`APEXLOAD_WRAPPING_MASTER_KEY`, or the configured Key Vault/KMS provider) for durable recovery or retained pool output. Memory/discard mode can use an ephemeral key; its original seed cannot be reopened after that key is released or the controller restarts.

The initial controller limits are deliberately small:

| Resource | Default or fixed bound |
| --- | --- |
| Seed | 512 KiB, including frozen binding metadata |
| Data per table | 8 MiB; default 10,000 records, configurable up to 100,000 within the byte limit |
| Columns / field | 128 columns; 16 KiB per value |
| Atomic request / result | 256 KiB each; a result is rejected before mutation if it cannot fit |
| Journal transition | 2 MiB before encryption; positional column changes use splice deltas |
| Retry results | 2 MiB and 10,000 receipts by default; protected results are never evicted to admit new work |
| Retry window | 10 minutes by default; at least the operation deadline, plus 15 seconds in durable mode |
| Identities / waiters | At most 16,384 client identities and 256 waiters, subject to byte reservations |
| Logical state reservation | Data limit plus 6 MiB of receipt/metadata allowance per table |
| Aggregate reservation | 32 MiB per run, 64 MiB per project, 128 MiB per controller |
| Recovery | 64 MiB of encrypted input per run, within the existing 15-second adoption claim budget |
| Raw inspection | One bounded copy/decryption and one preview/export response at a time per controller; excess raw-view requests retry |

These are admission bounds, not throughput or resident-memory guarantees. In particular, reserving a maximum-size result for each waiting mutation means the default 2 MiB receipt budget permits only about seven simultaneous maximum-size waiting outcomes. Small completed results consume their actual encoded size, but sustained operation rate multiplied by the retry window can still exhaust receipt capacity. Capacity exhaustion is a definite operation error; lower the request/result and retention requirements or split the workload before retrying a new run. The original proposal's 20,000 operations/s is not a supported performance claim.

Slow preview/export readers hold no run lock and cannot delay live operations or finalization. Concurrent raw-view requests receive a retryable response until the current response finishes.

Terminal snapshots and original seeds remain encrypted in run storage and follow run/project deletion. Successfully finalized runtime objects release their table/key memory after five minutes; pending automatic permission/audit recovery retains its bounded reservation while retries are outstanding. Failed or aborted runs do not automatically replace reusable pools: retained output can be explicitly saved as a new pool by an authorized operator. Writeback conflicts preserve the source and the final snapshot. A completed discard cannot later be represented as a successful save.

The controller retains recent terminal metadata for at most 128 runs. After eviction, archived reports retain operation counters; table metadata and finalization remain available from storage. A closed table with pending or conflicting finalization exposes the permission-checked save-as-new recovery action. An active table does not expose pending-output recovery.

A follower or expired owner cannot serve a current active view. The API reports a retryable unavailable state; deployments should route active-table inspection to the execution leader. The current implementation does not transparently forward raw rows through another controller. Operation telemetry describes the serving controller interval and resets after adoption; it is not a lifetime sum across leaders. Table operation timing includes controller queue/wait and commit time, and excludes generator/network transit.

## Verification and performance evidence

Tests exercise exact lost-reply replay, receipt retirement, committed visibility, native lease ownership and quarantine, ragged-column deltas, clock skew, bounded results and identities, generator-channel reconnects, stale-generation rejection, partial startup, fenced checkpoints, current output permissions, inactive-row preservation, and slow-browser shutdown isolation. PostgreSQL integration uses a disposable schema on a real PostgreSQL instance. The dashboard workflow exercises opt-in authoring and a real run's metadata, preview, export, and disconnected state in both supported auth profiles.

`go test ./pkg/livetable -run '^$' -bench BenchmarkJournalOperation -benchtime=100x -benchmem` is a small algorithm probe. On an Apple M4 with `GOMAXPROCS=2`, the initial 100-iteration sample measured approximately 13–19 μs for a native update and 9–30 μs for a shared-column rotation with 100 or 10,000 rows of 256-byte values; journal deltas were approximately 650–675 bytes. This benchmark advances a synthetic clock to keep only one receipt, and substitutes a byte-counting committer. It excludes database fsync, encryption, checkpointing, network transport, retained-receipt saturation, and interference with target traffic. It cannot establish production capacity or an HA recovery SLO. Exercise those deployment-specific limits before choosing a production live-table workload.

The [LoadRunner VTS migration and import boundary](#loadrunner-vts-migration-and-import-boundary) below defines the authoritative import boundary. VTS-dependent vendor scripts remain blocked until their connection, return-code, output, and control-flow semantics are proven; choosing `vts_columns` does not claim vendor API parity.

Native capacity probes on Apple M4 (`GOMAXPROCS=2`) with 10,000 rows and 3,000 retained receipts measured about 158 µs per native operation and 163 µs per shared-column operation. Snapshot encoding measured about 7.95 ms for 5.70 MB native state and 4.12 ms for 5.01 MB column state. A 256-active-lease renewal probe averaged 0.535 ms (maximum 0.778 ms). These are synthetic core/JSON probes, excluding encryption, storage fsync, transport and target-workload interference; they are not production throughput or recovery guarantees. Admission reserves both exact-retry outcomes and final settlement capacity for active leases. Per assignment, the transport admits up to 56 ordinary/waiting calls, four producer calls and four lease-control calls. The 4 MiB pending-request budget includes a protected 32 KiB share for renew/ack/release, each with an 8 KiB frame limit. A retry rejection cannot erase an original unknown outcome: the VUser remains blocked until an authoritative reply establishes the result.

A bounded PostgreSQL 16.15 acceptance fixture exercised independent controller stores and the real generator RPC/engine through both production adoption phases: committed-but-lost pop reply, table restoration, ownership and supervision-token rotation, exact receipt replay, resumed target action, and stale owner/channel rejection. Separate trials cover fail-policy partition handling, checkpoint compaction plus journal tail, and aggregate admission. On the local reference machine, nine near-full tables across five runs/three projects reserved 126 MiB and restored 73,381,842 data bytes plus 14,261,769 receipt bytes from 113,882,590 encrypted serialized bytes in 2.154 seconds. The longest sampled control-lock wait was 9.167 µs. These controlled fixtures qualify the bounded implementation; they do not certify arbitrary deployment/network/storage performance or a universal HA SLO.

## LoadRunner VTS migration and import boundary

Shared columns (`profile: "vts_columns"`) is a native positional data model for explicitly authored APEX Load scenarios, not an external Virtual Table Server (VTS) emulator:

- **Profile selection**: Use `vts_columns` when VUsers must address one-based row positions or shift independent columns (`read`, `read_column`, `push`, `pop`, `rotate`, `update`, `increment`, `clear`, `create_column`) while keeping absent cells distinct from empty strings. Use `native_queue` for record-ID/versioned work queues with lease, renew, acknowledge, release, and write-back semantics; do not substitute `native_queue` for positional column shifts.
- **Fail-closed source import gate**: Importers never auto-convert LoadRunner VTS client calls—including C `lrvtc_*` and deprecated multi-connection `vtc_*`, Java `Lrvtc.*`, C# `vts.*`/`vts_multi.*`, and DevWeb/JavaScript `lrvtc.*`/`vtc.*`—into `live_table` actions. Whenever an imported source archive references VTS APIs, `pkg/convert/enterprisearchive` attaches the durable, value-free `source_vts_requires_review` execution gate so the draft cannot replay or launch until an author replaces the vendor calls with script-declared live tables and `live_table` steps.
- **Semantic differences to review during migration**:
  - **Lifecycle and connections**: Tables are bound by the scenario or project at run admission rather than dialed over raw sockets from script code; `lrvtc_connect` and `lrvtc_disconnect` have no runtime equivalent and must never be translated into closing a shared table for other VUsers.
  - **Outputs and error handling**: Operations write typed fields under `{{var.<result_prefix>.*}}` (`.status`, `.values.<col>`, `.cells`, `.rows`, `.columns`, `.count`) and fail closed on transport/capacity errors unless `on_empty: "skip"` or `on_condition: "skip"` is authored; vendor integer status codes, out-parameters, and C memory-release calls (`vtc_free`) are not emulated.
  - **Arithmetic and unsupported vendor calls**: `increment` validates base-10 signed 64-bit integers and rejects overflow. Vendor-specific uniqueness checks (`send_if_unique`), unindexed value scans (`search_row`), bulk conditional rewrites (`update_all_message_ifequals`), column-wide cell clears (`clear_column`), per-column populated-depth queries (`column_size`), stacked/unique row-insert flags, and server index management are not supported and require explicit re-authoring.
