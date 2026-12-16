import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import type { ReportKpi } from '../runReportModel'
import { kpiScorecardBlock, snapshotKpiScorecard } from './kpiScorecard'
import type { BlockContext } from './types'

const kpis: ReportKpi[] = [
  { id: 'avgLatency', label: 'Avg response time', value: '240 ms', tone: 'neutral', sparkline: [] },
  { id: 'p95', label: 'P95 response time', value: '987 ms', tone: 'danger', sparkline: [], percentileQuality: 'approximate', delta: '+12%', deltaTone: 'danger' },
  { id: 'errorRate', label: 'Error rate', value: '0.40%', tone: 'warn', sparkline: [] },
  { id: 'peakTps', label: 'Peak throughput', value: '41.2/s', tone: 'good', sparkline: [] },
]

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: {} as RunArchiveReport,
  history: [],
  kpis,
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
  ...overrides,
})

describe('KPI scorecard block', () => {
  it('captures one fact per KPI whose tone follows the KPI state', async () => {
    const snapshot = await snapshotKpiScorecard(context())
    expect(snapshot.facts?.map(fact => fact.label)).toEqual(kpis.map(kpi => kpi.label))
    expect(snapshot.facts?.map(fact => fact.tone)).toEqual(['neutral', 'bad', 'warn', 'good'])
    expect(snapshot.scope).toBe('Transactions · whole run')
  })

  it('keeps the approximate marker and the baseline delta', async () => {
    const snapshot = await snapshotKpiScorecard(context())
    expect(snapshot.facts?.[1].value).toBe('≈ 987 ms (+12% vs baseline)')
    expect(snapshot.facts?.[0].value).toBe('240 ms')
    expect(snapshot.notes?.[0]).toMatch(/approximate percentile/)
  })

  it('has no view and is unavailable without KPIs', () => {
    expect(kpiScorecardBlock.toDefinitionView({})).toBeUndefined()
    expect(kpiScorecardBlock.available(context({ kpis: [] }))).toBe(false)
    expect(kpiScorecardBlock.available(context())).toBe(true)
  })

  it('captures a group or transaction breakdown table when mode is set', async () => {
    const report = {
      group_breakdown: {
        transaction: {
          Checkout: {
            totals: { transactions: 80, errors: 2, error_pct: 2.5, avg_response_ms: 210, p95_ms: 480, p99_ms: 610, peak_tps: 14.5 },
            items: {},
          },
        },
      },
      load_level_summaries: [{ group: 'Checkout', target_vusers: 25 }],
      by_transaction: {
        PlaceOrder: { transactions: 80, errors: 2, error_pct: 2.5, avg_response_ms: 210, p95_ms: 480, p99_ms: 610, peak_tps: 14.5 },
      },
    } as unknown as RunArchiveReport
    const ctx = context({ report })

    const groupSnap = await snapshotKpiScorecard(ctx, { mode: 'group' })
    expect(groupSnap.scope).toBe('Transactions · whole run · by group')
    expect(groupSnap.tables?.[0]).toMatchObject({
      caption: 'KPI scorecard breakdown by group',
      columns: expect.arrayContaining([{ label: 'Group' }, { label: 'Peak VUsers', numeric: true }]),
    })
    const firstGroupRow = groupSnap.tables?.[0].rows[0]
    expect(firstGroupRow?.[0]).toBe('Checkout')
    expect(firstGroupRow?.[firstGroupRow.length - 1]).toBe('25')

    const txSnap = await snapshotKpiScorecard(ctx, { mode: 'transaction' })
    expect(txSnap.scope).toBe('Transactions · whole run · by transaction')
    expect(txSnap.tables?.[0].caption).toBe('KPI scorecard breakdown by transaction')
    expect(txSnap.tables?.[0].rows[0][0]).toBe('PlaceOrder')

    const ungroupedSnap = await snapshotKpiScorecard(context({ report: {} as RunArchiveReport }), { mode: 'group' })
    expect(ungroupedSnap.tables).toBeUndefined()
    expect(ungroupedSnap.notes).toContain('No per-group breakdown was recorded for this population.')

    expect(kpiScorecardBlock.toDefinitionView({ mode: 'group' })).toEqual({ mode: 'group' })
    expect(kpiScorecardBlock.fromDefinitionView({ mode: 'transaction' })).toEqual({ mode: 'transaction' })
  })

  it('states the kept row count (200) rather than the dropped count when over REPORT_LIMITS.tableRows', async () => {
    const byTx: Record<string, { transactions: number; errors: number; error_pct: number; avg_response_ms: number; p95_ms: number; p99_ms: number; peak_tps: number }> = {}
    for (let i = 0; i < 205; i += 1) {
      byTx[`Tx-${String(i).padStart(3, '0')}`] = {
        transactions: 10,
        errors: 0,
        error_pct: 0,
        avg_response_ms: 50,
        p95_ms: 80,
        p99_ms: 100,
        peak_tps: 5,
      }
    }
    const snap = await snapshotKpiScorecard(context({ report: { by_transaction: byTx } as unknown as RunArchiveReport }), { mode: 'transaction' })
    expect(snap.tables?.[0].rows).toHaveLength(200)
    expect(snap.notes).toContain('Showing the first 200 of 205 transaction rows.')
  })
})
