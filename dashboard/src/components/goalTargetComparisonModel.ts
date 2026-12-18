import type { MetricsHistoryPoint, RunArchiveGroupGoalAttainment } from '../types'
import type { GoalCalibrationConfig, GoalGroupCalibration } from '../types/goals'
import { GOAL_GAP_ALERT_PCT, throughputGapToTarget } from './goalThroughputModel'

// Target vs. achieved throughput for a goal or traffic-profile run, live and
// archived: the target staircase with a tolerance band, the TPS the run
// passed, the TPS it attempted (passed + failed) when it recorded failures,
// and its active VUsers. Windows are judged as the engine and the report
// judge them: 10 s, off target once the gap reaches the tolerance either way,
// and a window whose target is 0 (a paused stage) is not judged at all.

/** The live tolerance (the engine's alert gap); the report judges at 10 %. */
export const LIVE_GOAL_TOLERANCE_PCT = GOAL_GAP_ALERT_PCT
export const REPORT_GOAL_TOLERANCE_PCT = 10
export const GOAL_WINDOW_SECONDS = 10
/**
 * Attempted within this share of achieved is rounding, not failures: an
 * observer group's failures taken out of the run total can leave a few
 * hundredths behind.
 */
export const ATTEMPTED_RELATIVE_TOLERANCE = 0.001

/** The whole run, or one group by name. */
export type GoalComparisonScope = 'run' | string

export type GoalStanding = 'on' | 'under' | 'over'

/**
 * Where the 10-second windows start: at the first point with a target, as
 * the archive judges (a report), or at the run start, so windows stay put
 * while a live page drops its oldest points.
 */
export type GoalWindowAnchor = 'first-target' | 'origin'

export interface GoalComparisonPoint {
  /** Seconds since the run start (or the history's first sample when the start is unknown). */
  second: number
  time: string
  target?: number
  /** The tolerance band around the target: its floor, and its height above the floor. */
  bandLow?: number
  bandSpan?: number
  achieved?: number
  attempted?: number
  vusers?: number
  /** How the 10 s window this point falls in was judged (on unsmoothed values). */
  windowStanding?: GoalStanding
}

/** One judged 10 s window. */
export interface GoalComparisonWindow {
  index: number
  startSecond: number
  endSecond: number
  target: number
  achieved: number
  gapPct: number
  standing: GoalStanding
}

export interface GoalComparisonSeries {
  points: GoalComparisonPoint[]
  /** Whether any point attempted more than it passed. */
  hasAttempted: boolean
  hasVUsers: boolean
  /** The elapsed second the 10-second windows start at. */
  windowStartSecond: number
  /** The judged windows, on unsmoothed values, oldest first. */
  windows: GoalComparisonWindow[]
}

export interface GoalComparisonSeriesOptions {
  windowAnchor?: GoalWindowAnchor
  /**
   * The history no longer starts at the run start (a live page keeps its
   * newest points): the first window may hold only part of its points, so it
   * is not judged.
   */
  trimmed?: boolean
}

export interface GoalComparisonSummary {
  targetAverage: number
  achievedAverage: number
  attemptedAverage?: number
  /** (target − achieved) / target in percent: positive under, negative over. */
  gapPct?: number
  standing?: GoalStanding
  windows: number
  withinWindows: number
  overWindows: number
  underWindows: number
}

const finite = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value)

function groupValue(point: MetricsHistoryPoint, key: string): number | undefined {
  const value = (point as unknown as Record<string, unknown>)[key]
  return finite(value) ? value : undefined
}

/** The groups that carried a TPS target of their own at some point, in first-seen order. */
export function goalComparisonGroups(history: readonly MetricsHistoryPoint[]): string[] {
  const groups: string[] = []
  const seen = new Set<string>()
  for (const point of history) {
    for (const key of Object.keys(point)) {
      if (!key.endsWith('_targetTps')) continue
      const name = key.slice(0, -'_targetTps'.length)
      const target = groupValue(point, key)
      if (!seen.has(name) && target !== undefined && target > 0) {
        seen.add(name)
        groups.push(name)
      }
    }
  }
  return groups
}

