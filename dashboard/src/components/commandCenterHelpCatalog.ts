import type { GraphGroupTabId, UnderLoadDisplayMode } from './TestExecutionCharts'
import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export type CommandCenterHelpVariant = 'ops' | 'grafana'
export type CommandCenterHelpTableTab = 'groups' | 'transactions' | 'errors' | 'infrastructure' | 'metric_slas' | 'diagnostics'

export interface CommandCenterHelpContext {
  variant: CommandCenterHelpVariant
  activeTableTab: CommandCenterHelpTableTab
  activeGraphGroupTab?: GraphGroupTabId
  underLoadDisplayMode?: UnderLoadDisplayMode
  targetMode: 'vusers' | 'tps'
}

const MONITORING_RUN_DOCS = '#/docs?guide=user-guide&article=execution&section=monitoring-a-live-run'
const PROMETHEUS_DOCS = '#/docs?guide=user-guide&article=prometheus-monitoring'
const ROOT_CAUSE_DOCS = '#/docs?guide=user-guide&article=root-cause'

const OPS_HELP_BY_TABLE_TAB: Record<CommandCenterHelpTableTab, WorkspaceHelpTopic> = {
  groups: {
    id: 'ops-groups',
    eyebrow: 'OPS View · Groups & Run event stream',
    title: 'Monitor groups, triage live events, and scale the run',
    summary:
      'Follow threshold breaches, anomalies, errors, infrastructure pressure, and runtime changes in Run event stream, inspect per-group metrics in Groups, and scale load or duration from Adjust run.',
    points: [
      'Click Adjust run in the run shelf (or choose Adjust run from a group action menu) to edit group VUser or TPS targets, switch Immediate vs. Gradual ramps, and extend or shorten remaining duration together.',
      'Open the action menu on any group in Groups or Adjust run to jump straight to live Runtime settings, Inputs, or Open script.',
      'Filter Run event stream across Alerts, Errors, Infra, and Changes, or acknowledge active threshold alerts inline or from the run shelf Alerts popover.',
      'Load level reading, marked Provisional, is an early look at each steady load level once it ends, in projects that show root-cause analyses. It affects no SLA, stop rule or result.',
    ],
    callout:
      'Rates reflect the rolling 10 s average while error counts and percentages stay run-to-date so transient spikes remain visible.',
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
  transactions: {
    id: 'ops-transactions',
    eyebrow: 'OPS View · Transactions',
    title: 'Inspect per-transaction latency and throughput',
    summary:
      'Compare named transactions across groups to spot slow steps, percentile tails, or localized failures before they skew the run average.',
    points: [
      'Multi-group runs show a separate row per group share when generators report group-level transaction breakdowns.',
      'When response-time SLAs apply, inspect each transaction’s target, cumulative SLA missed %, and pass/fail status alongside the SLA misses (%) chart.',
      'Sort by P95, average response time, or errors to surface the slowest or least reliable flows first.',
      'Use the table filter to isolate a single transaction across all participating groups.',
    ],
    callout:
      'When a script defines no named transactions, the engine wraps each iteration so request failures still roll up cleanly.',
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
  errors: {
    id: 'ops-errors',
    eyebrow: 'OPS View · Error details',
    title: 'Investigate grouped failure signatures',
    summary:
      'Review grouped error patterns alongside captured request/response evidence to tell application errors apart from generator saturation.',
    points: [
      'Select any error signature in Details or the Error details table to fetch up to 20 recent failure samples.',
      'Inspect the request line, response status, and body preview to verify whether the target or generator caused the failure.',
      'Compare first-seen time against recent load steps in the Load model chart above.',
    ],
    callout:
      'Secret-store credentials remain redacted in captured error evidence.',
    docsHref: ROOT_CAUSE_DOCS,
    docsLabel: 'Open root-cause guide',
  },
  infrastructure: {
    id: 'ops-infrastructure',
    eyebrow: 'OPS View · Infrastructure',
    title: 'Check load generator capacity and saturation',
    summary:
      'Verify that load generators, routes, and allocated capacity have sufficient CPU, memory, and network headroom to keep driving target load.',
    points: [
      'Watch CPU, memory, GC pauses, and network drops per generator before attributing slow response times to the system under test.',
      'Expand Capacity in Details to compare allocated vs projected VUsers and recommended generator counts.',
      'Switch to Graph Wall → Infrastructure for time-aligned generator resource and network phase charts.',
    ],
    callout:
      'Generator saturation can throttle VUser pacing and inflate client-side latency independently of the target.',
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
  metric_slas: {
    id: 'ops-metric-slas',
    eyebrow: 'OPS View · Metric SLAs',
    title: 'Follow metric SLAs while the run is in progress',
    summary:
      'See how each pass/fail limit on route latency and monitored metrics stands on the data collected so far.',
    points: [
      'Each row shows the status so far, the worst observed value, the limit, and how many series are breaching.',
      'Expand a row to see every judged series, such as one route latency target or one monitored host.',
      'Limits on probe total time, route latency (the TCP connect time), jitter and probe success appear as dashed lines on the Route Latency chart in Graph Wall.',
    ],
    callout:
      'Provisional: judged on the data collected so far. The verdict in the run report is final. Metric SLAs never stop a run.',
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
  diagnostics: {
    id: 'ops-diagnostics',
    eyebrow: 'OPS View · Diagnostics',
    title: 'Inspect connection health, protocol telemetry, and external monitors',
    summary:
      'Review live TCP/TLS connection reuse, telemetry sampling policy & stage budgets, gRPC/WebSocket/Java/Messaging diagnostics, and external monitor evidence without leaving Command Center.',
    points: [
      'Inspect Telemetry policy and segment conditions or adjust stage budgets in flight when permissions allow.',
      'Open External monitor evidence to inspect Prometheus, Elasticsearch/OpenSearch, Dynatrace, and collector timelines.',
      'Author or view project-level Native Analytics panels directly from live telemetry series.',
    ],
    callout:
      'Advanced run details (#/test/{id}) stays focused on static scenario setup and pre-run connectivity; live run telemetry lives here.',
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
}

const GRAFANA_HELP_BY_TAB: Record<GraphGroupTabId, WorkspaceHelpTopic> = {
  test_results: {
    id: 'grafana-live-metrics',
    eyebrow: 'Graph Wall · Live metrics',
    title: 'Inspect live runtime graphs without overlays',
    summary:
      'View throughput, response times, percentiles, and error rates in a synchronized grid while keeping series values in the Details tab.',
    points: [
      'Hover any chart while Details is open to align the crosshair across charts and read exact values without floating tooltip clutter.',
      'Moving the pointer off the charts holds the last hovered sample so you can scroll Details; click Follow live to resume live values.',
      'Right-click any chart to overlay VUsers, ART, or TPS, export CSV/SVG data, or open trace exemplars on response-time charts.',
    ],
    callout:
      'Switch to Groups, Options, or Help (or collapse this sidebar) whenever you want cursor labels shown directly on the graphs.',
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
  under_load: {
    id: 'grafana-under-load',
    eyebrow: 'Graph Wall · Under load',
    title: 'Correlate performance with active VUser load',
    summary:
      'Plot latency, throughput, error rate, and resource metrics against active VUsers to locate knee points and saturation thresholds.',
    points: [
      'Use the Under Load toggle above this panel to switch between multi-metric Graphs and the Load impact heatmap.',
      'When multiple groups are visible, each group renders its own colored curve on performance charts.',
      'Hover any load bucket while Details is open to compare exact values across visible Under Load cards.',
    ],
    callout:
      'Group visibility in the Groups tab scopes both Live Metrics and Under Load charts.',
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
  infrastructure: {
    id: 'grafana-infrastructure',
    eyebrow: 'Graph Wall · Infrastructure',
    title: 'Trace network phases, waterfalls, and generators',
    summary:
      'Inspect DNS, TCP, TLS, TTFB, download phases, generator CPU/memory/I/O, route probes, and the live transaction waterfall.',
    points: [
      'Use Chart options on the Response Time or Route Latency cards to toggle network latency inclusion, σ bands, or route modes.',
      'Watch Generator Impact for throttling, memory pressure, or packet drops that correlate with latency spikes.',
      'Click or drag on time-series charts to zoom into a suspicious interval; right-click and choose Reset Zoom to restore.',
    ],
    callout:
      'Infrastructure resource graphs always report full generator telemetry regardless of group visibility filtering.',
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
  llm: {
    id: 'grafana-llm',
    eyebrow: 'Graph Wall · LLM',
    title: 'Monitor token throughput and streaming latency',
    summary:
      'Track time to first token (TTFT), time per output token (TPOT), inter-token latency, token throughput, and streaming goodput.',
    points: [
      'Compare TTFT against TPOT to separate prompt-prefill queuing from decode saturation.',
      'Watch goodput and throttle rate alongside concurrency to spot batching limits.',
      'Hover any LLM chart with Details open to read synchronized percentiles across all three cards.',
    ],
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
  device: {
    id: 'grafana-device',
    eyebrow: 'Graph Wall · Device',
    title: 'Watch each observed device under the load',
    summary:
      'Follow the CPU and memory (PSS) of each device observer, one line per device, on the same time axis as the load.',
    points: [
      'A device line climbing with the VUser count shows the app itself working harder as the back end slows.',
      'Each line is one device label: model, OS version and a short device tag. Device serials are never shown.',
      'The tab appears once a device reports a CPU or memory sample and stays for the run, whatever time range is shown.',
      'After the run, the report\u2019s Device area places every step under the load curves with its UI time, screenshot and video.',
    ],
    docsHref: MONITORING_RUN_DOCS,
    docsLabel: 'Open live run guide',
  },
  prometheus: {
    id: 'grafana-prometheus',
    eyebrow: 'Graph Wall · Prometheus',
    title: 'Correlate governed Prometheus server telemetry',
    summary:
      'View configured PromQL metrics side by side with load test telemetry on the same run timeline.',
    points: [
      'Prometheus queries run on the configured refresh cadence for active and recently completed runs.',
      'Hovering a Prometheus graph aligns its timestamp readout inside Details alongside other visible panels.',
      'Use Configure Graphs to hide or reorder individual Prometheus cards.',
    ],
    docsHref: PROMETHEUS_DOCS,
    docsLabel: 'Open Prometheus guide',
  },
  imported: {
    id: 'grafana-imported',
    eyebrow: 'Graph Wall · Dashboards',
    title: 'Inspect imported monitoring dashboards',
    summary:
      'Review panels from imported Grafana/monitoring dashboards correlated to the run window.',
    points: [
      'Switch between imported dashboards using the secondary dashboard tabs when multiple dashboards are configured.',
      'Use Configure this imported dashboard to adjust panel queries or thresholds in Settings.',
      'Hover any line panel to inspect series values in Details without covering adjacent panels.',
    ],
    docsHref: PROMETHEUS_DOCS,
    docsLabel: 'Open monitoring guide',
  },
}

export function getCommandCenterDefaultHelpTopic(context: CommandCenterHelpContext): WorkspaceHelpTopic {
  if (context.variant === 'ops') {
    const base = OPS_HELP_BY_TABLE_TAB[context.activeTableTab] ?? OPS_HELP_BY_TABLE_TAB.groups
    if (context.activeTableTab === 'groups' && context.targetMode === 'tps') {
      return {
        ...base,
        callout:
          'This goal-oriented run targets TPS. Open Adjust run in the run control shelf to change a group’s Target TPS column and watch the controller scale VUsers within the run guardrail.',
      }
    }
    return base
  }
  const graphTab = context.activeGraphGroupTab ?? 'test_results'
  const base = GRAFANA_HELP_BY_TAB[graphTab] ?? GRAFANA_HELP_BY_TAB.test_results
  if (graphTab === 'under_load' && context.underLoadDisplayMode === 'heatmap') {
    return {
      ...base,
      callout:
        'Heatmap mode displays a full-width Load Impact view. Switch back to Graphs above to compare individual Under Load cards in Details.',
    }
  }
  return base
}
