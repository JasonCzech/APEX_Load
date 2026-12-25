import SeriesChartExport from "./SeriesChartExport"
import { useLiveObservation } from '../hooks/useLiveObservation'
import { type LiveObservationState } from '../utils/liveObservation'
import { generatorResourceColumns } from './generatorResourceColumns'
import { filterAndSortRows } from './commandCenterTableSort'
import CommandCenterBrowserGroups from './CommandCenterBrowserGroups'
import CommandCenterDeviceOpeningNote from './CommandCenterDeviceOpeningNote'
import CommandCenterLiveTables from './CommandCenterLiveTables'
import ResourceSnapshotList from './ResourceSnapshotList'
import DialogLayer from './ux/DialogLayer'
import TabList from './ux/TabList'
import { dashboardZoom, placeAtPoint } from './ux/floatingPlacement'
import { handleTabKey } from './tabKeyboard'
import { createContext, Fragment, lazy, Suspense, useContext, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type HTMLAttributes, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from 'react'
import type { CommandCenterRouteTab, CommandCenterRouteView } from '../appRouting'
import { ProjectContext } from '../hooks/projectContext'

import PageViewToggle from './PageViewToggle'
import LazyLoadBoundary from './LazyLoadBoundary'
import { hasMetricSlaStatus, judgedMetricSlas, useMetricSlaLiveStatus, type MetricSlaLiveStatus as MetricSlaLiveStatusState } from './useMetricSlaLiveStatus'
import { metricSlaDeviceLines as deviceSlaLinesFor, metricSlaRouteLatencyLines, type MetricSlaChartLine, type MetricSlaDeviceChartLine } from './metricSlaChartLines'
import StatusBadge from './StatusBadge'
import CommandCenterOverview, { type CommandCenterOverviewProps } from './CommandCenterOverview'
import { useTestApi } from '../hooks/api/useTestApi'
import { ApiError } from '../hooks/apiClient'
import { useOptionalApi } from '../hooks/useApi'
import type { RcaAnalysisResponse } from '../types/rca'
import { normalizeRcaAssessment, rcaSummaryLine } from './rca/rcaModel'
import { rcaSummaryWithResponse } from './rca/useRootCauseSummary'
import { formatRunClock, parseDurationToSeconds } from '../utils/timeUtils'
import { runActiveSeconds } from './runReport/executionPresentation'
import { isCompletedTestStatus, isLiveTestStatus, isPendingTestStatus, resolveTestStatus } from '../utils/testStatusUtils'
import { useRunActionConfirmation } from './useRunActionConfirmation'
import type { BrowserReplaySnapshot, CapacityAdvisory, ImportedDashboardResult, IntervalSummaryRecord, LiveErrorEvidence, LiveMetrics, MetricsHistoryPoint, PrometheusGraph, ScriptShakeoutReport, TelemetryDiagnosticEntry, TestGroup, TestGroupRuntimeSettingsUpdateResult, TestNote, TestRunManifest, TestStatus, TestSummary, TransactionEvent, TransactionResponseTimeSLAResult, TxMetrics } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import TestExecutionCharts, { type GraphCursorState, type GraphGroupTabId, type UnderLoadDisplayMode } from './TestExecutionCharts'
import type { TransactionSlaPolicyMap } from './testExecutionChartModel'
import { executionChartMaxMinutesForSchedule, type ExecutionChartTimeRange, type ExecutionChartZoomAnchor } from './testExecutionChartZoomModel'
import { buildQueuedScenarioPreview } from './testExecutionScenarioModel'
import { computeStopAtLoadRemainingSeconds } from './testExecutionLiveControlModel'
import { mapArchiveSummarySamples } from './testExecutionArchiveChartModel'
import { JOURNEY_RATE_WINDOW, mapExecutionMetricToHistoryPoint, RECENT_AVERAGE_LABEL, RECENT_AVERAGE_WINDOW, recentGroupJourneyRates, recentMetricAverages, type RecentMetricAverages } from './testExecutionMetricsModel'
import { useExecutionArchiveSummaryHistory } from './useExecutionArchiveSummaryHistory'
import { useExecutionChartModel } from './useExecutionChartModel'
import { EXECUTION_STREAM_HISTORY_LIMIT, useExecutionMetricsStream } from './useExecutionMetricsStream'
import { refreshScopedLiveHistory } from './commandCenterScopedHistory'
import { usePrometheusGraphs } from './usePrometheusGraphs'
import { useImportedDashboardGraphs } from './useImportedDashboardGraphs'
import { EXECUTION_ARCHIVE_FINALIZATION_TIMEOUT_MS, EXECUTION_POLL_INTERVAL_MS } from './useExecutionTestPolling'
import { ARCHIVE_CHART_MAX_SAMPLES } from './archiveHistorySampling'
import { MAX_TRANSACTION_CHART_SERIES, omitTransactionChartSeries, transactionChartSeriesKey } from './transactionChartSeries'
import SnapshotBodyPreview from './SnapshotBodyPreview'
import SnapshotTextPreview from './SnapshotTextPreview'
import ConfirmRunActionModal from './ConfirmRunActionModal'
import { pauseDurationNote } from './runActionConfirmation'
import TestNotesDialog from './TestNotesDialog'
import RunInputsDialog from './RunInputsDialog'
import GroupRuntimeSettingsDialog from './GroupRuntimeSettingsDialog'
import RuntimeAdjustmentDialog from './RuntimeAdjustmentDialog'
import { CommandGroupActionsMenu, type GroupActionsMenuRequest, type GroupSettingsDialogKind } from './CommandGroupActionsMenu'
import RunEventStreamPanel from './RunEventStreamPanel'
import { goalCalibrationProgressLabel, latestGoalCalibrationProgress } from './goalCalibrationModel'
import {
  advanceRunEventStreamAccumulator,
  appendOptimisticRunChange,
  buildRunEventStream,
  createEmptyRunEventStreamAccumulator,
  type RunEventStreamAccumulator,
  type RunEventStreamSnapshot,
} from './runEventStreamModel'
import { queuedRunRevisionScope, useQueuedRunRevision } from './useQueuedRunRevision'
import { runtimeAdjustmentTargets } from './runtimeAdjustmentModel'
import type { ThresholdAlertEntry } from '../thresholdAlerts'
import { liveEvidenceCacheKey } from './commandCenterEvidenceModel'
import { listAllCommandCenterActiveRuns } from './commandCenterRunDiscovery'
import {
  buildGroupRunRows,
  buildTransactionRunRows,
  isBrowserGroup,
  transactionRowGroups,
  transactionTableSections,
  type CommandGroup,
  type GroupRunRow,
  type TransactionRunRow,
} from './commandCenterScenarioRows'
import { buildRunLoadPlan, observedVUsersSince, planAfterPauses, runLoadStatus } from './commandCenterLoadModel'
import LoadPlanChart from './LoadPlanChart'
import { LOAD_PLAN_COLORS } from './loadPlanSteps'
import type { CommandCenterPrototypeFixtures } from './commandCenterPrototypeFixtures'
import {
  formatSnapshotRequestLineAndHeaders,
  formatSnapshotResponseStatusAndHeaders,
} from '../utils/snapshotFormatUtils'
import { errorRateBasisLabel, errorRateLabel, groupRunCounts, liveCountsErrorPercent, livePopulation, liveRate, liveRunCounts, liveThroughputPopulation, throughputLabel, type ErrorRateBasis, type LivePopulation } from '../utils/liveErrorRate'
import { formatPercentValue } from '../utils/numberFormat'
import { timedCount } from '../utils/responseTime'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import './TestExecution.css'
import './CommandCenterPrototype.css'
import { MISSING_VALUE } from './runReport/reportPresentation'
import { formatGapToTarget, isOffTarget, profilePosition, throughputGapToTarget } from './goalThroughputModel'
import GoalTargetComparisonChart from './GoalTargetComparisonChart'
import GoalCalibrationBanner from './GoalCalibrationBanner'
import { goalHistoryIsPartial, hasGoalTarget, LIVE_GOAL_TOLERANCE_PCT } from './goalTargetComparisonModel'
import LoadingState from './ux/LoadingState'
import CommandCenterRightRail, { type CommandCenterRightRailTab } from './CommandCenterRightRail'
import { isDistinctChartZoomSpan, type ChartZoomSpanState } from './commandCenterRightRailState'
import {
  readStoredCommandCenterRightRailCollapsed,
  readStoredCommandCenterRightRailTab,
  writeStoredCommandCenterRightRailCollapsed,
  writeStoredCommandCenterRightRailTab,
} from './commandCenterRightRailState'
import { useClientRenderReporter } from './clientRenderReporter'

const TestExecutionScenarioEditor = lazy(() => import('./TestExecutionScenarioEditor'))
const MetricSlaLiveStatus = lazy(() => import('./MetricSlaLiveStatus'))
const CommandCenterLiveDiagnostics = lazy(() => import('./CommandCenterLiveDiagnostics'))

type VariantId = 'ops' | 'grafana'
type CommandTableTab = 'groups' | 'transactions' | 'errors' | 'infrastructure' | 'metric_slas' | 'diagnostics'
type SortDirection = 'asc' | 'desc'
type TargetTransitionMode = 'immediate' | 'gradual'
export type { GroupSettingsDialogKind }

export function historicalGroupSummaryQuery(groups: string[]) {
  return {
    sample_limit: ARCHIVE_CHART_MAX_SAMPLES,
    groups,
  }
}

interface CommandCenterPrototypeProps {
  testId?: string
  currentHash?: string
  /** Analysis view held in the route (`?view=`); absent is the operations view. */
  routeView?: CommandCenterRouteView
  onRouteViewChange?: (view: CommandCenterRouteView | undefined) => void
  routeTab?: CommandCenterRouteTab
  onRouteTabChange?: (tab: CommandCenterRouteTab | undefined) => void
  history?: MetricsHistoryPoint[]
  statusOverride?: string
  initialTest?: TestSummary
  applicationId?: string
  projectId?: string
  releaseId?: string
  scopeLabel?: string
  onSelectRun?: (id: string) => void
  canManageTests?: boolean
  /** Set once access is known and this role cannot control runs: controls are shown read-only with this reason. */
  runControlsReadOnlyReason?: string
  /** The live update stream; when it is down, live values may be stale. */
  liveStreamState?: 'connected' | 'connecting' | 'disconnected'
  onOpenOverview?: () => void
  runViewMemory?: Map<string, Map<string, unknown>>
  overviewActions?: Pick<CommandCenterOverviewProps, 'onNewTest' | 'newTestDisabledReason' | 'onBrowseScenarios' | 'releases' | 'onSelectRelease' | 'onOpenRepository'>
  // Live global SLA threshold breaches for this run (Settings → Thresholds),
  // rendered inside the Run event stream card and shelf Alerts popover.
  thresholdAlerts?: ThresholdAlertEntry[]
  onAcknowledgeThresholdAlert?: (key: string) => void
  telemetryDiagnostics?: TelemetryDiagnosticEntry[]
  onOpenExecution?: (testId: string, focusTarget?: 'live-tables') => void
  onEditScript?: (scriptId: string, projectId?: string) => void
  onOpenScenario?: (scenarioId: string, projectId?: string) => void
  onOpenArchive?: (testId: string) => void
  // onOpenRootCause opens the run's report at its root cause.
  onOpenRootCause?: (testId: string) => void
  onOpenResults?: () => void
  prototypeMode?: boolean
  active?: boolean
}

export interface ErrorPattern {
  id: string
  signature: string
  title: string
  group: string
  transaction: string
  count: number
  rate: number
  firstSeen: string
  firstSeenIso?: string
  latestSeen: string
  severity: 'warning' | 'danger'
  sample: string
  statusCode?: number
  actions: string[]
  affectedGroups: string[]
  evidenceUrl?: string
  evidenceCount?: number
  latestEvidenceId?: string
}

interface CommandCenterState {
  runStatus: TestStatus
  vuserTargets: Record<string, number>
  targetTransitionMode: TargetTransitionMode
  targetRampDuration: string
  selectedErrorId: string
  feedback: string
}

const DEFAULT_PROTOTYPE_FEEDBACK = 'Prototype controls are local-only. No live run will be changed.'
const DEFAULT_LIVE_FEEDBACK = 'Showing run observations from the controller.'
const DEFAULT_HISTORICAL_FEEDBACK = 'Historical snapshot. Live controls are unavailable for completed, failed, or aborted runs.'
const TEST_STATUSES: TestStatus[] = [
  'QUEUED',
  'RESERVED',
  'SCHEDULED',
  'PENDING',
  'SHAKEOUT',
  'SHAKEOUT_REVIEW',
  'INITIALIZING',
  'RUNNING',
  'STOPPING',
  'COMPLETE',
  'FAILED',
  'ABORTED',
  'PAUSED',
]

function isCommandCenterDiscoverableStatus(status?: string): boolean {
  return isLiveTestStatus(status) || isPendingTestStatus(status) || status === 'SHAKEOUT' || status === 'SHAKEOUT_REVIEW' || status === 'PAUSED'
}

const VARIANT_OPTIONS: Array<{ value: VariantId; label: string }> = [
  { value: 'ops', label: 'OPS View' },
  { value: 'grafana', label: 'Graph Wall' },
]

const UNDER_LOAD_DISPLAY_OPTIONS: Array<{ value: UnderLoadDisplayMode; label: string }> = [
  { value: 'graphs', label: 'Graphs' },
  { value: 'heatmap', label: 'Heatmap' },
]

const COMMAND_GROUP_COLORS = [
  'var(--chart-1)',
  'var(--chart-2)',
  'var(--chart-3)',
  'var(--chart-4)',
  'var(--chart-5)',
  'var(--chart-6)',
] as const

const EMPTY_COMMAND_CENTER_TEST: TestSummary = {
  id: 'command-center-empty',
  ref_key: 'No run selected',
  name: 'No active run selected',
  status: 'INITIALIZING',
  groups: [],
  total_vusers: 0,
  duration: '0m',
  created_at: '',
}

function formatNumber(value: number, digits = 0) {
  return Number.isFinite(value)
    ? value.toLocaleString(undefined, { maximumFractionDigits: digits, minimumFractionDigits: digits })
    : '0'
}

function formatPercent(value: number) {
  return formatPercentValue(value)
}


function metricTone(value: number, warning: number, danger: number) {
  if (value >= danger) return 'danger'
  if (value >= warning) return 'warning'
  return 'healthy'
}

function coerceTestStatus(status: string | undefined, fallback: TestStatus = 'RUNNING'): TestStatus {
  const normalized = String(status || fallback).toUpperCase()
  return TEST_STATUSES.includes(normalized as TestStatus) ? normalized as TestStatus : fallback
}

function formatTimeValue(value?: string) {
  if (!value) return MISSING_VALUE
  const parsed = Date.parse(value)
  return Number.isNaN(parsed) ? value : new Date(parsed).toLocaleTimeString()
}

function computeRemainingSeconds(test: TestSummary, status: TestStatus, nowMs = Date.now()) {
  if (status === 'STOPPING' || status === 'ABORTED' || status === 'COMPLETE' || status === 'FAILED') {
    return 0
  }
  const stopAtRemainingSeconds = computeStopAtLoadRemainingSeconds({ ...test, status }, nowMs)
  const durationSeconds = parseDurationToSeconds(test.duration)
  if (durationSeconds <= 0) return stopAtRemainingSeconds ?? 0
  // Paused time does not count: the engine makes it up after a resume,
  // unless an outer wall-clock stop_at cutoff bounds the run sooner.
  const elapsedSeconds = runActiveSeconds(test, nowMs)
  const durationRemaining = elapsedSeconds === undefined
    ? durationSeconds
    : Math.max(durationSeconds - Math.floor(elapsedSeconds), 0)
  return stopAtRemainingSeconds === undefined
    ? durationRemaining
    : Math.min(durationRemaining, stopAtRemainingSeconds)
}

function isHistoricalRunStatus(status: TestStatus | string | undefined) {
  return status === 'COMPLETE' || status === 'FAILED' || status === 'ABORTED'
}

// The group settings dialogs open from a context-menu item that unmounts when
// the dialog opens; focus returns to that group's row action button instead.
function groupActionsSelector(groupName: string) {
  // Escape for a double-quoted CSS attribute value (CSS.escape is not in every runtime).
  const label = `${groupName} group actions`.replace(/["\\]/g, match => `\\${match}`)
  return `button.command-group-name[aria-label="${label}"]`
}

// Error rates on this page are run-to-date whenever the controller reports
// run counters; a one-second window misreports a failing run as 0.00%.
function wholeTestErrorPercent(metrics: LiveMetrics | undefined, groups: CommandGroup[], population: LivePopulation) {
  const counts = liveRunCounts(metrics, population)
  if (counts) return liveCountsErrorPercent(counts)
  return liveCountsErrorPercent({ attempts: groups.reduce((sum, group) => sum + group.attempts, 0), errors: groups.reduce((sum, group) => sum + group.errors, 0) })
}

function highestGroupErrorRate(groups: CommandGroup[]) {
  if (groups.length <= 1) return undefined
  const highest = groups.reduce((current, group) => {
    if (group.errors <= 0 || group.attempts <= 0) return current
    const errorPct = Math.min(100, group.errors / group.attempts * 100)
    if (current && errorPct === current.errorPct) return { ...current, names: [...current.names, group.name] }
    return !current || errorPct > current.errorPct
      ? { names: [group.name], errorPct }
      : current
  }, undefined as { names: string[]; errorPct: number } | undefined)
  return highest ? {
    name: `${highest.names.join(', ')}${highest.names.length > 1 ? ' (tied)' : ''}`,
    errorPct: highest.errorPct,
  } : undefined
}

function isGoalOrientedRun(test: TestSummary) {
  return test.scenario_mode === 'goal_oriented'
}

// The goal controller's VUser guardrail bounds the whole run, not each group.
function runVuserGuardrail(group: CommandGroup | undefined): string | undefined {
  if (!group || (group.minVusers === undefined && group.maxVusers === undefined)) return undefined
  return `The goal controller keeps the whole run between ${group.minVusers ?? 0} and ${group.maxVusers ?? 'unlimited'} VUsers.`
}

// As the engine judges a goal run: how far its throughput is from target in
// either direction (positive under, negative over), and whether that is 5% or
// more off target.
function goalThroughputGap(rate: number, target: number | undefined): Pick<CommandGroup, 'throughputGapPct' | 'throughputTargetMissed'> {
  const gap = throughputGapToTarget(rate, target)
  return { throughputGapPct: gap, throughputTargetMissed: isOffTarget(gap) }
}

function finitePositive(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0
}

function stagedTargetTps(group: TestGroup): number {
  return (group.stages || []).reduce((maxTarget, stage) => Math.max(maxTarget, finitePositive(stage.target_tps)), 0)
}

// As the engine shares a goal: among the load groups, by VUsers; observer
// canaries are pinned and carry none of it.
function defaultGoalTargets(test: TestSummary): Record<string, number> {
  const groups = (test.groups || []).filter(group => group.role !== 'observer')
  const aggregateTarget = finitePositive(test.goal_config?.target_average_tps)
  if (groups.length === 0 || aggregateTarget <= 0) return {}

  const totalVusers = groups.reduce((sum, group) => sum + Math.max(0, group.vusers || 0), 0)
  return groups.reduce((targets, group) => {
    targets[group.name] = totalVusers > 0
      ? aggregateTarget * Math.max(0, group.vusers || 0) / totalVusers
      : aggregateTarget / groups.length
    return targets
  }, {} as Record<string, number>)
}

// An applied target change is in force at once; until the next live sample
// arrives with it, carry it into the current sample so the page (which reads
// targets from the live sample first) does not show the old one.
function withLiveGoalTargets(test: TestSummary, applied: Record<string, number>): TestSummary {
  const live = test.live_metrics
  if (!live?.groups || Object.keys(applied).length === 0) return test
  const groups = { ...live.groups }
  for (const [name, target] of Object.entries(applied)) {
    if (groups[name]) groups[name] = { ...groups[name], target_tps: target }
  }
  const total = Object.values(groups).reduce((sum, group) => sum + (group?.target_tps ?? 0), 0)
  return { ...test, live_metrics: { ...live, groups, ...(total > 0 ? { target_tps: total } : {}) } }
}

// A traffic profile's points are offsets from the start of load, which
// follows the resource pre-baseline (5 min when on) and any start delay.
const RESOURCE_PRE_BASELINE_SECONDS = 300

function profileElapsedSeconds(test: TestSummary): number | undefined {
  const active = runActiveSeconds(test)
  if (active === undefined) return undefined
  return active - (test.resource_baseline ? RESOURCE_PRE_BASELINE_SECONDS : 0) - parseDurationToSeconds(test.start_delay)
}

function groupProfilePosition(test: TestSummary, groupName: string) {
  if (test.traffic_profile?.runtime_target !== 'tps') return undefined
  return profilePosition(test.traffic_profile.mappings.find(mapping => mapping.group_name === groupName)?.points, profileElapsedSeconds(test))
}

// The live sample carries the target the engine is holding the group to now,
// so it leads: a traffic profile moves its targets during the run, and the
// run's stored targets only reflect what the page loaded with. A live target
// of zero is not sent, so a traffic-profile group falls back to its profile's
// current point (which may be zero) before the stored target.
function buildGoalTargetMap(test: TestSummary): Record<string, number> {
  const defaults = defaultGoalTargets(test)
  return (test.groups || []).reduce((targets, group) => {
    const stored = finitePositive(test.goal_targets?.[group.name]?.target_tps)
    const staged = stagedTargetTps(group)
    const live = finitePositive(test.live_metrics?.groups?.[group.name]?.target_tps)
    const profiled = groupProfilePosition(test, group.name)?.target
    targets[group.name] = live || (profiled !== undefined ? profiled : stored || staged || defaults[group.name] || 0)
    return targets
  }, {} as Record<string, number>)
}

function buildCanonicalTargets(test: TestSummary): Record<string, number> {
  if (isGoalOrientedRun(test)) {
    return buildGoalTargetMap(test)
  }
  return (test.groups || []).reduce((targets, group) => {
    targets[group.name] = test.vuser_ramps?.[group.name]?.target_vusers ?? group.vusers
    return targets
  }, {} as Record<string, number>)
}

function suggestedGroupVusers(test: TestSummary, groupName: string, currentVusers: number): number | undefined {
  const status = test.live_metrics?.goal_status
  const suggestedTotal = finitePositive(status?.suggested_total_vusers)
  if (!suggestedTotal) return undefined
  const currentTotal = finitePositive(status?.current_total_vusers) || (test.groups || []).reduce((sum, group) => {
    const metrics = test.live_metrics?.groups?.[group.name]
    return sum + (metrics?.vusers ?? group.vusers ?? 0)
  }, 0)
  if (currentTotal <= 0) return undefined
  return Math.round(suggestedTotal * currentVusers / currentTotal)
}

// How the page counts its live figures: the population its error rates
// count and the one its throughput counts (goal targets are in TPS, so a
// goal-oriented run's throughput stays TPS), the basis of its error rates,
// the window its rates cover and the history they are averaged from. Every
// view labels its figures from this.
interface CommandMetricBasis {
  population: LivePopulation
  throughputPopulation: LivePopulation
  errorBasis?: ErrorRateBasis
  /** RECENT_AVERAGE_LABEL when the history has samples to average, else "last sample". */
  rateWindow: string
  history: ReadonlyArray<MetricsHistoryPoint>
}

const CommandMetricBasisContext = createContext<CommandMetricBasis>({ population: 'transactions', throughputPopulation: 'transactions', rateWindow: 'last sample', history: [] })

/** "Requests/s (10 s avg)" or "TPS (last sample)". */
function rateHeader(basis: CommandMetricBasis) {
  return `${throughputLabel(basis.throughputPopulation)} (${basis.rateWindow})`
}

/** "Request error rate (run to date)" or "Transaction error rate (last sample)". */
function errorRateHeader(basis: CommandMetricBasis) {
  return `${errorRateLabel(basis.population)} (${errorRateBasisLabel(basis.errorBasis)})`
}

/** "averaged over the last 10 s" or "the last sample's". */
function rateWindowPhrase(basis: CommandMetricBasis) {
  return basis.rateWindow === RECENT_AVERAGE_LABEL ? `averaged over the last ${RECENT_AVERAGE_WINDOW}` : 'the last sample\'s'
}

function lowerFirst(value: string) {
  return value.charAt(0).toLowerCase() + value.slice(1)
}

function buildLiveGroups(test: TestSummary, targetDrafts: Record<string, number>, population: LivePopulation, throughputPopulation: LivePopulation, recent: RecentMetricAverages, journeys: Record<string, number>): CommandGroup[] {
  const targetMode = isGoalOrientedRun(test) ? 'tps' : 'vusers'
  const goalTargets = targetMode === 'tps' ? buildGoalTargetMap(test) : {}
  return (test.groups || []).map((group, index) => {
    const metrics = test.live_metrics?.groups?.[group.name]
    const aggregateFallback = !metrics && test.groups.length === 1 ? test.live_metrics : undefined
    const counts = metrics ? groupRunCounts(metrics, population) : liveRunCounts(aggregateFallback, population)
    // The same samples as the run's average: the group's own, or a single
    // group's whole-run figures when it reports none of its own.
    const averaged = metrics ? recent.groups?.[group.name] : aggregateFallback ? { tps: recent.tps, requestRate: recent.requestRate } : undefined
    const averagedRate = throughputPopulation === 'requests' ? averaged?.requestRate : averaged?.tps
    // Once the page is averaging (its rates read "10 s avg"), a goal group is
    // shown as the engine judges it: its goal window's TPS, the targets in
    // force over that window, and the gap between them — the figures the
    // run's over/under warnings are raised on.
    const engineGoal = targetMode === 'tps' && averagedRate !== undefined && metrics?.goal_gap_pct !== undefined
      ? { rate: metrics.goal_window_tps ?? 0, gap: metrics.goal_gap_pct, target: metrics.goal_window_target_tps }
      : undefined
    const rate = engineGoal?.rate ?? averagedRate ?? liveRate(metrics ?? aggregateFallback, throughputPopulation) ?? 0
    const activeVuserRamp = test.vuser_ramps?.[group.name]
    const liveTargetVusers = activeVuserRamp?.target_vusers ?? group.vusers
    const liveTarget = targetMode === 'tps' ? goalTargets[group.name] : liveTargetVusers
    const target = targetDrafts[group.name] ?? liveTarget
    const current = metrics?.vusers ?? aggregateFallback?.active_vusers ?? 0
    const targetTps = targetMode === 'tps' ? target : metrics?.target_tps ?? aggregateFallback?.target_tps
    return {
      key: group.name,
      name: group.name,
      scriptId: group.script_id,
      protocol: group.protocol || 'unknown',
      role: group.role,
      current,
      target,
      targetVusers: liveTargetVusers,
      targetMode,
      targetTps,
      committedTargetTps: targetMode === 'tps' ? liveTarget : undefined,
      goalWindowTargetTps: engineGoal?.target,
      // A goal run's rate is TPS over the page's window; measure its gap to
      // the committed target over the same window.
      ...(targetMode === 'tps' ? (engineGoal ? { throughputGapPct: engineGoal.gap, throughputTargetMissed: isOffTarget(engineGoal.gap) } : goalThroughputGap(rate, liveTarget)) : {
        throughputGapPct: metrics?.throughput_gap_pct ?? aggregateFallback?.throughput_gap_pct,
        throughputTargetMissed: metrics?.throughput_target_missed ?? aggregateFallback?.throughput_target_missed,
      }),
      suggestedVusers: targetMode === 'tps' ? suggestedGroupVusers(test, group.name, current) : undefined,
      profile: targetMode === 'tps' ? groupProfilePosition(test, group.name) : undefined,
      minVusers: test.live_metrics?.goal_status?.min_vusers ?? test.goal_config?.min_vusers,
      maxVusers: test.live_metrics?.goal_status?.max_vusers ?? test.goal_config?.max_vusers,
      activeVuserRamp,
      tps: metrics?.tps ?? aggregateFallback?.tps ?? 0,
      rate,
      requestRate: averaged?.requestRate ?? (metrics ?? aggregateFallback)?.request_rate,
      journeysPerMin: journeys[group.name],
      art: metrics?.avg_response_ms ?? aggregateFallback?.avg_response_ms ?? 0,
      errorPct: counts ? liveCountsErrorPercent(counts) : 0,
      p95: metrics?.p95_ms ?? aggregateFallback?.p95_ms,
      p99: metrics?.p99_ms ?? aggregateFallback?.p99_ms ?? 0,
      attempts: counts?.attempts ?? 0,
      errors: counts?.errors ?? 0,
      color: COMMAND_GROUP_COLORS[index % COMMAND_GROUP_COLORS.length],
    }
  })
}

function buildLiveErrorPatterns(metrics?: LiveMetrics): ErrorPattern[] {
  const patterns = metrics?.error_patterns || []
  const totalErrors = patterns.reduce((sum, pattern) => sum + (pattern.count || 0), 0)
  return patterns.map((pattern, index) => {
    // One rate per signature everywhere on this page: its share of all errors.
    const rate = pattern.share_of_errors_pct ?? (totalErrors > 0 ? pattern.count / totalErrors * 100 : 0)
    const group = pattern.affected_groups?.join(', ') || 'Multiple groups'
    // Fall back to the pattern's identifying evidence when the backend supplied
    // no signature, and to the index when there is no evidence either. The
    // joined string is never empty, so it can't chain into a `||` fallback.
    const evidenceParts = [
      pattern.snapshot_url || '',
      pattern.status_code == null ? '' : String(pattern.status_code),
      pattern.first_seen || '',
      pattern.actions?.[0] || '',
    ]
    const signatureId = pattern.signature
      || (evidenceParts.some(Boolean) ? evidenceParts.join('\u001f') : `pattern-${index}`)
    return {
      id: `live-${signatureId}`,
      signature: pattern.signature,
      // Titled by a real example ("expected status 200, got 503"); the
      // normalized signature only groups the failures.
      title: pattern.sample?.trim() || pattern.signature || `Error pattern ${index + 1}`,
      group,
      transaction: pattern.actions?.[0] || pattern.snapshot_url || 'Transaction evidence',
      count: pattern.count,
      rate,
      firstSeen: formatTimeValue(pattern.first_seen),
      firstSeenIso: pattern.first_seen,
      latestSeen: formatTimeValue(pattern.latest_seen),
      severity: rate >= 50 || pattern.status_code && pattern.status_code >= 500 ? 'danger' : 'warning',
      sample: pattern.sample || 'No sample captured yet.',
      statusCode: pattern.status_code,
      actions: pattern.actions || [],
      affectedGroups: pattern.affected_groups || [],
      evidenceUrl: pattern.evidence_url,
      evidenceCount: pattern.evidence_count,
      latestEvidenceId: pattern.latest_evidence_id,
    }
  })
}

// The signature an error is grouped by, when it says something its title does not.
function errorPatternGrouping(pattern: ErrorPattern) {
  const signature = pattern.signature?.trim()
  return signature && signature !== pattern.title ? signature : ''
}

// The line under an error's title: the signature it is grouped by, otherwise its sample.
function errorPatternSubtext(pattern: ErrorPattern) {
  const grouping = errorPatternGrouping(pattern)
  if (grouping) return `Grouped as ${grouping}`
  const sample = pattern.sample.trim()
  return sample !== pattern.title ? sample : ''
}

function buildGroupsWithTargets(prototypeGroups: CommandGroup[], targets: Record<string, number>) {
  return prototypeGroups.map(group => {
    const target = targets[group.name] ?? group.target
    return { ...group, target, targetVusers: target }
  })
}

// Keep the expiry timer inside this small inline badge rather than re-rendering
// every graph in Command Center when the network stops providing new samples.
function CommandShelfObservationBadge({
  test,
  onStateChange,
}: {
  test: TestSummary
  onStateChange?: (state: LiveObservationState) => void
}) {
  const state = useLiveObservation(test.status, test.live_metrics)
  const prevStateRef = useRef<LiveObservationState>(state)
  useEffect(() => {
    if (prevStateRef.current !== state) {
      prevStateRef.current = state
      onStateChange?.(state)
    }
  }, [onStateChange, state])
  if (state === 'current') return null
  return (
    <span
      className={`command-shelf-status-pill ${state === 'stale' ? 'warning' : 'info'}`}
      role="status"
      aria-label="Load observation status"
      title={
        state === 'historical'
          ? 'Run ended. Values describe the last available sample.'
          : state === 'stale'
            ? 'Telemetry is stale or incomplete. Values are the last observations.'
            : 'Awaiting telemetry. No current load observation is available.'
      }
    >
      {state === 'historical' ? 'Last sample' : state === 'stale' ? 'Telemetry stale' : 'Awaiting telemetry'}
      {state === 'stale' && <span className="sr-only"> — Values below are the last observations; current load and recovery are unconfirmed.</span>}
    </span>
  )
}

export default function CommandCenterPrototype({
  testId: testIdProp,
  currentHash: currentHashProp,
  routeView,
  onRouteViewChange,
  routeTab,
  onRouteTabChange,
  history = [],
  statusOverride,
  initialTest,
  applicationId,
  projectId,
  releaseId,
  scopeLabel = 'Current workspace',
  onSelectRun,
  canManageTests = false,
  runControlsReadOnlyReason,
  liveStreamState = 'connected',
  onOpenOverview,
  runViewMemory,
  overviewActions,
  thresholdAlerts = [],
  onAcknowledgeThresholdAlert,
  telemetryDiagnostics = [],
  onOpenExecution,
  onEditScript,
  onOpenScenario,
  onOpenArchive,
  onOpenRootCause,
  onOpenResults,
  prototypeMode = false,
  active = true,
}: CommandCenterPrototypeProps = {}) {
  const api = useTestApi()
  const pageRef = useRef<HTMLDivElement>(null)
  const wasActive = useRef(active)
  useEffect(() => {
    if (active && !wasActive.current) pageRef.current?.querySelector<HTMLButtonElement>('[data-command-details]')?.focus()
    wasActive.current = active
  }, [active])
  // When the Command Center is opened without an explicit run on the route
  // (e.g. via the sidebar nav rather than from a run chip), we discover the
  // live runs in scope for explicit selection. Standalone legacy callers can
  // still auto-select a single run when no routing callback is provided.
  const discoveryScopeKey = projectId ? `${projectId}\u001f${applicationId || ''}\u001f${releaseId || ''}` : ''
  const [autoSelection, setAutoSelection] = useState<{ scopeKey: string; testId: string } | null>(null)
  const autoSelectedTestId = autoSelection?.scopeKey === discoveryScopeKey ? autoSelection.testId : null
  const setAutoSelectedTestId = useCallback((nextTestID: string | null) => {
    setAutoSelection(nextTestID && discoveryScopeKey ? { scopeKey: discoveryScopeKey, testId: nextTestID } : null)
  }, [discoveryScopeKey])
  const [runDiscoveryState, setRunDiscoveryState] = useState<{
    scopeKey: string
    runs: TestSummary[]
    discovering: boolean
    error?: string
    updatedAt?: number
  }>({ scopeKey: '', runs: [], discovering: false })
  const [discoveryRetry, setDiscoveryRetry] = useState(0)
  const liveRunOptions = runDiscoveryState.scopeKey === discoveryScopeKey ? runDiscoveryState.runs : []
  const discoveringRuns = Boolean(discoveryScopeKey) && (runDiscoveryState.scopeKey !== discoveryScopeKey || runDiscoveryState.discovering)
  const discoveryError = runDiscoveryState.scopeKey === discoveryScopeKey ? runDiscoveryState.error || '' : ''
  const discoveryUpdatedAt = runDiscoveryState.scopeKey === discoveryScopeKey ? runDiscoveryState.updatedAt : undefined
  const discoveryGenerationRef = useRef(0)
  const testId = testIdProp || autoSelectedTestId || undefined
  useEffect(() => {
    const page = pageRef.current
    const scroller = page?.closest<HTMLElement>('.main-content')
    const header = scroller?.querySelector<HTMLElement>('.main-topbar')
    if (!page || !header || typeof ResizeObserver === 'undefined') return
    const shelf = page.querySelector<HTMLElement>('.command-control-shelf')
    const update = () => {
      page.style.setProperty('--command-header-offset', `${header.offsetHeight}px`)
      page.style.setProperty('--command-shelf-height', `${page.querySelector<HTMLElement>('.command-control-shelf')?.offsetHeight || 0}px`)
      page.style.setProperty('--command-scroll-inset', scroller ? getComputedStyle(scroller).paddingTop : '0px')
    }
    update()
    const observer = new ResizeObserver(update)
    observer.observe(header)
    observer.observe(page)
    if (shelf) observer.observe(shelf)
    return () => observer.disconnect()
  }, [active, testId])
  // Retain a bounded set of per-run drafts and table preferences while switching
  // within this workspace. Scope changes cannot reuse another project's draft.
  const [localRunMemories] = useState(() => new Map<string, Map<string, unknown>>())
  const runMemories = runViewMemory || localRunMemories
  const viewMemory = useMemo(() => {
    const key = `${discoveryScopeKey}\u001f${testId || ''}`
    const values = runMemories.get(key) || new Map<string, unknown>()
    runMemories.delete(key)
    runMemories.set(key, values)
    if (runMemories.size > 20) runMemories.delete(runMemories.keys().next().value!)
    return { testId, values }
  }, [discoveryScopeKey, runMemories, testId])
  const currentRunRef = useRef(testId)
  currentRunRef.current = testId
  const [variant, setVariant] = useState<VariantId>(routeView === 'wall' ? 'grafana' : 'ops')
  // Follow the route (Back/Forward, a pasted link) when it names another view.
  // While kept mounted behind a run's details page the route is not ours.
  // Only a change of the route's view is applied: coming back from a run's
  // details page (same route view) keeps the cockpit exactly as it was.
  const appliedRouteViewRef = useRef(routeView)
  const wasActiveRef = useRef(active)
  useEffect(() => {
    const reactivated = active && !wasActiveRef.current
    wasActiveRef.current = active
    if (!active || routeView === appliedRouteViewRef.current) return
    // Coming back through a link without a view ("Back to Command Center")
    // keeps the cockpit as it was left and restores its view in the address.
    if (reactivated && routeView === undefined) {
      if (testIdProp) onRouteViewChange?.(appliedRouteViewRef.current)
      return
    }
    appliedRouteViewRef.current = routeView
    setVariant(routeView === 'wall' ? 'grafana' : 'ops')
  }, [active, onRouteViewChange, routeView, testIdProp])
  const [liveTest, setLiveTest] = useState<TestSummary | null>(() => initialTest || null)
  const [loadError, setLoadError] = useState('')
  const [expandedCharts, setExpandedCharts] = useState<Record<VariantId, string | null>>({ ops: null, grafana: null })
  const [activeGraphCursor, setActiveGraphCursor] = useState<GraphCursorState | null>(null)
  const [heldGraphCursor, setHeldGraphCursor] = useState<GraphCursorState | null>(null)
  const pendingZoomSpanRef = useRef<ChartZoomSpanState>({})
  const [rightRailCollapsed, setRightRailCollapsed] = useState<boolean>(readStoredCommandCenterRightRailCollapsed)
  const [activeRailTab, setActiveRailTab] = useState<CommandCenterRightRailTab>(readStoredCommandCenterRightRailTab)
  const [graphWallGroupVisibility, setGraphWallGroupVisibility] = useState<Record<string, boolean>>({})
  const [activeTableTab, setActiveTableTab] = useState<CommandTableTab>(() =>
    routeTab === 'groups' || routeTab === 'transactions' || routeTab === 'errors' || routeTab === 'infrastructure' || routeTab === 'metric_slas' || routeTab === 'diagnostics'
      ? routeTab
      : 'groups',
  )
  const prevRouteTabRef = useRef(routeTab)
  const appliedRouteTabRef = useRef(routeTab)
  const wasActiveForTabRef = useRef(active)
  useEffect(() => {
    const reactivated = active && !wasActiveForTabRef.current
    wasActiveForTabRef.current = active
    const prevRouteTab = prevRouteTabRef.current
    prevRouteTabRef.current = routeTab
    if (!active) return
    if (reactivated && routeTab === undefined && appliedRouteTabRef.current) {
      if (testIdProp) onRouteTabChange?.(appliedRouteTabRef.current)
      return
    }
    if (routeTab === prevRouteTab) return
    appliedRouteTabRef.current = routeTab
    if (routeTab === 'groups' || routeTab === 'transactions' || routeTab === 'errors' || routeTab === 'infrastructure' || routeTab === 'metric_slas' || routeTab === 'diagnostics') {
      setActiveTableTab(routeTab)
    } else {
      setActiveTableTab('groups')
    }
  }, [active, onRouteTabChange, routeTab, testIdProp])
  const handleTableTabChange = useCallback((nextTab: CommandTableTab) => {
    const nextRouteTab = nextTab === 'groups' ? undefined : nextTab
    appliedRouteTabRef.current = nextRouteTab
    setActiveTableTab(nextTab)
    onRouteTabChange?.(nextRouteTab)
  }, [onRouteTabChange])
  const [selectedEvidenceId, setSelectedEvidenceId] = useState('')
  const [liveEvidenceByRunSignature, setLiveEvidenceByRunSignature] = useState<Record<string, LiveErrorEvidence[]>>({})
  const [evidenceLoadingKey, setEvidenceLoadingKey] = useState('')
  const [evidenceError, setEvidenceError] = useState('')
  const [archiveFinalizationTimedOut, setArchiveFinalizationTimedOut] = useState(false)
  const [archiveCheckPending, setArchiveCheckPending] = useState(false)
  const [archiveCheckError, setArchiveCheckError] = useState('')
  // Keyed by the group selection it was fetched for, so a previous
  // selection's series never show while the new one loads.
  const [backendScoped, setBackendScoped] = useState<{ signature: string; chartData: MetricsHistoryPoint[]; metrics?: LiveMetrics } | null>(null)
  // A live run's selected-group history, kept like the stream keeps the whole
  // run's, so each refresh asks only for the points since the last one.
  const scopedLiveHistoryRef = useRef<{ key: string; honored: boolean; history: MetricsHistoryPoint[] } | null>(null)
  // One request at a time per selection, so slow answers do not pile up; the
  // answer is shown whenever its run and selection are still the ones on
  // screen, even when a newer refresh skipped while it was in flight.
  const scopedLiveFetchRef = useRef<{ key: string; sequence: number } | null>(null)
  const scopedLiveShownKeyRef = useRef<string | null>(null)
  // Requests are numbered so an older answer never replaces a newer one.
  const scopedLiveSequenceRef = useRef({ started: 0, shown: 0 })
  const [showNotes, setShowNotes] = useState(false)
  const [showRuntimeAdjustment, setShowRuntimeAdjustment] = useState(false)
  const [observationState, setObservationState] = useState<LiveObservationState>('current')
  const [runManifest, setRunManifest] = useState<TestRunManifest | null>(null)
  const [runNotes, setRunNotes] = useState<TestNote[]>([])
  const [runContextRefreshNonce, setRunContextRefreshNonce] = useState(0)
  const [startCapacityConflict, setStartCapacityConflict] = useState<{ advisory?: CapacityAdvisory; message: string } | null>(null)
  const [startShakeoutConflict, setStartShakeoutConflict] = useState<ScriptShakeoutReport | null>(null)
  const [shakeoutBannerDismissed, setShakeoutBannerDismissed] = useState(false)
  const [startPending, setStartPending] = useState(false)
  const startInFlightRef = useRef(false)
  const { pendingAction, pendingDetail, confirmRunAction, onConfirmRunAction, onCancelRunAction } = useRunActionConfirmation()
  const [groupSettingsDialog, setGroupSettingsDialog] = useState<{
    group: string
    kind: GroupSettingsDialogKind
    plannedOwner?: { scope: string; token: { generation: number } }
    resumeRuntimeAdjustment?: boolean
  } | null>(null)
  const archiveCheckGenerationRef = useRef(0)
  const archiveCheckInFlightRef = useRef(false)
  const activeArchiveCheckTestIdRef = useRef(testId)
  activeArchiveCheckTestIdRef.current = testId

  // An open group dialog is bound to the run it was opened for; a run switch
  // (explicit or via auto-discovery) must not silently repoint it, and a stale
  // entry must not reopen against the next discovered run.
  useEffect(() => {
    archiveCheckGenerationRef.current += 1
    archiveCheckInFlightRef.current = false
    onCancelRunAction()
    setShowNotes(false)
    setStartCapacityConflict(null)
    setStartShakeoutConflict(null)
    setShakeoutBannerDismissed(false)
    setStartPending(false)
    startInFlightRef.current = false
    setGroupSettingsDialog(null)
    setShowRuntimeAdjustment(false)
    setObservationState('current')
    setRunManifest(null)
    setRunNotes([])
    setLiveEvidenceByRunSignature({})
    setSelectedEvidenceId('')
    setEvidenceLoadingKey('')
    setEvidenceError('')
    setArchiveFinalizationTimedOut(false)
    setArchiveCheckPending(false)
    setArchiveCheckError('')
    setActiveGraphCursor(null)
    setHeldGraphCursor(null)
    pendingZoomSpanRef.current = {}
    setState(previous => ({
      ...previous,
      targetTransitionMode: 'immediate',
      targetRampDuration: '2m',
    }))
  }, [testId, onCancelRunAction])
  const syncedTargetsRef = useRef<Record<string, number>>({})
  const syncedTargetTestIdRef = useRef<string | null>(null)
  const [state, setState] = useState<CommandCenterState>(() => ({
    runStatus: 'RUNNING',
    // Staged targets start empty for every mode: live runs seed them from the
    // run itself below, and the prototype falls back to each demo group's own
    // target until an operator stages a different one.
    vuserTargets: {},
    targetTransitionMode: 'immediate',
    targetRampDuration: '2m',
    // The first available error pattern is adopted by the selection effect
    // further down once the pattern list for this mode is known.
    selectedErrorId: '',
    feedback: DEFAULT_PROTOTYPE_FEEDBACK,
  }))

  // The demo fixtures are ~540 lines that only `prototypeMode` can ever reach,
  // so they live in their own module and are fetched on demand. A production
  // Command Center session never sets prototypeMode and therefore never
  // downloads that chunk.
  const [prototypeFixtures, setPrototypeFixtures] = useState<CommandCenterPrototypeFixtures | null>(null)
  const [prototypeFixturesError, setPrototypeFixturesError] = useState('')
  useEffect(() => {
    if (!prototypeMode) return undefined
    let cancelled = false
    setPrototypeFixturesError('')
    // A failed chunk fetch (evicted hashed asset after a redeploy, offline
    // reload, a webview that blocks the request) must not reject unhandled and
    // leave the cockpit rendering as an indistinguishable empty run.
    void import('./commandCenterPrototypeFixtures').then(module => {
      if (!cancelled) setPrototypeFixtures(module.commandCenterPrototypeFixtures)
    }).catch((error: unknown) => {
      if (cancelled) return
      setPrototypeFixtures(null)
      setPrototypeFixturesError(
        `Command center demo fixtures failed to load: ${error instanceof Error ? error.message : String(error)}`,
      )
    })
    return () => {
      cancelled = true
    }
  }, [prototypeMode])

  useEffect(() => {
    if (!testId) {
      setLiveTest(null)
      setLoadError('')
      setArchiveFinalizationTimedOut(false)
      return undefined
    }
    if (initialTest && initialTest.id === testId) {
      setLiveTest(initialTest)
      setLoadError('')
      return undefined
    }

    let cancelled = false
    let inFlight = false
    let stopped = false
    let lastSignature = ''
    let archiveFinalizationStartedAt: number | null = null
    setArchiveFinalizationTimedOut(false)
    setArchiveCheckError('')
    const interval = window.setInterval(() => {
      void load()
    }, EXECUTION_POLL_INTERVAL_MS)
    const load = async () => {
      if (stopped || inFlight) return
      if (typeof document !== 'undefined' && document.visibilityState !== 'visible') {
        return
      }
      inFlight = true
      try {
        const next = await api.getTest(testId)
        if (!cancelled) {
          const signature = JSON.stringify(next)
          if (signature !== lastSignature) {
            lastSignature = signature
            setLiveTest(next)
          }
          setLoadError('')
          if (isCompletedTestStatus(next.status)) {
            if (!testIdProp && !initialTest) {
              stopped = true
              if (interval !== undefined) window.clearInterval(interval)
              setAutoSelection(current => current?.testId === testId ? null : current)
              setLiveTest(current => current?.id === testId ? null : current)
            } else if (next.archive) {
              setArchiveFinalizationTimedOut(false)
              stopped = true
              if (interval !== undefined) window.clearInterval(interval)
            } else {
              archiveFinalizationStartedAt ??= Date.now()
              if (Date.now() - archiveFinalizationStartedAt >= EXECUTION_ARCHIVE_FINALIZATION_TIMEOUT_MS) {
                setArchiveFinalizationTimedOut(true)
                stopped = true
                if (interval !== undefined) window.clearInterval(interval)
              }
            }
          } else {
            setArchiveFinalizationTimedOut(false)
            archiveFinalizationStartedAt = null
          }
        }
      } catch (error: unknown) {
        if (!cancelled) {
          setLoadError(getErrorMessage(error, 'Unable to load command-center run data'))
        }
      } finally {
        inFlight = false
      }
    }

    void load()
    const handleVisibilityChange = () => {
      if (!stopped && typeof document !== 'undefined' && document.visibilityState === 'visible') {
        void load()
      }
    }
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', handleVisibilityChange)
    }
    return () => {
      cancelled = true
      stopped = true
      if (interval !== undefined) window.clearInterval(interval)
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', handleVisibilityChange)
      }
    }
  }, [api, initialTest, testId, testIdProp])

  const checkCommandCenterArchiveAgain = useCallback(async () => {
    if (!testId || archiveCheckInFlightRef.current) return

    const requestedTestId = testId
    const requestGeneration = archiveCheckGenerationRef.current
    archiveCheckInFlightRef.current = true
    setArchiveCheckPending(true)
    setArchiveCheckError('')
    try {
      const next = await api.getTest(requestedTestId)
      if (
        archiveCheckGenerationRef.current !== requestGeneration
        || activeArchiveCheckTestIdRef.current !== requestedTestId
      ) return

      setLiveTest(next)
      setLoadError('')
      setArchiveFinalizationTimedOut(isCompletedTestStatus(next.status) && !next.archive)
    } catch (error: unknown) {
      if (
        archiveCheckGenerationRef.current === requestGeneration
        && activeArchiveCheckTestIdRef.current === requestedTestId
      ) {
        setArchiveCheckError(getErrorMessage(error, 'Unable to check archive publication'))
      }
    } finally {
      if (
        archiveCheckGenerationRef.current === requestGeneration
        && activeArchiveCheckTestIdRef.current === requestedTestId
      ) {
        archiveCheckInFlightRef.current = false
        setArchiveCheckPending(false)
      }
    }
  }, [api, testId])

  // Keep the routed overview and run switcher current. Standalone consumers
  // without a navigation callback retain single-run auto-selection.
  useEffect(() => {
    const requestGeneration = ++discoveryGenerationRef.current
    if (!active || prototypeMode || initialTest || (!onSelectRun && (testIdProp || autoSelectedTestId)) || !discoveryScopeKey) {
      if (active) setRunDiscoveryState({ scopeKey: discoveryScopeKey, runs: [], discovering: false })
      return undefined
    }
    let cancelled = false
    let inFlight = false
    const discover = async () => {
      if (inFlight) return
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') {
        return
      }
      inFlight = true
      setRunDiscoveryState(current => ({
        ...(current.scopeKey === discoveryScopeKey ? current : {}),
        scopeKey: discoveryScopeKey,
        runs: current.scopeKey === discoveryScopeKey ? current.runs : [],
        discovering: true,
      }))
      try {
        const discoveredRuns = await listAllCommandCenterActiveRuns(api.listTests, {
          application_id: applicationId,
          project_id: projectId,
          release_id: releaseId,
        })
        if (cancelled || discoveryGenerationRef.current !== requestGeneration) return
        const liveRuns = discoveredRuns.filter(test => isCommandCenterDiscoverableStatus(test.status))
        if (liveRuns.length === 1 && !onSelectRun) {
          setAutoSelectedTestId(liveRuns[0].id)
          setRunDiscoveryState({ scopeKey: discoveryScopeKey, runs: [], discovering: false })
        } else {
          setRunDiscoveryState({ scopeKey: discoveryScopeKey, runs: liveRuns, discovering: false, updatedAt: Date.now() })
        }
      } catch (error: unknown) {
        if (!cancelled && discoveryGenerationRef.current === requestGeneration) {
          setRunDiscoveryState(current => ({
            ...(current.scopeKey === discoveryScopeKey ? current : { runs: [] }),
            scopeKey: discoveryScopeKey, discovering: false,
            error: getErrorMessage(error, 'The run catalog is unavailable'),
          }))
        }
      } finally {
        inFlight = false
        if (!cancelled && discoveryGenerationRef.current === requestGeneration) {
          setRunDiscoveryState(current => current.scopeKey === discoveryScopeKey
            ? { ...current, discovering: false }
            : current)
        }
      }
    }
    void discover()
    const onVisibility = () => { if (document.visibilityState === 'visible') void discover() }
    document.addEventListener('visibilitychange', onVisibility)
    const interval = window.setInterval(() => { void discover() }, 5000)
    return () => {
      cancelled = true
      window.clearInterval(interval)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [active, api, applicationId, autoSelectedTestId, discoveryScopeKey, initialTest, projectId, releaseId, prototypeMode, setAutoSelectedTestId, testIdProp, onSelectRun, discoveryRetry])

  const activeLiveTest = liveTest?.id === testId ? liveTest : null
  // resolveTestStatus keeps the socket override from rolling the run backward.
  // Stop/Abort on a PAUSED run is known here before its broadcast arrives, and
  // letting a stale PAUSED override mask it left the shelf showing Resume/Stop
  // as though the click had done nothing.
  const streamStatus = activeLiveTest
    ? coerceTestStatus(
      isHistoricalRunStatus(activeLiveTest.status)
        ? activeLiveTest.status
        : resolveTestStatus(activeLiveTest, statusOverride ? { [activeLiveTest.id]: statusOverride } : {}),
      activeLiveTest.status,
    )
    : undefined
  const { localMetricsHistory, latestMetrics, calibrationProgress } = useExecutionMetricsStream(testId || '', streamStatus)
  const liveMetrics = latestMetrics || activeLiveTest?.live_metrics
  const hasLiveRoute = Boolean(testId)
  const liveMode = Boolean(testId && activeLiveTest)
  const emptyMode = !prototypeMode && !hasLiveRoute && !activeLiveTest
  const loadingTest = useMemo<TestSummary>(() => ({
    ...EMPTY_COMMAND_CENTER_TEST,
    id: testId || '',
    ref_key: testId || '',
    name: 'Loading command-center run…',
    status: 'INITIALIZING',
    groups: [],
    total_vusers: 0,
    live_metrics: undefined,
  }), [testId])
  const displayTest = useMemo<TestSummary>(() => activeLiveTest
    ? {
        ...activeLiveTest,
        status: streamStatus || activeLiveTest.status,
        live_metrics: liveMetrics || activeLiveTest.live_metrics,
      }
    : hasLiveRoute
      ? loadingTest
      : emptyMode
        ? EMPTY_COMMAND_CENTER_TEST
        : prototypeMode
          ? prototypeFixtures?.test ?? EMPTY_COMMAND_CENTER_TEST
          : EMPTY_COMMAND_CENTER_TEST,
  [activeLiveTest, emptyMode, hasLiveRoute, liveMetrics, loadingTest, prototypeFixtures, prototypeMode, streamStatus])
  const scopedThresholdAlerts = useMemo(
    () => {
      const activeTestId = displayTest.id || testId
      if (!activeTestId) return []
      return thresholdAlerts.filter(alert => alert.testId === activeTestId)
    },
    [displayTest.id, testId, thresholdAlerts],
  )
  const scopedTelemetryDiagnostics = useMemo(
    () => {
      const activeTestId = displayTest.id || testId
      if (!activeTestId) return []
      return telemetryDiagnostics.filter(entry => entry.test_id === activeTestId)
    },
    [displayTest.id, telemetryDiagnostics, testId],
  )
  const polledRunContextTestId = !prototypeMode && liveMode && (!initialTest || initialTest.id !== testId) ? testId : undefined
  useEffect(() => {
    if (!polledRunContextTestId) return undefined
    let cancelled = false
    const loadContext = () => {
      void api.getTestManifest(polledRunContextTestId)
        .then(next => { if (!cancelled) setRunManifest(next) })
        .catch(() => undefined)
      void api.listTestNotes(polledRunContextTestId)
        .then(res => { if (!cancelled) setRunNotes(res.notes || []) })
        .catch(() => undefined)
    }
    loadContext()
    const timer = window.setInterval(loadContext, 10_000)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [api, polledRunContextTestId, runContextRefreshNonce])

  useEffect(() => {
    if (!liveMode) return
    const canonicalTargets = buildCanonicalTargets(displayTest)
    const isNewTest = syncedTargetTestIdRef.current !== displayTest.id
    setState(prev => {
      const nextTargets = Object.entries(canonicalTargets).reduce((targets, [groupName, target]) => {
        const previousValue = isNewTest ? (viewMemory.values.get('targetDrafts') as Record<string, number> | undefined)?.[groupName] : prev.vuserTargets[groupName]
        const previousSyncedValue = isNewTest ? undefined : syncedTargetsRef.current[groupName]
        targets[groupName] = previousValue === undefined || previousValue === previousSyncedValue
          ? target
          : previousValue
        return targets
      }, {} as Record<string, number>)
      return { ...prev, vuserTargets: nextTargets }
    })
    syncedTargetsRef.current = canonicalTargets
    syncedTargetTestIdRef.current = displayTest.id
  }, [displayTest, liveMode, viewMemory])

  const runStatus = liveMode || hasLiveRoute || emptyMode ? displayTest.status : state.runStatus
  useEffect(() => {
    if (runStatus !== 'RUNNING') {
      setShowRuntimeAdjustment(false)
      setGroupSettingsDialog(current => (current?.resumeRuntimeAdjustment ? { ...current, resumeRuntimeAdjustment: undefined } : current))
    }
  }, [runStatus])
  // One poller for the run's metric SLAs, shared by whichever view shows them, so switching views
  // (or the first request sample arriving) never restarts it or blanks the table.
  const metricSlaRunId = emptyMode ? undefined : testId
  const metricSlaStatus = useMetricSlaLiveStatus(metricSlaRunId, metricSlaRunId ? runStatus : undefined)
  const judgedSlas = useMemo(() => judgedMetricSlas(metricSlaStatus), [metricSlaStatus])
  const projectContext = useContext(ProjectContext)
  const clientRenderEvidenceOptIn = Boolean(
    projectContext?.projects.find(project => project.id === (displayTest.project_id || projectId))?.settings?.telemetry?.client_render_evidence,
  )
  useClientRenderReporter(testId || '', Boolean(active && liveMode && testId && clientRenderEvidenceOptIn), displayTest.live_metrics)
  useEffect(() => {
    if (!['QUEUED', 'PENDING', 'RESERVED', 'SHAKEOUT', 'SHAKEOUT_REVIEW'].includes(runStatus)) {
      setStartCapacityConflict(null)
      setStartShakeoutConflict(null)
      setShakeoutBannerDismissed(false)
    } else if (runStatus !== 'SHAKEOUT_REVIEW') {
      setShakeoutBannerDismissed(false)
    }
  }, [runStatus])
  const queuedRevisionScope = queuedRunRevisionScope({ run: activeLiveTest, routeId: testId, projectId, applicationId, releaseId, resolvedStatus: runStatus, canManageTests, canSelectRun: Boolean(onSelectRun), active, prototypeMode })
  const queuedRevision = useQueuedRunRevision(queuedRevisionScope, activeLiveTest, api.getTest, onSelectRun)
  const plannedSettingsScope = active && !prototypeMode && canManageTests && activeLiveTest && testId === activeLiveTest.id && projectId === activeLiveTest.project_id && activeLiveTest.created_at && (runStatus === 'QUEUED' || runStatus === 'RESERVED') && activeLiveTest.status === runStatus && !activeLiveTest.started_at && !activeLiveTest.ended_at
    ? JSON.stringify([activeLiveTest.id, activeLiveTest.project_id, activeLiveTest.created_at, applicationId ?? null, releaseId ?? null]) : ''
  const plannedSettingsScopeRef = useRef(plannedSettingsScope)
  const plannedSettingsTokenRef = useRef<{ generation: number } | null>(null)
  const plannedSettingsGenerationRef = useRef(0)
  if (plannedSettingsScopeRef.current !== plannedSettingsScope) {
    plannedSettingsScopeRef.current = plannedSettingsScope
    plannedSettingsTokenRef.current = null
  }
  const openPlannedGroupSettings = useCallback((group: string) => {
    if (!plannedSettingsScope || plannedSettingsScopeRef.current !== plannedSettingsScope || !activeLiveTest?.groups.some(item => item.name === group)) return
    const token = { generation: ++plannedSettingsGenerationRef.current }
    plannedSettingsTokenRef.current = token
    setGroupSettingsDialog({ group, kind: 'runtime-settings', plannedOwner: { scope: plannedSettingsScope, token } })
  }, [activeLiveTest, plannedSettingsScope])
  const visibleGroupSettingsDialog = groupSettingsDialog?.plannedOwner
    ? groupSettingsDialog.plannedOwner.scope === plannedSettingsScope && groupSettingsDialog.plannedOwner.token === plannedSettingsTokenRef.current ? groupSettingsDialog : null
    : groupSettingsDialog

  const metricPopulation = livePopulation(displayTest.live_metrics)
  const throughputPopulation = liveThroughputPopulation(displayTest, metricPopulation)
  const groupNamesKey = (displayTest.groups || []).map(group => group.name).join('\u001f')
  const recentAverages = useMemo(
    () => recentMetricAverages(liveMode ? localMetricsHistory : [], undefined, { groups: groupNamesKey ? groupNamesKey.split('\u001f') : [] }),
    [groupNamesKey, liveMode, localMetricsHistory],
  )
  // Journeys are counted for browser groups alone.
  const browserGroupNamesKey = (displayTest.groups || []).filter(isBrowserGroup).map(group => group.name).join('\u001f')
  const journeyRates = useMemo(
    () => recentGroupJourneyRates(liveMode ? localMetricsHistory : [], browserGroupNamesKey ? browserGroupNamesKey.split('\u001f') : []),
    [browserGroupNamesKey, liveMode, localMetricsHistory],
  )
  const groups = useMemo(
    () => liveMode ? buildLiveGroups(displayTest, state.vuserTargets, metricPopulation, throughputPopulation, recentAverages, journeyRates) : hasLiveRoute || emptyMode ? [] : buildGroupsWithTargets(prototypeFixtures?.groups ?? [], state.vuserTargets),
    [displayTest, emptyMode, hasLiveRoute, journeyRates, liveMode, metricPopulation, prototypeFixtures, recentAverages, state.vuserTargets, throughputPopulation],
  )
  const graphWallGroups = useMemo(
    () => groups.filter(group => graphWallGroupVisibility[group.key] !== false),
    [graphWallGroupVisibility, groups],
  )
  const graphWallGroupNames = useMemo(() => graphWallGroups.map(group => group.name), [graphWallGroups])
  const graphWallGroupSignature = graphWallGroupNames.join('\u001f')
  const currentBackendScoped = backendScoped?.signature === graphWallGroupSignature ? backendScoped : null
  const backendScopedChartData = currentBackendScoped?.chartData ?? null
  const backendScopedMetrics = currentBackendScoped?.metrics
  const errorPatterns = useMemo(
    () => liveMode ? buildLiveErrorPatterns(displayTest.live_metrics) : hasLiveRoute || emptyMode ? [] : prototypeFixtures?.errorPatterns ?? [],
    [displayTest.live_metrics, emptyMode, hasLiveRoute, liveMode, prototypeFixtures],
  )
  const selectedError = errorPatterns.find(error => error.id === state.selectedErrorId) || errorPatterns[0]
  useEffect(() => {
    if (!selectedError || selectedError.id === state.selectedErrorId) return
    setState(previous => ({ ...previous, selectedErrorId: selectedError.id }))
  }, [selectedError, state.selectedErrorId])
  const selectedEvidenceCacheKey = liveEvidenceCacheKey(testId || '', selectedError?.signature || '')
  const selectedEvidenceFreshnessKey = liveMode
    ? `${selectedError?.evidenceCount ?? ''}\u0000${selectedError?.latestEvidenceId ?? ''}`
    : ''
  const selectedErrorEvidence = useMemo(() => {
    if (!selectedError) return []
    if (liveMode) {
      return liveEvidenceByRunSignature[selectedEvidenceCacheKey] || []
    }
    return prototypeFixtures?.errorEvidence[selectedError.id] || []
  }, [liveEvidenceByRunSignature, liveMode, prototypeFixtures, selectedError, selectedEvidenceCacheKey])

  useEffect(() => {
    if (!liveMode || !testId || activeTableTab !== 'errors' || !selectedError?.signature) {
      setEvidenceLoadingKey('')
      setEvidenceError('')
      return undefined
    }
    const signature = selectedError.signature
    const cacheKey = liveEvidenceCacheKey(testId, signature)
    let cancelled = false
    setEvidenceLoadingKey(cacheKey)
    setEvidenceError('')
    void api.getTestErrorEvidence(testId, { signature, limit: 20 })
      .then(response => {
        if (cancelled) return
        setLiveEvidenceByRunSignature(prev => ({
          ...prev,
          [cacheKey]: response.evidence || [],
        }))
        setEvidenceLoadingKey('')
      })
      .catch((error: unknown) => {
        if (cancelled) return
        setEvidenceError(getErrorMessage(error, 'Unable to load live error evidence'))
        setEvidenceLoadingKey('')
      })
    return () => {
      cancelled = true
    }
  }, [activeTableTab, api, liveMode, selectedError?.signature, selectedEvidenceFreshnessKey, testId])

  const chartFallbackHistory = useMemo(() => {
    if (!liveMode) return hasLiveRoute || emptyMode ? [] : prototypeFixtures?.history ?? []
    if (history.length > 0) return history
    return displayTest.live_metrics ? [mapExecutionMetricToHistoryPoint(displayTest.live_metrics)] : []
  }, [displayTest.live_metrics, emptyMode, hasLiveRoute, history, liveMode, prototypeFixtures])
  const { archiveSummaryHistory, archiveRouteLatencyTargetNames } = useExecutionArchiveSummaryHistory(liveMode ? displayTest : null)
  const {
    filteredData: chartData,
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
    test: liveMode ? displayTest : null,
    history: chartFallbackHistory,
    localMetricsHistory: liveMode ? localMetricsHistory : [],
    archiveSummaryHistory,
  })
  // Only genuine live runs query Prometheus. Passing an empty window (null test +
  // no data) keeps usePrometheusGraphs in its reset branch, so the prototype/mock
  // modes — whose chartData is seeded mock history — never hit the network.
  const { prometheusGraphs, prometheusAvailable, prometheusLoading, prometheusError } = usePrometheusGraphs(
    liveMode ? displayTest : null,
    liveMode ? chartData : [],
  )
  const { importedDashboards, importedDashboardsAvailable, importedDashboardsLoading, importedDashboardsError } = useImportedDashboardGraphs(
    liveMode ? displayTest : null,
    liveMode ? chartData : [],
    liveMode ? (displayTest.project_id || projectId) : undefined,
  )
  const sentRequests = metricPopulation === 'requests'
  const noRequestSamples = liveMode && (!displayTest.live_metrics || (displayTest.live_metrics.total_transactions === 0 && !sentRequests)) && archiveSummaryHistory.length === 0 && !localMetricsHistory.some(point => (point.tps ?? 0) > 0 || (point.requestRate ?? 0) > 0 || (point.avgMs ?? 0) > 0 || (point.errorPct ?? 0) > 0)
  const totalCurrent = groups.reduce((sum, group) => sum + group.current, 0)
  const totalTarget = groups.reduce((sum, group) => sum + group.targetVusers, 0)
  const targetMode = groups[0]?.targetMode ?? 'vusers'
  const recentRunRate = throughputPopulation === 'requests' ? recentAverages.requestRate : recentAverages.tps
  // A goal run's summary is the engine's goal window: its TPS and the gap the
  // run's over/under warnings are raised on, against the applied targets
  // (a staged, unapplied draft is not yet a target).
  const engineGoalGap = targetMode === 'tps' && recentRunRate !== undefined ? displayTest.live_metrics?.goal_gap_pct : undefined
  const shelfGoalTarget = engineGoalGap !== undefined
    ? displayTest.live_metrics?.goal_window_target_tps ?? 0
    : groups.reduce((sum, group) => sum + (group.committedTargetTps ?? group.target), 0)
  const runSummaryRate = (engineGoalGap !== undefined ? displayTest.live_metrics?.goal_window_tps : undefined)
    ?? recentRunRate
    ?? liveRate(displayTest.live_metrics, throughputPopulation)
    ?? groups.reduce((sum, group) => sum + group.rate, 0)
  // Browser groups' pages request every document, script, image and style.
  // A run of browser groups alone leads with journeys per minute (a dash
  // until they are measured); a run that mixes them with other groups keeps
  // one request rate, the one every page shows, and says how much of it their
  // pages make.
  const browserGroups = groups.filter(isBrowserGroup)
  const browserOnly = targetMode !== 'tps' && browserGroups.length > 0 && browserGroups.length === groups.length
  const runJourneys = browserOnly && browserGroups.every(group => group.journeysPerMin !== undefined)
    ? browserGroups.reduce((sum, group) => sum + (group.journeysPerMin ?? 0), 0)
    : undefined
  const browserPageRequestRate = !browserOnly && throughputPopulation === 'requests' && browserGroups.length > 0
    ? browserGroups.reduce((sum, group) => sum + (group.requestRate ?? 0), 0)
    : undefined
  const metricBasis = useMemo<CommandMetricBasis>(() => ({
    population: metricPopulation,
    throughputPopulation,
    errorBasis: liveRunCounts(displayTest.live_metrics, metricPopulation)?.basis,
    rateWindow: recentRunRate !== undefined ? RECENT_AVERAGE_LABEL : 'last sample',
    history: liveMode ? localMetricsHistory : [],
  }), [displayTest.live_metrics, liveMode, localMetricsHistory, metricPopulation, recentRunRate, throughputPopulation])
  const totalDurationSeconds = parseDurationToSeconds(displayTest.duration)
  // The whole scheduled run: start delay, baselines, load and ramp-down. A run
  // to its iterations, or one without a duration, has no schedule, whatever
  // its delay and baselines add.
  const scheduledRunSeconds = useMemo(
    () => displayTest.termination_mode === 'iterations' || parseDurationToSeconds(displayTest.duration) <= 0
      ? undefined
      : buildQueuedScenarioPreview(displayTest).totalSeconds,
    [displayTest],
  )
  const pausedWithStopAt = liveMode && runStatus === 'PAUSED' && Boolean(displayTest.stop_at)
  const [pausedStopAtClockMs, setPausedStopAtClockMs] = useState(() => Date.now())
  useEffect(() => {
    if (!pausedWithStopAt) return undefined
    setPausedStopAtClockMs(Date.now())
    const timer = window.setInterval(() => {
      setPausedStopAtClockMs(Date.now())
    }, 1000)
    return () => window.clearInterval(timer)
  }, [pausedWithStopAt])
  const remainingSeconds = liveMode
    ? computeRemainingSeconds(displayTest, runStatus, pausedWithStopAt ? pausedStopAtClockMs : Date.now())
    : 0
  const historicalRun = liveMode && isHistoricalRunStatus(runStatus)
  const allGraphWallGroupsVisible = groups.length === 0 || graphWallGroups.length === groups.length
  const noGraphWallGroupsVisible = groups.length > 0 && graphWallGroups.length === 0
  const clientScopedChartData = useMemo(() => {
    if (variant !== 'grafana' || groups.length === 0 || allGraphWallGroupsVisible) return chartData
    if (noGraphWallGroupsVisible) return []
    return selectedGroupLoadImpactData(chartData, graphWallGroups)
  }, [allGraphWallGroupsVisible, chartData, graphWallGroups, groups.length, noGraphWallGroupsVisible, variant])
  const alignedBackendScopedChartData = useMemo(
    () => backendScopedChartData ? alignScopedChartDataToReference(backendScopedChartData, chartData) : null,
    [backendScopedChartData, chartData],
  )
  const graphScopedChartData = useMemo(() => {
    if (noGraphWallGroupsVisible) return []
    if (allGraphWallGroupsVisible) return chartData
    // The backend scopes transaction series to the selected groups; every
    // unscoped fallback strips them where it is chosen.
    return alignedBackendScopedChartData ?? clientScopedChartData
  }, [alignedBackendScopedChartData, allGraphWallGroupsVisible, chartData, clientScopedChartData, noGraphWallGroupsVisible])
  const graphScopedMetrics = allGraphWallGroupsVisible || noGraphWallGroupsVisible
    ? displayTest.live_metrics
    : backendScopedMetrics ?? displayTest.live_metrics

  useEffect(() => {
    if (!liveMode || !testId || variant !== 'grafana' || allGraphWallGroupsVisible || noGraphWallGroupsVisible) {
      scopedLiveShownKeyRef.current = null
      setBackendScoped(null)
      return undefined
    }
    scopedLiveShownKeyRef.current = historicalRun && displayTest.archive?.interval_summary_count
      ? null
      : `${testId}\u0000${graphWallGroupSignature}`

    let cancelled = false
    const publishScoped = (chartData: MetricsHistoryPoint[], metrics?: LiveMetrics) => {
      setBackendScoped({ signature: graphWallGroupSignature, chartData, metrics })
    }
    const selectedGroupNames = graphWallGroupSignature ? graphWallGroupSignature.split('\u001f') : []
    const selectedGroupSet = new Set(selectedGroupNames)
    const selectedGroupScopes = selectedGroupNames.map(name => ({ name }) as CommandGroup)
    // A response without group metrics proves nothing about the filter.
    const responseHonorsGroupFilter = (metrics?: LiveMetrics) => {
      const responseGroups = Object.keys(metrics?.groups || {})
      return responseGroups.length > 0 && responseGroups.every(name => selectedGroupSet.has(name))
    }
    const loadArchiveTransactionsForSelectedGroups = async () => {
      const transactions: TransactionEvent[] = []
      for (const groupName of selectedGroupNames) {
        let offset = 0
        let total = Number.POSITIVE_INFINITY
        while (!cancelled && offset < total) {
          const response = await api.getTestArchiveTransactions(testId, {
            group: groupName,
            limit: 1000,
            offset,
          })
          const page = response.transactions || []
          transactions.push(...page)
          total = typeof response.total === 'number' ? response.total : offset + page.length
          if (page.length === 0) break
          offset += page.length
        }
      }
      return transactions
    }
    const loadScopedHistory = async () => {
      try {
        if (historicalRun && displayTest.archive?.interval_summary_count) {
          const response = await api.getTestArchiveSummaries(
            testId,
            historicalGroupSummaryQuery(selectedGroupNames),
          )
          const loaded: IntervalSummaryRecord[] = response.summaries || []
          const responseGroups = Array.isArray(response.filters?.groups) ? response.filters.groups : []
          const archiveFilterHonored = selectedGroupNames.every(name => responseGroups.includes(name))
          if (!cancelled) {
            const mappedHistory = mapArchiveSummarySamples(loaded)
            if (archiveFilterHonored) {
              publishScoped(mappedHistory)
            } else if (selectedGroupHistoryHasFields(mappedHistory, selectedGroupNames)) {
              publishScoped(selectedGroupLoadImpactData(mappedHistory, selectedGroupScopes))
            } else {
              try {
                const transactions = await loadArchiveTransactionsForSelectedGroups()
                if (cancelled) return
                // The unfiltered summaries carry every group's transactions.
                const unscopedReference = mappedHistory.map(omitTransactionChartSeries)
                const transactionHistory = buildSelectedGroupChartHistoryFromTransactions(unscopedReference, transactions, graphWallGroups, groups)
                publishScoped(transactionHistory.length > 0 ? transactionHistory : unscopedReference)
              } catch {
                if (!cancelled) {
                  publishScoped(mappedHistory.map(omitTransactionChartSeries))
                }
              }
            }
          }
          return
        }

        const historyKey = `${testId}\u0000${graphWallGroupSignature}`
        if (scopedLiveFetchRef.current?.key === historyKey) return
        const sequence = ++scopedLiveSequenceRef.current.started
        scopedLiveFetchRef.current = { key: historyKey, sequence }
        let refreshed: Awaited<ReturnType<typeof refreshScopedLiveHistory>>
        try {
          refreshed = await refreshScopedLiveHistory(
            () => scopedLiveHistoryRef.current?.key === historyKey ? scopedLiveHistoryRef.current : null,
            since => api.getMetrics(testId, { groups: selectedGroupNames, limit: EXECUTION_STREAM_HISTORY_LIMIT, since }),
            responseHonorsGroupFilter,
          )
        } finally {
          if (scopedLiveFetchRef.current?.sequence === sequence) scopedLiveFetchRef.current = null
        }
        const { response, honored, history } = refreshed
        // Kept even when a newer refresh superseded this one, so a slow first
        // load still seeds the history the next refresh adds to.
        scopedLiveHistoryRef.current = { key: historyKey, honored, history }
        if (scopedLiveShownKeyRef.current !== historyKey || sequence < scopedLiveSequenceRef.current.shown) return
        scopedLiveSequenceRef.current.shown = sequence
        if (honored) {
          publishScoped(history, response.metrics)
        } else {
          publishScoped(selectedGroupLoadImpactData(history, selectedGroupScopes))
        }
      } catch {
        if (!cancelled) {
          setBackendScoped(null)
        }
      }
    }

    void loadScopedHistory()
    return () => {
      cancelled = true
    }
  }, [
    allGraphWallGroupsVisible,
    api,
    displayTest.archive?.interval_summary_count,
    graphWallGroupSignature,
    graphWallGroups,
    groups,
    historicalRun,
    liveMetrics?.timestamp,
    liveMode,
    noGraphWallGroupsVisible,
    testId,
    variant,
  ])
  const [eventStreamAcc, setEventStreamAcc] = useState<RunEventStreamAccumulator>(
    () => (viewMemory.values.get('runEventStreamState') as RunEventStreamAccumulator | undefined)
      ?? createEmptyRunEventStreamAccumulator(testId || ''),
  )
  useEffect(() => {
    const saved = viewMemory.values.get('runEventStreamState') as RunEventStreamAccumulator | undefined
    setEventStreamAcc(saved && saved.testId === (testId || '') ? saved : createEmptyRunEventStreamAccumulator(testId || ''))
  }, [testId, viewMemory])

  useEffect(() => {
    if (!liveMode && !prototypeMode) return
    setEventStreamAcc(prev => {
      const next = advanceRunEventStreamAccumulator(prev, {
        test: displayTest,
        runStatus,
        groups,
        metrics: displayTest.live_metrics,
        errorPatterns,
        metricSlaStatus,
        liveStreamState,
        observationState,
      })
      if (next !== prev) {
        viewMemory.values.set('runEventStreamState', next)
      }
      return next
    })
  }, [displayTest, errorPatterns, groups, liveMode, liveStreamState, metricSlaStatus, observationState, prototypeMode, runStatus, viewMemory])

  const eventStream = useMemo(
    () => buildRunEventStream({
      accumulator: eventStreamAcc,
      test: displayTest,
      thresholdAlerts: scopedThresholdAlerts,
      telemetryDiagnostics: scopedTelemetryDiagnostics,
      manifest: runManifest,
      notes: runNotes,
    }),
    [displayTest, eventStreamAcc, runManifest, runNotes, scopedTelemetryDiagnostics, scopedThresholdAlerts],
  )

  const recordOptimisticChange = useCallback((title: string, detail?: string) => {
    setEventStreamAcc(prev => {
      const next = appendOptimisticRunChange(prev, displayTest, title, detail)
      viewMemory.values.set('runEventStreamState', next)
      return next
    })
  }, [displayTest, viewMemory])

  const acknowledgeAllThresholdAlerts = useCallback(() => {
    if (!onAcknowledgeThresholdAlert) return
    for (const alert of eventStream.pinnedAlerts) {
      onAcknowledgeThresholdAlert(alert.key)
    }
  }, [eventStream.pinnedAlerts, onAcknowledgeThresholdAlert])

  // The Graph Wall's target vs. achieved card, for a run with a TPS target:
  // windows fixed to the run start, so the oldest points leaving the page's
  // history never move them.
  const goalOriginMs = Date.parse(displayTest.started_at || displayTest.start_time || '')
  const goalCalibrationConfig = displayTest.goal_config?.calibration
  const goalRunCalibrated = displayTest.scenario_mode === 'goal_oriented'
  // The run's groups by name: receipts of groups the scenario has since
  // dropped stay in its goal settings and must not count as this run's.
  const goalCalibrationGroupNamesKey = groups.map(group => group.name).join('\u001f')
  const goalCalibrationGroupNames = useMemo(() => goalCalibrationGroupNamesKey ? goalCalibrationGroupNamesKey.split('\u001f') : [], [goalCalibrationGroupNamesKey])
  const renderGraphWallGoalComparison = useCallback((history: MetricsHistoryPoint[]) => (
    <GoalTargetComparisonChart
      history={history}
      tolerancePct={LIVE_GOAL_TOLERANCE_PCT}
      surface="graph-wall"
      height={200}
      originMs={Number.isFinite(goalOriginMs) ? goalOriginMs : undefined}
      windowAnchor="origin"
      historyTrimmed={goalHistoryIsPartial(history, Number.isFinite(goalOriginMs) ? goalOriginMs : undefined, EXECUTION_STREAM_HISTORY_LIMIT)}
      calibration={goalRunCalibrated ? goalCalibrationConfig ?? null : undefined}
      calibrationGroupNames={goalCalibrationGroupNames}
    />
  ), [goalCalibrationConfig, goalCalibrationGroupNames, goalOriginMs, goalRunCalibrated])
  // The calibration the run reports: whichever of the WebSocket's last step
  // and the run record's (a page opened mid-step shows it at once) is further
  // along, so a missed message does not hold the status on an old step.
  const goalCalibrationProgress = latestGoalCalibrationProgress(calibrationProgress, activeLiveTest?.goal_calibration_progress)
  const calibrating = liveMode && activeLiveTest?.status === 'INITIALIZING' && goalCalibrationProgress !== undefined

  const feedback = loadError
    || prototypeFixturesError
    || (hasLiveRoute && !activeLiveTest ? 'Loading live run data for the command center…' : '')
    || (emptyMode ? 'No active run is selected for the command center.' : '')
    || (historicalRun ? DEFAULT_HISTORICAL_FEEDBACK : '')
    || (calibrating && goalCalibrationProgress ? goalCalibrationProgressLabel(goalCalibrationProgress) : '')
    || (liveMode && state.feedback === DEFAULT_PROTOTYPE_FEEDBACK ? DEFAULT_LIVE_FEEDBACK : state.feedback)

  const setRunStatus = (runStatus: TestStatus, feedback: string) => {
    setState(prev => ({ ...prev, runStatus, feedback }))
  }

  const openGroupSettings = useCallback((
    group: string,
    kind: GroupSettingsDialogKind,
    options?: { fromRuntimeAdjustment?: boolean },
  ) => {
    setGroupSettingsDialog({
      group,
      kind,
      ...(options?.fromRuntimeAdjustment ? { resumeRuntimeAdjustment: true } : {}),
    })
  }, [])

  const handleGroupRuntimeSettingsSaved = useCallback((result: TestGroupRuntimeSettingsUpdateResult) => {
    setGroupSettingsDialog(null)
    if (!result.no_changes) {
      recordOptimisticChange(`Runtime settings updated for ${result.group}`, result.fields.join(', '))
      setRunContextRefreshNonce(n => n + 1)
    }
    setState(prev => ({
      ...prev,
      feedback: result.no_changes
        ? `Runtime settings for ${result.group} are unchanged.`
        : `Runtime settings saved to this run for ${result.group} (${result.fields.join(', ')}). The change is recorded in the run's change history.`,
    }))
  }, [recordOptimisticChange])

  const handleRunInputsSaved = useCallback((summary: { groups: string[]; changed: string[] }) => {
    setGroupSettingsDialog(null)
    if (summary.changed.length > 0) {
      recordOptimisticChange(`Inputs updated for ${summary.groups.join(', ')}`, summary.changed.join(', '))
      setRunContextRefreshNonce(n => n + 1)
    }
    setState(prev => ({
      ...prev,
      feedback: summary.changed.length === 0
        ? 'Run inputs are unchanged.'
        : `Parameters saved to this run for ${summary.groups.join(', ')} (${summary.changed.join(', ')}). The change is recorded in the run's change history.`,
    }))
  }, [recordOptimisticChange])

  const updateLiveStatus = useCallback((status: TestStatus, feedbackMessage: string) => {
    if (currentRunRef.current !== testId) return
    setLiveTest(prev => prev ? { ...prev, status } : prev)
    setState(prev => ({ ...prev, feedback: feedbackMessage }))
  }, [testId])

  const startRun = async (options?: { overrideCapacity?: boolean; overrideShakeout?: boolean }) => {
    if (liveMode && testId) {
      if (startInFlightRef.current) return
      startInFlightRef.current = true
      setStartPending(true)
      const sendCapacityOverride = Boolean(options?.overrideCapacity)
      const sendShakeoutOverride = Boolean(options?.overrideShakeout || (options?.overrideCapacity && (Boolean(startShakeoutConflict) || runStatus === 'SHAKEOUT_REVIEW')))
      try {
        const startOptions = sendCapacityOverride || sendShakeoutOverride
          ? {
            ...(sendCapacityOverride ? { override_capacity_shortfall: true } : {}),
            ...(sendShakeoutOverride ? { override_script_shakeout_failure: true } : {}),
          }
          : undefined
        const response = await api.startTest(testId, startOptions)
        if (currentRunRef.current !== testId) return
        setStartCapacityConflict(null)
        setStartShakeoutConflict(null)
        setShakeoutBannerDismissed(false)
        if (response.status === 'pending') {
          const pendingReason = response.test?.pending_reason || response.message || 'Run is waiting for project capacity.'
          setLiveTest(prev => prev ? {
            ...prev,
            status: 'PENDING',
            pending_reason: pendingReason || prev.pending_reason,
            pending_since: prev.pending_since || new Date().toISOString(),
          } : prev)
          setState(prev => ({ ...prev, feedback: pendingReason }))
          return
        }
        setLiveTest(prev => response.test || (prev ? { ...prev, status: 'INITIALIZING' } : prev))
        setState(prev => ({ ...prev, feedback: 'Start requested. Run is initializing.' }))
      } catch (error: unknown) {
        if (currentRunRef.current !== testId) return
        if (error instanceof ApiError && error.code === 'capacity_shortfall') {
          const capacityAdvisory = typeof error.payload === 'object' && error.payload !== null && 'capacity_advisory' in error.payload
            ? (error.payload as { capacity_advisory?: CapacityAdvisory }).capacity_advisory
            : undefined
          const message = getErrorMessage(error, 'Available project load generator capacity is below this run’s projected target.')
          setStartCapacityConflict({ advisory: capacityAdvisory || displayTest.capacity_advisory, message })
          setState(prev => ({ ...prev, feedback: message }))
          return
        }
        if (error instanceof ApiError && error.code === 'script_shakeout_failed') {
          const report = typeof error.payload === 'object' && error.payload !== null && 'script_shakeout' in error.payload
            ? (error.payload as { script_shakeout?: ScriptShakeoutReport }).script_shakeout
            : undefined
          setStartCapacityConflict(null)
          setStartShakeoutConflict(report || null)
          setShakeoutBannerDismissed(false)
          const message = getErrorMessage(error, 'Script shakeout failed; full load test has not started.')
          setLiveTest(prev => prev ? {
            ...prev,
            status: 'SHAKEOUT_REVIEW',
            script_shakeout: true,
            error: report?.summary || message,
          } : prev)
          setState(prev => ({ ...prev, feedback: message }))
          return
        }
        setState(prev => ({ ...prev, feedback: getErrorMessage(error, 'Unable to start test') }))
      } finally {
        startInFlightRef.current = false
        if (currentRunRef.current === testId) setStartPending(false)
      }
      return
    }
    setRunStatus('RUNNING', 'Run started from the command center.')
  }

  const togglePause = async () => {
    if (liveMode && testId) {
      try {
        if (runStatus === 'PAUSED') {
          await api.resumeTest(testId)
          recordOptimisticChange('Run resumed', 'Soft pause gate released between actions')
          updateLiveStatus('RUNNING', 'Run resumed. Soft pause gate released between actions.')
          return
        }
        await api.pauseTest(testId)
        recordOptimisticChange('Run paused', 'VUsers held at next action boundary')
        updateLiveStatus('PAUSED', 'Run paused at the next action boundary.')
      } catch (error: unknown) {
        if (currentRunRef.current !== testId) return
        setState(prev => ({ ...prev, feedback: getErrorMessage(error, 'Unable to change pause state') }))
      }
      return
    }

    if (runStatus === 'PAUSED') {
      recordOptimisticChange('Run resumed', 'Soft pause gate released between actions')
      setRunStatus('RUNNING', 'Run resumed. Soft pause gate released between actions.')
      return
    }
    recordOptimisticChange('Run paused', 'VUsers held at next action boundary')
    setRunStatus('PAUSED', 'Run paused at the next action boundary.')
  }

  const stopRun = async () => {
    if (liveMode && testId) {
      try {
        await api.stopTest(testId)
        recordOptimisticChange('Graceful stop requested')
        updateLiveStatus('STOPPING', 'Graceful stop requested. VUsers will finish the current action.')
      } catch (error: unknown) {
        if (currentRunRef.current !== testId) return
        setState(prev => ({ ...prev, feedback: getErrorMessage(error, 'Unable to stop test') }))
      }
      return
    }
    recordOptimisticChange('Graceful stop requested')
    setRunStatus('STOPPING', 'Graceful stop requested. VUsers will finish the current action.')
  }

  const abortRun = async () => {
    if (liveMode && testId) {
      try {
        await api.abortTest(testId)
        const nextStatus = runStatus === 'RUNNING' || runStatus === 'PAUSED' || runStatus === 'STOPPING'
          ? 'STOPPING'
          : 'ABORTED'
        recordOptimisticChange('Abort requested')
        updateLiveStatus(nextStatus, nextStatus === 'STOPPING'
          ? 'Abort requested. Waiting for generator teardown and finalization.'
          : 'Abort requested. Pre-start run cancelled.')
      } catch (error: unknown) {
        if (currentRunRef.current !== testId) return
        setState(prev => ({ ...prev, feedback: getErrorMessage(error, 'Unable to abort test') }))
      }
      return
    }
    recordOptimisticChange('Abort requested')
    setRunStatus('ABORTED', 'Abort requested. Prototype run state moved to aborted.')
  }

  const handleAdjustmentDraftChange = useCallback((draft: {
    targets: Record<string, number>
    transition: TargetTransitionMode
    rampDuration: string
  }) => {
    viewMemory.values.set('targetDrafts', draft.targets)
    setState(prev => ({
      ...prev,
      vuserTargets: draft.targets,
      targetTransitionMode: draft.transition,
      targetRampDuration: draft.rampDuration,
    }))
  }, [viewMemory])

  const toggleRightRailCollapsed = useCallback(() => {
    setRightRailCollapsed(prev => {
      const next = !prev
      writeStoredCommandCenterRightRailCollapsed(next)
      return next
    })
  }, [])

  const selectRailTab = useCallback((tab: CommandCenterRightRailTab) => {
    setActiveRailTab(tab)
    writeStoredCommandCenterRightRailTab(tab)
  }, [])

  const detailsTabInView = variant === 'grafana' && !rightRailCollapsed && activeRailTab === 'details'
  const graphWallVisible = !noRequestSamples && variant === 'grafana' && runStatus !== 'RESERVED' && runStatus !== 'QUEUED'

  useEffect(() => {
    if (!graphWallVisible) {
      pendingZoomSpanRef.current = {}
      setActiveGraphCursor(null)
      setHeldGraphCursor(null)
    }
  }, [graphWallVisible])

  useEffect(() => {
    if (!detailsTabInView) {
      setHeldGraphCursor(null)
    }
  }, [detailsTabInView])

  const handleGraphCursorChange = useCallback((cursor: GraphCursorState | null) => {
    setActiveGraphCursor(cursor)
    if (cursor !== null && detailsTabInView) {
      setHeldGraphCursor(cursor)
    }
  }, [detailsTabInView])

  const clearHeldGraphCursor = useCallback(() => {
    setActiveGraphCursor(null)
    setHeldGraphCursor(null)
  }, [])

  const handleChartMouseDown = useCallback((anchor?: ExecutionChartZoomAnchor) => {
    if (anchor) {
      pendingZoomSpanRef.current = { startMs: anchor.timestampMs, endMs: anchor.timestampMs }
    }
    onChartMouseDown(anchor)
  }, [onChartMouseDown])

  const handleChartMouseMove = useCallback((anchor?: ExecutionChartZoomAnchor) => {
    if (anchor && typeof pendingZoomSpanRef.current.startMs === 'number') {
      pendingZoomSpanRef.current = { ...pendingZoomSpanRef.current, endMs: anchor.timestampMs }
    }
    onChartMouseMove(anchor)
  }, [onChartMouseMove])

  const handleChartZoom = useCallback(() => {
    const span = pendingZoomSpanRef.current
    pendingZoomSpanRef.current = {}
    if (isDistinctChartZoomSpan(span)) {
      clearHeldGraphCursor()
    }
    onZoom()
  }, [clearHeldGraphCursor, onZoom])

  const handleChartResetZoom = useCallback(() => {
    pendingZoomSpanRef.current = {}
    clearHeldGraphCursor()
    onResetZoom()
  }, [clearHeldGraphCursor, onResetZoom])

  const handleChartTimeRangeChange = useCallback((nextRange: ExecutionChartTimeRange) => {
    pendingZoomSpanRef.current = {}
    clearHeldGraphCursor()
    onTimeRangeChange(nextRange)
  }, [clearHeldGraphCursor, onTimeRangeChange])

  const selectError = (errorId: string) => {
    const error = errorPatterns.find(pattern => pattern.id === errorId)
    handleTableTabChange('errors')
    setSelectedEvidenceId('')
    if (variant === 'ops' && activeRailTab === 'help') {
      selectRailTab('details')
    }
    setState(prev => ({
      ...prev,
      selectedErrorId: errorId,
      feedback: error ? `Drill-down selected: ${error.title}` : prev.feedback,
    }))
  }

  const setExpandedChartForVariant = (value: string | null) => {
    setExpandedCharts(prev => ({ ...prev, [variant]: value }))
    setState(prev => ({
      ...prev,
      feedback: value ? 'Runtime graph expanded.' : 'Runtime graph collapsed.',
    }))
  }

  const changeVariant = (nextVariant: VariantId) => {
    const nextRouteView: CommandCenterRouteView | undefined = nextVariant === 'grafana' ? 'wall' : undefined
    if (nextVariant !== variant) {
      const scroller = pageRef.current?.closest<HTMLElement>('.main-content')
      if (scroller && scroller.scrollTop !== 0) {
        scroller.scrollTop = 0
      }
    }
    setVariant(nextVariant)
    appliedRouteViewRef.current = nextRouteView
    onRouteViewChange?.(nextRouteView)
    setActiveGraphCursor(null)
    setHeldGraphCursor(null)
  }

  const toggleGraphWallGroup = (groupKey: string) => {
    setGraphWallGroupVisibility(prev => ({
      ...prev,
      [groupKey]: prev[groupKey] === false,
    }))
  }

  const currentHash = currentHashProp ?? (typeof window !== 'undefined' ? window.location.hash : '')
  const adjustRunSupported = (liveMode || prototypeMode) && !historicalRun && !(hasLiveRoute && !liveMode)
  const adjustRunDisabledReason = !adjustRunSupported
    ? undefined
    : runControlsReadOnlyReason
      ? runControlsReadOnlyReason
      : displayTest.termination_mode === 'iterations'
        ? 'Iteration-based runs end when their iterations complete.'
        : runStatus === 'PAUSED'
          ? 'Resume the run to adjust load or duration.'
          : runStatus !== 'RUNNING'
            ? 'Wait for the run to enter RUNNING to adjust load or duration.'
            : undefined
  const canAdjustRunNow = adjustRunSupported && !adjustRunDisabledReason

  return (
    <CommandViewMemoryContext.Provider key={viewMemory.testId} value={viewMemory.values}>
    <CommandMetricBasisContext.Provider value={metricBasis}>
    <div ref={pageRef} className="page command-center-page">
      {emptyMode ? (
        <CommandCenterOverview
          key={discoveryScopeKey}
          {...overviewActions}
          scopeLabel={scopeLabel}
          scopeReady={Boolean(projectId)}
          releaseId={releaseId}
          onOpenResults={onOpenResults}
          runs={liveRunOptions}
          loading={discoveringRuns}
          error={discoveryError}
          updatedAt={discoveryUpdatedAt}
          onRefresh={() => setDiscoveryRetry(value => value + 1)}
          onSelectRun={onSelectRun || setAutoSelectedTestId}
        />
      ) : (
        <>
      {onSelectRun && <nav className="command-run-switcher" aria-label="Switch active run">
        {onOpenOverview ? (
          <a
            href={preserveWorkspaceScopeHref('#/command-center', currentHash)}
            className="btn btn-secondary"
            onClick={event => {
              if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
              event.preventDefault()
              onOpenOverview()
            }}
          >
            All active runs
          </a>
        ) : (
          <a href={preserveWorkspaceScopeHref('#/command-center', currentHash)} className="btn btn-secondary">All active runs</a>
        )}
        <label>Current run<select aria-label="Current run" value={testId || ''} onChange={event => onSelectRun(event.target.value)}>
          {!liveRunOptions.some(run => run.id === testId) && <option value={testId || ''}>{displayTest.name} · {displayTest.ref_key || testId}</option>}
          {liveRunOptions.map(run => <option key={run.id} value={run.id}>{run.name} · {run.ref_key || run.id} · {liveMode && run.id === testId ? runStatus : run.status}</option>)}
        </select></label>
        {typeof displayTest.execution_slot === 'number' && <span className="pill-badge">{`Slot ${displayTest.execution_slot}${displayTest.owner_controller_id ? ` · ${displayTest.owner_controller_id}` : ''}`}</span>}
        {discoveryError && <span role="alert">Run list is stale. <button type="button" className="btn btn-secondary" onClick={() => setDiscoveryRetry(value => value + 1)}>Retry active runs</button></span>}
      </nav>}
      <RunControlShelf
        active={active}
        test={displayTest}
        status={runStatus}
        remainingSeconds={remainingSeconds}
        totalCurrent={totalCurrent}
        totalTarget={targetMode === 'tps' && runStatus !== 'QUEUED' && runStatus !== 'RESERVED' ? shelfGoalTarget : totalTarget}
        targetMode={targetMode}
        goalGapPct={engineGoalGap}
        errorPct={noRequestSamples ? undefined : wholeTestErrorPercent(displayTest.live_metrics, groups, metricPopulation)}
        errorLabel={errorRateHeader(metricBasis)}
        noRequestSamples={noRequestSamples}
        highestErrorGroup={noRequestSamples ? undefined : highestGroupErrorRate(groups)}
        throughput={browserOnly ? runJourneys : runSummaryRate}
        throughputText={browserOnly
          ? runJourneys === undefined ? MISSING_VALUE : undefined
          : browserPageRequestRate !== undefined ? `${formatNumber(runSummaryRate, 1)} · ${formatNumber(browserPageRequestRate, 1)} from browser pages` : undefined}
        throughputLabel={browserOnly ? `Journeys/min (${JOURNEY_RATE_WINDOW})` : rateHeader(metricBasis)}
        throughputUnit={browserOnly ? 'Journeys/min' : throughputLabel(metricBasis.throughputPopulation)}
        // Average and P95 from the same metrics window, so P95 never reads below the average.
        responseAvgMs={displayTest.live_metrics?.avg_response_ms}
        responseP95Ms={displayTest.live_metrics?.p95_ms}
        feedback={feedback}
        liveStreamState={liveMode ? liveStreamState : undefined}
        onObservationStateChange={liveMode ? setObservationState : undefined}
        eventStream={eventStream}
        activeAlertCount={scopedThresholdAlerts.filter(alert => alert.active).length}
        onAcknowledgeAlert={onAcknowledgeThresholdAlert}
        onAcknowledgeAllAlerts={acknowledgeAllThresholdAlerts}
        onInspectError={(errorId) => { if (variant !== 'ops') changeVariant('ops'); selectError(errorId) }}
        onViewInfrastructure={() => { if (variant !== 'ops') changeVariant('ops'); handleTableTabChange('infrastructure') }}
        onViewMetricSlas={() => { if (variant !== 'ops') changeVariant('ops'); handleTableTabChange('metric_slas') }}
        historicalRun={historicalRun || (hasLiveRoute && !liveMode)}
        onStart={confirmRunAction('start', () => startRun())}
        onContinueShakeout={liveMode && !historicalRun ? () => { void startRun({ overrideShakeout: true }) } : undefined}
        // One button, two directions: confirm whichever one it is about to do.
        onPauseResume={runStatus === 'PAUSED' ? confirmRunAction('resume', togglePause) : confirmRunAction('pause', togglePause, pauseDurationNote(displayTest))}
        onStop={confirmRunAction('stop', stopRun)}
        onAbort={confirmRunAction('abort', abortRun)}
        onOpenExecution={testId && onOpenExecution ? () => onOpenExecution(testId) : undefined}
        onOpenScenario={displayTest.scenario_id && onOpenScenario ? () => onOpenScenario(displayTest.scenario_id!, displayTest.project_id || projectId) : undefined}
        onOpenTestNotes={testId ? () => setShowNotes(true) : undefined}
        onChangeDuration={adjustRunSupported ? () => setShowRuntimeAdjustment(true) : undefined}
        changeDurationDisabled={showRuntimeAdjustment || pendingAction !== null || Boolean(adjustRunDisabledReason)}
        adjustRunDisabledReason={adjustRunDisabledReason}
        startPending={startPending}
        readOnlyReason={runControlsReadOnlyReason}
        onCreateQueuedCopy={queuedRevisionScope ? () => { void queuedRevision.open() } : undefined}
        queuedCopyLoading={queuedRevision.loading}
      />
      {calibrating && goalCalibrationProgress && <GoalCalibrationBanner progress={goalCalibrationProgress} />}
      {liveMode && !historicalRun && !runControlsReadOnlyReason && startCapacityConflict && ['QUEUED', 'PENDING', 'RESERVED', 'SHAKEOUT_REVIEW'].includes(runStatus) && (
        <section className="command-conflict-alert" role="alert" aria-label="Capacity shortfall start warning">
          <strong>Projected capacity shortfall</strong>
          <p>{startCapacityConflict.message}{startCapacityConflict.advisory ? ` (${formatNumber(startCapacityConflict.advisory.total_vusers)} projected VUsers)` : ''}</p>
          <div className="command-conflict-actions">
            <button type="button" className="btn btn-sm btn-danger" disabled={startPending} onClick={() => { void startRun({ overrideCapacity: true }) }}>Start anyway</button>
            <button type="button" className="btn btn-sm btn-secondary" disabled={startPending} onClick={() => setStartCapacityConflict(null)}>Cancel</button>
          </div>
        </section>
      )}
      {liveMode && !historicalRun && !runControlsReadOnlyReason && !shakeoutBannerDismissed && (startShakeoutConflict || runStatus === 'SHAKEOUT_REVIEW') && (
        <section className="command-conflict-alert" role="alert" aria-label="Shakeout review">
          <strong>Shakeout review required</strong>
          <p>{startShakeoutConflict?.summary || displayTest.error || 'One or more script shakeout checks failed before full load started.'}</p>
          <div className="command-conflict-actions">
            <button type="button" className="btn btn-sm btn-danger" disabled={startPending} onClick={() => { void startRun({ overrideShakeout: true }) }}>Continue into full load</button>
            <button type="button" className="btn btn-sm btn-secondary" disabled={startPending} onClick={() => { setStartShakeoutConflict(null); setShakeoutBannerDismissed(true) }}>Dismiss</button>
          </div>
        </section>
      )}
      {queuedRevision.error && <div className="settings-inline-error" role="alert">{queuedRevision.error}</div>}
      {active && queuedRevision.snapshot && (
        <LazyLoadBoundary dialog title="The queued-run scenario editor could not be loaded." onDismiss={queuedRevision.close}>
          <Suspense fallback={<LoadingState what="queued-run editor" className="" />}>
            <TestExecutionScenarioEditor key={queuedRevision.incarnation} open test={queuedRevision.snapshot} onClose={queuedRevision.close} onSelectTest={queuedRevision.created} />
          </Suspense>
        </LazyLoadBoundary>
      )}
      {active && pendingAction && (
        <ConfirmRunActionModal
          action={pendingAction}
          runName={displayTest.name}
          runRef={displayTest.ref_key}
          detail={pendingDetail}
          onConfirm={onConfirmRunAction}
          onCancel={onCancelRunAction}
        />
      )}
      {active && showNotes && testId && (
        <TestNotesDialog
          testId={testId}
          testName={displayTest.name}
          onClose={() => {
            setShowNotes(false)
            setRunContextRefreshNonce(n => n + 1)
          }}
        />
      )}
      {active && showRuntimeAdjustment && !visibleGroupSettingsDialog?.resumeRuntimeAdjustment && (liveMode || prototypeMode) && runStatus === 'RUNNING' && (
        <RuntimeAdjustmentDialog
          key={displayTest.id}
          test={displayTest}
          liveGroups={groups}
          rateColumnLabel={rateHeader(metricBasis)}
          errorColumnLabel={errorRateHeader(metricBasis)}
          guardrailNote={targetMode === 'tps' ? runVuserGuardrail(groups[0]) : undefined}
          initialStagedTargets={state.vuserTargets}
          initialTransition={state.targetTransitionMode}
          initialRampDuration={state.targetRampDuration}
          prototypeMode={prototypeMode}
          onDraftStateChange={handleAdjustmentDraftChange}
          onOpenGroupSettings={liveMode && testId ? (group, kind) => openGroupSettings(group, kind, { fromRuntimeAdjustment: true }) : undefined}
          onEditScript={onEditScript ? (scriptId) => onEditScript(scriptId, displayTest.project_id || projectId) : undefined}
          returnFocusSelector='[data-command-action="change-duration"]'
          onClose={() => setShowRuntimeAdjustment(false)}
          onApplied={(result, appliedTransition) => {
            if (liveMode) {
              setLiveTest(current => {
                if (!current) return current
                const goalTargets = { ...current.goal_targets }
                for (const adjusted of result.groups) {
                  if (adjusted.target_tps !== undefined) {
                    goalTargets[adjusted.name] = { group: adjusted.name, target_tps: adjusted.target_tps }
                  }
                }
                const nextVuserRamps = { ...current.vuser_ramps }
                for (const adjusted of result.groups) {
                  if (appliedTransition === 'immediate' || adjusted.runtime_state !== 'ramping') {
                    delete nextVuserRamps[adjusted.name]
                  } else if (nextVuserRamps[adjusted.name]) {
                    nextVuserRamps[adjusted.name] = {
                      ...nextVuserRamps[adjusted.name],
                      target_vusers: adjusted.target_vusers,
                    }
                  }
                }
                const updatedGroups = current.groups.map(group => {
                  const adjusted = result.groups.find(candidate => candidate.name === group.name)
                  return adjusted ? {
                    ...group,
                    target_duration: adjusted.target_duration,
                    effective_end_at: adjusted.effective_end_at,
                    runtime_state: adjusted.runtime_state,
                    vusers: adjusted.target_vusers,
                  } : group
                })
                const adjustedTps = Object.fromEntries(result.groups.flatMap(adjusted => adjusted.target_tps !== undefined ? [[adjusted.name, adjusted.target_tps]] : []))
                return withLiveGoalTargets({
                  ...current,
                  duration: result.impact.scenario_duration,
                  total_vusers: updatedGroups.reduce((total, group) => total + group.vusers, 0),
                  groups: updatedGroups,
                  vuser_ramps: Object.keys(nextVuserRamps).length > 0 ? nextVuserRamps : undefined,
                  goal_targets: Object.keys(goalTargets).length > 0 ? goalTargets : current.goal_targets,
                  goal_config: current.goal_config && Object.keys(goalTargets).length > 0 ? {
                    ...current.goal_config,
                    target_average_tps: Object.values(goalTargets).reduce((total, target) => total + target.target_tps, 0),
                  } : current.goal_config,
                }, adjustedTps)
              })
            }
            const nextTargets = runtimeAdjustmentTargets(result.groups)
            viewMemory.values.set('targetDrafts', nextTargets)
            recordOptimisticChange(
              `Adjusted run to ${result.impact.scenario_duration}`,
              `Peak ${result.impact.peak_vusers.toLocaleString()} VUsers · ${result.groups.map(g => `${g.name}: ${g.target_tps !== undefined ? `${g.target_tps} TPS` : `${g.target_vusers} VU`}`).join(', ')}`,
            )
            setRunContextRefreshNonce(n => n + 1)
            setState(previous => ({
              ...previous,
              vuserTargets: {
                ...previous.vuserTargets,
                ...nextTargets,
              },
              feedback: `Runtime adjusted to ${result.impact.scenario_duration}; peak load ${result.impact.peak_vusers.toLocaleString()} VUsers.`,
            }))
          }}
        />
      )}
      {active && visibleGroupSettingsDialog && testId && liveMode && visibleGroupSettingsDialog.kind === 'runtime-settings' && (
        <GroupRuntimeSettingsDialog
          key={visibleGroupSettingsDialog.plannedOwner ? `${visibleGroupSettingsDialog.plannedOwner.scope}:${visibleGroupSettingsDialog.plannedOwner.token.generation}` : undefined}
          testId={testId}
          groupName={visibleGroupSettingsDialog.group}
          returnFocusSelector={visibleGroupSettingsDialog.resumeRuntimeAdjustment ? undefined : groupActionsSelector(visibleGroupSettingsDialog.group)}
          onClose={() => {
            const owner = visibleGroupSettingsDialog.plannedOwner
            if (owner && (plannedSettingsScopeRef.current !== owner.scope || plannedSettingsTokenRef.current !== owner.token)) return
            setGroupSettingsDialog(null)
          }}
          onSaved={result => {
            const owner = visibleGroupSettingsDialog.plannedOwner
            if (owner && (plannedSettingsScopeRef.current !== owner.scope || plannedSettingsTokenRef.current !== owner.token)) return
            handleGroupRuntimeSettingsSaved(result)
          }}
        />
      )}
      {active && visibleGroupSettingsDialog && testId && liveMode && visibleGroupSettingsDialog.kind === 'parameters' && (
        <RunInputsDialog
          testId={testId}
          focusGroup={visibleGroupSettingsDialog.group}
          canManage={canManageTests}
          returnFocusSelector={visibleGroupSettingsDialog.resumeRuntimeAdjustment ? undefined : groupActionsSelector(visibleGroupSettingsDialog.group)}
          onClose={() => setGroupSettingsDialog(null)}
          onSaved={handleRunInputsSaved}
        />
      )}
      {historicalRun && (
        <CommandCenterHistoricalBanner
          status={runStatus}
          archiveReady={Boolean(displayTest.archive)}
          archiveFinalizationTimedOut={archiveFinalizationTimedOut}
          archiveCheckPending={archiveCheckPending}
          archiveCheckError={archiveCheckError}
          onCheckArchive={() => { void checkCommandCenterArchiveAgain() }}
          onOpenArchive={testId && (onOpenArchive || onOpenExecution) ? () => (onOpenArchive || onOpenExecution)?.(testId) : undefined}
          onOpenResults={onOpenResults}
          testId={testId}
          onOpenRootCause={testId && onOpenRootCause ? () => onOpenRootCause(testId) : undefined}
        />
      )}
      {liveMode && testId && (
        routeTab === 'live-tables'
        || displayTest.data_pools?.some(binding => binding.access_mode === 'live')
        || displayTest.groups?.some(g => (g.declared_live_tables?.length ?? 0) > 0)
      ) && (
        <CommandCenterLiveTables
          testId={testId}
          projectId={displayTest.project_id || projectId}
          returnTo={currentHash}
          runStatus={runStatus}
          allowInlineExpand
          defaultExpanded={routeTab === 'live-tables'}
        />
      )}
      {liveMode && browserGroups.length > 0 && (
        <CommandCenterBrowserGroups
          testId={!initialTest || initialTest.id !== testId ? testId : undefined}
          groups={browserGroups}
          metrics={displayTest.live_metrics}
          rateWindow={metricBasis.rateWindow}
          requestsCounted={metricPopulation === 'requests'}
          inRunRequestRate={browserPageRequestRate !== undefined}
          onOpenScenarioSettings={displayTest.scenario_id && onOpenScenario ? () => onOpenScenario(displayTest.scenario_id!, displayTest.project_id || projectId) : undefined}
        />
      )}

      {liveMode && !historicalRun && runStatus === 'RUNNING' && <CommandCenterDeviceOpeningNote test={displayTest} />}
      {noRequestSamples && runStatus !== 'RESERVED' && runStatus !== 'QUEUED' && <section className="command-panel" aria-label="No request samples"><h3>No request samples</h3><p>Response times, throughput and error rates are unavailable until requests are captured. Load values describe VUser allocation; they do not establish workload execution.</p><LoadModelPanel runId={testId} groups={groups} test={displayTest} runStatus={runStatus} history={liveMode ? localMetricsHistory : []} /></section>}
      {noRequestSamples && runStatus !== 'RESERVED' && runStatus !== 'QUEUED' && <NoRequestSamplesMetricSlas status={metricSlaStatus} />}
      {noRequestSamples && runStatus !== 'RESERVED' && runStatus !== 'QUEUED' && (
        <NoRequestSamplesDiagnostics
          testId={testId}
          test={displayTest}
          projectId={displayTest.project_id || projectId}
          metrics={displayTest.live_metrics}
          history={chartData}
          runFinished={historicalRun}
          canManageTests={canManageTests}
          judgedMetricSlas={judgedSlas}
          defaultOpen={routeTab === 'diagnostics' || activeTableTab === 'diagnostics'}
        />
      )}
      {(!noRequestSamples || runStatus === 'RESERVED' || runStatus === 'QUEUED') && (variant === 'ops' || runStatus === 'RESERVED' || runStatus === 'QUEUED') && (
        <OpsCockpitView
          active={active}
          runId={testId}
          projectId={displayTest.project_id || projectId}
          runFinished={historicalRun}
          canManageTests={canManageTests}
          judgedMetricSlas={judgedSlas}
          routeTab={routeTab}
          variant={variant}
          onVariantChange={changeVariant}
          groups={groups}
          test={displayTest}
          testGroups={displayTest.groups}
          metrics={displayTest.live_metrics}
          metricsHistory={liveMode ? localMetricsHistory : []}
          errorPatterns={errorPatterns}
          selectedError={selectedError}
          selectedErrorEvidence={selectedErrorEvidence}
          selectedEvidenceId={selectedEvidenceId}
          onEvidenceSelect={setSelectedEvidenceId}
          activeTableTab={activeTableTab}
          onTableTabChange={handleTableTabChange}
          evidenceLoading={Boolean(selectedError && evidenceLoadingKey === selectedEvidenceCacheKey)}
          evidenceError={evidenceError}
          runStatus={runStatus}
          metricSlaStatus={metricSlaStatus}
          eventStream={eventStream}
          onAcknowledgeAlert={onAcknowledgeThresholdAlert}
          onAcknowledgeAllAlerts={acknowledgeAllThresholdAlerts}
          onOpenAdjustRun={canAdjustRunNow ? () => setShowRuntimeAdjustment(true) : undefined}
          onOpenTestNotes={testId ? () => setShowNotes(true) : undefined}
          onErrorSelect={selectError}
          onOpenGroupSettings={liveMode && testId ? openGroupSettings : undefined}
          onEditScript={onEditScript ? (scriptId) => onEditScript(scriptId, displayTest.project_id || projectId) : undefined}
          onOpenPlannedGroupSettings={plannedSettingsScope ? openPlannedGroupSettings : undefined}
          rightRailCollapsed={rightRailCollapsed}
          onToggleRightRailCollapsed={toggleRightRailCollapsed}
          activeRailTab={activeRailTab}
          onSelectRailTab={selectRailTab}
          currentHash={currentHash}
        />
      )}
      {graphWallVisible && (
        <GrafanaWallView
          runId={testId}
          variant={variant}
          onVariantChange={changeVariant}
          groups={groups}
          testGroups={displayTest.groups}
          chartGroups={graphWallGroups}
          scheduledRunSeconds={scheduledRunSeconds}
          groupVisibility={graphWallGroupVisibility}
          onGroupVisibilityToggle={toggleGraphWallGroup}
          metrics={displayTest.live_metrics}
          chartData={chartData}
          routeLatencyTargetNames={archiveRouteLatencyTargetNames}
          groupScopedChartData={graphScopedChartData}
          groupScopedMetrics={graphScopedMetrics}
          prometheusGraphs={prometheusGraphs}
          prometheusAvailable={prometheusAvailable}
          prometheusLoading={prometheusLoading}
          prometheusError={prometheusError}
          importedDashboards={importedDashboards}
          importedDashboardsAvailable={importedDashboardsAvailable}
          importedDashboardsLoading={importedDashboardsLoading}
          importedDashboardsError={importedDashboardsError}
          expandedChart={expandedCharts.grafana}
          onExpandedChartChange={setExpandedChartForVariant}
          onChartMouseDown={handleChartMouseDown}
          onChartMouseMove={handleChartMouseMove}
          onZoom={handleChartZoom}
          onResetZoom={handleChartResetZoom}
          showRefArea={showRefArea}
          refAreaLeft={refAreaLeft}
          refAreaEnd={refAreaEnd}
          timeRange={timeRange}
          onTimeRangeChange={handleChartTimeRangeChange}
          activeCursor={activeGraphCursor ?? (detailsTabInView ? heldGraphCursor : null)}
          onActiveCursorChange={handleGraphCursorChange}
          suppressCursorOverlay={detailsTabInView}
          isCursorHeld={detailsTabInView && activeGraphCursor === null && heldGraphCursor !== null}
          onClearHeldCursor={clearHeldGraphCursor}
          rightRailCollapsed={rightRailCollapsed}
          onToggleRightRailCollapsed={toggleRightRailCollapsed}
          activeRailTab={activeRailTab}
          onSelectRailTab={selectRailTab}
          currentHash={currentHash}
          errorPatterns={errorPatterns}
          selectedError={selectedError}
          runStatus={runStatus}
          metricSlaStatus={metricSlaStatus}
          totalDurationSeconds={totalDurationSeconds}
          remainingSeconds={remainingSeconds}
          onErrorSelect={selectError}
          renderGoalComparison={goalRunCalibrated || displayTest.traffic_profile ? renderGraphWallGoalComparison : undefined}
        />
      )}
        </>
      )}
    </div>
    </CommandMetricBasisContext.Provider>
    </CommandViewMemoryContext.Provider>
  )
}

type CommandViewMemory = Map<string, unknown>
const CommandViewMemoryContext = createContext<CommandViewMemory | null>(null)

function useCommandViewState<T,>(key: string, initial: T) {
  const memory = useContext(CommandViewMemoryContext)
  const [value, setValue] = useState<T>(() => memory?.has(key) ? memory.get(key) as T : initial)
  useEffect(() => { memory?.set(key, value) }, [key, memory, value])
  return [value, setValue] as const
}

interface RunControlShelfProps {
  noRequestSamples?: boolean
  test: TestSummary
  status: TestStatus
  remainingSeconds: number
  totalCurrent: number
  totalTarget: number
  /** A goal run's gap over the engine's goal window: positive under target, negative over. */
  goalGapPct?: number
  targetMode: CommandGroup['targetMode']
  errorPct?: number
  /** Names the error rate's population and basis, e.g. "Request error rate (run to date)". */
  errorLabel: string
  highestErrorGroup?: { name: string; errorPct: number }
  throughput?: number
  /** Names the throughput's population and window, e.g. "Requests/s (10 s avg)". */
  throughputLabel: string
  /** The throughput's unit alone ("Requests/s" or "TPS"), for the compact row. */
  throughputUnit: string
  /** Shown in place of the formatted throughput, e.g. a dash before it is measured or the browser pages' share. */
  throughputText?: string
  /** Average and P95 transaction response time (ms) from the latest metrics window. */
  responseAvgMs?: number
  responseP95Ms?: number
  feedback: string
  liveStreamState?: 'connected' | 'connecting' | 'disconnected'
  onObservationStateChange?: (state: LiveObservationState) => void
  eventStream: RunEventStreamSnapshot
  activeAlertCount: number
  onAcknowledgeAlert?: (key: string) => void
  onAcknowledgeAllAlerts?: () => void
  onInspectError?: (errorId: string) => void
  onViewInfrastructure?: () => void
  onViewMetricSlas?: () => void
  historicalRun?: boolean
  onStart: () => void
  onContinueShakeout?: () => void
  onPauseResume: () => void
  onStop: () => void
  onAbort: () => void
  onOpenExecution?: () => void
  onOpenScenario?: () => void
  onOpenTestNotes?: () => void
  onChangeDuration?: () => void
  changeDurationDisabled?: boolean
  adjustRunDisabledReason?: string
  startPending?: boolean
  /** Why this role cannot control the run; the controls stay visible but disabled. */
  readOnlyReason?: string
  onCreateQueuedCopy?: () => void
  queuedCopyLoading?: boolean
  active?: boolean
}

function RunControlShelf({
  test,
  status,
  remainingSeconds,
  totalCurrent,
  totalTarget,
  targetMode,
  errorPct,
  errorLabel,
  highestErrorGroup,
  throughput,
  throughputLabel: throughputMetricLabel,
  throughputUnit,
  throughputText,
  responseAvgMs,
  responseP95Ms,
  feedback,
  liveStreamState,
  onObservationStateChange,
  eventStream,
  activeAlertCount,
  onAcknowledgeAlert,
  onAcknowledgeAllAlerts,
  onInspectError,
  onViewInfrastructure,
  onViewMetricSlas,
  historicalRun = false,
  onStart,
  onContinueShakeout,
  onPauseResume,
  onStop,
  onAbort,
  onOpenExecution,
  onOpenScenario,
  onOpenTestNotes,
  onChangeDuration,
  changeDurationDisabled = false,
  adjustRunDisabledReason,
  startPending = false,
  readOnlyReason,
  onCreateQueuedCopy,
  queuedCopyLoading = false,
  noRequestSamples = false,
  goalGapPct,
  active = true,
}: RunControlShelfProps) {
  const readOnly = Boolean(readOnlyReason)
  const readOnlyNoteId = readOnly ? `command-controls-readonly-${test.id}` : undefined
  const adjustDisabledNoteId = useId()
  const [alertsOpen, setAlertsOpen] = useState(false)
  const [alertsPos, setAlertsPos] = useState<{ left: number; top: number } | null>(null)
  const alertsBtnRef = useRef<HTMLButtonElement | null>(null)
  const compactAlertsBtnRef = useRef<HTMLButtonElement | null>(null)
  const alertsPopoverRef = useRef<HTMLDivElement | null>(null)
  const terminal = status === 'ABORTED' || status === 'STOPPING' || status === 'COMPLETE' || status === 'FAILED'
  // Abort must stay available during STOPPING so a wedged graceful stop can still be escalated.
  const fullyTerminal = status === 'ABORTED' || status === 'COMPLETE' || status === 'FAILED'
  const canStart = status === 'QUEUED' || status === 'RESERVED'
  // The run's own clock, as the engine counts it: paused time is left out
  // (the run makes it up). An unrecorded start shows 0s rather than NaN.
  const elapsedSeconds = runActiveSeconds(test) ?? 0
  const canPauseResume = status === 'RUNNING' || status === 'PAUSED'
  const canStop = status === 'RUNNING' || status === 'INITIALIZING' || status === 'PAUSED'
  // A goal run's target is throughput, so its load pill counts VUsers alone
  // and its throughput pill carries the target and the gap to it.
  const goalRun = targetMode === 'tps'
  const loadValue = canStart ? `${formatNumber(totalTarget)} ${goalRun ? 'TPS' : 'VU'} · Not started` : noRequestSamples && !test.live_metrics ? `No samples / ${formatNumber(totalTarget)} ${goalRun ? 'TPS' : 'VU'}` : goalRun
    ? `${formatNumber(totalCurrent)} VU`
    : `${formatNumber(totalCurrent)} / ${formatNumber(totalTarget)} VU`
  const goalGap = goalRun && !canStart && !noRequestSamples ? goalGapPct ?? throughputGapToTarget(throughput, totalTarget) : undefined
  const goalGapText = formatGapToTarget(goalGap)
  const clockValue = test.termination_mode === 'iterations' ? formatRunClock(elapsedSeconds) : `${formatRunClock(elapsedSeconds)} · ${formatRunClock(remainingSeconds)}`
  const errorValue = canStart || noRequestSamples ? 'No samples' : formatOptionalPercent(errorPct)
  const throughputValue = canStart ? 'Not started' : noRequestSamples ? 'No samples' : goalRun
    ? `${formatNumber(throughput ?? 0, 1)} of ${formatNumber(totalTarget, 1)}${goalGapText ? ` · ${goalGapText}` : ''}`
    : throughputText ?? formatNumber(throughput ?? 0, 1)
  const showThroughput = throughput !== undefined || throughputText !== undefined
  // The compact row names each value by the label of its pill.
  const loadLabel = canStart ? 'Planned load' : goalRun ? 'Active VUsers' : 'Observed / target load'
  const clockLabel = test.termination_mode === 'iterations' ? 'Elapsed' : 'Elapsed · remaining'
  const { shelfRef, stuck } = useStuckShelf()
  const unackCount = eventStream.unacknowledgedAlertCount
  const showAlertsPill = activeAlertCount > 0 || eventStream.items.length > 0

  useEffect(() => {
    setAlertsOpen(false)
  }, [test.id])

  useEffect(() => {
    if (!active || !showAlertsPill) {
      setAlertsOpen(false)
    }
  }, [active, showAlertsPill])

  useLayoutEffect(() => {
    if (!active || !alertsOpen) {
      setAlertsPos(null)
      return undefined
    }
    const updatePosition = () => {
      const anchor = stuck ? compactAlertsBtnRef.current : alertsBtnRef.current
      const rect = anchor?.getBoundingClientRect()
      const zoom = dashboardZoom()
      const popRect = alertsPopoverRef.current?.getBoundingClientRect()
      const maxViewportWidth = Math.max(200, window.innerWidth - 24 * zoom)
      const physicalWidth = popRect?.width || Math.min(520 * zoom, maxViewportWidth)
      const physicalHeight = popRect?.height || Math.min(window.innerHeight * 0.76, 620 * zoom)
      const placed = placeAtPoint(
        { x: rect ? rect.right - physicalWidth : 24 * zoom, y: rect ? rect.bottom + 6 * zoom : 80 * zoom },
        { width: physicalWidth, height: physicalHeight },
      )
      setAlertsPos({ left: placed.left / zoom, top: placed.top / zoom })
    }
    updatePosition()
    const handleScroll = (event: Event) => {
      const target = event.target
      if (target instanceof Node && alertsPopoverRef.current?.contains(target)) return
      updatePosition()
    }
    const resizeObserver = typeof ResizeObserver === 'undefined' || !alertsPopoverRef.current
      ? null
      : new ResizeObserver(updatePosition)
    if (resizeObserver && alertsPopoverRef.current) {
      resizeObserver.observe(alertsPopoverRef.current)
    }
    const rootStyleObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(updatePosition)
    if (rootStyleObserver) {
      rootStyleObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    }
    window.addEventListener('resize', updatePosition)
    window.addEventListener('scroll', handleScroll, true)
    return () => {
      resizeObserver?.disconnect()
      rootStyleObserver?.disconnect()
      window.removeEventListener('resize', updatePosition)
      window.removeEventListener('scroll', handleScroll, true)
    }
  }, [active, alertsOpen, stuck, eventStream.pinnedAlerts.length, eventStream.items.length])

  useEffect(() => {
    if (!active || !alertsOpen) return undefined
    if (alertsPopoverRef.current && !alertsPopoverRef.current.contains(document.activeElement)) {
      alertsPopoverRef.current.focus()
    }
    const handleOutside = (event: MouseEvent) => {
      const target = event.target
      if (!(target instanceof Node)) return
      if (alertsPopoverRef.current?.contains(target)) return
      if (alertsBtnRef.current?.contains(target) || compactAlertsBtnRef.current?.contains(target)) return
      setAlertsOpen(false)
    }
    const handleKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        if (document.querySelector('[aria-modal="true"]')) return
        event.preventDefault()
        event.stopPropagation()
        event.stopImmediatePropagation()
        setAlertsOpen(false)
        const anchor = stuck ? compactAlertsBtnRef.current : alertsBtnRef.current
        anchor?.focus()
      }
    }
    window.addEventListener('mousedown', handleOutside)
    window.addEventListener('keydown', handleKey, true)
    return () => {
      window.removeEventListener('mousedown', handleOutside)
      window.removeEventListener('keydown', handleKey, true)
    }
  }, [active, alertsOpen, stuck])

  const redactionDropped = test.script_sourced_redaction_dropped_groups || []
  const liveTableNote = test.live_metrics?.goal_status?.live_table_note

  return (
    <section ref={shelfRef} className={`command-control-shelf${stuck ? ' compact' : ''}`} aria-label="Command center run controls">
      <div className="command-run-identity">
        <StatusBadge status={status} />
        <div>
          <strong>{test.name}</strong>
          <div className="command-run-identity-meta">
            <span className="command-run-meta">
              {test.ref_key} / {test.termination_mode === 'iterations' ? 'Iteration completion' : `${test.duration} duration`} / {test.groups.length} groups
            </span>
            {onOpenScenario && (
              <button type="button" className="btn btn-ghost btn-sm command-run-scenario-btn" onClick={onOpenScenario}>
                Scenario
              </button>
            )}
          </div>
        </div>
      </div>

      {/* Scrolled down, the shelf is one row: the run, its load, rate, clock and errors, and its controls. */}
      {stuck ? <div className="command-run-compact-summary" role="group" aria-label="Run summary">
        <span title={loadLabel}><strong>Load</strong> {loadValue}</span>
        {showThroughput && <span title={throughputMetricLabel}><strong>{throughputUnit}</strong> {throughputValue}</span>}
        <span title="Transaction response (latest avg · P95)"><strong>P95</strong> {canStart || noRequestSamples ? 'No samples' : formatOptionalMs(responseP95Ms)}</span>
        <span title={clockLabel}><strong>Time</strong> {clockValue}</span>
        <span title={errorLabel} className={errorPct && errorPct > 0 ? 'danger' : undefined}><strong>Errors</strong> {errorValue}</span>
        {showAlertsPill && (
          <button
            ref={compactAlertsBtnRef}
            type="button"
            className={`btn btn-sm command-shelf-alerts-btn${unackCount > 0 ? ' has-unack' : ''}`}
            aria-expanded={alertsOpen}
            onClick={() => setAlertsOpen(prev => !prev)}
          >
            {unackCount > 0 ? `Alerts (${unackCount})` : `Events (${eventStream.items.length})`}
          </button>
        )}
      </div> : (
        <div className="command-run-stats" aria-label="Run summary">
          <MetricPill label={loadLabel} value={loadValue} tone="info" />
          {test.termination_mode === 'iterations' ? <><MetricPill label="Completed / expected iterations" value={`${test.live_metrics?.completed_iterations ?? 0} / ${test.groups.reduce((n,g) => n + g.vusers * (g.iterations || 0), 0)}`} /><MetricPill label={clockLabel} value={clockValue} /></> : <MetricPill label={clockLabel} value={clockValue} tone={!canStart && remainingSeconds <= 60 ? 'warning' : 'default'} />}
          {showThroughput && <MetricPill label={goalRun && !canStart ? `${throughputMetricLabel} / target` : throughputMetricLabel} value={throughputValue} tone={isOffTarget(goalGap) ? 'warning' : 'accent'} />}
          <MetricPill label="Transaction response (latest avg · P95)" value={canStart ? 'Not started' : noRequestSamples ? 'No samples' : `${formatOptionalMs(responseAvgMs)} · ${formatOptionalMs(responseP95Ms)}`} />
          <MetricPill label={errorLabel} value={errorValue} tone={errorPct && errorPct > 0 ? "danger" : "default"} />
          {test.groups.length > 1 && (
            <MetricPill
              label={`Highest ${lowerFirst(errorLabel)}`}
              value={canStart || noRequestSamples ? "No samples" : highestErrorGroup ? `${formatOptionalPercent(highestErrorGroup.errorPct)} · ${highestErrorGroup.name}` : errorPct && errorPct > 0 ? "No group data" : "No errors"}
              tone={highestErrorGroup ? "danger" : "default"}
            />
          )}
        </div>
      )}

      <div className="command-run-actions">
        {onOpenExecution && !historicalRun && (
          <button type="button" data-command-details className="btn btn-sm btn-ghost" onClick={onOpenExecution}>
            Advanced run details
          </button>
        )}
        {onOpenTestNotes && (
          <button type="button" className="btn btn-sm btn-ghost" onClick={onOpenTestNotes}>
            <NotesIcon />
            Run notes
          </button>
        )}
        {onCreateQueuedCopy && (
          <button type="button" className="btn btn-sm btn-secondary" onClick={onCreateQueuedCopy} disabled={queuedCopyLoading}>
            {queuedCopyLoading ? 'Loading queued source…' : 'Create revised queued copy'}
          </button>
        )}
        {onChangeDuration && (
          <button
            type="button"
            className="btn btn-sm btn-primary"
            data-command-action="change-duration"
            onClick={onChangeDuration}
            disabled={changeDurationDisabled || readOnly}
            title={adjustRunDisabledReason}
            aria-describedby={adjustRunDisabledReason ? adjustDisabledNoteId : readOnlyNoteId}
          >
            Adjust run
          </button>
        )}
        {!historicalRun && (
          <>
            {canStart && (
              <button type="button" className="btn btn-sm btn-success" onClick={onStart} disabled={readOnly || startPending} aria-describedby={readOnlyNoteId}>
                Start run
              </button>
            )}
            {status === 'SHAKEOUT_REVIEW' && onContinueShakeout && (
              <button type="button" className="btn btn-sm btn-danger" onClick={onContinueShakeout} disabled={readOnly || startPending} aria-describedby={readOnlyNoteId}>
                Continue full load
              </button>
            )}
            {canPauseResume && (
              <button type="button" className={`btn btn-sm ${status === 'PAUSED' ? 'btn-success' : 'btn-secondary'}`} onClick={onPauseResume} disabled={terminal || readOnly} aria-describedby={readOnlyNoteId}>
                {status === 'PAUSED' ? 'Resume' : 'Pause'}
              </button>
            )}
            {canStop && (
              <button type="button" className="btn btn-sm btn-secondary" onClick={onStop} disabled={terminal || readOnly} aria-describedby={readOnlyNoteId}>
                Stop
              </button>
            )}
            {!fullyTerminal && (
              <button type="button" className="btn btn-sm btn-danger" onClick={onAbort} disabled={fullyTerminal || readOnly} aria-describedby={readOnlyNoteId}>
                Abort
              </button>
            )}
          </>
        )}
      </div>

      {adjustRunDisabledReason && !readOnly && (
        <span className="sr-only" id={adjustDisabledNoteId}>{adjustRunDisabledReason}</span>
      )}
      {readOnlyReason && !historicalRun && <p className="command-control-readonly" id={readOnlyNoteId}>{readOnlyReason}</p>}
      <div className="command-control-feedback">
        <span className="command-control-feedback-text" role="status">{feedback}</span>
        <span className="command-control-status-pills">
          {liveStreamState && liveStreamState !== 'connected' && (
            <span className="command-shelf-status-pill warning" title="Run status is polled separately; live values may be stale until the stream reconnects.">
              Live stream: {liveStreamState}
            </span>
          )}
          {onObservationStateChange && (
            <CommandShelfObservationBadge test={test} onStateChange={onObservationStateChange} />
          )}
          {liveTableNote && (
            <span className="command-shelf-status-pill info" title={liveTableNote}>
              Live table scaling note
            </span>
          )}
          {showAlertsPill && (
            <button
              ref={alertsBtnRef}
              type="button"
              className={`btn btn-sm command-shelf-alerts-btn${unackCount > 0 ? ' has-unack' : ''}`}
              aria-expanded={alertsOpen}
              onClick={() => setAlertsOpen(prev => !prev)}
            >
              {unackCount > 0 ? `Alerts (${unackCount} unacknowledged)` : activeAlertCount > 0 ? `Alerts (${activeAlertCount})` : `Events (${eventStream.items.length})`}
            </button>
          )}
        </span>
      </div>
      {redactionDropped.length > 0 && (
        <p className="command-redaction-dropped-note" role="status" data-testid="command-redaction-dropped">
          Run-evidence redaction of script values was not applied for {redactionDropped.map(group => `"${group}"`).join(', ')}. Secret-store values remain redacted.
        </p>
      )}
      {active && alertsOpen && (
        <DialogLayer className="command-alerts-popover-layer">
          <div
            ref={alertsPopoverRef}
            className="command-alerts-popover"
            role="dialog"
            tabIndex={-1}
            aria-label="Run alerts and events"
            style={alertsPos ? { left: alertsPos.left, top: alertsPos.top } : undefined}
          >
            <RunEventStreamPanel
              runId={test.id}
              stream={eventStream}
              compact
              onAcknowledgeAlert={onAcknowledgeAlert}
              onAcknowledgeAllAlerts={onAcknowledgeAllAlerts}
              onInspectError={errorId => { setAlertsOpen(false); onInspectError?.(errorId) }}
              onViewInfrastructure={() => { setAlertsOpen(false); onViewInfrastructure?.() }}
              onViewMetricSlas={() => { setAlertsOpen(false); onViewMetricSlas?.() }}
              onOpenAdjustRun={onChangeDuration && !changeDurationDisabled && !readOnly ? () => { setAlertsOpen(false); onChangeDuration() } : undefined}
              onOpenTestNotes={onOpenTestNotes ? () => { setAlertsOpen(false); onOpenTestNotes() } : undefined}
            />
          </div>
        </DialogLayer>
      )}
    </section>
  )
}

