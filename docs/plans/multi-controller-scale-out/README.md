# Multi-controller scale-out plan

Status: Phases 1–4, most of Phase 5 and remediation PRs R1–R3 are merged to `main` (PRs #496,
#497, #498, #509, #512, #534, #535, #536, #537), all without CI. A re-audit on 2026-12-09 found
21 of the 54 earlier findings fixed, 16 partly fixed and 17 open, plus 1 Critical, 5 High and
16 Medium new ones. Since then R4 to R6 (#539, #541, #542) and #543 are merged, and the fixes
on `fix/scaleout-reaudit-remainders` are pending in a PR, including the owner decisions of
2026-12-11 (peer TLS required in production, dedicated peer port by default). Section 6 of
[review-2026-12-09.md](review-2026-12-09.md) gives the status of each finding. On 2026-12-12 and
2026-12-13 that branch passed the Compose-runnable qualification (section 6.3 of the review):
the 22 multi-controller scenarios plus S08F and U1 three times each (72 of 72), the single-slot
matrix (133 of 133) and a 2-hour fault-injection soak (648 of 648 runs complete). On 2026-12-14
scenarios 7 and 8 also passed three times each on a kind cluster, including the scale-in pod
removal (section 6.4 of the review). Still owed: SO-51 calibration on real nodes and a soak at
the D5 scale. Not ready for production use: keep `APEXLOAD_CONTROLLER_SCALE_OUT` off.
Date: 2026-12-02; status revised 2026-12-14.
Baseline: `origin/main` at `f478e6e06`. File and line references in section 2 are to that commit; the symbol
names are the durable reference.
Owner decisions: D1–D5 accepted on 2026-12-02 (section 3).
Review: three independent design review rounds against baseline `f478e6e06` plus resolved owner
decisions Q1–Q10 (section 11). Sections 4.3 and 4.4 state requirements whose transaction-level
designs are separate design notes (WP2.4 and WP3.2) reviewed before coding. The implementation
reviews are [review-2026-12-06.md](review-2026-12-06.md) (SO-01 to SO-54) and
[review-2026-12-09.md](review-2026-12-09.md) (their status, and SO-55 to SO-76); the finding IDs
are used below.

This plan extends [HA controller behavior](../../ENTERPRISE_PLATFORM_RUNBOOK.md#ha-controller-behavior)
from "one controller executes, one stands by" to "several controllers execute at once". It does
not change run continuity or worker-loss recovery, which stay governed by the runbook and the
[node-failure readiness plan](../../NODE_FAILURE_READINESS_PLAN.md). The audit this plan must not
regress is `docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md`.

## Status on 2026-12-09

| Phase | Delivered in | CI | State |
| --- | --- | --- | --- |
| 1 Instrument and measure | #496 (2026-12-03) | Not run | Implemented. The CPU component now measures CPU used, but a single raw sample still marks a controller saturated (SO-76). The WP1.4 calibration gate is still not met (SO-51). |
| 2 Safeguards, slots, forwarding, sessions | #497, #498 (2026-12-03/04) | Not run | Implemented. Lease renewal is decoupled from the primary's row; rotation and idle release are not (SO-09). Peer security is stronger but key rotation misbehaves (SO-59). A stopped recording on a worker still loses its lease (SO-24). |
| 3 Tests on workers | #509 (2026-12-06) | Not run | Implemented. Generator ownership is the weakest area: SO-55 (Critical), SO-56, SO-57. Quota still has two ceiling functions (SO-02, SO-14). Archive findings are untouched (SO-22, SO-29 to SO-31). |
| 4 Automatic scale-out and scale-in | #512 (2026-12-06) | Not run | Implemented. A missing signal can still scale controllers down (SO-12); rolling updates can deadlock (SO-13). |
| 5 Qualification and documentation | #534 (2026-12-08) | Not run | Compose-runnable part met on `fix/scaleout-reaudit-remainders` (2026-12-13): 72 of 72 multi-slot repetitions, 133 of 133 single-slot runs, a 2-hour soak, and a mixed-version upgrade run (U1). Scenarios 7 and 8 passed 3 of 3 each on kind (2026-12-14), scale-in removal included. SO-51 calibration and a soak at D5 scale remain; scenario 16 phase 2 is decided (FAILED accepted). |
| R Remediation | R1 #535, R2 #536, R3 #537 (2026-12-09) | Not run | R1 to R3 merged; R4 was in progress in another worktree on 2026-12-09; R5 to R7 not started. The table in section 5 has the state of each. |

Verification so far:

- CI has not run on any of the nine PRs (the GitHub Actions budget refused every job).
- A local run on 2026-12-09 passed the build, `go vet`, the storage tests on SQLite and
  PostgreSQL, the route and contract guards, and the render tests. Three `pkg/api` tests fail
  (SO-60); no data race was reported.
- The lab ran each scenario once with images that are not ancestors of `main`. Nothing has been
  qualified against `main`.
- Most Go tests for multi-controller behavior still run every role in one process over in-memory
  store doubles. Treat the exit criteria in section 5 as unproven where the reviews say so.

Installs that never enable scale-out are still affected, against invariant 9: with an
object-store archive, saved browser login states are copied to it (SO-58); admission counts a goal's maximum and
queues launch-window conflicts (SO-64); a start during a deployment lease now writes a durable
deferred reason and retries every second (SO-63); every term loss disconnects reverse generators (SO-70);
HA installs keep the 30-second recording lease (SO-04).

## 1. Objective and scope

**Objective.** When one controller nears its resource capacity, new tests and new interactive
sessions are placed on another controller, and on Kubernetes another controller is started
automatically. Users keep one URL and never choose a controller.

In scope:

- Several controllers executing tests and hosting sessions at once, sharing one PostgreSQL
  database, one Redis/Valkey cache and one archive store.
- Placement of new tests and sessions by controller load.
- Automatic scale-out and scale-in of controllers on Kubernetes (the Helm chart and the `*-ha`
  Kustomize overlays).
- Failover per controller, using the existing lease, adoption and continuity rules.

Out of scope:

- Moving a running test or a live session between controllers. In-flight work never moves.
- One load generator serving two controllers at the same time (follow-on, section 9).
- Azure App Service, Azure Container Apps, ECS, docker-compose and the desktop app. They stay
  single-controller; `validatePaaSControllerConfig` (`cmd/controller/main.go:262`) already
  refuses HA on the PaaS targets.
- SQLite. Scale-out requires PostgreSQL for the same reason HA does (`validateHAStoreStartup`,
  `cmd/controller/main.go:415`).

## 2. Baseline before this program

This section describes `f478e6e06`, before any phase landed. The current state is in the status
section above and in the review.

| Area | Fact on the baseline | Reference |
| --- | --- | --- |
| Execution lease | One lease, `controller-execution-leader`, TTL 30 s, renewed every 10 s. Only its admitted holder changes execution state. A term is the pair of owner token and generation; a live process can change its term by rotating it or by releasing an idle term and reacquiring. | `pkg/storage/sqlite.go:140`, `pkg/api/execution_leadership.go:26-30`, `rotateExecutionTerm` (`pkg/api/distributed_epoch_recovery.go:410`) |
| Lease references | Non-test `pkg/api` code names the lease constant on 115 lines in 45 files, and calls `isExecutionLeader()` 121 times, `holdsExecutionLeadership()` 34 times and `requireExecutionLeader(` 46 times. Lease-fenced store methods take the lease name as a parameter. The exceptions hard-code `ExecutionLeaseName`: the preparation methods, `leasePoolFor` and `markLeaseCallGivenUp`. | `pkg/storage/preparations.go:115,181,355`, `pkg/storage/sqlite.go:149`, `pkg/storage/sqlite_schedules.go:1649` |
| Process-wide lease state | The store bounds fenced writes by the holder's local lease deadline, and the provider answers only for that one lease name. The active-endpoint publisher keeps a process-wide generation high-water. | `pkg/api/execution_leadership.go:1196-1229`, `pkg/api/active_endpoint.go:153` |
| Followers | A follower refuses a leader-only request with 503, a code and `Retry-After`. No controller forwards or redirects to another. `requireExecutionLeader` takes no request and runs after the rate-limit, idempotency and audit middleware. | `pkg/api/handlers.go:37-85`, `enforceIdempotencyKey` (`pkg/api/middleware.go:528`) |
| Routing | The leader writes its pod IP into the selectorless `apexload-controller-active` EndpointSlice; the update compares lease generations only. The ingress sends leader-only path prefixes to that Service, including the generator gateway and the shared WebSocket. A test derives the leader-only routes from source. | `pkg/kubeops/active_endpoint.go:108-118`, `pkg/api/active_endpoint.go`, `deployments/helm/apexload/templates/ingress.yaml`, `deployments/k8s/leader_routes_test.go`, `deployments/k8s/active_routing_test.go` |
| Run ownership | `tests` has no owner column. `execution_generation` is stamped forward-only at shakeout, start and adoption, and is kept out of the full-row write. A stamped row can return to a queued status (shakeout review, a passed shakeout, a requeue before pod work). A fenced test write checks only the lease the caller names. A finished row is never started again in place. | `pkg/storage/deployment_lease.go:261-270,352-358`, `pkg/api/pod_capacity.go:179-197`, `pkg/storage/sqlite_tests.go` |
| Change tracking | The run change log is driven by a sealed list of tracked `tests` columns; a new column is invisible to it. Some writes to `tests` are unfenced or touch many rows at once (moving a test, clearing timeslot bindings). | `pkg/storage/revision_tracked_columns.go:44-58`, `pkg/storage/sqlite_tests.go:2286`, `pkg/storage/sqlite_timeslots.go` |
| Recovery | Any term holder's acquire hook reloads and reconciles every active run that has no local runtime, and adopts orphans. The same path runs global steps: repair of timeslot bindings, CI recovery, queue promotion, capacity takeover recovery and publication of the active route. | `pkg/api/execution_recovery.go:37-96`, `reloadAndReconcile` (`pkg/api/testexecution.go:2814-2865`), `adoptOrphanedRuns` (`pkg/api/run_adoption.go:284`), `reconcileStoredActiveTestFrom` (`pkg/api/persistence.go:1484`), admit hook (`pkg/api/server.go:887-899`) |
| Idle release | Releasing an idle term scans every test and all pending archive work. | `ReleaseSchedulerLeaseTermIfTestsIdle` (`pkg/storage/sqlite_idle_execution_lease.go:20`) |
| Load generators | A generator process holds one execution generation and one lease owner. It rejects a lower generation, rejects the same generation from another owner, and a higher generation fences all lower work. Any term holder's keeper claims every configured generator continuously, also when idle. Reverse-enrolled generators hold a tunnel registered in the leader's process; the gateway admits on an execution-target token and refuses plain HTTP in production. | `pkg/distributed/generatorrpc/execution_epoch_manager.go:25,35,135,143,395`; `pkg/api/distributed_epoch.go:260,340`; `pkg/api/generator_gateway.go:123-191` |
| Admission | Quotas are counted from the leader's in-memory test map, at start, at promotion, and again when a run scales up or resumes, including every ramp step and goal-control adjustment. Admission also runs the script shakeout in the admitting controller and binds its outcome to that term, holds the queue while no generator accepts the admitter's term, previews pod placement from the admitter's own generator inventory, and returns some conflicts to the caller synchronously. Prepared starts never queue. | `pkg/api/capacity.go:231-251`; `pkg/api/testexecution.go:1609-1659,3822-3880,4612-4676,5326-5413,6636`; `pkg/api/distributed_stream.go:1526-1556` |
| Follower view | A follower refreshes tests from the database only when a read asks, and a lease holder skips the refresh. There is no background mirror. | `refreshTestsForHARead` (`pkg/api/tests.go:269`) |
| Global cap | `MaxConcurrentTests` defaults to 10 for the whole installation. | `cmd/controller/main.go:185`, `pkg/api/settings.go:503` |
| Sessions | A script debug session runs the engine inside the controller. The embedded recorder starts Playwright inside the controller. Session state is process memory; session ID ownership, the caps and replay artifact receipts are durable. Sessions are fenced by the execution term. Debug events reach the browser through the shared WebSocket, which has no session in its path. | `pkg/api/script_debug_manager.go:568`, `(*Recorder).Start` (`pkg/recorder/browser/recorder.go:444`), `pkg/storage/replay_session_leases.go`, `operationContext` (`pkg/api/execution_leadership.go:1665`), `pkg/api/websocket.go:285-291,535` |
| Authentication | Trusted-header authentication trusts the immediate peer address against the configured proxy ranges, or a shared proxy secret. The large-upload window is granted only after authentication. | `trustedProxyRequestAllowed` (`pkg/api/auth_resolution.go:192`), `grantLargeUploadWindow` (`pkg/api/middleware.go:361-393`) |
| Readiness | Readiness fails when a distributed backend has no reachable load generator, and when a required dependency probe misses the shared deadline. | `pkg/api/readiness.go:610,1320` |
| Live events | The WebSocket hub takes 1024 clients per process. Events reach other replicas through one Redis channel. Debug events are never put on that channel. | `pkg/api/websocket.go:18,258,285` |
| Controller metrics | On baseline: test, VUser, WebSocket and fan-out-lag metrics exist; Go runtime, process CPU and memory, and database-pool metrics did not (added in Phase 1 WP1.1/WP1.3). | `pkg/api/prometheus_exposition.go`, `pkg/api/controller_load.go` |
| Autoscaling | KEDA scales only the generator StatefulSet, from expiring signals that only the admitted leader emits; the query takes the maximum across emitters. | `writeFleetAutoscalingMetrics` (`pkg/api/fleet_autoscaling.go:15`), `deployments/helm/apexload/templates/keda.yaml` |
| Controller workload | A Deployment. Helm forces two replicas when HA is on. The controller's Role may delete pods and patch Deployments and StatefulSets; it cannot create workloads. | `deployments/helm/apexload/templates/controller.yaml:128`, `templates/restart-controls.yaml` |
| Schema gate | An instance checks the migration ledger only when it starts. A running instance never re-checks. | `pkg/storage/schema_baseline.go:258-282` |
| Instance identity | On baseline: `APEXLOAD_CONTROLLER_ID` or hostname plus a UUID, with no registry (Phase 1 WP1.2 added migration 103 `controller_instances` and heartbeat). | `controllerInstanceID` (`pkg/api/system_inventory.go:318`), `pkg/storage/controller_instances.go` |

The lists of leader-gated call sites used below are a starting inventory. WP2.2 makes them exact
before any behavior changes.

## 3. Decisions

Owner decisions:

| ID | Decision | Status |
| --- | --- | --- |
| D1 | Load generators are partitioned: each controller slot owns a disjoint set. No generator protocol change. | Accepted |
| D2 | Kubernetes only. Other deployment targets stay single-controller. | Accepted |
| D3 | KEDA scales the controller workload from a signal the controller emits. A fixed count is the fallback where KEDA is not installed. | Accepted |
| D4 | Warm standbys are shared by all slots (N+1), not one standby per slot. | Accepted |
| D5 | Target scale: 50–100 concurrent tests, 4–8 max slots (default `APEXLOAD_CONTROLLER_MAX_SLOTS=8`), ~100 concurrent interactive users, keeping `MaxConcurrentTests` installation-wide alongside per-slot load saturation. | Accepted (2026-12-02) |

Design choices made in this plan. Each is open to challenge at review:

| ID | Choice | Reason |
| --- | --- | --- |
| P1 | **Primary and workers.** Slot 0 is today's leader: it keeps today's lease name and every global duty. Slots 1..N are workers that only run the tests and sessions placed on them. | The audited leader path stays as it is. The alternative, symmetric shards plus a new coordinator lease, would reclassify every fenced write. |
| P2 | **The primary decides quotas; the owning slot does everything that touches load generators.** | One quota decider keeps installation-wide limits correct. Generator gates need the slot's own generator state. |
| P3 | **Built-in forwarding, ahead of the middleware chain, over an authenticated hop.** Any controller accepts any request and forwards it to the owner. | Works with any ingress controller. Forwarding after rate limiting and idempotency would consume them twice; an unauthenticated hop would break trusted-header authentication. |
| P4 | **The slot owns sessions as well as tests.** | One fencing mechanism for both. |
| P5 | **Scale-in removes the highest slot; placement fills the lowest.** | Keeps high slots idle so they can be drained. |
| P6 | **The proxy recorder stays on the primary** in the first release. | Its listener is a pod port that the user's browser must reach. |
| P7 | **Every slot publishes its own Service.** Load generators connect to their slot's Service, never through another controller. | A generator's tunnel must not depend on an instance outside its slot. |
| P8 | **Slot affinity.** The first slot that stamps a test's row keeps that test for its life, including a return to the queue. | A shakeout outcome is already bound to the term that produced it, and the generation stamp then never meets another lease row's counter. |
| P9 | **Ownership safeguards come before the second lease.** The slot column, slot matching in every fenced write, the slot rule wherever recovery chooses a row, the guards against older builds and slot-scoped generator targets ship before any instance can hold a worker slot. | Without them a second term holder reconciles the primary's runs and claims its generators. |

## 4. Target architecture

### 4.1 Terms

- **Instance**: one controller process (one pod).
- **Slot**: one named execution lease. Slot 0 uses `controller-execution-leader`. Slot *n* ≥ 1
  uses a derived name (proposed: `controller-execution-slot-<n>`).
- **Primary**: the instance holding slot 0.
- **Worker**: an instance holding a slot ≥ 1.
- **Standby**: an instance holding no slot. It serves reads, forwards requests and takes any
  vacant slot.
- **Term**: one slot's lease name, owner token and generation, together.
- **Lineage**: the sequence of generations of one slot's lease row. Each row keeps its own
  counter, as the single row does today. Generations of different lineages are never compared.

An instance holds at most one slot at a time. Lease state that is process-wide today becomes
per-slot state, because an instance may hold different slots over its life.

### 4.2 Ownership

| Thing | Owner | Recorded in |
| --- | --- | --- |
| A test row | The primary, except during its slot window (below) | New `tests.execution_slot` plus a placement state. Written only by fenced placement commits, never by the full-row save. |
| An interactive session | The slot hosting it | New slot column on the session lease row |
| A load generator | Exactly one slot at a time | The slot's generator target list; `fleet_pools.execution_slot` for a pool; a slot on the execution target for a reverse-enrolled generator |
| Quota reservations | The primary | New reservation rows, separate from the test row |
| Global work (queue, quotas, schedules, retention, fleet and pool administration, notifications, artifact sweeps, project delete) | The primary | Slot 0's lease, as today |
| Archive staging for a run | The run's slot | A slot-scoped staging directory or object prefix |

**Three states of a test row.**

| State | Who writes the row | Notes |
| --- | --- | --- |
| Unbound | The primary | No slot has stamped the row. |
| Bound, idle | The primary | A slot has stamped the row and it is back in the queue (shakeout review, a passed shakeout, a requeue). It keeps its slot (P8) and keeps that slot from retiring. Cancel and delete are the primary's. |
| Granted or active (the slot window) | The owning slot | From a grant until the window ends: the run is terminal and its archive work is resolved, the grant is voided, or the slot itself requeues the row. |

After the window the primary owns the row again, so delete, move, notes, retention and project
delete of a finished test keep working after its slot is gone. The slot column stays as history.

**Structural rules.**

- Every lease-fenced write to a test, archive or capacity row also matches the row's slot to the
  slot of the lease it names, in the same statement. A valid slot 1 term cannot write a slot 0
  row, and the reverse.
- Inside the window the primary writes the row only through a listed set of statements: the
  grant, its void, bulk maintenance that must reach every row (clearing timeslot bindings,
  binding repair), and the reclaim of a pre-execution row (SHAKEOUT or INITIALIZING) whose
  stamping worker term has ended. The reclaim never acts on a term that has merely expired: the
  primary first ends it with the exact-term operation of section 4.4 (after the TTL plus the
  fence headroom), then terminalizes the row in a transaction that verifies the term is ended,
  without locking the worker's lease row. Once that term is ended the primary may also take
  over the terminal row's archive finalization: it first moves the row to slot 0, then
  finalizes it as its own. A terminal row whose slot is vacant (its lease expired, ended or not)
  may have its window closed (placement to completed) by the primary, and a move of such a row
  commits on the primary; this ends no term. Quota reservation resizes, which change only the
  reservation columns, are the primary's at any time, because quota decisions stay on the
  primary. Other edits of an in-window test, such as move and notes, are run-class requests and
  commit on the slot. WP3.3 owns the list; the HA lab's U1 scenario audits it with a row
  trigger.
- A slot's term may write a listed set of global rows on behalf of its run (capacity reservation
  bindings, schedule occurrences, timeslot release). WP3.3 owns that list and how each is fenced.
- A test's `execution_generation` is stamped only by its owning slot (P8). The stamp gains a
  rows-affected check.

**Guards against older builds.** These are enforced in the database, because a running older
instance never re-checks the schema:

- A write to a test row whose slot is not 0 is refused unless its transaction declares slot
  awareness. An older build declares nothing. The guard proves awareness, not term ownership;
  the statement-level slot match above does that.
- The lease rows record whether the holder declared slot awareness. Slot 0 cannot be acquired
  without the declaration while a worker lease is live or a row belongs to a worker, and a
  worker slot cannot be acquired while slot 0's holder has not declared it. Without this, an
  older primary would send adoption and epoch claims to workers' load generators before any row
  write is refused.

### 4.3 Request routing (requirements)

Every route gets one class. An instance serves a request it owns and forwards the rest.

| Class | Owner is found from | Examples |
| --- | --- | --- |
| any | Served locally from the database or fan-out | Lists, reads of finished runs, authoring reads, static assets, auth, the shared WebSocket |
| primary | Slot 0's lease holder | Create or start a test, schedules, execution plans, CI run creation, capacity previews (preflight, estimate), fleet and pool administration, edits of a test outside its slot window, project delete |
| run | The slot of the test, found from a test ID in the path or by a database lookup from another ID (for example a CI run) | Stop, abort, pause, resume, scale, goal, duration, the per-test live stream, live reads of an active run, edits of a test inside its slot window |
| session | The session row's slot | Script debug, replay, browser replay, recorder routes, and a new per-session debug event stream |
| session-create | The slot the receiving instance picks by load | Starting a debug, replay or recording session |
| generator | The slot that owns the generator | Evacuate and other per-generator operations |

Requirements:

- **Order.** The routing layer runs before rate limiting, idempotency reservation and audit. The
  owner runs the full middleware chain once. A refusal inside a handler stays the retryable 503.
  Routes still registered outside the route registry get a class too.
- **Authenticated hop.** Instances share a peer key. A forwarded request carries an envelope with
  the original peer address and scheme, authenticated with that key. The owner uses the original
  peer address for the trusted-proxy check, the same-origin scheme check, rate-limit keys and
  audit. Controller pod addresses are never added to the trusted proxy ranges. A request with a
  missing or invalid envelope is treated as coming from its real peer.
- **Bodies.** The forwarder authenticates a request before relaying its body, so the
  large-upload window applies and anonymous bodies are not relayed. The owner still
  authenticates and authorizes on its own.
- **No authority for forwarded requests.** The original credentials travel unchanged. Forwarding
  is one hop: an instance that receives a forwarded request it does not own answers the
  retryable 503.
- **Internal commands are a closed list.** Some work is started by a controller, not relayed
  for a user: the grant notification, quota grants, and operations the primary fans out over
  several slots (stopping the runs of an execution plan). Each is a named internal command,
  authenticated by the peer key, fenced by the sender's term and audited with the user who
  caused it. WP2.4 owns the list.
- **Debug events.** Debug events stay off the shared Redis channel. A per-session event stream
  route carries them, and the dashboard's debugger views use it. The shared WebSocket keeps
  carrying everything else.
- **Streams.** A browser stream relayed through another instance ends when that instance ends,
  and the dashboard's existing reconnect restores it. Load generator connections are never
  relayed (section 4.5).
- **Resolution.** Slot-to-instance resolution reads the slot's lease row and the instance
  registry, cached for about one second and dropped on a not-owner answer. A request for a run
  whose slot is vacant gets the retryable 503 until a successor is admitted.

### 4.4 Admission, placement and launch (requirements)

The start path on the baseline is one controller's work from request to dispatch. WP3.2's
design note maps every status transition of that path to the instance that commits it, the
lease that fences it, the rows it writes and the lock order. The note must satisfy the
requirements below and cover each transition named in section 2.

1. **Quota decisions are the primary's.** Start admission, promotion, scale-up, resume and
   anything else that consumes installation, project, pool, reserved or timeslot capacity is
   decided by the primary and recorded as a durable reservation. The owning slot applies only
   what is reserved. Reductions and stops need no reservation. A ramp reserves its final target
   and a goal-controlled run its VUser ceiling once, at admission; steps inside a held
   reservation need no call to the primary, so a primary failover does not cut a ramp short.
2. **Generator-dependent work is the slot's.** The generator-availability gate, pod placement
   preview and reservations, placement and Java conflicts, governance and capacity advisories,
   shakeout, staging and dispatch run on the test's slot. Verdicts that the start request
   returns synchronously today are still returned to the caller, relayed by the primary.
3. **Intended slot.** While a test's row is unstamped, the primary keeps an advisory intended
   slot for it: the lowest-numbered slot that is accepting, is under the placement threshold,
   holds the test's pool (or has a slot fleet for an unpooled test), and has a healthy
   wrapping-key check. If no slot qualifies the test waits with the reason "waiting for
   controller capacity", which is a scale-out trigger. The intended slot's holder adds the
   test's VUsers to its fleet signal, so the fleet scales before the start.
4. **Binding (P8).** The first stamp binds the test to that slot. Later admissions of the same
   row, such as the start after a passed shakeout, go to the same slot.
5. **Grant.** Each admission by the primary is a grant bound to the slot's exact term. The
   slot's first commit under a grant verifies its term inside the transaction and compares the
   row: still granted, same term, same status. A user's cancel or delete of a granted test wins
   that comparison.
6. **Voiding a grant.** The primary returns a granted test to the queue on the slot's own fenced
   refusal, or after reading the slot's lease row and finding a different term. Terms are never
   reused, so a different term is proof that the grant can no longer be honored, and that read
   takes no lock on the slot's lease row. An expired term that nobody has replaced is different:
   its owner can still revive it, and no existing operation lets another instance end it. A new
   exact-term operation ends such a term by advancing the generation, only after the TTL plus
   the fence headroom. Its cost is stated in the design note: a slow but live worker loses the
   slot and its runs follow their failover policy. The primary never voids on a timeout alone.
7. **Term changes on a worker.** A granted test counts as work for a worker's term rotation and
   idle release: the worker refuses its outstanding grants before it changes its term.
8. **Pickup and wake-ups.** The primary notifies the slot's holder when a grant commits; the
   holder also polls for grants, which covers a lost notification and a takeover. A run ending
   on a worker, and a worker reporting a test ready, wake the primary's promotion.
9. **Background mirror.** Every slot holder keeps the runs it does not own current in its test
   map from the run change log, on an interval and on a notification. Mirrored runs count toward
   quotas on the primary and are never adopted, reconciled, torn down or driven by the mirroring
   instance.
10. **Queue gate.** The primary's promotion no longer stops because slot 0 has no reachable
    generator; that gate is evaluated per slot.
11. **First-release constraints.** Prepared starts and runs that use project-scoped live tables
    are placed on slot 0. A row bound to a slot ≥ 1 cannot be prepared.
12. **Sessions.** Session placement picks the accepting slot with the lowest load, the primary
    included.

### 4.5 Load generators (D1)

- **Slot fleets.** Each slot has its own generator StatefulSet, headless Service and KEDA
  ScaledObject, rendered up to the configured maximum slot count. Slot 0 keeps today's names. A
  slot's fleet ID is the installation fleet ID plus the slot number.
- **One emitter per fleet.** The slot's holder emits its fleet's signals: the VUsers of its
  running tests and of queued tests intended for, granted to or bound to it. The KEDA query's
  maximum across emitters then has one emitter per fleet to read.
- **Targets.** An instance holding a slot ≥ 1 uses only that slot's targets. `APEXLOAD_GENERATORS`
  accepts a slot placeholder, resolved after an instance acquires a slot. A worker with no slot
  targets, and every standby, claims no generator.
- **Slot Services (P7).** Each slot has a selectorless Service and EndpointSlice that only its
  holder publishes, generalizing today's active Service. The update compares generations within
  the slot's own lineage. Reverse-enrolled generators reach their slot's Service through a
  per-slot ingress route, or in-cluster TLS where the deployment provides it.
- **Reverse enrollment.** An execution target records its slot. A slot's gateway admits a
  generator only for a target of that slot.
- **Pools.** A pool belongs to one slot (`fleet_pools.execution_slot`, default 0). Only that
  slot's epoch keeper claims the pool's members. Pool administration stays on the primary;
  run-time pool operations (scaling for a run, drain, evacuation, capacity operations and their
  orphan sweeps) run on the owning slot and are scoped to it.
- **Lineage rule.** A generator's durable generation high-water belongs to one lineage. A
  generator must never receive claims from two slots. Target sets are validated as disjoint when
  a slot is acquired and when a pool or target is bound.
- **Rebinding a pool** to another slot is allowed only while the pool is idle, and in the first
  release fast-forwards the target slot's `scheduler_leases.generation` in PostgreSQL to
  `GREATEST(target_gen, source_max_gen) + 1` inside a primary-fenced idle-pool rebind
  transaction (verifying the target slot has no active/bound tests, no active
  `capacityTakeoverSweep`, and no open provisioning/capacity intents; Q3). A pool with a bound
  test waiting in the queue is not idle.

### 4.6 Failover

- A standby contends for vacant, non-retired slots, slot 0 first.
- Taking over a slot runs the per-run part of today's recovery for that slot's rows only:
  reload, adoption, reconcile and interrupted-run resolution. The global steps listed in
  section 2 run only on slot 0.
- A grant issued for the previous holder's term is void (section 4.4).
- Losing the primary stops admission, schedules and other global work until a successor is
  admitted. Runs on workers continue; operations on them that need a quota decision wait.
- Losing a worker affects only that slot's runs and sessions. Its runs follow their failover
  policy; its sessions end, as leader sessions do today.
- With every standby in use, a failed slot waits for a replacement pod. The standby count is
  configurable for that reason.

### 4.7 Scaling

- **Load score.** Each instance publishes the largest of its normalized load components: heap
  against the memory limit, CPU against `GOMAXPROCS`, active run-to-generator metric streams,
  fan-out lag, WebSocket clients against the hub limit, hosted sessions, and database-pool wait.
- **States.** standby, accepting, saturated (no new placements), draining (no new placements,
  waiting to empty), retiring (empty, waiting to be removed).
- **Readiness is not a saturation signal.** Readiness is role-aware: a standby or worker with
  no generator targets, and a worker whose fleet is at its floor, are ready. Saturation never
  fails readiness, and a slow probe on a busy instance must not either; only the explicit
  `retiring` terminal scale-in state below flips readiness to `503`.
- **Scale-out.** The primary raises the desired slot count when every accepting slot stays above
  the scale-out threshold, or a test waits for controller capacity, or a session was refused for
  load. A standby takes the new slot within one lease renewal interval. KEDA then starts a
  replacement standby from the primary's signal (desired replicas = desired slots + standbys),
  which expires like the fleet signals.
- **Scale-in.** The primary marks the highest slot draining. The slot is empty when it has no
  running or granted tests, no bound tests waiting in the queue, no sessions and no pending
  archive work. After a cool-down the primary retires the slot, so no instance contends for it,
  and then its holder releases the lease. One surplus standby becomes retiring: it sets
  `controller.kubernetes.io/pod-deletion-cost: "-2147483647"` (`pods: patch` RBAC) and flips
  `/api/v1/system/readiness` to `503` (`reason: "retiring"`), and the primary lowers the desired
  replica count only after observing `PodReady == False` on that retiring pod and zero `Pending`
  controller pods (Q2).
- **Fixed mode.** Without KEDA the operator sets the slot and standby counts. Slots, placement
  and failover work the same way.

### 4.8 Shared dependencies

- **PostgreSQL.** One lease row per slot. Connection demand grows with the instance count; the
  sizing guide must cover `APEXLOAD_DATABASE_MAX_OPEN_CONNS` times instances.
- **Redis/Valkey.** Rate limits and idempotency are already shared. The single fan-out channel
  delivers every run's events to every instance; WP1.4 measures whether per-test channels are
  needed. The collector's latest heartbeat and the AI-agent limiter move to the cache backend.
- **Archives.** Shared staging (ReadWriteMany) or object storage is already an HA precondition.
  Staging and the idle-term release become slot-scoped. Retention, cleanup and the replay
  artifact sweep stay on the primary and must leave a live session's artifacts alone.
- **Wrapping keys.** A worker whose wrapping-key check has been refused keeps its slot under
  today's rule but cannot open what the primary sealed. Placement excludes it.
- **Monitoring.** Per-run provider monitoring follows the run's slot. Collector jobs are already
  in the database.

### 4.9 Invariants

Qualification (Phase 5) must demonstrate each of these.

1. A run is driven by at most one instance at any time.
2. Once a slot has stamped a test's row, the test stays on that slot.
3. A load generator accepts work from one slot's lineage only.
4. Only the primary decides quotas (at start, promotion, scale-up and resume), and
   installation-wide quotas hold.
5. Taking over a slot changes only that slot's rows. Inside its slot window a test row is
   written only under its slot's term, apart from the listed primary writes.
6. Losing the primary does not stop runs on workers. Losing a worker does not affect other
   slots. A load generator's connection depends on no instance other than its owner.
7. Scale-in never removes an instance that hosts a run, a granted or bound test, a session or
   unpublished archive work.
8. A forwarded user request is one hop, confers no authority, and keeps the original peer
   identity for every trust decision. Internal commands are a closed, authenticated list.
9. With scale-out disabled and no worker-owned work, lease names, routing and behavior are the
   same as on the baseline.
10. An instance whose build does not honor slot ownership cannot write a worker-owned row, and
    cannot hold slot 0 while a worker slot is live or a row belongs to a worker. The database
    enforces both.

## 5. Work packages

Each package lists what changes, where, the tests that prove it, and its exit condition. Sizes
are relative (S, M, L, XL). The rows of Phases 1–4 are the specification as written before
implementation; their state on 2026-12-09 is in this table.

| WP | PR | State against the plan | Open findings (2026-12-09) |
| --- | --- | --- | --- |
| 1.1–1.3 | #496, #534 | Implemented; CPU source corrected | SO-48, SO-76 |
| 1.4 | #496 | Partial: no component reached saturation; thresholds not derived; table predates the CPU fix | SO-51 |
| 2.1 | #497, #536 | Implemented; worker liveness moved to a guard row (migration 115) | SO-09 (rotation and idle release), SO-62 |
| 2.2 | #498, #534, #536 | Implemented; adoption mark per slot; fixed mode keeps standbys | SO-52, SO-53, SO-61 |
| 2.3 | #498, #535 | Implemented; flag-off renders restored; still no golden render | SO-67 |
| 2.4 | #498, #537 | Implemented; envelope v3, responder signatures, role allowlist | SO-15, SO-17, SO-32, SO-34, SO-36, SO-59, SO-66 |
| 2.5 | #498, #534, #535 | Implemented; recorder state now replicated across controllers | SO-04, SO-24, SO-38 to SO-40, SO-58, SO-72 |
| 2.6 | #498 | Implemented | — |
| 2.7, 4.5 | #498, #512 | Implemented; dashboard conventions still not followed | Review 2026-12-09 section 3, Low items |
| 3.1 | #509 | Implemented; no audited loop list | SO-61, SO-65 |
| 3.2 | #509, #534, #535 | Implemented; queue loop fixed; two ceiling functions remain | SO-02, SO-14, SO-27, SO-63, SO-64, SO-73 |
| 3.3 | #509 | Mostly implemented; archive findings untouched | SO-22, SO-29 to SO-31 |
| 3.4 | #509, #534 | Implemented; reverse connector and DNS fleets fixed; ownership conflicts handled wrongly | SO-20, SO-21, SO-41, SO-43, SO-44, SO-55 to SO-57, SO-68 to SO-71 |
| 3.5, 3.6 | #509, #534 | Implemented; no two-slot test for plan stop, scenario groups, goal control or notifications | SO-15 |
| 3.7 | — | Skipped by design (WP1.4) | — |
| 4.1–4.4 | #512, #534, #536 | Implemented; vacant-slot signal and retiring checks fixed | SO-12, SO-13, SO-46, SO-49, SO-50, SO-74, SO-75 |
| 5.1 | #534 | Half: 24 lab scenarios, one stale run each, 14 with weak assertions | Review 2026-12-09 section 5 |
| 5.2 | #534 | A third: scripted functional test at the D5 counts, no recorded result | Review 2026-12-09 section 5 |
| 5.3 | #534 | Half: one mixed-version lab run; no ordered procedure | Review 2026-12-09 section 5 |
| 5.4 | #534 | Half: short additions with some wrong details; design notes stale | Review 2026-12-09 section 5 |

### Phase 1 — Instrument and measure (no behavior change)

| WP | Change | Where | Tests and exit |
| --- | --- | --- | --- |
| 1.1 Controller load metrics (S) | Export Go runtime, process CPU and memory, database-pool statistics, active metric streams and hosted-session counts next to the existing gauges. | `pkg/api/prometheus_exposition.go`; values from `pkg/runtimetuning` | Exposition test lists each new metric once per scrape. ServiceMonitor unchanged. |
| 1.2 Instance registry (M) | New table of live instances: ID, process nonce, internal address, build, slot (`0` when active/leader, `null` on standby), state, wrapping-key health, load components, database-clock heartbeat. Each instance upserts its row every few seconds; stale rows expire. A system-administrator read route lists them. | `pkg/storage/controller_instances.go`, migration `103`; `pkg/api/controller_load.go`, `pkg/api/route_registry_system.go`, `pkg/api/server.go`; route guard surfaces | SQLite and PostgreSQL store tests for upsert, expiry and clock source. Route access test. Two processes on one database see each other. |
| 1.3 Load score and state (S) | Compute the score and the accepting/saturated state with hysteresis; publish both. Nothing consumes them yet. Thresholds are system settings. | New `pkg/api` file; `pkg/api/settings.go` | Table-driven tests for each component at its bounds and for hysteresis. Settings validation tests. |
| 1.4 Capacity calibration (M) | Drive one controller, at the shipped resource limits, with rising concurrent runs, generators per run, debug sessions and WebSocket clients. Record where each component saturates and the fan-out volume per instance. | `cmd/apexbench` or `scripts/multiproject`; results in a sizing section of the runbook | A recorded sizing table. Default thresholds set from it. D5 answered or narrowed. **Gate:** Phases 2–4 defaults depend on this. |

### Phase 2 — Ownership safeguards, slots, forwarding, sessions on workers

WP2.1 must be merged and proven before WP2.2 lets any instance hold a worker slot (P9).

| WP | Change | Where | Tests and exit |
| --- | --- | --- | --- |
| 2.1 Ownership safeguards (XL) | Add `tests.execution_slot` only, kept out of the full-row write; the placement state and grant term wait for WP3.2's design note, because a shipped migration is never edited. Match the row's slot in every lease-fenced write to test, archive and capacity rows. Apply the slot rule at every point where recovery chooses a row: reconcile, adoption (an in-memory scan), interrupted-run resolution, the stale re-read, map deletion and the idle-term release. Listing queries stay unfiltered, because they also feed the read model and the mirror. Add the two database guards of section 4.2 (the first migration-declared triggers, so the runner support they need ships with them; the migration runner and repair mode declare a bypass; on SQLite the guard refuses any non-zero slot). An instance holding a slot ≥ 1 uses only slot-scoped generator targets, which are empty in this phase. | Migrations; `pkg/storage/deployment_lease.go`, `sqlite_tests.go`, `sqlite_schedules.go`, `sqlite_idle_execution_lease.go:20`, `schema_migration_runner.go`; `pkg/api/persistence.go:797,1221,1484,3070`; `pkg/api/run_adoption.go:164,299`; `pkg/api/runner.go:2604-2622`; `pkg/api/distributed_epoch.go:340` | With a second term holder on a second lease row: the primary's RUNNING run is not reconciled, adopted or failed; a slot 1 term cannot write a slot 0 row; the primary's generators receive no claim from the second holder, also after the second row's generation passes the first's. A session that declares no slot awareness cannot write a slot 1 row and cannot take slot 0 while a worker lease is live. Existing rows read as slot 0. A stale in-memory save cannot change the slot. |
| 2.2 Slot leases and roles (XL) | `executionLeadership` takes its lease name as a field, and process-wide lease state becomes per-slot (the local-deadline provider, the active-endpoint high-water, the storage sites that hard-code the lease name). A slot contender lets an instance contend for vacant slots (slot 0 first), hold one, and stop contending for the rest; `setContendGate` is the existing hook for refusing contention. Split the leader predicate into "is primary" and "holds a slot". Classify every lease-name reference and every leader-predicate call site (the counts in section 2) and record the table in the PR. A worker runs no global loop and no global recovery step. In this phase a worker is a session host only: it runs no test recovery, epoch keeper, generator discovery, gateway or capacity sweep, and it never publishes slot 0's EndpointSlice. A worker refreshes tests it does not own on read, as a follower does; today a lease holder skips that refresh. Readiness becomes role-aware (section 4.7). Feature flag off: one lease, today's name. | `pkg/api/execution_leadership.go`, `pkg/api/execution_recovery.go:37-96`, `pkg/api/server.go:683-899,2717`, `pkg/api/runner.go:2563,2577`, `pkg/api/scheduler.go:262`, `pkg/api/active_endpoint.go:153`, `pkg/api/tests.go:269`, `pkg/api/readiness.go:610,1320`, `pkg/storage/sqlite.go:140-151`, `pkg/storage/preparations.go`, `pkg/storage/sqlite_schedules.go:1649` | Existing leadership, term and watchdog tests pass unchanged with the flag off. Two slots on one database have independent terms; an instance never holds two; an instance that held one slot and takes another reports and publishes correctly. A worker starts none of the listed loops (asserted per item). A standby and a target-less worker are ready. The classification table has no unclassified site. |
| 2.3 Manifests for several instances (M) | With scale-out on, the ingress sends API paths to the all-replica Service; the generator gateway stays on slot 0's Service in this phase. NetworkPolicy allows controller-to-controller traffic. The peer key comes from the chart's Secret. | `deployments/helm/apexload/templates/{controller,ingress,networkpolicy,secret}.yaml`; `deployments/k8s/*-ha`; `active_routing_test.go` | Render tests for both flag states. The baseline routing test passes with the flag off. |
| 2.4 Owner routing and forwarding (XL) | A design note first, covering the requirements of section 4.3 and the internal command list. Then: each route declares its class, including routes registered outside the route registry; a routing layer ahead of rate limiting, idempotency and audit resolves the owner and forwards HTTP and WebSocket over the authenticated hop; trust decisions read the original peer from a verified envelope; the forwarder authenticates before relaying a body. | Route registry files, `pkg/api/server.go` route registration and `pkg/api/middleware.go`; `pkg/api/auth_resolution.go:192`; `pkg/api/security.go`; `deployments/k8s/leader_routes_test.go` | Every route has a class (test fails on an unclassified route). A forwarded request is rate-limited, idempotency-reserved and audited once, on the owner. Trusted-header identity survives a forward; identity headers sent from a pod without a valid envelope are refused. A large upload through a non-owner succeeds; an unauthenticated one is not relayed. Two-hop and stale-owner cases answer the retryable 503. |
| 2.5 Sessions on workers (XL) | Session creation picks a slot and is forwarded there. The session lease row records the slot. Session durable writes are fenced by the hosting slot's term, through the existing operation context. A per-session debug event stream route replaces the shared WebSocket for debug events, with the dashboard change. The proxy recorder is pinned to the primary (P6). | `pkg/api/handlers_script_debug.go`, `handlers_replay.go`, `handlers_browser_replay.go`, `handlers_recorder_import.go`, `pkg/api/script_debug_manager.go`, `pkg/api/websocket.go`, `pkg/recordbridge`, `pkg/storage/replay_session_leases.go`; `dashboard/src` debugger views | A session created through any instance is reachable, with its debug events, through every instance. Editor access is enforced on the stream. Global and per-project session caps hold across slots. Killing the hosting worker ends its sessions with a clear error; the primary's sweep frees their IDs and leaves live sessions on other slots alone. Browser checks in both auth profiles. |
| 2.6 Shared small state (S) | Move the collector's latest heartbeat and the AI-agent limiter to the cache backend. | `pkg/api/collector_metrics.go`, `pkg/api/ai_agent_handlers.go` | A heartbeat posted to one instance is read from another. The limit holds across instances. |
| 2.7 Controllers page, read-only (S) | System administrators see instances, slots, states and load. | `dashboard/src` Settings; copy follows the dashboard conventions in [AGENTS.md](../../../AGENTS.md) | Unit tests plus a browser check in both auth profiles. |

Phase 2 exit: with a fixed primary, one worker and one standby, sessions land on the worker,
survive loss of the primary, and end cleanly on loss of the worker. Tests still run only on the
primary, and scenario 21 passes.

### Phase 3 — Tests on workers

| WP | Change | Where | Tests and exit |
| --- | --- | --- | --- |
| 3.1 Slot-scoped recovery, completed (XL) | Scope the remaining loops over the test map to the instance's slot: the in-memory half of the idle release, term rotation and its handoff marking, teardown after leadership loss, evacuation resume, and queued CI recovery (primary only). Add the background mirror. A worker now runs the per-run recovery for its slot. | `pkg/api/distributed_epoch_recovery.go:128,205,397`; `pkg/api/runner_shutdown.go:149`; `pkg/api/run_evacuation_recovery.go:445`; `pkg/api/ci_recovery.go:41`; `pkg/api/tests.go:269` | A slot's takeover leaves another slot's RUNNING run untouched. A mirrored run is never adopted, failed, torn down or driven. The audited loop list is in the PR, covering every loop over the test map. |
| 3.2 Admission, placement and launch (XL) | The design note of section 4.4, reviewed before coding, then its implementation: the placement state and grant term on the test row (a migration, with a tracked column or a run-change trigger so the mirror and the grant poll see every change), quota reservations including whole-ramp and goal-ceiling reservations, intended slot, grant and void, the operation that ends an expired term, binding, pickup, per-slot queue gate, relayed synchronous verdicts, and the first-release constraints. | `pkg/api/testexecution.go` (start path, shakeout, promotion, scale and resume), `pkg/api/capacity.go`, `pkg/api/pod_capacity.go`, `pkg/api/preparation.go`, `pkg/storage/deployment_lease.go`, new reservation storage | Quotas hold with runs spread over slots, including two workers scaling the same project at once. Two starts racing through different instances admit in queue order. A grant for a changed term never launches and returns to the queue. A stamped test returns to its own slot. A queued test scales its intended slot's fleet. An empty slot 0 fleet does not hold tests intended for other slots. |
| 3.3 Slot-fenced run writes (L) | Every per-run fenced write uses the owning slot's lease: execution states, checkpoints, continuity, archive finalization and collection, per-run pruning, pod-capacity reservations, capacity operations and their intents. Define the slot window's end, the listed primary writes inside it (grant, void, timeslot unbind, binding repair, reclaim of a pre-execution row after its worker term ended) and the global rows a slot term may write (section 4.2). Move and other edits of an in-window test commit on the slot. Orphan sweeps act only on the sweeping slot's intents. | The slot-owned rows of the WP2.2 table; `pkg/api/capacity_operations.go`, `capacity_operation_owner.go`, `archive_finalization_outbox.go`, `telemetry_checkpoint.go`, `timeslot_reservation.go` | A write under another slot's term is refused. A finished test on a retired slot can be deleted, moved and annotated. A sweep on one slot never terminates another slot's instance. |
| 3.4 Generator partition and slot Services (XL) | Slot placeholder in generator targets; the epoch keeper claims only its slot's targets; `fleet_pools.execution_slot` and a slot on execution targets; disjointness validation; a Service and EndpointSlice per slot, published only by its holder; the gateway admits a reverse generator only for its own slot's target; each slot emits its own fleet's signals; per-slot generator workloads and gateway routes in Helm and the HA overlays. | `pkg/api/distributed_epoch.go:260,340`, `generator_discovery.go`, `generator_gateway.go`, `fleet_autoscaling.go`, `prometheus_exposition.go`, `fleet_pool_*.go`; `pkg/kubeops/active_endpoint.go`; `scripts/generate-keda-queries.py`; `deployments/helm`, `deployments/k8s/*-ha` | A generator in slot 1's fleet never receives a slot 0 claim. Overlapping targets are refused at acquisition. A reverse generator presenting at the wrong slot is refused. A worker with a higher generation than the primary cannot change slot 0's slice. Each fleet's signal has one emitter. The single-slot render is unchanged. |
| 3.5 Run routing (M) | Run-class routes forward to the owning slot, including those keyed by another ID, the per-test stream, and the internal commands for operations that span slots. | Route classes and command list from WP2.4 | Each run-class route is exercised through a non-owner instance. An execution-plan stop reaches runs on two slots. |
| 3.6 Cross-slot features (L) | Audit and fix features that read several runs at once or act on a run from global code: execution plans, scenario groups, goal control, notifications, usage snapshots, provider monitoring. | To be listed by the audit | One test per feature with its runs on different slots. |
| 3.7 Fan-out channels (M, skipped) | **Skipped / superseded per WP1.4**: single-channel Redis fan-out (`~1.15 MiB/s` at 100 concurrent runs) is well within budget ([ENTERPRISE_PLATFORM_RUNBOOK.md](../../ENTERPRISE_PLATFORM_RUNBOOK.md#controller-sizing--capacity-calibration)). | `pkg/api/websocket.go:285`, `pkg/api/cache_backend.go:105` | No implementation required unless future scale exceeds WP1.4 targets. |

Phase 3 exit: with fixed slots, tests run on a worker with their own fleet; the Phase 5 failover
scenarios pass for fixed slots.

### Phase 4 — Automatic scale-out and scale-in

| WP | Change | Where | Tests and exit |
| --- | --- | --- | --- |
| 4.1 Scale decisions (M) | The primary keeps a durable desired slot count and retired marks, and applies the triggers, hysteresis, cool-downs and the maximum from section 4.7. | New `pkg/api` file; a small state row fenced by slot 0's term | Table-driven tests for each trigger and for flapping. A new primary continues from the stored state. No instance contends for a retired slot. |
| 4.2 Controller autoscaling signal (M) | The primary emits the desired replica count and its expiry. A KEDA ScaledObject targets the controller Deployment; a missing signal never scales down. Helm stops forcing two replicas when scale-out is on. | `pkg/api/prometheus_exposition.go`; `deployments/helm/apexload/templates/{keda,controller,pdb}.yaml` and `values.yaml`; `deployments/k8s/ha_controller_render_test.go` | Signal emitted only by an admitted primary. Render tests for KEDA and fixed modes. PodDisruptionBudget reviewed for more than two replicas. |
| 4.3 Drain, retire and removal (L) | The draining and retiring states, the emptiness check, the retire-then-release order, `pod-deletion-cost: "-2147483647"` (`pods: patch`), readiness `503` on retiring, and the `PodReady == False` primary gate (Q2). | Slot contender; scale decisions; `templates/restart-controls.yaml` (`pods: patch` RBAC) | An instance with a run, a granted or bound test, a session or unpublished archive work never retires. A retiring instance returns to standby when demand rises. The lab removal test passes with one busy instance deliberately not ready. |
| 4.4 Slot fleet lifecycle (M) | A vacant slot's fleet scales to its floor: the primary publishes zero demand for vacant slots, so a missing signal does not hold generators up. | `pkg/api/fleet_autoscaling.go`; KEDA templates | A vacant slot's fleet reaches its floor; an occupied slot's fleet is unaffected. |
| 4.5 Controls and copy (M) | Settings for maximum slots, standbys and thresholds; a drain action on the Controllers page; the queue reason and the owning controller shown on a test. | `dashboard/src`; `pkg/api/settings.go` | Unit tests and browser checks in both auth profiles. |

### Phase R — Remediation (added 2026-12-06)

Phase R fixes the defects the implementation review found and replaces the tests that cannot
fail. R1 ships first and on its own, because it affects every install. R2 to R6 can proceed in
parallel once R1 is merged; each fixes the listed findings plus the Medium and Low findings of
its area in the review. Each fix comes with a test that fails before the fix.

| WP | Change | Findings | Exit |
| --- | --- | --- | --- |
| R1 Restore the baseline and a green `main` (M) | Fix the four failing guard tests. Gate start quota enforcement on scale-out (or use one ceiling function in memory and in the database) and defer a refused start instead of retrying it. Restore debug delivery on the shared socket with scale-out off. Install the browser-recording lease reserver only under scale-out. Gate the mirror cadence and the readiness change on scale-out, and remove the base-manifest changes from flag-off renders. Ignore peer headers with scale-out off. | SO-25, SO-02, SO-03, SO-04, SO-05, SO-06, SO-07 | Golden render tests for every flag-off manifest. A test where the database refuses a start the memory admits, on SQLite. Playwright `workflow-runtime-state` passes. Full CI green. |
| R2 Lease and slot safety (L) | Key the adoption-done mark by term. Move worker liveness to a row that fenced writes never lock. Keep the configured standbys in fixed mode. Allow takeover of draining and retired slots while they own work, and publish zero fleet demand only for slots with none. Re-declare slot awareness after a savepoint rollback. | SO-08, SO-09, SO-10, SO-11, SO-45, SO-26, SO-52 | Two real controller processes on PostgreSQL: worker renewal while the primary holds a fenced write; an instance moving between slots adopts before claiming; a worker restarted mid-drain is taken over. |
| R3 Peer security (M) | Clear the peer transport's proxy and add timeouts. Sign the body hash, target instance and a nonce. Fence internal commands by the sender's term, allowlist sender roles per command, and audit them with the causing user. Block `/internal/` at the ingress. Map a peer 401 to a retryable 503 and document key rotation. Bound forwarded bodies. Drive fan-out health from a ping and an owner beacon. | SO-15, SO-16, SO-17, SO-32 to SO-36 | Replay, tampered-body, wrong-target, stale-term and proxy-environment tests. A Redis outage test where the per-test stream falls back to forwarding. A trusted-header test whose forwarder is not itself trusted. |
| R4 Admission and quota (L) | One ceiling function, persisted at admission and used by the primary for every reservation, including slot-0 starts and traffic-profile peaks. Run the project and pool check in `reserve-run-quota`. Retry retained worker shakeout outcomes. Compare status at grant acceptance. Refuse grants of rows bound to another slot in the database. | SO-14, SO-27, review 4.5 admission items | Concurrent `reserve-run-quota` from two workers on PostgreSQL (scenario 23). Scenario 22 end to end. WP3.2 tests rewritten against the real store. |
| R5 Load generators and archives (L) | Rebind only when the partition changes and never push static-only targets. A slot-aware reverse connector. Fast-forward slot 0 on rebind; allow rebinding to or from a held slot only when both slots are idle. Check pool members against the pool's slot. Write archive holds under the slot fleet. Fix finalization ownership at the window's end, stranded rows on vacant slots, unfenced archive writes, and pod-capacity rows of deleted worker tests. | SO-18 to SO-22, SO-28 to SO-31, SO-41 to SO-44 | Two-slot generator claim test with DNS discovery. Real connector enrolling on a worker slot. Rebind 0→1→0 with claims accepted. |
| R6 Scale-in, load score and sessions (L) | Measure CPU used. Remove the KEDA fallbacks and limit scale-down to one pod per period. Count only current-ReplicaSet running and pending pods as surplus. Verify the deletion-cost annotation; require restart controls for controller autoscaling. Clamp `max_slots` to the deployed maximum. Version the scale state. Fix proxy-recorder save routing, browser-recording stop retention, recorder discovery, retained sessions in emptiness, stream close on transient errors and session placement refusal. Re-run WP1.4 to saturation with recorded hardware and commit, and derive the thresholds. | SO-01, SO-12, SO-13, SO-23, SO-24, SO-37 to SO-40, SO-46 to SO-51, SO-53, SO-54 | Cool-down and flapping tests with non-zero cool-downs. A removal test with a busy instance deliberately not ready. Playwright coverage of the per-session stream in both auth profiles. A calibration table with saturation points. |
| R7 Documentation (S) | Bring the WP2.2 classification to per-call-site, and update the WP2.4 and WP3.2 design notes to match the code. Helm creates or requires the peer Secret at render time. | Review 4.5 documentation items | `scripts/check-docs.py` passes; notes match the code. |

Phase R exit: no open Critical or High finding; a fresh review of the changed areas finds none;
CI is green on the merged result.

State of Phase R on 2026-12-09 (`main` at `463f40d7d`):

| WP | PR | State | Left to do |
| --- | --- | --- | --- |
| R1 | #535 | Mostly done: SO-03, SO-05, SO-06, SO-07 and SO-25 fixed; the queue loop of SO-02 fixed | Use one ceiling function with scale-out on (SO-02). Remove the reason prefix (SO-63). Drop the recording lease for HA without scale-out (SO-04). Golden flag-off renders. Undo the baseline changes #534 made (SO-58, SO-64, SO-70). Fix the three failing tests (SO-60). |
| R2 | #536 | Mostly done: SO-10, SO-11, SO-26, SO-45 fixed (SO-08 by #534) | Decouple worker rotation and idle release from the primary's row (SO-09). A holder with no slot must not report slot 0 (SO-61). A follow-up migration for SO-62. SO-52 remainder. Two-process tests. |
| R3 | #537 | Half done: SO-16, SO-33, SO-35 fixed | Sign responses with the key that verified the request, and document rotation (SO-59, SO-32). Verify the signature before reading the body (SO-66). Prove sender identity with the owner token and exact generation, fence the remaining commands, write audit events (SO-15). Serve `/internal/` on its own port (SO-67). Fan-out hysteresis and owner heartbeats (SO-17). The rest of SO-34 and SO-36. |
| R4 | In progress | Not on `main` | As planned, plus SO-65 (primary reclaim of a worker's row), SO-73 and the admission items of the 2026-12-09 review. |
| R5 | — | Not started; #534 fixed SO-18, SO-19, SO-28 and SO-42 | **First: SO-55**, then SO-56 and SO-57. Then SO-20 to SO-22, SO-29 to SO-31, SO-41, SO-43, SO-44, SO-68 to SO-71. |
| R6 | — | Not started; #534 and #536 fixed SO-01's source, SO-23, SO-37, SO-47 and SO-54 | SO-12 and SO-13 first. Then SO-24, SO-38 to SO-40, SO-46, SO-48 to SO-51, SO-53, SO-72, SO-74 to SO-76. Wire in the scale-state compare-and-swap that migration 115 added. |
| R7 | — | Not started | As planned, plus the runbook corrections in the 2026-12-09 review, a README for the `*-scaleout` overlays, and this plan's own status. |

Two rules for the rest of Phase R, from what the re-audit found:

- A fix PR updates or removes the tests it invalidates. #535 and #537 merged with tests they had
  broken.
- A qualification PR carries no production change. #534 carried about 20,000 lines of it, most
  of it added after most of its lab evidence was recorded.

### Phase 5 — Qualification and documentation

Compose-runnable part met on 2026-12-13 (section 6.3 of the 2026-12-09 review); evidence is under
`docs/qa/ha-audit/evidence-2026-12-12/`. Done: three repetitions of every Compose-runnable scenario
except SL1, the single-slot matrix, 12 of the 14 weaker scenarios strengthened (all but 7 and 8) and
the checker rule that could not fail fixed, a 2-hour soak (SL1) with a random fault each round, the
drain half of scenario 8 (S08F), the ordered upgrade procedure in the runbook, and a rolling upgrade
from `main` (U1). What remains:

- ~~Show the scale-in removal (scenario 8, invariant 7) and scenario 7 on Kubernetes.~~ Done
  2026-12-14 on kind (`scripts/ha-lab/kind/`): both scenarios 3 of 3; see section 6.4 of the
  2026-12-09 review for what the kind runs do not cover.
- Calibrate the load score on real deployment nodes (SO-51).
- Soak at the D5 target scale; the lab soak runs three slots on one machine.

| WP | Change | Exit |
| --- | --- | --- |
| 5.1 Lab scenarios (XL) | Extend the HA lab (`scripts/ha-lab`, `deployments/docker/ha-lab`) to several slots and run section 12. | Every invariant in section 4.9 demonstrated with recorded evidence; the existing single-slot scenarios still pass. Section 12 rows 7 and 8 (lab `S07`, `S08`) need controller autoscaling, which refuses to start without an in-cluster Kubernetes pod client: the Compose lab records them as skipped, and their evidence must come from a Kubernetes run, so they cannot meet this exit criterion until a Kubernetes harness exists. Follow-up, not implemented: the drain half of row 8 does not need autoscaling and could run on Compose in fixed mode. |
| 5.2 Soak (L) | A multi-slot soak at the D5 target with scale-out and scale-in cycles. | No orphaned run, no leaked slot, no generator claimed by two slots. |
| 5.3 Upgrade path (M) | Rolling upgrade across slots, including an older build left running (invariant 10). | Documented procedure; a mixed-version lab run. |
| 5.4 Documentation (M) | Runbook section, sizing guide, [CLUSTERS_AND_CLOUD.md](../../CLUSTERS_AND_CLOUD.md), the AKS and EKS READMEs, the architecture summary in [AGENTS.md](../../../AGENTS.md), and the generated API and data-model artifacts. | `scripts/check-docs.py` passes. |

## 6. Schema migrations

Each is one migration, following the sealed-baseline rules in [AGENTS.md](../../../AGENTS.md).
All of the program's migrations so far have shipped; they are never edited again. Further fixes
that change the schema or the guard functions (SO-62 among them) add new migrations from 116.

| Phase | Version | Migration | Notes |
| --- | --- | --- | --- |
| 1 | 103 | `controller-instances` | Instance registry; no boolean columns; database-clock expiry. |
| 2 | 104 | `tests-execution-slot` | Integer, default 0; not an authored column and not part of the full-row write. |
| 2 | 105 | `slot-aware-ownership-guards` | The first migration-declared triggers: the `tests` guard and the lease-table guard with the slot-awareness mark. The runner, repair mode and the drift report know them, and the runner and repair mode declare a bypass. On SQLite the `tests` guard refuses any non-zero slot. |
| 2 | 106 | `replay-session-leases-execution-slot` | Existing rows are slot 0. |
| 3 | 108 | `tests-placement-and-grant` | Placement state and grant term; also re-declares the `tests` guard. |
| 3 | 109 | `test-quota-reservations` | Primary-owned reservation rows. |
| 3 | 110 | `fleet-pools-and-targets-execution-slot` | Integer, default 0. |
| 3 | 111 | `capacity-intents-execution-slot` | Slot on capacity intents. |
| 4 | 112 | `controller-scale-state` | Desired slot count, drain and retired marks; re-declares the lease guard. |
| 5 | 114 | `scaleout-phase5-hardening` | Guards for live tables and related rows. |
| R2 | 115 | `scaleout-slot-guard-and-scale-revision` | The singleton `controller_slot_guard_state` row that worker lease writes read instead of locking the primary's lease row; a revision column on the scale state. The compare-and-swap it enables is not used yet (SO-50). |

Migrations 107 (`retire-scenario-data-pool-bindings`) and 113 (`report-definitions`) belong to
other programs.

## 7. Configuration surface (as implemented)

| Setting | Meaning |
| --- | --- |
| `APEXLOAD_CONTROLLER_SCALE_OUT` | Enables slots, forwarding and placement. Requires `APEXLOAD_CONTROLLER_HA`, PostgreSQL, Redis/Valkey and a peer key; refused on SQLite and the PaaS targets. |
| `APEXLOAD_CONTROLLER_AUTOSCALING` | KEDA mode: the primary emits the desired controller replica count. Without it the install runs in fixed mode. |
| `APEXLOAD_CONTROLLER_MAX_SLOTS` | Upper bound on slots, 1–64; process default 8; Helm default 2 in fixed mode and 8 with autoscaling. Must match the rendered slot fleets and Services; the `controller_scaling.max_slots` system setting can currently exceed it (SO-49). |
| `APEXLOAD_CONTROLLER_STANDBYS` | Warm standbys beyond the occupied slots; default 1. Kept in KEDA and fixed mode (SO-10, fixed in #536). The `controller_scaling.standbys` system setting can lower it (SO-74). |
| `APEXLOAD_CONTROLLER_PEER_KEY_FILE` | Active and previous HMAC keys, hot-reloaded. |
| `APEXLOAD_CONTROLLER_PEER_SCHEME`, `APEXLOAD_CONTROLLER_PEER_CA_FILE`, `APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME` | HTTP or HTTPS between controllers, the CA used to verify peers, and the server name expected in their certificates. |
| `APEXLOAD_CONTROLLER_INTERNAL_ADDR` | The address other controllers forward to; falls back to the pod IP, then `127.0.0.1`. |
| `APEXLOAD_CONTROLLER_PEER_HEADER_TIMEOUT` | How long a forward waits for the owner's response headers; default 45 s. |
| `APEXLOAD_GENERATORS` slot placeholder | `{slot}` in a target, resolved after an instance acquires a slot. |
| `APEXLOAD_EXECUTION_SLOT` (load generator) | The slot a reverse-enrolled generator connects to. Without it the generator learns its slot from slot 0 (SO-71). |
| Helm `controller.scaleOut.*`, `controller.scaleOut.autoscaling.*` | The same settings, plus the controller ScaledObject in `controller-keda.yaml`. The Kustomize `*-scaleout` overlays are fixed mode only. |
| System settings `controller_scaling` | Placement and scale-out thresholds, hysteresis, per-slot stream and session limits, cool-downs, maximum slots. |

## 8. Compatibility and rollout

- Flag off is the default. With it off there is one lease with today's name, followers refuse as
  today, and the manifests render as on the baseline. R1 restored most of this. On `main` at
  `463f40d7d` it still does not hold for SO-04 (under HA), SO-58, SO-63, SO-64 and SO-70, and for the
  baseline Low items in section 4.4 of the 2026-12-09 review.
- The safeguards of WP2.1 are not behind the flag. Once the slot column exists, no instance
  reconciles a row of another slot, whatever its flag says.
- Turning the flag off is refused while a worker slot is held, a worker-owned test or session is
  active, or a waiting test is bound to a slot ≥ 1. The implementation also refuses it while an
  unfinished provisioning request or capacity intent names a worker slot (SO-54, fixed in #534).
- The migration ledger is checked only at start, so it does not stop an older instance that is
  already running. The database guards do: an older build declares no slot awareness, so it
  cannot write a worker-owned row and cannot take slot 0 while workers hold slots
  (invariant 10). WP5.3 proves the upgrade order with an older instance left running.
- Each phase ships behind the flag and is usable alone: Phase 2 relieves the leader of sessions
  without moving test execution.
- Rolling upgrade restarts every instance, so each slot fails over once. Runs with the continue
  policy are adopted; others follow their policy, as on a two-replica upgrade today. The upgrade
  procedure (WP5.3) must say how to drain first.

## 9. Follow-on work (not in this program)

- **Lineage-aware generator epoch.** Keying the generator's epoch by slot lets one pool serve
  several controllers, one controller per generator at a time, and makes pool rebinding an online
  operation. It changes the generator claim protocol
  (`planClaimLocked`, `pkg/distributed/generatorrpc/execution_epoch_manager.go:120`) and needs
  its own audit.
- **Placement epoch.** Releasing a stamped test from its slot, so a queued test can move and a
  slot with waiting tests can retire. Every comparison of execution generations would have to
  compare the placement first.
- Multi-controller on Container Apps and ECS.
- A coordinator-only primary for very large installations.
- The proxy recorder, prepared starts and project-scoped live tables on workers.

## 10. Risks

| Risk | Mitigation |
| --- | --- |
| The plan changes fencing that was audited in November. | Slot 0's path is unchanged; Phase 5 re-runs the single-slot lab before the multi-slot scenarios. |
| A second term holder reconciles the primary's runs or claims its generators. | WP2.1 ships and is proven before any worker slot can be held (P9); scenario 21. |
| The primary's mirror makes a healthy worker run look like an orphan and fails it. | The slot rule applies wherever recovery chooses a row and is unconditional; fenced writes match the row's slot; scenario 2. |
| An older build left running takes slot 0 and claims workers' load generators. | The lease guard refuses the acquisition (section 4.2); scenario 12. |
| The start path is the least understood part, and the split loses or doubles a test. | WP3.2's design note is a gate. Grants bind to exact terms and are voided only on proof; scenarios 3, 16 and 22. |
| Quota is decided on stale data. | One decider; reservations are durable; scale-up and resume ask the primary; scenario 23. |
| Forwarding weakens authentication or doubles side effects. | Authenticated hop; routing ahead of the middleware chain; WP2.4's design note; scenarios 17 and 18. |
| Two slots are configured with the same generator and one fences the other's runs. | Disjointness validation; slot-scoped gateway admission; scenario 6. A generator still has one owner, so load is never doubled. |
| Slot affinity keeps a waiting test on a slot that should retire. | Placement fills low slots first; an administrator can cancel or recreate the test; the placement epoch is the follow-on (Q9). |
| Thresholds are guesses until measured. | WP1.4 gates the defaults. |
| Scale-in removes a busy instance. | Explicit choice of the instance to remove, role-aware readiness, the WP4.3 spike and its lab test. |
| A capacity orphan sweep on one slot terminates another slot's instances. | Slot-scoped intents and sweeps (WP3.3). |
| The primary is a single point for admission and quota decisions. | Same exposure as today for starts; workers' runs no longer depend on it to keep running. |
| Database connections and Redis fan-out grow with instances. | Sizing guide; conditional WP3.7. |
| Rolling upgrades disturb more runs than today. | Drain-first procedure (WP5.3). |
| Code merged without CI or multi-process tests looks proven but is not. | Phase R replaces the in-process store doubles with real two-process PostgreSQL tests; CI must be green before Phase 5 is re-run. |
| Fixes add defects of their own (SO-55, SO-58, SO-59, SO-63 came from fix and hardening PRs). | Small fix PRs, each reviewed against the invariants in section 4.9; no production change in qualification PRs. |
| Scale-out work changes behavior for installs that never enable it. | Golden flag-off renders and flag-off regression tests in R1; invariant 9 is checked in every later review. |

## 11. Open questions (resolved)

| ID | Question | Decision |
| --- | --- | --- |
| Q1 | D5: the target scale. | Resolved: 50–100 concurrent tests, 4–8 max slots (`APEXLOAD_CONTROLLER_MAX_SLOTS=8`), ~100 interactive users. |
| Q2 | Which mechanism removes exactly the retiring instance? | Resolved: `Deployment` + coordinated `retiring` state. The retiring standby sets `controller.kubernetes.io/pod-deletion-cost: "-2147483647"` (`pods: patch` RBAC) and flips `/api/v1/system/readiness` to `503` (`reason: "retiring"`). Primary lowers the desired replica count only after observing `PodReady == False` on the retiring pod and zero `Pending`/unassigned controller pods. |
| Q3 | How should a pool be rebound to another slot before the lineage-aware epoch exists? | Resolved: Fast-forward the target slot's `scheduler_leases.generation` in PostgreSQL to `GREATEST(target_gen, source_max_gen) + 1` inside the primary-fenced idle-pool rebind transaction (verifying zero active/bound tests, no active `capacityTakeoverSweep`, and no open provisioning/capacity intents). |
| Q4 | Can runs on workers use project-scoped live tables and prepared starts, or do they stay on slot 0? | Resolved: Prepared starts (`/preparation`) and project-scoped live tables stay on slot 0 in the first release; requesting `/preparation` on a row or pool bound to `slot >= 1` returns `409 Conflict`. |
| Q5 | Should the per-test live stream be forwarded to the owner or served locally from fan-out? | Resolved: Serve `/api/v1/tests/{id}/stream` locally from Redis fan-out when Redis fan-out is healthy, falling back to 1-hop forwarding to the owning slot when Redis is degraded. |
| Q6 | Should `MaxConcurrentTests` stay one installation-wide number, with its default of 10 raised by the operator, or gain a per-slot budget? | Resolved: Keep `MaxConcurrentTests` installation-wide alongside per-slot load saturation. |
| Q7 | Does the authenticated hop also need mutual TLS between controllers, and how is the peer key rotated? | Resolved: HMAC-SHA256 authenticated peer envelope with hot-reloaded `active` + `previous` keys from `APEXLOAD_CONTROLLER_PEER_KEY_FILE`, over HTTPS/TLS when configured on the controller listener (HTTP allowed in-cluster behind NetworkPolicy / dev). **Superseded 2026-12-11 (owner):** with scale-out on in production the peer hop must use TLS with a peer CA (`APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE` or the controller certificate, plus `APEXLOAD_CONTROLLER_PEER_CA_FILE`), unless `APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true` attests a service mesh with mutual TLS; plain HTTP is allowed only outside production, with a warning. The peer hop is served on a dedicated `:8090` listener by default. |
| Q8 | A granted test reserves quota while its slot works on it. Is that acceptable, given that a queued test reserves nothing today? | Resolved: Yes — reserve quota at grant time (released immediately on pre-shakeout refusal or void; pre-shakeout refusals on `QUEUED` tests do not permanently stamp `execution_slot`). |
| Q9 | A test waiting in the queue stays bound to its slot (P8), for example while a shakeout awaits review. Should a draining slot wait for it, or is the placement epoch needed in this program? | Resolved: Draining slots wait for bound queued tests (`SHAKEOUT_REVIEW`, stamped `QUEUED`/`PENDING`) unless canceled, deleted, or recreated. |
| Q10 | What may a worker's run do while the primary is failing over and no quota decision is available? | Resolved: Ramps and goal control run inside admission ceiling reservations; manual scale-up or resume beyond the held reservation returns retryable `503` (`Retry-After: 2`, `code: "primary_controller_unavailable"`). |

Implementation deviations from these decisions, found on 2026-12-06 and 2026-12-09. All are
fixed as of 2026-12-12; section 6 of the 2026-12-09 review gives the status of each finding.

- **Q2:** the deletion-cost annotation is never read back, the gate ignores other not-ready pods,
  and surplus detection counts surge and evicted pods (SO-13, SO-46). Fixed in #542 and on
  `fix/scaleout-reaudit-remainders`.
- **Q3:** slot 0 is never fast-forwarded in the rebind transaction; since #534 a term rotation
  does it afterwards, which is unsafe between live slots (SO-55, SO-57). Rebinding is refused
  while either slot is held (SO-20). Fixed in #541, #543 and on `fix/scaleout-reaudit-remainders`;
  moving a pool back to a busy slot 0 stays refused by owner decision (2026-12-11).
- **Q5:** a watchdog now clears fan-out health, so the per-test stream falls back to forwarding.
  The shared WebSocket answered 503 on every controller during a Redis outage (SO-17). Fixed in
  #543: it stays open and degrades. The resync after a fan-out gap is on
  `fix/scaleout-reaudit-remainders`.
- **Q7:** the envelope was `apexload-peer-v3`, and a response was signed with the responder's
  active key, so a staggered rotation made requests run and still report 503 (SO-59). Fixed in
  #543; the envelope is now `apexload-peer-v4`.
- **Q10:** ramps and goal control run inside the admission reservation as decided, but the
  fallback ceiling formula read traffic-profile fields that are never serialized (SO-14). Fixed
  in #539 and on `fix/scaleout-reaudit-remainders` (migration 118).

## 12. Qualification scenarios

Each scenario has a lab implementation (`scripts/ha-lab/scenarios.py`, S01 to S24, plus S08F, SL1
and U1). On 2026-12-12 every Compose-runnable scenario except the SL1 soak passed three times
against `fix/scaleout-reaudit-remainders`, and 12 of the 14 that asserted less than stated here (all
but 7 and 8) now assert the stated outcome; evidence is under `docs/qa/ha-
audit/evidence-2026-12-12/`. Scenarios 7 and 8 need Kubernetes for their pod-removal half; S08F
covers the drain half on Compose, and the kind harness in `scripts/ha-lab/kind/` ran both on
2026-12-14 (3 of 3 each, evidence under `docs/qa/ha-audit/evidence-2026-12-12/kubernetes/`). Scenario 16 phase 2 is decided (owner, 2026-12-13): a worker
killed after a test's first commit but before load starts ends the test FAILED ("could not be
resumed"), as a single HA controller does, and row 16 now allows that ending; the lab accepts it
only with that cause and no load sent.

| No. | Scenario | Proves |
| --- | --- | --- |
| 1 | Two slots running; kill the worker. A standby adopts only the worker's runs. | Invariants 1, 5, 6 |
| 2 | Kill the primary while workers run. Worker runs finish with archives; the new primary mirrors them, adopts none, and counts them against quotas when it admits the next test. | 4, 5, 6 |
| 3 | Primary and one worker die with one standby. Slot 0 is taken first; the worker's runs follow their policy until a replacement arrives; its unstamped grants return to the queue. | 2, 6 |
| 4 | Cut a worker from the database. It steps down, its generators' epoch lapses, the successor adopts. | 1, 3 |
| 5 | Cut the link between primary and worker only. Forwarding fails retryably, runs continue, placement avoids the unreachable worker. | 6, 8 |
| 6 | Bind one generator to two slots, and present a reverse generator at the wrong slot. One owner; the other slot refuses and reports a configuration fault. | 3 |
| 7 | Saturate slot 0. A standby takes slot 1 within one renewal interval and the waiting test starts there; a new standby arrives. | Objective |
| 8 | Drain the highest slot while it runs a long test, with another busy instance deliberately not ready. The slot is removed only after it empties, no standby re-takes it, and the removed pod is the retiring one. | 7 |
| 9 | Rolling upgrade across three slots with continue-policy runs. | 1, 2 |
| 10 | Kill a worker hosting debug sessions. Sessions end with a clear error and their IDs are freed. | 6 |
| 11 | The owner changes while a request is in flight. One retryable answer, no loop. | 8 |
| 12 | An instance of an earlier build keeps running while workers run tests, and tries to take slot 0. The acquisition is refused; it writes none of their rows and no worker's load generator accepts a claim from it. | 10 |
| 13 | Redis outage with several slots. Runs continue; cross-instance events degrade; forwarding is unaffected. | 6 |
| 14 | PostgreSQL outage spanning lease renewals with several slots. Each slot behaves as the single leader does today. | 1, 9 |
| 15 | Scale-out disabled and no worker-owned work. The single-slot lab passes unchanged. Disabling while a worker runs a test is refused. | 9 |
| 16 | Kill a worker between grant and its first commit, and again between that commit and dispatch. The test starts once, or returns to the queue (unstamped) or to its slot (stamped); it never runs twice. A test whose worker dies between its first commit and dispatch may instead end FAILED ("could not be resumed") without sending load, as on a single HA controller (owner decision, 2026-12-13). | 1, 2 |
| 17 | Trusted-header sign-in through a non-owner instance. Identity is preserved; identity headers sent from a pod without a valid envelope are refused. | 8 |
| 18 | A create request with an idempotency key through a non-owner instance, then its retry. One resource, one reservation. | 8 |
| 19 | Remove an instance that relays browser streams. The streams reconnect; no load generator loses its tunnel. | 6 |
| 20 | A worker's lease generation exceeds the primary's. Slot 0's Service still points at the primary, and the primary's generators accept no claim from the worker. | 3, 5 |
| 21 | Phase 2: a worker acquires its slot while the primary runs tests. The tests are not reconciled, adopted or fenced. | 5 |
| 22 | A worker rotates its term while it holds a grant. The grant is refused first and the test is granted again; it starts once. | 1 |
| 23 | Two workers scale runs of one project up at the same moment while a start is admitted. The project and pool limits hold. | 4 |
| 24 | Delete, move and annotate a finished test whose slot has been retired. | 5 |
