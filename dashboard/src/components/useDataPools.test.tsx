// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { SharedDataPool } from '../types'
import { invalidateDataPools, useDataPools, type DataPoolsState } from './useDataPools'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const listDataPoolsMock = vi.fn()

vi.mock('../hooks/useApi', () => ({
  useApi: () => ({ listDataPools: listDataPoolsMock }),
}))

vi.mock('../hooks/api/useScriptApi', () => ({
  useScriptApi: () => ({ listDataPools: listDataPoolsMock }),
}))

function pool(id: string, name: string, archivedAt?: string): SharedDataPool {
  return {
    id,
    project_id: 'project-1',
    name,
    columns: ['email'],
    archived_at: archivedAt,
    created_at: '',
    updated_at: '',
  }
}

function Probe({ projectId, onState }: { projectId: string | undefined; onState: (state: DataPoolsState) => void }) {
  const state = useDataPools(projectId)
  onState(state)
  return (
    <div data-loading={String(state.loading)} data-error={state.error}>
      {state.activePools.map(item => item.name).join(',')}
    </div>
  )
}

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

let container: HTMLElement
let root: Root

beforeEach(() => {
  vi.clearAllMocks()
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(async () => {
  await act(async () => {
    root.unmount()
  })
  container.remove()
})

describe('useDataPools', () => {
  it('does not fetch when projectId is empty or undefined', async () => {
    let latest: DataPoolsState | null = null
    await act(async () => {
      root.render(<Probe projectId={undefined} onState={s => { latest = s }} />)
    })
    await flush()
    expect(listDataPoolsMock).not.toHaveBeenCalled()
    expect(latest!.pools).toEqual([])
    expect(latest!.loading).toBe(false)
    expect(latest!.loaded).toBe(false)
    expect(latest!.nameOf('pool-1')).toBeUndefined()
  })

  it('deduplicates concurrent consumers, filters activePools, and preserves archived names in nameOf', async () => {
    let resolveFetch!: (value: { data_pools: SharedDataPool[] }) => void
    listDataPoolsMock.mockImplementationOnce(() => new Promise(resolve => { resolveFetch = resolve }))

    let first!: DataPoolsState
    let second!: DataPoolsState
    await act(async () => {
      root.render(
        <>
          <Probe projectId="project-dedupe" onState={s => { first = s }} />
          <Probe projectId="project-dedupe" onState={s => { second = s }} />
        </>,
      )
    })

    expect(listDataPoolsMock).toHaveBeenCalledTimes(1)
    expect(listDataPoolsMock).toHaveBeenCalledWith('project-dedupe', true)
    expect(first.loading).toBe(true)

    await act(async () => {
      resolveFetch({
        data_pools: [
          pool('pool-active', 'Customers'),
          pool('pool-archived', 'Legacy Users', '2026-01-01T00:00:00Z'),
        ],
      })
    })
    await flush()

    expect(first.loading).toBe(false)
    expect(first.loaded).toBe(true)
    expect(first.pools).toHaveLength(2)
    expect(first.activePools.map(p => p.id)).toEqual(['pool-active'])
    expect(first.nameOf('pool-archived')).toBe('Legacy Users')
    expect(second.activePools.map(p => p.id)).toEqual(['pool-active'])
  })

  it('reuses cached pools for late-mounting consumers until invalidated', async () => {
    listDataPoolsMock.mockResolvedValueOnce({ data_pools: [pool('pool-1', 'Initial')] })

    let state!: DataPoolsState
    await act(async () => {
      root.render(<Probe projectId="project-cache" onState={s => { state = s }} />)
    })
    await flush()
    expect(listDataPoolsMock).toHaveBeenCalledTimes(1)
    expect(state.nameOf('pool-1')).toBe('Initial')

    let late!: DataPoolsState
    await act(async () => {
      root.render(
        <>
          <Probe projectId="project-cache" onState={s => { state = s }} />
          <Probe projectId="project-cache" onState={s => { late = s }} />
        </>,
      )
    })
    await flush()
    expect(listDataPoolsMock).toHaveBeenCalledTimes(1)
    expect(late.nameOf('pool-1')).toBe('Initial')

    listDataPoolsMock.mockResolvedValueOnce({ data_pools: [pool('pool-1', 'Renamed'), pool('pool-2', 'Orders')] })
    await act(async () => {
      invalidateDataPools('project-cache')
    })
    await flush()

    expect(listDataPoolsMock).toHaveBeenCalledTimes(2)
    expect(state.nameOf('pool-1')).toBe('Renamed')
    expect(late.activePools.map(p => p.id)).toEqual(['pool-1', 'pool-2'])
  })

  it('captures load errors without retrying infinitely and recovers on refresh()', async () => {
    listDataPoolsMock.mockRejectedValueOnce(new Error('Pool backend unavailable'))

    let state!: DataPoolsState
    await act(async () => {
      root.render(<Probe projectId="project-err" onState={s => { state = s }} />)
    })
    await flush()

    expect(listDataPoolsMock).toHaveBeenCalledTimes(1)
    expect(state.loading).toBe(false)
    expect(state.loaded).toBe(false)
    expect(state.error).toContain('Pool backend unavailable')

    listDataPoolsMock.mockResolvedValueOnce({ data_pools: [pool('pool-recovered', 'Recovered')] })
    await act(async () => {
      await state.refresh()
    })
    await flush()

    expect(listDataPoolsMock).toHaveBeenCalledTimes(2)
    expect(state.error).toBe('')
    expect(state.loaded).toBe(true)
    expect(state.activePools.map(p => p.id)).toEqual(['pool-recovered'])
  })

  it('keeps the list when a reload fails', async () => {
    listDataPoolsMock.mockResolvedValueOnce({ data_pools: [pool('pool-1', 'Existing')] })

    let state!: DataPoolsState
    await act(async () => {
      root.render(<Probe projectId="project-reload-err" onState={s => { state = s }} />)
    })
    await flush()

    expect(state.loaded).toBe(true)
    expect(state.activePools.map(p => p.id)).toEqual(['pool-1'])

    listDataPoolsMock.mockRejectedValueOnce(new Error('Pool reload unavailable'))
    await act(async () => {
      invalidateDataPools('project-reload-err')
    })
    await flush()

    expect(listDataPoolsMock).toHaveBeenCalledTimes(2)
    expect(state.loading).toBe(false)
    expect(state.loaded).toBe(true)
    expect(state.error).toContain('Pool reload unavailable')
    expect(state.pools.map(p => p.id)).toEqual(['pool-1'])
    expect(state.activePools.map(p => p.id)).toEqual(['pool-1'])
  })
})
