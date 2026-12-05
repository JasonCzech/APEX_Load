// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import LinkLiveTableDialog from './LinkLiveTableDialog'

vi.mock('./useDataPools', () => {
  const pools = [{ id: 'p1', name: 'Work queue seed', columns: ['order_id', 'status'] }]
  return { useDataPools: () => ({ pools, activePools: pools, loading: false, error: '' }) }
})
vi.mock('./useProjectLiveTables', () => ({ useProjectLiveTables: () => ({ tables: [], loading: true }) }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root
beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
  document.body.innerHTML = ''
})

const declared: ScriptDataSource = { name: 'orders', type: 'live_table', strategy: '', first_row_header: false, pool_id: 'p1', pool_name: 'Work queue seed', columns: ['order_id'], live_table: { selection: 'lease', end_mode: 'write_back' } }
const script = (sources: ScriptDataSource[], actions: unknown[] = []): ScriptDefinition => ({ name: 'Order worker', version: '1', protocol: 'http', actions, data_sources: sources } as unknown as ScriptDefinition)
const select = (label: string) => Array.from(document.querySelectorAll('label')).find(item => item.querySelector('span')?.textContent === label)?.querySelector('select') as HTMLSelectElement
const radio = (label: string) => Array.from(document.querySelectorAll('label')).find(item => item.textContent?.includes(label))?.querySelector('input') as HTMLInputElement

it('shows a saved declaration as it is in change mode', async () => {
  const onLink = vi.fn()
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={script([declared])} mode={{ kind: 'change', index: 0, expected: declared }} manageAccess="allowed" onLink={onLink} onClose={vi.fn()} />))
  expect(select('Table behavior').value).toBe('native_queue')
  expect(select('At each iteration').value).toBe('lease')
  expect(select('When the run ends').value).toBe('write_back')
  expect(document.body.textContent).not.toContain('Native work-item leases are unavailable')
  await act(async () => (Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Save') as HTMLButtonElement).click())
  expect(onLink).toHaveBeenCalledWith(declared)
})

it('keeps a project table name while the table list loads', async () => {
  const project: ScriptDataSource = { name: 'queue', type: 'live_table', strategy: '', first_row_header: false, live_table: { scope: 'project', project_table_id: 't1', project_table_name: 'Work queue' } }
  const onLink = vi.fn()
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={script([project])} mode={{ kind: 'change', index: 0, expected: project }} onLink={onLink} onClose={vi.fn()} />))
  await act(async () => (Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Save') as HTMLButtonElement).click())
  expect(onLink).toHaveBeenCalledWith(project)
})

it('starts a run table empty again after a trip through project scope', async () => {
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={script([])} mode={{ kind: 'add' }} onLink={vi.fn()} onClose={vi.fn()} />))
  expect(select('Starting data').value).toBe('empty')
  await act(async () => radio('Project live table').click())
  await act(async () => radio('Live table for this run').click())
  expect(select('Starting data').value).toBe('empty')
  expect(select('Starting data pool (optional)').value).toBe('')
})

it('drops the data pool when the table is set to start empty', async () => {
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={script([declared])} mode={{ kind: 'change', index: 0, expected: declared }} onLink={vi.fn()} onClose={vi.fn()} />))
  const starting = select('Starting data')
  await act(async () => {
    starting.value = 'empty'
    starting.dispatchEvent(new Event('change', { bubbles: true }))
  })
  expect(select('Starting data pool (optional)').value).toBe('')
})

it('warns when the script reads the name every iteration but nothing hands out a row', async () => {
  const reading = script([], [{ type: 'http', name: 'Get', method: 'GET', url: '/orders/{{data.orders.order_id}}' }])
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={reading} mode={{ kind: 'alias', alias: 'orders' }} onLink={vi.fn()} onClose={vi.fn()} />))
  expect(select('At each iteration').value).toBe('next')
  const iteration = select('At each iteration')
  await act(async () => {
    iteration.value = 'manual'
    iteration.dispatchEvent(new Event('change', { bubbles: true }))
  })
  expect(document.querySelector('[aria-label="Warnings"]')?.textContent).toContain('every iteration')
})

it('declares no columns for a pool-seeded table and the script\'s columns for an empty one', async () => {
  const onLink = vi.fn()
  const pushing = script([], [{ type: 'live_table', name: 'Add', params: { alias: 'orders', operation: 'push', values: { order_id: '1' } } }])
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={pushing} mode={{ kind: 'alias', alias: 'orders' }} onLink={onLink} onClose={vi.fn()} />))
  const pool = select('Starting data pool (optional)')
  await act(async () => {
    pool.value = 'p1'
    pool.dispatchEvent(new Event('change', { bubbles: true }))
  })
  await act(async () => (Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Link live table') as HTMLButtonElement).click())
  expect(onLink.mock.calls[0][0]).not.toHaveProperty('columns')
  await act(async () => {
    pool.value = ''
    pool.dispatchEvent(new Event('change', { bubbles: true }))
  })
  await act(async () => (Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Link live table') as HTMLButtonElement).click())
  expect(onLink.mock.calls[1][0]).toMatchObject({ columns: ['order_id'], live_table: { seed_policy: 'empty' } })
})

it('offers a data pool to choose again without pretending the table starts empty', async () => {
  const unresolved: ScriptDataSource = { ...declared, pool_id: '' }
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={script([unresolved])} mode={{ kind: 'change', index: 0, expected: unresolved }} onLink={vi.fn()} onClose={vi.fn()} />))
  const pool = select('Starting data pool (optional)')
  expect(pool.selectedOptions[0].textContent).toBe('Work queue seed — choose again')
  expect(pool.selectedOptions[0].disabled).toBe(true)
})

