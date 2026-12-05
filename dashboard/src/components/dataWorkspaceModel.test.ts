import { describe, expect, it } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import { scriptDataUsage } from './scriptDataUsageModel'
import {
  buildDataWorkspaceNav,
  filterDataWorkspaceNav,
  forEachSourceOptions,
  resolveDataWorkspaceSelection,
  sharedDataUsage,
} from './dataWorkspaceModel'

const baseScript: ScriptDefinition = {
  name: 'workspace-model-test',
  version: '1',
  protocol: 'http',
  config: { base_url: 'https://example.test' },
  data_sources: [
    {
      name: 'users',
      type: 'csv',
      strategy: 'sequential',
      delimiter: 'comma',
      first_row_header: true,
      inline_data: 'username,role\nalice,admin\nbob,viewer',
    },
    {
      name: 'payload',
      type: 'file',
      strategy: 'sequential',
      first_row_header: false,
      file_name: 'payload.bin',
    },
  ],
  parameters: [
    { name: 'user', type: 'file', data_source: 'users', column: 'username' },
    { name: 'orphan', type: 'file', data_source: 'missing_ds', column: 'id' },
    { name: 'req_id', type: 'uuid' },
  ],
  actions: [
    { name: 'Lookup', type: 'http', target: '/users/{{data.users.username}}' },
    { name: 'TakeWork', type: 'live_table', params: { alias: 'work', operation: 'pop' }, target: '' },
    { name: 'ReadOrders', type: 'http', target: '/orders/{{data.orders.id}}' },
  ],
}

