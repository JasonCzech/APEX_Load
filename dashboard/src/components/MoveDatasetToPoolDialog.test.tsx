// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { StrictMode } from 'react'
import MoveDatasetToPoolDialog from './MoveDatasetToPoolDialog'
import { takeOrphanedPools } from './scriptPoolSessionLedger'
import { invalidateDataPools } from './useDataPools'
import { setPoolSessionOwner } from './poolSessionOrphans'

// Notes for the next editor are made and given only while someone is signed in.
setPoolSessionOwner('test-user')

const confirmMock = vi.hoisted(() => vi.fn())
vi.mock('./ux/confirmAction', () => ({ confirmAction: confirmMock }))
const apiMock = vi.hoisted(() => ({
  getSharedAssetUsage: vi.fn(),
  getDataPool: vi.fn(),
  createDataPool: vi.fn(),
  importDataPoolRows: vi.fn(),
  deleteDataPool: vi.fn(),
  listDataPools: vi.fn(),
}))

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))
vi.mock('../hooks/useMaybeApi', () => ({ useMaybeApi: () => apiMock }))
vi.mock('../hooks/api/useScriptApi', () => ({ useScriptApi: () => apiMock }))

beforeAll(async () => { await import('./poolSessionDeleteCheck') })

describe('MoveDatasetToPoolDialog', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.resetAllMocks()
    apiMock.listDataPools.mockResolvedValue({ data_pools: [], count: 0 })
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('creates the data pool, imports the rows, and reports success', async () => {
    const pool = {
      id: 'pool-1',
      name: 'users',
      project_id: 'p1',
      columns: ['id'],
      created_at: '2026-11-14T00:00:00Z',
      updated_at: '2026-11-14T00:00:00Z',
    }
    apiMock.createDataPool.mockResolvedValue(pool)
    apiMock.importDataPoolRows.mockResolvedValue({ imported: 2, mode: 'replace', columns: ['id'], total: 2 })
    const onMoved = vi.fn()
    const onClose = vi.fn()

    await act(async () => {
      root.render(
        <MoveDatasetToPoolDialog
          source={{
            name: 'users',
            type: 'csv',
            strategy: 'sequential',
            first_row_header: true,
            inline_data: 'id\n1\n2\n',
          }}
          projectId="p1"
          onMoved={onMoved}
          onClose={onClose}
        />,
      )
    })

    const submit = Array.from(document.querySelectorAll('button')).find(
      btn => btn.textContent === 'Create data pool and link',
    ) as HTMLButtonElement
    await act(async () => {
      submit.click()
    })

    // The attempt names the data pool's id itself, so a lost answer can be checked by that id.
    expect(apiMock.createDataPool).toHaveBeenCalledWith({
      id: expect.stringMatching(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/),
      name: 'users',
      project_id: 'p1',
      columns: ['id'],
    })
    expect(apiMock.importDataPoolRows).toHaveBeenCalledTimes(1)
    const [poolId, file, options] = apiMock.importDataPoolRows.mock.calls[0] as [string, File, unknown]
    expect(poolId).toBe('pool-1')
    expect(file).toBeInstanceOf(File)
    // Only into the data pool exactly as created: the controller refuses the import otherwise.
    expect(options).toEqual({ mode: 'replace', delimiter: 'comma', ifUpdatedAt: '2026-11-14T00:00:00Z', ifRowsRevision: '0', ifColumns: ['id'] })
    expect(onMoved).toHaveBeenCalledWith(pool, ['id'])
  })

  it('deletes the created data pool again when the row import fails', async () => {
    const created = {
      id: 'pool-2',
      name: 'users',
      project_id: 'p1',
      columns: ['id'],
      created_at: '2026-11-14T00:00:00Z',
      updated_at: '2026-11-14T00:00:00Z',
    }
    apiMock.createDataPool.mockResolvedValue(created)
    apiMock.importDataPoolRows.mockRejectedValue(new Error('too many rows'))
    // Read back: still exactly as created, and nothing uses it.
    apiMock.getDataPool.mockResolvedValue({ data_pool: created, rows: [], total: 0, revision: '0' })
    apiMock.getSharedAssetUsage.mockResolvedValue({ project_id: 'p1', data_pools: {}, data_pool_scripts: {} })
    apiMock.deleteDataPool.mockResolvedValue({ deleted: true })
    const onMoved = vi.fn()
    const onClose = vi.fn()

    await act(async () => {
      root.render(
        <MoveDatasetToPoolDialog
          source={{
            name: 'users',
            type: 'csv',
            strategy: 'sequential',
            first_row_header: true,
            inline_data: 'id\n1\n',
          }}
          projectId="p1"
          onMoved={onMoved}
          onClose={onClose}
        />,
      )
    })

    const submit = Array.from(document.querySelectorAll('button')).find(
      btn => btn.textContent === 'Create data pool and link',
    ) as HTMLButtonElement
    await act(async () => {
      submit.click()
    })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })

    // The controller deletes it only while it is still exactly as created.
    expect(apiMock.deleteDataPool).toHaveBeenCalledWith('pool-2', { ifUpdatedAt: '2026-11-14T00:00:00Z', ifRowsRevision: '0', ifColumns: ['id'] })
    const alert = document.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain('The data pool was not created: too many rows')
    expect(onMoved).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('groups the thousands of the rows it moves and of a partial import', async () => {
    const created = { id: 'pool-big', name: 'users', project_id: 'p1', columns: ['id'], created_at: 'c3', updated_at: 'c3' }
    apiMock.createDataPool.mockResolvedValue(created)
    apiMock.importDataPoolRows.mockResolvedValue({ imported: 1000 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: created, rows: [], total: 1000, revision: '1' })
    await act(async () => {
      root.render(
        <MoveDatasetToPoolDialog
          source={{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: `id\n${Array.from({ length: 1200 }, (_, row) => row).join('\n')}\n` }}
          projectId="p1"
          onMoved={vi.fn()}
          onCreated={vi.fn(() => true)}
          onClose={vi.fn()}
        />,
      )
    })
    expect(document.body.textContent).toContain('with these 1,200 rows and 1 columns')
    const submit = Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Create data pool and link') as HTMLButtonElement
    await act(async () => { submit.click() })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(document.querySelector('[role="alert"]')?.textContent).toContain('Only 1,000 of the 1,200 rows were imported (Imported 1,000 of 1,200 rows.).')
  })

  it('keeps and records a partial row import as the move left it, and stays open', async () => {
    const created = { id: 'pool-3', name: 'users', project_id: 'p1', columns: ['id'], created_at: 'c3', updated_at: 'c3' }
    apiMock.createDataPool.mockResolvedValue(created)
    apiMock.importDataPoolRows.mockResolvedValue({ imported: 1 })
    // Read back: the one write since creation, holding the row the import stored.
    apiMock.getDataPool.mockResolvedValue({ data_pool: created, rows: [], total: 1, revision: '1' })
    apiMock.deleteDataPool.mockResolvedValue({ deleted: true })
    const onMoved = vi.fn()
    const onClose = vi.fn()
    const onCreated = vi.fn(() => true)

    await act(async () => {
      root.render(
        <MoveDatasetToPoolDialog
          source={{
            name: 'users',
            type: 'csv',
            strategy: 'sequential',
            first_row_header: true,
            inline_data: 'id\n1\n2\n',
          }}
          projectId="p1"
          onMoved={onMoved}
          onCreated={onCreated}
          onClose={onClose}
        />,
      )
    })

    const submit = Array.from(document.querySelectorAll('button')).find(
      btn => btn.textContent === 'Create data pool and link',
    ) as HTMLButtonElement
    await act(async () => {
      submit.click()
    })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })

    // Not exactly as created any more: never deleted automatically, recorded as the move left it.
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(onCreated).toHaveBeenCalledWith({ poolId: 'pool-3', name: 'users', updatedAt: 'c3', rowCount: 1, revision: '1', columns: ['id'] }, expect.any(String))
    const alert = document.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain('Only 1 of the 2 rows were imported (Imported 1 of 2 rows.). The data pool "users" stays in Test data with them')
    expect(onMoved).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('reports orphaned pool details when import and delete rollback both throw', async () => {
    const created = { id: 'pool-4', name: 'users', project_id: 'p1', columns: ['id'], created_at: 'c4', updated_at: 'c4' }
    apiMock.createDataPool.mockResolvedValue(created)
    apiMock.importDataPoolRows.mockRejectedValue(new Error('bad delimiter'))
    apiMock.getDataPool.mockResolvedValue({ data_pool: created, rows: [], total: 0, revision: '0' })
    apiMock.getSharedAssetUsage.mockResolvedValue({ project_id: 'p1', data_pools: {}, data_pool_scripts: {} })
    apiMock.deleteDataPool.mockRejectedValue(new Error('delete rejected'))
    const onMoved = vi.fn()
    const onClose = vi.fn()

    await act(async () => {
      root.render(
        <MoveDatasetToPoolDialog
          source={{
            name: 'users',
            type: 'csv',
            strategy: 'sequential',
            first_row_header: true,
            inline_data: 'id\n1\n',
          }}
          projectId="p1"
          onMoved={onMoved}
          onClose={onClose}
        />,
      )
    })

    const submit = Array.from(document.querySelectorAll('button')).find(
      btn => btn.textContent === 'Create data pool and link',
    ) as HTMLButtonElement
    await act(async () => {
      submit.click()
    })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })

    expect(apiMock.deleteDataPool).toHaveBeenCalledWith('pool-4', { ifUpdatedAt: 'c4', ifRowsRevision: '0', ifColumns: ['id'] })
    const alert = document.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain(
      'Failed to import rows (bad delimiter). The data pool "users" was not deleted automatically: deleting it failed. It stays in Test data.',
    )
    expect(onMoved).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('offers to link a data pool that already has the name, instead of creating another', async () => {
    const existing = { id: 'pool-9', name: 'Users', project_id: 'p-dup', created_at: '', updated_at: '' }
    apiMock.listDataPools.mockResolvedValue({ data_pools: [existing], count: 1 })
    const onLinkExisting = vi.fn()
    await act(async () => {
      root.render(
        <MoveDatasetToPoolDialog
          source={{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n' }}
          projectId="p-dup"
          onMoved={vi.fn()}
          onLinkExisting={onLinkExisting}
          onClose={vi.fn()}
        />,
      )
    })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(document.body.textContent).toContain('A data pool named Users already exists.')
    const create = Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Create data pool and link') as HTMLButtonElement
    expect(create.disabled).toBe(true)
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Link it instead') as HTMLButtonElement).click() })
    expect(onLinkExisting).toHaveBeenCalledWith(existing)
    expect(apiMock.createDataPool).not.toHaveBeenCalled()
  })

  it('waits for the data pool names before creating one, and says when they could not be read', async () => {
    let fail: (cause: unknown) => void = () => {}
    apiMock.listDataPools.mockReturnValue(new Promise((_, reject) => { fail = reject }))
    await act(async () => {
      root.render(
        <MoveDatasetToPoolDialog
          source={{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n' }}
          projectId="p-names-wait"
          onMoved={vi.fn()}
          onClose={vi.fn()}
        />,
      )
    })
    const create = () => Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Create data pool and link') as HTMLButtonElement
    expect(document.body.textContent).toContain("Checking the names of this project's data pools")
    expect(create().disabled).toBe(true)
    await act(async () => { fail(new Error('offline')) })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(document.body.textContent).toContain("Could not check the names of this project's data pools")
    expect(create().disabled).toBe(true)
    expect(apiMock.createDataPool).not.toHaveBeenCalled()
  })

  const source = { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n2\n' }
  const createButton = () => Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Create data pool and link') as HTMLButtonElement
  const settle = async () => { for (let turn = 0; turn < 4; turn++) await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) }) }

  it('reads the names again before creating, so a retry after a lost answer makes no second data pool', async () => {
    apiMock.listDataPools
      .mockResolvedValueOnce({ data_pools: [], count: 0 })
      .mockResolvedValue({ data_pools: [{ id: 'pool-lost', name: 'users', project_id: 'p-retry', created_at: '', updated_at: '' }], count: 1 })
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-retry" onMoved={vi.fn()} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(apiMock.createDataPool).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('A data pool named users exists now.')
  })

  it('reads back a create whose answer was lost by its id, and says so when that id does not exist', async () => {
    apiMock.createDataPool.mockRejectedValue(new Error('network down'))
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('data pool not found'), { status: 404 }))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-lost" onMoved={vi.fn()} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    expect(apiMock.getDataPool).toHaveBeenCalledWith(id, { limit: 1 })
    // Not found yet: the create may still finish, so it is not called "not created".
    expect(document.body.textContent).toContain('The data pool users was not found yet: its create may still finish.')
  })

  it('reads an attempt not found yet back again before trusting a name, and takes it as its own when it appears', async () => {
    const ours = { id: 'set-below', name: 'users', project_id: 'p-late', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    let committed = false
    apiMock.createDataPool.mockRejectedValueOnce(Object.assign(new Error('bad gateway'), { status: 502 }))
    apiMock.getDataPool.mockImplementation((id: string) => (committed
      ? Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: 0, revision: '0' })
      : Promise.reject(Object.assign(new Error('data pool not found'), { status: 404 }))))
    const onCreated = vi.fn(() => true)
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-late" onMoved={vi.fn()} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(document.body.textContent).toContain('was not found yet')
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    // The proxy's 502 hid a create that commits now: the list shows its name, but it is this attempt's.
    committed = true
    apiMock.listDataPools.mockResolvedValue({ data_pools: [{ ...ours, id }], count: 1 })
    await act(async () => { invalidateDataPools('p-late') })
    await settle()
    // Its own data pool is never a name clash.
    expect(document.body.textContent).not.toContain('already exists')
    expect(createButton().disabled).toBe(false)
    await act(async () => { createButton().click() })
    await settle()
    expect(apiMock.createDataPool).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).not.toContain('exists now')
    expect(document.body.textContent).toContain('It holds no rows yet.')
    expect(onCreated).toHaveBeenCalledWith({ poolId: id, name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }, expect.stringContaining('before the rows were imported'))
  })

  it('records the filled data pool before linking, and refuses while Source edits are waiting', async () => {
    const pool = { id: 'pool-rec', name: 'users', project_id: 'p-rec', columns: ['id'], created_at: '2026-11-17T00:00:00Z', updated_at: '2026-11-17T00:00:00Z' }
    apiMock.createDataPool.mockResolvedValue(pool)
    apiMock.importDataPoolRows.mockResolvedValue({ imported: 2 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool, rows: [], total: 2, revision: 'r9' })
    const onCreated = vi.fn()
    const onMoved = vi.fn()
    let blocker = 'Apply or reset your Source changes first.'
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-rec" onMoved={onMoved} onCreated={onCreated} editBlocker={() => blocker} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    expect(document.body.textContent).toContain('Apply or reset your Source changes first.')
    expect(apiMock.createDataPool).not.toHaveBeenCalled()
    blocker = ''
    await act(async () => { createButton().click() })
    await settle()
    // Recorded as the import leaves it (one write: revision 1), not as a later read shows it.
    expect(onCreated).toHaveBeenCalledWith({ poolId: 'pool-rec', name: 'users', updatedAt: '2026-11-17T00:00:00Z', rowCount: 2, revision: '1', columns: ['id'] }, expect.stringContaining('the editor closed before users was linked to it'))
    expect(onMoved).toHaveBeenCalledWith(pool, ['id'])
  })

  it('notes a data pool filled after the editor closed, for the next editor of the project', async () => {
    const pool = { id: 'pool-orphan', name: 'users', project_id: 'p-orphan', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    let finishImport: (value: unknown) => void = () => {}
    apiMock.createDataPool.mockResolvedValue(pool)
    apiMock.importDataPoolRows.mockReturnValue(new Promise(resolve => { finishImport = resolve }))
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool, rows: [], total: 2 })
    const onMoved = vi.fn()
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-orphan" onMoved={onMoved} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => { finishImport({ imported: 2 }) })
    await settle()
    expect(onMoved).not.toHaveBeenCalled()
    expect(takeOrphanedPools('p-orphan')).toEqual([expect.objectContaining({ pool: { poolId: 'pool-orphan', name: 'users', updatedAt: 'u1', rowCount: 2, revision: '1', columns: ['id'] }, message: expect.stringContaining('the editor closed before users was linked to it') })])
    expect(takeOrphanedPools('p-orphan')).toEqual([])
  })

  it('points the name field at the alert that the name is taken', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [{ id: 'pool-9', name: 'users', project_id: 'p-a11y', created_at: '', updated_at: '' }], count: 1 })
    await act(async () => { root.render(<StrictMode><MoveDatasetToPoolDialog source={source} projectId="p-a11y" onMoved={vi.fn()} onClose={vi.fn()} /></StrictMode>) })
    await settle()
    const input = document.querySelector('input') as HTMLInputElement
    expect(input.getAttribute('aria-invalid')).toBe('true')
    expect(document.getElementById(input.getAttribute('aria-describedby')!)?.textContent).toContain('already exists')
  })

  it('creates nothing when the names cannot be read again before creating', async () => {
    apiMock.listDataPools.mockResolvedValueOnce({ data_pools: [], count: 0 }).mockRejectedValue(new Error('offline'))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-names-fail" onMoved={vi.fn()} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(apiMock.createDataPool).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain("Could not read the names of this project's data pools, so no data pool was created: offline")
  })

  it('never takes a same-named data pool as its own after a lost answer', async () => {
    const colleagues = { id: 'pool-colleague', name: 'users', project_id: 'p-lost2', columns: ['id'], created_at: '', updated_at: 'u1', row_count: 40 }
    apiMock.listDataPools
      .mockResolvedValueOnce({ data_pools: [], count: 0 })
      .mockResolvedValueOnce({ data_pools: [], count: 0 })
      .mockResolvedValue({ data_pools: [colleagues], count: 1 })
    apiMock.createDataPool.mockRejectedValue(new Error('network down'))
    // The id this attempt sent does not exist: it did not create anything.
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('data pool not found'), { status: 404 }))
    const onCreated = vi.fn(() => true)
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-lost2" onMoved={vi.fn()} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    await settle()
    expect(onCreated).not.toHaveBeenCalled()
    expect(apiMock.importDataPoolRows).not.toHaveBeenCalled()
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('A data pool named users already exists.')
    expect(document.body.textContent).not.toContain('Import the rows into it')
  })

  it('continues a lost create it proves by its id: records it, and imports only after a fresh read shows it still empty', async () => {
    const ours = { id: 'set-below', name: 'users', project_id: 'p-proven', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: 0, revision: '0' }))
    apiMock.importDataPoolRows.mockResolvedValue({ imported: 2 })
    const onCreated = vi.fn(() => true)
    const onMoved = vi.fn()
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-proven" onMoved={onMoved} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    expect(document.body.textContent).toContain('read back by the id this attempt gave it). It holds no rows yet.')
    // Recorded as created: no rows, the creation revision.
    expect(onCreated).toHaveBeenCalledWith({ poolId: id, name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }, expect.any(String))
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Import the rows into it') as HTMLButtonElement).click() })
    await settle()
    // Imported only into the data pool as created: the controller refuses it otherwise.
    expect(apiMock.importDataPoolRows).toHaveBeenCalledWith(id, expect.any(File), { mode: 'replace', delimiter: 'comma', ifUpdatedAt: 'u1', ifRowsRevision: '0', ifColumns: ['id'] })
    expect(onMoved).toHaveBeenCalledWith({ ...ours, id }, ['id'])
    expect(onCreated).toHaveBeenLastCalledWith({ poolId: id, name: 'users', updatedAt: 'u1', rowCount: 2, revision: '1', columns: ['id'] }, expect.any(String))
  })

  it('refuses to import into its own data pool once it holds rows, and proves a retry refused as id-in-use', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-retry2', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool
      .mockRejectedValueOnce(new Error('network down'))
    let rowsNow = 0
    apiMock.getDataPool.mockImplementation((id: string) => (rowsNow < 0
      ? Promise.reject(new Error('offline'))
      : Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: rowsNow, revision: rowsNow ? '1' : '0' })))
    // The first read-back fails: the author checks again.
    rowsNow = -1
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-retry2" onMoved={vi.fn()} onCreated={() => true} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(document.body.textContent).toContain('Whether the data pool users was created is not known yet.')
    rowsNow = 0
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Check again') as HTMLButtonElement).click() })
    await settle()
    expect(document.body.textContent).toContain('It holds no rows yet.')
    // A colleague fills it before the import: nothing is replaced.
    rowsNow = 3
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Import the rows into it') as HTMLButtonElement).click() })
    await settle()
    expect(apiMock.importDataPoolRows).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Someone added rows to the data pool users since it was created, so no rows were imported.')
    // Not ours to fill or delete any more: neither is offered.
    expect(document.body.textContent).not.toContain('Delete it')
    expect(document.body.textContent).not.toContain('Import the rows into it')

    // A retry whose create is refused because its id exists: that earlier try made it.
    await act(async () => root.unmount())
    root = createRoot(container)
    rowsNow = 0
    apiMock.createDataPool.mockReset()
    apiMock.createDataPool.mockRejectedValueOnce(Object.assign(new Error('a data pool with this id already exists'), { status: 409, code: 'data_pool_id_exists' }))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-retry3" onMoved={vi.fn()} onCreated={() => true} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(document.body.textContent).toContain('read back by the id this attempt gave it')
  })

  it('deletes its own lost-create data pool only after the same checks as the editor\'s offer, and a confirm', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-del', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: 0, revision: '0' }))
    apiMock.getSharedAssetUsage.mockResolvedValue({ project_id: 'p-del', data_pools: { x: [] }, data_pool_scripts: {} })
    confirmMock.mockResolvedValue(true)
    apiMock.deleteDataPool.mockResolvedValue({})
    const onDeleted = vi.fn()
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-del" onMoved={vi.fn()} onCreated={() => true} onDeleted={onDeleted} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    // Used now: not deleted.
    apiMock.getSharedAssetUsage.mockResolvedValueOnce({ project_id: 'p-del', data_pools: { [id]: [{ id: 's', name: 'Binds', alias: 'users' }] } })
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Delete it') as HTMLButtonElement).click() })
    await settle()
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('was not deleted: Something uses it now')
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Delete it') as HTMLButtonElement).click() })
    await settle()
    // The confirm comes first, every time; the checks run after it.
    expect(confirmMock).toHaveBeenCalledTimes(2)
    expect(confirmMock).toHaveBeenLastCalledWith(expect.stringContaining('This attempt created it. It is deleted only if nothing uses it and it is still empty, exactly as it was created.'), expect.anything())
    expect(apiMock.deleteDataPool).toHaveBeenCalledWith(id, { ifUpdatedAt: 'u1', ifRowsRevision: '0', ifColumns: ['id'] })
    expect(onDeleted).toHaveBeenCalledWith(id)
  })

  it('checks after the confirm: rows added while it is open keep the data pool', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-del2', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    let rowsNow = 0
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: rowsNow, revision: rowsNow ? '1' : '0' }))
    apiMock.getSharedAssetUsage.mockResolvedValue({ project_id: 'p-del2', data_pools: {}, data_pool_scripts: {} })
    // A colleague adds rows while the author reads the question.
    confirmMock.mockImplementation(async () => { rowsNow = 3; return true })
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-del2" onMoved={vi.fn()} onCreated={() => true} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Delete it') as HTMLButtonElement).click() })
    await settle()
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Someone added rows to it since it was created: it is no longer yours to delete here.')
    expect(document.body.textContent).not.toContain('Delete it')
  })

  it('never offers to fill or delete a lost create that holds rows when read back, and records it as created', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-theirs', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: 5, revision: '5' }))
    const onCreated = vi.fn(() => true)
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-theirs" onMoved={vi.fn()} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    // The create sends no rows: these are someone else's. The baseline is the data pool as created.
    expect(onCreated).toHaveBeenCalledWith({ poolId: id, name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }, expect.any(String))
    expect(document.body.textContent).toContain('someone added rows to it since: it is no longer yours to fill or delete here')
    expect(document.body.textContent).not.toContain('Delete it')
    expect(document.body.textContent).not.toContain('Import the rows into it')
    expect(document.body.textContent).not.toContain('holds no rows')
  })

  it('never deletes a proven data pool by itself when its import fails, and refuses one changed since it was created', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-fail', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    let updatedAt = 'u1'
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: { ...ours, id, updated_at: updatedAt }, rows: [], total: 0, revision: '0' }))
    apiMock.importDataPoolRows.mockRejectedValue(new Error('the data pool changed since it was read; read it again before importing'))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-fail" onMoved={vi.fn()} onCreated={() => true} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    const importButton = () => Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Import the rows into it') as HTMLButtonElement
    await act(async () => { importButton().click() })
    await settle()
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Failed to import rows (the data pool changed since it was read; read it again before importing). The data pool "users" stays in Test data, empty as it was created.')
    expect(document.body.textContent).toContain('Delete it')
    // Renamed by a colleague meanwhile: no import at all.
    apiMock.importDataPoolRows.mockClear()
    updatedAt = 'u2'
    await act(async () => { importButton().click() })
    await settle()
    expect(apiMock.importDataPoolRows).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('changed since it was created (renamed, archived, or its columns or rows changed), so no rows were imported')
  })

  it('notes an unanswered create for the next editor when the dialog closes before it could be read back', async () => {
    let fail: (cause: unknown) => void = () => {}
    apiMock.createDataPool.mockReturnValue(new Promise((_, reject) => { fail = reject }))
    apiMock.getDataPool.mockRejectedValue(new Error('offline'))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-closed" onMoved={vi.fn()} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    await act(async () => root.unmount())
    root = createRoot(container)
    // Noted at once, even while the request runs (it may never settle).
    expect(takeOrphanedPools('p-closed')).toEqual([expect.objectContaining({ pool: expect.objectContaining({ poolId: id, unverified: true }) })])
    await act(async () => { fail(new Error('network down')) })
    await settle()
    // Read back once more after the close; it could not be, so the next editor reads it back by its id.
    expect(apiMock.getDataPool).toHaveBeenCalledWith(id, { limit: 1 })
    expect(takeOrphanedPools('p-closed')).toEqual([{ pool: { poolId: id, name: 'users', updatedAt: '', rowCount: 0, revision: '0', columns: ['id'], unverified: true, notedAt: expect.any(Number) }, message: expect.stringContaining('The editor closed before it was known whether the data pool users was created') }])
  })

  it('says why the automatic cleanup was refused, and records the data pool left behind', async () => {
    const pool = { id: 'pool-bound', name: 'users', project_id: 'p-bound', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockResolvedValue(pool)
    apiMock.importDataPoolRows.mockRejectedValue(new Error('bad file'))
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool, rows: [], total: 0, revision: '0' })
    apiMock.getSharedAssetUsage.mockResolvedValue({ project_id: 'p-bound', data_pools: {}, data_pool_scripts: {} })
    // What the controller answers when something uses the data pool now.
    apiMock.deleteDataPool.mockRejectedValue(Object.assign(new Error('data pool is bound to one or more scenarios'), { status: 409, code: 'data_pool_in_use' }))
    const onCreated = vi.fn(() => true)
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-bound" onMoved={vi.fn()} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(document.body.textContent).toContain('The data pool "users" was not deleted automatically: data pool is bound to one or more scenarios. It stays in Test data.')
    expect(onCreated).toHaveBeenCalledWith({ poolId: 'pool-bound', name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }, expect.any(String))
  })

  it('never deletes a new data pool whose import the controller refused as changed meanwhile, and records it as created', async () => {
    const pool = { id: 'pool-touched', name: 'users', project_id: 'p-touched', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockResolvedValue(pool)
    apiMock.importDataPoolRows.mockRejectedValue(Object.assign(new Error('data pool rows changed while the import was being prepared; retry the import'), { status: 409 }))
    // Even read back as created, the controller said someone touched it.
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool, rows: [], total: 0, revision: '0' })
    apiMock.getSharedAssetUsage.mockResolvedValue({ project_id: 'p-touched', data_pools: {}, data_pool_scripts: {} })
    const onCreated = vi.fn(() => true)
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-touched" onMoved={vi.fn()} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(onCreated).toHaveBeenCalledWith({ poolId: 'pool-touched', name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }, expect.any(String))
    expect(document.body.textContent).toContain('was not deleted automatically: someone changed it while the rows were being imported. It stays in Test data.')
  })

  it('never deletes a new data pool that changed since it was created, when its import failed', async () => {
    const pool = { id: 'pool-renamed', name: 'users', project_id: 'p-renamed', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockResolvedValue(pool)
    apiMock.importDataPoolRows.mockRejectedValue(new Error('network down'))
    apiMock.getDataPool.mockResolvedValue({ data_pool: { ...pool, name: 'Renamed', updated_at: 'u2' }, rows: [], total: 0, revision: '0' })
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-renamed" onMoved={vi.fn()} onCreated={() => true} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('was not deleted automatically: it changed since it was created. It stays in Test data.')
  })

  it('offers to link a proven data pool whose import answer was lost but whose rows are there', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-landed', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    let landed = false
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: landed ? 2 : 0, revision: landed ? '1' : '0' }))
    apiMock.importDataPoolRows.mockImplementation(async () => { landed = true; throw new Error('network down') })
    const onMoved = vi.fn()
    const onCreated = vi.fn(() => true)
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-landed" onMoved={onMoved} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Import the rows into it') as HTMLButtonElement).click() })
    await settle()
    // One write since it was created, holding exactly the rows sent: this import's.
    expect(onCreated).toHaveBeenLastCalledWith({ poolId: id, name: 'users', updatedAt: 'u1', rowCount: 2, revision: '1', columns: ['id'] }, expect.any(String))
    expect(document.body.textContent).toContain('The answer to importing the rows was lost, but the data pool users holds them (read back).')
    expect(document.body.textContent).not.toContain('no longer yours')
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Link users to it') as HTMLButtonElement).click() })
    expect(onMoved).toHaveBeenCalledWith({ ...ours, id }, ['id'])
  })

  it('notes an unsettled attempt for the next editor when an idle dialog is closed', async () => {
    // The read-back failed: the attempt is not settled, and the author closes the dialog.
    apiMock.createDataPool.mockRejectedValue(new Error('network down'))
    apiMock.getDataPool.mockRejectedValue(new Error('offline'))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-idle" onMoved={vi.fn()} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(document.body.textContent).toContain('Whether the data pool users was created is not known yet.')
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    await act(async () => root.unmount())
    root = createRoot(container)
    expect(takeOrphanedPools('p-idle')).toEqual([expect.objectContaining({ pool: expect.objectContaining({ poolId: id, unverified: true, notedAt: expect.any(Number), columns: ['id'] }) })])

    // Not found yet (a 404): the same.
    apiMock.createDataPool.mockReset()
    apiMock.createDataPool.mockRejectedValue(new Error('network down'))
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('data pool not found'), { status: 404 }))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-idle2" onMoved={vi.fn()} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(document.body.textContent).toContain('was not found yet')
    const second = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    await act(async () => root.unmount())
    root = createRoot(container)
    expect(takeOrphanedPools('p-idle2')).toEqual([expect.objectContaining({ pool: expect.objectContaining({ poolId: second, unverified: true, notedAt: expect.any(Number) }) })])
  })

  it('tells the editor when a cleanup deleted the data pool again', async () => {
    const pool = { id: 'pool-cleaned', name: 'users', project_id: 'p-clean', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockResolvedValue(pool)
    apiMock.importDataPoolRows.mockRejectedValue(new Error('bad file'))
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool, rows: [], total: 0, revision: '0' })
    apiMock.getSharedAssetUsage.mockResolvedValue({ project_id: 'p-clean', data_pools: {}, data_pool_scripts: {} })
    apiMock.deleteDataPool.mockResolvedValue({})
    const onDeleted = vi.fn()
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-clean" onMoved={vi.fn()} onDeleted={onDeleted} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(onDeleted).toHaveBeenCalledWith('pool-cleaned')
  })

  it('notes the data pool for the next editor only when the editor did not record it', async () => {
    const pool = { id: 'pool-once', name: 'users', project_id: 'p-once', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockResolvedValue(pool)
    apiMock.importDataPoolRows.mockResolvedValue({ imported: 2 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool, rows: [], total: 2 })
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-once" onMoved={vi.fn()} onCreated={() => true} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(takeOrphanedPools('p-once')).toEqual([])
  })

  it('never takes a write the controller refused as its own, even when the read-back looks like it', async () => {
    const pool = { id: 'pool-theirs', name: 'users', project_id: 'p-refused', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockResolvedValue(pool)
    // Refused: this import wrote nothing. Someone else's single write of two rows reads back the same as ours would.
    apiMock.importDataPoolRows.mockRejectedValue(Object.assign(new Error('the data pool changed since it was read; read it again before importing'), { status: 409, code: 'data_pool_changed' }))
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool, rows: [], total: 2, revision: '1' })
    const onCreated = vi.fn(() => true)
    const onMoved = vi.fn()
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-refused" onMoved={onMoved} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(onCreated).toHaveBeenCalledTimes(1)
    expect(onCreated).toHaveBeenCalledWith({ poolId: 'pool-theirs', name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }, expect.any(String))
    expect(onMoved).not.toHaveBeenCalled()
    expect(document.body.textContent).not.toContain('Link users to it')
    expect(apiMock.deleteDataPool).not.toHaveBeenCalled()
  })

  it('does not fill a proven data pool whose columns changed since it was created', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-cols', columns: ['other'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    // A header-only import changed its columns, moving neither updated_at nor the rows revision.
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: 0, revision: '0' }))
    const onCreated = vi.fn(() => true)
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-cols" onMoved={vi.fn()} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    // Its baseline has the columns this attempt sent, not the ones read back.
    expect(onCreated).toHaveBeenCalledWith({ poolId: id, name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }, expect.any(String))
    expect(document.body.textContent).toContain('someone changed it since: it is no longer yours to fill or delete here')
    expect(document.body.textContent).not.toContain('Import the rows into it')
  })

  it('keeps asking whether an import landed when the read-back after it failed, and answers on the next read', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-unknown', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    let reads = 0
    let landed = false
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockImplementation((id: string) => {
      reads += 1
      // The read right after the failed import fails too.
      if (landed && reads === 3) return Promise.reject(new Error('offline'))
      return Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: landed ? 2 : 0, revision: landed ? '1' : '0' })
    })
    apiMock.importDataPoolRows.mockImplementation(async () => { landed = true; throw new Error('network down') })
    const onMoved = vi.fn()
    const onCreated = vi.fn(() => true)
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-unknown" onMoved={onMoved} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Import the rows into it') as HTMLButtonElement).click() })
    await settle()
    expect(document.body.textContent).toContain('Whether the rows were imported into the data pool users is not known yet.')
    expect(document.body.textContent).not.toContain('no longer yours')
    // The import's answer was lost: the editor's record keeps the as-created baseline, never taken as landed outside this dialog.
    expect(onCreated).toHaveBeenLastCalledWith({ poolId: expect.any(String), name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }, expect.any(String))
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Check again') as HTMLButtonElement).click() })
    await settle()
    expect(document.body.textContent).toContain('holds them (read back)')
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Link users to it') as HTMLButtonElement).click() })
    expect(onMoved).toHaveBeenCalled()
  })

  it('keeps a data pool whose delete the controller refused as changed, and still tells the next editor about it', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-cas', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: 0, revision: '0' }))
    apiMock.getSharedAssetUsage.mockResolvedValue({ project_id: 'p-cas', data_pools: {}, data_pool_scripts: {} })
    confirmMock.mockResolvedValue(true)
    // Changed between the check and the delete: the controller refuses it under its lock.
    apiMock.deleteDataPool.mockRejectedValueOnce(Object.assign(new Error('the data pool changed since it was read; read it again'), { status: 409, code: 'data_pool_changed' }))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-cas" onMoved={vi.fn()} onCreated={() => false} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Delete it') as HTMLButtonElement).click() })
    await settle()
    expect(document.body.textContent).toContain('was not deleted: It changed since you created it.')
    expect(document.body.textContent).not.toContain('Delete it')
    // Nobody recorded it, so the next editor is told; a delete would forget that note.
    expect(takeOrphanedPools('p-cas')).toEqual([expect.objectContaining({ pool: expect.objectContaining({ poolId: id }) })])
  })

  it('records an import whose outcome is not known as such, and judges it by the rows the import said it stored', async () => {
    const ours = { id: 'x', name: 'users', project_id: 'p-answered', columns: ['id'], created_at: 'u1', updated_at: 'u1' }
    let reads = 0
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockImplementation((id: string) => {
      reads += 1
      if (reads === 3) return Promise.reject(new Error('offline'))
      return Promise.resolve({ data_pool: { ...ours, id }, rows: [], total: reads > 3 ? 1 : 0, revision: reads > 3 ? '1' : '0' })
    })
    // The import said it stored one of the two rows; the read after it failed.
    apiMock.importDataPoolRows.mockResolvedValue({ imported: 1 })
    const onCreated = vi.fn(() => true)
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-answered" onMoved={vi.fn()} onCreated={onCreated} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Import the rows into it') as HTMLButtonElement).click() })
    await settle()
    // The editor's record says the outcome is not known, with the rows it would hold.
    expect(onCreated).toHaveBeenLastCalledWith({ poolId: id, name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'], importUnknown: 1 }, expect.any(String))
    await act(async () => { (Array.from(document.querySelectorAll('button')).find(btn => btn.textContent === 'Check again') as HTMLButtonElement).click() })
    await settle()
    // One row, as the import said: this import's, recorded as it left it.
    expect(onCreated).toHaveBeenLastCalledWith({ poolId: id, name: 'users', updatedAt: 'u1', rowCount: 1, revision: '1', columns: ['id'] }, expect.any(String))
    expect(document.body.textContent).toContain('Only 1 of the 2 rows were imported.')
    expect(document.body.textContent).not.toContain('Someone added rows')
  })

  it('does not note a create proven after the dialog closed as unanswered', async () => {
    let fail: (cause: unknown) => void = () => {}
    let found: (value: unknown) => void = () => {}
    apiMock.createDataPool.mockReturnValue(new Promise((_, reject) => { fail = reject }))
    apiMock.getDataPool.mockReturnValue(new Promise(resolve => { found = resolve }))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-proven-closed" onMoved={vi.fn()} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    await act(async () => { fail(new Error('network down')) })
    await settle()
    // Closed while the read-back runs, then the read-back proves it.
    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => { found({ data_pool: { id, name: 'users', project_id: 'p-proven-closed', columns: ['id'], created_at: 'u1', updated_at: 'u1' }, rows: [], total: 0, revision: '0' }) })
    await settle()
    expect(takeOrphanedPools('p-proven-closed')).toEqual([{ pool: { poolId: id, name: 'users', updatedAt: 'u1', rowCount: 0, revision: '0', columns: ['id'] }, message: expect.stringContaining('before the rows were imported') }])
  })

  it('forgets the note of a create refused outright after the dialog closed, unless it retried one that may still land', async () => {
    let refuse: (cause: unknown) => void = () => {}
    apiMock.createDataPool.mockReturnValue(new Promise((_, reject) => { refuse = reject }))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-refused-closed" onMoved={vi.fn()} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await act(async () => root.unmount())
    root = createRoot(container)
    // Noted at close; then the controller refuses it outright: nothing was created.
    await act(async () => { refuse(Object.assign(new Error('data pool name is required'), { status: 400 })) })
    await settle()
    expect(takeOrphanedPools('p-refused-closed')).toEqual([])

    // A retry of an attempt not found yet, refused outright after close: the first request may still land.
    apiMock.createDataPool.mockReset()
    apiMock.createDataPool.mockRejectedValueOnce(new Error('network down'))
    apiMock.getDataPool.mockRejectedValue(Object.assign(new Error('data pool not found'), { status: 404 }))
    await act(async () => { root.render(<MoveDatasetToPoolDialog source={source} projectId="p-retry-closed" onMoved={vi.fn()} onClose={vi.fn()} />) })
    await settle()
    await act(async () => { createButton().click() })
    await settle()
    expect(document.body.textContent).toContain('was not found yet')
    apiMock.createDataPool.mockReturnValue(new Promise((_, reject) => { refuse = reject }))
    await act(async () => { createButton().click() })
    await settle()
    const id = (apiMock.createDataPool.mock.calls[0][0] as { id: string }).id
    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => { refuse(Object.assign(new Error('data pool name is required'), { status: 400 })) })
    await settle()
    expect(takeOrphanedPools('p-retry-closed')).toEqual([expect.objectContaining({ pool: expect.objectContaining({ poolId: id, unverified: true }) })])
  })
})
