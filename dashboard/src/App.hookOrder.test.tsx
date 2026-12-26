// @vitest-environment jsdom

import { act, type ReactNode } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import App from './App'
import { readAppHistoryIndex, withAppHistoryIndex } from './appRouting'
import { provisionalReadingFixture } from './components/provisionalReadingFixture'
import { DEFAULT_SETTINGS } from './components/settingsPageModel'
import type { WailsDesktopBridge } from './desktop/desktopBridge'
import { ApiProvider } from './hooks/ApiProvider'

const browserRecorderPanelPropsMock = vi.hoisted(() => vi.fn())

vi.mock('./components/BrowserRecorderControlPanel', () => ({
  default: (props: { sessionId: string; folderId?: string; standalone?: boolean }) => {
    browserRecorderPanelPropsMock(props)
    return <div data-testid="mock-browser-recorder-panel">Recorder panel</div>
  },
}))

// Passes through to the real Dashboard and keeps its latest props, so a test
// can open a run the way a run row does.
const dashboardPageProps = vi.hoisted(() => ({ current: undefined as { onSelectTest?: (id: string) => void } | undefined }))
vi.mock('./components/DashboardPage', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./components/DashboardPage')>()
  const RealDashboardPage = actual.default
  return {
    ...actual,
    default: (props: Parameters<typeof RealDashboardPage>[0]) => {
      dashboardPageProps.current = props
      return <RealDashboardPage {...props} />
    },
  }
})

// Regression guard for a reported React Rules-of-Hooks violation:
//   "React has detected a change in the order of Hooks called by AppShell …
//    64. useMemo changed to useCallback"
// said to fire when navigating between top-level left-nav pages
// (Dashboard -> Scenarios -> Execution plans -> …).
//
// This mounts the *real* AppShell tree (all real providers + real custom hooks)
// and drives navigation by clicking the real Sidebar, exactly as a user would.
// Only the network boundary (fetch + WebSocket), animation-frame timers, and the
// auth gate are stubbed, so the component tree — and its hook ordering — is
// exercised unmodified. React emits the hook-order warning via console.error
// before the invariant throws, so the spy below fails the test if any component
// in the tree produces such a warning during these transitions.

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

// Make AuthGate render its children without any network round-trip.
vi.mock('./hooks/useAuthStatus', () => ({
  useAuthStatus: () => ({
    status: 'ready',
    auth: { enabled: false, mode: 'dev', authenticated: false },
  }),
}))

vi.mock('./components/TestExecution', async () => {
  const { useEffect, useState } = await import('react')
  const tabs = [
    ['overview', 'Overview'],
    ['control', 'Control'],
    ['graphs', 'Graphs'],
    ['diagnostics', 'Diagnostics'],
    ['archive', 'Archive'],
    ['action-summary', 'Action summary'],
    ['load-impact', 'Load Impact'],
    ['transaction-drilldown', 'Transaction drill-down'],
  ] as const

  function persistedTab() {
    try {
      const profiles = JSON.parse(window.localStorage.getItem('apexload.execution.workspaceProfiles.v1') || '[]') as Array<{ activeTabId?: string }>
      return profiles.find(profile => profile.activeTabId)?.activeTabId
    } catch {
      return undefined
    }
  }

  function MockTestExecution({
    initialWorkspaceTabId,
    onBack,
    onWorkspaceTabChange,
  }: {
    initialWorkspaceTabId?: string
    onBack: () => void
    onWorkspaceTabChange?: (tabId: typeof tabs[number][0], options: { replace: boolean }) => void
  }) {
    const desiredTab = initialWorkspaceTabId || persistedTab() || 'overview'
    const [activeTab, setActiveTab] = useState(desiredTab)

    useEffect(() => {
      setActiveTab(desiredTab)
      onWorkspaceTabChange?.(desiredTab as typeof tabs[number][0], { replace: true })
    }, [desiredTab, onWorkspaceTabChange])

    return (
      <section aria-label="Mock test execution">
        <button type="button" data-testid="mock-execution-back" onClick={onBack}>Back</button>
        <div role="tablist" aria-label="Test execution workspace tabs">
          {tabs.map(([id, label]) => (
            <button
              key={id}
              type="button"
              role="tab"
              aria-selected={activeTab === id}
              onClick={() => {
                setActiveTab(id)
                onWorkspaceTabChange?.(id, { replace: false })
              }}
            >
              {label}
            </button>
          ))}
        </div>
      </section>
    )
  }

  return {
    default: MockTestExecution,
  }
})

const navigationGuardMock = vi.hoisted(() => {
  const state = {
    dirty: false,
    pending: null as (() => void) | null,
  }
  return {
    state,
    runner: {
      hasDirtyGuard: () => state.dirty,
      markClean: () => undefined,
      runGuarded: (proceed: () => void) => {
        if (state.dirty) {
          state.pending = proceed
        } else {
          proceed()
        }
      },
    },
  }
})

vi.mock('./hooks/NavigationGuardProvider', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./hooks/NavigationGuardProvider')>()
  return {
    ...actual,
    useNavigationGuard: () => undefined,
    useUnsavedWorkGuard: () => undefined,
    useNavigationGuardRunner: () => navigationGuardMock.runner,
  }
})

vi.mock('./hooks/NavigationGuardRoot', () => ({
  NavigationGuardProvider: ({ children }: { children: ReactNode }) => children,
}))

