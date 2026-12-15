import type { MetricsHistoryPoint } from '../../../types'

/** The statistic a bar shows for every component. */
export type PhaseStat = 'avg' | 'p50' | 'p90' | 'p95' | 'p99'

export const PHASE_STATS: ReadonlyArray<{ value: PhaseStat; label: string }> = [
  { value: 'avg', label: 'Avg' },
  { value: 'p50', label: 'P50' },
  { value: 'p90', label: 'P90' },
  { value: 'p95', label: 'P95' },
  { value: 'p99', label: 'P99' },
]

export type PhaseComponentKey = 'dns' | 'connect' | 'tls' | 'server' | 'download'

export interface PhaseComponent {
  key: PhaseComponentKey
  label: string
  /** History-point field holding the interval average (testExecutionMetricsModel). */
  avgField: string
  /** The name used inside the percentile field (txDnsP95Ms: "Dns"). */
  fieldName: string
  /** The shared waterfall phase colour token, with its default (as the other phase charts). */
  color: string
}

export const PHASE_COMPONENTS: readonly PhaseComponent[] = [
  { key: 'dns', label: 'DNS', avgField: 'txDnsMs', fieldName: 'Dns', color: 'var(--chart-6)' },
  { key: 'connect', label: 'Connect', avgField: 'txConnectMs', fieldName: 'Connect', color: 'var(--chart-3)' },
  { key: 'tls', label: 'TLS', avgField: 'txTlsMs', fieldName: 'Tls', color: 'var(--chart-1)' },
  { key: 'server', label: 'Server (TTFB − setup)', avgField: 'txServerMs', fieldName: 'Server', color: 'var(--chart-5)' },
  { key: 'download', label: 'Download', avgField: 'txDownloadMs', fieldName: 'Download', color: 'var(--chart-2)' },
]

/** The time after setup of samples that never got a first byte: part of an average's total, not of a percentile's stack. */
export const NO_RESPONSE_COMPONENT = { label: 'No TTFB (unsplit)', field: 'txNoResponseMs', color: 'var(--text-muted)' } as const

/** The history-point field holding a component's percentile for an interval ("txDnsP95Ms"). */
export function phasePercentileField(component: PhaseComponent, stat: Exclude<PhaseStat, 'avg'>): string {
  return `tx${component.fieldName}${stat.toUpperCase()}Ms`
}

/** The field holding the interval's own total (every component together) at a statistic. */
export function phaseTotalField(stat: PhaseStat): string {
  return stat === 'avg' ? 'avgMs' : stat
}

const finite = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value)

export interface PhaseBar {
  startMs: number
  endMs: number
  /** Intervals drawn as this bar (more than one when zoomed out). */
  intervals: number
  /** A component's value; undefined where the interval did not report it. */
  parts: Partial<Record<PhaseComponentKey, number>>
  /** The unsplit remainder (Avg only). */
  noResponse?: number
  /** The interval's own total at the statistic, from the same interval(s). */
  total?: number
  /** The stacked height: the sum of the parts drawn. */
  stack: number
  /** True when a filter or missing-interval gap immediately precedes this bar. */
  afterGap?: boolean
}

export interface PhaseHistogram {
  bars: PhaseBar[]
  /** The most intervals any bar merges (1 when none merge). */
  mergedIntervals: number
  /** Whether any interval has averages / percentiles for any component. */
  avgAvailable: boolean
  percentilesAvailable: boolean
}

export interface PhaseHistogramOptions {
  /** Most bars to draw; neighbouring intervals merge past it. */
  maxBars?: number
  /** The page's zoom window, ms from `originMs`. */
  fromMs?: number
  toMs?: number
  /** Epoch ms of the run start (the zoom window's zero). */
  originMs?: number
  /** True when the server returned a downsampled selection of intervals. */
  sampled?: boolean
}

export const PHASE_HISTOGRAM_MAX_BARS = 240
/**
 * Maximum contiguous span of active (`vusers > 0`), zero-completion intervals
 * bridged into adjacent bars (think time, pacing, or requests exceeding one
 * tick). Longer total stalls still leave an honest break.
 */
