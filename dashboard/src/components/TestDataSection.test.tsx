// @vitest-environment jsdom
// Shared assets › Test data as one list: data pools and project live tables
// side by side, what each row says, and the states the merged list adds.
// The pool editor and the live-table detail have their own suites
// (DataPoolsManager.test.tsx, ProjectLiveTablesPanel.test.tsx).
import { act } from 'react'
import { flushSync } from 'react-dom'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { ApiError } from '../hooks/apiClient'
import type { Project, SharedDataPoolListEntry } from '../types'
import type { ProjectLiveTableView } from '../types/projectLiveTables'
import TestDataSection from './TestDataSection'
import DataPoolCommitDialog from './DataPoolCommitDialog'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const { api } = vi.hoisted(() => ({ api: { listDataPools: vi.fn(), getDataPool: vi.fn(), listProjectLiveTables: vi.fn(), getProjectLiveTable: vi.fn(), createProjectLiveTable: vi.fn(), createDataPool: vi.fn(), updateDataPool: vi.fn(), commitDataPoolChanges: vi.fn() } }))
const confirmMock = vi.hoisted(() => vi.fn())
vi.mock('./ux/confirmAction', () => ({ confirmAction: confirmMock }))
vi.mock('../hooks/useApi', () => ({ useApi: () => api }))
const sharedAssetUsage = vi.hoisted(() => ({ value: null as import('../types/sharedAssets').SharedAssetUsage | null, kinds: [] as unknown[] }))
vi.mock('./useSharedAssetUsage', () => ({ useSharedAssetUsage: (_project: string, kinds: unknown) => { sharedAssetUsage.kinds.push(kinds); return { usage: sharedAssetUsage.value, error: '', refresh: vi.fn() } } }))

const project = { id: 'project', name: 'Project', created_at: '', updated_at: '' } as Project
const pool = (id: string, name: string, extra: Partial<SharedDataPoolListEntry> = {}): SharedDataPoolListEntry => ({ id, name, project_id: 'project', columns: ['id'], created_at: '', updated_at: '2026-11-01T00:00:00Z', row_count: 3, ...extra })
const table = (id: string, name: string, extra: Partial<ProjectLiveTableView> = {}): ProjectLiveTableView => ({ id, project_id: 'project', name, profile: 'native_queue', columns: ['id'], state: 'active', config_revision: '1', instance_id: `instance-${id}`, stats: { revision: '1', counts: { available: 0, leased: 0 } }, permissions: { can_view: true, can_mutate: true, can_admin: true }, ...extra })

// What the server holds: single reads answer from the same pools and tables the lists report.
let pools: SharedDataPoolListEntry[] = []
let tables: ProjectLiveTableView[] = []
function serve(next: { pools?: SharedDataPoolListEntry[]; tables?: ProjectLiveTableView[] }) {
  if (next.pools) { pools = next.pools; api.listDataPools.mockResolvedValue({ data_pools: pools, count: pools.length }) }
  if (next.tables) { tables = next.tables; api.listProjectLiveTables.mockResolvedValue({ tables }) }
}

let container: HTMLDivElement
let root: Root
beforeEach(() => {
  vi.clearAllMocks()
  sharedAssetUsage.value = null
  sharedAssetUsage.kinds = []
  serve({ pools: [], tables: [] })
  api.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: pools.find(candidate => candidate.id === id), rows: [], total: pools.find(candidate => candidate.id === id)?.row_count ?? 0 }))
  api.getProjectLiveTable.mockImplementation((_project: string, id: string) => Promise.resolve(tables.find(candidate => candidate.id === id) ?? table(id, id)))
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
})

async function render(props: { canManage?: boolean; resourceId?: string; initialKind?: 'snapshot' | 'live' } = {}) {
  await act(async () => root.render(<TestDataSection key={props.resourceId || ''} project={project} canManage={props.canManage ?? true} resourceId={props.resourceId} initialKind={props.initialKind} />))
  await act(async () => { await Promise.resolve() })
}
const names = () => [...container.querySelectorAll('.test-data-row-name')].map(element => element.textContent)
const rowOf = (name: string) => [...container.querySelectorAll<HTMLElement>('.test-data-row')].find(element => element.querySelector('.test-data-row-name')?.textContent === name)
const button = (label: string, scope: ParentNode = container) => [...scope.querySelectorAll<HTMLButtonElement>('button')].find(element => element.textContent?.trim() === label)
async function click(element: HTMLElement | undefined) { await act(async () => element!.click()) }

