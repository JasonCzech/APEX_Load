# Multi-Run HA Concurrency & Fidelity Audit — Repetition Ledger

- **Audited commit**: `80324cb79ba9362605ca972087caf1f059636c85` (`origin/main`)
- **Audit branch**: `audit/multi-run-concurrency-2026-12-01`
- **Reusable Docker images**:
  - `apexload-controller:mp-80324cb79`
  - `apexload-generator:mp-80324cb79`
  - `apexload-fault-target:mp-80324cb79`
- **Host / Docker Desktop hardware**: macOS arm64 host; Docker Desktop VM `8` CPUs / `15.63 GiB` RAM
- **Compose resource limits (`compose.audit.yaml`)**: `controller-1`/`2`: `1.0` CPU / `1536m`; `generator-1`/`2`/`3`: `1.0` CPU / `1536m` (`max_vusers=200` per generator = `600` fleet cap); `target`: `1.0` CPU / `1024m`; `postgres`: `0.75` CPU / `1536m`; `redis`: `0.25` CPU / `512m`; `s3`: `0.25` CPU / `1024m`; `router`: `0.25` CPU / `256m`; `audit-tools`: `0.15` CPU / `128m`.
- **Validity thresholds (`audit_sampler.py`)**: `ENV=INVALID` when aggregate Docker container CPU >= `680%` for >= `5s`, or `docker ps` API latency > `2.0s` for >= `3` consecutive ticks, or sampler stalls >= `3` ticks (`>5s`), or any container exits unexpectedly.
- **Note**: Only `meta.json` and `verdicts.json` are tracked under `evidence/<exp>/rep-N/`; `raw/` logs/timelines are git-ignored.

## C0 — Solo Calibration & Lab Overload Self-Check

Baseline solo client-vs-target overhead:
- `closed-0ms`: client `p50` `1.15–1.27 ms` (`p99` `5.61–7.75 ms`) vs target `service_time.p50` `0.051 ms`.
- `closed-20ms`: client `p50` `21.27–21.45 ms` (`+0.67–0.84 ms` over target `20.60–20.61 ms`), `p99` `24.86–26.61 ms`; spread across 3 reps: `0.18 ms` on `p50`, `1.74 ms` on `p99`.
- `closed-200ms`: client `p50` `201.16–201.39 ms` (`+0.14–0.35 ms` over target `201.02–201.04 ms`), `p99` `205.17–210.53 ms`.
- `open-20ms`: client `p50` `21.29–21.32 ms`, `p99` `24.23–24.86 ms`, `0.00%` rate gap (`40.00 req/s`).
- `goal-20ms`: client `p50` `20.89–20.92 ms`, `p99` `23.90–24.22 ms`, `0.00%` rate gap (`40.00 req/s`).

