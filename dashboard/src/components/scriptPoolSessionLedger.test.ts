import { describe, expect, it } from 'vitest'

import { linkedDatasetFor } from './linkedDatasetModel'
import {
  emptyLedger,
  forgetPool,
  ledgerFor,
  ledgerLeaveNote,
  linkNotSaved,
  ledgerAfterSave,
  noteOrphanedPool,
  recordAddedColumn,
  recordCreatedPool,
  savedScriptDataSources,
  setPoolSessionOwner,
  takeOrphanedPools,
  unlinkedLedgerPools,
  type LedgerPool,
} from './scriptPoolSessionLedger'
import { deleteOfferProblem } from './poolSessionDeleteCheck'

const users: LedgerPool = { poolId: 'pool-u', name: 'Users', updatedAt: 'u1', rowCount: 2, revision: 'r1' }
const orders: LedgerPool = { poolId: 'pool-o', name: 'Orders', updatedAt: 'u2', rowCount: 5 }
const csv = { name: 'rows', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n' }

describe('scriptPoolSessionLedger', () => {
  it('records what this edit created and added, and names it for the leave prompt', () => {
    let ledger = emptyLedger('p:s1')
    expect(ledgerLeaveNote(ledger)).toBe('')
    ledger = recordCreatedPool(ledger, users)
    expect(ledgerLeaveNote(ledger)).toBe('The data pool Users you created stays in Test data either way.')
    ledger = recordCreatedPool(ledger, orders)
    ledger = recordAddedColumn(ledger, { poolId: 'pool-c', poolName: 'Customers', column: 'tier' })
    ledger = recordAddedColumn(ledger, { poolId: 'pool-c', poolName: 'Customers', column: 'tier' })
    ledger = recordAddedColumn(ledger, { poolId: 'pool-c', poolName: 'Customers', column: 'zip' })
    expect(ledger.columns).toHaveLength(2)
    expect(ledgerLeaveNote(ledger)).toBe('The data pools Users and Orders you created stay in Test data either way. The columns tier and zip you added to Customers stay either way.')
    expect(forgetPool(ledger, 'pool-u').pools).toEqual([orders])
    // Another script edit starts with nothing.
    expect(ledgerFor(ledger, 'p:s2')).toEqual(emptyLedger('p:s2'))
    expect(ledgerFor(ledger, 'p:s1')).toBe(ledger)
  })

  it('says a link is not saved yet when the saved script has no such link', () => {
    const link = linkedDatasetFor({ id: 'pool-u', name: 'Users' }, 'rows', ['id'])
    expect(linkNotSaved(link, [csv])).toBe(true)
    expect(linkNotSaved(link, [])).toBe(true)
    expect(linkNotSaved(link, [{ ...link, pool_id: 'pool-other' }])).toBe(true)
    expect(linkNotSaved(link, [{ ...link, name: 'ROWS', strategy: 'random' }])).toBe(false)
    expect(linkNotSaved(csv, [])).toBe(false)
    expect(savedScriptDataSources(JSON.stringify({ name: 's', data_sources: [link] }))).toEqual([link])
    expect(savedScriptDataSources(JSON.stringify({ script: { data_sources: [csv] } }))).toEqual([csv])
    expect(savedScriptDataSources('not json')).toEqual([])
  })

  it('offers only data pools the script no longer links (after an undo or a discard)', () => {
    const ledger = recordCreatedPool(recordCreatedPool(emptyLedger('p:s'), users), orders)
    const linked = [linkedDatasetFor({ id: 'pool-u', name: 'Users' }, 'rows', ['id'])]
    expect(unlinkedLedgerPools(ledger, linked)).toEqual([orders])
    expect(unlinkedLedgerPools(ledger, [csv])).toEqual([users, orders])
  })

  it('offers deleting a data pool only when it exists, nothing uses it, and it has not changed since', () => {
    const current = { pool: { updated_at: 'u1' }, rowCount: 2, revision: 'r1' }
    const unused = { data_pools: {}, data_pool_scripts: {} }
    const used = 'Something uses it now: a scenario binds it, or a script links it.'
    expect(deleteOfferProblem(users, current, unused)).toBe('')
    expect(deleteOfferProblem(users, { ...current, pool: null }, unused)).toBe('It no longer exists.')
    expect(deleteOfferProblem(users, current, null)).toBe('What uses it could not be checked.')
    expect(deleteOfferProblem(users, current, { data_pools: { 'pool-u': [{ id: 's', name: 'Checkout', alias: 'users' }] } })).toBe(used)
    expect(deleteOfferProblem(users, current, { data_pool_scripts: { 'pool-u': [{ id: 'x', name: 'Other', dataset: 'users' }] } })).toBe(used)
    expect(deleteOfferProblem(users, { ...current, pool: { updated_at: 'u1', archived_at: 'a' } }, unused)).toBe('It was archived since.')
    expect(deleteOfferProblem(users, { ...current, pool: { updated_at: 'u9' } }, unused)).toBe('It changed since you created it.')
    expect(deleteOfferProblem(users, { ...current, rowCount: 3 }, unused)).toBe('It changed since you created it.')
    // A cell edit moves only the rows revision.
    expect(deleteOfferProblem(users, { ...current, revision: 'r2' }, unused)).toBe('It changed since you created it.')
    // Without a revision from then (or now), a cell edit could not be told apart: not offered.
    expect(deleteOfferProblem(orders, { pool: { updated_at: 'u2' }, rowCount: 5, revision: 'r7' }, unused)).toBe('Whether its rows changed since you created it could not be checked.')
    expect(deleteOfferProblem(users, { ...current, revision: undefined }, unused)).toBe('Whether its rows changed since you created it could not be checked.')
    // Created empty (a lost create read back): any rows there are someone else's.
    const asCreated = { ...users, rowCount: 0, revision: '0' }
    expect(deleteOfferProblem(asCreated, { ...current, rowCount: 0, revision: '0' }, unused)).toBe('')
    expect(deleteOfferProblem(asCreated, { ...current, rowCount: 2, revision: '2' }, unused)).toBe('Someone added rows to it since it was created: it is no longer yours to delete here.')
    expect(deleteOfferProblem(asCreated, { ...current, rowCount: 0, revision: '3' }, unused)).toBe('It changed since you created it.')
    // A header-only import rewrites the columns without moving updated_at or the rows revision.
    const withColumns = { ...asCreated, columns: ['id'] }
    expect(deleteOfferProblem(withColumns, { pool: { updated_at: 'u1', columns: ['id'] }, rowCount: 0, revision: '0' }, unused)).toBe('')
    expect(deleteOfferProblem(withColumns, { pool: { updated_at: 'u1', columns: ['id', 'other'] }, rowCount: 0, revision: '0' }, unused)).toBe('It changed since you created it.')
  })

  it('keeps after a save only what the saved script does not link', () => {
    let ledger = recordCreatedPool(recordCreatedPool(emptyLedger('p:s'), users), orders)
    ledger = recordAddedColumn(ledger, { poolId: 'pool-u', poolName: 'Users', column: 'tier' })
    ledger = recordAddedColumn(ledger, { poolId: 'pool-c', poolName: 'Customers', column: 'zip' })
    const after = ledgerAfterSave(ledger, [linkedDatasetFor({ id: 'pool-u', name: 'Users' }, 'users', ['id']), csv])
    expect(after.pools).toEqual([orders])
    expect(after.columns).toEqual([{ poolId: 'pool-c', poolName: 'Customers', column: 'zip' }])
    // A baseline that does not link anything (a hydration, a save after an undo) keeps everything.
    expect(ledgerAfterSave(ledger, [csv])).toEqual(ledger)
  })

  it('hands a data pool to the next editor of that project, once, and only for the same user', () => {
    setPoolSessionOwner('alice')
    noteOrphanedPool('p-x', users, 'note x')
    noteOrphanedPool('p-x', users, 'note x again')
    noteOrphanedPool('p-y', orders, 'note y')
    expect(takeOrphanedPools('p-x')).toEqual([{ pool: users, message: 'note x' }])
    expect(takeOrphanedPools('p-x')).toEqual([])
    // Another user signs in: nothing is handed over.
    setPoolSessionOwner('bob')
    expect(takeOrphanedPools('p-y')).toEqual([])
    setPoolSessionOwner('')
  })
})
