// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError } from '../../hooks/apiClient'
import type { RcaMappingDecision, RcaMappingDefinition } from '../../types/rca'
import RcaMappings from './RcaMappings'
import { rcaTestMappingCandidates } from './rcaTestFixture'

const mocks = vi.hoisted(() => ({ api: { candidates: vi.fn(), list: vi.fn(), create: vi.fn(), update: vi.fn(), remove: vi.fn(), analyzeAgain: vi.fn() }, confirm: vi.fn() }))
vi.mock('../../hooks/api/rcaMappingsApi', () => ({ rcaMappingsApi: mocks.api }))
vi.mock('../ux/confirmAction', () => ({ confirmAction: mocks.confirm }))

const cart: RcaMappingDefinition = { dependency: 'http:cart.shop.local', provider: 'dynatrace', entity_id: 'SERVICE-1', entity_name: 'cart-service', decision: 'rejected' }
const decided = (id: string, revision: number, definition: RcaMappingDefinition): RcaMappingDecision => ({ id, name: id, revision, created_at: '2026-10-05T12:00:00Z', definition })

const CART = 'http:cart.shop.local is cart-service (service, Dynatrace)'

describe('RcaMappings', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    for (const mock of Object.values(mocks.api)) mock.mockReset().mockResolvedValue({})
    mocks.api.candidates.mockResolvedValue(rcaTestMappingCandidates())
    mocks.api.list.mockResolvedValue([])
    mocks.confirm.mockReset().mockResolvedValue(true)
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const render = (props: Partial<Parameters<typeof RcaMappings>[0]> = {}) => act(async () => { root.render(<RcaMappings projectId="p1" canEdit {...props} />) })
  const named = (label: string) => container.querySelectorAll<HTMLButtonElement>(`button[aria-label="${label}"]`)
  const click = (target: HTMLButtonElement) => act(async () => { target.click() })
  const region = (label: string) => container.querySelector(`section[aria-label="${label}"]`)

  it('lists what would raise confidence most first, gathering a dependency\'s matches', async () => {
    await render()
    const groups = Array.from(container.querySelectorAll('.rca-mapping-groups > li'))
    expect(groups.map(g => g.querySelector('h5')!.textContent)).toEqual(['http:cart.shop.local', 'http:pay.shop.local'])
    expect(groups[0].textContent).toContain('matches more than one component')
    expect(groups[0].querySelectorAll('.rca-mapping-candidate')).toHaveLength(2)
    expect(groups[0].textContent).toContain('Approving would raise Garbage collection from low to medium confidence in Checkout soak. Seen in 2 runs.')
    expect(groups[1].textContent).not.toContain('matches more than one component')
    expect(groups[1].textContent).toContain('shop/pay (workload)')
    expect(groups[1].textContent).toContain('Approving would change no hypothesis. Seen in 1 run.')
  })

  it('approves a new pair, then offers the runs it changes for analysis again', async () => {
    mocks.api.analyzeAgain.mockResolvedValue({ analysis_id: 'rca-2', state: 'queued' })
    const all = rcaTestMappingCandidates()
    mocks.api.candidates.mockResolvedValueOnce(all).mockResolvedValue({ ...all, candidates: all.candidates.slice(1), outdated: [{ ...all.candidates[0].runs[0], impact: undefined, dependencies: [cart.dependency] }] })
    await render()
    await click(named(`Approve: ${CART}`)[0])
    expect(mocks.api.create).toHaveBeenCalledWith('p1', CART.replace('service, ', ''), { ...cart, decision: 'approved' })
    expect(mocks.api.update).not.toHaveBeenCalled()
    expect(mocks.api.candidates).toHaveBeenCalledTimes(2)
    // Only the run the controller calls outdated is offered, with its baseline.
    const reruns = region('Runs to analyze again')!
    expect(reruns.querySelectorAll('li')).toHaveLength(1)
    await click(named('Analyze Checkout soak again')[0])
    expect(mocks.api.analyzeAgain).toHaveBeenCalledWith(expect.objectContaining({ test_id: 'run-1', baseline_test_id: 'run-0' }))
    expect(reruns.querySelector('a')!.getAttribute('href')).toBe('#/report/run-1?section=diagnostics&analysis=rca-2')
  })

  it('revises the pair\'s decision rather than adding a second', async () => {
    const current = decided('m1', 4, cart)
    mocks.api.list.mockResolvedValue([current])
    await render()
    await click(named(`Approve: ${CART}`)[0])
    expect(mocks.api.update).toHaveBeenCalledWith('p1', current, { ...cart, decision: 'approved' })
    expect(mocks.api.create).not.toHaveBeenCalled()
  })

  it('reports a decision another person changed, and shows what it is now', async () => {
    const read = decided('m1', 1, cart)
    mocks.api.list.mockResolvedValueOnce([read]).mockResolvedValue([decided('m1', 2, { ...cart, decision: 'approved' })])
    mocks.api.update.mockRejectedValue(new ApiError('analytical definition revision conflict or resource limit', 409))
    await render()
    await click(named(`Approve: ${CART}`)[0])
    const notice = container.querySelector('.ux-notice-warning')!
    expect(notice.textContent).toContain('The decision changed since it was loaded')
    expect(notice.textContent).toContain('it is now approved')
    expect(region('Mapping decisions')!.textContent).toContain('Approved')
    expect(region('Runs to analyze again')).toBeNull()
  })

  it('does not call another refusal a conflict', async () => {
    mocks.api.create.mockRejectedValue(new ApiError('analytical definition revision conflict or resource limit', 409))
    await render()
    await click(named(`Reject: ${CART}`)[0])
    expect(container.querySelector('[role="alert"]')!.textContent).toContain('The decision was not saved')
    expect(container.textContent).not.toContain('changed since it was loaded')
  })

  it('offers the runs a reversed or deleted decision outdated, those asked for before it too', async () => {
    const current = decided('m1', 4, { ...cart, decision: 'approved' })
    const [candidate] = rcaTestMappingCandidates().candidates
    const outdated = { ...candidate.runs[0], impact: undefined, dependencies: [cart.dependency] }
    mocks.api.list.mockResolvedValue([current])
    mocks.api.candidates.mockResolvedValue({ candidates: [], outdated: [outdated], analyses_read: 50 })
    mocks.api.analyzeAgain.mockResolvedValue({ analysis_id: 'rca-2', state: 'queued' })
    // Listed when the page is opened, whoever decided and whenever.
    await render()
    expect(region('Runs to analyze again')!.textContent).toContain('Checkout soak · decided since: http:cart.shop.local')
    expect(region('Runs to analyze again')!.textContent).toContain('Only the latest 50 analyzed runs are looked at')
    await click(named('Analyze Checkout soak again')[0])
    expect(mocks.api.analyzeAgain).toHaveBeenCalledWith(expect.objectContaining({ test_id: 'run-1', baseline_test_id: 'run-0' }))
    expect(region('Runs to analyze again')!.textContent).toContain('Analysis queued.')
    await click(named('Reject: http:cart.shop.local is cart-service (Dynatrace)')[0])
    expect(mocks.api.update).toHaveBeenCalled()
    // The queued analysis reads the approval that was just withdrawn.
    expect(region('Runs to analyze again')!.textContent).not.toContain('Analysis queued.')
    expect(named('Analyze Checkout soak again')).toHaveLength(1)
  })

  it('no longer offers a run whose decision was undone, even one that could not be asked again', async () => {
    const all = rcaTestMappingCandidates()
    const outdated = { ...all, candidates: all.candidates.slice(1), outdated: [{ ...all.candidates[0].runs[0], impact: undefined, dependencies: [cart.dependency] }] }
    mocks.api.candidates.mockResolvedValueOnce(all).mockResolvedValueOnce(outdated).mockResolvedValue(all)
    // Read when shown, before the approval and after it.
    mocks.api.list.mockResolvedValueOnce([]).mockResolvedValueOnce([]).mockResolvedValueOnce([decided('m1', 1, { ...cart, decision: 'approved' })]).mockResolvedValue([])
    mocks.api.analyzeAgain.mockRejectedValue(new Error('offline'))
    await render()
    await click(named(`Approve: ${CART}`)[0])
    await click(named('Analyze Checkout soak again')[0])
    expect(region('Runs to analyze again')!.textContent).toContain('offline')
    await click(named('Delete the decision: http:cart.shop.local is cart-service (Dynatrace)')[0])
    expect(mocks.api.remove).toHaveBeenCalled()
    expect(region('Runs to analyze again')).toBeNull()
  })

  it('moves the focus to what is decided next, and to the heading after the last', async () => {
    const all = rcaTestMappingCandidates()
    mocks.api.candidates.mockResolvedValueOnce(all).mockResolvedValueOnce({ ...all, candidates: all.candidates.slice(1) }).mockResolvedValue({ ...all, candidates: [] })
    await render()
    await click(named(`Reject: ${CART}`)[0])
    expect((document.activeElement as HTMLElement).dataset.listFocus).toBe('mapping-cart-old')
    await click(document.activeElement!.querySelector('button')!)
    expect(document.activeElement!.textContent).toBe('Undecided (0)')
  })

  it('says how many of the runs that saw a mapping are named', async () => {
    const all = rcaTestMappingCandidates()
    all.candidates[0].run_count = 40
    mocks.api.candidates.mockResolvedValue(all)
    await render()
    expect(container.querySelector('.rca-mapping-candidate summary')!.textContent).toBe('Confidence before and after (1 run, among the 2 of 40 runs it would help most)')
  })

  it('asks before a second component is approved for a dependency', async () => {
    mocks.confirm.mockResolvedValue(false)
    mocks.api.list.mockResolvedValue([decided('m1', 1, cart), decided('m2', 1, { ...cart, entity_id: 'SERVICE-2', entity_name: 'cart-db', decision: 'approved' })])
    await render()
    await click(named('Approve: http:cart.shop.local is cart-service (Dynatrace)')[0])
    expect(mocks.confirm.mock.calls[0][0]).toContain('http:cart.shop.local is already approved as cart-db (Dynatrace).')
    expect(mocks.api.update).not.toHaveBeenCalled()
    mocks.confirm.mockResolvedValue(true)
    await click(named('Approve: http:cart.shop.local is cart-service (Dynatrace)')[0])
    expect(mocks.api.update).toHaveBeenCalled()
  })

  // Two components of one dependency, neither decided.
  const second: RcaMappingDefinition = { ...cart, entity_id: 'SERVICE-2', entity_name: 'cart-db', decision: 'approved' }
  const buttons = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.rca-mapping-candidate button, table button'))

  it('takes no decision until the lists are read again after one', async () => {
    await render()
    let read!: (value: unknown) => void
    mocks.api.candidates.mockReturnValueOnce(new Promise(resolve => { read = resolve }))
    await click(named(`Approve: ${CART}`)[0])
    expect(mocks.api.create).toHaveBeenCalledTimes(1)
    expect(buttons().length).toBeGreaterThan(1)
    expect(buttons().every(b => b.disabled)).toBe(true)
    expect(container.querySelector('.ux-notice-success')!.textContent).not.toContain('listed below')
    await act(async () => read(rcaTestMappingCandidates()))
    expect(buttons().some(b => b.disabled)).toBe(false)
  })

  it('takes none while they could not be read again, until a retry reads them', async () => {
    await render()
    mocks.api.candidates.mockRejectedValueOnce(new Error('offline'))
    await click(named(`Approve: ${CART}`)[0])
    expect(buttons().every(b => b.disabled)).toBe(true)
    expect(container.querySelector('.ux-notice-success')!.textContent).toContain('could not be read again')
    await click(Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Retry')!)
    expect(buttons().some(b => b.disabled)).toBe(false)
  })

  it('asks before a second component is approved though another person approved the first since', async () => {
    mocks.confirm.mockResolvedValue(false)
    await render()
    mocks.api.list.mockResolvedValue([decided('m2', 1, second)])
    await click(named(`Approve: ${CART}`)[0])
    expect(mocks.confirm.mock.calls[0][0]).toContain('already approved as cart-db')
    expect(mocks.api.create).not.toHaveBeenCalled()
  })

  it('saves no approval when what stands could not be read', async () => {
    await render()
    mocks.api.list.mockRejectedValueOnce(new Error('offline'))
    await click(named(`Approve: ${CART}`)[0])
    expect(mocks.api.create).not.toHaveBeenCalled()
    expect(container.querySelector('[role="alert"]')!.textContent).toContain('offline')
    expect(buttons().some(b => b.disabled)).toBe(false)
  })

  it('says whether a decision leaves runs to analyze again', async () => {
    const all = rcaTestMappingCandidates()
    await render()
    await click(named(`Reject: ${CART}`)[0])
    expect(container.querySelector('.ux-notice-success')!.textContent).toContain('No recent run has to be analyzed again for it.')
    mocks.api.candidates.mockResolvedValue({ ...all, outdated: [{ ...all.candidates[0].runs[0], impact: undefined }] })
    await click(named(`Reject: ${CART}`)[0])
    expect(container.querySelector('.ux-notice-success')!.textContent).toContain('are listed below')
  })

  it('leaves the focus with somebody who moved on while the lists were read', async () => {
    const elsewhere = document.createElement('input')
    document.body.appendChild(elsewhere)
    await render()
    let read!: (value: unknown) => void
    mocks.api.candidates.mockReturnValueOnce(new Promise(resolve => { read = resolve }))
    await click(named(`Reject: ${CART}`)[0])
    elsewhere.focus()
    await act(async () => read(rcaTestMappingCandidates()))
    expect(document.activeElement).toBe(elsewhere)
    elsewhere.remove()
  })

  it('says when an approval hides a rejection of the same pair', async () => {
    mocks.api.list.mockResolvedValue([decided('m1', 1, cart), decided('m2', 1, { ...cart, decision: 'approved' })])
    await render()
    const rows = Array.from(region('Mapping decisions')!.querySelectorAll('tbody tr'))
    expect(rows[0].textContent).toContain('Has no effect: another decision approves this pair.')
    expect(Array.from(rows[0].querySelectorAll('button')).map(b => b.textContent)).toEqual(['Delete'])
    expect(Array.from(rows[1].querySelectorAll('button')).map(b => b.textContent)).toEqual(['Reject', 'Delete'])
    await click(rows[0].querySelector('button')!)
    expect(mocks.api.remove).toHaveBeenCalledWith('p1', expect.objectContaining({ id: 'm1', revision: 1 }))
  })

  it('keeps a decision its deletion was not confirmed for', async () => {
    mocks.confirm.mockResolvedValue(false)
    mocks.api.list.mockResolvedValue([decided('m1', 1, cart)])
    await render()
    await click(named('Delete the decision: http:cart.shop.local is cart-service (Dynatrace)')[0])
    expect(mocks.api.remove).not.toHaveBeenCalled()
  })

  it('lets a viewer read and not write', async () => {
    mocks.api.list.mockResolvedValue([decided('m1', 1, cart)])
    await render({ canEdit: false })
    expect(container.textContent).toContain('can view mappings but not decide them')
    expect(region('Undecided mappings')!.textContent).toContain('cart-service')
    expect(container.querySelectorAll('button')).toHaveLength(0)
  })

  it('says a decision another person deleted was deleted', async () => {
    mocks.api.list.mockResolvedValueOnce([decided('m1', 1, cart)]).mockResolvedValue([])
    mocks.api.update.mockRejectedValue(new ApiError('analytical definition revision conflict or resource limit', 409))
    await render()
    await click(named(`Approve: ${CART}`)[0])
    expect(container.querySelector('.ux-notice-warning')!.textContent).toContain('it has been deleted')
    expect(region('Mapping decisions')!.textContent).toContain('No mapping has been decided.')
  })

  it('focuses the mapping a link names, or says it was decided', async () => {
    const [linked, pay] = rcaTestMappingCandidates().candidates
    await render({ linked: pay })
    expect(document.activeElement?.getAttribute('aria-label')).toBe('http:pay.shop.local is shop/pay (workload)')
    mocks.api.candidates.mockResolvedValue({ candidates: [], analyses_read: 50 })
    mocks.api.list.mockResolvedValue([decided('m1', 1, cart)])
    await render({ projectId: 'p2', linked })
    expect(container.textContent).toContain('The linked mapping no longer awaits a decision.')
    expect(named(`Approve: ${CART}`)).toHaveLength(0)
  })

  it('shows a linked mapping once when a newer analysis gave it another ID', async () => {
    const [cartOffer] = rcaTestMappingCandidates().candidates
    await render({ linked: { ...cartOffer, id: 'mapping-from-before' } })
    expect(container.querySelectorAll('.rca-mapping-candidate')).toHaveLength(3)
    expect((document.activeElement as HTMLElement).dataset.listFocus).toBe('mapping-cart')
    expect(container.textContent).not.toContain('do not cover')
    expect(container.textContent).not.toContain('no longer awaits a decision')
  })

  it('finds a linked mapping whose dependency other runs wrote otherwise', async () => {
    const all = rcaTestMappingCandidates()
    mocks.api.candidates.mockResolvedValue({ ...all, candidates: [{ ...all.candidates[0], other_ids: ['mapping-otherwise'] }] })
    await render({ linked: { ...all.candidates[0], id: 'mapping-otherwise', dependency: 'http:CART.shop.local:80' } })
    expect(container.querySelectorAll('.rca-mapping-candidate')).toHaveLength(1)
    expect(container.querySelector('.rca-mapping-focused')).not.toBeNull()
  })

  it('offers a linked mapping the recent analyses do not list', async () => {
    const [linked] = rcaTestMappingCandidates().candidates
    mocks.api.candidates.mockResolvedValue({ candidates: [], analyses_read: 50 })
    await render({ linked })
    expect(document.activeElement?.getAttribute('aria-label')).toBe(CART)
    expect(container.textContent).not.toContain('no longer awaits a decision')
    mocks.api.list.mockResolvedValueOnce([]).mockResolvedValueOnce([decided('m1', 1, { ...cart, decision: 'approved' })]).mockResolvedValue([])
    await click(named(`Approve: ${CART}`)[0])
    expect(mocks.api.create).toHaveBeenCalledWith('p1', expect.any(String), { ...cart, decision: 'approved' })
    // The controller does not look at its run, which is offered while the
    // decision stands.
    expect(named('Analyze Checkout soak again')).toHaveLength(1)
    await click(named('Delete the decision: http:cart.shop.local is cart-service (Dynatrace)')[0])
    expect(region('Runs to analyze again')).toBeNull()
  })

  it('names a run approval changes, though others come first', async () => {
    const offered = rcaTestMappingCandidates()
    offered.candidates[0].runs.reverse()
    mocks.api.candidates.mockResolvedValue(offered)
    await render()
    expect(container.querySelector('.rca-mapping-candidate')!.textContent).toContain('Approving would raise Garbage collection from low to medium confidence in Checkout soak.')
  })

  it('tells nothing to decide from nothing judged, off and unavailable', async () => {
    mocks.api.candidates.mockResolvedValue({ candidates: [], analyses_read: 2, analyses_unjudged: 1 })
    await render()
    expect(container.textContent).toContain('No mapping awaits a decision.')
    expect(container.textContent).toContain('1 of 2 recent analyses have undecided mappings but do not say')
    mocks.api.candidates.mockRejectedValue(new ApiError('root-cause v2 is not enabled for this project', 409))
    await render({ projectId: 'p2' })
    expect(container.textContent).toContain('Root-cause analyses are off')
    mocks.api.candidates.mockRejectedValue(new Error('offline'))
    await render({ projectId: 'p3' })
    expect(container.querySelector('[role="alert"]')!.textContent).toContain('offline')
    expect(Array.from(container.querySelectorAll('button')).some(b => b.textContent === 'Retry')).toBe(true)
  })
})
