# HA leadership and failover audit: working ledger

Status: In progress

This ledger is the resume point for the audit described in
`HA_FAILOVER_AUDIT_PROMPT.md` (kept untracked in the main checkout). A fresh
session should be able to continue from this file alone.

## Fixed facts

| Item | Value |
|---|---|
| Audit branch | `audit/ha-failover-2026-11-27` |
| Worktree | `.claude/worktrees/ha-failover-audit` (inside the main checkout) |
| Code under audit | `origin/main` at `3e7ff14eb` (2026-11-27) |
| Host | macOS 27.2 (Darwin, arm64), 14 CPUs, 48 GB |
| Docker Desktop | Engine 29.9.3, Compose v5.7.0, 8 CPUs, 15.6 GiB (above the 6 CPU / 12 GB floor, so the full 3 + 4 topology is used) |
| Compose project | `apexload-halab` (lab-only volumes and network) |
| Lab images | `apexload-halab-controller:3e7ff14eb`, `apexload-halab-generator:3e7ff14eb` |
| Production code | Read-only. Defects get a failing regression test and a proposed fix, not a fix. |

The developer's own stack was running when the audit began
(`apexload-main-*`, `project_stormrunner-generator-1`, `fc-wave1-pg`). The lab
never touches those containers, their volumes or their ports.

## Phase status

| Phase | Status | Notes |
|---|---|---|
| 0 Orientation | Done | Docs, existing harnesses and `execution_leadership.go` read; lease SQL is `pkg/storage/sqlite_schedules.go:1595-1670` (shared by both dialects). |
| 1 Static audit | Done, lab cross-checks arriving | `STATIC_FINDINGS.md`. Raw reviewer reports are in `evidence/static/raw/` (untracked). Each finding is marked re-read, lab or lead only. |
| 2 Lab build | Done | `deployments/docker/ha-lab/` and `scripts/ha-lab/`. Checker has 56 unit tests (`make ha-lab-test`). Three independent review rounds so far (`evidence/static/raw/review-round-1.md` to `-3.md`): round 1 found 4 High, 9 Medium, 11 Low; round 2 no High, 6 Medium; round 3 no High, 3 Medium; round 4 Low only (`-4.md`), which ends the review cycle. Everything was fixed except two items left open on purpose: I12 fails when a leader gives up its own term after a generator partition (kept as a product observation), and B8 accepts COMPLETE as well as FAILED and ABORTED. |
| 3 Scenario matrix | Running since 16:12 UTC, 2026-11-27 | Ten lab instances; one line per repetition in `evidence/batch-<n>.log` (untracked). Two earlier starts were discarded (see "Discarded runs"). |
| 4 Regression tests | Done for six defects | Build tag `ha_audit_regression`. HA-02, HA-03, HA-14 in `pkg/api/ha_audit_regression_test.go`; HA-04, HA-06 in `pkg/distributed/generatorrpc/ha_audit_regression_test.go`; HA-BUILD-1 in `deployments/docker/dockerignore_embed_regression_test.go`. All fail for the defect's own reason. |
| 5 Report and deck corrections | Not started | Target file `docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md`. Results table comes from `python3 scripts/ha-lab/summarize.py --recheck`. |
| 6 Teardown | Not started | `for n in $(seq 1 10); do HALAB_INSTANCE=$n python3 scripts/ha-lab/lab.py down; done`, then `lab.py leftovers`; `docker builder prune --all --force` and `go clean -cache -testcache` per AGENTS.md. |

Nothing is committed yet. When committing, stage paths explicitly: `git add docs/qa/ha-audit` would pick up
repetitions that are still being written.

### How to resume

1. `cd` into the worktree. `ps aux | grep run-matrix.sh` shows which batches are alive. For a dead one, remove its stack with `HALAB_INSTANCE=<n> python3 scripts/ha-lab/lab.py down`, delete any `rep-*.lock` directory it left under `evidence/`, and delete repetition directories that have no `verdicts.json`.
2. Progress: `python3 scripts/ha-lab/summarize.py` (add `--failures` for one example per failing invariant).
3. Restart an unfinished list with `scripts/ha-lab/run-matrix.sh <instance> "<scenario> [options]" …`. Finished repetitions are skipped; a repetition another instance is running is skipped through its lock.
4. H4 needs `HALAB_OLD_GENERATOR_IMAGE=apexload-generator:local` in the environment.
5. Before writing the report run `python3 scripts/ha-lab/summarize.py --recheck` once, so every repetition is judged by the final checker.

### Matrix plan (reduced profile: 120 s runs, 4 groups of 5 VUsers, fault at +30 s)