// Whether the run shelf is stuck under the header (the page scrolled past
// it), measured against where it sits in the page: the element before it
// plus the page's gap. It is checked once a frame while the page scrolls or
// its layout changes. Compact, the shelf keeps the room it had in the page as
// a bottom margin, so changing it moves nothing below.
function useStuckShelf() {
  const shelfRef = useRef<HTMLElement | null>(null)
  const expandedHeightRef = useRef(0)
  const [stuck, setStuck] = useState(false)
  useEffect(() => {
    const shelf = shelfRef.current
    const page = shelf?.parentElement
    const scroller = shelf?.closest<HTMLElement>('.main-content')
    if (!shelf || !page || !scroller) return
    const update = () => {
      const previous = shelf.previousElementSibling
      const flowTop = previous
        ? previous.getBoundingClientRect().bottom + (Number.parseFloat(getComputedStyle(page).rowGap) || 0)
        : page.getBoundingClientRect().top + (Number.parseFloat(getComputedStyle(page).paddingTop) || 0)
      if (!shelf.classList.contains('compact')) expandedHeightRef.current = shelf.offsetHeight
      setStuck(shelf.getBoundingClientRect().top > flowTop + 1)
    }
    let frame = 0
    const schedule = () => {
      if (!frame) frame = requestAnimationFrame(() => { frame = 0; update() })
    }
    update()
    scroller.addEventListener('scroll', schedule, { passive: true })
    window.addEventListener('resize', schedule)
    // Content above the shelf, or the column, can change without a scroll.
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(schedule)
    observer?.observe(page)
    observer?.observe(scroller)
    return () => {
      cancelAnimationFrame(frame)
      scroller.removeEventListener('scroll', schedule)
      window.removeEventListener('resize', schedule)
      observer?.disconnect()
    }
  }, [])
  useLayoutEffect(() => {
    const shelf = shelfRef.current
    if (!shelf) return
    if (!stuck) {
      shelf.style.marginBottom = ''
      return
    }
    const keepRoom = () => { shelf.style.marginBottom = `${Math.max(0, expandedHeightRef.current - shelf.offsetHeight)}px` }
    keepRoom()
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(keepRoom)
    observer?.observe(shelf)
    return () => observer?.disconnect()
  }, [stuck])
  return { shelfRef, stuck }
}

