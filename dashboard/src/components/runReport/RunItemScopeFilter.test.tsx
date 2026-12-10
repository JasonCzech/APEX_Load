// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RunItemScopeFilter from './RunItemScopeFilter'
import type { FilterCatalogItem } from './runReportScopeModel'

const ITEMS: FilterCatalogItem[] = [
  {
    name: 'InquireCollectionData',
    displayName: 'InquireCollectionData',
    origin: 'script',
    count: 900,
    errors: 10,
    errorPct: 1.11,
    avgMs: 120,
    p95Ms: 240,
    slaStatus: 'fail',
    groups: ['2611+ICD+T3'],
    hasTimelineSeries: true,
  },
  {
    name: 'InquireDispatchWorkOrderList',
    displayName: 'InquireDispatchWorkOrderList',
    origin: 'script',
    count: 1000,
    errors: 0,
    errorPct: 0,
    avgMs: 85,
    p95Ms: 165,
    slaStatus: 'pass',
    groups: ['2611+IDWOL'],
    hasTimelineSeries: true,
  },
  {
    name: 'SubmitOrder',
    displayName: 'SubmitOrder',
    origin: 'script',
    count: 250,
    errors: 5,
    errorPct: 2.0,
    avgMs: 310,
    p95Ms: 620,
    slaStatus: 'fail',
    groups: ['2611+ORDERS'],
    hasTimelineSeries: true,
  },
  {
    name: 'ICD_POST_https_csi_perf_t3_test_att_com_38443_Services_co',
    displayName: 'POST Services_co',
    origin: 'automatic_request',
    count: 900,
    errors: 0,
    errorPct: 0,
    avgMs: 70,
    p95Ms: 135,
    slaStatus: 'pass',
    groups: ['2611+ICD+T3'],
    hasTimelineSeries: false,
  },
]

