import { MISSING_VALUE, reportAcceptance, reportPopulationOverview, defaultReportPopulation, formatReportPercent, type MetricPopulation } from './reportPresentation'
import type {
  MetricsHistoryPoint,
  ReportAnnotations,
  RunArchiveBreachWindow,
  RunArchiveOverview,
  RunArchiveReport,
  RunArchiveReportKpiSet,
  RunArchiveSLARow,
} from '../../types'

export type ReportKpiID = 'avgLatency' | 'p95' | 'p99' | 'errorRate' | 'peakTps' | 'goalTps' | 'peakVusers'

export interface ReportKpi {
  id: ReportKpiID
  label: string
  value: string
  tone: 'neutral' | 'good' | 'warn' | 'danger'
  delta?: string
  deltaTone?: 'good' | 'warn' | 'danger' | 'neutral'
  sparkline: number[]
  /** A percentile's percentile_quality, marked when it is not exact. */
  percentileQuality?: string
}

export interface TimelineBreachWindow<T extends string | number = string> {
  start: T
  end: T
}

export interface BaselineDelta {
  label: string
  value: string
  tone: 'good' | 'warn' | 'danger' | 'neutral'
}

export interface BaselineOverviewDiff {
  avgLatency?: BaselineDelta
  p95?: BaselineDelta
  errorRate?: BaselineDelta
  peakTps?: BaselineDelta
  peakVusers?: BaselineDelta
}

