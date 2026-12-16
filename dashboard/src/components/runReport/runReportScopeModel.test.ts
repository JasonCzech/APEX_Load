import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint, RunArchiveActionStats, RunArchiveReport } from '../../types'
import { transactionChartSeriesKey, transactionCountKey } from '../transactionChartSeries'
import {
  buildCompactVUserHeatmapModel,
  buildFilterCatalogItems,
  computeWindowTelemetrySummary,
  effectivePointVUsers,
  resolveSelectionGroups,
  scopeReportToSelectedItems,
  scopeTimelineHistory,
} from './runReportScopeModel'

function actionStats(overrides: Partial<RunArchiveActionStats> = {}): RunArchiveActionStats {
  return {
    transactions: 100,
    errors: 0,
    error_pct: 0,
    avg_response_ms: 80,
    min_response_ms: 20,
    max_response_ms: 250,
    p50_ms: 70,
    p90_ms: 140,
    p95_ms: 170,
    p99_ms: 210,
    peak_tps: 5,
    ...overrides,
  }
}

function makeCsiReport(): RunArchiveReport {
  const icdAuto = 'ICD_POST_https_csi_perf_t3_test_att_com_38443_Services_co'
  const idwolAuto = 'IDWOL_POST_https_csi_perf_t3_test_att_com_38443_Services_co'
  return {
    manifest: {
      schema_version: 'archive.v1',
      test_id: 'csi-2611',
      test_name: 'LOC-RUN-20261128-001',
      status: 'COMPLETE',
      created_at: '2026-11-28T21:00:00Z',
      completed_at: '2026-11-28T21:30:00Z',
      provenance: { project_id: 'default', total_vusers: 20 },
    } as RunArchiveReport['manifest'],
    overview: {
      transactions: 2400,
      errors: 12,
      error_pct: 0.5,
      avg_response_ms: 95,
      min_response_ms: 20,
      max_response_ms: 500,
      p50_ms: 85,
      p90_ms: 160,
      p95_ms: 195,
      p99_ms: 320,
      peak_tps: 10,
      peak_active_vusers: 20,
      total_tx_steps: 2400,
      resource_samples: 1800,
      interval_summaries: 120,
    } as unknown as RunArchiveReport['overview'],
    resource_peaks: {} as RunArchiveReport['resource_peaks'],
    metric_populations: {
      transaction: {
        ...actionStats({ transactions: 2400, errors: 12, error_pct: 0.5, avg_response_ms: 95, p95_ms: 195, peak_tps: 10 }),
        average_rate_per_second: 1.33,
        script_only: {
          ...actionStats({ transactions: 2000, errors: 12, error_pct: 0.6, avg_response_ms: 100, p95_ms: 205, peak_tps: 8 }),
          average_rate_per_second: 1.11,
        },
      },
      action: {
        ...actionStats({ transactions: 2000, errors: 12, error_pct: 0.6, avg_response_ms: 88, p95_ms: 180, peak_tps: 8 }),
        average_rate_per_second: 1.11,
      },
    },
    by_transaction: {
      InquireCollectionData: actionStats({ transactions: 900, errors: 10, error_pct: 1.11, avg_response_ms: 120, p95_ms: 240, peak_tps: 5, origin: 'script' }),
      ICD_Detail: actionStats({ transactions: 100, errors: 0, error_pct: 0, avg_response_ms: 60, p95_ms: 95, peak_tps: 1, origin: 'script' }),
      InquireDispatchWorkOrderList: actionStats({ transactions: 1000, errors: 2, error_pct: 0.2, avg_response_ms: 85, p95_ms: 165, peak_tps: 5, origin: 'script' }),
      SharedCheckout: actionStats({ transactions: 200, errors: 0, error_pct: 0, avg_response_ms: 70, p95_ms: 130, peak_tps: 2, origin: 'script' }),
      [icdAuto]: actionStats({ transactions: 100, errors: 0, error_pct: 0, avg_response_ms: 75, p95_ms: 140, peak_tps: 2, origin: 'automatic_request' }),
      [idwolAuto]: actionStats({ transactions: 100, errors: 0, error_pct: 0, avg_response_ms: 65, p95_ms: 125, peak_tps: 2, origin: 'automatic_request' }),
    },
    by_request: {
      [icdAuto]: actionStats({ transactions: 100, errors: 0 }),
      [idwolAuto]: actionStats({ transactions: 100, errors: 0 }),
    },
    by_action: {},
    sla_rows: {
      InquireCollectionData: {
        name: 'InquireCollectionData',
        volume: 900,
        p95_ms: 240,
        sla_ms: 200,
        has_sla: true,
        error_pct: 1.11,
        result: 'Failed SLA',
        result_kind: 'fail',
      },
      ICD_Detail: {
        name: 'ICD_Detail',
        volume: 100,
        p95_ms: 95,
        sla_ms: 200,
        has_sla: true,
        error_pct: 0,
        result: 'Passed',
        result_kind: 'pass',
      },
      InquireDispatchWorkOrderList: {
        name: 'InquireDispatchWorkOrderList',
        volume: 1000,
        p95_ms: 165,
        sla_ms: 200,
        has_sla: true,
        error_pct: 0.2,
        result: 'Passed',
        result_kind: 'pass',
      },
    },
    group_breakdown: {
      transaction: {
        '2611+ICD+T3': {
          totals: { ...actionStats({ transactions: 1100, errors: 10 }) },
          items: {
            InquireCollectionData: { ...actionStats({ transactions: 900, errors: 10 }) },
            ICD_Detail: { ...actionStats({ transactions: 100 }) },
            SharedCheckout: { ...actionStats({ transactions: 100 }) },
            [icdAuto]: { ...actionStats({ transactions: 100 }) },
          },
        },
        '2611+IDWOL': {
          totals: { ...actionStats({ transactions: 1100, errors: 2 }) },
          items: {
            InquireDispatchWorkOrderList: { ...actionStats({ transactions: 1000, errors: 2 }) },
            SharedCheckout: { ...actionStats({ transactions: 100 }) },
            [idwolAuto]: { ...actionStats({ transactions: 100 }) },
          },
        },
      },
    },
    error_patterns: [
      { signature: 'http_500', count: 10, sample: 'timeout', first_seen: '', latest_seen: '', actions: ['InquireCollectionData'] },
      { signature: 'http_502', count: 2, sample: 'bad gateway', first_seen: '', latest_seen: '', actions: ['InquireDispatchWorkOrderList'] },
    ],
    time_anatomy: {
      transactions: [
        { name: 'InquireCollectionData', count: 900, avg_ms: 120, p95_ms: 240, error_count: 10 },
        { name: 'InquireDispatchWorkOrderList', count: 1000, avg_ms: 85, p95_ms: 165, error_count: 2 },
      ],
    } as unknown as RunArchiveReport['time_anatomy'],
    kpis: {
      transaction: {
        population: 'transaction',
        label: 'Named transactions',
        count: 2400,
        errors: 12,
        kpis: [
          { id: 'avgResponseTime', label: 'Average response time', unit: 'ms', value: 95 },
          { id: 'p95', label: '95th percentile (P95)', unit: 'ms', value: 195 },
          { id: 'throughput', label: 'Average throughput', unit: '/s', value: 1.33, target: 2.0 },
        ],
      },
      script: {
        population: 'script',
        label: 'Script transactions',
        count: 2000,
        errors: 12,
        kpis: [],
      },
    },
  }
}

