import type { MetricsHistoryPoint } from '../../types'
import { deviceSeriesPrefix, type DeviceHistoryMetric } from '../deviceHistorySeries'
import { transactionChartSeriesKey, type TransactionChartMetric } from '../transactionChartSeries'
import { countBasisLabel, metricLabel, metricUnit, type TimelineCountBasis } from './metricVocabulary'

export const MAX_TIMELINE_GRAPHS = 6
export const MAX_TIMELINE_TRANSACTIONS = 12

export interface TimelineSeries {
  key: string
  name: string
  color?: string
  transactionMetric?: TransactionChartMetric
  baselineKey?: string
  /**
   * A device graph's metric: the series is one line per device label, read
   * from the history point's device keys (deviceHistorySeries); `key` is
   * then the metric's key prefix.
   */
  deviceMetric?: DeviceHistoryMetric
}

/** A report section that opens with a graph by default (PT2.10): `time` is Where time goes. */
export type TimelineGraphSection = 'time'

export interface TimelineGraph {
  id: string
  title: string
  group: 'Performance' | 'Resources' | 'Diagnostics' | 'Device'
  unit: string
  series: TimelineSeries[]
  /** Drawn as stacked areas in series order; an interval with no value in any series is a gap, not zero. */
  stacked?: boolean
  /** Sections whose timeline shows this graph by default. */
  defaultIn?: readonly TimelineGraphSection[]
  /**
   * Drawn from the load generators' resource samples, a stream sampled apart
   * from the interval summaries: a lost summary interval is not a gap in it,
   * and its lines connect the samples it has.
   */
  fromResources?: true
}

