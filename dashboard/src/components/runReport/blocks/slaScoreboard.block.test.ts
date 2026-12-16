import { describe, expect, it } from 'vitest'

import type { RunArchiveReport, RunArchiveSLARow } from '../../../types'
import { REPORT_SLA_STATUS_VOCABULARY } from '../../../types/generated/reportBlockCatalog'
import { buildScoreboardItems, orderScoreboardItems } from '../slaScoreboardModel'
import { catalogStatusText, slaScoreboardBlock, snapshotSlaScoreboard } from './slaScoreboard'
import type { BlockContext } from './types'
import type { ScoreboardGroup } from '../charts/scoreboardGroupsModel'

const rows: RunArchiveSLARow[] = [
  { name: 'Checkout', volume: 100, p95_ms: 750, sla_ms: 700, has_sla: true, error_pct: 0.1, result: 'Fail', result_kind: 'fail', percentile_quality: 'approximate' },
  { name: 'Search', volume: 200, p95_ms: 600, sla_ms: 700, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
  { name: 'Login', volume: 50, p95_ms: 680, sla_ms: 700, has_sla: true, error_pct: 0, result: 'Pass - 97% of SLA', result_kind: 'warn' },
  { name: 'Logout', volume: 20, p95_ms: 900, sla_ms: 700, has_sla: true, error_pct: 3, result: 'Fail — error rate', result_kind: 'fail' },
]

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: {} as RunArchiveReport,
  history: [],
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows },
  ...overrides,
})