class StubWebSocket {
  static instances: StubWebSocket[] = []
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSING = 2
  static readonly CLOSED = 3
  onopen: (() => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  onmessage: ((event: { data: string }) => void) | null = null
  readyState = StubWebSocket.OPEN
  constructor(public url: string) {
    StubWebSocket.instances.push(this)
  }
  emit(message: unknown) {
    this.onmessage?.({ data: JSON.stringify(message) })
  }
  send() {}
  close() {}
  addEventListener() {}
  removeEventListener() {}
}

type DesktopWindow = typeof window & {
  go?: { main?: { App?: WailsDesktopBridge } }
}

function jsonResponse(body: unknown): Response {
  return {
    ok: true,
    status: 200,
    statusText: 'OK',
    headers: new Headers({ 'content-type': 'application/json' }),
    json: async () => body,
    text: async () => JSON.stringify(body),
    blob: async () => new Blob([JSON.stringify(body)]),
  } as unknown as Response
}

let scopeFixturesEnabled = false
// Each project's own legacy application and release, for runs filed without one.
let legacyFixturesEnabled = false
const projectLegacyApplicationID = 'legacy-0123456789ab'
const projectLegacyReleaseID = 'legacy-imported-0123456789ab'
let domainCatalogFails = false
let adminSettingsAccessEnabled = false
let scriptAuthoringAccessEnabled = false
let scenarioAuthoringAccessEnabled = false

const scopeDomains = [
  { id: 'domain-a', name: 'Domain A', created_at: '', updated_at: '' },
  { id: 'domain-b', name: 'Domain B', created_at: '', updated_at: '' },
]
const scopeProjects = [
  { id: 'project-a', domain_id: 'domain-a', name: 'Project A', created_at: '', updated_at: '' },
  { id: 'project-b', domain_id: 'domain-a', name: 'Project B', created_at: '', updated_at: '' },
  { id: 'project-c', domain_id: 'domain-b', name: 'Project C', created_at: '', updated_at: '' },
  { id: 'project-orphan', domain_id: 'domain-missing', name: 'Orphan Project', created_at: '', updated_at: '' },
]
const projectAWorkspaceQuery = 'projectId=project-a&applicationId=project-a-app-a&releaseId=project-a-app-a-release-a'
const projectBWorkspaceQuery = 'projectId=project-b&applicationId=project-b-app-b&releaseId=project-b-app-b-release-b'

// Minimal, shape-correct payloads for the endpoints the shell touches on mount /
// navigation. Anything else resolves to {} (callers all guard with `|| []` etc).
function payloadForUrl(url: string): unknown {
  if (scopeFixturesEnabled && url.includes('/domains')) {
    return { domains: scopeDomains, count: scopeDomains.length }
  }
  if (scopeFixturesEnabled && /\/applications\?project_id=/.test(url)) {
    const projectID = new URL(url, window.location.origin).searchParams.get('project_id') || 'project-a'
    return {
      applications: [
        { id: `${projectID}-app-a`, project_id: projectID, name: 'Application A', created_at: '', updated_at: '' },
        { id: `${projectID}-app-b`, project_id: projectID, name: 'Application B', created_at: '', updated_at: '' },
        ...(legacyFixturesEnabled ? [{ id: projectLegacyApplicationID, project_id: projectID, name: 'Legacy', created_at: '', updated_at: '' }] : []),
      ],
      count: legacyFixturesEnabled ? 3 : 2,
    }
  }
  if (scopeFixturesEnabled && /\/applications\/[^/]+\/releases/.test(url)) {
    const applicationID = url.match(/\/applications\/([^/]+)\/releases/)?.[1] || ''
    if (applicationID === projectLegacyApplicationID) {
      return { releases: [{ id: projectLegacyReleaseID, application_id: applicationID, name: 'Imported Legacy', created_at: '', updated_at: '' }], count: 1 }
    }
    return {
      releases: [
        { id: `${applicationID}-release-a`, application_id: applicationID, name: 'Release A', created_at: '', updated_at: '' },
        { id: `${applicationID}-release-b`, application_id: applicationID, name: 'Release B', created_at: '', updated_at: '' },
      ],
      count: 2,
    }
  }
  if (scopeFixturesEnabled && url.includes('/projects')) {
    return { projects: scopeProjects, count: scopeProjects.length }
  }
  if (scopeFixturesEnabled && url.includes('/scripts/script-b')) {
    return {
      id: 'script-b',
      name: 'Script B',
      protocol: 'http',
      version: '1',
      project_id: 'project-b',
      created_at: '',
      script: { name: 'Script B', protocol: 'http', actions: [] },
    }
  }
  if (scopeFixturesEnabled && scenarioAuthoringAccessEnabled && url.includes('/scripts')) {
    return {
      scripts: [{
        id: 'script-b',
        name: 'Script B',
        protocol: 'http',
        version: '1',
        project_id: 'project-b',
        created_at: '',
      }],
      count: 1,
    }
  }
  if (scopeFixturesEnabled && url.includes('/scenarios/scenario-b')) {
    return {
      id: 'scenario-b',
      name: 'Scenario B',
      project_id: 'project-b',
      duration: '1m',
      scripts: scenarioAuthoringAccessEnabled
        ? [{ name: 'group-1', script_id: 'script-b', weight: 100 }]
        : [],
      created_at: '',
      updated_at: '',
      script_count: scenarioAuthoringAccessEnabled ? 1 : 0,
    }
  }
  if (scopeFixturesEnabled && url.includes('/tests/run-legacy')) {
    // Filed under the bare legacy bucket, which exists only in the default project.
    return {
      id: 'run-legacy', name: 'Run without a release', project_id: 'project-b',
      application_id: 'legacy', release_id: 'legacy-imported',
      status: 'COMPLETED', groups: [], total_vusers: 0, duration: '1m', created_at: '',
    }
  }
  if (scopeFixturesEnabled && url.includes('/tests/run-live-samples')) {
    return {
      id: 'run-live-samples',
      name: 'Live Sample Run',
      project_id: 'project-b',
      application_id: 'project-b-app-b',
      release_id: 'project-b-app-b-release-b',
      status: 'RUNNING',
      groups: [{ name: 'Buyers', protocol: 'http', script_id: 's1', script_name: 'Buyers', vusers: 10 }],
      total_vusers: 10,
      duration: '5m',
      created_at: '',
      live_metrics: {
        timestamp: '2026-07-30T12:00:00Z',
        active_vusers: 10,
        tps: 5,
        avg_response_ms: 42,
        error_pct: 0,
        total_transactions: 25,
        total_errors: 0,
        p50_ms: 30,
        p90_ms: 60,
        p95_ms: 80,
        p99_ms: 110,
      },
    }
  }
  if (scopeFixturesEnabled && url.includes('/tests/run-live')) {
    return {
      id: 'run-live',
      name: 'Live Run',
      project_id: 'project-b',
      application_id: 'project-b-app-b',
      release_id: 'project-b-app-b-release-b',
      status: 'RUNNING',
      groups: [],
      total_vusers: 10,
      duration: '5m',
      created_at: '',
    }
  }
  // run-c is run-b with an archive: its report has results by group and by load stage.
  if (scopeFixturesEnabled && url.includes('/tests/run-c/archive/report')) {
    const stats = { transactions: 120, errors: 0, error_pct: 0, avg_response_ms: 210, p90_ms: 300, p95_ms: 340, p99_ms: 420, max_response_ms: 600, average_rate_per_second: 2 }
    return {
      manifest: { test_id: 'run-c' },
      overview: { ...stats, peak_tps: 4, peak_active_vusers: 2 },
      metric_populations: { transaction: { ...stats, peak_tps: 4 } },
      group_breakdown: { transaction: { Buyers: { totals: stats, items: { Checkout: stats } } } },
      load_level_summaries: [{ group: '__total__', name: 'Stage 1', stage_index: 0, target_vusers: 2, observed_duration_seconds: 60, requests: 120, errors: 0, error_rate_pct: 0, throughput: 2, p50_ms: 200, p90_ms: 300, p95_ms: 340, p99_ms: 420 }],
    }
  }
  if (scopeFixturesEnabled && /\/tests\/run-c(\?|$)/.test(url)) {
    return {
      id: 'run-c',
      name: 'Run C',
      project_id: 'project-b',
      application_id: 'project-b-app-b',
      release_id: 'project-b-app-b-release-b',
      status: 'COMPLETED',
      groups: [],
      total_vusers: 2,
      duration: '1m',
      created_at: '',
      archive: { test_id: 'run-c', schema_version: '1', archive_path: '/tmp/archive', manifest_path: '/tmp/archive/manifest.json', transaction_count: 120, resource_sample_count: 1, interval_summary_count: 1, created_at: '', completed_at: '' },
    }
  }
  if (scopeFixturesEnabled && url.includes('/tests/run-b')) {
    return {
      id: 'run-b',
      name: 'Run B',
      project_id: 'project-b',
      application_id: 'project-b-app-b',
      release_id: 'project-b-app-b-release-b',
      status: 'COMPLETED',
      groups: [],
      total_vusers: 0,
      duration: '1m',
      created_at: '',
    }
  }
  if (url.includes('/system/version')) {
    return {
      version: 'dev',
      display_version: 'dev',
      commit: 'abc1234',
      build_time: '2026-01-01T00:00:00Z',
      environment: 'local',
      go_version: 'go1.26',
    }
  }
  if (url.includes('/system/services')) return { services: [] }
  if (url.includes('/system/readiness')) return { status: 'ready', generated_at: '', checks: [] }
  if (url.includes('/system/inventory')) {
    return {
      execution_mode: 'local',
      controller: { id: 'ctrl', status: 'healthy', address: ':8080', version: '2.0.0', execution_mode: 'local' },
      data_platform: { metadata_store: 'sqlite', archive_backend: 'local', cache_backend: 'memory', metrics_retention: '30d' },
      generators: [],
    }
  }
  if (url.includes('/schedules/health')) return { total: 2, enabled: 1, due: 0, blocked: 0, failed: 0, pending_approval: 0, is_leader: true }
  if (url.includes('/integrations/apm/profiles')) {
    return {
      generated_at: '',
      configured_count: 0,
      generic_correlation: { status: 'ready', propagation: 'W3C', correlation_fields: [] },
      profiles: [],
    }
  }
  if (url.includes('/system/health')) return { status: 'ok', version: '2.0.0', ws_clients: 1, test_count: 0 }
  if (url.includes('/system/restarts/capabilities')) {
    return {
      enabled: false,
      execution_mode: 'local',
      supports: { controller_workload: false, generator_drain: false, managed_targets: false },
    }
  }
  if (url.includes('/monitoring/collectors')) return { collectors: [], count: 0 }
  if (url.includes('/auth/audit')) return { events: [] }
  if (url.includes('/monitoring/packs')) return { generated_at: '', packs: [] }
  if (url.includes('/monitoring/prometheus/graphs')) return { graphs: [], enabled: false, configured: false, generated_at: '' }
  if (url.includes('/monitoring/threshold-incidents')) {
    return {
      incidents: [],
      limit: 50,
      offset: 0,
      global_policy_count: 0,
      last_evaluated_at: null,
      generated_at: '',
      active_count: 0,
      unacknowledged_count: 0,
      danger_count: 0,
    }
  }
  if (url.includes('/run-calendar')) return { generated_at: '', range: { from: '', to: '' }, events: [], count: 0 }
  if (url.includes('/fleet/provisioner')) return null
  if (url.includes('/fleet/capacity')) return null
  if (url.includes('/capacity/timeslots')) return { timeslots: [], count: 0 }
  if (url.includes('/fleet/alerts')) return { alerts: [] }
  if (adminSettingsAccessEnabled && url.includes('/system/settings')) return DEFAULT_SETTINGS
  if (url.includes('/desktop/status')) return { desktop_mode: false }
  if (url.includes('/auth/effective-access')) {
    if (scenarioAuthoringAccessEnabled) {
      return {
        resources: [
          {
            resource: 'project',
            operations: [
              { id: 'manage_tests', allowed: true },
              { id: 'manage_scripts', allowed: true },
            ],
          },
        ],
      }
    }
    if (scriptAuthoringAccessEnabled) {
      return {
        resources: [
          {
            resource: 'project',
            operations: [{ id: 'manage_scripts', allowed: true }],
          },
        ],
      }
    }
    return adminSettingsAccessEnabled
      ? {
          resources: [
            {
              resource: 'system',
              operations: [
                { id: 'manage_system', allowed: true },
                { id: 'manage_domains', allowed: true },
                { id: 'manage_projects', allowed: true },
              ],
            },
          ],
        }
      : { resources: [] }
  }
  if (url.includes('/domains')) return { domains: [], count: 0 }
  if (url.includes('/projects') && url.includes('/releases')) return { releases: [], count: 0 }
  if (url.includes('/projects')) return { projects: [], count: 0 }
  if (url.includes('/applications')) return { applications: [], count: 0 }
  if (url.includes('/scenarios')) {
    if (scenarioAuthoringAccessEnabled && url.includes('project_id=project-b')) {
      return {
        scenarios: [{
          id: 'scenario-b',
          name: 'Scenario B',
          project_id: 'project-b',
          duration: '1m',
          scripts: [{ name: 'group-1', script_id: 'script-b', weight: 100 }],
          created_at: '',
          updated_at: '',
          script_count: 1,
        }],
        count: 1,
      }
    }
    return { scenarios: [], count: 0 }
  }
  if (url.includes('/tests')) return { tests: [], count: 0 }
  return {}
}

async function flush() {
  // Let provider effects (refreshProjects/refreshApplications/refreshDomains/…)
  // and the lazy page chunks (React.lazy dynamic imports) resolve and re-render.
  await act(async () => {
    for (let i = 0; i < 6; i += 1) {
      await new Promise((resolve) => setTimeout(resolve, 0))
      for (let j = 0; j < 4; j += 1) {
        await Promise.resolve()
      }
    }
  })
}

describe('AppShell hook-order stability across navigation', () => {
  let container: HTMLDivElement
  let root: Root
  let consoleErrorSpy: ReturnType<typeof vi.spyOn>
  const hookOrderErrors: string[] = []
  const animationGlobals = globalThis as typeof globalThis & {
    requestAnimationFrame?: (cb: FrameRequestCallback) => number
    cancelAnimationFrame?: (handle: number) => void
  }
  const originalWebSocket = globalThis.WebSocket
  const originalRaf = animationGlobals.requestAnimationFrame
  const originalCancelRaf = animationGlobals.cancelAnimationFrame

  function currentPage(): string {
    const cls = container.querySelector('.main-content')?.className || ''
    return cls.split(/\s+/).find((token) => token.startsWith('page-')) || ''
  }

  // The run report is a lazy page: wait for its chunk and its first fetches.
  async function runReportMounted() {
    for (let attempt = 0; attempt < 15 && !container.querySelector('.run-report-page h2'); attempt += 1) {
      await act(async () => {
        await vi.dynamicImportSettled()
        await new Promise((resolve) => setTimeout(resolve, 20))
      })
      await flush()
    }
    expect(container.querySelector('.run-report-page')).not.toBeNull()
  }

  async function clickNav(label: string) {
    // Match the accessible name: the collapsed rail shows icons only.
    const button = Array.from(container.querySelectorAll<HTMLButtonElement>('.sidebar-nav button')).find(
      (el) => el.getAttribute('aria-label') === label,
    )
    expect(button, `expected a sidebar nav button labelled "${label}"`).toBeTruthy()
    await act(async () => {
      button!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flush()
  }

  beforeEach(() => {
    StubWebSocket.instances = []
    hookOrderErrors.length = 0
    navigationGuardMock.state.dirty = false
    navigationGuardMock.state.pending = null
    scopeFixturesEnabled = false
    legacyFixturesEnabled = false
    domainCatalogFails = false
    adminSettingsAccessEnabled = false
    scriptAuthoringAccessEnabled = false
    scenarioAuthoringAccessEnabled = false
    window.localStorage.clear()
    delete (window as DesktopWindow).go
    window.history.replaceState(null, '', `${window.location.pathname}${window.location.search}`)
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)

    globalThis.WebSocket = StubWebSocket as unknown as typeof WebSocket

    // jsdom lacks requestAnimationFrame/cancelAnimationFrame, which several pages
    // use on mount/unmount; without them the navigation re-render throws and the
    // page never switches. Map them onto timers for the duration of the test.
    if (typeof animationGlobals.requestAnimationFrame !== 'function') {
      animationGlobals.requestAnimationFrame = (cb: FrameRequestCallback) =>
        setTimeout(() => cb(0), 0) as unknown as number
    }
    if (typeof animationGlobals.cancelAnimationFrame !== 'function') {
      animationGlobals.cancelAnimationFrame = (handle: number) =>
        clearTimeout(handle as unknown as ReturnType<typeof setTimeout>)
    }

    vi.stubGlobal('fetch', vi.fn(async (input: unknown, init?: { method?: string; body?: unknown }) => {
      const url = typeof input === 'string' ? input : String((input as { url?: string })?.url ?? input)
      if (init?.method === 'POST' && url.includes('/scenario-drafts')) {
        const body = typeof init.body === 'string' ? JSON.parse(init.body) as { name?: string; document?: unknown } : {}
        return jsonResponse({
          id: 'draft-a',
          project_id: 'project-a',
          name: body.name || 'Unscoped Builder Draft',
          revision: 1,
          created_at: '',
          updated_at: '',
          document: body.document,
        })
      }
      if (domainCatalogFails && url.includes('/domains')) {
        return {
          ...jsonResponse({ error: 'domain catalog unavailable' }),
          ok: false,
          status: 503,
          statusText: 'Service Unavailable',
        } as Response
      }
      return jsonResponse(payloadForUrl(url))
    }))

    // Capture (without suppressing real signal) React's dev-mode hook-order
    // warning, which is emitted via console.error before the invariant throws.
    consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation((...args: unknown[]) => {
      const message = args.map(String).join(' ')
      if (/order of Hooks|Rendered more hooks|Rendered fewer hooks/i.test(message)) {
        hookOrderErrors.push(message)
      }
    })
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    consoleErrorSpy.mockRestore()
    vi.unstubAllGlobals()
    globalThis.WebSocket = originalWebSocket
    animationGlobals.requestAnimationFrame = originalRaf
    animationGlobals.cancelAnimationFrame = originalCancelRaf
    window.localStorage.clear()
    delete (window as DesktopWindow).go
    window.history.replaceState(null, '', `${window.location.pathname}${window.location.search}`)
    vi.clearAllMocks()
    navigationGuardMock.state.dirty = false
    navigationGuardMock.state.pending = null
    scopeFixturesEnabled = false
    legacyFixturesEnabled = false
    domainCatalogFails = false
    adminSettingsAccessEnabled = false
    scriptAuthoringAccessEnabled = false
    scenarioAuthoringAccessEnabled = false
  })

  it('does not change hook order navigating between top-level pages via the left nav', async () => {
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    expect(currentPage()).toBe('page-dashboard')

    // Reproduce the reported transition (Dashboard <-> Scenarios, the page that
    // hosts the execution plans view) and loop it several times in both
    // directions. AppShell contributes an identical hook run for every page, so a
    // real divergence at hook #64 fires on any of these re-renders; the route is
    // kept to pages that render with empty backend data so the assertion targets
    // hook order, not page-specific data wiring.
    const route: Array<[string, string]> = [
      ['Scenarios', 'page-tests'],
      ['Dashboard', 'page-dashboard'],
      ['Scenarios', 'page-tests'],
      ['New run', 'page-new-test'],
      ['Dashboard', 'page-dashboard'],
    ]

    for (let lap = 0; lap < 3; lap += 1) {
      for (const [label, expectedPage] of route) {
        await clickNav(label)
        expect(currentPage(), `after clicking "${label}"`).toBe(expectedPage)
        // Fail fast at the exact transition that diverged, not just at the end.
        expect(hookOrderErrors, `hook-order warning after navigating to ${label}`).toEqual([])
      }
    }

    expect(hookOrderErrors).toEqual([])
  })

  it('passes the companion route destination folder into the standalone recorder panel', async () => {
    window.history.replaceState(null, '', '#/recorder-panel?session=brec-1&folderId=folder-9')
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    expect(browserRecorderPanelPropsMock).toHaveBeenCalledWith(expect.objectContaining({
      sessionId: 'brec-1',
      folderId: 'folder-9',
      standalone: true,
    }))
    expect(container.querySelector('[data-testid="mock-browser-recorder-panel"]')).not.toBeNull()
  })

  it('guards every sidebar workspace scope change before applying it', async () => {
    scopeFixturesEnabled = true
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const selector = (prefix: string) => container.querySelector<HTMLButtonElement>(`button[aria-label^="${prefix}"]`)
    const choose = async (selectorPrefix: string, option: string) => {
      const trigger = selector(selectorPrefix)
      expect(trigger).toBeTruthy()
      await act(async () => trigger?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
      const choices = Array.from(container.querySelectorAll<HTMLButtonElement>('.project-menu-item'))
      const choice = choices.find(button => button.textContent?.trim().endsWith(option))
      expect(choice, `expected ${option}; available options: ${choices.map(button => button.textContent?.trim()).join(', ')}`).toBeTruthy()
      navigationGuardMock.state.dirty = true
      await act(async () => choice?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
      expect(navigationGuardMock.state.pending).not.toBeNull()
    }
    const discard = async () => {
      const pending = navigationGuardMock.state.pending
      navigationGuardMock.state.pending = null
      navigationGuardMock.state.dirty = false
      await act(async () => pending?.())
      await flush()
    }

    expect(selector('Select project')?.getAttribute('aria-label')).toContain('Project A')
    await choose('Select project', 'Project B')
    expect(selector('Select project')?.getAttribute('aria-label')).toContain('Project A')
    await discard()
    expect(selector('Select project')?.getAttribute('aria-label')).toContain('Project B')

    await choose('Select release', 'Release B')
    expect(selector('Select release')?.getAttribute('aria-label')).toContain('Release A')
    await discard()
    expect(selector('Select release')?.getAttribute('aria-label')).toContain('Release B')

    await choose('Select application', 'Application B')
    expect(selector('Select application')?.getAttribute('aria-label')).toContain('Application A')
    await discard()
    expect(selector('Select application')?.getAttribute('aria-label')).toContain('Application B')

    await choose('Select domain', 'Domain B')
    expect(selector('Select domain')?.getAttribute('aria-label')).toContain('Domain A')
    await discard()
    expect(selector('Select domain')?.getAttribute('aria-label')).toContain('Domain B')
  })

  it('corrects a stale project-scoped scenario link before mounting its asset page', async () => {
    scopeFixturesEnabled = true
    window.history.replaceState({}, '', '#/new-test?scenarioId=scenario-b&projectId=project-a')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const projectSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select project"]')
    expect(projectSelector?.getAttribute('aria-label')).toContain('Project B')
    expect(window.location.hash).toContain('projectId=project-b')
    expect(window.location.hash).not.toContain('projectId=project-a')
    expect(container.textContent).not.toContain('Project project-b is unavailable')

    const scenarioRequests = vi.mocked(fetch).mock.calls
      .map(([input]) => typeof input === 'string' ? input : String((input as { url?: string })?.url ?? input))
      .filter(url => url.includes('/scenarios'))
    // The selected scenario is loaded by ID; the builder need not fetch a project-wide list.
    expect(scenarioRequests.some(url => url.includes('/scenarios/scenario-b'))).toBe(true)
    expect(scenarioRequests.some(url => url.includes('project_id=project-a'))).toBe(false)
  })

  it('corrects a stale project-scoped script link before mounting the editor', async () => {
    scopeFixturesEnabled = true
    window.history.replaceState({}, '', '#/scripts?mode=edit&scriptId=script-b&projectId=project-a')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const projectSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select project"]')
    expect(projectSelector?.getAttribute('aria-label')).toContain('Project B')
    expect(window.location.hash).toContain('projectId=project-b')
    expect(window.location.hash).not.toContain('projectId=project-a')
    const scriptRequests = vi.mocked(fetch).mock.calls
      .map(([input]) => typeof input === 'string' ? input : String((input as { url?: string })?.url ?? input))
      .filter(url => url.includes('/scripts'))
    expect(scriptRequests.some(url => url.includes('/scripts/script-b'))).toBe(true)
    expect(scriptRequests.some(url => url.includes('project_id=project-a'))).toBe(false)
  })

  it('reports an unavailable owning domain instead of leaving a scoped route pending forever', async () => {
    scopeFixturesEnabled = true
    window.history.replaceState({}, '', '#/new-test?projectId=project-orphan')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const alert = container.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain('domain ID domain-missing')
    // The block offers a way out instead of a dead end.
    expect(container.querySelector('.route-scope-recovery')?.textContent).toContain('Expand the sidebar and choose a project under Workspace.')
    expect(alert?.textContent).toContain('project ID project-orphan')
    expect(container.querySelector('[role="status"]')?.textContent).not.toContain('Loading project workspace')
  })

  it('reconciles a run deep link to its owning application and release before navigating to Results', async () => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.activeApplicationId', 'project-b-app-a')
    window.localStorage.setItem('apexload.activeReleaseId', 'project-b-app-a-release-a')
    window.history.replaceState({}, '', '#/test/run-b?projectId=project-b')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const projectSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select project"]')
    const applicationSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select application"]')
    const releaseSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select release"]')
    expect(projectSelector?.getAttribute('aria-label')).toContain('Project B')
    expect(applicationSelector?.getAttribute('aria-label')).toContain('Application B')
    expect(releaseSelector?.getAttribute('aria-label')).toContain('Release B')
    await clickNav('Results')

    expect(currentPage()).toBe('page-results')
    expect(applicationSelector?.getAttribute('aria-label')).toContain('Application B')
    expect(releaseSelector?.getAttribute('aria-label')).toContain('Release B')
  })

  it('opens a run filed under the bare legacy bucket in its project\'s own legacy application', async () => {
    scopeFixturesEnabled = true
    legacyFixturesEnabled = true
    window.history.replaceState({}, '', '#/test/run-legacy?projectId=project-b')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    expect(container.textContent).not.toContain('for this run is unavailable')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label^="Select application"]')?.getAttribute('aria-label')).toContain('Legacy')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label^="Select release"]')?.getAttribute('aria-label')).toContain('Imported Legacy')
  })

  it('restores every workspace level from a fully scoped generic deep link before mounting the page', async () => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.activeProjectId', 'project-a')
    window.localStorage.setItem('apexload.activeApplicationId', 'project-a-app-a')
    window.localStorage.setItem('apexload.activeReleaseId', 'project-a-app-a-release-a')
    window.history.replaceState({}, '', `#/results?${projectBWorkspaceQuery}`)

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const projectSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select project"]')
    const applicationSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select application"]')
    const releaseSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select release"]')
    expect(projectSelector?.getAttribute('aria-label')).toContain('Project B')
    expect(applicationSelector?.getAttribute('aria-label')).toContain('Application B')
    expect(releaseSelector?.getAttribute('aria-label')).toContain('Release B')
    expect(window.location.hash).toBe(`#/results?${projectBWorkspaceQuery}`)
  })