export const MAX_ACTIVE_IDLE_BRIDGE_MS = 30_000
/**
 * Maximum ratio of inter-interval spacing to typical interval cadence for
 * unsampled runs before a break is drawn (bridges collector GC/DB hiccups such
 * as 2–5.2 s on a 1 s cadence while breaking on genuine pauses > 6 s).
 */
export const UNSAMPLED_PAUSE_GAP_FACTOR = 6

const PERCENTILE_TOTAL_FIELDS = ['p50', 'p90', 'p95', 'p99'] as const

interface Interval {
  startMs: number
  endMs: number
  point: MetricsHistoryPoint
  weight: number
  afterGap: boolean
}

function medianSorted(values: readonly number[]): number {
  const middle = Math.floor(values.length / 2)
  return values.length % 2 ? values[middle] : (values[middle - 1] + values[middle]) / 2
}

function isActiveZeroCompletionInterval(point: MetricsHistoryPoint): boolean {
  if (point.isGapBoundary) return false
  if (!finite(point.vusers) || point.vusers <= 0) return false
  if (finite(point.intervalAttempts) && point.intervalAttempts > 0) return false
  if (finite(point.tps) && point.tps > 0) return false
  if (finite(point.errorPct) && point.errorPct > 0) return false
  if (finite(point.avgMs) && point.avgMs > 0) return false
  return !PERCENTILE_TOTAL_FIELDS.some(key => finite(point[key]) && point[key]! > 0)
}

