import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint } from '../../types'
import { transactionChartSeriesKey } from '../transactionChartSeries'
import { computeLaneSummaryRows, formatTimelineStat } from './timelineSummaryModel'

const point = (second: number, extra: Partial<MetricsHistoryPoint> = {}): MetricsHistoryPoint => ({
  time: String(second),
  timestampMs: second * 1000,
  vusers: 10,
  tps: 20,
  avgMs: 100,
  errorPct: 0,
  p50: 80,
  p90: 95,
  p95: 120,
  p99: 150,
  ...extra,
})

describe('timelineSummaryModel', () => {
  it('computes min, mean, max, and samples while ignoring null and NaN intervals', () => {
    const rows = computeLaneSummaryRows(
      [{ key: 'p95', name: 'P95 response time', color: '#0f766e' }],
      false,
      [
        point(1, { p95: 120 }),
        point(2, { p95: null }),
        point(3, { p95: Number.NaN }),
        point(4, { p95: 180 }),
      ],
    )
    expect(rows).toHaveLength(1)
    expect(rows[0]).toMatchObject({
      key: 'p95',
      name: 'P95 response time',
      min: 120,
      mean: 150,
      max: 180,
      samples: 2,
      minText: '120',
      meanText: '150',
      maxText: '180',
      samplesText: '2',
    })
  })

  it('uses per-entity transaction zero-fill when perEntity is true and drops unmeasured series', () => {
    const keyA = transactionChartSeriesKey('Checkout', 'tps')
    const keyEmpty = transactionChartSeriesKey('Empty', 'tps')
    const rows = computeLaneSummaryRows(
      [{ key: keyA, name: 'Checkout · Throughput', color: '#0f766e' }],
      true,
      [
        point(1, { transactionBreakdown: 1, [keyA]: 6 }),
        point(2, { transactionBreakdown: 1 }),
        point(3, { transactionBreakdown: 1, [keyA]: 3 }),
      ],
    )
    expect(rows).toHaveLength(1)
    expect(rows[0]).toMatchObject({ min: 0, mean: 3, max: 6, samples: 3 })

    // Without measured points (or when transactionBreakdown is unset and series absent), the empty row is omitted.
    const omitted = computeLaneSummaryRows(
      [{ key: keyEmpty, name: 'Empty · Avg response time', color: '#b45309' }],
      true,
      [point(1, { transactionBreakdown: 0 })],
    )
    expect(omitted).toEqual([])
  })

  it('formats small decimals with up to two places and values >= 100 rounded', () => {
    expect(formatTimelineStat(12.345)).toBe('12.35')
    expect(formatTimelineStat(100.4)).toBe('100')
    expect(formatTimelineStat(177.5)).toBe('178')
  })

  it('ignores synthetic isGapBoundary marker rows when computing VUsers stats', () => {
    const rows = computeLaneSummaryRows(
      [{ key: 'vusers', name: 'Active VUsers', color: '#0f766e' }],
      false,
      [
        point(1, { vusers: 10 }),
        { ...point(2, { vusers: 0 }), isGapBoundary: 1 },
        point(3, { vusers: 20 }),
      ],
    )
    expect(rows).toHaveLength(1)
    expect(rows[0]).toMatchObject({ min: 10, mean: 15, max: 20, samples: 2 })
  })
})
