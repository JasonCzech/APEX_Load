// Metric SLA limits drawn on charts. Kept apart from metricSlaModel so the
// live run route, which draws the lines, does not load the authoring model.
import { latencySeriesKeyForTarget } from './latencySeries'

export type MetricSlaChartLineMode = 'total' | 'phases' | 'stability'

/** The plotted series a limit is judged against: a target's total, its TCP connect phase, jitter or success rate. */
export type MetricSlaChartLineSeries = 'total' | 'connect' | 'jitter' | 'success'

/** One limit on the Route Latency chart. `axis` right is the success-rate axis. */
export interface MetricSlaChartLine {
  /** Unique per drawn line (its placement, limit and pin), for React keys: two labels can read alike. */
  key: string
  axis: 'left' | 'right'
  mode: MetricSlaChartLineMode
  /** The series the limit belongs beside; the chart hides the line while that series is hidden. */
  series: MetricSlaChartLineSeries
  /** In the chart's stored unit (milliseconds for times). */
  y: number
  label: string
  /** The label when the chart shows times in seconds; absent for limits that are not times. */
  labelSeconds?: string
  /** Fail-severity limits are kept ahead of warnings when a chart has more than it can draw. */
  fail?: boolean
  /** Set when the SLA is pinned to one probed endpoint: the chart's series key for it. */
  targetKey?: string
  /** Set when the SLA is pinned to a target by name only. */
  targetName?: string
}

/** One limit on a monitor series plot. */
export interface MetricSlaMonitorLine {
  y: number
  label: string
}

export const MAX_METRIC_SLA_CHART_LINES = 3

/** One device SLA limit on a live device chart (Device CPU or Device memory). */
export interface MetricSlaDeviceChartLine {
  key: string
  /** The stored device series the limit judges: `cpu_pct` or `mem_pss_mb`. */
  metric: 'cpu_pct' | 'mem_pss_mb'
  /** Set when the SLA is pinned to one device label: the line belongs beside that device's series. */
  deviceLabel?: string
  y: number
  label: string
  fail?: boolean
}

/** The fields of a metric SLA a chart limit is drawn from. */
export interface MetricSlaLineSource {
  id?: string
  family?: string
  metric?: string
  unit?: string
  statistic?: string
  comparator?: string
  threshold?: number
  severity?: string
  source_id?: string
  pack?: string
  dimensions?: Record<string, string>
}

const MAX_PIN_LABEL_CHARS = 64

/** A pinned endpoint or target name for a label, shortened with "…" past 64 characters. */
function pinLabel(pinned: string): string {
  const chars = Array.from(pinned)
  return chars.length > MAX_PIN_LABEL_CHARS ? `${chars.slice(0, MAX_PIN_LABEL_CHARS - 1).join('')}…` : pinned
}

const COMPARATOR_SYMBOLS: Record<string, string> = { lt: '<', lte: '≤', gt: '>', gte: '≥', eq: '=', neq: '≠' }

type Placement = Pick<MetricSlaChartLine, 'axis' | 'mode' | 'series'> & { prefix?: string }

// The chart's per-target series plots the whole probe (probe_total_ms), so only
// that limit belongs beside it. latency_ms is the TCP connect time of an HTTP
// probe, and connect_ms that connect time itself: the phases view plots both as
// its TCP Connect row.
const TCP_CONNECT_PLACEMENT: Placement[] = [{ axis: 'left', mode: 'phases', series: 'connect', prefix: 'TCP Connect ' }]
const ROUTE_LATENCY_LINE_PLACEMENT: Record<string, Placement[]> = {
  probe_total_ms: [{ axis: 'left', mode: 'total', series: 'total' }, { axis: 'left', mode: 'phases', series: 'total' }],
  latency_ms: TCP_CONNECT_PLACEMENT,
  connect_ms: TCP_CONNECT_PLACEMENT,
  jitter_ms: [{ axis: 'left', mode: 'stability', series: 'jitter' }],
  probe_success_pct: [{ axis: 'right', mode: 'stability', series: 'success' }],
}

function trimmedNumber(value: number): string {
  return Number(value.toFixed(3)).toLocaleString()
}

function limitText(threshold: number, unit: string | undefined): string {
  const number = trimmedNumber(threshold)
  const trimmed = (unit ?? '').trim()
  if (!trimmed) return number
  if (trimmed === 'percent' || trimmed === '%') return `${number}%`
  return `${number} ${Array.from(trimmed).slice(0, 32).join('')}`
}

