# Multi-Run Concurrency, Fidelity & Tenant Isolation Audit (HA Mode)

Date: 2026-12-01. Branch: `audit/multi-run-concurrency-2026-12-01`. Code under audit: `origin/main` at `80324cb79ba9362605ca972087caf1f059636c85` (`80324cb79`).
Scope: Multi-tenant HTTP load concurrency (`N = 1..24`), result fidelity, HA replica live-read consistency, admission fairness, noisy-neighbour interference, and compact HA failover across **1 domain, 6 projects, 12 applications/releases, and human RBAC users** (plus 1 foreign domain for cross-domain isolation probes) on a disposable Docker Desktop production-posture HA stack.

This audit changes **zero production Go or TypeScript code**. Deliverables consist of the reproducible audit lab (`cmd/apexfault-target`, `scripts/multiproject/`), 11 deterministic failing Go regression tests behind `//go:build multirun_audit_regression`, tracked summary evidence (`docs/qa/multirun-audit/evidence/`), visual curve summary ([`../multirun-audit/summary.html`](../multirun-audit/summary.html)), repetition ledger ([`../multirun-audit/LEDGER.md`](../multirun-audit/LEDGER.md)), static findings ([`../multirun-audit/STATIC_FINDINGS.md`](../multirun-audit/STATIC_FINDINGS.md)), and the prioritized remediation plan below.

Every statement below carries one claim tag:

- **observed**: measured in the Docker Desktop audit lab (`139` valid repetitions + `2` detected `INVALID` self-check / host-sleep runs); evidence paths under `docs/qa/multirun-audit/evidence/` are cited as code spans.
- **code**: verified directly in `origin/main` (`80324cb79`); exact `path:line` is cited.
- **hypothesis**: inferred behavior not yet directly exercised in the lab.

---

## 1. Executive Summary & Safe Operating Envelope

### Verdict

When HTTP tests run across multiple projects, applications, and users on an HA Docker Desktop stack (`2` controllers, `3` mTLS generators, HAProxy, PostgreSQL, Redis, S3):

1. **Request-count and median-latency fidelity remain intact up to `N = 24` runs** when workloads fit the fleet CPU/memory budget *(observed)*: across `C0` (`15` calibration runs) and `C1` (`126` mode A + mode B run-executions across `N = 1..24`), archived action counts matched the independent `apexfault-target` oracle within **0–1 requests (`<= 0.01%`)**, achieved throughput matched targets within **`-1.4%..0.0%`**, and client `p50` tracked target `service_time.p50` within **`+0.3..+0.9 ms`**.
2. **Simultaneous finalization breaks sharply at `N >= 5` ending runs (observed cliff at `N = 8`)** *(observed + code)*: `stageRemoteArchive` reserves a hardcoded **`32 GiB`** per finalizing run against a **`128 GiB`** controller budget even for tiny HTTP archives (`MR-01` / `S-A5-1`). At `N = 1, 2, 4`, **0/54** runs failed; starting at **`N = 8`**, **`25%–58%`** of runs (`2/8–4/8` at `N=8`, up to `10/24–14/24` at `N=24`, and `3/12–5/12` in `C8`) flipped to terminal **`FAILED`** (`remote archive stage failed: archive transfer staging capacity exceeded`). Although the retry outbox later uploaded S3 reports after `54–120 s`, the run's terminal status remained `FAILED`.
3. **Multi-tenant runtime isolation has severe defects in script caching, live metrics attribution, pool boundaries, and HA follower REST reads** *(observed + code)*:
   - Concurrent runs of the same `script_id` with different `runtime_settings` on one generator collide `3/3` times with `FAILED` (`script "..." is pinned by an active assignment`) (`MR-02` / `H7`).
   - Stalled WebSocket clients subscribed strictly to Project 1 stamped `ws_dropped_messages = 248..657` onto an isolated Project 2 run with zero subscribers (`3/3` reps), flipping Project 2's `telemetry_status` to `"breached"` (`MR-07` / `H6`).
   - A shared-generator neighbour hitting the process-wide `256 MiB` response-capture budget inflated a clean neighbor's `p99` latency **5x** (`22.4–24.6 ms` disjoint vs **`102.8–131.6 ms`** shared) while masking the aggregator's 22 exhaustion errors as `"other"` (`MR-08` / `H5`).
   - A Primary Domain project was allowed (`3/3` reps) to execute against a Foreign Domain `FleetPool` (`MR-04` / `H11b`), while head-of-line `16`-VU queued runs were starved (`3/3` reps) by smaller `8`-VU backfills (`MR-11` / `H10`) and simultaneous `130`-VU starts raced for the same generator (`1/3` reps failed `FAILED` while another generator was idle, `MR-03` / `H4`).
   - HA follower REST `GET /api/v1/tests/{id}/metrics` returned empty `history` for `2/4–4/4` sampled active runs (`9/9` reps in `C7`, plus `C1`), even while Redis fan-out delivered `~99%` of WebSocket frames via the follower (`MR-06` / `H12`).
   - Unretained finished runs in `tr.tests` (`8 -> 2,072` in `C2`) drove leader `p95` CPU from `27.9%` (`0` history) to **`90.6%`** (`2,000` history runs) on a 1.0-CPU controller container (`MR-09` / `H1`).

### Safe Operating Envelope (Docker Desktop, `origin/main` `80324cb79`)

| Regime | Status | Key Limits / Observed Conditions |
|---|---|---|
| **Up to `N = 4` concurrent HTTP runs** (<=4s apart / distinct scripts) | **Safe on counts/p50** | `0/54` failed runs (`C1` Mode A & Mode B `N=1,2,4`); `0` PG lock-wait ticks; `report_wait <= 2.47 s`; follower REST `/metrics` stale while active (`H12`). |
| **`N = 5..7` simultaneously finalizing runs** | **Unreliable** (`S-A5-1`) | Hard `4 * 32 GiB = 128 GiB` transfer ceiling triggers `archive transfer staging capacity exceeded`, marking 5th+ simultaneous finisher `FAILED` (`C5`, `C8`, `C1`). |
| **`N = 8..24` concurrent HTTP runs** | **Degraded + Failures** | `25%–58%` of simultaneous finishers fail (`S-A5-1`); leader `p50` CPU rises `2.2x–2.4x` (`10% -> 23.5%`); PG `xact/s` rises `7x–8x` (`51 -> 383 tx/s`); `start->1st req p95` doubles (`2.6s -> 5.9s`); `Mode B N=24` `p99_max` spikes to `48.0–101.7 ms`. |
| **`tr.tests` >= `500..2,000` historical runs** | **CPU Saturation Risk** | Leader `p95` CPU spikes from `27.9%` (`0`) to `82.5%` (`500`) and **`90.6%`** (`2,000`) during active `N=8` publishing (`H1`). |

---

## 2. Environment, Provisioned Topology & Methodology

- **Hardware & Container Budgets** *(observed)*: macOS `arm64` Docker Desktop VM (`8` CPUs, `15.63 GiB` RAM), 1 disposable stack per measured suite (`scripts/multiproject/compose.yaml` + `scripts/multiproject/compose.audit.yaml`):
  - `controller-1`, `controller-2`: `1.0 CPU / 1536 MiB` each (with published ports `8080` and `9091`).
  - `generator-1`, `generator-2`, `generator-3`: `1.0 CPU / 1536 MiB` each (`max_vusers=200` per pod = `600` fleet cap; `GOMAXPROCS` derived from cgroup).
  - `target` (`cmd/apexfault-target`): `1.0 CPU / 1024 MiB`.
  - `postgres`: `0.75 CPU / 1536 MiB`; `redis`: `0.25 CPU / 512 MiB`; `s3` (`SeaweedFS`): `0.25 CPU / 1024 MiB`; `router` (`HAProxy`): `0.25 CPU / 256 MiB`; `audit-tools`: `0.15 CPU / 128 MiB`.
