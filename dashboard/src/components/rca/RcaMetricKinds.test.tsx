// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError } from '../../hooks/apiClient'
import type { RcaMetricKindDecision, RcaMetricKindDefinition } from '../../types/rca'
import RcaMetricKinds from './RcaMetricKinds'

const mocks = vi.hoisted(() => ({ api: { list: vi.fn(), create: vi.fn(), update: vi.fn(), remove: vi.fn(), sources: vi.fn() }, confirm: vi.fn() }))
vi.mock('../../hooks/api/rcaMappingsApi', () => ({ rcaMetricKindsApi: mocks.api }))
vi.mock('../ux/confirmAction', () => ({ confirmAction: mocks.confirm }))

const pool: RcaMetricKindDefinition = { source_id: 'prom', metric: 'busy', kind: 'pool', bound: 20, unit: 'connections' }
const decided = (id: string, revision: number, definition: RcaMetricKindDefinition): RcaMetricKindDecision => ({ id, name: id, revision, created_at: '2026-10-05T12:00:00Z', definition })

describe('RcaMetricKinds', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    for (const mock of Object.values(mocks.api)) mock.mockReset().mockResolvedValue({})
    mocks.api.list.mockResolvedValue([])
    mocks.confirm.mockReset().mockResolvedValue(true)
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const render = (canEdit = true) => act(async () => { root.render(<RcaMetricKinds projectId="p1" canEdit={canEdit} />) })
  const control = (label: string) => Array.from(container.querySelectorAll('label')).find(l => l.textContent!.startsWith(label))?.querySelector<HTMLInputElement | HTMLSelectElement>('input, select')
  const set = (label: string, value: string) => act(async () => {
    const target = control(label)!
    const proto = target instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(proto, 'value')!.set!.call(target, value)
    target.dispatchEvent(new Event(target instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
  const submit = () => act(async () => { container.querySelector<HTMLButtonElement>('button[type="submit"]')!.click() })
  const click = (label: string) => act(async () => { container.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)!.click() })
  const rows = () => Array.from(container.querySelectorAll('tbody tr')).map(row => Array.from(row.querySelectorAll('td')).slice(0, 6).map(cell => cell.textContent))

  it('says what a metric measures', async () => {
    await render()
    expect(container.textContent).toContain('No metric has been decided.')
    await set('Source ID', ' prom ')
    await set('Metric', 'busy')
    await set('Measures', 'pool')
    expect(control('Worsens')!.textContent).toContain('As usual for it (higher is worse)')
    await set('Worsens', 'lower_is_worse')
    await set('Limit', '0')
    await submit()
    expect(mocks.api.create).toHaveBeenCalledWith('p1', 'busy of prom', { source_id: 'prom', metric: 'busy', kind: 'pool', polarity: 'lower_is_worse', bound: 0 })
    expect(container.textContent).toContain('Decision saved')
    expect(control('Source ID')!.value).toBe('')
  })

  it('does not promise that a limit in some unit will be used', async () => {
    await render()
    await set('Source ID', 'prom')
    await set('Metric', 'busy')
    await set('Measures', 'pool')
    expect(container.textContent).not.toContain('The limit is not used if')
    await set('Limit', '100')
    expect(container.textContent).toContain('The limit is not used if the metric is reported in another unit than this. A metric reported without a unit takes the limit as given')
    await set('Unit', 'connections')
    await submit()
    expect(container.textContent).toContain('the limit only if the metric is reported in connections or without a unit, when it is taken as given.')
  })

  it('gives a metric that is evidence of nothing no limit or direction', async () => {
    await render()
    await set('Source ID', 'prom')
    await set('Metric', 'busy')
    await set('Limit', '20')
    await set('Measures', 'none')
    expect(control('Worsens')).toBeUndefined()
    expect(control('Limit')).toBeUndefined()
    await submit()
    expect(mocks.api.create).toHaveBeenCalledWith('p1', 'busy of prom', { source_id: 'prom', metric: 'busy', kind: 'none' })
  })

  it('lists the decisions, and which of two about one metric applies', async () => {
    mocks.api.list.mockResolvedValue([decided('b', 1, { ...pool, kind: 'cache_hit', bound: undefined }), decided('a', 3, pool), decided('c', 1, { source_id: 'prom', metric: 'other', kind: 'none' })])
    await render(false)
    expect(rows()).toEqual([
      ['prom', 'busy', 'Cache hit ratioHas no effect: another decision names this metric.', 'Lower is worse', '—', '1'],
      ['prom', 'busy', 'Connection or worker pool', 'Higher is worse', '20 connections', '3'],
      ['prom', 'other', 'Evidence of nothing', '—', '—', '1'],
    ])
    expect(container.querySelector('form')).toBeNull()
    expect(container.querySelector('tbody button')).toBeNull()
  })

  it('revises the decision a metric has rather than adding a second', async () => {
    const current = decided('a', 3, pool)
    mocks.api.list.mockResolvedValue([current])
    await render()
    await set('Source ID', 'prom')
    await set('Metric', 'busy')
    await set('Measures', 'cpu')
    expect(container.textContent).toContain('This metric has a decision, which saving replaces.')
    await submit()
    expect(mocks.api.create).not.toHaveBeenCalled()
    expect(mocks.api.update).toHaveBeenCalledWith('p1', current, { source_id: 'prom', metric: 'busy', kind: 'cpu' })
  })

  it('changes and deletes a decision at the revision shown', async () => {
    const current = decided('a', 3, pool)
    mocks.api.list.mockResolvedValue([current])
    await render()
    await click('Change what busy of prom measures')
    expect(control('Metric')).toHaveProperty('readOnly', true)
    expect(control('Limit')!.value).toBe('20')
    await set('Limit', '')
    await submit()
    expect(mocks.api.update).toHaveBeenCalledWith('p1', current, { source_id: 'prom', metric: 'busy', kind: 'pool', unit: 'connections' })
    await click('Delete the decision about busy of prom')
    expect(mocks.api.remove).toHaveBeenCalledWith('p1', current)
  })

  it('reports a decision another person changed, and keeps other refusals apart', async () => {
    mocks.api.list.mockResolvedValueOnce([decided('a', 1, pool)]).mockResolvedValue([decided('a', 2, { ...pool, kind: 'cpu' })])
    mocks.api.update.mockRejectedValue(new ApiError('analytical definition revision conflict or resource limit', 409))
    await render()
    await click('Change what busy of prom measures')
    await submit()
    expect(container.querySelector('.ux-notice-warning')!.textContent).toContain('busy of prom: it is now CPU. Your change was not saved')
    await click('Change what busy of prom measures')
    await submit()
    expect(container.querySelector('.ux-notice-error')!.textContent).toContain('revision conflict or resource limit')
  })

  it('keeps what is typed for one metric when another\'s decision is deleted', async () => {
    mocks.api.list.mockResolvedValue([decided('a', 3, pool)])
    await render()
    await set('Source ID', 'other')
    await set('Metric', 'waiting')
    await click('Delete the decision about busy of prom')
    expect(mocks.api.remove).toHaveBeenCalled()
    expect(control('Source ID')!.value).toBe('other')
    expect(control('Metric')!.value).toBe('waiting')
  })

  it('offers the project\'s sources and queries, and says when what is typed is neither', async () => {
    mocks.api.sources.mockResolvedValue([{ id: 'src-1', name: 'Shop Prometheus', prometheus: { queries: [{ id: 'pool_used', name: 'Pool in use' }] } }])
    await render()
    expect(Array.from(container.querySelectorAll('datalist option')).map(o => o.getAttribute('value'))).toEqual(['src-1'])
    await set('Source ID', 'Shop Prometheus')
    expect(container.textContent).toContain('This is a source\'s name. Give its ID: src-1.')
    await set('Source ID', 'elsewhere')
    expect(container.textContent).toContain('No monitor source of this project has this ID')
    await set('Source ID', 'src-1')
    await set('Metric', 'hikaricp_connections_active')
    expect(container.textContent).toContain('Shop Prometheus has no query with this ID')
    expect(container.textContent).toContain('Its query IDs: pool_used.')
    await set('Metric', 'pool_used')
    expect(container.querySelector('form [role="note"]')).toBeNull()
  })

  it('says when analyses are off for the project', async () => {
    mocks.api.list.mockRejectedValue(new ApiError('root-cause v2 analysis is not enabled', 409))
    await render()
    expect(container.textContent).toContain('Root-cause analyses are off')
    expect(container.querySelector('form')).toBeNull()
  })
})
