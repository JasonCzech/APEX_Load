// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useAdminSupport } from '../hooks/AdminSupportContext'
import { AdminSupportProvider } from '../hooks/AdminSupportRoot'
import { KeyboardShortcutProvider } from '../hooks/KeyboardShortcutRoot'
import { clearRecentApiFailures, getRecentApiFailures } from '../hooks/apiClient'
import type { DashboardAdminSupportSettings } from '../types/settings'
import { clearRecentClientErrors, getRecentClientErrors, installClientErrorReporting } from '../utils/clientErrorReporting'
import AdminSupportDialog from './AdminSupportDialog'
import AdminSupportLauncher from './AdminSupportLauncher'
import AdminSupportSettingsPanel from './AdminSupportSettingsPanel'
import {
  DEFAULT_SETTINGS,
  normalizeDashboardSystemSettings,
  validateSettingsDetailed,
} from './settingsPageModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const supportApiMocks = vi.hoisted(() => ({
  getSupportStatus: vi.fn(),
  createSupportRequest: vi.fn(),
  saveAdminSupportCredentials: vi.fn(),
  deleteAdminSupportCredentials: vi.fn(),
  testAdminSupportWebhook: vi.fn(),
  listAdminSupportRequests: vi.fn(),
  getAdminSupportRequest: vi.fn(),
  updateAdminSupportRequestStatus: vi.fn(),
  retryAdminSupportDelivery: vi.fn(),
}))

const desktopMocks = vi.hoisted(() => ({
  bridge: null as null | { ExportDiagnostics?: () => Promise<string> },
  desktopSurface: false,
}))

vi.mock('../hooks/api/useSupportApi', () => ({
  useSupportApi: () => ({ ...supportApiMocks }),
}))

vi.mock('../hooks/apiClient', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../hooks/apiClient')>()
  return {
    ...actual,
    request: (endpoint: string, options?: RequestInit & { silent?: boolean }) => {
      if (endpoint === '/support/status') {
        return supportApiMocks.getSupportStatus()
      }
      return actual.request(endpoint, options)
    },
  }
})

vi.mock('../desktop/desktopBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../desktop/desktopBridge')>()
  return {
    ...actual,
    getDesktopBridge: () => desktopMocks.bridge,
    isDesktopSurface: () => desktopMocks.desktopSurface,
    isMacDesktop: () => false,
  }
})

function DialogTriggerHarness() {
  const { openSupportDialog } = useAdminSupport()
  return (
    <>
      <button
        type="button"
        data-testid="open-prefilled-support"
        onClick={() => openSupportDialog({
          category: 'bug',
          severity: 'high',
          source: 'operator_ui',
        })}
      >
        Trigger dialog
      </button>
      <button
        type="button"
        data-testid="open-full-prefilled-support"
        onClick={() => openSupportDialog({
          category: 'assistance',
          severity: 'normal',
          source: 'ai_companion',
          title: 'Prefilled AI summary',
          description: 'Prefilled AI details',
        })}
      >
        Trigger full prefill
      </button>
    </>
  )
}