function makeHistoryPoint(
  offsetSec: number,
  icdVUsers: number,
  idwolVUsers: number,
  icdTps: number,
  icdAvgMs: number,
  icdAttempts: number,
  icdErrors: number,
  idwolTps: number,
  idwolAvgMs: number,
  idwolAttempts: number,
  idwolErrors: number,
): MetricsHistoryPoint {
  const baseMs = Date.parse('2026-11-28T21:00:00Z') + offsetSec * 1000
  const totalAttempts = icdAttempts + idwolAttempts
  const totalErrors = icdErrors + idwolErrors
  return {
    time: `${offsetSec}s`,
    timestampMs: baseMs,
    relativeMs: offsetSec * 1000,
    vusers: icdVUsers + idwolVUsers,
    tps: icdTps + idwolTps,
    avgMs: Math.round(((icdAvgMs * icdAttempts + idwolAvgMs * idwolAttempts) / Math.max(totalAttempts, 1)) * 10) / 10,
    errorPct: totalAttempts > 0 ? Math.round((totalErrors / totalAttempts) * 10000) / 100 : 0,
    p50: null,
    p90: null,
    p95: 180 + icdVUsers * 5,
    p99: null,
    sampleWindowSeconds: 1,
    transactionBreakdown: 1,
    '2611+ICD+T3_vusers': icdVUsers,
    '2611+IDWOL_vusers': idwolVUsers,
    [transactionChartSeriesKey('InquireCollectionData', 'tps')]: icdTps,
    [transactionChartSeriesKey('InquireCollectionData', 'avgMs')]: icdAvgMs,
    [transactionChartSeriesKey('InquireCollectionData', 'errorPct')]: icdAttempts > 0 ? (icdErrors / icdAttempts) * 100 : 0,
    [transactionCountKey('InquireCollectionData', 'attempts')]: icdAttempts,
    [transactionCountKey('InquireCollectionData', 'errors')]: icdErrors,
    [transactionChartSeriesKey('InquireDispatchWorkOrderList', 'tps')]: idwolTps,
    [transactionChartSeriesKey('InquireDispatchWorkOrderList', 'avgMs')]: idwolAvgMs,
    [transactionChartSeriesKey('InquireDispatchWorkOrderList', 'errorPct')]: idwolAttempts > 0 ? (idwolErrors / idwolAttempts) * 100 : 0,
    [transactionCountKey('InquireDispatchWorkOrderList', 'attempts')]: idwolAttempts,
    [transactionCountKey('InquireDispatchWorkOrderList', 'errors')]: idwolErrors,
  }
}

