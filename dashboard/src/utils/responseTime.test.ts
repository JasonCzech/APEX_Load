import { describe, expect, it } from 'vitest'

import { carryForwardPositiveResponseTimes, mapArchiveSummarySamples, summarizeExecutionChartData } from '../components/testExecutionArchiveChartModel'
import { mapExecutionMetricToHistoryPoint } from '../components/testExecutionMetricsModel'
import { transactionChartSeriesKey } from '../components/transactionChartSeries'
import { buildBreachWindows, formatMs } from '../components/runReport/runReportModel'
import { scopeReportToSelectedItems, scopeTimelineHistory } from '../components/runReport/runReportScopeModel'
import { sustainedBreachWindows } from '../components/runReport/charts/runShapeModel'
import { compareScoreboardRows, type ScoreboardItem } from '../components/runReport/slaScoreboardModel'
import { buildTransactionRunRows, transactionTableSections } from '../components/commandCenterScenarioRows'
import { comparisonCsvFilename, buildComparisonActionCsv } from '../components/comparisonCsv'
import type { IntervalSummaryRecord, LiveMetrics, RunArchiveActionStats, RunArchiveReport, TestSummary } from '../types'
import { hasNoResponseTime, parseServerJSON } from './responseTime'

const UNTIMED = { avg_response_ms: 0, min_response_ms: 0, max_response_ms: 0, p50_ms: 0, p90_ms: 0, p95_ms: 0, p99_ms: 0, percentile_quality: 'unavailable' }

function stats(transactions: number, ms: number, notTimed = 0): RunArchiveActionStats {
  if (notTimed >= transactions) return { transactions, errors: 0, error_pct: 0, not_timed: notTimed, ...UNTIMED }
  return { transactions, errors: 0, error_pct: 0, avg_response_ms: ms, min_response_ms: ms - 10, max_response_ms: ms + 10, p50_ms: ms, p90_ms: ms, p95_ms: ms, p99_ms: ms, ...(notTimed ? { not_timed: notTimed } : {}) }
}

/** What the page holds after the server's JSON is parsed. */
function received<T>(value: T): T {
  return parseServerJSON(JSON.stringify(value)) as T
}

describe('parseServerJSON', () => {
  it('leaves a payload without attempts that were not timed as it is', () => {
    const payload = { avg_response_ms: 0, p95_ms: 0, percentile_quality: 'unavailable', groups: { A: { count: 0, avg_ms: 0 } } }
    expect(received(payload)).toEqual(payload)
  })

  it('makes the times of rows without a timed attempt unknown, and no others', () => {
    const report = received({
      by_transaction: { Never: stats(10, 0, 10), Mixed: stats(10, 900, 4), Always: stats(10, 1500) },
      transactions: { Never: { count: 3, not_timed: 3, avg_ms: 0 }, Mixed: { count: 3, not_timed: 1, avg_ms: 900 } },
      anatomy: { duration: { samples: 0, percentile_quality: 'unavailable', p50_ms: 0, max_ms: 0 } },
      sla_rollup: { evaluated: 1, not_timed: 1 },
    })
    const { Never, Mixed, Always } = report.by_transaction
    expect([Never.avg_response_ms, Never.min_response_ms, Never.max_response_ms, Never.p50_ms, Never.p95_ms, Never.p99_ms].every(Number.isNaN)).toBe(true)
    expect(Never.transactions).toBe(10)
    expect(Mixed).toEqual(stats(10, 900, 4))
    expect(Always).toEqual(stats(10, 1500))
    expect(report.transactions.Never.avg_ms).toBeNaN()
    expect(report.transactions.Mixed.avg_ms).toBe(900)
    expect(report.anatomy.duration.p50_ms).toBeNaN()
    expect(report.sla_rollup).toEqual({ evaluated: 1, not_timed: 1 })
    expect(formatMs(Never.p95_ms)).toBe(formatMs(undefined))
    expect(hasNoResponseTime(Never)).toBe(true)
    expect(hasNoResponseTime(Mixed)).toBe(false)
  })

  it('keeps the times of a load group whose only timed attempt failed', () => {
    // A group's `transactions` are its successes.
    const group = { name: 'iPad', transactions: 1, errors: 1, not_timed: 1, avg_response_ms: 15000, p95_ms: 15000 }
    expect(received({ groups: { iPad: group } }).groups.iPad).toEqual(group)
    const untimed = received({ ...group, not_timed: 2, avg_response_ms: 0, p95_ms: 0 })
    expect(untimed.p95_ms).toBeNaN()
    expect(hasNoResponseTime(untimed)).toBe(true)
  })
})

