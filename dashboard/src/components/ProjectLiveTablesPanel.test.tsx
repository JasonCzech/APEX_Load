// @vitest-environment jsdom
// Project live tables as Shared assets › Test data (TestDataSection) shows
// them: selected from the list, with their own detail beneath it.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import TestDataSection from './TestDataSection'
import { ApiError } from '../hooks/apiClient'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import type { ProjectLiveTableView } from '../types/projectLiveTables'
import type { Project } from '../types'
import { onProjectLiveTablesChanged } from './projectLiveTablesEvents'

const { api } = vi.hoisted(() => ({ api: { listProjectLiveTables: vi.fn(), getProjectLiveTable: vi.fn(), listDataPools: vi.fn(), getDataPool: vi.fn(), createProjectLiveTable: vi.fn(), getProjectLiveTableRows: vi.fn(), mutateProjectLiveTable: vi.fn(), changeProjectLiveTableLifecycle: vi.fn(), exportProjectLiveTable: vi.fn(), saveProjectLiveTableAsPool: vi.fn() } }))
vi.mock('../hooks/useApi', () => ({ useApi: () => api }))
// What uses each asset is read by its own hook; tests set it directly.
const sharedAssetUsage = vi.hoisted(() => ({ value: null as import('../types/sharedAssets').SharedAssetUsage | null, refresh: vi.fn() }))
vi.mock('./useSharedAssetUsage', () => ({ useSharedAssetUsage: () => ({ usage: sharedAssetUsage.value, error: '', refresh: sharedAssetUsage.refresh }) }))
const table: ProjectLiveTableView = { id: 'table', project_id: 'project', name: 'Shared work', profile: 'native_queue', columns: ['id', 'note'], state: 'active', config_revision: '2', instance_id: 'instance', stats: { revision: '9007199254740993', counts: { available: 1, leased: 0 }, capacity: { max_rows: 10, max_bytes: 1024 } }, attachments: [], permissions: { can_view: true, can_mutate: true, can_admin: true } }
const preview = { columns: table.columns, revision: table.stats!.revision, total: 1, rows: [{ id: 'row', version: '9007199254740995', values: { id: 'private-value', note: '' }, state: 'available' }] }
let container: HTMLDivElement; let root: Root
beforeEach(() => { vi.clearAllMocks(); api.listProjectLiveTables.mockResolvedValue({ tables: [table] }); api.getProjectLiveTable.mockResolvedValue(table); api.listDataPools.mockResolvedValue({ data_pools: [] }); api.getDataPool.mockResolvedValue({ rows: [], total: 0 }); api.getProjectLiveTableRows.mockResolvedValue(preview); container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container) })
afterEach(async () => { await act(async () => root.unmount()); container.remove() })
const button = (label: string) => [...container.querySelectorAll('button')].find(element => element.textContent === label)!
async function click(label: string) { await act(async () => button(label).click()) }
const project = { id: 'project', name: 'Project', created_at: '', updated_at: '' } as Project
// Keyed as the page keys it, so a new link remounts the section.
function Section({ canManage = true, resourceId }: { canManage?: boolean; resourceId?: string }) {
  return <TestDataSection key={resourceId || ''} project={project} canManage={canManage} resourceId={resourceId} />
}
const row = (name: string) => [...container.querySelectorAll<HTMLButtonElement>('.test-data-row-main')].find(element => element.querySelector('.test-data-row-name')?.textContent === name)
async function selectRow(name: string) { await act(async () => row(name)!.click()) }
async function open() {
  await act(async () => root.render(<Section />))
  await selectRow('Shared work')
}
async function newLiveTable() {
  await click('New')
  await click('Live table')
}
function changeInput(element: HTMLInputElement, value: string) { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(element, value); element.dispatchEvent(new Event('input', { bubbles: true })) }

it('requires deliberate preview and preserves exact revisions in conditional edits', async () => {
  api.mutateProjectLiveTable.mockResolvedValue({ result: { status: 'condition_failed', revision: table.stats!.revision }, replayed: false })
  await open()
  expect(api.getProjectLiveTableRows).not.toHaveBeenCalled()
  expect(container.textContent).not.toContain('private-value')
  await click('Preview up to 100 rows')
  expect(api.getProjectLiveTableRows).toHaveBeenCalledWith('project', 'table', 'instance', '9007199254740993', 0)
  await click('Edit row')
  const field = container.querySelector<HTMLInputElement>('input[aria-label="Value for id"]')!
  await act(async () => changeInput(field, 'my-draft'))
  await click('Apply row change')
  expect(api.mutateProjectLiveTable).toHaveBeenCalledWith('project', 'table', expect.objectContaining({ expected_revision: '9007199254740993', record_id: 'row', expected_version: '9007199254740995', values: { id: 'my-draft', note: '' } }))
  expect(container.querySelector<HTMLInputElement>('input[aria-label="Value for id"]')!.value).toBe('my-draft')
  expect(container.textContent).toContain('Your draft is preserved')
})

it('retries an uncertain command with its original key, timestamp and body', async () => {
  api.mutateProjectLiveTable.mockRejectedValueOnce(new TypeError('Network disconnected')).mockResolvedValueOnce({ result: { status: 'ok', revision: '9007199254740994' }, replayed: true })
  await open()
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Include id"]')!.click())
  await click('Append row')
  const first = api.mutateProjectLiveTable.mock.calls[0][2]
  expect(first.idempotency_key).toMatch(/^[\da-f-]{36}$/)
  expect(button('Append row').matches(':disabled')).toBe(true)
  await click('Retry same command')
  expect(api.mutateProjectLiveTable.mock.calls[1][2]).toEqual(first)
  expect(container.textContent).toContain('Original outcome recovered')
})

