import type { MetricsHistoryPoint } from '../../../types'
import type { TimelineBreachWindow } from '../runReportModel'
import { formatElapsed } from '../metricVocabulary'
import { sampleTimeline } from '../timelineSampling'

/** The most points the strip draws after sampling. */
export const RUN_SHAPE_MAX_POINTS = 300

/** A load level change, at an epoch millisecond like the history's timestampMs. */
export interface RunShapeStage {
  atMs: number
  label: string
}

/** A window of the run in milliseconds from the run start (PT1.13 from/to). */
export interface RunShapeWindow {
  from: number
  to: number
}

export type RunShapeMetric = 'p95' | 'errorPct'

export interface RunShapePoint {
  /** Epoch milliseconds. */
  t: number
  vusers: number | null
  value: number | null
}

function finite(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

/** The summary samples the strip reads: timed, not resource-only, in time order. */
export function runShapeHistory(history: readonly MetricsHistoryPoint[]): MetricsHistoryPoint[] {
  return history
    .filter(point => point.resourceSampleOnly !== 1 && finite(point.timestampMs))
    .slice()
    .sort((left, right) => left.timestampMs! - right.timestampMs!)
}

/**
 * The strip's points, at most 300: sampleTimeline keeps each bucket's
 * extremes, and the first sample of every gap (a missing VUser count or
 * value) is kept too, so a line or area breaks there instead of bridging it.
 */
export function runShapePoints(history: readonly MetricsHistoryPoint[], metric: RunShapeMetric): RunShapePoint[] {
  const timed = runShapeHistory(history)
  // VUsers is a level the run held, not a per-interval measurement: a lost
  // interval's marker carries no count but does not break the VUser area
  // (the level before it holds until the next sample, as on the timeline).
  const missing = (point: MetricsHistoryPoint | undefined, key: 'vusers' | RunShapeMetric) => point !== undefined && !(key === 'vusers' && point.isGapBoundary === 1) && !finite(point[key])
  const gapStarts = new Set(timed.filter((point, index) =>
    (missing(point, 'vusers') && !missing(timed[index - 1], 'vusers') && index > 0)
    || (missing(point, metric) && !missing(timed[index - 1], metric) && index > 0)
    || (index === 0 && (missing(point, 'vusers') || missing(point, metric)))))
  // sampleTimeline's budget is twice its width; leave room for the gap samples.
  const width = Math.max(16, (RUN_SHAPE_MAX_POINTS - gapStarts.size) / 2)
  const kept = new Set([...sampleTimeline(timed, ['vusers', metric], width), ...gapStarts])
  let sampled = timed.filter(point => kept.has(point))
  if (sampled.length > RUN_SHAPE_MAX_POINTS) {
    // A history that is mostly gaps: thin evenly.
    const stride = sampled.length / RUN_SHAPE_MAX_POINTS
    sampled = Array.from({ length: RUN_SHAPE_MAX_POINTS }, (_, index) => sampled[Math.min(sampled.length - 1, Math.round(index * stride))])
  }
  let level: number | null = null
  return sampled.map(point => {
    if (point.isGapBoundary !== 1) level = finite(point.vusers) ? point.vusers : null
    return {
      t: point.timestampMs!,
      vusers: level,
      value: finite(point[metric]) ? point[metric] as number : null,
    }
  })
}

/** More level changes than this is a continuous ramp, not stages: no ticks. */
export const RUN_SHAPE_MAX_STAGES = 24

const vuserText = (count: number) => `${count.toLocaleString()} VUser${count === 1 ? '' : 's'}`

/**
 * Load level changes read from the history itself. A level counts once it is
 * held for at least two samples; the short-lived counts between two held
 * levels are one ramp ("ramp 2→20 VUsers, 0:30–1:00"), and a blip that returns
 * to the level it left is no change. Past RUN_SHAPE_MAX_STAGES only levels
 * held for 5% of the samples count; still too many gives no ticks.
 */
export function runShapeStagesFromHistory(history: readonly MetricsHistoryPoint[], runStartMs?: number): RunShapeStage[] {
  const all = levelStages(history, runStartMs, 2)
  if (all.length <= RUN_SHAPE_MAX_STAGES) return all
  // A fine staircase: keep the levels held for at least 5% of the samples (its plateaus).
  const samples = runShapeHistory(history).filter(point => finite(point.vusers)).length
  const plateaus = levelStages(history, runStartMs, Math.max(3, Math.ceil(samples * 0.05)))
  return plateaus.length <= RUN_SHAPE_MAX_STAGES ? plateaus : []
}

function levelStages(history: readonly MetricsHistoryPoint[], runStartMs: number | undefined, minHeld: number): RunShapeStage[] {
  const timed = runShapeHistory(history).filter(point => finite(point.vusers))
  const origin = finite(runStartMs) ? runStartMs : timed[0]?.timestampMs ?? 0
  // Runs of one count, in time order.
  const runs: { count: number; startMs: number; samples: number }[] = []
  for (const point of timed) {
    const last = runs[runs.length - 1]
    if (last && last.count === point.vusers) last.samples += 1
    else runs.push({ count: point.vusers as number, startMs: point.timestampMs!, samples: 1 })
  }
  const stages: RunShapeStage[] = []
  let held: number | undefined
  let rampStartMs: number | undefined
  runs.forEach((run, index) => {
    // The first run is the start, held or not.
    if (index === 0) { held = run.count; return }
    if (run.samples < minHeld && index < runs.length - 1) { rampStartMs ??= run.startMs; return }
    if (run.count !== held) {
      const label = rampStartMs === undefined
        ? `${vuserText(run.count)} from ${formatElapsed(run.startMs - origin)}`
        : `ramp ${(held ?? 0).toLocaleString()}→${vuserText(run.count)}, ${formatElapsed(rampStartMs - origin)}–${formatElapsed(run.startMs - origin)}`
      stages.push({ atMs: rampStartMs ?? run.startMs, label })
      held = run.count
    }
    rampStartMs = undefined
  })
  return stages
}

/** The shortest smoothing window: a breach must hold for about this long to show. */
export const SUSTAINED_MIN_WINDOW_MS = 15_000
/** The strip lists at most this many breach windows as buttons. */
export const RUN_SHAPE_LISTED_BANDS = 6

/** The smoothing window for a run: 15 s, or 1% of its duration when that is longer. */
export function sustainedWindowMs(history: readonly MetricsHistoryPoint[]): number {
  const timed = runShapeHistory(history)
  const span = timed.length > 1 ? timed[timed.length - 1].timestampMs! - timed[0].timestampMs! : 0
  return Math.max(SUSTAINED_MIN_WINDOW_MS, span * 0.01)
}

/**
 * Windows where the metric stayed over its limit: each sample's value is the
 * rolling median of the samples within half a window on either side, and
 * windows closer together than the window are one. A per-second P95 that
 * flickers around the limit is one period, not hundreds. The bounds are
 * epoch milliseconds of samples.
 */
export function sustainedBreachWindows(history: readonly MetricsHistoryPoint[], metric: RunShapeMetric, limit: number, windowMs = sustainedWindowMs(history)): TimelineBreachWindow<number>[] {
  // A lost interval (markLostIntervals' marker) splits the run into
  // segments: no median reaches across one, and no period spans or merges
  // across it.
  const segments: Array<Array<{ t: number; value: number }>> = [[]]
  for (const point of runShapeHistory(history)) {
    if (point.isGapBoundary === 1) {
      if (segments[segments.length - 1].length) segments.push([])
      continue
    }
    if (finite(point[metric])) segments[segments.length - 1].push({ t: point.timestampMs!, value: point[metric] as number })
  }
  const half = windowMs / 2
  const merged: TimelineBreachWindow<number>[] = []
  for (const samples of segments) {
    const windows: TimelineBreachWindow<number>[] = []
    let left = 0
    let right = 0
    let open: TimelineBreachWindow<number> | undefined
    samples.forEach(sample => {
      while (samples[left].t < sample.t - half) left += 1
      while (right + 1 < samples.length && samples[right + 1].t <= sample.t + half) right += 1
      const around = samples.slice(left, right + 1).map(item => item.value).sort((a, b) => a - b)
      const middle = around.length / 2
      const median = around.length % 2 ? around[Math.floor(middle)] : (around[middle - 1] + around[middle]) / 2
      if (median > limit) {
        if (open) open.end = sample.t
        else open = { start: sample.t, end: sample.t }
      } else if (open) {
        windows.push(open)
        open = undefined
      }
    })
    if (open) windows.push(open)
    // Periods in one segment separated by less than the window are one.
    let first = true
    for (const window of windows) {
      const last = merged[merged.length - 1]
      if (!first && last && window.start - last.end < windowMs) last.end = window.end
      else merged.push({ ...window })
      first = false
    }
  }
  return merged
}

/** The windows the strip lists: the longest first, then in time order. */
export function listedBreachWindows(windows: readonly TimelineBreachWindow<number>[], limit = RUN_SHAPE_LISTED_BANDS): TimelineBreachWindow<number>[] {
  return [...windows].sort((a, b) => (b.end - b.start) - (a.end - a.start) || a.start - b.start).slice(0, limit)
}

/**
 * The window a click at epoch time `at` opens: the breach band under it, or
 * else the interval around the nearest point (from the point before it to the
 * point after it), in milliseconds from the run start.
 */
export function runShapeWindowAt(points: readonly RunShapePoint[], breachWindows: readonly TimelineBreachWindow<number>[], at: number, runStartMs: number): RunShapeWindow | null {
  if (points.length === 0) return null
  const band = breachWindows.find(window => at >= window.start && at <= window.end)
  if (band) return { from: band.start - runStartMs, to: band.end - runStartMs }
  let nearest = 0
  for (let index = 1; index < points.length; index += 1) {
    if (Math.abs(points[index].t - at) < Math.abs(points[nearest].t - at)) nearest = index
  }
  const from = points[Math.max(0, nearest - 1)].t
  const to = points[Math.min(points.length - 1, nearest + 1)].t
  return { from: from - runStartMs, to: to - runStartMs }
}

/**
 * The stepped VUser area, one closed shape per run of known counts: a
 * missing count ends the shape instead of bridging to the next one.
 */
export function steppedAreaPath(points: readonly RunShapePoint[], x: (t: number) => number, y: (value: number) => number, base: number, endT: number): string {
  const r = (value: number) => Math.round(value * 10) / 10
  let path = ''
  let open = false
  points.forEach((point, index) => {
    if (point.vusers === null) {
      if (open) path += `H${r(x(point.t))}V${base}Z`
      open = false
      return
    }
    path += open ? `H${r(x(point.t))}V${r(y(point.vusers))}` : `M${r(x(point.t))} ${base}V${r(y(point.vusers))}`
    open = true
    if (index === points.length - 1) path += `H${r(x(endT))}V${base}Z`
  })
  return path
}