describe('SLA scoreboard block', () => {
  it('lists the rows in the order the scoreboard shows them', async () => {
    const view = { sort: { key: 'p95' as const, dir: 'asc' as const } }
    const snapshot = await snapshotSlaScoreboard(context(), view)
    const onScreen = orderScoreboardItems(buildScoreboardItems({ rows, population: 'transaction' }), { sort: view.sort, result: 'all', population: 'transaction' }).map(row => row.name)
    expect(snapshot.tables?.[0].rows.map(row => row[0])).toEqual(onScreen)
    expect(onScreen).toEqual(['Search', 'Login', 'Checkout', 'Logout'])
    expect(snapshot.scope).toContain('sorted by P95, ascending')
    expect(snapshot.scope).toContain('4 of 4 transactions')
  })

  it('applies the result filter and says so in the scope', async () => {
    const snapshot = await snapshotSlaScoreboard(context(), { result: 'fail' })
    expect(snapshot.tables?.[0].rows.map(row => row[0])).toEqual(['Checkout', 'Logout'])
    expect(snapshot.scope).toMatch(/^Fail only, 2 of 4 transactions/)
  })

  it('takes its status words from the generated catalog and keeps the ≈ marker', async () => {
    const snapshot = await snapshotSlaScoreboard(context(), {})
    const byName = new Map(snapshot.tables?.[0].rows.map(row => [row[0], row]))
    const result = (name: string) => {
      const row = byName.get(name)
      return row?.[row.length - 1]
    }
    expect(result('Search')).toBe(REPORT_SLA_STATUS_VOCABULARY.find(status => status.kind === 'pass')?.label)
    expect(result('Logout')).toBe(catalogStatusText('fail', { errorRate: true }))
    expect(result('Login')).toBe('Pass — near limit (97%)')
    expect(byName.get('Checkout')?.[3]).toBe('≈ 750')
    expect(snapshot.notes).toContain('≈ marks an approximate percentile.')
    // The block heading names the scoreboard: no second caption, and every figure column numeric.
    expect(snapshot.tables?.[0].caption).toBeUndefined()
    expect(snapshot.tables?.[0].columns.filter(column => column.numeric).map(column => column.label)).toEqual(['Count', 'Avg response time (ms)', 'P95 (ms)', 'P99 (ms)', 'SLA (ms)', 'Error rate (%)'])
  })

  it('lists rows under their groups in the page\'s order, ungrouped rows last', async () => {
    const groups: ScoreboardGroup[] = [{ name: 'Buyers', label: 'Buyers', members: ['Checkout', 'Search'], stats: { Checkout: { transactions: 40, p95_ms: 300, error_pct: 0 } as never, Search: { transactions: 90, p95_ms: 900, error_pct: 0 } as never } }]
    const snapshot = await snapshotSlaScoreboard(context({ scoreboard: { rows, groups } }), { sort: { key: 'p95', dir: 'desc' } })
    const names = snapshot.tables?.[0].rows.map(row => row[0])
    // Within the group, ordered by the group's own P95 (Search 900 before Checkout 300).
    expect(names).toEqual(['Group: Buyers · 2 transactions', 'Search', 'Checkout', 'Group: Ungrouped transactions · 2 transactions', 'Logout', 'Login'])
    expect(snapshot.tables?.[0].rows[1][1]).toBe('90')
  })

  it('names automatic request rows as the page does, under Other requests', async () => {
    const auto = 'InquireDispatchWorkOrderList_POST_https_csi_perf_t3.example.com/Services_co'
    const collapse = { basis: 'anatomy', rows: [{ name: 'Checkout' }], other: [{ name: auto }], hiddenAutomatic: [] } as never
    const snapshot = await snapshotSlaScoreboard(context({ scoreboard: { rows: [rows[0], { ...rows[1], name: auto }], collapse, actionsStats: { [auto]: { transactions: 5, origin: 'auto_request' } as never } } }), {})
    const names = snapshot.tables?.[0].rows.map(row => row[0]) ?? []
    expect(names[0]).toBe('Checkout')
    expect(names[1]).toMatch(/^Group: Other requests/)
    expect(names[2]).not.toBe(auto)
    expect(names[2]).not.toContain('InquireDispatchWorkOrderList_POST_https')
  })

  it('tells apart automatic rows whose short names are the same', async () => {
    const first = 'InquireDispatchWorkOrderList_POST_https_csi_perf_t3_38443_Services_co'
    const second = 'InquireCollectionData_POST_https_csi_perf_t3_38443_Services_co'
    const autoStats = { transactions: 5, origin: 'auto_request' } as never
    const snapshot = await snapshotSlaScoreboard(context({ scoreboard: { rows: [{ ...rows[1], name: first }, { ...rows[2], name: second }], actionsStats: { [first]: autoStats, [second]: autoStats } } }), { sort: { key: 'name', dir: 'asc' } })
    const names = snapshot.tables?.[0].rows.map(row => row[0])
    expect(names).toEqual(['POST …/Services_co · InquireCollectionData', 'POST …/Services_co · InquireDispatchWorkOrderList'])
  })

  it('says when the filter leaves nothing', async () => {
    const snapshot = await snapshotSlaScoreboard(context(), { result: 'not_observed' })
    expect(snapshot.tables).toEqual([])
    expect(snapshot.facts?.[0].value).toMatch(/No transactions match/)
  })

  it('maps its view to the definition\'s sort and filter', () => {
    expect(slaScoreboardBlock.toDefinitionView({ sort: { key: 'p95', dir: 'asc' }, result: 'fail' })).toEqual({ sort: { key: 'p95', dir: 'asc' }, filter: 'fail' })
    expect(slaScoreboardBlock.fromDefinitionView({ sort: { key: 'bogus', dir: 'asc' }, filter: 'warn' })).toEqual({ result: 'warn' })
    expect(slaScoreboardBlock.toDefinitionView({})).toBeUndefined()
  })

  it('matches actionsStats and auto-request origin case-insensitively in buildScoreboardItems', () => {
    const rawAuto = 'Checkout_GET_https_example.com_Services_auto'
    const items = buildScoreboardItems({
      population: 'transaction',
      rows: [
        rows[0],
        { ...rows[1], name: rawAuto },
      ],
      actionsStats: {
        checkout: { transactions: 100, errors: 7, error_pct: 7, avg_response_ms: 412, min_response_ms: 50, max_response_ms: 900, origin: 'script' } as never,
        'checkout_get_https_example.com_services_auto': { transactions: 25, errors: 0, error_pct: 0, avg_response_ms: 19, min_response_ms: 5, max_response_ms: 40, origin: 'automatic_request' } as never,
      },
      responseTimeSlaResults: [
        { group: 'Buyers', transaction: 'Checkout', threshold_ms: 950, required_met_pct: 95, met_pct: 80, status: 'fail', threshold_source: 'script' } as never,
      ],
    })
    const checkout = items.find(item => item.name === 'Checkout')
    const autoItem = items.find(item => item.name === rawAuto)
    expect(checkout?.avg_ms).toBe(412)
    expect(checkout?.errors).toBe(7)
    expect(checkout?.response_time_sla_ms).toBe(950)
    expect(autoItem?.avg_ms).toBe(19)
    expect(autoItem?.display_name).toBeTruthy()
    expect(autoItem?.display_name).not.toBe(rawAuto)

    // Collapsed mode hides and nests a 1-to-1 wrapped request even when sla_rows and collapsing casing differ.
    const collapsedItems = buildScoreboardItems({
      population: 'transaction',
      rows: [
        { ...rows[0], name: 'Checkout' },
        { ...rows[1], name: rawAuto },
      ],
      collapse: {
        basis: 'anatomy',
        rows: [{ name: 'checkout', origin: 'script', stats: {} as never, nested: { name: rawAuto.toLowerCase(), stats: {} as never } }],
        hiddenAutomatic: [rawAuto.toLowerCase()],
        other: [],
      },
    })
    expect(collapsedItems.map(item => item.name)).toEqual(['Checkout'])
    expect(collapsedItems[0].nested?.name).toBe(rawAuto.toLowerCase())
    expect(collapsedItems[0].nestedRow?.name).toBe(rawAuto)
  })
})