it('retains an initial forbidden response that may follow a committed command', async () => {
  api.mutateProjectLiveTable.mockRejectedValueOnce(new ApiError('Access changed', 403)).mockResolvedValueOnce({ result: { status: 'ok', revision: table.stats!.revision }, replayed: true })
  await open()
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Include id"]')!.click())
  await click('Append row')
  const command = api.mutateProjectLiveTable.mock.calls[0][2]
  expect(button('Append row').matches(':disabled')).toBe(true)
  await click('Retry same command')
  expect(api.mutateProjectLiveTable.mock.calls[1][2]).toEqual(command)
})

it.each([429, 403, 409])('retains an uncertain identity after a retry receives HTTP %i', async status => {
  api.mutateProjectLiveTable.mockRejectedValueOnce(new TypeError('Disconnected')).mockRejectedValueOnce(new ApiError('Retry unavailable', status)).mockResolvedValueOnce({ result: { status: 'ok', revision: table.stats!.revision }, replayed: true })
  await open()
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Include id"]')!.click())
  await click('Append row'); await click('Retry same command')
  expect(button('Append row').matches(':disabled')).toBe(true)
  await click('Retry same command')
  expect(api.mutateProjectLiveTable.mock.calls.map(call => call[2])).toEqual(Array(3).fill(api.mutateProjectLiveTable.mock.calls[0][2]))
})

it('retains reconciliation through a metadata authorization outage and requires current write permission', async () => {
  vi.useFakeTimers()
  try {
    api.mutateProjectLiveTable.mockRejectedValueOnce(new TypeError('Disconnected')).mockResolvedValueOnce({ result: { status: 'ok', revision: table.stats!.revision }, replayed: true })
    await open()
    await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Include id"]')!.click())
    await click('Append row')
    const command = api.mutateProjectLiveTable.mock.calls[0][2]
    api.getProjectLiveTable.mockRejectedValueOnce(new ApiError('Access unavailable', 403)).mockResolvedValueOnce({ ...table, permissions: { ...table.permissions, can_mutate: false } })
    await click('Refresh table')
    expect(button('Retry same command')).toBeUndefined()
    await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
    expect(button('Retry same command').disabled).toBe(true)
    await click('Refresh table')
    expect(button('Append row').matches(':disabled')).toBe(true)
    await click('Retry same command')
    expect(api.mutateProjectLiveTable.mock.calls[1][2]).toEqual(command)
  } finally { vi.useRealTimers() }
})

it('requires an explicit current preview and acknowledgment before clearing an expired unknown command', async () => {
  api.mutateProjectLiveTable.mockRejectedValueOnce(new TypeError('Disconnected')).mockRejectedValueOnce(new ApiError('Retry window expired', 410))
  await open()
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Include id"]')!.click())
  await click('Append row'); await click('Retry same command')
  expect(button('Retry same command').disabled).toBe(true)
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Confirm reconciliation review"]')!.click())
  expect(button('Clear pending command after review').disabled).toBe(true)
  await click('Preview up to 100 rows')
  expect(button('Clear pending command after review').disabled).toBe(true)
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Confirm reconciliation review"]')!.click())
  expect(button('Clear pending command after review').disabled).toBe(false)
  await click('Clear pending command after review')
  expect(api.mutateProjectLiveTable).toHaveBeenCalledTimes(2)
  expect(container.textContent).toContain('No new command was sent')
  expect(button('Retry same command')).toBeUndefined()
})

it.each(['preview', 'hide', 'revision', 'instance', 'outage'])('requires a fresh expiry acknowledgment after %s changes the reviewed preview', async change => {
  vi.useFakeTimers()
  try {
    api.mutateProjectLiveTable.mockRejectedValueOnce(new TypeError('Disconnected')).mockRejectedValueOnce(new ApiError('Retry window expired', 410))
    await open()
    await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Include id"]')!.click())
    await click('Append row'); await click('Retry same command'); await click('Preview up to 100 rows')
    await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Confirm reconciliation review"]')!.click())
    expect(button('Clear pending command after review').disabled).toBe(false)
    if (change === 'preview') await click('Preview up to 100 rows')
    else if (change === 'hide') { await click('Hide row values'); await click('Preview up to 100 rows') }
    else {
      if (change === 'outage') api.getProjectLiveTable.mockRejectedValueOnce(new Error('Metadata unavailable'))
      else api.getProjectLiveTable.mockResolvedValue({ ...table, ...(change === 'instance' ? { instance_id: 'new-instance' } : { stats: { ...table.stats, revision: '9007199254740994' } }) })
      await click('Refresh table')
      if (change === 'outage') await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
      if (change === 'revision') api.getProjectLiveTableRows.mockResolvedValue({ ...preview, revision: '9007199254740994' })
      await click('Preview up to 100 rows')
    }
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Confirm reconciliation review"]')!.checked).toBe(false)
    expect(button('Clear pending command after review').disabled).toBe(true)
    expect(api.mutateProjectLiveTable).toHaveBeenCalledTimes(2)
  } finally { vi.useRealTimers() }
})

it('requires acknowledgment after a slow replacement preview finishes', async () => {
  api.mutateProjectLiveTable.mockRejectedValueOnce(new TypeError('Disconnected')).mockRejectedValueOnce(new ApiError('Retry window expired', 410))
  await open()
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Include id"]')!.click())
  await click('Append row'); await click('Retry same command'); await click('Preview up to 100 rows')
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Confirm reconciliation review"]')!.click())
  expect(button('Clear pending command after review').disabled).toBe(false)
  let resolve!: (value: typeof preview) => void
  api.getProjectLiveTableRows.mockImplementationOnce(() => new Promise(done => { resolve = done }))
  await click('Preview up to 100 rows')
  const acknowledgment = container.querySelector<HTMLInputElement>('input[aria-label="Confirm reconciliation review"]')!
  expect(acknowledgment.disabled).toBe(true)
  await act(async () => acknowledgment.click())
  await act(async () => resolve(preview))
  expect(acknowledgment.checked).toBe(false)
  expect(button('Clear pending command after review').disabled).toBe(true)
  await act(async () => acknowledgment.click())
  expect(button('Clear pending command after review').disabled).toBe(false)
})