function interval(second: number, p95: number | null): IntervalSummaryRecord {
  const at = new Date(Date.UTC(2026, 11, 23, 10, 0, second)).toISOString()
  const times = p95 === null ? { ...UNTIMED, not_timed: 5 } : { avg_response_ms: p95, p50_ms: p95, p90_ms: p95, p95_ms: p95, p99_ms: p95 }
  return {
    timestamp: at, test_id: 't', test_name: 't', active_vusers: 1, tps: 5, error_pct: 0, total_transactions: 5, total_errors: 0, sample_window_seconds: 1, ...times,
    groups: { Mobile: { name: 'Mobile', vusers: 1, transactions: 5, errors: 0, tps: 5, ...times } },
    transactions: { Open: { name: 'Open', tps: 5, count: 5, errors: 0, avg_ms: p95 ?? 0, ...(p95 === null ? { not_timed: 5 } : {}) } },
  } as IntervalSummaryRecord
}

describe('an interval without a timed attempt', () => {
  const history = mapArchiveSummarySamples(received([interval(0, 4000), interval(1, null), interval(2, 4000)]))

  it('is a gap in every response-time line and still counts', () => {
    expect(history[1]).toMatchObject({ avgMs: null, p50: null, p95: null, p99: null, tps: 5, errorPct: 0, responseNotTimed: 1 })
    expect(history[1].Mobile_p95).toBeNaN()
    expect(history[1][transactionChartSeriesKey('Open', 'avgMs')]).toBeNaN()
    expect(history[0]).not.toHaveProperty('responseNotTimed')
    expect(summarizeExecutionChartData(history)).toMatchObject({ avgLatency: 4000, avgTps: 5 })
  })

  it('does not end a breach of the P95 limit', () => {
    expect(buildBreachWindows(history, 2000, undefined, point => point.timestampMs!)).toEqual([{ start: history[0].timestampMs, end: history[2].timestampMs }])
    expect(sustainedBreachWindows(history, 'p95', 2000)).toEqual([{ start: history[0].timestampMs, end: history[2].timestampMs }])
    // Errors in the interval without a response time do not end the P95 breach.
    const mixed = [history[0], { ...history[1], errorPct: 100 }, { ...history[1], timestampMs: history[1].timestampMs! + 100 }, history[2]]
    expect(buildBreachWindows(mixed, 2000, 5, point => point.timestampMs!)).toEqual([{ start: history[0].timestampMs, end: history[2].timestampMs }])
    // A P95 breach that ended holds no later error breach together.
    const at = (index: number, change: object) => ({ ...history[1], timestampMs: 1000 * index, ...change })
    const ended = [at(0, { p95: 4000, responseNotTimed: undefined }), at(1, { p95: 500, responseNotTimed: undefined }), at(2, { errorPct: 100 }), at(3, {}), at(4, { errorPct: 100 })]
    expect(buildBreachWindows(ended, 2000, 5, point => point.timestampMs!)).toEqual([0, 2000, 4000].map(ms => ({ start: ms, end: ms })))
    // An error-rate breach ends where the errors do.
    const errors = history.map((point, index) => ({ ...point, errorPct: index === 0 ? 50 : 0 }))
    expect(buildBreachWindows(errors, undefined, 1, point => point.timestampMs!)).toEqual([{ start: history[0].timestampMs, end: history[0].timestampMs }])
  })

  it('stays a gap where the live charts carry the last response time forward', () => {
    const carried = carryForwardPositiveResponseTimes(history)
    expect(carried[1].p95).toBeNull()
    expect(carried[1].Mobile_p95).toBeNaN()
    expect(carried[1][transactionChartSeriesKey('Open', 'avgMs')]).toBeNaN()
    const idle = history.map((point, index) => index === 1 ? { ...point, responseNotTimed: undefined, p95: 0, Mobile_p95: 0 } : point)
    expect(carryForwardPositiveResponseTimes(idle)[1]).toMatchObject({ p95: 4000, Mobile_p95: 4000 })
  })

  it('is a gap in the live history', () => {
    const live = received({ timestamp: '2026-12-23T10:00:00Z', active_vusers: 1, tps: 5, error_pct: 0, total_transactions: 5, total_errors: 0, not_timed: 5, ...UNTIMED, transactions: { Open: { name: 'Open', count: 5, errors: 0, not_timed: 5, avg_ms: 0, p50_ms: 0, p90_ms: 0, p95_ms: 0, p99_ms: 0, percentile_quality: 'unavailable' } } } as unknown as LiveMetrics)
    const point = mapExecutionMetricToHistoryPoint(live)
    expect(point).toMatchObject({ avgMs: null, p95: null, tps: 5, responseNotTimed: 1 })
    expect(point[transactionChartSeriesKey('Open', 'p95')]).toBeNaN()
  })
})

