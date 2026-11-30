# HA leadership and failover audit

Date: 2026-11-27. Branch: `audit/ha-failover-2026-11-27`. Code under audit: `origin/main` at `3e7ff14eb`.
Scope: controller execution leadership, failover, run adoption and generator fencing, tested by code reading and in a Docker Desktop lab.
This audit changes no production code. It does not qualify node, zone, storage or managed-database failure; section 7 lists what still needs AKS.
Added after the merge: risk R-20 and the generator-partition part of defect HA-20, first from the stored evidence and then from twelve further lab repetitions (E2S and E2W; section 4, "Follow-up run after the merge"). Those twelve are not in the counts of 433 repetitions and 79 scenarios used below.

Every statement below is one of three kinds:

- **observed**: seen in the lab; the evidence path is given (paths under `docs/qa/ha-audit/evidence/` are shortened to `evidence/…`).
- **code**: read in the source; `file:line` is given.
- **hypothesis**: a likely explanation that was not proven.

## 1. Executive summary

**Verdict.** Leadership is safe: there were never two leaders. It is not
always available (HA-19, HA-05, HA-20). After a controller failure, the default
fail policy does what the deck says. The continue policy kept load running
through every controller crash, pause and restart for which a successor with
the same wrapping key was available inside the grace, once the run was past
its start-up, but it is **not yet ready to be relied on without conditions**: eight S2 defects were found, most of them at its edges. Two need no
controller failure at all: a 15 s database outage can fail running tests and
leave the leader refusing new ones (HA-20), and one controller with a slow
database link can take the lease from a healthy leader (HA-19).

What held, in 433 valid repetitions of 79 scenarios *(observed)*:

- Never two admitted leaders in one sample, never a lease generation going backwards, never a generator accepting an older leader, never a follower accepting a run operation. No S1 defect.
- Fail policy: load stopped 16 to 28 s after the leader was lost in all 88 repetitions; the run ended FAILED.
- Continue policy, one leader crash with standbys running: 37 of 37 runs completed, no second without load, 15 to 29 s unobserved (median 28 s), archive within 0.04% of what the target received.
- Continue-policy runs also survived a second and a third failover, a leader paused for two minutes, a 45 s PostgreSQL outage (but see HA-20 for a 15 s one), a Redis outage, every controller down for 20 s, rolling restarts, and a ten-minute chaos loop that killed a random controller every 15 to 45 s.

What did not hold:

| # | Finding | Why it matters |
|---|---|---|
| 1 | **HA-20 (S2).** A PostgreSQL outage of 15 s that covers two lease renewals stops the running test every time under the fail policy and fails it in 5 of 7 under the continue policy, without any controller failing. Where the leader keeps its lease it then answers every start with 500 and leaves the test FAILED, for 17 s to two minutes, and in one repetition for as long as it was watched (7 minutes). A cut of about two minutes between the leader and its generators ends the same way: for 2 min 45 s after the links return no test can be started, and an attempt leaves its test FAILED (91 of 93; E2S, run after the merge). | A database blip shorter than the lease is the most ordinary fault there is. The deck says 30 s is safe. By the code anything over 10 s can do this; 15 s was tested. |
| 2 | **HA-19 (S2).** A controller with a slow link to PostgreSQL (2.5 s each way or more in the lab) holds the lease row's lock; the healthy leader behind it cannot renew and steps down. | One degraded replica destabilises leadership for all three. A fail-policy run ends when its leader loses the lease this way (seen with a locked lease row; the slow-link series itself ran the continue policy). |
| 3 | **HA-07 with HA-03 (S2).** If a generator dies during the failover gap, a continue-policy run stays STOPPING (for the 12 to 13 minutes watched, 9 of 9), the documented admin attestation is refused with 409, and the takeover itself is delayed by 15 s. | The documented way to close such a run does not work. The combined loss of a controller and a generator is what a node failure looks like. |
| 4 | **HA-05 (S2).** With a different wrapping key on every controller, none finishes recovery while a continue-policy run is waiting: nobody was admitted in the 19 minutes watched. | A key mismatch stops the whole installation from executing anything. (A single wrong replica was not tested.) |
| 5 | **HA-17 (S2).** "Tolerate generator loss" moves the load to a spare, and the run then ends FAILED at the archive stage because the dead generator cannot deliver its manifest. | The feature's outcome is the opposite of its name whenever the generator really died. |
| 6 | **HA-02 (S3).** The report's Controller-failover gap is wrong by the age of the run (57 s reported for 28 s; 146 s in one report of a 120 s run) or missing. | The one number an analyst would use to judge a failover cannot be trusted. |
| 7 | **HA-BUILD-1 (S2, release).** Neither container image builds from `main`. | Found before the lab could start. |

**Claims.** Of the deck's 24 claims: 12 confirmed, 9 partially confirmed, 3
unverified, none refuted outright (C13 is false for continue-policy runs, see
HA-07). Four claims added by the audit are confirmed. Section 8 gives
replacement wording for 20 statements.

**Defects.** 21 in all: S1 none, S2 eight (HA-03, HA-04, HA-05, HA-07, HA-17,
HA-19, HA-20, HA-BUILD-1), S3 nine, S4 four. Six have a failing Go regression test;
seven more have a lab scenario that fails today. The remaining eight are S3 and S4 items with no failing behaviour to pin in a test: missing features, a log level, behaviour that is harmless today, or code that was read and not exercised.

**Is continue ready?** For planned restarts and a single controller crash on a
healthy installation, for a run that is past its start-up: yes, the evidence is
consistent. As a general promise:
not until HA-20, HA-19, HA-07, HA-03 and HA-05 are fixed, because each turns
an ordinary fault (a short database outage, a slow database link, a lost
generator, a wrong key) into a run that is lost or cannot be closed. None of this was tested on
Kubernetes (section 7).

**Not tested:** Kubernetes and node failure, clock skew between hosts, object-store failure at finalize, mixed controller builds, the dashboard's reconnect behaviour, scheduled runs, RCA jobs and recorder sessions across a failover. Section 4 lists each with its reason.

## 2. Environment and method

| Item | Value |
|---|---|
| Host | macOS 27.2 (arm64), 14 CPUs, 48 GB |
| Docker Desktop | Engine 29.9.3, Compose v5.7.0, 8 CPUs and 15.6 GiB throughout |
| Images under test | controller and generator built from `3e7ff14eb` with the repository Dockerfiles. The build context needed a lab-only ignore file, because neither image builds from `main` as it stands (HA-BUILD-1). |
| Supporting images | `postgres:16-alpine`, `redis:7-alpine`, `ghcr.io/shopify/toxiproxy:2.12.0`, `haproxy:3.0-alpine`, `python:3.12-alpine` |
| Topology | 3 controllers (HA on, PostgreSQL store, shared archive volume), 4 generators, 1 PostgreSQL, 1 Redis, one toxiproxy per controller on that controller's links to PostgreSQL, Redis and each generator, an HAProxy edge that mirrors the leader-only path list of `deployments/k8s/onprem/controller-ingress.yaml`, a counting HTTP target and a webhook sink |
| Mode | `APEXLOAD_ENV=development`: no mTLS, no production authentication. Security posture is out of scope. |
| Load profile | Reduced: 120 s runs, 4 groups of 5 VUsers (80 requests/s in total), fault 30 s after start. Scenarios that need more time say so in their row. |
| Lab files | `deployments/docker/ha-lab/` and `scripts/ha-lab/`; how to run them is in `deployments/docker/ha-lab/README.md` |

**Oracles.** The target counts every request per second and per generator
address; it knows nothing about controllers, so it is the ground truth for
"did load continue". A host-side observer records once a second: the lease row
(read through its own database session), each controller's liveness, readiness,
execution-readiness and a write probe, each generator's persisted epoch, the
edge's routing, and each controller's view of the run. `check_invariants.py`
turns one repetition's evidence into verdicts for thirteen invariants:

| ID | Invariant |
|---|---|
| I1 | At most one admitted leader; lease generation never goes backwards; one owner per generation |
| I2 | No generator ever holds a generation above the lease row's, or accepts an older one |
| I3 | A follower never accepts an execution write |
| I4 | Where load should continue: no second without requests, no dip below half the baseline for 5 s, no generator lost |
| I5 | Where load should stop: it stops within the bound (42 s for a dead leader) |
| I6 | The archive's request count matches what the target received, within 1% |
| I7 | The report's Controller-failover record matches what the observer saw (gap within 10 s) |
| I8 | Side effects (webhooks) happen exactly as often as expected |
| I9 | Nothing is left open: no run in a non-terminal state, no orphaned lease or reservation rows |
| I10 | The edge sends leader-only routes to the admitted leader only |
| I11 | Liveness stays healthy and no controller restarts; readiness follows the dependency |
| I12 | After the faults are healed there is one admitted leader, and it stays |
| I13 | Only the admitted leader exports fleet demand |

A repetition is PASS, FAIL, INCONCLUSIVE (required evidence missing) or INVALID
(the lab itself misbehaved; rerun, never counted). The checker has 66 unit tests,
each of which shows a rule failing on the violation it exists to catch
(`make ha-lab-test`), and every fault primitive verifies its own effect before
the scenario continues (the toxic is listed and the link really fails, the
container really is paused, the lock really is held).

**Repetitions.** Three per scenario and policy as a rule; ten for the headline
scenarios B3, D2, E2 and G1; one or two for a few long or single-shot
scenarios (the matrix gives the count in every row). Both the `fail` and the `continue` policy unless the
scenario only makes sense for one.

## 3. Claim verification

Verdicts: **Confirmed**, **Partially confirmed** (the statement holds in the
common case and is wrong or incomplete in a way that matters), **Refuted**,
**Unverified** (no lab evidence; code reading only). C1 to C24 are the deck's
claims; C25 to C28 were added during the audit.