export const TIMELINE_GRAPHS: TimelineGraph[] = [
  {
    id: 'vusers',
    title: metricLabel('vusers', 'tile'),
    group: 'Performance',
    unit: 'VUsers',
    series: [{ key: 'vusers', name: metricLabel('vusers', 'tile'), baselineKey: 'baselineVusers' }],
  },
  {
    id: 'throughput',
    title: metricLabel('throughput', 'tile'),
    group: 'Performance',
    unit: metricUnit('throughput'),
    series: [
      { key: 'tps', name: metricLabel('throughput', 'tile'), transactionMetric: 'tps', baselineKey: 'baselineTps' },
      { key: 'targetTps', name: metricLabel('throughputTarget', 'tile') },
    ],
  },
  {
    id: 'latency',
    title: 'Response time',
    group: 'Performance',
    unit: metricUnit('avgResponseTime'),
    series: [
      { key: 'avgMs', name: metricLabel('avgResponseTime', 'tile'), transactionMetric: 'avgMs' },
      { key: 'p95', name: metricLabel('p95', 'tile'), transactionMetric: 'p95', baselineKey: 'baselineP95' },
    ],
  },
  {
    id: 'errors',
    title: metricLabel('errorRate', 'tile'),
    group: 'Performance',
    unit: metricUnit('errorRate'),
    series: [{ key: 'errorPct', name: metricLabel('errorRate', 'tile'), transactionMetric: 'errorPct', baselineKey: 'baselineErrorPct' }],
  },
  {
    id: 'slaMisses',
    title: 'SLA Misses',
    group: 'Performance',
    unit: '%',
    series: [{ key: 'slaMissPct', name: 'All SLA transactions', transactionMetric: 'slaMissPct' }],
  },
  ...(['p50', 'p90', 'p95', 'p99'] as const).map((metric) => ({
    id: metric,
    title: metricLabel(metric, 'tile'),
    group: 'Performance' as const,
    unit: metricUnit(metric),
    series: [
      {
        key: metric,
        name: metricLabel(metric, 'tile'),
        transactionMetric: metric,
        ...(metric === 'p95' ? { baselineKey: 'baselineP95' } : {}),
      },
    ],
  })),
  {
    id: 'cpu',
    fromResources: true,
    title: 'CPU Usage',
    group: 'Resources',
    unit: '%',
    series: [
      { key: 'cpuProcess', name: 'Process CPU' },
      { key: 'cpuFree', name: 'Free CPU' },
    ],
  },
  {
    id: 'memory',
    fromResources: true,
    title: 'Memory',
    group: 'Resources',
    unit: 'MB',
    series: [
      { key: 'memProcess', name: 'Process memory' },
      { key: 'memFree', name: 'Free memory' },
    ],
  },
  {
    id: 'network',
    fromResources: true,
    title: 'Network Throughput',
    group: 'Resources',
    unit: 'KB/s',
    series: [
      { key: 'netSent', name: 'Sent' },
      { key: 'netRecv', name: 'Received' },
    ],
  },
  {
    id: 'disk',
    fromResources: true,
    title: 'Disk Throughput',
    group: 'Resources',
    unit: 'KB/s',
    series: [
      { key: 'diskRead', name: 'Read' },
      { key: 'diskWrite', name: 'Write' },
    ],
  },
  {
    id: 'cpuPressure',
    fromResources: true,
    title: 'CPU Pressure',
    group: 'Resources',
    unit: '%',
    series: [
      { key: 'cpuIOWait', name: 'I/O wait' },
      { key: 'cpuSteal', name: 'Steal' },
    ],
  },
  {
    id: 'containerCPU',
    fromResources: true,
    title: 'Container CPU',
    group: 'Resources',
    unit: '%',
    series: [{ key: 'containerCPUUsagePct', name: 'CPU usage' }],
  },
  {
    id: 'containerMemory',
    fromResources: true,
    title: 'Container Memory',
    group: 'Resources',
    unit: '%',
    series: [{ key: 'containerMemoryUsagePct', name: 'Memory usage' }],
  },
  {
    id: 'diskBusy',
    fromResources: true,
    title: 'Disk Utilization',
    group: 'Resources',
    unit: '%',
    series: [{ key: 'diskIOTimePct', name: 'I/O time' }],
  },
  { id: 'gc', title: 'GC Pause', group: 'Diagnostics', unit: 'ms', fromResources: true, series: [{ key: 'gcPauseMs', name: 'GC pause' }] },
  {
    id: 'networkPhases',
    title: 'Network Timing',
    group: 'Diagnostics',
    unit: 'ms',
    stacked: true,
    defaultIn: ['time'],
    // Stacked bottom to top in this order; the unsplit remainder stays last.
    // Shares the canonical phase tokens with TimeAnatomyStack, TimeAnatomy, and PhaseTimeHistogram.
    series: [
      { key: 'txDnsMs', name: 'DNS', color: 'var(--chart-6)' },
      { key: 'txConnectMs', name: 'Connect', color: 'var(--chart-3)' },
      { key: 'txTlsMs', name: 'TLS', color: 'var(--chart-1)' },
      { key: 'txServerMs', name: 'Server', color: 'var(--chart-5)' },
      { key: 'txDownloadMs', name: 'Download', color: 'var(--chart-2)' },
      { key: 'txNoResponseMs', name: 'No TTFB (unsplit)', color: 'var(--text-muted)' },
    ],
  },
  {
    id: 'networkHealth',
    fromResources: true,
    title: 'Network Health',
    group: 'Diagnostics',
    unit: '/s',
    series: [
      { key: 'netDropsPerSec', name: 'Drops' },
      { key: 'netErrorsPerSec', name: 'Errors' },
      { key: 'tcpRetransmitsPerSec', name: 'TCP retransmits' },
    ],
  },
  {
    id: 'throttling',
    fromResources: true,
    title: 'CPU throttling',
    group: 'Diagnostics',
    unit: 's/s',
    series: [{ key: 'containerCPUThrottledSecondsRate', name: 'Throttled time' }],
  },
  {
    id: 'oom',
    fromResources: true,
    title: 'OOM kills',
    group: 'Diagnostics',
    unit: 'kills / interval',
    series: [{ key: 'containerOOMKillCountDelta', name: 'OOM kills' }],
  },
  {
    id: 'errorTypes',
    title: 'Error Breakdown',
    group: 'Diagnostics',
    unit: 'errors / interval',
    series: [
      { key: 'errTimeout', name: 'Timeout' },
      { key: 'errConnection', name: 'Connection' },
      { key: 'errHttp4xx', name: 'HTTP 4xx' },
      { key: 'errHttp5xx', name: 'HTTP 5xx' },
      { key: 'errAssertion', name: 'Assertion' },
      { key: 'errResourceLimit', name: 'Generator resource limit' },
      { key: 'errSessionLost', name: 'Observer session lost' },
      // Past the eight chart slots: the live chart's mixed shades, and
      // Other on its slot, so no two classes share a colour.
      { key: 'errAppCrash', name: 'App crash', color: 'color-mix(in srgb, var(--chart-4) 55%, var(--text-primary))' },
      { key: 'errAppNotResponding', name: 'App not responding', color: 'color-mix(in srgb, var(--chart-3) 55%, var(--text-primary))' },
      { key: 'errOther', name: 'Other', color: 'var(--chart-8)' },
    ],
  },
  // Device observers (MP4.2): one line per device. UI time is the device
  // steps' perceived time, which the Device area adds to the points from the
  // session steps; CPU and memory are the observers' window averages.
  {
    id: 'deviceUiTime',
    title: 'Device UI time (mean per interval)',
    group: 'Device',
    unit: 'ms',
    series: [{ key: deviceSeriesPrefix('ui_ms'), name: 'UI time', deviceMetric: 'ui_ms' }],
  },
  {
    id: 'deviceCpu',
    title: 'Device CPU',
    group: 'Device',
    unit: '%',
    series: [{ key: deviceSeriesPrefix('cpu_pct'), name: 'CPU', deviceMetric: 'cpu_pct' }],
  },
  {
    id: 'deviceMemory',
    title: 'Device memory',
    group: 'Device',
    unit: 'MB',
    series: [{ key: deviceSeriesPrefix('mem_pss_mb'), name: 'Memory (PSS)', deviceMetric: 'mem_pss_mb' }],
  },
  {
    id: 'messaging',
    title: 'JMS Consumer Lag',
    group: 'Diagnostics',
    unit: 'ms',
    series: [
      { key: 'jmsConsumerLagMs', name: 'Average lag' },
      { key: 'jmsPeakConsumerLagMs', name: 'Peak lag' },
    ],
  },
]