/** Whether the history carries any TPS target: the comparison has nothing to show without one. */
export function hasGoalTarget(history: readonly MetricsHistoryPoint[]): boolean {
  return history.some(point => finite(point.targetTps) && point.targetTps > 0) || goalComparisonGroups(history).length > 0
}

function rawTarget(point: MetricsHistoryPoint, scope: GoalComparisonScope): number | undefined {
  const target = scope === 'run' ? point.targetTps : groupValue(point, `${scope}_targetTps`)
  return finite(target) && target >= 0 ? target : undefined
}

function pointHasTarget(point: MetricsHistoryPoint, scope: GoalComparisonScope): boolean {
  const target = rawTarget(point, scope)
  return target !== undefined && target > 0
}

/** Passed transactions/s, unrounded when the point kept the exact figure. */
function achievedOf(point: MetricsHistoryPoint, scope: GoalComparisonScope): number | undefined {
  if (scope === 'run') return finite(point.exactTps) ? point.exactTps : finite(point.tps) ? point.tps : undefined
  return groupValue(point, `${scope}_exactTps`) ?? groupValue(point, `${scope}_tps`)
}

function pointHasThroughput(point: MetricsHistoryPoint, scope: GoalComparisonScope): boolean {
  return pointHasTarget(point, scope) || achievedOf(point, scope) !== undefined
}

function pointSecond(point: MetricsHistoryPoint, index: number, origin: number | undefined): number {
  // Points before the origin keep their negative second: piled onto 0 they
  // would all count toward the first window and its trailing average.
  if (finite(point.timestampMs) && origin !== undefined) return (point.timestampMs - origin) / 1000
  if (finite(point.relativeMs)) return point.relativeMs / 1000
  return index
}

/** Whether attempted throughput really exceeds achieved, beyond rounding. */
export function attemptedExceedsAchieved(attempted: number | undefined, achieved: number | undefined): boolean {
  if (attempted === undefined || achieved === undefined) return false
  return attempted > achieved * (1 + ATTEMPTED_RELATIVE_TOLERANCE) + 1e-9
}

/**
 * Each 10 s window judged against its own target: averages of the points in
 * it that carry a target above 0. A window whose target is 0 throughout is
 * not judged (there is nothing to divide by), as the archive's judge skips it.
 */
export function judgeGoalWindows(points: readonly Pick<GoalComparisonPoint, 'second' | 'target' | 'achieved'>[], tolerancePct: number, windowStartSecond = 0): GoalComparisonWindow[] {
  const buckets = new Map<number, { target: number; achieved: number; samples: number }>()
  for (const point of points) {
    if (point.target === undefined || !(point.target > 0) || point.achieved === undefined || point.second < windowStartSecond) continue
    const index = Math.floor((point.second - windowStartSecond) / GOAL_WINDOW_SECONDS)
    const bucket = buckets.get(index) ?? { target: 0, achieved: 0, samples: 0 }
    bucket.target += point.target
    bucket.achieved += point.achieved
    bucket.samples++
    buckets.set(index, bucket)
  }
  const windows: GoalComparisonWindow[] = []
  for (const [index, bucket] of [...buckets.entries()].sort(([left], [right]) => left - right)) {
    const target = bucket.target / bucket.samples
    const achieved = bucket.achieved / bucket.samples
    const gapPct = throughputGapToTarget(achieved, target)
    if (gapPct === undefined) continue
    const startSecond = windowStartSecond + index * GOAL_WINDOW_SECONDS
    windows.push({
      index,
      startSecond,
      endSecond: startSecond + GOAL_WINDOW_SECONDS,
      target,
      achieved,
      gapPct,
      standing: gapPct >= tolerancePct ? 'under' : gapPct <= -tolerancePct ? 'over' : 'on',
    })
  }
  return windows
}

interface RawRow {
  second: number
  time: string
  target?: number
  achieved?: number
  attempted?: number
  vusers?: number
}