function NotesIcon() {
  return (
    <svg className="command-notes-icon" width="18" height="18" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <path d="M7 3.75h8.5L20.25 8.5V20A1.25 1.25 0 0 1 19 21.25H7A1.25 1.25 0 0 1 5.75 20V5A1.25 1.25 0 0 1 7 3.75Z" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" />
      <path d="M15.25 3.75V8.5h5" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" />
      <path d="M9 12h7M9 15.5h7M9 19h4" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" />
    </svg>
  )
}

// useHistoricalRootCause reads an ended run's newest root-cause analysis
// once, for the historical banner: its verdict or its state. The banner
// shows only once the archive is ready, when an automatic analysis would
// already be queued, so a run without one says so plainly. Nothing for a
// project that does not present root cause, or without the API (tests that
// render the banner alone).
function useHistoricalRootCause(testId?: string) {
  const api = useOptionalApi()
  const [response, setResponse] = useState<RcaAnalysisResponse | null>(null)
  useEffect(() => {
    setResponse(null)
    if (!api || !testId) return
    const controller = new AbortController()
    api.getRootCauseAssessment(testId, { signal: controller.signal })
      .then(next => { if (!controller.signal.aborted) setResponse(next.assessment ? { ...next, assessment: normalizeRcaAssessment(next.assessment) } : next) })
      .catch(() => { if (!controller.signal.aborted) setResponse(null) })
    return () => controller.abort()
  }, [api, testId])
  if (!response?.presented) return null
  const base = { state: response.state, presented: true, analysis_enabled: response.analysis_enabled !== false, auto_analyze: response.auto_analyze, hypothesis_count: 0, anomaly_count: 0 } as const
  return rcaSummaryLine(response.state === 'completed' ? rcaSummaryWithResponse({ ...base, state: 'running', latest: undefined }, response) : base)
}

