import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { snapshotGroupBreakdown } from './groupBreakdown'
import { historyScope, isoWindowPhrase, reportScope, scopeOrigin, timelineFilterProps, unfilteredNote } from './filterScope'
import { snapshotIterationReplay } from './iterationReplay'
import { snapshotKpiScorecard } from './kpiScorecard'
import { finishSnapshot } from './stageCapture'
import { context, RUN_START } from './timeErrorsTestFixtures'
import type { BlockContext, BlockFilters } from './types'

const filters = (overrides: Partial<BlockFilters> = {}): BlockFilters => ({
  selected: ['tx_a', 'tx_b'],
  all: ['tx_a', 'tx_b', 'tx_c'],
  groups: ['Buyers'],
  allGroups: ['Buyers', 'Browsers'],
  groupsOf: names => names.includes('tx_c') ? ['Browsers'] : [],
  displayName: name => name === 'tx_a' ? 'Login' : name,
  vusersMin: 10,
  vusersMax: 50,
  ...overrides,
})

const slice = {
  from: new Date(RUN_START + 60_000).toISOString(),
  to: new Date(RUN_START + 300_000).toISOString(),
  vusers_min: 10,
  vusers_max: 50,
  vuser_groups: ['Buyers'],
}

describe('filter scope', () => {
  it('states the slice the report really is, and the selected items', () => {
    const ctx = context({ interval_scope: slice } as Partial<RunArchiveReport>, { filters: filters(), intervalScope: { from: slice.from, to: slice.to, vusersMin: 10, vusersMax: 50, vuserGroups: ['Buyers'] } })
    expect(reportScope(ctx).parts).toEqual(['Window 0:01:00–0:05:00 from run start', 'VUsers 10–50', 'VUser groups: Buyers', 'Selected transactions: Login, tx_b'])
    expect(reportScope(ctx, { slice: true }).parts).toEqual(['Window 0:01:00–0:05:00 from run start', 'VUsers 10–50', 'VUser groups: Buyers'])
    expect(reportScope(ctx).notes).toEqual([])
  })

  it('says so when the page asked for a slice the report is not yet', () => {
    const ctx = context({}, { filters: filters({ selected: [] }), intervalScope: { vusersMin: 10 } })
    const scoped = reportScope(ctx)
    expect(scoped.parts).toEqual([])
    expect(scoped.notes[0]).toMatch(/not applied.*cover the whole run/)
  })

  it('names the history\'s VUsers range, and the selection when asked', () => {
    const ctx = context({}, { filters: filters() })
    expect(historyScope(ctx)).toEqual(['VUsers 10–50', 'Selected transactions: Login, tx_b'])
    expect(historyScope(ctx, { items: false, groups: true })).toEqual(['VUsers 10–50', 'VUser groups: Buyers'])
    expect(historyScope(context({}, {}))).toEqual([])
  })

  it('gives the timeline the page\'s filter props: the selection, or every item', () => {
    const rail = filters()
    expect(timelineFilterProps(rail, ['tx_a', 'tx_b'])).toEqual({ filterTransactions: ['tx_a', 'tx_b'], filterGroups: ['Buyers'], filterIsSubset: true })
    // A selection other than the rail's: its own groups.
    expect(timelineFilterProps(rail, ['tx_c'])).toEqual({ filterTransactions: ['tx_c'], filterGroups: ['Browsers'], filterIsSubset: true })
    expect(timelineFilterProps(rail, [])).toEqual({ filterTransactions: ['tx_a', 'tx_b', 'tx_c'], filterGroups: ['Buyers', 'Browsers'], filterIsSubset: false })
    expect(timelineFilterProps(undefined, ['tx_a'])).toBeUndefined()
  })

  it('never writes "whole run" for a block whose report is filtered', async () => {
    const ctx = context({ interval_scope: slice, group_breakdown: {} } as Partial<RunArchiveReport>, { filters: filters(), populationLabel: 'Transactions' })
    const kpis = await snapshotKpiScorecard(ctx)
    expect(kpis.scope).toBe('Transactions · Window 0:01:00–0:05:00 from run start · VUsers 10–50 · VUser groups: Buyers · Selected transactions: Login, tx_b')
    const groups = await snapshotGroupBreakdown(ctx, {})
    expect(groups.scope).not.toMatch(/whole/i)
    expect(groups.scope).toContain('Selected transactions: Login, tx_b')
  })

  it('says a card the filters do not narrow covers the whole run', async () => {
    expect(unfilteredNote(context({}, {}), 'x')).toBeUndefined()
    const ctx = context({ iterations: { iterations_total: 3, representatives: [] } } as unknown as Partial<RunArchiveReport>, { filters: filters({ selected: [], groups: [], vusersMin: 5, vusersMax: undefined }) })
    const snapshot = await snapshotIterationReplay(ctx)
    expect(snapshot.scope).toMatch(/^Iteration index · whole run/)
    expect(snapshot.notes?.[0]).toBe('The Filters rail does not narrow the iteration index: it covers the whole run.')
  })

  it('keeps what was left out first when a block has more notes than it may hold', () => {
    const notes = Array.from({ length: 9 }, (_, index) => `Note ${index + 1}.`)
    const snapshot = finishSnapshot({ scope: 'x', notes: [...notes, 'The first 50 rows are shown; 10 more are on the page.'] })
    expect(snapshot.notes?.[0]).toBe('The first 50 rows are shown; 10 more are on the page.')
    expect(snapshot.notes).toHaveLength(8)
  })

  it('counts windows from the page\'s scope origin when the run start is unknown, not the filtered history\'s first sample', () => {
    // A legacy run: no start; the filtered history begins 30 s after the unfiltered archive's first sample.
    const history = [{ time: '', timestampMs: RUN_START + 30_000 }] as BlockContext['history']
    const ctx = context(null, { startedAt: undefined, runStartMs: undefined, scopeOriginMs: RUN_START, history })
    expect(scopeOrigin(ctx)).toBe(RUN_START)
    expect(isoWindowPhrase(ctx, new Date(RUN_START + 60_000).toISOString(), new Date(RUN_START + 120_000).toISOString())).toBe('Window 0:01:00–0:02:00 from run start')
    // Without the page's origin, the first sample is all there is.
    expect(scopeOrigin({ ...ctx, scopeOriginMs: undefined })).toBe(RUN_START + 30_000)
  })
})
