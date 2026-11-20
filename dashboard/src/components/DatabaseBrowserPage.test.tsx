// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import DatabaseBrowserPage from './DatabaseBrowserPage'
import {
  cellText,
  columnLabels,
  groupTablesByDomain,
  parseJsonValue,
  referenceTarget,
  toGridRows,
  type DatabaseCatalog,
  type DatabaseRowsPage,
  type DatabaseTable,
} from './databaseBrowserModel'

const request = vi.hoisted(() => vi.fn())
vi.mock('../hooks/apiClient', () => ({ request }))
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
    expect(request).toHaveBeenCalledTimes(1)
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

    await act(async () => button('Load more')!.click())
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

    await act(async () => button('Load more')!.click())
    await clickTable('beta')
    await act(async () => alphaMore.resolve({ ...pageOf('alpha'), rows: [{ key: 'late', cells: [{ value: 'late' }, { value: 'LATE-ALPHA' }] }] }))
    expect(container.textContent).toContain('BETA-VALUE')
    expect(container.textContent).not.toContain('LATE-ALPHA')
    expect(container.textContent).toContain('1 row loaded')
  })
})