/** Each row's trailing average over `seconds`, weighted by the time each row covers. */
function timeWeightedAverages(rows: readonly RawRow[], seconds: number): Array<{ achieved?: number; attempted?: number }> {
  // A row covers the time since the row before it: a sampled archive keeps
  // one interval in many, and that interval stands for the gap it leaves.
  const durations = rows.map((row, index) => {
    const previous = index > 0 ? row.second - rows[index - 1].second : 0
    if (previous > 0) return previous
    const next = index + 1 < rows.length ? rows[index + 1].second - row.second : 0
    return next > 0 ? next : 1
  })
  return rows.map((row, index) => {
    const windowStart = row.second - seconds
    let weight = 0
    let achievedSum = 0
    let attemptedSum = 0
    for (let back = index; back >= 0; back--) {
      const candidate = rows[back]
      if (candidate.second <= windowStart) break
      if (candidate.achieved === undefined) continue
      const overlap = Math.min(candidate.second, row.second) - Math.max(candidate.second - durations[back], windowStart)
      if (!(overlap > 0)) continue
      weight += overlap
      achievedSum += candidate.achieved * overlap
      attemptedSum += (candidate.attempted ?? candidate.achieved) * overlap
    }
    return weight > 0 ? { achieved: achievedSum / weight, attempted: attemptedSum / weight } : {}
  })
}

/**
 * One row per history point for the scope. The run scope takes out groups
 * that carry no target of their own while others do (observer canaries,
 * groups a traffic profile does not map), as the engine's goal window does.
 * With `smoothSeconds`, achieved and attempted are trailing averages over
 * that many seconds, weighted by time (so a sampled archive still averages
 * the right span), as the engine steers on; without it they are raw. Windows
 * are always judged on raw values.
 *
 * Once the scope has a target, a point without one (a stage the profile
 * paused at 0, which the archive leaves out) has a target of 0, up to the
 * scope's last target: the line drops to 0 rather than bridging the pause.
 */
