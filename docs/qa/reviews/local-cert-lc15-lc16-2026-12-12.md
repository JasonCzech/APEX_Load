# Local certification: LC-15 and LC-16 fixes

Date: 2026-12-12 to 2026-12-13. Follows [workstream 3](local-cert-workstream-3-2026-12-11.md), §4 (both decided 12/12: fix in a separate PR, verify by re-running T38). Branch `claude/cert-local-lc15-lc16`, on origin/main `4b3601929`.

**Status:** code complete, unit-tested and reviewed (two rounds). T38 re-run on a second arm64 Mac on 13 December: **PASS 3/3** with DNS discovery (§3).

## 1. What changed

**LC-15 (held runs resolve when generators return at new addresses).**

- Generators report an execution identity on every epoch claim: generator ID, process incarnation, pod UID (`APEXLOAD_POD_UID`, from the downward API) and the generation restored from their state (`ExecutionEpochAck` fields 8–11).
- The controller records each target's identity durably at dispatch (migration 117, `run_archive_collection_intents.source_processes_json`, fenced write `RecordRunArchiveSourceProcesses`). An evacuation records only identities its own claim noted in this term within the last 2 minutes, and never replaces the record made at dispatch.
- A run held for stop proof is proven at a new address only when exactly one Ready, non-terminating inventory pod has the recorded pod UID, name and namespace at another address; this term's plain epoch claim there is accepted; the generator reports the same generator ID and pod UID; and its incarnation is the same, or its restored generation is at least the recorded one. The adoption path (continue policy) checks the identity first and then replays the adoption; it runs on the step context, since the claim pass may have spent the outer deadline.
- Unchanged: a new pod UID (forced deletion, recreation), runs recorded before this change and non-Kubernetes fleets still need proof at the recorded address or an administrator's attestation.
- Generator manifests set `APEXLOAD_POD_UID`: Helm, `deployments/k8s/{local,onprem,aks}` StatefulSets, both scale-out slot manifests and the fault harness's `render_stack.py`.

**LC-16 (reasons name the lost generator and its zone).**

- Held: `awaiting stop proof from generators: <generator> (zone <zone>, <address>)`. Attested final: `unconfirmed generators: …`. Automatic proof at a new address: `(confirmed at a new address: <generator> (zone <zone>, <old> -> <new>))`. The held clause is dropped once a later term decides the outcome.
- The zone comes from the generator pod's node label `topology.kubernetes.io/zone`, through the optional node-read ClusterRole (`deployments/k8s/{aks,eks}/node-read.optional.yaml`). A cached, single-flight node list; a start or evacuation waits at most 1 s for it.
- The acquisition-reconcile hold no longer writes `proof:;` (the rest of LC-13).

## 2. Review and tests

- **Round 1:** findings fixed, then re-reviewed.
- **Round 2:** no High or Medium; seven Lows. Six fixed. Skipped on purpose: requiring the new-address proof's recorded generation to be older than the current term. The recorded-address proof makes the same assumption, and no path holds a run in its own dispatch term. Per the review stop rule, no third round.
- **Found after review, fixed:**
  - The controller's Kubernetes adapter lacked `ListNodes`, so in a real deployment every zone read "unknown". This was caught by T38 rep 1.
  - The adoption new-address proof always timed out on an exhausted context; it now uses the step context.
- **Candidate follow-up (pre-existing, unchanged):** the proof at the recorded address checks no identity. With DNS or StatefulSet targets, a recreated pod with the same name can prove the run while the old pod in a partitioned zone still runs until its lease expires.
- **Passing:** `go vet ./pkg/api ./pkg/storage ./pkg/distributed/...`; the affected `pkg/api` tests (HA audit, adoption, readdressed, attested, unconfirmed, node zones, noted identities); `pkg/storage` with the PostgreSQL integration tag; `cmd/controller`; `deployments`; `scripts/fault_harness/test_render_stack.py`.
- **Known flake:** `generatorrpc` `TestJavaHostAssignmentCancelledPreparationRollsBack` failed once under load, then passed 3/3 alone. It doesn't touch this change.

## 3. Lab results so far

T38 with `--discovery dns` (variant `kind-e4-dns`), rep 1, on images built before the `ListNodes` fix. Evidence: `docs/qa/cert-local/evidence/T38/kind-e4-dns-before-node-list-fix/rep-1/`.

