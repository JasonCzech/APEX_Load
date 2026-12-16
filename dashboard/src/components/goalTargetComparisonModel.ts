import type { MetricsHistoryPoint, RunArchiveGroupGoalAttainment } from '../types'
import { GOAL_GAP_ALERT_PCT, throughputGapToTarget } from './goalThroughputModel'

// Target vs. achieved throughput for a goal or traffic-profile run, live and
// archived: the target staircase with a tolerance band, the TPS the run
// passed, the TPS it attempted (passed + failed) when it recorded failures,
// and its active VUsers. Windows are judged as the engine and the report
// judge them: 10 s, off target once the gap reaches the tolerance either way.

/** The live tolerance (the engine's alert gap); the report judges at 10 %. */
export const LIVE_GOAL_TOLERANCE_PCT = GOAL_GAP_ALERT_PCT
export const REPORT_GOAL_TOLERANCE_PCT = 10
export const GOAL_WINDOW_SECONDS = 10

/** The whole run, or one group by name. */
export type GoalComparisonScope = 'run' | string

export interface GoalComparisonPoint {
  /** Seconds since the first point with a target. */
  second: number
  time: string
  target?: number
  /** The tolerance band around the target: its floor, and its height above the floor. */
  bandLow?: number
  bandSpan?: number
  achieved?: number
  attempted?: number
  vusers?: number
}

export interface GoalComparisonSeries {
  points: GoalComparisonPoint[]
  /** Whether any point attempted more than it passed. */
  hasAttempted: boolean
  hasVUsers: boolean
  /**
   * The elapsed second the 10-second windows start at: the first point where
   * the run has a target, as the archive judges, whatever the scope or axis
   * origin.
   */
  windowStartSecond: number
}

