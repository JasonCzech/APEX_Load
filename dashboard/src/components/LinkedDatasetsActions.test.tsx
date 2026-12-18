// @vitest-environment jsdom
import { act, StrictMode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import LinkDataPoolDialog from './LinkDataPoolDialog'
import LinkedDatasetWorkspace from './LinkedDatasetWorkspace'
import { isActiveDataPoolRow, linkedDatasetFor, linkedSourceLabel, parameterColumnForLink } from './linkedDatasetModel'
import { AddDataPoolColumnButton } from './ParameterDataPoolActions'
import { clearLinkedDataPoolReads } from './useLinkedDataPool'
import { useScriptDataPoolLinking, type ScriptDataPoolLinkingOptions } from './useScriptDataPoolLinking'

const apiMock = vi.hoisted(() => ({
  listDataPools: vi.fn(),
  getDataPool: vi.fn(),
  updateDataPool: vi.fn(),
  exportDataPoolRows: vi.fn(),
}))
const confirmMock = vi.hoisted(() => vi.fn())

vi.mock('../hooks/useMaybeApi', () => ({ useMaybeApi: () => apiMock }))
vi.mock('../hooks/api/useScriptApi', () => ({ useScriptApi: () => apiMock }))
vi.mock('./dslActionCatalog', () => ({ useDslActionCatalog: () => ({ catalog: null }) }))
vi.mock('./ux/confirmAction', () => ({ confirmAction: confirmMock }))
// What steps read from each link is tested on its own (useLinkedDataPools.test.tsx); here its reads would mix with the copy's pages.
vi.mock('./useLinkedDataPools', () => ({ useLinkedDataPools: () => ({}) }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const pool = (id: string, name: string, extra: Record<string, unknown> = {}) => ({ id, name, project_id: 'p', columns: ['email', 'id'], created_at: '', updated_at: '2026-11-01T00:00:00Z', ...extra })
const script = (patch: Partial<ScriptDefinition> = {}): ScriptDefinition => ({
  name: 's', version: '1', protocol: 'http', config: { base_url: 'https://example.test' } as ScriptDefinition['config'],
  actions: [{ name: 'a', type: 'request', method: 'GET', target: '/{{data.users.email}}/{{data.users.tier}}' } as ScriptDefinition['actions'][number]],
  data_sources: [{ name: 'users', type: 'csv', strategy: 'random', first_row_header: true, inline_data: 'email,tier\na,gold\nb,silver\n' }],
  ...patch,
})

let container: HTMLDivElement
let root: Root
let project = 100
beforeEach(() => {
  vi.resetAllMocks()
  clearLinkedDataPoolReads()
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  project += 1
})
afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
})
const link0 = () => linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['tier'])
// A copy loads its reader on first use: a few turns of the event loop let it land.
const flush = async () => { for (let turn = 0; turn < 3; turn++) await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) }) }
beforeAll(async () => { await import('./linkedRowsCopy') })
const button = (label: string) => Array.from(document.querySelectorAll('button')).find(candidate => candidate.textContent?.trim() === label) as HTMLButtonElement | undefined