it('lists pools and live tables in one name order, badged by kind, with counts and distinct scenarios', async () => {
  serve({ pools: [pool('p-b', 'beta accounts', { row_count: 1240 }), pool('p-a', 'Alpha', { row_count: 1 })], tables: [table('project-table-q', 'Orders queue'), table('project-table-s', 'alpha', { state: 'quiesced', profile: 'vts_columns' })] })
  // One scenario that binds a pool under two aliases is one scenario.
  sharedAssetUsage.value = { project_id: 'project', data_pools: { 'p-b': [{ id: 's1', name: 'Checkout', alias: 'a' }, { id: 's1', name: 'Checkout', alias: 'b' }] }, live_tables: {} }
  await render()
  // Names are not unique: pools come before tables of the same name.
  expect(names()).toEqual(['Alpha', 'alpha', 'beta accounts', 'Orders queue'])
  expect(rowOf('beta accounts')!.querySelector('.test-data-badge')!.textContent).toBe('Snapshot')
  expect(rowOf('beta accounts')!.textContent).toContain('1,240 rows · Used by 1 scenario')
  expect(rowOf('Alpha')!.textContent).toContain('1 row · Not used by a script')
  expect(rowOf('alpha')!.querySelector('.test-data-badge')!.textContent).toBe('Live')
  expect(rowOf('alpha')!.textContent).toContain('Shared columns')
  expect(rowOf('alpha')!.querySelector('.test-data-chip')!.textContent).toBe('Quiesced')
  // No live table shows a row count in the list.
  expect(rowOf('Orders queue')!.textContent).not.toMatch(/\d+ rows?/)
  // Usage is read once for both kinds.
  expect(sharedAssetUsage.kinds.every(kinds => Array.isArray(kinds) && kinds.includes('data_pools') && kinds.includes('live_tables'))).toBe(true)
})

it('opens the first pool in view and never a live table by itself', async () => {
  serve({ pools: [pool('p-z', 'Zulu')], tables: [table('project-table-a', 'Aardvark')] })
  await render()
  expect(rowOf('Zulu')!.querySelector('button')!.getAttribute('aria-current')).toBe('true')
  expect(api.getProjectLiveTable).not.toHaveBeenCalled()
  expect(api.getDataPool).toHaveBeenCalledWith('p-z', expect.anything())
})

it('filters by kind without closing the open item, and starts on the kind the address asks for', async () => {
  serve({ pools: [pool('p-1', 'Customers')], tables: [table('project-table-1', 'Orders')] })
  await render({ initialKind: 'live' })
  expect(names()).toEqual(['Orders'])
  expect(button('Live')!.getAttribute('aria-pressed')).toBe('true')
  await click(rowOf('Orders')!.querySelector('button')!)
  await click(button('Snapshot'))
  expect(names()).toEqual(['Customers'])
  // The open table stays mounted, and the page says it is outside the view.
  expect(container.querySelector('[aria-label="Project live table details"]')).not.toBeNull()
  expect(container.textContent).toContain('Orders is open but outside the current view.')
})

it('hides archived items of both kinds until Show archived, and names the bound ones', async () => {
  serve({ pools: [pool('p-1', 'Live accounts'), pool('p-old', 'Old accounts', { archived_at: '2026-10-01T00:00:00Z' })], tables: [table('project-table-old', 'Old queue', { state: 'archived' })] })
  sharedAssetUsage.value = { project_id: 'project', data_pools: {}, live_tables: { 'project-table-old': [{ id: 's1', name: 'Nightly', alias: 'q' }] } }
  await render()
  expect(names()).toEqual(['Live accounts'])
  expect(container.textContent).toContain('2 archived hidden')
  expect(container.textContent).toContain('Still bound by scenarios, so their launches will fail: Old queue.')
  await click(button('Show archived'))
  expect(names()).toEqual(['Live accounts', 'Old accounts', 'Old queue'])
  expect(rowOf('Old accounts')!.querySelector('.test-data-chip')!.textContent).toBe('Archived')
  // Archived pools are listed: the list asks for them.
  expect(api.listDataPools).toHaveBeenCalledWith('project', true)
})