| Experiment | Rep | Attempt | ENV | Max Total CPU | Leader CPU p50/p95 | Target Reqs | Archive Reqs | Count Delta | Interior RPS (Gap) | Svc p50 (ms) | Report p50 / p99 (ms) | Verdict |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `C0/closed-0ms` | 1 | 1 | `PASS` | 45.40% | 8.24% / — | 1400 | 1400 | 0 (0.00%) | 39.69 (-0.78%) | 0.051 | 1.22 / 7.55 | `PASS` |
| `C0/closed-0ms` | 2 | 1 | `PASS` | 31.10% | 8.50% / — | 1400 | 1400 | 0 (0.00%) | 40.00 (0.00%) | 0.051 | 1.15 / 7.75 | `PASS` |
| `C0/closed-0ms` | 3 | 1 | `PASS` | 41.59% | 8.52% / — | 1400 | 1400 | 0 (0.00%) | 40.00 (0.00%) | 0.051 | 1.27 / 5.61 | `PASS` |
| `C0/closed-20ms` | 1 | 1 | `PASS` | 32.27% | 7.91% / 11.03% | 1400 | 1400 | 0 (0.00%) | 40.00 (0.00%) | 20.599 | 21.27 / 24.86 | `PASS` |
| `C0/closed-20ms` | 2 | 1 | `PASS` | 30.11% | 7.86% / — | 1400 | 1400 | 0 (0.00%) | 40.00 (0.00%) | 20.613 | 21.45 / 26.61 | `PASS` |
| `C0/closed-20ms` | 3 | 1 | `PASS` | 32.27% | 7.77% / — | 1400 | 1400 | 0 (0.00%) | 39.69 (-0.78%) | 20.607 | 21.31 / 25.27 | `PASS` |
| `C0/closed-200ms` | 1 | 1 | `PASS` | 27.80% | 6.91% / — | 1400 | 1400 | 0 (0.00%) | 40.00 (0.00%) | 201.029 | 201.29 / 205.17 | `PASS` |
| `C0/closed-200ms` | 2 | 1 | `PASS` | 36.17% | 7.93% / — | 1390 | 1390 | 0 (0.00%) | 39.69 (-0.78%) | 201.038 | 201.39 / 210.53 | `PASS` |
| `C0/closed-200ms` | 3 | 1 | `PASS` | 30.35% | 6.95% / — | 1400 | 1400 | 0 (0.00%) | 40.00 (0.00%) | 201.024 | 201.16 / 205.86 | `PASS` |
| `C0/open-20ms` | 1 | 1 | `PASS` | 34.60% | 7.08% / — | 1401 | 1401 | 0 (0.00%) | 40.00 (0.00%) | 20.587 | 21.32 / 24.36 | `PASS` |
| `C0/open-20ms` | 2 | 1 | `PASS` | 38.18% | 6.97% / — | 1401 | 1401 | 0 (0.00%) | 40.00 (0.00%) | 20.598 | 21.29 / 24.23 | `PASS` |
| `C0/open-20ms` | 3 | 1 | `PASS` | 97.62% | 7.38% / — | 1402 | 1402 | 0 (0.00%) | 40.00 (0.00%) | 20.589 | 21.29 / 24.86 | `PASS` |
| `C0/goal-20ms` | 1 | 1 | `PASS` | 68.73% | 8.18% / — | 1800 | 1800 | 0 (0.00%) | 40.00 (0.00%) | 20.574 | 20.92 / 23.90 | `PASS` |
| `C0/goal-20ms` | 2 | 1 | `PASS` | 93.81% | 8.53% / — | 1801 | 1801 | 0 (0.00%) | 40.00 (0.00%) | 20.581 | 20.89 / 24.12 | `PASS` |
| `C0/goal-20ms` | 3 | 1 | `PASS` | 68.61% | 8.59% / — | 1800 | 1800 | 0 (0.00%) | 40.00 (0.00%) | 20.585 | 20.92 / 24.22 | `PASS` |
| `C0/overload-selfcheck` | 1 | 1 | `INVALID` (expected) | 72.43% | — | — | — | — | — | — | — | `PASS` (`Docker VM aggregate CPU >= 5.0% for 22s`) |

## C1–C9 Measured Experiments

*(Appended incrementally after each experiment completes.)*

### C1 Ladder Mode A (Constant `192 req/s` total split across `N` concurrent runs)