describe('replacing a dataset with a data pool', () => {
  // What a run reads of each data pool's columns, by id.
  const runColumns = (columns: string[], extra: Record<string, unknown> = {}) => ({ columns, row_columns: columns, empty_columns: [], active_rows: 2, scanned_rows: 2, complete: true, ...extra })

  it('keeps the name, refuses a data pool missing a column the script reads, and confirms the rows go with an export offer', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('short', 'Short'), pool('full', 'Full', { columns: ['email', 'tier'] })], count: 2 })
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve(id === 'short'
      ? { data_pool: pool('short', 'Short'), rows: [], total: 2, run_columns: runColumns(['email', 'id']) }
      : { data_pool: pool('full', 'Full', { columns: ['email', 'tier'] }), rows: [], total: 2, run_columns: runColumns(['email', 'tier']) }))
    const onLink = vi.fn()
    const onExportRows = vi.fn()
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'replace', index: 0, expected: script().data_sources![0], name: 'users', rows: 2, strategy: 'random' }} onLink={onLink} onClose={vi.fn()} onExportRows={onExportRows} />)
    })
    await flush()
    expect(document.body.textContent).toContain('users keeps its name')
    const radios = Array.from(document.querySelectorAll('input[type="radio"]')) as HTMLInputElement[]
    await act(async () => { radios[0].click() })
    await flush()
    // The controller's answer over every row says what a run would refuse.
    expect(document.body.textContent).toContain('The data pool has no column tier, which this script reads.')
    await act(async () => { button('Continue')!.click() })
    await flush()
    expect(onLink).not.toHaveBeenCalled()
    expect(document.querySelector('[role="alert"]')?.textContent).toContain('The data pool has no column tier, which this script reads. Choose another data pool')
    await act(async () => { radios[1].click() })
    await flush()
    await act(async () => { button('Continue')!.click() })
    await flush()
    // A separate step says the script's own rows go, and offers them as CSV first.
    expect(document.body.textContent).toContain('Replace the rows of users?')
    expect(document.body.textContent).toContain('The 2 rows stored in this script are removed from it; Undo structural edit restores them.')
    // Focus moves to the confirm step's heading, so it is read out, and Tab trapping stays active across the step change.
    expect(document.activeElement?.textContent).toBe('Replace the rows of users?')
    const confirmDialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!
    const closeBtn = button('Close')!
    const replaceBtn = button('Replace rows with the data pool')!
    replaceBtn.focus()
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
    })
    expect(document.activeElement).toBe(closeBtn)
    expect(confirmDialog.contains(document.activeElement)).toBe(true)
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true }))
    })
    expect(document.activeElement).toBe(replaceBtn)
    await act(async () => { button('Export rows as CSV')!.click() })
    expect(onExportRows).toHaveBeenCalled()
    expect(onLink).not.toHaveBeenCalled()
    await act(async () => { button('Replace rows with the data pool')!.click() })
    expect(onLink).toHaveBeenCalledWith(expect.objectContaining({ name: 'users', type: 'data_pool', pool_id: 'full', strategy: 'random' }))
  })

  it('swaps the dataset in place, keeps its name, and runs the cleanup', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: script(), replaceScript: vi.fn(), onLinked: vi.fn(), onReplaced: vi.fn(), openDataPool: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onReplaceWithDataPool!(0) })
    expect(latest!.dialog?.mode).toMatchObject({ kind: 'replace', index: 0, name: 'users', rows: 2 })
    const link = linkedDatasetFor({ id: 'full', name: 'Full' }, 'users', ['email', 'tier'], 'random')
    await act(async () => { latest!.dialog!.onLink(link) })
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({ data_sources: [link] }), options.script)
    expect(options.onReplaced).toHaveBeenCalledWith(0, link, expect.stringContaining('users now reads the data pool Full'), true)
    expect(options.onLinked).not.toHaveBeenCalled()
  })

  it('refuses to replace a dataset that moved or changed while the dialog was open, and builds undo from the current script', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: script(), replaceScript: vi.fn(), onLinked: vi.fn(), onReplaced: vi.fn(), openDataPool: vi.fn(), onError: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onReplaceWithDataPool!(0) })
    // Another dataset now sits at index 0.
    const moved = script({ data_sources: [{ name: 'other', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'x\n1\n' }, script().data_sources![0]] })
    await act(async () => root.render(<Harness {...options} script={moved} />))
    await act(async () => { latest!.dialog!.onLink(linkedDatasetFor({ id: 'full', name: 'Full' }, 'users', ['email', 'tier'])) })
    expect(options.replaceScript).not.toHaveBeenCalled()
    expect(options.onError).toHaveBeenCalledWith(expect.stringContaining('nothing was replaced'))

    const current = script({ data_sources: [{ name: 'other', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'x\n1\n' }] })
    const link = linkedDatasetFor({ id: 'full', name: 'Full' }, 'other', ['x'])
    await act(async () => root.render(<Harness {...options} script={current} />))
    expect(latest!.replaceWithLink(0, current.data_sources![0], link, 'done')).toBe(true)
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({ data_sources: [link] }), current)
  })

  it('refuses a replace while the dataset has edits not applied yet, and counts rows of any kind', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const jsonl = script({ data_sources: [{ name: 'events', type: 'jsonl', strategy: 'sequential', first_row_header: false, inline_data: '{"a":1}\n{"a":2}\n{"a":3}\n' }] })
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: jsonl, replaceScript: vi.fn(), onLinked: vi.fn(), openDataPool: vi.fn(), onError: vi.fn(), replaceBlocker: vi.fn(() => 'Apply first.') }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onReplaceWithDataPool!(0) })
    expect(options.onError).toHaveBeenCalledWith('Apply first.')
    expect(latest!.dialog).toBeNull()
    await act(async () => root.render(<Harness {...options} replaceBlocker={() => ''} />))
    await act(async () => { latest!.linking!.onReplaceWithDataPool!(0) })
    expect(latest!.dialog?.mode).toMatchObject({ kind: 'replace', rows: 3 })
  })

  it('judges a data pool from its rows when the controller gives no run columns', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('bare', 'Bare', { columns: [] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('bare', 'Bare', { columns: [] }), rows: [{ id: 'r', pool_id: 'bare', data: { email: 'a' } }], total: 1 })
    const onLink = vi.fn()
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'replace', index: 0, expected: script().data_sources![0], name: 'users', rows: 2 }} onLink={onLink} onClose={vi.fn()} />)
    })
    await flush()
    await act(async () => { (document.querySelector('input[type="radio"]') as HTMLInputElement).click() })
    await flush()
    await act(async () => { button('Continue')!.click() })
    await flush()
    expect(onLink).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('The data pool has no column tier, which this script reads.')
  })

  it('accepts a data pool whose rows carry a column its declared list lacks, read through the shared reader', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('lagging', 'Lagging', { columns: ['email'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('lagging', 'Lagging', { columns: ['email'] }), rows: [], total: 900, run_columns: runColumns(['email', 'tier'], { active_rows: 900, scanned_rows: 900 }) })
    const onLink = vi.fn()
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'replace', index: 0, expected: script().data_sources![0], name: 'users', rows: 2 }} onLink={onLink} onClose={vi.fn()} />)
    })
    await flush()
    // Before it is read, the list knows only the declared columns.
    expect(document.body.textContent).toContain('Missing 1 of 2 columns')
    await act(async () => { (document.querySelector('input[type="radio"]') as HTMLInputElement).click() })
    await flush()
    // Once chosen and read, its row says what Continue will judge.
    expect(document.body.textContent).not.toContain('Missing 1 of 2 columns')
    expect(document.body.textContent).toContain('Has every column this script reads')
    await act(async () => { button('Continue')!.click() })
    await flush()
    await act(async () => { button('Replace rows with the data pool')!.click() })
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(1)
    expect(apiMock.getDataPool).toHaveBeenCalledWith('lagging', { limit: 5, runColumns: true })
    expect(onLink).toHaveBeenCalledWith(expect.objectContaining({ pool_id: 'lagging', columns: ['email', 'tier'] }))
  })

  it('refuses a data pool with no active rows that lacks a column the script reads, names it, and agrees with its row in the list', async () => {
    // No active row: what a run reads of its columns is what it declares.
    const noActiveRows = (columns: string[]) => runColumns(columns, { row_columns: [], empty_columns: columns, active_rows: 0, scanned_rows: 3 })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('used-up', 'Used up', { columns: ['email'] }), pool('declared', 'Declared', { columns: ['email', 'tier'] }), pool('respelled', 'Respelled', { columns: ['email', 'Tier'] })], count: 3 })
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve(id === 'used-up'
      ? { data_pool: pool('used-up', 'Used up', { columns: ['email'] }), rows: [], total: 3, run_columns: noActiveRows(['email']) }
      : id === 'respelled'
        ? { data_pool: pool('respelled', 'Respelled', { columns: ['email', 'Tier'] }), rows: [], total: 3, run_columns: noActiveRows(['email', 'Tier']) }
        : { data_pool: pool('declared', 'Declared', { columns: ['email', 'tier'] }), rows: [], total: 3, run_columns: noActiveRows(['email', 'tier']) }))
    const onLink = vi.fn()
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'change', index: 0, expected: linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['email', 'tier']), name: 'users', poolId: 'pool-1' }} onLink={onLink} onClose={vi.fn()} />)
    })
    await flush()
    const rowOf = (name: string) => Array.from(document.querySelectorAll('.link-data-pool-option')).find(option => option.textContent?.includes(name))!
    const choose = async (name: string) => {
      await act(async () => { (rowOf(name).querySelector('input[type="radio"]') as HTMLInputElement).click() })
      await flush()
    }
    await choose('Used up')
    // The row and the note say the same, and the change is stopped with the column named.
    expect(rowOf('Used up').textContent).toContain('Missing 1 of 2 columns')
    expect(document.querySelector('.new-test-inline-note')?.textContent).toBe('The data pool has no column tier, which this script reads.')
    await act(async () => { button('Change data pool')!.click() })
    await flush()
    expect(onLink).not.toHaveBeenCalled()
    expect(document.querySelector('p[role="alert"]')?.textContent).toBe('The data pool has no column tier, which this script reads. Choose another data pool, or add the column in Test data.')

    // A column it declares under another spelling is named with that spelling.
    await choose('Respelled')
    expect(rowOf('Respelled').textContent).toContain('Missing 1 of 2 columns')
    await act(async () => { button('Change data pool')!.click() })
    await flush()
    expect(onLink).not.toHaveBeenCalled()
    expect(document.querySelector('p[role="alert"]')?.textContent).toContain('The script reads tier; the data pool spells it Tier.')

    // One that declares every column is linked, rows or not: a run says it needs active rows.
    await choose('Declared')
    expect(rowOf('Declared').textContent).toContain('Has every column this script reads')
    expect(document.querySelector('.new-test-inline-note')).toBeNull()
    await act(async () => { button('Change data pool')!.click() })
    await flush()
    expect(onLink).toHaveBeenCalledWith(expect.objectContaining({ name: 'users', pool_id: 'declared', columns: ['email', 'tier'] }))
  })

  it('reads the rows a parameter will pick its column from, counting only active rows', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('lagging', 'Lagging', { columns: ['id', 'name'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('lagging', 'Lagging', { columns: ['id', 'name'] }), total: 2, rows: [
      { id: 'a', pool_id: 'lagging', data: { id: '1', name: 'n', email: 'e' } },
      { id: 'b', pool_id: 'lagging', data: { id: '2', retired: 'x' }, status: 'consumed' },
    ] })
    const onLink = vi.fn()
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'add', parameter: { index: 0, name: 'email' } }} onLink={onLink} onClose={vi.fn()} />)
    })
    await flush()
    await act(async () => { (document.querySelector('input[type="radio"]') as HTMLInputElement).click() })
    await act(async () => { button('Link data pool')!.click() })
    await flush()
    expect(onLink).toHaveBeenCalledWith(expect.objectContaining({ columns: ['id', 'name', 'email'] }))
  })

  it('links under StrictMode instead of hanging on Linking…', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('full', 'Full', { columns: ['email', 'tier'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('full', 'Full'), rows: [], total: 2, run_columns: runColumns(['email', 'tier']) })
    const onLink = vi.fn()
    await act(async () => {
      root.render(<StrictMode><LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'add' }} onLink={onLink} onClose={vi.fn()} /></StrictMode>)
    })
    await flush()
    await act(async () => { (document.querySelector('input[type="radio"]') as HTMLInputElement).click() })
    await flush()
    await act(async () => { button('Link data pool')!.click() })
    await flush()
    expect(onLink).toHaveBeenCalledWith(expect.objectContaining({ pool_id: 'full', columns: ['email', 'tier'] }))
  })

  it('shows Create a data pool disabled with the reason, and tells only a viewer known to lack access to ask an editor', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [], count: 0 })
    const show = async (blocker: string, onRetryAccess?: () => void) => {
      await act(async () => {
        root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'add' }} onLink={vi.fn()} onClose={vi.fn()} onCreateDataPool={vi.fn()} createDataPoolBlocker={blocker} onRetryAccess={onRetryAccess} />)
      })
      await flush()
    }
    await show('Checking permission…')
    expect(button('Create a data pool')!.disabled).toBe(true)
    expect(document.body.textContent).toContain('Checking permission…')
    expect(document.body.textContent).not.toContain('Ask a project editor')
    await show('This needs the manage data pools permission.')
    expect(button('Create a data pool')!.disabled).toBe(true)
    expect(document.body.textContent).toContain('Ask a project editor to create one in Test data.')
    const retry = vi.fn()
    await show('Could not check whether you can manage data pools.', retry)
    expect(document.body.textContent).not.toContain('Ask a project editor')
    await act(async () => { button('Try again')!.click() })
    expect(retry).toHaveBeenCalled()
    await show('')
    expect(button('Create a data pool')!.disabled).toBe(false)
  })

  it('words the confirm step for a dataset that holds no rows here, and names the export by its format', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('full', 'Full', { columns: ['email', 'tier'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('full', 'Full'), rows: [], total: 2, run_columns: runColumns(['email', 'tier']) })
    const external = { name: 'users', type: 'dat', strategy: 'sequential', first_row_header: true, path: 'users.dat' }
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'replace', index: 0, expected: external, name: 'users', rows: 0 }} onLink={vi.fn()} onClose={vi.fn()} onExportRows={vi.fn()} exportFormat="DAT" />)
    })
    await flush()
    await act(async () => { (document.querySelector('input[type="radio"]') as HTMLInputElement).click() })
    await flush()
    await act(async () => { button('Continue')!.click() })
    await flush()
    expect(document.body.textContent).toContain('It holds no rows in this script; where it reads its rows from now is removed, and Undo structural edit restores that.')
    expect(button('Export rows as DAT')).toBeDefined()
  })

  it('says there is no other data pool when changing the only one', async () => {
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('only', 'Only')], count: 1 })
    await act(async () => {
      root.render(<LinkDataPoolDialog projectId={`p-${project}`} script={script()} mode={{ kind: 'change', index: 0, expected: linkedDatasetFor({ id: 'only', name: 'Only' }, 'users', []), name: 'users', poolId: 'only' }} onLink={vi.fn()} onClose={vi.fn()} />)
    })
    await flush()
    expect(document.body.textContent).toContain('No other data pool to link.')
    expect(document.body.textContent).not.toContain('No data pool matches.')
  })
})

