import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import type { RunArchiveIterationIndex, RunArchiveIterationRef } from '../../../types/iterationReplay'
import { iterationReplayBlock, snapshotIterationReplay } from './iterationReplay'
import type { BlockContext } from './types'

const ref = (reason: RunArchiveIterationRef['reason'], iteration: number, extra: Partial<RunArchiveIterationRef> = {}): RunArchiveIterationRef => ({
  reason,
  identity_quality: 'lifetime',
  group: 'Shoppers',
  vuser_id: 3,
  iteration,
  first_ordinal: iteration * 10,
  last_ordinal: iteration * 10 + 9,
  span_ms: 1234.5,
  transaction_rows: 4,
  request_rows: 12,
  failed_rows: reason === 'failed' ? 2 : 0,
  ...extra,
})

const index: RunArchiveIterationIndex = {
  schema: 'apexload.iteration_index.v1',
  iterations_total: 1500,
  identities: 25,
  identity_quality: { lifetime: 25, legacy: 0, none_rows: 0 },
  span: { samples: 1490, p50_ms: 980, p95_ms: 2100.4, max_ms: 5300, percentile_quality: 'sketch' },
  partial_iterations: 10,
  truncated: false,
  representatives: [ref('slowest', 7, { interrupted: true }), ref('p50', 2), ref('failed', 9)],
}

const context = (report: RunArchiveReport | null): BlockContext => ({
  testId: 'run-1',
  report,
  history: [],
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
})

describe('iteration replay block', () => {
  it('captures the iteration index and the iterations the card offers to replay', async () => {
    const snapshot = await snapshotIterationReplay(context({ iterations: index } as unknown as RunArchiveReport))
    expect(snapshot.scope).toBe('Iteration index · whole run')
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([
      ['Iterations', '1,500'],
      ['VUser lifetimes', '25'],
      ['Span P50', '980 ms (approximate)'],
      ['Span P95', '2,100 ms (approximate)'],
      ['Span max', '5,300 ms'],
      ['Cut short (left out of span)', '10'],
    ])
    const table = snapshot.tables?.[0]
    expect(table?.columns.map(column => column.label)).toEqual(['Pick', 'Iteration', 'Span', 'Transactions', 'Requests', 'Failed rows', 'Started'])
    expect(table?.rows[0]).toEqual(['Slowest (cut short)', 'VUser 3 · iteration 7 · Shoppers', '1,235 ms', '4', '12', '0', '—'])
    expect(table?.rows[2].slice(0, 1).concat(table.rows[2][5])).toEqual(['Failed', '2'])
  })

  it('caps the iterations at 50 and states the cap in scope', async () => {
    const many = { ...index, representatives: Array.from({ length: 70 }, (_, i) => ref('p95', i + 1)) }
    const snapshot = await snapshotIterationReplay(context({ iterations: many } as unknown as RunArchiveReport))
    expect(snapshot.tables?.[0].rows).toHaveLength(50)
    expect(snapshot.scope).toBe('Iteration index · whole run · first 50 of 70 iterations')
  })

  it('is unavailable without an iteration index', () => {
    expect(iterationReplayBlock.toDefinitionView({})).toBeUndefined()
    expect(iterationReplayBlock.available(context({ iterations: index } as unknown as RunArchiveReport))).toBe(true)
    expect(iterationReplayBlock.available(context({ iterations: { ...index, iterations_total: 0 } } as unknown as RunArchiveReport))).toBe(false)
    expect(iterationReplayBlock.available(context({} as RunArchiveReport))).toBe(false)
  })
})