function CommandCenterHistoricalBanner({
  status,
  archiveReady,
  archiveFinalizationTimedOut,
  archiveCheckPending,
  archiveCheckError,
  onCheckArchive,
  onOpenArchive,
  onOpenResults,
  testId,
  onOpenRootCause,
}: {
  status: TestStatus
  archiveReady: boolean
  archiveFinalizationTimedOut?: boolean
  archiveCheckPending?: boolean
  archiveCheckError?: string
  onCheckArchive?: () => void
  onOpenArchive?: () => void
  onOpenResults?: () => void
  testId?: string
  onOpenRootCause?: () => void
}) {
  const rootCause = useHistoricalRootCause(archiveReady ? testId : undefined)
  return (
    <section className="command-history-banner" aria-label="Historical run snapshot">
      <div>
        <strong>Historical run snapshot</strong>
        <p>
          This run is {status.toLowerCase()}. Live pause, stop, abort, and scaling controls are unavailable.
          {archiveReady
            ? ' Open the results archive for saved evidence and reports.'
            : archiveFinalizationTimedOut
              ? ' No saved archive is available and publication progress is unknown. Check again without leaving this snapshot.'
              : ' Historical results can be opened from the Results folder when no Command Center snapshot is available.'}
        </p>
        {archiveCheckError && <p className="command-history-retry-error" role="alert">{archiveCheckError}</p>}
        {rootCause && <p className="command-history-root-cause" data-tone={rootCause.tone}><strong>Root cause:</strong> {rootCause.text}</p>}
      </div>
      <div className="command-history-actions">
        {rootCause && rootCause.action !== 'none' && onOpenRootCause && (
          <button type="button" className="btn btn-sm btn-secondary" onClick={onOpenRootCause}>
            Open root cause
          </button>
        )}
        {archiveReady && onOpenArchive && (
          <button type="button" className="btn btn-sm btn-primary command-open-archive-action" onClick={onOpenArchive}>
            Open results archive
          </button>
        )}
        {!archiveReady && archiveFinalizationTimedOut && onCheckArchive && (
          <button type="button" className="btn btn-sm btn-primary" onClick={onCheckArchive} disabled={archiveCheckPending}>
            {archiveCheckPending ? 'Checking…' : 'Check again'}
          </button>
        )}
        {!archiveReady && onOpenResults && (
          <button type="button" className="btn btn-sm btn-secondary" onClick={onOpenResults}>
            Open Results
          </button>
        )}
      </div>
    </section>
  )
}

