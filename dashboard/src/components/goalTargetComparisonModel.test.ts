import { describe, expect, it } from 'vitest'
import type { MetricsHistoryPoint } from '../types'
import {
  attemptedExceedsAchieved,
  buildGoalComparisonSeries,
  formatGoalSpan,
  goalCalibrationChip,
  goalComparisonGroups,
  goalHistoryIsPartial,
  goalHistoryInWindow,
  goalSeriesSpanSeconds,
  hasGoalTarget,
  plannedThroughputStages,
  summarizeGoalComparison,
  summarizeGoalSeries,
  summaryFromArchivedAttainment,
} from './goalTargetComparisonModel'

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

  it('counts elapsed time from the history start or the run start, and skips resource-only samples', () => {
    const history = [
      point(0, { tps: 3 }), // a start delay before the goal begins
      point(5, { tps: 10, targetTps: 10 }),
      { ...point(6, {}), tps: undefined } as unknown as MetricsHistoryPoint, // resource sample
      point(15, { tps: 10, targetTps: 10 }),
    ]
    const series = buildGoalComparisonSeries(history, 'run', 10)
    expect(series.points.map(row => row.second)).toEqual([0, 5, 15])
    expect(series.points.every(row => row.achieved !== undefined)).toBe(true)
    expect(series.windowStartSecond).toBe(5)
    expect(summarizeGoalComparison(series.points, 10, series.windowStartSecond)?.windows).toBe(2)
    const fromStart = buildGoalComparisonSeries(history, 'run', 10, undefined, 1_700_000_000_000)
    expect(fromStart.points.map(row => row.second)).toEqual([0, 5, 15])
    // The axis counts from the run start; windows still start at the first target.
    expect(fromStart.windowStartSecond).toBe(5)
    expect(summarizeGoalComparison(fromStart.points, 10, fromStart.windowStartSecond)).toMatchObject({ windows: 2, withinWindows: 2 })
  })

  it('keeps points before the run start where they were, not piled onto 0:00 (report chart start)', () => {
    // 60 s at 0 TPS, then 100 TPS against a 100 TPS target; the run started at second 0.
    const history = Array.from({ length: 80 }, (_, second) => point(second, second < 60 ? { tps: 0 } : { tps: 100, targetTps: 100 }))
    const series = buildGoalComparisonSeries(history, 'run', 10, 10, 1_700_000_000_000)
    expect(series.points.filter(row => row.second === 0)).toHaveLength(1)
    expect(series.windowStartSecond).toBe(60)
    // Ten seconds into the goal the trailing 10 s average is the goal's own 100 TPS.
    expect(series.points.find(row => row.second === 69)?.achieved).toBeCloseTo(100)
    // A start later than the first samples gives them negative seconds, not 0.
    const late = buildGoalComparisonSeries(history, 'run', 10, undefined, 1_700_000_000_000 + 60_000)
    expect(late.points[0].second).toBe(-60)
    expect(late.points.filter(row => row.second === 0)).toHaveLength(1)
  })

  it('keeps a 0 TPS stage at 0 and does not judge it (zero-target stage)', () => {
    const history = Array.from({ length: 30 }, (_, second) => {
      if (second < 10) return point(second, { tps: 100, targetTps: 100 })
      // The archive leaves a 0 target out; live samples carry it.
      if (second < 20) return point(second, second % 2 ? { tps: 0 } : { tps: 0, targetTps: 0 })
      return point(second, { tps: 100, targetTps: 100 })
    })
    const series = buildGoalComparisonSeries(history, 'run', 10)
    expect(series.points.slice(10, 20).map(row => row.target)).toEqual(Array(10).fill(0))
    expect(series.points[15]).toMatchObject({ bandLow: 0, bandSpan: 0 })
    expect(series.windows.map(window => window.index)).toEqual([0, 2])
    expect(summarizeGoalSeries(series, 10)).toMatchObject({ windows: 2, withinWindows: 2, targetAverage: 100, achievedAverage: 100 })
    // After the last target nothing is invented.
    const tail = buildGoalComparisonSeries([...history, point(30, { tps: 4 })], 'run', 10)
    expect(tail.points[tail.points.length - 1].target).toBeUndefined()
  })

  it('judges unrounded TPS and treats attempted within rounding of achieved as no failures (live rounding)', () => {
    const live = [0, 1, 2].map(second => point(second, { tps: 0.5, exactTps: 0.54, targetTps: 0.54 }))
    const summary = summarizeGoalSeries(buildGoalComparisonSeries(live, 'run', 5), 5)
    expect(summary?.gapPct).toBeCloseTo(0)
    expect(summary?.standing).toBe('on')
    // An observer group's failures taken out of the run leave 100.3333 against 100.3333.
    const observer = [0, 1].map(second => point(second, {
      tps: 102.3, exactTps: 102.3333, attemptedTps: 104.3333, targetTps: 100,
      checkout_targetTps: 100, checkout_tps: 100.3, checkout_exactTps: 100.3333,
      canary_tps: 2, canary_exactTps: 2, canary_attemptedTps: 4,
    }))
    const series = buildGoalComparisonSeries(observer, 'run', 5)
    expect(series.hasAttempted).toBe(false)
    expect(series.points[0].achieved).toBeCloseTo(100.3333)
    expect(attemptedExceedsAchieved(100.4, 100.3333)).toBe(false)
    expect(attemptedExceedsAchieved(101, 100)).toBe(true)
  })

  it('anchors live windows to the run start so dropping old points does not move them (live tiles drift)', () => {
    const origin = 1_700_000_000_000
    // 1 s points, a target of 10, achieved alternating so a window's phase decides its average.
    const full = Array.from({ length: 200 }, (_, second) => point(second, { targetTps: 10, tps: Math.floor(second / 10) % 2 ? 12 : 8 }))
    const judge = (history: MetricsHistoryPoint[]) => summarizeGoalSeries(buildGoalComparisonSeries(history, 'run', 5, undefined, origin, { windowAnchor: 'origin', trimmed: true }), 5)
    const counts = [0, 1, 2, 3, 4, 5, 6, 7].map(drop => judge(full.slice(100 + drop, 200)))
    // Each tick drops one point: the judged windows keep their boundaries and standing.
    expect(counts.map(summary => summary?.withinWindows)).toEqual(Array(8).fill(0))
    expect(new Set(counts.map(summary => summary?.windows)).size).toBe(1)
    const series = buildGoalComparisonSeries(full.slice(103), 'run', 5, undefined, origin, { windowAnchor: 'origin', trimmed: true })
    expect(series.windowStartSecond).toBe(0)
    expect(series.windows[0].startSecond).toBe(110)
    expect(formatGoalSpan(goalSeriesSpanSeconds(series))).toBe('1 min')
    expect(formatGoalSpan(83 * 60 + 5)).toBe('1 h 23 min')
  })

  it('smooths by time, so a sampled archive averages over the span each point stands for', () => {
    // One kept interval every 30 s: a 10 s average is the point itself, not an average of three points.
    const sampled = [0, 30, 60, 90].map((second, index) => point(second, { targetTps: 10, tps: index % 2 ? 20 : 0 }))
    const series = buildGoalComparisonSeries(sampled, 'run', 10, 10)
    expect(series.points.map(row => row.achieved)).toEqual([0, 20, 0, 20])
    // Unevenly spaced points weigh by the time they cover.
    const uneven = [point(0, { targetTps: 10, tps: 10 }), point(8, { targetTps: 10, tps: 10 }), point(10, { targetTps: 10, tps: 30 })]
    expect(buildGoalComparisonSeries(uneven, 'run', 10, 10).points[2].achieved).toBeCloseTo((10 * 8 + 30 * 2) / 10)
  })

  it('filters history to the report window and VUsers range', () => {
    const origin = 1_700_000_000_000
    const history = Array.from({ length: 10 }, (_, second) => point(second, { targetTps: 10, tps: 10, vusers: second }))
    expect(goalHistoryInWindow(history, { originMs: origin })).toBe(history)
    expect(goalHistoryInWindow(history, { originMs: origin, fromMs: 2000, toMs: 5000 }).map(row => row.vusers)).toEqual([2, 3, 4, 5])
    expect(goalHistoryInWindow(history, { vusersMin: 7 }).map(row => row.vusers)).toEqual([7, 8, 9])
  })

  it('names the calibration and the planned throughput stages', () => {
    expect(goalCalibrationChip(null).label).toBe('Uncalibrated')
    const receipt = { group: 'checkout', transactions_per_iter: 1, step1_tps: 1, step1_iter_ms: 1, step1_art_ms: 1, projected_peak_iter_ms: 900, calibrated_cycle_ms: 1000, baseline_think_cushion_ms: 0, recommended_peak_vusers: 10 }
    const paced = { ...receipt, pacing_applied: true }
    expect(goalCalibrationChip({ groups: { checkout: paced } })).toMatchObject({ label: 'Calibrated · 1,000 ms cycle', tone: 'good' })
    expect(goalCalibrationChip({ groups: { checkout: { ...paced, applied_cycle_ms: 1250 } } }).label).toBe('Calibrated · 1,250 ms cycle')
    expect(goalCalibrationChip({ groups: { checkout: { ...receipt, deferred: true, deferred_reason: 'no script' } } })).toMatchObject({ label: 'Calibration skipped', tone: 'warning' })
    expect(goalCalibrationChip({ groups: { checkout: paced, browse: { ...receipt, group: 'browse', deferred: true } } }).label).toBe('Calibrated · 1,000 ms cycle · 1 skipped')
    const history = Array.from({ length: 30 }, (_, second) => point(second, { tps: 5, targetTps: second < 10 ? 10 : second < 20 ? 20 : 10 }))
    expect(plannedThroughputStages(history, 1_700_000_000_000)).toEqual([
      { fromSecond: 0, toSecond: 10, targetTps: 10 },
      { fromSecond: 10, toSecond: 20, targetTps: 20 },
      { fromSecond: 20, toSecond: 29, targetTps: 10 },
    ])
  })

  it('does not present a cycle that is not in force (calibration chip overstates)', () => {
    const receipt = { group: 'checkout', transactions_per_iter: 1, step1_tps: 1, step1_iter_ms: 1, step1_art_ms: 1, projected_peak_iter_ms: 900, calibrated_cycle_ms: 1000, baseline_think_cushion_ms: 0, recommended_peak_vusers: 10 }
    const paced = { ...receipt, pacing_applied: true }
    // Calibration off: no calibrated pacing or starting VUsers were applied.
    const off = goalCalibrationChip({ pre_run_mode: 'disabled', groups: { checkout: paced } })
    expect(off).toMatchObject({ label: 'Calibration off', tone: 'neutral' })
    expect(off.detail).toContain('no calibrated pacing')
    expect(goalCalibrationChip({ pre_run_mode: 'disabled' }).label).toBe('Uncalibrated')
    // Pacing not applied: calibrated, but the calibrated cycle is not shown as the cycle.
    const unpaced = goalCalibrationChip({ groups: { checkout: { ...receipt, pacing_applied: false, pacing_skipped_reason: 'pacing is set on the group' } } })
    expect(unpaced).toMatchObject({ label: 'Calibrated · pacing not applied', tone: 'neutral' })
    expect(unpaced.label).not.toContain('ms')
    expect(unpaced.detail).toContain('not applied as pacing: pacing is set on the group')
    expect(unpaced.detail).not.toContain('1,000')
    expect(goalCalibrationChip({ groups: { checkout: receipt } }).label).toBe('Calibrated · pacing not applied')
    // Mixed: only applied cycles are shown.
    const mixed = goalCalibrationChip({ groups: { checkout: { ...paced, applied_cycle_ms: 1250 }, browse: { ...receipt, group: 'browse', calibrated_cycle_ms: 400 } } })
    expect(mixed.label).toBe('Calibrated · 1,250 ms cycle · pacing not applied for 1')
    expect(mixed.detail).toContain('not applied as pacing for browse')
    // Receipts of groups the run no longer has are left out.
    const stale = { groups: { checkout: paced, removed: { ...paced, group: 'removed', calibrated_cycle_ms: 5000 } } }
    expect(goalCalibrationChip(stale).label).toBe('Calibrated · 1,000 ms–5,000 ms cycles')
    expect(goalCalibrationChip(stale, 'run', ['checkout']).label).toBe('Calibrated · 1,000 ms cycle')
    expect(goalCalibrationChip(stale, 'run', ['browse']).label).toBe('Uncalibrated')
    expect(goalCalibrationChip(stale, 'removed', ['checkout']).label).toBe('Uncalibrated')
    // No names known: nothing is left out.
    expect(goalCalibrationChip(stale, 'run', []).label).toBe('Calibrated · 1,000 ms–5,000 ms cycles')
  })

  it('says when the history is only part of the run (whole-run label on partial data)', () => {
    const origin = 1_700_000_000_000
    const seconds = (from: number, count: number, step = 1) => Array.from({ length: count }, (_, index) => point(from + index * step, { tps: 1 }))
    // Starts with the run, under both limits: the whole run.
    expect(goalHistoryIsPartial(seconds(0, 600), origin, 5000)).toBe(false)
    expect(goalHistoryIsPartial(seconds(3, 600), origin, 5000)).toBe(false)
    // A 2 h run of which the controller kept the last hour, short of its count limit.
    expect(goalHistoryIsPartial(seconds(3600, 3500), origin, 5000)).toBe(true)
    // The controller's 3,600 points, though the page would hold 5,000.
    expect(goalHistoryIsPartial(seconds(0, 3600), origin, 5000)).toBe(true)
    expect(goalHistoryIsPartial(seconds(0, 3599), origin, 5000)).toBe(false)
    expect(goalHistoryIsPartial(seconds(0, 100), origin, 100)).toBe(true)
    // The tolerance is two sample intervals: a 10 s sampled history may start 20 s in.
    expect(goalHistoryIsPartial(seconds(20, 50, 10), origin, 5000)).toBe(false)
    expect(goalHistoryIsPartial(seconds(30, 50, 10), origin, 5000)).toBe(true)
    // Without a run start only the count can tell; nothing is partial when empty.
    expect(goalHistoryIsPartial(seconds(3600, 100), undefined, 5000)).toBe(false)
    expect(goalHistoryIsPartial([], origin, 5000)).toBe(false)
    // Points before the run start (a shakeout) are not a late start.
    expect(goalHistoryIsPartial(seconds(-30, 100), origin, 5000)).toBe(false)
  })

  it('takes a report summary from the archive', () => {
    expect(summaryFromArchivedAttainment(undefined, 10)).toBeUndefined()
    expect(summaryFromArchivedAttainment({ target_average_tps: 20, achieved_average_tps: 17, windows: 6, within_windows: 2, over_windows: 0, under_windows: 4, attempted_average_tps: 20 }, 10)).toMatchObject({
      targetAverage: 20, achievedAverage: 17, windows: 6, withinWindows: 2, underWindows: 4, attemptedAverage: 20, standing: 'under',
    })
  })
})
