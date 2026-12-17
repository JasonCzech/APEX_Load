# Run Results and Export report — audit

Status: audit of the behaviour shipped before the overhaul, 2026-12-05. The page track that answers
it (PT1, PT2) is on main as of 2026-12-06; the export findings (section 5) are still open.

## Corrections found during implementation

Three findings below were wrong or incomplete. They are marked where they appear.

1. **Throughput below target is real, not a stepped-ramp false alarm (V6).** The pacing target
   `config.pacing.tps` is completed iterations per second per group, shared across the group's
   VUsers. Judged per group and stage against the stage-scaled pace (PT1.3), 18 of 20
   group-stages miss. At full load ICD delivered 20.1 of 25 iterations/s and IDWOL 13.0 of 25.
   The defect was the per-interval tally, not the conclusion.
2. **There is no knee (I6, table 3.1).** The plateau "51.5 → 51.4 between 16 and 18 VUsers" used
   the archived interval TPS, which counts each request twice (N9). With script transactions only,
   throughput rises at every stage: 3.9, 7.6, 11.6, 14.7, 17.6, 21.1, 25.2, 27.1, 27.4, 31.5 /s at
   2…20 VUsers. The 16→18 step is small (+0.3 /s) but is followed by +4.1 /s. The P95 crossing
   stands, at a different stage: on the worst group's P95 per stage it is first over 800 ms at 4
   VUsers (820 ms), back under at 6 (757 ms), and over for good from 8 VUsers (871 ms).