export function buildGoalComparisonSeries(
  history: readonly MetricsHistoryPoint[],
  scope: GoalComparisonScope,
  tolerancePct: number,
  smoothSeconds?: number,
  originMs?: number,
  options: GoalComparisonSeriesOptions = {},
): GoalComparisonSeries {
  const targetedGroups = new Set(goalComparisonGroups(history))
  // The elapsed axis counts from the run's start when known, else from the
  // history's first sample (not the first target: points before it would
  // otherwise all land on 0:00).
  const origin = finite(originMs) ? originMs : history.find(point => finite(point.timestampMs))?.timestampMs
  const firstTargetIndex = history.findIndex(point => pointHasTarget(point, 'run'))
  const firstTarget = firstTargetIndex >= 0 ? history[firstTargetIndex] : undefined
  const anchorAtOrigin = options.windowAnchor === 'origin' && finite(originMs)
  const windowStartSecond = anchorAtOrigin ? 0 : firstTarget ? pointSecond(firstTarget, firstTargetIndex, origin) : 0
  let scopeFirst = -1
  let scopeLast = -1
  history.forEach((point, index) => {
    if (!pointHasTarget(point, scope)) return
    if (scopeFirst < 0) scopeFirst = index
    scopeLast = index
  })
  const targetAt = (point: MetricsHistoryPoint, index: number): number | undefined => {
    if (scopeFirst < 0 || index < scopeFirst) return undefined
    const target = rawTarget(point, scope)
    if (target !== undefined) return target
    return index <= scopeLast ? 0 : undefined
  }

  const raw: RawRow[] = []
  history.forEach((point, index) => {
    // A resource-only sample (merged between summaries) has no throughput:
    // as a row it would break the band and add blank table rows.
    if (!pointHasThroughput(point, scope)) return
    const second = pointSecond(point, index, origin)
    const target = targetAt(point, index)
    if (scope === 'run') {
      let achieved = achievedOf(point, 'run')
      let attempted = finite(point.attemptedTps) && point.attemptedTps > 0 ? point.attemptedTps : achieved
      let vusers = finite(point.vusers) ? point.vusers : undefined
      if (targetedGroups.size > 0) {
        for (const key of Object.keys(point)) {
          if (!key.endsWith('_tps')) continue
          const name = key.slice(0, -'_tps'.length)
          if (targetedGroups.has(name)) continue
          const groupTps = achievedOf(point, name) ?? 0
          const groupAttempted = groupValue(point, `${name}_attemptedTps`) ?? groupTps
          if (achieved !== undefined) achieved = Math.max(0, achieved - groupTps)
          if (attempted !== undefined) attempted = Math.max(0, attempted - groupAttempted)
          const groupVUsers = groupValue(point, `${name}_vusers`)
          if (vusers !== undefined && groupVUsers !== undefined) vusers = Math.max(0, vusers - groupVUsers)
        }
      }
      raw.push({ second, time: point.time, target, achieved, attempted, vusers })
      return
    }
    const achieved = achievedOf(point, scope)
    const attempted = groupValue(point, `${scope}_attemptedTps`) ?? achieved
    raw.push({ second, time: point.time, target, achieved, attempted, vusers: groupValue(point, `${scope}_vusers`) })
  })

  let windows = judgeGoalWindows(raw, tolerancePct, windowStartSecond)
  if (options.trimmed && windows.length > 0) windows = windows.slice(1)
  const standingByIndex = new Map(windows.map(window => [window.index, window.standing]))
  const smoothed = smoothSeconds && smoothSeconds > 0 ? timeWeightedAverages(raw, smoothSeconds) : undefined

  let hasAttempted = false
  let hasVUsers = false
  const points = raw.map((row, index): GoalComparisonPoint => {
    const achieved = smoothed ? smoothed[index].achieved : row.achieved
    const attempted = smoothed ? smoothed[index].attempted : row.attempted
    const out: GoalComparisonPoint = { second: row.second, time: row.time }
    if (row.target !== undefined) {
      out.target = row.target
      const tolerance = row.target * tolerancePct / 100
      out.bandLow = Math.max(0, row.target - tolerance)
      out.bandSpan = row.target + tolerance - out.bandLow
    }
    if (achieved !== undefined) out.achieved = achieved
    // Attempted is drawn only where it differs: failures were recorded.
    if (achieved !== undefined && attemptedExceedsAchieved(attempted, achieved)) {
      out.attempted = attempted
      hasAttempted = true
    }
    if (row.vusers !== undefined) {
      out.vusers = row.vusers
      hasVUsers = true
    }
    if (row.second >= windowStartSecond) {
      const standing = standingByIndex.get(Math.floor((row.second - windowStartSecond) / GOAL_WINDOW_SECONDS))
      if (standing) out.windowStanding = standing
    }
    return out
  })
  return { points, hasAttempted, hasVUsers, windowStartSecond, windows }
}

function summaryFrom(points: readonly GoalComparisonPoint[], windows: readonly GoalComparisonWindow[], tolerancePct: number, windowStartSecond: number): GoalComparisonSummary | undefined {
  const judged = new Set(windows.map(window => window.index))
  let target = 0
  let achieved = 0
  let attempted = 0
  let samples = 0
  let failures = false
  for (const point of points) {
    if (point.target === undefined || !(point.target > 0) || point.achieved === undefined || point.second < windowStartSecond) continue
    if (!judged.has(Math.floor((point.second - windowStartSecond) / GOAL_WINDOW_SECONDS))) continue
    target += point.target
    achieved += point.achieved
    attempted += point.attempted ?? point.achieved
    if (point.attempted !== undefined) failures = true
    samples++
  }
  if (samples === 0) return undefined
  const summary: GoalComparisonSummary = {
    targetAverage: target / samples,
    achievedAverage: achieved / samples,
    windows: windows.length,
    withinWindows: windows.filter(window => window.standing === 'on').length,
    overWindows: windows.filter(window => window.standing === 'over').length,
    underWindows: windows.filter(window => window.standing === 'under').length,
  }
  if (failures) summary.attemptedAverage = attempted / samples
  summary.gapPct = throughputGapToTarget(summary.achievedAverage, summary.targetAverage)
  summary.standing = summary.gapPct === undefined ? undefined : Math.abs(summary.gapPct) >= tolerancePct ? (summary.gapPct > 0 ? 'under' : 'over') : 'on'
  return summary
}

