import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint } from '../../../types'
import { transactionChartSeriesKey } from '../../transactionChartSeries'
import { TIMELINE_GRAPHS } from '../timelineGraphModel'
import { timelineSummaryTable } from './timeline'

const lane = (id: string) => TIMELINE_GRAPHS.find(graph => graph.id === id)!

const point = (second: number, values: Partial<MetricsHistoryPoint>): MetricsHistoryPoint => ({
  time: String(second),
  timestampMs: second * 1000,
  vusers: 2,
  tps: 10,
  avgMs: 200,
  errorPct: 0,
  p50: 150,
  p90: 250,
  p95: 300,
  p99: 400,
  ...values,
})

describe('timelineSummaryTable', () => {
  it('summarises the intervals that measured a value: no response or a lost interval is not a 0', () => {
    const points = [
      point(1, { avgMs: 100, p95: 200, tps: 10 }),
      // Completed nothing: a measured 0 rate, no response time.
      point(2, { avgMs: null, p95: null, tps: 0, errorPct: null }),
      // A lost interval.
      { time: '3', timestampMs: 3000, vusers: Number.NaN, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null, isGapBoundary: 1 },
      point(4, { avgMs: 300, p95: 400, tps: 20 }),
    ]
    const table = timelineSummaryTable([lane('throughput'), lane('latency')], {}, points)!
    const row = (series: string) => table.rows.find(cells => cells[1] === series)!
    // [graph, series, min, mean, max, samples]
    expect(row('Avg response time').slice(2)).toEqual(['100', '200', '300', '2'])
    expect(row('P95 response time').slice(2)).toEqual(['200', '300', '400', '2'])
    expect(row('Throughput').slice(2)).toEqual(['0', '10', '20', '3'])
  })

  it('reads a selected transaction as the scoped lane draws it: 0 where an observed interval had no attempts', () => {
    const tps = transactionChartSeriesKey('Checkout', 'tps')
    const avg = transactionChartSeriesKey('Checkout', 'avgMs')
    const points = [
      point(1, { transactionBreakdown: 1, [tps]: 6, [avg]: 100 }),
      // Observed, Checkout had no attempts.
      point(2, { transactionBreakdown: 1 }),
      // Overflowed: Checkout may be in the folded row.
      point(3, { transactionBreakdown: 1, [transactionChartSeriesKey('__other__', 'tps')]: 2 }),
      point(4, { transactionBreakdown: 1, [tps]: 3, [avg]: 300 }),
    ]
    const table = timelineSummaryTable([lane('throughput'), lane('latency')], { txOnly: true, tx: ['Checkout'] }, points)!
    const row = (series: string) => table.rows.find(cells => cells[1] === series)!
    expect(row('Checkout · Throughput').slice(2)).toEqual(['0', '3', '6', '3'])
    expect(row('Checkout · Avg response time').slice(2)).toEqual(['100', '200', '300', '2'])
  })

  it('names what throughput and error rate count', () => {
    const table = timelineSummaryTable([lane('throughput'), lane('errors')], {}, [point(1, {})], 'script')!
    expect(table.rows.map(cells => cells[1])).toEqual(['Throughput · script transactions', 'Error rate · script transactions'])
  })
})
