// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDataSource } from '../types/scripts'
import { linkedDatasetFor } from './linkedDatasetModel'
import { clearLinkedDataPoolReads, nextLinkedDataPoolRefresh, useLinkedDataPool } from './useLinkedDataPool'
import type { LinkedColumns } from './referenceScopeModel'
import { useLinkedDataPools } from './useLinkedDataPools'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = vi.hoisted(() => ({ getDataPool: vi.fn() }))
vi.mock('../hooks/useMaybeApi', () => ({ useMaybeApi: () => apiMock }))
vi.mock('../hooks/api/useScriptApi', () => ({ useScriptApi: () => apiMock }))

const pool = (id: string, name: string, extra: Record<string, unknown> = {}) => ({ id, name, project_id: 'p', columns: ['id'], created_at: '', updated_at: '', ...extra })

let seen: LinkedColumns = {}
function Probe({ sources, refreshKey = 0, withView = false }: { sources: ScriptDataSource[]; refreshKey?: number; withView?: boolean }) {
  seen = useLinkedDataPools('p', sources, refreshKey)
  return withView ? <View poolId={sources[0]?.pool_id} refreshKey={refreshKey} /> : null
}
function View({ poolId, refreshKey }: { poolId?: string; refreshKey: number }) {
  useLinkedDataPool('p', poolId, refreshKey)
  return null
}

let container: HTMLDivElement
let root: Root
beforeEach(() => {
  vi.resetAllMocks()
  // Finished reads are kept for reuse; each case starts from none.
  clearLinkedDataPoolReads()
  seen = {}
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
})
const flush = async () => { await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) }) }

