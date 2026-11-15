// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import MoveDatasetToPoolDialog from './MoveDatasetToPoolDialog'

const apiMock = vi.hoisted(() => ({
  createDataPool: vi.fn(),
  importDataPoolRows: vi.fn(),
  deleteDataPool: vi.fn(),
}))

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

describe('MoveDatasetToPoolDialog', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.resetAllMocks()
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
      btn => btn.textContent === 'Create data pool',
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
    expect(onMoved).toHaveBeenCalledWith(pool)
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
      btn => btn.textContent === 'Create data pool',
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
      btn => btn.textContent === 'Create data pool',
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
      btn => btn.textContent === 'Create data pool',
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

  it('warns when a for_each loop iterates the dataset', async () => {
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
          hasForEachConsumer
          onMoved={vi.fn()}
          onClose={vi.fn()}
        />,
      )
    })

    const note = document.querySelector('[role="status"]')
    expect(note?.textContent).toContain('One or more for_each loops iterate users.')
  })
})