3. **`interval_distributions.jsonl` is not complete (M1).** It holds 1,737 intervals for a 1,799 s
   run; 56 windows were never stored (lost telemetry windows) and no record is marked
   incomplete. The distribution therefore covers about 97% of the samples the report counts
   (InquireCollectionData: 18,946 of 19,523; its P95 from the distribution is 788 ms against the
   report's 818 ms). The latency distribution route now reports `coverage_pct`.
Companion documents: `SPEC-page-track.md`, `SPEC-export-track.md`.

Run audited: **CSI 2611**, imported as `LOC-RUN-20261128-002` (source run `LOC-RUN-20261128-001`,
2 SOAP groups, 20 VUsers, 10-level stepped ramp, 30 minutes, P95 goal 800 ms, error goal 1%).

## 1. How the audit was done

Three independent sources. Every finding below names the one it rests on.

| Source | What it is | Tag used below |
|---|---|---|
| Live UI | The local controller on `127.0.0.1:8080` already held the run. All five visible tabs of `#/report/<id>`, the export dialog, the HTML preview (Executive) and the composer edit view were read as rendered. | **UI** |
| Code map | `dashboard/src/components/RunReportPage.tsx` and `runReport/*` for the page; `pkg/api/report_sections.go`, `report_verdict.go`, `archive_report.go`, `report_annotations.go` for the export. Working tree at `fe08a7705`, 17 commits behind `origin/main`; none of the 17 touch these files except rebuilt bundles and one line of `pkg/api/archive.go`. | **Code** |
| Dataset | `CSI-2611-dataset.zip`: 95,907 transaction records, 1,737 one-second interval summaries, 1,737 resource samples, manifest `apexload.archive.v4`. Statistics were computed directly from `transactions.jsonl` and `interval_summaries.jsonl`. | **Data** |

Limits: only the Executive export was rendered. Engineer and Audit section lists come from the code
map. The Browser tab does not appear for this run (no browser evidence) and was mapped from code only.

Screenshots: [Summary](screenshots/01-summary.jpg) ·
[Workload timeline](screenshots/02-workload-timeline.jpg) ·
[Load impact](screenshots/03-workload-load-impact.jpg) ·
[Diagnostics](screenshots/04-diagnostics.jpg) ·
[Setup](screenshots/05-setup.jpg) ·
[Export dialog](screenshots/06-export-dialog.jpg) ·
[Export preview](screenshots/07-export-preview.jpg)

## 2. Findings

### 2.1 The verdict does not explain itself

| # | Finding | Source |
|---|---|---|
| V1 | Summary → "Run outcome" → Acceptance assessment says **Fail — "One or more SLA targets were breached during the run."** It does not name the target (P95 ≤ 800 ms), the transactions (3 of 4), or the margin (worst 1,149 ms, 44% over). | UI ([Summary](screenshots/01-summary.jpg)) |
| V2 | The Summary table "Results by group and transaction" has no SLA column and no Result column. The answer is one tab away in "Transaction SLA scoreboard". | UI |
| V3 | "Release readiness → Top risks" lists "Evidence coverage: telemetry gaps" and "Throughput below target". Neither is why the run failed. The SLA breach is not in the list. | UI |
| V4 | Cause of V3: `deriveReportVerdict` fails the run when the per-row SLA rollup has a failed row (`rollup.Failed > 0`), but `deriveReportFindings` emits "SLA target breached" only when `Manifest.SLABreached` is set. This run's manifest has `sla_evaluated: true, sla_breached: false`, so the verdict is Fail and the finding is never created. | Code (`pkg/api/report_verdict.go:54-59`, `:220-231`) + Data (`manifest.json`) |
| V5 | The same disagreement means the run's own end-of-run evaluation and the report disagree about whether an SLA was breached. Which one is right is not stated anywhere on the page. | Data + Code |
| V6 | "Throughput below target — missed its target in 1,215 intervals; peak gap 100.0% against a 50.0 TPS target" is raised on a stepped ramp where the first levels run 2–12 VUsers. The count is a plain tally of every interval whose gap is ≥ 5% (`throughputGap`), with no knowledge of the load stage. | UI + Code (`pkg/api/archive_report.go:574`, `pkg/api/goal_controller.go:874`) + Data (1,215 of 1,737 intervals flagged) |

**Correction (2026-12-06):** the count was wrong but the conclusion was right. Judged per group and load stage, throughput misses its stage-scaled pace in 18 of 20 group-stages; see "Corrections found during implementation", item 1.

### 2.2 Numbers that disagree with each other

| # | Metric | Values shown | Where | Source |
|---|---|---|---|---|
| N1 | Peak throughput | 83.8 · 41.9 · 58.3 · 35.5 | KPI tile "Peak TPS (attempts/s)" · executive commentary on the same tab · Load impact at 20 VUsers · "Rate (/s)" on the Whole run row | UI |
| N2 | Why 41.9 appears | The stored executive narrative is generated from `reportHeadline(report)` for the default population (Requests / actions); the page was showing Named transactions. The sentence itself says "(Requests / actions · whole run)". | UI + Code (`pkg/api/report_annotations.go:402-419`) |
| N3 | P95 per transaction | 817 vs 818 · 754 vs 756 · 1,147 vs 1,149 · 1,080 vs 1,076 | Summary table (marked "≈", duration sketch) vs SLA scoreboard | UI |
| N4 | P90 per transaction | 642 vs 641 · 605 vs 606 · 987 vs 985 · 930 vs 932 | same two tables | UI |
| N5 | SLA result at 94% of limit | "Warn" vs "Pass — 94% of SLA" | page scoreboard vs export SLA scorecard | UI + Code (`runReport/TransactionSlaScoreboard.tsx:45`, `pkg/api/report_verdict.go:600-603`) |
| N6 | Root cause | "Root-cause analysis is not enabled for this project" vs a ranked hypothesis marked Critical | Diagnostics vs export "Root-cause analysis" | UI |
| N7 | Timestamps | 4:03:20 PM (local) vs 21:03:20 (UTC) | page vs export charts and header | UI + Code (`pkg/api/report_generator.go:652-662`) |
| N8 | Exemplar count | "50 of 8,000 exemplars loaded" vs `exemplar_count: 12000` | Diagnostics vs manifest | UI + Data |

**N9 — double counting (dataset-verified).** Under "Named transactions" every request is counted
twice.

- `transactions.jsonl` holds 95,907 records: 31,972 in population `action` and 63,935 in population
  `transaction`.
- The 63,935 split into 31,972 records carrying a status code and named after the request
  (`InquireCollectionData_POST_https_csi_perf_t3_test_att_com_38443_Services_co`, 19,529;
  `InquireDispatchWorkOrderList_POST_…`, 12,443) and 31,963 records with no status code named after
  the script transaction (`InquireCollectionData`, 19,523; `InquireDispatchWorkOrderList`, 12,440).
- The page therefore shows four "transactions" where the scripts define two, a headline count of
  63,935 against 31,972 requests, and Peak TPS 83.8 against 41.9.
- The interval `tps` field carries the doubled figure (59.1 at 20 VUsers), and that is what the
  50 TPS target is compared with.

**N10 — vocabulary.** The same quantity has many labels (UI + Code):

- Throughput: "Peak TPS (attempts/s)", "TPS delivered / goal", "Rate (/s)", "TPS (/s)", "Actual TPS",
  "Throughput (TPS)", "TPS", "/s elapsed-run average", "Average attempts/s (elapsed run)".
- Latency: "Avg latency", "Avg (ms)", "Average", "Response Time", "ART", "Average response time".
- Volume: "Count", "samples", "records", "Volume", "Transactions", "iterations".
- Error rate: "Error rate", "Error rate (%)", "Error Rate".
- SLA table: "Transaction SLA scoreboard" (page) vs "SLA scorecard" (export).

### 2.3 Duplication

| # | Item | Occurrences | Source |
|---|---|---|---|
| D1 | Evidence coverage 85% | Summary: "Run outcome", "Evidence limitations", "Top risks", facts strip above the table, "Findings and next steps"; right rail; Setup "Completeness score". None says what the missing 15% is. | UI + Code |
| D2 | Acceptance verdict | "Acceptance assessment" (Run outcome), "Acceptance gate" (rail), "Analyst assessment" banner, Release readiness | UI |
| D3 | Duration / elapsed | toolbar line, "Workload completion", rail "Duration" | UI |
| D4 | Peak / configured VUsers | toolbar, KPI tile, facts strip, rail "Load", comparison qualification | UI + Code |
| D5 | Continue-on-error conflict | Setup "Continue on error", Setup "Data quality" (same two sentences), Summary findings, rail | UI |
| D6 | Run identity | page header and right rail repeat name, status, reference, verdict, load, duration on every tab; the rail takes about a quarter of the width | UI ([Workload timeline](screenshots/02-workload-timeline.jpg)) |
| D7 | Per-transaction event list | "Captured trace exemplars", "Transaction drill-down" directly beneath it, and the scoreboard's drill-down pane | UI ([Diagnostics](screenshots/04-diagnostics.jpg)) |
| D8 | Exemplar ordering | The exemplar table loads the first 50 in time order. All 50 fall in the first 25 seconds of a 30-minute run and 47 are tagged "slowest success" of a one-second window. | UI |
| D9 | Iteration replay | Workload & SLAs and Diagnostics → Lookup & forensics | Code |
| D10 | Journey risk | Workload & SLAs and the Browser tab | Code |
| D11 | Browser evidence | Diagnostics disclosure and the Browser tab | Code |
| D12 | Load-stage table | Summary "By load stage" and the rail's load-stage detail | Code |
| D13 | VUsers over time | Setup "Planned and observed load" and the timeline's VUsers lane | UI |
| D14 | Export entry | toolbar "Export report" and rail "Export & share"; "Run notes" up to three times | UI + Code |
| D15 | Network phases and resource peaks | Diagnostics number tiles repeat what the timeline's Network Timing, CPU, Memory, Network and Disk lanes can draw | Code |

### 2.4 What the data knows but the page never says

| # | Fact | Evidence | Status |
|---|---|---|---|
| I1 | **No connection reuse.** `server_telemetry.connection_reused` is false on all 31,972 request records. Mean connect 77.6 ms + TLS 82.4–83.0 ms ≈ 160 ms per request: 39% of the mean ICD request (411.6 ms) and 25% of the mean IDWOL request (634.8 ms). | Data | dataset-verified |
| I2 | **The SLA fail is partly outside the request.** Request-level P95 is 518.7 ms (ICD) and 753.0 ms (IDWOL), both under the 800 ms limit. The transaction rows that fail are 756–818 ms (ICD) and 1,076–1,149 ms (IDWOL). The mean gap between request and transaction is 74–151 ms; at P95 it is 237–396 ms. | Data (request level) + UI (transaction level) | dataset-verified |
| I3 | "Where the time goes" already measures this: for the ICD request transaction, 74% of the tail-vs-median difference is "time outside requests". The Summary does not carry it. | UI | observed |
| I4 | Load generator memory rises from 288 MB at 2 VUsers to 1,821 MB at 20 VUsers; generator CPU from 2.8% to 14.8%. | UI (Load impact) | observed |
| I5 | I4 may explain part of I2: time outside the request is spent in the generator. | — | **hypothesis**, not tested |
| I6 | P95 first exceeds 800 ms at 10 VUsers (859 ms) and stays above it; throughput gains flatten between 16 and 18 VUsers (51.5 → 51.4). **Corrected 2026-12-06:** the flattening came from double-counted TPS; there is no knee, and on the worst group's P95 the limit is crossed for good at 8 VUsers (871 ms). See "Corrections", item 2. | Data | corrected |
| I7 | Server processing is 59% of the mean ICD request (243.1 of 411.6 ms) and 73% of the mean IDWOL request (464.7 of 634.8 ms). | Data | dataset-verified |
| I8 | The export prints "Environment: Not recorded" three times although every record names the target `csi-perf-t3.test.att.com:38443`. | UI + Data | observed |
| I9 | Message detail capture kept 128 items and dropped 31,844 at the item limit. This is the kind of thing "evidence coverage" should explain. | Data (`manifest.json`) | observed |

### 2.5 Missing or under-served

| # | Gap | Source |
|---|---|---|
| M1 | No latency distribution (histogram, percentile curve or heatmap over time). `interval_distributions.jsonl` is archived (1,737 records) but no route serves it to the page; it is reachable only as a raw file. **Note 2026-12-06:** the file lacks 56 windows (about 3% of samples); see "Corrections", item 3. | Data + Code (`pkg/api/route_registry_archive.go`) |
| M2 | No scalability curve (throughput and P95 against VUsers). "Load impact" is a 15-metric × 10-load table of numbers with cell shading ([Load impact](screenshots/03-workload-load-impact.jpg)). | UI |
| M3 | No SLA margin visual: measured value against the limit, per transaction. | UI |
| M4 | Nothing says server-side monitoring was not attached, so the system under test's resources are unobserved. | UI |
| M5 | Per-group series are mapped in the timeline model but no graph uses them. P50–P99 lanes declare a per-transaction filter, but only `tps`, average and error rate exist per transaction. | Code |
| M6 | Authoring controls ("Analyst assessment" form, "Run timeline annotations", "Edit commentary & findings") sit in the middle of the Summary reading surface. | UI |
| M7 | The audience lens is in the URL (`lens=executive`) but the only switch is inside the export dialog (`RunReportLensSwitcher` is rendered only by `RunReportExportDialog`). | UI + Code |
| M8 | Timeline graph choice, zoom window, transaction scope, sub-view, scoreboard sort and filter are component state. They are lost on reload and are not in "Copy link". | Code (`runReport/SynchronizedTimeline.tsx:434-438`, `RunReportPage.tsx:599-600`, `TransactionSlaScoreboard.tsx:167-170`) |
| M9 | The Baseline comparison tab is a full tab of controls and an empty state when no baseline is pinned. | UI |
| M10 | The Errors story has no home. With zero errors the page shows two separate "no error patterns" sentences. | UI |

### 2.6 Graphs

- Charts today: four timeline lanes, six KPI sparklines, the Load impact heatmap and the
  time-anatomy bars, all on Workload & SLAs; one planned-vs-observed chart on Setup. (UI)
- Summary and Diagnostics have none. Network phases and Resource peaks are four number tiles each,
  with 1,737 samples behind them. (UI)
- About 20 timeline graphs exist (`runReport/timelineGraphModel.ts`: CPU, Memory, Network, Disk,
  GC Pause, Network Timing, Network Health, Error Breakdown and more) behind a "Graphs 4 / 6" picker
  on one tab. (Code)

Conclusion: graphs should expand to every section. Each section should open with the one chart that
answers its question.

### 2.7 Export disconnect

| # | Finding | Source |
|---|---|---|
| E1 | Page and export share the `RunArchiveReport` object and nothing else. Export sections are Go templates in a fixed order per audience (`buildRunArchiveReportProfiles`). | Code |
| E2 | Exactly five charts are drawn for the export: throughput, P95, error rate, VUsers, and a bar chart of average response time by action. | UI + Code (`pkg/api/report_charts.go`) |
| E3 | The Executive export opens with "Baseline comparison — No saved baseline comparison selected." | UI ([Export preview](screenshots/07-export-preview.jpg)) |
| E4 | Its longest section is "Telemetry acceptance": loss counters, classified milliseconds, stage percentiles. | UI |
| E5 | "Recommendations" is exported with its placeholder text ("Document recommended follow-up actions, owners…"). | UI |
| E6 | In the export, not on the page: "Average response time by action" bar chart; a ranked root-cause list. | UI |
| E7 | On the page, not in the Executive export: Load impact, Where the time goes, results by group and by stage, network phases, resource peaks, exemplars, Findings and next steps, all of Setup. | UI |
| E8 | Export controls are audience, title, prepared-by, commentary and curated findings. The request carries only `profile`, `comparison_id` and `population`. No section toggle, order, chart choice, time window or transaction filter. The dialog subtitle is fixed: "whole captured run". | UI + Code ([Export dialog](screenshots/06-export-dialog.jpg)) |
| E9 | Three renderers show one report: the page, the composer's edit view (a third layout), and the server HTML. | UI |
| E10 | No saved templates, no PowerPoint, no CLI command for HTML, PDF or Word. | Code |
| E11 | "Full results dataset (ZIP)" sits beside the report formats but is a transfer artifact for another controller, not a report. | UI + Code |

## 3. Dataset facts

All from the dataset unless marked UI. Not recomputed for this document.

### 3.1 By load level (interval summaries, means of one-second intervals)

`TPS` here is the archived interval value, which counts each request twice (N9). Do not read a
knee from this column: see "Corrections found during implementation", item 2.

| Active VUsers | Intervals | TPS | Target TPS | Mean gap | Avg (ms) | P95 (ms) |
|---:|---:|---:|---:|---:|---:|---:|
| 2 | 175 | 7.7 | 50 | 85% | 531 | 697 |
| 4 | 174 | 14.9 | 50 | 70% | 532 | 739 |
| 6 | 180 | 22.9 | 50 | 54% | 521 | 731 |
| 8 | 176 | 28.4 | 50 | 43% | 563 | 789 |
| 10 | 169 | 33.6 | 50 | 33% | 615 | 859 |
| 12 | 175 | 40.4 | 50 | 19% | 596 | 853 |
| 14 | 177 | 48.7 | 50 | 6% | 570 | 809 |
| 16 | 176 | 51.5 | 50 | 6% | 614 | 890 |
| 18 | 166 | 51.4 | 50 | 9% | 706 | 992 |
| 20 | 168 | 59.1 | 50 | 6% | 687 | 987 |

Interval health: 925 healthy, 777 degraded, 35 breached. 1,215 intervals flagged
`throughput_target_missed`.

### 3.2 Request level against transaction level

| Group | Level | Count | Avg (ms) | P50 | P95 | P99 | Max | Source |
|---|---|---:|---:|---:|---:|---:|---:|---|
| 2611+ICD+T3 | Request | 19,529 | 411.6 | 402.9 | 518.7 | 680.6 | 3,500.1 | Data |
| 2611+ICD+T3 | Auto transaction (`…_POST_…`) | 19,529 | 485 | 447 | 756 | 1,145 | 3,589 | UI scoreboard |
| 2611+ICD+T3 | Script transaction `InquireCollectionData` | 19,523 | 501 | 454 | 818 | 1,244 | 3,592 | UI scoreboard |
| 2611+IDWOL | Request | 12,443 | 634.8 | 614.5 | 753.0 | 945.7 | 4,885.2 | Data |
| 2611+IDWOL | Auto transaction (`…_POST_…`) | 12,443 | 761 | 705 | 1,076 | 1,474 | 4,976 | UI scoreboard |
| 2611+IDWOL | Script transaction `InquireDispatchWorkOrderList` | 12,440 | 786 | 723 | 1,149 | 1,609 | 4,978 | UI scoreboard |

All 31,972 requests returned HTTP 200 over HTTP/1.1. No errors in any population.

### 3.3 Request phases (request population)

| Group | DNS | Connect | TLS | TTFB | Server processing | Bytes sent | Bytes received |
|---|---:|---:|---:|---:|---:|---:|---:|
| 2611+ICD+T3 (mean) | 7.9 | 77.7 | 82.4 | 410.9 | 243.1 | 1,680 | 648.6 |
| 2611+ICD+T3 (P95) | 45.9 | 98.4 | 106.2 | 517.3 | 316.9 | 1,680 | 655 |
| 2611+IDWOL (mean) | 9.0 | 77.6 | 83.0 | 633.9 | 464.7 | 1,837 | 1,644.8 |
| 2611+IDWOL (P95) | 53.0 | 98.8 | 105.7 | 750.5 | 545.4 | 1,837 | 1,650 |

Milliseconds except bytes. The Diagnostics tiles show DNS 8.1, Connect 77.6, TLS 82.7, TTFB 498 for
the whole run (UI).

Connection reuse: 0 of 31,972 requests reused a connection.

### 3.4 Load generator by load (UI, Load impact card)

| VUsers | 2 | 4 | 6 | 8 | 10 | 12 | 14 | 16 | 18 | 20 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| Process memory (MB) | 288 | 371 | 445 | 579 | 692 | 695 | 1,094 | 1,284 | 1,576 | 1,821 |
| Process CPU (%) | 2.82 | 5.69 | 7.40 | 7.79 | 8.55 | 10.47 | 12.69 | 14.03 | 13.78 | 14.84 |

Resource peaks shown in Diagnostics: CPU 25.3%, memory 2,143.5 MB, net egress 1,924.8 KB/s,
disk write 96,299.9 KB/s.

## 4. Per-card inventory

Dispositions refer to the new sections in the plan: **Verdict**, **Performance**, **Where time
goes**, **Errors**, **Infrastructure**, **Setup & evidence**, the **Compare bar** and the **Report
builder**.

### 4.1 Page frame

| Card / control | Disposition | Reason |
|---|---|---|
| Toolbar: reference, name, status line | Keep | The one place run identity lives |
| "Export report" (toolbar) | Keep; opens Report builder | Single export entry |
| "Copy link" | Keep | Gains full view state |
| "Run notes" (top bar and toolbar) | Merge into one header button | Shown up to three times today |
| "Metric population" dropdown | Keep; default becomes script transactions | Needed, but the default view double counts (N9) |
| Tab bar | Keep; relabelled to the six sections | Sections become questions |
| Outcome / evidence-availability notices | Keep | Conditional and specific |

### 4.2 Summary

| Card | Disposition | Reason |
|---|---|---|
| "Run outcome" (Execution, Workload completion, Acceptance assessment) | Merge into Verdict banner | One sentence with the failing criterion replaces three boxes |
| "Run outcome" → Evidence coverage, Run validity, "Evidence limitations" | Merge into the Confidence chip | D1 |
| "Release readiness" → Top risks | Merge into Verdict → ranked findings | Two finding lists on one tab |
| "Results by group and transaction" | Move to Performance, merged with the SLA scoreboard | Same rows, second percentile source (N3) |
| "By load stage" view | Move to Performance as "Results by load stage" | Belongs with the scalability curve |
| Facts strip (Peak TPS, Peak VUsers, Evidence coverage) | Drop | Repeats KPI tiles and D1 |
| "Findings and next steps" | Merge into Verdict → ranked findings | Same list as Top risks, different wording |
| Executive commentary + "Edit commentary & findings" | Move to Report builder | Authoring, and stale against the page population (N2) |
| "Analyst assessment" form | Move to Report builder; result shown read-only in the Verdict banner | M6 |
| "Run timeline annotations" | Move to Performance, on the timeline | Annotations are timeline marks |

### 4.3 Workload & SLAs

| Card | Disposition | Reason |
|---|---|---|
| Sub-view switch (All panels / Timeline & load / …) | Drop | Replaced by sections |
| KPI scorecard (6–7 tiles with sparklines) | Move to Verdict as 5 tiles | The headline belongs with the verdict; P99 moves to the distribution card |
| "Synchronized timeline" | Keep; opens Performance | The strongest card on the page |
| Timeline resource lanes (CPU, Memory, Network, Disk, GC…) | Move to Infrastructure, same time axis | Hidden behind the graph picker today |
| "Transaction SLA scoreboard" / "Request / action summary" | Keep; gains group rows, margin bar, sparkline | Becomes the one transaction table |
| Scoreboard drill-down pane | Merge into the single event list in Where time goes | D7 |
| "Load impact" 2D/3D heatmap | Becomes the scalability curve; heatmap kept as its table view | M2 |
| Load impact resource rows | Move to Infrastructure | Harness health, not workload |
| "Where the time goes", "Tail vs median", "Biggest contributors" | Keep; opens Where time goes | Already answers the question |
| "Iteration replay" | Keep once, in Where time goes | D9 |
| "Network profile summary" | Keep in Performance; hidden when there is one profile | One row for this run |
| "SOAP payload trend" table | Becomes the payload card (chart) in Where time goes | A 30-row table of identical values |
| SOAP fault breakdowns | Move to Errors | They are errors |
| "Imported dashboards" | Move to Infrastructure | Server-side panels |
| "Journey risk" | Keep once: Browser tab when present, otherwise Performance | D10 |
| Messaging progress / diagnostics | Keep in Performance | Protocol-conditional |
| LLM panel | Keep in Performance | Protocol-conditional |
| "Project analytics" + create form | Keep at the end of Performance; form moves to a drawer | Authoring form on a reading surface |

### 4.4 Baseline comparison

| Card | Disposition | Reason |
|---|---|---|
| Empty state and baseline picker | Becomes the Compare bar ("Add baseline") | M9 |
| "Comparing with …" strip | Becomes the Compare bar | Same function, always available |
| "Load alignment, thresholds and mappings", group and series mapping | Move to the Compare drawer | Configuration |
| "Regression verdict", "Findings to review", "Comparison evidence" | Keep as the comparison detail, opened from the Compare bar | Real content once a baseline exists |
| "Saved assessments for this run", "Share this assessment" | Keep in the comparison detail | — |

### 4.5 Diagnostics

| Card | Disposition | Reason |
|---|---|---|
| Sub-view switch | Drop | Replaced by sections |
| "Root cause" (hypotheses, largest changes, timeline) | Keep; top hypothesis quoted in Verdict, full card in Where time goes | When disabled it becomes one line with the settings link |
| "Network phases" tiles | Becomes the stacked anatomy and phases-over-time charts | D15 |
| "Resource peaks" tiles | Becomes Infrastructure lanes with peak markers | D15 |
| "HTTP versions" | Merge into the connection card in Where time goes | Belongs with reuse |
| "Load generator UDP", "HTTP/3 preflight" | Move to Infrastructure, collapsed | Generator host facts |
| "Error patterns" | Move to Errors | — |
| "Captured trace exemplars" | Becomes the exemplar scatter | D8 |
| "Transaction drill-down" | Merge with exemplars into one event list under the scatter | D7 |
| "Business key lookup" | Keep; "Find a transaction" in Where time goes, collapsed | Forensic tool |
| "Execution path analysis" | Keep in Where time goes, collapsed | — |
| "Browser evidence" disclosure | Drop | The Browser tab holds it (D11) |
| Iteration replay (lookup copy) | Drop | D9 |

### 4.6 Browser (conditional)

| Card | Disposition | Reason |
|---|---|---|
| Device / engine / group comparison, findings, baseline, interactions, resource inspector | Keep | Not audited live; no browser evidence in this run |
| "Journey risk" | Keep here only | D10 |

### 4.7 Setup & evidence

| Card | Disposition | Reason |
|---|---|---|
| "Planned and observed load" | Keep; opens the section | The plan is the right opener here |
| "Groups and configuration", "Inputs", "Group runtime settings", "Execution events", "Import provenance" | Keep | The audit record |
| "Continue on error" + "Data quality" | Merge into one card | D5 |
| Targets (new) | Add: hosts derived from the records | I8 |
| Live tables panel | Keep | — |
| Telemetry acceptance, stage distributions, telemetry policy | Keep | Audit detail, correctly placed |
| "Completeness score" | Keep; renamed "Evidence coverage" and itemised | Explains the Confidence chip (D1) |
| "Metric populations" | Keep | Explains the population dropdown |
| Monitor and observability evidence | Keep here as evidence; charts also appear in Infrastructure | — |
| "Raw evidence downloads" | Keep | — |
| "Archived intervals" table | Keep collapsed | 1,737 rows; the timeline shows it |

### 4.8 Right rail

| Card | Disposition | Reason |
|---|---|---|
| "Run summary" card | Becomes a slim facts strip (reference, run ID) | D2, D3, D4, D6 |
| "Sign off" button | Move to Report builder | Authoring |
| "Export & share" button | Drop | D14 |
| "Run notes" button | Drop | D14 |
| "Workload & provenance" card | Drop | Setup "Groups and configuration" has it |
| Selection details (transaction, stage, exemplar, comparison row, path node) | Keep as a drawer | Useful, on demand |
| "Contextual help" tab | Keep | — |
| Freed space | Hosts the report tray | Plan 2.3 |

### 4.9 Export dialog

| Control | Disposition | Reason |
|---|---|---|
| Audience switcher | Move to the page header and to the builder's template picker | M7 |
| "Navigable HTML", "Print-ready PDF", "Editable Word" | Become outputs of the Report builder | E8 |
| "Data CSV" | Keep; also per block | — |
| "Analysis tables (ZIP)" | Keep under "Data" | — |
| "Full results dataset (ZIP)" + HAR option | Keep under "Data", labelled as a transfer archive | E11 |
| "Publish to Power BI", "Publish to Confluence" | Keep as outputs | — |
| "Preview / edit commentary" | Becomes the Report builder; the composer edit layout is retired | E9 |

## 5. Export against page

Section ids are those in `buildRunArchiveReportProfiles`. Only the Executive rows were checked
against a rendered export; the rest come from the code map.

### 5.1 Executive

| Export section | Where the content lives on the page |
|---|---|
| `baseline_comparison` | Baseline comparison tab |
| `verdict` | Summary → Run outcome |
| `executive_overview` | KPI scorecard (other tab) + executive commentary |
| `graphs` | Four of the timeline's default lanes; the by-action bar chart is **export only** |
| `dashboard_panels` | Workload & SLAs → Imported dashboards |
| `sla_rollup` | Transaction SLA scoreboard, with different result wording (N5) |
| `telemetry_acceptance` | Setup → Telemetry & archive integrity |
| `release_trend` | Summary → Release readiness, in part |
| `risk_summary` | Summary → Release readiness → Top risks |
| `rca` | Diagnostics → Root cause; shown in the export even when the page says it is disabled (N6) |
| `run_context` | Right rail / Run outcome |
| `recommendations` | **Export only** (composer commentary) |
| `signoff` | Summary → Analyst assessment |

### 5.2 Engineer (additions to the above)

| Export section | Where the content lives on the page |
|---|---|
| `technical_overview`, `sla_detail`, `actions` | KPI scorecard, SLA scoreboard, group table |
| `root_cause` | Diagnostics → Root cause |
| `test_setup`, `generator_manifest`, `raw_exports` | Setup & evidence |
| `completeness`, `summary_timeline` | Setup → Completeness score, Archived intervals |
| `errors`, `resources`, `network_phases` | Diagnostics → Error patterns, Resource peaks, Network phases |
| `time_anatomy` | Workload & SLAs → Where the time goes |
| `protocol_diagnostics`, `soap` | Workload & SLAs → Protocol, region, and network breakdowns |
| `llm_performance` | LLM panel |
| `browser`, `browser_findings`, `interaction_map`, `journey_risk` | Browser tab |
| `controller_failover`, `schema_compatibility`, `change_attribution`, `web2_migration` | Not located on the page — treat as export only until checked |

### 5.3 Audit

| Export section | Where the content lives on the page |
|---|---|
| `official_outcome` | Summary → Run outcome |
| `provenance`, `governance` | Setup → Import provenance, runtime settings, in part |
| `telemetry_acceptance`, `completeness` | Setup → Telemetry & archive integrity |
| `audit_identity`, `authorization`, `evidence_tiers`, `artifact_integrity`, `report_authorship` | Not located on the page — treat as export only until checked |

### 5.4 Page cards with no export equivalent in any profile

- Load impact (heatmap and 3D view).
- Results by load stage.
- Captured trace exemplars and the transaction drill-down list.
- Iteration replay.
- The page's own "Findings and next steps" list (the export derives its own).
- Business key lookup and execution path analysis.
- Project analytics panels.
- Planned and observed load chart; Inputs; per-group runtime settings detail.
- Sixteen of the roughly twenty timeline graphs, any zoom window, any transaction overlay, and the
  baseline overlay.

## 6. Open points raised by the audit

1. V5: the manifest says no SLA was breached and the report says Fail. The spec fixes the report's
   internal consistency (verdict and findings from one source); whether the end-of-run evaluation
   should also change is a separate question.
2. N9: collapsing the double count in presentation still needs the server to say which
   transaction rows are automatic and to compute whole-run percentiles without them
   (`SPEC-page-track.md`, PT1.4).
3. V6: the unit of the pacing target (requests, iterations or script transactions per second) must
   be confirmed against the pacing implementation before the stage-aware rule is coded (PT1.3).
4. I5 is a hypothesis. The Infrastructure section makes it visible; it does not prove it.
