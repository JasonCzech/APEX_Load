// @vitest-environment jsdom
import { act, useMemo, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { ReportRootCauseSummary } from '../../types/rca'
import { rcaTestResponse, rcaTestSummary } from './rcaTestFixture'
import { rcaSummaryWithLatest, useRootCauseSummary } from './useRootCauseSummary'

const mocks = vi.hoisted(() => ({ api: { getRootCauseAnalysis: vi.fn() } }))
vi.mock('../../hooks/useApi', () => ({ useApi: () => mocks.api }))

afterEach(() => {
  vi.useRealTimers()
  mocks.api.getRootCauseAnalysis.mockReset()
})

function Probe({ summary, onSettled, seen }: { summary?: ReportRootCauseSummary; onSettled: () => void; seen: (s?: ReportRootCauseSummary) => void }) {
  seen(useRootCauseSummary('run-1', summary, onSettled))
  return null
}

describe('useRootCauseSummary', () => {
  it('polls a queued analysis until it ends, then reports it and settles', async () => {
    vi.useFakeTimers()
    const pending = rcaTestSummary({ state: 'queued', analysis_id: undefined, outcome: undefined, top_hypothesis: undefined, latest: { analysis_id: 'rca-1', revision: 2, state: 'queued', created_at: '2026-10-05T12:10:00Z' } })
    mocks.api.getRootCauseAnalysis
      .mockResolvedValueOnce({ analysis_id: 'rca-1', revision: 2, state: 'running', presented: true })
      .mockResolvedValueOnce(rcaTestResponse())
    const onSettled = vi.fn()
    let latest: ReportRootCauseSummary | undefined
    const div = document.createElement('div')
    const root = createRoot(div)
    await act(async () => root.render(<Probe summary={pending} onSettled={onSettled} seen={s => { latest = s }} />))
    expect(latest?.state).toBe('queued')
    await act(async () => { await vi.advanceTimersByTimeAsync(3000) })
    expect(mocks.api.getRootCauseAnalysis).toHaveBeenCalledWith('run-1', 'rca-1', expect.anything())
    expect(latest?.state).toBe('running')
    expect(onSettled).not.toHaveBeenCalled()
    await act(async () => { await vi.advanceTimersByTimeAsync(4500) })
    expect(latest).toMatchObject({ state: 'completed', analysis_id: 'rca-1', outcome: 'supported' })
    expect(onSettled).toHaveBeenCalledTimes(1)
    act(() => root.unmount())
  })

  it('names the hypothesis the server leads with', () => {
    const response = rcaTestResponse({ analysis_id: 'rca-2', revision: 3 })
    const [first, second] = response.view!.hypotheses
    response.view!.hypotheses = [second, first]
    expect(rcaSummaryWithLatest(rcaTestSummary(), response)!.top_hypothesis).toMatchObject({ id: second.id, rank: second.rank })
  })

  it('does not go back to a queued analysis it saw end when an older one is accepted', async () => {
    vi.useFakeTimers()
    // The page: a pinned older analysis whose cause was accepted since the report was
    // read, so that each copy of it read makes another summary, still queued.
    const report = rcaTestSummary({ state: 'queued', analysis_id: 'rca-1', revision: 1, latest: { analysis_id: 'rca-2', revision: 2, state: 'queued', created_at: '2026-10-05T12:10:00Z' } })
    const pinned = () => {
      const response = rcaTestResponse({ analysis_id: 'rca-1', revision: 1 })
      response.view!.hypotheses = response.view!.hypotheses.map(h => h.id === report.top_hypothesis!.id ? { ...h, accepted: { text: 'Accepted', reason: 'Known', by: 'admin', expires_at: '2027-01-01T00:00:00Z' } as never } : h)
      return response
    }
    mocks.api.getRootCauseAnalysis.mockImplementation(async () => rcaTestResponse({ analysis_id: 'rca-2', revision: 2 }))
    const settles = vi.fn()
    let latest: ReportRootCauseSummary | undefined
    function Page() {
      const [response, setResponse] = useState(pinned)
      const input = useMemo(() => rcaSummaryWithLatest(report, response), [response])
      latest = useRootCauseSummary('run-1', input, () => {
        settles()
        setResponse(pinned())
      })
      return null
    }
    const root = createRoot(document.createElement('div'))
    await act(async () => root.render(<Page />))
    expect(latest?.state).toBe('queued')
    for (let i = 0; i < 10; i++) await act(async () => { await vi.advanceTimersByTimeAsync(3000) })
    expect(mocks.api.getRootCauseAnalysis).toHaveBeenCalledTimes(1)
    expect(settles).toHaveBeenCalledTimes(1)
    expect(latest).toMatchObject({ state: 'completed', analysis_id: 'rca-2' })
    act(() => root.unmount())
  })

  it('does not poll a settled summary', async () => {
    vi.useFakeTimers()
    const div = document.createElement('div')
    const root = createRoot(div)
    await act(async () => root.render(<Probe summary={rcaTestSummary()} onSettled={vi.fn()} seen={() => undefined} />))
    await act(async () => { await vi.advanceTimersByTimeAsync(20000) })
    expect(mocks.api.getRootCauseAnalysis).not.toHaveBeenCalled()
    act(() => root.unmount())
  })
})