function comparatorPrefix(comparator: string | undefined): string {
  const symbol = COMPARATOR_SYMBOLS[comparator ?? ''] ?? ''
  return symbol ? `${symbol} ` : ''
}

/** "SLA ≤ 100 ms". */
export function metricSlaLineLabel(sla: Pick<MetricSlaLineSource, 'comparator' | 'threshold' | 'unit'>): string {
  return `SLA ${comparatorPrefix(sla.comparator)}${limitText(sla.threshold ?? 0, sla.unit)}`
}

function usableLimit(sla: MetricSlaLineSource): boolean {
  return typeof sla.threshold === 'number' && Number.isFinite(sla.threshold) && Boolean(COMPARATOR_SYMBOLS[sla.comparator ?? ''])
}

/**
 * Route Latency chart limits for a run's metric SLAs: probe total time on the
 * all-targets view and the phases Total row, route latency and connect time
 * (both the TCP connect time) on the phases TCP Connect row, jitter and probe
 * success on the Stability view.
 * The DNS, TLS and first-byte metrics get no line.
 */
export function metricSlaRouteLatencyLines(slas: readonly MetricSlaLineSource[] | null | undefined): MetricSlaChartLine[] {
  const lines: MetricSlaChartLine[] = []
  const seen = new Map<string, number>()
  for (const sla of slas ?? []) {
    if (sla.family !== 'network_latency' || !usableLimit(sla)) continue
    const placements = ROUTE_LATENCY_LINE_PLACEMENT[sla.metric ?? '']
    if (!placements) continue
    const dimensions = sla.dimensions ?? {}
    // A route latency series carries only its target and endpoint, so any other filter matches nothing.
    if (Object.keys(dimensions).some(key => key !== 'target' && key !== 'endpoint')) continue
    const endpoint = dimensions.endpoint?.trim()
    const target = dimensions.target?.trim()
    const pinned = endpoint || target
    const suffix = pinned ? ` · ${pinLabel(pinned)}` : ''
    const threshold = sla.threshold as number
    const isTime = (sla.unit ?? '').trim() === 'ms'
    for (const placement of placements) {
      const prefix = placement.prefix ?? ''
      const label = `${prefix}${metricSlaLineLabel(sla)}${suffix}`
      // Two targets whose long endpoints share a prefix read alike once shortened, but stay separate lines.
      const key = [placement.mode, placement.axis, placement.series, sla.comparator, threshold, endpoint ?? '', target ?? ''].join('\u0000')
      const fail = sla.severity !== 'warning'
      const kept = seen.get(key)
      if (kept !== undefined) {
        // A duplicate limit merges into the kept line; a fail severity on either keeps it ranked as a fail.
        if (fail && !lines[kept].fail) lines[kept] = { ...lines[kept], fail: true }
        continue
      }
      seen.set(key, lines.length)
      lines.push({
        key,
        axis: placement.axis,
        mode: placement.mode,
        series: placement.series,
        y: threshold,
        label,
        ...(isTime ? { labelSeconds: `${prefix}SLA ${comparatorPrefix(sla.comparator)}${trimmedNumber(threshold / 1000)} s${suffix}` } : {}),
        ...(fail ? { fail: true } : {}),
        ...(endpoint ? { targetKey: latencySeriesKeyForTarget({ name: target ?? '', endpoint }) } : {}),
        ...(target ? { targetName: target } : {}),
      })
    }
  }
  return lines
}

function linePriority(line: MetricSlaChartLine): number {
  return (line.targetKey || line.targetName ? 2 : 0) + (line.fail ? 0 : 1)
}

/**
 * The lines one view of the Route Latency chart draws, at most three: limits
 * on every target before pinned ones, fail severity before warnings. The
 * single-target views show a pinned line only while its target is the
 * selected one. `seriesShown` drops the lines whose series is hidden (on the
 * all-targets view, a pinned line's own target series), before the cap.
 */
export function visibleMetricSlaChartLines(
  lines: readonly MetricSlaChartLine[] | null | undefined,
  mode: MetricSlaChartLineMode,
  selected?: { key?: string; name?: string },
  seriesShown?: (line: MetricSlaChartLine) => boolean,
): MetricSlaChartLine[] {
  return (lines ?? [])
    .filter(line => line.mode === mode)
    .filter(line => {
      if (mode === 'total' || (!line.targetKey && !line.targetName)) return true
      return line.targetKey ? line.targetKey === selected?.key : line.targetName === selected?.name
    })
    .filter(line => !seriesShown || seriesShown(line))
    .map((line, index) => ({ line, index }))
    .sort((a, b) => linePriority(a.line) - linePriority(b.line) || a.index - b.index)
    .slice(0, MAX_METRIC_SLA_CHART_LINES)
    .map(entry => entry.line)
}

