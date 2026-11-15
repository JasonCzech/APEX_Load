import { describe, expect, it } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import {
  dataOverrideNames,
  mergeVariablesJson,
  rowsFromVariablesText,
  sessionVariableProblems,
  variablesTextFromRows,
} from './debugSessionVariablesModel'
import type { DataAliasUsage } from './scriptDataUsageModel'
import { DEFAULT_REPLAY_OPTIONS } from './scriptEditorState'
import { parseReplayVariablesText } from './scriptEditorUtils'

describe('debugSessionVariablesModel', () => {
  it('reads and writes the same payload the textarea produced', () => {
    const rows = rowsFromVariablesText('{"token":"abc","n":1}')
    expect(rows?.map(row => row.name)).toEqual(['token', 'n'])
    expect(rows?.map(row => row.value)).toEqual(['abc', '1'])

    const serialized = variablesTextFromRows(rows!)
    expect(parseReplayVariablesText(serialized)).toEqual({ token: 'abc', n: '1' })

    expect(rowsFromVariablesText('{\n  \n}')).toEqual([])
    expect(rowsFromVariablesText('[]')).toBeNull()
    expect(rowsFromVariablesText('{bad')).toBeNull()
    expect(variablesTextFromRows([])).toBe(DEFAULT_REPLAY_OPTIONS.variablesText)
  })

  it('leaves duplicate and unnamed rows out and says why', () => {
    const rows = [
      { id: 1, name: 'a', value: '1' },
      { id: 2, name: 'a', value: '2' },
      { id: 3, name: '', value: 'x' },
      { id: 4, name: '', value: '' },
    ]
    const problems = sessionVariableProblems(rows)
    expect(Object.keys(problems).map(Number)).toEqual([2, 3])
    expect(parseReplayVariablesText(variablesTextFromRows(rows))).toEqual({ a: '1' })
  })

  it('merges a pasted JSON object', () => {
    let next = 10
    const merged = mergeVariablesJson(
      [{ id: 1, name: 'a', value: '1' }],
      '{"a":"9","b":"2"}',
      () => ++next,
    )
    expect(merged).not.toBeNull()
    expect(merged?.imported).toBe(2)
    expect(merged?.rows.map(row => ({ name: row.name, value: row.value }))).toEqual([
      { name: 'a', value: '9' },
      { name: 'b', value: '2' },
    ])
    expect(mergeVariablesJson([], 'plain', () => ++next)).toBeNull()
  })

  it('lists data columns a session can override', () => {
    const script: ScriptDefinition = {
      name: 'Test',
      version: '1.0',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', inline_data: 'email,password\na@b.c,pw\n', first_row_header: true },
        { name: 'logo', type: 'file', path: 'logo.png', strategy: 'sequential', first_row_header: false },
        { name: 'work', type: 'csv', strategy: 'sequential', inline_data: 'job_id\n1\n', first_row_header: true },
      ],
    }
    const usage: DataAliasUsage[] = [
      {
        alias: 'pool',
        columns: ['id'],
        operations: [],
        nativeOperations: [],
        mutates: false,
        kinds: [],
        readsEachIteration: true,
        suppliedByScript: false,
        steps: [],
      },
      {
        alias: 'work',
        columns: ['job_id'],
        operations: ['lease'],
        nativeOperations: [],
        mutates: true,
        kinds: ['native_queue'],
        readsEachIteration: false,
        suppliedByScript: true,
        steps: [],
      },
      {
        alias: 'queue',
        columns: ['item'],
        operations: ['read'],
        nativeOperations: [],
        mutates: false,
        kinds: [],
        readsEachIteration: true,
        suppliedByScript: false,
        steps: [],
      },
    ]
    expect(dataOverrideNames(script, usage)).toEqual([
      'data.users.email',
      'data.users.password',
      'data.pool.id',
    ])
  })

  it('flags data-override collisions between X.Y and data.X.Y and excludes duplicates', () => {
    const rows = [
      { id: 1, name: 'users.email', value: 'first@example.test' },
      { id: 2, name: 'data.users.email', value: 'second@example.test' },
      { id: 3, name: 'Users.email', value: 'third@example.test' },
    ]
    const problems = sessionVariableProblems(rows, ['data.users.email'])
    expect(problems[1]).toBeUndefined()
    expect(problems[2]).toContain('data override')
    expect(problems[3]).toContain('data override')
    expect(parseReplayVariablesText(variablesTextFromRows(rows, ['data.users.email']))).toEqual({
      'users.email': 'first@example.test',
    })

    // Works even without explicit overrideNames when one spelling uses data.<alias>.<col>.
    const untypedProblems = sessionVariableProblems([
      { id: 1, name: 'data.pool.id', value: '1' },
      { id: 2, name: 'pool.id', value: '2' },
    ])
    expect(untypedProblems[1]).toBeUndefined()
    expect(untypedProblems[2]).toContain('data override')

    // Distinct non-data dotted variables whose cases differ do not false-positive.
    expect(sessionVariableProblems([
      { id: 1, name: 'foo.bar', value: '1' },
      { id: 2, name: 'FOO.bar', value: '2' },
    ])).toEqual({})
  })

  it('flags outer-whitespace and whitespace-only variable names consistently without dropping valid siblings', () => {
    const parsed = rowsFromVariablesText('{" token ": "ignored", "token": "real", "   ": ""}')!
    expect(parsed.map(r => r.name)).toEqual([' token ', 'token', '   '])
    const problems = sessionVariableProblems(parsed)
    expect(problems[parsed[0].id]).toContain('leading or trailing spaces')
    expect(problems[parsed[1].id]).toBeUndefined()
    expect(problems[parsed[2].id]).toContain('without a name')
    expect(parseReplayVariablesText(variablesTextFromRows(parsed))).toEqual({ token: 'real' })
  })
})
