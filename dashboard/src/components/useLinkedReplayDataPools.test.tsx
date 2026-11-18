// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { LinkedReplayPools } from './linkedDataPoolReplay'
import { clearLinkedDataPoolReads } from './useLinkedDataPool'
import { linkedReplayPoolOf, useLinkedReplayDataPools } from './useLinkedDataPool'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const getDataPoolMock = vi.fn()

vi.mock('../hooks/useApi', () => ({
  useApi: () => ({ getDataPool: getDataPoolMock }),
}))

vi.mock('../hooks/api/useScriptApi', () => ({
  useScriptApi: () => ({ getDataPool: getDataPoolMock }),
}))

let latest: LinkedReplayPools | undefined
function Probe({ ids, refresh }: { ids: string[]; refresh: number }) {
  latest = useLinkedReplayDataPools('project-1', ids, refresh)
  return null
}

describe('useLinkedReplayDataPools', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    latest = undefined
    getDataPoolMock.mockReset()
    clearLinkedDataPoolReads()
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('reads each linked data pool with its run columns active row count, and reads again on a refresh', async () => {
    let archived = true
    getDataPoolMock.mockImplementation(async (id: string) => {
      if (id === 'pool-gone') throw Object.assign(new Error('not found'), { status: 404 })
      if (id === 'pool-flaky') throw new Error('network down')
      if (id === 'pool-other') return { data_pool: { id, name: 'Elsewhere', project_id: 'project-2' }, rows: [], run_columns: { columns: [], row_columns: [], empty_columns: [], active_rows: 4, scanned_rows: 4, complete: true } }
      // Nine stored rows, every one consumed: a run reads none.
      return { data_pool: { id, name: 'Customers', project_id: 'project-1', ...(archived ? { archived_at: '2026-11-01T00:00:00Z' } : {}) }, rows: [], total: 9, run_columns: { columns: ['email'], row_columns: ['email'], empty_columns: [], active_rows: 0, scanned_rows: 9, complete: true } }
    })
    const ids = ['pool-flaky', 'pool-gone', 'pool-here', 'pool-other']
    await act(async () => root.render(<Probe ids={ids} refresh={0} />))
    await act(async () => { await Promise.resolve() })
    expect(getDataPoolMock).toHaveBeenCalledWith('pool-here', expect.objectContaining({ runColumns: true }))
    expect(latest?.get('pool-here')).toEqual({ name: 'Customers', archived: true, activeRows: 0 })
    expect(latest?.get('pool-gone')).toBeNull()
    expect(latest?.get('pool-other')).toBeNull()
    expect(latest?.has('pool-flaky')).toBe(false)

    // Restored in Test data: the next read, on a refresh, no longer refuses it.
    archived = false
    await act(async () => root.render(<Probe ids={ids} refresh={1} />))
    await act(async () => { await Promise.resolve() })
    expect(latest?.get('pool-here')).toEqual({ name: 'Customers', archived: false, activeRows: 0 })
    expect(getDataPoolMock).toHaveBeenCalledTimes(8)
  })

  it('leaves the count unknown when the scan stopped before every row, unless it found none active', () => {
    const pool = { id: 'p', name: 'Big', project_id: 'project-1', created_at: '', updated_at: '' }
    const facts = (active: number, complete: boolean) => ({ columns: [], row_columns: [], empty_columns: [], active_rows: active, scanned_rows: 50000, complete })
    expect(linkedReplayPoolOf({ data_pool: pool, run_columns: facts(1204, true) }, 'project-1')).toEqual({ name: 'Big', archived: false, activeRows: 1204 })
    expect(linkedReplayPoolOf({ data_pool: pool, run_columns: facts(50000, false) }, 'project-1')?.activeRows).toBeNull()
    expect(linkedReplayPoolOf({ data_pool: pool, run_columns: facts(0, false) }, 'project-1')?.activeRows).toBe(0)
    expect(linkedReplayPoolOf({ data_pool: pool }, 'project-1')?.activeRows).toBeNull()
  })

  it('reads nothing for a script with no links', async () => {
    await act(async () => root.render(<Probe ids={[]} refresh={0} />))
    expect(latest).toBeUndefined()
    expect(getDataPoolMock).not.toHaveBeenCalled()
  })
})