| Instance | Scenarios, in order |
|---|---|
| 1 | B3 (10 reps per policy), B3L, C1, A3, B1, A1, K1, D1, B2, J5a |
| 2 | D2 (10), E1, F2, F1, F7, E9, F8, J5c |
| 3 | E2 (10), E6-5s, E6-9s, E6-11s, E6-25s, E6-31s, E8, K2, J2, C4, K5 |
| 4 | G1 (10), G1m, G2, J5e, E7-5 |
| 5 | G5, G5N, H1, H2, H0, H0T, E7-20 |
| 6 | K3, D4, G3, G4, G7, G1b, E7-50 |
| 7 | G1c, G8, F10, D3, C3, C2, H4 |
| 8 | E3, E3T, A4, J8, F5, F3, F4, F6, A5, E5, B8 |
| 9 | B7, B13, B4, B5, B6, B9, B10, J5 |
| 10 | L2 (2 h soak), A2 (30 min idle), G6 (chaos loop) |
| Not started | L1 (`--profile scale`, B3 and G1 alone on the machine), L3 (existing Go soak test against a lab PostgreSQL) |

Not built as lab scenarios, with the reason, to be carried into the report as BLOCKED or static-only:

| Scenario | Status | Why |
|---|---|---|
| I1, I2 clock offsets | BLOCKED | Controllers are static Go binaries (no `LD_PRELOAD` faketime), and containers on one kernel share a wall clock. Needs separate hosts or VMs. Covered statically (item 2). |
| J1 scheduled run due in the gap | Not built | Needs scenario and schedule setup through the API; static reading says "never twice, can be skipped". |
| J3 dashboard WebSocket reconnect and stale flag | BLOCKED | The stale flag is dashboard behaviour; needs a browser. |
| J4 replay and recorder sessions | Not built | `replay_session_leases` is checked for leftovers in every repetition; no session is opened. |
| J6 RCA job takeover | Not built | Takeover is by a 5-minute lease; static only. |
| J7 blob store unavailable at finalize | BLOCKED | The lab uses the filesystem archive backend; needs an object-store stand-in. |
| B11 kill during an RCA job, B12 prepared start | Not built | Same reasons as J6; prepared start not explored. |
| H3 drain or cordon before failover, H5 pod reservations, H6 live tables | Not built | H5 needs Kubernetes pod inventory. H3 and H6 need more API setup than time allowed. |
| K4 mixed controller builds | BLOCKED | The only older controller image predates the 2026-11-25 baseline reseal, so it cannot share a database with this build. |
| C4 smoke-run exception | Partly | The lease blocking starts is tested; the exception needs a GitHub OIDC CI identity. |

### Discarded runs

1. **Overload (15:14 to 15:36 UTC).** Ten instances with the first observer saturated the Docker API (about 60 `docker exec` per second): `docker kill` and `docker start` timed out everywhere and untouched controllers missed liveness probes together. The observer now holds one long-lived session per source, and every tick times one Docker API call; a repetition whose p95 exceeds 1 s is INVALID and rerun, with the invalid attempt kept as `rep-N.invalid-K`.
2. **Pre-review (15:43 to 15:58 UTC).** Stopped when the independent review found scenario fixtures that would have reported false defects (C4 token format, G1m latency above the claim budget, B4 stage type, B7 and A4 request bodies, K2 route) and checker gaps (missing evidence counted as a pass, unverified faults ignored, partial load loss passing).

Both sets are in `docs/qa/ha-audit/.discarded-overload/` (untracked) and are not counted anywhere.

3. **Host builds stall the lab (found 17:13 UTC).** Any Go toolchain run on the host (`go vet`, `go test`, by the audit or by a reviewer) freezes the Docker VM for 2 to 3 s. It shows as zero-load seconds at the same wall-clock second on unrelated instances (16:44, 17:04, 17:10 UTC). The checker now marks a repetition INVALID when the once-a-second Docker poll falls more than 2 s behind or the observer skips more than 2.5 s; 21 of the first 106 repetitions were affected. They are rerun by starting each list again once it has finished (`--skip-existing` reruns INVALID results and keeps the invalid attempt as `rep-N.invalid-K`). Rule for the rest of the audit: no Go builds, tests or vets on this machine while a matrix list is running.

### Lab facts worth knowing

- Stack start to one admitted leader: about 9 s. One repetition: about 200 s.
- A run with N groups uses N generators (one group per generator at this size). Generator-loss tolerance needs a spare generator that is not in the run, so those scenarios use 3 groups.
- Adoption itself takes about 20 ms after the lease is acquired. A kill cannot be timed into it; G1m slows the standbys' generator links to widen the window.
- A live leader reacts to a lost generator within about 300 ms.
- The generators' epoch always lapses about 2 s before the leader's own lease deadline, so a deposed leader's Stop is rejected ("execution generation session has expired").

## Claims under test

Verdicts: Confirmed, Partially confirmed, Refuted, Unverified. "Static" is the
code reading; "Lab" is the Docker evidence.

