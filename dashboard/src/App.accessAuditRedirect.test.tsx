// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import App from './App'
import { DEFAULT_SETTINGS } from './components/settingsPageModel'
import { ApiProvider } from './hooks/ApiProvider'
import type { AuthStatusState } from './hooks/useAuthStatus'
import type { DashboardAuthStatus } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const authStateMock = vi.hoisted(() => ({
  status: 'ready' as const,
  override: undefined as AuthStatusState | undefined,
  auth: {
    enabled: true,
    mode: 'trusted_headers' as const,
    authenticated: true,
    user: {
      subject: 'auditor-user',
      display_name: 'Audit Reviewer',
      global_roles: [] as string[],
    },
  } as DashboardAuthStatus,
}))

vi.mock('./hooks/useAuthStatus', () => ({
  useAuthStatus: () => authStateMock.override ?? authStateMock,
  requestAuthStatusRefresh: vi.fn(),
}))

class StubWebSocket {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSING = 2
  static readonly CLOSED = 3
  readyState = StubWebSocket.OPEN
  onopen: (() => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  onmessage: ((event: { data: string }) => void) | null = null
  send() {}
  close() {}
  addEventListener() {}
  removeEventListener() {}
}

let grantedOps: string[] = []
const grantedOpsByProject: Record<string, string[]> = {}
let pendingProject2EffectiveAccess: Promise<void> | null = null
let overrideEffectiveAccess: (() => Promise<Response> | Response) | undefined
let projectCatalogUnavailable = false
let pendingDomainWrite: Promise<Response> | undefined
const requestedUrls: string[] = []
const failedRequests: Array<{ url: string; status: number }> = []

function jsonResponse(body: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 403 ? 'Forbidden' : 'OK',
    headers: new Headers({ 'content-type': 'application/json' }),
    json: async () => body,
    text: async () => JSON.stringify(body),
    blob: async () => new Blob([JSON.stringify(body)]),
  } as unknown as Response
}

function payloadForUrl(url: string): { status?: number; body: unknown } {
  requestedUrls.push(url)
  if (url.includes('/system/version')) {
    return {
      body: { version: 'dev', display_version: 'dev', commit: 'abc1234', build_time: '2026-01-01T00:00:00Z', environment: 'local', go_version: 'go1.26' },
    }
  }
  if (url.includes('/system/services')) return { body: { services: [] } }
  if (url.includes('/desktop/status')) return { body: { desktop_mode: false } }
  if (url.includes('/health')) return { body: { status: 'healthy', version: 'dev', ws_clients: 0, test_count: 0 } }
  if (url.includes('/system/inventory')) return { body: { execution_mode: 'local', generators: [] } }
  if (url.includes('/system/settings')) {
    if (grantedOps.includes('view_system') || grantedOps.includes('manage_system')) {
      return { body: DEFAULT_SETTINGS }
    }
    return { status: 403, body: { error: 'Forbidden' } }
  }
  if (url.includes('/auth/effective-access')) {
    const projectID = new URL(url, window.location.origin).searchParams.get('project_id') || ''
    const ops = projectID && grantedOpsByProject[projectID] ? grantedOpsByProject[projectID] : grantedOps
    return {
      body: {
        enabled: true,
        authenticated: true,
        resources: [
          {
            id: 'identity_and_audit',
            name: 'Identity, Service Accounts, and Audit',
            operations: ops.map(id => ({ id, label: id, allowed: true, grant_source: 'global' })),
          },
        ],
      },
    }
  }
  if (url.includes('/auth/access-review')) {
    return {
      body: {
        generated_at: '2026-05-16T12:00:00Z',
        users: [],
        service_accounts: [],
        recent_denials: 0,
      },
    }
  }
  if (url.includes('/auth/users')) return { body: { users: [], count: 0, total: 0, limit: 50, offset: 0 } }
  if (url.includes('/auth/service-accounts')) return { body: { service_accounts: [], count: 0 } }
  if (url.includes('/auth/policy')) return { body: { provider_model: 'trusted_headers', version: 'v1', roles: [], resources: [] } }
  if (url.includes('/auth/audit-events')) {
    return {
      body: {
        events: [
          {
            id: 'audit-evt-1',
            action: 'system.settings.update',
            actor_type: 'user',
            actor_subject: 'auditor-user',
            resource_type: 'system_settings',
            resource_id: 'global',
            status: 'success',
            created_at: '2026-05-16T12:00:00Z',
          },
        ],
        count: 1,
      },
    }
  }
  if (url.includes('/auth/user-activity')) {
    const projectID = new URL(url, window.location.origin).searchParams.get('project_id') || ''
    const ops = projectID && grantedOpsByProject[projectID] ? grantedOpsByProject[projectID] : grantedOps
    if (!ops.includes('view_user_activity')) {
      return { status: 403, body: { error: 'Forbidden' } }
    }
    return {
      body: {
        events: [
          {
            id: 'act-evt-1',
            action: 'auth.user.update',
            actor_type: 'user',
            actor_subject: 'alice',
            resource_type: 'user',
            resource_id: 'u-1',
            status: 'success',
            created_at: '2026-05-16T12:00:00Z',
          },
        ],
        has_more: false,
        usage: { by_user: [], by_domain: [] },
      },
    }
  }
  if (url.includes('/domains/default/features')) return { body: { domain_id: 'default', revision: 'features-1', disabled_feature_ids: [], categories: [], features: [] } }
  if (url.includes('/domains')) return { body: { domains: [{ id: 'default', name: 'Default Domain', created_at: '', updated_at: '' }], count: 1 } }
  if (url.includes('/projects')) {
    if (projectCatalogUnavailable && new URL(url, window.location.origin).pathname.endsWith('/projects')) {
      return { status: 503, body: { error: 'Unavailable' } }
    }
    return {
      body: {
        projects: [
          { id: 'project-1', domain_id: 'default', name: 'Default Project', created_at: '', updated_at: '' },
          { id: 'project-2', domain_id: 'default', name: 'Restricted Project', created_at: '', updated_at: '' },
        ],
        count: 2,
      },
    }
  }
  if (url.includes('/applications')) return { body: { applications: [], count: 0 } }
  if (url.includes('/scenarios')) return { body: { scenarios: [], count: 0 } }
  if (url.includes('/tests')) return { body: { tests: [], count: 0 } }
  return { body: {} }
}