/**
 * The scope's attainment over unsmoothed points: averages over the points
 * that carried a target above 0, and each 10 s window judged against its own
 * target.
 */
export function summarizeGoalComparison(points: readonly GoalComparisonPoint[], tolerancePct: number, windowStartSecond = 0): GoalComparisonSummary | undefined {
  return summaryFrom(points, judgeGoalWindows(points, tolerancePct, windowStartSecond), tolerancePct, windowStartSecond)
}

/** The attainment of an unsmoothed series, over the windows it judged. */
export function summarizeGoalSeries(series: GoalComparisonSeries, tolerancePct: number): GoalComparisonSummary | undefined {
  return summaryFrom(series.points, series.windows, tolerancePct, series.windowStartSecond)
}

/** The archive's attainment figures that the summary tiles show. */
export type ArchivedGoalAttainment = Pick<RunArchiveGroupGoalAttainment, 'target_average_tps' | 'achieved_average_tps' | 'attempted_average_tps' | 'windows' | 'within_windows' | 'over_windows' | 'under_windows'>

/**
 * The summary as the archive judged it, for a report: the archive covers the
 * report's interval scope and every interval, where the history a page holds
 * may be downsampled.
 */
export function summaryFromArchivedAttainment(attainment: ArchivedGoalAttainment | undefined, tolerancePct: number): GoalComparisonSummary | undefined {
  if (!attainment || !(attainment.windows > 0)) return undefined
  const summary: GoalComparisonSummary = {
    targetAverage: attainment.target_average_tps,
    achievedAverage: attainment.achieved_average_tps,
    windows: attainment.windows,
    withinWindows: attainment.within_windows,
    overWindows: attainment.over_windows,
    underWindows: attainment.under_windows,
  }
  if (attainment.attempted_average_tps !== undefined) summary.attemptedAverage = attainment.attempted_average_tps
  summary.gapPct = throughputGapToTarget(summary.achievedAverage, summary.targetAverage)
  summary.standing = summary.gapPct === undefined ? undefined : Math.abs(summary.gapPct) >= tolerancePct ? (summary.gapPct > 0 ? 'under' : 'over') : 'on'
  return summary
}

/**
 * The history inside a report window: `fromMs`/`toMs` are elapsed
 * milliseconds from `originMs` (the page's view state), and a VUsers range
 * keeps the intervals whose active VUsers fall in it, as the server's
 * interval scope does. Points without a timestamp are kept only when no
 * time window is set.
 */
export function goalHistoryInWindow(
  history: readonly MetricsHistoryPoint[],
  window: { originMs?: number; fromMs?: number; toMs?: number; vusersMin?: number; vusersMax?: number },
): readonly MetricsHistoryPoint[] {
  const { originMs, fromMs, toMs, vusersMin, vusersMax } = window
  const timed = finite(originMs) && (finite(fromMs) || finite(toMs))
  const loads = finite(vusersMin) || finite(vusersMax)
  if (!timed && !loads) return history
  const start = timed && finite(fromMs) ? originMs! + fromMs : undefined
  const end = timed && finite(toMs) ? originMs! + toMs : undefined
  return history.filter(point => {
    if (timed) {
      if (!finite(point.timestampMs)) return false
      if (start !== undefined && point.timestampMs < start) return false
      if (end !== undefined && point.timestampMs > end) return false
    }
    if (loads) {
      if (!finite(point.vusers)) return false
      if (finite(vusersMin) && point.vusers < vusersMin) return false
      if (finite(vusersMax) && point.vusers > vusersMax) return false
    }
    return true
  })
}

