import RunReportProjectPanels from './RunReportProjectPanels'
import MessagingProgressDiagnostics from './MessagingProgressDiagnostics'
import MessagingDiagnostics from './MessagingDiagnostics'
import RunReportLLMPanel from './RunReportLLMPanel'
import RunAnnotations from './RunAnnotations'
import BaselineComparisonWorkspace from './baselineComparison/BaselineComparisonWorkspace'
import type { ComparisonRow } from './baselineComparison/model'
import { useExecutionTestManifest } from './useExecutionTestManifest'
import RunExecutionDetails, { RunExecutionFacts, RetainedRunMetrics, RetainedRunDiagnostics } from './runReport/RunExecutionDetails'
import { executionFacts, recordedNumber } from './runReport/executionPresentation'
import StatusBadge from './StatusBadge'
import TestNotesDialog from './TestNotesDialog'
import TelemetryAcceptanceVerdict from './TelemetryAcceptanceVerdict'
import TelemetryStageDistributions from './TelemetryStageDistributions'
import { reportComparisonQualification } from './reportComparisonQualification'
import { OrchestrationReturn } from './OrchestrationReturn'
import { parseAppViewFromHash, scopeAppViewToWorkspace, viewToLocationHash, workspaceScopeForAppView, type ReportFocus, type ReportSection, type RootCauseRouteState } from '../appRouting'
import TabList from './ux/TabList'
import FieldHelpTip from './ux/FieldHelpTip'
import SegmentedControl from './ux/SegmentedControl'
import TestExecutionArchive from './TestExecutionArchive'
import LiveTablesPanel from './LiveTablesPanel'
import RunOutcomeSummary, { RunMetricPopulations } from './RunOutcomeSummary'
import { defaultReportPopulation, reportPopulationActions, reportPopulationOverview, populationLabels, type MetricPopulation } from './runReport/reportPresentation'
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type SyntheticEvent } from 'react'
import ReportBlockFrame from './runReport/blocks/ReportBlockFrame'
import type { CapturedViewFilterContext } from './runReport/blocks/describeCapturedView'
import { useReportDraft, useReportDraftPersistence } from './runReport/blocks/draftStore'
import { useRunProjectCanManageTests } from './runReport/useRunProjectAccess'
import type { BlockContext, CardBlockId } from './runReport/blocks/types'
import type { CardFrame } from './runReport/blocks/cardFrame'
import { CARD_LABELS } from './runReport/blocks/cardLabels'
import { anatomyStackReportAvailable, browserMetricsAvailable, connectionReportAvailable, deviceExperienceReportAvailable, llmReportAvailable, loadImpactHistoryAvailable, networkPhasesReportAvailable, resourcePeaksReportAvailable, runShapeHistoryAvailable, targetsReportAvailable } from './runReport/blocks/availability'
import LoadingState from './ux/LoadingState'
import LazyLoadBoundary from './LazyLoadBoundary'

