import { describe, expect, it } from 'vitest'

import type { RunArchiveReport, TestRunManifest, TestSummary } from '../../../types'
import { setupBlock, snapshotSetup } from './setup'
import type { BlockContext } from './types'

const test = {
  id: 'run-1',
  name: 'Checkout',
  status: 'completed',
  scenario_id: 'scn-7',
  started_at: '2026-05-12T20:00:00Z',
  ended_at: '2026-05-12T20:05:00Z',
  duration: '5m',
  total_vusers: 25,
  groups: [
    { name: 'Shoppers', script_id: 's1', script_name: 'Checkout', vusers: 20, ramp_up: '1m', protocol: 'http' },
    { name: '', script_id: 's2', vusers: 5 },
  ],
} as unknown as TestSummary

const manifest = {
  scripts: [{ group_name: 'Shoppers', protocol: 'web', script_version: 4 }],
  continue_on_error: {
    scenario_value: true,
    scenario_explicit: false,
    conflicts: [{ group_name: 'Shoppers', script_name: 'Checkout', effective: false, source: 'script' }],
  },
  warnings: ['Group Shoppers has no ramp-down.'],
} as unknown as TestRunManifest

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: { overview: { peak_active_vusers: 24 }, manifest: {} } as unknown as RunArchiveReport,
  history: [],
  test,
  manifest,
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
  ...overrides,
})

describe('setup block', () => {
  it('captures the run facts and the groups table in the panel\'s words', async () => {
    const snapshot = await snapshotSetup(context())
    expect(snapshot.scope).toBe('Run configuration')
    const facts = Object.fromEntries((snapshot.facts ?? []).map(fact => [fact.label, fact.value]))
    expect(facts['Configured VUsers']).toBe('25')
    expect(facts['Observed peak VUsers']).toBe('24')
    expect(facts['Archived evidence elapsed']).toBe('Not recorded')
    expect(facts['Configuration provenance']).toBe('Mutable / unverified')
    expect(facts.Scenario).toBe('scn-7')
    expect(facts['Continue on error']).toBe('Enabled (scenario default)')
    const [groups, conflicts] = snapshot.tables ?? []
    expect(groups.columns.map(column => column.label)).toEqual(['Group', 'Script', 'Configured VUsers', 'Protocol', 'Ramp up', 'Initialization', 'Script revision'])
    // The manifest's script protocol wins over the group's, as the runtime section shows it.
    expect(groups.rows[0]).toEqual(['Shoppers', 'Checkout', '20', 'web', '1m', 'Not recorded', 'Version 4'])
    expect(groups.rows[1]).toEqual(['Unnamed group', 's2', '5', 'Not recorded', 'Not recorded', 'Not recorded', 'Not recorded'])
    expect(conflicts.rows).toEqual([['Shoppers', 'Checkout', 'Disabled', 'Script runtime settings']])
    expect(snapshot.notes).toEqual([
      'Configuration from the retained test record. It may reflect later changes; the original plan is unverified.',
      'Data quality: Group Shoppers has no ramp-down.',
    ])
  })

  it('leaves out the archived elapsed time without a report, and needs the run', async () => {
    const snapshot = await snapshotSetup(context({ report: null }))
    expect(snapshot.facts?.some(fact => fact.label === 'Archived evidence elapsed')).toBe(false)
    expect(setupBlock.toDefinitionView({})).toBeUndefined()
    expect(setupBlock.available(context())).toBe(true)
    expect(setupBlock.available(context({ test: undefined }))).toBe(false)
  })
})