describe('selections and groups', () => {
  const byTransaction = { Never: stats(10, 0, 10), Mixed: stats(10, 900, 5), Always: stats(5, 1500) }
  const report = received({
    overview: { ...stats(25, 1200, 15), peak_active_vusers: 1 }, by_transaction: byTransaction, by_action: byTransaction,
    metric_populations: { transaction: { ...stats(25, 1200, 15), average_rate_per_second: 1 } },
    kpis: { transaction: { population: 'transaction', label: 'Transactions', kpis: [{ id: 'avgResponseTime', value: 1200 }, { id: 'p95', value: 1500 }, { id: 'errorRate', value: 0 }] } },
  }) as unknown as RunArchiveReport

  it('weighs a selection by its timed attempts', () => {
    const scoped = scopeReportToSelectedItems(report, ['Never', 'Mixed', 'Always'], 'transaction')!
    expect(scoped.overview).toMatchObject({ transactions: 25, not_timed: 15, avg_response_ms: 1200, min_response_ms: 890, max_response_ms: 1510 })
  })

  it('gives a selection without a timed attempt no response time', () => {
    const twice = received({ ...report, by_transaction: { ...byTransaction, Again: stats(4, 0, 4) } }) as RunArchiveReport
    for (const names of [['Never'], ['Never', 'Again']]) {
      const scoped = scopeReportToSelectedItems(twice, names, 'transaction')!
      expect(scoped.overview.avg_response_ms).toBeNaN()
      expect(scoped.overview.p95_ms).toBeNaN()
      expect(scoped.overview.percentile_quality).toBe('unavailable')
      expect(scoped.kpis?.transaction?.kpis.map(kpi => kpi.value)).toEqual([null, null, 0])
    }
  })

  it('weighs an interval of a selection by its timed attempts', () => {
    const row = interval(0, 1000)
    row.transactions = {
      Mixed: { name: 'Mixed', tps: 5, count: 5, errors: 0, avg_ms: 1000, not_timed: 4 },
      Always: { name: 'Always', tps: 3, count: 3, errors: 0, avg_ms: 2000 },
      Never: { name: 'Never', tps: 9, count: 9, errors: 0, avg_ms: 0, not_timed: 9 },
    }
    const history = mapArchiveSummarySamples(received([row]))
    expect(scopeTimelineHistory(history, { selectedNames: ['Mixed', 'Always', 'Never'], selectedGroups: [] })[0]).toMatchObject({ avgMs: 1750, tps: 17 })
    expect(scopeTimelineHistory(history, { selectedNames: ['Never'], selectedGroups: [] })[0]).toMatchObject({ avgMs: null, p95: null, tps: 9 })
  })

  it('heads a live group with the average of its timed attempts', () => {
    const times = (ms: number) => ({ avg_ms: ms, p50_ms: ms, p90_ms: ms, p95_ms: ms, p99_ms: ms })
    const metrics = received({ transactions: {
      Never: { name: 'Never', count: 6, errors: 0, not_timed: 6, percentile_quality: 'unavailable', ...times(0) },
      Mixed: { name: 'Mixed', count: 4, errors: 0, not_timed: 3, ...times(1000) },
      Always: { name: 'Always', count: 1, errors: 0, ...times(2000) },
    } }) as unknown as LiveMetrics
    const rows = buildTransactionRunRows(metrics, undefined, undefined, undefined, 'Mobile')
    expect(rows.find(row => row.name === 'Never')?.art).toBeNaN()
    const [section] = transactionTableSections(rows, rows, [], { key: 'name', direction: 'asc' } as unknown as Parameters<typeof transactionTableSections>[3])
    expect(section.summary).toMatchObject({ attempts: 11, art: 1500 })
  })

  it('sorts and exports a missing response time as missing', () => {
    const rows = [{ name: 'Always', p95_ms: 1500 }, { name: 'Never', p95_ms: Number.NaN }, { name: 'Mixed', p95_ms: 900 }] as ScoreboardItem[]
    expect([...rows].sort((a, b) => compareScoreboardRows(a, b, 'p95', 'desc')).map(row => row.name)).toEqual(['Always', 'Mixed', 'Never'])
    const card = { test: { id: 'run', name: 'Run' } as TestSummary, report }
    expect(comparisonCsvFilename([card])).toContain('run')
    const line = buildComparisonActionCsv([card], 'transaction').split('\n').find(text => text.startsWith('Never'))
    expect(line).toMatch(/,10,0,0,,,,,,/)
  })
})