it('names hidden archived data pools that scripts still link', async () => {
  serve({ pools: [pool('p-1', 'Live accounts'), pool('p-old', 'Old accounts', { archived_at: '2026-10-01T00:00:00Z' }), pool('p-gone', 'Unused accounts', { archived_at: '2026-10-01T00:00:00Z' })] })
  sharedAssetUsage.value = { project_id: 'project', data_pools: {}, live_tables: {}, data_pool_scripts: { 'p-old': [{ id: 'script-1', name: 'Checkout', dataset: 'customers' }] } }
  await render()
  expect(container.textContent).toContain('2 archived hidden')
  expect(container.textContent).toContain('Still linked by scripts, which cannot create a test or start a replay while these are archived: Old accounts.')
  expect(container.textContent).not.toContain('Still bound by scenarios')
})

it('opens what a link names from either list, turning Show archived on for an archived item', async () => {
  serve({ pools: [pool('p-1', 'Customers')], tables: [table('project-table-old', 'Old queue', { state: 'archived' })] })
  await render({ resourceId: 'project-table-old' })
  expect(rowOf('Old queue')!.querySelector('button')!.getAttribute('aria-current')).toBe('true')
  expect((container.querySelector('.test-data-archived-toggle input') as HTMLInputElement).checked).toBe(true)
  expect(api.getProjectLiveTable).toHaveBeenCalledWith('project', 'project-table-old', expect.anything())
})

it('says a linked item is not here and opens nothing in its place', async () => {
  serve({ pools: [pool('p-1', 'Customers')] })
  await render({ resourceId: 'project-table-missing' })
  expect(container.textContent).toContain('The linked item is not in this project.')
  expect(container.querySelector('[aria-current="true"]')).toBeNull()
  expect(api.getDataPool).not.toHaveBeenCalled()
})

it('treats live tables turned off for the domain as a state, not a failure', async () => {
  serve({ pools: [pool('p-1', 'Customers')] })
  api.listProjectLiveTables.mockRejectedValue(new ApiError('This feature has been disabled by an administrator.', 403, { error: 'disabled', code: 'domain_feature_disabled' }))
  await render({ initialKind: 'live' })
  expect(container.textContent).toContain('Live tables are turned off for this domain.')
  expect(button('Live')).toBeUndefined()
  // The Live filter the address asked for falls back to everything.
  expect(names()).toEqual(['Customers'])
  expect(container.querySelector('[role="alert"]')).toBeNull()
  expect(rowOf('Customers')!.textContent).not.toContain('Create live table')
  await click(button('New'))
  expect(button('Live table')).toBeUndefined()
})

