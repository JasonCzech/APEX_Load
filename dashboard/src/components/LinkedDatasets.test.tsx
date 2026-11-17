// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import LinkDataPoolDialog from './LinkDataPoolDialog'
import LinkedDatasetWorkspace from './LinkedDatasetWorkspace'
import { linkedDatasetFor } from './linkedDatasetModel'

const apiMock = vi.hoisted(() => ({
  listDataPools: vi.fn(),
  getDataPool: vi.fn(),
}))

vi.mock('../hooks/useMaybeApi', () => ({ useMaybeApi: () => apiMock }))
vi.mock('../hooks/api/useScriptApi', () => ({ useScriptApi: () => apiMock }))
vi.mock('./dslActionCatalog', () => ({ useDslActionCatalog: () => ({ catalog: null }) }))

const pool = (id: string, name: string, extra: Record<string, unknown> = {}) => ({ id, name, project_id: 'p', columns: ['email', 'id'], created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z', ...extra })

const script = (patch: Partial<ScriptDefinition> = {}): ScriptDefinition => ({
  name: 's', version: '1', protocol: 'http', config: { base_url: 'https://example.test' } as ScriptDefinition['config'],
  actions: [{ name: 'a', type: 'request', method: 'GET', target: '/{{data.users.email}}/{{data.users.tier}}' } as ScriptDefinition['actions'][number]],
  ...patch,
})

let container: HTMLDivElement
let root: Root
let project = 0

beforeEach(() => {
  vi.resetAllMocks()
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  project += 1
})

afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
})

const flush = async () => { await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) }) }
const button = (label: string) => Array.from(document.querySelectorAll('button')).find(candidate => candidate.textContent?.trim() === label) as HTMLButtonElement | undefined

describe('LinkDataPoolDialog', () => {
  it('links a chosen data pool as a new dataset named after it, with its columns', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('pool-1', 'Customer accounts', { row_count: 1204 }), pool('pool-2', 'Archived', { archived_at: '2026-11-02T00:00:00Z' })], count: 2 })
    const onLink = vi.fn()
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'add' }} onLink={onLink} onClose={vi.fn()} />)
    })
    await flush()
    expect(document.body.textContent).toContain('Customer accounts')
    expect(document.body.textContent).toContain('1,204 stored rows')
    expect(document.body.textContent).not.toContain('Archived')
    expect(button('Link data pool')!.disabled).toBe(true)
    const radio = document.querySelector('input[type="radio"]') as HTMLInputElement
    await act(async () => { radio.click() })
    const name = Array.from(document.querySelectorAll('label')).find(label => label.textContent?.startsWith('Dataset name'))!.querySelector('input') as HTMLInputElement
    expect(name.value).toBe('customer_accounts')
    await act(async () => { button('Link data pool')!.click() })
    await flush()
    expect(onLink).toHaveBeenCalledWith(expect.objectContaining({ name: 'customer_accounts', type: 'data_pool', pool_id: 'pool-1', pool_name: 'Customer accounts', columns: ['email', 'id'] }))
  })

  it('checks a name the script reads against each data pool\'s columns', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('pool-1', 'Customer accounts')], count: 1 })
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'alias', alias: 'users' }} onLink={vi.fn()} onClose={vi.fn()} />)
    })
    await flush()
    expect(document.body.textContent).toContain('Missing 1 of 2 columns')
    await act(async () => { (document.querySelector('input[type="radio"]') as HTMLInputElement).click() })
    expect(document.body.textContent).toContain('This data pool has no column tier, which this script reads.')
  })

  it('says when there is no data pool to link, and offers to create one', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [], count: 0 })
    const onCreate = vi.fn()
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'add' }} onLink={vi.fn()} onClose={vi.fn()} onCreateDataPool={onCreate} />)
    })
    await flush()
    expect(document.body.textContent).toContain('No data pools yet.')
    await act(async () => { button('Create a data pool')!.click() })
    expect(onCreate).toHaveBeenCalled()
  })
})

