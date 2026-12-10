import { describe, expect, it, vi } from 'vitest'

import type { ApiServices } from '../../../hooks/ApiProvider'
import { exemplarsBlock, snapshotExemplars } from './exemplars'
import { DRILLDOWN_ROW_CAP } from './stageCapture'
import { context } from './timeErrorsTestFixtures'

const item = (index: number, extra: Record<string, unknown> = {}) => ({
  trace_id: `trace-${index}`,
  name: 'Checkout',
  group: 'Buyers',
  timestamp: '2026-05-12T20:01:00Z',
  duration_ms: 1000 - index,
  success: true,
  status_code: 200,
  reason: 'slowest_success',
  ...extra,
})

const api = (exemplars: unknown[], total = exemplars.length) => {
  const get = vi.fn(async () => ({ exemplars, total }))
  return { get, api: { getTestArchiveExemplars: get } as unknown as Partial<ApiServices> }
}

describe('trace exemplars block', () => {
  it('asks for the card\'s filter, capped at 50, and states the cap in the scope', async () => {
    const { get, api: services } = api(Array.from({ length: DRILLDOWN_ROW_CAP }, (_, index) => item(index)), 1234)
    const snapshot = await snapshotExemplars(context({}, { api: services }), { name: 'Checkout', reason: 'slowest_success' })
    expect(get).toHaveBeenCalledWith('run-1', expect.objectContaining({ name: 'Checkout', reason: 'slowest_success', limit: DRILLDOWN_ROW_CAP, offset: 0, population: 'transaction' }), expect.anything())
    expect(snapshot.scope).toContain('Transaction: Checkout')
    expect(snapshot.scope).toContain('first 50 of 1,234 exemplars')
    const table = snapshot.tables![0]
    expect(table.rows).toHaveLength(DRILLDOWN_ROW_CAP)
    expect(table.columns.map(column => column.label)).toEqual(['Timestamp', 'Name', 'Group', 'Duration (ms)', 'Status', 'Why picked', 'Trace ID'])
    expect(table.rows[0][1]).toBe('Checkout')
    expect(table.rows[0][6]).toBe('trace-0')
  })

  it('says when nothing matched, and when the run kept no exemplars', async () => {
    const empty = await snapshotExemplars(context({}, { api: api([]).api }), {})
    expect(empty.facts?.[0].value).toBe('No trace exemplars matched this filter.')
    const missing = vi.fn(async () => { throw Object.assign(new Error('not found'), { status: 404 }) })
    const none = await snapshotExemplars(context({}, { api: { getTestArchiveExemplars: missing } as unknown as Partial<ApiServices> }), {})
    expect(none.facts?.[0].value).toBe('Trace exemplars were not captured for this run.')
  })

  it('narrows the list as the Events card does: the rail\'s selection, VUsers range, groups and window, and says when the card showed archived events', async () => {
    const { get, api: services } = api([item(0)])
    const filters = {
      selected: ['Checkout', 'Login'],
      all: ['Checkout', 'Login'],
      groups: ['Buyers'],
      allGroups: ['Buyers'],
      groupsOf: () => [],
      displayName: (name: string) => name,
      vusersMin: 5,
      eventWindow: { from: '2026-05-12T20:01:00.000Z', to: '2026-05-12T20:02:00.000Z' },
    }
    // An Events filter name outside the rail's selection is dropped, as the card drops it.
    const view = exemplarsBlock.pickView({ name: 'Search', reason: '', sort: 'time', source: 'archived' })
    const snapshot = await snapshotExemplars(context({}, { api: services, filters }), view)
    expect(get).toHaveBeenCalledWith('run-1', {
      name: undefined,
      names: ['Checkout', 'Login'],
      population: 'transaction',
      reason: undefined,
      sort: 'time',
      from: '2026-05-12T20:01:00.000Z',
      to: '2026-05-12T20:02:00.000Z',
      vusers_min: 5,
      vusers_max: undefined,
      vuser_group: ['Buyers'],
      limit: DRILLDOWN_ROW_CAP,
      offset: 0,
    }, expect.anything())
    expect(snapshot.scope).toBe('Window 0:01:00–0:02:00 from run start · Selected transactions: Checkout, Login · VUsers ≥ 5 · VUser groups: Buyers · 1 exemplar')
    expect(snapshot.notes?.[0]).toMatch(/^The Events card was showing all archived events/)
    expect(snapshot.notes?.[1]).toMatch(/^The Events filter named Search/)
    expect(snapshot.tables?.[0].caption).toBe('Trace exemplars, in time order')
  })

  it('holds the name as transactions and the reason as filter', () => {
    const view = exemplarsBlock.pickView({ name: 'Checkout', reason: 'error', sort: 'duration_desc' })
    expect(exemplarsBlock.toDefinitionView(view)).toEqual({ filter: 'error', transactions: ['Checkout'] })
    expect(exemplarsBlock.available(context(null))).toBe(false)
  })
})