/** The intervals with a timestamp, each with the span it covers (its sample window, else the step from its neighbour). */
function intervalsOf(history: readonly MetricsHistoryPoint[], sampled = false): Interval[] {
  const sortedTimed = history
    .filter(point => finite(point.timestampMs))
    .sort((a, b) => (a.timestampMs! - b.timestampMs!) || ((a.isGapBoundary ? 0 : 1) - (b.isGapBoundary ? 0 : 1)))

  const timed: MetricsHistoryPoint[] = []
  for (const point of sortedTimed) {
    if (point.isGapBoundary) {
      timed.push(point)
      continue
    }
    const prev = timed[timed.length - 1]
    if (prev && !prev.isGapBoundary && prev.timestampMs === point.timestampMs) {
      timed[timed.length - 1] = point
    } else {
      timed.push(point)
    }
  }

  const continuousDeltas: number[] = []
  const allDeltas: number[] = []
  const windows: number[] = []
  let nonGapCount = 0
  let prevNonGapEnd: number | undefined
  let gapPending = false
  for (const point of timed) {
    if (point.isGapBoundary) {
      gapPending = true
      continue
    }
    nonGapCount += 1
    if (finite(point.sampleWindowSeconds) && point.sampleWindowSeconds > 0) {
      windows.push(point.sampleWindowSeconds * 1000)
    }
    const ts = point.timestampMs!
    if (prevNonGapEnd !== undefined) {
      const delta = ts - prevNonGapEnd
      if (delta > 0) {
        allDeltas.push(delta)
        if (!gapPending) continuousDeltas.push(delta)
      }
    }
    prevNonGapEnd = ts
    gapPending = false
  }
  const steps = (continuousDeltas.length ? continuousDeltas : allDeltas).sort((a, b) => a - b)
  const stepMedian = steps.length ? medianSorted(steps) : 1000
  const sortedWindows = windows.sort((a, b) => a - b)
  const typicalStep = !sampled && sortedWindows.length >= nonGapCount / 2 && sortedWindows.length > 0
    ? medianSorted(sortedWindows)
    : stepMedian
  // Downsampled long runs keep extrema next to bucket boundaries so most adjacent
  // deltas stay near 1s while normal bucket strides are much wider; use p99 for 10+ steps.
  const sampledP99 = sampled && steps.length >= 10 ? steps[Math.floor(0.99 * (steps.length - 1))] : stepMedian
  const sampledBase = Math.max(sampledP99, typicalStep)

  const intervals: Interval[] = []
  let afterGap = false
  let previousEndMs: number | undefined
  for (const point of timed) {
    if (point.isGapBoundary) {
      afterGap = true
      continue
    }
    const endMs = point.timestampMs!
    const windowMs = finite(point.sampleWindowSeconds) && point.sampleWindowSeconds > 0 ? point.sampleWindowSeconds * 1000 : undefined
    const effectiveWindow = windowMs ?? typicalStep
    let startMs: number
    if (sampled && !afterGap && previousEndMs !== undefined) {
      // Server-downsampled long runs bridge regular sampling strides, while genuine multi-stride pauses keep a gap.
      const maxContinuousSpan = Math.max(sampledBase, windowMs ?? 0) * 3
      startMs = endMs - previousEndMs <= maxContinuousSpan
        ? previousEndMs
        : Math.max(previousEndMs, endMs - effectiveWindow)
    } else if (previousEndMs === undefined) {
      startMs = endMs - effectiveWindow
    } else if (afterGap) {
      startMs = Math.max(previousEndMs, endMs - effectiveWindow)
    } else {
      // Only break when spacing exceeds UNSAMPLED_PAUSE_GAP_FACTOR times the cadence,
      // so normal collector/GC/DB hiccups and omitted distributed windows stay contiguous
      // while genuine pauses still break honestly.
      const maxContinuousSpan = Math.max(typicalStep, effectiveWindow) * UNSAMPLED_PAUSE_GAP_FACTOR
      startMs = endMs - previousEndMs <= maxContinuousSpan
        ? previousEndMs
        : Math.max(previousEndMs, endMs - effectiveWindow)
    }
    const clampedStart = Math.min(startMs, endMs)
    const intervalAfterGap = afterGap || (previousEndMs !== undefined && clampedStart > previousEndMs + 1)
    // What the interval's statistics weigh in a merged bar: its total attempts (including errors), else equal.
    const weight = finite(point.intervalAttempts) && point.intervalAttempts > 0
      ? point.intervalAttempts
      : (finite(point.tps) && point.tps > 0 && windowMs !== undefined
          ? (() => {
              const successes = point.tps * (windowMs / 1000)
              const errShare = finite(point.errorPct) && point.errorPct > 0 && point.errorPct < 100 ? point.errorPct / 100 : 0
              return successes / (1 - errShare)
            })()
          : 1)
    intervals.push({ startMs: clampedStart, endMs, point, weight, afterGap: intervalAfterGap })
    previousEndMs = endMs
    afterGap = false
  }
  return intervals
}

function partsOf(point: MetricsHistoryPoint, stat: PhaseStat): { parts: Partial<Record<PhaseComponentKey, number>>; noResponse?: number } {
  const parts: Partial<Record<PhaseComponentKey, number>> = {}
  for (const component of PHASE_COMPONENTS) {
    const value = stat === 'avg' ? point[component.avgField] : point[phasePercentileField(component, stat)]
    if (finite(value)) parts[component.key] = Math.max(0, value)
  }
  const unsplit = stat === 'avg' ? point[NO_RESPONSE_COMPONENT.field] : undefined
  return { parts, ...(finite(unsplit) && unsplit > 0 ? { noResponse: unsplit } : {}) }
}

const hasAnyPart = (parts: Partial<Record<PhaseComponentKey, number>>, noResponse: number | undefined) => noResponse !== undefined || Object.keys(parts).length > 0

/** One interval as a bar. */
function barOf(interval: Interval, stat: PhaseStat): PhaseBar | undefined {
  const { parts, noResponse } = partsOf(interval.point, stat)
  if (!hasAnyPart(parts, noResponse)) return undefined
  const total = interval.point[phaseTotalField(stat)]
  const stack = Object.values(parts).reduce((sum, value) => sum + value, 0) + (noResponse ?? 0)
  return { startMs: interval.startMs, endMs: interval.endMs, intervals: 1, parts, noResponse, total: finite(total) ? total : undefined, stack }
}