it('clears a recovered polling error while retaining the operator draft and conflict', async () => {
  vi.useFakeTimers()
  try {
    api.mutateProjectLiveTable.mockResolvedValue({ result: { status: 'condition_failed', revision: table.stats!.revision }, replayed: false })
    await open(); await click('Preview up to 100 rows'); await click('Edit row')
    await click('Apply row change')
    api.getProjectLiveTable.mockRejectedValueOnce(new Error('Temporary metadata outage'))
    await click('Refresh table')
    expect(container.textContent).toContain('Temporary metadata outage')
    await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
    expect(container.textContent).not.toContain('Temporary metadata outage')
    expect(container.textContent).toContain('Your draft is preserved')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Value for id"]')?.value).toBe('private-value')
  } finally { vi.useRealTimers() }
})

it('drops a slow raw preview when the authoritative permission changes', async () => {
  let resolve!: (value: typeof preview) => void
  api.getProjectLiveTableRows.mockImplementationOnce(() => new Promise(done => { resolve = done }))
  await open()
  await click('Preview up to 100 rows')
  api.getProjectLiveTable.mockResolvedValue({ ...table, permissions: { can_view: false, can_mutate: false, can_admin: false } })
  await click('Refresh table')
  await act(async () => resolve(preview))
  expect(container.textContent).not.toContain('private-value')
  expect(button('Preview up to 100 rows').disabled).toBe(true)
  expect(button('Append row')).toBeUndefined()
})

it('uses positions instead of native identities when editing shared columns', async () => {
  api.getProjectLiveTable.mockResolvedValue({ ...table, profile: 'vts_columns' })
  api.mutateProjectLiveTable.mockResolvedValue({ result: { status: 'ok', revision: '9007199254740994' } })
  await open(); await click('Preview up to 100 rows'); await click('Edit row'); await click('Apply row change')
  const command = api.mutateProjectLiveTable.mock.calls[0][2]
  expect(command.position).toBe(1)
  expect(command).not.toHaveProperty('record_id')
  expect(command).not.toHaveProperty('expected_version')
})

it.each([
  ['read access is revoked', { ...table, permissions: { can_view: false, can_mutate: false, can_admin: false } }],
  ['instance changes', { ...table, instance_id: 'replacement' }],
  ['revision advances', { ...table, stats: { ...table.stats, revision: '9007199254740994' } }],
] as const)('does not download a delayed export after %s', async (_reason, current) => {
  let resolve!: (value: typeof preview) => void
  api.exportProjectLiveTable.mockImplementationOnce(() => new Promise(done => { resolve = done }))
  const createURL = vi.fn()
  vi.stubGlobal('URL', class extends URL { static createObjectURL = createURL })
  try {
    await open(); await click('Export table')
    api.getProjectLiveTable.mockResolvedValue(current)
    await click('Refresh table')
    await act(async () => resolve(preview))
    expect(createURL).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Table access or revision changed while exporting')
  } finally { vi.unstubAllGlobals() }
})

it('does not silently rebase a positional edit when background metadata advances', async () => {
  api.getProjectLiveTable.mockResolvedValue({ ...table, profile: 'vts_columns' })
  api.mutateProjectLiveTable.mockResolvedValue({ result: { status: 'condition_failed', revision: '9007199254740994' } })
  await open(); await click('Preview up to 100 rows'); await click('Edit row')
  api.getProjectLiveTable.mockResolvedValue({ ...table, profile: 'vts_columns', stats: { ...table.stats, revision: '9007199254740994' } })
  await click('Refresh table'); await click('Apply row change')
  expect(api.mutateProjectLiveTable.mock.calls[0][2].expected_revision).toBe('9007199254740993')
  api.getProjectLiveTableRows.mockResolvedValue({ ...preview, revision: '9007199254740994' })
  await click('Preview up to 100 rows'); await click('Use reviewed row version and keep my draft'); await click('Apply row change')
  expect(api.mutateProjectLiveTable.mock.calls[1][2].expected_revision).toBe('9007199254740994')
})


it('follows the returned row count when capacity limits shrink a preview page and accumulates on scroll', async () => {
  api.getProjectLiveTableRows.mockImplementation((_project, _table, _instance, _revision, offset) => Promise.resolve({ ...preview, total: 5, rows: Array.from({ length: Math.min(2, 5 - offset) }, (_, index) => ({ ...preview.rows[0], id: `row-${offset + index}`, values: { id: `value-${offset + index}` } })) }))
  await open(); await click('Preview up to 100 rows')
  expect(container.textContent).toContain('Showing 1–2 of 5 rows')
  expect(button('Next rows')).toBeUndefined()
  expect(button('Previous rows')).toBeUndefined()

  const scrollEl = container.querySelector('.data-grid-scroll') as HTMLDivElement
  Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 1000 })
  Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })
  scrollEl.scrollTop = 900
  await act(async () => { scrollEl.dispatchEvent(new Event('scroll', { bubbles: true })) })
  expect(api.getProjectLiveTableRows.mock.lastCall?.[4]).toBe(2)
  expect(container.textContent).toContain('Showing 1–4 of 5 rows')

  await act(async () => { scrollEl.dispatchEvent(new Event('scroll', { bubbles: true })) })
  expect(api.getProjectLiveTableRows.mock.lastCall?.[4]).toBe(4)
  expect(container.textContent).toContain('Showing 1–5 of 5 rows')

  const callsAtEnd = api.getProjectLiveTableRows.mock.calls.length
  await act(async () => { scrollEl.dispatchEvent(new Event('scroll', { bubbles: true })) })
  expect(api.getProjectLiveTableRows).toHaveBeenCalledTimes(callsAtEnd)
})


