// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import AccessUsagePanel from './AccessUsagePanel'
import { downloadBlob } from '../utils/fileUtils'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  getAuthUserActivity: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('../utils/fileUtils', () => ({
  downloadBlob: vi.fn(),
}))

const domains = [{ id: 'domain-1', name: 'Payments', created_at: '', updated_at: '' }]
const projects = [{ id: 'project-1', domain_id: 'domain-1', name: 'Checkout', created_at: '', updated_at: '' }]

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

function changeInput(input: HTMLInputElement, value: string) {
  act(() => {
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
    setter?.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

describe('AccessUsagePanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    vi.clearAllMocks()
    vi.mocked(downloadBlob).mockResolvedValue('browser_started')
    apiMock.getAuthUserActivity.mockResolvedValue({
      has_more: false,
      usage: {
        generated_at: '2026-11-20T00:00:00Z',
        totals: { run_count: 3, total_vusers: 300, duration_seconds: 120, vuser_seconds: 12000 },
        by_user: [
          { key: 'alice', run_count: 1, total_vusers: 100, duration_seconds: 30, vuser_seconds: 3000 },
          { key: 'bob', run_count: 2, total_vusers: 200, duration_seconds: 90, vuser_seconds: 9000 },
        ],
      },
      usage_runs: [
        { id: 'run-1', project_id: 'project-1', name: 'Baseline', actor: 'bob', created_at: '2026-11-20T00:00:00Z', status: 'completed' },
      ],
    })
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('renders accessible filter form, date range validation, sortable table regions, EmptyState, and CSV export', async () => {
    await act(async () => {
      root.render(<AccessUsagePanel projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} />)
    })
    await flushPromises()

    const filterForm = container.querySelector<HTMLFormElement>('form.access-table-toolbar[aria-label="Usage filters"]')
    expect(filterForm).not.toBeNull()
    const actorInput = filterForm!.querySelector<HTMLInputElement>('input[placeholder="Subject or unattributed"]')!
    expect(actorInput.getAttribute('autocorrect')).toBe('off')
    expect(actorInput.getAttribute('autocapitalize')).toBe('none')
    expect(actorInput.getAttribute('spellcheck')).toBe('false')

    // Scrollable region attributes and aria-sort omission on inactive columns.
    const regions = Array.from(container.querySelectorAll<HTMLElement>('.access-table-wrap[role="region"]'))
    expect(regions).toHaveLength(2)
    regions.forEach(region => {
      expect(region.getAttribute('tabindex')).toBe('0')
      const captionId = region.getAttribute('aria-labelledby')!
      expect(captionId).toBeTruthy()
      expect(document.getElementById(captionId)?.tagName).toBe('CAPTION')
    })

    const headers = Array.from(regions[0].querySelectorAll<HTMLTableCellElement>('thead th[scope="col"]'))
    expect(headers).toHaveLength(5)
    expect(headers[0].getAttribute('aria-sort')).toBeNull()
    expect(headers[4].getAttribute('aria-sort')).toBe('descending')

    const userSortButton = headers[0].querySelector<HTMLButtonElement>('button')!
    expect(userSortButton.type).toBe('button')
    await act(async () => userSortButton.click())
    expect(headers[0].getAttribute('aria-sort')).toBe('ascending')
    expect(headers[4].getAttribute('aria-sort')).toBeNull()

    // Inverted date window disables Apply usage filters and binds alert error to both date inputs.
    const dateInputs = Array.from(filterForm!.querySelectorAll<HTMLInputElement>('input[type="datetime-local"]'))
    expect(dateInputs[0].getAttribute('aria-invalid')).toBe('false')
    changeInput(dateInputs[0], '2026-11-20T12:00')
    changeInput(dateInputs[1], '2026-11-20T10:00')
    const applyButton = filterForm!.querySelector<HTMLButtonElement>('button[type="submit"]')!
    expect(applyButton.disabled).toBe(true)
    expect(dateInputs[0].getAttribute('aria-invalid')).toBe('true')
    expect(dateInputs[1].getAttribute('aria-invalid')).toBe('true')
    const errId = dateInputs[0].getAttribute('aria-describedby')!
    expect(document.getElementById(errId)?.getAttribute('role')).toBe('alert')

    // Clearing the inverted date re-enables export & filtering cleanly.
    changeInput(dateInputs[1], '')
    expect(applyButton.disabled).toBe(false)
    const exportButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Export usage CSV')!
    await act(async () => exportButton.click())
    expect(downloadBlob).toHaveBeenCalledWith(expect.any(Blob), 'apexload-usage-by-user.csv')
    expect(container.textContent).toContain('Usage export downloaded.')

    // Empty rows render EmptyState.
    apiMock.getAuthUserActivity.mockResolvedValueOnce({
      has_more: false,
      usage: { generated_at: '2026-11-20T00:00:00Z', totals: { run_count: 0, total_vusers: 0, duration_seconds: 0, vuser_seconds: 0 }, by_user: [] },
      usage_runs: [],
    })
    await act(async () => {
      filterForm!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushPromises()
    expect(container.textContent).toContain('No runs match these filters.')
  })
})
