// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import AccessPage from './AccessPage'
import { downloadBlob } from '../utils/fileUtils'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { useActiveTopbarContribution } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import type { AccessView } from './accessDestinations'
import { DEFAULT_SETTINGS } from './settingsPageModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  listAuthServiceAccounts: vi.fn(),
  createAuthServiceAccount: vi.fn(),
  updateAuthServiceAccount: vi.fn(),
  rotateAuthServiceAccount: vi.fn(),
  deleteAuthServiceAccount: vi.fn(),
  listAuthUsers: vi.fn(),
  getAuthUser: vi.fn(),
  createAuthUser: vi.fn(),
  onboardAuthUser: vi.fn(),
  updateAuthUser: vi.fn(),
  enableAuthUser: vi.fn(),
  disableAuthUser: vi.fn(),
  revokeAuthUserSessions: vi.fn(),
  deleteAuthUser: vi.fn(),
  createAuthUserBinding: vi.fn(),
  applyEntraUserBindings: vi.fn(),
  deleteAuthUserBinding: vi.fn(),
  getAuthUserActivity: vi.fn(),
  downloadAuthUserActivity: vi.fn(),
  getAccessReview: vi.fn(),
  getAuthEffectiveAccessForPrincipal: vi.fn(),
  getSystemSettings: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('../utils/fileUtils', () => ({
  downloadBlob: vi.fn(),
}))

const projects = [
  { id: 'project-1', domain_id: 'domain-1', name: 'Checkout', created_at: '', updated_at: '' },
  { id: 'project-2', domain_id: 'domain-1', name: 'Search', created_at: '', updated_at: '' },
]

const domains = [
  { id: 'domain-1', name: 'Payments', created_at: '', updated_at: '' },
]

const entraAuth = { enabled: true, authenticated: true, mode: 'oidc', provider: 'entra' } as const
const entraBinding = { id: 'entra-binding', user_id: 'entra-user', scope_type: 'project' as const, scope_id: 'project-1', role: 'viewer', created_at: '', updated_at: '' }
const entraUser = {
  id: 'entra-user', display_name: 'Entra User', subject: 'entra:tenant:object',
  identity_provider: 'entra' as const, active: true, email: 'entra@example.test', created_at: '', updated_at: '', bindings: [entraBinding],
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

function deferred<T>() {
  let resolve!: (value: T | PromiseLike<T>) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}

function findButton(container: HTMLElement, label: string): HTMLButtonElement | undefined {
  return Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === label) as HTMLButtonElement | undefined
}

function findButtonContaining(container: HTMLElement, label: string): HTMLButtonElement | undefined {
  return Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes(label)) as HTMLButtonElement | undefined
}

