# Local certification tests: workstreams 1 and 2

Date: 2026-12-10. Plan: *Local test plan for the certification matrix* (9 December 2026), workstreams 1 (T06, T08) and 2 (T35, T43).
Environment: Docker Desktop on one arm64 Mac, 8 CPUs and 7.75 GiB for Docker (the plan assumed 15.6 GiB; see T43).
Harness: the Docker HA lab (`deployments/docker/ha-lab`) with two overlays, `compose.single-controller.yaml` (one controller, HA off by default, the developer stack's supervision settings) and `compose.browser-density.yaml` (browser generator under a 4-CPU limit), driven by `scripts/cert-local/`.
Builds:

- **Before the fix:** images `apexload-halab-*:cc49ab619` (origin/main `cc49ab619`) and `apexload-browser-generator:cc49ab619`.
- **After the fix:** images `apexload-halab-*:0a6f30458-standalone`, branch `claude/standalone-execution-term` on origin/main `0a6f30458`.

Each `meta.json` records the checkout commit and, under `images`, the image tags and IDs actually run. For T43 the checkout had moved on to `faef08e91` while the images were still the `cc49ab619` build.

Every repetition starts from a new stack with new volumes. The target's per-generator request counter is the ground truth for load. A repetition is INVALID, and re-run, when the Docker API's 95th-percentile latency exceeds 1 s or the 1 s observer runs more than 1 s late. Evidence: `docs/qa/cert-local/evidence/<test>/<variant>/rep-<n>/` (`meta.json` and `verdicts.json` tracked; `raw/` local only).

**A local pass certifies nothing.** The matrix requires every test to pass on Azure; each section says what is left for it.

## 1. Results

| Test | Before the fix | After the fix | Valid repetitions |
|---|---|---|---|
| T06 Controller restart, HA off | FAIL 3/3 (defects LC-1, LC-2) | **PASS 3/3** | 6 of 6 |
| T08 Safety-exit journal | Incident 1 PASS; incident 2 blocked by LC-2 (one shakedown) | **PASS 3/3** | 3 of 3 |
| T35 Placement by region and zone | FAIL 3/3 on one check (LC-3) | **PASS 3/3** | 6 of 6 |
| T43 Four browser VUsers per generator | **PASS 3/3** (not affected by the fix) | not re-run | 3 of 3 (one invalid repetition re-run) |

## 2. Defects

| ID | Severity | Defect | Status |
|---|---|---|---|
| LC-1 | S2 | With HA off, a controller restart during a distributed run leaves the run STOPPING indefinitely. Interrupted-run resolution needed an HA lease term, so only an administrator attestation (`POST /api/v1/tests/{id}/interrupted-stop/resolve`) ended it. | Fixed (standalone execution term) |
| LC-2 | S2 | With HA off, once a generator's generation-zero run supervision expired (any controller crash), the generator durably refused all later generation-zero work ("generation-zero run supervision is durably fenced"). A single controller could never use that generator again without wiping its state volume, and a start answered HTTP 500. An administrator's resolve did not help. HA-off is how the PaaS orchestrator runs. | Fixed (standalone execution term) |
| LC-3 | S3 | A start whose load-zone weights match no generator was refused with "capacity advisory recommends 1 load generators but only 1 are currently available", which names no zone and contradicts itself. | Fixed: the advisory reports 0 available and names the zone; the refusal appends the advisory's warnings |
| LC-4 | Observation | A browser script that loops without think time grows each Chromium renderer by about 20 MB/s; the generator reached 94% of its browser memory limit in 2 minutes. The browser memory admission check guards only new contexts, so nothing slowed it. With 1 s think time memory is flat. | Recorded; not fixed |
| LC-5 | Pre-existing | `TestHAStandbyBackfillsLegacyTestRefKeyWithoutExecutionEpoch` fails on origin/main `cc49ab619` and `0a6f30458` without this change. | Not addressed |

### The fix: standalone execution term

A controller without HA that dispatches to generators now takes its own durable execution lease from its store, as a one-replica leader with no contenders. Each process start takes a new, higher execution generation, so the generators fence the previous process's work by generation and the existing interrupted-run resolution finalizes a run left behind from generator proof. Generators never see generation-zero supervision again. HA-only behaviour (`haExecution`) stays off. Details, defaults and the operational consequences are in `docs/ENTERPRISE_PLATFORM_RUNBOOK.md`, "Single Controller: Standalone Execution Term". In short:

- On by default with PostgreSQL; SQLite needs `APEXLOAD_CONTROLLER_STANDALONE_TERM=true`, because SQLite's single connection lets a slow query delay a renewal past the 30 s TTL.
- After a crash the new process waits up to 30 s for its predecessor's lease. Load stops at the epoch deadline: about 28 s after the controller died, instead of about 60 s.
- Turning the term off, or rolling back, is one-way for the generators it reached: they refuse generation zero until their state is reset.
- A generator fleet belongs to one installation. A controller never overtakes a generation its store did not issue.

Three review rounds (2 High, 3 Medium, 9 Low in total) were fixed before the lab re-runs.

## 3. Workstream 1

### T06 · Controller restart with HA off

Single controller, PostgreSQL, one generator. A 5-minute run at 10 VUsers; `docker kill` of the controller after 60 s; restart; then the run, the active list and a new run.

| | Before (`cc49ab619`) | After (`0a6f30458-standalone`) |
|---|---|---|
| Load stops by itself | 60.4–60.7 s after the kill (supervision TTL) | 27.6–28.1 s after the kill (execution epoch) |
| Run after restart | STOPPING, held for an administrator | FAILED automatically: "every generator it reached has confirmed the run's work stopped" |
| New run on the same generator | HTTP 500, generation-zero fence | COMPLETE, about 2,860 requests |
| Generator restarted | No | No |
| Anything RUNNING or STOPPING 5 min later | The held run | Nothing |

Before the fix an administrator's resolve finalized the run, but the generator still refused new work. Evidence: `T06/ha-off-before-fix-cc49ab619/`, `T06/ha-off/`.

**Left for Azure:** a kubelet restart of the pod, Service endpoints, the ingress while the pod is down.

### T08 · Safety-exit journal survives restarts

Single controller, PostgreSQL, generator state volume kept. A VUser that cannot stop is a script whose `teardown` step is a request the target holds open for 25 s: teardown runs on its own 30 s context that a hard stop does not cancel (`pkg/engine/teardown.go`), as a logout to a hung server would. A request held open in the main actions does not work: the hard stop cancels it. The target gained a `/__hold?ms=N` route for this (plan prerequisite confirmed). The controller's link to the generator is cut through the lab's fault proxy.

Each repetition runs two incidents on the same generator, restarting both processes after each.

| | Before (`cc49ab619`, one shakedown) | After (`0a6f30458-standalone`, 3 repetitions) |
|---|---|---|
| How the generator saw the loss | Run supervision expired (generation 0) | Execution epoch expired, about 22 s after the cut |
| Escalation and exit | `generator_run_abandon_escalated`, exit code 1 | `generator_execution_drain_escalated`, exit code 1, about 28 s after the cut |
| Journal entry after both restarts | test, generation 0, FAILED, `controller_supervision_lost` | test, generation 1, FAILED, `execution_fence_unquiesced` |
| Incident 2 | Could not start: HTTP 500, generation-zero fence (LC-2) | Ran; second entry at generation 3; both entries present after both restarts, the first byte-for-byte unchanged |
| Old run revived | No | No (run stays FAILED, no target requests for 30 s after the restarts) |

The card names reason `controller_supervision_lost`, which only generation-zero supervision records. With a positive execution generation the epoch lapses first, and `execution_fence_unquiesced` is the recorded reason for the same event. The driver accepts both and records which one it saw. The controller's supervision counters stay at 0 after the fix, because supervision no longer expires first.

Two driver defects were found and fixed while running this test. Both are in `scripts/cert-local/t08_safety_exit_journal.py`, and neither is a product defect. Log lines are now selected by Docker's timestamps, not by an offset into the text. Generator exits are watched live: Docker's bounded event history drops a die event within minutes in this lab. The first post-fix attempt (one repetition) was discarded for these reasons; its raw log showed the same correct product behaviour.

Evidence: `T08/ha-off-before-fix-cc49ab619/rep-1` (shakedown), `T08/ha-off/`.

**Left for Azure:** the same with the state on a managed disk re-attached to a new pod.

## 4. Workstream 2

### T35 · Placement by region and zone

HA lab: three HA controllers; generators 1–2 labelled `region=east|labels=zone:east`, 3–4 `region=west|labels=zone:west` through `APEXLOAD_GENERATORS`.

How the product expresses the card's cases (from the code): a load zone is a generator's `region`; a group is pinned with `assignment.required_labels` (group assignments cannot take zone weights); a split is the test-level `assignment` `load_zone_weighted` with `load_zone_weights`. **Zone weights steer whole groups**: one group is placed on one generator unless it names specific hosts, so the card's "one group split 70/30" is not a product capability. One group of 100 VUsers with 70/30 weights lands entirely in one zone (recorded each repetition). The split was measured across ten groups of ten VUsers.

| Check | Result, all six repetitions (three before the fix, three after) |
|---|---|
| Zones listed (`/api/v1/fleet/load-zones`) | `east` and `west`, 2 generators each, 2 eligible |
| Pinned groups (shard placement) | 8 VUsers on east for the east group, 8 on west for the west group |
| Pinned traffic (target counts by generator address) | East-pinned run: 924–932 requests, all from east generators, none from west |
| Load after a run reports COMPLETE | None in the 10 s after |
| 70/30 split across ten groups | 70/30 VUsers exactly; requests 70.0% east |
| Per-region metrics (`/api/v1/tests/{id}/archive/report`) | `by_region` holds east and west |
| One group of 100 with 70/30 weights (informational) | All 100 VUsers on east |
| Zone with no generators | HTTP 409 `capacity_shortfall` before start |

The empty-zone refusal failed every repetition before the fix: "capacity advisory recommends 1 load generators but only 1 are currently available" (LC-3). After the fix every repetition read: "capacity advisory recommends 1 load generators but none that this test can use are available: No configured generators are in the requested load zone north on this controller." A group pinned to a label with no generators was always refused clearly (409 `generator_placement_conflict`, naming the zone).

In the first, discarded attempt before the fix, 24 west requests appeared in the east-pinned window. They were the previous run's last second, because the measurement window opened a second early. The driver now waits 10 s between runs and records what arrives in that gap: nothing, in every repetition. Evidence: `T35/two-zones-before-fix-cc49ab619/`, `T35/two-zones/`.

**Left for Azure:** real zones, node-pool and zone pinning, cross-zone latency.

### T43 · Four browser VUsers per generator

One controller and the browser generator image, limited to 4 CPUs and **6 GiB** (the card says 8 GiB; Docker Desktop had 7.75 GiB). A smaller limit makes the memory check stricter. The page is the lab target. The script makes two page views per iteration with a 1 s think time after each.

| Repetition | 4 VUsers, 30 min | Memory peak (cgroup) | Share of browser limit (90% of 6 GiB) | CPU mean / max | 5 VUsers | 6 VUsers |
|---|---|---|---|---|---|---|
| 1 | COMPLETE, no refusal, no restart | 779 MiB | 14% | 16% / 110% of a core | accepted, COMPLETE | 409 `browser_density_release_gate` |
| 2 | same | 887 MiB | 16% | 31% / 118% | same | same |
| 3 | same | 1,083 MiB | 20% | 19% / 63% | same | same |

The cap is 5 browser VUsers per generator (hard-coded canary envelope, `pkg/api/browser_benchmark_evidence.go`), so 5 is accepted and 6 refused with "Browser VUsers exceed the diagnostic canary envelope of 5 VUsers/generator…". A first repetition 3 was INVALID: a host stall (Docker API up to 7.3 s, observer 6.3 s late) coincided with a Go build on the host, and its 5-VUser run failed at the start barrier. It was re-run. See LC-4 for the unpaced-loop observation.

**Left for Azure:** the exact image on amd64 nodes, and benchmark evidence that could raise the cap.

## 5. Not shown locally

One kernel and one clock, no real network between nodes, local volumes, no managed services, arm64. The HA lab's edge stands in for the active Service, and a static fleet for KEDA. The standalone term was exercised on PostgreSQL only.