/**
 * Neighbouring bars drawn as one: an average is the mean weighted by the
 * intervals' completions; a percentile is the WORST interval's (the mean of
 * percentiles is not a percentile, and the peak is what a reader looks for).
 */
function mergeBars(bars: readonly PhaseBar[], weights: readonly number[], stat: PhaseStat): PhaseBar {
  const groupWeight = weights.reduce((sum, w) => sum + w, 0) || bars.length || 1
  const parts: Partial<Record<PhaseComponentKey, number>> = {}
  for (const component of PHASE_COMPONENTS) {
    const values = bars.flatMap((bar, index) => finite(bar.parts[component.key]) ? [{ value: bar.parts[component.key]!, weight: weights[index] }] : [])
    if (values.length === 0) continue
    parts[component.key] = stat === 'avg'
      ? values.reduce((sum, item) => sum + item.value * item.weight, 0) / groupWeight
      : Math.max(...values.map(item => item.value))
  }
  const noResponseValues = bars.flatMap((bar, index) => finite(bar.noResponse) ? [{ value: bar.noResponse, weight: weights[index] }] : [])
  const noResponse = noResponseValues.length && stat === 'avg'
    ? noResponseValues.reduce((sum, item) => sum + item.value * item.weight, 0) / groupWeight
    : undefined
  const totals = bars.flatMap((bar, index) => finite(bar.total) ? [{ value: bar.total, weight: weights[index] }] : [])
  const total = totals.length === 0 ? undefined : stat === 'avg'
    ? totals.reduce((sum, item) => sum + item.value * item.weight, 0) / totals.reduce((sum, item) => sum + item.weight, 0)
    : Math.max(...totals.map(item => item.value))
  const stack = Object.values(parts).reduce((sum, value) => sum + value, 0) + (noResponse ?? 0)
  return {
    startMs: bars[0].startMs,
    endMs: bars[bars.length - 1].endMs,
    intervals: bars.reduce((sum, bar) => sum + bar.intervals, 0),
    parts,
    noResponse,
    total,
    stack,
    ...(bars[0].afterGap ? { afterGap: true } : {}),
  }
}

/** Whether the given history recorded average or percentile component timings on any non-gap interval. */
export function phaseHistogramAvailability(history: readonly MetricsHistoryPoint[]): { avgAvailable: boolean; percentilesAvailable: boolean } {
  const timed = history.filter(point => finite(point.timestampMs) && !point.isGapBoundary)
  const avgAvailable = timed.some(point => {
    const { parts, noResponse } = partsOf(point, 'avg')
    return hasAnyPart(parts, noResponse)
  })
  const percentileStats: ReadonlyArray<Exclude<PhaseStat, 'avg'>> = ['p50', 'p90', 'p95', 'p99']
  const percentilesAvailable = timed.some(point => percentileStats.some(stat => Object.keys(partsOf(point, stat).parts).length > 0))
  return { avgAvailable, percentilesAvailable }
}

/**
 * The run's response time by component over time, one bar per sampling
 * interval (neighbours merge when there are more than maxBars). History points
 * carry the interval's per-phase averages (txDnsMs …) and, for runs that
 * recorded them, per-phase percentiles (txDnsP95Ms …).
 */
