import { describe, expect, it } from 'vitest'
import type { EffectiveInputsResponse } from '../../types/inputs'
import type { SharedDataPoolListEntry } from '../../types/dataPools'
import type { StoredScript } from '../../types/storedContent'
import { buildScenarioDataView, datasetKindsSummary, filterDatasetRows } from './scenarioDataModel'

const pool = (id: string, name: string, extra: Partial<SharedDataPoolListEntry> = {}): SharedDataPoolListEntry => ({
  id, name, created_at: '', updated_at: '', row_count: 12, ...extra,
})

const script = (id: string, name: string, sources: Array<Record<string, unknown>> = []): StoredScript => ({
  id, name, protocol: 'http', version: '1', created_at: '',
  script: { name, protocol: 'http', data_sources: sources } as unknown as StoredScript['script'],
}) as StoredScript

function response(): EffectiveInputsResponse {
  return {
    editable: true,
    groups: [
      {
        name: 'Checkout A', group_index: 0, script_id: 's1', script_name: 'Checkout',
        data: [
          { alias: 'orders', source: 'script', columns: ['order_id', 'sku'], available_columns: ['order_id', 'sku', 'qty'], strategy: 'sequential' },
          { alias: 'customers', source: 'data_pool', pool_id: 'p1', columns: ['email'], available_columns: ['email', 'name'] },
          { alias: 'queue', source: 'live_table', pool_id: 'p2', live_table: { scope: 'run', profile: 'native_queue', seed_policy: 'current_at_start' } },
          { alias: 'sessions', source: 'missing', columns: ['token'] },
        ],
        parameters: [
          { name: 'email', effective: { name: 'email', type: 'file', data_source: 'customers', column: 'email', selection: 'sequential' } },
          { name: 'env', effective: { name: 'env', type: 'list', values: ['a', 'b'] } },
        ],
      },
      {
        name: 'Checkout B', group_index: 1, script_id: 's1', script_name: 'Checkout',
        data: [
          { alias: 'orders', source: 'script', columns: ['order_id'] },
          { alias: 'buyers', source: 'data_pool', pool_id: 'p1', columns: ['name'] },
        ],
        parameters: [],
      },
      {
        name: 'Ops', group_index: 2, script_id: 's2', script_name: 'Ops',
        data: [
          { alias: 'shared', source: 'project_table', project_table_id: 't1' },
          { alias: 'gone', source: 'data_pool', pool_id: 'p-missing' },
        ],
        parameters: [],
      },
    ],
    issues: [
      { severity: 'warning', code: 'binding_empty_column', group: 'Checkout A', alias: 'customers', message: 'Column email has no values.' },
      { severity: 'error', code: 'parameter_bad', group: 'Checkout A', parameter: 'email', message: 'Email cannot be read.' },
      { severity: 'warning', code: 'loose', message: 'Something general.' },
      { severity: 'warning', code: 'loose', message: 'Something general.' },
    ],
  }
}

const scripts = new Map<string, StoredScript>([
  ['s1', script('s1', 'Checkout', [{ name: 'orders', type: 'csv', first_row_header: true, inline_data: 'order_id,sku\n1,a\n2,b\n3,c' }])],
  ['s2', script('s2', 'Ops')],
])

function view(overrides: Parameters<typeof buildScenarioDataView>[0] = {}) {
  return buildScenarioDataView({
    response: response(),
    scriptsById: scripts,
    pools: [pool('p1', 'Customers EU'), pool('p2', 'Carts', { archived_at: '2026-01-01' })],
    projectTables: [{ id: 't1', project_id: 'x', name: 'Work queue', profile: 'native_queue', columns: ['id'], state: 'active', config_revision: '1', instance_id: 'i', permissions: { can_view: true, can_mutate: false, can_admin: false } }],
    ...overrides,
  })
}