describe('LinkedDatasetWorkspace', () => {
  const linking = { projectId: 'p', onOpenDataPool: vi.fn(), onUpdateLink: vi.fn() }
  const render = async (source = linkedDatasetFor({ id: 'pool-1', name: 'Customer accounts' }, 'users', ['email'])) => {
    await act(async () => {
      root.render(<LinkedDatasetWorkspace script={script()} index={0} source={source} linking={linking} onShowParameter={vi.fn()} />)
    })
    await flush()
  }

  it('shows the data pool, the columns the script reads, a preview, and new columns to take', async () => {
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customer accounts', { columns: ['email', 'id', 'tier'] }), rows: [{ id: 'r1', pool_id: 'pool-1', data: { email: 'a@example.test', id: '1', tier: 'gold' } }], total: 1204 })
    await render()
    expect(document.body.textContent).toContain('Rows come from the project data pool Customer accounts · 1,204 stored rows')
    expect(document.body.textContent).toContain('Showing the first 1 of 1,204 stored rows.')
    expect(document.body.textContent).toContain('a@example.test')
    expect(document.body.textContent).toContain('It has 2 columns the link does not list: id, tier.')
    await act(async () => { button('Update link')!.click() })
    expect(linking.onUpdateLink).toHaveBeenCalledWith(0, { columns: ['email', 'id', 'tier'], pool_name: 'Customer accounts' })
    await act(async () => { button('Open data pool')!.click() })
    expect(linking.onOpenDataPool).toHaveBeenCalledWith('pool-1')
  })

  it('says when the data pool is gone, archived, or the link must be chosen again', async () => {
    apiMock.getDataPool.mockRejectedValueOnce(Object.assign(new Error('not found'), { status: 404 }))
    await render()
    expect(document.body.textContent).toContain('is not in this project, or no longer exists (last known name: Customer accounts)')

    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customer accounts', { archived_at: '2026-11-02T00:00:00Z' }), rows: [], total: 3 })
    await act(async () => root.unmount())
    root = createRoot(container)
    await render()
    expect(document.body.textContent).toContain('Customer accounts is archived. Creating a test or starting a replay is refused while it is.')

    await act(async () => root.unmount())
    root = createRoot(container)
    await render({ ...linkedDatasetFor({ id: 'pool-1', name: 'Customer accounts' }, 'users', []), pool_id: '' })
    expect(document.body.textContent).toContain('links a data pool that must be chosen again')
  })

  it('tells a load failure apart from a missing data pool', async () => {
    apiMock.getDataPool.mockRejectedValueOnce(Object.assign(new Error('server unavailable'), { status: 503 }))
    await render()
    expect(document.body.textContent).toContain('Could not load the data pool.')
    expect(document.body.textContent).not.toContain('no longer exists')
  })
})

describe('LinkedDatasetWorkspace switching links', () => {
  it('never shows one data pool\'s answer for another, even when the second read fails', async () => {
    const linking = { projectId: 'p', onOpenDataPool: vi.fn(), onUpdateLink: vi.fn() }
    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-x', 'Orders', { columns: ['order_id'] }), rows: [], total: 7 })
    const renderLink = async (source: ReturnType<typeof linkedDatasetFor>) => {
      await act(async () => {
        root.render(<LinkedDatasetWorkspace script={script()} index={0} source={source} linking={linking} onShowParameter={vi.fn()} />)
      })
      await flush()
    }
    await renderLink(linkedDatasetFor({ id: 'pool-x', name: 'Orders' }, 'orders', ['order_id']))
    expect(document.body.textContent).toContain('the project data pool Orders')
    apiMock.getDataPool.mockRejectedValueOnce(Object.assign(new Error('unavailable'), { status: 503 }))
    await renderLink(linkedDatasetFor({ id: 'pool-y', name: 'Customers' }, 'users', ['email']))
    expect(document.body.textContent).toContain('Could not load the data pool.')
    expect(document.body.textContent).not.toContain('Orders')
    expect(button('Update link')).toBeUndefined()
    expect(button('Open data pool')).toBeUndefined()
  })

  it('marks preview rows that runs skip, and changes the row strategy through the link', async () => {
    const linking = { projectId: 'p', onOpenDataPool: vi.fn(), onUpdateLink: vi.fn() }
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customer accounts', { columns: ['email'] }), rows: [{ id: 'r1', pool_id: 'pool-1', data: { email: 'a@example.test' }, status: 'disabled' }], total: 1 })
    await act(async () => {
      root.render(<LinkedDatasetWorkspace script={script()} index={2} source={linkedDatasetFor({ id: 'pool-1', name: 'Customer accounts' }, 'users', ['email'])} linking={linking} onShowParameter={vi.fn()} />)
    })
    await flush()
    expect(document.body.textContent).toContain('disabled: runs skip it')
    // Its only stored row is skipped, so a test or replay would be refused.
    expect(document.body.textContent).toContain('The data pool Customer accounts has no active rows.')
    const select = Array.from(document.querySelectorAll('label')).find(label => label.textContent?.startsWith('Row strategy'))!.querySelector('select') as HTMLSelectElement
    await act(async () => {
      select.value = 'random'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(linking.onUpdateLink).toHaveBeenCalledWith(2, { strategy: 'random' })
  })
})

describe('LinkDataPoolDialog columns and names', () => {
  it('learns the columns from rows when a data pool has no column list, and links under the alias', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('pool-9', 'Loose rows', { columns: [] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-9', 'Loose rows', { columns: [] }), rows: [{ id: 'r', pool_id: 'pool-9', data: { email: 'x', tier: 'y' } }], total: 1 })
    const onLink = vi.fn()
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'alias', alias: 'users' }} onLink={onLink} onClose={vi.fn()} />)
    })
    await flush()
    expect(document.body.textContent).toContain('Columns not known yet')
    await act(async () => { (document.querySelector('input[type="radio"]') as HTMLInputElement).click() })
    await act(async () => { button('Link data pool')!.click() })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenCalledWith('pool-9', { limit: 100, cursor: '' })
    expect(onLink).toHaveBeenCalledWith(expect.objectContaining({ name: 'users', pool_id: 'pool-9', columns: ['email', 'tier'] }))
  })
})
