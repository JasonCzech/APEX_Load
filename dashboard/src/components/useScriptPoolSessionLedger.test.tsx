// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDataSource } from '../types/scripts'
import { linkedDatasetFor } from './linkedDatasetModel'
import { noteOrphanedPool, takeOrphanedPools } from './scriptPoolSessionLedger'
import { useScriptPoolSessionLedger, type ScriptPoolSessionLedger } from './useScriptPoolSessionLedger'
import { setPoolSessionOwner } from './poolSessionOrphans'
import { StrictMode } from 'react'

// Notes for the next editor are made and given only while someone is signed in.
setPoolSessionOwner('test-user')

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = vi.hoisted(() => ({ getDataPool: vi.fn(), deleteDataPool: vi.fn(), getSharedAssetUsage: vi.fn() }))
const confirmMock = vi.hoisted(() => vi.fn())
vi.mock('../hooks/useMaybeApi', () => ({ useMaybeApi: () => apiMock }))
vi.mock('../hooks/api/useScriptApi', () => ({ useScriptApi: () => apiMock }))
vi.mock('../hooks/api/useProjectApi', () => ({ useProjectApi: () => apiMock }))
vi.mock('./ux/confirmAction', () => ({ confirmAction: confirmMock }))

const rows: ScriptDataSource = { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n2\n' }
const link = linkedDatasetFor({ id: 'pool-u', name: 'Users' }, 'users', ['id'])
const created = { poolId: 'pool-u', name: 'Users', updatedAt: 'u1', rowCount: 2, revision: 'r1' }
const unchanged = { data_pool: { id: 'pool-u', name: 'Users', updated_at: 'u1' }, rows: [], total: 2, revision: 'r1' }
const unused = { project_id: 'p1', data_pools: {}, data_pool_scripts: {} }

let latest: ScriptPoolSessionLedger
let props: Parameters<typeof useScriptPoolSessionLedger>[0]
function Harness(next: Parameters<typeof useScriptPoolSessionLedger>[0]) {
  latest = useScriptPoolSessionLedger(next)
  return null
}

let container: HTMLDivElement
let root: Root
let project = 0
beforeEach(() => {
  vi.resetAllMocks()
  project += 1
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  props = { projectId: `p-${project}`, scope: 's1', sources: [link], savedSources: [rows], savedKey: 'saved-1', onError: vi.fn(), onNotice: vi.fn() }
  apiMock.getDataPool.mockResolvedValue(unchanged)
  apiMock.getSharedAssetUsage.mockResolvedValue(unused)
})
afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
  takeOrphanedPools(`p-${project}`)
})
// The delete check loads on first use: a few turns of the event loop let it answer.
const settle = async () => { for (let turn = 0; turn < 3; turn++) await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) }) }
beforeAll(async () => { await import('./poolSessionDeleteCheck') })
// Under load the check can take more turns: wait until it answered.
const answered = async () => { for (let turn = 0; turn < 50 && latest.offers.some(offer => offer.state === 'checking'); turn++) await settle() }
const draw = async (patch: Partial<typeof props> = {}) => {
  props = { ...props, ...patch }
  await act(async () => root.render(<Harness {...props} />))
  await settle()
}
const createdAndUndone = async () => {
  await draw()
  await act(async () => { latest.recordCreatedPool(created) })
  await draw({ sources: [rows] })
}

