# HA leadership and failover audit: working ledger

Status: Complete (2026-11-27). Nothing was pushed and no pull request was opened.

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
| 1 Static audit | Done | `STATIC_FINDINGS.md`: 14 items answered, defects HA-01 to HA-20 and HA-BUILD-1, risks R-01 to R-16. Raw reviewer reports are in `evidence/static/raw/` (untracked). |
| 2 Lab build | Done | `deployments/docker/ha-lab/` and `scripts/ha-lab/`. The checker has 66 unit tests (`make ha-lab-test`). |
| 3 Scenario matrix | Done | 433 valid repetitions of 79 scenarios on up to ten lab instances; 68 attempts set aside as INVALID; all but the last soak attempt were rerun. Results: the report, section 4. Scale runs are in `evidence/scale/`. |
| 4 Regression tests | Done | Six failing Go tests under the build tag `ha_audit_regression` (HA-02, HA-03, HA-04, HA-06, HA-14, HA-BUILD-1); seven lab scenarios that fail today (HA-05 K3, HA-07 H1 and G5N, HA-08 F7, HA-17 H0T, HA-18 J5c, HA-19 E6-25s, HA-20 F1T). All six Go tests were run again at the end and fail; without the tag the packages build and run no audit test. The existing `TestHAControllerFailoverSoak` passes 100 iterations against a lab PostgreSQL. |
| 5 Report and deck corrections | Done | `docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md`; deck corrections are its section 8. |
| 6 Teardown | Done | `for n in $(seq 1 10); do HALAB_INSTANCE=$n python3 scripts/ha-lab/lab.py down; done`, then `python3 scripts/ha-lab/lab.py leftovers`. |

### Reviews of the audit's own tooling

Independent reviewers (fresh agents working from a snapshot) reviewed the lab and checker before every commit, as `AGENTS.md` requires. Raw reports are in `evidence/static/raw/review-round-*.md` (untracked).

