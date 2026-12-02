// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { request } from '../hooks/apiClient'
import type { ObjectActivityEvent, ObjectActivityResponse } from '../types/objectActivity'
import { downloadTextFile } from '../utils/fileUtils'
import ActivityPage from './ActivityPage'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('../hooks/apiClient', () => ({ request: vi.fn() }))
vi.mock('../utils/fileUtils', () => ({ downloadTextFile: vi.fn(async () => true) }))

const SAMPLE_EVENTS: ObjectActivityEvent[] = [
  {
    id: 'evt-1',
    project_id: 'proj-1',
    resource_type: 'script',
    resource_id: 'scr-10',
    resource_name: 'Checkout 10',
    action: 'modify',
    actor_type: 'user',
    actor_subject: 'user:alice',
    actor_display_name: 'Alice',
    initiated_by: 'CI runner',
    status: 'success',
    changed_fields: ['actions', 'config.base_url', 'think_time'],
    created_at: '2026-05-12T10:00:00Z',
  },
  {
    id: 'evt-2',
    project_id: 'proj-1',
    resource_type: 'scenario',
    resource_id: 'scn-2',
    resource_name: 'Checkout 2',
    action: 'archive',
    actor_type: 'service_account',
    actor_subject: 'svc:release-bot',
    actor_display_name: 'Release Bot',
    status: 'failed',
    changed_fields: ['archived_at'],
    created_at: '2026-05-12T12:00:00Z',
  },
  {
    id: 'evt-3',
    project_id: 'proj-1',
    resource_type: 'test',
    resource_id: 'run-9',
    resource_name: 'Smoke Run',
    action: 'delete',
    actor_type: 'user',
    actor_subject: 'user:bob',
    actor_display_name: 'Bob',
    status: 'warning',
    created_at: '2026-05-12T11:00:00Z',
    deleted: true,
  },
]

function responseFor(events: ObjectActivityEvent[], hasMore = false): ObjectActivityResponse {
  return {
    events,
    has_more: hasMore,
    count: events.length,
    limit: 50,
    offset: 0,
  }
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
  })
}

