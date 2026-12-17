// @vitest-environment jsdom
// The shared data pool editor, as Shared assets › Test data (TestDataSection)
// shows it beside the project's live tables. Live tables are covered by
// ProjectLiveTablesPanel.test.tsx and TestDataSection.test.tsx.

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import TestDataSection from './TestDataSection'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import type { Project } from '../types'
import { ApiError } from '../hooks/apiClient'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const { downloadBlobMock } = vi.hoisted(() => ({
  downloadBlobMock: vi.fn(),
}))

const apiMock = {
  listDataPools: vi.fn(),
  getDataPool: vi.fn(),
  createDataPool: vi.fn(),
  updateDataPool: vi.fn(),
  deleteDataPool: vi.fn(),
  createDataPoolRow: vi.fn(),
  updateDataPoolRow: vi.fn(),
  deleteDataPoolRow: vi.fn(),
  commitDataPoolChanges: vi.fn(),
  importDataPoolRows: vi.fn(),
  exportDataPoolRows: vi.fn(),
  listProjectLiveTables: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('../utils/fileUtils', () => ({
  downloadBlob: downloadBlobMock,
}))
// What uses each asset is read by its own hook; tests set it directly.
const sharedAssetUsage = vi.hoisted(() => ({ value: null as import('../types/sharedAssets').SharedAssetUsage | null, refresh: vi.fn() }))
vi.mock('./useSharedAssetUsage', () => ({ useSharedAssetUsage: () => ({ usage: sharedAssetUsage.value, error: '', refresh: sharedAssetUsage.refresh }) }))

// The workspace the page renders the manager for.
const projectContextMock = {
  projects: [{ id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }] as Project[],
  activeProject: { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' } as Project | null,
}

function seedProjectCatalog(projects: Project[]) {
  projectContextMock.projects = projects
}

// The section id the page gives it, so a test can scope its queries.
function renderManager(testRoot: Root, options: { preferredPoolId?: string; canManage?: boolean } = {}) {
  testRoot.render(
    <div id="settings-section-data-pools">
      {/* Keyed as the page keys it, so a new link remounts the section. */}
      <TestDataSection key={options.preferredPoolId || ''} project={projectContextMock.activeProject!} canManage={options.canManage ?? true} resourceId={options.preferredPoolId} />
    </div>,
  )
}

describe('DataPoolsManager', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    window.sessionStorage.clear()
    projectContextMock.projects = [{ id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }]
    projectContextMock.activeProject = { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    apiMock.listDataPools.mockResolvedValue({ data_pools: [] })
    apiMock.getDataPool.mockResolvedValue({ rows: [] })
    apiMock.commitDataPoolChanges.mockReset().mockImplementation(async (poolId: string, body: { target_name?: string; mode: string; columns?: string[]; dry_run?: boolean }) => ({
      data_pool: { id: body.mode === 'replace' ? poolId : 'pool-copy', name: body.target_name || 'Customers', columns: body.columns || ['customer_id'], project_id: 'project-1', created_at: '', updated_at: '' },
      row_count: 1,
      active_row_count: 1,
      revision: '2',
      replayed: false,
      dry_run: Boolean(body.dry_run),
      script_impact: { linked_script_count: 0, breaking: false, has_no_active_rows: false, affected_scripts: [] },
    }))
    apiMock.listProjectLiveTables.mockResolvedValue({ tables: [] })
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
    downloadBlobMock.mockReset()
    window.sessionStorage.clear()
  })

  it('shows a viewer the pools and rows to read and export, with no way to change them', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['email'], created_at: '', updated_at: '' }], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-1', name: 'Customers', columns: ['email'] }, rows: [{ id: 'r1', pool_id: 'pool-1', data: { email: 'a@example.test' }, version: 1, status: 'active', created_at: '', updated_at: '' }], total: 1 })
    await act(async () => renderManager(root, { canManage: false }))
    await flushPromises()
    await flushPromises()
    const section = container.querySelector('#settings-section-data-pools')
    expect(section?.textContent).toContain('You can view and export these data pools, and preview and export live tables (audited). Editors and project admins can create and change them.')
    expect(section?.textContent).not.toContain('New')
    expect(section?.querySelector('input[placeholder="Data pool name, e.g. Customer Accounts"]')).toBeNull()
    const buttons = Array.from(section?.querySelectorAll('button') || []).map(button => button.textContent?.trim())
    expect(buttons).not.toContain('Delete')
    expect(buttons).not.toContain('Import CSV…')
    expect(buttons).not.toContain('Add column')
    expect(buttons).toContain('Export CSV')
    expect(section?.querySelector('[aria-label="Delete row 1"]')).toBeNull()
    expect(section?.querySelector('.data-grid input:not([type="checkbox"]):not([type="search"])')).toBeNull()
    expect(section?.textContent).toContain('a@example.test')
  })

  it('surfaces a data-pool breadcrumb left by a create that preceded a remount', async () => {
    seedProjectCatalog([{ id: 'project-2', name: 'Payments', created_at: '', updated_at: '' }])
    projectContextMock.activeProject = { id: 'project-2', name: 'Payments', created_at: '', updated_at: '' }
    window.sessionStorage.setItem('apexload.settings.dataPoolNotice', JSON.stringify({
      at: Date.now(),
      value: 'Created data pool "Orders" in project "Customer Portal". Switch to that project to manage it.',
    }))

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()

    expect(container.querySelector('#settings-section-data-pools')?.textContent)
      .toContain('Created data pool "Orders" in project "Customer Portal". Switch to that project to manage it.')
    // The crumb is peeked, not consumed: the remount chain a scope switch
    // causes must be able to re-read it until the freshness bound retires it.
    expect(window.sessionStorage.getItem('apexload.settings.dataPoolNotice')).not.toBeNull()
  })


  it('names the project a new data pool lands in', async () => {
    seedProjectCatalog([{ id: 'project-1', name: 'Customer Portal', created_at: '', updated_at: '' }])
    projectContextMock.activeProject = { id: 'project-1', name: 'Customer Portal', created_at: '', updated_at: '' }

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    const poolSection = container.querySelector('#settings-section-data-pools')
    await act(async () => { Array.from(poolSection!.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'New')!.click() })

    expect(poolSection?.querySelector('#test-data-new')?.hasAttribute('hidden')).toBe(false)
    expect(poolSection?.querySelector('[data-new-kind="pool"]')?.hasAttribute('hidden')).toBe(false)
    expect(poolSection?.textContent).toContain('Creates in project "Customer Portal".')
  })


  it('imports CSV rows through the dry-run preview and exports the pool', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
      count: 1,
    })
    apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-1', name: 'Customers' }, rows: [], total: 0 })
    apiMock.importDataPoolRows
      .mockResolvedValueOnce({
        dry_run: true,
        mode: 'append',
        columns: ['customer_id', 'region'],
        row_count: 2,
        sample_rows: [{ customer_id: 'C-1', region: 'east' }, { customer_id: 'C-2', region: 'west' }],
        warnings: [],
      })
      .mockResolvedValueOnce({ mode: 'append', columns: ['customer_id', 'region'], imported: 2, total: 2, warnings: [] })
    const exportBlob = new Blob(['customer_id,region\nC-1,east\n'], { type: 'text/csv' })
    apiMock.exportDataPoolRows.mockResolvedValue({ blob: exportBlob, filename: 'Customers.csv' })
    downloadBlobMock.mockResolvedValue('browser_started')

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    expect(section).toBeTruthy()
    if (!section) return
    const fileInput = section.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) return

    const file = new File(['customer_id,region\nC-1,east\nC-2,west\n'], 'customers.csv', { type: 'text/csv' })
    Object.defineProperty(fileInput, 'files', { value: [file], configurable: true })
    await act(async () => {
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.importDataPoolRows).toHaveBeenCalledWith('pool-1', file, { dryRun: true })
    expect(section.textContent).toContain('Import preview')
    expect(section.textContent).toContain('customers.csv')

    apiMock.getDataPool.mockResolvedValue({
      data_pool: { id: 'pool-1', name: 'Customers' },
      rows: [
        { id: 'row-1', pool_id: 'pool-1', data: { customer_id: 'C-1', region: 'east' }, version: 1, created_at: '2026-05-18T12:00:00Z', updated_at: '2026-05-18T12:00:00Z' },
        { id: 'row-2', pool_id: 'pool-1', data: { customer_id: 'C-2', region: 'west' }, version: 1, created_at: '2026-05-18T12:00:00Z', updated_at: '2026-05-18T12:00:00Z' },
      ],
      total: 2,
    })

    const confirmButton = Array.from(section.querySelectorAll('button')).find(button => button.textContent?.includes('Append 2 row(s)'))
    expect(confirmButton).toBeTruthy()
    if (!confirmButton) return
    await act(async () => {
      confirmButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.importDataPoolRows).toHaveBeenCalledWith('pool-1', file, { mode: 'append' })
    expect(section.textContent).toContain('Imported 2 row(s)')
    expect(section.textContent).toContain('2 rows')

    const exportButton = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Export CSV')
    expect(exportButton).toBeTruthy()
    if (!exportButton) return
    await act(async () => {
      exportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.exportDataPoolRows).toHaveBeenCalledWith('pool-1')
    expect(downloadBlobMock).toHaveBeenCalledWith(exportBlob, 'Customers.csv')
    expect(section.textContent).toContain('Exported Customers.csv.')
  })


  it('starts a replace-only empty APEX backup preview in replace mode', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
      count: 1,
    })
    apiMock.getDataPool.mockReset()
    apiMock.getDataPool.mockResolvedValue({
      data_pool: { id: 'pool-1', name: 'Customers' },
      rows: [{ id: 'row-1', pool_id: 'pool-1', data: { customer_id: 'C-1' }, version: 1, created_at: '', updated_at: '' }],
      total: 1,
    })
    apiMock.importDataPoolRows.mockReset()
    apiMock.importDataPoolRows
      .mockResolvedValueOnce({
        dry_run: true,
        mode: 'append',
        columns: [],
        row_count: 0,
        sample_rows: [],
        warnings: [],
        append_warning: 'an empty APEX data pool export can only be imported with mode=replace',
      })
      .mockResolvedValueOnce({
        mode: 'replace',
        columns: [],
        imported: 0,
        deleted: 1,
        total: 0,
        warnings: [],
      })

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    const fileInput = section?.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) return
    const file = new File(['# APEXLOAD-DATA-POOL-EMPTY\n'], 'empty.apexload.csv', { type: 'text/csv' })
    Object.defineProperty(fileInput, 'files', { value: [file], configurable: true })
    await act(async () => {
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    const modeSelect = section?.querySelector('select[aria-label="Import mode"]') as HTMLSelectElement | null
    expect(modeSelect?.value).toBe('replace')
    expect(section?.textContent).toContain('can only be imported with mode=replace')
    const confirmButton = Array.from(section?.querySelectorAll('button') || [])
      .find(button => button.textContent?.includes('Replace with 0 row(s)'))
    expect(confirmButton).toBeTruthy()
    if (!confirmButton) return

    await act(async () => {
      confirmButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.importDataPoolRows).toHaveBeenNthCalledWith(1, 'pool-1', file, { dryRun: true })
    expect(apiMock.importDataPoolRows).toHaveBeenNthCalledWith(2, 'pool-1', file, { mode: 'replace' })
  })


  it('reports a created data pool as committed when only the list reconciliation fails', async () => {
    apiMock.listDataPools.mockReset()
    apiMock.listDataPools
      .mockResolvedValueOnce({ data_pools: [], count: 0 })
      .mockRejectedValueOnce(new Error('read replica unavailable'))
    apiMock.createDataPool.mockReset()
    apiMock.createDataPool.mockResolvedValue({
      id: 'pool-1',
      name: 'Customers',
      description: '',
      project_id: 'project-1',
      created_at: '',
      updated_at: '',
    })

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    const nameInput = section?.querySelector('input[placeholder^="Data pool name"]') as HTMLInputElement | null
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    await setFieldValue(nameInput, 'Customers')
    const addPool = Array.from(section?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Create data pool')
    expect(addPool).toBeTruthy()
    if (!addPool) return
    await act(async () => {
      addPool.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      addPool.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.createDataPool).toHaveBeenCalledWith({
      name: 'Customers',
      description: '',
      project_id: 'project-1',
    })
    expect(apiMock.createDataPool).toHaveBeenCalledTimes(1)
    expect(section?.textContent).toContain('The create succeeded—do not retry.')
    expect(section?.textContent).not.toContain('Unable to create data pool')
  })


  it('serializes a pool delete and reports it as committed when list reconciliation fails', async () => {
    apiMock.listDataPools.mockReset()
    apiMock.listDataPools
      .mockResolvedValueOnce({
        data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
        count: 1,
      })
      .mockRejectedValueOnce(new Error('read replica unavailable'))
    apiMock.getDataPool.mockResolvedValue({
      data_pool: { id: 'pool-1', name: 'Customers' },
      rows: [],
      total: 0,
    })
    apiMock.deleteDataPool.mockReset()
    apiMock.deleteDataPool.mockResolvedValue({ deleted: 'pool-1' })

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    const deleteButton = Array.from(section?.querySelectorAll('.settings-release-row > .settings-inline-actions button') || [])
      .find(button => button.textContent === 'Delete')
    expect(deleteButton).toBeTruthy()
    if (!deleteButton) return
    await act(async () => {
      deleteButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const confirm = Array.from(container.querySelectorAll('[role="dialog"] button'))
      .find(button => button.textContent === 'Delete data pool')
    expect(confirm).toBeTruthy()
    if (!confirm) return
    await act(async () => {
      confirm.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      confirm.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.deleteDataPool).toHaveBeenCalledWith('pool-1')
    expect(apiMock.deleteDataPool).toHaveBeenCalledTimes(1)
    expect(section?.textContent).toContain('The delete succeeded—do not retry.')
    expect(section?.textContent).not.toContain('Unable to delete data pool')
  })


  it('says which scenarios bind each pool, links them, and lists them before a delete they block', async () => {
    sharedAssetUsage.value = { project_id: 'project-1', data_pools: { 'pool-1': [{ id: 'scenario-1', name: 'Checkout run', alias: 'customers' }] }, live_tables: {}, object_repositories: {}, correlation_rulesets: {} }
    try {
      apiMock.listDataPools.mockResolvedValue({ data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }, { id: 'pool-2', name: 'Idle', project_id: 'project-1', created_at: '', updated_at: '' }], count: 2 })
      apiMock.getDataPool.mockResolvedValue({ data_pool: { id: 'pool-1', name: 'Customers' }, rows: [], total: 0 })
      await act(async () => renderManager(root))
      await flushPromises()
      await flushPromises()
      const section = container.querySelector('#settings-section-data-pools')!
      const rows = Array.from(section.querySelectorAll('.settings-release-row'))
      expect(rows.map(row => row.querySelector('small')?.textContent)).toEqual([expect.stringContaining('Used by 1 scenario'), expect.stringContaining('Not used by a script')])
      // The open pool links its scenario at the Data step, where the binding is changed.
      const link = section.querySelector<HTMLAnchorElement>('.shared-asset-used-by a')
      expect(link?.textContent).toBe('Checkout run')
      expect(link?.getAttribute('href')).toBe('#/tests?view=builder&scenarioId=scenario-1&step=data&projectId=project-1')

      const deleteFor = (row: Element) => Array.from(row.querySelectorAll('.settings-inline-actions button')).find(button => button.textContent?.trim() === 'Delete')!
      sharedAssetUsage.refresh.mockClear()
      await act(async () => deleteFor(rows[0]).dispatchEvent(new MouseEvent('click', { bubbles: true })))
      // A fresh read, so the list is current when it is shown.
      expect(sharedAssetUsage.refresh).toHaveBeenCalled()
      let dialog = container.querySelector('[role="dialog"]')!
      expect(dialog.textContent).toContain('cannot be deleted while scenarios bind it')
      expect(dialog.querySelector('.shared-asset-used-by a')?.textContent).toBe('Checkout run')
      const confirm = () => Array.from(container.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent === 'Delete data pool')!
      expect(confirm().disabled).toBe(true)
      await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent === 'Cancel')!.click())

      await act(async () => deleteFor(rows[1]).dispatchEvent(new MouseEvent('click', { bubbles: true })))
      dialog = container.querySelector('[role="dialog"]')!
      expect(dialog.textContent).toContain('No scenario binds it.')
      expect(confirm().disabled).toBe(false)
    } finally {
      sharedAssetUsage.value = null
    }
  })

  it('opens a repository-linked pool and never silently selects a different pool for an unavailable link', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [{ id: 'pool-linked', name: 'Linked pool', project_id: 'project-1', created_at: '', updated_at: '' }, { id: 'pool-other', name: 'Other pool', project_id: 'project-1', created_at: '', updated_at: '' }], count: 2 })
    const render = (resourceId: string) => {
      window.location.hash = `#/repository?setting=test-data&resourceId=${resourceId}`
      renderManager(root, { preferredPoolId: resourceId })
    }
    await act(async () => render('pool-linked'))
    await flushPromises()
    expect(apiMock.listDataPools).toHaveBeenCalledWith('project-1', true)
    expect(container.querySelector('#settings-section-data-pools .settings-release-row.active')?.textContent).toContain('Linked pool')
    await act(async () => render('missing'))
    await flushPromises()
    expect(container.querySelector('#settings-section-data-pools .settings-release-row.active')).toBeNull()
    expect(container.querySelector('[aria-label="Data pool details"]')).toBeNull()
    expect(container.textContent).toContain('The linked item is not in this project')
    window.location.hash = ''
  })


  it('does not let a slow data-pool response from the previous project overwrite the active project', async () => {
    type DataPoolListResponse = { data_pools: Array<{ id: string; name: string; project_id: string; created_at: string; updated_at: string }>; count: number }
    let resolveProjectOne: ((response: DataPoolListResponse) => void) | undefined
    let resolveProjectTwo: ((response: DataPoolListResponse) => void) | undefined
    apiMock.listDataPools.mockImplementation((projectId?: string) => new Promise<DataPoolListResponse>(resolve => {
      if (projectId === 'project-1') resolveProjectOne = resolve
      if (projectId === 'project-2') resolveProjectTwo = resolve
    }))

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    expect(apiMock.listDataPools).toHaveBeenCalledWith('project-1', true)

    projectContextMock.activeProject = { id: 'project-2', name: 'Payments', created_at: '', updated_at: '' }
    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    expect(apiMock.listDataPools).toHaveBeenCalledWith('project-2', true)

    await act(async () => {
      resolveProjectTwo?.({
        data_pools: [{ id: 'pool-2', name: 'Payment Accounts', project_id: 'project-2', created_at: '', updated_at: '' }],
        count: 1,
      })
    })
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    expect(section?.textContent).toContain('Payment Accounts')
    expect(section?.textContent).not.toContain('Checkout Customers')

    await act(async () => {
      resolveProjectOne?.({
        data_pools: [{ id: 'pool-1', name: 'Checkout Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
        count: 1,
      })
    })
    await flushPromises()

    expect(section?.textContent).toContain('Payment Accounts')
    expect(section?.textContent).not.toContain('Checkout Customers')
  })


  it('loads data-pool rows beyond the first bounded page', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
      count: 1,
    })
    const firstPage = Array.from({ length: 100 }, (_, index) => ({
      id: `row-${index + 1}`,
      pool_id: 'pool-1',
      data: { customer_id: `C-${index + 1}` },
      version: 1,
      created_at: '2026-05-18T12:00:00Z',
      updated_at: '2026-05-18T12:00:00Z',
    }))
    apiMock.getDataPool.mockImplementation((_poolId: string, page?: { limit?: number; cursor?: string }) => {
      if (page?.cursor === 'cursor-after-row-100') {
        return Promise.resolve({
          data_pool: { id: 'pool-1', name: 'Customers' },
          rows: [{
            id: 'row-101',
            pool_id: 'pool-1',
            data: { customer_id: 'C-101' },
            version: 1,
            created_at: '2026-05-18T12:00:00Z',
            updated_at: '2026-05-18T12:00:00Z',
          }],
          total: 101,
          limit: 100,
          offset: 100,
          revision: 'revision-1',
          has_more: false,
          next_cursor: '',
        })
      }
      return Promise.resolve({
        data_pool: { id: 'pool-1', name: 'Customers' },
        rows: firstPage,
        total: 101,
        limit: 100,
        offset: 0,
        revision: 'revision-1',
        has_more: true,
        next_cursor: 'cursor-after-row-100',
      })
    })

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    expect(section?.textContent).toContain('Showing 100 of 101 rows')
    expect(Array.from(section?.querySelectorAll('button') || []).find(button => button.textContent?.includes('Load more rows'))).toBeUndefined()
    const scrollEl = section?.querySelector('.data-grid-scroll') as HTMLDivElement | null
    expect(scrollEl).toBeTruthy()
    if (!scrollEl) return

    Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })
    scrollEl.scrollTop = 900
    await act(async () => {
      scrollEl.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.getDataPool).toHaveBeenCalledWith('pool-1', { limit: 100, cursor: 'cursor-after-row-100' })
    expect(dataPoolGridText(section)).toContain('C-101')
    expect(section?.textContent).toContain('101 rows')
    expect(section?.textContent).not.toContain('Load more rows')
  })


  it('restarts data-pool pagination when the revision-bound cursor becomes stale', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
      count: 1,
    })
    apiMock.getDataPool
      .mockReset()
      .mockResolvedValueOnce({
        data_pool: { id: 'pool-1', name: 'Customers' },
        rows: [{
          id: 'row-stale',
          pool_id: 'pool-1',
          data: { customer_id: 'C-stale' },
          version: 1,
          created_at: '2026-05-18T12:00:00Z',
          updated_at: '2026-05-18T12:00:00Z',
        }],
        total: 2,
        limit: 100,
        offset: 0,
        revision: 'revision-1',
        has_more: true,
        next_cursor: 'cursor-after-stale-row',
      })
      .mockRejectedValueOnce(new ApiError('data pool rows changed while pages were being loaded', 409))
      .mockResolvedValueOnce({
        data_pool: { id: 'pool-1', name: 'Customers' },
        rows: [{
          id: 'row-fresh',
          pool_id: 'pool-1',
          data: { customer_id: 'C-fresh' },
          version: 1,
          created_at: '2026-05-18T12:01:00Z',
          updated_at: '2026-05-18T12:01:00Z',
        }],
        total: 1,
        limit: 100,
        offset: 0,
        revision: 'revision-2',
        has_more: false,
        next_cursor: '',
      })

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    const scrollEl = section?.querySelector('.data-grid-scroll') as HTMLDivElement | null
    expect(scrollEl).toBeTruthy()
    if (!scrollEl) return

    Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })
    scrollEl.scrollTop = 900
    await act(async () => {
      scrollEl.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.getDataPool).toHaveBeenNthCalledWith(2, 'pool-1', { limit: 100, cursor: 'cursor-after-stale-row' })
    expect(apiMock.getDataPool).toHaveBeenNthCalledWith(3, 'pool-1', { limit: 100, cursor: '' })
    expect(dataPoolGridText(section)).toContain('C-fresh')
    expect(dataPoolGridText(section)).not.toContain('C-stale')
    expect(section?.textContent).toContain('refreshed from the beginning')
  })


  it('ignores a stale initial row-load failure after a newer mutation refresh succeeds', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['customer_id'], created_at: '', updated_at: '' }],
      count: 1,
    })
    let rejectInitialLoad: ((reason?: unknown) => void) | undefined
    apiMock.getDataPool.mockReset()
    apiMock.getDataPool
      .mockImplementationOnce(() => new Promise((_resolve, reject) => {
        rejectInitialLoad = reject
      }))
      .mockResolvedValueOnce({
        data_pool: { id: 'pool-1', name: 'Customers' },
        rows: [{
          id: 'row-1',
          pool_id: 'pool-1',
          data: { customer_id: 'C-10001' },
          version: 1,
          created_at: '',
          updated_at: '',
        }],
        total: 1,
        has_more: false,
        next_cursor: '',
      })
    apiMock.importDataPoolRows.mockReset().mockResolvedValue({
      dry_run: true,
      mode: 'append',
      columns: ['customer_id'],
      row_count: 1,
      imported: 1,
      total: 1,
      sample_rows: [{ customer_id: 'C-10001' }],
      warnings: [],
    })

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    const fileInput = section?.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) return
    const file = new File(['customer_id\nC-10001\n'], 'customers.csv', { type: 'text/csv' })
    Object.defineProperty(fileInput, 'files', { value: [file], configurable: true })
    await act(async () => {
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()
    const appendBtn = Array.from(section?.querySelectorAll('button') || [])
      .find(button => button.textContent?.includes('Append 1 row(s)'))
    expect(appendBtn).toBeTruthy()
    if (!appendBtn) return
    await act(async () => {
      appendBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await flushPromises()
    expect(dataPoolGridText(section)).toContain('C-10001')

    await act(async () => {
      rejectInitialLoad?.(new Error('stale initial row read failed'))
    })
    await flushPromises()

    expect(dataPoolGridText(section)).toContain('C-10001')
    expect(section?.textContent?.toLowerCase()).not.toContain('stale initial row read failed')
    expect(section?.textContent).not.toContain('Unable to load data pool rows')
  })


  it('shows pool rows one column per parameter in the pool\'s column order', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['zip', 'customer_id'], created_at: '', updated_at: '' }],
      count: 1,
    })
    apiMock.getDataPool.mockReset().mockResolvedValue({
      data_pool: { id: 'pool-1', name: 'Customers', columns: ['zip', 'customer_id'] },
      rows: [
        { id: 'row-1', pool_id: 'pool-1', data: { customer_id: 'C-1', zip: '10001', email: 'a@example.test' }, version: 1, created_at: '', updated_at: '2026-05-18T12:00:00Z' },
        { id: 'row-2', pool_id: 'pool-1', status: 'consumed', data: { customer_id: 'C-2' }, version: 2, created_at: '', updated_at: '2026-05-18T12:00:00Z' },
      ],
      total: 2,
      has_more: false,
      next_cursor: '',
    })
    apiMock.createDataPoolRow.mockReset()
    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()
    const section = container.querySelector('#settings-section-data-pools')!
    const headers = Array.from(section.querySelectorAll('table[aria-label="Rows of Customers"] thead th')).map(cell => cell.textContent)
    // Stored order first, then columns only rows use; selection checkbox + # occupy first 2 header cells.
    expect(headers.slice(2, 5).map(h => h?.replace(/[↕↑↓▾▼\d]+/g, '').trim())).toEqual(['zip', 'customer_id', 'email'])
    expect(section.textContent).not.toContain('{"')
    expect(dataPoolCell(section, 'zip, row 1')?.value).toBe('10001')
    expect(dataPoolCell(section, 'zip, row 2')?.placeholder).toBe('—')
    // Inactive rows say so; status and version sit behind the details toggle.
    expect(section.textContent).toContain('consumed, skipped by runs')
    expect(section.textContent).not.toContain('version 2')
    const toggle = Array.from(section.querySelectorAll('label')).find(label => label.textContent === 'Show row details')?.querySelector('input')
    await act(async () => { toggle?.click() })
    expect(section.textContent).toContain('consumed · version 2')

    // An empty new row is not staged.
    const addButton = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Add row')!
    await act(async () => addButton.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(section.textContent).toContain('Type at least one value before adding the row.')
    expect(apiMock.commitDataPoolChanges).not.toHaveBeenCalled()
  })


  it('stages column additions and removals with Undo/Redo and commits on Replace confirmation', async () => {
    sharedAssetUsage.value = { project_id: 'project-1', data_pools: {}, live_tables: {}, object_repositories: {}, correlation_rulesets: {} }
    const pool = { id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['customer_id'], created_at: '', updated_at: '2026-05-18T12:00:00Z' }
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool], count: 1 })
    apiMock.getDataPool.mockReset().mockResolvedValue({ data_pool: pool, rows: [], total: 0, has_more: false, next_cursor: '', revision: '1' })
    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()
    const section = container.querySelector('#settings-section-data-pools')!
    const addColumn = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Add column')!
    await act(async () => addColumn.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    const nameInput = Array.from(section.querySelectorAll('label')).find(label => label.textContent?.startsWith('Column name'))?.querySelector('input') as HTMLInputElement
    await setFieldValue(nameInput, 'customer_id')
    const submit = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Add')!
    await act(async () => submit.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(section.textContent).toContain('There is already a column named "customer_id".')

    await setFieldValue(nameInput, 'region')
    await act(async () => submit.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()
    expect(dataPoolCell(section, 'region, new row')).toBeTruthy()
    expect(apiMock.commitDataPoolChanges).not.toHaveBeenCalled()

    // An unused column can be removed, then restored via Undo.
    const emptyColumns = section.querySelector('.data-grid-empty-columns[role="group"]')!
    expect([...emptyColumns.querySelectorAll('button')].map(button => button.textContent)).toEqual(['Remove customer_id', 'Remove region'])
    await act(async () => [...emptyColumns.querySelectorAll('button')].find(button => button.textContent === 'Remove region')!.click())
    expect(dataPoolCell(section, 'region, new row')).toBeNull()

    const undoBtn = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Undo')!
    await act(async () => undoBtn.click())
    expect(dataPoolCell(section, 'region, new row')).toBeTruthy()

    const saveBtn = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Save changes…')!
    await act(async () => saveBtn.click())
    await flushPromises()
    const confirmReplace = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Replace existing data pool')!
    await act(async () => confirmReplace.click())
    await flushPromises()
    expect(apiMock.commitDataPoolChanges).toHaveBeenLastCalledWith('pool-1', expect.objectContaining({
      mode: 'replace',
      has_columns: true,
      columns: ['customer_id', 'region'],
      if_rows_revision: '1',
    }))
  })


  it('stages pasted spreadsheet rows in one Undo/Redo step and commits them atomically', async () => {
    const pool = { id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['customer_id', 'region'], created_at: '', updated_at: '' }
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool], count: 1 })
    apiMock.getDataPool.mockReset().mockResolvedValue({ data_pool: pool, rows: [], total: 0, has_more: false, next_cursor: '', revision: '1' })
    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()
    const section = container.querySelector('#settings-section-data-pools')!
    const cell = dataPoolCell(section, 'customer_id, new row')!
    const paste = new Event('paste', { bubbles: true, cancelable: true }) as Event & { clipboardData: { getData: (type: string) => string } }
    paste.clipboardData = { getData: () => 'region\tcustomer_id\neast\tC-1\nwest\tC-2\n' }
    await act(async () => { cell.dispatchEvent(paste) })
    await flushPromises()
    expect(dataPoolGridText(section)).toContain('C-1')
    expect(dataPoolGridText(section)).toContain('C-2')
    expect(apiMock.commitDataPoolChanges).not.toHaveBeenCalled()

    const saveBtn = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Save changes…')!
    await act(async () => saveBtn.click())
    await flushPromises()
    const confirmReplace = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Replace existing data pool')!
    await act(async () => confirmReplace.click())
    await flushPromises()
    expect(apiMock.commitDataPoolChanges).toHaveBeenLastCalledWith('pool-1', expect.objectContaining({
      mode: 'replace',
      added_rows: [
        { region: 'east', customer_id: 'C-1' },
        { region: 'west', customer_id: 'C-2' },
      ],
    }))
  })


  it('reports a committed replace as saved when only the reconciliation read fails', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['customer_id'], created_at: '', updated_at: '' }],
      count: 1,
    })
    apiMock.getDataPool
      .mockReset()
      .mockResolvedValueOnce({
        data_pool: { id: 'pool-1', name: 'Customers', columns: ['customer_id'] },
        rows: [],
        total: 0,
        has_more: false,
        next_cursor: '',
        revision: '1',
      })
      .mockRejectedValueOnce(new Error('read replica unavailable'))

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')!
    const newCell = dataPoolCell(section, 'customer_id, new row')!
    await setFieldValue(newCell, 'C-10001')
    const addButton = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Add row')!
    await act(async () => { addButton.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()

    const saveBtn = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Save changes…')!
    await act(async () => saveBtn.click())
    await flushPromises()
    const confirmReplace = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Replace existing data pool')!
    await act(async () => confirmReplace.click())
    await flushPromises()
    await flushPromises()

    expect(apiMock.commitDataPoolChanges).toHaveBeenLastCalledWith('pool-1', expect.objectContaining({
      mode: 'replace',
      added_rows: [{ customer_id: 'C-10001' }],
    }))
    expect(container.textContent).toContain('read replica unavailable')
  })


  it('stages multiple cell edits and bulk deletes, then commits them in one atomic replace or copy', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
      count: 1,
    })
    const rows = [
      { id: 'row-1', pool_id: 'pool-1', data: { customer_id: 'C-1', region: 'east' }, version: 3, created_at: '2026-05-18T12:00:00Z', updated_at: '2026-05-18T12:00:00Z' },
      { id: 'row-2', pool_id: 'pool-1', data: { customer_id: 'C-2', region: 'west' }, version: 1, created_at: '2026-05-18T12:00:00Z', updated_at: '2026-05-18T12:00:00Z' },
      { id: 'row-3', pool_id: 'pool-1', data: { customer_id: 'C-3', region: 'south' }, version: 1, created_at: '2026-05-18T12:00:00Z', updated_at: '2026-05-18T12:00:00Z' },
    ]
    apiMock.getDataPool.mockReset().mockResolvedValue({
      data_pool: { id: 'pool-1', name: 'Customers' },
      rows,
      total: 3,
      has_more: false,
      next_cursor: '',
      revision: '3',
    })

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')!
    const idCell = dataPoolCell(section, 'customer_id, row 1')!
    const regionCell = dataPoolCell(section, 'region, row 1')!
    await setFieldValue(idCell, 'C-99')
    await setFieldValue(regionCell, 'north')
    await act(async () => {
      idCell.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
      regionCell.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    await flushPromises()

    // Select rows 2 and 3 and bulk delete them.
    const box2 = section.querySelector<HTMLInputElement>('input[aria-label="Select row 2"]')!
    const box3 = section.querySelector<HTMLInputElement>('input[aria-label="Select row 3"]')!
    await act(async () => { box2.click(); box3.click() })
    const bulkDeleteBtn = Array.from(section.querySelectorAll('button')).find(b => b.textContent === 'Delete selected (2)')!
    await act(async () => bulkDeleteBtn.click())
    expect(section.querySelectorAll('tbody tr[data-grid-row]')).toHaveLength(1)

    const saveBtn = Array.from(section.querySelectorAll('button')).find(b => b.textContent === 'Save changes…')!
    await act(async () => saveBtn.click())
    await flushPromises()

    // Confirm as a new copy.
    const dialog = document.body.querySelector('[role="dialog"]')!
    const copyRadio = dialog.querySelectorAll<HTMLInputElement>('input[type="radio"]')[1]
    await act(async () => { copyRadio.click() })
    const nameInput = dialog.querySelector<HTMLInputElement>('input.settings-input')!
    await setFieldValue(nameInput, 'Customers Edited Copy')
    const createCopyBtn = Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Create copy')!
    await act(async () => createCopyBtn.click())
    await flushPromises()

    expect(apiMock.commitDataPoolChanges).toHaveBeenLastCalledWith('pool-1', expect.objectContaining({
      mode: 'copy',
      target_name: 'Customers Edited Copy',
      updated_rows: { 'row-1': { customer_id: 'C-99', region: 'north' } },
      deleted_row_ids: ['row-2', 'row-3'],
    }))
  })


  it('stages cell clear-to-unset and saves filtered subsets into a new data pool', async () => {
    const rows = [
      { id: 'r1', pool_id: 'pool-1', data: { customer_id: 'C-1', region: 'east' }, version: 1, created_at: '', updated_at: '' },
      { id: 'r2', pool_id: 'pool-1', data: { customer_id: 'C-2', region: 'west' }, version: 1, created_at: '', updated_at: '' },
    ]
    apiMock.listDataPools.mockResolvedValue({ data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['customer_id', 'region'], created_at: '', updated_at: '' }], count: 1 })
    apiMock.getDataPool.mockReset().mockResolvedValue({
      data_pool: { id: 'pool-1', name: 'Customers', columns: ['customer_id', 'region'] },
      rows,
      total: 2,
      has_more: false,
      next_cursor: '',
      revision: '1',
    })

    await act(async () => { renderManager(root) })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')!
    await act(async () => section.querySelector<HTMLButtonElement>('button[aria-label="Clear region, row 1"]')!.click())
    expect(dataPoolCell(section, 'region, row 1')?.placeholder).toBe('—')

    await act(async () => section.querySelector<HTMLButtonElement>('button[aria-label="Filter region"]')!.click())
    const popover = section.querySelector('.data-grid-filter-popover')!
    const blankCheckbox = Array.from(popover.querySelectorAll<HTMLLabelElement>('label.data-grid-filter-option'))
      .find(l => l.textContent?.includes('(Blank)'))!
      .querySelector<HTMLInputElement>('input[type="checkbox"]')!
    await act(async () => blankCheckbox.click())
    await flushPromises()

    const saveFiltered = Array.from(section.querySelectorAll('button')).find(b => b.textContent === 'Save filtered as data pool…')!
    await act(async () => saveFiltered.click())
    const dialog = document.body.querySelector('[role="dialog"][aria-modal="true"]')!
    const createFilteredBtn = Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Create filtered data pool')!
    await act(async () => createFilteredBtn.click())
    await flushPromises()

    expect(apiMock.commitDataPoolChanges).toHaveBeenLastCalledWith('pool-1', expect.objectContaining({
      mode: 'filtered_copy',
      updated_rows: { r1: { customer_id: 'C-1' } },
      filter_query: expect.objectContaining({ column_filters: { region: [''] } }),
    }))
  })


  it('reports an imported data-pool file as committed when only the reconciliation read fails', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
      count: 1,
    })
    apiMock.getDataPool
      .mockReset()
      .mockResolvedValueOnce({
        data_pool: { id: 'pool-1', name: 'Customers', columns: ['customer_id'] },
        rows: [],
        total: 0,
        has_more: false,
        next_cursor: '',
      })
      .mockRejectedValueOnce(new Error('read replica unavailable'))
    apiMock.importDataPoolRows
      .mockReset()
      .mockResolvedValueOnce({
        dry_run: true,
        mode: 'append',
        columns: ['customer_id'],
        row_count: 2,
        sample_rows: [{ customer_id: 'C-1' }, { customer_id: 'C-2' }],
        warnings: [],
      })
      .mockResolvedValueOnce({
        mode: 'append',
        columns: ['customer_id'],
        imported: 2,
        total: 2,
        warnings: [],
      })

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    const fileInput = section?.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) return
    const file = new File(['customer_id\nC-1\nC-2\n'], 'customers.csv', { type: 'text/csv' })
    Object.defineProperty(fileInput, 'files', { value: [file], configurable: true })
    await act(async () => {
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    const confirmButton = Array.from(section?.querySelectorAll('button') || [])
      .find(button => button.textContent?.includes('Append 2 row(s)'))
    expect(confirmButton).toBeTruthy()
    if (!confirmButton) return
    await act(async () => {
      confirmButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.importDataPoolRows).toHaveBeenCalledWith('pool-1', file, { mode: 'append' })
    expect(container.textContent).toContain('The import succeeded—do not import the file again.')
    expect(container.textContent).not.toContain('Unable to import rows')
  })


  it('resets staged edits cleanly when switching between pools', async () => {
    const rowA = { id: 'row-a', pool_id: 'pool-a', data: { customer_id: 'A' }, version: 1, created_at: '', updated_at: '' }
    const rowB = { id: 'row-b', pool_id: 'pool-b', data: { customer_id: 'B-visible' }, version: 1, created_at: '', updated_at: '' }
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [
        { id: 'pool-a', name: 'Primary Customers', project_id: 'project-1', created_at: '', updated_at: '', row_count: 1 },
        { id: 'pool-b', name: 'Secondary Customers', project_id: 'project-1', created_at: '', updated_at: '', row_count: 1 },
      ],
      count: 2,
    })
    apiMock.getDataPool.mockReset().mockImplementation((poolId: string) => Promise.resolve({
      data_pool: { id: poolId, name: poolId === 'pool-a' ? 'Primary Customers' : 'Secondary Customers' },
      rows: poolId === 'pool-a' ? [rowA] : [rowB],
      total: 1,
      has_more: false,
      next_cursor: '',
    }))

    await act(async () => { renderManager(root) })
    await flushPromises()
    await flushPromises()
    const section = container.querySelector('#settings-section-data-pools')!
    await act(async () => { Array.from(section.querySelectorAll<HTMLButtonElement>('.data-grid-actions button')).find(button => button.textContent === 'Delete')!.click() })
    expect(section.textContent).toContain('1 unsaved change')

    const poolBButton = Array.from(section.querySelectorAll<HTMLButtonElement>('button.settings-release-main')).find(button => button.textContent?.includes('Secondary Customers'))!
    await act(async () => { poolBButton.click() })
    await flushPromises()
    expect(dataPoolGridText(section)).toContain('B-visible')
    expect(section.textContent).not.toContain('unsaved change')
  })


  it('discards a late import preview after the user selects another data pool', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [
        { id: 'pool-a', name: 'Primary Customers', project_id: 'project-1', created_at: '', updated_at: '' },
        { id: 'pool-b', name: 'Secondary Customers', project_id: 'project-1', created_at: '', updated_at: '' },
      ],
      count: 2,
    })
    apiMock.getDataPool.mockReset()
    apiMock.getDataPool.mockImplementation((poolId: string) => Promise.resolve({
      data_pool: { id: poolId, name: poolId === 'pool-a' ? 'Primary Customers' : 'Secondary Customers' },
      rows: [],
      total: 0,
      has_more: false,
      next_cursor: '',
    }))
    let resolvePreview: ((value: {
      dry_run: boolean
      mode: string
      columns: string[]
      row_count: number
      sample_rows: Array<{ customer_id: string }>
      warnings: string[]
    }) => void) | undefined
    apiMock.importDataPoolRows.mockReset()
    apiMock.importDataPoolRows.mockImplementation(() => new Promise(resolve => {
      resolvePreview = resolve
    }))

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    const fileInput = section?.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) return
    const file = new File(['customer_id\nC-1\n'], 'primary.csv', { type: 'text/csv' })
    Object.defineProperty(fileInput, 'files', { value: [file], configurable: true })
    await act(async () => {
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    const poolBButton = Array.from(section?.querySelectorAll('button.settings-release-main') || [])
      .find(button => button.textContent?.includes('Secondary Customers'))
    expect(poolBButton).toBeTruthy()
    if (!poolBButton) return
    await act(async () => {
      poolBButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    await act(async () => {
      resolvePreview?.({
        dry_run: true,
        mode: 'append',
        columns: ['customer_id'],
        row_count: 1,
        sample_rows: [{ customer_id: 'C-1' }],
        warnings: [],
      })
    })
    await flushPromises()

    expect(apiMock.importDataPoolRows).toHaveBeenCalledTimes(1)
    expect(apiMock.importDataPoolRows).toHaveBeenCalledWith('pool-a', file, { dryRun: true })
    expect(section?.textContent).not.toContain('Import preview')
    expect(section?.textContent).not.toContain('Append 1 row(s)')
  })


  it('does not surface a late export failure against a newly selected data pool', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [
        { id: 'pool-a', name: 'Primary Customers', project_id: 'project-1', created_at: '', updated_at: '' },
        { id: 'pool-b', name: 'Secondary Customers', project_id: 'project-1', created_at: '', updated_at: '' },
      ],
      count: 2,
    })
    apiMock.getDataPool.mockReset()
    apiMock.getDataPool.mockImplementation((poolId: string) => Promise.resolve({
      data_pool: { id: poolId, name: poolId === 'pool-a' ? 'Primary Customers' : 'Secondary Customers' },
      rows: poolId === 'pool-a'
        ? [{
            id: 'row-a',
            pool_id: 'pool-a',
            data: { customer_id: 'C-1' },
            version: 1,
            created_at: '2026-05-18T12:00:00Z',
            updated_at: '2026-05-18T12:00:00Z',
          }]
        : [],
      total: poolId === 'pool-a' ? 1 : 0,
      has_more: false,
      next_cursor: '',
    }))
    let rejectExport: ((reason?: unknown) => void) | undefined
    apiMock.exportDataPoolRows.mockReset()
    apiMock.exportDataPoolRows.mockImplementation(() => new Promise((_resolve, reject) => {
      rejectExport = reject
    }))

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')
    const exportButton = Array.from(section?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Export CSV')
    expect(exportButton).toBeTruthy()
    if (!exportButton) return
    await act(async () => {
      exportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const poolBButton = Array.from(section?.querySelectorAll('button.settings-release-main') || [])
      .find(button => button.textContent?.includes('Secondary Customers'))
    expect(poolBButton).toBeTruthy()
    if (!poolBButton) return
    await act(async () => {
      poolBButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    await act(async () => {
      rejectExport?.(new Error('export backend unavailable'))
    })
    await flushPromises()

    expect(apiMock.exportDataPoolRows).toHaveBeenCalledWith('pool-a')
    expect(container.textContent).not.toContain('Unable to export data pool')
    expect(container.textContent).not.toContain('export backend unavailable')
  })


  it('keeps staged edits and shows the conflict inside the Save changes dialog when a commit hits 409', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
      count: 1,
    })
    apiMock.getDataPool
      .mockReset()
      .mockResolvedValue({
        data_pool: { id: 'pool-1', name: 'Customers' },
        rows: [{ id: 'row-1', pool_id: 'pool-1', data: { customer_id: 'C-1' }, version: 3, created_at: '2026-05-18T12:00:00Z', updated_at: '2026-05-18T12:00:00Z' }],
        total: 1,
        revision: '3',
      })
    apiMock.commitDataPoolChanges
      .mockReset()
      .mockResolvedValueOnce({
        data_pool: { id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' },
        row_count: 1,
        active_row_count: 1,
        revision: '3',
        replayed: false,
        dry_run: true,
        script_impact: { linked_script_count: 0, breaking: false, has_no_active_rows: false, affected_scripts: [] },
      })
      .mockRejectedValueOnce(new ApiError('data pool changed since it was read; refresh and review before saving', 409))

    await act(async () => { renderManager(root) })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')!
    const cell = dataPoolCell(section, 'customer_id, row 1')!
    await setFieldValue(cell, 'C-2')
    await act(async () => { cell.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    await flushPromises()

    const saveBtn = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Save changes…')!
    await act(async () => saveBtn.click())
    await flushPromises()
    const confirmReplace = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Replace existing data pool')!
    await act(async () => confirmReplace.click())
    await flushPromises()

    const dialog = document.body.querySelector('[role="dialog"]')!
    expect(dialog.textContent).toContain('data pool changed since it was read')
    expect(dataPoolCell(section, 'customer_id, row 1')?.value).toBe('C-2')
  })


  it('keeps rows from later pages across paged loads and staged edits', async () => {
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
      count: 1,
    })
    const row = (index: number, version = 1) => ({ id: `row-${index}`, pool_id: 'pool-1', data: { customer_id: `C-${index}` }, version, created_at: '', updated_at: '' })
    const firstPage = { data_pool: { id: 'pool-1', name: 'Customers' }, rows: Array.from({ length: 100 }, (_, index) => row(index + 1)), total: 101, has_more: true, next_cursor: 'after-100', revision: '1' }
    apiMock.getDataPool.mockReset()
      .mockResolvedValueOnce(firstPage)
      .mockResolvedValueOnce({ data_pool: { id: 'pool-1', name: 'Customers' }, rows: [row(101)], total: 101, has_more: false, next_cursor: '', revision: '1' })
    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()
    const section = container.querySelector('#settings-section-data-pools')!
    const scrollEl = section.querySelector('.data-grid-scroll') as HTMLDivElement
    Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })
    scrollEl.scrollTop = 900
    await act(async () => scrollEl.dispatchEvent(new Event('scroll', { bubbles: true })))
    await flushPromises()
    const cell = dataPoolCell(section, 'customer_id, row 101')!
    await setFieldValue(cell, 'C-mine')
    await act(async () => { cell.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    await flushPromises()

    expect(apiMock.getDataPool).toHaveBeenNthCalledWith(2, 'pool-1', { limit: 100, cursor: 'after-100' })
    expect(dataPoolCell(section, 'customer_id, row 101')?.value).toBe('C-mine')
    expect(section.textContent).toContain('101 rows')
  })

  it('asks before a typed data pool is lost', async () => {
    const leave = vi.fn()
    function Probe() {
      const runner = useNavigationGuardRunner()
      return (
        <button type="button" onClick={() => { void runner.runGuarded(leave) }}>
          Leave page
        </button>
      )
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <div id="settings-section-data-pools">
            <TestDataSection project={projectContextMock.activeProject!} canManage={true} />
          </div>
          <Probe />
        </NavigationGuardProvider>,
      )
    })
    await Promise.resolve()

    const section = container.querySelector('#settings-section-data-pools') as HTMLElement
    const newBtn = Array.from(section.querySelectorAll('button'))
      .find(btn => btn.textContent?.trim() === 'New') as HTMLButtonElement
    await act(async () => {
      newBtn.click()
    })

    const nameInput = section.querySelector('input[aria-label="Data pool name"]') as HTMLInputElement
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(nameInput, 'Fresh accounts')
      nameInput.dispatchEvent(new Event('input', { bubbles: true }))
      nameInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const leaveBtn = Array.from(container.querySelectorAll('button'))
      .find(btn => btn.textContent?.trim() === 'Leave page') as HTMLButtonElement
    await act(async () => {
      leaveBtn.click()
    })

    expect(leave).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('New data pool has unsaved changes')

    const keepEditingBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('button'))
      .find(btn => btn.textContent?.trim() === 'Keep editing')!
    await act(async () => {
      keepEditingBtn.click()
    })
    expect(leave).not.toHaveBeenCalled()

    await act(async () => {
      leaveBtn.click()
    })
    expect(document.body.textContent).toContain('New data pool has unsaved changes')

    const discardBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('button'))
      .find(btn => btn.textContent?.trim() === 'Discard changes')!
    await act(async () => {
      discardBtn.click()
    })
    expect(leave).toHaveBeenCalledOnce()
    expect(nameInput.value).toBe('')
  })

  it('says there are no data pools yet and who can create one', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [] })

    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()

    const creatorSection = container.querySelector('#settings-section-data-pools')
    expect(creatorSection?.textContent).toContain('0 shown')
    expect(creatorSection?.textContent).toContain('No data pools or live tables yet.')
    expect(creatorSection?.textContent).toContain('Use New to create one.')

    await act(async () => {
      renderManager(root, { canManage: false })
    })
    await flushPromises()
    await flushPromises()

    const viewerSection = container.querySelector('#settings-section-data-pools')
    expect(viewerSection?.textContent).toContain('No data pools or live tables yet.')
    expect(viewerSection?.textContent).toContain('Editors and project admins can create them in this project.')

    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Accounts', columns: ['email'], row_count: 0, created_at: '', updated_at: '' }],
    })
    apiMock.getDataPool.mockResolvedValue({
      data_pool: { id: 'pool-1', name: 'Accounts', columns: ['email'], rows: [], row_count: 0, total_rows: 0, created_at: '', updated_at: '' },
    })
    await act(async () => {
      root.unmount()
    })
    root = createRoot(container)
    await act(async () => {
      renderManager(root)
    })
    await flushPromises()
    await flushPromises()
    expect(container.querySelector('#settings-section-data-pools')?.textContent).toContain('1 shown')
    expect(container.querySelector('#settings-section-data-pools')?.textContent).toContain('0 rows')
  })

  it('allows Save and leave to commit a pending CSV import draft and blocks when the import fails', async () => {
    const pool = { id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['customer_id'], created_at: '', updated_at: '' }
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool, rows: [], total: 0 })
    apiMock.importDataPoolRows
      .mockResolvedValueOnce({ dry_run: true, mode: 'append', columns: ['customer_id'], row_count: 1, sample_rows: [{ customer_id: 'C-1' }], warnings: [] })
      .mockRejectedValueOnce(new Error('network timeout'))
      .mockResolvedValueOnce({ mode: 'append', columns: ['customer_id'], imported: 1, total: 1, warnings: [] })

    const leave = vi.fn()
    function Probe() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => { void runner.runGuarded(leave) }}>Leave page</button>
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <div id="settings-section-data-pools">
            <TestDataSection project={projectContextMock.activeProject!} canManage={true} />
          </div>
          <Probe />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await flushPromises()

    const fileInput = container.querySelector('#settings-section-data-pools input[type="file"]') as HTMLInputElement
    const file = new File(['customer_id\nC-1\n'], 'customers.csv', { type: 'text/csv' })
    Object.defineProperty(fileInput, 'files', { value: [file], configurable: true })
    await act(async () => { fileInput.dispatchEvent(new Event('change', { bubbles: true })) })
    await flushPromises()
    expect(container.textContent).toContain('Import preview')

    const leaveBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Leave page')!
    await act(async () => { leaveBtn.click() })
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Save changes')!.click()
    })
    await flushPromises()
    expect(leave).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Network timeout')

    await act(async () => { leaveBtn.click() })
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Save changes')!.click()
    })
    await flushPromises()
    expect(leave).toHaveBeenCalledTimes(1)
  })

  it('keeps the last deleted column removed after replacing a zero-row pool', async () => {
    const initialPool = { id: 'pool-1', name: 'Empty Schema', project_id: 'project-1', columns: ['customer_id'], row_count: 0, created_at: '', updated_at: '' }
    const updatedPool = { id: 'pool-1', name: 'Empty Schema', project_id: 'project-1', row_count: 0, created_at: '', updated_at: '' }
    apiMock.listDataPools.mockResolvedValue({ data_pools: [initialPool], count: 1 })
    apiMock.getDataPool
      .mockReset()
      .mockResolvedValueOnce({ data_pool: initialPool, rows: [], total: 0, has_more: false, next_cursor: '', revision: '1' })
      .mockResolvedValueOnce({ data_pool: updatedPool, rows: [], total: 0, has_more: false, next_cursor: '', revision: '2' })
    apiMock.commitDataPoolChanges
      .mockReset()
      .mockResolvedValueOnce({
        data_pool: updatedPool,
        row_count: 0,
        active_row_count: 0,
        revision: '2',
        replayed: false,
        dry_run: true,
        script_impact: { linked_script_count: 0, breaking: false, has_no_active_rows: false, affected_scripts: [] },
      })
      .mockResolvedValueOnce({
        data_pool: updatedPool,
        row_count: 0,
        active_row_count: 0,
        revision: '2',
        replayed: false,
        dry_run: false,
        script_impact: { linked_script_count: 0, breaking: false, has_no_active_rows: false, affected_scripts: [] },
      })

    await act(async () => { renderManager(root) })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')!
    const removeBtn = Array.from(section.querySelectorAll<HTMLButtonElement>('.data-grid-empty-columns button'))
      .find(b => b.textContent === 'Remove customer_id')!
    await act(async () => removeBtn.click())
    await flushPromises()

    const saveBtn = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Save changes…')!
    await act(async () => saveBtn.click())
    await flushPromises()
    const confirmReplace = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Replace existing data pool')!
    await act(async () => confirmReplace.click())
    await flushPromises()
    await flushPromises()

    expect(section.textContent).toContain('This data pool has no columns yet.')
    expect(section.querySelector('.data-grid-empty-columns')).toBeNull()
  })

  it('reveals the breaking-impact acknowledgment checkbox when a replace commit hits 409 data_pool_script_impact', async () => {
    const pool = { id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['customer_id', 'tier'], created_at: '', updated_at: '' }
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool], count: 1 })
    apiMock.getDataPool
      .mockReset()
      .mockResolvedValue({
        data_pool: pool,
        rows: [{ id: 'row-1', pool_id: 'pool-1', data: { customer_id: 'C-1', tier: 'gold' }, version: 1, created_at: '', updated_at: '' }],
        total: 1,
        has_more: false,
        next_cursor: '',
        revision: '1',
      })
    apiMock.commitDataPoolChanges
      .mockReset()
      .mockResolvedValueOnce({
        data_pool: pool,
        row_count: 1,
        active_row_count: 1,
        revision: '1',
        replayed: false,
        dry_run: true,
        script_impact: { linked_script_count: 0, breaking: false, has_no_active_rows: false, affected_scripts: [] },
      })
      .mockRejectedValueOnce(new ApiError(
        'Saving these changes breaks linked scripts.',
        409,
        {
          code: 'data_pool_script_impact',
          error: 'Saving these changes breaks linked scripts.',
          script_impact: {
            linked_script_count: 1,
            breaking: true,
            has_no_active_rows: false,
            affected_scripts: [{
              script_id: 's1',
              script_name: 'Checkout',
              dataset: 'accts',
              read_columns: ['tier'],
              empty_columns: ['tier'],
              problems: ['reads tier (all rows empty)'],
              breaking: true,
            }],
          },
        },
      ))
      .mockResolvedValueOnce({
        data_pool: pool,
        row_count: 1,
        active_row_count: 1,
        revision: '2',
        replayed: false,
        dry_run: false,
        script_impact: { linked_script_count: 1, breaking: true, has_no_active_rows: false, affected_scripts: [] },
      })

    await act(async () => { renderManager(root) })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')!
    const tierCell = dataPoolCell(section, 'tier, row 1')!
    await setFieldValue(tierCell, '')
    await act(async () => { tierCell.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    await flushPromises()

    const saveBtn = Array.from(section.querySelectorAll('button')).find(button => button.textContent === 'Save changes…')!
    await act(async () => saveBtn.click())
    await flushPromises()
    const confirmReplace = () => Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Replace existing data pool')!
    await act(async () => confirmReplace().click())
    await flushPromises()

    const dialog = document.body.querySelector('[role="dialog"]')!
    expect(dialog.textContent).toContain('Checkout')
    const ackCheckbox = Array.from(dialog.querySelectorAll<HTMLLabelElement>('label'))
      .find(l => l.textContent?.includes('Replace anyway and update linked scripts afterward'))
      ?.querySelector<HTMLInputElement>('input[type="checkbox"]')
    expect(ackCheckbox).toBeTruthy()
    await act(async () => ackCheckbox!.click())
    await act(async () => confirmReplace().click())
    await flushPromises()

    expect(apiMock.commitDataPoolChanges).toHaveBeenLastCalledWith('pool-1', expect.objectContaining({
      mode: 'replace',
      allow_breaking_script_impact: true,
    }))
  })

  it('retains page-discovered extra columns across multi-page server queries and preserves breaking ack on transient 503', async () => {
    const pool = { id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['id'], created_at: '', updated_at: '' }
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool], count: 1 })
    const row = (i: number, extra?: Record<string, string>) => ({
      id: `row-${i}`,
      pool_id: 'pool-1',
      data: { id: `C-${i}`, ...extra },
      version: 1,
      created_at: '2026-05-18T12:00:00Z',
      updated_at: '2026-05-18T12:00:00Z',
    })
    apiMock.getDataPool
      .mockReset()
      .mockResolvedValueOnce({
        data_pool: pool,
        rows: Array.from({ length: 100 }, (_, i) => row(i + 1)),
        total: 101,
        has_more: true,
        next_cursor: 'after-100',
        revision: '1',
      })
      .mockResolvedValueOnce({
        data_pool: pool,
        rows: [row(101, { legacy: 'L-101' })],
        total: 101,
        has_more: false,
        next_cursor: '',
        revision: '1',
      })
      .mockResolvedValueOnce({
        data_pool: pool,
        rows: [row(1)],
        total: 1,
        unfiltered_total: 101,
        has_more: false,
        next_cursor: '',
        revision: '1',
      })

    await act(async () => { renderManager(root) })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')!
    const scrollEl = section.querySelector('.data-grid-scroll') as HTMLDivElement
    Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })
    scrollEl.scrollTop = 900
    await act(async () => { scrollEl.dispatchEvent(new Event('scroll')) })
    await flushPromises()
    await flushPromises()
    expect(dataPoolCell(section, 'legacy, row 101')?.value).toBe('L-101')

    const searchInput = section.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!
    await setFieldValue(searchInput, 'C-1')
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 210)) })
    await flushPromises()

    // Even when server search returns a row without `legacy`, the extra page-discovered column stays visible.
    expect(section.querySelector('th span[title="legacy"], th .data-grid-head-label[title="legacy"]')).toBeTruthy()

    // Edit a cell on the search page, simulate 409 breaking impact then transient 503 on acknowledge.
    apiMock.commitDataPoolChanges
      .mockReset()
      .mockResolvedValueOnce({
        data_pool: pool,
        row_count: 101,
        active_row_count: 101,
        revision: '1',
        replayed: false,
        dry_run: true,
        script_impact: { linked_script_count: 0, breaking: false, has_no_active_rows: false, affected_scripts: [] },
      })
      .mockRejectedValueOnce(new ApiError('breaks script', 409, {
        code: 'data_pool_script_impact',
        error: 'breaks script',
        script_impact: {
          linked_script_count: 1,
          breaking: true,
          has_no_active_rows: false,
          affected_scripts: [{ script_id: 's1', script_name: 'Flow', dataset: 'ds', breaking: true, problems: ['missing'] }],
        },
      }))
      .mockRejectedValueOnce(new ApiError('temporary unavailable', 503))

    const cell = dataPoolCell(section, 'id, row 1')!
    await setFieldValue(cell, 'C-edited')
    await act(async () => { cell.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    await flushPromises()

    const saveBtn = Array.from(section.querySelectorAll('button')).find(b => b.textContent === 'Save changes…')!
    await act(async () => saveBtn.click())
    await flushPromises()
    const confirmReplace = () => Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Replace existing data pool')!
    await act(async () => confirmReplace().click())
    await flushPromises()

    const dialog = document.body.querySelector('[role="dialog"]')!
    const ack = Array.from(dialog.querySelectorAll<HTMLLabelElement>('label'))
      .find(l => l.textContent?.includes('Replace anyway and update linked scripts afterward'))!
      .querySelector<HTMLInputElement>('input[type="checkbox"]')!
    await act(async () => ack.click())
    await act(async () => confirmReplace().click())
    await flushPromises()

    // Transient 503 keeps the conflict impact & breaking acknowledgment visible.
    expect(dialog.textContent).toContain('temporary unavailable')
    expect(dialog.textContent).toContain('Replace anyway and update linked scripts afterward')
  })

  it('evicts legacy columns on replace import when rows are paginated and clears searchColumn on removed unused columns', async () => {
    const legacyPool = { id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['legacy_col', 'keep_col'], created_at: '', updated_at: '' }
    const replacedPool = { id: 'pool-1', name: 'Customers', project_id: 'project-1', columns: ['keep_col', 'new_col'], created_at: '', updated_at: '' }
    const row1 = { id: 'row-1', pool_id: 'pool-1', data: { keep_col: 'val-1', new_col: 'n-1' }, version: 1, created_at: '', updated_at: '' }
    const oldRows = Array.from({ length: 100 }, (_, i) => ({
      id: `old-${i}`,
      pool_id: 'pool-1',
      data: { legacy_col: `old-${i}`, keep_col: 'val-1' },
      version: 1,
      created_at: '',
      updated_at: '',
    }))
    let resolvePostImportReload!: (value: unknown) => void
    const postImportReloadPromise = new Promise(resolve => {
      resolvePostImportReload = resolve
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [legacyPool], count: 1 })
    apiMock.getDataPool
      .mockReset()
      .mockResolvedValueOnce({
        data_pool: legacyPool,
        rows: oldRows,
        total: 150,
        has_more: true,
        next_cursor: 'after-100',
        revision: '1',
      })
      .mockResolvedValueOnce({
        data_pool: legacyPool,
        rows: oldRows,
        total: 150,
        unfiltered_total: 150,
        has_more: true,
        next_cursor: '',
        revision: '1',
      })
      .mockReturnValueOnce(postImportReloadPromise)
    apiMock.importDataPoolRows
      .mockReset()
      .mockResolvedValueOnce({
        dry_run: true,
        mode: 'replace',
        columns: ['keep_col', 'new_col'],
        row_count: 150,
        sample_rows: [{ keep_col: 'val-1', new_col: 'n-1' }],
        warnings: [],
      })
      .mockResolvedValueOnce({
        dry_run: false,
        mode: 'replace',
        columns: ['keep_col', 'new_col'],
        imported: 150,
        total: 150,
      })

    await act(async () => { renderManager(root) })
    await flushPromises()
    await flushPromises()

    const section = container.querySelector('#settings-section-data-pools')!
    // Sort by legacy_col on the multi-page pool before replacing its columns via import.
    const sortLegacy = section.querySelector<HTMLButtonElement>('button[aria-label="Sort legacy_col ascending"]')!
    await act(async () => sortLegacy.click())
    await flushPromises()
    await flushPromises()

    // Staging an edit before opening CSV import shows the unsaved-changes discard warning.
    const legacyCell = dataPoolCell(section, 'legacy_col, row 1')!
    await setFieldValue(legacyCell, 'dirty-val')
    await act(async () => { legacyCell.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    await flushPromises()

    const fileInput = section.querySelector('input[type="file"]') as HTMLInputElement
    const file = new File(['keep_col,new_col\nval-1,n-1\n'], 'replaced.csv', { type: 'text/csv' })
    Object.defineProperty(fileInput, 'files', { value: [file], configurable: true })
    await act(async () => { fileInput.dispatchEvent(new Event('change', { bubbles: true })) })
    await flushPromises()
    expect(section.textContent).toContain('Confirming this import will discard your 1 unsaved table change.')

    const replaceImportBtn = Array.from(section.querySelectorAll('button')).find(b => b.textContent?.startsWith('Replace with'))!
    await act(async () => replaceImportBtn.click())
    // Allow React passive useEffect to run BEFORE the deferred post-import reload settles.
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 10)) })
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(3)

    await act(async () => {
      resolvePostImportReload({
        data_pool: replacedPool,
        rows: Array.from({ length: 100 }, (_, i) => ({ ...row1, id: `r-${i}` })),
        total: 150,
        has_more: true,
        next_cursor: 'after-100',
        revision: '2',
      })
    })
    await flushPromises()
    await flushPromises()

    // Post-import row refresh must fire once without stale sort: 'legacy_col' and must show the clean success notice.
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(3)
    const lastGetOptions = apiMock.getDataPool.mock.calls[apiMock.getDataPool.mock.calls.length - 1]?.[1]
    expect(lastGetOptions?.sort).toBeUndefined()
    expect(section.textContent).toContain('Imported 150 row(s) in replace mode; the data pool now holds 150 row(s).')
    expect(section.textContent).not.toContain('could not be reloaded')
    // legacy_col must not remain as a ghost header after paginated replace import.
    expect(section.querySelector('th [title="legacy_col"]')).toBeNull()
    expect(section.querySelector('th [title="new_col"]')).toBeTruthy()
    expect(section.querySelector('th [title="keep_col"]')).toBeTruthy()

    // On a single-page pool, removing an unused column OR undoing a newly added column clears searchColumn & sort.
    const smallPool = { id: 'pool-2', name: 'Small', project_id: 'project-1', columns: ['colA', 'unusedB'], created_at: '', updated_at: '' }
    apiMock.listDataPools.mockResolvedValue({ data_pools: [smallPool], count: 1 })
    apiMock.getDataPool.mockReset().mockResolvedValue({
      data_pool: smallPool,
      rows: [{ id: 's-1', pool_id: 'pool-2', data: { colA: 'alpha' }, version: 1, created_at: '', updated_at: '' }],
      total: 1,
      has_more: false,
      next_cursor: '',
      revision: '1',
    })
    await act(async () => { renderManager(root, { preferredPoolId: 'pool-2' }) })
    await flushPromises()
    await flushPromises()

    const smallSection = container.querySelector('#settings-section-data-pools')!
    const colSelect = smallSection.querySelector<HTMLSelectElement>('select[aria-label="Filter column"]')!
    await setFieldValue(colSelect, 'unusedB')
    const searchInput = smallSection.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!
    await setFieldValue(searchInput, 'alpha')
    const rmUnused = Array.from(smallSection.querySelectorAll<HTMLButtonElement>('.data-grid-empty-columns button')).find(b => b.textContent === 'Remove unusedB')!
    await act(async () => rmUnused.click())
    await flushPromises()

    expect(colSelect.value).toBe('')
    const saveFilteredBtn = Array.from(smallSection.querySelectorAll('button')).find(b => b.textContent === 'Save filtered as data pool…')!
    await act(async () => saveFilteredBtn.click())
    const dlg = document.body.querySelector('[role="dialog"]')!
    expect(dlg.textContent).not.toContain('unusedB contains')
    const cancelFiltered = Array.from(dlg.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Cancel')!
    await act(async () => cancelFiltered.click())

    // Undo after adding, selecting, & sorting by a temporary column clears searchColumn & sort.
    const addColBtn = Array.from(smallSection.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Add column')!
    await act(async () => addColBtn.click())
    const colNameInput = Array.from(smallSection.querySelectorAll('label')).find(l => l.textContent?.startsWith('Column name'))!.querySelector('input')!
    await setFieldValue(colNameInput, 'tempC')
    const submitAddCol = Array.from(smallSection.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Add')!
    await act(async () => submitAddCol.click())
    await flushPromises()
    await setFieldValue(colSelect, 'tempC')
    const sortTempC = smallSection.querySelector<HTMLButtonElement>('button[aria-label="Sort tempC ascending"]')!
    await act(async () => sortTempC.click())
    expect(colSelect.value).toBe('tempC')
    const undoBtn = Array.from(smallSection.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Undo')!
    await act(async () => undoBtn.click())
    await flushPromises()
    expect(colSelect.value).toBe('')
    await act(async () => saveFilteredBtn.click())
    const dlgAfterUndo = document.body.querySelector('[role="dialog"]')!
    expect(dlgAfterUndo.textContent).not.toContain('sorted by tempC')
    expect(dlgAfterUndo.textContent).not.toContain('tempC contains')
  })
})

async function setFieldValue(element: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement, value: string) {
  await act(async () => {
    const prototype = Object.getPrototypeOf(element)
    const descriptor = Object.getOwnPropertyDescriptor(prototype, 'value')
    descriptor?.set?.call(element, value)
    element.dispatchEvent(new Event('input', { bubbles: true }))
    element.dispatchEvent(new Event('change', { bubbles: true }))
  })
}

// Grid cells are inputs, so their values are not part of textContent.
function dataPoolGridText(section: Element | null | undefined): string {
  const values = Array.from(section?.querySelectorAll<HTMLInputElement>('input.data-grid-input') || []).map(input => input.value)
  return [section?.textContent || '', ...values].join(' ')
}

function dataPoolCell(section: Element | null | undefined, label: string): HTMLInputElement | null {
  return section?.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`) || null
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
  })
}