| Experiment | Rep | Attempt | ENV | Max CPU | Leader CPU p50/p95 | PG Lock Ticks | PG xact/s p50 | Failed/N | Count Flag / Total Delta | Report Wait Max | Follower Frozen | Start->1st Req p95 | p50 / p99 Med (ms) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `C1/modeA-N01` | 1 | 1 | `PASS` | 114.45% | 11.22% / 16.94% | 0 | 50.75 | 0/1 | 0 (0) | 2.28s | False | 2.61s | 21.44 / 28.83 |
| `C1/modeA-N01` | 2 | 1 | `PASS` | 107.05% | 11% / 16.03% | 0 | 52.84 | 0/1 | 0 (0) | 2.47s | False | 2.6s | 21.74 / 29.81 |
| `C1/modeA-N01` | 3 | 1 | `PASS` | 108.31% | 11.23% / 16.42% | 0 | 53.89 | 0/1 | 0 (0) | 2.03s | False | 2.58s | 21.48 / 28.78 |
| `C1/modeA-N02` | 1 | 1 | `PASS` | 126.83% | 11.16% / 18.62% | 0 | 69.93 | 0/2 | 0 (0) | 1.57s | False | 2.61s | 21.58 / 29.84 |
| `C1/modeA-N02` | 2 | 1 | `PASS` | 148.68% | 10.68% / 57.88% | 0 | 72.29 | 0/2 | 0 (0) | 2.08s | False | 2.62s | 21.62 / 27.09 |
| `C1/modeA-N02` | 3 | 1 | `PASS` | 112.06% | 10.58% / 34.78% | 0 | 72.78 | 0/2 | 0 (0) | 1.6s | False | 2.63s | 21.51 / 29.54 |
| `C1/modeA-N04` | 1 | 1 | `PASS` | 125.42% | 11.78% / 64.47% | 0 | 98.61 | 0/4 | 0 (0) | 1.46s | True | 2.74s | 21.47 / 25.26 |
| `C1/modeA-N04` | 2 | 1 | `PASS` | 163.05% | 11.13% / 68.3% | 0 | 101.59 | 0/4 | 0 (0) | 0.86s | True | 2.74s | 21.15 / 24.5 |
| `C1/modeA-N04` | 3 | 1 | `PASS` | 158.28% | 12.21% / 92.88% | 0 | 105 | 0/4 | 0 (0) | 2.41s | False | 2.85s | 21.36 / 25.36 |
| `C1/modeA-N08` | 1 | 1 | `PASS` | 188.81% | 9.27% / 93.38% | 0 | 195.78 | 4/8 | 0 (0) | 65.08s | True | 2.93s | 21.16 / 25.8 |
| `C1/modeA-N08` | 2 | 1 | `PASS` | 178.72% | 10.48% / 94.04% | 2 | 184.37 | 3/8 | 0 (0) | 56.55s | True | 2.95s | 21.13 / 24.41 |
| `C1/modeA-N08` | 3 | 1 | `PASS` | 169.51% | 10.3% / 95.74% | 1 | 201.99 | 3/8 | 0 (0) | 59.69s | True | 2.91s | 21.21 / 23.78 |
| `C1/modeA-N12` | 1 | 1 | `PASS` | 215.84% | 12.63% / 95.9% | 2 | 243 | 7/12 | 0 (0) | 58.78s | True | 3.21s | 21.02 / 22.86 |
| `C1/modeA-N12` | 2 | 1 | `PASS` | 212.14% | 12.52% / 94.42% | 1 | 266.8 | 5/12 | 0 (0) | 65.04s | False | 3.21s | 21.01 / 23.01 |
| `C1/modeA-N12` | 3 | 1 | `PASS` | 152.34% | 11.38% / 92.89% | 2 | 300.6 | 6/12 | 0 (-1) | 120.2s | False | 3.21s | 21.04 / 22.95 |
| `C1/modeA-N16` | 1 | 1 | `PASS` | 203.67% | 15.13% / 96.08% | 1 | 323.97 | 6/16 | 0 (0) | 105.72s | False | 4.59s | 21.02 / 22.84 |
| `C1/modeA-N16` | 2 | 1 | `PASS` | 193.66% | 15.46% / 95.91% | 1 | 320.36 | 4/16 | 0 (0) | 108.13s | True | 4.41s | 20.96 / 22.66 |
| `C1/modeA-N16` | 3 | 1 | `PASS` | 185.07% | 15.27% / 95.11% | 3 | 328.33 | 8/16 | 0 (0) | 92.24s | True | 3.98s | 20.96 / 23.03 |
| `C1/modeA-N24` | 1 | 1 | `PASS` | 220.66% | 21.5% / 96.33% | 3 | 382.91 | 12/24 | 0 (0) | 87.42s | False | 5.56s | 20.95 / 26.19 |
| `C1/modeA-N24` | 2 | 1 | `PASS` | 218.94% | 23.31% / 95.84% | 2 | 414.24 | 10/24 | 0 (0) | 96.52s | True | 5.74s | 20.92 / 23.67 |
| `C1/modeA-N24` | 3 | 1 | `PASS` | 206.06% | 24.97% / 95.35% | 2 | 382.62 | 12/24 | 0 (0) | 73.18s | True | 5.71s | 20.98 / 22.99 |

### C1 Ladder Mode B (Constant `20 req/s` per run scaled across `N` concurrent runs)

