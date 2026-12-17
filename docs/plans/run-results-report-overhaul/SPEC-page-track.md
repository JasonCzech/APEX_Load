# Run Results page track — design spec

Status: Delivered. PT1 merged in #510, #511 and #513; PT2 merged in #514 (2026-12-06). The
packages below are the design as approved; "As built" lists where the code differs.
Scope: the on-screen Run Results page (`#/report/<id>`). The export track is in
`SPEC-export-track.md`; findings are in `AUDIT.md`.

Two phases:

- **PT1 — Truth and tidy.** Same cards, correct and consistent numbers, no duplicates. No new
  surfaces.
- **PT2 — Charts where the questions are.** Six question-led sections, each opening with a chart.

## Conventions

- **Design level.** Each work package says what changes, where, the contract as a short shape, edge
  cases, tests by name and assertion, and done-when commands. No function bodies, JSX or test bodies.
- **Paths** are relative to the repository root. Every existing path and symbol was checked in the
  working tree and exists at `origin/main`. New files are marked *(new)*.
- **Tests.** Run only the changed area locally; CI runs the full gates. Dashboard commands run from
  `dashboard/`.
- **Bundle.** *(Superseded 2026-12-06: the owner set the aggregate limits to 15 MiB raw / 5 MiB
  gzip JS and 300 KiB gzip CSS; after PT2 the Test execution route measures 481.1 of 520 KiB.)*
  `RunReportPage` is its own lazy chunk (about 129 KiB gzip) with no route budget, but
  the aggregate JS budget has about 7 KiB gzip of headroom (`dashboard/scripts/check-bundle-budget.mjs`).
  The Test execution route is at its 520 KiB limit and must not grow: do not add imports to
  `exportableChartUtils.ts`, `ExportableChart.tsx` or `runReport/executionPresentation.ts`, which
  are on its static graph. PT1 is expected to be neutral or slightly negative. PT2 adds an estimated
  12–18 KiB gzip in total and needs either an offset or a dated recalibration of the aggregate
  limit. New PT2 charts go in one new lazy chunk, `runReport/charts/` *(new)*, loaded from
  `RunReportPage`.
- **PR #504 (metric SLAs)** touches `runReport/TransactionSlaScoreboard.tsx`, `ReportComposer.tsx`,
  `TestExecutionArchive.tsx`, the baseline comparison detail and the verdict code. Packages marked
  **after #504** must be built on a branch that contains it.
- **Go routes.** A new route needs its entry in `pkg/api/route_registry_archive.go`,
  `pkg/api/route_classes.go`, the mux in `pkg/api/server.go`, and `go generate ./pkg/api` for the
  OpenAPI and TypeScript types.

## Work package index

| ID | Title | Layer | Depends on | Delivered |
|---|---|---|---|---|
| PT1.1 | Metric vocabulary | TS | — | #510 |
| PT1.2 | Verdict names the failing criterion | Go + TS | after #504 | #513 |
| PT1.3 | Stage-aware throughput attainment | Go + TS | — | #510 |
| PT1.4 | Mark automatic transactions; script-only totals | Go | — | #510 |
| PT1.5 | Collapse transactions in presentation | TS | PT1.4, after #504 | #513 |
| PT1.6 | One percentile source per metric | Go + TS | — | #510 |
| PT1.7 | One time rule | TS | — | #510 |
| PT1.8 | One SLA status vocabulary | Go + TS | after #504 | #513 |
| PT1.9 | Confidence chip | TS | — | #511 |
| PT1.10 | Slim rail, single entry points | TS | PT1.9 | #513 |
| PT1.11 | One ranked findings list | TS | PT1.2, PT1.3 | #513 |
| PT1.12 | One event list; useful exemplar order | TS + Go | after #504 | #511, #513 |
| PT1.13 | View state in the URL | TS | — | #510 |
| PT1.14 | Authoring off the reading surface | TS | after #504 | #513 |
| PT1.15 | Audience lens on the page; commentary follows the population | TS + Go | PT1.14 | #511 |
| PT2.1 | Section skeleton and legacy links | TS | PT1 complete | #514 |
| PT2.2 | Compare bar | TS | PT2.1 | #514 |
| PT2.3 | SLA margin chart | TS | PT1.5, PT1.8 | #514 |
| PT2.4 | Run-shape strip | TS | PT2.1 | #514 |
| PT2.5 | Scalability curve and knee | TS | PT2.1 | #514 |
| PT2.6 | Latency distribution endpoint | Go | — | #514 |
| PT2.7 | Latency distribution and percentile heatmap | TS | PT2.6 | #514 |
| PT2.8 | Scoreboard margin bar and sparkline | TS | PT2.3, after #504 | #514 |
| PT2.9 | Stacked time anatomy | TS | PT2.1 | #514 |
| PT2.10 | Phases over time | TS | PT2.9 | #514 |
| PT2.11 | Connection and payload cards | TS | PT2.9 | #514 |
| PT2.12 | Exemplar scatter | TS | PT1.12 | #514 |
| PT2.13 | Errors section | TS | PT2.1 | #514 |
| PT2.14 | Infrastructure section | TS | PT2.1 | #514 |
| PT2.15 | Insight rules | Go + TS | PT1.3, PT1.4 | #514 |
| PT2.16 | Targets in Setup | Go + TS | — | #514 |

## As built (2026-12-06)

Where the merged code differs from the packages below. The packages are kept as approved so the
reasoning stays readable; this list wins where they disagree.

**PT1**

