import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export type DashboardHelpTabKey = 'activity' | 'active' | 'performance' | 'releaseTrend'
export type DashboardHelpAudience = 'admin' | 'user'

export interface DashboardHelpContext {
  tab?: DashboardHelpTabKey
  audience?: DashboardHelpAudience
  loadComparisonNote?: string
}

const DEFAULT_HELP_TOPICS: Record<DashboardHelpTabKey, WorkspaceHelpTopic> = {
  activity: {
    id: 'default-activity',
    eyebrow: 'Recent runs · Overview',
    title: 'Evaluate release readiness & completed runs',
    summary:
      'Review release-level acceptance verdicts alongside recent completed runs. Execution termination status is kept distinct from performance SLA acceptance and archive availability.',
    points: [
      'Filter recent completed runs by name/reference key, time window, termination status, archive readiness, or acceptance outcome.',
      'Click any column header to sort, or select a run row to open its full Report or Command Center view.',
      'Use Snapshot to inspect system health, generator capacity, and quick navigation actions.',
    ],
    relatedLinks: [
      { label: 'Results archive', href: '#/results' },
      { label: 'New run', href: '#/new-test' },
      { label: 'Command Center', href: '#/command-center' },
      { label: 'Monitoring', href: '#/monitoring' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open results guide',
  },
  active: {
    id: 'default-active',
    eyebrow: 'Active & queued · Overview',
    title: 'Track live runs and queued capacity',
    summary:
      'Monitor currently running or paused workloads and any runs waiting in the scheduler queue. Throughput and ART reflect a trailing 10-second window (or latest sample) to match Command Center.',
    points: [
      'Queued and reserved runs appear above active cards with queue position and blocking capacity reason.',
      'Per-group tables show live VUsers, throughput, ART, error rate, and attempt counts for each script group.',
      'Open any live or queued run in Command Center for full generator telemetry and interactive run controls.',
    ],
    relatedLinks: [
      { label: 'Command Center', href: '#/command-center' },
      { label: 'Monitoring', href: '#/monitoring' },
      { label: 'New run', href: '#/new-test' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open execution guide',
  },
  performance: {
    id: 'default-performance',
    eyebrow: 'Load comparison · Overview',
    title: 'Compare latency, throughput & errors by load level',
    summary:
      'Compare runs or pooled release summaries at matched observed active VUsers using interval evidence. Merged DurationSketch percentiles are computed without averaging run percentiles or interpolating gaps.',
    points: [
      'Switch between Transactions (event-level percentiles) and Groups (stored group summaries).',
      'Set optional Measurement windows for steady-state intervals and exploratory limits under Measurement window and analysis limits.',
      'Check Comparison eligibility to verify scenario, script, and environment parity before treating deltas as regressions.',
    ],
    relatedLinks: [
      { label: 'Results archive', href: '#/results' },
      { label: 'Scenario library', href: '#/tests' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open comparison guide',
  },
  releaseTrend: {
    id: 'default-releaseTrend',
    eyebrow: 'Release trend · Overview',
    title: 'Track regression trajectories across release runs',
    summary:
      'Evaluate latency, successful throughput, error rate, and observed peak VUsers chronologically within a release or across two releases against a chosen baseline policy.',
    points: [
      'By default, runs that recorded a comparison baseline evaluate against it; override via Baseline policy.',
      'Configure exploratory percentage latency and percentage-point error thresholds under Regression rules.',
      'Click any run in the evidence table to inspect per-transaction deltas, change attribution, and resource peaks.',
    ],
    relatedLinks: [
      { label: 'Results archive', href: '#/results' },
      { label: 'Scenario library', href: '#/tests' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open release trend guide',
  },
}

export const DASHBOARD_HELP_TOPICS: Record<string, WorkspaceHelpTopic> = {
  'summary-release-quality': {
    id: 'summary-release-quality',
    eyebrow: 'Landing summary',
    title: 'Release quality & evidence coverage',
    summary:
      'Summarizes evaluated acceptance outcomes separately from execution completion so runs that finished execution without passing latency or error criteria are never misread as passing.',
    points: [
      'Shows archive availability across completed runs (including failed and aborted executions), latest report completeness score, and recorded baseline regression status.',
      'When viewing Load comparison or Release trend analysis, this summary collapses into a compact bar you can expand on demand.',
    ],
    relatedLinks: [
      { label: 'Results archive', href: '#/results' },
    ],
  },
  'summary-acceptance': {
    id: 'summary-acceptance',
    eyebrow: 'Landing summary',
    title: 'Acceptance outcomes breakdown',
    summary:
      'Counts completed runs in the active release by evaluated acceptance verdict: Passed, Failed, Inconclusive, Not assessed, and Assessment unavailable.',
    relatedLinks: [
      { label: 'Results archive', href: '#/results' },
    ],
  },
  'summary-needs-attention': {
    id: 'summary-needs-attention',
    eyebrow: 'Triage queue',
    title: 'Needs attention items',
    summary:
      'Surfaces live run error or latency spikes, queued/reserved capacity waits, system health or generator capacity warnings, acceptance failures, release regressions, root-cause findings, and missing archives.',
    points: [
      'Click any item to jump directly to the affected run, root-cause tab, Monitoring page, or filtered evidence view.',
      'Dismissed items are remembered per project, application, and release in browser storage.',
    ],
  },
  'recent-search': {
    id: 'recent-search',
    eyebrow: 'Filter · Recent runs',
    title: 'Find a run',
    summary:
      'Filter completed runs by run name, reference key (e.g. RUN-2505), internal UUID, or primary script name.',
  },
  'recent-period': {
    id: 'recent-period',
    eyebrow: 'Filter · Recent runs',
    title: 'Completion period',
    summary:
      'Limit visible completed runs to the last 24 hours, 7 days, 30 days, 90 days, or all recorded history.',
  },
  'recent-status': {
    id: 'recent-status',
    eyebrow: 'Filter · Recent runs',
    title: 'Execution state filter',
    summary:
      'Filter by how execution ended: Complete, Stopped by operator (deliberate manual stop), Failed, or Aborted.',
    relatedLinks: [
      { label: 'Command Center', href: '#/command-center' },
    ],
  },
  'recent-evidence': {
    id: 'recent-evidence',
    eyebrow: 'Filter · Recent runs',
    title: 'Evidence availability filter',
    summary:
      'Separate runs with finalized compressed archives (required for reports and baseline comparison) from runs whose archive is unavailable.',
  },
  'recent-acceptance': {
    id: 'recent-acceptance',
    eyebrow: 'Filter · Recent runs',
    title: 'Acceptance outcome filter',
    summary:
      'Filter completed runs by SLA/acceptance evaluation state (Pass, Fail, Inconclusive, Not assessed, Unavailable, or Loading).',
  },
  'col-run': {
    id: 'col-run',
    eyebrow: 'Column · Sortable',
    title: 'Run identity, evidence & root cause',
    summary:
      'Displays the run title, reference key, archive status, acceptance verdict, leading root-cause hypothesis (when available), script name, and browser runtime summary.',
  },
  'col-status': {
    id: 'col-status',
    eyebrow: 'Column · Sortable',
    title: 'Execution status',
    summary:
      'Indicates lifecycle termination outcome (Complete, Stopped by operator, Failed, Aborted). Inspect Acceptance in the Run column or open Results to verify SLA pass/fail.',
  },
  'col-vusers': {
    id: 'col-vusers',
    eyebrow: 'Column · Sortable',
    title: 'Configured VUsers',
    summary:
      'Total planned virtual users summed across all load groups configured on the run.',
  },
  'col-duration': {
    id: 'col-duration',
    eyebrow: 'Column · Sortable',
    title: 'Configured duration',
    summary:
      'Configured run duration target (e.g. 15m). Open Results for actual recorded elapsed execution time.',
  },
  'col-archive-records': {
    id: 'col-archive-records',
    eyebrow: 'Column · Sortable',
    title: 'Archive records',
    summary:
      'Number of transaction/event rows finalized inside the run’s compressed result archive (— when no archive is available).',
  },
  'col-date': {
    id: 'col-date',
    eyebrow: 'Column · Sortable',
    title: 'Completion timestamp',
    summary:
      'Recorded end time of the run in local timezone (falling back to start or creation timestamp if end time was not recorded).',
  },
  'active-queue': {
    id: 'active-queue',
    eyebrow: 'Active & queued',
    title: 'Queued & reserved runs',
    summary:
      'Lists runs waiting for scheduler capacity, reservation release, or a scheduled start window. Click Open in Command Center to inspect queue reason or cancel before launch.',
    relatedLinks: [
      { label: 'Command Center', href: '#/command-center' },
      { label: 'Monitoring', href: '#/monitoring' },
    ],
  },
  'active-run-card': {
    id: 'active-run-card',
    eyebrow: 'Active & queued',
    title: 'Live workload summary card',
    summary:
      'Tracks active VUsers, trailing 10-second throughput and ART, run-to-date or window error rate, and the last 60 retained intervals for an active or paused run.',
    callout: 'Once a run sends requests, throughput displays req/s (or TPS for goal-oriented runs) to match Command Center.',
  },
  'active-group-table': {
    id: 'active-group-table',
    eyebrow: 'Active & queued',
    title: 'Per-group live metrics',
    summary:
      'Breaks down active VUsers, trailing-window throughput, last-sample ART, and run-to-date error counts across each script group.',
  },
  'active-aggregate-tps': {
    id: 'active-aggregate-tps',
    eyebrow: 'Active & queued',
    title: 'Aggregate live TPS',
    summary:
      'Timestamp-aligned sum of retained TPS samples across active runs in this scope; legacy clock-only samples align newest intervals.',
  },
  'load-scope': {
    id: 'load-scope',
    eyebrow: 'Load comparison',
    title: 'Comparison scope (Transactions vs Groups)',
    summary:
      'Choose event-level Transactions for DurationSketch latency percentiles and successful-only throughput, or Groups for stored group summaries where percentiles and successful-only throughput are unavailable.',
  },
  'load-population': {
    id: 'load-population',
    eyebrow: 'Load comparison',
    title: 'Metric population',
    summary:
      'Selects the event measurement boundary plotted across all charts and deltas so requests, named transactions, and legacy samples are never mixed.',
    points: [
      'Requests / actions measures protocol-level requests/actions, excluding enclosing named transactions.',
      'Named transactions measures named business transactions, excluding standalone requests.',
      'Charts cover the selected series and runs; the archive selection table below shows whole-run totals across stored populations.',
    ],
  },
  'load-series-key': {
    id: 'load-series-key',
    eyebrow: 'Load comparison',
    title: 'Transaction, action, or group selector',
    summary:
      'Selects which shared transaction, request/action, or script group is extracted across runs for the latency, throughput, and error comparison curves.',
  },
  'load-saved-views': {
    id: 'load-saved-views',
    eyebrow: 'Load comparison',
    title: 'Saved comparison views',
    summary:
      'Stores filter, baseline, candidate, window, and analysis limit presets in this browser. Restoring a view reloads archived evidence under current analysis rules (it is not a frozen report).',
  },
  'load-window-limits': {
    id: 'load-window-limits',
    eyebrow: 'Load comparison',
    title: 'Measurement window & analysis limits',
    summary:
      'Select a known steady-state interval (the view does not infer steady state automatically) and configure exploratory latency, error, throughput, and minimum-duration limits.',
    points: [
      'Only complete recorded intervals are included.',
      'Percentiles merge recorded event distributions; they are never averages of run percentiles.',
      'Exploratory limits never change stored SLA acceptance criteria.',
    ],
  },
  'load-series-view': {
    id: 'load-series-view',
    eyebrow: 'Load comparison',
    title: 'Series view & comparability',
    summary:
      'Switch between Individual runs (to inspect run-to-run variability) and Release summaries (which pool selected repeats into aggregated curves).',
    callout:
      'Same observed load does not establish equivalent arrival rates or workload mix. Differences remain exploratory until provenance is verified, and pooled counts are not statistical confidence intervals.',
  },
  'load-baseline': {
    id: 'load-baseline',
    eyebrow: 'Load comparison',
    title: 'Baseline series',
    summary:
      'Reference run or release plotted in solid blue and used as the denominator/baseline for all Δ latency, Δ throughput, and Δ error comparisons.',
  },
  'load-candidate': {
    id: 'load-candidate',
    eyebrow: 'Load comparison',
    title: 'Candidate series',
    summary:
      'Target run or release plotted in dashed green and evaluated against the Baseline and exploratory analysis limits.',
  },
  'load-metric': {
    id: 'load-metric',
    eyebrow: 'Load comparison',
    title: 'Latency statistic',
    summary:
      'Choose which latency statistic (Mean, P50, P90, P95, or P99 ms) is plotted and compared across observed VUser load levels.',
  },
  'load-outcome': {
    id: 'load-outcome',
    eyebrow: 'Load comparison',
    title: 'Latency attempt outcome',
    summary:
      'Include all attempts, only successful attempts, or only failed attempts when reading event-level latency distributions (falls back to All attempts for group scope).',
  },
  'load-eligibility': {
    id: 'load-eligibility',
    eyebrow: 'Load comparison',
    title: 'Comparison comparability',
    summary:
      'Inspects script versions, scenario definitions, and environment provenance between Baseline and Candidate to report Comparable, Not comparable, or Unverified.',
  },
  'load-charts': {
    id: 'load-charts',
    eyebrow: 'Load comparison',
    title: 'Observed load curves',
    summary:
      'Load uses recorded group concurrency when available, otherwise total active VUsers. Bucketed loads plot at midpoint; missing measurements remain gaps rather than interpolated.',
  },
  'load-limit-summary': {
    id: 'load-limit-summary',
    eyebrow: 'Load comparison',
    title: 'Exploratory candidate limit assessment',
    summary:
      'Identifies the highest measured candidate load level meeting all three exploratory limits for at least the minimum seconds without duration estimation.',
    callout: 'This is not an extrapolated capacity ceiling or stored release acceptance verdict.',
  },
  'load-archive-table': {
    id: 'load-archive-table',
    eyebrow: 'Load comparison',
    title: 'Bucketed deltas & archive selection',
    summary:
      'Displays exact per-bucket deltas, repeat spread ranges in release mode, and checkboxes to include or exclude archived application runs from the comparison.',
  },
  'trend-scope': {
    id: 'trend-scope',
    eyebrow: 'Release trend',
    title: 'Trend scope',
    summary:
      'Inspect sequential runs within the active release or overlay runs from two releases together to compare cross-release progression.',
  },
  'trend-release': {
    id: 'trend-release',
    eyebrow: 'Release trend',
    title: 'Primary release',
    summary:
      'Changes the active release context for the trend series, landing summary, and Snapshot rail.',
  },
  'trend-comparison-release': {
    id: 'trend-comparison-release',
    eyebrow: 'Release trend',
    title: 'Comparison release',
    summary:
      'Second release combined into the chronological timeline when Compare releases mode is active.',
  },
  'trend-population': {
    id: 'trend-population',
    eyebrow: 'Release trend',
    title: 'Trend metric population',
    summary:
      'Selects whether per-run trend metrics read named transactions, requests/actions, or legacy archive summaries.',
  },
  'trend-scenario': {
    id: 'trend-scenario',
    eyebrow: 'Release trend',
    title: 'Scenario filter',
    summary:
      'Isolate runs executed from a single scenario so workload changes between different scenarios do not distort the trend.',
  },
  'trend-transaction': {
    id: 'trend-transaction',
    eyebrow: 'Release trend',
    title: 'Transaction scope',
    summary:
      'Scope response and error deltas to one named transaction or action; runs lacking samples for that transaction are hidden.',
  },
  'trend-metric': {
    id: 'trend-metric',
    eyebrow: 'Release trend',
    title: 'Latency statistic',
    summary:
      'Choose Mean, P50, P90, P95, or P99 latency (ms) for plotting the trend chart, regression evaluation, and per-transaction investigation.',
  },
  'trend-saved-views': {
    id: 'trend-saved-views',
    eyebrow: 'Release trend',
    title: 'Saved trend views',
    summary:
      'Saves trend scope, baseline policy, fixed baseline, and regression thresholds in browser storage without freezing archived data.',
  },
  'trend-baseline-policy': {
    id: 'trend-baseline-policy',
    eyebrow: 'Release trend',
    title: 'Baseline policy',
    summary:
      'Compare each run against the Previous eligible comparable run, a Fixed pinned/selected run, or each run’s own Recorded run baseline.',
  },
  'trend-fixed-baseline': {
    id: 'trend-fixed-baseline',
    eyebrow: 'Release trend',
    title: 'Fixed baseline run',
    summary:
      'Anchors all visible trend deltas to a single chosen archived run when Fixed baseline policy is active.',
  },
  'trend-sort': {
    id: 'trend-sort',
    eyebrow: 'Release trend',
    title: 'Table order',
    summary:
      'Sort the evidence table chronologically by completion time, largest flagged regressions first, or slowest latency first.',
  },
  'trend-regression-rules': {
    id: 'trend-regression-rules',
    eyebrow: 'Release trend',
    title: 'Exploratory regression rules',
    summary:
      'Flags runs whose latency % increase or error percentage-point delta strictly exceeds the configured thresholds. Missing provenance or fewer than 100 samples marks comparisons unverified.',
  },
  'trend-charts': {
    id: 'trend-charts',
    eyebrow: 'Release trend',
    title: 'Release trend trajectory charts',
    summary:
      'Plots latency, successful throughput, errors, and observed peak active VUsers over completion time, marking the latest baseline reference line.',
  },
  'trend-run-detail': {
    id: 'trend-run-detail',
    eyebrow: 'Release trend',
    title: 'Selected run investigation',
    summary:
      'Shows scenario/environment/data revision attribution, process resource peaks, baseline deltas, and per-transaction breakdown for the selected run row.',
  },
  'snapshot-release-selector': {
    id: 'snapshot-release-selector',
    eyebrow: 'Snapshot',
    title: 'Dashboard release selector',
    summary:
      'Switches the active release scope for Release readiness, Recent runs, Active & queued tests, and all release KPIs in Snapshot.',
  },
  'snapshot-latest-result': {
    id: 'snapshot-latest-result',
    eyebrow: 'Snapshot',
    title: 'Latest completed result',
    summary:
      'Shows the most recently finished run in the selected release; click to inspect its run report or Command Center page.',
  },
  'snapshot-failed-runs': {
    id: 'snapshot-failed-runs',
    eyebrow: 'Snapshot',
    title: 'Failed runs',
    summary:
      'Count of completed executions in this release with a FAILED termination status. Click to open Results and review failure or SLA causes.',
  },
  'snapshot-archives': {
    id: 'snapshot-archives',
    eyebrow: 'Snapshot',
    title: 'Archives ready & records',
    summary:
      'Shows how many completed runs in this release have finalized compressed result archives available alongside total archived records.',
  },
  'snapshot-throughput': {
    id: 'snapshot-throughput',
    eyebrow: 'Snapshot',
    title: 'Current live throughput',
    summary:
      'Sum of last-sample throughput (req/s and/or TPS) across all currently running or paused runs in the selected release.',
  },
  'snapshot-live-error': {
    id: 'snapshot-live-error',
    eyebrow: 'Snapshot',
    title: 'Live error rate',
    summary:
      'Average run-to-date error percentage across currently active runs in the selected release (— when no runs are active).',
  },
  'snapshot-api-health': {
    id: 'snapshot-api-health',
    eyebrow: 'Operations activity',
    title: 'Controller API health',
    summary:
      'Reports the controller’s latest /api/v1/system/health probe (polled every 10s while visible). Marks Stale if a probe fails cleanly without masking run history.',
    relatedLinks: [
      { label: 'Monitoring', href: '#/monitoring' },
    ],
  },
  'snapshot-generators': {
    id: 'snapshot-generators',
    eyebrow: 'Operations activity',
    title: 'Load generators ready',
    summary:
      'Effective ready vs configured load generator count reported by controller capacity availability. Click to inspect generator pools on Monitoring.',
    relatedLinks: [
      { label: 'Monitoring', href: '#/monitoring' },
    ],
  },
  'snapshot-pending': {
    id: 'snapshot-pending',
    eyebrow: 'Operations activity',
    title: 'Pending runs & WebSocket clients',
    summary:
      'Pending runs counts queued, reserved, or scheduled runs waiting for capacity; click to open the next waiting run in Command Center.',
  },
  'snapshot-quality-metrics': {
    id: 'snapshot-quality-metrics',
    eyebrow: 'Release quality',
    title: 'Release trend quality rollups',
    summary:
      'Aggregates SLA breaches, average report completeness, peak observed VUsers, telemetry breaches, invalid/suspect runs, and max generator CPU/memory across archived runs in the release.',
    relatedLinks: [
      { label: 'Results archive', href: '#/results' },
    ],
  },
}

export function getDashboardDefaultHelpTopic(
  tab: DashboardHelpTabKey = 'activity',
  audience: DashboardHelpAudience = 'admin',
): WorkspaceHelpTopic {
  const base = DEFAULT_HELP_TOPICS[tab] ?? DEFAULT_HELP_TOPICS.activity
  const modeNote = audience === 'admin'
    ? 'Switch to the Snapshot tab for release KPIs, live generator readiness, and quick operational links.'
    : 'Switch to the Snapshot tab for release quality rollups, completeness scores, and latest verdict.'
  return {
    ...base,
    points: [...(base.points ?? []), modeNote],
  }
}

export function getDashboardHelpTopic(
  topicId?: string | null,
  context?: DashboardHelpContext,
): WorkspaceHelpTopic {
  const fallback = getDashboardDefaultHelpTopic(context?.tab ?? 'activity', context?.audience ?? 'admin')
  if (!topicId) return fallback
  const base = DASHBOARD_HELP_TOPICS[topicId]
  if (!base) return fallback

  if ((topicId === 'load-population' || topicId === 'load-scope') && context?.loadComparisonNote) {
    return {
      ...base,
      callout: `Current selection: ${context.loadComparisonNote}`,
    }
  }
  return base
}
