import { describe, expect, it } from 'vitest'
import type { ScriptDefinition, ScriptDataSource } from '../types/scripts'
import { EMPTY_SCRIPT } from './scriptEditorUtils'
import { linkedDatasetFor } from './linkedDatasetModel'
import {
  autoParamsSourceName,
  buildMergedParameterSourceScript,
  customDelimiterError,
  dataSourceRowMatchesFilter,
  formatDataSourceColumnLabel,
  formatDataSourceDelimiterLabel,
  getDataSourceDelimiterChoice,
  getDataSourceDelimiterValue,
  getParameterDataColumnIndexes,
  getSameLineParameterOptions,
  mergeFocusedParameterData,
  resolveBuiltinParameterRequest,
  stringifyFocusedParameterData,
  summarizeParameterSourceMerge,
} from './scriptEditorParameterDataModel'

function source(overrides: Partial<ScriptDataSource> = {}): ScriptDataSource {
  return {
    name: 'users',
    type: 'csv',
    strategy: 'sequential',
    delimiter: 'comma',
    first_row_header: true,
    inline_data: 'username,password\nalice,old\nbob,secret',
    ...overrides,
  }
}

describe('script editor parameter data model', () => {
  it('normalizes delimiter controls while retaining auto-detection labels', () => {
    const detectedTab = source({ delimiter: 'auto', inline_data: 'username\tpassword\nalice\tsecret' })

    expect(getDataSourceDelimiterChoice(detectedTab)).toBe('auto')
    expect(formatDataSourceDelimiterLabel(detectedTab)).toBe('Auto: Tab')
    expect(getDataSourceDelimiterValue('tab')).toBe('tab')
    expect(getDataSourceDelimiterValue('comma')).toBe('comma')
    expect(getDataSourceDelimiterValue('auto')).toBe('auto')
    expect(getDataSourceDelimiterChoice(source({ delimiter: ',', inline_data: 'a\tb' }))).toBe('comma')
  })

  it('matches filtered rows and supplies stable labels for unnamed columns', () => {
    expect(dataSourceRowMatchesFilter(['Alice', 'Admin'], 'ali', 'all')).toBe(true)
    expect(dataSourceRowMatchesFilter(['Alice', 'Admin'], 'admin', 1)).toBe(true)
    expect(dataSourceRowMatchesFilter(['Alice', 'Admin'], 'admin', 0)).toBe(false)
    expect(dataSourceRowMatchesFilter(['Alice', 'Admin'], '   ', 0)).toBe(true)
    expect(formatDataSourceColumnLabel('', 2)).toBe('Column 3')
  })

  it('isolates and merges focused raw-column edits without changing sibling columns', () => {
    const dataSource = source({ inline_data: 'username,password,role\nalice,old,admin\nbob,secret,viewer' })
    const parsed = {
      columns: ['username', 'password', 'role'],
      rows: [['alice', 'old', 'admin'], ['bob', 'secret', 'viewer']],
    }
    const focusedColumns = getParameterDataColumnIndexes({ name: 'credential', type: 'file', column: 'PASSWORD' }, parsed.columns)

    expect(focusedColumns).toEqual([1])
    expect(stringifyFocusedParameterData(dataSource, parsed, focusedColumns)).toBe('password\nold\nsecret')
    expect(mergeFocusedParameterData(dataSource, parsed, focusedColumns, 'credential\nnew\nchanged\nextra')).toBe(
      'username,credential,role\nalice,new,admin\nbob,changed,viewer\n,extra,',
    )
  })

  it('offers same-row synchronization only for named data-backed parameters on the same source', () => {
    const parameters = [
      { name: 'username', type: 'file', data_source: 'Users', column: 'username' },
      { name: 'password', type: 'list', data_source: ' users ', column: 'password' },
      { name: 'generated', type: 'uuid', data_source: 'Users' },
      { name: '', type: 'file', data_source: 'Users' },
      { name: 'account', type: 'file', data_source: 'accounts' },
    ]

    expect(getSameLineParameterOptions(parameters, 0)).toEqual([
      { label: 'password (password)', value: 'password' },
    ])
    expect(getSameLineParameterOptions(parameters, 2)).toEqual([])
  })

  it('never merges links to data pools: they hold no rows of their own', () => {
    const script: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        { ...linkedDatasetFor({ id: 'pool-a', name: 'A' }, 'users', ['username']), path: 'users.csv' },
        { ...linkedDatasetFor({ id: 'pool-b', name: 'B' }, 'passwords.csv', ['password']) },
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username' },
        { name: 'password', type: 'file', data_source: 'passwords.csv', column: 'password' },
      ],
    }
    expect(summarizeParameterSourceMerge(script).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(script)).toBeNull()
  })

  it('writes auto-parameterized values into a dataset that is not a link', () => {
    expect(autoParamsSourceName([])).toBe('auto_params')
    expect(autoParamsSourceName([source({ name: 'Auto_Params' })])).toBe('Auto_Params')
    expect(autoParamsSourceName([linkedDatasetFor({ id: 'p', name: 'P' }, 'auto_params', ['x'])])).toBe('auto_params_2')
    expect(autoParamsSourceName([
      linkedDatasetFor({ id: 'p', name: 'P' }, 'auto_params', ['x']),
      source({ name: 'auto_params_2', encoding: 'base64' }),
      source({ name: 'auto_params_3' }),
    ])).toBe('auto_params_3')
  })

  it('merges eligible parameter sources and rewires only their mapped parameters', () => {
    const script: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'users', inline_data: 'username\nalice\nbob' }),
        source({ name: 'passwords', path: 'passwords.csv', inline_data: 'password\nsecret\nhunter2' }),
        source({ name: 'accounts', type: 'json', inline_data: '' }),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username' },
        { name: 'password', type: 'file', data_source: 'passwords', column: 'password' },
        { name: 'account', type: 'file', data_source: 'accounts', column: 'id' },
      ],
    }

    expect(summarizeParameterSourceMerge(script)).toEqual({ canMerge: true, parameterCount: 2, sourceCount: 2 })

    const result = buildMergedParameterSourceScript(script)
    expect(result).toMatchObject({
      mergedSourceIndex: 1,
      mergedSourceName: 'merged_parameters',
      parameterCount: 2,
      rowCount: 2,
      sourceCount: 2,
    })
    expect(result?.script.data_sources?.map(item => item.name)).toEqual(['accounts', 'merged_parameters'])
    expect(result?.script.data_sources?.[1].inline_data).toBe('username,password\nalice,secret\nbob,hunter2')
    expect(result?.script.parameters).toEqual([
      expect.objectContaining({ name: 'username', data_source: 'merged_parameters', column: 'username' }),
      expect.objectContaining({ name: 'password', data_source: 'merged_parameters', column: 'password' }),
      expect.objectContaining({ name: 'account', data_source: 'accounts', column: 'id' }),
    ])
  })

  it('refuses merges that would pad rows or orphan direct data-source references', () => {
    const base: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'users', inline_data: 'username\nalice\nbob' }),
        source({ name: 'regions', inline_data: 'region\nUS' }),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username' },
        { name: 'region', type: 'file', data_source: 'regions', column: 'region' },
      ],
    }
    expect(summarizeParameterSourceMerge(base).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(base)).toBeNull()

    const directReference = {
      ...base,
      data_sources: base.data_sources?.map(source => ({
        ...source,
        inline_data: source.name === 'regions' ? 'region\nUS\nCA' : source.inline_data,
      })),
      actions: [{ name: 'lookup', type: 'GET', target: '/{{data.regions.region}}' }],
    }
    expect(summarizeParameterSourceMerge(directReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(directReference)).toBeNull()
  })

  it('refuses merges that would discard unbound columns or combine incompatible source strategies', () => {
    const base: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'users', inline_data: 'username,email\nalice,alice@example.test\nbob,bob@example.test' }),
        source({ name: 'regions', inline_data: 'region\nUS\nCA' }),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username' },
        { name: 'region', type: 'file', data_source: 'regions', column: 'region' },
      ],
    }
    expect(summarizeParameterSourceMerge(base).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(base)).toBeNull()

    const incompatibleStrategies = {
      ...base,
      data_sources: base.data_sources?.map(dataSource => ({
        ...dataSource,
        inline_data: dataSource.name === 'users' ? 'username\nalice\nbob' : dataSource.inline_data,
        strategy: dataSource.name === 'users' ? 'random' : 'sequential',
      })),
    }
    expect(summarizeParameterSourceMerge(incompatibleStrategies).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(incompatibleStrategies)).toBeNull()
  })

  it('declines source merging until at least two eligible files are represented', () => {
    const script: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [source()],
      parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username' }],
    }

    expect(summarizeParameterSourceMerge(script)).toEqual({ canMerge: false, parameterCount: 1, sourceCount: 1 })
    expect(buildMergedParameterSourceScript(script)).toBeNull()
  })
})

