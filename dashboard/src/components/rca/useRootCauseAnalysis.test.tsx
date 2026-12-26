// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { rcaTestResponse } from './rcaTestFixture'
import { useRootCauseAnalysis, type RootCauseAnalysisModel } from './useRootCauseAnalysis'

const mocks = vi.hoisted(() => ({ api: { getRootCauseAssessment: vi.fn(), getRootCauseAnalysis: vi.fn(), requestRootCauseAnalysis: vi.fn(), cancelRootCauseAnalysis: vi.fn() } }))
vi.mock('../../hooks/useApi', () => ({ useApi: () => mocks.api }))

describe('useRootCauseAnalysis', () => {
  let container: HTMLDivElement
  let root: Root
  let current: RootCauseAnalysisModel

  function Probe({ testId, analysisId, enabled }: { testId: string; analysisId?: string; enabled: boolean }) {
    current = useRootCauseAnalysis(testId, analysisId, enabled)
    return null
  }

  beforeEach(() => {
    vi.useFakeTimers()
    container = document.createElement('div')
    root = createRoot(container)
    Object.values(mocks.api).forEach(fn => fn.mockReset())
  })

  afterEach(() => {
    act(() => root.unmount())
    vi.useRealTimers()
  })

  it('loads the latest completed analysis with its lists filled', async () => {
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse())
    await act(async () => root.render(<Probe testId="run-1" enabled />))
    expect(mocks.api.getRootCauseAssessment).toHaveBeenCalledWith('run-1', expect.objectContaining({ signal: expect.anything() }))
    expect(current.response?.assessment?.capacity).toEqual([])
    expect(current.loading).toBe(false)
  })

  it('polls a routed analysis until it ends, backing off', async () => {
    mocks.api.getRootCauseAnalysis
      .mockResolvedValueOnce({ analysis_id: 'rca-2', revision: 3, state: 'queued', presented: true })
      .mockResolvedValueOnce({ analysis_id: 'rca-2', revision: 3, state: 'running', presented: true })
      .mockResolvedValueOnce(rcaTestResponse({ analysis_id: 'rca-2', revision: 3 }))
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-2" enabled />))
    expect(current.response?.state).toBe('queued')
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(current.response?.state).toBe('running')
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(current.response?.state).toBe('running')
    await act(async () => { await vi.advanceTimersByTimeAsync(1000) })
    expect(current.response?.state).toBe('completed')
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(mocks.api.getRootCauseAnalysis).toHaveBeenCalledTimes(3)
  })

  it('keeps polling through a failed poll', async () => {
    mocks.api.getRootCauseAnalysis
      .mockResolvedValueOnce({ analysis_id: 'rca-2', revision: 3, state: 'running', presented: true })
      .mockRejectedValueOnce(new Error('controller restarting'))
      .mockResolvedValueOnce(rcaTestResponse({ analysis_id: 'rca-2', revision: 3 }))
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-2" enabled />))
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(current.error).toBe('controller restarting')
    expect(current.response?.state).toBe('running')
    await act(async () => { await vi.advanceTimersByTimeAsync(3000) })
    expect(current.response?.state).toBe('completed')
    expect(current.error).toBe('')
  })

  it('stops polling when the route moves on', async () => {
    mocks.api.getRootCauseAnalysis.mockResolvedValue({ analysis_id: 'rca-2', revision: 3, state: 'running', presented: true })
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-2" enabled />))
    await act(async () => root.render(<Probe testId="run-1" enabled={false} />))
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(mocks.api.getRootCauseAnalysis).toHaveBeenCalledTimes(1)
    expect(current.response).toBeNull()
  })

  it('keeps the shown analysis while reloading it', async () => {
    let release!: (value: unknown) => void
    mocks.api.getRootCauseAnalysis.mockResolvedValueOnce(rcaTestResponse()).mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-1" enabled />))
    expect(current.response?.analysis_id).toBe('rca-1')
    await act(async () => current.reload())
    expect(current.response?.analysis_id).toBe('rca-1')
    await act(async () => release(rcaTestResponse({ revision: 2, completed_at: '2026-10-05T12:30:00Z' })))
    expect(current.response?.completed_at).toBe('2026-10-05T12:30:00Z')
    // Another analysis starts empty.
    let releaseOther!: (value: unknown) => void
    mocks.api.getRootCauseAnalysis.mockReturnValueOnce(new Promise(resolve => { releaseOther = resolve }))
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-2" enabled />))
    expect(current.response).toBeNull()
    await act(async () => releaseOther(rcaTestResponse({ analysis_id: 'rca-2' })))
    expect(current.response?.analysis_id).toBe('rca-2')
  })

  it('keeps the analysis shown when the route comes to name it', async () => {
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse())
    await act(async () => root.render(<Probe testId="run-1" enabled />))
    const before = current.response
    let release!: (value: unknown) => void
    mocks.api.getRootCauseAnalysis.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-1" enabled />))
    expect(current.response).toBe(before)
    await act(async () => release(rcaTestResponse()))
    expect(current.response?.analysis_id).toBe('rca-1')
    // The same ID on another run is another analysis.
    mocks.api.getRootCauseAnalysis.mockReturnValueOnce(new Promise(() => undefined))
    await act(async () => root.render(<Probe testId="run-2" analysisId="rca-1" enabled />))
    expect(current.response).toBeNull()
  })

  it('says a request or a cancel is under way only for the run it is of', async () => {
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse())
    const answers: Array<(value: unknown) => void> = []
    mocks.api.requestRootCauseAnalysis.mockImplementation(() => new Promise(resolve => { answers.push(resolve) }))
    mocks.api.cancelRootCauseAnalysis.mockImplementation(() => new Promise(resolve => { answers.push(resolve) }))
    await act(async () => root.render(<Probe testId="run-1" enabled />))
    await act(async () => { void current.request(); void current.cancel('rca-2') })
    expect([current.requesting, current.cancelling]).toEqual([true, true])
    await act(async () => root.render(<Probe testId="run-2" enabled />))
    expect([current.requesting, current.cancelling]).toEqual([false, false])
    await act(async () => { void current.request() })
    await act(async () => answers[0]({ analysis_id: 'rca-9', state: 'queued', presented: true }))
    expect(current.requesting).toBe(true)
  })

  it('reports load and request failures', async () => {
    mocks.api.getRootCauseAssessment.mockRejectedValue(new Error('archive unavailable'))
    mocks.api.requestRootCauseAnalysis.mockRejectedValue(new Error('root-cause v2 is not enabled for this project'))
    await act(async () => root.render(<Probe testId="run-1" enabled />))
    expect(current.error).toBe('archive unavailable')
    let result: unknown
    await act(async () => { result = await current.request({ enrich: true }) })
    expect(result).toBeNull()
    expect(mocks.api.requestRootCauseAnalysis).toHaveBeenCalledWith('run-1', { enrich: true })
    expect(current.requestError).toBe('root-cause v2 is not enabled for this project')
  })

  it('cancels an analysis and reads it again, also when it had already ended', async () => {
    const running = { analysis_id: 'rca-2', revision: 3, state: 'running', presented: true }
    mocks.api.getRootCauseAnalysis.mockResolvedValueOnce(running).mockResolvedValueOnce({ ...running, state: 'cancelled' })
    mocks.api.cancelRootCauseAnalysis.mockResolvedValueOnce({ ...running, state: 'cancelled' })
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-2" enabled />))
    let ended: unknown
    await act(async () => { ended = await current.cancel('rca-2') })
    expect(mocks.api.cancelRootCauseAnalysis).toHaveBeenCalledWith('run-1', 'rca-2')
    expect(ended).toMatchObject({ state: 'cancelled' })
    expect(current.ended.map(item => item.analysis_id)).toEqual(['rca-2'])
    expect(current.cancelling).toBe(false)
    expect(current.response?.state).toBe('cancelled')

    mocks.api.cancelRootCauseAnalysis.mockRejectedValueOnce(Object.assign(new Error('root-cause analysis has already ended'), { status: 409 }))
    mocks.api.getRootCauseAnalysis.mockResolvedValue(rcaTestResponse({ analysis_id: 'rca-2', revision: 3 }))
    await act(async () => { ended = await current.cancel('rca-2') })
    expect(ended).toMatchObject({ state: 'completed' })
    expect(current.response?.state).toBe('completed')
    expect(current.requestError).toBe('')

    // Another run has none of them.
    await act(async () => root.render(<Probe testId="run-2" analysisId="rca-2" enabled />))
    expect(current.ended).toEqual([])
  })

  it('shows a cancelled analysis as cancelled even when reading it again fails', async () => {
    const running = { analysis_id: 'rca-2', revision: 3, state: 'running', presented: true }
    mocks.api.getRootCauseAnalysis.mockResolvedValueOnce(running).mockRejectedValue(new Error('controller restarting'))
    mocks.api.cancelRootCauseAnalysis.mockResolvedValueOnce({ ...running, state: 'cancelled' })
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-2" enabled />))
    await act(async () => { await current.cancel('rca-2') })
    expect(current.response?.state).toBe('cancelled')
    expect(current.error).toBe('controller restarting')
  })

  it('is not made pending again by a poll that was under way when it was cancelled', async () => {
    const running = { analysis_id: 'rca-2', revision: 3, state: 'running', presented: true }
    let late!: (value: unknown) => void
    mocks.api.getRootCauseAnalysis.mockResolvedValueOnce(running).mockReturnValueOnce(new Promise(resolve => { late = resolve })).mockResolvedValue({ ...running, state: 'cancelled' })
    mocks.api.cancelRootCauseAnalysis.mockResolvedValueOnce({ ...running, state: 'cancelled' })
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-2" enabled />))
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    await act(async () => { await current.cancel('rca-2') })
    await act(async () => late(running))
    expect(current.response?.state).toBe('cancelled')
  })

  it('reports a cancel that failed and keeps the analysis shown', async () => {
    mocks.api.getRootCauseAnalysis.mockResolvedValue({ analysis_id: 'rca-2', revision: 3, state: 'running', presented: true })
    mocks.api.cancelRootCauseAnalysis.mockRejectedValue(Object.assign(new Error('failed to cancel root-cause analysis'), { status: 503 }))
    await act(async () => root.render(<Probe testId="run-1" analysisId="rca-2" enabled />))
    let ended: unknown
    await act(async () => { ended = await current.cancel('rca-2') })
    expect(ended).toBeNull()
    expect(current.cancelError).toEqual({ analysisId: 'rca-2', text: 'failed to cancel root-cause analysis' })
    expect(current.response?.state).toBe('running')
    // It is polled on, even through an outage, until it ends.
    mocks.api.getRootCauseAnalysis.mockRejectedValueOnce(new Error('controller restarting'))
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    mocks.api.getRootCauseAnalysis.mockResolvedValue(rcaTestResponse({ analysis_id: 'rca-2', revision: 3 }))
    await act(async () => { await vi.advanceTimersByTimeAsync(4000) })
    expect(current.response?.state).toBe('completed')
  })
})