function setNativeValue(input: HTMLInputElement, value: string) {
  const proto = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
  proto?.set?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

function setSelectValue(select: HTMLSelectElement, value: string) {
  const proto = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')
  proto?.set?.call(select, value)
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('RunItemScopeFilter', () => {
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
  })

  it('renders a compact 3-row sidebar window without inline checkboxes and supports inline removal & reset', async () => {
    const onChange = vi.fn()
    await act(async () => {
      root.render(
        <RunItemScopeFilter
          items={ITEMS}
          selectedNames={[]}
          population="transaction"
          onChange={onChange}
        />,
      )
    })

    expect(container.querySelector('[data-testid="run-item-scope-filter"]')).not.toBeNull()
    expect(container.querySelectorAll('input[type="checkbox"]')).toHaveLength(0)
    expect(container.querySelectorAll('input[type="search"]')).toHaveLength(0)

    const sidebarWindow = container.querySelector('[data-testid="run-item-sidebar-window"]')!
    expect(sidebarWindow.querySelectorAll('[role="listitem"]')).toHaveLength(4)
    expect(container.textContent).toContain('3 visible · scroll for all 4')
    expect(container.querySelector('[data-testid="open-item-scope-dialog"]')?.textContent).toBe('Select transactions…')

    await act(async () => {
      root.render(
        <RunItemScopeFilter
          items={ITEMS}
          selectedNames={['InquireCollectionData', 'SubmitOrder']}
          population="transaction"
          onChange={onChange}
        />,
      )
    })

    expect(container.textContent).toContain('2 of 4')
    expect(container.querySelector('[data-testid="open-item-scope-dialog"]')?.textContent).toBe('Filter & sort (2)…')
    expect(sidebarWindow.querySelectorAll('[role="listitem"]')).toHaveLength(2)

    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Remove SubmitOrder"]')!.click()
    })
    expect(onChange).toHaveBeenCalledWith(['InquireCollectionData'])

    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Show all (4)')!.click()
    })
    expect(onChange).toHaveBeenCalledWith([])
  })

  it('opens a popup dialog with search, group, facet filters, sorting, and Cancel/Apply semantics', async () => {
    const onChange = vi.fn()
    await act(async () => {
      root.render(
        <RunItemScopeFilter
          items={ITEMS}
          selectedNames={['InquireCollectionData']}
          population="transaction"
          onChange={onChange}
        />,
      )
    })

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="open-item-scope-dialog"]')!.click()
    })

    const dialog = document.body.querySelector<HTMLElement>('[data-testid="run-item-scope-dialog"]')!
    expect(dialog).not.toBeNull()

    const rowNames = () =>
      Array.from(dialog.querySelectorAll<HTMLElement>('tbody .run-item-dialog-name-main > span:not(.run-filter-item-dot):not(.run-item-dialog-origin-pill)'))
        .map(el => el.textContent?.trim())

    expect(rowNames()).toEqual(['InquireCollectionData', 'InquireDispatchWorkOrderList', 'SubmitOrder', 'POST Services_co'])

    // Sort by P95 (ms) descending (default numeric sort direction)
    const p95SortBtn = Array.from(dialog.querySelectorAll<HTMLButtonElement>('.run-item-dialog-th-sort'))
      .find(btn => btn.textContent?.includes('P95 (ms)'))!
    await act(async () => { p95SortBtn.click() })
    expect(p95SortBtn.closest('th')?.getAttribute('aria-sort')).toBe('descending')
    expect(rowNames()).toEqual(['SubmitOrder', 'InquireCollectionData', 'InquireDispatchWorkOrderList', 'POST Services_co'])

    // Toggle P95 (ms) ascending
    await act(async () => { p95SortBtn.click() })
    expect(p95SortBtn.closest('th')?.getAttribute('aria-sort')).toBe('ascending')
    expect(rowNames()[0]).toBe('POST Services_co')

    // Filter by Failed / breached facet
    const failedChip = Array.from(dialog.querySelectorAll<HTMLButtonElement>('.run-filter-preset-chip'))
      .find(btn => btn.textContent === 'Failed / breached (2)')!
    await act(async () => { failedChip.click() })
    expect(rowNames()).toEqual(['InquireCollectionData', 'SubmitOrder'])

    // Reset facet to All and filter by Scenario group
    const allChip = Array.from(dialog.querySelectorAll<HTMLButtonElement>('.run-filter-preset-chip'))
      .find(btn => btn.textContent === 'All (4)')!
    await act(async () => { allChip.click() })

    const groupSelect = dialog.querySelector<HTMLSelectElement>('select[aria-label="Filter by scenario group"]')!
    await act(async () => { setSelectValue(groupSelect, '2611+ICD+T3') })
    expect(rowNames()).toEqual(['POST Services_co', 'InquireCollectionData'])

    // Search narrows further, Cancel discards draft changes
    const searchInput = dialog.querySelector<HTMLInputElement>('input[type="search"]')!
    await act(async () => { setNativeValue(searchInput, 'services') })
    expect(rowNames()).toEqual(['POST Services_co'])

    const selectVisible = Array.from(dialog.querySelectorAll<HTMLButtonElement>('button'))
      .find(btn => btn.textContent === 'Select visible (1)')!
    await act(async () => { selectVisible.click() })

    const cancelBtn = Array.from(dialog.querySelectorAll<HTMLButtonElement>('button'))
      .find(btn => btn.textContent === 'Cancel')!
    await act(async () => { cancelBtn.click() })
    expect(document.body.querySelector('[data-testid="run-item-scope-dialog"]')).toBeNull()
    expect(onChange).not.toHaveBeenCalled()

    // Reopen, toggle InquireDispatchWorkOrderList, and click Apply selection
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="open-item-scope-dialog"]')!.click()
    })
    const reopened = document.body.querySelector<HTMLElement>('[data-testid="run-item-scope-dialog"]')!
    const idwolCheckbox = reopened.querySelector<HTMLInputElement>('input[aria-label="Select InquireDispatchWorkOrderList"]')!
    await act(async () => { idwolCheckbox.click() })

    await act(async () => {
      reopened.querySelector<HTMLButtonElement>('[data-testid="apply-item-scope-dialog"]')!.click()
    })
    expect(document.body.querySelector('[data-testid="run-item-scope-dialog"]')).toBeNull()
    expect(onChange).toHaveBeenCalledWith(['InquireCollectionData', 'InquireDispatchWorkOrderList'])
  })
})