describe('resolveBuiltinParameterRequest', () => {
  it('reuses an existing parameter without changing it', () => {
    const parameters = [{ name: 'user', type: 'list', values: ['a'] }]
    const result = resolveBuiltinParameterRequest(parameters, 'user', 'uuid', { type: 'uuid' })
    expect(result).toMatchObject({ reused: true, name: 'user', index: 0, existingType: 'list' })
    expect(result.parameters).toBe(parameters)
    expect(parameters[0]).toEqual({ name: 'user', type: 'list', values: ['a'] })
  })

  it('matches names after sanitizing', () => {
    const parameters = [{ name: 'user', type: 'list', values: ['a'] }]
    const result = resolveBuiltinParameterRequest(parameters, 'User', 'uuid', { type: 'uuid' })
    expect(result.reused).toBe(true)
  })

  it('creates a new built-in parameter for a new name', () => {
    const parameters = [{ name: 'user', type: 'list', values: ['a'] }]
    const result = resolveBuiltinParameterRequest(parameters, 'session', 'counter', { start: 5 })
    expect(result.reused).toBe(false)
    expect(result.index).toBe(1)
    expect(result.parameters[1]).toMatchObject({ name: 'session', type: 'counter', start: 5, step: 1 })
    expect(result.parameters[0]).toEqual({ name: 'user', type: 'list', values: ['a'] })
    expect(parameters).toHaveLength(1)
  })

  it('creates a uuid parameter cleanly without leaking iso8601 format', () => {
    const result = resolveBuiltinParameterRequest([], 'req_id', 'uuid')
    expect(result.reused).toBe(false)
    expect(result.parameters[0]).toMatchObject({ name: 'req_id', type: 'uuid' })
    expect(result.parameters[0].format).toBeUndefined()
  })
})

describe('custom delimiter helpers', () => {
  it('recognizes, formats, and validates custom single-character delimiters', () => {
    const pipe = source({ delimiter: '|', inline_data: 'username|password\nalice|secret' })
    expect(getDataSourceDelimiterChoice(pipe)).toBe('custom')
    expect(formatDataSourceDelimiterLabel(pipe)).toBe('Custom (|)')
    expect(getDataSourceDelimiterValue('custom', ';')).toBe(';')

    expect(customDelimiterError(';')).toBe('')
    expect(customDelimiterError('')).toBe('Enter a single delimiter character.')
    expect(customDelimiterError('   ')).toBe('Enter a single delimiter character.')
    expect(customDelimiterError('||')).toBe('Use a single delimiter character.')
    expect(customDelimiterError(',')).toBe('Use Comma or Tab for that separator.')
    expect(customDelimiterError('\t')).toBe('Use Comma or Tab for that separator.')
    expect(customDelimiterError('\\t')).toBe('Use Comma or Tab for that separator.')
    expect(customDelimiterError('"')).toBe('Quotes and line breaks cannot be used as a delimiter.')
    expect(customDelimiterError('\n')).toBe('Quotes and line breaks cannot be used as a delimiter.')
  })
})
