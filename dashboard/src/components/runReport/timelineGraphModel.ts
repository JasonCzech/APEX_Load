import type { MetricsHistoryPoint } from '../../types'
import { transactionChartSeriesKey, type TransactionChartMetric } from '../transactionChartSeries'
import { metricLabel, metricUnit } from './metricVocabulary'

export const MAX_TIMELINE_GRAPHS = 6
export const MAX_TIMELINE_TRANSACTIONS = 12

interface TimelineSeries {
  key: string
  name: string
  transactionMetric?: TransactionChartMetric
  baselineKey?: string
}

/** A report section that opens with a graph by default (PT2.10): `time` is Where time goes. */
export type TimelineGraphSection = 'time'

export interface TimelineGraph {
  id: string
  title: string
  group: 'Performance' | 'Resources' | 'Diagnostics'
  unit: string
  series: TimelineSeries[]
  /** Drawn as stacked areas in series order; an interval with no value in any series is a gap, not zero. */
  stacked?: boolean
  /** Sections whose timeline shows this graph by default. */
  defaultIn?: readonly TimelineGraphSection[]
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
    title: 'Container CPU',
    group: 'Resources',
    unit: '%',
    series: [{ key: 'containerCPUUsagePct', name: 'CPU usage' }],
  },
  {
    id: 'containerMemory',
    title: 'Container Memory',
    group: 'Resources',
    unit: '%',
    series: [{ key: 'containerMemoryUsagePct', name: 'Memory usage' }],
  },
  {
    id: 'diskBusy',
    title: 'Disk Utilization',
    group: 'Resources',
    unit: '%',
    series: [{ key: 'diskIOTimePct', name: 'I/O time' }],
  },
  { id: 'gc', title: 'GC Pause', group: 'Diagnostics', unit: 'ms', series: [{ key: 'gcPauseMs', name: 'GC pause' }] },
  {
    id: 'networkPhases',
    title: 'Network Timing',
    group: 'Diagnostics',
    unit: 'ms',
    stacked: true,
    defaultIn: ['time'],
    // Stacked bottom to top in this order; the unsplit remainder stays last.
    series: [
      { key: 'txDnsMs', name: 'DNS' },
      { key: 'txConnectMs', name: 'Connect' },
      { key: 'txTlsMs', name: 'TLS' },
      { key: 'txServerMs', name: 'Server' },
      { key: 'txDownloadMs', name: 'Download' },
      { key: 'txNoResponseMs', name: 'No TTFB (unsplit)' },
    ],
  },
  {
    id: 'networkHealth',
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
    title: 'CPU throttling',
    group: 'Diagnostics',
    unit: 's/s',
    series: [{ key: 'containerCPUThrottledSecondsRate', name: 'Throttled time' }],
  },
  {
    id: 'oom',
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
      { key: 'errOther', name: 'Other' },
    ],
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

export const DEFAULT_TIMELINE_GRAPHS = ['vusers', 'throughput', 'latency', 'errors']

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

export function graphSupportsTransactions(graph: TimelineGraph): boolean {
  return graph.series.some((series) => series.transactionMetric !== undefined)
}

export function graphHasData(graph: TimelineGraph, keys: Set<string>, transactions?: string[]): boolean {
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
