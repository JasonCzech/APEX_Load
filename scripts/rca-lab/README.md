# Root-cause reference-system lab

A real system with known faults, for the
[root-cause evaluation corpus](../../docs/qa/rca-eval/README.md). It runs on a
disposable [kind](https://kind.sigs.k8s.io) cluster on this host.

**Status: not yet run live.** Unit tests cover the scripts, on a fake Docker,
kind and system, and [`cmd/apexrca-sut`](../../cmd/apexrca-sut), without
PostgreSQL or Kafka. The first run has to confirm the manifests, the faults'
defaults and the resource minimums below, which are estimates. Do not collect
trials before `rcafaults.py cycle` passes.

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
with the `docker pull` command for each. The OpenTelemetry Collector has no pin yet:
choose a release of `otel/opentelemetry-collector-contrib` (the configuration uses its
`spanmetrics` connector) and put its digest in `images.json`.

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
source and the evidence kind of each; `kind` is not a field of the source.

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

Faults are set on a port that listens on the pod's own loopback address and is in no
Service. The scripts reach it with `kubectl exec`.

## Faults

`rcafaults.py list` prints the parameters. `--set name=value` changes one.

| Kind | Injection | Verified by | Expected signature |
| --- | --- | --- | --- |
| `cpu` | Busy loops in the service | The kernel's CPU counters of its cgroup: at least 90% of the limit, and throttled | `resource_pressure` or `cpu_throttling` |
| `gc` | Allocation churn, low heap limit | The Go runtime's own collector CPU: at least 0.1 cores | `garbage_collection` |
| `pool` | Two connections, each held 200 ms | Sessions in `pg_stat_activity`, and slower answers | `pool_exhaustion` |
| `lock` | Transactions that hold every stock row for 2 s | Sessions PostgreSQL says the lock blocks, and slower answers | `database_wait` |
| `restart` | The service's pod is deleted; the new one starts after 8 s and is slow for 60 s | Another pod UID, and slower answers | `cold_start` |
| `consumer_lag` | 500 ms more for each message | `kafka-consumer-groups.sh`, and slower answers | `consumer_lag` |
| `rate_limit` | A quota of 20 requests a second at the gateway | The share of 429 answers a client gets | `rate_limited` |
| `retry_storm` | 60% of calls fail, five attempts | Calls the service answered for each request to the gateway | `retries` |
| `network_db` | `tc netem`: 50 ms and 5% loss from the service to port 5432 | The kernel's count of delayed packets, and slower answers | `network_loss` |
| `downstream` | 300 ms more in the service | Slower answers | `downstream_slowdown` |
| `payload` | Catalog answers of 512 KiB | Bytes a client receives | `payload_growth` |
| `healthy` | Nothing: a control | No setting and no `netem` in force, every request answered | none |

No probe uses the analysis engine, its evidence or Prometheus. Each measures before the
fault, with it, and after it was cleared. A probe sends a short burst of requests of its
own (at most 100), so it adds a little load. `apply` refuses when the system is not well
beforehand. A fault that does not show within a minute is taken out, and the command fails.

A generator-saturated control is not here: the generator belongs to whoever runs the
trial, and this lab touches only what it made. Limit the generator's CPU for such a trial
and check it with the generator's own measurements.

## The fault journal

`journal-<run ID>.json` (`apexload.rca_fault_journal.v1`) outlives the lab. Each entry of
`faults` has:

| Field | Meaning |
| --- | --- |
| `id`, `kind`, `target`, `parameters` | Which fault, where, how strong |
| `expected_signatures` | What the table above says; any of them is right |
| `applied_at` | Just before the fault was put in, by this host's clock (UTC) |
| `cleared_at` | When it had been taken out; for a restart, when the service was warm again. `null` while in force |
| `verified` | Whether the probe saw the fault. A trial with `false` is not to be labelled |
| `clear_verified`, `clear_verified_at` | Whether and when the probe saw it gone |
| `evidence` | What the probe measured `before`, `during` and `after` |
| `error` | Why it failed, when it did |

## Tests

```bash
python3 -m unittest discover -s scripts/rca-lab -p 'test_*.py'
go test ./cmd/apexrca-sut
```
