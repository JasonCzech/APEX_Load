import { describe, expect, it } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import { allParameterUsagesByCanonicalName, datasetColumnDependencies, datasetRemovalImpact, parameterRemovalImpact, parameterUsages, removeScriptDataSource, removeScriptParameter, renameDatasetColumn, renameScriptParameter, validateDatasetReplacement } from './parameterIntegrity'

function fixture(): ScriptDefinition {
  return { name: 'Data flow', version: '1', protocol: 'http', config: { base_url: '{{param.USER}}' },
    parameters: [{ name: 'user', type: 'file', data_source: 'users', column: 'id' }, { name: 'paired', type: 'file', data_source: 'users', column: 'other', same_line_as: 'USER' }],
    data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id,other\na,b\n' }],
    init: [{ name: 'init', type: 'GET', target: '{{param.user}}' }],
    actions: [{ name: 'branch', type: 'control_if', target: '', control: { steps: [{ name: 'nested', type: 'GET', target: '{{param.user}}/{{param.user_id}}/{{data.users.id}}' }] } }],
    metadata: { import: { preserved: { original: '{{param.user}}' } } },
  }
}

describe('reference-safe parameter edits', () => {
  it('renames nested, init, config and same-row references without touching similar tokens or import evidence', () => {
    const script = fixture()
    const next = renameScriptParameter(script, 0, 'account')
    expect(next.config.base_url).toBe('{{param.account}}')
    expect(next.init?.[0].target).toBe('{{param.account}}')
    expect(next.actions[0].control?.steps?.[0].target).toBe('{{param.account}}/{{param.user_id}}/{{data.users.id}}')
    expect(next.parameters?.[1].same_line_as).toBe('account')
    expect(next.metadata).toEqual(script.metadata)
    expect(script.parameters?.[0].name).toBe('user')
    expect(parameterUsages(next, 'account')).toHaveLength(4)
  })
  it.each(['', '1name', 'bad.name', 'paired', 'PAIRED'])('rejects invalid or duplicate name %s', name => {
    expect(() => renameScriptParameter(fixture(), 0, name)).toThrow()
  })
  it('renames a source column and all mappings including direct data tokens', () => {
    const next = renameDatasetColumn(fixture(), 0, 0, 'account_id')
    expect(next.parameters?.[0].column).toBe('account_id')
    expect(next.data_sources?.[0].inline_data).toContain('account_id,other')
    expect(next.actions[0].control?.steps?.[0].target).toContain('{{data.users.account_id}}')
  })
  it('requires disambiguation of variable fallbacks and preserves direct dataset variable aliases', () => {
    const script = fixture()
    script.actions = [{ name: 'legacy', type: 'request', target: '{{var.user}}/{{var.users.id}}' }]
    expect(() => renameScriptParameter(script, 0, 'account')).toThrow('explicit param tokens')
    expect(renameDatasetColumn(script, 0, 0, 'account_id').actions[0].target).toContain('{{var.users.account_id}}')
    expect(() => validateDatasetReplacement(script, 0, { ...script.data_sources![0], inline_data: 'ID,other\na,b' })).toThrow('Remap')
  })
  it('blocks destructive replacement with dependencies and accepts compatible replacement', () => {
    const script = fixture()
    const source = script.data_sources![0]
    expect(datasetColumnDependencies(script, source, 'id')).toEqual(['Parameter user', 'actions[0].control.steps[0].target'])
    expect(() => validateDatasetReplacement(script, 0, { ...source, inline_data: 'other\nb\n' })).toThrow('Remap')
    expect(() => validateDatasetReplacement(script, 0, { ...source, inline_data: 'other,id\nb,c\n' })).not.toThrow()
    expect(() => renameDatasetColumn(script, 0, 0, 'OTHER')).toThrow('already exists')
  })

  it('keeps declared columns when renaming a column of a headerless source', () => {
    const script: ScriptDefinition = {
      name: 'Headerless',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: false, columns: ['a', 'b'], inline_data: '1,2' }],
      parameters: [{ name: 'a_param', type: 'file', data_source: 'users', column: 'a' }],
      actions: [{ name: 'Call', type: 'GET', target: '/{{data.users.a}}' }],
    }
    const next = renameDatasetColumn(script, 0, 0, 'id')
    expect(next.data_sources?.[0].columns).toEqual(['id', 'b'])
    expect(next.data_sources?.[0].inline_data).toBe('1,2')
  })

  it('allows renaming an empty header cell without rewriting empty tokens', () => {
    const script: ScriptDefinition = {
      name: 'Blank header',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id,,name\n1,a,Alice' },
      ],
      actions: [{ name: 'Use', type: 'GET', target: '/?id={{data.users.id}}&n={{data.users.name}}' }],
    }
    const next = renameDatasetColumn(script, 0, 1, 'email')
    expect(next.data_sources?.[0].inline_data).toBe('id,email,name\n1,a,Alice')
    expect(next.actions?.[0].target).toBe('/?id={{data.users.id}}&n={{data.users.name}}')
  })

  it('preserves per-column row counts when renaming a column in a jagged dataset', () => {
    const script: ScriptDefinition = {
      name: 'Jagged rename',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [{
        name: 'merged_parameters',
        type: 'csv',
        strategy: 'sequential',
        first_row_header: true,
        inline_data: 'username,region\nu1,US\nu2,CA\nu3,',
        column_row_counts: { username: 3, region: 2 },
      }],
      parameters: [{ name: 'region', type: 'file', data_source: 'merged_parameters', column: 'region' }],
      actions: [{ name: 'Use', type: 'GET', target: '/?r={{param.region}}' }],
    }
    const next = renameDatasetColumn(script, 0, 1, 'country')
    expect(next.data_sources?.[0].column_row_counts).toEqual({ username: 3, country: 2 })
    expect(next.parameters?.[0].column).toBe('country')
  })
})