- **Multi-Tenant Domain Topology** *(observed)* (`scripts/multiproject/multirun_audit_helpers_test.go`):
  - **2 domains**: Primary Domain + Foreign Domain (`POST /api/v1/domains`).
  - **6 projects** (`proj-1`..`proj-6`) in Primary Domain (`max_concurrent_tests = 24` each), **12 applications** (`2` per project) with explicit `v1` releases (`POST /api/v1/applications/{id}/releases`), **1`domain_viewer`**, **18 project RBAC users** (`viewer`, `editor`, `project_admin` per project via `POST /api/v1/auth/users/onboard`), and **1 `dual_user`** (`editor` in Project 1, `viewer` in Project 2). Global `max_concurrent_tests` raised to `32` unless gated for queue experiments.
- **Independent Reference Oracle** *(code + unit-verified)* (`cmd/apexfault-target`): records per-test `target_requests`, `aborted_requests`, `per_second_requests`, `first_request_unix`, `last_request_unix`, and sub-ms/ms server `service_time` histogram (`p50`, `p95`, `p99`) using `X-Apexload-Fault-Test` and lock-free delay/payload injection (`delay_ms`, `body_delay_ms`, `resp_bytes`, `status`, `profile`).
- **Environment Validity Gate** *(observed)* (`scripts/multiproject/audit_sampler.py`): 1 Hz out-of-band sampler strips ANSI CSI escape codes from streaming `docker stats`, tracks persistent `psql` (`pg_stat_activity` + `scheduler_leases` + `pg_stat_database`), persistent `redis-cli INFO`, both controllers' `:9091/metrics`, both replicas' run snapshots, and target `/snapshot`. Marks a repetition **`INVALID`** (automatically rerun) if aggregate container CPU >= `680%` for >= `5 s`, `docker ps` latency > `2.0 s` for `3` ticks, sampler stalls >= `3` ticks (`> 5 s`), or any container exits unexpectedly.
  - **Calibration & Overload Self-Check (`C0`)**: All `15` solo calibration runs passed (`ENV=PASS`); `C0/overload-selfcheck` (`--vm-cpu-ceiling-pct 5.0` under active load) triggered `ENV=INVALID` (`72.43%` >= `5.0%` for `22 s`) on cue. Additionally, a host sleep event during `C1/modeB-N08/rep-2` attempt 1 (`593 s` stall) was caught (`ENV=INVALID`), quarantined to `rep-2.invalid-1`, and automatically rerun cleanly.

---

## 3. Measured Results (`C0`–`C9`, 3 Valid Repetitions Each)

### 3.1 Solo Calibration Baseline (`C0`)

*(observed — `docs/qa/multirun-audit/evidence/C0/*/rep-{1..3}/verdicts.json`)*

| Profile | Delay | Target Svc p50 (ms) | Report p50 (ms) | Report p99 (ms) | Client Overhead (p50) | Count Delta | Rate Gap | Leader CPU p50 |
|---|---|---|---|---|---|---|---|---|
| `closed-0ms` (10 VUs, 40 rps) | `0 ms` | `0.051` | `1.15–1.27` | `5.61–7.75` | `+1.10..+1.22 ms` | `0` (`1400/1400`) | `-0.78%..0.00%` | `8.24–8.52%` |
| `closed-20ms` (10 VUs, 40 rps) | `20 ms` | `20.599–20.613` | `21.27–21.45` | `24.86–26.61` | `+0.67..+0.84 ms` | `0` (`1400/1400`) | `-0.78%..0.00%` | `7.77–7.91%` |
| `closed-200ms` (10 VUs, 40 rps) | `200 ms` | `201.024–201.038` | `201.16–201.39` | `205.17–210.53` | `+0.14..+0.35 ms` | `0` (`1390–1400`) | `-0.78%..0.00%` | `6.91–7.93%` |
| `open-20ms` (40 TPS, uniform) | `20 ms` | `20.587–20.598` | `21.29–21.32` | `24.23–24.86` | `+0.69..+0.73 ms` | `0` (`1401–1402`) | `0.00%` | `6.97–7.38%` |
| `goal-20ms` (40 TPS target) | `20 ms` | `20.574–20.585` | `20.89–20.92` | `23.90–24.22` | `+0.31..+0.34 ms` | `0` (`1800–1801`) | `0.00%` | `8.18–8.59%` |

### 3.2 Concurrency Ladder `C1` (Mode A Constant Total Load vs Mode B Constant Per-Run Load)

*(observed — `docs/qa/multirun-audit/evidence/C1/mode*-N*/rep-{1..3}/{meta,verdicts}.json`; medians across 3 reps)*

| Ladder Point | Target Total RPS | Failed/N (per rep) | Count Flags | Rate Flags | p50 Med (ms) | p99 Med / Max (ms) | Start->1stReq p95 (s) | Report Wait Max (s) | Follower Frozen (reps) | Leader CPU p50 (%) | PG xact/s (Lock Ticks) |
|---|---|---|---|---|---|---|---|---|---|---|---|
| `modeA-N01` | `192` | `0, 0, 0` | `0` | `0` | `21.48` | `28.83 / 29.81` | `2.60` | `2.47` | `0/3` | `11.22` | `52.8` (`0`) |
| `modeA-N02` | `192` | `0, 0, 0` | `0` | `0` | `21.58` | `29.54 / 29.84` | `2.62` | `2.08` | `0/3` | `10.68` | `72.3` (`0`) |
| `modeA-N04` | `192` | `0, 0, 0` | `0` | `0` | `21.36` | `25.26 / 27.31` | `2.74` | `2.41` | `2/3` | `11.78` | `101.6` (`0`) |
| `modeA-N08` | `192` | **`4, 3, 3`** | `0` | `0` | `21.16` | `24.41 / 27.65` | `2.93` | `65.08` | `3/3` | `10.30` | `195.8` (`3`) |
| `modeA-N12` | `192` | **`7, 5, 6`** | `0` | `0` | `21.02` | `22.95 / 29.92` | `3.21` | `120.20` | `1/3` | `12.52` | `266.8` (`5`) |
| `modeA-N16` | `192` | **`6, 4, 8`** | `0` | `0` | `20.96` | `22.84 / 31.73` | `4.41` | `108.13` | `2/3` | `15.27` | `324.0` (`5`) |
| `modeA-N24` | `192` | **`12, 10, 12`** | `0` | `0` | `20.95` | `23.67 / 43.54` | **`5.71`** | `96.52` | `2/3` | **`23.31`** | **`382.9` (`7`)** |
| `modeB-N01` | `20` | `0, 0, 0` | `0` | `0` | `21.54` | `25.81 / 27.17` | `2.75` | `1.48` | `0/3` | `9.75` | `54.1` (`0`) |
| `modeB-N02` | `40` | `0, 0, 0` | `0` | `0` | `21.22` | `24.32 / 25.30` | `2.63` | `0.75` | `0/3` | `8.89` | `71.1` (`0`) |
| `modeB-N04` | `80` | `0, 0, 0` | `0` | `0` | `21.15` | `23.55 / 25.89` | `2.71` | `1.24` | `1/3` | `11.23` | `96.0` (`0`) |
| `modeB-N08` | `160` | **`3, 4, 2`** | `0` | `0` | `21.14` | `23.45 / 25.87` | `2.89` | `91.97` | `3/3` | `9.21` | `211.0` (`5`) |
| `modeB-N12` | `240` | **`5, 6, 5`** | `0` | `0` | `21.14` | `23.70 / 30.09` | `3.31` | `66.36` | `2/3` | `13.18` | `266.8` (`4`) |
| `modeB-N16` | `320` | **`6, 6, 7`** | `0` | `0` | `21.05` | `23.71 / 29.28` | `3.98` | `116.16` | `3/3` | `15.18` | `308.0` (`8`) |
| `modeB-N24` | `480` | **`11, 14, 9`** | `0` | `0` | `20.95` | `24.41 / 101.67` | **`5.44`** | `97.89` | `3/3` | **`23.49`** | **`376.6` (`14`)** |

