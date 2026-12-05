// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { EffectiveInputsResponse } from '../../types/inputs'
import type { StoredScript } from '../../types/storedContent'
import ScenarioDataReview, { type ScenarioDataReviewProps } from './ScenarioDataReview'
import ScenarioDatasetRow from './ScenarioDatasetRow'
import { buildScenarioDataView } from './scenarioDataModel'
import { useDataPoolRowPages, type DataPoolRowPages } from './useDataPoolRowPages'

const apiMock = vi.hoisted(() => ({ getDataPool: vi.fn() }))
vi.mock('../../hooks/useMaybeApi', () => ({ useMaybeApi: () => apiMock }))
vi.mock('../../hooks/api/useScriptApi', () => ({ useScriptApi: () => apiMock }))

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  apiMock.getDataPool.mockReset()
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  vi.useRealTimers()
})

const flush = async () => {
  await act(async () => {
    for (let i = 0; i < 5; i += 1) await Promise.resolve()
  })
}

const scripts = new Map<string, StoredScript>([
  ['s1', { id: 's1', name: 'Checkout', protocol: 'http', version: '1', created_at: '', script: { name: 'Checkout', protocol: 'http', data_sources: [{ name: 'orders', type: 'csv', first_row_header: true, inline_data: 'id,sku\n1,secret-sku\n2,b' }] } } as unknown as StoredScript],
])

function response(data: EffectiveInputsResponse['groups'][number]['data'], issues: EffectiveInputsResponse['issues'] = []): EffectiveInputsResponse {
  return { editable: true, groups: [{ name: 'Buyers', group_index: 0, script_id: 's1', script_name: 'Checkout', data, parameters: [] }], issues }
}

const fourKinds = response([
  { alias: 'orders', source: 'script', columns: ['id'] },
  { alias: 'customers', source: 'data_pool', pool_id: 'p1', columns: ['email'] },
  { alias: 'queue', source: 'live_table', live_table: { scope: 'run', seed_policy: 'empty' } },
  { alias: 'sessions', source: 'missing' },
])

function props(overrides: Partial<ScenarioDataReviewProps> = {}): ScenarioDataReviewProps {
  return {
    check: { data: fourKinds, loading: false },
    scriptGroupCount: 1,
    scriptsById: scripts,
    pools: [{ id: 'p1', name: 'Customers', created_at: '', updated_at: '', row_count: 3, columns: ['email'] }],
    poolsLoaded: true,
    projectTables: [],
    permissions: { canManageScripts: true, canManageDataPools: true, canManageTests: true },
    links: {},
    ...overrides,
  }
}

async function render(element: React.ReactElement) {
  await act(async () => root.render(element))
  await flush()
}

describe('ScenarioDataReview', () => {
  it('shows the summary strip, one row per dataset, and filters for four or more', async () => {
    await render(<ScenarioDataReview {...props()} />)
    expect(container.querySelector('.scenario-data-strip')?.textContent).toContain('Not supplied1')
    expect(container.querySelectorAll('.scenario-data-row')).toHaveLength(4)
    expect(container.querySelector('input[type="search"]')?.getAttribute('autocomplete')).toBe('off')
  })

  it('combines filters and offers Clear filters when nothing matches', async () => {
    await render(<ScenarioDataReview {...props()} />)
    const search = container.querySelector<HTMLInputElement>('.scenario-data-filters input[type="search"]')!
    const issues = container.querySelector<HTMLInputElement>('.scenario-data-filters input[type="checkbox"]')!
    await act(async () => { issues.click() })
    expect(container.querySelectorAll('.scenario-data-row')).toHaveLength(1)
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
      setter.call(search, 'orders')
      search.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(container.textContent).toContain('No datasets match.')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Clear filters')!.click() })
    expect(container.querySelectorAll('.scenario-data-row')).toHaveLength(4)
  })

  it('hides filters for short lists', async () => {
    await render(<ScenarioDataReview {...props({ check: { data: response([{ alias: 'orders', source: 'script' }]), loading: false } })} />)
    expect(container.querySelector('.scenario-data-filters')).toBeNull()
  })

  it('has an empty state for no scripts, for scripts that read no data, and a loading state', async () => {
    const onGoToStart = vi.fn()
    await render(<ScenarioDataReview {...props({ scriptGroupCount: 0, onGoToStart })} />)
    expect(container.textContent).toContain('No scripts yet.')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Go to Start')!.click() })
    expect(onGoToStart).toHaveBeenCalled()
    await render(<ScenarioDataReview {...props({ check: { data: response([]), loading: false } })} />)
    expect(container.textContent).toContain('No test data yet.')
    await render(<ScenarioDataReview {...props({ check: { data: null, loading: true } })} />)
    expect(container.textContent).toContain('Loading test data…')
  })

  it('keeps the last rows on a request error, with Retry, and reports unloaded scripts', async () => {
    const retry = vi.fn()
    await render(<ScenarioDataReview {...props({ check: { data: fourKinds, loading: false, error: 'Inputs failed.', retry }, unavailableScripts: 2 })} />)
    expect(container.querySelectorAll('.scenario-data-row')).toHaveLength(4)
    expect(container.textContent).toContain('Inputs failed.')
    expect(container.textContent).toContain('Details could not be loaded for 2 scripts.')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Retry')!.click() })
    expect(retry).toHaveBeenCalled()
  })

  it('Refresh calls onRefresh', async () => {
    const onRefresh = vi.fn()
    await render(<ScenarioDataReview {...props({ onRefresh })} />)
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Refresh')!.click() })
    expect(onRefresh).toHaveBeenCalled()
  })
})