/** "45 s", "12 min", "1 h 23 min": a span for a label. */
export function formatGoalSpan(seconds: number): string {
  const total = Math.max(0, Math.round(seconds))
  if (total < 60) return `${total} s`
  const minutes = Math.floor(total / 60)
  if (minutes < 60) return `${minutes} min`
  const hours = Math.floor(minutes / 60)
  const rest = minutes % 60
  return rest > 0 ? `${hours} h ${rest} min` : `${hours} h`
}

/** The span a series covers, first point to last, in seconds. */
export function goalSeriesSpanSeconds(series: Pick<GoalComparisonSeries, 'points'>): number {
  const { points } = series
  return points.length > 1 ? points[points.length - 1].second - points[0].second : 0
}

/** The calibration chip: what the run's calibration receipts say. */
export interface GoalCalibrationChip {
  label: string
  tone: 'good' | 'neutral' | 'warning'
  /** A longer sentence for the chip's accessible description. */
  detail: string
}

/** The cycle pacing holds a group to, when the run applied one. */
function appliedCycleMs(receipt: GoalGroupCalibration): number | undefined {
  if (!receipt.pacing_applied) return undefined
  const cycle = finite(receipt.applied_cycle_ms) && receipt.applied_cycle_ms > 0 ? receipt.applied_cycle_ms : receipt.calibrated_cycle_ms
  return finite(cycle) && cycle > 0 ? cycle : undefined
}

const msText = (value: number) => `${Math.round(value).toLocaleString('en-US')} ms`

/**
 * "Calibrated · 1,250 ms cycle" from the receipts whose cycle the run applied
 * as pacing, "Calibrated · pacing not applied" when it applied none (the
 * calibrated cycle is then not in force, so it is not shown), "Calibration
 * skipped" when every group deferred, "Calibration off" when receipts are
 * stored but calibration is disabled, and "Uncalibrated" when the run has
 * none. `scope` narrows to one group; `groupNames` (the run's groups) leaves
 * out receipts of groups the run no longer has.
 */
export function goalCalibrationChip(calibration: GoalCalibrationConfig | null | undefined, scope: GoalComparisonScope = 'run', groupNames?: readonly string[]): GoalCalibrationChip {
  const named = (name: string, receipt: GoalGroupCalibration, wanted: string) => name === wanted || receipt.group === wanted
  // No names means the caller does not know the run's groups: nothing is left out.
  const current = groupNames && groupNames.length > 0 ? groupNames : undefined
  const receipts = Object.entries(calibration?.groups ?? {})
    .filter(([name, receipt]) => !current || current.some(group => named(name, receipt, group)))
    .filter(([name, receipt]) => scope === 'run' || named(name, receipt, scope))
    .map(([, receipt]) => receipt)
  if (receipts.length === 0) {
    return { label: 'Uncalibrated', tone: 'neutral', detail: 'The run started without a load calibration: VUsers were sized from the scenario.' }
  }
  if (calibration?.pre_run_mode === 'disabled') {
    return { label: 'Calibration off', tone: 'neutral', detail: 'Calibration was off for this run: no calibrated pacing or starting VUsers were applied.' }
  }
  const calibrated = receipts.filter(receipt => !receipt.deferred)
  const deferred = receipts.length - calibrated.length
  if (calibrated.length === 0) {
    const reason = receipts.find(receipt => receipt.deferred_reason)?.deferred_reason
    return { label: 'Calibration skipped', tone: 'warning', detail: `Calibration was skipped${reason ? `: ${reason}` : ''}. The run ran uncalibrated.` }
  }
  const cycles = calibrated.map(appliedCycleMs).filter((value): value is number => value !== undefined)
  const unpaced = calibrated.filter(receipt => appliedCycleMs(receipt) === undefined)
  const low = cycles.length ? Math.min(...cycles) : undefined
  const high = cycles.length ? Math.max(...cycles) : undefined
  const cycleText = low === undefined || high === undefined ? '' : low === high ? `${msText(low)} cycle` : `${msText(low)}–${msText(high)} cycles`
  const unpacedText = unpaced.length === 0 ? '' : cycles.length === 0 ? 'pacing not applied' : `pacing not applied for ${unpaced.length}`
  const groups = calibrated.map(receipt => receipt.group).filter(Boolean).join(', ')
  const unpacedReason = unpaced.find(receipt => receipt.pacing_skipped_reason)?.pacing_skipped_reason
  const unpacedGroups = unpaced.map(receipt => receipt.group).filter(Boolean).join(', ')
  const detail = [
    `Load was calibrated before the run${groups ? ` for ${groups}` : ''}${cycleText ? `, with a ${cycleText.replace(' cycles', ' cycle')} per iteration applied as pacing` : ''}.`,
    unpaced.length > 0 ? `The calibrated cycle was not applied as pacing${cycles.length > 0 && unpacedGroups ? ` for ${unpacedGroups}` : ''}${unpacedReason ? `: ${unpacedReason}` : ''}.` : '',
    deferred > 0 ? `${deferred} group${deferred === 1 ? '' : 's'} ran uncalibrated.` : '',
  ].filter(Boolean).join(' ')
  return {
    label: ['Calibrated', cycleText, unpacedText, deferred > 0 ? `${deferred} skipped` : ''].filter(Boolean).join(' · '),
    tone: deferred > 0 ? 'warning' : unpaced.length > 0 ? 'neutral' : 'good',
    detail,
  }
}

