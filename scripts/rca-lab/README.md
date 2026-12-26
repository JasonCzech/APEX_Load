# Root-cause reference-system lab

A real system with known faults, for the
[root-cause evaluation corpus](../../docs/qa/rca-eval/README.md). It runs on a
disposable [kind](https://kind.sigs.k8s.io) cluster on this host.

**Status: the lab, its faults and three pilot trials have run live (arm64).** `up` works: every
pod gets ready, Prometheus scrapes every target and every query of `queries.json` returns
data. With its default parameters every fault but `generator` showed and cleared three
times, with no load but the probes' own. Under a run's steady load only `pool` and `lock`
have been seen; the resource minimums below are estimates.
Since then the probes ask for more, and that has not run live: that a client feels `cpu`,
`gc`, `retry_storm` and `payload`, that `network_db` loses a packet, and that the clocks
agree. A `payload` of 512 KiB may be too little to feel on one host; raise it with `--set`.
Nor have the query for restarted pods, the check that a run's own load meets a fault, and
the refusal of an `unfelt` fault that a client notices.
Unit tests cover the scripts, on a fake Docker, kind and system, and
[`cmd/apexrca-sut`](../../cmd/apexrca-sut), without Kafka. The lock fault also has a test on
a real PostgreSQL. Only the live lab shows a consumer that lags and a pod that restarts.
Do not collect trials on a new lab before `rcafaults.py cycle` passes.

```
load generator (outside) -> gateway -> service -> PostgreSQL
                                          \-> Kafka -> consumer -> Kafka -> service
exporter: reads PostgreSQL, Kafka and Kubernetes; also holds the lock fault's locks
```

| Request | What it does |
| --- | --- |
| `GET /catalog` | Reads from PostgreSQL |
| `POST /orders` | Updates one of 100 stock rows |
| `POST /fulfil` | Sends a message and waits until the consumer has dealt with it, so that consumer lag is felt by a client |

## Before the first run

You need Docker, kind, kubectl and Go, at least 6 CPUs and 10 GiB of memory for
Docker, and 20 GiB of free disk. `preflight` refuses anything less.

The lab downloads nothing by itself. `preflight` lists the images that are missing,
with the `docker pull` command for each. `images.json` pins them by digest. The
OpenTelemetry Collector is release 0.167.0 of `otel/opentelemetry-collector-contrib`; a
later one must still have the `spanmetrics` connector the configuration uses.

## Use

```bash
python3 scripts/rca-lab/rcalab.py preflight
python3 scripts/rca-lab/rcalab.py up
python3 scripts/rca-lab/rcafaults.py cycle --times 3     # every fault shows and clears
python3 scripts/rca-lab/rcafaults.py apply pool          # one fault, for a trial
python3 scripts/rca-lab/rcafaults.py clear
python3 scripts/rca-lab/rcalab.py down
```

The gateway is at `http://127.0.0.1:18480` and Prometheus at
`http://127.0.0.1:18490` (`--gateway-port`, `--prometheus-port`). Both listen on the
loopback address only. Run the load generator outside the cluster, or a CPU fault
starves it too. `queries.json` has the monitor queries for a `prometheus-query`
source and the evidence kind of each; `kind` is not a field of the source, and a query's
`id` is its name.
A deleted pod is replaced by a new one, whose restart counter is 0. So
`deployment_recent_restarts` counts the pods of a Deployment that started less than three
minutes ago, and the `restart` fault shows as a rise from 0 to 1.
The container CPU rates are over 60 s, as the kubelet samples a container only every 10
to 20 s; so they rise and fall up to a minute after the CPU does. Sessions that wait for a
lock are averaged over 30 s, as each waits for a moment only and most samples find none.
CPU, throttling, memory, garbage collection and replicas are read of the system only: the
gateway, service, consumer, PostgreSQL and Kafka. Prometheus, the OpenTelemetry Collector
and the exporter run in the same namespace, but they measure, and an analysis would take
one of them for a suspect.

## What it may touch

`up` writes `ownership.json` before it creates anything: a random run ID, the Docker
engine's ID, the cluster `apexrca-lab-<run ID>`, its node's container ID and the image
tags `apexrca-lab/<name>:<run ID>`. It is in the state directory, `.state/` here or
`RCALAB_STATE_DIR`, with a kubeconfig of its own; yours is neither read nor changed.

`down` deletes that cluster and those tags. It refuses, having touched nothing, when the
record is not whole, when Docker is another engine, or when the cluster has a container
the record does not name. A tag that now names another image is left. Images you pulled
stay, and so does Docker's network `kind`, which all kind clusters share. After an `up` that
failed, run `down`: the record already names what there is.

The one thing it changes that it did not make is the CPU limit of the load generator's
container, when you name one for the [`generator`](#a-saturated-load-generator) control.

Faults are set on a port that listens on the pod's own loopback address and is in no
Service. The scripts reach it with `kubectl exec`.

## Faults

`rcafaults.py list` prints the parameters. `--set name=value` changes one.

A signature after "may bring" is a known consequence: the fault can cause it, so an analysis
that names it too, about the app in brackets, is not wrong, but it is not the cause that
was injected.

| Kind | Injection | Verified by | Expected signature |
| --- | --- | --- | --- |
| `cpu` | Busy loops in the service | The kernel's CPU counters of its cgroup: at least 90% of the limit, and throttled; and a client feels it | `resource_pressure` or `cpu_throttling` |
| `gc` | Allocation churn, low heap limit | The Go runtime's own collector CPU: at least 0.1 cores; and a client feels it. The CPU limit's counters are recorded too | `garbage_collection`; may bring `resource_pressure`, `cpu_throttling` (service) |
| `pool` | Two connections, each held 200 ms | Sessions in `pg_stat_activity`, and slower answers | `pool_exhaustion`; may bring `retries` (gateway) |
| `lock` | Transactions that hold every stock row for 2 s | Sessions PostgreSQL says the lock blocks, and slower answers | `database_wait`; may bring `pool_exhaustion` (service) |
| `restart` | The service's pod is deleted; the new one starts after 8 s and is slow for 60 s | Another pod UID, and slower answers | `cold_start`; may bring `retries` (gateway) |
| `consumer_lag` | 500 ms more for each message | `kafka-consumer-groups.sh`, and slower answers | `consumer_lag`; may bring `retries` (gateway) |
| `rate_limit` | A quota of 20 requests a second at the gateway | The share of 429 answers a client gets | `rate_limited` |
| `retry_storm` | 60% of calls fail, five attempts | Calls the service answered for each request to the gateway; and a client feels it | `retries` |
| `network_db` | `tc netem`: 50 ms and 5% loss from the service to port 5432 | The kernel's counts of delayed and of lost packets, one at least of each, and slower answers | `network_loss` |
| `downstream` | 300 ms more in the service | Slower answers | `downstream_slowdown` |
| `payload` | Catalog answers of 512 KiB | Bytes a client receives; and it feels them | `payload_growth` |
| `generator` | The load generator's container gets half of the CPU it used: a control, as the system is left alone | The kernel's counters of that container: throttled in at least 30% of its periods, while another client is answered as before | `load_generator`, and the validity `suspect` |
| `healthy` | Nothing: a control | No setting and no `netem` in force, every request answered, as fast as before | none |

No probe uses the analysis engine, its evidence or Prometheus. Each measures before the
fault, with it, and after it was cleared. A probe sends a short burst of requests of its
own (at most 100), so it adds a little load. `apply` refuses when the system is not well
beforehand. A fault that does not show within a minute is taken out, and the command fails.

- **A client feels it** when the median is 20 ms over the one before it, or more requests
  fail. Without that the run has no symptom, and to name no cause would be right.
- **The clocks agree.** A fault's times are this host's, and the metrics' are the node's.
  On Docker Desktop those are two clocks, which part when the host sleeps. `apply` and
  `clear` compare them, and a fault with more than a second between them is no label.
- **It lasts** for as long as its cause does. Before `clear` takes a fault out, it reads the
  settings or the `netem` discipline back. If they are not what was put in, or a container
  restarted meanwhile, the fault is no longer `verified`. How slow clients are by then does
  not count: a fault may have grown until no request is answered in time, or have been put
  into a service that was still cold.
- **It is gone** when its effect no longer shows and clients get only 200, or what the
  other faults still in force answer (429 of `rate_limit`, 503 of `retry_storm`). Clear
  several in the reverse of the order they went in, as `clear` without a kind does.
- **A restart is over** when the median is also less than 20 ms over the one before it. The
  cold service's delay falls evenly over its warm-up, so it is still there well after it is
  too small to show the fault.
- **A control** has no second look. It fails at the first one, before it, at its start or
  at its end, that finds a failed request, a median of 150 ms or more or 100 ms over the
  one before it, a setting in force, or a container that restarted.

### How much load a fault needs

A probe's burst is more than most runs send. It can go over a quota or fill a queue that
the run never does, and a run that never meets its fault has no symptom to explain. So in
a trial, once the bursts are over, `collect.py` looks for 20 seconds at three faults while
only the run sends anything. If the run does not meet its fault, the attempt is
discarded as `fault_unverified`, and the journal keeps what was seen under `in_run`.

| Fault | The run meets it when | Load it takes with the default parameters | With more load |
| --- | --- | --- | --- |
| `rate_limit` | The gateway refuses at least 10% of all requests | More than 22 requests a second in all; or set `quota_rps` under what the run sends | Only the refused share grows |
| `pool` | Requests wait for a database connection for at least 0.1 seconds in each second | 5 to 10 `GET /catalog` and `POST /orders` a second, and nearer 10 the more evenly they are spaced | Over 10 a second, which is all that two connections held for 200 ms serve, the queue grows without end. Answers take longer than the gateway's 30 seconds, and it calls again: 502 answers and `retries` |
| `consumer_lag` | At least 3 messages are behind | More than 2 `POST /fulfil` a second, which is all that a consumer at 500 ms a message deals with | The queue grows until a request is given up after 10 seconds, with a 504, and made again |

These loads are arithmetic, not measurements, and are for a run that sends at a steady
rate. One with a fixed number of users sends less as answers get slower, so it needs
enough users instead: at least 3 that call `POST /fulfil` at once for `consumer_lag`.
The other faults act on every request, so any steady load meets them.
`rcafaults.py apply` and `cycle` do not look at this: they need no run.

### A saturated load generator

`generator` shows whether the analysis takes the generator's trouble for the system's.
The generator is not the lab's, so you name its container, and the lab changes nothing
of it but its CPU limit:

```bash
export RCALAB_GENERATOR=apexload-generator       # the container's name or ID
python3 scripts/rca-lab/rcafaults.py apply generator --set cpu_percent_of_used=50
python3 scripts/rca-lab/rcafaults.py clear
```

- The generator must run in a container of its own on the lab's Docker engine, with `cat`
  in it, and be the run's only generator. It must not have a CPU limit when the fault is
  applied. One made with `--cpus` is refused, as the lab could not put that back.
- It must be under steady load: the limit is a share of what it used just before, and
  `apply` refuses when that is too little to limit. So `cycle generator` needs a run under
  way too, and `cycle` without kinds leaves it out unless `RCALAB_GENERATOR` is set.
- Inside a container `127.0.0.1` is the container. On Docker Desktop it reaches the lab's
  gateway at `http://host.docker.internal:18480`, which leads to this host's loopback
  address. On Docker Engine for Linux start it with `--network host` and keep
  `http://127.0.0.1:18480`. The run request has to name the one that applies.
- It goes with no other fault, as it says that the system is well.
- `clear` lifts the limit, and `down` does if it is still there. The journal has the
  container's ID, so neither needs `RCALAB_GENERATOR`. If the container was removed
  meanwhile, only `down` closes the fault.
- If the container restarted or its limit changed before `clear`, the fault was not there
  all the time and is no label.

In a plan, say what is right of both: the signature `load_generator`, and the validity
`suspect` ([`plan.example.json`](plan.example.json)).

## The fault journal

`journal-<run ID>.json` (`apexload.rca_fault_journal.v1`) outlives the lab. Each entry of
`faults` has:

| Field | Meaning |
| --- | --- |
| `id`, `kind`, `target`, `parameters` | Which fault, where, how strong |
| `expected_signatures` | What the table above says; any of them is right |
| `expected_consequences` | What the fault may bring about besides: each a `signature` and the `target_entity` it is about. Each becomes a label with the role `consequence`, unless the plan says something of that signature. The same signature about anything else is wrong |
| `unfelt` | Whether it was to be there without a client noticing. It is then `verified` only while none does |
| `clock_skew_ms` | How far the node's clock was ahead of this host's, when the fault was put in and when it had been cleared |
| `applied_at` | Just before the fault was put in, by this host's clock (UTC) |
| `cleared_at` | When it had been taken out; for a restart, when `clear` first saw the service warm again. `collect.py` watches for that from the start, unless other faults are in force: then it is when they were out, which is later. `null` while in force |
| `verified` | Whether the probe saw the fault, and what was put in was still there, undisturbed, before it was taken out. A trial with `false` is not to be labelled |
| `clear_verified`, `clear_verified_at` | Whether and when the probe saw it gone |
| `evidence` | What the probe measured `before`, `during` and `after`, what was still in force just before it was taken out (`until`), what the run's own load met (`in_run`, in a trial), and the `containers` each app ran in |
| `error` | Why it failed, when it did |

## Collecting trials

`collect.py` runs the trials of a plan, one after another, and records each in the
corpus. A pilot of three (`pool`, `lock`, `healthy`) was recorded with it, one of them after
a stop.

**The pilot is void for evaluation.** It tried out the lab, in a scratch corpus. The lab
was then changed by what its trials showed: the lock query, which pods the queries read
and where the collector agent runs. Two of the three, `pool-001` and `lock-001`, are
`held_out` by their seeds, and reading them is in no ledger. Neither its trials nor its
seed, `pilot-1`, may enter `docs/qa/rca-eval`. A real plan needs a new seed, and once its
held-out trials exist, the lab and its queries must not be tuned by them.

Before the first trial you need:

- this lab, up, with `rcafaults.py cycle` passing;
- a controller of this commit, outside the cluster and on this host, whose clock times the
  faults, with **a data directory of its own that is backed up**. Every replay
  needs the runs' archives, and the corpus holds only their digests. Keep retention
  from deleting them. The project needs *Compute root-cause analyses* on. Leave
  *Analyze every archived run* off, or the controller may choose earlier trials as
  baselines;
- `apexctl` of this commit, and `APEXLOAD_API_KEY` or `APEXLOAD_BEARER_TOKEN` if the
  controller asks for one;
- a [collector agent](#the-collector-agent) in the lab, and through it the
  `prometheus-query` source;
- a run request: the JSON body of `POST /api/v1/tests`, for steady load on the lab's
  gateway with the sources of `queries.json`. Its duration must cover every phase and
  the probes: 20 minutes for the phases below. It must not stop early or fail
  because the system is slow, or the fault itself would decide which trials are kept.

```bash
python3 scripts/rca-lab/collect.py --plan plan.json --dry-run    # check it, and list what is left
python3 scripts/rca-lab/collect.py --plan plan.json --limit 3    # a first few
python3 scripts/rca-lab/collect.py --plan plan.json              # the rest
```

### The collector agent

A controller connects to no loopback address, so it cannot ask the lab's Prometheus on
this host's port 18490. The product's own collector agent asks it from inside the cluster:

1. Start the controller with `APEXLOAD_MONITOR_SIGNING_SEED` (32 random bytes, base64;
   keep it) and the project's ID in `APEXLOAD_RUN_MONITOR_PROJECTS`.
2. Register a collector for the project with the pack `prometheus-query`
   (`POST /api/v1/monitoring/collectors`). The answer has its ID and, only this once, its token.
3. Run it in the lab. `--monitor-public-key` is the public half of the seed, base64:

   ```bash
   APEXLOAD_COLLECTOR_TOKEN=... python3 scripts/rca-lab/rcalab.py agent --controller-port 8080 \
     --collector-id ID --monitor-public-key KEY
   ```

4. Create a Prometheus connection with `collection_mode` `collector`, that collector, the
   endpoint `http://prometheus.rca-lab.svc.cluster.local:9090`, `allow_private_http` and the
   approved range `10.96.0.0/16`. Test it, then enable it.
5. Create the source on that connection, with the queries of `queries.json`.

The agent reaches the controller as `host.docker.internal`, which Docker Desktop leads to
this host's loopback address; on another Docker engine it may not. Its token goes that
way unencrypted, but does not leave the host. The agent approves the lab's Prometheus and
nothing else. `agent` again builds it from the source as it is now and replaces it: run it
after you check out another commit, and for another token. `down` removes it and its image.
It has a namespace of its own, apart from the system that is measured.

After a run the agent reads the whole run again, twice, within five minutes. In the pilot
the second pass did not fit, at the 60 requests a minute that are the most a connection may
make and the source's default settling time of 120 s. The runs' monitoring is therefore
`incomplete`, though no point was missing. A shorter `settle_seconds` leaves more time for
it (Prometheus scrapes every 5 s here); that has not been tried.

[`plan.example.json`](plan.example.json) (`apexload.rca_trial_plan.v1`) has the corpus's
minimum of classes, controls and special cases, and every fault of the lab: 360 runs, about
120 hours at 20 minutes each. `apexctl rca trial plan` lists under `gaps` what a corpus of a plan's trials would
still lack, and `collect.py` prints it; for the example that is nothing. It takes for
granted that:

- the script's transactions are called `catalog`, `orders` and `fulfil`, one for each
  request. Your script has to call them that, or the plan what your script does;
- the load goes to `127.0.0.1:18480`, from the controller's own generator (`local`). Another
  one has its name in `generator:<name>`;
- it is about 11 requests a second: 7 to `catalog`, 1 to `orders` and 3 to `fulfil`; see [how much load a fault needs](#how-much-load-a-fault-needs). The `rate-limit` entry
  sets a quota of 4 for that;
- `run-request-generator.json` is the run request of the `generator` entry. That fault needs
  a load generator in a container of its own, so this run goes to a generator registered as
  `rca-lab-generator`, and to the gateway's address as that container reaches it.
  `collect.py` refuses to start while such trials are left and `RCALAB_GENERATOR` names no
  container that runs;
- `run-request-unmonitored.json` is the run request without `monitor_bindings`. Its trials
  are the corpus's `missing_evidence` case: nothing shows what is wrong inside the system,
  so all that can be found is that it answers more slowly.

A plan has:

| Field | Meaning |
| --- | --- |
| `seed` | Makes each trial's seed, `<seed>/<trial ID>`, and with it the trial's split and place |
| `phases_seconds` | `warm_up`, `steady`, `fault` and `recovery`; the fault is timed from when it is put in. A minute lies between the probe before it and the fault, within `steady`: a probe's requests differ by the kind of fault, and must not pass for its beginning |
| `attempts` | How often one trial may be tried; 3 by default |
| `discard_reasons` | Why an attempt may be thrown away: `fault_unverified`, `fault_not_cleared`, `run_failed`, `interrupted` |
| `run_request` | The run request, relative to the plan. An entry may have its own |
| `providers`, `baseline_run_id` | As in the manifest, for every trial. An entry may have its own |
| `entries` | Trials that are alike: `name` (the trials are `<name>-001` and so on), `class`, `case`, `trials`, `faults`, `targets`, `expect` |

A fault is a `kind` of the table above and optionally what to `set`; a control needs
none. `target_entity` of a fault is what the signatures the journal suggests have to be about.
Give it, or a right signature in the wrong place counts as right and the corpus is not
ready. A pod's name is not known beforehand, so name its workload
(`workload:<namespace>/<name>`), which stands for all of its pods. `unfelt` is of a fault
that is to be there without any client noticing it, beside the one that is the cause, as
the small `payload` of the example's `misleading_correlation` trials. If a client does
notice it, that attempt has two causes and is discarded. Any other fault is only a label when
a client feels it. `targets` need a
`symptom`, or a missed change cannot be told. `expect` says what is right: `signatures` (each with its `role`, and optionally
`target_entity` and the `fault` it belongs to), `match`, `outcome`, `validity`; then the
faults have no `target_entity`. Without it, any signature the journal expects of the fault is right. Several faults at once
need it. `apexctl rca trial plan --plan FILE` checks all of this and prints the trials
in their order, in which every class is spread evenly over the whole collection.

A control goes through the same steps, probes included. Only one run may be under way
on the controller, and nothing else may change the lab meanwhile.

**Going on after a stop.** Run the same command again. Trials in the manifest are done.
A run that was over and not yet recorded is recorded, but only by the same plan file,
unedited, and into the same corpus: its labels were fixed before it ran. An attempt that was cut off is
discarded as `interrupted`, its fault taken out and its run aborted, and tried again
with the same seed.

**Discards.** Each is a line of the corpus's `discards.jsonl`, written before the next
attempt: trial, seed, class, attempt, reason, detail, run, lab, plan and times. The
detail leaves out this host's directories, as the file is committed. An
attempt that fails for a reason the plan does not list stops the collection, and
nothing is discarded. No reason has to do with what an analysis said. Look at the
discards of each class: a fault that often makes its runs fail leaves a class of mild
cases.

## Tracing overhead

`trace_overhead.py` measures what sending trace context costs the load generator, on this
lab or any other target. It puts in no fault. See
[Performance benchmarks](../../docs/PERFORMANCE_BENCHMARKS.md#tracing-overhead).

## Tests

```bash
python3 -m unittest discover -s scripts/rca-lab -p 'test_*.py'
go test ./cmd/apexrca-sut
APEXLOAD_TEST_POSTGRES_URL=... go test -tags postgres_integration ./cmd/apexrca-sut   # a test database
```
