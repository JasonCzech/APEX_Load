import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint, RunArchiveReport } from '../../types'
import { alignBaselineTimeline, buildBreachWindows, buildReportKpis, markLostIntervals, mergeTimelineHistory, slaRowsForReport } from './runReportModel'

const point = (time: string, timestampMs: number, values: Partial<MetricsHistoryPoint> = {}): MetricsHistoryPoint => ({
  time,
  timestampMs,
  vusers: 1,
  tps: 1,
  avgMs: 100,
  errorPct: 0,
  p50: 80,
  p90: 100,
  p95: 120,
  p99: 150,
  ...values,
})

describe('runReportModel', () => {
  it('merges summary and resource history by timestamp', () => {
    const merged = mergeTimelineHistory(
      [point('10:00:00', 1_000, { tps: 12 })],
      [point('10:00:00', 1_000, { cpuProcess: 44 }), point('10:00:01', 2_000, { resourceSampleOnly: 1, cpuProcess: 30 })],
    )

    // Assert the whole merged timeline, not a couple of keys: the failure modes this
    // merge has had (summary fields clobbered by the resource sample, resource-only
    // rows keeping a real-looking 0/1 for a series that was never measured, extra
    // rows) are all invisible to a partial toMatchObject.
    expect(merged).toEqual([
      {
        time: '10:00:00',
        timestampMs: 1_000,
        vusers: 1,
        tps: 12,
        avgMs: 100,
        errorPct: 0,
        p50: 80,
        p90: 100,
        p95: 120,
        p99: 150,
        cpuProcess: 44,
      },
      {
        time: '10:00:01',
        timestampMs: 2_000,
        vusers: 1,
        tps: Number.NaN,
        avgMs: Number.NaN,
        errorPct: Number.NaN,
        p50: Number.NaN,
        p90: Number.NaN,
        p95: Number.NaN,
        p99: Number.NaN,
        cpuProcess: 30,
        resourceSampleOnly: 1,
      },
    ])
  })

  it('keeps a zero-load summary when the matching resource sample is stale', () => {
    const merged = mergeTimelineHistory(
      [point('10:00:00', 1_000, { vusers: 0, tps: 0 })],
      [point('10:00:00', 1_000, { vusers: 9, cpuProcess: 44 })],
    )

    expect(merged).toHaveLength(1)
    expect(merged[0].vusers).toBe(0)
    expect(merged[0].cpuProcess).toBe(44)
  })

  it('aligns baseline curves by nearest timestamp instead of sample index', () => {
    const aligned = alignBaselineTimeline(
      [point('10:00:00', 1_000), point('10:00:10', 10_000)],
      [point('09:59:59', 900, { tps: 8 }), point('10:00:11', 11_000, { tps: 20, p95: 300 })],
    )

    expect(aligned[0].baselineTps).toBe(8)
    expect(aligned[1].baselineTps).toBe(20)
    expect(aligned[1].baselineP95).toBe(300)
  })

  it('detects contiguous SLA breach windows', () => {
    const windows = buildBreachWindows([
      point('a', 1, { p95: 100, errorPct: 0 }),
      point('b', 2, { p95: 700, errorPct: 0 }),
      point('c', 3, { p95: 750, errorPct: 0 }),
      point('d', 4, { p95: 100, errorPct: 10 }),
    ], 500, 5)

    expect(windows).toEqual([{ start: 'b', end: 'd' }])
  })

  it('keeps numeric breach coordinates independent of repeated labels, including timestamp zero', () => {
    const windows = buildBreachWindows([
      point('same', 0, { p95: 700 }),
      point('same', 1000, { p95: 750 }),
      point('same', 2000, { p95: 100 }),
    ], 500, undefined, point => point.timestampMs!)
    expect(windows).toEqual([{ start: 0, end: 1000 }])
  })

  it('builds KPIs and SLA rows from the report contract', () => {
    const report: RunArchiveReport = {
      manifest: {} as RunArchiveReport['manifest'],
      overview: {
        transactions: 10,
        errors: 1,
        error_pct: 10,
        avg_response_ms: 120,
        min_response_ms: 10,
        max_response_ms: 300,
        p95_ms: 250,
        resource_samples: 1,
        interval_summaries: 1,
        peak_tps: 30,
        peak_active_vusers: 5,
      },
      completeness: { score_pct: 98, status: 'complete' },
      by_action: {},
      resource_peaks: {
        cpu_process_pct: 10,
        mem_process_mb: 100,
        net_sent_kbps: 1,
        net_recv_kbps: 1,
        disk_read_kbps: 1,
        disk_write_kbps: 1,
      },
      sla_rows: {
        Checkout: { name: 'Checkout', volume: 10, p95_ms: 250, sla_ms: 300, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
      },
    }

    expect(buildReportKpis(report, [point('a', 1)])).toHaveLength(6)
    expect(slaRowsForReport(report)[0].name).toBe('Checkout')
  })

  // The review's goal run asked for 20 TPS and delivered 24.5, and the report
  // never said so. A goal run's scorecard now leads with that, in place of peak throughput.
  it('states a goal run\'s delivered throughput against its target in place of peak throughput', () => {
    const report = {
      overview: {
        transactions: 2935, errors: 0, error_pct: 0, avg_response_ms: 40, min_response_ms: 5, max_response_ms: 300,
        resource_samples: 1, interval_summaries: 120, peak_tps: 45, peak_active_vusers: 4,
        goal_attainment: { target_average_tps: 20, achieved_average_tps: 24.5, window_seconds: 10, tolerance_pct: 10, windows: 12, within_windows: 6, over_windows: 6, under_windows: 0 },
      },
      completeness: { score_pct: 100, status: 'complete' },
    } as unknown as RunArchiveReport
    const kpis = buildReportKpis(report, [])
    expect(kpis).toHaveLength(6)
    expect(kpis.find(kpi => kpi.id === 'peakTps')).toBeUndefined()
    const goal = kpis.find(kpi => kpi.id === 'goalTps')
    expect(goal).toMatchObject({ label: 'Throughput / target', value: '24.5 / 20.0 /s', delta: '6 of 12 10-second windows over target', tone: 'warn' })

    const onGoal = { ...report, overview: { ...report.overview, goal_attainment: { ...report.overview.goal_attainment!, within_windows: 12, over_windows: 0 } } } as RunArchiveReport
    expect(buildReportKpis(onGoal, []).find(kpi => kpi.id === 'goalTps')).toMatchObject({ tone: 'good', delta: 'On target (±10%) throughout' })
  })
})

const lostCount = (history: readonly MetricsHistoryPoint[]) => history.filter(item => item.isGapBoundary === 1).length

describe('lost intervals', () => {
  // One-second windows ending each second, as the controller archives them.
  const second = (at: number, values: Partial<MetricsHistoryPoint> = {}) => point(String(at), at * 1000, { sampleWindowSeconds: 1, ...values })

  it('marks a whole unobserved window as a gap and leaves shorter slips alone', () => {
    // 1→2 covered; 2→3.5 leaves 0.5 s unobserved (a slip); 3.5→6.5 leaves 2 s (lost).
    const history = [second(1), second(2), second(3.5), second(6.5), second(7.5)]
    const marked = markLostIntervals(history)
    expect(lostCount(marked)).toBe(1)
    const marker = marked.find(item => item.isGapBoundary === 1)!
    expect(marker.timestampMs).toBe(4500)
    expect([marker.tps, marker.avgMs, marker.errorPct, marker.p95]).toEqual([null, null, null, null])
    expect(Number.isNaN(marker.vusers)).toBe(true)
    expect(marked.filter(item => item.isGapBoundary !== 1)).toEqual(history)
  })

  it('reads a window longer than usual as covering its own spacing', () => {
    expect(lostCount(markLostIntervals([second(1), second(2), second(5, { sampleWindowSeconds: 3 }), second(6)]))).toBe(0)
  })

  it('uses the spacing when windows are not recorded, and does nothing to a downsampled history', () => {
    const bare = [1, 2, 3, 6, 7].map(at => point(String(at), at * 1000))
    expect(lostCount(markLostIntervals(bare))).toBe(1)
    expect(markLostIntervals(bare, true)).toBe(bare)
  })
})

describe('lost intervals in a downsampled history', () => {
  // As the server samples (pkg/api/archive_loaders.go): equal-count buckets of
  // the run's one-second intervals, each keeping its first and last interval
  // and a few extremes, here at pseudo-random places.
  const sampledHistory = (intervals: number, buckets: number, outage?: { at: number; seconds: number }) => {
    let seed = 7
    const random = () => (seed = (seed * 48271) % 2147483647) / 2147483647
    const timeOf = (index: number) => (index + (outage && index >= outage.at ? outage.seconds : 0)) * 1000
    const kept = new Set<number>()
    for (let bucket = 0; bucket < buckets; bucket++) {
      const first = Math.floor(bucket * intervals / buckets)
      const last = Math.floor((bucket + 1) * intervals / buckets) - 1
      kept.add(first)
      kept.add(last)
      for (let extreme = 0; extreme < 6; extreme++) kept.add(first + Math.floor(random() * (last - first + 1)))
    }
    return [...kept].sort((a, b) => a - b).map(index => point(String(index), timeOf(index), { sampleWindowSeconds: 1 }))
  }

  it('marks nothing in a normal sampled run', () => {
    const history = sampledHistory(36_000, 277)
    expect(markLostIntervals(history, true)).toBe(history)
  })

  it('marks an outage far longer than a bucket', () => {
    // Buckets are about 130 s; telemetry lost 20 minutes.
    const marked = markLostIntervals(sampledHistory(36_000, 277, { at: 18_000, seconds: 1_200 }), true)
    expect(lostCount(marked)).toBe(1)
    const marker = marked.find(item => item.isGapBoundary === 1)!
    expect(marker.timestampMs).toBeGreaterThan(18_000_000)
    expect(marker.timestampMs).toBeLessThan(19_200_000 + 18_000_000)
  })
})

describe('breach windows across gaps', () => {
  it('ends a window at a lost interval, and keeps one across an interval that measured nothing', () => {
    const lost: MetricsHistoryPoint = { time: 'lost', timestampMs: 2500, vusers: Number.NaN, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null, isGapBoundary: 1 }
    const empty = point('empty', 3000, { tps: 0, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null })
    const history = [
      point('a', 1000, { p95: 100 }),
      point('b', 2000, { p95: 900 }),
      lost,
      empty,
      point('c', 4000, { p95: 950 }),
      point('d', 5000, { p95: 100 }),
    ]
    // Nothing says the breach held through the lost interval.
    expect(buildBreachWindows(history, 500)).toEqual([{ start: 'b', end: 'b' }, { start: 'c', end: 'c' }])
    // Observed but idle: the window continues.
    expect(buildBreachWindows(history.filter(item => item !== lost), 500)).toEqual([{ start: 'b', end: 'c' }])
    // A gap never opens a window of its own.
    expect(buildBreachWindows([point('a', 1000), lost, empty, point('d', 5000)], 500, 1)).toEqual([])
  })
})
