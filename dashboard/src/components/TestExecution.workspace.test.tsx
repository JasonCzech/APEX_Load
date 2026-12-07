// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useActiveTopbarContribution } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import type { TestSummary } from '../types'
import TestExecution from './TestExecution'

const hooks = vi.hoisted(() => ({
  polling: vi.fn(), viewState: vi.fn(), scenario: vi.fn(), metrics: vi.fn(), resourceHistory: vi.fn(), summaryHistory: vi.fn(),
  chart: vi.fn(), actionBridge: vi.fn(), liveControls: vi.fn(), archive: vi.fn(), manifest: vi.fn(), importedGraphs: vi.fn(),
}))
const request = vi.hoisted(() => vi.fn())
vi.mock('../hooks/apiClient', async importOriginal => ({ ...await importOriginal<typeof import('../hooks/apiClient')>(), request }))

vi.mock('./TestExecutionRunState', () => ({ default: () => <div>Run State Content</div> }))
vi.mock('./TestExecutionInfrastructure', () => ({ default: () => <div>Infrastructure Content</div> }))
vi.mock('./TestExecutionInputsCard', () => ({ default: () => <div>Run Inputs Content</div> }))
vi.mock('./TestExecutionManifestCard', () => ({ default: ({ compact }: { compact?: boolean }) => <div>Configuration Content {compact ? 'compact' : 'full'}</div> }))
vi.mock('./TestExecutionCharts', () => ({ default: () => <div>Diagnostics Graphs Content</div> }))
vi.mock('./TestExecutionStatusPanels', () => ({ default: () => <div>Telemetry Capacity Content</div> }))
vi.mock('./TestExecutionScenarioEditor', () => ({ default: () => null }))
vi.mock('./TestNotesDialog', () => ({ default: () => null }))
vi.mock('./ReportComposer', () => ({ default: () => null }))
vi.mock('./ConfirmRunActionModal', () => ({ default: () => null }))
vi.mock('./RunOutcomeSummary', () => ({ default: () => null }))
vi.mock('./TestExecutionScenarioOverview', () => ({ default: () => null }))
vi.mock('./TestExecutionHeroMetrics', () => ({ default: () => null }))
vi.mock('./TestExecutionLiveControls', () => ({ default: () => <div>Live Controls Content</div> }))
vi.mock('./LiveTablesPanel', () => ({ default: () => <div>Live Tables Content</div> }))
vi.mock('./RunMonitorTimeline', () => ({ RunMonitorTimeline: () => <div>Monitor Timeline Content</div> }))
vi.mock('./TestExecutionScenarioPreview', () => ({ default: () => null }))
vi.mock('./TestExecutionSummary', () => ({ default: () => null }))
vi.mock('./TestExecutionArchive', () => ({ default: () => null }))
vi.mock('./useExecutionTestPolling', () => ({ useExecutionTestPolling: hooks.polling }))
vi.mock('./useExecutionViewState', () => ({ useExecutionViewState: hooks.viewState }))
vi.mock('./useExecutionScenarioPreviewModel', () => ({ useExecutionScenarioPreviewModel: hooks.scenario }))
vi.mock('./useExecutionMetricsStream', () => ({ useExecutionMetricsStream: hooks.metrics }))
vi.mock('./useExecutionArchiveResourceHistory', () => ({ useExecutionArchiveResourceHistory: hooks.resourceHistory }))
vi.mock('./useExecutionArchiveSummaryHistory', () => ({ useExecutionArchiveSummaryHistory: hooks.summaryHistory }))
vi.mock('./useExecutionChartModel', () => ({ useExecutionChartModel: hooks.chart }))
vi.mock('./useExecutionActionBridge', () => ({ useExecutionActionBridge: hooks.actionBridge }))
vi.mock('./useExecutionLiveControls', () => ({ useExecutionLiveControls: hooks.liveControls }))
vi.mock('./useExecutionArchiveModel', () => ({ useExecutionArchiveModel: hooks.archive }))
vi.mock('./useExecutionTestManifest', () => ({ useExecutionTestManifest: hooks.manifest }))
vi.mock('./useImportedDashboardGraphs', () => ({ useImportedDashboardGraphs: hooks.importedGraphs }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function Topbar() {
  const contribution = useActiveTopbarContribution()
  return <div data-testid="topbar">{contribution?.secondaryActions?.filter(action => !action.hidden).map(action => <button key={action.id} onClick={action.onClick}>{action.label}</button>)}{contribution?.primaryActions?.filter(action => !action.hidden).map(action => <button key={action.id}>{action.label}</button>)}</div>
}

describe('TestExecution advanced details', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    configure(makeTest('RUNNING'))
    request.mockImplementation((path: string) => Promise.resolve(path.includes('/capabilities') ? { preparation_enabled: true, monitoring_enabled: false } : path.endsWith('/preparation') ? { id: 'prepared', state: 'none', revision: 1 } : path.endsWith('/analysis/annotations') ? { revision: 1, annotations: [] } : []))
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  it('uses a compact four-section investigation hierarchy', async () => {
    await render()
    expect(tabLabels()).toEqual(['Run state', 'Diagnostics', 'Configuration', 'Infrastructure'])
    expect(container.textContent).toContain('Run State Content')
    expect(container.textContent).not.toContain('Live Controls Content')
    expect(container.textContent).not.toContain('Card Library')
    expect(container.textContent).not.toContain('Customize view')
    expect(container.textContent).not.toContain('Prometheus connection')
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

  it('scopes supplementary panels by workspace tab and focuses live tables on demand', async () => {
    configure({ ...makeTest('RUNNING'), data_pools: [{ alias: 'orders', source: 'tbl-1', access_mode: 'live' }] as unknown as TestSummary['data_pools'] })
    const scrollIntoView = vi.fn()
    Element.prototype.scrollIntoView = scrollIntoView
    const onFocusTargetHandled = vi.fn()
    await render({ focusTarget: 'live-tables', onFocusTargetHandled })

    const liveSection = container.querySelector('#live-tables')
    expect(liveSection).not.toBeNull()
    expect(onFocusTargetHandled).toHaveBeenCalledTimes(1)
    expect(scrollIntoView).toHaveBeenCalled()
    expect(container.textContent).not.toContain('Monitor Timeline Content')
    expect(container.textContent).toContain('Run timeline annotations')

    await clickTab('Diagnostics')
    expect(container.querySelector('#live-tables')).toBeNull()
    expect(container.textContent).toContain('Monitor Timeline Content')
    expect(container.textContent).toContain('Run timeline annotations')
  })

  it('shows the run\'s metric SLAs so far on the Overview tab, loaded on use, and nothing without any', async () => {
    await render()
    expect(request).toHaveBeenCalledWith('/tests/run-1/sla-status', expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(container.textContent).not.toContain('Metric SLAs so far')

    const sla = { id: 'lat', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default' }
    const fallback = request.getMockImplementation()!
    request.mockImplementation((path: string, ...rest: unknown[]) => path.endsWith('/sla-status')
      ? Promise.resolve({ metric_slas: [sla], metric_slas_frozen: true, metric_sla_results: [{ sla, status: 'fail', unit: 'ms', observed: 140, series_evaluated: 1, series_breached: 1, series_not_evaluated: 0, coverage_pct: 100, message: '' }], metric_sla_provisional: { complete: true } })
      : fallback(path, ...rest))
    await act(async () => root.unmount())
    root = createRoot(container)
    await render()
    await act(async () => { await vi.dynamicImportSettled() })
    expect(container.textContent).toContain('Metric SLAs so far')
    expect(container.textContent).toContain('Breaching so far')
    expect(container.textContent).toContain('Average route latency at most 100 ms')

    // Diagnostics shows it with the telemetry and capacity card, beside the transaction SLA table's place there.
    await clickTab('Diagnostics')
    expect(container.querySelectorAll('.metric-sla-live')).toHaveLength(1)
    await clickTab('Configuration')
    expect(container.textContent).not.toContain('Metric SLAs so far')
  })

  it('shows investigation evidence in the appropriate sections', async () => {
    await render()
    await clickTab('Diagnostics')
    expect(container.textContent).toContain('Diagnostics Graphs Content')
    // Connection health sits between the graphs and the telemetry panels.
    const text = container.textContent || ''
    expect(text.indexOf('Connection health')).toBeGreaterThan(text.indexOf('Diagnostics Graphs Content'))
    expect(text.indexOf('Connection health')).toBeLessThan(text.indexOf('Telemetry Capacity Content'))
    expect(container.textContent).toContain('Telemetry Capacity Content')
    await clickTab('Configuration')
    expect(container.textContent).toContain('Configuration Content compact')
    expect(container.textContent).toContain('Run Inputs Content')
    await clickTab('Infrastructure')
    expect(container.textContent).toContain('Infrastructure Content')
  })

  it('accepts the new deep-link section and reports it to routing', async () => {
    const onWorkspaceTabChange = vi.fn()
    await render({ initialWorkspaceTabId: 'infrastructure', onWorkspaceTabChange })
    expect(selectedTab()).toBe('Infrastructure')
    expect(onWorkspaceTabChange).toHaveBeenLastCalledWith('infrastructure', { replace: true })
    // The tab's own evidence leads; run-wide extras such as annotations follow it.
    const text = container.textContent || ''
    expect(text.indexOf('Infrastructure Content')).toBeGreaterThanOrEqual(0)
    expect(text.indexOf('Infrastructure Content')).toBeLessThan(text.indexOf('Run timeline annotations'))
  })

  it('retains monitoring warnings as readable text during a running test', async () => {
    configure({ ...makeTest('RUNNING'), monitor_warnings: ['Optional Elastic: forbidden', '<img src=x onerror=alert(1)>'] })
    await render()
    const warnings = container.querySelector('[aria-label="Run monitoring warnings"]')!
    expect(warnings.textContent).toContain('Optional Elastic: forbidden')
    expect(warnings.textContent).toContain('<img src=x onerror=alert(1)>')
    expect(warnings.querySelector('img')).toBeNull()
  })

  it('retains one preparation control when monitoring warnings appear and disappear', async () => {
    const queued = { ...makeTest('QUEUED'), project_id: 'p' }
    configure(queued)
    await render({ canManageTests: true })
    expect(container.querySelectorAll('[aria-label="Run preparation"]')).toHaveLength(1)
    configure({ ...queued, monitor_warnings: ['Optional Elastic unavailable'] })
    await render({ canManageTests: true })
    expect(container.querySelectorAll('[aria-label="Run preparation"]')).toHaveLength(1)
    configure(queued)
    await render({ canManageTests: true })
    expect(container.querySelectorAll('[aria-label="Run preparation"]')).toHaveLength(1)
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

  it('displays active in-run policy segments, current stage budgets, and interval condition labels in Diagnostics', async () => {
    const running = makeTest('RUNNING')
    configure(running)
    hooks.metrics.mockReturnValue({
      localMetricsHistory: [],
      latestMetrics: {
        timestamp: '2026-01-01T00:01:00Z',
        active_vusers: 10,
        tps: 25,
        avg_response_ms: 42,
        total_tx: 250,
        total_errors: 0,
        error_pct: 0,
        p50_ms: 35,
        p90_ms: 60,
        p95_ms: 80,
        p99_ms: 120,
        telemetry: {
          sample_age_ms: 140,
          policy_segments: [
            { sequence: 1, effective_at: '2026-01-01T00:00:00Z', source: 'admission', policy_id: 'system-telemetry-budgets' },
            { sequence: 2, effective_at: '2026-01-01T00:00:30Z', source: 'run_selection', policy_id: 'tight-budgets' },
          ],
          stage_budgets: [
            { stage: 'sample_age', enabled: true, limit_ms: 2000 },
            { stage: 'generator_processing', enabled: true, limit_ms: 250 },
          ],
          interval_condition_labels: ['degraded_stage_budget', 'clock_unqualified', 'boundary_unscored', 'source_gap', 'overload_shed'],
        },
      },
    })
    await render()
    await clickTab('Diagnostics')
    const segmentCard = container.querySelector('[data-testid="live-telemetry-segment-view"]')
    expect(segmentCard).not.toBeNull()
    expect(container.querySelector('[data-testid="live-telemetry-policy-segments"]')?.textContent).toContain('Segment 1 (system-telemetry-budgets) · Segment 2 (tight-budgets)')
    expect(container.querySelector('[data-testid="live-telemetry-stage-budgets"]')?.textContent).toContain('sample_age: <= 2000 ms · generator_processing: <= 250 ms')
    const conditionLabels = container.querySelector('[data-testid="live-telemetry-condition-labels"]')
    expect(conditionLabels?.textContent).toContain('degraded_stage_budget')
    expect(conditionLabels?.textContent).toContain('clock_unqualified')
    expect(conditionLabels?.textContent).toContain('boundary_unscored')
    expect(conditionLabels?.textContent).toContain('source_gap')
    expect(conditionLabels?.textContent).toContain('overload_shed')
  })

  it('default configuration tab includes the inputs card', async () => {
    await render()
    await clickTab('Configuration')
    const content = container.textContent || ''
    expect(content).toContain('Configuration Content compact')
    expect(content).toContain('Run Inputs Content')
    expect(content.indexOf('Configuration Content compact')).toBeLessThan(content.indexOf('Run Inputs Content'))

    // Even when an older stored workspace profile lacks run-inputs, Configuration renders it after test-manifest.
    await act(async () => root.unmount())
    root = createRoot(container)
    window.localStorage.setItem(
      'apexload.execution.workspaceProfiles.v1',
      JSON.stringify([
        {
          id: 'default',
          name: 'Advanced run details',
          activeTabId: 'configuration',
          tabs: [
            { id: 'overview', label: 'Run state', cardIds: ['run-state'] },
            { id: 'diagnostics', label: 'Diagnostics', cardIds: ['runtime-graphs', 'connection-health', 'status-panels'] },
            { id: 'configuration', label: 'Configuration', cardIds: ['test-manifest'] },
            { id: 'infrastructure', label: 'Infrastructure', cardIds: ['infrastructure'] },
          ],
          unassignedCardIds: [],
        },
      ]),
    )
    await render()
    await clickTab('Configuration')
    const migrated = container.textContent || ''
    expect(migrated).toContain('Run Inputs Content')
    expect(migrated.indexOf('Configuration Content compact')).toBeLessThan(migrated.indexOf('Run Inputs Content'))
  })

  async function render(props: Partial<Parameters<typeof TestExecution>[0]> = {}) {
    await act(async () => root.render(<TopbarContributionProvider><Topbar /><TestExecution testId="run-1" history={[]} onBack={vi.fn()} onEditScript={vi.fn()} onSelectTest={vi.fn()} onOpenCommandCenter={vi.fn()} {...props} /></TopbarContributionProvider>))
  }

  async function clickTab(label: string) {
    const tab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(button => button.textContent?.includes(label))
    expect(tab).toBeTruthy()
    await act(async () => tab?.click())
  }

  function tabLabels() { return Array.from(container.querySelectorAll('.dashboard-workspace-tab > span')).map(node => node.textContent) }
  function selectedTab() { return container.querySelector('.dashboard-workspace-tab[aria-selected="true"] > span')?.textContent }

  function configure(test: TestSummary) {
    hooks.polling.mockReturnValue({ test, setTest: vi.fn(), error: '', archiveFinalizationTimedOut: false, archiveCheckPending: false, archiveCheckError: '', checkArchiveAgain: vi.fn() })
    hooks.viewState.mockReturnValue({ expandedChart: null, onExpandedChartChange: vi.fn(), expandedScenarioScript: null, onExpandedScenarioScriptChange: vi.fn() })
    hooks.scenario.mockReturnValue({ scenarioSnapshot: test, snapshotSource: 'manifest', queuedScenarioPreview: {}, queuedScenarioRows: [], snapshotLoading: false, snapshotError: '' })
    hooks.metrics.mockReturnValue({ localMetricsHistory: [], latestMetrics: null })
    hooks.resourceHistory.mockReturnValue({ archiveResourceHistory: [], archiveResourceError: '', archiveResourcesLoading: false })
    hooks.summaryHistory.mockReturnValue({ archiveSummaryHistory: [], archiveSummaryError: '', archiveSummariesLoading: false })
    hooks.chart.mockReturnValue({ filteredData: [], summary: {}, timeRange: '3m', refAreaLeft: '', refAreaEnd: '', showRefArea: false, onTimeRangeChange: vi.fn(), onChartMouseDown: vi.fn(), onChartMouseMove: vi.fn(), onZoom: vi.fn(), onResetZoom: vi.fn() })
    hooks.actionBridge.mockReturnValue({ controlFeedback: '', showControlFeedback: false, startCapacityConflict: null, startShakeoutConflict: null, startFeedback: '', onDismissStartConflict: vi.fn(), onStart: vi.fn(), onConfirmStartAnyway: vi.fn(), onContinueAfterShakeoutFailure: vi.fn(), onStop: vi.fn(), onAbort: vi.fn(), onPause: vi.fn(), onResume: vi.fn() })
    hooks.liveControls.mockReturnValue({ showControls: true, onToggleControls: vi.fn(), vuserTargets: {}, onVuserTargetChange: vi.fn(), vuserGroupActions: {}, onVuserGroupActionChange: vi.fn(), vuserRampEnabled: false, onVuserRampEnabledChange: vi.fn(), vuserRampDuration: '1m', onVuserRampDurationChange: vi.fn(), durationInput: '5m', onDurationInputChange: vi.fn(), onScaleVUsers: vi.fn(), onPauseAllVUsers: vi.fn(), onAdjustDuration: vi.fn(), liveControlPreview: { currentTotal: 1, projectedTotal: 1, remainingSeconds: 60 } })
    hooks.archive.mockReturnValue({ hasArchive: false, archiveError: '', archiveLoading: false, archiveReport: null, archiveAnalysis: null, archiveAnalysisLoading: false, archiveAnalysisError: '', archiveActionEntries: [], selectedArchiveAction: '', onSelectedArchiveActionChange: vi.fn(), archiveSOAPOperationEntries: [], selectedArchiveSOAPOperation: '', onSelectedArchiveSOAPOperationChange: vi.fn(), archiveGroups: [], selectedArchiveGroup: '', onSelectedArchiveGroupChange: vi.fn(), archiveErrorsOnly: false, onArchiveErrorsOnlyChange: vi.fn(), archiveTransactionSort: {}, onArchiveTransactionSortChange: vi.fn(), archiveTransactionFilters: {}, archiveTransactionFiltersActive: false, onArchiveTransactionFilterChange: vi.fn(), onArchiveTransactionFiltersReset: vi.fn(), archiveTransactionsLoading: false, archiveTransactionsTotal: 0, hasMoreArchiveTransactions: false, onLoadMoreTransactions: vi.fn(), archivePageStart: 0, archivePageEnd: 0, archiveTransactionsOffset: 0, archivePageSize: 50, onPageSizeChange: vi.fn(), onPreviousPage: vi.fn(), onNextPage: vi.fn(), archiveTransactions: [], expandedArchiveEvent: null, onExpandedArchiveEventChange: vi.fn(), onDownloadArchive: vi.fn(), onDownloadBrowserDiagnostics: vi.fn(), onDownloadArchiveArtifact: vi.fn() })
    hooks.manifest.mockReturnValue({ manifest: null, manifestError: '', manifestLoading: false, reloadManifest: vi.fn() })
    hooks.importedGraphs.mockReturnValue({ importedDashboards: [], importedDashboardsLoading: false, importedDashboardsError: '' })
  }

  function makeTest(status: TestSummary['status']): TestSummary {
    return { id: 'run-1', name: 'Checkout flow', status, application_id: 'app', release_id: 'release', scenario_id: 'scenario', groups: [{ name: 'buyers', script_id: 'script', script_name: 'Checkout', protocol: 'http', vusers: 10 }], total_vusers: 10, duration: '5m', created_at: '2026-01-01T00:00:00Z', started_at: '2026-01-01T00:00:00Z' }
  }
})
