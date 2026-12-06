// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest'

import type { RunArchiveAnalysisResponse, RunArchiveReport, TestSummary } from '../types'
import RunReportPage from './RunReportPage'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useActiveTopbarContribution, type TopbarContribution } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import { rcaTestReportView, rcaTestResponse, rcaTestSummary } from './rca/rcaTestFixture'
import timeAnatomyFixture from './runReport/__fixtures__/timeAnatomyReport.json'

vi.mock('../hooks/apiClient', async (importOriginal) => ({
  ...await importOriginal<typeof import('../hooks/apiClient')>(),
  request: vi.fn().mockResolvedValue({ revision: 0, annotations: [] }),
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mocks = vi.hoisted(() => ({
  outcomeProps: {} as Record<string, unknown>,
  api: {
    getTestReportAnnotations: vi.fn(),
    getTest: vi.fn(),
    getTestManifest: vi.fn().mockResolvedValue(null),
    listTests: vi.fn().mockResolvedValue({ tests: [] }),
    getTestArchiveReport: vi.fn(),
    getTestArchiveAnalysis: vi.fn(),
    saveTestReportAnnotations: vi.fn(),
    pinComparisonBaseline: vi.fn(),
    downloadTestReport: vi.fn(),
    downloadTestReportFormat: vi.fn(),
    publishTestToPowerBI: vi.fn(),
    getPowerBIPublishStatus: vi.fn().mockResolvedValue({ configured: false }),
    getRootCauseAssessment: vi.fn(),
    getRootCauseAnalysis: vi.fn(),
    requestRootCauseAnalysis: vi.fn(),
    getTestArchiveExemplars: vi.fn(),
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
vi.mock('./useExecutionTestPolling', () => ({ useExecutionTestPolling: () => mocks.polling }))
vi.mock('./useExecutionArchiveModel', () => ({ useExecutionArchiveModel: () => mocks.archiveModel }))
vi.mock('./useExecutionArchiveSummaryHistory', () => ({
  useExecutionArchiveSummaryHistory: () => ({ archiveSummaryHistory: [], archiveSummaryError: '', archiveSummariesLoading: false }),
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
    status,
    explanation,
    onStatusChange,
    onExplanationChange,
    onSaveOverride,
    saving,
    disabled,
  }: {
    status: string
    explanation: string
    onStatusChange: (value: string) => void
    onExplanationChange: (value: string) => void
    onSaveOverride: (status: string, explanation: string) => Promise<boolean>
    saving: boolean
    disabled?: boolean
  }) => (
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
vi.mock('./runReport/RunReportKpiScorecard', () => ({ default: () => <section data-testid="kpis" /> }))
// The timeline shows the view state it was given, and reports a zoom window or a graph choice.
vi.mock('./runReport/SynchronizedTimeline', () => ({
  default: ({ viewState, onViewStateChange }: { viewState?: Record<string, unknown>; onViewStateChange?: (change: Record<string, unknown>) => void }) => (
    <section data-testid="timeline" data-view-state={JSON.stringify(viewState ?? null)}>
      <button type="button" onClick={() => onViewStateChange?.({ from: 60000, to: 120000 })}>Zoom timeline</button>
      <button type="button" onClick={() => onViewStateChange?.({ graphs: ['errors'], stage: undefined })}>Choose graphs</button>
      <button type="button" onClick={() => onViewStateChange?.({ txOnly: true, tx: Array.from({ length: 6 }, (_, index) => `Transaction ${index + 1} ${'x'.repeat(300)}`) })}>Select long transactions</button>
    </section>
  ),
}))
vi.mock('./runReport/TransactionSlaScoreboard', () => ({ default: ({ onSelectAction, reportFocus }: { onSelectAction: (name: string) => void; reportFocus?: string }) => <section data-testid="scoreboard" data-report-focus={reportFocus}><button onClick={() => onSelectAction('Checkout')}>Inspect Checkout SLA</button></section> }))
vi.mock('./runReport/RunReportDiagnostics', () => ({ default: ({ error }: { error?: string }) => <section data-testid="diagnostics">{error || ''}</section> }))
vi.mock('./runReport/BusinessKeyLookup', () => ({
  default: ({ onReplayIteration, onResultsReset }: { onReplayIteration?: (target: Record<string, unknown>) => void; onResultsReset?: () => void }) => <section data-testid="business-key-lookup">
    <input aria-label="Business key values" defaultValue="" />
    <button type="button" onClick={() => onReplayIteration?.({ group: 'g1', vuser_id: 4, vuser_lifetime: '99', iteration: 3, ordinal: 12, source: 'Business key' })}>Replay iteration</button>
    <button type="button" onClick={() => onResultsReset?.()}>Clear</button>
  </section>,
}))
vi.mock('./runReport/RunReportExportActions', () => ({ default: () => <section data-testid="exports" /> }))
vi.mock('./runReport/BrowserIntelligenceView', () => ({ default: ({ onOpenDiagnostics }: { onOpenDiagnostics: () => void }) => <section data-testid="browser-intelligence"><button onClick={onOpenDiagnostics}>Open root-cause analysis</button></section> }))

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
    mocks.api.saveTestReportAnnotations.mockResolvedValue({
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
  })

  it.each([true, false])('keeps terminal live-table reconciliation reachable in Execution with archive=%s', async archive => {
    const binding = { pool_id: '', alias: 'work', access_mode: 'live' as const, selection_strategy: 'manual' as const }
    mocks.polling.test = { ...buildTest('FAILED', archive), project_id: 'project', data_pools: [binding] }
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="execution" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[role="tabpanel"] [aria-label="Live data tables"]')).not.toBeNull()
    expect(container.textContent).toContain('No live tables yet.')
    mocks.polling.test = { ...mocks.polling.test, data_pools: [{ ...binding, access_mode: 'read_only', selection_strategy: 'sequential' }] }
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="execution" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[aria-label="Live data tables"]')).toBeNull()
  })

  it('switches from request metrics to named transactions when opening an SLA row', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, sla_rows: { Checkout: { name: 'Checkout', volume: 5, result_kind: 'na' } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialPopulation="action" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const population = () => Array.from(container.querySelectorAll('select')).find(select => select.parentElement?.textContent?.startsWith('Metric population'))!
    expect(population().value).toBe('action')
    await act(async () => buttonByText(container, 'Inspect Checkout SLA')!.click())
    expect(population().value).toBe('transaction')
    expect(mocks.archiveModel.onSelectedArchiveActionChange).toHaveBeenCalledWith('Checkout')
    expect(mocks.archiveModel.onSelectedArchiveGroupChange).toHaveBeenCalledWith('')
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
        <RunReportPage testId="run-1" initialSection="summary" onBack={onBack} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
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

      // The timeline draws its own zoom window: the page takes a step up with
      // the address, a moment later, rather than rendering for each one.
      await act(async () => buttonByText(container, 'Zoom timeline')!.click())
      expect(timelineView()).toEqual({ graphs: ['vusers', 'p99'], from: 1000, to: 2000, stage: true })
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

  it('shows the time anatomy after the SLA scoreboard only when the report has one', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const base = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, sla_rows: { Checkout: { name: 'Checkout', volume: 5, result_kind: 'na' } } }
    mocks.archiveModel.archiveReport = base as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[data-report-focus="time-anatomy"]')).toBeNull()
    mocks.archiveModel.archiveReport = { ...base, ...timeAnatomyFixture } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const panel = container.querySelector('[data-report-focus="time-anatomy"]')
    const scoreboard = container.querySelector('[data-testid="scoreboard"]')
    const actionSummary = container.querySelector('[data-report-focus="action-summary"]')
    expect(panel).toBeTruthy()
    expect(scoreboard).toBeTruthy()
    expect(actionSummary).toBe(scoreboard)
    if (!panel || !scoreboard) return
    expect(scoreboard.compareDocumentPosition(panel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(panel.querySelector('h2')?.textContent).toBe('Where the time goes')
  })

  it('opens the time anatomy from the Summary headline and selects its transaction', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, by_action: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, ...timeAnatomyFixture } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('.rr-anatomy-summary-line')?.textContent).toContain('Checkout: P95 tail is +440 ms vs median')
    const open = buttonByText(container, 'Open time anatomy')
    expect(open).toBeTruthy()
    if (!open) return
    await act(async () => open.click())
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'performance' }))
    expect(mocks.archiveModel.onSelectedArchiveGroupChange).toHaveBeenCalledWith('')
    expect(mocks.archiveModel.onSelectedArchiveActionChange).toHaveBeenCalledWith('Checkout')
    // The route answers with Performance: the panel's heading takes the focus.
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const population = Array.from(container.querySelectorAll('select')).find(select => select.parentElement?.textContent?.startsWith('Metric population'))
    expect(population?.value).toBe('transaction')
    expect(document.activeElement?.textContent).toBe('Where the time goes')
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
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const anatomy = container.querySelector('[data-report-focus="time-anatomy"]')
    const replay = container.querySelector('[data-report-focus="iteration-replay"]')
    const actionSummary = container.querySelector('[data-report-focus="action-summary"]')
    expect(replay?.querySelector('h2')?.textContent).toBe('Iteration replay')
    if (!anatomy || !replay || !actionSummary) throw new Error('panels missing')
    expect(actionSummary.compareDocumentPosition(anatomy) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(anatomy.compareDocumentPosition(replay) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    // The anatomy's P95 representative opens its own iteration.
    await act(async () => buttonByText(anatomy as HTMLElement, 'P95')?.click())
    await act(async () => buttonByText(document.body, 'Open iteration')?.click())
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(mocks.api.getTestArchiveIterationWaterfall).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ group: 'g1', vuser_id: 7, vuser_lifetime: '7349851234567890123', iteration: 12 }), expect.anything())
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'performance' }))
    expect(document.activeElement?.textContent).toBe('Iteration replay')
  })

  it('replays a business-key match under the lookup, keeping the lookup and its values', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, iterations: { schema: 'apexload.iteration_index.v1', iterations_total: 1, identities: 1, identity_quality: { lifetime: 1, legacy: 0, none_rows: 0 }, span: { samples: 1, p50_ms: 1, p95_ms: 1, max_ms: 1 }, truncated: false, representatives: [] } } as unknown as RunArchiveReport
    mocks.api.getTestArchiveIterationWaterfall.mockReturnValue(new Promise(() => {}))
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="diagnostics" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const lookup = container.querySelector('[data-testid="business-key-lookup"]')
    const input = lookup?.querySelector('input')
    if (!lookup || !input) throw new Error('lookup missing')
    input.value = 'ORD-1'
    onNavigateReport.mockClear()
    await act(async () => buttonByText(lookup as HTMLElement, 'Replay iteration')?.click())
    // Still on Diagnostics, the same lookup element with its typed value.
    expect(onNavigateReport).not.toHaveBeenCalled()
    expect(container.querySelector('[data-testid="business-key-lookup"]')).toBe(lookup)
    expect(input.value).toBe('ORD-1')
    const replay = container.querySelector('[data-report-focus="iteration-replay"]')
    expect(replay).toBeTruthy()
    expect(lookup.compareDocumentPosition(replay!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(mocks.api.getTestArchiveIterationWaterfall).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ vuser_lifetime: '99', iteration: 3, ordinal: 12 }), expect.anything())
    expect(document.activeElement?.textContent).toBe('Iteration replay')
    // Clearing or replacing the lookup's results closes the replay of its old match.
    await act(async () => buttonByText(lookup as HTMLElement, 'Clear')?.click())
    expect(container.querySelector('[data-report-focus="iteration-replay"]')).toBeNull()
  })

  it('closes a business-key replay when leaving Diagnostics drops the lookup and its matches', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, iterations: { schema: 'apexload.iteration_index.v1', iterations_total: 1, identities: 1, identity_quality: { lifetime: 1, legacy: 0, none_rows: 0 }, span: { samples: 1, p50_ms: 1, p95_ms: 1, max_ms: 1 }, truncated: false, representatives: [] } } as unknown as RunArchiveReport
    mocks.api.getTestArchiveIterationWaterfall.mockReturnValue(new Promise(() => {}))
    const page = (section: 'diagnostics' | 'performance') => <RunReportPage testId="run-1" initialSection={section} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(page('diagnostics')))
    const lookup = container.querySelector('[data-testid="business-key-lookup"]')
    await act(async () => buttonByText(lookup as HTMLElement, 'Replay iteration')?.click())
    expect(container.querySelector('[data-report-focus="iteration-replay"]')).toBeTruthy()
    await act(async () => root.render(page('performance')))
    await act(async () => root.render(page('diagnostics')))
    expect(container.querySelector('[data-testid="business-key-lookup"]')).toBeTruthy()
    expect(container.querySelector('[data-report-focus="iteration-replay"]')).toBeNull()
  })

  it('clears the SLA group filter when a transaction is picked in the time anatomy', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } }, ...timeAnatomyFixture } as unknown as RunArchiveReport
    mocks.archiveModel.selectedArchiveGroup = 'EU'
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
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
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('.rr-anatomy-summary-line')).toBeNull()
    expect(buttonByText(container, 'Open time anatomy')).toBeUndefined()
  })

  it('opens and focuses load impact inside Workload & SLAs for legacy section=load-impact links', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="load-impact" initialFocus="load-impact" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const loadImpact = container.querySelector<HTMLElement>('[data-report-focus="load-impact"]')!
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Workload & SLAs')
    expect(loadImpact.contains(document.activeElement)).toBe(true)
  })

  it('folds Load Impact inside Workload & SLAs for both deep links and bare Performance views', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" initialFocus="load-impact" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Workload & SLAs')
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
    const render = (population: 'action' | 'transaction') => <RunReportPage testId="run-1" initialSection="summary" initialPopulation={population} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(render('transaction')))
    const toggle = () => container.querySelector<HTMLButtonElement>('.run-report-group-breakdown-group button')!
    await act(async () => toggle().click())
    expect(toggle().getAttribute('aria-expanded')).toBe('false')
    await act(async () => root.render(render('action')))
    expect(toggle().getAttribute('aria-expanded')).toBe('true')
    expect(container.querySelector('.run-report-group-breakdown-item th')?.textContent).toBe('GET /')
  })

  it('canonicalizes legacy load-impact section links to the Performance tab and panel ARIA pair', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="load-impact" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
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
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const table = container.querySelector('[aria-label="Results by group and transaction"] table')!
    const rows = Array.from(table.querySelectorAll('tbody tr')).map(row => row.querySelector('th')?.textContent?.trim())
    expect(rows[0]).toBe('Whole run')
    expect(rows.slice(1)).toEqual([expect.stringContaining('Browse'), 'Login', expect.stringContaining('Buy'), 'Login'])
    expect(container.querySelector('[aria-label="Run KPI scorecard"]')).toBeNull()
    // The assessment (its own heading is the banner's) is not behind a disclosure.
    const assessment = container.querySelector('[data-testid="verdict"]')!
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
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const population = Array.from(container.querySelectorAll('select')).find(select => select.parentElement?.textContent?.startsWith('Metric population'))!
    expect(Array.from(population.options).map(option => option.textContent)).toEqual(['Requests (20)', 'Transactions (20)', 'All recorded rows (40)', 'Unclassified legacy records'])
    expect(population.value).toBe('transaction')
    const names = () => Array.from(container.querySelectorAll('[aria-label="Results by group and transaction"] tbody tr')).map(row => row.querySelector('th')?.textContent?.trim())
    // A failing automatic row nothing wraps opens Other requests, so the verdict's worst row is in view.
    expect(names()).toEqual(['Whole run', expect.stringContaining('Shop'), 'Login', '↳ Request: POST …/session_create', expect.stringContaining('Other requests (1)'), 'Pay_GET_z · Shop'])
    expect(container.querySelector(`[title="${auto}"]`)).not.toBeNull()
    expect(container.querySelector(`[aria-label="${auto}"]`)).not.toBeNull()
    // The group table names the population as the dropdown does.
    expect(container.querySelector('[aria-label="Results by group and transaction"]')?.textContent).toContain('Transactions · whole captured run.')

    await act(async () => { population.value = 'all-recorded-rows'; population.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(population.value).toBe('all-recorded-rows')
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ population: 'transaction' }))
    expect(names()).toEqual(['Whole run', expect.stringContaining('Shop'), 'Login', 'POST …/session_create', 'Pay_GET_z'])
    expect(container.querySelector('[aria-label="Results by group and transaction"]')?.textContent).toContain('All recorded rows · whole captured run.')
  })

  it('offers empty populations with their count, disabled, and keeps a chosen population in the URL', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 }, unknown: { transactions: 0 } } } as unknown as RunArchiveReport
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="performance" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    const population = Array.from(container.querySelectorAll('select')).find(select => select.parentElement?.textContent?.startsWith('Metric population'))!
    const unknown = Array.from(population.options).find(option => option.value === 'unknown')!
    expect(unknown.disabled).toBe(true)
    expect(unknown.textContent).toContain('(0 records)')
    // A report without transaction origins lists its rows as recorded, by the shared population names: no "All recorded rows" choice.
    expect(Array.from(population.options).map(option => option.textContent)).toEqual(['Requests / actions (10 records)', 'Named transactions (5 records)', 'Unclassified legacy records (0 records)'])
    await act(async () => { population.value = 'transaction'; population.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'performance', population: 'transaction' }))
    // Choosing a population keeps the reader on the section they were reading.
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Workload & SLAs')
  })

  it('opens the root cause from the Summary outcome cell', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, root_cause_view: rcaTestReportView(), root_cause_summary: rcaTestSummary() } as unknown as RunArchiveReport
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse())
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    // The Summary states the root cause once, in the outcome cell.
    expect(container.textContent).not.toContain('Root cause: Resource pressure is the leading hypothesis')
    const outcome = mocks.outcomeProps as { rootCauseSummary?: { top_hypothesis?: { id: string } }; onRootCause?: (action: string) => void }
    expect(outcome.rootCauseSummary?.top_hypothesis?.id).toBe('hypothesis-cpu')
    await act(async () => outcome.onRootCause?.('investigate'))
    expect(onNavigateReport).toHaveBeenLastCalledWith({
      lens: 'executive', compare: undefined, comparisonId: undefined, section: 'diagnostics',
      analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu', window: '2026-10-05T12:01:25.000Z~2026-10-05T12:06:55.000Z',
    })
    // With no cause supported the cell opens the run's largest changes.
    await act(async () => outcome.onRootCause?.('review'))
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'diagnostics', analysis: 'rca-1', hypothesis: undefined, focus: 'rca-changes' }))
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

  it('opens the Diagnostics root cause when the run has no completed analysis', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, root_cause_summary: rcaTestSummary({ state: 'none', analysis_id: undefined, outcome: undefined, top_hypothesis: undefined }) } as unknown as RunArchiveReport
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse({ state: 'none', analysis_id: undefined, assessment: undefined }))
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await act(async () => (mocks.outcomeProps as { onRootCause?: (action: string) => void }).onRootCause?.('open'))
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'diagnostics', analysis: undefined, focus: 'root-cause' }))
  })

  it('keeps root cause out of Summary and Diagnostics where the project does not present it', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    // Unpresented projects carry the v1 summary for exported reports only.
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {}, root_cause_view: rcaTestReportView({ source: 'v1', summary: 'Release SLA breached.', hypotheses: [] }) } as unknown as RunArchiveReport
    mocks.api.getRootCauseAssessment.mockResolvedValue(rcaTestResponse({ presented: false }))
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.textContent).not.toContain('Root cause:')
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="diagnostics" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.querySelector('[aria-label="Root cause"]')).toBeNull()
  })

  it('reopens a shared root-cause link at its analysis and hypothesis', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = { manifest: {}, overview: {} } as unknown as RunArchiveReport
    mocks.api.getRootCauseAnalysis.mockResolvedValue(rcaTestResponse())
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="diagnostics" initialRootCause={{ analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu' }}
      onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(mocks.api.getRootCauseAnalysis).toHaveBeenCalledWith('run-1', 'rca-1', expect.anything())
    expect(mocks.api.getRootCauseAssessment).not.toHaveBeenCalled()
    expect(container.querySelector('.rca-investigation')?.getAttribute('aria-label')).toBe('Investigation: Resource pressure')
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
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'execution' }))
  })

  it.each(['FAILED', 'COMPLETE', 'ABORTED'] as const)('keeps an unarchived %s run in the shared Results shell', async status => {
    mocks.polling.test = { ...buildTest(status, false), error: status === 'FAILED' ? 'Controller restarted before completion' : undefined }
    const render = (section: 'summary' | 'performance' | 'execution' | 'evidence') => <RunReportPage testId="run-1" initialSection={section} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(render('summary')))
    expect(container.querySelector('.run-report-title')?.textContent).toBe('Checkout Run')
    expect(container.querySelectorAll('.run-report-areas [role="tab"]')).toHaveLength(5)
    expect(container.querySelector('[data-testid="run-report-right-rail"]')).not.toBeNull()
    expect(container.textContent).toContain('Saved archive unavailable')
    if (status === 'FAILED') expect(container.textContent).toContain('Controller restarted before completion')
    expect(container.textContent).not.toContain('Customize view')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Check again')!.click() })
    expect(mocks.polling.checkArchiveAgain).toHaveBeenCalled()
    await act(async () => root.render(render('performance')))
    expect(container.textContent).toContain('No controller metric sample was retained')
    expect(container.querySelector('[data-testid="kpis"]')).toBeNull()
    await act(async () => root.render(render('execution')))
    expect(container.textContent).toContain('No interval history was retained')
    expect(container.textContent).toContain('No group configuration was retained')
    await act(async () => root.render(render('evidence')))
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
    expect(container.querySelector('[aria-label="Active baseline comparison"]')?.textContent).toContain('Comparing with Older archived baseline')
  })

  it('distinguishes an event retrieval error from an empty retained history and retries', async () => {
    mocks.polling.test = buildTest('FAILED', false)
    mocks.api.getTestManifest.mockRejectedValueOnce(new Error('Manifest service unavailable'))
    await act(async () => root.render(<RunReportPage testId="run-1" initialSection="execution" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    expect(container.textContent).toContain('Manifest service unavailable')
    expect(container.textContent).not.toContain('No lifecycle event history was retained')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Retry records')!.click() })
    expect(container.textContent).not.toContain('Manifest service unavailable')
    expect(container.textContent).toContain('No lifecycle event history was retained')
  })

  it('keeps Setup & evidence selected when a missing archive becomes available', async () => {
    mocks.polling.test = buildTest('FAILED', false)
    const render = () => <RunReportPage testId="run-1" initialSection="execution" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
    await act(async () => root.render(render()))
    mocks.polling.test = buildTest('FAILED', true)
    await act(async () => root.render(render()))
    expect(container.querySelector('.run-report-areas [aria-selected="true"]')?.textContent).toBe('Setup & evidence')
    expect(container.textContent).not.toContain('Saved archive unavailable')
    expect(container.querySelector('.run-report-title')?.textContent).toBe('Checkout Run')
  })

  it('includes Execution in keyboard navigation without navigating away', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    await act(async () => root.render(<RunReportPage testId="run-1" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
    await act(async () => container.querySelector('#result-tab-summary')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true })))
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'execution' }))
    expect(document.activeElement?.id).toBe('result-tab-execution')
    await act(async () => document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true })))
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'summary' }))
    expect(onOpenCommandCenter).not.toHaveBeenCalled()
  })

  it('offers the Browser area only for runs with browser evidence (BI-4)', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('#result-tab-browser')).toBeNull()
    // A run that pinned a browser policy offers it even without browser evidence.
    mocks.archiveModel.archiveReport = { manifest: { provenance: { policy_pins: [{ kind: 'telemetry_policy', id: 't' }] } }, overview: {} } as unknown as RunArchiveReport
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('#result-tab-browser')).toBeNull()
    // A journey policy, which any protocol may pin, is not a reason for one.
    mocks.archiveModel.archiveReport = { manifest: { provenance: { policy_pins: [{ kind: 'journey_policy', id: 'j' }] } }, overview: {} } as unknown as RunArchiveReport
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('#result-tab-browser')).toBeNull()
    // A Browser link to such a run falls back to Summary, a selected tab.
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="browser" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Summary')
    mocks.archiveModel.archiveReport = { manifest: { provenance: { policy_pins: [{ kind: 'browser_policy', id: 'p' }] } }, overview: {} } as unknown as RunArchiveReport
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('#result-tab-browser')).not.toBeNull()
    mocks.archiveModel.archiveReport = null
    mocks.polling.test = { ...buildTest('COMPLETE'), groups: [{ name: 'Shop', script_id: 's', script_name: 'Shop', protocol: 'browser', vusers: 1 }] }
    await act(async () => { root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="browser" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>) })
    expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Browser')
    expect(container.querySelector('[data-testid="browser-intelligence"]')).not.toBeNull()
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Open root-cause analysis')!.click() })
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'diagnostics' }))
  })

  it('restores the requested report section when navigation changes', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const render = (section: 'diagnostics' | 'evidence') => <NavigationGuardProvider><RunReportPage testId="run-1" initialSection={section} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>
    await act(async () => { root.render(render('diagnostics')) })
    expect(container.querySelector('.run-report-areas [role="tab"][aria-selected="true"]')?.textContent).toBe('Diagnostics')
    await act(async () => { root.render(render('evidence')) })
    expect(container.querySelector('.run-report-areas [role="tab"][aria-selected="true"]')?.textContent).toBe('Setup & evidence')
    // The population selector drives analysis sections only.
    expect(container.querySelector('[aria-label="Analysis context"]')).toBeNull()
  })

  it('keeps the current section until guarded navigation commits', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    const render = (section: 'summary' | 'execution') => <NavigationGuardProvider><RunReportPage testId="run-1" initialSection={section} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>
    await act(async () => { root.render(render('summary')) })
    await act(async () => { (container.querySelector('#result-tab-execution') as HTMLButtonElement).click() })
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'execution' }))
    // A canceled guard leaves the route prop unchanged.
    expect(container.querySelector('.run-report-areas [role="tab"][aria-selected="true"]')?.textContent).toBe('Summary')
    await act(async () => { root.render(render('execution')) })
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

  it('shows active baseline context strip and supports switching to Comparison or clearing baseline', async () => {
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

    const strip = container.querySelector('[aria-label="Active baseline comparison"]')
    expect(strip?.textContent).toContain('Comparing with Baseline')

    await act(async () => buttonByText(container, 'Change baseline')?.click())
    expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'comparison', compare: 'baseline-1' }))

    await act(async () => buttonByText(container, 'Clear baseline')?.click())
    expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ compare: undefined }))
    expect(container.querySelector('[aria-label="Active baseline comparison"]')).toBeNull()
  })

  it('disables verdict saving when report annotations cannot be loaded', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      verdict: { status: 'Pass', failed: false, conditional: false, explanation: 'Automated verdict' },
    } as RunArchiveReport
    mocks.api.getTestReportAnnotations.mockRejectedValue(new Error('annotations unavailable'))

    await act(async () => {
      root.render(<RunReportPage
        testId="run-1"
        onOpenCommandCenter={onOpenCommandCenter}

        onNavigateReport={onNavigateReport}
      />)
    })
    await flush()

    expect(buttonByText(container, 'Save verdict')?.disabled).toBe(true)
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('annotations unavailable')
    expect(mocks.api.saveTestReportAnnotations).not.toHaveBeenCalled()
  })

  it('preserves a verdict draft across a slow annotation load and guards lens changes', async () => {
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

            onNavigateReport={onNavigateReport}
          />
        </NavigationGuardProvider>,
      )
    })
    await flush()

    const explanation = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')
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
    expect(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('Analyst draft')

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
    expect(onNavigateReport).toHaveBeenCalledWith({ lens: 'engineer', compare: undefined, section: 'summary' })
  })

  it('does not apply an old-lens verdict save after the report lens changes', async () => {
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
    let resolveSave: ((value: Awaited<ReturnType<typeof mocks.api.saveTestReportAnnotations>>) => void) | undefined
    mocks.api.saveTestReportAnnotations.mockReturnValue(new Promise(resolve => { resolveSave = resolve }))
    const render = (initialLens: 'executive' | 'engineer') => (
      <NavigationGuardProvider>
        <RunReportPage
          testId="run-1"
          initialLens={initialLens}
          onOpenCommandCenter={onOpenCommandCenter}

          onNavigateReport={onNavigateReport}
        />
      </NavigationGuardProvider>
    )

    await act(async () => root.render(render('executive')))
    await flush()
    await changeTextarea(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Saving executive draft')
    await act(async () => buttonByText(container, 'Save verdict')?.click())
    await act(async () => root.render(render('engineer')))
    await flush()
    await act(async () => buttonByText(container, 'Export report')?.click())
    expect(document.body.querySelector('[data-testid="lens"]')?.textContent).toContain('engineer')
    expect(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('Engineer annotation')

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

    expect(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.value).toBe('Engineer annotation')
  })

  it('reuses an in-flight verdict save when guarded navigation saves the same draft', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      verdict: { status: 'Pass', failed: false, conditional: false, explanation: 'Automated verdict' },
    } as RunArchiveReport
    let resolveSave: ((value: Awaited<ReturnType<typeof mocks.api.saveTestReportAnnotations>>) => void) | undefined
    mocks.api.saveTestReportAnnotations.mockReturnValue(new Promise(resolve => { resolveSave = resolve }))

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RunReportPage
            testId="run-1"
            onOpenCommandCenter={onOpenCommandCenter}

            onNavigateReport={onNavigateReport}
          />
        </NavigationGuardProvider>,
      )
    })
    await flush()
    await changeTextarea(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'One durable draft')
    await act(async () => buttonByText(container, 'Save verdict')?.click())

    expect(mocks.api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]')?.disabled).toBe(true)

    await act(async () => buttonByText(container, 'Export report')?.click())
    await act(async () => buttonByText(document.body, 'Engineer lens')?.click())
    expect(document.body.textContent).toContain('Unsaved changes')
    await act(async () => buttonByText(document.body, 'Save changes')?.click())
    expect(mocks.api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)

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

    expect(onNavigateReport).toHaveBeenCalledWith({ lens: 'engineer', compare: undefined, section: 'summary' })
  })

  it('reloads and merges the latest commentary after a verdict revision conflict', async () => {
    mocks.polling.test = buildTest('COMPLETE')
    mocks.archiveModel.archiveReport = {
      verdict: { status: 'Pass', failed: false, conditional: false, explanation: 'Automated verdict' },
    } as RunArchiveReport
    mocks.api.getTestReportAnnotations
      .mockResolvedValueOnce({
        annotations: {
          test_id: 'run-1', profile: 'executive', title: 'Initial', prepared_by: '', executive_narrative: 'old narrative',
          section_comments: {}, verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'rev-1', updated_by: '', verdict_updated_at: 'verdict-rev-1',
        },
        sections: [],
      })
      .mockResolvedValueOnce({
        annotations: {
          test_id: 'run-1', profile: 'executive', title: 'Composer title', prepared_by: 'Other analyst', executive_narrative: 'newer narrative',
          section_comments: { decision: 'preserve me' }, verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'rev-2', updated_by: 'Other analyst', verdict_updated_at: 'verdict-rev-2',
        },
        sections: [],
      })
    mocks.api.saveTestReportAnnotations
      .mockRejectedValueOnce(Object.assign(new Error('revision conflict'), { status: 409 }))
      .mockResolvedValueOnce({
        annotations: {
          test_id: 'run-1', profile: 'executive', title: 'Composer title', prepared_by: 'Other analyst', executive_narrative: 'newer narrative',
          section_comments: { decision: 'preserve me' }, verdict_override: 'Fail', verdict_explanation: 'Analyst verdict', findings: [], updated_at: 'rev-3', updated_by: 'analyst',
        },
        sections: [],
      })

    await act(async () => {
      root.render(
        <RunReportPage
          testId="run-1"
          onOpenCommandCenter={onOpenCommandCenter}

          onNavigateReport={onNavigateReport}
        />,
      )
    })
    await flush()
    await changeTextarea(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Analyst verdict')
    await act(async () => buttonByText(container, 'Save verdict')?.click())
    await vi.waitFor(() => expect(mocks.api.saveTestReportAnnotations).toHaveBeenCalledTimes(2))

    expect(mocks.api.saveTestReportAnnotations.mock.calls[1][2]).toMatchObject({
      expected_updated_at: 'rev-2',
      title: 'Composer title',
      prepared_by: 'Other analyst',
      executive_narrative: 'newer narrative',
      section_comments: { decision: 'preserve me' },
      verdict_explanation: 'Analyst verdict',
      // A commentary retry must not adopt a verdict revision the analyst never saw.
      expected_verdict_updated_at: 'verdict-rev-1',
    })
  })

  it('avoids double-nested timeline annotation disclosures on Summary and keeps Raw evidence downloads always open on Setup', async () => {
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
            initialSection="summary"
            onOpenCommandCenter={onOpenCommandCenter}
            onNavigateReport={onNavigateReport}
          />,
        )
      })
      await flush()

      const annotationDetails = Array.from(container.querySelectorAll('details.run-report-disclosure')).filter(node =>
        node.textContent?.includes('Run timeline annotations'),
      )
      expect(annotationDetails).toHaveLength(1)
      expect(annotationDetails[0].querySelector('details')).toBeNull()

      await act(async () => {
        root.render(
          <RunReportPage
            testId="run-1"
            initialSection="evidence"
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
            initialSection="diagnostics"
            onOpenCommandCenter={onOpenCommandCenter}
            onNavigateReport={onNavigateReport}
          />,
        )
      })
      await flush()

      expect(container.querySelector('[data-testid="diagnostics"]')?.textContent).not.toContain('analysis endpoint unavailable')

      const lookupButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Lookup & forensics')
      expect(lookupButton).toBeTruthy()
      await act(async () => { lookupButton?.click() })
      await flush()

      expect(container.textContent).toContain('No browser VUsers')
      expect(container.textContent).not.toContain('Browser document lifecycle evidence')

      const pathHeading = Array.from(container.querySelectorAll('h2')).find(h => h.textContent === 'Execution path analysis')
      const browserSummary = Array.from(container.querySelectorAll('details.run-report-disclosure > summary')).find(s => s.textContent?.includes('Browser evidence'))
      expect(pathHeading && browserSummary).toBeTruthy()
      expect(pathHeading!.compareDocumentPosition(browserSummary!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

      // Clicking an SVG element inside [data-help-topic] updates the help topic cleanly.
      const pathHost = container.querySelector('[data-help-topic="execution-path-analysis"]')!
      const svgChild = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
      pathHost.appendChild(svgChild)
      await act(async () => { svgChild.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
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
      expect(onNavigateReport).toHaveBeenCalledWith(expect.objectContaining({ section: 'diagnostics', population: 'transaction' }))

      const lookupButtonAgain = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Lookup & forensics')
      await act(async () => { lookupButtonAgain?.click() })
      const edgeButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="archive-analysis-edges"] tbody .archive-analysis-row-select-btn'))
      const groupEdgeBtn = edgeButtons.find(btn => btn.getAttribute('aria-label')?.startsWith('Group to action:'))!
      await act(async () => { groupEdgeBtn.click() })
      const edgeRailCard = container.querySelector('[data-testid="run-report-rail-analysis"]')!
      const inspectEdgeEventsBtn = buttonByText(edgeRailCard as HTMLElement, 'Inspect events')!
      await act(async () => { inspectEdgeEventsBtn.click() })
      expect(onGroupSpy).toHaveBeenCalledWith('CheckoutGroup')
      expect(onActionSpy).toHaveBeenCalledWith('CreateOrder_POST')

      const lookupThird = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Lookup & forensics')
      await act(async () => { lookupThird?.click() })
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

  describe('confidence and audience in the header', () => {
    const coverageReport = () => ({
      manifest: { telemetry_validity_findings: [{ compliant: false, criterion: 'sample_age', summary: 'Sample age exceeded its budget.' }] },
      overview: {},
      metric_populations: { action: { transactions: 10 }, transaction: { transactions: 5 } },
      completeness: { score_pct: 85, status: 'needs_review', findings: [{ dimension: 'telemetry_gaps', severity: 'warning', penalty: 15, message: 'Interval summaries do not include telemetry health samples.' }] },
      error_patterns: [{ signature: 'HTTP 500', count: 2 }],
    }) as unknown as RunArchiveReport

    // The right rail keeps its Run summary rows until PT1.10 slims it, so the
    // count covers the main column: header, verdict and Summary.
    it('the Summary fixture contains the coverage percentage once in the main column (the right rail is unchanged until PT1.10)', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const main = container.querySelector<HTMLElement>('.run-report-main')!
      expect(main.querySelector('[aria-label="Results by group and transaction"]')).not.toBeNull()
      expect(main.textContent?.split('85%')).toHaveLength(2)
      expect(main.querySelector('.run-report-confidence summary')?.textContent).toBe('Confidence: Review — 85% evidence, 1 telemetry warning')
      expect(main.textContent).not.toContain('Evidence coverage is')
      // The Run outcome hands its coverage rows to the chip.
      expect(mocks.outcomeProps.confidenceLevel).toBe('review')
    })

    it('opens Setup & evidence from the Confidence chip', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      const chip = container.querySelector<HTMLElement>('.run-report-confidence')!
      expect(Array.from(chip.querySelectorAll('li'), item => item.textContent)).toEqual([
        'Telemetry gaps −15Interval summaries do not include telemetry health samples.',
        'TelemetrySample age exceeded its budget.',
      ])
      await act(async () => buttonByText(chip, 'Open Setup & evidence')!.click())
      expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'evidence' }))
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
      await act(async () => root.render(<NavigationGuardProvider><RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} /></NavigationGuardProvider>))
      await flush()
      const header = container.querySelector<HTMLElement>('.run-report-toolbar')!
      expect(header.querySelector('[data-testid="lens"]')?.textContent).toContain('executive')
      await act(async () => buttonByText(header, 'Audit lens')!.click())
      await flush()
      expect(onNavigateReport).toHaveBeenLastCalledWith(expect.objectContaining({ lens: 'audit', section: 'evidence' }))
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

    it('collapses Diagnostics cards for Executive and expands them for Engineer, with the same content', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      const page = (lens: 'executive' | 'engineer') => <RunReportPage testId="run-1" initialSection="diagnostics" initialLens={lens} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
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
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      mocks.api.getTestReportAnnotations.mockResolvedValue({
        annotations: {
          test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: 'Checkout held 41.9 TPS.', section_comments: {},
          verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'rev-1', updated_by: 'analyst', narrative_population: 'action',
        },
        sections: [],
      })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      // Named transactions is this report's default population; one request, made once it is known.
      expect(mocks.api.getTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(mocks.api.getTestReportAnnotations).toHaveBeenCalledWith('run-1', 'executive', { population: 'transaction' })
      const commentary = container.querySelector<HTMLElement>('.run-report-commentary-summary')!
      expect(commentary.textContent).toContain('Checkout held 41.9 TPS.')
      expect(commentary.textContent).toContain('written for Requests / actions')

      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" initialPopulation="action" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(mocks.api.getTestReportAnnotations).toHaveBeenLastCalledWith('run-1', 'executive', { population: 'action' })
      expect(container.querySelector('.run-report-commentary-summary')?.textContent).not.toContain('written for')
    })

    it('makes one annotations request on a population link, and one after a run change', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" initialPopulation="action" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(mocks.api.getTestReportAnnotations.mock.calls).toEqual([['run-1', 'executive', { population: 'action' }]])

      // Another run: the previous run's population choice is not used for it.
      mocks.polling.test = { ...buildTest('COMPLETE'), id: 'run-2' }
      await act(async () => root.render(<RunReportPage testId="run-2" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      expect(mocks.api.getTestReportAnnotations.mock.calls.filter(call => call[0] === 'run-2')).toEqual([['run-2', 'executive', { population: 'transaction' }]])
    })

    it('requests the commentary without a report once the report has not arrived, so a verdict can still be saved', async () => {
      vi.useFakeTimers()
      try {
        mocks.polling.test = buildTest('COMPLETE')
        mocks.archiveModel.archiveReport = null
        await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" initialPopulation="action" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        // The address names a population: no need to wait for the report.
        expect(mocks.api.getTestReportAnnotations.mock.calls).toEqual([['run-1', 'executive', { population: 'action' }]])

        mocks.api.getTestReportAnnotations.mockClear()
        await act(async () => root.render(<RunReportPage testId="run-2" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        mocks.polling.test = { ...buildTest('COMPLETE'), id: 'run-2' }
        await act(async () => root.render(<RunReportPage testId="run-2" initialSection="summary" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
        // None named: the report gets a moment to settle the default, then the server default is used.
        expect(mocks.api.getTestReportAnnotations).not.toHaveBeenCalled()
        await act(async () => { vi.advanceTimersByTime(1600) })
        expect(mocks.api.getTestReportAnnotations.mock.calls).toEqual([['run-2', 'executive', { population: undefined }]])
        await act(async () => { await Promise.resolve() })
        expect(buttonByText(container, 'Save verdict')?.disabled).toBe(false)
      } finally {
        vi.useRealTimers()
      }
    })

    it('a verdict save under a non-default population sends the narrative with that population', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      mocks.api.getTestReportAnnotations.mockResolvedValue({
        annotations: {
          test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: 'Requests held 83.8 per second.', section_comments: {},
          verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'rev-1', updated_by: '', narrative_population: 'action',
        },
        sections: [],
      })
      await act(async () => root.render(<RunReportPage testId="run-1" initialSection="summary" initialPopulation="action" onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />))
      await flush()
      await changeTextarea(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Verdict explanation"]'), 'Accepted for release')
      await act(async () => buttonByText(container, 'Save verdict')?.click())
      await flush()
      expect(mocks.api.saveTestReportAnnotations).toHaveBeenCalledWith('run-1', 'executive', expect.objectContaining({
        executive_narrative: 'Requests held 83.8 per second.',
        narrative_population: 'action',
      }))
    })

    it('keeps the contextual help open when only the audience changes', async () => {
      mocks.polling.test = buildTest('COMPLETE')
      mocks.archiveModel.archiveReport = coverageReport()
      const page = (lens: 'executive' | 'engineer') => <RunReportPage testId="run-1" initialSection="summary" initialLens={lens} onOpenCommandCenter={onOpenCommandCenter} onNavigateReport={onNavigateReport} />
      await act(async () => root.render(page('executive')))
      await flush()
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
})

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
  })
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