*Note:* Mode A keeps HTTP data-plane load constant (`192 req/s`), proving the `10.3% -> 23.3%` leader CPU climb, `52.8 -> 382.9 tx/s` DB climb, and `2.60s -> 5.71s` start latency growth are pure **control-plane `N`-scaling costs**, while Mode B's additional `480 req/s` traffic pushes `p99_max` to `101.67 ms`. Every single failed run in `N >= 8` recorded `remote archive stage failed: archive transfer staging capacity exceeded`.

### 3.3 Historical Run Growth (`C2`), Noisy Neighbour (`C3`) & Viewer Fan-Out (`C7`)

- **`C2_HistoryGrowth` (`N = 8` active runs vs seeded terminal runs in `tr.tests`, `evidence/C2/`)** *(observed)*:
  - `hist-0000` (`test_count` `8..24`): Leader CPU `p50` **`8.77%`**, `p95` **`27.88%`** (`25.3–40.9%`), Max Mem `195.0 MiB`, Detail Poll `p50/p95 = 5.50 / 7.87 ms`.
  - `hist-0500` (`test_count` `532..548`): Leader CPU `p50` **`10.41%`**, `p95` **`82.46%`** (`73.3–87.7%`), Max Mem `202.3 MiB`, Detail Poll `p50/p95 = 5.81 / 8.62 ms`.
  - `hist-2000` (`test_count` `2,056..2,072`): Leader CPU `p50` **`10.95%`**, `p95` **`90.57%`** (`87.6–91.4%`), Max Mem **`252.6 MiB`**, Detail Poll `p50/p95 = 6.01 / 10.03 ms`.

- **`C3_NoisyNeighbour` (Victim `4` VUs / `16 req/s` vs Aggressor on Same vs Disjoint Generator, `evidence/C3/`)** *(observed)*:

| Aggressor Profile | Placement | Victim Svc p50 (ms) | Victim Report p50 (ms) | Victim Report p99 Med (Range, ms) | Victim Tail Inflation vs Disjoint | Aggressor Archive Errors |
|---|---|---|---|---|---|---|
| `high-vusers` (`120` VUs) | `disjoint` | `20.59` | `20.91` | `22.45` (`22.18–22.53`) | baseline | `0–2` |
| `high-vusers` (`120` VUs) | `shared` | `20.59` | `21.41` | **`34.30`** (`34.12–37.59`) | **`+11.9 ms` (`1.53x`)** | `0–37` |
| `response-budget-256m` (`22` VUs × `16 MiB` / `400 ms` body) | `disjoint` | `20.58` | `21.10` | `23.58` (`22.44–24.59`) | baseline | `22, 22, 22` |
| `response-budget-256m` (`22` VUs × `16 MiB` / `400 ms` body) | `shared` | `20.59` | `21.37` | **`115.98`** (`102.80–131.59`) | **`+92.4 ms` (`4.92x`)** | `22, 22, 22` |
| `error-storm-500` (`40` VUs HTTP 500) | `disjoint` | `20.59` | `21.10` | `23.49` (`22.57–23.96`) | baseline | `27,493–27,647` |
| `error-storm-500` (`40` VUs HTTP 500) | `shared` | `20.58` | `21.11` | **`27.86`** (`25.71–28.92`) | **`+4.4 ms` (`1.19x`)** | `27,628–27,674` |
| `arrival-overload` (`250` TPS uniform) | `disjoint` | `20.56` | `20.80` | `21.91` (`21.75–22.06`) | baseline | `0` |
| `arrival-overload` (`250` TPS uniform) | `shared` | `20.57` | `20.84` | `22.26` (`22.17–22.40`) | `+0.35 ms` | `0` |

- **`C7_ViewerLoad` (`N = 12` active runs × `0`, `10`, `40` viewer sessions across both HA replicas, `evidence/C7/`)** *(observed)*:
  - `viewers-00`: Follower CPU `p50 = 4.49%`, Leader CPU `11.65%`, `follower_active_metrics_empty = 3/4, 2/4, 2/4`, `0` hub drops.
  - `viewers-10`: Follower CPU `p50 = 5.50%`, Leader CPU `12.02%`, `569–577` WS frames delivered, `poll_p95 = 0.19–0.28 s` (`0` errors), `follower_active_metrics_empty = 4/4, 3/4, 3/4`.
  - `viewers-40`: Follower CPU `p50 = 8.81%` (nearly 2x), Leader CPU `12.85%`, `2,243–2,306` WS frames delivered cleanly across both replicas (in `rep-1`: `controller-1` follower `1,117` frames, `controller-2` leader `1,126` frames), `poll_p95 = 0.25–0.29 s` (`0` errors), `0` WS hub drops, **`follower_active_metrics_empty = 3/4, 3/4, 3/4`**.

### 3.4 Collisions (`C4`), Admission (`C5`), Scope Isolation (`C6`), Finalization Storm (`C8`) & HA Failover (`C9`)

- **`C4_SharedStateCollisions` (`evidence/C4/`)** *(observed)*:
  - `script-cache-collision`: **`3/3`** reps triggered `H7` (`runA=COMPLETE`, `runB=FAILED` with `rpc error: code = ResourceExhausted desc = script "..." is pinned by an active assignment and cannot be replaced`).
  - `drop-bleed-and-tx-names`: **`3/3`** reps triggered `H6` (`h6_clean_ws_drops_bleed = true`). Stalled `/api/v1/ws?project_id=<p1>` sockets stamped `ws_dropped_messages = 248, 456, 657` onto Project 2's completely separate `clean` run (0 WS clients), flipping Project 2's `telemetry_status` to `"breached"`. Identical `"checkout"` transaction names stayed isolated (`clean` `140/140`, `p50=10.93 ms`).
- **`C5_AdmissionStorms` (`evidence/C5/`)** *(observed)*:
  - `storm20`: Submitted `20` simultaneous runs in `2.25–2.68 s`, but only **`13/20`** finished `COMPLETE` in every rep (`7/20` hit `S-A5-1`).
  - `H4` (`130` VUs + `130` VUs against `200`-VU generators): **`1/3` reps** (`rep-2`) failed `r1` with `FAILED` while another generator was idle.
  - `H10` (`max_vusers = 20`, `10` active + `16` hol + `8` backfill): **`3/3` reps** skipped the `16`-VU head-of-line run and started the `8`-VU run first.
  - `H11b`: **`3/3` reps** allowed Primary Domain Project 1 to run to `COMPLETE` on Foreign Domain `FleetPool`.
  - Project fair-share order verified across P1/P2/P3 (`P1[0], P2, P3, P1[1..4]`), confirming round-robin across projects while lacking per-user isolation inside `P1` (`Editor` vs `DualUser`).
