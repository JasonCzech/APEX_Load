# HA leadership and failover: static findings

Status: Code reading of `origin/main` at `3e7ff14eb` (2026-11-27), with the lab's cross-checks added.
The audit report is [`docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md`](../reviews/ha-leadership-failover-audit-2026-11-27.md); it has the repro steps, numbers and proposed fixes.

Four reviewers read the code in parallel (leadership and lease SQL; controller
adoption and epochs; generator epochs and orphaning; leader-gated workers, routes
and side effects). Their reports are leads, not verdicts. The **Checked** column
says what was done with each lead afterwards:

- **Re-read**: the cited lines were read again by the audit lead and say what the finding says.
- **Lab**: a Docker scenario reproduces it (scenario ID given; evidence under `docs/qa/ha-audit/evidence/`).
- **Lead only**: reported by one reviewer and not re-read; treat as unconfirmed.

Classification: **correct**, **defect**, **risk** (correct today, fragile), or
**lab** (cannot be settled by reading).

## 1. Answers to the fourteen audit items

### 1. Lease atomicity: correct

Acquire and renew are one transaction: read the database clock, then one
`INSERT … ON CONFLICT(name) DO UPDATE … WHERE (expires_at <= now OR owner_id = me)
AND generation > 0 AND (owner_id = me OR generation < max)`
(`pkg/storage/sqlite_schedules.go:1612-1629`; the same code serves PostgreSQL
through the dialect rewrite). Zero affected rows means "not acquired"
(`:1637-1655`); the term is read back inside the transaction (`:1658-1669`).
Under PostgreSQL's default READ COMMITTED a second contender re-evaluates the
`WHERE` against the committed row and updates nothing, so two controllers
cannot both win.

The generation rises by one on every change of owner token and stays put on a
same-owner renewal (`:1622`). The owner token is `<controller id>/<process
nonce>/<attempt>` and rotates on every acquisition attempt
(`pkg/api/execution_leadership.go:154-161, 291-292`), so re-acquire, expiry
takeover and a restarted process all advance the generation. Release keeps the
row and sets `expires_at = updated_at` (`sqlite_schedules.go:1684`), so the
sequence never restarts at one. Checked: re-read; lab A1, B1, B3 (generation
strictly increasing in every repetition so far).

### 2. Time source: correct, with three risks

Expiry is judged by the database clock; the `now` argument is ignored
(`sqlite_schedules.go:1595, 1612`). The holder's local deadline is the time the
renewal request was *sent* plus the TTL, on Go's monotonic clock
(`execution_leadership.go:285, 362, 490-495`), and a reply that arrives after
that deadline is discarded and its row released (`:365-376`). The local deadline
is therefore never later than the database expiry: the holder stops before
another replica can acquire. Controller wall-clock skew or jumps do not enter
the decision. Checked: re-read.

Risks: the lease expires by the *PostgreSQL* wall clock, so a forward step on
the database host (or failover to a primary whose clock is ahead) ends a term
early and the holder learns at its next renewal, up to 10 s later (database
fencing still holds); one call site strips the monotonic reading
(`pkg/api/distributed_epoch_recovery.go:83`, `l.now().UTC()`); and the margin
between local deadline and database expiry is only the request latency.
Checked: lead only for the first and third, re-read for the second.

### 3. Check-then-act gaps

Fenced at the point of effect (lease term checked in the same transaction or by
the generator): test start and terminal rows, continuity checkpoint, adoption
intent, schedule occurrence claims, archive catalog commit, RCA completion,
EndpointSlice publish, and every run-mutating generator RPC except two (see
HA-06, HA-12).

Guarded only by an earlier leadership check, so a deposed leader can still emit
them: webhooks already handed to the dispatcher, threshold-alert webhooks from
metric ticks between resume and teardown, Confluence page updates, telemetry
delivery claims, RCA job claim rows, Redis run snapshots and fan-out publishes.
Not leader-gated at all: Power BI publish, recorder sessions, deployment-lease
writes. Checked: lead only, except the two generator RPCs (re-read).