function MetricPill({ label, value, tone = 'default' }: { label: string; value: string; tone?: 'default' | 'accent' | 'info' | 'warning' | 'danger' }) {
  return (
    <div className={`command-metric-pill ${tone}`}>
      <span>{label}</span>
      <strong title={value}>{value}</strong>
    </div>
  )
}

interface CommonViewProps {
  runId?: string
  variant: VariantId
  onVariantChange: (variant: VariantId) => void
  groups: CommandGroup[]
  metrics?: LiveMetrics
  chartData: MetricsHistoryPoint[]
  expandedChart: string | null
  onExpandedChartChange: (value: string | null) => void
  onChartMouseDown: (anchor?: ExecutionChartZoomAnchor) => void
  onChartMouseMove: (anchor?: ExecutionChartZoomAnchor) => void
  onZoom: () => void
  onResetZoom: () => void
  showRefArea: boolean
  refAreaLeft: string | number
  refAreaEnd: string | number
  timeRange: ExecutionChartTimeRange
  onTimeRangeChange: (value: ExecutionChartTimeRange) => void
  activeCursor: GraphCursorState | null
  onActiveCursorChange: (cursor: GraphCursorState | null) => void
  errorPatterns: ErrorPattern[]
  selectedError?: ErrorPattern
  runStatus: TestStatus
  totalDurationSeconds: number
  remainingSeconds: number
  onErrorSelect: (errorId: string) => void
}

interface OpsCockpitViewProps {
  active?: boolean
  runId?: string
  projectId?: string
  runFinished: boolean
  canManageTests: boolean
  judgedMetricSlas: ReturnType<typeof judgedMetricSlas>
  routeTab?: CommandCenterRouteTab
  variant: VariantId
  onVariantChange: (variant: VariantId) => void
  groups: CommandGroup[]
  /** The run itself: its plan, start and status for the load model. */
  test: TestSummary
  testGroups: TestGroup[]
  metrics?: LiveMetrics
  metricsHistory?: MetricsHistoryPoint[]
  errorPatterns: ErrorPattern[]
  selectedError?: ErrorPattern
  selectedErrorEvidence: LiveErrorEvidence[]
  selectedEvidenceId: string
  onEvidenceSelect: (evidenceId: string) => void
  activeTableTab: CommandTableTab
  onTableTabChange: (tab: CommandTableTab) => void
  evidenceLoading: boolean
  evidenceError: string
  runStatus: TestStatus
  /** The run's metric SLA status, polled once by the page. */
  metricSlaStatus: MetricSlaLiveStatusState
  eventStream: RunEventStreamSnapshot
  onAcknowledgeAlert?: (key: string) => void
  onAcknowledgeAllAlerts?: () => void
  onOpenAdjustRun?: () => void
  onOpenTestNotes?: () => void
  onErrorSelect: (errorId: string) => void
  onOpenGroupSettings?: (groupName: string, kind: GroupSettingsDialogKind) => void
  onEditScript?: (scriptId: string) => void
  onOpenPlannedGroupSettings?: (groupName: string) => void
  rightRailCollapsed: boolean
  onToggleRightRailCollapsed: () => void
  activeRailTab: CommandCenterRightRailTab
  onSelectRailTab: (tab: CommandCenterRightRailTab) => void
  currentHash?: string
}

interface GrafanaWallViewProps extends CommonViewProps {
  testGroups?: TestGroup[]
  chartGroups: CommandGroup[]
  /** The run's scheduled length; the graphs' display window runs up to it. */
  scheduledRunSeconds?: number
  groupScopedChartData: MetricsHistoryPoint[]
  groupScopedMetrics?: LiveMetrics
  groupVisibility: Record<string, boolean>
  onGroupVisibilityToggle: (groupKey: string) => void
  prometheusGraphs?: PrometheusGraph[]
  prometheusAvailable?: boolean
  prometheusLoading?: boolean
  prometheusError?: string
  importedDashboards?: ImportedDashboardResult[]
  importedDashboardsAvailable?: boolean
  importedDashboardsLoading?: boolean
  importedDashboardsError?: string
  suppressCursorOverlay: boolean
  isCursorHeld: boolean
  onClearHeldCursor: () => void
  rightRailCollapsed: boolean
  onToggleRightRailCollapsed: () => void
  activeRailTab: CommandCenterRightRailTab
  onSelectRailTab: (tab: CommandCenterRightRailTab) => void
  currentHash?: string
  /** Route latency series key → probed target name, from the run's archive. */
  routeLatencyTargetNames?: ReadonlyMap<string, string>
  /** The run's metric SLA status, polled once by the page. */
  metricSlaStatus: MetricSlaLiveStatusState
  /** The target vs. achieved throughput card's body, for a run with a TPS target. */
  renderGoalComparison?: (history: MetricsHistoryPoint[]) => ReactNode
}

function OpsCockpitView({
  active = true,
  runId,
  projectId,
  runFinished,
  canManageTests,
  judgedMetricSlas: judgedSlas,
  routeTab,
  variant,
  onVariantChange,
  groups,
  test,
  testGroups,
  metrics,
  metricsHistory,
  errorPatterns,
  selectedError,
  selectedErrorEvidence,
  selectedEvidenceId,
  onEvidenceSelect,
  activeTableTab,
  onTableTabChange,
  evidenceLoading,
  evidenceError,
  runStatus,
  metricSlaStatus,
  eventStream,
  onAcknowledgeAlert,
  onAcknowledgeAllAlerts,
  onOpenAdjustRun,
  onOpenTestNotes,
  onErrorSelect,
  onOpenGroupSettings,
  onEditScript,
  onOpenPlannedGroupSettings,
  rightRailCollapsed,
  onToggleRightRailCollapsed,
  activeRailTab,
  onSelectRailTab,
  currentHash,
}: OpsCockpitViewProps) {
  if (runStatus === 'RESERVED' || runStatus === 'QUEUED') {
    return (
      <section className="command-panel" aria-label="Planned run">
        <h3>Run not started</h3>
        <p>Load targets describe the plan. Throughput, errors and response times will appear after execution produces samples.</p>
        {onOpenPlannedGroupSettings && (
          <ul aria-label="Configured group runtime settings">
            {testGroups.map(group => (
              <li key={group.name}>
                <button type="button" className="btn btn-sm btn-secondary" aria-label={`${group.name} runtime settings`} onClick={() => onOpenPlannedGroupSettings(group.name)}>
                  {group.name} · Runtime settings
                </button>
              </li>
            ))}
          </ul>
        )}
        <LoadModelPanel runId={runId} groups={groups} test={test} runStatus={runStatus} history={metricsHistory ?? []} />
        {routeTab === 'diagnostics' && (
          <NoRequestSamplesDiagnostics
            testId={runId}
            test={test}
            projectId={projectId}
            metrics={metrics}
            history={metricsHistory ?? []}
            runFinished={runFinished}
            canManageTests={canManageTests}
            judgedMetricSlas={judgedSlas}
            defaultOpen
          />
        )}
      </section>
    )
  }
  return (
    <section className={`command-layout command-layout-ops${rightRailCollapsed ? ' right-rail-collapsed' : ''}`} aria-label="Run operations">
      <div className="command-primary-column">
        {rightRailCollapsed && (
          <div className="command-collapsed-view-bar">
            <CommandViewSwitchPanel variant={variant} onVariantChange={onVariantChange} />
          </div>
        )}
        <div className="command-load-model-row">
          <RunEventStreamPanel
            runId={runId}
            stream={eventStream}
            onAcknowledgeAlert={onAcknowledgeAlert}
            onAcknowledgeAllAlerts={onAcknowledgeAllAlerts}
            onInspectError={onErrorSelect}
            onViewInfrastructure={() => onTableTabChange('infrastructure')}
            onViewMetricSlas={() => onTableTabChange('metric_slas')}
            onOpenAdjustRun={onOpenAdjustRun}
            onOpenTestNotes={onOpenTestNotes}
          />
          <GoalAwareLoadPanel
            runId={runId}
            groups={groups}
            test={test}
            runStatus={runStatus}
            history={metricsHistory ?? []}
          />
        </div>
        <CommandRunTables
          active={active}
          testId={runId}
          test={test}
          projectId={projectId}
          history={metricsHistory ?? []}
          runFinished={runFinished}
          canManageTests={canManageTests}
          judgedMetricSlas={judgedSlas}
          groups={groups}
          metrics={metrics}
          patterns={errorPatterns}
          selectedError={selectedError}
          selectedEvidence={selectedErrorEvidence}
          selectedEvidenceId={selectedEvidenceId}
          onEvidenceSelect={onEvidenceSelect}
          activeTab={activeTableTab}
          onTabChange={onTableTabChange}
          onErrorSelect={onErrorSelect}
          onOpenGroupSettings={onOpenGroupSettings}
          onEditScript={onEditScript}
          onOpenAdjustRun={onOpenAdjustRun}
          evidenceLoading={evidenceLoading}
          evidenceError={evidenceError}
          metricSlaStatus={metricSlaStatus}
        />
      </div>
      <aside className="command-side-rail" aria-label="Command center sidebar">
        {!rightRailCollapsed && <CommandViewSwitchPanel variant={variant} onVariantChange={onVariantChange} />}
        <CommandCenterRightRail
          variant="ops"
          activeTab={activeRailTab}
          onSelectTab={onSelectRailTab}
          collapsed={rightRailCollapsed}
          onToggleCollapsed={onToggleRightRailCollapsed}
          errorCount={errorPatterns.length}
          detailsSlot={(
            <>
              <ErrorDrilldown patterns={errorPatterns} selectedError={selectedError} onErrorSelect={onErrorSelect} />
              <CapacitySnapshot groups={groups} metrics={metrics} />
            </>
          )}
          helpContext={{
            variant: 'ops',
            activeTableTab: activeTableTab === 'metric_slas' && !hasMetricSlaStatus(metricSlaStatus) ? 'groups' : activeTableTab,
            targetMode: groups[0]?.targetMode ?? 'vusers',
          }}
          currentHash={currentHash}
        />
      </aside>
    </section>
  )
}

function GrafanaWallView({
  runId,
  variant,
  onVariantChange,
  groups,
  testGroups,
  chartGroups,
  scheduledRunSeconds,
  groupScopedChartData,
  groupScopedMetrics,
  groupVisibility,
  onGroupVisibilityToggle,
  prometheusGraphs,
  prometheusAvailable,
  prometheusLoading,
  prometheusError,
  importedDashboards,
  importedDashboardsAvailable,
  importedDashboardsLoading,
  importedDashboardsError,
  metrics,
  chartData,
  expandedChart,
  onExpandedChartChange,
  onChartMouseDown,
  onChartMouseMove,
  onZoom,
  onResetZoom,
  showRefArea,
  refAreaLeft,
  refAreaEnd,
  timeRange,
  onTimeRangeChange,
  activeCursor,
  onActiveCursorChange,
  suppressCursorOverlay,
  isCursorHeld,
  onClearHeldCursor,
  rightRailCollapsed,
  onToggleRightRailCollapsed,
  activeRailTab,
  onSelectRailTab,
  currentHash,
  errorPatterns,
  selectedError,
  onErrorSelect,
  runStatus,
  routeLatencyTargetNames,
  metricSlaStatus,
  renderGoalComparison,
}: GrafanaWallViewProps) {
  const metricSlaLines = useMemo(() => metricSlaRouteLatencyLines(judgedMetricSlas(metricSlaStatus)), [metricSlaStatus])
  const deviceSlaLines = useMemo(() => deviceSlaLinesFor(judgedMetricSlas(metricSlaStatus)), [metricSlaStatus])
  const [activeGraphGroupTab, setActiveGraphGroupTab] = useCommandViewState<GraphGroupTabId>('graphTab', 'test_results')
  const [underLoadDisplayMode, setUnderLoadDisplayMode] = useCommandViewState<UnderLoadDisplayMode>('underLoadMode', 'graphs')
  const [graphOptionsTarget, setGraphOptionsTarget] = useState<HTMLElement | null>(null)
  const [graphDetailsTarget, setGraphDetailsTarget] = useState<HTMLElement | null>(null)
  const showUnderLoadDisplaySwitch = activeGraphGroupTab === 'under_load'
  const visibleGroupCount = groups.filter(group => groupVisibility[group.key] !== false).length
  const handleGraphGroupTabChange = (tab: GraphGroupTabId) => {
    setActiveGraphGroupTab(tab)
    onClearHeldCursor()
  }
  const handleUnderLoadDisplayModeChange = (mode: UnderLoadDisplayMode) => {
    setUnderLoadDisplayMode(mode)
    onClearHeldCursor()
  }

  return (
    <section className="command-layout command-layout-grafana" aria-label="Runtime graph wall">
      <div className={`command-grafana-grid${rightRailCollapsed ? ' right-rail-collapsed' : ''}`}>
        <div className="command-grafana-main">
          {rightRailCollapsed && (
            <div className="command-collapsed-view-bar">
              <CommandViewSwitchPanel variant={variant} onVariantChange={onVariantChange} />
              {showUnderLoadDisplaySwitch && (
                <CommandUnderLoadDisplaySwitchPanel
                  value={underLoadDisplayMode}
                  onChange={handleUnderLoadDisplayModeChange}
                />
              )}
            </div>
          )}
          <CommandRuntimeGraphs
            runId={runId}
            variant="grafana"
            groups={chartGroups}
            hasGroupFilter={groups.length > 0}
            testGroups={testGroups}
            multiGroupRun={groups.length > 1}
            displayWindowMaxMinutes={executionChartMaxMinutesForSchedule(scheduledRunSeconds)}
            metrics={metrics}
            chartData={chartData}
            groupScopedChartData={groupScopedChartData}
            groupScopedMetrics={groupScopedMetrics}
            prometheusGraphs={prometheusGraphs}
            prometheusAvailable={prometheusAvailable}
            prometheusLoading={prometheusLoading}
            prometheusError={prometheusError}
            importedDashboards={importedDashboards}
            importedDashboardsAvailable={importedDashboardsAvailable}
            importedDashboardsLoading={importedDashboardsLoading}
            importedDashboardsError={importedDashboardsError}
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
            activeCursor={activeCursor}
            onActiveCursorChange={onActiveCursorChange}
            suppressCursorOverlay={suppressCursorOverlay}
            externalDetailsTarget={suppressCursorOverlay ? graphDetailsTarget : null}
            isCursorHeld={isCursorHeld}
            onClearHeldCursor={onClearHeldCursor}
            activeGraphGroupTab={activeGraphGroupTab}
            onActiveGraphGroupTabChange={handleGraphGroupTabChange}
            underLoadDisplayMode={underLoadDisplayMode}
            externalControlsTarget={graphOptionsTarget}
            runFinished={isHistoricalRunStatus(runStatus)}
            metricSlaLines={metricSlaLines}
            metricSlaDeviceLines={deviceSlaLines}
            routeLatencyTargetNames={routeLatencyTargetNames}
            renderGoalComparison={renderGoalComparison}
          />
        </div>
        <aside className="command-grafana-side" aria-label="Graph wall sidebar">
          {!rightRailCollapsed && (
            <>
              <CommandViewSwitchPanel variant={variant} onVariantChange={onVariantChange} />
              {showUnderLoadDisplaySwitch && (
                <CommandUnderLoadDisplaySwitchPanel
                  value={underLoadDisplayMode}
                  onChange={handleUnderLoadDisplayModeChange}
                />
              )}
            </>
          )}
          <CommandCenterRightRail
            variant="grafana"
            activeTab={activeRailTab}
            onSelectTab={onSelectRailTab}
            collapsed={rightRailCollapsed}
            onToggleCollapsed={onToggleRightRailCollapsed}
            visibleGroupCount={visibleGroupCount}
            totalGroupCount={groups.length}
            errorCount={errorPatterns.length}
            onGraphDetailsTargetChange={setGraphDetailsTarget}
            detailsSlot={errorPatterns.length > 0 ? (
              <ErrorDrilldown patterns={errorPatterns} selectedError={selectedError} onErrorSelect={onErrorSelect} compact />
            ) : undefined}
            groupsSlot={
              <GroupSelectionPanel groups={groups} groupVisibility={groupVisibility} onToggle={onGroupVisibilityToggle} />
            }
            onGraphOptionsTargetChange={setGraphOptionsTarget}
            helpContext={{
              variant: 'grafana',
              activeTableTab: 'groups',
              activeGraphGroupTab,
              underLoadDisplayMode,
              targetMode: groups[0]?.targetMode ?? 'vusers',
            }}
            currentHash={currentHash}
          />
        </aside>
      </div>
    </section>
  )
}