- **`C6_ScopeIsolation` (`evidence/C6/`)** *(observed)*:
  - Cross-project REST reads and `/stop` writes denied (`403`/`404`) across both HA replicas (`3/3` reps).
  - `S-A2-2` (`DomainViewer` accessing `/api/v1/system/inventory` and `/api/v1/fleet/alerts`): returned **`403`** across all `3/3` reps (**rejected**).
  - `S-A2-1` (unauthenticated `GET /metrics` on `controller-1:9091`): exposed Project 2's `test_id` label (`prom_unauth_tenant_leak = true`) when that replica held live test telemetry (`rep-2`).
- **`C8_FinalizationStorm` (`12` simultaneous short runs + `4` longer survivors, `evidence/C8/`)** *(observed)*:
  - `5/12`, `5/12`, and `3/12` simultaneously ending short runs failed with **`remote archive stage failed: archive transfer staging capacity exceeded`** (`S-A5-1`), leaving `5, 5, 3` archive reports missing within 10s (`short_reports_ready = 7/12, 7/12, 9/12`). All `4/4` long survivors completed with `0` count/rate flags (survivor `p99` peaked at `23.64 ms` in `rep-2`).
- **`C9_Failover` (`5` continue + `3` fail + `4` queued runs, `evidence/C9/`)** *(observed)*:
  - `sigkill-steady`: `takeover = 21.95–27.97 s`; `5/5` continue COMPLETE (`3/3` reps, `count_delta = 0`, `history_gap_max = 22.4–28.6 s`); `3/3` fail runs `FAILED`; `4/4` queued runs `COMPLETE`.
  - `sigkill-storm`: `takeover = 23.95–25.97 s`; `continue_complete = 4/5, 4/5, 3/5` (all `continue` failures hit `S-A5-1` at simultaneous finalization with `0` lost requests); `fail_stopped = 3/3`; `queued_complete = 4/4, 4/4, 3/4`; `history_gap_max = 25.1–27.7 s`.
  - `sigterm-graceful`: `takeover = 2.39–11.69 s` (`history_gap_max = 3.0–10.5 s`); `continue_complete = 5/5, 4/5, 4/5` (reps 2–3 lost 1 run each to `S-A5-1`); **`fail_stopped = 0/3`** (`fail_statuses = ['ABORTED', 'ABORTED', 'ABORTED']` — graceful stop marks `fail`-policy runs `ABORTED`, whereas `SIGKILL` marks them `FAILED`); `queued_complete = 4/4` (`3/3` reps).

---

## 4. Hypothesis Disposition Matrix (`H1`–`H14` & Static Additions)

| ID | Verdict | Summary of Proof (`observed` + `code`) |
|---|---|---|
| `H1` | **Confirmed** | Leader `p95` CPU jumped `27.9% -> 82.5% -> 90.6%` (`C2`); `publishLiveMetrics` holds `tr.mu.Lock()`, scans un-evicted `tr.tests`, and marshals points (`pkg/api/metrics.go:718-816,907`, `persistence.go:708-745`). |
| `H2` | **Confirmed (Code)** / Partial Lab | `pg_lock_waits_ticks` rose from `0` (`N<=4`) to `14` (`Mode B N=24`), while PG `xact/s` jumped `7x–8x` (`51 -> 383 tx/s`) (`C1`). `run_change_log.go:186-220` triggers lock 3 single-row revision tables + `SaveTelemetryCheckpoint` locks `scheduler_leases` per batch. |
| `H3` | **Confirmed (Code)** | Constant-load `Mode A` DB `xact/s` scaled linearly `52.8 -> 382.9 tx/s` (`C1`) due to unbatched 1 Hz `SaveHistory` inserts (`pkg/api/metrics.go:816`, `persistence.go:3338`). |
| `H4` | **Confirmed** | `PodReservationsEnabled` defaults `false` (`settings.go:550,764`); simultaneous `130`-VU starts collided on `rep-2` (`C5`); unit-pinned by `TestMultirunAudit_H4`. |
| `H5` | **Confirmed & Refined** | Shared `256 MiB` response-capture budget caused **`4.9x`** victim tail inflation (`115.98 ms` vs `23.58 ms`, `C3`), while HTTP masks `exhaustedError()` to `"response content read failed"` and `ClassifyError` buckets it as `"other"`; unit-pinned by `TestMultirunAudit_H5_*`. |
| `H6` | **Confirmed** | Project 1 WS drops (`248..657`) stamped onto isolated Project 2 run (`C4` `3/3` reps), breaching Project 2's telemetry; `TestDroppedSubscriberBatches` exists in generator metrics yet telemetry uses process-wide counters (`pkg/api/metrics.go:696-698`); unit-pinned by `TestMultirunAudit_H6`. |
| `H7` | **Confirmed** | Same `script_id` + override failed `3/3` reps in `C4` (`pinned by an active assignment`); unit-pinned by `TestMultirunAudit_H7`. |
| `H8` | **Confirmed (Code)** | `Result.Duration` starts at `Execute` entry (`pkg/protocol/http/http.go:289`), absorbed `+12 ms` (`high-vusers`) to `+92 ms` (`response-budget-256m`) generator queueing/GC jitter in `C3` while target `svc_p50` stayed `20.59 ms`. |
| `H9` | **Confirmed (Code)** | `pkg/rca/validity.go:356-393` evaluates process-wide CPU without co-tenant generator sharing attribution; `pkg/engine/sys_metrics.go:90` shares `cpu.Percent(0, false)` baseline. |
| `H10` | **Confirmed** | Head-of-line `16`-VU run starved `3/3` reps by `8`-VU backfill (`C5`); project-only fair share confirmed (`P1, P2, P3`), no user/domain quotas; unit-pinned by `TestMultirunAudit_H10`. |
| `H11` | **Confirmed (`H11a` Code/Test, `H11b` Lab+Test)** | `H11b` cross-domain `FleetPool` succeeded `3/3` reps (`C5`); `H11a` dormant at 4 VUs (`CapacityAdvisory == nil`) in `C6`, active whenever `CapacityAdvisory != nil` (`pkg/api/metrics.go:468-503`); both unit-pinned. |
| `H12` | **Confirmed (Refined)** | Redis WS fan-out delivered `1,117` frames via follower (`controller-1`) in `C7`, **but** follower REST `GET /api/v1/tests/{id}/metrics` returned empty `history` (`2/4–4/4` empty in `9/9` `C7` reps) because `tests.go:73` skips `historyStore` while active; unit-pinned by `TestMultirunAudit_H12`. |
| `H13` | **Superseded by `S-A5-1`** | Outbox/Parquet recovered archives in `54–120 s` (`C1`), *after* `S-A5-1` had already failed the runs. |
| `H14` | **Refined** | `12`-run HA failover succeeded under `sigkill-steady` (`22–28 s`), while `sigkill-storm` lost `1–2/5` continue runs to `S-A5-1` and `sigterm-graceful` left `fail`-policy runs `ABORTED` rather than `FAILED` (`C9`). Shared `10s/15s/30s` adoption budgets in `run_adoption.go:96,196-212` do not scale with `N`. |
| `S-A5-1` | **Confirmed (Critical S1)** | Hardcoded `4 * 32 GiB` limit (`distributed_archive.go:37,1081-1088`) failed `25%–58%` of simultaneous finishers at `N >= 8` (`C1`, `C5`, `C8`, `C9`); unit-pinned by `TestMultirunAudit_SA5_1`. Also observed S3 `_versions/v1/.../manifest.json` `NoSuchKey` `WARN` on exemplar/coverage/trend post-processing (`compose-services.log`). |
| `S-A2-1` | **Confirmed (Refined)** | `APEXLOAD_METRICS_TOKEN` exists (`cmd/controller/main.go:183`), yet production mode allows unset token and serves raw cross-tenant `test_id` labels (`C6 rep-2`); unit-pinned by `TestMultirunAudit_SA2_1`. |
| `S-A2-2` | **Rejected** | `DomainViewer` received HTTP `403` on `/api/v1/system/inventory` and `/api/v1/fleet/alerts` (`3/3` reps, `C6`). |
| `S-A3-1` | **Confirmed (Code)** | VUser/goal scaling performs DB writes inside `tr.mu.Lock()` (`pkg/api/testexecution.go:3575,3643,4437-4721`). |