| Experiment | Rep | Attempt | ENV | Max CPU | Leader CPU p50/p95 | PG Lock Ticks | PG xact/s p50 | Failed/N | Count Flag / Total Delta | Report Wait Max | Follower Frozen | Start->1st Req p95 | p50 / p99 Med (p99 Max ms) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `C1/modeB-N01` | 1 | 1 | `PASS` | 77.71% | 11.76% / 15.73% | 0 | 50.8 | 0/1 | 0 (0) | 1.48s | False | 2.75s | 21.77 / 27.17 (27.17) |
| `C1/modeB-N01` | 2 | 1 | `PASS` | 39.85% | 9.75% / 13.33% | 0 | 54.11 | 0/1 | 0 (0) | 0.18s | False | 2.84s | 21.54 / 25.81 (25.81) |
| `C1/modeB-N01` | 3 | 1 | `PASS` | 39.9% | 8.06% / 11.85% | 0 | 54.78 | 0/1 | 0 (0) | 0.17s | False | 2.58s | 21.45 / 25.36 (25.36) |
| `C1/modeB-N02` | 1 | 1 | `PASS` | 71.96% | 8.76% / 13.42% | 0 | 70.86 | 0/2 | 0 (0) | 0.72s | False | 2.61s | 21.34 / 25.3 (25.3) |
| `C1/modeB-N02` | 2 | 1 | `PASS` | 98.71% | 8.89% / 13.84% | 0 | 71.78 | 0/2 | 0 (0) | 0.3s | False | 2.64s | 21.22 / 23.74 (23.74) |
| `C1/modeB-N02` | 3 | 1 | `PASS` | 74.95% | 9.14% / 13.74% | 0 | 71.07 | 0/2 | 0 (0) | 0.75s | False | 2.63s | 21.18 / 24.32 (24.32) |
| `C1/modeB-N04` | 1 | 1 | `PASS` | 108.78% | 11.2% / 17.6% | 0 | 95.19 | 0/4 | 0 (0) | 0.75s | False | 2.7s | 21.23 / 24.75 (25.89) |
| `C1/modeB-N04` | 2 | 1 | `PASS` | 108.63% | 11.23% / 30.19% | 0 | 99.4 | 0/4 | 0 (0) | 1.24s | True | 2.71s | 21.15 / 23.55 (24.15) |
| `C1/modeB-N04` | 3 | 1 | `PASS` | 125.46% | 11.37% / 63.32% | 0 | 96 | 0/4 | 0 (0) | 1.12s | False | 2.85s | 21.08 / 23.52 (23.87) |
| `C1/modeB-N08` | 1 | 1 | `PASS` | 141.36% | 9% / 35.77% | 2 | 211 | 3/8 | 0 (0) | 91.97s | True | 2.89s | 21.14 / 24.13 (24.82) |
| `C1/modeB-N08` | 2 | 2 | `PASS` | 136.16% | 9.21% / 28.6% | 2 | 225 | 4/8 | 0 (0) | 88.43s | True | 2.91s | 21.04 / 23.13 (23.94) |
| `C1/modeB-N08` | 2 | 1 | `INVALID` | 1787.01% | 8.34% / 36.41% | 1 | 173 | 4/8 | 0 (0) | 100.95s | True | 2.92s | 21.11 / 23.21 (24.95) |
| `C1/modeB-N08` | 2 | 1 | `INVALID` | 1787.01% | 8.34% / 36.41% | 1 | 173 | 4/8 | 0 (0) | 100.95s | True | 2.92s | 21.11 / 23.21 (24.95) |
| `C1/modeB-N08` | 3 | 1 | `PASS` | 137.08% | 9.92% / 81.73% | 1 | 210.63 | 2/8 | 0 (0) | 59.15s | True | 2.89s | 21.15 / 23.45 (25.87) |
| `C1/modeB-N12` | 1 | 1 | `PASS` | 199.1% | 12.82% / 88.87% | 1 | 273 | 5/12 | 0 (0) | 66.36s | False | 3.31s | 21.07 / 23.12 (30.09) |
| `C1/modeB-N12` | 2 | 1 | `PASS` | 217.24% | 13.57% / 91% | 2 | 266.8 | 6/12 | 0 (0) | 53.97s | True | 3.36s | 21.16 / 24.64 (25.96) |
| `C1/modeB-N12` | 3 | 1 | `PASS` | 212.13% | 13.18% / 91.29% | 1 | 266.73 | 5/12 | 0 (0) | 58.04s | True | 3.26s | 21.14 / 23.7 (24.97) |
| `C1/modeB-N16` | 1 | 1 | `PASS` | 230.93% | 15.18% / 92.12% | 2 | 308 | 6/16 | 0 (0) | 58.06s | True | 3.98s | 21.05 / 24.19 (26.26) |
| `C1/modeB-N16` | 2 | 1 | `PASS` | 274.38% | 29.79% / 100.88% | 5 | 245 | 6/16 | 0 (0) | 116.16s | True | 4.63s | 21.07 / 23.71 (29.28) |
| `C1/modeB-N16` | 3 | 1 | `PASS` | 209.29% | 14.63% / 91.94% | 1 | 322.36 | 7/16 | 0 (0) | 97.09s | True | 3.96s | 21.04 / 23.26 (26.93) |
| `C1/modeB-N24` | 1 | 1 | `PASS` | 260.6% | 22.28% / 92.89% | 5 | 380.38 | 11/24 | 0 (0) | 97.89s | True | 5.94s | 21.01 / 24.21 (47.97) |
| `C1/modeB-N24` | 2 | 1 | `PASS` | 272.89% | 23.49% / 92.93% | 4 | 376.62 | 14/24 | 0 (0) | 80.91s | True | 5.4s | 20.92 / 27.11 (61.04) |
| `C1/modeB-N24` | 3 | 1 | `PASS` | 178.79% | 25.7% / 94.13% | 5 | 343.66 | 9/24 | 0 (-1) | 73.52s | True | 5.44s | 20.95 / 24.41 (101.67) |

### C2 History Growth (`N = 8` active runs with `0`, `500`, `2,000` seeded terminal runs in `tr.tests`)

