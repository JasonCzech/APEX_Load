# Data-model remediation: WP0.2 baseline

Measured 2026-11-20 (second recording, after review round 1 of PR 0B) on the seeded-volume fixture from WP0.2. Ruling R10: later phase exit checks compare against these numbers, measured the same way. This recording replaces the first one entirely: the fixture now writes `transactions_json` on every interval row and the state columns of active runs, the `SaveHistory` benchmark measures a full trim cycle, and the base moved to a `main` that includes PRs #404–#406.

## Environment

| Item | Value |
|---|---|
| Commit | `e3531ef6e` (`origin/main`, includes #404–#406), plus the uncommitted WP0.2 test files |
| Machine | Apple M4 Pro, 14 cores, 48 GB RAM, macOS 27.2 |
| Go | go1.26.11 darwin/arm64 |
| SQLite | modernc.org/sqlite (store default), WAL, `synchronous=NORMAL`, file in the test temp dir |
| PostgreSQL | 16.15 (Debian, aarch64) in Docker Desktop (VM: 8 CPUs, 16 GB), container `fc-wave1-pg`; defaults: `shared_buffers` 128 MB, `work_mem` 4 MB, `fsync` on, `synchronous_commit` on. Reached over localhost TCP |

PostgreSQL runs in a VM with default memory settings, so its absolute numbers include a network round trip and are pessimistic next to a tuned server. Compare a later run with this one on the same setup, not across setups.

## Fixture

`APEXLOAD_SCALE_FIXTURE` = S (default), M or L. Rows come from `pkg/internal/scalefixture` (shared by the storage and API benchmarks), written with multi-row `INSERT`s inside transactions. After seeding, the store is opened once so the boot backfills run (they rewrote every run's `application_id`/`release_id`); every benchmark therefore starts from a current database. Since Phase 1 those backfills run once per database, so the fixture now writes the legacy application, release and run ids itself (see the Phase 2 section); the data is the same, the post-load rewrite of every run row no longer happens. On PostgreSQL the fixture tables are then `VACUUM (ANALYZE, PARALLEL 0)`d, as autovacuum would after a bulk load.

| | S | M | L |
|---|---|---|---|
| Runs (`tests`) | 1,000 | 10,000 | 100,000 |
| Projects / scripts / scenarios | 10 / 100 / 25 | 50 / 500 / 125 | 200 / 2,000 / 500 |
| Largest project | 184 runs | 1,208 runs | 9,336 runs |
| Active runs (newest; first is RUNNING) | 5 | 10 | 20 |
| Runs with 3,600 interval rows | 2 | 20 | 200 |
| Interval rows | 66,900 | 670,440 | 6,707,340 |
| Audit events | 10,000 | 100,000 | 1,000,000 |
| Seed time, SQLite | 0.74–0.76 s | 7.5–8.2 s | not run |
| First open after seed (backfills), SQLite | 0.12 s | 2.0–2.3 s | not run |
| Seed time, PostgreSQL | 1.05–1.19 s | 10.8–11.5 s | 1 min 56 s – 2 min 7 s |
| First open after seed (backfills), PostgreSQL | 0.36–0.38 s | 1.8–2.9 s | 33–36 s |
| VACUUM (ANALYZE), PostgreSQL | 0.3 s | 0.9–1.0 s | 3.7 s |
| Size on disk, SQLite (file + WAL) | 135 MiB | 984 MiB | not run |
| Size on disk, PostgreSQL (schema total) | 63 MiB | 592 MiB | 5,887 MiB |

Every interval row carries a five-transaction `transactions_json` (about 400 bytes), as every controller tick does; in the first recording only the long runs had one, which made interval rows, table sizes and deletes lighter. L on PostgreSQL by table (heap / total including indexes and TOAST): `tests` 418 / 659 MiB, `test_interval_summaries` 4,031 / 4,472 MiB, `audit_events` 273 / 747 MiB, library tables under 6 MiB. The interval rows the card specifies make L about 5.9 GB, well over the ~2 GB the brief asked for; the fixture keeps them realistic instead.

Run statuses: 80% COMPLETE, 14% FAILED, 6% ABORTED among terminal runs. The active runs cycle through RUNNING, PENDING, QUEUED, PAUSED, INITIALIZING, STOPPING and SHAKEOUT (S has 5 active runs, so it stops at INITIALIZING; M and L cover all seven). PENDING and QUEUED runs carry `pending_since`, PAUSED runs `paused_at`. Runs that have not started (PENDING, QUEUED, INITIALIZING, SHAKEOUT) carry no interval rows, so the interval count is slightly under 3,600 × long runs + 60 × the rest. Half the runs are spread uniformly over projects and half on a Zipf curve. Start times cover the two years before a fixed epoch (2026-10-01 UTC); every run has a unique `refkey.Run` key; `groups_json` carries the runtime script copy the controller stores.

## Storage benchmarks

`go test -timeout 0 ./pkg/storage -run '^$' -bench BenchmarkScaleFixture{SQLite,Postgres}` (PostgreSQL with `-tags postgres_integration`). Time per operation in milliseconds. Iterations: reads (reopen, lists, point reads, audit insert) S 200, M 20, L 4; writes (deletes, `SaveHistory`, retention) S and M 20, L 10. Deletes build their victim rows untimed before each iteration: a run with 60 interval rows (DeleteTest), a project of average size with its scripts, scenarios and runs (DeleteProject: S 100 runs, M 200, L 500; 10 scripts, 2 scenarios; 60 interval rows per run), an unreferenced script (DeleteScript), and expired audit events (retention: S 100, M 1,000, L 10,000 events per delete).

| Operation | SQLite S | SQLite M | PostgreSQL S | PostgreSQL M | PostgreSQL L |
|---|---|---|---|---|---|
| Store reopen on a current database | 35.0 | 752 | 225 | 526 | 18,325 |
| `ListTests("")` | 92.2 | 872 | 79.5 | 690 | 7,873 |
| `ListTests(largest project)` | 19.8 | 95.1 | 17.0 | 78.9 | 983 |
| `GetTest` by id | 0.24 | 0.62 | 0.37 | 0.32 | 0.46 |
| `GetTest` by ref key | 0.26 | 1.62 | 0.26 | 0.29 | 0.42 |
| `DeleteTest` | 0.53 | 0.70 | 5.44 | 4.92 | 6.27 |
| Project delete (`DeleteProject`) | 34.3 | 157 | 34.1 | 66.0 | 442 |
| Script delete (`DeleteScript`) | 0.22 | 0.26 | 2.43 | 2.30 | 2.80 |
| `SaveHistory`, steady-state tick (per tick, over one 60-tick trim cycle) | 0.072 | 0.076 | 0.286 | 0.259 | 0.240 |
| `SaveHistory`, one 60-tick trim cycle | 4.33 | 4.53 | 17.2 | 15.6 | 14.4 |
| `SaveHistory`, insert only (per tick, over 58 ticks not due for a trim) | 0.066 | 0.067 | 0.241 | 0.282 | 0.212 |
| `SaveHistory` trim statement only (60 rows over the window) | 0.36 | 0.41 | 0.60 | 0.47 | 0.51 |
| `ListScripts("")` | 3.37 | 17.1 | 4.23 | 17.4 | 67.2 |
| Audit insert (`SaveAuditEvent`) | 0.074 | 0.061 | 0.20 | 0.24 | 0.49 |
| Audit retention delete (`DeleteAuditEventsBefore`) | 1.64 | 12.2 | 0.34 | 0.89 | 6.02 |

**SaveHistory rows.** The store trims a run's interval rows on its first insert and then on every 60th (`historyTrimInterval`, WP0.6). One benchmark iteration of the trim-cycle row is exactly 60 ticks against the RUNNING run, whose window is already at 3,600 rows, so every iteration contains exactly one trim at any iteration count; the per-tick row is that time divided by 60 (reported as `ns/tick`). One insert-only iteration is 58 back-to-back ticks after the run's trim counter is set once, so none of them reaches a trim; it is timed the same way and also reported per tick, and an untimed step trims the window back to 3,600 rows before each iteration. The trim-only row times `trimPersistedTestHistory` alone over 60 excess rows written untimed. The trim-cycle and insert-only rows were recorded together in one run per size (2026-11-20, after review round 2); the other rows come from the earlier run of the same day. On PostgreSQL the two per-tick figures differ by less than run-to-run noise (about ±10%, dominated by the round trip): one trim over 60 ticks adds well under 0.01 ms per tick, which the trim-only row confirms. The first recording's single-tick row mixed trim and no-trim ticks depending on the iteration count, so its columns were not comparable; it is gone.

Allocation per operation for the list calls (both dialects within 10%): `ListTests("")` 93 MB at S, 836 MB at M, 8.8 GB at L; `ListScripts("")` 3.4 MB, 17 MB, 68 MB.

Sub-millisecond numbers vary by about 2× between runs. Treat them as order of magnitude. Destructive benchmarks use a low fixed iteration count: each iteration leaves dead tuples in the child tables the delete scans, and at 200 iterations those outnumber the live rows at S (the first recording measured PostgreSQL DeleteTest at 39 ms that way, against 6 ms at 20).

With the slow-statement log from #405 on, every PostgreSQL store reopen at L logs `UPDATE test_interval_summaries SET schema_version = $1 WHERE schema_version IS NULL OR TRIM(schema_version) = ''` at about 1 s. It updates no rows but scans all 6.7M, and it is part of the reopen time above.

## API benchmarks

`go test -timeout 0 ./pkg/api -run '^$' -bench BenchmarkScaleFixtureBoot{SQLite,Postgres}`. Boot is `NewTestRunner` on the seeded store as an HA follower: it loads scripts, scenarios and every run through `loadStoredTests` but does not reconcile active runs. Scenario reload is `reloadStoredScenarios`. Milliseconds per operation; S 10 iterations, M 3, L 1.

| Operation | SQLite S | SQLite M | PostgreSQL S | PostgreSQL M | PostgreSQL L |
|---|---|---|---|---|---|
| Boot (`NewTestRunner`, `loadStoredTests` path) | 666 | 4,691 | 850 | 7,820 | 81,923 |
| Scenario reload (`reloadStoredScenarios`) | 14.7 | 89.9 | 82.2 | 464 | 2,185 |

Boot allocates 429 MB (SQLite S), 3.2 GB (SQLite M), 432 MB (PostgreSQL S), 3.2 GB (PostgreSQL M) and 30.5 GB (PostgreSQL L). The L numbers come from a single iteration.

## PostgreSQL run simulation (HOT ratio)

`TestPostgresRunSimulation` (`-tags postgres_integration`, `APEXLOAD_PG_RUN_SIMULATION=<duration>`, optional `APEXLOAD_PG_RUN_SIMULATION_TICK` and `APEXLOAD_PG_RUN_SIMULATION_CHECKPOINT_BYTES`; always with `-timeout 0`). Each tick calls `SaveHistory` and `SaveTelemetryCheckpoint` for the fixture's RUNNING run. Counters for `tests` come from `pg_stat_user_tables`, read after the simulation's sessions close (which flushes their statistics); the test asserts the update count equals the checkpoint count, so opening the store adds no `tests` writes.

| Fixture | Ticks | Tick | Checkpoint | `tests` updates | HOT | `n_dead_tup` after | Tick write latency p50 / p95 / max |
|---|---|---|---|---|---|---|---|
| S | 30 (30 s) | 1 s | 4 KB | 30 | 30 (100%) | 2 | 4.8 / 7.6 / 8.3 ms |
| S | 600 (30 s) | 50 ms | 32 KB | 600 | 596 (99.3%) | 14 | 4.9 / 8.3 / 17.5 ms |
| M | 600 (30 s) | 50 ms | 4 KB | 600 | 553 (92.2%) | 48 | 4.0 / 6.2 / 121 ms |
| L | 600 (30 s) | 50 ms | 4 KB | 600 | 554 (92.3%) | 52 | 4.9 / 7.7 / 211 ms |

The 600-tick rows compress the card's 10 minutes of 1-second ticks into 30 seconds. The full 10-minute real-time run was not executed. It needs `-timeout 0`: go test's default 10-minute timeout cannot hold 10 minutes plus seeding, its panic skips the cleanup that drops the schema, and the test now refuses to start under a deadline that is too close. Heap size did not grow in any run (L: 418 MiB before and after). A 32 KB checkpoint is TOASTed: the heap row is still updated HOT and the TOAST table grows (S: total 6.7 to 8.3 MiB over 600 ticks).

Caveat for WP5.10: the boot backfill rewrites every run row once after the bulk load, and VACUUM then leaves free space on every heap page. A table whose rows were updated during their lives has similar free space, but a table freshly loaded at fill factor 100 has none, and its first update per page could not be HOT. The ratio describes the converged fixture.

## Plan facts recorded by the helper self-tests

On the S fixture after ANALYZE, PostgreSQL reads all 3,600 interval rows of one run with a bitmap index scan plus a sort, not an ordered index scan (bulk-loaded rows are physically clustered). The newest-row query (`ORDER BY timestamp DESC LIMIT 1`) uses the index without a sort on both dialects. The PostgreSQL helper now analyzes the relations it finds in a first EXPLAIN (CTE bodies, subplans and comma joins included) rather than names matched in the SQL text.

## Deferred from the WP0.2 done-when

WP0.2's done-when asks for S, M and L on both dialects and a 10-minute run simulation. Two pieces were deliberately not executed:

- **SQLite at L.** Not recorded: the database would be 6 GB or more (PostgreSQL holds L in 5.9 GB; SQLite M is already 984 MiB with its WAL, so ten times the rows extrapolates to nearer 10 GB), and disk on this workstation is constrained. Produce it with:

  ```
  APEXLOAD_SCALE_FIXTURE=L go test -timeout 0 ./pkg/storage -run '^$' \
    -bench 'BenchmarkScaleFixtureSQLite/(StoreReopen|ListTests|GetTest|ListScripts|AuditEvent_insert)' -benchtime 4x -v
  APEXLOAD_SCALE_FIXTURE=L go test -timeout 0 ./pkg/storage -run '^$' \
    -bench 'BenchmarkScaleFixtureSQLite/(Delete|SaveHistory|AuditEvent_retention)' -benchtime 10x -v
  APEXLOAD_SCALE_FIXTURE=L go test -timeout 0 ./pkg/api -run '^$' -bench BenchmarkScaleFixtureBootSQLite -benchtime 1x -v
  ```

- **The 10-minute real-time run simulation.** Replaced by the compressed run above: 600 ticks (the tick count of 10 minutes at 1 s) in 30 s at 50 ms per tick. Produce the real-time run with:

  ```
  APEXLOAD_TEST_POSTGRES_URL=... APEXLOAD_SCALE_FIXTURE=L APEXLOAD_PG_RUN_SIMULATION=10m \
    go test -timeout 0 -tags postgres_integration ./pkg/storage -run TestPostgresRunSimulation -v
  ```

## How to reproduce

```
APEXLOAD_SCALE_FIXTURE=M go test -timeout 0 ./pkg/storage -run '^$' -bench BenchmarkScaleFixtureSQLite -benchtime 20x -v
APEXLOAD_TEST_POSTGRES_URL=... APEXLOAD_SCALE_FIXTURE=L go test -timeout 0 -tags postgres_integration ./pkg/storage \
  -run '^$' -bench 'BenchmarkScaleFixturePostgres/(StoreReopen|ListTests|GetTest|ListScripts|AuditEvent_insert)' -benchtime 4x -v
APEXLOAD_TEST_POSTGRES_URL=... APEXLOAD_SCALE_FIXTURE=L go test -timeout 0 -tags postgres_integration ./pkg/storage \
  -run '^$' -bench 'BenchmarkScaleFixturePostgres/(Delete|SaveHistory|AuditEvent_retention)' -benchtime 10x -v
APEXLOAD_TEST_POSTGRES_URL=... APEXLOAD_SCALE_FIXTURE=M go test -timeout 0 -tags postgres_integration ./pkg/api \
  -run '^$' -bench BenchmarkScaleFixtureBoot -benchtime 3x -v
APEXLOAD_TEST_POSTGRES_URL=... APEXLOAD_SCALE_FIXTURE=L APEXLOAD_PG_RUN_SIMULATION=30s APEXLOAD_PG_RUN_SIMULATION_TICK=50ms \
  go test -timeout 0 -tags postgres_integration ./pkg/storage -run TestPostgresRunSimulation -v
```

Always pass `-timeout 0`: a go test timeout panics, a panic skips `Cleanup`, and a seeded PostgreSQL schema (5.9 GB at L) would be left behind. The benchmarks and the simulation fail before seeding when the deadline is shorter than their budget (`Size.BenchmarkBudget`, `Size.SeedBudget` plus the run). Use a fixed `-benchtime` count: delete benchmarks prepare victims untimed every iteration, so a time-based target multiplies that setup and the dead tuples it leaves.

## Phase 2 exit check (index wave, WP2.5)

Measured 2026-11-21 on the same machine and container as above, on branch `claude/data-model-phase2-index-wave` (Phase 1 branch `54da9736e` plus the uncommitted index wave), with PR #416's fixture files materialised temporarily. Benchmark: `BenchmarkIndexWaveExit{SQLite,Postgres}` (`schema_index_wave_exit*_scalefixture_test.go`, build tag `scalefixture` until #416 merges), `-benchtime 10x` at L, `20x`/`300x` at M. "Base" is the same benchmark run on an export of the Phase 1 tree (`git archive HEAD`, no index wave) on the same day, so A and B share the environment.

**Fixture convergence.** Since Phase 1 the boot backfills run once per database, and the fixture's first open (before the bulk load) records their markers, so a reopen no longer gave the runs the legacy application and release ids the baseline fixture had. The numbers in this section were taken with `APEXLOAD_SCHEMA_REPAIR=1` on the converging reopen, which re-runs the backfills and restores that data shape. The fixture now writes the shape itself (`pkg/internal/scalefixture`, `legacyHierarchy`): each seeded project's legacy application and release rows and the two ids on every seeded run, exactly what the backfill produced; victim rows keep none, as in the baseline, where they were written after the converging open. Later recordings need no repair mode. One physical difference remains: the backfill rewrote every run row once after the load, so the baseline's `tests` heap held a dead copy of every row until VACUUM turned it into free space (see the WP5.10 caveat above). Without the rewrite the heap is compact and loaded in start-time order. Measured on the Phase 2 tree at M (600 ticks at 50 ms, 4 KB checkpoint): `tests` heap 17.4 MiB instead of 43.6 MiB, 596 of 600 checkpoint updates HOT (99.3%, against 92.2% on the rewritten fixture), `n_dead_tup` 7 after the run, tick p50 / p95 5.9 / 9.4 ms. PostgreSQL also plans `ListTests(project)` at M as a bitmap scan of `idx_tests_project_id_start_time_id` plus an in-memory sort of the ~200 clustered rows, where the rewritten fixture gave an ordered index scan. Compare later HOT ratios and plans with the fixture as it now is, not with the rows above.

**Noise.** The Docker VM was noisy today: one benchmark run per tree showed a 2–4× slowdown of every sub-millisecond operation (round trips of 0.35 ms instead of 0.15 ms). Rows below give every run; compare within a column pair, not across days.

### PostgreSQL L (100k runs), ms per operation

| Operation | Baseline (11-20) | Base run 1 | Base run 2 | Phase 2 run 1 | Phase 2 run 2 |
|---|---|---|---|---|---|
| `DeleteProject` (500 runs, 30k interval rows) | 442 | 522 | 512 | **153** | **193** |
| `DeleteScript` | 2.80 | 3.07 | 3.59 | 5.62 | 18.0 (noisy run) |
| `ListTests(largest project)` | 983 | 1,181 | 1,028 | 1,014 | 955 |
| `GetTest` by id | 0.46 | 0.59 | 0.39 | 0.55 | 0.77 |
| `GetTest` by ref key | 0.42 | 0.39 | 0.38 | 0.99 (two-statement draft, since replaced) | 0.88 (noisy run) |
| `DeleteTest` | 6.27 | 6.93 | 7.88 | 13.0 | 15.8 |
| `SaveHistory` per tick, trim cycle | 0.240 | 0.320 | 0.691 | 0.546 | 1.451 |
| `SaveHistory` per tick, insert only | 0.212 | 0.319 | 0.522 | 0.299 | 0.336 |
| `SaveTest`, rewrite the RUNNING run | – | 3.16 | 3.79 | 2.90 | 3.85 |
| `SaveTest`, insert a new run | – | 2.09 | 2.17 | 2.18 | 2.90 |
| First open after seed (repair-mode backfills), s | 33–36 | 66.7 | 38.2 | 25.1 | 26.8–30.7 |

**Project delete: 3.4× faster than the same-day base (517 → 153–193 ms), 2.3–2.9× against the recorded 442 ms. Exit check "project delete ≥10× faster at 100k runs": not met; accepted by the owner, reason below.** Profile of one L project delete on the Phase 2 tree (query observer, cold cache, 220 ms total, 107 statements): `DELETE FROM tests WHERE project_id = ?` 68.6 ms, `DELETE FROM test_interval_summaries WHERE test_id IN (…)` 40.5 ms, everything else under 6 ms each. The first is now an index scan; what remains is per-row work no index removes: 27 foreign keys reference `tests(id)`, so deleting 500 runs fires 13,500 referential-integrity probes (each indexed now), and the interval delete removes 30,000 rows. At M the same profile is 80 ms with 25 ms in the `tests` delete for 200 runs. Reaching 10× needs a change to how runs are deleted (fewer referencing constraints or batched child deletes), which is outside the index wave. Owner decision 2026-11-21: accept 3.4× for Phase 2 and record the check as not met for this reason.

### PostgreSQL M (10k runs), interleaved A/B

Two rounds per tree, two `-count` repetitions each, `-benchtime 20x`; the first base round ran during a noise episode (every row 3–5× slower) and is left out.

| Operation | Base (round 2) | Phase 2 (rounds 1, 2) |
|---|---|---|
| `SaveHistory` per tick, trim cycle | 0.284, 0.254 | 0.259, 0.252, 0.359, 0.266 |
| `SaveHistory` per tick, insert only | 0.244, 0.268 | 0.238, 0.263, 0.239, 0.249 |
| `SaveTest` new run | 1.81, 1.59 | 1.43, 1.58, 1.65, 1.55 |
| `SaveTest` RUNNING run | 2.02, 1.99 | 2.13, 1.89, 2.18, 1.95 |
| `DeleteProject` (200 runs) | 76.8, 81.5 | 65.3, 57.2, 59.8, 77.0 |
| `DeleteTest` | 5.76, 5.22 | 6.25, 6.11, 7.69, 6.42 |
| `GetTest` by ref key (one statement) | 0.314, 0.312 | 0.279, 0.263, 0.371, 0.313 |

Per-tick write, 300 iterations, two interleaved rounds (ms): checkpoint write `SaveTelemetryCheckpoint` base 0.646, 0.822 / Phase 2 0.520, 0.825; `SaveHistory` insert-only per tick base 0.270, 0.441 / Phase 2 0.245, 0.426. **Tick write latency is within 5% of the base (equal or lower in every pair).**

### HOT ratio (`TestPostgresRunSimulation`, M, 600 ticks at 50 ms, 4 KB checkpoint)

| Tree | Runs | HOT | `n_dead_tup` after | p50 / p95 tick latency (ms) |
|---|---|---|---|---|
| Baseline (11-20) | 1 | 92.2% | 48 | 4.0 / 6.2 |
| Base | 3 | 92.0%, 92.0%, 92.2% | 54, 54, 48 | 3.28 / 5.55, 1.54 / 4.07, 3.44 / 5.54 |
| Phase 2 | 3 | 92.2%, 92.2%, 92.2% | 48, 48, 48 | 4.34 / 9.78, 4.00 / 5.69, 4.59 / 8.03 |

No index covers `telemetry_checkpoint_json` or `telemetry_checkpoint_revision`, and the HOT ratio is unchanged. The simulation's p50 spread within one tree (1.5–4.6 ms) is wider than the difference between trees; the 300-iteration checkpoint benchmark above isolates the same write and shows no regression.

### SQLite M, one run per tree, ms per operation

| Operation | Base | Phase 2 |
|---|---|---|
| `DeleteProject` | 241 | 67.8 |
| `ListTests(largest project)` | 122 | 82.8 |
| `GetTest` by id | 0.73 | 0.15 |
| `GetTest` by ref key | 2.21 | 0.15 |
| `DeleteTest` | 0.77 | 1.07 |
| `DeleteScript` | 0.30 | 0.24 |
| `SaveHistory` per tick, trim cycle / insert only | 0.092 / 0.084 | 0.088 / 0.085 |
| `SaveTelemetryCheckpoint` | 0.21 | 0.12 |
| `SaveTest` RUNNING run / new run | 0.72 / 0.34 | 0.47 / 0.48 |

Costs of the wave: inserting or deleting a run maintains six more `tests` indexes (SQLite `SaveTest` new run +40%, `DeleteTest` +40%; PostgreSQL M `DeleteTest` about +15%). PostgreSQL `DeleteScript` at L read higher on both Phase 2 runs (5.6 and 18 ms against 3.1–3.6). Re-measured at M on `main` + Phase 2 against `main`, three interleaved pairs of 50 iterations: Phase 2 3.77, 2.43, 2.68 ms; base 2.63, 2.38, 2.27 ms, so about +10% at the median, inside run-to-run spread. `DeleteTest` in the same runs: Phase 2 20.4, 8.8, 12.3 ms; base 5.2, 5.5, 5.2 ms; averaged over ten profiled calls each, 7.97 ms against 6.86 ms (+16%), with no single statement dominating (43 statements, the largest `DELETE FROM tests WHERE id = ?` at 0.6 ms). The `DeleteTest` cost is real but small; the spread of the benchmark rows is the VM.

### Plan tests (`TestSchemaQueryPlans`, M)

Re-run on `main` + Phase 2 with the fixture that writes the legacy ids itself (no repair mode). SQLite: all 31 rows pass (the ordinary suite runs them on S). PostgreSQL (`APEXLOAD_SCALE_FIXTURE=M`; skipped without it): 28 pass, 3 skip (tables the fixture leaves empty: `rca_critiques`, `project_live_table_attachments`, `preparations`; asserted on SQLite only). Three PostgreSQL rows record a cost-based choice rather than the SQLite plan: `ListTests(project)` reads `idx_tests_project_id_start_time_id` with a bitmap scan and sorts (rows clustered by start time, see above); `ListScriptAuthoringSnapshots(project)` reads `idx_scripts_project_id_created_at_id` and sorts its ~10 rows in memory; `DataPoolRowsRevision` (400 rows per pool) reads either `pool_id` index and sorts.
