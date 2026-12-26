// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { NavigationGuardRegisterContext, type NavigationGuard } from '../../hooks/NavigationGuardProvider'
import type { RcaAcceptCauseRequest, RcaAcceptedCause, RcaAnalystVerdict, RcaVerdictRequest } from '../../types/rca'
import RootCausePanel from './RootCausePanel'
import { formatRcaTime, normalizeRcaAssessment } from './rcaModel'
import { rcaTestReportView, rcaTestResponse } from './rcaTestFixture'

// The controller's part, so that what is given here is read back here.
const mocks = vi.hoisted(() => ({
  verdicts: { list: vi.fn(), give: vi.fn(), accepted: vi.fn(), accept: vi.fn(), removeAccepted: vi.fn() },
  confirm: vi.fn(),
  api: { getRootCauseCritiques: vi.fn(async () => ({ critiques: [] })), getRootCauseWindowLinks: vi.fn(async () => ({ links: [] })), getRootCauseCharts: vi.fn(async () => ({ charts: [] })) },
}))
vi.mock('../../hooks/api/rcaVerdictsApi', () => ({ rcaVerdictsApi: mocks.verdicts }))
vi.mock('../ux/confirmAction', () => ({ confirmAction: mocks.confirm }))
vi.mock('../../hooks/useApi', () => ({ useApi: () => mocks.api }))

const DEVICE = 'Pixel 8 · Android 15'