describe('dataWorkspaceModel', () => {
  it('filters sharedDataUsage to aliases not supplied by script or using live-table steps', () => {
    const allUsage = scriptDataUsage(baseScript)
    const shared = sharedDataUsage(allUsage)
    expect(shared.map(item => item.alias)).toEqual(['work', 'orders'])

    const withTableOnSupplied = scriptDataUsage({
      ...baseScript,
      actions: [
        ...baseScript.actions,
        { name: 'PushUser', type: 'live_table', params: { alias: 'users', operation: 'push' }, target: '' },
      ],
    })
    expect(sharedDataUsage(withTableOnSupplied).map(item => item.alias)).toEqual(['work', 'users', 'orders'])
  })

  it('builds counts and missing dataset, unreviewed raw changes, and unbound alias badges', () => {
    const shared = sharedDataUsage(scriptDataUsage(baseScript))
    const nav = buildDataWorkspaceNav({
      script: baseScript,
      sharedUsage: shared,
      unreviewedRawDatasets: new Set([0]),
      unboundAliases: new Set(['orders']),
    })

    expect(nav.counts).toEqual({ parameters: 3, datasets: 2, shared: 2 })
    expect(nav.parameters[0].badge).toBeUndefined()
    expect(nav.parameters[0].typeChip).toBe('FILE')
    expect(nav.parameters[0].subtitle).toBe('0 refs · users · username')
    expect(nav.parameters[1].badge).toBe('Missing dataset')
    expect(nav.parameters[2].typeChip).toBe('UUID')
    expect(nav.parameters[2].subtitle).toBe('0 refs')
    expect(nav.datasets[0].badge).toBe('Unreviewed raw changes')
    expect(nav.datasets[1].badge).toBeUndefined()
    expect(nav.shared.find(item => item.alias === 'orders')?.badge).toBe('Not supplied')
    expect(nav.shared.find(item => item.alias === 'orders')?.subtitle).toBe('Read each iteration · 1 col')
    expect(nav.shared.find(item => item.alias === 'work')?.badge).toBeUndefined()
    expect(nav.shared.find(item => item.alias === 'work')?.subtitle).toBe('Live table · pop')
  })

  it('groups the thousands of a dataset\'s row count', () => {
    const script: ScriptDefinition = {
      ...baseScript,
      parameters: [],
      data_sources: [{ name: 'big', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: `id\n${Array.from({ length: 1204 }, (_, row) => row).join('\n')}\n` }],
    }
    const nav = buildDataWorkspaceNav({ script, sharedUsage: [], unreviewedRawDatasets: new Set(), unboundAliases: new Set() })
    expect(nav.datasets[0].subtitle).toBe('1,204 rows · 1 col')

    const jaggedScript: ScriptDefinition = {
      ...baseScript,
      parameters: [
        { name: 'user', type: 'file', data_source: 'merged_parameters', column: 'username' },
        { name: 'region', type: 'file', data_source: 'merged_parameters', column: 'region' },
      ],
      data_sources: [{
        name: 'merged_parameters',
        type: 'csv',
        strategy: 'sequential',
        first_row_header: true,
        inline_data: 'username,region\nu1,US\nu2,CA\nu3,\nu4,',
        column_row_counts: { username: 4, region: 2 },
      }],
    }
    const jaggedNav = buildDataWorkspaceNav({ script: jaggedScript, sharedUsage: [], unreviewedRawDatasets: new Set(), unboundAliases: new Set() })
    expect(jaggedNav.datasets[0].subtitle).toBe('2–4 rows · 2 cols · 2 parameters')
  })

  it('includes reference count on parameters and binding mismatch + also-a-dataset badges case-insensitively', () => {
    const withRefs: ScriptDefinition = {
      ...baseScript,
      actions: [
        ...baseScript.actions,
        { name: 'Call', type: 'http', target: '/hello?u={{param.user}}&r={{param.req_id}}&r2={{param.req_id}}' },
        { name: 'PushUser', type: 'live_table', params: { alias: 'users', operation: 'push' }, target: '' },
      ],
    }
    const shared = sharedDataUsage(scriptDataUsage(withRefs))
    const nav = buildDataWorkspaceNav({
      script: withRefs,
      sharedUsage: shared,
      unboundAliases: new Set(['ORDERS']),
      mismatchAliases: new Set(['USERS', 'work']),
    })

    expect(nav.parameters[0].typeChip).toBe('FILE')
    expect(nav.parameters[0].subtitle).toBe('1 ref · 1 action · users · username')
    expect(nav.parameters[2].typeChip).toBe('UUID')
    expect(nav.parameters[2].subtitle).toBe('2 refs · 1 action')

    const usersNav = nav.shared.find(item => item.alias === 'users')
    expect(usersNav?.badges).toEqual(['Binding mismatch', 'Also a dataset in this script'])
    expect(usersNav?.badgeTone).toBe('warning')
    expect(nav.shared.find(item => item.alias === 'orders')?.badge).toBe('Not supplied')
    expect(nav.shared.find(item => item.alias === 'work')?.badge).toBe('Binding mismatch')
  })

  it('filters sections case-insensitively across labels, subtitles, and badges', () => {
    const shared = sharedDataUsage(scriptDataUsage(baseScript))
    const nav = buildDataWorkspaceNav({
      script: baseScript,
      sharedUsage: shared,
      unboundAliases: new Set(['orders']),
    })

    const filtered = filterDataWorkspaceNav(nav, 'not supplied')
    expect(filtered.parameters).toHaveLength(0)
    expect(filtered.datasets).toHaveLength(0)
    expect(filtered.shared.map(item => item.alias)).toEqual(['orders'])
    expect(filtered.counts).toEqual({ parameters: 0, datasets: 0, shared: 1 })
  })

  it('resolves workspace selections when items are removed or empty', () => {
    const shared = sharedDataUsage(scriptDataUsage(baseScript))
    const nav = buildDataWorkspaceNav({ script: baseScript, sharedUsage: shared })

    expect(
      resolveDataWorkspaceSelection(
        { section: 'datasets', parameterIndex: 10, datasetIndex: 5, sharedAlias: 'missing' },
        nav,
      ),
    ).toEqual({ section: 'datasets', parameterIndex: 0, datasetIndex: 0, sharedAlias: 'work' })

    const sharedOnlyNav = buildDataWorkspaceNav({
      script: { ...baseScript, parameters: [], data_sources: [] },
      sharedUsage: shared,
    })
    expect(
      resolveDataWorkspaceSelection(
        { section: 'parameters', parameterIndex: null, datasetIndex: null, sharedAlias: null },
        sharedOnlyNav,
        { preferNonEmpty: true },
      ),
    ).toEqual({ section: 'shared', parameterIndex: null, datasetIndex: null, sharedAlias: 'work' })

    const emptyNav = buildDataWorkspaceNav({
      script: { ...baseScript, parameters: [], data_sources: [] },
      sharedUsage: [],
    })
    expect(
      resolveDataWorkspaceSelection(
        { section: 'parameters', parameterIndex: 0, datasetIndex: 0, sharedAlias: 'orders' },
        emptyNav,
      ),
    ).toEqual({ section: 'parameters', parameterIndex: null, datasetIndex: null, sharedAlias: null })

    const multiShared = sharedDataUsage(
      scriptDataUsage({
        ...baseScript,
        actions: [{ name: 'Use both', type: 'http', target: '/{{data.jobs.id}}/{{data.orders.id}}' }],
      }),
    )
    const multiSharedNav = buildDataWorkspaceNav({
      script: { ...baseScript, actions: [{ name: 'Use both', type: 'http', target: '/{{data.jobs.id}}/{{data.orders.id}}' }] },
      sharedUsage: multiShared,
    })
    expect(
      resolveDataWorkspaceSelection(
        { section: 'shared', parameterIndex: 0, datasetIndex: 0, sharedAlias: 'ORDERS' },
        multiSharedNav,
      ),
    ).toEqual({ section: 'shared', parameterIndex: 0, datasetIndex: 0, sharedAlias: 'orders' })
  })

  it('collects forEachSourceOptions excluding file assets and live-table aliases, deduplicating case-insensitively, and grouping dataset vs shared', () => {
    const mixedScript: ScriptDefinition = {
      ...baseScript,
      data_sources: [
        { name: 'Users', type: 'csv', strategy: 'sequential', first_row_header: true },
        { name: 'cert_pem', type: 'file', strategy: 'sequential', first_row_header: false },
      ],
      actions: [
        { name: 'Lookup', type: 'http', target: '/u/{{data.users.name}}/{{data.cert_pem.content}}/{{data.orders.id}}/{{data.jobs.id}}' },
        { name: 'Lease', type: 'live_table', target: '', params: { alias: 'jobs', operation: 'lease' } },
        { name: 'Push', type: 'live_table', target: '', params: { alias: 'queue_out', operation: 'push', values: { id: '1' } } },
      ],
    }
    const usage = scriptDataUsage(mixedScript)
    expect(forEachSourceOptions(mixedScript, usage)).toEqual([
      { name: 'Users', group: 'dataset', label: 'Users', columns: [] },
      { name: 'orders', group: 'shared', label: 'orders', columns: ['id'] },
    ])
  })

  it('offers a linked dataset\'s data pool columns now as for_each columns, else its saved list', () => {
    const linkedScript: ScriptDefinition = {
      ...baseScript,
      data_sources: [{ name: 'Customers', type: 'data_pool', pool_id: 'pool-1', pool_name: 'Customer accounts', strategy: 'sequential', first_row_header: false, columns: ['id', 'old'] }],
    }
    const usage = scriptDataUsage(linkedScript)
    expect(forEachSourceOptions(linkedScript, usage)[0].columns).toEqual(['id', 'old'])
    expect(forEachSourceOptions(linkedScript, usage, { customers: { columns: ['id', 'newcol'], poolName: 'Customer accounts' } })[0].columns).toEqual(['id', 'newcol'])
  })

  it('ignores residual data_source on values-overridden file and list parameters in nav badges and mapped counts', () => {
    const overriddenScript: ScriptDefinition = {
      ...baseScript,
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice\nbob' },
      ],
      parameters: [
        { name: 'backed_user', type: 'file', data_source: 'users', column: 'username' },
        { name: 'overridden_file', type: 'file', values: ['override_a'], data_source: 'missing_ds', column: '' },
        { name: 'overridden_list', type: 'list', values: ['override_b'], data_source: 'users', column: 'username' },
      ],
    }
    const nav = buildDataWorkspaceNav({ script: overriddenScript, sharedUsage: [] })
    expect(nav.parameters.find(item => item.label === 'overridden_file')?.badge).toBeUndefined()
    expect(nav.parameters.find(item => item.label === 'overridden_list')?.subtitle).not.toContain('users')
    expect(nav.datasets[0].subtitle).toContain('1 parameter')
  })
})

describe('live table datasets', () => {
  it('lists a declared live table as a dataset, not as data supplied at run time', () => {
    const script = {
      name: 'S', version: '1', protocol: 'http',
      actions: [{ name: 'take', type: 'live_table', params: { alias: 'work', operation: 'pop' } }],
      data_sources: [{ name: 'work', type: 'live_table', strategy: '', first_row_header: false, pool_id: 'p1', pool_name: 'Jobs', live_table: {} }],
    } as unknown as ScriptDefinition
    const usage = scriptDataUsage(script)
    expect(sharedDataUsage(usage)).toEqual([])
    const nav = buildDataWorkspaceNav({ script, sharedUsage: sharedDataUsage(usage) })
    expect(nav.datasets[0].subtitle).toBe('Live table for each run, seeded from Jobs')
    expect(nav.shared).toEqual([])
  })
})
