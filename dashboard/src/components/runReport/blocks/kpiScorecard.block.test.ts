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
})