/**
 * The metric SLA limits that judge one plotted monitor series: same metric and
 * unit, the SLA's source pin (if any) on this source, and every SLA dimension
 * filter present on the series. Only average, minimum and maximum limits are
 * comparable with plotted values, and provider-pinned rules get no line.
 */
export function metricSlaMonitorLines(
  slas: readonly MetricSlaLineSource[] | null | undefined,
  series: { metric_name?: string; unit?: string; source?: string; pack?: string; dimensions?: Record<string, string> } | null | undefined,
): MetricSlaMonitorLine[] {
  if (!series?.metric_name) return []
  const lines: MetricSlaMonitorLine[] = []
  const seen = new Set<string>()
  for (const sla of slas ?? []) {
    if (sla.family !== 'monitor' || !usableLimit(sla)) continue
    // A provider-pinned rule is tied to one provider query and statistic, which a plotted series does not identify.
    if (sla.id?.startsWith('provider-pinned:')) continue
    if (sla.statistic !== 'avg' && sla.statistic !== 'min' && sla.statistic !== 'max') continue
    if (sla.metric !== series.metric_name || (sla.unit ?? '') !== (series.unit ?? '')) continue
    if (sla.source_id && sla.source_id !== series.source) continue
    if (sla.pack && series.pack && sla.pack !== series.pack) continue
    const filters = Object.entries(sla.dimensions ?? {})
    if (filters.some(([key, value]) => series.dimensions?.[key] !== value)) continue
    const label = metricSlaLineLabel(sla)
    if (seen.has(label)) continue
    seen.add(label)
    lines.push({ y: sla.threshold as number, label })
    if (lines.length >= MAX_METRIC_SLA_CHART_LINES) break
  }
  return lines
}

/**
 * Device SLA limits the live device charts can draw (MP7.2): CPU on Device
 * CPU, memory (PSS) on Device memory, judged by average or maximum, either
 * over every device or pinned to one device label. Crash, growth, battery
 * drop and janky-frame limits judge series these charts do not plot.
 */
export function metricSlaDeviceLines(slas: readonly MetricSlaLineSource[] | null | undefined): MetricSlaDeviceChartLine[] {
  const lines: MetricSlaDeviceChartLine[] = []
  const seen = new Map<string, number>()
  for (const sla of slas ?? []) {
    if (sla.family !== 'device' || !usableLimit(sla)) continue
    if (sla.metric !== 'cpu_pct' && sla.metric !== 'mem_pss_mb') continue
    if (sla.statistic !== 'avg' && sla.statistic !== 'max') continue
    const dimensions = sla.dimensions ?? {}
    if (Object.keys(dimensions).some(key => key !== 'device_label')) continue
    const deviceLabel = dimensions.device_label?.trim() || undefined
    const label = `${metricSlaLineLabel(sla)}${deviceLabel ? ` · ${pinLabel(deviceLabel)}` : ''}`
    const key = [sla.metric, sla.comparator, sla.threshold, deviceLabel ?? ''].join('\u0000')
    const fail = sla.severity !== 'warning'
    const kept = seen.get(key)
    if (kept !== undefined) {
      // As on the Route Latency chart: a duplicate limit merges, and a fail severity on either keeps it ranked as a fail.
      if (fail && !lines[kept].fail) lines[kept] = { ...lines[kept], fail: true }
      continue
    }
    seen.set(key, lines.length)
    lines.push({ key, metric: sla.metric, y: sla.threshold as number, label, ...(deviceLabel ? { deviceLabel } : {}), ...(fail ? { fail: true } : {}) })
  }
  return lines
}

/** The device lines one device chart draws, at most three: limits on every device first, fails before warnings. */
export function visibleMetricSlaDeviceLines(
  lines: readonly MetricSlaDeviceChartLine[] | null | undefined,
  metric: 'cpu_pct' | 'mem_pss_mb',
  deviceShown: (label: string) => boolean,
): MetricSlaDeviceChartLine[] {
  return (lines ?? [])
    .filter(line => line.metric === metric && (!line.deviceLabel || deviceShown(line.deviceLabel)))
    .map((line, index) => ({ line, index, rank: (line.deviceLabel ? 2 : 0) + (line.fail ? 0 : 1) }))
    .sort((a, b) => a.rank - b.rank || a.index - b.index)
    .slice(0, MAX_METRIC_SLA_CHART_LINES)
    .map(entry => entry.line)
}
