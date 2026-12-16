import { describe, expect, it } from 'vitest'
import type { MetricsHistoryPoint } from '../types'
import { buildGoalComparisonSeries, goalComparisonGroups, hasGoalTarget, summarizeGoalComparison, summaryFromArchivedAttainment } from './goalTargetComparisonModel'

const point = (second: number, values: Partial<MetricsHistoryPoint> & Record<string, unknown>): MetricsHistoryPoint => ({
  time: `t${second}`,
  timestampMs: 1_700_000_000_000 + second * 1000,
  vusers: 0,
  tps: null,
  avgMs: null,
  errorPct: null,
  p50: null,
  p90: null,
  p99: null,
  ...values,
}) as MetricsHistoryPoint

describe('goalTargetComparisonModel', () => {
  it('lists the groups that carried a target, and says whether there is any target', () => {
    const history = [
      point(0, { tps: 12, targetTps: 10, checkout_targetTps: 10, checkout_tps: 10, canary_tps: 2 }),
      point(1, { tps: 12, targetTps: 10, browse_targetTps: 0 }),
    ]
    expect(goalComparisonGroups(history)).toEqual(['checkout'])
    expect(hasGoalTarget(history)).toBe(true)
    expect(hasGoalTarget([point(0, { tps: 5 })])).toBe(false)
  })

  it('takes untargeted groups out of the run scope and keeps attempted only where failures were recorded', () => {
    const history = [
      point(0, { tps: 12, targetTps: 10, vusers: 6, checkout_targetTps: 10, checkout_tps: 10, checkout_vusers: 5, canary_tps: 2, canary_vusers: 1 }),
      point(1, { tps: 10, attemptedTps: 13, targetTps: 10, vusers: 6, checkout_targetTps: 10, checkout_tps: 8, checkout_attemptedTps: 11, checkout_vusers: 5, canary_tps: 2, canary_vusers: 1 }),
    ]
    const series = buildGoalComparisonSeries(history, 'run', 5)
    expect(series.points.map(p => p.achieved)).toEqual([10, 8])
    expect(series.points.map(p => p.attempted)).toEqual([undefined, 11])
    expect(series.points.map(p => p.vusers)).toEqual([5, 5])
    expect(series.points[0]).toMatchObject({ target: 10, bandLow: 9.5, bandSpan: 1 })
    expect(series.hasAttempted).toBe(true)

    const group = buildGoalComparisonSeries(history, 'checkout', 5)
    expect(group.points.map(p => p.achieved)).toEqual([10, 8])
    expect(group.points[1].attempted).toBe(11)
  })

  it('smooths over a trailing window', () => {
    const history = [0, 1, 2, 3].map(second => point(second, { tps: second % 2 ? 12 : 8, targetTps: 10 }))
    const smoothed = buildGoalComparisonSeries(history, 'run', 5, 2)
    expect(smoothed.points.map(p => p.achieved)).toEqual([8, 10, 10, 10])
  })

  it('judges 10-second windows against their own target', () => {
    const history = Array.from({ length: 30 }, (_, second) => point(second, {
      targetTps: second < 20 ? 10 : 20,
      tps: second < 10 ? 10 : second < 20 ? 12 : 15,
    }))
    const summary = summarizeGoalComparison(buildGoalComparisonSeries(history, 'run', 10).points, 10)
    expect(summary).toMatchObject({ windows: 3, withinWindows: 1, overWindows: 1, underWindows: 1 })
    expect(summary?.attemptedAverage).toBeUndefined()
    expect(summarizeGoalComparison([], 10)).toBeUndefined()
  })

  it('counts elapsed time from the first target and skips resource-only samples', () => {
    const history = [
      point(0, { tps: 3 }), // a start delay before the goal begins
      point(5, { tps: 10, targetTps: 10 }),
      { ...point(6, {}), tps: undefined } as unknown as MetricsHistoryPoint, // resource sample
      point(15, { tps: 10, targetTps: 10 }),
    ]
    const series = buildGoalComparisonSeries(history, 'run', 10)
    expect(series.points.map(row => row.second)).toEqual([0, 0, 10])
    expect(series.points.every(row => row.achieved !== undefined)).toBe(true)
    expect(summarizeGoalComparison(series.points, 10)?.windows).toBe(2)
    const fromStart = buildGoalComparisonSeries(history, 'run', 10, undefined, 1_700_000_000_000)
    expect(fromStart.points.map(row => row.second)).toEqual([0, 5, 15])
    // The axis counts from the run start; windows still start at the first target.
    expect(fromStart.windowStartSecond).toBe(5)
    expect(summarizeGoalComparison(fromStart.points, 10, fromStart.windowStartSecond)).toMatchObject({ windows: 2, withinWindows: 2 })
  })

  it('takes a report summary from the archive', () => {
    expect(summaryFromArchivedAttainment(undefined, 10)).toBeUndefined()
    expect(summaryFromArchivedAttainment({ target_average_tps: 20, achieved_average_tps: 17, windows: 6, within_windows: 2, over_windows: 0, under_windows: 4, attempted_average_tps: 20 }, 10)).toMatchObject({
      targetAverage: 20, achievedAverage: 17, windows: 6, withinWindows: 2, underWindows: 4, attemptedAverage: 20, standing: 'under',
    })
  })
})