function CommandViewSwitchPanel({ variant, onVariantChange }: { variant: VariantId; onVariantChange: (variant: VariantId) => void }) {
  return (
    <section className="command-panel command-view-switch-panel" aria-label="Command center view mode">
      <PageViewToggle
        value={variant}
        options={VARIANT_OPTIONS}
        ariaLabel="Command center views"
        className="command-center-variant-toggle"
        onChange={onVariantChange}
      />
    </section>
  )
}

function CommandUnderLoadDisplaySwitchPanel({ value, onChange }: { value: UnderLoadDisplayMode; onChange: (value: UnderLoadDisplayMode) => void }) {
  return (
    <section className="command-panel command-under-load-display-panel" aria-label="Under Load display mode">
      <PageViewToggle
        value={value}
        options={UNDER_LOAD_DISPLAY_OPTIONS}
        ariaLabel="Under Load display mode"
        className="command-under-load-display-toggle"
        onChange={onChange}
      />
    </section>
  )
}

function GroupSelectionPanel({
  groups,
  groupVisibility,
  onToggle,
}: {
  groups: CommandGroup[]
  groupVisibility: Record<string, boolean>
  onToggle: (groupKey: string) => void
}) {
  const visibleCount = groups.filter(group => groupVisibility[group.key] !== false).length

  return (
    <section className="command-panel command-group-selection-panel" aria-label="Group selection">
      <div className="command-panel-header">
        <div>
          <h3>Group selection</h3>
          <p>{visibleCount} / {groups.length} groups visible</p>
        </div>
      </div>
      <div className="command-group-selection-list">
        {groups.map(group => {
          const visible = groupVisibility[group.key] !== false
          return (
            <button
              key={group.key}
              type="button"
              className={`command-group-select-toggle ${visible ? 'active' : ''}`}
              data-state={visible ? 'selected' : 'hidden'}
              aria-pressed={visible}
              aria-label={`${group.name} graph visibility`}
              style={{ '--command-group-color': group.color } as CSSProperties}
              onClick={() => onToggle(group.key)}
            >
              <span className="command-group-select-swatch" />
              <strong>{group.name}</strong>
              <small className="command-group-select-status">
                <span className="command-group-select-status-dot" aria-hidden="true" />
                {visible ? 'Selected' : 'Hidden'}
              </small>
            </button>
          )
        })}
      </div>
    </section>
  )
}

const COMMAND_TABLE_TABS: Array<{ id: CommandTableTab; label: string }> = [
  { id: 'groups', label: 'Groups' },
  { id: 'transactions', label: 'Transactions' },
  { id: 'errors', label: 'Error details' },
  { id: 'infrastructure', label: 'Infrastructure' },
  { id: 'diagnostics', label: 'Diagnostics' },
]
const METRIC_SLA_TABLE_TAB: { id: CommandTableTab; label: string } = { id: 'metric_slas', label: 'Metric SLAs' }
const DEFAULT_COMMAND_TABLE_SORTS: Record<CommandTableTab, CommandSortState> = {
  groups: { key: 'name', direction: 'asc' },
  transactions: { key: 'name', direction: 'asc' },
  errors: { key: 'count', direction: 'desc' },
  infrastructure: { key: 'type', direction: 'asc' },
  metric_slas: { key: 'result', direction: 'asc' },
  diagnostics: { key: 'name', direction: 'asc' },
}


type CommandSortState = {
  key: string
  direction: SortDirection
}

interface InfrastructureRow {
  reserved?: number
  remaining?: number
  id: string
  type: 'Generator' | 'Capacity' | 'Route'
  generatorId: string
  target: string
  region: string
  activeVusers?: number
  tps?: number
  errorPct?: number
  p95?: number
  p99?: number
  saturation: string
  cpu?: number
  memory?: number
  memoryMb?: number
  network?: number
  networkUnit?: 'kbps' | 'retrans/s' | 'ms'
  disk?: number
  gc?: number
  impact: string
}

interface CommandRunTablesProps {
  testId?: string
  test: TestSummary
  projectId?: string
  history: MetricsHistoryPoint[]
  runFinished: boolean
  canManageTests: boolean
  judgedMetricSlas: ReturnType<typeof judgedMetricSlas>
  groups: CommandGroup[]
  metrics?: LiveMetrics
  patterns: ErrorPattern[]
  selectedError?: ErrorPattern
  selectedEvidence: LiveErrorEvidence[]
  selectedEvidenceId: string
  onEvidenceSelect: (evidenceId: string) => void
  activeTab: CommandTableTab
  onTabChange: (tab: CommandTableTab) => void
  onErrorSelect: (errorId: string) => void
  onOpenGroupSettings?: (groupName: string, kind: GroupSettingsDialogKind) => void
  onEditScript?: (scriptId: string) => void
  onOpenAdjustRun?: () => void
  evidenceLoading: boolean
  evidenceError: string
  /** The run's metric SLA status; its tab shows only when the run has metric SLAs. */
  metricSlaStatus?: MetricSlaLiveStatusState
  active?: boolean
}

function CommandRunTables({
  active = true,
  testId,
  test,
  projectId,
  history,
  runFinished,
  canManageTests,
  judgedMetricSlas: judgedSlas,
  groups,
  metrics,
  patterns,
  selectedError,
  selectedEvidence,
  selectedEvidenceId,
  onEvidenceSelect,
  activeTab: requestedTab,
  onTabChange,
  onErrorSelect,
  onOpenGroupSettings,
  onEditScript,
  onOpenAdjustRun,
  evidenceLoading,
  evidenceError,
  metricSlaStatus,
}: CommandRunTablesProps) {
  const showMetricSlas = hasMetricSlaStatus(metricSlaStatus)
  // The Metric SLAs tab exists only for a run that has them; a selection kept from another run falls back.
  const activeTab: CommandTableTab = requestedTab === 'metric_slas' && !showMetricSlas ? 'groups' : requestedTab
  const tableTabs = showMetricSlas
    ? [...COMMAND_TABLE_TABS.slice(0, 4), METRIC_SLA_TABLE_TAB, COMMAND_TABLE_TABS[4]]
    : COMMAND_TABLE_TABS
  const [filters, setFilters] = useCommandViewState<Record<CommandTableTab, string>>('tableFilters', { groups: '', transactions: '', errors: '', infrastructure: '', metric_slas: '', diagnostics: '' })
  // View state kept from before a tab existed has no entry for it.
  const filter = filters[activeTab] ?? ''
  const setFilter = (value: string) => setFilters(previous => ({ ...previous, [activeTab]: value }))
  const [sorts, setSorts] = useCommandViewState<Record<CommandTableTab, CommandSortState>>('tableSorts', DEFAULT_COMMAND_TABLE_SORTS)
  const [transactionSnapshot, setTransactionSnapshot] = useState<Record<string, TxMetrics>>({})
  const [slaSnapshot, setSlaSnapshot] = useState<TransactionResponseTimeSLAResult[]>([])
  const errorRowOrderRef = useRef<{ viewKey: string; ids: string[] }>({ viewKey: '', ids: [] })
  useEffect(() => {
    const incoming = metrics?.transactions
    if (!incoming || Object.keys(incoming).length === 0) return
    setTransactionSnapshot(incoming)
  }, [metrics?.transactions])
  useEffect(() => {
    const incoming = metrics?.transaction_response_time_sla
    if (!incoming || incoming.length === 0) return
    setSlaSnapshot(incoming)
  }, [metrics?.transaction_response_time_sla])
  const activeSort = sorts[activeTab] ?? DEFAULT_COMMAND_TABLE_SORTS[activeTab]
  const basis = useContext(CommandMetricBasisContext)
  const transactionSource = metrics?.transactions && Object.keys(metrics.transactions).length > 0 ? metrics.transactions : transactionSnapshot
  const transactionNamesKey = Object.entries(transactionSource).map(([key, tx]) => tx?.name?.trim() || key).join('\u001f')
  const soleGroup = groups.length === 1 ? groups[0].name : undefined
  // The groups each transaction has rows for, whose own rates are averaged.
  const groupTransactionPairsKey = Object.entries(transactionSource).flatMap(([key, tx]) => {
    const name = tx?.name?.trim() || key
    return tx ? transactionRowGroups(tx, soleGroup).flatMap(group => group === undefined ? [] : [`${group}\u0000${name}`]) : []
  }).join('\u001f')
  // TPS over the same samples as the page's other rates.
  const recentTransactionAverages = useMemo(
    () => transactionNamesKey ? recentMetricAverages(basis.history, undefined, {
      transactions: transactionNamesKey.split('\u001f'),
      groupTransactions: groupTransactionPairsKey ? groupTransactionPairsKey.split('\u001f').map(pair => pair.split('\u0000') as [string, string]) : undefined,
    }) : undefined,
    [basis.history, groupTransactionPairsKey, transactionNamesKey],
  )
  const groupRows = useMemo(() => buildGroupRunRows(groups, metrics), [groups, metrics])
  const transactionRows = useMemo(
    () => buildTransactionRunRows(metrics, transactionSnapshot, recentTransactionAverages?.transactions, recentTransactionAverages?.groupTransactions, soleGroup, slaSnapshot),
    [metrics, recentTransactionAverages, slaSnapshot, soleGroup, transactionSnapshot],
  )
  const infrastructureRows = useMemo(() => buildInfrastructureRows(groups, metrics), [groups, metrics])
  const activeEvidence = selectedEvidence.find(item => item.id === selectedEvidenceId) || selectedEvidence[0]



  const [sortAnnouncement, setSortAnnouncement] = useState('')

  const updateSort = (key: string, label?: string) => {
    const current = sorts[activeTab] ?? DEFAULT_COMMAND_TABLE_SORTS[activeTab]
    const direction: SortDirection = current.key === key && current.direction === 'asc' ? 'desc' : 'asc'
    setSorts(prev => ({ ...prev, [activeTab]: { key, direction } }))
    setSortAnnouncement(`Sorted ${activeTab} by ${label || key}, ${direction === 'asc' ? 'ascending' : 'descending'}.`)
  }

  const filteredGroupRows = useMemo(
    () => filterAndSortRows(groupRows, filter, activeSort),
    [activeSort, filter, groupRows],
  )
  const filteredTransactionRows = useMemo(
    () => filterAndSortRows(transactionRows, filter, activeSort),
    [activeSort, filter, transactionRows],
  )
  const sortedErrorRows = useMemo(
    () => filterAndSortRows(patterns, filter, activeSort),
    [activeSort, filter, patterns],
  )
  const errorViewKey = `${filter.trim().toLowerCase()}\u001f${activeSort.key}\u001f${activeSort.direction}`
  const filteredErrorRows = stabilizeErrorRowOrder(sortedErrorRows, errorViewKey, errorRowOrderRef.current)
  errorRowOrderRef.current = { viewKey: errorViewKey, ids: filteredErrorRows.map(row => row.id) }
  const filteredInfrastructureRows = useMemo(
    () => filterAndSortRows(infrastructureRows, filter, activeSort),
    [activeSort, filter, infrastructureRows],
  )

  return (
    <section className="command-run-tables" aria-label="Command center run tables">
      <div className="command-table-tabs">
        <TabList className="command-table-tab-buttons" role="tablist" aria-label="OPS data tables" onKeyDown={handleTabKey}>
          {tableTabs.map(tab => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              className={activeTab === tab.id ? 'active' : ''}
              aria-selected={activeTab === tab.id}
              onClick={() => onTabChange(tab.id)} tabIndex={(activeTab === tab.id) ? 0 : -1}
            >
              {tab.label}
            </button>
          ))}
        </TabList>
        {activeTab !== 'metric_slas' && activeTab !== 'diagnostics' && <label className="command-table-filter">
          <span>Filter</span>
          <input
            type="search" autoComplete="off"
            value={filter}
            aria-label="Filter command center table rows"
            placeholder="Filter rows"
            onChange={(event) => setFilter(event.target.value)}
          />
        </label>}
      </div>

      <div className="command-table-surface">
        <p className="sr-only" role="status">{sortAnnouncement}</p>
        {activeTab === 'groups' && (
          <GroupRunTable
            active={active}
            runId={testId}
            rows={filteredGroupRows}
            rawGroups={groups}
            hasBrowserGroups={groupRows.some(row => isBrowserGroup(row))}
            sort={activeSort}
            onSort={updateSort}
            onOpenGroupSettings={onOpenGroupSettings}
            onEditScript={onEditScript}
            onOpenAdjustRun={onOpenAdjustRun}
            emptyMessage={filter.trim() ? 'No groups match the current filter.' : 'No groups in this run.'}
          />
        )}
        {activeTab === 'transactions' && (
          <TransactionRunTable rows={filteredTransactionRows} allRows={transactionRows} groupRows={groupRows} filtered={Boolean(filter.trim())} sort={activeSort} onSort={updateSort} emptyMessage={filter.trim() ? 'No transactions match the current filter.' : 'No transactions have completed yet.'} />
        )}
        {activeTab === 'errors' && (
          <ErrorDetailsTable
            rows={filteredErrorRows}
            hasErrors={patterns.length > 0}
            recordedErrors={metrics?.total_errors || 0}
            sort={activeSort}
            selectedError={selectedError}
            selectedEvidence={selectedEvidence}
            activeEvidence={activeEvidence}
            evidenceLoading={evidenceLoading}
            evidenceError={evidenceError}
            onSort={updateSort}
            onErrorSelect={onErrorSelect}
            onEvidenceSelect={onEvidenceSelect}
          />
        )}
        {activeTab === 'infrastructure' && (
          <InfrastructureTable rows={filteredInfrastructureRows} sort={activeSort} onSort={updateSort} />
        )}
        {activeTab === 'metric_slas' && showMetricSlas && metricSlaStatus && (
          <div className="command-metric-sla-panel" role="tabpanel" aria-label="Metric SLAs" tabIndex={0}>
            <CommandCenterMetricSlaTable status={metricSlaStatus} />
          </div>
        )}
        {activeTab === 'diagnostics' && (
          <div className="command-diagnostics-panel" role="tabpanel" aria-label="Diagnostics" tabIndex={0}>
            <LazyLoadBoundary title="Live diagnostics could not be loaded.">
              <Suspense fallback={<LoadingState what="live diagnostics" inline />}>
                <CommandCenterLiveDiagnostics
                  testId={testId}
                  test={test}
                  projectId={projectId}
                  metrics={metrics}
                  history={history}
                  runFinished={runFinished}
                  canManageTests={canManageTests}
                  judgedMetricSlas={judgedSlas}
                />
              </Suspense>
            </LazyLoadBoundary>
          </div>
        )}
      </div>
    </section>
  )
}

function NoRequestSamplesDiagnostics({
  testId,
  test,
  projectId,
  metrics,
  history,
  runFinished,
  canManageTests,
  judgedMetricSlas: judgedSlas,
  defaultOpen = false,
}: {
  testId?: string
  test: TestSummary
  projectId?: string
  metrics?: LiveMetrics
  history: MetricsHistoryPoint[]
  runFinished: boolean
  canManageTests: boolean
  judgedMetricSlas: ReturnType<typeof judgedMetricSlas>
  defaultOpen?: boolean
}) {
  const [open, setOpen] = useState(defaultOpen)
  useEffect(() => {
    if (defaultOpen) setOpen(true)
  }, [defaultOpen])
  return (
    <section className="command-panel" aria-label="Live diagnostics">
      <div className="command-panel-header">
        <h3>Protocol, telemetry &amp; monitor diagnostics</h3>
        <button
          type="button"
          className="btn btn-ghost btn-sm"
          aria-expanded={open}
          onClick={() => setOpen(prev => !prev)}
        >
          {open ? 'Hide diagnostics' : 'Open diagnostics'}
        </button>
      </div>
      {open && (
        <LazyLoadBoundary title="Live diagnostics could not be loaded.">
          <Suspense fallback={<LoadingState what="live diagnostics" inline />}>
            <CommandCenterLiveDiagnostics
              testId={testId}
              test={test}
              projectId={projectId}
              metrics={metrics}
              history={history}
              runFinished={runFinished}
              canManageTests={canManageTests}
              judgedMetricSlas={judgedSlas}
            />
          </Suspense>
        </LazyLoadBoundary>
      )}
    </section>
  )
}

/** A run's metric SLA table, loaded on use. */
function CommandCenterMetricSlaTable({ status }: { status: MetricSlaLiveStatusState }) {
  return (
    <LazyLoadBoundary title="Metric SLAs could not be loaded.">
      <Suspense fallback={<LoadingState what="metric SLAs" inline />}>
        <MetricSlaLiveStatus
          slas={status.slas}
          results={status.results}
          provisional={status.provisional}
          final={status.final}
          ended={status.ended}
          preparing={status.preparing}
          unavailable={status.unavailable}
          refreshFailed={Boolean(status.error)}
        />
      </Suspense>
    </LazyLoadBoundary>
  )
}

/** Without request samples neither Ops nor the graph wall renders, so a run's metric SLAs are shown on their own. */
function NoRequestSamplesMetricSlas({ status }: { status: MetricSlaLiveStatusState }) {
  if (!hasMetricSlaStatus(status)) return null
  return (
    <div className="command-panel command-no-samples-metric-slas">
      <CommandCenterMetricSlaTable status={status} />
    </div>
  )
}

export function stabilizeErrorRowOrder(
  sortedRows: ErrorPattern[],
  viewKey: string,
  previous: { viewKey: string; ids: string[] },
): ErrorPattern[] {
  if (previous.viewKey !== viewKey || previous.ids.length === 0) return sortedRows
  const byId = new Map(sortedRows.map(row => [row.id, row]))
  const stable = previous.ids.flatMap(id => {
    const row = byId.get(id)
    if (!row) return []
    byId.delete(id)
    return [row]
  })
  for (const row of sortedRows) {
    if (byId.delete(row.id)) stable.push(row)
  }
  return stable
}

interface MetricTableSection<Row> {
  id: string
  label: string
  /** What a row is, for the section's count ("transaction"). */
  noun: string
  /** The heading row's figures, drawn with the table's own columns. */
  summary: Row
  rows: Row[]
}

interface MetricColumn<Row> {
  label: string
  sortKey: string
  align?: 'right'
  render: (row: Row) => ReactNode
  className?: (row: Row) => string
}

// One metrics table with a column picker; the name column always shows.
function MetricColumnsTable<Row extends { id: string }>({
  label,
  caption,
  columns,
  essentialColumns,
  memoryKey,
  rows,
  rowProps,
  sections,
  sectionsOpen = false,
  sort,
  onSort,
  emptyMessage,
}: {
  label: string
  caption: string
  columns: MetricColumn<Row>[]
  essentialColumns: number[]
  memoryKey: string
  rows: Row[]
  rowProps?: (row: Row) => HTMLAttributes<HTMLTableRowElement> | undefined
  /** Rows nested under heading rows (a group and its transactions); replaces rows. */
  sections?: MetricTableSection<Row>[]
  /** Every section shows its rows, as while a filter is applied. */
  sectionsOpen?: boolean
  sort: CommandSortState
  onSort: (key: string, label?: string) => void
  emptyMessage: string
}) {
  const [visible, setVisible] = useCommandViewState(memoryKey, essentialColumns)
  const [collapsed, setCollapsed] = useState<Set<string>>(() => new Set())
  const toggleSection = (id: string) => setCollapsed(previous => {
    const next = new Set(previous)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    return next
  })
  const fullMetrics = visible.length === columns.length
  const cellClass = (column: MetricColumn<Row>, row: Row) => [column.align === 'right' ? 'numeric' : '', column.className?.(row) ?? ''].filter(Boolean).join(' ') || undefined
  return (
    <div className="command-data-table-wrap" role="tabpanel" aria-label={label} tabIndex={0}>
      <p className="command-table-caption">{caption}</p>
      <label className="command-column-preset"><input type="checkbox" checked={fullMetrics} onChange={event => setVisible(event.target.checked ? columns.map((_, index) => index) : essentialColumns)} /> Show all {columns.length} metrics</label>
      <details className="command-column-picker"><summary>Choose columns</summary>
        <div>{columns.map((column, index) => <label key={column.sortKey}><input type="checkbox" checked={visible.includes(index)} disabled={index === 0} onChange={event => setVisible(previous => event.target.checked ? [...previous, index] : previous.filter(item => item !== index))} />{column.label}</label>)}</div>
      </details>
      <table className={`command-data-table command-scenario-table ${fullMetrics ? 'full-metrics' : 'essential-metrics'}`}>
        <thead>
          <tr>
            {columns.map((column, index) => <SortableHeader key={column.sortKey} hidden={!visible.includes(index)} label={column.label} sortKey={column.sortKey} sort={sort} onSort={onSort} align={column.align} />)}
          </tr>
        </thead>
        <tbody>
          {sections ? sections.map(section => {
            const open = sectionsOpen || !collapsed.has(section.id)
            return (
              <Fragment key={section.id}>
                <tr className="command-table-section-row">
                  {columns.map((column, index) => (
                    <td key={column.sortKey} hidden={!visible.includes(index)} className={cellClass(column, section.summary)}>
                      {index === 0 ? (
                        <button type="button" className="command-table-section-toggle" aria-expanded={open} disabled={sectionsOpen} onClick={() => toggleSection(section.id)}>
                          <span aria-hidden="true">{open ? '▾' : '▸'}</span> <strong>{section.label}</strong>
                          <span className="command-table-subtext">{section.rows.length.toLocaleString()} {section.rows.length === 1 ? section.noun : `${section.noun}s`}</span>
                        </button>
                      ) : column.render(section.summary)}
                    </td>
                  ))}
                </tr>
                {open && section.rows.map(row => (
                  <tr key={row.id} className="command-table-child-row">
                    {columns.map((column, index) => (
                      <td key={column.sortKey} hidden={!visible.includes(index)} className={cellClass(column, row)}>{column.render(row)}</td>
                    ))}
                  </tr>
                ))}
              </Fragment>
            )
          }) : rows.map(row => (
            <tr key={row.id} {...rowProps?.(row)}>
              {columns.map((column, index) => (
                <td key={column.sortKey} hidden={!visible.includes(index)} className={cellClass(column, row)}>{column.render(row)}</td>
              ))}
            </tr>
          ))}
          {(sections ? sections.length === 0 : rows.length === 0) && <EmptyTableRow colSpan={visible.length} message={emptyMessage} />}
        </tbody>
      </table>
    </div>
  )
}

// hasBrowserGroups is the run's, not the filtered rows': filtering never
// changes the table's columns.
function GroupRunTable({
  active = true,
  runId,
  rows,
  rawGroups,
  hasBrowserGroups,
  sort,
  onSort,
  onOpenGroupSettings,
  onEditScript,
  onOpenAdjustRun,
  emptyMessage,
}: {
  active?: boolean
  runId?: string
  rows: GroupRunRow[]
  rawGroups: CommandGroup[]
  hasBrowserGroups: boolean
  sort: CommandSortState
  onSort: (key: string, label?: string) => void
  onOpenGroupSettings?: (groupName: string, kind: GroupSettingsDialogKind) => void
  onEditScript?: (scriptId: string) => void
  onOpenAdjustRun?: () => void
  emptyMessage: string
}) {
  const basis = useContext(CommandMetricBasisContext)
  const countBasis = errorRateBasisLabel(basis.errorBasis)
  const [groupMenu, setGroupMenu] = useState<GroupActionsMenuRequest | null>(null)
  const closeGroupMenu = useCallback(() => setGroupMenu(null), [])
  useEffect(() => {
    setGroupMenu(null)
  }, [active, runId])
  const rawGroupByName = useMemo(() => new Map(rawGroups.map(group => [group.name, group])), [rawGroups])
  const isGoalRun = rawGroups[0]?.targetMode === 'tps'
  const hasRowActions = Boolean(onOpenGroupSettings || onEditScript || onOpenAdjustRun)

  const openMenuForGroup = (groupName: string, x: number, y: number, anchor: HTMLElement | null) => {
    if (!active || !hasRowActions) return
    const rawGroup = rawGroupByName.get(groupName)
    setGroupMenu({
      group: groupName,
      scriptId: rawGroup?.scriptId,
      x,
      y,
      anchor,
    })
  }

  const columns: MetricColumn<GroupRunRow>[] = [
    {
      label: 'Group',
      sortKey: 'name',
      render: row => {
        const rawGroup = rawGroupByName.get(row.name)
        const rampNote = rawGroup?.activeVuserRamp ? `ramp → ${formatNumber(rawGroup.activeVuserRamp.target_vusers)} VU` : ''
        const profileNote = isGoalRun && rawGroup?.profile
          ? `point ${rawGroup.profile.point}/${rawGroup.profile.points}${rawGroup.profile.next ? `, next ${formatNumber(rawGroup.profile.next.target, 1)} TPS in ${formatRunClock(rawGroup.profile.next.inSeconds)}` : ''}`
          : ''
        const suggestedNote = isGoalRun && rawGroup?.suggestedVusers !== undefined ? `suggested ${formatNumber(rawGroup.suggestedVusers)} VU` : ''
        const subtext = [rampNote, profileNote, suggestedNote].filter(Boolean).join(' · ')
        const canOpenGroupMenu = Boolean(onOpenGroupSettings || (onEditScript && rawGroup?.scriptId) || onOpenAdjustRun)
        return canOpenGroupMenu ? (
          <div className="command-group-table-identity">
            <button
              type="button"
              className="command-group-name"
              aria-label={`${row.name} group actions`}
              aria-haspopup="menu"
              onKeyDown={(event) => {
                if (event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10')) {
                  event.preventDefault()
                  const rect = event.currentTarget.getBoundingClientRect()
                  openMenuForGroup(row.name, rect.left + 16, rect.bottom + 4, event.currentTarget)
                }
              }}
              onClick={(event) => {
                const rect = event.currentTarget.getBoundingClientRect()
                openMenuForGroup(row.name, rect.left + 16, rect.bottom + 4, event.currentTarget)
              }}
            >
              {rawGroup?.color && <i style={{ background: rawGroup.color }} />}
              <span>
                <strong>{row.name} <span aria-hidden="true">⌄</span></strong>
                {subtext && <small>{subtext}</small>}
              </span>
            </button>
          </div>
        ) : (
          <span className="command-group-name">
            {rawGroup?.color && <i style={{ background: rawGroup.color }} />}
            <span>
              <strong>{row.name}</strong>
              {subtext && <small>{subtext}</small>}
            </span>
          </span>
        )
      },
    },
    { label: 'Protocol', sortKey: 'protocol', render: row => row.protocol },
    { label: 'Current VUsers', sortKey: 'currentVusers', align: 'right', render: row => formatOptionalNumber(row.currentVusers) },
    { label: 'Target VUsers', sortKey: 'targetVusers', align: 'right', render: row => formatOptionalNumber(row.targetVusers) },
    { label: rateHeader(basis), sortKey: 'rate', align: 'right', render: row => formatOptionalNumber(row.rate, 1) },
    { label: 'Target TPS', sortKey: 'targetTps', align: 'right', render: row => formatOptionalNumber(row.targetTps, 1) },
    { label: 'Gap to target', sortKey: 'throughputGap', align: 'right', render: row => formatGapToTarget(row.throughputGap) ?? MISSING_VALUE, className: row => typeof row.throughputGap === 'number' ? metricTone(Math.abs(row.throughputGap), 5, 15) : '' },
    { label: `${basis.population === 'requests' ? 'Requests' : 'Transactions'} (${countBasis})`, sortKey: 'attempts', align: 'right', render: row => formatOptionalNumber(row.attempts) },
    { label: `Failed (${countBasis})`, sortKey: 'errors', align: 'right', render: row => formatOptionalNumber(row.errors) },
    { label: errorRateHeader(basis), sortKey: 'errorPct', align: 'right', render: row => row.errorPct === undefined ? MISSING_VALUE : formatPercent(row.errorPct), className: row => row.errorPct === undefined ? '' : metricTone(row.errorPct, 0.75, 1.5) },
    { label: 'ART (ms)', sortKey: 'art', align: 'right', render: row => formatOptionalMs(row.art) },
    { label: 'P50 (ms)', sortKey: 'p50', align: 'right', render: row => formatOptionalMs(row.p50) },
    { label: 'P90 (ms)', sortKey: 'p90', align: 'right', render: row => formatOptionalMs(row.p90) },
    { label: 'P95 (ms)', sortKey: 'p95', align: 'right', render: row => formatOptionalMs(row.p95) },
    { label: 'P99 (ms)', sortKey: 'p99', align: 'right', render: row => formatOptionalMs(row.p99) },
    // Browser groups' journeys, only in a run that has them.
    ...(hasBrowserGroups ? [{ label: `Journeys/min (${JOURNEY_RATE_WINDOW})`, sortKey: 'journeysPerMin', align: 'right' as const, render: (row: GroupRunRow) => formatOptionalNumber(row.journeysPerMin, 1) }] : []),
  ]
  const guardrailNote = isGoalRun ? runVuserGuardrail(rawGroups[0]) : undefined
  const essentialColumns = isGoalRun
    ? (hasBrowserGroups ? [0, 2, 4, 5, 6, 9, 13, 15] : [0, 2, 4, 5, 6, 9, 13])
    : (hasBrowserGroups ? [0, 2, 3, 4, 9, 13, 15] : [0, 2, 3, 4, 9, 13])
  const memoryKey = isGoalRun
    ? (hasBrowserGroups ? 'groupColumnsGoalBrowser' : 'groupColumnsGoal')
    : (hasBrowserGroups ? 'groupColumnsBrowser' : 'groupColumns')
  return (
    <>
      <MetricColumnsTable
        // A run with browser groups or goal targets starts with its tailored default columns.
        key={`${isGoalRun ? 'goal' : 'vusers'}-${hasBrowserGroups ? 'browser' : 'plain'}`}
        label="Groups"
        caption={`Throughput is ${rateWindowPhrase(basis)}; attempts, failures and error rates are ${countBasis}. Response times are the last sample's, for transactions.${hasBrowserGroups ? " Journeys/min count each browser group's iterations, passed or failed." : ''}${guardrailNote ? ` ${guardrailNote}` : ''}`}
        columns={columns}
        essentialColumns={essentialColumns}
        memoryKey={memoryKey}
        rows={rows}
        rowProps={hasRowActions ? (row) => {
          const rawGroup = rawGroupByName.get(row.name)
          const rowHasActions = Boolean(onOpenGroupSettings || (onEditScript && rawGroup?.scriptId) || onOpenAdjustRun)
          if (!rowHasActions) return undefined
          return {
            tabIndex: 0,
            onContextMenu: (event) => {
              event.preventDefault()
              openMenuForGroup(row.name, event.clientX, event.clientY, event.currentTarget.querySelector<HTMLElement>('.command-group-name') || event.currentTarget)
            },
            onKeyDown: (event) => {
              if (event.target !== event.currentTarget) return
              if (event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10')) {
                event.preventDefault()
                const rect = event.currentTarget.getBoundingClientRect()
                openMenuForGroup(row.name, rect.left + 16, rect.bottom + 4, event.currentTarget)
              }
            },
          }
        } : undefined}
        sort={sort}
        onSort={onSort}
        emptyMessage={emptyMessage}
      />
      {active && <CommandGroupActionsMenu
        request={groupMenu}
        onClose={closeGroupMenu}
        onOpenGroupSettings={onOpenGroupSettings}
        onEditScript={onEditScript}
        onAdjustRun={onOpenAdjustRun}
      />}
    </>
  )
}

