import { describe, expect, it } from 'vitest'

import type { EffectiveDataNeed, EffectiveInputsGroup, EffectiveInputsIssue } from '../types/inputs'
import type { ScriptParameterDefinition } from '../types/scripts'
import {
  applyBindingsToNeeds,
  applyParameterOverrides,
  applyParameterPatch,
  describeParameterPolicy,
  describeParameterValue,
  fullParameterList,
  groupOverridesFor,
  hasParameterPatch,
  issueKey,
  issuesFor,
  mergePatch,
  overrideCount,
  overrideProvenance,
  patchFor,
  staleOverrideNames,
  winningLayer,
  withGroupOverrides,
  withParameterPatch,
} from './inputsModel'

describe('inputsModel', () => {
  it('applyParameterOverrides applies sparse fields without mutating', () => {
    const original: ScriptParameterDefinition[] = [
      { name: 'user', type: 'list', values: ['a'], selection: 'sequential' },
    ]
    const snapshot = structuredClone(original)

    const applied = applyParameterOverrides(original, {
      USER: { selection: 'unique', values: ['x', 'y'] },
    })

    expect(applied).toEqual([
      { name: 'user', type: 'list', selection: 'unique', values: ['x', 'y'] },
    ])
    expect(original).toEqual(snapshot)
  })

  it('applies explicit zero and boolean false values in patches', () => {
    const param: ScriptParameterDefinition = {
      name: 'num',
      type: 'random',
      min: 10,
      max: 100,
    }
    const patched = applyParameterPatch(param, { min: 0 })
    expect(patched.min).toBe(0)
    expect(patched.max).toBe(100)
  })

  it('overrideProvenance marks this layer over inherited and computes winningLayer', () => {
    const provenance = overrideProvenance(
      { selection: 'scenario', update: 'scenario' },
      { selection: 'random' },
      'plan_entry',
    )
    expect(provenance).toEqual({ selection: 'plan_entry', update: 'scenario' })
    expect(winningLayer(provenance)).toBe('plan_entry')
    expect(winningLayer({ a: 'scenario', b: 'run', c: 'plan_entry' })).toBe('run')
    expect(winningLayer({})).toBe('script')
  })

  it('mergePatch removes reset fields and non-overridable keys', () => {
    const merged = mergePatch(
      { min: 1 },
      { type: 'file', name: 'renamed', scope: 'group', scope_id: 'g1', random_algorithm: 'crypto', min: undefined, max: 5 } as never,
    )
    expect(merged).toEqual({ max: 5 })

    const emptyAfterReset = mergePatch({ selection: 'unique' }, { selection: undefined })
    expect(emptyAfterReset).toEqual({})
    expect(withParameterPatch({ USER: { selection: 'unique' } }, 'user', emptyAfterReset)).toEqual({})
  })

  it('detects stale overrides ignoring case and extra spaces', () => {
    const params: ScriptParameterDefinition[] = [{ name: 'user', type: 'list', values: ['a'] }]
    expect(staleOverrideNames(params, { ' USER ': { selection: 'random' } })).toEqual([])
    expect(staleOverrideNames(params, { gone: { selection: 'unique' }, USER: { selection: 'random' } })).toEqual(['gone'])
  })

  it('applyBindingsToNeeds marks a replaced script source', () => {
    const needs: EffectiveDataNeed[] = [{ alias: 'users', columns: ['email'], available_columns: ['email'], source: 'script' }]
    const result = applyBindingsToNeeds(
      needs,
      [{ alias: 'Users', pool_id: 'p1', access_mode: 'read_only', selection_strategy: 'unique' }],
      'scenario',
      id => (id === 'p1' ? 'Customers' : ''),
      ['users'],
    )
    expect(result).toEqual([
      {
        alias: 'users',
        columns: ['email'],
        available_columns: undefined,
        source: 'data_pool',
        strategy: 'unique',
        replaces_script_source: true,
        layer: 'scenario',
        pool_id: 'p1',
        pool_name: 'Customers',
        project_table_id: undefined,
      },
    ])
  })

  it('fullParameterList keeps server order and redacted values', () => {
    const group: EffectiveInputsGroup = {
      name: 'Buyers',
      group_index: 0,
      script_id: 's1',
      data: [],
      parameters: [
        { name: 'a', effective: { name: 'a', type: 'list', values: ['1'], update: 'each_iteration' } },
        { name: 'b', effective: { name: 'b', type: 'list', values: ['[REDACTED]'], selection: 'sequential' } },
      ],
    }
    const list = fullParameterList(group, { a: { update: 'once' } })
    expect(list).toEqual([
      { name: 'a', type: 'list', values: ['1'], update: 'once' },
      { name: 'b', type: 'list', values: ['[REDACTED]'], selection: 'sequential' },
    ])
    expect(patchFor({ A: { update: 'once' } }, 'a')).toEqual({ update: 'once' })
    expect(overrideCount({ Buyers: { a: { update: 'once' } }, Empty: { b: {} } })).toBe(1)
    expect(describeParameterValue({ name: 'f', type: 'file', data_source: 'users', column: 'id' })).toBe('users → id')
  })

  it('issuesFor matches rows ignoring case and repeated spaces', () => {
    const issues: EffectiveInputsIssue[] = [
      { severity: 'error', code: 'invalid_value', group: 'buyers', parameter: 'USER', message: 'bad user' },
      { severity: 'warning', code: 'missing_col', alias: 'Orders', message: 'missing order col' },
      { severity: 'error', code: 'other', group: 'Sellers', parameter: 'user', message: 'other group' },
    ]

    expect(issuesFor(issues, { group: ' Buyers ', parameter: 'user' }).map(i => i.message)).toEqual(['bad user'])
    expect(issuesFor(issues, { group: 'Buyers', alias: 'orders' }).map(i => i.message)).toEqual(['missing order col'])
    expect(issueKey(issues[0])).toContain('invalid_value|buyers|USER')
  })

  it('groupOverridesFor and withGroupOverrides normalize group names and drop empty groups', () => {
    const map = { ' Buyers  One ': { user: { selection: 'unique' as const } } }
    expect(groupOverridesFor(map, 'buyers one')).toEqual({ user: { selection: 'unique' } })
    expect(hasParameterPatch({ selection: 'unique' })).toBe(true)
    expect(hasParameterPatch({})).toBe(false)
    expect(withGroupOverrides(map, 'Buyers One', { user: {} })).toEqual({})
    expect(withGroupOverrides(map, 'Sellers', { token: { update: 'once' } })).toEqual({
      ' Buyers  One ': { user: { selection: 'unique' } },
      Sellers: { token: { update: 'once' } },
    })
    expect(withGroupOverrides(map, '  ', { user: { selection: 'unique' } })).toEqual({
      ' Buyers  One ': { user: { selection: 'unique' } },
    })
    expect(withGroupOverrides(undefined, ' Sellers ', { token: { update: 'once' } })).toEqual({
      Sellers: { token: { update: 'once' } },
    })
    expect(withGroupOverrides({ '': { a: { update: 'once' } }, Sellers: { b: { update: 'once' } } }, '   ', undefined)).toEqual({
      Sellers: { b: { update: 'once' } },
    })
  })

  it('prefers live pool lookup in applyBindingsToNeeds and summarizes parameter policy cleanly', () => {
    const needs = applyBindingsToNeeds(
      [{ alias: 'users', columns: ['email'], source: 'script' }],
      [{ alias: 'users', pool_id: 'p1', pool_name: 'Stale Name', access_mode: 'read_only', selection_strategy: 'unique' }],
      'scenario',
      id => (id === 'p1' ? 'Renamed Pool' : undefined),
      ['users'],
    )
    expect(needs[0].pool_name).toBe('Renamed Pool')

    expect(describeParameterPolicy({
      name: 'customer',
      type: 'file',
      selection: 'unique',
      update: 'once',
      on_exhaustion: 'error',
      start_row: 2,
      block_size: 5,
      auto_allocate: true,
      value_for_each_vuser: true,
    })).toBe('Unique selection · Once per VUser · On exhaustion: Error · Start row: 2 · Block size: 5 · Auto-allocate rows · One value per VUser')

    expect(describeParameterPolicy({
      name: 'segment',
      type: 'file',
      data_source: 'users',
      same_line_as: 'customer',
      update: 'each_iteration',
    })).toBe('Same row as customer · Each iteration')

    expect(describeParameterPolicy({
      name: 'now',
      type: 'timestamp',
      update: 'each_occurrence',
      format: 'iso8601',
    })).toBe('Each occurrence · Format: iso8601')

    expect(describeParameterPolicy({ name: 'plain', type: 'list', values: ['a'] })).toBe('')
    expect(describeParameterPolicy({ name: 'blank_type', type: '   ', selection: 'unique', start_row: 3 })).toBe('Unique selection · Start row: 3')
    expect(describeParameterValue({ name: 'lg', type: 'hostname', values: ['  ', 'lg-01.example.test'] })).toBe('lg-01.example.test')
    expect(describeParameterValue({ name: 'lg_blank', type: 'hostname', values: ['   '] })).toBe('hostname')
    expect(describeParameterValue({ name: 'gen', type: 'random_string', values: ['stale'], data_source: 'stale_src' })).toBe('random_string')
    expect(describeParameterValue({ name: 'ov', type: 'file', values: ['v1', 'v2'], data_source: 'stale_src', column: 'id' })).toBe('v1, v2')
  })
})