it('keeps the author\'s choices when the name is retyped', async () => {
  const pushing = script([], [{ type: 'live_table', name: 'Add', params: { alias: 'orders', operation: 'push', values: { order_id: '1' } } }])
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={pushing} mode={{ kind: 'add' }} onLink={vi.fn()} onClose={vi.fn()} />))
  const iteration = select('At each iteration')
  await act(async () => {
    iteration.value = 'pop'
    iteration.dispatchEvent(new Event('change', { bubbles: true }))
  })
  const name = document.querySelector('input:not([type])') as HTMLInputElement
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(name, 'orders')
    name.dispatchEvent(new Event('input', { bubbles: true }))
  })
  expect(name.value).toBe('orders')
  expect(select('At each iteration').value).toBe('pop')
})

const click = async (text: string) => act(async () => (Array.from(document.querySelectorAll('button')).find(button => button.textContent === text) as HTMLButtonElement).click())
const change = async (element: HTMLSelectElement | HTMLInputElement, value: string) => act(async () => {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(element), 'value')!.set!.call(element, value)
  element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
})

it('refuses a seed data pool that is no longer available', async () => {
  const onLink = vi.fn()
  const archived: ScriptDataSource = { ...declared, pool_id: 'gone', pool_name: 'Old pool' }
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={script([archived])} mode={{ kind: 'change', index: 0, expected: archived }} manageAccess="allowed" onLink={onLink} onClose={vi.fn()} />))
  await click('Save')
  expect(onLink).not.toHaveBeenCalled()
  expect(document.body.textContent).toContain('Choose an available data pool, or start the table empty.')
})

it('fills the script\'s columns when a name is typed after other choices', async () => {
  const onLink = vi.fn()
  const pushing = script([], [{ type: 'live_table', name: 'Add', params: { alias: 'orders', operation: 'push', values: { order_id: '1' } } }])
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={pushing} mode={{ kind: 'add' }} onLink={onLink} onClose={vi.fn()} />))
  await change(select('When no row is available'), 'skip')
  await change(document.querySelector('input:not([type])') as HTMLInputElement, 'orders')
  await click('Link live table')
  expect(onLink).toHaveBeenCalledWith(expect.objectContaining({ name: 'orders', columns: ['order_id'], live_table: expect.objectContaining({ empty_policy: 'skip' }) }))
})

it('drops lease limits when leasing is turned off', async () => {
  const onLink = vi.fn()
  const leasing: ScriptDataSource = { ...declared, live_table: { selection: 'lease', lease_ttl_ms: 500 } }
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={script([leasing])} mode={{ kind: 'change', index: 0, expected: leasing }} onLink={onLink} onClose={vi.fn()} />))
  await change(select('At each iteration'), 'next')
  await click('Save')
  expect(onLink).toHaveBeenCalledWith(expect.objectContaining({ live_table: { selection: 'next' } }))
})

it('keeps a non-manager from changing where saved rows go, but not from other edits', async () => {
  const onLink = vi.fn()
  const saving: ScriptDataSource = { ...declared, live_table: { end_mode: 'save_as_new', output_pool_name: 'Orders after run' } }
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={script([saving])} mode={{ kind: 'change', index: 0, expected: saving }} manageAccess="denied" onLink={onLink} onClose={vi.fn()} />))
  await change(select('When no row is available'), 'skip')
  await click('Save')
  expect(onLink).toHaveBeenCalledTimes(1)
  const output = Array.from(document.querySelectorAll('label')).find(label => label.querySelector('span')?.textContent === 'New data pool name')!.querySelector('input') as HTMLInputElement
  await change(output, 'Another pool')
  await click('Save')
  expect(onLink).toHaveBeenCalledTimes(1)
  expect(document.body.textContent).toContain('Only someone who can manage data pools can change where this table saves its rows.')
})

it('lets its own problem list report limits instead of the browser', async () => {
  await act(async () => root.render(<LinkLiveTableDialog projectId="p" script={script([declared])} mode={{ kind: 'change', index: 0, expected: declared }} onLink={vi.fn()} onClose={vi.fn()} />))
  expect(document.querySelector('form')?.noValidate).toBe(true)
})