| ID | Claim | Verdict | Code | Lab |
|---|---|---|---|---|
| C1 | One execution leader at a time; only the lease holder runs tests. TTL 30 s, renewed every 10 s. | Confirmed | One conditional upsert judged by the database clock; generation +1 per owner change (`pkg/storage/sqlite_schedules.go:1612-1669`). Constants at `pkg/api/execution_leadership.go:24-25`. | 433 valid repetitions, 106 589 one-second samples: never two admitted controllers in one sample, generation never backwards, never two owners for one generation. (I1 also carries a "this fault must not move the lease" expectation for some scenarios; that part fails in F1T, which is HA-20, not a second leader.) No generator ever held a generation the lease row had not reached (I2). |
| C2 | HA refuses to start unless `APEXLOAD_STORE=postgres`. | Confirmed | `cmd/controller/main.go:426` | An HA controller pointed at SQLite exits non-zero and names `APEXLOAD_STORE=postgres` (`evidence/K1/fail/`). Only PostgreSQL is checked (R-15). |
| C3 | Followers serve reads and the dashboard; execution writes return 503; the scheduler is idle on followers. | Confirmed for run mutations | `requireExecutionLeader` in each handler (`pkg/api/handlers.go:37-43`). Followers do accept schedule and timeslot edits, settings, RCA job creation and deployment-lease writes (static item 5, one reviewer's lead). | 162 438 follower write probes across the matrix, none accepted (I3). Reads 200, stop, scale and create 503 (`evidence/A4/`). Scheduler idleness was not exercised. The 503 is generic (HA-11). |
| C4 | A new leader goes recovering, refreshes drain and cordon, repairs recordings, reloads tests, reconciles provisioning and capacity, then is admitted; adopted runs resume first. | Partially confirmed | Order before admission matches, except that provisioning and orphan-capacity reconciliation run after admission (`pkg/api/server.go:870-872`) and the gate opens before adopted runs are resumed (`pkg/api/execution_leadership.go:403-409`, R-03). | The recovering state is visible: a lease holder that cannot finish recovery is never admitted (`evidence/K3/continue/`). The step order itself is not observable from outside. |
| C5 | A leader steps down when renewals fail for 30 s or the lease is lost. On loss, continue-policy runs are handed off, others are stopped, and `-active` is cleared. | Partially confirmed | Step-down is at the local deadline, 30 s after the last successful renewal was sent, enforced by a 1 s watchdog (`execution_leadership.go:241-262`). Handoff is marked only on graceful shutdown and recovery give-up; an involuntary loss goes to teardown and sends Stop to every run (HA-01). | Step-down on time in every pause, partition and outage scenario (D2, D3, E1, F2, F5). Continue-policy runs survive an involuntary loss because the generators reject the old leader's Stop, not because they were handed off (`evidence/E1/continue/`). Runs can also end without any step-down: two failed renewals are enough (HA-20). Generators stop a fail-policy run without waiting for a successor: the load stopped 26.6 to 27.5 s after PostgreSQL went away (`evidence/F2/fail/`). |
| C6 | The lease row holds owner, expiry and generation. Every generator call carries the leader's generation; generators honour the highest claim; work from an older leader is rejected. | Partially confirmed | True for the claim path (`pkg/distributed/generatorrpc/execution_epoch_manager.go:123-168`). Two RPCs are not fenced: `SetThroughputCap` (HA-06) and `AcknowledgeEvidence` (HA-12). | I2 holds in every repetition. A leader resumed after a 35 s or 120 s pause changed nothing: its Stop was rejected and the adopted run completed (`evidence/D2/continue/`, `evidence/D3/continue/`). |
| C7 | Fail policy (default): load stops within 30 s of the leader dying, and in-flight runs end FAILED. | Confirmed, with a timing note | Generators stop when their epoch lapses, about 2 s before the lease would (`pkg/api/distributed_epoch.go:117-133`). | In 88 fail-policy repetitions across the kill, pause, PostgreSQL-loss, locked-row and double-failover scenarios the target stopped receiving requests 15.8 to 27.9 s after the leader was lost (p50 25.6 s, p95 27.2 s); none reached 30 s (I5), and the other fail-policy rows of section 4 are in the same range. The run's row became FAILED 56.5 to 61.7 s after a SIGKILL (p50 57.7 s, n = 28), because that waits for a successor to be admitted and a 30 s settle (R-11). A leader stopped gracefully ends its run ABORTED, not FAILED (`evidence/C1/fail/`). |
| C8 | Continue policy: generators orphan and keep load for up to 45 s; the new leader adopts in one epoch claim and the run completes; if nothing adopts within the grace, generators stop. | Confirmed, with exceptions | 45 s grace (`pkg/api/run_adoption.go:44`); one claim per generator carries every run on it (`run_adoption.go:401`). The usable budget is 15 to 20 s after acquisition (R-05). | One SIGKILL with two standbys running: 37 of 37 continue-policy repetitions ended COMPLETE with every generator still sending (B3, B3L, B7, B13, G7, H4, J2, J5, J8, K5). In those scenarios a successor was admitted 26.7 to 30.8 s after the kill (p50 27.9 s, p95 28.8 s, n = 68 over both policies); over all single-kill scenarios the range is 22 to 31 s, depending on how long before the kill the lease had last been renewed. With no successor at all, generators stopped 68.5 to 70.4 s after the kill (the epoch lapse plus the 45 s grace) and the run ended FAILED (`evidence/G4/continue/`). Exceptions: HA-03, HA-05, HA-07, HA-20. |
| C9 | Measured with kill -9: load never dropped, 24 to 32 s went unobserved, and the archive matched a no-failover run within 0.2%. | Confirmed, numbers restated | n/a | Conditions: Docker lab, 120 s runs at 80 requests/s on 4 generators, leader killed with SIGKILL 30 s in, two standbys running, PostgreSQL store. **Load:** no second without requests in 37 of 37 repetitions; the lowest single second was 17% of baseline, the median lowest 89%. **Unobserved:** no controller's view of the run advanced for 15 to 29 s (p50 28 s, p95 29 s, n = 37). Other faults give other windows: 27 to 36 s when the leader is paused 35 s (D2), 46 to 47 s when PostgreSQL is down 45 s (F2), 48 to 53 s when PostgreSQL and Redis are down together (F10). **Archive:** the archive's request count was within 0.032% of what the target received in all 294 repetitions that produced an archive, failovers or not (median 0.0%). The reference is the target's own count, not a second run. The report's own gap figure is not usable (HA-02). |
| C10 | Each new adoption token is saved before any generator sees it, so a second failover mid-adoption is safe. | Confirmed | Seal, advance the run's generation in a term-fenced transaction, write the intent by compare-and-swap, then claim (`run_adoption.go:305, 335, 368, 401`). | A second failover while or just after the successor adopts: continue-policy runs ended COMPLETE in every valid repetition of G1 (10), G1m (5, generator links slowed to widen the window), G1b (3), G1c (3), G2 (3, successor killed as it took the lease), D4 (3, successor paused 35 s mid-adoption) and G8 (3, three failovers in one run). A chaos loop that killed a random controller every 15 to 45 s for 10 minutes ended COMPLETE with a matching archive, 2 of 2 (`evidence/G6/continue/`). |
| C11 | Adoption needs PostgreSQL and a wrapping key; otherwise launch preflight warns and the run behaves as fail. | Confirmed for a missing key | `run_adoption.go:305-314` | No key on any controller: preflight warns, the run stops and ends FAILED like a fail-policy run, 3 of 3 (`evidence/K2/continue/`). A key that is present but wrong is a different matter: HA-05. |
| C12 | Graceful shutdown hands continue-policy runs off and releases the lease immediately. | Confirmed, with a timing note | The lease is released after the stop pass (`pkg/api/server.go:2511-2541`); a standby notices on its next 10 s poll, there is no notification (static item 9). | SIGTERM to the leader mid-run: a standby was admitted 2.5 to 7.9 s later, the continue-policy run ended COMPLETE with no empty second, 3 of 3 (`evidence/C1/continue/`). A rolling restart of all three controllers and a forced recreate gave the same result (`evidence/C2/continue/`, `evidence/C3/continue/`). Under the fail policy the departing leader stops the run and it ends ABORTED, 9 of 9 (C1, C2, C3). |
| C13 | Runs no successor can adopt end FAILED once every generator proves it stopped; an audited admin attestation covers generators that are gone. | Partially confirmed | `pkg/api/interrupted_run_resolution.go:53-113` | True under the fail policy: attestation 200, run FAILED, 6 of 6 (`evidence/G5/fail/`, `evidence/G5N/fail/`). False for a continue-policy run whose generator died in the gap: STOPPING until the end of the watch, attestation 409, 9 of 9 (HA-07). |
| C14 | PostgreSQL down: readiness 503, liveness healthy, no restart cascade; the leader cannot renew, steps down after 30 s and tears down its runs; leadership resumes by itself. | Partially confirmed | Renewal errors keep the leader bit until the local deadline (static item 4). | Readiness was 503 on every controller for the whole outage; liveness stayed healthy and no controller restarted in any valid repetition of any scenario (I11). PostgreSQL down 15 s at a moment that misses two renewals in a row: nothing happened, 6 of 6 (`evidence/F1/`). The same 15 s timed to cover two renewals stopped the fail-policy run in every repetition and failed the continue-policy run in 5 of 7, and where the leader kept its lease it could start no test for 17 s to 7 minutes afterwards (HA-20, `evidence/F1T/`). Down 45 s: under the fail policy the generators stopped the load 26.6 to 27.5 s into the outage and the run ended FAILED; a leader was admitted again about 3 s after PostgreSQL returned (`evidence/F2/fail/`). Under the continue policy the run was not torn down: it kept its load through the outage, was adopted when PostgreSQL returned and ended COMPLETE, 3 of 3 (`evidence/F2/continue/`). A fast restart, 40 s of exhausted connection slots and terminated backends changed nothing (F3, F4, F6). |
| C15 | Redis-only outage: the lease holds and runs continue; Redis relays hub messages to other replicas. | Partially confirmed | Redis is not on the lease path (static item 12). | Lease held and runs completed with no dip in every Redis scenario (F7 stop 60 s, F8 restart with FLUSHALL, E9 leader cut off from Redis). But every replica's readiness was 503 for the whole outage (HA-08), and keyed mutations fail closed (HA-09, code only). The relay was not exercised. |
| C16 | Controller–generator partition: the generator stops the run when its leases lapse and writes a durable fence; continue-policy runs orphan first. | Confirmed | Static item 10 | Leader cut off from every generator, PostgreSQL still reachable: under the fail policy the load stopped 24.2 to 26.3 s after the cut; under the continue policy 69.1 to 71.3 s after it, the orphan grace having run out; the run ended FAILED in 20 of 20 (`evidence/E2/`). Once the links are back the leader cannot start a test for another 2 min 45 s (HA-20, follow-up run). The generators logged `generator_execution_epoch_expired` and `generator_run_adoption_timeout`. One generator cut off from a live leader: 40.0 to 40.8 s (fail) and 67.4 to 70.9 s (continue) (`evidence/E3/`). The durable fence is from the code only. |
| C17 | Generator lost mid-run with "Tolerate generator loss": the pod is fenced and its shards move, except when it was lost while no leader existed. | Partially confirmed | `pkg/api/run_evacuation_*.go` | The shards do move: after a generator was lost under a live leader, a spare took over its share 80 to 95 s after a kill and 120 to 135 s after a link cut, and load returned to 98 to 100% of baseline. But when the generator had been killed the run then ended FAILED at the archive stage, 6 of 6 (HA-17, `evidence/H0T/`); when it had only been cut off for a while the run ended COMPLETE, 6 of 6 (`evidence/E3T/`). The exception holds: a generator lost together with the leader fails the run, 3 of 3 under the fail policy (`evidence/G5/fail/`). Under the continue policy the same double loss left the run STOPPING, 3 of 3 (HA-07, `evidence/G5/continue/`). |
| C18 | Only the leader publishes KEDA fleet demand, and stale demand expires. | Confirmed for the gauge | Exported only by the admitted leader, valid for 30 s or until the local lease deadline (static item 11). | The demand gauge appeared on the admitted leader only, in every repetition and across a failover (I13; `evidence/J8/continue/`). Expiry and KEDA's reaction were not exercised. |
| C19 | Root-cause jobs: at most 2 per controller, 5-minute lease, taken over if the leader fails, late results rejected. | Unverified | Takeover is by lease expiry, so 200 to 300 s after the leader dies, not at failover (static item 11, one reviewer's lead). | Not exercised. |
| C20 | The supervision deadman lease is 30 to 60 s, renewed every 10 s; capacity is reserved before supervision starts. | Unverified in the lab | 60 s default, 30 to 60 allowed (`cmd/controller/main.go:544-561`). At 30 s the deadman can fire before the epoch lapses (R-06). | The lab ran the 60 s default only. No supervision expiry was logged in any leader-loss repetition. |
| C21 | Run reports contain a Controller-failover section and a Completeness section; partial results are never labelled complete. | Partially confirmed | `pkg/api/run_adoption.go:947-1011` | Both sections are there. Failed runs were labelled incomplete in every repetition. The failover section's gap is wrong or missing (HA-02). Completeness does not take the failover into account: adopted runs with a 28 s unobserved window were labelled complete at 95 to 100% in 19 repetitions; their archives did match the target. |
| C22 | Blob or archive failure at finalize: the archive stays local behind a durable finalization intent and is retried; the leader recovers orphaned local archives on startup. | Unverified | Recovery is a 1-minute leader-only loop, not a start-up pass (static item 11). | Object-store failure is blocked (filesystem backend). A leader killed after the load had finished, while archives were being collected or finalized: the successor finished the job and the archive matched the target in 12 of 12; the run ended COMPLETE under the continue policy (6 of 6) and FAILED under the fail policy (6 of 6), although its load had run to the end (`evidence/B9/`, `evidence/B10/`). |
| C23 | A deployment lease blocks new test starts during an upgrade, except that deployment's own smoke run. | Partially confirmed | The start is saved only if no deployment lease is held, in the same transaction (`pkg/api/deployment_lease_fence.go:14-16, 94`); the lease cannot be taken while tests are active (`pkg/api/handlers_deployment_lease.go:93`). | The lease blocked starts before and after a failover, 3 of 3 (`evidence/C4/fail/`). The smoke-run exception needs a CI identity the lab does not have. |
| C24 | CI submissions are idempotent by `Idempotency-Key`; a polling or transport error never aborts the run; exit code 3 means controller or transport error. | Confirmed | `pkg/api/middleware.go:509-546` | A keyed create retried across a failover produced one run, and `apexctl` exited 3 on a transport error while the run went on to COMPLETE, 3 of 3 (`evidence/J2/continue/`; that scenario fails only on I7, HA-02). |
| C25 | The lease generation only ever rises and never restarts. | Confirmed | Release keeps the row and expires it (`sqlite_schedules.go:1684`). | The generation never went backwards and never repeated under a new owner in any repetition, including full restarts of all controllers (G3, G4) and the chaos loop. |
| C26 | Controllers starting together on an empty database do not race on the schema. | Confirmed | Session advisory lock (`pkg/storage/postgres_initialization.go:16, 65`). | One controller applied the schema, two waited, one leader about 9 s after start, 3 of 3 (`evidence/A1/fail/`). |
| C27 | A leader frozen past the TTL cannot act when it wakes. | Confirmed | Every gate compares the monotonic clock with the local deadline (static item 4). | Leader paused for 35 s (10 repetitions per policy) and for 120 s (3 per policy), then resumed: I1 and I2 hold in all 26. The woken leader's Stop was rejected by the generators; the adopted continue-policy runs ended COMPLETE and the fail-policy runs had already been stopped (`evidence/D2/`, `evidence/D3/`). |
| C28 | An idle installation keeps one leader. | Confirmed | n/a | 30 minutes idle: one holder, one generation, no restart (`evidence/A2/fail/`). |

## 4. Scenario results

One row per scenario and policy. **Result** counts the repetitions in which
every invariant held, so a row can read FAIL while every run in it completed:
B3 under the continue policy is FAIL (0/10) because the report's gap figure was
wrong in all ten (I7, HA-02); its runs are COMPLETE×10 with no dip. FLAKY means
the repetitions disagreed. Times are p50 (min–max, p95) in seconds; "Takeover"
is from the fault to an admitted successor; "Lowest load" is the worst single
second as a fraction of baseline; "Archive vs target" is the absolute
difference in request counts. "Not counted" lists attempts set aside as
INVALID because the lab froze, and rerun.

| ID | Scenario | Policy | Reps | Result | Final status | Takeover s | Unobserved s | Lowest load | Stop delay s | Archive vs target | Failed invariants | Not counted |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| A1 | Cold start of three controllers on an empty database | fail | 3 | PASS (3/3) | -×3 | - | - | - | - | - | - | - |
| A2 | Idle: no leadership flapping, generation unchanged | fail | 1 | PASS (1/1) | -×1 | - | - | - | - | - | - | - |
| A3 | No-failover baseline run | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 (2.0–3.0, p95 2.9) | 0.78 (0.28–0.91, p95 0.9) | - | 0.0% | - | - |
| A3 | No-failover baseline run | fail | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 (1.0–2.0, p95 2.0) | 0.9 (0.82–0.91, p95 0.91) | - | 0.01% (0.0–0.02, p95 0.02) | - | - |
| A4 | Followers serve reads and refuse execution writes | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 (1.0–2.0, p95 2.0) | 0.88 (0.86–0.91, p95 0.91) | - | 0.0% | - | 1 invalid (lab overloaded) |
| A5 | Rolling restart of followers during a run | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 (2.0–3.0, p95 2.9) | 0.93 (0.41–0.93, p95 0.93) | - | 0.0% | - | - |
| B1 | Leader SIGKILL while idle | fail | 3 | PASS (3/3) | -×3 | 23.2 (23.1–24.2, p95 24.1) | - | - | - | - | - | - |
| B2 | Leader SIGKILL right after start (ramp, checkpoint just armed) | continue | 3 | FLAKY (2/3) | COMPLETE×3 | 28.0 (27.5–28.6, p95 28.54) | 18.0 (2.0–19.0, p95 18.9) | 0.88 (0.86–0.91, p95 0.91) | 122.8 (122.8–123.3, p95 123.25) | 0.0% | I7×1 | - |
| B2 | Leader SIGKILL right after start (ramp, checkpoint just armed) | fail | 3 | PASS (3/3) | FAILED×3 | 27.7 (27.7–27.8, p95 27.79) | 0.0 | 0.0 | 25.4 (24.6–25.4, p95 25.4) | 0.0% | - | - |
| B3 | Leader SIGKILL in steady state | continue | 10 | FAIL (0/10) | COMPLETE×10 | 27.7 (27.0–28.8, p95 28.48) | 28.0 (15.0–29.0, p95 28.55) | 0.89 (0.2–0.94, p95 0.94) | 92.95 (92.5–93.4, p95 93.31) | 0.0% (0.0–0.03, p95 0.02) | I7×10 | 3 invalid (lab overloaded) |
| B3 | Leader SIGKILL in steady state | fail | 10 | PASS (10/10) | FAILED×10 | 27.8 (26.9–30.8, p95 29.94) | 1.0 | 0.0 | 25.5 (24.0–26.0, p95 25.86) | 0.0% | - | 2 invalid (lab overloaded) |
| B3L | Leader SIGKILL late in the run (does the reported gap track the real one?) | continue | 3 | FAIL (0/3) | COMPLETE×3 | 28.0 (27.9–28.9, p95 28.81) | 29.0 (28.0–29.0, p95 29.0) | 0.59 (0.4–0.9, p95 0.87) | 92.7 (92.5–93.2, p95 93.15) | 0.0% | I7×3 | - |
| B4 | Leader SIGKILL during a controller-driven stage ramp | continue | 3 | FAIL (0/3) | COMPLETE×3 | 22.9 (22.0–22.9, p95 22.9) | 23.0 (23.0–24.0, p95 23.9) | 0.9 (0.83–1.0, p95 0.99) | 97.7 (97.5–97.9, p95 97.88) | 0.0% | I7×3 | 3 invalid (lab overloaded) |
| B4 | Leader SIGKILL during a controller-driven stage ramp | fail | 3 | PASS (3/3) | FAILED×3 | 22.8 (22.8–22.9, p95 22.89) | 3.0 | 0.0 | 20.6 (20.2–20.9, p95 20.87) | 0.0% | - | 1 invalid (lab overloaded) |
| B5 | Leader SIGKILL 0.15 s after the start request (staging / commit) | continue | 3 | PASS (3/3) | COMPLETE×2, FAILED×1 | 27.9 (27.7–28.8, p95 28.71) | 18.5 (18.0–19.0, p95 18.95) | 0.58 (0.57–0.59, p95 0.59) | 123.1 (123.0–123.2, p95 123.19) | - | - | - |
| B5 | Leader SIGKILL 0.15 s after the start request (staging / commit) | fail | 3 | PASS (3/3) | FAILED×3 | 27.8 (27.8–28.1, p95 28.07) | - | - | - | - | - | - |
| B6 | Leader SIGKILL 0.6 s after the start request (staging / commit) | continue | 3 | PASS (3/3) | COMPLETE×3 | 27.3 (27.3–27.4, p95 27.39) | 18.0 | 0.88 (0.46–0.89, p95 0.89) | 122.8 (122.6–122.8, p95 122.8) | - | - | 1 invalid (lab overloaded) |
| B6 | Leader SIGKILL 0.6 s after the start request (staging / commit) | fail | 3 | PASS (3/3) | FAILED×3 | 27.3 (27.3–27.4, p95 27.39) | 0.0 | 0.0 | 25.5 (25.0–26.0, p95 25.95) | - | - | - |
| B7 | VUser adjustment in flight when the leader dies | continue | 3 | FAIL (0/3) | COMPLETE×3 | 27.7 (27.7–28.0, p95 27.97) | 28.0 | 0.9 (0.9–1.0, p95 0.99) | 93.0 (92.4–93.0, p95 93.0) | 0.0% | I7×3 | - |
| B7 | VUser adjustment in flight when the leader dies | fail | 3 | PASS (3/3) | FAILED×3 | 27.8 (27.5–27.9, p95 27.89) | 1.0 | 0.0 | 25.0 (25.0–25.5, p95 25.45) | 0.0% | - | - |
| B8 | Stop in flight when the leader dies | continue | 3 | PASS (3/3) | ABORTED×3 | 27.7 (27.5–27.8, p95 27.79) | 1.0 | 0.0 | 0.6 (0.3–0.6, p95 0.6) | - | - | - |
| B8 | Stop in flight when the leader dies | fail | 3 | PASS (3/3) | FAILED×3 | 27.8 (26.8–28.2, p95 28.16) | 1.0 | 0.0 | 0.2 (0.2–0.6, p95 0.56) | - | - | 1 invalid (lab overloaded) |
| B9 | Leader SIGKILL 1.0 s after the run's duration (while generator archives are collected) | continue | 3 | PASS (3/3) | COMPLETE×3 | 26.3 (24.8–26.7, p95 26.66) | 27.0 (25.0–27.0, p95 27.0) | 0.9 (0.81–0.9, p95 0.9) | 1.8 (1.7–2.1, p95 2.07) | 0.0% | - | - |
| B9 | Leader SIGKILL 1.0 s after the run's duration (while generator archives are collected) | fail | 3 | PASS (3/3) | FAILED×3 | 26.9 (26.9–27.4, p95 27.35) | 2.0 | 0.9 (0.81–0.91, p95 0.91) | 1.8 (1.5–1.9, p95 1.89) | 0.0% | - | - |
| B10 | Leader SIGKILL 3.0 s after the run's duration (during archive finalization) | continue | 3 | PASS (3/3) | COMPLETE×3 | 25.1 (25.1–25.3, p95 25.28) | 26.0 (25.0–26.0, p95 26.0) | 0.85 (0.79–0.91, p95 0.91) | 0.1 (-0.4–0.4, p95 0.37) | 0.0% | - | 1 invalid (lab overloaded) |
| B10 | Leader SIGKILL 3.0 s after the run's duration (during archive finalization) | fail | 3 | PASS (3/3) | FAILED×3 | 24.8 (23.8–25.0, p95 24.98) | 2.0 | 0.89 (0.89–0.9, p95 0.9) | 0.0 (-0.2–0.4, p95 0.36) | 0.0% | - | - |
| B13 | Leader SIGKILL with three concurrent runs | continue | 3 | FAIL (0/3) | COMPLETE×3 | 27.9 (27.9–28.0, p95 27.99) | 28.0 | 0.92 (0.17–0.94, p95 0.94) | 93.3 (93.2–93.5, p95 93.48) | - | I7×3 | - |
| B13 | Leader SIGKILL with three concurrent runs | fail | 3 | PASS (3/3) | FAILED×3 | 27.9 (27.0–28.0, p95 27.99) | 1.0 (1.0–2.0, p95 1.9) | 0.0 | 25.6 (23.8–25.9, p95 25.87) | - | - | 1 invalid (lab overloaded) |
| C1 | Leader SIGTERM mid-run (graceful handoff) | continue | 3 | FAIL (0/3) | COMPLETE×3 | 7.8 (2.5–7.9, p95 7.89) | 8.0 (2.0–8.0, p95 8.0) | 0.85 (0.53–0.9, p95 0.9) | 92.6 (87.2–92.7, p95 92.69) | 0.0% | I7×3 | - |
| C1 | Leader SIGTERM mid-run (graceful handoff) | fail | 3 | PASS (3/3) | ABORTED×3 | 7.8 (6.1–7.8, p95 7.8) | 1.0 | 0.0 | 0.5 (0.3–0.9, p95 0.86) | 0.0% | - | - |
| C2 | Rolling update of all three controllers during one run | continue | 3 | FAIL (0/3) | COMPLETE×3 | 1.3 (0.7–1.4, p95 1.39) | 2.0 | 0.89 (0.88–0.91, p95 0.91) | 109.7 (108.2–110.4, p95 110.33) | 0.0% | I7×3 | 1 invalid (lab overloaded) |
| C2 | Rolling update of all three controllers during one run | fail | 3 | PASS (3/3) | ABORTED×3 | - | 2.0 (1.0–2.0, p95 2.0) | 0.0 | 0.8 (0.1–0.9, p95 0.89) | 0.0% | - | - |
| C3 | compose up --force-recreate of the controllers mid-run | continue | 3 | PASS (3/3) | COMPLETE×3 | 2.9 | 3.0 | 0.91 (0.91–0.94, p95 0.94) | 93.2 (92.9–93.2, p95 93.2) | 0.0% | - | 2 invalid (lab overloaded) |
| C3 | compose up --force-recreate of the controllers mid-run | fail | 3 | PASS (3/3) | ABORTED×3 | 3.8 | 1.0 (1.0–2.0, p95 1.9) | 0.0 | 0.4 (0.3–1.1, p95 1.03) | 0.0% | - | 1 invalid (lab overloaded) |
| C4 | Deployment lease blocks new starts, across a failover | fail | 3 | PASS (3/3) | COMPLETE×3 | 27.9 (27.8–28.9, p95 28.8) | 2.0 (1.0–2.0, p95 2.0) | - | -0.5 (-0.6–-0.3, p95 -0.32) | - | - | - |
| D1 | Leader paused 15 s (below the TTL), then resumed | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 15.0 | 0.89 (0.88–0.91, p95 0.91) | 93.3 (93.3–93.5, p95 93.48) | 0.0% | - | - |
| D1 | Leader paused 15 s (below the TTL), then resumed | fail | 3 | PASS (3/3) | COMPLETE×3 | - | 15.0 | 0.92 (0.86–0.93, p95 0.92) | 92.8 (92.6–92.9, p95 92.89) | 0.0% | - | - |
| D2 | Leader paused 35 s (just over the TTL), then resumed | continue | 10 | FLAKY (1/10) | COMPLETE×10 | 27.7 (27.3–28.6, p95 28.44) | 28.0 (27.0–36.0, p95 32.4) | 0.89 (0.01–0.91, p95 0.91) | 93.05 (92.5–93.3, p95 93.3) | 0.0% | I7×9 | 3 invalid (lab overloaded) |
| D2 | Leader paused 35 s (just over the TTL), then resumed | fail | 10 | PASS (10/10) | FAILED×10 | 27.9 (27.7–28.8, p95 28.66) | 1.0 (1.0–2.0, p95 1.55) | 0.0 | 25.6 (24.2–26.4, p95 26.36) | 0.0% | - | 1 invalid (lab overloaded) |
| D3 | Leader paused 120 s, run adopted, then resumed | continue | 3 | FAIL (0/3) | COMPLETE×3 | 28.0 (26.9–28.0, p95 28.0) | 28.0 (27.0–28.0, p95 28.0) | 0.85 (0.84–0.89, p95 0.88) | 172.8 (172.8–173.1, p95 173.07) | 0.0% | I7×3 | - |
| D3 | Leader paused 120 s, run adopted, then resumed | fail | 3 | PASS (3/3) | FAILED×3 | 27.9 (25.8–28.9, p95 28.8) | 1.0 | 0.0 | 25.4 (21.8–26.3, p95 26.21) | 0.0% | - | - |
| D4 | Successor paused 35 s in the middle of adoption | continue | 3 | PASS (3/3) | COMPLETE×3 | 63.3 (59.1–68.4, p95 67.89) | 34.0 (34.0–35.0, p95 34.9) | 0.82 (0.6–0.9, p95 0.89) | 172.7 (172.4–173.0, p95 172.97) | 0.0% | - | 1 invalid (lab overloaded) |
| D4 | Successor paused 35 s in the middle of adoption | fail | 3 | PASS (3/3) | FAILED×3 | 57.8 (26.9–58.8, p95 58.7) | 1.0 | 0.0 | 25.2 (23.6–25.3, p95 25.29) | 0.0% | - | - |
| E1 | Leader loses PostgreSQL only; generators stay reachable | continue | 3 | FAIL (0/3) | COMPLETE×3 | 28.8 (28.1–28.9, p95 28.89) | 29.0 (28.0–29.0, p95 29.0) | 0.88 (0.88–0.91, p95 0.91) | 93.1 (92.6–93.1, p95 93.1) | 0.0% | I7×3 | - |
| E1 | Leader loses PostgreSQL only; generators stay reachable | fail | 3 | PASS (3/3) | FAILED×3 | 27.9 (27.6–28.6, p95 28.53) | 1.0 (1.0–2.0, p95 1.9) | 0.0 | 26.9 (26.9–27.7, p95 27.62) | 0.0% | - | - |
| E2 | Leader loses every generator but keeps PostgreSQL | continue | 10 | PASS (10/10) | FAILED×10 | - | 1.0 (1.0–2.0, p95 2.0) | 0.0 | 70.5 (69.1–71.3, p95 71.16) | - | - | 1 invalid (lab overloaded) |
| E2 | Leader loses every generator but keeps PostgreSQL | fail | 10 | PASS (10/10) | FAILED×10 | - | 1.0 (1.0–4.0, p95 3.1) | 0.0 | 25.65 (24.2–26.3, p95 26.3) | - | - | 1 invalid (lab overloaded) |
| E3 | Leader loses one generator (no loss tolerance) | continue | 3 | FAIL (0/3) | FAILED×3 | - | 1.0 (1.0–2.0, p95 1.9) | 0.0 (0.0–0.12, p95 0.11) | 68.5 (67.4–70.9, p95 70.66) | - | I12×3 | - |
| E3 | Leader loses one generator (no loss tolerance) | fail | 3 | PASS (3/3) | FAILED×3 | - | 1.0 | 0.0 | 40.6 (40.0–40.8, p95 40.78) | - | - | - |
| E3T | Leader loses one generator (generator loss tolerated) | continue | 3 | FAIL (0/3) | COMPLETE×3 | - | 2.0 | 0.57 (0.55–0.63, p95 0.63) | 275.6 (275.6–275.7, p95 275.69) | - | I12×3 | - |
| E3T | Leader loses one generator (generator loss tolerated) | fail | 3 | FAIL (0/3) | COMPLETE×3 | - | 2.0 | 0.57 (0.52–0.58, p95 0.58) | 275.4 (275.3–275.4, p95 275.4) | - | I12×3 | - |
| E5 | Follower loses PostgreSQL | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 (1.0–2.0, p95 2.0) | 0.89 (0.89–0.94, p95 0.93) | 92.8 (92.7–93.4, p95 93.34) | 0.0% | - | - |
| E6F | PostgreSQL link of one follower slowed by 2.5 s each way (the leader must not notice) | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 15.0 (2.0–17.0, p95 16.8) | 0.9 (0.89–0.9, p95 0.9) | 93.4 (92.9–93.4, p95 93.4) | 0.0% | - | - |
| E6F | PostgreSQL link of one follower slowed by 2.5 s each way (the leader must not notice) | fail | 3 | PASS (3/3) | COMPLETE×3 | - | 1.0 (1.0–2.0, p95 1.9) | 0.86 (0.85–0.88, p95 0.87) | 92.6 (92.5–92.6, p95 92.6) | 0.0% | - | - |
| E6-11s | Lease renewal slowed to about 11 s by latency on the leader's PostgreSQL link | continue | 2 | PASS (2/2) | COMPLETE×2 | - | 51.5 (49.0–54.0, p95 53.75) | 0.62 (0.34–0.9, p95 0.87) | 122.8 (122.4–123.2, p95 123.16) | - | - | - |
| E6-25s | Lease renewal slowed to about 25 s by latency on the leader's PostgreSQL link | continue | 3 | FAIL (0/3) | COMPLETE×3 | - | 41.0 (28.0–69.0, p95 66.2) | 0.85 (0.23–0.89, p95 0.88) | 122.6 (122.4–123.1, p95 123.05) | - | I12×3 | - |
| E6-31s | Lease renewal slowed to about 31 s by latency on the leader's PostgreSQL link | continue | 3 | FLAKY (1/3) | COMPLETE×2, FAILED×1 | - | 53.0 (28.0–71.0, p95 69.2) | 0.85 (0.0–0.9, p95 0.9) | 122.8 (55.0–123.3, p95 123.25) | - | I12×2 | - |
| E6-5s | Lease renewal slowed to about 5 s by latency on the leader's PostgreSQL link | continue | 2 | PASS (2/2) | COMPLETE×2 | - | 38.5 (38.0–39.0, p95 38.95) | 0.91 (0.9–0.91, p95 0.91) | 123.3 (123.2–123.4, p95 123.39) | - | - | - |
| E6-9s | Lease renewal slowed to about 9 s by latency on the leader's PostgreSQL link | continue | 2 | PASS (2/2) | COMPLETE×2 | - | 57.5 (57.0–58.0, p95 57.95) | 0.87 (0.8–0.94, p95 0.93) | 123.3 (123.1–123.5, p95 123.48) | - | - | - |
| E7-20 | 20% packet loss on the leader's PostgreSQL/Redis/generator interface | continue | 2 | PASS (2/2) | COMPLETE×2 | - | 9.0 (7.0–11.0, p95 10.8) | 0.84 (0.81–0.88, p95 0.87) | 93.0 (92.9–93.1, p95 93.09) | - | - | - |
| E7-5 | 5% packet loss on the leader's PostgreSQL/Redis/generator interface | continue | 2 | PASS (2/2) | COMPLETE×2 | - | 2.5 (2.0–3.0, p95 2.95) | 0.87 (0.81–0.93, p95 0.92) | 92.6 (92.4–92.8, p95 92.78) | - | - | - |
| E7-50 | 50% packet loss on the leader's PostgreSQL/Redis/generator interface | continue | 2 | PASS (2/2) | COMPLETE×1, FAILED×1 | - | 53.0 (46.0–60.0, p95 59.3) | 0.45 (0.0–0.9, p95 0.85) | 74.95 (57.1–92.8, p95 91.01) | - | - | - |
| E8 | Flapping PostgreSQL link on the leader (2 s down, 5 s up) | continue | 2 | PASS (2/2) | COMPLETE×2 | - | 4.0 | 0.88 (0.86–0.9, p95 0.9) | 152.65 (152.6–152.7, p95 152.69) | 0.0% | - | - |
| E9 | Leader loses Redis only | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 | 0.91 (0.84–0.91, p95 0.91) | 92.9 (92.7–93.3, p95 93.26) | 0.0% | - | - |
| F1 | PostgreSQL down 15 s (below the TTL) | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 17.0 (16.0–20.0, p95 19.7) | 0.89 (0.29–0.9, p95 0.9) | 92.8 (92.6–93.1, p95 93.07) | 0.0% (0.0–0.03, p95 0.03) | - | - |
| F1 | PostgreSQL down 15 s (below the TTL) | fail | 3 | PASS (3/3) | COMPLETE×3 | - | 17.0 (16.0–17.0, p95 17.0) | 0.85 (0.81–0.94, p95 0.93) | 92.8 (92.7–92.9, p95 92.89) | 0.0% | - | - |
| F1T | PostgreSQL down for exactly two lease renewals (15 s), lease kept | continue | 7 | FAIL (0/7) | COMPLETE×2, FAILED×5 | - | 16.0 (16.0–17.0, p95 17.0) | 0.89 (0.75–1.0, p95 1.0) | 68.1 (67.6–88.0, p95 87.82) | - | I1×7, OUT×5, RUN×5 | - |
| F1T | PostgreSQL down for exactly two lease renewals (15 s), lease kept | fail | 7 | FAIL (0/7) | FAILED×6, RUNNING×1 | - | 17.0 (16.0–17.0, p95 17.0) | 0.0 (0.0–0.36, p95 0.34) | 22.7 (22.5–23.2, p95 23.17) | - | I1×6, I4×5, I9×1, OUT×7, RUN×3 | 3 invalid (lab overloaded) |
| F2 | PostgreSQL down 45 s (over the TTL) | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 46.0 (46.0–47.0, p95 46.9) | 0.88 (0.81–0.89, p95 0.89) | 93.1 (92.9–93.2, p95 93.19) | 0.0% | - | - |
| F2 | PostgreSQL down 45 s (over the TTL) | fail | 3 | PASS (3/3) | FAILED×3 | 47.85 (47.8–47.9, p95 47.89) | 1.0 (1.0–47.0, p95 42.4) | 0.0 | 27.3 (26.6–27.5, p95 27.48) | 0.0% | - | - |
| F3 | PostgreSQL fast restart mid-run | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 (2.0–4.0, p95 3.8) | 0.82 (0.41–0.89, p95 0.88) | 93.2 (92.7–93.2, p95 93.2) | 0.0% | - | - |
| F3 | PostgreSQL fast restart mid-run | fail | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 | 0.9 (0.82–0.9, p95 0.9) | 93.2 (92.6–93.3, p95 93.29) | 0.0% | - | - |
| F4 | PostgreSQL connection slots exhausted for 40 s | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 | 0.88 (0.86–0.91, p95 0.91) | 93.3 (92.8–93.3, p95 93.3) | 0.0% | - | - |
| F5 | Lease row locked 40 s by an external session | continue | 3 | FLAKY (1/3) | COMPLETE×3 | 40.85 (40.8–40.9, p95 40.89) | 39.0 | 0.62 (0.45–0.9, p95 0.87) | 92.9 (92.4–93.3, p95 93.26) | 0.0% (0.0–0.01, p95 0.01) | I7×2 | - |
| F5 | Lease row locked 40 s by an external session | fail | 3 | PASS (3/3) | FAILED×3 | 40.7 (40.6–40.9, p95 40.88) | 1.0 (1.0–2.0, p95 1.9) | 0.0 | 26.4 (26.4–27.4, p95 27.3) | 0.0% | - | - |
| F6 | pg_terminate_backend on the leader's connections | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 (1.0–2.0, p95 2.0) | 0.91 (0.89–0.91, p95 0.91) | 92.8 (92.6–93.2, p95 93.16) | 0.0% (0.0–0.03, p95 0.03) | - | - |
| F7 | Redis down 60 s | continue | 3 | FAIL (0/3) | COMPLETE×3 | - | 2.0 (1.0–3.0, p95 2.9) | 0.91 (0.45–0.93, p95 0.92) | 92.9 (92.7–93.1, p95 93.08) | 0.0% | I11×3 | - |
| F7 | Redis down 60 s | fail | 3 | FAIL (0/3) | COMPLETE×3 | - | 2.0 (1.0–2.0, p95 2.0) | 0.9 (0.88–0.93, p95 0.92) | 93.0 (92.5–93.2, p95 93.18) | 0.0% | I11×3 | 1 invalid (lab overloaded) |
| F8 | Redis restarted with FLUSHALL | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 | 0.88 (0.85–0.89, p95 0.89) | 92.8 (92.7–93.3, p95 93.25) | 0.0% | - | - |
| F10 | PostgreSQL and Redis down together, restored in either order | continue | 2 | PASS (2/2) | COMPLETE×2 | - | 50.5 (48.0–53.0, p95 52.75) | 0.61 (0.39–0.84, p95 0.82) | 93.1 (92.8–93.4, p95 93.37) | 0.0% | - | 1 invalid (lab overloaded) |
| F10 | PostgreSQL and Redis down together, restored in either order | fail | 2 | PASS (2/2) | FAILED×2 | - | 27.5 (1.0–54.0, p95 51.35) | 0.0 | 27.45 (27.0–27.9, p95 27.85) | 0.0% | - | 1 invalid (lab overloaded) |
| G1 | Second failover while the successor is adopting | continue | 10 | FLAKY (9/10) | COMPLETE×10 | 28.0 (26.8–58.8, p95 58.35) | 30.0 (30.0–32.0, p95 31.55) | 0.86 (0.6–0.91, p95 0.91) | 152.6 (152.3–153.2, p95 153.16) | 0.0% (0.0–0.03, p95 0.02) | I7×1 | 6 invalid (lab overloaded) |
| G1 | Second failover while the successor is adopting | fail | 10 | PASS (10/10) | FAILED×10 | 58.25 (28.6–68.0, p95 63.9) | 1.0 (1.0–3.0, p95 2.1) | 0.0 | 25.35 (15.8–25.9, p95 25.86) | 0.0% | - | - |
| G1b | Second failover 3 s into the successor's term | continue | 3 | PASS (3/3) | COMPLETE×3 | 27.8 | 29.0 (28.0–29.0, p95 29.0) | 0.89 (0.89–0.9, p95 0.9) | 152.8 (152.6–153.0, p95 152.98) | 0.0% | - | - |
| G1b | Second failover 3 s into the successor's term | fail | 3 | PASS (3/3) | FAILED×3 | 27.8 (27.8–27.9, p95 27.89) | 1.0 | 0.0 | 25.5 (25.4–26.2, p95 26.13) | 0.0% | - | 1 invalid (lab overloaded) |
| G1c | Second failover 10 s into the successor's term | continue | 3 | PASS (3/3) | COMPLETE×3 | 27.8 (27.7–27.9, p95 27.89) | 32.0 (31.0–32.0, p95 32.0) | 0.8 (0.24–0.86, p95 0.86) | 152.8 (152.6–153.4, p95 153.34) | 0.0% | - | - |
| G1c | Second failover 10 s into the successor's term | fail | 3 | PASS (3/3) | FAILED×3 | 28.0 (27.8–28.7, p95 28.63) | 1.0 | 0.0 | 25.4 (24.5–26.3, p95 26.21) | 0.0% | - | - |
| G1m | Second failover while adoption claims are in flight (generator links slowed) | continue | 5 | FAIL (0/5) | COMPLETE×5 | 58.0 (57.9–58.9, p95 58.72) | 30.0 (30.0–32.0, p95 31.8) | 0.86 (0.42–0.9, p95 0.9) | 152.9 (152.5–153.4, p95 153.32) | 0.0% | I7×5 | - |
| G1m | Second failover while adoption claims are in flight (generator links slowed) | fail | 5 | PASS (5/5) | FAILED×5 | 28.0 (27.2–58.9, p95 52.72) | 1.0 | 0.0 | 25.7 (24.7–26.6, p95 26.54) | 0.0% | - | 2 invalid (lab overloaded) |
| G2 | Successor killed at the instant it takes the lease | continue | 3 | FLAKY (2/3) | COMPLETE×3 | 58.8 (57.9–58.9, p95 58.89) | 30.0 (30.0–31.0, p95 30.9) | 0.88 (0.47–0.92, p95 0.91) | 153.0 (152.6–153.0, p95 153.0) | 0.0% | I7×1 | 1 invalid (lab overloaded) |
| G2 | Successor killed at the instant it takes the lease | fail | 3 | PASS (3/3) | FAILED×3 | 58.0 (57.9–58.1, p95 58.09) | 1.0 | 0.0 | 25.6 (25.4–25.9, p95 25.87) | 0.0% | - | - |
| G3 | Every controller down for less than the orphan grace | continue | 3 | PASS (3/3) | COMPLETE×3 | 32.9 | 23.0 (22.0–23.0, p95 23.0) | 0.9 (0.86–0.9, p95 0.9) | 93.3 (92.7–93.4, p95 93.39) | 0.0% | - | - |
| G3 | Every controller down for less than the orphan grace | fail | 3 | FLAKY (2/3) | FAILED×3 | 32.9 (32.7–34.7, p95 34.52) | 23.0 (22.0–23.0, p95 23.0) | 0.0 | 25.6 (23.2–26.1, p95 26.05) | 0.0% | I12×1 | - |
| G4 | Every controller down for longer than the orphan grace | continue | 3 | PASS (3/3) | FAILED×3 | 103.0 (102.9–103.3, p95 103.27) | 1.0 (1.0–2.0, p95 1.9) | 0.0 | 68.6 (68.5–70.4, p95 70.22) | 0.0% | - | 1 invalid (lab overloaded) |
| G4 | Every controller down for longer than the orphan grace | fail | 3 | PASS (3/3) | FAILED×3 | 103.0 (102.9–103.3, p95 103.27) | 1.0 (1.0–2.0, p95 1.9) | 0.0 | 25.3 (25.0–26.2, p95 26.11) | 0.0% | - | - |
| G5 | Leader and one generator killed together (loss tolerated) | continue | 3 | FAIL (0/3) | STOPPING×3 | 43.1 (42.8–43.1, p95 43.1) | 28.0 (28.0–29.0, p95 28.9) | 0.0 | 88.6 (87.3–88.7, p95 88.69) | - | I9×3, OUT×3 | 3 invalid (lab overloaded) |
| G5 | Leader and one generator killed together (loss tolerated) | fail | 3 | PASS (3/3) | FAILED×3 | 27.9 (27.8–28.8, p95 28.71) | 1.0 | 0.0 | 25.6 (25.2–25.7, p95 25.69) | - | - | - |
| G5N | Leader and one generator killed together (no loss tolerance) | continue | 3 | FAIL (0/3) | STOPPING×3 | 42.9 (42.6–43.0, p95 42.99) | 28.0 (28.0–29.0, p95 28.9) | 0.0 | 87.6 (87.1–88.1, p95 88.05) | - | I9×3, OUT×3 | - |
| G5N | Leader and one generator killed together (no loss tolerance) | fail | 3 | PASS (3/3) | FAILED×3 | 27.8 | 1.0 | 0.0 | 25.1 (25.1–25.8, p95 25.73) | - | - | 1 invalid (lab overloaded) |
| G6 | Chaos loop: a random controller killed every 15-45 s | continue | 2 | PASS (2/2) | COMPLETE×2 | 47.6 (28.0–67.2, p95 65.24) | 20.0 | 0.85 (0.83–0.86, p95 0.86) | 693.0 (632.7–753.3, p95 747.27) | 0.0% | - | 6 invalid (lab overloaded) |
| G7 | Killed leader returns as a follower after takeover | continue | 3 | FAIL (0/3) | COMPLETE×3 | 27.8 (27.7–28.0, p95 27.98) | 28.0 (27.0–28.0, p95 28.0) | 0.84 (0.49–0.9, p95 0.89) | 92.9 (92.6–93.3, p95 93.26) | 0.0% | I7×3 | - |
| G7 | Killed leader returns as a follower after takeover | fail | 3 | PASS (3/3) | FAILED×3 | 27.9 | 1.0 | 0.0 | 26.0 (25.5–26.1, p95 26.09) | 0.0% | - | - |
| G8 | Three successive failovers in one run | continue | 3 | PASS (3/3) | COMPLETE×3 | 28.0 (27.9–28.0, p95 28.0) | 29.0 (28.0–29.0, p95 29.0) | 0.9 (0.88–0.9, p95 0.9) | 273.2 (273.0–273.2, p95 273.2) | 0.0% | - | 4 invalid (lab overloaded) |
| G8 | Three successive failovers in one run | fail | 3 | PASS (3/3) | FAILED×3 | 27.8 (27.7–28.9, p95 28.79) | 1.0 | 0.0 | 25.9 (25.7–26.3, p95 26.26) | 0.0% | - | 1 invalid (lab overloaded) |
| H0 | Generator SIGKILL under a live leader (no loss tolerance) | continue | 3 | PASS (3/3) | FAILED×3 | - | 1.0 (1.0–2.0, p95 1.9) | 0.95 (0.92–0.95, p95 0.95) | 0.2 (0.1–1.0, p95 0.92) | - | - | - |
| H0 | Generator SIGKILL under a live leader (no loss tolerance) | fail | 3 | PASS (3/3) | FAILED×3 | - | 1.0 | 1.0 (0.9–1.0, p95 1.0) | 0.6 (0.4–0.9, p95 0.87) | - | - | - |
| H0T | Generator SIGKILL under a live leader (loss tolerated, one spare generator) | continue | 3 | FAIL (0/3) | FAILED×3 | - | 2.0 | 0.58 (0.5–0.6, p95 0.6) | 275.1 (275.0–275.7, p95 275.64) | - | OUT×3 | - |
| H0T | Generator SIGKILL under a live leader (loss tolerated, one spare generator) | fail | 3 | FAIL (0/3) | FAILED×3 | - | 2.0 | 0.58 (0.58–0.62, p95 0.61) | 275.5 (275.0–275.5, p95 275.5) | - | OUT×3 | - |
| H1 | Generator SIGKILL during the orphan window | continue | 3 | FAIL (0/3) | STOPPING×3 | 42.8 (42.7–42.9, p95 42.89) | 28.0 | 0.57 (0.31–0.68, p95 0.67) | 87.5 (87.4–87.6, p95 87.59) | - | I9×3, OUT×3 | - |
| H2 | Generator restart during the orphan window | continue | 3 | PASS (3/3) | FAILED×3 | 27.3 (27.3–27.8, p95 27.75) | 1.0 (1.0–2.0, p95 1.9) | 0.69 (0.62–0.71, p95 0.71) | 28.2 (27.3–28.4, p95 28.38) | - | - | - |
| H4 | Mixed fleet: generator-4 runs an older image, leader SIGKILL | continue | 3 | PASS (3/3) | COMPLETE×3 | 27.8 (27.7–27.9, p95 27.89) | 28.0 | 0.89 (0.86–0.91, p95 0.91) | 93.1 (92.7–93.4, p95 93.37) | - | - | - |
| H4 | Mixed fleet: generator-4 runs an older image, leader SIGKILL | fail | 3 | PASS (3/3) | FAILED×3 | 27.9 (27.2–27.9, p95 27.9) | 1.0 | 0.0 | 25.8 (23.0–26.1, p95 26.07) | - | - | 1 invalid (lab overloaded) |
| J2 | Idempotency-Key run create retried across a failover; apexctl exit code on transport error | continue | 3 | FAIL (0/3) | COMPLETE×3 | 27.9 (26.9–27.9, p95 27.9) | 28.0 (27.0–28.0, p95 28.0) | 0.84 (0.82–0.84, p95 0.84) | 92.8 (92.6–93.4, p95 93.34) | 0.0% (0.0–0.01, p95 0.01) | I7×3 | - |
| J5 | Run-completion webhook across a leader SIGKILL | continue | 3 | FAIL (0/3) | COMPLETE×3 | 27.9 (27.8–27.9, p95 27.9) | 28.0 (27.0–28.0, p95 28.0) | 0.91 (0.85–0.91, p95 0.91) | 93.0 (92.6–93.1, p95 93.09) | 0.0% | I7×3 | - |
| J5 | Run-completion webhook across a leader SIGKILL | fail | 3 | PASS (3/3) | FAILED×3 | 27.8 (26.7–27.9, p95 27.89) | 1.0 | 0.0 | 25.3 (23.9–25.6, p95 25.57) | 0.0% | - | - |
| J5a | Run-completion webhook with no failover (control) | continue | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 (1.0–2.0, p95 2.0) | 0.9 (0.89–0.91, p95 0.91) | - | 0.0% | - | - |
| J5a | Run-completion webhook with no failover (control) | fail | 3 | PASS (3/3) | COMPLETE×3 | - | 2.0 (1.0–2.0, p95 2.0) | 0.89 (0.84–0.89, p95 0.89) | - | 0.0% | - | - |
| J5c | Run-completion webhook across a graceful leader stop | continue | 3 | FAIL (0/3) | COMPLETE×3 | 7.9 (7.8–8.9, p95 8.8) | 8.0 | 0.89 (0.85–0.89, p95 0.89) | 93.0 (92.6–93.4, p95 93.36) | 0.0% | I7×3 | - |
| J5c | Run-completion webhook across a graceful leader stop | fail | 3 | FAIL (0/3) | ABORTED×3 | 7.8 (7.7–7.8, p95 7.8) | 1.0 (1.0–2.0, p95 1.9) | 0.0 | 0.7 (0.4–1.0, p95 0.97) | 0.0% | I8×3 | - |
| J5e | Leader SIGKILL as the run reaches its duration | continue | 3 | PASS (3/3) | COMPLETE×3 | 27.6 (27.5–27.7, p95 27.69) | 28.0 | 0.89 (0.88–0.89, p95 0.89) | 3.5 (3.4–3.9, p95 3.86) | 0.0% (0.0–0.01, p95 0.01) | - | - |
| J8 | Fleet demand gauge on every replica across a failover | continue | 3 | FAIL (0/3) | COMPLETE×3 | 28.0 (27.7–28.8, p95 28.72) | 28.0 (28.0–29.0, p95 28.9) | 0.76 (0.5–0.94, p95 0.92) | 92.5 (92.4–92.7, p95 92.68) | 0.0% | I7×3 | 2 invalid (lab overloaded) |
| K1 | HA with a SQLite store must refuse to start | fail | 1 | PASS (1/1) | -×1 | - | - | - | - | - | - | 3 invalid (lab overloaded) |
| K2 | No wrapping key on any controller: continue behaves as fail | continue | 3 | PASS (3/3) | FAILED×3 | 27.9 (27.9–28.0, p95 27.99) | 1.0 (1.0–2.0, p95 1.9) | 0.0 | 25.6 (25.4–26.0, p95 25.96) | 0.0% | - | - |
| K3 | Each controller has a different wrapping key | continue | 3 | FAIL (0/3) | RUNNING×3 | - | 1.0 (1.0–2.0, p95 1.9) | 0.0 | 47.1 (47.0–47.9, p95 47.82) | - | I12×3, I9×3, OUT×3 | 2 invalid (lab overloaded) |
| K5 | Every controller configured with the same APEXLOAD_CONTROLLER_ID | continue | 3 | FAIL (0/3) | COMPLETE×3 | 27.9 (27.9–28.0, p95 27.99) | 28.0 | 0.89 (0.84–0.89, p95 0.89) | 92.7 (92.6–93.4, p95 93.33) | 0.0% (0.0–0.01, p95 0.01) | I7×3 | - |
| K5 | Every controller configured with the same APEXLOAD_CONTROLLER_ID | fail | 3 | PASS (3/3) | FAILED×3 | 27.9 (27.8–27.9, p95 27.9) | 1.0 | 0.0 | 25.7 (24.8–25.7, p95 25.7) | 0.0% | - | - |
| L2 | Soak: back-to-back continue-policy runs with one seeded random fault each | continue | 1 | FAIL (0/1) | -×1 | - | - | 0.91 | - | - | RUN×1 | 3 invalid (lab overloaded) |

**Every row that is not PASS, by cause:**

| Rows | Failing check | Cause |
|---|---|---|
| B2, B3, B3L, B4, B7, B13, C1, C2, D2, D3, E1, F5, G1, G1m, G2, G7, J2, J5, J5c, J8, K5 (continue) | I7 | HA-02: the report's gap is overstated or missing. The runs completed. |
| G5, G5N, H1 (continue) | outcome, I9 | HA-07 and HA-03: run left STOPPING. |
| H0T (both) | outcome | HA-17: FAILED at the archive stage after a successful evacuation. |
| K3 | outcome, I9, I12 | HA-05: nobody admitted, run left RUNNING. |
| E6-25s, E6-31s | I12 | HA-19: the healthy successor lost the lease. |
| J5c (fail) | I8 | HA-18: no notification for an aborted run. |
| F7 (both) | I11 | HA-08: every controller not-ready during a Redis-only outage. The runs completed. |
| F1T (both) | outcome, I1 (the lease moved or was re-taken where it should not have; never two leaders), I4, start check, I9 in one repetition (run left RUNNING) | HA-20: run failed by a 15 s database outage; starts refused afterwards. |
| E2S (both), follow-up run | start check | HA-20: every start is refused for 2 min 45 s after a cut between the leader and its generators is healed, 91 of 93 leaving the test FAILED. |
| L2 (second attempt) | scenario check | HA-20: one soak run failed after a 15 s PostgreSQL outage and the next could not be started. |
| E3, E3T | I12 | R-07: after a generator partition heals, the leader gives up its term and takes the lease again one generation higher. Admission is closed for about 4 s. |
| G3 (fail), 1 of 3 | I12 | The leader re-took its own lease one generation higher two minutes after convergence. Cause not established *(hypothesis: the same idle-term release as R-07, since every generator's epoch had lapsed while all controllers were down; the two-minute delay would fit the archive cadence of R-20)*. |

A PASS row does not vouch for the report's gap figure everywhere: I7 is not applied in B5, B6, B9, B10, H4, J5e and G6.

**Outcomes that varied between repetitions** (reported as found, not averaged):
B5 under continue (leader killed 0.15 s after the start request: adopted twice,
lost once), E6-31s (completed twice, failed once), E7-50 (completed once,
failed once), and the I7 result in B2, D2, F5, G1 and G2 (the gap is accurate
only when the successor happened to have a fresh copy of the run).

### Soak, chaos and scale

**Chaos loop (G6).** One continue-policy run of 780 s while a random controller was killed every 15 to 45 s for 10 minutes and restarted 4 to 10 s later: COMPLETE with a matching archive, 2 of 2. Six earlier attempts were INVALID because the lab stalled during the 15-minute repetition (`evidence/G6/continue/`).

**Soak (L2).** Back-to-back 150 s continue-policy runs, each with one fault drawn from a seeded list: leader SIGKILL, leader SIGTERM, leader paused 10 s or 35 s, follower killed, PostgreSQL down 15 s or 40 s, leader cut off from PostgreSQL for 40 s, Redis down 30 s, latency on the leader's generator links. Four attempts were made. Only the second counts by the checker's rules; all four are evidence:

| Attempt | Length | Runs completed | Counted | Why it ended |
|---|---|---|---|---|
| 1 | 54 min | 18 of 19 | No (INVALID) | An artefact of the lab's edge sent a create to a follower. The edge was fixed. |
| 2 | 68 min | 25 of 27 | Yes (FAIL) | Run 26 drew "PostgreSQL down 15 s" and ended FAILED; the next run could not be started. This is HA-20. The scenario stopped at the first run it could not start. |
| 3 | 54 min | not recorded | No (INVALID) | The Docker daemon stalled four times for 9 to 10 s, then a Docker call timed out and the runner aborted. |
| 4 | 2 h | 47 of 47 | No (INVALID) | Ran its full two hours. Every run completed and no start was refused, including three runs that drew "PostgreSQL down 15 s" (whether any of them spanned two renewals was not checked). One lab stall of 8.3 s, just over the 8 s this scenario tolerates, makes the attempt INVALID by the checker's rule; its outcomes are given for information. |

**Scale (L1).** Scale profile: 800 VUsers on 4 generators, about 3 190 requests/s, leader killed 60 s in; B3 runs 240 s and G1 180 s. Docker Desktop stayed at 8 CPUs (the profile needs under 2), and the machine was shared with the soak. Results are in `evidence/scale/`, not in the matrix above.

| Scenario | Policy | Reps | Outcome | Successor admitted | Load |
|---|---|---|---|---|---|
| B3 | fail | 4 | FAILED×4, all invariants hold | 27.5 to 28.7 s | Stopped 25.2 to 25.9 s after the kill; archive equals the target's count (about 255 000 requests) |
| G1 | fail | 4 | FAILED×4, all invariants hold | 27.7 to 58.5 s | Stopped 25.2 to 26.1 s after the kill; archive equals the target's count |
| B3 | continue | 3 | COMPLETE×3; I7 fails (HA-02) | 27.1 to 27.9 s | No empty second; lowest second 95 to 97% of baseline; unobserved 28 to 29 s |
| G1 | continue | 0 | Not run | | Two attempts were lost to lab overload (two scale stacks at once), and time ran out. |

The archive could not be compared for the continue-policy scale runs: the engineer report for a completed run of this size (about 765 000 requests) answers HTTP 500, "archive query exceeds byte budget 536870912" *(observed: controller log in `evidence/scale/B3/continue/rep-1/raw/logs/`)*. That is a reporting limit, not a failover matter, and is recorded here only so the gap in the scale evidence is explained.

**Existing Go soak test (L3).** `TestHAControllerFailoverSoak` with `APEXLOAD_RUN_HA_FAILOVER_SOAK=1`, 100 iterations, against a disposable PostgreSQL 16 container: PASS, 100 controller handoffs in 57 s. The test drives in-process controllers on one database and says of itself that it is not AKS validation.

### Follow-up run after the merge (E2S, E2W)

Twelve repetitions run after this report was merged (2026-11-28, 02:17 to 02:39 UTC), to answer what the stored E2 evidence had left open (HA-20, R-20). They are not in the matrix above nor in the counts of 433 repetitions and 79 scenarios. Same lab, images and reduced profile as the matrix. The fault is E2's: the leader is cut off from every generator while PostgreSQL stays reachable (the cut lasted 113.2 to 113.9 s), then the links are restored. The watched run is 110 s long instead of E2's 180 s, so that its load window is closed before a follow-up test sends to the same target. No repetition was set aside as INVALID. Times are seconds after the links were restored.

| ID | After the links are restored | Policy | Reps | Result | Starts refused | Lease held again, one generation higher | First start accepted | Follow-up test | Failed check |
|---|---|---|---|---|---|---|---|---|---|
| E2S | A start request every 10 s | fail | 3 | FAIL (0/3) | 47 (16, 16, 15): 46 with 500, 1 with 409 | 165.5 | 164.9 to 166.3 | COMPLETE×3 | start check |
| E2S | A start request every 10 s | continue | 3 | FAIL (0/3) | 46 (15, 16, 15): 45 with 500, 1 with 409 | 165.1 to 165.5 | 164.4 to 165.5 | COMPLETE×3 | start check |
| E2W | No start request until the term has changed | fail | 3 | PASS (3/3) | 0 | 165.4 to 165.5 | 167.5 to 180.5 | COMPLETE×3 | - |
| E2W | No start request until the term has changed | continue | 3 | PASS (3/3) | 0 | 164.9 to 165.4 | 165.9 to 167.6 | COMPLETE×3 | - |

The lease column is the once-a-second sample in which generation 2 first appears; it trails the acquisition by 1 to 2 s and so can trail the accepted start. No other check failed in any of the twelve: twelve pass, among them one admitted leader at a time (I1) and the stop delay (25.5 to 25.8 s under the fail policy, 70.2 to 71.2 s under the continue policy, as in E2), and four do not apply (I4, I6, I7, I8). One pass says less than it seems: I12 is judged after the follow-up test has finished, so the term change at about 164 s is outside its window (the same event fails I12 in E3). E2S fails today on every repetition and is the lab regression test for the generator-partition trigger of HA-20. It asks that a start be accepted as soon as the links are back; if the fix is to answer 503 with `Retry-After` and leave the test startable, its check has to be relaxed to match. E2W passes because it asks only that the leader recovers by itself within ten minutes and can then start a test; it measures how long that takes. *(observed: `evidence/E2S/`, `evidence/E2W/`; times from the `"fault":"heal"` event, the `start_requested` marks and the timeline.)*

### Blocked or not built

| Scenario | Status | Reason |
|---|---|---|
| I1, I2 clock offsets between controllers and PostgreSQL | BLOCKED | Controllers are static Go binaries (no `LD_PRELOAD` time shim) and containers on one kernel share a clock. Needs separate hosts. Covered by code reading only (static item 2). |
| J3 dashboard reconnect and stale flag | BLOCKED | Dashboard behaviour; needs a browser session. |
| J7 object store unavailable at finalize | BLOCKED | The lab uses the filesystem archive backend. |
| K4 mixed controller builds | BLOCKED | The only older controller image predates the 2026-11-25 baseline reseal and cannot share a database with this build. H4 covers a mixed generator fleet. |
| C4 smoke-run exception | Partly | The block on starts was tested; the exception needs a CI identity. |
| J1 scheduled run due in the gap | Not built | Code reading says "never twice, can be skipped" (R-13). |
| J4 replay and recorder sessions; J6, B11 RCA job takeover; B12 prepared start | Not built | Leftover session leases are checked in every repetition (I9); no session or job was opened. |
| H3 drain or cordon before a failover; H5 pod reservations; H6 live tables | Not built | H5 needs Kubernetes pod inventory; the others needed more API setup than the time allowed. |

## 5. Defects

Severity: S1 split-brain or data corruption, S2 wrong outcome or lost work,
S3 degraded or misleading, S4 cosmetic. No S1 defect was found.

Regression tests carry the build tag `ha_audit_regression`, so the default
suite stays green. Each one fails today for the defect's own reason:

```bash
go test -tags ha_audit_regression -run 'TestHAAudit' -count=1 ./pkg/api/ ./pkg/distributed/generatorrpc/
go test -tags ha_audit_regression -count=1 ./deployments/docker/
```

Lab repro commands assume `make ha-lab-build` has been run once.

| ID | Sev | Finding | Status |
|---|---|---|---|
| HA-03 | S2 | One unreachable generator uses up the whole adoption budget | Lab + failing test |
| HA-04 | S2 | A cancelled first claim leaves the new generation dead on the generator | Failing test |
| HA-05 | S2 | A wrapping key that cannot unwrap blocks recovery on every replica | Lab |
| HA-07 | S2 | A continue-policy run that cannot be adopted stays STOPPING; attestation answers 409 | Lab |
| HA-17 | S2 | A loss-tolerant run whose generator died still ends FAILED at the archive stage | Lab |
| HA-19 | S2 | A replica with a slow database link holds the lease row's lock and unseats a healthy leader | Lab |
| HA-20 | S2 | A 15 s PostgreSQL outage fails running tests, and the leader then destroys every test it is asked to start | Lab |
| HA-BUILD-1 | S2 (release) | Neither container image builds from `main` | Lab + failing test |
| HA-01 | S3 | On involuntary lease loss the old leader tries to stop continue-policy runs | Lab (harmless today) |
| HA-02 | S3 | The Controller-failover record overstates or omits the unobserved gap | Lab + failing test |
| HA-06 | S3 | `SetThroughputCap` is not fenced by the epoch session | Failing test |
| HA-08 | S3 | A Redis outage turns readiness to 503 on every replica | Lab |
| HA-09 | S3 | Redis failure fails closed on mutation paths | Code |
| HA-10 | S3 | The Redis fan-out subscription is attempted once per process | Code (lead only) |
| HA-13 | S3 | No operator-visible leader identity or term | Code |
| HA-14 | S3 | A recovery panic releases the lease before loss cleanup | Failing test |
| HA-18 | S3 | A run aborted by a controller shutdown sends no notification | Lab |
| HA-11 | S4 | A follower's 503 cannot be told from any other 5xx | Lab |
| HA-12 | S4 | `AcknowledgeEvidence` carries no generation or token | Code (lead only) |
| HA-15 | S4 | The existing failover harness polls a route that does not exist | Code |
| HA-16 | S4 | Every continue-policy run keeps its continuity checkpoint after it ends | Lab |

#### Fix status of the S2 defects (branch `fix/ha-s2-defects`, 2026-11-29)

The eight S2 defects are fixed on `fix/ha-s2-defects`. The lab results below come from images built from the branch head (`1651dba12`; for the second F1T and H0T runs, `cf3099a8a`, which adds the renewal retry). Evidence is in `evidence/fix-s2/`. A repetition marked INVALID was rerun.

| ID | Fix | Verification |
|---|---|---|
| HA-03 | Each direct generator's claim has its own deadline inside the adoption pass, and the steps after a claim pass have their own context | `TestHAAuditUnreachableGeneratorDoesNotExhaustAdoptionBudget` (ordinary suite); H1 and G5N continue: PASS 6/6, takeover 31.4 to 32.6 s after the leader's death (was 42.6 to 43.1 s; the lease itself moves after 26.8 to 27.9 s) |
| HA-04 | A same-owner retry at the same generation that carries the same adoptions installs the lease | `TestHAAuditCancelledAdoptionClaimCanBeRetried` (ordinary suite) |
| HA-05 | An unwrap authentication failure is permanent for that run (the run is held, recovery finishes); key canaries in the metadata store; a controller whose key the installation does not know refuses leadership and reports why on readiness | `TestHAAuditWrappingKeyThatCannotUnwrapDoesNotBlockRecovery`; K3: the lease no longer moves (generation stays 1, was 1 to 10), and both survivors log "refusing execution leadership: wrapping key mismatch". The scenario still fails on OUT, I9 and I12 because it expects the pre-fix outcome (FAILED, with a leader admitted). With every controller on a different key, no controller may lead, so the run stays RUNNING until an operator fixes the keys |
| HA-07 | A run that cannot be adopted is held as an interrupted run; the settle loop and the administrator attestation both apply | `TestHAAuditUnadoptableContinueRunIsHeldAsAnInterruptedRun`; H1 and G5N continue: PASS 6/6, run FAILED, nothing left open (I9) |
| HA-17 | A fenced, replaced generator's archive is optional; when it is not collected the run keeps its outcome and the manifest marks the source as not collected | H0T: fail policy PASS 2/2, continue policy PASS 2/3 (rep-1 failed I4 on a dip next to a lab freeze; rep-3, run to replace it, passed), COMPLETE in every repetition (was FAILED 6/6) |
| HA-19 | Local-deadline fencing of a deposed replica's writes, a reserved PostgreSQL lease pool, bounded lease calls, and a lock_timeout on renewals | E6-25s: PASS 3/3, the lease stays with the healthy successor (I12) |
| HA-20 | In-place term rotation hands continue-policy runs to the new term; refused starts answer `503 load_generators_unavailable` with `Retry-After` and leave the test startable; a leader's failed renewal is retried every 2 s | E2S and E2W: PASS 4/4. F1T on `1651dba12`: continue policy COMPLETE 3/3, failing only I1 (the in-place rotation raises the generation, which this check counts as a leadership change); fail policy still FAILED 3/3, the gap the renewal retry closes. F1T on `cf3099a8a`: PASS 6/6 (3 per policy; one invalid attempt per policy rerun), COMPLETE in every repetition, the generation unchanged (I1) and the load at no less than 75% of baseline |
| HA-BUILD-1 | `.dockerignore` re-includes the embedded golden files; an embed guard checks every release image's build context | `TestImageBuildContextKeepsEmbeddedFiles` (ordinary suite); every lab image builds |

Known limitation of the HA-20 fix: a renewal that hangs, for example on a path that drops packets, rather than failing at once, waits up to the leader's local deadline before it is retried, so the term usually lapses and rotates. The lab's F1T stops the database, so its renewals fail at once.

#### Fix status of the S3 and S4 findings (branch `fix/ha-s3s4-defects`, 2026-11-30)

The S2 fixes were merged in #476. The 13 S3 and S4 findings are fixed on `fix/ha-s3s4-defects`, except HA-12, which on review is not a defect. The lab results below come from images built from `97c6b7496`. Evidence is in `evidence/fix-s34/`. Two repetitions marked INVALID (lab stall) were rerun.

| ID | Fix | Verification |
|---|---|---|
| HA-01 | On every lease-loss path, runs adoptable under the ended term are detached without a Stop | `execution_lease_loss_handoff_test.go`; E1 continue: PASS 3/3, no "failed to tear down stale runtimes" on any controller |
| HA-02 | The gap starts at the newest stored history sample; on a failed read, at the previous failover or the lost term's own arm; never omitted | `TestHAAuditFailoverGapStartsAtTheLastRecordedSample` (ordinary suite); B3L continue: PASS 3/3, recorded gap 27.0 to 27.8 s (was 117 to 118 s) |
| HA-06 | `SetThroughputCap` is fenced by the epoch session, and a fenced cap is retried under the current term | `TestHAAuditThroughputCapIsFencedAfterEpochLapse` (ordinary suite) |
| HA-08 | A Redis outage degrades readiness (200) instead of failing it | F7 continue: PASS 3/3 (I11) |
| HA-09 | Stop and abort routes skip the Idempotency-Key reservation; sign-in and reverse-generator reconnects fall back to local rate limits | `middleware_cache_outage_test.go` |
| HA-10 | The fan-out subscription is retried with backoff | `server_cache_fanout_test.go` |
| HA-11 | Follower refusals answer 503 `not_execution_leader` with `Retry-After: 1`, logged at INFO | A4: PASS 2/2, every follower refusal coded |
| HA-12 | Not a defect: the acknowledgement is bound to the source identity and file digests, after a fenced archive commit | Code review |
| HA-13 | `execution_lease` in execution-readiness (holder for authenticated callers) and lease metrics | `execution_leader_visibility_test.go`, `execution_lease_review_test.go` |
| HA-14 | Already fixed with the S2 defects | `TestHAAuditRecoveryPanicReleasesLeaseOnlyAfterLossCleanup` |
| HA-15 | The harness polls `/api/v1/system/health` | `scripts/ha_failover_harness_routes_test.go` |
| HA-16 | Every terminal write retires the continuity checkpoint (sealed token, intents and stop proofs dropped) | `run_continuity_retire_test.go` (SQLite and PostgreSQL) |
| HA-18 | `test_aborted` is a subscribable notification with `aborted_by` | J5d (a webhook that subscribes to it) fail policy: PASS 2/2, exactly one call. J5c keeps its subscription without `test_aborted` and so by design still receives nothing |

Regression check on the same images: H1 continue PASS 2/2; F1T PASS 4/4 (2 per policy).

### HA-03 (S2): one unreachable generator uses up the whole adoption budget

- **What.** The adoption claim worker retries `Unavailable` until the shared 15 s context expires, and the phase waits for every worker. The capacity confirmation for every other run then goes out on an expired context, so a healthy run on healthy generators is failed with the unhealthy one; the later stop for generators that did adopt takes a fresh 15 s budget and spends it the same way *(code: `pkg/api/run_adoption.go:46, 242, 869-879, 906, 629, 1202-1251`)*.
- **Observed.** With one generator dead, the successor is admitted 42.6 to 43.1 s after the leader's death in 9 of 9 repetitions, against 27.8 s without the dead generator: the 15 s budget is spent in full before admission opens *(observed: `evidence/H1/continue/`, `evidence/G5N/continue/`, `evidence/G5/continue/`)*. The collateral failure of other runs is shown by the unit test, not by the lab (the lab scenarios run one test).
- **Repro.** `make ha-lab-scenario SCENARIO=H1 ARGS="--policy continue --reps 1"`; `go test -tags ha_audit_regression -run TestHAAuditUnreachableGeneratorDoesNotExhaustAdoptionBudget -count=1 ./pkg/api/` (about 32 s).
- **Proposed fix.** Give each generator its own claim deadline inside the budget (a few seconds), stop retrying `Unavailable` once that is spent, and send the confirmations and stops for the generators that did answer on a context of their own. Model an unreachable generator in tests as a call that hangs or returns `Unavailable`, which is what the lazily dialled gRPC client produces; the existing tests use a dial error that production never returns.

### HA-04 (S2): a cancelled first claim leaves the new generation dead on the generator

- **What.** The generator applies the generation and the adoption, then zeroes the expiry when the claim's context is cancelled. A retry at the same generation is rejected as expired before the confirm-adoption path is reached. The successor can neither confirm, supervise nor stop the run it adopted, and the run dies at its 30 to 60 s deadman. Only a strictly higher generation with the prior proof recovers it *(code: `pkg/distributed/generatorrpc/execution_epoch_manager.go:139-147, 224-244`)*. The trigger is a state-file fsync that outlasts the 2 s claim transit budget *(hypothesis: slow or contended generator disk)*.
- **Observed.** Not reproduced in the lab: adoption takes about 20 ms here, and G1m (generator links slowed by 600 ms) still adopted in 5 of 5 repetitions.
- **Repro.** `go test -tags ha_audit_regression -run TestHAAuditCancelledAdoptionClaimCanBeRetried -count=1 ./pkg/distributed/generatorrpc/`.
- **Proposed fix.** Treat a same-generation claim from the same owner that carries the adoption proof as a retry and re-arm the expiry. An existing test asserts the no-revival rule for a restarted generator, so the fix has to be scoped to the cancelled-in-flight case.

### HA-05 (S2): a wrapping key that cannot unwrap blocks recovery on every replica

- **What.** Every unwrap error becomes a retryable key-access error *(code: `pkg/api/run_adoption_intent.go:89-91`; `pkg/api/run_adoption.go:309-314`)*. Recovery is retried for 2 minutes, then the replica steps down for 1 minute and the next one tries.
- **Observed.** With a different key on each controller and one continue-policy run in flight, no controller was admitted for the rest of the repetition (about 19 minutes watched, 3 of 3): the two surviving controllers took the lease in turn every 130 s, the lease generation climbing from 1 to 10; the generators stopped the run about 47 s after the leader died; the run's row stayed RUNNING *(observed: `evidence/K3/continue/`)*. While this lasts the installation accepts no execution request at all.
- **Repro.** `make ha-lab-scenario SCENARIO=K3 ARGS="--reps 1"`.
- **Proposed fix.** Treat an authentication failure of the unwrap as permanent for that run: hold and fail the run the way a missing key does, and finish recovery. Check at start-up that the configured key matches the installation (for example a key fingerprint stored with the first sealed checkpoint) and refuse readiness on a mismatch.

### HA-07 (S2): a continue-policy run that cannot be adopted stays STOPPING, and the attestation route refuses it

- **What.** When adoption fails because a generator does not answer, the run is bound to the adoption path ("pending FAILED cleanup proof") and is not marked as an interrupted run, so the settle loop never finishes it and the admin attestation answers 409 *(code: `pkg/api/run_adoption.go:1425, 1491-1506`; `pkg/api/interrupted_run_resolution.go:110-113, 331`)*.
- **Observed.** A generator killed 8 s after the leader (H1), or together with it (G5N; G5 with "Tolerate generator loss" on), left the continue-policy run STOPPING in 9 of 9 repetitions, until the end of the watch (12 to 13 minutes). `POST /api/v1/tests/{id}/interrupted-stop/resolve` with the documented attestation answered 409 "test is not an interrupted distributed run awaiting generator stop proof" *(observed: `evidence/H1/continue/`, `evidence/G5N/continue/`, `evidence/G5/continue/`)*. The surviving generators did stop: target load reached zero 87 to 89 s after the leader's death. Under the fail policy the same fault ends FAILED once the attestation is accepted, 6 of 6 *(observed: `evidence/G5N/fail/`, `evidence/G5/fail/`)*. A generator that restarts in the window instead of dying ends the run FAILED without help, 3 of 3 *(observed: `evidence/H2/continue/`)*.
- **Repro.** `make ha-lab-scenario SCENARIO=H1 ARGS="--policy continue --reps 1"`.
- **Proposed fix.** On adoption failure, put the run into the same interrupted state the fail-policy path uses, so the settle loop and the attestation route both apply. A lab scenario is the regression test (H1, G5N): it fails today on the outcome and on I9.

### HA-17 (S2): a loss-tolerant run whose generator died still ends FAILED at the archive stage

- **What.** At the end of the run the archive stage asks the dead generator for its manifest, the call fails, and the run is marked FAILED *(code: the error is raised at `pkg/api/distributed_archive.go:839` and attached at `pkg/api/distributed_stream.go:2372`)*. That the evacuated generator is still in the list of required archive sources is the likely cause *(hypothesis)*.
- **Observed.** A 300 s run on three generators with one spare and "Tolerate generator loss" on; one generator killed 30 s in, under a live leader. Load fell to two thirds of baseline, the spare began sending 80 s (fail policy) or 95 s (continue policy) after the kill, and load was back at 98 to 100% for the rest of the run: the evacuation worked. The run then ended FAILED with "remote archive stage failed: fetch archive manifest from gen-2:9092 … connection reset by peer", 6 of 6 (3 under each policy) *(observed: `evidence/H0T/`)*. When the generator was cut off for a while and not killed, it could be reached again at the end and the run ended COMPLETE, 6 of 6 *(observed: `evidence/E3T/`)*.
- **Also observed.** The replacement starts 80 to 135 s after the loss, depending on the policy and on whether the generator died or was cut off. A run with less than that left ends FAILED with "steady-state duration expired before replacement commit" (seen in 120 s exploratory runs that are not part of the matrix).
- **Repro.** `make ha-lab-scenario SCENARIO=H0T ARGS="--policy fail --reps 1"`.
- **Proposed fix.** Do not require a manifest from a generator the run has fenced and replaced. Record its missing evidence as a completeness finding and end the run COMPLETE with that finding. H0T is the regression test: it fails today on the outcome.

### HA-19 (S2): a replica with a slow database link holds the lease row's lock and unseats a healthy leader

- **What.** Every fenced write starts with `SELECT … FROM scheduler_leases … FOR UPDATE` and then reads the database clock in a second round trip before doing its work *(code: `pkg/storage/sqlite_tests.go:1596-1611`, 26 call sites in `pkg/storage`)*; the acquire-and-renew upsert locks the same row. The lock is held until the transaction ends. A controller whose round trips to PostgreSQL are slow holds it for seconds at a time, and goes on doing so after it has lost leadership, because it only learns that inside the transaction. Every other replica's renewal waits behind it. Renewal has no timeout (R-01), and it carries a timestamp read before the wait, so a renewal that lands late is already old.
- **Observed.** Latency was put on the leader's PostgreSQL link only, for 70 s.
  - 0.5 s each way: the leader's one renewal attempt took 22 s end to end (9.6 s of it waiting for the row behind its own fenced writes) and it lost the lease 28 s after the fault, 2 of 2. A healthy replica took over and kept the lease *(observed: `evidence/E6-5s/continue/`; controller and PostgreSQL logs in `raw/logs/`)*. The same at 0.9 s and 1.1 s each way, 4 of 4 (`evidence/E6-9s/`, `evidence/E6-11s/`): up to there the harm stops at the slow replica losing its own lease.
  - 2.5 s each way: the healthy successor acquired the lease, adopted the run, and then could not renew. Its renewal upsert waited 21.9 s and five of its lease checks 29.9 s each behind the slow replica's open transactions; its watchdog stepped it down 30 s after it had acquired, 1.9 s before the renewal landed. The lease went through 3 to 4 terms in 70 s, with windows of 4 to 44 s in which nobody was admitted, 5 of 6 repetitions at 2.5 s and 3.1 s *(observed: `evidence/E6-25s/continue/`, `evidence/E6-31s/continue/`)*. Continue-policy runs survived most of this because every change of leader re-adopted them; one of the 3.1 s repetitions ended FAILED. The E6 series ran the continue policy only; that a fail-policy run ends at the first loss of the lease is inferred from F5 below and from every leader-loss scenario.
  - A slow link on a follower that never led did not unseat the leader, 6 of 6 *(observed: `evidence/E6F/`)*: the damage needs fenced writes from the slow replica, which only a current or recent leader issues.
  - An unrelated database session holding the row lock for 40 s had the same effect on a healthy leader: no renewal, step-down, a successor admitted about 41 s after the lock was taken, and the fail-policy run FAILED, 3 of 3 *(observed: `evidence/F5/`)*.
- **Repro.** `make ha-lab-scenario SCENARIO=E6-25s ARGS="--reps 1"`. The scenario fails on I12: the lease may move once to a healthy replica and must then stay.
- **Proposed fix.** Do not hold the lease row's lock across a client round trip: make the lease term part of the write statement's own condition, or read the row without `FOR UPDATE` and let the term check in the write decide. Give lease statements a lock timeout and renewals a connection of their own, and stop issuing fenced writes locally once the local deadline has passed.

### HA-20 (S2): a 15 s PostgreSQL outage fails running tests, and the leader then destroys every test it is asked to start

- **What.** A generator's epoch is granted for the lease's remaining time minus 2 s and refreshed every 5 s; the keeper stops refreshing when too little of the lease is left ("execution lease has insufficient time remaining for a safe claim"). After two failed renewals in a row the epoch lapses, 28 s after the last renewal that worked by the code (in this scenario the target saw the load stop about 31 s after it; the generators' own drain time may account for the difference, *hypothesis*), and it cannot be revived at the same generation *(code: `pkg/api/distributed_epoch.go:115-133`; `pkg/distributed/generatorrpc/execution_epoch_manager.go:139-147`)*. The leader's own lease survives, because its third renewal succeeds. It is now an admitted leader with no usable generator. It records the generators as lost and fails the run. It gets its generators back only by releasing its term and acquiring the lease again one generation higher, and it may do that only when no test is active *(code: `pkg/api/distributed_epoch_recovery.go:18-65`)*. Until then a start request fails with 500 "no reachable generator targets configured" and the test is left FAILED, not startable.
- **Observed.** PostgreSQL stopped for 15 s, starting 8 s after a renewal so that exactly two renewals fail. In the eight repetitions of the final version the lease row confirms it (last renewed 23 s before the database returned); in the six earlier ones the lease trace is consistent with it. Fourteen repetitions, seven per policy *(observed: `evidence/F1T/`; repetitions 4 to 6 of each policy were recorded with an earlier version of the scenario, see their `meta.json`; repetition 7 is a late run of the final version)*. Under the fail policy every case in which the leader kept its lease comes from the earlier-version repetitions 4 to 6; in the four final-version repetitions the lease moved.
  - **The run.** Under the fail policy the generators stopped the load 22.5 to 23.2 s after the outage began and the run was recorded FAILED, in 6 of 7; in the seventh the load stopped the same way and the run was never failed (below). The error is "metrics stream execution generation was fenced" where the leader kept its lease and "controller execution ownership was interrupted" where the lease moved. Under the continue policy the run was recorded FAILED at the same moment in 5 of 7, while its generators went on sending load for another 45 s (67.6 to 68.3 s in all), waiting for an adoption that could not come. In the other 2 of 7 the third renewal came too late, the lease moved to another controller, which adopted the run, and it ended COMPLETE. A longer outage is survived for the same reason (F2, 45 s, 3 of 3): the short outage is the dangerous one.
  - **Afterwards, when the lease had moved** (6 repetitions): the new leader started tests at once.
  - **Afterwards, when the leader had kept its lease** (8 repetitions): it stayed admitted with no usable generator. Every start request got 500 and left its test FAILED. After a fail-policy run that had been failed, the leader released its term within seconds and the first start was accepted 17.5 to 17.8 s after the database returned (1 start refused; 2 repetitions). After a continue-policy run it took 129 s (12 of 12 starts refused, one every 10 s, 12 tests left FAILED; 5 repetitions).
  - **Worst case, 1 fail-policy repetition:** the run was never failed. It stayed RUNNING with no load and the leader kept its term. All 18 start requests made between 4 and 7 minutes after the database returned were refused, and the run was still RUNNING when the watch ended about 20 minutes after the fault *(observed: `evidence/F1T/fail/rep-6/`)*. The leader does not recover by itself here: its idle-term release cannot happen while a test is active *(code: `pkg/api/distributed_epoch_recovery.go:44-50`)*. An operator stop of the run and a controller restart were not tried.
  - The soak met the same thing unprompted: of the two runs that drew a 15 s PostgreSQL outage in its second attempt, one ended FAILED with the same error and the next start was refused *(observed: `evidence/L2/continue/rep-1.ended-early-68min/`)*. F1, the untimed 15 s outage, passes 6 of 6 because its outage always falls at the same harmless point between renewals.
  - **Second trigger, confirmed: a cut between the leader and its generators (E2, E2S, E2W).** A leader cut off from every generator for about 113 s, with PostgreSQL still reachable, keeps its lease, so no other controller takes over. The run is recorded FAILED about 40 s after the cut begins. When the links come back, all four generators refuse the leader's epoch renewals ("execution generation has expired; a higher generation is required", 580 to 622 warnings per repetition) and it has no usable generator for another 164 to 166 s: 12 of 12 repetitions, both policies *(observed: `evidence/E2S/`, `evidence/E2W/`, run after the merge; the 20 stored E2 repetitions show the same state up to the end of their shorter watch, 125 to 126 s after the links were restored)*.
    - **Starts.** With a start request every 10 s from the moment the links are restored (E2S), 93 requests were refused in 6 repetitions, 15 or 16 in each. 91 got HTTP 500 and left their test FAILED; the controller's log has "no reachable generator targets configured" for each. 2 got 409 ("no compatible generator target is available … has 0 available VUsers") and left their test QUEUED: the very first request of one repetition, 0.2 s after the links were restored, and one 148 s after; both were answered by the leader while still on its old term, so this is a second way the same state refuses a start. The last refusal came 145.7 to 156.0 s after the restoration. The lab holds a request for up to 10 s while no leader is admitted, which covered the hand-over, so none was answered during it. The first start was accepted 164.4 to 166.3 s after the links were restored, and that test ran to COMPLETE, 6 of 6.
    - **Left alone** (E2W, no start request until the term had changed): the same timing. The leader released its term by itself ("idle execution generation released", once in every repetition), no controller was admitted for 3 to 10 s, and the same controller took the lease again one generation higher 163.2 to 164.1 s after the links were restored (the lease row's acquisition time; the once-a-second sample first shows it at 164.9 to 165.5 s). The first start was then accepted, 165.9 to 167.7 s after the restoration in five repetitions and 180.5 s in one where the lab's database was slow at that moment, and ran to COMPLETE, 6 of 6. Retrying neither shortens nor lengthens the wait; each attempt only costs a test.
    - **What the leader waits for.** The failed run's archive. By the code the store refuses the release while there is any `archive_finalization_jobs` row, or a collection intent that is neither resolved nor exhausted *(code: `pkg/storage/sqlite_idle_execution_lease.go:21-30`)*, a condition the description above leaves out. In all 12 repetitions the collection failed once about 23 s before the links were restored; the finalization row appeared 95 to 100 s after the restoration, two minutes after that failed attempt, and was gone by 155 to 162 s (E2W, sampled every 2 s); the release followed within seconds, and the failed run's report then answered 200 (R-20). The cut starts at the same point of the minute in every repetition, so 165 s is one point, not a range. By the code a collection is retried on a one-minute tick and no sooner than a minute after its last attempt, which here meant two minutes after the failed one, and the finalization sweep runs once a minute *(code: `pkg/api/archive_collection_retry.go:28, 78, 121`; `pkg/api/archive_finalization_outbox.go:20`)*. *(hypothesis: the same wait accounts for the 129 s after a continue-policy run above.)*
    - **In all,** counted from the start of the cut the installation could not start a test for about 4 min 40 s, 2 min 45 s of it after the fault was gone. (No start was sent during the cut itself; that part follows from the leader reaching no generator.) A leader that is killed is replaced in about 28 s (R-17).
- **Repro.** `make ha-lab-scenario SCENARIO=F1T ARGS="--reps 1"`; for the generator-partition trigger, `make ha-lab-scenario SCENARIO=E2S ARGS="--reps 1"`.
- **Proposed fix.** Three separate things. Let a leader that still holds its lease re-bind its own generators after an epoch lapse (a same-owner term renewal that does not wait for the fleet to be idle), or keep refreshing the epoch for as long as the lease itself is valid. Do not record a run FAILED for "generator lost" while its generators are provably still running it under the continue policy. And a start that is refused because no generator is usable must leave the test startable and answer 503 with `Retry-After`, not 500. For the generator-partition trigger the first of these also means not making the leader wait for the archive cadence: wake the collection retry and the finalization sweep when the generators answer again, or let the same controller renew its term without first finishing archive work that stays on its own disk either way.

### HA-BUILD-1 (S2, release): neither container image builds from `main`

- **What.** `.dockerignore` drops `**/testdata/**`, and `pkg/storage/schema_golden.go:34-36` embeds `testdata/schema-head.*.json` *(code)*.
- **Observed.** `docker build -f Dockerfile .` fails with "pattern testdata/schema-head.postgres.json: no matching files found", for the controller and the generator image *(observed: build log, 2026-11-27; the lab builds with its own ignore file, `scripts/ha-lab/lab.py`)*.
- **Repro.** `docker build -f Dockerfile .`; `go test -tags ha_audit_regression -count=1 ./deployments/docker/`.
- **Proposed fix.** Re-include the two golden files in `.dockerignore`, or move them out of `testdata`. Add an image build to the gates that run on `main`; none caught this.

### HA-01 (S3): on involuntary lease loss the old leader tries to stop continue-policy runs

- **What.** Handoff is marked only on graceful shutdown and on recovery give-up. The watchdog and renew-error step-downs go straight to teardown, which sends every run a tokenized Stop *(code: `pkg/api/runner_shutdown.go:266, 428-448`; `pkg/api/server.go:849-859, 2518`; `pkg/api/execution_recovery.go:71`)*.
- **Observed.** The Stop is sent and rejected ("execution generation session has expired"), because by then the generators' epoch has lapsed (it is granted 2 s shorter than the lease, by the code); the run is then adopted and completes, 3 of 3 with the leader cut off from PostgreSQL only *(observed: `evidence/E1/continue/`; the old leader's log has "failed to tear down stale runtimes")*. The outcome is right. It rests on that ordering, and the old leader logs an ERROR for every run it failed to stop.
- **Repro.** `make ha-lab-scenario SCENARIO=E1 ARGS="--policy continue --reps 1"`, then read the old leader's log in `raw/logs/`.
- **Proposed fix.** Mark adoptable continue-policy runs as handed off on every loss path, as the graceful path does, and skip the Stop for them.

### HA-02 (S3): the Controller-failover record overstates or omits the unobserved gap

- **What.** The gap is "adoption time minus the successor's in-memory live-metrics timestamp". A follower keeps the copy of the run it first loaded and does not reload history while the row identity is unchanged, so that timestamp is near the run's start, not the last sample the dead leader recorded *(code: `pkg/api/run_adoption.go:1008-1011, 947-977`; `pkg/api/persistence.go:1111-1116, 1285`; `pkg/api/run_continuity.go:69-71`)*.
- **Observed.** With the leader killed 30 s into the run the record said 57 to 58 s where the observer saw 15 to 29 s; killed 90 s in, it said 117 to 118 s against 28 to 29 s observed (`evidence/B3/continue/`, `evidence/B3L/continue/`). The error equals the run's age at the failover, so it grows with run length. After a SIGTERM the record said 37 s for an 8 s handover (`evidence/C1/continue/`). A leader killed after the load had finished, while archives were being collected, produced a report that states 146 s unobserved for a 120 s run (`evidence/B9/continue/rep-1/raw/report.csv`). In 7 repetitions the record had no gap and no last-observed time at all (one each in B2, B3, B4, D2, D3, J5, K5). I7 allows the record to be off by 10 s and fails in 71 of the 109 repetitions where it is applied. It passes where the successor had loaded the run recently: after a second failover (G1 9 of 10; G1b, G1c, G8, D4), a graceful recreate (C3), or a 45 s PostgreSQL outage (47 s reported, 46 s observed, `evidence/F2/continue/`). G3 passes inside the tolerance with the gap overstated by 9 to 10 s. I7 is not applied in B5, B6, B9, B10, H4, J5e and G6, so a PASS in those rows says nothing about the gap; the 146 s example above is from one of them.
- **Repro.** `make ha-lab-scenario SCENARIO=B3L ARGS="--reps 1"`; `go test -run TestFailoverGap -count=1 ./pkg/api/` (fixed; the test moved to the ordinary suite).
- **Proposed fix.** Take the start of the gap from durable data the dead leader wrote (the newest history sample for the run, or the prior term's last lease renewal), not from the successor's memory, and never omit the gap for an adopted run.

### HA-06 (S3): `SetThroughputCap` is not fenced by the epoch session

- **What.** The RPC validates the run token and the staged generation only, so a deposed leader can still change the cap of an orphaned run, and the cap is applied to the engine *(code: `pkg/distributed/generatorrpc/throughput_cap.go:47-74`)*.
- **Repro.** `go test -tags ha_audit_regression -run TestHAAuditThroughputCapIsFencedAfterEpochLapse -count=1 ./pkg/distributed/generatorrpc/`.
- **Proposed fix.** Apply the same epoch-session check as the other run-mutating RPCs.

### HA-08 (S3): a Redis outage turns readiness to 503 on every replica

- **What.** The cache probe is `not_ready` for a remote backend, and the HA manifests use that route as the readiness probe *(code: `pkg/api/readiness.go:420, 752-755`)*.
- **Observed.** With Redis stopped for 60 s every controller answered 503 on `/api/v1/system/readiness` for the whole outage, in 6 of 6 repetitions, while the lease held (one generation throughout) and the run completed with no dip *(observed: `evidence/F7/`, I11 `readiness_during_outage`)*. On Kubernetes that removes every controller from the Service for the length of the outage *(hypothesis; not observable in Docker)*.
- **Repro.** `make ha-lab-scenario SCENARIO=F7 ARGS="--reps 1"`. The scenario fails on I11.
- **Proposed fix.** Report the cache as degraded, not as not-ready, when the lease store is healthy; keep 503 for PostgreSQL.

### HA-09 (S3): Redis failure fails closed on mutation paths

- **What.** A mutating request with an `Idempotency-Key` gets 503 while Redis is down; start, stop and abort are not exempt. Reverse generators cannot reconnect, and local login and the CI token exchange fail *(code: `pkg/api/middleware.go:509-546`, re-read; the rest is one reviewer's lead)*. Not exercised in the lab: the lab's write probe carries no key.
- **Proposed fix.** Exempt stop and abort, so a run can always be stopped; document the rest as a Redis dependency.

### HA-10 (S3): the Redis fan-out subscription is attempted once per process

- **What.** A controller that starts while Redis is unreachable never relays leader events to its WebSocket clients *(code: `pkg/api/server.go:2806-2811`; one reviewer's lead, not re-read, not exercised)*.
- **Proposed fix.** Retry the subscription with backoff.

### HA-13 (S3): no operator-visible leader identity or term

- **What.** `GET /api/v1/system/execution-readiness` says whether this replica is the admitted leader and whether it is recovering. Nothing names the leader or its generation: no API field, header or metric. The lease row and the EndpointSlice annotations are the only places to read the term *(code: static item 14)*. The lab observer had to read the lease row directly.
- **Proposed fix.** Add the holder and generation to the execution-readiness body and export them as a metric.

### HA-14 (S3): a recovery panic releases the lease before loss cleanup

- **What.** The panic path releases the lease first, with no handoff and no cooldown; another replica can lead while this one still holds its runs *(code: `pkg/api/execution_leadership.go:687-706`)*.
- **Repro.** `go test -tags ha_audit_regression -run TestHAAuditRecoveryPanicReleasesLeaseOnlyAfterLossCleanup -count=1 ./pkg/api/`.
- **Proposed fix.** Run loss cleanup before the release and apply the recovery cooldown.

### HA-18 (S3): a run aborted by a controller shutdown sends no notification

- **What.** A leader that is stopped gracefully stops its fail-policy runs itself and records them ABORTED. `test_aborted` is broadcast but is not a notification event that can be subscribed to *(code: `pkg/api/notifications.go:39-47`; `pkg/api/testexecution.go:3066, 6388`)*.
- **Observed.** With a webhook subscribed to `test_complete` and `test_failed`, a SIGTERM to the leader ended the run ABORTED and the sink received nothing, 3 of 3. The same webhook fired exactly once after a SIGKILL under either policy and with no failover *(observed: `evidence/J5c/fail/`, `evidence/J5/`, `evidence/J5a/`)*. A rolling restart of the controllers therefore ends every fail-policy run without telling anyone *(observed: `evidence/C2/fail/`, ABORTED 3 of 3)*.
- **Repro.** `make ha-lab-scenario SCENARIO=J5c ARGS="--policy fail --reps 1"`.
- **Proposed fix.** Make `test_aborted` a notification event, or send `test_failed` when the abort was the controller's and not the user's.

### HA-11 (S4): a follower's 503 cannot be told from any other 5xx

- **What.** The reason reaches only the log, at ERROR level, once per rejected request; the body is the generic envelope, with no `Retry-After` and no leader hint *(code: `pkg/api/handlers.go:37-43, 2459-2464`)*.
- **Observed.** Followers answered 503 to stop, scale and create and 200 to reads *(observed: `evidence/A4/`)*. In the lab the once-a-second write probe filled the followers' logs with ERROR lines.
- **Proposed fix.** A machine-readable reason and `Retry-After`; log at INFO.

### HA-12 (S4): `AcknowledgeEvidence` carries no generation or token

- **What.** The RPC deletes generator evidence without a term check *(code: `pkg/distributed/generatorrpc/archive_browser_har.go:234`; one reviewer's lead, not re-read)*.

### HA-15 (S4): the existing failover harness polls a route that does not exist

- **What.** `scripts/ha-failover-harness.sh:126` polls `/api/v1/health`; the route is `/api/v1/system/health`. The harness always waits its full 40 s per controller *(code)*.

### HA-16 (S4): every continue-policy run keeps its continuity checkpoint after it ends

- **What.** No code path clears `tests.continuity_checkpoint_json` when a run becomes terminal; every write replaces it with a new sealed checkpoint *(code: `pkg/storage/sqlite_tests.go:1560`; callers in `pkg/api/run_continuity.go` and `pkg/api/run_evacuation_*.go`)*. The report's failover record is read from it, which may be why it is kept *(hypothesis)*.
- **Observed.** 229 of the 232 continue-policy repetitions that reached a terminal state kept the checkpoint row, with or without a failover; the other three are the K2 repetitions, which have no wrapping key. No fail-policy run has one *(observed: I9 metric `terminal_runs_holding_a_checkpoint` in every `verdicts.json`)*.
- **Proposed fix.** At the terminal transition keep the failover record and drop the sealed token and shard map.

## 6. Risks and fragilities

Correct today, brittle. R-01 to R-16 are from the code reading
(`docs/qa/ha-audit/STATIC_FINDINGS.md` section 3 has the lines); the last
column says what the lab added. R-17 to R-19 come from the lab. R-20 comes
from the stored evidence, the code and the follow-up run in section 4.

| ID | Risk | What the lab added |
|---|---|---|
| R-01 | Renewal has no timeout and no connection of its own, and every fenced write locks the single lease row for its whole transaction. A stuck fenced transaction or an exhausted pool demotes a healthy leader. | Confirmed and promoted to a defect: HA-19. |
| R-02 | A re-acquired lease is held but unusable while loss cleanup is pending, with no bound if teardown hangs. | Not exercised. |
| R-03 | Admission opens before adopted runs are resumed, so API calls and the scheduler can interleave with resume. | Not exercised: adoption takes about 20 ms in the lab. |
| R-04 | Leadership ping-pong: a data-borne recovery failure moves the lease between replicas every few minutes, each cycle raising the generation; the panic path has no cooldown at all. | Seen with mismatched wrapping keys: the lease moved every 130 s between the two surviving controllers for the 19 minutes watched, generation 1 to 10, nobody admitted (HA-05, `evidence/K3/continue/`). |
| R-05 | The real adoption budget is 15 to 20 s after acquisition, not the 45 s grace. | One dead generator spends the 15 s in full: admission 42.6 to 43.1 s after the leader's death, 9 of 9 (HA-03). |
| R-06 | `APEXLOAD_GENERATOR_RUN_SUPERVISION_TTL=30s` (allowed) lets the supervision deadman fire before the epoch lapses, so a continue-policy run would be killed, not orphaned, in part of all leader deaths. | Not exercised; the lab used the 60 s default. |
| R-07 | An orphaned run cannot be stopped or re-bound by its own still-current leader: a same-generation claim is rejected once the epoch has lapsed. | After a generator partition healed, the leader gave up its term and took the lease again one generation higher, with admission closed for about 4 s, in every repetition of E3 and E3T (I12 fails there for this reason; `evidence/E3/continue/`). The same rule is behind defect HA-20, where the follow-up run saw admission closed for 3 to 10 s. |
| R-08 | A partitioned generator of a loss-tolerant run is orphaned, not stopped, while the controller may be moving its VUsers elsewhere. | A generator cut off from a loss-tolerant run kept sending for 25 s (fail policy) or 70 s (continue policy); its replacement started 120 or 135 s after the cut, so the two never sent at once (`evidence/E3T/`). |
| R-09 | The orphan grace is re-armed in full at every failover; there is no cumulative cap. | Consistent with G8 and the chaos loop, where runs survived several failovers in a row. |
| R-10 | Generator state that fails closed for good: a generation that goes backwards (database restore) is rejected until the state file is deleted; a wiped state directory restarts at generation 0. | Not exercised. |
| R-11 | Fail-policy runs are not FAILED within 30 s. Load stops within the lease, but the row stays STOPPING until a successor is admitted, 30 s more have passed and every generator has accepted a new-term claim. | Row FAILED 56.5 to 61.7 s after a SIGKILL (p50 57.7 s, n = 28); load had stopped at 23 to 26 s. |
| R-12 | The supervision "stopped" proof is written at detach, before VUsers exit. | Not exercised. |
| R-13 | A scheduled run due during a failover can be skipped under the default missed-run policy. | Not exercised (scenario J1 not built). |
| R-14 | Confluence publication completion has no owner check. | Not exercised. |
| R-15 | HA start-up requires only PostgreSQL. Redis, a shared archive store and a wrapping key are not checked. | With no wrapping key, launch preflight warns and a continue-policy run behaves as fail, 3 of 3 (`evidence/K2/continue/`). With SQLite the controller refuses to start (`evidence/K1/fail/`). |
| R-16 | Generators log nothing for an epoch claim, a generation change, an adoption or a fence. | True in the lab: generator behaviour had to be read from the persisted epoch file and from the target's counts. |
| R-17 | Takeover is bound by the lease TTL, and anything that delays the successor adds a full cycle. | Successor admitted after: one SIGKILL 26.7 to 30.8 s (p50 27.9, n = 68); SIGKILL while idle 23.1 to 24.2 s; SIGTERM 0.7 to 8.9 s; a second failover during adoption 26.8 to 68.0 s (p50 58 s under fail); successor paused mid-adoption 27 to 68 s (59 to 68 s under the continue policy); one generator dead 42.6 to 43.1 s (HA-03); lease row locked 40 s by another session 40.6 to 40.9 s; every controller down 20 s 32.7 to 34.7 s. The 15 to 20 s adoption budget (R-05) starts at acquisition, so each of these is also how long a continue-policy run's generators wait. |
| R-18 | A graceful controller stop ends every fail-policy run as ABORTED, and fail is the default policy. The deployment lease guards against that only when the upgrade procedure takes it (it is refused while tests are active, `pkg/api/handlers_deployment_lease.go:93`); a restart outside that procedure aborts the runs. | Rolling restart of all three controllers: ABORTED 3 of 3 under fail, COMPLETE 3 of 3 under continue (`evidence/C2/`). |
| R-19 | At the edge of the TTL the outcome is a coin toss. | Leader killed 0.15 s after the start request: the run was lost in 1 of 3 (it was still INITIALIZING) and adopted in 2 of 3 (`evidence/B5/continue/`). A 3.1 s one-way latency to PostgreSQL: FAILED 1 of 3 (`evidence/E6-31s/continue/`). 50% packet loss on the leader's private interface for 60 s: FAILED 1 of 2 (`evidence/E7-50/continue/`); 5% changed nothing. |
| R-20 | A failed run's archive work is retried on a one-minute cadence, and until it is done the leader cannot release a term its generators refuse. | From the stored evidence, the code and the follow-up run. The store refuses the idle-term release while there is any `archive_finalization_jobs` row, or a collection intent that is neither resolved nor exhausted (`pkg/storage/sqlite_idle_execution_lease.go:21-30`). A collection is retried on a one-minute tick and no sooner than a minute after its last attempt (`pkg/api/archive_collection_retry.go:28, 78, 121`); a finalization waits for the next one-minute sweep, which logs each failure (`pkg/api/archive_finalization_outbox.go:20, 1040-1045`). In the matrix one finalization row was still there when the watch ended in 24 of the 433 valid repetitions. E2, 20 of 20: 200 to 207 s after the run was recorded FAILED and 125 to 126 s after the links were restored, with both report routes still answering 404 "archive not found" (`evidence/E2/`). B6 under the fail policy, 3 of 3: 60 to 61 s after the run was recorded FAILED (`evidence/B6/fail/`). `F1T/fail/rep-6`, the stuck repetition of HA-20: a different case, the run was still RUNNING and the sweep failed once a minute, 20 times. Every other repetition ended with no finalization row. The follow-up run watched the E2 case to its end: the row is written 95 to 100 s after the links are restored, is gone by 155 to 162 s, and none is left when the watch ends; the failed run's report answers 200 at the lab's next request, 12 of 12 (`evidence/E2W/`, `evidence/E2S/`). So the row is not leaked. What it costs is the wait described under HA-20. I9 reports the count and does not judge it. Not established: why B6 ended with a row (its watch ended 60 s after the run did, which may be before the first sweep). |

## 7. Gaps that need AKS or multi-node validation

The lab is one Docker host. It cannot show anything in this table. The right
column maps each gap to `docs/NODE_FAILURE_READINESS_PLAN.md`.

| Gap | Why Docker cannot show it | Plan section |
|---|---|---|
| Node loss (kubelet NotReady, eviction after the toleration period, rescheduling) | `docker kill` ends a process at once; a lost node leaves pods "running" in the API for minutes, and the replacement controller starts on another node only after eviction. Takeover time here assumes two standbys already running. | 1 (recovery contract and harness), 8 (qualification matrix) |
| Probe-driven restarts and Service membership | Docker health checks restart nothing and remove nothing from a Service. The readiness results here (503 during a PostgreSQL or Redis outage, HA-08) become "no endpoints" on AKS, which this lab cannot observe. | 2 (liveness vs dependency health) |
| The real ingress | The edge is HAProxy checking `execution-readiness` every second. The AKS ingress controller, its probe period and its retry behaviour decide how long clients see 503 after a failover. | 1, 8 |
| KEDA and fleet scale-out during a failover | Only the gauge was checked (leader-only export, I13). Whether KEDA scales down a fleet while demand is unpublished for 28 s was not. | 4 (KEDA demand and recovery headroom) |
| Controller and generator lost together on one node | G5 and H1 approximate it with two kills. Pod rescheduling, the generator's state directory on a new node and reservation moves were not exercised. | 5 (combined controller and generator loss) |
| Generator state on persistent volumes | The durable fence and epoch state live on container-local volumes that survive a restart here by construction. Re-attach time and a wiped volume (R-10) need real storage. | 6 (permanent-worker and storage recovery) |
| Object-store failure at finalize | The lab uses the filesystem archive backend on a shared volume (scenario J7 blocked). | 3 (archive lookup), 6 |
| Managed PostgreSQL failover | F2 stops PostgreSQL for 45 s. A managed switchover resets connections, may change the endpoint and can move the database clock; the lease expires by that clock (static item 2). | 8 |
| Clock skew between nodes | Containers on one kernel share a clock (scenarios I1 and I2 blocked). | Not in the plan; add to 8 |
| Rolling upgrade under a PodDisruptionBudget, mixed controller versions | C2 and C3 restart controllers in turn on one build. K4 (mixed builds) is blocked: the only older controller image predates the baseline reseal. | 8 |
| Scale | The matrix ran 20 VUsers on 4 generators. The adoption budget is 15 s for all generators together (R-05); the scale run in section 4 is still one host. | 5, 8 |
| Report accuracy on real telemetry | Completeness was `needs_review` in most lab runs for a reason unrelated to failover (no telemetry source in the lab), so the interaction of failover with the completeness score was not exercised. | 7 (report recovery and partial results) |

## 8. Deck corrections

Slides "HA Leadership & Failover" and "Failure Modes & Recovery" of
`apex-load-overview-v29`. The audit worked from the claims as listed in the
audit brief (C1 to C24), not from the slide file, so the "says" column is the
brief's wording. Statements not listed here are supported as written (C1, C2,
C10, C24).

| Claim | The deck says | Problem | Proposed wording |
|---|---|---|---|
| C3 | Followers serve reads and the dashboard. Execution writes return 503. | Imprecise. Followers also accept schedule and timeslot edits, settings and job creation; and the 503 does not say why. | "Followers serve reads and the dashboard, and refuse every run operation with 503. Send run operations through the leader-routing ingress." |
| C4 | … reloads tests → reconciles provisioning and capacity → **admitted** (resume adopted runs first …) | Order overstated. Provisioning and capacity reconciliation run after admission, and admission opens before adopted runs are resumed. | "… reloads tests (fail-policy → FAILED; continue-policy → adopt) → **admitted** → resumes adopted runs, reconciles provisioning and capacity, then the scheduler, replay and recorder." |
| C5 | A leader steps down when renewals fail for 30 s or the lease is lost. On loss: continue-policy runs are handed off, others are stopped. | Two inaccuracies. The clock starts at the last *successful* renewal, so two failed renewals are enough (HA-20). Handoff happens only on a graceful stop; on an involuntary loss the old leader tries to stop every run and the generators refuse it. | "A leader steps down 30 s after its last successful renewal. Its generators stop obeying it at about the same moment (their own deadline is 2 s shorter by design): fail-policy load stops, and continue-policy runs keep running for 45 s and wait for a new leader. The old leader can no longer command them. Renewals are 10 s apart, so a database outage of little more than 10 s can be enough." |
| C6 | Every generator call carries the leader's generation … Work from an older leader is rejected. | Overstated until HA-06 and HA-12 are fixed: `SetThroughputCap` and `AcknowledgeEvidence` are not fenced. | "Every call that starts, stops or re-binds a run carries the leader's generation, and generators reject an older one." |
| C7 | Load stops within ≤ 30 s of the leader dying, and in-flight runs end FAILED. | True; say what was measured and when the status changes. A graceful stop gives a different status. | "Fail policy (default): load stops about 25 s after the leader dies (16 to 28 s in the lab, never 30 s). The run is marked FAILED about a minute after the failure, once a new leader has confirmed every generator stopped. A leader that is shut down cleanly ends the run ABORTED." |
| C8 | Generators orphan and keep load for ≤ 45 s. The new leader adopts in one epoch claim … | True in the common case; the slide omits the two limits that decide it. | "Continue policy (opt-in): generators keep the load running for up to 45 s without a controller. A standby takes the lease about 28 s after the leader dies and then has 15 s to reach every generator of the run in one claim each; the run then completes. If nothing adopts, generators stop about 70 s after the failure." |
| C9 | Measured with kill -9 on Postgres: load never dropped, 24–32 s went unobserved, and the archive matched a no-failover run within 0.2%. | The conditions are missing, the range is narrower than what a paused leader or a database outage produces, and the report's own gap figure is not reliable (HA-02). | "Measured in a Docker lab (kill -9 of the leader, two standbys, 120 s runs at 80 requests/s, 37 runs): load never dropped to zero, the run went unobserved for 15 to 29 s (median 28 s), and the archive matched the requests the target received within 0.04%. A paused leader or a database outage gives a longer unobserved window (27 to 53 s measured)." |
| C11 | Adoption needs Postgres plus a wrapping key. Otherwise launch preflight warns and the run behaves as fail. | True for a missing key. Silent on a wrong key, which today blocks recovery on every replica (HA-05). | Add: "All controllers must share the same wrapping key." Do not present continue as production-ready until HA-05 is fixed. |
| C12 | Graceful shutdown hands continue-policy runs off and releases the lease immediately. | "Immediately" describes the release, not the takeover; and the slide does not say what happens to the other runs. | "Graceful shutdown hands continue-policy runs to a standby, which takes over within 10 s (1 to 9 s measured); fail-policy runs are stopped and end ABORTED." |
| C13 | Runs no successor can adopt end FAILED once every generator proves it stopped; an audited admin attestation covers generators that are gone. | False today for continue-policy runs whose generator is gone: they stay STOPPING and the attestation is refused (HA-07). | Until HA-07 is fixed: "Fail-policy runs interrupted by a failover end FAILED once every generator proves it stopped; an audited admin attestation covers generators that are gone." |
| C14 | PostgreSQL down: … The leader can't renew, steps down after 30 s, and tears down its runs. Leadership resumes on its own after recovery. | Overstated for short outages and for continue-policy runs. | "PostgreSQL down: readiness → 503, liveness stays healthy, no restart cascade. An outage shorter than one renewal interval (10 s) cannot harm a run (from the code). A longer one can: 15 s was harmless or not depending on where it fell between renewals, and when it spanned two renewals it stopped fail-policy runs about 23 s in (measured, for an outage that began 8 s after a renewal, so about 31 s after the last renewal that worked). Continue-policy runs survive an outage long enough to move the lease (45 s measured) and, until HA-20 is fixed, can fail in a shorter one. Leadership resumes by itself after recovery." |
| C15 | Redis-only outage: the lease holds and runs continue. | True, and incomplete: the installation looks down while it is running. | "Redis-only outage: the lease holds and runs continue. Until HA-08 is fixed every controller reports not-ready for the length of the outage, and requests that carry an `Idempotency-Key` are refused." |
| C16 | The generator stops the run when its leases lapse and writes a durable fence. Continue-policy runs orphan first. | True; give the times. | "Controller ↔ generator partition: generators stop a fail-policy run about 25 s after losing the controller, and a continue-policy run about 70 s after (the 45 s adoption grace first). The run ends FAILED." Until HA-20 is fixed, add that the controller needed a further 2 min 45 s in the lab after the partition healed before it could start a test. |
| C17 | With "Tolerate generator loss" the pod is fenced and its shards move — except when it was lost while no leader existed. | The shards do move, but a run whose generator actually died still ends FAILED at the archive stage (HA-17), and the move takes 80 to 135 s, during which the run is short of that generator's load. | "With "Tolerate generator loss" a lost generator is fenced and its share moves to a spare 80 to 135 s later — except when it was lost while no leader existed. (Add only after HA-17 is fixed: "and the run completes".)" |
| C18 | Only the leader publishes KEDA fleet demand, and stale demand expires. | The first half was observed; the second is from the code only, and KEDA's reaction was not tested. | Keep, and do not claim tested scale-down protection during a failover. |
| C19 | Root-cause jobs: … taken over if the leader fails … | Imprecise: takeover is by the job's own 5-minute lease, not at failover. Not tested. | "… picked up by another controller when the job's 5-minute lease expires (3 to 5 minutes after a leader failure) …" |
| C20 | The supervision deadman lease is 30–60 s TTL … | True. At the 30 s end of the range the deadman can fire before the generators orphan the run (R-06). | "… 60 s by default (30 s minimum; at 30 s a continue-policy run can be ended during a failover instead of handed over) …" |
| C21 | Run reports contain a Controller-failover section (gaps, generation, generators adopted or finished) and a Completeness section; partial results are never labeled complete. | The gap is wrong or missing (HA-02). Completeness does not look at the failover: an adopted run can be labelled complete. | Until HA-02 is fixed, drop "gaps". "Runs that ended in failure are labelled incomplete" is what was observed. |
| C22 | … the leader recovers orphaned local archives on startup. | Imprecise: it is a one-minute leader-only loop, not a start-up pass. Object-store failure was not tested. | "… and is retried every minute by the leader, which also picks up archives a previous leader left behind." |
| C23 | A deployment lease blocks new test starts during an upgrade, except that deployment's own smoke run. | The block was observed across a failover; the exception was not testable. Worth adding what protects runs already in flight. | Add: "The lease cannot be taken while tests are running. A controller restart outside that procedure ends fail-policy runs as ABORTED." |

Two statements the slides should add, because the evidence supports them and
operators will ask:

- **How long is a failover?** "A standby is leading about 28 s after a leader crash (22 to 31 s measured), and within 10 s of a clean shutdown. Add a full cycle for every further fault: about 58 s if the first successor also dies."
- **What must be true for continue to work?** Standby controllers already running, the same wrapping key on all of them, every generator of the run reachable by the successor within 15 s of takeover, and healthy database latency on every controller that has recently led (HA-19).

## 9. Limits of this audit

- **One machine, ten lab copies.** The matrix ran on up to ten parallel lab instances. The host froze the Docker VM for 2 to 3 s every few minutes (first traced to Go builds on the host, later also seen without them), and for up to 10 s a few times late in the day; unrelated instances show the same empty second at those moments. A repetition in which the once-a-second Docker poll ran more than a second late is INVALID and was rerun. A shorter freeze (one Docker call over 1 s) does not invalidate and changes no verdict; a failed load check with low seconds within 2 s of one carries a note, and such a repetition was rerun by hand. 31 of the 433 valid repetitions contain at least one short freeze; none of them has a failed load check with low seconds beside it. In the matrix 68 attempts were set aside as INVALID; all but the last soak attempt were rerun.
- **Tooling changed during the run.** Review findings and the freeze rule changed the checker while the matrix was running. Every stored repetition was re-evaluated with the final checker (`summarize.py --recheck`), but scenario code differs between early and late repetitions of a few scenarios; `meta.json` records the tooling hash per repetition. Two early sets (an overloaded start and a pre-review start) were discarded whole and are not counted.
- **Short runs, small load.** 120 s runs at 80 requests/s. Effects that grow with run length were only seen where a scenario was built for them (B3L, the soak).
- **Polled, not traced.** I1 samples admission once a second. Two leaders admitted for less than a second between samples would be missed by the poll; the lease-row checks (generation monotonic, one owner per generation) and the generators' persisted epochs do not have that gap.
- **Not exercised.** Authentication and mTLS, Kubernetes, the object-store archive backend, browser sessions, scheduled runs, RCA jobs and recorder sessions. Section 4 lists each blocked scenario with its reason.
- **Found after the lab had been taken down, then run.** R-20 and the generator-partition part of HA-20 were first read out of the stored evidence, where the watch had ended before the leader recovered and no start had been sent. Twelve further repetitions (E2S, E2W) closed that. They cover one length of cut (about 113 s) at one point of the one-minute archive cadence, so the 165 s is a single measurement; a cut shorter than the generators' epoch and other points of the cadence were not run. Why B6 under the fail policy ended with a finalization row is still open.

## 10. Reproduce

```bash
make ha-lab-build
make ha-lab-scenario SCENARIO=B3 ARGS="--policy continue --reps 3"
python3 scripts/ha-lab/summarize.py --recheck          # the matrix in section 4
python3 scripts/ha-lab/summarize.py --failures         # one example per failing invariant
make ha-lab-down
```

Evidence for one repetition is in `docs/qa/ha-audit/evidence/<scenario>/<policy>/rep-<n>/`:
`meta.json` (what was run, with which images and tooling) and `verdicts.json`
(every invariant with its numbers) are tracked; `raw/` (timeline, events,
target counts, controller and generator logs, the run report) is not.
