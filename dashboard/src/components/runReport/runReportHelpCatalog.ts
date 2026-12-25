import type { WorkspaceHelpTopic } from '../ux/WorkspaceCompanionRail'

export type RunReportAreaKey =
  | 'verdict'
  | 'performance'
  | 'time'
  | 'errors'
  | 'infrastructure'
  | 'comparison'
  | 'browser'
  | 'device'
  | 'setup'

const RESULTS_GUIDE = '#/docs?guide=user-guide&article=results'
const REPORT_BUILDER_GUIDE = '#/docs?guide=user-guide&article=report-builder'

const AREA_DEFAULT_TOPICS: Record<RunReportAreaKey, WorkspaceHelpTopic> = {
  verdict: {
    id: 'area-verdict',
    eyebrow: 'Run report · Verdict',
    title: 'Did the run pass, and what matters most',
    summary:
      'Review the run’s computed SLA verdict, the analyst sign-off beside it, and one ranked Findings list before promoting or comparing a release.',
    points: [
      'Lifecycle completion ("Complete") indicates how execution ended; computed acceptance evaluates SLA thresholds and error budgets independently.',
      'SLA margin draws each criterion\'s measured value as a share of its limit, worst first; the run-shape strip shows VUsers, P95 and the limit over the run, and a click opens Performance on that window.',
      'Findings lists each issue once, most important first, with a link to the section that shows it; more than seven fold under Show all. Checks the server could not run are listed under a disclosure.',
      'Confidence in the header summarizes evidence coverage and telemetry health; details for a selected row open in this panel.',
      'Switch between group/transaction rollups and stepped load stages when evaluating ramp or step-hold capacity runs.',
    ],
    relatedLinks: [
      { label: 'Results catalog', href: '#/results' },
      { label: 'Scenario library', href: '#/tests' },
      { label: 'Release trends', href: '#/dashboard' },
    ],
    docsHref: RESULTS_GUIDE,
    docsLabel: 'Open run report guide',
  },
  performance: {
    id: 'area-performance',
    eyebrow: 'Run report · Performance',
    title: 'Synchronized timeline, latency distribution, SLA gates and scalability',
    summary:
      'Correlate throughput, response-time percentiles and error rate across shared time windows, then check per-transaction SLA compliance and how latency changed as load climbed.',
    points: [
      'Percentiles come from mergeable DurationSketch sketches within 0.5% rank accuracy across distributed load generators.',
      'Click any transaction row in the SLA scoreboard to inspect all percentiles and archived samples in Details; the Events card in Where time goes filters to it.',
      'Technical request errors are counted in error rate and excluded from response-time SLA compliance percentages.',
      'The scalability curve plots throughput and P95 per load stage with the knee and the SLA crossing; View as table opens the Load impact heatmap tab.',
    ],
    relatedLinks: [
      { label: 'Results catalog', href: '#/results' },
      { label: 'Script library', href: '#/scripts' },
    ],
    docsHref: RESULTS_GUIDE,
    docsLabel: 'Open performance analysis guide',
  },
  time: {
    id: 'area-time',
    eyebrow: 'Run report · Where time goes',
    title: 'Time anatomy, connections, root cause and events',
    summary:
      'Find where a transaction spends its time: root-cause hypotheses, the request and phase breakdown, iteration replay, and the individual events behind them.',
    points: [
      'The section opens with one stacked bar per transaction; selecting a bar sets the transaction for the detail cards below it.',
      'Connections shows how many requests paid for a new connection and what that cost; Message size draws SOAP payloads over the run.',
      'The exemplar scatter plots individual slow and failed samples: click one to inspect it, drag across the plot to narrow the Events card.',
      'Events is the one list of individual events: switch it between captured trace exemplars and all archived events.',
      'Click any exemplar or archived event row to inspect trace IDs, APM deep links and timing phases in Details.',
      'Business-key lookup scans archived artifacts on demand without persisting searched customer or order identifiers; Replay iteration opens the one iteration replay on this section.',
    ],
    relatedLinks: [
      { label: 'Monitoring & telemetry', href: '#/monitoring?category=telemetry' },
      { label: 'Project analysis settings', href: '#/settings?setting=analysis' },
    ],
    docsHref: RESULTS_GUIDE,
    docsLabel: 'Open diagnostics guide',
  },
  errors: {
    id: 'area-errors',
    eyebrow: 'Run report · Errors',
    title: 'What broke, and how often',
    summary:
      'Error rate by class over time, recurring error signatures across all populations and SOAP faults by code and category, with the events behind them one click away. A run without errors reads one line.',
    points: [
      'The tab’s count is the largest population’s error count; screen readers hear each population’s.',
      'Show failed events opens the Events card in Where time goes on every event with errors.',
    ],
    docsHref: RESULTS_GUIDE,
    docsLabel: 'Open run report guide',
  },
  infrastructure: {
    id: 'area-infrastructure',
    eyebrow: 'Run report · Infrastructure',
    title: 'Load generators and the system under test',
    summary:
      'Whether the harness or the system was the limit: load generator resource peaks and lanes, UDP and HTTP/3 preflight facts, then the system under test’s monitor evidence and imported dashboards.',
    points: [
      'Resource peaks and lanes are the load generators, not the system under test; the lanes share the Performance timeline’s time window.',
      'Imported dashboards show server-side panels for the run’s time window when the project has them.',
      'Without monitor evidence or imported dashboards the section says the system under test was not observed, and links to monitoring setup.',
    ],
    relatedLinks: [
      { label: 'Monitoring & telemetry', href: '#/monitoring?category=telemetry' },
    ],
    docsHref: RESULTS_GUIDE,
    docsLabel: 'Open run report guide',
  },
  comparison: {
    id: 'area-comparison',
    eyebrow: 'Run report · Baseline comparison',
    title: 'Matched-load release comparisons and regression policy',
    summary:
      'Compare up to five pinned baseline runs against the current run over load-aligned stable measurement windows. Open it from Details on the Compare bar.',
    points: [
      'Stable windows exclude initial warm-up and require matching observed VUser bands within the configured load tolerance.',
      'Latency regression gates require at least 100 successful samples (1,000 for P99) in both runs; missing evidence blocks an automatic pass.',
      'Click any transaction or resource row in the matrix to inspect per-baseline deltas in Details or open the full waterfall diff drawer.',
    ],
    relatedLinks: [
      { label: 'Results catalog', href: '#/results' },
      { label: 'Scenario library', href: '#/tests' },
    ],
    docsHref: RESULTS_GUIDE,
    docsLabel: 'Open baseline comparison guide',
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
    docsHref: RESULTS_GUIDE,
    docsLabel: 'Open browser diagnostics guide',
  },
  device: {
    id: 'area-device',
    eyebrow: 'Run report · Device',
    title: 'What each device experienced, step by step, under the load',
    summary:
      'Read each device observer\u2019s steps on the same time axis as the load curves, then open a slow or failed step to see its timings, screenshot, crash excerpt and screen video from that moment.',
    points: [
      'The top of the area answers first: one line for the run, then Step timings (the worst step first, with “P95 over target” where it is) and Device outcomes, with the notes the exports print.',
      'Each lane is one device session: a bar per step, as long as its UI time and coloured by outcome, with launch and crash markers and sparklines chosen from Lane metrics (CPU and memory, battery or frames). An iPad or iPhone gives battery level only. A UI-timed step or a launch starts when its command was sent (older archives: at the step\u2019s start); other steps start at the step\u2019s start.',
      'A VUser with no device session record, no passed step and no step that reached the device gets a lane with its first error; a session that did not open records one failed Device session step. A lane is one VUser, so parallel branches that drive devices of their own share it.',
      'Step times are on the load generator\u2019s clock, the clock the load metrics use, so one cursor crosses the load graphs and every lane. Times in a crash excerpt come from the device log, on the device\u2019s own clock.',
      'A session with many steps shows one block per iteration; select a block to show its steps.',
      'Play from here opens the session\u2019s screen video at the step. Video and screenshots need editor access; a viewer sees the lanes and timings.',
    ],
    docsHref: RESULTS_GUIDE,
    docsLabel: 'Open device experience guide',
  },
  setup: {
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
    docsHref: RESULTS_GUIDE,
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
      'The Verdict section shows the saved analyst sign-off ("Pass", "Conditional pass", or "Fail") and its rationale read-only beside the computed verdict. Editors record it under Review & sign-off in the header.',
    points: [
      'Analyst sign-off is shared across Executive, Engineer, and Audit report exports and never erases the computed verdict.',
      'Review & sign-off also holds the run timeline annotations; Edit <audience> commentary & findings opens the report builder on the commentary of the page’s audience, edited beside the block that prints it; Commentary for switches to the commentary of another audience without changing the report. Closing with unsaved edits asks first.',
    ],
    docsHref: REPORT_BUILDER_GUIDE,
    docsLabel: 'Open report builder guide',
  },
  'report-builder': {
    id: 'report-builder',
    eyebrow: 'Reports',
    title: 'Report builder',
    summary:
      'Build a report from the cards you looked at, with the views you set, beside the server’s own sections and your commentary. Open it from Report draft on the toolbar or Export report › Build a report; Preview shows exactly what every download contains.',
    points: [
      'Start from Exactly what I see (the cards with data in this section), a built-in Executive, Engineer or Audit report, or one of this project’s templates.',
      'Reorder, hide, retitle and annotate blocks in the outline; a block’s note prints under it. A report holds at most 40 blocks.',
      'Commentary (narrative, section comments, analyst assessment, findings) is edited beside the block that prints it and saved with the audience’s commentary. Only project editors change it.',
      'Viewers can build, preview and download; saving the draft or a template needs the project editor role.',
      'Verdict, SLA rollup, sign-off and the Audit sections are always computed by the server. Without a browser (apexctl, run-end reports), a card renders from its server section or is named under Not captured for this run.',
      'Templates are per project (up to 50) and keep relative windows only. PowerPoint shows a captured chart on its own slide and server charts two a slide, headline measures as stat cards, findings as cards and tables at 12 rows a slide; times are in your zone, or UTC for server-only reports.',
    ],
    docsHref: REPORT_BUILDER_GUIDE,
    docsLabel: 'Open report builder guide',
  },
  'add-to-report': {
    id: 'add-to-report',
    eyebrow: 'Reports',
    title: 'Add to report',
    summary:
      'Opens a dialog to save the card, with its captured time window, transactions, graphs, sort and filter, into this run’s working report draft alongside your block title, analyst note, placement and optional curated finding.',
    points: [
      'The dialog names this run’s working report draft, lets you name the draft or choose the Executive or Engineer audience base, and summarizes the exact view state being captured.',
      'Give the artifact a custom block title and an analyst note (printed under the block in HTML, PDF and Word, and in the block’s speaker notes in PowerPoint), choose where to place or replace it, or also record it as a curated report finding.',
      'Cards already in the working report show In draft, and Report draft on the toolbar shows the live block count and opens the Report builder directly.',
      'Each run has one draft shared by its editors, saved automatically; a draft keeps a zoomed time window exactly, while a template keeps the full run or steady state only. On the Audit base every card is drawn from its server section, so the control is not offered.',
    ],
    docsHref: REPORT_BUILDER_GUIDE,
    docsLabel: 'Open report builder guide',
  },
  'group-breakdown': {
    id: 'group-breakdown',
    eyebrow: 'Verdict',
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
      'Choose graphs lists only the graphs relevant to the tab you are on (Performance, Errors, Where time goes or Infrastructure).',
      'On Performance this card has a second tab, Load impact heatmap.',
      'Click any root-cause marker below the lanes to jump directly to its hypothesis in Where time goes.',
    ],
  },
  'load-impact': {
    id: 'load-impact',
    eyebrow: 'Concurrency scaling',
    title: 'Load impact matrix',
    summary:
      'Buckets interval summaries by active VUser concurrency so you can see where latency, error rate, or resource saturation inflects as load climbs. Select a box to narrow the Latency distribution above to that box\u2019s VUser range; Clear heatmap selection restores it.',
  },
  'sla-scoreboard': {
    id: 'sla-scoreboard',
    eyebrow: 'SLA evaluation',
    title: 'Unified transaction SLA & percentile scoreboard',
    summary:
      'Combines response-time SLA compliance targets and missed percentages with full latency percentiles (Avg, Min, P50, P90, P95, P99, Max) and error rates.',
    points: [
      'Click any transaction name to inspect archived samples in Details and filter the Events card in Where time goes to it.',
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
  events: {
    id: 'events',
    eyebrow: 'Event forensics',
    title: 'Events',
    summary:
      'The run’s one list of individual events. Trace exemplars are the retained W3C trace samples with links to configured APM backends; all archived events is every retained record, filterable by group, error state, status, duration bounds, or error text.',
    points: [
      'Exemplars open slowest first across the whole run, errors first when there are any; a run that kept none opens on archived events.',
      'Selecting a row in the SLA scoreboard filters both sources to that transaction, and the timeline’s time window narrows both to that span.',
    ],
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
    eyebrow: 'Where time goes',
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
  'sla-margin': {
    id: 'sla-margin',
    eyebrow: 'Verdict',
    title: 'SLA margin',
    summary:
      'One bar per SLA criterion: the measured value as a percentage of its limit, worst first, with the limit at 100% and the scale capped at 200%.',
    points: ['Transactions without a rule are listed beneath as No SLA; a run with no rules says no acceptance criteria were configured.'],
  },
  'goal-attainment': {
    id: 'goal-attainment',
    eyebrow: 'Verdict · Performance',
    title: 'Target vs. achieved throughput',
    summary:
      'For a goal or traffic-profile run: the TPS the run was asked for against the TPS it delivered, judged in 10-second windows.',
    points: [
      'Target is the throughput in force at each moment: the goal, or the traffic profile\u2019s staircase. A stage with a target of 0 (a pause) draws at 0 and is not judged.',
      'Achieved counts passed transactions per second. Attempted counts passed and failed transactions, and appears only when the run recorded failures.',
      'The shaded band is the tolerance around the target (±10% in the report). A window whose average lands inside it counts as on target; windows over the band are shaded amber and windows under it red.',
      'Windows on target counts the 10-second windows inside the band, out of every window that had a target. The figures cover the Filters rail\u2019s time window and VUsers range when one is set.',
      'The calibration chip says whether the load was calibrated before the run: the cycle time each iteration was paced to, Calibration skipped when the probe could not run, or Uncalibrated.',
      'Drag across the chart to select that time window for the whole report; Show table lists the same values with each row\u2019s window standing.',
    ],
  },
  'run-shape': {
    id: 'run-shape',
    eyebrow: 'Verdict',
    title: 'Run shape',
    summary:
      'VUsers as a stepped area, P95 (or error rate when only an error limit applies) as a line, the limit as a rule and breach windows as bands.',
    points: ['Click the strip or a breach window to open Performance zoomed to that part of the run.'],
  },
  'latency-distribution': {
    id: 'latency-distribution',
    eyebrow: 'Performance',
    title: 'Latency distribution',
    summary:
      'How latency is distributed (histogram or percentile curve, with P50, P95, P99 and the limit) and how it changed over the run (heatmap), for the selected transaction and time window. Selecting a box on the Load impact heatmap narrows it to that box\u2019s VUser range.',
  },
  scalability: {
    id: 'scalability',
    eyebrow: 'Performance',
    title: 'Scalability curve',
    summary:
      'Throughput and P95 per load stage against VUsers, with the knee (where added VUsers stop adding throughput) and the stage where P95 crossed its limit.',
    points: ['Hollow markers are partial stages and do not count toward the knee. View as table opens the Load impact heatmap tab.'],
  },
  'time-anatomy-stack': {
    id: 'time-anatomy-stack',
    eyebrow: 'Where time goes',
    title: 'Where the time goes, per transaction',
    summary:
      'One stacked bar per transaction: DNS, connect, TLS, server, download and time outside requests. Switch to tail vs median to compare the slowest 5% with the median.',
    points: ['Select a bar to show that transaction in the detail cards below.'],
  },
  connections: {
    id: 'connections',
    eyebrow: 'Where time goes',
    title: 'Connections',
    summary:
      'How many requests opened a new connection or reused one, the mean connect and TLS cost of a new connection, its share of request time, and the HTTP version mix.',
  },
  payload: {
    id: 'payload',
    eyebrow: 'Where time goes',
    title: 'Message size',
    summary: 'SOAP request and response size over the run, with the envelope overhead; a payload that never changed reads as one sentence.',
  },
  'phase-time-histogram': {
    id: 'phase-time-histogram',
    eyebrow: 'Where time goes',
    title: 'Response time by component over time',
    summary:
      'One bar per sampling interval, split into DNS, connect, TLS, server and download time. Choose Avg, P50, P90, P95 or P99; the line is the interval\u2019s own total at that statistic.',
    points: [
      'Percentiles do not add up: with P50-P99 selected, the stack can be taller than the total line.',
      'Percentiles per component are only recorded for runs made after this feature; older runs show Avg.',
      'This chart covers all transactions (not narrowed by the selected transactions) and follows the time window and VUsers filter.',
    ],
  },
  'phases-over-time': {
    id: 'phases-over-time',
    eyebrow: 'Where time goes',
    title: 'Phases over time',
    summary: 'DNS, connect, TLS, server and download time per interval on the Performance timeline’s time window, so you can see when each phase grew.',
  },
  'exemplar-scatter': {
    id: 'exemplar-scatter',
    eyebrow: 'Where time goes',
    title: 'Exemplar scatter',
    summary: 'Individual slow, failed and near-median samples over the run on a log duration axis, with the limit as a rule. Click a point to inspect it; drag across the plot to narrow the Events card to that window.',
  },
  'error-timeline': {
    id: 'error-timeline',
    eyebrow: 'Errors',
    title: 'Errors over time',
    summary: 'Error rate by class over the run, on the Performance timeline’s time window. Lanes you add here stay on this section.',
  },
  'generator-lanes': {
    id: 'generator-lanes',
    eyebrow: 'Infrastructure',
    title: 'Load generator lanes',
    summary: 'The load generators’ CPU, memory, network, disk and GC over the run, on the Performance timeline’s time window.',
  },
  'system-under-test': {
    id: 'system-under-test',
    eyebrow: 'Infrastructure',
    title: 'System under test',
    summary: 'Monitor and observability evidence (Prometheus, Elastic, Dynatrace and other monitors) and imported dashboards captured over the run window.',
    points: ['When neither was captured the section says so: server resources were not observed, so a slow run cannot be attributed to the server from this report alone.'],
  },
  targets: {
    id: 'targets',
    eyebrow: 'Setup & evidence',
    title: 'Targets',
    summary: 'Each host and port the run sent requests to, with the protocol, request count and share, taken from the recorded request targets. More than 20 are summed as all other targets.',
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

export function getRunReportDefaultHelpTopic(area: RunReportAreaKey): WorkspaceHelpTopic {
  return AREA_DEFAULT_TOPICS[area] ?? AREA_DEFAULT_TOPICS.verdict
}

export function getRunReportHelpTopic(topicId: string | null | undefined, area: RunReportAreaKey): WorkspaceHelpTopic {
  if (!topicId) return getRunReportDefaultHelpTopic(area)
  if (topicId === 'metric-population') return FOCUSED_HELP_TOPICS.population
  return FOCUSED_HELP_TOPICS[topicId] ?? getRunReportDefaultHelpTopic(area)
}