| Round | Scope | Result |
|---|---|---|
| 1 to 4 | Lab, checker, scenarios, regression tests (first commit) | 4 High, 9 Medium, 11 Low; then 6 Medium; then 3 Medium; then Low only. All fixed. The matrix was restarted from zero after round 1. |
| 5 | Changes since the first commit (freeze handling, routing check, new expectations, soak retries) | 1 High (seconds left out around lab freezes could hide a real load gap), 1 Medium, 4 Low. All fixed. |
| 6 | The round-5 fixes and the new scenarios F1T and E6F | 1 High (F1T compared the watched run's archive with a target count that included a second test), 4 Medium, 4 Low. All fixed. |
| 7 to 12 | The rule for load dips beside a lab freeze (six successive designs), F1T's self-checks | Round 7: 4 Medium. Round 8: 1 High. Rounds 9 to 12: 3, 1, 1 and 1 Medium, each an edge case of setting a failure aside. The rule was then removed: a load failure always stands and only carries a note when low seconds lie beside a freeze. No counted repetition ever depended on it. |
| 13 | The removal | Low only (4): a note worded too broadly, one test that exercised a stall where it meant a hiccup, one untested boundary, one redundant term. Fixed; no further round, per the review stop rule. |
| 14 to 19 | Report, static findings, ledger | Round 14: 10 Medium, 3 Low (numbers and wording that went beyond the evidence; no wrong conclusion). Round 15: 6 Medium. Round 16: 3 Medium. Rounds 17 and 18: one Medium each, both about one timing sentence in the proposed deck wording, which was then reduced to what the code and the measurements agree on. Round 19: Low only. All fixed. |

One commit (`41b623254`, the first freeze rule and this ledger) was made without its own review round. Its diff was included in round 5.

### How to rerun anything

1. `make ha-lab-build` once, then `make ha-lab-scenario SCENARIO=<id> ARGS="--policy continue --reps 3"`.
2. `scripts/ha-lab/run-matrix.sh <instance 1-10> "<scenario> [options]" …` runs a list on one lab instance; finished repetitions are skipped, INVALID ones are redone and the invalid attempt is kept as `rep-N.invalid-K`.
3. `python3 scripts/ha-lab/summarize.py --recheck` re-evaluates every stored repetition with the current checker and prints the matrix; `--failures` prints one example per failing invariant.
4. H4 needs `HALAB_OLD_GENERATOR_IMAGE=apexload-generator:local` in the environment.
5. Do not run Go builds, tests or vets on the machine while scenarios are running: they freeze the Docker VM for 2 to 3 s.

### What was run

Reduced profile unless stated: 120 s runs, 4 groups of 5 VUsers, fault 30 s after start; three repetitions per scenario and policy, ten for B3, D2, E2 and G1. Results: the report, section 4.

| Group | Scenarios |
|---|---|
| A baseline | A1 cold start, A2 30 min idle, A3 no-failover baseline, A4 follower reads and writes, A5 follower restarts |
| B leader crash | B1 idle, B2 just after start, B3 steady state, B3L late in the run, B4 during a stage ramp, B5 and B6 during start, B7 during a VUser adjustment, B8 during a stop, B9 and B10 during archive collection and finalization, B13 three concurrent runs |
| C graceful | C1 SIGTERM, C2 rolling update, C3 forced recreate, C4 deployment lease |
| D pause | D1 15 s, D2 35 s, D3 120 s, D4 successor paused mid-adoption |
| E partition and latency | E1 leader loses PostgreSQL, E2 leader loses all generators, E3 and E3T one generator, E5 follower loses PostgreSQL, E6 series (latency on the leader's database link), E6F (on a follower's), E7 series (packet loss), E8 flapping link, E9 leader loses Redis |
| F data services | F1 PostgreSQL down 15 s, F1T the same timed to cover two renewals, F2 down 45 s, F3 fast restart, F4 connection slots exhausted, F5 lease row locked, F6 backends terminated, F7 Redis down 60 s, F8 Redis flushed, F10 both down |
| G compound | G1, G1m, G1b, G1c, G2 second failover around adoption, G3 and G4 all controllers down, G5 and G5N leader and generator together, G6 chaos loop, G7 old leader returns, G8 three failovers |
| H generators | H0 and H0T generator killed under a live leader, H1 and H2 generator killed or restarted in the gap, H4 mixed generator images |
| J side effects | J2 idempotent create and `apexctl` exit code, J5, J5a, J5c, J5e webhooks, J8 demand gauge |
| K configuration | K1 SQLite refused, K2 no wrapping key, K3 mismatched keys, K5 shared controller ID |
| L long and large | L1 scale profile (B3, G1 at 800 VUsers), L2 two-hour soak, L3 the existing Go soak test against a lab PostgreSQL |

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

4. **Versions of F1T (20:34 to 22:03 UTC).** The first version retried the start of a test that its own refused start had already left FAILED; its repetitions are discarded (`docs/qa/ha-audit/.discarded-overload/f1t-first-version/`). The second created a new test per attempt and is sound in what it recorded, but did not verify the outage against the lease row and worded its failure from the wrong starting time; its six repetitions are kept as `evidence/F1T/<policy>/rep-4` to `rep-6`, with a note in each `meta.json`. The third version produced `rep-1` to `rep-3` and, as a late check of the final code, `rep-7`.

5. **Soak attempts.** Four. The first stopped after 54 minutes on an artefact of the lab's edge (DNS-based server state; the edge now uses fixed addresses) and is INVALID. The second stopped after 68 minutes at the first run that could not be started; it is kept as `evidence/L2/continue/rep-1.ended-early-68min/` and counted, because what stopped it is defect HA-20. The third was aborted after 54 minutes when the Docker daemon stalled and a call timed out (INVALID). The fourth ran the full two hours with 47 of 47 runs completed; one 8.3 s lab stall, just over the 8 s limit, makes it INVALID by rule, and its outcomes are reported for information.

### Lab facts worth knowing

- The owner approved raising Docker Desktop from 8 to 10 CPUs for the scale run. It was not needed (a scale stack uses under 2 CPUs), so Docker Desktop was never changed or restarted, and the owner's own containers were not touched.
- Late in the day the Docker VM froze for 8 to 10 s several times (21:07 to 21:52 UTC), with only a few lab instances running. Running two scale stacks at once made it worse. One scale stack at a time, and at most four reduced-profile instances beside it, was stable.
- Stack start to one admitted leader: about 9 s. One repetition: about 200 s.
- A run with N groups uses N generators (one group per generator at this size). Generator-loss tolerance needs a spare generator that is not in the run, so those scenarios use 3 groups.
- Adoption itself takes about 20 ms after the lease is acquired. A kill cannot be timed into it; G1m slows the standbys' generator links to widen the window.
- A live leader reacts to a lost generator within about 300 ms.
- The generators' epoch always lapses about 2 s before the leader's own lease deadline, so a deposed leader's Stop is rejected ("execution generation session has expired").

## Claims under test

Evidence and wording are in the report, section 3. Verdicts only here.

| ID | Claim (short) | Verdict |
|---|---|---|
| C1 | One leader; TTL 30 s, renew 10 s | Confirmed |
| C2 | HA refuses to start without `APEXLOAD_STORE=postgres` | Confirmed |
| C3 | Followers serve reads, execution writes get 503, scheduler idle | Confirmed for run mutations |
| C4 | Recovery order, admission closed until recovered | Partially confirmed |
| C5 | Step down after 30 s of failed renewals or lease loss | Partially confirmed |
| C6 | Generation fencing on every generator call | Partially confirmed (HA-06, HA-12) |
| C7 | Fail policy: load stops within 30 s, run FAILED | Confirmed |
| C8 | Continue policy: orphan up to 45 s, adopt in one claim | Confirmed, with exceptions (HA-03, HA-05, HA-07, HA-20) |
| C9 | Measured: no load drop, 24–32 s unobserved, archive within 0.2% | Confirmed, numbers restated |
| C10 | Adoption token saved before any generator sees it | Confirmed |
| C11 | Adoption needs Postgres and a wrapping key | Confirmed for a missing key (HA-05 for a wrong one) |
| C12 | SIGTERM hands off and releases the lease at once | Confirmed, with a timing note |
| C13 | Unadoptable runs end FAILED once generators prove stopped; admin attestation | Partially confirmed (false for continue-policy runs, HA-07) |
| C14 | Postgres down: readiness 503, liveness healthy, step-down, self-recovery | Partially confirmed (HA-20) |
| C15 | Redis-only outage: lease holds, runs continue | Partially confirmed (HA-08, HA-09) |
| C16 | Controller–generator partition: generator stops and writes a durable fence | Confirmed |
| C17 | Tolerated generator loss, except while leaderless | Partially confirmed (HA-17) |
| C18 | Only the leader publishes KEDA demand; stale demand expires | Confirmed for the gauge |
| C19 | Root-cause jobs: 2 per controller, 5-minute lease, takeover, late results rejected | Unverified |
| C20 | Supervision deadman 30–60 s TTL, renewed every 10 s | Unverified in the lab |
| C21 | Report has Controller-failover and Completeness sections | Partially confirmed (HA-02) |
| C22 | Archive finalization intent retried; orphan archives recovered | Unverified |
| C23 | Deployment lease blocks starts except its own smoke run | Partially confirmed |
| C24 | CI idempotency key; exit code 3 for transport errors | Confirmed |
| C25 | The lease generation only ever rises | Confirmed |
| C26 | Controllers starting together do not race on the schema | Confirmed |
| C27 | A leader frozen past the TTL cannot act when it wakes | Confirmed |
| C28 | An idle installation keeps one leader | Confirmed |

## Closed and deferred

Closed: every phase above; every claim has a verdict; every defect has a severity, evidence and a proposed fix in the report, section 5.

Deferred, each with its reason in the report (section 4 "Blocked or not built" and section 7):

- Scenarios I1 and I2 (clock offsets), J3 (dashboard), J7 (object store), K4 (mixed controller builds): blocked in Docker.
- Scenarios J1, J4, J6, B11, B12, H3, H5, H6: not built.
- The smoke-run exception of the deployment lease (C23): needs a CI identity.
- Everything in the report's section 7: needs AKS or several nodes.
- Defects found by reading and not exercised (HA-09, HA-10, HA-12) and risks R-02, R-03, R-06, R-10, R-12 to R-14: no lab evidence either way.
- No production code was changed. Fixes are proposals only.

## Follow-up after the merge (2026-11-27)

Two steps, both on branch `audit/ha-failover-followup-2026-11-27`.

**1. From the stored evidence** (no lab run). R-20 and an E2 note under HA-20 were added. One review round found three wrong timings and a wrong cause in the first draft (measured from the `terminal` mark); fixed and re-checked.

**2. Follow-up lab run** (2026-11-28, 02:17 to 02:39 UTC). Two new scenarios, three repetitions per policy each, four lab instances side by side, all twelve valid, lab taken down afterwards:

| Scenario | What it adds to E2 | Result |
|---|---|---|
| E2S | A start request every 10 s from the moment the links are restored | FAIL 6 of 6 (it fails today): 93 starts refused (91 with 500, test left FAILED; 2 with 409, test left QUEUED), first accepted 164.4 to 166.3 s after the links were restored |
| E2W | No start request until the leader's term has changed | PASS 6 of 6: the leader releases its term by itself; lease taken again one generation higher 163.2 to 164.1 s after the links were restored |

- Outcome: HA-20 has a second, confirmed trigger (a cut between the leader and its generators). R-20 is answered for E2: the finalization row is published and removed about 155 to 162 s after the links are restored; it is not leaked. Report sections 4 ("Follow-up run after the merge"), 5 (HA-20), 6 (R-20) and 9.
- These twelve repetitions are not in the report's counts of 433 repetitions and 79 scenarios.
- They were recorded with tooling `11c9a2a0`. Afterwards one line of `scenarios.py` was corrected: the `owner` field of the scenario's notes read the wrong key and is empty in these twelve `meta.json` files. Nothing is judged from it; the lease owner is in the timeline.
- By the code, the store refuses the idle-term release while there is a finalization row, or a collection intent that is neither resolved nor exhausted (`pkg/storage/sqlite_idle_execution_lease.go:21-30`).
- Lab fact: the `terminal` mark is the moment the runner first saw a terminal state, after the scenario's fault function has returned. It lags the run's `ended_at` by 10 s or more in at least one policy of E2, E3, B5, B6, D3, C2 and G6 (up to 81 s; in E2 because the fault function sleeps 100 s before it returns) and by about 140 s in the scale run of B3 under the continue policy. Use `raw/final_test.json` `ended_at` for when a run ended. `leader_loss` is a good time for the start of a cut, but `leader_loss` plus the scenario's sleep is not the restoration: in E2 the cut command takes 14 to 21 s to return. Use the `"fault":"heal"` event.
- Still open: a cut shorter than the generators' epoch, other points of the one-minute archive cadence, and why B6 under the fail policy ended with a finalization row.