import { isReportLens, type ReportLens } from '../appRouting'
import { useApi } from '../hooks/useApi'
import { useDatasetApi } from '../hooks/api/useDatasetApi'
import type { ReportAnnotations, RunArchiveErrorPattern, RunArchiveLoadLevelSummary, RunArchiveReport, TestSummary } from '../types'
import type { ArchiveLatencyDistribution, LatencyDistributionItemMeta } from '../types/latencyDistribution'
import type { IterationReplayTarget } from '../types/iterationReplay'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import { getErrorMessage } from '../utils/errorUtils'
import { isCompletedTestStatus, resolveTestStatus } from '../utils/testStatusUtils'
import { useExecutionArchiveModel, type ExecutionArchiveScope } from './useExecutionArchiveModel'
import { useExecutionArchiveResourceHistory } from './useExecutionArchiveResourceHistory'
import { useExecutionArchiveSummaryHistory } from './useExecutionArchiveSummaryHistory'
import { useExecutionTestPolling } from './useExecutionTestPolling'
import { useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { useHasTopbarContributionProvider, useTopbarContribution } from '../hooks/TopbarContributionProvider'
import RunReportDiagnostics from './runReport/RunReportDiagnostics'
import { rcaDraftGuards } from './rca/rcaDrafts'
import RootCausePanel, { type RcaHypothesisActions } from './rca/RootCausePanel'
import BusinessKeyLookup from './runReport/BusinessKeyLookup'
import { formatRcaWindow, rcaHypothesisWindow, rcaPatternHypotheses, rcaSignatureLabel, rcaTimelineOverlays, rcaToldHypothesis, type RcaSummaryAction } from './rca/rcaModel'
import { useRcaPhases } from './rca/useRcaPhases'
import type { TimelineOverlay } from './runReport/timelineOverlays'
import { useRootCauseAnalysis } from './rca/useRootCauseAnalysis'
import { rcaSummaryWithLatest, useRootCauseSummary } from './rca/useRootCauseSummary'
import { appendReportFinding, createRunAnnotation, rcaHypothesisAnnotation, rcaHypothesisFinding, rcaHypothesisNoteDraft } from './rca/rcaActions'
import { settingsHref } from './settingsNavigation'
import RunReportExportDialog from './runReport/RunReportExportDialog'
import RunReportLensSwitcher from './runReport/RunReportLensSwitcher'
import ConfidenceChip from './runReport/ConfidenceChip'
import { confidenceSummary } from './runReport/confidenceModel'
import { lensCardState, lensLandingSection, useReportLensExpansion, type LensArea } from './runReport/reportLensExpansion'
import RunReportKpiScorecard from './runReport/RunReportKpiScorecard'
import { REPORT_LENS_LABELS } from './runReport/reportLensLabels'
import RunArchiveCoverageNotice from './runReport/RunArchiveCoverageNotice'
import RunArchiveAvailabilitySummary from './runReport/RunArchiveAvailabilitySummary'
import RunReportGroupBreakdown from './runReport/RunReportGroupBreakdown'
import { linkedTransactionCount, parseReportViewState, reportLinkWithViewState, reportViewQuery, type ReportViewState } from './runReport/reportViewState'
import { ALL_RECORDED_ROWS_LABEL, COLLAPSED_POPULATION_LABELS, collapseTransactions, scriptOnlyHeadlineReport, scriptTransactionCount } from './runReport/transactionCollapseModel'
import { stageSummaryKey } from './runReport/groupBreakdownModel'
import RunReportVerdictBanner from './runReport/RunReportVerdictBanner'
import SynchronizedTimeline, { type TimelineAnnotation } from './runReport/SynchronizedTimeline'
import PhaseTimeHistogram from './runReport/charts/PhaseTimeHistogram'
import TimelineHeatmapCard, { type TimelineHeatmapTab } from './runReport/TimelineHeatmapCard'
import type { LoadImpactCellInspection } from './LoadImpactHeatmap'
import ReleaseReadinessSummary from './runReport/ReleaseReadinessSummary'
import ImportedDashboardPanels from './runReport/ImportedDashboardPanels'
import TransactionSlaScoreboard from './runReport/TransactionSlaScoreboard'
import RunReportFindings from './runReport/RunReportFindings'
import { insightsNotEvaluated, rankFindings, type FindingJump } from './runReport/findingsModel'
import SlaMarginChart from './runReport/charts/SlaMarginChart'
import { slaMarginRows } from './runReport/charts/slaMarginModel'
import RunShapeStrip from './runReport/charts/RunShapeStrip'
import GoalTargetComparisonChart from './GoalTargetComparisonChart'
import GoalAttainmentGroupTable from './GoalAttainmentGroupTable'
import { goalHistoryInWindow, REPORT_GOAL_TOLERANCE_PCT } from './goalTargetComparisonModel'
import { groupsPhrase, isoWindowPhrase, vusersPhrase } from './runReport/blocks/filterScope'
import ScalabilityCurve from './runReport/charts/ScalabilityCurve'
import { reportScalability } from './runReport/charts/scalabilityCurveModel'
import TimeAnatomyStack from './runReport/charts/TimeAnatomyStack'
import ConnectionCard from './runReport/charts/ConnectionCard'
import PayloadCard from './runReport/charts/PayloadCard'
import SectionTimeline from './runReport/SectionTimeline'
import { anatomyPhaseAverage } from './runReport/charts/phaseAveragesModel'
import LatencyDistribution from './runReport/charts/LatencyDistribution'
import { resolveLatencyDistributionItemSlaMs, resolveLatencyDistributionScopeSlaMs, type LatencyDistributionSlaInput } from './runReport/charts/latencyDistributionModel'
import ExemplarScatter from './runReport/charts/ExemplarScatter'
import { scoreboardGroups } from './runReport/charts/scoreboardGroupsModel'
import { timelineGraphsDefaultIn } from './runReport/timelineGraphModel'
import { runHasDeviceArea } from './deviceExperience/deviceLaneModel'
import { errorsState, noErrorsSentence } from './runReport/errorsModel'
import { monitorEvidenceCount, observingEvidenceTiers, systemUnderTestState } from './runReport/infrastructureModel'
import { defaultScriptTransaction } from './runReport/defaultTransactionModel'
import { headerEnvironment } from './runReport/reportTargetsModel'
import SlideOverDrawer from './ux/SlideOverDrawer'
import { confirmAction } from './ux/confirmAction'
import { expectedVerdictRevision as verdictRevisionToExpect, isVerdictConflict, withSavedVerdict } from './runReport/verdictRevision'
import { request } from '../hooks/apiClient'
import MetricSlaScoreboard from './runReport/MetricSlaScoreboard'
import { metricSlaResultsForReport } from './metricSlaModel'
import JourneyRiskPanel from './runReport/JourneyRiskPanel'
import BrowserIntelligenceView from './runReport/BrowserIntelligenceView'
import { deriveSlaMissPercentages } from './transactionChartSeries'
import { buildEffectiveSlaPoliciesByGroup, resolveArchiveProvenanceConfig, type TransactionSlaPolicyMap } from './testExecutionChartModel'
import TransactionTimeAnatomy from './runReport/TransactionTimeAnatomy'
import IterationReplay from './runReport/IterationReplay'
import ArchiveExemplarBrowser, { defaultEventSource, type EventSource } from './runReport/ArchiveExemplarBrowser'
import { formatMetric, reportTime } from './runReport/metricVocabulary'
import RunReportRightRail, { type RunReportInspectorSelection } from './runReport/RunReportRightRail'
import RunReportFiltersPanel, { type PopulationFilterOption } from './runReport/RunReportFiltersPanel'
import { getRunReportDefaultHelpTopic, getRunReportHelpTopic, type RunReportAreaKey } from './runReport/runReportHelpCatalog'
import {
  buildCompactVUserHeatmapModel,
  buildFilterCatalogItems,
  effectivePointVUsers,
  lookupCaseInsensitive,
  resolveSelectionGroups,
  scopeReportToSelectedItems,
  scopeTimelineHistory,
} from './runReport/runReportScopeModel'
import { timelineTimeWindow } from './runReport/timelineSampling'
import {
  alignBaselineTimeline,
  buildBaselineOverviewDiff,
  buildReportKpis,
  breachWindowsAsTimeline,
  reportKpiKey,
  serverBreachWindows,
  markLostIntervals,
  mergeTimelineHistory,
  slaRowsForReport,
} from './runReport/runReportModel'
import { baselineTimelineHistory, populationTimelineHistory, timelineCountBasis } from './runReport/timelinePopulationModel'
import { formatImportProvenanceSummary } from '../utils/importProvenance'
import './RunReportDisclosures.css'
import './RunReportPage.css'

// Opened on request only: the report builder (with its capture stage and the
// commentary editor, EX6.2) stays out of the page chunk.
const ReportBuilder = lazy(() => import('./ReportBuilder'))
// The Device area (MP4.2) loads with its first visit: lanes, step panel and
// player stay out of the page chunk.
const DeviceExperienceArea = lazy(() => import('./deviceExperience/DeviceExperienceArea'))

// A section's area is its id capitalized (time → Time).
type ReportArea = LensArea
type SetupSubView = 'runtime' | 'telemetry'

const RUN_REPORT_RIGHT_RAIL_COLLAPSED_KEY = 'apexload.runReport.rightRailCollapsed'
const EMPTY_STRING_LIST: string[] = []

const sectionForArea = (area: ReportArea) => area.toLowerCase() as ReportSection & RunReportAreaKey
const areaForSection = (section: ReportSection) => (section[0].toUpperCase() + section.slice(1)) as ReportArea
const AREA_LABELS: Partial<Record<ReportArea, string>> = { Time: 'Where time goes', Comparison: 'Baseline comparison', Setup: 'Setup & evidence' }
const ERROR_POPULATION_NAMES = { action: 'request', transaction: 'transaction', unknown: 'unclassified' } as const

/** How long a view-state change waits before it is written to the address. */
const VIEW_STATE_WRITE_DELAY_MS = 200
/** The population choice for the transaction rows as recorded (the page's own, not a report population). */
const ALL_RECORDED_ROWS = 'all-recorded-rows'

/** How long the commentary waits for a report that has not started loading before it is requested without one. */
const ANNOTATION_REPORT_WAIT_MS = 1500

interface Props {
  testId: string
  canManageTests?: boolean
  canPublishConfluence?: boolean
  // canManageProject lets a project admin approve business keys.
  canManageProject?: boolean
  initialLens?: ReportLens
  initialCompare?: string
  initialComparisonId?: string
  initialTransaction?: string
  initialPopulation?: MetricPopulation
  initialSection?: ReportSection
  /** Content an old archive-tab link named: opened and scrolled to once the report loads. */
  initialFocus?: ReportFocus
  initialRootCause?: RootCauseRouteState
  /**
   * The report's view state as the address holds it (appRouting's
   * reportViewQuery): timeline graphs, transaction scope and zoom window,
   * scoreboard sort and filter, load-stage view.
   */
  viewQuery?: string
  /** Writes the view state to the address, replacing the current history entry. */
  onViewQueryChange?: (testId: string, query: string) => void
  statusOverride?: string
  currentHash?: string
  onBack?: () => void
  onEditScript?: (scriptId: string, projectId?: string, returnTo?: string) => void
  onOpenScenario?: (scenarioId: string, projectId?: string, returnTo?: string) => void
  onOpenCommandCenter: (id?: string) => void
  onNavigateReport: (next: { lens?: ReportLens; compare?: string; comparisonId?: string; section?: ReportSection; transaction?: string; population?: MetricPopulation; focus?: ReportFocus } & RootCauseRouteState, options?: { retainedGuardIds?: readonly string[] }) => void
}

// runHasBrowserArea: the Browser area appears for runs with browser groups or
// document evidence, and for runs that pinned a browser policy (journey risk,
// which any protocol may pin, is on the Performance area otherwise).
function runHasBrowserArea(test: TestSummary, report: RunArchiveReport | null): boolean {
  return Boolean(test.groups?.some(group => group.protocol === 'browser') || report?.browser_documents || report?.browser_document_evidence !== undefined || report?.overview?.browser
    || report?.manifest?.provenance?.policy_pins?.some(pin => pin.kind === 'browser_policy'))
}

// runHasDeviceArea (deviceLaneModel): the Device area appears for a report
// with a device session, and for a run with an Appium group (its empty lane
// says why no session started).

function archiveReadyTest(test: TestSummary | null, status: string): TestSummary | null {
  if (!test || !isCompletedTestStatus(status)) return null
  return { ...test, status: status as TestSummary['status'] }
}

type VerdictDraft = { status: string; explanation: string }

/**
 * The population a saved narrative names: "Transactions" for script
 * transactions; a "transaction" recorded before EX5 stated every row's
 * figures, so it is named as an earlier population, never as a match.
 */
function narrativePopulationText(annotations: Pick<ReportAnnotations, 'narrative_population' | 'narrative_population_version'>): string {
  const population = annotations.narrative_population ?? ''
  if (population === 'script') return COLLAPSED_POPULATION_LABELS.transaction
  if (population === 'transaction' && !annotations.narrative_population_version) return 'an earlier population (all recorded rows)'
  return populationLabels[population as MetricPopulation] ?? population
}

function verdictDraftFrom(report: RunArchiveReport | null, annotations: ReportAnnotations | null): VerdictDraft {
  void report
  return { status: annotations?.verdict_override || '', explanation: annotations?.verdict_explanation || '' }
}

/**
 * The page's annotations with the shared verdict fields of annotations saved
 * under another audience: the same object when they did not change.
 */
function sharedVerdictFrom(current: ReportAnnotations, saved: ReportAnnotations): ReportAnnotations {
  const same = (current.verdict_override ?? '') === (saved.verdict_override ?? '')
    && (current.verdict_explanation ?? '') === (saved.verdict_explanation ?? '')
    && (current.verdict_updated_at ?? '') === (saved.verdict_updated_at ?? '')
  if (same) return current
  return {
    ...current,
    verdict_override: saved.verdict_override,
    verdict_explanation: saved.verdict_explanation,
    verdict_profile: saved.verdict_profile,
    verdict_updated_at: saved.verdict_updated_at,
    verdict_updated_by: saved.verdict_updated_by,
  }
}

function reviewDrawerLabel(canEdit: boolean): string {
  return canEdit ? 'Review & sign-off' : 'Commentary & notes'
}

export default function RunReportPage({
  testId,
  canManageTests = false,
  canPublishConfluence = false,
  canManageProject = false,
  initialLens,
  initialCompare,
  initialComparisonId,
  initialTransaction,
  initialPopulation,
  initialSection,
  initialFocus,
  initialRootCause,
  viewQuery,
  onViewQueryChange,
  statusOverride,
  currentHash,
  onBack,
  onEditScript,
  onOpenScenario,
  onOpenCommandCenter,
  onNavigateReport,
}: Props) {
  const api = useApi()
  const datasetApi = useDatasetApi()
  const { runGuarded } = useNavigationGuardRunner()
  const hasTopbarContributionProvider = useHasTopbarContributionProvider()
  const [activeLens, setActiveLens] = useState<ReportLens>(initialLens || 'executive')
  const [area, setAreaState] = useState<ReportArea>('Verdict')
  const [setupSubView, setSetupSubView] = useState<SetupSubView>('runtime')
  // The Compare bar's settings drawer, and whether the comparison workspace has
  // been opened for this run (it then stays mounted, so a draft survives).
  const [showCompareSettings, setShowCompareSettings] = useState(false)
  const [compareSettingsHost, setCompareSettingsHost] = useState<HTMLDivElement | null>(null)
  const [comparisonMounted, setComparisonMounted] = useState(false)
  const [showExport, setShowExport] = useState(false)
  const [showNotes, setShowNotes] = useState(false)
  const [showBuilder, setShowBuilder] = useState(false)
  const [builderLiveBlocks, setBuilderLiveBlocks] = useState<Array<{ block: string; view?: object }>>([])
  // The audience whose commentary the builder opens on ("Edit commentary" opens the page's).
  const [builderCommentaryLens, setBuilderCommentaryLens] = useState<ReportLens | undefined>(undefined)
  // The Review & sign-off drawer: the assessment form, commentary and timeline
  // annotations, off the reading surface. Not part of the address.
  const [showReview, setShowReview] = useState(false)
  const [annotationDraftDirty, setAnnotationDraftDirty] = useState(false)
  const [annotationsBusy, setAnnotationsBusy] = useState(false)
  const [populationChoice, setPopulationChoice] = useState<MetricPopulation | null>(null)
  const [compareId, setCompareId] = useState(initialCompare || '')
  const [rightRailCollapsed, setRightRailCollapsed] = useState(() => {
    const stored = readStoredString(RUN_REPORT_RIGHT_RAIL_COLLAPSED_KEY)
    if (stored === 'true' || stored === 'false') return stored === 'true'
    return typeof window !== 'undefined' ? window.innerWidth <= 1320 : true
  })
  const [inspectorSelection, setInspectorSelection] = useState<RunReportInspectorSelection | null>(null)
  const [detailsFocusTrigger, setDetailsFocusTrigger] = useState(0)
  const [filtersFocusTrigger, setFiltersFocusTrigger] = useState(0)
  const [helpFocusTrigger] = useState(0)
  const [activeHelpTopicId, setActiveHelpTopicId] = useState<string | null>(null)
  const [timeFormat, setTimeFormat] = useState<'elapsed' | 'clock'>('elapsed')

  const routeViewKey = `${testId}\n${reportViewQuery(parseReportViewState(viewQuery))}`
  const [viewState, setViewState] = useState<ReportViewState>(() => parseReportViewState(viewQuery))
  const viewStateRef = useRef(viewState)
  // Views some cards hold themselves, read when a card is added to a report:
  // the latency distribution's and scalability curve's modes, the Events
  // card's filters and the Infrastructure timeline's lanes.
  const latencyModeRef = useRef<string | undefined>(undefined)
  const scalabilityModeRef = useRef<string | undefined>(undefined)
  const exemplarsViewRef = useRef<object | undefined>(undefined)
  const infrastructureGraphsRef = useRef<string[] | undefined>(undefined)
  // Another run starts with none of them: the cards report their view again
  // (on mount, and on a new run) in their own effects, which run after this
  // layout effect, so nothing from the last run is read for this one.
  useLayoutEffect(() => {
    latencyModeRef.current = undefined
    scalabilityModeRef.current = undefined
    exemplarsViewRef.current = undefined
    infrastructureGraphsRef.current = undefined
  }, [testId])
  const syncedViewKey = useRef(routeViewKey)
  const viewWrite = useRef<{ timer?: number }>({})
  const onViewQueryChangeRef = useRef(onViewQueryChange)
  onViewQueryChangeRef.current = onViewQueryChange
  useEffect(() => {
    if (syncedViewKey.current === routeViewKey) return
    syncedViewKey.current = routeViewKey
    window.clearTimeout(viewWrite.current.timer)
    const next = parseReportViewState(routeViewKey.slice(routeViewKey.indexOf('\n') + 1))
    viewStateRef.current = next
    setViewState(next)
  }, [routeViewKey])
  useEffect(() => {
    const pending = viewWrite.current
    return () => window.clearTimeout(pending.timer)
  }, [])
  const changeViewState = useCallback((change: ReportViewState) => {
    const next: ReportViewState = { ...viewStateRef.current, ...change }
    for (const key of Object.keys(next) as (keyof ReportViewState)[]) if (next[key] === undefined) delete next[key]
    const query = reportViewQuery(next)
    viewStateRef.current = next
    syncedViewKey.current = `${testId}\n${query}`
    setViewState(next)
    window.clearTimeout(viewWrite.current.timer)
    viewWrite.current.timer = window.setTimeout(() => {
      onViewQueryChangeRef.current?.(testId, query)
    }, VIEW_STATE_WRITE_DELAY_MS)
  }, [testId])

  const toggleRightRail = useCallback(() => {
    setRightRailCollapsed(prev => {
      const next = !prev
      writeStoredString(RUN_REPORT_RIGHT_RAIL_COLLAPSED_KEY, next ? 'true' : 'false')
      return next
    })
  }, [])

  const bumpDetailsFocus = useCallback(() => {
    setDetailsFocusTrigger(prev => prev + 1)
  }, [])

  const handleMainInteraction = useCallback((event: SyntheticEvent<HTMLElement>) => {
    const target = event.target instanceof Element ? event.target : null
    const topicHost = target?.closest('[data-help-topic]')
    if (topicHost) {
      const topic = topicHost.getAttribute('data-help-topic')
      if (topic) setActiveHelpTopicId(topic)
    }
  }, [])

  const { test, error: testError, archiveCheckPending, archiveCheckError, checkArchiveAgain } = useExecutionTestPolling(testId, { stopOnTerminal: true })
  // The run's shared report draft (EX4.1): read for everyone, saved by the
  // editors of the run's own project (not the project the app has active).
  const canSaveReport = useRunProjectCanManageTests(test?.project_id || (test ? 'default' : undefined))
  // Editors of the run's own project review and sign off (the controller checks the same
  // rule on every verdict and annotation save); other readers read the same drawer.
  const canSignOff = canSaveReport
  const reviewLabel = reviewDrawerLabel(canSignOff)
  useReportDraftPersistence(testId, canSaveReport, { reread: true })
  const reportDraft = useReportDraft(testId, activeLens)
  const resolvedStatus = test ? resolveTestStatus(test, statusOverride ? { [test.id]: statusOverride } : {}) : ''
  const completed = isCompletedTestStatus(resolvedStatus)
  const archivedTest = useMemo(() => archiveReadyTest(test, resolvedStatus), [resolvedStatus, test])
  const manifestModel = useExecutionTestManifest(archivedTest)
  const { archiveSummaryHistory, archiveSummarySampled, archiveSummaryDownsampled, archiveSummaryError, archiveSummariesLoading } = useExecutionArchiveSummaryHistory(archivedTest)
  const { archiveResourceHistory, archiveResourceError, archiveResourcesLoading } = useExecutionArchiveResourceHistory(archivedTest)
  const [globalScopeGroupsState, setGlobalScopeGroupsState] = useState<{ settledFor: string; groups: string[] }>({ settledFor: '', groups: [] })
  const rawStartedAtMs = Date.parse(test?.started_at || '')
  const scopeOriginMs = Number.isFinite(rawStartedAtMs)
    ? rawStartedAtMs
    : (archiveSummaryHistory.find(point => Number.isFinite(point.timestampMs))?.timestampMs ??
       archiveResourceHistory.find(point => Number.isFinite(point.timestampMs))?.timestampMs)
  const txScopeInputKey = viewState.tx?.join('\u0001') ?? ''
  const expectedScopeSettlementKey = `${testId}\u0000${populationChoice ?? ''}\u0000${txScopeInputKey}`
  const scopeGroupsPending = Boolean(
    txScopeInputKey &&
    (viewState.vusersMin !== undefined || viewState.vusersMax !== undefined) &&
    globalScopeGroupsState.settledFor !== expectedScopeSettlementKey,
  )
  const globalArchiveScope = useMemo<ExecutionArchiveScope | undefined>(() => {
    const actionNames = viewState.tx?.length ? viewState.tx : undefined
    const timeFrom = scopeOriginMs !== undefined && viewState.from !== undefined ? new Date(scopeOriginMs + viewState.from).toISOString() : undefined
    const timeTo = scopeOriginMs !== undefined && viewState.to !== undefined ? new Date(scopeOriginMs + viewState.to).toISOString() : undefined
    const vusersMin = viewState.vusersMin
    const vusersMax = viewState.vusersMax
    const vuserGroups =
      txScopeInputKey !== '' &&
      globalScopeGroupsState.settledFor === expectedScopeSettlementKey &&
      globalScopeGroupsState.groups.length > 0
        ? globalScopeGroupsState.groups
        : undefined
    if (!actionNames && !timeFrom && !timeTo && vusersMin === undefined && vusersMax === undefined) return undefined
    return { actionNames, timeFrom, timeTo, vusersMin, vusersMax, vuserGroups, scopeGroupsPending }
  }, [
    expectedScopeSettlementKey,
    globalScopeGroupsState.groups,
    globalScopeGroupsState.settledFor,
    scopeGroupsPending,
    scopeOriginMs,
    txScopeInputKey,
    viewState.from,
    viewState.to,
    viewState.tx,
    viewState.vusersMax,
    viewState.vusersMin,
  ])
  // The report's release trend feeds Release readiness (and the exports read it too), so it is requested here.
  const archiveModel = useExecutionArchiveModel(archivedTest, true, compareId, populationChoice, globalArchiveScope)
  const rootCause = useRootCauseAnalysis(testId, initialRootCause?.analysis, Boolean(archivedTest?.archive))
  const shownTestID = useRef(testId)
  shownTestID.current = testId
  const reportRootCauseSummary = archiveModel.archiveReport?.root_cause_summary
  const rootCauseSummaryInput = useMemo(() => [...rootCause.ended, rootCause.response].reduce(rcaSummaryWithLatest, reportRootCauseSummary), [reportRootCauseSummary, rootCause.ended, rootCause.response])
  const liveRootCause = useRootCauseSummary(testId, rootCauseSummaryInput, rootCause.reload)
  const [annotationReload, setAnnotationReload] = useState(0)
  const rcaAssessment = rootCause.response?.presented ? rootCause.response.assessment : undefined
  const rcaPhases = useRcaPhases(testId, archiveModel.archiveReport, rcaAssessment?.detection, Boolean(rcaAssessment) && area === 'Performance')
  const timelineOverlays = useMemo(() => (rcaAssessment ? rcaTimelineOverlays(rcaAssessment, rcaPhases.phases) : undefined), [rcaAssessment, rcaPhases.phases])
  const [noteDraft, setNoteDraft] = useState('')

  const [annotations, setAnnotations] = useState<ReportAnnotations | null>(null)
  const [annotationsLoading, setAnnotationsLoading] = useState(false)
  const [annotationsError, setAnnotationsError] = useState('')
  const [savingAnnotations, setSavingAnnotations] = useState(false)
  // The last verdict save was refused because the assessment changed
  // elsewhere: the drawer offers to load the latest one.
  const [verdictConflict, setVerdictConflict] = useState(false)
  const [loadingLatestVerdict, setLoadingLatestVerdict] = useState(false)
  // Which "Load latest assessment" request owns loadingLatestVerdict: a
  // request outlived by a lens or run switch (or a newer one) leaves it alone.
  const latestVerdictGenerationRef = useRef(0)
  const [verdictDraft, setVerdictDraft] = useState<VerdictDraft>({ status: 'Conditional Pass', explanation: '' })
  const [verdictBaseline, setVerdictBaseline] = useState<VerdictDraft>({ status: 'Conditional Pass', explanation: '' })
  const verdictDraftRef = useRef(verdictDraft)
  const verdictBaselineRef = useRef(verdictBaseline)
  const verdictDirtyRef = useRef(false)
  const verdictRevisionRef = useRef(0)
  // The verdict revision (verdict_updated_at) the drawer's draft started from;
  // a save expects it, so a draft made stale by a save elsewhere (the builder,
  // another audience) conflicts instead of overwriting that save.
  const verdictDraftOriginRef = useRef<string | undefined>(undefined)
  const annotationsRef = useRef<ReportAnnotations | null>(null)
  const annotationRequestGenerationRef = useRef(0)
  const annotationSaveGenerationRef = useRef(0)
  const verdictSaveTailRef = useRef<Promise<void>>(Promise.resolve())
  const activeVerdictSaveRef = useRef<{ key: string; promise: Promise<boolean> } | null>(null)
  const activeLensRef = useRef(activeLens)
  const testIDRef = useRef(testId)
  const archiveReportRef = useRef(archiveModel.archiveReport)
  activeLensRef.current = activeLens
  testIDRef.current = testId
  archiveReportRef.current = archiveModel.archiveReport
  verdictDraftRef.current = verdictDraft
  verdictBaselineRef.current = verdictBaseline
  annotationsRef.current = annotations
  const verdictDirty = verdictDraft.status !== verdictBaseline.status || verdictDraft.explanation !== verdictBaseline.explanation
  verdictDirtyRef.current = verdictDirty
  const [baselineTest, setBaselineTest] = useState<TestSummary | null>(null)
  const [baselineReport, setBaselineReport] = useState<RunArchiveReport | null>(null)
  const [baselineError, setBaselineError] = useState('')
  const [baselineLoading, setBaselineLoading] = useState(false)

  const population = populationChoice || defaultReportPopulation(archiveModel.archiveReport)
  // Transactions read one row per script transaction (PT1.5); "All recorded
  // rows" is the transaction population as recorded, automatic per-request
  // rows included. The choice is the page's own, per run.
  const [allRecordedRows, setAllRecordedRows] = useState(false)
  useEffect(() => setAllRecordedRows(false), [testId])
  const transactionCollapse = useMemo(() => collapseTransactions(archiveModel.archiveReport), [archiveModel.archiveReport])
  const scriptTransactions = scriptTransactionCount(archiveModel.archiveReport)
  // Without script-only totals (no script rows at all) the recorded rows are the transactions.
  const canCollapseTransactions = transactionCollapse.basis !== 'none' && scriptTransactions !== undefined
  const collapsingTransactions = population === 'transaction' && !allRecordedRows && canCollapseTransactions
  // What the export routes are asked for: "script" for collapsed
  // Transactions, so an export of "All recorded rows" (transaction) counts
  // every row as the page does (EX5).
  const exportPopulation: MetricPopulation | 'script' = collapsingTransactions ? 'script' : population
  const recordedPopulations = archiveModel.archiveReport?.metric_populations
  // A report that can be collapsed reads Requests / Transactions / All recorded
  // rows (page-local names); any other keeps the shared population names.
  const pageLabels: Record<MetricPopulation, string> = canCollapseTransactions ? COLLAPSED_POPULATION_LABELS : populationLabels
  const populationChoices = (['action', 'transaction', 'unknown'] as const).flatMap(key => {
    const records = recordedPopulations?.[key]?.transactions
    return key === 'transaction' && canCollapseTransactions
      ? [{ value: key, label: pageLabels.transaction, records: scriptTransactions }, { value: ALL_RECORDED_ROWS, label: ALL_RECORDED_ROWS_LABEL, records }]
      : [{ value: key, label: pageLabels[key], records }]
  })
  const populationLabel = collapsingTransactions || population !== 'transaction' || !canCollapseTransactions ? pageLabels[population] : ALL_RECORDED_ROWS_LABEL
  const primaryCompareId = useMemo(() => compareId.split(',')[0]?.trim() || '', [compareId])
  const baselineReadyTest = useMemo(() => baselineTest && isCompletedTestStatus(baselineTest.status) ? baselineTest : null, [baselineTest])
  const { archiveSummaryHistory: baselineSummaryHistory, archiveSummariesLoading: baselineSummaryLoading } = useExecutionArchiveSummaryHistory(baselineReadyTest)

  useEffect(() => {
    verdictRevisionRef.current += 1
    const next = verdictDraftFrom(archiveReportRef.current, null)
    setAnnotations(null)
    setVerdictBaseline(next)
    setVerdictDraft(next)
    verdictDraftOriginRef.current = undefined
    setVerdictConflict(false)
    latestVerdictGenerationRef.current += 1
    setLoadingLatestVerdict(false)
  }, [activeLens, testId])

  useEffect(() => {
    const next = verdictDraftFrom(archiveModel.archiveReport, annotations)
    setVerdictBaseline(current => current.status === next.status && current.explanation === next.explanation ? current : next)
    if (!verdictDirtyRef.current) {
      verdictDraftOriginRef.current = annotations?.verdict_updated_at
      setVerdictDraft(current => current.status === next.status && current.explanation === next.explanation ? current : next)
    }
  }, [annotations, archiveModel.archiveReport])

  useEffect(() => {
    setActiveLens(initialLens && isReportLens(initialLens) ? initialLens : 'executive')
  }, [initialLens])

  useEffect(() => {
    setCompareId(initialCompare || '')
  }, [initialCompare, testId])

  useEffect(() => {
    setAreaState('Verdict')
    setSetupSubView('runtime')
    setShowCompareSettings(false)
    setComparisonMounted(false)
    setShowBuilder(false)
    setBuilderCommentaryLens(undefined)
    setShowExport(false)
    setShowReview(false)
    setAnnotationDraftDirty(false)
    setAnnotationsBusy(false)
    setInspectorSelection(null)
    setActiveHelpTopicId(null)
  }, [testId])

  // The population lives in the URL, so a shared link reopens the same view.
  // populationRunId names the run the population choice was last set for, so
  // the annotations request waits until the current run's is settled.
  const [populationRunId, setPopulationRunId] = useState('')
  useEffect(() => {
    setPopulationChoice(initialPopulation || null)
    setPopulationRunId(testId)
  }, [testId, initialPopulation])
  const appliedAnalysisSelection = useRef('')
  useEffect(() => {
    const stamp = JSON.stringify([testId, initialTransaction, initialPopulation, viewState.tx?.join('\u0001') ?? ''])
    if (!archiveModel.archiveReport || !initialTransaction || appliedAnalysisSelection.current === stamp) return
    if (archiveModel.archiveReport.manifest?.test_id && archiveModel.archiveReport.manifest.test_id !== testId) return
    if (viewState.tx?.length && !viewState.tx.includes(initialTransaction)) {
      appliedAnalysisSelection.current = stamp
      return
    }
    const stats = reportPopulationActions(archiveModel.archiveReport, initialPopulation || defaultReportPopulation(archiveModel.archiveReport))
    if (stats?.[initialTransaction]) archiveModel.onSelectedArchiveActionChange(initialTransaction)
    appliedAnalysisSelection.current = stamp
  }, [testId, initialTransaction, initialPopulation, archiveModel, viewState.tx])

  // The archive model opens on its busiest row, which under the collapsed
  // presentation (PT1.5) can be an automatic per-request row. The report opens
  // on its worst-failing script transaction instead, once per run and
  // population, unless the address named a transaction.
  const appliedDefaultTransaction = useRef('')
  // The run whose transaction the reader (or a link from the page) chose: the
  // default never replaces an explicit selection, whatever the population.
  const explicitSelectionRun = useRef('')
  const selectedArchiveAction = archiveModel.selectedArchiveAction
  const selectArchiveAction = archiveModel.onSelectedArchiveActionChange
  const selectedTxCount = viewState.tx?.length ?? 0
  useEffect(() => {
    const key = `${testId}\n${population}`
    if (!collapsingTransactions || initialTransaction || selectedTxCount > 0 || !selectedArchiveAction || appliedDefaultTransaction.current === key || explicitSelectionRun.current === testId) return
    appliedDefaultTransaction.current = key
    const preferred = defaultScriptTransaction(archiveModel.archiveReport, transactionCollapse)
    if (preferred && preferred !== selectedArchiveAction) selectArchiveAction(preferred)
  }, [archiveModel.archiveReport, collapsingTransactions, initialTransaction, population, selectArchiveAction, selectedArchiveAction, selectedTxCount, testId, transactionCollapse])

  const helpSectionKeyRef = useRef('')
  // The section the page itself last navigated to, until the address answers.
  const pageSectionRef = useRef('')
  useEffect(() => {
    const section = initialSection ?? lensLandingSection(initialLens && isReportLens(initialLens) ? initialLens : 'executive') ?? 'verdict'
    // Help follows the section and run; a lens change alone keeps it open.
    const sectionKey = `${testId}\n${initialSection ?? ''}`
    if (helpSectionKeyRef.current !== sectionKey) {
      helpSectionKeyRef.current = sectionKey
      setActiveHelpTopicId(null)
    }
    // A link or reload opens Setup on its runtime view, or on its telemetry
    // view for the Audit landing and links to evidence there; a section change
    // made on the page keeps the view the page chose.
    if (section === 'setup' && pageSectionRef.current !== 'setup') setSetupSubView(!initialSection || initialFocus === 'telemetry' ? 'telemetry' : 'runtime')
    pageSectionRef.current = ''
    setAreaState(areaForSection(section))
  }, [testId, initialSection, initialLens, initialFocus])

  const focusHandledRef = useRef('')

  // The app shell renders again whenever the top bar's content changes, and
  // hands this page a new onBack each time. A contribution keyed on that
  // function would register again on every render, which renders the shell
  // again: a loop that keeps the timeline's deferred window from ever drawing.
  const onBackRef = useRef(onBack)
  onBackRef.current = onBack
  const hasBack = Boolean(onBack)
  const hasTest = Boolean(test)
  const testName = test?.name
  const reportTopbarContribution = useMemo(() => ({
    id: 'run-report',
    title: testName || 'Run results',
    meta: resolvedStatus ? [{ id: 'run-status', label: resolvedStatus }] : undefined,
    secondaryActions: [
      ...(hasBack ? [{ id: 'back-to-results', label: 'Back to results', onClick: () => onBackRef.current?.(), tone: 'secondary' as const }] : []),
      ...(hasTest ? [{ id: 'run-notes', label: 'Run notes', onClick: () => setShowNotes(true), tone: 'secondary' as const }] : []),
    ],
    priority: 10,
  }), [hasBack, hasTest, resolvedStatus, testName])
  useTopbarContribution(reportTopbarContribution)

  useEffect(() => {
    if (!test) return
    if (!completed) {
      onOpenCommandCenter(testId)
    }
  }, [completed, onOpenCommandCenter, test, testId])

  // The commentary is generated for the page's population. Until the report
  // settles the default population the request waits (null), so it is made once.
  // A report or test still held from the previous run does not count.
  const currentReport = archiveModel.archiveReport && (!archiveModel.archiveReport.manifest?.test_id || archiveModel.archiveReport.manifest.test_id === testId) ? archiveModel.archiveReport : null
  const currentTest = test && test.id === testId ? test : null
  // A report that is not loading and has not arrived a moment after the run
  // is known does not hold the commentary back: it is then requested with the
  // address's population (the server default when none).
  const [annotationWaitOverFor, setAnnotationWaitOverFor] = useState('')
  const hasCurrentTest = Boolean(currentTest)
  useEffect(() => {
    if (!hasCurrentTest) return
    const timer = window.setTimeout(() => setAnnotationWaitOverFor(testId), ANNOTATION_REPORT_WAIT_MS)
    return () => window.clearTimeout(timer)
  }, [hasCurrentTest, testId])
  const reportPending = Boolean(currentTest?.archive) && !archiveModel.archiveError && (archiveModel.archiveLoading || annotationWaitOverFor !== testId)
  const pagePopulation: MetricPopulation | null | undefined = populationRunId !== testId || !currentTest
    ? null
    : populationChoice ?? (currentReport ? defaultReportPopulation(currentReport) : reportPending ? null : undefined)
  // The narrative is generated for what the page shows: script transactions
  // when it collapses them (EX5).
  const annotationPopulation: MetricPopulation | 'script' | null | undefined = pagePopulation === 'transaction' && collapsingTransactions ? 'script' : pagePopulation
  useEffect(() => {
    const requestGeneration = ++annotationRequestGenerationRef.current
    let cancelled = false
    setAnnotationsLoading(true)
    setAnnotationsError('')
    setAnnotations(null)
    if (annotationPopulation === null) return () => { cancelled = true }
    api.getTestReportAnnotations(testId, activeLens, { population: annotationPopulation })
      .then(response => {
        if (!cancelled && requestGeneration === annotationRequestGenerationRef.current) {
          setAnnotations(response.annotations)
        }
      })
      .catch(error => {
        if (!cancelled && requestGeneration === annotationRequestGenerationRef.current) {
          setAnnotations(null)
          setAnnotationsError(getErrorMessage(error, 'Unable to load report annotations'))
        }
      })
      .finally(() => {
        if (!cancelled && requestGeneration === annotationRequestGenerationRef.current) setAnnotationsLoading(false)
      })
    return () => {
      cancelled = true
      if (annotationRequestGenerationRef.current === requestGeneration) {
        annotationRequestGenerationRef.current += 1
      }
    }
  }, [activeLens, annotationPopulation, api, testId])

  useEffect(() => {
    if (!primaryCompareId || primaryCompareId === testId) {
      setBaselineTest(null)
      setBaselineReport(null)
      setBaselineError(primaryCompareId === testId ? 'Choose a different run as the baseline.' : '')
      setBaselineLoading(false)
      return
    }
    let cancelled = false
    setBaselineLoading(true)
    setBaselineReport(null)
    setBaselineTest(null)
    setBaselineError('')
    Promise.all([
      api.getTest(primaryCompareId),
      api.getTestArchiveReport(primaryCompareId, { includeReleaseTrend: false }),
    ]).then(([baseline, report]) => {
      if (cancelled) return
      setBaselineTest(baseline)
      setBaselineReport(report)
    }).catch(error => {
      if (cancelled) return
      setBaselineTest(null)
      setBaselineReport(null)
      setBaselineError(getErrorMessage(error, 'Unable to load comparison baseline'))
    }).finally(() => {
      if (!cancelled) setBaselineLoading(false)
    })
    return () => {
      cancelled = true
    }
  }, [api, primaryCompareId, testId])

  // The timeline's throughput and error rate count what the population counts
  // (audit N9): an archived interval's own rate counts each request twice,
  // as its script transaction and as the automatic per-request row.
  const timelineBasis = useMemo(
    () => timelineCountBasis(population, collapsingTransactions, archiveSummaryHistory),
    [archiveSummaryHistory, collapsingTransactions, population],
  )
  const scriptTransactionNames = useMemo(
    () => transactionCollapse.basis === 'none' ? [] : transactionCollapse.rows.map(row => row.name),
    [transactionCollapse],
  )
  const baselineScriptTransactionNames = useMemo(() => {
    const collapse = collapseTransactions(baselineReport)
    return collapse.basis === 'none' ? [] : collapse.rows.map(row => row.name)
  }, [baselineReport])
  const selectedItems = viewState.tx?.length ? viewState.tx : EMPTY_STRING_LIST
  const catalogItems = useMemo(
    () => buildFilterCatalogItems(archiveModel.archiveReport, population, archiveSummaryHistory, {
      scriptOnly: collapsingTransactions,
    }),
    [archiveModel.archiveReport, archiveSummaryHistory, collapsingTransactions, population],
  )
  const rawSelectionGroups = useMemo(
    () => resolveSelectionGroups(catalogItems, selectedItems),
    [catalogItems, selectedItems],
  )
  const selectionGroupsKey = rawSelectionGroups.groups.join('\u0001')
  const stableSelectedGroups = useMemo(
    () => (selectionGroupsKey ? selectionGroupsKey.split('\u0001') : EMPTY_STRING_LIST),
    [selectionGroupsKey],
  )
  const selectionGroups = useMemo(
    () => ({ ...rawSelectionGroups, groups: stableSelectedGroups }),
    [rawSelectionGroups, stableSelectedGroups],
  )
  useEffect(() => {
    if (!archiveModel.archiveReport) return
    setGlobalScopeGroupsState(prev =>
      prev.settledFor === expectedScopeSettlementKey && prev.groups.join('\u0001') === selectionGroupsKey
        ? prev
        : { settledFor: expectedScopeSettlementKey, groups: stableSelectedGroups },
    )
  }, [archiveModel.archiveReport, expectedScopeSettlementKey, selectionGroupsKey, stableSelectedGroups])

  const summaryOnlyHistory = useMemo(
    () => populationTimelineHistory(markLostIntervals(archiveSummaryHistory, archiveSummarySampled), timelineBasis, scriptTransactionNames),
    [archiveSummaryHistory, archiveSummarySampled, scriptTransactionNames, timelineBasis],
  )

  const baseTimelineHistory = useMemo(() => {
    // Lost intervals are marked before the resource samples join, so the
    // marking reads the summaries' own spacing.
    const merged = mergeTimelineHistory(summaryOnlyHistory, archiveResourceHistory)
    const aligned = (archiveModel.archiveReport?.metric_populations?.transaction?.transactions || 0) > 0 && (baselineReport?.metric_populations?.transaction?.transactions || 0) > 0
      ? alignBaselineTimeline(merged, baselineTimelineHistory(baselineSummaryHistory, timelineBasis, baselineScriptTransactionNames))
      : merged
    return deriveSlaMissPercentages(aligned)
  }, [archiveResourceHistory, baselineSummaryHistory, archiveModel.archiveReport, baselineReport, timelineBasis, baselineScriptTransactionNames, summaryOnlyHistory])

  const summaryProjectedHistory = useMemo(
    () => scopeTimelineHistory(summaryOnlyHistory, {
      selectedNames: selectedItems,
      selectedGroups: selectionGroups.groups,
    }),
    [selectedItems, selectionGroups.groups, summaryOnlyHistory],
  )

  const itemProjectedHistory = useMemo(
    () => scopeTimelineHistory(baseTimelineHistory, {
      selectedNames: selectedItems,
      selectedGroups: selectionGroups.groups,
    }),
    [baseTimelineHistory, selectedItems, selectionGroups.groups],
  )

  const filterTimelineHistory = summaryProjectedHistory.length > 0 ? summaryProjectedHistory : itemProjectedHistory

  const [windowStartIndex, windowEndIndex] = useMemo<[number, number]>(() => {
    if (filterTimelineHistory.length === 0) return [0, 0]
    const last = filterTimelineHistory.length - 1
    if (viewState.from === undefined && viewState.to === undefined) return [0, last]
    const firstTs = filterTimelineHistory[0]?.timestampMs
    const lastTs = filterTimelineHistory[last]?.timestampMs
    const origin = scopeOriginMs ?? firstTs
    if (origin === undefined || firstTs === undefined || lastTs === undefined) return [0, last]
    const startTarget = viewState.from === undefined ? firstTs : origin + viewState.from
    const endTarget = viewState.to === undefined ? lastTs : origin + viewState.to
    const matched = timelineTimeWindow(filterTimelineHistory, Math.max(firstTs, startTarget), Math.min(lastTs, endTarget), origin)
    return matched ?? [0, last]
  }, [filterTimelineHistory, scopeOriginMs, viewState.from, viewState.to])

  const windowedWithoutVUsers = useMemo(
    () => (filterTimelineHistory.length > 0 ? filterTimelineHistory.slice(windowStartIndex, windowEndIndex + 1) : []),
    [filterTimelineHistory, windowEndIndex, windowStartIndex],
  )

  const vuserHeatmap = useMemo(
    () => buildCompactVUserHeatmapModel(windowedWithoutVUsers, {
      vusersMin: viewState.vusersMin,
      vusersMax: viewState.vusersMax,
      maxBuckets: 10,
    }),
    [viewState.vusersMax, viewState.vusersMin, windowedWithoutVUsers],
  )

  const timelineHistory = useMemo(
    () => scopeTimelineHistory(baseTimelineHistory, {
      selectedNames: selectedItems,
      selectedGroups: selectionGroups.groups,
      vusersMin: viewState.vusersMin,
      vusersMax: viewState.vusersMax,
    }),
    [baseTimelineHistory, selectedItems, selectionGroups.groups, viewState.vusersMax, viewState.vusersMin],
  )

  const timelineFilterIsSubset = selectedItems.length > 0
  const catalogItemNames = useMemo(() => catalogItems.map(item => item.name), [catalogItems])
  const timelineFilterTransactions = selectedItems.length > 0 ? selectedItems : catalogItemNames
  // The groups the timeline splits by with nothing selected.
  const timelineAllGroups = useMemo(() => {
    if (selectionGroups.allKnownGroups.length > 0) return selectionGroups.allKnownGroups
    const configured = test?.groups?.map(group => group.name).filter(Boolean) ?? []
    return configured.length > 0 ? Array.from(new Set(configured)) : EMPTY_STRING_LIST
  }, [selectionGroups.allKnownGroups, test?.groups])
  const timelineFilterGroups = selectedItems.length > 0 ? selectionGroups.groups : timelineAllGroups

  // The history as recorded (every transaction row, no lost-interval markers)
  // for the cards that read it on their own terms and do not follow the
  // population: Load impact's TPS by load level, the root cause analysis, the
  // project's monitor panels and the execution details.
  const recordedTimelineHistory = useMemo(
    () => scopeTimelineHistory(
      deriveSlaMissPercentages(mergeTimelineHistory(archiveSummaryHistory, archiveResourceHistory)),
      {
        selectedNames: [],
        selectedGroups: selectionGroups.groups,
        vusersMin: viewState.vusersMin,
        vusersMax: viewState.vusersMax,
      },
    ),
    [archiveResourceHistory, archiveSummaryHistory, selectionGroups.groups, viewState.vusersMax, viewState.vusersMin],
  )

  const phaseHistogramHistory = useMemo(
    () => scopeTimelineHistory(archiveSummaryHistory, {
      selectedNames: [],
      selectedGroups: [],
      vusersMin: viewState.vusersMin,
      vusersMax: viewState.vusersMax,
    }),
    [archiveSummaryHistory, viewState.vusersMax, viewState.vusersMin],
  )

  const scopeWindowOrigin = scopeOriginMs ?? itemProjectedHistory.find(point => Number.isFinite(point.timestampMs))?.timestampMs
  const scopeFromIso = scopeWindowOrigin !== undefined && viewState.from !== undefined ? new Date(scopeWindowOrigin + viewState.from).toISOString() : undefined
  const scopeToIso = scopeWindowOrigin !== undefined && viewState.to !== undefined ? new Date(scopeWindowOrigin + viewState.to).toISOString() : undefined
  const hasServerWindowScope = Boolean(scopeFromIso || scopeToIso || viewState.vusersMin !== undefined || viewState.vusersMax !== undefined)
  const serverScopeKey = [
    testId,
    scopeFromIso ?? '',
    scopeToIso ?? '',
    viewState.vusersMin ?? '',
    viewState.vusersMax ?? '',
    selectionGroups.groups.join('\u0001'),
  ].join('\u0000')
  const [windowedReportState, setWindowedReportState] = useState<{ key: string; report: RunArchiveReport | null; loading: boolean; error: string }>({
    key: '',
    report: null,
    loading: false,
    error: '',
  })
  useEffect(() => {
    if (!archiveModel.archiveReport || !hasServerWindowScope) {
      setWindowedReportState(prev => (prev.key === '' && prev.report === null && !prev.loading && !prev.error ? prev : { key: '', report: null, loading: false, error: '' }))
      return
    }
    const abort = new AbortController()
    setWindowedReportState(prev => ({
      key: serverScopeKey,
      report: prev.key === serverScopeKey ? prev.report : null,
      loading: true,
      error: '',
    }))
    const groupsSnapshot = selectionGroups.groups
    const timer = window.setTimeout(() => {
      Promise.resolve(
        api.getTestArchiveReport(
          testId,
          {
            includeReleaseTrend: false,
            from: scopeFromIso,
            to: scopeToIso,
            vusersMin: viewState.vusersMin,
            vusersMax: viewState.vusersMax,
            vuserGroups: groupsSnapshot.length > 0 ? groupsSnapshot : undefined,
            signal: abort.signal,
          },
        ),
      )
        .then(scoped => {
          if (abort.signal.aborted || !scoped || !scoped.overview) return
          setWindowedReportState({ key: serverScopeKey, report: scoped, loading: false, error: '' })
        })
        .catch((reason: unknown) => {
          if (abort.signal.aborted) return
          setWindowedReportState(prev => ({
            ...prev,
            key: serverScopeKey,
            loading: false,
            error: reason instanceof Error && reason.message ? reason.message : 'Unable to load the filtered report slice; showing whole-run totals instead.',
          }))
        })
    }, 250)
    return () => {
      window.clearTimeout(timer)
      abort.abort()
    }
    // serverScopeKey encodes scopeFromIso, scopeToIso, vusersMin, vusersMax, and selectionGroups.groups stably.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, archiveModel.archiveReport, hasServerWindowScope, serverScopeKey, testId])

  const distributionPopulation = collapsingTransactions ? 'script' : population
  const distScopeKey = [
    testId,
    distributionPopulation,
    selectedItems.join('\u0001'),
    scopeFromIso ?? '',
    scopeToIso ?? '',
    viewState.vusersMin ?? '',
    viewState.vusersMax ?? '',
    selectionGroups.groups.join('\u0001'),
  ].join('\u0000')
  const [mergedDistState, setMergedDistState] = useState<{ key: string; data: ArchiveLatencyDistribution | null }>({
    key: '',
    data: null,
  })
  const handleDistributionLoaded = useCallback((dist: ArchiveLatencyDistribution | null) => {
    setMergedDistState({ key: distScopeKey, data: dist })
  }, [distScopeKey])
  const matchedDistribution = mergedDistState.key === distScopeKey ? mergedDistState.data : null

  const hasArchivedRun = Boolean(test?.archive)
  useEffect(() => {
    if (!hasArchivedRun || selectedItems.length <= 1 || area === 'Performance' || mergedDistState.key === distScopeKey) return
    const controller = new AbortController()
    api.getTestArchiveLatencyDistribution(
      testId,
      {
        population: distributionPopulation === 'unknown' ? undefined : distributionPopulation,
        names: selectedItems,
        from: scopeFromIso,
        to: scopeToIso,
        vusers_min: viewState.vusersMin,
        vusers_max: viewState.vusersMax,
        vuser_group: selectionGroups.groups.length > 0 ? selectionGroups.groups : undefined,
      },
      { signal: controller.signal },
    )
      .then(data => {
        if (!controller.signal.aborted) setMergedDistState({ key: distScopeKey, data })
      })
      .catch(() => {
        if (!controller.signal.aborted) setMergedDistState({ key: distScopeKey, data: null })
      })
    return () => controller.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, area, distScopeKey, hasArchivedRun, mergedDistState.key, selectedItems.length, testId])

  const scopedPeakActiveVUsers = useMemo(() => {
    const scopeChangesVUsers =
      selectionGroups.isSubset ||
      viewState.from !== undefined ||
      viewState.to !== undefined ||
      viewState.vusersMin !== undefined ||
      viewState.vusersMax !== undefined
    if (!scopeChangesVUsers || windowedWithoutVUsers.length === 0) return undefined
    let sawObservedVUsers = false
    let peak: number | undefined
    for (const point of windowedWithoutVUsers) {
      if (!point || point.isGapBoundary || typeof point.vusers !== 'number' || !Number.isFinite(point.vusers)) continue
      sawObservedVUsers = true
      const vusers = effectivePointVUsers(point, selectionGroups.groups)
      if (viewState.vusersMin !== undefined && vusers < viewState.vusersMin) continue
      if (viewState.vusersMax !== undefined && vusers > viewState.vusersMax) continue
      peak = peak === undefined ? vusers : Math.max(peak, vusers)
    }
    return peak ?? (sawObservedVUsers ? 0 : undefined)
  }, [selectionGroups.groups, selectionGroups.isSubset, viewState.from, viewState.to, viewState.vusersMax, viewState.vusersMin, windowedWithoutVUsers])

  const activeServerReport = hasServerWindowScope && windowedReportState.key === serverScopeKey && windowedReportState.report
    ? windowedReportState.report
    : archiveModel.archiveReport
  const scopedReport = useMemo(
    () => scopeReportToSelectedItems(activeServerReport, selectedItems, population, {
      mergedDistribution: matchedDistribution,
      peakActiveVUsersOverride: scopedPeakActiveVUsers,
    }),
    [activeServerReport, matchedDistribution, population, scopedPeakActiveVUsers, selectedItems],
  )
  const scopedArchiveActionEntries = useMemo(() => {
    const targetReport = scopedReport ?? archiveModel.archiveReport
    if (!targetReport) return archiveModel.archiveActionEntries
    const stats = reportPopulationActions(targetReport, archiveModel.archivePopulation ?? population)
    if (!stats) return []
    const entries = Object.entries(stats).sort((a, b) => b[1].transactions - a[1].transactions)
    if (selectedItems.length === 0) return entries
    const allowed = new Set(selectedItems)
    const allowedLower = new Set(selectedItems.map(item => item.trim().toLowerCase()).filter(Boolean))
    return entries.filter(([name]) => allowed.has(name) || allowedLower.has(name.trim().toLowerCase()))
  }, [archiveModel.archiveActionEntries, archiveModel.archivePopulation, archiveModel.archiveReport, population, scopedReport, selectedItems])
  const scopedSelectedArchiveAction = useMemo(() => {
    const selected = archiveModel.selectedArchiveAction
    if (!selected) return ''
    const selectedLower = selected.trim().toLowerCase()
    const inSelectedItems = selectedItems.length === 0 || selectedItems.some(
      item => item === selected || item.trim().toLowerCase() === selectedLower,
    )
    if (!inSelectedItems) return ''
    const matchedEntry = scopedArchiveActionEntries.find(
      ([name]) => name === selected || name.trim().toLowerCase() === selectedLower,
    )
    return matchedEntry?.[0] ?? ''
  }, [archiveModel.selectedArchiveAction, scopedArchiveActionEntries, selectedItems])
  const scopedSelectedAnatomyAction = useMemo(() => {
    const selected = archiveModel.selectedArchiveAction
    if (!selected || selectedItems.length === 0) return selected
    const selectedLower = selected.trim().toLowerCase()
    const inSelectedItems = selectedItems.some(
      item => item === selected || item.trim().toLowerCase() === selectedLower,
    )
    return inSelectedItems ? (scopedSelectedArchiveAction || selected) : ''
  }, [archiveModel.selectedArchiveAction, scopedSelectedArchiveAction, selectedItems])
  const scopedTransactionCollapse = useMemo(() => collapseTransactions(scopedReport), [scopedReport])
  const pageCollapse = collapsingTransactions ? scopedTransactionCollapse : undefined

  const isReportScoped = Boolean(scopedReport?.interval_scope || selectedItems.length > 0)
  const { goalConfig, groups: provenanceGroups } = useMemo(
    () => resolveArchiveProvenanceConfig(scopedReport?.manifest, test?.groups),
    [scopedReport?.manifest, test?.groups],
  )
  // The run's groups by name, so the calibration chip leaves out receipts of
  // groups the run did not have. Receipts are keyed by name: without every
  // group's name nothing is left out.
  const goalCalibrationGroupNames = useMemo(
    () => provenanceGroups?.length && provenanceGroups.every(group => Boolean(group.name)) ? provenanceGroups.map(group => group.name) : undefined,
    [provenanceGroups],
  )
  // The goal chart judges what the archive judged: the raw interval
  // summaries, whose tps is passed business transactions (the timeline's
  // history is rebased to the selected population and joined with resource
  // samples, which would disagree with the attainment figures beside it),
  // narrowed to the interval scope the report's figures really cover, so the
  // chart, its tiles and the group table read the same window.
  const goalIntervalScope = scopedReport?.interval_scope
  const goalComparisonHistory = useMemo(() => {
    const fromMs = goalIntervalScope?.from ? Date.parse(goalIntervalScope.from) : Number.NaN
    const toMs = goalIntervalScope?.to ? Date.parse(goalIntervalScope.to) : Number.NaN
    // Absolute bounds: an origin of 0 makes the elapsed bounds the instants themselves.
    return goalHistoryInWindow(archiveSummaryHistory, {
      originMs: 0,
      fromMs: Number.isFinite(fromMs) ? fromMs : undefined,
      toMs: Number.isFinite(toMs) ? toMs : undefined,
      vusersMin: goalIntervalScope?.vusers_min,
      vusersMax: goalIntervalScope?.vusers_max,
    })
  }, [archiveSummaryHistory, goalIntervalScope])
  const goalIntervalLabel = goalIntervalScope
    ? [
        isoWindowPhrase({ runStartMs: scopeOriginMs, history: [], startedAt: test?.started_at }, goalIntervalScope.from, goalIntervalScope.to),
        vusersPhrase(goalIntervalScope.vusers_min, goalIntervalScope.vusers_max),
        groupsPhrase(goalIntervalScope.vuser_groups),
      ].filter(Boolean).join(' · ') || undefined
    : undefined
  const effectiveSlaResults = useMemo(() => {
    if (isReportScoped) return scopedReport?.transaction_response_time_sla_results
    if (scopedReport?.transaction_response_time_sla_results?.length) {
      return scopedReport.transaction_response_time_sla_results
    }
    return scopedReport?.manifest?.transaction_response_time_sla_results
  }, [isReportScoped, scopedReport?.manifest?.transaction_response_time_sla_results, scopedReport?.transaction_response_time_sla_results])
  const slaPoliciesByGroup = useMemo<TransactionSlaPolicyMap>(
    () => buildEffectiveSlaPoliciesByGroup(provenanceGroups, goalConfig),
    [goalConfig, provenanceGroups],
  )

  const catalogByName = useMemo(
    () => new Map(catalogItems.map(item => [item.name, item])),
    [catalogItems],
  )
  const catalogByNameLower = useMemo(() => {
    const map = new Map<string, (typeof catalogItems)[number]>()
    for (const item of catalogItems) {
      const lower = item.name.trim().toLowerCase()
      if (lower && !map.has(lower)) map.set(lower, item)
    }
    return map
  }, [catalogItems])
  const lookupCatalogItem = useCallback(
    (name: string) => catalogByName.get(name) ?? catalogByNameLower.get(name.trim().toLowerCase()),
    [catalogByName, catalogByNameLower],
  )
  const catalogSlaGroupsOf = useCallback(
    (name: string) => lookupCatalogItem(name)?.groups ?? EMPTY_STRING_LIST,
    [lookupCatalogItem],
  )
  const catalogSlaIsAutoRequest = useCallback(
    (name: string) => lookupCatalogItem(name)?.origin === 'automatic_request',
    [lookupCatalogItem],
  )

  const distributionSlaInput = useMemo<LatencyDistributionSlaInput>(() => ({
    selectedNames: selectedItems,
    allNames: catalogItemNames,
    groupsOf: catalogSlaGroupsOf,
    activeGroups: selectionGroups.groups,
    isAutoRequest: catalogSlaIsAutoRequest,
    slaPoliciesByGroup,
    slaResults: effectiveSlaResults,
    slaRows: scopedReport?.sla_rows,
    goalConfig,
    population: distributionPopulation,
  }), [
    catalogItemNames,
    catalogSlaGroupsOf,
    catalogSlaIsAutoRequest,
    distributionPopulation,
    effectiveSlaResults,
    goalConfig,
    scopedReport?.sla_rows,
    selectedItems,
    selectionGroups.groups,
    slaPoliciesByGroup,
  ])

  const distributionSlaMs = useMemo(
    () => resolveLatencyDistributionScopeSlaMs(distributionSlaInput),
    [distributionSlaInput],
  )

  const distributionItemsMeta = useMemo<LatencyDistributionItemMeta[]>(
    () => timelineFilterTransactions.map((itemName, index) => {
      const catalog = lookupCatalogItem(itemName)
      const itemSla = resolveLatencyDistributionItemSlaMs(itemName, distributionSlaInput)
      return {
        name: itemName,
        displayName: catalog?.displayName || itemName,
        groups: catalog?.groups,
        color: `var(--chart-${(index % 8) + 1})`,
        ...(typeof itemSla === 'number' && Number.isFinite(itemSla) && itemSla > 0 ? { slaMs: itemSla } : {}),
      }
    }),
    [distributionSlaInput, lookupCatalogItem, timelineFilterTransactions],
  )

  // The headline tiles count script transactions when they are collapsed: the
  // archive's script-only totals. A baseline without them has no like figure.
  const headlineReport = useMemo(
    () => collapsingTransactions ? scriptOnlyHeadlineReport(scopedReport) : scopedReport,
    [scopedReport, collapsingTransactions],
  )
  // The Compare bar's qualification, decided once the baseline run and its
  // report are both in: until then overlays wait. A baseline from another
  // project or application is not drawn over this run, and the chip says why.
  const comparison = useMemo(
    () => archiveModel.archiveReport && baselineReport && baselineTest && test ? reportComparisonQualification(archiveModel.archiveReport, baselineReport, test, baselineTest, population) : null,
    [archiveModel.archiveReport, baselineReport, baselineTest, population, test],
  )
  const overlaysOn = comparison?.comparable === true
  const headlineBaselineReport = useMemo(
    () => !overlaysOn ? null : !collapsingTransactions ? baselineReport : scriptTransactionCount(baselineReport) === undefined ? null : scriptOnlyHeadlineReport(baselineReport),
    [baselineReport, collapsingTransactions, overlaysOn],
  )
  const baselineDiff = useMemo(
    () => buildBaselineOverviewDiff(reportPopulationOverview(headlineReport, population), reportPopulationOverview(headlineBaselineReport, population)),
    [headlineReport, headlineBaselineReport, population],
  )
  // The timeline history's throughput already counts the population's rows,
  // so a script-only peak throughput gets a script-only trend (none at all
  // when the history has no per-transaction series, never the mixed one).
  const kpis = useMemo(
    () => buildReportKpis(
      headlineReport,
      timelineHistory,
      baselineDiff,
      population,
      population === 'transaction' || !scopedReport?.metric_populations ? timelineHistory : [],
      reportKpiKey(population, collapsingTransactions),
    ),
    [scopedReport?.metric_populations, headlineReport, baselineDiff, timelineHistory, population, collapsingTransactions],
  )
  // The report's breach windows (EX5.3) for the timeline's count basis; an
  // older report without them leaves the timeline and strip to find their own.
  const reportBreachWindows = useMemo(() => serverBreachWindows(scopedReport, timelineBasis), [scopedReport, timelineBasis])
  const sustainedBreachBands = useMemo(() => reportBreachWindows ? breachWindowsAsTimeline(reportBreachWindows.sustained) : undefined, [reportBreachWindows])
  const slaPopulation: MetricPopulation = scopedReport?.metric_populations ? 'transaction' : 'unknown'
  const slaRows = useMemo(() => slaRowsForReport(scopedReport), [scopedReport])

  const handleTimeWindowChange = useCallback((nextStartIdx: number, nextEndIdx: number) => {
    const count = filterTimelineHistory.length
    if (count === 0) return
    const last = count - 1
    const first = Math.max(0, Math.min(nextStartIdx, nextEndIdx, last))
    const final = Math.min(last, Math.max(nextStartIdx, nextEndIdx, 0))
    if (first === 0 && final === last) {
      changeViewState({ from: undefined, to: undefined })
      return
    }
    const firstTs = filterTimelineHistory[0]?.timestampMs
    const origin = scopeOriginMs ?? firstTs
    const fromTs = filterTimelineHistory[first]?.timestampMs
    const toTs = filterTimelineHistory[final]?.timestampMs
    if (origin === undefined || fromTs === undefined || toTs === undefined) return
    changeViewState({
      from: Math.round(fromTs - origin),
      to: Math.round(toTs - origin),
    })
  }, [changeViewState, filterTimelineHistory, scopeOriginMs])

  const selectedPopulationChoice = collapsingTransactions || population !== 'transaction' || !canCollapseTransactions ? population : ALL_RECORDED_ROWS
  const populationFilterOptions = useMemo<PopulationFilterOption[]>(() => (
    populationChoices.map(({ value, label, records }) => ({
      value,
      label,
      count: records,
      disabled: records === 0 && value !== selectedPopulationChoice,
      description:
        value === ALL_RECORDED_ROWS
          ? 'Every recorded transaction and auto-request row.'
          : value === 'transaction'
            ? canCollapseTransactions
              ? 'Named script transactions (auto-requests collapsed).'
              : 'Named transactions recorded during the run.'
            : value === 'action'
              ? 'Individual HTTP / protocol requests and actions.'
              : 'Unclassified legacy timing records.',
    }))
  ), [canCollapseTransactions, populationChoices, selectedPopulationChoice])

  const defaultPopulationChoice = useMemo(
    () => defaultReportPopulation(archiveModel.archiveReport),
    [archiveModel.archiveReport],
  )
  const hasNonDefaultPopulation = Boolean(
    archiveModel.archiveReport?.metric_populations &&
    (allRecordedRows || population !== defaultPopulationChoice),
  )
  const activeFilterCount =
    (selectedItems.length > 0 ? 1 : 0) +
    (viewState.from !== undefined || viewState.to !== undefined ? 1 : 0) +
    (viewState.vusersMin !== undefined || viewState.vusersMax !== undefined ? 1 : 0) +
    (hasNonDefaultPopulation ? 1 : 0)

  const choosePopulation = (choice: string) => {
    const typedChoice = choice as MetricPopulation | typeof ALL_RECORDED_ROWS
    const next: MetricPopulation = typedChoice === ALL_RECORDED_ROWS ? 'transaction' : typedChoice
    setAllRecordedRows(typedChoice === ALL_RECORDED_ROWS)
    setPopulationChoice(next)
    // A transaction selected in one population is not a name in another: the
    // selection, and the charts and events that follow it, start afresh.
    if (next !== population) {
      explicitSelectionRun.current = ''
      archiveModel.onSelectedArchiveGroupChange('')
      archiveModel.onSelectedArchiveActionChange('')
      setExemplarFilterName('')
      changeViewState({ tx: undefined, vusersMin: undefined, vusersMax: undefined })
    } else if (selectedItems.length > 0) {
      const nextCatalog = buildFilterCatalogItems(archiveModel.archiveReport, next, archiveSummaryHistory, {
        scriptOnly: next === 'transaction' && typedChoice !== ALL_RECORDED_ROWS && canCollapseTransactions,
      })
      const allowed = new Set(nextCatalog.map(item => item.name))
      const kept = selectedItems.filter(name => allowed.has(name))
      if (kept.length !== selectedItems.length) {
        changeViewState({ tx: kept.length > 0 ? kept : undefined })
      }
    }
    onNavigateReport({ section: sectionForArea(area), lens: activeLens, compare: compareId || undefined, comparisonId: initialComparisonId, population: next, ...(next !== population ? { transaction: undefined } : {}) })
  }

  const resetAllReportFilters = useCallback(() => {
    changeViewState({ tx: undefined, from: undefined, to: undefined, vusersMin: undefined, vusersMax: undefined })
    if (hasNonDefaultPopulation) {
      setAllRecordedRows(false)
      setPopulationChoice(defaultPopulationChoice)
      onNavigateReport({
        section: sectionForArea(area),
        lens: activeLens,
        compare: compareId || undefined,
        comparisonId: initialComparisonId,
        population: defaultPopulationChoice,
        transaction: undefined,
      })
    }
  }, [activeLens, area, changeViewState, compareId, defaultPopulationChoice, hasNonDefaultPopulation, initialComparisonId, onNavigateReport])
  const [linkCopied, setLinkCopied] = useState('')
  const [timelineAnnotations, setTimelineAnnotations] = useState<TimelineAnnotation[]>([])
  // The timeline draws the run's annotations whichever section opened first;
  // the list and its form are in the Review & sign-off drawer.
  useEffect(() => {
    const abort = new AbortController()
    setTimelineAnnotations([])
    request<{ annotations?: Array<TimelineAnnotation & { deleted_at?: string }> }>(`/tests/${encodeURIComponent(testId)}/analysis/annotations`, { signal: abort.signal })
      .then(set => {
        if (!abort.signal.aborted) setTimelineAnnotations((set.annotations || []).filter(note => !note.deleted_at).map(({ id, label, timestamp }) => ({ id, label, timestamp })))
      })
      .catch(() => { /* The drawer's list reports a load failure; the timeline goes without. */ })
    return () => abort.abort()
  }, [annotationReload, testId])

  // View state is held above before archive hooks so global filters can scope API loads.

  const copyReportLink = async () => {
    // The page's own view state, which the address may not have caught up with.
    const link = reportLinkWithViewState(window.location.href, viewStateRef.current)
    // An address holds only so many characters of transaction names.
    const selected = viewStateRef.current.tx?.length ?? 0
    const linked = linkedTransactionCount(viewStateRef.current.tx)
    const shortened = linked < selected ? ` It carries the first ${linked} of the ${selected} selected transactions: the names are longer than an address can hold.` : ''
    try {
      await navigator.clipboard.writeText(link)
      setLinkCopied(`Link copied. It opens this report, section, audience, and view for anyone with access to the project.${shortened}`)
    } catch {
      setLinkCopied(`Copy this link: ${link}`)
    }
  }

  const setLens = (lens: ReportLens) => {
    if (lens === activeLens) return
    runGuarded(() => {
      setActiveLens(lens)
      const landing = lensLandingSection(lens)
      if (landing) {
        setAreaState('Setup')
        setSetupSubView('telemetry')
        pageSectionRef.current = landing
      }
      onNavigateReport({ section: landing ?? sectionForArea(area), lens, compare: compareId || undefined, comparisonId: initialComparisonId, ...(landing ? { focus: undefined } : {}) })
    })
  }

  const setCompare = (id: string) => {
    const normalized = id.trim()
    if (normalized === compareId) return
    if (normalized === testId) { setBaselineError('Choose a different run as the baseline.'); return }
    runGuarded(() => {
      setCompareId(normalized)
      onNavigateReport({
        section: sectionForArea(area),
        lens: activeLens,
        compare: normalized || undefined,
        ...(normalized ? { comparisonId: initialComparisonId } : { comparisonId: undefined }),
      })
    })
  }

  const saveOverride = useCallback((status: string, explanation: string): Promise<boolean> => {
    const current = annotations
    if (!current) {
      setAnnotationsError('Report annotations are unavailable. Reload the report before saving a verdict override.')
      return Promise.resolve(false)
    }
    const requestLens = activeLens
    const requestTestID = testId
    const requestRevision = verdictRevisionRef.current
    // A draft started before any verdict was saved expects none: the zero
    // time conflicts with a verdict saved since (the server skips the check
    // only when none exists).
    const expectedVerdictRevision = verdictRevisionToExpect(verdictDraftOriginRef.current)
    const saveKey = JSON.stringify([requestTestID, requestLens, status, explanation, current.updated_at || ''])
    if (activeVerdictSaveRef.current?.key === saveKey) {
      return activeVerdictSaveRef.current.promise
    }
    const requestGeneration = ++annotationSaveGenerationRef.current
    const requestIsCurrent = () => requestGeneration === annotationSaveGenerationRef.current
      && activeLensRef.current === requestLens
      && testIDRef.current === requestTestID
    setSavingAnnotations(true)
    setAnnotationsError('')
    setVerdictConflict(false)
    const performSave = async (): Promise<boolean> => {
      try {
        // A verdict-only save: the commentary is neither resent nor written,
        // so it cannot conflict with a commentary revision or need the
        // run's archive. The verdict is shared by every audience; a change
        // made from another audience since this one loaded is refused
        // (verdict_conflict) rather than reverted.
        const response = await api.saveTestReportVerdict(requestTestID, requestLens, {
          verdict_override: status,
          verdict_explanation: explanation,
          expected_verdict_updated_at: expectedVerdictRevision,
        })
        if (requestIsCurrent()) {
          // The page keeps its commentary; the response's is as stored.
          const saved = withSavedVerdict(annotationsRef.current ?? current, response.annotations)
          const savedDraft = verdictDraftFrom(archiveModel.archiveReport, saved)
          setAnnotations(saved)
          setVerdictBaseline(savedDraft)
          // Edits typed during the save continue from the revision just saved.
          verdictDraftOriginRef.current = response.annotations.verdict_updated_at
          if (verdictRevisionRef.current === requestRevision) setVerdictDraft(savedDraft)
        }
        return true
      } catch (error: unknown) {
        if (requestIsCurrent()) {
          setAnnotationsError(getErrorMessage(error, 'Unable to save the verdict override'))
          setVerdictConflict(isVerdictConflict(error))
        }
        return false
      } finally {
        if (requestGeneration === annotationSaveGenerationRef.current) setSavingAnnotations(false)
      }
    }

    const savePromise = verdictSaveTailRef.current.then(performSave, performSave)
    verdictSaveTailRef.current = savePromise.then(() => undefined, () => undefined)
    activeVerdictSaveRef.current = { key: saveKey, promise: savePromise }
    void savePromise.finally(() => {
      if (activeVerdictSaveRef.current?.promise === savePromise) activeVerdictSaveRef.current = null
    })
    return savePromise
  }, [activeLens, annotations, api, archiveModel.archiveReport, testId])

  // The first edit of a clean draft starts it from the verdict revision on the page.
  const startVerdictDraft = useCallback(() => {
    if (!verdictDirtyRef.current) verdictDraftOriginRef.current = annotationsRef.current?.verdict_updated_at
  }, [])

  const updateVerdictStatus = useCallback((status: string) => {
    startVerdictDraft()
    verdictRevisionRef.current += 1
    setVerdictDraft(current => ({ ...current, status }))
  }, [startVerdictDraft])

  const updateVerdictExplanation = useCallback((explanation: string) => {
    startVerdictDraft()
    verdictRevisionRef.current += 1
    setVerdictDraft(current => ({ ...current, explanation }))
  }, [startVerdictDraft])

  const discardVerdictDraft = useCallback(() => {
    verdictRevisionRef.current += 1
    verdictDraftOriginRef.current = annotationsRef.current?.verdict_updated_at
    setVerdictDraft(verdictBaselineRef.current)
    setVerdictConflict(false)
  }, [])

  // After a verdict conflict: replace the draft (after the prompt) with the
  // assessment as saved now, so the next save expects its revision.
  const loadLatestVerdict = useCallback(async () => {
    if (verdictDirtyRef.current && !(await confirmAction('Replace your unsaved assessment with the latest saved one?', { title: 'Load latest assessment', confirmLabel: 'Load latest', destructive: true }))) return
    const requestLens = activeLensRef.current
    const requestTestID = testIDRef.current
    const request = ++latestVerdictGenerationRef.current
    // The draft as confirmed: an edit or discard after the prompt is not
    // replaced (the drawer locks editing while this loads; this is the backstop).
    const requestRevision = verdictRevisionRef.current
    const isCurrent = () => request === latestVerdictGenerationRef.current && activeLensRef.current === requestLens && testIDRef.current === requestTestID
    setLoadingLatestVerdict(true)
    try {
      const latest = (await api.getTestReportAnnotations(requestTestID, requestLens, { population: annotationPopulation ?? undefined })).annotations
      if (!isCurrent() || verdictRevisionRef.current !== requestRevision) return
      const next = verdictDraftFrom(archiveReportRef.current, latest)
      verdictRevisionRef.current += 1
      verdictDraftOriginRef.current = latest.verdict_updated_at
      setAnnotations(latest)
      setVerdictBaseline(next)
      setVerdictDraft(next)
      setVerdictConflict(false)
      setAnnotationsError('')
    } catch (error: unknown) {
      if (isCurrent()) setAnnotationsError(getErrorMessage(error, 'Unable to load the latest assessment'))
    } finally {
      if (request === latestVerdictGenerationRef.current) setLoadingLatestVerdict(false)
    }
  }, [annotationPopulation, api])

  const saveVerdictDraftRef = useRef<() => Promise<boolean>>(async () => false)
  // While "Load latest assessment" is in flight the draft's origin is about to
  // change: a save from the navigation prompt would expect the stale one.
  saveVerdictDraftRef.current = () => (loadingLatestVerdict ? Promise.resolve(false) : saveOverride(verdictDraftRef.current.status, verdictDraftRef.current.explanation))
  const verdictNavigationGuard = useMemo<NavigationGuard>(() => ({
    id: `run-report-verdict-${testId}`,
    label: 'Run report verdict override',
    isDirty: () => verdictDirtyRef.current,
    save: () => saveVerdictDraftRef.current(),
    discard: discardVerdictDraft,
  }), [discardVerdictDraft, testId])
  useNavigationGuard(verdictNavigationGuard, verdictDirty)

  // The timeline card's tab: the reader's choice, else the heatmap for a load-impact link.
  const [timelineTabChoice, setTimelineTabChoice] = useState<TimelineHeatmapTab | null>(() => (initialFocus === 'load-impact' ? 'heatmap' : null))
  const timelineTab: TimelineHeatmapTab = timelineTabChoice ?? 'timeline'
  const initialFocusRef = useRef(initialFocus)
  initialFocusRef.current = initialFocus
  // A later load-impact link (an in-app jump) opens the heatmap too; leaving the link does not close it again.
  useEffect(() => { if (initialFocus === 'load-impact') setTimelineTabChoice('heatmap') }, [initialFocus, testId])
  const focusReport = archiveModel.archiveReport
  const focusAnalysis = rootCause.response?.analysis_id || rootCause.response?.state || ''
  useEffect(() => {
    if (!initialFocus) {
      focusHandledRef.current = ''
      return
    }
    const key = `${testId}:${initialFocus}:${initialRootCause?.analysis || ''}`
    if (!focusReport || focusHandledRef.current === key) return
    const target = document.querySelector<HTMLElement>(`[data-report-focus="${initialFocus}"]`)
    // A hidden panel (the heatmap tab not yet open) cannot take focus: wait for its tab.
    if (!target || target.closest('[hidden]')) return
    focusHandledRef.current = key
    if (target instanceof HTMLDetailsElement) target.open = true
    const parentDetails = target.closest('details')
    if (parentDetails) parentDetails.open = true
    target.scrollIntoView?.({ block: 'start' })
    const heading = target.querySelector<HTMLElement>('summary, h2, h3') || target
    if (heading && heading.tagName !== 'SUMMARY' && !heading.hasAttribute('tabindex')) heading.tabIndex = -1
    heading?.focus()
  }, [area, setupSubView, initialFocus, initialRootCause?.analysis, focusAnalysis, focusReport, testId, timelineTab])

  const [pendingFocus, setPendingFocus] = useState('')
  const [iterationTarget, setIterationTarget] = useState<IterationReplayTarget | null>(null)
  const [exemplarFilterName, setExemplarFilterName] = useState('')
  // The heatmap box the reader selected: it narrows the latency distribution to that load level.
  const [heatmapSelection, setHeatmapSelection] = useState<{ minVusers: number; maxVusers: number; label: string } | null>(null)
  const handleHeatmapCell = useCallback((detail: LoadImpactCellInspection | null) => {
    if (!detail) {
      setHeatmapSelection(null)
      return
    }
    const { minVusers, maxVusers, label } = detail.cell.bucket
    setHeatmapSelection({ minVusers, maxVusers, label })
  }, [])
  // The latency distribution's VUsers range: the Filters rail's, narrowed (never widened) to the selected box.
  const heatmapRange = heatmapSelection
    ? { min: Math.max(viewState.vusersMin ?? heatmapSelection.minVusers, heatmapSelection.minVusers), max: Math.min(viewState.vusersMax ?? heatmapSelection.maxVusers, heatmapSelection.maxVusers) }
    : null
  // A box outside the Filters range narrows nothing (an empty range is not a request).
  const heatmapNarrows = heatmapRange !== null && heatmapRange.min <= heatmapRange.max
  const latencyVusersMin = heatmapNarrows ? heatmapRange.min : viewState.vusersMin
  const latencyVusersMax = heatmapNarrows ? heatmapRange.max : viewState.vusersMax
  const scopedExemplarFilterName =
    selectedItems.length > 0 && exemplarFilterName && !selectedItems.includes(exemplarFilterName)
      ? ''
      : exemplarFilterName
  // The Events card's source; null until the reader or a link chooses one.
  const [eventsSourceChoice, setEventsSourceChoice] = useState<EventSource | null>(null)
  const [areaPanel, setAreaPanel] = useState<HTMLElement | null>(null)
  const [comparisonDetailRequest, setComparisonDetailRequest] = useState<{ row: ComparisonRow; seq: number } | null>(null)
  // Whether the run has imported dashboard panels (null until known): without
  // them and without monitor evidence, Infrastructure says the system under
  // test was not observed.
  const [importedDashboardsPresent, setImportedDashboardsPresent] = useState<boolean | null>(null)
  useEffect(() => { setIterationTarget(null); setExemplarFilterName(''); setEventsSourceChoice(null); setComparisonDetailRequest(null); setImportedDashboardsPresent(null); setTimelineTabChoice(initialFocusRef.current === 'load-impact' ? 'heatmap' : null); setHeatmapSelection(null) }, [testId])

  const zoomFromMs = viewState.from
  const zoomToMs = viewState.to
  const startedAtMs = Date.parse(test?.started_at || '')
  const eventsOrigin = scopeOriginMs
  useEffect(() => {
    if (!pendingFocus) return
    const target = document.querySelector<HTMLElement>(pendingFocus)
    if (!target || target.closest('[hidden]')) return
    setPendingFocus('')
    if (target instanceof HTMLDetailsElement) target.open = true
    const parentDetails = target.closest('details')
    if (parentDetails) parentDetails.open = true
    target.scrollIntoView?.({ block: 'start' })
    const heading = target.querySelector<HTMLElement>('h2, summary') || target
    if (heading.tagName !== 'SUMMARY' && !heading.hasAttribute('tabindex')) heading.tabIndex = -1
    heading.focus()
  }, [area, setupSubView, pendingFocus, focusReport, timelineTab])

  const browserDecided = Boolean(archiveModel.archiveReport || archiveModel.archiveError || (test && !test.archive))
  const browserAvailable = test ? runHasBrowserArea(test, archiveModel.archiveReport) : false
  const deviceAvailable = runHasDeviceArea(test, archiveModel.archiveReport)
  useEffect(() => {
    if ((area === 'Browser' && browserDecided && !browserAvailable) || (area === 'Device' && browserDecided && !deviceAvailable)) {
      setAreaState('Verdict')
      setActiveHelpTopicId(null)
    }
  }, [area, browserDecided, browserAvailable, deviceAvailable])

  // The audience opens or collapses the section's cards; it never hides them.
  useReportLensExpansion(areaPanel, lensCardState(activeLens, area), `${testId}:${activeLens}:${area}:${setupSubView}`)
  useEffect(() => { if (area === 'Comparison' || showCompareSettings) setComparisonMounted(true) }, [area, showCompareSettings])

  // The cards' report rules (EX6.1) that walk rows or history, once per input
  // rather than every render; the rest of cardUnavailable reads fields.
  const pageChartCollapse = canCollapseTransactions && !allRecordedRows ? scopedTransactionCollapse : undefined
  const slaMarginEmpty = useMemo(() => slaMarginRows(scopedReport, pageChartCollapse).length === 0, [pageChartCollapse, scopedReport])
  const runShapeEmpty = useMemo(() => !runShapeHistoryAvailable(timelineHistory), [timelineHistory])
  const loadImpactEmpty = useMemo(() => !loadImpactHistoryAvailable(recordedTimelineHistory), [recordedTimelineHistory])
  // Without load data there is no box to hold.
  useEffect(() => { if (loadImpactEmpty) setHeatmapSelection(null) }, [loadImpactEmpty])
  // The heatmap (and the box it holds) is gone when the reader leaves Performance.
  useEffect(() => { if (area !== 'Performance') setHeatmapSelection(null) }, [area])

  if (testError) {
    return <div className="page run-report-page"><p className="run-report-error" role="alert">{testError}</p></div>
  }

  if (!test) {
    return <div className="page run-report-page"><p role="status">Loading run snapshot…</p></div>
  }

  if (!completed) {
    return <div className="page run-report-page"><p role="status">Opening command center…</p></div>
  }

  const report = scopedReport
  const effectiveHash = currentHash || window.location.hash || `#/report/${testId}`
  const scope = workspaceScopeForAppView(parseAppViewFromHash(effectiveHash))
  const backToResultsHref = viewToLocationHash(scopeAppViewToWorkspace({ page: 'results' }, scope))
  const anatomySeeds = [report, baselineReport]
  const errorPatternHypotheses = rcaAssessment ? (pattern: RunArchiveErrorPattern) => rcaPatternHypotheses(rcaAssessment, pattern).map(h => ({ id: h.id, rank: h.rank, title: rcaSignatureLabel(h.signature) })) : undefined
  const openHypothesis = (id: string) => selectTimelineOverlay({ id, kind: 'anomaly', start: 0, label: '', tone: 'danger', ref: `hypothesis:${id}` })
  const renderEvidence = (
    view: React.ComponentProps<typeof TestExecutionArchive>['view'],
    extra?: {
      deduplicateExecutionMetadata?: boolean
      embedded?: boolean
      omitPrimaryActionTable?: boolean
      omitSoapFaults?: boolean
      omitSoapPayloadTrend?: boolean
      omitMonitorEvidence?: boolean
      onDownloadBundle?: () => void
      onLoadImpactCellInspect?: (detail: LoadImpactCellInspection | null) => void
    },
  ) => <TestExecutionArchive
    {...archiveModel}
    archiveActionEntries={scopedArchiveActionEntries}
    selectedArchiveAction={scopedSelectedArchiveAction}
    archiveReport={report ?? archiveModel.archiveReport}
    test={test}
    manifest={manifestModel.manifest}
    view={view}
    hideReportExports
    errorPatternHypotheses={errorPatternHypotheses}
    onOpenHypothesis={openHypothesis}
    runInputs={manifestModel.manifest?.inputs}
    loadImpactData={recordedTimelineHistory}
    loadImpactLoading={archiveSummariesLoading || archiveResourcesLoading}
    loadImpactError={archiveSummaryError || archiveResourceError}
    deduplicateExecutionMetadata={extra?.deduplicateExecutionMetadata}
    embedded={extra?.embedded}
    omitPrimaryActionTable={extra?.omitPrimaryActionTable}
    omitSoapFaults={extra?.omitSoapFaults}
    omitSoapPayloadTrend={extra?.omitSoapPayloadTrend}
    omitMonitorEvidence={extra?.omitMonitorEvidence}
    onDownloadBundle={extra?.onDownloadBundle}
    onLoadImpactCellInspect={extra?.onLoadImpactCellInspect}
    selectedAnalysisItem={
      inspectorSelection?.kind === 'analysis-node'
        ? { kind: 'node', id: inspectorSelection.node.id }
        : inspectorSelection?.kind === 'analysis-edge'
          ? { kind: 'edge', id: inspectorSelection.edge.id }
          : null
    }
    onSelectAnalysisNode={archiveModel.archiveAnalysis ? (node => {
      setInspectorSelection({ kind: 'analysis-node', node, analysis: archiveModel.archiveAnalysis! })
      bumpDetailsFocus()
    }) : undefined}
    onSelectAnalysisEdge={archiveModel.archiveAnalysis ? (edge => {
      setInspectorSelection({ kind: 'analysis-edge', edge, analysis: archiveModel.archiveAnalysis! })
      bumpDetailsFocus()
    }) : undefined}
    onInspectEvent={event => {
      if (event.action_name) {
        if (selectedItems.length > 0 && !selectedItems.includes(event.action_name)) changeViewState({ tx: undefined })
        explicitSelectionRun.current = testId
        archiveModel.onSelectedArchiveGroupChange(event.group || '')
        archiveModel.onSelectedArchiveActionChange(event.action_name)
        setInspectorSelection({ kind: 'transaction', name: event.action_name, group: event.group, population })
        bumpDetailsFocus()
      }
    }}
  />

  const setArea = (next: ReportArea, nextSetupView: SetupSubView = setupSubView, nextPopulation?: MetricPopulation, clearTransaction = false) => {
    setActiveHelpTopicId(null)
    // Setup's view is the page's own: the address names the section only.
    if (next === 'Setup') setSetupSubView(nextSetupView)
    // Only a real section change waits for the address to answer; the active tab again changes nothing.
    if (next !== area) pageSectionRef.current = sectionForArea(next)
    onNavigateReport({
      lens: activeLens,
      compare: compareId || undefined,
      comparisonId: initialComparisonId,
      section: sectionForArea(next),
      focus: undefined,
      ...(nextPopulation ? { population: nextPopulation } : {}),
      ...(clearTransaction ? { transaction: undefined } : {}),
      ...(next !== 'Time' ? { hypothesis: undefined, window: undefined } : {}),
    })
  }

  const selectSetupSubView = (nextSetupView: SetupSubView) => {
    setSetupSubView(nextSetupView)
    setActiveHelpTopicId(null)
  }

  const inspectTransaction = (name: string, group?: string, targetPopulation: MetricPopulation = population) => {
    if (name && selectedItems.length > 0 && !selectedItems.includes(name)) changeViewState({ tx: undefined })
    explicitSelectionRun.current = testId
    // The latest selection wins: an exemplar filter left by an earlier one is dropped.
    setExemplarFilterName('')
    archiveModel.onSelectedArchiveGroupChange(group || '')
    archiveModel.onSelectedArchiveActionChange(name)
    setInspectorSelection({ kind: 'transaction', name, group, population: targetPopulation })
    bumpDetailsFocus()
  }

  const inspectLoadStage = (stage: RunArchiveLoadLevelSummary) => {
    setInspectorSelection({ kind: 'load-stage', stage })
    bumpDetailsFocus()
  }

  const selectActionInPopulation = (nextPopulation: MetricPopulation, name: string, group = '', section: ReportSection = 'performance') => {
    if (name && selectedItems.length > 0 && !selectedItems.includes(name)) changeViewState({ tx: undefined })
    explicitSelectionRun.current = testId
    // The latest selection wins: an exemplar filter left by an earlier one is dropped.
    setExemplarFilterName('')
    setPopulationChoice(nextPopulation)
    archiveModel.onSelectedArchiveGroupChange(group)
    archiveModel.onSelectedArchiveActionChange(name)
    setInspectorSelection({ kind: 'transaction', name, group: group || undefined, population: nextPopulation })
    bumpDetailsFocus()
    onNavigateReport({
      section,
      focus: undefined,
      lens: activeLens,
      compare: compareId || undefined,
      comparisonId: initialComparisonId,
      population: nextPopulation,
      transaction: name || undefined,
    })
  }

  // Time anatomy and Business key lookup open the one iteration replay, beside them in Where time goes.
  const openIteration = (target: IterationReplayTarget) => {
    setIterationTarget(target)
    if (area !== 'Time') setArea('Time')
    setPendingFocus('[data-report-focus="iteration-replay"]')
  }

  const navigateRootCause = (next: RootCauseRouteState & { focus?: ReportFocus }) => {
    const target = { lens: activeLens, compare: compareId || undefined, comparisonId: initialComparisonId, section: 'time' as const, focus: undefined, ...next }
    // What is typed in the panel stays while it shows the same analysis.
    const typed = next.analysis && next.analysis === rootCause.response?.analysis_id ? rcaDraftGuards() : []
    if (typed.length > 0) onNavigateReport(target, { retainedGuardIds: typed })
    else onNavigateReport(target)
  }

  const openRootCause = (action: RcaSummaryAction) => {
    const summary = liveRootCause
    if (!summary?.analysis_id) {
      navigateRootCause({ analysis: undefined, rev: undefined, hypothesis: undefined, window: undefined, focus: 'root-cause' })
      return
    }
    const pinned = { analysis: summary.analysis_id, rev: summary.revision ? String(summary.revision) : undefined }
    const topID = summary.top_hypothesis?.id
    if (action === 'investigate' && topID) {
      const assessment = rootCause.response?.analysis_id === summary.analysis_id ? rootCause.response?.assessment : undefined
      const hypothesis = assessment?.hypotheses.find(h => h.id === topID)
      const span = hypothesis && assessment ? rcaHypothesisWindow(hypothesis, assessment.anomalies) : null
      navigateRootCause({ ...pinned, hypothesis: topID, window: span ? formatRcaWindow(span) : undefined })
      return
    }
    navigateRootCause({ ...pinned, hypothesis: undefined, window: undefined, focus: action === 'review' ? 'rca-changes' : 'root-cause' })
  }

  const rootCauseOpen = Boolean(rootCause.response?.presented && rootCause.response.analysis_enabled !== false)
  const analyzeAgainstBaseline = canPublishConfluence && rootCauseOpen ? async (baselineId: string): Promise<string> => {
    const next = await rootCause.request({ baseline_test_id: baselineId })
    // A reply that arrives after the page moved to another run is not its analysis.
    if (shownTestID.current !== testId) return ''
    if (!next?.analysis_id) {
      navigateRootCause({ focus: 'root-cause' })
      throw new Error('The analysis could not be started; the Root cause panel says why.')
    }
    navigateRootCause({ analysis: next.analysis_id, rev: next.revision ? String(next.revision) : undefined, hypothesis: undefined, window: undefined, focus: 'root-cause' })
    return `Analysis revision ${next.revision} is ${next.state}.`
  } : undefined

  const selectTimelineOverlay = (overlay: TimelineOverlay) => {
    const pinned = rootCause.response?.analysis_id ? { analysis: rootCause.response.analysis_id, rev: rootCause.response.revision ? String(rootCause.response.revision) : undefined } : {}
    if (overlay.ref?.startsWith('hypothesis:')) {
      const id = overlay.ref.slice('hypothesis:'.length)
      const hypothesis = rcaAssessment?.hypotheses.find(h => h.id === id)
      const span = hypothesis && rcaAssessment ? rcaHypothesisWindow(hypothesis, rcaAssessment.anomalies) : null
      navigateRootCause({ ...pinned, hypothesis: id, window: span ? formatRcaWindow(span) : undefined })
    } else if (overlay.ref?.startsWith('window:')) {
      navigateRootCause({ ...pinned, hypothesis: undefined, window: overlay.ref.slice('window:'.length), focus: 'rca-changes' })
    }
  }

  const monitorEvidenceHref = viewToLocationHash(scopeAppViewToWorkspace({ page: 'report', testId, section: 'infrastructure', focus: 'monitor-evidence' }, scope))
  const monitorSourcesHref = canManageProject ? viewToLocationHash(scopeAppViewToWorkspace({ page: 'monitoring', category: 'telemetry', returnTo: effectiveHash }, scope)) : undefined
  // Where monitoring sources are set up; the caveat links there for every reader.
  const monitoringSetupHref = monitorSourcesHref ?? viewToLocationHash(scopeAppViewToWorkspace({ page: 'monitoring', category: 'telemetry' }, scope))
  const hypothesisLink = (hypothesisID: string) => {
    const relative = viewToLocationHash(scopeAppViewToWorkspace({ page: 'report', testId, section: 'time', analysis: rootCause.response?.analysis_id, hypothesis: hypothesisID }, scope))
    return /^https?:$/.test(window.location.protocol) ? `${window.location.origin}${window.location.pathname}${relative}` : relative
  }

  const hypothesisActions: RcaHypothesisActions | undefined = canPublishConfluence ? {
    recordFinding: async (hypothesis, assessment) => {
      const analysisID = rootCause.response?.analysis_id || assessment.analysis_id
      const finding = rcaHypothesisFinding(hypothesis, assessment, analysisID, rootCause.response?.revision, rcaToldHypothesis(rootCause.response, hypothesis.id))
      const saved = await appendReportFinding(testId, activeLens, finding, annotationPopulation ?? undefined)
      if (activeLensRef.current === activeLens && testIDRef.current === testId) setAnnotations(saved)
      return `Added to the ${REPORT_LENS_LABELS[activeLens]} report's findings with ${finding.severity} severity.`
    },
    annotate: async (hypothesis, assessment) => {
      const note = rcaHypothesisAnnotation(hypothesis, assessment, rcaToldHypothesis(rootCause.response, hypothesis.id))
      if (!note) throw new Error('This hypothesis has no onset to place on the timeline.')
      await createRunAnnotation(testId, note)
      setAnnotationReload(value => value + 1)
      return 'Added to the run timeline annotations.'
    },
    addNote: (hypothesis, assessment) => {
      setNoteDraft(rcaHypothesisNoteDraft(hypothesis, assessment, hypothesisLink(hypothesis.id), rcaToldHypothesis(rootCause.response, hypothesis.id)))
      setShowNotes(true)
    },
  } : undefined

  const hasBrowserEvidence = runHasBrowserArea(test, report)
  const hasDeviceArea = runHasDeviceArea(test, report)
  const hasArchive = Boolean(test.archive)
  // Baseline comparison is reached from the Compare bar: no tab until a baseline is chosen.
  const hasBaseline = Boolean(compareId || initialComparisonId)
  const areas = (['Verdict', 'Performance', 'Time', 'Errors', 'Infrastructure', 'Browser', 'Device', 'Comparison', 'Setup'] as const).filter(
    name => name === 'Browser' ? hasBrowserEvidence || (area === 'Browser' && !browserDecided)
      : name === 'Device' ? hasDeviceArea || (area === 'Device' && !browserDecided)
        : name !== 'Comparison' || hasBaseline || area === 'Comparison',
  )
  const compareIds = compareId.split(',').filter(id => id.trim())
  // Errors spans every population: the badge shows the largest population's
  // count, and its accessible name gives each population's.
  const errorCounts = (['action', 'transaction', 'unknown'] as const).flatMap(key => {
    const errors = report?.metric_populations?.[key]?.errors
    return typeof errors === 'number' && (report?.metric_populations?.[key]?.transactions ?? 0) > 0 ? [{ key, errors }] : []
  })
  const errorCount = errorCounts.length ? Math.max(...errorCounts.map(item => item.errors)) : report?.overview?.errors
  const errorCountLabel = errorCounts.length > 1
    ? errorCounts.map(item => `${item.errors.toLocaleString()} ${ERROR_POPULATION_NAMES[item.key]} errors`).join(', ')
    : `${errorCount?.toLocaleString()} errors`
  const facts = executionFacts(test, report, manifestModel.manifest)
  const failed = resolvedStatus === 'FAILED'
  // SOAP faults are the Errors section's and the payload trend is Where time
  // goes' payload card: neither opens this disclosure any more.
  const hasProtocolActionBreakdowns = Boolean(
    Object.keys(report?.by_soap_operation || {}).length > 0 ||
    Object.keys(report?.by_region || {}).length > 0 ||
    Object.keys(report?.by_network_profile || {}).length > 0,
  )
  const errorsSection = errorsState(report)
  const scalability = reportScalability(report)
  // The SLA margin and the anatomy stack read one row per script transaction
  // unless the reader asked for the rows as recorded.
  const chartCollapse = pageChartCollapse
  const runStartMs = Number.isFinite(startedAtMs) ? startedAtMs : undefined
  const environment = headerEnvironment(report)
  // Decided only once the report is in; until then the band says nothing.
  const sutState = report && !archiveModel.archiveError ? systemUnderTestState(report) : null
  const sutTiers = observingEvidenceTiers(report)
  // The dashboard panels frozen with the report (a digest), named when the live snapshot is gone.
  const archivedDashboards = ((report as (RunArchiveReport & { dashboard_panels?: { dashboards?: { title?: string; panels?: { title?: string }[] }[] } | null }) | null)?.dashboard_panels?.dashboards ?? [])
    .map(dashboard => ({ title: dashboard.title ?? '', panels: dashboard.panels ?? [] }))
    .filter(dashboard => dashboard.panels.length > 0)
  // Per-interval phase history draws the phases over time (PT2.10); without it
  // the network card keeps its four average-phase tiles.
  // Download and the unsplit remainder are not in the report's network summary: the time anatomy's request-weighted averages.
  const phaseDownloadMs = anatomyPhaseAverage(report?.time_anatomy, 'download')
  const phaseUnsplitMs = anatomyPhaseAverage(report?.time_anatomy, 'unsplit')
  const hasPhaseHistory = timelineHistory.some(point => ['txDnsMs', 'txConnectMs', 'txTlsMs', 'txServerMs', 'txDownloadMs', 'txNoResponseMs'].some(key => typeof point[key] === 'number'))
  const hasMonitorEvidence = monitorEvidenceCount(report) > 0
  // The distribution reads one transaction or all: the timeline's scope when it names exactly one.
  const distributionAll = population === 'action' ? 'All requests' : 'All transactions'
  // The report builder (EX3) captures the cards from what the page has
  // already worked out; the scoreboard and timeline inputs are the ones drawn below.
  const actionPopulationStats = reportPopulationActions(report, 'action')
  const scoreboardRows = population === 'action' && actionPopulationStats && Object.keys(actionPopulationStats).length > 0 ? [] : slaRows
  const timelineShowsBaseline = overlaysOn && Boolean(primaryCompareId && timelineHistory.some(point => point.baselineTps !== undefined))
  const findings = report ? rankFindings(report, annotations, { continueOnErrorConflicts: manifestModel.manifest?.continue_on_error?.conflicts?.length ?? 0 }) : null
  const findingsNotEvaluated = insightsNotEvaluated(report)
  const blockContext = (): BlockContext => ({
    testId,
    report,
    unfilteredReport: activeServerReport,
    history: timelineHistory,
    timelineBasis,
    kpis,
    population,
    populationLabel,
    exportPopulation,
    comparisonId: initialComparisonId,
    timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
    startedAt: test.started_at,
    goalConfig,
    showBaseline: timelineShowsBaseline,
    baselineId: primaryCompareId || undefined,
    slaPoliciesByGroup,
    slaResults: effectiveSlaResults,
    filters: {
      selected: selectedItems,
      all: catalogItemNames,
      groups: selectionGroups.groups,
      allGroups: timelineAllGroups,
      groupsOf: names => resolveSelectionGroups(catalogItems, names).groups,
      isAutoRequest: catalogSlaIsAutoRequest,
      displayName: name => lookupCatalogItem(name)?.displayName || name,
      vusersMin: viewState.vusersMin,
      vusersMax: viewState.vusersMax,
      eventWindow: eventWindow ? { from: eventWindow.from, to: eventWindow.to } : undefined,
    },
    intervalScope: hasServerWindowScope
      ? {
          from: scopeFromIso,
          to: scopeToIso,
          vusersMin: viewState.vusersMin,
          vusersMax: viewState.vusersMax,
          vuserGroups: selectionGroups.groups.length > 0 ? selectionGroups.groups : undefined,
        }
      : undefined,
    scoreboard: {
      rows: scoreboardRows,
      actionsStats: reportPopulationActions(report, population) ?? undefined,
      responseTimeSlaResults: population === 'transaction' ? report?.transaction_response_time_sla_results : undefined,
      collapse: pageCollapse,
      groups: scoreboardGroups(report, population, pageCollapse),
    },
    api,
    runStartMs,
    scopeOriginMs,
    timeAxis: timeFormat,
    timelineAnnotations,
    chartCollapse,
    sustainedBreachWindows: sustainedBreachBands,
    recordedHistory: recordedTimelineHistory,
    findings,
    findingsNotEvaluated,
    distributionPopulation,
    rootCause,
    selectedTransaction: scopedSelectedAnatomyAction || undefined,
    reportLens: activeLens,
    test,
    manifest: manifestModel.manifest,
    importedDashboardsPresent,
    projectId: test.project_id || 'default',
    hasBrowserEvidence,
    baselineTest: baselineReadyTest,
  })
  // EX6.1: whether each card has anything for a report (its "Add to report"
  // control hides otherwise; the builder checks the block's own rule again),
  // and the view a card holds that the page's view state does not.
  const soapRecorded = [report?.by_soap_fault_code, report?.by_soap_fault_category, report?.by_soap_operation].some(entries => Object.keys(entries || {}).length > 0) || Boolean(report?.soap_fault_timeline?.length)
  const cardUnavailable: Partial<Record<CardBlockId, boolean>> = {
    'card.kpi_scorecard': kpis.length === 0,
    'card.timeline': timelineHistory.length === 0,
    'card.sla_margin': slaMarginEmpty,
    'card.run_shape': runShapeEmpty,
    // A goal or traffic-profile run judged against its TPS target.
    'card.goal_attainment': !report?.overview?.goal_attainment,
    'card.findings': !findings,
    'card.scalability': !scalability?.points?.length,
    'card.load_impact': loadImpactEmpty,
    // The block's own rules: connection counts or HTTP versions; anatomy rows under the charts' collapse (or the phases fallback).
    'card.connection': !connectionReportAvailable(report),
    'card.anatomy_stack': !anatomyStackReportAvailable(report, chartCollapse),
    'card.time_anatomy': !report?.time_anatomy,
    'card.payload': !report?.soap_payload_timeline?.length,
    'card.network_phases': !networkPhasesReportAvailable(report),
    'card.phases_timeline': !hasPhaseHistory,
    'card.root_cause': !rootCause.response?.presented,
    'card.iteration_replay': !report?.iterations?.iterations_total,
    'card.error_patterns': !report?.error_patterns?.length,
    'card.errors_timeline': timelineHistory.length === 0,
    'card.soap_breakdown': !soapRecorded,
    'card.infrastructure_timeline': timelineHistory.length === 0,
    'card.llm': !llmReportAvailable(report),
    // A run with a device session, opened or not (MP7.1).
    'card.device_experience': !deviceExperienceReportAvailable(report),
    // Hidden on the page without them (RunExecutionDetails, BrowserIntelligenceView); the generators' card needs a fact to report.
    'card.targets': !targetsReportAvailable(report),
    'card.browser': !browserMetricsAvailable(report),
    'card.resource_peaks': !resourcePeaksReportAvailable(report),
    'card.imported_dashboards': importedDashboardsPresent !== true,
  }
  const cardView: Partial<Record<CardBlockId, () => object | undefined>> = {
    'card.kpi_scorecard': () => (viewStateRef.current.kpiMode ? { mode: viewStateRef.current.kpiMode } : {}),
    'card.timeline': () => viewStateRef.current,
    'card.sla_scoreboard': () => viewStateRef.current,
    'card.group_breakdown': () => viewStateRef.current,
    // The Filters rail's selection: the card names one item, or merges more.
    'card.latency_distribution': () => ({ from: viewStateRef.current.from, to: viewStateRef.current.to, tx: viewStateRef.current.tx, mode: latencyModeRef.current }),
    'card.scalability': () => ({ mode: scalabilityModeRef.current }),
    'card.anatomy_stack': () => ({ selected: scopedSelectedAnatomyAction || undefined }),
    'card.time_anatomy': () => ({ selected: scopedSelectedAnatomyAction || undefined }),
    'card.phases_timeline': () => viewStateRef.current,
    'card.errors_timeline': () => viewStateRef.current,
    'card.infrastructure_timeline': () => ({ ...viewStateRef.current, graphs: infrastructureGraphsRef.current }),
    // As the card is handed them: the Events filter's one name, else the rail's selection.
    'card.exemplar_scatter': () => {
      const tx = viewStateRef.current.tx
      const scopedName = tx?.length && exemplarFilterName && !tx.includes(exemplarFilterName) ? '' : exemplarFilterName
      return {
        from: viewStateRef.current.from,
        to: viewStateRef.current.to,
        name: scopedName || undefined,
        names: !scopedName && tx?.length ? tx : undefined,
      }
    },
    'card.exemplars': () => exemplarsViewRef.current,
  }
  const addToReportFilterContext: CapturedViewFilterContext = {
    populationLabel,
    selectedItems: selectedItems.map(name => catalogItems.find(item => item.name === name)?.displayName || name),
    selectedItemKeys: selectedItems,
    vusersMin: viewState.vusersMin,
    vusersMax: viewState.vusersMax,
    groups: selectionGroups.groups,
    windowFromMs: viewState.from,
    windowToMs: viewState.to,
  }
  const handleAnnotationsSaved = (saved: ReportAnnotations, profile: ReportLens) => {
    if (activeLensRef.current !== activeLens || testIDRef.current !== testId) return
    // The page shows its own audience's commentary.
    if (profile === activeLens) {
      setAnnotations(saved)
      return
    }
    // The analyst assessment is shared by every audience: one saved under
    // another audience is the page's too, and a later save from the drawer
    // must expect its new revision.
    setAnnotations(current => (current ? sharedVerdictFrom(current, saved) : current))
  }
  const draftBlockCount = reportDraft.definition.blocks.length
  const draftDisplayTitle = reportDraft.definition.name.trim()
    ? `“${reportDraft.definition.name.trim()}” (${REPORT_LENS_LABELS[reportDraft.definition.base_profile]} base)`
    : `${REPORT_LENS_LABELS[reportDraft.definition.base_profile]} report draft`
  /** A card in its "Add to report" frame (EX3.5, EX6.1); `unavailable` adds to the card's own rule. */
  const frameCard: CardFrame = (block, node, options) => (
    <ReportBlockFrame
      testId={testId}
      testName={test.name || test.id}
      block={block}
      label={CARD_LABELS[block]}
      base={activeLens}
      canSave={canSaveReport}
      population={annotationPopulation ?? undefined}
      filterContext={addToReportFilterContext}
      onOpenBuilder={openReportBuilder}
      onAnnotationsSaved={handleAnnotationsSaved}
      unavailable={!report || Boolean(cardUnavailable[block]) || Boolean(options?.unavailable)}
      getView={options?.getView ?? cardView[block]}
    >
      {node}
    </ReportBlockFrame>
  )
  // "Exactly what I see": the section's registered cards with their live views.
  // Read when the builder opens, so a zoom still on its way to the address is included.
  const liveCards: Partial<Record<ReportArea, CardBlockId[]>> = {
    Verdict: ['card.sla_margin', 'card.run_shape', 'card.goal_attainment', 'card.findings', 'card.group_breakdown'],
    Performance: ['card.kpi_scorecard', 'card.goal_attainment', 'card.timeline', 'card.latency_distribution', 'card.sla_scoreboard', 'card.scalability', 'card.load_impact', ...(hasBrowserEvidence ? [] : ['card.journey_risk' as const]), 'card.llm'],
    Time: ['card.anatomy_stack', 'card.time_anatomy', 'card.connection', 'card.payload', 'card.root_cause', 'card.phases_timeline', 'card.iteration_replay', 'card.network_phases', 'card.exemplar_scatter', 'card.exemplars'],
    Errors: errorsSection === 'none' ? ['card.errors_state'] : ['card.errors_timeline', 'card.error_patterns', 'card.soap_breakdown'],
    Infrastructure: ['card.resource_peaks', 'card.infrastructure_timeline', 'card.system_under_test', 'card.imported_dashboards'],
    Browser: ['card.browser', 'card.browser_findings', 'card.interaction_map', 'card.journey_risk'],
    // The Device area keeps its lanes; its report card is the device experience section's.
    Device: ['card.device_experience'],
    Setup: setupSubView === 'runtime' ? ['card.planned_observed_load', 'card.targets', 'card.setup'] : [],
  }
  const liveReportBlocks = () => report
    ? (liveCards[area] ?? []).filter(block => !cardUnavailable[block]).map(block => ({ block, view: cardView[block]?.() }))
    : []
  const openReportBuilder = () => {
    setBuilderLiveBlocks(liveReportBlocks())
    setShowBuilder(true)
  }
  // A click on the run-shape strip opens Performance on that window (PT1.13):
  // the window is the page's view state at once, so the timeline opens on it.
  const openRunWindow = (span: { from: number; to: number }) => {
    changeViewState({ from: span.from, to: span.to })
    setViewState(viewStateRef.current)
    setArea('Performance')
  }
  // The verdict's goal card opens the Performance card on the same window.
  const openGoalAttainmentCard = () => {
    setArea('Performance')
    setPendingFocus('[data-report-focus="goal-attainment"]')
  }
  // "View as table" on the scalability curve: the load impact heatmap, opened and focused.
  const openLoadImpactTable = () => {
    setTimelineTabChoice('heatmap')
    setPendingFocus('[data-report-focus="load-impact"]')
  }
  // Decided once the report is in: not 'archived' for a moment before it arrives.
  const eventsSource: EventSource | 'auto' | null = eventsSourceChoice ?? (initialFocus === 'transaction-drilldown' ? 'archived' : report ? defaultEventSource(report) : null)
  const eventWindow = eventsOrigin !== undefined && (zoomFromMs !== undefined || zoomToMs !== undefined) ? {
    from: zoomFromMs !== undefined ? new Date(eventsOrigin + zoomFromMs).toISOString() : undefined,
    to: zoomToMs !== undefined ? new Date(eventsOrigin + zoomToMs).toISOString() : undefined,
    label: `Timeline time window: ${zoomFromMs !== undefined ? reportTime(eventsOrigin + zoomFromMs, 'axis', { origin: eventsOrigin }) : 'run start'} to ${zoomToMs !== undefined ? reportTime(eventsOrigin + zoomToMs, 'axis', { origin: eventsOrigin }) : 'run end'} elapsed.`,
    onClear: () => changeViewState({ from: undefined, to: undefined }),
  } : undefined
  const metricSlaResults = metricSlaResultsForReport(report)
  // A finding's one link: its section, the content to focus there, and the transaction to select.
  const jumpToFinding = (jump: FindingJump) => {
    if (jump.transaction) selectActionInPopulation('transaction', jump.transaction, '', jump.section)
    else setArea(areaForSection(jump.section), jump.focus === 'telemetry' ? 'telemetry' : 'runtime')
    // The heatmap lives in a tab: open it so the target is not in a hidden panel.
    if (jump.focus === 'load-impact') setTimelineTabChoice('heatmap')
    if (jump.focus) setPendingFocus(`[data-report-focus="${jump.focus}"]`)
  }
  // The Events card in Where time goes, on archived events with errors only.
  const openFailedEvents = () => {
    // Every failed event: no transaction or group selection narrows them.
    archiveModel.onSelectedArchiveGroupChange('')
    archiveModel.onSelectedArchiveActionChange('')
    setExemplarFilterName('')
    archiveModel.onArchiveErrorsOnlyChange(true)
    setEventsSourceChoice('archived')
    // The address drops the transaction too, so a reload or copied link lists every failed event.
    setArea('Time', setupSubView, undefined, true)
    setPendingFocus('[data-report-focus="transaction-drilldown"]')
  }
  const helpAreaKey = sectionForArea(area)
  const defaultHelpTopic = getRunReportDefaultHelpTopic(helpAreaKey)
  const activeHelpTopic = activeHelpTopicId ? getRunReportHelpTopic(activeHelpTopicId, helpAreaKey) : null
  const activeTabId = `result-tab-${helpAreaKey}`
  const activePanelId = `result-panel-${helpAreaKey}`

  return (
    <div className="page run-report-page">
      <div
        className={`workspace-companion-layout${rightRailCollapsed ? ' right-rail-collapsed' : ''}`}
        onFocusCapture={handleMainInteraction}
        onClickCapture={handleMainInteraction}
      >
        <div className="workspace-companion-main run-report-main">
          <div className="run-report-toolbar">
            <div className="run-report-toolbar-identity">
              <div className="run-report-title-row">
                <span className="run-report-kicker">{test.ref_key || test.id}</span>
                <h2 className="run-report-title">{test.name || test.id}</h2>
              </div>
              <p className="run-report-meta-line">
                <StatusBadge status={resolvedStatus} stoppedByOperator={report?.manifest?.termination_reason === 'operator_stopped'} />
                {test.imported_from && <> · <span className="script-health-token" title={formatImportProvenanceSummary(test.imported_from)}>Imported</span></>}
                {' · '}Configured {recordedNumber(facts.vusers)} VUsers for {facts.duration || 'Not recorded'}
                {' · '}Lifecycle elapsed {facts.lifecycleElapsed}
                {hasArchive && report && <> · Archived evidence elapsed {facts.elapsed}</>}
                {environment && <> · {environment.label}: {environment.value}</>}
              </p>
              <div className="run-report-header-qualifiers">
                <ConfidenceChip report={report} hasArchive={hasArchive} onOpenEvidence={() => setArea('Setup', 'telemetry')} />
                <RunReportLensSwitcher activeLens={activeLens} onLensChange={setLens} hint="Sets which sections open first, and the audience for exports and commentary" />
              </div>
            </div>
            <div className="run-report-toolbar-actions">
              {!hasTopbarContributionProvider && (
                <a
                  className="btn btn-secondary btn-sm"
                  href={backToResultsHref}
                  onClick={event => {
                    if (!onBack || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                    event.preventDefault()
                    onBack()
                  }}
                >
                  Back to results
                </a>
              )}
              <button
                className="btn btn-primary btn-sm"
                type="button"
                disabled={!hasArchive}
                aria-expanded={showExport}
                data-help-topic="report-builder"
                onClick={() => setShowExport(true)}
              >
                Export report
              </button>
              {hasArchive && (
                <button
                  className="btn btn-secondary btn-sm"
                  type="button"
                  aria-haspopup="dialog"
                  aria-expanded={showBuilder}
                  data-help-topic="report-builder"
                  data-testid="run-report-draft-button"
                  title={`Open report builder · ${draftDisplayTitle} (${draftBlockCount} ${draftBlockCount === 1 ? 'block' : 'blocks'})`}
                  onClick={openReportBuilder}
                >
                  {draftBlockCount > 0 ? `Report draft (${draftBlockCount})` : 'Report draft'}
                </button>
              )}
              {hasArchive && (
                <button className="btn btn-secondary btn-sm" type="button" aria-haspopup="dialog" aria-expanded={showReview} onClick={() => setShowReview(true)}>
                  {reviewLabel}
                </button>
              )}
              {/^https?:$/.test(window.location.protocol) && (
                <button className="btn btn-ghost btn-sm" type="button" onClick={() => void copyReportLink()}>
                  Copy link
                </button>
              )}
              {!hasTopbarContributionProvider && (
                <button className="btn btn-ghost btn-sm" type="button" onClick={() => setShowNotes(true)}>
                  Run notes
                </button>
              )}
            </div>
          </div>

          {linkCopied && <p className="run-report-muted" role="status">{linkCopied}</p>}

          {(failed || resolvedStatus === 'ABORTED' || facts.reason) && (
            <section className={`run-report-panel run-execution-outcome${failed ? ' run-execution-outcome-failed' : ''}`} aria-label="Execution outcome">
              <h2>{failed ? 'Execution failed' : resolvedStatus === 'ABORTED' ? 'Execution aborted' : 'Recorded execution outcome'}</h2>
              <p>{facts.reason || 'No termination detail was recorded.'}</p>
              <p className="run-report-muted">Execution status is separate from sampled transaction success and performance acceptance.</p>
            </section>
          )}

          {!hasArchive && (
            <section className="run-report-panel run-evidence-notice" aria-label="Evidence availability">
              <div><RunArchiveAvailabilitySummary failure={test.archive_failure} recovery={test.archive_recovery} /></div>
              <button type="button" className="btn btn-secondary" disabled={archiveCheckPending} onClick={() => void checkArchiveAgain()}>
                {archiveCheckPending ? 'Checking…' : 'Check again'}
              </button>
              {archiveCheckError && <p role="alert" className="run-report-error">{archiveCheckError}</p>}
            </section>
          )}

          {hasArchive && <RunArchiveCoverageNotice report={report} />}

          <OrchestrationReturn testId={testId} />

          {hasArchive && (
            <div className="run-report-context run-report-baseline-strip" role="region" aria-label="Compare bar">
              <div className="run-report-baseline-summary">
                <span>
                  Compare with: {compareIds.length ? <strong>{baselineTest?.name || primaryCompareId}</strong> : 'none'}
                  {baselineLoading ? ' (loading baseline…)' : ''}
                  {baselineError ? ` · ${baselineError}` : ''}
                </span>
                {comparison && (
                  <>
                    <span className={`rr-disclosure-pill ${!overlaysOn || comparison.differentPlan || comparison.limitedSamples || comparison.differentObservedLoad || comparison.observedLoadUnknown ? 'warning' : 'muted'}`} data-testid="compare-qualification">
                      {!overlaysOn ? 'Not comparable: overlays off' : comparison.differentPlan ? 'Different load plan: compared on aligned windows' : comparison.summary}
                    </span>
                    <FieldHelpTip label="About this comparison">
                      {`${comparison.summary} ${!overlaysOn ? 'The baseline is from another project or application, so charts here do not draw it. ' : ''}${comparison.missing.length ? `Unverified metadata: ${comparison.missing.join(', ')}. ` : ''}${populationLabels[population]} records: ${comparison.currentRecords ?? 'Unavailable'} versus ${comparison.baselineRecords ?? 'Unavailable'}. Observed peak VUsers: ${report?.overview?.peak_active_vusers ?? 'Unavailable'} versus ${baselineReport?.overview?.peak_active_vusers ?? 'Unavailable'}. ${comparison.revisions} These are descriptive deltas, not proof of a performance regression.${comparison.limitedSamples || comparison.differentObservedLoad || comparison.observedLoadUnknown ? ` Limited comparability: ${[comparison.limitedSamples && 'insufficient sample evidence', comparison.differentObservedLoad && 'different observed load', comparison.observedLoadUnknown && 'observed load unavailable'].filter(Boolean).join('; ')}.` : ''}`}
                    </FieldHelpTip>
                  </>
                )}
                {compareIds.length > 1 && <span className="run-report-muted">Overlays show the first of {compareIds.length} baselines.</span>}
                <div className="run-report-toolbar-actions">
                  {compareIds.length ? (
                    <>
                      <button type="button" className="btn btn-ghost btn-sm" onClick={() => setArea('Comparison')}>Details</button>
                      <button type="button" className="btn btn-ghost btn-sm" aria-haspopup="dialog" aria-expanded={showCompareSettings} onClick={() => setShowCompareSettings(true)}>Settings</button>
                      <button type="button" className="btn btn-ghost btn-sm" onClick={() => setCompare('')}>Clear</button>
                    </>
                  ) : (
                    <button type="button" className="btn btn-ghost btn-sm" onClick={() => setArea('Comparison')}>Add baseline</button>
                  )}
                </div>
              </div>
            </div>
          )}

          <div className="run-report-tabs-bar">
            <TabList className="run-report-areas ux-underline-tabs" role="tablist" aria-label="Result sections">
              {areas.map((name, index) => {
                const tabId = `result-tab-${sectionForArea(name)}`
                const panelId = `result-panel-${sectionForArea(name)}`
                return (
                  <button
                    key={name}
                    type="button"
                    role="tab"
                    className={`ux-underline-tab${area === name ? ' active' : ''}`}
                    id={tabId}
                    aria-controls={area === name ? panelId : undefined}
                    aria-selected={area === name}
                    tabIndex={area === name ? 0 : -1}
                    onClick={() => setArea(name)}
                    onKeyDown={e => {
                      const next = e.key === 'ArrowRight'
                        ? (index + 1) % areas.length
                        : e.key === 'ArrowLeft'
                          ? (index + areas.length - 1) % areas.length
                          : e.key === 'Home'
                            ? 0
                            : e.key === 'End'
                              ? areas.length - 1
                              : -1
                      if (next >= 0) {
                        e.preventDefault()
                        const nextArea = areas[next]
                        setArea(nextArea)
                        document.getElementById(`result-tab-${sectionForArea(nextArea)}`)?.focus()
                      }
                    }}
                  >
                    {AREA_LABELS[name] ?? name}
                    {name === 'Errors' && errorCount !== undefined && <><span aria-hidden="true" className="rr-disclosure-pill muted run-report-tab-count">{errorCount.toLocaleString()}</span><span className="sr-only">, {errorCountLabel}</span></>}
                  </button>
                )
              })}
            </TabList>
          </div>

          {hasArchive && (activeFilterCount > 0 || rightRailCollapsed) && (
            <div className="run-report-active-filters-bar" role="region" aria-label="Active filters">
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => {
                  setFiltersFocusTrigger(prev => prev + 1)
                  setRightRailCollapsed(false)
                  writeStoredString(RUN_REPORT_RIGHT_RAIL_COLLAPSED_KEY, 'false')
                }}
              >
                {activeFilterCount > 0 ? `Filters (${activeFilterCount})` : 'Open filters'}
              </button>
              {hasNonDefaultPopulation && (
                <button
                  type="button"
                  className="run-report-filter-summary-chip"
                  onClick={() => choosePopulation(defaultPopulationChoice)}
                >
                  <span>Population: {populationLabel}</span>
                  <span aria-hidden="true">×</span>
                </button>
              )}
              {selectedItems.length > 0 && (
                <button
                  type="button"
                  className="run-report-filter-summary-chip"
                  onClick={() => changeViewState({ tx: undefined })}
                >
                  <span>
                    {selectedItems.length === 1
                      ? `Item: ${catalogItems.find(i => i.name === selectedItems[0])?.displayName || selectedItems[0]}`
                      : `${selectedItems.length} items selected`}
                  </span>
                  <span aria-hidden="true">×</span>
                </button>
              )}
              {(viewState.from !== undefined || viewState.to !== undefined) && (
                <button
                  type="button"
                  className="run-report-filter-summary-chip"
                  onClick={() => changeViewState({ from: undefined, to: undefined })}
                >
                  <span>Time window active</span>
                  <span aria-hidden="true">×</span>
                </button>
              )}
              {(viewState.vusersMin !== undefined || viewState.vusersMax !== undefined) && (
                <button
                  type="button"
                  className="run-report-filter-summary-chip"
                  onClick={() => changeViewState({ vusersMin: undefined, vusersMax: undefined })}
                >
                  <span>
                    VUsers: {viewState.vusersMin ?? vuserHeatmap.minObservedVusers}–{viewState.vusersMax ?? vuserHeatmap.maxObservedVusers}
                    {selectionGroups.groups.length > 0 ? ` (${selectionGroups.groups.length} group${selectionGroups.groups.length === 1 ? '' : 's'})` : ''}
                  </span>
                  <span aria-hidden="true">×</span>
                </button>
              )}
              {activeFilterCount > 0 && (
                <button type="button" className="run-filter-reset-link" onClick={resetAllReportFilters}>
                  Reset all
                </button>
              )}
            </div>
          )}

          {hasArchive && archiveModel.archiveReport?.metric_populations?.[population]?.transactions === 0 && (
            <p role="status" className="run-report-population-empty">
              <strong>No records in {populationLabel}.</strong> Switch metric population in Filters to see results.
            </p>
          )}

          <section
            role="tabpanel"
            ref={setAreaPanel}
            id={activePanelId}
            aria-labelledby={activeTabId}
            className="run-report-area-content"
          >
            {archiveModel.archiveLoading && <p role="status">Loading archived results…</p>}
            {archiveModel.archiveError && (
              <section className="run-report-panel" aria-label="Report unavailable">
                <h2>Report could not be loaded</h2>
                <p role="alert" className="run-report-error">{archiveModel.archiveError}</p>
                <p>Retry to load the archived findings. Execution details remain available.</p>
                <div className="run-report-toolbar-actions">
                  <a
                    className="btn btn-ghost"
                    href={backToResultsHref}
                    onClick={event => {
                      if (!onBack || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                      event.preventDefault()
                      onBack()
                    }}
                  >
                    Back to results
                  </a>
                  <button type="button" className="btn btn-secondary" onClick={archiveModel.retryArchiveReport} disabled={archiveModel.archiveLoading}>
                    Retry report
                  </button>
                  <button type="button" className="btn btn-ghost" onClick={() => setArea('Setup', 'runtime')}>
                    View execution details
                  </button>
                </div>
              </section>
            )}

            {hasArchive && !archiveModel.archiveError && hasServerWindowScope && windowedReportState.error && (
              <p className="run-report-error" role="alert">{windowedReportState.error}</p>
            )}

            {hasArchive && (
              <div hidden={area !== 'Comparison'}>
                {(area === 'Comparison' || initialComparisonId || comparisonMounted) && (
                  <BaselineComparisonWorkspace
                    key={test.id}
                    test={test}
                    settingsHost={showCompareSettings ? compareSettingsHost : null}
                    initialBaseline={initialCompare}
                    comparisonId={initialComparisonId}
                    canEditPolicy={canPublishConfluence}
                    lens={activeLens}
                    currentHash={effectiveHash}
                    reportSeeds={anatomySeeds}
                    filterNames={selectedItems}
                    activePopulation={population}
                    openDetailRequest={comparisonDetailRequest}
                    onInspectRow={(row, snap) => {
                      setInspectorSelection({ kind: 'comparison-row', row, snapshot: snap })
                      bumpDetailsFocus()
                    }}
                    onSnapshot={(id, selectedBaselineId) => {
                      if (selectedBaselineId !== undefined) setCompareId(selectedBaselineId)
                      onNavigateReport({
                        section: sectionForArea(area),
                        comparisonId: id,
                        compare: selectedBaselineId !== undefined ? (selectedBaselineId || undefined) : (compareId || undefined),
                        lens: activeLens,
                      })
                    }}
                    onAnalyzeRootCause={analyzeAgainstBaseline}
                  />
                )}
              </div>
            )}

            {area === 'Verdict' && hasArchive && !archiveModel.archiveError && (
              <>
                {report && <RunOutcomeSummary report={report} showPopulations={false} rootCauseSummary={liveRootCause} onRootCause={openRootCause} confidenceLevel={confidenceSummary(report).level} />}
                {/* The saved analyst assessment, read-only beside the computed verdict; editors change it under Review & sign-off. */}
                <RunReportVerdictBanner readOnly report={report} annotations={annotations} loading={annotationsLoading} unavailable={Boolean(annotationsError)} />
                {annotationsError && <p className="run-report-error" role="alert">{annotationsError}</p>}
                {report && (
                  <div className="run-report-verdict-charts">
                    <div data-help-topic="sla-margin">{frameCard('card.sla_margin', <SlaMarginChart report={report} collapsed={chartCollapse} />)}</div>
                    <div data-help-topic="run-shape">
                      {frameCard('card.run_shape', <RunShapeStrip
                        history={timelineHistory}
                        slaMs={goalConfig?.p95_latency_ms}
                        errorLimitPct={goalConfig?.max_error_pct}
                        runStartMs={runStartMs}
                        onSelectWindow={openRunWindow}
                        sustainedWindows={sustainedBreachBands}
                      />)}
                    </div>
                    {report.overview?.goal_attainment && (
                      <div data-help-topic="goal-attainment">
                        {frameCard('card.goal_attainment', <GoalTargetComparisonChart
                          history={goalComparisonHistory}
                          archived={report.overview.goal_attainment}
                          tolerancePct={report.overview.goal_attainment.tolerance_pct || REPORT_GOAL_TOLERANCE_PCT}
                          surface="run-report"
                          compact
                          height={200}
                          originMs={scopeOriginMs}
                          intervalLabel={goalIntervalLabel}
                          sampled={Boolean(archiveSummaryDownsampled)}
                          calibration={goalConfig ? goalConfig.calibration ?? null : undefined}
                          calibrationGroupNames={goalCalibrationGroupNames}
                          onOpenDetails={openGoalAttainmentCard}
                          openDetailsLabel="Open in Performance"
                        />)}
                      </div>
                    )}
                  </div>
                )}
                <ReleaseReadinessSummary report={report} />
                {frameCard('card.findings', <RunReportFindings key={testId} findings={findings} onJump={jumpToFinding} notEvaluated={findingsNotEvaluated} />)}
                {report && frameCard('card.group_breakdown',
                  <RunReportGroupBreakdown
                    key={population}
                    report={report}
                    population={population}
                    kpis={kpis}
                    loadLevels={report.load_level_summaries}
                    selectedTransaction={inspectorSelection?.kind === 'transaction' ? inspectorSelection.name : undefined}
                    onSelectTransaction={(name, group) => inspectTransaction(name, group, population)}
                    selectedStageKey={inspectorSelection?.kind === 'load-stage' ? stageSummaryKey(inspectorSelection.stage) : undefined}
                    onSelectStage={inspectLoadStage}
                    viewState={viewState}
                    onViewStateChange={changeViewState}
                    collapse={pageCollapse}
                    populationLabel={populationLabel}
                  />,
                )}
              </>
            )}

            {area === 'Performance' && hasArchive && (
              <>
                {report && frameCard('card.kpi_scorecard', (
                  <RunReportKpiScorecard
                    kpis={kpis}
                    report={report}
                    population={population}
                    collapse={pageCollapse}
                    history={timelineHistory}
                    mode={viewState.kpiMode ?? 'overall'}
                    onModeChange={next => changeViewState({ kpiMode: next === 'overall' ? undefined : next })}
                  />
                ))}
                {frameCard('card.sla_scoreboard', (
                    <TransactionSlaScoreboard
                      rows={scoreboardRows}
                      actionsStats={reportPopulationActions(report, population) ?? undefined}
                      responseTimeSlaResults={population === 'transaction' ? effectiveSlaResults : undefined}
                      population={population}
                      collapse={pageCollapse}
                      history={timelineHistory}
                      groups={scoreboardGroups(report, population, pageCollapse)}
                      viewState={viewState}
                      onViewStateChange={changeViewState}
                      reportFocus="action-summary"
                      selectedAction={archiveModel.selectedArchiveAction}
                      // A row's events are the Events card's, which the selection filters: no second pane here.
                      hideDrilldown
                      onSelectAction={(name, group) => {
                        const targetPop = population === 'action'
                          && !(lookupCaseInsensitive(report?.by_request, name) || (!report?.metric_populations && lookupCaseInsensitive(report?.by_action, name)))
                          && lookupCaseInsensitive(report?.sla_rows, name)
                          ? slaPopulation
                          : (population === 'transaction' || population === 'action' ? population : slaPopulation)
                        selectActionInPopulation(targetPop, name, group || '')
                        // After the selection, which clears it: a scoreboard row also filters the events.
                        setExemplarFilterName(name)
                      }}
                    />
                ))}
                {/* PT2.7: follows the global 1:N item scope, time window, and VUsers range. */}
                {report && <div data-help-topic="latency-distribution">
                  <p className="run-report-muted run-report-distribution-scope" data-testid="distribution-scope">
                    Latency distribution for:{' '}
                    <strong>
                      {selectedItems.length === 1
                        ? (lookupCatalogItem(selectedItems[0])?.displayName || selectedItems[0])
                        : selectedItems.length > 1
                          ? `${selectedItems.length} selected items`
                          : distributionAll}
                    </strong>
                    {latencyVusersMin !== undefined || latencyVusersMax !== undefined
                      ? ` · ${latencyVusersMin ?? vuserHeatmap.minObservedVusers}–${latencyVusersMax ?? vuserHeatmap.maxObservedVusers} VUsers`
                      : ''}
                  </p>
                  {heatmapSelection && (
                    <p className="run-report-muted run-report-distribution-scope" data-testid="heatmap-selection-chip">
                      Heatmap selection: <strong>{heatmapSelection.label}</strong>{' '}
                      <button type="button" className="btn btn-ghost btn-sm" onClick={() => setHeatmapSelection(null)}>Clear heatmap selection</button>
                    </p>
                  )}
                  {frameCard('card.latency_distribution', <LatencyDistribution
                    testId={testId}
                    population={distributionPopulation}
                    itemsMeta={distributionItemsMeta}
                    name={selectedItems.length === 1 ? selectedItems[0] : undefined}
                    names={selectedItems.length > 1 ? selectedItems : undefined}
                    from={eventWindow?.from}
                    to={eventWindow?.to}
                    vusersMin={latencyVusersMin}
                    vusersMax={latencyVusersMax}
                    vuserGroups={selectionGroups.groups.length > 0 ? selectionGroups.groups : undefined}
                    slaMs={distributionSlaMs}
                    runStartMs={scopeOriginMs}
                    onLoaded={handleDistributionLoaded}
                    onSelectTimeWindow={scopeOriginMs !== undefined ? span => changeViewState({ from: span.from, to: span.to }) : undefined}
                    onModeChange={mode => { latencyModeRef.current = mode }}
                  />)}
                </div>}
                {report?.overview?.goal_attainment && (
                  <div data-help-topic="goal-attainment" data-report-focus="goal-attainment">
                    {frameCard('card.goal_attainment', (
                      <>
                        <GoalTargetComparisonChart
                          history={goalComparisonHistory}
                          archived={report.overview.goal_attainment}
                          tolerancePct={report.overview.goal_attainment.tolerance_pct || REPORT_GOAL_TOLERANCE_PCT}
                          surface="run-report"
                          originMs={scopeOriginMs}
                          intervalLabel={goalIntervalLabel}
                          sampled={Boolean(archiveSummaryDownsampled)}
                          calibration={goalConfig ? goalConfig.calibration ?? null : undefined}
                          calibrationGroupNames={goalCalibrationGroupNames}
                          onSelectWindow={scopeOriginMs !== undefined ? span => changeViewState({ from: span.from, to: span.to }) : undefined}
                        />
                        <GoalAttainmentGroupTable groups={report.overview.goal_attainment.by_group} tolerancePct={report.overview.goal_attainment.tolerance_pct || REPORT_GOAL_TOLERANCE_PCT} />
                      </>
                    ))}
                  </div>
                )}
                <div data-timeline="performance">
                  <TimelineHeatmapCard
                    tab={timelineTab}
                    onTabChange={setTimelineTabChoice}
                    heatmapNote={heatmapSelection ? (heatmapNarrows ? `Latency distribution above now shows ${heatmapSelection.label}.` : `${heatmapSelection.label} is outside the Filters range, so Latency distribution above is not narrowed.`) : undefined}
                    timeline={
                      frameCard('card.timeline', (
                                          <SynchronizedTimeline
                                            startedAt={test.started_at}
                                            key={testId}
                                            runId={testId}
                                            baselineId={primaryCompareId}
                                            data={timelineHistory}
                                            annotations={timelineAnnotations}
                                            overlays={timelineOverlays}
                                            onOverlaySelect={selectTimelineOverlay}
                                            goalConfig={goalConfig}
                                            slaPoliciesByGroup={slaPoliciesByGroup}
                                            slaResults={effectiveSlaResults}
                                            slaGroupsOf={catalogSlaGroupsOf}
                                            slaIsAutoRequest={catalogSlaIsAutoRequest}
                                            slaRows={scopedReport?.sla_rows}
                                            loading={archiveSummariesLoading || archiveResourcesLoading || baselineSummaryLoading}
                                            error={archiveSummaryError || archiveResourceError}
                                            showBaseline={timelineShowsBaseline}
                                            countBasis={timelineBasis}
                                            breachWindows={reportBreachWindows?.raw}
                                            viewState={viewState}
                                            onViewStateChange={changeViewState}
                                            hideWindowControls
                                            pickerSection="performance"
                                            filterTransactions={timelineFilterTransactions}
                                            filterGroups={timelineFilterGroups}
                                            filterIsSubset={timelineFilterIsSubset}
                                            timeAxis={timeFormat}
                                            onTimeAxisChange={setTimeFormat}
                                          />
                                        ))
                    }
                    heatmap={frameCard('card.load_impact', renderEvidence('load-impact', { onLoadImpactCellInspect: handleHeatmapCell }))}
                  />
                </div>
                <MetricSlaScoreboard
                  key={`metric-slas-${testId}`}
                  results={metricSlaResults}
                  selectedId={inspectorSelection?.kind === 'metric-sla' ? inspectorSelection.result.sla.id : undefined}
                  onSelect={result => {
                    setInspectorSelection({ kind: 'metric-sla', result })
                    bumpDetailsFocus()
                  }}
                />
                {scalability?.points?.length ? (
                    <div data-report-focus="scalability" data-help-topic="scalability">
                      {frameCard('card.scalability', <ScalabilityCurve scalability={scalability} onViewTable={openLoadImpactTable} onModeChange={mode => { scalabilityModeRef.current = mode }} />)}
                    </div>
                ) : null}
                {hasProtocolActionBreakdowns && (() => {
                  const soapOpCount = Object.keys(report?.by_soap_operation || {}).length
                  const regionCount = Object.keys(report?.by_region || {}).length
                  const netProfileCount = Object.keys(report?.by_network_profile || {}).length
                  return (
                    <details className="run-report-disclosure">
                      <summary>
                        <span className="rr-disclosure-title">Protocol, region, and network breakdowns</span>
                        {(soapOpCount > 0 || regionCount > 0 || netProfileCount > 0) && (
                          <span className="rr-disclosure-meta">
                            {soapOpCount > 0 && <span className="rr-disclosure-pill muted">{soapOpCount} SOAP</span>}
                            {regionCount > 0 && <span className="rr-disclosure-pill muted">{regionCount} regions</span>}
                            {netProfileCount > 0 && <span className="rr-disclosure-pill muted">{netProfileCount} profiles</span>}
                          </span>
                        )}
                      </summary>
                      <div className="rr-disclosure-body">
                        {renderEvidence('action-summary', { embedded: true, omitPrimaryActionTable: true, omitSoapFaults: true, omitSoapPayloadTrend: true })}
                      </div>
                    </details>
                  )
                })()}
                {!hasBrowserEvidence ? (
                  frameCard('card.journey_risk', <JourneyRiskPanel testId={testId} collapsibleWhenUnconfigured />)
                ) : (
                  <p className="run-report-muted">
                    Browser journey risk and page breakdown live in the{' '}
                    <button type="button" className="btn btn-ghost btn-sm" onClick={() => setArea('Browser')}>Browser</button> tab.
                  </p>
                )}
                <MessagingProgressDiagnostics snapshot={report?.messaging_progress} />
                <MessagingDiagnostics series={Object.entries(report?.by_action || {}).map(([name, stats]) => ({ name, messaging: stats.messaging }))} />
                {frameCard('card.llm', <RunReportLLMPanel report={report?.llm ?? report?.llm_inference} />)}
                {test.project_id && (
                  <RunReportProjectPanels
                    key={`${testId}-${test.project_id}`}
                    testId={testId}
                    projectId={test.project_id}
                    history={recordedTimelineHistory}
                    properties={Object.keys(report?.by_property || {}).sort()}
                    canManage={canManageTests}
                  />
                )}
              </>
            )}

            {area === 'Time' && hasArchive && (
              <>
                <div data-help-topic="phase-time-histogram" data-testid="phase-time-histogram-card">
                  <PhaseTimeHistogram
                    key={testId}
                    history={phaseHistogramHistory}
                    unfilteredHistory={archiveSummaryHistory}
                    originMs={scopeOriginMs}
                    fromMs={viewState.from}
                    toMs={viewState.to}
                    sampled={Boolean(archiveSummaryDownsampled)}
                    timeAxis={timeFormat}
                    loading={archiveSummariesLoading}
                    error={archiveSummaryError}
                  />
                  <p className="run-report-muted">All transactions: not narrowed by the selected transactions (follows the time window and VUsers filter).</p>
                </div>
                {(report?.time_anatomy?.transactions?.length || report?.network_phases?.overall) ? (
                  <div data-report-focus="time-anatomy" data-help-topic="time-anatomy-stack">
                    {frameCard('card.anatomy_stack', <TimeAnatomyStack
                      timeAnatomy={report?.time_anatomy}
                      networkPhases={report?.network_phases}
                      collapsed={chartCollapse}
                      selected={scopedSelectedAnatomyAction || undefined}
                      onSelect={name => selectActionInPopulation('transaction', name, '', 'time')}
                    />)}
                  </div>
                ) : null}
                {report?.time_anatomy && frameCard('card.time_anatomy',
                  <TransactionTimeAnatomy
                    testId={testId}
                    anatomy={report.time_anatomy}
                    selectedName={scopedSelectedAnatomyAction}
                    lens={activeLens}
                    hideInlineRowPane={!rightRailCollapsed}
                    onSelectName={name => selectActionInPopulation('transaction', name, '', 'time')}
                    onInspectRequest={(transactionName, row) => {
                      if (row) {
                        setInspectorSelection({ kind: 'anatomy-request', transactionName, row })
                        bumpDetailsFocus()
                      }
                    }}
                    onOpenIteration={openIteration}
                  />,
                )}
                <div data-report-focus="connection-reuse" data-help-topic="connections">
                  {frameCard('card.connection', <ConnectionCard timeAnatomy={report?.time_anatomy} networkPhases={report?.network_phases} />)}
                </div>
                <div data-help-topic="payload">{frameCard('card.payload', <PayloadCard timeline={report?.soap_payload_timeline} runStartMs={runStartMs} />)}</div>
                {frameCard('card.root_cause', <RootCausePanel
                  testId={testId}
                  model={rootCause}
                  report={report}
                  history={recordedTimelineHistory}
                  historyLoading={archiveSummariesLoading || archiveResourcesLoading}
                  canAnalyze={canPublishConfluence}
                  baselineTestId={primaryCompareId || undefined}
                  baselineName={baselineTest?.name}
                  route={initialRootCause || {}}
                  onRouteChange={navigateRootCause}
                  liveSummary={liveRootCause}
                  onCopyLink={/^https?:$/.test(window.location.protocol) ? () => void copyReportLink() : undefined}
                  settingsHref={canManageProject ? settingsHref('analysis', effectiveHash) : undefined}
                  projectId={test.project_id || 'default'}
                  canAcceptCauses={canManageProject}
                  scenarioId={test.scenario_id}
                  monitorEvidenceHref={monitorEvidenceHref}
                  monitorSourcesHref={monitorSourcesHref}
                  hypothesisActions={hypothesisActions}
                />)}
                {/* PT2.10: the phases over time, on the shared zoom window. */}
                {hasPhaseHistory && (
                  <div data-help-topic="phases-over-time">
                    {/* The tiles' run figures, weighted by request; the lane's legend means are per interval. */}
                    {report?.network_phases?.overall && (
                      <p className="run-report-muted" data-testid="phase-run-averages">
                        Run averages per request: DNS {formatMetric('p95', report.network_phases.overall.avg_dns_ms)} · Connect {formatMetric('p95', report.network_phases.overall.avg_connect_ms)} · TLS {formatMetric('p95', report.network_phases.overall.avg_tls_ms)} · TTFB {formatMetric('p95', report.network_phases.overall.avg_ttfb_ms)}{phaseDownloadMs !== undefined && <> · Download {formatMetric('p95', phaseDownloadMs)}</>}{phaseUnsplitMs !== undefined && phaseUnsplitMs > 0 && <> · No TTFB (unsplit) {formatMetric('p95', phaseUnsplitMs)}</>}. The legend below gives each phase&apos;s mean of interval averages.
                      </p>
                    )}
                    {frameCard('card.phases_timeline', <SectionTimeline
                      section="time"
                      lanes={timelineGraphsDefaultIn('time')}
                      startedAt={test.started_at}
                      key={testId}
                      runId={testId}
                      data={timelineHistory}
                      annotations={timelineAnnotations}
                      loading={archiveSummariesLoading || archiveResourcesLoading}
                      error={archiveSummaryError || archiveResourceError}
                      viewState={viewState}
                      onViewStateChange={changeViewState}
                      hideWindowControls
                    />)}
                  </div>
                )}
                {report && (iterationTarget ? frameCard('card.iteration_replay',
                  <IterationReplay testId={testId} index={report.iterations} target={iterationTarget} onTargetChange={setIterationTarget} />,
                ) : (
                  <details className="run-report-disclosure">
                    <summary>
                      <span className="rr-disclosure-title">Iteration replay</span>
                      {report.iterations?.iterations_total ? (
                        <span className="rr-disclosure-meta">
                          <span className="rr-disclosure-pill muted">{report.iterations.iterations_total.toLocaleString()} iterations</span>
                        </span>
                      ) : null}
                    </summary>
                    <div className="rr-disclosure-body">
                      {frameCard('card.iteration_replay', <IterationReplay embedded testId={testId} index={report.iterations} target={iterationTarget} onTargetChange={setIterationTarget} />)}
                    </div>
                  </details>
                ))}
                {frameCard('card.network_phases', <RunReportDiagnostics part="network" report={report} phaseTiles={!hasPhaseHistory} />)}
                {/* PT2.12: the way into individual samples; a click inspects one, a brush narrows the event list. */}
                <div data-help-topic="exemplar-scatter">
                  {frameCard('card.exemplar_scatter', <ExemplarScatter
                    testId={testId}
                    population={population}
                    name={scopedExemplarFilterName || undefined}
                    names={!scopedExemplarFilterName && selectedItems.length > 0 ? selectedItems : undefined}
                    from={eventWindow?.from}
                    to={eventWindow?.to}
                    vusersMin={viewState.vusersMin}
                    vusersMax={viewState.vusersMax}
                    vuserGroups={selectionGroups.groups.length > 0 ? selectionGroups.groups : undefined}
                    slaMs={goalConfig?.p95_latency_ms}
                    runStartMs={eventsOrigin}
                    selectedTraceId={inspectorSelection?.kind === 'exemplar' ? inspectorSelection.exemplar.trace_id : undefined}
                    selectedExemplar={inspectorSelection?.kind === 'exemplar' ? inspectorSelection.exemplar : undefined}
                    onInspect={(_traceId, exemplar) => {
                      if (eventsSource === 'archived') setEventsSourceChoice('exemplars')
                      setInspectorSelection({ kind: 'exemplar', exemplar })
                      bumpDetailsFocus()
                    }}
                    onBrush={eventsOrigin !== undefined ? span => changeViewState({ from: span.from, to: span.to }) : undefined}
                  />)}
                </div>
                {frameCard('card.exemplars', <ArchiveExemplarBrowser
                  testId={testId}
                  report={report}
                  population={population}
                  initialName={exemplarFilterName}
                  onNameFilterChange={setExemplarFilterName}
                  scopedNames={selectedItems.length > 0 ? selectedItems : undefined}
                  vusersMin={viewState.vusersMin}
                  vusersMax={viewState.vusersMax}
                  vuserGroups={selectionGroups.groups.length > 0 ? selectionGroups.groups : undefined}
                  selectedTraceId={inspectorSelection?.kind === 'exemplar' ? inspectorSelection.exemplar.trace_id : undefined}
                  selectedExemplar={inspectorSelection?.kind === 'exemplar' ? inspectorSelection.exemplar : undefined}
                  onInspectExemplar={exemplar => {
                    setInspectorSelection({ kind: 'exemplar', exemplar })
                    bumpDetailsFocus()
                  }}
                  source={eventsSource}
                  onSourceChange={setEventsSourceChoice}
                  archivedEvents={renderEvidence('transactions', { embedded: true })}
                  timeWindow={eventWindow}
                  onViewChange={view => { exemplarsViewRef.current = view }}
                />)}
                <BusinessKeyLookup
                  key={`${testId}::${test.project_id || 'default'}`}
                  testId={testId}
                  projectId={test.project_id || 'default'}
                  canLookup={canPublishConfluence}
                  canApprove={canManageProject}
                  settingsHref={canManageProject ? settingsHref('analysis', effectiveHash) : undefined}
                  onReplayIteration={openIteration}
                />
                {(() => {
                  const browserEvidenceBlock = (
                    <details className="run-report-disclosure" data-help-topic="browser-evidence">
                      <summary>
                        <span className="rr-disclosure-title">Browser evidence</span>
                        <span className="rr-disclosure-meta">
                          <span className="rr-disclosure-pill muted">{hasBrowserEvidence ? 'Captured' : 'No browser VUsers'}</span>
                        </span>
                      </summary>
                      <div className="rr-disclosure-body">
                        {hasBrowserEvidence ? (
                          <>
                            <p>
                              Browser findings, baseline comparison, interaction patterns, and resource drill-down are under{' '}
                              <button type="button" className="btn btn-ghost btn-sm" onClick={() => setArea('Browser')}>Browser</button>.
                            </p>
                            {renderEvidence('report-browser-summary', { embedded: true })}
                          </>
                        ) : (
                          <p className="run-report-muted">
                            No browser VUsers or Web Vitals ran in this test. Open retained archive resource inspection below to inspect synthetic HARs or captured entries.
                          </p>
                        )}
                        {renderEvidence('report-browser-resources', { embedded: true })}
                      </div>
                    </details>
                  )
                  const executionPathBlock = (
                    <details className="run-report-disclosure" data-help-topic="execution-path-analysis">
                      <summary>
                        <span className="rr-disclosure-title">Execution path analysis</span>
                        {archiveModel.archiveAnalysis?.graph?.nodes?.length ? (
                          <span className="rr-disclosure-meta">
                            <span className="rr-disclosure-pill muted">{archiveModel.archiveAnalysis.graph.nodes.length} nodes</span>
                          </span>
                        ) : null}
                      </summary>
                      <div className="rr-disclosure-body">
                        {renderEvidence('report-analysis', { embedded: true })}
                      </div>
                    </details>
                  )
                  return hasBrowserEvidence ? <>{browserEvidenceBlock}{executionPathBlock}</> : <>{executionPathBlock}{browserEvidenceBlock}</>
                })()}
              </>
            )}

            {area === 'Errors' && hasArchive && report && (errorsSection === 'none' ? (
              // PT2.13: nothing broke, so the section is one line.
              frameCard('card.errors_state', <p className="run-report-panel run-report-errors-none" data-testid="errors-none">{noErrorsSentence(report)}</p>)
            ) : (
              <>
                <div data-help-topic="error-timeline">
                  {frameCard('card.errors_timeline', <SectionTimeline
                    section="errors"
                    lanes={['errorTypes', 'errors']}
                    countBasis={timelineBasis}
                    startedAt={test.started_at}
                    key={testId}
                    runId={testId}
                    data={timelineHistory}
                    annotations={timelineAnnotations}
                    goalConfig={goalConfig}
                    loading={archiveSummariesLoading || archiveResourcesLoading}
                    error={archiveSummaryError || archiveResourceError}
                    viewState={viewState}
                    onViewStateChange={changeViewState}
                    hideWindowControls
                    filterTransactions={timelineFilterTransactions}
                    filterGroups={timelineFilterGroups}
                    filterIsSubset={timelineFilterIsSubset}
                  />)}
                </div>
                <div data-report-focus="error-patterns">{frameCard('card.error_patterns', renderEvidence('report-error-patterns'))}</div>
                {/* SOAP faults by code and category, and their trend: errors, not workload. */}
                {frameCard('card.soap_breakdown', renderEvidence('report-soap-faults', { embedded: true }))}
                <p className="run-report-muted">
                  The events behind these errors are in the Events card.{' '}
                  <button type="button" className="btn btn-ghost btn-sm" onClick={openFailedEvents}>Show failed events</button>
                </p>
              </>
            ))}

            {area === 'Infrastructure' && hasArchive && (
              <>
                {/* Load generators: resource peaks and host facts, then their lanes on the run's time axis. */}
                {frameCard('card.resource_peaks', <RunReportDiagnostics part="generators" report={report} />)}
                <div data-help-topic="generator-lanes">
                  {frameCard('card.infrastructure_timeline', <SectionTimeline
                    section="infrastructure"
                    lanes={['cpu', 'memory', 'network', 'disk', 'gc']}
                    startedAt={test.started_at}
                    key={testId}
                    runId={testId}
                    data={timelineHistory}
                    annotations={timelineAnnotations}
                    loading={archiveSummariesLoading || archiveResourcesLoading}
                    error={archiveSummaryError || archiveResourceError}
                    viewState={viewState}
                    onViewStateChange={changeViewState}
                    hideWindowControls
                    onGraphsChange={graphs => { infrastructureGraphsRef.current = graphs }}
                  />)}
                </div>
                {/* System under test: monitor evidence and imported dashboards, or a caveat that it was not observed. */}
                {frameCard('card.system_under_test', <section className="run-report-sut" aria-label="System under test" data-report-focus="monitor-evidence" data-help-topic="system-under-test">
                  <div className="run-report-section-heading">
                    <div>
                      <h2>System under test</h2>
                      {(sutState === 'observed' || importedDashboardsPresent === true) && <p>Server-side monitoring captured over the run window.</p>}
                    </div>
                  </div>
                  {sutState && sutState !== 'observed' && importedDashboardsPresent === false && (
                    <div className="run-report-panel run-report-sut-caveat" role="note">
                      <p>{sutState === 'no-data'
                        ? 'Server-side monitoring was configured but returned no data. Server resources were not observed in this run.'
                        : 'No server-side monitoring was attached. Server resources were not observed in this run.'}</p>
                      <a className="btn btn-ghost btn-sm" href={monitoringSetupHref}>{sutState === 'no-data' ? 'Review monitoring sources' : 'Set up monitoring sources'}</a>
                    </div>
                  )}
                  {/* Observed, but by evidence this band does not draw (target metrics on resource samples, say): say where it is. */}
                  {sutState === 'observed' && !hasMonitorEvidence && importedDashboardsPresent === false && (
                    <div className="run-report-muted" data-testid="sut-evidence-elsewhere">
                      {sutTiers.length > 0 && (
                        <p>Server-side data was captured ({sutTiers.map(tier => `${tier.label}: ${(tier.count ?? 0).toLocaleString()}`).join(', ')}). It is in the archive's evidence files under Setup &amp; evidence, Raw evidence downloads.</p>
                      )}
                      {archivedDashboards.length > 0 && (
                        <>
                          <p>Imported dashboard panels were frozen with this report, but their live snapshot is no longer available here. Their summaries are in the Executive and Engineer exports (Imported dashboard panels):</p>
                          <ul>{archivedDashboards.map((dashboard, index) => <li key={`${dashboard.title}-${index}`}>{dashboard.title || 'Dashboard'}: {dashboard.panels.map(panel => panel.title).filter(Boolean).join(', ') || `${dashboard.panels.length} panels`}</li>)}</ul>
                        </>
                      )}
                    </div>
                  )}
                  {hasMonitorEvidence && renderEvidence('report-monitor-evidence', { embedded: true })}
                  {frameCard('card.imported_dashboards', <ImportedDashboardPanels test={test} baselineTest={baselineReadyTest} onAvailabilityChange={setImportedDashboardsPresent} />)}
                </section>)}
              </>
            )}

            {area === 'Browser' && hasArchive && !archiveModel.archiveError && (
              <BrowserIntelligenceView
                testId={testId}
                projectId={test.project_id || 'default'}
                canEvaluate={canPublishConfluence}
                rootCause={rootCause}
                onOpenDiagnostics={() => setArea('Time')}
                frame={frameCard}
                hasArchive={hasArchive}
                test={test}
                report={report}
              />
            )}
            {!hasArchive && area === 'Browser' && <p>Browser intelligence reads the run&apos;s archive. Check archive availability above.</p>}

            {area === 'Device' && hasArchive && report && (
              <LazyLoadBoundary title="The Device area could not be loaded.">
                <Suspense fallback={<LoadingState what="device lanes" />}>
                  <DeviceExperienceArea
                    key={testId}
                    testId={testId}
                    test={test}
                    report={report}
                    history={timelineHistory}
                    annotations={timelineAnnotations}
                    loading={archiveSummariesLoading || archiveResourcesLoading}
                    error={archiveSummaryError || archiveResourceError}
                    viewState={viewState}
                    onViewStateChange={changeViewState}
                    timeAxis={timeFormat}
                    onTimeAxisChange={setTimeFormat}
                  />
                </Suspense>
              </LazyLoadBoundary>
            )}
            {area === 'Device' && hasArchive && !report && (
              <p className="run-report-muted" role="note">
                {archiveModel.archiveLoading ? 'Loading archived results…' : 'Device lanes read the run’s archived report, which is not available. Check archive availability above.'}
              </p>
            )}
            {!hasArchive && area === 'Device' && <p>Device lanes read the run&apos;s archive. Check archive availability above.</p>}

            {area === 'Setup' && (
              <>
                <div className="run-report-subview-bar">
                  <SegmentedControl<SetupSubView>
                    ariaLabel="Setup and evidence views"
                    value={setupSubView}
                    onChange={selectSetupSubView}
                    options={[
                      { value: 'runtime', label: 'Configuration & runtime' },
                      { value: 'telemetry', label: 'Telemetry & archive integrity' },
                    ]}
                  />
                </div>
                {setupSubView === 'runtime' ? (
                  <>
                    <RunExecutionDetails
                      manifestModel={manifestModel}
                      test={test}
                      report={report}
                      history={recordedTimelineHistory}
                      historyLoading={archiveSummariesLoading}
                      historyError={archiveSummaryError}
                      hideFacts={Boolean(hasArchive)}
                      omitTelemetryDuplicate={Boolean(hasArchive)}
                      collapsibleGroups
                      frame={frameCard}
                      currentHash={effectiveHash}
                      onEditScript={onEditScript}
                      onOpenScenario={onOpenScenario}
                    />
                    {test.data_pools?.some(binding => binding.access_mode === 'live') && (
                      <LiveTablesPanel key={`live-${testId}`} testId={testId} projectId={test.project_id} />
                    )}
                  </>
                ) : hasArchive ? (
                  <div data-report-focus="telemetry" className="run-report-area-content">
                    <TelemetryAcceptanceVerdict verdict={report?.telemetry_acceptance} />
                    <TelemetryStageDistributions
                      archived
                      stages={report?.manifest?.telemetry_stage_distributions}
                      startedAt={test.started_at}
                    />
                    {renderEvidence('report-completeness', { embedded: true })}
                    {report && (
                      <section className="run-outcome-summary run-report-panel">
                        <h2>Metric populations</h2>
                        <RunMetricPopulations report={report} />
                      </section>
                    )}
                    {renderEvidence('report-metadata', { deduplicateExecutionMetadata: true, embedded: true, omitMonitorEvidence: true })}
                    <section className="run-report-panel">
                      <h2>Raw evidence downloads</h2>
                      {renderEvidence('report-assets', { embedded: true, onDownloadBundle: () => { void archiveModel.onDownloadArchive() } })}
                    </section>
                    <details className="run-report-disclosure">
                      <summary>
                        <span className="rr-disclosure-title">Archived intervals</span>
                        {report?.summary_timeline?.length ? (
                          <span className="rr-disclosure-meta">
                            <span className="rr-disclosure-pill muted">{report.summary_timeline.length.toLocaleString()} intervals</span>
                          </span>
                        ) : null}
                      </summary>
                      <div className="rr-disclosure-body">
                        {renderEvidence('report-summary-timeline', { embedded: true })}
                      </div>
                    </details>
                  </div>
                ) : (
                  <RunExecutionDetails
                    manifestModel={manifestModel}
                    test={test}
                    report={null}
                    evidenceOnly
                    currentHash={effectiveHash}
                    onEditScript={onEditScript}
                    onOpenScenario={onOpenScenario}
                  />
                )}
              </>
            )}

            {!hasArchive && area === 'Verdict' && (
              <>
                <RunExecutionFacts test={test} report={null} manifest={manifestModel.manifest} />
                <section className="run-report-panel">
                  <h2>Investigate this run</h2>
                  <p>Performance acceptance is not assessed here. Review the recorded reason, lifecycle events, and available evidence before deciding whether to rerun.</p>
                  <div className="run-report-toolbar-actions">
                    <button type="button" className="btn btn-primary" onClick={() => setArea('Setup', 'runtime')}>
                      Review execution events
                    </button>
                    <button type="button" className="btn btn-secondary" onClick={() => setArea('Setup', 'telemetry')}>
                      View retained evidence
                    </button>
                  </div>
                </section>
              </>
            )}
            {!hasArchive && area === 'Comparison' && <p>Baseline comparison requires saved transaction and resource archives. Check archive availability above.</p>}
            {!hasArchive && (area === 'Errors' || area === 'Infrastructure') && <p>This section reads the run&apos;s archive. Check archive availability above.</p>}
            {!hasArchive && area === 'Performance' && <RetainedRunMetrics test={test} />}
            {!hasArchive && area === 'Time' && (
              <>
                <RetainedRunDiagnostics test={test} />
                <RunExecutionDetails
                  manifestModel={manifestModel}
                  test={test}
                  report={null}
                  evidenceOnly
                  currentHash={effectiveHash}
                  onEditScript={onEditScript}
                  onOpenScenario={onOpenScenario}
                />
              </>
            )}
          </section>
        </div>

        <RunReportRightRail
          test={test}
          selection={inspectorSelection}
          onClearSelection={() => setInspectorSelection(null)}
          slaRows={slaRows}
          responseTimeSlaRows={report?.transaction_response_time_sla_results}
          actionsStats={reportPopulationActions(report, population) ?? undefined}
          drilldownTransactions={archiveModel.archiveTransactions}
          loadingTransactions={archiveModel.archiveTransactionsLoading}
          collapsed={rightRailCollapsed}
          onToggleCollapsed={toggleRightRail}
          onOpen={() => setRightRailCollapsed(false)}
          detailsFocusTrigger={detailsFocusTrigger}
          helpFocusTrigger={helpFocusTrigger}
          filtersFocusTrigger={filtersFocusTrigger}
          filtersActiveCount={activeFilterCount}
          filtersSlot={hasArchive ? (
            <RunReportFiltersPanel
              population={selectedPopulationChoice}
              itemPopulation={population}
              populationOptions={populationFilterOptions}
              onPopulationChange={choosePopulation}
              catalogItems={catalogItems}
              selectedNames={selectedItems}
              onSelectedNamesChange={nextNames => changeViewState({ tx: nextNames.length > 0 ? nextNames : undefined })}
              timelineData={filterTimelineHistory}
              startedAt={test.started_at}
              startIndex={windowStartIndex}
              endIndex={windowEndIndex}
              onTimeWindowChange={handleTimeWindowChange}
              breachWindows={reportBreachWindows?.raw ? breachWindowsAsTimeline(reportBreachWindows.raw) : undefined}
              timeFormat={timeFormat}
              onTimeFormatChange={setTimeFormat}
              vuserHeatmap={vuserHeatmap}
              vusersMin={viewState.vusersMin}
              vusersMax={viewState.vusersMax}
              selectionGroups={selectionGroups}
              onVUsersChange={(nextMin, nextMax) => changeViewState({ vusersMin: nextMin, vusersMax: nextMax })}
              activeFilterCount={activeFilterCount}
              onResetAll={resetAllReportFilters}
              scopedLoading={hasServerWindowScope && windowedReportState.loading}
            />
          ) : undefined}
          defaultHelpTopic={defaultHelpTopic}
          activeHelpTopic={activeHelpTopic}
          onClearHelpTopic={() => setActiveHelpTopicId(null)}
          currentHash={effectiveHash}
          onFocusTimeAnatomy={txName => {
            selectActionInPopulation('transaction', txName, '', 'time')
            setPendingFocus('[data-report-focus="time-anatomy"]')
          }}
          onOpenExemplars={(txName, targetPopulation) => {
            if (txName && selectedItems.length > 0 && !selectedItems.includes(txName)) changeViewState({ tx: undefined })
            const nextPopulation = targetPopulation && (report?.metric_populations?.[targetPopulation]?.transactions ?? 0) > 0 ? targetPopulation : undefined
            if (nextPopulation) setPopulationChoice(nextPopulation)
            setExemplarFilterName(txName || '')
            setEventsSourceChoice('exemplars')
            setArea('Time', setupSubView, nextPopulation)
            setPendingFocus('[data-report-focus="transaction-drilldown"]')
          }}
          onOpenEventDrilldown={(txName, group, targetPopulation) => {
            if (txName && selectedItems.length > 0 && !selectedItems.includes(txName)) changeViewState({ tx: undefined })
            if (txName || group) explicitSelectionRun.current = testId
            const nextPopulation = targetPopulation && (report?.metric_populations?.[targetPopulation]?.transactions ?? 0) > 0 ? targetPopulation : undefined
            if (nextPopulation) setPopulationChoice(nextPopulation)
            if (txName) {
              archiveModel.onSelectedArchiveGroupChange(group || '')
              archiveModel.onSelectedArchiveActionChange(txName)
            } else if (group) {
              archiveModel.onSelectedArchiveGroupChange(group)
              archiveModel.onSelectedArchiveActionChange('')
            }
            setExemplarFilterName(txName || '')
            setEventsSourceChoice('archived')
            setArea('Time', setupSubView, nextPopulation)
            setPendingFocus('[data-report-focus="transaction-drilldown"]')
          }}
          onOpenComparisonDetail={row => {
            setArea('Comparison')
            setComparisonDetailRequest(prev => ({ row, seq: (prev?.seq ?? 0) + 1 }))
          }}
          onSelectAnalysisItem={next => {
            setInspectorSelection(next)
            bumpDetailsFocus()
          }}
        />
      </div>

      {hasArchive && (
        <RunReportExportDialog
          open={showExport}
          onClose={() => setShowExport(false)}
          testId={testId}
          testName={test.name}
          activeLens={activeLens}
          onLensChange={setLens}
          population={population}
          populationLabel={populationLabel}
          scopeSummary={
            hasServerWindowScope && selectedItems.length > 0
              ? 'active time and load filters (selected items scope scenario groups)'
              : hasServerWindowScope
                ? 'active time and load filters'
                : selectedItems.length > 0
                  ? 'whole captured run (item filter applies interactively on page)'
                  : undefined
          }
          canIncludeHar={canManageTests}
          canPublishConfluence={canPublishConfluence}
          onOpenBuilder={openReportBuilder}
          downloadHTML={(id, lens) => api.downloadTestReport(id, lens, {
            comparisonId: initialComparisonId,
            population: exportPopulation,
            from: scopeFromIso,
            to: scopeToIso,
            vusersMin: viewState.vusersMin,
            vusersMax: viewState.vusersMax,
            vuserGroups: selectionGroups.groups.length > 0 ? selectionGroups.groups : undefined,
          })}
          downloadFormat={(id, lens, format) => api.downloadTestReportFormat(id, lens, format, {
            comparisonId: initialComparisonId,
            population: exportPopulation,
            from: scopeFromIso,
            to: scopeToIso,
            vusersMin: viewState.vusersMin,
            vusersMax: viewState.vusersMax,
            vuserGroups: selectionGroups.groups.length > 0 ? selectionGroups.groups : undefined,
          })}
          downloadDataset={(id, options) => datasetApi.downloadTestDataset(id, options)}
          publishPowerBI={api.publishTestToPowerBI}
          getPowerBIStatus={api.getPowerBIPublishStatus}
        />
      )}

      {hasArchive && (
        <SlideOverDrawer
          open={showCompareSettings}
          title="Comparison settings"
          subtitle="Load alignment, thresholds and mappings for the baseline comparison. Apply to evaluate them; Details on the Compare bar shows the results."
          widthPx={560}
          onClose={() => setShowCompareSettings(false)}
        >
          <div ref={setCompareSettingsHost} />
        </SlideOverDrawer>
      )}

      {showNotes && (
        <TestNotesDialog
          testId={testId}
          testName={test.name}
          initialDraft={noteDraft || undefined}
          onClose={() => { setShowNotes(false); setNoteDraft('') }}
        />
      )}
      {hasArchive && (
        <SlideOverDrawer
          open={showReview}
          title={reviewLabel}
          subtitle={canSignOff
            ? 'The analyst assessment, commentary and timeline annotations. The Verdict section shows the saved assessment beside the computed verdict.'
            : 'The analyst assessment, commentary and timeline annotations, to read.'}
          busy={savingAnnotations || annotationsBusy || loadingLatestVerdict}
          hasUnsavedChanges={verdictDirty || annotationDraftDirty}
          discardMessage="Discard the unsaved assessment or annotation and close?"
          widthPx={560}
          onClose={() => {
            // Closing after the prompt drops the draft: what the drawer shows is what is saved.
            discardVerdictDraft()
            setAnnotationDraftDirty(false)
            setAnnotationsBusy(false)
            setShowReview(false)
          }}
        >
          <div className="run-report-review-drawer">
            {canSignOff ? (
              <RunReportVerdictBanner
                report={report}
                annotations={annotations}
                status={verdictDraft.status}
                explanation={verdictDraft.explanation}
                // Loading the latest assessment replaces the draft: no edit or save meanwhile.
                saving={savingAnnotations || annotationsLoading || loadingLatestVerdict}
                disabled={!annotations}
                onStatusChange={updateVerdictStatus}
                onExplanationChange={updateVerdictExplanation}
                onSaveOverride={saveOverride}
              />
            ) : (
              <RunReportVerdictBanner readOnly report={report} annotations={annotations} loading={annotationsLoading} unavailable={Boolean(annotationsError)} />
            )}
            {annotationsError && <p className="run-report-error" role="alert">{annotationsError}</p>}
            {canSignOff && verdictConflict && (
              <div className="run-report-commentary-actions">
                <button type="button" className="btn btn-secondary btn-sm" disabled={loadingLatestVerdict || savingAnnotations} onClick={() => void loadLatestVerdict()}>
                  {loadingLatestVerdict ? 'Loading latest assessment…' : 'Load latest assessment'}
                </button>
              </div>
            )}
            <section className="run-report-panel run-report-commentary-summary" aria-label="Commentary">
              <h3>{REPORT_LENS_LABELS[activeLens]} commentary</h3>
              {annotations?.executive_narrative?.trim() ? (
                <>
                  {/* A saved narrative keeps the population it was written for. */}
                  {annotations.narrative_population && annotations.narrative_population !== exportPopulation && (
                    <span className="ux-type-chip">written for {narrativePopulationText(annotations)}</span>
                  )}
                  <p>{annotations.executive_narrative}</p>
                </>
              ) : (
                <p className="run-report-muted">No commentary yet.</p>
              )}
              {canSaveReport && <div className="run-report-commentary-actions">
                {/* The builder opens over the page on this audience's commentary; an unsaved assessment or annotation is discarded first (after the prompt). */}
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={async () => {
                    if ((annotationDraftDirty || verdictDirty) && !(await confirmAction('Discard the unsaved assessment or timeline annotation and open the commentary editor?', { title: 'Discard changes', confirmLabel: 'Discard', destructive: true }))) return
                    if (verdictDirty) discardVerdictDraft()
                    setAnnotationDraftDirty(false)
                    setAnnotationsBusy(false)
                    setShowReview(false)
                    setBuilderCommentaryLens(activeLens)
                    openReportBuilder()
                  }}
                >
                  Edit {REPORT_LENS_LABELS[activeLens]} commentary &amp; findings
                </button>
              </div>}
            </section>
            <RunAnnotations
              key={`annotations-${testId}`}
              testId={testId}
              startedAt={test.started_at}
              canEdit={canSignOff}
              onAnnotationsChange={setTimelineAnnotations}
              onDraftChange={setAnnotationDraftDirty}
              onBusyChange={setAnnotationsBusy}
              reloadKey={annotationReload}
              defaultCollapsedWhenEmpty
            />
          </div>
        </SlideOverDrawer>
      )}

      {showBuilder && hasArchive && (
        <LazyLoadBoundary dialog title="The report builder could not be loaded." onDismiss={() => { setShowBuilder(false); setBuilderCommentaryLens(undefined) }}>
        <Suspense fallback={<LoadingState what="report builder" />}>
          <ReportBuilder
            testId={testId}
            testName={test.name}
            projectId={test.project_id || 'default'}
            lens={activeLens}
            commentaryLens={builderCommentaryLens}
            sectionLabel={AREA_LABELS[area] ?? area}
            liveBlocks={builderLiveBlocks}
            getContext={blockContext}
            canSave={canSaveReport}
            canEditAssessment={canSignOff}
            onAnnotationsSaved={handleAnnotationsSaved}
            onClose={() => { setShowBuilder(false); setBuilderCommentaryLens(undefined) }}
          />
        </Suspense>
        </LazyLoadBoundary>
      )}
    </div>
  )
}