export interface GoalComparisonSummary {
  targetAverage: number
  achievedAverage: number
  attemptedAverage?: number
  /** (target − achieved) / target in percent: positive under, negative over. */
  gapPct?: number
  standing?: 'on' | 'under' | 'over'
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

function pointHasTarget(point: MetricsHistoryPoint, scope: GoalComparisonScope): boolean {
  const target = scope === 'run' ? point.targetTps : groupValue(point, `${scope}_targetTps`)
  return finite(target) && target > 0
}

function pointHasThroughput(point: MetricsHistoryPoint, scope: GoalComparisonScope): boolean {
  if (pointHasTarget(point, scope)) return true
  return scope === 'run' ? finite(point.tps) : groupValue(point, `${scope}_tps`) !== undefined
}

function pointSecond(point: MetricsHistoryPoint, index: number, origin: number | undefined): number {
  if (finite(point.timestampMs) && origin !== undefined) return Math.max(0, (point.timestampMs - origin) / 1000)
  if (finite(point.relativeMs)) return Math.max(0, point.relativeMs / 1000)
  return index
}

/**
 * One row per history point for the scope. The run scope takes out groups
 * that carry no target of their own while others do (observer canaries,
 * groups a traffic profile does not map), as the engine's goal window does.
 * With `smoothSeconds`, achieved and attempted are trailing averages over
 * that many seconds, as the engine steers on; without it they are raw.
 */
export function buildGoalComparisonSeries(
  history: readonly MetricsHistoryPoint[],
  scope: GoalComparisonScope,
  tolerancePct: number,
  smoothSeconds?: number,
  originMs?: number,
): GoalComparisonSeries {
  const targetedGroups = new Set(goalComparisonGroups(history))
  // The elapsed axis counts from the run's start when known, else from the
  // first point where the run has a target. Windows always start at that
  // point (windowStartSecond), where the archive starts them: a start delay
  // or baseline before it would otherwise shift every window.
  const firstTargetIndex = history.findIndex(point => pointHasTarget(point, 'run'))
  const firstTarget = firstTargetIndex >= 0 ? history[firstTargetIndex] : undefined
  const origin = finite(originMs)
    ? originMs
    : (firstTarget && finite(firstTarget.timestampMs) ? firstTarget.timestampMs : undefined)
      ?? history.find(point => finite(point.timestampMs))?.timestampMs
  const windowStartSecond = firstTarget ? pointSecond(firstTarget, firstTargetIndex, origin) : 0
  const raw: Array<{ second: number; time: string; target?: number; achieved?: number; attempted?: number; vusers?: number }> = []
  history.forEach((point, index) => {
    // A resource-only sample (merged between summaries) has no throughput:
    // as a row it would break the band and add blank table rows.
    if (!pointHasThroughput(point, scope)) return
    const second = pointSecond(point, index, origin)
    if (scope === 'run') {
      let achieved = finite(point.tps) ? point.tps : undefined
      let attempted = finite(point.attemptedTps) && point.attemptedTps > 0 ? point.attemptedTps : achieved
      let vusers = finite(point.vusers) ? point.vusers : undefined
      if (targetedGroups.size > 0) {
        for (const key of Object.keys(point)) {
          if (!key.endsWith('_tps')) continue
          const name = key.slice(0, -'_tps'.length)
          if (targetedGroups.has(name)) continue
          const groupTps = groupValue(point, key) ?? 0
          const groupAttempted = groupValue(point, `${name}_attemptedTps`) ?? groupTps
          if (achieved !== undefined) achieved = Math.max(0, achieved - groupTps)
          if (attempted !== undefined) attempted = Math.max(0, attempted - groupAttempted)
          const groupVUsers = groupValue(point, `${name}_vusers`)
          if (vusers !== undefined && groupVUsers !== undefined) vusers = Math.max(0, vusers - groupVUsers)
        }
      }
      raw.push({ second, time: point.time, target: finite(point.targetTps) && point.targetTps > 0 ? point.targetTps : undefined, achieved, attempted, vusers })
      return
    }
    const target = groupValue(point, `${scope}_targetTps`)
    const achieved = groupValue(point, `${scope}_tps`)
    const attempted = groupValue(point, `${scope}_attemptedTps`) ?? achieved
    raw.push({ second, time: point.time, target: target !== undefined && target > 0 ? target : undefined, achieved, attempted, vusers: groupValue(point, `${scope}_vusers`) })
  })

  let hasAttempted = false
  let hasVUsers = false
  const points = raw.map((row, index): GoalComparisonPoint => {
    let achieved = row.achieved
    let attempted = row.attempted
    if (smoothSeconds && smoothSeconds > 0) {
      let sum = 0
      let attemptedSum = 0
      let count = 0
      for (let back = index; back >= 0 && row.second - raw[back].second < smoothSeconds; back--) {
        if (raw[back].achieved === undefined) continue
        sum += raw[back].achieved ?? 0
        attemptedSum += raw[back].attempted ?? raw[back].achieved ?? 0
        count++
      }
      achieved = count > 0 ? sum / count : undefined
      attempted = count > 0 ? attemptedSum / count : undefined
    }
    const out: GoalComparisonPoint = { second: row.second, time: row.time }
    if (row.target !== undefined) {
      out.target = row.target
      const tolerance = row.target * tolerancePct / 100
      out.bandLow = Math.max(0, row.target - tolerance)
      out.bandSpan = row.target + tolerance - out.bandLow
    }
    if (achieved !== undefined) out.achieved = achieved
    // Attempted is drawn only where it differs: failures were recorded.
    if (attempted !== undefined && achieved !== undefined && attempted > achieved + 1e-9) {
      out.attempted = attempted
      hasAttempted = true
    }
    if (row.vusers !== undefined) {
      out.vusers = row.vusers
      hasVUsers = true
    }
    return out
  })
  return { points, hasAttempted, hasVUsers, windowStartSecond }
}

/**
 * The scope's attainment over unsmoothed points: averages over the points
 * that carried a target, and each 10 s window judged against its own target.
 */
export function summarizeGoalComparison(points: readonly GoalComparisonPoint[], tolerancePct: number, windowStartSecond = 0): GoalComparisonSummary | undefined {
  const source = points
  let target = 0
  let achieved = 0
  let attempted = 0
  let samples = 0
  let failures = false
  const windows = new Map<number, { target: number; achieved: number; samples: number }>()
  for (const point of source) {
    if (point.target === undefined || point.achieved === undefined || point.second < windowStartSecond) continue
    target += point.target
    achieved += point.achieved
    attempted += point.attempted ?? point.achieved
    if (point.attempted !== undefined) failures = true
    samples++
    const index = Math.floor((point.second - windowStartSecond) / GOAL_WINDOW_SECONDS)
    const window = windows.get(index) ?? { target: 0, achieved: 0, samples: 0 }
    window.target += point.target
    window.achieved += point.achieved
    window.samples++
    windows.set(index, window)
  }
  if (samples === 0) return undefined
  const summary: GoalComparisonSummary = {
    targetAverage: target / samples,
    achievedAverage: achieved / samples,
    windows: windows.size,
    withinWindows: 0,
    overWindows: 0,
    underWindows: 0,
  }
  if (failures) summary.attemptedAverage = attempted / samples
  summary.gapPct = throughputGapToTarget(summary.achievedAverage, summary.targetAverage)
  summary.standing = summary.gapPct === undefined ? undefined : Math.abs(summary.gapPct) >= tolerancePct ? (summary.gapPct > 0 ? 'under' : 'over') : 'on'
  for (const window of windows.values()) {
    const gap = throughputGapToTarget(window.achieved / window.samples, window.target / window.samples)
    if (gap === undefined) continue
    if (gap >= tolerancePct) summary.underWindows++
    else if (gap <= -tolerancePct) summary.overWindows++
    else summary.withinWindows++
  }
  return summary
}

/** The archive's attainment figures that the summary tiles show. */
export type ArchivedGoalAttainment = Pick<RunArchiveGroupGoalAttainment, 'target_average_tps' | 'achieved_average_tps' | 'attempted_average_tps' | 'windows' | 'within_windows' | 'over_windows' | 'under_windows'>

/**
 * The summary as the archive judged it, for a report: the archive covers the
 * report's interval scope and every interval, where the history a page holds
 * may be the whole run and downsampled.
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