it('keeps a late preview hidden after Hide row values is selected', async () => {
  let resolve!: (value: typeof preview) => void
  api.getProjectLiveTableRows.mockImplementationOnce(() => new Promise(done => { resolve = done }))
  await open(); await click('Preview up to 100 rows'); await click('Hide row values')
  await act(async () => resolve(preview))
  expect(container.textContent).not.toContain('private-value')
  expect(container.querySelector('table')).toBeNull()
})

it('requires resume before new edits to a quiesced table', async () => {
  api.getProjectLiveTable.mockResolvedValue({ ...table, state: 'quiesced' })
  await open(); await click('Preview up to 100 rows')
  expect(button('Edit row').disabled).toBe(true)
  expect(button('Append row').matches(':disabled')).toBe(true)
  expect(container.textContent).toContain('Resume it before applying new row changes')
})


it('opens the table a link names and follows another link on the same page', async () => {
  api.listProjectLiveTables.mockResolvedValue({ tables: [table, { ...table, id: 'another', name: 'Another' }] })
  await act(async () => root.render(<Section resourceId="table" />))
  expect(api.getProjectLiveTable.mock.lastCall?.slice(0, 2)).toEqual(['project', 'table'])
  await act(async () => root.render(<Section resourceId="another" />))
  expect(api.getProjectLiveTable.mock.lastCall?.slice(0, 2)).toEqual(['project', 'another'])
  expect(row('Another')?.getAttribute('aria-current')).toBe('true')
})