describe('ScenarioDatasetRow', () => {
  const view = buildScenarioDataView({ response: fourKinds, scriptsById: scripts, pools: props().pools })
  const row = (key: string) => view.rows.find(item => item.key === key)!

  it('disables the script link without script management and labels Test data by permission', async () => {
    const onOpenTestData = vi.fn()
    await render(<ScenarioDatasetRow row={row('pool:p1')} permissions={{ canManageScripts: false, canManageDataPools: false, canManageTests: false }} links={{ onEditScript: vi.fn(), onOpenTestData }} />)
    const edit = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit in script editor')!
    expect(edit.disabled).toBe(true)
    expect(edit.title).toContain('script-management permission')
    const open = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Open in Test data')!
    await act(async () => { open.click() })
    expect(onOpenTestData).toHaveBeenCalledWith({ kind: 'data_pool', id: 'p1' })
  })

  it('opens the script editor on the dataset, or links to it from Inspect', async () => {
    const onEditScript = vi.fn()
    await render(<ScenarioDatasetRow row={row('file:s1:orders')} permissions={{ canManageScripts: true, canManageDataPools: true, canManageTests: true }} links={{ onEditScript }} />)
    await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit in script editor')!.click() })
    expect(onEditScript).toHaveBeenCalledWith({ scriptId: 's1', dataSource: 'orders' })
    await render(<ScenarioDatasetRow row={row('file:s1:orders')} permissions={{ canManageScripts: true, canManageDataPools: true, canManageTests: true }} links={{ scriptHref: target => `#/scripts/${target.scriptId}/${target.dataSource}` }} />)
    expect(container.querySelector('a')?.getAttribute('href')).toBe('#/scripts/s1/orders')
  })

  it('names a live table and a name nothing supplies without rows', async () => {
    await render(<ScenarioDatasetRow row={row('rlive:queue')} permissions={{ canManageScripts: true, canManageDataPools: true, canManageTests: true }} links={{}} />)
    expect(container.textContent).toContain('Live table for this run')
    expect(container.textContent).toContain('starts empty')
    expect(container.querySelector('.scenario-data-rows')).toBeNull()
    await render(<ScenarioDatasetRow row={row('missing:sessions')} permissions={{ canManageScripts: true, canManageDataPools: true, canManageTests: true }} links={{}} />)
    expect(container.textContent).toContain('A plan entry or run can supply this name.')
  })

  it('fixes a finding in the script of the group it names', async () => {
    const twoGroups: EffectiveInputsResponse = {
      editable: true,
      groups: [
        { name: 'One', group_index: 0, script_id: 's1', script_name: 'Checkout', data: [{ alias: 'customers', source: 'data_pool', pool_id: 'p1' }], parameters: [] },
        { name: 'Two', group_index: 1, script_id: 's2', script_name: 'Billing', data: [{ alias: 'customers', source: 'data_pool', pool_id: 'p1' }], parameters: [] },
      ],
      issues: [{ severity: 'error', code: 'x', group: 'Two', alias: 'customers', message: 'Billing reads a missing column.' }],
    }
    const pooled = buildScenarioDataView({ response: twoGroups, pools: props().pools }).rows[0]
    const onEditScript = vi.fn()
    await render(<ScenarioDatasetRow row={pooled} permissions={{ canManageScripts: true, canManageDataPools: true, canManageTests: true }} links={{ onEditScript }} />)
    await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Fix in script editor')!.click() })
    expect(onEditScript).toHaveBeenCalledWith({ scriptId: 's2', dataSource: 'customers' })
  })

  it('shows no row values until the rows disclosure is opened', async () => {
    await render(<ScenarioDatasetRow row={row('file:s1:orders')} permissions={{ canManageScripts: true, canManageDataPools: true, canManageTests: true }} links={{}} />)
    expect(container.textContent).not.toContain('secret-sku')
    expect(container.querySelector('.scenario-data-rows summary')?.textContent).toBe('Rows (2) — values may contain sensitive test data')
    const rows = container.querySelector<HTMLDetailsElement>('.scenario-data-rows')!
    await act(async () => {
      rows.open = true
      rows.dispatchEvent(new Event('toggle'))
    })
    expect(container.textContent).toContain('secret-sku')
    expect(apiMock.getDataPool).not.toHaveBeenCalled()
  })
})