describe('useLinkedDataPools', () => {
  it('gives each link its data pool\'s columns now, and leaves out links it cannot read', async () => {
    apiMock.getDataPool.mockImplementation((id: string) => {
      if (id === 'pool-1') return Promise.resolve({ data_pool: pool('pool-1', 'Customers', { columns: ['id', 'newcol'] }), rows: [{ id: 'r', pool_id: 'pool-1', data: { id: '1' } }], total: 1 })
      if (id === 'pool-2') return Promise.resolve({ data_pool: pool('pool-2', 'Elsewhere', { project_id: 'other' }), rows: [], total: 0 })
      return Promise.reject(Object.assign(new Error('unavailable'), { status: 503 }))
    })
    const sources = [
      linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'Users', ['id', 'removed']),
      linkedDatasetFor({ id: 'pool-2', name: 'Elsewhere' }, 'other', ['x']),
      linkedDatasetFor({ id: 'pool-3', name: 'Down' }, 'down', ['y']),
      { name: 'plain', type: 'csv', strategy: 'sequential', first_row_header: true, columns: ['a'] },
    ]
    await act(async () => { root.render(<Probe sources={sources} />) })
    await flush()
    // Every row previewed (total 1), so the saved column removed is gone; the data pool's name is current.
    expect(seen).toEqual({ users: expect.objectContaining({ columns: ['id', 'newcol'], poolName: 'Customers' }) })
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(3)
  })

  it('shares a read with the linked dataset view, and reads again on refresh', async () => {
    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customers', { columns: ['id'] }), rows: [], total: 0 })
    const sources = [linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['id'])]
    await act(async () => { root.render(<Probe sources={sources} withView />) })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(1)
    expect(seen).toEqual({ users: expect.objectContaining({ columns: ['id'], poolName: 'Customers' }) })

    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customers', { columns: ['id', 'tier'] }), rows: [], total: 0 })
    await act(async () => { root.render(<Probe sources={sources} refreshKey={nextLinkedDataPoolRefresh()} withView />) })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(2)
    expect(seen).toEqual({ users: expect.objectContaining({ columns: ['id', 'tier'], poolName: 'Customers' }) })
  })

  it('takes the view\'s successful Try again after a failed read, instead of keeping the saved list', async () => {
    apiMock.getDataPool.mockRejectedValueOnce(Object.assign(new Error('unavailable'), { status: 503 }))
    const sources = [linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['id'])]
    let reload = () => {}
    function Retry() {
      seen = useLinkedDataPools('p', sources, 0)
      reload = useLinkedDataPool('p', 'pool-1', 0).reload
      return null
    }
    await act(async () => { root.render(<Retry />) })
    await flush()
    expect(seen).toEqual({})
    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customers', { columns: ['id', 'tier'] }), rows: [], total: 0 })
    await act(async () => { reload() })
    await flush()
    expect(seen).toEqual({ users: expect.objectContaining({ columns: ['id', 'tier'], poolName: 'Customers' }) })
  })

  it('never lets an older read that finishes late replace a newer one, and applies each read once', async () => {
    let finishOld: (value: unknown) => void = () => {}
    apiMock.getDataPool
      .mockReturnValueOnce(new Promise(resolve => { finishOld = resolve }))
      .mockResolvedValueOnce({ data_pool: pool('pool-late', 'Customers', { columns: ['id', 'new'] }), rows: [], total: 0 })
    const sources = [linkedDatasetFor({ id: 'pool-late', name: 'Customers' }, 'users', ['id'])]
    let renders = 0
    function Counted({ refreshKey }: { refreshKey: number }) {
      renders += 1
      seen = useLinkedDataPools('p', sources, refreshKey)
      return null
    }
    await act(async () => { root.render(<Counted refreshKey={0} />) })
    await act(async () => { root.render(<Counted refreshKey={nextLinkedDataPoolRefresh()} />) })
    await flush()
    expect(seen).toEqual({ users: expect.objectContaining({ columns: ['id', 'new'], poolName: 'Customers' }) })
    const settled = renders
    // The first read, started before the refresh, answers last with old columns.
    await act(async () => { finishOld({ data_pool: pool('pool-late', 'Customers', { columns: ['id', 'old'] }), rows: [], total: 0 }) })
    await flush()
    expect(seen).toEqual({ users: expect.objectContaining({ columns: ['id', 'new'], poolName: 'Customers' }) })
    expect(renders).toBe(settled)
  })

  it('keeps the view and the reference scope on one read after a Try again', async () => {
    apiMock.getDataPool.mockRejectedValueOnce(Object.assign(new Error('unavailable'), { status: 503 }))
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-shared', 'Customers', { columns: ['id'] }), rows: [], total: 0 })
    const sources = [linkedDatasetFor({ id: 'pool-shared', name: 'Customers' }, 'users', ['id'])]
    let reload = () => {}
    function Both({ refreshKey }: { refreshKey: number }) {
      seen = useLinkedDataPools('p', sources, refreshKey)
      reload = useLinkedDataPool('p', 'pool-shared', refreshKey).reload
      return null
    }
    await act(async () => { root.render(<Both refreshKey={0} />) })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(1)
    await act(async () => { reload() })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(2)
    expect(seen).toEqual({ users: expect.objectContaining({ columns: ['id'], poolName: 'Customers' }) })
    // A later refresh: one request for both.
    await act(async () => { root.render(<Both refreshKey={nextLinkedDataPoolRefresh()} />) })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(3)
  })

  it('reads only the new data pool when a link is added, and nothing when one is removed', async () => {
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: pool(id, id, { columns: ['id'] }), rows: [], total: 0 }))
    const first = linkedDatasetFor({ id: 'pool-a', name: 'A' }, 'a', ['id'])
    const second = linkedDatasetFor({ id: 'pool-b', name: 'B' }, 'b', ['id'])
    await act(async () => { root.render(<Probe sources={[first]} />) })
    await flush()
    await act(async () => { root.render(<Probe sources={[first, second]} />) })
    await flush()
    expect(apiMock.getDataPool.mock.calls.map(call => call[0])).toEqual(['pool-a', 'pool-b'])
    expect(Object.keys(seen).sort()).toEqual(['a', 'b'])
    await act(async () => { root.render(<Probe sources={[second]} />) })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(2)
    expect(Object.keys(seen)).toEqual(['b'])
  })
})