| Experiment | Rep | Attempt | ENV | Max CPU | Leader CPU p50/p95 | Leader Mem Max | Detail Poll p50/p95 | `prom_test_count_max` | Failed/8 |
|---|---|---|---|---|---|---|---|---|---|
| `C2/hist-0000` | 1 | 1 | `PASS` | 177.08% | 8.75% / 25.33% | 147.9 MiB | 4.81 / 6.55 ms | 8 | 3/8 |
| `C2/hist-0000` | 2 | 1 | `PASS` | 137.03% | 8.77% / 27.88% | 168.7 MiB | 5.76 / 7.87 ms | 16 | 4/8 |
| `C2/hist-0000` | 3 | 1 | `PASS` | 154.83% | 9.2% / 40.86% | 195 MiB | 5.5 / 7.91 ms | 24 | 4/8 |
| `C2/hist-0500` | 1 | 1 | `PASS` | 189.76% | 10.02% / 73.28% | 159 MiB | 6.23 / 8.62 ms | 532 | 3/8 |
| `C2/hist-0500` | 2 | 1 | `PASS` | 170.26% | 10.55% / 82.46% | 198.2 MiB | 5.81 / 10.94 ms | 540 | 3/8 |
| `C2/hist-0500` | 3 | 1 | `PASS` | 158.84% | 10.41% / 87.66% | 202.3 MiB | 5.22 / 6.82 ms | 548 | 4/8 |
| `C2/hist-2000` | 1 | 1 | `PASS` | 181.43% | 10.82% / 87.55% | 185.9 MiB | 5.81 / 10.71 ms | 2056 | 3/8 |
| `C2/hist-2000` | 2 | 1 | `PASS` | 165.91% | 10.95% / 90.57% | 236.7 MiB | 6.01 / 10.03 ms | 2064 | 2/8 |
| `C2/hist-2000` | 3 | 1 | `PASS` | 147.56% | 11.49% / 91.38% | 252.6 MiB | 6.3 / 9.26 ms | 2072 | 3/8 |

### C3 Noisy Neighbour (Shared vs Disjoint Generator Pools across 4 Aggressor Profiles)

