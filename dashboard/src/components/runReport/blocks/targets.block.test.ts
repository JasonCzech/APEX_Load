import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { snapshotTargets, targetsBlock } from './targets'
import type { BlockContext } from './types'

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

const report = {
  targets: [
    { host: 'api.example.test', port: 443, protocol: 'HTTPS', requests: 12000, share_pct: 80 },
    { host: 'auth.example.test', protocol: '', requests: 2000, share_pct: 13.333 },
    { host: '(other)', requests: 1000, share_pct: 6.667 },
  ],
} as unknown as RunArchiveReport

describe('targets block', () => {
  it('captures the card\'s table: target, protocol, requests and share', async () => {
    const snapshot = await snapshotTargets(context(report))
    expect(snapshot.scope).toBe('Recorded request targets · whole run')
    expect(snapshot.tables?.[0].columns.map(column => column.label)).toEqual(['Target', 'Protocol', 'Requests', 'Share'])
    expect(snapshot.tables?.[0].rows).toEqual([
      ['api.example.test:443', 'HTTPS', '12,000', '80.0%'],
      ['auth.example.test', 'Not recorded', '2,000', '13.3%'],
      ['All other targets', 'Not recorded', '1,000', '6.7%'],
    ])
    expect(snapshot.facts?.[0]).toMatchObject({ label: 'Targets', value: '2 and others' })
  })

  it('is unavailable for an archive without targets', () => {
    expect(targetsBlock.toDefinitionView({})).toBeUndefined()
    expect(targetsBlock.available(context(report))).toBe(true)
    expect(targetsBlock.available(context({} as RunArchiveReport))).toBe(false)
    expect(targetsBlock.available(context(null))).toBe(false)
  })
})