describe('Admin support launcher, dialog, settings panel & diagnostics', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    Object.values(supportApiMocks).forEach(fn => fn.mockReset())
    desktopMocks.bridge = null
    desktopMocks.desktopSurface = false
    clearRecentClientErrors()
    clearRecentApiFailures()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    document.querySelectorAll('.ux-dialog-layer').forEach(node => node.remove())
  })

  it('hides launcher for non-admins when unconfigured and shows setup link for system_admin', async () => {
    supportApiMocks.getSupportStatus.mockResolvedValue({
      enabled: false,
      configured: false,
      allow_agent_requests: false,
    })

    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <AdminSupportProvider>
            <AdminSupportLauncher canManageSystem={false} currentHash="#/dashboard" />
          </AdminSupportProvider>
        </KeyboardShortcutProvider>,
      )
    })
    expect(container.querySelector('[data-testid="admin-support-launcher"]')).toBeNull()
    expect(container.querySelector('[data-testid="admin-support-setup-link"]')).toBeNull()

    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <AdminSupportProvider>
            <AdminSupportLauncher canManageSystem currentHash="#/dashboard" />
          </AdminSupportProvider>
        </KeyboardShortcutProvider>,
      )
    })
    const setupLink = container.querySelector('[data-testid="admin-support-setup-link"]') as HTMLAnchorElement | null
    expect(setupLink).not.toBeNull()
    expect(setupLink?.getAttribute('href')).toContain('setting=admin-support')
  })

  it('validates fields after blur/submit, guards dirty drafts on cancel, and submits with desktop diagnostics', async () => {
    supportApiMocks.getSupportStatus.mockResolvedValue({
      enabled: true,
      configured: true,
      allow_agent_requests: false,
      channel_label: '#apex-admin-triage',
      guidance: 'Share the active run ID.',
    })
    supportApiMocks.createSupportRequest.mockResolvedValue({
      id: 'sup_test_123',
      status: 'open',
      delivery_status: 'accepted',
      channel_label: '#apex-admin-triage',
      created_at: '2026-11-21T20:00:00Z',
    })
    desktopMocks.desktopSurface = true
    desktopMocks.bridge = {
      ExportDiagnostics: vi.fn().mockResolvedValue(JSON.stringify({
        product: 'APEX Load Desktop',
        version: '2.0.0',
        os: 'darwin',
      })),
    }

    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <AdminSupportProvider>
            <DialogTriggerHarness />
            <AdminSupportLauncher canManageSystem currentHash="#/test/run_77?secret=dontleak&tab=logs" />
            <AdminSupportDialog
              authStatus={{
                enabled: true,
                authenticated: true,
                mode: 'oidc',
                user: { id: 'u1', subject: 'oidc:dana', display_name: 'Dana Ops', email: 'dana@corp.example' },
              }}
              canManageSystem
              currentHash="#/test/run_77?secret=dontleak&tab=logs"
              activeProjectId="proj_1"
              activeProjectName="Checkout"
              activeTestId="run_77"
            />
          </AdminSupportProvider>
        </KeyboardShortcutProvider>,
      )
    })

    const launcher = container.querySelector('[data-testid="admin-support-launcher"]') as HTMLButtonElement
    expect(launcher).not.toBeNull()

    await act(async () => {
      launcher.click()
    })

    const dialog = document.querySelector('dialog.admin-support-dialog') as HTMLDialogElement
    expect(dialog).not.toBeNull()
    expect(dialog.getAttribute('role')).toBeNull()
    expect(dialog.getAttribute('aria-modal')).toBeNull()

    const titleInput = dialog.querySelector('input[name="title"]') as HTMLInputElement
    const descInput = dialog.querySelector('textarea[name="description"]') as HTMLTextAreaElement
    expect(titleInput.getAttribute('aria-invalid')).toBe('false')
    expect(descInput.getAttribute('aria-invalid')).toBe('false')

    // Attempting submit while empty triggers post-interaction validation without calling API.
    const form = dialog.querySelector('form') as HTMLFormElement
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest).not.toHaveBeenCalled()
    expect(titleInput.getAttribute('aria-invalid')).toBe('true')

    // Fill fields -> form becomes dirty -> native cancel (Esc) shows discard guard instead of closing!
    const nativeInputSetter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
    const nativeTextareaSetter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set

    await act(async () => {
      nativeInputSetter?.call(titleInput, 'Generator pool stuck in draining')
      titleInput.dispatchEvent(new Event('input', { bubbles: true }))
      nativeTextareaSetter?.call(descInput, 'Observed pool p-east staying at 0 ready pods after drain.')
      descInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(titleInput.getAttribute('aria-invalid')).toBe('false')

    await act(async () => {
      const cancelEvt = new Event('cancel', { cancelable: true })
      dialog.dispatchEvent(cancelEvt)
    })
    expect(document.querySelector('dialog.admin-support-dialog')).not.toBeNull()
    expect(dialog.textContent).toContain('Discard draft')

    const keepBtn = Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Keep editing')!
    await act(async () => {
      keepBtn.click()
    })
    expect(supportApiMocks.createSupportRequest).not.toHaveBeenCalled()
    const submitBtn = Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Send request')!
    expect(submitBtn).toBeDefined()
    expect(submitBtn).not.toBe(keepBtn)

    // Submit valid request -> query secret stripped from page_route, desktop_diagnostics attached!
    await act(async () => {
      // Back-to-back synchronous submit events in the same tick must only call createSupportRequest once!
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest).toHaveBeenCalledTimes(1)
    const [submittedPayload, idemKey] = supportApiMocks.createSupportRequest.mock.calls[0]
    expect(submittedPayload.page_route).toBe('#/test/run_77?tab=logs')
    expect(submittedPayload.page_route).not.toContain('dontleak')
    expect(submittedPayload.desktop_diagnostics).toEqual(expect.objectContaining({ product: 'APEX Load Desktop' }))
    expect(idemKey).toMatch(/^sup-ui-/)
    expect(dialog.querySelector('[data-testid="admin-support-confirmation"]')?.textContent).toContain('sup_test_123')
  })

  it('manages Entra credentials, triage status transitions, and Client-reported (unverified) bundle badges', async () => {
    supportApiMocks.listAdminSupportRequests.mockResolvedValue({
      requests: [
        {
          id: 'sup_req_1',
          category: 'bug',
          severity: 'blocking',
          source: 'operator_ui',
          status: 'open',
          delivery_status: 'failed',
          delivery_attempts: 1,
          delivery_error: 'Teams Workflows webhook returned HTTP 502',
          reporter_type: 'user',
          reporter_subject: 'oidc:alex',
          reporter_display_name: 'Alex Perf',
          reporter_email: 'alex@corp.example',
          title: 'Cannot stop shakeout run',
          description: 'Stop button returned 502.',
          created_at: '2026-11-21T20:00:00Z',
          updated_at: '2026-11-21T20:00:00Z',
        },
      ],
      total: 1,
      limit: 50,
      offset: 0,
    })
    supportApiMocks.getAdminSupportRequest.mockResolvedValue({
      request: {
        id: 'sup_req_1',
        category: 'bug',
        severity: 'blocking',
        source: 'operator_ui',
        status: 'open',
        delivery_status: 'failed',
        delivery_attempts: 1,
        delivery_error: 'Teams Workflows webhook returned HTTP 502',
        reporter_type: 'user',
        reporter_subject: 'oidc:alex',
        reporter_display_name: 'Alex Perf',
        reporter_email: 'alex@corp.example',
        title: 'Cannot stop shakeout run',
        description: 'Stop button returned 502.',
        created_at: '2026-11-21T20:00:00Z',
        updated_at: '2026-11-21T20:00:00Z',
      },
      diagnostic_bundle: {
        schema_version: 'admin-support-bundle/v1',
        generated_at: '2026-11-21T20:00:00Z',
        app_build: { version: '2.0.0', surface: 'web' },
        reporter: { principal_type: 'user', subject: 'oidc:alex', display_name: 'Alex Perf' },
        verified_context: { project_id: 'proj_1', project_name: 'Checkout' },
        run_diagnostics: null,
        replay_diagnostics: null,
        client_reported: {
          trust_notice: 'Client-reported fields are supplied by the caller browser or agent and are not server-verified.',
          client_errors: [{ kind: 'error', message: 'Boom' }],
          api_failures: [],
          ai_companion_turns: [],
        },
        truncation_notes: [],
      },
    })
    supportApiMocks.updateAdminSupportRequestStatus.mockResolvedValue({
      request: {
        id: 'sup_req_1',
        category: 'bug',
        severity: 'blocking',
        source: 'operator_ui',
        status: 'acknowledged',
        status_updated_by: 'Admin',
        delivery_status: 'failed',
        delivery_attempts: 1,
        reporter_type: 'user',
        reporter_subject: 'oidc:alex',
        title: 'Cannot stop shakeout run',
        description: 'Stop button returned 502.',
        created_at: '2026-11-21T20:00:00Z',
        updated_at: '2026-11-21T20:01:00Z',
      },
    })
    supportApiMocks.saveAdminSupportCredentials.mockResolvedValue({
      ok: true,
      has_stored_webhook_url: true,
      has_stored_client_secret: true,
      webhook_host: 'default11.environment.api.powerplatform.com',
    })

    const baseAdminSupport: DashboardAdminSupportSettings = {
      enabled: true,
      dashboard_base_url: 'https://apexload.corp.example',
      entra_auth_mode: 'client_secret',
      tenant_id: '11111111-2222-3333-4444-555555555555',
      client_id: 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee',
      auth_base_url: 'https://login.microsoftonline.com',
      scope: 'https://service.flow.microsoft.com/.default',
      allow_agent_requests: false,
      retention_days: 30,
      key_storage_available: true,
    }
    const onCredentialsChanged = vi.fn()

    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={baseAdminSupport}
          savedRevision="rev_1"
          onChange={vi.fn()}
          onCredentialsChanged={onCredentialsChanged}
          selectedResourceId="sup_req_1"
        />,
      )
    })

    const inspector = container.querySelector('[data-testid="admin-support-inspector"]')
    expect(inspector).not.toBeNull()
    expect(inspector?.textContent).toContain('Client-reported (unverified)')
    expect(supportApiMocks.listAdminSupportRequests).toHaveBeenCalledTimes(1)
    expect(supportApiMocks.getAdminSupportRequest).toHaveBeenCalledTimes(1)

    const ackButton = Array.from(inspector!.querySelectorAll('button')).find(b => b.textContent === 'Mark acknowledged')!
    await act(async () => {
      ackButton.click()
    })
    expect(supportApiMocks.updateAdminSupportRequestStatus).toHaveBeenCalledWith('sup_req_1', 'open', 'acknowledged')
    // Bundle sections and Copy bundle JSON remain intact after status transition!
    expect(inspector?.textContent).toContain('Verified server context')
    expect(inspector?.textContent).toContain('Client-reported (unverified)')

    // Failed retry surfaces persistent actionError banner without closing or wiping the bundle inspector!
    supportApiMocks.retryAdminSupportDelivery.mockRejectedValueOnce(new Error('Microsoft Teams Workflows delivery retry failed: HTTP 502'))
    const retryButton = Array.from(inspector!.querySelectorAll('button')).find(b => b.textContent === 'Retry delivery')!
    await act(async () => {
      retryButton.click()
    })
    const actionErr = container.querySelector('[data-testid="admin-support-action-error"]')
    expect(actionErr?.textContent).toContain('HTTP 502')
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).toContain('Client-reported (unverified)')

    // Save write-only webhook URL
    const webhookField = container.querySelector('[data-setting-field="admin_support.stored_webhook_url"] input') as HTMLInputElement
    const saveWebhookBtn = Array.from(
      container.querySelectorAll('[data-setting-field="admin_support.stored_webhook_url"] button'),
    ).find(b => b.textContent === 'Save webhook URL') as HTMLButtonElement
    const nativeSetter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      nativeSetter?.call(webhookField, 'https://default11.environment.api.powerplatform.com/powerautomate/automations/direct/workflows/1/triggers/manual/paths/invoke')
      webhookField.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      saveWebhookBtn.click()
    })
    expect(supportApiMocks.saveAdminSupportCredentials).toHaveBeenCalledTimes(1)
    expect(onCredentialsChanged).toHaveBeenCalledWith(expect.objectContaining({ has_stored_webhook_url: true }))
  })

  it('validates Admin support settings in settingsPageModel and wipes client rings cleanly', () => {
    const invalid = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      admin_support: {
        enabled: true,
        dashboard_base_url: '',
        entra_auth_mode: 'client_secret',
        tenant_id: 'not-a-guid',
        client_id: '',
        auth_base_url: 'https://login.microsoftonline.com',
        scope: 'https://service.flow.microsoft.com/bad',
        allow_agent_requests: false,
        retention_days: 999,
      },
    })
    const issues = validateSettingsDetailed(invalid)
    const fields = issues.map(i => i.field)
    expect(fields).toContain('admin_support.dashboard_base_url')
    expect(fields).toContain('admin_support.tenant_id')
    expect(fields).toContain('admin_support.client_id')
    expect(fields).toContain('admin_support.scope')
    expect(fields).toContain('admin_support.retention_days')

    const uninstall = installClientErrorReporting(async () => 204)
    window.dispatchEvent(new ErrorEvent('error', { message: 'Synthetic render crash' }))
    expect(getRecentClientErrors().length).toBeGreaterThan(0)
    clearRecentClientErrors()
    clearRecentApiFailures()
    expect(getRecentClientErrors()).toEqual([])
    expect(getRecentApiFailures()).toEqual([])
    uninstall()
  })

  it('rotates Idempotency-Key on edit after failure, preserves focus, guards out-of-order detail loads, and allows clearing retention_days', async () => {
    supportApiMocks.getSupportStatus.mockResolvedValue({
      enabled: true,
      configured: true,
      allow_agent_requests: false,
    })
    supportApiMocks.createSupportRequest
      .mockRejectedValueOnce(new Error('Network glitch'))
      .mockRejectedValueOnce(new Error('Network glitch 2'))
      .mockResolvedValueOnce({
        id: 'sup_retry_ok',
        status: 'open',
        delivery_status: 'accepted',
        created_at: '2026-11-21T20:05:00Z',
      })

    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <AdminSupportProvider>
            <DialogTriggerHarness />
            <AdminSupportDialog canManageSystem />
          </AdminSupportProvider>
        </KeyboardShortcutProvider>,
      )
    })

    const trigger = container.querySelector('[data-testid="open-prefilled-support"]') as HTMLButtonElement
    await act(async () => {
      trigger.click()
    })

    const dialog = document.querySelector('dialog.admin-support-dialog') as HTMLDialogElement
    const titleInput = dialog.querySelector('input[name="title"]') as HTMLInputElement
    const descInput = dialog.querySelector('textarea[name="description"]') as HTMLTextAreaElement
    const submitBtn = Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Send request') as HTMLButtonElement
    const nativeInputSetter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
    const nativeTextareaSetter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set

    await act(async () => {
      nativeInputSetter?.call(titleInput, 'First summary')
      titleInput.dispatchEvent(new Event('input', { bubbles: true }))
      nativeTextareaSetter?.call(descInput, 'First details')
      descInput.dispatchEvent(new Event('input', { bubbles: true }))
    })

    await act(async () => {
      submitBtn.focus()
    })
    const form = dialog.querySelector('form') as HTMLFormElement
    await act(async () => {
      // Back-to-back synchronous submit events in the same tick must only call createSupportRequest once!
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest).toHaveBeenCalledTimes(1)
    const firstKey = supportApiMocks.createSupportRequest.mock.calls[0][1]
    // Failed submit must not steal focus back to titleInput!
    expect(document.activeElement).not.toBe(titleInput)

    // Unedited retry reuses the same Idempotency-Key.
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest.mock.calls[1][1]).toBe(firstKey)

    // Editing a field after failure rotates Idempotency-Key so server does not return 409!
    await act(async () => {
      nativeInputSetter?.call(titleInput, 'Updated summary after error')
      titleInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest.mock.calls[2][1]).not.toBe(firstKey)

    // Out-of-order detail load guard + clearable retention_days input in AdminSupportSettingsPanel
    let resolveReqA!: (v: unknown) => void
    let resolveReqB!: (v: unknown) => void
    supportApiMocks.listAdminSupportRequests.mockResolvedValue({
      requests: [
        {
          id: 'sup_A',
          category: 'bug',
          severity: 'normal',
          source: 'operator_ui',
          status: 'open',
          delivery_status: 'accepted',
          delivery_attempts: 1,
          reporter_type: 'user',
          reporter_subject: 'oidc:a',
          title: 'Request Alpha',
          description: 'Alpha body',
          created_at: '2026-11-21T20:00:00Z',
          updated_at: '2026-11-21T20:00:00Z',
        },
        {
          id: 'sup_B',
          category: 'assistance',
          severity: 'high',
          source: 'operator_ui',
          status: 'open',
          delivery_status: 'accepted',
          delivery_attempts: 1,
          reporter_type: 'user',
          reporter_subject: 'oidc:b',
          title: 'Request Bravo',
          description: 'Bravo body',
          created_at: '2026-11-21T20:01:00Z',
          updated_at: '2026-11-21T20:01:00Z',
        },
      ],
      total: 2,
      limit: 50,
      offset: 0,
    })
    supportApiMocks.getAdminSupportRequest.mockImplementation((id: string) => new Promise((resolve) => {
      if (id === 'sup_A') resolveReqA = resolve
      else resolveReqB = resolve
    }))

    const onSelectResourceId = vi.fn()
    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={{
            enabled: true,
            dashboard_base_url: 'https://apexload.corp.example',
            entra_auth_mode: 'client_secret',
            tenant_id: '11111111-2222-3333-4444-555555555555',
            client_id: 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee',
            auth_base_url: 'https://login.microsoftonline.com',
            scope: 'https://service.flow.microsoft.com/.default',
            allow_agent_requests: false,
            retention_days: 30,
            key_storage_available: true,
          }}
          onChange={vi.fn()}
          onSelectResourceId={onSelectResourceId}
        />,
      )
    })

    const btnA = container.querySelector('[data-testid="support-request-row-sup_A"] button:last-child') as HTMLButtonElement
    const btnB = container.querySelector('[data-testid="support-request-row-sup_B"] button:last-child') as HTMLButtonElement
    await act(async () => { btnA.click() })
    await act(async () => { btnB.click() })
    expect(onSelectResourceId).toHaveBeenLastCalledWith('sup_B')

    await act(async () => {
      resolveReqB({
        request: {
          id: 'sup_B', category: 'assistance', severity: 'high', source: 'operator_ui', status: 'open',
          delivery_status: 'accepted', delivery_attempts: 1, reporter_type: 'user', reporter_subject: 'oidc:b',
          title: 'Request Bravo', description: 'Bravo body', created_at: '2026-11-21T20:01:00Z', updated_at: '2026-11-21T20:01:00Z',
        },
      })
    })
    await act(async () => {
      resolveReqA({
        request: {
          id: 'sup_A', category: 'bug', severity: 'normal', source: 'operator_ui', status: 'open',
          delivery_status: 'accepted', delivery_attempts: 1, reporter_type: 'user', reporter_subject: 'oidc:a',
          title: 'Request Alpha', description: 'Alpha body', created_at: '2026-11-21T20:00:00Z', updated_at: '2026-11-21T20:00:00Z',
        },
      })
    })
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).toContain('Request Bravo')
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).not.toContain('Request Alpha')

    // Clearing retention_days keeps empty draft while typing instead of snapping back to 30!
    const retentionInput = container.querySelector('[data-setting-field="admin_support.retention_days"] input') as HTMLInputElement
    await act(async () => {
      nativeInputSetter?.call(retentionInput, '')
      retentionInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(retentionInput.value).toBe('')
  })

  it('switches native dialog closedby to closerequest while a clean prefilled submission is in flight', async () => {
    supportApiMocks.getSupportStatus.mockResolvedValue({
      enabled: true,
      configured: true,
      allow_agent_requests: false,
    })
    let resolveSubmit!: (value: unknown) => void
    supportApiMocks.createSupportRequest.mockImplementation(() => new Promise((resolve) => {
      resolveSubmit = resolve
    }))

    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <AdminSupportProvider>
            <DialogTriggerHarness />
            <AdminSupportDialog canManageSystem />
          </AdminSupportProvider>
        </KeyboardShortcutProvider>,
      )
    })

    const fullPrefillBtn = container.querySelector('[data-testid="open-full-prefilled-support"]') as HTMLButtonElement
    await act(async () => {
      fullPrefillBtn.click()
    })

    const dialog = document.querySelector('dialog.admin-support-dialog') as HTMLDialogElement
    expect(dialog.getAttribute('closedby')).toBe('any')

    const form = dialog.querySelector('form') as HTMLFormElement
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(dialog.getAttribute('closedby')).toBe('closerequest')

    await act(async () => {
      resolveSubmit({
        id: 'sup_prefill_done',
        status: 'open',
        delivery_status: 'accepted',
        created_at: '2026-11-21T20:10:00Z',
      })
    })
    expect(dialog.querySelector('[data-testid="admin-support-confirmation"]')).not.toBeNull()
  })

  it('does not overwrite a newly selected request inspector when an in-flight retry for an earlier request settles', async () => {
    supportApiMocks.listAdminSupportRequests.mockResolvedValue({
      requests: [
        {
          id: 'sup_1', category: 'bug', severity: 'normal', source: 'operator_ui', status: 'open',
          delivery_status: 'failed', delivery_attempts: 1, reporter_type: 'user', reporter_subject: 'oidc:a',
          title: 'First request title', description: 'First body', created_at: '2026-11-21T20:00:00Z', updated_at: '2026-11-21T20:00:00Z',
        },
        {
          id: 'sup_2', category: 'assistance', severity: 'high', source: 'operator_ui', status: 'open',
          delivery_status: 'accepted', delivery_attempts: 1, reporter_type: 'user', reporter_subject: 'oidc:b',
          title: 'Second request title', description: 'Second body', created_at: '2026-11-21T20:01:00Z', updated_at: '2026-11-21T20:01:00Z',
        },
      ],
      total: 2,
      limit: 50,
      offset: 0,
    })
    supportApiMocks.getAdminSupportRequest.mockImplementation(async (id: string) => ({
      request: {
        id,
        category: 'bug',
        severity: 'normal',
        source: 'operator_ui',
        status: 'open',
        delivery_status: id === 'sup_1' ? 'failed' : 'accepted',
        delivery_attempts: 1,
        reporter_type: 'user',
        reporter_subject: 'oidc:user',
        title: id === 'sup_1' ? 'First request title' : 'Second request title',
        description: 'Body',
        created_at: '2026-11-21T20:00:00Z',
        updated_at: '2026-11-21T20:00:00Z',
      },
    }))

    let resolveRetrySup1!: (val: unknown) => void
    supportApiMocks.retryAdminSupportDelivery.mockImplementation(() => new Promise((resolve) => {
      resolveRetrySup1 = resolve
    }))

    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={{
            enabled: true,
            dashboard_base_url: 'https://apexload.corp.example',
            entra_auth_mode: 'client_secret',
            tenant_id: '11111111-2222-3333-4444-555555555555',
            client_id: 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee',
            auth_base_url: 'https://login.microsoftonline.com',
            scope: 'https://service.flow.microsoft.com/.default',
            allow_agent_requests: false,
            retention_days: 30,
            key_storage_available: true,
          }}
          onChange={vi.fn()}
          selectedResourceId="sup_1"
        />,
      )
    })

    const inspector = container.querySelector('[data-testid="admin-support-inspector"]')!
    expect(inspector.textContent).toContain('First request title')

    // Start retry on sup_1 while sup_1 is selected
    const retryBtn = Array.from(inspector.querySelectorAll('button')).find(b => b.textContent === 'Retry delivery')!
    await act(async () => {
      retryBtn.click()
    })

    // Switch selection to sup_2 BEFORE sup_1's retry settles
    const row2Btn = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="support-request-row-sup_2"] button')).find(
      b => b.textContent === 'Inspect bundle',
    )!
    await act(async () => {
      row2Btn.click()
    })
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).toContain('Second request title')

    // Now resolve sup_1's in-flight retry -> must NOT overwrite sup_2's open inspector!
    await act(async () => {
      resolveRetrySup1({
        request: {
          id: 'sup_1', category: 'bug', severity: 'normal', source: 'operator_ui', status: 'open',
          delivery_status: 'accepted', delivery_attempts: 2, reporter_type: 'user', reporter_subject: 'oidc:a',
          title: 'First request title', description: 'First body', created_at: '2026-11-21T20:00:00Z', updated_at: '2026-11-21T20:02:00Z',
        },
      })
    })
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).toContain('Second request title')
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).not.toContain('First request title')

    // Also verify same-request race: a slow loadRequestDetail('sup_1') resolving AFTER row Retry delivery('sup_1')
    // settles must NOT overwrite the newer accepted retry state back to stale failed!
    let resolveSlowDetailSup1!: (val: unknown) => void
    supportApiMocks.getAdminSupportRequest.mockImplementationOnce(() => new Promise((resolve) => {
      resolveSlowDetailSup1 = resolve
    }))
    supportApiMocks.retryAdminSupportDelivery.mockResolvedValueOnce({
      request: {
        id: 'sup_1', category: 'bug', severity: 'normal', source: 'operator_ui', status: 'open',
        delivery_status: 'accepted', delivery_attempts: 3, reporter_type: 'user', reporter_subject: 'oidc:a',
        title: 'First request fresh retry', description: 'First body', created_at: '2026-11-21T20:00:00Z', updated_at: '2026-11-21T20:03:00Z',
      },
    })

    const row1InspectBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="support-request-row-sup_1"] button')).find(
      b => b.textContent === 'Inspect bundle',
    )!
    await act(async () => {
      row1InspectBtn.click()
    })
    const row1RetryBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="support-request-row-sup_1"] button')).find(
      b => b.textContent === 'Retry delivery',
    )!
    await act(async () => {
      row1RetryBtn.click()
    })
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).toContain('First request fresh retry')

    await act(async () => {
      resolveSlowDetailSup1({
        request: {
          id: 'sup_1', category: 'bug', severity: 'normal', source: 'operator_ui', status: 'open',
          delivery_status: 'failed', delivery_attempts: 1, reporter_type: 'user', reporter_subject: 'oidc:a',
          title: 'Stale pre-retry title', description: 'First body', created_at: '2026-11-21T20:00:00Z', updated_at: '2026-11-21T20:00:00Z',
        },
      })
    })
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).toContain('First request fresh retry')
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).not.toContain('Stale pre-retry title')
  })

  it('freezes the attempted payload across late ExportDiagnostics resolution and prop updates on unedited retry, then promotes deferred diagnostics on edit', async () => {
    supportApiMocks.getSupportStatus.mockResolvedValue({
      enabled: true,
      configured: true,
      allow_agent_requests: false,
    })
    supportApiMocks.createSupportRequest
      .mockRejectedValueOnce(new Error('Client read timeout'))
      .mockRejectedValueOnce(new Error('Second read timeout'))
      .mockResolvedValueOnce({
        id: 'sup_late_diag_ok',
        status: 'open',
        delivery_status: 'accepted',
        created_at: '2026-11-21T20:15:00Z',
      })

    let resolveDesktopDiag!: (raw: string) => void
    desktopMocks.desktopSurface = true
    desktopMocks.bridge = {
      ExportDiagnostics: vi.fn(() => new Promise<string>((resolve) => {
        resolveDesktopDiag = resolve
      })),
    }

    const renderWithHash = (hash: string) => (
      <KeyboardShortcutProvider>
        <AdminSupportProvider>
          <DialogTriggerHarness />
          <AdminSupportDialog canManageSystem currentHash={hash} />
        </AdminSupportProvider>
      </KeyboardShortcutProvider>
    )

    await act(async () => {
      root.render(renderWithHash('#/scripts'))
    })

    const trigger = container.querySelector('[data-testid="open-prefilled-support"]') as HTMLButtonElement
    await act(async () => {
      trigger.click()
    })

    const dialog = document.querySelector('dialog.admin-support-dialog') as HTMLDialogElement
    const titleInput = dialog.querySelector('input[name="title"]') as HTMLInputElement
    const descInput = dialog.querySelector('textarea[name="description"]') as HTMLTextAreaElement
    const form = dialog.querySelector('form') as HTMLFormElement
    const nativeInputSetter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
    const nativeTextareaSetter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set

    await act(async () => {
      nativeInputSetter?.call(titleInput, 'Desktop bridge slow export')
      titleInput.dispatchEvent(new Event('input', { bubbles: true }))
      nativeTextareaSetter?.call(descInput, 'Submitted before ExportDiagnostics resolved.')
      descInput.dispatchEvent(new Event('input', { bubbles: true }))
    })

    // Attempt 1: ExportDiagnostics still pending -> desktop_diagnostics is undefined.
    await act(async () => {
      // Back-to-back synchronous submit events in the same tick must only call createSupportRequest once!
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest).toHaveBeenCalledTimes(1)
    const [firstPayload, firstKey] = supportApiMocks.createSupportRequest.mock.calls[0]
    expect(firstPayload.desktop_diagnostics).toBeUndefined()
    expect(firstPayload.page_route).toBe('#/scripts')

    // Late ExportDiagnostics resolves AND currentHash prop updates while operator has not edited the form.
    await act(async () => {
      resolveDesktopDiag(JSON.stringify({ product: 'APEX Load Desktop', version: '2.1.0' }))
      root.render(renderWithHash('#/scripts?tab=json'))
    })

    // Attempt 2 (unedited retry): must send the exact same Idempotency-Key AND identical payload (no 409 drift).
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest).toHaveBeenCalledTimes(2)
    const [secondPayload, secondKey] = supportApiMocks.createSupportRequest.mock.calls[1]
    expect(secondKey).toBe(firstKey)
    expect(secondPayload).toEqual(firstPayload)
    expect(secondPayload.desktop_diagnostics).toBeUndefined()

    // Editing a field rotates Idempotency-Key and promotes the deferred desktop diagnostics.
    await act(async () => {
      nativeInputSetter?.call(titleInput, 'Desktop bridge slow export (edited)')
      titleInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest).toHaveBeenCalledTimes(3)
    const [thirdPayload, thirdKey] = supportApiMocks.createSupportRequest.mock.calls[2]
    expect(thirdKey).not.toBe(firstKey)
    expect(thirdPayload.title).toBe('Desktop bridge slow export (edited)')
    expect(thirdPayload.page_route).toBe('#/scripts?tab=json')
    expect(thirdPayload.desktop_diagnostics).toEqual({ product: 'APEX Load Desktop', version: '2.1.0' })
  })

  it('disables all form inputs and blocks mid-flight edits or Idempotency-Key rotation while submitting is true', async () => {
    supportApiMocks.getSupportStatus.mockResolvedValue({
      enabled: true,
      configured: true,
      allow_agent_requests: false,
    })

    let rejectFirstAttempt!: (reason?: unknown) => void
    supportApiMocks.createSupportRequest
      .mockImplementationOnce(() => new Promise((_, reject) => {
        rejectFirstAttempt = reject
      }))
      .mockResolvedValueOnce({
        id: 'sup_inflight_retry_ok',
        status: 'open',
        delivery_status: 'accepted',
        created_at: '2026-11-21T20:20:00Z',
      })

    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <AdminSupportProvider>
            <DialogTriggerHarness />
            <AdminSupportDialog canManageSystem />
          </AdminSupportProvider>
        </KeyboardShortcutProvider>,
      )
    })

    const trigger = container.querySelector('[data-testid="open-full-prefilled-support"]') as HTMLButtonElement
    await act(async () => {
      trigger.click()
    })

    const dialog = document.querySelector('dialog.admin-support-dialog') as HTMLDialogElement
    const form = dialog.querySelector('form') as HTMLFormElement
    const titleInput = dialog.querySelector('input[name="title"]') as HTMLInputElement
    const descInput = dialog.querySelector('textarea[name="description"]') as HTMLTextAreaElement
    const contactInput = dialog.querySelector('input[name="contact_note"]') as HTMLInputElement
    const attachCheckbox = dialog.querySelector('input[name="attach_diagnostics"]') as HTMLInputElement
    const radios = Array.from(dialog.querySelectorAll<HTMLInputElement>('input[type="radio"]'))

    await act(async () => {
      // Back-to-back synchronous submit events in the same tick must only call createSupportRequest once!
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest).toHaveBeenCalledTimes(1)
    const [firstPayload, firstKey] = supportApiMocks.createSupportRequest.mock.calls[0]

    // Every editable control must be disabled while submitting is true!
    expect(titleInput.disabled).toBe(true)
    expect(descInput.disabled).toBe(true)
    expect(contactInput.disabled).toBe(true)
    expect(attachCheckbox.disabled).toBe(true)
    for (const radio of radios) {
      expect(radio.disabled).toBe(true)
    }

    // Even programmatic DOM input/change events while submitting must NOT mutate state or rotate Idempotency-Key.
    const nativeInputSetter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      nativeInputSetter?.call(titleInput, 'Mid-flight edit attempt')
      titleInput.dispatchEvent(new Event('input', { bubbles: true }))
      attachCheckbox.dispatchEvent(new Event('change', { bubbles: true }))
    })

    // First attempt rejects -> controls unlock, title stays untouched, and unedited retry reuses firstKey + firstPayload!
    await act(async () => {
      rejectFirstAttempt(new Error('Gateway timeout'))
    })
    expect(titleInput.disabled).toBe(false)
    expect(titleInput.value).toBe('Prefilled AI summary')

    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(supportApiMocks.createSupportRequest).toHaveBeenCalledTimes(2)
    const [retryPayload, retryKey] = supportApiMocks.createSupportRequest.mock.calls[1]
    expect(retryKey).toBe(firstKey)
    expect(retryPayload).toEqual(firstPayload)
  })

  it('closes the open request inspector when selectedResourceId transitions back to undefined on URL navigation', async () => {
    supportApiMocks.listAdminSupportRequests.mockResolvedValue({
      requests: [
        {
          id: 'sup_nav_1',
          category: 'bug',
          severity: 'normal',
          source: 'operator_ui',
          status: 'open',
          delivery_status: 'accepted',
          delivery_attempts: 1,
          reporter_type: 'user',
          reporter_subject: 'oidc:nav',
          title: 'URL deep-linked request',
          description: 'Opened via resourceId query param',
          created_at: '2026-11-21T20:00:00Z',
          updated_at: '2026-11-21T20:00:00Z',
        },
      ],
      total: 1,
      limit: 50,
      offset: 0,
    })
    supportApiMocks.getAdminSupportRequest.mockResolvedValue({
      request: {
        id: 'sup_nav_1',
        category: 'bug',
        severity: 'normal',
        source: 'operator_ui',
        status: 'open',
        delivery_status: 'accepted',
        delivery_attempts: 1,
        reporter_type: 'user',
        reporter_subject: 'oidc:nav',
        title: 'URL deep-linked request',
        description: 'Opened via resourceId query param',
        created_at: '2026-11-21T20:00:00Z',
        updated_at: '2026-11-21T20:00:00Z',
      },
    })

    const baseAdminSupport: DashboardAdminSupportSettings = {
      enabled: true,
      dashboard_base_url: 'https://apexload.corp.example',
      entra_auth_mode: 'client_secret',
      tenant_id: '11111111-2222-3333-4444-555555555555',
      client_id: 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee',
      auth_base_url: 'https://login.microsoftonline.com',
      scope: 'https://service.flow.microsoft.com/.default',
      allow_agent_requests: false,
      retention_days: 30,
      key_storage_available: true,
    }

    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={baseAdminSupport}
          onChange={vi.fn()}
          selectedResourceId="sup_nav_1"
        />,
      )
    })
    expect(container.querySelector('[data-testid="admin-support-inspector"]')?.textContent).toContain('URL deep-linked request')

    // Browser Back removes resourceId from URL -> selectedResourceId transitions from 'sup_nav_1' to undefined.
    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={baseAdminSupport}
          onChange={vi.fn()}
          selectedResourceId={undefined}
        />,
      )
    })
    expect(container.querySelector('[data-testid="admin-support-inspector"]')).toBeNull()
  })

  it('suspends top-layer AdminSupportDialog during session recovery without losing draft state, and fences AdminSupportSettingsPanel across canEdit/canManage transitions', async () => {
    supportApiMocks.getSupportStatus.mockResolvedValue({
      enabled: true,
      configured: true,
      allow_agent_requests: false,
      channel_label: '#ops-support',
    })

    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <AdminSupportProvider suspended={false}>
            <AdminSupportLauncher canManageSystem={false} />
            <DialogTriggerHarness />
            <AdminSupportDialog />
          </AdminSupportProvider>
        </KeyboardShortcutProvider>,
      )
    })

    const openBtn = container.querySelector('[data-testid="open-prefilled-support"]') as HTMLButtonElement
    await act(async () => {
      openBtn.click()
    })
    expect(container.querySelector('[data-testid="admin-support-launcher"]')).not.toBeNull()

    let dialog = document.querySelector('dialog.admin-support-dialog') as HTMLDialogElement
    expect(dialog).not.toBeNull()
    const titleInput = dialog.querySelector('input[type="text"]') as HTMLInputElement
    const detailsInput = dialog.querySelector('textarea') as HTMLTextAreaElement
    const nativeInputSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    const nativeTextareaSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
    await act(async () => {
      nativeInputSetter?.call(titleInput, 'Draft before session expiry')
      titleInput.dispatchEvent(new Event('input', { bubbles: true }))
      nativeTextareaSetter?.call(detailsInput, 'Important unsaved repro details')
      detailsInput.dispatchEvent(new Event('input', { bubbles: true }))
    })

    // Transition into session interruption: top-layer dialog & floating launcher unmount so SessionExpiredDialog is unobstructed.
    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <AdminSupportProvider suspended={true}>
            <AdminSupportLauncher canManageSystem={false} />
            <DialogTriggerHarness />
            <AdminSupportDialog />
          </AdminSupportProvider>
        </KeyboardShortcutProvider>,
      )
    })
    expect(document.querySelector('dialog.admin-support-dialog')).toBeNull()
    expect(container.querySelector('[data-testid="admin-support-launcher"]')).toBeNull()

    // Session recovers: dialog re-opens automatically with exact unsaved draft intact.
    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <AdminSupportProvider suspended={false}>
            <AdminSupportLauncher canManageSystem={false} />
            <DialogTriggerHarness />
            <AdminSupportDialog />
          </AdminSupportProvider>
        </KeyboardShortcutProvider>,
      )
    })
    dialog = document.querySelector('dialog.admin-support-dialog') as HTMLDialogElement
    expect(dialog).not.toBeNull()
    expect((dialog.querySelector('input[type="text"]') as HTMLInputElement).value).toBe('Draft before session expiry')
    expect((dialog.querySelector('textarea') as HTMLTextAreaElement).value).toBe('Important unsaved repro details')

    // Panel fencing: testAdminSupportWebhook populates webhook_host; in-flight listAdminSupportRequests & demotion clear cleanly.
    const baseAdminSupport: DashboardAdminSupportSettings = {
      enabled: true,
      dashboard_base_url: 'https://apexload.corp.example',
      entra_auth_mode: 'client_secret',
      tenant_id: '11111111-2222-3333-4444-555555555555',
      client_id: 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee',
      auth_base_url: 'https://login.microsoftonline.com',
      scope: 'https://service.flow.microsoft.com/.default',
      allow_agent_requests: false,
      retention_days: 30,
      key_storage_available: true,
    }
    let resolveList!: (val: unknown) => void
    supportApiMocks.listAdminSupportRequests.mockImplementationOnce(() => new Promise((resolve) => {
      resolveList = resolve
    }))
    supportApiMocks.testAdminSupportWebhook.mockResolvedValue({
      ok: true,
      delivery_status: 'accepted',
      webhook_host: 'https://prod-01.westus.logic.azure.com',
    })

    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={baseAdminSupport}
          savedRevision="rev-1"
          canEdit={true}
          canManage={true}
          onChange={vi.fn()}
        />,
      )
    })

    const sendTestBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Send test card')!
    await act(async () => {
      sendTestBtn.click()
    })
    expect(container.querySelector('[data-testid="admin-support-test-result"]')?.textContent).toContain('prod-01.westus.logic.azure.com')

    // Flip canEdit false while listAdminSupportRequests is still in flight; keep canManage true (transient hold).
    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={baseAdminSupport}
          savedRevision="rev-1"
          canEdit={false}
          canManage={true}
          onChange={vi.fn()}
        />,
      )
    })
    await act(async () => {
      resolveList({
        requests: [{
          id: 'sup_late', category: 'bug', severity: 'normal', source: 'operator_ui', status: 'open',
          delivery_status: 'accepted', delivery_attempts: 1, reporter_type: 'user', reporter_subject: 'oidc:late',
          title: 'Stale late list row', description: 'Should be ignored', created_at: '2026-11-21T20:00:00Z', updated_at: '2026-11-21T20:00:00Z',
        }],
        total: 1, limit: 50, offset: 0,
      })
    })
    expect(container.querySelector('[data-testid="admin-support-test-result"]')).toBeNull()
    expect(container.textContent).not.toContain('Stale late list row')

    // Permanent demotion (canManage = false) wipes testResult even if props ever changed back.
    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={baseAdminSupport}
          savedRevision="rev-1"
          canEdit={false}
          canManage={false}
          onChange={vi.fn()}
        />,
      )
    })
    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={baseAdminSupport}
          savedRevision="rev-1"
          canEdit={true}
          canManage={true}
          onChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="admin-support-test-result"]')).toBeNull()

    // In-flight retryDelivery settling after canEdit becomes false must not issue stale list/detail GETs via closures.
    let resolveRetryHold!: (val: unknown) => void
    supportApiMocks.listAdminSupportRequests.mockResolvedValue({
      requests: [{
        id: 'sup_hold', category: 'bug', severity: 'normal', source: 'operator_ui', status: 'open',
        delivery_status: 'failed', delivery_attempts: 1, reporter_type: 'user', reporter_subject: 'oidc:hold',
        title: 'Held retry request', description: 'Held body', created_at: '2026-11-21T20:00:00Z', updated_at: '2026-11-21T20:00:00Z',
      }],
      total: 1, limit: 50, offset: 0,
    })
    supportApiMocks.getAdminSupportRequest.mockResolvedValue({
      request: {
        id: 'sup_hold', category: 'bug', severity: 'normal', source: 'operator_ui', status: 'open',
        delivery_status: 'failed', delivery_attempts: 1, reporter_type: 'user', reporter_subject: 'oidc:hold',
        title: 'Held retry request', description: 'Held body', created_at: '2026-11-21T20:00:00Z', updated_at: '2026-11-21T20:00:00Z',
      },
    })
    supportApiMocks.retryAdminSupportDelivery.mockImplementationOnce(() => new Promise((resolve) => {
      resolveRetryHold = resolve
    }))

    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={baseAdminSupport}
          savedRevision="rev-1"
          canEdit={true}
          canManage={true}
          selectedResourceId="sup_hold"
          onChange={vi.fn()}
        />,
      )
    })
    const listCallsBeforeHold = supportApiMocks.listAdminSupportRequests.mock.calls.length
    const detailCallsBeforeHold = supportApiMocks.getAdminSupportRequest.mock.calls.length
    const retryBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Retry delivery')!
    await act(async () => {
      retryBtn.click()
    })

    // Enter transient hold while retryAdminSupportDelivery is still in flight.
    await act(async () => {
      root.render(
        <AdminSupportSettingsPanel
          value={baseAdminSupport}
          savedRevision="rev-1"
          canEdit={false}
          canManage={true}
          selectedResourceId="sup_hold"
          onChange={vi.fn()}
        />,
      )
    })
    await act(async () => {
      resolveRetryHold({
        request: {
          id: 'sup_hold', category: 'bug', severity: 'normal', source: 'operator_ui', status: 'open',
          delivery_status: 'accepted', delivery_attempts: 2, reporter_type: 'user', reporter_subject: 'oidc:hold',
          title: 'Held retry request', description: 'Held body', created_at: '2026-11-21T20:00:00Z', updated_at: '2026-11-21T20:00:01Z',
        },
      })
    })
    expect(supportApiMocks.listAdminSupportRequests.mock.calls.length).toBe(listCallsBeforeHold)
    expect(supportApiMocks.getAdminSupportRequest.mock.calls.length).toBe(detailCallsBeforeHold)
  })
})
