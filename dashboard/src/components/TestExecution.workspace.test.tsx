// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useActiveTopbarContribution } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import type { TestSummary } from '../types'
import TestExecution from './TestExecution'

const hooks = vi.hoisted(() => ({
  polling: vi.fn(),
  scenario: vi.fn(),
  manifest: vi.fn(),
  connectivity: vi.fn(),
}))
const request = vi.hoisted(() => vi.fn())
vi.mock('../hooks/apiClient', async importOriginal => ({
  ...await importOriginal<typeof import('../hooks/apiClient')>(),
  request,
}))

vi.mock('./RunSetupScenarioTab', () => ({ default: () => <div>Scenario &amp; schedule content</div> }))
vi.mock('./RunSetupScriptsTab', () => ({ default: () => <div>Groups &amp; scripts content</div> }))
vi.mock('./RunSetupInputsTab', () => ({
  default: ({ focusLiveTables, onFocusLiveTablesHandled }: { focusLiveTables?: boolean; onFocusLiveTablesHandled?: () => void }) => (
    <div data-focus-live-tables={String(Boolean(focusLiveTables))}>
      Data &amp; inputs content
      {focusLiveTables && <button type="button" onClick={onFocusLiveTablesHandled}>mark-handled</button>}
    </div>
  ),
}))
vi.mock('./RunSetupControllersTab', () => ({
  default: ({ connectivityError }: { connectivityError?: string }) => (
    <div data-connectivity-error={connectivityError || ''}>Controllers &amp; generators content</div>
  ),
}))
vi.mock('./RunSetupDataSourcesTab', () => ({ default: () => <div>External data sources content</div> }))
vi.mock('./TestNotesDialog', () => ({ default: () => null }))
vi.mock('./useExecutionTestPolling', () => ({ useExecutionTestPolling: hooks.polling }))
vi.mock('./useExecutionScenarioPreviewModel', () => ({ useExecutionScenarioPreviewModel: hooks.scenario }))
vi.mock('./useExecutionTestManifest', () => ({ useExecutionTestManifest: hooks.manifest }))
vi.mock('./useRunSetupConnectivity', () => ({ useRunSetupConnectivity: hooks.connectivity }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function Topbar() {
  const contribution = useActiveTopbarContribution()
  return (
    <div data-testid="topbar">
      {contribution?.secondaryActions?.filter(action => !action.hidden).map(action => (
        <button key={action.id} onClick={action.onClick}>{action.label}</button>
      ))}
      {contribution?.primaryActions?.filter(action => !action.hidden).map(action => (
        <button key={action.id}>{action.label}</button>
      ))}
    </div>
  )
}

describe('TestExecution advanced run details (setup & connectivity only)', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    configure(makeTest('RUNNING'))
    request.mockImplementation((path: string) =>
      Promise.resolve(
        path.endsWith('/analysis/annotations')
          ? { revision: 1, annotations: [] }
          : [],
      ),
    )
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  it('uses the five static setup and connectivity tabs with zero live graphs or run-changing controls', async () => {
    await render()
    expect(tabLabels()).toEqual([
      'Scenario & schedule',
      'Groups & scripts',
      'Data & inputs',
      'Controllers & generators',
      'External data sources',
    ])
    expect(selectedTab()).toBe('Scenario & schedule')
    expect(container.textContent).toContain('Scenario & schedule content')
    expect(container.textContent).not.toContain('Card Library')
    expect(container.textContent).not.toContain('Customize view')

    await clickTab('Groups & scripts')
    expect(container.textContent).toContain('Groups & scripts content')
    await clickTab('Data & inputs')
    expect(container.textContent).toContain('Data & inputs content')
    await clickTab('Controllers & generators')
    expect(container.textContent).toContain('Controllers & generators content')
    await clickTab('External data sources')
    expect(container.textContent).toContain('External data sources content')
  })

  it('keeps all run-changing actions in Command Center and adjusts back navigation for direct links', async () => {
    await render({ fromCommandCenter: true })
    const text = container.querySelector('[data-testid="topbar"]')?.textContent || ''
    expect(text).toContain('Back to Command Center')
    expect(text).toContain('Run notes')
    expect(text).not.toMatch(/Pause|Resume|Stop|Abort|Start run|Pause VUsers|Revise/)

    const onBack = vi.fn()
    const onOpenCommandCenter = vi.fn()
    await render({ fromCommandCenter: false, onBack, onOpenCommandCenter })
    const directTopbar = container.querySelector('[data-testid="topbar"]')!
    expect(directTopbar.textContent).toContain('Back')
    expect(directTopbar.textContent).not.toContain('Back to Command Center')
    expect(directTopbar.textContent).toContain('Open Command Center')
    await act(async () => {
      Array.from(directTopbar.querySelectorAll('button')).find(btn => btn.textContent === 'Back')?.click()
      Array.from(directTopbar.querySelectorAll('button')).find(btn => btn.textContent === 'Open Command Center')?.click()
    })
    expect(onBack).toHaveBeenCalledTimes(1)
    expect(onOpenCommandCenter).toHaveBeenCalledWith('run-1')
  })

  it('normalizes legacy tab IDs and routes live-tables focus target to Data & inputs', async () => {
    const onWorkspaceTabChange = vi.fn()
    await render({ initialWorkspaceTabId: 'infrastructure', onWorkspaceTabChange })
    expect(selectedTab()).toBe('Controllers & generators')
    await clickTab('Groups & scripts')
    expect(onWorkspaceTabChange).toHaveBeenLastCalledWith('scripts', { replace: false })

    const onFocusTargetHandled = vi.fn()
    await render({ initialWorkspaceTabId: 'overview', focusTarget: 'live-tables', onFocusTargetHandled, onWorkspaceTabChange })
    expect(selectedTab()).toBe('Data & inputs')
    expect(container.querySelector('[data-focus-live-tables]')?.getAttribute('data-focus-live-tables')).toBe('true')
    expect(onFocusTargetHandled).toHaveBeenCalledTimes(1)
  })

  it('renders archived run fallback card with download action when opened with ?tab=archive and runReport disabled', async () => {
    configure({
      ...makeTest('COMPLETE'),
      archive: { report_path: '/tmp/report.json' } as unknown as TestSummary['archive'],
    })
    await render({ initialWorkspaceTabId: 'archive', runReportEnabled: false })
    const banner = container.querySelector('[aria-label="Archived run results"]')
    expect(banner).not.toBeNull()
    expect(banner?.textContent).toContain('Run reports are disabled in this browser profile')
    expect(banner?.textContent).toContain('Browse results')
  })

  it('preserves multiple infrastructure errors without masking and omits systemServices errors from Controllers tab', async () => {
    hooks.connectivity.mockReturnValue({
      ...hooks.connectivity(),
      errors: {
        controllers: 'Controllers 500',
        fleetPools: 'Pools 502',
        systemServices: 'Services 503',
      },
    })
    await render({ initialWorkspaceTabId: 'infrastructure' })
    const err = container.querySelector('[data-connectivity-error]')?.getAttribute('data-connectivity-error') || ''
    expect(err).toContain('Controllers: Controllers 500')
    expect(err).toContain('Fleet pools: Pools 502')
    expect(err).not.toContain('Services 503')
  })

  it('renders the structured evacuation quarantine banner when a run is held in stopping quarantine', async () => {
    configure({
      ...makeTest('STOPPING'),
      evacuation_quarantine: {
        quarantined_owners: ['gen-a:7000', 'gen-b:7000'],
        retry_count: 5,
        max_retries: 5,
        retries_exhausted: true,
        required_intervention_action: 'POST /api/v1/tests/run-1/interrupted-stop/resolve',
        original_cause: 'generator evacuation state is uncertain: replacement generation rejected after restart',
      },
    })
    await render()
    const banner = container.querySelector('[aria-label="Evacuation quarantine status"]')
    expect(banner).not.toBeNull()
    expect(banner?.textContent).toContain('Load generator quarantine requires administrator intervention')
    expect(banner?.textContent).toContain('replacement generation rejected after restart')
    expect(banner?.textContent).toContain('gen-a:7000, gen-b:7000')
    expect(banner?.textContent).toContain('Cleanup retries: 5 / 5')
    expect(banner?.textContent).toContain('POST /api/v1/tests/run-1/interrupted-stop/resolve')
  })

  async function render(props: Partial<Parameters<typeof TestExecution>[0]> = {}) {
    await act(async () =>
      root.render(
        <TopbarContributionProvider>
          <Topbar />
          <TestExecution
            testId="run-1"
            history={[]}
            onBack={vi.fn()}
            onEditScript={vi.fn()}
            onSelectTest={vi.fn()}
            onOpenCommandCenter={vi.fn()}
            {...props}
          />
        </TopbarContributionProvider>,
      ),
    )
  }

  async function clickTab(label: string) {
    const tab = Array.from(container.querySelectorAll<HTMLButtonElement>('.run-setup-tab[role="tab"]')).find(button => button.textContent?.includes(label))
    expect(tab).toBeTruthy()
    await act(async () => tab?.click())
  }

  function tabLabels() {
    return Array.from(container.querySelectorAll<HTMLButtonElement>('.run-setup-tab[role="tab"]')).map(node => node.textContent)
  }

  function selectedTab() {
    return container.querySelector<HTMLButtonElement>('.run-setup-tab[role="tab"][aria-selected="true"]')?.textContent
  }

  function configure(test: TestSummary) {
    hooks.polling.mockReturnValue({ test, setTest: vi.fn(), error: '', archiveFinalizationTimedOut: false, archiveCheckPending: false, archiveCheckError: '', checkArchiveAgain: vi.fn() })
    hooks.scenario.mockReturnValue({ scenarioSnapshot: test, snapshotSource: 'manifest', queuedScenarioPreview: {}, queuedScenarioRows: [], snapshotLoading: false, snapshotError: '' })
    hooks.manifest.mockReturnValue({ manifest: null, manifestError: '', manifestLoading: false, reloadManifest: vi.fn() })
    hooks.connectivity.mockReturnValue({
      data: {
        systemInventory: null,
        systemServices: null,
        runMonitors: [],
        projectMonitorSources: [],
        prometheusConnections: [],
        dynatraceConnections: [],
        elkConnections: [],
        elkAccessRestricted: false,
        collectors: [],
        importedDashboards: [],
        reportAutoOutputs: [],
        controllers: null,
        fleetPools: [],
        clusters: [],
        adminTopologyAvailable: false,
      },
      loading: false,
      errors: {},
      reload: vi.fn(),
    })
  }

  function makeTest(status: TestSummary['status']): TestSummary {
    return {
      id: 'run-1',
      name: 'Checkout flow',
      status,
      application_id: 'app',
      release_id: 'release',
      scenario_id: 'scenario',
      groups: [{ name: 'buyers', script_id: 'script', script_name: 'Checkout', protocol: 'http', vusers: 10 }],
      total_vusers: 10,
      duration: '5m',
      created_at: '2026-01-01T00:00:00Z',
      started_at: '2026-01-01T00:00:00Z',
    }
  }
})