it('keeps pools usable when the live list fails, with a retry for it alone', async () => {
  serve({ pools: [pool('p-1', 'Customers')] })
  api.listProjectLiveTables.mockRejectedValueOnce(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-123' })).mockResolvedValueOnce({ tables: [table('project-table-1', 'Orders')] })
  await render()
  expect(container.textContent).toContain('Live tables could not be loaded.')
  expect(container.textContent).toContain('req-123')
  expect(names()).toEqual(['Customers'])
  // A failed read is never "none yet".
  expect(container.textContent).not.toContain('No data pools or live tables yet.')
  await click([...container.querySelectorAll<HTMLButtonElement>('[role="alert"] button')].find(element => element.textContent === 'Retry'))
  expect(names()).toEqual(['Customers', 'Orders'])
})

it('never says "none yet" when there are no pools and the live list failed', async () => {
  api.listProjectLiveTables.mockRejectedValue(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-5' }))
  await render()
  expect(container.textContent).toContain('Live tables could not be loaded.')
  expect(container.textContent).not.toContain('No data pools or live tables yet.')
})

it('says once when this controller cannot serve live tables, and stops offering to create them', async () => {
  serve({ pools: [pool('p-1', 'Customers')], tables: [table('project-table-1', 'Orders')] })
  api.getProjectLiveTable.mockRejectedValue(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-9' }))
  await render()
  expect(rowOf('Customers')!.textContent).toContain('Create live table')
  await click(rowOf('Orders')!.querySelector('button')!)
  expect(container.textContent).toContain('This controller cannot open, change or create live tables right now. Data pools are unaffected.')
  expect(rowOf('Customers')!.textContent).not.toContain('Create live table')
})

it('withholds Create live table, with the reason, from a pool that cannot seed one', async () => {
  serve({ pools: [
    pool('p-wide', 'Wide', { columns: Array.from({ length: 129 }, (_, index) => `c${index}`) }),
    pool('p-long', 'Long', { row_count: 100_001 }),
    pool('p-ok', 'Fine'),
  ] })
  await render()
  expect(rowOf('Wide')!.textContent).toContain('Over 128 columns: too wide for a live table')
  expect(rowOf('Long')!.textContent).toContain('Over 100,000 rows: too long for a live table')
  expect(button('Create live table', rowOf('Fine')!)).toBeDefined()
  // A reader gets neither the action nor New.
  await act(async () => root.unmount())
  root = createRoot(container)
  await render({ canManage: false })
  expect(rowOf('Fine')!.textContent).not.toContain('Create live table')
  expect(button('New')).toBeUndefined()
  expect(container.textContent).toContain('preview and export live tables (audited)')
})

it('promotes a pool into the live form, seeded and named apart, and states what the seed means', async () => {
  serve({ pools: [pool('p-1', 'Customers', { columns: ['id', 'email'], row_count: 20_000 })] })
  await render()
  await click(button('Create live table', rowOf('Customers')!))
  const form = container.querySelector('.project-live-table-create')!
  expect(button('Live table')!.getAttribute('aria-pressed')).toBe('true')
  expect((form.querySelector('label select') as HTMLSelectElement | null)).not.toBeNull()
  const value = (prefix: string) => [...form.querySelectorAll('label')].find(element => element.textContent?.startsWith(prefix))!.querySelector<HTMLInputElement | HTMLSelectElement>('input, select')!.value
  expect(value('Seed from')).toBe('p-1')
  expect(value('Columns')).toBe('id, email')
  expect(value('Name')).toBe('Customers (live)')
  expect(form.textContent).toContain('Customers is copied once.')
  expect(form.textContent).toContain('scenarios bound to it keep using the data pool')
  expect(form.textContent).toContain('512 KiB')
  // 20,000 rows exceed the default maximum of 10,000.
  expect(form.textContent).toContain('so the create will be refused')
})

it('words each kind of create refusal, and looks before a retry after an uncertain failure', async () => {
  serve({ pools: [] })
  await render()
  await click(button('New'))
  await click(button('Live table'))
  const form = container.querySelector<HTMLElement>('.project-live-table-create')!
  const input = (prefix: string) => [...form.querySelectorAll('label')].find(element => element.textContent?.startsWith(prefix))!.querySelector('input')!
  const type = async (element: HTMLInputElement, text: string) => act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(element, text); element.dispatchEvent(new Event('input', { bubbles: true })) })
  await type(input('Name'), 'Orders')
  await type(input('Columns'), 'id')

  api.createProjectLiveTable.mockRejectedValueOnce(new ApiError('project live table capacity exhausted', 429))
  await click(button('Create table', form))
  expect(form.textContent).toContain('256 live tables (archived tables count)')

  // A 5xx says nothing about why and may follow a commit: the list is read before another try.
  api.createProjectLiveTable.mockRejectedValueOnce(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-77' }))
  api.listProjectLiveTables.mockResolvedValueOnce({ tables: [table('project-table-new', 'Orders')] })
  const listsBefore = api.listProjectLiveTables.mock.calls.length
  await click(button('Create table', form))
  expect(api.listProjectLiveTables.mock.calls.length).toBe(listsBefore + 1)
  expect(form.textContent).toContain('Live tables cannot be created here right now (reference req-77).')
  expect(form.textContent).toContain('A table named "Orders" is now listed.')
  // The draft is kept, and stays on screen with the refusal it explains.
  expect(input('Name').value).toBe('Orders')
  expect(form.closest('[hidden]')).toBeNull()
  expect(button('Live table')!.getAttribute('aria-pressed')).toBe('true')
  // Refresh asks again whether this controller can serve live tables.
  expect(container.textContent).toContain('This controller cannot open, change or create live tables right now.')
  await click(button('Refresh'))
  expect(container.textContent).not.toContain('This controller cannot open, change or create live tables right now.')
})

it('reloads the open pool\'s rows on Refresh and on the list\'s Retry, not only the list', async () => {
  serve({ pools: [pool('p-1', 'Customers', { row_count: 1 })] })
  const row = (id: string, value: string) => ({ id, pool_id: 'p-1', data: { id: value }, version: 1, status: 'active', created_at: '', updated_at: '' })
  let served = [row('r1', 'first-row')]
  api.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: pools.find(candidate => candidate.id === id), rows: served, total: served.length }))
  const cells = () => [...container.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('input, textarea')].map(element => element.value)
  await render()
  expect(cells()).toContain('first-row')
  // Another writer (or a change whose row reload failed) leaves stale rows on screen.
  served = [row('r1', 'first-row'), row('r2', 'second-row')]
  const readsBefore = api.getDataPool.mock.calls.filter(call => call[0] === 'p-1').length
  await click(button('Refresh'))
  await act(async () => { await Promise.resolve() })
  expect(api.getDataPool.mock.calls.filter(call => call[0] === 'p-1').length).toBeGreaterThan(readsBefore)
  expect(cells()).toContain('second-row')
  // A failed list reload offers Retry; Retry reads the open pool's rows again too.
  api.listDataPools.mockRejectedValueOnce(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-2' }))
  await click(button('Refresh'))
  await act(async () => { await Promise.resolve() })
  expect(container.textContent).toContain('The data pool list could not be reloaded.')
  served = [row('r1', 'first-row'), row('r2', 'second-row'), row('r3', 'third-row')]
  await click([...container.querySelectorAll<HTMLButtonElement>('[role="alert"] button')].find(element => element.textContent === 'Retry'))
  await act(async () => { await Promise.resolve() })
  expect(cells()).toContain('third-row')
})