| ID | Claim (short) | Static | Lab | Verdict |
|---|---|---|---|---|
| C1 | One leader; TTL 30 s, renew 10 s | pending | pending | |
| C2 | HA refuses to start without `APEXLOAD_STORE=postgres` | pending | pending | |
| C3 | Followers serve reads, execution writes get 503, scheduler idle | pending | pending | |
| C4 | Recovery order, admission closed until recovered | pending | pending | |
| C5 | Step down after 30 s of failed renewals or lease loss | pending | pending | |
| C6 | Generation fencing on every generator call | pending | pending | |
| C7 | Fail policy: load stops within 30 s, run FAILED | pending | pending | |
| C8 | Continue policy: orphan up to 45 s, adopt in one claim | pending | pending | |
| C9 | Measured: no load drop, 24–32 s unobserved, archive within 0.2% | n/a | pending | |
| C10 | Adoption token saved before any generator sees it | pending | pending | |
| C11 | Adoption needs Postgres and a wrapping key | pending | pending | |
| C12 | SIGTERM hands off and releases the lease at once | pending | pending | |
| C13 | Unadoptable runs end FAILED once generators prove stopped; admin attestation | pending | pending | |
| C14 | Postgres down: readiness 503, liveness healthy, step-down, self-recovery | pending | pending | |
| C15 | Redis-only outage: lease holds, runs continue | pending | pending | |
| C16 | Controller–generator partition: generator stops and writes a durable fence | pending | pending | |
| C17 | Tolerated generator loss, except while leaderless | pending | pending | |
| C18 | Only the leader publishes KEDA demand; stale demand expires | pending | pending | |
| C19 | Root-cause jobs: 2 per controller, 5-minute lease, takeover, late results rejected | pending | pending | |
| C20 | Supervision deadman 30–60 s TTL, renewed every 10 s | pending | pending | |
| C21 | Report has Controller-failover and Completeness sections | pending | pending | |
| C22 | Archive finalization intent retried; orphan archives recovered | pending | pending | |
| C23 | Deployment lease blocks starts except its own smoke run | pending | pending | |
| C24 | CI idempotency key; exit code 3 for transport errors | pending | pending | |

Extra claims found in code or docs are added as C25+ once the static audit is
reconciled.

## Scenario table

Filled in after the static audit seeds the matrix.

## Open questions

- None blocking. Shared archive storage in the lab is one volume mounted in all three controllers (see the lab README).

## Defect stubs

See `STATIC_FINDINGS.md` section 2 for the full table. Lab status so far (validation repetitions, final tooling):

| ID | Lab status |
|---|---|
| HA-01 | Old leader's Stop is sent and rejected; the run survives (E1). S3. |
| HA-02 | Two forms seen. Overstated: record says about 57 s where observers saw 28 s (D2, G1m). Missing: the record has no `gap_seconds` and no `last_observed_at` at all (B3, B4). Which one depends on when the successor first loaded the run. |
| HA-16 (new) | Every continue-policy run keeps its continuity checkpoint row after it ends, failover or not (A4 with no fault: 1 terminal run holding a checkpoint). |
| HA-17 (new) | H0T at 120 s: a loss-tolerant run whose generator was killed under a live leader lost that generator's share for the rest of the run (target load 60 to 40 requests/s; the spare never sent a request, although the shard record names it) and then ended FAILED with "remote archive stage failed: fetch archive manifest from gen-2". E3T at 120 s (link cut, not kill) ended FAILED with "steady-state duration expired before replacement commit". A replacement commits only after the lost generator's fence, about 77 s (fail) to 92 s (continue) after the loss, so both scenarios now run 300 s and require the load to come back; the 120 s repetitions are deleted, not counted. |
| HA-05 | Reproduced 3 of 3 (K3): with a different wrapping key on each controller, recovery fails with "run adoption key access failed" and is retried; controllers take the lease in turn (4 to 5 acquisitions each in 7 minutes), none is ever admitted, and the run stays RUNNING in the database after its generators stopped at about +47 s. |
| HA-07 | Reproduced 2 of 2 (G5 continue): a generator killed while no controller leads leaves a continue-policy run STOPPING, and the attestation route answers 409 "test is not an interrupted distributed run awaiting generator stop proof". Fail policy, same fault, 3 of 3: attestation 200, run FAILED (claim C13 holds there). |
| Two missed renewals | From the code (round-3 review): two consecutive failed lease renewals let the generators' epoch lapse at about +28 s, which stops fail-policy runs and orphans continue-policy runs even if leadership is kept. F1 (PostgreSQL down 15 s) and E8 will show how often. |
| HA-BUILD-1 | Reproduced: both image builds fail on `main`; failing regression test added. |
| C11 | K2 passes: with no wrapping key the launch preflight warns and a continue-policy run behaves as fail. |
| C3 | A4 passes: followers answer reads 200 and stop, scale and create 503. |
