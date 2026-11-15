# Browser intelligence workflows

Status: Guide — consolidated operator and user reference for browser document and navigation evidence, retained resource inspection, interaction diagnostics, HAR downloads and exports, saved cohort panels, browser/journey policies, baseline verdicts, and qualified scores. Low-level generator HAR staging, crash reclamation, Windows file-ID ownership, gRPC evidence-receipt fencing, and CDP frame-transform internals live in `` `docs/BROWSER_EVIDENCE_ARCHITECTURE.md` ``.

## Guide map

| Task | Section |
| --- | --- |
| Read live provisional intelligence and archived report panels | [The Browser area of a run report](#the-browser-area-of-a-run-report) |
| Capture page timings, Web Vitals, resource v4, and authored page bindings | [Document and navigation evidence](#document-and-navigation-evidence) |
| Filter, page, and inspect archived network observations and waterfalls | [Retained browser resource inspection](#retained-browser-resource-inspection) |
| Capture gestures, child-frame 2D transforms, touch points, and wait clocks | [Interaction and layout evidence](#interaction-and-layout-evidence) |
| List and download native, synthetic, and replay HAR artifacts | [HAR downloads and exports](#har-downloads-and-exports) |
| Manage project policies and pin revisions on runs or recurring schedules | [Editing browser and journey policies](#editing-browser-and-journey-policies) |
| Plot single-tuple or separate-cohort panels and freeze comparison inputs | [Saved panels](#saved-panels) |
| Interpret `browser_findings.v2` verdicts, baselines, and `browser_score.v1` | [Browser findings and qualified scores](#browser-findings-and-qualified-scores) |
| Measure weighted test-journey risk and step-failure indexes | [Journey accounting](#journey-accounting) |
| Interpret `browser_interaction_patterns.v4` rules and 64×64 viewport heatmaps | [Patterns and heatmaps](#patterns-and-heatmaps) |
| Export engineer reports, run `apexctl` / MCP commands, and promote QA records | [Reports, CLI, MCP, and QA promotion](#reports-cli-mcp-and-qa-promotion) |

---

## The Browser area of a run report

A run with browser groups, browser document evidence, or a pinned browser policy (a project default is pinned at Start) exposes a **Browser** area in its run report (`#/report/{id}?section=browser`). It reads the finalized archive. On an HA controller, if the archive has not yet been published to shared storage, the panel reports that the archive is not available yet and offers to check again. The area presents:

- **Device, engine and group comparison.** For each engine, device profile, and scenario group, it shows each document metric's p75 over final qualified main-frame navigation documents together with the eligible document count.
  - The p75 is the upper bound of the histogram bucket holding the 75th percentile, capped by the observed maximum.
  - When no authored page receipt is bound, the scenario group stands in for page grouping.
  - An engine, device profile, and group that ran under multiple runtime cohorts (for example, distinct network-shaping profiles) renders one row per 16-hex cohort digest.
  - Child-frame and back/forward-cache restore tuples are counted separately and excluded from main-frame navigation scoring.
- **Browser findings and the qualified score** ([Findings contract](#browser-findings-and-qualified-scores): `browser_findings.v2` and `browser_score.v1`) evaluated against the run's pinned browser policy. Editors can trigger an on-demand evaluation under the pinned policy directly from the panel; any authorized viewer can also evaluate the run against a named policy revision via the REST API or `apexctl` without overwriting the run's pinned findings.
- **Browser baseline.** Displays the browser baseline anomalies, qualification checks, and exclusions from the run's latest [root-cause analysis](../ROOT_CAUSE_ANALYSIS.md#baseline-comparison), or links to launch an analysis when none exists yet.
- **Interaction patterns and heatmaps** (`browser_interaction_patterns.v4`; gesture capture is configured per [Browser interaction evidence](#interaction-and-layout-evidence)).
- **Journey risk.**
- **HAR downloads and the retained resource inspector.**

During execution, the live run page displays the same cohort comparison over documents published so far alongside **Provisional live browser intelligence** (findings, interaction patterns, and journey risk) evaluated on a 30-second cadence from bounded incremental document, interaction, and journey evidence (`provisional: true`, baseline status `not_evaluated_live`, and `live_truncated: true` if in-memory live caps are exceeded). Provisional live snapshots are persisted through `LiveStateStore` so HA controller replicas serve identical provisional state while the run is active or finalizing, and are atomically superseded once the finalized archive attaches.

### Supported authored navigation page receipts

When a run negotiates `browser_document_proof_v3` alongside `browser_original_source_v1`, the Browser report exposes **Authored browser pages** (`browser_authored_page` v3), grouping observations by proven structural navigation step (`page_id`) across direct navigations, reloads, popups, history traversals, same-document routes (`route_seq`), and redirect chains. Final document measurements are not rewritten when binding authored page receipts; when native proof is absent or ambiguous, no page ID is guessed and an explicit unavailable reason is recorded.

### Original authored source identity

Managed browser runs and stored-script replays record pre-override script identity (`browser_original_source_v1`: pre-interpolation script SHA-256 and structural step digests) in run provenance so reports and comparisons can verify whether two runs executed the same authored browser steps. Legacy archives or runs without provenance report `original-source identity unavailable`. Source equality alone never certifies runtime equivalence—cohort digests, engine/device profiles, network shaping, and target state are still verified independently.

### Reading native waterfall and cache evidence

Selecting a document or opening the resource inspector displays per-request phase waterfalls strictly from native request-to-document joins and document-relative start offsets. A missing join leaves the waterfall unavailable rather than synthesizing offsets from parent action timestamps or URL matching. Cache and wire provenance stay separate as well: a cached response must not claim a negotiated network protocol (`h1`, `h2`, or `h3`), and WebKit rows without exposed cache provenance report `not_exposed`.

### Drill-down: finding → document → resources → HAR entry

1. Each finding lists up to five worst qualified documents. Selecting a document opens the [retained resource inspector](#retained-browser-resource-inspection) pre-filtered by `document_id`.
2. Expanding a request row offers **Show this request's HAR entry** to callers permitted to download HARs (editors and project administrators), calling `GET /api/v1/tests/{id}/archive/browser/har-entry` with `?request_id=…`:
   - **Synthetic entry.** Returns a scrubbed, bounded synthetic HAR 1.2 entry carrying `_apexload.request_id`.
   - **Native HAR.** Requests belonging to a browser context that recorded a native HAR are excluded from the synthetic HAR; the response identifies the owning native HAR artifact and offers a direct download. Legacy native HARs lacking `evidence_generation` are counted in the response because overlap is indeterminate.
   - **Omitted.** Requests excluded by synthetic HAR rules (for example, hostless URLs) report their omission reason.
   - **Not found / busy.** Unknown `request_id` values return `404`. Because the lookup shares the resource inspector's single-scan admission and deadline per request, concurrent or timed-out scans return `503` for retry.

---

## Document and navigation evidence

Enable document lifecycle capture explicitly on a browser script—in the dashboard under Runtime settings › Errors, logging & diagnostics › Browser diagnostics, **Capture document navigation metrics** (or **Page timings and Web Vitals** in the same group on a scenario group, where group/scenario browser settings replace the script's browser block), or in DSL JSON:

```json
{
  "config": {
    "browser": {
      "capture_document_metrics": true
    }
  }
}
```

Document capture is off by default and negotiates generator capability `browser_document_evidence_v2` during traffic-free staging (preparation attaches no target-page observers and sends no target requests; unsupported generators are rejected before commit). Leaving `capture_document_metrics` disabled retains standard passive network resource capture. Browser concurrency and density limits remain governed by [protocol support](../PROTOCOL_SUPPORT.md#browser-execution-and-mobile-emulation).

### Resource evidence v4, document association, and clocks

Native request evidence uses version `4` (`BrowserResourceEvidenceVersion = 4`), while readers remain backward-compatible with versions `2` and `3`:

- **Lineage and clocks (`v2`+)**: Separates opaque request, frame, document/navigation, redirect, initiating-action, and observation-action identities. Concurrent same-URL frame requests remain distinct. Native request epoch start is independent of document-relative offsets and parent action capture timestamps; native `-1` timing sentinels stay unavailable while genuinely observed `0` values stay `0`.
- **Document association and provenance (`v3`+)**: With `capture_document_metrics: true`, Chromium opens a dedicated per-page CDP session to join each request (`cdp_loader_join`) by page, method, URL, ordinal, and Playwright start time, recording disk/memory/prefetch cache hits, `fromServiceWorker`, and initiator type/origin, and linking the request to the document token reported after the loader's commit without cross-process clock comparisons (note that enabling CDP `Runtime` duplicates inspector traffic on console-heavy pages, and a popup's initial document committed before binding installation completes stays unassociated). On WebKit, non-navigation requests join the unique frame document holding a single matching Resource Timing entry (`page_resource_timing_join`), keeping cache and initiator provenance `not_exposed`. Ambiguous or unobserved joins record an explicit unavailable reason (`cdp_unobserved`, `ambiguous_cdp_join`, `document_not_observed`, `ambiguous_document_commit`, `resource_timing_unobserved`, `ambiguous_resource_timing`, `request_start_unavailable`).
- **Negotiated protocol (`v4`)**: Normalizes the engine-reported wire protocol (CDP `Response.protocol` or Resource Timing `nextHopProtocol`) to `h1`, `h2`, or `h3`, or records an explicit unavailable reason (cached responses, local schemes, empty/draft strings, or unobserved responses never invent a protocol).

In-flight trackers, metadata tables, and sidecar buffers enforce fixed bounds. Overflow increments `dropped_observations` (for source-dropped document observations) or separate request-identity drop counters and marks coverage `incomplete` even if a peer omits the incomplete flag.

### Authored navigation page receipts (`browser_document_proof_v3`)

When generators negotiate `browser_document_proof_v3` alongside `browser_original_source_v1` during traffic-free staging, archived document evidence populates an **Authored browser pages** view (`browser_authored_page` version `3`, backward-compatible with `v1` and `v2`):

- **Original step identity**: Managed browser runs and stored-script replays bind each structural DSL step (`authored_step` v2: pre-override script SHA-256, structural path/type digest, step path, and domain-separated step ID) in `provenance.browser_authored_sources`. Repeated executions of the same navigation step share an authored `page_id` while keeping distinct runtime `document_id` and `lifecycle_id` tokens; duplicate action display names never merge distinct steps.
- **Supported associations (`v1`–`v3`)**: Version 1 binds Chromium navigation/reload/new-window responses proven via `cdp_loader_join`. Version 2 adds cross-engine `native_navigation_commit` bindings on Chromium and WebKit when the native navigation request and `navigation_sequence` remain invariant across bounded document/lifecycle observation. Version 3 adds `history_traversal`, `same_document_route` (with monotonic `route_seq`), `opened_by_action`, and `redirect_chain`, recording explicit unavailable reasons (`history_traversal_unobserved`, `same_document_route_unobserved`, `popup_commit_unobserved`, `redirect_chain_unobserved`) whenever native proof is absent.
- **Bounds**: Archives retain up to 1,024 distinct document/lifecycle bindings (never readmitting conflicting identities); the dashboard displays up to 256 bindings and CSV exports all retained bindings.

### Document lifecycle population

Document metrics pin `web-vitals` `5.1.0` by asset digest and aggregate qualified final observations per compatible measurement tuple (metric, algorithm + SHA-256, unit, lifecycle phase, frame scope, browser engine, device profile, 16-hex runtime cohort, group, and region) in bounded mergeable histograms:

- **Metrics and finality**: FCP, TTFB, session-window CLS (`score`), LCP, and ranked document INP track availability independently of legacy browser action latency (`metric_basis: legacy_action_summary`). LCP finalizes at first trusted input or page `hidden` (draining pending library callbacks even when unchanged). **No-interaction INP is unavailable.** Cancellation, crash, or buffer overflow censors unfinished observations. BFCache restores emit a separate `bfcache_restore` lifecycle in the same document. Soft (same-document) navigations are not scored as navigations; archive summaries and comparisons explicitly declare `browser_soft_navigation: "unsupported"`.
- **Cohort qualification and WebKit process metrics**: Unapplied or unknown emulation/runtime settings (for example, network routing disabling HTTP cache, or an unapplied new-context flag) exclude measurements from qualified final distributions. WebKit process CPU/RSS is reported as `unsupported` even when `APEXLOAD_BROWSER_PROCESS_METRICS` is set—the driver tree never stands in for browser process RSS.
- **Live vs. archive provisional semantics**: Live publications retain **first-seen provisional history** (a provisional observation may later finalize, so live provisional counts overlap terminal counts and are never summed with them). Archive summaries retain only the **latest measurement revision**, where provisional counts represent measurements still pending at run end. Captured document metrics feed findings, baselines, and cohort panels in [Browser intelligence workflows](#the-browser-area-of-a-run-report). Real browser-initiated BFCache/hidden-resume and soft-navigation qualification remain open.

Inspect live or archived document tuples (`browser_documents.jsonl` and `.parquet` sidecars, plus up to 256 concrete archived observations in the UI) from the CLI:

```bash
apexctl analysis browser-documents --id RUN_ID --mode live
apexctl analysis browser-documents --id RUN_ID --mode archive
```

---

## Retained browser resource inspection

In a completed run report's **Browser** area (or the **Browser evidence** disclosure), select **Inspect retained archive resources** to page directly through archived network observations (`GET /api/v1/tests/{id}/archive/browser-resources`) without contacting the system under test. Viewing document summaries or report previews alone does not start an archive scan. Closing the inspector or switching run, project, or archive cancels in-flight reads and resets draft controls.

### Filter and page

The initial page loads up to 50 observations (page sizes `25`, `50`, or `100`; `1`–`100` via CLI). **Next resource page** follows the source's opaque continuation token (`next_cursor`). Filter, sort, and page-size edits stay in draft until **Apply resource filters** submits them, starting at page 1 and discarding any prior continuation; **First page / retry** reruns the currently applied query without applying draft edits.

- **Exact filters**: Filter by capturing action name, scenario group, region, resource type, native request state, failure classification, browser engine, and device profile. Expand **Exact identity and cohort filters** for `source_generation`, `request_id`, `redirect_id`, `document_id`, `initiating_action_id`, `observation_action_id`, and exact `origin`.
- **Sorting and counts**: Sort by capture order, legacy duration (`duration_ms`), native request epoch start, or native encoded response-body bytes (`response_encoded_body`), with missing values placed last in both directions and ties broken by stable capture locator. Counts reflect retained entry observations. A zero filter match differs from an unavailable projection; unavailable counts remain unavailable.

### Interpret a row

Each row's **Inspect retained resource** disclosure shows its capture locator (transaction, resource ordinal, and network-entry branch) and retained native evidence:

- Observed `0` duration, `0` bytes, status `0`, and `fromServiceWorker: false` preserve their observed values, whereas missing phases, byte kinds, cache/initiator provenance, or negotiated protocol (`h1`/`h2`/`h3`) remain explicitly unavailable.
- Native phase intervals can overlap; their sum does not equal server processing time, and UTC timestamps alone do not certify cross-host clock synchronization.
- Request/response bodies, raw headers, and debug payloads are excluded from this projection. A retained observation count is not a complete browser network census or a capture-coverage denominator, and the inspector issues no SLA or health verdict.

### Native waterfall and cache evidence

The inspector renders per-request timing waterfalls only when both a native document join and a document-relative request start offset are present (see the [browser document evidence guide](#document-and-navigation-evidence) for CDP loader and Resource Timing join prerequisites); action timestamps and URL matching never synthesize missing waterfalls. Chromium responses observed from browser cache do not claim a negotiated network protocol, and WebKit rows without exposed cache decisions or Resource Timing joins preserve those unavailable states honestly. On narrow viewports, focus the table's horizontal scroll region to scroll across columns with the keyboard.

### Source integrity and continuation

**Manifest and artifact integrity verified** confirms the opened archive artifacts match manifest SHA-256 proofs (older archives without producer proofs display a **Legacy scan fingerprint**). Each continuation cursor binds the run, project, source revision, filter query, sort, and page size, and expires after **15 minutes**. The controller bounds source size, row count, response bytes, query deadline, and decoder memory—the decoder's retained-memory accounting is a logical allocation bound, not a process-RSS attestation—and returns explicit errors rather than silently truncating analytical scans.

### Retained resource CLI

```bash
apexctl analysis browser-resources --id RUN_ID --project PROJECT_ID --limit 50
apexctl analysis browser-resources --id RUN_ID --project PROJECT_ID --action-name Checkout --sort-by response_encoded_body --sort-dir desc
```

Pass `--cursor <next_cursor>` with identical query flags to fetch subsequent pages. Unknown, repeated, or empty filter flags fail locally before controller I/O.

---

## Interaction and layout evidence

Set `config.browser.capture_interactions: true` on a browser script to record observed browser gestures without adding target network traffic or capturing user input values. Pair it with `config.browser.capture_document_metrics: true` so interaction analysis can join gestures to verified document lifecycles and engine/device cohorts; archived gestures are then scored for repetitions, retries, missed outcomes, and 64×64 viewport heatmaps as described in the [browser intelligence guide](#patterns-and-heatmaps).

### Raw v4 identity, native dispatch, child-frame 2D transforms, and CDP touch

Engine-managed runs negotiate `browser_interaction_evidence_v4` during traffic-free staging (retaining backward-compatible decoding for raw `v1`–`v3` records inside the `browser_interactions_v1` archive sidecar):

- **Authored step and retry identity**: Retains pre-interpolation script SHA-256, structural step path, domain-separated step ID, `authored_page_id` / `route_seq` when bound, and engine-owned logical invocation plus attempt numbers so intentional retries are distinguished from repeated steps even if an intermediate attempt dropped.
- **Trusted native dispatch (`geometry_provenance: dispatch`)**: Captures the first relevant trusted DOM input event's `e.timeStamp`, `performance.timeOrigin`, UTC projection, joined `document_id`/`lifecycle_id`, viewport, scroll offsets, sanitized route, and layout skeleton **before** page event handlers mutate layout (`captured_at` records the later post-action read). Unobserved events never fall back to capture timestamps; they record an explicit `dispatch_unavailable_reason`.
- **Same-origin child-frame 2D transforms**: Gestures inside child frames inspect up to 8 ancestor `frameElement` hops (`frame_chain`), recording bounding/offset boxes, client borders, padding, scroll/visual-viewport state, and accumulated 2D CSS affine matrices. When every hop is same-origin and carries an invertible 2D matrix, analysis projects child-frame coordinates into the top-level main-frame viewport (`mapped_via_transform`). Cross-origin boundaries, 3D/perspective/singular matrices, or deeper nesting record `cross_origin_ancestry`, `non_axis_aligned_or_3d_transform`, or `frame_depth_exceeded`.
- **Chromium mobile CDP touch points**: On Chromium mobile profiles (`HasTouch`), `browser_tap`, `browser_long_press`, and `browser_swipe` dispatch through CDP `Input.dispatchTouchEvent` so the renderer receives trusted touch points (`pointer_type: touch`) with observed coordinates and `dispatch` timing. WebKit touch sessions use synthetic runtime dispatch and remain marked `synthetic_dispatch`.
- **Privacy-preserving targets, routes, and layout skeletons**: Pointer gestures (`browser_click`, `browser_dblclick`, `browser_tap`, `browser_long_press`, `browser_swipe`, `browser_hover`, `browser_drag_and_drop`, `browser_check`) record trusted CSS-pixel coordinates. Keyboard and form gestures (`browser_press_key`, `browser_fill`, `browser_select`, `browser_set_files`, plus `browser_check`) record only a bounded ARIA/HTML `role` and `label_sha256` (lowercased label with digits replaced by `#`, whitespace collapsed, ≤ 64 chars from at most 128 UTF-16 units / 64 label DOM nodes)—**never** typed or selected input values. Routes keep only `location.pathname` with runtime secrets redacted and numeric/UUID/hex/digit-heavy segments collapsed to `:id` (≤ 512 bytes). `layout_revision` hashes a breadth-first skeleton of up to 1,024 elements (tag, safe role, and bounding box quantized to 32 CSS pixels).
- **Multi-outcome clocks (`outcomes`)**: Raw `v4` binds every declared outcome on the gesture (`sync`, `dialog`, `download`, inline `assertion`, and `navigation`, up to 16 per gesture) to its own monotonic host wait clock (`start`, `deadline`, `observed_at`, `budget_ms`) or evaluation timestamp, distinguishing `met` and `missed` from `not_reached` (canceled/page closed before evaluation) and `unsupported`.

### Capture and archive bounds

Each document retains at most 1,024 interactions and 64 KiB across the session's 1,024 most recent documents; sessions flush up to 4,096 interactions per batch (split into ≤ 512 KiB chunks) at iteration boundaries and teardown. Run archives store at most **64 MiB** in `browser_interactions.jsonl`, sharing the run's 25% optional-evidence byte and disk-headroom allowance with native HAR copies (`browser_interactions_incomplete` and `browser_interactions_dropped` disclose any truncated or untransferred sources).

---

## HAR downloads and exports

Browser HAR capture policies (`off`, `always`, `on_error`, `on_sla_breach`, and `manual`) are opt-in. Generators on qualified platforms (`macOS`, `Linux`, and `Windows` on local fixed NTFS volumes) advertise `browser_native_har_v1`; runs requesting HAR capture fail closed before target traffic if no peer supports `browser_native_har_v1`. Each run retains up to **128 native HARs** and **1 GiB** total, with each HAR bounded to **100 MiB**, **100,000 entries**, and **1,024 concurrent in-flight requests** under the generator memory watchdog (`APEXLOAD_BROWSER_MEMORY_LIMIT_MB`). HAR omissions never fail a load run; omitted counts appear under `browser_har_omitted` and set `browser_har_incomplete`. See [HAR working-file ownership](../BROWSER_EVIDENCE_ARCHITECTURE.md) for private `.apexload-har-work/` staging, crash reclamation, and `run_evidence_receipts` transfer fencing.

### Synthetic HAR

When native HAR capture is `off` (or for contexts not covered by a native HAR), APEX Load derives a deterministic **Synthetic HAR 1.2** (`browser_har_synthetic.har`, algorithm `apexload.synthetic_har` v1) on demand from retained archive transaction network entries:

- **Disjoint context coverage**: Contexts already covered by a native HAR carrying `evidence_generation` are omitted from the synthetic HAR (counted as `native_har`) so requests are not duplicated across native and synthetic downloads. If legacy native HARs lack `evidence_generation`, `_apexload.native_har_coverage_unknown` discloses the potential overlap.
- **Zero fabrication and scrubbing**: Entries pass both safe-transaction sanitization and the native HAR credential/PII scrubber, and request/response bodies are always omitted (`body_policy: "omitted"`). Unmeasured optional HAR phases (`blocked`, `dns`, `connect`, `ssl`) use `-1`; required non-negative HAR 1.2 fields (`send`, `wait`, `receive`, `content.size`) use `0` when unmeasured and list every unmeasured field in `_apexload.unavailable_fields`. The top-level `_apexload` metadata records `fidelity: "synthetic"`, `capture_mode`, `completeness` (`partial` or `truncated` at 100,000 entries / 100 MiB), and omission tallies. When a script leaves `config.log.redact_run_evidence` off, its entries keep the script-authored request side (secret-store values are still withheld) and `_apexload.authored_request_retained_entries` counts them.

### Downloads and exports

Only finalized archive HARs and on-demand synthetic HARs are served; raw working or retired generator files are never exposed. Any project **viewer** can list a run's HAR inventory, whereas downloading native HARs, synthetic HARs, single HAR entries, or HAR-inclusive archive bundles requires **editor** (or project/system administrator) access:

- **List run HARs**: `GET /api/v1/tests/{id}/archive/browser/har` lists native HARs (name, `source_id`, `evidence_generation`, SHA-256, byte size), synthetic HAR availability, omission counts by reason, and caller download permission.
- **Download one HAR**: `GET /api/v1/tests/{id}/archive/browser/har/{artifact}` verifies manifest SHA-256 and byte size for native HARs (`409` on mismatch) or streams `browser_har_synthetic.har`, setting `X-APEXLoad-HAR-Fidelity` and `X-APEXLoad-HAR-Completeness`.
- **Safe archive export with HARs**: Default safe archive exports and library bundles omit native HARs (`safe_export`). Editors can append `?include=har` to `GET /api/v1/tests/{id}/archive` (`GET /api/v1/tests/{id}/archive?include=har`; viewers receive `403`) to retain verified native HARs in the exported archive bundle.
- **Browser replay and Script Debugger HARs**: Starting a browser replay session (`POST /api/v1/scripts/browser-replay/sessions` or `POST /api/v1/scripts/{id}/browser-replay/sessions`) with `record_har: true` forces native HAR capture under the same 100 MiB / 100,000-entry / 1,024-in-flight limits (`422` on platforms without `NativeHARSupported`). Once finished, editors download the HAR via `GET /api/v1/browser-replay/sessions/{session_id}/har` or the full session evidence bundle (`report.json`, `replay.har`, `har.json`) via `GET /api/v1/browser-replay/sessions/{session_id}/evidence` (`409` with `Retry-After` while closing; max 4 concurrent downloads per controller; durable receipts retained up to 2 hours within 250 global / 8 GiB and 100 per-project / 2 GiB quotas, reported via `X-APEXLoad-Replay-Durability`). Script Debugger sessions retire native working HARs at close and export scrubbed synthetic HAR 1.2 files via `GET /api/v1/script-debug/sessions/{session_id}/export` with `?format=har`.

From the CLI (downloads never overwrite an existing file, clean up partial files on error, accept `--out -` for stdout, and use an independent 10-minute transfer deadline):

```bash
apexctl analysis browser-har list --id RUN_ID
apexctl analysis browser-har download --id RUN_ID --artifact browser_har_synthetic.har --out run.har
apexctl analysis browser-har download --replay SESSION_ID --evidence --out replay-evidence.zip
```

---

## Editing browser and journey policies

Open **Settings → Workspaces → Browser & journey policies** (`POST /api/v1/analysis/policies`, `PUT /api/v1/analysis/policies/{id}`) to manage project policies. Editors and administrators can create, update, and delete policies; viewers have read-only access to current and historical revisions:

- **Browser policy fields (`browser_policy`)**: Up to four scored metrics (`fcp`, `lcp`, `cls`, `inp`) with `0 <= good < poor` thresholds and non-negative weights (positive-weight metrics are required for an overall score), optional `chromium`/`webkit` engine and device-profile applicability lists, baseline mode (`none`, `pinned_run`, or `latest_compatible`), and baseline effect floors.
- **Journey policy fields (`journey_policy`)**: Named journeys (`id`, `name`) with explicit `start` and `success` transaction or action boundaries, `weight` (`0`–`1000`), and optional `step_risk_enabled: true`.
- **Immutable revisions and optimistic concurrency**: Every update specifies the revision it was read at (`--revision` in `apexctl analysis policies save`); stale writes fail closed without overwriting concurrent edits, and past revisions remain inspectable read-only.

### Per-metric baseline effect floors

Optional per-metric timing floors live in `effect_floors.timing_by_metric_ms` (`50`–`600,000` ms for LCP, FCP, and INP) alongside `effect_floors.cls`. Each timing metric uses the largest of its configured per-metric floor, the overall absolute floor (`>= 50` ms), and the overall relative floor (`>= 10%` of baseline mean), so per-metric settings can only raise sensitivity thresholds above the baseline floor. Evaluations and RCA baseline verdicts always read the run's pinned immutable policy revision (`PolicySHA256`), never mutable live project defaults.

### Choose policy revisions for a run or recurring schedule

Policies marked `apply_by_default` (`source: project_default`) are automatically pinned by revision and SHA-256 when a run starts. To pin a specific revision on an individual run, queued/held draft, CI execution, or recurring schedule—where recurring scenario schedules (`scenario_schedules.analysis_policy_selections_json`, schema v85) retain the selection across future occurrences:

- In **New run** (**Run setup** or **Schedules**), expand **Browser and journey policies** to pick an exact browser or journey policy revision (`source: run_selection`), or leave **Project default at start** selected.
- Partial schedule updates (such as pause/enable) preserve saved selections when `analysis_policy_selections` is omitted, whereas passing `analysis_policy_selections: {}` resets back to project default. If a pinned policy has been deleted before run admission or schedule materialization, start fails closed with `reason_code: "analysis_policy_unavailable"` rather than silently substituting another policy.

---

## Saved panels

Project analytics dashboards (`NativeAnalyticsPanel`) author and plot **Archived browser documents** (`population: "browser_document"`) directly from a completed run's **Performance** tab (`POST /api/v1/tests/{id}/archive/native-series`; live `POST /api/v1/tests/{id}/native-series` refuses `browser_document`), selecting `document_lcp`, `document_fcp`, `document_inp`, or `document_cls` (`score`) at `p50`, `p75`, `p90`, `p95`, or `p99`, filtered by `engine`, `device_profile`, `frame_scope`, `lifecycle_phase`, `group`, `region`, and 16-hex `cohort`.

### Separate browser cohorts in saved panels

Standard panels (`query_version: 3`) read either one exact tuple (refusing multi-tuple selections with the first differing field) or, with **Show separate browser cohorts** enabled (`browser_tuple_mode: separate`), plot `1`–`20` complete measurement tuples as distinct series (up to 1,000 time buckets per tuple and 20,000 combined bucket rows; legacy pooled bucket arrays stay empty so multi-tuple results are never misread as a pooled distribution).

### Frozen browser comparison inputs

- **Archive input pinning (`query_version: 4`)**: Query version 4 is explicit—enabling **Freeze archive inputs for this panel** in the panel editor evaluates the current (and optional comparison) archives at save time and stores `query_version: 4` with `BrowserPanelInputs` `version: 1` (pinning run IDs, verified archive `manifest_sha256` digests, sorted `tuple_ids`, and `query_sha256`).
- **Comparison-to-panel policy and receipt pinning (`query_version: 5`)**: Saving a comparison from **Baseline comparison → Save to panel** writes `query_version: 5` with `BrowserPanelInputs` `version: 2`, adding immutable `policy_pins` (`browser_policy` and `journey_policy` ID, revision, and SHA-256) plus the matched RCA `selection_receipt_sha256` (`browser_selection` receipt digest).
- **Replay and authorization boundaries**: Reopening a frozen panel from any run—or via `apexctl analysis replay-panel --id ID [--revision N]`—reads its pinned publications and verifies archive digests, non-tombstoned policy revisions, and selection receipts, failing explicitly rather than silently switching runs if an archive expired or changed. Viewers can open saved panels, while native HAR downloads retain their separate authorization (editor or project/system administrator). Editors may save up to 20 frozen panels per definition.

---

## Browser findings and qualified scores

Server-side `browser_intelligence` evaluations judge archived main-frame navigation documents against a pinned `browser_policy`, producing:

- versioned finding records (`browser_findings.v2`); and
- a weighted run score (`browser_score.v1`).

Runs without a server evaluation retain the dashboard's legacy summary fallback (`legacy-summary-availability-v2`).

### When evaluation runs and baseline status (`latest_compatible` / `pinned_run` / `none`)

Evaluations run automatically when an archive with document evidence and a pinned `browser_policy` finalizes, and re-evaluate automatically when a completed root-cause analysis commits for that run so `browser_findings.v2` findings incorporate the RCA `browser_baseline.v1` baseline verdict (without re-firing webhooks for unchanged active finding keys). On-demand evaluations can be triggered via `POST /api/v1/analysis/evaluations` (`{"kind":"browser_intelligence","request":{"run":"<id>"}}`), the run report's **Evaluate** button, or `apexctl analysis browser-findings --run ID --evaluate --project P [--wait]`.

Baseline modes in `browser_policy`:

- `latest_compatible`: Uses the compatible baseline run automatically selected (and receipted via `browser_selection`) by root-cause analysis.
- `pinned_run`: Compares only when the RCA analysis evaluated that exact pinned baseline run ID.
- `none`: Disables baseline comparison (`status: not_selected`, `reason: policy_baseline_off`).

When a completed RCA matches the run's archive digest and evaluated `PolicySHA256`, each application-outcome finding records `regressed`, `within_baseline`, `insufficient_evidence`, `unqualified` (with reason), or `not_selected` (never healthy when a baseline is absent), applying deterministic worst-status precedence across multi-load-level runs and linking the RCA analysis ID, baseline run ID, baseline archive digest, `browser_selection` receipt SHA-256, and pinned policies (`collection_health` findings record `not_applicable`).

### What is judged

Only qualified final main-frame navigation observations enter nearest-rank p75 cohort evaluation (child frames and `bfcache_restore` lifecycles appear in notes; provisional, censored, unqualified, and unavailable counts appear in `quality`):

| Rule | Category | Produces |
| --- | --- | --- |
| `threshold` | `application_outcome` | `active` with `needs_improvement` (p75 above `good`, or within `good` when baseline status is `regressed`) or `poor` (p75 above `poor`); `suppressed` outside engine/profile applicability; `unscored` when unobserved or lacking qualified final documents. Within `good` and not `regressed`, no finding is emitted. |
| `collection.incomplete` | `collection_health` | `active` when document evidence lost observations or sources. |
| `collection.absent` | `collection_health` | `active` when document evidence was requested and none was retained. |

### Score

Each policy metric's component is computed over the p75 of qualified final observations across all applicable cohorts:

- Scored `100` at or below `good`, `0` at or above `poor`, and linearly interpolated between `good` and `poor`.
- Component contribution is `weight × score / Σ required weights`.
- Overall score bands: `good` (`>= 90`), `needs_improvement` (`50`–`89.99`), `poor` (`< 50`).
- Overall score is withheld when any positive-weight metric is missing (`missing_required_metric`) or no document evidence was retained (`no_document_evidence`). When there is no overall score, observed components and coverage are still shown; the remaining metrics are never renormalized.

### Reading results

Read findings via `GET /api/v1/tests/{id}/archive/browser-findings` (`ready`, `pending`, `failed`, or `not_evaluated`), the run report's [Browser area](#the-browser-area-of-a-run-report), or webhooks (`browser_finding` and `browser_finding_resolved`, each listing up to 20 newly active or newly resolved finding keys on pinned-policy transitions).

---

## Journey accounting

Journey accounting evaluates archived action and transaction samples against a `journey_policy` (`GET /api/v1/tests/{id}/archive/journeys`, with optional `?policy=ID&revision=N` override). The result is weighted test-journey risk under a versioned policy. It is never revenue or conversion impact, which would require an authorized external business model.

### Attempt classification and stop censoring

Samples are grouped by unique VUser lifetime token (preventing open-workload arrival or scale-up VUser ID reuse from merging distinct VUsers) and ordered within each 1-based iteration using transaction wall-clock spans (`elapsed_ms`). A `start` boundary opens an attempt, intervening action samples count as steps, and the `success` boundary settles it:

| Outcome | Meaning |
| --- | --- |
| `completed` | The `success` boundary succeeded (prior failed steps inside the attempt still count toward step-risk failures). |
| `failed` | The `success` boundary failed, or the iteration settled on its own after an attempt step failed (counted once per attempt). |
| `aborted` | The iteration ended on its own, or the journey restarted, without reaching `success` and without a failed step. |
| `censored` | Cut off by run stop, ramp-down/scale-down, execution-goal exhaustion, missing unsettled final-iteration marker (`ends_iteration`), or generator `resource_limit` closure (such as HAR/memory watchdog limits); excluded from risk denominators rather than blamed on the target system. |
| `skipped` | A settled iteration in a group that executed the journey elsewhere never opened an attempt. |

### Indexes and bounds

- **Weighted failure index**: `sum(weight × failed) / sum(weight × eligible)` over `eligible = completed + failed + aborted` (`no_weighted_eligible_attempts` when denominator is zero).
- **Step-risk index** (when `step_risk_enabled: true`): `sum(weight × step_failures) / sum(weight × steps)` over steps of eligible attempts (`no_weighted_steps` when zero).
- **Accounting bounds**: 200,000 tracked VUsers, 10,000 buffered samples per open iteration, 1,000,000 total buffered samples, and a 2,000,000-row / 512 MiB archive scan budget. Exceeding a bound or missing distributed generator sources marks `accounting_incomplete` and withholds both indexes.

---

## Patterns and heatmaps

`GET /api/v1/tests/{id}/archive/browser-interactions` (add `?format=csv` for spreadsheet-safe CSV export) analyzes archived gestures and emits `browser_interaction_patterns.v4` when raw `v4` records are present (`browser_interaction_patterns.v3` for raw `v2`/`v3`, or historical `browser_interaction_patterns.v2` for legacy raw `v1` archives):

- **Pattern eligibility and dispatch-clock grouping (`v3`/`v4`)**: Marks an observation `pattern_eligible` only when it carries a valid `authored_step`, engine-owned logical invocation and attempt binding, and native `dispatch` timestamp whose `(source_generation, document_id, lifecycle_id)` joins the verified document archive (up to 100,000 indexed document tuples; excess tuples report `document_joins_truncated`). Patterns sort by observed native dispatch time rather than post-wait capture time, retain up to 200 patterns from the first 100,000 interactions (`pattern_retained` / `pattern_truncated`), and stream coverage and heatmaps across the full sidecar:
  - `scripted_repetition` / `repeated_gesture`: At least 3 clicks, taps, or checks within a 2-second dispatch window on the same structural step (within 32 CSS px when coordinates exist) and compatible viewport/scroll/layout geometry (`repeated_gesture` only when every gesture carries explicit recorder `interaction_consent`; `scripted_repetition` otherwise).
  - `retry`: Engine-tracked retry attempts sharing the same logical invocation with increasing attempt numbers; retries never merge into repetition patterns even if an intermediate attempt dropped.
  - `dead_interaction` / `unexpected_navigation`: In `v4`, every missed declared page-response outcome (`sync` for `element_visible`/`load`/`domcontentloaded`, `dialog`, `download`, `assertion`, or `navigation`) evaluated against its own monotonic deadline emits a distinct pattern ID (`unexpected_navigation` when the page navigated away while missing an expected `element_visible` / route outcome; `dead_interaction` otherwise). Canceled or unevaluated outcomes never emit false dead interactions.
- **64×64 viewport heatmaps**: Maps each pointer gesture's first dispatched CSS-pixel coordinate by normalized fractional offsets across dispatch-time geometry onto up to 64 distinct 64×64 grids keyed by sanitized route, `layout_revision`, viewport dimensions, DPR/orientation, verified browser engine and device profile, exact `(scroll_x, scroll_y)`, and geometry population (`native_dispatch` maps never merge with historical maps from `post_action` capture). In `v4`, same-origin child-frame pointer gestures projected via invertible 2D frame chains populate main-frame maps and increment `mapped_via_transform`. Keyboard/form gestures populate per-map role + `label_sha256` tables without coordinates. Gestures excluded by missing context/layout/dispatch, unverified engine/profile (`engine_profile_unknown`), or the 64-map cap (`heatmaps_truncated`) are tallied by exact exclusion reason.

### Observed post-action wait clocks

Raw `v3` (`browser_interaction_evidence_v3`) introduced observed monotonic host post-action wait clocks, and raw `v4` (`browser_interaction_evidence_v4`) expanded them into per-outcome clocks across `sync`, `dialog`, `download`, `assertion`, and `navigation` outcomes. Analysis versions stay distinct from raw wire versions (`browser_interaction_patterns.v3` / `v4` vs. legacy `v2`), and Historical version-1/version-2 records never receive invented clocks—missing wait clocks remain unscored rather than synthesized from wall-clock action durations.

---

## Reports, CLI, MCP, and QA promotion

### Engineer reports

The engineer report profile exports **Browser Findings** (score and up to 20 findings), **Interaction Patterns and Heatmaps** (coverage, up to 20 patterns, and 12 heatmaps), and **Journey Risk** across HTML, PDF, CSV, and DOCX, plus browser baseline sections on projects presenting RCA v2 (`APEXLOAD_RCA_V2_PRESENT_PROJECTS`) and `baseline_browser_document` rows on saved baseline comparisons. Legacy action summaries remain explicitly tagged `metric_basis: legacy_action_summary`.

### CLI and MCP reference

| Task | `apexctl` subcommand | MCP tool |
| --- | --- | --- |
| Live or archived document tuples | `analysis browser-documents --id ID --mode live\|archive` | — |
| Paginated retained resources | `analysis browser-resources --id ID --project P [--limit N] [--cursor C] …` | — |
| Native, synthetic, and replay HARs | `analysis browser-har list --id ID` / `analysis browser-har download --id ID --artifact NAME --out FILE` / `analysis browser-har download --replay SESSION_ID [--evidence] --out FILE` | — |
| Single request HAR entry | `analysis har-entry --run ID --request-id ID` | `run_archive_browser_har_entry` |
| Findings and qualified score | `analysis browser-findings --run ID [--evaluate --project P [--wait]]` | `run_archive_browser_findings` |
| Interaction patterns and heatmaps | `analysis interactions --run ID` | `run_archive_browser_interactions` |
| Journey accounting | `analysis journeys --run ID [--policy ID [--revision N]]` | `run_archive_journeys` |
| Browser and journey policies | `analysis policies list\|get\|save\|delete --project P …` | `analysis_policy_list`, `_get`, `_create`, `_update`, `_delete` |
| Replay saved analytics panel | `analysis replay-panel --id ID [--revision N]` | — |
| Pin policy revisions on run / CI / schedule | `run [--browser-policy ID@REV] [--journey-policy ID@REV]`, `ci run …`, `schedule preview\|create\|update --scenario ID [--browser-policy ID@REV\|project_default] …` | — |

### Promoting browser intelligence support

Release automation records and verifies cohort-scoped `BI-*` support claims (`apexctl qa record-acceptance` and `apexctl qa acceptance --require-supported`) under an atomic database writer fence transactionally pinned to accepted `BE-4` browser-evidence records sharing the exact commit SHA, binary SHA-256, `runtime_sha256`, `capability_sha256`, `cohort_sha256`, and `record_sha256` across engine, profile, platform, and metric estimator (`cohort.json`, ≤ 16 KiB). Local Chromium and WebKit acceptance suites validate golden-page Web Vitals, synthetic hidden/BFCache transitions, child-frame 2D transforms, CDP mobile touch dispatch, and HAR ownership, while real browser-initiated BFCache/hidden-resume qualification, physical mobile-device certification, and reference-hardware browser-density benchmarks remain open.
