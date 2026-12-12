# Docker HA lab

A disposable Docker Desktop stack for testing controller leadership and
failover: three HA controllers and four generators sharing one PostgreSQL and
one Redis, with a fault-injection proxy in every controller's path. It exists
for audits. It is not a deployment profile and proves nothing about node,
zone, storage or managed-database failure.

Everything the lab creates belongs to the compose project `apexload-halab`
(or `apexload-halab-2` … `-10` for parallel copies): its own networks, volumes
and host ports on `127.0.0.1`. It does not read or change the developer compose
stack, its volumes, or the database files at the repository root.

## Run it

```bash
make ha-lab-build          # secrets into .state/ (git-ignored), then the three images
make ha-lab-up             # clean stack; waits for one admitted leader
make ha-lab-status         # lease row and each controller's view
make ha-lab-scenario SCENARIO=B3 ARGS="--policy continue --reps 3"
make ha-lab-down           # removes every lab container, network and volume
make ha-lab-test           # unit tests for the invariant checker
```

`scripts/ha-lab/run-scenario.sh <id>` starts a new stack for every repetition,
seeds a script and a test through the API, injects the scenario's faults,
collects evidence and runs `check_invariants.py` on it. Results land in
`docs/qa/ha-audit/evidence/<scenario>/<policy>/rep-<n>/` (`meta.json` and
`verdicts.json` are tracked; `raw/` is not). `scripts/ha-lab/run-matrix.sh
<instance> "<scenario> [options]" …` runs a list of scenarios on one lab
instance; start several with different instance numbers to run side by side.

A scenario the lab cannot run is skipped, not run: `run_scenario.py` prints
`<id> SKIPPED: <reason>`, writes the reason to
`docs/qa/ha-audit/evidence/<scenario>/skipped.json`, and `summarize.py` lists
it as SKIPPED. `S07` and `S08` are skipped this way. They turn on controller
autoscaling, and a controller with `APEXLOAD_CONTROLLER_SCALE_OUT=true` and
`APEXLOAD_CONTROLLER_AUTOSCALING=true` refuses to start without an in-cluster
Kubernetes pod client and namespace, which the lab does not have. Their
evidence must come from a Kubernetes run, so until a Kubernetes harness exists
they cannot meet the WP5.1 exit criterion. The repetitions already in their
evidence directories were recorded before that refusal existed (they passed
scale-in without a pod client, which the controller now refuses):
`summarize.py` reports them as superseded and does not count them. A scenario
that runs again deletes its `skipped.json`. Follow-up, not implemented: the
drain half of `S08` (slot 1 stays held while its run is active, is released
once it empties, and no standby re-takes it) does not need autoscaling, so a
fixed-mode variant (`HALAB_AUTOSCALING=false`) could run here; the
retiring-standby half could not.

Resources: one instance uses well under 1 CPU and about 0.3 GB at the reduced
load profile, and under 2 CPUs at the scale profile (800 VUsers, about 3 200
requests/s). The limit on parallel instances is the Docker API and the host,
not CPU: the audit ran ten instances on Docker Desktop with 8 CPUs and
15.6 GiB, and saw the Docker VM freeze for 2 to 3 s every few minutes. Do not
run Go builds on the host while scenarios are running; they cause the same
freeze.

The checker guards against the lab's own noise. Every observer tick times one
Docker API call. A repetition is INVALID (rerun, never counted) when that
latency exceeds 1 s at the 95th percentile or when the once-a-second poll runs
more than a second late. A shorter freeze does not invalidate and changes no
verdict. When the load-continuity check fails and some of its low seconds lie
within 2 s of such a freeze, the failure stands and its text says so: run the
repetition again before holding the dip against the product.

| Suite | Coverage |
|---|---|
| Generator-side HA | `H1`–`H3` (direct) + reverse generator reconnection / crash during run |
| Multi-controller scale-out | `S01`–`S24` (`S1`–`S10`: slot lease monotonicity, immutable slot affinity, generator slot lineage, quota reservations, slot-fenced isolation, failure isolation, Q2/Q7 safe scale-in, 1-hop peer forwarding/auth, disable gate, mixed-version DB trigger guard); `S07` and `S08` are Kubernetes-only and skipped here |

Note `scripts/ha-lab/observer.py` also tracks per-slot leases and `controller_instances` when `HALAB_SCALE_OUT=true` is enabled.

## What is in the stack

