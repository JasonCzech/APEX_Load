# Local certification tests: workstream 3

Date: 2026-12-11 to 2026-12-12. Plan: *Local test plan for the certification matrix* (9 December 2026), workstream 3 (T02, T13, T14, T17, T21, T34, T38).
Environment: Docker Desktop on one arm64 Mac, 8 CPUs and 7.75 GiB for Docker.
Harness: the fault harness's disposable kind cluster (`scripts/fault_harness/`, three nodes: one control plane, two workers labelled as zones `zone-a` and `zone-b`), kind v0.33.0 with `kindest/node:v1.36.1`, KEDA 2.21.0 from the official chart, the E4 profile (two HA controllers on PostgreSQL, Redis, a SeaweedFS object store, an autoscaled generator StatefulSet). Driven by `scripts/cert-local/` (`kindlab.py` plus one driver per test).
Builds:

- **Before the fixes:** origin/main `335f88710` (T02, T21, T14, T38 before-fix variants).
- **Object-store readiness fix only:** `335f88710` plus the readiness change (T02 after the fix, T13, T14, T17, T21, T34, T38 first rounds).
- **All fixes (final image):** origin/main `de1609661` plus every fix below, after three review rounds: R01, and the re-runs of T14, T17, T21, T34 (autoscaled) and T38.

Each `meta.json` records the checkout commit and the images actually run, pinned by digest. The lab's private config (kubeconfig, secrets, digests of private inputs) is not in the repository.

Every repetition starts from a newly deployed stack with new volumes. The target's per-generator request counter is the ground truth for load. A repetition is INVALID, and re-run, when the Docker API's 95th-percentile latency exceeds 1 s or the 1 s observer runs more than 1 s late. An ERROR is a lab step that failed before the test's checks (a deploy, a seed). Evidence: `docs/qa/cert-local/evidence/<test>/<variant>/rep-<n>/` (`meta.json` and `verdicts.json` tracked; `raw/` local only).

**A local pass certifies nothing.** The matrix requires every test to pass on Azure; each section says what is left for it.

## 1. Results

| Test | First round | After the fixes | Valid repetitions |
|---|---|---|---|
| T02 Readiness reports each dependency | FAIL 3/3: object store not reported (LC-6) | **PASS 3/3** | 6 of 6 |
| T13 Leader's node lost | **PASS 3/3** (SIGKILL of the node) | not affected | 3 of 3 (two invalid re-runs) |
| T14 Active Service follows the leader | PASS 3/3, but crash windows up to 96 s (LC-8) and a readiness flap (LC-9) | **PASS 3/3**: crash window 29–32 s, graceful 1 s, no stale slice | 3 of 3 |
| T17 Autoscaler holds the fleet through failover | **PASS 3/3** | **PASS 3/3**, early-start variant (LC-12) | 6 of 6 |
| T21 Object store lost at finalize | PASS 3/3, 243 retries in a 5-min outage (LC-10) | **PASS 3/3**, 22–23 retries | 6 of 6 |
| T34 Permanent node loss | PASS 3 of 4 valid; one unexplained FAIL (LC-14) | **PASS 3/3**, autoscaled variant (fleet handed back to KEDA) | 4 of 5 first round; 3 of 3 autoscaled |
| T38 Zone outage | FAIL 2/2 valid on two product gaps (LC-15, LC-16) | FAIL 1/1 on the same two gaps only; after the LC-15/LC-16 fixes (`910f6ea94`), **PASS 3/3** with DNS discovery | 3 of 3; 3 of 3 after LC-15/LC-16 |
| R01 Start while KEDA is paused (regression check for LC-11) | every start HTTP 500 | **PASS 3/3** | 3 of 3 |

## 2. Defects

