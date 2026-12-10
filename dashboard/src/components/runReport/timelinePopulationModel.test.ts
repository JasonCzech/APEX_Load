import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint } from '../../types'
import { transactionChartSeriesKey, transactionCountKey } from '../transactionChartSeries'
import { baselineTimelineHistory, historyHasUnsplitIntervals, populationTimelineHistory, timelineCountBasis } from './timelinePopulationModel'

// An archived interval of a run whose script transaction Login wraps one request,
// recorded again as the automatic row Login_POST: the interval's tps counts both.
const interval = (second: number, values: Partial<MetricsHistoryPoint> = {}): MetricsHistoryPoint => ({
  time: String(second),
  timestampMs: second * 1000,
  vusers: 2,
  tps: 8,
  avgMs: 300,
  errorPct: 12.5,
  p50: 250,
  p90: 350,
  p99: 400,
  transactionBreakdown: 1,
  archiveRequestRate: 4,
  archiveRequests: 4,
  archiveRequestErrors: 1,
  [transactionChartSeriesKey('Login', 'tps')]: 3,
  [transactionCountKey('Login', 'attempts')]: 4,
  [transactionCountKey('Login', 'errors')]: 1,
  [transactionChartSeriesKey('Login_POST', 'tps')]: 3,
  [transactionCountKey('Login_POST', 'attempts')]: 4,
  [transactionCountKey('Login_POST', 'errors')]: 1,
  [transactionChartSeriesKey('Search', 'tps')]: 1,
  [transactionCountKey('Search', 'attempts')]: 1,
  [transactionCountKey('Search', 'errors')]: 0,
  ...values,
})

const scripts = ['Login', 'Search']

describe('timelineCountBasis', () => {
  it('follows the population', () => {
    const history = [interval(1)]
    expect(timelineCountBasis('transaction', true, history)).toBe('script')
    expect(timelineCountBasis('transaction', false, history)).toBe('recorded')
    expect(timelineCountBasis('action', false, history)).toBe('requests')
    expect(timelineCountBasis('unknown', false, history)).toBe('recorded')
    // An archive with no request counters cannot count requests per interval.
    expect(timelineCountBasis('action', false, [interval(1, { archiveRequestRate: 0, archiveRequests: 0 })])).toBe('recorded')
  })
})

describe('populationTimelineHistory', () => {
  it('counts script transactions only, not their automatic per-request rows', () => {
    const [point] = populationTimelineHistory([interval(1)], 'script', scripts)
    expect(point.tps).toBe(4)
    // Login 1 of 4 and Search 0 of 1 failed.
    expect(point.errorPct).toBe(20)
    // Response times are not counts and stay as recorded.
    expect(point.avgMs).toBe(300)
  })

  it('counts requests under Requests', () => {
    const [point] = populationTimelineHistory([interval(1)], 'requests')
    expect(point.tps).toBe(4)
    expect(point.errorPct).toBe(25)
  })

  it('leaves the rows as recorded under All recorded rows', () => {
    const history = [interval(1)]
    expect(populationTimelineHistory(history, 'recorded', scripts)).toBe(history)
  })

  it('reads an interval where no script transaction completed as 0, and a lost or unsplittable one as unknown', () => {
    const onlyAutomatic = interval(2, { [transactionChartSeriesKey('Login', 'tps')]: undefined, [transactionCountKey('Login', 'attempts')]: undefined, [transactionChartSeriesKey('Search', 'tps')]: undefined, [transactionCountKey('Search', 'attempts')]: undefined })
    const idle = interval(3, { tps: 0, errorPct: null, transactionBreakdown: undefined, [transactionChartSeriesKey('Login', 'tps')]: undefined, [transactionChartSeriesKey('Search', 'tps')]: undefined })
    const unsplit = interval(4, { transactionBreakdown: undefined, [transactionChartSeriesKey('Login', 'tps')]: undefined, [transactionChartSeriesKey('Search', 'tps')]: undefined })
    const lost = interval(5, { tps: null, errorPct: null })
    const marker: MetricsHistoryPoint = { time: '6', timestampMs: 6000, vusers: Number.NaN, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null, isGapBoundary: 1 }
    const resource: MetricsHistoryPoint = { time: '7', timestampMs: 7000, vusers: 2, tps: Number.NaN, avgMs: Number.NaN, errorPct: Number.NaN, p50: Number.NaN, p90: Number.NaN, p99: Number.NaN, resourceSampleOnly: 1 }
    const mapped = populationTimelineHistory([interval(1), onlyAutomatic, idle, unsplit, lost, marker, resource], 'script', scripts)
    expect(mapped.map(point => point.tps)).toEqual([4, 0, 0, null, null, null, Number.NaN])
    expect(mapped.map(point => point.errorPct)).toEqual([20, null, null, null, null, null, Number.NaN])
    expect(mapped[5]).toBe(marker)
    expect(mapped[6]).toBe(resource)
  })

  it('never shows the mixed rate as the script rate when no interval carries per-transaction series', () => {
    const bare = interval(1, { [transactionChartSeriesKey('Login', 'tps')]: undefined, [transactionChartSeriesKey('Search', 'tps')]: undefined })
    expect(populationTimelineHistory([bare], 'script', scripts)[0].tps).toBeNull()
  })

  it('peaks at the script rate on a doubled history (CSI 2611 shape: 80/s recorded, 40/s script)', () => {
    const history = [1, 2, 3].map(second => interval(second, {
      tps: 20 * second + 20 * second,
      [transactionChartSeriesKey('Login', 'tps')]: 20 * second,
      [transactionChartSeriesKey('Login_POST', 'tps')]: 20 * second,
      [transactionChartSeriesKey('Search', 'tps')]: undefined,
    }))
    const mapped = populationTimelineHistory(history, 'script', scripts)
    expect(Math.max(...history.map(point => point.tps as number))).toBe(120)
    expect(Math.max(...mapped.map(point => point.tps as number))).toBe(60)
  })
})