describe('removing parameters and datasets', () => {
  const sample: ScriptDefinition = {
    name: 'Delete sample',
    version: '1',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    parameters: [
      { name: 'user', type: 'file', data_source: 'users', column: 'name' },
      { name: 'pass', type: 'file', data_source: 'Users', column: 'pw', same_line_as: 'user' },
      { name: 'id', type: 'uuid' },
    ],
    data_sources: [
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'name,pw\na,b' },
    ],
    actions: [
      { name: 'Login', type: 'POST', target: '/login?u={{param.user}}', body: '{{data.users.pw}}' },
      { name: 'Each', type: 'control_loop', target: '', control: { for_each: { source: 'users', var: 'row' }, steps: [] } },
    ],
  }

  it('lists what a parameter deletion breaks', () => {
    expect(parameterRemovalImpact(sample, 'user')).toEqual({
      stepPaths: ['actions[0].target'],
      sameRowParameters: ['pass'],
    })
    expect(parameterRemovalImpact(sample, 'id')).toEqual({
      stepPaths: [],
      sameRowParameters: [],
    })
  })

  it('counts {{var.<name>}} references in parameterRemovalImpact', () => {
    const varRefScript: ScriptDefinition = {
      ...sample,
      actions: [{ name: 'UseVar', type: 'GET', target: '/users/{{var.id}}' }],
    }
    expect(parameterRemovalImpact(varRefScript, 'id')).toEqual({
      stepPaths: ['actions[0].target'],
      sameRowParameters: [],
    })
  })

  it('lists what a dataset deletion breaks', () => {
    expect(datasetRemovalImpact(sample, 'users')).toEqual({
      parameters: ['user', 'pass'],
      stepPaths: ['actions[0].body', 'actions[1].control.for_each.source'],
    })
  })

  it('removes only the named object', () => {
    const afterParam = removeScriptParameter(sample, 'user')
    expect(afterParam.parameters?.map(p => p.name)).toEqual(['pass', 'id'])
    expect(afterParam.actions).toEqual(sample.actions)
    expect(removeScriptDataSource(sample, 'users').data_sources).toEqual([])
    expect(() => removeScriptParameter(sample, 'nope')).toThrow('Parameter no longer exists.')
  })

  it('removes a targeted duplicate-named parameter by index', () => {
    const dupScript: ScriptDefinition = {
      ...sample,
      parameters: [
        { name: 'id', type: 'uuid' },
        { name: 'id', type: 'counter', start: 5 },
      ],
    }
    const next = removeScriptParameter(dupScript, 'id', 1)
    expect(next.parameters).toEqual([{ name: 'id', type: 'uuid' }])
  })
})