describe('runReportScopeModel', () => {
  it('resolves executing scenario groups as a deduplicated union without double counting', () => {
    const report = makeCsiReport()
    const items = buildFilterCatalogItems(report, 'transaction')

    expect(items.find(i => i.name === 'InquireCollectionData')?.origin).toBe('script')
    expect(items.find(i => i.name?.startsWith('ICD_POST_'))?.origin).toBe('automatic_request')

    // All unselected -> empty group override (uses point.vusers)
    expect(resolveSelectionGroups(items, [])).toEqual({
      groups: [],
      totalGroups: 2,
      isSubset: false,
      allKnownGroups: ['2611+ICD+T3', '2611+IDWOL'],
    })

    // Single transaction -> single group (1..10 VUsers)
    expect(resolveSelectionGroups(items, ['InquireCollectionData'])).toEqual({
      groups: ['2611+ICD+T3'],
      totalGroups: 2,
      isSubset: true,
      allKnownGroups: ['2611+ICD+T3', '2611+IDWOL'],
    })

    // Two transactions in the SAME group -> STILL single group, zero double counting!
    expect(resolveSelectionGroups(items, ['InquireCollectionData', 'ICD_Detail']).groups).toEqual(['2611+ICD+T3'])

    // Two transactions across distinct groups -> union of both groups
    expect(resolveSelectionGroups(items, ['InquireCollectionData', 'InquireDispatchWorkOrderList']).groups).toEqual([
      '2611+ICD+T3',
      '2611+IDWOL',
    ])

    // effectivePointVUsers sums each unique group ONCE even if duplicated
    const pt = makeHistoryPoint(10, 6, 6, 3, 120, 3, 0, 4, 85, 4, 0)
    expect(effectivePointVUsers(pt, ['2611+ICD+T3'])).toBe(6)
    expect(effectivePointVUsers(pt, ['2611+ICD+T3', '2611+ICD+T3'])).toBe(6)
    expect(effectivePointVUsers(pt, ['2611+ICD+T3', '2611+IDWOL', '2611+ICD+T3'])).toBe(12)
  })

  it('projects timeline history to selected items, applies VUsers bounds, and inserts gap boundaries', () => {
    const history: MetricsHistoryPoint[] = [
      makeHistoryPoint(1, 1, 1, 1, 50, 2, 0, 1, 80, 2, 0),   // group A = 1, both = 2
      makeHistoryPoint(2, 5, 5, 2, 100, 4, 1, 3, 90, 6, 0),  // group A = 5, both = 10
      makeHistoryPoint(3, 10, 10, 4, 220, 8, 2, 4, 95, 8, 0), // group A = 10, both = 20
      makeHistoryPoint(4, 5, 5, 2, 110, 4, 0, 3, 85, 6, 0),  // group A = 5, both = 10
    ]

    // Select InquireCollectionData with VUsers [4, 6] -> skips t=1 and t=3, leaving t=2 and t=4 separated by gap boundary
    const scoped = scopeTimelineHistory(history, {
      selectedNames: ['InquireCollectionData'],
      selectedGroups: ['2611+ICD+T3'],
      vusersMin: 4,
      vusersMax: 6,
    })

    expect(scoped).toHaveLength(3)
    expect(scoped[0].vusers).toBe(5)
    expect(scoped[0].tps).toBe(2)
    expect(scoped[0].avgMs).toBe(100)
    expect(scoped[0].errorPct).toBe(25)
    expect(scoped[1].isGapBoundary).toBe(1)
    expect(scoped[2].vusers).toBe(5)

    // Multi-item selection across distinct groups deduplicates VUsers (5+5=10, 10+10=20)
    const multi = scopeTimelineHistory(history, {
      selectedNames: ['InquireCollectionData', 'InquireDispatchWorkOrderList'],
      selectedGroups: ['2611+ICD+T3', '2611+IDWOL'],
      vusersMin: 15,
      vusersMax: 20,
    })
    expect(multi).toHaveLength(1)
    expect(multi[0].vusers).toBe(20)
    expect(multi[0].tps).toBe(8)
    // Error pct = 2 / (8 + 8) = 12.5%
    expect(multi[0].errorPct).toBe(12.5)
    // Multi-item p95 is cleared (not averaged without sketch)
    expect(multi[0].p95).toBeNull()
  })

  it('builds narrow-rail thermal micro-heatmap with Avg fallback when interval summaries lack per-tx P95', () => {
    const history: MetricsHistoryPoint[] = [
      makeHistoryPoint(1, 1, 1, 1, 50, 2, 0, 1, 80, 2, 0),
      makeHistoryPoint(2, 5, 5, 2, 120, 4, 0, 3, 90, 6, 0),
      makeHistoryPoint(3, 10, 10, 4, 300, 8, 2, 4, 95, 8, 0),
    ]
    const projectedSingle = scopeTimelineHistory(history, {
      selectedNames: ['InquireCollectionData'],
      selectedGroups: ['2611+ICD+T3'],
    })

    const heatmap = buildCompactVUserHeatmapModel(projectedSingle, {
      vusersMin: 4,
      vusersMax: 10,
      maxBuckets: 8,
    })
    expect(heatmap.latencyRowLabel).toBe('Avg')
    expect(heatmap.minObservedVusers).toBe(1)
    expect(heatmap.maxObservedVusers).toBe(10)
    expect(heatmap.buckets).toHaveLength(3)
    expect(heatmap.buckets[0].selected).toBe(false)
    expect(heatmap.buckets[1].selected).toBe(true)
    expect(heatmap.buckets[2].selected).toBe(true)
    expect(heatmap.hasErrorSignal).toBe(true)

    const summary = computeWindowTelemetrySummary(projectedSingle)
    expect(summary.minVusers).toBe(1)
    expect(summary.maxVusers).toBe(10)
    expect(summary.pointCount).toBe(3)

    // Interleaved resource-only rows (carrying whole-run vusers: 20 and no per-group fields)
    // must never leak 20 into single-group selection when the run has group VUsers.
    const interleaved = [
      history[0],
      { time: '21:01:30', timestampMs: 1700000090000, vusers: 12, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null, cpu: 45 },
      history[1],
      { time: '21:02:30', timestampMs: 1700000150000, vusers: 20, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null, cpu: 55 },
      history[2],
    ]
    const projectedInterleaved = scopeTimelineHistory(interleaved, {
      selectedNames: ['InquireCollectionData'],
      selectedGroups: ['2611+ICD+T3'],
    })
    expect(projectedInterleaved.map(p => p.vusers)).toEqual([1, 1, 5, 5, 10])
  })

  it('scopes RunArchiveReport KPIs, SLA rollup, breakdown, anatomy, and error patterns to selected 1:N items', () => {
    const report = makeCsiReport()
    expect(scopeReportToSelectedItems(report, [], 'transaction')).toBe(report)

    const peakOnly = scopeReportToSelectedItems(report, [], 'transaction', { peakActiveVUsersOverride: 18 })
    expect(peakOnly?.overview.peak_active_vusers).toBe(18)

    const reportWithoutGoalTile = {
      ...report,
      kpis: {
        transaction: {
          ...report.kpis!.transaction,
          kpis: [
            ...report.kpis!.transaction.kpis.filter(k => k.id !== 'throughput'),
            { id: 'vusersPeak', label: 'Peak VUsers', unit: '', value: 20 },
          ],
        },
      },
    }
    const scopedNoGoal = scopeReportToSelectedItems(reportWithoutGoalTile, ['InquireCollectionData'], 'transaction', {
      peakActiveVUsersOverride: 10,
    })
    expect(scopedNoGoal?.kpis?.transaction.kpis.some(k => k.id === 'throughput')).toBe(false)
    expect(scopedNoGoal?.kpis?.transaction.kpis.find(k => k.id === 'vusersPeak')?.value).toBe(10)

    const scoped = scopeReportToSelectedItems(report, ['InquireCollectionData', 'InquireDispatchWorkOrderList'], 'transaction', {
      peakActiveVUsersOverride: 20,
      mergedDistribution: {
        population: 'script',
        count: 1900,
        errors: 12,
        intervals: 10,
        quality: 'sketch',
        percentile_curve: [
          { p: 50, ms: 90 },
          { p: 90, ms: 185 },
          { p: 95, ms: 215 },
          { p: 99, ms: 330 },
        ],
      },
    })

    expect(scoped).not.toBeNull()
    expect(scoped!.overview.transactions).toBe(1900)
    expect(scoped!.overview.errors).toBe(12)
    expect(scoped!.overview.p95_ms).toBe(215)
    expect(scoped!.overview.percentile_quality).toBe('approximate')
    expect(scoped!.sla_rollup).toEqual({
      evaluated: 2,
      passed: 1,
      warned: 0,
      failed: 1,
      na: 0,
      worst_kind: 'fail',
    })
    expect(Object.keys(scoped!.by_transaction || {})).toEqual(['InquireCollectionData', 'InquireDispatchWorkOrderList'])
    expect(scoped!.time_anatomy?.transactions).toHaveLength(2)
    expect(scoped!.error_patterns).toHaveLength(2)
    expect(scoped!.kpis?.transaction.kpis.find(k => k.id === 'p95')?.value).toBe(215)
    expect(scoped!.kpis?.transaction.kpis.find(k => k.id === 'throughput')?.target).toBe(2.0)

    const withAutoRequest = {
      ...report,
      by_transaction: {
        ...report.by_transaction,
        AutoHTTP: {
          transactions: 400,
          errors: 40,
          error_pct: 10,
          avg_response_ms: 30,
          min_response_ms: 5,
          max_response_ms: 80,
          origin: 'auto_request' as const,
        },
      },
    }
    const scopedMixed = scopeReportToSelectedItems(withAutoRequest, ['InquireCollectionData', 'AutoHTTP'], 'transaction')
    expect(scopedMixed?.metric_populations?.transaction.transactions).toBe(1300)
    expect(scopedMixed?.metric_populations?.transaction.script_only?.transactions).toBe(900)

    // Case-insensitive matching across by_transaction, sla_rows, group_breakdown, time_anatomy, error_patterns, and RT SLA results.
    const mixedCaseReport: RunArchiveReport = {
      ...report,
      by_transaction: {
        checkout: {
          transactions: 120,
          errors: 3,
          error_pct: 2.5,
          avg_response_ms: 210,
          min_response_ms: 40,
          max_response_ms: 600,
          p95_ms: 350,
          percentile_quality: 'exact',
        },
      },
      sla_rows: {
        Checkout: {
          name: 'Checkout',
          volume: 120,
          p95_ms: 350,
          sla_ms: 500,
          has_sla: true,
          error_pct: 2.5,
          result_kind: 'pass',
          result: 'Pass',
        },
      },
      group_breakdown: {
        transaction: {
          Buyers: {
            items: {
              checkout: {
                transactions: 120,
                errors: 3,
                error_pct: 2.5,
                avg_response_ms: 210,
                min_response_ms: 40,
                max_response_ms: 600,
              },
            },
            totals: {
              transactions: 120,
              errors: 3,
              error_pct: 2.5,
              avg_response_ms: 210,
              min_response_ms: 40,
              max_response_ms: 600,
            },
          },
        },
      },
      time_anatomy: {
        ...report.time_anatomy,
        transactions: [
          {
            name: 'checkout',
            count: 120,
            avg_ms: 210,
            p95_ms: 350,
            error_count: 3,
          },
        ],
      } as unknown as RunArchiveReport['time_anatomy'],
      error_patterns: [
        { signature: 'http_502', count: 3, sample: 'Bad Gateway', first_seen: '', latest_seen: '', actions: ['checkout'] },
      ],
      transaction_response_time_sla_results: [
        {
          group: 'Buyers',
          transaction: 'Checkout',
          threshold_ms: 500,
          required_met_pct: 95,
          total_count: 120,
          eligible_success_count: 117,
          excluded_error_count: 3,
          missed_count: 0,
          missed_pct: 0,
          met_pct: 100,
          status: 'pass' as const,
          threshold_source: 'script',
        },
      ],
    } as RunArchiveReport

    const mixedCatalog = buildFilterCatalogItems(mixedCaseReport, 'transaction', [])
    expect(mixedCatalog.find(item => item.name === 'checkout')?.slaStatus).toBe('pass')
    expect(resolveSelectionGroups(mixedCatalog, ['Checkout']).groups).toEqual(['Buyers'])

    const scopedMixedCase = scopeReportToSelectedItems(mixedCaseReport, ['Checkout'], 'transaction')
    expect(Object.keys(scopedMixedCase?.by_transaction || {})).toEqual(['checkout'])
    expect(Object.keys(scopedMixedCase?.sla_rows || {})).toEqual(['Checkout'])
    expect(Object.keys(scopedMixedCase?.group_breakdown?.transaction?.Buyers?.items || {})).toEqual(['checkout'])
    expect(scopedMixedCase?.time_anatomy?.transactions?.map(tx => tx.name)).toEqual(['checkout'])
    expect(scopedMixedCase?.error_patterns).toHaveLength(1)
    expect(scopedMixedCase?.transaction_response_time_sla_results).toHaveLength(1)
  })
})