| Service | Purpose |
|---|---|
| `controller-1..4` | `Dockerfile.controller` image, `APEXLOAD_CONTROLLER_HA=true`, PostgreSQL store, Redis cache, one shared wrapping key, static generator fleet (or per-slot `slot-{slot}-*` targets and `APEXLOAD_CONTROLLER_SCALE_OUT=true` in scale-out scenarios `S01`–`S24`, with `HALAB_SCALE_OUT`, `HALAB_AUTOSCALING`, `HALAB_MAX_SLOTS`, and `HALAB_STANDBYS`). Each is on its own private network and reaches PostgreSQL, Redis, peers (`peer-1..4`), and generators only through its own toxiproxy. The lab sets `APEXLOAD_CONTROLLER_PEER_ADDR=api`, so with scale-out on the peer hop stays on the API port that the `peer-N` links forward to and that the I3 unauthenticated `/internal/` probe reaches; a real deployment uses the dedicated `:8090` peer listener. The lab runs with `APEXLOAD_ENV=development` and plain HTTP between controllers, so each scale-out controller logs one peer-transport warning at startup. |
| `toxiproxy-1..3` | One per controller. On that controller's network it answers to `pg`, `cache` and `gen-1`..`gen-4`, so every controller uses the same addresses while its links can be cut, delayed or throttled independently. |
| `generator-1..4` | `Dockerfile` image, each with its own state and archive volume and a fixed address. |
| `postgres`, `redis` | PostgreSQL 16 with `max_connections` set explicitly; Redis 7 with a password and AOF. |
| `target` | The system under test and the ground truth: counts requests per second and per generator address (`target/target.py`). |
| `sinks` | Mock Teams, Confluence and Power BI receivers that journal every call (`sinks/sinks.py`). |
| `edge` | HAProxy. The path prefixes that `deployments/k8s/onprem/controller-ingress.yaml` sends to the active Service go to the admitted leader only; everything else is balanced across ready controllers. |
| observer | A host process (`scripts/ha-lab/observer.py`), not a container. Once a second it records the lease row straight from PostgreSQL, every controller's liveness, readiness, execution-readiness and a harmless write probe, Docker's container state, each generator's durable epoch file, edge routing and the target's counts. |

Host ports use a two-digit prefix per instance (28 for instance 1) and a fixed
suffix: `080` edge, `084` edge statistics, `081`-`083` controllers, `091`-`093` controller metrics,
`190` target, `191` sinks, `291`-`294` generator health, `471`-`473` toxiproxy.

## Faults

`scripts/ha-lab/faults.py <primitive>` (see `--help`). Every primitive names
only lab containers, can be repeated safely and appends a UTC-stamped record,
with what it observed afterwards, to the repetition's event journal.

| Primitive | Effect |
|---|---|
| `kill`, `term`, `pause`, `unpause`, `start`, `restart` | Container signals. `kill` leaves the container down (a lost node); `pause` freezes every process (the container form of SIGSTOP). |
| `partition <ctl>:<link> [blackhole\|refuse]` | Cut one controller's link to `pg`, `redis`, `gen-N`, `all-gen` or `all`. Black hole: bytes vanish and connections hang. Refuse: connections reset. |
| `latency`, `bandwidth`, `slow-close`, `conn-loss` | Toxiproxy toxics on one link. |
| `packet-loss <ctl> <pct>` | `tc netem` loss on the controller's private interface. |
| `isolate`, `rejoin` | `docker network disconnect` / `connect` for every network of one controller. |
| `pg-stop`, `pg-start`, `pg-lock-lease-row`, `pg-exhaust-connections`, `pg-terminate-backends` | PostgreSQL outages and contention. |
| `redis-stop`, `redis-start`, `redis-flushall`, `redis-latency` | Redis outages. |
| `probe <ctl>:<link>` | Sends real traffic over a link from a throwaway container on that controller's network, to prove a link fault is in effect. |
| `heal [ctl]` | Removes every link fault, loss rule and isolation. |

`clock-offset` is refused. Controllers are static Go binaries that read the
clock through the vDSO, so an `LD_PRELOAD` faketime library has no effect, and
containers on one kernel cannot have different wall clocks. Clock-skew
scenarios need separate hosts or VMs.

## How the lab differs from AKS

| Kubernetes / AKS | Lab | Consequence |
|---|---|---|
| The leader patches itself into the `apexload-controller-active` EndpointSlice, fenced by lease generation. | HAProxy polls `/api/v1/system/execution-readiness` once a second. | Routing convergence is measured for the pull model only. The fenced publish, its RBAC and stale-slice behaviour are not exercised. |
| Generators are found through `dns://` on a headless Service; KEDA scales the StatefulSet. | Static fleet (`APEXLOAD_GENERATORS`), four fixed generators. | Discovery during failover, scale-in protection and KEDA's reaction to the demand gauge are not exercised. Only the gauge itself is observed. |
| Shared object storage for archives, ReadWriteMany staging. | One named volume mounted at `/data` in all three controllers, filesystem archive backend. | Object-store outages and a leader's private staging disk are not exercised. |
| kubelet restarts a container whose liveness probe fails; PodDisruptionBudget; `terminationGracePeriodSeconds: 45`. | Docker reports health but never restarts on it. The observer records what a kubelet would have done (three failures at 20 s). `stop_grace_period` is 45 s. | Restart cascades are inferred, not observed. PDBs and evictions are not exercised. |
| Pods on different nodes and zones; real network latency; node loss removes the pod's disk. | One VM, one kernel, shared CPU. `kill` stands in for node loss, and volumes survive it. | No cross-node latency, no storage loss, no clock skew between replicas. |
| Managed PostgreSQL and Redis with their own failover. | Single containers; an outage is a stopped container. | Primary failover, replication lag and a clock step on the database host are not exercised. |
| TLS and token on controller-to-generator gRPC; OIDC or trusted-header auth. | Plaintext gRPC and the development auth bypass. | Authentication paths during failover (including the Redis-backed ones) are not exercised. |
| Reverse-connect generators through the gateway. | Direct connections only. | Reverse-tunnel reconnection to a new leader is not exercised. |
| KEDA scales the controller Deployment from the primary's autoscaling signal; the primary annotates a retiring standby and reads the annotation back through the Kubernetes API. | No Kubernetes API. | Controller autoscaling cannot run: a controller with it on refuses to start. `S07` and `S08` are skipped, and their evidence must come from a Kubernetes run. |