describe('allParameterUsagesByCanonicalName', () => {
  it('matches parameterUsages across sections and updates accurately on single-action immutable edits', () => {
    const siblingAction = { name: 'Sibling', type: 'GET', target: '/items?a={{param.user}}' }
    const editableAction = {
      name: 'Nested',
      type: 'control_if',
      target: '',
      control: { steps: [{ name: 'Call', type: 'POST', target: '/submit/{{param.Token}}' }] },
    }
    const base: ScriptDefinition = {
      ...fixture(),
      actions: [siblingAction, editableAction],
      teardown: [{ name: 'Cleanup', type: 'POST', target: '/logout?u={{param.user}}' }],
    }

    const firstMap = allParameterUsagesByCanonicalName(base)
    expect(firstMap.get('user')).toEqual([
      { path: 'config.base_url', token: '{{param.USER}}' },
      { path: 'init[0].target', token: '{{param.user}}' },
      { path: 'actions[0].target', token: '{{param.user}}' },
      { path: 'teardown[0].target', token: '{{param.user}}' },
      { path: 'parameters[1].same_line_as', token: 'USER' },
    ])
    expect(firstMap.get('token')).toEqual([
      { path: 'actions[1].control.steps[0].target', token: '{{param.Token}}' },
    ])
    expect(parameterUsages(base, 'USER').map(u => u.path)).toEqual(firstMap.get('user')?.map(u => u.path))
    expect(parameterUsages(base, 'token')).toEqual(firstMap.get('token'))

    // Immutably replace only one action while reusing siblingAction (WeakMap cache hit).
    const updated: ScriptDefinition = {
      ...base,
      actions: [
        siblingAction,
        {
          ...editableAction,
          control: { steps: [{ name: 'Call', type: 'POST', target: '/submit/{{param.session_id}}' }] },
        },
      ],
    }
    const secondMap = allParameterUsagesByCanonicalName(updated)
    expect(secondMap.get('token')).toBeUndefined()
    expect(secondMap.get('session_id')).toEqual([
      { path: 'actions[1].control.steps[0].target', token: '{{param.session_id}}' },
    ])
    expect(secondMap.get('user')).toEqual(firstMap.get('user'))
    expect(parameterUsages(updated, 'session_id')).toEqual(secondMap.get('session_id'))
  })

  it('ignores residual data_source bindings on Values-overridden parameters when renaming or removing datasets', () => {
    const script: ScriptDefinition = {
      name: 'Overridden dataset refs',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      parameters: [
        { name: 'overridden_file', type: 'file', values: ['inline-1'], data_source: 'users', column: 'id' },
        { name: 'overridden_list', type: 'list', values: ['inline-2'], data_source: 'users', column: 'other' },
      ],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id,other\na,b\n' },
      ],
      actions: [{ name: 'Call', type: 'GET', target: '/{{param.overridden_file}}/{{param.overridden_list}}' }],
    }
    expect(datasetColumnDependencies(script, script.data_sources![0], 'id')).toEqual([])
    expect(datasetRemovalImpact(script, 'users')).toEqual({ parameters: [], stepPaths: [] })
    expect(() =>
      validateDatasetReplacement(script, 0, {
        ...script.data_sources![0],
        name: 'accounts',
        inline_data: 'id\na\n',
      }),
    ).not.toThrow()
  })
})
