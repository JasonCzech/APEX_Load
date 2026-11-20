// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RolesAndPermissionsPanel from './RolesAndPermissionsPanel'
import type {
  DashboardAuthAccessResource,
  DashboardAuthEffectiveAccessResource,
  DashboardAuthRoleDefinition,
  DashboardServiceAccount,
  Domain,
  Project,
} from '../types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  listAuthUsers: vi.fn(),
  listAuthServiceAccounts: vi.fn(),
  getAuthEffectiveAccessForPrincipal: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

const domains: Domain[] = [
  { id: 'domain-1', name: 'Payments', created_at: '', updated_at: '' },
  { id: 'domain-2', name: 'Platform', created_at: '', updated_at: '' },
]

const projects: Project[] = [
  { id: 'project-1', domain_id: 'domain-1', name: 'Checkout', created_at: '', updated_at: '' },
  { id: 'project-2', domain_id: 'domain-2', name: 'Gateway', created_at: '', updated_at: '' },
]

const authRoles: DashboardAuthRoleDefinition[] = [
  { id: 'viewer', name: 'Viewer', scope: 'global_or_project', description: 'Read-only access', capabilities: ['Read runs'] },
  { id: 'ci_runner', name: 'CI Runner', scope: 'project', description: 'Least-privilege CI identity', capabilities: ['Run tests'] },
  { id: 'system_admin', name: 'System Admin', scope: 'global', description: 'Full platform control', capabilities: ['Manage settings'] },
]

const authAccessResources: DashboardAuthAccessResource[] = [
  {
    id: 'tests_and_scenarios',
    name: 'Tests and Scenarios',
    description: 'Execution controls',
    operations: [
      { id: 'view_tests', label: 'View tests', global_roles: ['viewer', 'system_admin'], project_roles: ['viewer'] },
    ],
  },
]

const effectiveAuthAccessResources: DashboardAuthEffectiveAccessResource[] = [
  {
    id: 'tests_and_scenarios',
    name: 'Tests and Scenarios',
    description: 'Execution controls',
    operations: [
      { id: 'view_tests', label: 'View tests', allowed: true, grant_source: 'global' },
    ],
  },
]

const serviceAccounts: DashboardServiceAccount[] = [
  {
    id: 'svc-1',
    name: 'Nightly CI',
    description: 'CI token',
    active: true,
    global_roles: ['viewer'],
    project_roles: { 'project-1': ['editor'] },
    scopes: ['tests:run'],
    created_at: '',
    updated_at: '',
  },
]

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