it('opens a linked pool once a failed list answers on Retry', async () => {
  api.listDataPools.mockRejectedValueOnce(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-1' }))
  serve({ tables: [] })
  pools = [pool('p-1', 'Customers'), pool('p-2', 'Another')]
  api.listDataPools.mockResolvedValue({ data_pools: pools, count: 2 })
  await render({ resourceId: 'p-2' })
  expect(container.textContent).toContain('The link names a data pool, but data pools could not be loaded.')
  await click([...container.querySelectorAll<HTMLButtonElement>('[role="alert"] button')].find(element => element.textContent === 'Retry'))
  expect(rowOf('Another')!.querySelector('button')!.getAttribute('aria-current')).toBe('true')
  expect(container.textContent).not.toContain('could not be loaded')
})

it('names a vanished seed pool beside the seed field, drops it and reloads the pools', async () => {
  serve({ pools: [pool('p-1', 'Customers')] })
  await render()
  await click(button('Create live table', rowOf('Customers')!))
  const form = container.querySelector<HTMLElement>('.project-live-table-create')!
  const seed = () => [...form.querySelectorAll('label')].find(element => element.textContent?.startsWith('Seed from'))!.querySelector('select')!
  expect(seed().value).toBe('p-1')
  const poolReads = api.listDataPools.mock.calls.length
  api.createProjectLiveTable.mockRejectedValueOnce(new ApiError('seed pool not found in this project', 404))
  await click(button('Create table', form))
  expect(form.querySelector('.project-live-table-seed-error')?.textContent).toContain('The seed data pool is no longer in this project.')
  expect(seed().value).toBe('')
  expect(api.listDataPools.mock.calls.length).toBe(poolReads + 1)
  // A 404 about something else is not a seed problem.
  await act(async () => { seed().value = 'p-1'; seed().dispatchEvent(new Event('change', { bubbles: true })) })
  api.createProjectLiveTable.mockRejectedValueOnce(new ApiError('project not found', 404))
  await click(button('Create table', form))
  expect(form.querySelector('.project-live-table-seed-error')).toBeNull()
  expect(form.textContent).toContain('project not found')
  expect(seed().value).toBe('p-1')
})

it('keeps a chosen live form reachable while live tables cannot be created, and Retry asks again', async () => {
  serve({ pools: [pool('p-1', 'Customers')], tables: [table('project-table-1', 'Orders')] })
  api.getProjectLiveTable.mockRejectedValue(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-3' }))
  await render()
  await click(button('New'))
  await click(button('Live table'))
  await click(rowOf('Orders')!.querySelector('button')!)
  expect(container.textContent).toContain('This controller cannot open, change or create live tables right now.')
  await click(button('Data pool'))
  // The live draft is still one click away.
  await click(button('Live table'))
  expect(container.querySelector('[data-new-kind="live"]')!.hasAttribute('hidden')).toBe(false)
  // The live list's own Retry asks again whether this controller can serve live tables.
  api.listProjectLiveTables.mockRejectedValueOnce(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-4' }))
  await click(button('Refresh'))
  await click([...container.querySelectorAll<HTMLButtonElement>('[role="alert"] button')].find(element => element.textContent === 'Retry'))
  expect(container.textContent).not.toContain('This controller cannot open, change or create live tables right now.')
})

it('takes the keyboard to the seeded form after Create live table', async () => {
  serve({ pools: [pool('p-1', 'Customers')] })
  await render()
  await click(button('Create live table', rowOf('Customers')!))
  const name = [...container.querySelectorAll('.project-live-table-create label')].find(element => element.textContent?.startsWith('Name'))!.querySelector('input')
  expect(document.activeElement).toBe(name)
})

it('keeps the live table the user opened when a linked pool\'s list answers later', async () => {
  api.listDataPools.mockRejectedValueOnce(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-2' }))
  serve({ tables: [table('project-table-1', 'Orders')] })
  pools = [pool('p-1', 'Customers')]
  api.listDataPools.mockResolvedValue({ data_pools: pools, count: 1 })
  await render({ resourceId: 'p-1' })
  await click(rowOf('Orders')!.querySelector('button')!)
  await click(button('Refresh'))
  expect(rowOf('Orders')!.querySelector('button')!.getAttribute('aria-current')).toBe('true')
  expect(rowOf('Customers')!.querySelector('button')!.getAttribute('aria-current')).toBeNull()
  expect(container.textContent).not.toContain('could not be loaded')
})

it('says a table is gone, tells the list, and offers to try again', async () => {
  serve({ tables: [table('project-table-1', 'Orders')] })
  api.getProjectLiveTable.mockRejectedValue(new ApiError('project live table not found', 404))
  await render({ resourceId: 'project-table-1' })
  expect(container.textContent).toContain('This table is no longer available in this project.')
  const listReads = api.listProjectLiveTables.mock.calls.length
  expect(listReads).toBeGreaterThanOrEqual(2)
  const reads = api.getProjectLiveTable.mock.calls.length
  await click(button('Try again'))
  expect(api.getProjectLiveTable.mock.calls.length).toBe(reads + 1)
})

it('shows a pool error at the top while a live table is open', async () => {
  serve({ pools: [pool('p-1', 'Customers')], tables: [table('project-table-1', 'Orders')] })
  await render()
  await click(rowOf('Orders')!.querySelector('button')!)
  await click(button('New'))
  api.createDataPool.mockRejectedValue(new ApiError('data pool name conflicts', 409))
  const nameInput = container.querySelector<HTMLInputElement>('input[aria-label="Data pool name"]')!
  await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(nameInput, 'Fresh'); nameInput.dispatchEvent(new Event('input', { bubbles: true })) })
  await click(button('Create data pool'))
  expect([...container.querySelectorAll('[role="alert"]')].some(element => /data pool name conflicts/i.test(element.textContent || ''))).toBe(true)
})

it('warns before replacing a pool when removing a column that a linked script reads, naming the script', async () => {
  serve({ pools: [pool('p1', 'Customers', { columns: ['id', 'tier'], row_count: 0 })] })
  sharedAssetUsage.value = { data_pool_scripts: { p1: [{ id: 's1', name: 'Checkout', dataset: 'users', read_columns: ['tier'] }] } } as unknown as import('../types/sharedAssets').SharedAssetUsage
  await render()
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
  api.commitDataPoolChanges.mockResolvedValue({
    data_pool: pool('p1', 'Customers', { columns: ['id'] }),
    row_count: 0,
    active_row_count: 0,
    revision: '1',
    replayed: false,
    dry_run: true,
    script_impact: {
      linked_script_count: 1,
      breaking: true,
      has_no_active_rows: true,
      affected_scripts: [{
        script_id: 's1',
        script_name: 'Checkout',
        dataset: 'users',
        read_columns: ['tier'],
        missing_columns: ['tier'],
        problems: ['Data source "users" reads column "tier", which was removed.'],
        breaking: true,
      }],
    },
  })

  await click(button('Remove tier'))
  expect(api.commitDataPoolChanges).not.toHaveBeenCalled()
  await click(button('Save changes…'))
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })

  const dialog = document.body.querySelector('[role="dialog"]')!
  expect(dialog.textContent).toContain('Checkout')
  expect(dialog.textContent).toContain('Create a copy with a new name')

  // Switching to Replace requires explicit acknowledgment checkbox before committing.
  const replaceRadio = dialog.querySelectorAll<HTMLInputElement>('input[type="radio"]')[0]
  await act(async () => { replaceRadio.click() })
  const replaceConfirm = Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Replace existing data pool')!
  expect(replaceConfirm.disabled).toBe(true)

  const ack = dialog.querySelector<HTMLInputElement>('input[type="checkbox"]')!
  await act(async () => { ack.click() })
  expect(replaceConfirm.disabled).toBe(false)
})