describe('RcaVerdicts', () => {
  let container: HTMLDivElement
  let root: Root
  let given: RcaAnalystVerdict[]
  let accepted: RcaAcceptedCause[]
  let guards: Map<string, NavigationGuard & { dirty: boolean }>
  const register = (guard: NavigationGuard, dirty: boolean) => { guards.set(guard.id, { ...guard, dirty }); return () => { guards.delete(guard.id) } }
  const unsaved = () => [...guards.values()].filter(g => g.dirty).map(g => g.id)

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    given = []
    accepted = []
    guards = new Map()
    mocks.confirm.mockReset().mockResolvedValue(true)
    mocks.verdicts.list.mockReset().mockImplementation(async () => [...given])
    mocks.verdicts.give.mockReset().mockImplementation(async (_test: string, analysis: string, body: RcaVerdictRequest) => {
      const at = `2026-10-06T10:0${given.length}:00Z`
      given = given.map(v => v.hypothesis_id === body.hypothesis_id && !v.superseded_at ? { ...v, superseded_at: at } : v)
      const next = { id: `v${given.length}`, analysis_id: analysis, revision: 2, ...body, created_at: at, author: 'Ann', text: `${body.verdict}: Device memory · ${DEVICE}` }
      given.push(next)
      return next
    })
    mocks.verdicts.accepted.mockReset().mockImplementation(async () => [...accepted])
    mocks.verdicts.accept.mockReset().mockImplementation(async (_project: string, body: RcaAcceptCauseRequest) => {
      accepted = [{ cause_key: body.cause_key, title: 'Device memory', place: DEVICE, reason: body.reason, accepted_by: 'Ann', accepted_at: '2026-10-06T10:00:00Z', expires_at: body.expires_at, active: true, text: `Accepted until ${body.expires_at} by Ann: ${body.reason}` }]
      return accepted[0]
    })
    mocks.verdicts.removeAccepted.mockReset().mockImplementation(async () => { accepted = [] })
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  // The panel as the page has it: a reload reads the analysis with its labels.
  const draw = ({ canAnalyze = true, canAcceptCauses = true, analysisId = 'rca-1' } = {}) => {
    const view = rcaTestReportView()
    view.hypotheses = view.hypotheses.map((h, i) => ({ ...h, cause_key: `k${i + 1}`, accepted: accepted.find(c => c.active && c.cause_key === `k${i + 1}`) }))
    const response = rcaTestResponse({ view, analysis_id: analysisId })
    const model = { response: { ...response, assessment: normalizeRcaAssessment(response.assessment!) }, loading: false, error: '', requesting: false, requestError: '', cancelError: null, request: vi.fn(), cancelling: false, cancel: vi.fn(), ended: [],
      reload: () => draw({ canAnalyze, canAcceptCauses, analysisId }) }
    root.render(<NavigationGuardRegisterContext.Provider value={register}><RootCausePanel testId="run-1" projectId="shop" model={model} report={null} history={[]} canAnalyze={canAnalyze} canAcceptCauses={canAcceptCauses} route={{}} onRouteChange={vi.fn()} /></NavigationGuardRegisterContext.Provider>)
  }
  const render = (options = {}) => act(async () => draw(options))
  const section = (focus: string) => container.querySelector<HTMLDetailsElement>(`[data-report-focus="${focus}"]`)
  const field = (scope: Element, label: string) => Array.from(scope.querySelectorAll('label')).find(l => l.firstChild?.textContent === label)?.querySelector<HTMLInputElement>('input, select, textarea')
  const set = async (scope: Element, label: string, value: string) => {
    const input = field(scope, label)!
    await act(async () => {
      Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), 'value')!.set!.call(input, value)
      input.dispatchEvent(new Event(input.tagName === 'SELECT' ? 'change' : 'input', { bubbles: true }))
    })
  }
  const click = async (scope: Element, name: string) => act(async () => Array.from(scope.querySelectorAll('button')).find(b => (b.getAttribute('aria-label') || b.textContent) === name)!.click())
  const items = (scope: Element | null, label: string) => Array.from(scope?.querySelector(`ul[aria-label="${label}"]`)?.children || []).map(li => li.textContent)
  const card = (rank: number) => container.querySelector(`.rca-hypothesis[aria-label^="Hypothesis ${rank}:"]`)!

  it('records a verdict, shows it beside the hypothesis and keeps what it replaced', async () => {
    await render()
    const verdicts = section('rca-verdicts')!
    expect(verdicts.querySelector<HTMLButtonElement>('button[type="submit"]')!.disabled).toBe(true)
    await set(verdicts, 'Verdict', 'confirmed')
    await set(verdicts, 'Note', 'Seen in the heap dump')
    await click(verdicts, 'Record verdict')
    expect(mocks.verdicts.give).toHaveBeenLastCalledWith('run-1', 'rca-1', { hypothesis_id: 'hypothesis-cpu', verdict: 'confirmed', note: 'Seen in the heap dump' })
    expect(items(card(1), 'Analyst verdicts')).toEqual([`confirmed: Device memory · ${DEVICE}, says Ann`])
    expect(items(card(2), 'Analyst verdicts')).toEqual([])
    // The confidence the engine gave stays.
    expect(card(1).textContent).toContain('Medium confidence')

    await set(verdicts, 'Verdict', 'actual_cause')
    expect(verdicts.querySelector<HTMLButtonElement>('button[type="submit"]')!.disabled).toBe(true)
    await set(verdicts, 'Actual cause', 'slow_query')
    await set(verdicts, 'Actual cause in words', 'a report nobody had scheduled')
    await set(verdicts, 'Fault began, if known', '2026-10-05T12:03:00')
    await click(verdicts, 'Record verdict')
    const start = new Date('2026-10-05T12:03:00').toISOString()
    expect(mocks.verdicts.give).toHaveBeenLastCalledWith('run-1', 'rca-1', { hypothesis_id: 'hypothesis-cpu', verdict: 'actual_cause', actual_signature: 'slow_query', actual_cause: 'a report nobody had scheduled', fault_start: start })
    expect(verdicts.querySelector('summary')?.textContent).toBe('Analyst verdicts (1)')
    const listed = items(verdicts, 'Verdicts')
    expect(listed).toHaveLength(2)
    expect(listed[0]).toContain(`The fault was there from ${formatRcaTime(start)}.`)
    expect(listed[1]).toContain('replaced by a later verdict')
    expect(listed[1]).toContain('Seen in the heap dump')
  })

  it('lets an analyst say that no hypothesis was right, and says why a verdict was refused', async () => {
    await render()
    const verdicts = section('rca-verdicts')!
    await set(verdicts, 'Verdict', 'confirmed')
    await set(verdicts, 'About', '')
    // The analysis as a whole cannot be confirmed, so the choice is gone.
    expect(field(verdicts, 'Verdict')!.value).toBe('')
    expect(Array.from(field(verdicts, 'Verdict')!.querySelectorAll('option')).map(o => o.value)).toEqual(['', 'rejected', 'actual_cause'])
    await set(verdicts, 'Verdict', 'rejected')
    mocks.verdicts.give.mockRejectedValueOnce(new Error('analysis verdict limit reached'))
    await click(verdicts, 'Record verdict')
    expect(verdicts.querySelector('[role="alert"]')?.textContent).toBe('analysis verdict limit reached')
    await click(verdicts, 'Record verdict')
    expect(mocks.verdicts.give).toHaveBeenLastCalledWith('run-1', 'rca-1', { verdict: 'rejected' })
    expect(items(verdicts, 'Verdicts')).toHaveLength(1)
  })

  it('accepts a cause until a time, labels it and raises it again', async () => {
    await render()
    const form = card(1).querySelector('.rca-acceptance form')!
    await set(form, 'Reason', 'the old gateway')
    await set(form, 'Accept until', '2026-11-01T09:00')
    await click(form, 'Accept')
    const until = new Date('2026-11-01T09:00').toISOString()
    expect(mocks.verdicts.accept).toHaveBeenCalledWith('shop', { cause_key: 'k1', reason: 'the old gateway', expires_at: until, test_id: 'run-1', analysis_id: 'rca-1' })
    expect(card(1).querySelector('.rca-hypothesis-heading')?.textContent).toContain('Accepted')
    expect(card(1).textContent).toContain(`Accepted cause: Accepted until ${until} by Ann: the old gateway`)
    expect(card(2).querySelector('.rca-hypothesis-heading')?.textContent).not.toContain('Accepted')

    const list = section('rca-accepted-causes')!
    expect(mocks.verdicts.accepted).not.toHaveBeenCalled()
    await act(async () => {
      list.open = true
      list.dispatchEvent(new Event('toggle'))
    })
    expect(items(list, 'Accepted causes')[0]).toContain(`Device memory: ${DEVICE}. Accepted until`)
    await click(list, `Remove Device memory: ${DEVICE}`)
    expect(mocks.verdicts.removeAccepted).toHaveBeenCalledWith('shop', 'k1')
    expect(list.textContent).toContain('The project accepts no cause.')
    expect(card(1).querySelector('.rca-hypothesis-heading')?.textContent).not.toContain('Accepted')
  })

  it('asks before an acceptance ends for the project, and changes one without ending it', async () => {
    const until = new Date('2026-11-01T09:00').toISOString()
    accepted = [{ cause_key: 'k1', title: 'Resource pressure', reason: 'the old gateway', accepted_by: 'Ann', accepted_at: '2026-10-06T10:00:00Z', expires_at: until, active: true, text: 'Accepted' }]
    await render()
    mocks.confirm.mockResolvedValue(false)
    await click(card(1), 'Stop accepting this cause')
    expect(mocks.confirm.mock.calls[0][0]).toContain('in every run of the project')
    expect(mocks.verdicts.removeAccepted).not.toHaveBeenCalled()

    const change = card(1).querySelector<HTMLDetailsElement>('.rca-acceptance details')!
    expect(change.querySelector('summary')!.textContent).toBe('Change reason or expiry')
    await act(async () => {
      change.open = true
      change.dispatchEvent(new Event('toggle'))
    })
    expect([field(change, 'Reason')!.value, field(change, 'Accept until')!.value]).toEqual(['the old gateway', '2026-11-01T09:00'])
    await set(change, 'Accept until', '2026-12-01T09:00')
    await click(change, 'Save change')
    expect(mocks.verdicts.accept).toHaveBeenCalledWith('shop', expect.objectContaining({ cause_key: 'k1', reason: 'the old gateway', expires_at: new Date('2026-12-01T09:00').toISOString() }))
    mocks.confirm.mockResolvedValue(true)
    await click(card(1), 'Stop accepting this cause')
    expect(mocks.verdicts.removeAccepted).toHaveBeenCalledWith('shop', 'k1')
  })

  it('lists a cause accepted on its card while the list is open, and names the zone times are given in', async () => {
    await render()
    const list = section('rca-accepted-causes')!
    await act(async () => {
      list.open = true
      list.dispatchEvent(new Event('toggle'))
    })
    expect(list.textContent).toContain('The project accepts no cause.')
    const form = card(1).querySelector('.rca-acceptance form')!
    expect(form.querySelector('label:last-of-type')!.textContent).toMatch(/^Accept until \(\S+\)$/)
    await set(form, 'Reason', 'the old gateway')
    await click(form, 'Accept')
    expect(items(list, 'Accepted causes')).toHaveLength(1)
  })

  it('asks before a typed verdict or acceptance is left, and keeps a verdict when a newer analysis is shown', async () => {
    await render()
    const verdicts = section('rca-verdicts')!
    expect(unsaved()).toEqual([])
    await set(verdicts, 'Note', 'Seen in the heap dump')
    await set(card(1).querySelector('.rca-acceptance form')!, 'Reason', 'the old gateway')
    expect(unsaved().sort()).toEqual(['rca-draft-acceptance-hypothesis-cpu', 'rca-draft-verdict'])
    await render({ analysisId: 'rca-2' })
    expect(field(verdicts, 'Note')!.value).toBe('Seen in the heap dump')
    expect(verdicts.querySelector('form [role="status"]')!.textContent).toContain('Another analysis is shown')
    await set(verdicts, 'Verdict', 'confirmed')
    await click(verdicts, 'Record verdict')
    expect(mocks.verdicts.give).toHaveBeenLastCalledWith('run-1', 'rca-2', expect.objectContaining({ note: 'Seen in the heap dump' }))
    expect(unsaved()).not.toContain('rca-draft-verdict')
    for (const guard of [...guards.values()]) await act(async () => guard.discard())
    expect(unsaved()).toEqual([])
    expect(field(card(1).querySelector('.rca-acceptance form')!, 'Reason')!.value).toBe('')
  })

  it('removes and renews an expired acceptance in its own words, and keeps the focus', async () => {
    const cause = (key: string, title: string, active: boolean): RcaAcceptedCause => ({ cause_key: key, title, reason: 'the old gateway', accepted_by: 'Ann', accepted_at: '2026-09-06T10:00:00Z', expires_at: '2026-10-01T10:00:00Z', active, text: `${title} text` })
    accepted = [cause('x', 'Old cause', false), cause('y', 'Other cause', true)]
    mocks.verdicts.removeAccepted.mockImplementation(async (_project: string, key: string) => { accepted = accepted.filter(c => c.cause_key !== key) })
    await render()
    const list = section('rca-accepted-causes')!
    await act(async () => {
      list.open = true
      list.dispatchEvent(new Event('toggle'))
    })
    const form = list.querySelector('form[aria-label="Accept again Old cause"]')!
    expect(field(form, 'Reason')!.value).toBe('the old gateway')
    await set(form, 'Accept until', '2026-12-01T09:00')
    await click(form, 'Accept again')
    expect(mocks.verdicts.accept).toHaveBeenCalledWith('shop', { cause_key: 'x', reason: 'the old gateway', expires_at: new Date('2026-12-01T09:00').toISOString() })

    accepted = [cause('x', 'Old cause', false), cause('y', 'Other cause', true)]
    await act(async () => { list.open = false; list.dispatchEvent(new Event('toggle')) })
    await act(async () => { list.open = true; list.dispatchEvent(new Event('toggle')) })
    const press = (name: string) => act(async () => {
      const button = list.querySelector<HTMLButtonElement>(`button[aria-label="${name}"]`)!
      button.focus()
      button.click()
    })
    await press('Remove Old cause')
    expect(mocks.confirm.mock.lastCall![0]).toContain('has been raised again since it expired, so only the record goes')
    expect(document.activeElement?.getAttribute('data-list-focus')).toBe('y')
    await press('Remove Other cause')
    expect(mocks.confirm.mock.lastCall![0]).toContain('raise it again in every run')
    expect(document.activeElement).toBe(list.querySelector('summary'))
  })

  it('shows a viewer what was said and accepted, and nothing to change it', async () => {
    given = [{ id: 'v', analysis_id: 'rca-1', revision: 2, hypothesis_id: 'hypothesis-gc', verdict: 'rejected', created_at: '2026-10-06T10:00:00Z', author: 'Bob', text: 'Rejected: Garbage collection' }]
    accepted = [{ cause_key: 'k2', title: 'Garbage collection', reason: 'known', accepted_by: 'Ann', accepted_at: '2026-10-06T10:00:00Z', expires_at: '2026-11-01T09:00:00Z', active: true, text: 'Accepted until 2026-11-01 09:00 UTC by Ann: known' }]
    await render({ canAnalyze: false, canAcceptCauses: false })
    expect(items(card(2), 'Analyst verdicts')).toEqual(['Rejected: Garbage collection, says Bob'])
    expect(card(2).textContent).toContain(`Accepted until ${formatRcaTime('2026-11-01T09:00:00Z')} by Ann: known`)
    expect(section('rca-verdicts')!.querySelector('form')).toBeNull()
    expect(container.querySelector('.rca-acceptance button, .rca-acceptance form')).toBeNull()
  })

  it('reads the verdicts of another revision, and says when they cannot be read', async () => {
    given = [{ id: 'v', analysis_id: 'rca-1', revision: 2, verdict: 'rejected', created_at: '2026-10-06T10:00:00Z', author: 'Bob', text: 'No hypothesis was right' }]
    await render()
    expect(items(section('rca-verdicts'), 'Verdicts')).toHaveLength(1)
    mocks.verdicts.list.mockRejectedValue(new Error('unavailable'))
    await render({ analysisId: 'rca-2' })
    expect(mocks.verdicts.list).toHaveBeenLastCalledWith('run-1', 'rca-2', expect.anything())
    expect(items(section('rca-verdicts'), 'Verdicts')).toEqual([])
    expect(section('rca-verdicts')!.querySelector('[role="alert"]')?.textContent).toContain('unavailable')
  })
})
