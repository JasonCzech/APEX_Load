// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { linkedDatasetFor } from './linkedDatasetModel'
import { useScriptDataPoolLinking, type ScriptDataPoolLinkingOptions } from './useScriptDataPoolLinking'
import { setPoolSessionOwner } from './poolSessionOrphans'

// Notes for the next editor are made and given only while someone is signed in.
setPoolSessionOwner('test-user')

const apiMock = vi.hoisted(() => ({ getDataPool: vi.fn() }))
const confirmMock = vi.hoisted(() => vi.fn())
vi.mock('../hooks/useMaybeApi', () => ({ useMaybeApi: () => apiMock }))
vi.mock('../hooks/api/useScriptApi', () => ({ useScriptApi: () => apiMock }))
vi.mock('./ux/confirmAction', () => ({ confirmAction: confirmMock }))
const noColumns = vi.hoisted(() => ({}))
vi.mock('./useLinkedDataPools', () => ({ useLinkedDataPools: () => noColumns }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const script: ScriptDefinition = {
  name: 's', version: '1', protocol: 'http', config: { base_url: 'https://example.test' } as ScriptDefinition['config'], actions: [],
  data_sources: [{ name: 'rows', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n' }],
}

// A copy loads its reader on first use: turns of the event loop let it start and land.
const turns = async () => { for (let turn = 0; turn < 3; turn++) await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) }) }
beforeAll(async () => { await import('./linkedRowsCopy') })

let latest: ReturnType<typeof useScriptDataPoolLinking>
function Harness(props: ScriptDataPoolLinkingOptions) {
  latest = useScriptDataPoolLinking(props)
  return null
}

describe('useScriptDataPoolLinking', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => root.unmount())
  })

  const render = async (patch: Partial<ScriptDataPoolLinkingOptions> = {}) => {
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script, replaceScript: vi.fn(), onLinked: vi.fn(), openDataPool: vi.fn(), ...patch }
    await act(async () => root.render(<Harness {...options} />))
    return options
  }

  it('appends a new link through undo history and reports its index', async () => {
    const options = await render()
    await act(async () => { latest.linking!.onLinkNew!() })
    expect(latest.dialog?.mode).toEqual({ kind: 'add' })
    const link = linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'customers', ['id'])
    await act(async () => { latest.dialog!.onLink(link) })
    expect(options.replaceScript).toHaveBeenCalledWith({ ...script, data_sources: [...script.data_sources!, link] }, script)
    expect(options.onLinked).toHaveBeenCalledWith(1, link)
    expect(latest.dialog).toBeNull()
  })

  it('opens the dialog for a name the script reads, and updates a link in place', async () => {
    const options = await render({ script: { ...script, data_sources: [linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'customers', ['id'])] } })
    await act(async () => { latest.linking!.onLinkAlias!('users') })
    expect(latest.dialog?.mode).toEqual({ kind: 'alias', alias: 'users' })
    await act(async () => { latest.linking!.onUpdateLink!(0, { strategy: 'random' }) })
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({ data_sources: [expect.objectContaining({ name: 'customers', strategy: 'random' })] }), options.script)
  })

  it('offers nothing to change in a read-only view, and nothing without a project', async () => {
    await render({ readOnly: true })
    expect(latest.linking?.onLinkNew).toBeUndefined()
    expect(latest.linking?.onUpdateLink).toBeUndefined()
    expect(latest.linking?.onOpenDataPool).toBeDefined()
    await render({ projectId: null })
    expect(latest.linking).toBeUndefined()
  })

  const linkScript: ScriptDefinition = { ...script, data_sources: [...script.data_sources!, linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'customers', ['id'])] }
  const SOURCE_EDITS = 'Apply or reset your Source changes first: this change would overwrite them.'

  it('refuses every action while Source edits would be overwritten, with the reason', async () => {
    const onError = vi.fn()
    const options = await render({ script: linkScript, editBlocker: () => SOURCE_EDITS, onError, replaceBlocker: () => '' })
    const linking = latest.linking!
    await act(async () => { linking.onLinkNew!() })
    await act(async () => { linking.onLinkAlias!('users') })
    await act(async () => { linking.onReplaceWithDataPool!(0) })
    await act(async () => { linking.onChangeDataPool!(1) })
    await act(async () => { latest.startMove(0) })
    expect(latest.dialog).toBeNull()
    expect(latest.moveDialog).toBeNull()
    expect(linking.onUpdateLink!(1, { strategy: 'random' })).toBe(false)
    await act(async () => { linking.onCopyIntoScript!(1) })
    expect(confirmMock).not.toHaveBeenCalled()
    expect(options.replaceScript).not.toHaveBeenCalled()
    expect(onError).toHaveBeenCalledTimes(7)
    expect(onError).toHaveBeenCalledWith(SOURCE_EDITS)
  })

  it('checks again when a link lands, after the dialog was open', async () => {
    let blocker = ''
    const onError = vi.fn()
    const options = await render({ editBlocker: () => blocker, onError })
    await act(async () => { latest.linking!.onLinkNew!() })
    expect(latest.dialog).not.toBeNull()
    blocker = SOURCE_EDITS
    await act(async () => { latest.dialog!.onLink(linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'customers', ['id'])) })
    expect(options.replaceScript).not.toHaveBeenCalled()
    expect(onError).toHaveBeenCalledWith(`Nothing was linked: ${SOURCE_EDITS}`)
  })

  it('does not land a copy that finishes while the view is read-only', async () => {
    const onError = vi.fn()
    confirmMock.mockResolvedValue(true)
    let release: (value: unknown) => void = () => {}
    apiMock.getDataPool.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    const options = await render({ script: linkScript, onError })
    await act(async () => { latest.linking!.onCopyIntoScript!(1) })
    await turns()
    // A debug session opened meanwhile.
    await act(async () => root.render(<Harness {...options} readOnly />))
    await act(async () => { release({ data_pool: { id: 'pool-1', name: 'Customers' }, rows: [{ id: 'r', data: { id: '1' } }], has_more: false }) })
    await turns()
    expect(options.replaceScript).not.toHaveBeenCalled()
    expect(onError).toHaveBeenCalledWith(expect.stringContaining('this view is read-only now'))
  })

  it('records a data pool Move rows created, then links it, and links an existing one through Use a data pool instead', async () => {
    const recordCreatedPool = vi.fn()
    const ledger = { recordCreatedPool, recordAddedColumn: vi.fn(), leaveNote: '', holdsUnlinkedPools: false, linkNotSaved: () => false, offers: [], deletePool: vi.fn(), keepPool: vi.fn(), recheckPool: vi.fn(), forgetPool: vi.fn() }
    const onReplaced = vi.fn()
    const options = await render({ ledger, onReplaced, replaceBlocker: () => '' })
    await act(async () => { latest.startMove(0) })
    expect(latest.moveDialog?.source).toEqual(script.data_sources![0])
    const pool = { id: 'pool-new', name: 'rows', project_id: 'p1', columns: ['id'], created_at: '', updated_at: 'u1' }
    await act(async () => { latest.moveDialog!.onCreated!({ poolId: 'pool-new', name: 'rows', updatedAt: 'u1', rowCount: 1, revision: 'r1' }, 'next editor note') })
    expect(recordCreatedPool).toHaveBeenCalledWith({ poolId: 'pool-new', name: 'rows', updatedAt: 'u1', rowCount: 1, revision: 'r1' })
    await act(async () => { latest.moveDialog!.onMoved(pool, ['id']) })
    expect(latest.moveDialog).toBeNull()
    expect(options.replaceScript).toHaveBeenCalledWith({ ...script, data_sources: [expect.objectContaining({ name: 'rows', type: 'data_pool', pool_id: 'pool-new' })] }, script)
    expect(onReplaced).toHaveBeenCalledWith(0, expect.objectContaining({ pool_id: 'pool-new' }), expect.stringContaining('Moved 1 row to the new data pool rows'), true)

    await act(async () => { latest.startMove(0) })
    await act(async () => { latest.moveDialog!.onLinkExisting!({ ...pool, id: 'pool-old' }) })
    expect(latest.dialog?.mode).toMatchObject({ kind: 'replace', index: 0, preselectPoolId: 'pool-old' })
  })

  it('offers creating a data pool disabled, with the reason, while access is not known', async () => {
    await render({ createDataPool: vi.fn(), manageAccess: 'unknown' })
    await act(async () => { latest.linking!.onLinkNew!() })
    expect(latest.dialog?.onCreateDataPool).toBeDefined()
    expect(latest.dialog?.createDataPoolBlocker).toBe('Checking permission…')
    const retryManageAccess = vi.fn()
    await render({ createDataPool: vi.fn(), manageAccess: 'failed', retryManageAccess })
    await act(async () => { latest.linking!.onLinkNew!() })
    expect(latest.dialog?.createDataPoolBlocker).toBe('Could not check whether you can manage data pools.')
    latest.dialog?.onRetryAccess?.()
    expect(retryManageAccess).toHaveBeenCalled()
  })

  it('drops a flow from another script, and leaves telling the next editor about a data pool Move rows made there to its dialog', async () => {
    const recordCreatedPool = vi.fn()
    const ledger = { recordCreatedPool, recordAddedColumn: vi.fn(), leaveNote: '', holdsUnlinkedPools: false, linkNotSaved: () => false, offers: [], deletePool: vi.fn(), keepPool: vi.fn(), recheckPool: vi.fn(), forgetPool: vi.fn() }
    const options = await render({ ledger, scope: 'script-a', projectId: 'p-scope' })
    await act(async () => { latest.startMove(0) })
    const moveDialog = latest.moveDialog!
    await act(async () => { latest.linking!.onLinkNew!() })
    // The same editor now shows another script.
    await act(async () => root.render(<Harness {...options} scope="script-b" />))
    expect(latest.moveDialog).toBeNull()
    expect(latest.dialog).toBeNull()
    const pool = { id: 'pool-a', name: 'rows', project_id: 'p-scope', columns: ['id'], created_at: '', updated_at: 'u1' }
    // Not recorded here: the dialog tells the next editor, under the owner it opened under.
    expect(moveDialog.onCreated!({ poolId: pool.id, name: pool.name, updatedAt: pool.updated_at, rowCount: 1, revision: 'r1' }, 'The data pool rows was created with the rows of rows, but the editor closed before rows was linked to it.')).toBe(false)
    expect(recordCreatedPool).not.toHaveBeenCalled()
  })

  it('groups the thousands of the rows a move took', async () => {
    const large: ScriptDefinition = { ...script, data_sources: [{ ...script.data_sources![0], inline_data: `id\n${Array.from({ length: 12000 }, (_, row) => row).join('\n')}\n` }] }
    const pool = { id: 'pool-big', name: 'rows', project_id: 'p1', columns: ['id'], created_at: '', updated_at: 'u1' }
    const onReplaced = vi.fn()
    await render({ script: large, onReplaced, replaceBlocker: () => '' })
    await act(async () => { latest.startMove(0) })
    await act(async () => { latest.moveDialog!.onMoved(pool, ['id']) })
    expect(onReplaced).toHaveBeenCalledWith(0, expect.objectContaining({ pool_id: 'pool-big' }), expect.stringContaining('Moved 12,000 rows to the new data pool rows'), true)
    // Not linked after all (an edit to apply first): the notice counts the rows the same way.
    const onError = vi.fn()
    let blocker = ''
    await render({ script: large, onError, replaceBlocker: () => '', editBlocker: () => blocker })
    await act(async () => { latest.startMove(0) })
    blocker = 'Apply or reset your Source changes first.'
    await act(async () => { latest.moveDialog!.onMoved(pool, ['id']) })
    expect(onError).toHaveBeenCalledWith('The data pool rows was created with the 12,000 rows, but rows was not linked to it: Apply or reset your Source changes first.')
  })

  it('lands a copy on the dataset it started from, wherever it is now', async () => {
    confirmMock.mockResolvedValue(true)
    let release: (value: unknown) => void = () => {}
    apiMock.getDataPool.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    const options = await render({ script: linkScript })
    await act(async () => { latest.linking!.onCopyIntoScript!(1) })
    await turns()
    // A dataset was added in front of it meanwhile.
    const moved: ScriptDefinition = { ...linkScript, data_sources: [{ name: 'extra', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'x\n1\n' }, ...linkScript.data_sources!] }
    await act(async () => root.render(<Harness {...options} script={moved} />))
    await act(async () => { release({ data_pool: { id: 'pool-1', name: 'Customers' }, rows: [{ id: 'r', data: { id: '1' } }], has_more: false }) })
    await turns()
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({ data_sources: [moved.data_sources![0], moved.data_sources![1], expect.objectContaining({ name: 'customers', type: 'csv' })] }), moved)
  })

  it('reports a refused link to the caller that shows it itself', async () => {
    const onError = vi.fn()
    const onRefused = vi.fn()
    await render({ editBlocker: () => SOURCE_EDITS, onError })
    await act(async () => { latest.linking!.onLinkNew!(vi.fn(), onRefused) })
    expect(onRefused).toHaveBeenCalledWith(SOURCE_EDITS)
    expect(onError).not.toHaveBeenCalled()
  })

  it('keeps what it gives the views stable while nothing they show changes', async () => {
    const options = await render()
    const first = latest.linking
    // The editor passes new callbacks every render.
    await act(async () => root.render(<Harness {...options} onError={vi.fn()} onNotice={vi.fn()} editBlocker={() => ''} />))
    expect(latest.linking).toBe(first)
  })

  it('says nothing in another script when a copy started elsewhere could not load', async () => {
    let fail: () => void = () => {}
    const gate = new Promise<void>(resolve => { fail = resolve })
    vi.doMock('./linkedRowsCopy', async () => { await gate; throw new Error('chunk failed') })
    vi.resetModules()
    const { useScriptDataPoolLinking: freshHook } = await import('./useScriptDataPoolLinking')
    let fresh: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Fresh(props: ScriptDataPoolLinkingOptions) {
      fresh = freshHook(props)
      return null
    }
    const onError = vi.fn()
    confirmMock.mockResolvedValue(true)
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: linkScript, replaceScript: vi.fn(), onLinked: vi.fn(), openDataPool: vi.fn(), onError, scope: 'script-a' }
    await act(async () => root.render(<Fresh {...options} />))
    await act(async () => { fresh!.linking!.onCopyIntoScript!(1) })
    await turns()
    // The editor shows another script while the copy loads; then the load fails.
    await act(async () => root.render(<Fresh {...options} scope="script-b" />))
    await act(async () => { fail() })
    await turns()
    expect(onError).not.toHaveBeenCalled()
    vi.doUnmock('./linkedRowsCopy')
    vi.resetModules()
  })
})