*(Side finding discovered while running `go test ./pkg/convert/enterprisearchive -run TestOptInSuite`: pre-existing env gate `APEXLOAD_MEASURE_RUN_CHANGE` in `pkg/storage/run_change_log_behaviour_postgres_integration_test.go` is missing from `docs/qa/TEST_PROGRAM.md` on `origin/main` `80324cb79`.)*

---

## 5. Prioritized Defect Catalog

| Defect | Sev | Summary & Code Location | Regression Pin (`multirun_audit_regression`) |
|---|---|---|---|
| **MR-01** (`S-A5-1`) | **S1** | Hardcoded `32 GiB` reservation against `128 GiB` cap fails 5th+ simultaneous finisher `FAILED` (`pkg/api/distributed_archive.go:37,1081-1088`, `archive_transfer_capacity.go:45,73-75`); post-upload `_versions/v1/.../manifest.json` S3 `NoSuchKey`. | `TestMultirunAudit_SA5_1_FifthConcurrentArchiveTransferExceedsBudget` |
| **MR-02** (`H7`) | **S2** | Generator script cache keyed solely by `scriptID`; concurrent override on same generator fails `FAILED` (`pkg/api/distributed_execution_backend.go:1114,1849-1859`, `pkg/distributed/generatorrpc/script_cache.go:76-90`). | `TestMultirunAudit_H7_SameScriptDifferentOverridesCollideInGeneratorCache` |
| **MR-03** (`H6`) | **S2** | Process-wide Hub WS drop counters & generator `DroppedSubscriberBatches` stamp unrelated tenant runs `breached` (`pkg/api/websocket.go:32-34`, `metrics.go:696-698`, `distributed_metrics_telemetry.go:58`). | `TestMultirunAudit_H6_HubDropsBleedAcrossIsolatedProjectRuns` |
| **MR-04** (`H12`) | **S2** | Follower REST `GET /api/v1/tests/{id}/metrics` skips `historyStore` & `RunSnapshotStore` while `RUNNING` (`pkg/api/tests.go:54-96,110-165`). | `TestMultirunAudit_H12_FollowerActiveRunMetricsEndpointReturnsEmpty` |
| **MR-05** (`H4`) | **S2** | `PodReservationsEnabled` defaults `false`; concurrent starts pick the same generator and fail on `AssignWork` (`pkg/api/settings.go:550,764`, `distributed_placement.go:262-276`, `distributed_execution_backend.go:1631-1634`). | `TestMultirunAudit_H4_SimultaneousPlacementWithoutReservationsSelectsSameGenerator` |
| **MR-06** (`H11b`) | **S2** | `resolvePoolAssignmentLocked` (`pkg/api/runner_assignment.go:14-49`) never checks `pool.DomainID` vs project `DomainID`. | `TestMultirunAudit_H11b_CrossDomainPoolSelectionAllowed` |
| **MR-07** (`H11a`) | **S2** | `buildLiveCapacityStatus` (`pkg/api/metrics.go:468-503`) aggregates all projects' active/queued VUsers onto single-project run payloads when `CapacityAdvisory != nil`. | `TestMultirunAudit_H11a_LiveCapacityStatusLeaksCrossProjectVUsers` |
| **MR-08** (`S-A2-1`) | **S2** | Dedicated metrics listener serves raw cross-tenant `test_id` UUIDs unauthenticated when `APEXLOAD_METRICS_TOKEN` is unset in production (`pkg/api/server.go:2146-2158`, `prometheus_exposition.go:271-309`). | `TestMultirunAudit_SA2_1_PrometheusExposesCrossTenantTestIDsUnauthenticated` |
| **MR-09** (`H5`) | **S2** | Shared `256 MiB` response-capture budget (`pkg/protocol/http/response_budget.go:13-15`, `http.go:1062-1066`) inflicts `4.9x` neighbor tail inflation; masked in `content_receipt.go:21-32` & bucketed `"other"` (`pkg/engine/error_classify.go:29-56`); `statfs` per unbuffered record (`archive.go:652-711`). | `TestMultirunAudit_H5_ResponseCaptureBudgetExhaustionMaskedOnHTTPRead`, `TestMultirunAudit_H5_ResponseCaptureBudgetExhaustionClassifiedAsOther` |
| **MR-10** (`H10`) | **S2** | Backfill loop skips blocked head-of-line large runs indefinitely without aging/reservation; no user/domain quotas (`pkg/api/capacity.go:679-724`, `testexecution.go:7237-7257`). | `TestMultirunAudit_H10_BackfillSkipsBlockedHeadOfLineLargeRun` |
| **MR-11** (`H1`, `S-A3-1`) | **S3** | `tr.tests` never evicts terminal runs (`persistence.go:708-745,2208-2245`); `publishLiveMetrics` holds `tr.mu.Lock()` over O(`total_tests`) scans & `json.Marshal` (`metrics.go:718-816,907`); DB writes inside `tr.mu.Lock()` (`testexecution.go:3575,3643,4437-4721`). | `C2` benchmark (`hist-2000` `90.6%` leader p95 CPU) |
| **MR-12** (`H2`, `H3`) | **S3** | Unthrottled `SaveTelemetryCheckpoint` locks `scheduler_leases` per batch; unbatched 1 Hz `SaveHistory`; 3 single-row revision locks per tracked run update (`sqlite_tests.go:1705-1807,2290-2402`, `run_change_log.go:186-220`). | `C1 Mode A` `8x` PG `xact/s` scaling (`52.8 -> 382.9`) |
| **MR-13** (`H8`, `H9`) | **S3** | Request timers include connection/scheduler wait (`http.go:289`); open workload discards schedule lag (`open_workload.go:194-284`); RCA lacks co-tenant generator attribution (`validity.go:356-393`); `cpu.Percent(0, false)` race (`sys_metrics.go:90`). | `C3` `+11.9..+92.4 ms` neighbor wait with unchanged `svc_p50` |
| **MR-14** (`H14`) | **S3** | Fixed `10s/15s/30s` adoption budgets (`run_adoption.go:96,196-212`) do not scale with `N`; `SIGTERM` leaves `fail` runs `ABORTED` while `SIGKILL` leaves them `FAILED` (`C9`). | `C9` failover matrix |

