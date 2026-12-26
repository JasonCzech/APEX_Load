// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { NavigationGuardRegisterContext, type NavigationGuard } from '../../hooks/NavigationGuardProvider'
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
    mocks.api.sources.mockResolvedValue([])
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

  it('offers a count of replicas no direction, and shows none for a stored one', async () => {
    mocks.api.list.mockResolvedValue([decided('d1', 1, { source_id: 'prom', metric: 'ready', kind: 'replicas_ready', polarity: 'lower_is_worse' })])
    await render()
    expect(rows()[0][3]).toBe('Either way')
    await set('Source ID', 'prom')
    await set('Metric', 'wanted')
    await set('Measures', 'pool')
    await set('Worsens', 'lower_is_worse')
    await set('Measures', 'replicas_desired')
    expect(control('Worsens')).toBeUndefined()
    expect(container.textContent).toContain('no direction to choose')
    await submit()
    expect(mocks.api.create).toHaveBeenCalledWith('p1', 'wanted of prom', { source_id: 'prom', metric: 'wanted', kind: 'replicas_desired' })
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
    mocks.api.sources.mockResolvedValue([{ id: 'src-1', name: 'Shop Prometheus', prometheus: { queries: [{ id: 'q-1', name: 'pool_used' }] } }])
    await render()
    expect(Array.from(container.querySelectorAll('datalist option')).map(o => o.getAttribute('value'))).toEqual(['src-1'])
    await set('Source ID', 'Shop Prometheus')
    expect(container.textContent).toContain('This is a source\'s name. Give its ID: src-1.')
    await set('Source ID', 'elsewhere')
    expect(container.textContent).toContain('No monitor source of this project has this ID')
    await set('Source ID', 'src-1')
    await set('Metric', 'hikaricp_connections_active')
    expect(container.textContent).toContain('Shop Prometheus has no metric with this name')
    expect(container.textContent).toContain('Its metrics: pool_used.')
    await set('Metric', 'pool_used')
    expect(container.querySelector('form [role="note"]')).toBeNull()
  })

  it('offers the metrics of every kind of source, and warns only where all of them are known', async () => {
    mocks.api.sources.mockResolvedValue([
      { id: 'dyna', name: 'Dyna', dynatrace: { metrics: [{ name: 'heap_used' }], grail: [{ name: 'queue_depth', kind: 'metric' }, { name: 'errors', kind: 'log' }] } },
      { id: 'appd', name: 'AppD', appdynamics: { metrics: [{ name: 'busy_threads' }] } },
      { id: 'search', name: 'Search', elastic: { indices: [], metrics: [{ name: 'latency' }] } },
    ])
    await render()
    const offered = async (source: string) => {
      await set('Source ID', source)
      await set('Metric', 'unknown')
      return [Array.from(container.querySelectorAll('datalist')[1].querySelectorAll('option')).map(o => o.value), container.textContent!.includes('has no metric with this name')]
    }
    expect(await offered('dyna')).toEqual([['heap_used', 'queue_depth'], true])
    expect(await offered('appd')).toEqual([['busy_threads'], true])
    expect(await offered('search')).toEqual([['latency'], false])
  })

  it('ties a warning to its field, and says it once the field is left', async () => {
    await render()
    await set('Source ID', 'elsewhere')
    const input = control('Source ID')!
    expect(document.getElementById(input.getAttribute('aria-describedby')!)!.textContent).toContain('No monitor source of this project has this ID')
    const status = () => container.querySelector('form [role="status"]')!.textContent
    expect(status()).toBe('')
    await act(async () => { input.focus(); input.blur() })
    expect(status()).toContain('No monitor source of this project has this ID')
    await act(async () => input.focus())
    expect(status()).toBe('')
  })

  it('says when the monitor sources could not be read', async () => {
    mocks.api.sources.mockRejectedValue(new ApiError('cannot load monitor sources', 500))
    await render()
    await set('Source ID', 'prom')
    expect(container.textContent).toContain('could not be read, so what you type is not checked against them: cannot load monitor sources')
    expect(container.textContent).not.toContain('No monitor source of this project has this ID')
  })

  it('calls a project whose runs are not monitored no failure', async () => {
    mocks.api.sources.mockRejectedValue(new ApiError('run monitoring is not enabled for this project', 409))
    await render()
    expect(container.textContent).toContain('This project does not collect monitoring during its runs, so what you type is not checked against its monitor sources.')
    expect(container.textContent).not.toMatch(/could not be read|not enabled for this project/)
  })

  it('takes no second change before the list is read again', async () => {
    const current = decided('a', 3, pool)
    let answer: (rows: unknown[]) => void = () => undefined
    mocks.api.list.mockResolvedValueOnce([current]).mockReturnValue(new Promise(resolve => { answer = resolve }))
    await render()
    await click('Change what busy of prom measures')
    await set('Limit', '30')
    await submit()
    expect(mocks.api.update).toHaveBeenCalledTimes(1)
    await click('Delete the decision about busy of prom')
    await click('Change what busy of prom measures')
    expect(mocks.api.remove).not.toHaveBeenCalled()
    expect(control('Metric')!.value).toBe('')
    const next = decided('a', 4, { ...pool, bound: 30 })
    await act(async () => answer([next]))
    await click('Delete the decision about busy of prom')
    expect(mocks.api.remove).toHaveBeenCalledWith('p1', next)
  })

  it('leaves the focus alone after a refused delete', async () => {
    mocks.api.list.mockResolvedValue([decided('a', 3, pool), decided('b', 1, { ...pool, metric: 'other' })])
    mocks.api.remove.mockRejectedValue(new ApiError('unavailable', 503))
    await render()
    await click('Delete the decision about busy of prom')
    expect(container.querySelector('.ux-notice-error')).not.toBeNull()
    await set('Source ID', 'prom')
    await set('Metric', 'third')
    await set('Measures', 'cpu')
    ;(document.activeElement as HTMLElement | null)?.blur()
    await submit()
    expect((document.activeElement as HTMLElement).dataset.listFocus).toBeUndefined()
  })

  it('asks before what is typed is left or replaced', async () => {
    mocks.api.list.mockResolvedValue([decided('a', 3, pool)])
    const guards = new Map<string, NavigationGuard & { dirty: boolean }>()
    const register = (guard: NavigationGuard, dirty: boolean) => { guards.set(guard.id, { ...guard, dirty }); return () => { guards.delete(guard.id) } }
    await act(async () => { root.render(<NavigationGuardRegisterContext.Provider value={register}><RcaMetricKinds projectId="p1" canEdit /></NavigationGuardRegisterContext.Provider>) })
    const dirty = () => guards.get('rca-draft-metric-kind')!.dirty
    expect(dirty()).toBe(false)
    await click('Change what busy of prom measures')
    expect(dirty()).toBe(false)
    await set('Limit', '30')
    expect(dirty()).toBe(true)
    mocks.confirm.mockResolvedValue(false)
    await click('Change what busy of prom measures')
    expect(control('Limit')!.value).toBe('30')
    mocks.confirm.mockResolvedValue(true)
    await click('Change what busy of prom measures')
    expect(control('Limit')!.value).toBe('20')
    await set('Limit', '30')
    await act(async () => guards.get('rca-draft-metric-kind')!.discard())
    expect([dirty(), control('Limit')!.value]).toEqual([false, ''])
  })

  it('keeps the focus when a decision is deleted, saved or left as it was', async () => {
    const other = decided('b', 1, { source_id: 'prom', metric: 'other', kind: 'cpu' })
    mocks.api.list.mockResolvedValueOnce([decided('a', 3, pool), other]).mockResolvedValueOnce([other]).mockResolvedValue([])
    await render()
    const press = (label: string) => act(async () => {
      const button = container.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)!
      button.focus()
      button.click()
    })
    await press('Delete the decision about busy of prom')
    expect(document.activeElement?.getAttribute('data-list-focus')).toBe('b')
    await press('Change what other of prom measures')
    await act(async () => Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Cancel')!.click())
    expect(document.activeElement?.getAttribute('data-list-focus')).toBe('b')
    await press('Delete the decision about other of prom')
    expect(document.activeElement?.textContent).toBe('Decisions')
    await set('Source ID', 'prom')
    await set('Metric', 'busy')
    await set('Measures', 'pool')
    await submit()
    expect(document.activeElement?.textContent).toBe('Save decision')
  })

  it('says when analyses are off for the project', async () => {
    mocks.api.list.mockRejectedValue(new ApiError('root-cause v2 analysis is not enabled', 409))
    await render()
    expect(container.textContent).toContain('Root-cause analyses are off')
    expect(container.querySelector('form')).toBeNull()
  })
})