function transactionRowSlaStatusLabel(status: TransactionResponseTimeSLAResult['status']): string {
  if (status === 'fail') return 'Fail'
  if (status === 'pass') return 'Pass'
  if (status === 'not_observed') return 'Not observed'
  return 'Not evaluated'
}

// The Transactions table lists each group, then the transactions it ran:
// rows are the filtered, sorted transaction rows; allRows (unfiltered) give
// each group's heading its totals, so a filter never shrinks them.
function TransactionRunTable({ rows, allRows, groupRows, filtered, sort, onSort, emptyMessage }: { rows: TransactionRunRow[]; allRows: TransactionRunRow[]; groupRows: GroupRunRow[]; filtered: boolean; sort: CommandSortState; onSort: (key: string, label?: string) => void; emptyMessage: string }) {
  const basis = useContext(CommandMetricBasisContext)
  const hasSlaRows = allRows.some(row => row.slaStatus !== undefined || row.slaThresholdMs !== undefined)
  const columns: MetricColumn<TransactionRunRow>[] = [
    { label: 'Group / transaction', sortKey: 'name', render: row => <strong>{row.name}</strong> },
    { label: 'Protocol', sortKey: 'protocol', render: row => row.protocol },
    { label: `TPS (${basis.rateWindow})`, sortKey: 'tps', align: 'right', render: row => formatOptionalNumber(row.tps, 1) },
    { label: 'Attempts (last sample)', sortKey: 'attempts', align: 'right', render: row => formatOptionalNumber(row.attempts) },
    { label: 'Failed (last sample)', sortKey: 'errors', align: 'right', render: row => formatOptionalNumber(row.errors) },
    { label: 'Error rate (last sample)', sortKey: 'errorPct', align: 'right', render: row => formatPercent(row.errorPct), className: row => metricTone(row.errorPct, 0.75, 1.5) },
    { label: 'ART (ms)', sortKey: 'art', align: 'right', render: row => formatOptionalMs(row.art) },
    { label: 'P50 (ms)', sortKey: 'p50', align: 'right', render: row => formatOptionalMs(row.p50) },
    { label: 'P90 (ms)', sortKey: 'p90', align: 'right', render: row => formatOptionalMs(row.p90) },
    { label: 'P95 (ms)', sortKey: 'p95', align: 'right', render: row => formatOptionalMs(row.p95) },
    { label: 'P99 (ms)', sortKey: 'p99', align: 'right', render: row => formatOptionalMs(row.p99) },
    ...(hasSlaRows ? [
      {
        label: 'SLA target',
        sortKey: 'slaThresholdMs',
        align: 'right' as const,
        render: (row: TransactionRunRow) => row.slaThresholdMs !== undefined ? formatOptionalMs(row.slaThresholdMs) : MISSING_VALUE,
      },
      {
        label: 'SLA missed',
        sortKey: 'slaMissedPct',
        align: 'right' as const,
        render: (row: TransactionRunRow) => {
          if (!row.slaStatus) return MISSING_VALUE
          const pct = (row.slaEligibleCount ?? 0) > 0 && row.slaMissedPct !== undefined
            ? formatPercent(row.slaMissedPct)
            : MISSING_VALUE
          return (
            <span>
              {pct}{' '}
              <span className={`transaction-sla-status transaction-sla-status-${row.slaStatus}`}>
                <span className="sr-only">SLA status: </span>
                {transactionRowSlaStatusLabel(row.slaStatus)}
              </span>
            </span>
          )
        },
      },
    ] : []),
  ]
  const sections = useMemo(() => transactionTableSections(rows, allRows, groupRows, sort), [rows, allRows, groupRows, sort])
  return (
    <MetricColumnsTable
      key={hasSlaRows ? 'sla' : 'plain'}
      label="Transactions"
      caption={`Each group, then the transactions it ran. TPS is ${rateWindowPhrase(basis)}; attempts, failures, error rates and response times are the last sample's. A group's TPS, attempts and failures add up its transactions', its ART averages theirs by attempts, and its percentiles are the group's own.`}
      columns={columns}
      essentialColumns={hasSlaRows ? [0, 2, 3, 5, 9, 11, 12] : [0, 2, 3, 5, 9]}
      // The Group column became each group's heading row: earlier remembered
      // choices name other columns.
      memoryKey={hasSlaRows ? 'transactionColumnsGroupedSla' : 'transactionColumnsGrouped'}
      rows={rows}
      sections={sections}
      sectionsOpen={filtered}
      sort={sort}
      onSort={onSort}
      emptyMessage={emptyMessage}
    />
  )
}

function ErrorDetailsTable({
  rows,
  hasErrors,
  recordedErrors,
  sort,
  selectedError,
  selectedEvidence,
  activeEvidence,
  evidenceLoading,
  evidenceError,
  onSort,
  onErrorSelect,
  onEvidenceSelect,
}: {
  rows: ErrorPattern[]
  hasErrors: boolean
  recordedErrors: number
  sort: CommandSortState
  selectedError?: ErrorPattern
  selectedEvidence: LiveErrorEvidence[]
  activeEvidence?: LiveErrorEvidence
  evidenceLoading: boolean
  evidenceError: string
  onSort: (key: string, label?: string) => void
  onErrorSelect: (errorId: string) => void
  onEvidenceSelect: (evidenceId: string) => void
}) {
  return (
    <div className="command-error-table-layout" role="tabpanel" aria-label="Error details">
      <div className="command-data-table-wrap command-error-pattern-table-wrap">
        <table className="command-data-table command-error-table" aria-label="Error patterns">
          <thead>
            <tr>
              <SortableHeader label="Error" sortKey="title" sort={sort} onSort={onSort} />
              <SortableHeader label="Count" sortKey="count" sort={sort} onSort={onSort} align="right" />
              <SortableHeader label="Share of errors" sortKey="rate" sort={sort} onSort={onSort} align="right" />
              <SortableHeader label="Status" sortKey="statusCode" sort={sort} onSort={onSort} align="right" />
              <SortableHeader label="Affected groups" sortKey="group" sort={sort} onSort={onSort} />
              <SortableHeader label="Actions" sortKey="transaction" sort={sort} onSort={onSort} />
              <SortableHeader label="First seen" sortKey="firstSeen" sort={sort} onSort={onSort} />
              <SortableHeader label="Latest seen" sortKey="latestSeen" sort={sort} onSort={onSort} />
              <SortableHeader label="Evidence" sortKey="evidenceCount" sort={sort} onSort={onSort} align="right" />
            </tr>
          </thead>
          <tbody>
            {rows.map(row => (
              <tr
                key={row.id}
                className={selectedError?.id === row.id ? 'selected' : ''}
                tabIndex={0}
                aria-selected={selectedError?.id === row.id}
                onClick={() => onErrorSelect(row.id)}
                onKeyDown={event => activateSelectableRow(event, () => onErrorSelect(row.id))}
              >
                <td><strong>{row.title}</strong><span className="command-table-subtext">{errorPatternSubtext(row)}</span></td>
                <td className="numeric">{formatNumber(row.count)}</td>
                <td className="numeric">{formatPercent(row.rate)}</td>
                <td className="numeric">{row.statusCode || MISSING_VALUE}</td>
                <td>{row.affectedGroups.join(', ') || row.group}</td>
                <td>{row.actions.join(', ') || row.transaction}</td>
                <td>{row.firstSeen}</td>
                <td>{row.latestSeen}</td>
                <td className="numeric">{row.evidenceCount ?? selectedEvidence.length}</td>
              </tr>
            ))}
            {rows.length === 0 && <EmptyTableRow colSpan={9} message={hasErrors ? "No matching errors. Try clearing the filter." : recordedErrors > 0 ? "Errors recorded; signatures are not available yet." : "No errors recorded."} />}
          </tbody>
        </table>
      </div>
      {selectedError && rows.some(row => row.id === selectedError.id) && <ErrorEvidencePanel
        selectedError={selectedError}
        evidence={selectedEvidence}
        activeEvidence={activeEvidence}
        loading={evidenceLoading}
        error={evidenceError}
        onEvidenceSelect={onEvidenceSelect}
      />}
    </div>
  )
}