| Experiment | Rep | ENV | Max CPU | Victim Status | Victim tgt/arc | Victim p50/p99 (ms) | Victim Svc p50 (ms) | Victim Rate Gap | Victim Validity | Aggressor Status (tgt/arc) |
|---|---|---|---|---|---|---|---|---|---|---|
| `C3/arrival-overload-disjoint` | 1 | `PASS` | 174.78% | `COMPLETE` | 560/560 | 20.801603999999998 / 21.90767575 | 20.564 | -0.75% | `` (0 err) | `COMPLETE` (8747/8747, 0 err) |
| `C3/arrival-overload-disjoint` | 2 | `PASS` | 170.51% | `COMPLETE` | 560/560 | 20.8395215 / 21.751346809999998 | 20.563 | 0% | `` (0 err) | `COMPLETE` (8766/8766, 0 err) |
| `C3/arrival-overload-disjoint` | 3 | `PASS` | 174.68% | `COMPLETE` | 560/560 | 20.762708500000002 / 22.06115819 | 20.544 | 0% | `` (0 err) | `COMPLETE` (8766/8766, 0 err) |
| `C3/arrival-overload-shared` | 1 | `PASS` | 131.69% | `COMPLETE` | 560/560 | 20.9528755 / 22.39686556 | 20.597 | 0% | `` (0 err) | `COMPLETE` (8746/8745, 0 err) |
| `C3/arrival-overload-shared` | 2 | `PASS` | 131.81% | `COMPLETE` | 564/562 | 20.8300835 / 22.17178938 | 20.566 | 0% | `` (2 err) | `COMPLETE` (8751/8751, 0 err) |
| `C3/arrival-overload-shared` | 3 | `PASS` | 156.46% | `COMPLETE` | 560/560 | 20.843228500000002 / 22.26047625 | 20.561 | 0% | `` (0 err) | `COMPLETE` (8759/8759, 0 err) |
| `C3/error-storm-500-disjoint` | 1 | `PASS` | 163.43% | `COMPLETE` | 560/560 | 21.0966875 / 22.56521256 | 20.589 | 0% | `` (0 err) | `COMPLETE` (27637/27637, 27637 err) |
| `C3/error-storm-500-disjoint` | 2 | `PASS` | 171.65% | `COMPLETE` | 560/560 | 21.076479 / 23.487341 | 20.582 | -0.75% | `` (0 err) | `COMPLETE` (27647/27647, 27647 err) |
| `C3/error-storm-500-disjoint` | 3 | `PASS` | 180.62% | `COMPLETE` | 560/560 | 21.168333 / 23.9589855 | 20.673 | -0.75% | `` (0 err) | `COMPLETE` (27493/27493, 27493 err) |
| `C3/error-storm-500-shared` | 1 | `PASS` | 158.78% | `COMPLETE` | 560/560 | 21.085625 / 28.92426047 | 20.57 | 0% | `` (0 err) | `COMPLETE` (27674/27674, 27674 err) |
| `C3/error-storm-500-shared` | 2 | `PASS` | 151.2% | `COMPLETE` | 560/560 | 21.107333500000003 / 25.714788249999998 | 20.58 | -0.75% | `` (0 err) | `COMPLETE` (27656/27656, 27656 err) |
| `C3/error-storm-500-shared` | 3 | `PASS` | 163.18% | `COMPLETE` | 560/560 | 21.181354 / 27.862111089999996 | 20.592 | -0.38% | `` (0 err) | `COMPLETE` (27651/27628, 27628 err) |
| `C3/high-vusers-disjoint` | 1 | `PASS` | 148.21% | `COMPLETE` | 560/560 | 21.007832999999998 / 22.53189197 | 20.609 | 0% | `` (0 err) | `COMPLETE` (82784/82784, 2 err) |
| `C3/high-vusers-disjoint` | 2 | `PASS` | 151.48% | `COMPLETE` | 560/560 | 20.9099165 / 22.44929522 | 20.594 | -0.75% | `` (0 err) | `COMPLETE` (82872/82842, 0 err) |
| `C3/high-vusers-disjoint` | 3 | `PASS` | 158.13% | `COMPLETE` | 560/560 | 20.905666500000002 / 22.182261 | 20.576 | 0% | `` (0 err) | `COMPLETE` (82834/82822, 0 err) |
| `C3/high-vusers-shared` | 1 | `PASS` | 143.18% | `COMPLETE` | 560/560 | 21.4757085 / 34.117730689999995 | 20.589 | -0.75% | `` (0 err) | `COMPLETE` (82922/82918, 37 err) |
| `C3/high-vusers-shared` | 2 | `PASS` | 144.96% | `COMPLETE` | 560/560 | 21.25525 / 34.30290109 | 20.586 | 0% | `` (0 err) | `COMPLETE` (82875/82872, 3 err) |
| `C3/high-vusers-shared` | 3 | `PASS` | 139.75% | `COMPLETE` | 560/560 | 21.412625 / 37.59383556 | 20.59 | 0% | `` (0 err) | `COMPLETE` (82811/82810, 0 err) |
| `C3/response-budget-256m-disjoint` | 1 | `PASS` | 123.87% | `COMPLETE` | 560/560 | 21.1045215 / 23.58487006 | 20.576 | -0.75% | `` (0 err) | `COMPLETE` (1766/1788, 22 err) |
| `C3/response-budget-256m-disjoint` | 2 | `PASS` | 126.12% | `COMPLETE` | 560/560 | 21.174188 / 24.58831419 | 20.583 | 0% | `` (0 err) | `COMPLETE` (1748/1769, 22 err) |
| `C3/response-budget-256m-disjoint` | 3 | `PASS` | 125.92% | `COMPLETE` | 560/560 | 21.045458500000002 / 22.44046603 | 20.566 | 0% | `` (0 err) | `COMPLETE` (1763/1785, 22 err) |
| `C3/response-budget-256m-shared` | 1 | `PASS` | 118.73% | `COMPLETE` | 556/556 | 21.3695625 / 131.59118749999996 | 20.595 | -1.38% | `` (0 err) | `COMPLETE` (1699/1721, 22 err) |
| `C3/response-budget-256m-shared` | 2 | `PASS` | 100.96% | `COMPLETE` | 557/556 | 21.4155835 / 102.80428345 | 20.595 | -0.75% | `` (0 err) | `COMPLETE` (1720/1742, 22 err) |
| `C3/response-budget-256m-shared` | 3 | `PASS` | 117.57% | `COMPLETE` | 557/557 | 21.34975 / 115.97969752 | 20.585 | -0.75% | `` (0 err) | `COMPLETE` (1691/1713, 22 err) |

### C4 Shared-State Collisions (`H7` Script Cache & `H6` Process-Wide WS Drop Bleed)