### 4. Renewal stall

The renewal call takes no context and no timeout
(`execution_leadership.go:307`; `sqlite_schedules.go:1607`), on the shared
connection pool; PostgreSQL statement and lock timeouts are opt-in. A one-second
watchdog and every `IsLeader()` call compare the monotonic clock with the local
deadline (`:241-262, 198-224`), so a wedged renewal cannot keep the leader bit
past the TTL.

Worst cases (T0 = send time of the last good renewal):

- Process frozen 35 s from just before the next renewal: thaw at about T0+45.
  A successor may hold the lease from T0+30. Every gate closes on first use
  after the thaw and the watchdog fires within 1 s, so the old process can run
  unfenced code for at most about 1 s; durable writes and generator calls are
  still rejected by term.
- Renewal query hanging: step-down at T0+30 (inline) to T0+31 (watchdog). The
  replica cannot contend again until the driver returns, so the leaderless
  period has no bound.
- Database unreachable with fast errors: renewals at +10 and +20 fail and the
  leader bit stays set; the tick at +30 steps down unless that renewal succeeds
  first. That is not the whole cost. The generators' epoch is granted for the
  lease's remaining time minus 2 s and is refreshed every 5 s, and the keeper
  refuses to claim once too little of the lease is left. So after two missed
  renewals the epoch lapses at about +28: fail-policy runs are stopped by the
  generators and continue-policy runs are orphaned, even if the renewal at +30
  then succeeds and leadership never changes. Two consecutive missed renewals
  need an outage of only a little over 10 s when it straddles two ticks, and
  any outage of 20 s or more contains two.

Checked: re-read; lab D1, D2, F1, F2, F5.

### 5. Follower write rejection

There is no route-level leader flag. Each handler calls
`requireExecutionLeader` (`pkg/api/handlers.go:37-43`), which answers 503 unless
the replica is the *admitted* leader. A lease holder still recovering also
answers 503. Run mutations (create, start, stop, abort, pause, resume, scale,
duration, goal targets, runtime settings), CI runs, replay and debug sessions,
execution plans, fleet and generator operations are gated. Followers accept
schedule and timeslot edits, RCA and evaluation job creation, deployment-lease
writes, Confluence and Power BI publish, system settings and recorder sessions.
Scheduler, replay, RCA and archive sweeps are idle on followers. Checked: lead
only for the full table; lab A4 and invariant I3 for run mutations.

### 6. Recovery ordering

`reconciling` is set before `leader` (`execution_leadership.go:392-393`), so no
caller can see leadership before recovery starts. Order before admission:
generator drain/cordon refresh, script-recording repair, reload active tests,
adopt orphaned runs, repair capacity bindings, runtime-secret attempts, reload
scripts and tests, CI cleanup, scenarios, sequential plans
(`pkg/api/execution_recovery.go:94-102` calls the three stages; the
steps inside reload are in `pkg/api/testexecution.go:2808-2861`). Differences from the documented
order: provisioning and orphan-capacity reconciliation run *after* admission
(`pkg/api/server.go:870-872`), and the admission gate opens before
`resumeAdoptedRuns` runs (`execution_leadership.go:403-409`). A recovery error
is retried for 2 minutes, then the replica hands off, steps down and stays out
for 1 minute (`execution_recovery.go:19-22, 55-76`). Checked: re-read for the
gate order and the retry loop; lead only for the full step list.

### 7. Adoption

Order is correct: seal the rotated token, advance the run's execution
generation in a term-fenced transaction, write the adoption intent by
compare-and-swap, and only then send claims
(`pkg/api/run_adoption.go:305, 335, 368, 401`). One claim per generator carries
every run on it. A leader that dies after the save leaves the intent for the
next term, which sends the original token plus up to four prior proofs. A
missing wrapping key disables adoption (the run is held and failed); a key that
cannot unwrap is treated as transient (HA-05). A generator that does not answer
fails the run with or without loss tolerance (`run_adoption.go:633-646`).
Checked: re-read for ordering and the non-responding branch; lab B3, G1, K2, K3.