describe('RolesAndPermissionsPanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    vi.clearAllMocks()
    apiMock.listAuthUsers.mockResolvedValue({
      users: [{ id: 'user-1', subject: 'alice', display_name: 'Alice', active: true, global_roles: ['editor'], project_roles: {}, created_at: '', updated_at: '' }],
      has_more: true,
    })
    apiMock.listAuthServiceAccounts.mockResolvedValue({ service_accounts: serviceAccounts })
    apiMock.getAuthEffectiveAccessForPrincipal.mockResolvedValue({
      principal_type: 'user',
      principal_id: 'user-1',
      principal_name: 'Alice',
      resources: [
        {
          id: 'tests_and_scenarios',
          name: 'Tests and Scenarios',
          operations: [{ id: 'view_tests', label: 'View tests', allowed: true }],
        },
      ],
    })
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('renders Built-in role matrix and Current session effective access in dev mode with bypass notice and in oidc/trusted_headers modes', async () => {
    await act(async () => {
      root.render(
        <RolesAndPermissionsPanel
          authMode="dev"
          authStatus={{ enabled: false, mode: 'dev', authenticated: false }}
          authRoles={authRoles}
          authAccessResources={authAccessResources}
          effectiveAuthAccessResources={effectiveAuthAccessResources}
          projects={projects}
          domains={domains}
          activeDomain={domains[0]}
          activeProject={projects[0]}
          canSimulatePrincipals={true}
          canManageServiceAccounts={true}
          serviceAccounts={serviceAccounts}
          onOpenServiceAccounts={vi.fn()}
        />,
      )
    })
    await flushPromises()

    expect(container.querySelector('[role="status"]')?.textContent).toContain('Development bypass is active:')
    const tables = Array.from(container.querySelectorAll('table.roles-matrix-table'))
    expect(tables).toHaveLength(2)
    expect(tables[0]?.querySelector('caption')?.textContent).toBe('Built-in role matrix')
    expect(tables[0]?.textContent).toContain('Global, Project')
    expect(tables[1]?.querySelector('caption')?.textContent).toBe('Current session effective access')
    expect(tables[1]?.textContent).toContain('View tests')
    expect(tables[1]?.textContent).toContain('Allowed')

    for (const mode of ['oidc', 'trusted_headers'] as const) {
      await act(async () => {
        root.render(
          <RolesAndPermissionsPanel
            authMode={mode}
            authStatus={{
              enabled: true,
              mode,
              authenticated: true,
              user: {
                subject: 'bob-subject',
                display_name: 'Bob Admin',
                email: 'bob@example.com',
                global_roles: ['system_admin'],
                project_roles: { 'project-1': ['project_admin'] },
              },
            }}
            authRoles={authRoles}
            authAccessResources={authAccessResources}
            effectiveAuthAccessResources={effectiveAuthAccessResources}
            projects={projects}
            domains={domains}
            activeDomain={domains[0]}
            activeProject={projects[0]}
            canSimulatePrincipals={true}
            canManageServiceAccounts={true}
            serviceAccounts={serviceAccounts}
          />,
        )
      })
      await flushPromises()

      expect(container.textContent).not.toContain('Development bypass is active:')
      expect(container.textContent).toContain('bob-subject')
      expect(container.textContent).toContain('Bob Admin')
      expect(container.textContent).toContain('bob@example.com')
      expect(container.querySelector('a.btn')?.getAttribute('href')).toContain('#/access?accessView=accounts')
    }
  })

  it('handles Manage service accounts gating and avoids simulator directory fetches when canSimulatePrincipals is false', async () => {
    const onOpenServiceAccounts = vi.fn()
    await act(async () => {
      root.render(
        <RolesAndPermissionsPanel
          authMode="oidc"
          authStatus={{ enabled: true, mode: 'oidc', authenticated: true }}
          authRoles={authRoles}
          authAccessResources={authAccessResources}
          effectiveAuthAccessResources={effectiveAuthAccessResources}
          projects={projects}
          domains={domains}
          canSimulatePrincipals={false}
          canManageServiceAccounts={false}
          onOpenServiceAccounts={onOpenServiceAccounts}
        />,
      )
    })
    await flushPromises()

    expect(findButton(container, 'Manage service accounts')).toBeUndefined()
    expect(container.textContent).toContain('Service-account API keys require key-management access.')
    expect(container.textContent).toContain('Simulating another principal’s permissions requires system administrator access.')
    expect(apiMock.listAuthUsers).not.toHaveBeenCalled()
    expect(apiMock.listAuthServiceAccounts).not.toHaveBeenCalled()
    expect(apiMock.getAuthEffectiveAccessForPrincipal).not.toHaveBeenCalled()

    await act(async () => {
      root.render(
        <RolesAndPermissionsPanel
          authMode="oidc"
          authStatus={{ enabled: true, mode: 'oidc', authenticated: true }}
          authRoles={authRoles}
          authAccessResources={authAccessResources}
          effectiveAuthAccessResources={effectiveAuthAccessResources}
          projects={projects}
          domains={domains}
          canSimulatePrincipals={false}
          canManageServiceAccounts={true}
          onOpenServiceAccounts={onOpenServiceAccounts}
        />,
      )
    })
    await act(async () => {
      findButton(container, 'Manage service accounts')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onOpenServiceAccounts).toHaveBeenCalledTimes(1)
  })

  it('searches and pages users, simulates user and service-account access with scope-narrowing note, and resets output on scope changes', async () => {
    await act(async () => {
      root.render(
        <RolesAndPermissionsPanel
          authMode="oidc"
          authRoles={authRoles}
          authAccessResources={authAccessResources}
          effectiveAuthAccessResources={effectiveAuthAccessResources}
          projects={projects}
          domains={domains}
          activeDomain={domains[0]}
          activeProject={projects[0]}
          canSimulatePrincipals={true}
          canManageServiceAccounts={true}
          serviceAccounts={serviceAccounts}
        />,
      )
    })
    await flushPromises()

    expect(apiMock.listAuthUsers).toHaveBeenCalledWith({ q: undefined, limit: 50, offset: 0 })

    const moreButton = findButton(container, 'More users')!
    await act(async () => {
      moreButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ q: undefined, limit: 50, offset: 50 })

    const prevButton = findButton(container, 'Previous users')!
    await act(async () => {
      prevButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ q: undefined, limit: 50, offset: 0 })

    await setControlValue(container.querySelector<HTMLInputElement>('input[name="simulator_user_query"]')!, 'alice')
    await flushPromises()
    expect(apiMock.listAuthUsers).toHaveBeenLastCalledWith({ q: 'alice', limit: 50, offset: 0 })

    await setControlValue(container.querySelector<HTMLSelectElement>('select[name="principal_id"]')!, 'user-1')
    await act(async () => {
      findButton(container, 'Simulate')?.closest('form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushPromises()

    expect(apiMock.getAuthEffectiveAccessForPrincipal).toHaveBeenLastCalledWith({
      principal_type: 'user',
      principal_id: 'user-1',
      project_id: 'project-1',
      domain_id: 'domain-1',
      application_repository_id: undefined,
    })
    expect(container.querySelector('.access-simulator-result')?.textContent).toContain('Alice')

    // Changing workspace scope clears stale simulation output.
    await act(async () => {
      root.render(
        <RolesAndPermissionsPanel
          authMode="oidc"
          authRoles={authRoles}
          authAccessResources={authAccessResources}
          effectiveAuthAccessResources={effectiveAuthAccessResources}
          projects={projects}
          domains={domains}
          activeDomain={domains[1]}
          activeProject={projects[1]}
          canSimulatePrincipals={true}
          canManageServiceAccounts={true}
          serviceAccounts={serviceAccounts}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('.access-simulator-result')).toBeNull()

    // Simulate service account and verify token-scope narrowing notice.
    apiMock.getAuthEffectiveAccessForPrincipal.mockResolvedValueOnce({
      principal_type: 'service_account',
      principal_id: 'svc-1',
      principal_name: 'Nightly CI',
      scopes_narrow_api_access: true,
      resources: [
        {
          id: 'tests_and_scenarios',
          name: 'Tests and Scenarios',
          operations: [{ id: 'view_tests', label: 'View tests', allowed: true }],
        },
      ],
    })
    await setControlValue(container.querySelector<HTMLSelectElement>('select[name="principal_type"]')!, 'service_account')
    await setControlValue(container.querySelector<HTMLSelectElement>('select[name="principal_id"]')!, 'svc-1')
    await act(async () => {
      findButton(container, 'Simulate')?.closest('form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushPromises()

    expect(apiMock.getAuthEffectiveAccessForPrincipal).toHaveBeenLastCalledWith({
      principal_type: 'service_account',
      principal_id: 'svc-1',
      project_id: 'project-2',
      domain_id: 'domain-2',
      application_repository_id: undefined,
    })
    expect(container.querySelector('.access-simulator-result')?.textContent).toContain(
      'Nightly CI — token scopes further narrow this key’s API access.',
    )
  })

  it('formats domain and repository grant sources, renders scoped identity roles, and resets stale user directory errors across principal type switches', async () => {
    let rejectServiceAccounts!: (error: Error) => void
    apiMock.listAuthUsers.mockRejectedValueOnce(new Error('user search down'))
    apiMock.listAuthServiceAccounts
      .mockImplementationOnce(() => new Promise((_, reject) => { rejectServiceAccounts = reject }))
      .mockResolvedValueOnce({ service_accounts: serviceAccounts })

    await act(async () => {
      root.render(
        <RolesAndPermissionsPanel
          authMode="oidc"
          authStatus={{
            enabled: true,
            mode: 'oidc',
            authenticated: true,
            user: {
              subject: 'scoped-user',
              display_name: 'Scoped User',
              global_roles: [],
              domain_roles: { 'domain-1': ['project_admin'] },
              project_roles: { 'project-1': ['editor'], 'project-2': ['ci_runner'] },
              application_repository_roles: { 'repo-1': ['editor'] },
            },
          }}
          authRoles={authRoles}
          authAccessResources={authAccessResources}
          effectiveAuthAccessResources={[
            {
              id: 'tests_and_scenarios',
              name: 'Tests and Scenarios',
              description: '',
              operations: [
                { id: 'view_tests', label: 'View tests', allowed: true, grant_source: 'domain' },
                { id: 'manage_tests', label: 'Manage tests', allowed: true, grant_source: 'application_repository' },
              ],
            },
          ]}
          projects={projects}
          domains={domains}
          applicationRepository={{ id: 'repo-1', domain_id: 'domain-1', name: 'Shared Repo', created_at: '', updated_at: '' }}
          canSimulatePrincipals={true}
          canManageServiceAccounts={true}
        />,
      )
    })
    await flushPromises()

    expect(container.textContent).toContain('Allowed via domain role')
    expect(container.textContent).toContain('Allowed via application repository role')
    expect(container.textContent).toContain('Project only')
    expect(container.textContent).toContain('Domain role assignments')
    expect(container.textContent).toContain('Payments (domain-1): Project Admin')
    expect(container.textContent).toContain('Checkout (project-1): Editor | Gateway (project-2): CI Runner')
    expect(container.textContent).toContain('Application repository role assignments')
    expect(container.textContent).toContain('Shared Repo (repo-1): Editor')
    expect(container.textContent).toContain('Principal type')
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('user search down')

    // Switch to service_account when serviceAccounts prop is omitted: clears stale user error, loads internally, and supports retry.
    await setControlValue(container.querySelector<HTMLSelectElement>('select[name="principal_type"]')!, 'service_account')
    expect(container.querySelector('[role="status"]')?.textContent).toContain('Loading service-account choices…')
    expect(container.querySelector('[role="alert"]')).toBeNull()

    await act(async () => { rejectServiceAccounts(new Error('svc list down')) })
    await flushPromises()
    const retrySvcBtn = findButton(container, 'Retry service accounts')
    expect(retrySvcBtn).toBeTruthy()
    await act(async () => { retrySvcBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    expect(container.querySelector('select[name="principal_id"]')?.textContent).toContain('Nightly CI')

    // When serviceAccounts prop IS pre-supplied and user directory fails, switching to service_account leaves no stale loading/error banner.
    apiMock.listAuthUsers.mockRejectedValueOnce(new Error('user search down'))
    await act(async () => {
      root.render(
        <RolesAndPermissionsPanel
          authMode="oidc"
          authRoles={authRoles}
          authAccessResources={authAccessResources}
          effectiveAuthAccessResources={effectiveAuthAccessResources}
          projects={projects}
          domains={domains}
          canSimulatePrincipals={true}
          canManageServiceAccounts={true}
          serviceAccounts={serviceAccounts}
        />,
      )
    })
    await setControlValue(container.querySelector<HTMLSelectElement>('select[name="principal_type"]')!, 'user')
    await flushPromises()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('user search down')
    await setControlValue(container.querySelector<HTMLSelectElement>('select[name="principal_type"]')!, 'service_account')
    await flushPromises()
    expect(container.querySelector('[role="alert"]')).toBeNull()
    expect(container.querySelector('[role="status"]')).toBeNull()
  })

  it('renders RBAC policy loading status, error alert, and retry action when policy resources are unavailable', async () => {
    const onRetryPolicy = vi.fn()
    await act(async () => {
      root.render(
        <RolesAndPermissionsPanel
          authMode="oidc"
          authRoles={[]}
          authAccessResources={[]}
          policyLoading={true}
          effectiveAuthAccessResources={[]}
          projects={projects}
          domains={domains}
          canSimulatePrincipals={false}
          canManageServiceAccounts={false}
        />,
      )
    })
    expect(container.textContent).toContain('Loading…')
    expect(container.querySelector('[role="status"]')?.textContent).toContain('Loading RBAC policy matrix…')

    await act(async () => {
      root.render(
        <RolesAndPermissionsPanel
          authMode="oidc"
          authRoles={[]}
          authAccessResources={[]}
          policyLoading={false}
          policyError="RBAC policy unavailable"
          onRetryPolicy={onRetryPolicy}
          effectiveAuthAccessResources={[]}
          projects={projects}
          domains={domains}
          canSimulatePrincipals={false}
          canManageServiceAccounts={false}
        />,
      )
    })
    expect(container.textContent).toContain('Unavailable')
    expect(container.textContent).not.toContain('5 roles · 0 resources')
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('RBAC policy unavailable')
    const retryBtn = findButton(container, 'Retry policy matrix')
    expect(retryBtn).toBeTruthy()
    await act(async () => { retryBtn?.click() })
    expect(onRetryPolicy).toHaveBeenCalledTimes(1)
  })
})
