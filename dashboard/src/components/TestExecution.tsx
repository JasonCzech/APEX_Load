import { javaHTTPActionsFromArchive } from '../utils/javaHttpDiagnostics'
import JavaHTTPDiagnostics from './JavaHTTPDiagnostics'
import MessagingProgressDiagnostics from './MessagingProgressDiagnostics'
import MessagingDiagnostics from './MessagingDiagnostics'
import RunAnnotations from './RunAnnotations'
import NativeAnalyticsPanel, { NativePanelAuthoring, NativeProjectPanels } from './NativeAnalyticsPanel'
import ObjectHistory from './ObjectHistory'
import ExecutionPlanRunLink from './ExecutionPlanRunLink'
import { OrchestrationReturn } from './OrchestrationReturn'
import { Suspense, lazy, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'

import {
  MetricsHistoryPoint,
  TestSummary,
} from '../types'
import { isTestWorkspaceTab, type TestWorkspaceTabID } from '../appRouting'
import { isCompletedTestStatus } from '../utils/testStatusUtils'
import { topbarRunStatusLabel } from '../appTopbar'
import { useTopbarContribution, type TopbarContribution, type TopbarMetaTone } from '../hooks/TopbarContributionProvider'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { getCommandCenterDefaultHelpTopic } from './commandCenterHelpCatalog'
import WorkspaceCompanionRail from './ux/WorkspaceCompanionRail'
import { useWorkspaceCompanionRailState } from './ux/workspaceCompanionRailState'
import { formatRunClock, isValidDurationInput, parseDurationToSeconds } from '../utils/timeUtils'
import { runActiveSeconds } from './runReport/executionPresentation'
import { useExecutionActionBridge } from './useExecutionActionBridge'
import { useExecutionArchiveResourceHistory } from './useExecutionArchiveResourceHistory'
import { useExecutionArchiveSummaryHistory } from './useExecutionArchiveSummaryHistory'
import { useExecutionArchiveModel } from './useExecutionArchiveModel'
import { useExecutionLiveControls } from './useExecutionLiveControls'
import { useExecutionMetricsStream } from './useExecutionMetricsStream'
import { useClientRenderReporter } from './clientRenderReporter'
import { ProjectContext } from '../hooks/projectContext'
import { useRunActionConfirmation } from './useRunActionConfirmation'
import { useExecutionTestPolling } from './useExecutionTestPolling'
import { useExecutionViewState } from './useExecutionViewState'
import TestExecutionCharts from './TestExecutionCharts'
import TransactionResponseTimeSLATable from './TransactionResponseTimeSLATable'
import { hasMetricSlaStatus, judgedMetricSlas as judgedMetricSlasFor, useMetricSlaLiveStatus } from './useMetricSlaLiveStatus'
import { metricSlaRouteLatencyLines } from './metricSlaChartLines'
import type { TransactionSlaPolicyMap } from './testExecutionChartModel'
import TestExecutionManifestCard from './TestExecutionManifestCard'
import type { ReportProfileId } from './reportTypeOptions'
import TestNotesDialog from './TestNotesDialog'
import ConfirmRunActionModal from './ConfirmRunActionModal'
import { pauseDurationNote } from './runActionConfirmation'
import TestExecutionStatusPanels from './TestExecutionStatusPanels'
import GRPCDiagnosticsPanel from './GRPCDiagnosticsPanel'
import WebSocketDiagnosticsPanel from './WebSocketDiagnosticsPanel'
import PreparationControls from './PreparationControls'
import TestExecutionRunState from './TestExecutionRunState'
import TestExecutionInfrastructure from './TestExecutionInfrastructure'
import ErrorDiagnostic from './ErrorDiagnostic'
import { buildExecutionPhaseModel } from './testExecutionPhaseModel'
import { buildExecutionStatusModel, describeGoalController } from './testExecutionStatusModel'
import DashboardWorkspace, {
  type DashboardWorkspaceCard,
  type DashboardWorkspaceDefaultCardInsertion,
  type DashboardWorkspaceProfile,
  type DashboardWorkspaceTabChangeSource,
} from './DashboardWorkspace'
import { buildWorkspaceContextTokens } from './dashboardWorkspaceModel'
import { useExecutionChartModel } from './useExecutionChartModel'
import { usePrometheusGraphs } from './usePrometheusGraphs'
import { useImportedDashboardGraphs } from './useImportedDashboardGraphs'
import { useExecutionScenarioPreviewModel } from './useExecutionScenarioPreviewModel'
import { useExecutionTestManifest } from './useExecutionTestManifest'
import './TestExecution.css'
import { useOptionalApi } from '../hooks/useApi'
import type { DashboardDefinition, DashboardDefinitionPanel } from '../hooks/api/useDashboardDefinitionsApi'
import LazyLoadBoundary from './LazyLoadBoundary'
import LoadingState from './ux/LoadingState'

// A run's saved outcome summary and the report composer appear only
// once a run has an archive or a report is being composed, so the live route loads them on use.
const RunOutcomeSummary = lazy(() => import('./RunOutcomeSummary'))
const ReportComposer = lazy(() => import('./ReportComposer'))
// Connection health and live tables are optional workspace panels: load them on use.
const TestExecutionConnectionHealth = lazy(() => import('./TestExecutionConnectionHealth'))
const LiveTablesPanel = lazy(() => import('./LiveTablesPanel'))
const MetricSlaLiveStatus = lazy(() => import('./MetricSlaLiveStatus'))
const RunMonitorTimeline = lazy(() => import('./RunMonitorTimeline').then(module => ({ default: module.RunMonitorTimeline })))
// The Inputs card brings the inputs panel, its data-source editors and the run
// inputs dialog; it loads when the card is shown.
const TestExecutionInputsCard = lazy(() => import('./TestExecutionInputsCard'))

function LazyTestExecutionInputsCard(props: { testId: string; status: string; canManage: boolean }) {
  return (
    <LazyLoadBoundary title="Run inputs could not be loaded.">
      <Suspense fallback={<LoadingState what="run inputs" inline />}>
        <TestExecutionInputsCard {...props} />
      </Suspense>
    </LazyLoadBoundary>
  )
}

const GROUP_COLORS = [
  'var(--chart-1)', 'var(--chart-2)', 'var(--chart-3)',
  'var(--chart-4)', 'var(--chart-5)', 'var(--chart-6)',
]

const EXECUTION_WORKSPACE_DEFAULT_PROFILE: DashboardWorkspaceProfile = {
  id: 'default',
  name: 'Advanced run details',
  activeTabId: 'overview',
  tabs: [
    { id: 'overview', label: 'Run state', cardIds: ['run-state'] },
    { id: 'diagnostics', label: 'Diagnostics', cardIds: ['runtime-graphs', 'connection-health', 'status-panels'] },
    { id: 'configuration', label: 'Configuration', cardIds: ['test-manifest', 'run-inputs'] },
    { id: 'infrastructure', label: 'Infrastructure', cardIds: ['infrastructure'] },
  ],
  unassignedCardIds: [],
}

// Saved profiles from before a card existed get it once, in its default place.
const EXECUTION_WORKSPACE_CARD_INSERTIONS: DashboardWorkspaceDefaultCardInsertion[] = [
  { key: 'apexload.execution.workspaceInsert.connectionHealth.v1', profileId: 'default', tabId: 'diagnostics', cardId: 'connection-health', afterCardId: 'runtime-graphs' },
  { key: 'apexload.execution.workspaceInsert.runInputs.v1', profileId: 'default', tabId: 'configuration', cardId: 'run-inputs', afterCardId: 'test-manifest' },
]

function formatRunStartTime(startedAt?: string) {
  if (!startedAt) return 'Not started'
  const date = new Date(startedAt)
  if (!Number.isFinite(date.getTime())) return 'Unknown start'
  return date.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
}

function sharedDashboardPanelCardId(definitionId: string, panelId: string) {
  return `shared-dashboard:${definitionId}:${panelId}`
}

export function buildProjectDashboardWorkspace(definitions: DashboardDefinition[], history: MetricsHistoryPoint[]) {
  const panelByCardId = new Map<string, DashboardDefinitionPanel>()
  const cards: DashboardWorkspaceCard[] = []
  const profiles: DashboardWorkspaceProfile[] = definitions.map(definition => ({
    id: definition.id,
    name: definition.name,
    activeTabId: definition.tabs[0]?.id || 'overview',
    tabs: definition.tabs.map(tab => ({
      id: tab.id,
      label: tab.title,
      cardIds: tab.panels.map(panel => {
        if (panel.card_id) return panel.card_id
        if (!panel.query) return ''
        const cardId = sharedDashboardPanelCardId(definition.id, panel.id)
        panelByCardId.set(cardId, panel)
        cards.push({
          id: cardId,
          title: panel.title,
          category: 'Project analytics',
          description: `${panel.query.metric} · ${panel.query.aggregation}`,
          defaultWidth: panel.w >= 16 ? 'full' : panel.w >= 8 ? 'half' : 'natural',
          render: () => <NativeAnalyticsPanel panel={panel} history={history} />,
        })
        return cardId
      }).filter(Boolean),
    })),
    unassignedCardIds: [],
  }))
  return { cards, profiles, panelByCardId }
}

// Remaining on the run's own clock: paused time is left out, since the engine makes it up.
function computeRunRemainingSeconds(test: TestSummary) {
  const durationSeconds = parseDurationToSeconds(test.duration)
  const activeSeconds = runActiveSeconds(test)
  if (durationSeconds <= 0 || activeSeconds === undefined) return 0
  return Math.max(durationSeconds - Math.floor(activeSeconds), 0)
}

interface Props {
  canManageTests?: boolean
  runReportEnabled?: boolean
  testId: string
  currentHash?: string
  history: MetricsHistoryPoint[]
  initialWorkspaceTabId?: string
  fromCommandCenter?: boolean
  focusTarget?: 'live-tables' | null
  onFocusTargetHandled?: () => void
  onBack: () => void
  onEditScript: (scriptId: string, projectId?: string) => void
  onOpenScenario?: (scenarioId: string, projectId?: string) => void
  onWorkspaceTabChange?: (tabId: TestWorkspaceTabID | undefined, options: { replace: boolean }) => void
  onSelectTest: (testId: string) => void
  onOpenCommandCenter?: (testId: string) => void
}

export default function TestExecution({
  canManageTests = false,
  runReportEnabled = false,
  testId,
  currentHash,
  history,
  initialWorkspaceTabId,
  fromCommandCenter = false,
  focusTarget = null,
  onFocusTargetHandled,
  onBack,
  onEditScript,
  onOpenScenario,
  onWorkspaceTabChange,
  onOpenCommandCenter,
}: Props) {
  const api = useOptionalApi()
  const [projectDashboardDefinitions, setProjectDashboardDefinitions] = useState<DashboardDefinition[]>([])
  const {
    test,
    setTest,
    error,
    archiveFinalizationTimedOut,
    archiveCheckPending,
    archiveCheckError,
    checkArchiveAgain,
  } = useExecutionTestPolling(testId)
  const [showTestNotes, setShowTestNotes] = useState(false)
  const [reportProfile, setReportProfile] = useState<ReportProfileId | null>(null)
  const [activeWorkspaceTab, setActiveWorkspaceTab] = useState<TestWorkspaceTabID>(() =>
    isTestWorkspaceTab(initialWorkspaceTabId ?? null) ? (initialWorkspaceTabId as TestWorkspaceTabID) : 'overview',
  )
  const liveTablesSectionRef = useRef<HTMLElement | null>(null)
  const railState = useWorkspaceCompanionRailState('apexload.testExecution')
  useEffect(() => {
    setActiveWorkspaceTab(isTestWorkspaceTab(initialWorkspaceTabId ?? null) ? (initialWorkspaceTabId as TestWorkspaceTabID) : 'overview')
  }, [initialWorkspaceTabId, testId])
  useEffect(() => {
    if (focusTarget !== 'live-tables' || !test) return
    const hasLiveTables = Boolean(test.data_pools?.some(binding => binding.access_mode === 'live'))
    if (!hasLiveTables) {
      onFocusTargetHandled?.()
      return
    }
    if (activeWorkspaceTab !== 'overview' && activeWorkspaceTab !== 'configuration') return
    const target = liveTablesSectionRef.current
    if (!target) return
    target.scrollIntoView?.({ block: 'start' })
    target.focus({ preventScroll: true })
    onFocusTargetHandled?.()
  }, [activeWorkspaceTab, focusTarget, onFocusTargetHandled, test])
  const handleWorkspaceActiveTabChange = useCallback((tabId: string, source: DashboardWorkspaceTabChangeSource) => {
    const resolved = isTestWorkspaceTab(tabId) ? tabId : undefined
    setActiveWorkspaceTab(resolved ?? 'overview')
    onWorkspaceTabChange?.(resolved, { replace: source === 'sync' })
  }, [onWorkspaceTabChange])
  const {
    expandedChart,
    onExpandedChartChange,
  } = useExecutionViewState()

  const {
    manifest,
    manifestError,
    manifestLoading,
    reloadManifest,
  } = useExecutionTestManifest(test)
  useExecutionScenarioPreviewModel(test, manifest, manifestLoading, manifestError, api?.getScript, api?.getTestGroupRuntimeSettings)
  const { localMetricsHistory, latestMetrics, liveRetention } = useExecutionMetricsStream(testId, test?.status)
  const metricSlaStatus = useMetricSlaLiveStatus(testId, test?.status)
  // The SLAs that judge this run: the frozen set, less any default that did not apply.
  const judgedMetricSlas = useMemo(() => judgedMetricSlasFor(metricSlaStatus), [metricSlaStatus])
  const metricSlaChartLines = useMemo(() => metricSlaRouteLatencyLines(judgedMetricSlas), [judgedMetricSlas])
  // Outside a project provider (embedded views, tests) nothing has opted in.
  const projectContext = useContext(ProjectContext)
  const clientRenderEvidence = Boolean(projectContext?.projects.find(project => project.id === test?.project_id)?.settings?.telemetry?.client_render_evidence)
  useClientRenderReporter(testId, clientRenderEvidence, latestMetrics)
  const archiveHookTest = !runReportEnabled || !isCompletedTestStatus(test?.status) ? test : null
  const {
    archiveResourceHistory,
  } = useExecutionArchiveResourceHistory(archiveHookTest)
  const {
    archiveSummaryHistory,
    archiveRouteLatencyTargetNames,
  } = useExecutionArchiveSummaryHistory(archiveHookTest)
  const {
    filteredData,
    timeRange,
    refAreaLeft,
    refAreaEnd,
    showRefArea,
    onTimeRangeChange,
    onChartMouseDown,
    onChartMouseMove,
    onZoom,
    onResetZoom,
  } = useExecutionChartModel({
    test,
    history,
    localMetricsHistory,
    archiveSummaryHistory,
    archiveResourceHistory,
  })
  const {
    prometheusGraphs,
    prometheusAvailable,
    prometheusLoading,
    prometheusError,
  } = usePrometheusGraphs(test, filteredData)
  const {
    importedDashboards,
    importedDashboardsAvailable,
    importedDashboardsLoading,
    importedDashboardsError,
  } = useImportedDashboardGraphs(test, filteredData, test?.project_id)
  useEffect(() => {
    const projectId = test?.project_id
    if (!projectId || !api) {
      setProjectDashboardDefinitions([])
      return
    }
    let cancelled = false
    void api.listDashboardDefinitions(projectId).then(response => {
      if (cancelled) return
      setProjectDashboardDefinitions(response.dashboards)
    }).catch(() => {
      if (!cancelled) setProjectDashboardDefinitions([])
    })
    return () => { cancelled = true }
  }, [api, test?.project_id])
  const {
    controlFeedback,
    showControlFeedback,
    onStart,
    onStop,
    onAbort,
    onPause,
    onResume,
  } = useExecutionActionBridge(testId, test, setTest, onOpenCommandCenter)
  const {
    showControls,
    onToggleControls,
    vuserTargets,
    onVuserTargetChange,
    vuserGroupActions,
    onVuserGroupActionChange,
    vuserRampEnabled,
    onVuserRampEnabledChange,
    vuserRampDuration,
    onVuserRampDurationChange,
    durationInput,
    onDurationInputChange,
    onScaleVUsers,
    onPauseAllVUsers,
    onAdjustDuration,
    liveControlPreview,
  } = useExecutionLiveControls(testId, test, showControlFeedback)
  // Legacy saved-layout migration still reads these values; this screen deliberately does not.
  void controlFeedback
  void showControls
  void onToggleControls
  void vuserTargets
  void onVuserTargetChange
  void vuserGroupActions
  void onVuserGroupActionChange
  void onVuserRampEnabledChange
  void onVuserRampDurationChange
  void durationInput
  void onDurationInputChange
  void onScaleVUsers
  void onAdjustDuration
  const {
    hasArchive,
    archiveReport,
    onDownloadArchive,
  } = useExecutionArchiveModel(archiveHookTest)
  // Every control that changes what the run is doing to the target environment
  // is confirmed first. The wrappers are applied here, above both the topbar and
  // the live-controls panel, so the two surfaces cannot drift apart. onStart is
  // wrapped only for the plain Start button; the capacity/shakeout override
  // flows are already an explicit confirmation of their own.
  const { pendingAction, pendingDetail, confirmRunAction, onConfirmRunAction, onCancelRunAction } = useRunActionConfirmation()
  const onConfirmStart = confirmRunAction('start', onStart)
  const onConfirmPause = confirmRunAction('pause', onPause, pauseDurationNote(test))
  const onConfirmResume = confirmRunAction('resume', onResume)
  const onConfirmStop = confirmRunAction('stop', onStop)
  const onConfirmAbort = confirmRunAction('abort', onAbort)

  const topbarActionHandlers = useRef({
    onAbort: onConfirmAbort,
    onBack: onOpenCommandCenter ? () => onOpenCommandCenter(testId) : onBack,
    onDownloadArchive,
    onPause: onConfirmPause,
    onResume: onConfirmResume,
    onStart: onConfirmStart,
    onStop: onConfirmStop,
    onPauseAllVUsers,
  })
  topbarActionHandlers.current = {
    onAbort: onConfirmAbort,
    onBack: onOpenCommandCenter ? () => onOpenCommandCenter(testId) : onBack,
    onDownloadArchive,
    onPause: onConfirmPause,
    onResume: onConfirmResume,
    onStart: onConfirmStart,
    onStop: onConfirmStop,
    onPauseAllVUsers,
  }

  const executionPhase = test ? buildExecutionPhaseModel(test, hasArchive) : null
  const executionStatus = test ? buildExecutionStatusModel(test) : null
  const isRunning = executionPhase?.isRunning ?? false
  // An ended run gets no further live window, so nothing still pending on the stream (the first stable minute) can form.
  const runFinished = test?.status === 'COMPLETE' || test?.status === 'FAILED' || test?.status === 'ABORTED'
  const isPaused = executionPhase?.isPaused ?? false
  const isStopping = executionPhase?.isStopping ?? false
  const showLiveControls = executionPhase?.showLiveControls ?? false
  const showAbortControl = executionPhase?.showAbortControl ?? false
  const showArchiveDownload = executionPhase?.showArchiveDownload ?? false
  const isMultiGroup = executionStatus?.isMultiGroup ?? false
  const hasActiveVUsers = (test?.groups || []).some((group) => {
    if (!test) return false
    const currentVUsers = test.live_metrics?.groups?.[group.name]?.vusers ?? group.vusers
    return currentVUsers > 0 || (test.vuser_ramps?.[group.name]?.target_vusers ?? 0) > 0
  })
  const rampInputMissing = vuserRampEnabled && !isValidDurationInput(vuserRampDuration)
  const executionStatusTone: TopbarMetaTone = isStopping
    ? 'danger'
    : isPaused
      ? 'warning'
      : isRunning || (test?.status === 'COMPLETE' && !test?.stopped_by_subject)
        ? 'success'
        : test?.status === 'FAILED' || test?.status === 'ABORTED'
          ? 'danger'
          : 'default'
  const livePreviewCurrentTotal = Number.isFinite(liveControlPreview?.currentTotal) ? liveControlPreview.currentTotal : undefined
  const livePreviewProjectedTotal = Number.isFinite(liveControlPreview?.projectedTotal) ? liveControlPreview.projectedTotal : undefined
  const currentVUsers = livePreviewCurrentTotal
    ?? test?.live_metrics?.active_vusers
    ?? (test?.groups || []).reduce((total, group) => total + (test?.live_metrics?.groups?.[group.name]?.vusers ?? group.vusers), 0)
  const targetVUsers = livePreviewProjectedTotal
    ?? (test?.groups || []).reduce((total, group) => total + (test?.vuser_ramps?.[group.name]?.target_vusers ?? group.vusers), 0)
    ?? test?.total_vusers
    ?? 0
  const remainingSeconds = Number.isFinite(liveControlPreview?.remainingSeconds)
    ? liveControlPreview.remainingSeconds
    : test ? computeRunRemainingSeconds(test) : 0
  void showAbortControl
  void showArchiveDownload
  void hasActiveVUsers
  void rampInputMissing
  void currentVUsers
  void targetVUsers
  const groupCount = (test?.groups || []).length

  const testTopbarContribution = useMemo<TopbarContribution | null>(() => test ? ({
    id: 'test-execution',
    priority: 90,
    title: 'Advanced run details',
    meta: [
      { id: 'status', label: test.status === 'COMPLETE' && test.stopped_by_subject ? 'Stopped by operator' : topbarRunStatusLabel(test.status), tone: executionStatusTone },
      { id: 'duration', label: test.termination_mode === 'iterations' ? 'Iteration completion' : test.duration || 'No duration', tone: 'default' },
      { id: 'groups', label: `${groupCount} ${groupCount === 1 ? 'group' : 'groups'}`, tone: isMultiGroup ? 'accent' : 'default' },
      { id: 'started', label: `Started ${formatRunStartTime(test.started_at || test.start_time)}`, tone: 'default', hidden: !showLiveControls },
      { id: 'remaining', label: test.termination_mode === 'iterations' ? `Iterations ${test.live_metrics?.completed_iterations ?? 0} / ${(test.groups || []).reduce((n,g) => n + g.vusers * (g.iterations || 0), 0)}` : `Remaining ${formatRunClock(remainingSeconds)}`, tone: remainingSeconds <= 60 ? 'warning' : 'default', hidden: !showLiveControls },
      { id: 'stopping', label: test.evacuation_quarantine ? (test.evacuation_quarantine.retries_exhausted ? 'Quarantined (intervention required)' : `Quarantined (${test.evacuation_quarantine.retry_count}/${test.evacuation_quarantine.max_retries} retries)`) : 'Stopping…', tone: 'danger', hidden: !isStopping },
    ],
    secondaryActions: [
      ...(fromCommandCenter && onOpenCommandCenter ? [{
        id: 'back',
        label: 'Back to Command Center',
        compactLabel: 'Back to Command Center',
        tone: 'secondary' as const,
        onClick: () => topbarActionHandlers.current.onBack(),
      }] : [
        {
          id: 'back',
          label: 'Back',
          compactLabel: 'Back',
          tone: 'secondary' as const,
          onClick: () => onBack(),
        },
        ...(onOpenCommandCenter ? [{
          id: 'open-command-center',
          label: 'Open Command Center',
          compactLabel: 'Command Center',
          tone: 'secondary' as const,
          onClick: () => onOpenCommandCenter(test.id),
        }] : []),
      ]),
      {
        id: 'test-notes',
        label: 'Run notes',
        compactLabel: 'Notes',
        tone: 'secondary',
        onClick: () => setShowTestNotes(true),
      },
    ],
    primaryActions: [],
  }) : null, [
    fromCommandCenter,
    onBack,
    onOpenCommandCenter,
    executionStatusTone,
    groupCount,
    isMultiGroup,
    isStopping,
    remainingSeconds,
    showLiveControls,
    test,
  ])

  const slaPoliciesByGroup = useMemo<TransactionSlaPolicyMap>(() => {
    const groups = manifest?.current_configuration?.groups?.length
      ? manifest.current_configuration.groups
      : test?.groups
    return Object.fromEntries(
      (groups ?? []).map(group => [group.name, group.resolved_transaction_sla ?? null]),
    )
  }, [manifest?.current_configuration?.groups, test?.groups])

  useTopbarContribution(testTopbarContribution)

  if (error) {
    return (
      <div className="execution">
      <OrchestrationReturn testId={testId} />
      <ObjectHistory key={testId} projectId={test?.project_id} resourceType="test" resourceId={testId} activity={test?.activity} />
        <div className="advanced-section-actions">
          {fromCommandCenter && onOpenCommandCenter ? (
            <button type="button" className="btn btn-secondary" onClick={() => onOpenCommandCenter(testId)}>Back to Command Center</button>
          ) : (
            <>
              <button type="button" className="btn btn-secondary" onClick={() => onBack()}>Back</button>
              {onOpenCommandCenter && (
                <button type="button" className="btn btn-secondary" onClick={() => onOpenCommandCenter(testId)}>Open Command Center</button>
              )}
            </>
          )}
        </div>
        <ErrorDiagnostic error={error} fallback="Unable to load test execution details" className="execution-error-diagnostic" />
      </div>
    )
  }

  if (!test) {
    return <div className="execution">
      <OrchestrationReturn testId={testId} /><p className="loading">Loading…</p></div>
  }

  const {
    metrics,
    goalStatus,
    transactions,
    groupMetrics,
    groupNames,
    isGoalOriented,
  } = executionStatus!

  const statusMetrics = latestMetrics
    ? {
        ...metrics,
        ...latestMetrics,
        telemetry_policy: latestMetrics.telemetry_policy ?? metrics?.telemetry_policy,
        telemetry_status: latestMetrics.telemetry_status ?? metrics?.telemetry_status,
        telemetry: {
          ...metrics?.telemetry,
          ...latestMetrics.telemetry,
        },
      }
    : metrics

  const livePolicySegments = statusMetrics?.telemetry?.policy_segments ?? test.telemetry_policy_segments
  const liveStageBudgets =
    statusMetrics?.telemetry?.stage_budgets ??
    statusMetrics?.telemetry_status?.stage_budgets ??
    statusMetrics?.telemetry_policy?.policy?.budgets
  const liveConditionLabels =
    statusMetrics?.telemetry?.interval_condition_labels ??
    statusMetrics?.telemetry_status?.condition_labels ??
    test.telemetry_health?.condition_labels
  const hasLiveTelemetrySegmentSummary = Boolean(
    (Array.isArray(livePolicySegments) && livePolicySegments.length > 0) ||
    (Array.isArray(liveStageBudgets) && liveStageBudgets.length > 0) ||
    (Array.isArray(liveConditionLabels) && liveConditionLabels.length > 0),
  )

  const summaryTransactions = statusMetrics?.transactions ? Object.values(statusMetrics.transactions) : transactions
  const transactionSlaRows = archiveReport?.transaction_response_time_sla_results
    ?? statusMetrics?.transaction_response_time_sla
    ?? []
  // Shown once the run's set is frozen (or its final results exist); the table itself loads on use.
  const metricSlaTable = hasMetricSlaStatus(metricSlaStatus) ? (
    <LazyLoadBoundary title="Metric SLAs could not be loaded.">
      <Suspense fallback={<LoadingState what="metric SLAs" inline />}>
        <MetricSlaLiveStatus
          slas={metricSlaStatus.slas}
          results={metricSlaStatus.results}
          provisional={metricSlaStatus.provisional}
          final={metricSlaStatus.final}
          ended={metricSlaStatus.ended}
          preparing={metricSlaStatus.preparing}
          unavailable={metricSlaStatus.unavailable}
          refreshFailed={Boolean(metricSlaStatus.error)}
        />
      </Suspense>
    </LazyLoadBoundary>
  ) : null

  const executionWorkspaceContext = {
    tokens: buildWorkspaceContextTokens(
      test.id,
      test.name,
      test.status,
      test.application_id,
      test.release_id,
      test.scenario_id,
      test.project_id,
      test.folder_id,
      test.scenario_mode,
      (test as TestSummary & { tags?: unknown }).tags,
      (test as TestSummary & { metadata?: unknown }).metadata,
      test.groups?.map(group => ({
        name: group.name,
        protocol: group.protocol,
        script_id: group.script_id,
        script_name: group.script_name,
      })),
    ),
  }

  const executionWorkspaceCards: DashboardWorkspaceCard[] = [
    {
      id: 'run-state',
      title: 'Run state',
      category: 'Investigation',
      description: 'Observed workload, group health, and telemetry freshness.',
      render: () => (
        <TestExecutionRunState
          test={test}
          groupMetrics={groupMetrics}
          remainingSeconds={remainingSeconds}
          onOpenCommandCenter={onOpenCommandCenter ? () => onOpenCommandCenter(test.id) : undefined}
          onOpenScenario={test.scenario_id && onOpenScenario ? () => onOpenScenario(test.scenario_id!, test.project_id) : undefined}
        />
      ),
    },
    {
      id: 'runtime-graphs',
      title: 'Diagnostics',
      category: 'Investigation',
      description: 'Live execution charts and telemetry signals.',
      render: () => (
        <TestExecutionCharts
          runId={testId}
          filteredData={filteredData}
          expandedChart={expandedChart}
          onExpandedChartChange={onExpandedChartChange}
          onChartMouseDown={onChartMouseDown}
          onChartMouseMove={onChartMouseMove}
          onZoom={onZoom}
          onResetZoom={onResetZoom}
          showRefArea={showRefArea}
          refAreaLeft={refAreaLeft}
          refAreaEnd={refAreaEnd}
          timeRange={timeRange}
          onTimeRangeChange={onTimeRangeChange}
          isMultiGroup={isMultiGroup}
          groupNames={groupNames}
          groupColors={GROUP_COLORS}
          showLoadImpact={false}
          loadImpactData={[]}
          loadImpactLoading={false}
          loadImpactError=""
          prometheusGraphs={prometheusGraphs}
          prometheusAvailable={prometheusAvailable}
          prometheusLoading={prometheusLoading}
          prometheusError={prometheusError}
          importedDashboards={importedDashboards}
          importedDashboardsAvailable={importedDashboardsAvailable}
          importedDashboardsLoading={importedDashboardsLoading}
          importedDashboardsError={importedDashboardsError}
          enableGraphGroupTabs={prometheusAvailable || importedDashboardsAvailable || Boolean((latestMetrics ?? test?.live_metrics)?.llm?.summary?.requests) || filteredData.some(point => point.llmOutputTokensPerSec !== undefined || point.llmTtftP95Ms !== undefined)}
          latestLatency={latestMetrics?.latency ?? test?.live_metrics?.latency}
          latestMetrics={latestMetrics ?? test?.live_metrics}
          slaPoliciesByGroup={slaPoliciesByGroup}
          metricSlaLines={metricSlaChartLines}
          routeLatencyTargetNames={archiveRouteLatencyTargetNames}
          terminalStatus={test?.status === 'FAILED' || test?.status === 'ABORTED' ? test.status : undefined}
          runFinished={runFinished}
          liveRetention={liveRetention}
        />
      ),
    },
    {
      id: 'connection-health',
      title: 'Connection health',
      category: 'Investigation',
      description: 'Latest-window connection reuse, new connections, TLS and DNS cost, and port pressure.',
      render: () => (
        <LazyLoadBoundary title="Connection health could not be loaded.">
          <Suspense fallback={<LoadingState what="connection health" />}>
            <TestExecutionConnectionHealth metrics={latestMetrics ?? test?.live_metrics} runFinished={runFinished} />
          </Suspense>
        </LazyLoadBoundary>
      ),
    },
    {
      id: 'status-panels',
      title: 'Telemetry and capacity',
      category: 'Investigation',
      description: 'Health signals, throughput tracking, and capacity evidence.',
      render: () => (
        <>
        <TestExecutionStatusPanels
          isGoalOriented={isGoalOriented}
          goalDescription={describeGoalController(goalStatus)}
          goalStatus={goalStatus}
          test={test}
          metrics={statusMetrics}
          isMultiGroup={isMultiGroup}
          groupMetrics={groupMetrics}
          groupColors={GROUP_COLORS}
          canChangeTelemetryPolicy={canManageTests}
        />
        <TransactionResponseTimeSLATable rows={transactionSlaRows} />
        {metricSlaTable}
        {hasLiveTelemetrySegmentSummary && (
          <div className="goal-status-card" data-testid="live-telemetry-segment-view" aria-label="Telemetry segment conditions">
            <div className="goal-status-header">
              <div>
                <h3 className="goal-status-title">Telemetry segment conditions</h3>
                <p className="goal-status-subtitle">Active in-run policy segments, current stage budgets, and interval condition labels.</p>
              </div>
            </div>
            <div className="goal-status-grid">
              {Array.isArray(livePolicySegments) && livePolicySegments.length > 0 && (
                <div className="goal-status-metric" data-testid="live-telemetry-policy-segments">
                  <span className="goal-status-label">Active policy segments</span>
                  <span className="goal-status-value">
                    {livePolicySegments
                      .map(seg => `Segment ${seg.sequence} (${seg.policy_id || seg.policy?.policy_id || seg.source})`)
                      .join(' · ')}
                  </span>
                </div>
              )}
              {Array.isArray(liveStageBudgets) && liveStageBudgets.length > 0 && (
                <div className="goal-status-metric" data-testid="live-telemetry-stage-budgets">
                  <span className="goal-status-label">Current stage budgets</span>
                  <span className="goal-status-value">
                    {liveStageBudgets
                      .map(b => `${b.stage}: ${b.enabled ? `<= ${b.limit_ms} ms` : 'disabled'}`)
                      .join(' · ')}
                  </span>
                </div>
              )}
              {Array.isArray(liveConditionLabels) && liveConditionLabels.length > 0 && (
                <div className="goal-status-metric" data-testid="live-telemetry-condition-labels">
                  <span className="goal-status-label">Interval condition labels</span>
                  <span className="goal-status-value">
                    {liveConditionLabels.map(label => (
                      <span key={label} data-condition-label={label} style={{ marginRight: 6 }}>
                        {label}
                      </span>
                    ))}
                  </span>
                </div>
              )}
            </div>
          </div>
        )}
        <GRPCDiagnosticsPanel transactions={summaryTransactions} />
        <WebSocketDiagnosticsPanel transactions={summaryTransactions} />
        </>
      ),
    },
    {
      id: 'test-manifest',
      title: 'Configuration changes',
      category: 'Evidence',
      description: 'Initial versus current configuration and runtime-change audit trail.',
      render: () => (
        <TestExecutionManifestCard
          manifest={manifest}
          error={manifestError}
          loading={manifestLoading}
          onReload={reloadManifest}
          onEditScript={onEditScript}
          onOpenScenario={onOpenScenario}
          compact
        />
      ),
    },
    {
      id: 'run-inputs',
      title: 'Inputs',
      category: 'Evidence',
      description: 'The data and parameter values each group runs with, and where each came from.',
      defaultWidth: 'full',
      render: () => <LazyTestExecutionInputsCard testId={testId} status={test.status} canManage={canManageTests} />,
    },
    {
      id: 'infrastructure',
      title: 'Infrastructure evidence',
      category: 'Evidence',
      description: 'Generator assignment and telemetry provenance.',
      render: () => (
        <TestExecutionInfrastructure
          manifest={manifest}
          manifestError={manifestError}
          manifestLoading={manifestLoading}
          test={test}
        />
      ),
    },
  ]

  const {
    cards: projectDashboardCards,
    profiles: projectDashboardProfiles,
    panelByCardId: sharedPanelByCardId,
  } = buildProjectDashboardWorkspace(projectDashboardDefinitions, filteredData)

  const allExecutionWorkspaceCards = [...executionWorkspaceCards, ...projectDashboardCards]

  const saveWorkspaceToProject = async (profile: DashboardWorkspaceProfile, mode: 'save' | 'import') => {
    const projectId = test?.project_id
    if (!projectId || !api) throw new Error('Project dashboard service is unavailable')
    const created = await api.createDashboardDefinition({
      project_id: projectId,
      name: mode === 'import' ? `${profile.name} (Imported)` : profile.name,
      description: 'Shared from the test execution workspace.',
      visibility: 'project',
      tabs: profile.tabs.map(tab => ({
        id: tab.id,
        title: tab.label,
        panels: tab.cardIds.map((cardId, index) => {
          const sharedPanel = sharedPanelByCardId.get(cardId)
          if (sharedPanel) {
            return { ...sharedPanel, id: `${tab.id}-${sharedPanel.id}`, y: index * 8 }
          }
          return {
            id: `${tab.id}-${cardId}`,
            title: allExecutionWorkspaceCards.find(card => card.id === cardId)?.title || cardId,
            card_id: cardId,
            kind: 'workspace_card',
            x: 0,
            y: index * 8,
            w: 24,
            h: 8,
          }
        }),
      })),
    })
    setProjectDashboardDefinitions(current => [...current.filter(item => item.id !== created.id), created])
  }

  return (
    <div className="execution">
      <OrchestrationReturn testId={testId} />
      <ExecutionPlanRunLink link={test.execution_plan} projectId={test.project_id} />
      {Boolean(test.monitor_warnings?.length) && <section className="tx-section" aria-label="Run monitoring warnings"><h3>Run monitoring warnings</h3><ul>{test.monitor_warnings?.map((warning, index) => <li key={index}>{warning}</li>)}</ul></section>}
      <PreparationControls canEdit={canManageTests} key={`preparation-${testId}`} testId={testId} projectId={test.project_id} status={test.status} />

      {pendingAction && (
        <ConfirmRunActionModal
          action={pendingAction}
          runName={test?.name}
          runRef={test?.ref_key}
          detail={pendingDetail}
          onConfirm={onConfirmRunAction}
          onCancel={onCancelRunAction}
        />
      )}

      {reportProfile && (
        <LazyLoadBoundary dialog title="The report composer could not be loaded." onDismiss={() => setReportProfile(null)}>
          <Suspense fallback={<LoadingState what="report composer" />}>
            <ReportComposer
              testId={testId}
              testName={test?.name ?? testId}
              profile={reportProfile}
              onClose={() => setReportProfile(null)}
            />
          </Suspense>
        </LazyLoadBoundary>
      )}

      {showTestNotes && (
        <TestNotesDialog
          testId={testId}
          testName={test?.name ?? testId}
          onClose={() => setShowTestNotes(false)}
        />
      )}

      {test.evacuation_quarantine && (
        <section className="execution-archive-retry" aria-label="Evacuation quarantine status" role="status">
          <div>
            <strong>{test.evacuation_quarantine.retries_exhausted ? 'Load generator quarantine requires administrator intervention' : 'Run held in stopping quarantine awaiting load generator fence proof'}</strong>
            <p>{test.evacuation_quarantine.original_cause || test.error || 'Load generator stop proof is still pending.'}</p>
            <p>
              Quarantined load generators: {test.evacuation_quarantine.quarantined_owners?.length ? test.evacuation_quarantine.quarantined_owners.join(', ') : 'Unresolved participant set'}
              {' · '}
              Cleanup retries: {test.evacuation_quarantine.retry_count} / {test.evacuation_quarantine.max_retries}
              {test.evacuation_quarantine.next_retry_at && Number.isFinite(new Date(test.evacuation_quarantine.next_retry_at).getTime())
                ? ` · Next retry at ${new Date(test.evacuation_quarantine.next_retry_at).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', second: '2-digit' })}`
                : ''}
              {test.evacuation_quarantine.required_intervention_action ? ` · Intervention: ${test.evacuation_quarantine.required_intervention_action}` : ''}
            </p>
          </div>
        </section>
      )}

      {archiveFinalizationTimedOut && !hasArchive && (
        <section className="execution-archive-retry" aria-label="Archive publication status" role="status">
          <div>
            <strong>Saved archive unavailable</strong>
            <p>This run has ended, but no saved archive is available. Publication progress is unknown. Check again or inspect retained details in this snapshot.</p>
            {archiveCheckError && <p className="execution-archive-retry-error" role="alert">{archiveCheckError}</p>}
          </div>
          <button
            className="btn btn-sm btn-secondary"
            type="button"
            onClick={() => { void checkArchiveAgain() }}
            disabled={archiveCheckPending}
          >
            {archiveCheckPending ? 'Checking…' : 'Check again'}
          </button>
        </section>
      )}

      {archiveReport && (
        <LazyLoadBoundary title="Run outcome summary could not be loaded.">
          <Suspense fallback={null}>
            <RunOutcomeSummary report={archiveReport} />
          </Suspense>
        </LazyLoadBoundary>
      )}
      <div className={`workspace-companion-layout${railState.collapsed ? ' right-rail-collapsed' : ''}`}>
        <div className="workspace-companion-main">
          <DashboardWorkspace
            key={testId}
            ariaLabel="Test execution workspace"
            storageKey="apexload.execution.workspaceProfiles.v1"
            activeStorageKey="apexload.execution.activeWorkspaceProfile.v1"
            cardLibraryStorageKey="apexload.execution.cardLibraryCollapsed.v1"
            defaultProfile={EXECUTION_WORKSPACE_DEFAULT_PROFILE}
            allowCustomization={false}
            defaultCardInsertions={EXECUTION_WORKSPACE_CARD_INSERTIONS}
            cards={allExecutionWorkspaceCards}
            projectProfiles={projectDashboardProfiles}
            onSaveToProject={canManageTests ? saveWorkspaceToProject : undefined}
            context={executionWorkspaceContext}
            initialActiveTabId={initialWorkspaceTabId}
            onActiveTabChange={handleWorkspaceActiveTabChange}
          />
          {/* The selected tab's own content leads; tab-relevant evidence follows cleanly inside that tab. */}
          {activeWorkspaceTab === 'overview' && (
            <>
              <TransactionResponseTimeSLATable rows={transactionSlaRows} />
              {metricSlaTable}
            </>
          )}
          {activeWorkspaceTab === 'diagnostics' && (
            <NativeProjectPanels testId={testId} key={`project-panels-${testId}`} definitions={projectDashboardDefinitions} history={filteredData} />
          )}
          {(activeWorkspaceTab === 'overview' || activeWorkspaceTab === 'configuration') && test.data_pools?.some(binding => binding.access_mode === 'live') && (
            <section id="live-tables" ref={liveTablesSectionRef} tabIndex={-1} aria-label="Live tables">
              <LazyLoadBoundary title="Live tables could not be loaded.">
                <Suspense fallback={<LoadingState what="live tables" />}>
                  <LiveTablesPanel key={`live-${testId}`} testId={testId} projectId={test.project_id} returnTo={currentHash} />
                </Suspense>
              </LazyLoadBoundary>
            </section>
          )}
          {activeWorkspaceTab === 'diagnostics' && (
            <>
              <LazyLoadBoundary title="Run monitor evidence could not be loaded.">
                <Suspense fallback={<LoadingState what="run monitor evidence" />}>
                  <RunMonitorTimeline key={`monitor-${testId}`} projectId={test.project_id} testId={testId} history={filteredData} metricSlas={judgedMetricSlas} />
                </Suspense>
              </LazyLoadBoundary>
              <JavaHTTPDiagnostics evidence={archiveReport ? javaHTTPActionsFromArchive(archiveReport.by_action) : test.live_metrics?.java_http} archived={!!archiveReport} />
              <MessagingProgressDiagnostics snapshot={test.live_metrics?.messaging_progress} />
              <MessagingDiagnostics series={Object.entries(test.live_metrics?.messaging || {}).map(([name, messaging]) => ({ name, messaging }))} />
            </>
          )}
          <RunAnnotations key={`annotations-${testId}`} testId={testId} startedAt={test.started_at} canEdit={canManageTests} />
          {activeWorkspaceTab === 'diagnostics' && canManageTests && api && test.project_id && <NativePanelAuthoring runId={testId} properties={[...new Set([...Object.keys(archiveReport?.by_property || {}), ...Object.keys(test.live_metrics?.properties || {})])].sort()} key={`panels-${testId}`} onSave={async definition => {
            const created = await api.createDashboardDefinition({ ...definition, project_id: test.project_id!, visibility: 'project' })
            setProjectDashboardDefinitions(current => [...current, created])
          }} />}
        </div>
        <WorkspaceCompanionRail
          storagePrefix="apexload.testExecution"
          ariaLabel="Run execution details and help"
          collapsed={railState.collapsed}
          onToggleCollapsed={railState.toggleCollapsed}
          detailsFocusTrigger={railState.detailsFocusTrigger}
          helpFocusTrigger={railState.helpFocusTrigger}
          currentHash={currentHash}
          defaultHelpTopic={getCommandCenterDefaultHelpTopic({
            variant: 'ops',
            activeTableTab: activeWorkspaceTab === 'diagnostics' ? 'errors' : activeWorkspaceTab === 'infrastructure' ? 'infrastructure' : 'groups',
            targetMode: 'vusers',
          })}
          detailsSlot={
            <div className="settings-companion-card">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Run summary</h3>
              </div>
              <dl className="settings-help-kv">
                <div><dt>Run</dt><dd>{test.name}</dd></div>
                <div><dt>Reference</dt><dd><code>{test.ref_key || test.id}</code></dd></div>
                <div><dt>Status</dt><dd>{topbarRunStatusLabel(test.status) || test.status}</dd></div>
                <div><dt>Planned VUsers</dt><dd>{test.total_vusers}</dd></div>
                <div><dt>Configured duration</dt><dd>{test.duration || '—'}</dd></div>
              </dl>
              <div className="workspace-details-actions">
                {onOpenCommandCenter && (
                  <a
                    className="btn btn-sm btn-primary"
                    href={preserveWorkspaceScopeHref(`#/command-center/${encodeURIComponent(test.id)}`, currentHash || '')}
                    onClick={event => {
                      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                      event.preventDefault()
                      onOpenCommandCenter(test.id)
                    }}
                  >
                    Open Command Center
                  </a>
                )}
                {test.scenario_id && (
                  <a
                    className="btn btn-sm btn-secondary"
                    href={preserveWorkspaceScopeHref(`#/tests?view=inspect&scenarioId=${encodeURIComponent(test.scenario_id)}`, currentHash || '')}
                  >
                    Inspect scenario
                  </a>
                )}
              </div>
            </div>
          }
        />
      </div>
    </div>
  )
}