### 8. Timing budget

| Constant | Value | Where |
|---|---|---|
| Lease TTL / renew (also the contender's poll) | 30 s / 10 s, no override | `execution_leadership.go:24-25` |
| Stale-lease watchdog | 1 s | `execution_leadership.go:241-244` |
| Generator epoch TTL | lease remaining − min(2 s, remaining/3) | `pkg/api/distributed_epoch.go:117-133` |
| Adoption (orphan) grace sent by the controller | 45 s, no override | `run_adoption.go:44` |
| Generator cap on the grace | 120 s default and maximum (`APEXLOAD_GENERATOR_MAX_ADOPTION_GRACE`, 0 disables) | `pkg/distributed/generatorrpc/run_supervision.go:31-33, 126` |
| Adoption claim budget / epoch keeper wait | 15 s / 20 s | `run_adoption.go:46, 49` |
| Supervision TTL / renew | 60 s default (30–60 allowed) / 10 s | `cmd/controller/main.go:544-561` |
| Generator soft drain / hard grace / exit | 5 s / 1 s / 2 s | `run_supervision.go:26-27`; `cmd/generator/main.go:201` |
| Recovery give-up / cooldown | 2 min / 1 min | `execution_recovery.go:19-24` |
| Interrupted-run settle | 30 s | `pkg/api/interrupted_run_resolution.go:53` |
| Lease-loss teardown / per-generator stop | 30 s / 2 s | `server.go:854`; `pkg/api/runner_shutdown.go:15` |

Leader dies at T with its last renewal at T−x (0 ≤ x < 10). The lease expires
at T+30−x and a contender acquires by T+40−x. Generators orphan at about
T+28−x and stop at about T+73−x. The margin from acquisition to the orphan
deadline is at least 23 s, but two tighter limits bind first: the 15 s adoption
budget and the 20 s after which the epoch keeper claims without adoptions and
fences every orphan. Adoption cannot land when pre-adoption steps plus per-run
preparation exceed those, when a generator is unreachable (HA-03), or when the
generator's grace cap is set below about 30 s. Checked: constants re-read
selectively; arithmetic from the reviewer; lab B3 measures 28–29 s takeover.

### 9. Graceful handoff: correct

SIGTERM cancels only the serve context; leadership keeps renewing through the
stop pass (`cmd/controller/main.go:202-214`). Shutdown marks adoptable
continue-policy runs as handed off, stops the rest, waits for their
finalization, then releases the lease (`server.go:2511-2541`;
`execution_leadership.go:427-446`). A successor cannot acquire early. There is
no successor notification, so takeover waits for its next 10 s tick. The
controller's own shutdown budgets add up to more than the 45 s termination
grace in the manifests. Checked: re-read; lab C1.

### 10. Generator epoch logic

Lower generation rejected; equal generation from a different owner rejected;
higher generation persisted (temp file, fsync, rename, directory fsync) and then
applied (`pkg/distributed/generatorrpc/execution_epoch_manager.go:123-168`).
A higher claim that carries no adoptions stops every lower-generation run,
orphans included, so a claim from a controller that has not finished recovery
is destructive by design; the controller's keeper gate exists to prevent it.
The supervision fence is written before the first supervised lease is
acknowledged, not at lapse; a lapse makes it sticky. Orphan state is memory
only and is lost on a generator restart. Defects HA-04 and HA-06, risks R-07 to
R-10. Checked: re-read for the claim path; lead only for the rest.

### 11. Side effects across a failover

- Scheduled runs: never twice (create-only occurrence claim in a term-checked
  transaction), but can be skipped: the default missed-run policy is `skip`
  with a 60 s grace, and a failover gap can exceed it.
- Run-completion webhooks: at most once. They are sent from memory after the
  terminal commit; a crash between the two loses the event.
- `telemetry_acceptance` notifications: durable outbox, at least once.
- Confluence auto-publish: claim row with a 5-minute stale rule; a repeat adds
  a page version. Power BI: manual, guarded by a process-local lock only.
- Fleet demand: a gauge on `/metrics`, exported only by the admitted leader,
  valid for 30 s or until the local lease deadline, whichever is sooner.
- RCA jobs: 2 per controller, 5-minute lease, takeover by lease expiry (so 200
  to 300 s after the leader dies, not at failover), late results rejected.
- Archive finalization: durable intent before upload; a 1-minute leader-only
  retry. Orphan-archive recovery is the same 1-minute loop, not a startup pass.

Checked: lead only; lab J8 for the demand gauge.

### 12. Redis role

Redis is never on the lease path. It is on other paths that fail closed: the
readiness probe (HA-08), a mutation that carries an `Idempotency-Key` (run,
script and scenario creates are exempt; start, stop and abort are not), the
reverse-generator gateway's rate limiter, local login and the CI OIDC exchange
(HA-09). The fan-out subscription is attempted once per process (HA-10).
Checked: re-read for readiness and the idempotency middleware; lab F7, F8, E9.

### 13. Schema initialisation race: correct

A session-level `pg_advisory_lock` on a pinned connection serialises start-up
(`pkg/storage/postgres_initialization.go:16, 65`); losers wait up to 10 minutes.
Checked: lab A1 (three controllers on an empty database: one applied the
schema and migration 101, two waited 1.6 s on the advisory lock, one leader, no
error lines).

### 14. Leader discoverability

`GET /api/v1/system/execution-readiness` (unauthenticated) answers 200 only on
the admitted leader and reports `execution_leader` and `recovering`. It carries
no owner identity and no generation. There is no response header, and no
leader or term metric; the lease row and the Kubernetes EndpointSlice
annotations are the only places the term can be read. A follower's 503 is the
generic 5xx envelope with no machine-readable reason (HA-11). Recorded as
finding HA-13. The lab edge uses the execution-readiness route; the lab
observer reads the lease row.

## 2. Defects

Severity: S1 split-brain or data corruption, S2 wrong outcome or lost work,
S3 degraded or misleading, S4 cosmetic.

| ID | Sev | Finding | Evidence | Checked |
|---|---|---|---|---|
| HA-01 | S3 | **On an involuntary lease loss the old leader tries to stop continue-policy runs; they survive only because the generators refuse.** Handoff is marked only on graceful shutdown and on recovery give-up. The watchdog and renew-error step-downs go straight to teardown, which sends every run a tokenized Stop. In the lab the Stop is rejected ("execution generation session has expired"), because a generator's epoch always lapses about 2 s before the leader's own deadline, and the run is adopted. The outcome is right; it rests on that ordering, and the old leader logs an ERROR for every run it failed to stop. | `pkg/api/runner_shutdown.go:266, 428-448`; `pkg/api/server.go:849-859, 2518`; `pkg/api/execution_recovery.go:71` | Re-read; lab E1 (run survives; old leader logs "failed to tear down stale runtimes … session has expired") |
| HA-02 | S3 | **The Controller-failover record overstates the unobserved gap, by more the longer the run had been going.** The gap is "adoption time minus the successor's in-memory live-metrics timestamp". A follower keeps the copy of the run it first loaded and never reloads history while the row identity is unchanged, and the leader's per-tick writes go to history only, so that timestamp is close to the run's start, not the last sample the dead leader recorded. The totals path already guards against this ("a standby may hold an early hydration of the run"); the gap does not. | `pkg/api/run_adoption.go:1008-1011, 947-977`; `pkg/api/persistence.go:1111-1116, 1285`; `pkg/api/run_continuity.go:69-71` | Re-read; lab B3, B3L, D2, E1; regression test `TestFailoverGapStartsAtTheLastRecordedSample` (ordinary suite, `pkg/api/run_adoption_failover_gap_test.go`; fixed) |
| HA-03 | S2 | **One unreachable generator consumes the whole 15 s adoption budget, and a healthy run on healthy generators is failed with it.** The claim worker retries `Unavailable` until the shared context expires and the phase waits for every worker, so the capacity confirmation for every other run goes out on an expired context. The later stop for generators that did adopt a failed run takes a fresh 15 s budget, spends it the same way, and is never delivered. Existing tests model an unreachable generator as a dial error, which production never returns (the gRPC client dials lazily). | `pkg/api/run_adoption.go:46, 242, 869-879, 906, 629, 1202-1251` | Re-read; lab G5N, H1 (admission 15 s late with one generator dead); failing test `TestHAAuditUnreachableGeneratorDoesNotExhaustAdoptionBudget` |
| HA-04 | S2 | **A cancelled first claim of a new generation leaves that generation current but dead on the generator.** The generation and the adoption are applied, the expiry is zeroed, and a retry at the same generation is rejected as expired before the confirm-adoption path. The successor can neither confirm, supervise nor stop the run it adopted; the run dies at its 30 to 60 s deadman. Only a strictly higher generation carrying the prior proof recovers it. The trigger is a state-file fsync that outlasts the 2 s claim transit budget. | `pkg/distributed/generatorrpc/execution_epoch_manager.go:139-147, 224-244` | Re-read; failing test `TestHAAuditCancelledAdoptionClaimCanBeRetried` (an existing test asserts the no-revival rule for the restart case, so a fix has to scope it) |
| HA-05 | S2 | **A wrapping key that can never unwrap is treated as a transient outage.** Every unwrap error becomes a retryable key-access error, so with mismatched keys no replica finishes recovery: admission stays closed for the whole installation while replicas take turns. | `pkg/api/run_adoption_intent.go:89-91`; `pkg/api/run_adoption.go:309-314` | Lead; lab K3 |
| HA-06 | S3 | **`SetThroughputCap` skips the epoch-session check.** It validates the run token and the staged generation only, so a deposed leader can still move the cap of an orphaned run; the cap is applied to the engine, not just acknowledged. | `pkg/distributed/generatorrpc/throughput_cap.go:47-74` | Re-read; failing test `TestHAAuditThroughputCapIsFencedAfterEpochLapse` |
| HA-07 | S2 | **A continue-policy run whose adoption fails because a generator is gone stays STOPPING** (to the end of every watch in the lab, 12 to 13 minutes), and the admin attestation route answers 409 for it because the run is bound to the adoption path, not marked as an interrupted run. | `pkg/api/run_adoption.go:1425, 1491-1506`; `pkg/api/interrupted_run_resolution.go:110-113, 331` | Lab H1, G5N, G5 under the continue policy (run left STOPPING, attestation 409) |
| HA-08 | S3 | **A Redis outage turns readiness to 503 on every replica.** The cache probe is `not_ready` for a remote backend, and the HA manifests use that route as the readiness probe, so the dashboard Service loses all endpoints while runs continue. | `pkg/api/readiness.go:420, 752-755` | Re-read; lab F7 |
| HA-09 | S3 | **Redis failure fails closed on mutation paths.** A mutating request with `Idempotency-Key` gets 503 (start, stop and abort are not exempt), reverse generators cannot reconnect, local login and the CI token exchange fail. | `pkg/api/middleware.go:509-546` | Re-read (middleware); lead for the rest |
| HA-10 | S3 | **The Redis fan-out subscription is attempted once per process.** A controller that starts while Redis is unreachable never relays leader events to its WebSocket clients. | `pkg/api/server.go:2806-2811` | Lead |
| HA-11 | S4 | **The follower's 503 cannot be told from any other 5xx.** The reason only reaches the log (at ERROR level, once per rejected request); the body is the generic envelope, with no `Retry-After` or leader hint. | `pkg/api/handlers.go:37-43, 2459-2464` | Re-read; lab A4 |
| HA-12 | S4 | `AcknowledgeEvidence` deletes generator evidence with no generation or token. | `pkg/distributed/generatorrpc/archive_browser_har.go:234` | Lead |
| HA-13 | S3 | **No operator-visible leader identity or term.** No API field, header or metric names the leader or its generation. | Item 14 | Re-read |
| HA-14 | S3 | **A recovery-callback panic releases the lease before loss cleanup runs**, with no handoff and no cooldown. Another replica can lead while this one still holds its runs. | `pkg/api/execution_leadership.go:687-706` | Re-read; failing test `TestHAAuditRecoveryPanicReleasesLeaseOnlyAfterLossCleanup` |
| HA-15 | S4 | The existing harness polls `/api/v1/health`, which is not a route, so it always waits the full 40 s per controller. | `scripts/ha-failover-harness.sh:126` | Re-read |
| HA-16 | S4 | **Every continue-policy run keeps its continuity checkpoint after it ends.** No path clears `tests.continuity_checkpoint_json` at the terminal transition. | `pkg/storage/sqlite_tests.go:1560`; callers in `pkg/api/run_continuity.go`, `pkg/api/run_evacuation_*.go` | Found in the lab (I9 metric in every repetition), then read |
| HA-17 | S2 | **A loss-tolerant run whose generator died still ends FAILED at the archive stage.** The load moves to a spare; the archive stage then asks the dead generator for its manifest. | `pkg/api/distributed_archive.go:839`; `pkg/api/distributed_stream.go:2372` | Found in the lab (H0T); error site read, cause not traced |
| HA-18 | S3 | **A run aborted by a controller shutdown sends no notification.** `test_aborted` is broadcast but cannot be subscribed to. | `pkg/api/notifications.go:39-47`; `pkg/api/testexecution.go:3066, 6388` | Found in the lab (J5c under the fail policy), then read |
| HA-19 | S2 | **A replica with a slow database link holds the lease row's lock and unseats a healthy leader.** Every fenced write takes `FOR UPDATE` on the lease row and keeps it across further round trips; renewals queue behind it and have no timeout. This is risk R-01, confirmed. | `pkg/storage/sqlite_tests.go:1596-1611` (26 call sites) | Found in the lab (E6 series, F5); controller and PostgreSQL logs read; lock site re-read |
| HA-20 | S2 | **A 15 s PostgreSQL outage fails running tests, and the leader then destroys every test it is asked to start.** Two failed renewals let the generators' epoch lapse (item 4); the leader keeps its lease but cannot re-bind its generators at the same generation, fails the run, and answers starts with 500 until it has released its idle term and re-acquired. | `pkg/api/distributed_epoch.go:115-133`; `pkg/distributed/generatorrpc/execution_epoch_manager.go:139-147`; `pkg/api/distributed_epoch_recovery.go:18-65` | Predicted in item 4; found in the soak; reproduced by lab F1T |
| HA-BUILD-1 | S2 (release) | **Neither container image builds from `main`.** `.dockerignore` drops `**/testdata/**`; `pkg/storage/schema_golden.go:34-36` embeds `testdata/schema-head.*.json`. | `docker build -f Dockerfile .` fails with "pattern testdata/schema-head.postgres.json: no matching files found" | Lab (build log); failing test `TestImageBuildContextKeepsEmbeddedTestdata` |

The failing tests carry the build tag `ha_audit_regression`, so the default suite stays green:

```bash
go test -tags ha_audit_regression -run 'TestHAAudit' -count=1 ./pkg/api/ ./pkg/distributed/generatorrpc/
go test -tags ha_audit_regression -count=1 ./deployments/docker/
```

## 3. Risks (correct today, fragile)

| ID | Risk | Evidence |
|---|---|---|
| R-01 | (Confirmed in the lab; now defect HA-19.) Renewal has no timeout or dedicated connection, and every fenced write locks the single lease row for its whole transaction; a stuck fenced transaction or pool exhaustion demotes a healthy leader. | `execution_leadership.go:307`; `pkg/storage/sqlite_tests.go:1597-1632` |
| R-02 | A re-acquired lease is held but unusable while loss cleanup is pending, with no bound if teardown hangs. | `execution_leadership.go:204, 286-301, 751-753` |
| R-03 | Admission opens before adopted runs are resumed, so API calls and the scheduler can interleave with resume. | `execution_leadership.go:403-409`; `server.go:861-864` |
| R-04 | Leadership ping-pong: a data-borne recovery failure alternates replicas every 3 minutes, each cycle bumping the generation; the panic path has no cooldown at all. | `execution_recovery.go:19-22`; HA-14 |
| R-05 | The real adoption budget is 15 to 20 s after acquisition, not the 45 s grace; database calls in the phase take no context. | `run_adoption.go:46, 49, 137-141` |
| R-06 | `APEXLOAD_GENERATOR_RUN_SUPERVISION_TTL=30s` (allowed) lets the supervision deadman fire before the epoch lapses, so a continue-policy run is killed instead of orphaned in roughly a third of leader deaths (reviewer's estimate). | `cmd/controller/main.go:558`; `generatorrpc/run_adoption.go:37-41` |
| R-07 | An orphaned run cannot be stopped or re-bound by its own still-current leader: a same-generation claim is rejected once the epoch has lapsed, and adoption needs a higher generation. | `execution_epoch_manager.go:139-147`; `generatorrpc/run_adoption.go:171-172` |
| R-08 | The "controller silent" heuristic orphans a partitioned generator of a loss-tolerant run instead of stopping it, while the controller may be evacuating its VUsers elsewhere. | `generatorrpc/execution_epoch.go:176-184` |
| R-09 | The orphan grace is re-armed in full at every failover; there is no cumulative cap. | `generatorrpc/run_adoption.go:42-44, 191, 209` |
| R-10 | Generator state that fails closed for good: a generation that goes backwards (database restore) is rejected until the state file is deleted; a wiped state directory silently restarts at generation 0. | `execution_epoch_manager.go:123-129`; `execution_epoch_state.go:128-133, 243-245` |
| R-11 | Fail-policy runs are not FAILED within 30 s: load stops within the lease, but the row stays STOPPING until a successor is admitted, 30 s more have passed, and every generator has accepted a new-term claim. | `pkg/api/persistence.go:1487-1516`; `interrupted_run_resolution.go:53-91` |
| R-12 | The supervision "stopped" proof is weaker than it reads: the tombstone is written at detach, before VUsers exit. | `generatorrpc/run_supervision.go:470-475` |
| R-13 | A scheduled run due during a failover can be skipped under the default missed-run policy. | `pkg/api/scheduler.go:533-535, 4030-4033` |
| R-14 | Confluence publication completion has no owner check; a publisher stalled more than 5 minutes can overwrite a successor's result. | `pkg/storage/sqlite_confluence.go:154-158` |
| R-15 | HA start-up requires only PostgreSQL. Redis, a shared archive store and a wrapping key are not checked, and a store without the lease interface degrades silently to "always leader". | `cmd/controller/main.go:418-427`; `server.go:669-671` |
| R-16 | Generators log nothing for an epoch claim, a generation change, an adoption or a fence. | reviewer G-10 |

All risks are leads from one reviewer unless a defect above cites the same
lines; R-01, R-03, R-07 and R-11 were re-read.

## 4. Seeds for the lab matrix

| Question the code cannot answer | Scenario |
|---|---|
| Does a leader that loses only PostgreSQL stop or hand off a continue-policy run? | E1, F2 |
| Does a paused leader do anything after it is resumed? | D2, D3 |
| What happens to an orphaned run whose leader is alive but partitioned from generators? | E2 |
| Does a second failover during adoption still adopt? | G1, G1b, G1c, G2, D4 |
| Does a generator lost during the gap fail the run cleanly, and do the surviving generators stop? | G5, G5N, H1, H2 |
| What do mismatched or missing wrapping keys do to recovery? | K2, K3 |
| What does readiness do during a Redis outage? | F7, F8, E9 |
| At what PostgreSQL latency does leadership flap? | E6 series |
| Is the reported gap the observed gap? | B3, B3L |

The answers are in the audit report, section 3 (claims) and section 4 (results).