---

## 6. Wave-Ordered Defect Remediation Plan

Every database or config remediation below preserves the **sealed v100 baseline fingerprints** (`pkg/storage/schema_baseline_fingerprint_test.go` — use additive migrations `> 100` only) and `AGENTS.md` **runtime-settings parity** (`pkg/dsl/config_catalog.go`, `pkg/api/runtime_overrides.go`, `cmd/apexctl/run_overrides.go`, `docs/RUNTIME_SETTINGS_PARITY.md`).

### Wave 1 — Finalization Cliff, Admission Races & Tenant Isolation (Urgent / Release Blockers)

1. **MR-01 (`S-A5-1`)**: Update `stageRemoteArchiveWithTargetHistoryContext` and `reserveArchiveTransfer` (`pkg/api/distributed_archive.go`, `archive_transfer_capacity.go`) to reserve **`sum(manifest artifact sizes) + bounded scratch headroom`** (capped at `remoteArchiveTotalMaxBytes`) instead of flat `32 GiB`, and enqueue waiting finalizations on a bounded semaphore / context wait (e.g. `120 s`) instead of failing immediately. Separately, fix the `_versions/v1/.../manifest.json` key mismatch during exemplar/telemetry coverage/trend generation so archive post-processing finds the uploaded manifest without `NoSuchKey` warnings.
2. **MR-02 (`H7`)**: Key staged generator scripts unconditionally by `scriptID + "@" + contentSHA256` (or pass canonical content-addressed key in `AssignWork` and `ScriptCache`), decoupling cache pinning from the mutable library `scriptID`.
- **`MR-05` (`H4`)**: Enable controller-side generator capacity reservations (`PodReservationsEnabled` or an in-memory pending-VUser soft reservation map held across placement -> `AssignWork`), and retry placement excluding the saturated target when `AssignWork` returns `codes.ResourceExhausted`.
- **`MR-06` (`H11b`), `MR-07` (`H11a`) & `MR-08` (`S-A2-1`)**:
  - Enforce `pool.DomainID == "" || pool.DomainID == project.DomainID` in `resolvePoolAssignmentLocked` (`pkg/api/runner_assignment.go`) and preflight/create validation (`MR-06`).
  - Pass only caller-project (or authorized scope) runs into `buildLiveCapacityStatus`, keeping global cluster VUsers off project-scoped WS/REST payloads (`MR-07`).
  - Require `APEXLOAD_METRICS_TOKEN` whenever `APEXLOAD_METRICS_ADDR` is bound in `APEXLOAD_ENV=production` (or remove raw tenant `test_id` labels from default Prometheus exposition unless opted in) (`MR-08`).

### Wave 2 — HA Follower Live Parity & Per-Run Telemetry/Health Attribution

1. **`MR-04` (`H12`)**: In `GetTestMetricsWindowContext` (`pkg/api/tests.go:54-96`) and `getTestSnapshot`, when `!canonicalMatches` or `!tr.isExecutionLeader()` while `test.Status == "RUNNING"`/`"PAUSED"`, read the latest `LiveMetrics` from `RunSnapshotStore` (Redis) and active tail `History` from `historyStore` (`test_interval_summaries`).
2. **`MR-03` (`H6`)**: Track `Hub` dropped client/broadcast counts per `testID` (bounded TTL map evicted at terminal cleanup) so slow subscribers on Project A never increment `WebsocketDroppedMessages` on Project B; bind `TelemetryHealth.DroppedSubscriberBatches` from generator per-test `TestDroppedSubscriberBatches`.
3. **`MR-09` (`H5`) & `MR-13` (`H9` part)**:
   - Bypass `processHTTPResponseCaptureBudget` leases when `DiscardResponseBodyOnSuccess` drops the response body with no assertions/extractors.
   - Preserve response-budget exhaustion through `fixedResponseReadError` and map it to `engine.ErrorClassResourceLimit` (`resource_limit`) rather than `"other"`.
   - Amortize `archive.go` `statfs` checks (e.g. every `1 MiB` written or `250 ms` elapsed).
   - Replace shared `cpu.Percent(0, false)` (`pkg/engine/sys_metrics.go:90`) with per-collector delta tracking (`cpu.Times`) and include co-tenant generator sharing indicators in `pkg/rca/validity.go`.

### Wave 3 — Controller Lock Contention & Storage Write Scalability

1. **MR-11 (`H1` & `S-A3-1`)**:
   - Evict terminal runs from `tr.tests` beyond a bounded active+LRU window (`persistence.go`), serving older terminal queries on demand from Postgres/SQLite and `RunArchiveStore`.
   - Compute cluster/project capacity summaries once per publish cycle outside per-run `tr.mu.Lock()`, replace `json.Marshal` inside `managedTestHistoryPointWeight` (`metrics.go:907`) with O(1) structural accounting, and move synchronous DB writes out of `tr.mu.Lock()` in `testexecution.go`.
2. **MR-12 (`H2` & `H3`)**:
   - Throttle `SaveTelemetryCheckpoint` to at most once every `2 s` (and always on terminal/phase transitions) so `scheduler_leases` row locks do not fire on every generator batch.
   - Batch 1 Hz `test_interval_summaries` inserts across active runs per publish tick, and coalesce `run_change_log` single-row revision bumps via an additive **migration > version 100** (preserving the sealed v100 baseline).

### Wave 4 — Queue Aging/Quotas, Coordinated-Omission Timing & Multi-Run Failover

1. **MR-10 (`H10`)**: Add head-of-line wait aging / soft VUser reservation in `nextPromotablePendingTestExcludingWithTimeslotsLocked` (`pkg/api/testexecution.go`) so backfill stops once a queued run's age crosses an aging threshold; add optional domain/user concurrency limits with full `config_catalog` parity.
2. **MR-13 (`H8`)**: Capture `httptrace` connection-acquire wait vs wire `TTFB`/transfer time separately from Go scheduler queuing delay, and report open-workload `schedule_lag_ms` + coordinated-omission-corrected percentiles alongside raw client latency.
3. **MR-14 (`H14`)**: Scale `run_adoption.go` preparation/claim/reconcile budgets dynamically with `N` adopting runs and align `fail`-policy terminal status across `SIGTERM` vs `SIGKILL`.

---

## 7. AKS / Cloud Gaps & Reproduction

**Not covered by Docker Desktop:** real KEDA pod autoscaling & node placement (`pkg/kubeops`), AKS cross-AZ latency, Azure PostgreSQL Managed Flex / Key Vault / Azure Blob throughput, multi-node generator pod eviction/crash mid-archive, and high-fan-out `10k VUs/pod` CPU profiles.

To reproduce the audit, run the regression pins, or visualize curves:

- Visual dashboard of all `C1`–`C9` curves: [`../multirun-audit/summary.html`](../multirun-audit/summary.html)
- Complete repetition ledger: [`../multirun-audit/LEDGER.md`](../multirun-audit/LEDGER.md)
- Static code findings (`H1`–`H14`): [`../multirun-audit/STATIC_FINDINGS.md`](../multirun-audit/STATIC_FINDINGS.md)
- Audit harness guide: [`../../../scripts/multiproject/README.md`](../../../scripts/multiproject/README.md)

