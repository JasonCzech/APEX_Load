// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import MoveDatasetToPoolDialog from './MoveDatasetToPoolDialog'

const apiMock = vi.hoisted(() => ({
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

    expect(apiMock.createDataPool).toHaveBeenCalledWith({
      name: 'users',
      project_id: 'p1',
      columns: ['id'],
    })
    expect(apiMock.importDataPoolRows).toHaveBeenCalledTimes(1)
    const [poolId, file, options] = apiMock.importDataPoolRows.mock.calls[0] as [string, File, unknown]
    expect(poolId).toBe('pool-1')
    expect(file).toBeInstanceOf(File)
    expect(options).toEqual({ mode: 'replace', delimiter: 'comma' })
    expect(onMoved).toHaveBeenCalledWith(pool, ['id'])
  })

  it('deletes the created data pool again when the row import fails', async () => {
    apiMock.createDataPool.mockResolvedValue({
      id: 'pool-2',
      name: 'users',
      project_id: 'p1',
      columns: ['id'],
      created_at: '2026-11-14T00:00:00Z',
      updated_at: '2026-11-14T00:00:00Z',
    })
    apiMock.importDataPoolRows.mockRejectedValue(new Error('too many rows'))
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

    expect(apiMock.deleteDataPool).toHaveBeenCalledWith('pool-2')
    const alert = document.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain('The data pool was not created: too many rows')
    expect(onMoved).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('rolls back and stays open on partial row import', async () => {
    apiMock.createDataPool.mockResolvedValue({ id: 'pool-3', name: 'users' })
    apiMock.importDataPoolRows.mockResolvedValue({ imported: 1 })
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

    expect(apiMock.deleteDataPool).toHaveBeenCalledWith('pool-3')
    const alert = document.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain('The data pool was not created: Imported 1 of 2 rows.')
    expect(onMoved).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('reports orphaned pool details when import and delete rollback both throw', async () => {
    apiMock.createDataPool.mockResolvedValue({ id: 'pool-4', name: 'users' })
    apiMock.importDataPoolRows.mockRejectedValue(new Error('bad delimiter'))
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

    expect(apiMock.deleteDataPool).toHaveBeenCalledWith('pool-4')
    const alert = document.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain(
      'Failed to import rows (bad delimiter), and the empty data pool "users" could not be deleted automatically.',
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
})