async function flush() {
  await act(async () => {
    for (let i = 0; i < 8; i += 1) {
      await new Promise(resolve => setTimeout(resolve, 0))
      for (let j = 0; j < 4; j += 1) {
        await Promise.resolve()
      }
    }
  })
}

async function waitForCondition(predicate: () => boolean) {
  await act(async () => {
    for (let attempt = 0; attempt < 250; attempt += 1) {
      if (predicate()) return
      await new Promise(resolve => setTimeout(resolve, 20))
      for (let j = 0; j < 4; j += 1) {
        await Promise.resolve()
      }
    }
  })
}

describe('App #/access?setting=audit routing', { timeout: 15_000 }, () => {
  let container: HTMLDivElement
  let root: Root
  const animationGlobals = globalThis as typeof globalThis & {
    requestAnimationFrame?: (cb: FrameRequestCallback) => number
    cancelAnimationFrame?: (handle: number) => void
  }
  const originalWebSocket = globalThis.WebSocket
  const originalRaf = animationGlobals.requestAnimationFrame
  const originalCancelRaf = animationGlobals.cancelAnimationFrame

  beforeEach(() => {
    authStateMock.override = undefined
    authStateMock.auth = {
      enabled: true, mode: 'trusted_headers', authenticated: true,
      user: { subject: 'auditor-user', display_name: 'Audit Reviewer', global_roles: [] },
    }
    grantedOps = []
    for (const key of Object.keys(grantedOpsByProject)) delete grantedOpsByProject[key]
    pendingProject2EffectiveAccess = null
    overrideEffectiveAccess = undefined
    projectCatalogUnavailable = false
    pendingDomainWrite = undefined
    requestedUrls.length = 0
    failedRequests.length = 0
    window.localStorage.clear()
    window.sessionStorage.clear()
    window.history.replaceState(null, '', `${window.location.pathname}${window.location.search}`)
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    globalThis.WebSocket = StubWebSocket as unknown as typeof WebSocket
    if (typeof animationGlobals.requestAnimationFrame !== 'function') {
      animationGlobals.requestAnimationFrame = (cb: FrameRequestCallback) => window.setTimeout(() => cb(0), 0)
    }
    if (typeof animationGlobals.cancelAnimationFrame !== 'function') {
      animationGlobals.cancelAnimationFrame = (id: number) => window.clearTimeout(id)
    }
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
      if (pendingDomainWrite && init?.method === 'POST' && new URL(url, window.location.origin).pathname.endsWith('/domains')) {
        requestedUrls.push(`POST ${url}`)
        return pendingDomainWrite
      }
      if (pendingProject2EffectiveAccess && url.includes('/auth/effective-access') && url.includes('project_id=project-2')) {
        await pendingProject2EffectiveAccess
      }
      if (overrideEffectiveAccess && url.includes('/auth/effective-access')) return overrideEffectiveAccess()
      const payload = payloadForUrl(url)
      const status = payload.status ?? 200
      if (status >= 400) failedRequests.push({ url, status })
      return jsonResponse(payload.body, status)
    }))
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.unstubAllGlobals()
    globalThis.WebSocket = originalWebSocket
    animationGlobals.requestAnimationFrame = originalRaf
    animationGlobals.cancelAnimationFrame = originalCancelRaf
    window.localStorage.clear()
    window.history.replaceState(null, '', `${window.location.pathname}${window.location.search}`)
  })

  it('canonicalizes #/access?setting=audit to #/access?accessView=events when view_user_activity is allowed', async () => {
    grantedOps = ['manage_system', 'view_audit', 'view_user_activity', 'manage_users']
    window.history.replaceState({}, '', '#/access?setting=audit&projectId=project-1')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    await waitForCondition(() => window.location.hash.includes('accessView=events') && Boolean(container.textContent?.includes('Audit & review')))

    expect(window.location.hash).toContain('#/access?')
    expect(window.location.hash).toContain('accessView=events')
    expect(window.location.hash).not.toContain('setting=audit')
    expect(container.textContent).toContain('Audit & review')
    expect(requestedUrls.some(url => url.includes('/auth/user-activity'))).toBe(true)
  })

  it('keeps #/access?setting=audit in-place on AuditTrailWorkspace and routes bare #/access to setting=audit for view_audit-only roles without touching Settings user preferences', async () => {
    grantedOps = ['view_audit']
    window.history.replaceState({}, '', '#/access?setting=audit&projectId=project-1')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    await waitForCondition(() => Boolean(container.querySelector('#settings-governance-panel-recent-audit-events')?.textContent?.includes('system.settings.update')))

    expect(window.location.hash).toContain('setting=audit')
    expect(window.location.hash).not.toContain('accessView=events')
    const auditPanel = container.querySelector('#settings-governance-panel-recent-audit-events')
    expect(auditPanel).toBeTruthy()
    expect(auditPanel?.hasAttribute('hidden')).toBe(false)
    expect(auditPanel?.textContent).toContain('system.settings.update')
    expect(failedRequests).toEqual([])
    expect(requestedUrls.some(url => url.includes('/system/settings'))).toBe(false)
    expect(container.querySelector('.settings-main .settings-error-inline[role="alert"]')).toBeNull()
    expect(container.textContent).not.toContain('Retry Loading Settings')

    // Navigating to bare #/access lands cleanly on #/access?setting=audit instead of bouncing to dashboard.
    await act(async () => {
      root.unmount()
    })
    root = createRoot(container)
    window.history.replaceState({}, '', '#/access')
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    await waitForCondition(() => window.location.hash.includes('setting=audit') && !container.querySelector('#settings-governance-panel-recent-audit-events')?.hasAttribute('hidden'))

    expect(window.location.hash).toContain('setting=audit')
    expect(container.querySelector('#settings-governance-panel-recent-audit-events')?.hasAttribute('hidden')).toBe(false)

    // Navigating to #/settings for a view_audit-only role without view_system opens personal preferences.
    await act(async () => {
      root.unmount()
    })
    root = createRoot(container)
    window.history.replaceState({}, '', '#/settings')
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    await waitForCondition(() => Boolean(container.textContent?.includes('Applies to: This browser only')))

    expect(container.textContent).toContain('Applies to: This browser only')
    expect(container.textContent).toContain('Appearance')
    expect(container.querySelector('#settings-governance-panel-recent-audit-events')).toBeNull()

    // Navigating directly to #/access?setting=authentication for a view_audit-only role redirects cleanly to setting=audit.
    await act(async () => {
      root.unmount()
    })
    root = createRoot(container)
    window.history.replaceState({}, '', '#/access?setting=authentication&projectId=project-1')
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    await waitForCondition(() => window.location.hash.includes('setting=audit') && !container.querySelector('#settings-governance-panel-recent-audit-events')?.hasAttribute('hidden'))

    expect(window.location.hash).toContain('setting=audit')
    expect(window.location.hash).not.toContain('setting=authentication')
    expect(container.querySelector('#settings-governance-panel-recent-audit-events')?.hasAttribute('hidden')).toBe(false)
  })

  it('withholds project-scoped Access queries and tab bounces while effective access for a newly selected project is pending', async () => {
    grantedOpsByProject['project-1'] = ['view_user_activity']
    grantedOpsByProject['project-2'] = []
    window.history.replaceState({}, '', '#/access?accessView=events&projectId=project-1')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    await waitForCondition(() => Boolean(container.textContent?.includes('Audit events')) && Boolean(container.textContent?.includes('act-evt-1')))

    let resolveProject2Access!: () => void
    pendingProject2EffectiveAccess = new Promise<void>(resolve => {
      resolveProject2Access = resolve
    })
    requestedUrls.length = 0
    failedRequests.length = 0

    await act(async () => {
      window.location.hash = '#/access?accessView=events&projectId=project-2'
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    })
    await flush()

    expect(container.textContent).toContain('Loading Access permissions…')
    expect(window.location.hash).toContain('accessView=events')
    expect(requestedUrls.some(url => url.includes('/auth/user-activity') && url.includes('project_id=project-2'))).toBe(false)
    expect(failedRequests).toEqual([])

    pendingProject2EffectiveAccess = null
    await act(async () => {
      resolveProject2Access()
    })
    await flush()
    await waitForCondition(() => window.location.hash.includes('#/dashboard'))

    expect(requestedUrls.some(url => url.includes('/auth/user-activity') && url.includes('project_id=project-2'))).toBe(false)
    expect(failedRequests).toEqual([])
  })

  it.each(['grant verification', 'session status'] as const)('keeps the Settings draft mounted when Entra recovers from failed %s', async (failedCheck) => {
    const admin: DashboardAuthStatus = {
      enabled: true, mode: 'oidc', provider: 'entra', authenticated: true,
      user: { subject: 'entra:test:admin', global_roles: ['system_admin'] },
    }
    const viewer: DashboardAuthStatus = { ...admin, user: { subject: 'entra:test:admin', global_roles: ['viewer'] } }
    grantedOps = ['manage_system', 'view_system', 'manage_projects']
    window.history.replaceState({}, '', '#/settings?setting=platform&projectId=project-1')
    const render = () => root.render(<ApiProvider><App /></ApiProvider>)
    authStateMock.auth = admin
    await act(async () => render())
    await flush()
    await waitForCondition(() => Boolean(container.querySelector('.settings-page:not([inert]) input[aria-label="Max Concurrent Tests"]')))
    const editor = container.querySelector('.settings-page')
    const draft = editor?.querySelector<HTMLInputElement>('input[aria-label="Max Concurrent Tests"]')
    if (!editor || !draft) throw new Error('Controller settings editor did not load')
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(draft, '19')
      draft.dispatchEvent(new Event('input', { bubbles: true }))
      draft.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.textContent).toContain('Save pending settings')
    expect(draft.value).toBe('19')

    if (failedCheck === 'session status') {
      authStateMock.override = {
        status: 'error', message: 'Unavailable',
        diagnostic: { severity: 'error', category: 'api_unreachable', summary: 'Unavailable', nextSteps: [] },
      }
      requestedUrls.length = 0
    } else {
      authStateMock.auth = viewer
      overrideEffectiveAccess = () => jsonResponse({ error: 'Unavailable' }, 503)
    }
    await act(async () => render())
    await flush()
    expect(container.querySelector('.settings-page')).toBe(editor)
    expect(editor.hasAttribute('inert')).toBe(true)
    if (failedCheck === 'session status') {
      expect(container.textContent).toContain('Could not confirm your session')
      expect(requestedUrls.some(url => new URL(url, window.location.origin).pathname.endsWith('/projects'))).toBe(false)
    } else {
      expect(container.textContent).toContain('Your draft is still open.')
    }

    let resumeAccess!: () => void
    const wait = new Promise<void>(resolve => { resumeAccess = resolve })
    overrideEffectiveAccess = async () => {
      await wait
      return jsonResponse(payloadForUrl('/auth/effective-access?project_id=project-1').body)
    }
    authStateMock.override = undefined
    authStateMock.auth = admin
    await act(async () => render())
    await flush()
    expect(container.querySelector('.settings-page')).toBe(editor)
    expect(editor.hasAttribute('inert')).toBe(true)
    await act(async () => resumeAccess())
    await flush()
    await waitForCondition(() => !editor.hasAttribute('inert'))

    expect(container.querySelector('.settings-page')).toBe(editor)
    expect(editor.hasAttribute('inert')).toBe(false)
    expect(draft.value).toBe('19')
  })

  it('withholds repository projects and management when Entra revalidation fails', async () => {
    const admin: DashboardAuthStatus = {
      enabled: true, mode: 'oidc', provider: 'entra', authenticated: true,
      user: { subject: 'entra:test:admin', global_roles: ['system_admin'] },
    }
    authStateMock.auth = admin
    grantedOps = ['manage_application_repository', 'manage_repository_projects']
    window.history.replaceState({}, '', '#/repository')
    const render = () => root.render(<ApiProvider><App /></ApiProvider>)
    await act(async () => render())
    await flush()
    const restricted = '.repository-page option[value="project-2"]'
    await waitForCondition(() => Boolean(container.querySelector(restricted)))
    expect(container.querySelector(restricted)?.textContent).toBe('Restricted Project')
    const structure = Array.from(container.querySelectorAll<HTMLButtonElement>('.repository-page [role="tab"]'))
      .find(tab => tab.textContent?.includes('Structure'))
    if (!structure) throw new Error('Repository Structure tab did not load')
    await act(async () => structure.click())
    const newProject = '.repository-page input[placeholder="New project name"]'
    expect(container.querySelector(newProject)).toBeTruthy()

    authStateMock.auth = { ...admin, user: { subject: 'entra:test:admin', global_roles: ['viewer'] } }
    projectCatalogUnavailable = true
    overrideEffectiveAccess = () => jsonResponse({ error: 'Unavailable' }, 503)
    await act(async () => render())
    await flush()

    expect(container.querySelector('.repository-page')).toBeTruthy()
    expect(container.querySelector(restricted)).toBeNull()
    expect(container.querySelector('.repository-page option[value="project-1"]')).toBeNull()
    expect(container.querySelector('.repository-structure-panel')).toBeTruthy()
    expect(container.querySelector(newProject)).toBeNull()
  })

  it('does not switch domains when an earlier create completes during an Entra status interruption', async () => {
    authStateMock.auth = {
      enabled: true, mode: 'oidc', provider: 'entra', authenticated: true,
      user: { subject: 'entra:test:admin', global_roles: ['system_admin'] },
    }
    grantedOps = ['manage_system', 'manage_domains', 'view_system']
    window.history.replaceState({}, '', '#/settings?setting=domains&projectId=project-1')
    const render = () => root.render(<ApiProvider><App /></ApiProvider>)
    await act(async () => render())
    await flush()
    await waitForCondition(() => Boolean(container.querySelector('.settings-page:not([inert]) input[aria-label="New domain name"]')))
    const editor = container.querySelector('.settings-page')
    const input = editor?.querySelector<HTMLInputElement>('input[aria-label="New domain name"]')
    const selected = editor?.querySelector<HTMLInputElement>('input[aria-label="Selected Domain"]')
    const create = Array.from(editor?.querySelectorAll<HTMLButtonElement>('button') ?? [])
      .find(button => button.textContent?.trim() === 'Add domain')
    if (!editor || !input || !selected || !create) throw new Error('Domain settings editor did not load')
    expect(selected.value).toBe('Default Domain')
    let finishCreate!: (response: Response) => void
    pendingDomainWrite = new Promise(resolve => { finishCreate = resolve })
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, 'Retail')
      input.dispatchEvent(new Event('input', { bubbles: true }))
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => create.click())
    expect(requestedUrls.some(url => url.startsWith('POST ') && url.endsWith('/domains'))).toBe(true)

    authStateMock.override = {
      status: 'error', message: 'Unavailable',
      diagnostic: { severity: 'error', category: 'api_unreachable', summary: 'Unavailable', nextSteps: [] },
    }
    await act(async () => render())
    await flush()
    expect(editor.hasAttribute('inert')).toBe(true)
    requestedUrls.length = 0
    await act(async () => finishCreate(jsonResponse({ domain: { id: 'retail', name: 'Retail', description: '', created_at: '', updated_at: '' } }, 201)))
    await flush()

    expect(container.querySelector('.settings-page')).toBe(editor)
    expect(editor.hasAttribute('inert')).toBe(true)
    expect(selected.value).toBe('Default Domain')
    expect(container.textContent).toContain('Domain "Retail" created.')
    expect(requestedUrls.some(url => new URL(url, window.location.origin).pathname.endsWith('/domains'))).toBe(false)
    expect(window.location.hash).toContain('projectId=project-1')
  })
})