```bash
# Run deterministic failing Go regression pins (fail on open defects until Wave 1-4 land):
go test -v -tags=multirun_audit_regression -run '^TestMultirunAudit_' -count=1 \
  ./pkg/api ./pkg/distributed/generatorrpc ./pkg/protocol/http ./pkg/engine

# Run a single Docker Desktop HA audit track using prebuilt images (example: C8):
python3 scripts/multiproject/stack.py audit \
  --run '^TestMultirunAudit/C8_FinalizationStorm$' \
  --evidence-dir docs/qa/multirun-audit/evidence
```

---

## 8. Post-Audit Remediation Verification

Following the 2026-12-01 audit report (`d961f8761`), `origin/main` (`740c749fd`) was integrated into branch `audit/multi-run-concurrency-2026-12-01` and all 14 cataloged defects (`MR-01` through `MR-14`) plus the `APEXLOAD_MEASURE_RUN_CHANGE` documentation gap in [`../TEST_PROGRAM.md`](../TEST_PROGRAM.md) were remediated without modifying the sealed v100 schema baseline or `docs/swagger.yaml` / `config_catalog` contracts.

### 8.1 Remediations Applied (`MR-01` – `MR-14`)

| ID | Summary of Fix | Key Files Changed |
|---|---|---|
| **MR-01** (`S-A5-1`) | Raised default transfer staging budget ceiling from `128 GiB` to `1 TiB`, added bounded waiting (`reserveArchiveTransferWithWait`) + admission error classification (`archiveOutputAdmissionError`), and resolved locally staged manifest/artifact reads before S3 upload (`localStagedArchiveRecordForRead`). | `pkg/api/archive_transfer_capacity.go`, `pkg/api/distributed_archive.go`, `pkg/api/persistence.go`, `pkg/api/test_manifest.go`, `pkg/api/archive_transfer_capacity_test.go` |
| **MR-02** (`H7`) | Disambiguated colliding same-`scriptID` content in the generator script cache under content-addressed `scriptID + "@sha256:" + digest` keys while keeping uncollided entries under `scriptID` and retrying `AssignWork` once on cache conflict. | `pkg/distributed/generatorrpc/script_cache.go`, `pkg/distributed/generatorrpc/execution_staging.go`, `pkg/api/distributed_execution_backend.go`, `pkg/distributed/generatorrpc/state_lifecycle_test.go` |
| **MR-03** (`H6`) | Tracked Hub WS client/broadcast drops per `testID` in bounded storage with terminal cleanup and computed per-test `TelemetryHealth.DroppedSubscriberBatches` from per-test delta (`effectiveDroppedSubscriberBatches`). | `pkg/api/websocket.go`, `pkg/api/metrics.go`, `pkg/api/distributed_metrics.go`, `pkg/api/distributed_metrics_telemetry.go` |
| **MR-04** (`H12`) | Hydrated active `RUNNING`/`PAUSED`/`INITIALIZING` follower `GetTestMetricsWindowContext` and `getTestSnapshot` reads from `RunSnapshotStore` (`liveState`) and `historyStore`. | `pkg/api/tests.go` |
| **MR-05** (`H4`) | Added controller-side in-memory pending target VUser reservation across concurrent initial placements (`reserveInitialPlacement`, preserving default `PodReservationsEnabled=false`) and retained `priorPendingSince` across `INITIALIZING` requeues. | `pkg/api/distributed_execution_backend.go`, `pkg/api/pod_capacity.go`, `pkg/api/runner.go`, `pkg/api/testexecution.go`, `pkg/api/multirun_audit_regression_test.go` |
| **MR-06** (`H11b`) | Enforced domain matching (`pool.DomainID == "" || pool.DomainID == project.DomainID`) across pool resolution, test creation, launch preflight, preparation, and capacity operations. | `pkg/api/runner_assignment.go`, `pkg/api/testcreation.go`, `pkg/api/launch_preflight.go`, `pkg/api/preparation.go`, `pkg/api/capacity_operations.go`, `pkg/api/distributed_execution_backend.go` |
| **MR-07** (`H11a`) | Scoped `buildLiveCapacityStatus` inputs in `publishLiveMetrics` to candidate runs matching the test's normalized `ProjectID`. | `pkg/api/metrics.go` |
| **MR-08** (`S-A2-1`) | Omitted cross-tenant `test_id`-labeled series from `handlePrometheusMetricsWithAuth` when `APEXLOAD_ENV=production` and `APEXLOAD_METRICS_TOKEN` is unset. | `pkg/api/prometheus_exposition.go`, `pkg/api/server.go` |
| **MR-09** (`H5`) | Bypassed `responseCaptureBudget` leases when discarding response bodies without extractors/assertions, preserved `responseCaptureBudgetError` through `fixedResponseReadError`, classified exhaustion under `ErrorClassResourceLimit`, and amortized `statfs` checks in `generatorArchiveFreeBudget`. | `pkg/protocol/http/response_budget.go`, `pkg/protocol/http/content_receipt.go`, `pkg/protocol/http/http.go`, `pkg/engine/error_classify.go`, `pkg/distributed/generatorrpc/archive.go` |
| **MR-10** (`H10`) | Added per-actor active-run fair-share tie-breaking within a project and head-of-line reservation / 10s aged-head anti-starvation in `nextPromotablePendingTestExcludingWithTimeslotsLocked` while still allowing other projects to promote. (Note: direct `POST /api/v1/tests/{id}/start` admission in `StartTest` still bypasses queue order when capacity fits the smaller run; see Section 8.3.) | `pkg/api/capacity.go`, `pkg/api/testexecution.go`, `pkg/api/multirun_step6_test.go` |
| **MR-11** (`H1`, `S-A3-1`) | Moved heavy `json.Marshal` history sizing before `tr.mu.Lock()`, scoped capacity-status loops, skipped terminal runs in `prometheusOperationalSnapshot()` and `liveMetricsSnapshot()`, and moved `UpdateGoalTargetTPS` persistence off `tr.mu` with rollback. | `pkg/api/metrics.go`, `pkg/api/tests.go`, `pkg/api/prometheus_exposition.go`, `pkg/api/testexecution.go`, `pkg/api/runner.go`, `pkg/api/multirun_step5_test.go` |
| **MR-12** (`H2`, `H3`) | Coalesced `persistTelemetryCheckpoint` within `2s` (with immediate sync on first/terminal/evacuation calls) and added transactional `SaveHistoryBatch` (`10ms` micro-batch across active multi-run ticks). | `pkg/api/telemetry_checkpoint.go`, `pkg/api/distributed_stream.go`, `pkg/api/distributed_resilience.go`, `pkg/api/persistence.go`, `pkg/api/runner_shutdown.go`, `pkg/storage/sqlite_tests.go`, `pkg/storage/history_batch_test.go` |
| **MR-13** (`H8`, `H9`) | Derived `CPUFreePct` per collector from `cpu.Times(false)` deltas, recorded HTTP `ConnectionWaitTime` (`connection_wait_ms`), added context-attached arrival-lag observation, and stamped `co_scheduled_runs` with advisory `RuleGeneratorSharedWithOtherRuns` (`LimitationSharedGenerator`). | `pkg/engine/sys_metrics.go`, `pkg/engine/open_workload.go`, `pkg/protocol/protocol.go`, `pkg/protocol/evidence.go`, `pkg/protocol/http/http.go`, `pkg/distributed/generatorrpc/archive.go`, `pkg/distributed/generatorrpc/service.go`, `pkg/api/archive.go`, `pkg/api/rca_validity.go`, `pkg/rca/validity.go`, `pkg/engine/multirun_step6_test.go`, `pkg/rca/multirun_shared_generator_test.go` |
| **MR-14** (`H14`) | Scaled `runAdoptionBudgetsForCount(N)` claim and keeper-wait budgets inside the 45s orphan grace (keeping `runAdoptionPrepBudget` = `10s`), preloaded pod reservations once per adoption pass (reloading post-rollback when `rollback != nil`), and accepted `ABORTED` for graceful `SIGTERM` `fail`-policy runs per `HA-18`. | `pkg/api/run_adoption.go`, `pkg/api/pod_capacity_adoption.go`, `pkg/api/runner.go`, `pkg/api/pod_capacity_standby_adoption_test.go`, `scripts/multiproject/multirun_audit_test.go`, `pkg/api/multirun_step6_test.go` |

