import { describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import type { JourneyAccounting, JourneyRiskReport } from '../journeyRiskModel'
import { journeyRiskBlock, snapshotJourneyRisk } from './journeyRisk'
import type { BlockContext } from './types'

const journey = (name: string, examples = 0): JourneyAccounting => ({
  id: name, name, weight: 2, start: { transaction: 'Open' }, success: { transaction: 'Done' },
  completed: 40, failed: 3, aborted: 1, skipped: 0, censored: 2, eligible: 44, steps: 120, step_failures: 4, failure_rate: 0.0909,
  examples: Array.from({ length: examples }, (_, index) => ({ group: 'web', vuser_id: index + 1, iteration: 7, started_at: '', outcome: 'failed', failed_step: index === 0 ? 'Pay' : undefined })),
})

const report = (journeys: JourneyAccounting[], extra: Partial<JourneyRiskReport> = {}): JourneyRiskReport => ({
  schema_version: 'journeys.v1', run_id: 'run-1', policy: { id: 'jp-1', name: 'Checkout risk', revision: 2, sha256: 'x', source: 'pinned' },
  availability: 'available', journeys, weighted_failure_index: 0.0812, step_risk_enabled: true, step_risk_unscored: 'no_weighted_steps',
  rows_outside_iterations: 0, notes: ['Weighted test-journey risk, never revenue.'], ...extra,
})

const context = (get: ReturnType<typeof vi.fn>, overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1', report: {} as RunArchiveReport, history: [], kpis: [], population: 'transaction', populationLabel: 'Transactions', timeZone: 'UTC', scoreboard: { rows: [] },
  api: { getTestArchiveJourneys: get } as unknown as BlockContext['api'], ...overrides,
})

describe('journey risk block', () => {
  it('accounts the pinned policy through the panel\'s call, in the page\'s labels', async () => {
    const get = vi.fn().mockResolvedValue(report([journey('Checkout', 2), journey('Browse')]))
    const snapshot = await snapshotJourneyRisk(context(get))
    expect(get).toHaveBeenCalledWith('run-1', {}, expect.objectContaining({}))
    expect(snapshot.scope).toBe('Journey risk · 2 journeys')
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([
      ['Policy', "Checkout risk revision 2 (the run's pinned policy)"],
      ['Weighted failure index', '8.12%'],
      ['Step risk index', 'Unscored: no weighted journey recorded a step.'],
      ['Journeys', '2'],
    ])
    const [journeys, examples] = snapshot.tables!
    expect(journeys.columns.map(column => column.label)).toEqual(['Journey', 'Weight', 'Completed', 'Failed', 'Aborted', 'Skipped', 'Censored', 'Failure rate', 'Step failures'])
    expect(journeys.rows[0]).toEqual(['Checkout', '2', '40', '3', '1', '0', '2', '9.09%', '4 of 120'])
    expect(examples.rows).toEqual([['Checkout', 'failed', 'web', '1', '7', 'Pay'], ['Checkout', 'failed', 'web', '2', '7', '—']])
    expect(snapshot.notes).toContain('Weighted test-journey risk, never revenue.')
  })

  it('caps the example attempts at 50 and states it', async () => {
    const get = vi.fn().mockResolvedValue(report([journey('Checkout', 64)], { incomplete: true, incomplete_reasons: ['buffer_bound'] }))
    const snapshot = await snapshotJourneyRisk(context(get))
    expect(snapshot.tables?.[1].rows).toHaveLength(50)
    expect(snapshot.scope).toBe('Journey risk · 1 journey · first 50 of 64 example attempts')
    // What was left out comes first: a block keeps only its first few notes.
    expect(snapshot.notes?.[0]).toBe('Example attempts: the first 50 of 64 are shown; the rest are on the page.')
    expect(snapshot.notes?.[1]).toBe('The counts are incomplete (iterations larger than the accounting buffers), so the indexes are withheld.')
  })

  it('says why journeys are not accounted, and fails plainly when the archive is missing', async () => {
    const unavailable = await snapshotJourneyRisk(context(vi.fn().mockResolvedValue(report([], { availability: 'unavailable', reason: 'no_journey_policy' }))))
    expect(unavailable.notes).toEqual(['This run pinned no journey policy. Name one to account its journeys.'])
    const missing = Object.assign(new Error('archive not found'), { status: 404 })
    await expect(snapshotJourneyRisk(context(vi.fn().mockRejectedValue(missing)))).rejects.toThrow(/saved archive is not available yet/)
  })

  it('has no view and is unavailable without the run archive', () => {
    expect(journeyRiskBlock.toDefinitionView({})).toBeUndefined()
    expect(journeyRiskBlock.available(context(vi.fn()))).toBe(true)
    expect(journeyRiskBlock.available(context(vi.fn(), { report: null }))).toBe(false)
  })
})
