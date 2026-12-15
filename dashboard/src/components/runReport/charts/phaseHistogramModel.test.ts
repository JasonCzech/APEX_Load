import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint } from '../../../types'
import { buildPhaseHistogram, NO_RESPONSE_COMPONENT, phaseHistogramAvailability, phaseHistogramNote, phasePercentileField, PHASE_COMPONENTS } from './phaseHistogramModel'

const T0 = Date.parse('2026-05-12T20:00:00Z')

function point(second: number, values: Record<string, number | undefined> = {}): MetricsHistoryPoint {
  return { time: String(second), timestampMs: T0 + second * 1000, vusers: 10, tps: 10, sampleWindowSeconds: 1, ...values } as MetricsHistoryPoint
}

const avgPoint = (second: number, extra: Record<string, number | undefined> = {}) =>
  point(second, { avgMs: 100, txDnsMs: 5, txConnectMs: 10, txTlsMs: 15, txServerMs: 50, txDownloadMs: 20, ...extra })

describe('phase histogram model', () => {
  it('names a component\'s percentile field', () => {
    const tls = PHASE_COMPONENTS.find(component => component.key === 'tls')!
    expect(phasePercentileField(tls, 'p95')).toBe('txTlsP95Ms')
    expect(phasePercentileField(PHASE_COMPONENTS[0], 'p50')).toBe('txDnsP50Ms')
  })

  it('stacks the interval averages into contiguous bars whose height is the total', () => {
    const result = buildPhaseHistogram([avgPoint(1), avgPoint(2), avgPoint(3)], 'avg')
    expect(result.bars).toHaveLength(3)
    expect(result.bars[0].parts).toEqual({ dns: 5, connect: 10, tls: 15, server: 50, download: 20 })
    expect(result.bars[0].stack).toBe(100)
    expect(result.bars[0].total).toBe(100)
    // Each bar starts where the previous one ended: no gaps between them.
    expect(result.bars[1].startMs).toBe(result.bars[0].endMs)
    expect(result.bars[2].startMs).toBe(result.bars[1].endMs)
    expect(result.avgAvailable).toBe(true)
    expect(result.percentilesAvailable).toBe(false)
    expect(result.mergedIntervals).toBe(1)
  })

  it('adds the unsplit remainder to an average\'s stack only', () => {
    const history = [avgPoint(1, { txNoResponseMs: 12, txDnsP95Ms: 9, txServerP95Ms: 80, p95: 300 })]
    expect(buildPhaseHistogram(history, 'avg').bars[0]).toMatchObject({ noResponse: 12, stack: 112 })
    const p95 = buildPhaseHistogram(history, 'p95').bars[0]
    expect(p95.noResponse).toBeUndefined()
    expect(p95.parts).toEqual({ dns: 9, server: 80 })
    expect(p95.stack).toBe(89)
    // The total line is the interval's own P95, not the stack.
    expect(p95.total).toBe(300)
  })

  it('leaves a component the interval did not report out, never as zero, and skips an interval with none', () => {
    const history = [point(1, { avgMs: 40, txServerMs: 40 }), point(2, { avgMs: 7 }), point(3, { avgMs: 40, txServerMs: 0 })]
    const result = buildPhaseHistogram(history, 'avg')
    expect(result.bars).toHaveLength(2)
    expect(result.bars[0].parts).toEqual({ server: 40 })
    expect(result.bars[1].parts).toEqual({ server: 0 })
  })

  it('reports percentile availability from any interval, and none for an old run', () => {
    expect(buildPhaseHistogram([avgPoint(1)], 'p50').bars).toEqual([])
    const withPercentiles = buildPhaseHistogram([avgPoint(1), avgPoint(2, { txServerP99Ms: 70 })], 'p99')
    expect(withPercentiles.percentilesAvailable).toBe(true)
    expect(withPercentiles.bars).toHaveLength(1)
  })

  it('follows the zoom window, in ms from the run start', () => {
    const history = Array.from({ length: 10 }, (_, index) => avgPoint(index + 1))
    const zoomed = buildPhaseHistogram(history, 'avg', { originMs: T0, fromMs: 3000, toMs: 6000 })
    expect(zoomed.bars.map(bar => bar.endMs - T0)).toEqual([3000, 4000, 5000, 6000, 7000])
  })

  it('merges neighbours past maxBars: a mean for averages, the worst interval for percentiles', () => {
    const history = [
      avgPoint(1, { txServerMs: 10, txServerP95Ms: 100, p95: 200, avgMs: 10 }),
      avgPoint(2, { txServerMs: 30, txServerP95Ms: 400, p95: 500, avgMs: 30 }),
      avgPoint(3, { txServerMs: 50, txServerP95Ms: 100, p95: 200, avgMs: 50 }),
      avgPoint(4, { txServerMs: 70, txServerP95Ms: 100, p95: 200, avgMs: 70 }),
    ]
    const avg = buildPhaseHistogram(history, 'avg', { maxBars: 2 })
    expect(avg.bars).toHaveLength(2)
    expect(avg.mergedIntervals).toBe(2)
    expect(avg.bars[0].parts.server).toBe(20)
    expect(avg.bars[0].intervals).toBe(2)
    const p95 = buildPhaseHistogram(history, 'p95', { maxBars: 2 })
    expect(p95.bars[0].parts.server).toBe(400)
    expect(p95.bars[0].total).toBe(500)
    expect(p95.bars[0].startMs).toBe(history[0].timestampMs! - 1000)
    expect(p95.bars[0].endMs).toBe(history[1].timestampMs)
  })

  it('says what the stack means and when bars merge', () => {
    expect(phaseHistogramNote('avg', 1)).toBe('Stack height is the interval average, so it matches the total line.')
    expect(phaseHistogramNote('p95', 1)).toContain('percentiles do not add up')
    expect(phaseHistogramNote('p95', 4)).toContain('highest of 4 intervals')
    expect(phaseHistogramNote('avg', 3)).toContain('mean of 3 intervals')
    expect(phaseHistogramNote('avg', 1, true)).toContain('downsampled interval history')
  })

  it('skips VUser gap boundaries without creating zero-width bars and preserves genuine pauses', () => {
    const gap = { time: '4', timestampMs: T0 + 4000, vusers: 0, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null, isGapBoundary: 1 } as MetricsHistoryPoint
    const history = [avgPoint(1), avgPoint(2), gap, avgPoint(4)]
    const result = buildPhaseHistogram(history, 'avg')
    expect(result.bars).toHaveLength(3)
    expect(result.bars[1]).toMatchObject({ startMs: T0 + 1000, endMs: T0 + 2000 })
    // The bar after the gap keeps its 1s window [3s, 4s], leaving the skipped [2s, 3s] window empty.
    expect(result.bars[2]).toMatchObject({ startMs: T0 + 3000, endMs: T0 + 4000 })
  })

  it('snaps minor ticker drift contiguous, prevents backwards overlap, and fills downsampled runs', () => {
    const drifted = [
      { ...avgPoint(1), timestampMs: T0 + 1000 },
      { ...avgPoint(2), timestampMs: T0 + 2050 },
      { ...avgPoint(3), timestampMs: T0 + 2950 },
      { ...avgPoint(4), timestampMs: T0 + 33000 },
    ]
    const result = buildPhaseHistogram(drifted, 'avg')
    expect(result.bars[1]).toMatchObject({ startMs: T0 + 1000, endMs: T0 + 2050 })
    expect(result.bars[2]).toMatchObject({ startMs: T0 + 2050, endMs: T0 + 2950 })
    // Genuine 30s soft pause keeps its 1s sample window rather than stretching across 30s.
    expect(result.bars[3]).toMatchObject({ startMs: T0 + 32000, endMs: T0 + 33000 })

    const sampled = buildPhaseHistogram([avgPoint(4), avgPoint(8), avgPoint(12), avgPoint(42)], 'avg', { sampled: true })
    expect(sampled.bars[1].startMs).toBe(sampled.bars[0].endMs)
    expect(sampled.bars[2].startMs).toBe(sampled.bars[1].endMs)
    // A multi-stride pause in a sampled long run keeps a gap instead of stretching across the outage.
    expect(sampled.bars[3].startMs).toBe(T0 + 41000)
    expect(sampled.bars[3].endMs).toBe(T0 + 42000)
  })

  it('uses theme chart series tokens for phase colours and neutral for unsplit', () => {
    expect(PHASE_COMPONENTS.map(c => c.color)).toEqual([
      'var(--chart-6)',
      'var(--chart-3)',
      'var(--chart-1)',
      'var(--chart-5)',
      'var(--chart-2)',
    ])
    expect(NO_RESPONSE_COMPONENT.color).toBe('var(--text-muted)')
  })

  it('never merges across pauses or VUser gaps when bars exceed maxBars', () => {
    const history = [
      avgPoint(1),
      avgPoint(2),
      avgPoint(3),
      avgPoint(4),
      // 20s pause
      avgPoint(25),
      avgPoint(26),
    ]
    const result = buildPhaseHistogram(history, 'avg', { maxBars: 3 })
    expect(result.bars).toHaveLength(3)
    expect(result.bars[0]).toMatchObject({ startMs: T0, endMs: T0 + 2000, intervals: 2 })
    expect(result.bars[1]).toMatchObject({ startMs: T0 + 2000, endMs: T0 + 4000, intervals: 2 })
    expect(result.bars[2]).toMatchObject({ startMs: T0 + 24000, endMs: T0 + 26000, intervals: 2 })
    expect(result.bars[2].startMs).toBeGreaterThan(result.bars[1].endMs)
  })

  it('treats omitted avg components on phase-reporting intervals as 0 and weighs failed intervals by intervalAttempts', () => {
    // Interval 1: 10 attempts, reused connection (DNS omitted = 0 ms), server 80, total 80.
    // Interval 2: 90 failed attempts (tps 0, intervalAttempts 90), DNS 20, server 80, total 100.
    const reused = point(1, { tps: 10, intervalAttempts: 10, avgMs: 80, txServerMs: 80 })
    const failed = point(2, { tps: 0, errorPct: 100, intervalAttempts: 90, avgMs: 100, txDnsMs: 20, txServerMs: 80 })
    const result = buildPhaseHistogram([reused, failed], 'avg', { maxBars: 1 })
    expect(result.bars).toHaveLength(1)
    expect(result.bars[0].parts.dns).toBeCloseTo(18, 6)
    expect(result.bars[0].parts.server).toBeCloseTo(80, 6)
    expect(result.bars[0].total).toBeCloseTo(98, 6)
    expect(result.bars[0].stack).toBeCloseTo(result.bars[0].total!, 6)
  })

  it('computes availability while ignoring gap boundaries', () => {
    const gap = { time: 'gap', timestampMs: T0 + 5000, vusers: 0, tps: null, isGapBoundary: 1 } as unknown as MetricsHistoryPoint
    expect(phaseHistogramAvailability([gap])).toEqual({ avgAvailable: false, percentilesAvailable: false })
    expect(phaseHistogramAvailability([gap, avgPoint(1)])).toEqual({ avgAvailable: true, percentilesAvailable: false })
    expect(phaseHistogramAvailability([gap, point(1, { txServerP95Ms: 42 })])).toEqual({ avgAvailable: false, percentilesAvailable: true })
  })

  it('clamps wide post-gap windows to previousEndMs and never merges across isGapBoundary spacers', () => {
    const gap = { time: 'gap', timestampMs: T0 + 2500, vusers: 0, tps: null, isGapBoundary: 1 } as unknown as MetricsHistoryPoint
    // Interval 1 ends at 2s; spacer sits at 2.5s; Interval 2 ends at 4s with wide 5s window (raw start = -1s).
    // Clamping must keep startMs >= 2s (no overlap), and afterGap must prevent merging across the spacer even when maxBars = 1.
    const widePostGap = point(4, { sampleWindowSeconds: 5, avgMs: 100, txServerMs: 100 })
    const result = buildPhaseHistogram([avgPoint(1), avgPoint(2), gap, widePostGap], 'avg', { maxBars: 1 })
    expect(result.bars).toHaveLength(2)
    expect(result.bars[0]).toMatchObject({ startMs: T0, endMs: T0 + 2000, intervals: 2 })
    expect(result.bars[1]).toMatchObject({ startMs: T0 + 2000, endMs: T0 + 4000, intervals: 1, afterGap: true })
  })

  it('keeps jittery ticks, 5.18s collector hiccups, and distributed rows without sampleWindowSeconds contiguous while breaking on real pauses', () => {
    const jittered = [
      { ...avgPoint(1), timestampMs: T0 + 1000, sampleWindowSeconds: 1 },
      { ...avgPoint(2), timestampMs: T0 + 2380, sampleWindowSeconds: 1 },
      { ...avgPoint(3), timestampMs: T0 + 3150, sampleWindowSeconds: 1 },
      { ...avgPoint(4), timestampMs: T0 + 4600, sampleWindowSeconds: 1 },
      // Real-world collector hiccup (5.18s delta on ~1s window) must remain contiguous.
      { ...avgPoint(9), timestampMs: T0 + 9782, sampleWindowSeconds: 1.004 },
      // Genuine 12s pause (> 6x cadence) must break cleanly.
      { ...avgPoint(22), timestampMs: T0 + 21782, sampleWindowSeconds: 1 },
    ]
    const localResult = buildPhaseHistogram(jittered, 'avg')
    expect(localResult.bars).toHaveLength(6)
    expect(localResult.bars[1]).toMatchObject({ startMs: T0 + 1000, endMs: T0 + 2380 })
    expect(localResult.bars[2]).toMatchObject({ startMs: T0 + 2380, endMs: T0 + 3150 })
    expect(localResult.bars[3]).toMatchObject({ startMs: T0 + 3150, endMs: T0 + 4600 })
    expect(localResult.bars[4]).toMatchObject({ startMs: T0 + 4600, endMs: T0 + 9782 })
    expect(localResult.bars[1].afterGap).toBeUndefined()
    expect(localResult.bars[2].afterGap).toBeUndefined()
    expect(localResult.bars[3].afterGap).toBeUndefined()
    expect(localResult.bars[4].afterGap).toBeUndefined()
    // Genuine 12s pause breaks before the post-pause sample.
    expect(localResult.bars[5]).toMatchObject({ startMs: T0 + 20782, endMs: T0 + 21782, afterGap: true })

    // Distributed summaries omit sampleWindowSeconds: typical cadence is 1s, jitter up to 1.75s stays contiguous.
    const distributed = [1000, 2750, 3900, 4900].map((offset, index) => ({
      time: String(index),
      timestampMs: T0 + offset,
      vusers: 10,
      tps: 10,
      avgMs: 100,
      txDnsMs: 5,
      txConnectMs: 10,
      txTlsMs: 15,
      txServerMs: 50,
      txDownloadMs: 20,
    } as MetricsHistoryPoint))
    const distResult = buildPhaseHistogram(distributed, 'avg')
    expect(distResult.bars).toHaveLength(4)
    expect(distResult.bars.slice(1).every(bar => !bar.afterGap)).toBe(true)
    expect(distResult.bars[1].startMs).toBe(distResult.bars[0].endMs)
    expect(distResult.bars[2].startMs).toBe(distResult.bars[1].endMs)
    expect(distResult.bars[3].startMs).toBe(distResult.bars[2].endMs)
  })

  it('bridges server-downsampled long runs that keep 1s extrema next to bucket jumps while breaking on outages', () => {
    const history: MetricsHistoryPoint[] = []
    let t = 0
    for (let bucket = 0; bucket < 20; bucket += 1) {
      t += 1
      history.push(avgPoint(t))
      t += 1
      history.push(avgPoint(t))
      // Jump to next downsampling bucket (18s later): median delta stays 1s because 2 of 3 steps are 1s.
      t += 18
      history.push(avgPoint(t))
    }
    // Genuine 120s outage far above the 99th-percentile bucket stride (18s * 3 = 54s).
    t += 120
    history.push(avgPoint(t))
    history.push(avgPoint(t + 1))

    const result = buildPhaseHistogram(history, 'avg', { sampled: true, maxBars: 500 })
    const outageIndex = result.bars.findIndex(bar => bar.afterGap)
    expect(outageIndex).toBe(60)
    for (let i = 1; i < outageIndex; i += 1) {
      expect(result.bars[i].startMs).toBe(result.bars[i - 1].endMs)
      expect(result.bars[i].afterGap).toBeUndefined()
    }
    expect(result.bars[outageIndex].startMs).toBeGreaterThan(result.bars[outageIndex - 1].endMs)
  })

  it('bridges active zero-completion ticks (think time / pacing / warmup) while keeping idle pauses, unsplit traffic, and >30s stalls broken', () => {
    const activeIdle = (second: number): MetricsHistoryPoint => ({
      time: String(second),
      timestampMs: T0 + second * 1000,
      vusers: 8,
      tps: 0,
      intervalAttempts: 0,
      errorPct: null,
      avgMs: null,
      p50: null,
      p90: null,
      p95: null,
      p99: null,
      sampleWindowSeconds: 1,
    })
    const pausedZeroVusers = (second: number): MetricsHistoryPoint => ({
      time: String(second),
      timestampMs: T0 + second * 1000,
      vusers: 0,
      tps: 0,
      intervalAttempts: 0,
      errorPct: null,
      avgMs: null,
      p50: null,
      p90: null,
      p95: null,
      p99: null,
      sampleWindowSeconds: 1,
    })

    // Warmup active idle tick at 1s -> completion at 2s -> 2s think-time gap (3s, 4s) -> completion at 5s -> trailing cooldown tick at 6s.
    const paced = [
      activeIdle(1),
      avgPoint(2, { txDnsP95Ms: 8, txServerP95Ms: 60, p95: 75 }),
      activeIdle(3),
      activeIdle(4),
      avgPoint(5, { txServerMs: 80, avgMs: 110, txDnsP95Ms: 12, txServerP95Ms: 90, p95: 115 }),
      activeIdle(6),
    ]
    const pacedAvg = buildPhaseHistogram(paced, 'avg')
    expect(pacedAvg.bars).toHaveLength(2)
    expect(pacedAvg.bars[0]).toMatchObject({ startMs: T0, endMs: T0 + 4000, intervals: 1 })
    expect(pacedAvg.bars[1]).toMatchObject({ startMs: T0 + 4000, endMs: T0 + 6000, intervals: 1 })
    expect(pacedAvg.bars[1].afterGap).toBeUndefined()
    expect(pacedAvg.bars[0].parts.server).toBe(50)
    expect(pacedAvg.bars[1].parts.server).toBe(80)

    // Percentile mode bridges the exact same active zero-completion spans.
    const pacedP95 = buildPhaseHistogram(paced, 'p95')
    expect(pacedP95.bars).toHaveLength(2)
    expect(pacedP95.bars[1].startMs).toBe(pacedP95.bars[0].endMs)
    expect(pacedP95.bars[1].afterGap).toBeUndefined()

    // Genuine 0-VUser pause, unsplit completion traffic (tps > 0 with no phases), and >30s complete stall all still break.
    const withRealBreaks = [
      avgPoint(1),
      pausedZeroVusers(2),
      pausedZeroVusers(3),
      avgPoint(4),
      point(5, { tps: 5, avgMs: 30 }), // Unsplit completion without phases: must still break.
      avgPoint(6),
      ...Array.from({ length: 35 }, (_, i) => activeIdle(7 + i)),
      avgPoint(42),
    ]
    const broken = buildPhaseHistogram(withRealBreaks, 'avg')
    expect(broken.bars).toHaveLength(4)
    expect(broken.bars[1]).toMatchObject({ startMs: T0 + 3000, endMs: T0 + 4000, afterGap: true })
    expect(broken.bars[2]).toMatchObject({ startMs: T0 + 5000, endMs: T0 + 6000, afterGap: true })
    expect(broken.bars[3]).toMatchObject({ startMs: T0 + 41000, endMs: T0 + 42000, afterGap: true })
  })

  it('deduplicates same-timestamp intervals without creating zero-span bars and never bridges zero-TPS error-only intervals', () => {
    const duplicate = buildPhaseHistogram([
      avgPoint(1, { txServerMs: 20, avgMs: 20 }),
      avgPoint(1, { txServerMs: 50, avgMs: 50 }),
      avgPoint(2, { txServerMs: 60, avgMs: 60 }),
    ], 'avg')
    expect(duplicate.bars).toHaveLength(2)
    expect(duplicate.bars.every(bar => bar.endMs > bar.startMs)).toBe(true)
    expect(duplicate.bars[0].parts.server).toBe(50)
    expect(duplicate.bars[1].startMs).toBe(duplicate.bars[0].endMs)

    // Legacy row with errorPct: 100 and no intervalAttempts/tps/avgMs must still break rather than stretch as idle.
    const errorOnly = {
      time: 'err',
      timestampMs: T0 + 2000,
      vusers: 8,
      tps: 0,
      errorPct: 100,
      sampleWindowSeconds: 1,
    } as MetricsHistoryPoint
    const errResult = buildPhaseHistogram([avgPoint(1), errorOnly, avgPoint(3)], 'avg')
    expect(errResult.bars).toHaveLength(2)
    expect(errResult.bars[1].afterGap).toBe(true)
    expect(errResult.bars[1].startMs).toBe(T0 + 2000)
  })
})