/**
 * The most history points the controller keeps for a run
 * (maxManagedTestHistory, pkg/api/runner.go). A page may ask for more and
 * still receive only these.
 */
export const SERVER_RUN_HISTORY_LIMIT = 3600

/** The least slack between the run start and its first point before the history counts as partial. */
const HISTORY_START_TOLERANCE_MS = 5000

/**
 * Whether the history is only part of the run, so its span must not be
 * labelled "Whole run": its first point starts later than the run did (by
 * more than two sample intervals, and at least 5 s), or it has as many points
 * as the page or the controller keeps. The start is checked because either
 * side may drop old points before the count reaches a limit (the controller
 * also limits history by size).
 */
export function goalHistoryIsPartial(history: readonly Pick<MetricsHistoryPoint, 'timestampMs'>[], originMs: number | undefined, pageLimit: number): boolean {
  if (history.length === 0) return false
  if (history.length >= Math.min(pageLimit, SERVER_RUN_HISTORY_LIMIT)) return true
  if (!finite(originMs)) return false
  const times = history.map(point => point.timestampMs).filter(finite)
  if (times.length === 0) return false
  const gaps: number[] = []
  for (let index = 1; index < times.length; index++) {
    const gap = times[index] - times[index - 1]
    if (gap > 0) gaps.push(gap)
  }
  gaps.sort((left, right) => left - right)
  const interval = gaps.length > 0 ? gaps[Math.floor(gaps.length / 2)] : 0
  return times[0] - originMs > Math.max(HISTORY_START_TOLERANCE_MS, 2 * interval)
}

/** One stage of a run's planned throughput: its target over an elapsed span. */
export interface PlannedThroughputStage {
  fromSecond: number
  toSecond: number
  targetTps: number
}

const sameDisplayedTps = (left: number, right: number) => (left >= 100 || right >= 100 ? Math.round(left) === Math.round(right) : Math.round(left * 10) === Math.round(right * 10))

/**
 * The run's planned throughput as the targets it recorded: one stage per run
 * of targets that read the same, from the first target to the last point.
 */
export function plannedThroughputStages(history: readonly MetricsHistoryPoint[], originMs?: number): PlannedThroughputStage[] {
  const { points } = buildGoalComparisonSeries(history, 'run', 0, undefined, originMs)
  const stages: PlannedThroughputStage[] = []
  for (const point of points) {
    if (point.target === undefined) continue
    const last = stages[stages.length - 1]
    if (last && sameDisplayedTps(last.targetTps, point.target)) {
      last.toSecond = point.second
      continue
    }
    if (last) last.toSecond = point.second
    stages.push({ fromSecond: point.second, toSecond: point.second, targetTps: point.target })
  }
  return stages
}