describe('script counts under a capped transaction breakdown', () => {
  it('makes an interval whose names overflowed unknown, not a dip, and marks it', () => {
    for (const overflow of ['[other]', '__other__']) {
      const folded = interval(2, { [transactionChartSeriesKey(overflow, 'tps')]: 5, [transactionChartSeriesKey('Search', 'tps')]: undefined })
      const mapped = populationTimelineHistory([interval(1), folded], 'script', scripts)
      expect(mapped.map(point => point.tps)).toEqual([4, null])
      expect(mapped[1].errorPct).toBeNull()
      expect(historyHasUnsplitIntervals(mapped)).toBe(true)
    }
    // An empty overflow row folded nothing.
    expect(populationTimelineHistory([interval(1, { [transactionChartSeriesKey('[other]', 'tps')]: 0 })], 'script', scripts)[0].tps).toBe(4)
    expect(historyHasUnsplitIntervals(populationTimelineHistory([interval(1)], 'script', scripts))).toBe(false)
  })

  it('reads the rate from the counts over the window when both are recorded, rounding once', () => {
    // Rates rounded to 0.1 per transaction would sum to 0.3 + 0.3 = 0.6.
    const point = interval(1, {
      sampleWindowSeconds: 3,
      [transactionChartSeriesKey('Login', 'tps')]: 0.3,
      [transactionCountKey('Login', 'attempts')]: 1,
      [transactionCountKey('Login', 'errors')]: 0,
      [transactionChartSeriesKey('Search', 'tps')]: 0.3,
      [transactionCountKey('Search', 'attempts')]: 1,
      [transactionCountKey('Search', 'errors')]: 0,
    })
    expect(populationTimelineHistory([point], 'script', scripts)[0].tps).toBe(0.667)
  })
})

describe('baselineTimelineHistory', () => {
  it('drops a baseline rate it cannot count like the run rather than mixing populations', () => {
    const noRequests = [interval(1, { archiveRequestRate: 0, archiveRequests: 0 })]
    expect(baselineTimelineHistory(noRequests, 'requests')[0].tps).toBeNull()
    // A baseline without origins has no script names.
    expect(baselineTimelineHistory([interval(1)], 'script', [])[0].tps).toBeNull()
    expect(baselineTimelineHistory([interval(1)], 'script', scripts)[0].tps).toBe(4)
  })
})
