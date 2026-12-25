// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RcaWriteUp as WriteUp } from '../../types/rca'
import RootCausePanel from './RootCausePanel'
import { normalizeRcaAssessment } from './rcaModel'
import { rcaTestReportView, rcaTestResponse } from './rcaTestFixture'

const mocks = vi.hoisted(() => ({
  create: vi.fn(),
  api: { getRootCauseCritiques: vi.fn(async () => ({ critiques: [] })), getRootCauseWindowLinks: vi.fn(async () => ({ links: [] })), getRootCauseCharts: vi.fn(async () => ({ charts: [] })) },
}))
vi.mock('../../hooks/api/rcaWriteUpApi', () => ({ rcaWriteUpApi: { create: mocks.create } }))
vi.mock('../../hooks/api/rcaVerdictsApi', () => ({ rcaVerdictsApi: { list: vi.fn(async () => []), accepted: vi.fn(async () => []) } }))
vi.mock('../../hooks/useApi', () => ({ useApi: () => mocks.api }))

const writeUp: WriteUp = { analysis_id: 'rca-1', revision: 2, headline: 'Headline.', narrative: 'Checkout p95 latency rose by 300 ms [anomaly-sym].', source: 'model', provider: 'anthropic', model: 'fake-1', attempts: 1, check: { ok: true, check_version: 2, references: ['anomaly-sym'], numbers: 1, issues: [] } }

describe('RcaWriteUp', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    mocks.create.mockReset()
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const draw = async (narrate: boolean | undefined, canAnalyze = true) => {
    const response = rcaTestResponse({ view: rcaTestReportView(), narrate })
    const model = { response: { ...response, assessment: normalizeRcaAssessment(response.assessment!) }, loading: false, error: '', requesting: false, requestError: '', request: vi.fn(), cancelling: false, cancel: vi.fn(), ended: [], reload: vi.fn() }
    await act(async () => { root.render(<RootCausePanel testId="run-1" model={model as never} report={null} history={[]} canAnalyze={canAnalyze} route={{}} onRouteChange={vi.fn()} />) })
  }
  const section = () => container.querySelector('[aria-label="AI write-up"]')
  const ask = async () => act(async () => { section()!.querySelector('button')!.click() })

  it('is offered only where the project and the policy allow it, to those who analyze', async () => {
    await draw(undefined)
    expect(section()).toBeNull()
    await draw(true, false)
    expect(section()).toBeNull()
    await draw(true)
    expect(section()?.textContent).toContain('AI provider your administrator configured')
    expect(mocks.create).not.toHaveBeenCalled()
  })

  it('shows a checked text as the model’s', async () => {
    mocks.create.mockResolvedValue(writeUp)
    await draw(true)
    await ask()
    expect(mocks.create).toHaveBeenCalledWith('run-1', 'rca-1', expect.any(AbortSignal))
    expect(section()?.textContent).toContain(writeUp.narrative)
    expect(section()?.textContent).toContain('Written by fake-1')
  })

  it('says why there is no text of the model’s, and shows none', async () => {
    mocks.create.mockResolvedValue({ ...writeUp, source: 'analysis', reason: 'no text of the model’s passed the narration check' })
    await draw(true)
    await ask()
    expect(section()?.textContent).toContain('no text of the model’s passed the narration check')
    expect(section()?.textContent).not.toContain('Written by')
    mocks.create.mockRejectedValue(new Error('rate limit'))
    await ask()
    expect(section()?.querySelector('[role="alert"]')?.textContent).toContain('rate limit')
  })
})
