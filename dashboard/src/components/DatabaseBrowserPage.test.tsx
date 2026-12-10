// @vitest-environment jsdom
import React, { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import DatabaseBrowserPage from './DatabaseBrowserPage'
import {
  cellText,
  columnLabels,
  databaseExportErrorMessage,
  databaseExportFilename,
  groupTablesByDomain,
  orderDrift,
  parseJsonValue,
  referenceTarget,
  toGridRows,
  type DatabaseCatalog,
  type DatabaseRowsPage,
  type DatabaseTable,
} from './databaseBrowserModel'

const { request, apiFetch, downloadBlob } = vi.hoisted(() => ({ request: vi.fn(), apiFetch: vi.fn(), downloadBlob: vi.fn() }))
// The real ApiError and Content-Disposition parser, so messages and file
// names are the ones users see; only the network and the save are faked.
vi.mock('../hooks/apiClient', async importOriginal => ({ ...await importOriginal<typeof import('../hooks/apiClient')>(), request, apiFetch }))
vi.mock('../utils/fileUtils', async importOriginal => ({ ...await importOriginal<typeof import('../utils/fileUtils')>(), downloadBlob }))
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const tests: DatabaseTable = {
  name: 'tests', domain: 'Runs & results', primary_key: ['id'], paging: 'key',
  columns: [
    { name: 'id', type: 'TEXT', class: 'visible', filterable: true },
    { name: 'scenario_id', type: 'TEXT', class: 'visible', filterable: true, references: { table: 'scenarios', column: 'id', declared: true } },
    { name: 'continuity_checkpoint_json', type: 'TEXT', class: 'redacted' },
    { name: 'goal_config_json', type: 'TEXT', class: 'visible' },
  ],
}
const scenarios: DatabaseTable = {
  name: 'scenarios', domain: 'Scenarios & test data', primary_key: ['id'], paging: 'key',
  columns: [{ name: 'id', type: 'TEXT', class: 'visible', filterable: true }, { name: 'name', type: 'TEXT', class: 'visible' }],
}
const catalog: DatabaseCatalog = { backend: 'sqlite', tables: [tests, scenarios] }
const testsPage = (cursor?: string): DatabaseRowsPage => ({
  table: 'tests', columns: ['id', 'scenario_id', 'continuity_checkpoint_json', 'goal_config_json'],
  rows: [{
    key: cursor ? 'k2' : 'k1',
    cells: [{ value: cursor ? 'run-2' : 'run-1' }, { value: 'scn-1' }, { redacted: true, bytes: 2048 }, { value: '{"vusers":5}' }],
  }],
  has_more: !cursor, next_cursor: cursor ? undefined : 'c1',
})

describe('databaseBrowserModel', () => {
  it('describes withheld, binary, long and NULL cells', () => {
    expect(cellText({ null: true })).toBeUndefined()
    expect(cellText({ redacted: true, bytes: 412 })).toBe('hidden · 412 B')
    expect(cellText({ binary: true, bytes: 4096 })).toBe('binary · 4.0 KB')
    expect(cellText({ value: 'abc', truncated: true, bytes: 9000 })).toBe('abc…')
    expect(cellText({ value: '' })).toBe('')
    const rows = toGridRows({ columns: ['a', 'b'], rows: [{ key: 'k', cells: [{ null: true }, { value: 'x' }] }] })
    expect(rows).toEqual([{ id: 'k', values: { b: 'x' } }])
    expect(columnLabels(tests)).toEqual({ continuity_checkpoint_json: 'continuity_checkpoint_json (hidden)' })
  })

  it('names export files and explains failed exports', () => {
    expect(databaseExportFilename('tests', new Date('2026-11-20T23:30:00Z'))).toBe('apexload-tests-2026-11-20.csv')
    expect(databaseExportFilename('../"x', new Date('2026-11-20T00:00:00Z'))).toBe('apexload-x-2026-11-20.csv')
    expect(databaseExportErrorMessage(413, 'the export has more than 50,000 rows; filter the table to narrow it'))
      .toBe('Too large to export: the export has more than 50,000 rows; filter the table to narrow it.')
    expect(databaseExportErrorMessage(413)).toBe('Too large to export: filter the table to narrow it.')
    expect(databaseExportErrorMessage(429, 'busy')).toMatch(/^Another database browser query is running/)
    expect(databaseExportErrorMessage(503, 'the audit trail is unavailable, so nothing was exported'))
      .toBe('The export was stopped: the audit trail is unavailable, so nothing was exported.')
    expect(databaseExportErrorMessage(503)).toMatch(/could not complete the export/)
    expect(databaseExportErrorMessage(404, 'no such table')).toBe('The export failed: no such table.')
  })

  it('groups and searches tables, parses JSON and resolves references', () => {
    expect(groupTablesByDomain(catalog.tables).map(group => group.domain)).toEqual(['Runs & results', 'Scenarios & test data'])
    expect(groupTablesByDomain(catalog.tables, 'scen').flatMap(group => group.tables.map(table => table.name))).toEqual(['scenarios'])
    expect(parseJsonValue('{"a":1}')).toEqual({ a: 1 })
    expect(parseJsonValue('plain')).toBeUndefined()
    expect(parseJsonValue('{broken')).toBeUndefined()
    expect(referenceTarget(tests, 'scenario_id', { value: 'scn-1' }, catalog.tables)).toEqual({ table: 'scenarios', filterColumn: 'id', filterValue: 'scn-1' })
    expect(referenceTarget(tests, 'scenario_id', { value: 'scn', truncated: true }, catalog.tables)).toBeUndefined()
    expect(referenceTarget(tests, 'scenario_id', { value: 'scn-1' }, [tests])).toBeUndefined()
    expect(referenceTarget(tests, 'id', { value: 'run-1' }, catalog.tables)).toBeUndefined()
  })
})

describe('DatabaseBrowserPage', () => {
  let container: HTMLElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    request.mockReset()
    apiFetch.mockReset()
    downloadBlob.mockReset()
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })
  const button = (text: string) => [...container.querySelectorAll('button')].find(item => item.textContent?.trim() === text)

  it('asks nothing of the controller for a non-administrator', async () => {
    await act(async () => root.render(<DatabaseBrowserPage canManage={false} />))
    expect(container.textContent).toContain('Only system administrators')
    expect(request).not.toHaveBeenCalled()
  })

  it('shows why the browser is off', async () => {
    request.mockResolvedValue({ enabled: false, disabled_reason: 'Set APEXLOAD_DB_BROWSER_ENABLED=true.', read_only: true, max_page_size: 200, timeout_seconds: 3 })
    await act(async () => root.render(<DatabaseBrowserPage canManage />))
    expect(container.textContent).toContain('Set APEXLOAD_DB_BROWSER_ENABLED=true.')
    expect(container.querySelector('[aria-label="Schema status"]')).toBeNull()
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('shows schema drift, missing first, even with the browser off', async () => {
    request.mockResolvedValue({
      enabled: false, disabled_reason: 'The database browser is off.', read_only: true, max_page_size: 200, timeout_seconds: 3,
      drift: [
        { kind: 'table', table: 'stray_probe', problem: 'unexpected' },
        { kind: 'index', table: 'tests', name: 'idx_tests_status_start_time', problem: 'missing', detail: '(status, start_time DESC) [index]', repairable: true },
      ],
    })
    await act(async () => root.render(<DatabaseBrowserPage canManage />))
    const status = container.querySelector('[aria-label="Schema status"]')!
    expect(status.querySelector('summary')!.textContent).toBe("2 differences from this build's schema (1 repairable)")
    expect(status.textContent).toContain('APEXLOAD_SCHEMA_REPAIR=1')
    const items = [...status.querySelectorAll('li')].map(item => item.textContent)
    expect(items[0]).toContain('missing index tests.idx_tests_status_start_time (repairable)')
    expect(items[1]).toContain('unexpected table stray_probe')
  })

  it('lists long drift in pages', async () => {
    const drift = Array.from({ length: 60 }, (_, index) => ({ kind: 'column', table: 't', name: `c${index}`, problem: 'unexpected' }))
    request.mockResolvedValue({ enabled: false, read_only: true, max_page_size: 200, timeout_seconds: 3, drift })
    await act(async () => root.render(<DatabaseBrowserPage canManage />))
    expect(container.querySelectorAll('[aria-label="Schema status"] li')).toHaveLength(50)
    expect(container.textContent).toContain('These need a fix by hand.')
    await act(async () => button('10 more')!.click())
    expect(container.querySelectorAll('[aria-label="Schema status"] li')).toHaveLength(60)
  })

  it('says when drift was checked, and words a comparison that could not run on its own', async () => {
    request.mockResolvedValue({
      enabled: false, read_only: true, max_page_size: 200, timeout_seconds: 3, drift_checked_at: '2026-11-23T10:00:00Z',
      drift: [{ kind: 'catalog', problem: 'unverified', detail: 'no golden catalog: missing' }],
    })
    await act(async () => root.render(<DatabaseBrowserPage canManage />))
    const status = container.querySelector('[aria-label="Schema status"]')!
    expect(status.textContent).toContain("The schema could not be compared with this build's: no golden catalog: missing.")
    expect(status.textContent).toContain('Checked when this controller started')
    expect(status.textContent).not.toContain('difference')
    expect(status.textContent).not.toContain('fix by hand')
  })

  it('says a check did not run even when other differences are listed', async () => {
    request.mockResolvedValue({
      enabled: false, read_only: true, max_page_size: 200, timeout_seconds: 3,
      drift: [
        { kind: 'tracking', problem: 'unverified', detail: 'the revision-tracking checks could not run: timeout' },
        { kind: 'index', table: 'tests', name: 'idx_x', problem: 'missing' },
      ],
    })
    await act(async () => root.render(<DatabaseBrowserPage canManage />))
    const status = container.querySelector('[aria-label="Schema status"]')!
    expect(status.textContent).toContain('Part of the schema could not be checked, so the list below may be incomplete: the revision-tracking checks could not run: timeout.')
    expect(status.querySelector('summary')!.textContent).toContain("1 difference from this build's schema")
    expect(status.querySelectorAll('li')).toHaveLength(1)
  })

  it('orders drift by what to restore first', () => {
    const ordered = orderDrift([
      { kind: 'catalog', problem: 'unverified' },
      { kind: 'table', table: 'a', problem: 'unexpected' },
      { kind: 'column', table: 'b', name: 'x', problem: 'changed' },
      { kind: 'index', table: 'c', name: 'i', problem: 'missing' },
    ])
    expect(ordered.map(item => item.problem)).toEqual(['missing', 'changed', 'unexpected', 'unverified'])
  })

  it('pages a table, shows a row and follows a reference', async () => {
    request.mockImplementation(async (path: string) => {
      if (path === '/system/database/capabilities') return { enabled: true, read_only: true, backend: 'sqlite', schema_version: 92, max_page_size: 200, timeout_seconds: 3 }
      if (path === '/system/database/tables') return catalog
      if (path.startsWith('/system/database/tables/tests/rows/')) {
        return { table: 'tests', columns: testsPage().columns, row: testsPage().rows[0] }
      }
      if (path.startsWith('/system/database/tables/tests/rows')) return testsPage(new URL(path, 'http://x').searchParams.get('cursor') ?? undefined)
      if (path.startsWith('/system/database/tables/scenarios/rows')) {
        return { table: 'scenarios', columns: ['id', 'name'], rows: [{ key: 's1', cells: [{ value: 'scn-1' }, { value: 'Checkout' }] }], has_more: false }
      }
      throw new Error(`unexpected ${path}`)
    })
    await act(async () => root.render(<DatabaseBrowserPage canManage initialTable="tests" />))
    expect(container.textContent).toContain('schema version 92')
    expect(container.textContent).toContain('run-1')
    expect(container.textContent).toContain('hidden · 2.0 KB')
    expect(container.textContent).toContain('continuity_checkpoint_json (hidden)')

    const scrollEl = container.querySelector('.data-grid-scroll') as HTMLDivElement
    Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })
    scrollEl.scrollTop = 900
    await act(async () => { scrollEl.dispatchEvent(new Event('scroll', { bubbles: true })) })
    expect(request).toHaveBeenCalledWith('/system/database/tables/tests/rows?cursor=c1&limit=50')
    expect(container.textContent).toContain('run-2')
    expect(container.textContent).toContain('2 rows loaded')
    expect(button('Load more')).toBeUndefined()

    await act(async () => (container.querySelector('button[aria-label="Show row 1"]') as HTMLButtonElement).click())
    expect(request).toHaveBeenCalledWith('/system/database/tables/tests/rows/k1')
    const details = container.querySelector('section[aria-label="Row details"]')!
    expect(details.textContent).toContain('vusers')

    await act(async () => button('Open in scenarios')!.click())
    expect(request).toHaveBeenCalledWith('/system/database/tables/scenarios/rows?limit=50&filter_column=id&filter_value=scn-1')
    expect(container.textContent).toContain('Checkout')
    expect(container.querySelector('section[aria-label="Row details"]')).toBeNull()
  })

  const deferred = <T,>() => {
    let resolve!: (value: T) => void
    const promise = new Promise<T>(done => { resolve = done })
    return { promise, resolve }
  }
  const alphaBeta: DatabaseCatalog = {
    backend: 'sqlite',
    tables: ['alpha', 'beta'].map(name => ({
      name, domain: 'D', primary_key: ['id'], paging: 'key' as const,
      columns: [{ name: 'id', type: 'TEXT', class: 'visible' as const, filterable: true }, { name: 'v', type: 'TEXT', class: 'visible' as const }],
    })),
  }
  const pageOf = (table: string) => ({ table, columns: ['id', 'v'], rows: [{ key: `${table}-k`, cells: [{ value: `${table}-id` }, { value: `${table.toUpperCase()}-VALUE` }] }], has_more: false })
  const enabledCaps = { enabled: true, read_only: true, backend: 'sqlite', max_page_size: 200, timeout_seconds: 3 }
  const clickTable = async (name: string) => {
    await act(async () => [...container.querySelectorAll('.database-browser-domain button')].find(item => item.firstChild?.textContent === name)!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
  }

  it('never shows a row or a late detail from the table it left', async () => {
    const betaRows = deferred<ReturnType<typeof pageOf>>()
    const alphaDetail = deferred<unknown>()
    request.mockImplementation(async (path: string) => {
      if (path === '/system/database/capabilities') return enabledCaps
      if (path === '/system/database/tables') return alphaBeta
      if (path.startsWith('/system/database/tables/alpha/rows/')) return alphaDetail.promise
      if (path.startsWith('/system/database/tables/alpha/rows')) return pageOf('alpha')
      if (path.startsWith('/system/database/tables/beta/rows')) return betaRows.promise
      throw new Error(`unexpected ${path}`)
    })
    const onTableChange = vi.fn()
    await act(async () => root.render(<DatabaseBrowserPage canManage initialTable="alpha" onTableChange={onTableChange} />))
    expect(container.textContent).toContain('ALPHA-VALUE')
    await act(async () => (container.querySelector('button[aria-label="Show row 1"]') as HTMLButtonElement).click())
    await clickTable('beta')
    expect(onTableChange).toHaveBeenCalledWith('beta')
    // While beta's page loads, alpha's rows are gone and cannot be opened.
    expect(container.textContent).not.toContain('ALPHA-VALUE')
    expect(container.querySelector('button[aria-label="Show row 1"]')).toBeNull()
    // Alpha's row answers late; it must not appear under beta.
    await act(async () => alphaDetail.resolve({ table: 'alpha', columns: ['id', 'v'], row: pageOf('alpha').rows[0] }))
    expect(container.querySelector('section[aria-label="Row details"]')).toBeNull()
    await act(async () => betaRows.resolve(pageOf('beta')))
    expect(container.textContent).toContain('BETA-VALUE')
  })

  it('keeps an unapplied filter when the order changes and follows the address', async () => {
    request.mockImplementation(async (path: string) => {
      if (path === '/system/database/capabilities') return enabledCaps
      if (path === '/system/database/tables') return alphaBeta
      if (path.startsWith('/system/database/tables/alpha/rows')) return pageOf('alpha')
      if (path.startsWith('/system/database/tables/beta/rows')) return pageOf('beta')
      throw new Error(`unexpected ${path}`)
    })
    await act(async () => root.render(<DatabaseBrowserPage canManage initialTable="alpha" />))
    const select = container.querySelector('form select') as HTMLSelectElement
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(select, 'id')
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => (container.querySelector('form input[type="checkbox"]') as HTMLInputElement).click())
    expect((container.querySelector('form select') as HTMLSelectElement).value).toBe('id')
    expect(request).toHaveBeenCalledWith('/system/database/tables/alpha/rows?limit=50&order=desc')

    await act(async () => root.render(<DatabaseBrowserPage canManage initialTable="beta" />))
    expect(container.textContent).toContain('BETA-VALUE')
    expect(request.mock.calls.filter(([path]) => path === '/system/database/tables')).toHaveLength(1)
  })

  it('moves focus to an opened row and back to the table on close, and drops a superseded Load more', async () => {
    const alphaMore = deferred<ReturnType<typeof pageOf>>()
    request.mockImplementation(async (path: string) => {
      if (path === '/system/database/capabilities') return enabledCaps
      if (path === '/system/database/tables') return alphaBeta
      if (path.startsWith('/system/database/tables/alpha/rows/')) return { table: 'alpha', columns: ['id', 'v'], row: pageOf('alpha').rows[0] }
      if (path.startsWith('/system/database/tables/alpha/rows?cursor=')) return alphaMore.promise
      if (path.startsWith('/system/database/tables/alpha/rows')) return { ...pageOf('alpha'), has_more: true, next_cursor: 'c1' }
      if (path.startsWith('/system/database/tables/beta/rows')) return pageOf('beta')
      throw new Error(`unexpected ${path}`)
    })
    await act(async () => root.render(<DatabaseBrowserPage canManage initialTable="alpha" />))
    await act(async () => (container.querySelector('button[aria-label="Show row 1"]') as HTMLButtonElement).click())
    expect(document.activeElement?.textContent).toBe('Row details')
    await act(async () => button('Close')!.click())
    expect(document.activeElement?.textContent).toBe('alpha')

    const scrollEl = container.querySelector('.data-grid-scroll') as HTMLDivElement
    Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })
    scrollEl.scrollTop = 900
    await act(async () => { scrollEl.dispatchEvent(new Event('scroll', { bubbles: true })) })
    await clickTable('beta')
    await act(async () => alphaMore.resolve({ ...pageOf('alpha'), rows: [{ key: 'late', cells: [{ value: 'late' }, { value: 'LATE-ALPHA' }] }] }))
    expect(container.textContent).toContain('BETA-VALUE')
    expect(container.textContent).not.toContain('LATE-ALPHA')
    expect(container.textContent).toContain('1 row loaded')
  })

  it('exports the applied view and reports what happened', async () => {
    request.mockImplementation(async (path: string) => {
      if (path === '/system/database/capabilities') return enabledCaps
      if (path === '/system/database/tables') return alphaBeta
      if (path.startsWith('/system/database/tables/alpha/rows')) return pageOf('alpha')
      throw new Error(`unexpected ${path}`)
    })
    const pending = deferred<Response>()
    apiFetch.mockReturnValueOnce(pending.promise)
    downloadBlob.mockResolvedValue('browser_started')
    await act(async () => root.render(<DatabaseBrowserPage canManage initialTable="alpha" />))
    await act(async () => (container.querySelector('form input[type="checkbox"]') as HTMLInputElement).click())
    // An unapplied filter draft is not exported; the view on screen is.
    const select = container.querySelector('form select') as HTMLSelectElement
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(select, 'id')
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => button('Export CSV')!.click())
    expect(apiFetch).toHaveBeenCalledWith('/system/database/tables/alpha/export.csv?order=desc', expect.objectContaining({ cache: 'no-store' }))
    // The running button keeps focus: it is marked, not disabled.
    expect(button('Exporting…')?.getAttribute('aria-disabled')).toBe('true')
    expect(button('Exporting…')?.disabled).toBe(false)
    await act(async () => pending.resolve(new Response('id,v\nalpha-id,ALPHA-VALUE\n', {
      status: 200, headers: { 'Content-Type': 'text/csv', 'Content-Disposition': 'attachment; filename="apexload-alpha-2026-11-20.csv"' },
    })))
    expect(downloadBlob).toHaveBeenCalledWith(expect.objectContaining({ type: 'text/csv' }), 'apexload-alpha-2026-11-20.csv')
    await expect(downloadBlob.mock.calls[0][0].text()).resolves.toBe('id,v\nalpha-id,ALPHA-VALUE\n')
    expect(container.textContent).toContain('Export downloaded.')
    expect(button('Export CSV')?.getAttribute('aria-disabled')).toBe('false')

    apiFetch.mockResolvedValueOnce(new Response(JSON.stringify({ error: 'the export is larger than 15 MiB; filter the table to narrow it', code: 'database_export_too_large' }), {
      status: 413, headers: { 'Content-Type': 'application/json' },
    }))
    await act(async () => button('Export CSV')!.click())
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Too large to export: the export is larger than 15 MiB; filter the table to narrow it.')
    expect(downloadBlob).toHaveBeenCalledTimes(1)
    expect(container.textContent).not.toContain('Export downloaded.')
  })

  it('keeps the page from competing with its own export and reports every outcome', async () => {
    request.mockImplementation(async (path: string) => {
      if (path === '/system/database/capabilities') return enabledCaps
      if (path === '/system/database/tables') return alphaBeta
      if (path.startsWith('/system/database/tables/alpha/rows')) return pageOf('alpha')
      if (path.startsWith('/system/database/tables/beta/rows')) return pageOf('beta')
      throw new Error(`unexpected ${path}`)
    })
    const pending = deferred<Response>()
    apiFetch.mockReturnValueOnce(pending.promise)
    await act(async () => root.render(<DatabaseBrowserPage canManage initialTable="alpha" />))
    await act(async () => button('Export CSV')!.click())
    // The export holds the controller's browse slot: nothing else may ask for rows.
    const tableButtons = [...container.querySelectorAll<HTMLButtonElement>('.database-browser-domain button')]
    expect(tableButtons.every(item => item.disabled)).toBe(true)
    expect(button('Apply')?.disabled).toBe(true)
    expect((container.querySelector('button[aria-label="Show row 1"]') as HTMLButtonElement).disabled).toBe(true)
    expect((container.querySelector('form input[type="checkbox"]') as HTMLInputElement).disabled).toBe(true)
    expect(button('Exporting…')?.getAttribute('aria-busy')).toBe('true')
    // Without a readable Content-Disposition the file is named like the controller names it.
    downloadBlob.mockResolvedValueOnce('cancelled')
    await act(async () => pending.resolve(new Response('id\n', { status: 200 })))
    expect(downloadBlob).toHaveBeenCalledWith(expect.objectContaining({ size: 3 }), expect.stringMatching(/^apexload-alpha-\d{4}-\d{2}-\d{2}\.csv$/))
    await expect(downloadBlob.mock.calls[0][0].text()).resolves.toBe('id\n')
    expect(container.querySelector('[role="status"]')?.textContent).toBe('')
    expect(tableButtons.every(item => !item.disabled)).toBe(true)
    // An address change during an export waits until it ends.
    const slow = deferred<Response>()
    apiFetch.mockReturnValueOnce(slow.promise)
    downloadBlob.mockResolvedValueOnce('browser_started')
    await act(async () => button('Export CSV')!.click())
    await act(async () => root.render(<DatabaseBrowserPage canManage initialTable="beta" />))
    expect(request.mock.calls.some(([path]) => String(path).startsWith('/system/database/tables/beta/rows'))).toBe(false)
    await act(async () => slow.resolve(new Response('id\n', { status: 200 })))
    expect(request).toHaveBeenCalledWith('/system/database/tables/beta/rows?limit=50')
    await clickTable('alpha')

    // A failure that is not JSON still reads as a sentence, with the request's reference.
    apiFetch.mockResolvedValueOnce(new Response('upstream gateway timeout', { status: 503, headers: { 'X-Request-ID': 'req-42' } }))
    await act(async () => button('Export CSV')!.click())
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('The controller could not complete the export. Try again in a moment. (ref req-42)')
    apiFetch.mockResolvedValueOnce(new Response(JSON.stringify({ error: 'another database browser query is running; try again in a moment' }), { status: 429 }))
    await act(async () => button('Export CSV')!.click())
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Another database browser query is running. Try the export again in a moment.')
    // A failed save is reported, and the result stays with its table.
    apiFetch.mockResolvedValueOnce(new Response('id\n', { status: 200 }))
    downloadBlob.mockRejectedValueOnce(new Error('The native save bridge is unavailable in the desktop application.'))
    await act(async () => button('Export CSV')!.click())
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('The native save bridge is unavailable in the desktop application.')
    await clickTable('beta')
    expect(container.querySelector('[role="alert"]')).toBeNull()
    await clickTable('alpha')
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('The native save bridge is unavailable in the desktop application.')
  })

  it('calls onDetailOpen once per row open without re-triggering on export and focuses Row details when revealed', async () => {
    request.mockImplementation(async (path: string) => {
      if (path === '/system/database/capabilities') return enabledCaps
      if (path === '/system/database/tables') return alphaBeta
      if (path.startsWith('/system/database/tables/alpha/rows/')) return { table: 'alpha', columns: ['id', 'v'], row: pageOf('alpha').rows[0] }
      if (path.startsWith('/system/database/tables/alpha/rows')) return pageOf('alpha')
      throw new Error(`unexpected ${path}`)
    })
    const pendingExport = deferred<Response>()
    apiFetch.mockReturnValueOnce(pendingExport.promise)

    const onDetailOpen = vi.fn()
    let latestSlot: React.ReactNode = null
    let revealPanel!: () => void
    function Host() {
      const [slot, setSlot] = React.useState<React.ReactNode>(null)
      const [hidden, setHidden] = React.useState(true)
      latestSlot = slot
      revealPanel = () => setHidden(false)
      return (
        <div>
          <DatabaseBrowserPage
            canManage
            initialTable="alpha"
            onDetailSlotChange={setSlot}
            onDetailOpen={() => {
              onDetailOpen()
              revealPanel()
            }}
          />
          <div data-testid="detail-host" hidden={hidden}>{slot}</div>
        </div>
      )
    }

    await act(async () => root.render(<Host />))
    await act(async () => (container.querySelector('button[aria-label="Show row 1"]') as HTMLButtonElement).click())
    expect(onDetailOpen).toHaveBeenCalledTimes(1)
    expect(latestSlot).not.toBeNull()

    await act(async () => new Promise<void>(resolve => { requestAnimationFrame(() => resolve()) }))
    expect(document.activeElement).toBe(container.querySelector('[data-testid="detail-host"] h4'))

    // Export toggles exporting and re-renders openDetailNode, but must NOT re-trigger onDetailOpen.
    await act(async () => button('Export CSV')!.click())
    expect(onDetailOpen).toHaveBeenCalledTimes(1)
    await act(async () => pendingExport.resolve(new Response('id\n', { status: 200 })))
    expect(onDetailOpen).toHaveBeenCalledTimes(1)
  })
})
