// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useEffectiveMetricSlaDefaults, useMetricSlaCatalog, type MetricSlaQueryState } from './useMetricSlaCatalog'

const request = vi.hoisted(() => vi.fn())
vi.mock('../hooks/apiClient', () => ({ request }))
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLElement; let root: Root
let state: MetricSlaQueryState<unknown>
beforeEach(() => { request.mockReset(); container = document.createElement('div'); root = createRoot(container) })
afterEach(async () => { await act(async () => root.unmount()) })

function Probe({ projectId }: { projectId?: string }) { state = useMetricSlaCatalog(projectId); return null }
function ScenarioProbe({ scenarioId }: { scenarioId?: string }) { state = useEffectiveMetricSlaDefaults(scenarioId); return null }
const deferred = <T,>() => { let resolve!: (value: T) => void; let reject!: (error: unknown) => void; const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej }); return { promise, resolve, reject } }

it('loads a project catalogue, and asks for nothing without a project', async () => {
  await act(async () => root.render(<Probe />))
  expect(request).not.toHaveBeenCalled()
  expect(state).toMatchObject({ data: undefined, loading: false, error: '' })
  request.mockResolvedValueOnce({ defaults: [], monitoring_enabled: true })
  await act(async () => root.render(<Probe projectId="proj a" />))
  expect(request).toHaveBeenCalledWith('/projects/proj%20a/metric-slas', expect.objectContaining({ signal: expect.any(AbortSignal) }))
  expect(state).toMatchObject({ data: { defaults: [], monitoring_enabled: true }, loading: false, error: '' })
})

it('discards a response for a project that is no longer selected and aborts its request', async () => {
  const first = deferred<unknown>(); const second = deferred<unknown>()
  request.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
  await act(async () => root.render(<Probe projectId="a" />))
  expect(state.loading).toBe(true)
  const firstSignal = request.mock.calls[0][1].signal as AbortSignal
  await act(async () => root.render(<Probe projectId="b" />))
  expect(firstSignal.aborted).toBe(true)
  await act(async () => { first.resolve({ defaults: ['stale'] }) })
  expect(state.data).toBeUndefined()
  await act(async () => { second.resolve({ defaults: ['fresh'] }) })
  expect(state.data).toEqual({ defaults: ['fresh'] })
})

it('reports a failure as an error, never as an empty catalogue, and retries on request', async () => {
  request.mockRejectedValueOnce(new Error('403 forbidden')).mockResolvedValueOnce({ defaults: [] })
  await act(async () => root.render(<Probe projectId="a" />))
  expect(state.data).toBeUndefined()
  expect(state.error).toContain('403 forbidden')
  expect(state.loading).toBe(false)
  await act(async () => state.retry())
  expect(request).toHaveBeenCalledTimes(2)
  expect(state).toMatchObject({ data: { defaults: [] }, error: '' })
})

it('aborts on unmount and loads a scenario preview from its own route', async () => {
  const pending = deferred<unknown>()
  request.mockReturnValueOnce(pending.promise)
  await act(async () => root.render(<ScenarioProbe scenarioId="scn/1" />))
  expect(request).toHaveBeenCalledWith('/scenarios/scn%2F1/metric-slas', expect.anything())
  const signal = request.mock.calls[0][1].signal as AbortSignal
  await act(async () => root.unmount())
  expect(signal.aborted).toBe(true)
  root = createRoot(container)
})