| Experiment | Rep | ENV | Max CPU | Outcome / Key Measurement |
|---|---|---|---|---|
| `C4/drop-bleed-and-tx-names` | 1 | `PASS` | 241.47% | clean (`P2`) telemetry=`breached` ws_drops=248 | heavy (`P1`) ws_drops=248 | bleed=`True` |
| `C4/drop-bleed-and-tx-names` | 2 | `PASS` | 216.42% | clean (`P2`) telemetry=`breached` ws_drops=456 | heavy (`P1`) ws_drops=None | bleed=`True` |
| `C4/drop-bleed-and-tx-names` | 3 | `PASS` | 223.23% | clean (`P2`) telemetry=`breached` ws_drops=657 | heavy (`P1`) ws_drops=None | bleed=`True` |
| `C4/script-cache-collision` | 1 | `PASS` | 23.37% | `runA=COMPLETE`, `runB=FAILED`, collided=`True` (`distribute script "c4-h7": rpc error: code = ResourceExhausted desc = script "e9da3458-4078-4d15-adf6-cfb0b52d5fe0" is pinned by an active assignment and cannot be replaced`) |
| `C4/script-cache-collision` | 2 | `PASS` | 26.18% | `runA=COMPLETE`, `runB=FAILED`, collided=`True` (`distribute script "c4-h7": rpc error: code = ResourceExhausted desc = script "e9da3458-4078-4d15-adf6-cfb0b52d5fe0" is pinned by an active assignment and cannot be replaced`) |
| `C4/script-cache-collision` | 3 | `PASS` | 21.88% | `runA=COMPLETE`, `runB=FAILED`, collided=`True` (`distribute script "c4-h7": rpc error: code = ResourceExhausted desc = script "e9da3458-4078-4d15-adf6-cfb0b52d5fe0" is pinned by an active assignment and cannot be replaced`) |

### C5 Admission, Race & Fairness Storms (`H4`, `H10`, `H11b`)

| Experiment | Rep | ENV | Max CPU | Storm20 Complete | `H4` VUser Cap Race | `H10` Backfill Starved | `H11b` Cross-Domain Pool | Fairness Order |
|---|---|---|---|---|---|---|---|---|
| `C5/storms-and-caps` | 1 | `PASS` | 175.25% | 13/20 (2.683s) | `False` (`COMPLETE` / `COMPLETE`) | `True` | `True` | `P1[0],P2,P3,P1[1],P1[2],P1[3],P1[4]` |
| `C5/storms-and-caps` | 2 | `PASS` | 173.59% | 13/20 (2.254s) | `True` (`FAILED` / `COMPLETE`) | `True` | `True` | `P1[0],P2,P3,P1[1],P1[2],P1[3],P1[4]` |
| `C5/storms-and-caps` | 3 | `PASS` | 162.78% | 13/20 (2.289s) | `False` (`COMPLETE` / `COMPLETE`) | `True` | `True` | `P1[0],P2,P3,P1[1],P1[2],P1[3],P1[4]` |

### C6 Scope Isolation Across Projects, Applications, Domain Viewers & Endpoints (`H11a`, `S-A2-1`, `S-A2-2`)

| Experiment | Rep | ENV | Max CPU | Cross Read Denied | Cross Write Denied | `H11a` `capacity_status` Leak | `S-A2-1` `:9091/metrics` Unauth Tenant Leak | `S-A2-2` Domain Viewer `/system/inventory` & `/fleet/alerts` |
|---|---|---|---|---|---|---|---|---|
| `C6/scope-isolation` | 1 | `PASS` | 152.21% | `True` | `True` | `False` | `False` | inventory=`403`, alerts=`403` |
| `C6/scope-isolation` | 2 | `PASS` | 55.1% | `True` | `True` | `False` | `True` | inventory=`403`, alerts=`403` |
| `C6/scope-isolation` | 3 | `PASS` | 85.21% | `True` | `True` | `False` | `False` | inventory=`403`, alerts=`403` |

### C7 Viewer & Replica Fan-Out Load (`N = 12` active runs with `0`, `10`, `40` viewer sessions across both HA replicas)

| Experiment | Rep | ENV | Max CPU | Leader/Follower CPU p50 | Prom Drops | Follower Active `/metrics` Empty (of 4) | WS Sessions / Frames | WS Gap p95-of-p99 (s) | Poll p95 (s) / Errs | Failed/12 |
|---|---|---|---|---|---|---|---|---|---|---|
| `C7/viewers-00` | 1 | `PASS` | 129.2% | 11.21% (4.15%/11.21%) | b=0,c=0 | 3/4 | 0 / 0 | 0s | 0s / 0 | 6/12 |
| `C7/viewers-00` | 2 | `PASS` | 209.14% | 11.65% (4.49%/11.65%) | b=0,c=0 | 2/4 | 0 / 0 | 0s | 0s / 0 | 7/12 |
| `C7/viewers-00` | 3 | `PASS` | 204.95% | 11.82% (4.51%/11.82%) | b=0,c=0 | 2/4 | 0 / 0 | 0s | 0s / 0 | 6/12 |
| `C7/viewers-10` | 1 | `PASS` | 208.2% | 12.02% (5.2%/12.02%) | b=0,c=0 | 4/4 | 10 / 569 | 0s | 0.19s / 0 | 5/12 |
| `C7/viewers-10` | 2 | `PASS` | 186.84% | 12.52% (5.5%/12.52%) | b=0,c=0 | 3/4 | 10 / 575 | 0s | 0.28s / 0 | 5/12 |
| `C7/viewers-10` | 3 | `PASS` | 128.31% | 12% (7.76%/12%) | b=0,c=0 | 3/4 | 10 / 577 | 0s | 0.19s / 0 | 5/12 |
| `C7/viewers-40` | 1 | `PASS` | 219.04% | 12.62% (8.81%/12.62%) | b=0,c=0 | 3/4 | 40 / 2243 | 0s | 0.29s / 0 | 6/12 |
| `C7/viewers-40` | 2 | `PASS` | 203.73% | 12.85% (9.01%/12.85%) | b=0,c=0 | 3/4 | 40 / 2306 | 0s | 0.29s / 0 | 6/12 |
| `C7/viewers-40` | 3 | `PASS` | 230.81% | 13.22% (7.42%/13.22%) | b=0,c=0 | 3/4 | 40 / 2289 | 0s | 0.25s / 0 | 6/12 |

