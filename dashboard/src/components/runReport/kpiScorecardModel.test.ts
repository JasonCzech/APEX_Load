import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint, RunArchiveReport } from '../../types'
import { groupTimelineSeriesKey } from './timelineGraphModel'
import { buildKpiBreakdown, formatKpiBreakdownThroughput } from './kpiScorecardModel'
import { collapseTransactions } from './transactionCollapseModel'

const sampleReport = {
  overview: { transactions: 120, peak_tps: 20, peak_active_vusers: 15 },
  metric_populations: {
    transaction: {
      transactions: 160,
      errors: 2,
      error_pct: 1.25,
      avg_response_ms: 130,
      p95_ms: 480,
      p99_ms: 610,
      peak_tps: 20,
      percentile_quality: 'approximate',
      script_only: {
        transactions: 80,
        errors: 2,
        error_pct: 2.5,
        avg_response_ms: 220,
        p95_ms: 500,
        p99_ms: 650,
        peak_tps: 14,
      },
    },
    action: {
      transactions: 180,
      errors: 0,
      error_pct: 0,
      avg_response_ms: 95,
      p95_ms: 190,
      p99_ms: 240,
      peak_tps: 30,
    },
  },
  group_breakdown: {
    transaction: {
      Orders: {
        totals: {
          transactions: 80,
          errors: 2,
          error_pct: 2.5,
          avg_response_ms: 220,
          p95_ms: 500,
          p99_ms: 650,
          peak_tps: 14,
          percentile_quality: 'approximate',
        },
        items: {},
      },
      '': {
        totals: {
          transactions: 40,
          errors: 1,
          error_pct: 2.5,
          avg_response_ms: 190,
          p95_ms: 410,
          p99_ms: 520,
          average_rate_per_second: 8,
        },
        items: {},
      },
    },
  },
  load_level_summaries: [
    { group: 'Orders', target_vusers: 12 },
    { group: '__total__', target_vusers: 99 },
  ],
  by_transaction: {
    Checkout: {
      transactions: 80,
      errors: 2,
      error_pct: 2.5,
      avg_response_ms: 220,
      p95_ms: 500,
      p99_ms: 650,
      peak_tps: 14,
      origin: 'script',
    },
    AutoRequestRow: {
      transactions: 80,
      errors: 0,
      error_pct: 0,
      avg_response_ms: 40,
      p95_ms: 70,
      p99_ms: 90,
      peak_tps: 14,
      origin: 'auto_request',
    },
  },
  by_request: {
    'POST /checkout': {
      transactions: 180,
      errors: 0,
      error_pct: 0,
      avg_response_ms: 95,
      p95_ms: 190,
      p99_ms: 240,
      peak_tps: 30,
    },
  },
} as unknown as RunArchiveReport

describe('kpiScorecardModel', () => {
  it('returns null in overall mode or without a report', () => {
    expect(buildKpiBreakdown(sampleReport, 'transaction', undefined, [], 'overall')).toBeNull()
    expect(buildKpiBreakdown(null, 'transaction', undefined, [], 'group')).toBeNull()
  })

  it('builds group breakdown rows with peak VUsers from history or load levels, and puts ungrouped last', () => {
    const history = [
      { time: '00:01', timestampMs: 1000, [groupTimelineSeriesKey('Orders', 'vusers')]: 18 },
    ] as unknown as MetricsHistoryPoint[]
    const breakdown = buildKpiBreakdown(sampleReport, 'transaction', undefined, history, 'group')!
    expect(breakdown.entityLabel).toBe('Group')
    expect(breakdown.hasPeakVusers).toBe(true)
    expect(breakdown.rows.map(row => row.name)).toEqual(['Orders', 'No group'])
    expect(breakdown.rows[0]).toMatchObject({
      count: 80,
      p95Ms: 500,
      throughput: 14,
      peakVusers: 18,
      percentileQuality: 'approximate',
    })
    expect(breakdown.rows[1].throughput).toBe(8)
  })

  it('returns an ungrouped note when group breakdown is missing for the population', () => {
    const breakdown = buildKpiBreakdown(sampleReport, 'action', undefined, [], 'group')!
    expect(breakdown.rows).toEqual([])
    expect(breakdown.ungroupedNote).toMatch(/No per-group breakdown/)
  })

  it('builds transaction breakdown rows, excludes automatic rows when collapsed, and labels Requests for action population', () => {
    const collapse = collapseTransactions(sampleReport)
    const txBreakdown = buildKpiBreakdown(sampleReport, 'transaction', collapse, [], 'transaction')!
    expect(txBreakdown.entityLabel).toBe('Transaction')
    expect(txBreakdown.rows.map(row => row.name)).toEqual(['Checkout'])

    const reqBreakdown = buildKpiBreakdown(sampleReport, 'action', undefined, [], 'transaction')!
    expect(reqBreakdown.entityLabel).toBe('Request')
    expect(reqBreakdown.rows.map(row => row.name)).toEqual(['POST /checkout'])
    expect(formatKpiBreakdownThroughput(reqBreakdown.rows[0].throughput)).toContain('30')
  })
})