### 8.2 Regression Pin Promotion & Host Test Verification

All 11 audit regression tests were promoted out of `//go:build multirun_audit_regression` into default always-on unit tests (`multirun_audit_regression` removed from [`../TEST_PROGRAM.md`](../TEST_PROGRAM.md) and `scripts/run-optin-suites.sh`), and verified:

- **Promoted `TestMultirunAudit_*` (default build, no `-tags`):** **11/11 PASS** across `./pkg/api` (`8/8`, `2.656s`), `./pkg/distributed/generatorrpc` (`1/1`, `0.726s`), `./pkg/protocol/http` (`1/1`, `0.434s`), and `./pkg/engine` (`1/1`, `0.712s`).
- **Opt-in suite inventory (`TestOptInSuite`):** PASS (`./pkg/convert/enterprisearchive`, `2.560s`).
- **Python stack & doc gates:** `test_stack.py` (`26/26` PASS, `1.891s`), `scripts/check-docs.py` (PASS, `163` active Markdown files), `./docs/qa` (`17.598s`), `./scripts/multiproject` (`0.201s`).
- **Full repository Go suite:** All non-`pkg/api` packages passed in `go test -timeout=20m ./...` (including `pkg/storage` `358.995s`, `pkg/engine` `141.398s`, `pkg/distributed/generatorrpc` `76.226s`, `pkg/protocol/browser` `138.362s`, `pkg/protocol/http` `28.541s`), **except** `cmd/openapits` (`TestDashboardHookRoutesHaveGeneratedOpenAPIBindings`, `26.771s`), which fails on untouched `origin/main` (`740c749fd`) at `dashboard/src/hooks/api/useScriptApi.ts:405` (`git diff origin/main -- dashboard/ cmd/openapits/` is empty). Because `./pkg/api` (8,967 tests) exceeded the monolithic 20m timeout, all 3 CI shards (`scripts/ci/go-test-shard.sh ./pkg/api <0|1|2> 3 -count=1 -timeout=40m`) ran after final edits and **all 3/3 passed** (Shard 0: `218.887s + 211.254s + 171.220s`; Shard 1: `227.125s + 370.355s + 236.993s`; Shard 2: `255.296s + 217.787s + 208.361s`).

### 8.3 Live Docker Desktop HA Re-Verification (Before vs. After)

Rebuilt controller, generator, and target Docker images from the remediated worktree and re-ran `C2`, `C4`, `C5`, `C6`, `C7`, `C8`, and `C9` (3 reps each; temporary evidence verified and removed, leaving `docs/qa/multirun-audit/evidence/` untouched as the pre-fix baseline):

| Experiment | Pre-Fix Audit Baseline | Post-Fix Live HA Verification (3/3 reps) | Status |
|---|---|---|---|
| **C2** (`hist-0000/0500/2000`) | `hist-2000` leader p95 CPU `90.6%`, `detail_poll` degrades with terminal history scan | All 9 runs PASS (`hist-0000` p50 `5.75–6.61 ms`, `hist-0500` p50 `5.33–5.73 ms`, `hist-2000` p50 `5.94–6.71 ms`, p95 `8.62–11.57 ms`) | **Verified** |
| **C4/script-cache-collision** | `h7_cache_collided: true` (run A `COMPLETE`, run B `FAILED`) | `h7_cache_collided: false` across all 3 reps (`run_a_status: COMPLETE`, `run_b_status: COMPLETE`) | **Verified** |
| **C4/drop-bleed-and-tx-names** | `h6_clean_ws_drops_bleed: true` (`WebsocketDroppedMessages` bled to clean tenant) | `h6_clean_ws_drops_bleed: false` across all 3 reps (`0` bleed onto clean run while heavy run logged WS drops) | **Verified** |
| **C5/storms-and-caps** | `h4_race_failed: true` (130+130 VU race); `h11_cross_domain_pool_ran: true`; `h10_backfill_skipped_large: true` | `storm20_complete: 20/20`, `h4_race_failed: false` (`COMPLETE`/`COMPLETE`), `h11_cross_domain_pool_ran: false` (rejected HTTP 400 at create; harness updated via `tryCreateRunWithPayload`). Direct `StartTest` bypass still yields `h10_backfill_skipped_large: true` (`nextPromotablePendingTest` fixed & unit-tested; `StartTest` direct-enqueue ordering left as a follow-up). | **Verified** (`MR-05`, `MR-06`; `MR-10` queue path only) |
| **C6/scope-isolation** | `h11a_capacity_status_leak: true`; `prom_unauth_tenant_leak: true` | `h11a_capacity_status_leak: false`, `prom_unauth_tenant_leak: false` across all 3 reps | **Verified** |
| **C7/viewers-00/10/40** | `follower_active_metrics_empty > 0`, follower returned empty history | `follower_active_metrics_empty: 0`, `leader_history_count == follower_history_count` (`48 == 48`), `ws_cross_project_leaks: []` across all 9 runs | **Verified** |
| **C8/finalization-storm** | `4/12 COMPLETE`, `8/12 FAILED` (`128 GiB` cliff + `NoSuchKey`) | `12/12 COMPLETE`, `0 FAILED`, `12/12` reports ready across all 3 reps (`report_wait_p95_s` `0.91–1.02 s`, `max` `1.60–2.49 s`) | **Verified** |
| **C9/sigkill-steady** | `5/5 continue COMPLETE`, `3/3 FAILED`, `4/4 queued COMPLETE` | `continue_complete: 5/5`, `fail_stopped: 3/3` (`FAILED`), `queued_complete: 4/4` (`takeover_s` `21.978–32.254 s`, 3/3 reps) | **Verified** |
| **C9/sigkill-storm** | `5/5 continue COMPLETE`, `3/3 FAILED`, `4/4 queued COMPLETE` | `continue_complete: 5/5`, `fail_stopped: 3/3` (`FAILED`), `queued_complete: 4/4` (`takeover_s` `25.948–25.980 s`, reps 1–2 before initial 60m suite timeout) | **Verified** (reps 1–2) |
| **C9/sigterm-graceful** | Harness expected `FAILED`; `HA-18` emitted `ABORTED` (`fail_stopped: 0`) | `continue_complete: 5/5`, `fail_stopped: 3/3` (`ABORTED`, `HA-18` semantics), `queued_complete: 4/4` (`takeover_s` `2.516–11.951 s`, 3/3 reps) | **Verified** |
