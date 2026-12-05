// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { EffectiveInputsRequest, EffectiveInputsResponse } from '../types/inputs'
import { useEffectiveInputs, type EffectiveInputsState } from './useEffectiveInputs'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const getScenarioEffectiveInputsMock = vi.fn()

vi.mock('../hooks/useApi', () => ({
  useApi: () => ({ getScenarioEffectiveInputs: getScenarioEffectiveInputsMock }),
}))

vi.mock('../hooks/api/useTestApi', () => ({
  useTestApi: () => ({ getScenarioEffectiveInputs: getScenarioEffectiveInputsMock }),
}))

function Probe({
  request,
  debounceMs,
  onState,
}: {
  request: EffectiveInputsRequest | null
  debounceMs?: number
  onState: (state: EffectiveInputsState) => void
}) {
  const state = useEffectiveInputs(request, debounceMs !== undefined ? { debounceMs } : undefined)
  onState(state)
  return <div data-loading={String(state.loading)} data-error={state.error || ''} />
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
  vi.useRealTimers()
  await act(async () => {
    root.unmount()
  })
  container.remove()
})

describe('useEffectiveInputs', () => {
  it('skips when request is null', async () => {
    let latest!: EffectiveInputsState
    await act(async () => {
      root.render(<Probe request={null} onState={s => { latest = s }} />)
    })
    expect(getScenarioEffectiveInputsMock).not.toHaveBeenCalled()
    expect(latest.loading).toBe(false)
    expect(latest.data).toBeUndefined()
  })

  it('debounces and aborts superseded requests', async () => {
    vi.useFakeTimers()
    const responseB: EffectiveInputsResponse = {
      editable: true,
      fingerprint: 'fp-b',
      groups: [{ name: 'Group B', group_index: 0, script_id: 'script-b', data: [], parameters: [] }],
    }
    getScenarioEffectiveInputsMock.mockResolvedValue(responseB)

    const requestA: EffectiveInputsRequest = { project_id: 'p1', groups: [{ name: 'A', script_id: 's1' }] }
    const requestB: EffectiveInputsRequest = { project_id: 'p1', groups: [{ name: 'B', script_id: 's2' }] }

    let latest!: EffectiveInputsState
    await act(async () => {
      root.render(<Probe request={requestA} debounceMs={300} onState={s => { latest = s }} />)
    })

    await act(async () => {
      await vi.advanceTimersByTimeAsync(100)
      root.render(<Probe request={requestB} debounceMs={300} onState={s => { latest = s }} />)
    })

    expect(getScenarioEffectiveInputsMock).not.toHaveBeenCalled()

    await act(async () => {
      await vi.advanceTimersByTimeAsync(300)
    })

    expect(getScenarioEffectiveInputsMock).toHaveBeenCalledTimes(1)
    expect(getScenarioEffectiveInputsMock.mock.calls[0][0]).toEqual(requestB)
    expect(latest.loading).toBe(false)
    expect(latest.data?.groups[0].name).toBe('Group B')
  })

  it('aborts an in-flight call when a newer request starts and retries on retry()', async () => {
    let rejectFirst!: (reason?: unknown) => void
    let capturedSignal!: AbortSignal
    getScenarioEffectiveInputsMock.mockImplementationOnce((_req: EffectiveInputsRequest, opts?: { signal?: AbortSignal }) => {
      capturedSignal = opts!.signal!
      return new Promise((_, reject) => {
        rejectFirst = reject
      })
    })
    getScenarioEffectiveInputsMock.mockResolvedValueOnce({
      editable: true,
      fingerprint: 'fp-2',
      groups: [{ name: 'Latest', group_index: 0, script_id: 's2', data: [], parameters: [] }],
    })

    let latest!: EffectiveInputsState
    await act(async () => {
      root.render(<Probe request={{ project_id: 'p1', groups: [{ script_id: 's1' }] }} onState={s => { latest = s }} />)
      await Promise.resolve()
    })
    expect(getScenarioEffectiveInputsMock).toHaveBeenCalledTimes(1)
    expect(capturedSignal.aborted).toBe(false)

    await act(async () => {
      root.render(<Probe request={{ project_id: 'p1', groups: [{ script_id: 's2' }] }} onState={s => { latest = s }} />)
      await Promise.resolve()
    })
    expect(capturedSignal.aborted).toBe(true)

    await act(async () => {
      rejectFirst(new Error('stale error should be ignored'))
      await Promise.resolve()
    })
    expect(latest.error).toBeUndefined()
    expect(latest.data?.groups[0].name).toBe('Latest')
  })

  it('marks data as current only for the request it answers, from the render the request changes in', async () => {
    let resolveSecond!: (response: EffectiveInputsResponse) => void
    getScenarioEffectiveInputsMock.mockResolvedValueOnce({ editable: true, fingerprint: 'fp-a', groups: [{ name: 'A', group_index: 0, script_id: 's1', data: [], parameters: [] }] })
    getScenarioEffectiveInputsMock.mockImplementationOnce(() => new Promise(resolve => { resolveSecond = resolve }))
    const states: EffectiveInputsState[] = []
    await act(async () => {
      root.render(<Probe request={{ project_id: 'p1', groups: [{ script_id: 's1' }] }} onState={s => { states.push(s) }} />)
    })
    await act(async () => { await Promise.resolve() })
    expect(states[states.length - 1].dataIsCurrent).toBe(true)
    states.length = 0
    await act(async () => {
      root.render(<Probe request={{ project_id: 'p1', groups: [{ script_id: 's2' }] }} onState={s => { states.push(s) }} />)
    })
    // Every render for the new request, the first one included, flags the kept data as not current.
    expect(states.length).toBeGreaterThan(0)
    expect(states.every(state => state.dataIsCurrent === false)).toBe(true)
    expect(states[states.length - 1].data?.groups[0].name).toBe('A')
    await act(async () => {
      resolveSecond({ editable: true, fingerprint: 'fp-b', groups: [{ name: 'B', group_index: 0, script_id: 's2', data: [], parameters: [] }] })
      await Promise.resolve()
    })
    expect(states[states.length - 1].dataIsCurrent).toBe(true)
    expect(states[states.length - 1].data?.groups[0].name).toBe('B')
    await act(async () => {
      root.render(<Probe request={null} onState={s => { states.push(s) }} />)
    })
    expect(states[states.length - 1].dataIsCurrent).toBe(false)
  })

  it('keeps data when the same request retry fails, and clears stale data when a different request fails', async () => {
    const initial: EffectiveInputsResponse = {
      editable: true,
      fingerprint: 'fp-1',
      groups: [{ name: 'Buyers', group_index: 0, script_id: 's1', data: [], parameters: [] }],
    }
    let rejectRetry!: (error: Error) => void
    getScenarioEffectiveInputsMock.mockResolvedValueOnce(initial)
    getScenarioEffectiveInputsMock.mockImplementationOnce(() => new Promise((_, reject) => { rejectRetry = reject }))

    let latest!: EffectiveInputsState
    await act(async () => {
      root.render(<Probe request={{ project_id: 'p1', groups: [{ script_id: 's1' }] }} onState={s => { latest = s }} />)
    })
    await act(async () => {
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(latest.data?.groups).toHaveLength(1)
    expect(latest.error).toBeUndefined()

    // Retry for the same request keeps previous data while loading and after an error.
    await act(async () => {
      latest.retry()
    })
    expect(latest.loading).toBe(true)
    expect(latest.data?.groups).toHaveLength(1)
    await act(async () => {
      rejectRetry(new Error(''))
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(latest.loading).toBe(false)
    expect(latest.data?.groups).toHaveLength(1)
    expect(latest.error).toBe('Unable to load inputs.')

    // Failing after changing the request must clear stale data from the earlier request.
    let rejectChanged!: (error: Error) => void
    getScenarioEffectiveInputsMock.mockImplementationOnce(() => new Promise((_, reject) => { rejectChanged = reject }))
    await act(async () => {
      root.render(<Probe request={{ project_id: 'p1', groups: [{ script_id: 's1' }, { script_id: 's2' }] }} onState={s => { latest = s }} />)
    })
    expect(latest.loading).toBe(true)
    expect(latest.data?.groups).toHaveLength(1)
    await act(async () => {
      rejectChanged(new Error('network down'))
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(latest.data).toBeUndefined()
    expect(latest.error).toBe('network down')
    expect(latest.loading).toBe(false)

    getScenarioEffectiveInputsMock.mockResolvedValueOnce({
      editable: true,
      fingerprint: 'fp-2',
      groups: [{ name: 'Buyers', group_index: 0, script_id: 's1', data: [], parameters: [] }, { name: 'Orders', group_index: 1, script_id: 's2', data: [], parameters: [] }],
    })
    await act(async () => {
      latest.retry()
    })
    await act(async () => {
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(latest.data?.groups).toHaveLength(2)
    expect(latest.error).toBeUndefined()
  })
})
