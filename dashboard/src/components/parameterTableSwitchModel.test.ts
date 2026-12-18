import { describe, expect, it } from 'vitest'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { linkedDatasetFor } from './linkedDatasetModel'
import {
  analyzeParameterTableSwitch,
  applyParameterTableSwitch,
  areDataSourcesSameSharedTable,
  findExistingPoolLinkIndex,
  formatColumnMappingSummary,
  wouldCreateSameLineCycle,
} from './parameterTableSwitchModel'
import { EMPTY_SCRIPT } from './scriptEditorUtils'

function baseScript(patch: Partial<ScriptDefinition> = {}): ScriptDefinition {
  return {
    ...EMPTY_SCRIPT,
    name: 'credentials_test',
    data_sources: [
      {
        name: 'users',
        type: 'csv',
        strategy: 'sequential',
        first_row_header: true,
        inline_data: 'username,password,tier\nalice,p1,gold\nbob,p2,silver\n',
      },
      linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'shared_creds', ['username', 'password']),
    ],
    parameters: [
      { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'random' },
      { name: 'password', type: 'file', data_source: 'users', column: 'password', selection: 'unique', same_line_as: 'username' },
    ],
    actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login', body: '{{param.username}}:{{param.password}}' }],
    ...patch,
  }
}