function HookProbe({ poolId, enabled, onState }: { poolId?: string; enabled: boolean; onState: (state: DataPoolRowPages) => void }) {
  onState(useDataPoolRowPages(poolId, { enabled }))
  return null
}

describe('useDataPoolRowPages', () => {
  const page = (ids: string[], extra: Record<string, unknown> = {}) => ({
    data_pool: { id: 'p1', name: 'P', created_at: '', updated_at: '' },
    rows: ids.map(id => ({ id, pool_id: 'p1', data: { id }, version: 1, created_at: '', updated_at: '' })),
    total: 3, unfiltered_total: 3, revision: 'r1', ...extra,
  })

  it('requests nothing until enabled', async () => {
    let state!: DataPoolRowPages
    await render(<HookProbe poolId="p1" enabled={false} onState={next => { state = next }} />)
    expect(apiMock.getDataPool).not.toHaveBeenCalled()
    expect(state.rows).toEqual([])
  })

  it('pages with the first revision, and passes search, sort and order', async () => {
    let state!: DataPoolRowPages
    apiMock.getDataPool.mockResolvedValueOnce(page(['a', 'b'], { has_more: true })).mockResolvedValueOnce(page(['c'], { has_more: false }))
    await render(<HookProbe poolId="p1" enabled onState={next => { state = next }} />)
    expect(state.rows.map(item => item.id)).toEqual(['a', 'b'])
    await act(async () => { state.loadMore() })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenLastCalledWith('p1', expect.objectContaining({ offset: 2, revision: 'r1' }))
    expect(state.rows.map(item => item.id)).toEqual(['a', 'b', 'c'])
    apiMock.getDataPool.mockResolvedValueOnce(page(['c'], { total: 1 }))
    await act(async () => { state.setSort({ column: 'id', order: 'desc' }) })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenLastCalledWith('p1', { limit: 100, offset: 0, sort: 'id', order: 'desc' })
  })

  it('restarts once on 409, then reports the change', async () => {
    let state!: DataPoolRowPages
    const conflict = Object.assign(new Error('changed'), { status: 409 })
    apiMock.getDataPool.mockResolvedValueOnce(page(['a'], { has_more: true })).mockRejectedValueOnce(conflict).mockResolvedValueOnce(page(['a'], { has_more: true })).mockRejectedValueOnce(conflict)
    await render(<HookProbe poolId="p1" enabled onState={next => { state = next }} />)
    await act(async () => { state.loadMore() })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(3)
    await act(async () => { state.loadMore() })
    await flush()
    expect(state.error).toBe('This data pool changed while loading. Refresh to read it again.')
  })

  it('stops at the sorted window and reports forbidden', async () => {
    let state!: DataPoolRowPages
    apiMock.getDataPool.mockResolvedValueOnce(page(['a'], { has_more: true })).mockRejectedValueOnce(Object.assign(new Error('sorted rows can be paged up to row 10000; narrow the search'), { status: 400 }))
    await render(<HookProbe poolId="p1" enabled onState={next => { state = next }} />)
    await act(async () => { state.loadMore() })
    await flush()
    expect(state.hasMore).toBe(false)
    expect(state.notice).toContain('up to row 10,000')
    await act(async () => root.unmount())
    root = createRoot(container)
    apiMock.getDataPool.mockRejectedValueOnce(Object.assign(new Error('forbidden'), { status: 403 }))
    await render(<HookProbe poolId="p2" enabled onState={next => { state = next }} />)
    expect(state.forbidden).toBe(true)
  })

  it('keeps paging busy through a 503 retry, so a load more does not double a page', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    let state!: DataPoolRowPages
    apiMock.getDataPool
      .mockResolvedValueOnce(page(['a'], { has_more: true }))
      .mockRejectedValueOnce(Object.assign(new Error('busy'), { status: 503 }))
      .mockResolvedValueOnce(page(['b'], { has_more: false }))
    await render(<HookProbe poolId="p1" enabled onState={next => { state = next }} />)
    await act(async () => { state.loadMore() })
    await flush()
    await act(async () => { state.loadMore() })
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(2)
    await act(async () => { vi.advanceTimersByTime(1000) })
    await flush()
    expect(state.rows.map(item => item.id)).toEqual(['a', 'b'])
  })

  it('ignores a stale response', async () => {
    let state!: DataPoolRowPages
    let resolveFirst!: (value: unknown) => void
    apiMock.getDataPool.mockImplementationOnce(() => new Promise(resolve => { resolveFirst = resolve })).mockResolvedValueOnce(page(['fresh'], { total: 1 }))
    await render(<HookProbe poolId="p1" enabled onState={next => { state = next }} />)
    await act(async () => { state.setSort({ column: 'id', order: 'asc' }) })
    await flush()
    await act(async () => { resolveFirst(page(['stale'])) })
    await flush()
    expect(state.rows.map(item => item.id)).toEqual(['fresh'])
  })
})