| Check | Result |
|---|---|
| runs_span_both_zones | PASS |
| one_leader_generation_rises | PASS (2 → 3, takeover 27.9 s) |
| runs_fail_closed_while_zone_down | PASS |
| runs_resolve_automatically_after_zone_returns | **PASS** (52 s; both FAILED; recorded addresses gone). LC-15 shown in the lab |
| runs_end_failed_after_zone_returns | PASS |
| report_names_lost_generators_and_zone | FAIL: generator named, zone "unknown" (the missing `ListNodes`, since fixed) |

Reps 2 and 3 never ran validly: the Docker VM disk filled and the stack's dependencies crash-looped. Their partial folders were deleted.

**Re-run after the `ListNodes` fix** (`910f6ea94`, variant `kind-e4-dns`, three repetitions on a second arm64 Mac, Docker Desktop with 8 CPUs; images `lc15b`, digests in each `meta.json`). Evidence: `docs/qa/cert-local/evidence/T38/kind-e4-dns/rep-{1,2,3}/`.

| Check | Rep 1 | Rep 2 | Rep 3 |
|---|---|---|---|
| runs_span_both_zones | PASS | PASS | PASS |
| one_leader_generation_rises | PASS (3 → 4, 35.1 s) | PASS (3 → 4, 31.1 s) | PASS (2 → 3, 30.1 s) |
| runs_fail_closed_while_zone_down | PASS | PASS | PASS |
| runs_resolve_automatically_after_zone_returns | PASS (62 s) | PASS (57 s) | PASS (57 s) |
| runs_end_failed_after_zone_returns | PASS, no attestation | PASS, no attestation | PASS, no attestation |
| report_names_lost_generators_and_zone | PASS | PASS | PASS |
| Docker API p95 (valid below 1 s) | 0.040 s | 0.032 s | 0.033 s |

In every repetition both held reasons named the lost generator and `zone-a`, and the fail-policy run's final reason read `confirmed at a new address: apexload-generator-<n> (zone zone-a, <old> -> <new>)`.

**Observation:** the continue-policy run's *final* reason is the adoption failure (`the run could not be adopted by the new controller: <address>: rpc error: … Unavailable …`). It names the generator's old address but not its zone. The check passes because that run's held reason names both; a follow-up could carry the zone into the adoption-failure text as well.

**Lab notes for this re-run:** the dependency images (PostgreSQL 16.14, Redis 7.4.9, SeaweedFS `chrislusf/seaweedfs@sha256:186de7ef…`, Prometheus 3.17.0) were re-wrapped as single-platform local images (`FROM <upstream digest>`, no other layer), because `load_image.py` rejects a multi-platform index whose imported digest differs from the local image ID.

## 4. Handoff (done 13 December)

Steps 1–5 below were completed on the second Mac; the results are in §3. Kept for reference.

1. **Build images** from this branch, after merging origin/main:
   - `docker build --provenance=false --sbom=false -f Dockerfile.controller -t docker.io/library/apexload-controller:lc15b .`
   - `docker build --provenance=false --sbom=false -f Dockerfile -t docker.io/library/apexload-generator:lc15b .`
   - Allow about 30 GB of Docker disk for the cluster, the images and the build cache.
2. **Bring up the lab** as in workstream 3 (`scripts/fault_harness/README.md`, "Bootstrap a fresh Docker Desktop cluster"):
   - kind v0.33.0 (verify its published SHA-256);
   - `kindest/node:v1.36.1`;
   - the KEDA 2.21.0 chart (digest from the official `index.yaml`) and the `keda`, `keda-metrics-apiserver` and `keda-admission-webhooks` 2.21.0 images pinned by digest;
   - `prepare_inputs.py`, `bootstrap_cluster.py`, `load_image.py` for both images (`--reference docker.io/library/apexload-<name>@<image id>`), then `seed_scenario.py`.
3. **Write a private lab config** outside the repository, pointed to by `CERT_KIND_CONFIG`. Keys: `inputs`, `private_root`, `project_id`, `script_id` (from the seed), `images` (controller, generator, postgres, redis, s3, prometheus and target, each pinned by digest) and `controller_build`. Never commit it, the inputs folder or the kubeconfig.
4. **Run T38 three times** with nothing else compiling or building on the host:
   - `python3 -u scripts/cert-local/t38_zone_outage.py --discovery dns --reps 3`
   - Wait until KEDA has been stable for three minutes first.
   - Expect every check to pass, including `report_names_lost_generators_and_zone`.
   - A repetition is INVALID and re-run when the Docker API's p95 latency exceeds 1 s.
5. **Record the results** in §3 and in workstream 3's T38 row. Commit only `meta.json` and `verdicts.json` (`raw/` is git-ignored).
6. **Open the PR** against `main`.
