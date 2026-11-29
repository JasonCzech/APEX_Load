import { describe, expect, it } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import {
  compatibilityLabel,
  dataPoolColumns,
  datasetNameForPool,
  datasetReadColumns,
  isLinkedDataset,
  linkCompatibility,
  linkedDatasetFor,
  linkedDatasetState,
  linkedDatasetSubtitle,
  linkNameProblem,
  linkedSourceColumns,
  linkRefresh,
  linkRunReadColumns,
  readColumnStatuses,
  readColumnStatusLabel,
  linkColumnProblems,
  linkPickerVerdict,
  refusedReadColumns,
  runColumnFacts,
  type RunColumnFacts,
} from './linkedDatasetModel'

const pool = { id: 'pool-1', name: 'Customer accounts', created_at: '', updated_at: '' }

const script = (patch: Partial<ScriptDefinition> = {}): ScriptDefinition => ({
  name: 's', version: '1', protocol: 'http', config: { base_url: 'https://example.test' } as ScriptDefinition['config'],
  actions: [{ name: 'a', type: 'request', method: 'GET', target: '/{{data.users.email}}/{{data.users.Email}}' } as ScriptDefinition['actions'][number]],
  ...patch,
})

describe('linkedDatasetModel', () => {
  it('builds a link that holds no rows', () => {
    const link = linkedDatasetFor(pool, 'users', ['email', 'id'], 'random')
    expect(link).toMatchObject({ name: 'users', type: 'data_pool', pool_id: 'pool-1', pool_name: 'Customer accounts', strategy: 'random', columns: ['email', 'id'] })
    expect(link.inline_data).toBeUndefined()
    expect(isLinkedDataset(link)).toBe(true)
    expect(isLinkedDataset({ type: 'csv' })).toBe(false)
  })

  it('names a new dataset after the data pool, never reusing a name', () => {
    expect(datasetNameForPool(script(), 'Customer accounts')).toBe('customer_accounts')
    expect(datasetNameForPool(script({ data_sources: [{ name: 'customer_accounts', type: 'csv', strategy: 'sequential', first_row_header: true }] }), 'Customer accounts')).toBe('customer_accounts_2')
    expect(linkNameProblem(script({ data_sources: [{ name: 'Users', type: 'csv', strategy: 'sequential', first_row_header: true }] }), 'users')).toContain('already has a dataset')
    expect(linkNameProblem(script(), 'two words')).toContain('letters, digits')
    expect(linkNameProblem(script(), 'users')).toBe('')
  })

  it('lists every column the script reads from a name, in steps and parameters, as spelled', () => {
    const withParameter = script({ parameters: [{ name: 'who', type: 'file', data_source: 'USERS', column: 'id' } as NonNullable<ScriptDefinition['parameters']>[number]] })
    expect(datasetReadColumns(withParameter, 'users')).toEqual(['email', 'Email', 'id'])
  })

  it('matches columns exactly, as runs do, and names spelling-only differences', () => {
    const compatibility = linkCompatibility(['email', 'Email', 'tier'], ['Email', 'id'])
    expect(compatibility).toEqual({ missing: ['tier'], caseOnly: [['email', 'Email']] })
    expect(compatibilityLabel(['email', 'Email', 'tier'], compatibility)).toBe('Missing 2 of 3 columns')
    expect(compatibilityLabel(['id'], linkCompatibility(['id'], ['id']))).toBe('Has every column this script reads')
    expect(compatibilityLabel(['id'], null)).toBe('Columns not known yet')
    expect(compatibilityLabel([], null)).toBe('')
  })

  it('learns a data pool\'s columns from its order hint and its rows', () => {
    expect(dataPoolColumns({ columns: ['b', 'a'] }, [{ data: { a: '1', c: '2' } }])).toEqual(['b', 'a', 'c'])
  })

  it('reads columns as runs do: declared columns and active rows\' keys, never schema keys or skipped rows', () => {
    const declared = { columns: ['id'], schema: { id: 'string', legacy: 'string' } }
    expect(dataPoolColumns(declared, [{ data: { id: '1', tier: 'gold' } }, { data: { id: '2', note: 'x' }, status: 'disabled' }])).toEqual(['id', 'tier'])
    const schemaOnly = { columns: [], schema: { legacy: 'string' } }
    expect(dataPoolColumns(schemaOnly)).toEqual([])
  })

  it('treats a row as active by the controller\'s rule: only consumed, used, disabled, inactive and exhausted are skipped', () => {
    const rows: Array<{ data: Record<string, string>; status: string }> = [
      { data: { a: '1' }, status: 'ready' },
      { data: { b: '1' }, status: 'Active' },
      { data: { c: '1' }, status: 'available' },
      { data: { d: '1' }, status: ' disabled ' },
      { data: { e: '1' }, status: 'Consumed' },
    ]
    expect(dataPoolColumns({ columns: [] }, rows)).toEqual(['a', 'b', 'c'])
    // Every stored row is one runs skip: the link has no active rows.
    const link = linkedDatasetFor(pool, 'users', ['id'])
    const skipped = [{ status: ' disabled ' }, { status: 'EXHAUSTED' }]
    expect(linkedDatasetState(link, { loading: false, error: '', pool, rowCount: 2, loaded: true, preview: skipped }).kind).toBe('empty')
    expect(linkedDatasetState(link, { loading: false, error: '', pool, rowCount: 2, loaded: true, preview: [{ status: 'ready' }, { status: 'disabled' }] }).kind).toBe('ready')
    // A row marked ready still fills a column.
    expect(readColumnStatuses(['a'], runColumnFacts({ columns: [] }, [{ data: { a: 'x' }, status: 'ready' }], 1))).toEqual([{ column: 'a', status: 'present' }])
  })

  // What the controller reports for a data pool: declared id and note, rows with id, tier, Email.
  const facts = (patch: Partial<RunColumnFacts> = {}): RunColumnFacts => ({
    columns: ['id', 'note', 'Email', 'tier'], row_columns: ['Email', 'id', 'tier'], empty_columns: ['note', 'tier'],
    active_rows: 40, scanned_rows: 40, complete: true, ...patch,
  })

  it('judges each column the script reads by the controller\'s rules: no value first, then exact presence, then spelling', () => {
    const statuses = readColumnStatuses(['id', 'tier', 'email', 'zip', 'Note'], facts())
    expect(statuses).toEqual([
      { column: 'id', status: 'present' },
      { column: 'tier', status: 'empty' },
      { column: 'email', status: 'case', spelled: 'Email' },
      { column: 'zip', status: 'missing' },
      // A declared column no row carries is not a spelling a run can match.
      { column: 'Note', status: 'missing' },
    ])
    expect(statuses.map(readColumnStatusLabel)).toEqual(['In the data pool', 'No row has a value', 'The data pool spells it Email', 'Missing from the data pool', 'Missing from the data pool'])
    // A data pool with no active row: a declared column is empty, others missing, nothing claimed present.
    expect(readColumnStatuses(['note', 'id'], facts({ columns: ['note'], row_columns: [], empty_columns: ['note'], active_rows: 0 }))).toEqual([
      { column: 'note', status: 'empty' },
      { column: 'id', status: 'missing' },
    ])
  })

  it('says only what is certain when the read stopped before the last row', () => {
    const partial = facts({ complete: false, scanned_rows: 50000 })
    const statuses = readColumnStatuses(['id', 'tier', 'email', 'zip'], partial)
    expect(statuses.map(readColumnStatusLabel)).toEqual([
      'In the data pool',
      'No value in the first 50,000 rows',
      'Not found in the first 50,000 rows (spelled Email there)',
      'Not found in the first 50,000 rows',
    ])
    expect(refusedReadColumns(statuses, partial, ['id', 'tier', 'email', 'zip'])).toEqual([])
  })

  it('names what a run will refuse, only for the columns a run checks, and nothing for a data pool with no active row', () => {
    const statuses = readColumnStatuses(['tier', 'email', 'zip', 'shown_only'], facts())
    expect(refusedReadColumns(statuses, facts(), ['tier', 'email', 'zip'])).toEqual([
      'No row of the data pool has a value for tier, which this script reads.',
      'The script reads email; the data pool spells it Email.',
      'The data pool has no column zip, which this script reads.',
    ])
    expect(refusedReadColumns(statuses, facts({ active_rows: 0 }), ['tier', 'email', 'zip'])).toEqual([])
  })

  it('names a column a data pool with no active rows does not declare, for the link dialog, and only when the read is certain', () => {
    // With active rows: what a run refuses.
    expect(linkColumnProblems(['tier', 'email', 'zip'], facts())).toEqual(refusedReadColumns(readColumnStatuses(['tier', 'email', 'zip'], facts()), facts(), ['tier', 'email', 'zip']))
    // With none, a run refuses the rows first and judges no column: the columns are the declared ones.
    const declared = facts({ columns: ['id', 'Email'], row_columns: [], empty_columns: ['id', 'Email'], active_rows: 0, scanned_rows: 12 })
    expect(linkColumnProblems(['id', 'email', 'zip'], declared)).toEqual([
      'The script reads email; the data pool spells it Email.',
      'The data pool has no column zip, which this script reads.',
    ])
    expect(linkColumnProblems(['id'], declared)).toEqual([])
    // Rows past a read that stopped early may be active and carry the column.
    expect(linkColumnProblems(['id', 'zip'], { ...declared, scanned_rows: 50000, complete: false })).toEqual([])
  })

  it('judges a data pool in the picker by its declared columns until it is read, then by what a run reads of it', () => {
    const pool = { columns: ['id', 'Email'] }
    expect(linkPickerVerdict(['id', 'zip'], pool, null)).toBe('Missing 1 of 2 columns')
    expect(linkPickerVerdict(['id'], { columns: [] }, null)).toBe('Columns not known yet')
    expect(linkPickerVerdict([], pool, null)).toBe('')
    // Its active rows carry a column it does not declare: a run reads it.
    const carried = facts({ columns: ['id', 'Email', 'zip'], row_columns: ['id', 'Email', 'zip'], empty_columns: [] })
    expect(linkPickerVerdict(['id', 'zip'], pool, carried)).toBe('Has every column this script reads')
    expect(linkPickerVerdict(['id', 'email', 'postcode'], pool, carried)).toBe('Missing 2 of 3 columns')
    // No active row and no such column: missing, as linkColumnProblems says.
    const none = facts({ columns: ['id', 'Email'], row_columns: [], empty_columns: ['id', 'Email'], active_rows: 0 })
    expect(linkPickerVerdict(['id', 'zip'], pool, none)).toBe('Missing 1 of 2 columns')
    expect(linkColumnProblems(['id', 'zip'], none)).toHaveLength(1)
    // A read that stopped early and did not find it: not known, and nothing is refused.
    expect(linkPickerVerdict(['id', 'zip'], pool, { ...none, complete: false })).toBe('Columns not known yet')
    expect(linkPickerVerdict(['id'], pool, { ...none, complete: false })).toBe('Has every column this script reads')
  })

  it('reads a preview as run columns when the controller gave none, complete only when it is every row', () => {
    const rows: Array<{ data: Record<string, string>; status?: string }> = [{ data: { id: '1', tier: '' } }, { data: { id: '2', late: 'x' }, status: 'disabled' }]
    expect(runColumnFacts({ columns: ['id', 'note'] }, rows, 2)).toEqual({ columns: ['id', 'note', 'tier'], row_columns: ['id', 'tier'], empty_columns: ['note', 'tier'], active_rows: 1, scanned_rows: 2, complete: true })
    expect(runColumnFacts({ columns: [] }, rows, 9).complete).toBe(false)
    expect(runColumnFacts({ columns: [] }, rows, 2, facts())).toEqual(facts())
  })

  it('lists the columns a run checks exactly as the controller does', () => {
    const subject = script({
      config: { base_url: 'https://example.test/{{ data.users.region }}' } as ScriptDefinition['config'],
      actions: [{ name: 'a', type: 'request', method: 'GET', target: '/{{data.users.email}}/{{data.USERS.Email}}/{{data.users.email}}' } as ScriptDefinition['actions'][number]],
      parameters: [
        { name: 'who', type: 'File', data_source: 'users', column: ' id ' },
        // Omitted or blank type without inline values reads data_source/column, matching dsl.ScriptDataReferences.
        { name: 'untyped', data_source: 'users', column: 'untyped_col' },
        { name: 'blank_type', type: '   ', data_source: 'users', column: 'blank_type_col' },
        { name: 'overridden_untyped', type: '', values: ['literal'], data_source: 'users', column: 'ignored_when_values_present' },
        { name: 'counter', type: 'counter', data_source: 'users', column: 'not_read' },
        { name: 'inline', type: 'list', values: ['{{data.users.from_value}}'] },
      ] as NonNullable<ScriptDefinition['parameters']>,
      // Inline rows are never scanned for references.
      data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'x\n{{data.users.in_rows}}' }],
    })
    expect(linkRunReadColumns(subject, 'Users')).toEqual(['region', 'email', 'Email', 'from_value', 'id', 'untyped_col', 'blank_type_col'])
    expect(datasetReadColumns(subject, 'users')).toEqual(expect.arrayContaining(['untyped_col', 'blank_type_col']))
    expect(datasetReadColumns(subject, 'users')).not.toContain('ignored_when_values_present')
  })

  it('gives a link the columns its data pool has now, keeping saved ones a run may still have', () => {
    const link = linkedDatasetFor(pool, 'users', ['id', 'old'])
    const now = facts({ columns: ['id', 'newcol'] })
    expect(linkedSourceColumns(link, { pool: { name: 'Customer accounts' }, facts: now })).toEqual(['id', 'newcol'])
    // Rows past the scan may still carry it.
    expect(linkedSourceColumns(link, { pool: { name: 'Customer accounts' }, facts: { ...now, complete: false } })).toEqual(['id', 'newcol', 'old'])
    // No active row: nothing is known about the columns, so the link keeps its own.
    expect(linkedSourceColumns(link, { pool: { name: 'Customer accounts' }, facts: facts({ columns: [], row_columns: [], empty_columns: [], active_rows: 0 }) })).toEqual(['id', 'old'])
  })

  it('tells each state of a link apart', () => {
    const link = linkedDatasetFor(pool, 'users', ['id'])
    const lookup = { loading: false, error: '', pool: null, rowCount: null, loaded: true }
    expect(linkedDatasetState({ ...link, pool_id: '' }, lookup).kind).toBe('unresolved')
    expect(linkedDatasetState(link, { ...lookup, loaded: false, loading: true }).kind).toBe('loading')
    expect(linkedDatasetState(link, { ...lookup, error: 'boom' }).kind).toBe('failed')
    expect(linkedDatasetState(link, lookup).kind).toBe('missing')
    expect(linkedDatasetState(link, { ...lookup, pool: { ...pool, archived_at: 'x' }, rowCount: 3 }).kind).toBe('archived')
    expect(linkedDatasetState(link, { ...lookup, pool, rowCount: 0 }).kind).toBe('empty')
    expect(linkedDatasetState(link, { ...lookup, pool, rowCount: 3 }).kind).toBe('ready')
    // Every row read and none active.
    expect(linkedDatasetState(link, { ...lookup, pool, rowCount: 300, facts: facts({ active_rows: 0, scanned_rows: 300 }) }).kind).toBe('empty')
    expect(linkedDatasetState(link, { ...lookup, pool, rowCount: 300, facts: facts({ active_rows: 0, scanned_rows: 50, complete: false }) }).kind).toBe('ready')
  })

  it('says what the saved link no longer matches, and never drops columns it cannot see', () => {
    const link = linkedDatasetFor(pool, 'users', ['id', 'old'])
    const now = facts({ columns: ['id', 'tier'] })
    // Every row read: added, removed and renamed.
    expect(linkRefresh(link, { name: 'Accounts' }, now)).toEqual({ added: ['tier'], removed: ['old'], renamed: 'Accounts', columns: ['id', 'tier'] })
    // A partial read: columns are added, never dropped.
    expect(linkRefresh(link, { name: 'Customer accounts' }, { ...now, complete: false })).toEqual({ added: ['tier'], removed: [], renamed: '', columns: ['id', 'tier', 'old'] })
    // No active row: never dropped either.
    expect(linkRefresh(link, { name: 'Customer accounts' }, facts({ columns: [], row_columns: [], empty_columns: [], active_rows: 0 })).removed).toEqual([])
  })

  it('trims column names and skips blank ones, as the controller reads them', () => {
    expect(dataPoolColumns({ columns: [' id ', ''] }, [{ data: { '  ': 'x', ' tier': 'gold' } }])).toEqual(['id', 'tier'])
  })

  it('refuses a new dataset name that table steps use as a live table', () => {
    const withTableSteps = script({ actions: [{ name: 'push', type: 'live_table', params: { alias: 'jobs', operation: 'push', values: { id: '1' } } } as unknown as ScriptDefinition['actions'][number]] })
    expect(linkNameProblem(withTableSteps, 'jobs')).toContain('as a live table')
  })

  it('describes only the data pool the link names', () => {
    const link = linkedDatasetFor(pool, 'users', ['id'])
    const other = { ...pool, id: 'pool-2' }
    expect(linkedDatasetState(link, { loading: true, error: '', pool: other, rowCount: 3, loaded: true }).kind).toBe('loading')
  })

  it('describes a link in the dataset list', () => {
    expect(linkedDatasetSubtitle(linkedDatasetFor(pool, 'users', []), 2)).toBe('Data pool Customer accounts · 2 parameters')
    expect(linkedDatasetSubtitle({ ...linkedDatasetFor(pool, 'users', []), pool_id: '' }, 0)).toBe('Data pool to choose again')
  })
})