it('says which scenarios bind a table, links them, and lists them before a lifecycle change', async () => {
  sharedAssetUsage.value = { project_id: 'project', data_pools: {}, live_tables: { table: [{ id: 'scenario-1', name: 'Worker run', alias: 'work' }] }, object_repositories: {}, correlation_rulesets: {} }
  try {
    await open()
    expect(row('Shared work')?.textContent).toContain('Used by 1 scenario')
    const details = container.querySelector('[aria-label="Project live table details"]')!
    const link = details.querySelector<HTMLAnchorElement>('.shared-asset-used-by a')
    expect(link?.textContent).toBe('Worker run')
    expect(link?.getAttribute('href')).toBe('#/tests?view=builder&scenarioId=scenario-1&step=data&projectId=project')
    const lifecycle = [...details.querySelectorAll('details')].find(element => element.querySelector('summary')?.textContent === 'Table lifecycle')!
    expect(lifecycle.textContent).toContain('This affects the runs of 1 scenario')
    // Resuming changes nothing for them, so the list is not shown.
    const action = lifecycle.querySelector('select')!
    await act(async () => { action.value = 'resume'; action.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(lifecycle.textContent).not.toContain('This affects the runs of')
  } finally {
    sharedAssetUsage.value = null
  }
})

it('fills the columns from the seed data pool when none are typed', async () => {
  leaveProceed.mockReset()
  api.listProjectLiveTables.mockResolvedValue({ tables: [] })
  api.listDataPools.mockResolvedValue({ data_pools: [{ id: 'pool-1', name: 'Customers', columns: ['id', 'email'], created_at: '', updated_at: '' }] })
  api.createProjectLiveTable.mockResolvedValue({ id: 'created', project_id: 'project', name: 'Orders', profile: 'native_queue', columns: ['id', 'email'], state: 'active', config_revision: '1', instance_id: 'i', permissions: { can_view: true, can_mutate: true, can_admin: true } })
  await act(async () => root.render(<NavigationGuardProvider><LiveTableLeaveHarness /></NavigationGuardProvider>))
  await newLiveTable()
  const label = (prefix: string) => [...container.querySelectorAll('label')].find(element => element.textContent?.startsWith(prefix))!
  await act(async () => changeInput(label('Columns').querySelector('input')!, ' , '))
  const seed = label('Seed from').querySelector('select')!
  await act(async () => { seed.value = 'pool-1'; seed.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(label('Columns').querySelector('input')!.value).toBe('id, email')
  await act(async () => changeInput(label('Name').querySelector('input')!, 'Orders'))
  await click('Create table')
  expect(api.createProjectLiveTable).toHaveBeenCalledWith('project', expect.objectContaining({ columns: ['id', 'email'], seed_pool_id: 'pool-1' }))
  expect(label('Columns').querySelector('input')!.value).toBe('')
  await click('Leave')
  expect(leaveProceed).toHaveBeenCalledOnce()
})

function LiveTableLeaveHarness() {
  const { runGuarded } = useNavigationGuardRunner()
  return <>
    <button type="button" onClick={() => runGuarded(leaveProceed)}>Leave</button>
    <Section />
  </>
}
const leaveProceed = vi.fn()

it('asks before a typed table definition is lost', async () => {
  leaveProceed.mockReset()
  await act(async () => root.render(<NavigationGuardProvider><LiveTableLeaveHarness /></NavigationGuardProvider>))
  await newLiveTable()
  const nameInput = [...container.querySelectorAll('label')].find(element => element.textContent?.startsWith('Name'))!.querySelector('input')!
  await act(async () => changeInput(nameInput, 'Orders'))
  await click('Leave')
  expect(document.body.textContent).toContain('New project live table has work that is not saved yet')
  await act(async () => {
    Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(element => element.textContent === 'Discard changes')!.click()
  })
  expect(leaveProceed).toHaveBeenCalledOnce()
  expect(nameInput.value).toBe('')
})

it('describes a pending command before it is lost', async () => {
  leaveProceed.mockReset()
  api.mutateProjectLiveTable.mockRejectedValueOnce(new TypeError('Network disconnected'))
  await act(async () => root.render(<NavigationGuardProvider><LiveTableLeaveHarness /></NavigationGuardProvider>))
  await selectRow('Shared work')
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Include id"]')!.click())
  await click('Append row')
  await click('Leave')
  expect(document.body.textContent).toContain('has an unknown outcome. Its retry key is kept only on this page')
  await act(async () => {
    Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(element => element.textContent === 'Keep editing')!.click()
  })
  expect(leaveProceed).not.toHaveBeenCalled()
  expect(button('Retry same command')).toBeDefined()
})

it('asks before switching tables with a row draft', async () => {
  const tableTwo: ProjectLiveTableView = { ...table, id: 'table-2', name: 'Second table' }
  api.listProjectLiveTables.mockResolvedValue({ tables: [table, tableTwo] })
  await act(async () => root.render(<NavigationGuardProvider><Section /></NavigationGuardProvider>))
  await selectRow('Shared work')
  await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Include id"]')!.click())
  await selectRow('Second table')
  expect(document.body.textContent).toContain('New live table row has work that is not saved yet')
  await act(async () => {
    Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(element => element.textContent === 'Keep editing')!.click()
  })
  expect(row('Shared work')?.getAttribute('aria-current')).toBe('true')
  expect(row('Second table')?.getAttribute('aria-current')).toBeNull()
})

it('shows who can create empty project live tables and renders EmptyState when no runs are attached', async () => {
  api.listProjectLiveTables.mockResolvedValueOnce({ tables: [] }).mockResolvedValueOnce({ tables: [] })
  await act(async () => root.render(<Section canManage={false} />))
  expect(container.textContent).toContain('No data pools or live tables yet.')
  expect(container.textContent).toContain('Editors and project admins can create them in this project.')

  await act(async () => root.unmount())
  root = createRoot(container)
  await act(async () => root.render(<Section />))
  expect(container.textContent).toContain('No data pools or live tables yet.')
  expect(container.textContent).toContain('Use New to create one.')

  await act(async () => root.unmount())
  root = createRoot(container)
  api.listProjectLiveTables.mockResolvedValue({ tables: [table] })
  await open()
  expect(container.textContent).toContain('No runs attached.')
  expect(container.textContent).toContain('Runs that bind this table are listed here while they are attached.')
})

it('saves the table as a new data pool, keeps one request identity through an uncertain failure, and opens the pool', async () => {
  const pool = { id: 'pool-saved', name: 'Shared work snapshot', project_id: 'project', created_at: '', updated_at: '' }
  api.saveProjectLiveTableAsPool
    .mockRejectedValueOnce(new TypeError('Network disconnected'))
    .mockResolvedValueOnce({ data_pool: pool, row_count: 1, replayed: true })
  await open()
  const details = container.querySelector<HTMLDetailsElement>('.project-live-table-save-as-pool')!
  expect(details.textContent).toContain('The table is not changed.')
  expect(details.textContent).toContain('without the audit')
  const name = details.querySelector<HTMLInputElement>('input')!
  expect(name.value).toBe('Shared work snapshot')
  await click('Save as data pool')
  const first = api.saveProjectLiveTableAsPool.mock.calls[0]
  expect(first.slice(0, 2)).toEqual(['project', 'table'])
  expect(first[2]).toMatchObject({ expected_instance_id: 'instance', output_pool_name: 'Shared work snapshot' })
  expect(first[2].idempotency_key).toMatch(/^[\da-f-]{36}$/)
  expect(details.textContent).toContain('The data pool may have been created.')
  // Trying again repeats the same request, so it can never make a second pool.
  api.listDataPools.mockResolvedValue({ data_pools: [pool] })
  await click('Save again')
  expect(api.saveProjectLiveTableAsPool.mock.calls[1][2]).toEqual(first[2])
  expect(details.textContent).toContain('Already saved 1 row as data pool "Shared work snapshot".')
  // A replay cannot count what was leased at the first save, so it says what happened to such rows.
  expect(details.textContent).toContain('Rows that workers held leased then, if any, were saved as disabled rows.')
  // The answer clears the uncertain request but leaves the form open, showing it.
  expect(details.open).toBe(true)
  await click('Open Shared work snapshot')
  expect(container.querySelector('[aria-label="Data pool details"]')).not.toBeNull()
})

it('starts a new save, and names the pool to check, when the name changes after an uncertain failure', async () => {
  api.saveProjectLiveTableAsPool.mockRejectedValueOnce(new ApiError('internal server error', 503, { error: 'internal server error', ref: 'req-1' }))
  await open()
  const details = container.querySelector<HTMLDetailsElement>('.project-live-table-save-as-pool')!
  await click('Save as data pool')
  const firstKey = api.saveProjectLiveTableAsPool.mock.calls[0][2].idempotency_key
  await act(async () => changeInput(details.querySelector<HTMLInputElement>('input')!, 'Another name'))
  expect(details.textContent).toContain('The earlier save may have created a data pool named "Shared work snapshot".')
  api.saveProjectLiveTableAsPool.mockResolvedValueOnce({ data_pool: { id: 'p2', name: 'Another name', created_at: '', updated_at: '' }, row_count: 1, revision: '1', replayed: false })
  await click('Save as data pool')
  expect(api.saveProjectLiveTableAsPool.mock.calls[1][2].idempotency_key).not.toBe(firstKey)
})

it('offers saving only to those who may create pools from the table', async () => {
  api.getProjectLiveTable.mockResolvedValue({ ...table, permissions: { can_view: true, can_mutate: false, can_admin: false } })
  await open()
  expect(container.querySelector('.project-live-table-save-as-pool')).toBeNull()
})

it('does not resend an uncertain save after the table was reset, and names the pool to check', async () => {
  api.saveProjectLiveTableAsPool.mockRejectedValueOnce(new TypeError('Network disconnected'))
  await open()
  await click('Save as data pool')
  expect(button('Save again')).toBeDefined()
  api.getProjectLiveTable.mockResolvedValue({ ...table, instance_id: 'instance-after-reset' })
  await click('Refresh table')
  await click('Save again')
  expect(api.saveProjectLiveTableAsPool).toHaveBeenCalledTimes(1)
  expect(container.textContent).toContain('The table was reset since the earlier save')
})

it('shows linked scripts with read columns and saves a filtered live-table preview as a new data pool', async () => {
  sharedAssetUsage.value = {
    project_id: 'project',
    live_tables: {},
    live_table_scripts: {
      table: [{ id: 'sc-1', name: 'Order processor', dataset: 'work', read_columns: ['id', 'note'] }],
    },
  }
  api.getProjectLiveTableRows.mockResolvedValue({
    columns: ['id', 'note'],
    revision: table.stats!.revision,
    total: 2,
    rows: [
      { id: 'r1', version: '1', values: { id: 'east-1', note: 'urgent' }, state: 'available' },
      { id: 'r2', version: '2', values: { id: 'west-1', note: 'normal' }, state: 'available' },
    ],
  })
  api.saveProjectLiveTableAsPool.mockResolvedValue({
    data_pool: { id: 'pool-filtered', name: 'Urgent work', created_at: '', updated_at: '' },
    row_count: 1,
    revision: table.stats!.revision,
    replayed: false,
  })
  await open()
  expect(container.textContent).toContain('Linked by 1 script')
  expect(container.textContent).toContain('Order processor')
  expect(container.textContent).toContain('reads id, note')

  await click('Preview up to 100 rows')
  const search = container.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!
  await act(async () => changeInput(search, 'east-1'))
  expect(container.textContent).toContain('1/2 rows')

  await click('Save filtered as data pool…')
  const dialog = document.body.querySelector('[role="dialog"]')!
  expect(dialog.textContent).toContain('1 matching row')
  const nameInput = dialog.querySelector<HTMLInputElement>('input.settings-input')!
  await act(async () => changeInput(nameInput, 'Urgent work'))
  const saveFilteredBtn = Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Create filtered data pool')!
  await act(async () => saveFilteredBtn.click())

  expect(api.saveProjectLiveTableAsPool).toHaveBeenCalledWith('project', 'table', expect.objectContaining({
    expected_instance_id: 'instance',
    output_pool_name: 'Urgent work',
    filter_query: expect.objectContaining({ search: 'east-1' }),
  }))
  expect(container.textContent).toContain('Saved 1 filtered row as data pool "Urgent work".')
})

it('reuses filtered live-table save idempotency_key on transient 503 retry and rotates after non-retryable 409', async () => {
  api.getProjectLiveTableRows.mockResolvedValue({
    columns: ['id', 'note'],
    revision: table.stats!.revision,
    total: 1,
    rows: [{ id: 'r1', version: '1', values: { id: 'east-1', note: 'urgent' }, state: 'available' }],
  })
  api.saveProjectLiveTableAsPool
    .mockRejectedValueOnce(new ApiError('storage unavailable', 503))
    .mockRejectedValueOnce(new ApiError('already exists', 409))
    .mockResolvedValueOnce({
      data_pool: { id: 'pool-filtered', name: 'Urgent work', created_at: '', updated_at: '' },
      row_count: 1,
      revision: table.stats!.revision,
      replayed: false,
    })

  await open()
  await click('Preview up to 100 rows')
  const search = container.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!
  await act(async () => changeInput(search, 'east-1'))
  await click('Save filtered as data pool…')
  const dialog = document.body.querySelector('[role="dialog"]')!
  const nameInput = dialog.querySelector<HTMLInputElement>('input.settings-input')!
  await act(async () => changeInput(nameInput, 'Urgent work'))
  const submit = () => Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Create filtered data pool')!

  await act(async () => submit().click())
  await act(async () => submit().click())
  expect(api.saveProjectLiveTableAsPool.mock.calls[1][2].idempotency_key).toBe(
    api.saveProjectLiveTableAsPool.mock.calls[0][2].idempotency_key,
  )

  await act(async () => submit().click())
  expect(api.saveProjectLiveTableAsPool.mock.calls[2][2].idempotency_key).not.toBe(
    api.saveProjectLiveTableAsPool.mock.calls[1][2].idempotency_key,
  )
})

it('keeps SaveFilteredPoolDialog open across a background revision change that clears the preview', async () => {
  api.getProjectLiveTableRows.mockResolvedValue({
    columns: ['id', 'note'],
    revision: table.stats!.revision,
    total: 1,
    rows: [{ id: 'r1', version: '1', values: { id: 'east-1', note: 'urgent' }, state: 'available' }],
  })
  await open()
  await click('Preview up to 100 rows')
  const search = container.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!
  await act(async () => changeInput(search, 'east-1'))
  await click('Save filtered as data pool…')

  const dialog = document.body.querySelector('[role="dialog"]')!
  const nameInput = dialog.querySelector<HTMLInputElement>('input.settings-input')!
  await act(async () => changeInput(nameInput, 'My Kept Draft'))

  // Simulate background metadata poll advancing revision (which clears `rows`).
  api.getProjectLiveTable.mockResolvedValue({
    ...table,
    stats: { ...table.stats!, revision: '9007199254740999' },
  })
  await click('Refresh table')

  const stillOpenDialog = document.body.querySelector('[role="dialog"]')
  expect(stillOpenDialog).toBeTruthy()
  expect(stillOpenDialog!.querySelector<HTMLInputElement>('input.settings-input')!.value).toBe('My Kept Draft')
  expect(stillOpenDialog!.textContent).toContain('revision 9007199254740999')

  // If the table is reset to a new instance while open, the notice and disabled Submit button match.
  api.getProjectLiveTable.mockResolvedValue({
    ...table,
    instance_id: 'instance-reset',
    stats: { ...table.stats!, revision: '1' },
  })
  await click('Refresh table')
  const resetDialog = document.body.querySelector('[role="dialog"]')!
  expect(resetDialog.textContent).toContain('Close this dialog, preview the current rows, and save again.')
  const createFilteredBtn = Array.from(resetDialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Create filtered data pool')!
  expect(createFilteredBtn.disabled).toBe(true)
})

it('keeps an uncertain save pending through a busy answer', async () => {
  api.saveProjectLiveTableAsPool.mockRejectedValueOnce(new TypeError('Network disconnected')).mockRejectedValueOnce(new ApiError('table preview, export or save is busy; retry', 429))
  await open()
  await click('Save as data pool')
  const first = api.saveProjectLiveTableAsPool.mock.calls[0][2]
  await click('Save again')
  expect(api.saveProjectLiveTableAsPool.mock.calls[1][2]).toEqual(first)
  expect(container.textContent).toContain('Another preview, export or save is running.')
  expect(button('Save again')).toBeDefined()
})

it('makes a request identity without crypto.randomUUID', async () => {
  const { randomRequestKey } = await import('./projectLiveTableModel')
  const original = globalThis.crypto.randomUUID
  Object.defineProperty(globalThis.crypto, 'randomUUID', { value: undefined, configurable: true })
  try {
    expect(randomRequestKey()).toMatch(/^[\da-f]{8}-[\da-f]{4}-4[\da-f]{3}-[89ab][\da-f]{3}-[\da-f]{12}$/)
  } finally {
    Object.defineProperty(globalThis.crypto, 'randomUUID', { value: original, configurable: true })
  }
})

it('keeps naming an uncertain save when its resend is refused for another reason', async () => {
  api.saveProjectLiveTableAsPool.mockRejectedValueOnce(new TypeError('Network disconnected')).mockRejectedValueOnce(new ApiError('Authentication required', 401))
  await open()
  await click('Save as data pool')
  const first = api.saveProjectLiveTableAsPool.mock.calls[0][2]
  await click('Save again')
  expect(container.textContent).toContain('The earlier attempt may still have created the data pool "Shared work snapshot".')
  // Still the same request next time.
  api.saveProjectLiveTableAsPool.mockResolvedValueOnce({ data_pool: { id: 'p', name: 'Shared work snapshot', created_at: '', updated_at: '' }, row_count: 1, replayed: true })
  await click('Save again')
  expect(api.saveProjectLiveTableAsPool.mock.calls[2][2]).toEqual(first)
})

it('keeps an uncertain save through a failed metadata read, and asks before it is lost', async () => {
  leaveProceed.mockReset()
  api.saveProjectLiveTableAsPool.mockRejectedValueOnce(new TypeError('Network disconnected'))
  await act(async () => root.render(<NavigationGuardProvider><LiveTableLeaveHarness /></NavigationGuardProvider>))
  await selectRow('Shared work')
  await click('Save as data pool')
  const first = api.saveProjectLiveTableAsPool.mock.calls[0][2]
  // The same outage fails the metadata poll: the detail loses its table and the form goes away.
  api.getProjectLiveTable.mockRejectedValueOnce(new TypeError('Network disconnected'))
  await click('Refresh table')
  expect(container.querySelector('.project-live-table-save-as-pool')).toBeNull()
  await click('Try again')
  // The form comes back still holding the request, open, and resends it unchanged.
  const details = container.querySelector<HTMLDetailsElement>('.project-live-table-save-as-pool')!
  expect(details.open).toBe(true)
  // The earlier answer is still shown: the detail, not the form, holds it.
  expect(details.textContent).toContain('The data pool may have been created.')
  await click('Leave')
  expect(document.body.textContent).toContain('Save as data pool')
  expect(document.body.textContent).toContain('saving again can make a second data pool')
  await act(async () => {
    Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(element => element.textContent === 'Keep editing')!.click()
  })
  expect(leaveProceed).not.toHaveBeenCalled()
  api.saveProjectLiveTableAsPool.mockResolvedValueOnce({ data_pool: { id: 'p', name: 'Shared work snapshot', created_at: '', updated_at: '' }, row_count: 1, replayed: true })
  await click('Save again')
  expect(api.saveProjectLiveTableAsPool.mock.calls[1][2]).toEqual(first)
})

it('replaces what an earlier Create live table filled in, but keeps what was typed', async () => {
  api.listProjectLiveTables.mockResolvedValue({ tables: [] })
  api.listDataPools.mockResolvedValue({ data_pools: [
    { id: 'pool-a', name: 'Alpha', columns: ['a1', 'a2'], created_at: '', updated_at: '' },
    { id: 'pool-b', name: 'Beta', columns: ['b1'], created_at: '', updated_at: '' },
  ] })
  await act(async () => root.render(<Section />))
  const promote = async (name: string) => act(async () => [...container.querySelectorAll<HTMLButtonElement>('button')].find(element => element.getAttribute('aria-label') === `Create live table from ${name}`)!.click())
  const field = (prefix: string) => [...container.querySelectorAll('.project-live-table-create label')].find(element => element.textContent?.startsWith(prefix))!.querySelector<HTMLInputElement | HTMLSelectElement>('input, select')!
  await promote('Alpha')
  expect(field('Name').value).toBe('Alpha (live)')
  expect(field('Columns').value).toBe('a1, a2')
  await promote('Beta')
  expect(field('Seed from').value).toBe('pool-b')
  expect(field('Name').value).toBe('Beta (live)')
  expect(field('Columns').value).toBe('b1')
  // A typed name stays.
  await act(async () => changeInput(field('Name') as HTMLInputElement, 'Orders'))
  await promote('Alpha')
  expect(field('Name').value).toBe('Orders')
  expect(field('Columns').value).toBe('a1, a2')
})

it('renames an auto-filled table when another seed is chosen from the list', async () => {
  api.listProjectLiveTables.mockResolvedValue({ tables: [] })
  api.listDataPools.mockResolvedValue({ data_pools: [
    { id: 'pool-a', name: 'Alpha', columns: ['a1', 'a2'], created_at: '', updated_at: '' },
    { id: 'pool-b', name: 'Beta', columns: ['b1'], created_at: '', updated_at: '' },
  ] })
  await act(async () => root.render(<Section />))
  await act(async () => [...container.querySelectorAll<HTMLButtonElement>('button')].find(element => element.getAttribute('aria-label') === 'Create live table from Alpha')!.click())
  const field = (prefix: string) => [...container.querySelectorAll('.project-live-table-create label')].find(element => element.textContent?.startsWith(prefix))!.querySelector<HTMLInputElement | HTMLSelectElement>('input, select')!
  const chooseSeed = async (value: string) => act(async () => { const seed = field('Seed from') as HTMLSelectElement; seed.value = value; seed.dispatchEvent(new Event('change', { bubbles: true })) })
  await chooseSeed('pool-b')
  expect(field('Name').value).toBe('Beta (live)')
  expect(field('Columns').value).toBe('b1')
  // Starting empty drops the name a seed filled in.
  await chooseSeed('')
  expect(field('Name').value).toBe('')
  // A typed name is never replaced from the list.
  await act(async () => changeInput(field('Name') as HTMLInputElement, 'Orders'))
  await chooseSeed('pool-a')
  expect(field('Name').value).toBe('Orders')
})

it('keeps a save that is out across a remount of its form, and shows its answer there', async () => {
  let answer!: (value: unknown) => void
  api.saveProjectLiveTableAsPool.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
  await open()
  await click('Save as data pool')
  // The metadata poll fails while the save is out: the form goes away and comes back.
  api.getProjectLiveTable.mockRejectedValueOnce(new TypeError('Network disconnected'))
  await click('Refresh table')
  expect(container.querySelector('.project-live-table-save-as-pool')).toBeNull()
  await click('Try again')
  const details = container.querySelector<HTMLDetailsElement>('.project-live-table-save-as-pool')!
  expect(details.open).toBe(true)
  // Still out: no second request can be sent beside it.
  expect(button('Saving…').closest('fieldset')!.disabled).toBe(true)
  await act(async () => answer({ data_pool: { id: 'p', name: 'Shared work snapshot', created_at: '', updated_at: '' }, row_count: 12000, leased_rows: 1500, revision: '1', replayed: false }))
  // Row counts are grouped as everywhere data pool rows are counted.
  expect(details.textContent).toContain('Saved 12,000 rows as data pool "Shared work snapshot"')
  expect(details.textContent).toContain('1,500 rows were leased by workers')
  expect(button('Save as data pool')).toBeDefined()
  expect(api.saveProjectLiveTableAsPool).toHaveBeenCalledTimes(1)
})


it('holds a save as uncertain while its request is out, so leaving asks first', async () => {
  leaveProceed.mockReset()
  let answer!: (value: unknown) => void
  api.saveProjectLiveTableAsPool.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
  await act(async () => root.render(<NavigationGuardProvider><LiveTableLeaveHarness /></NavigationGuardProvider>))
  await selectRow('Shared work')
  await click('Save as data pool')
  // A first save that is still out is not yet an earlier save with an unknown outcome.
  expect(container.querySelector('.project-live-table-save-as-pool')!.textContent).not.toContain('has an unknown outcome')
  await click('Leave')
  expect(document.body.textContent).toContain('saving again can make a second data pool')
  await act(async () => {
    Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(element => element.textContent === 'Keep editing')!.click()
  })
  // The answer arrives: nothing is pending any more, so leaving goes ahead.
  await act(async () => answer({ data_pool: { id: 'p', name: 'Shared work snapshot', created_at: '', updated_at: '' }, row_count: 1, revision: '1', replayed: false }))
  expect(container.textContent).toContain('Saved 1 row as data pool "Shared work snapshot"')
  await click('Leave')
  expect(leaveProceed).toHaveBeenCalledOnce()
})

it('tells every list to reload after an uncertain create reloads its own', async () => {
  api.listProjectLiveTables.mockResolvedValue({ tables: [] })
  api.createProjectLiveTable.mockRejectedValueOnce(new TypeError('Network disconnected'))
  const announced: string[] = []
  const stop = onProjectLiveTablesChanged(projectId => announced.push(projectId))
  try {
    await act(async () => root.render(<Section />))
    await newLiveTable()
    const field = (prefix: string) => [...container.querySelectorAll('label')].find(element => element.textContent?.startsWith(prefix))!.querySelector('input')!
    await act(async () => changeInput(field('Name'), 'Orders'))
    await act(async () => changeInput(field('Columns'), 'id'))
    await click('Create table')
    expect(container.textContent).toContain('The list was reloaded and shows no table of that name.')
    expect(announced).toContain('project')
  } finally { stop() }
})
