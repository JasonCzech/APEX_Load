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
  linkRefresh,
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
  })

  it('says what the saved link no longer matches, and never drops columns it cannot see', () => {
    const link = linkedDatasetFor(pool, 'users', ['id', 'old'])
    // With the data pool's own column list: added, removed and renamed.
    expect(linkRefresh(link, { name: 'Accounts', columns: ['id', 'tier'] }, ['id', 'tier'])).toEqual({ added: ['tier'], removed: ['old'], renamed: 'Accounts', columns: ['id', 'tier'] })
    // From the first rows only: columns are added, never dropped.
    expect(linkRefresh(link, { name: 'Customer accounts', columns: [] }, ['id', 'tier'])).toEqual({ added: ['tier'], removed: [], renamed: '', columns: ['id', 'old', 'tier'] })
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
