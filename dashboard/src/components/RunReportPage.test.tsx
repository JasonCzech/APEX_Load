// @vitest-environment jsdom

import { act, type ComponentProps } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi, type Mock } from 'vitest'

import type { MetricsHistoryPoint, RunArchiveAnalysisResponse, RunArchiveReport, TestSummary } from '../types'
import { transactionChartSeriesKey } from './transactionChartSeries'
import RunReportPage from './RunReportPage'
import { ApiError } from '../hooks/apiClient'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useActiveTopbarContribution, type TopbarContribution } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import { rcaTestReportView, rcaTestResponse, rcaTestSummary } from './rca/rcaTestFixture'
import timeAnatomyFixture from './runReport/__fixtures__/timeAnatomyReport.json'

// manage_tests in the run's own project: the sign-off (assessment, annotations) and the builder follow it.
const runProjectAccess = vi.hoisted(() => ({ manageTests: false }))

vi.mock('../hooks/apiClient', async (importOriginal) => ({
  ...await importOriginal<typeof import('../hooks/apiClient')>(),
  // Annotations, and the empty candidate and saved lists a mounted comparison workspace asks for.
  request: vi.fn(async (path: string) => path.includes('/auth/effective-access') ? { resources: runProjectAccess.manageTests ? [{ operations: [{ id: 'manage_tests', allowed: true }] }] : [] } : path.includes('/baseline-candidates') ? { runs: [], total: 0 } : path.includes('/baseline-comparisons') ? { comparisons: [] } : { revision: 0, annotations: [] }),
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mocks = vi.hoisted(() => ({
  outcomeProps: {} as Record<string, unknown>,
  /** The baseline comparison's request for an analysis against a baseline. */
  analyzeRootCause: undefined as undefined | ((baselineId: string) => Promise<string>),
  /** The lazy report builder's props, as the page last passed them. */
  builderProps: null as null | { onAnnotationsSaved?: (annotations: Record<string, unknown>, profile: string) => void; onClose: () => void; commentaryLens?: string },
  /** The Performance timeline's history and count basis, as the page last drew it. */
  timeline: { data: [] as MetricsHistoryPoint[], countBasis: undefined as string | undefined },
  summaryHistory: [] as MetricsHistoryPoint[],
  api: {
    getTestReportAnnotations: vi.fn(),
    getTest: vi.fn(),
    getTestManifest: vi.fn().mockResolvedValue(null),
    listTests: vi.fn().mockResolvedValue({ tests: [] }),
    getTestArchiveReport: vi.fn(),
    getTestArchiveAnalysis: vi.fn(),
    saveTestReportAnnotations: vi.fn(),
    saveTestReportVerdict: vi.fn(),
    pinComparisonBaseline: vi.fn(),
    downloadTestReport: vi.fn(),
    downloadTestReportFormat: vi.fn(),
    publishTestToPowerBI: vi.fn(),
    getPowerBIPublishStatus: vi.fn().mockResolvedValue({ configured: false }),
    getRootCauseAssessment: vi.fn(),
    getRootCauseAnalysis: vi.fn(),
    requestRootCauseAnalysis: vi.fn(),
    getTestArchiveExemplars: vi.fn(),
    getTestArchiveLatencyDistribution: vi.fn(() => new Promise(() => {})),
    getTestArchiveTransactionWaterfall: vi.fn(),
    getTestArchiveIterationWaterfall: vi.fn(),
    getRootCauseCritiques: vi.fn(),
    getTestArchiveJourneys: vi.fn().mockResolvedValue({ availability: 'unavailable', reason: 'no_journey_policy', journeys: [], notes: [] }),
  },
  polling: {
    test: null as TestSummary | null,
    setTest: vi.fn(),
    error: '',
    archiveCheckPending: false,
    archiveCheckError: '',
    checkArchiveAgain: vi.fn().mockResolvedValue(undefined),
  },
  lastArchiveScope: undefined as Record<string, unknown> | undefined,
  archiveModel: {
    hasArchive: false,
    archiveError: '',
    retryArchiveReport: vi.fn(),
    archiveLoading: false,
    archiveReport: null as RunArchiveReport | null,
    archiveAnalysis: null as RunArchiveAnalysisResponse | null,
    archiveAnalysisLoading: false,
    archiveAnalysisError: '',
    archiveActionEntries: [],
    selectedArchiveAction: '',
    onSelectedArchiveActionChange: vi.fn(),
    archiveSOAPOperationEntries: [],
    selectedArchiveSOAPOperation: '',
    onSelectedArchiveSOAPOperationChange: vi.fn(),
    archiveGroups: [],
    selectedArchiveGroup: '',
    onSelectedArchiveGroupChange: vi.fn(),
    archiveErrorsOnly: false,
    onArchiveErrorsOnlyChange: vi.fn(),
    archiveTransactionSort: null,
    onArchiveTransactionSortChange: vi.fn(),
    archiveTransactionFilters: {
      timeFrom: '',
      timeTo: '',
      status: '',
      minDurationMs: '',
      maxDurationMs: '',
      minBytes: '',
      maxBytes: '',
      errorContains: '',
    },
    archiveTransactionFiltersActive: false,
    onArchiveTransactionFilterChange: vi.fn(),
    onArchiveTransactionFiltersReset: vi.fn(),
    archiveTransactionsLoading: false,
    archiveTransactionsTotal: 0,
    hasMoreArchiveTransactions: false,
    onLoadMoreTransactions: vi.fn(),
    archivePageStart: 0,
    archivePageEnd: 0,
    archiveTransactionsOffset: 0,
    archivePageSize: 50,
    onPageSizeChange: vi.fn(),
    onPreviousPage: vi.fn(),
    onNextPage: vi.fn(),
    archiveTransactions: [],
    expandedArchiveEvent: null,
    onExpandedArchiveEventChange: vi.fn(),
    onDownloadArchive: vi.fn(),
    onDownloadBrowserDiagnostics: vi.fn(),
    onDownloadArchiveArtifact: vi.fn(),
  },
}))

vi.mock('../hooks/useApi', () => ({ useApi: () => mocks.api }))
vi.mock('./ReportBuilder', () => ({
  default: (props: NonNullable<typeof mocks.builderProps>) => {
    mocks.builderProps = props
    return <div data-testid="report-builder-stub" />
  },
}))
vi.mock('./useExecutionTestPolling', () => ({ useExecutionTestPolling: () => mocks.polling }))
vi.mock('./useExecutionArchiveModel', () => ({ useExecutionArchiveModel: (...args: unknown[]) => { mocks.lastArchiveScope = args[4] as Record<string, unknown> | undefined; return mocks.archiveModel } }))
vi.mock('./useExecutionArchiveSummaryHistory', () => ({
  // The run's own history only: a baseline (another test, or none) has none.
  useExecutionArchiveSummaryHistory: (test: { id?: string } | null) => ({ archiveSummaryHistory: test?.id === 'run-1' ? mocks.summaryHistory : [], archiveSummaryError: '', archiveSummariesLoading: false }),
}))
vi.mock('./useExecutionArchiveResourceHistory', () => ({
  useExecutionArchiveResourceHistory: () => ({ archiveResourceHistory: [], archiveResourceError: '', archiveResourcesLoading: false }),
}))
vi.mock('./runReport/RunReportLensSwitcher', () => ({
  default: ({ activeLens, onLensChange }: { activeLens: string; onLensChange: (lens: 'executive' | 'engineer' | 'audit') => void }) => (
    <div data-testid="lens">
      <span>{activeLens}</span>
      <button type="button" onClick={() => onLensChange('engineer')}>Engineer lens</button>
      <button type="button" onClick={() => onLensChange('audit')}>Audit lens</button>
    </div>
  ),
}))
vi.mock('./runReport/RunReportVerdictBanner', () => ({
  default: ({
    readOnly,
    annotations,
    status,
    explanation,
    onStatusChange,
    onExplanationChange,
    onSaveOverride,
    saving,
    disabled,
  }: {
    readOnly?: boolean
    annotations?: { verdict_override?: string; verdict_explanation?: string } | null
    status: string
    explanation: string
    onStatusChange: (value: string) => void
    onExplanationChange: (value: string) => void
    onSaveOverride: (status: string, explanation: string) => Promise<boolean>
    saving: boolean
    disabled?: boolean
  }) => readOnly ? (
    <section data-testid="verdict-readonly">Analyst: {annotations?.verdict_override || 'none'}</section>
  ) : (
    <section data-testid="verdict">
      <input aria-label="Verdict status" value={status} onChange={event => onStatusChange(event.currentTarget.value)} disabled={saving || disabled} />
      <textarea aria-label="Verdict explanation" value={explanation} onChange={event => onExplanationChange(event.currentTarget.value)} disabled={saving || disabled} />
      <button type="button" onClick={() => void onSaveOverride(status, explanation)} disabled={saving || disabled}>Save verdict</button>
    </section>
  ),
}))
vi.mock('./RunOutcomeSummary', () => ({
  default: (props: Record<string, unknown>) => { mocks.outcomeProps = props; return <section data-testid="outcome" /> },
  RunMetricPopulations: () => <div data-testid="metric-populations" />,
}))
vi.mock('./baselineComparison/BaselineComparisonWorkspace', async importOriginal => {
  const { default: Workspace } = await importOriginal<typeof import('./baselineComparison/BaselineComparisonWorkspace')>()
  return { default: (props: ComponentProps<typeof Workspace>) => { mocks.analyzeRootCause = props.onAnalyzeRootCause; return <Workspace {...props} /> } }
})
vi.mock('./runReport/RunReportKpiScorecard', () => ({ default: () => <section data-testid="kpis" /> }))
// The timeline shows the view state it was given, and reports a zoom window or a graph choice.
vi.mock('./runReport/SynchronizedTimeline', () => ({
  default: ({ viewState, onViewStateChange, data, countBasis }: { viewState?: Record<string, unknown>; onViewStateChange?: (change: Record<string, unknown>) => void; data?: MetricsHistoryPoint[]; countBasis?: string }) => {
    mocks.timeline = { data: data ?? [], countBasis }
    return <section data-testid="timeline" data-view-state={JSON.stringify(viewState ?? null)}>
      <button type="button" onClick={() => onViewStateChange?.({ from: 60000, to: 120000 })}>Zoom timeline</button>
      <button type="button" onClick={() => onViewStateChange?.({ graphs: ['errors'], stage: undefined })}>Choose graphs</button>
      <button type="button" onClick={() => onViewStateChange?.({ txOnly: true, tx: Array.from({ length: 6 }, (_, index) => `Transaction ${index + 1} ${'x'.repeat(300)}`) })}>Select long transactions</button>
    </section>
  },
}))
// The heatmap tells the page which box was selected.
vi.mock('./LoadImpactHeatmap', () => ({
  default: ({ onCellInspect }: { onCellInspect?: (detail: unknown) => void }) => (
    <section data-testid="heatmap">
      <h3>Load impact</h3>
      <button type="button" onClick={() => onCellInspect?.({ cellKey: 'p95:40-60', points: [], cell: { bucket: { id: '40-60', label: '40-60 VUsers', minVusers: 40, maxVusers: 60, exact: false, sampleCount: 5 } } })}>Select 40–60 box</button>
      <button type="button" onClick={() => onCellInspect?.(null)}>Deselect box</button>
    </section>
  ),
}))
vi.mock('./runReport/TransactionSlaScoreboard', () => ({ default: ({ onSelectAction, reportFocus }: { onSelectAction: (name: string) => void; reportFocus?: string }) => <section data-testid="scoreboard" data-report-focus={reportFocus}><button onClick={() => onSelectAction('Checkout')}>Inspect Checkout SLA</button></section> }))
vi.mock('./runReport/RunReportDiagnostics', () => ({ default: ({ error, part }: { error?: string; part: string }) => <section data-testid={`diagnostics-${part}`} data-report-focus={part === 'network' ? 'network-diagnostics' : 'load-generators'}>{error || ''}</section> }))
vi.mock('./runReport/BusinessKeyLookup', () => ({
  default: ({ onReplayIteration, onResultsReset }: { onReplayIteration?: (target: Record<string, unknown>) => void; onResultsReset?: () => void }) => <section data-testid="business-key-lookup">
    <input aria-label="Business key values" defaultValue="" />
    <button type="button" onClick={() => onReplayIteration?.({ group: 'g1', vuser_id: 4, vuser_lifetime: '99', iteration: 3, ordinal: 12, source: 'Business key' })}>Replay iteration</button>
    <button type="button" onClick={() => onResultsReset?.()}>Clear</button>
  </section>,
}))
vi.mock('./runReport/RunReportExportActions', () => ({ default: () => <section data-testid="exports" /> }))
vi.mock('./deviceExperience/DeviceExperienceArea', () => ({ default: ({ report }: { report: RunArchiveReport }) => <section data-testid="device-experience">{report.device_sessions?.length ?? 0} device sessions</section> }))
vi.mock('./runReport/BrowserIntelligenceView', () => ({ default: ({ onOpenDiagnostics }: { onOpenDiagnostics: () => void }) => <section data-testid="browser-intelligence"><button onClick={onOpenDiagnostics}>Open root-cause analysis</button></section> }))

const ensureFiltersOpen = async (container: HTMLElement) => {
  if (container.querySelector('[role="radiogroup"][aria-label="Metric population"]')) return
  const openBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(
    button => button.textContent?.includes('Open filters') || (button.textContent?.includes('Filters') && button.textContent?.includes('details')),
  )
  if (openBtn) await act(async () => openBtn.click())
  const filtersTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(
    tab => tab.textContent?.includes('Filters'),
  )
  if (filtersTab && filtersTab.getAttribute('aria-selected') !== 'true') {
    await act(async () => filtersTab.click())
  }
}
const populationRadios = (container: HTMLElement) =>
  Array.from(container.querySelectorAll<HTMLInputElement>('input[type="radio"][name="run-report-population"]'))
const selectedPopulationValue = (container: HTMLElement) => populationRadios(container).find(radio => radio.checked)?.value
const choosePopulationRadio = async (container: HTMLElement, value: string) => {
  await ensureFiltersOpen(container)
  const target = populationRadios(container).find(radio => radio.value === value)!
  await act(async () => { target.click() })
}

function buildTest(status: TestSummary['status'], archive = true): TestSummary {
  return {
    id: 'run-1',
    name: 'Checkout Run',
    status,
    duration: '5m',
    total_vusers: 10,
    created_at: '2026-05-12T20:00:00Z',
    groups: [],
    archive: archive ? {
      test_id: 'run-1',
      schema_version: '1',
      archive_path: '/tmp/archive',
      manifest_path: '/tmp/archive/manifest.json',
      transaction_count: 1,
      resource_sample_count: 1,
      interval_summary_count: 1,
      created_at: '2026-05-12T20:00:00Z',
      completed_at: '2026-05-12T20:05:00Z',
    } : undefined,
  }
}

describe('RunReportPage', () => {
  let container: HTMLDivElement
  let root: Root
  let onOpenCommandCenter: Mock<(id?: string) => void>
  let onNavigateReport: Mock<(next: { lens?: 'executive' | 'engineer' | 'audit'; compare?: string }) => void>

  beforeEach(() => {
    runProjectAccess.manageTests = false
    mocks.api.getTestReportAnnotations.mockResolvedValue({
      annotations: {
        test_id: 'run-1',
        profile: 'executive',
        title: '',
        prepared_by: '',
        executive_narrative: '',
        section_comments: {},
        verdict_override: '',
        verdict_explanation: '',
        findings: [],
        updated_at: '',
        updated_by: '',
      },
      sections: [],
    })
    mocks.api.saveTestReportVerdict.mockResolvedValue({
      annotations: {
        test_id: 'run-1',
        profile: 'executive',
        title: '',
        prepared_by: '',
        executive_narrative: '',
        section_comments: {},
        verdict_override: 'Pass',
        verdict_explanation: 'Saved explanation',
        findings: [],
        updated_at: '',
        updated_by: '',
      },
      sections: [],
    })
    mocks.api.getTestManifest.mockResolvedValue({ runtime_changes: [] })
    mocks.api.getRootCauseAssessment.mockResolvedValue({ state: 'none', presented: false })
    mocks.api.getTestArchiveExemplars.mockResolvedValue({ exemplars: [], total: 0 })
    mocks.api.getRootCauseCritiques.mockResolvedValue({ critiques: [] })
    mocks.polling.test = null
    mocks.polling.error = ''
    mocks.archiveModel.archiveReport = null
    mocks.archiveModel.archiveError = ''
    mocks.archiveModel.selectedArchiveGroup = ''
    mocks.lastArchiveScope = undefined
    // The rail's stored open/collapsed choice must not leak between tests.
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    onOpenCommandCenter = vi.fn<(id?: string) => void>()
    onNavigateReport = vi.fn<(next: { lens?: 'executive' | 'engineer' | 'audit'; compare?: string }) => void>()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
    mocks.archiveModel.hasArchive = false
    mocks.summaryHistory = []
  })

  it.each([true, false])('keeps terminal live-table reconciliation reachable in Execution with archive=%s', async archive => {
    const binding = { pool_id: '', alias: 'work', access_mode: 'live' as const, selection_strategy: 'manual' as const }
    mocks.polling.test = { ...buildTest('FAILED', archive), project_id: 'project', data_pools: [binding] }
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="setup" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[role="tabpanel"] [aria-label="Live data tables"]')).not.toBeNull()
    expect(container.textContent).toContain('No live tables yet.')
    mocks.polling.test = { ...mocks.polling.test, data_pools: [{ ...binding, access_mode: 'read_only', selection_strategy: 'sequential' }] }
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="setup" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[aria-label="Live data tables"]')).toBeNull()
  })

  it('switches from request metrics to named transactions when opening an SLA row', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, sla_rows: { Checkout: { name: 'Checkout', volume: 5, result_kind: 'na' } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="action" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await ensureFiltersOpen(container)
    expect(selectedPopulationValue(container)).toBe('action')
    await act(async () => buttonByText(container, 'Inspect Checkout SLA')!.click())
    await ensureFiltersOpen(container)
    expect(selectedPopulationValue(container)).toBe('transaction')
    expect(mocks.archiveModel.onSelectedArchiveActionChange).toHaveBeenCalledWith('Checkout')
    expect(mocks.archiveModel.onSelectedArchiveGroupChange).toHaveBeenCalledWith('')
  })

  it('gives the timeline and the metric SLA scoreboard distinct keys', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, sla_rows: { Checkout: { name: 'Checkout', volume: 5, result_kind: 'na' } } } as unknown as RunArchiveReport
    const errors = vi.spyOn(console, 'error').mockImplementation(() => {})
    try {
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      const duplicateKey = errors.mock.calls.some(call => call.some(part => typeof part === 'string' && part.includes('two children with the same key')))
      expect(duplicateKey).toBe(false)
    } finally {
      errors.mockRestore()
    }
  })

  // The app shell renders again whenever the top bar's content changes, and
  // hands the page a new onBack each time. A contribution that changed with
  // onBack registered again on every render, which rendered the shell again:
  // a loop that kept the timeline's deferred window from ever drawing.
  it('registers its top-bar contribution once, however often the shell hands it a new onBack', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } } } as unknown as RunArchiveReport
    // Every registration is a new active contribution: the top bar, read as the shell reads it.
    const active: TopbarContribution[] = []
    function TopBar() {
      const contribution = useActiveTopbarContribution()
      if (contribution && active[active.length - 1] !== contribution) active.push(contribution)
      return <header data-testid="top-bar">{contribution?.secondaryActions?.map(action => <button key={action.id} type="button" onClick={action.onClick}>{action.label}</button>)}</header>
    }
    const backs = Array.from({ length: 6 }, () => vi.fn())
    const shell = (onBack: () => void) => (
      <TopbarContributionProvider>
        <TopBar />
        <RunReportPage testId="run-1" initialSection="verdict" onBack={onBack} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
      </TopbarContributionProvider>
    )
    await act(async () => root.render(shell(backs[0])))
    await act(async () => { await Promise.resolve() })
    expect(active.length).toBeGreaterThan(0)
    const registered = active.length
    const contribution = active[active.length - 1]
    expect(contribution).toMatchObject({ id: 'run-report', title: 'Checkout Run' })

    for (const onBack of backs.slice(1)) {
      await act(async () => root.render(shell(onBack)))
      await act(async () => { await Promise.resolve() })
    }
    expect(active).toHaveLength(registered)
    expect(active[active.length - 1]).toBe(contribution)

    // The one registered action still reaches the onBack the shell handed over last.
    await act(async () => buttonByText(container.querySelector('[data-testid="top-bar"]')!, 'Back to results')!.click())
    expect(backs[5]).toHaveBeenCalledTimes(1)
    for (const earlier of backs.slice(0, 5)) expect(earlier).not.toHaveBeenCalled()

    // What the contribution does show still follows the run.
    mocks.polling.test = { ...buildTest('COMPLETE'), name: 'Renamed run' }
    await act(async () => root.render(shell(backs[5])))
    await act(async () => { await Promise.resolve() })
    expect(active).toHaveLength(registered + 1)
    expect(active[active.length - 1]).toMatchObject({ id: 'run-report', title: 'Renamed run' })
  })

  describe('view state', () => {
    const report = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } } } as unknown as RunArchiveReport
    const timelineView = () => JSON.parse(container.querySelector('[data-testid="timeline"]')!.getAttribute('data-view-state')!)
    // Longer than the page waits before it writes a change to the address.
    const settle = () => act(async () => { await new Promise(resolve => setTimeout(resolve, 260)) })

    it('opens on the address\'s view state, and writes a change back without navigating', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = report
      const onViewQueryChange = vi.fn<(testId: string, query: string) => void>()
      const page = (viewQuery?: string) => <RunReportPage testId="run-1" initialSection="performance" viewQuery={viewQuery} onViewQueryChange={onViewQueryChange} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
      await act(async () => root.render(page('graphs=vusers,p99,not-a-graph&from=1000&to=2000&stage=1&result=maybe')))
      expect(timelineView()).toEqual({ graphs: ['vusers', 'p99'], from: 1000, to: 2000, stage: true })
      onNavigateReport.mockClear()

      // The timeline and right-rail filter mirror the zoom window immediately;
      // the address takes a step later rather than writing on every drag tick.
      await act(async () => buttonByText(container, 'Zoom timeline')!.click())
      expect(timelineView()).toEqual({ graphs: ['vusers', 'p99'], from: 60000, to: 120000, stage: true })
      expect(onViewQueryChange).not.toHaveBeenCalled()
      await settle()
      expect(timelineView()).toEqual({ graphs: ['vusers', 'p99'], from: 60000, to: 120000, stage: true })
      expect(onViewQueryChange).toHaveBeenCalledTimes(1)
      expect(onViewQueryChange).toHaveBeenCalledWith('run-1', new URLSearchParams({ graphs: 'vusers,p99', from: '60000', to: '120000', stage: '1' }).toString())
      // Looking at something else is not a navigation: it never asks about unsaved work.
      expect(onNavigateReport).not.toHaveBeenCalled()

      // Any other choice shows at once, keeps what it did not touch and drops what it cleared.
      await act(async () => buttonByText(container, 'Choose graphs')!.click())
      expect(timelineView()).toEqual({ graphs: ['errors'], from: 60000, to: 120000 })
      expect(onViewQueryChange).toHaveBeenCalledTimes(1)
      await settle()
      expect(onViewQueryChange).toHaveBeenCalledTimes(2)
      expect(onViewQueryChange).toHaveBeenLastCalledWith('run-1', new URLSearchParams({ graphs: 'errors', from: '60000', to: '120000' }).toString())

      // The address answering with what was written changes nothing. An edited one is taken up.
      await act(async () => root.render(page(onViewQueryChange.mock.calls[1][1])))
      expect(timelineView()).toEqual({ graphs: ['errors'], from: 60000, to: 120000 })
      await act(async () => root.render(page('from=5000&to=9000')))
      expect(timelineView()).toEqual({ from: 5000, to: 9000 })
      await settle()
      expect(onViewQueryChange).toHaveBeenCalledTimes(2)
      expect(onNavigateReport).not.toHaveBeenCalled()
    })

    it('does not carry one run\'s pending view state to the next run', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = report
      const onViewQueryChange = vi.fn<(testId: string, query: string) => void>()
      const page = (testId: string) => <RunReportPage testId={testId} initialSection="performance" onViewQueryChange={onViewQueryChange} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
      await act(async () => root.render(page('run-1')))
      await act(async () => buttonByText(container, 'Zoom timeline')!.click())
      await act(async () => buttonByText(container, 'Choose graphs')!.click())
      expect(timelineView()).toEqual({ graphs: ['errors'], from: 60000, to: 120000 })
      await act(async () => root.render(page('run-2')))
      expect(timelineView()).toEqual({})
      await settle()
      expect(onViewQueryChange).not.toHaveBeenCalled()
    })

    it('includes the zoom window in the copied link', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = report
      const writeText = vi.fn().mockResolvedValue(undefined)
      const clipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
      const previousHash = window.location.hash
      window.location.hash = '#/report/run-1?section=performance&lens=engineer&from=1&to=2'
      try {
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" viewQuery="stage=1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await act(async () => buttonByText(container, 'Zoom timeline')!.click())
        // The address has not caught up with the zoom yet; the link already has.
        expect(window.location.hash).toBe('#/report/run-1?section=performance&lens=engineer&from=1&to=2')
        await act(async () => buttonByText(container, 'Copy link')!.click())
        expect(writeText).toHaveBeenCalledTimes(1)
        expect(writeText).toHaveBeenCalledWith(`${window.location.href.split('#')[0]}#/report/run-1?section=performance&lens=engineer&from=60000&to=120000&stage=1`)
        expect(container.textContent).toContain('Link copied. It opens this report, section, audience, and view for anyone with access to the project.')
        expect(container.textContent).not.toContain('It carries the first')

        // Names longer than an address can hold: the link takes the first of them, and says so.
        await act(async () => buttonByText(container, 'Select long transactions')!.click())
        expect(timelineView().tx).toHaveLength(6)
        await act(async () => buttonByText(container, 'Copy link')!.click())
        const link = new URLSearchParams(String(writeText.mock.lastCall?.[0]).split('?')[1])
        expect(link.get('tx')?.split(',').map(name => name.slice(0, 14))).toEqual(['Transaction 1 ', 'Transaction 2 ', 'Transaction 3 ', 'Transaction 4 '])
        expect(link.get('txonly')).toBe('1')
        expect(container.textContent).toContain('It carries the first 4 of the 6 selected transactions: the names are longer than an address can hold.')
      } finally {
        window.location.hash = previousHash
        if (clipboard) Object.defineProperty(navigator, 'clipboard', clipboard)
        else delete (navigator as { clipboard?: unknown }).clipboard
      }
    })
  })

  it('shows the time anatomy in Where time goes only when the report has one, and not in Performance', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const base = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, sla_rows: { Checkout: { name: 'Checkout', volume: 5, result_kind: 'na' } } }
    mocks.archiveModel.archiveReport = base as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[data-report-focus="time-anatomy"]')).toBeNull()
    mocks.archiveModel.archiveReport = { ...base, ...timeAnatomyFixture } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[data-testid="scoreboard"]')).toBeTruthy()
    expect(container.querySelector('[data-report-focus="time-anatomy"]')).toBeNull()
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    // The section opens with the stacked anatomy; the per-transaction detail follows it.
    const stack = container.querySelector('[data-report-focus="time-anatomy"]')
    expect(stack?.querySelector('figcaption')?.textContent).toBe('Where the time goes, per transaction')
    const panel = container.querySelector('section[data-report-focus="time-anatomy"]')
    expect(panel?.querySelector('h2')?.textContent).toBe('Where the time goes')
    expect(stack!.compareDocumentPosition(panel!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(container.querySelector('[data-testid="scoreboard"]')).toBeNull()
  })

  it('opens the time anatomy from the Summary headline and selects its transaction', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, by_action: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, ...timeAnatomyFixture } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const finding = container.querySelector<HTMLElement>('[aria-label="Findings"] [data-finding-id="time-anatomy"]')
    expect(finding?.textContent).toContain('Checkout: P95 tail is +440 ms vs median')
    const open = finding ? buttonByText(finding, 'Open time anatomy') : undefined
    expect(open).toBeTruthy()
    if (!open) return
    await act(async () => open.click())
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'time' }))
    expect(mocks.archiveModel.onSelectedArchiveGroupChange).toHaveBeenCalledWith('')
    expect(mocks.archiveModel.onSelectedArchiveActionChange).toHaveBeenCalledWith('Checkout')
    // The route answers with Where time goes: the panel's heading takes the focus.
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await ensureFiltersOpen(container)
    expect(selectedPopulationValue(container)).toBe('transaction')
    expect(document.activeElement?.textContent).toContain('Where the time goes, per transaction')
  })

  it('shows the iteration replay after the time anatomy and opens a representative\'s iteration there', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const iterations = {
      schema: 'apexload.iteration_index.v1', iterations_total: 3, identities: 1, identity_quality: { lifetime: 3, legacy: 0, none_rows: 0 },
      span: { samples: 3, p50_ms: 100, p95_ms: 200, max_ms: 200 }, truncated: false,
      representatives: [{ reason: 'slowest', identity_quality: 'lifetime', group: 'g1', vuser_id: 3, vuser_lifetime: '11', iteration: 2, first_ordinal: 5, last_ordinal: 9, span_ms: 200, transaction_rows: 1, request_rows: 1, failed_rows: 0 }],
    }
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, ...timeAnatomyFixture, iterations } as unknown as RunArchiveReport
    mocks.api.getTestArchiveIterationWaterfall.mockReturnValue(new Promise(() => {}))
    mocks.api.getTestArchiveTransactionWaterfall.mockReturnValue(new Promise(() => {}))
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const anatomy = container.querySelector('section[data-report-focus="time-anatomy"]')
    const replay = container.querySelector('[data-report-focus="iteration-replay"]')
    expect(replay?.querySelector('h2')?.textContent).toBe('Iteration replay')
    if (!anatomy || !replay) throw new Error('panels missing')
    expect(anatomy.compareDocumentPosition(replay) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    onNavigateReport.mockClear()

    // The anatomy's P95 representative opens its own iteration.
    await act(async () => buttonByText(anatomy as HTMLElement, 'P95')?.click())
    await act(async () => buttonByText(document.body, 'Open iteration')?.click())
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(mocks.api.getTestArchiveIterationWaterfall).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ group: 'g1', vuser_id: 7, vuser_lifetime: '7349851234567890123', iteration: 12 }), expect.anything())
    // The replay is beside the anatomy: the reader stays on Where time goes.
    expect(onNavigateReport).not.toHaveBeenCalledWith(expect.objectContaining({ section: 'performance' }))
    expect(document.activeElement?.textContent).toBe('Iteration replay')
  })

  it('replays a business-key match in the one iteration replay, keeping the lookup and its values', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, iterations: { schema: 'apexload.iteration_index.v1', iterations_total: 1, identities: 1, identity_quality: { lifetime: 1, legacy: 0, none_rows: 0 }, span: { samples: 1, p50_ms: 1, p95_ms: 1, max_ms: 1 }, truncated: false, representatives: [] } } as unknown as RunArchiveReport
    mocks.api.getTestArchiveIterationWaterfall.mockReturnValue(new Promise(() => {}))
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const lookup = container.querySelector('[data-testid="business-key-lookup"]')
    const input = lookup?.querySelector('input')
    if (!lookup || !input) throw new Error('lookup missing')
    input.value = 'ORD-1'
    onNavigateReport.mockClear()
    await act(async () => buttonByText(lookup as HTMLElement, 'Replay iteration')?.click())
    // Still on Where time goes, the same lookup element with its typed value.
    expect(onNavigateReport).not.toHaveBeenCalled()
    expect(container.querySelector('[data-testid="business-key-lookup"]')).toBe(lookup)
    expect(input.value).toBe('ORD-1')
    // One replay in the section, opened on the match.
    expect(container.querySelectorAll('[data-report-focus="iteration-replay"]')).toHaveLength(1)
    expect(mocks.api.getTestArchiveIterationWaterfall).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ vuser_lifetime: '99', iteration: 3, ordinal: 12 }), expect.anything())
    expect(document.activeElement?.textContent).toBe('Iteration replay')
  })

  it('clears the SLA group filter when a transaction is picked in the time anatomy', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, ...timeAnatomyFixture } as unknown as RunArchiveReport
    mocks.archiveModel.selectedArchiveGroup = 'EU'
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const picker = container.querySelector<HTMLSelectElement>('[data-report-focus="time-anatomy"] select')
    expect(picker).toBeTruthy()
    if (!picker) return
    const other = Array.from(picker.options).map(option => option.value).find(value => value !== picker.value)
    expect(other).toBeTruthy()
    if (!other) return
    mocks.archiveModel.onSelectedArchiveGroupChange.mockClear()
    mocks.archiveModel.onSelectedArchiveActionChange.mockClear()
    await act(async () => {
      picker.value = other
      picker.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(mocks.archiveModel.onSelectedArchiveGroupChange).toHaveBeenCalledWith('')
    expect(mocks.archiveModel.onSelectedArchiveActionChange).toHaveBeenCalledWith(other)
    expect(mocks.archiveModel.onSelectedArchiveGroupChange.mock.invocationCallOrder[0]).toBeLessThan(mocks.archiveModel.onSelectedArchiveActionChange.mock.invocationCallOrder[0])
  })

  it('leaves the Summary without a time-anatomy line when no tail is explained', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const anatomy = timeAnatomyFixture.time_anatomy
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, by_action: {}, metric_populations: { action: { transactions: 10 } },
      time_anatomy: { ...anatomy, transactions: anatomy.transactions.map(entry => ({ ...entry, tail: { ...entry.tail, status: 'no_tail', headline: undefined } })) } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[data-finding-id="time-anatomy"]')).toBeNull()
    expect(buttonByText(container, 'Open time anatomy')).toBeUndefined()
  })

  it('opens and focuses load impact inside Performance for legacy section=load-impact links', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 } } } as unknown as RunArchiveReport
    // appRouting reads section=load-impact as Performance focused on load impact.
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialFocus="load-impact" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const loadImpact = container.querySelector<HTMLElement>('[data-report-focus="load-impact"]')!
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Performance')
    expect(loadImpact.contains(document.activeElement)).toBe(true)
  })

  it('folds Load Impact inside Performance for both deep links and bare Performance views', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialFocus="load-impact" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Performance')
    expect(container.querySelector('[data-report-focus="load-impact"]')).not.toBeNull()
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[data-report-focus="load-impact"]')).not.toBeNull()
  })

  it('starts the group table afresh when the metric population changes', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const group = (name: string) => ({ totals: { transactions: 1 }, items: { [name]: { transactions: 1 } } })
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, by_action: {},
      metric_populations: { action: { transactions: 1 }, transaction: { transactions: 1 } },
      group_breakdown: { transaction: { Browse: group('Login') }, action: { Browse: group('GET /') } } } as unknown as RunArchiveReport
    const render = (population: 'action' | 'transaction') => <RunReportPage testId="run-1" initialSection="verdict" initialPopulation={population} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(render('transaction')))
    const toggle = () => container.querySelector<HTMLButtonElement>('.run-report-group-breakdown-group button')!
    await act(async () => toggle().click())
    expect(toggle().getAttribute('aria-expanded')).toBe('false')
    await act(async () => root.render(render('action')))
    expect(toggle().getAttribute('aria-expanded')).toBe('true')
    expect(container.querySelector('.run-report-group-breakdown-item th')?.textContent).toBe('GET /')
  })

  it('pairs the Performance tab and panel ARIA ids', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const tab = container.querySelector('[role="tab"][aria-selected="true"]')!
    expect(tab.id).toBe('result-tab-performance')
    const panel = container.querySelector('[role="tabpanel"]')!
    expect(tab.getAttribute('aria-controls')).toBe(panel.id)
    expect(panel.getAttribute('aria-labelledby')).toBe(tab.id)
  })

  it('shows the Summary results by group and transaction and the analyst assessment without a disclosure', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, by_action: {},
      metric_populations: { action: { transactions: 0 }, transaction: { transactions: 3, errors: 1, error_pct: 33.3, avg_response_ms: 150 } },
      group_breakdown: { transaction: {
        Browse: { totals: { transactions: 2, errors: 1, error_pct: 50, avg_response_ms: 200 }, items: { Login: { transactions: 2, errors: 1, error_pct: 50, avg_response_ms: 200 } } },
        Buy: { totals: { transactions: 1, errors: 0, error_pct: 0, avg_response_ms: 50 }, items: { Login: { transactions: 1, errors: 0, error_pct: 0, avg_response_ms: 50 } } },
      } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const table = container.querySelector('[aria-label="Results by group and transaction"] table')!
    const rows = Array.from(table.querySelectorAll('tbody tr')).map(row => row.querySelector('th')?.textContent?.trim())
    expect(rows[0]).toBe('Whole run')
    expect(rows.slice(1)).toEqual([expect.stringContaining('Browse'), 'Login', expect.stringContaining('Buy'), 'Login'])
    expect(container.querySelector('[aria-label="Run KPI scorecard"]')).toBeNull()
    // The saved assessment, read-only, is not behind a disclosure.
    const assessment = container.querySelector('[data-testid="verdict-readonly"]')!
    expect(assessment.closest('details')).toBeNull()
  })

  it('collapses transactions to one row each, with "All recorded rows" for the rows as recorded', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const auto = 'Login_POST_https_example_com_443_api_v1_session_create'
    mocks.archiveModel.archiveReport = {
      manifest: {}, overview: {},
      metric_populations: { action: { transactions: 20 }, transaction: { transactions: 40, script_only: { transactions: 20 } } },
      by_request: { [auto]: { transactions: 20 } },
      by_transaction: { Login: { transactions: 20, origin: 'script' }, [auto]: { transactions: 20, origin: 'auto_request' }, Pay_GET_z: { transactions: 3, origin: 'auto_request' } },
      sla_rows: { Pay_GET_z: { name: 'Pay_GET_z', volume: 3, p95_ms: 900, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Fail', result_kind: 'fail' } },
      group_breakdown: { transaction: { Shop: { totals: { transactions: 43 }, items: { Login: { transactions: 20 }, [auto]: { transactions: 20 }, Pay_GET_z: { transactions: 3 } } } } },
      time_anatomy: { transactions: [{ name: 'Login', decomposition: { avg_requests_per_instance: 1 }, requests: [{ action_name: auto, presence_pct: 100 }] }], truncation: { truncated: false } },
    } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await ensureFiltersOpen(container)
    const popTexts = () => populationRadios(container).map(radio => radio.closest('label')?.querySelector('.run-filter-population-top')?.textContent?.trim())
    expect(popTexts()).toEqual(['Requests20', 'Transactions20', 'All recorded rows40', 'Unclassified legacy records'])
    expect(selectedPopulationValue(container)).toBe('transaction')
    const names = () => Array.from(container.querySelectorAll('[aria-label="Results by group and transaction"] tbody tr')).map(row => row.querySelector('th')?.textContent?.trim())
    // A failing automatic row nothing wraps opens Other requests, so the verdict's worst row is in view.
    expect(names()).toEqual(['Whole run', expect.stringContaining('Shop'), 'Login', '↳ Request: POST …/session_create', expect.stringContaining('Other requests (1)'), 'Pay_GET_z · Shop'])
    expect(container.querySelector(`[title="${auto}"]`)).not.toBeNull()
    expect(container.querySelector(`[aria-label="${auto}"]`)).not.toBeNull()
    // The group table names the population as the radio selector does.
    expect(container.querySelector('[aria-label="Results by group and transaction"]')?.textContent).toContain('Transactions · whole captured run.')

    await choosePopulationRadio(container, 'all-recorded-rows')
    expect(selectedPopulationValue(container)).toBe('all-recorded-rows')
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ population: 'transaction' }))
    expect(names()).toEqual(['Whole run', expect.stringContaining('Shop'), 'Login', 'POST …/session_create', 'Pay_GET_z'])
    expect(container.querySelector('[aria-label="Results by group and transaction"]')?.textContent).toContain('All recorded rows · whole captured run.')
  })

  it('draws the timeline throughput the population counts: script transactions, then all recorded rows', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const auto = 'Login_POST_https_example_com_443_api_v1_session_create'
    mocks.archiveModel.archiveReport = {
      manifest: {}, overview: {},
      metric_populations: { action: { transactions: 20 }, transaction: { transactions: 40, script_only: { transactions: 20, peak_tps: 10 } } },
      by_request: { [auto]: { transactions: 20 } },
      by_transaction: { Login: { transactions: 20, origin: 'script' }, [auto]: { transactions: 20, origin: 'auto_request' } },
    } as unknown as RunArchiveReport
    // Each interval's own rate counts Login twice: as itself and as its automatic request row.
    mocks.summaryHistory = [1, 2, 3].map(second => ({
      time: String(second), timestampMs: Date.parse('2026-05-12T20:00:00Z') + second * 1000, vusers: 2,
      tps: 2 * second * 4, avgMs: 100, errorPct: 0, p50: 90, p90: 100, p95: 110, p99: 120, sampleWindowSeconds: 1, transactionBreakdown: 1,
      [transactionChartSeriesKey('Login', 'tps')]: second * 4,
      [transactionChartSeriesKey(auto, 'tps')]: second * 4,
    }))
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const peak = () => Math.max(...mocks.timeline.data.map(point => point.tps ?? Number.NEGATIVE_INFINITY))
    expect(mocks.timeline.countBasis).toBe('script')
    expect(peak()).toBe(12)
    await choosePopulationRadio(container, 'all-recorded-rows')
    expect(mocks.timeline.countBasis).toBe('recorded')
    expect(peak()).toBe(24)
  })

  it('offers empty populations with their count, disabled, and keeps a chosen population in the URL', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 }, unknown: { transactions: 0 } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await ensureFiltersOpen(container)
    const unknownRadio = populationRadios(container).find(radio => radio.value === 'unknown')!
    expect(unknownRadio.disabled).toBe(true)
    expect(unknownRadio.closest('label')?.textContent).toContain('0')
    expect(populationRadios(container).map(radio => radio.closest('label')?.querySelector('.run-filter-population-top')?.textContent?.trim())).toEqual(['Requests / actions10', 'Named transactions5', 'Unclassified legacy records0'])
    await choosePopulationRadio(container, 'action')
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'performance', population: 'action' }))
    await choosePopulationRadio(container, 'transaction')
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'performance', population: 'transaction' }))
    // Choosing a population keeps the reader on the section they were reading.
    expect(container.querySelector('.run-report-areas [role="tab"][aria-selected="true"]')?.textContent).toBe('Performance')
  })

  it('applies right-rail 1:N item selection and active VUsers filtering across the report', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      manifest: {}, overview: { transactions: 300, errors: 5, error_pct: 1.67, avg_response_ms: 90, p95_ms: 180, peak_active_vusers: 20 },
      metric_populations: { transaction: { transactions: 300, errors: 5, error_pct: 1.67, avg_response_ms: 90, p95_ms: 180 } },
      by_transaction: {
        InquireCollectionData: { transactions: 100, errors: 5, error_pct: 5, avg_response_ms: 120, p95_ms: 240, peak_tps: 4 },
        InquireDispatchWorkOrderList: { transactions: 200, errors: 0, error_pct: 0, avg_response_ms: 75, p95_ms: 150, peak_tps: 6 },
      },
      group_breakdown: {
        transaction: {
          '2611+ICD+T3': { totals: { transactions: 100 }, items: { InquireCollectionData: { transactions: 100 } } },
          '2611+IDWOL': { totals: { transactions: 200 }, items: { InquireDispatchWorkOrderList: { transactions: 200 } } },
        },
      },
    } as unknown as RunArchiveReport
    const startMs = Date.parse('2026-05-12T20:00:00Z')
    mocks.summaryHistory = [
      {
        time: '1', timestampMs: startMs + 1000, vusers: 2, tps: 4, avgMs: 60, errorPct: 0, p50: null, p90: null, p95: null, p99: null, transactionBreakdown: 1,
        '2611+ICD+T3_vusers': 1, '2611+IDWOL_vusers': 1,
        [transactionChartSeriesKey('InquireCollectionData', 'tps')]: 2,
        [transactionChartSeriesKey('InquireDispatchWorkOrderList', 'tps')]: 2,
      },
      {
        time: '2', timestampMs: startMs + 2000, vusers: 20, tps: 10, avgMs: 110, errorPct: 5, p50: null, p90: null, p95: null, p99: null, transactionBreakdown: 1,
        '2611+ICD+T3_vusers': 10, '2611+IDWOL_vusers': 10,
        [transactionChartSeriesKey('InquireCollectionData', 'tps')]: 4,
        [transactionChartSeriesKey('InquireDispatchWorkOrderList', 'tps')]: 6,
      },
    ]
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await ensureFiltersOpen(container)
    const openDialogBtn = container.querySelector<HTMLButtonElement>('[data-testid="open-item-scope-dialog"]')!
    await act(async () => { openDialogBtn.click() })
    const dialog = document.body.querySelector<HTMLElement>('[data-testid="run-item-scope-dialog"]')!
    const icdCheckbox = dialog.querySelector<HTMLInputElement>('input[aria-label="Select InquireCollectionData"]')!
    await act(async () => { icdCheckbox.click() })
    await act(async () => {
      dialog.querySelector<HTMLButtonElement>('[data-testid="apply-item-scope-dialog"]')!.click()
    })

    // Group breakdown & right-rail deduplicated VUsers scope reflect InquireCollectionData's single group (1..10 VUsers)
    expect(container.textContent).toContain('1 of 2 groups · deduplicated')
    expect(container.textContent).toContain('Item: InquireCollectionData')
    expect(container.textContent).toContain('2611+ICD+T3')
  })

  it('opens the root cause from the Summary outcome cell', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, root_cause_view: rcaTestReportView(), root_cause_summary: rcaTestSummary() } as unknown as RunArchiveReport
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse())
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    // The Summary states the root cause once, in the outcome cell.
    expect(container.textContent).not.toContain('Root cause: Checkout · p95 latency rose by 300 ms')
    const outcome = mocks.outcomeProps as { rootCauseSummary?: { top_hypothesis?: { id: string } }; onRootCause?: (action: string) => void }
    expect(outcome.rootCauseSummary?.top_hypothesis?.id).toBe('hypothesis-cpu')
    await act(async () => outcome.onRootCause?.('investigate'))
    expect(onNavigateReport).toHaveBeenLastCalledWith({
      lens: 'executive', compare: undefined, comparisonId: undefined, section: 'time',
      analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu', window: '2026-10-05T12:01:25.000Z~2026-10-05T12:06:55.000Z',
    })
    // With no cause supported the cell opens the run's largest changes.
    await act(async () => outcome.onRootCause?.('review'))
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'time', analysis: 'rca-1', hypothesis: undefined, focus: 'rca-changes' }))
  })

  it('shows the Summary an analysis started since the report loaded', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, root_cause_summary: rcaTestSummary() } as unknown as RunArchiveReport
    // An editor re-analyzed in Diagnostics: the newest analysis runs.
    const running = { analysis_id: 'rca-3', revision: 3, state: 'running', presented: true, analysis_enabled: true, origin: 'requested', created_at: '2026-10-05T12:20:00Z' }
    mocks.api.getRootCauseAssessment.mockResolvedValue(running)
    mocks.api.getRootCauseAnalysis.mockResolvedValue(running)
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await act(async () => { await Promise.resolve() })
    const outcome = mocks.outcomeProps as { rootCauseSummary?: { state: string; analysis_id?: string; latest?: { analysis_id: string } } }
    expect(outcome.rootCauseSummary).toMatchObject({ state: 'running', analysis_id: 'rca-1', latest: { analysis_id: 'rca-3' } })
  })

  it('opens the root cause in Where time goes when the run has no completed analysis', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, root_cause_summary: rcaTestSummary({ state: 'none', analysis_id: undefined, outcome: undefined, top_hypothesis: undefined }) } as unknown as RunArchiveReport
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse({ state: 'none', analysis_id: undefined, assessment: undefined }))
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await act(async () => (mocks.outcomeProps as { onRootCause?: (action: string) => void }).onRootCause?.('open'))
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'time', analysis: undefined, focus: 'root-cause' }))
  })

  it('keeps root cause out of Verdict and Where time goes where the project does not present it', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    // Unpresented projects carry the v1 summary for exported reports only.
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, root_cause_view: rcaTestReportView({ source: 'v1', summary: 'Release SLA breached.', hypotheses: [] }) } as unknown as RunArchiveReport
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse({ presented: false }))
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.textContent).not.toContain('Root cause:')
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[aria-label="Root cause"]')).toBeNull()
  })

  it('reopens a shared root-cause link at its analysis and hypothesis', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {} } as unknown as RunArchiveReport
    mocks.api.getRootCauseAnalysis.mockResolvedValue(rcaTestResponse())
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" initialRootCause={{ analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu' }}
      onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(mocks.api.getRootCauseAnalysis).toHaveBeenCalledWith('run-1', 'rca-1', expect.anything())
    expect(mocks.api.getRootCauseAssessment).not.toHaveBeenCalled()
    expect(container.querySelector('.rca-investigation')?.getAttribute('aria-label')).toBe('Investigation: Resource pressure')
  })

  it('keeps what is typed about an analysis when a hypothesis of it is opened', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {} } as unknown as RunArchiveReport
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse())
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.rca-hypothesis button')).find(b => b.textContent!.startsWith('Investigate'))!.click())
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ analysis: 'rca-1' }), { retainedGuardIds: expect.arrayContaining(['rca-draft-verdict']) })
  })

  it('does not open an analysis against a baseline that starts after the page moved to another run', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.hasArchive = true
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {} } as unknown as RunArchiveReport
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse())
    let start!: (response: unknown) => void
    mocks.api.requestRootCauseAnalysis.mockImplementation(() => new Promise(resolve => { start = resolve }))
    const page = (testId: string) => <RunReportPage testId={testId} initialSection="comparison" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(page('run-1')))
    for (const moved of [true, false]) {
      await act(async () => root.render(page('run-1')))
      let reply!: Promise<string>
      await act(async () => { reply = mocks.analyzeRootCause!('base-1') })
      if (moved) await act(async () => root.render(page('run-2')))
      onNavigateReport.mockClear()
      await act(async () => start({ ...rcaTestResponse(), analysis_id: 'rca-9', state: 'queued', assessment: undefined }))
      await reply
      const opened = onNavigateReport.mock.calls.filter(([next]) => (next as { analysis?: string }).analysis === 'rca-9')
      expect(opened).toHaveLength(moved ? 0 : 1)
    }
  })

  it('offers recovery instead of pending findings after the archive request fails', async () => {
    mocks.polling.test = buildTest('COMPLETE', true)
    mocks.archiveModel.archiveError = 'Archive temporarily unavailable'
    mocks.archiveModel.selectedArchiveGroup = ''
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.textContent).toContain('Report could not be loaded')
    expect(container.textContent).not.toContain('Findings will appear')
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Retry report')!.click())
    expect(mocks.archiveModel.retryArchiveReport).toHaveBeenCalledOnce()
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'View execution details')!.click())
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'setup' }))
  })

  it.each(['FAILED', 'COMPLETE', 'ABORTED'] as const)('keeps an unarchived %s run in the shared Results shell', async status => {
    mocks.polling.test = { ...buildTest(status, false), error: status === 'FAILED' ? 'Controller restarted before completion' : undefined }
    const render = (section: 'verdict' | 'performance' | 'setup', focus?: 'telemetry') => <RunReportPage testId="run-1" initialSection={section} initialFocus={focus} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(render('verdict')))
    expect(container.querySelector('.run-report-title')?.textContent).toBe('Checkout Run')
    // Verdict, Performance, Where time goes, Errors, Infrastructure, Setup & evidence: no baseline, no Comparison tab.
    expect(container.querySelectorAll('.run-report-areas [role="tab"]')).toHaveLength(6)
    // The details rail is there, collapsed until something is selected.
    expect(container.querySelector('.settings-right-rail-restore')).not.toBeNull()
    expect(container.textContent).toContain('Saved archive unavailable')
    if (status === 'FAILED') expect(container.textContent).toContain('Controller restarted before completion')
    expect(container.textContent).not.toContain('Customize view')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Check again')!.click() })
    expect(mocks.polling.checkArchiveAgain).toHaveBeenCalled()
    await act(async () => root.render(render('performance')))
    expect(container.textContent).toContain('No controller metric sample was retained')
    expect(container.querySelector('[data-testid="kpis"]')).toBeNull()
    await act(async () => root.render(render('setup')))
    expect(container.textContent).toContain('No interval history was retained')
    expect(container.textContent).toContain('No group configuration was retained')
    await act(async () => root.render(render('setup', 'telemetry')))
    expect(container.textContent).toContain('No lifecycle event history was retained')
    expect(onOpenCommandCenter).not.toHaveBeenCalled()
  })

  it.each([
    ['archive_collection_unconfirmed', 'The run ended before archive collection was confirmed. Collection may still be in progress or may have been interrupted.'],
    ['local_archive_failed', 'The controller could not finalize the local archive. Captured files may still be available for recovery.'],
    ['remote_collection_failed', 'The controller could not collect the generator archive.'],
    ['remote_collection_unavailable', 'No generator archive was available when collection finished.'],
    ['future_reason_with_private_detail', 'The controller could not collect the generator archive.'],
  ])('shows recorded archive collection failure %s without implying a retry', async (reason, explanation) => {
    mocks.polling.test = { ...buildTest('ABORTED', false), archive_failure: { reason, recorded_at: 'invalid' } }
    const render = () => <RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(render()))
    const notice = container.querySelector('[aria-label="Evidence availability"]')!
    expect(notice.textContent).toContain(reason === 'archive_collection_unconfirmed' ? 'Archive collection unconfirmed' : reason === 'local_archive_failed' ? 'Local archive finalization failed' : 'Archive collection failed')
    expect(notice.textContent).toContain(explanation)
    expect(notice.textContent).toContain('Recorded: Not recorded')
    expect(notice.textContent).toContain('may be incomplete')
    expect(notice.textContent).toContain('does not restart collection')
    expect(notice.textContent).not.toContain('progress is unknown')
    expect(notice.textContent).not.toContain(reason)
    expect(container.textContent).toContain('Execution aborted')
    await act(async () => { notice.querySelector('button')!.click() })
    expect(mocks.polling.checkArchiveAgain).toHaveBeenCalledTimes(1)
    // A later catalog record wins over stale failure data and keeps the normal
    // Results shell instead of continuing to display a failed collection.
    mocks.polling.test = { ...mocks.polling.test!, archive: buildTest('ABORTED').archive }
    await act(async () => root.render(render()))
    expect(container.querySelector('[aria-label="Evidence availability"]')).toBeNull()
    expect(container.textContent).toContain('Execution aborted')
  })

  it.each([
    ['collection_pending', 'Archive recovery queued'],
    ['cache_recovery_pending', 'Partial evidence recovery queued'],
    ['publication_pending', 'Archive publication pending'],
    ['exhausted', 'Automatic archive recovery ended'],
    ['unavailable', 'Saved archive unavailable'],
  ])('shows durable recovery state %s separately from historical failure', async (state, heading) => {
    mocks.polling.test = { ...buildTest('FAILED', false),
      archive_recovery: { state, recovery_attempts: 2, expected_sources: 3, verified_sources: 1 },
      archive_failure: { reason: 'archive_collection_unconfirmed', recorded_at: 'invalid' },
    }
    const render = () => <RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(render()))
    const notice = container.querySelector('[aria-label="Evidence availability"]')!
    expect(notice.querySelector('h2')?.textContent).toBe(heading)
    expect(notice.textContent).toContain('Sources verified during collection: 1 of 3')
    expect(notice.textContent).toContain('do not confirm that the files are still available')
    expect(notice.textContent).toContain('Recovery attempts recorded: 2')
    expect(notice.textContent).toContain('Earlier collection issue: Collection had not been confirmed')
    expect(notice.textContent).not.toContain('may still be in progress')
    expect(notice.textContent).toContain('does not restart collection')
    await act(async () => { notice.querySelector('button')!.click() })
    expect(mocks.polling.checkArchiveAgain).toHaveBeenCalledTimes(1)
    mocks.polling.test = { ...mocks.polling.test!, archive: buildTest('FAILED').archive }
    await act(async () => root.render(render()))
    expect(container.querySelector('[aria-label="Evidence availability"]')).toBeNull()
  })

  it('keeps unknown recovery metadata private and omits unknown source counts', async () => {
    const render = () => <RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    mocks.polling.test = { ...buildTest('FAILED', false), archive_recovery: { state: 'future_private_state' } }
    await act(async () => root.render(render()))
    expect(container.textContent).toContain('Archive publication progress is unknown')
    expect(container.textContent).not.toContain('future_private_state')
    mocks.polling.test = { ...mocks.polling.test!, archive_recovery: { state: 'publication_pending' } }
    await act(async () => root.render(render()))
    const notice = container.querySelector('[aria-label="Evidence availability"]')!
    expect(notice.textContent).toContain('Archive publication pending')
    expect(notice.textContent).not.toContain('Sources verified during collection')
    expect(notice.textContent).not.toContain('Recovery attempts recorded')
  })

  it('applies a dashboard transaction selection once without overriding later operator choices', async () => {
    mocks.archiveModel.archiveReport = { by_transaction: { Checkout: {transactions: 100, errors: 0, error_pct: 0, avg_response_ms: 10} } } as unknown as RunArchiveReport
    const render = () => <RunReportPage testId="run-1" initialPopulation="transaction" initialTransaction="Checkout" onOpenCommandCenter={vi.fn()} onNavigateReport={vi.fn()} />
    await act(async () => root.render(render()))
    expect(mocks.archiveModel.onSelectedArchiveActionChange).toHaveBeenCalledWith('Checkout')
    mocks.archiveModel.onSelectedArchiveActionChange.mockClear()
    await act(async () => root.render(render()))
    expect(mocks.archiveModel.onSelectedArchiveActionChange).not.toHaveBeenCalled()
  })
  it('does not label controller timing as archived evidence while the archive report is unavailable', async () => {
    mocks.polling.test = { ...buildTest('COMPLETE'), started_at: '2026-05-12T20:00:00Z', ended_at: '2026-05-12T20:05:00Z' }
    mocks.archiveModel.archiveReport = null
    mocks.archiveModel.archiveError = ''
    mocks.archiveModel.selectedArchiveGroup = ''
    mocks.lastArchiveScope = undefined
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.textContent).toContain('Lifecycle elapsed 5m')
    // Without the archive report the fact is unknown: omitted, not "Not recorded".
    expect(container.textContent).not.toContain('Archived evidence elapsed')
  })

  it('loads a legacy baseline link directly without paging through test catalog entries', async () => {
    mocks.polling.test = { ...buildTest('COMPLETE'), project_id: 'project', application_id: 'app', release_id: 'release' }
    mocks.api.getTest.mockResolvedValue({ ...buildTest('COMPLETE'), id: 'older', name: 'Older archived baseline' })
    mocks.api.getTestArchiveReport.mockResolvedValue({})
    await act(async () => root.render(<RunReportPage initialCompare="older" testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(mocks.api.listTests).not.toHaveBeenCalled()
    expect(mocks.api.getTest).toHaveBeenCalledWith('older')
    expect(container.querySelector('[aria-label="Compare bar"]')?.textContent).toContain('Compare with: Older archived baseline')
  })

  it('distinguishes an event retrieval error from an empty retained history and retries', async () => {
    mocks.polling.test = buildTest('FAILED', false)
    mocks.api.getTestManifest.mockRejectedValueOnce(new Error('Manifest service unavailable'))
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="setup" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.textContent).toContain('Manifest service unavailable')
    expect(container.textContent).not.toContain('No lifecycle event history was retained')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Retry records')!.click() })
    expect(container.textContent).not.toContain('Manifest service unavailable')
    expect(container.textContent).toContain('No lifecycle event history was retained')
  })

  it('keeps Setup & evidence selected when a missing archive becomes available', async () => {
    mocks.polling.test = buildTest('FAILED', false)
    const render = () => <RunReportPage testId="run-1" initialSection="setup" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(render()))
    mocks.polling.test = buildTest('FAILED', true)
    await act(async () => root.render(render()))
    expect(container.querySelector('.run-report-areas [aria-selected="true"]')?.textContent).toBe('Setup & evidence')
    expect(container.textContent).not.toContain('Saved archive unavailable')
    expect(container.querySelector('.run-report-title')?.textContent).toBe('Checkout Run')
  })

  it('includes Setup & evidence in keyboard navigation without navigating away', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await act(async () => container.querySelector('#result-tab-verdict')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true })))
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'setup' }))
    expect(document.activeElement?.id).toBe('result-tab-setup')
    await act(async () => document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true })))
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'verdict' }))
    expect(onOpenCommandCenter).not.toHaveBeenCalled()
  })

  it('offers the Browser area only for runs with browser evidence (BI-4)', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('#result-tab-browser')).toBeNull()
    // A run that pinned a browser policy offers it even without browser evidence.
    mocks.archiveModel.archiveReport = { manifest: { provenance: { policy_pins: [{ kind: 'telemetry_policy', id: 't' }] } }, overview: {} } as unknown as RunArchiveReport
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('#result-tab-browser')).toBeNull()
    // A journey policy, which any protocol may pin, is not a reason for one.
    mocks.archiveModel.archiveReport = { manifest: { provenance: { policy_pins: [{ kind: 'journey_policy', id: 'j' }] } }, overview: {} } as unknown as RunArchiveReport
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('#result-tab-browser')).toBeNull()
    // A Browser link to such a run falls back to Verdict, a selected tab.
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="browser" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Verdict')
    mocks.archiveModel.archiveReport = { manifest: { provenance: { policy_pins: [{ kind: 'browser_policy', id: 'p' }] } }, overview: {} } as unknown as RunArchiveReport
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('#result-tab-browser')).not.toBeNull()
    mocks.archiveModel.archiveReport = null
    mocks.polling.test = { ...buildTest('COMPLETE'), groups: [{ name: 'Shop', script_id: 's', script_name: 'Shop', protocol: 'browser', vusers: 1 }] }
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="browser" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Browser')
    expect(container.querySelector('[data-testid="browser-intelligence"]')).not.toBeNull()
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Open root-cause analysis')!.click() })
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'time' }))
  })

  it('offers the Device area only for runs with a device session or an Appium group (MP4.2)', async () => {
    const render = async (section: string) => act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection={section as never} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { overview: {} } as unknown as RunArchiveReport
    await render('verdict')
    expect(container.querySelector('#result-tab-device')).toBeNull()
    // A Device link to a run without one falls back to Verdict.
    await render('device')
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Verdict')
    expect(container.querySelector('[data-testid="device-experience"]')).toBeNull()
    // A report with a device session offers it and loads the area on demand.
    mocks.archiveModel.archiveReport = { overview: {}, device_sessions: [{ group: 'Mobile', vuser_id: 1, provider: 'local', device_label: 'Pixel 8 · Android 15 · a1b2c3' }] } as unknown as RunArchiveReport
    await render('verdict')
    expect(container.querySelector('#result-tab-device')).not.toBeNull()
    await render('device')
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Device')
    await act(async () => { await vi.dynamicImportSettled() })
    expect(container.querySelector('[data-testid="device-experience"]')?.textContent).toBe('1 device sessions')
    // An Appium group whose device never opened a session still gets the area (its lane says why).
    mocks.archiveModel.archiveReport = { overview: {} } as unknown as RunArchiveReport
    mocks.polling.test = { ...buildTest('COMPLETE'), groups: [{ name: 'Mobile', script_id: 's', script_name: 'Mobile', protocol: 'appium', vusers: 1 }] }
    await render('verdict')
    expect(container.querySelector('#result-tab-device')).not.toBeNull()
    // The archived report could not be read: the area says so instead of rendering nothing.
    mocks.archiveModel.archiveReport = null
    mocks.archiveModel.archiveError = 'The archive could not be read.'
    await render('device')
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Device')
    expect(container.querySelector('[data-testid="device-experience"]')).toBeNull()
    expect(container.textContent).toContain('Device lanes read the run’s archived report, which is not available.')
  })

  it('restores the requested report section when navigation changes', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const render = (section: 'time' | 'setup') => <NavigationGuardProvider><RunReportPage testId="run-1" initialSection={section} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>
    await act(async () => { root.render(render('time')) })
    expect(container.querySelector('.run-report-areas [role="tab"][aria-selected="true"]')?.textContent).toBe('Where time goes')
    await act(async () => { root.render(render('setup')) })
    expect(container.querySelector('.run-report-areas [role="tab"][aria-selected="true"]')?.textContent).toBe('Setup & evidence')
    // The population selector drives analysis sections only.
    expect(container.querySelector('[aria-label="Analysis context"]')).toBeNull()
  })

  it('keeps the current section until guarded navigation commits', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const render = (section: 'verdict' | 'setup') => <NavigationGuardProvider><RunReportPage testId="run-1" initialSection={section} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>
    await act(async () => { root.render(render('verdict')) })
    await act(async () => { (container.querySelector('#result-tab-setup') as HTMLButtonElement).click() })
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'setup' }))
    // A canceled guard leaves the route prop unchanged.
    expect(container.querySelector('.run-report-areas [role="tab"][aria-selected="true"]')?.textContent).toBe('Verdict')
    await act(async () => { root.render(render('setup')) })
    expect(container.querySelector('.run-report-areas [role="tab"][aria-selected="true"]')?.textContent).toBe('Setup & evidence')
    // The population selector drives analysis sections only.
    expect(container.querySelector('[aria-label="Analysis context"]')).toBeNull()
  })

  it('bounces live runs to the command center', async () => {
    mocks.polling.test = buildTest('RUNNING')

    await act(async () => {
      root.render(
        <RunReportPage
          testId="run-1"
          onOpenCommandCenter={onOpenCommandCenter}

          onNavigateReport={onNavigateReport}
        />,
      )
    })

    expect(onOpenCommandCenter).toHaveBeenCalledWith('run-1')
  })

  it('shows an archive empty state for completed runs without archives', async () => {
    mocks.polling.test = buildTest('COMPLETE', false)

    await act(async () => {
      root.render(
        <RunReportPage
          testId="run-1"
          onOpenCommandCenter={onOpenCommandCenter}

          onNavigateReport={onNavigateReport}
        />,
      )
    })

    expect(container.textContent).toContain('Saved archive unavailable')
    expect(onOpenCommandCenter).not.toHaveBeenCalled()
  })

  it('shows the baseline on the Compare bar and opens Details, Settings, or clears it', async () => {
    const current = { ...buildTest('COMPLETE'), comparison_baseline: { source_test_id: 'baseline-1', source_test_name: 'Baseline' } }
    const baseline = { ...buildTest('COMPLETE'), id: 'baseline-1', name: 'Baseline' }
    mocks.polling.test = current
    mocks.archiveModel.archiveReport = {} as RunArchiveReport
    mocks.api.getTest.mockImplementation(async (id: string) => id === 'baseline-1' ? baseline : current)
    mocks.api.getTestArchiveReport.mockResolvedValue({})
    mocks.api.getTestArchiveAnalysis.mockResolvedValue({ nodes: [], edges: [], stats: {} })

    await act(async () => {
      root.render(<RunReportPage
        testId="run-1"
        initialCompare="baseline-1"
        onOpenCommandCenter={onOpenCommandCenter}
        onNavigateReport={onNavigateReport}
      />)
    })
    await flush()

    const bar = container.querySelector<HTMLElement>('[aria-label="Compare bar"]')!
    expect(bar.textContent).toContain('Compare with: Baseline')
    // With a baseline the Baseline comparison tab is offered.
    expect(container.querySelector('#result-tab-comparison')).not.toBeNull()

    await act(async () => buttonByText(bar, 'Details')?.click())
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'comparison', compare: 'baseline-1' }))

    // Settings opens a drawer holding the comparison's load alignment, thresholds and mappings.
    await act(async () => buttonByText(bar, 'Settings')?.click())
    await flush()
    const drawer = document.querySelector('[role="dialog"]')
    expect(drawer?.textContent).toContain('Comparison settings')
    expect(drawer?.textContent).toContain('Load tolerance %')

    await act(async () => buttonByText(bar, 'Clear')?.click())
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ compare: undefined }))
    expect(container.querySelector('[aria-label="Compare bar"]')?.textContent).toContain('Compare with: none')
  })

  it('disables verdict saving when report annotations cannot be loaded', async () => {
    runProjectAccess.manageTests = true
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      verdict: { status: 'Pass', failed: false, conditional: false, explanation: 'Automated verdict' },
    } as RunArchiveReport
    mocks.api.getTestReportAnnotations.mockRejectedValue(new Error('annotations unavailable'))

    await act(async () => {
      root.render(<RunReportPage
        testId="run-1"
        onOpenCommandCenter={onOpenCommandCenter}
            canPublishConfluence
        onNavigateReport={onNavigateReport}
      />)
    })
    await flush()
    await openReview(container)

    expect(buttonByText(document.body, 'Save verdict')?.disabled).toBe(true)
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('annotations unavailable')
    expect(mocks.api.saveTestReportVerdict).not.toHaveBeenCalled()
  })

  it('preserves a verdict draft across a slow annotation load and guards lens changes', async () => {
    runProjectAccess.manageTests = true
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      verdict: { status: 'Pass', failed: false, conditional: false, explanation: 'Automated verdict' },
    } as RunArchiveReport
    let resolveAnnotations: ((value: Awaited<ReturnType<typeof mocks.api.getTestReportAnnotations>>) => void) | undefined
    const pendingAnnotations = new Promise<Awaited<ReturnType<typeof mocks.api.getTestReportAnnotations>>>(resolve => {
      resolveAnnotations = resolve
    })
    mocks.api.getTestReportAnnotations
      .mockReturnValueOnce(pendingAnnotations)
      .mockResolvedValue({
        annotations: {
          test_id: 'run-1',
          profile: 'engineer',
          title: '',
          prepared_by: '',
          executive_narrative: '',
          section_comments: {},
          verdict_override: 'Conditional Pass',
          verdict_explanation: 'Engineer annotation',
          findings: [],
          updated_at: '',
          updated_by: '',
        },
        sections: [],
      })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RunReportPage
            testId="run-1"
            onOpenCommandCenter={onOpenCommandCenter}
            canPublishConfluence
            onNavigateReport={onNavigateReport}
          />
        </NavigationGuardProvider>,
      )
    })
    await flush()
    await openReview(container)

    const explanation = document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')
    expect(explanation?.value).toBe('')
    await changeTextarea(explanation, 'Analyst draft')
    await act(async () => {
      resolveAnnotations?.({
        annotations: {
          test_id: 'run-1',
          profile: 'executive',
          title: '',
          prepared_by: '',
          executive_narrative: '',
          section_comments: {},
          verdict_override: 'Fail',
          verdict_explanation: 'Server response',
          findings: [],
          updated_at: '',
          updated_by: '',
        },
        sections: [],
      })
    })
    await flush()
    expect(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('Analyst draft')

    await act(async () => buttonByText(container, 'Export report')?.click())
    await act(async () => {
      buttonByText(document.body, 'Engineer lens')?.click()
    })
    expect(document.body.textContent).toContain('Unsaved changes')
    expect(document.body.querySelector('[data-testid="lens"]')?.textContent).toContain('executive')

    await act(async () => {
      buttonByText(document.body, 'Discard changes')?.click()
    })
    await flush()
    expect(document.body.querySelector('[data-testid="lens"]')?.textContent).toContain('engineer')
    expect(onNavigateReport).toHaveBeenCalledWith({ lens: 'engineer', compare: undefined, section: 'verdict' })
  })

  it('does not apply an old-lens verdict save after the report lens changes', async () => {
    runProjectAccess.manageTests = true
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      verdict: { status: 'Pass', failed: false, conditional: false, explanation: 'Automated verdict' },
    } as RunArchiveReport
    mocks.api.getTestReportAnnotations.mockImplementation(async (_testID: string, lens: string) => ({
      annotations: {
        test_id: 'run-1',
        profile: lens,
        title: '',
        prepared_by: '',
        executive_narrative: '',
        section_comments: {},
        verdict_override: lens === 'engineer' ? 'Conditional Pass' : 'Pass',
        verdict_explanation: lens === 'engineer' ? 'Engineer annotation' : 'Executive annotation',
        findings: [],
        updated_at: '',
        updated_by: '',
      },
      sections: [],
    }))
    let resolveSave: ((value: Awaited<ReturnType<typeof mocks.api.saveTestReportVerdict>>) => void) | undefined
    mocks.api.saveTestReportVerdict.mockReturnValue(new Promise(resolve => { resolveSave = resolve }))
    const render = (initialLens: 'executive' | 'engineer') => (
      <NavigationGuardProvider>
        <RunReportPage
          testId="run-1"
          initialLens={initialLens}
          onOpenCommandCenter={onOpenCommandCenter}
            canPublishConfluence
          onNavigateReport={onNavigateReport}
        />
      </NavigationGuardProvider>
    )

    await act(async () => root.render(render('executive')))
    await flush()
    await openReview(container)
    await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Saving executive draft')
    await act(async () => buttonByText(document.body, 'Save verdict')?.click())
    await act(async () => root.render(render('engineer')))
    await flush()
    await act(async () => buttonByText(container, 'Export report')?.click())
    expect(document.body.querySelector('[data-testid="lens"]')?.textContent).toContain('engineer')
    expect(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('Engineer annotation')

    await act(async () => {
      resolveSave?.({
        annotations: {
          test_id: 'run-1',
          profile: 'executive',
          title: '',
          prepared_by: '',
          executive_narrative: '',
          section_comments: {},
          verdict_override: 'Fail',
          verdict_explanation: 'Old executive save',
          findings: [],
          updated_at: '',
          updated_by: '',
        },
        sections: [],
      })
    })
    await flush()

    expect(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('Engineer annotation')
  })

  it('reuses an in-flight verdict save when guarded navigation saves the same draft', async () => {
    runProjectAccess.manageTests = true
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      verdict: { status: 'Pass', failed: false, conditional: false, explanation: 'Automated verdict' },
    } as RunArchiveReport
    let resolveSave: ((value: Awaited<ReturnType<typeof mocks.api.saveTestReportVerdict>>) => void) | undefined
    mocks.api.saveTestReportVerdict.mockReturnValue(new Promise(resolve => { resolveSave = resolve }))

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RunReportPage
            testId="run-1"
            onOpenCommandCenter={onOpenCommandCenter}
            canPublishConfluence
            onNavigateReport={onNavigateReport}
          />
        </NavigationGuardProvider>,
      )
    })
    await flush()
    await openReview(container)
    await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'One durable draft')
    await act(async () => buttonByText(document.body, 'Save verdict')?.click())

    expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
    expect(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.disabled).toBe(true)

    await act(async () => buttonByText(container, 'Export report')?.click())
    await act(async () => buttonByText(document.body, 'Engineer lens')?.click())
    expect(document.body.textContent).toContain('Unsaved changes')
    await act(async () => buttonByText(document.body, 'Save changes')?.click())
    expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledTimes(1)

    await act(async () => {
      resolveSave?.({
        annotations: {
          test_id: 'run-1',
          profile: 'executive',
          title: '',
          prepared_by: '',
          executive_narrative: '',
          section_comments: {},
          verdict_override: 'Pass',
          verdict_explanation: 'One durable draft',
          findings: [],
          updated_at: '2026-08-03T10:00:00Z',
          updated_by: 'analyst',
        },
        sections: [],
      })
    })
    await flush()

    expect(onNavigateReport).toHaveBeenCalledWith({ lens: 'engineer', compare: undefined, section: 'verdict' })
  })

  it('saves the verdict alone, keeping the commentary the page shows and its revision', async () => {
    runProjectAccess.manageTests = true
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      verdict: { status: 'Pass', failed: false, conditional: false, explanation: 'Automated verdict' },
    } as RunArchiveReport
    mocks.api.getTestReportAnnotations.mockResolvedValue({
      annotations: {
        test_id: 'run-1', profile: 'executive', title: 'Generated title', prepared_by: '', executive_narrative: 'Generated narrative',
        section_comments: { decision: 'Generated decision' }, verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'rev-1', updated_by: '', verdict_updated_at: 'verdict-rev-1',
      },
      sections: [],
    })
    // The verdict-only response carries the commentary as stored: empty, generated text unseeded.
    mocks.api.saveTestReportVerdict.mockResolvedValue({
      annotations: {
        test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: '',
        section_comments: {}, verdict_override: 'Fail', verdict_explanation: 'Analyst verdict', findings: [], updated_at: 'rev-1', updated_by: '',
        verdict_updated_at: 'verdict-rev-2', verdict_updated_by: 'analyst', verdict_profile: 'executive',
      },
      sections: [],
    })

    await act(async () => {
      root.render(
        <RunReportPage
          testId="run-1"
          onOpenCommandCenter={onOpenCommandCenter}
            canPublishConfluence
          onNavigateReport={onNavigateReport}
        />,
      )
    })
    await flush()
    await openReview(container)
    await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Analyst verdict')
    await act(async () => buttonByText(document.body, 'Save verdict')?.click())
    await flush()

    // One request, carrying the verdict and nothing of the commentary.
    expect(mocks.api.saveTestReportAnnotations).not.toHaveBeenCalled()
    expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
    expect(mocks.api.saveTestReportVerdict.mock.calls[0][2]).toEqual({
      verdict_override: '',
      verdict_explanation: 'Analyst verdict',
      expected_verdict_updated_at: 'verdict-rev-1',
    })
    // The page keeps the commentary it showed, not the response's stored (empty) fields.
    expect(document.body.textContent).toContain('Generated narrative')
    expect(document.body.textContent).not.toContain('No commentary yet.')
    // The next save expects the verdict revision just saved.
    await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Analyst verdict, revised')
    await act(async () => buttonByText(document.body, 'Save verdict')?.click())
    await flush()
    expect(mocks.api.saveTestReportVerdict.mock.calls[1][2]).toMatchObject({ expected_verdict_updated_at: 'verdict-rev-2' })
  })

  it('lists timeline annotations in Review & sign-off without double-nested disclosures and keeps Raw evidence downloads always open on Setup', async () => {
    runProjectAccess.manageTests = true
    const prevHasArchive = mocks.archiveModel.hasArchive
    mocks.archiveModel.hasArchive = true
    try {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = {
        manifest: {},
        overview: { peak_active_vusers: 10 },
        summary_timeline: [{ timestamp: '2026-10-01T00:00:00Z', active_vusers: 10, tps: 5, p95_ms: 20, error_pct: 0, total_transactions: 5, total_errors: 0 }],
      } as RunArchiveReport

      await act(async () => {
        root.render(
          <RunReportPage
            testId="run-1"
            initialSection="verdict"
            canPublishConfluence
            onOpenCommandCenter={onOpenCommandCenter}
            onNavigateReport={onNavigateReport}
          />,
        )
      })
      await flush()

      expect(container.textContent).not.toContain('Run timeline annotations')
      await openReview(container)
      const annotationDetails = Array.from(document.body.querySelectorAll('[role="dialog"] details.run-report-disclosure')).filter(node =>
        node.textContent?.includes('Run timeline annotations'),
      )
      expect(annotationDetails).toHaveLength(1)
      expect(annotationDetails[0].querySelector('details')).toBeNull()
      await act(async () => buttonByText(document.body.querySelector('[role="dialog"]')!, 'Close')!.click())

      await act(async () => {
        root.render(
          <RunReportPage
            testId="run-1"
            initialSection="setup" initialFocus="telemetry"
            onOpenCommandCenter={onOpenCommandCenter}
            onNavigateReport={onNavigateReport}
          />,
        )
      })
      await flush()

      const rawDownloadsHeading = Array.from(container.querySelectorAll('h2')).find(h => h.textContent === 'Raw evidence downloads')
      expect(rawDownloadsHeading).toBeTruthy()
      expect(rawDownloadsHeading?.closest('details')).toBeNull()
      expect(container.textContent).toContain('Download evidence bundle')
      const archivedIntervalsSummary = Array.from(container.querySelectorAll('details.run-report-disclosure > summary')).find(s =>
        s.textContent?.includes('Archived intervals'),
      )
      expect(archivedIntervalsSummary?.textContent).toContain('1 intervals')
    } finally {
      mocks.archiveModel.hasArchive = prevHasArchive
    }
  })

  it('orders Execution path analysis above Browser evidence on non-browser runs, omits browser CWV disclaimers, and inspects clicked graph nodes in Details', async () => {
    const prevHasArchive = mocks.archiveModel.hasArchive
    const prevAnalysis = mocks.archiveModel.archiveAnalysis
    const prevAnalysisError = mocks.archiveModel.archiveAnalysisError
    const prevOnGroup = mocks.archiveModel.onSelectedArchiveGroupChange
    const prevOnAction = mocks.archiveModel.onSelectedArchiveActionChange
    const onGroupSpy = vi.fn()
    const onActionSpy = vi.fn()
    mocks.archiveModel.onSelectedArchiveGroupChange = onGroupSpy
    mocks.archiveModel.onSelectedArchiveActionChange = onActionSpy
    mocks.archiveModel.hasArchive = true
    mocks.archiveModel.archiveAnalysisError = 'analysis endpoint unavailable'
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      manifest: {},
      overview: { peak_active_vusers: 10 },
      metric_populations: {
        transaction: { transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140 },
        action: { transactions: 0, errors: 0, error_pct: 0, avg_response_ms: 0 },
      },
      by_action: {},
      iterations: { schema: 'apexload.iteration_index.v1', iterations_total: 1, identities: 1, identity_quality: { lifetime: 1, legacy: 0, none_rows: 0 }, span: { samples: 1, p50_ms: 1, p95_ms: 1, max_ms: 1 }, truncated: false, representatives: [] },
    } as unknown as RunArchiveReport
    mocks.archiveModel.archiveAnalysis = {
      schema_version: '1',
      test_id: 'run-1',
      baseline_id: '',
      filters: { population: 'transaction' },
      graph: {
        nodes: [
          { id: 'act-1', kind: 'action', label: 'CreateOrder_POST', runs: [{ run_id: 'run-1', transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140, p95_ms: 210 }] },
          { id: 'dep-1', kind: 'dependency', label: 'soap:orders.example:443#CreateOrder_POST', runs: [{ run_id: 'run-1', transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140, p95_ms: 210 }] },
          { id: 'grp-1', kind: 'group', label: 'CheckoutGroup', runs: [{ run_id: 'run-1', transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140, p95_ms: 210 }] },
          { id: 'src-1', kind: 'source_transaction', label: 'CreateOrder', runs: [{ run_id: 'run-1', transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140, p95_ms: 210 }] },
        ],
        edges: [
          { id: 'edge-1', kind: 'action_dependency', from: 'act-1', to: 'dep-1', runs: [{ run_id: 'run-1', transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140, p95_ms: 210 }] },
          { id: 'edge-src', kind: 'source_transaction_action', from: 'src-1', to: 'act-1', runs: [{ run_id: 'run-1', transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140, p95_ms: 210 }] },
          { id: 'edge-grp', kind: 'group_action', from: 'grp-1', to: 'act-1', runs: [{ run_id: 'run-1', transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140, p95_ms: 210 }] },
        ],
      },
      transactions: [],
      count: 0,
      total: 0,
      limit: 50,
      offset: 0,
    }
    try {
      await act(async () => {
        root.render(
          <RunReportPage
            testId="run-1"
            initialSection="time"
            onOpenCommandCenter={onOpenCommandCenter}
            onNavigateReport={onNavigateReport}
          />,
        )
      })
      await flush()

      expect(container.querySelector('[data-testid="diagnostics-network"]')?.textContent).not.toContain('analysis endpoint unavailable')

      expect(container.textContent).toContain('No browser VUsers')
      expect(container.textContent).not.toContain('Browser document lifecycle evidence')

      const pathHeading = Array.from(container.querySelectorAll('details.run-report-disclosure > summary')).find(s => s.textContent?.includes('Execution path analysis'))
      const browserSummary = Array.from(container.querySelectorAll('details.run-report-disclosure > summary')).find(s => s.textContent?.includes('Browser evidence'))
      expect(pathHeading && browserSummary).toBeTruthy()
      expect(pathHeading!.compareDocumentPosition(browserSummary!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

      // Clicking an SVG element inside [data-help-topic] updates the help topic cleanly.
      const pathHost = container.querySelector('[data-help-topic="execution-path-analysis"]')!
      const svgChild = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
      pathHost.appendChild(svgChild)
      await act(async () => { svgChild.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await openRail(container)
      const helpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('aside button[role="tab"]')).find(b => b.textContent?.includes('Contextual help'))
      await act(async () => { helpTab?.click() })
      expect(container.querySelector('aside')?.textContent).toContain('Execution topology')

      const nodeButtons = container.querySelectorAll<HTMLButtonElement>('[data-testid="archive-analysis-nodes"] tbody .archive-analysis-row-select-btn')
      await act(async () => { nodeButtons[0]?.click() })
      const railCard = container.querySelector('[data-testid="run-report-rail-analysis"]')
      expect(railCard?.textContent).toContain('Execution path node')
      expect(railCard?.textContent).toContain('CreateOrder_POST')
      expect(railCard?.textContent).toContain('210 ms')
      expect(railCard?.textContent).toContain('3 links')
      expect(railCard?.querySelector('.run-report-rail-link-btn')).toBeTruthy()

      await act(async () => { nodeButtons[1]?.click() })
      const depRailCard = container.querySelector('[data-testid="run-report-rail-analysis"]')
      expect(depRailCard?.textContent).toContain('soap:orders.example:443#CreateOrder_POST')
      expect(depRailCard?.textContent).toContain('1 link')
      expect(depRailCard?.querySelector('.run-report-rail-link-btn')?.textContent).toContain('From: CreateOrder_POST')
      expect(buttonByText(depRailCard as HTMLElement, 'Filter exemplars')).toBeTruthy()
      const inspectDepEventsBtn = buttonByText(depRailCard as HTMLElement, 'Inspect events')!
      expect(inspectDepEventsBtn).toBeTruthy()

      // Transaction-population node preserves 'transaction' population and does not switch into an empty action population.
      onNavigateReport.mockClear()
      await act(async () => { inspectDepEventsBtn.click() })
      expect(onActionSpy).toHaveBeenCalledWith('CreateOrder_POST')
      expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'time', population: 'transaction' }))

      const edgeButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="archive-analysis-edges"] tbody .archive-analysis-row-select-btn'))
      const groupEdgeBtn = edgeButtons.find(btn => btn.getAttribute('aria-label')?.startsWith('Group to action:'))!
      await act(async () => { groupEdgeBtn.click() })
      const edgeRailCard = container.querySelector('[data-testid="run-report-rail-analysis"]')!
      const inspectEdgeEventsBtn = buttonByText(edgeRailCard as HTMLElement, 'Inspect events')!
      await act(async () => { inspectEdgeEventsBtn.click() })
      expect(onGroupSpy).toHaveBeenCalledWith('CheckoutGroup')
      expect(onActionSpy).toHaveBeenCalledWith('CreateOrder_POST')

      const refreshedNodes = container.querySelectorAll<HTMLButtonElement>('[data-testid="archive-analysis-nodes"] tbody .archive-analysis-row-select-btn')
      await act(async () => { refreshedNodes[2]?.click() })
      const grpRailCard = container.querySelector('[data-testid="run-report-rail-analysis"]')!
      const inspectGroupBtn = buttonByText(grpRailCard as HTMLElement, 'Inspect group events')!
      expect(inspectGroupBtn).toBeTruthy()
      await act(async () => { inspectGroupBtn.click() })
      expect(onGroupSpy).toHaveBeenCalledWith('CheckoutGroup')
      expect(onActionSpy).toHaveBeenCalledWith('')
    } finally {
      mocks.archiveModel.hasArchive = prevHasArchive
      mocks.archiveModel.archiveAnalysis = prevAnalysis
      mocks.archiveModel.archiveAnalysisError = prevAnalysisError
      mocks.archiveModel.onSelectedArchiveGroupChange = prevOnGroup
      mocks.archiveModel.onSelectedArchiveActionChange = prevOnAction
    }
  })

  describe('sections and the Compare bar', () => {
    const sectionReport = () => ({
      manifest: {}, overview: { errors: 7 }, by_action: {},
      metric_populations: { action: { transactions: 10, errors: 7 }, transaction: { transactions: 5, errors: 3 } },
      error_patterns: [{ signature: 'HTTP 500', count: 3 }],
      iterations: { schema: 'apexload.iteration_index.v1', iterations_total: 1, identities: 1, identity_quality: { lifetime: 1, legacy: 0, none_rows: 0 }, span: { samples: 1, p50_ms: 1, p95_ms: 1, max_ms: 1 }, truncated: false, representatives: [] },
      sla_rows: { Checkout: { name: 'Checkout', volume: 5, p95_ms: 900, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Fail', result_kind: 'fail', limit_pct: 112.5 } },
      scalability: { points: [2, 4, 6, 8].map((vusers, index) => ({ stage_index: index, vusers, throughput: vusers * 1.5, p95_ms: 400 + index * 100, p95_group: 'g1' })), throughput_basis: 'script_transactions', sla_ms: 800 },
      soap_payload_timeline: [0, 1, 2].map(minute => ({ timestamp: new Date(Date.UTC(2026, 4, 12, 20, minute)).toISOString(), samples: 10, avg_request_payload_kb: 1.7 + minute, avg_response_payload_kb: 1.01 + minute, avg_envelope_overhead_kb: 0.4 })),
      by_soap_fault_code: { 'soap:Server': 2 },
      by_soap_fault_category: { server: 2 },
      elk_samples: [{ id: 'elk-1', timestamp: '2026-05-12T20:01:00Z', level: 'error', message: 'upstream timeout' }],
      ...timeAnatomyFixture,
    }) as unknown as RunArchiveReport
    const sections = ['verdict', 'performance', 'time', 'errors', 'infrastructure', 'setup'] as const
    // Each card's marker, and the one section it belongs to.
    const homes: Record<string, typeof sections[number]> = {
      '[data-testid="outcome"]': 'verdict',
      '[aria-label="Results by group and transaction"]': 'verdict',
      '[data-help-topic="sla-margin"]': 'verdict',
      '[data-testid="kpis"]': 'performance',
      '[data-timeline="performance"]': 'performance',
      '[data-report-focus="scalability"]': 'performance',
      '[data-testid="scoreboard"]': 'performance',
      '[data-report-focus="load-impact"]': 'performance',
      '[data-report-focus="time-anatomy"]': 'time',
      'section[data-report-focus="time-anatomy"]': 'time',
      '[data-report-focus="connection-reuse"] section': 'time',
      '[data-help-topic="payload"] figcaption': 'time',
      '[data-report-focus="iteration-replay"]': 'time',
      '[data-testid="diagnostics-network"]': 'time',
      'section[aria-label="Events"]': 'time',
      '[data-testid="business-key-lookup"]': 'time',
      '[data-report-focus="error-patterns"]': 'errors',
      '[data-timeline="errors"]': 'errors',
      '[data-testid="diagnostics-generators"]': 'infrastructure',
      '[data-timeline="infrastructure"]': 'infrastructure',
      '[data-report-focus="monitor-evidence"]': 'infrastructure',
      '[data-report-focus="telemetry"], [aria-label="Setup and evidence views"]': 'setup',
    }

    it('renders each card in exactly one section', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      mocks.api.getTestArchiveIterationWaterfall.mockReturnValue(new Promise(() => {}))
      const found: Record<string, string[]> = Object.fromEntries(Object.keys(homes).map(selector => [selector, []]))
      for (const section of sections) {
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection={section} initialFocus={section === 'setup' ? 'telemetry' : undefined} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        const panel = container.querySelector('[role="tabpanel"]')!
        expect(panel.id).toBe(`result-panel-${section}`)
        for (const selector of Object.keys(homes)) if (panel.querySelector(selector)) found[selector].push(section)
      }
      for (const [selector, home] of Object.entries(homes)) expect(found[selector], selector).toEqual([home])
    })

    it('moves SOAP faults to Errors and draws the SOAP payload instead of tabling it', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.hasArchive = true
      mocks.archiveModel.archiveReport = sectionReport()
      const texts: Record<string, string> = {}
      for (const section of sections) {
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection={section} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        texts[section] = container.querySelector('[role="tabpanel"]')!.textContent || ''
      }
      expect(sections.filter(section => texts[section].includes('SOAP fault summary'))).toEqual(['errors'])
      expect(sections.filter(section => texts[section].includes('SOAP payload trend'))).toEqual([])
      expect(sections.filter(section => texts[section].includes('Message size'))).toEqual(['time'])
      // Monitor evidence is the Infrastructure section's, not Setup's.
      expect(sections.filter(section => texts[section].includes('Monitor and observability evidence'))).toEqual(['infrastructure'])
    })

    it('reduces Errors to one line when nothing broke, and shows the chart and patterns once when something did', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.hasArchive = true
      mocks.archiveModel.archiveReport = {
        manifest: {}, overview: { errors: 0 }, by_action: {},
        metric_populations: { action: { transactions: 31972, errors: 0 }, transaction: { transactions: 31963, errors: 0 } },
      } as unknown as RunArchiveReport
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="errors" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      const panel = () => container.querySelector<HTMLElement>('[role="tabpanel"]')!
      expect(panel().querySelector('[data-testid="errors-none"]')?.textContent).toBe(`No errors in ${(31972).toLocaleString()} requests and ${(31963).toLocaleString()} transactions.`)
      expect(panel().querySelector('[data-timeline="errors"]')).toBeNull()
      expect(panel().querySelector('[data-report-focus="error-patterns"]')).toBeNull()
      expect(panel().querySelector('table')).toBeNull()
      expect(container.querySelector('#result-tab-errors .run-report-tab-count')?.textContent).toBe('0')
      // Errors in the request population alone make the section present.
      mocks.archiveModel.archiveReport = {
        manifest: {}, overview: { errors: 2 }, by_action: {},
        metric_populations: { action: { transactions: 10, errors: 2 }, transaction: { transactions: 5, errors: 0 } },
        error_patterns: [{ signature: 'HTTP 500', count: 2, sample: 'HTTP 500 from /checkout' }],
      } as unknown as RunArchiveReport
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="errors" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(panel().querySelector('[data-testid="errors-none"]')).toBeNull()
      expect(panel().querySelectorAll('[data-timeline="errors"]')).toHaveLength(1)
      expect(panel().querySelectorAll('[data-report-focus="error-patterns"]')).toHaveLength(1)
      expect(panel().textContent).toContain('HTTP 500 from /checkout')
    })

    it('says the system under test was not observed only when the run has no monitor evidence', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.hasArchive = true
      const base = { manifest: {}, overview: {}, by_action: {}, metric_populations: { action: { transactions: 10, errors: 0 } } }
      mocks.archiveModel.archiveReport = base as unknown as RunArchiveReport
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="infrastructure" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const sut = () => container.querySelector<HTMLElement>('[role="tabpanel"] [data-report-focus="monitor-evidence"]')!
      expect(sut().textContent).toContain('No server-side monitoring was attached. Server resources were not observed in this run.')
      expect(sut().querySelector('a')?.getAttribute('href')).toContain('#/monitoring')
      mocks.archiveModel.archiveReport = { ...base, elk_samples: [{ id: 'elk-1', timestamp: '2026-05-12T20:01:00Z', level: 'error', message: 'upstream timeout' }] } as unknown as RunArchiveReport
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="infrastructure" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(sut().textContent).not.toContain('No server-side monitoring was attached')
      expect(sut().textContent).toContain('upstream timeout')
      // An observing evidence tier counts too, as it does for the server's insight;
      // the band draws none of it, so it says where the data is.
      mocks.archiveModel.archiveReport = { ...base, evidence_tiers: [{ tier: 'external_metrics', label: 'External metrics', status: 'present', count: 3 }] } as unknown as RunArchiveReport
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="infrastructure" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(sut().textContent).not.toContain('No server-side monitoring was attached')
      expect(sut().querySelector('[data-testid="sut-evidence-elsewhere"]')?.textContent).toContain('External metrics: 3')
      // A configured source that returned no data is not an observation, and says so.
      mocks.archiveModel.archiveReport = { ...base, manifest: { monitor_coverage: [{ job_id: 'j', source_id: 'prom', state: 'failed' }] }, evidence_tiers: [{ tier: 'monitor_points', label: 'Monitoring Metrics', status: 'missing', count: 0 }] } as unknown as RunArchiveReport
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="infrastructure" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(sut().textContent).toContain('Server-side monitoring was configured but returned no data.')
      expect(sut().textContent).not.toContain('Server-side monitoring captured over the run window.')
      // Nothing is asserted before the report is in.
      mocks.archiveModel.archiveReport = null
      mocks.archiveModel.archiveError = 'boom'
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="infrastructure" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(sut().textContent).not.toContain('not observed')
    })

    it('opens on the worst-failing script transaction, never an automatic request row', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      const stats = (transactions: number, origin: string) => ({ transactions, errors: 0, p95_ms: 500, origin })
      mocks.archiveModel.archiveReport = {
        manifest: {}, overview: {}, by_action: {},
        metric_populations: { action: { transactions: 30 }, transaction: { transactions: 40, script_only: { transactions: 20 } } },
        by_transaction: { Busy_Pass: stats(15, 'script'), Slow_Fail: stats(5, 'script'), Busy_POST_https_host: stats(20, 'auto_request') },
        sla_rows: { Busy_Pass: { name: 'Busy_Pass', volume: 15, p95_ms: 500, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass', limit_pct: 60 }, Slow_Fail: { name: 'Slow_Fail', volume: 5, p95_ms: 900, has_sla: true, error_pct: 0, result: 'Fail', result_kind: 'fail', limit_pct: 112 } },
      } as unknown as RunArchiveReport
      mocks.archiveModel.selectedArchiveAction = 'Busy_POST_https_host'
      try {
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" initialPopulation="transaction" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        expect(mocks.archiveModel.onSelectedArchiveActionChange).toHaveBeenCalledWith('Slow_Fail')
      } finally {
        mocks.archiveModel.selectedArchiveAction = ''
      }
    })

    it('never replaces a transaction the reader chose when the page switches into transactions', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      const stats = (transactions: number, origin: string) => ({ transactions, errors: 0, p95_ms: 500, origin })
      mocks.archiveModel.archiveReport = {
        manifest: {}, overview: {}, by_action: {}, by_request: { 'GET /': stats(30, 'script') },
        metric_populations: { action: { transactions: 30 }, transaction: { transactions: 40, script_only: { transactions: 20 } } },
        by_transaction: { Checkout: stats(15, 'script'), Slow_Fail: stats(5, 'script'), Busy_POST_https_host: stats(20, 'auto_request') },
        sla_rows: { Checkout: { name: 'Checkout', volume: 15, p95_ms: 500, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass', limit_pct: 60 }, Slow_Fail: { name: 'Slow_Fail', volume: 5, p95_ms: 900, has_sla: true, error_pct: 0, result: 'Fail', result_kind: 'fail', limit_pct: 112 } },
      } as unknown as RunArchiveReport
      mocks.archiveModel.selectedArchiveAction = 'GET /'
      try {
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="action" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        // On Requests the reader picks a transaction; the page moves to the transaction population.
        await act(async () => buttonByText(container, 'Inspect Checkout SLA')!.click())
        mocks.archiveModel.selectedArchiveAction = 'Checkout'
        mocks.archiveModel.onSelectedArchiveActionChange.mockClear()
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="transaction" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        expect(mocks.archiveModel.onSelectedArchiveActionChange).not.toHaveBeenCalledWith('Slow_Fail')
      } finally {
        mocks.archiveModel.selectedArchiveAction = ''
      }
    })

    it('reads the latency distribution for the timeline\'s transaction scope and names it', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      mocks.archiveModel.selectedArchiveAction = 'Checkout'
      try {
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        // A row selection is not the scope: the whole run reads all transactions.
        expect(container.querySelector('[data-testid="distribution-scope"]')?.textContent).toBe('Latency distribution for: All transactions')
        expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.not.objectContaining({ name: expect.anything() }), expect.anything())
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="transaction" viewQuery="tx=Login" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        expect(container.querySelector('[data-testid="distribution-scope"]')?.textContent).toBe('Latency distribution for: Login')
        expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ name: 'Login', population: 'transaction' }), expect.anything())
        // Multi-item 1:N request scope applies under the Requests / actions population as well.
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="action" viewQuery="tx=GET+%2Flogin,POST+%2Fcheckout" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        expect(container.querySelector('[data-testid="distribution-scope"]')?.textContent).toBe('Latency distribution for: 2 selected items')
        expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ names: ['GET /login', 'POST /checkout'], population: 'action' }), expect.anything())
      } finally {
        mocks.archiveModel.selectedArchiveAction = ''
      }
    })

    it('orders Performance as scoreboard, latency distribution, then the timeline and heatmap card', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      const scoreboard = container.querySelector('[data-testid="scoreboard"]')!
      const distribution = container.querySelector('[data-testid="distribution-scope"]')!
      const card = container.querySelector('[data-testid="timeline-heatmap-card"]')!
      const follows = (a: Element, b: Element) => Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING)
      expect(follows(scoreboard, distribution)).toBe(true)
      expect(follows(distribution, card)).toBe(true)
      expect(Array.from(card.querySelectorAll('[role="tab"]')).map(tab => tab.textContent)).toEqual(['Synchronized timeline', 'Load impact heatmap'])
      expect(card.querySelector('[data-testid="timeline"]')).not.toBeNull()
      // The heatmap is no longer a collapsed section under the scalability curve.
      expect(container.querySelector('details#load-impact')).toBeNull()
    })

    it('narrows the latency distribution to the selected heatmap box and clears it', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.hasArchive = true
      mocks.archiveModel.archiveReport = sectionReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(container.querySelector('[data-testid="heatmap-selection-chip"]')).toBeNull()
      await act(async () => buttonByText(container, 'Load impact heatmap')!.click())
      await act(async () => buttonByText(container, 'Select 40–60 box')!.click())
      expect(container.querySelector('[data-testid="heatmap-selection-chip"]')?.textContent).toContain('40-60 VUsers')
      expect(container.querySelector('[data-testid="heatmap-selection-chip"]')?.textContent).not.toContain('VUsers VUsers')
      expect(container.querySelector('[data-testid="distribution-scope"]')?.textContent).toContain('40–60 VUsers')
      expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ vusers_min: 40, vusers_max: 60 }), expect.anything())
      expect(container.querySelector('[role="tabpanel"]:not([hidden])')?.textContent).toContain('Latency distribution above now shows 40-60 VUsers.')
      // Clearing from the chip, or deselecting the box, restores the page's range.
      await act(async () => buttonByText(container, 'Clear heatmap selection')!.click())
      expect(container.querySelector('[data-testid="heatmap-selection-chip"]')).toBeNull()
      expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.not.objectContaining({ vusers_min: 40 }), expect.anything())
      await act(async () => buttonByText(container, 'Select 40–60 box')!.click())
      await act(async () => buttonByText(container, 'Deselect box')!.click())
      expect(container.querySelector('[data-testid="heatmap-selection-chip"]')).toBeNull()
    })

    it('keeps the heatmap tab open after a load-impact link leaves the address, and drops the selected box when Performance is left', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      mocks.archiveModel.hasArchive = true
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialFocus="load-impact" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      const tab = (name: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(item => item.textContent === name)!
      expect(tab('Load impact heatmap').getAttribute('aria-selected')).toBe('true')
      await act(async () => buttonByText(container, 'Select 40–60 box')!.click())
      // The link is consumed (a row click navigates without a focus): the reader stays on the heatmap.
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(tab('Load impact heatmap').getAttribute('aria-selected')).toBe('true')
      expect(container.querySelector('[data-testid="heatmap-selection-chip"]')).not.toBeNull()
      // Leaving Performance unmounts the heatmap and its box: the narrowing goes with it.
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(container.querySelector('[data-testid="heatmap-selection-chip"]')).toBeNull()
    })

    it('puts the response-time-by-component card first on Where time goes, whole run', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      mocks.archiveModel.hasArchive = true
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      const card = container.querySelector('[data-testid="phase-time-histogram-card"]')!
      expect(card).not.toBeNull()
      expect(card.getAttribute('data-help-topic')).toBe('phase-time-histogram')
      expect(card.textContent).toContain('not narrowed by the selected transactions')
      const panel = container.querySelector('[role="tabpanel"]:not([hidden])')!
      expect(panel.contains(card)).toBe(true)
      // First on the tab: nothing from this section precedes it.
      const earlier = Array.from(panel.querySelectorAll('[data-help-topic]')).filter(element => !card.contains(element) && Boolean(element.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING))
      expect(earlier.map(element => element.getAttribute('data-help-topic'))).toEqual([])
    })

    it('lands every insight link on a real element', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      const insights = [
        { id: 'connection_reuse_low', severity: 'major', sentence: 'No request reused a connection.', evidence: {}, jump: { section: 'time', focus: 'connection-reuse' } },
        { id: 'time_outside_requests', severity: 'major', subject: 'Checkout', sentence: 'Checkout fails its limit while its requests pass.', evidence: {}, jump: { section: 'time', focus: 'time-anatomy' } },
        { id: 'generator_memory_growth', severity: 'minor', sentence: 'Generator memory grew 4x.', evidence: {}, jump: { section: 'infrastructure', focus: 'load-generators' } },
        { id: 'scalability_knee', severity: 'info', sentence: 'Throughput stopped scaling at 6 VUsers.', evidence: {}, jump: { section: 'performance', focus: 'scalability' } },
        { id: 'sut_unobserved', severity: 'info', sentence: 'No server-side monitoring was attached.', evidence: {}, jump: { section: 'infrastructure', focus: 'monitor-evidence' } },
      ]
      mocks.archiveModel.archiveReport = { ...sectionReport(), insights, insights_not_evaluated: [{ id: 'server_share_high', reason: 'no request phases were recorded' }] } as unknown as RunArchiveReport
      for (const insight of insights) {
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        const findings = container.querySelector<HTMLElement>('[aria-label="Findings"]')!
        // Not evaluated rules stay out of the list, behind a small disclosure.
        expect(findings.querySelector('[data-finding-id^="insight-server"]')).toBeNull()
        expect(findings.querySelector('details')?.textContent).toContain('no request phases were recorded')
        const id = insight.subject ? `insight-${insight.id.replace(/_/g, '-')}-checkout` : `insight-${insight.id.replace(/_/g, '-')}`
        const item = findings.querySelector<HTMLElement>(`[data-finding-id="${id}"]`)
        expect(item?.textContent, id).toContain(insight.sentence)
        await act(async () => item!.querySelector('button')!.click())
        expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: insight.jump.section }))
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection={insight.jump.section as 'time'} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        const target = container.querySelector<HTMLElement>(`[role="tabpanel"] [data-report-focus="${insight.jump.focus}"]`)
        expect(target, insight.jump.focus).not.toBeNull()
        expect(target!.contains(document.activeElement), insight.jump.focus).toBe(true)
      }
    })

    it('shows the Compare bar on every section and no Comparison tab until a baseline is chosen', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      for (const section of sections) {
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection={section} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        const bar = container.querySelector<HTMLElement>('[aria-label="Compare bar"]')
        expect(bar?.textContent, section).toContain('Compare with: none')
        expect(container.querySelector('#result-tab-comparison'), section).toBeNull()
      }
      expect(Array.from(container.querySelectorAll('.run-report-areas [role="tab"]'), tab => tab.id)).toEqual(sections.map(section => `result-tab-${section}`))
      // Add baseline opens the comparison view, which holds the picker.
      await act(async () => buttonByText(container.querySelector<HTMLElement>('[aria-label="Compare bar"]')!, 'Add baseline')!.click())
      expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'comparison' }))
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="comparison" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(container.querySelector('[role="tab"][aria-selected="true"]')?.id).toBe('result-tab-comparison')
    })

    it('labels the new sections and counts errors on the Errors tab', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="errors" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      const labels = Array.from(container.querySelectorAll('.run-report-areas [role="tab"]'), tab => tab.textContent)
      // Errors spans every population: the badge shows the largest count (7 requests), and the name gives each.
      expect(labels).toEqual(['Verdict', 'Performance', 'Where time goes', 'Errors7, 7 request errors, 3 transaction errors', 'Infrastructure', 'Setup & evidence'])
      const badge = container.querySelector('#result-tab-errors .run-report-tab-count')
      expect(badge?.textContent).toBe('7')
      expect(badge?.getAttribute('aria-hidden')).toBe('true')
      // The events behind the errors are the Events card's: every failed event, no selection narrowing them.
      mocks.archiveModel.onSelectedArchiveActionChange.mockClear()
      await act(async () => buttonByText(container.querySelector<HTMLElement>('[role="tabpanel"]')!, 'Show failed events')!.click())
      expect(mocks.archiveModel.onArchiveErrorsOnlyChange).toHaveBeenCalledWith(true)
      expect(mocks.archiveModel.onSelectedArchiveActionChange).toHaveBeenCalledWith('')
      expect(mocks.archiveModel.onSelectedArchiveGroupChange).toHaveBeenCalledWith('')
      const next = onNavigateReport.mock.lastCall![0] as Record<string, unknown>
      expect('transaction' in next && next.transaction === undefined).toBe(true)
      expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'time' }))
    })

    it('names the first target in the header when the run recorded no environment', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      const targets = [{ host: 'csi-perf-t3.test.att.com', port: 38443, protocol: 'https', requests: 10, share_pct: 100 }]
      mocks.archiveModel.archiveReport = { ...sectionReport(), targets } as unknown as RunArchiveReport
      await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      const meta = () => container.querySelector('.run-report-meta-line')?.textContent ?? ''
      expect(meta()).toContain('Target: csi-perf-t3.test.att.com:38443')
      mocks.archiveModel.archiveReport = { ...sectionReport(), targets, change_attribution: { environment: 'perf-t3', runtime_overrides: false } } as unknown as RunArchiveReport
      await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(meta()).toContain('Environment: perf-t3')
      expect(meta()).not.toContain('Target:')
    })

    it('opens Performance on the window a click on the run-shape strip names', async () => {
      const startedAt = Date.parse('2026-05-12T20:00:00Z')
      mocks.polling.test = { ...buildTest('COMPLETE'), started_at: '2026-05-12T20:00:00Z' }
      mocks.summaryHistory = Array.from({ length: 120 }, (_, index) => ({
        time: '', timestampMs: startedAt + index * 1000, vusers: 4, tps: 1, avgMs: 300, errorPct: 0, p50: 300, p90: 500, p95: index >= 60 && index < 90 ? 900 : 500, p99: 1000,
      }) as MetricsHistoryPoint)
      mocks.archiveModel.archiveReport = { ...sectionReport(), manifest: { provenance: { goal_config: { p95_latency_ms: 800 } } } } as unknown as RunArchiveReport
      const onViewQueryChange = vi.fn()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onViewQueryChange={onViewQueryChange} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      const breach = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tabpanel"] [aria-label="Breach windows"] button'))
      expect(breach).toHaveLength(1)
      await act(async () => breach[0].click())
      expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'performance' }))
      // The window is the page's view state at once, and the address's a moment later (PT1.13).
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onViewQueryChange={onViewQueryChange} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      const shown = JSON.parse(container.querySelector('[data-timeline="performance"] [data-testid="timeline"]')!.getAttribute('data-view-state')!)
      expect(shown.from).toBeGreaterThanOrEqual(59_000)
      expect(shown.to).toBeLessThanOrEqual(91_000)
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 250)) })
      expect(onViewQueryChange).toHaveBeenLastCalledWith('run-1', expect.stringContaining('from='))
    })

    it('says overlays use the first baseline, warns on a different load plan, and turns overlays off for another project', async () => {
      const current = { ...buildTest('COMPLETE'), scenario_id: 'scenario-a', project_id: 'p1' }
      mocks.polling.test = current
      mocks.archiveModel.archiveReport = sectionReport()
      mocks.api.getTest.mockImplementation(async (id: string) => ({ ...buildTest('COMPLETE'), id, name: `Run ${id}`, scenario_id: id === 'other-plan' ? 'scenario-b' : 'scenario-a', project_id: id === 'other-project' ? 'p2' : 'p1' }))
      mocks.api.getTestArchiveReport.mockResolvedValue(sectionReport())
      await act(async () => root.render(<RunReportPage testId="run-1" initialCompare="base-1,base-2" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const bar = () => container.querySelector<HTMLElement>('[aria-label="Compare bar"]')!
      expect(bar().textContent).toContain('Compare with: Run base-1')
      expect(bar().textContent).toContain('Overlays show the first of 2 baselines.')
      expect(bar().querySelector('[data-testid="compare-qualification"]')?.textContent).not.toContain('Not comparable')
      // A copied scenario is release over release: compared on aligned windows, overlays on.
      await act(async () => root.render(<RunReportPage testId="run-1" initialCompare="other-plan" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(bar().querySelector('[data-testid="compare-qualification"]')?.textContent).toBe('Different load plan: compared on aligned windows')
      await act(async () => root.render(<RunReportPage testId="run-1" initialCompare="other-project" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(bar().querySelector('[data-testid="compare-qualification"]')?.textContent).toBe('Not comparable: overlays off')
      expect(bar().textContent).not.toContain('Overlays show the first')
    })

    it('decides nothing while the baseline run is still loading', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      mocks.api.getTest.mockReturnValue(new Promise(() => {}))
      mocks.api.getTestArchiveReport.mockResolvedValue(sectionReport())
      await act(async () => root.render(<RunReportPage testId="run-1" initialCompare="base-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const bar = container.querySelector<HTMLElement>('[aria-label="Compare bar"]')!
      expect(bar.textContent).toContain('loading baseline')
      expect(bar.querySelector('[data-testid="compare-qualification"]')).toBeNull()
      mocks.api.getTest.mockReset()
    })

    it('clears a focus left in the address whenever the page changes section', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      const clearsFocus = (section: string) => {
        const next = onNavigateReport.mock.lastCall![0] as Record<string, unknown>
        expect(next.section).toBe(section)
        expect('focus' in next && next.focus === undefined, `${section} keeps no focus`).toBe(true)
      }
      // A lens that lands elsewhere (Audit → Setup) drops section=performance&focus=load-impact's focus.
      await act(async () => root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="performance" initialFocus="load-impact" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>))
      await flush()
      await act(async () => buttonByText(container.querySelector<HTMLElement>('.run-report-toolbar')!, 'Audit lens')!.click())
      await flush()
      clearsFocus('setup')
      // A transaction jump to another section (the rail's time anatomy, a finding) drops it too.
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" initialFocus="load-impact" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const open = buttonByText(container.querySelector<HTMLElement>('[data-finding-id="time-anatomy"]')!, 'Open time anatomy')!
      await act(async () => open.click())
      clearsFocus('time')
    })

    it('opens an old execution link on Setup\'s runtime view, and an evidence link on its telemetry view', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = sectionReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="setup" initialFocus="telemetry" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(container.querySelector('[data-report-focus="telemetry"]')).not.toBeNull()
      // section=execution parses to setup with no focus.
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="setup" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(container.querySelector('[data-report-focus="telemetry"]')).toBeNull()
      expect(container.querySelector('[role="tabpanel"]')?.id).toBe('result-panel-setup')
      // Monitor evidence is the system under test's: its links land on Infrastructure.
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="infrastructure" initialFocus="monitor-evidence" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(container.querySelector('[role="tabpanel"]')?.id).toBe('result-panel-infrastructure')
      expect(container.querySelector('[role="tabpanel"] [data-report-focus="monitor-evidence"]')).not.toBeNull()
    })
  })

  describe('confidence and audience in the header', () => {
    const coverageReport = () => ({
      manifest: { telemetry_validity_findings: [{ compliant: false, criterion: 'sample_age', summary: 'Sample age exceeded its budget.' }] },
      overview: {},
      metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } },
      completeness: { score_pct: 85, status: 'needs_review', findings: [{ dimension: 'telemetry_gaps', severity: 'warning', penalty: 15, message: 'Interval summaries do not include telemetry health samples.' }] },
      error_patterns: [{ signature: 'HTTP 500', count: 2 }],
    }) as unknown as RunArchiveReport

    // The slim rail repeats none of it, so the whole page, rail open, says it once.
    it('the Verdict fixture contains the coverage percentage once', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openRail(container)
      expect(container.querySelector('[data-testid="run-report-right-rail"]')).not.toBeNull()
      const main = container.querySelector<HTMLElement>('.run-report-main')!
      expect(main.querySelector('[aria-label="Results by group and transaction"]')).not.toBeNull()
      expect(container.textContent?.split('85%')).toHaveLength(2)
      expect(main.querySelector('.run-report-confidence summary')?.textContent).toBe('Confidence: Review — 85% evidence, 1 telemetry warning')
      expect(main.textContent).not.toContain('Evidence coverage is')
      // The Run outcome hands its coverage rows to the chip.
      expect(mocks.outcomeProps.confidenceLevel).toBe('review')
    })

    it('opens Setup & evidence from the Confidence chip', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const chip = container.querySelector<HTMLElement>('.run-report-confidence')!
      expect(Array.from(chip.querySelectorAll('li'), item => item.textContent)).toEqual([
        'Telemetry gaps −15Interval summaries do not include telemetry health samples.',
        'TelemetrySample age exceeded its budget.',
      ])
      await act(async () => buttonByText(chip, 'Open Setup & evidence')!.click())
      expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'setup' }))
      // The chip opens Setup on its telemetry and archive integrity view.
      expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Verdict')
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="setup" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      expect(container.querySelector('[data-report-focus="telemetry"]')).not.toBeNull()
    })

    it('reads "No evidence" for a run without an archive', async () => {
      mocks.polling.test = buildTest('COMPLETE', false)
      await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(container.querySelector('.run-report-confidence')?.textContent).toBe('Confidence: No evidence')
    })

    it('puts the audience switcher in the header; Audit opens on Setup & evidence', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      await act(async () => root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>))
      await flush()
      const header = container.querySelector<HTMLElement>('.run-report-toolbar')!
      expect(header.querySelector('[data-testid="lens"]')?.textContent).toContain('executive')
      await act(async () => buttonByText(header, 'Audit lens')!.click())
      await flush()
      expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ lens: 'audit', section: 'setup' }))
      expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Setup & evidence')
      expect(header.querySelector('[data-testid="lens"]')?.textContent).toContain('audit')
    })

    it('opens on Setup & evidence for an Audit link that names no section', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialLens="audit" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Setup & evidence')
    })

    it('collapses Where time goes cards for Executive and expands them for Engineer, with the same content', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      const page = (lens: 'executive' | 'engineer') => <RunReportPage testId="run-1" initialSection="time" initialLens={lens} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
      await act(async () => root.render(page('executive')))
      await flush()
      const cards = () => Array.from(container.querySelectorAll<HTMLDetailsElement>('[role="tabpanel"] details.run-report-disclosure'))
      expect(cards().length).toBeGreaterThan(0)
      expect(cards().every(card => !card.open)).toBe(true)
      const executiveText = container.querySelector('[role="tabpanel"]')?.textContent
      await act(async () => root.render(page('engineer')))
      await flush()
      expect(cards().every(card => card.open)).toBe(true)
      expect(container.querySelector('[role="tabpanel"]')?.textContent).toBe(executiveText)
    })

    it('asks for the commentary of the page population and tags a narrative saved for another', async () => {
      runProjectAccess.manageTests = true
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      mocks.api.getTestReportAnnotations.mockResolvedValue({
        annotations: {
          test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: 'Checkout held 41.9 TPS.', section_comments: {},
          verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'rev-1', updated_by: 'analyst', narrative_population: 'action',
        },
        sections: [],
      })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      // Named transactions is this report's default population; one request, made once it is known.
      expect(mocks.api.getTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(mocks.api.getTestReportAnnotations).toHaveBeenCalledWith('run-1', 'executive', { population: 'transaction' })
      // The commentary is off the reading surface, in Review & sign-off.
      expect(container.textContent).not.toContain('Checkout held 41.9 TPS.')
      await openReview(container)
      const commentary = document.body.querySelector<HTMLElement>('.run-report-commentary-summary')!
      expect(commentary.textContent).toContain('Checkout held 41.9 TPS.')
      expect(commentary.textContent).toContain('written for Requests / actions')

      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" initialPopulation="action" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(mocks.api.getTestReportAnnotations).toHaveBeenLastCalledWith('run-1', 'executive', { population: 'action' })
      expect(document.body.querySelector('.run-report-commentary-summary')?.textContent).toContain('Checkout held 41.9 TPS.')
      expect(document.body.querySelector('.run-report-commentary-summary')?.textContent).not.toContain('written for')
    })

    it('makes one annotations request on a population link, and one after a run change', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" initialPopulation="action" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(mocks.api.getTestReportAnnotations.mock.calls).toEqual([['run-1', 'executive', { population: 'action' }]])

      // Another run: the previous run's population choice is not used for it.
      mocks.polling.test = { ...buildTest('COMPLETE'), id: 'run-2' }
      await act(async () => root.render(<RunReportPage testId="run-2" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(mocks.api.getTestReportAnnotations.mock.calls.filter(call => call[0] === 'run-2')).toEqual([['run-2', 'executive', { population: 'transaction' }]])
    })

    it('requests the commentary without a report once the report has not arrived, so a verdict can still be saved', async () => {
      runProjectAccess.manageTests = true
      vi.useFakeTimers()
      try {
        mocks.polling.test = buildTest('COMPLETE')
        mocks.archiveModel.archiveReport = null
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" initialPopulation="action" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        // The address names a population: no need to wait for the report.
        expect(mocks.api.getTestReportAnnotations.mock.calls).toEqual([['run-1', 'executive', { population: 'action' }]])

        mocks.api.getTestReportAnnotations.mockClear()
        await act(async () => root.render(<RunReportPage testId="run-2" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        mocks.polling.test = { ...buildTest('COMPLETE'), id: 'run-2' }
        await act(async () => root.render(<RunReportPage testId="run-2" initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        // None named: the report gets a moment to settle the default, then the server default is used.
        expect(mocks.api.getTestReportAnnotations).not.toHaveBeenCalled()
        await act(async () => { vi.advanceTimersByTime(1600) })
        expect(mocks.api.getTestReportAnnotations.mock.calls).toEqual([['run-2', 'executive', { population: undefined }]])
        await act(async () => { await Promise.resolve() })
        await openReview(container)
        expect(buttonByText(document.body, 'Save verdict')?.disabled).toBe(false)
      } finally {
        vi.useRealTimers()
      }
    })

    it('a verdict save under a non-default population sends no narrative to relabel', async () => {
      runProjectAccess.manageTests = true
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      mocks.api.getTestReportAnnotations.mockResolvedValue({
        annotations: {
          test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: 'Requests held 83.8 per second.', section_comments: {},
          verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'rev-1', updated_by: '', narrative_population: 'action',
        },
        sections: [],
      })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" initialPopulation="action" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openReview(container)
      await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Accepted for release')
      await act(async () => buttonByText(document.body, 'Save verdict')?.click())
      await flush()
      expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledWith('run-1', 'executive', expect.objectContaining({ verdict_explanation: 'Accepted for release' }))
      const sent = mocks.api.saveTestReportVerdict.mock.calls[0][2]
      expect(sent).not.toHaveProperty('executive_narrative')
      expect(sent).not.toHaveProperty('narrative_population')
      // The narrative shown keeps the population it was written for.
      expect(document.body.textContent).toContain('Requests held 83.8 per second.')
    })

    it('keeps the contextual help open when only the audience changes', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      const page = (lens: 'executive' | 'engineer') => <RunReportPage testId="run-1" initialSection="verdict" initialLens={lens} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
      await act(async () => root.render(page('executive')))
      await flush()
      await ensureFiltersOpen(container)
      const topic = 'Switch KPIs, group tables, and SLA scoreboards between named business transactions'
      await act(async () => { container.querySelector('[data-help-topic="population"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      const helpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('aside button[role="tab"]')).find(b => b.textContent?.includes('Contextual help'))
      await act(async () => { helpTab?.click() })
      expect(container.querySelector('aside')?.textContent).toContain(topic)
      await act(async () => root.render(page('engineer')))
      await flush()
      expect(container.querySelector('aside')?.textContent).toContain(topic)
    })
  })

  describe('one entry point each, one findings list, authoring off the reading surface, one event list', () => {
    const failingReport = (extra: Record<string, unknown> = {}) => ({
      manifest: {},
      overview: {},
      metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } },
      completeness: { score_pct: 100, findings: [] },
      verdict: { status: 'Fail', failed: true, conditional: false, explanation: '1 of 1 transaction exceeded P95 ≤ 800 ms.', reasons: [{ kind: 'latency', criterion: 'P95 ≤ 800 ms', limit: 800, unit: 'ms', failed: 1, evaluated: 1 }] },
      metric_sla_results: [{
        sla: { id: 'm1', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default' },
        status: 'fail', unit: 'ms', observed: 180, series_evaluated: 1, series_breached: 1, series_not_evaluated: 0, coverage_pct: 100, message: '',
      }],
      error_patterns: [{ signature: 'HTTP 500', sample: 'HTTP 500', count: 2, first_seen: '', latest_seen: '' }],
      ...extra,
    }) as unknown as RunArchiveReport
    const buttonsNamed = (root: ParentNode, pattern: RegExp) => Array.from(root.querySelectorAll('button, a')).filter(node => pattern.test(node.textContent?.trim() || ''))

    it('has exactly one export button and one notes button, and the rail opens on selection', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openRail(container)
      expect(buttonsNamed(document.body, /^Export/)).toHaveLength(1)
      expect(buttonsNamed(document.body, /^Run notes$/)).toHaveLength(1)
      // Collapsed again, a selection opens it on its details.
      await act(async () => container.querySelector<HTMLButtonElement>('aside .ux-panel-toggle, aside button[aria-expanded="true"]')!.click())
      expect(container.querySelector('[data-testid="run-report-right-rail"]')).toBeNull()
      await act(async () => buttonByText(container, 'Inspect Checkout SLA')!.click())
      expect(container.querySelector('[data-testid="run-report-rail-transaction"]')?.textContent).toContain('Checkout')
    })

    it('keeps the notes entry in the top bar alone when the shell has one', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      function TopBar() {
        const contribution = useActiveTopbarContribution()
        return <header data-testid="top-bar">{contribution?.secondaryActions?.map(action => <button key={action.id} type="button" onClick={action.onClick}>{action.label}</button>)}</header>
      }
      await act(async () => root.render(<TopbarContributionProvider><TopBar /><RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></TopbarContributionProvider>))
      await flush()
      await openRail(container)
      expect(buttonsNamed(document.body, /^Run notes$/)).toHaveLength(1)
      expect(buttonsNamed(container.querySelector('[data-testid="top-bar"]')!, /^Run notes$/)).toHaveLength(1)
      expect(buttonsNamed(document.body, /^Export/)).toHaveLength(1)
    })

    it('surfaces failing metric SLAs in the one Findings list, and Review opens the metric SLA scoreboard', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const findings = container.querySelector<HTMLElement>('[aria-label="Findings"]')!
      expect(findings.querySelector('h2')?.textContent).toBe('Findings')
      expect(Array.from(findings.querySelectorAll('tbody tr[data-finding-id]'), item => item.getAttribute('data-finding-id'))).toEqual(['sla-breach', 'metric-slas', 'error-patterns'])
      // The SLA breach is the verdict's explanation, as written.
      expect(findings.querySelector('[data-finding-id="sla-breach"]')?.textContent).toContain('1 of 1 transaction exceeded P95 ≤ 800 ms.')
      expect(findings.querySelector('[data-finding-id="metric-slas"]')?.textContent).toContain('Metric SLAs: 1 failed.')
      expect(container.textContent).not.toContain('Findings and next steps')
      expect(container.textContent).not.toContain('Top risks')
      await act(async () => buttonByText(findings, 'Review metric SLAs')!.click())
      expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'performance' }))
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const scoreboard = container.querySelector('[data-report-focus="metric-slas"]')
      expect(scoreboard).not.toBeNull()
      expect(scoreboard!.contains(document.activeElement)).toBe(true)
    })

    it('lazy-loads findings past seven inside the fixed scrollable table', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport({
        generated_findings: Array.from({ length: 8 }, (_, index) => ({ id: `F-${index + 1}`, title: `Host check ${index + 1}`, severity: 'minor', observed: 'Out of range.' })),
      })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const findings = container.querySelector<HTMLElement>('[aria-label="Findings"]')!
      expect(findings.querySelectorAll('tbody tr[data-finding-id]')).toHaveLength(7)
      expect(findings.querySelector('[data-testid="findings-lazy-sentinel"]')?.textContent).toContain('4 remaining')
      const scrollBox = findings.querySelector<HTMLElement>('[data-testid="run-report-findings-scroll"]')!
      Object.defineProperty(scrollBox, 'clientHeight', { value: 264, configurable: true })
      Object.defineProperty(scrollBox, 'scrollHeight', { value: 500, configurable: true })
      scrollBox.scrollTop = 240
      await act(async () => {
        scrollBox.dispatchEvent(new Event('scroll', { bubbles: true }))
      })
      expect(findings.querySelectorAll('tbody tr[data-finding-id]')).toHaveLength(11)
      expect(findings.querySelector('[data-testid="findings-lazy-sentinel"]')).toBeNull()
    })

    it('keeps form controls off the Summary; Review & sign-off opens for editors only and asks before dropping unsaved edits', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      // Sign-off follows manage_tests in the run's own project, as the controller checks it.
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const summary = () => container.querySelector<HTMLElement>('[role="tabpanel"]')!
      expect(summary().querySelectorAll('textarea, select, input')).toHaveLength(0)
      expect(summary().textContent).not.toContain('Run timeline annotations')
      expect(summary().textContent).not.toContain('commentary & findings')
      expect(summary().querySelector('[data-testid="verdict-readonly"]')).not.toBeNull()
      // A viewer gets the read-only drawer instead of the sign-off.
      expect(buttonByText(container, 'Review & sign-off')).toBeUndefined()
      expect(buttonByText(container, 'Commentary & notes')).toBeTruthy()

      // An editor of the run's project gets the sign-off (a fresh mount reads the access again).
      await act(async () => root.render(<div />))
      runProjectAccess.manageTests = true
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(summary().querySelectorAll('textarea, select, input')).toHaveLength(0)
      await openReview(container)
      const drawer = document.body.querySelector<HTMLElement>('[role="dialog"]')!
      expect(drawer.textContent).toContain('Review & sign-off')
      expect(drawer.querySelector('[data-testid="verdict"]')).not.toBeNull()
      expect(drawer.textContent).toContain('Run timeline annotations')
      // It names the audience whose commentary it opens: the page's.
      expect(buttonByText(drawer, 'Edit Executive commentary & findings')).toBeTruthy()

      await changeTextarea(drawer.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Unsaved rationale')
      // The suite's confirmation answers through window.confirm: keep editing first, then discard.
      const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)
      try {
        await act(async () => buttonByText(drawer, 'Close')!.click())
        await flush()
        expect(confirm).toHaveBeenLastCalledWith('Discard the unsaved assessment or annotation and close?')
        expect(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('Unsaved rationale')
        await act(async () => buttonByText(document.body.querySelector('[role="dialog"]')!, 'Close')!.click())
        await flush()
        expect(confirm).toHaveBeenCalledTimes(2)
      } finally {
        confirm.mockRestore()
      }
      expect(document.body.querySelector('[role="dialog"]')).toBeNull()
      // Reopened, it shows what is saved.
      await openReview(container)
      expect(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('')
      expect(mocks.api.saveTestReportVerdict).not.toHaveBeenCalled()
    })

    it('offers the sign-off to an editor of the run\'s own project even when the open project grants nothing', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      // manage_tests in the run's project only (no canPublishConfluence for the project the app has open):
      // the controller accepts this user's verdict and annotation saves, so the drawer offers them.
      runProjectAccess.manageTests = true
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openReview(container)
      const drawer = document.body.querySelector<HTMLElement>('[role="dialog"]')!
      expect(drawer.textContent).toContain('Review & sign-off')
      expect(drawer.querySelector('[data-testid="verdict"]')).not.toBeNull()
      expect(drawer.querySelector('[data-testid="verdict-readonly"]')).toBeNull()
      expect(buttonByText(drawer, 'Edit Executive commentary & findings')).toBeTruthy()
    })

    it('takes the assessment the builder saved under another audience, so a later drawer save expects its revision', async () => {
      runProjectAccess.manageTests = true
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      Object.assign(mocks, { builderProps: null })
      const executive = {
        test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: '', section_comments: {},
        verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'exec-rev-1', updated_by: '', verdict_updated_at: 'verdict-rev-1',
      }
      mocks.api.getTestReportAnnotations.mockResolvedValue({ annotations: executive, sections: [] })
      const { request } = await import('../hooks/apiClient')
      const baseRequest = (request as Mock).getMockImplementation()!
      ;(request as Mock).mockImplementation(async (path: string, ...rest: unknown[]) => path.includes('/auth/effective-access')
        ? { resources: [{ operations: [{ id: 'manage_tests', allowed: true }] }] }
        : baseRequest(path, ...rest))
      onTestFinished(() => { (request as Mock).mockImplementation(baseRequest) })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openReview(container)
      await act(async () => buttonByText(document.body.querySelector('[role="dialog"]')!, 'Edit Executive commentary & findings')!.click())
      await flush()
      await flush()
      expect(mocks.builderProps?.commentaryLens).toBe('executive')
      // In the builder: Commentary for → Engineer, a new assessment saved, then closed.
      await act(async () => mocks.builderProps!.onAnnotationsSaved!({
        ...executive, profile: 'engineer', updated_at: 'eng-rev-2',
        verdict_override: 'Fail', verdict_explanation: 'Checkout broke under peak.', verdict_updated_at: 'verdict-rev-2', verdict_updated_by: 'sam',
      }, 'engineer'))
      await act(async () => mocks.builderProps!.onClose())
      await flush()
      // The page shows the shared assessment as saved.
      await openReview(container)
      expect(document.body.querySelector<HTMLInputElement>('input[aria-label="Verdict status"]')?.value).toBe('Fail')
      expect(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('Checkout broke under peak.')
      // A drawer save expects the new verdict revision (no 409), and sends no commentary revision.
      await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Checkout broke under peak; fixed in 2.1.')
      await act(async () => buttonByText(document.body, 'Save verdict')!.click())
      await flush()
      expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
      expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledWith('run-1', 'executive', expect.objectContaining({
        expected_verdict_updated_at: 'verdict-rev-2',
        verdict_override: 'Fail',
      }))
      expect(mocks.api.saveTestReportVerdict.mock.calls[0][2]).not.toHaveProperty('expected_updated_at')
      expect(mocks.api.getTestReportAnnotations).toHaveBeenCalledTimes(1)
    })

    it('a drawer assessment draft started before a builder save expects its own revision, and the edit button asks before dropping it', async () => {
      runProjectAccess.manageTests = true
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      Object.assign(mocks, { builderProps: null })
      const executive = {
        test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: '', section_comments: {},
        verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'exec-rev-1', updated_by: '', verdict_updated_at: 'verdict-rev-1',
      }
      mocks.api.getTestReportAnnotations.mockResolvedValue({ annotations: executive, sections: [] })
      const stale = 'the analyst verdict was changed from another report audience'
      mocks.api.saveTestReportVerdict.mockRejectedValue(new ApiError(stale, 409, { error: stale, code: 'verdict_conflict' }))
      const { request } = await import('../hooks/apiClient')
      const baseRequest = (request as Mock).getMockImplementation()!
      ;(request as Mock).mockImplementation(async (path: string, ...rest: unknown[]) => path.includes('/auth/effective-access')
        ? { resources: [{ operations: [{ id: 'manage_tests', allowed: true }] }] }
        : baseRequest(path, ...rest))
      const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true).mockReturnValueOnce(true)
      onTestFinished(() => { (request as Mock).mockImplementation(baseRequest); confirm.mockRestore() })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openReview(container)
      // An unsaved assessment: the edit button asks first; keeping it stays in the drawer.
      await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Drawer draft.')
      await act(async () => buttonByText(document.body.querySelector('[role="dialog"]')!, 'Edit Executive commentary & findings')!.click())
      await flush()
      expect(confirm).toHaveBeenLastCalledWith('Discard the unsaved assessment or timeline annotation and open the commentary editor?')
      expect(mocks.builderProps).toBeNull()
      // Discarding it opens the builder on a clean draft.
      await act(async () => buttonByText(document.body.querySelector('[role="dialog"]')!, 'Edit Executive commentary & findings')!.click())
      await flush()
      await flush()
      expect(confirm).toHaveBeenCalledTimes(2)
      expect(mocks.builderProps).not.toBeNull()
      const builder = mocks.builderProps!
      await act(async () => builder.onClose())
      await flush()
      await openReview(container)
      expect(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).not.toBe('Drawer draft.')
      // A save from the builder under another audience lands while a new draft is unsaved.
      await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Stale drawer draft.')
      await act(async () => builder.onAnnotationsSaved!({
        ...executive, profile: 'engineer', updated_at: 'eng-rev-2',
        verdict_override: 'Fail', verdict_explanation: 'Checkout broke under peak.', verdict_updated_at: 'verdict-rev-2', verdict_updated_by: 'sam',
      }, 'engineer'))
      await flush()
      // The stale draft expects the revision it started from, so the server refuses it instead of overwriting the builder's save.
      await act(async () => buttonByText(document.body, 'Save verdict')!.click())
      await vi.waitFor(() => expect(document.body.querySelector('[role="alert"]')?.textContent).toContain('changed from another report audience'))
      expect(mocks.api.saveTestReportVerdict.mock.calls[0][2]).toMatchObject({
        verdict_explanation: 'Stale drawer draft.',
        expected_verdict_updated_at: 'verdict-rev-1',
      })
      // A verdict conflict is not retried (a retry expects the same revision and is refused again).
      expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
      // The drawer offers the latest assessment instead; loading it replaces the draft after the prompt.
      const loadsBefore = mocks.api.getTestReportAnnotations.mock.calls.length
      mocks.api.getTestReportAnnotations.mockResolvedValueOnce({ annotations: {
        ...executive, verdict_override: 'Fail', verdict_explanation: 'Checkout broke under peak.', verdict_updated_at: 'verdict-rev-2', verdict_updated_by: 'sam',
      }, sections: [] })
      await act(async () => buttonByText(document.body.querySelector('[role="dialog"]')!, 'Load latest assessment')!.click())
      await flush()
      expect(confirm).toHaveBeenLastCalledWith('Replace your unsaved assessment with the latest saved one?')
      expect(mocks.api.getTestReportAnnotations).toHaveBeenCalledTimes(loadsBefore + 1)
      expect(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('Checkout broke under peak.')
      expect(buttonByText(document.body.querySelector('[role="dialog"]')!, 'Load latest assessment')).toBeFalsy()
      expect(document.body.querySelector('[role="dialog"] [role="alert"]')).toBeNull()
      // The next save expects the loaded revision.
      await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Checkout broke under peak; fixed in 2.1.')
      await act(async () => buttonByText(document.body, 'Save verdict')!.click())
      await flush()
      expect(mocks.api.saveTestReportVerdict.mock.calls[1][2]).toMatchObject({ expected_verdict_updated_at: 'verdict-rev-2' })
    })

    it('a commentary-saved verdict refusal is not retried, and loading the latest assessment locks the drawer until it lands', async () => {
      runProjectAccess.manageTests = true
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      const executive = {
        test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: '', section_comments: {},
        verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'exec-rev-1', updated_by: '', verdict_updated_at: 'verdict-rev-1',
      }
      mocks.api.getTestReportAnnotations.mockResolvedValue({ annotations: executive, sections: [] })
      // The server's second verdict refusal: the commentary was saved, the verdict was not.
      const savedAnyway = 'report commentary was saved, but the analyst verdict changed from another report audience at the same time; reload and set the verdict again'
      mocks.api.saveTestReportVerdict.mockRejectedValue(new ApiError(savedAnyway, 409, { error: savedAnyway, code: 'verdict_conflict_commentary_saved' }))
      const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
      onTestFinished(() => { confirm.mockRestore() })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openReview(container)
      const dialog = () => document.body.querySelector<HTMLElement>('[role="dialog"]')!
      const explanation = () => document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')!
      await changeTextarea(explanation(), 'My assessment.')
      await act(async () => buttonByText(document.body, 'Save verdict')!.click())
      await vi.waitFor(() => expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('report commentary was saved'))
      expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
      // While the latest assessment loads, nothing can edit, save or close the drawer.
      let resolveLatest: (value: unknown) => void = () => undefined
      mocks.api.getTestReportAnnotations.mockImplementationOnce(() => new Promise(resolve => { resolveLatest = resolve }))
      await act(async () => buttonByText(dialog(), 'Load latest assessment')!.click())
      await flush()
      expect(buttonByText(dialog(), 'Loading latest assessment\u2026')?.disabled).toBe(true)
      expect(explanation().disabled).toBe(true)
      expect(buttonByText(document.body, 'Save verdict')!.disabled).toBe(true)
      expect(dialog().querySelector<HTMLButtonElement>('button[aria-label="Close"]')?.disabled).toBe(true)
      await act(async () => resolveLatest({ annotations: {
        ...executive, updated_at: 'exec-rev-2', verdict_override: 'Fail', verdict_explanation: 'Checkout broke under peak.', verdict_updated_at: 'verdict-rev-2',
      }, sections: [] }))
      await flush()
      expect(explanation().value).toBe('Checkout broke under peak.')
      expect(explanation().disabled).toBe(false)
      expect(dialog().querySelector<HTMLButtonElement>('button[aria-label="Close"]')?.disabled).toBe(false)
      expect(buttonByText(dialog(), 'Load latest assessment')).toBeFalsy()
    })

    describe('while the latest assessment loads after a refusal', () => {
      const executive = {
        test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: '', section_comments: {},
        verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'exec-rev-1', updated_by: '', verdict_updated_at: 'verdict-rev-1',
      }
      const savedAnyway = 'report commentary was saved, but the analyst verdict changed from another report audience at the same time; reload and set the verdict again'
      const page = (lens: 'executive' | 'engineer') => (
        <NavigationGuardProvider>
          <RunReportPage testId="run-1" initialLens={lens} initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
        </NavigationGuardProvider>
      )
      const explanation = () => document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')!
      /** Refuses a drawer save, then starts "Load latest assessment" and holds its read; returns what resolves it. */
      const startLoadingLatest = async () => {
        runProjectAccess.manageTests = true
        mocks.polling.test = buildTest('COMPLETE')
        mocks.archiveModel.archiveReport = failingReport()
        mocks.api.getTestReportAnnotations.mockImplementation(async (_id: string, lens: string) => ({ annotations: { ...executive, profile: lens, updated_at: `${lens}-rev-1`, verdict_explanation: `${lens} saved` }, sections: [] }))
        mocks.api.saveTestReportVerdict.mockRejectedValue(new ApiError(savedAnyway, 409, { error: savedAnyway, code: 'verdict_conflict_commentary_saved' }))
        const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
        onTestFinished(() => { confirm.mockRestore() })
        await act(async () => root.render(page('executive')))
        await flush()
        await openReview(container)
        await changeTextarea(explanation(), 'My assessment.')
        await act(async () => buttonByText(document.body, 'Save verdict')!.click())
        await vi.waitFor(() => expect(document.body.querySelector('[role="dialog"] [role="alert"]')?.textContent).toContain('report commentary was saved'))
        let resolveLatest: (value: unknown) => void = () => undefined
        mocks.api.getTestReportAnnotations.mockImplementationOnce(() => new Promise(resolve => { resolveLatest = resolve }))
        await act(async () => buttonByText(document.body.querySelector('[role="dialog"]')!, 'Load latest assessment')!.click())
        await flush()
        expect(buttonByText(document.body.querySelector('[role="dialog"]')!, 'Loading latest assessment…')).toBeTruthy()
        return (verdictExplanation: string) => resolveLatest({ annotations: { ...executive, updated_at: 'exec-rev-2', verdict_override: 'Fail', verdict_explanation: verdictExplanation, verdict_updated_at: 'verdict-rev-2' }, sections: [] })
      }

      it('a lens switch drops the old lens\'s latest assessment and clears the loading lock', async () => {
        const resolveLatest = await startLoadingLatest()
        await act(async () => root.render(page('engineer')))
        await flush()
        expect(document.body.querySelector('[data-testid="lens"]')?.textContent).toContain('engineer')
        await act(async () => resolveLatest('Executive latest'))
        await flush()
        if (!document.body.querySelector('[role="dialog"]')) await openReview(container)
        expect(explanation().value).toBe('engineer saved')
        expect(explanation().disabled).toBe(false)
        expect(buttonByText(document.body.querySelector('[role="dialog"]')!, 'Loading latest assessment…')).toBeFalsy()
      })

      it('the navigation prompt\'s save does not send the draft against the origin being replaced', async () => {
        const resolveLatest = await startLoadingLatest()
        await act(async () => buttonByText(container, 'Export report')?.click())
        await act(async () => buttonByText(document.body, 'Engineer lens')?.click())
        expect(document.body.textContent).toContain('Unsaved changes')
        await act(async () => buttonByText(document.body, 'Save changes')?.click())
        await flush()
        expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
        expect(onNavigateReport).not.toHaveBeenCalledWith(expect.objectContaining({ lens: 'engineer' }))
        await act(async () => resolveLatest('Checkout broke under peak.'))
        await flush()
        expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
      })
    })

    it('a drawer draft started before any verdict was saved expects the zero revision', async () => {
      runProjectAccess.manageTests = true
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      mocks.api.getTestReportAnnotations.mockResolvedValue({ annotations: {
        test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: '', section_comments: {},
        verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'exec-rev-1', updated_by: '',
      }, sections: [] })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openReview(container)
      await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'First assessment.')
      await act(async () => buttonByText(document.body, 'Save verdict')!.click())
      await flush()
      expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledWith('run-1', 'executive', expect.objectContaining({
        verdict_explanation: 'First assessment.',
        expected_verdict_updated_at: '0001-01-01T00:00:00Z',
      }))
    })

    it('a clean drawer draft expects the revision a same-audience builder save set', async () => {
      runProjectAccess.manageTests = true
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      Object.assign(mocks, { builderProps: null })
      const executive = {
        test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: '', section_comments: {},
        verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'exec-rev-1', updated_by: '', verdict_updated_at: 'verdict-rev-1',
      }
      mocks.api.getTestReportAnnotations.mockResolvedValue({ annotations: executive, sections: [] })
      const { request } = await import('../hooks/apiClient')
      const baseRequest = (request as Mock).getMockImplementation()!
      ;(request as Mock).mockImplementation(async (path: string, ...rest: unknown[]) => path.includes('/auth/effective-access')
        ? { resources: [{ operations: [{ id: 'manage_tests', allowed: true }] }] }
        : baseRequest(path, ...rest))
      onTestFinished(() => { (request as Mock).mockImplementation(baseRequest) })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openReview(container)
      await act(async () => buttonByText(document.body.querySelector('[role="dialog"]')!, 'Edit Executive commentary & findings')!.click())
      await flush()
      await flush()
      await act(async () => mocks.builderProps!.onAnnotationsSaved!({
        ...executive, updated_at: 'exec-rev-2',
        verdict_override: 'Fail', verdict_explanation: 'Checkout broke under peak.', verdict_updated_at: 'verdict-rev-2', verdict_updated_by: 'sam',
      }, 'executive'))
      await act(async () => mocks.builderProps!.onClose())
      await flush()
      await openReview(container)
      await changeTextarea(document.body.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Checkout broke under peak; fixed in 2.1.')
      await act(async () => buttonByText(document.body, 'Save verdict')!.click())
      await flush()
      expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
      expect(mocks.api.saveTestReportVerdict).toHaveBeenCalledWith('run-1', 'executive', expect.objectContaining({
        expected_verdict_updated_at: 'verdict-rev-2',
      }))
    })

    it('a scoreboard row filters the Events card instead of opening a second pane', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport({ manifest: { exemplar_count: 4 } })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await act(async () => buttonByText(container, 'Inspect Checkout SLA')!.click())
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const cards = container.querySelectorAll('section[aria-label="Events"]')
      expect(cards).toHaveLength(1)
      expect(container.querySelectorAll('[data-report-focus="transaction-drilldown"]')).toHaveLength(1)
      expect(container.textContent).not.toContain('Captured trace exemplars')
      expect(mocks.api.getTestArchiveExemplars).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ name: 'Checkout' }), expect.anything())
    })

    it('opens the Events card on archived events when no exemplar was kept, and the timeline window filters them', async () => {
      mocks.polling.test = { ...buildTest('COMPLETE'), started_at: '2026-11-28T15:00:00Z' }
      mocks.archiveModel.archiveReport = failingReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" viewQuery="from=60000&to=120000" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const card = container.querySelector<HTMLElement>('section[aria-label="Events"]')!
      expect(card.querySelector('[aria-pressed="true"], [aria-checked="true"]')?.textContent).toBe('All archived events')
      // The manifest counts none (as an old archive does): one request found none.
      // (The exemplar scatter makes its own request, slowest first, for its plot.)
      expect(mocks.api.getTestArchiveExemplars.mock.calls.filter(([, query]) => (query as { limit?: number }).limit !== 1000)).toHaveLength(1)
      expect(card.querySelector('.run-report-events-window')?.textContent).toContain('Timeline time window: 1:00 to 2:00 elapsed.')
      expect(mocks.lastArchiveScope).toMatchObject({
        timeFrom: '2026-11-28T15:01:00.000Z',
        timeTo: '2026-11-28T15:02:00.000Z',
      })
      expect(mocks.archiveModel.onArchiveTransactionFilterChange).not.toHaveBeenCalled()
    })

    it('clears the zoom window it applied when the next run opens on the whole run without disturbing manual filters', async () => {
      const filters = mocks.archiveModel.archiveTransactionFilters as Record<string, string>
      const original = { ...filters }
      try {
        mocks.polling.test = { ...buildTest('COMPLETE'), started_at: '2026-11-28T15:00:00Z' }
        mocks.archiveModel.archiveReport = failingReport()
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" viewQuery="from=60000&to=120000" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        expect(mocks.lastArchiveScope).toMatchObject({
          timeFrom: '2026-11-28T15:01:00.000Z',
          timeTo: '2026-11-28T15:02:00.000Z',
        })
        mocks.polling.test = { ...buildTest('COMPLETE'), id: 'run-2', started_at: '2026-11-28T16:00:00Z' }
        await act(async () => root.render(<RunReportPage testId="run-2" initialSection="time" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        expect(mocks.lastArchiveScope).toBeUndefined()
        expect(container.querySelector('.run-report-events-window')).toBeNull()

        // A time the reader typed is theirs: timeline zoom leaves manual filters alone and uses global from/to.
        filters.timeFrom = '2026-11-28T16:00:30'
        await act(async () => root.render(<RunReportPage testId="run-2" initialSection="time" viewQuery="to=120000" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        expect(filters.timeFrom).toBe('2026-11-28T16:00:30')
        expect(mocks.lastArchiveScope).toMatchObject({
          timeFrom: undefined,
          timeTo: '2026-11-28T16:02:00.000Z',
        })
        expect(mocks.archiveModel.onArchiveTransactionFilterChange).not.toHaveBeenCalled()
      } finally {
        Object.assign(filters, original)
      }
    })

    it('closes without a prompt after a timeline annotation is added at a time past the start', async () => {
      runProjectAccess.manageTests = true
      mocks.polling.test = { ...buildTest('COMPLETE'), started_at: '2026-05-12T20:00:00Z' }
      mocks.archiveModel.archiveReport = failingReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" canPublishConfluence onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await openReview(container)
      const drawer = document.body.querySelector<HTMLElement>('[role="dialog"]')!
      const setInput = async (label: string, value: string) => {
        const input = Array.from(drawer.querySelectorAll('label')).find(node => node.textContent?.startsWith(label))!.querySelector('input')!
        await act(async () => {
          Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value)
          input.dispatchEvent(new Event('input', { bubbles: true }))
        })
      }
      await setInput('Annotation elapsed seconds', '12')
      await setInput('Annotation label', 'Deploy')
      await act(async () => drawer.querySelector('form.run-annotations-form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })))
      await flush()
      const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
      try {
        await act(async () => buttonByText(drawer, 'Close')!.click())
        await flush()
        expect(confirm).not.toHaveBeenCalled()
        expect(document.body.querySelector('[role="dialog"]')).toBeNull()
      } finally {
        confirm.mockRestore()
      }
    })

    it('opens a read-only Commentary & notes drawer for readers without edit rights', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = failingReport()
      mocks.api.getTestReportAnnotations.mockResolvedValue({
        annotations: {
          test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: 'Checkout held its target.', section_comments: {},
          verdict_override: 'Conditional Pass', verdict_explanation: 'Stub limits throughput.', findings: [], updated_at: 'rev-1', updated_by: 'analyst',
        },
        sections: [],
      })
      const { request } = await import('../hooks/apiClient')
      ;(request as Mock).mockResolvedValue({ revision: 1, annotations: [{ id: 'a1', timestamp: '2026-05-12T20:01:00Z', label: 'Deploy', text: 'Version 2 rolled out', created_by: 'ops' }] })
      try {
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        const opener = buttonByText(container, 'Commentary & notes')!
        await act(async () => opener.click())
        await flush()
        const drawer = document.body.querySelector<HTMLElement>('[role="dialog"]')!
        expect(drawer.textContent).toContain('Commentary & notes')
        expect(drawer.textContent).toContain('Checkout held its target.')
        expect(drawer.querySelector('[data-testid="verdict-readonly"]')?.textContent).toContain('Conditional Pass')
        const notes = Array.from(drawer.querySelectorAll('details')).find(node => node.textContent?.includes('Run timeline annotations'))!
        notes.open = true
        expect(drawer.textContent).toContain('Deploy')
        expect(drawer.textContent).toContain('Version 2 rolled out')
        expect(drawer.querySelectorAll('textarea, select, input')).toHaveLength(0)
        expect(buttonByText(drawer, 'commentary & findings')).toBeUndefined()
        expect(drawer.textContent).toContain('The analyst assessment, commentary and timeline annotations, to read.')
        expect(buttonByText(drawer, 'Delete annotation')).toBeUndefined()
      } finally {
        ;(request as Mock).mockResolvedValue({ revision: 0, annotations: [] })
      }
    })

    it('renders setup and infrastructure evidence without crashing when a partial archive report omits manifest', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = { overview: { errors: 0 }, by_action: {} } as unknown as RunArchiveReport
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="setup" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(container.querySelector('[role="tabpanel"]')).toBeTruthy()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="infrastructure" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(container.querySelector('[role="tabpanel"]')).toBeTruthy()
    })

    it('does not fabricate peak_active_vusers from coarse VUser buckets on sparse vmin/vmax selections', async () => {
      const prevHistory = mocks.summaryHistory
      try {
        mocks.polling.test = { ...buildTest('COMPLETE'), started_at: '2026-11-28T15:00:00Z' }
        mocks.archiveModel.archiveReport = {
          ...failingReport(),
          overview: { ...failingReport().overview, peak_active_vusers: 30 },
        }
        mocks.summaryHistory = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 30].map((vusers, idx) => ({
          time: `15:00:${String(idx * 10).padStart(2, '0')}`,
          timestampMs: Date.parse('2026-11-28T15:00:00Z') + idx * 10_000,
          vusers,
          tps: 10,
          avgMs: 50,
          errorPct: 0,
          p50: null,
          p90: null,
          p95: null,
          p99: null,
          cpu: null,
        }))
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="verdict" viewQuery="vmin=28&vmax=29" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        const rendered = mocks.outcomeProps.report as RunArchiveReport
        expect(rendered.overview.peak_active_vusers).toBe(0)
      } finally {
        mocks.summaryHistory = prevHistory
      }
    })

    it('restricts archived action picker to scoped items and hides out-of-scope selectedArchiveAction stats', async () => {
      const prevSelected = mocks.archiveModel.selectedArchiveAction
      const prevHasArchive = mocks.archiveModel.hasArchive
      const prevPop = (mocks.archiveModel as { archivePopulation?: string }).archivePopulation
      try {
        mocks.polling.test = buildTest('COMPLETE')
        mocks.archiveModel.hasArchive = true
        ;(mocks.archiveModel as { archivePopulation?: string }).archivePopulation = 'transaction'
        const base = failingReport()
        mocks.archiveModel.archiveReport = {
          ...base,
          metric_populations: {
            action: { transactions: 0, errors: 0, error_pct: 0, avg_response_ms: 0, min_response_ms: 0, max_response_ms: 0 },
            transaction: { transactions: 18, errors: 1, error_pct: 5.5, avg_response_ms: 30, min_response_ms: 5, max_response_ms: 100 },
          },
          by_transaction: {
            Login: { transactions: 5, errors: 0, error_pct: 0, avg_response_ms: 10, min_response_ms: 5, max_response_ms: 20 },
            Browse: { transactions: 4, errors: 0, error_pct: 0, avg_response_ms: 20, min_response_ms: 10, max_response_ms: 35 },
            Checkout: { transactions: 9, errors: 1, error_pct: 11.1, avg_response_ms: 50, min_response_ms: 20, max_response_ms: 100 },
          },
        }
        mocks.archiveModel.selectedArchiveAction = 'Checkout'
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="time" initialPopulation="transaction" viewQuery="tx=Login,Browse" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        const archivedBtn = buttonByText(container, 'All archived events')
        if (archivedBtn) {
          await act(async () => archivedBtn.click())
          await flush()
        }
        const select = container.querySelector<HTMLSelectElement>('select[aria-label="Archived named transaction"], select[aria-label="Archived action"]')!
        expect(select).not.toBeNull()
        expect(Array.from(select.querySelectorAll('option')).map(o => o.value)).toEqual(['', 'Login', 'Browse'])
        expect(select.value).toBe('')
        expect(container.querySelector('.archive-drilldown-stats')).toBeNull()
      } finally {
        mocks.archiveModel.selectedArchiveAction = prevSelected
        mocks.archiveModel.hasArchive = prevHasArchive
        ;(mocks.archiveModel as { archivePopulation?: string }).archivePopulation = prevPop
      }
    })

    it('matches LatencyDistribution SLA to script/scenario SLAs on All transactions and mixed-SLA scopes', async () => {
      const prevHasArchive = mocks.archiveModel.hasArchive
      const prevPop = (mocks.archiveModel as { archivePopulation?: string }).archivePopulation
      const prevGetDist = mocks.api.getTestArchiveLatencyDistribution
      try {
        mocks.polling.test = buildTest('COMPLETE')
        mocks.archiveModel.hasArchive = true
        ;(mocks.archiveModel as { archivePopulation?: string }).archivePopulation = 'transaction'
        mocks.api.getTestArchiveLatencyDistribution.mockResolvedValue({
          population: 'transaction',
          count: 100,
          errors: 0,
          intervals: 2,
          quality: 'sketch',
          histogram: {
            edges_ms: [100, 200, 400, 800, 1600, 3200],
            counts: [10, 20, 40, 20, 10],
            series: [
              { name: 'Checkout', group: 'Orders', count: 50, counts: [5, 10, 20, 10, 5] },
              { name: 'InquireAccountProfile', group: 'Accounts', count: 50, counts: [5, 10, 20, 10, 5] },
            ],
          },
          percentile_curve: [{ p: 50, ms: 500 }, { p: 95, ms: 1400 }, { p: 99, ms: 2600 }],
        })

        // Uniform 2000 ms script/group SLA overrides goalConfig.p95_latency_ms (800 ms) even with no filter selected.
        const uniformBase = failingReport()
        mocks.archiveModel.archiveReport = {
          ...uniformBase,
          manifest: {
            ...uniformBase.manifest,
            provenance: {
              ...uniformBase.manifest?.provenance,
              goal_config: { p95_latency_ms: 800, max_error_pct: 1 },
              groups: [
                { name: 'Orders', transaction_response_time_sla_ms: 2000 },
                { name: 'Accounts', transaction_response_time_sla_ms: 2000 },
              ],
            },
          },
          metric_populations: {
            transaction: { transactions: 100, errors: 0, error_pct: 0, avg_response_ms: 500, min_response_ms: 100, max_response_ms: 2800 },
          },
          by_transaction: {
            Checkout: { transactions: 50, errors: 0, error_pct: 0, avg_response_ms: 450, min_response_ms: 100, max_response_ms: 1500 },
            InquireAccountProfile: { transactions: 50, errors: 0, error_pct: 0, avg_response_ms: 550, min_response_ms: 150, max_response_ms: 2800 },
          },
          by_group: {
            Orders: { transactions: 50, by_transaction: { Checkout: { transactions: 50 } } },
            Accounts: { transactions: 50, by_transaction: { InquireAccountProfile: { transactions: 50 } } },
          },
          sla_rows: {
            Checkout: { name: 'Checkout', volume: 50, p95_ms: 700, sla_ms: 800, has_sla: true, response_time_sla_ms: 2000, error_pct: 0, result: 'Pass', result_kind: 'pass' },
            InquireAccountProfile: { name: 'InquireAccountProfile', volume: 50, p95_ms: 1400, sla_ms: 800, has_sla: true, response_time_sla_ms: 2000, error_pct: 0, result: 'Pass', result_kind: 'pass' },
          },
        } as unknown as RunArchiveReport

        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="transaction" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ sla_ms: 2000 }), expect.anything())

        // Mixed SLAs (800 ms on Orders + 3000 ms script SLA on Accounts): All transactions omits sla_ms; tx=InquireAccountProfile requests sla_ms: 3000.
        mocks.api.getTestArchiveLatencyDistribution.mockClear()
        mocks.archiveModel.archiveReport = {
          ...mocks.archiveModel.archiveReport,
          manifest: {
            ...mocks.archiveModel.archiveReport.manifest,
            provenance: {
              ...mocks.archiveModel.archiveReport.manifest?.provenance,
              goal_config: { p95_latency_ms: 800, max_error_pct: 1 },
              groups: [
                { name: 'Orders', resolved_transaction_sla: null },
                {
                  name: 'Accounts',
                  resolved_transaction_sla: {
                    default_required_met_pct: 95,
                    transactions: {
                      InquireAccountProfile: { name: 'InquireAccountProfile', threshold_ms: 3000, required_met_pct: 95, threshold_source: 'script' },
                    },
                  },
                },
              ],
            },
          },
          sla_rows: {
            Checkout: { name: 'Checkout', volume: 50, p95_ms: 700, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
            InquireAccountProfile: { name: 'InquireAccountProfile', volume: 50, p95_ms: 1400, sla_ms: 800, has_sla: true, response_time_sla_ms: 3000, error_pct: 0, result: 'Pass', result_kind: 'pass' },
          },
        } as unknown as RunArchiveReport

        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="transaction" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.not.objectContaining({ sla_ms: expect.anything() }), expect.anything())
        expect(container.querySelector('[data-testid="latency-mixed-sla-note"]')?.textContent).toContain('SLAs vary by transaction')

        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="transaction" viewQuery="tx=InquireAccountProfile" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ name: 'InquireAccountProfile', sla_ms: 3000 }), expect.anything())

        // Auto-request row in "All recorded rows" must not inherit group RT SLA (2,000 ms), and case-differing tx selection keeps RT SLA.
        mocks.api.getTestArchiveLatencyDistribution.mockClear()
        mocks.archiveModel.archiveReport = {
          ...mocks.archiveModel.archiveReport,
          manifest: {
            ...mocks.archiveModel.archiveReport.manifest,
            transaction_response_time_sla_results: [
              { group: 'Orders', transaction: 'Checkout', threshold_ms: 2000, status: 'pass' },
            ],
            provenance: {
              ...mocks.archiveModel.archiveReport.manifest?.provenance,
              goal_config: { p95_latency_ms: 800, max_error_pct: 1 },
              groups: [{ name: 'Orders', transaction_response_time_sla_ms: 2000 }],
            },
          },
          by_transaction: {
            checkout: { transactions: 50, errors: 0, error_pct: 0, avg_response_ms: 450, min_response_ms: 100, max_response_ms: 1500 },
            'GET /auto': { origin: 'automatic_request', transactions: 50, errors: 0, error_pct: 0, avg_response_ms: 120, min_response_ms: 50, max_response_ms: 240 },
          },
          by_group: {
            Orders: {
              transactions: 100,
              by_transaction: {
                checkout: { transactions: 50 },
                'GET /auto': { origin: 'automatic_request', transactions: 50 },
              },
            },
          },
          sla_rows: {
            checkout: { name: 'checkout', volume: 50, p95_ms: 700, sla_ms: 800, has_sla: true, response_time_sla_ms: 2000, error_pct: 0, result: 'Pass', result_kind: 'pass' },
            'GET /auto': { name: 'GET /auto', volume: 50, p95_ms: 200, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
          },
        } as unknown as RunArchiveReport

        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="transaction" viewQuery="tx=GET+%2Fauto" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ name: 'GET /auto', sla_ms: 800 }), expect.anything())

        mocks.api.getTestArchiveLatencyDistribution.mockClear()
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="transaction" viewQuery="tx=checkout" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        await flush()
        expect(mocks.api.getTestArchiveLatencyDistribution).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ name: 'checkout', sla_ms: 2000 }), expect.anything())
      } finally {
        mocks.archiveModel.hasArchive = prevHasArchive
        ;(mocks.archiveModel as { archivePopulation?: string }).archivePopulation = prevPop
        mocks.api.getTestArchiveLatencyDistribution = prevGetDist
      }
    })
  })
})

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
  })
}

/** Opens the Review & sign-off drawer (editors only); its content renders in a dialog layer on the body. */
async function openReview(container: HTMLElement) {
  const opener = buttonByText(container, 'Review & sign-off')
  expect(opener).toBeTruthy()
  await act(async () => opener!.click())
  await flush()
}

/** Opens the details rail, which is collapsed until something is selected. */
async function openRail(container: HTMLElement) {
  const restore = container.querySelector<HTMLButtonElement>('.settings-right-rail-restore')
  expect(restore).toBeTruthy()
  await act(async () => restore!.click())
}

function buttonByText(root: HTMLElement, text: string) {
  return Array.from(root.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes(text))
}

async function changeTextarea(textarea: HTMLTextAreaElement | null, value: string) {
  expect(textarea).toBeTruthy()
  await act(async () => {
    const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
    if (textarea) setter?.call(textarea, value)
    textarea?.dispatchEvent(new Event('input', { bubbles: true }))
    textarea?.dispatchEvent(new Event('change', { bubbles: true }))
  })
}