describe('parameterTableSwitchModel', () => {
  it('detects shared table equivalence across same alias, pool_id, and project_table_id', () => {
    const a = linkedDatasetFor({ id: 'pool-1', name: 'Creds' }, 'creds_a', ['id'])
    const b = linkedDatasetFor({ id: 'pool-1', name: 'Creds' }, 'creds_b', ['id'])
    const c = linkedDatasetFor({ id: 'pool-2', name: 'Other' }, 'creds_c', ['id'])
    const local: ScriptDataSource = { name: 'local', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n' }

    expect(areDataSourcesSameSharedTable(a, b)).toBe(true)
    expect(areDataSourcesSameSharedTable(a, c)).toBe(false)
    expect(areDataSourcesSameSharedTable(a, local)).toBe(false)

    const liveA: ScriptDataSource = { name: 'lt_a', type: 'live_table', strategy: 'sequential', first_row_header: false, live_table: { scope: 'project', project_table_id: 'tbl-1', project_table_name: 'Queue' } }
    const liveB: ScriptDataSource = { name: 'lt_b', type: 'live_table', strategy: 'sequential', first_row_header: false, live_table: { scope: 'project', project_table_id: 'tbl-1', project_table_name: 'Queue' } }
    const liveOther: ScriptDataSource = { name: 'lt_c', type: 'live_table', strategy: 'sequential', first_row_header: false, live_table: { scope: 'project', project_table_id: 'tbl-2', project_table_name: 'Other' } }
    const runScopedA: ScriptDataSource = { name: 'lt_run_a', type: 'live_table', strategy: 'sequential', first_row_header: false, live_table: { scope: 'run' } }
    const runScopedB: ScriptDataSource = { name: 'lt_run_b', type: 'live_table', strategy: 'sequential', first_row_header: false, live_table: { scope: 'run' } }
    expect(areDataSourcesSameSharedTable(liveA, liveB)).toBe(true)
    expect(areDataSourcesSameSharedTable(liveA, liveOther)).toBe(false)
    expect(areDataSourcesSameSharedTable(runScopedA, runScopedB)).toBe(false)

    expect(findExistingPoolLinkIndex([local, a, c], 'pool-1')).toBe(1)
    expect(findExistingPoolLinkIndex([local, a, c], 'pool-1', 1)).toBe(-1)
  })

  it('prevents circular same_line_as chains including self and multi-hop cycles', () => {
    const parameters = [
      { name: 'a', type: 'file', data_source: 'users', column: 'a' },
      { name: 'b', type: 'file', data_source: 'users', column: 'b', same_line_as: 'a' },
      { name: 'c', type: 'file', data_source: 'users', column: 'c', same_line_as: 'b' },
    ]
    expect(wouldCreateSameLineCycle(parameters, 'a', 'a')).toBe(true)
    expect(wouldCreateSameLineCycle(parameters, 'a', 'b')).toBe(true)
    expect(wouldCreateSameLineCycle(parameters, 'a', 'C')).toBe(true)
    expect(wouldCreateSameLineCycle(parameters, 'c', 'a')).toBe(false)
  })

  it('migrates all sibling parameters together, preserves same_line_as, and removes unused local table', () => {
    const script = baseScript()
    const plan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['username', 'password'])
    expect(plan.isLocalFromSource).toBe(true)
    expect(plan.isSharedTargetSource).toBe(true)
    expect(plan.siblingParameters.map(item => item.name)).toEqual(['password'])
    expect(plan.canRemoveFromSource).toBe(true)
    expect(plan.detachedSameLineOnSingleSwitch).toHaveLength(1)

    const result = applyParameterTableSwitch(script, plan, { scope: 'all', removeUnusedSource: true })
    expect(result.movedCount).toBe(2)
    expect(result.detachedNames).toEqual([])
    expect(result.removedSourceIndex).toBe(0)
    expect(result.removedSourceName).toBe('users')
    expect(result.script.data_sources?.map(s => s.name)).toEqual(['shared_creds'])
    expect(result.script.parameters).toEqual([
      expect.objectContaining({ name: 'username', data_source: 'shared_creds', column: 'username' }),
      expect.objectContaining({ name: 'password', data_source: 'shared_creds', column: 'password', same_line_as: 'username' }),
    ])
  })

  it('detaches cross-table same_line_as to sequential on single-parameter split and keeps chain followers intact', () => {
    const script = baseScript({
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          strategy: 'sequential',
          first_row_header: true,
          inline_data: 'username,password,tier\nalice,p1,gold\n',
        },
        linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'shared_creds', ['username', 'email']),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'random' },
        { name: 'password', type: 'file', data_source: 'users', column: 'password', selection: 'unique', auto_allocate: true, same_line_as: 'username' },
        { name: 'tier', type: 'file', data_source: 'users', column: 'tier', same_line_as: 'password' },
      ],
    })

    // Moving leader `username` alone detaches `password` back to sequential (clearing `auto_allocate`) while keeping `tier -> password` on `users`.
    const plan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['username', 'email'])
    const single = applyParameterTableSwitch(script, plan, { scope: 'single', removeUnusedSource: true })
    expect(single.movedCount).toBe(1)
    expect(single.removedSourceIndex).toBeNull()
    expect(single.detachedNames).toEqual(['password'])
    expect(single.script.parameters?.[0]).toMatchObject({ name: 'username', data_source: 'shared_creds', column: 'username' })
    expect(single.script.parameters?.[1]).toMatchObject({ name: 'password', data_source: 'users', column: 'password', selection: 'sequential' })
    expect(single.script.parameters?.[1]?.same_line_as).toBeUndefined()
    expect(single.script.parameters?.[1]?.auto_allocate).toBeUndefined()
    expect(single.script.parameters?.[2]).toMatchObject({ name: 'tier', data_source: 'users', same_line_as: 'password' })
  })

  it('keeps unused local dataset when steps reference {{data.users.*}}, for_each, live_table step, or native_services.live_tables', () => {
    const directScript = baseScript({
      actions: [
        { name: 'Login', type: 'request', method: 'GET', target: '/users/{{data.users.tier}}' },
      ],
    })
    const directPlan = analyzeParameterTableSwitch(directScript, 0, 'shared_creds', ['username', 'password'])
    expect(directPlan.canRemoveFromSource).toBe(false)
    expect(directPlan.stepReferences).toEqual(['actions[0].target'])

    const result = applyParameterTableSwitch(directScript, directPlan, { scope: 'all', removeUnusedSource: true })
    expect(result.removedSourceIndex).toBeNull()
    expect(result.script.data_sources?.map(s => s.name)).toEqual(['users', 'shared_creds'])

    const forEachScript = baseScript({
      actions: [{ name: 'Loop', type: 'control_loop', target: '', control: { for_each: { source: 'users', var: 'row' }, steps: [] } }],
    })
    const forEachPlan = analyzeParameterTableSwitch(forEachScript, 0, 'shared_creds', ['username', 'password'])
    expect(forEachPlan.canRemoveFromSource).toBe(false)
    expect(forEachPlan.stepReferences).toEqual(['actions[0].control.for_each.source'])
    expect(applyParameterTableSwitch(forEachScript, forEachPlan, { scope: 'all', removeUnusedSource: true }).removedSourceIndex).toBeNull()

    const liveTableStepScript = baseScript({
      actions: [{ name: 'Read row', type: 'live_table', target: '', params: { alias: 'users', operation: 'read' } }],
    })
    const liveStepPlan = analyzeParameterTableSwitch(liveTableStepScript, 0, 'shared_creds', ['username', 'password'])
    expect(liveStepPlan.canRemoveFromSource).toBe(false)
    expect(liveStepPlan.tableStepProblem).toContain('users')
    expect(applyParameterTableSwitch(liveTableStepScript, liveStepPlan, { scope: 'all', removeUnusedSource: true }).removedSourceIndex).toBeNull()

    const nativeLiveScript = baseScript({
      config: { base_url: 'http://localhost', native_services: { live_tables: [{ alias: 'users', operations: ['read'] }] } },
    })
    const nativePlan = analyzeParameterTableSwitch(nativeLiveScript, 0, 'shared_creds', ['username', 'password'])
    expect(nativePlan.canRemoveFromSource).toBe(false)
    expect(nativePlan.tableStepProblem).toContain('users')
    expect(applyParameterTableSwitch(nativeLiveScript, nativePlan, { scope: 'all', removeUnusedSource: true }).removedSourceIndex).toBeNull()

    const paramTokenScript = baseScript({
      parameters: [
        ...baseScript().parameters!,
        { name: 'expr', type: 'list', values: ['{{data.users.tier}}'] },
      ],
    })
    const paramTokenPlan = analyzeParameterTableSwitch(paramTokenScript, 0, 'shared_creds', ['username', 'password'])
    expect(paramTokenPlan.canRemoveFromSource).toBe(false)
    expect(paramTokenPlan.stepReferences).toEqual(['parameters[2].values[0]'])
    expect(applyParameterTableSwitch(paramTokenScript, paramTokenPlan, { scope: 'all', removeUnusedSource: true }).removedSourceIndex).toBeNull()
  })

  it('computes detachedSameLineOnAllSwitch, respects values-overridden parameters, and formats fallback/empty mappings', () => {
    const script = baseScript({
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,p1\n' },
        { name: 'other_local', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'token\ntok1\n' },
        linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'shared_creds', ['username']),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' },
        { name: 'password', type: 'file', data_source: 'users', column: 'password', same_line_as: 'username' },
        { name: 'token', type: 'file', data_source: 'other_local', column: 'token', same_line_as: 'username' },
        { name: 'inline_override', type: 'file', data_source: 'users', column: 'username', values: ['a', 'b'], same_line_as: 'username' },
      ],
    })
    const plan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['username'])
    // Both `token` (cross-table) and `inline_override` (uses inline values, not dataset) detach on all-switch.
    expect(plan.detachedSameLineOnAllSwitch.map(item => item.parameterName)).toEqual(['token', 'inline_override'])
    expect(plan.siblingParameters.map(item => item.name)).toEqual(['password'])
    expect(formatColumnMappingSummary(plan.columnMappings[0])).toBe('username → username')
    expect(formatColumnMappingSummary(plan.columnMappings[1])).toBe('password → username (fallback — column not found)')

    const caseMatchedPlan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['USERNAME'])
    expect(formatColumnMappingSummary(caseMatchedPlan.columnMappings[0])).toBe('username → USERNAME (auto-matched)')

    const unknownColsPlan = analyzeParameterTableSwitch(script, 0, 'shared_creds', [])
    expect(formatColumnMappingSummary(unknownColsPlan.columnMappings[0])).toBe('username → username (target columns unknown)')

    const incompleteScanPlan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['username'], { columnsComplete: false })
    expect(formatColumnMappingSummary(incompleteScanPlan.columnMappings[1])).toBe('password → password (target columns unknown)')
    expect(incompleteScanPlan.columnMappings[1]?.nextColumn).toBe('password')

    const incompleteExactWinsPlan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['USERNAME', 'username'], { columnsComplete: false })
    expect(formatColumnMappingSummary(incompleteExactWinsPlan.columnMappings[0])).toBe('username → username')

    const incompleteCaseOnlyPlan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['USERNAME'], { columnsComplete: false })
    expect(formatColumnMappingSummary(incompleteCaseOnlyPlan.columnMappings[0])).toBe('username → username (target columns unknown)')

    const emptyPlan = analyzeParameterTableSwitch(script, 0, '', [])
    expect(formatColumnMappingSummary(emptyPlan.columnMappings[0])).toBe('no matching column (select one after switching)')

    const allApplied = applyParameterTableSwitch(script, plan, { scope: 'all', removeUnusedSource: true })
    expect(allApplied.detachedNames).toEqual(['token', 'inline_override'])
    expect(allApplied.script.parameters?.[1]?.same_line_as).toBe('username')
    expect(allApplied.script.parameters?.[2]?.same_line_as).toBeUndefined()
    expect(allApplied.script.parameters?.[2]?.selection).toBe('sequential')
    expect(allApplied.script.parameters?.[3]?.same_line_as).toBeUndefined()
    expect(allApplied.script.parameters?.[3]?.selection).toBe('sequential')
  })

  it('preserves same_line_as when moving to another alias that links the same pool_id', () => {
    const script = baseScript({
      data_sources: [
        linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'creds_primary', ['username', 'password']),
        linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'creds_alias', ['username', 'password']),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'creds_primary', column: 'username', selection: 'sequential' },
        { name: 'password', type: 'file', data_source: 'creds_primary', column: 'password', same_line_as: 'username' },
      ],
    })
    const plan = analyzeParameterTableSwitch(script, 1, 'creds_alias', ['username', 'password'])
    expect(plan.sameUnderlyingTable).toBe(true)
    expect(plan.detachedSameLineOnSingleSwitch).toEqual([])
    const result = applyParameterTableSwitch(script, plan, { scope: 'single', removeUnusedSource: false })
    expect(result.detachedNames).toEqual([])
    expect(result.script.parameters?.[1]?.same_line_as).toBe('username')
  })
})