export function buildPhaseHistogram(history: readonly MetricsHistoryPoint[], stat: PhaseStat, options: PhaseHistogramOptions = {}): PhaseHistogram {
  const maxBars = Math.max(1, options.maxBars ?? PHASE_HISTOGRAM_MAX_BARS)
  const all = intervalsOf(history, options.sampled)
  const origin = options.originMs
  const inWindow = (interval: Interval) => {
    if (origin === undefined) return true
    if (finite(options.fromMs) && interval.endMs - origin < options.fromMs) return false
    if (finite(options.toMs) && interval.startMs - origin > options.toMs) return false
    return true
  }
  const { avgAvailable, percentilesAvailable } = phaseHistogramAvailability(history)

  const windowed = all.filter(inWindow)
  const drawable: Array<{ bar: PhaseBar; weight: number }> = []
  let gapPending = false
  let idle: { startMs: number; endMs: number } | undefined
  const bridgeIdleIntoPrev = (span: { startMs: number; endMs: number }, endTarget: number) => {
    if (drawable.length === 0) return false
    const prev = drawable[drawable.length - 1]
    if (span.startMs > prev.bar.endMs + 1) return false
    if (span.endMs - span.startMs > MAX_ACTIVE_IDLE_BRIDGE_MS) return false
    if (endTarget > prev.bar.endMs) {
      drawable[drawable.length - 1] = { ...prev, bar: { ...prev.bar, endMs: endTarget } }
    }
    return true
  }
  for (const interval of windowed) {
    if (interval.afterGap) {
      if (idle !== undefined && !gapPending) {
        bridgeIdleIntoPrev(idle, idle.endMs)
      }
      idle = undefined
      if (drawable.length > 0) gapPending = true
    }
    let bar = barOf(interval, stat)
    if (!bar) {
      if (isActiveZeroCompletionInterval(interval.point)) {
        if (!idle) {
          idle = { startMs: interval.startMs, endMs: interval.endMs }
        } else if (!interval.afterGap && interval.startMs <= idle.endMs + 1) {
          idle = { startMs: idle.startMs, endMs: interval.endMs }
        } else {
          if (drawable.length > 0) gapPending = true
          idle = { startMs: interval.startMs, endMs: interval.endMs }
        }
      } else {
        idle = undefined
        if (drawable.length > 0) gapPending = true
      }
      continue
    }
    if (idle !== undefined) {
      if (!gapPending && drawable.length > 0) {
        if (!(bar.startMs <= idle.endMs + 1 && bridgeIdleIntoPrev(idle, bar.startMs))) {
          gapPending = true
        }
      } else if (bar.startMs <= idle.endMs + 1 && idle.endMs - idle.startMs <= MAX_ACTIVE_IDLE_BRIDGE_MS) {
        bar = { ...bar, startMs: idle.startMs }
      }
      idle = undefined
    }
    drawable.push({ bar: gapPending ? { ...bar, afterGap: true } : bar, weight: interval.weight })
    gapPending = false
  }
  if (idle !== undefined && !gapPending) {
    bridgeIdleIntoPrev(idle, idle.endMs)
  }
  const chunk = Math.max(1, Math.ceil(drawable.length / maxBars))
  // Split into contiguous runs first so merging past maxBars never bridges a pause or filter gap.
  const runs: Array<typeof drawable> = []
  for (const item of drawable) {
    const current = runs[runs.length - 1]
    if (!current || item.bar.afterGap || item.bar.startMs > current[current.length - 1].bar.endMs + 1) {
      runs.push([item])
    } else {
      current.push(item)
    }
  }
  const bars: PhaseBar[] = []
  for (const run of runs) {
    for (let index = 0; index < run.length; index += chunk) {
      const group = run.slice(index, index + chunk)
      bars.push(group.length === 1 ? group[0].bar : mergeBars(group.map(item => item.bar), group.map(item => item.weight), stat))
    }
  }
  const mergedIntervals = bars.reduce((max, bar) => Math.max(max, bar.intervals), 1)
  return { bars, mergedIntervals, avgAvailable, percentilesAvailable }
}

/** The note under the chart for a statistic. */
export function phaseHistogramNote(stat: PhaseStat, mergedIntervals: number, sampled = false): string {
  const parts: string[] = []
  if (stat === 'avg') parts.push('Stack height is the interval average, so it matches the total line.')
  else parts.push(`Each component is its own ${stat.toUpperCase()}; percentiles do not add up, so the stack can be taller than the interval's ${stat.toUpperCase()} total (line).`)
  if (mergedIntervals > 1) parts.push(stat === 'avg'
    ? `Zoomed out: each bar is the mean of ${mergedIntervals} intervals; zoom in for every interval.`
    : `Zoomed out: each bar shows the highest of ${mergedIntervals} intervals; zoom in for every interval.`)
  if (sampled) parts.push('Long run: drawn from the downsampled interval history.')
  return parts.join(' ')
}