| ID | Severity | Defect | Status |
|---|---|---|---|
| LC-6 | S3 | Readiness did not report the archive object store: an outage left `archive_writer` ready, so nothing showed that finalization would fail. | Fixed: readiness lists one key under the configured prefix with a reused bucket client; a failure is `degraded`, a missing bucket `bucket_not_accessible` |
| LC-7 | By design | A graceful stop of the leader's node (`docker stop`, SIGTERM) ends fail-policy runs ABORTED, not FAILED, depending on timing. The docs define this: `test_aborted` with `aborted_by: controller_shutdown`. | Not changed; T13 uses SIGKILL, the card's crash |
| LC-8 | S2 | After a crashed leader restarted in place, keep-alive clients of the active Service stayed on that pod and kept receiving 503 for up to 96 s: a not-leader refusal kept the connection open. | Fixed: not-leader refusals (API and `execution-readiness`) send `Connection: close`; a fenced refusal on the leader keeps its connection |
| LC-9 | S3 | The leader's `execution-readiness` flapped to 503 about once in 700 requests: every endpoint re-confirmation reset "published" before publishing again. | Fixed: a same-term re-confirmation keeps the published state |
| LC-10 | S4 | Archive finalization retried about once a second during an object-store outage (243 attempts in 5 min). | Fixed: `archive_finalize` retries back off to 30 s |
| LC-11 | S2 | Any KEDA pause (`autoscaling.keda.sh/paused`, with or without `paused-replicas`) made every distributed start fail with HTTP 500: the autoscaler read treated the pause as an error, so no archive replica hold could be proved. | Fixed: a paused ScaledObject is reported as paused (with its paused replica count); recovery scaling ignores paused limits; a hold above the paused count is refused clearly |
| LC-12 | S2 | A start right after a scale-up failed with HTTP 500 until the pod inventory refreshed (up to the 30 s cache): the archive hold could not see the new pod. | Fixed: on a KEDA fleet a placement-pending refusal refreshes the inventory (one shared probe) and retries for up to 20 s per start, bounded by the run, shutdown and leadership |
| LC-13 | S4 | A held run's reason repeated the "pending FAILED cleanup proof:" marker after each failover, and a reason that was only the marker left "proof:; controller…". | Fixed for repeated markers and for the adoption hold (`adoptedRunStopUncertaintyMessage`, unit-tested after the lab runs; text only). The acquisition-reconcile hold still writes "proof:;" (`persistence.go`); fixed with LC-16 |
| LC-14 | Unreproduced | In one T34 repetition the new run on the replacement generator FAILED. The host stalled at the time (3–4 s database commits, Kubernetes API timeouts); the reason was not captured. It did not recur in three later repetitions with the reason recorded. | Open; recorded as environmental |
| LC-15 | S2 | After a zone outage, held runs never resolve automatically: the returning generators come back at new pod IPs, and interrupted-run resolution only dials the addresses recorded in the archive collection intent (fail policy) or the adoption checkpoint (continue policy). Every run stays STOPPING until an administrator attests. | Fixed (`claude/cert-local-lc15-lc16`); T38 PASS 3/3, see [LC-15/LC-16](local-cert-lc15-lc16-2026-12-12.md) |
| LC-16 | S3 | The held and final reasons of a fail-policy run do not name the unconfirmed generator or its zone; the continue-policy run names the generator but not the zone. | Fixed (`claude/cert-local-lc15-lc16`); T38 PASS 3/3, see [LC-15/LC-16](local-cert-lc15-lc16-2026-12-12.md) |
| LC-17 | Observation | `dns://` generator discovery gives every discovered generator the same region, so one StatefulSet spread across zones cannot be zone-labelled. The lab uses static labelled targets for T38. | Recorded |
| LC-18 | Not a defect | The suspected scale-in of a generator carrying a run (first round, `kind-e4-scale-in-observed`) was LC-12: the new run never started. With the fleet handed back to KEDA (minimum 2, maximum 4) during the new run, the archive replica hold kept the replacement in all three autoscaled repetitions. | Closed |

### Review

Three read-only review rounds of the fixes: round 1 found 2 Medium and 5 Low, round 2 one Medium (a panic in the on-demand inventory refresh would have crashed the controller) and four Low, round 3 five Low. All were fixed; the stop rule ended the reviews after the Low-only round. Unit tests: `pkg/api/ws3_cert_findings_test.go`, `pkg/api/readiness_object_store_test.go`, `pkg/kubeops/autoscaling_limits_test.go`.

