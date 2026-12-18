import { describe, expect, it } from 'vitest'
import type { ScriptDefinition, ScriptDataSource } from '../types/scripts'
import { EMPTY_SCRIPT, parseInlineData } from './scriptEditorUtils'
import { linkedDatasetFor } from './linkedDatasetModel'
import {
  applyFocusedParameterDataEdit,
  autoParamsSourceName,
  buildMergedParameterSourceScript,
  customDelimiterError,
  dataSourceRowMatchesFilter,
  effectiveParameterUpdate,
  focusedRawWidthWarning,
  formatDataSourceColumnLabel,
  formatDataSourceDelimiterLabel,
  getDataSourceDelimiterChoice,
  getDataSourceDelimiterValue,
  getExactParameterDataColumnIndexes,
  getParameterDataColumnIndexes,
  getSameLineParameterOptions,
  getSameLineParameterSelectOptions,
  mergeFocusedParameterData,
  parseFirstDataSourceValue,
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
    expect(getParameterDataColumnIndexes({ name: 'x', type: 'file', column: 'wrong_col' }, ['username'])).toEqual([])
    expect(getParameterDataColumnIndexes({ name: 'x', type: 'file', column: '' }, ['username'])).toEqual([])
    expect(getExactParameterDataColumnIndexes({ name: 'x', type: 'file', column: 'USERNAME' }, ['username'])).toEqual([])
    expect(getExactParameterDataColumnIndexes({ name: 'x', type: 'file', column: ' username ' }, ['username'])).toEqual([0])
    expect(stringifyFocusedParameterData(dataSource, parsed, focusedColumns)).toBe('password\nold\nsecret')
    expect(mergeFocusedParameterData(dataSource, parsed, focusedColumns, 'credential\nnew\nchanged\nextra')).toBe(
      'username,credential,role\nalice,new,admin\nbob,changed,viewer\n,extra,',
    )
    const updatedSource = applyFocusedParameterDataEdit(dataSource, parsed, focusedColumns, 'credential\nnew\nchanged\nextra')
    expect(updatedSource.column_row_counts).toEqual({ username: 2, credential: 3, role: 2 })
    expect(stringifyFocusedParameterData(updatedSource, {
      columns: ['username', 'credential', 'role'],
      rows: [['alice', 'new', 'admin'], ['bob', 'changed', 'viewer'], ['', 'extra', '']],
    }, [0])).toBe('username\nalice\nbob')

    // Auto-delimited CSV and headerless multi-column .dat keep the parent delimiter
    // when focused Raw text introduces tabs rather than re-sniffing and truncating.
    const autoCsv = source({ delimiter: 'auto', inline_data: 'username,region\nalice,US\nbob,CA' })
    const autoEdited = applyFocusedParameterDataEdit(
      autoCsv,
      { columns: ['username', 'region'], rows: [['alice', 'US'], ['bob', 'CA']] },
      [1],
      'region\nUS\tEAST\nCA\tWEST',
    )
    expect(parseInlineData(autoEdited).rows).toEqual([
      ['alice', 'US\tEAST'],
      ['bob', 'CA\tWEST'],
    ])

    const headerlessDat = source({
      type: 'dat',
      delimiter: '',
      first_row_header: false,
      columns: ['user', 'region'],
      inline_data: 'u1,US\nu2,CA',
    })
    const datEdited = applyFocusedParameterDataEdit(
      headerlessDat,
      { columns: ['user', 'region'], rows: [['u1', 'US'], ['u2', 'CA']] },
      [1],
      'US\t1\nCA\t2',
    )
    expect(parseInlineData(datEdited).rows).toEqual([
      ['u1', 'US\t1'],
      ['u2', 'CA\t2'],
    ])

    // Clearing the focused Raw textarea on a headered dataset preserves the existing header name and sets count to 0.
    const clearedFocused = applyFocusedParameterDataEdit(
      autoCsv,
      { columns: ['username', 'region'], rows: [['alice', 'US'], ['bob', 'CA']] },
      [1],
      '',
    )
    expect(parseInlineData(clearedFocused).columns).toEqual(['username', 'region'])
    expect(clearedFocused.column_row_counts).toEqual({ username: 2, region: 0 })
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
    expect(result?.script.data_sources?.[1].column_row_counts).toBeUndefined()
    expect(result?.script.data_sources?.[1].path).toBe('')
    expect(result?.script.parameters).toEqual([
      expect.objectContaining({ name: 'username', data_source: 'merged_parameters', column: 'username' }),
      expect.objectContaining({ name: 'password', data_source: 'merged_parameters', column: 'password' }),
      expect.objectContaining({ name: 'account', data_source: 'accounts', column: 'id' }),
    ])
  })

  it('combines sources of different row counts without truncating longer files and preserves per-column row counts', () => {
    const unequal: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'users', inline_data: 'username\nalice\nbob\ncarol\ndave' }),
        source({ name: 'regions', inline_data: 'region\nUS\nCA' }),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username' },
        { name: 'region', type: 'file', data_source: 'regions', column: 'region' },
      ],
    }
    expect(summarizeParameterSourceMerge(unequal)).toEqual({ canMerge: true, parameterCount: 2, sourceCount: 2 })
    const merged = buildMergedParameterSourceScript(unequal)
    expect(merged).toMatchObject({
      canMerge: true,
      columnRowCounts: { username: 4, region: 2 },
      mergedSourceName: 'merged_parameters',
      parameterCount: 2,
      rowCount: 4,
      sourceCount: 2,
    })
    expect(merged?.script.data_sources?.[0].inline_data).toBe('username,region\nalice,US\nbob,CA\ncarol,\ndave,')
    expect(merged?.script.data_sources?.[0].column_row_counts).toEqual({ username: 4, region: 2 })

    // Re-merging an already-jagged merged dataset with a third file preserves every column's exact row count.
    const withThird: ScriptDefinition = {
      ...merged!.script,
      data_sources: [
        ...(merged!.script.data_sources || []),
        source({ name: 'tiers', inline_data: 'tier\ngold\nsilver\nbronze\nplatinum\ndiamond' }),
      ],
      parameters: [
        ...(merged!.script.parameters || []),
        { name: 'tier', type: 'file', data_source: 'tiers', column: 'tier' },
      ],
    }
    const mergedAgain = buildMergedParameterSourceScript(withThird)
    expect(mergedAgain?.rowCount).toBe(5)
    expect(mergedAgain?.script.data_sources?.[0].column_row_counts).toEqual({
      username: 4,
      region: 2,
      tier: 5,
    })
    expect(mergedAgain?.script.data_sources?.[0].inline_data).toBe(
      'username,region,tier\nalice,US,gold\nbob,CA,silver\ncarol,,bronze\ndave,,platinum\n,,diamond',
    )
  })

  it('refuses merges that would orphan direct data-source, var, for_each, or external file references', () => {
    const base: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'users', inline_data: 'username\nalice\nbob' }),
        source({ name: 'regions', inline_data: 'region\nUS\nCA' }),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username' },
        { name: 'region', type: 'file', data_source: 'regions', column: 'region' },
      ],
    }

    const directReference: ScriptDefinition = {
      ...base,
      actions: [{ name: 'lookup', type: 'GET', target: '/{{data.regions.region}}' }],
    }
    expect(summarizeParameterSourceMerge(directReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(directReference)).toBeNull()

    const parameterTemplateReference: ScriptDefinition = {
      ...base,
      parameters: [
        ...(base.parameters || []),
        { name: 'inline', type: 'list', values: ['{{data.users.username}}'] },
      ],
    }
    expect(summarizeParameterSourceMerge(parameterTemplateReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(parameterTemplateReference)).toBeNull()

    const parameterVarReference: ScriptDefinition = {
      ...base,
      parameters: [
        ...(base.parameters || []),
        { name: 'prefixed', type: 'list', values: ['{{var.regions.region}}'] },
      ],
    }
    expect(summarizeParameterSourceMerge(parameterVarReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(parameterVarReference)).toBeNull()

    const paddedSourceReference: ScriptDefinition = {
      ...base,
      data_sources: [
        source({ name: ' users ', inline_data: 'username\nalice\nbob' }),
        source({ name: 'regions', inline_data: 'region\nUS\nCA' }),
      ],
      actions: [{ name: 'lookup', type: 'GET', target: '/{{data.users.username}}' }],
    }
    expect(summarizeParameterSourceMerge(paddedSourceReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(paddedSourceReference)).toBeNull()

    for (const spacedTemplate of ['/{{data. users.username}}', '/{{var. regions.region}}']) {
      const postDotWhitespaceReference: ScriptDefinition = {
        ...base,
        actions: [{ name: 'lookup', type: 'GET', target: spacedTemplate }],
      }
      expect(summarizeParameterSourceMerge(postDotWhitespaceReference).canMerge).toBe(false)
      expect(buildMergedParameterSourceScript(postDotWhitespaceReference)).toBeNull()
    }

    for (const celExpr of [
      'data.regions.region == "US"',
      'var.regions.region == "US"',
      'vars.users.username == "alice"',
      'data["regions"]["region"] == "US"',
      "var['users']['username'] == 'alice'",
      '"regions" in data',
      'data.exists(k, k == "regions")',
      'var.exists_one(k, k == "users")',
      'data.size() > 1',
      "// don't merge\ndata.regions.region == 'US'",
    ]) {
      const celIfReference: ScriptDefinition = {
        ...base,
        actions: [{ name: 'branch', type: 'control_if', target: '', control: { condition: { expr: celExpr }, steps: [] } }],
      }
      expect(summarizeParameterSourceMerge(celIfReference).canMerge).toBe(false)
      expect(buildMergedParameterSourceScript(celIfReference)).toBeNull()
    }

    const dottedSourceCelReference: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'users.dat', inline_data: 'username\nalice\nbob' }),
        source({ name: 'Regions.dat', inline_data: 'Region\nUS\nCA' }),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users.dat', column: 'username' },
        { name: 'region', type: 'file', data_source: 'Regions.dat', column: 'Region' },
      ],
      actions: [{
        name: 'dotted-check',
        type: 'control_if',
        target: '',
        control: { condition: { expr: 'data.Regions["dat.Region"] == "US"' }, steps: [] },
      }],
    }
    expect(summarizeParameterSourceMerge(dottedSourceCelReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(dottedSourceCelReference)).toBeNull()

    const nestedSwitchAndLoopCelReference: ScriptDefinition = {
      ...base,
      data_sources: [
        ...(base.data_sources || []),
        source({ name: 'items', inline_data: 'sku\nA1' }),
      ],
      actions: [{
        name: 'outer',
        type: 'control_if',
        target: '',
        control: {
          condition: { expr: 'var.status == "200" && data.items.data == "ok"' },
          steps: [],
          else: [{
            name: 'switch',
            type: 'control_switch',
            target: '',
            control: {
              cases: [{ condition: { expr: 'data["regions"]["region"] == "CA"' }, steps: [] }],
              default: [],
            },
          }],
        },
      }],
    }
    expect(summarizeParameterSourceMerge(nestedSwitchAndLoopCelReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(nestedSwitchAndLoopCelReference)).toBeNull()

    const unrelatedCelCondition: ScriptDefinition = {
      ...base,
      data_sources: [
        ...(base.data_sources || []),
        source({ name: 'items', inline_data: 'data\nok' }),
      ],
      actions: [{
        name: 'guard',
        type: 'control_if',
        target: '',
        control: {
          condition: { expr: 'var.status == "200" && var.url != "https://example.test/a" && data.items.data == "ok" && env.STAGE != "data.regions.region"' },
          steps: [],
        },
      }],
    }
    expect(summarizeParameterSourceMerge(unrelatedCelCondition)).toEqual({ canMerge: true, parameterCount: 2, sourceCount: 2 })

    const base64BodyReference: ScriptDefinition = {
      ...base,
      actions: [{ name: 'post', type: 'POST', target: '/submit', body_encoding: 'base64', body: btoa('{"region":"{{data.regions.region}}"}') }],
    }
    expect(summarizeParameterSourceMerge(base64BodyReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(base64BodyReference)).toBeNull()

    const utf8Base64BodyReference: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'café', inline_data: 'user\nada\ngrace' }),
        source({ name: 'regions', inline_data: 'region\nUS\nCA' }),
      ],
      parameters: [
        { name: 'user', type: 'file', data_source: 'café', column: 'user' },
        { name: 'region', type: 'file', data_source: 'regions', column: 'region' },
      ],
      actions: [{
        name: 'post-utf8',
        type: 'POST',
        target: '/submit',
        body_encoding: 'base64',
        body: 'eyJ1Ijoie3tkYXRhLmNhZsOpLnVzZXJ9fSJ9',
      }],
    }
    expect(summarizeParameterSourceMerge(utf8Base64BodyReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(utf8Base64BodyReference)).toBeNull()

    const forEachReference: ScriptDefinition = {
      ...base,
      actions: [{ name: 'loop', type: 'control_loop', target: '', control: { for_each: { source: 'regions', var: 'r' }, steps: [] } }],
    }
    expect(summarizeParameterSourceMerge(forEachReference).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(forEachReference)).toBeNull()

    const externalWithoutInline: ScriptDefinition = {
      ...base,
      data_sources: [
        source({ name: 'users', path: '/data/users.csv', inline_data: '' }),
        source({ name: 'regions', inline_data: 'region\nUS' }),
      ],
    }
    expect(summarizeParameterSourceMerge(externalWithoutInline).canMerge).toBe(false)
    expect(buildMergedParameterSourceScript(externalWithoutInline)).toBeNull()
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

    // Non-matching, empty, or case-mismatched columns on 1-column sources must not be treated as lossless merges.
    for (const badCol of ['wrong_col', '', 'USERNAME']) {
      const brokenSingleCol: ScriptDefinition = {
        ...EMPTY_SCRIPT,
        data_sources: [
          source({ name: 'users', inline_data: 'username\nalice\nbob' }),
          source({ name: 'regions', inline_data: 'region\nUS\nCA' }),
        ],
        parameters: [
          { name: 'username', type: 'file', data_source: 'users', column: badCol },
          { name: 'region', type: 'file', data_source: 'regions', column: 'region' },
        ],
      }
      expect(summarizeParameterSourceMerge(brokenSingleCol).canMerge).toBe(false)
      expect(buildMergedParameterSourceScript(brokenSingleCol)).toBeNull()
    }

    // Non-delimited types (jsonl, file) whose name or path ends in .csv/.dat must not be merged as CSVs.
    for (const nonDelimitedType of ['jsonl', 'file'] as const) {
      const nonDelimitedNamedCsv: ScriptDefinition = {
        ...EMPTY_SCRIPT,
        data_sources: [
          source({ name: 'users', inline_data: 'username\nalice\nbob' }),
          source({ name: 'events.csv', path: 'events.csv', type: nonDelimitedType, columns: ['id'], inline_data: '{"id":"e1"}\n{"id":"e2"}' }),
        ],
        parameters: [
          { name: 'username', type: 'file', data_source: 'users', column: 'username' },
          { name: 'event_id', type: 'file', data_source: 'events.csv', column: 'id' },
        ],
      }
      expect(summarizeParameterSourceMerge(nonDelimitedNamedCsv).canMerge).toBe(false)
      expect(buildMergedParameterSourceScript(nonDelimitedNamedCsv)).toBeNull()
    }

    // Inline delimited sources with omitted/empty type and suffix-free names remain merge-eligible.
    const defaultTypeInline: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'users', type: '', inline_data: 'username\nalice\nbob\ncarol' }),
        source({ name: 'regions', type: '', inline_data: 'region\nUS' }),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username' },
        { name: 'region', type: 'file', data_source: 'regions', column: 'region' },
      ],
    }
    expect(summarizeParameterSourceMerge(defaultTypeInline)).toEqual({ canMerge: true, parameterCount: 2, sourceCount: 2 })
    const mergedDefaultType = buildMergedParameterSourceScript(defaultTypeInline)
    expect(mergedDefaultType?.script.data_sources?.[0]?.column_row_counts).toEqual({ username: 3, region: 1 })
  })

  it('rejects blank and duplicate sibling column headers in focused raw mode', () => {
    const ds = source({
      name: 'merged_parameters',
      inline_data: 'username,region\nu1,US\nu2,CA',
    })
    expect(focusedRawWidthWarning(ds, 1, '', ['username', 'region'], [0])).toBe('')
    expect(focusedRawWidthWarning(ds, 1, '\n', ['username', 'region'], [0])).toBe('')
    expect(focusedRawWidthWarning(ds, 1, '   ', ['username', 'region'], [0])).toBe('Focused raw header cannot be blank.')
    expect(focusedRawWidthWarning(ds, 1, ' \n', ['username', 'region'], [0])).toBe('Focused raw header cannot be blank.')
    expect(focusedRawWidthWarning(ds, 1, '   \nu1\n', ['username', 'region'], [0])).toBe('Focused raw header cannot be blank.')
    expect(focusedRawWidthWarning(ds, 1, '""\nu1\n', ['username', 'region'], [0])).toBe('Focused raw header cannot be blank.')
    const tabDs = source({ name: 'tab_params', type: 'dat', delimiter: 'tab', inline_data: 'username\tregion\nu1\tUS' })
    expect(focusedRawWidthWarning(tabDs, 1, ' \t ', ['username', 'region'], [0])).toContain('Focused raw view edits 1 column, but line 1 has 2 values.')
    expect(focusedRawWidthWarning(ds, 2, 'username,\nu1,US\n', ['username', 'region'], [0, 1])).toBe('Focused raw header cannot be blank.')
    expect(focusedRawWidthWarning(ds, 1, 'Region\nu1\n', ['username', 'region'], [0])).toBe('Focused raw header "Region" duplicates an existing column in this dataset.')
    expect(focusedRawWidthWarning(ds, 1, 'login_id\nu1\n', ['username', 'region'], [0])).toBe('')

    // Headerless datasets allow whitespace-only data cells while still enforcing column width and preserving configured columns.
    const headerlessDs = source({
      name: 'headerless_params',
      first_row_header: false,
      columns: ['username', 'region'],
      inline_data: 'u1,US\nu2,CA',
    })
    expect(focusedRawWidthWarning(headerlessDs, 1, '   ', ['username', 'region'], [0])).toBe('')
    expect(focusedRawWidthWarning(headerlessDs, 1, 'u1,extra\n', ['username', 'region'], [0])).toContain('Focused raw view edits 1 column, but line 1 has 2 values.')
    const headerlessEdited = applyFocusedParameterDataEdit(headerlessDs, parseInlineData(headerlessDs), [0], 'u1\nu2\nu3')
    expect(headerlessEdited.columns).toEqual(['username', 'region'])
    expect(headerlessEdited.column_row_counts).toEqual({ username: 3, region: 2 })
  })

  it('declines source merging until at least two eligible files are represented and skips values-overridden parameters', () => {
    const script: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [source()],
      parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username' }],
    }

    expect(summarizeParameterSourceMerge(script)).toEqual({ canMerge: false, parameterCount: 1, sourceCount: 1 })
    expect(buildMergedParameterSourceScript(script)).toBeNull()

    const overriddenByInlineValues: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'users', inline_data: 'username\nalice\nbob' }),
        source({ name: 'regions', inline_data: 'region\nUS\nCA' }),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username' },
        { name: 'region', type: 'file', values: ['OVERRIDE_REGION'], data_source: 'regions', column: 'region' },
      ],
    }
    expect(summarizeParameterSourceMerge(overriddenByInlineValues)).toEqual({ canMerge: false, parameterCount: 1, sourceCount: 1 })
    expect(buildMergedParameterSourceScript(overriddenByInlineValues)).toBeNull()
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

  it('normalizes parameter types and excludes Values-overridden parameters in getSameLineParameterOptions', () => {
    const parameters = [
      { name: 'user', type: ' File ', data_source: 'users', column: 'username' },
      { name: 'role', type: '', data_source: 'USERS', column: 'role' },
      { name: 'overridden', type: 'file', values: ['inline'], data_source: 'users', column: 'username' },
      { name: 'seq', type: 'counter', data_source: 'users', column: 'username' },
    ]
    expect(getSameLineParameterOptions(parameters, 0)).toEqual([
      { label: 'role (role)', value: 'role' },
    ])
    expect(getSameLineParameterOptions(parameters, 2)).toEqual([])
  })

  it('includes sibling aliases pointing to the same data pool and prevents same_line_as cycles', () => {
    const dataSources = [
      linkedDatasetFor({ id: 'pool-1', name: 'Creds' }, 'creds_a', ['user', 'pass']),
      linkedDatasetFor({ id: 'pool-1', name: 'Creds' }, 'creds_b', ['user', 'pass']),
      linkedDatasetFor({ id: 'pool-2', name: 'Other' }, 'other', ['x']),
    ]
    const parameters = [
      { name: 'user', type: 'file', data_source: 'creds_a', column: 'user' },
      { name: 'pass', type: 'file', data_source: 'creds_b', column: 'pass', same_line_as: 'user' },
      { name: 'token', type: 'file', data_source: 'creds_a', column: 'token', same_line_as: 'pass' },
      { name: 'extra', type: 'file', data_source: 'creds_b', column: 'extra' },
      { name: 'other', type: 'file', data_source: 'other', column: 'x' },
    ]
    // `user` cannot follow `pass` or `token` (would create a cycle), nor `other` (different pool).
    expect(getSameLineParameterOptions(parameters, 0, dataSources)).toEqual([
      { label: 'extra (extra)', value: 'extra' },
    ])
    // `extra` can follow `user`, `pass`, and `token` (same pool across two aliases).
    expect(getSameLineParameterOptions(parameters, 3, dataSources)).toEqual([
      { label: 'user (user)', value: 'user' },
      { label: 'pass (pass)', value: 'pass' },
      { label: 'token (token)', value: 'token' },
    ])

    // Project live tables match by project_table_id, while run-scoped live tables do not.
    const liveDataSources = [
      { name: 'lt_a', type: 'live_table', strategy: 'sequential', first_row_header: false, live_table: { scope: 'project', project_table_id: 'tbl-1' } },
      { name: 'lt_b', type: 'live_table', strategy: 'sequential', first_row_header: false, live_table: { scope: 'project', project_table_id: 'tbl-1' } },
      { name: 'lt_run_a', type: 'live_table', strategy: 'sequential', first_row_header: false, live_table: { scope: 'run' } },
      { name: 'lt_run_b', type: 'live_table', strategy: 'sequential', first_row_header: false, live_table: { scope: 'run' } },
    ]
    const liveParams = [
      { name: 'p1', type: 'file', data_source: 'lt_a', column: 'a' },
      { name: 'p2', type: 'file', data_source: 'lt_b', column: 'b' },
      { name: 'r1', type: 'file', data_source: 'lt_run_a', column: 'a' },
      { name: 'r2', type: 'file', data_source: 'lt_run_b', column: 'b' },
    ]
    expect(getSameLineParameterOptions(liveParams, 0, liveDataSources)).toEqual([
      { label: 'p2 (b)', value: 'p2' },
    ])
    expect(getSameLineParameterOptions(liveParams, 2, liveDataSources)).toEqual([])

    // Select-options matching is case-insensitive so `'Username'` does not render as `(unmatched)`.
    const mixedCaseOptions = getSameLineParameterOptions(
      [
        { name: 'username', type: 'file', data_source: 'creds_a', column: 'username' },
        { name: 'password', type: 'file', data_source: 'creds_b', column: 'password', same_line_as: 'Username' },
      ],
      1,
      dataSources,
    )
    expect(
      getSameLineParameterSelectOptions(
        { name: 'password', type: 'file', data_source: 'creds_b', column: 'password', same_line_as: 'Username' },
        mixedCaseOptions,
      ),
    ).toEqual([{ label: 'username (username)', value: 'username' }])
  })

  it('normalizes padded or mixed-case source strategy when merging parameter sources', () => {
    const paddedStrategyScript: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({ name: 'users', strategy: ' Sequential ', inline_data: 'username\nalice\nbob' }),
        source({ name: 'regions', strategy: 'sequential', inline_data: 'region\nUS' }),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username' },
        { name: 'region', type: 'file', data_source: 'regions', column: 'region' },
      ],
    }
    const merged = buildMergedParameterSourceScript(paddedStrategyScript)
    expect(merged?.script.data_sources?.[0].strategy).toBe('sequential')
    expect(merged?.script.data_sources?.[0].column_row_counts).toEqual({ username: 2, region: 1 })
  })

  it('resolves parseFirstDataSourceValue accurately when start_row exceeds 512 rows', () => {
    const bodyLines = Array.from({ length: 600 }, (_, i) => `row_${i + 1}`).join('\n')
    const largeScript: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      data_sources: [
        source({
          name: 'large_ds',
          first_row_header: true,
          inline_data: `val\n${bodyLines}`,
        }),
      ],
      parameters: [],
    }
    expect(parseFirstDataSourceValue(largeScript, {
      name: 'p',
      type: 'file',
      data_source: 'large_ds',
      column: 'val',
      start_row: 550,
    })).toBe('row_550')

    const jaggedLargeScript: ScriptDefinition = {
      ...largeScript,
      data_sources: [
        source({
          name: 'large_ds',
          first_row_header: true,
          inline_data: `val\n${bodyLines}`,
          column_row_counts: { val: 520 },
        }),
      ],
    }
    expect(parseFirstDataSourceValue(jaggedLargeScript, {
      name: 'p',
      type: 'file',
      data_source: 'large_ds',
      column: 'val',
      start_row: 550,
      on_exhaustion: 'wrap',
    })).toBe('row_30')
    expect(parseFirstDataSourceValue(jaggedLargeScript, {
      name: 'p',
      type: 'file',
      data_source: 'large_ds',
      column: 'val',
      start_row: 550,
      on_exhaustion: 'last',
    })).toBe('row_520')
    expect(parseFirstDataSourceValue(jaggedLargeScript, {
      name: 'p',
      type: 'file',
      data_source: 'large_ds',
      column: 'val',
      start_row: 550,
      on_exhaustion: 'empty',
    })).toBe('')
    expect(parseFirstDataSourceValue(jaggedLargeScript, {
      name: 'p',
      type: 'file',
      data_source: 'large_ds',
      column: 'val',
      start_row: 550,
      on_exhaustion: 'error',
    })).toBeUndefined()
  })

  it('resolves effectiveParameterUpdate from the root same_line_as master and guards cycles', () => {
    const eachOccMaster = { name: 'username', type: 'file', data_source: 'users', column: 'username', update: 'each_occurrence' }
    const omittedFollower = { name: 'password', type: 'file', data_source: 'users', column: 'password', same_line_as: 'username' }
    const onceFollower = { name: 'token', type: 'file', data_source: 'users', column: 'token', same_line_as: 'password', update: 'once' }
    expect(effectiveParameterUpdate(omittedFollower, [eachOccMaster, omittedFollower, onceFollower])).toBe('each_occurrence')
    expect(effectiveParameterUpdate(onceFollower, [eachOccMaster, omittedFollower, onceFollower])).toBe('each_occurrence')

    const onceMaster = { name: ' url ', type: 'file', data_source: 'users', column: 'url', update: 'once' }
    const midIter = { name: 'user', type: 'file', data_source: 'users', column: 'user', same_line_as: ' URL ', update: 'each_iteration' }
    const leafIter = { name: 'role', type: 'file', data_source: 'users', column: 'role', same_line_as: 'user', update: 'each_iteration' }
    expect(effectiveParameterUpdate(leafIter, [onceMaster, midIter, leafIter])).toBe('once')

    const selfCycle = { name: 'self', type: 'file', data_source: 'users', column: 'self', same_line_as: ' self ', update: 'once' }
    const rho0 = { name: 'r0', type: 'file', data_source: 'users', column: 'r0', same_line_as: 'r1', update: 'each_occurrence' }
    const rho1 = { name: 'r1', type: 'file', data_source: 'users', column: 'r1', same_line_as: 'r2', update: 'once' }
    const rho2 = { name: 'r2', type: 'file', data_source: 'users', column: 'r2', same_line_as: 'r1', update: 'each_iteration' }
    const cycA = { name: 'a', type: 'file', data_source: 'users', column: 'a', same_line_as: 'b', update: 'once' }
    const cycB = { name: 'b', type: 'file', data_source: 'users', column: 'b', same_line_as: 'a', update: 'each_iteration' }
    const dangling = { name: 'd', type: 'file', data_source: 'users', column: 'd', same_line_as: 'missing', update: 'once' }
    expect(effectiveParameterUpdate(selfCycle, [selfCycle])).toBe('once')
    expect(effectiveParameterUpdate(rho0, [rho0, rho1, rho2])).toBe('each_occurrence')
    expect(effectiveParameterUpdate(cycA, [cycA, cycB])).toBe('once')
    expect(effectiveParameterUpdate(dangling, [dangling])).toBe('once')
  })
})