describe('useScriptPoolSessionLedger', () => {
  it('names a created data pool in the leave note, says the link is not saved, and keeps what a save does not link', async () => {
    await draw()
    await act(async () => { latest.recordCreatedPool(created) })
    expect(latest.leaveNote).toContain('The data pool Users you created stays in Test data either way.')
    expect(latest.linkNotSaved(link)).toBe(true)
    expect(latest.offers).toEqual([])
    expect(latest.holdsUnlinkedPools).toBe(false)
    // A baseline change that does not link it (hydration, a save of other edits after an undo) keeps it.
    await draw({ savedKey: 'saved-2', savedSources: [rows] })
    expect(latest.leaveNote).toContain('The data pool Users')
    // A save that links it: nothing pending.
    await draw({ savedKey: 'saved-3', savedSources: [link] })
    expect(latest.leaveNote).toBe('')
    expect(latest.linkNotSaved(link)).toBe(false)
  })

  it('after an undo, holds the leave prompt, offers Delete data pool when safe, and deletes only after confirming', async () => {
    await createdAndUndone()
    expect(latest.holdsUnlinkedPools).toBe(true)
    // This edit linked it, then the undo unlinked it.
    expect(latest.offers).toEqual([{ pool: created, state: 'ready', problem: '', origin: 'unlinked' }])

    confirmMock.mockResolvedValueOnce(false)
    await act(async () => { await latest.deletePool('pool-u') })
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(latest.offers[0].state).toBe('ready')

    let confirmNow: (value: boolean) => void = () => {}
    confirmMock.mockReturnValueOnce(new Promise(resolve => { confirmNow = resolve }))
    apiMock.deleteDataPool.mockResolvedValue({})
    let first: Promise<void> = Promise.resolve()
    await act(async () => { first = latest.deletePool('pool-u') })
    expect(latest.offers[0].state).toBe('deleting')
    // A second press while the first runs does nothing.
    await act(async () => { await latest.deletePool('pool-u') })
    expect(confirmMock).toHaveBeenCalledTimes(2)
    await act(async () => { confirmNow(true); await first })
    expect(apiMock.deleteDataPool).toHaveBeenCalledTimes(1)
    expect(latest.offers).toEqual([])
    expect(props.onNotice).toHaveBeenCalledWith('Deleted the data pool Users.')
  })

  it('keeps an offer that something uses, retries a check that failed, and keeps one the server refuses to delete', async () => {
    apiMock.getSharedAssetUsage.mockRejectedValueOnce(new Error('offline'))
    await createdAndUndone()
    expect(latest.offers[0]).toMatchObject({ state: 'failed', problem: 'What uses it could not be checked: offline' })
    await act(async () => { latest.recheckPool('pool-u') })
    await settle()
    expect(latest.offers[0].state).toBe('ready')

    confirmMock.mockResolvedValueOnce(true)
    apiMock.deleteDataPool.mockRejectedValueOnce(Object.assign(new Error('the data pool is bound by a scenario'), { status: 409 }))
    await act(async () => { await latest.deletePool('pool-u') })
    expect(latest.offers[0]).toMatchObject({ state: 'kept', problem: 'the data pool is bound by a scenario' })
    expect(props.onError).toHaveBeenCalledWith('The data pool Users was not deleted: the data pool is bound by a scenario')
  })

  it('keeps the offer open, with Check again, when a delete gets no answer or a server failure', async () => {
    await createdAndUndone()
    expect(latest.offers[0].state).toBe('ready')

    // A network drop: no status at all.
    confirmMock.mockResolvedValueOnce(true)
    apiMock.deleteDataPool.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await act(async () => { await latest.deletePool('pool-u') })
    expect(latest.offers[0]).toMatchObject({ state: 'failed', problem: 'It could not be deleted: API controller is unreachable' })
    expect(props.onError).toHaveBeenCalledWith('The data pool Users was not deleted: It could not be deleted: API controller is unreachable')
    await act(async () => { latest.recheckPool('pool-u') })
    await answered()
    expect(latest.offers[0].state).toBe('ready')

    // A 5xx: the server failed, it did not refuse.
    confirmMock.mockResolvedValueOnce(true)
    apiMock.deleteDataPool.mockRejectedValueOnce(Object.assign(new Error('service unavailable'), { status: 503 }))
    await act(async () => { await latest.deletePool('pool-u') })
    expect(latest.offers[0]).toMatchObject({ state: 'failed', problem: 'It could not be deleted: service unavailable' })
    await act(async () => { latest.recheckPool('pool-u') })
    await answered()
    expect(latest.offers[0].state).toBe('ready')

    // Deleting again once the controller answers succeeds.
    confirmMock.mockResolvedValueOnce(true)
    apiMock.deleteDataPool.mockResolvedValueOnce({})
    await act(async () => { await latest.deletePool('pool-u') })
    expect(latest.offers).toEqual([])
  })

  it('does not delete a data pool the unsaved script links again, and warns when a redo links a deleted one', async () => {
    await createdAndUndone()
    let confirmNow: (value: boolean) => void = () => {}
    confirmMock.mockReturnValueOnce(new Promise(resolve => { confirmNow = resolve }))
    let pending: Promise<void> = Promise.resolve()
    await act(async () => { pending = latest.deletePool('pool-u') })
    // A redo while the question is open.
    await draw({ sources: [link] })
    await act(async () => { confirmNow(true); await pending })
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(props.onError).toHaveBeenCalledWith('The data pool Users was not deleted: this script links it again.')

    // Deleted, then a redo links it again: the author is told.
    await draw({ sources: [rows] })
    await act(async () => { latest.recheckPool('pool-u') })
    await settle()
    confirmMock.mockResolvedValueOnce(true)
    apiMock.deleteDataPool.mockResolvedValue({})
    await act(async () => { await latest.deletePool('pool-u') })
    // Deleted only while exactly as recorded: the controller checks it under its lock.
    expect(apiMock.deleteDataPool).toHaveBeenCalledWith('pool-u', { ifUpdatedAt: 'u1', ifRowsRevision: 'r1', ifColumns: undefined })
    await draw({ sources: [link] })
    expect(props.onError).toHaveBeenCalledWith(expect.stringContaining('The data pool Users was deleted, but users links it again (a redo).'))
  })

  it('hands what it created to the next editor of the project when the editor closes, and offers it there', async () => {
    await createdAndUndone()
    await act(async () => root.unmount())
    root = createRoot(container)
    await draw({ scope: 's-next', sources: [rows], savedSources: [rows] })
    expect(props.onNotice).toHaveBeenCalledWith('You discarded the script change that used the data pool Users you created. It stays in Test data.')
    expect(latest.offers[0]).toMatchObject({ pool: created, state: 'ready' })
  })

  it('keeps offering what the last script left when the same editor opens another script', async () => {
    await createdAndUndone()
    await draw({ scope: 's2', sources: [rows], savedSources: [rows] })
    expect(latest.offers[0]).toMatchObject({ pool: created })
  })

  it('says when Move rows filled a data pool after its editor closed, and offers it', async () => {
    noteOrphanedPool(`p-${project}`, created, 'The data pool Users was created with the rows of users, but the editor closed before users was linked to it. It stays in Test data.')
    await draw({ sources: [rows] })
    expect(props.onNotice).toHaveBeenCalledWith(expect.stringContaining('the editor closed before users was linked to it'))
    expect(latest.offers[0]).toMatchObject({ pool: created, state: 'ready' })
  })

  it('keeps a data pool the author chooses to keep, and never deletes one by itself', async () => {
    await createdAndUndone()
    await act(async () => { latest.keepPool('pool-u') })
    expect(latest.offers).toEqual([])
    expect(latest.holdsUnlinkedPools).toBe(false)
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
  })

  it('offers a handed-over data pool without holding the leave prompt, and lets go of one that can never be offered', async () => {
    noteOrphanedPool(`p-${project}`, created, 'Handed over.')
    await draw({ sources: [rows] })
    expect(latest.offers[0]).toMatchObject({ origin: 'handed', state: 'ready' })
    expect(latest.holdsUnlinkedPools).toBe(false)
    expect(latest.leaveNote).toBe('')

    await act(async () => root.unmount())
    root = createRoot(container)
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))
    noteOrphanedPool(`p-${project}`, created, 'Handed over again.')
    await draw({ scope: 's-gone', sources: [rows] })
    // Gone: never offered, and not handed on again.
    expect(latest.offers).toEqual([])
    await act(async () => root.unmount())
    root = createRoot(container)
    expect(takeOrphanedPools(`p-${project}`)).toEqual([])
  })

  it('says a check that could not load failed, with a retry, instead of checking forever', async () => {
    vi.doMock('./poolSessionDeleteCheck', () => { throw new Error('chunk failed') })
    vi.resetModules()
    const { useScriptPoolSessionLedger: freshHook } = await import('./useScriptPoolSessionLedger')
    let fresh: ScriptPoolSessionLedger | undefined
    function Fresh(next: Parameters<typeof useScriptPoolSessionLedger>[0]) {
      fresh = freshHook(next)
      return null
    }
    await act(async () => root.render(<Fresh {...props} />))
    await settle()
    await act(async () => { fresh!.recordCreatedPool(created) })
    await act(async () => root.render(<Fresh {...props} sources={[rows]} />))
    await settle()
    expect(fresh!.offers[0]).toMatchObject({ state: 'failed' })
    expect(fresh!.offers[0].problem).toContain('could not be checked')
    vi.doUnmock('./poolSessionDeleteCheck')
    vi.resetModules()
  })

  it('filters what it hands on against what was saved just now, not at the last render', async () => {
    let saved: ScriptDataSource[] = [rows]
    await draw({ readSavedSources: () => saved })
    await act(async () => { latest.recordCreatedPool(created) })
    // Save changes in the leave prompt, then close, with no render between.
    saved = [link]
    await act(async () => root.unmount())
    root = createRoot(container)
    expect(takeOrphanedPools(`p-${project}`)).toEqual([])
  })

  it('keeps its ledger when a new script is saved for the first time', async () => {
    await draw({ scope: '' })
    await act(async () => { latest.recordAddedColumn({ poolId: 'pool-c', poolName: 'Customers', column: 'tier' }) })
    await draw({ scope: 'new-id' })
    expect(latest.leaveNote).toContain('The column tier you added to Customers stays either way.')
  })

  it('never offers a data pool created empty once it holds rows: they are someone else\'s', async () => {
    // A lost create read back by its id: recorded as created, with no rows.
    const asCreated = { poolId: 'pool-u', name: 'Users', updatedAt: 'u1', rowCount: 0, revision: '0' }
    apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-u', name: 'Users', updated_at: 'u1' }, rows: [], total: 4, revision: '4' })
    await draw({ sources: [rows] })
    await act(async () => { latest.recordCreatedPool(asCreated) })
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'kept', problem: 'Someone added rows to it since it was created: it is no longer yours to delete here.' })
    // Even pressed, it is not deleted: the check runs again after the confirm.
    confirmMock.mockResolvedValue(true)
    await act(async () => { await latest.deletePool('pool-u') })
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
  })

  it('reads an unanswered create handed over by a closed dialog back by its id, and takes the data pool as created as its baseline', async () => {
    noteOrphanedPool(`p-${project}`, { poolId: 'pool-u', name: 'Users', updatedAt: '', rowCount: 0, revision: '0', unverified: true }, 'The editor closed before it was known.')
    // Read back untouched since it was created: updated_at still equals created_at.
    apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-u', name: 'Users', created_at: 'u7', updated_at: 'u7', columns: ['id'] }, rows: [], total: 0, revision: '0' })
    await draw({ sources: [rows] })
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'ready', pool: { poolId: 'pool-u', updatedAt: 'u7', rowCount: 0, revision: '0', columns: ['id'] } })
    expect(latest.offers[0].pool.unverified).toBeUndefined()
    // Renamed between the read-back and the delete: kept.
    confirmMock.mockResolvedValue(true)
    apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-u', name: 'Renamed', created_at: 'u7', updated_at: 'u8', columns: ['id'] }, rows: [], total: 0, revision: '0' })
    await act(async () => { await latest.deletePool('pool-u') })
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(latest.offers[0]).toMatchObject({ state: 'kept', problem: 'It changed since you created it.' })

    // Edited before it was read back: its updated_at moved past created_at, so it is never offered.
    await act(async () => root.unmount())
    root = createRoot(container)
    takeOrphanedPools(`p-${project}`)
    noteOrphanedPool(`p-${project}`, { poolId: 'pool-early', name: 'Early', updatedAt: '', rowCount: 0, revision: '0', unverified: true }, 'The editor closed before it was known.')
    apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-early', name: 'Renamed early', created_at: 'u1', updated_at: 'u2', columns: [] }, rows: [], total: 0, revision: '0' })
    await draw({ scope: 's-early', sources: [rows] })
    await answered()
    expect(latest.offers).toEqual([])

    // One never created (noted long ago) is let go.
    await act(async () => root.unmount())
    root = createRoot(container)
    takeOrphanedPools(`p-${project}`)
    noteOrphanedPool(`p-${project}`, { poolId: 'pool-never', name: 'Never', updatedAt: '', rowCount: 0, revision: '0', unverified: true }, 'The editor closed before it was known.')
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))
    await draw({ scope: 's-never', sources: [rows] })
    await answered()
    expect(latest.offers).toEqual([])
  })

  it('checks a handed-over create not found yet again for a while, instead of letting it go at once', async () => {
    noteOrphanedPool(`p-${project}`, { poolId: 'pool-late', name: 'Late', updatedAt: '', rowCount: 0, revision: '0', unverified: true, notedAt: Date.now() }, 'The editor closed before it was known.')
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))
    await draw({ sources: [rows] })
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'failed', problem: 'It was not found yet: its create may still finish. Check again in a moment.' })
    // It commits meanwhile: checked again, it is found, as created.
    apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-late', name: 'Late', created_at: 'c1', updated_at: 'c1', columns: [] }, rows: [], total: 0, revision: '0' })
    await act(async () => { latest.recheckPool('pool-late') })
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'ready', pool: { poolId: 'pool-late', updatedAt: 'c1' } })
    // Closed while still not found: handed on again, to be checked by the next editor.
    await act(async () => root.unmount())
    root = createRoot(container)
    expect(takeOrphanedPools(`p-${project}`)).toEqual([expect.objectContaining({ pool: expect.objectContaining({ poolId: 'pool-late' }) })])
  })

  it('hands a handed-over create still not found on at close, with when it was first noted', async () => {
    const notedAt = Date.now() - 60_000
    noteOrphanedPool(`p-${project}`, { poolId: 'pool-pending', name: 'Pending', updatedAt: '', rowCount: 0, revision: '0', unverified: true, notedAt }, 'The editor closed before it was known.')
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))
    await draw({ sources: [rows] })
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'failed' })
    await act(async () => root.unmount())
    root = createRoot(container)
    expect(takeOrphanedPools(`p-${project}`)).toEqual([expect.objectContaining({ pool: expect.objectContaining({ poolId: 'pool-pending', unverified: true, notedAt }) })])
  })

  it('keeps an offer whose delete the controller refused because the data pool changed', async () => {
    await createdAndUndone()
    confirmMock.mockResolvedValueOnce(true)
    apiMock.deleteDataPool.mockRejectedValueOnce(Object.assign(new Error('the data pool changed since it was read; read it again'), { status: 409, code: 'data_pool_changed' }))
    await act(async () => { await latest.deletePool('pool-u') })
    expect(latest.offers[0]).toMatchObject({ state: 'kept', problem: 'It changed since you created it.' })
  })

  it('never takes an import whose answer was lost as landed: a colleague\'s import of the same rows is not offered', async () => {
    // The dialog records a lost import answer as created, without an import of unknown outcome.
    const asCreated = { poolId: 'pool-u', name: 'Users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }
    // Read back: one write of two rows since it was created, the same signature the lost import would leave.
    apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-u', name: 'Users', created_at: 'u1', updated_at: 'u1', columns: ['id'] }, rows: [], total: 2, revision: '1' })
    await draw({ sources: [rows] })
    await act(async () => { latest.recordCreatedPool(asCreated) })
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'kept', problem: 'Someone added rows to it since it was created: it is no longer yours to delete here.' })
  })

  it('takes what a closed dialog learns later about an unanswered create it holds, and checks it again', async () => {
    noteOrphanedPool(`p-${project}`, { poolId: 'pool-u', name: 'Users', updatedAt: '', rowCount: 0, revision: '0', unverified: true, notedAt: Date.now() }, 'The editor closed before it was known.')
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))
    await draw({ sources: [rows] })
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'failed' })
    // The dialog's read-back finishes: it was created and filled. This editor hears; no later editor is told.
    apiMock.getDataPool.mockResolvedValue(unchanged)
    await act(async () => { noteOrphanedPool(`p-${project}`, created, 'Filled.') })
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'ready', pool: created })
    expect(takeOrphanedPools(`p-${project}`)).toEqual([])
  })

  it('judges a recorded import of unknown outcome by its signature: landed is offered as the move left it', async () => {
    const unknown = { poolId: 'pool-u', name: 'Users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'], importUnknown: 2 }
    apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-u', name: 'Users', created_at: 'u1', updated_at: 'u1', columns: ['id'] }, rows: [], total: 2, revision: '1' })
    await draw({ sources: [rows] })
    await act(async () => { latest.recordCreatedPool(unknown) })
    await answered()
    // Not "someone added rows": exactly the import's rows, one write since it was created.
    expect(latest.offers[0]).toMatchObject({ state: 'ready', pool: { rowCount: 2, revision: '1' } })
    expect(latest.offers[0].pool.importUnknown).toBeUndefined()
  })

  it('keeps hearing what a dialog learns about a handed-over create under StrictMode, and stops once it lets go of it', async () => {
    noteOrphanedPool(`p-${project}`, { poolId: 'pool-u', name: 'Users', updatedAt: '', rowCount: 0, revision: '0', unverified: true, notedAt: Date.now() }, 'The editor closed before it was known.')
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))
    await act(async () => root.render(<StrictMode><Harness {...props} sources={[rows]} /></StrictMode>))
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'failed' })
    apiMock.getDataPool.mockResolvedValue(unchanged)
    await act(async () => { noteOrphanedPool(`p-${project}`, created, 'Filled.') })
    await answered()
    expect(latest.offers[0]).toMatchObject({ state: 'ready', pool: created })
    expect(takeOrphanedPools(`p-${project}`)).toEqual([])
    // Kept: let go of, so what is learned later is noted for the next editor again.
    await act(async () => { latest.keepPool('pool-u') })
    await act(async () => { noteOrphanedPool(`p-${project}`, created, 'Filled again.') })
    expect(takeOrphanedPools(`p-${project}`)).toEqual([{ pool: created, message: 'Filled again.' }])
  })

  it('hands nothing on to another user who signed in while it was open', async () => {
    await createdAndUndone()
    setPoolSessionOwner('another-user')
    await act(async () => root.unmount())
    root = createRoot(container)
    expect(takeOrphanedPools(`p-${project}`)).toEqual([])
    setPoolSessionOwner('test-user')
  })

  it('carries a new script\'s ledger to its id and filters it by the save in the same render', async () => {
    await draw({ scope: '', sources: [link], savedSources: [rows] })
    await act(async () => { latest.recordCreatedPool(created) })
    await act(async () => { latest.recordAddedColumn({ poolId: 'pool-c', poolName: 'Customers', column: 'tier' }) })
    // The first save links the data pool: the scope and the saved document change in one commit.
    await draw({ scope: 'new-id', savedKey: 'saved-first', savedSources: [link] })
    expect(latest.linkNotSaved(link)).toBe(false)
    expect(latest.leaveNote).not.toContain('The data pool Users')
    expect(latest.leaveNote).toContain('The column tier you added to Customers stays either way.')
  })

  it('does not offer a handed-over data pool twice after switching projects and back', async () => {
    noteOrphanedPool(`p-${project}`, created, 'Handed over.')
    const home = `p-${project}`
    await draw({ sources: [rows] })
    expect(latest.offers).toHaveLength(1)
    await draw({ projectId: `${home}-b`, scope: 's-b', sources: [rows] })
    await draw({ projectId: home, scope: 's1', sources: [rows] })
    expect(latest.offers).toHaveLength(1)
    await draw({ projectId: `${home}-b`, scope: 's-b', sources: [rows] })
    await draw({ projectId: home, scope: 's1', sources: [rows] })
    expect(latest.offers).toHaveLength(1)
    takeOrphanedPools(`${home}-b`)
  })

  it('hands what this editor held back to the old project when it switches project', async () => {
    noteOrphanedPool(`p-${project}`, created, 'Handed over.')
    await draw({ sources: [rows] })
    expect(latest.offers).toHaveLength(1)
    const old = `p-${project}`
    await draw({ projectId: `${old}-other`, scope: 's9', sources: [rows] })
    expect(takeOrphanedPools(old)).toEqual([expect.objectContaining({ pool: created })])
  })
})
