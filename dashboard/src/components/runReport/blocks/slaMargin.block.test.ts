import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { csiReport } from '../charts/__fixtures__/csi2611'
import { slaMarginBlock, snapshotSlaMargin } from './slaMargin'
import type { BlockContext } from './types'

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: csiReport,
  history: [],
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
  ...overrides,
})

describe('SLA margin block', () => {
  it('captures the card\'s table view, worst first, in its labels and units', async () => {
    const snapshot = await snapshotSlaMargin(context())
    const [table] = snapshot.tables ?? []
    expect(table.columns.map(column => column.label)).toEqual(['Name', 'Criterion', 'Measured', 'Limit', 'Margin', 'Status'])
    // CSI_Inquiry's P95 is 1,149 ms of 800 ms: 44% over, the worst row.
    expect(table.rows[0]).toEqual(['CSI_Inquiry', 'P95 response time', '1,149 ms', '800 ms', '44% over', 'Fail'])
    expect(table.rows.find(row => row[0] === 'InquireCollectionData_POST' && row[1] === 'P95 response time')?.[5]).toMatch(/near limit \(94%\)/)
    // Every row's error rate against the 1% limit too.
    expect(table.rows.filter(row => row[1] === 'Error rate')).toHaveLength(4)
    expect(snapshot.scope).toBe('Every recorded transaction row · whole run · 8 criteria, worst first')
    expect(snapshot.facts?.find(fact => fact.label === 'Failed')).toMatchObject({ value: '2', tone: 'bad' })
    expect(snapshot.figures).toEqual([])
  })

  it('lists transactions with no criterion as a note', async () => {
    const report = { ...csiReport, manifest: { provenance: { goal_config: {} } }, sla_rows: { ...csiReport.sla_rows, Login: { name: 'Login', volume: 5, p95_ms: 100, sla_ms: 0, has_sla: false, error_pct: 0, result: 'No SLA', result_kind: 'no_sla' } } } as unknown as RunArchiveReport
    const snapshot = await snapshotSlaMargin(context({ report }))
    expect(snapshot.notes).toContain('No SLA: Login')
  })

  it('is unavailable without a report or without any criterion, and holds no view', () => {
    expect(slaMarginBlock.available(context({ report: null }))).toBe(false)
    expect(slaMarginBlock.available(context({ report: { manifest: {}, sla_rows: {} } as unknown as RunArchiveReport }))).toBe(false)
    expect(slaMarginBlock.available(context())).toBe(true)
    expect(slaMarginBlock.toDefinitionView(slaMarginBlock.pickView({ sort: { key: 'p95', dir: 'asc' }, tx: ['CSI_Inquiry'] }))).toBeUndefined()
  })
})