  it('restores the complete generic workspace when browser Back changes only route scope', async () => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.activeProjectId', 'project-a')
    window.localStorage.setItem('apexload.activeApplicationId', 'project-a-app-a')
    window.localStorage.setItem('apexload.activeReleaseId', 'project-a-app-a-release-a')
    window.history.replaceState(
      withAppHistoryIndex({}, 0),
      '',
      `#/results?${projectAWorkspaceQuery}`,
    )
    window.history.pushState(
      withAppHistoryIndex({}, 1),
      '',
      `#/results?${projectBWorkspaceQuery}`,
    )

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const projectSelector = () => container.querySelector<HTMLButtonElement>('button[aria-label^="Select project"]')
    const applicationSelector = () => container.querySelector<HTMLButtonElement>('button[aria-label^="Select application"]')
    const releaseSelector = () => container.querySelector<HTMLButtonElement>('button[aria-label^="Select release"]')
    expect(projectSelector()?.getAttribute('aria-label')).toContain('Project B')
    expect(applicationSelector()?.getAttribute('aria-label')).toContain('Application B')
    expect(releaseSelector()?.getAttribute('aria-label')).toContain('Release B')

    await act(async () => {
      window.history.back()
      await new Promise(resolve => setTimeout(resolve, 20))
    })
    await flush()

    expect(window.location.hash).toBe(`#/results?${projectAWorkspaceQuery}`)
    expect(readAppHistoryIndex(window.history.state)).toBe(0)
    expect(projectSelector()?.getAttribute('aria-label')).toContain('Project A')
    expect(applicationSelector()?.getAttribute('aria-label')).toContain('Application A')
    expect(releaseSelector()?.getAttribute('aria-label')).toContain('Release A')
  })

  it('preserves a legacy unscoped generic link while using the stored workspace', async () => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.activeProjectId', 'project-b')
    window.localStorage.setItem('apexload.activeApplicationId', 'project-b-app-b')
    window.localStorage.setItem('apexload.activeReleaseId', 'project-b-app-b-release-b')
    window.history.replaceState({}, '', '#/results')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const projectSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select project"]')
    const applicationSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select application"]')
    const releaseSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select release"]')
    expect(projectSelector?.getAttribute('aria-label')).toContain('Project B')
    expect(applicationSelector?.getAttribute('aria-label')).toContain('Application B')
    expect(releaseSelector?.getAttribute('aria-label')).toContain('Release B')
    expect(window.location.hash).toBe('#/results')
  })

  it('blocks a generic page whose child scope does not belong to its requested project', async () => {
    scopeFixturesEnabled = true
    const staleScope = 'projectId=project-b&applicationId=project-a-app-b&releaseId=project-a-app-b-release-b'
    window.history.replaceState({}, '', `#/results?${staleScope}`)

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const projectSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select project"]')
    const alerts = Array.from(container.querySelectorAll('[role="alert"]'))
    expect(projectSelector?.getAttribute('aria-label')).toContain('Project B')
    expect(alerts.some(alert => alert.textContent?.includes(
      'Application project-a-app-b is unavailable in project project-b.',
    ))).toBe(true)
    expect(container.querySelector('main h2')?.textContent || '').not.toContain('Results Library')
    expect(window.location.hash).toBe(`#/results?${staleScope}`)
  })

  it('surfaces a domain catalog failure without inventing a client-only default domain', async () => {
    scopeFixturesEnabled = true
    domainCatalogFails = true

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const alerts = Array.from(container.querySelectorAll('[role="alert"]'))
    expect(alerts.some(alert => alert.textContent?.includes('Unable to load domains'))).toBe(true)
    const domainSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select domain"]')
    expect(domainSelector?.getAttribute('aria-label') || '').not.toContain('Default Domain')
    expect(window.localStorage.getItem('apexload.activeDomainId')).not.toBe('default')
  })

  it.each([
    ['script editor', '#/scripts?mode=edit&scriptId=script-b', false],
    ['scenario launch', '#/new-test?scenarioId=scenario-b', false],
    ['test workspace', '#/test/run-b', false],
    ['command center', '#/command-center/run-b', false],
    ['run report', '#/report/run-b', true],
  ])('resolves the owning project before mounting a legacy unscoped %s bookmark', async (_label, hash, enableReport) => {
    scopeFixturesEnabled = true
    if (enableReport) window.localStorage.setItem('apexload.featureFlags.runReport', 'true')
    window.history.replaceState({}, '', hash)

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const projectSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select project"]')
    expect(projectSelector?.getAttribute('aria-label')).toContain('Project B')
    expect(window.location.hash).toContain('projectId=project-b')
    expect(container.textContent).not.toContain('does not include project scope')
    if (enableReport) {
      // The report page itself mounts once its owning project is resolved.
      await runReportMounted()
      expect(container.querySelector('.run-report-page')?.textContent).toContain('Run B')
    }
    if (hash.includes('run-b')) {
      const applicationSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select application"]')
      const releaseSelector = container.querySelector<HTMLButtonElement>('button[aria-label^="Select release"]')
      expect(applicationSelector?.getAttribute('aria-label')).toContain('Application B')
      expect(releaseSelector?.getAttribute('aria-label')).toContain('Release B')
    }
  }, 20000)

  it('shows a recovery action when a legacy bookmark owner cannot be determined', async () => {
    scopeFixturesEnabled = true
    window.history.replaceState({}, '', '#/scripts?mode=edit&scriptId=missing-script')

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const alert = container.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain('does not include project scope')
    const recovery = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Open script library')
    expect(recovery).toBeTruthy()

    await act(async () => recovery?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flush()
    expect(window.location.hash).toBe(`#/scripts?${projectAWorkspaceQuery}`)
  })

  it('refreshes app-wide effective access when the server reports an access review change', async () => {
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const accessRequestCount = () => vi.mocked(fetch).mock.calls.filter(([input]) => {
      const url = typeof input === 'string' ? input : String((input as { url?: string })?.url ?? input)
      return url.includes('/auth/effective-access')
    }).length
    const beforeEvent = accessRequestCount()
    expect(beforeEvent).toBeGreaterThan(0)

    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    const socket = StubWebSocket.instances[StubWebSocket.instances.length - 1]
    expect(socket).toBeDefined()
    await act(async () => {
      socket?.emit({ type: 'access_review_changed' })
    })
    await flush()

    expect(accessRequestCount()).toBeGreaterThan(beforeEvent)
  })

  it('replays an early Help browser action and surfaces a native launch failure', async () => {
    const openInBrowser = vi.fn().mockRejectedValue(new Error('System browser launch was blocked'))
    const rendererReady = vi.fn<(session: string) => Promise<string>>().mockResolvedValue(JSON.stringify({
      delivery_id: '1',
      events: [{ name: 'menu:open-browser' }],
    }))
    const rendererReadyAck = vi.fn<(session: string, deliveryId: string) => Promise<string>>().mockResolvedValue(JSON.stringify({
      events: [],
    }))
    ;(window as DesktopWindow).go = {
      main: {
        App: { OpenInBrowser: openInBrowser, RendererReady: rendererReady, RendererReadyAck: rendererReadyAck },
      },
    }

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    expect(rendererReady).toHaveBeenCalledTimes(1)
    expect(rendererReadyAck).toHaveBeenCalledWith(rendererReady.mock.calls[0]?.[0], '1')
    expect(openInBrowser).toHaveBeenCalledWith('admin', '')
    const alerts = Array.from(container.querySelectorAll('[role="alert"]'))
    expect(alerts.some(alert => alert.textContent?.includes('System browser launch was blocked'))).toBe(true)
  })

  it('keeps execution tab routes, sidebar ownership, and browser history in sync', async () => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.featureFlags.runReport', 'false')
    window.localStorage.setItem('apexload.activeApplicationId', 'project-b-app-b')
    window.localStorage.setItem('apexload.activeReleaseId', 'project-b-app-b-release-b')
    window.history.replaceState(
      withAppHistoryIndex({}, 0),
      '',
      '#/test/run-b?tab=archive&projectId=project-b',
    )

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const activeNavLabel = () => container.querySelector('.sidebar-nav [aria-current="page"]')?.getAttribute('aria-label')
    const workspaceTab = (label: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(button => button.textContent?.includes(label))

    expect(workspaceTab('Archive')?.getAttribute('aria-selected')).toBe('true')
    expect(activeNavLabel()).toContain('Results')
    expect(readAppHistoryIndex(window.history.state)).toBe(0)

    await act(async () => {
      workspaceTab('Overview')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flush()

    expect(window.location.hash).toBe(`#/test/run-b?tab=overview&${projectBWorkspaceQuery}`)
    expect(activeNavLabel()).toContain('Command Center')
    expect(readAppHistoryIndex(window.history.state)).toBe(1)

    await act(async () => {
      window.history.back()
      await new Promise(resolve => setTimeout(resolve, 20))
    })
    await flush()

    expect(window.location.hash).toBe(`#/test/run-b?tab=archive&${projectBWorkspaceQuery}`)
    expect(workspaceTab('Archive')?.getAttribute('aria-selected')).toBe('true')
    expect(activeNavLabel()).toContain('Results')
    expect(readAppHistoryIndex(window.history.state)).toBe(0)
  })

  it('replaces the current route when a persisted execution tab supplies the initial destination', async () => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.featureFlags.runReport', 'false')
    window.localStorage.setItem('apexload.execution.workspaceProfiles.v1', JSON.stringify([{
      id: 'default',
      name: 'Default Execution Layout',
      activeTabId: 'load-impact',
      tabs: [{ id: 'load-impact', label: 'Load Impact', cardIds: ['load-impact'] }],
      unassignedCardIds: [],
    }]))
    window.history.replaceState(
      withAppHistoryIndex({}, 0),
      '',
      '#/test/run-b?projectId=project-b',
    )

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const selectedTab = container.querySelector<HTMLButtonElement>('[role="tab"][aria-selected="true"]')
    const activeNav = container.querySelector('.sidebar-nav [aria-current="page"]')
    expect(selectedTab?.textContent).toContain('Load Impact')
    expect(window.location.hash).toBe(`#/test/run-b?tab=load-impact&${projectBWorkspaceQuery}`)
    expect(activeNav?.getAttribute('aria-label')).toContain('Results')
    expect(readAppHistoryIndex(window.history.state)).toBe(0)
  })

  it.each([
    ['archive-owned', 'action-summary', `#/results?${projectBWorkspaceQuery}`],
    ['live-owned', 'diagnostics', `#/command-center?${projectBWorkspaceQuery}`],
  ])('uses the owning top-level destination for first-entry Back from an %s test view', async (_label, tab, expectedHash) => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.featureFlags.runReport', 'false')
    window.history.replaceState(
      withAppHistoryIndex({}, 0),
      '',
      `#/test/run-b?tab=${tab}&projectId=project-b`,
    )

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const backButton = container.querySelector<HTMLButtonElement>('[data-testid="mock-execution-back"]')
    expect(backButton).toBeTruthy()

    await act(async () => {
      backButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flush()

    expect(window.location.hash).toBe(expectedHash)
  })

  it('applies one history-index transition when browsers emit popstate followed by hashchange', async () => {
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    expect(readAppHistoryIndex(window.history.state)).toBe(0)
    await clickNav('Scenarios')
    expect(currentPage()).toBe('page-tests')
    expect(readAppHistoryIndex(window.history.state)).toBe(1)
    expect(container.querySelector('main h1')?.textContent).toContain('Scenarios')
    expect(document.title).toBe('Scenarios | APEX Load')
    expect(document.activeElement).toBe(container.querySelector('main'))

    const oldURL = window.location.href
    const dashboardState = withAppHistoryIndex(window.history.state, 0)
    window.history.replaceState(dashboardState, '', '#/dashboard')
    const newURL = window.location.href
    await act(async () => {
      window.dispatchEvent(new PopStateEvent('popstate', { state: dashboardState }))
      window.dispatchEvent(new HashChangeEvent('hashchange', { oldURL, newURL }))
    })
    await flush()

    expect(currentPage()).toBe('page-dashboard')
    expect(window.location.hash).toBe('#/dashboard')
    expect(readAppHistoryIndex(window.history.state)).toBe(0)
  })

  it('restores an indexed browser Back before confirmation without creating duplicate entries', async () => {
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    await clickNav('Scenarios')
    expect(readAppHistoryIndex(window.history.state)).toBe(1)
    const historyLength = window.history.length

    navigationGuardMock.state.dirty = true
    await act(async () => {
      window.history.back()
      await new Promise(resolve => setTimeout(resolve, 20))
    })
    await flush()

    expect(currentPage()).toBe('page-tests')
    expect(window.location.hash).toBe('#/tests')
    expect(readAppHistoryIndex(window.history.state)).toBe(1)
    expect(window.history.length).toBe(historyLength)
    expect(navigationGuardMock.state.pending).not.toBeNull()

    // Cancel leaves the restored origin as the current entry.
    navigationGuardMock.state.pending = null
    expect(window.history.length).toBe(historyLength)

    // A second Back followed by discard/confirmation traverses to the existing
    // target entry; it does not replace or push a duplicate target.
    await act(async () => {
      window.history.back()
      await new Promise(resolve => setTimeout(resolve, 20))
    })
    await flush()
    expect(navigationGuardMock.state.pending).not.toBeNull()

    navigationGuardMock.state.dirty = false
    const proceed = navigationGuardMock.state.pending as (() => void) | null
    navigationGuardMock.state.pending = null
    await act(async () => {
      proceed?.()
      await new Promise(resolve => setTimeout(resolve, 20))
    })
    await flush()

    expect(currentPage()).toBe('page-dashboard')
    expect(window.location.hash).toBe('#/dashboard')
    expect(readAppHistoryIndex(window.history.state)).toBe(0)
    expect(window.history.length).toBe(historyLength)
  })

  it('replaces Settings bare-route canonicalization on top of the new entry after mount without overwriting the prior page', async () => {
    adminSettingsAccessEnabled = true
    const waitForCondition = async (predicate: () => boolean) => {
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

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    expect(readAppHistoryIndex(window.history.state)).toBe(0)

    // Preload the lazy SettingsPage chunk so the second navigation mounts synchronously.
    await clickNav('Settings')
    await waitForCondition(() => Boolean(container.querySelector('#settings-task-navigation')) && window.location.hash === '#/settings?setting=platform')
    expect(currentPage()).toBe('page-settings')
    expect(window.location.hash).toBe('#/settings?setting=platform')
    expect(readAppHistoryIndex(window.history.state)).toBe(1)

    await clickNav('Dashboard')
    expect(currentPage()).toBe('page-dashboard')
    expect(window.location.hash).toBe('#/dashboard')
    expect(readAppHistoryIndex(window.history.state)).toBe(2)

    window.localStorage.setItem('apexload.settings.focusSection', 'capacity')
    await clickNav('Settings')
    await waitForCondition(() => window.location.hash === '#/settings?setting=capacity')

    expect(currentPage()).toBe('page-settings')
    expect(window.location.hash).toBe('#/settings?setting=capacity')
    expect(readAppHistoryIndex(window.history.state)).toBe(3)

    await act(async () => {
      window.history.back()
      await new Promise(resolve => setTimeout(resolve, 20))
    })
    await flush()

    expect(currentPage()).toBe('page-dashboard')
    expect(window.location.hash).toBe('#/dashboard')
    expect(readAppHistoryIndex(window.history.state)).toBe(2)
  }, 15_000)

  it('keeps MonitoringPage mounted across monitoring, fleet, and schedules routes without stealing focus on Configured jumps', async () => {
    adminSettingsAccessEnabled = true
    await import('./components/MonitoringPage')
    const waitForCondition = async (predicate: () => boolean, description = 'condition') => {
      await act(async () => {
        for (let attempt = 0; attempt < 200; attempt += 1) {
          if (predicate()) return
          await new Promise(resolve => setTimeout(resolve, 20))
          for (let j = 0; j < 4; j += 1) {
            await Promise.resolve()
          }
        }
        throw new Error(`Timed out waiting for: ${description}`)
      })
    }

    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    await clickNav('Monitoring')
    await waitForCondition(
      () => Boolean(container.querySelector('[data-testid="monitoring-right-rail"]')) && Boolean(container.querySelector('.monitor-tab-row')),
      'MonitoringPage rail & tabs mount',
    )
    expect(currentPage()).toBe('page-monitoring')

    const configuredTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="monitoring-right-rail"] [role="tab"]'))
      .find(tab => tab.textContent?.startsWith('Configured'))
    expect(configuredTab).toBeTruthy()
    await act(async () => {
      configuredTab?.click()
    })
    await waitForCondition(() => Boolean(container.querySelector('[data-testid="monitoring-configured-panel"]')))

    const clickJump = async (label: string) => {
      const btn = Array.from(container.querySelectorAll<HTMLButtonElement>('.settings-configured-jump'))
        .find(el => el.textContent === label)
      expect(btn, `expected jump button "${label}"`).toBeTruthy()
      btn!.focus()
      await act(async () => {
        btn!.click()
      })
      await flush()
    }

    // Overview -> Telemetry (#/monitoring?category=telemetry)
    await clickJump('Platform metrics feed')
    await waitForCondition(() => window.location.hash === '#/monitoring?category=telemetry' && Boolean(container.querySelector('[data-card-id="target-evidence"].monitor-card-highlighted')))
    expect(container.querySelector('[data-card-id="target-evidence"]')?.classList.contains('monitor-card-highlighted')).toBe(true)
    expect(document.activeElement).not.toBe(container.querySelector('.main-content'))
    await waitForCondition(() => {
      const text = container.querySelector('[data-monitoring-entry="tel-evidence"]')?.textContent ?? ''
      return text.includes('0 series')
    })

    // Telemetry -> Schedules (#/schedules): crosses view.page boundary without remounting or pulling focus to .main-content
    await clickJump('Schedules enabled')
    await waitForCondition(() => window.location.hash === '#/schedules' && Boolean(container.querySelector('[data-card-id="run-calendar"].monitor-card-highlighted')))
    expect(container.querySelector('[data-card-id="run-calendar"]')?.classList.contains('monitor-card-highlighted')).toBe(true)
    expect(document.activeElement).not.toBe(container.querySelector('.main-content'))
    expect(container.querySelector('[data-monitoring-entry="tel-evidence"]')?.textContent).toContain('0 series')

    // Schedules -> Fleet (#/fleet): crosses view.page boundary without losing settled Telemetry summary
    await clickJump('Generator pods')
    await waitForCondition(() => window.location.hash === '#/fleet' && Boolean(container.querySelector('[data-card-id="generators"].monitor-card-highlighted')))
    expect(container.querySelector('[data-card-id="generators"]')?.classList.contains('monitor-card-highlighted')).toBe(true)
    expect(document.activeElement).not.toBe(container.querySelector('.main-content'))
    expect(container.querySelector('[data-monitoring-entry="tel-evidence"]')?.textContent).toContain('0 series')

    // Navigating via Sidebar Monitoring from #/fleet focuses .main-content cleanly
    await clickNav('Monitoring')
    await waitForCondition(() => window.location.hash === '#/monitoring')
    expect(document.activeElement).toBe(container.querySelector('.main-content'))

    // Navigating via popstate across shared monitoring routes also restores focus to .main-content
    const oldUrl = window.location.href
    const fleetState = withAppHistoryIndex(window.history.state, (readAppHistoryIndex(window.history.state) ?? 0) + 1)
    window.history.replaceState(fleetState, '', '#/fleet')
    await act(async () => {
      window.dispatchEvent(new PopStateEvent('popstate', { state: fleetState }))
      window.dispatchEvent(new HashChangeEvent('hashchange', { oldURL: oldUrl, newURL: window.location.href }))
    })
    await flush()
    expect(window.location.hash).toBe('#/fleet')
    expect(document.activeElement).toBe(container.querySelector('.main-content'))
    expect(hookOrderErrors).toEqual([])
  }, 15_000)

  it('restores main-content focus on CommandCenterPrototype to TestExecution transition and back', async () => {
    scopeFixturesEnabled = true
    await import('./components/CommandCenterPrototype')
    window.history.replaceState({}, '', `#/command-center/run-live?${projectBWorkspaceQuery}`)
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    const detailsBtn = await (async () => {
      for (let i = 0; i < 60; i += 1) {
        const el = container.querySelector<HTMLButtonElement>('[data-command-details]')
        if (el) return el
        await act(async () => { await new Promise(r => setTimeout(r, 20)) })
      }
      return null
    })()
    expect(detailsBtn).not.toBeNull()
    detailsBtn!.focus()
    await act(async () => { detailsBtn!.click() })
    await flush()

    expect(currentPage()).toBe('page-test')
    expect(document.activeElement).toBe(container.querySelector('.main-content'))

    const backBtn = container.querySelector<HTMLButtonElement>('[data-testid="mock-execution-back"]')
    expect(backBtn).not.toBeNull()
    await act(async () => { backBtn!.click() })
    await flush()

    expect(currentPage()).toBe('page-command-center')
    expect(document.activeElement).toBe(container.querySelector('[data-command-details]'))
    expect(hookOrderErrors).toEqual([])
  })

  it('keeps CommandCenterPrototype mounted across command center workspace tab switches without detailsOrigin', async () => {
    scopeFixturesEnabled = true
    await import('./components/CommandCenterPrototype')
    window.history.replaceState({}, '', `#/command-center/run-live-samples?${projectBWorkspaceQuery}`)
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()

    for (let i = 0; i < 60 && !container.querySelector('.command-center-page [aria-label="OPS data tables"] [role="tab"]'); i += 1) {
      await act(async () => { await new Promise(r => setTimeout(r, 20)) })
    }
    const initialRoot = container.querySelector('.command-center-page')
    expect(initialRoot).not.toBeNull()

    const diagnosticsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="OPS data tables"] [role="tab"]'))
      .find(tab => tab.textContent?.includes('Diagnostics'))
    expect(diagnosticsTab).not.toBeUndefined()
    await act(async () => { diagnosticsTab!.click() })
    await flush()
    expect(window.location.hash).toContain('tab=diagnostics')
    expect(container.querySelector('.command-center-page')).toBe(initialRoot)

    const infraTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="OPS data tables"] [role="tab"]'))
      .find(tab => tab.textContent?.includes('Infrastructure'))
    expect(infraTab).not.toBeUndefined()
    await act(async () => { infraTab!.click() })
    await flush()
    expect(window.location.hash).toContain('tab=infrastructure')
    expect(container.querySelector('.command-center-page')).toBe(initialRoot)
    expect(hookOrderErrors).toEqual([])
  })

  it('hands a run to its report when the fetched status is terminal though a stale live status says RUNNING', async () => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.featureFlags.runReport', 'true')
    await import('./components/CommandCenterPrototype')
    window.history.replaceState({}, '', `#/command-center/run-live?${projectBWorkspaceQuery}`)
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    // The live socket last said run-b is RUNNING; its terminal event was lost
    // (e.g. in a scale-out fan-out gap). The server now reports it COMPLETED.
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(StubWebSocket.instances.length).toBeGreaterThan(0)
    await act(async () => {
      StubWebSocket.instances.forEach(socket => socket.emit({ type: 'test_status', test_id: 'run-b', status: 'RUNNING', project_id: 'project-b' }))
    })
    await flush()
    await act(async () => {
      window.location.hash = `#/command-center/run-b?${projectBWorkspaceQuery}`
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    })
    for (let attempt = 0; attempt < 50 && !window.location.hash.startsWith('#/report/run-b'); attempt += 1) {
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)) })
      await flush()
    }
    expect(window.location.hash).toMatch(/^#\/report\/run-b/)
    expect(hookOrderErrors).toEqual([])
  }, 20000)

  it('changes no run status and raises no notification for a provisional reading', async () => {
    scopeFixturesEnabled = true
    const notifications: string[] = []
    class StubNotification {
      static permission = 'granted'
      constructor(title: string) { notifications.push(title) }
    }
    vi.stubGlobal('Notification', StubNotification)
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(false)
    window.history.replaceState({}, '', `#/dashboard?${projectBWorkspaceQuery}`)
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    const emit = async (message: Record<string, unknown>) => {
      await act(async () => {
        StubWebSocket.instances.forEach(socket => socket.emit({ test_id: 'run-b', test_name: 'Run B', project_id: 'project-b', ...message }))
      })
      await flush()
    }
    const activeRuns = () => Array.from(container.querySelectorAll('.topbar-run-name'), run => run.textContent)
    // The shell takes messages once its project scope has loaded.
    for (let attempt = 0; attempt < 50 && activeRuns().length === 0; attempt += 1) {
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)) })
      await emit({ type: 'test_started', status: 'RUNNING' })
    }
    expect(activeRuns()).toEqual(['Run B'])
    const status = () => container.querySelector('.topbar-run-dot')?.parentElement?.outerHTML
    const before = status()
    await emit({ type: 'rca_provisional', timestamp: '2026-12-20T10:04:02Z', data: provisionalReadingFixture({ test_id: 'run-b', project_id: 'project-b' }) })
    expect(status()).toBe(before)
    expect(notifications).toEqual([])
    // The same socket does notify of a run's own outcome.
    await emit({ type: 'test_complete', status: 'COMPLETE' })
    expect(activeRuns()).toEqual([])
    expect(notifications).toEqual(['Test complete'])
    hasFocus.mockRestore()
  }, 20000)

  it('opens a run whose fetched status is terminal as completed though a stale live status says RUNNING', async () => {
    scopeFixturesEnabled = true
    dashboardPageProps.current = undefined
    // Read through a function: TypeScript keeps the assignment above narrowed.
    const dashboardProps = () => dashboardPageProps.current
    // With the report off nothing else redirects: a stale RUNNING would open
    // Command Center and stay there.
    window.localStorage.setItem('apexload.featureFlags.runReport', 'false')
    window.history.replaceState({}, '', `#/dashboard?${projectBWorkspaceQuery}`)
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await flush()
    for (let attempt = 0; attempt < 50 && !dashboardProps(); attempt += 1) {
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)) })
      await flush()
    }
    expect(dashboardProps()?.onSelectTest).toBeTypeOf('function')
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(StubWebSocket.instances.length).toBeGreaterThan(0)
    await act(async () => {
      StubWebSocket.instances.forEach(socket => socket.emit({ type: 'test_status', test_id: 'run-b', status: 'RUNNING' }))
    })
    await flush()
    await act(async () => {
      dashboardProps()?.onSelectTest?.('run-b')
    })
    for (let attempt = 0; attempt < 50 && !window.location.hash.startsWith('#/test/run-b'); attempt += 1) {
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)) })
      await flush()
    }
    expect(window.location.hash).toMatch(/^#\/test\/run-b\?tab=archive/)
    expect(hookOrderErrors).toEqual([])
  }, 20000)

  it('keeps HelpWorkspace mounted across article switches, updates document.title, and clears Help title on page exit', async () => {
    const titleSets: string[] = []
    const originalTitleDesc = Object.getOwnPropertyDescriptor(Document.prototype, 'title')!
    Object.defineProperty(document, 'title', {
      configurable: true,
      get: () => originalTitleDesc.get!.call(document),
      set: (value: string) => {
        titleSets.push(value)
        originalTitleDesc.set!.call(document, value)
      },
    })
    try {
      await act(async () => {
        root.render(<ApiProvider><App /></ApiProvider>)
      })
      await flush()

      await act(async () => {
        window.location.hash = '#/docs?guide=user-guide&article=scenarios'
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      })
      await act(async () => {
        for (let attempt = 0; attempt < 60; attempt += 1) {
          if (container.querySelector('.help-workspace') && document.title.startsWith('Model load — Help & documentation')) break
          await new Promise((resolve) => setTimeout(resolve, 20))
        }
      })
      const workspaceEl = container.querySelector('.help-workspace')
      expect(workspaceEl).not.toBeNull()
      expect(document.title).toBe('Model load — Help & documentation | APEX Load')

      await act(async () => {
        window.location.hash = '#/docs?guide=user-guide&article=authoring'
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      })
      await act(async () => {
        for (let attempt = 0; attempt < 60; attempt += 1) {
          if (document.title.startsWith('Author a script — Help & documentation')) break
          await new Promise((resolve) => setTimeout(resolve, 20))
        }
      })
      expect(container.querySelector('.help-workspace')).toBe(workspaceEl)
      expect(document.title).toBe('Author a script — Help & documentation | APEX Load')

      titleSets.length = 0
      await clickNav('Dashboard')
      expect(document.title).toBe('Dashboard | APEX Load')
      expect(titleSets.some((entry) => entry.includes('Author a script'))).toBe(false)

      // Full AppShell denied-admin redirect keeps history length, appHistoryIndex, and single Back transition intact.
      const dashboardHistoryIndex = readAppHistoryIndex(window.history.state)
      expect(dashboardHistoryIndex).not.toBeNull()
      const replaceStateSpy = vi.spyOn(window.history, 'replaceState')
      const pushStateSpy = vi.spyOn(window.history, 'pushState')
      adminSettingsAccessEnabled = false
      await act(async () => {
        window.location.hash = '#/docs?guide=admin-guide&article=administration'
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      })
      await act(async () => {
        for (let attempt = 0; attempt < 60; attempt += 1) {
          if (window.location.hash === '#/docs?article=first-test' && container.textContent?.includes('Administration requires administrative access')) break
          await new Promise((resolve) => setTimeout(resolve, 20))
        }
      })
      expect(window.location.hash).toBe('#/docs?article=first-test')
      expect(container.textContent).toContain('Administration requires administrative access')
      expect(replaceStateSpy).toHaveBeenCalled()
      expect(pushStateSpy).not.toHaveBeenCalled()
      expect(readAppHistoryIndex(window.history.state)).toBe(dashboardHistoryIndex! + 1)

      await act(async () => {
        window.history.replaceState(withAppHistoryIndex(window.history.state, dashboardHistoryIndex!), '', '#/dashboard')
        window.dispatchEvent(new PopStateEvent('popstate', { state: window.history.state }))
      })
      await flush()
      expect(window.location.hash).toBe('#/dashboard')
      expect(currentPage()).toBe('page-dashboard')
      replaceStateSpy.mockRestore()
      pushStateSpy.mockRestore()
    } finally {
      Object.defineProperty(document, 'title', originalTitleDesc)
    }
  })

  it('keeps ScriptsPage mounted across recording method and session route updates (routeBoundaryView)', async () => {
    scriptAuthoringAccessEnabled = true
    await import('./components/ScriptsPage')
    await import('./components/ScriptsAuthoringSurface')
    await import('./components/RecordingStudio')
    window.location.hash = '#/scripts?mode=record&method=browser'
    await act(async () => {
      root.render(
        <ApiProvider>
          <App />
        </ApiProvider>,
      )
    })
    for (let attempt = 0; attempt < 15 && !container.querySelector('.recording-studio'); attempt += 1) {
      await act(async () => {
        await vi.dynamicImportSettled()
        await new Promise((resolve) => setTimeout(resolve, 20))
      })
      await flush()
    }
    expect(currentPage()).toBe('page-scripts')
    const studioEl = container.querySelector('.recording-studio')
    expect(studioEl).not.toBeNull()

    await act(async () => {
      window.location.hash = '#/scripts?mode=record&method=device'
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    })
    await flush()
    expect(container.querySelector('.recording-studio')).toBe(studioEl)
    expect(container.querySelector('.rec-stage-heading')?.textContent).toBe('Set up device capture')

    await act(async () => {
      window.location.hash = '#/scripts?mode=record&method=browser&session=brec-1'
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    })
    await flush()
    expect(container.querySelector('.recording-studio')).toBe(studioEl)
    expect(browserRecorderPanelPropsMock).toHaveBeenCalledWith(expect.objectContaining({
      sessionId: 'brec-1',
    }))

    // Navigating to a sessionless record route clears the active session back to setup.
    await act(async () => {
      window.location.hash = '#/scripts?mode=record&method=browser'
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    })
    await flush()
    expect(container.querySelector('.recording-studio')).toBe(studioEl)
    expect(container.querySelector('[data-testid="mock-browser-recorder-panel"]')).toBeNull()
    expect(container.querySelector('.rec-stage-heading')?.textContent).toBe('Set up browser recording')
    expect(hookOrderErrors).toEqual([])
  })

  it('keeps the run report mounted when only its view state changes (routeBoundaryView)', async () => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.featureFlags.runReport', 'true')
    const reportHash = (viewQuery = '') => `#/report/run-b?section=verdict${viewQuery ? `&${viewQuery}` : ''}&${projectBWorkspaceQuery}`
    window.history.replaceState({}, '', reportHash())
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await runReportMounted()
    const reportEl = container.querySelector('.run-report-page')
    expect(reportEl?.textContent).toContain('Run B')

    // The timeline's graphs, zoom window and transaction scope, and the
    // load-stage view, travel in the address. A link that differs only in
    // them reaches the page that is already open: it is not rebuilt.
    for (const viewQuery of ['from=60000&to=120000', 'graphs=vusers%2Cp99&tx=Checkout&txonly=1&from=60000&to=120000&stage=1', 'sort=p95%3Aasc&result=fail', '']) {
      await act(async () => {
        window.location.hash = reportHash(viewQuery)
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      })
      await flush()
      expect(window.location.hash, viewQuery).toBe(reportHash(viewQuery))
      expect(container.querySelector('.run-report-page'), viewQuery).toBe(reportEl)
    }
    expect(hookOrderErrors).toEqual([])
  }, 20000)

  it('writes the run report\'s view state to the address in place, without asking about unsaved work', async () => {
    scopeFixturesEnabled = true
    window.localStorage.setItem('apexload.featureFlags.runReport', 'true')
    window.history.replaceState({}, '', `#/report/run-c?section=verdict&${projectBWorkspaceQuery}`)
    await act(async () => {
      root.render(<ApiProvider><App /></ApiProvider>)
    })
    await runReportMounted()
    const stageButton = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.run-report-group-breakdown button')).find(button => button.textContent?.startsWith('By load stage'))
    for (let attempt = 0; attempt < 15 && !stageButton(); attempt += 1) {
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 20)) })
      await flush()
    }
    expect(stageButton()).toBeTruthy()
    const reportEl = container.querySelector('.run-report-page')
    const entries = window.history.length

    // Unsaved work elsewhere on the page is not asked about: this is not a navigation.
    navigationGuardMock.state.dirty = true
    await act(async () => stageButton()!.click())
    expect(container.querySelector('.run-report-stage-table')).not.toBeNull()
    // The address follows a moment later, replacing the entry.
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 260)) })
    await flush()
    expect(window.location.hash).toBe(`#/report/run-c?section=verdict&stage=1&${projectBWorkspaceQuery}`)
    expect(navigationGuardMock.state.pending).toBeNull()
    expect(window.history.length).toBe(entries)
    expect(container.querySelector('.run-report-page')).toBe(reportEl)
    expect(container.querySelector('.run-report-stage-table')).not.toBeNull()
    navigationGuardMock.state.dirty = false
    expect(hookOrderErrors).toEqual([])
  }, 20000)

  it('pushes a new history entry when exiting the scenario builder after no-op or step route sync emits', async () => {
    scopeFixturesEnabled = true
    scenarioAuthoringAccessEnabled = true
    await import('./components/TestHub')
    window.history.replaceState({}, '', '#/tests?view=builder&scenarioId=scenario-b&step=run&projectId=project-b')
    await act(async () => {
      root.render(
        <ApiProvider>
          <App />
        </ApiProvider>,
      )
    })
    for (let attempt = 0; attempt < 25 && !container.querySelector('.scenario-wizard-step'); attempt += 1) {
      await act(async () => {
        await vi.dynamicImportSettled()
        await new Promise((resolve) => setTimeout(resolve, 20))
      })
      await flush()
    }
    expect(container.querySelector('.scenario-wizard-step[aria-current="step"]')?.textContent).toContain('Run settings')
    const builderHistoryIndex = readAppHistoryIndex(window.history.state)
    expect(builderHistoryIndex).not.toBeNull()

    const replaceStateSpy = vi.spyOn(window.history, 'replaceState')
    const pushStateSpy = vi.spyOn(window.history, 'pushState')
    try {
      const startStepBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-wizard-step'))
        .find((button) => button.textContent?.includes('Start'))
      expect(startStepBtn).toBeDefined()
      await act(async () => {
        startStepBtn?.click()
      })
      await flush()
      expect(replaceStateSpy).toHaveBeenCalled()
      expect(pushStateSpy).not.toHaveBeenCalled()

      replaceStateSpy.mockClear()
      pushStateSpy.mockClear()

      const libraryBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find((button) => button.textContent?.trim() === 'Scenario library')
      expect(libraryBtn).toBeDefined()
      await act(async () => {
        libraryBtn?.click()
      })
      await flush()

      expect(pushStateSpy).toHaveBeenCalledTimes(1)
      expect(replaceStateSpy).not.toHaveBeenCalled()
      expect(readAppHistoryIndex(window.history.state)).toBe(builderHistoryIndex! + 1)
      expect(window.location.hash).toBe('#/tests?projectId=project-b&applicationId=project-b-app-a&releaseId=project-b-app-a-release-a')

      // Re-emitting or exiting straight after initial no-op builder load also pushes to Dashboard.
      await act(async () => {
        window.history.back()
        await new Promise((resolve) => setTimeout(resolve, 20))
      })
      await flush()
      const settledIndex = readAppHistoryIndex(window.history.state)
      replaceStateSpy.mockClear()
      pushStateSpy.mockClear()
      await clickNav('Dashboard')
      expect(pushStateSpy).toHaveBeenCalledTimes(1)
      expect(replaceStateSpy).not.toHaveBeenCalled()
      expect(readAppHistoryIndex(window.history.state)).toBe(settledIndex! + 1)
      expect(hookOrderErrors).toEqual([])
    } finally {
      replaceStateSpy.mockRestore()
      pushStateSpy.mockRestore()
    }
  })

  it('pushes library-to-builder Edit transitions and never leaks replace targets across project scope changes', async () => {
    scopeFixturesEnabled = true
    scenarioAuthoringAccessEnabled = true
    await import('./components/TestHub')
    window.history.replaceState({}, '', `#/tests?${projectBWorkspaceQuery}`)
    await act(async () => {
      root.render(
        <ApiProvider>
          <App />
        </ApiProvider>,
      )
    })
    for (let attempt = 0; attempt < 25 && !container.querySelector('.scenario-library-table tbody tr.clickable-row'); attempt += 1) {
      await act(async () => {
        await vi.dynamicImportSettled()
        await new Promise((resolve) => setTimeout(resolve, 20))
      })
      await flush()
    }

    const scenarioRow = container.querySelector<HTMLTableRowElement>('.scenario-library-table tbody tr.clickable-row')
    expect(scenarioRow).not.toBeNull()
    await act(async () => {
      scenarioRow!.click()
    })
    await flush()

    const startIndex = readAppHistoryIndex(window.history.state)
    expect(startIndex).not.toBeNull()
    const replaceStateSpy = vi.spyOn(window.history, 'replaceState')
    const pushStateSpy = vi.spyOn(window.history, 'pushState')
    try {
      const editBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find((button) => button.textContent?.trim() === 'Edit')
      expect(editBtn).toBeDefined()
      await act(async () => {
        editBtn?.click()
      })
      await flush()
      expect(container.querySelector('.scenario-wizard-step[aria-current="step"]')?.textContent).toContain('Start')
      expect(pushStateSpy).toHaveBeenCalledTimes(1)
      expect(replaceStateSpy).not.toHaveBeenCalled()
      expect(readAppHistoryIndex(window.history.state)).toBe(startIndex! + 1)

      replaceStateSpy.mockClear()
      pushStateSpy.mockClear()
      const runStepBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-wizard-step'))
        .find((button) => button.textContent?.includes('Run settings'))
      await act(async () => {
        runStepBtn?.click()
      })
      await flush()
      expect(replaceStateSpy).toHaveBeenCalled()
      expect(pushStateSpy).not.toHaveBeenCalled()

      // Switching projects resets the builder to project A library and must not leave any replace target behind.
      replaceStateSpy.mockClear()
      pushStateSpy.mockClear()
      const projectTrigger = container.querySelector<HTMLButtonElement>('button[aria-label^="Select project"]')
      await act(async () => projectTrigger?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
      const projectAChoice = Array.from(container.querySelectorAll<HTMLButtonElement>('.project-menu-item'))
        .find((button) => button.textContent?.trim().endsWith('Project A'))
      expect(projectAChoice).toBeDefined()
      await act(async () => projectAChoice?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
      await flush()
      expect(window.location.hash).toContain('projectId=project-a')
      expect(window.location.hash).not.toContain('scenarioView=builder')

      replaceStateSpy.mockClear()
      pushStateSpy.mockClear()
      await clickNav('Dashboard')
      expect(pushStateSpy).toHaveBeenCalledTimes(1)
      expect(replaceStateSpy).not.toHaveBeenCalled()
      expect(hookOrderErrors).toEqual([])
    } finally {
      replaceStateSpy.mockRestore()
      pushStateSpy.mockRestore()
    }
  })

  it('keeps the Review script topbar title during the scenario-detour-fallback state', async () => {
    scopeFixturesEnabled = true
    scenarioAuthoringAccessEnabled = true
    await import('./components/TestHub')
    window.history.replaceState({}, '', '#/tests?view=builder&scenarioId=scenario-b&step=scripts&projectId=project-b')
    await act(async () => {
      root.render(
        <ApiProvider>
          <App />
        </ApiProvider>,
      )
    })
    const findReviewBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find((button) => button.textContent?.trim() === 'Review script')
    for (let attempt = 0; attempt < 25 && (!container.querySelector('.scenario-wizard-step') || !findReviewBtn() || findReviewBtn()?.disabled); attempt += 1) {
      await act(async () => {
        await vi.dynamicImportSettled()
        await new Promise((resolve) => setTimeout(resolve, 20))
      })
      await flush()
    }

    const reviewBtn = findReviewBtn()
    expect(reviewBtn).toBeDefined()
    expect(reviewBtn?.disabled).toBe(false)
    await act(async () => {
      reviewBtn?.click()
    })
    // Before ScriptsPage finishes suspending (or while fallback contribution leads), title must be "Review script".
    expect(container.querySelector('h1')?.textContent).toBe('Review script')

    await act(async () => {
      await vi.dynamicImportSettled()
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
    await flush()
    expect(container.querySelector('h1')?.textContent).toBe('Review script')
    expect(hookOrderErrors).toEqual([])
  })

  it('keeps TestHub mounted on unscoped #/tests bare builder step transitions and when draft save injects projectId', async () => {
    scopeFixturesEnabled = true
    scenarioAuthoringAccessEnabled = true
    await import('./components/TestHub')
    window.history.replaceState({}, '', '#/tests?view=builder&step=run')
    await act(async () => {
      root.render(
        <ApiProvider>
          <App />
        </ApiProvider>,
      )
    })
    for (let attempt = 0; attempt < 25 && !container.querySelector('.scenario-wizard-step'); attempt += 1) {
      await act(async () => {
        await vi.dynamicImportSettled()
        await new Promise((resolve) => setTimeout(resolve, 20))
      })
      await flush()
    }
    const mountedFieldset = container.querySelector<HTMLFieldSetElement>('fieldset.scenario-builder')
    expect(mountedFieldset).not.toBeNull()
    expect(mountedFieldset?.disabled).toBe(false)
    expect(container.querySelector('.scenario-wizard-step[aria-current="step"]')?.textContent).toContain('Run settings')

    const startStepBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-wizard-step'))
      .find((button) => button.textContent?.includes('Start'))
    await act(async () => {
      startStepBtn?.click()
    })
    await flush()
    expect(window.location.hash).toBe('#/tests?view=builder')
    expect(container.querySelector('fieldset.scenario-builder')).toBe(mountedFieldset)

    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(nameInput, 'Unscoped Builder Draft')
      nameInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const modelStepBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-wizard-step'))
      .find((button) => button.textContent?.includes('Model & shape'))
    await act(async () => {
      modelStepBtn?.click()
    })
    await flush()
    expect(window.location.hash).toBe('#/tests?view=builder&step=source')
    expect(container.querySelector('fieldset.scenario-builder')).toBe(mountedFieldset)

    const backToStartBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-wizard-step'))
      .find((button) => button.textContent?.includes('Start'))
    await act(async () => {
      backToStartBtn?.click()
    })
    await flush()
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Unscoped Builder Draft')
    expect(container.querySelector('fieldset.scenario-builder')).toBe(mountedFieldset)

    // Saving an incomplete draft on an unscoped builder injects projectId + draftId for asset scoping
    // without changing routeBoundaryKey or unmounting TestHub.
    const saveBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find((button) => button.textContent?.trim() === 'Save scenario')
    expect(saveBtn).toBeDefined()
    await act(async () => {
      saveBtn?.click()
    })
    await flush()
    expect(window.location.hash).toContain('draftId=draft-a')
    expect(window.location.hash).toContain('projectId=project-a')
    expect(container.querySelector('fieldset.scenario-builder')).toBe(mountedFieldset)
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Unscoped Builder Draft')
    expect(hookOrderErrors).toEqual([])
  })
})
