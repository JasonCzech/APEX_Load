import type { WorkspaceHelpTopic } from '../ux/WorkspaceCompanionRail'

export type RunReportAreaKey =
  | 'summary'
  | 'performance'
  | 'comparison'
  | 'diagnostics'
  | 'browser'
  | 'setup-evidence'

const AREA_DEFAULT_TOPICS: Record<RunReportAreaKey, WorkspaceHelpTopic> = {
  summary: {
    id: 'area-summary',
    eyebrow: 'Run report · Summary',
    title: 'Acceptance gate, validity, and workload outcome',
    summary:
      'Review the run’s computed SLA verdict alongside evidence completeness, telemetry validity, and analyst sign-off before promoting or comparing a release.',
    points: [
      'Lifecycle completion ("Complete") indicates how execution ended; computed acceptance evaluates SLA thresholds and error budgets independently.',
      'Evidence coverage below 100% or a suspect telemetry stage finding means interval telemetry experienced backpressure or missing samples.',
      'Switch between group/transaction rollups and stepped load stages when evaluating ramp or step-hold capacity runs.',
    ],
    relatedLinks: [
      { label: 'Results catalog', href: '#/results' },
      { label: 'Scenario library', href: '#/tests' },
      { label: 'Release trends', href: '#/dashboard' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open run report guide',
  },
  performance: {
    id: 'area-performance',
    eyebrow: 'Run report · Workload & SLAs',
    title: 'Synchronized timelines, SLA gates, and latency anatomy',
    summary:
      'Correlate throughput, response-time percentiles, error rate, and generator resources across shared time windows, then inspect per-transaction SLA compliance and request waterfalls.',
    points: [
      'Percentiles come from mergeable DurationSketch sketches within 0.5% rank accuracy across distributed load generators.',
      'Click any transaction row in the SLA scoreboard to inspect all percentiles and archived samples in Details, and focus Where the time goes.',
      'Technical request errors are counted in error rate and excluded from response-time SLA compliance percentages.',
    ],
    relatedLinks: [
      { label: 'Results catalog', href: '#/results' },
      { label: 'Script library', href: '#/scripts' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open performance analysis guide',
  },
  comparison: {
    id: 'area-comparison',
    eyebrow: 'Run report · Baseline comparison',
    title: 'Matched-load release comparisons and regression policy',
    summary:
      'Compare up to five pinned baseline runs against the current run over load-aligned stable measurement windows.',
    points: [
      'Stable windows exclude initial warm-up and require matching observed VUser bands within the configured load tolerance.',
      'Latency regression gates require at least 100 successful samples (1,000 for P99) in both runs; missing evidence blocks an automatic pass.',
      'Click any transaction or resource row in the matrix to inspect per-baseline deltas in Details or open the full waterfall diff drawer.',
    ],
    relatedLinks: [
      { label: 'Results catalog', href: '#/results' },
      { label: 'Scenario library', href: '#/tests' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open baseline comparison guide',
  },
  diagnostics: {
    id: 'area-diagnostics',
    eyebrow: 'Run report · Diagnostics',
    title: 'Root-cause hypotheses, exemplars, and event forensics',
    summary:
      'Investigate causal anomalies, W3C trace exemplars, recurring error signatures, and raw transaction events.',
    points: [
      'Captured exemplars retain W3C traceparent IDs for slowest successes, tail spikes, and failures even when full payload capture is bounded.',
      'Click any exemplar, error pattern, or archived event row to inspect trace IDs, APM deep links, and timing phases in Details.',
      'Business-key lookup scans archived artifacts on demand without persisting searched customer or order identifiers.',
    ],
    relatedLinks: [
      { label: 'Monitoring & telemetry', href: '#/monitoring?category=telemetry' },
      { label: 'Project analysis settings', href: '#/settings?setting=analysis' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open diagnostics guide',
  },
  browser: {
    id: 'area-browser',
    eyebrow: 'Run report · Browser',
    title: 'Browser Core Web Vitals and interaction diagnostics',
    summary:
      'Evaluate real-browser LCP, INP, CLS, document navigation timings, and selector self-heal diagnostics.',
    points: [
      'Browser canary VUsers measure end-user rendering alongside protocol-level load generators.',
      'Resource waterfalls synthesize retained browser network timings without inventing uncaptured payloads.',
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open browser diagnostics guide',
  },
  'setup-evidence': {
    id: 'area-setup-evidence',
    eyebrow: 'Run report · Setup & evidence',
    title: 'Immutable run manifest, runtime overrides, and telemetry integrity',
    summary:
      'Audit the exact script revisions, data bindings, effective runtime settings, continue-on-error precedence, and telemetry stage budgets pinned when the run started.',
    points: [
      'Group and script runtime settings follow strict precedence; continue-on-error conflicts highlight where a script override superseded the scenario default.',
      'Telemetry stage distributions separate generator processing, transport, controller fan-out, and opt-in browser render latency.',
      'Archive artifact SHA-256 digests verify that retained JSONL and Parquet files match the sealed run manifest.',
    ],
    relatedLinks: [
      { label: 'Scenario library', href: '#/tests' },
      { label: 'Script library', href: '#/scripts' },
      { label: 'Shared test data', href: '#/shared-assets' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
    docsLabel: 'Open evidence & manifest guide',
  },
}

const FOCUSED_HELP_TOPICS: Record<string, WorkspaceHelpTopic> = {
  population: {
    id: 'population',
    eyebrow: 'Analysis context',
    title: 'Metric population',
    summary:
      'Switch KPIs, group tables, and SLA scoreboards between named business transactions and individual protocol requests/actions.',
    points: [
      'Transactions measure end-to-end business steps wrapping one or more protocol actions: one row per script transaction, with the request of a transaction that sends exactly one shown beneath it.',
      'All recorded rows lists the transaction rows as recorded, automatic per-request rows included.',
      'Requests measure individual HTTP, SOAP, gRPC, messaging, or database operations.',
    ],
  },
  'kpi-scorecard': {
    id: 'kpi-scorecard',
    eyebrow: 'Scorecard',
    title: 'Whole-run KPIs and sparklines',
    summary:
      'Summarizes whole-run response time, error rate, peak throughput, and peak VUsers for the selected metric population.',
    points: [
      'Approximate marks (≈) indicate mergeable sketch percentiles bounded within 0.5% relative error.',
      'When a comparison baseline is active, delta badges show descriptive change relative to the baseline population.',
    ],
  },
  'verdict-override': {
    id: 'verdict-override',
    eyebrow: 'Governance',
    title: 'Analyst sign-off & verdict override',
    summary:
      'Record an explicit release sign-off ("Pass", "Conditional pass", or "Fail") and engineering rationale alongside the automated SLA verdict.',
    points: [
      'Analyst sign-off is shared across Executive, Engineer, and Audit report exports and never erases the computed verdict.',
      'Unsaved sign-off edits are protected by the navigation guard before switching runs or sections.',
    ],
  },
  'group-breakdown': {
    id: 'group-breakdown',
    eyebrow: 'Summary',
    title: 'Results by group and load stage',
    summary:
      'Compare whole-run totals against each workload group or stepped load level to pinpoint which script or concurrency step drove latency or errors.',
  },
  timeline: {
    id: 'timeline',
    eyebrow: 'Time-series',
    title: 'Synchronized timeline',
    summary:
      'Up to six metric lanes share hover cursors, anomaly markers, and zoom windows so throughput shifts, latency spikes, and generator CPU/memory align to the second.',
    points: [
      'Use Time window to bracket steady-state holds or isolate a ramp step.',
      'The time axis shows elapsed time from the run start. Switch it to clock time to read your local time; hover and CSV export carry elapsed time and the UTC timestamp either way.',
      'The graphs, transaction scope and time window you choose are part of the address, so a reload or Copy link shows the same view.',
      'Click any root-cause marker below the lanes to jump directly to its hypothesis in Diagnostics.',
    ],
  },
  'load-impact': {
    id: 'load-impact',
    eyebrow: 'Concurrency scaling',
    title: 'Load impact matrix',
    summary:
      'Buckets interval summaries by active VUser concurrency so you can see where latency, error rate, or resource saturation inflects as load climbs.',
  },
  'sla-scoreboard': {
    id: 'sla-scoreboard',
    eyebrow: 'SLA evaluation',
    title: 'Unified transaction SLA & percentile scoreboard',
    summary:
      'Combines response-time SLA compliance targets and missed percentages with full latency percentiles (Avg, Min, P50, P90, P95, P99, Max) and error rates.',
    points: [
      'Click any transaction name to inspect archived samples in Details and synchronize Where the time goes.',
      'Result reads Pass, Pass — near limit (within 10% of the limit), Fail, Not observed (no samples) or No SLA (no rule); the result filter uses the same words.',
    ],
  },
  'metric-slas': {
    id: 'metric-slas',
    eyebrow: 'SLA evaluation',
    title: 'Metric SLAs',
    summary:
      'Pass/fail limits on route latency and monitored metrics, judged once when the run ended. They never alert or stop a run; a failed metric SLA with severity Fail the run fails the verdict.',
    points: [
      'Each row reads as one sentence, for example "Average route latency at most 100 ms". Expand the series count to see every judged target or source, worst first.',
      'Not evaluated means evidence was missing or too sparse to judge; a fail-severity SLA that was not evaluated makes the verdict inconclusive.',
      'System defaults that nothing in this run declared or reported are listed under the table as not applicable and do not affect the verdict.',
      'Provider-pinned rows are monitoring criteria pinned to a provider source in the scenario.',
    ],
  },
  'time-anatomy': {
    id: 'time-anatomy',
    eyebrow: 'Latency decomposition',
    title: 'Where the time goes',
    summary:
      'Decomposes named transactions into constituent child requests and transport phases (DNS, TCP connect, TLS, server wait, transfer).',
    points: [
      'Tail attribution compares P95-band request means against median-band instances so tail culprits stand out.',
      'Click any child request bar to inspect connection reuse and phase percentiles in Details.',
    ],
  },
  exemplars: {
    id: 'exemplars',
    eyebrow: 'Distributed tracing',
    title: 'Captured W3C trace exemplars',
    summary:
      'Browse representative high-latency, error, and baseline trace samples retained during execution with direct links to configured APM backends.',
  },
  'transaction-drilldown': {
    id: 'transaction-drilldown',
    eyebrow: 'Event forensics',
    title: 'Archived transaction & action drill-down',
    summary:
      'Filter retained JSONL/Parquet execution records by transaction, group, error state, HTTP/SOAP status, duration bounds, or error substring.',
  },
  'continue-on-error': {
    id: 'continue-on-error',
    eyebrow: 'Runtime precedence',
    title: 'Continue-on-error conflicts',
    summary:
      'Highlights groups where a script-level or group-level continue-on-error setting overrode the scenario policy.',
  },
  'telemetry-validity': {
    id: 'telemetry-validity',
    eyebrow: 'Telemetry health',
    title: 'Telemetry stage budgets & render receipts',
    summary:
      'Tracks end-to-end sample age, generator processing, transport, controller fan-out, and opt-in browser render receipts against pinned stage budgets.',
  },
  'business-key-lookup': {
    id: 'business-key-lookup',
    eyebrow: 'Lookup & forensics',
    title: 'Business key correlation',
    summary:
      'Queries archived request payloads and approved Elasticsearch or OpenSearch log sources for specific order, account, or session IDs without persisting searched values.',
    points: [
      'Approve extractions mapped to Elastic/OpenSearch fields under Approved business keys before searching across up to 20 values per query.',
      'Use Replay iteration on any matched request row to inspect the complete VUser waterfall around that execution.',
    ],
  },
  'execution-path-analysis': {
    id: 'execution-path-analysis',
    eyebrow: 'Execution topology',
    title: 'Merged execution path graph',
    summary:
      'Aggregates transaction, action, group, source transaction, and dependency calls across the archived run so throughput, error concentration, and average latency stand out by path.',
    points: [
      'Filter by keyword, node type, or error state, and toggle between Both, Nodes, and Links views.',
      'Select any node or link row to inspect the un-truncated endpoint URI, tail latency percentiles (P95/P99/Max), and connected links in Details.',
    ],
  },
  'browser-evidence': {
    id: 'browser-evidence',
    eyebrow: 'Browser & HAR archive',
    title: 'Browser evidence and retained HARs',
    summary:
      'Reviews browser Core Web Vitals, document lifecycle summaries, retained network resource observations, and synthetic or native HAR downloads.',
    points: [
      'Protocol-only SOAP, HTTP, or gRPC runs still retain a synthetic HAR derived from archived network entries when captured.',
    ],
  },
}

const LOOKUP_FORENSICS_DEFAULT_TOPIC: WorkspaceHelpTopic = {
  id: 'area-diagnostics-lookup',
  eyebrow: 'Run report · Lookup & forensics',
  title: 'Business-key correlation, execution path topology, and retained HARs',
  summary:
    'Trace individual business identifiers across requests and logs, inspect full merged execution paths, and download retained HAR artifacts.',
  points: [
    'Select any row in Graph nodes or Graph links to inspect full un-truncated identifiers, P95/P99 latency, and connected topology in Details.',
    'Business-key values typed for lookup are sent once and never persisted in the URL or database.',
    'Expand Browser evidence to download synthetic or native HARs and inspect retained network resource pages.',
  ],
  relatedLinks: [
    { label: 'Monitoring & telemetry', href: '#/monitoring?category=telemetry' },
    { label: 'Project analysis settings', href: '#/settings?setting=analysis' },
  ],
  docsHref: '#/docs?guide=user-guide&article=results',
  docsLabel: 'Open lookup & forensics guide',
}

export function getRunReportDefaultHelpTopic(area: RunReportAreaKey, subView?: string): WorkspaceHelpTopic {
  if (area === 'diagnostics' && subView === 'lookup') return LOOKUP_FORENSICS_DEFAULT_TOPIC
  return AREA_DEFAULT_TOPICS[area] ?? AREA_DEFAULT_TOPICS.summary
}

export function getRunReportHelpTopic(
  topicId: string | null | undefined,
  area: RunReportAreaKey,
  subView?: string,
): WorkspaceHelpTopic {
  if (!topicId) return getRunReportDefaultHelpTopic(area, subView)
  if (topicId === 'metric-population') return FOCUSED_HELP_TOPICS.population
  return FOCUSED_HELP_TOPICS[topicId] ?? getRunReportDefaultHelpTopic(area, subView)
}
