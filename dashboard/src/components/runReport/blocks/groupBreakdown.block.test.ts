import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import type { ReportKpi } from '../runReportModel'
import { groupBreakdownBlock, snapshotGroupBreakdown } from './groupBreakdown'
import type { BlockContext } from './types'

const stats = (transactions: number, p95: number, errors = 0) => ({
  transactions, errors, error_pct: transactions ? (errors / transactions) * 100 : 0, avg_response_ms: p95 * 0.7, p90_ms: p95 * 0.9, p95_ms: p95, max_response_ms: p95 * 2, average_rate_per_second: transactions / 600,
})

const report = {
  manifest: {},
  overview: {},
  metric_populations: { transaction: stats(1900, 1100, 2) },
  by_transaction: { Login: stats(1000, 1149, 2), Search: stats(900, 818) },
  group_breakdown: {
    transaction: {
      Shoppers: { totals: stats(1900, 1100, 2), items: { Login: stats(1000, 1149, 2), Search: stats(900, 818) } },
    },
  },
  load_level_summaries: [
    { group: '__total__', stage_index: 0, name: 'Stage 1', target_vusers: 10, observed_duration_seconds: 300, requests: 900, errors: 0, error_rate_pct: 0, throughput: 3, p50_ms: 400, p90_ms: 700, p95_ms: 800, p99_ms: 900 },
    { group: '__total__', stage_index: 1, name: 'Stage 2', target_vusers: 20, observed_duration_seconds: 120, requests: 1000, errors: 2, error_rate_pct: 0.2, throughput: 8.3, p50_ms: 500, p90_ms: 900, p95_ms: 1149, p99_ms: 1400, partial: true, percentile_quality: 'approximate' },
  ],
} as unknown as RunArchiveReport

const kpis: ReportKpi[] = [
  { id: 'p95', label: 'P95 response time', value: '1,100 ms', tone: 'danger', sparkline: [], delta: '+12%' },
  { id: 'peakTps', label: 'Peak throughput', value: '8.3/s', tone: 'good', sparkline: [] },
]

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report,
  history: [],
  kpis,
  population: 'transaction',
  populationLabel: 'Named transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
  ...overrides,
})

describe('Group breakdown block', () => {
  it('captures the table by group and transaction in the card\'s labels, the other KPIs as run facts', async () => {
    const snapshot = await snapshotGroupBreakdown(context(), {})
    const [table] = snapshot.tables ?? []
    expect(table.columns.map(column => column.label)).toEqual(['Group / transaction', 'Count', 'Errors', 'Error rate (%)', 'Avg response time (ms)', 'P90 (ms)', 'P95 (ms)', 'Max (ms)', 'Run average throughput (/s)'])
    expect(table.rows.map(row => row[0])).toEqual(['Whole run', 'Shoppers (2 transactions)', 'Login', 'Search'])
    // The whole-run row carries the KPI's baseline delta, as on the page.
    expect(table.rows[0][6]).toBe('1,100 (+12%)')
    expect(table.rows[2].slice(1, 3)).toEqual(['1,000', '2'])
    expect(snapshot.facts).toEqual([{ label: 'Peak throughput', value: '8.3/s', tone: 'good' }])
    expect(snapshot.scope).toBe('Named transactions · whole captured run · by group and transaction')
  })

  it('captures the load stages in the stages mode, and falls back to groups for a run without stages', async () => {
    const snapshot = await snapshotGroupBreakdown(context(), { mode: 'stages' })
    const [table] = snapshot.tables ?? []
    expect(table.columns).toHaveLength(12)
    expect(table.rows[1].slice(0, 4)).toEqual(['Total', 'Stage 2 (partial)', '20', '2m'])
    expect(table.rows[1][10]).toBe('≈ 1,149')
    expect(snapshot.scope).toMatch(/^Performance by load stage · 2 stages/)

    const flat = await snapshotGroupBreakdown(context({ report: { ...report, load_level_summaries: [] } as RunArchiveReport }), { mode: 'stages' })
    expect(flat.tables?.[0].rows[0][0]).toBe('Whole run')
    expect(flat.notes).toContain('This run has no load stages; the results by group are shown.')
  })

  it('maps the page\'s stage view to the mode and back, and is unavailable without a report', () => {
    expect(groupBreakdownBlock.pickView({ stage: true, sort: { key: 'p95', dir: 'asc' } })).toEqual({ mode: 'stages' })
    expect(groupBreakdownBlock.pickView({})).toEqual({})
    expect(groupBreakdownBlock.toDefinitionView({ mode: 'stages' })).toEqual({ mode: 'stages' })
    expect(groupBreakdownBlock.toDefinitionView({})).toBeUndefined()
    expect(groupBreakdownBlock.fromDefinitionView({ mode: 'stages' })).toEqual({ mode: 'stages' })
    expect(groupBreakdownBlock.available(context({ report: null }))).toBe(false)
  })
})