function setInputValue(input: HTMLInputElement, value: string) {
  const proto = Object.getPrototypeOf(input) as HTMLInputElement
  const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('ActivityPage', () => {
  let container: HTMLDivElement
  let root: Root
  const clipboardWriteText = vi.fn(async () => {})

  beforeEach(() => {
    vi.clearAllMocks()
    window.localStorage.clear()
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: clipboardWriteText },
    })
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('prompts for an active project before requesting events', async () => {
    await act(async () => root.render(<ActivityPage projectName="Unselected" />))
    expect(container.textContent).toContain('Select a project to view its activity.')
    expect(request).not.toHaveBeenCalled()
  })

  it('renders single-line sortable rows with compact changes summary and no More overflow menus', async () => {
    vi.mocked(request).mockResolvedValue(responseFor(SAMPLE_EVENTS))

    await act(async () => root.render(<ActivityPage projectId="proj-1" projectName="Storefront" />))
    await flushPromises()

    const tableWrap = container.querySelector('.workspace-table-wrap.activity-events-table-wrap')
    expect(tableWrap).not.toBeNull()
    expect(tableWrap?.getAttribute('role')).toBe('region')
    expect(tableWrap?.getAttribute('tabindex')).toBe('0')

    const table = container.querySelector('table.workspace-data-table.activity-events-table')!
    expect(table.getAttribute('data-table-pagination')).toBe('off')
    expect(table.querySelector('caption')?.textContent).toBe('Object activity history')
    expect(table.querySelector('.ux-row-actions-toggle')).toBeNull()

    const rows = Array.from(table.querySelectorAll('tbody tr'))
    expect(rows).toHaveLength(3)

    // Default sort is Time descending: evt-2 (12:00) -> evt-3 (11:00) -> evt-1 (10:00)
    expect(rows[0].textContent).toContain('Checkout 2')
    expect(rows[0].querySelector('td[aria-label="Actor"]')?.textContent).toBe('svc:release-bot')
    expect(rows[1].textContent).toContain('Smoke Run (deleted)')
    expect(rows[1].querySelector('td[aria-label="Actor"]')?.textContent).toBe('user:bob')
    expect(rows[2].textContent).toContain('Checkout 10')
    expect(rows[2].querySelector('td[aria-label="Actor"]')?.textContent).toBe('user:alice')
    expect(rows[2].textContent).toContain('actions +2')

    // Active objects expose Open link; deleted objects never expose a link.
    const activeLink = rows[0].querySelector<HTMLAnchorElement>('a')
    expect(activeLink?.textContent).toBe('Open')
    expect(activeLink?.getAttribute('href')).toBe('#/tests?view=builder&scenarioId=scn-2&projectId=proj-1')
    expect(rows[1].querySelector('a')).toBeNull()
    expect(rows[1].querySelector('td.workspace-col-actions')?.textContent).toBe('Deleted')
  })

  it('sorts all 7 columns with numeric collator order, aria-sort attributes, and status announcements', async () => {
    vi.mocked(request).mockResolvedValue(responseFor(SAMPLE_EVENTS))

    await act(async () => root.render(<ActivityPage projectId="proj-1" projectName="Storefront" />))
    await flushPromises()

    const headerFor = (label: string) =>
      Array.from(container.querySelectorAll<HTMLTableCellElement>('.activity-events-table thead th'))
        .find(th => th.textContent?.includes(label))!
    const sortButtonFor = (label: string) => headerFor(label).querySelector('button')!
    const rowNames = () =>
      Array.from(container.querySelectorAll('.activity-events-table tbody tr .workspace-row-primary'))
        .map(btn => btn.textContent?.trim())

    expect(headerFor('Time').getAttribute('aria-sort')).toBe('descending')
    await act(async () => { sortButtonFor('Time').click() })
    expect(headerFor('Time').getAttribute('aria-sort')).toBe('ascending')
    expect(rowNames()).toEqual(['Checkout 10', 'Smoke Run (deleted)', 'Checkout 2'])
    expect(container.querySelector('[role="status"].sr-only')?.textContent).toBe('Sorted by Time, ascending, 3 events')

    // Numeric collator places Checkout 2 before Checkout 10.
    await act(async () => { sortButtonFor('Object').click() })
    expect(headerFor('Object').getAttribute('aria-sort')).toBe('ascending')
    expect(headerFor('Time').getAttribute('aria-sort')).toBeNull()
    expect(rowNames()).toEqual(['Checkout 2', 'Checkout 10', 'Smoke Run (deleted)'])

    await act(async () => { sortButtonFor('Object').click() })
    expect(headerFor('Object').getAttribute('aria-sort')).toBe('descending')
    expect(rowNames()).toEqual(['Smoke Run (deleted)', 'Checkout 10', 'Checkout 2'])

    await act(async () => { sortButtonFor('Type').click() })
    expect(headerFor('Type').getAttribute('aria-sort')).toBe('ascending')
    expect(rowNames()).toEqual(['Smoke Run (deleted)', 'Checkout 2', 'Checkout 10'])

    await act(async () => { sortButtonFor('Action').click() })
    expect(headerFor('Action').getAttribute('aria-sort')).toBe('ascending')
    expect(rowNames()).toEqual(['Checkout 2', 'Smoke Run (deleted)', 'Checkout 10'])

    await act(async () => { sortButtonFor('Actor').click() })
    expect(headerFor('Actor').getAttribute('aria-sort')).toBe('ascending')
    // Actor sorts by User ID: svc:release-bot -> user:alice -> user:bob.
    expect(rowNames()).toEqual(['Checkout 2', 'Checkout 10', 'Smoke Run (deleted)'])

    await act(async () => { sortButtonFor('Outcome').click() })
    expect(headerFor('Outcome').getAttribute('aria-sort')).toBe('ascending')
    expect(rowNames()).toEqual(['Checkout 2', 'Checkout 10', 'Smoke Run (deleted)'])

    await act(async () => { sortButtonFor('Changes').click() })
    expect(headerFor('Changes').getAttribute('aria-sort')).toBe('ascending')
    // events without changed_fields sort after populated ones ascending
    expect(rowNames()).toEqual(['Checkout 10', 'Checkout 2', 'Smoke Run (deleted)'])
  })

  it('opens full event metadata, changed fields, copy buttons, and quick filters in the Details rail', async () => {
    vi.mocked(request).mockResolvedValue(responseFor(SAMPLE_EVENTS))

    await act(async () => root.render(<ActivityPage projectId="proj-1" projectName="Storefront" />))
    await flushPromises()

    const rail = container.querySelector('[data-testid="activity-right-rail"]') as HTMLElement
    expect(rail.textContent).toContain('Select an activity event to inspect')

    // Click Checkout 10 row (currently third row under default Time desc)
    const rows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.activity-events-table tbody tr'))
    await act(async () => { rows[2].click() })
    await flushPromises()

    expect(rows[2].classList.contains('is-inspected')).toBe(true)
    expect(rail.textContent).toContain('Checkout 10')
    expect(rail.textContent).toContain('Alice (user:alice)')
    expect(rail.textContent).toContain('CI runner')
    expect(rail.textContent).toContain('Storefront')
    expect(rail.textContent).toContain('scr-10')
    expect(rail.textContent).toContain('evt-1')
    expect(rail.textContent).toContain('3 recorded fields')
    expect(rail.querySelector('.activity-changed-fields-list')?.textContent).toContain('config.base_url')

    const openLink = rail.querySelector<HTMLAnchorElement>('a')
    expect(openLink?.textContent).toBe('Open script')
    expect(openLink?.getAttribute('href')).toBe('#/scripts?mode=edit&scriptId=scr-10&projectId=proj-1')

    const copyIdButton = Array.from(rail.querySelectorAll('button')).find(btn => btn.textContent === 'Copy ID')!
    await act(async () => { copyIdButton.click() })
    expect(clipboardWriteText).toHaveBeenCalledWith('scr-10')
    expect(copyIdButton.textContent).toBe('Copied')

    // Filter by object triggers a scoped API fetch and updates input value
    const filterByObject = Array.from(rail.querySelectorAll('button')).find(btn => btn.textContent === 'Filter by object')!
    await act(async () => { filterByObject.click() })
    await flushPromises()
    expect(vi.mocked(request).mock.calls.slice(-1)[0]?.[0]).toBe(
      '/projects/proj-1/activity?limit=50&offset=0&q=Checkout+10&resource_type=script',
    )

    // Select deleted Smoke Run row and verify deleted notice + Filter by actor
    const freshRows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.activity-events-table tbody tr'))
    await act(async () => { freshRows[1].click() })
    await flushPromises()
    expect(rail.textContent).toContain('This object was deleted')
    expect(rail.querySelector('a')).toBeNull()
    expect(rail.textContent).toContain('No field diff recorded')

    const filterByActor = Array.from(rail.querySelectorAll('button')).find(btn => btn.textContent === 'Filter by actor')!
    await act(async () => { filterByActor.click() })
    await flushPromises()
    expect(vi.mocked(request).mock.calls.slice(-1)[0]?.[0]).toBe(
      '/projects/proj-1/activity?limit=50&offset=0&actor_subject=user%3Abob',
    )

    // Close details clears selection
    const freshAfterActorRows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.activity-events-table tbody tr'))
    await act(async () => { freshAfterActorRows[0].click() })
    const closeButton = Array.from(rail.querySelectorAll('button')).find(btn => btn.textContent === 'Close details')!
    await act(async () => { closeButton.click() })
    expect(rail.textContent).toContain('Select an activity event to inspect')
  })

  it('switches contextual help on header/filter interaction and supports rail collapse + filter folding', async () => {
    vi.mocked(request).mockResolvedValue(responseFor(SAMPLE_EVENTS))

    await act(async () => root.render(<ActivityPage projectId="proj-1" projectName="Storefront" />))
    await flushPromises()

    const filterFields = container.querySelector<HTMLElement>('.ux-library-filter-fields')!
    expect(filterFields.hidden).toBe(true)

    const filtersToggle = container.querySelector<HTMLButtonElement>('.ux-library-filters-toggle')!
    await act(async () => { filtersToggle.click() })
    expect(filterFields.hidden).toBe(false)

    // Invalid date range disables Apply filters and surfaces alert
    const afterInput = container.querySelector<HTMLInputElement>('label[data-help-topic="filter-after"] input')!
    const beforeInput = container.querySelector<HTMLInputElement>('label[data-help-topic="filter-before"] input')!
    await act(async () => {
      setInputValue(afterInput, '2026-05-15T10:00')
      setInputValue(beforeInput, '2026-05-14T10:00')
    })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('The end date must follow the start date.')
    const applyButton = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Apply filters')!
    expect(applyButton.disabled).toBe(true)

    const resetButton = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Reset filters')!
    await act(async () => { resetButton.click() })
    await flushPromises()
    expect(container.querySelector('[role="alert"]')).toBeNull()

    // Contextual help responds to filter/column help targets
    const rail = container.querySelector('[data-testid="activity-right-rail"]')!
    const helpTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent === 'Contextual help')!
    await act(async () => { helpTab.click() })
    expect(rail.textContent).toContain('Audit changes across project assets')

    const actorInput = container.querySelector<HTMLInputElement>('label[data-help-topic="filter-actor"] input')!
    await act(async () => {
      actorInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.textContent).toContain('Actor identity')

    const actorColumnHeader = container.querySelector<HTMLButtonElement>('th[data-help-topic="col-actor"] button')!
    await act(async () => {
      actorColumnHeader.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.textContent).toContain('Actor user ID')

    const showOverview = Array.from(rail.querySelectorAll('button')).find(btn => btn.textContent === 'Show overview guide')!
    await act(async () => { showOverview.click() })
    expect(rail.textContent).toContain('Audit changes across project assets')

    // Collapse & restore rail
    const collapseButton = rail.querySelector<HTMLButtonElement>('button[aria-label*="Collapse"]')!
    await act(async () => { collapseButton.click() })
    expect(container.querySelector('[data-testid="activity-right-rail"]')).toBeNull()
    const restoreButton = container.querySelector<HTMLButtonElement>('.settings-right-rail-restore')!
    await act(async () => { restoreButton.click() })
    expect(container.querySelector('[data-testid="activity-right-rail"]')).not.toBeNull()
  })

  it('exports sorted activity events as formula-safe CSV', async () => {
    vi.mocked(downloadTextFile).mockClear()
    const formulaEvent: ObjectActivityEvent = {
      ...SAMPLE_EVENTS[0],
      id: 'evt-formula',
      resource_name: '=HYPERLINK("https://example.com")',
    }
    vi.mocked(request).mockResolvedValue(responseFor([formulaEvent, SAMPLE_EVENTS[1]]))

    await act(async () => root.render(<ActivityPage projectId="proj-1" projectName="Storefront" />))
    await flushPromises()

    const exportButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(
      btn => btn.textContent?.trim() === 'Export CSV',
    )
    expect(exportButton).not.toBeUndefined()
    expect(exportButton!.disabled).toBe(false)

    await act(async () => { exportButton!.click() })
    await flushPromises()

    expect(downloadTextFile).toHaveBeenCalledTimes(1)
    const [csvText, filename, mimeType] = vi.mocked(downloadTextFile).mock.calls[0]
    expect(filename).toBe('activity-proj-1.csv')
    expect(mimeType).toBe('text/csv;charset=utf-8')
    expect(csvText).toContain('"Time","Object","Type","Action","Actor","Outcome","Changes"')
    expect(csvText).toContain('"\'=HYPERLINK(""https://example.com"")"')
  })

  it('accumulates older events on scroll and resets when filters change', async () => {
    const olderEvent: ObjectActivityEvent = {
      ...SAMPLE_EVENTS[0],
      id: 'evt-older',
      resource_name: 'Older Script',
      created_at: '2026-05-11T10:00:00Z',
    }
    vi.mocked(request)
      .mockResolvedValueOnce(responseFor(SAMPLE_EVENTS, true))
      .mockResolvedValueOnce(responseFor([SAMPLE_EVENTS[2], olderEvent], false))
      .mockResolvedValueOnce(responseFor([SAMPLE_EVENTS[0]], false))

    await act(async () => root.render(<ActivityPage projectId="proj-1" projectName="Storefront" />))
    await flushPromises()

    expect(container.textContent).toContain('Showing 3 events · scroll for older')
    const scrollEl = container.querySelector('.activity-events-table-wrap') as HTMLDivElement
    Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })
    scrollEl.scrollTop = 900
    await act(async () => {
      scrollEl.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await flushPromises()

    expect(vi.mocked(request).mock.calls[1]?.[0]).toBe('/projects/proj-1/activity?limit=50&offset=3')
    expect(container.querySelectorAll('.activity-events-table tbody tr')).toHaveLength(4)
    expect(container.textContent).toContain('Showing all 4 events')

    const searchInput = container.querySelector<HTMLInputElement>('.activity-search-field input')!
    await act(async () => {
      setInputValue(searchInput, 'Checkout')
    })
    const applyButton = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Apply filters')!
    await act(async () => { applyButton.click() })
    await flushPromises()

    expect(vi.mocked(request).mock.calls[2]?.[0]).toBe('/projects/proj-1/activity?limit=50&offset=0&q=Checkout')
    expect(container.querySelectorAll('.activity-events-table tbody tr')).toHaveLength(1)
    expect(container.textContent).toContain('Showing all 1 event')
  })
})
