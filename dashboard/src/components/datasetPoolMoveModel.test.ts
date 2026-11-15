import { describe, expect, it } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import { datasetHasForEachConsumer, datasetPoolCSV, datasetPoolMoveBlocker } from './datasetPoolMoveModel'

function baseScript(dataSources: ScriptDefinition['data_sources'], parameters: ScriptDefinition['parameters'] = []): ScriptDefinition {
  return {
    name: 'Pool move test',
    version: '1',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    data_sources: dataSources,
    parameters,
    actions: [{ name: 'Call', type: 'request', method: 'GET', target: '/users' }],
  }
}

describe('datasetPoolMoveModel', () => {
  it('refuses non-delimited sources, external data, bound parameters, odd columns, and empty data', () => {
    const jsonl = baseScript([{ name: 'users', type: 'jsonl', strategy: 'sequential', first_row_header: false, inline_data: '{"id":1}\n' }])
    expect(datasetPoolMoveBlocker(jsonl, 0)).toMatch(/^Only CSV and DAT/)

    const external = baseScript([{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, path: '/data/users.csv' }])
    expect(datasetPoolMoveBlocker(external, 0)).toMatch(/^This dataset's rows are not stored in the script/)

    const parameterBound = baseScript(
      [{ name: 'Users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n2\n' }],
      [{ name: 'user', type: 'file', data_source: 'users', column: 'id' }],
    )
    expect(datasetPoolMoveBlocker(parameterBound, 0)).toMatch(/^1 parameter reads this dataset/)

    const badColumns = baseScript([
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'bad col,ok\n1,2\n' },
    ])
    expect(datasetPoolMoveBlocker(badColumns, 0)).toMatch(/^Rename the columns first:/)

    const duplicateColumns = baseScript([
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id,id\n1,2\n' },
    ])
    expect(datasetPoolMoveBlocker(duplicateColumns, 0)).toMatch(/^Rename the columns first:/)

    const noRows = baseScript([
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id,email\n' },
    ])
    expect(datasetPoolMoveBlocker(noRows, 0)).toMatch(/^Add at least one row/)

    const clean = baseScript([
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id,email\n1,a@example.test\n2,b@example.test\n' },
    ])
    expect(datasetPoolMoveBlocker(clean, 0)).toBe('')
  })

  it('writes a comma CSV with a header whatever the dataset delimiter', () => {
    const result = datasetPoolCSV({
      name: 'users',
      type: 'dat',
      strategy: 'sequential',
      delimiter: 'tab',
      first_row_header: true,
      inline_data: 'id\tname\n1\tA, B\n',
    })
    expect(result).toEqual({
      columns: ['id', 'name'],
      csv: 'id,name\r\n1,"A, B"\r\n',
      rows: 1,
    })
  })

  it('blocks moving while raw data edits remain unreviewed', () => {
    const clean = baseScript([
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id,email\n1,a@example.test\n' },
    ])
    expect(datasetPoolMoveBlocker(clean, 0, { hasUnreviewedRawChanges: true })).toMatch(
      /^Apply or discard raw data edits/,
    )
    expect(datasetPoolMoveBlocker(clean, 0, { hasUnreviewedRawChanges: false })).toBe('')
  })

  it('detects for_each consumers case-insensitively across top-level and nested control blocks', () => {
    const scriptWithNestedForEach: ScriptDefinition = {
      ...baseScript([
        { name: 'Orders', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n' },
      ]),
      init: [
        {
          name: 'Parallel',
          type: 'control_parallel',
          target: '',
          control: {
            branches: [
              {
                name: 'Branch 1',
                steps: [
                  {
                    name: 'Switch',
                    type: 'control_switch',
                    target: '',
                    control: {
                      cases: [
                        {
                          condition: { expr: 'true' },
                          steps: [{ name: 'ForEach', type: 'control_loop', target: '', control: { for_each: { source: 'orders' }, steps: [] } }],
                        },
                      ],
                    },
                  },
                ],
              },
            ],
          },
        },
      ],
    }
    expect(datasetHasForEachConsumer(scriptWithNestedForEach, 'Orders')).toBe(true)
    expect(datasetHasForEachConsumer(scriptWithNestedForEach, 'other')).toBe(false)

    const elseBranchScript: ScriptDefinition = {
      ...baseScript([]),
      teardown: [
        {
          name: 'If',
          type: 'control_if',
          target: '',
          control: {
            steps: [],
            else: [{ name: 'ElseForEach', type: 'control_loop', target: '', control: { for_each: { source: 'TeardownRows' }, steps: [] } }],
          },
        },
      ],
    }
    expect(datasetHasForEachConsumer(elseBranchScript, 'teardownrows')).toBe(true)
  })
})