describe('buildScenarioDataView', () => {
  it('keys each kind of dataset', () => {
    const keys = view().rows.map(row => row.key).sort()
    expect(keys).toEqual(['file:s1:orders', 'missing:sessions', 'pool:p-missing', 'pool:p1', 'ptable:t1', 'rlive:queue'])
  })

  it('makes one file row for a script used by two groups, and counts its rows', () => {
    const row = view().rows.find(item => item.key === 'file:s1:orders')!
    expect(row.usedBy.map(use => use.groupName)).toEqual(['Checkout A', 'Checkout B'])
    expect(row.rowCount).toBe(3)
    expect(row.columnsRead).toEqual(['order_id', 'sku'])
    expect(row.columnsAvailable).toEqual(['order_id', 'sku', 'qty'])
  })

  it('makes one pool row for one pool under two names, named after the pool', () => {
    const row = view().rows.find(item => item.key === 'pool:p1')!
    expect(row.aliases).toEqual(['customers', 'buyers'])
    expect(row.name).toBe('Customers EU')
    expect(row.rowCount).toBe(12)
  })

  it('orders error rows, then warnings, then the rest by name', () => {
    expect(view().rows.map(row => [row.state, row.key])).toEqual([
      ['error', 'pool:p1'],
      ['warning', 'pool:p-missing'],
      ['warning', 'missing:sessions'],
      ['ok', 'file:s1:orders'],
      ['ok', 'rlive:queue'],
      ['ok', 'ptable:t1'],
    ])
  })

  it('attaches alias and parameter issues to rows and keeps the rest apart, once each', () => {
    const result = view()
    const customers = result.rows.find(item => item.key === 'pool:p1')!
    expect(customers.issues.map(issue => issue.code)).toEqual(['binding_empty_column', 'parameter_bad'])
    expect(result.unattachedIssues).toHaveLength(1)
    expect(result.summary.issues).toBe(3)
  })

  it('lists the parameters that read a dataset, and counts the others', () => {
    const result = view()
    const customers = result.rows.find(item => item.key === 'pool:p1')!
    expect(customers.parameters).toEqual([{ groupName: 'Checkout A', name: 'email', column: 'email', policy: expect.any(String), setBy: 'script' }])
    expect(result.otherParameterCount).toBe(1)
  })

  it('marks an unlisted pool unavailable only once the pool list loaded', () => {
    expect(view().rows.find(item => item.key === 'pool:p-missing')!.poolUnavailable).toBe(true)
    const loading = view({ pools: [], poolsLoaded: false })
    expect(loading.rows.find(item => item.key === 'pool:p-missing')!.state).toBe('ok')
  })

  it('carries the live table summary and its seed pool', () => {
    const row = view().rows.find(item => item.key === 'rlive:queue')!
    expect(row.live).toMatchObject({ scope: 'run', profile: 'native_queue', seedPoolId: 'p2', seedPoolName: 'Carts' })
    expect(view().rows.find(item => item.key === 'ptable:t1')!.projectTable?.name).toBe('Work queue')
  })

  it('summarizes the kinds', () => {
    const result = view()
    expect(result.summary).toMatchObject({ datasets: 6, scriptFiles: 1, dataPools: 2, liveTables: 2, notSupplied: 1 })
    expect(datasetKindsSummary(result.summary)).toBe('1 script file · 2 data pools · 2 live tables · 1 not supplied')
    expect(result.groupNames).toEqual(['Checkout A', 'Checkout B', 'Ops'])
  })

  it('keeps a finding about a scenario override off the dataset rows', () => {
    const base = response()
    const result = buildScenarioDataView({
      response: { ...base, issues: [{ severity: 'error', code: 'override_bad', group: 'Checkout A', parameter: 'email', layer: 'scenario', message: 'Override reads a missing column.' }] },
      scriptsById: scripts,
      pools: [pool('p1', 'Customers EU')],
    })
    expect(result.rows.find(row => row.key === 'pool:p1')!.issues).toEqual([])
    expect(result.unattachedIssues.map(issue => issue.code)).toEqual(['override_bad'])
  })

  it('treats a finding about a parameter the scenario repoints as an override finding', () => {
    const base = response()
    base.groups[0].parameters[0] = { ...base.groups[0].parameters[0], overridden_fields: { column: 'scenario' } }
    const result = buildScenarioDataView({
      response: { ...base, issues: [{ severity: 'error', code: 'binding_missing_column', group: 'Checkout A', parameter: 'email', layer: 'script', message: 'The table lacks that column.' }] },
      scriptsById: scripts,
      pools: [pool('p1', 'Customers EU')],
    })
    expect(result.rows.find(row => row.key === 'pool:p1')!.issues).toEqual([])
    expect(result.unattachedIssues.map(issue => issue.code)).toEqual(['binding_missing_column'])
  })

  it('treats an empty or missing response as no data', () => {
    expect(buildScenarioDataView({}).rows).toEqual([])
    expect(datasetKindsSummary(buildScenarioDataView({}).summary)).toBe('')
  })
})

describe('filterDatasetRows', () => {
  const rows = view().rows
  it('filters by text over names, scripts, groups and columns', () => {
    expect(filterDatasetRows(rows, { query: 'QTY' }).map(row => row.key)).toEqual(['file:s1:orders'])
    expect(filterDatasetRows(rows, { query: 'work queue' }).map(row => row.key)).toEqual(['ptable:t1'])
  })
  it('filters by kind, with live tables of both scopes together', () => {
    expect(filterDatasetRows(rows, { kind: 'live_table' }).map(row => row.key)).toEqual(['rlive:queue', 'ptable:t1'])
  })
  it('filters by group and by issues, combined', () => {
    expect(filterDatasetRows(rows, { group: 'ops' }).map(row => row.key)).toEqual(['pool:p-missing', 'ptable:t1'])
    expect(filterDatasetRows(rows, { group: 'Ops', issuesOnly: true }).map(row => row.key)).toEqual(['pool:p-missing'])
  })
})
