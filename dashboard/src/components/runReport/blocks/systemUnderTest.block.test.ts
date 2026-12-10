import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { snapshotSystemUnderTest, systemUnderTestBlock } from './systemUnderTest'
import type { BlockContext } from './types'

const context = (report: RunArchiveReport | null, overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report,
  history: [],
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
  ...overrides,
})

const observed = {
  evidence_tiers: [
    { tier: 'external_metrics', label: 'External metrics', count: 1200 },
    { tier: 'transactions', label: 'Transactions', count: 99 },
  ],
  manifest: { monitor_coverage: [{ source_name: 'Prometheus prod', pack: 'kubernetes', state: 'complete' }] },
  dashboard_panels: { dashboards: [{ title: 'App overview', panels: [{ title: 'CPU' }, { title: 'Heap' }] }, { title: 'Empty', panels: [] }] },
} as unknown as RunArchiveReport

describe('system under test block', () => {
  it('captures an observed run: the evidence tiers, monitor sources and frozen dashboards', async () => {
    const snapshot = await snapshotSystemUnderTest(context(observed, { importedDashboardsPresent: true }))
    expect(snapshot.scope).toBe('System under test · whole run')
    expect(snapshot.facts?.[0]).toMatchObject({ label: 'System under test', value: 'Observed', tone: 'good' })
    expect(snapshot.facts?.map(fact => fact.label)).toContain('Imported dashboards')
    const [tiers, sources, dashboards] = snapshot.tables ?? []
    // Only the tiers that observe the system under test.
    expect(tiers.rows).toEqual([['External metrics', '1,200']])
    expect(sources.columns.map(column => column.label)).toEqual(['Source', 'Pack', 'State', 'Reason'])
    expect(sources.rows).toEqual([['Prometheus prod', 'kubernetes', 'complete', '—']])
    expect(dashboards.rows).toEqual([['App overview', 'CPU, Heap']])
    expect(snapshot.notes).toEqual(['Server-side monitoring captured over the run window.'])
  })

  it('states the page\'s caveat when nothing was observed', async () => {
    const unattached = await snapshotSystemUnderTest(context({} as RunArchiveReport, { importedDashboardsPresent: false }))
    expect(unattached.facts?.[0]).toMatchObject({ value: 'No monitoring attached', tone: 'warn' })
    expect(unattached.notes).toEqual(['No server-side monitoring was attached. Server resources were not observed in this run.'])
    expect(unattached.tables).toEqual([])

    const noData = { manifest: { monitor_coverage: [{ source_id: 'src-1', state: 'failed', reason: 'auth' }] } } as unknown as RunArchiveReport
    const configured = await snapshotSystemUnderTest(context(noData, { importedDashboardsPresent: false }))
    expect(configured.notes?.[0]).toBe('Server-side monitoring was configured but returned no data. Server resources were not observed in this run.')
    expect(configured.tables?.[0].rows).toEqual([['src-1', '—', 'failed', 'auth']])
  })

  it('says when the imported dashboards were not checked', async () => {
    const snapshot = await snapshotSystemUnderTest(context({} as RunArchiveReport, { importedDashboardsPresent: null }))
    expect(snapshot.notes?.[1]).toMatch(/Imported dashboards were not checked/)
  })

  it('has no view and needs the report', () => {
    expect(systemUnderTestBlock.toDefinitionView({})).toBeUndefined()
    expect(systemUnderTestBlock.available(context(null))).toBe(false)
    expect(systemUnderTestBlock.available(context({} as RunArchiveReport))).toBe(true)
  })
})