describe('linking a data pool for a parameter', () => {
  it('adds the link and points the parameter at a column it has, in one edit, without leaving the parameter', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const current = script({ parameters: [{ name: 'tier', type: 'list', data_source: 'users', column: 'gone' }] as ScriptDefinition['parameters'] })
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: current, replaceScript: vi.fn(), onLinked: vi.fn(), onNotice: vi.fn(), openDataPool: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    const link = linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'customers', ['email', 'Tier'])
    await act(async () => { latest!.dialog!.onLink(link) })
    expect(options.replaceScript).toHaveBeenCalledTimes(1)
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({
      data_sources: [current.data_sources![0], link],
      parameters: [expect.objectContaining({ name: 'tier', data_source: 'customers', column: 'Tier' })],
    }), current)
    expect(options.onLinked).not.toHaveBeenCalled()
    expect(options.onNotice).toHaveBeenCalledWith(expect.stringContaining('tier reads its column Tier'))
  })

  it('refuses when the parameter was renamed or removed meanwhile, and a link update checks the dataset', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const before = script({ parameters: [{ name: 'tier', type: 'list', data_source: 'users', column: 'tier' }] as ScriptDefinition['parameters'] })
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: before, replaceScript: vi.fn(), onLinked: vi.fn(), openDataPool: vi.fn(), onError: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    const renamed = script({ parameters: [{ name: 'level', type: 'list', data_source: 'users', column: 'tier' }] as ScriptDefinition['parameters'] })
    await act(async () => root.render(<Harness {...options} script={renamed} />))
    await act(async () => { latest!.dialog!.onLink(linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'customers', ['tier'])) })
    expect(options.replaceScript).not.toHaveBeenCalled()
    expect(options.onError).toHaveBeenCalledWith(expect.stringContaining('was renamed or removed while the dialog was open'))

    const linked = script({ data_sources: [link0()], parameters: renamed.parameters })
    await act(async () => root.render(<Harness {...options} script={linked} />))
    expect(latest!.linking!.onUpdateLink!(0, { columns: ['tier'] }, { expected: { ...link0(), pool_id: 'other' } })).toBe(false)
    expect(latest!.linking!.onUpdateLink!(0, { columns: ['tier'] }, { expected: link0(), parameter: { index: 0, name: 'tier', column: 'tier' } })).toBe(false)
    expect(options.replaceScript).not.toHaveBeenCalled()
    expect(latest!.linking!.onUpdateLink!(0, { columns: ['tier', 'level'] }, { expected: link0(), parameter: { index: 0, name: 'level', column: 'level' } })).toBe(true)
    expect(options.replaceScript).toHaveBeenCalledTimes(1)
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({
      data_sources: [expect.objectContaining({ columns: ['tier', 'level'] })],
      parameters: [expect.objectContaining({ name: 'level', column: 'level' })],
    }), linked)
  })

  it('picks the column a parameter reads after it moves to a link', () => {
    expect(parameterColumnForLink(['a', 'b'], 'b', 'x')).toBe('b')
    expect(parameterColumnForLink(['a', 'Email'], 'gone', 'email')).toBe('Email')
    expect(parameterColumnForLink(['a', 'B'], 'b', 'x')).toBe('B')
    expect(parameterColumnForLink(['a', 'b'], undefined, 'x')).toBe('a')
    expect(parameterColumnForLink([], 'b', 'x')).toBe('b')
    expect(parameterColumnForLink([], undefined, 'x')).toBe('')
  })

  it('replaces a parameter local table in place by default and preserves same_line_as across siblings', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const localScript = script({
      actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login', body: '{{param.username}}:{{param.password}}' } as ScriptDefinition['actions'][number]],
      data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,secret\n' }],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' },
        { name: 'password', type: 'file', data_source: 'users', column: 'password', selection: 'sequential', same_line_as: 'username' },
      ],
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('pool-creds', 'Shared credentials', { columns: ['username', 'password'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({
      data_pool: pool('pool-creds', 'Shared credentials', { columns: ['username', 'password'] }),
      rows: [],
      total: 1,
      run_columns: { columns: ['username', 'password'], row_columns: ['username', 'password'], empty_columns: [], active_rows: 1, scanned_rows: 1, complete: true },
    })

    const onReplaced = vi.fn()
    const options: ScriptDataPoolLinkingOptions = { projectId: `p-${project}`, readOnly: false, script: localScript, replaceScript: vi.fn(), onLinked: vi.fn(), onReplaced, openDataPool: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => {
      root.render(
        <LinkDataPoolDialog
          projectId={options.projectId!}
          script={localScript}
          mode={latest!.dialog!.mode}
          onLink={latest!.dialog!.onLink}
          onClose={latest!.dialog!.onClose}
        />,
      )
    })
    await flush()
    // Before choosing a data pool, no false-positive Same row as detach alert appears.
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')).toBeNull()
    await act(async () => { (document.querySelector('input[name$="-pool"]') as HTMLInputElement).click() })
    await flush()
    expect(document.body.textContent).toContain('Switch dataset users (2 parameters)')
    await act(async () => { button('Link data pool')!.click() })

    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({
      data_sources: [expect.objectContaining({ name: 'users', type: 'data_pool', pool_id: 'pool-creds', columns: ['username', 'password'] })],
      parameters: [
        expect.objectContaining({ name: 'username', data_source: 'users', column: 'username' }),
        expect.objectContaining({ name: 'password', data_source: 'users', column: 'password', same_line_as: 'username' }),
      ],
    }), localScript)
    expect(onReplaced).toHaveBeenCalledWith(0, expect.objectContaining({ pool_id: 'pool-creds' }), expect.stringContaining('preserving Same row as settings'), false)
  })

  it('detaches cross-table same_line_as when switching only one parameter via Link a data pool and reuses existing pool links', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const existingLink = linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'shared_creds', ['username', 'password'])
    const splitScript = script({
      actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login', body: '{{param.username}}:{{param.password}}' } as ScriptDefinition['actions'][number]],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,secret\n' },
        existingLink,
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' },
        { name: 'password', type: 'file', data_source: 'users', column: 'password', selection: 'unique', same_line_as: 'username' },
      ],
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('pool-creds', 'Shared credentials', { columns: ['username', 'password'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({
      data_pool: pool('pool-creds', 'Shared credentials', { columns: ['username', 'password'] }),
      rows: [],
      total: 1,
      run_columns: { columns: ['username', 'password'], row_columns: ['username', 'password'], empty_columns: [], active_rows: 1, scanned_rows: 1, complete: true },
    })

    const onNotice = vi.fn()
    const options: ScriptDataPoolLinkingOptions = { projectId: `p-${project}`, readOnly: false, script: splitScript, replaceScript: vi.fn(), onLinked: vi.fn(), onNotice, openDataPool: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => {
      root.render(
        <LinkDataPoolDialog
          projectId={options.projectId!}
          script={splitScript}
          mode={latest!.dialog!.mode}
          onLink={latest!.dialog!.onLink}
          onClose={latest!.dialog!.onClose}
        />,
      )
    })
    await flush()
    // Before choosing a data pool, no false-positive Same row as detach alert appears.
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')).toBeNull()
    await act(async () => { (document.querySelector('input[name$="-pool"]') as HTMLInputElement).click() })
    await flush()
    const scopeRadios = Array.from(document.querySelectorAll<HTMLInputElement>('input[name$="-param-scope"]'))
    expect(scopeRadios).toHaveLength(2)
    await act(async () => { scopeRadios[1].click() })
    expect(document.body.textContent).toContain('resets Same row as to Sequential on password')
    expect(document.body.textContent).toContain('This script already links Shared credentials as shared_creds')

    await act(async () => { button('Link data pool')!.click() })
    const nextScript = (options.replaceScript as ReturnType<typeof vi.fn>).mock.calls[0][0] as ScriptDefinition
    // Reuses `shared_creds` without creating a second alias and leaves `users` intact for `password`.
    expect(nextScript.data_sources?.map(s => s.name)).toEqual(['users', 'shared_creds'])
    expect(nextScript.parameters?.[0]).toMatchObject({ name: 'username', data_source: 'shared_creds', column: 'username' })
    expect(nextScript.parameters?.[1]).toMatchObject({ name: 'password', data_source: 'users', column: 'password', selection: 'sequential' })
    expect(nextScript.parameters?.[1]?.same_line_as).toBeUndefined()
    expect(onNotice).toHaveBeenCalledWith(expect.stringContaining('Reset Same row as to Sequential on password'))
  })

  it('reuses an existing pool link for all siblings, removes unused local table via onRemovedDataset, and guards stale existing pool_id', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const existingLink = linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'shared_creds', ['username', 'saved_extra'])
    const reuseScript = script({
      actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login', body: '{{param.username}}:{{param.password}}' } as ScriptDefinition['actions'][number]],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,secret\n' },
        existingLink,
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' },
        { name: 'password', type: 'file', data_source: 'users', column: 'password', same_line_as: 'username' },
      ],
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('pool-creds', 'Shared credentials', { columns: ['username'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({
      data_pool: pool('pool-creds', 'Shared credentials', { columns: ['username'] }),
      rows: [],
      total: 1,
      run_columns: { columns: ['username'], row_columns: ['username'], empty_columns: [], active_rows: 1, scanned_rows: 1, complete: true },
    })

    const onRemovedDataset = vi.fn()
    const onError = vi.fn()
    const onNotice = vi.fn()
    const options: ScriptDataPoolLinkingOptions = {
      projectId: `p-${project}`,
      readOnly: false,
      script: reuseScript,
      replaceScript: vi.fn(),
      onLinked: vi.fn(),
      onRemovedDataset,
      onNotice,
      onError,
      openDataPool: vi.fn(),
    }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => {
      root.render(
        <LinkDataPoolDialog
          projectId={options.projectId!}
          script={reuseScript}
          mode={latest!.dialog!.mode}
          onLink={latest!.dialog!.onLink}
          onClose={latest!.dialog!.onClose}
        />,
      )
    })
    await flush()
    // Before choosing a data pool, no false-positive Same row as detach alert appears.
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')).toBeNull()
    await act(async () => { (document.querySelector('input[name$="-pool"]') as HTMLInputElement).click() })
    await flush()
    // Column mapping preview highlights fallback when target pool lacks `password`.
    expect(document.body.textContent).toContain('password: password → username (fallback — column not found)')

    await act(async () => { button('Link data pool')!.click() })
    const nextScript = (options.replaceScript as ReturnType<typeof vi.fn>).mock.calls[0][0] as ScriptDefinition
    expect(nextScript.data_sources?.map(s => s.name)).toEqual(['shared_creds'])
    expect(nextScript.parameters?.[1]?.same_line_as).toBe('username')
    expect(onRemovedDataset).toHaveBeenCalledWith(0, 0, 'users')
    expect(onNotice).toHaveBeenCalledWith(expect.stringContaining('Removed unused local dataset users'))

    // Stale existingIndex whose pool_id changed concurrently is rejected instead of clobbering pool-other.
    const changedScript: ScriptDefinition = {
      ...reuseScript,
      data_sources: [
        reuseScript.data_sources![0],
        linkedDatasetFor({ id: 'pool-other', name: 'Other pool' }, 'shared_creds', ['username']),
      ],
    }
    await act(async () => root.render(<Harness {...options} script={changedScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => {
      await latest!.dialog!.onLink(existingLink, {
        kind: 'reuse_existing_all',
        localIndex: 0,
        expected: reuseScript.data_sources![0],
        existingIndex: 1,
        existingExpected: existingLink,
        removeLocalSource: true,
      })
    })
    expect(onError).toHaveBeenCalledWith(expect.stringContaining('datasets changed'))
    expect(options.replaceScript).toHaveBeenCalledTimes(1)
    expect(onRemovedDataset).toHaveBeenCalledTimes(1)

    // Concurrent repointing of parameter.data_source is rejected with CHANGED_MESSAGE before mutating datasets.
    const repointedScript: ScriptDefinition = {
      ...reuseScript,
      data_sources: [
        reuseScript.data_sources![0],
        existingLink,
        { name: 'other_local', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nbob\n' },
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'other_local', column: 'username', selection: 'sequential' },
        reuseScript.parameters![1],
      ],
    }
    await act(async () => root.render(<Harness {...options} script={repointedScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => {
      await latest!.dialog!.onLink(existingLink, {
        kind: 'reuse_existing_all',
        localIndex: 0,
        expected: reuseScript.data_sources![0],
        existingIndex: 1,
        existingExpected: existingLink,
        removeLocalSource: true,
      })
    })
    expect(onError).toHaveBeenCalledTimes(2)
    expect(options.replaceScript).toHaveBeenCalledTimes(1)
  })

  it('defaults unused-local cleanup unchecked on Switch only <param> for a single-parameter local table and keeps copy coherent', async () => {
    const singleParamScript = script({
      actions: [{ name: 'Login', type: 'request', method: 'GET', target: '/?u={{param.username}}' } as ScriptDefinition['actions'][number]],
      data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice\n' }],
      parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' }],
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('pool-creds', 'Shared credentials', { columns: ['username'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({
      data_pool: pool('pool-creds', 'Shared credentials', { columns: ['username'] }),
      rows: [],
      total: 1,
      run_columns: { columns: ['username'], row_columns: ['username'], empty_columns: [], active_rows: 1, scanned_rows: 1, complete: true },
    })

    const onLink = vi.fn()
    await act(async () => {
      root.render(
        <LinkDataPoolDialog
          projectId={`p-${project}`}
          script={singleParamScript}
          mode={{ kind: 'add', parameter: { index: 0, name: 'username' } }}
          onLink={onLink}
          onClose={vi.fn()}
        />,
      )
    })
    await flush()
    await act(async () => { (document.querySelector('input[name$="-pool"]') as HTMLInputElement).click() })
    await flush()

    const scopeRadios = Array.from(document.querySelectorAll<HTMLInputElement>('input[name$="-param-scope"]'))
    await act(async () => { scopeRadios[1].click() })
    const removeCheck = Array.from(document.querySelectorAll<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')).find(
      el => el.parentElement?.textContent?.includes('Remove unused local dataset users'),
    )!
    expect(removeCheck.checked).toBe(false)
    expect(document.body.textContent).toContain('Keeps local dataset users separate.')

    await act(async () => { button('Link data pool')!.click() })
    expect(onLink).toHaveBeenCalledWith(
      expect.objectContaining({ pool_id: 'pool-creds' }),
      expect.objectContaining({ kind: 'single_parameter', expectedLocalName: 'users', removeLocalSource: false }),
    )
  })

  it('blocks single-parameter local removal when a live_table step references it and avoids false-positive detach warnings on matching aliases', async () => {
    const existingLink = linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'shared_creds', ['username', 'password'])
    const followerScript = script({
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'password\nsecret\n' },
        existingLink,
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'shared_creds', column: 'username', selection: 'sequential' },
        { name: 'password', type: 'file', data_source: 'users', column: 'password', same_line_as: 'username' },
      ],
      actions: [{ name: 'Step', type: 'live_table', target: '', params: { alias: 'users', operation: 'read' } }],
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('pool-creds', 'Shared credentials', { columns: ['username', 'password'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({
      data_pool: pool('pool-creds', 'Shared credentials', { columns: ['username', 'password'] }),
      rows: [],
      total: 1,
      run_columns: { columns: ['username', 'password'], row_columns: ['username', 'password'], empty_columns: [], active_rows: 1, scanned_rows: 1, complete: true },
    })

    const onLink = vi.fn()
    await act(async () => {
      root.render(
        <LinkDataPoolDialog
          projectId={`p-${project}`}
          script={followerScript}
          mode={{ kind: 'add', parameter: { index: 1, name: 'password' } }}
          onLink={onLink}
          onClose={vi.fn()}
        />,
      )
    })
    await flush()
    // Before choosing a data pool, no false-positive Same row as detach alert appears.
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')).toBeNull()
    await act(async () => { (document.querySelector('input[name$="-pool"]') as HTMLInputElement).click() })
    await flush()

    // `live_table` step keeps `users` from being removed, and reusing `shared_creds` where `username` lives produces NO false detach warning.
    expect(document.body.textContent).not.toContain('Remove unused local dataset users')
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')).toBeNull()
    await act(async () => { button('Link data pool')!.click() })
    expect(onLink).toHaveBeenCalledWith(
      expect.objectContaining({ name: 'shared_creds', pool_id: 'pool-creds' }),
      expect.objectContaining({ kind: 'single_parameter', reuseExistingIndex: 1, removeLocalSource: false }),
    )
  })

  it('preserves unseen saved columns when reusing an existing pool on incomplete scans, guards inline-values races, and skips stale activeParameter previews', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const existingLink = linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'shared_creds', ['username', 'saved_extra'])
    const reuseScript = script({
      actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login', body: '{{param.username}}:{{param.password}}' } as ScriptDefinition['actions'][number]],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,secret\n' },
        existingLink,
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' },
        { name: 'password', type: 'file', data_source: 'users', column: 'password', same_line_as: 'username' },
      ],
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [pool('pool-creds', 'Shared credentials', { columns: ['username'] })], count: 1 })
    apiMock.getDataPool.mockResolvedValue({
      data_pool: pool('pool-creds', 'Shared credentials', { columns: ['username'] }),
      rows: [{ id: 'r1', pool_id: 'pool-creds', data: { username: 'alice' } }],
      total: 100,
      run_columns: { columns: ['username'], row_columns: ['username'], empty_columns: [], active_rows: 1, scanned_rows: 1, complete: false },
    })

    const onError = vi.fn()
    const options: ScriptDataPoolLinkingOptions = {
      projectId: `p-${project}`,
      readOnly: false,
      script: reuseScript,
      replaceScript: vi.fn(),
      onLinked: vi.fn(),
      onRemovedDataset: vi.fn(),
      onNotice: vi.fn(),
      onError,
      openDataPool: vi.fn(),
    }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => {
      root.render(
        <LinkDataPoolDialog
          projectId={options.projectId!}
          script={reuseScript}
          mode={latest!.dialog!.mode}
          onLink={latest!.dialog!.onLink}
          onClose={latest!.dialog!.onClose}
        />,
      )
    })
    await flush()
    await act(async () => { (document.querySelector('input[name$="-pool"]') as HTMLInputElement).click() })
    await flush()
    // Incomplete scan (`complete: false`) keeps `password` untouched as `(target columns unknown)` even when `existingLink.columns` lacks it.
    expect(document.body.textContent).toContain('password: password → password (target columns unknown)')
    expect(document.body.textContent).not.toContain('fallback — column not found')

    await act(async () => { button('Link data pool')!.click() })
    const updatedScript = (options.replaceScript as ReturnType<typeof vi.fn>).mock.calls[0][0] as ScriptDefinition
    expect(updatedScript.data_sources?.[0]?.columns).toEqual(['username', 'saved_extra'])
    expect(updatedScript.parameters?.[1]?.column).toBe('password')

    // Opening on an inline-values parameter refuses cleanly with an inline-values message instead of a false concurrency error.
    const inlineOnlyScript: ScriptDefinition = {
      ...reuseScript,
      parameters: [
        { name: 'inline_list', type: 'list', values: ['a', 'b'], data_source: 'users', column: 'username' },
      ],
    }
    await act(async () => root.render(<Harness {...options} script={inlineOnlyScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    expect(onError).toHaveBeenCalledWith(expect.stringContaining('inline values'))
    expect(latest!.dialog).toBeNull()

    // A host parameter with override `values` is a non-dataset parameter (never blamed on inline values).
    const hostOverrideScript: ScriptDefinition = {
      ...reuseScript,
      parameters: [
        { name: 'host_param', type: 'host', values: ['gen-1'] },
      ],
    }
    await act(async () => root.render(<Harness {...options} script={hostOverrideScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    expect(onError).toHaveBeenLastCalledWith(expect.stringContaining('does not read a dataset'))
    expect(latest!.dialog).toBeNull()

    // Concurrent direct `{{data.users.missing_col}}` in a step or parameter template ref during replace_local refuses using forwarded facts.
    const concurrentParamTokenScript: ScriptDefinition = {
      ...reuseScript,
      parameters: [
        reuseScript.parameters![0],
        { ...reuseScript.parameters![1], format: '{{data.users.empty_col}}' },
      ],
    }
    const localUsers = reuseScript.data_sources![0]
    await act(async () => root.render(<Harness {...options} script={reuseScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => root.render(<Harness {...options} script={concurrentParamTokenScript} />))
    await act(async () => {
      await latest!.dialog!.onLink(
        linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'users', ['username', 'empty_col']),
        {
          kind: 'replace_local',
          localIndex: 0,
          expected: localUsers,
          columnsComplete: true,
          facts: {
            columns: ['username', 'empty_col'],
            row_columns: ['username'],
            empty_columns: ['empty_col'],
            active_rows: 1,
            scanned_rows: 1,
            complete: true,
          },
        },
      )
    })
    expect(onError).toHaveBeenLastCalledWith(expect.stringContaining('empty_col'))
    expect(options.replaceScript).toHaveBeenCalledTimes(1)

    // Concurrent edit switching parameter to inline `values` while leaving stale `data_source: 'users'` is rejected.
    const valuesScript: ScriptDefinition = {
      ...reuseScript,
      parameters: [
        { name: 'username', type: 'file', values: ['inline'], data_source: 'users', column: 'username' },
        reuseScript.parameters![1],
      ],
    }
    await act(async () => root.render(<Harness {...options} script={reuseScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => root.render(<Harness {...options} script={valuesScript} />))
    await act(async () => {
      await latest!.dialog!.onLink(existingLink, {
        kind: 'reuse_existing_all',
        localIndex: 0,
        expected: reuseScript.data_sources![0],
        existingIndex: 1,
        existingExpected: existingLink,
        removeLocalSource: true,
      })
    })
    expect(onError).toHaveBeenCalledWith(expect.stringContaining('datasets changed'))
    expect(options.replaceScript).toHaveBeenCalledTimes(1)

    // single_parameter with removeLocalSource: false also rejects inline-values concurrent edit.
    await act(async () => root.render(<Harness {...options} script={reuseScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => root.render(<Harness {...options} script={valuesScript} />))
    await act(async () => {
      await latest!.dialog!.onLink(existingLink, {
        kind: 'single_parameter',
        reuseExistingIndex: 1,
        existingExpected: existingLink,
        expectedLocalName: 'users',
        removeLocalSource: false,
      })
    })
    expect(onError).toHaveBeenCalledTimes(5)
    expect(onError).toHaveBeenLastCalledWith('The datasets changed while this was running, so nothing was replaced. Try again.')
    expect(options.replaceScript).toHaveBeenCalledTimes(1)

    // Concurrent change to host parameter with `values` + `resolution = undefined` rejects with CHANGED_MESSAGE.
    const concurrentHostScript: ScriptDefinition = {
      ...reuseScript,
      parameters: [
        { name: 'username', type: 'host', values: ['gen-1'] },
        reuseScript.parameters![1],
      ],
    }
    await act(async () => root.render(<Harness {...options} script={reuseScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => root.render(<Harness {...options} script={concurrentHostScript} />))
    await act(async () => {
      await latest!.dialog!.onLink(linkedDatasetFor({ id: 'pool-other', name: 'Other' }, 'other_pool', ['username']))
    })
    expect(onError).toHaveBeenCalledTimes(6)
    expect(onError).toHaveBeenLastCalledWith('The datasets changed while this was running, so nothing was replaced. Try again.')
    expect(options.replaceScript).toHaveBeenCalledTimes(1)

    // Concurrent change to non-dataset type (`random_number`) rejects with CHANGED_MESSAGE (never inline-values copy).
    const randomScript: ScriptDefinition = {
      ...reuseScript,
      parameters: [
        { name: 'username', type: 'random_number', min: 1, max: 10 },
        reuseScript.parameters![1],
      ],
    }
    await act(async () => root.render(<Harness {...options} script={reuseScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => root.render(<Harness {...options} script={randomScript} />))
    await act(async () => {
      await latest!.dialog!.onLink(existingLink)
    })
    expect(onError).toHaveBeenCalledTimes(7)
    expect(onError).toHaveBeenLastCalledWith('The datasets changed while this was running, so nothing was replaced. Try again.')
    expect(options.replaceScript).toHaveBeenCalledTimes(1)

    // Concurrent addition to existingLink.columns rejects with CHANGED_MESSAGE rather than overwriting.
    const expandedColumnsScript: ScriptDefinition = {
      ...reuseScript,
      data_sources: [
        reuseScript.data_sources![0],
        linkedDatasetFor({ id: 'pool-creds', name: 'Shared credentials' }, 'shared_creds', ['username', 'extra_col']),
      ],
    }
    await act(async () => root.render(<Harness {...options} script={reuseScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => root.render(<Harness {...options} script={expandedColumnsScript} />))
    await act(async () => {
      await latest!.dialog!.onLink(existingLink, {
        kind: 'reuse_existing_all',
        localIndex: 0,
        expected: reuseScript.data_sources![0],
        existingIndex: 1,
        existingExpected: existingLink,
        removeLocalSource: true,
      })
    })
    expect(onError).toHaveBeenCalledTimes(8)
    expect(onError).toHaveBeenLastCalledWith('The datasets changed while this was running, so nothing was replaced. Try again.')
    expect(options.replaceScript).toHaveBeenCalledTimes(1)

    // Renamed parameter at `mode.parameter.index` (`activeParameter === null`) does not show stale column previews.
    const renamedScript: ScriptDefinition = {
      ...reuseScript,
      parameters: [
        { name: 'different_param', type: 'file', data_source: 'users', column: 'username' },
        reuseScript.parameters![1],
      ],
    }
    await act(async () => {
      root.render(
        <LinkDataPoolDialog
          projectId={options.projectId!}
          script={renamedScript}
          mode={{ kind: 'add', parameter: { index: 0, name: 'username' } }}
          onLink={vi.fn()}
          onClose={vi.fn()}
        />,
      )
    })
    await flush()
    await act(async () => { (document.querySelector('input[name$="-pool"]') as HTMLInputElement).click() })
    await flush()
    expect(document.body.textContent).not.toContain('Column mapping')

    // Submitting a rendered LinkDataPoolDialog after a concurrent inline-values edit passes `single_parameter` resolution -> CHANGED_MESSAGE.
    const uiDialogOnError = vi.fn()
    const uiOptions: ScriptDataPoolLinkingOptions = { ...options, onError: uiDialogOnError }
    await act(async () => root.render(<Harness {...uiOptions} script={reuseScript} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    await act(async () => {
      root.render(
        <>
          <Harness {...uiOptions} script={valuesScript} />
          <LinkDataPoolDialog
            projectId={uiOptions.projectId!}
            script={valuesScript}
            mode={latest!.dialog!.mode}
            onLink={latest!.dialog!.onLink}
            onClose={latest!.dialog!.onClose}
          />
        </>,
      )
    })
    await flush()
    await act(async () => { (document.querySelector('input[name$="-pool"]') as HTMLInputElement).click() })
    await flush()
    await act(async () => { button('Link data pool')!.click() })
    await flush()
    expect(uiDialogOnError).toHaveBeenCalledWith('The datasets changed while this was running, so nothing was replaced. Try again.')
  })
})

describe('copying a data pool into the script', () => {
  it('replaces the link with the data pool\'s active rows, read page by page, and refuses one over 8 MB', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const link = linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['email'], 'random')
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: script({ data_sources: [link] }), replaceScript: vi.fn(), onLinked: vi.fn(), onReplaced: vi.fn(), openDataPool: vi.fn(), onError: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    confirmMock.mockResolvedValue(true)
    apiMock.getDataPool
      .mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customers', { columns: ['email'] }), rows: [{ id: 'r1', pool_id: 'pool-1', data: { email: 'a@example.test' } }, { id: 'r2', pool_id: 'pool-1', data: { email: 'skip@example.test' }, status: 'disabled' }], has_more: true, next_cursor: 'c2' })
      .mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customers', { columns: ['email'] }), rows: [{ id: 'r3', pool_id: 'pool-1', data: { email: 'b@example.test' } }], has_more: false })
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenNthCalledWith(1, 'pool-1', { limit: 100, cursor: '' })
    expect(apiMock.getDataPool).toHaveBeenNthCalledWith(2, 'pool-1', { limit: 100, cursor: 'c2' })
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({ data_sources: [{ name: 'users', type: 'csv', strategy: 'random', first_row_header: true, delimiter: ',', inline_data: 'email\r\na@example.test\r\nb@example.test\r\n' }] }), options.script)
    expect(options.onReplaced).toHaveBeenCalledWith(0, expect.objectContaining({ type: 'csv' }), expect.stringContaining('Copied 2 rows'), false)

    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customers'), rows: [{ id: 'big', pool_id: 'pool-1', data: { email: 'x'.repeat(9 * 1024 * 1024) } }], has_more: false })
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(options.onError).toHaveBeenCalledWith(expect.stringContaining('too large to copy into a script'))
  })

  it('states the comma delimiter, so values that contain tabs keep their columns', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const link = linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['email', 'note'])
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: script({ data_sources: [link] }), replaceScript: vi.fn(), onLinked: vi.fn(), onReplaced: vi.fn(), openDataPool: vi.fn(), onError: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    confirmMock.mockResolvedValue(true)
    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customers', { columns: ['email', 'note'] }), rows: [{ id: 'r1', pool_id: 'pool-1', data: { email: 'a\tb', note: 'x\ty\tz' } }], has_more: false })
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(options.onError).not.toHaveBeenCalled()
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({ data_sources: [expect.objectContaining({ type: 'csv', delimiter: ',', first_row_header: true, inline_data: 'email,note\r\na\tb,x\ty\tz\r\n' })] }), options.script)
  })

  it('refuses a data pool with no active rows, keeps rows the controller counts as active, and says to try again on drift', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const link = linkedDatasetFor({ id: 'pool-1', name: '' }, 'users', ['email'])
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: script({ data_sources: [link] }), replaceScript: vi.fn(), onLinked: vi.fn(), openDataPool: vi.fn(), onError: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    confirmMock.mockResolvedValue(true)
    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', ''), rows: [{ id: 'r', pool_id: 'pool-1', data: { email: 'a' }, status: 'Used' }], has_more: false })
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(options.onError).toHaveBeenCalledWith('The data pool has no active rows to copy. Keep the link, or add rows in Test data.')
    expect(options.replaceScript).not.toHaveBeenCalled()

    apiMock.getDataPool.mockRejectedValueOnce(Object.assign(new Error('reload from the first page'), { status: 409 }))
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(options.onError).toHaveBeenCalledWith('The data pool changed while its rows were being read. Try again.')

    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', ''), rows: [{ id: 'r', pool_id: 'pool-1', data: { email: 'a' }, status: 'reserved' }], has_more: false })
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({ data_sources: [expect.objectContaining({ inline_data: 'email,id\r\na,\r\n' })] }), options.script)
  })

  it('refuses a page that says there are more rows but not how to read them', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: script({ data_sources: [link0()] }), replaceScript: vi.fn(), onLinked: vi.fn(), openDataPool: vi.fn(), onError: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    confirmMock.mockResolvedValue(true)
    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customers'), rows: [{ id: 'r', pool_id: 'pool-1', data: { email: 'a' } }], has_more: true })
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(options.replaceScript).not.toHaveBeenCalled()
    expect(options.onError).toHaveBeenCalledWith(expect.stringContaining('did not say how to read its next rows'))
  })

  it('refuses to land a copy over unapplied Source edits, and keeps a strategy changed meanwhile', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    let blocker = ''
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: script({ data_sources: [link0()] }), replaceScript: vi.fn(), onLinked: vi.fn(), onReplaced: vi.fn(), openDataPool: vi.fn(), onError: vi.fn(), editBlocker: () => blocker }
    await act(async () => root.render(<Harness {...options} />))
    confirmMock.mockResolvedValue(true)
    let release: (value: unknown) => void = () => {}
    apiMock.getDataPool.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    blocker = 'Apply or reset your Source changes first.'
    await act(async () => { release({ data_pool: pool('pool-1', 'Customers'), rows: [{ id: 'r', pool_id: 'pool-1', data: { tier: 'gold' } }], has_more: false }) })
    await flush()
    expect(options.replaceScript).not.toHaveBeenCalled()
    expect(options.onError).toHaveBeenCalledWith('The rows of the data pool Customers were not copied: Apply or reset your Source changes first.')

    blocker = ''
    await act(async () => root.render(<Harness {...options} script={script({ data_sources: [{ ...link0(), strategy: 'random' }] })} />))
    apiMock.getDataPool.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await act(async () => root.render(<Harness {...options} script={script({ data_sources: [{ ...link0(), strategy: 'unique' }] })} />))
    await act(async () => { release({ data_pool: pool('pool-1', 'Customers'), rows: [{ id: 'r', pool_id: 'pool-1', data: { tier: 'gold' } }], has_more: false }) })
    await flush()
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({ data_sources: [expect.objectContaining({ type: 'csv', strategy: 'unique' })] }), expect.anything())
    expect(options.onReplaced).toHaveBeenCalledWith(0, expect.anything(), expect.any(String), false)
  })

  it('lets another script copy while one copy finishes, and says the old copy stopped', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', scope: 'script-a', readOnly: false, script: script({ data_sources: [link0()] }), replaceScript: vi.fn(), onLinked: vi.fn(), openDataPool: vi.fn(), onError: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    confirmMock.mockResolvedValue(true)
    let fail: (cause: unknown) => void = () => {}
    apiMock.getDataPool.mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await act(async () => root.render(<Harness {...options} scope="script-b" />))
    expect(latest!.linking!.copyingSource).toBeNull()
    apiMock.getDataPool.mockResolvedValueOnce({ data_pool: pool('pool-1', 'Customers'), rows: [{ id: 'r', pool_id: 'pool-1', data: { tier: 'gold' } }], has_more: false })
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(options.replaceScript).toHaveBeenCalledTimes(1)
    await act(async () => { fail(Object.assign(new Error('drift'), { status: 409 })) })
    await flush()
    // The old copy says only that it stopped, not why its read failed.
    expect(options.onError).toHaveBeenCalledTimes(1)
    expect(options.onError).toHaveBeenCalledWith(expect.stringContaining('stopped: the editor now shows a different script, or this script was saved meanwhile'))
  })

  it('runs one copy at a time', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const link = linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['email'])
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script: script({ data_sources: [link] }), replaceScript: vi.fn(), onLinked: vi.fn(), openDataPool: vi.fn(), onError: vi.fn() }
    await act(async () => root.render(<Harness {...options} />))
    confirmMock.mockResolvedValue(true)
    let release: (value: unknown) => void = () => {}
    apiMock.getDataPool.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(latest!.linking!.copyingSource).toEqual(link)
    await act(async () => { latest!.linking!.onCopyIntoScript!(0) })
    await flush()
    expect(apiMock.getDataPool).toHaveBeenCalledTimes(1)
    await act(async () => { release({ data_pool: pool('pool-1', 'Customers'), rows: [{ id: 'r', pool_id: 'pool-1', data: { email: 'a' } }], has_more: false }) })
    await flush()
    expect(latest!.linking!.copyingSource).toBeNull()
    expect(options.replaceScript).toHaveBeenCalledTimes(1)
  })

  it('treats the statuses the controller skips as inactive', () => {
    expect(['consumed', 'USED', ' disabled ', 'inactive', 'exhausted'].map(status => isActiveDataPoolRow({ status }))).toEqual([false, false, false, false, false])
    expect(['', 'active', 'Active', 'reserved'].map(status => isActiveDataPoolRow({ status }))).toEqual([true, true, true, true])
  })
})

describe('the linked view\'s actions', () => {
  it('offers change and copy, says a link is not saved yet, and names a column no row fills', async () => {
    const linking = { projectId: 'p', onOpenDataPool: vi.fn(), onUpdateLink: vi.fn(), onChangeDataPool: vi.fn(), onCopyIntoScript: vi.fn(), linkNotSaved: () => true }
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers', { columns: ['email', 'tier'] }), rows: [{ id: 'r', pool_id: 'pool-1', data: { email: 'a', tier: '' } }], total: 1 })
    await act(async () => {
      root.render(<LinkedDatasetWorkspace script={script()} index={0} source={linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['email', 'tier'])} linking={linking} onShowParameter={vi.fn()} />)
    })
    await flush()
    expect(document.body.textContent).toContain('This link is not saved yet.')
    expect(document.body.textContent).toContain('No row has a value for tier yet. Runs that read it are blocked until rows are filled in.')
    await act(async () => { button('Change data pool')!.click() })
    expect(linking.onChangeDataPool).toHaveBeenCalledWith(0)
    await act(async () => { button('Copy into this script')!.click() })
    expect(linking.onCopyIntoScript).toHaveBeenCalledWith(0)
    await act(async () => { button('Fill in values')!.click() })
    expect(linking.onOpenDataPool).toHaveBeenCalledWith('pool-1')
  })

  it('shows "Copying rows…" on the dataset being copied, wherever it is in the list now', async () => {
    const copied = linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['email'])
    const other = linkedDatasetFor({ id: 'pool-2', name: 'Orders' }, 'orders', ['id'])
    apiMock.getDataPool.mockImplementation((id: string) => Promise.resolve({ data_pool: pool(id, id === 'pool-1' ? 'Customers' : 'Orders'), rows: [{ id: 'r', pool_id: id, data: { email: 'a', id: '1' } }], total: 1 }))
    const linking = { projectId: 'p', onOpenDataPool: vi.fn(), onCopyIntoScript: vi.fn(), copyingSource: copied }
    // The copied dataset moved to index 1; index 0 is another link.
    await act(async () => { root.render(<LinkedDatasetWorkspace script={script({ data_sources: [other, copied] })} index={0} source={other} linking={linking} onShowParameter={vi.fn()} />) })
    await flush()
    expect(button('Copying rows…')).toBeUndefined()
    expect(button('Copy into this script')!.disabled).toBe(true)
    await act(async () => { root.render(<LinkedDatasetWorkspace script={script({ data_sources: [other, copied] })} index={1} source={copied} linking={linking} onShowParameter={vi.fn()} />) })
    await flush()
    expect(button('Copying rows…')).toBeDefined()
  })
})

describe('renaming a link', () => {
  it('offers Use the new name whatever the rows, and sends only the name', async () => {
    const onUpdateLink = vi.fn(() => true)
    // Archived, and no active row: the rename is still offered.
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers 2026', { archived_at: '2026-11-02T00:00:00Z', columns: ['email'] }), rows: [], total: 0, run_columns: { columns: ['email'], row_columns: [], empty_columns: ['email'], active_rows: 0, scanned_rows: 0, complete: true } })
    await act(async () => {
      root.render(<LinkedDatasetWorkspace script={script()} index={0} source={linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['email'])} linking={{ projectId: 'p', onOpenDataPool: vi.fn(), onUpdateLink }} onShowParameter={vi.fn()} />)
    })
    await flush()
    expect(document.body.textContent).toContain('The data pool is now named Customers 2026.')
    expect(button('Update columns')).toBeUndefined()
    await act(async () => { button('Use the new name')!.click() })
    expect(onUpdateLink).toHaveBeenCalledWith(0, { pool_name: 'Customers 2026' })
  })
})

describe('adding a column for a parameter', () => {
  const link = linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['email'])
  const render = async (linking: Record<string, unknown>, onAdded = vi.fn()) => {
    await act(async () => {
      root.render(<AddDataPoolColumnButton linking={{ projectId: 'p', onOpenDataPool: vi.fn(), ...linking }} source={link} sourceIndex={3} defaultColumn="tier" onAdded={onAdded} />)
    })
    return onAdded
  }

  it('adds the column to the data pool with its concurrency token, updates the link and points the parameter at it', async () => {
    const onUpdateLink = vi.fn(() => true)
    const recordAddedColumn = vi.fn()
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers', { columns: ['email'] }), rows: [], total: 0 })
    apiMock.updateDataPool.mockResolvedValue(pool('pool-1', 'Customers', { columns: ['email', 'tier'] }))
    const onAdded = await render({ manageAccess: 'allowed', onUpdateLink, recordAddedColumn })
    await act(async () => { button('Add a column to this data pool')!.click() })
    await act(async () => { button('Add column')!.click() })
    await flush()
    // A fresh read, with what a run reads of the columns and the current edit token.
    expect(apiMock.getDataPool).toHaveBeenCalledWith('pool-1', { limit: 1, runColumns: true })
    expect(apiMock.updateDataPool).toHaveBeenCalledWith('pool-1', { name: 'Customers', columns: ['email', 'tier'], updated_at: '2026-11-01T00:00:00Z' })
    expect(recordAddedColumn).toHaveBeenCalledWith({ poolId: 'pool-1', poolName: 'Customers', column: 'tier' })
    expect(onUpdateLink).toHaveBeenCalledWith(3, { columns: ['email', 'tier'], pool_name: 'Customers' }, { expected: link, parameter: undefined })
    expect(onAdded).toHaveBeenCalledWith('tier')
  })

  it('says when the data pool changed meanwhile, and when the viewer may not add columns', async () => {
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers', { columns: ['email'] }), rows: [], total: 0 })
    apiMock.updateDataPool.mockRejectedValue(Object.assign(new Error('conflict'), { status: 409 }))
    const onAdded = await render({ manageAccess: 'allowed', onUpdateLink: vi.fn() })
    await act(async () => { button('Add a column to this data pool')!.click() })
    await act(async () => { button('Add column')!.click() })
    await flush()
    expect(document.body.textContent).toContain('This data pool changed while you were adding the column. Try again.')
    expect(onAdded).not.toHaveBeenCalled()

    await act(async () => root.unmount())
    root = createRoot(container)
    await render({ manageAccess: 'denied' })
    expect(button('Add a column to this data pool')!.disabled).toBe(true)
    expect(document.body.textContent).toContain('needs the manage data pools permission')

    await act(async () => root.unmount())
    root = createRoot(container)
    await render({ manageAccess: 'unknown' })
    expect(button('Add a column to this data pool')!.disabled).toBe(true)
    expect(document.body.textContent).not.toContain('needs the manage data pools permission')
  })

  it('reads a column the data pool already has, spelled any way, instead of adding a near-duplicate', async () => {
    const onUpdateLink = vi.fn(() => true)
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers', { columns: ['email', 'Tier'] }), rows: [], total: 0 })
    const onAdded = await render({ manageAccess: 'allowed', onUpdateLink })
    await act(async () => { button('Add a column to this data pool')!.click() })
    await act(async () => { button('Add column')!.click() })
    await flush()
    expect(apiMock.updateDataPool).not.toHaveBeenCalled()
    expect(onUpdateLink).toHaveBeenCalledWith(3, { columns: ['email', 'Tier'], pool_name: 'Customers' }, expect.anything())
    expect(onAdded).toHaveBeenCalledWith('Tier')
    expect(document.body.textContent).toContain('Customers already has the column Tier; the parameter reads it.')
    expect(document.body.textContent).not.toContain('has a value for')
  })

  it('decides on the data pool\'s own columns, not the link\'s saved ones', async () => {
    const onAdded = vi.fn()
    const onUpdateLink = vi.fn(() => true)
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers', { columns: ['id'] }), rows: [], total: 0 })
    apiMock.updateDataPool.mockResolvedValue(pool('pool-1', 'Customers', { columns: ['id', 'email'] }))
    // The saved link still lists email, which the data pool has since dropped.
    await act(async () => {
      root.render(<AddDataPoolColumnButton linking={{ projectId: 'p', onOpenDataPool: vi.fn(), manageAccess: 'allowed', onUpdateLink }} source={linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['Email'])} sourceIndex={0} defaultColumn="email" onAdded={onAdded} />)
    })
    await act(async () => { button('Add a column to this data pool')!.click() })
    expect(button('Add column')!.disabled).toBe(false)
    await act(async () => { button('Add column')!.click() })
    await flush()
    expect(apiMock.updateDataPool).toHaveBeenCalledWith('pool-1', expect.objectContaining({ columns: ['id', 'email'] }))
    expect(onAdded).toHaveBeenCalledWith('email')
  })

  it('updates a saved parameter with the link in one edit, and says so when the datasets changed meanwhile', async () => {
    const onUpdateLink = vi.fn(() => false)
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers', { columns: ['email'] }), rows: [], total: 0 })
    apiMock.updateDataPool.mockResolvedValue(pool('pool-1', 'Customers', { columns: ['email', 'tier'] }))
    await act(async () => {
      root.render(<AddDataPoolColumnButton linking={{ projectId: 'p', onOpenDataPool: vi.fn(), manageAccess: 'allowed', onUpdateLink }} source={link} sourceIndex={3} defaultColumn="tier" parameter={{ index: 2, name: 'tier' }} />)
    })
    await act(async () => { button('Add a column to this data pool')!.click() })
    await act(async () => { button('Add column')!.click() })
    await flush()
    expect(onUpdateLink).toHaveBeenCalledWith(3, { columns: ['email', 'tier'], pool_name: 'Customers' }, { expected: link, parameter: { index: 2, name: 'tier', column: 'tier' } })
    expect(document.body.textContent).toContain('The column tier was added to Customers, but the dataset or the parameter tier changed')
    expect(document.querySelector('[role="dialog"]')).not.toBeNull()
  })

  it('opens as a modal of its own: Escape closes it and nothing else', async () => {
    await render({ manageAccess: 'allowed', onUpdateLink: vi.fn(() => true) })
    await act(async () => { button('Add a column to this data pool')!.click() })
    await flush()
    const dialog = document.querySelector('[role="dialog"]') as HTMLElement
    expect(dialog).not.toBeNull()
    expect(dialog.contains(document.activeElement)).toBe(true)
    await act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(document.querySelector('[role="dialog"]')).toBeNull()
  })

  it('says a column no row fills, from what a run reads, every time the parameter reads it', async () => {
    const linkedColumns = { users: { columns: ['email', 'tier'], poolName: 'Customers', emptyColumns: ['tier'], complete: true } }
    const draw = async (currentColumn: string) => {
      await act(async () => {
        root.render(<AddDataPoolColumnButton linking={{ projectId: 'p', onOpenDataPool: vi.fn(), manageAccess: 'allowed', linkedColumns }} source={link} sourceIndex={3} defaultColumn="tier" currentColumn={currentColumn} />)
      })
    }
    await draw('tier')
    expect(document.body.textContent).toContain('No row has a value for tier yet. Runs that read it are blocked until rows are filled in.')
    expect(button('Fill in values')).toBeDefined()
    await draw('email')
    expect(document.body.textContent).not.toContain('has a value for')
    // Shown again whenever the parameter reads it, not only right after adding it.
    await act(async () => root.unmount())
    root = createRoot(container)
    await draw('tier')
    expect(document.body.textContent).toContain('No row has a value for tier yet.')
  })

  it('refuses to change the data pool while Source edits are waiting', async () => {
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers', { columns: ['email'] }), rows: [], total: 0 })
    await render({ manageAccess: 'allowed', onUpdateLink: vi.fn(() => true), editBlocker: () => 'Apply or reset your Source changes first.' })
    await act(async () => { button('Add a column to this data pool')!.click() })
    await act(async () => { button('Add column')!.click() })
    await flush()
    expect(apiMock.getDataPool).not.toHaveBeenCalled()
    expect(apiMock.updateDataPool).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Apply or reset your Source changes first.')
  })

  it('says it is checking permission, and offers a retry when the check failed', async () => {
    await render({ manageAccess: 'unknown' })
    expect(button('Add a column to this data pool')!.disabled).toBe(true)
    expect(document.body.textContent).toContain('Checking permission…')
    const retryManageAccess = vi.fn()
    await render({ manageAccess: 'failed', retryManageAccess })
    expect(document.body.textContent).toContain('Could not check whether you can add columns.')
    await act(async () => { button('Try again')!.click() })
    expect(retryManageAccess).toHaveBeenCalled()
  })

  it('works under StrictMode: the dialog finishes and updates the script', async () => {
    const onUpdateLink = vi.fn(() => true)
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers', { columns: ['email'] }), rows: [], total: 0 })
    apiMock.updateDataPool.mockResolvedValue(pool('pool-1', 'Customers', { columns: ['email', 'tier'] }))
    await act(async () => {
      root.render(<StrictMode><AddDataPoolColumnButton linking={{ projectId: 'p', onOpenDataPool: vi.fn(), manageAccess: 'allowed', onUpdateLink }} source={link} sourceIndex={3} defaultColumn="tier" /></StrictMode>)
    })
    await act(async () => { button('Add a column to this data pool')!.click() })
    await act(async () => { button('Add column')!.click() })
    await flush()
    expect(onUpdateLink).toHaveBeenCalled()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
  })

  it('points the column field at its problem only while the problem is shown', async () => {
    await render({ manageAccess: 'allowed', onUpdateLink: vi.fn(() => true) })
    await act(async () => { button('Add a column to this data pool')!.click() })
    const input = document.querySelector('[role="dialog"] input') as HTMLInputElement
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
      setter.call(input, '')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const described = input.getAttribute('aria-describedby')
    expect(described).toBeTruthy()
    expect(document.getElementById(described!)?.textContent).toBe('Enter a column name.')
  })

  it('keeps a saved column the read did not reach when it adds one', async () => {
    const onUpdateLink = vi.fn(() => true)
    // A partial scan: email seen, the saved column legacy not reached.
    apiMock.getDataPool.mockResolvedValue({ data_pool: pool('pool-1', 'Customers', { columns: ['email'] }), rows: [], total: 80000, run_columns: { columns: ['email'], row_columns: ['email'], empty_columns: [], active_rows: 50000, scanned_rows: 50000, complete: false } })
    apiMock.updateDataPool.mockResolvedValue(pool('pool-1', 'Customers', { columns: ['email', 'tier'] }))
    await act(async () => {
      root.render(<AddDataPoolColumnButton linking={{ projectId: 'p', onOpenDataPool: vi.fn(), manageAccess: 'allowed', onUpdateLink }} source={linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'users', ['email', 'legacy'])} sourceIndex={0} defaultColumn="tier" />)
    })
    await act(async () => { button('Add a column to this data pool')!.click() })
    await act(async () => { button('Add column')!.click() })
    await flush()
    expect(onUpdateLink).toHaveBeenCalledWith(0, { columns: ['email', 'legacy', 'tier'], pool_name: 'Customers' }, expect.anything())
  })

  it('says why a link with no data pool cannot gain a column', async () => {
    await act(async () => {
      root.render(<AddDataPoolColumnButton linking={{ projectId: 'p', onOpenDataPool: vi.fn(), manageAccess: 'allowed' }} source={{ name: 'users', type: 'data_pool', strategy: 'sequential', first_row_header: false, pool_name: 'Gone' }} sourceIndex={0} defaultColumn="tier" onAdded={vi.fn()} />)
    })
    expect(button('Add a column to this data pool')!.disabled).toBe(true)
    expect(document.body.textContent).toContain('Choose the data pool this dataset links again')
  })
})

describe('linkedSourceLabel', () => {
  it('names the data pool a link reads', () => {
    expect(linkedSourceLabel(linkedDatasetFor({ id: 'p', name: 'Customers' }, 'users', []))).toBe('users (data pool Customers)')
    expect(linkedSourceLabel({ name: 'rows', type: 'csv' })).toBe('rows')
  })
})

describe('Round 12 parameter link safeguards', () => {
  it('normalizes local dataset strategy values when pre-filling LinkDataPoolDialog and offers export on non-in-place removal', async () => {
    const onExportLocalRows = vi.fn()
    const poolRow = pool('pool-shared', 'Shared Creds', { columns: ['username'] })
    const existingLink = linkedDatasetFor({ id: 'pool-shared', name: 'Shared Creds' }, 'shared_creds', ['username'])
    apiMock.listDataPools.mockResolvedValue({ data_pools: [poolRow], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ data_pool: poolRow, rows: [{ id: 'r1', pool_id: 'pool-shared', data: { username: 'alice' } }], total: 1 })

    // Invalid file strategy ('round_robin') defaults to 'sequential' instead of leaking raw string.
    const invalidStrategyScript = script({
      data_sources: [{ name: 'users', type: 'csv', strategy: 'round_robin', inline_data: 'username\nalice\n', columns: ['username'], first_row_header: true }],
      parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' }],
    })
    await act(async () => {
      root.render(
        <LinkDataPoolDialog
          key="invalid-strategy"
          projectId="p1"
          script={invalidStrategyScript}
          mode={{ kind: 'add', parameter: { index: 0, name: 'username' } }}
          onLink={vi.fn()}
          onClose={vi.fn()}
          onExportLocalRows={onExportLocalRows}
        />,
      )
    })
    await flush()
    const strategySelect = document.querySelector('[role="dialog"] select') as HTMLSelectElement
    expect(strategySelect.value).toBe('sequential')

    // Case/whitespace-padded strategy (' RANDOM ') normalizes to 'random'.
    const paddedStrategyScript = script({
      data_sources: [
        { name: 'users', type: 'jsonl', strategy: ' RANDOM ', inline_data: '{"username":"alice"}\n', columns: ['username'], first_row_header: false },
        existingLink,
      ],
      parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' }],
    })
    await act(async () => {
      root.render(
        <LinkDataPoolDialog
          key="padded-strategy"
          projectId="p1"
          script={paddedStrategyScript}
          mode={{ kind: 'add', parameter: { index: 0, name: 'username' } }}
          onLink={vi.fn()}
          onClose={vi.fn()}
          onExportLocalRows={onExportLocalRows}
        />,
      )
    })
    await flush()
    expect((document.querySelector('[role="dialog"] select') as HTMLSelectElement).value).toBe('random')
    // Select the existing pool -> reusesExistingForAll with removeUnusedLocal checked offers export rows.
    const poolRadio = document.querySelector('[role="dialog"] input[type="radio"]') as HTMLInputElement
    await act(async () => { poolRadio.click() })
    await flush()
    const exportBtn = button('Export rows as JSONL')
    expect(exportBtn).not.toBeNull()
    await act(async () => { exportBtn!.click() })
    expect(onExportLocalRows).toHaveBeenCalledWith(0, expect.objectContaining({ name: 'users' }))
  })

  it('omits spurious Same row as claim and includes fallback column notice on replace_local', async () => {
    let latest: ReturnType<typeof useScriptDataPoolLinking> | undefined
    function Harness(props: ScriptDataPoolLinkingOptions) {
      latest = useScriptDataPoolLinking(props)
      return null
    }
    const localSource = { name: 'users', type: 'csv', strategy: 'sequential', inline_data: 'username,secret\nalice,pw\n', columns: ['username', 'secret'], first_row_header: true }
    const startScript = script({
      actions: [{ name: 'Login', type: 'request', method: 'GET', target: '/{{param.username}}/{{param.secret}}' } as ScriptDefinition['actions'][number]],
      data_sources: [localSource],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' },
        { name: 'secret', type: 'file', data_source: 'users', column: 'secret', selection: 'sequential' },
      ],
    })
    const onReplaced = vi.fn()
    const replaceScript = vi.fn()
    const options: ScriptDataPoolLinkingOptions = {
      projectId: 'p1',
      readOnly: false,
      script: startScript,
      replaceScript,
      onLinked: vi.fn(),
      onReplaced,
      openDataPool: vi.fn(),
      onError: vi.fn(),
    }
    await act(async () => root.render(<Harness {...options} />))
    await act(async () => { latest!.linking!.onLinkForParameter!(0) })
    const replacement = linkedDatasetFor({ id: 'pool-1', name: 'Shared' }, 'users', ['username'])
    await act(async () => {
      latest!.dialog!.onLink(replacement, {
        kind: 'replace_local',
        localIndex: 0,
        expected: localSource,
        columnsComplete: true,
        facts: { columns: ['username'], row_columns: ['username'], empty_columns: [], active_rows: 1, scanned_rows: 1, complete: true },
      })
    })
    expect(onReplaced).toHaveBeenCalledTimes(1)
    const notice = onReplaced.mock.calls[0][2] as string
    expect(notice).not.toContain('preserving Same row as settings')
    expect(notice).toContain('Mapped secret to username (column "secret" was not found in users).')
  })
})