it('selects copy mode and disables save synchronously before paint when opening with breaking impact', async () => {
  const dryRunPromise = new Promise<null>(() => undefined)
  const impact = {
    linked_script_count: 1,
    breaking: true,
    has_no_active_rows: true,
    affected_scripts: [{
      script_id: 's1',
      script_name: 'Checkout',
      dataset: 'users',
      read_columns: ['tier'],
      missing_columns: ['tier'],
      problems: ['No active rows remaining.'],
      breaking: true,
    }],
  }
  const summary = {
    editedRowCount: 0,
    addedRowCount: 0,
    deletedRowCount: 1,
    addedColumns: [],
    removedColumns: [],
    totalChanges: 1,
  }
  const nonBreakingImpact = {
    linked_script_count: 1,
    breaking: false,
    has_no_active_rows: false,
    affected_scripts: [],
  }
  const props = {
    poolId: 'p1',
    poolName: 'Customers',
    summary,
    clientImpact: impact,
    busy: false,
    error: '',
    onDryRun: () => dryRunPromise,
    onConfirm: async () => true,
    onCancel: () => undefined,
  }
  // Open non-breaking first so component state holds mode='replace', then close
  // and reopen synchronously with breaking impact: assertions run inside act()
  // right after flushSync() before React flushes passive useEffect hooks.
  await act(async () => {
    root.render(<DataPoolCommitDialog {...props} open clientImpact={nonBreakingImpact} />)
  })
  await act(async () => {
    root.render(<DataPoolCommitDialog {...props} open={false} clientImpact={nonBreakingImpact} />)
  })
  await act(async () => {
    flushSync(() => {
      root.render(<DataPoolCommitDialog {...props} open poolId="p2" poolName="Renamed" clientImpact={impact} />)
    })

    const dialog = document.body.querySelector('[role="dialog"]')!
    const radios = dialog.querySelectorAll<HTMLInputElement>('input[type="radio"]')
    expect(radios[0].checked).toBe(false)
    expect(radios[1].checked).toBe(true)
    expect(dialog.querySelector<HTMLInputElement>('input.settings-input')?.value).toBe('Renamed copy')
    const confirm = Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Create copy')!
    expect(confirm).toBeDefined()
    expect(confirm.disabled).toBe(true)
  })
})