/** The whole-run series whose count follows the page's population (TimelineCountBasis). */
const COUNTED_SERIES = new Set(['tps', 'baselineTps', 'errorPct', 'baselineErrorPct'])

/** A lane whose whole-run figures count what the population counts: throughput and error rate. */
export function timelineLaneCounts(lane: Pick<TimelineGraph, 'series'>): boolean {
  return lane.series.some(series => COUNTED_SERIES.has(series.key))
}

/** A whole-run series' name, saying what it counts: "Throughput · script transactions". */
export function timelineSeriesName(series: Pick<TimelineSeries, 'key' | 'name'>, basis?: TimelineCountBasis): string {
  return basis && COUNTED_SERIES.has(series.key) ? `${series.name} · ${countBasisLabel(basis, 'sentence')}` : series.name
}

export const DEFAULT_TIMELINE_GRAPHS = ['vusers', 'throughput', 'latency', 'errors']

/** The report tab a timeline's graph picker belongs to. */
export type TimelinePickerSection = 'performance' | 'errors' | 'time' | 'infrastructure' | 'device'

/** The graphs each tab's picker offers (graph ids from TIMELINE_GRAPHS). */
const PICKER_GRAPHS: Record<TimelinePickerSection, readonly string[]> = {
  performance: ['vusers', 'throughput', 'latency', 'errors', 'slaMisses', 'p50', 'p90', 'p95', 'p99', 'messaging'],
  errors: ['errors', 'errorTypes', 'slaMisses'],
  time: ['networkPhases', 'latency', 'p95'],
  infrastructure: ['cpu', 'memory', 'network', 'disk', 'cpuPressure', 'containerCPU', 'containerMemory', 'diskBusy', 'gc', 'networkHealth', 'throttling', 'oom'],
  device: ['vusers', 'throughput', 'latency', 'errors', 'p95', 'deviceUiTime', 'deviceCpu', 'deviceMemory'],
}

/** The load curves the Device area's timeline opens with, above the device lanes, and the devices' UI time under them. */
export const DEVICE_AREA_TIMELINE_GRAPHS = ['vusers', 'latency', 'errors', 'deviceUiTime']