function finite(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

export function formatNumber(value: number | undefined, digits = 0): string {
  if (!finite(value)) return MISSING_VALUE
  return value.toLocaleString(undefined, { maximumFractionDigits: digits, minimumFractionDigits: digits })
}

export function formatMs(value: number | undefined): string {
  if (!finite(value)) return MISSING_VALUE
  return `${formatMsValue(value)} ms`
}

// formatMsValue is formatMs without the unit, for table cells whose column
// header names it ("P95 (ms)"): whole milliseconds from 100 ms, one decimal
// below.
export function formatMsValue(value: number | undefined): string {
  if (!finite(value)) return MISSING_VALUE
  return formatNumber(value, value >= 100 ? 0 : 1)
}

// Throughput by the vocabulary's rule: one decimal from 1/s, two below it, and
// "<0.01" for a rate that is not zero.
function formatRate(value: number): string {
  return value > 0 && value < 0.01 ? `<${formatNumber(0.01, 2)}` : formatNumber(value, Math.abs(value) >= 1 ? 1 : 2)
}

export function formatPct(value: number | undefined, digits = 2): string {
  if (!finite(value)) return MISSING_VALUE
  return formatReportPercent(value, digits)
}

function signedDelta(value: number | undefined, unit: 'ms' | '%' | 'count', lowerIsBetter: boolean): { label?: string; tone?: ReportKpi['deltaTone'] } {
  if (!finite(value)) return {}
  if (value === 0) return { label: unit === 'ms' ? '0 ms' : unit === '%' ? '0 pp' : '0', tone: 'neutral' }
  const sign = value > 0 ? '+' : ''
  const label = unit === 'ms'
    ? `${sign}${formatMs(value)}`
    : unit === '%'
      ? `${sign}${formatNumber(value, 2)} pp`
      : `${sign}${formatNumber(value, 1)}`
  const improved = lowerIsBetter ? value < 0 : value > 0
  return { label, tone: improved ? 'good' : 'warn' }
}


function sparkline(history: MetricsHistoryPoint[], key: keyof MetricsHistoryPoint): number[] {
  return history
    .map(point => point[key])
    .filter(finite)
    .slice(-24)
}

export function buildBaselineOverviewDiff(current?: RunArchiveOverview, baseline?: RunArchiveOverview): BaselineOverviewDiff {
  if (!current || !baseline) return {}
  return {
    avgLatency: buildBaselineDelta(current.avg_response_ms - baseline.avg_response_ms, 'ms', true),
    p95: buildBaselineDelta((current.p95_ms ?? Number.NaN) - (baseline.p95_ms ?? Number.NaN), 'ms', true),
    errorRate: buildBaselineDelta(current.error_pct - baseline.error_pct, '%', true),
    peakTps: buildBaselineDelta(current.peak_tps - baseline.peak_tps, 'count', false),
    peakVusers: buildBaselineDelta(current.peak_active_vusers - baseline.peak_active_vusers, 'count', false),
  }
}

function buildBaselineDelta(value: number, unit: 'ms' | '%' | 'count', lowerIsBetter: boolean): BaselineDelta | undefined {
  const delta = signedDelta(value, unit, lowerIsBetter)
  if (!delta.label || !delta.tone) return undefined
  return { label: delta.label, value: delta.label, tone: delta.tone }
}

/**
 * The KPI set a page population reads from the report's server-computed
 * KPIs (EX5.1): script transactions when the page collapses transactions,
 * else the population's own.
 */
export function reportKpiKey(population: MetricPopulation, collapsingTransactions: boolean): string {
  return population === 'transaction' && collapsingTransactions ? 'script' : population
}

const SERVER_KPI_IDS: Record<string, ReportKpiID> = {
  avgResponseTime: 'avgLatency',
  p95: 'p95',
  p99: 'p99',
  errorRate: 'errorRate',
  throughputPeak: 'peakTps',
  throughput: 'goalTps',
  vusersPeak: 'peakVusers',
}

/**
 * The tiles of a server KPI set: the server's values and percentile sources,
 * formatted here, with the page's baseline deltas and sparklines. Nothing is
 * recomputed from the populations.
 */
function serverReportKpis(set: RunArchiveReportKpiSet, report: RunArchiveReport | null, history: MetricsHistoryPoint[], baselineDiff: BaselineOverviewDiff, metricHistory: MetricsHistoryPoint[]): ReportKpi[] {
  return set.kpis.flatMap((kpi): ReportKpi[] => {
    const id = SERVER_KPI_IDS[kpi.id]
    if (!id) return []
    const value = finite(kpi.value) ? kpi.value : undefined
    const percentileQuality = kpi.approximate && kpi.percentile_source && kpi.percentile_source !== 'exact' ? kpi.percentile_source : undefined
    switch (id) {
      case 'avgLatency':
        return [{ id, label: kpi.label, value: formatMs(value), tone: 'neutral', delta: baselineDiff.avgLatency?.label, deltaTone: baselineDiff.avgLatency?.tone, sparkline: sparkline(metricHistory, 'avgMs') }]
      case 'p95':
        return [{ id, label: kpi.label, value: formatMs(value), tone: value && value > 0 ? 'neutral' : 'warn', delta: baselineDiff.p95?.label, deltaTone: baselineDiff.p95?.tone, sparkline: sparkline(metricHistory, 'p95'), percentileQuality }]
      case 'p99':
        return [{ id, label: kpi.label, value: formatMs(value), tone: 'neutral', sparkline: sparkline(metricHistory, 'p99'), percentileQuality }]
      case 'errorRate':
        return [{ id, label: kpi.label, value: formatPct(value), tone: value === undefined ? 'neutral' : value ? 'danger' : 'good', delta: baselineDiff.errorRate?.label, deltaTone: baselineDiff.errorRate?.tone, sparkline: sparkline(metricHistory, 'errorPct') }]
      case 'peakTps':
        return [{ id, label: kpi.label, value: value === undefined ? MISSING_VALUE : `${formatRate(value)} /s`, tone: 'neutral', delta: baselineDiff.peakTps?.label, deltaTone: baselineDiff.peakTps?.tone, sparkline: sparkline(metricHistory, 'tps') }]
      case 'goalTps': {
        // The windows on and off target are the overview's goal attainment.
        const goal = goalAttainmentKpi(report?.overview?.goal_attainment, history)
        const target = finite(kpi.target) ? kpi.target : undefined
        const text = value === undefined || target === undefined ? MISSING_VALUE : `${formatRate(value)} / ${formatRate(target)} /s`
        return [goal ? { ...goal, label: kpi.label, value: text } : { id, label: kpi.label, value: text, tone: 'neutral', sparkline: sparkline(history, 'tps') }]
      }
      case 'peakVusers':
        return [{ id, label: kpi.label, value: formatNumber(value, 0), tone: 'neutral', delta: baselineDiff.peakVusers?.label, deltaTone: baselineDiff.peakVusers?.tone, sparkline: sparkline(history, 'vusers') }]
    }
    return []
  })
}

/**
 * The KPI tiles for a population. The report's server-computed set
 * (`kpis[kpiKey]`) is read when it is there; an older cached report without
 * it falls back, for one release, to deriving the tiles here.
 */
export function buildReportKpis(
  report: RunArchiveReport | null,
  history: MetricsHistoryPoint[],
  baselineDiff: BaselineOverviewDiff = {},
  population: MetricPopulation = defaultReportPopulation(report),
  metricHistory: MetricsHistoryPoint[] = history,
  kpiKey: string = population,
): ReportKpi[] {
  const serverSet = report?.kpis?.[kpiKey]
  if (serverSet) return serverReportKpis(serverSet, report, history, baselineDiff, metricHistory)
  // Fallback for reports cached before the server computed KPIs (remove after one release).
  const overview = reportPopulationOverview(report, population)
  const peakTps = overview?.peak_tps

  // Labels, units and rounding are the Run Results vocabulary's
  // (metricVocabulary.ts). They are written out here because this module is on
  // the Test execution route, which that table is kept off;
  // runReportVocabulary.test.ts holds the two together.
  return [
    {
      id: 'avgLatency',
      label: 'Avg response time',
      value: formatMs(overview?.avg_response_ms),
      tone: 'neutral',
      delta: baselineDiff.avgLatency?.label,
      deltaTone: baselineDiff.avgLatency?.tone,
      sparkline: sparkline(metricHistory, 'avgMs'),
    },
    {
      id: 'p95',
      label: 'P95 response time',
      value: formatMs(overview?.p95_ms),
      tone: overview?.p95_ms && overview.p95_ms > 0 ? 'neutral' : 'warn',
      delta: baselineDiff.p95?.label,
      deltaTone: baselineDiff.p95?.tone,
      sparkline: sparkline(metricHistory, 'p95'),
      percentileQuality: overview?.percentile_quality,
    },
    {
      id: 'p99',
      label: 'P99 response time',
      value: formatMs(overview?.p99_ms),
      tone: 'neutral',
      sparkline: sparkline(metricHistory, 'p99'),
      percentileQuality: overview?.percentile_quality,
    },
    {
      id: 'errorRate',
      label: 'Error rate',
      value: formatPct(overview?.error_pct),
      tone: !overview ? 'neutral' : overview.error_pct ? 'danger' : 'good',
      delta: baselineDiff.errorRate?.label,
      deltaTone: baselineDiff.errorRate?.tone,
      sparkline: sparkline(metricHistory, 'errorPct'),
    },
    goalAttainmentKpi(report?.overview?.goal_attainment, history) ?? {
      id: 'peakTps',
      label: 'Peak throughput',
      value: finite(peakTps) ? `${formatRate(peakTps)} /s` : MISSING_VALUE,
      tone: 'neutral',
      delta: baselineDiff.peakTps?.label,
      deltaTone: baselineDiff.peakTps?.tone,
      sparkline: sparkline(metricHistory, 'tps'),
    },
    {
      id: 'peakVusers',
      label: 'Peak VUsers',
      value: formatNumber(report?.overview?.peak_active_vusers, 0),
      tone: 'neutral',
      delta: baselineDiff.peakVusers?.label,
      deltaTone: baselineDiff.peakVusers?.tone,
      sparkline: sparkline(history, 'vusers'),
    },
  ]
}

// A goal or traffic-profile run leads with its target: the throughput it
// delivered against the throughput it was asked for, and how much of the run
// was on target. This takes the peak throughput card's place; the peak stays
// in Performance.
function goalAttainmentKpi(attainment: RunArchiveOverview['goal_attainment'], history: MetricsHistoryPoint[]): ReportKpi | undefined {
  if (!attainment || attainment.windows <= 0) return undefined
  const off = attainment.over_windows + attainment.under_windows
  const direction = attainment.over_windows > 0 && attainment.under_windows === 0 ? ' over'
    : attainment.under_windows > 0 && attainment.over_windows === 0 ? ' under'
      : off > 0 ? ' off' : ''
  return {
    id: 'goalTps',
    label: 'Throughput / target',
    value: `${formatRate(attainment.achieved_average_tps)} / ${formatRate(attainment.target_average_tps)} /s`,
    tone: off === 0 ? 'good' : off / attainment.windows > 0.2 ? 'warn' : 'neutral',
    delta: off === 0
      ? `On target (±${attainment.tolerance_pct}%) throughout`
      : `${off} of ${attainment.windows} ${attainment.window_seconds}-second windows${direction} target`,
    deltaTone: off === 0 ? 'good' : 'warn',
    sparkline: sparkline(history, 'tps'),
  }
}

export function effectiveReportVerdict(report: RunArchiveReport | null, annotations?: ReportAnnotations | null) {
  // Analyst sign-off is displayed separately and never changes acceptance.
  void annotations
  return reportAcceptance(report)
}

function median(values: number[]): number | undefined {
  if (!values.length) return undefined
  const sorted = [...values].sort((left, right) => left - right)
  const middle = Math.floor(sorted.length / 2)
  return sorted.length % 2 ? sorted[middle] : (sorted[middle - 1] + sorted[middle]) / 2
}

/**
 * The typical length of one interval in a summary history, in milliseconds:
 * the median recorded window, or the median spacing when the archive does
 * not record windows. Undefined for an untimed or unordered history.
 */
function typicalIntervalMs(summaryHistory: readonly MetricsHistoryPoint[]): number | undefined {
  if (summaryHistory.length < 2) return undefined
  const timed = summaryHistory.every((point, index) => finite(point.timestampMs) && (index === 0 || point.timestampMs! >= summaryHistory[index - 1].timestampMs!))
  if (!timed) return undefined
  const windows = summaryHistory.flatMap(point => finite(point.sampleWindowSeconds) && point.sampleWindowSeconds > 0 ? [point.sampleWindowSeconds * 1000] : [])
  const spacings = summaryHistory.slice(1).map((point, index) => point.timestampMs! - summaryHistory[index].timestampMs!).filter(spacing => spacing > 0)
  const typical = windows.length >= summaryHistory.length / 2 ? median(windows) : median(spacings)
  return typical && typical > 0 ? typical : undefined
}

/**
 * The time telemetry did not observe between two consecutive intervals: the
 * later one's window start minus the earlier one's end. An interval's counts
 * cover `sampleWindowSeconds` up to its timestamp (the typical interval when
 * not recorded).
 */
function unobservedMs(previous: MetricsHistoryPoint, point: MetricsHistoryPoint, typical: number): number {
  const window = finite(point.sampleWindowSeconds) && point.sampleWindowSeconds > 0 ? point.sampleWindowSeconds * 1000 : typical
  return point.timestampMs! - window - previous.timestampMs!
}

/** A sampled history's spacing past this many times its 99th-percentile spacing is an outage. */
export const SAMPLED_OUTAGE_FACTOR = 3
/** Fewer kept intervals than this give no reliable spacing percentile: nothing is marked. */
const SAMPLED_OUTAGE_MIN_POINTS = 50

/**
 * The spacing past which a downsampled history lost time. A normal spacing is
 * at most about one bucket, and buckets are equal, so the 99th percentile is
 * about a bucket while one outage (or a few, under 1% of spacings) does not
 * move it; three times that leaves a wide margin for unevenly placed extremes.
 */
export function sampledOutageThresholdMs(summaryHistory: readonly MetricsHistoryPoint[]): number | undefined {
  if (summaryHistory.length < SAMPLED_OUTAGE_MIN_POINTS) return undefined
  if (!summaryHistory.every((point, index) => finite(point.timestampMs) && (index === 0 || point.timestampMs! >= summaryHistory[index - 1].timestampMs!))) return undefined
  const spacings = summaryHistory.slice(1).map((point, index) => point.timestampMs! - summaryHistory[index].timestampMs!).sort((left, right) => left - right)
  const p99 = spacings[Math.floor(0.99 * (spacings.length - 1))]
  return p99 > 0 ? p99 * SAMPLED_OUTAGE_FACTOR : undefined
}

function lostIntervalMarker(at: number): MetricsHistoryPoint {
  return {
    time: new Date(at).toLocaleTimeString(),
    timestampMs: at,
    vusers: Number.NaN,
    tps: null,
    avgMs: null,
    errorPct: null,
    p50: null,
    p90: null,
    p95: null,
    p99: null,
    isGapBoundary: 1,
  }
}

function markSampledOutages(summaryHistory: MetricsHistoryPoint[]): MetricsHistoryPoint[] {
  const threshold = sampledOutageThresholdMs(summaryHistory)
  if (threshold === undefined) return summaryHistory
  const result: MetricsHistoryPoint[] = [summaryHistory[0]]
  for (let index = 1; index < summaryHistory.length; index++) {
    const previous = summaryHistory[index - 1]
    const point = summaryHistory[index]
    if (point.timestampMs! - previous.timestampMs! > threshold) result.push(lostIntervalMarker((previous.timestampMs! + point.timestampMs!) / 2))
    result.push(point)
  }
  return result.length === summaryHistory.length ? summaryHistory : result
}

/** At least one whole typical interval went unobserved between the two. */
function intervalLostBetween(previous: MetricsHistoryPoint, point: MetricsHistoryPoint, typical: number | undefined): boolean {
  return typical !== undefined && finite(previous.timestampMs) && finite(point.timestampMs) && unobservedMs(previous, point, typical) >= typical
}

/**
 * The run's interval summaries with a marker where telemetry lost a whole
 * interval: a row with no measured values (`isGapBoundary`, every performance
 * value null, VUsers NaN) that every performance lane breaks at.
 *
 * A lost interval is unobserved time of at least one typical interval
 * (typicalIntervalMs); shorter slips between windows are left as they are. A
 * paused run publishes no intervals while paused, so a pause reads as lost
 * time too: nothing was measured then either, and a gap says no more than that.
 *
 * A downsampled history (`sampled`) is a selection of intervals: the server
 * splits the run into equal-count buckets and keeps each bucket's first and
 * last interval and its extremes, so kept intervals are normally up to one
 * bucket apart and spaced unevenly. There a gap is marked only where the
 * spacing exceeds SAMPLED_OUTAGE_FACTOR times the 99th-percentile spacing, an
 * outage far longer than any bucket (sampledOutageThresholdMs).
 */
export function markLostIntervals(summaryHistory: MetricsHistoryPoint[], sampled = false): MetricsHistoryPoint[] {
  if (sampled) return markSampledOutages(summaryHistory)
  const typical = typicalIntervalMs(summaryHistory)
  if (typical === undefined) return summaryHistory
  const result: MetricsHistoryPoint[] = [summaryHistory[0]]
  for (let index = 1; index < summaryHistory.length; index++) {
    const previous = summaryHistory[index - 1]
    const point = summaryHistory[index]
    if (intervalLostBetween(previous, point, typical)) {
      result.push(lostIntervalMarker(previous.timestampMs! + unobservedMs(previous, point, typical) / 2))
    }
    result.push(point)
  }
  return result.length === summaryHistory.length ? summaryHistory : result
}

export function mergeTimelineHistory(summaryHistory: MetricsHistoryPoint[], resourceHistory: MetricsHistoryPoint[]): MetricsHistoryPoint[] {
  const byTimestamp = new Map<number, MetricsHistoryPoint>()
  summaryHistory.forEach(point => {
    if (typeof point.timestampMs === 'number') byTimestamp.set(point.timestampMs, { ...point })
  })
  resourceHistory.forEach(point => {
    if (typeof point.timestampMs !== 'number') return
    const existing = byTimestamp.get(point.timestampMs)
    byTimestamp.set(point.timestampMs, existing ? {
      ...existing,
      // Preserve an explicitly observed zero-load interval. Resource samples
      // fill a missing gauge only; they do not override the summary timeline.
      vusers: existing.vusers ?? point.vusers,
      cpuProcess: point.cpuProcess,
      cpuFree: point.cpuFree,
      memProcess: point.memProcess,
      memFree: point.memFree,
      netSent: point.netSent,
      netRecv: point.netRecv,
      diskRead: point.diskRead,
      diskWrite: point.diskWrite,
      cpuIOWait: point.cpuIOWait,
      cpuSteal: point.cpuSteal,
      gcPauseMs: point.gcPauseMs,
      containerCPUUsagePct: point.containerCPUUsagePct,
      containerCPUThrottledSecondsRate: point.containerCPUThrottledSecondsRate,
      containerMemoryUsagePct: point.containerMemoryUsagePct,
      containerOOMKillCountDelta: point.containerOOMKillCountDelta,
      netDropsPerSec: point.netDropsPerSec,
      netErrorsPerSec: point.netErrorsPerSec,
      tcpRetransmitsPerSec: point.tcpRetransmitsPerSec,
      diskIOTimePct: point.diskIOTimePct,
    } : {
      ...point,
      tps: Number.NaN,
      avgMs: Number.NaN,
      errorPct: Number.NaN,
      p50: Number.NaN,
      p90: Number.NaN,
      p95: Number.NaN,
      p99: Number.NaN,
      resourceSampleOnly: 1,
    })
  })
  return Array.from(byTimestamp.values()).sort((left, right) => (left.timestampMs ?? 0) - (right.timestampMs ?? 0))
}

export function alignBaselineTimeline(current: MetricsHistoryPoint[], baseline: MetricsHistoryPoint[]): MetricsHistoryPoint[] {
  if (current.length === 0 || baseline.length === 0) return current
  const orderedBaseline = baseline
    .filter(point => finite(point.timestampMs))
    .slice()
    .sort((left, right) => left.timestampMs! - right.timestampMs!)
  if (orderedBaseline.length === 0) return current
  const currentStart = current.find(point => finite(point.timestampMs))?.timestampMs
  if (currentStart === undefined) return current
  return current.map(point => {
    if (!finite(point.timestampMs)) return point
    const timestamp = orderedBaseline[0].timestampMs! + point.timestampMs! - currentStart
    if (timestamp > orderedBaseline[orderedBaseline.length - 1].timestampMs!) return point
    let low = 0
    let high = orderedBaseline.length
    while (low < high) {
      const middle = Math.floor((low + high) / 2)
      if (orderedBaseline[middle].timestampMs! < timestamp) low = middle + 1
      else high = middle
    }
    const after = orderedBaseline[low]
    const before = low > 0 ? orderedBaseline[low - 1] : undefined
    const nearest = !before
      ? after
      : !after
        ? before
        : timestamp - before.timestampMs! <= after.timestampMs! - timestamp ? before : after
    return nearest
      ? {
          ...point,
          baselineTps: nearest.tps,
          baselineAvgMs: nearest.avgMs,
          baselineP95: nearest.p95,
          baselineErrorPct: nearest.errorPct,
          baselineVusers: nearest.vusers,
        }
      : point
  })
}

export function buildBreachWindows(history: MetricsHistoryPoint[], p95SlaMs?: number, maxErrorPct?: number): TimelineBreachWindow[]
export function buildBreachWindows<T extends string | number>(history: MetricsHistoryPoint[], p95SlaMs: number | undefined, maxErrorPct: number | undefined, coordinate: (point: MetricsHistoryPoint) => T): TimelineBreachWindow<T>[]
export function buildBreachWindows(history: MetricsHistoryPoint[], p95SlaMs?: number, maxErrorPct?: number, coordinate: (point: MetricsHistoryPoint) => string | number = point => point.time): TimelineBreachWindow<string | number>[] {
  const windows: TimelineBreachWindow<string | number>[] = []
  let activeStart: string | number | undefined
  let activeEnd: string | number | undefined
  let slow = false // the last interval over a limit was over the P95 one

  // A lost interval ends a window: nothing says the breach held through it.
  // Loss is read from markLostIntervals' markers, not from the spacing here:
  // a downsampled history is spaced unevenly without losing anything, and is
  // left unmarked for that reason. An interval that was observed but measured
  // no response says nothing either way, and a window continues across it.
  const close = () => {
    if (activeStart !== undefined && activeEnd !== undefined) windows.push({ start: activeStart, end: activeEnd })
    activeStart = undefined
    activeEnd = undefined
  }
  history.forEach(point => {
    if (point.resourceSampleOnly === 1) return
    if (point.isGapBoundary === 1) {
      close()
      return
    }
    if (!finite(point.p95) && !finite(point.errorPct)) return
    const overP95 = finite(p95SlaMs) && finite(point.p95) && point.p95 > p95SlaMs
    if (overP95 || (finite(maxErrorPct) && finite(point.errorPct) && point.errorPct > maxErrorPct)) {
      slow = overP95 || (slow && point.responseNotTimed === 1)
      activeStart = activeStart ?? coordinate(point)
      activeEnd = coordinate(point)
      return
    }
    // No attempt was timed: nothing says the response time is under the limit again.
    if (slow && point.responseNotTimed === 1) return
    if (activeStart !== undefined && activeEnd !== undefined) {
      windows.push({ start: activeStart, end: activeEnd })
    }
    activeStart = undefined
    activeEnd = undefined
  })
  if (activeStart !== undefined && activeEnd !== undefined) windows.push({ start: activeStart, end: activeEnd })
  return windows
}

/**
 * The report's server-computed breach windows (EX5.3) when they apply to the
 * page's timeline: always for the P95 limit, which does not depend on what
 * the population counts; with an error-rate limit, only when the server
 * counted the error rate the way the timeline does (`basis`). Undefined
 * otherwise, and for an older report without them: the caller computes the
 * windows itself.
 */
export function serverBreachWindows(report: RunArchiveReport | null | undefined, basis: string): RunArchiveReport['breach_windows'] {
  const windows = report?.breach_windows
  if (!windows) return undefined
  if (finite(windows.max_error_pct) && windows.basis !== basis) return undefined
  return windows
}

/**
 * Server windows (epoch ms) clipped to a zoom window, the timeline's
 * visible first and last sample: a window that starts before the zoom
 * starts at it, one that ends after it ends there, and one outside it is
 * dropped. The same windows the timeline would find among the visible
 * samples alone.
 */
export function clipBreachWindows(windows: readonly RunArchiveBreachWindow[], from: number, to: number): TimelineBreachWindow<number>[] {
  if (!finite(from) || !finite(to) || to < from) return []
  return windows.flatMap(window => {
    const start = Math.max(window.start_ms, from)
    const end = Math.min(window.end_ms, to)
    return start <= end ? [{ start, end }] : []
  })
}

/** Server windows as the strip and timeline read them: epoch-ms bounds. */
export function breachWindowsAsTimeline(windows: readonly RunArchiveBreachWindow[]): TimelineBreachWindow<number>[] {
  return windows.map(window => ({ start: window.start_ms, end: window.end_ms }))
}

export function slaRowsForReport(report: RunArchiveReport | null): RunArchiveSLARow[] {
  return Object.values(report?.sla_rows || {}).sort((left, right) => {
    if (left.result_kind === right.result_kind) return right.volume - left.volume
    const rank: Record<string, number> = { fail: 3, warn: 2, pass: 1, na: 0 }
    return (rank[right.result_kind] ?? 0) - (rank[left.result_kind] ?? 0)
  })
}