## 3. Tests

### T02 · Readiness reports each dependency

Each dependency is stopped in turn (PostgreSQL, Redis, object store, generators) while `readyz` and liveness are sampled on both controllers.

| | Before (`335f88710`) | After |
|---|---|---|
| PostgreSQL out | `metadata_store` not_ready, 503 | same |
| Redis out | `cache_backend` degraded, 200 | same |
| Object store out | **nothing reported** | `archive_writer` degraded, 200 |
| Generators out | `generator_rpc` not_ready, 503 | same |
| Recovery | ready again within 7 s, no restart | same |
| Liveness | no failures | 142 samples, no failures |

Evidence: `T02/kind-e4-before-fix-335f88710/`, `T02/kind-e4/`.

**Left for Azure:** managed PostgreSQL and Redis failover, Blob Storage with private endpoints and RBAC.

### T13 · Leader's node lost

Two runs (fail policy and continue policy) on generators off the leader's node; the leader's node is killed (`docker kill`, the card's crash) and returned later.

All three valid repetitions: one leader at a time (generation 1 → 2, at most one address on the active EndpointSlice); takeover 30–31 s after the node stopped; the fail-policy run FAILED with its load stopped about 25 s after; the continue-policy run COMPLETE; no state change or load after the node returned. Two further attempts at repetition 3 were INVALID (host stalls from a Go build). A `docker stop` variant (`kind-e4-docker-stop-graceful`) shows LC-7. Evidence: `T13/kind-e4/`, `T13/kind-e4-docker-stop-graceful/`.

**Left for Azure:** a real VM loss, node auto-repair, zonal disks.

### T14 · Active Service follows the leader

A keep-alive client sends execution requests through the active Service while the leader crashes (SIGKILL) and, separately, stops gracefully; the EndpointSlice is sampled.

| | Before (`335f88710`) | After |
|---|---|---|
| Crash: window of client errors | 90, 96 and 31 s (clients pinned to the restarted pod, LC-8) | 29, 32 and 29 s: the 30 s lease TTL, then the new leader |
| Graceful stop: window of client errors | 34, 10 and 1 s (503s while pinned) | 1 s in each |
| Slice never names a stale owner | FAIL in 2 of 3 sampler runs (LC-9) | about 170 samples each, none stale |

A forced-pod-delete variant passed 2 of 3, failing once on the flap. Evidence: `T14/kind-e4-sigkill-before-fix-335f88710/`, `T14/kind-e4-forced-delete/`, `T14/kind-e4-sampler-v1/`, `T14/kind-e4-sigkill/` (after the fixes).

**Left for Azure:** the real Service and ingress, Azure Load Balancer health probes, connection draining.

### T17 · Autoscaler holds the fleet through failover

A run that needs four generators is queued on a fleet at its floor of two; KEDA scales to four; the leader is killed during the run.

All three repetitions of the first round passed: four ready generators about 28 s after queueing; the fleet never dropped below four while the run was active, across the leader kill; no generator carrying the run was terminated; back at two replicas about 100 s after the run ended. That round started the run only after the new pods' placement was visible, which hid LC-12. The `--start-early` variant starts as soon as four targets are listed; after the fixes all three repetitions passed every check the same way, the start no longer refused. Evidence: `T17/kind-e4/`, `T17/kind-e4-archive-cap/`, `T17/kind-e4-start-early/`.

**Left for Azure:** KEDA with the production Prometheus, cluster autoscaler node provisioning.

### T21 · Object store lost at finalize

The object store is stopped just before the run ends and kept down for 5 minutes.

All three repetitions before the fix: the run reached COMPLETE without the store, was never left STOPPING, finalization retried (243 attempts, LC-10) and published exactly one catalog record with a manifest within 12 s of the store returning; `archive/verify` then answered `verified` with no pending job or open intent. After the fixes the same in all three repetitions, with 22–23 attempts in the outage instead of 243, and the record published within 12 s. Evidence: `T21/kind-e4-before-fix-335f88710/`, `T21/kind-e4/`.

**Left for Azure:** Blob Storage throttling and private-endpoint loss.

### T34 · Permanent node loss

A run on a generator whose node is deleted for good; a replacement pod is scheduled on the other worker.

Four valid repetitions: the run FAILED within a second, naming the lost generator; the replacement joined fresh (no inherited safety exits); the old run was never revived. A new run on the replacement completed in 3 of 4 (LC-14). The first attempt was INVALID. A scale-in case observed during the first round is kept as `kind-e4-scale-in-observed` (LC-12, LC-18).

Autoscaled variant on the final image (`--autoscaled`: the ScaledObject is set back to minimum 2, maximum 4 right after the node loss, so KEDA may scale in while the replacement carries the new run): all three repetitions passed every check; the replacement was listed in the inventory about 4 s after it was Ready, and its new run completed with 8,770 requests. A first attempt (`kind-e4-autoscaled-inventory-race`) failed one repetition because the driver queried the inventory the moment the pod was Ready, before discovery listed it, and started the new run against an address not yet known (HTTP 409); the driver now waits up to 90 s and records the delay. Evidence: `T34/kind-e4/`, `T34/kind-e4-autoscaled/`, `T34/kind-e4-autoscaled-inventory-race/`.

**Left for Azure:** VM deletion, node pool repair, PVC re-attachment across zones.

### T38 · Zone outage

Two runs placed across both zones; the zone-a worker is stopped for about 5 minutes, then returned.

Valid repetitions before the fixes: both runs placed across both zones; one leader, takeover about 36 s after the zone was lost; both runs fail closed and held while the zone is down; the returned generators are ready again, at new addresses. Then both checks for LC-15 and LC-16 fail: neither run resolves on its own in 5 minutes, and the fail-policy run's reason names neither the lost generator nor the zone. An administrator's attestation ends both runs FAILED, as designed for a generator lost while no controller leads. On the final image (one repetition, as a regression check): the same; every check passed except the two for LC-15 and LC-16, takeover took 28 s, and attestation ended both runs FAILED. Evidence: `T38/kind-e4-before-fix-335f88710/`, `T38/kind-e4-held-unattested/`, `T38/kind-e4-attest-path-bug/` (a driver path bug, fixed), `T38/kind-e4-check-v1/` (first version of the checks), `T38/kind-e4/` (final image).

After the LC-15/LC-16 fixes (`910f6ea94`, DNS discovery, variant `kind-e4-dns`, 13 December, a second arm64 Mac): all three repetitions passed every check. Takeover 30–35 s; both runs held while the zone was down, their reasons naming the lost generator and `zone-a`; both resolved FAILED on their own 57–62 s after the zone returned, with no attestation; Docker API p95 at most 0.04 s. Evidence: `T38/kind-e4-dns/`, and `T38/kind-e4-dns-before-node-list-fix/` (one repetition before the `ListNodes` fix).

**Left for Azure:** a real zone outage with zonal node pools and storage.

## 4. Decisions

Both decided on 12/12, to be fixed in a separate PR and verified by re-running T38:

- **LC-15:** a returning generator proves the old run stopped when it is the same pod (same pod UID) and reports the same generator ID and state, and accepts the new term's epoch claim. Each generator's identity is recorded durably at dispatch. A new pod UID (forced deletion or recreation), runs recorded before the change and non-Kubernetes fleets keep needing proof at the recorded address or an administrator's attestation.
- **LC-16:** the held and final reasons name each unconfirmed generator and its zone. The controller reads the zone from the generator pod's node (`topology.kubernetes.io/zone`), which needs read access to nodes in its RBAC.

## 5. Not shown locally

One kernel and one clock, no real network between nodes, local volumes, no managed services, arm64. Zones are labels on two kind workers. KEDA reads a local Prometheus.