async function clickButton(container: HTMLElement, label: string, contains = false) {
  const button = contains ? findButtonContaining(container, label) : findButton(container, label)
  expect(button).toBeTruthy()
  if (!button) return
  await act(async () => {
    button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
}

async function clickScopedButton(scope: HTMLElement, label: string) {
  const button = findButton(scope, label)
  expect(button).toBeTruthy()
  if (!button) return
  await act(async () => {
    button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
}

async function clickSortHeader(container: HTMLElement, label: string) {
  const header = Array.from(container.querySelectorAll<HTMLButtonElement>('th button')).find(button => button.textContent?.includes(label))
  expect(header).toBeTruthy()
  if (!header) return
  await act(async () => {
    header.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
}

function changeInput(input: HTMLInputElement, value: string) {
  act(() => {
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
    setter?.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function changeSelect(select: HTMLSelectElement, value: string) {
  act(() => {
    const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set
    setter?.call(select, value)
    select.dispatchEvent(new Event('change', { bubbles: true }))
  })
}

function tablePrimaryTexts(container: HTMLElement): string[] {
  return Array.from(container.querySelectorAll('.access-data-table tbody tr .access-row-primary'))
    .map(button => button.textContent?.trim() || '')
}

function selectByLabelText(container: HTMLElement, label: string): HTMLSelectElement | undefined {
  return Array.from(container.querySelectorAll('label')).find(item => item.textContent?.includes(label))?.querySelector('select') as HTMLSelectElement | undefined
}

function inputByPlaceholder(container: HTMLElement, placeholder: string): HTMLInputElement | null {
  return container.querySelector<HTMLInputElement>(`input[placeholder="${placeholder}"]`)
}

function inputByLabelText(container: HTMLElement, text: string): HTMLInputElement | undefined {
  const label = Array.from(container.querySelectorAll<HTMLLabelElement>('label')).find(item => item.textContent?.includes(text))
  if (!label) return undefined
  if (label.htmlFor) {
    return container.querySelector<HTMLInputElement>(`#${CSS.escape(label.htmlFor)}`) ?? undefined
  }
  return (label.querySelector('input') ?? label.parentElement?.querySelector('input')) as HTMLInputElement | undefined
}

describe('AccessPage', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.listAuthServiceAccounts.mockResolvedValue({
      service_accounts: [
        {
          id: 'svc-1',
          name: 'Nightly CI',
          description: 'Runs nightly smoke coverage',
          owner_id: 'team-platform',
          contact_email: 'oncall@example.com',
          active: true,
          global_roles: ['viewer'],
          project_roles: { 'project-1': ['editor'] },
          scopes: ['tests:run', 'results:read'],
          last_used_at: '2026-05-17T02:00:00Z',
          key_rotated_at: '2026-05-16T00:00:00Z',
          rotation_due_at: '2026-08-16T00:00:00Z',
          created_at: '2026-05-16T00:00:00Z',
          updated_at: '2026-05-18T00:00:00Z',
        },
        {
          id: 'svc-2',
          name: 'API Reporter',
          description: 'Read-only exports',
          active: false,
          global_roles: ['viewer'],
          scopes: ['results:read', 'system:read'],
          created_at: '2026-05-14T00:00:00Z',
          updated_at: '2026-05-14T00:00:00Z',
        },
      ],
      count: 2,
    })
    apiMock.createAuthServiceAccount.mockResolvedValue({
      service_account: {
        id: 'svc-3',
        name: 'CI Runner',
        description: 'Run tests, read results, and update scripts in the selected project.',
        active: true,
        global_roles: ['viewer'],
        project_roles: { 'project-1': ['editor'] },
        scopes: ['tests:run', 'results:read', 'scripts:write'],
        created_at: '2026-05-16T02:00:00Z',
        updated_at: '2026-05-16T02:00:00Z',
      },
      api_key: 'srk_created_key',
    })
    apiMock.rotateAuthServiceAccount.mockResolvedValue({
      service_account: {
        id: 'svc-1',
        name: 'Nightly CI',
        active: true,
        global_roles: ['viewer'],
        project_roles: { 'project-1': ['editor'] },
        scopes: ['tests:run', 'results:read'],
        created_at: '2026-05-16T00:00:00Z',
        updated_at: '2026-05-16T03:00:00Z',
      },
      api_key: 'srk_rotated_key',
    })
    apiMock.updateAuthServiceAccount.mockResolvedValue({})
    apiMock.deleteAuthServiceAccount.mockResolvedValue({ deleted: 'svc-1' })
    apiMock.listAuthUsers.mockResolvedValue({
      users: [
        {
          id: 'user-1',
          subject: 'alice',
          email: 'alice@example.com',
          display_name: 'Alice Admin',
          active: true,
          bindings: [
            { id: 'binding-1', user_id: 'user-1', scope_type: 'project', scope_id: 'project-1', role: 'editor', created_at: '2026-05-16T00:00:00Z', updated_at: '2026-05-16T00:00:00Z' },
          ],
          last_seen_at: '2026-05-17T00:00:00Z',
          created_at: '2026-05-16T00:00:00Z',
          updated_at: '2026-05-18T00:00:00Z',
        },
        {
          id: 'user-2',
          subject: 'bob',
          email: 'bob@example.com',
          display_name: 'Bob Viewer',
          active: false,
          bindings: [
            { id: 'binding-2', user_id: 'user-2', scope_type: 'domain', scope_id: 'domain-1', role: 'viewer', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' },
          ],
          created_at: '2026-05-15T00:00:00Z',
          updated_at: '2026-05-15T00:00:00Z',
          disabled_at: '2026-05-16T00:00:00Z',
        },
      ],
      count: 2,
    })
    apiMock.createAuthUser.mockResolvedValue({
      id: 'user-3',
      subject: 'cara',
      email: 'cara@example.com',
      display_name: 'Cara QA',
      active: true,
      bindings: [],
      created_at: '2026-05-16T04:00:00Z',
      updated_at: '2026-05-16T04:00:00Z',
    })
    apiMock.onboardAuthUser.mockResolvedValue({
      id: 'user-3',
      subject: 'cara',
      email: 'cara@example.com',
      display_name: 'Cara QA',
      active: true,
      bindings: [
        { id: 'binding-3', user_id: 'user-3', scope_type: 'project', scope_id: 'project-1', role: 'viewer', created_at: '2026-05-16T04:00:00Z', updated_at: '2026-05-16T04:00:00Z' },
      ],
      created_at: '2026-05-16T04:00:00Z',
      updated_at: '2026-05-16T04:00:00Z',
    })
    apiMock.updateAuthUser.mockResolvedValue({
      id: 'user-1',
      subject: 'alice-updated',
      email: 'alice.updated@example.com',
      display_name: 'Alice Updated',
      active: true,
      bindings: [
        { id: 'binding-1', user_id: 'user-1', scope_type: 'project', scope_id: 'project-1', role: 'editor', created_at: '2026-05-16T00:00:00Z', updated_at: '2026-05-16T00:00:00Z' },
      ],
      created_at: '2026-05-16T00:00:00Z',
      updated_at: '2026-05-16T05:00:00Z',
    })
    apiMock.enableAuthUser.mockResolvedValue({})
    apiMock.disableAuthUser.mockResolvedValue({})
    apiMock.revokeAuthUserSessions.mockResolvedValue({})
    apiMock.deleteAuthUser.mockResolvedValue({ deleted: 'user-1' })
    apiMock.createAuthUserBinding.mockResolvedValue({})
    apiMock.deleteAuthUserBinding.mockResolvedValue({ deleted: 'binding-1' })
    apiMock.getAuthUserActivity.mockResolvedValue({
      events: [
        {
          id: 'event-1',
          action: 'auth.user.create',
          actor_type: 'user',
          actor_subject: 'alice',
          actor_display_name: 'Alice Admin',
          domain_id: 'domain-1',
          project_id: 'project-1',
          resource_type: 'user',
          resource_id: 'user-3',
          status: 'success',
          details: { subject: 'cara' },
          created_at: '2026-05-16T05:00:00Z',
        },
        {
          id: 'event-2',
          action: 'auth.service_account.rotate',
          actor_type: 'service_account',
          actor_subject: 'Nightly CI',
          domain_id: 'domain-1',
          project_id: 'project-2',
          resource_type: 'service_account',
          resource_id: 'svc-1',
          status: 'failure',
          details: { reason: 'expired key' },
          created_at: '2026-05-15T05:00:00Z',
        },
      ],
      usage: {
        generated_at: '2026-05-16T05:00:00Z',
        totals: { run_count: 3, total_vusers: 35, duration_seconds: 300, vuser_seconds: 3600 },
        by_user: [
          { key: 'alice', run_count: 2, total_vusers: 30, duration_seconds: 240, vuser_seconds: 3000 },
          { key: 'bob', run_count: 1, total_vusers: 5, duration_seconds: 60, vuser_seconds: 600 },
        ],
      },
      count: 2,
      limit: 50,
      offset: 0,
    })
    apiMock.downloadAuthUserActivity.mockResolvedValue(new Blob(['activity csv'], { type: 'text/csv' }))
    apiMock.getAccessReview.mockResolvedValue({
      generated_at: '2026-06-26T00:00:00Z',
      stale_after_days: 90,
      expiring_within_days: 14,
      users: [],
      service_accounts: [],
      summary: {},
      recent_denials: 0,
      recent_denial_window_hours: 24,
    })
    apiMock.getAuthEffectiveAccessForPrincipal.mockResolvedValue({
      enabled: true,
      authenticated: true,
      simulated: true,
      principal_type: 'service_account',
      principal_id: 'svc-1',
      principal_name: 'Nightly CI',
      scopes_narrow_api_access: true,
      resources: [
        { id: 'tests', name: 'Tests', description: '', operations: [{ id: 'run_tests', label: 'Run tests', allowed: true }, { id: 'manage_tests', label: 'Manage tests', allowed: false }] },
      ],
    })
    apiMock.getSystemSettings.mockResolvedValue(DEFAULT_SETTINGS)
    window.localStorage.clear()
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    window.localStorage.clear()
    vi.restoreAllMocks()
    vi.clearAllMocks()
  })

  it('loads older event history into the same table and exports the complete applied filter, not draft changes', async () => {
    const base = await apiMock.getAuthUserActivity()
    apiMock.getAuthUserActivity.mockResolvedValue({ ...base, has_more: true })
    await act(async () => root.render(<AccessPage projects={projects} domains={domains} canManageUserLifecycle={false} canManageUserBindings={false} canManageServiceAccounts={false} canViewUserActivity />))
    await flushPromises()
    const firstQuery = apiMock.getAuthUserActivity.mock.lastCall?.[0]
    expect(firstQuery.offset).toBe(0)
    expect(Array.from(container.querySelectorAll('button')).map(button => button.textContent)).not.toContain('Next events')

    // The older batch overlaps the loaded rows by one event (recorded since the
    // first load); it is appended once, after the rows already shown.
    const older = { ...base.events[0], id: 'event-older', actor_subject: 'zed', actor_display_name: 'Zed Older', created_at: '2026-05-01T05:00:00Z' }
    apiMock.getAuthUserActivity.mockResolvedValueOnce({ ...base, events: [base.events[base.events.length - 1], older], has_more: false })
    expect(container.querySelector('.access-table-wrap .access-load-older')?.textContent).toBe(`Showing ${base.events.length} matching events · scroll for older`)
    const eventsTableWrap = container.querySelector('.access-table-wrap') as HTMLDivElement
    Object.defineProperty(eventsTableWrap, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(eventsTableWrap, 'clientHeight', { configurable: true, value: 200 })
    eventsTableWrap.scrollTop = 900
    await act(async () => {
      eventsTableWrap.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(expect.objectContaining({offset:base.events.length,created_before:firstQuery.created_before}))
    expect(container.querySelectorAll('.access-data-table tbody tr')).toHaveLength(base.events.length + 1)
    expect(tablePrimaryTexts(container)).toContain('Zed Older')
    expect(container.querySelector('.access-table-wrap .access-load-older')?.textContent).toBe(`All ${base.events.length + 1} matching events loaded`)
    expect(container.querySelector('[data-table-pagination="off"]')).not.toBeNull()
    changeInput(inputByPlaceholder(container,'actor subject')!, 'unapplied-user')
    await clickButton(container, 'Export all matching events CSV')
    expect(apiMock.downloadAuthUserActivity).toHaveBeenCalledWith(expect.objectContaining({all:'true',created_before:firstQuery.created_before}))
    expect(apiMock.downloadAuthUserActivity.mock.lastCall?.[0].actor_subject).toBeUndefined()
    await clickButton(container, 'Apply filters')
    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(expect.objectContaining({offset:0,actor_subject:'unapplied-user'}))
  })

  it('keeps usage filters and exports independent from Events', async () => {
    await act(async () => root.render(<AccessPage projects={projects} domains={domains} canManageUserLifecycle={false} canManageUserBindings={false} canManageServiceAccounts={false} canViewUserActivity />))
    await flushPromises()
    changeInput(inputByPlaceholder(container,'actor subject')!, 'event-only')
    await clickButton(container, 'Apply filters')
    await clickButton(container, 'Usage by user')
    await flushPromises()
    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(expect.objectContaining({report:'usage',actor_subject:undefined}))
    expect(container.textContent).toContain('run creation time')
    await clickButton(container,'Export usage CSV')
    expect(downloadBlob).toHaveBeenCalledWith(expect.any(Blob),'apexload-usage-by-user.csv')
    expect(apiMock.downloadAuthUserActivity).not.toHaveBeenCalled()
    await clickButton(container,'alice')
    await flushPromises()
    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(expect.objectContaining({report:'usage',actor_subject:'alice',offset:0}))
  })

  it('validates usage dates, recovers from errors, and accumulates matching run links on scroll', async () => {
    const base = await apiMock.getAuthUserActivity()
    apiMock.getAuthUserActivity.mockImplementation(async (query) => ({
      ...base,
      has_more: true,
      usage_runs: [
        query?.offset
          ? { id: 'run-2', name: 'Second matching run', actor: 'bob', project_id: 'project-1', status: 'COMPLETE', created_at: '2026-01-02T00:00:00Z' }
          : { id: 'run-1', name: 'Matching run', actor: 'alice', project_id: 'project-1', status: 'COMPLETE', created_at: '2026-01-01T00:00:00Z' },
      ],
      query,
    }))
    await act(async () => root.render(<AccessPage accessView="usage" projects={projects} domains={domains} canManageUserLifecycle={false} canManageUserBindings={false} canManageServiceAccounts={false} canViewUserActivity />))
    await flushPromises()
    expect(container.querySelector('a[href="#/test/run-1?projectId=project-1"]')?.textContent).toBe('Matching run')
    expect(container.textContent).toContain('Showing 1 matching run · scroll for more')
    const tableWraps = container.querySelectorAll<HTMLDivElement>('.access-table-wrap')
    expect(tableWraps[0]?.getAttribute('data-table-pagination')).toBe('off')
    const runsWrap = tableWraps[1]!
    Object.defineProperty(runsWrap, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(runsWrap, 'clientHeight', { configurable: true, value: 200 })
    runsWrap.scrollTop = 900
    await act(async () => {
      runsWrap.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(expect.objectContaining({ report: 'usage', limit: 25, offset: 1 }))
    expect(container.querySelector('a[href="#/test/run-2?projectId=project-1"]')?.textContent).toBe('Second matching run')
    expect(container.textContent).toContain('Showing 2 matching runs · scroll for more')
    const dates=container.querySelectorAll<HTMLInputElement>('input[type="datetime-local"]')
    changeInput(dates[0],'2026-03-02T12:00'); changeInput(dates[1],'2026-03-01T12:00')
    expect(findButton(container,'Apply usage filters')?.disabled).toBe(true)
    expect(container.textContent).toContain('start date must be before')
    changeInput(dates[1],'2026-03-03T12:00')
    apiMock.getAuthUserActivity.mockRejectedValueOnce(new Error('Usage unavailable'))
    await clickButton(container,'Apply usage filters')
    await flushPromises()
    expect(container.textContent).toContain('Usage unavailable')
    await clickButton(container,'Retry usage')
    await flushPromises()
    expect(container.textContent).toContain('Matching run')
  })

  it('links Access review to Roles & access matrix instead of embedding duplicate simulator', async () => {
    await act(async () => root.render(<AccessPage projects={projects} domains={domains} canManageUserLifecycle canManageUserBindings canManageServiceAccounts canViewUserActivity />))
    await flushPromises()
    await clickButton(container,'Audit & review',true)
    await clickButton(container,'Access review')
    await flushPromises()
    expect(container.querySelector('.access-simulator')).toBeNull()
    const matrixLink = Array.from(container.querySelectorAll<HTMLAnchorElement>('a')).find(
      link => link.textContent?.trim() === 'Open Roles & access matrix',
    )
    expect(matrixLink?.getAttribute('href')).toContain('setting=roles')
  })

  it('refreshes service-account review targets and never substitutes another account', async () => {
    const base=await apiMock.getAccessReview()
    apiMock.getAccessReview.mockResolvedValue({...base,service_accounts:[{id:'svc-later',name:'Later account',active:true,flags:['never_used']}]})
    await act(async () => root.render(<AccessPage projects={projects} domains={domains} canManageUserLifecycle canManageUserBindings canManageServiceAccounts canViewUserActivity />))
    await flushPromises()
    await clickButton(container,'Audit & review',true)
    await clickButton(container,'Access review')
    await flushPromises()
    await clickButton(container,'Inspect account')
    expect(container.textContent).toContain('Account is no longer available')
    expect(container.querySelector('.access-inspector')).toBeNull()
    apiMock.listAuthServiceAccounts.mockResolvedValue({service_accounts:[{id:'svc-later',name:'Later account',active:true,global_roles:['viewer'],scopes:['results:read']}],count:1})
    await clickButton(container,'Retry access review')
    await flushPromises()
    await clickButton(container,'Inspect account')
    expect(container.querySelector('.access-inspector')?.textContent).toContain('Later account')
  })

  it('hides existing identities on creation and exposes permission selections', async () => {
    await act(async () => root.render(<AccessPage projects={projects} domains={domains} canManageUserLifecycle canManageUserBindings canManageServiceAccounts canViewUserActivity authMode="local" />))
    await flushPromises()
    await clickButton(container,'Onboard users')
    expect(container.querySelector('.access-inspector')).toBeNull()
    expect(container.textContent).toContain('does not create a new local login')
    await clickButton(container,'Service accounts',true)
    await clickButton(container,'Create service account')
    expect(container.querySelector('.access-inspector')).toBeNull()
    expect(container.querySelectorAll('button[aria-pressed]').length).toBeGreaterThan(0)
    expect(container.querySelector('select[aria-label="Role for Checkout"]')).not.toBeNull()
    expect(container.textContent).toContain('Rotation interval (days)')
  })

  it('exports review findings and opens the exact user even outside the directory page', async () => {
    const review = await apiMock.getAccessReview()
    apiMock.getAccessReview.mockResolvedValue({...review,users:[{id:'review-user',subject:'review',display_name:'Review Target',active:true,flags:['no_bindings']}]})
    apiMock.getAuthUser.mockResolvedValue({id:'review-user',subject:'review',display_name:'Review Target',active:true,bindings:[]})
    await act(async () => root.render(<AccessPage projects={projects} domains={domains} canManageUserLifecycle canManageUserBindings canManageServiceAccounts canViewUserActivity />))
    await flushPromises()
    await clickButton(container,'Audit & review',true)
    await clickButton(container,'Access review')
    await flushPromises()
    await clickButton(container,'Export access review CSV')
    expect(downloadBlob).toHaveBeenCalledWith(expect.any(Blob),'apexload-access-review.csv')
    expect(apiMock.downloadAuthUserActivity).not.toHaveBeenCalled()
    await clickButton(container,'Inspect user')
    await flushPromises()
    expect(apiMock.getAuthUser).toHaveBeenCalledWith('review-user')
    expect(container.querySelector('.access-inspector')?.textContent).toContain('Review Target')
  })

  it('explains genuinely empty user scope without suggesting nonexistent filters', async () => {
    apiMock.listAuthUsers.mockResolvedValue({users:[],count:0,total:0})
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts={false} />)
    })
    await flushPromises()
    expect(container.textContent).toContain('No users in this scope')
    expect(container.textContent).toContain('Open Onboard users to create the first account.')
    expect(container.textContent).not.toContain('Adjust search or filters')
  })

  it('creates a service-account key from the Create service account subtab', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity={false} canManageServiceAccounts />)
    })
    await flushPromises()

    expect(container.textContent).toContain('Service accounts')
    expect(container.textContent).toContain('Existing accounts')
    expect(container.textContent).toContain('Nightly CI')

    await clickButton(container, 'Create service account')
    expect(container.textContent).toContain('CI runner')
    expect(container.textContent).toContain('Create service account')

    const searchCheckbox = Array.from(container.querySelectorAll('input[type="checkbox"]')).find(input => {
      const row = input.closest('.access-project-role-row')
      return row?.textContent?.includes('Search')
    }) as HTMLInputElement | undefined
    expect(searchCheckbox).toBeTruthy()
    if (!searchCheckbox) return

    await act(async () => {
      searchCheckbox.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await clickButton(container, 'Create account')
    await flushPromises()

    expect(apiMock.createAuthServiceAccount).toHaveBeenCalledWith(expect.objectContaining({
      name: 'CI Runner',
      global_roles: ['viewer'],
      scopes: ['tests:run', 'results:read', 'scripts:write'],
      project_roles: {
        'project-1': ['editor'],
        'project-2': ['editor'],
      },
      rotation_interval_days: 90,
    }))
    expect(container.textContent).toContain('API key created')
    expect(container.textContent).toContain('srk_created_key')
  })

  it('sends owner/contact and domain roles when creating a service account (A11/C12)', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity={false} canManageServiceAccounts />)
    })
    await flushPromises()
    await clickButton(container, 'Create service account')

    const ownerInput = inputByPlaceholder(container, 'team or person responsible')
    const contactInput = inputByPlaceholder(container, 'oncall@example.com')
    expect(ownerInput).toBeTruthy()
    expect(contactInput).toBeTruthy()
    if (!ownerInput || !contactInput) return
    changeInput(ownerInput, 'team-sre')
    changeInput(contactInput, 'sre@example.com')

    // Check the Domain Roles row for domain-1 ("Payments").
    const domainCheckbox = Array.from(container.querySelectorAll('input[type="checkbox"]')).find(input => {
      const row = input.closest('.access-project-role-row')
      return row?.textContent?.includes('Payments')
    }) as HTMLInputElement | undefined
    expect(domainCheckbox).toBeTruthy()
    if (!domainCheckbox) return
    await act(async () => {
      domainCheckbox.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await clickButton(container, 'Create account')
    await flushPromises()

    expect(apiMock.createAuthServiceAccount).toHaveBeenCalledWith(expect.objectContaining({
      owner_id: 'team-sre',
      contact_email: 'sre@example.com',
      domain_roles: { 'domain-1': ['viewer'] },
    }))
  })

  it('edits a service account in place via PATCH (A6)', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity={false} canManageServiceAccounts />)
    })
    await flushPromises()

    // svc-1 is auto-selected; its inspector shows the owner metadata (C12) and an Edit button.
    expect(container.textContent).toContain('team-platform')
    await clickButton(container, 'Edit')

    const nameInput = inputByLabelText(container, 'Service account name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    changeInput(nameInput, 'Nightly CI v2')

    // Add a domain-scoped role in the center edit form (the Domain Roles section lists "Payments").
    const accountEditor = container.querySelector('#access-account-editor') as HTMLElement | null
    expect(accountEditor).toBeTruthy()
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.querySelectorAll('input, select').length).toBe(0)
    const domainCheckbox = Array.from(container.querySelectorAll('#access-account-editor input[type="checkbox"]')).find(input => {
      const row = input.closest('.access-project-role-row')
      return row?.textContent?.includes('Payments')
    }) as HTMLInputElement | undefined
    expect(domainCheckbox).toBeTruthy()
    if (!domainCheckbox) return
    await act(async () => { domainCheckbox.dispatchEvent(new MouseEvent('click', { bubbles: true })) })

    await clickButton(container, 'Save changes')
    await flushPromises()

    expect(apiMock.updateAuthServiceAccount).toHaveBeenCalledWith('svc-1', expect.objectContaining({
      name: 'Nightly CI v2',
      owner_id: 'team-platform',
      global_roles: ['viewer'],
      scopes: ['tests:run', 'results:read'],
      domain_roles: { 'domain-1': ['viewer'] },
    }))
  })

  it('preserves multi-role-per-scope on edit save instead of dropping extra roles (A6 fidelity)', async () => {
    apiMock.listAuthServiceAccounts.mockResolvedValueOnce({
      service_accounts: [{
        id: 'svc-multi', name: 'Multi Role', active: true,
        global_roles: ['viewer'],
        project_roles: { 'project-1': ['editor', 'project_admin'] },
        scopes: ['results:read'],
        created_at: '2026-05-16T00:00:00Z', updated_at: '2026-05-18T00:00:00Z',
      }],
      count: 1,
    })
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity={false} canManageServiceAccounts />)
    })
    await flushPromises()
    await clickButton(container, 'Edit')
    // Save without touching the project role; the form shows only the first role but the
    // full stored array must be preserved on the PATCH.
    await clickButton(container, 'Save changes')
    await flushPromises()

    expect(apiMock.updateAuthServiceAccount).toHaveBeenCalledWith('svc-multi', expect.objectContaining({
      project_roles: { 'project-1': ['editor', 'project_admin'] },
    }))
  })

  it('blocks an edit that strips all roles or scopes (A6 validation)', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity={false} canManageServiceAccounts />)
    })
    await flushPromises()
    await clickButton(container, 'Edit')

    // Deselect the only global role (viewer) by clicking its active chip.
    const viewerChip = Array.from(container.querySelectorAll('button.access-chip')).find(b => b.textContent?.trim() === 'Viewer' && b.className.includes('active')) as HTMLButtonElement | undefined
    expect(viewerChip).toBeTruthy()
    if (!viewerChip) return
    await act(async () => { viewerChip.dispatchEvent(new MouseEvent('click', { bubbles: true })) })

    await clickButton(container, 'Save changes')
    await flushPromises()

    expect(apiMock.updateAuthServiceAccount).not.toHaveBeenCalled()
    expect(container.textContent).toContain('at least one global role')
  })

  it('shows Access review with a link to Roles & access matrix when policy access is available', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings={false} canViewUserActivity canManageServiceAccounts canAccessSecurityPolicies />)
    })
    await flushPromises()

    await clickButton(container, 'Audit & review', true)
    await clickButton(container, 'Access review')
    await flushPromises()

    const matrixLink = Array.from(container.querySelectorAll<HTMLAnchorElement>('a')).find(
      link => link.textContent?.trim() === 'Open Roles & access matrix',
    )
    expect(matrixLink?.getAttribute('href')).toContain('setting=roles')
    expect(container.querySelector('.access-simulator')).toBeNull()
  })

  it('hides access review for activity-only project admins', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity canManageServiceAccounts={false} />)
    })
    await flushPromises()

    expect(container.textContent).toContain('Audit & review')
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent?.trim() === 'Access review')).toBe(false)
    expect(apiMock.getAccessReview).not.toHaveBeenCalled()
  })

  it('surfaces an attention badge when the access review flags principals (notifications)', async () => {
    apiMock.getAccessReview.mockResolvedValue({
      generated_at: '2026-06-26T00:00:00Z',
      stale_after_days: 90,
      expiring_within_days: 14,
      users: [],
      service_accounts: [{ id: 'svc-2', name: 'API Reporter', active: true, flags: ['overdue_rotation'] }],
      summary: { overdue_rotation: 1 },
      recent_denials: 2,
      recent_denial_window_hours: 24,
    })
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings={false} canViewUserActivity canManageServiceAccounts />)
    })
    await flushPromises()

    const badge = container.querySelector('.access-attention-badge')
    expect(badge).not.toBeNull()
    expect(badge?.querySelector('[aria-hidden="true"]')?.textContent).toBe('3')

    // The banner lives in the service-accounts workspace.
    await clickButton(container, 'Service accounts', true)
    await flushPromises()
    expect(container.textContent).toContain('have review findings')
    expect(container.textContent).toContain('recent access denial')
  })

  it('keeps an untouched onboarding preset clean when workspace catalogs hydrate', async () => {
    const renderAccess = (loaded: boolean) => <NavigationGuardProvider><AccessPage projects={loaded ? projects : []} domains={loaded ? domains : []} activeDomain={loaded ? domains[0] : undefined} activeProject={loaded ? projects[0] : undefined} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts /></NavigationGuardProvider>
    await act(async () => root.render(renderAccess(false)))
    await flushPromises()
    await act(async () => root.render(renderAccess(true)))
    await flushPromises()
    await clickButton(container, 'Onboard users')
    await clickButton(container, 'Service accounts', true)
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    expect(container.querySelector('section[aria-label="Service accounts access workspace"]')).not.toBeNull()
  })

  it('guards user onboarding and service-account creation drafts across workspace tabs', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    await clickButton(container, 'Onboard users')
    const subjectInput = inputByPlaceholder(container, 'oidc-subject-or-upstream-user')
    expect(subjectInput).toBeTruthy()
    if (!subjectInput) return
    changeInput(subjectInput, 'draft-user')

    await clickButton(container, 'Service accounts', true)
    expect(container.querySelector('[role="dialog"]')?.textContent).toContain('User onboarding form has unsaved changes')
    await clickButton(container, 'Keep editing')
    expect(inputByPlaceholder(container, 'oidc-subject-or-upstream-user')?.value).toBe('draft-user')

    await clickButton(container, 'Service accounts', true)
    await clickButton(container, 'Discard changes')
    expect(container.querySelector('section[aria-label="Service accounts access workspace"]')).not.toBeNull()

    await clickButton(container, 'Create service account')
    // The preset itself is the baseline and should not produce a false-positive guard.
    await clickButton(container, 'Users', true)
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    await clickButton(container, 'Service accounts', true)
    await clickButton(container, 'Create service account')
    const accountNameInput = inputByLabelText(container, 'Service account name')
    expect(accountNameInput).toBeTruthy()
    if (!accountNameInput) return
    changeInput(accountNameInput, 'Draft automation key')

    await clickButton(container, 'Users', true)
    expect(container.querySelector('[role="dialog"]')?.textContent).toContain('Service-account creation form has unsaved changes')
    await clickButton(container, 'Save changes')
    await flushPromises()
    expect(apiMock.createAuthServiceAccount).toHaveBeenCalledWith(expect.objectContaining({ name: 'Draft automation key' }))
    expect(container.querySelector('section[aria-label="Users access workspace"]')).not.toBeNull()
  })

  // App routes Access sub-tab changes through a guarded view change, which reads
  // the dirty-draft flags synchronously. A successful create must not leave the
  // just-saved draft flagged dirty, or the guard opens right after the create
  // (and stacks over the one-time API-key dialog for service accounts).
  it.each([
    { kind: 'user', initial: 'onboard' as AccessView, submit: 'Create user', settled: 'Users access workspace' },
    { kind: 'service account', initial: 'create-account' as AccessView, submit: 'Create account', settled: 'Service accounts access workspace' },
  ])('does not raise the unsaved-changes guard after creating a $kind through a guarded route', async ({ kind, initial, submit, settled }) => {
    function GuardedAccess() {
      const { runGuarded } = useNavigationGuardRunner()
      const [view, setView] = useState<AccessView>(initial)
      return <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts accessView={view} onViewChange={next => runGuarded(() => setView(next), ['access-uncopied-issued-key'])} />
    }
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    await act(async () => {
      root.render(<NavigationGuardProvider><GuardedAccess /></NavigationGuardProvider>)
    })
    await flushPromises()
    if (kind === 'user') {
      const subjectInput = inputByPlaceholder(container, 'oidc-subject-or-upstream-user')
      expect(subjectInput).toBeTruthy()
      if (!subjectInput) return
      changeInput(subjectInput, 'cara')
    } else {
      const accountNameInput = inputByLabelText(container, 'Service account name')
      expect(accountNameInput).toBeTruthy()
      if (!accountNameInput) return
      changeInput(accountNameInput, 'Nightly automation')
    }

    await clickButton(container, submit)
    await flushPromises()

    expect(document.body.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(Array.from(document.body.querySelectorAll('[role="dialog"], [role="alertdialog"]')).map(dialog => dialog.textContent ?? '').join(' ').toLowerCase()).not.toContain('unsaved changes')
    expect(container.querySelector(`section[aria-label="${settled}"]`)).not.toBeNull()
    if (kind === 'user') {
      expect(findButton(container, 'Existing users')?.getAttribute('aria-selected')).toBe('true')
      expect(container.querySelector('.access-users-table')).not.toBeNull()
    } else {
      expect(findButton(container, 'Existing accounts')?.getAttribute('aria-selected')).toBe('true')
      expect(container.querySelector('.access-accounts-table')).not.toBeNull()
      const issuedModal = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')
      expect(issuedModal?.hasAttribute('open')).toBe(true)
    }
  })

  it('guards user and service-account edit drafts when switching rows', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    expect(container.querySelector('#access-user-editor')).toBeNull()
    const userInspector = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
    expect(userInspector).toBeTruthy()
    if (!userInspector) return
    await clickScopedButton(userInspector, 'Edit')
    const editManagement = container.querySelector('#access-user-editor') as HTMLElement | null
    const profileInputs = editManagement?.querySelectorAll<HTMLInputElement>('.access-form-grid input')
    expect(profileInputs?.length).toBe(3)
    expect(profileInputs).toBeTruthy()
    if (!profileInputs) return
    changeInput(profileInputs[2], 'Alice Draft')

    apiMock.listAuthUsers.mockResolvedValueOnce({
      users: [{
        id: 'user-2', subject: 'bob', email: 'bob@example.com', display_name: 'Bob Viewer', active: false,
        bindings: [{ id: 'binding-2', user_id: 'user-2', scope_type: 'domain', scope_id: 'domain-1', role: 'viewer', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }],
        created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z', disabled_at: '2026-05-16T00:00:00Z',
      }],
      count: 1,
      total: 1,
    })
    const searchInput = inputByPlaceholder(container, 'name, email, role, scope')
    expect(searchInput).toBeTruthy()
    if (!searchInput) return
    changeInput(searchInput, 'bob')
    await flushPromises()
    expect(container.querySelectorAll<HTMLInputElement>('.access-user-management .access-form-grid input')[2]?.value).toBe('Alice Draft')

    await clickButton(container, 'Bob Viewer')
    expect(container.querySelector('[role="dialog"]')?.textContent).toContain('User editor has unsaved changes')
    await clickScopedButton(container.querySelector('[role="dialog"]') as HTMLElement, 'Save changes')
    await flushPromises()
    expect(apiMock.updateAuthUser).toHaveBeenCalledWith('user-1', {
      subject: 'alice',
      email: 'alice@example.com',
      display_name: 'Alice Draft',
    })
    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Bob Viewer')

    await clickButton(container, 'Service accounts', true)
    const accountInspector = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    expect(accountInspector).toBeTruthy()
    if (!accountInspector) return
    await clickScopedButton(accountInspector, 'Edit')
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.querySelectorAll('input, select').length).toBe(0)
    const accountEditName = container.querySelector('#access-account-editor input') as HTMLInputElement | null
    expect(accountEditName).toBeTruthy()
    if (!accountEditName) return
    changeInput(accountEditName, 'Nightly CI Draft')

    await clickButton(container, 'API Reporter')
    expect(container.querySelector('[role="dialog"]')?.textContent).toContain('Service-account editor has unsaved changes')
    await clickButton(container, 'Discard changes')
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.textContent).toContain('API Reporter')
  })

  it('keeps a guard open when draft validation prevents saving', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await clickButton(container, 'Onboard users')
    const subjectInput = inputByPlaceholder(container, 'oidc-subject-or-upstream-user')
    const emailInput = inputByPlaceholder(container, 'person@example.com')
    expect(subjectInput).toBeTruthy()
    expect(emailInput).toBeTruthy()
    if (!subjectInput || !emailInput) return
    changeInput(subjectInput, 'invalid-email-user')
    changeInput(emailInput, 'not-an-email')

    await clickButton(container, 'Service accounts', true)
    await clickButton(container, 'Save changes')
    await flushPromises()

    expect(apiMock.onboardAuthUser).not.toHaveBeenCalled()
    expect(container.querySelector('[role="dialog"]')?.textContent).toContain('Save did not complete')
    expect(container.querySelector('section[aria-label="Users access workspace"]')).not.toBeNull()
  })

  it('ignores out-of-order user-list and access-review responses', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts={false} />)
    })
    await flushPromises()

    const aliceRequest = deferred<{ users: Array<{ id: string; subject: string; email: string; display_name: string; active: boolean; bindings: never[]; created_at: string; updated_at: string }>; count: number; total: number }>()
    const bobRequest = deferred<{ users: Array<{ id: string; subject: string; email: string; display_name: string; active: boolean; bindings: never[]; created_at: string; updated_at: string }>; count: number; total: number }>()
    apiMock.listAuthUsers
      .mockReturnValueOnce(aliceRequest.promise)
      .mockReturnValueOnce(bobRequest.promise)
    const searchInput = inputByPlaceholder(container, 'name, email, role, scope')
    expect(searchInput).toBeTruthy()
    if (!searchInput) return
    changeInput(searchInput, 'alice')
    changeInput(searchInput, 'bob')
    await act(async () => {
      bobRequest.resolve({
        users: [{ id: 'user-bob-new', subject: 'bob-new', email: 'bob.new@example.com', display_name: 'Bob New', active: true, bindings: [], created_at: '', updated_at: '2026-06-01T00:00:00Z' }],
        count: 1,
        total: 1,
      })
      await bobRequest.promise
    })
    await act(async () => {
      aliceRequest.resolve({
        users: [{ id: 'user-alice-old', subject: 'alice-old', email: 'alice.old@example.com', display_name: 'Alice Old', active: true, bindings: [], created_at: '', updated_at: '2026-05-01T00:00:00Z' }],
        count: 1,
        total: 1,
      })
      await aliceRequest.promise
    })
    await flushPromises()
    expect(tablePrimaryTexts(container)).toEqual(['Bob New'])

    const oldReview = deferred<{ generated_at: string; stale_after_days: number; expiring_within_days: number; users: never[]; service_accounts: never[]; summary: Record<string, number>; recent_denials: number; recent_denial_window_hours: number }>()
    const newReview = deferred<{ generated_at: string; stale_after_days: number; expiring_within_days: number; users: never[]; service_accounts: never[]; summary: Record<string, number>; recent_denials: number; recent_denial_window_hours: number }>()
    apiMock.getAccessReview
      .mockReturnValueOnce(oldReview.promise)
      .mockReturnValueOnce(newReview.promise)
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts={false} accessReviewRefreshSignal={1} />)
    })
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts={false} accessReviewRefreshSignal={2} />)
    })
    await act(async () => {
      newReview.resolve({ generated_at: '2026-06-02T00:00:00Z', stale_after_days: 90, expiring_within_days: 14, users: [], service_accounts: [], summary: {}, recent_denials: 2, recent_denial_window_hours: 24 })
      await newReview.promise
    })
    await act(async () => {
      oldReview.resolve({ generated_at: '2026-06-01T00:00:00Z', stale_after_days: 90, expiring_within_days: 14, users: [], service_accounts: [], summary: {}, recent_denials: 1, recent_denial_window_hours: 24 })
      await oldReview.promise
    })
    await flushPromises()
    expect(container.querySelector('.access-attention-badge [aria-hidden="true"]')?.textContent).toBe('2')
  })

  it('does not let stale list refreshes revert or resurrect account mutations', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity={false} canManageServiceAccounts />)
    })
    await flushPromises()

    apiMock.rotateAuthServiceAccount.mockResolvedValueOnce({
      service_account: {
        id: 'svc-1', name: 'Nightly CI Rotated', active: true, global_roles: ['viewer'], scopes: ['tests:run'],
        created_at: '2026-05-16T00:00:00Z', updated_at: '2026-05-19T00:00:00Z',
      },
      api_key: 'srk_authoritative',
    })
    const inspector = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    expect(inspector).toBeTruthy()
    if (!inspector) return
    await clickScopedButton(inspector, 'Rotate key')
    await flushPromises()
    expect(tablePrimaryTexts(container)).toContain('Nightly CI Rotated')

    const rotatedInspector = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    expect(rotatedInspector).toBeTruthy()
    if (!rotatedInspector) return
    await clickScopedButton(rotatedInspector, 'Delete')
    await flushPromises()
    expect(tablePrimaryTexts(container)).not.toContain('Nightly CI')
    expect(tablePrimaryTexts(container)).not.toContain('Nightly CI Rotated')
    expect(tablePrimaryTexts(container)).toContain('API Reporter')
  })

  it('keeps an onboarded user visible while the users list is still stale', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />)
    })
    await flushPromises()
    await clickButton(container, 'Onboard users')
    const subjectInput = inputByPlaceholder(container, 'oidc-subject-or-upstream-user')
    const emailInput = inputByPlaceholder(container, 'person@example.com')
    const nameInput = inputByPlaceholder(container, 'Jordan Lee')
    expect(subjectInput).toBeTruthy()
    expect(emailInput).toBeTruthy()
    expect(nameInput).toBeTruthy()
    if (!subjectInput || !emailInput || !nameInput) return
    changeInput(subjectInput, 'cara')
    changeInput(emailInput, 'cara@example.com')
    changeInput(nameInput, 'Cara QA')

    await clickButton(container, 'Create user')
    await flushPromises()

    expect(tablePrimaryTexts(container)).toContain('Cara QA')
    expect(container.textContent).toContain('3 users')
  })

  it('scopes authoritative user reconciliation to domain and project filters', async () => {
    apiMock.listAuthUsers.mockImplementation(async (params?: { domain_id?: string; project_id?: string }) => {
      if (params?.project_id === 'project-2') {
        return { users: [], count: 0, total: 0, limit: 50, offset: 0 }
      }
      const alice = {
        id: 'user-1',
        subject: 'alice',
        email: 'alice@example.com',
        display_name: 'Alice Admin',
        active: true,
        bindings: [
          { id: 'binding-1', user_id: 'user-1', scope_type: 'project', scope_id: 'project-1', role: 'editor', created_at: '2026-05-16T00:00:00Z', updated_at: '2026-05-16T00:00:00Z' },
        ],
        created_at: '2026-05-16T00:00:00Z',
        updated_at: '2026-05-18T00:00:00Z',
      }
      return { users: [alice], count: 1, total: 1, limit: 50, offset: 0 }
    })

    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />)
    })
    await flushPromises()

    const userFilterSelect = (label: string) => Array.from(container.querySelectorAll<HTMLLabelElement>('.access-table-toolbar label'))
      .find(item => item.querySelector('span')?.textContent === label)
      ?.querySelector('select') as HTMLSelectElement | undefined
    const domainSelect = userFilterSelect('Domain')
    const projectSelect = userFilterSelect('Project')
    expect(domainSelect).toBeTruthy()
    expect(projectSelect).toBeTruthy()
    if (!domainSelect || !projectSelect) return

    await act(async () => changeSelect(domainSelect, 'domain-1'))
    const projectOneSelect = userFilterSelect('Project')
    expect(projectOneSelect).toBeTruthy()
    if (!projectOneSelect) return
    await act(async () => changeSelect(projectOneSelect, 'project-1'))
    await flushPromises()
    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ limit: 50, offset: 0, domain_id: 'domain-1', project_id: 'project-1' })

    await clickButton(container, 'Onboard users')
    const subjectInput = inputByPlaceholder(container, 'oidc-subject-or-upstream-user')
    expect(subjectInput).toBeTruthy()
    if (!subjectInput) return
    changeInput(subjectInput, 'cara')
    await clickButton(container, 'Create user')
    await flushPromises()
    expect(tablePrimaryTexts(container)).toContain('Cara QA')

    const projectTwoSelect = userFilterSelect('Project')
    expect(projectTwoSelect).toBeTruthy()
    if (!projectTwoSelect) return
    await act(async () => changeSelect(projectTwoSelect, 'project-2'))
    await flushPromises()

    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ limit: 50, offset: 0, domain_id: 'domain-1', project_id: 'project-2' })
    expect(container.querySelector('.access-panel-header')?.textContent).toContain('0 users')
    expect(tablePrimaryTexts(container)).not.toContain('Cara QA')
  })

  it('reloads the current user scope when filters change during a mutation', async () => {
    const alice = {
      id: 'user-1',
      subject: 'alice',
      email: 'alice@example.com',
      display_name: 'Alice Admin',
      active: true,
      bindings: [
        { id: 'binding-1', user_id: 'user-1', scope_type: 'project', scope_id: 'project-1', role: 'editor', created_at: '2026-05-16T00:00:00Z', updated_at: '2026-05-16T00:00:00Z' },
      ],
      created_at: '2026-05-16T00:00:00Z',
      updated_at: '2026-05-18T00:00:00Z',
    }
    apiMock.listAuthUsers.mockImplementation(async (params?: { project_id?: string }) => (
      params?.project_id === 'project-2'
        ? { users: [], count: 0, total: 0, limit: 50, offset: 0 }
        : { users: [alice], count: 1, total: 1, limit: 50, offset: 0 }
    ))
    let resolveDisable: ((user: typeof alice) => void) | undefined
    apiMock.disableAuthUser.mockImplementation(() => new Promise(resolve => { resolveDisable = resolve }))
    vi.spyOn(window, 'confirm').mockReturnValue(true)

    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />)
    })
    await flushPromises()

    const userFilterSelect = (label: string) => Array.from(container.querySelectorAll<HTMLLabelElement>('.access-table-toolbar label'))
      .find(item => item.querySelector('span')?.textContent === label)
      ?.querySelector('select') as HTMLSelectElement | undefined
    const projectSelect = userFilterSelect('Project')
    expect(projectSelect).toBeTruthy()
    if (!projectSelect) return

    await act(async () => changeSelect(projectSelect, 'project-1'))
    await flushPromises()
    expect(container.querySelector('.access-panel-header')?.textContent).toContain('Showing 1 of 1 user')
    await clickSortHeader(container, 'Status')
    expect(container.querySelector('.access-panel-header')?.textContent).toContain('Showing 1 of 1 user · sorted within loaded page')
    const removeAccess = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Disable access')
    expect(removeAccess).toBeTruthy()
    if (!removeAccess) return
    await act(async () => removeAccess.click())

    const currentProjectSelect = userFilterSelect('Project')
    expect(currentProjectSelect).toBeTruthy()
    if (!currentProjectSelect) return
    await act(async () => changeSelect(currentProjectSelect, 'project-2'))
    await flushPromises()

    await act(async () => resolveDisable?.({ ...alice, active: false, updated_at: '2026-05-19T00:00:00Z' }))
    await flushPromises()
    await flushPromises()

    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ limit: 50, offset: 0, project_id: 'project-2' })
    expect(container.querySelector('.access-panel-header')?.textContent).toContain('0 users')
    expect(tablePrimaryTexts(container)).not.toContain('Alice Admin')
  })

  it('sorts, filters, selects, and performs service-account lifecycle actions', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity={false} canManageServiceAccounts />)
    })
    await flushPromises()

    await clickSortHeader(container, 'Account')
    expect(tablePrimaryTexts(container)).toEqual(['API Reporter', 'Nightly CI'])
    await clickSortHeader(container, 'Account')
    expect(tablePrimaryTexts(container)).toEqual(['Nightly CI', 'API Reporter'])

    const statusSelect = selectByLabelText(container, 'Status')
    expect(statusSelect).toBeTruthy()
    if (!statusSelect) return
    await act(async () => {
      changeSelect(statusSelect, 'disabled')
    })
    expect(tablePrimaryTexts(container)).toEqual(['API Reporter'])

    await act(async () => {
      changeSelect(statusSelect, '')
    })
    const accountButton = findButton(container, 'Nightly CI')
    expect(accountButton).toBeTruthy()
    if (!accountButton) return
    await act(async () => {
      accountButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const inspector = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    expect(inspector?.textContent).toContain('Account details')
    expect(inspector).toBeTruthy()
    if (!inspector) return

    await clickScopedButton(inspector, 'Rotate key')
    await flushPromises()
    expect(apiMock.rotateAuthServiceAccount).toHaveBeenCalledWith('svc-1')
    expect(container.textContent).toContain('srk_rotated_key')

    await clickScopedButton(inspector, 'Disable access')
    await flushPromises()
    expect(apiMock.updateAuthServiceAccount).toHaveBeenCalledWith('svc-1', { active: false })

    await clickScopedButton(inspector, 'Delete')
    await flushPromises()
    expect(apiMock.deleteAuthServiceAccount).toHaveBeenCalledWith('svc-1')
  })

  it('runs lifecycle mutations single-flight and keeps the committed account when its refresh fails', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const rotation = deferred<{
      service_account: {
        id: string
        name: string
        active: boolean
        global_roles: string[]
        scopes: string[]
        created_at: string
        updated_at: string
      }
      api_key: string
    }>()
    apiMock.rotateAuthServiceAccount.mockReturnValueOnce(rotation.promise)

    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity={false} canManageServiceAccounts />)
    })
    await flushPromises()

    const inspector = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    const rotateButton = inspector ? findButton(inspector, 'Rotate key') : undefined
    expect(rotateButton).toBeTruthy()
    if (!rotateButton) return

    await act(async () => {
      rotateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      rotateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(apiMock.rotateAuthServiceAccount).toHaveBeenCalledTimes(1)
    expect(window.confirm).toHaveBeenCalledTimes(1)

    apiMock.listAuthServiceAccounts.mockRejectedValueOnce(new Error('account refresh failed'))
    await act(async () => {
      rotation.resolve({
        service_account: {
          id: 'svc-1',
          name: 'Nightly CI Rotated',
          active: true,
          global_roles: ['viewer'],
          scopes: ['tests:run'],
          created_at: '2026-05-16T00:00:00Z',
          updated_at: '2026-05-19T00:00:00Z',
        },
        api_key: 'srk_single_flight',
      })
      await rotation.promise
    })
    await flushPromises()

    expect(container.textContent).toContain('Nightly CI Rotated')
    expect(container.textContent).toContain('account refresh failed')
    expect(findButton(container, 'Retry accounts')).toBeDefined()
  })

  it('onboards users with initial access and edits existing user access from the main panel', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts={false} />)
    })
    await flushPromises()

    expect(container.textContent).toContain('Existing users')
    expect(container.textContent).toContain('Alice Admin')
    expect(container.textContent).toContain('3,000 VUser seconds')

    const searchInput = inputByPlaceholder(container, 'name, email, role, scope')
    expect(searchInput).toBeTruthy()
    if (!searchInput) return
    await act(async () => {
      changeInput(searchInput, 'bob')
    })
    await flushPromises()
    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ limit: 50, offset: 0, q: 'bob' })
    expect(tablePrimaryTexts(container)).toEqual(['Bob Viewer'])

    await act(async () => {
      changeInput(searchInput, '')
    })
    await flushPromises()
    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ limit: 50, offset: 0 })
    const statusSelect = selectByLabelText(container, 'Status')
    expect(statusSelect).toBeTruthy()
    if (!statusSelect) return
    await act(async () => {
      changeSelect(statusSelect, 'disabled')
    })
    await flushPromises()
    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ limit: 50, offset: 0, active: 'false' })
    expect(tablePrimaryTexts(container)).toEqual(['Bob Viewer'])
    await act(async () => {
      changeSelect(statusSelect, '')
    })
    await flushPromises()
    const roleSelect = selectByLabelText(container, 'Role')
    expect(roleSelect).toBeTruthy()
    if (!roleSelect) return
    await act(async () => {
      changeSelect(roleSelect, 'editor')
    })
    await flushPromises()
    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ limit: 50, offset: 0, role: 'editor' })
    expect(tablePrimaryTexts(container)).toEqual(['Alice Admin'])

    await clickButton(container, 'Onboard users')
    const subjectInput = inputByPlaceholder(container, 'oidc-subject-or-upstream-user')
    const emailInput = inputByPlaceholder(container, 'person@example.com')
    const nameInput = inputByPlaceholder(container, 'Jordan Lee')
    expect(subjectInput).toBeTruthy()
    expect(emailInput).toBeTruthy()
    expect(nameInput).toBeTruthy()
    if (!subjectInput || !emailInput || !nameInput) return
    expect(container.textContent).toContain('Initial permissions')

    await act(async () => {
      changeInput(subjectInput, 'cara')
      changeInput(emailInput, 'cara@example.com')
      changeInput(nameInput, 'Cara QA')
    })
    await clickButton(container, 'Add domain')
    await clickButton(container, 'Add project')
    const onboardProjectRows = Array.from(container.querySelectorAll<HTMLElement>('.access-binding-draft-row')).filter(row => {
      const scopeSelect = row.querySelector('select') as HTMLSelectElement | null
      return scopeSelect?.value === 'project'
    })
    expect(onboardProjectRows.length).toBeGreaterThanOrEqual(2)
    const onboardSecondProjectSelect = onboardProjectRows[1]?.querySelectorAll<HTMLSelectElement>('select')[1]
    expect(onboardSecondProjectSelect).toBeTruthy()
    if (!onboardSecondProjectSelect) return
    await act(async () => {
      changeSelect(onboardSecondProjectSelect, 'project-2')
    })
    await clickButton(container, 'Create user')
    await flushPromises()
    expect(apiMock.onboardAuthUser).toHaveBeenCalledWith({
      subject: 'cara',
      email: 'cara@example.com',
      display_name: 'Cara QA',
      bindings: [
        { scope_type: 'project', scope_id: 'project-1', role: 'viewer' },
        { scope_type: 'domain', scope_id: 'domain-1', role: 'viewer' },
        { scope_type: 'project', scope_id: 'project-2', role: 'viewer' },
      ],
    })
    expect(apiMock.createAuthUserBinding.mock.calls.filter(call => call[0] === 'user-3')).toEqual([])

    await clickButton(container, 'Existing users')
    const aliceButton = findButton(container, 'Alice Admin')
    expect(aliceButton).toBeTruthy()
    if (!aliceButton) return
    await act(async () => {
      aliceButton.focus()
      aliceButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const inspector = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
    expect(inspector?.textContent).toContain('User details')
    expect(document.activeElement).toBe(inspector?.querySelector('h3'))
    expect(aliceButton.closest('td')?.hasAttribute('aria-label')).toBe(false)
    await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="Collapse right sidebar"]')?.click())
    expect(container.querySelector('[aria-label="Expand right sidebar"]')).not.toBeNull()
    await act(async () => aliceButton.click())
    // Collapsing unmounted the inspector; selecting the user opens a new one.
    const reopened = container.querySelector<HTMLElement>('section[aria-label="Selected user details"]')
    expect(reopened).toBeTruthy()
    if (!reopened) return
    expect(reopened).not.toBe(inspector)
    expect(reopened.querySelectorAll('input, select').length).toBe(0)
    expect(reopened.textContent).not.toContain('Save changes')
    expect(reopened.textContent).not.toContain('Add project')

    expect(container.querySelector('#access-user-editor')).toBeNull()
    expect(reopened.textContent).toContain('Edit')
    await clickScopedButton(reopened, 'Edit')
    const editManagement = container.querySelector('#access-user-editor') as HTMLElement | null
    expect(editManagement?.textContent).toContain('Edit user')
    expect(editManagement?.textContent).toContain('Roles, domains, and projects')
    expect(document.activeElement).toBe(editManagement?.querySelector('h4'))
    expect(editManagement).toBeTruthy()
    if (!editManagement) return

    const managementInputs = editManagement.querySelectorAll<HTMLInputElement>('input')
    await act(async () => {
      changeInput(managementInputs[0], 'alice-updated')
      changeInput(managementInputs[1], 'alice.updated@example.com')
      changeInput(managementInputs[2], 'Alice Updated')
    })
    await clickScopedButton(editManagement, 'Disable access')
    await flushPromises()
    expect(apiMock.disableAuthUser).toHaveBeenCalledWith('user-1')

    await clickScopedButton(editManagement, 'Add domain')
    await clickScopedButton(editManagement, 'Add project')
    const editProjectRows = Array.from(editManagement.querySelectorAll<HTMLElement>('.access-binding-draft-row')).filter(row => {
      const scopeSelect = row.querySelector('select') as HTMLSelectElement | null
      return scopeSelect?.value === 'project'
    })
    expect(editProjectRows.length).toBeGreaterThanOrEqual(2)
    const editSecondProjectSelect = editProjectRows[1]?.querySelectorAll<HTMLSelectElement>('select')[1]
    expect(editSecondProjectSelect).toBeTruthy()
    if (!editSecondProjectSelect) return
    await act(async () => {
      changeSelect(editSecondProjectSelect, 'project-2')
    })
    await clickScopedButton(editManagement, 'Save changes')
    await flushPromises()
    expect(apiMock.updateAuthUser).toHaveBeenCalledWith('user-1', {
      subject: 'alice-updated',
      email: 'alice.updated@example.com',
      display_name: 'Alice Updated',
    })
    const editBindingCalls = apiMock.createAuthUserBinding.mock.calls.filter(call => call[0] === 'user-1')
    expect(editBindingCalls).toEqual([
      ['user-1', { scope_type: 'domain', scope_id: 'domain-1', role: 'viewer' }],
      ['user-1', { scope_type: 'project', scope_id: 'project-2', role: 'viewer' }],
    ])
    expect(apiMock.deleteAuthUserBinding).not.toHaveBeenCalled()
  })

  it.each(['editor', 'navigation'] as const)('rejects an incomplete Entra scope when saving through %s', async (saveThrough) => {
    apiMock.listAuthUsers.mockResolvedValue({ users: [entraUser], count: 1, total: 1 })
    apiMock.applyEntraUserBindings.mockResolvedValue({ bindings: [] })
    const leave = vi.fn()
    function GuardedEntraAccess() {
      const { runGuarded } = useNavigationGuardRunner()
      return <>
        <button type="button" onClick={() => runGuarded(leave)}>Leave Access</button>
        <AccessPage projects={projects} domains={domains} authStatus={entraAuth}
          canManageUserLifecycle={false} canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />
      </>
    }
    await act(async () => root.render(<NavigationGuardProvider><GuardedEntraAccess /></NavigationGuardProvider>))
    await flushPromises()
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Edit Entra User"]')!.click())
    const editor = container.querySelector<HTMLElement>('#access-user-editor')!
    changeInput(editor.querySelector<HTMLInputElement>('.access-binding-draft-row input')!, '')

    if (saveThrough === 'navigation') {
      await clickButton(container, 'Leave Access')
      await clickScopedButton(document.body.querySelector<HTMLElement>('.unsaved-changes-modal')!, 'Save changes')
      expect(leave).not.toHaveBeenCalled()
    } else {
      await clickScopedButton(editor, 'Save changes')
    }
    expect(container.textContent).toContain('Enter a scope ID for each grant')
    expect(apiMock.applyEntraUserBindings).not.toHaveBeenCalled()

    if (saveThrough === 'editor') {
      await clickScopedButton(editor, 'Remove grant')
      await clickScopedButton(editor, 'Save changes')
      await flushPromises()
      expect(apiMock.applyEntraUserBindings).toHaveBeenCalledWith(entraUser.id, [], ['entra-binding'])
    }
  })

  it.each(['linked', 'legacy'])('preserves concurrent grants and profile updates for a %s user during a binding-only save', async (identity) => {
    const editedUser = identity === 'linked' ? entraUser : { ...entraUser, identity_provider: undefined, subject: 'legacy:existing' }
    const concurrent = { ...entraBinding, id: 'other-grant', scope_id: 'project-2' }
    const ownReplacement = { ...entraBinding, id: 'saved-editor-grant', role: 'editor' }
    const updatedProfile = { ...editedUser, display_name: 'Updated Entra profile' }
    apiMock.listAuthUsers
      .mockResolvedValue({ users: [{ ...updatedProfile, bindings: [ownReplacement, concurrent] }], count: 1, total: 1 })
      .mockResolvedValueOnce({ users: [editedUser], count: 1, total: 1 })
      .mockResolvedValueOnce({ users: [{ ...updatedProfile, bindings: [entraBinding, concurrent] }], count: 1, total: 1 })
    apiMock.applyEntraUserBindings.mockResolvedValue({ bindings: [ownReplacement, concurrent] })
    await act(async () => root.render(
      <AccessPage projects={projects} domains={domains} authStatus={entraAuth}
        canManageUserLifecycle canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />,
    ))
    await flushPromises()
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Edit Entra User"]')!.click())
    const editor = container.querySelector<HTMLElement>('#access-user-editor')!
    changeSelect(editor.querySelectorAll<HTMLSelectElement>('.access-binding-draft-row select')[1], 'editor')
    changeInput(inputByPlaceholder(container, 'name, email, role, scope')!, 'Entra')
    await flushPromises()
    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ limit: 50, offset: 0, q: 'Entra' })
    await clickScopedButton(editor, 'Save changes')
    await flushPromises()
    expect(apiMock.applyEntraUserBindings).toHaveBeenCalledTimes(1)
    expect(apiMock.applyEntraUserBindings).toHaveBeenCalledWith(entraUser.id,
      [{ scope_type: 'project', scope_id: 'project-1', role: 'editor' }], ['entra-binding'])
    expect(apiMock.updateAuthUser).not.toHaveBeenCalled()
    expect(container.querySelector('#access-user-details')?.textContent).toContain('Updated Entra profile')
    expect(container.querySelector('#access-user-details')?.textContent).toContain('Search')
  })

  it('rejects an incomplete grant for a legacy user on an Entra deployment', async () => {
    const legacyUser = { ...entraUser, subject: 'legacy:existing', identity_provider: undefined,
      bindings: [entraBinding, { ...entraBinding, id: 'other-grant', scope_id: 'project-2' }] }
    apiMock.listAuthUsers.mockResolvedValue({ users: [legacyUser], count: 1, total: 1 })
    await act(async () => root.render(
      <AccessPage projects={projects} domains={domains} authStatus={entraAuth}
        canManageUserLifecycle={false} canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />,
    ))
    await flushPromises()
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Edit Entra User"]')!.click())
    const editor = container.querySelector<HTMLElement>('#access-user-editor')!
    changeInput(editor.querySelector<HTMLInputElement>('.access-binding-draft-row input')!, '')
    await clickScopedButton(editor, 'Save changes')
    expect(container.textContent).toContain('Enter a scope ID for each grant')
    expect(apiMock.applyEntraUserBindings).not.toHaveBeenCalled()
    expect(apiMock.deleteAuthUserBinding).not.toHaveBeenCalled()
  })

  it('sends only the changed Entra profile field and permits clearing it', async () => {
    apiMock.listAuthUsers.mockResolvedValue({ users: [entraUser], count: 1, total: 1 })
    apiMock.updateAuthUser.mockResolvedValue({ ...entraUser, email: '' })
    await act(async () => root.render(
      <AccessPage projects={projects} domains={domains} authStatus={entraAuth}
        canManageUserLifecycle canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />,
    ))
    await flushPromises()
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Edit Entra User"]')!.click())
    const editor = container.querySelector<HTMLElement>('#access-user-editor')!
    changeInput(editor.querySelector<HTMLInputElement>('input[type="email"]')!, '')
    await clickScopedButton(editor, 'Save changes')
    await flushPromises()
    expect(apiMock.updateAuthUser).toHaveBeenCalledWith(entraUser.id, { email: '' })
    expect(apiMock.applyEntraUserBindings).not.toHaveBeenCalled()
  })

  it('allows an incremental Entra edit on a user with 100 existing grants', async () => {
    const existing = Array.from({ length: 100 }, (_, index) => ({ ...entraBinding, id: `grant-${index}`, scope_id: `scope-${index}` }))
    apiMock.listAuthUsers.mockResolvedValue({ users: [{ ...entraUser, bindings: existing }], count: 1, total: 1 })
    apiMock.applyEntraUserBindings.mockResolvedValue({ bindings: existing })
    await act(async () => root.render(
      <AccessPage projects={projects} domains={domains} authStatus={entraAuth}
        canManageUserLifecycle={false} canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />,
    ))
    await flushPromises()
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Edit Entra User"]')!.click())
    const editor = container.querySelector<HTMLElement>('#access-user-editor')!
    await clickScopedButton(editor, 'Add grant')
    const inputs = editor.querySelectorAll<HTMLInputElement>('.access-binding-draft-row input')
    changeInput(inputs[inputs.length - 1], 'scope-next')
    await clickScopedButton(editor, 'Save changes')
    await flushPromises()
    expect(apiMock.applyEntraUserBindings).toHaveBeenCalledWith(entraUser.id,
      [{ scope_type: 'project', scope_id: 'scope-next', role: 'viewer' }], [])
  })

  it('does not restore a concurrently removed grant when retrying a failed profile write', async () => {
    const editedGrant = { ...entraBinding, id: 'edited-grant', scope_id: 'project-2' }
    const replacement = { ...editedGrant, id: 'replacement-grant', role: 'editor' }
    const savedUser = { ...entraUser, email: 'new-profile@example.test', bindings: [replacement] }
    apiMock.listAuthUsers
      .mockResolvedValue({ users: [savedUser], count: 1, total: 1 })
      .mockResolvedValueOnce({ users: [{ ...entraUser, bindings: [entraBinding, editedGrant] }], count: 1, total: 1 })
    apiMock.applyEntraUserBindings.mockResolvedValue({ bindings: [replacement] })
    apiMock.updateAuthUser.mockRejectedValueOnce(new Error('Profile changed concurrently')).mockResolvedValueOnce(savedUser)
    await act(async () => root.render(
      <AccessPage projects={projects} domains={domains} authStatus={entraAuth}
        canManageUserLifecycle canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />,
    ))
    await flushPromises()
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Edit Entra User"]')!.click())
    const editor = container.querySelector<HTMLElement>('#access-user-editor')!
    const grantRows = editor.querySelectorAll('.access-binding-draft-row')
    changeSelect(grantRows[1].querySelectorAll<HTMLSelectElement>('select')[1], 'editor')
    changeInput(editor.querySelector<HTMLInputElement>('input[type="email"]')!, savedUser.email)
    await clickScopedButton(editor, 'Save changes')
    await flushPromises()
    expect(apiMock.applyEntraUserBindings).toHaveBeenCalledWith(entraUser.id,
      [{ scope_type: 'project', scope_id: 'project-2', role: 'editor' }], ['edited-grant'])
    expect(container.textContent).toContain('Profile changed concurrently')
    await clickScopedButton(editor, 'Save changes')
    await flushPromises()
    expect(apiMock.updateAuthUser).toHaveBeenCalledTimes(2)
    expect(apiMock.applyEntraUserBindings).toHaveBeenCalledTimes(1)
  })

  it('lets binding-only access users edit scoped bindings without lifecycle controls', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />)
    })
    await flushPromises()

    expect(apiMock.listAuthUsers).toHaveBeenCalledWith({ limit: 50, offset: 0 })
    expect(container.textContent).toContain('Existing users')
    expect(container.textContent).toContain('Alice Admin')
    expect(container.textContent).not.toContain('Onboard users')
    expect(container.textContent).not.toContain('Create user')

    expect(container.querySelector('#access-user-editor')).toBeNull()
    const userInspector = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
    expect(userInspector).toBeTruthy()
    if (!userInspector) return
    await clickScopedButton(userInspector, 'Edit')

    const editManagement = container.querySelector('#access-user-editor') as HTMLElement | null
    expect(editManagement?.textContent).toContain('Edit user')
    expect(editManagement?.textContent).toContain('Roles, domains, and projects')
    expect(editManagement?.textContent).not.toContain('Add global role')
    expect(editManagement).toBeTruthy()
    if (!editManagement) return

    const profileInputs = Array.from(editManagement.querySelectorAll<HTMLInputElement>('.access-form-grid input'))
    expect(profileInputs.length).toBe(3)
    expect(profileInputs.every(input => input.disabled)).toBe(true)

    const lifecycleButton = findButton(editManagement, 'Disable access')
    expect(lifecycleButton?.disabled).toBe(true)

    await clickScopedButton(editManagement, 'Add project')
    const editProjectRows = Array.from(editManagement.querySelectorAll<HTMLElement>('.access-binding-draft-row')).filter(row => {
      const scopeSelect = row.querySelector('select') as HTMLSelectElement | null
      return scopeSelect?.value === 'project'
    })
    expect(editProjectRows.length).toBeGreaterThanOrEqual(2)
    const editSecondProjectSelect = editProjectRows[1]?.querySelectorAll<HTMLSelectElement>('select')[1]
    expect(editSecondProjectSelect).toBeTruthy()
    if (!editSecondProjectSelect) return
    await act(async () => {
      changeSelect(editSecondProjectSelect, 'project-2')
    })
    await clickScopedButton(editManagement, 'Save changes')
    await flushPromises()

    expect(apiMock.updateAuthUser).not.toHaveBeenCalled()
    expect(apiMock.createAuthUser).not.toHaveBeenCalled()
    expect(apiMock.disableAuthUser).not.toHaveBeenCalled()
    expect(apiMock.enableAuthUser).not.toHaveBeenCalled()
    expect(apiMock.createAuthUserBinding).toHaveBeenCalledWith('user-1', {
      scope_type: 'project',
      scope_id: 'project-2',
      role: 'viewer',
    })
  })

  it('reconciles a partially committed binding edit before a safe retry', async () => {
    const replacementBinding = {
      id: 'binding-replacement',
      user_id: 'user-1',
      scope_type: 'project',
      scope_id: 'project-2',
      role: 'viewer',
      created_at: '2026-05-19T00:00:00Z',
      updated_at: '2026-05-19T00:00:00Z',
    }
    apiMock.createAuthUserBinding
      .mockRejectedValueOnce(new Error('replacement failed'))
      .mockResolvedValueOnce(replacementBinding)

    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings canViewUserActivity={false} canManageServiceAccounts={false} />)
    })
    await flushPromises()

    const editBinding = async () => {
      const userInspector = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
      expect(userInspector).toBeTruthy()
      if (!userInspector) return
      await clickScopedButton(userInspector, 'Edit')
      const editor = container.querySelector('#access-user-editor') as HTMLElement | null
      expect(editor).toBeTruthy()
      if (!editor) return
      const existingRemove = findButton(editor, 'Remove')
      if (existingRemove) await clickScopedButton(editor, 'Remove')
      await clickScopedButton(editor, 'Add project')
      const projectRow = Array.from(editor.querySelectorAll<HTMLElement>('.access-binding-draft-row')).find(row => {
        const scopeSelect = row.querySelector('select') as HTMLSelectElement | null
        return scopeSelect?.value === 'project'
      })
      const projectSelect = projectRow?.querySelectorAll<HTMLSelectElement>('select')[1]
      expect(projectSelect).toBeTruthy()
      if (!projectSelect) return
      changeSelect(projectSelect, 'project-2')
      await clickScopedButton(editor, 'Save changes')
      await flushPromises()
    }

    await editBinding()

    expect(apiMock.deleteAuthUserBinding).not.toHaveBeenCalled()
    expect(apiMock.createAuthUserBinding).toHaveBeenCalledTimes(1)
    expect(container.textContent).not.toContain('Some changes were already applied; current access was reconciled before retrying.')

    const retryEditor = container.querySelector('.access-user-management') as HTMLElement | null
    expect(retryEditor).toBeTruthy()
    if (!retryEditor) return
    await clickScopedButton(retryEditor, 'Save changes')
    await flushPromises()

    expect(apiMock.deleteAuthUserBinding).toHaveBeenCalledTimes(1)
    expect(apiMock.createAuthUserBinding).toHaveBeenCalledTimes(2)
    expect(container.textContent).not.toContain('Some changes were already applied; current access was reconciled before retrying.')
  })

  it('filters, exports, sorts, and selects activity events and usage rows', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity canManageServiceAccounts={false} />)
    })
    await flushPromises()

    expect(container.textContent).toContain('Events')
    expect(container.textContent).toContain('auth.user.create')

    const userInput = inputByPlaceholder(container, 'actor subject')
    const actionInput = inputByPlaceholder(container, 'auth.user.create')
    expect(userInput).toBeTruthy()
    expect(actionInput).toBeTruthy()
    if (!userInput || !actionInput) return

    await act(async () => {
      changeInput(userInput, 'alice')
      changeInput(actionInput, 'auth.user.create')
    })
    await clickButton(container, 'Apply filters')
    await flushPromises()
    expect(apiMock.getAuthUserActivity).toHaveBeenLastCalledWith(expect.objectContaining({
      actor_subject: 'alice',
      action: 'auth.user.create',
      domain_id: 'domain-1',
      project_id: 'project-1',
    }))

    vi.mocked(downloadBlob).mockResolvedValueOnce('cancelled')
    await clickButton(container, 'Export all matching events CSV')
    await flushPromises()
    expect(apiMock.downloadAuthUserActivity).toHaveBeenCalledWith(expect.objectContaining({
      actor_subject: 'alice',
      action: 'auth.user.create',
    }))
    expect(downloadBlob).toHaveBeenCalledWith(expect.any(Blob), expect.stringMatching(/^apexload-user-activity-\d{4}-\d{2}-\d{2}\.csv$/))
    expect(container.textContent).not.toContain('Activity export downloaded.')

    vi.mocked(downloadBlob).mockResolvedValueOnce('saved')
    await clickButton(container, 'Export all matching events CSV')
    await flushPromises()
    expect(container.textContent).toContain('Activity export downloaded.')

    const tableSearch = inputByPlaceholder(container, 'actor, action, resource, details')
    expect(tableSearch).toBeTruthy()
    if (!tableSearch) return
    await act(async () => {
      changeInput(tableSearch, 'expired key')
    })
    expect(container.querySelector('.access-data-table tbody')?.textContent).toContain('auth.service_account.rotate')
    expect(container.querySelector('.access-data-table tbody')?.textContent).not.toContain('auth.user.create')

    const rotateEventActor = findButton(container, 'Nightly CI')
    expect(rotateEventActor).toBeTruthy()
    if (!rotateEventActor) return
    await act(async () => {
      rotateEventActor.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('section[aria-label="Selected activity event details"]')?.textContent).toContain('expired key')

    await clickButton(container, 'Usage by user')
    await flushPromises()
    expect(container.textContent).toContain('alice')
    await clickSortHeader(container, 'User')
    const usageRows = Array.from(container.querySelectorAll('.access-usage-table tbody tr')).map(row => row.textContent || '')
    expect(usageRows[0]).toContain('alice')
    await clickSortHeader(container, 'VUser seconds')
    const sortedUsageRows = Array.from(container.querySelectorAll('.access-usage-table tbody tr')).map(row => row.textContent || '')
    expect(sortedUsageRows[0]).toContain('alice')
  })

  it('publishes Access Topbar scope status and save/discard controls for active drafts', async () => {
    function TopbarHarness() {
      const contribution = useActiveTopbarContribution()
      return (
        <div data-testid="access-topbar-probe">
          <span>{contribution?.title}</span>
          <div>{contribution?.controls}</div>
          {contribution?.primaryActions?.filter(action => !action.hidden).map(action => (
            <button key={action.id} type="button" disabled={action.disabled} onClick={action.onClick}>{action.label}</button>
          ))}
          {contribution?.secondaryActions?.filter(action => !action.hidden).map(action => (
            <button key={action.id} type="button" disabled={action.disabled} onClick={action.onClick}>{action.label}</button>
          ))}
        </div>
      )
    }

    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarHarness />
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts />
        </TopbarContributionProvider>,
      )
    })
    await flushPromises()

    const topbar = container.querySelector('[data-testid="access-topbar-probe"]') as HTMLElement
    expect(topbar.textContent).toContain('Applies to: Global, domain & project roles')
    expect(topbar.textContent).toContain('No pending changes')
    expect(findButton(topbar, 'Save pending changes')).toBeUndefined()

    await clickButton(container, 'Onboard users')
    const subjectInput = inputByPlaceholder(container, 'oidc-subject-or-upstream-user')!
    changeInput(subjectInput, 'topbar-user')
    expect(topbar.textContent).not.toContain('No pending changes')
    expect(findButton(topbar, 'Save pending changes')).toBeTruthy()
    expect(findButton(topbar, 'Discard')).toBeTruthy()

    await clickScopedButton(topbar, 'Discard')
    expect(subjectInput.value).toBe('')
    expect(topbar.textContent).toContain('No pending changes')

    changeInput(subjectInput, 'topbar-saved-user')
    await clickScopedButton(topbar, 'Save pending changes')
    await flushPromises()
    expect(apiMock.onboardAuthUser).toHaveBeenCalledWith(expect.objectContaining({ subject: 'topbar-saved-user' }))
    expect(topbar.textContent).toContain('No pending changes')

    // Topbar Save/Discard also operate cleanly on Edit User, Create service account, and Edit Account.
    await clickButton(container, 'Existing users')
    const userInspect = container.querySelector('section[aria-label="Selected user details"]')!
    await clickScopedButton(userInspect as HTMLElement, 'Edit')
    const userDisplayInput = container.querySelectorAll<HTMLInputElement>('#access-user-editor .access-form-grid input')[2]
    changeInput(userDisplayInput, 'Alice Topbar Edit')
    await clickScopedButton(topbar, 'Save pending changes')
    await flushPromises()
    expect(apiMock.updateAuthUser).toHaveBeenCalledWith('user-3', expect.objectContaining({ display_name: 'Alice Topbar Edit' }))

    await clickButton(container, 'Service accounts', true)
    await clickButton(container, 'Create service account')
    const accountNameCreate = inputByLabelText(container, 'Service account name')!
    changeInput(accountNameCreate, 'Topbar Created Account')
    await clickScopedButton(topbar, 'Save pending changes')
    await flushPromises()
    expect(apiMock.createAuthServiceAccount).toHaveBeenCalledWith(expect.objectContaining({ name: 'Topbar Created Account' }))
    await clickScopedButton(document.body, 'Close')
    await clickScopedButton(document.body, 'Close without copying')

    const nightlyEditBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Edit Nightly CI"]')!
    expect(nightlyEditBtn).toBeTruthy()
    await act(async () => { nightlyEditBtn.click() })
    const accountNameEdit = container.querySelector('#access-account-editor input') as HTMLInputElement
    changeInput(accountNameEdit, 'Nightly Topbar Saved')
    await clickScopedButton(topbar, 'Save pending changes')
    await flushPromises()
    expect(apiMock.updateAuthServiceAccount).toHaveBeenCalledWith('svc-1', expect.objectContaining({ name: 'Nightly Topbar Saved' }))

    await clickButton(container, 'Audit & review', true)
    expect(topbar.textContent).toContain('Applies to: Deployment & scoped audit')
    expect(topbar.textContent).toContain('No pending changes')
  })

  it('re-seeds Edit User immediately when switching directly from User A to User B (clean and after dirty guard)', async () => {
    const alice = {
      id: 'user-1',
      subject: 'alice',
      email: 'alice@example.com',
      display_name: 'Alice Admin',
      active: true,
      bindings: [{ id: 'b-1', user_id: 'user-1', scope_type: 'global' as const, role: 'system_admin', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }],
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    const bob = {
      id: 'user-2',
      subject: 'bob',
      email: 'bob@example.com',
      display_name: 'Bob Viewer',
      active: true,
      bindings: [{ id: 'b-2', user_id: 'user-2', scope_type: 'project' as const, scope_id: 'project-1', role: 'viewer', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }],
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    apiMock.listAuthUsers.mockResolvedValue({ users: [alice, bob], count: 2, total: 2 })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts={false} />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const aliceEdit = container.querySelector<HTMLButtonElement>('button[aria-label="Edit Alice Admin"]')!
    const bobEdit = container.querySelector<HTMLButtonElement>('button[aria-label="Edit Bob Viewer"]')!
    await act(async () => { aliceEdit.click() })
    let editorInputs = container.querySelectorAll<HTMLInputElement>('#access-user-editor .access-form-grid input')
    expect(editorInputs[0].value).toBe('alice')
    expect(editorInputs[2].value).toBe('Alice Admin')

    // Clean switch directly from Alice -> Bob must load Bob's fields and bindings.
    await act(async () => { bobEdit.click() })
    editorInputs = container.querySelectorAll<HTMLInputElement>('#access-user-editor .access-form-grid input')
    expect(editorInputs[0].value).toBe('bob')
    expect(editorInputs[1].value).toBe('bob@example.com')
    expect(editorInputs[2].value).toBe('Bob Viewer')
    expect(container.querySelector('#access-user-editor')?.textContent).not.toContain('System Admin')

    // Dirty switch from Bob -> Alice via Discard changes must load Alice's fields cleanly.
    changeInput(editorInputs[2], 'Bob Unsaved Edit')
    await act(async () => { aliceEdit.click() })
    expect(container.querySelector('[role="dialog"]')?.textContent).toContain('User editor has unsaved changes')
    await clickButton(container, 'Discard changes')
    editorInputs = container.querySelectorAll<HTMLInputElement>('#access-user-editor .access-form-grid input')
    expect(editorInputs[0].value).toBe('alice')
    expect(editorInputs[1].value).toBe('alice@example.com')
    expect(editorInputs[2].value).toBe('Alice Admin')
  })

  it('opens symmetric center-panel Edit Account from the table row while keeping Account Details read-only', async () => {
    await act(async () => {
      root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle={false} canManageUserBindings={false} canViewUserActivity={false} canManageServiceAccounts />)
    })
    await flushPromises()

    const rowEditBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Edit Nightly CI"]')
    expect(rowEditBtn).toBeTruthy()
    await act(async () => { rowEditBtn?.click() })

    const editor = container.querySelector('#access-account-editor') as HTMLElement | null
    expect(editor).toBeTruthy()
    expect(editor?.textContent).toContain('Edit account')
    expect(document.activeElement).toBe(editor?.querySelector('h4'))
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.querySelectorAll('input, select').length).toBe(0)

    const nameInput = editor?.querySelector('input') as HTMLInputElement
    changeInput(nameInput, 'Nightly CI Center')
    await clickScopedButton(editor as HTMLElement, 'Save changes')
    await flushPromises()

    expect(apiMock.updateAuthServiceAccount).toHaveBeenCalledWith('svc-1', expect.objectContaining({ name: 'Nightly CI Center' }))
    expect(container.querySelector('#access-account-editor')).toBeNull()
  })

  it('forwards summaryCounts while loading, emits updates via onCountsChange, and gates Domain feature policy by canManageSystem', async () => {
    const pendingUsers = deferred<{ users: []; count: number; total: number }>()
    const pendingAccounts = deferred<{ service_accounts: []; count: number }>()
    const pendingReview = deferred<{ generated_at: string; users: []; service_accounts: []; recent_denials: number }>()
    apiMock.listAuthUsers.mockReturnValueOnce(pendingUsers.promise)
    apiMock.listAuthServiceAccounts.mockReturnValueOnce(pendingAccounts.promise)
    apiMock.getAccessReview.mockReturnValueOnce(pendingReview.promise)
    const onCountsChange = vi.fn()
    await act(async () => {
      root.render(
        <AccessPage
          projects={projects}
          domains={domains}
          activeDomain={domains[0]}
          activeProject={projects[0]}
          canManageUserLifecycle
          canManageUserBindings
          canViewUserActivity
          canManageServiceAccounts
          canManageSystem={false}
          summaryCounts={{ users: 19, accounts: 4, reviewAttention: 2 }}
          onCountsChange={onCountsChange}
        />,
      )
    })

    const nav = container.querySelector('nav[aria-label="Access administration"]')!
    expect(nav.textContent).not.toContain('Domain feature policy')
    expect(nav.textContent).toContain('19')
    expect(nav.textContent).toContain('4')
    expect(nav.textContent).toContain('2')
    expect(onCountsChange).toHaveBeenCalledWith({ users: 19, accounts: 4, reviewAttention: 2 })

    await act(async () => {
      pendingUsers.resolve({ users: [], count: 0, total: 5 })
      pendingAccounts.resolve({ service_accounts: [], count: 0 })
      pendingReview.resolve({ generated_at: '', users: [], service_accounts: [], recent_denials: 0 })
    })
    await flushPromises()
    expect(onCountsChange).toHaveBeenLastCalledWith({ users: 5, accounts: 0, reviewAttention: undefined })
  })

  it('passes authoritative currentHash to cross-route helper links in Audit & review and Onboard users', async () => {
    window.location.hash = '#/dashboard?projectId=stale-proj'
    try {
      await act(async () => {
        root.render(
          <AccessPage
            projects={projects}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={projects[0]}
            canManageUserLifecycle
            canManageUserBindings
            canViewUserActivity
            canManageServiceAccounts={false}
            canAccessSecurityPolicies
            accessView="review"
            currentHash="#/access?accessView=review&projectId=project-2"
          />,
        )
      })
      await flushPromises()
      const matrixLink = Array.from(container.querySelectorAll<HTMLAnchorElement>('a')).find(
        link => link.textContent?.trim() === 'Open Roles & access matrix',
      )
      expect(matrixLink?.getAttribute('href')).toContain('setting=roles')
      expect(matrixLink?.getAttribute('href')).toContain('projectId=project-2')
      expect(matrixLink?.getAttribute('href')).not.toContain('stale-proj')
    } finally {
      window.location.hash = ''
    }
  })

  it('avoids duplicate binding keys on acknowledgement-only saves and resolves ids when removing bindings', async () => {
    const consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    try {
      apiMock.getAuthUser.mockResolvedValue({
        id: 'user-1',
        subject: 'alice',
        email: 'alice@example.com',
        display_name: 'Alice Admin',
        active: true,
        bindings: [
          { id: 'binding-1', user_id: 'user-1', scope_type: 'project', scope_id: 'project-1', role: 'editor', created_at: '', updated_at: '' },
          { id: 'server-domain-1', user_id: 'user-1', scope_type: 'domain', scope_id: 'domain-1', role: 'viewer', created_at: '', updated_at: '' },
          { id: 'server-proj-2', user_id: 'user-1', scope_type: 'project', scope_id: 'project-2', role: 'viewer', created_at: '', updated_at: '' },
        ],
        created_at: '',
        updated_at: '',
      })

      await act(async () => {
        root.render(<AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts={false} />)
      })
      await flushPromises()

      const aliceButton = findButton(container, 'Alice Admin')!
      await act(async () => aliceButton.click())
      await clickScopedButton(container.querySelector('#access-user-details')!, 'Edit')

      const editor = container.querySelector<HTMLElement>('#access-user-editor')!
      await clickScopedButton(editor, 'Add domain')
      await clickScopedButton(editor, 'Add project')
      const projectRows = Array.from(editor.querySelectorAll<HTMLElement>('.access-binding-draft-row')).filter(
        row => (row.querySelector('select') as HTMLSelectElement | null)?.value === 'project',
      )
      changeSelect(projectRows[1].querySelectorAll<HTMLSelectElement>('select')[1], 'project-2')

      // Keep server users list stale without ids so inspector renders the two acknowledgement-only grants.
      apiMock.listAuthUsers.mockResolvedValueOnce({
        users: [{
          id: 'user-1',
          subject: 'alice',
          email: 'alice@example.com',
          display_name: 'Alice Admin',
          active: true,
          bindings: [{ id: 'binding-1', user_id: 'user-1', scope_type: 'project', scope_id: 'project-1', role: 'editor', created_at: '', updated_at: '' }],
          created_at: '',
          updated_at: '',
        }],
        count: 1,
        total: 1,
      })
      await clickScopedButton(editor, 'Save changes')
      await flushPromises()

      const keyWarnings = consoleErrorSpy.mock.calls.filter(call => String(call[0]).includes('same key') || String(call[0]).includes('unique "key" prop'))
      expect(keyWarnings).toEqual([])
      expect(container.querySelectorAll('#access-user-details .access-binding-row')).toHaveLength(3)

      // Removing an acknowledgement-only binding fetches its server id before calling deleteAuthUserBinding.
      await clickScopedButton(container.querySelector('#access-user-details')!, 'Edit')
      const editorAfterSave = container.querySelector<HTMLElement>('#access-user-editor')!
      const removeButtons = Array.from(editorAfterSave.querySelectorAll<HTMLButtonElement>('.access-binding-draft-row button')).filter(
        button => button.textContent?.trim() === 'Remove',
      )
      await act(async () => removeButtons[1].click())
      await clickScopedButton(editorAfterSave, 'Save changes')
      await flushPromises()

      expect(apiMock.deleteAuthUserBinding).toHaveBeenCalledWith('user-1', 'server-domain-1')
    } finally {
      consoleErrorSpy.mockRestore()
    }
  })

  it('renders a single status alert in Edit Account and resets edit mode after Access review inspection', async () => {
    apiMock.getAccessReview.mockResolvedValue({
      generated_at: '2026-06-26T00:00:00Z',
      stale_after_days: 90,
      expiring_within_days: 14,
      users: [{ id: 'user-1', subject: 'alice', display_name: 'Alice Admin', active: true, global_roles: ['admin'], flags: ['stale'], bindings: [] }],
      service_accounts: [{ id: 'svc-1', name: 'Nightly CI', scopes: ['automation:*'], flags: ['expiring_soon'] }],
      summary: {},
      recent_denials: 0,
      recent_denial_window_hours: 24,
    })

    function Harness() {
      const [accessView, setAccessView] = useState<AccessView>('accounts')
      return (
        <NavigationGuardProvider>
          <AccessPage
            accessView={accessView}
            onViewChange={setAccessView}
            projects={projects}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={projects[0]}
            canManageUserLifecycle
            canManageUserBindings
            canViewUserActivity
            canManageServiceAccounts
          />
        </NavigationGuardProvider>
      )
    }

    await act(async () => root.render(<Harness />))
    await flushPromises()

    await clickScopedButton(container.querySelector('#access-account-details')!, 'Edit')
    const accountEditor = container.querySelector<HTMLElement>('#access-account-editor')!
    expect(accountEditor).toBeTruthy()
    changeInput(accountEditor.querySelector('input') as HTMLInputElement, '')
    await clickScopedButton(accountEditor, 'Save changes')
    expect(container.querySelectorAll('.access-alert.error')).toHaveLength(1)
    await clickScopedButton(accountEditor, 'Cancel')
    // Re-open clean edit mode, jump to Access review, inspect the same account, and confirm edit mode is closed.
    await clickScopedButton(container.querySelector('#access-account-details')!, 'Edit')
    expect(container.querySelector('#access-account-editor')).not.toBeNull()
    await clickButton(container, 'Audit & review', true)
    await clickButton(container, 'Access review', true)
    await flushPromises()
    await clickButton(container, 'Inspect account')
    await flushPromises()
    expect(container.querySelector('#access-account-editor')).toBeNull()
    expect(container.querySelector('#access-account-details')?.textContent).toContain('Nightly CI')

    // Same reset holds when Edit User is open before inspecting from Access review.
    await clickButton(container, 'Users', true)
    await flushPromises()
    await clickScopedButton(container.querySelector('#access-user-details')!, 'Edit')
    expect(container.querySelector('#access-user-editor')).not.toBeNull()
    await clickButton(container, 'Audit & review', true)
    await clickButton(container, 'Access review', true)
    await flushPromises()
    await clickButton(container, 'Inspect user')
    await flushPromises()
    expect(container.querySelector('#access-user-editor')).toBeNull()
    expect(container.querySelector('#access-user-details')?.textContent).toContain('Alice Admin')
  })

  it('guards navigation away while a newly issued API key has not been copied', async () => {
    const proceed = vi.fn()
    const writeText = vi.fn().mockResolvedValue(undefined)
    const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })

    function GuardedKeyHarness() {
      const { runGuarded } = useNavigationGuardRunner()
      return (
        <>
          <button type="button" onClick={() => runGuarded(proceed)}>Leave Access</button>
          <AccessPage
            accessView="create-account"
            projects={projects}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={projects[0]}
            canManageUserLifecycle
            canManageUserBindings
            canViewUserActivity
            canManageServiceAccounts
          />
        </>
      )
    }

    try {
      await act(async () => root.render(<NavigationGuardProvider><GuardedKeyHarness /></NavigationGuardProvider>))
      await flushPromises()

      changeInput(inputByPlaceholder(container, 'Nightly CI')!, 'Deploy Bot')
      await clickButton(container, 'Create account')
      await flushPromises()

      expect(document.body.querySelector('.access-issued-modal')).not.toBeNull()
      await clickButton(container, 'Leave Access')
      const guardDialog = document.body.querySelector<HTMLElement>('.unsaved-changes-modal')
      expect(guardDialog?.textContent).toContain('not been copied yet')
      expect(Array.from(guardDialog?.querySelectorAll('button') ?? []).some(button => button.textContent?.trim() === 'Save changes')).toBe(false)
      expect(proceed).not.toHaveBeenCalled()

      await clickScopedButton(guardDialog!, 'Keep editing')
      await act(async () => {
        document.body.querySelector<HTMLButtonElement>('.access-issued-key-box button')?.click()
      })
      await flushPromises()
      expect(writeText).toHaveBeenCalledTimes(1)

      await clickButton(container, 'Leave Access')
      expect(document.body.querySelector('.unsaved-changes-modal')).toBeNull()
      expect(proceed).toHaveBeenCalledTimes(1)
    } finally {
      if (originalClipboard) {
        Object.defineProperty(navigator, 'clipboard', originalClipboard)
      } else {
        Reflect.deleteProperty(navigator, 'clipboard')
      }
    }
  })

  it('integrates AccessRightRail (Details -> Help -> Configured jump) and skips getSystemSettings without canManageSystem', async () => {
    const onDestinationChange = vi.fn()
    await act(async () => {
      root.render(
        <AccessPage
          projects={projects}
          domains={domains}
          canManageUserLifecycle
          canManageUserBindings
          canViewUserActivity
          canManageServiceAccounts
          canManageSystem={false}
          onDestinationChange={onDestinationChange}
        />,
      )
    })
    await flushPromises()

    expect(apiMock.getSystemSettings).not.toHaveBeenCalled()

    await act(async () => {
      root.render(
        <AccessPage
          projects={projects}
          domains={domains}
          canManageUserLifecycle
          canManageUserBindings
          canViewUserActivity
          canManageServiceAccounts
          canManageSystem={true}
          onDestinationChange={onDestinationChange}
        />,
      )
    })
    await flushPromises()
    expect(apiMock.getSystemSettings).toHaveBeenCalledTimes(1)

    const rail = container.querySelector('[data-testid="access-right-rail"]')!
    expect(rail).toBeTruthy()
    const searchInput = container.querySelector<HTMLInputElement>('input[placeholder="name, email, role, scope"]')!
    await act(async () => {
      searchInput.focus()
      searchInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })

    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('User Directory Filters')

    const aliceButton = findButton(container, 'Alice Admin')!
    await act(async () => { aliceButton.click() })
    const tabs = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs.find(t => t.textContent?.trim() === 'Details')?.getAttribute('aria-selected')).toBe('true')

    const configuredTab = tabs.find(t => t.textContent?.includes('Configured'))!
    await act(async () => { configuredTab.click() })
    const authJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="auth.mode"] button.settings-configured-jump')!
    await act(async () => { authJump.click() })
    expect(onDestinationChange).toHaveBeenCalledWith('authentication', 'field-jump:auth.mode')

    // Jumping to Access review queue switches view, highlights row, shows Help, and focuses heading.
    const reviewJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="access.identity.review"] button.settings-configured-jump')!
    await act(async () => { reviewJump.click() })
    await flushPromises()
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(document.activeElement).toBe(container.querySelector('[data-access-section-heading="review"]'))
    expect(rail.querySelector('[data-setting-entry="access.identity.review"]')?.classList.contains('selected')).toBe(true)
    const helpTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(t => t.textContent?.trim() === 'Help')!
    await act(async () => { helpTab.click() })
    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('access.identity.review')
  })

  it('avoids false Unsaved badges on untouched account expiry/rotation edits and clears field help on Cancel', async () => {
    apiMock.listAuthServiceAccounts.mockResolvedValue({
      service_accounts: [
        {
          id: 'svc-exp',
          name: 'Expiring CI',
          description: 'Has expiration, zero rotation',
          active: true,
          global_roles: ['viewer'],
          project_roles: { 'project-1': ['editor'] },
          scopes: ['tests:run'],
          expires_at: '2027-06-01T12:00:00Z',
          rotation_interval_days: 0,
          created_at: '2026-05-16T00:00:00Z',
          updated_at: '2026-05-18T00:00:00Z',
        },
      ],
      count: 1,
    })

    await act(async () => {
      root.render(
        <AccessPage
          accessView="accounts"
          projects={projects}
          domains={domains}
          canManageUserLifecycle
          canManageUserBindings
          canViewUserActivity
          canManageServiceAccounts
        />,
      )
    })
    await flushPromises()

    await clickScopedButton(container.querySelector('.access-accounts-table')!, 'Edit')
    const rail = container.querySelector('[data-testid="access-right-rail"]')!
    const expiryInput = container.querySelector<HTMLInputElement>('[data-setting-field="access.accounts.expires_at"] input')!
    await act(async () => {
      expiryInput.focus()
      expiryInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('access.accounts.expires_at')
    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).not.toContain('Unsaved')

    const rotationInput = container.querySelector<HTMLInputElement>('[data-setting-field="access.accounts.rotation_days"] input')!
    await act(async () => {
      rotationInput.focus()
      rotationInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('Not scheduled')
    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).not.toContain('Unsaved')

    await clickScopedButton(container.querySelector('#access-account-editor')!, 'Cancel')
    expect(rail.querySelector('[data-testid="settings-field-help"]')).toBeNull()
    expect(rail.querySelector('[data-testid="settings-panel-help"]')).toBeTruthy()
  })

  it('normalizes unpermitted controlled accessView cleanly in one step, hides unauthorized JSX, and keeps untouched preset clean across late activeProject hydration', async () => {
    await act(async () => {
      root.render(
        <AccessPage
          projects={projects}
          domains={domains}
          canManageUserLifecycle={false}
          canManageUserBindings
          canViewUserActivity
          canManageServiceAccounts={false}
        />,
      )
    })
    await flushPromises()

    const nav = container.querySelector('nav[aria-label="Access administration"]')!
    expect(nav.textContent).toContain('Users')
    expect(nav.textContent).toContain('Audit & review')
    expect(nav.textContent).not.toContain('Service accounts')

    const onViewChangeCreate = vi.fn()
    await act(async () => {
      root.render(
        <AccessPage
          key="controlled-create-account"
          accessView="create-account"
          onViewChange={onViewChangeCreate}
          projects={projects}
          domains={domains}
          canManageUserLifecycle={false}
          canManageUserBindings
          canViewUserActivity
          canManageServiceAccounts={false}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('[aria-label="Service accounts access workspace"]')).toBeNull()
    expect(onViewChangeCreate).toHaveBeenCalledTimes(1)
    expect(onViewChangeCreate).toHaveBeenCalledWith('users', { replace: true })

    const onViewChangeReview = vi.fn()
    await act(async () => {
      root.render(
        <AccessPage
          key="controlled-review"
          accessView="review"
          onViewChange={onViewChangeReview}
          projects={projects}
          domains={domains}
          canManageUserLifecycle={false}
          canManageUserBindings={false}
          canViewUserActivity
          canManageServiceAccounts={false}
        />,
      )
    })
    await flushPromises()
    expect(Array.from(container.querySelectorAll('a')).some(a => a.textContent?.trim() === 'Open Roles & access matrix')).toBe(false)
    expect(onViewChangeReview).toHaveBeenCalledTimes(1)
    expect(onViewChangeReview).toHaveBeenCalledWith('events', { replace: true })

    apiMock.getAuthUserActivity.mockClear()
    const onViewChangeUsage = vi.fn()
    await act(async () => {
      root.render(
        <AccessPage
          key="controlled-usage-denied"
          accessView="usage"
          onViewChange={onViewChangeUsage}
          projects={projects}
          domains={domains}
          canManageUserLifecycle={false}
          canManageUserBindings
          canViewUserActivity={false}
          canManageServiceAccounts={false}
        />,
      )
    })
    await flushPromises()
    expect(apiMock.getAuthUserActivity).not.toHaveBeenCalled()
    expect(container.querySelector('[aria-label="Activity access workspace"]')).toBeNull()
    expect(onViewChangeUsage).toHaveBeenCalledTimes(1)
    expect(onViewChangeUsage).toHaveBeenCalledWith('users', { replace: true })

    const onViewChangeUsersDenied = vi.fn()
    await act(async () => {
      root.render(
        <AccessPage
          key="controlled-users-denied"
          accessView="users"
          onViewChange={onViewChangeUsersDenied}
          projects={projects}
          domains={domains}
          canManageUserLifecycle={false}
          canManageUserBindings={false}
          canViewUserActivity={false}
          canManageServiceAccounts
          canViewAudit
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('[aria-label="Users access workspace"]')).toBeNull()
    expect(onViewChangeUsersDenied).toHaveBeenCalledTimes(1)
    expect(onViewChangeUsersDenied).toHaveBeenCalledWith('accounts', { replace: true })
    expect(container.querySelector('nav[aria-label="Access administration"]')?.textContent).toContain('Governance audit')

    // Late activeProject hydration on an untouched Create service account or Onboard users form must not mark it dirty.
    await act(async () => {
      root.render(
        <NavigationGuardProvider key="late-project-hydration">
          <AccessPage
            accessView="create-account"
            projects={[]}
            domains={[]}
            activeDomain={null}
            activeProject={null}
            canManageUserLifecycle={false}
            canManageUserBindings={false}
            canViewUserActivity={false}
            canManageServiceAccounts
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    await act(async () => {
      root.render(
        <NavigationGuardProvider key="late-project-hydration">
          <AccessPage
            accessView="create-account"
            projects={projects}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={projects[0]}
            canManageUserLifecycle={false}
            canManageUserBindings={false}
            canViewUserActivity={false}
            canManageServiceAccounts
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const rail = container.querySelector('[data-testid="access-right-rail"]')!
    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    await act(async () => { configuredTab.click() })
    expect(rail.textContent).not.toContain('Unsaved')

    await clickButton(container, 'Existing accounts')
    expect(container.querySelector('[role="dialog"]')).toBeNull()

    await act(async () => {
      root.render(
        <NavigationGuardProvider key="late-project-hydration-onboard">
          <AccessPage
            accessView="onboard"
            projects={[]}
            domains={[]}
            activeDomain={null}
            activeProject={null}
            canManageUserLifecycle
            canManageUserBindings
            canViewUserActivity={false}
            canManageServiceAccounts={false}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    const initialOnboardScopeSelect = Array.from(container.querySelectorAll('.access-binding-draft-row label'))
      .find(label => label.querySelector('span')?.textContent === 'Scope')
      ?.querySelector<HTMLSelectElement>('select')
    expect(initialOnboardScopeSelect?.value).toBe('global')

    await act(async () => {
      root.render(
        <NavigationGuardProvider key="late-project-hydration-onboard">
          <AccessPage
            accessView="onboard"
            projects={[]}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={null}
            canManageUserLifecycle
            canManageUserBindings
            canViewUserActivity={false}
            canManageServiceAccounts={false}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    const domainHydratedScopeSelect = Array.from(container.querySelectorAll('.access-binding-draft-row label'))
      .find(label => label.querySelector('span')?.textContent === 'Scope')
      ?.querySelector<HTMLSelectElement>('select')
    expect(domainHydratedScopeSelect?.value).toBe('domain')

    await act(async () => {
      root.render(
        <NavigationGuardProvider key="late-project-hydration-onboard">
          <AccessPage
            accessView="onboard"
            projects={projects}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={projects[0]}
            canManageUserLifecycle
            canManageUserBindings
            canViewUserActivity={false}
            canManageServiceAccounts={false}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const hydratedOnboardLabels = Array.from(container.querySelectorAll('.access-binding-draft-row label'))
    const hydratedScopeSelect = hydratedOnboardLabels
      .find(label => label.querySelector('span')?.textContent === 'Scope')
      ?.querySelector<HTMLSelectElement>('select')
    const hydratedProjectSelect = hydratedOnboardLabels
      .find(label => label.querySelector('span')?.textContent === 'Project')
      ?.querySelector<HTMLSelectElement>('select')
    expect(hydratedScopeSelect?.value).toBe('project')
    expect(hydratedProjectSelect?.value).toBe(projects[0].id)

    const onboardRail = container.querySelector('[data-testid="access-right-rail"]')!
    const onboardConfiguredTab = Array.from(onboardRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    await act(async () => { onboardConfiguredTab.click() })
    expect(onboardRail.textContent).not.toContain('Unsaved')
    await clickButton(container, 'Existing users')
    expect(container.querySelector('[role="dialog"]')).toBeNull()

    // Audit events fetch failure must display 'Audit events unavailable' in the header rather than '0 events loaded',
    // and singular count renders '1 event loaded'.
    apiMock.getAuthUserActivity.mockRejectedValueOnce(new Error('activity service down'))
    await act(async () => {
      root.render(
        <AccessPage
          key="events-load-failure"
          accessView="events"
          projects={projects}
          domains={domains}
          canManageUserLifecycle={false}
          canManageUserBindings={false}
          canViewUserActivity
          canManageServiceAccounts={false}
        />,
      )
    })
    await flushPromises()
    const eventsSubtitle = container.querySelector('.access-panel-header p')?.textContent
    expect(eventsSubtitle).toBe('Audit events unavailable')
    expect(eventsSubtitle).not.toContain('0 events loaded')

    apiMock.getAuthUserActivity.mockResolvedValueOnce({
      events: [{
        id: 'evt-single',
        action: 'auth.user.update',
        actor_type: 'user',
        actor_subject: 'alice',
        resource_type: 'user',
        resource_id: 'u-1',
        status: 'success',
        created_at: '2026-05-16T12:00:00Z',
      }],
      has_more: false,
      usage: { by_user: [], by_domain: [] },
    })
    await act(async () => {
      root.render(
        <AccessPage
          key="events-single-count"
          accessView="events"
          projects={projects}
          domains={domains}
          canManageUserLifecycle={false}
          canManageUserBindings={false}
          canViewUserActivity
          canManageServiceAccounts={false}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('.access-panel-header p')?.textContent).toBe('1 event loaded')

    // Service-accounts attention banner hides 'Open access review' when canViewUserActivity is false.
    apiMock.getAccessReview.mockResolvedValueOnce({
      generated_at: '2026-05-16T12:00:00Z',
      users: [],
      service_accounts: [{ id: 'svc-1', name: 'CI', reason: 'no rotation', reasons: ['no rotation'] }],
      recent_denials: 1,
    })
    await act(async () => {
      root.render(
        <AccessPage
          key="accounts-attention-without-activity"
          accessView="accounts"
          projects={projects}
          domains={domains}
          canManageUserLifecycle
          canManageUserBindings
          canViewUserActivity={false}
          canManageServiceAccounts
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('.access-attention-banner')?.textContent).toContain('service account(s) have review findings')
    expect(findButton(container, 'Open access review')).toBeUndefined()

    // While effectiveAccessLoading is true, AccessPage holds the requested view without calling onViewChange or API endpoints.
    vi.clearAllMocks()
    const onViewChangeWhileLoading = vi.fn()
    await act(async () => {
      root.render(
        <AccessPage
          key="effective-access-loading"
          accessView="events"
          onViewChange={onViewChangeWhileLoading}
          projects={projects}
          domains={domains}
          canManageUserLifecycle={false}
          canManageUserBindings={false}
          canViewUserActivity={false}
          canManageServiceAccounts={false}
          effectiveAccessLoading
        />,
      )
    })
    await flushPromises()
    expect(container.textContent).toContain('Loading Access permissions…')
    expect(onViewChangeWhileLoading).not.toHaveBeenCalled()
    expect(apiMock.getAuthUserActivity).not.toHaveBeenCalled()
    expect(apiMock.listAuthUsers).not.toHaveBeenCalled()
    expect(apiMock.listAuthServiceAccounts).not.toHaveBeenCalled()
  })

  it('validates Access forms after blur or submit, focuses first invalid input on failed submit, and adds table region/row-action a11y', async () => {
    await act(async () => {
      root.render(
        <AccessPage
          projects={projects}
          domains={domains}
          activeDomain={domains[0]}
          activeProject={projects[0]}
          canManageUserLifecycle
          canManageUserBindings
          canViewUserActivity
          canManageServiceAccounts
        />,
      )
    })
    await flushPromises()

    // Scrollable region & scope="col" headers on Users table.
    const usersRegion = container.querySelector<HTMLElement>('.access-table-wrap')!
    expect(usersRegion.getAttribute('tabindex')).toBe('0')
    expect(usersRegion.getAttribute('role')).toBe('region')
    const usersCaptionId = usersRegion.getAttribute('aria-labelledby')!
    expect(document.getElementById(usersCaptionId)?.textContent).toBe('Users')
    expect(usersRegion.querySelectorAll('thead th[scope="col"]')).toHaveLength(10)

    // Disambiguated Service accounts row actions.
    await clickButton(container, 'Service accounts', true)
    expect(container.querySelector('button[aria-label="Rotate key for Nightly CI"]')).not.toBeNull()
    expect(container.querySelector('button[aria-label="Delete Nightly CI"]')).not.toBeNull()
    const accountsRegion = container.querySelector<HTMLElement>('.access-table-wrap')!
    expect(accountsRegion.getAttribute('tabindex')).toBe('0')
    expect(accountsRegion.getAttribute('role')).toBe('region')
    expect(document.getElementById(accountsRegion.getAttribute('aria-labelledby')!)?.textContent).toBe('Service accounts')

    // Onboard users: no premature errors mid-typing, error appears on blur, clears immediately when valid,
    // and Create user stays enabled to highlight & focus missing required Subject on failed submit.
    await clickButton(container, 'Users', true)
    await clickButton(container, 'Onboard users')

    const subjectInput = inputByLabelText(container, 'Subject')!
    const emailInput = inputByLabelText(container, 'Email')!
    expect(subjectInput.getAttribute('aria-invalid')).toBe('false')
    expect(emailInput.getAttribute('aria-invalid')).toBe('false')
    expect(emailInput.getAttribute('type')).toBe('email')
    expect(emailInput.getAttribute('autocomplete')).toBe('email')

    await act(async () => {
      emailInput.focus()
      changeInput(emailInput, 'not-an-email')
    })
    expect(emailInput.getAttribute('aria-invalid')).toBe('false')
    expect(container.textContent).not.toContain('Enter a valid email address.')

    await act(async () => {
      emailInput.blur()
    })
    expect(emailInput.getAttribute('aria-invalid')).toBe('true')
    const emailErrorId = emailInput.getAttribute('aria-describedby')!
    expect(emailErrorId).toBeTruthy()
    expect(document.getElementById(emailErrorId)?.textContent).toContain('Enter a valid email address.')

    changeInput(emailInput, 'valid@example.com')
    expect(emailInput.getAttribute('aria-invalid')).toBe('false')
    expect(emailInput.getAttribute('aria-describedby')).toBeNull()

    const createUserBtn = findButton(container, 'Create user')!
    expect(createUserBtn.disabled).toBe(false)
    await act(async () => {
      createUserBtn.click()
    })
    expect(apiMock.onboardAuthUser).not.toHaveBeenCalled()
    expect(subjectInput.getAttribute('aria-invalid')).toBe('true')
    expect(document.activeElement).toBe(subjectInput)

    // Create service account: purpose preset exposes aria-pressed, and post-blur contact validation.
    await clickButton(container, 'Service accounts', true)
    await clickButton(container, 'Create service account')
    const activePreset = container.querySelector<HTMLButtonElement>('.access-preset-card[aria-pressed="true"]')
    expect(activePreset?.textContent).toContain('CI runner')

    const contactInput = inputByLabelText(container, 'Contact email')!
    await act(async () => {
      contactInput.focus()
      changeInput(contactInput, 'bad-contact')
    })
    expect(contactInput.getAttribute('aria-invalid')).toBe('false')
    await act(async () => {
      contactInput.blur()
    })
    expect(contactInput.getAttribute('aria-invalid')).toBe('true')

    const createAccountBtn = findButton(container, 'Create account')!
    expect(createAccountBtn.disabled).toBe(false)
    await act(async () => {
      createAccountBtn.click()
    })
    expect(apiMock.createAuthServiceAccount).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(contactInput)
    const statusBanner = container.querySelector('.access-alert.error')
    expect(statusBanner?.getAttribute('role')).toBe('alert')
  })

  it('defers AccessIssuedKeyModal until UnsavedChangesModal unmounts, transitions create-account to accounts on guarded cross-page save, and joins in-flight creation', async () => {
    const proceedCrossPage = vi.fn()
    function CrossPageHarness() {
      const { runGuarded } = useNavigationGuardRunner()
      const [accessView, setAccessView] = useState<AccessView>('create-account')
      return (
        <div>
          <button type="button" onClick={() => runGuarded(proceedCrossPage)}>Go to Settings</button>
          <AccessPage
            projects={projects}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={projects[0]}
            canManageUserLifecycle
            canManageUserBindings
            canViewUserActivity
            canManageServiceAccounts
            accessView={accessView}
            onViewChange={next => runGuarded(() => setAccessView(next), ['access-uncopied-issued-key'])}
          />
        </div>
      )
    }

    await act(async () => {
      root.render(<NavigationGuardProvider><CrossPageHarness /></NavigationGuardProvider>)
    })
    await flushPromises()
    const accountNameInput = inputByLabelText(container, 'Service account name')!
    changeInput(accountNameInput, 'Cross-page key')

    const slowAccountsRefresh = deferred<{ service_accounts: Array<Record<string, unknown>> }>()
    apiMock.listAuthServiceAccounts.mockImplementationOnce(() => slowAccountsRefresh.promise)

    await clickButton(container, 'Go to Settings')
    expect(container.querySelector('.unsaved-changes-modal')).not.toBeNull()
    await clickButton(container, 'Save changes')

    // While accounts reload is in flight inside UnsavedChangesModal, AccessIssuedKeyModal must NOT mount prematurely.
    expect(container.querySelector('dialog.access-issued-modal')).toBeNull()

    await act(async () => {
      slowAccountsRefresh.resolve({
        service_accounts: [{ id: 'svc-created', name: 'Cross-page key', active: true, global_roles: ['viewer'], scopes: ['results:read'] }],
      })
    })
    await flushPromises()

    // Navigation was held on Access (never discarded the one-time key), subview transitioned from create-account -> accounts, and AccessIssuedKeyModal opens cleanly.
    expect(proceedCrossPage).not.toHaveBeenCalled()
    expect(container.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(container.querySelector('.access-accounts-table')).not.toBeNull()
    expect(findButton(container, 'Existing accounts')?.getAttribute('aria-selected')).toBe('true')
    const issuedDialog = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')
    expect(issuedDialog).not.toBeNull()
    expect(issuedDialog?.open).toBe(true)
    expect(document.activeElement?.textContent).toBe('Copy key')

    // Copy and close modal cleanly.
    const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn().mockResolvedValue(undefined) },
    })
    try {
      await act(async () => {
        findButton(issuedDialog!, 'Copy key')?.click()
      })
      await act(async () => {
        findButton(issuedDialog!, 'Close')?.click()
      })
      expect(container.querySelector('dialog.access-issued-modal')).toBeNull()
    } finally {
      if (originalClipboard) {
        Object.defineProperty(navigator, 'clipboard', originalClipboard)
      } else {
        Reflect.deleteProperty(navigator, 'clipboard')
      }
    }

    // Now test in-flight creation awaited when Save changes is clicked mid-request.
    await clickButton(container, 'Create service account')
    const secondNameInput = inputByLabelText(container, 'Service account name')!
    changeInput(secondNameInput, 'In-flight key')
    const slowCreate = deferred<Record<string, unknown>>()
    apiMock.createAuthServiceAccount.mockImplementationOnce(() => slowCreate.promise)
    const callsBefore = apiMock.createAuthServiceAccount.mock.calls.length

    await act(async () => {
      findButton(container, 'Create account')?.click()
    })
    await clickButton(container, 'Go to Settings')
    expect(container.querySelector('.unsaved-changes-modal')).not.toBeNull()
    await clickButton(container, 'Save changes')
    expect(container.textContent).not.toContain('Save did not complete')

    await act(async () => {
      slowCreate.resolve({
        service_account: { id: 'svc-2', name: 'In-flight key', active: true, global_roles: ['viewer'], scopes: ['results:read'] },
        api_key: 'apex_in_flight_secret',
      })
    })
    await flushPromises()
    expect(apiMock.createAuthServiceAccount).toHaveBeenCalledTimes(callsBefore + 1)
    expect(container.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(container.querySelector('.access-accounts-table')).not.toBeNull()
    expect(container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')?.open).toBe(true)
  })

  it('handles mid-prompt resolution before Save/Keep editing, Discard mid-flight without yanking tabs, and blocks navigation during slow loadAccounts', async () => {
    const proceedCrossPage = vi.fn()
    function RaceHarness() {
      const { runGuarded } = useNavigationGuardRunner()
      const [accessView, setAccessView] = useState<AccessView>('create-account')
      return (
        <div>
          <button type="button" onClick={() => runGuarded(proceedCrossPage)}>Leave for Settings</button>
          <AccessPage
            projects={projects}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={projects[0]}
            canManageUserLifecycle
            canManageUserBindings
            canViewUserActivity
            canManageServiceAccounts
            accessView={accessView}
            onViewChange={next => runGuarded(() => setAccessView(next), ['access-uncopied-issued-key'])}
          />
        </div>
      )
    }

    await act(async () => {
      root.render(<NavigationGuardProvider><RaceHarness /></NavigationGuardProvider>)
    })
    await flushPromises()

    // 1) Request resolves while UnsavedChangesModal is already open BEFORE Save changes is clicked:
    const name1 = inputByLabelText(container, 'Service account name')!
    changeInput(name1, 'Settled under prompt')
    const createBeforeSave = deferred<Record<string, unknown>>()
    apiMock.createAuthServiceAccount.mockImplementationOnce(() => createBeforeSave.promise)
    await act(async () => { findButton(container, 'Create account')?.click() })
    await clickButton(container, 'Leave for Settings')
    expect(container.querySelector('.unsaved-changes-modal')).not.toBeNull()
    await act(async () => {
      createBeforeSave.resolve({
        service_account: { id: 'svc-settled', name: 'Settled under prompt', active: true, global_roles: ['viewer'], scopes: ['results:read'] },
        api_key: 'apex_settled_key',
      })
    })
    await flushPromises()
    // Now click Save changes -> NavigationGuard holds off-page navigation, switches to Existing accounts, and opens AccessIssuedKeyModal.
    await clickButton(container, 'Save changes')
    await flushPromises()
    expect(proceedCrossPage).not.toHaveBeenCalled()
    expect(container.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(container.querySelector('.access-accounts-table')).not.toBeNull()
    expect(container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')?.open).toBe(true)

    // Copy/close key modal cleanly before next scenario.
    const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn().mockResolvedValue(undefined) } })
    try {
      const dialog = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')!
      await act(async () => { findButton(dialog, 'Copy key')?.click() })
      await act(async () => { findButton(dialog, 'Close')?.click() })
    } finally {
      if (originalClipboard) Object.defineProperty(navigator, 'clipboard', originalClipboard)
      else Reflect.deleteProperty(navigator, 'clipboard')
    }

    // 2) Discard changes mid-flight cancels post-resolve tab switch / key modal yanking.
    await clickButton(container, 'Create service account')
    const name2 = inputByLabelText(container, 'Service account name')!
    changeInput(name2, 'Discarded mid-flight')
    const discardInFlight = deferred<Record<string, unknown>>()
    apiMock.createAuthServiceAccount.mockImplementationOnce(() => discardInFlight.promise)
    await act(async () => { findButton(container, 'Create account')?.click() })
    await clickButton(container, 'Users', true)
    expect(container.querySelector('.unsaved-changes-modal')).not.toBeNull()
    await clickButton(container, 'Discard changes')
    expect(container.querySelector('section[aria-label="Users access workspace"]')).not.toBeNull()

    await act(async () => {
      discardInFlight.resolve({
        service_account: { id: 'svc-discarded', name: 'Discarded mid-flight', active: true, global_roles: ['viewer'], scopes: ['results:read'] },
        api_key: 'apex_discarded_key',
      })
    })
    await flushPromises()
    expect(container.querySelector('section[aria-label="Users access workspace"]')).not.toBeNull()
    expect(container.querySelector('dialog.access-issued-modal')).toBeNull()

    // 3) Cross-page navigation during slow loadAccounts after direct creation is blocked by Issued API key guard.
    await clickButton(container, 'Service accounts', true)
    await clickButton(container, 'Create service account')
    const name3 = inputByLabelText(container, 'Service account name')!
    changeInput(name3, 'Slow reload key')
    const slowReload = deferred<{ service_accounts: Array<Record<string, unknown>> }>()
    apiMock.listAuthServiceAccounts.mockImplementationOnce(() => slowReload.promise)
    await act(async () => { findButton(container, 'Create account')?.click() })
    await flushPromises()
    expect(container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')?.open).toBe(true)
    await clickButton(container, 'Leave for Settings')
    expect(proceedCrossPage).not.toHaveBeenCalled()
    expect(container.querySelector('.unsaved-changes-modal')?.textContent).toContain('This one-time API key has not been copied yet')
    await clickButton(container, 'Keep editing')
    await act(async () => { slowReload.resolve({ service_accounts: [] }) })
    await flushPromises()
  })

  it('handles settled-under-prompt Discard cleanly, settled Keep editing, Discard -> re-open -> Save awaiting prior request, and Right Rail cross-page jump from create-account', async () => {
    const proceedCrossPage = vi.fn()
    const onDestinationChange = vi.fn()
    function FullRaceHarness() {
      const { runGuarded } = useNavigationGuardRunner()
      const [accessView, setAccessView] = useState<AccessView>('create-account')
      return (
        <div>
          <button type="button" onClick={() => runGuarded(proceedCrossPage)}>Leave for Settings</button>
          <AccessPage
            projects={projects}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={projects[0]}
            canManageUserLifecycle
            canManageUserBindings
            canViewUserActivity
            canManageServiceAccounts
            canManageSystem
            accessView={accessView}
            onViewChange={next => runGuarded(() => setAccessView(next), ['access-uncopied-issued-key'])}
            onDestinationChange={onDestinationChange}
          />
        </div>
      )
    }

    await act(async () => {
      root.render(<NavigationGuardProvider><FullRaceHarness /></NavigationGuardProvider>)
    })
    await flushPromises()

    const copyAndClose = async () => {
      const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn().mockResolvedValue(undefined) } })
      try {
        const dialog = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')!
        await act(async () => { findButton(dialog, 'Copy key')?.click() })
        await act(async () => { findButton(dialog, 'Close')?.click() })
      } finally {
        if (originalClipboard) Object.defineProperty(navigator, 'clipboard', originalClipboard)
        else Reflect.deleteProperty(navigator, 'clipboard')
      }
    }

    // 1) Direct create settles under open cross-page prompt -> Keep editing transitions to accounts & reveals key cleanly.
    changeInput(inputByLabelText(container, 'Service account name')!, 'Keep editing settle')
    const settleKeep = deferred<Record<string, unknown>>()
    apiMock.createAuthServiceAccount.mockImplementationOnce(() => settleKeep.promise)
    await act(async () => { findButton(container, 'Create account')?.click() })
    await clickButton(container, 'Leave for Settings')
    await act(async () => {
      settleKeep.resolve({
        service_account: { id: 'svc-keep', name: 'Keep editing settle', active: true, global_roles: ['viewer'], scopes: ['results:read'] },
        api_key: 'apex_keep_key',
      })
    })
    await flushPromises()
    await clickButton(container, 'Keep editing')
    await flushPromises()
    expect(container.querySelector('.access-accounts-table')).not.toBeNull()
    expect(container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')?.open).toBe(true)
    await copyAndClose()

    // 2) Direct create settles under open cross-page prompt -> Discard changes proceeds immediately without phantom Issued API key prompt.
    await clickButton(container, 'Create service account')
    changeInput(inputByLabelText(container, 'Service account name')!, 'Settled then discard')
    const settleDiscard = deferred<Record<string, unknown>>()
    apiMock.createAuthServiceAccount.mockImplementationOnce(() => settleDiscard.promise)
    await act(async () => { findButton(container, 'Create account')?.click() })
    await clickButton(container, 'Leave for Settings')
    await act(async () => {
      settleDiscard.resolve({
        service_account: { id: 'svc-sd', name: 'Settled then discard', active: true, global_roles: ['viewer'], scopes: ['results:read'] },
        api_key: 'apex_sd_key',
      })
    })
    await flushPromises()
    await clickButton(container, 'Discard changes')
    await flushPromises()
    expect(container.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(container.querySelector('dialog.access-issued-modal')).toBeNull()
    expect(proceedCrossPage).toHaveBeenCalledTimes(1)

    // 3) Discard while request #1 is in flight -> re-open Create service account -> Save changes while #1 still in flight:
    //    must wait cleanly for #1 and save draft #2 without joining the discarded tracker or throwing a false validation error.
    changeInput(inputByLabelText(container, 'Service account name')!, 'First discarded wire')
    const firstSlow = deferred<Record<string, unknown>>()
    apiMock.createAuthServiceAccount.mockImplementationOnce(() => firstSlow.promise)
    await act(async () => { findButton(container, 'Create account')?.click() })
    await clickButton(container, 'Users', true)
    await clickButton(container, 'Discard changes')
    expect(container.querySelector('section[aria-label="Users access workspace"]')).not.toBeNull()

    await clickButton(container, 'Service accounts', true)
    await clickButton(container, 'Create service account')
    changeInput(inputByLabelText(container, 'Service account name')!, 'Second awaited draft')
    const secondDeferred = deferred<Record<string, unknown>>()
    apiMock.createAuthServiceAccount.mockImplementationOnce(() => secondDeferred.promise)

    await clickButton(container, 'Leave for Settings')
    await clickButton(container, 'Save changes')
    expect(container.textContent).not.toContain('Save did not complete')

    await act(async () => {
      firstSlow.resolve({
        service_account: { id: 'svc-1w', name: 'First discarded wire', active: true, global_roles: ['viewer'], scopes: ['results:read'] },
        api_key: 'apex_first_key',
      })
    })
    await flushPromises()

    await act(async () => {
      secondDeferred.resolve({
        service_account: { id: 'svc-2w', name: 'Second awaited draft', active: true, global_roles: ['viewer'], scopes: ['results:read'] },
        api_key: 'apex_second_key',
      })
    })
    await flushPromises()
    const modalText = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')?.textContent || ''
    expect(modalText).toContain('apex_second_key')
    await copyAndClose()

    // 4) Cross-page jump from Right Rail Configured tab (auth.mode) on dirty create-account holds navigation & opens modal cleanly.
    await clickButton(container, 'Create service account')
    changeInput(inputByLabelText(container, 'Service account name')!, 'Configured jump key')
    const rail = container.querySelector<HTMLElement>('[data-testid="access-right-rail"]')!
    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(t => t.textContent?.includes('Configured'))!
    await act(async () => { configuredTab.click() })
    const authJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="auth.mode"] button.settings-configured-jump')!
    await act(async () => { authJump.click() })
    expect(container.querySelector('.unsaved-changes-modal')).not.toBeNull()
    await clickButton(container, 'Save changes')
    await flushPromises()
    expect(onDestinationChange).not.toHaveBeenCalled()
    expect(apiMock.createAuthServiceAccount).toHaveBeenLastCalledWith(expect.objectContaining({ name: 'Configured jump key' }))
    expect(container.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(container.querySelector('.access-accounts-table')).not.toBeNull()
    expect(container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')?.textContent).toContain('srk_created_key')
  })

  it('suppresses create errors when an in-flight user or service-account save is discarded', async () => {
    const createDeferred = <T,>() => {
      let reject!: (error: Error) => void
      const promise = new Promise<T>((_resolve, rej) => { reject = rej })
      return { promise, reject }
    }

    function GuardedAccess({ initial }: { initial: AccessView }) {
      const { runGuarded } = useNavigationGuardRunner()
      const [view, setView] = useState<AccessView>(initial)
      return (
        <AccessPage
          projects={projects}
          domains={domains}
          activeDomain={domains[0]}
          activeProject={projects[0]}
          canManageUserLifecycle
          canManageUserBindings
          canViewUserActivity
          canManageServiceAccounts
          accessView={view}
          onViewChange={next => runGuarded(() => setView(next), ['access-uncopied-issued-key'])}
        />
      )
    }

    const userCreate = createDeferred<Awaited<ReturnType<typeof apiMock.onboardAuthUser>>>()
    apiMock.onboardAuthUser.mockReturnValueOnce(userCreate.promise)

    await act(async () => {
      root.render(<NavigationGuardProvider><GuardedAccess initial="onboard" /></NavigationGuardProvider>)
    })
    await flushPromises()

    const subjectInput = inputByPlaceholder(container, 'oidc-subject-or-upstream-user')
    expect(subjectInput).toBeTruthy()
    if (!subjectInput) return
    changeInput(subjectInput, 'cara')
    await clickButton(container, 'Create user')

    await clickButton(container, 'Existing users')
    const userModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(userModal).toBeTruthy()
    if (!userModal) return
    await clickScopedButton(userModal, 'Discard changes')
    await flushPromises()

    await act(async () => {
      userCreate.reject(new Error('late create user failure'))
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.textContent).not.toContain('late create user failure')
    expect(container.textContent).not.toContain('Unable to create user')

    const accountCreate = createDeferred<Awaited<ReturnType<typeof apiMock.createAuthServiceAccount>>>()
    apiMock.createAuthServiceAccount.mockReturnValueOnce(accountCreate.promise)

    await act(async () => {
      root.render(<NavigationGuardProvider><GuardedAccess key="create-account" initial="create-account" /></NavigationGuardProvider>)
    })
    await flushPromises()

    const accountNameInput = inputByLabelText(container, 'Service account name')
    expect(accountNameInput).toBeTruthy()
    if (!accountNameInput) return
    changeInput(accountNameInput, 'Discardable runner')
    await clickButton(container, 'Create account')

    await clickButton(container, 'Existing accounts')
    const accountModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(accountModal).toBeTruthy()
    if (!accountModal) return
    await clickScopedButton(accountModal, 'Discard changes')
    await flushPromises()

    await act(async () => {
      accountCreate.reject(new Error('late create account failure'))
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.textContent).not.toContain('late create account failure')
    expect(container.textContent).not.toContain('Unable to create service account')
  })

  it('joins an in-flight user edit mutation on NavigationGuard Save changes and suppresses superseded discards', async () => {
    const createDeferred = <T,>() => {
      let resolve!: (value: T) => void
      let reject!: (error: Error) => void
      const promise = new Promise<T>((res, rej) => {
        resolve = res
        reject = rej
      })
      return { promise, resolve, reject }
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // 1. In-flight user edit joined by NavigationGuard "Save changes"
    const joinDeferred = createDeferred<Awaited<ReturnType<typeof apiMock.updateAuthUser>>>()
    apiMock.updateAuthUser.mockReturnValueOnce(joinDeferred.promise)

    const userInspector = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
    expect(userInspector).toBeTruthy()
    if (!userInspector) return
    await clickScopedButton(userInspector, 'Edit')
    const editor = container.querySelector('#access-user-editor') as HTMLElement | null
    expect(editor).toBeTruthy()
    if (!editor) return
    const displayNameInput = editor.querySelectorAll<HTMLInputElement>('.access-form-grid input')[2]
    changeInput(displayNameInput, 'Alice Updated')
    await clickScopedButton(editor, 'Save changes')

    await clickButton(container, 'Bob Viewer')
    const saveModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(saveModal).toBeTruthy()
    if (!saveModal) return
    await clickScopedButton(saveModal, 'Save changes')
    expect(document.body.textContent).not.toContain('Save did not complete')

    await act(async () => {
      joinDeferred.resolve({
        id: 'user-1',
        subject: 'alice',
        email: 'alice@example.com',
        display_name: 'Alice Updated',
        active: true,
        bindings: [{ id: 'binding-1', user_id: 'user-1', scope_type: 'global', role: 'admin', created_at: '2026-05-16T00:00:00Z', updated_at: '2026-05-16T00:00:00Z' }],
        created_at: '2026-05-16T00:00:00Z',
        updated_at: '2026-05-18T00:00:00Z',
      })
      await Promise.resolve()
    })
    await flushPromises()
    expect(document.body.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Bob Viewer')

    // 2. Superseded mid-flight discard suppressing late rejection banner
    const rejectDeferred = createDeferred<Awaited<ReturnType<typeof apiMock.updateAuthUser>>>()
    apiMock.updateAuthUser.mockReturnValueOnce(rejectDeferred.promise)

    const bobInspector = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
    expect(bobInspector).toBeTruthy()
    if (!bobInspector) return
    await clickScopedButton(bobInspector, 'Edit')
    const bobEditor = container.querySelector('#access-user-editor') as HTMLElement | null
    expect(bobEditor).toBeTruthy()
    if (!bobEditor) return
    changeInput(bobEditor.querySelectorAll<HTMLInputElement>('.access-form-grid input')[2], 'Bob Midflight')
    await clickScopedButton(bobEditor, 'Save changes')

    await clickButton(container, 'Alice Updated')
    const discardModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(discardModal).toBeTruthy()
    if (!discardModal) return
    await clickScopedButton(discardModal, 'Discard changes')
    await flushPromises()
    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Alice Updated')

    await act(async () => {
      rejectDeferred.reject(new Error('late update user failure'))
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Alice Updated')
    expect(container.textContent).not.toContain('late update user failure')
    expect(container.textContent).not.toContain('Unable to update user')

    // 3. Superseded mid-flight discard suppressing late success selection yank
    const resolveDeferred = createDeferred<Awaited<ReturnType<typeof apiMock.updateAuthUser>>>()
    apiMock.updateAuthUser.mockReturnValueOnce(resolveDeferred.promise)

    const aliceInspectorAgain = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
    expect(aliceInspectorAgain).toBeTruthy()
    if (!aliceInspectorAgain) return
    await clickScopedButton(aliceInspectorAgain, 'Edit')
    const aliceEditorAgain = container.querySelector('#access-user-editor') as HTMLElement | null
    expect(aliceEditorAgain).toBeTruthy()
    if (!aliceEditorAgain) return
    changeInput(aliceEditorAgain.querySelectorAll<HTMLInputElement>('.access-form-grid input')[2], 'Alice Superseded')
    await clickScopedButton(aliceEditorAgain, 'Save changes')

    await clickButton(container, 'Bob Viewer')
    const secondDiscardModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(secondDiscardModal).toBeTruthy()
    if (!secondDiscardModal) return
    await clickScopedButton(secondDiscardModal, 'Discard changes')
    await flushPromises()
    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Bob Viewer')

    await act(async () => {
      resolveDeferred.resolve({
        id: 'user-1',
        subject: 'alice',
        email: 'alice@example.com',
        display_name: 'Alice Superseded',
        active: true,
        bindings: [{ id: 'binding-1', user_id: 'user-1', scope_type: 'global', role: 'admin', created_at: '2026-05-16T00:00:00Z', updated_at: '2026-05-16T00:00:00Z' }],
        created_at: '2026-05-16T00:00:00Z',
        updated_at: '2026-05-18T00:00:00Z',
      })
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Bob Viewer')
    expect(container.textContent).not.toContain('Updated Alice Superseded')
  })

  it('joins an in-flight service-account edit mutation on NavigationGuard Save changes and suppresses superseded discards', async () => {
    const createDeferred = <T,>() => {
      let resolve!: (value: T) => void
      let reject!: (error: Error) => void
      const promise = new Promise<T>((res, rej) => {
        resolve = res
        reject = rej
      })
      return { promise, resolve, reject }
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts accessView="accounts" />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // 1. In-flight service-account edit joined by NavigationGuard "Save changes"
    const joinDeferred = createDeferred<Awaited<ReturnType<typeof apiMock.updateAuthServiceAccount>>>()
    apiMock.updateAuthServiceAccount.mockReturnValueOnce(joinDeferred.promise)

    const accountInspector = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    expect(accountInspector).toBeTruthy()
    if (!accountInspector) return
    await clickScopedButton(accountInspector, 'Edit')
    const accountEditor = container.querySelector('#access-account-editor') as HTMLElement | null
    expect(accountEditor).toBeTruthy()
    if (!accountEditor) return
    const nameInput = accountEditor.querySelector('input') as HTMLInputElement | null
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    changeInput(nameInput, 'Nightly CI Updated')
    await clickScopedButton(accountEditor, 'Save changes')

    await clickButton(container, 'API Reporter')
    const saveModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(saveModal).toBeTruthy()
    if (!saveModal) return
    await clickScopedButton(saveModal, 'Save changes')
    expect(document.body.textContent).not.toContain('Save did not complete')

    await act(async () => {
      joinDeferred.resolve({
        id: 'svc-1',
        name: 'Nightly CI Updated',
        description: 'Runs nightly smoke coverage',
        owner_id: 'team-platform',
        contact_email: 'oncall@example.com',
        active: true,
        global_roles: ['viewer'],
        project_roles: { 'project-1': ['editor'] },
        scopes: ['tests:run', 'results:read'],
        created_at: '2026-05-16T00:00:00Z',
        updated_at: '2026-05-19T00:00:00Z',
      })
      await Promise.resolve()
    })
    await flushPromises()
    expect(document.body.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.textContent).toContain('API Reporter')

    // 2. Superseded mid-flight discard suppressing late rejection banner
    const rejectDeferred = createDeferred<Awaited<ReturnType<typeof apiMock.updateAuthServiceAccount>>>()
    apiMock.updateAuthServiceAccount.mockReturnValueOnce(rejectDeferred.promise)

    const reporterInspector = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    expect(reporterInspector).toBeTruthy()
    if (!reporterInspector) return
    await clickScopedButton(reporterInspector, 'Edit')
    const reporterEditor = container.querySelector('#access-account-editor') as HTMLElement | null
    expect(reporterEditor).toBeTruthy()
    if (!reporterEditor) return
    const reporterInput = reporterEditor.querySelector('input') as HTMLInputElement | null
    expect(reporterInput).toBeTruthy()
    if (!reporterInput) return
    changeInput(reporterInput, 'API Reporter Midflight')
    await clickScopedButton(reporterEditor, 'Save changes')

    await clickButton(container, 'Nightly CI Updated')
    const discardModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(discardModal).toBeTruthy()
    if (!discardModal) return
    await clickScopedButton(discardModal, 'Discard changes')
    await flushPromises()
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.textContent).toContain('Nightly CI Updated')

    await act(async () => {
      rejectDeferred.reject(new Error('late update account failure'))
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.textContent).toContain('Nightly CI Updated')
    expect(container.textContent).not.toContain('late update account failure')
    expect(container.textContent).not.toContain('Unable to update service account')

    // 3. Superseded mid-flight discard suppressing late success selection yank
    const resolveDeferred = createDeferred<Awaited<ReturnType<typeof apiMock.updateAuthServiceAccount>>>()
    apiMock.updateAuthServiceAccount.mockReturnValueOnce(resolveDeferred.promise)

    const nightlyInspectorAgain = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    expect(nightlyInspectorAgain).toBeTruthy()
    if (!nightlyInspectorAgain) return
    await clickScopedButton(nightlyInspectorAgain, 'Edit')
    const nightlyEditorAgain = container.querySelector('#access-account-editor') as HTMLElement | null
    expect(nightlyEditorAgain).toBeTruthy()
    if (!nightlyEditorAgain) return
    const nightlyInputAgain = nightlyEditorAgain.querySelector('input') as HTMLInputElement | null
    expect(nightlyInputAgain).toBeTruthy()
    if (!nightlyInputAgain) return
    changeInput(nightlyInputAgain, 'Nightly CI Superseded')
    await clickScopedButton(nightlyEditorAgain, 'Save changes')

    await clickButton(container, 'API Reporter')
    const secondDiscardModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(secondDiscardModal).toBeTruthy()
    if (!secondDiscardModal) return
    await clickScopedButton(secondDiscardModal, 'Discard changes')
    await flushPromises()
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.textContent).toContain('API Reporter')

    await act(async () => {
      resolveDeferred.resolve({
        id: 'svc-1',
        name: 'Nightly CI Superseded',
        description: 'Runs nightly smoke coverage',
        owner_id: 'team-platform',
        contact_email: 'oncall@example.com',
        active: true,
        global_roles: ['viewer'],
        project_roles: { 'project-1': ['editor'] },
        scopes: ['tests:run', 'results:read'],
        created_at: '2026-05-16T00:00:00Z',
        updated_at: '2026-05-19T00:00:00Z',
      })
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.textContent).toContain('API Reporter')
    expect(container.textContent).not.toContain('Updated Nightly CI Superseded')
  })

  it('keeps user editor open on partial-commit failure and completes remaining edits on NavigationGuard retry', async () => {
    let rejectFirstDelete!: (error: Error) => void
    const firstDeletePromise = new Promise<{ deleted: string }>((_resolve, reject) => {
      rejectFirstDelete = reject
    })
    const createdBinding = {
      id: 'binding-replacement',
      user_id: 'user-1',
      scope_type: 'project' as const,
      scope_id: 'project-2',
      role: 'viewer' as const,
      created_at: '2026-05-19T00:00:00Z',
      updated_at: '2026-05-19T00:00:00Z',
    }
    apiMock.createAuthUserBinding.mockResolvedValueOnce(createdBinding)
    apiMock.deleteAuthUserBinding
      .mockReturnValueOnce(firstDeletePromise)
      .mockResolvedValueOnce({ deleted: 'binding-1' })
    apiMock.updateAuthUser.mockResolvedValueOnce({
      id: 'user-1',
      subject: 'alice',
      email: 'alice@example.com',
      display_name: 'Alice Partial',
      active: true,
      bindings: [createdBinding],
      created_at: '2026-05-16T00:00:00Z',
      updated_at: '2026-05-19T00:00:00Z',
    })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const userInspector = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
    expect(userInspector).toBeTruthy()
    if (!userInspector) return
    await clickScopedButton(userInspector, 'Edit')
    const editor = container.querySelector('#access-user-editor') as HTMLElement | null
    expect(editor).toBeTruthy()
    if (!editor) return

    changeInput(editor.querySelectorAll<HTMLInputElement>('.access-form-grid input')[2], 'Alice Partial')
    const existingRemove = findButton(editor, 'Remove')
    expect(existingRemove).toBeTruthy()
    if (!existingRemove) return
    await clickScopedButton(editor, 'Remove')
    await clickScopedButton(editor, 'Add project')
    const projectRow = Array.from(editor.querySelectorAll<HTMLElement>('.access-binding-draft-row')).find(row => (
      (row.querySelector('select') as HTMLSelectElement | null)?.value === 'project'
    ))
    const projectSelect = projectRow?.querySelectorAll<HTMLSelectElement>('select')[1]
    expect(projectSelect).toBeTruthy()
    if (!projectSelect) return
    changeSelect(projectSelect, 'project-2')

    await clickScopedButton(editor, 'Save changes')
    await act(async () => { await Promise.resolve() })

    await clickButton(container, 'Bob Viewer')
    const saveModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(saveModal).toBeTruthy()
    if (!saveModal) return
    await clickScopedButton(saveModal, 'Save changes')

    await act(async () => {
      rejectFirstDelete(new Error('downstream delete failed'))
      await Promise.resolve()
    })
    await flushPromises()

    expect(container.textContent).toContain('Some changes were already applied; current access was reconciled before retrying.')
    const keptOpenEditor = container.querySelector('#access-user-editor') as HTMLElement | null
    expect(keptOpenEditor).toBeTruthy()
    expect(keptOpenEditor?.querySelectorAll<HTMLInputElement>('.access-form-grid input')[2]?.value).toBe('Alice Partial')
    const retryModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(retryModal).toBeTruthy()
    if (!retryModal) return

    await clickScopedButton(retryModal, 'Save changes')
    await flushPromises()

    expect(apiMock.createAuthUserBinding).toHaveBeenCalledTimes(1)
    expect(apiMock.deleteAuthUserBinding).toHaveBeenCalledTimes(2)
    expect(apiMock.updateAuthUser).toHaveBeenCalledWith('user-1', expect.objectContaining({ display_name: 'Alice Partial' }))
    expect(document.body.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Bob Viewer')
  })

  it('never writes user updates to a deleted user or the next selected user when NavigationGuard Save changes awaits an in-flight delete', async () => {
    let resolveDelete!: (value: { deleted: string }) => void
    const deleteDeferred = new Promise<{ deleted: string }>(resolve => {
      resolveDelete = resolve
    })
    apiMock.deleteAuthUser.mockReturnValueOnce(deleteDeferred)

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const userInspector = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
    expect(userInspector).toBeTruthy()
    if (!userInspector) return
    await clickScopedButton(userInspector, 'Edit')
    const editor = container.querySelector('#access-user-editor') as HTMLElement | null
    expect(editor).toBeTruthy()
    if (!editor) return
    changeInput(editor.querySelectorAll<HTMLInputElement>('.access-form-grid input')[2], 'Alice Before Delete')

    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValueOnce(true)
    await clickScopedButton(editor, 'Delete user')
    confirmSpy.mockRestore()
    expect(apiMock.deleteAuthUser).toHaveBeenCalledWith('user-1')

    await clickButton(container, 'Bob Viewer')
    const saveModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(saveModal).toBeTruthy()
    if (!saveModal) return
    await clickScopedButton(saveModal, 'Save changes')

    await act(async () => {
      resolveDelete({ deleted: 'user-1' })
      await Promise.resolve()
    })
    await flushPromises()

    expect(apiMock.deleteAuthUser).toHaveBeenCalledWith('user-1')
    expect(apiMock.updateAuthUser).not.toHaveBeenCalled()
    expect(apiMock.createAuthUserBinding).not.toHaveBeenCalled()
    expect(apiMock.deleteAuthUserBinding).not.toHaveBeenCalled()

    expect(document.body.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(document.body.textContent).not.toContain('Save did not complete')
    expect(container.querySelector('#access-user-editor')).toBeNull()
    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Bob Viewer')
    expect(apiMock.updateAuthUser).not.toHaveBeenCalled()
  })

  it('never writes service-account updates to a deleted account or the next selected account when NavigationGuard Save changes awaits an in-flight delete', async () => {
    let resolveDelete!: (value: { deleted: string }) => void
    const deleteDeferred = new Promise<{ deleted: string }>(resolve => {
      resolveDelete = resolve
    })
    apiMock.deleteAuthServiceAccount.mockReturnValueOnce(deleteDeferred)

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts accessView="accounts" />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const accountInspector = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    expect(accountInspector).toBeTruthy()
    if (!accountInspector) return
    await clickScopedButton(accountInspector, 'Edit')
    const accountEditor = container.querySelector('#access-account-editor') as HTMLElement | null
    expect(accountEditor).toBeTruthy()
    if (!accountEditor) return
    const nameInput = accountEditor.querySelector('input') as HTMLInputElement | null
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    changeInput(nameInput, 'Nightly Before Delete')

    const rowDeleteButton = container.querySelector('button[aria-label="Delete Nightly CI"]') as HTMLButtonElement | null
    expect(rowDeleteButton).toBeTruthy()
    if (!rowDeleteButton) return
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValueOnce(true)
    await act(async () => {
      rowDeleteButton.click()
    })
    confirmSpy.mockRestore()
    expect(apiMock.deleteAuthServiceAccount).toHaveBeenCalledWith('svc-1')

    await clickButton(container, 'API Reporter')
    const saveModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(saveModal).toBeTruthy()
    if (!saveModal) return
    await clickScopedButton(saveModal, 'Save changes')

    await act(async () => {
      resolveDelete({ deleted: 'svc-1' })
      await Promise.resolve()
    })
    await flushPromises()

    expect(apiMock.updateAuthServiceAccount).not.toHaveBeenCalled()
    expect(document.body.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(document.body.textContent).not.toContain('Save did not complete')
    expect(container.querySelector('#access-account-editor')).toBeNull()
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.textContent).toContain('API Reporter')
  })

  it('preserves a switched user selection when an in-flight delete for an earlier user settles after Discard changes', async () => {
    const aliceUser = {
      id: 'user-1',
      subject: 'alice',
      email: 'alice@example.com',
      display_name: 'Alice Admin',
      active: true,
      bindings: [{ id: 'binding-1', user_id: 'user-1', scope_type: 'global' as const, role: 'admin' as const, created_at: '2026-05-16T00:00:00Z', updated_at: '2026-05-16T00:00:00Z' }],
      created_at: '2026-05-16T00:00:00Z',
      updated_at: '2026-05-16T00:00:00Z',
    }
    const bobUser = {
      id: 'user-2',
      subject: 'bob',
      email: 'bob@example.com',
      display_name: 'Bob Viewer',
      active: false,
      bindings: [{ id: 'binding-2', user_id: 'user-2', scope_type: 'domain' as const, scope_id: 'domain-1', role: 'viewer' as const, created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }],
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    const charlieUser = {
      id: 'user-3',
      subject: 'charlie',
      email: 'charlie@example.com',
      display_name: 'Charlie Ops',
      active: true,
      bindings: [{ id: 'binding-3', user_id: 'user-3', scope_type: 'project' as const, scope_id: 'project-1', role: 'editor' as const, created_at: '2026-05-17T00:00:00Z', updated_at: '2026-05-17T00:00:00Z' }],
      created_at: '2026-05-17T00:00:00Z',
      updated_at: '2026-05-17T00:00:00Z',
    }
    apiMock.listAuthUsers.mockResolvedValueOnce({ users: [aliceUser, bobUser, charlieUser], count: 3, total: 3 })

    let resolveDelete!: (value: { deleted: string }) => void
    const deleteDeferred = new Promise<{ deleted: string }>(resolve => {
      resolveDelete = resolve
    })
    apiMock.deleteAuthUser.mockReturnValueOnce(deleteDeferred)

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    await clickButton(container, 'Bob Viewer')
    const bobInspector = container.querySelector('section[aria-label="Selected user details"]') as HTMLElement | null
    expect(bobInspector).toBeTruthy()
    if (!bobInspector) return
    await clickScopedButton(bobInspector, 'Edit')
    const bobEditor = container.querySelector('#access-user-editor') as HTMLElement | null
    expect(bobEditor).toBeTruthy()
    if (!bobEditor) return
    changeInput(bobEditor.querySelectorAll<HTMLInputElement>('.access-form-grid input')[2], 'Bob Before Delete')

    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValueOnce(true)
    await clickScopedButton(bobEditor, 'Delete user')
    confirmSpy.mockRestore()
    expect(apiMock.deleteAuthUser).toHaveBeenCalledWith('user-2')

    await clickButton(container, 'Charlie Ops')
    const discardModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(discardModal).toBeTruthy()
    if (!discardModal) return
    await clickScopedButton(discardModal, 'Discard changes')
    await flushPromises()
    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Charlie Ops')

    apiMock.listAuthUsers.mockResolvedValueOnce({ users: [aliceUser, charlieUser], count: 2, total: 2 })
    await act(async () => {
      resolveDelete({ deleted: 'user-2' })
      await Promise.resolve()
    })
    await flushPromises()

    expect(container.querySelector('section[aria-label="Selected user details"]')?.textContent).toContain('Charlie Ops')
  })

  it('resolves NavigationGuard cleanly without Save did not complete when an out-of-band account reload drops the edited account', async () => {
    let resolveReload!: (value: { service_accounts: Array<Record<string, unknown>>; count: number }) => void
    const reloadDeferred = new Promise<{ service_accounts: Array<Record<string, unknown>>; count: number }>(resolve => {
      resolveReload = resolve
    })
    const remainingReporter = {
      id: 'svc-2',
      name: 'API Reporter',
      description: 'Read-only exports',
      active: true,
      global_roles: ['viewer'],
      scopes: ['results:read', 'system:read'],
      created_at: '2026-05-14T00:00:00Z',
      updated_at: '2026-05-19T00:00:00Z',
    }
    apiMock.updateAuthServiceAccount.mockResolvedValueOnce(remainingReporter)

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <AccessPage projects={projects} domains={domains} activeDomain={domains[0]} activeProject={projects[0]} canManageUserLifecycle canManageUserBindings canViewUserActivity canManageServiceAccounts accessView="accounts" />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const accountInspector = container.querySelector('section[aria-label="Selected service account details"]') as HTMLElement | null
    expect(accountInspector).toBeTruthy()
    if (!accountInspector) return
    await clickScopedButton(accountInspector, 'Edit')
    const accountEditor = container.querySelector('#access-account-editor') as HTMLElement | null
    expect(accountEditor).toBeTruthy()
    if (!accountEditor) return
    const nameInput = accountEditor.querySelector('input') as HTMLInputElement | null
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    changeInput(nameInput, 'Nightly Reload Drop')

    apiMock.listAuthServiceAccounts.mockReturnValueOnce(reloadDeferred)
    const rowEnableButton = container.querySelector('button[aria-label="Enable access for API Reporter"]') as HTMLButtonElement | null
    expect(rowEnableButton).toBeTruthy()
    if (!rowEnableButton) return
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValueOnce(true)
    await act(async () => {
      rowEnableButton.click()
    })
    confirmSpy.mockRestore()

    await clickButton(container, 'API Reporter')
    const saveModal = document.body.querySelector('.unsaved-changes-modal') as HTMLElement | null
    expect(saveModal).toBeTruthy()
    if (!saveModal) return
    await clickScopedButton(saveModal, 'Save changes')

    await act(async () => {
      resolveReload({ service_accounts: [remainingReporter], count: 1 })
      await Promise.resolve()
    })
    await flushPromises()

    expect(apiMock.updateAuthServiceAccount).toHaveBeenCalledTimes(1)
    expect(apiMock.updateAuthServiceAccount).toHaveBeenCalledWith('svc-2', { active: true })
    expect(document.body.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(document.body.textContent).not.toContain('Save did not complete')
    expect(container.querySelector('#access-account-editor')).toBeNull()
    expect(container.querySelector('section[aria-label="Selected service account details"]')?.textContent).toContain('API Reporter')
  })

  it('accumulates users on scroll, resets on filter change, and opts service accounts out of DOM pagination', async () => {
    const makeUser = (index: number) => ({
      id: `user-${index}`,
      subject: `user-${index}`,
      email: `user-${index}@example.com`,
      display_name: `User ${index}`,
      active: true,
      bindings: [],
      created_at: '2026-05-16T00:00:00Z',
      updated_at: '2026-05-16T00:00:00Z',
    })
    const firstBatch = Array.from({ length: 50 }, (_, index) => makeUser(index + 1))
    const secondBatch = [makeUser(51), makeUser(52)]
    apiMock.listAuthUsers
      .mockResolvedValueOnce({ users: firstBatch, count: 50, total: 52, limit: 50, offset: 0 })
      .mockResolvedValueOnce({ users: secondBatch, count: 2, total: 52, limit: 50, offset: 50 })
      .mockResolvedValueOnce({ users: [makeUser(99)], count: 1, total: 1, limit: 50, offset: 0 })

    await act(async () => {
      root.render(
        <AccessPage
          projects={projects}
          domains={domains}
          activeDomain={domains[0]}
          activeProject={projects[0]}
          canManageUserLifecycle
          canManageUserBindings
          canViewUserActivity={false}
          canManageServiceAccounts
        />,
      )
    })
    await flushPromises()

    expect(container.querySelector('.access-pagination-toolbar')).toBeNull()
    expect(container.querySelector('.access-panel-header')?.textContent).toContain('Showing 50 of 52 users')

    const usersWrap = container.querySelector('.access-table-wrap') as HTMLDivElement
    Object.defineProperty(usersWrap, 'scrollHeight', { configurable: true, value: 1200 })
    Object.defineProperty(usersWrap, 'clientHeight', { configurable: true, value: 300 })
    usersWrap.scrollTop = 1000
    await act(async () => {
      usersWrap.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.listAuthUsers).toHaveBeenNthCalledWith(2, { limit: 50, offset: 50 })
    expect(container.querySelector('.access-panel-header')?.textContent).toContain('Showing 52 of 52 users')
    expect(container.querySelectorAll('.access-users-table tbody tr')).toHaveLength(52)

    const searchInput = container.querySelector<HTMLInputElement>('form[aria-label="Filter users"] input[type="search"]')!
    changeInput(searchInput, 'user-99')
    await flushPromises()

    expect(apiMock.listAuthUsers).toHaveBeenNthCalledWith(3, { limit: 50, offset: 0, q: 'user-99' })
    expect(container.querySelector('.access-panel-header')?.textContent).toContain('Showing 1 of 1 user')

    await clickButton(container, 'Service accounts', true)
    await flushPromises()
    expect(container.querySelector('.access-accounts-table')?.closest('[data-table-pagination="off"]')).not.toBeNull()
  })
})