### C8 Finalization Storm (`12` simultaneous short runs + `4` survivor runs, `H13` & `S-A5-1`)

| Experiment | Rep | ENV | Max CPU | Short Complete / Failed | Reports Ready (After Outbox) | Report Wait p95 / Max (s) | Survivor Runs Count/Rate Delta | Sample Short Error |
|---|---|---|---|---|---|---|---|---|
| `C8/finalization-storm` | 1 | `PASS` | 264.42% | 7/12 COMPLETE, 5/12 FAILED | 7/12 | 3.77 / 3.77s | 0/4 flagged (p99=[13.47, 14.67, 15.57, 16.96]) | `remote archive stage failed: archive transfer staging capacity exceeded` |
| `C8/finalization-storm` | 2 | `PASS` | 270.56% | 7/12 COMPLETE, 5/12 FAILED | 7/12 | 1.49 / 1.49s | 0/4 flagged (p99=[23.64, 13.83, 13.45, 15.59]) | `remote archive stage failed: archive transfer staging capacity exceeded` |
| `C8/finalization-storm` | 3 | `PASS` | 234.12% | 9/12 COMPLETE, 3/12 FAILED | 9/12 | 6.33 / 6.33s | 0/4 flagged (p99=[13.95, 12.62, 14.04, 13.51]) | `remote archive stage failed: archive transfer staging capacity exceeded` |

### C9 Compact Multi-Run HA Failover (`5` continue + `3` fail + `4` queued runs across 6 projects, `H14`)

| Experiment | Rep | ENV | Lost Leader | Max CPU | Takeover (s) | Continue Complete | Fail Stopped | Queued Complete | Continue History Gap Max (s) | Sample Error |
|---|---|---|---|---|---|---|---|---|---|---|
| `C9/sigkill-steady` | 1 | `PASS` | `controller-2` | 129.35% | 21.954s | 5/5 | 3/3 | 4/4 | 22.401s | `` |
| `C9/sigkill-steady` | 2 | `PASS` | `controller-1` | 129.38% | 27.973s | 5/5 | 3/3 | 4/4 | 28.558s | `` |
| `C9/sigkill-steady` | 3 | `PASS` | `controller-1` | 159.03% | 23.942s | 5/5 | 3/3 | 4/4 | 22.465s | `` |
| `C9/sigkill-storm` | 1 | `PASS` | `controller-1` | 156.14% | 25.952s | 4/5 | 3/3 | 4/4 | 26.922s | `remote archive stage failed: archive transfer staging capacity exceeded` |
| `C9/sigkill-storm` | 2 | `PASS` | `controller-1` | 120.54% | 25.971s | 4/5 | 3/3 | 4/4 | 27.733s | `remote archive stage failed: archive transfer staging capacity exceeded` |
| `C9/sigkill-storm` | 3 | `PASS` | `controller-1` | 188.89% | 23.953s | 3/5 | 3/3 | 3/4 | 25.056s | `remote archive stage failed: archive transfer staging capacity exceeded` |
| `C9/sigterm-graceful` | 1 | `PASS` | `controller-2` | 217.35% | 11.686s | 5/5 | 0/3 (`ABORTED,ABORTED,ABORTED`) | 4/4 | 10.486s | `` |
| `C9/sigterm-graceful` | 2 | `PASS` | `controller-1` | 128.64% | 2.388s | 4/5 | 0/3 (`ABORTED,ABORTED,ABORTED`) | 4/4 | 3.004s | `remote archive stage failed: archive transfer staging capacity exceeded` |
| `C9/sigterm-graceful` | 3 | `PASS` | `controller-1` | 162.54% | 2.487s | 4/5 | 0/3 (`ABORTED,ABORTED,ABORTED`) | 4/4 | 3.006s | `remote archive stage failed: archive transfer staging capacity exceeded` |
