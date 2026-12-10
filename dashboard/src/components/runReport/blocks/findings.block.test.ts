import { describe, expect, it } from 'vitest'

import type { RankedFinding } from '../findingsModel'
import { findingsBlock, snapshotFindings } from './findings'
import type { BlockContext } from './types'

const findings: RankedFinding[] = [
  { id: 'F-01', severity: 'major', sentence: 'CSI_Inquiry missed its P95 limit: 1,149 ms against 800 ms.', jump: { section: 'performance' as never, label: 'Open SLA scoreboard' } },
  { id: 'A-1', severity: 'minor', sentence: 'The database pool was undersized.', curated: true },
  { id: 'I-connection_reuse_low', severity: 'info', sentence: 'No connection was reused.' },
]

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: null,
  history: [],
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
  findings,
  findingsNotEvaluated: [{ id: 'scalability_knee', reason: 'the run had one load stage' }],
  ...overrides,
})

describe('Findings block', () => {
  it('captures every finding in the card\'s order and words, with the unevaluated checks as a note', async () => {
    const snapshot = await snapshotFindings(context())
    const [table] = snapshot.tables ?? []
    expect(table.columns.map(column => column.label)).toEqual(['#', 'Severity', 'Finding', 'Source'])
    expect(table.rows).toEqual([
      ['1', 'Major', findings[0].sentence, 'Run data'],
      ['2', 'Minor', findings[1].sentence, 'Analyst'],
      ['3', 'Info', findings[2].sentence, 'Run data'],
    ])
    expect(snapshot.scope).toBe('Whole run · 3 findings, ranked')
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([['Major', '1'], ['Minor', '1'], ['Info', '1']])
    expect(snapshot.notes).toEqual(['1 check was not evaluated: Scalability knee: the run had one load stage.'])
  })

  it('says "No findings" for a run with none', async () => {
    const snapshot = await snapshotFindings(context({ findings: [], findingsNotEvaluated: [] }))
    expect(snapshot.tables).toEqual([])
    expect(snapshot.notes).toEqual(['No findings'])
  })

  it('is unavailable until the findings are in, and holds no view', () => {
    expect(findingsBlock.available(context({ findings: null }))).toBe(false)
    expect(findingsBlock.available(context({ findings: undefined }))).toBe(false)
    expect(findingsBlock.available(context())).toBe(true)
    expect(findingsBlock.pickView({ result: 'fail' })).toEqual({})
  })
})