/** The device labels a device series has values for among the keys. */
export function deviceGraphLabels(keys: Iterable<string>, metric: DeviceHistoryMetric): string[] {
  const prefix = deviceSeriesPrefix(metric)
  const labels: string[] = []
  for (const key of keys) {
    if (!key.startsWith(prefix)) continue
    try {
      labels.push(decodeURIComponent(key.slice(prefix.length)))
    } catch {
      // A key that does not decode names no device.
    }
  }
  return labels.sort((a, b) => a.localeCompare(b))
}

/**
 * The graphs a tab's picker offers: the tab's own, plus any already shown (a
 * link or saved view may carry one from another tab, and it must stay
 * removable).
 */
export function timelineGraphsForSection(section: TimelinePickerSection, shown: ReadonlySet<string> = new Set()): TimelineGraph[] {
  const own = new Set(PICKER_GRAPHS[section])
  return TIMELINE_GRAPHS.filter(graph => own.has(graph.id) || shown.has(graph.id))
}

/** The graphs a section's timeline opens with (its `defaultGraphs`). */
export function timelineGraphsDefaultIn(section: TimelineGraphSection): string[] {
  return TIMELINE_GRAPHS.filter(graph => graph.defaultIn?.includes(section)).map(graph => graph.id)
}

export function timelineMetricKeys(data: MetricsHistoryPoint[]): Set<string> {
  const keys = new Set<string>()
  data.forEach((point) =>
    Object.entries(point).forEach(([key, value]) => {
      if (typeof value === 'number' && Number.isFinite(value)) keys.add(key)
    }),
  )
  return keys
}

export type GroupTimelineMetric =
  | 'vusers'
  | 'tps'
  | 'targetTps'
  | 'avgMs'
  | 'errorPct'
  | 'p50'
  | 'p90'
  | 'p95'
  | 'p99'

export function groupTimelineSeriesKey(group: string, metric: GroupTimelineMetric): string {
  return `${group}_${metric}`
}

export function transactionToGroupTimelineMetric(metric: TransactionChartMetric): GroupTimelineMetric | null {
  switch (metric) {
    case 'tps':
    case 'avgMs':
    case 'errorPct':
    case 'p50':
    case 'p90':
    case 'p95':
    case 'p99':
      return metric
    default:
      return null
  }
}

export function graphSupportsTransactions(graph: TimelineGraph): boolean {
  return graph.series.some((series) => series.transactionMetric !== undefined)
}

export function graphHasData(
  graph: TimelineGraph,
  keys: Set<string>,
  transactions?: readonly string[],
  groups?: readonly string[],
): boolean {
  if (graph.series.some(series => series.deviceMetric)) {
    return graph.series.some(series => series.deviceMetric !== undefined && deviceGraphLabels(keys, series.deviceMetric).length > 0)
  }
  if (groups !== undefined) {
    if (graph.id === 'vusers') {
      return groups.some((group) => keys.has(groupTimelineSeriesKey(group, 'vusers'))) || keys.has('vusers')
    }
    if (graphSupportsTransactions(graph)) {
      return graph.series.some((series) => {
        if (!series.transactionMetric) {
          return (
            (series.key === 'targetTps' && groups.some((group) => keys.has(groupTimelineSeriesKey(group, 'targetTps')))) ||
            keys.has(series.key)
          )
        }
        if ((transactions ?? []).some((name) => keys.has(transactionChartSeriesKey(name, series.transactionMetric!)))) {
          return true
        }
        const groupMetric = transactionToGroupTimelineMetric(series.transactionMetric)
        if (groupMetric !== null && groups.some((group) => keys.has(groupTimelineSeriesKey(group, groupMetric)))) {
          return true
        }
        return keys.has(series.key)
      })
    }
    return graph.series.some((series) => keys.has(series.key))
  }
  if (transactions === undefined && graph.id === 'slaMisses') {
    if (keys.has('slaMissPct')) return true
    for (const key of keys) {
      if (key.endsWith(':slaMissPct') || key.endsWith(':slaEligible')) return true
    }
    return false
  }
  return graph.series.some((series) =>
    transactions !== undefined && graphSupportsTransactions(graph)
      ? series.transactionMetric !== undefined &&
        transactions.some((name) => keys.has(transactionChartSeriesKey(name, series.transactionMetric!)))
      : keys.has(series.key),
  )
}