- PT1.2: the page shows the per-transaction verdict and says when the end-of-run check did not
  flag a breach (README open decision 1). When transaction origins are known, the reason counts
  script transactions only ("2 of 2 transactions exceeded P95 ≤ 800 ms" on CSI 2611, not "3 of 4");
  when only automatic request rows fail, it says so ("No transaction exceeded …, but N automatic
  request rows did"). Unknown origins keep the all-rows wording.
- PT1.3: the pacing target is iterations/s per group shared across its VUsers; the rule judges
  each group and stage against the stage-scaled pace (README decision 5).

**PT2**

- PT2.1: `generator-diagnostics` is now `load-generators` (old id aliased). A focus always opens
  the section that hosts its card, even when the link names another section; in-page navigation
  clears the focus. New focus values: `scalability`, `connection-reuse`. `monitor-evidence`
  resolves to Infrastructure.
- PT2.3: `slaMarginRows` rows carry a `statusLabel`. Latency fails on the raw P95 against the
  limit; the near-limit warning (90%) reads the server's rounded `limit_pct`, as the server does.
  Response-time share rules use required-met against met; warning-only metric SLAs read
  "Missed — warning only".
- PT2.4: the strip computes its own bands for the metric it draws (P95 only when both limits are
  set) and takes no `breachWindows` prop. Bands are **sustained periods**: a rolling median of the
  per-sample value over max(15 s, 1% of the run), merged across gaps shorter than that window.
  At most six band buttons, longest first, plus "and N shorter periods". On CSI 2611, 249
  one-second crossings become 10 periods. Load-level ticks fold one-sample steps into a ramp entry
  ("ramp 1→6 VUsers, 0:02–0:06"); past 24 levels only levels held for 5% of samples count.
- PT2.5: the scalability summary is computed on the server (`RunArchiveReport.scalability`,
  `pkg/api/archive_report_scalability.go`), not in a TS `scalabilityModel.ts`; the chart reads it
  (`charts/scalabilityCurveModel.ts`). Throughput basis is script transactions per stage, falling
  back to `transactions` when groups at different stages share a script name. The SLA crossing
  needs a stage under the limit before it and at least two complete ramp-up stages; otherwise it is
  listed as not evaluated. CSI 2611: crossing at 8 VUsers (871 ms), no knee.
- PT2.6: additions to the contract: `population=script` (withheld with `unavailable_reason` when
  request names were capped at 128 per interval or a rows rebuild was truncated, and returned as
  all transactions when the file has no request rows); `expected_count` and `coverage_pct` from the
  cached report for whole-run scope, omitted on a cache miss; heatmap columns are whole collection
  windows (most common window length); the `group=` rows scan has its own budget and returns
  `incomplete: true` past it.
- PT2.7: hook `getTestArchiveLatencyDistribution` in `hooks/api/useTestApi.ts`. The card follows
  the **timeline's** transaction scope (not the time-anatomy selection), sends `script` when
  transactions are collapsed, mounts once the report has loaded, and states coverage ("Covers 97%
  of the run's 19,523 samples …") when the archive lost interval evidence.
- PT2.8: group rows show the group's own figures; the SLA result and margin stay whole-run and the
  group header says so. Rows in no group sit under "Ungrouped transactions". Sparkline gaps come
  from missing per-transaction throughput, not zeros. Share-rule rows take the share margin.
- PT2.10: the phase tiles remain only when the run has no per-interval phase history. A caption
  above the stacked lane gives the request-weighted run averages (DNS, connect, TLS, TTFB,
  download, no-TTFB); the lane legend reads "interval mean". All section timelines share
  `syncId="metrics"`; hover matches by time and ignores samples more than two sample intervals
  away.
- PT2.12: the exemplars route caps a page at 1,000, so the scatter makes two requests for 2,000.
  The brush uses the events origin and is off when the run has no start time. A 404 reads
  "Exemplars were not captured for this run."
- PT2.13: `errorsState` and the one-line sentence live in `runReport/errorsModel.ts`.
- PT2.14: section timelines use `runReport/SectionTimeline.tsx`. "Observed" means an evidence
  tier with data or imported dashboard panels, on the page and in the server's `sut_unobserved`
  insight alike; a source configured but empty reads "configured but returned no data". The
  caveat waits for the report and the dashboard fetch to settle. **Not done:** per-generator
  series on distributed runs.
- PT2.15: `time_outside_requests` fires for a per-transaction response-time rule only when the
  P95 is also over its threshold. Insights are deduplicated on the raw subject; the not-evaluated
  list is a small disclosure under Findings.
- PT2.16: targets drop malformed authorities rather than risk showing user information (an `@` in
  a path or query never becomes the host; a non-numeric port or a non-IP host containing `:` is
  dropped); zoned IPv6 loses its zone; the 21st and later targets sum into "(other)"; shares use
  largest remainder so they total 100.
- New on the page, not in a package: the page opens on the worst-failing script transaction,
  never an automatic row, unless the address names one (`runReport/defaultTransactionModel.ts`).

**Known gaps**: per-generator infrastructure series; script-only throughput when a warming group
and an active group share a script name.

---

## Phase PT1 — Truth and tidy

### PT1.1 Metric vocabulary

**Goal.** One label, unit and rounding rule per metric, used by every card on the page.

**Where.** New `dashboard/src/components/runReport/metricVocabulary.ts` *(new)*. Callers:
`runReport/runReportModel.ts` (`buildReportKpis`, `formatMs`, `formatPct`),
`runReport/RunReportGroupBreakdown.tsx`, `runReport/TransactionSlaScoreboard.tsx`,
`runReport/timelineGraphModel.ts`, `loadImpactModel.ts` (`LOAD_IMPACT_METRICS`),
`runReport/reportPresentation.ts`.

**Before → after.**

| Quantity | Spellings today | One label | Unit | Rounding |
|---|---|---|---|---|
| Throughput | "Peak TPS (attempts/s)", "TPS delivered / goal", "Rate (/s)", "TPS (/s)", "Actual TPS", "Throughput (TPS)", "TPS", "/s elapsed-run average" | **Throughput**; qualifiers "peak" and "run average" | `/s` | 1 decimal |
| Throughput goal | "Target TPS", "TPS delivered / goal" | **Throughput target** | `/s` | 1 decimal |
| Mean latency | "Avg latency", "Avg (ms)", "Average", "Response Time", "ART", "Average response time" | **Avg response time** | `ms` | integer ≥ 100 ms, else 1 decimal |
| Percentiles | "P95 latency", "P95 (ms)", "P95", "≈ 987" | **P50 / P90 / P95 / P99 response time**; column form "P95 (ms)" | `ms` | as above; "≈" only when the source is approximate (PT1.6) |
| Volume | "Count", "samples", "records", "Volume", "Transactions", "Total tx" | **Count** | — | grouped thousands |
| Error rate | "Error rate", "Error rate (%)", "Error Rate" | **Error rate** | `%` | 2 decimals |
| Load | "Peak VUsers", "Active VUsers", "Load", "VUsers" | **VUsers**; qualifiers "peak", "configured" | — | integer |
| SLA table | "Transaction SLA scoreboard", "SLA scorecard" | **SLA scoreboard** | — | — |

**Contract.** `metricLabel(id, form: 'tile' | 'column' | 'axis' | 'sentence')`, `formatMetric(id, value)`.
The id set is closed. When the export track's generated catalog lands, this file re-exports it.

**Edge cases.** Messaging, LLM and browser cards keep their domain terms; only the eight rows above
are normalised.

**Tests.** `metricVocabulary.test.ts`: every id has all four forms; rounding table.
`runReportVocabulary.test.ts` *(new)*: rendering the Summary and Workload fixtures yields none of
the retired spellings.

**Done when.** `npx vitest run src/components/runReport`; `npm run typecheck`.

### PT1.2 Verdict names the failing criterion

**Goal.** A failed verdict states the limit, how many transactions missed it and the worst one, and
the same fact is the first finding. Fixes audit V1, V3, V4.

**Where.** `pkg/api/report_verdict.go`: `deriveReportVerdict`, `deriveReportFindings`,
`buildSLARollup`. Type `ReportVerdict`. Page: `RunOutcomeSummary.tsx`,
`runReport/ReleaseReadinessSummary.tsx`.

**Before → after.**

| | Before | After |
|---|---|---|
| Explanation | "One or more SLA targets were breached during the run." | "3 of 4 transactions exceeded P95 ≤ 800 ms. Worst: InquireDispatchWorkOrderList at 1,149 ms (44% over)." |
| SLA finding | Emitted only when `Manifest.SLABreached` | Emitted whenever the verdict is Fail for an SLA reason, from the same rollup; listed first |
| Disagreement | Silent | When the rollup fails and `Manifest.SLABreached` is false, the verdict carries a note: "The end-of-run check did not flag a breach; this verdict uses per-transaction results." |

**Contract.** `ReportVerdict` gains `reasons: [{criterion, limit, unit, failed, evaluated, worst: {name, value, over_pct}}]`.
`explanation` is built from `reasons`. Existing fields unchanged.

**Edge cases.** Error-rate failure; dashboard-threshold failure (keeps its existing detail); more
than one failing criterion (one reason each, latency first); manifest details present (still used).

**Tests.** `TestDeriveReportVerdictNamesFailingCriterion`: reason and sentence for a P95 failure.
`TestDeriveReportFindingsLeadWithSLAWhenRollupFails`: first finding is the SLA breach with manifest
flag false. `TestReportVerdictNotesEndOfRunDisagreement`.

**Done when.** `go test ./pkg/api -run 'ReportVerdict|ReportFindings|SLARollup'`;
`npx vitest run src/components/RunOutcomeSummary.test.tsx`.

### PT1.3 Stage-aware throughput attainment

**Goal.** Throughput is judged against what each load stage could deliver. Fixes audit V6.

**Where.** `pkg/api/archive_report.go` (the summary loop that increments
`Overview.ThroughputMissedIntervals`), `pkg/api/report_verdict.go` (`deriveReportFindings`,
`reportConditionalConcerns`), `pkg/api/agent_findings.go`. Type `RunArchiveOverview` in
`pkg/api/archive.go`. Threshold reused from `throughputGap` in `pkg/api/goal_controller.go`.

**Rule.**

1. Per interval and group: `expected = pace × min(1, stage target VUsers ÷ configured VUsers)`,
   using the interval's `load_levels` entry and the group's `target_tps`. Sum across groups.
2. Skip settling intervals: those starting within `max(5 s, 2 × sample window)` of a level change.
3. Aggregate per stage: achieved and expected are means over the stage's remaining intervals.
4. A stage misses when achieved is below 95% of expected.
5. The finding is raised only when at least one stage misses. It names the stages.

**Contract.** `RunArchiveOverview.throughput_attainment: {basis: "stage_scaled_pace", stages: [{group, stage_index, name, expected, achieved, intervals, missed}], missed_stages}`.
`throughput_missed_intervals` stays for compatibility and is no longer used for findings when the
new field is present.

**Edge cases.** Goal or traffic-profile runs keep `goal_attainment` and skip this rule. Runs with
no stages: one stage covering the run. Archives without `load_levels`: field omitted, old behaviour.
The achieved rate must not use the doubled transaction count (PT1.4).

**Open check before coding.** Confirm the unit of the pacing target (requests, iterations or script
transactions per second) and whether pace is divided across VUsers; the scaling in step 1 assumes it is.

**Tests.** `TestThroughputAttainmentScalesTargetByStage`: stepped ramp meeting its scaled pace
raises no finding. `TestThroughputAttainmentSkipsSettlingIntervals`.
`TestThroughputAttainmentNamesMissedStages`. `TestThroughputAttainmentLeavesGoalRunsAlone`.

**Done when.** `go test ./pkg/api -run 'ThroughputAttainment|ReportFindings|AgentFinding'`.

### PT1.4 Mark automatic transactions; script-only totals

**Goal.** The server says which named-transaction rows are automatic per-request rows and provides
whole-run totals without them. Presentation alone cannot do this: percentiles and peak rate of a
subset cannot be derived by subtraction. Supports audit N9.

**Where.** `pkg/api/archive_populations.go` (`archivePopulationAccumulator`, `eventPopulation`),
`pkg/api/archive_report.go` (where `ByTransaction` and `MetricPopulations` are filled), types
`RunArchiveActionStats` and `ArchiveMetricPopulation`.

**Rule.** A transaction-population row is **automatic** when its name equals an action name seen in
the request population of the same run. Every other transaction row is a **script** transaction.

**Contract.**

- `RunArchiveActionStats.origin: "script" | "auto_request"` on `by_transaction` rows.
- `metric_populations["transaction"].script_only`: the usual overview shape (count, errors,
  percentiles with quality, peak and average rate) over script rows only.
- Interval summaries are not rewritten. The timeline's script-only throughput comes from the
  per-transaction series already in each summary point.

**Edge cases.** A script that names a transaction exactly like its request: treated as automatic,
and the run then has no script row for it, so it is shown as a single row (PT1.5). Runs with no
script transactions: `script_only` omitted. Quantile budget: `script_only` uses the same budget
type as the other populations.

**Tests.** `TestTransactionRowsCarryOrigin`. `TestScriptOnlyPopulationExcludesAutomaticRows`:
counts and P95 on a fixture with a wrapper and its request. `TestScriptOnlyOmittedWithoutScriptRows`.

**Done when.** `go test ./pkg/api -run 'TransactionRowsCarryOrigin|ScriptOnly|MetricPopulation'`;
`go generate ./pkg/api`.

### PT1.5 Collapse transactions in presentation

**Goal.** One row per script transaction; a transaction that wraps exactly one request shows that
request nested beneath it; headline tiles count script transactions. Decision: collapse in
presentation.

**Where.** New `runReport/transactionCollapseModel.ts` *(new)*. Callers:
`runReport/groupBreakdownModel.ts` (`groupBreakdown`), `runReport/TransactionSlaScoreboard.tsx`,
`runReport/runReportModel.ts` (`buildReportKpis`), `runReport/reportPresentation.ts`
(`reportPopulationOverview`, `populationLabels`). **After #504.**

**Detection of a one-to-one wrapper** (all must hold, from `report.time_anatomy.transactions[]`):
`requests.length == 1`; no `other_requests`; `decomposition.avg_requests_per_instance` within
1 ± 0.02; `requests[0].presence_pct ≥ 98`. The nested request is `requests[0].action_name`.

**Before → after.**

| | Before | After |
|---|---|---|
| Rows for ICD group | `InquireCollectionData` and `InquireCollectionData_POST_https_…_co` as peers | `InquireCollectionData` with one nested request row |
| Headline count | 63,935 | 31,963 script transactions |
| Peak throughput tile | 83.8 | script-only value from PT1.4 |
| Population label | "Named transactions (63,935 records)" | "Transactions (31,963)"; the dropdown keeps "Requests" and adds "All recorded rows" |
| Long automatic names | Full 76-character name | Method + path tail (`POST …/InquireCollectionData.jws`), full name on hover and in CSV |

**Contract.** `collapseTransactions(report) → {rows: [{name, stats, origin, nested?: {name, stats}}], hiddenAutomatic: string[], basis: 'anatomy' | 'origin-only' | 'none'}`.

**Edge cases.** `time_anatomy` missing or truncated: hide automatic rows by `origin` only, no
nesting, and say so in the table caption. Transactions with several requests: no nesting, automatic
rows stay hidden, request detail remains in Where the time goes. No `origin` field (old archive):
`basis: 'none'`, today's behaviour. SLA result is always the script row's.

**Tests.** `transactionCollapseModel.test.ts`: one-to-one wrapper nests; multi-request does not;
fallback bases. `RunReportKpiScorecard.test.tsx`: tiles use script-only totals.
`TransactionSlaScoreboard.test.tsx`: nested row renders and sorts with its parent.

**Done when.** `npx vitest run src/components/runReport`; `npm run typecheck`.

### PT1.6 One percentile source per metric

**Goal.** A transaction's P95 is the same number in every table. Fixes audit N3, N4.

**Where.** `pkg/api/archive_populations.go` (`archiveGroupBreakdownAccumulator.result`),
`pkg/api/archive_transaction_sla.go`, `pkg/api/report_verdict.go` (`buildSLAComplianceRows`).
Page: `runReport/RunReportGroupBreakdown.tsx`, `runReport/TransactionSlaScoreboard.tsx`.

**Before → after.** Today the group table reads a duration sketch (shown with "≈") and the
scoreboard reads another accumulator, so values differ by 1–4 ms. After: per (population, group,
name) there is one accumulator; both tables read its output and its `percentile_quality`. The SLA
verdict uses the same value that is displayed.

**Contract.** No new fields. `group_breakdown` item percentiles and `by_transaction` /
`sla_rows` percentiles are produced from the same accumulator instance. The "≈" marker is driven
only by `percentile_quality == "approximate"`.

**Edge cases.** Group totals across several names are a separate accumulator by necessity; they
keep their own quality flag. Truncated group breakdown (`group_breakdown_truncated`): rows beyond
the cap fall back to `by_transaction`.

**Tests.** `TestGroupBreakdownAndSLARowsShareQuantiles`: equal P50–P99 for every name in a fixture.
`TestSLAVerdictUsesDisplayedP95`.

**Done when.** `go test ./pkg/api -run 'GroupBreakdown|SLARows|TransactionSLA'`.

### PT1.7 One time rule

**Goal.** One rule for how times appear on the page, written down so the export can follow it.
Fixes the page half of audit N7.

**Where.** `dashboard/src/utils/dateTime.ts` (`formatDateTime`, `formatTimeOfDay`),
`runReport/TimelineTimeRange.tsx`, `runReport/SynchronizedTimeline.tsx`,
`runReport/RunExecutionDetails.tsx`, `runReport/ArchiveExemplarBrowser.tsx`.

**Rule.** Viewer-local time with the zone abbreviation shown once per card header, not per value.
Chart axes show elapsed time from run start by default with a toggle to clock time. Hover and CSV
carry both elapsed and ISO-8601 UTC. The "Exact time range" control already offers "Relative to run
start" and "Clock time (UTC)"; its second option becomes "Clock time (local)" with UTC in the hint.

**Contract.** `reportTime(value, form: 'axis' | 'cell' | 'hover')` in `metricVocabulary.ts`; no
component formats a run time directly.

**Edge cases.** Runs crossing midnight or a DST change: elapsed axis is unaffected; clock axis
shows the date on the first tick after midnight. Imported runs: source times are shown in the
viewer's zone, not the source controller's.

**Tests.** `reportTime.test.ts`: forms, midnight, DST. `SynchronizedTimeline.test.tsx`: default
axis is elapsed.

**Done when.** `npx vitest run src/utils/dateTime.test.ts src/components/runReport`.

### PT1.8 One SLA status vocabulary

**Goal.** The same row reads the same on the page and in the export. Fixes audit N5.

**Where.** `pkg/api/report_verdict.go` (`evaluateSLARow`), `runReport/TransactionSlaScoreboard.tsx`
(the result label function near line 45). **After #504.**

**Before → after.**

| Kind | Export label today | Page label today | One label |
|---|---|---|---|---|
| `pass` | "Pass" | "Pass" | **Pass** |
| `warn` | "Pass — 94% of SLA" | "Warn" | **Pass — near limit (94%)** |
| `fail` | "Fail" / "Fail — error rate" | "Fail" | **Fail** / **Fail — error rate** |
| `na` | "Not evaluated" / "—" | "Not observed" / "No SLA" | **Not observed** (no samples) / **No SLA** (no rule) |

**Contract.** The kind set gains nothing; `na` splits into `not_observed` and `no_sla` so both sides
stop inferring it. Labels live in the vocabulary file; the Go side returns kind plus the percentage.

**Edge cases.** The near-limit threshold stays at 90% of the limit. Metric SLAs from #504 use the
same four labels.

**Tests.** `TestEvaluateSLARowKinds`. `TransactionSlaScoreboard.test.tsx`: label per kind; filter
chips use the same words.

**Done when.** `go test ./pkg/api -run 'EvaluateSLARow|SLACompliance'`;
`npx vitest run src/components/runReport/TransactionSlaScoreboard.test.tsx`.

### PT1.9 Confidence chip

**Goal.** Evidence coverage, telemetry health and run validity appear once, and the missing
percentage is explained. Fixes audit D1.

**Where.** New `runReport/ConfidenceChip.tsx` *(new)*. Removes the repeats in `RunOutcomeSummary.tsx`,
`runReport/RunReportGroupBreakdown.tsx` (facts strip), `runReport/RunReportRightRail.tsx` and the
findings list in `RunReportPage.tsx`.

**Before → after.** Six mentions of "85%" become one chip in the header: "Confidence: Review — 85%
evidence, 1 telemetry warning". Opening it lists each `report.completeness.findings[]` entry with
its penalty ("Telemetry gaps −15"), the telemetry validity findings and the run validity, with one
link to Setup & evidence.

**Contract.** `confidenceSummary(report) → {level: 'high' | 'review' | 'low', scorePct, items: [{label, penaltyPct?, detail, target}]}`.
Levels: high = 100% and no telemetry warning; low = below 70% or run invalid; otherwise review.

**Edge cases.** No archive: chip reads "No evidence". Score present with no findings: the chip
says the breakdown was not recorded. The verdict banner keeps one "evidence limitations" line only
when level is low.

**Tests.** `ConfidenceChip.test.tsx`: levels; items match completeness findings.
`RunReportPage.test.tsx`: the Summary fixture contains the coverage percentage once.

**Done when.** `npx vitest run src/components/runReport src/components/RunReportPage.test.tsx`.

### PT1.10 Slim rail, single entry points

**Goal.** The right rail stops repeating the header. Fixes audit D2–D4, D6, D14.

**Where.** `runReport/RunReportRightRail.tsx`, `RunReportPage.tsx` (toolbar and rail props),
`RunReportPage.css`.

**Before → after.** The "Run summary" card shrinks to a facts strip under the header: reference
and run ID with copy. Acceptance, load, duration, evidence coverage, telemetry health and
continue-on-error leave the rail (header, verdict and Confidence chip hold them). "Export & share"
and "Run notes" leave the rail; the toolbar keeps one of each. "Workload & provenance" leaves the
rail (Setup has it). The rail keeps the selection details and contextual help and is collapsed by
default until something is selected.

**Contract.** Rail props lose the summary fields. The stored keys
`apexload.runReport.rightRailCollapsed` and `apexload.runReport.rightRailTab` keep their meaning; a
missing value now means collapsed.

**Edge cases.** Selecting a row opens the rail and focuses the details, as today. Narrow widths:
the rail is an overlay drawer.

**Tests.** `RunReportRightRail.test.tsx`: no summary rows; opens on selection.
`RunReportPage.test.tsx`: exactly one export button and one notes button.

**Done when.** `npx vitest run src/components/runReport/RunReportRightRail.test.tsx src/components/RunReportPage.test.tsx`.

### PT1.11 One ranked findings list

**Goal.** "Release readiness → Top risks" and "Findings and next steps" become one list, ranked,
each item once. Fixes audit V3, D5.

**Where.** `runReport/ReleaseReadinessSummary.tsx`, the "Findings and next steps" block in
`RunReportPage.tsx`, new `runReport/findingsModel.ts` *(new)*.

**Before → after.** One list titled "Findings". Order: SLA breach (PT1.2), error patterns, stage
throughput misses (PT1.3), time-anatomy headline, evidence and telemetry items, configuration
conflicts. Each item has a severity, one sentence and one jump link. The continue-on-error conflict
appears as one item ("2 groups override the scenario policy"). Evidence coverage is not an item
unless Confidence is low (PT1.9).

**Contract.** `rankFindings(report, annotations) → [{id, severity, sentence, jump: {section, focus}}]`.
Analyst-curated findings, when present, replace generated ones of the same id and keep rank.

**Edge cases.** No findings: one line, "No findings". More than seven: the rest fold under "Show
all". Ids are stable so the report builder can reference them.

**Tests.** `findingsModel.test.ts`: order; de-duplication of the two source lists; curated override.

**Done when.** `npx vitest run src/components/runReport`.

### PT1.12 One event list; useful exemplar order

**Goal.** One list of individual events instead of three, and exemplars that span the run. Fixes
audit D7, D8, N8.

**Where.** `runReport/ArchiveExemplarBrowser.tsx`, `runReport/RunReportDiagnostics.tsx`, the
scoreboard drill-down wiring in `RunReportPage.tsx`, `pkg/api/connection_links.go`
(`handleGetRunArchiveExemplars`), `pkg/api/archive_exemplars.go`. **After #504.**

**Before → after.** "Captured trace exemplars" and "Transaction drill-down" merge into one "Events"
card with a source switch (exemplars / all archived events). Clicking a scoreboard row filters this
card instead of opening a second pane. Default exemplar order becomes slowest first across the
whole run; "errors first" when any exist. The count line reads "50 of N" where N is the same number
the manifest reports for the selected population, with the cap named once.

**Contract.** Exemplar route gains `sort=duration_desc|time` (default `duration_desc`) and
`reason=`. Existing `name`, `group`, `population`, `from`, `to`, `limit`, `offset` unchanged.

**Edge cases.** `capture_truncated`: one caption line. No exemplars: the card opens on archived
events. Time filter from the timeline zoom applies to both sources.

**Tests.** `TestExemplarsSortByDurationAcrossRun`. `ArchiveExemplarBrowser.test.tsx`: default
order; source switch; scoreboard selection filters.

**Done when.** `go test ./pkg/api -run 'Exemplar'`;
`npx vitest run src/components/runReport/ArchiveExemplarBrowser.test.tsx`.

### PT1.13 View state in the URL

**Goal.** Reload and "Copy link" reproduce what the viewer sees. Fixes audit M8. Also the capture
point the report builder needs.

**Where.** `dashboard/src/appRouting.ts` (the `report` view type, parse near line 312, build near
line 606), `RunReportPage.tsx`, `runReport/SynchronizedTimeline.tsx` (`visibleLanes`,
`visibleTransactions`, `selectedOnly`, `zoomState`), `runReport/timelineZoomModel.ts`,
`runReport/TransactionSlaScoreboard.tsx` (sort, filters).

**Contract.** New optional query keys on `#/report/<id>`:

| Key | Meaning | Default (omitted) |
|---|---|---|
| `graphs` | comma-separated timeline graph ids, at most 6 | `vusers,throughput,latency,errors` |
| `tx` | comma-separated transaction names, at most 12 | none |
| `txonly` | `1` = selected transactions only | off |
| `from`, `to` | zoom window, milliseconds from run start | whole run |
| `sort` | scoreboard `key:dir` | `result:desc` |
| `result` | scoreboard result filter | all |
| `stage` | `1` = results by load stage | off |

Components take `viewState` and `onViewStateChange` as optional props; without them they behave as
today. Unknown graph ids and names are dropped silently.

**Edge cases.** Long transaction lists: cap at 12, then at 1,500 characters of URL. Zoom changes
replace history, they do not push. The existing `window` key belongs to root cause and is not reused.

**Tests.** `appRouting.test.ts`: round trip of every key; unknown values dropped.
`SynchronizedTimeline.test.tsx`: `viewState` restores lanes and zoom.
`RunReportPage.test.tsx`: "Copy link" includes the zoom window.

**Done when.** `npx vitest run src/appRouting.test.ts src/components/runReport src/components/RunReportPage.test.tsx`.

### PT1.14 Authoring off the reading surface

**Goal.** Reading the result and writing the assessment are separate. Fixes audit M6. Interim home
until the report builder exists.

**Where.** `runReport/RunReportVerdictBanner.tsx`, `RunAnnotations.tsx`, the "Edit commentary &
findings" control in `RunReportPage.tsx`, `ReportComposer.tsx` (opened, not changed). **After #504.**

**Before → after.** The Summary no longer contains the assessment form, the annotations editor or
the commentary block. A "Review & sign-off" button in the header opens a drawer holding the three.
The verdict banner shows the saved analyst assessment read-only beside the computed verdict
("Analyst: Conditional pass — <explanation>"). Timeline annotations are added from the timeline
itself (existing annotation overlay) and listed in the drawer.

**Contract.** No API change. Drawer state is not in the URL.

**Edge cases.** Viewers without edit rights see the read-only line and no button. Unsaved drawer
edits prompt before close, as the composer does today.

**Tests.** `RunReportVerdictBanner.test.tsx`: read-only rendering. `RunReportPage.test.tsx`: no
form controls in the Summary fixture; drawer opens for editors only.

**Done when.** `npx vitest run src/components/runReport/RunReportVerdictBanner.test.tsx src/components/RunReportPage.test.tsx`.

### PT1.15 Audience lens on the page; commentary follows the population

**Goal.** The lens is switchable where it applies, and narrative numbers match the page. Fixes
audit M7, N2.

**Where.** `runReport/RunReportLensSwitcher.tsx` (today rendered only by
`runReport/RunReportExportDialog.tsx`), `RunReportPage.tsx` (`activeLens`),
`pkg/api/handlers_report_annotations.go` (`handleGetReportAnnotations`),
`pkg/api/report_annotations.go` (default narrative), `pkg/api/report_headline.go` (`reportHeadline`).

**Before → after.** The switcher sits in the page header. Executive shows Verdict and Performance
expanded and the rest collapsed; Engineer expands everything; Audit opens on Setup & evidence. It
re-weights; it never hides data. The annotations request carries the page's `population`, and the
generated narrative is computed for that population, so the sentence cannot say 41.9 beside a tile
saying 83.8. A saved (edited) narrative is shown as saved, with its population named.

**Contract.** `GET /api/v1/tests/{id}/report/annotations` accepts `population=` with the same
values as the report route. Stored annotations gain `narrative_population`.

**Edge cases.** Narrative saved under another population: shown with a "written for Requests" tag
rather than regenerated.

**Tests.** `TestDefaultNarrativeUsesRequestedPopulation`. `RunReportAudience.test.tsx`: lens
changes expansion, not content.

**Done when.** `go test ./pkg/api -run 'ReportAnnotations|ReportHeadline'`;
`npx vitest run src/components/runReport/RunReportAudience.test.tsx`.

---

## Phase PT2 — Charts where the questions are

Data availability was checked for each card. "Reaches the page" means the field is in a response
the page already requests.

| Card | Data | Reaches the page today |
|---|---|---|
| SLA margin | `sla_rows`, `transaction_response_time_sla_results` | Yes |
| Run-shape strip | merged summary history (`useExecutionArchiveSummaryHistory`) | Yes |
| Scalability curve | `load_level_summaries` | Yes |
| Latency distribution | `interval_distributions.jsonl` | **No** — raw file only; PT2.6 adds a route |
| Stacked anatomy | `time_anatomy.transactions[].decomposition` | Yes |
| Phases over time | summary history `txDnsMs` … `txDownloadMs` (graph `networkPhases`) | Yes |
| Connection reuse | `time_anatomy.transactions[].requests[].connections` | Yes |
| Payload | `soap_payload_timeline`; generic bytes are not aggregated | SOAP only |
| Exemplar scatter | `/archive/exemplars` | Yes, paged |
| Infrastructure lanes | `/archive/resources` merged history | Yes |
| Insights | several of the above | Computed nowhere today |

### PT2.1 Section skeleton and legacy links

**Goal.** Six sections, each a question: Verdict, Performance, Where time goes, Errors,
Infrastructure, Setup & evidence. Browser stays conditional.

**Where.** `dashboard/src/appRouting.ts` (`REPORT_SECTIONS`, section aliases in the parser),
`RunReportPage.tsx` (area labels, `perfSubView`, `diagSubView`), `runReport/runReportHelpCatalog.ts`.

**Before → after.**

| Old `section` | New section | Notes |
|---|---|---|
| `summary` | `verdict` | |
| `performance` | `performance` | time anatomy and iteration replay move out |
| `diagnostics` | `time` | error patterns go to `errors`, resource and host cards to `infrastructure` |
| — | `errors` | new |
| — | `infrastructure` | new |
| `comparison` | `comparison` | reached from the Compare bar; no tab until a baseline exists |
| `browser` | `browser` | unchanged |
| `evidence`, `execution` | `setup` | sub-view kept |

Old values keep working as aliases, as `workload` and `setup-evidence` do today. The two sub-view
switches are removed. Cards move as listed in `AUDIT.md` section 4.

**Contract.** `ReportSection` gains `verdict`, `time`, `errors`, `infrastructure`, `setup`; old ids
map on parse and are not emitted on build. `ReportFocus` values keep working and resolve to the
card's new section.

**Edge cases.** Links from other pages (`#/report/<id>?section=diagnostics&focus=root-cause`) land
on the card's new home. Tab count: Errors shows a count badge; with zero errors it stays as a tab
that renders the one-line state (PT2.13).

**Tests.** `appRouting.test.ts`: every old section and focus resolves. `RunReportPage.test.tsx`:
each card renders in exactly one section.

**Done when.** `npx vitest run src/appRouting.test.ts src/components/RunReportPage.test.tsx`;
`npm run bundle:check`.

### PT2.2 Compare bar

**Goal.** A baseline is added from any section and overlays the charts there. Fixes audit M9.

**Where.** `RunReportPage.tsx` (the "Comparing with …" strip, `compareId`), the baseline
comparison workspace under `components/baselineComparison/`, `runReport/runReportModel.ts`
(`alignBaselineTimeline`, `buildBaselineOverviewDiff`).

**Before → after.** A slim bar under the header on every section: "Compare with: none · Add
baseline". With a baseline: its name, a qualification chip, "Details" (opens the existing comparison
view) and "Settings" (opens a drawer with load alignment, thresholds and mappings). Charts that
support it draw the baseline as a muted series; the scoreboard adds delta columns. The
Baseline comparison tab is hidden until a baseline is selected.

**Contract.** No API change. The existing `compare` and `comparison_id` URL keys are the state.

**Edge cases.** Up to five baselines remain possible in the detail view; overlays use the first
only and say so. Not-comparable baselines: overlays off, chip explains.

**Tests.** `RunReportPage.test.tsx`: bar present on each section; tab hidden without baseline.
`runReportModel.test.ts`: unchanged alignment behaviour.

**Done when.** `npx vitest run src/components/RunReportPage.test.tsx src/components/runReport/runReportModel.test.ts`.

### PT2.3 SLA margin chart

**Goal.** Verdict opens with measured against limit, per transaction. Fixes audit M3, V1, V2.

**Where.** New `runReport/charts/SlaMarginChart.tsx` *(new)*; data from
`runReport/runReportModel.ts` (`slaRowsForReport`) and the collapse model (PT1.5).

**Design.** One horizontal bar per script transaction, sorted worst first. Bar length is the
measured value as a percentage of its limit; a fixed marker sits at 100%. Colour by PT1.8 kind.
Label: name, measured value, limit, "44% over" or "6% under". Transactions without a rule are
listed beneath as "No SLA". Hand-drawn SVG; no new chart library features.

**Contract.** `slaMarginRows(report, collapsed) → [{name, measured, limit, unit, pctOfLimit, kind}]`.
One row per SLA criterion when a transaction has several (latency, error rate, metric SLAs).

**Edge cases.** More than 12 rows: worst 12 and "show all". Scale caps at 200% with a break mark.
No rules at all: the card states "No acceptance criteria were configured" and is not drawn.

**Tests.** `SlaMarginChart.test.tsx`: order, cap, kinds, no-rule state. `runReportModel.test.ts`:
row derivation.

**Done when.** `npx vitest run src/components/runReport`; `npm run bundle:check`.

### PT2.4 Run-shape strip

**Goal.** One small chart on Verdict that shows the run at a glance: load, P95, the limit and when
it was breached.

**Where.** New `runReport/charts/RunShapeStrip.tsx` *(new)*; data from
`useExecutionArchiveSummaryHistory` via `mergeTimelineHistory`; breach windows from
`buildBreachWindows`; sampling from `runReport/timelineSampling.ts`.

**Design.** Full-width strip about 120 px tall. VUsers as a stepped area on the left axis, P95 as a
line on the right axis, the SLA limit as a horizontal rule, breach windows as shaded bands, level
changes as ticks. No legend toggle, no zoom. Clicking a point opens Performance with that window
(`from`/`to`, PT1.13).

**Contract.** Props `{history, slaMs?, breachWindows, stages}`. At most 300 points after sampling.

**Edge cases.** No history: card omitted. No limit: no rule and no bands. Error-rate-only runs:
the line shows error rate and the title says so.

**Tests.** `RunShapeStrip.test.tsx`: bands match breach windows; click emits the window.

**Done when.** `npx vitest run src/components/runReport`.

### PT2.5 Scalability curve and knee

**Goal.** Throughput and P95 against VUsers, with the point where the system stops scaling. Fixes
audit M2.

**Where.** New `runReport/charts/ScalabilityCurve.tsx` *(new)* and
`runReport/scalabilityModel.ts` *(new)*; data from `report.load_level_summaries`; the existing
`LoadImpactHeatmap.tsx` stays as "View as table". `CapacitySweepPanel.tsx` already serves
capacity-sweep runs and is not changed.

**Design.** X axis: VUsers per load stage. Left axis: throughput. Right axis: P95 with the limit as
a rule. One point per stage (all groups summed for throughput, worst group for P95), per-group
series on demand. Marks: "SLA crossed at N VUsers" and "Knee at N VUsers".

**Knee rule.** With stages ordered by VUsers, the knee is the first stage where marginal throughput
per added VUser falls below 50% of the median marginal throughput of the earlier stages and stays
below it for the next stage. The SLA crossing is the first stage whose P95 exceeds the limit and
after which no later stage returns under it.

**Contract.** `scalability(levels, slaMs?) → {points: [{vusers, throughput, p95, partial}], kneeAt?, slaCrossedAt?}`.

**Edge cases.** Fewer than four stages: no knee, curve still drawn. Stages flagged `partial`:
hollow markers, excluded from the knee. Non-monotonic VUsers (ramp down): only the ramp-up half
feeds the rule. Throughput uses script-only counts (PT1.4).

**Tests.** `scalabilityModel.test.ts`: knee and crossing on a ten-stage fixture; no knee under four
stages; partial excluded.

**Done when.** `npx vitest run src/components/runReport`.

### PT2.6 Latency distribution endpoint

**Goal.** Serve the archived interval distributions in a size the page can draw. Fixes the data
half of audit M1.

**Where.** New `pkg/api/archive_latency_distribution.go` *(new)*; reads the records defined in
`pkg/api/archive_interval_distributions.go` (`IntervalDistributionRecord`,
`IntervalDistributionMetric`); route beside the others in `pkg/api/route_registry_archive.go`.

**Contract.** `GET /api/v1/tests/{id}/archive/latency-distribution?population=&name=&group=&from=&to=&buckets=`
with viewer project access, like `/archive/summaries`. Response:

- `histogram: {edges_ms: [], counts: []}` for the window, log-spaced, at most 60 bins.
- `percentile_curve: [{p, ms}]` at fixed quantiles from P1 to P99.9.
- `heatmap: {time_edges: [], latency_edges_ms: [], counts: [[]]}`, at most 120 time columns × 40 rows.
- `quality`: `digest`, `sketch` or `rows`, and `incomplete` when any source record is.

**Edge cases.** Archive without the file: 404 with the standard "not captured" body. Records with
only scalar percentiles (no digest): histogram and heatmap omitted, percentile curve from the four
scalars, `quality: "scalar"`. Unit is nanoseconds in the file (`digest_unit`); the response is
always milliseconds.

**Tests.** `TestLatencyDistributionMergesDigestsAcrossWindow`. `TestLatencyDistributionBoundsBins`.
`TestLatencyDistributionScalarFallback`. `TestLatencyDistributionRouteRequiresProjectViewer`.

**Done when.** `go test ./pkg/api -run 'LatencyDistribution'`; `go generate ./pkg/api`;
`python3 scripts/check-docs.py`.

### PT2.7 Latency distribution and percentile heatmap

**Goal.** Show how latency is distributed and how that changes over the run. Fixes audit M1.

**Where.** New `runReport/charts/LatencyDistribution.tsx` *(new)*; a hook beside
`getTestArchiveExemplars` in `hooks/api/useTestApi.ts`.

**Design.** Two views in one card. *Distribution*: histogram with P50, P95, P99 and the SLA limit
marked; a switch to the percentile curve. *Over time*: heatmap, time on X, latency on a log Y,
count as colour, P95 line and limit on top. Both follow the page's transaction scope and zoom
window (PT1.13). P99, removed from the Verdict tiles, is read here.

**Contract.** Props `{testId, population, name?, group?, from?, to?, slaMs?}`. Fetches on mount and
when scope changes; cancels stale requests.

**Edge cases.** `quality: "scalar"`: only the percentile curve, with a caption. Loading and 404
states are part of the card, not page errors. Colour scale is perceptually ordered and has a
legend; cell counts are available on hover and in CSV.

**Tests.** `LatencyDistribution.test.tsx`: markers at the right bins; scalar fallback; refetch on
scope change.

**Done when.** `npx vitest run src/components/runReport`; `npm run bundle:check`.

### PT2.8 Scoreboard margin bar and sparkline

**Goal.** The one transaction table carries the trend and the margin inline.

**Where.** `runReport/TransactionSlaScoreboard.tsx`; series from the per-transaction fields the
timeline model already maps in `testExecutionMetricsModel.ts`. **After #504.**

**Before → after.** Two columns are added: a margin bar (same encoding as PT2.3, 80 px) and a
sparkline of average response time over the run (per-transaction percentiles are not archived per
interval, so the sparkline is the average and is labelled as such). Group rows from the old Summary
table appear as collapsible parents. The "Result" column uses PT1.8 labels.

**Contract.** No new data. Sparkline input is at most 60 sampled points per row.

**Edge cases.** More than 50 rows: sparklines render only for visible rows. Rows without a series
(old archives): empty cell, not a flat line.

**Tests.** `TransactionSlaScoreboard.test.tsx`: columns present; group parents collapse; no series
gives an empty cell.

**Done when.** `npx vitest run src/components/runReport/TransactionSlaScoreboard.test.tsx`.

### PT2.9 Stacked time anatomy

**Goal.** Where time goes opens with one bar per transaction split into DNS, connect, TLS, server,
download and time outside requests. Fixes audit D15, I3.

**Where.** New `runReport/charts/TimeAnatomyStack.tsx` *(new)*; data from
`report.time_anatomy.transactions[].decomposition` (`phases`, `non_request_ms`, `overlap_ms`) via
`runReport/timeAnatomyModel.ts`. The existing `TransactionTimeAnatomy.tsx` and
`TailAttributionChart.tsx` follow as the per-transaction detail.

**Design.** Horizontal stacked bars, one per script transaction, sorted by average duration. Fixed
segment order and colours shared with PT2.10. A switch between "average" and "tail vs median"
(the latter from `tail`). Selecting a bar sets the transaction for the detail cards below.

**Contract.** `anatomyStackRows(timeAnatomy, collapsed) → [{name, totalMs, segments: [{phase, ms, pct}], slaStatus}]`.

**Edge cases.** `overlap_ms` above zero (parallel requests): shown as a hatched note, not stacked,
so segments never exceed the total. `unsplit_ms`: its own segment "not split". Truncated anatomy:
caption with the number of omitted transactions. No anatomy: the card falls back to
`network_phases.overall` as a single bar.

**Tests.** `TimeAnatomyStack.test.tsx`: segments sum to the total; overlap handling; fallback.

**Done when.** `npx vitest run src/components/runReport`.

### PT2.10 Phases over time

**Goal.** Show when each phase grew, on the timeline's time axis.

**Where.** `runReport/timelineGraphModel.ts` (graph `networkPhases`, title "Network Timing"),
`runReport/SynchronizedTimeline.tsx`.

**Before → after.** The existing graph is reused, not rebuilt. In Where time goes it renders as a
stacked area by default (today: lines, and only when picked). It shares zoom and hover with the
Performance timeline through the same `syncId`. The Diagnostics "Network phases" tiles are removed;
their four averages become the legend values.

**Contract.** The graph definition gains `stacked: true` and a `defaultIn: ['time']` hint; lane
rendering honours `stacked`.

**Edge cases.** "No TTFB (unsplit)" stacks last. Intervals without phase data are gaps, not zeros.

**Tests.** `timelineGraphModel.test.ts`: definition. `SynchronizedTimeline.test.tsx`: stacked lane
renders areas and shares zoom.

**Done when.** `npx vitest run src/components/runReport`.

### PT2.11 Connection and payload cards

**Goal.** Say how many requests paid for a new connection and how big the messages were. Fixes
audit I1 and replaces the SOAP payload table.

**Where.** New `runReport/charts/ConnectionCard.tsx` and `PayloadCard.tsx` *(new)*; data from
`report.time_anatomy.transactions[].requests[].connections` (`new`, `reused`, `unknown`,
`reuse_pct`), `report.network_phases` (version mix), `report.soap_payload_timeline`.

**Design.** *Connection*: reuse percentage as one number with a split bar (new / reused /
unknown), the mean connect + TLS cost per new connection, the share of request time that cost
represents, and the HTTP version mix. *Payload*: request and response size over time as two lines,
envelope overhead as a third for SOAP.

**Contract.** `connectionSummary(timeAnatomy, networkPhases) → {newCount, reusedCount, unknownCount, reusePct?, setupMs, setupSharePct}`.

**Edge cases.** All `unknown`: the card says reuse was not recorded. Non-SOAP runs: the payload
card is omitted until generic byte aggregates exist (not in this track). Constant payload: the
card collapses to one sentence ("Request 1.70 KB, response 1.01 KB, constant").

**Tests.** `ConnectionCard.test.tsx`: zero reuse, full reuse, unknown. `PayloadCard.test.tsx`:
constant collapse.

**Done when.** `npx vitest run src/components/runReport`.

### PT2.12 Exemplar scatter

**Goal.** Individual slow and failed samples plotted over the run; click one to inspect it.
Replaces the first-50 table as the way in. Fixes audit D8.

**Where.** New `runReport/charts/ExemplarScatter.tsx` *(new)*; data from `/archive/exemplars`
through `getTestArchiveExemplars`; selection handled by the existing `onInspectExemplar` path of
`runReport/ArchiveExemplarBrowser.tsx`.

**Design.** Time on X (shared zoom), duration on a log Y, the SLA limit as a rule. Marker shape by
reason (slowest, error, near median), colour by transaction when no more than six are in scope.
Brushing a region filters the event list beneath (PT1.12).

**Contract.** Requests up to 2,000 exemplars for the current scope with `sort=duration_desc`.
Props `{testId, population, name?, from?, to?, slaMs?, onInspect}`.

**Edge cases.** More than 2,000 in scope: the plot shows the slowest 2,000 and says so. Capture
truncated: caption. Keyboard: points are reachable in duration order from the list, not from the SVG.

**Tests.** `ExemplarScatter.test.tsx`: click calls inspect with the trace id; brush emits a window;
cap caption.

**Done when.** `npx vitest run src/components/runReport`.

### PT2.13 Errors section

**Goal.** One place for what broke, which reduces to a line when nothing did. Fixes audit M10.

**Where.** New section in `RunReportPage.tsx`; existing "Error patterns" card from
`runReport/RunReportDiagnostics.tsx`; timeline graphs `errors` and `errorTypes` from
`runReport/timelineGraphModel.ts`; SOAP fault breakdowns from the protocol disclosures.

**Design.** Opens with error rate by class over time (graph `errorTypes`, stacked), limit as a
rule. Then error patterns, SOAP faults by code and category, and the event list filtered to
errors.

**Collapse rule.** When total errors are zero in every population and there are no error patterns,
the section renders one line: "No errors in 31,972 requests and 31,963 transactions." No charts, no
empty tables. The tab badge shows 0.

**Contract.** `errorsState(report) → 'none' | 'present'`.

**Edge cases.** Errors only in the request population: section is `present`. Errors present but no
patterns captured: chart and a caption explaining patterns were not grouped.

**Tests.** `RunReportPage.test.tsx`: zero-error fixture renders the single line; error fixture
renders chart and patterns once.

**Done when.** `npx vitest run src/components/RunReportPage.test.tsx`.

### PT2.14 Infrastructure section

**Goal.** Answer whether the harness or the system was the limit, and say when the system was not
observed. Fixes audit D15, M4, I4.

**Where.** New section in `RunReportPage.tsx`; a second `SynchronizedTimeline` instance with a
different default lane set; graph ids `cpu`, `memory`, `network`, `disk`, `gc`, `cpuPressure` from
`runReport/timelineGraphModel.ts`; imported dashboard panels (`runReport/ImportedDashboardPanels.tsx`);
host cards from `runReport/RunReportDiagnostics.tsx`.

**Design.** Two bands. *Load generators*: CPU, memory and network lanes on the run's time axis,
with VUsers as a faint backdrop and peak markers replacing the "Resource peaks" tiles. *System
under test*: imported dashboards and monitor panels when present. When none are present, a plain
caveat card: "No server-side monitoring was attached. Server resources were not observed in this
run." with a link to monitoring setup.

**Contract.** `SynchronizedTimeline` gains `defaultGraphs` and `syncId` props (defaults keep current
behaviour). The two timelines share zoom through the URL window (PT1.13).

**Edge cases.** Distributed runs: one series per generator up to six, then min/mean/max. Runs with
no resource samples: the band says so.

**Tests.** `SynchronizedTimeline.test.tsx`: `defaultGraphs` honoured. `RunReportPage.test.tsx`:
caveat appears only without monitor evidence.

**Done when.** `npx vitest run src/components/runReport src/components/RunReportPage.test.tsx`.

### PT2.15 Insight rules

**Goal.** The page states what the data shows (audit section 2.4) as findings with numbers,
computed once on the server so the export can reuse them.

**Where.** New `pkg/api/report_insights.go` *(new)*, called from `buildRunArchiveReport` in
`pkg/api/archive_report.go`; consumed by `runReport/findingsModel.ts` (PT1.11).

**Contract.** `RunArchiveReport.insights: [{id, severity, sentence, evidence: {…numbers}, jump}]`.
Deterministic; no text generation.

**Rules.**

| Id | Fires when | Severity |
|---|---|---|
| `connection_reuse_low` | reuse known, below 50%, and connect + TLS is at least 15% of mean request time | minor; major at 0% with share ≥ 25% |
| `time_outside_requests` | for a transaction failing its SLA, request-level P95 is within the limit, or non-request time is at least 20% of mean duration | major |
| `generator_memory_growth` | generator process memory at the last stage is at least 3× the first stage and at least 512 MB higher | minor |
| `scalability_knee` | PT2.5 finds a knee below the peak stage | info |
| `sla_crossed_at_load` | PT2.5 finds an SLA crossing | major |
| `server_share_high` | server time is at least 60% of mean request time | info |
| `sut_unobserved` | no monitor evidence and no imported panels | info |

**Edge cases.** Each rule needs its inputs; a missing input means the rule does not fire and is
listed under `insights_not_evaluated` with the reason. `generator_memory_growth` states the
observation only; it does not claim a cause.

**Tests.** One per rule: `TestInsightConnectionReuseLow`, `TestInsightTimeOutsideRequests`,
`TestInsightGeneratorMemoryGrowth`, `TestInsightScalabilityKnee`, `TestInsightSLACrossedAtLoad`,
`TestInsightServerShareHigh`, `TestInsightSUTUnobserved`, plus
`TestInsightsNotEvaluatedListsMissingInputs`.

**Done when.** `go test ./pkg/api -run 'Insight'`; `go generate ./pkg/api`;
`npx vitest run src/components/runReport`.

### PT2.16 Targets in Setup

**Goal.** Stop reporting "Environment: Not recorded" when the targets are known. Fixes audit I8.

**Where.** `pkg/api/archive_report_aggregate.go` (where `network_phases.by_dependency` is
assembled), type `RunArchiveReport` in `pkg/api/archive.go`, `runReport/RunExecutionDetails.tsx`.

**Before → after.** Setup gains a "Targets" card listing each host and port the run called, the
protocol, request count and share. The header shows the first target when the run has no named
environment ("Target: csi-perf-t3.test.att.com:38443").

**Contract.** `RunArchiveReport.targets: [{host, port, protocol, requests, share_pct}]`, at most 20,
derived from dependency targets with the operation suffix removed.

**Edge cases.** Secret-store values never appear; hosts are taken from recorded request targets,
which the archive already holds in clear. More than 20: the rest summed as "other".

**Tests.** `TestReportTargetsDerivedFromDependencies`. `RunExecutionDetails.test.tsx`: card renders;
header fallback.

**Done when.** `go test ./pkg/api -run 'ReportTargets'`;
`npx vitest run src/components/runReport/RunExecutionDetails.test.tsx`.

---

## Order of delivery

1. PT1.1, PT1.7, PT1.13 (no dependencies; safe before #504).
2. PT1.3, PT1.4, PT1.6 (server; independent of the dashboard files #504 touches).
3. After #504: PT1.2, PT1.8, PT1.5, PT1.12.
4. PT1.9, PT1.10, PT1.11, PT1.14, PT1.15.
5. PT2.1, then PT2.2, PT2.4, PT2.5, PT2.9, PT2.13, PT2.14 in any order.
6. PT2.6 then PT2.7; PT2.3 then PT2.8; PT2.10, PT2.11, PT2.12.
7. PT2.15 and PT2.16 at any point after PT1.4.

## Decisions needed beyond the plan's list

1. Aggregate JS budget: PT2's charts need room as well as the report builder.
2. PT1.3: the unit of the pacing target and whether scaling pace by stage VUsers is the intended
   reading.
3. PT1.2: when the end-of-run check and the per-transaction results disagree, which is the official
   verdict.
4. PT1.5: the default population becomes script transactions; "Named transactions" as it exists
   today is renamed "All recorded rows".
5. PT1.7: viewer-local time on the page (export timezone is plan decision 3).
