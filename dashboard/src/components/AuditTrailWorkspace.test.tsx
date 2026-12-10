// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import AuditTrailWorkspace from './AuditTrailWorkspace'
import { downloadBlob } from '../utils/fileUtils'
import type { DashboardAuditEvent, Domain, Project } from '../types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  getAuthUserActivity: vi.fn(),
  downloadAuthUserActivity: vi.fn(),
  listAuthAuditEvents: vi.fn(),
  downloadAuthAuditEvents: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('../utils/fileUtils', () => ({
  downloadBlob: vi.fn(),
}))

const domains: Domain[] = [
  { id: 'domain-1', name: 'Payments', created_at: '', updated_at: '' },
  { id: 'domain-2', name: 'Search', created_at: '', updated_at: '' },
]

const projects: Project[] = [
  { id: 'project-1', domain_id: 'domain-1', name: 'Checkout', created_at: '', updated_at: '' },
  { id: 'project-2', domain_id: 'domain-2', name: 'Catalog', created_at: '', updated_at: '' },
]

function makeEvent(overrides: Partial<DashboardAuditEvent> = {}): DashboardAuditEvent {
  return {
    id: 'evt-1',
    action: 'auth.user.update',
    actor_type: 'user',
    actor_subject: 'alice',
    actor_display_name: 'Alice',
    resource_type: 'user',
    resource_id: 'u-1',
    domain_id: 'domain-1',
    project_id: 'project-1',
    status: 'success',
    details: { role: 'editor' },
    created_at: '2026-05-16T12:00:00Z',
    ...overrides,
  }
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

async function setControlValue(control: HTMLInputElement | HTMLSelectElement, value: string) {
  const prototype = control instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  await act(async () => {
    setter?.call(control, value)
    control.dispatchEvent(new Event(control instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
    if (!(control instanceof HTMLSelectElement)) {
      control.dispatchEvent(new Event('change', { bubbles: true }))
    }
  })
}

function findButton(container: HTMLElement, label: string): HTMLButtonElement | undefined {
  return Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === label) as HTMLButtonElement | undefined
}

describe('AuditTrailWorkspace', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    vi.clearAllMocks()
    vi.mocked(downloadBlob).mockResolvedValue('saved')
    apiMock.getAuthUserActivity.mockResolvedValue({
      events: [makeEvent()],
      has_more: false,
      usage: { by_user: [], by_domain: [] },
    })
    apiMock.listAuthAuditEvents.mockResolvedValue({
      events: [makeEvent()],
      count: 1,
    })
    apiMock.downloadAuthUserActivity.mockResolvedValue(new Blob(['id,action\n'], { type: 'text/csv' }))
    apiMock.downloadAuthAuditEvents.mockResolvedValue(new Blob(['id,action\n'], { type: 'text/csv' }))
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('defers server queries until form submit and resets both draft and applied filters on Clear filters', async () => {
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="user-activity"
          canQuery={true}
          projects={projects}
          domains={domains}
        />,
      )
    })
    await flushPromises()

    expect(apiMock.getAuthUserActivity).toHaveBeenCalledTimes(1)
    const clearButtonBefore = findButton(container, 'Clear filters')
    expect(clearButtonBefore?.disabled).toBe(true)

    const userInput = container.querySelector<HTMLInputElement>('input[name="actor_subject"]')!
    const actorTypeSelect = container.querySelector<HTMLSelectElement>('select[name="actor_type"]')!
    expect(Array.from(actorTypeSelect.options).find(opt => opt.value === 'service_account')?.textContent).toBe('Service account')
    expect(container.querySelector('form[aria-label="Audit event filters"]')?.getAttribute('data-setting-field')).toBe('access.events.filters')
    const domainSelect = container.querySelector<HTMLSelectElement>('select[name="domain_id"]')!
    const projectSelect = container.querySelector<HTMLSelectElement>('select[name="project_id"]')!
    const actionInput = container.querySelector<HTMLInputElement>('input[name="action"]')!
    const statusSelect = container.querySelector<HTMLSelectElement>('select[name="status"]')!
    const afterInput = container.querySelector<HTMLInputElement>('input[name="created_after"]')!
    const beforeInput = container.querySelector<HTMLInputElement>('input[name="created_before"]')!

    await setControlValue(userInput, 'bob')
    await setControlValue(actorTypeSelect, 'service_account')
    await setControlValue(domainSelect, 'domain-1')
    await setControlValue(projectSelect, 'project-1')
    await setControlValue(actionInput, 'auth.user.create')
    await setControlValue(statusSelect, 'failure')
    await setControlValue(afterInput, '2026-05-15T10:00')
    await setControlValue(beforeInput, '2026-05-16T10:00')

    // Typing/changing filter controls never triggers extra queries before explicit submit.
    expect(apiMock.getAuthUserActivity).toHaveBeenCalledTimes(1)
    expect(findButton(container, 'Clear filters')?.disabled).toBe(false)

    await act(async () => {
      findButton(container, 'Apply filters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.getAuthUserActivity).toHaveBeenCalledTimes(2)
    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(
      expect.objectContaining({
        actor_subject: 'bob',
        actor_type: 'service_account',
        domain_id: 'domain-1',
        project_id: 'project-1',
        action: 'auth.user.create',
        status: 'failure',
        created_after: new Date('2026-05-15T10:00').toISOString(),
        created_before: new Date('2026-05-16T10:00').toISOString(),
        offset: 0,
      }),
    )

    // Enter / form submit also submits filters cleanly.
    await setControlValue(actionInput, 'auth.user.delete')
    expect(apiMock.getAuthUserActivity).toHaveBeenCalledTimes(2)
    await act(async () => {
      container.querySelector('form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushPromises()
    expect(apiMock.getAuthUserActivity).toHaveBeenCalledTimes(3)
    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(expect.objectContaining({ action: 'auth.user.delete' }))

    // Clear filters resets draft inputs, applied filters, and reloads once.
    await act(async () => {
      findButton(container, 'Clear filters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.getAuthUserActivity).toHaveBeenCalledTimes(4)
    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(
      expect.objectContaining({
        actor_subject: undefined,
        actor_type: undefined,
        domain_id: undefined,
        project_id: undefined,
        action: undefined,
        status: undefined,
        created_after: undefined,
      }),
    )
    expect(userInput.value).toBe('')
    expect(actorTypeSelect.value).toBe('')
    expect(domainSelect.value).toBe('')
    expect(projectSelect.value).toBe('')
    expect(actionInput.value).toBe('')
    expect(statusSelect.value).toBe('')
    expect(afterInput.value).toBe('')
    expect(beforeInput.value).toBe('')
    expect(findButton(container, 'Clear filters')?.disabled).toBe(true)
  })

  it('supports actor_type filter and capped 1,000-row export in audit-events mode vs all=true in user-activity mode', async () => {
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="user-activity"
          canQuery={true}
          canExportAll={true}
          projects={projects}
          domains={domains}
          initialSnapshot="2026-05-16T14:00:00.000Z"
        />,
      )
    })
    await flushPromises()

    await setControlValue(container.querySelector<HTMLSelectElement>('select[name="actor_type"]')!, 'dev_mode')
    await act(async () => {
      findButton(container, 'Apply filters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(expect.objectContaining({ actor_type: 'dev_mode' }))
    const exportAllButton = findButton(container, 'Export all matching events CSV')
    expect(exportAllButton).toBeTruthy()
    await act(async () => {
      exportAllButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.downloadAuthUserActivity).toHaveBeenCalledWith(
      expect.objectContaining({
        actor_type: 'dev_mode',
        all: 'true',
        created_before: expect.any(String),
        limit: 1000,
      }),
    )
    expect(downloadBlob).toHaveBeenCalledWith(expect.any(Blob), expect.stringMatching(/^apexload-user-activity-/))

    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="audit-events"
          canQuery={true}
          canExportAll={false}
          projects={projects}
          domains={domains}
        />,
      )
    })
    await flushPromises()

    for (const actorType of ['user', 'service_account', 'system', 'anonymous', 'dev_mode']) {
      await setControlValue(container.querySelector<HTMLSelectElement>('select[name="actor_type"]')!, actorType)
      await act(async () => {
        findButton(container, 'Apply filters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      await flushPromises()
      expect(apiMock.listAuthAuditEvents).toHaveBeenLastCalledWith(expect.objectContaining({ actor_type: actorType, limit: 20 }))
    }

    const exportAuditButton = findButton(container, 'Export matching events CSV')
    expect(exportAuditButton).toBeTruthy()
    await act(async () => {
      exportAuditButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.downloadAuthAuditEvents).toHaveBeenCalledWith(
      expect.objectContaining({
        actor_type: 'dev_mode',
        limit: 1000,
      }),
    )
    expect(downloadBlob).toHaveBeenLastCalledWith(expect.any(Blob), expect.stringMatching(/^apexload-audit-events-/))
  })

  it('validates inverted From/Until date range inline and blocks apply and export', async () => {
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="audit-events"
          canQuery={true}
          projects={projects}
          domains={domains}
        />,
      )
    })
    await flushPromises()
    expect(apiMock.listAuthAuditEvents).toHaveBeenCalledTimes(1)

    const afterInput = container.querySelector<HTMLInputElement>('input[name="created_after"]')!
    const beforeInput = container.querySelector<HTMLInputElement>('input[name="created_before"]')!
    await setControlValue(afterInput, '2026-05-16T14:00')
    await setControlValue(beforeInput, '2026-05-16T12:00')

    const alert = container.querySelector('.audit-trail-date-error[role="alert"]')
    expect(alert?.textContent).toBeTruthy()
    expect(afterInput.getAttribute('aria-invalid')).toBe('true')
    expect(beforeInput.getAttribute('aria-invalid')).toBe('true')
    expect(findButton(container, 'Apply filters')?.disabled).toBe(true)
    expect(findButton(container, 'Export matching events CSV')?.disabled).toBe(true)

    await act(async () => {
      container.querySelector('form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushPromises()
    expect(apiMock.listAuthAuditEvents).toHaveBeenCalledTimes(1)
    expect(apiMock.downloadAuthAuditEvents).not.toHaveBeenCalled()
  })

  it('filters loaded rows client-side, sorts all 7 columns with Intl.Collator, loads older batches, and distinguishes selection initiators', async () => {
    const batch = [
      makeEvent({
        id: 'evt-a',
        created_at: '2026-05-16T10:00:00Z',
        actor_display_name: 'Actor 2',
        action: 'auth.login',
        resource_type: 'session',
        resource_id: 's-2',
        domain_id: 'domain-2',
        project_id: 'project-2',
        status: 'failure',
        details: { note: 'Beta 10' },
      }),
      makeEvent({
        id: 'evt-b',
        created_at: '2026-05-16T12:00:00Z',
        actor_display_name: 'Actor 10',
        action: 'auth.user.create',
        resource_type: 'user',
        resource_id: 'u-1',
        domain_id: 'domain-1',
        project_id: 'project-1',
        status: 'success',
        details: { note: 'Alpha 2' },
      }),
    ]
    const olderBatch = Array.from({ length: 50 }, (_, index) =>
      makeEvent({
        id: index === 0 ? 'evt-a' : `evt-older-${index}`,
        actor_display_name: `Older ${index}`,
        created_at: new Date(Date.UTC(2026, 4, 15, 0, 59 - index)).toISOString(),
      }),
    )
    apiMock.getAuthUserActivity
      .mockResolvedValueOnce({ events: batch, has_more: true })
      .mockResolvedValueOnce({ events: olderBatch, has_more: false })

    const onSelectEvent = vi.fn()
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="user-activity"
          canQuery={true}
          projects={projects}
          domains={domains}
          autoSelectFirst={true}
          onSelectEvent={onSelectEvent}
        />,
      )
    })
    await flushPromises()

    expect(onSelectEvent).toHaveBeenCalledWith(expect.objectContaining({ id: 'evt-a' }), { userInitiated: false })

    // Client Table search filters without issuing any API requests.
    const tableSearch = container.querySelector<HTMLInputElement>('input[name="table_search"]')!
    await setControlValue(tableSearch, 'Actor 10')
    expect(container.querySelectorAll('.access-table-wrap tbody tr')).toHaveLength(1)
    expect(apiMock.getAuthUserActivity).toHaveBeenCalledTimes(1)

    await setControlValue(tableSearch, '')
    expect(container.querySelectorAll('.access-table-wrap tbody tr')).toHaveLength(2)

    // Test all 7 column SortHeader buttons + live announcement + numeric Intl.Collator ordering.
    const liveStatus = container.querySelector('span[role="status"]')
    const rowFirstActors = () => Array.from(container.querySelectorAll('.access-table-wrap tbody tr td:nth-child(2)')).map(td => td.textContent)
    for (const label of ['Actor', 'Action', 'Resource', 'Scope', 'Status', 'Details', 'Time']) {
      const sortBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('thead th button')).find(btn => btn.textContent?.includes(label))
      expect(sortBtn).toBeTruthy()
      await act(async () => {
        sortBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      expect(liveStatus?.textContent).toContain(`Sorted by ${label}`)
      if (label === 'Actor') {
        expect(rowFirstActors()[0]).toContain('Actor 2')
        expect(rowFirstActors()[1]).toContain('Actor 10')
      }
    }

    // User click emits { userInitiated: true }.
    const actorButton = container.querySelector<HTMLButtonElement>('.access-table-wrap tbody tr button.access-row-primary')!
    await act(async () => {
      actorButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onSelectEvent).toHaveBeenLastCalledWith(expect.any(Object), { userInitiated: true })

    // Scrolling near bottom loads older events and appends deduplicated rows using offset: events.length (2).
    expect(container.querySelector('.access-load-older')?.textContent).toBe('Showing 2 matching events · scroll for older')
    const tableWrap = container.querySelector('.access-table-wrap') as HTMLDivElement
    Object.defineProperty(tableWrap, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(tableWrap, 'clientHeight', { configurable: true, value: 200 })
    tableWrap.scrollTop = 900
    await act(async () => {
      tableWrap.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 2, limit: 50 }))
    // evt-a was already loaded, so 2 + 49 new unique rows = 51.
    expect(container.querySelectorAll('.access-table-wrap tbody tr')).toHaveLength(51)
    expect(container.querySelector('.access-load-older')?.textContent).toBe('All 51 matching events loaded')
  })

  it('renders Restricted notice when canQuery=false without heading, prevents double Load older clicks, enforces audit-events export cap, and labels retry cleanly', async () => {
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="audit-events"
          canQuery={false}
          projects={projects}
          domains={domains}
        />,
      )
    })
    await flushPromises()

    expect(container.querySelector('.access-status-badge.warning')?.textContent).toBe('Restricted')
    expect(container.querySelectorAll('[role="search"]')).toHaveLength(1)
    expect(container.querySelector('[role="search"]')?.getAttribute('aria-label')).toBe('Filter loaded events')
    expect(apiMock.listAuthAuditEvents).not.toHaveBeenCalled()

    // Even if canExportAll is mistakenly passed true in audit-events mode, export stays on /auth/audit-events/export (1,000 cap).
    const firstBatch = Array.from({ length: 20 }, (_, index) =>
      makeEvent({ id: `audit-batch-${index}`, created_at: new Date(Date.UTC(2026, 4, 16, 1, 59 - index)).toISOString() }),
    )
    let resolveOlder!: (value: { events: DashboardAuditEvent[]; count: number }) => void
    apiMock.listAuthAuditEvents
      .mockRejectedValueOnce(new Error('audit unavailable'))
      .mockResolvedValueOnce({ events: firstBatch, count: 20 })
      .mockImplementationOnce(() => new Promise(resolve => { resolveOlder = resolve }))

    const onAuditStateChange = vi.fn()
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="audit-events"
          canQuery={true}
          canExportAll={true}
          projects={projects}
          domains={domains}
          onStateChange={onAuditStateChange}
        />,
      )
    })
    await flushPromises()

    expect(onAuditStateChange).toHaveBeenLastCalledWith(expect.objectContaining({ loadFailed: true, loading: false, count: 0 }))
    const retryButton = findButton(container, 'Retry audit history')
    expect(retryButton).toBeTruthy()
    await act(async () => {
      retryButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(onAuditStateChange).toHaveBeenLastCalledWith(expect.objectContaining({ loadFailed: false, loading: false, count: 20 }))

    expect(container.querySelector('.access-query-summary')?.textContent).toContain('CSV export includes up to 1,000 matching events.')
    const exportBtn = findButton(container, 'Export matching events CSV')
    expect(exportBtn).toBeTruthy()
    await act(async () => {
      exportBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.downloadAuthUserActivity).not.toHaveBeenCalled()
    expect(apiMock.downloadAuthAuditEvents).toHaveBeenCalledTimes(1)

    // Synchronous double-scroll before state commits must only issue one offset request.
    const auditTableWrap = container.querySelector('.access-table-wrap') as HTMLDivElement
    Object.defineProperty(auditTableWrap, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(auditTableWrap, 'clientHeight', { configurable: true, value: 200 })
    auditTableWrap.scrollTop = 900
    await act(async () => {
      auditTableWrap.dispatchEvent(new Event('scroll', { bubbles: true }))
      auditTableWrap.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(apiMock.listAuthAuditEvents).toHaveBeenCalledTimes(3)
    await act(async () => {
      resolveOlder({ events: [makeEvent({ id: 'audit-older-1' })], count: 1 })
    })
    await flushPromises()
    expect(container.querySelectorAll('.access-table-wrap tbody tr')).toHaveLength(21)
    expect(container.querySelector('form[aria-label="Audit event filters"]')?.getAttribute('data-setting-field')).toBe('access.governance.audit')

    // mode="user-activity" with canExportAll={false} still calls downloadAuthUserActivity without all=true.
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="user-activity"
          canQuery={true}
          canExportAll={false}
          projects={projects}
          domains={domains}
        />,
      )
    })
    await flushPromises()
    vi.clearAllMocks()
    await act(async () => {
      findButton(container, 'Export matching events CSV')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.downloadAuthUserActivity).toHaveBeenCalledTimes(1)
    expect(apiMock.downloadAuthUserActivity).toHaveBeenCalledWith(expect.not.objectContaining({ all: 'true' }))
    expect(apiMock.downloadAuthAuditEvents).not.toHaveBeenCalled()

    // Transitioning canQuery true (failed) -> false clears stale error alerts when entering Restricted state.
    apiMock.listAuthAuditEvents.mockRejectedValueOnce(new Error('audit service down'))
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="audit-events"
          canQuery={true}
          canExportAll={false}
          projects={projects}
          domains={domains}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('.access-alert.error')?.textContent).toContain('audit service down')

    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="audit-events"
          canQuery={false}
          canExportAll={false}
          projects={projects}
          domains={domains}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('.access-alert.error')).toBeNull()
    expect(container.textContent).toContain('Restricted')

    // An in-flight export settling after canQuery transitions true -> false must not inject stale status/error alerts.
    apiMock.listAuthAuditEvents.mockResolvedValue({ events: [makeEvent()], count: 1 })
    let rejectPendingExport!: (reason?: unknown) => void
    apiMock.downloadAuthAuditEvents.mockImplementationOnce(
      () => new Promise((_, reject) => { rejectPendingExport = reject }),
    )
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="audit-events"
          canQuery={true}
          canExportAll={false}
          projects={projects}
          domains={domains}
        />,
      )
    })
    await flushPromises()
    const exportWhilePermittedBtn = findButton(container, 'Export matching events CSV')!
    await act(async () => {
      exportWhilePermittedBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      root.render(
        <AuditTrailWorkspace
          mode="audit-events"
          canQuery={false}
          canExportAll={false}
          projects={projects}
          domains={domains}
        />,
      )
    })
    await act(async () => {
      rejectPendingExport(new Error('late export failure'))
    })
    await flushPromises()
    expect(container.querySelector('.access-alert')).toBeNull()
    expect(container.textContent).toContain('Restricted')
  })
})