function ErrorEvidencePanel({
  selectedError,
  evidence,
  activeEvidence,
  loading,
  error,
  onEvidenceSelect,
}: {
  selectedError?: ErrorPattern
  evidence: LiveErrorEvidence[]
  activeEvidence?: LiveErrorEvidence
  loading: boolean
  error: string
  onEvidenceSelect: (evidenceId: string) => void
}) {
  if (!selectedError) {
    return (
      <div className="command-evidence-panel empty">
        <strong>No error selected</strong>
        <span>Error evidence appears after selecting a signature.</span>
      </div>
    )
  }

  return (
    <div className="command-evidence-panel" aria-label="Live error evidence" aria-busy={loading}>
      <div className="command-evidence-header">
        <div>
          <span>Selected error</span>
          <strong>{selectedError.title}</strong>
        </div>
        <small>{selectedError.evidenceCount ?? evidence.length} captured samples</small>
      </div>
      {error && <p className="command-table-status danger">{error}</p>}
      {!loading && !error && evidence.length === 0 && (
        <p className="command-table-status">
          Snapshot evidence unavailable for this live signature. Capture requires `snapshot_on_error` and a failed transaction snapshot.
        </p>
      )}
      {evidence.length > 0 && (
        <>
          <div className="command-data-table-wrap command-evidence-table-wrap">
            <table className="command-data-table command-evidence-table" role="grid" aria-label="Captured error evidence">
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Action</th>
                  <th>Group</th>
                  <th className="numeric">Duration</th>
                  <th className="numeric">Status</th>
                  <th>Error</th>
                </tr>
              </thead>
              <tbody>
                {evidence.map(item => (
                  <tr
                    key={item.id}
                    className={activeEvidence?.id === item.id ? 'selected' : ''}
                    tabIndex={0}
                    aria-selected={activeEvidence?.id === item.id}
                    onClick={() => onEvidenceSelect(item.id)}
                    onKeyDown={event => activateSelectableRow(event, () => onEvidenceSelect(item.id))}
                  >
                    <td>{formatTimeValue(item.timestamp)}</td>
                    <td>{item.action}</td>
                    <td>{item.group || MISSING_VALUE}</td>
                    <td className="numeric">{formatOptionalMs(item.duration_ms)}</td>
                    <td className="numeric">{item.status_code || item.status}</td>
                    <td>{item.error_message || item.signature}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {activeEvidence && <EvidenceSnapshotDetail evidence={activeEvidence} />}
        </>
      )}
    </div>
  )
}

function activateSelectableRow(event: ReactKeyboardEvent<HTMLElement>, activate: () => void) {
  if (event.key !== 'Enter' && event.key !== ' ') return
  event.preventDefault()
  activate()
}

function EvidenceSnapshotDetail({ evidence }: { evidence: LiveErrorEvidence }) {
  const snapshot = evidence.snapshot
  return (
    <div className="command-evidence-detail" aria-label="Request and response evidence">
      <div className="command-evidence-detail-title">
        <strong>{evidence.action}</strong>
        <span>{evidence.group || 'Ungrouped'} / {formatOptionalMs(evidence.duration_ms)}</span>
      </div>
      {!snapshot && (
        <p className="command-table-status">Snapshot evidence unavailable for this event.</p>
      )}
      {snapshot && (
        <div className="command-snapshot-grid">
          <section>
            <span className="scenario-script-detail-label">Request headers</span>
            <SnapshotTextPreview
              text={formatSnapshotRequestLineAndHeaders(snapshotSection(snapshot))}
              preClassName="command-snapshot-pre"
            />
            <span className="scenario-script-detail-label">Request body</span>
            <SnapshotBodyPreview
              body={snapshot.request_body}
              headers={snapshot.request_headers}
              emptyMessage="No request body captured"
              preClassName="command-snapshot-pre"
            />
          </section>
          <section>
            <span className="scenario-script-detail-label">Response headers</span>
            <SnapshotTextPreview
              text={formatSnapshotResponseStatusAndHeaders(snapshotSection(snapshot), evidence.status_code)}
              preClassName="command-snapshot-pre"
            />
            <ResourceSnapshotList snapshot={snapshot} />
            <span className="scenario-script-detail-label">Response body</span>
            <SnapshotBodyPreview
              body={snapshot.response_body}
              headers={snapshot.response_headers}
              emptyMessage="No response body captured"
              preClassName="command-snapshot-pre"
              copyFieldName="conversationId"
            />
          </section>
        </div>
      )}
    </div>
  )
}

function InfrastructureTable({
  rows,
  sort,
  onSort,
}: {
  rows: InfrastructureRow[]
  sort: CommandSortState
  onSort: (key: string, label?: string) => void
}) {
  return (
    <div className="command-data-table-wrap" role="tabpanel" aria-label="Infrastructure details">
      <table className="command-data-table command-infra-table">
        <thead>
          <tr>
            <SortableHeader label="Type" sortKey="type" sort={sort} onSort={onSort} />
            <SortableHeader label="Generator" sortKey="generatorId" sort={sort} onSort={onSort} />
            <SortableHeader label="Target" sortKey="target" sort={sort} onSort={onSort} />
            <SortableHeader label="Region" sortKey="region" sort={sort} onSort={onSort} />
            <SortableHeader label="Active VU" sortKey="activeVusers" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="TPS" sortKey="tps" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="Error rate" sortKey="errorPct" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="P95 (ms)" sortKey="p95" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="P99 (ms)" sortKey="p99" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="Saturation" sortKey="saturation" sort={sort} onSort={onSort} />
            <SortableHeader label="CPU (%)" sortKey="cpu" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="Memory" sortKey="memory" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="Reserved %" sortKey="reserved" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="Remaining %" sortKey="remaining" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="Network" sortKey="network" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="Disk (%)" sortKey="disk" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="GC (ms)" sortKey="gc" sort={sort} onSort={onSort} align="right" />
            <SortableHeader label="Impact" sortKey="impact" sort={sort} onSort={onSort} />
          </tr>
        </thead>
        <tbody>
          {rows.map(row => (
            <tr key={row.id} className={`command-infra-row ${row.saturation}`}>
              <td>{row.type}</td>
              <td><strong>{row.generatorId}</strong></td>
              <td>{row.target}</td>
              <td>{row.region}</td>
              <td className="numeric">{formatOptionalNumber(row.activeVusers)}</td>
              <td className="numeric">{formatOptionalNumber(row.tps, 1)}</td>
              <td className={`numeric ${metricTone(row.errorPct || 0, 0.75, 1.5)}`}>{formatOptionalPercent(row.errorPct)}</td>
              <td className="numeric">{formatOptionalMs(row.p95)}</td>
              <td className="numeric">{formatOptionalMs(row.p99)}</td>
              <td><span className={`command-state-chip ${row.saturation}`}>{row.saturation}</span><span className="command-table-subtext">{row.saturation === 'unknown' ? 'Telemetry unavailable' : row.impact}</span></td>
              <td className="numeric">{formatOptionalPercent(row.cpu)}</td>
              <td className="numeric">{row.memory === undefined && row.memoryMb !== undefined ? `${formatOptionalNumber(row.memoryMb)} MB` : formatOptionalPercent(row.memory)}</td>
              <td className="numeric">{formatOptionalPercent(row.reserved)}</td>
              <td className="numeric">{formatOptionalPercent(row.remaining)}</td>
              <td className="numeric">{row.network === undefined ? MISSING_VALUE : `${formatOptionalNumber(row.network, 1)}${row.networkUnit ? ` ${row.networkUnit}` : ''}`}</td>
              <td className="numeric">{formatOptionalPercent(row.disk)}</td>
              <td className="numeric">{formatOptionalMs(row.gc)}</td>
              <td>{row.impact}</td>
            </tr>
          ))}
          {rows.length === 0 && <EmptyTableRow colSpan={18} message="No infrastructure rows match the current filter." />}
        </tbody>
      </table>
    </div>
  )
}

function SortableHeader({
  label,
  sortKey,
  sort,
  onSort,
  align,
  hidden,
}: {
  label: string
  sortKey: string
  sort: CommandSortState
  onSort: (key: string, label?: string) => void
  align?: 'right'
  hidden?: boolean
}) {
  const active = sort.key === sortKey
  return (
      <th scope="col" hidden={hidden} className={align === 'right' ? 'numeric' : undefined} aria-sort={active ? (sort.direction === 'asc' ? 'ascending' : 'descending') : undefined}>
      <button type="button" onClick={() => onSort(sortKey, label)}>
        <span>{label}</span>
        <small aria-hidden="true">{active ? (sort.direction === 'asc' ? '▲' : '▼') : '·'}</small>
      </button>
    </th>
  )
}

function EmptyTableRow({ colSpan, message }: { colSpan: number; message: string }) {
  return (
    <tr>
      <td colSpan={colSpan} className="command-table-empty">{message}</td>
    </tr>
  )
}

function buildInfrastructureRows(groups: CommandGroup[], metrics?: LiveMetrics): InfrastructureRow[] {
  const rows: InfrastructureRow[] = []
  Object.values(metrics?.generator_resources || {}).forEach(generator => {
    const resources = generator.resources
    rows.push({
      id: `generator-${generator.generator_id}`,
      type: 'Generator',
      generatorId: generator.generator_id,
      target: generator.target,
      region: generator.region || 'unassigned',
      activeVusers: generator.active_vusers,
      tps: generator.tps,
      errorPct: generator.error_pct,
      p95: generator.p95_ms,
      p99: generator.p99_ms,
      saturation: generator.saturation_state || 'unknown',
      ...generatorResourceColumns(resources),
      reserved: generator.pod_capacity?.state === 'ready' ? generator.pod_capacity.reserved_pct : undefined,
      remaining: generator.pod_capacity?.state === 'ready' ? generator.pod_capacity.remaining_pct : undefined,
      impact: generator.impact_reasons?.join(', ') || (generator.saturation_state && generator.saturation_state !== 'unknown' ? (generator.saturation_state === 'clear' ? 'No pressure reported' : 'Generator reported pressure; no reason supplied') : 'Telemetry unavailable'),
    })
  })

  const capacity = metrics?.capacity_status
  Object.entries(capacity?.by_region || {}).forEach(([region, value]) => {
    rows.push({
      id: `capacity-region-${region}`,
      type: 'Capacity',
      generatorId: 'region pool',
      target: 'capacity allocation',
      region,
      activeVusers: value.allocated_vusers,
      saturation: value.rejected_vusers && value.rejected_vusers > 0 ? 'danger' : value.queued_vusers && value.queued_vusers > 0 ? 'warning' : 'clear',
      impact: `queued ${formatNumber(value.queued_vusers || 0)} / rejected ${formatNumber(value.rejected_vusers || 0)}`,
    })
  })
  Object.entries(capacity?.by_protocol || {}).forEach(([protocol, value]) => {
    rows.push({
      id: `capacity-protocol-${protocol}`,
      type: 'Capacity',
      generatorId: protocol,
      target: 'protocol allocation',
      region: 'all regions',
      activeVusers: value.allocated_vusers,
      saturation: value.rejected_vusers && value.rejected_vusers > 0 ? 'danger' : value.queued_vusers && value.queued_vusers > 0 ? 'warning' : 'clear',
      impact: `queued ${formatNumber(value.queued_vusers || 0)} / rejected ${formatNumber(value.rejected_vusers || 0)}`,
    })
  })

  metrics?.latency?.targets?.forEach(target => {
    const probePrefix = target.probe_total_ms !== undefined ? `probe ${formatOptionalMs(target.probe_total_ms)} · ` : ''
    rows.push({
      id: `route-${target.name}-${target.endpoint}`,
      type: 'Route',
      generatorId: target.name,
      target: target.endpoint,
      region: target.ip || 'route probe',
      saturation: target.last_success ? target.route_status || 'clear' : 'danger',
      network: target.latency_ms,
      networkUnit: target.latency_ms !== undefined ? 'ms' : undefined,
      impact: `${!target.last_success ? 'Probe failed · ' : target.route_status && target.route_status !== 'clear' ? 'Route probe reported ' + target.route_status + ' · ' : ''}${probePrefix}dns ${formatOptionalMs(target.dns_ms)} / connect ${formatOptionalMs(target.connect_ms)} / ttfb ${formatOptionalMs(target.ttfb_ms)}`,
    })
  })

  if (rows.length === 0 && metrics?.resources) {
    rows.push({
      id: 'aggregate-resources',
      type: 'Generator',
      generatorId: 'aggregate',
      target: 'controller snapshot',
      region: 'all',
      activeVusers: metrics.active_vusers,
      tps: metrics.tps,
      errorPct: metrics.error_pct,
      p95: metrics.p95_ms,
      p99: metrics.p99_ms,
      saturation: 'clear',
      ...generatorResourceColumns(metrics.resources),
      impact: 'aggregate live metrics',
    })
  }

  return rows
}


function formatOptionalNumber(value?: number, digits = 0) {
  if (typeof value !== 'number' || !Number.isFinite(value)) return MISSING_VALUE
  return formatNumber(value, digits)
}

function formatOptionalMs(value?: number) {
  if (typeof value !== 'number' || !Number.isFinite(value)) return MISSING_VALUE
  return `${formatNumber(value)} ms`
}

function formatOptionalPercent(value?: number) {
  if (typeof value !== 'number' || !Number.isFinite(value)) return MISSING_VALUE
  return formatPercent(value)
}

function snapshotSection(snapshot: BrowserReplaySnapshot) {
  return {
    request_method: snapshot.request_method || MISSING_VALUE,
    request_url: snapshot.request_url || '',
    request_headers: snapshot.request_headers,
    request_body: snapshot.request_body,
    response_status: snapshot.response_status || 0,
    response_headers: snapshot.response_headers,
    response_body: snapshot.response_body,
  }
}

export function selectedGroupHistoryHasFields(data: MetricsHistoryPoint[], groupNames: string[]) {
  if (groupNames.length === 0) return false
  return groupNames.every(name => data.some(point => (
    typeof point[`${name}_vusers`] === 'number'
    || typeof point[`${name}_tps`] === 'number'
    || typeof point[`${name}_avgMs`] === 'number'
    || typeof point[`${name}_transactions`] === 'number'
    || typeof point[`${name}_errors`] === 'number'
  )))
}

export function selectedGroupLoadImpactData(data: MetricsHistoryPoint[], groups: CommandGroup[]) {
  if (groups.length === 0) return []
  const selectedNames = groups.map(group => group.name)
  const safelyScopedData = data.map(omitTransactionChartSeries)
  if (!selectedGroupHistoryHasFields(safelyScopedData, selectedNames)) return safelyScopedData
  return safelyScopedData.map(point => {
    let hasGroupData = false
    let selectedVUsers = 0
    let vuserSamples = 0
    let selectedTps = 0
    let selectedExactTps = 0
    let exactTpsSamples = 0
    let selectedAttemptedTps = 0
    let attemptedTpsSamples = 0
    let selectedTargetTps = 0
    let selectedTransactions = 0
    let selectedErrors = 0
    let tpsSamples = 0
    let weightedArt = 0
    let artWeight = 0
    let notTimedGroups = 0
    const weightedPercentiles = { p50: 0, p90: 0, p95: 0, p99: 0 }
    const percentileWeights = { p50: 0, p90: 0, p95: 0, p99: 0 }

    groups.forEach(group => {
      const groupVusers = point[`${group.name}_vusers`]
      const groupTps = point[`${group.name}_tps`]
      const groupArt = point[`${group.name}_avgMs`]
      const groupExactTps = point[`${group.name}_exactTps`]
      const groupAttemptedTps = point[`${group.name}_attemptedTps`]
      const groupTargetTps = point[`${group.name}_targetTps`]
      const groupTransactions = point[`${group.name}_transactions`]
      const groupErrors = point[`${group.name}_errors`]
      const groupNotTimed = Number(point[`${group.name}_notTimed`] ?? 0)
      const groupP50 = point[`${group.name}_p50`]
      const groupP90 = point[`${group.name}_p90`]
      const groupP95 = point[`${group.name}_p95`]
      const groupP99 = point[`${group.name}_p99`]

      if (typeof groupVusers === 'number' && Number.isFinite(groupVusers)) {
        selectedVUsers += groupVusers
        vuserSamples += 1
        hasGroupData = true
      }
      if (typeof groupTps === 'number' && Number.isFinite(groupTps)) {
        selectedTps += groupTps
        tpsSamples += 1
        hasGroupData = true
      }
      if (typeof groupExactTps === 'number' && Number.isFinite(groupExactTps)) {
        selectedExactTps += groupExactTps
        exactTpsSamples += 1
      }
      if (typeof groupAttemptedTps === 'number' && Number.isFinite(groupAttemptedTps)) {
        selectedAttemptedTps += groupAttemptedTps
        attemptedTpsSamples += 1
      }
      if (typeof groupTargetTps === 'number' && Number.isFinite(groupTargetTps)) {
        selectedTargetTps += groupTargetTps
        hasGroupData = true
      }
      if (typeof groupTransactions === 'number' && Number.isFinite(groupTransactions)) {
        selectedTransactions += groupTransactions
        hasGroupData = true
      }
      if (typeof groupErrors === 'number' && Number.isFinite(groupErrors)) {
        selectedErrors += groupErrors
        hasGroupData = true
      }
      if (typeof groupArt === 'number' && Number.isFinite(groupArt)) {
        const attempts = typeof groupTransactions === 'number' && Number.isFinite(groupTransactions) && typeof groupErrors === 'number' && Number.isFinite(groupErrors)
          ? timedCount(groupTransactions + groupErrors, groupNotTimed)
          : 0
        const weight = attempts > 0 ? attempts : typeof groupVusers === 'number' && Number.isFinite(groupVusers) && groupVusers > 0 ? groupVusers : 1
        weightedArt += groupArt * weight
        artWeight += weight
        hasGroupData = true
      }
      const attempts = typeof groupTransactions === 'number' && Number.isFinite(groupTransactions) && typeof groupErrors === 'number' && Number.isFinite(groupErrors)
        ? timedCount(groupTransactions + groupErrors, groupNotTimed)
        : 0
      if (groupNotTimed > 0) notTimedGroups += 1
      if (attempts > 0) {
        // Weight each percentile only by the attempts of groups that actually
        // reported it. A group that omits a percentile (e.g. p95) must not
        // inflate that percentile's denominator, which would bias the aggregate
        // toward zero in proportion to the omitting group's traffic.
        if (typeof groupP50 === 'number' && Number.isFinite(groupP50)) {
          weightedPercentiles.p50 += groupP50 * attempts
          percentileWeights.p50 += attempts
          hasGroupData = true
        }
        if (typeof groupP90 === 'number' && Number.isFinite(groupP90)) {
          weightedPercentiles.p90 += groupP90 * attempts
          percentileWeights.p90 += attempts
          hasGroupData = true
        }
        if (typeof groupP95 === 'number' && Number.isFinite(groupP95)) {
          weightedPercentiles.p95 += groupP95 * attempts
          percentileWeights.p95 += attempts
          hasGroupData = true
        }
        if (typeof groupP99 === 'number' && Number.isFinite(groupP99)) {
          weightedPercentiles.p99 += groupP99 * attempts
          percentileWeights.p99 += attempts
          hasGroupData = true
        }
      }
    })

    // The point's exact and attempted TPS are the whole run's. A goal
    // comparison reads them before `tps`, so left as they are it would set
    // every group's throughput against the selected groups' target. They are
    // rescoped only when every selected group reports its own; otherwise
    // they are dropped and the rescoped `tps` stands.
    const scopedPoint = { ...point }
    if (exactTpsSamples === groups.length) scopedPoint.exactTps = selectedExactTps
    else delete scopedPoint.exactTps
    if (attemptedTpsSamples === groups.length && selectedAttemptedTps > 0) scopedPoint.attemptedTps = selectedAttemptedTps
    else delete scopedPoint.attemptedTps

    if (!hasGroupData) {
      delete scopedPoint.exactTps
      delete scopedPoint.attemptedTps
      return {
        ...scopedPoint,
        vusers: 0,
        tps: 0,
        targetTps: 0,
        avgMs: 0,
        errorPct: 0,
        p50: 0,
        p90: 0,
        p95: 0,
        p99: 0,
      }
    }
    const attempts = selectedTransactions + selectedErrors
    // Selected groups with attempts that were not timed, and no usable
    // figure, have no response time: a gap, not the whole run's.
    const unscoped = <T,>(value: T) => notTimedGroups > 0 ? null : value

    return {
      ...scopedPoint,
      vusers: vuserSamples > 0 ? selectedVUsers : point.vusers,
      tps: tpsSamples > 0 ? Math.round(selectedTps * 10) / 10 : point.tps,
      targetTps: selectedTargetTps > 0 ? Math.round(selectedTargetTps * 10) / 10 : point.targetTps,
      avgMs: artWeight > 0 ? Math.round((weightedArt / artWeight) * 10) / 10 : unscoped(point.avgMs),
      errorPct: attempts > 0 ? Math.round((selectedErrors / attempts * 100) * 100) / 100 : point.errorPct,
      p50: percentileWeights.p50 > 0 ? Math.round((weightedPercentiles.p50 / percentileWeights.p50) * 10) / 10 : unscoped(point.p50),
      p90: percentileWeights.p90 > 0 ? Math.round((weightedPercentiles.p90 / percentileWeights.p90) * 10) / 10 : unscoped(point.p90),
      p95: percentileWeights.p95 > 0 ? Math.round((weightedPercentiles.p95 / percentileWeights.p95) * 10) / 10 : unscoped(point.p95),
      p99: percentileWeights.p99 > 0 ? Math.round((weightedPercentiles.p99 / percentileWeights.p99) * 10) / 10 : unscoped(point.p99),
    }
  })
}

interface ArchiveTransactionBucket {
  transactions: number
  errors: number
  notTimed: number
  totalDurationMs: number
  durations: number[]
  byGroup: Record<string, ArchiveTransactionBucketStats>
  // Per transaction name, as the server builds archive summaries: every
  // event, and the business transactions alone.
  // Maps, since an action may be named like an Object property ("constructor").
  byTransaction: Map<string, ArchiveTransactionSeriesStats>
  byBusinessTransaction: Map<string, ArchiveTransactionSeriesStats>
}

interface ArchiveTransactionSeriesStats {
  count: number
  errors: number
  /** In count, not in totalDurationMs: rows without a response time. */
  notTimed: number
  totalDurationMs: number
}

interface ArchiveTransactionBucketStats {
  transactions: number
  errors: number
  /** In transactions, in none of the durations: rows without a response time. */
  notTimed: number
  totalDurationMs: number
  durations: number[]
}

function emptyArchiveTransactionBucket(): ArchiveTransactionBucket {
  return {
    transactions: 0,
    errors: 0,
    notTimed: 0,
    totalDurationMs: 0,
    durations: [],
    byGroup: {},
    byTransaction: new Map(),
    byBusinessTransaction: new Map(),
  }
}

function addArchiveTransactionSeries(series: Map<string, ArchiveTransactionSeriesStats>, name: string, durationMs: number, success: boolean, timed: boolean) {
  const stats = series.get(name) ?? { count: 0, errors: 0, notTimed: 0, totalDurationMs: 0 }
  series.set(name, stats)
  stats.count += 1
  if (timed) stats.totalDurationMs += durationMs
  else stats.notTimed += 1
  if (!success) stats.errors += 1
}

const ARCHIVE_TRANSACTION_OVERFLOW = '__other__'

// Like the server's interval compaction: past the cap, the names after the
// first ones in sorted order fold into one overflow series.
function compactArchiveTransactionSeries(series: Map<string, ArchiveTransactionSeriesStats>) {
  const names = Array.from(series.keys()).filter(name => name !== ARCHIVE_TRANSACTION_OVERFLOW).sort()
  const overflow = series.get(ARCHIVE_TRANSACTION_OVERFLOW)
  if (names.length + (overflow ? 1 : 0) <= MAX_TRANSACTION_CHART_SERIES) return series
  const compacted = new Map<string, ArchiveTransactionSeriesStats>()
  const folded = { count: 0, errors: 0, notTimed: 0, totalDurationMs: 0 }
  names.forEach((name, index) => {
    const stats = series.get(name)!
    if (index < MAX_TRANSACTION_CHART_SERIES - 1) {
      compacted.set(name, stats)
      return
    }
    folded.count += stats.count
    folded.errors += stats.errors
    folded.notTimed += stats.notTimed
    folded.totalDurationMs += stats.totalDurationMs
  })
  if (overflow) {
    folded.count += overflow.count
    folded.errors += overflow.errors
    folded.notTimed += overflow.notTimed
    folded.totalDurationMs += overflow.totalDurationMs
  }
  compacted.set(ARCHIVE_TRANSACTION_OVERFLOW, folded)
  return compacted
}

// The series the archive summaries would carry for these events: TPS counts
// successes over the window, and summaries have no per-transaction percentiles.
function applyArchiveTransactionSeries(point: MetricsHistoryPoint, series: Map<string, ArchiveTransactionSeriesStats>, seconds: number) {
  compactArchiveTransactionSeries(series).forEach((stats, name) => {
    point[transactionChartSeriesKey(name, 'tps')] = roundedTenth(Math.max(0, stats.count - stats.errors) / seconds)
    const timed = timedCount(stats.count, stats.notTimed)
    if (timed > 0 || stats.count === 0) point[transactionChartSeriesKey(name, 'avgMs')] = timed > 0 ? roundedTenth(stats.totalDurationMs / timed) : 0
    point[transactionChartSeriesKey(name, 'errorPct')] = stats.count > 0 ? roundedHundredth(stats.errors / stats.count * 100) : 0
  })
}

function emptyArchiveTransactionBucketStats(): ArchiveTransactionBucketStats {
  return {
    transactions: 0,
    errors: 0,
    notTimed: 0,
    totalDurationMs: 0,
    durations: [],
  }
}

function commandGroupConfiguredVusers(group: CommandGroup) {
  return Math.max(0, group.targetVusers || group.target || group.current || 0)
}

function estimatedGroupVusers(globalVusers: number, selectedGroups: CommandGroup[], allGroups: CommandGroup[]) {
  const totalConfigured = allGroups.reduce((sum, group) => sum + commandGroupConfiguredVusers(group), 0)
  const selectedConfigured = selectedGroups.reduce((sum, group) => sum + commandGroupConfiguredVusers(group), 0)
  if (globalVusers <= 0 || selectedConfigured <= 0 || totalConfigured <= 0) return 0
  return Math.max(0, Math.min(globalVusers, Math.round(globalVusers * selectedConfigured / totalConfigured)))
}

function archiveBucketSeconds(referenceData: MetricsHistoryPoint[], index: number) {
  const current = referenceData[index]?.timestampMs
  if (typeof current !== 'number') return 1
  if (index > 0 && typeof referenceData[index - 1]?.timestampMs === 'number') {
    return Math.max(1, (current - referenceData[index - 1]!.timestampMs!) / 1000)
  }
  if (referenceData.length > 1 && typeof referenceData[index + 1]?.timestampMs === 'number') {
    return Math.max(1, (referenceData[index + 1]!.timestampMs! - current) / 1000)
  }
  return 1
}

function archiveBucketIndex(referenceData: MetricsHistoryPoint[], timestampMs: number) {
  if (referenceData.length === 0 || !Number.isFinite(timestampMs)) return -1
  const index = referenceData.findIndex(point => typeof point.timestampMs === 'number' && timestampMs <= point.timestampMs)
  return index >= 0 ? index : referenceData.length - 1
}

function percentile(values: number[], ratio: number) {
  if (values.length === 0) return 0
  const sorted = [...values].sort((a, b) => a - b)
  const index = Math.min(sorted.length - 1, Math.max(0, Math.ceil(sorted.length * ratio) - 1))
  return sorted[index]
}

function roundedTenth(value: number) {
  return Math.round(value * 10) / 10
}

function roundedHundredth(value: number) {
  return Math.round(value * 100) / 100
}

function applyBucketStats(point: MetricsHistoryPoint, stats: ArchiveTransactionBucketStats, seconds: number) {
  const transactions = stats.transactions
  const errorPct = transactions > 0 ? roundedHundredth(stats.errors / transactions * 100) : 0
  point.tps = transactions > 0 ? roundedTenth(transactions / seconds) : 0
  // Rows of which none was timed have no response time: a gap, not 0 ms.
  const timed = timedCount(transactions, stats.notTimed)
  const none = transactions > 0 && timed === 0 ? null : 0
  point.avgMs = timed > 0 ? roundedTenth(stats.totalDurationMs / timed) : none
  point.errorPct = errorPct
  point.p50 = timed > 0 ? roundedTenth(percentile(stats.durations, 0.50)) : none
  point.p90 = timed > 0 ? roundedTenth(percentile(stats.durations, 0.90)) : none
  point.p95 = timed > 0 ? roundedTenth(percentile(stats.durations, 0.95)) : none
  point.p99 = timed > 0 ? roundedTenth(percentile(stats.durations, 0.99)) : none
}

export function buildSelectedGroupChartHistoryFromTransactions(
  referenceData: MetricsHistoryPoint[],
  transactions: TransactionEvent[],
  selectedGroups: CommandGroup[],
  allGroups: CommandGroup[],
) {
  if (selectedGroups.length === 0) return []
  const usableReference = referenceData.filter(point => typeof point.timestampMs === 'number')
  if (usableReference.length === 0 || transactions.length === 0) return []
  const selectedGroupNames = new Set(selectedGroups.map(group => group.name))
  const buckets = usableReference.map(emptyArchiveTransactionBucket)
  let hasBusinessTransactions = false

  transactions.forEach(transaction => {
    const groupName = transaction.group || ''
    if (!selectedGroupNames.has(groupName)) return
    const timestampMs = Date.parse(transaction.timestamp)
    const bucketIndex = archiveBucketIndex(usableReference, timestampMs)
    if (bucketIndex < 0) return
    const durationMs = Number(transaction.duration_ms)
    if (!Number.isFinite(durationMs)) return
    const bucket = buckets[bucketIndex]
    const groupStats = bucket.byGroup[groupName] ?? emptyArchiveTransactionBucketStats()
    bucket.byGroup[groupName] = groupStats
    const success = transaction.success !== false
    bucket.transactions += 1
    groupStats.transactions += 1
    const timed = transaction.property_dimensions?.device_transition !== 'not_timed'
    if (timed) {
      bucket.totalDurationMs += durationMs
      groupStats.totalDurationMs += durationMs
      bucket.durations.push(durationMs)
      groupStats.durations.push(durationMs)
    } else {
      bucket.notTimed += 1
      groupStats.notTimed += 1
    }
    if (!success) {
      bucket.errors += 1
      groupStats.errors += 1
    }
    const transactionName = transaction.action_name?.trim() || 'unnamed'
    addArchiveTransactionSeries(bucket.byTransaction, transactionName, durationMs, success, timed)
    if (transaction.business_transaction) {
      hasBusinessTransactions = true
      addArchiveTransactionSeries(bucket.byBusinessTransaction, transactionName, durationMs, success, timed)
    }
  })

  let cumulativeTransactions = 0
  let cumulativeErrors = 0
  return usableReference.map((referencePoint, index) => {
    const bucket = buckets[index]
    const seconds = archiveBucketSeconds(usableReference, index)
    cumulativeTransactions += bucket.transactions
    cumulativeErrors += bucket.errors
    const point: MetricsHistoryPoint = {
      ...referencePoint,
      vusers: estimatedGroupVusers(referencePoint.vusers, selectedGroups, allGroups),
    }
    applyBucketStats(point, bucket, seconds)
    applyArchiveTransactionSeries(point, hasBusinessTransactions ? bucket.byBusinessTransaction : bucket.byTransaction, seconds)
    point.totalTransactions = cumulativeTransactions
    point.totalErrors = cumulativeErrors
    selectedGroups.forEach(group => {
      const stats = bucket.byGroup[group.name] ?? emptyArchiveTransactionBucketStats()
      const groupPoint: MetricsHistoryPoint = {
        ...point,
        vusers: estimatedGroupVusers(referencePoint.vusers, [group], allGroups),
      }
      applyBucketStats(groupPoint, stats, seconds)
      point[`${group.name}_vusers`] = groupPoint.vusers
      point[`${group.name}_tps`] = groupPoint.tps
      point[`${group.name}_avgMs`] = groupPoint.avgMs
      point[`${group.name}_transactions`] = stats.transactions
      point[`${group.name}_errors`] = stats.errors
      point[`${group.name}_errorPct`] = groupPoint.errorPct
      point[`${group.name}_p50`] = groupPoint.p50
      point[`${group.name}_p90`] = groupPoint.p90
      point[`${group.name}_p95`] = groupPoint.p95
      point[`${group.name}_p99`] = groupPoint.p99
    })
    return point
  })
}

function chartPointIdentity(point: MetricsHistoryPoint) {
  return typeof point.timestampMs === 'number' ? `ts:${point.timestampMs}` : `time:${point.time}`
}

function alignScopedChartDataToReference(scopedData: MetricsHistoryPoint[], referenceData: MetricsHistoryPoint[]) {
  if (scopedData.length === 0 || referenceData.length === 0) return scopedData
  const referenceByIdentity = new Map(referenceData.map(point => [chartPointIdentity(point), point]))
  return scopedData
    .filter(point => referenceByIdentity.has(chartPointIdentity(point)))
    .map(point => {
      const reference = referenceByIdentity.get(chartPointIdentity(point))
      return reference
        ? { ...point, relativeMs: reference.relativeMs, time: reference.time }
        : point
    })
}

interface CommandRuntimeGraphsProps {
  runId?: string
  variant: VariantId
  groups: CommandGroup[]
  hasGroupFilter?: boolean
  testGroups?: TestGroup[]
  /** The run has more than one group, so even one selected group draws its own line. */
  multiGroupRun?: boolean
  displayWindowMaxMinutes?: number
  metrics?: LiveMetrics
  chartData: MetricsHistoryPoint[]
  groupScopedChartData?: MetricsHistoryPoint[]
  groupScopedMetrics?: LiveMetrics
  prometheusGraphs?: PrometheusGraph[]
  prometheusAvailable?: boolean
  prometheusLoading?: boolean
  prometheusError?: string
  importedDashboards?: ImportedDashboardResult[]
  importedDashboardsAvailable?: boolean
  importedDashboardsLoading?: boolean
  importedDashboardsError?: string
  expandedChart: string | null
  onExpandedChartChange: (value: string | null) => void
  onChartMouseDown: (anchor?: ExecutionChartZoomAnchor) => void
  onChartMouseMove: (anchor?: ExecutionChartZoomAnchor) => void
  onZoom: () => void
  onResetZoom: () => void
  showRefArea: boolean
  refAreaLeft: string | number
  refAreaEnd: string | number
  timeRange: ExecutionChartTimeRange
  onTimeRangeChange: (value: ExecutionChartTimeRange) => void
  activeCursor: GraphCursorState | null
  onActiveCursorChange: (cursor: GraphCursorState | null) => void
  suppressCursorOverlay?: boolean
  externalDetailsTarget?: HTMLElement | null
  isCursorHeld?: boolean
  onClearHeldCursor?: () => void
  activeGraphGroupTab?: GraphGroupTabId
  onActiveGraphGroupTabChange?: (tab: GraphGroupTabId) => void
  underLoadDisplayMode?: UnderLoadDisplayMode
  externalControlsTarget?: HTMLElement | null
  /** The run has ended: the live waterfall says so instead of "no transactions completed". */
  runFinished?: boolean
  /** Metric SLA limits for the Route Latency chart. */
  metricSlaLines?: readonly MetricSlaChartLine[]
  /** Device SLA limits for the device charts. */
  metricSlaDeviceLines?: readonly MetricSlaDeviceChartLine[]
  /** Route latency series key → probed target name, from the run's archive. */
  routeLatencyTargetNames?: ReadonlyMap<string, string>
  renderGoalComparison?: (history: MetricsHistoryPoint[]) => ReactNode
}

function CommandRuntimeGraphs({
  runId,
  variant,
  groups,
  hasGroupFilter = false,
  testGroups,
  multiGroupRun,
  displayWindowMaxMinutes,
  metrics,
  chartData,
  groupScopedChartData,
  groupScopedMetrics,
  prometheusGraphs,
  prometheusAvailable,
  prometheusLoading,
  prometheusError,
  importedDashboards,
  importedDashboardsAvailable,
  importedDashboardsLoading,
  importedDashboardsError,
  expandedChart,
  onExpandedChartChange,
  onChartMouseDown,
  onChartMouseMove,
  onZoom,
  onResetZoom,
  showRefArea,
  refAreaLeft,
  refAreaEnd,
  timeRange,
  onTimeRangeChange,
  activeCursor,
  onActiveCursorChange,
  suppressCursorOverlay = false,
  externalDetailsTarget = null,
  isCursorHeld = false,
  onClearHeldCursor,
  activeGraphGroupTab,
  onActiveGraphGroupTabChange,
  underLoadDisplayMode,
  externalControlsTarget = null,
  runFinished = false,
  metricSlaLines,
  metricSlaDeviceLines,
  routeLatencyTargetNames,
  renderGoalComparison,
}: CommandRuntimeGraphsProps) {
  const groupNames = groups.map(group => group.name)
  const groupColors = groups.map(group => group.color)
  const groupColorByName = Object.fromEntries(groups.map(group => [group.name, group.color]))
  const visibleGroupSet = useMemo(
    () => new Set(groups.map(group => group.name.trim().toLowerCase())),
    [groups],
  )
  const slaPoliciesByGroup = useMemo<TransactionSlaPolicyMap>(
    () =>
      Object.fromEntries(
        (testGroups ?? [])
          .filter(group => !hasGroupFilter || visibleGroupSet.has(group.name.trim().toLowerCase()))
          .map(group => [group.name, group.resolved_transaction_sla ?? null]),
      ),
    [hasGroupFilter, testGroups, visibleGroupSet],
  )
  const performanceChartData = groupScopedChartData ?? chartData
  const activeChartData = variant === 'grafana' && activeGraphGroupTab !== 'infrastructure' ? performanceChartData : chartData
  const activeMetrics = useMemo(() => {
    const raw = variant === 'grafana' && activeGraphGroupTab !== 'infrastructure' ? groupScopedMetrics ?? metrics : metrics
    if (
      !raw
      || variant !== 'grafana'
      || activeGraphGroupTab === 'infrastructure'
      || !hasGroupFilter
      || !raw.transaction_response_time_sla
    ) {
      return raw
    }
    return {
      ...raw,
      transaction_response_time_sla: raw.transaction_response_time_sla.filter(
        row => visibleGroupSet.has(row.group.trim().toLowerCase()),
      ),
    }
  }, [activeGraphGroupTab, groupScopedMetrics, hasGroupFilter, metrics, variant, visibleGroupSet])
  const loadImpactSourceData = useMemo(
    () => variant === 'grafana' ? performanceChartData : chartData,
    [chartData, performanceChartData, variant],
  )
  const loadImpactVuserRange = useMemo(() => {
    const loads = loadImpactSourceData
      .map(point => point.vusers)
      .filter((value): value is number => typeof value === 'number' && Number.isFinite(value))
    if (loads.length === 0) return ''
    return `${Math.min(...loads)}-${Math.max(...loads)}`
  }, [loadImpactSourceData])
  return (
    <div className={`command-runtime-graphs command-runtime-graphs-${variant}`} data-visible-groups={groups.map(group => group.key).join(' ')} data-load-impact-vuser-range={loadImpactVuserRange}>
      <TestExecutionCharts
        runId={runId}
        key={variant}
        filteredData={activeChartData}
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
        displayWindowMaxMinutes={displayWindowMaxMinutes}
        isMultiGroup={groups.length > 1 || (multiGroupRun === true && groups.length > 0)}
        groupNames={groupNames}
        groupColors={groupColors.length > 0 ? groupColors : ['var(--chart-1)']}
        groupColorByName={groupColorByName}
        showLoadImpact={false}
        loadImpactData={loadImpactSourceData}
        prometheusGraphs={prometheusGraphs}
        prometheusAvailable={prometheusAvailable}
        prometheusLoading={prometheusLoading}
        prometheusError={prometheusError}
        importedDashboards={importedDashboards}
        importedDashboardsAvailable={importedDashboardsAvailable}
        importedDashboardsLoading={importedDashboardsLoading}
        importedDashboardsError={importedDashboardsError}
        latestLatency={activeMetrics?.latency}
        latestMetrics={activeMetrics}
        slaPoliciesByGroup={slaPoliciesByGroup}
        metricSlaLines={metricSlaLines}
        metricSlaDeviceLines={metricSlaDeviceLines}
        routeLatencyTargetNames={routeLatencyTargetNames}
        surface="command-center"
        storageScope={`apexload.commandCenter.${variant}`}
        initialPresetId={variant === 'ops' ? 'run_operator' : 'performance_engineer'}
        defaultDensity="command_center"
        activeCursor={activeCursor}
        onActiveCursorChange={onActiveCursorChange}
        suppressCursorOverlay={suppressCursorOverlay}
        externalDetailsTarget={externalDetailsTarget}
        isCursorHeld={isCursorHeld}
        onClearHeldCursor={onClearHeldCursor}
        enableGraphGroupTabs={variant === 'grafana'}
        activeGraphGroupTab={activeGraphGroupTab}
        onActiveGraphGroupTabChange={onActiveGraphGroupTabChange}
        underLoadDisplayMode={underLoadDisplayMode}
        externalControlsTarget={externalControlsTarget}
        runFinished={runFinished}
        renderGoalComparison={variant === 'grafana' ? renderGoalComparison : undefined}
      />
    </div>
  )
}

// A run's load plan and where it stands: the plan the engine runs, the VUsers
// it actually had, and "now", all on elapsed seconds from the run's start.
function useRunLoadModel(test: TestSummary, groups: CommandGroup[], runStatus: TestStatus, history: MetricsHistoryPoint[]) {
  const startedMs = Date.parse(test.started_at || test.start_time || '')
  const notStarted = runStatus === 'RESERVED' || runStatus === 'QUEUED' || !Number.isFinite(startedMs)
  const live = !notStarted && !isHistoricalRunStatus(runStatus)
  const endedMs = Date.parse(test.ended_at || '')
  const elapsedSeconds = notStarted ? 0 : Math.max(0, ((live || !Number.isFinite(endedMs) ? Date.now() : endedMs) - startedMs) / 1000)
  // The run's own clock leaves its pauses out (the engine makes them up): it
  // says where the run is in its plan, and the rest of the plan comes later.
  const activeSeconds = notStarted ? 0 : Math.min(elapsedSeconds, runActiveSeconds(test) ?? elapsedSeconds)
  const pausedSeconds = elapsedSeconds - activeSeconds
  // A run to its iterations has no deadline: its plan runs to where it is now.
  const openEnded = test.termination_mode === 'iterations'
  const horizonSeconds = openEnded ? Math.ceil(activeSeconds) : undefined
  const plan = useMemo(() => buildRunLoadPlan(test, groups, horizonSeconds), [groups, horizonSeconds, test])
  // Drawn on the wall clock with the samples and Now.
  const chartPlan = planAfterPauses(plan, activeSeconds, pausedSeconds)
  // Colors by group name, so an unchanged legend keeps the chart's memo.
  const groupColorKey = groups.map(group => `${group.name}\u0000${group.color}`).join('\u0001')
  const chartGroups = useMemo(() => (test.groups || []).map((group, index) => ({
    key: `group${index}`,
    label: group.name,
    color: groups.find(candidate => candidate.name === group.name)?.color || LOAD_PLAN_COLORS[index % LOAD_PLAN_COLORS.length],
  // groups is read through groupColorKey, which changes when a name or color does.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  })), [groupColorKey, test.groups])
  const observed = useMemo(() => notStarted ? [] : observedVUsersSince(history, startedMs), [history, notStarted, startedMs])
  const staged = (test.groups || []).some(group => Boolean(group.stages?.length))
  return {
    plan,
    observed,
    elapsedSeconds,
    live,
    notStarted,
    // An ended run is past its plan: there is no planned load to compare with.
    ended: !notStarted && !live,
    openEnded,
    ...runLoadStatus(plan, activeSeconds, { state: notStarted ? 'not_started' : !live ? 'ended' : runStatus === 'PAUSED' ? 'paused' : 'running', openEnded, staged }),
    chartPlan,
    chartGroups,
  }
}

/**
 * A goal or traffic-profile run is steered on throughput, not VUsers: its
 * load panel leads with target vs. achieved TPS, and the VUser plan stays one
 * switch away. Other runs keep the VUser load model.
 */
function GoalAwareLoadPanel(props: Parameters<typeof LoadModelPanel>[0]) {
  const goalRun = props.test.scenario_mode === 'goal_oriented'
  const measured = goalRun && hasGoalTarget(props.history)
  const [view, setView] = useState<'throughput' | 'vusers'>('throughput')
  const startedAtMs = props.test.started_at ? Date.parse(props.test.started_at) : Number.NaN
  const showThroughput = measured && view === 'throughput'
  const calibrationGroupNames = props.groups.map(group => group.name)
  // One wrapper whether or not a target has been measured yet, so the VUser
  // plan keeps its place (and its state) when the first target arrives.
  return (
    <div className="command-goal-load-panel">
      {measured && (
        <div className="command-goal-load-switch" role="group" aria-label="Load panel view">
          <button type="button" className={`btn btn-sm ${view === 'throughput' ? 'btn-primary' : 'btn-secondary'}`} aria-pressed={view === 'throughput'} onClick={() => setView('throughput')}>Target vs. achieved</button>
          <button type="button" className={`btn btn-sm ${view === 'vusers' ? 'btn-primary' : 'btn-secondary'}`} aria-pressed={view === 'vusers'} onClick={() => setView('vusers')}>VUser plan</button>
        </div>
      )}
      {showThroughput && (
        <section className="command-panel command-goal-comparison-panel" aria-label="Target vs. achieved throughput">
          <div className="command-panel-header">
            <div>
              <h3>Target vs. achieved throughput</h3>
              <p>Within ±{LIVE_GOAL_TOLERANCE_PCT}% counts as on target, judged as the run is steered.</p>
            </div>
          </div>
          <GoalTargetComparisonChart
            history={props.history}
            tolerancePct={LIVE_GOAL_TOLERANCE_PCT}
            surface="command-center"
            height={240}
            originMs={Number.isFinite(startedAtMs) ? startedAtMs : undefined}
            // Windows stay on the run start's 10 s grid while old points leave the page.
            windowAnchor="origin"
            historyTrimmed={goalHistoryIsPartial(props.history, Number.isFinite(startedAtMs) ? startedAtMs : undefined, EXECUTION_STREAM_HISTORY_LIMIT)}
            calibration={props.test.goal_config?.calibration ?? null}
            calibrationGroupNames={calibrationGroupNames}
          />
        </section>
      )}
      <div hidden={showThroughput}><LoadModelPanel {...props} /></div>
    </div>
  )
}

function LoadModelPanel({
  runId,
  groups,
  test,
  runStatus,
  history,
}: {
  runId?: string
  groups: CommandGroup[]
  test: TestSummary
  runStatus: TestStatus
  /** The run's VUser samples, drawn over the plan. */
  history: MetricsHistoryPoint[]
}) {
  const totalTarget = groups.reduce((sum, group) => sum + (group.targetMode === 'vusers' ? group.target : group.suggestedVusers ?? group.targetVusers ?? group.current), 0)
  const totalCurrent = groups.reduce((sum, group) => sum + group.current, 0)
  const { chartPlan, observed, elapsedSeconds, live, notStarted, ended, openEnded, plannedNow, progressPct, phase, elapsedLabel, chartGroups } = useRunLoadModel(test, groups, runStatus, history)
  const delta = totalCurrent - plannedNow
  const exportRows = [
    ...chartPlan.points.map(point => ({ second: point.second, planned: point.total })),
    ...observed.map(sample => ({ second: sample.second, actual: sample.vusers })),
  ].sort((left, right) => left.second - right.second)

  return (
    <section
      className="command-panel command-load-model-panel"
      aria-label="Load model profile"
      data-progress-pct={Math.round(progressPct)}
      data-planned-vusers={plannedNow}
      data-current-vusers={totalCurrent}
      data-target-vusers={totalTarget}
    >
      <div className="command-panel-header command-load-model-header">
        <div>
          <h3>Load model</h3>
          {/* The run shelf counts down to the deadline; this names the phase of the plan. */}
          <p>{phase}{openEnded && live ? ' / ends when its iterations do' : ''}</p>
          {runStatus === 'PAUSED' && <p>Allocated users are retained while active load pauses. Rolling throughput decays as its averaging window clears.</p>}
        </div>
        <span className="command-load-model-badge">{elapsedLabel}</span>
      </div>

      <details className="command-load-comparison"><summary>Load comparison</summary>
      <div className="command-load-model-stats">
        <MetricPill label="Planned VU" value={ended ? 'Run ended' : formatNumber(plannedNow)} tone="accent" />
        <MetricPill label="Actual VU" value={notStarted ? "Not started" : formatNumber(totalCurrent)} tone="info" />
        <MetricPill label="Delta VU" value={notStarted ? "No samples" : ended ? MISSING_VALUE : `${delta >= 0 ? '+' : ''}${formatNumber(delta)}`} tone={!ended && Math.abs(delta) > Math.max(60, totalTarget * 0.05) ? 'warning' : 'default'} />
      </div>

      </details>
      <div className="command-load-model-chart">
        <SeriesChartExport
          id="command-observed-load"
          title="Planned and actual load"
          rows={exportRows}
          axes={[{ key: "elapsed", label: "Elapsed seconds", value: row => row.second }]}
          series={[{ key: "planned", label: "Planned VUsers", unit: "VUsers" }, { key: "actual", label: "Observed VUsers", unit: "VUsers" }]}
          context={{ run_id: runId, elapsed_seconds: elapsedSeconds, basis: "Planned steps and observed samples on elapsed seconds from the run's start" }}
        >
          <LoadPlanChart
            compact
            label="Load model"
            points={chartPlan.points}
            totalSeconds={chartPlan.totalSeconds}
            groups={chartGroups}
            phases={chartPlan}
            observed={observed}
            nowSecond={live ? elapsedSeconds : undefined}
            height={140}
          />
        </SeriesChartExport>
      </div>

      {!openEnded && <div className="command-load-model-progress" aria-hidden="true">
        <span style={{ width: `${progressPct}%` }} />
      </div>}
    </section>
  )
}

function ErrorDrilldown({
  patterns,
  selectedError,
  onErrorSelect,
  compact = false,
}: {
  patterns: ErrorPattern[]
  selectedError?: ErrorPattern
  onErrorSelect: (errorId: string) => void
  compact?: boolean
}) {
  return (
    <section className={`command-panel command-error-panel ${compact ? 'compact' : ''}`} aria-label="Error drill-down">
      <div className="command-panel-header">
        <div>
          <h3>Error drill-down</h3>
          <p>Grouped failure signatures with transaction evidence.</p>
        </div>
      </div>
      <div className="command-error-list">
        {patterns.length === 0 && (
          <div className="command-error-empty">
            <strong>No active error patterns</strong>
            <span>Live error signatures will appear here as the controller reports them.</span>
          </div>
        )}
        {patterns.map(pattern => (
          <button
            key={pattern.id}
            type="button"
            className={`command-error-item ${pattern.severity} ${selectedError?.id === pattern.id ? 'active' : ''}`}
            aria-pressed={selectedError?.id === pattern.id}
            onClick={() => onErrorSelect(pattern.id)}
          >
            <span>{pattern.title}</span>
            <strong>{pattern.count}</strong>
            <small>{pattern.group} / {formatPercent(pattern.rate)} of errors</small>
          </button>
        ))}
      </div>
      {selectedError && (
        <div className={`command-error-detail ${selectedError.severity}`}>
          <span>{selectedError.transaction}</span>
          <strong>{selectedError.sample}</strong>
          <dl>
            {errorPatternGrouping(selectedError) && (
              <div>
                <dt>Grouped as</dt>
                <dd>{errorPatternGrouping(selectedError)}</dd>
              </div>
            )}
            <div>
              <dt>Group</dt>
              <dd>{selectedError.group}</dd>
            </div>
            <div>
              <dt>First seen</dt>
              <dd>{selectedError.firstSeen}</dd>
            </div>
            <div>
              <dt>Share of errors</dt>
              <dd>{formatPercent(selectedError.rate)}</dd>
            </div>
          </dl>
        </div>
      )}
    </section>
  )
}

function CapacitySnapshot({ groups, metrics }: { groups: CommandGroup[]; metrics?: LiveMetrics }) {
  const capacity = metrics?.capacity_status
  const allocated = capacity?.allocated_vusers ?? groups.reduce((sum, group) => sum + group.current, 0)
  const projected = groups.reduce((sum, group) => sum + (group.targetMode === 'tps' ? group.targetVusers : group.target), 0)
  const availableGenerators = capacity?.available_generators
  const recommendedGenerators = capacity?.recommended_generators
  return (
    <details className="command-panel command-capacity-snapshot" aria-label="Capacity snapshot" open={capacity?.saturated}>
      <summary>Capacity · {capacity?.saturated ? 'Capacity pressure' : !capacity ? 'Telemetry unavailable' : 'Available'}</summary>
      <div className="command-capacity-stats">
        <MetricPill label="Allocated" value={`${formatNumber(allocated)} VU`} tone="info" />
        <MetricPill label="Projected" value={`${formatNumber(projected)} VU`} tone="accent" />
        <MetricPill label="Generators" value={`${formatOptionalNumber(recommendedGenerators)} / ${formatOptionalNumber(availableGenerators)}`} tone={capacity?.saturated ? 'danger' : 'default'} />
      </div>
    </details>
  )
}
