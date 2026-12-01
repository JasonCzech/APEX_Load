import { compareRunsChronologically } from '../utils/runChronology'
import SeriesChartExport from "./SeriesChartExport"
import { errorRateBasisLabel, errorRateLabel, groupRunCounts, liveCountsErrorPercent, livePopulation, liveRate, liveRunCounts, liveRunErrorPercent, liveThroughputPopulation, throughputLabel, type LivePopulation } from '../utils/liveErrorRate'
import type { AnalysisReportContext } from './dashboardAnalysisModel'
import TabList from './ux/TabList'
import DashboardLandingSummary from './DashboardLandingSummary'
import { buildDashboardAttention, dashboardAcceptance, emptyRunFilters, filterDashboardRuns, pendingRunDetail, runReference, type RunFilters } from './dashboardLandingModel'
import { rcaSummaryLine, rcaValidityLabel } from './rca/rcaModel'
import { formatDurationDisplay } from '../utils/timeUtils'
import PanelToggle from "./ux/PanelToggle"
import { handleTabKey } from './tabKeyboard'
import { MISSING_VALUE, reportAcceptance, formatReportPercent } from './runReport/reportPresentation'
import { useState, useEffect, useLayoutEffect, useMemo, useRef, useCallback, type CSSProperties } from 'react'
import { type WebSocketConnectionState } from '../hooks/useWebSocket'
import { AreaChart, Area, XAxis, YAxis, CartesianGrid, Tooltip, ResponsiveContainer } from 'recharts'
import { useApi } from '../hooks/useApi'
import { useApplication } from '../hooks/useApplication'
import { useProject } from '../hooks/useProject'
import { TestSummary, MetricsHistoryPoint, Release, RunArchiveReport, GroupLiveMetrics } from '../types'
import { downloadBlob } from '../utils/fileUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { readStoredString, readStoredStringArrayRecord, removeStoredItem, writeStoredJSON, writeStoredString } from '../utils/browserStorage'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { isCompletedTestStatus, isLiveTestStatus, isPendingTestStatus, resolveTestStatus } from '../utils/testStatusUtils'
import { formatBrowserRuntimeSummary } from './browserRuntimeSummary'
import { runtimeBrowserSettings } from './runtimeSettingsModel'
import { SortIndicator as SortIcon } from './SortIndicator'
import { LoadComparisonPanel, type LoadComparisonTestOption } from './LoadComparisonPanel'
import { ReleaseTrendPanel } from './ReleaseTrendPanel'
import { chartTooltipContentStyle } from './chartTooltipTheme'
import { type NavPage } from './Sidebar'
import StatusBadge from './StatusBadge'
import { useHasTopbarContributionProvider, useTopbarContribution } from '../hooks/TopbarContributionProvider'
import { useSharedTestList } from '../hooks/useSharedTestList'
import { DEFAULT_TEST_CATALOG_PAGE_SIZE, loadTestSummaryTail } from './testCatalogPagination'
import './DashboardPage.css'
import { aggregateDashboardTpsHistory } from './dashboardAggregateHistory'
import { RECENT_AVERAGE_LABEL, RECENT_AVERAGE_WINDOW, recentMetricAverages, type RecentMetricAverages } from './testExecutionMetricsModel'
import { formatFixed } from '../utils/numberFormat'
import { metricHeader } from '../metricLabels'
import { formatDateTime as formatSharedDateTime } from '../utils/dateTime'
import { insideRowDisclosure } from './rowDisclosure'

interface Props {
  testStatuses: Record<string, string>
  metricsHistory: Record<string, MetricsHistoryPoint[]>
  connectionState: WebSocketConnectionState
  onSelectTest: (id: string) => void
  onOpenTestArchive?: (id: string) => void
  onOpenAnalysisReport?: (id: string, context: AnalysisReportContext) => void
  // onOpenRootCause opens a run's report at its root cause, at an analysis
  // and hypothesis when they are known.
  onOpenRootCause?: (id: string, rootCause: { analysis?: string; hypothesis?: string }) => void
  onOpenCommandCenter?: (id: string) => void
  onNavigate: (page: NavPage) => void
  snapshotAudience?: DashboardSnapshotAudience
}

interface HealthData {
  status: string
  version: string
  ws_clients: number
  test_count: number
  capacity_availability?: {
    effective_available_generators?: number
    configured_available_generators?: number
    source?: string
    warnings?: string[] | null
  }
}

type CardMetricKey = 'tps' | 'avg_response_ms' | 'error_pct' | 'active_vusers'
type DashboardTabKey = 'activity' | 'active' | 'performance' | 'releaseTrend'
type SortDirection = 'asc' | 'desc'
type PerformanceSortField = 'run' | 'completed' | 'peak_tps' | 'avg_ms' | 'errors' | 'sla' | 'complete'
type ActivitySortField = 'run' | 'status' | 'vusers' | 'duration' | 'transactions' | 'date'
export type DashboardSnapshotAudience = 'admin' | 'user'


interface ActiveGroupMetricRow {
  name: string
  vusers: number
  /** Requests/s or TPS, over the card's window. */
  rate?: number
  avgResponseMs?: number
  errorPct?: number
  /** Requests sent, or transactions passed, run to date where reported. */
  count?: number
  failed?: number
  hasLiveMetrics: boolean
}

interface PerformanceTrendEntry {
  test: TestSummary
  report: RunArchiveReport
  runtimeSummary: string | null
}

interface ReleaseTrendStats {
  slaBreaches: number
  avgCompleteness: number
  peakVUsers: number
  maxCPU: number
  maxMemoryMB: number
  telemetryBreached: number
  invalidRuns: number
  suspectRuns: number
}

interface SnapshotStatProps {
  label: string
  value: string | number
  tone?: 'neutral' | 'accent' | 'success' | 'warning' | 'danger'
  onClick?: () => void
}

interface ReleaseSnapshotPanelProps {
  open: boolean
  audience: DashboardSnapshotAudience
  activeRelease: Release | null | undefined
  releaseOptions: Release[]
  releaseStats: {
    completed: number
    failed: number
    aborted: number
    archived: number
    totalTx: number
  }
  dashboardStats: {
    completed: number
    aborted: number
    active: number
    activeThroughput: string | undefined
    avgError: number | undefined
  }
  latestReleaseRun: TestSummary | undefined
  releaseTrendStats: ReleaseTrendStats
  health: HealthData | null
  statusLabel: string
  healthUpdatedAt: number | null
  statusColor: string
  activeTests: TestSummary[]
  pendingTests: TestSummary[]
  testDataReady: boolean
  onToggle: () => void
  onReleaseChange: (release: Release) => void
  onLatestResult: () => void
  onPrimaryActiveRun: () => void
  onPendingRun: (id?: string) => void
  onResults: () => void
  onMonitoring: () => void
  onNewTest: () => void
}

interface DashboardTestListState {
  scopeReady: boolean
  ready: boolean
  loading: boolean
  refreshing: boolean
  error: string
  onRefresh: () => Promise<void>
}

const ARCHIVE_REPORT_BATCH_LIMIT = 50
const EMPTY_DASHBOARD_TESTS: TestSummary[] = []
const DASHBOARD_ATTENTION_DISMISSALS_KEY = 'apexload.dashboard.dismissedAttention'
const DASHBOARD_RELEASE_PANEL_OPEN_KEY = 'apexload.dashboard.releasePanelOpen'
const MAX_DASHBOARD_ATTENTION_SCOPES = 20
const MAX_DASHBOARD_DISMISSALS_PER_SCOPE = 100

function primaryLinkClick(callback: (() => void) | undefined, stopPropagation = false) {
  return (event: React.MouseEvent<HTMLAnchorElement>) => {
    if (stopPropagation) event.stopPropagation()
    if (!callback || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
    event.preventDefault()
    callback()
  }
}

function scopedDashboardHref(target: string): string {
  return preserveWorkspaceScopeHref(target, typeof window !== 'undefined' ? window.location.hash : '')
}

function readStoredReleasePanelOpen(): boolean {
  return readStoredString(DASHBOARD_RELEASE_PANEL_OPEN_KEY) !== 'false'
}

const tableBottomGutterPx = 24
const tableMinimumViewportHeightPx = 80

const graphMetricOptions: { key: CardMetricKey; label: string; color: string; digits: number }[] = [
  { key: 'tps', label: 'TPS', color: 'var(--accent)', digits: 1 },
  { key: 'avg_response_ms', label: metricHeader('avg'), color: 'var(--chart-2)', digits: 0 },
  { key: 'error_pct', label: metricHeader('errorRate'), color: 'var(--danger)', digits: 2 },
  { key: 'active_vusers', label: 'Active VUsers', color: 'var(--chart-3)', digits: 0 },
]

const dashboardTabs: { id: DashboardTabKey; label: string }[] = [
  { id: 'activity', label: 'Recent runs' },
  { id: 'active', label: 'Active tests' },
  { id: 'performance', label: 'Load comparison' },
  { id: 'releaseTrend', label: 'Release trend analysis' },
]

const performanceSortDefaults: Record<PerformanceSortField, SortDirection> = {
  run: 'asc',
  completed: 'desc',
  peak_tps: 'desc',
  avg_ms: 'desc',
  errors: 'desc',
  sla: 'desc',
  complete: 'desc',
}

const activitySortDefaults: Record<ActivitySortField, SortDirection> = {
  run: 'asc',
  status: 'asc',
  vusers: 'desc',
  duration: 'desc',
  transactions: 'desc',
  date: 'desc',
}

function formatNumber(value: number, digits = 0) {
  return Number.isFinite(value) ? value.toFixed(digits) : digits > 0 ? '0.0' : '0'
}

function orderDashboardTestCatalog(tests: TestSummary[]) {
  return [...tests].sort((left, right) => {
    const leftTime = Date.parse(left.created_at || '')
    const rightTime = Date.parse(right.created_at || '')
    const normalizedLeftTime = Number.isFinite(leftTime) ? leftTime : 0
    const normalizedRightTime = Number.isFinite(rightTime) ? rightTime : 0
    if (normalizedLeftTime !== normalizedRightTime) return normalizedRightTime - normalizedLeftTime
    return left.id.localeCompare(right.id)
  })
}

function formatOptionalNumber(value?: number, digits = 0) {
  return typeof value === 'number' && Number.isFinite(value) ? value.toFixed(digits) : '—'
}

function formatOptionalPercent(value?: number, digits = 2) {
  return typeof value === 'number' && Number.isFinite(value) ? `${value.toFixed(digits)}%` : '—'
}

function formatOptionalCount(value?: number) {
  return typeof value === 'number' && Number.isFinite(value) ? Math.round(value).toLocaleString() : '—'
}

function formatDateTime(value?: string) {
  return value ? formatSharedDateTime(value, { seconds: true }) : 'Never'
}

function finiteMetric(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) ? value : undefined
}

// The card counts as Command Center does: requests once the run has sent
// any, else transactions, with a goal-oriented run's throughput in TPS, the
// unit of its targets; rates over the card's window, error rates and counts
// run to date.
function buildActiveGroupMetricRows(test: TestSummary, population: LivePopulation, throughputPopulation: LivePopulation, recent: RecentMetricAverages): ActiveGroupMetricRow[] {
  const liveGroups = test.live_metrics?.groups ?? {}
  const configuredGroups = test.groups || []
  const configuredNames = new Set<string>()

  const rowForGroup = (name: string, metric?: GroupLiveMetrics, configuredVusers = 0): ActiveGroupMetricRow => {
    const counts = groupRunCounts(metric, population)
    const averaged = metric ? recent.groups?.[name] : undefined
    return {
      name,
      vusers: finiteMetric(metric?.vusers) ?? configuredVusers,
      rate: finiteMetric((throughputPopulation === 'requests' ? averaged?.requestRate : averaged?.tps) ?? liveRate(metric, throughputPopulation)),
      avgResponseMs: finiteMetric(metric?.avg_response_ms),
      errorPct: counts && counts.attempts > 0 ? liveCountsErrorPercent(counts) : undefined,
      count: counts ? counts.attempts - (population === 'requests' ? 0 : counts.errors) : undefined,
      failed: counts?.errors,
      hasLiveMetrics: Boolean(metric),
    }
  }

  const configuredRows = configuredGroups.map((group, index) => {
    const name = (group.name || group.script_name || group.script_id || `Group ${index + 1}`).trim()
    configuredNames.add(name)
    return rowForGroup(name, liveGroups[name], group.vusers)
  })

  const liveOnlyRows = Object.keys(liveGroups)
    .filter(name => name && !configuredNames.has(name))
    .sort((left, right) => left.localeCompare(right))
    .map(name => rowForGroup(name, liveGroups[name]))

  return [...configuredRows, ...liveOnlyRows]
}

function completionTime(test: TestSummary) {
  return new Date(test.ended_at || test.start_time || test.created_at || 0).getTime()
}

function releaseTime(release: Release) {
  return new Date(release.updated_at || release.created_at || 0).getTime()
}

function parseDurationValue(value?: string) {
  if (!value) return 0
  const match = value.trim().match(/^(\d+(?:\.\d+)?)(ms|s|m|h)?$/i)
  if (!match) return 0
  const amount = Number(match[1])
  const unit = (match[2] || 's').toLowerCase()
  if (!Number.isFinite(amount)) return 0
  if (unit === 'h') return amount * 3600
  if (unit === 'm') return amount * 60
  if (unit === 'ms') return amount / 1000
  return amount
}

function compareValues(left: string | number, right: string | number, direction: SortDirection) {
  const multiplier = direction === 'asc' ? 1 : -1
  if (typeof left === 'string' || typeof right === 'string') {
    return String(left).localeCompare(String(right)) * multiplier
  }
  if (left < right) return -1 * multiplier
  if (left > right) return 1 * multiplier
  return 0
}

function setEquals(left: Set<string>, right: Set<string>): boolean {
  if (left.size !== right.size) return false
  for (const value of left) {
    if (!right.has(value)) return false
  }
  return true
}

function deriveSelectedIds(current: Set<string>, previousIds: string[], validIds: string[]): Set<string> {
  if (validIds.length === 0) return new Set()
  const valid = new Set(validIds)
  const retained = new Set(Array.from(current).filter(id => valid.has(id)))
  const hadNoPreviousIds = previousIds.length === 0
  const hadAllPreviousIds = previousIds.length > 0 && previousIds.every(id => current.has(id))
  const hasOverlap = previousIds.some(id => valid.has(id))
  return hadNoPreviousIds || hadAllPreviousIds || !hasOverlap ? valid : retained
}

// dashboardRootCauseText is a recent run's validity and, where the project
// presents root cause, its leading hypothesis, appended to its evidence line
// in the words Results and the run's report use.
function dashboardRootCauseText(report: RunArchiveReport | null | undefined): string {
  const validity = report?.validity?.verdict
  const summary = report?.root_cause_summary
  const parts = validity && validity !== 'unknown' ? [` · ${rcaValidityLabel(validity)}`] : []
  if (summary?.presented && summary.outcome === 'supported' && summary.top_hypothesis) parts.push(` · Root cause: ${rcaSummaryLine(summary)?.text || summary.top_hypothesis.title}`)
  return parts.join('')
}

function buildReleaseTrendStats(entries: PerformanceTrendEntry[]): ReleaseTrendStats {
  if (entries.length === 0) {
    return {
      slaBreaches: 0,
      avgCompleteness: 0,
      peakVUsers: 0,
      maxCPU: 0,
      maxMemoryMB: 0,
      telemetryBreached: 0,
      invalidRuns: 0,
      suspectRuns: 0,
    }
  }
  const completenessScores = entries
    .map(entry => entry.report.completeness?.score_pct)
    .filter((value): value is number => typeof value === 'number' && Number.isFinite(value))
  const avgCompleteness = completenessScores.length
    ? completenessScores.reduce((sum, value) => sum + value, 0) / completenessScores.length
    : 0
  return {
    slaBreaches: entries.filter(entry => entry.report.manifest?.sla_breached).length,
    avgCompleteness,
    peakVUsers: Math.max(...entries.map(entry => entry.report.overview.peak_active_vusers || 0)),
    maxCPU: Math.max(...entries.map(entry => entry.report.resource_peaks?.cpu_process_pct || 0)),
    maxMemoryMB: Math.max(...entries.map(entry => entry.report.resource_peaks?.mem_process_mb || 0)),
    telemetryBreached: entries.filter(entry => entry.report.overview.telemetry?.status === 'breached').length,
    invalidRuns: entries.filter(entry => entry.report.validity?.verdict === 'invalid').length,
    suspectRuns: entries.filter(entry => entry.report.validity?.verdict === 'suspect').length,
  }
}

/** Active runs' last-sample rates, summed per unit: "120.0 req/s · 8.0 TPS". */
function formatActiveThroughput(rates: Array<{ population: LivePopulation; rate: number }>): string {
  const sums = new Map<LivePopulation, number>()
  for (const { population, rate } of rates) sums.set(population, (sums.get(population) ?? 0) + rate)
  return (['requests', 'transactions'] as const).flatMap(population => sums.has(population) ? [`${formatOptionalNumber(sums.get(population), 1)} ${population === 'requests' ? 'req/s' : 'TPS'}`] : []).join(' · ')
}

function getHistoryMetric(point: MetricsHistoryPoint, metric: CardMetricKey) {
  switch (metric) {
    case 'avg_response_ms':
      return Number(point.avgMs || 0)
    case 'error_pct':
      return Number(point.errorPct || 0)
    case 'active_vusers':
      return Number(point.vusers || 0)
    case 'tps':
    default:
      return Number(point.tps || 0)
  }
}

function useBottomBoundedTable(dependencySignature: string) {
  const ref = useRef<HTMLDivElement | null>(null)
  const [maxHeight, setMaxHeight] = useState<number | null>(null)

  useLayoutEffect(() => {
    if (typeof window === 'undefined') return

    const updateMaxHeight = () => {
      const node = ref.current
      if (!node) return
      const rect = node.getBoundingClientRect()
      // Bounding rectangles use screen pixels, while max-height is in the
      // dashboard's zoomed CSS pixels.
      const scale = node.offsetWidth > 0 ? rect.width / node.offsetWidth : 1
      const availableHeight = Math.floor((window.innerHeight - rect.top) / (scale || 1) - tableBottomGutterPx)
      const nextMaxHeight = Math.max(tableMinimumViewportHeightPx, availableHeight)
      setMaxHeight(current => current === nextMaxHeight ? current : nextMaxHeight)
    }

    updateMaxHeight()
    window.addEventListener('resize', updateMaxHeight)
    // The dashboard scrolls inside .main-content, not necessarily the window.
    document.addEventListener('scroll', updateMaxHeight, { capture: true, passive: true })
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(updateMaxHeight)
    const column = ref.current?.closest('.dash-main-column')
    if (column) observer?.observe(column)
    // Summary and status content above the column can change its position.
    const page = ref.current?.closest('.dash')
    if (page) observer?.observe(page)

    return () => {
      window.removeEventListener('resize', updateMaxHeight)
      document.removeEventListener('scroll', updateMaxHeight, true)
      observer?.disconnect()
    }
  }, [dependencySignature])

  const style = maxHeight === null ? undefined : ({ '--dashboard-table-max-height': `${maxHeight}px` } as CSSProperties)
  return { ref, style }
}

function SnapshotStat({ label, value, tone = 'neutral', onClick }: SnapshotStatProps) {
  const className = `release-panel-stat tone-${tone}${onClick ? ' is-actionable' : ''}`
  const content = (
    <>
      {/* Values are ellipsized in the narrow grid; the title keeps the full text reachable. */}
      <span className="release-panel-stat-value" title={typeof value === 'string' || typeof value === 'number' ? String(value) : undefined}>{value}</span>
      <span className="release-panel-stat-label">{label}</span>
    </>
  )

  if (onClick) {
    return (
      <button type="button" className={className} onClick={onClick}>
        {content}
      </button>
    )
  }

  return <div className={className}>{content}</div>
}

function DashboardTestListStatus({ scopeReady, ready, loading, refreshing, error, onRefresh }: DashboardTestListState) {
  if (!scopeReady) {
    return (
      <div className="dash-empty small" role="status">
        <span>Select a project and application to load dashboard runs.</span>
      </div>
    )
  }

  if (!ready) {
    return (
      <div className="dash-empty small" role={error ? 'alert' : 'status'} aria-live={error ? 'assertive' : 'polite'}>
        <span>{error ? `Unable to load dashboard runs. ${error}` : 'Loading dashboard runs…'}</span>
        {error && (
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => { void onRefresh() }}>
            Retry
          </button>
        )}
      </div>
    )
  }

  if (error) {
    return (
      <div className="dash-empty small" role="alert">
        <span>{`Dashboard run data may be stale. ${error}`}</span>
        <button type="button" className="btn btn-secondary btn-sm" onClick={() => { void onRefresh() }}>
          Retry
        </button>
      </div>
    )
  }

  if (refreshing || loading) {
    // Background polling runs every few seconds, so this indicator must stay out
    // of the layout flow: rendering a block here shifts every dashboard tab down
    // and back on each poll, which reads as the page "bouncing".
    return (
      <div className="dash-refresh-status" role="status" aria-live="off">
        <span>Refreshing dashboard runs…</span>
      </div>
    )
  }

  return null
}

function ReleaseSnapshotPanel({
  open,
  audience,
  activeRelease,
  releaseOptions,
  releaseStats,
  dashboardStats,
  latestReleaseRun,
  releaseTrendStats,
  health,
  statusLabel,
  healthUpdatedAt,
  statusColor,
  activeTests,
  pendingTests,
  testDataReady,
  onToggle,
  onReleaseChange,
  onLatestResult,
  onPrimaryActiveRun,
  onPendingRun,
  onResults,
  onMonitoring,
  onNewTest,
}: ReleaseSnapshotPanelProps) {
  const panelId = 'dashboard-release-snapshot-panel'
  const completedRunCount = releaseStats.completed + releaseStats.failed + releaseStats.aborted
  const archivesReady = `${releaseStats.archived}/${completedRunCount}`
  const generatorCapacity = health?.capacity_availability
  const effectiveGenerators = generatorCapacity?.effective_available_generators
  const configuredGenerators = generatorCapacity?.configured_available_generators ?? effectiveGenerators
  const generatorAvailability = typeof effectiveGenerators === 'number'
    ? `${effectiveGenerators}/${configuredGenerators ?? effectiveGenerators}`
    : '—'
  const releaseName = activeRelease?.name || 'All releases'
  const panelModeLabel = audience === 'admin' ? 'Operations snapshot' : 'Release quality'
  const latestStatus = latestReleaseRun ? `${latestReleaseRun.name} · ${latestReleaseRun.status}` : 'No completed runs'
  const qualityTone = releaseStats.failed > 0 || releaseTrendStats.slaBreaches > 0 ? 'warning' : 'success'

  return (
    <aside className={`dash-release-panel ${open ? 'is-open' : 'is-collapsed'}`} aria-label="Release snapshot panel">
      <PanelToggle side="end" className="release-panel-rail" expanded={false} panelName="Release snapshot" controls={panelId} onToggle={onToggle} hidden={open} />

      <section id={panelId} className="release-panel-card" hidden={!open}>
        <div className="release-panel-header">
          <div>
            <span className="release-panel-eyebrow">{panelModeLabel}</span>
            <h3>Release snapshot</h3>
            <p>{releaseName}</p>
          </div>
          <PanelToggle side="end" className="release-panel-toggle" expanded panelName="Release snapshot" controls={panelId} onToggle={onToggle} />
        </div>

        <div className="dash-release-selector release-panel-selector" role="group" aria-label="Dashboard release selector">
          {releaseOptions.length === 0 ? (
            <span className="dash-release-selector-empty">No releases</span>
          ) : releaseOptions.map(release => (
            <button
              key={release.id}
              type="button"
              className={`dash-release-option ${activeRelease?.id === release.id ? 'active' : ''}`}
              aria-current={activeRelease?.id === release.id ? 'true' : undefined}
              title={release.name}
              onClick={() => onReleaseChange(release)}
            >
              {release.name}
            </button>
          ))}
        </div>

        {testDataReady && (
          <div className="release-panel-stat-grid shared">
            <SnapshotStat label="Latest result" value={latestReleaseRun ? latestReleaseRun.name : 'No runs'} tone="accent" onClick={onLatestResult} />
            <SnapshotStat label="Failed runs" value={releaseStats.failed} tone={releaseStats.failed > 0 ? 'danger' : 'success'} onClick={onResults} />
            <SnapshotStat label="Archives ready" value={archivesReady} onClick={onResults} />
            <SnapshotStat label="Archive records" value={releaseStats.totalTx.toLocaleString()} onClick={onResults} />
            <SnapshotStat label="Current throughput" value={dashboardStats.active ? dashboardStats.activeThroughput ?? MISSING_VALUE : 'Idle'} onClick={onPrimaryActiveRun} />
            {/* A rate, not a status: with nothing running there is no value to show. */}
            <SnapshotStat label="Live error rate (active runs)" value={dashboardStats.active ? formatOptionalPercent(dashboardStats.avgError, 2) : MISSING_VALUE} tone={(dashboardStats.avgError ?? 0) > 0 ? 'danger' : 'neutral'} onClick={onPrimaryActiveRun} />
          </div>
        )}

        {testDataReady && (
          <div className="release-panel-status-strip" aria-label="Run status summary">
            <SnapshotStat label="Completed" value={dashboardStats.completed} tone="success" onClick={onResults} />
            <SnapshotStat label="Aborted" value={dashboardStats.aborted} tone="warning" onClick={onResults} />
            <SnapshotStat label="Active now" value={dashboardStats.active} tone="accent" onClick={onPrimaryActiveRun} />
          </div>
        )}

        {testDataReady && (
          audience === 'admin' ? (
            <div className="release-panel-section" aria-label="Operations activity">
              <div className="release-panel-section-header">
                <h4>Operations activity</h4>
                <span>{activeTests.length} live · {pendingTests.length} queued</span>
              </div>
              <p className="dashboard-context-note">System-wide health · last successful check: {healthUpdatedAt ? new Date(healthUpdatedAt).toLocaleTimeString() : 'Not available'}</p>
              <div className="release-panel-detail-grid">
                <SnapshotStat label="API health" value={statusLabel} tone={statusColor === 'healthy' ? 'success' : statusColor === 'offline' ? 'danger' : 'warning'} onClick={onMonitoring} />
                <SnapshotStat label="Load generators ready" value={generatorAvailability} onClick={onMonitoring} />
                <SnapshotStat label="WebSocket clients" value={health?.ws_clients ?? '—'} />
                <SnapshotStat label="Pending runs" value={pendingTests.length} tone={pendingTests.length > 0 ? 'warning' : 'neutral'} onClick={() => onPendingRun(pendingTests[0]?.id)} />
              </div>
              <div className="release-panel-actions" aria-label="Release operations links">
                <a className="btn btn-secondary btn-sm" href={scopedDashboardHref('#/monitoring')} onClick={primaryLinkClick(onMonitoring)}>Monitoring</a>
                <a className="btn btn-secondary btn-sm" href={scopedDashboardHref('#/new-test')} onClick={primaryLinkClick(onNewTest)}>New run</a>
                <a className="btn btn-secondary btn-sm" href={scopedDashboardHref('#/results')} onClick={primaryLinkClick(onResults)}>Results</a>
              </div>
            </div>
          ) : (
            <div className="release-panel-section" aria-label="Release quality">
              <div className="release-panel-section-header">
                <h4>Release quality</h4>
                <span>{latestReleaseRun ? latestReleaseRun.status : 'No result'}</span>
              </div>
              <div className="release-panel-detail-grid">
                <SnapshotStat label="SLA breaches" value={releaseTrendStats.slaBreaches} tone={releaseTrendStats.slaBreaches > 0 ? 'danger' : 'success'} onClick={onResults} />
                <SnapshotStat label="Avg completeness" value={`${formatNumber(releaseTrendStats.avgCompleteness, 0)}%`} tone={qualityTone} onClick={onResults} />
                <SnapshotStat label="Peak VUsers" value={releaseTrendStats.peakVUsers.toLocaleString()} />
                <SnapshotStat label="Telemetry breaches" value={releaseTrendStats.telemetryBreached} tone={releaseTrendStats.telemetryBreached > 0 ? 'warning' : 'success'} onClick={onResults} />
                <SnapshotStat label="Invalid / suspect runs" value={`${releaseTrendStats.invalidRuns} / ${releaseTrendStats.suspectRuns}`} tone={releaseTrendStats.invalidRuns > 0 ? 'danger' : releaseTrendStats.suspectRuns > 0 ? 'warning' : 'success'} onClick={onResults} />
                <SnapshotStat label="Max CPU" value={`${formatNumber(releaseTrendStats.maxCPU, 1)}%`} />
                <SnapshotStat label="Max memory" value={`${formatNumber(releaseTrendStats.maxMemoryMB, 0)} MB`} />
              </div>
              <button type="button" className="release-panel-quality-callout dash-card-button" onClick={onLatestResult}>
                <span>Latest outcome</span>
                <strong>{latestStatus}</strong>
              </button>
              <div className="release-panel-actions" aria-label="Release quality links">
                <a className="btn btn-secondary btn-sm" href={scopedDashboardHref('#/results')} onClick={primaryLinkClick(onResults)}>View results</a>
              </div>
            </div>
          )
        )}
      </section>
    </aside>
  )
}

export default function DashboardPage({ testStatuses, metricsHistory, connectionState, onSelectTest, onOpenTestArchive, onOpenAnalysisReport, onOpenRootCause, onOpenCommandCenter, onNavigate, snapshotAudience = 'admin' }: Props) {
  const api = useApi()
  const {
    activeApplication,
    activeRelease,
    releases,
    releasesLoading,
    releasesError,
    setActiveRelease,
    refreshReleases,
  } = useApplication()
  const { activeProject } = useProject()
  const activeApplicationId = activeApplication?.id
  const activeProjectId = activeProject?.id
  const attentionDismissalScope = `${activeProjectId || 'no-project'}:${activeApplicationId || 'no-application'}:${activeRelease?.id || 'all-releases'}`
  const [dismissedAttentionByScope, setDismissedAttentionByScope] = useState<Record<string, string[]>>(() => readStoredStringArrayRecord(DASHBOARD_ATTENTION_DISMISSALS_KEY))
  useEffect(() => {
    if (Object.keys(dismissedAttentionByScope).length === 0) {
      removeStoredItem(DASHBOARD_ATTENTION_DISMISSALS_KEY)
      return
    }
    writeStoredJSON(DASHBOARD_ATTENTION_DISMISSALS_KEY, dismissedAttentionByScope)
  }, [dismissedAttentionByScope])
  const dashboardScopeReady = Boolean(activeProjectId && activeApplicationId && !releasesLoading && !releasesError)
  const testListParams = useMemo(() => dashboardScopeReady ? {
    project_id: activeProjectId,
    application_id: activeApplicationId,
    summary: true,
    limit: DEFAULT_TEST_CATALOG_PAGE_SIZE,
    offset: 0,
  } : null, [activeApplicationId, activeProjectId, dashboardScopeReady])
  const {
    tests: firstDashboardTestPage,
    total: dashboardTestTotal,
    error: testListError,
    loading: testListLoading,
    refreshing: testListRefreshing,
    updatedAt: testListUpdatedAt,
    refresh: refreshTestList,
  } = useSharedTestList(testListParams, { loader: api.listTests, pollIntervalMs: 3000 })
  const dashboardCatalogScopeKey = useMemo(() => JSON.stringify(testListParams || {}), [testListParams])
  const dashboardCatalogScopeKeyRef = useRef(dashboardCatalogScopeKey)
  dashboardCatalogScopeKeyRef.current = dashboardCatalogScopeKey
  const [dashboardCatalog, setDashboardCatalog] = useState<{
    scopeKey: string
    tests: TestSummary[]
    total: number
  }>({ scopeKey: '', tests: [], total: 0 })
  const dashboardCatalogRef = useRef(dashboardCatalog)
  const dashboardTailGenerationRef = useRef(0)
  const dashboardTailScopeRef = useRef('')
  const [dashboardTailLoading, setDashboardTailLoading] = useState(false)
  const [dashboardTailError, setDashboardTailError] = useState('')
  const commitDashboardCatalog = useCallback((next: typeof dashboardCatalog) => {
    dashboardCatalogRef.current = next
    setDashboardCatalog(next)
  }, [])

  useEffect(() => {
    dashboardTailGenerationRef.current += 1
    dashboardTailScopeRef.current = ''
    commitDashboardCatalog({ scopeKey: dashboardCatalogScopeKey, tests: [], total: 0 })
    setDashboardTailLoading(false)
    setDashboardTailError('')
  }, [commitDashboardCatalog, dashboardCatalogScopeKey])

  useEffect(() => () => {
    dashboardTailGenerationRef.current += 1
  }, [])

  useEffect(() => {
    if (!testListParams || testListUpdatedAt === null) return
    const current = dashboardCatalogRef.current
    const shouldReset = current.scopeKey !== dashboardCatalogScopeKey || dashboardTestTotal < current.total
    const testsByID = new Map<string, TestSummary>()
    if (!shouldReset) current.tests.forEach(test => testsByID.set(test.id, test))
    firstDashboardTestPage.forEach(test => testsByID.set(test.id, test))
    if (testsByID.size > dashboardTestTotal) {
      testsByID.clear()
      firstDashboardTestPage.forEach(test => testsByID.set(test.id, test))
    }
    const next = {
      scopeKey: dashboardCatalogScopeKey,
      tests: orderDashboardTestCatalog(Array.from(testsByID.values())),
      total: dashboardTestTotal,
    }
    commitDashboardCatalog(next)
    if (next.tests.length >= dashboardTestTotal || dashboardTailScopeRef.current === dashboardCatalogScopeKey) {
      if (next.tests.length >= dashboardTestTotal) {
        setDashboardTailLoading(false)
        setDashboardTailError('')
      }
      return
    }

    const requestGeneration = ++dashboardTailGenerationRef.current
    dashboardTailScopeRef.current = dashboardCatalogScopeKey
    setDashboardTailLoading(true)
    setDashboardTailError('')
    void loadTestSummaryTail(api.listTests, testListParams, {
      startOffset: firstDashboardTestPage.length,
      total: dashboardTestTotal,
      seenTestIds: firstDashboardTestPage.map(test => test.id),
      onPage: (pageTests, total) => {
        if (
          requestGeneration !== dashboardTailGenerationRef.current
          || dashboardCatalogScopeKeyRef.current !== dashboardCatalogScopeKey
        ) return
        const latest = dashboardCatalogRef.current
        const merged = new Map(latest.tests.map(test => [test.id, test]))
        pageTests.forEach(test => merged.set(test.id, test))
        commitDashboardCatalog({
          scopeKey: dashboardCatalogScopeKey,
          tests: orderDashboardTestCatalog(Array.from(merged.values())),
          total,
        })
      },
    }).catch(error => {
      if (
        requestGeneration === dashboardTailGenerationRef.current
        && dashboardCatalogScopeKeyRef.current === dashboardCatalogScopeKey
      ) setDashboardTailError(getErrorMessage(error, 'Unable to load older dashboard runs'))
    }).finally(() => {
      if (
        requestGeneration === dashboardTailGenerationRef.current
        && dashboardCatalogScopeKeyRef.current === dashboardCatalogScopeKey
      ) {
        dashboardTailScopeRef.current = ''
        setDashboardTailLoading(false)
      }
    })
  }, [api.listTests, commitDashboardCatalog, dashboardCatalogScopeKey, dashboardTestTotal, firstDashboardTestPage, testListParams, testListUpdatedAt])

  const tests = dashboardCatalog.scopeKey === dashboardCatalogScopeKey ? dashboardCatalog.tests : EMPTY_DASHBOARD_TESTS
  const dashboardCatalogReady = testListUpdatedAt !== null
    && dashboardCatalog.scopeKey === dashboardCatalogScopeKey
    && tests.length >= dashboardTestTotal
    && !dashboardTailLoading
  const refreshDashboardCatalog = useCallback(async () => {
    dashboardTailGenerationRef.current += 1
    dashboardTailScopeRef.current = ''
    commitDashboardCatalog({ scopeKey: dashboardCatalogScopeKey, tests: [], total: 0 })
    setDashboardTailLoading(false)
    setDashboardTailError('')
    await refreshTestList()
  }, [commitDashboardCatalog, dashboardCatalogScopeKey, refreshTestList])
  const [health, setHealth] = useState<HealthData | null>(null)
  const [healthError, setHealthError] = useState(false)
  const [healthUpdatedAt, setHealthUpdatedAt] = useState<number | null>(null)
  const [runFilters, setRunFilters] = useState<RunFilters>(emptyRunFilters)
  const [archiveReports, setArchiveReports] = useState<Record<string, RunArchiveReport | null>>({})
  const [userReleasePanelOpen, setUserReleasePanelOpen] = useState<boolean>(readStoredReleasePanelOpen)
  const [analysisReleasePanelOpen, setAnalysisReleasePanelOpen] = useState(false)
  const [activeDashboardTab, setActiveDashboardTab] = useState<DashboardTabKey>('activity')
  const [performanceSort, setPerformanceSort] = useState<{ field: PerformanceSortField; direction: SortDirection }>({ field: 'completed', direction: 'desc' })
  const [activitySort, setActivitySort] = useState<{ field: ActivitySortField; direction: SortDirection }>({ field: 'date', direction: 'desc' })
  const [trendDownloadError, setTrendDownloadError] = useState('')
  const [scenarioNames, setScenarioNames] = useState<Record<string, string>>({})
  const hasTopbarContributionProvider = useHasTopbarContributionProvider()
  const [selectedPerformanceTestIds, setSelectedPerformanceTestIds] = useState<Set<string>>(new Set())
  const performanceSelectAllRef = useRef<HTMLInputElement | null>(null)
  const previousPerformanceTestIdsRef = useRef<string[]>([])

  useLayoutEffect(() => {
    setArchiveReports({})
    setSelectedPerformanceTestIds(new Set())
    previousPerformanceTestIdsRef.current = []
  }, [activeApplicationId, activeProjectId])

  const testListState = useMemo<DashboardTestListState>(() => ({
    scopeReady: dashboardScopeReady,
    ready: dashboardCatalogReady,
    loading: testListLoading || dashboardTailLoading,
    refreshing: testListRefreshing || dashboardTailLoading,
    error: testListError || dashboardTailError,
    onRefresh: refreshDashboardCatalog,
  }), [dashboardCatalogReady, dashboardScopeReady, dashboardTailError, dashboardTailLoading, refreshDashboardCatalog, testListError, testListLoading, testListRefreshing])

  useEffect(() => { setRunFilters(emptyRunFilters) }, [activeProjectId, activeApplicationId, activeRelease?.id])

  // Scenario display names for the Release Trend filter. Runs only carry a
  // scenario_id, so this resolves labels — lazily, the first time the tab that
  // needs them is opened, and best-effort: the filter falls back to raw ids.
  useEffect(() => {
    if (activeDashboardTab !== 'releaseTrend' || !activeProjectId) return
    let cancelled = false
    void api.listScenarios(activeProjectId)
      .then(response => {
        if (cancelled) return
        const names: Record<string, string> = {}
        ;(response.scenarios || []).forEach(scenario => {
          if (scenario.id) names[scenario.id] = scenario.name || scenario.id
        })
        setScenarioNames(names)
      })
      .catch(() => {
        if (!cancelled) setScenarioNames({})
      })
    return () => {
      cancelled = true
    }
  }, [activeDashboardTab, activeProjectId, api])

  useEffect(() => {
    if (!dashboardScopeReady) {
      return
    }

    let cancelled = false
    let inFlight = false
    setHealth(null)
    setHealthError(false)
    setHealthUpdatedAt(null)
    const load = async () => {
      if (inFlight) {
        return
      }
      if (typeof document !== 'undefined' && document.visibilityState !== 'visible') {
        return
      }
      inFlight = true
      try {
        const healthRes = await api.getHealth()
        if (cancelled) return
        setHealth(healthRes)
        setHealthError(false)
        setHealthUpdatedAt(Date.now())
      } catch {
        if (!cancelled) setHealthError(true)
      } finally {
        inFlight = false
      }
    }

    load()
    const interval = setInterval(load, 10000)

    const handleVisibilityChange = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
        load()
      }
    }

    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', handleVisibilityChange)
    }

    return () => {
      cancelled = true
      clearInterval(interval)
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', handleVisibilityChange)
      }
    }
  }, [api, activeApplicationId, activeProjectId, dashboardScopeReady])

  const resolvedTests = useMemo(() =>
    tests.filter(t => !activeRelease?.id || t.release_id === activeRelease.id).map(t => ({
      ...t,
      status: resolveTestStatus(t, testStatuses) as TestSummary['status'],
    })),
    [tests, testStatuses, activeRelease?.id],
  )

  const activeTests = useMemo(() =>
    resolvedTests.filter(t => isLiveTestStatus(t.status) || t.status === 'PAUSED'),
    [resolvedTests],
  )

  const pendingTests = useMemo(() =>
    resolvedTests
      .filter(t => isPendingTestStatus(t.status))
      .sort((a, b) => {
        const aPosition = a.queue_position ?? Number.MAX_SAFE_INTEGER
        const bPosition = b.queue_position ?? Number.MAX_SAFE_INTEGER
        if (aPosition !== bPosition) return aPosition - bPosition
        return Date.parse(a.pending_since || a.created_at || '') - Date.parse(b.pending_since || b.created_at || '')
      }),
    [resolvedTests],
  )

  const recentTests = useMemo(() =>
    resolvedTests
      .filter(t => isCompletedTestStatus(t.status))
      .sort((a, b) => compareRunsChronologically(b, a)),
    [resolvedTests],
  )

  const dashboardReleaseOptions = useMemo(() => {
    const byId = new Map<string, Release>()
    if (activeRelease && !activeRelease.archived_at) {
      byId.set(activeRelease.id, activeRelease)
    }
    releases.forEach(release => {
      if (!release.archived_at) {
        byId.set(release.id, release)
      }
    })

    const sorted = Array.from(byId.values()).sort((left, right) => releaseTime(right) - releaseTime(left))
    const visible = sorted.slice(0, 6)
    if (activeRelease && !activeRelease.archived_at && byId.has(activeRelease.id) && !visible.some(release => release.id === activeRelease.id)) {
      return [...visible.slice(0, 5), byId.get(activeRelease.id)!]
    }
    return visible
  }, [activeRelease, releases])

  const releaseTests = useMemo(() => {
    if (!activeRelease?.id) return resolvedTests
    return resolvedTests.filter(t => t.release_id === activeRelease.id)
  }, [resolvedTests, activeRelease?.id])

  const releaseCompleted = useMemo(() =>
    releaseTests
      .filter(t => isCompletedTestStatus(t.status))
      .sort((a, b) => compareRunsChronologically(b, a)),
    [releaseTests],
  )

  const latestReleaseRun = releaseCompleted[0]
  const activeLiveMetrics = activeTests.map(test => test.live_metrics).filter(Boolean)

  // Run metadata by id, so the Release Trend panel can resolve each trend point's
  // scenario without refetching the catalog. Baselines may span releases.
  const releaseTestsById = useMemo(() => {
    const byId: Record<string, TestSummary> = {}
    tests.forEach(test => { byId[test.id] = test })
    return byId
  }, [tests])

  const archivedReleaseRuns = useMemo(() =>
    releaseCompleted
      .filter(test => Boolean(test.archive)),
    [releaseCompleted],
  )

  const archivedApplicationRuns = useMemo(() => tests.filter(test => isCompletedTestStatus(test.status) && test.archive), [tests])
  const analysisActive = activeDashboardTab === 'performance' || activeDashboardTab === 'releaseTrend'
  const releasePanelOpen = analysisActive ? analysisReleasePanelOpen : userReleasePanelOpen
  const reportRuns = analysisActive ? archivedApplicationRuns : archivedReleaseRuns
  useEffect(() => {
    setAnalysisReleasePanelOpen(false)
  }, [activeDashboardTab])

  useEffect(() => {
    const missingReports = reportRuns.filter(test => !(test.id in archiveReports))
    if (missingReports.length === 0) return

    let cancelled = false

    const loadReports = async () => {
      const entries: Array<readonly [string, RunArchiveReport | null]> = []

      if (activeProjectId) {
        const batches: TestSummary[][] = []
        for (let index = 0; index < missingReports.length; index += ARCHIVE_REPORT_BATCH_LIMIT) {
          batches.push(missingReports.slice(index, index + ARCHIVE_REPORT_BATCH_LIMIT))
        }
        const results = await Promise.allSettled(batches.map(batch => (
          api.getTestArchiveReports(batch.map(test => test.id), activeProjectId)
        )))
        results.forEach((result, index) => {
          const batch = batches[index]
          if (result.status === 'rejected') {
            batch.forEach(test => {
              entries.push([test.id, null] as const)
            })
            return
          }
          batch.forEach(test => {
            const report = result.value.reports[test.id] ?? null
            entries.push([test.id, result.value.errors?.[test.id] ? null : report] as const)
          })
        })
      } else {
        const results = await Promise.all(missingReports.map(async test => {
          try {
            const report = await api.getTestArchiveReport(test.id)
            return [test.id, report as RunArchiveReport] as const
          } catch {
            return [test.id, null] as const
          }
        }))
        entries.push(...results)
      }

      if (cancelled) return
      setArchiveReports(prev => {
        const next = { ...prev }
        entries.forEach(([id, report]) => {
          next[id] = report
        })
        return next
      })
    }

    void loadReports().catch(() => {
      if (cancelled) return
      // If report loading fails unexpectedly, mark these ids null so the
      // release trend degrades gracefully instead of retrying every render.
      setArchiveReports(prev => {
        const next = { ...prev }
        missingReports.forEach(test => {
          if (!(test.id in next)) next[test.id] = null
        })
        return next
      })
    })

    return () => {
      cancelled = true
    }
  }, [activeProjectId, api, reportRuns, archiveReports])

  const failedArchiveReportCount = useMemo(
    () => reportRuns.filter(test => archiveReports[test.id] === null).length,
    [archiveReports, reportRuns],
  )
  const archiveReportsError = failedArchiveReportCount > 0
    ? `${failedArchiveReportCount} archived performance report${failedArchiveReportCount === 1 ? '' : 's'} could not be loaded.`
    : ''

  const retryArchiveReports = () => {
    setArchiveReports(current => Object.fromEntries(
      Object.entries(current).filter(([, report]) => report !== null),
    ))
  }

  const performanceTrend = useMemo(() =>
    archivedApplicationRuns
      .map(test => {
        const report = archiveReports[test.id]
        if (!report) return null
        return {
          test,
          report,
          runtimeSummary: formatBrowserRuntimeSummary(runtimeBrowserSettings(report.manifest?.provenance?.runtime_settings) ?? runtimeBrowserSettings(test.runtime_settings)),
        }
      })
      .filter((entry): entry is PerformanceTrendEntry => Boolean(entry)),
    [archivedApplicationRuns, archiveReports],
  )

  const releaseNameById = useMemo(() => {
    const byId = new Map<string, string>()
    releases.forEach(release => byId.set(release.id, release.name || release.id))
    if (activeRelease) byId.set(activeRelease.id, activeRelease.name || activeRelease.id)
    return byId
  }, [activeRelease, releases])

  const loadComparisonTestOptions = useMemo<LoadComparisonTestOption[]>(() =>
    performanceTrend.map(({ test, report }) => ({
      id: test.id,
      name: test.name,
      releaseId: test.release_id,
      releaseName: test.release_id ? releaseNameById.get(test.release_id) || test.release_id : 'Unassigned release',
      completedAt: test.ended_at || test.start_time || test.created_at,
      vusers: report.overview.peak_active_vusers || test.total_vusers,
      transactionCount: report.overview.transactions || test.archive?.transaction_count || 0,
    })),
    [performanceTrend, releaseNameById],
  )
  const loadComparisonTestOptionIdsKey = useMemo(
    () => loadComparisonTestOptions.map(option => option.id).join('\u001f'),
    [loadComparisonTestOptions],
  )

  useLayoutEffect(() => {
    const validIds = loadComparisonTestOptionIdsKey ? loadComparisonTestOptionIdsKey.split('\u001f').filter(Boolean) : []
    setSelectedPerformanceTestIds(current => {
      const previousIds = previousPerformanceTestIdsRef.current
      const next = deriveSelectedIds(current, previousIds, validIds)
      return setEquals(current, next) ? current : next
    })
    previousPerformanceTestIdsRef.current = validIds
  }, [loadComparisonTestOptionIdsKey])

  const sortedPerformanceTrend = useMemo(() => {
    return [...performanceTrend].sort((left, right) => {
      let leftValue: string | number
      let rightValue: string | number
      switch (performanceSort.field) {
        case 'run':
          leftValue = left.test.name.toLowerCase()
          rightValue = right.test.name.toLowerCase()
          break
        case 'peak_tps':
          leftValue = left.report.overview.peak_tps || 0
          rightValue = right.report.overview.peak_tps || 0
          break
        case 'avg_ms':
          leftValue = left.report.overview.avg_response_ms || 0
          rightValue = right.report.overview.avg_response_ms || 0
          break
        case 'errors':
          leftValue = left.report.overview.error_pct || 0
          rightValue = right.report.overview.error_pct || 0
          break
        case 'sla':
          leftValue = left.report.manifest?.sla_breached ? 1 : 0
          rightValue = right.report.manifest?.sla_breached ? 1 : 0
          break
        case 'complete':
          leftValue = left.report.completeness?.score_pct ?? -1
          rightValue = right.report.completeness?.score_pct ?? -1
          break
        case 'completed':
        default:
          leftValue = completionTime(left.test)
          rightValue = completionTime(right.test)
          break
      }
      const compared = compareValues(leftValue, rightValue, performanceSort.direction)
      return compared || compareValues(completionTime(left.test), completionTime(right.test), 'desc')
    })
  }, [performanceSort, performanceTrend])
  const effectiveSelectedPerformanceTestIds = useMemo(() => {
    const validIds = loadComparisonTestOptionIdsKey ? loadComparisonTestOptionIdsKey.split('\u001f').filter(Boolean) : []
    const previousIds = previousPerformanceTestIdsRef.current
    const previousIdsKey = previousIds.join('\u001f')
    if (previousIdsKey === loadComparisonTestOptionIdsKey) {
      return selectedPerformanceTestIds
    }
    return deriveSelectedIds(selectedPerformanceTestIds, previousIds, validIds)
  }, [loadComparisonTestOptionIdsKey, selectedPerformanceTestIds])
  const selectedPerformanceTestIdList = useMemo(
    () => loadComparisonTestOptions.map(option => option.id).filter(id => effectiveSelectedPerformanceTestIds.has(id)),
    [effectiveSelectedPerformanceTestIds, loadComparisonTestOptions],
  )
  const visiblePerformanceTestIds = useMemo(
    () => sortedPerformanceTrend.map(({ test }) => test.id),
    [sortedPerformanceTrend],
  )
  const selectedVisiblePerformanceTestCount = useMemo(
    () => visiblePerformanceTestIds.filter(id => effectiveSelectedPerformanceTestIds.has(id)).length,
    [effectiveSelectedPerformanceTestIds, visiblePerformanceTestIds],
  )
  const allVisiblePerformanceTestsSelected = visiblePerformanceTestIds.length > 0
    && selectedVisiblePerformanceTestCount === visiblePerformanceTestIds.length
  const hasPartialVisiblePerformanceSelection = selectedVisiblePerformanceTestCount > 0
    && selectedVisiblePerformanceTestCount < visiblePerformanceTestIds.length

  useEffect(() => {
    if (performanceSelectAllRef.current) {
      performanceSelectAllRef.current.indeterminate = hasPartialVisiblePerformanceSelection
    }
  }, [hasPartialVisiblePerformanceSelection])

  const setPerformanceTestSelected = (testId: string, checked: boolean) => {
    setSelectedPerformanceTestIds(current => {
      const next = new Set(current)
      if (checked) {
        next.add(testId)
      } else {
        next.delete(testId)
      }
      return setEquals(current, next) ? current : next
    })
  }

  const setVisiblePerformanceTestsSelected = (checked: boolean) => {
    setSelectedPerformanceTestIds(current => {
      const next = new Set(current)
      visiblePerformanceTestIds.forEach(testId => {
        if (checked) {
          next.add(testId)
        } else {
          next.delete(testId)
        }
      })
      return setEquals(current, next) ? current : next
    })
  }

  const releaseTrendStats = useMemo(() => buildReleaseTrendStats(performanceTrend.filter(entry => !activeRelease || entry.test.release_id === activeRelease.id)), [performanceTrend, activeRelease])

  const sortedRecentTests = useMemo(() => {
    return filterDashboardRuns(recentTests, runFilters, archiveReports, testListUpdatedAt ?? Date.now()).sort((left, right) => {
      let leftValue: string | number
      let rightValue: string | number
      switch (activitySort.field) {
        case 'run':
          leftValue = left.name.toLowerCase()
          rightValue = right.name.toLowerCase()
          break
        case 'status':
          leftValue = left.status.toLowerCase()
          rightValue = right.status.toLowerCase()
          break
        case 'vusers':
          leftValue = left.total_vusers || 0
          rightValue = right.total_vusers || 0
          break
        case 'duration':
          leftValue = parseDurationValue(left.duration)
          rightValue = parseDurationValue(right.duration)
          break
        case 'transactions':
          leftValue = left.archive?.transaction_count ?? -1
          rightValue = right.archive?.transaction_count ?? -1
          break
        case 'date':
        default:
          leftValue = completionTime(left)
          rightValue = completionTime(right)
          break
      }
      const compared = compareValues(leftValue, rightValue, activitySort.direction)
      return compared || compareValues(completionTime(left), completionTime(right), 'desc')
    })
  }, [activitySort, recentTests, runFilters, archiveReports, testListUpdatedAt])

  const stats = useMemo(() => {
    const completed = resolvedTests.filter(t => t.status === 'COMPLETE').length
    const failed = resolvedTests.filter(t => t.status === 'FAILED').length
    const aborted = resolvedTests.filter(t => t.status === 'ABORTED').length
    const activeVUsers = activeTests.reduce((sum, test) => sum + (test.live_metrics?.active_vusers ?? test.total_vusers ?? 0), 0)
    // Each run's rate in its own unit (requests/s once it sends requests, TPS
    // for goal runs and runs without requests), summed per unit; error rates
    // are each run's own, run to date, as on its Command Center page.
    const rates = activeTests.map(test => {
      const population = liveThroughputPopulation(test, livePopulation(test.live_metrics))
      return { population, rate: test.live_metrics ? liveRate(test.live_metrics, population) : undefined }
    })
    const activeThroughput = rates.length > 0 && rates.every(item => Number.isFinite(item.rate)) ? formatActiveThroughput(rates as Array<{ population: LivePopulation; rate: number }>) : undefined
    const avgLatency = activeLiveMetrics.length
      ? activeLiveMetrics.reduce((sum, metrics) => sum + (metrics?.avg_response_ms || 0), 0) / activeLiveMetrics.length
      : 0
    const errorRates = activeTests.map(test => liveRunErrorPercent(test.live_metrics))
    const avgError = errorRates.length > 0 && errorRates.every(rate => Number.isFinite(rate))
      ? (errorRates as number[]).reduce((sum, rate) => sum + rate, 0) / errorRates.length
      : undefined
    return { total: resolvedTests.length, completed, failed, aborted, active: activeTests.length, activeVUsers, activeThroughput, avgLatency, avgError }
  }, [resolvedTests, activeTests, activeLiveMetrics])

  const releaseStats = useMemo(() => {
    const completed = releaseCompleted.filter(t => t.status === 'COMPLETE').length
    const failed = releaseCompleted.filter(t => t.status === 'FAILED').length
    const aborted = releaseCompleted.filter(t => t.status === 'ABORTED').length
    const archived = releaseCompleted.filter(t => t.archive).length
    const totalTx = releaseCompleted.reduce((sum, test) => sum + (test.archive?.transaction_count || 0), 0)
    return { total: releaseTests.length, completed, failed, aborted, archived, totalTx }
  }, [releaseTests, releaseCompleted])

  const attentionItems = useMemo(() => buildDashboardAttention(activeTests, pendingTests, releaseCompleted, archiveReports, healthError ? [] : health?.capacity_availability?.warnings, healthError), [activeTests, pendingTests, releaseCompleted, archiveReports, health, healthError])
  const dismissedAttentionIds = useMemo(() => new Set(dismissedAttentionByScope[attentionDismissalScope] || []), [attentionDismissalScope, dismissedAttentionByScope])
  const visibleAttentionItems = useMemo(() => attentionItems.filter(item => !dismissedAttentionIds.has(item.id)), [attentionItems, dismissedAttentionIds])
  const dismissAttentionItem = useCallback((itemId: string) => {
    setDismissedAttentionByScope(current => {
      const dismissed = current[attentionDismissalScope] || []
      if (dismissed.includes(itemId)) return current
      // Do not prune temporarily absent ids: archive and health attention items
      // can appear only after their independent requests settle.
      const retainedScopes = Object.entries(current).filter(([scope]) => scope !== attentionDismissalScope)
      const next = Object.fromEntries([
        ...retainedScopes,
        [attentionDismissalScope, [...dismissed, itemId].slice(-MAX_DASHBOARD_DISMISSALS_PER_SCOPE)] as const,
      ].slice(-MAX_DASHBOARD_ATTENTION_SCOPES))
      return next
    })
  }, [attentionDismissalScope])

  const statusColor = healthError ? 'stale' : !health ? 'checking' : health.status === 'healthy' ? 'healthy' : 'degraded'
  const statusLabel = statusColor === 'stale' ? 'Stale' : statusColor === 'healthy'
    ? 'Healthy'
    : statusColor === 'degraded'
      ? 'Degraded'
      : statusColor === 'checking'
        ? 'Connecting'
        : 'Offline'

  const navigateToMonitoring = () => onNavigate('monitoring')
  const navigateToTests = () => onNavigate('command-center')
  const navigateToNewTest = () => onNavigate('new-test')
  const navigateToResults = () => onNavigate('results')
  const downloadTrendCsv = async () => {
    if (!activeRelease?.id) return
    setTrendDownloadError('')
    try {
      const blob = await api.downloadReleaseTrend(activeRelease.id)
      const filename = `${(activeRelease.name || 'release').replace(/\s+/g, '-').toLowerCase()}-${activeRelease.id}-trend.csv`
      await downloadBlob(blob, filename)
    } catch (cause: unknown) {
      const detail = cause instanceof Error && cause.message ? `: ${cause.message}` : ''
      setTrendDownloadError(`Could not export the release trend${detail}`)
    }
  }
  const navigateToLatestResult = () => {
    if (latestReleaseRun) {
      onSelectTest(latestReleaseRun.id)
      return
    }
    onNavigate('results')
  }
  const navigateToPrimaryActiveRun = () => {
    if (activeTests[0]) {
      onSelectTest(activeTests[0].id)
      return
    }
    setActiveDashboardTab('active')
  }
  const navigateToPendingRun = (id?: string) => {
    if (id && onOpenCommandCenter) {
      onOpenCommandCenter(id)
      return
    }
    if (id) {
      onSelectTest(id)
      return
    }
    onNavigate('command-center')
  }
  const requestPerformanceSort = (field: PerformanceSortField) => {
    setPerformanceSort(current => ({
      field,
      direction: current.field === field
        ? current.direction === 'asc' ? 'desc' : 'asc'
        : performanceSortDefaults[field],
    }))
  }
  const requestActivitySort = (field: ActivitySortField) => {
    setActivitySort(current => ({
      field,
      direction: current.field === field
        ? current.direction === 'asc' ? 'desc' : 'asc'
        : activitySortDefaults[field],
    }))
  }
  const dashboardTabCounts = useMemo<Record<DashboardTabKey, number>>(() => ({
    activity: recentTests.length,
    active: stats.active + pendingTests.length,
    performance: performanceTrend.length,
    releaseTrend: performanceTrend.length,
  }), [performanceTrend.length, recentTests.length, stats.active, pendingTests.length])
  const activeDashboardTabLabel = dashboardTabs.find(tab => tab.id === activeDashboardTab)?.label || 'Dashboard'
  const dashboardTabControls = useMemo(() => (
    <TabList className="dash-tab-row topbar-page-section-toggle" role="tablist" aria-label="Dashboard sections" onKeyDown={handleTabKey}>
      {dashboardTabs.map(tab => (
        <button
          key={tab.id}
          type="button"
          role="tab"
          aria-selected={activeDashboardTab === tab.id}
          className={`dash-tab ${activeDashboardTab === tab.id ? 'active' : ''}`}
          onClick={() => setActiveDashboardTab(tab.id)} tabIndex={(activeDashboardTab === tab.id) ? 0 : -1}
        >
          <span>{tab.id === 'active' && pendingTests.length > 0 ? 'Active & queued' : tab.label}</span>
          <strong>{dashboardTabCounts[tab.id]}</strong>
        </button>
      ))}
    </TabList>
  ), [activeDashboardTab, dashboardTabCounts, pendingTests.length])
  const dashboardScopeLabel = `${activeApplication?.name || 'Application'} / ${activeRelease?.name || 'All releases'}`
  const dashboardTopbarContribution = useMemo(() => ({
    id: 'dashboard-page',
    title: 'Dashboard',
    meta: [{ id: 'dashboard-scope', label: dashboardScopeLabel }],
    controls: dashboardTabControls,
    priority: 10,
  }), [dashboardScopeLabel, dashboardTabControls])

  useTopbarContribution(dashboardTopbarContribution)
  const renderPerformanceSortHeader = (field: PerformanceSortField, label: string, className = '') => (
    <th className={`sortable ${className}`.trim()}>
      <button type="button" onClick={() => requestPerformanceSort(field)}>
        <span>{label}</span>
        <SortIcon active={performanceSort.field === field} direction={performanceSort.direction} />
      </button>
    </th>
  )
  const renderActivitySortHeader = (field: ActivitySortField, label: string, className = '') => (
    <th className={`sortable ${className}`.trim()}>
      <button type="button" onClick={() => requestActivitySort(field)}>
        <span>{label}</span>
        <SortIcon active={activitySort.field === field} direction={activitySort.direction} />
      </button>
    </th>
  )
  const performanceTableBounds = useBottomBoundedTable(`${activeDashboardTab}:${releasePanelOpen}:${sortedPerformanceTrend.length}`)
  const activityTableBounds = useBottomBoundedTable(`${activeDashboardTab}:${releasePanelOpen}:${sortedRecentTests.length}:${visibleAttentionItems.length}`)
  const activeTestIds = useMemo(() => activeTests.map(test => test.id), [activeTests])
  const aggregateHistory = useMemo(() => {
    return aggregateDashboardTpsHistory(activeTestIds, metricsHistory)
  }, [activeTestIds, metricsHistory])

  if (activeApplicationId && (releasesLoading || releasesError)) {
    return (
      <div className="page dash">
        <div className="page-header">
          <div>
            <h2>Dashboard</h2>
            <p className="page-subtitle">{activeApplication?.name || 'Application'} / Release scope unavailable</p>
          </div>
        </div>
        {releasesLoading ? (
          <div className="empty-card" role="status">
            <p>Loading release scope…</p>
            <p className="empty-hint">Dashboard data will appear after the selected release is confirmed.</p>
          </div>
        ) : (
          <div className="settings-error-inline" role="alert">
            <span>{releasesError}</span>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() => void refreshReleases(activeApplicationId).catch(() => undefined)}
            >
              Retry release load
            </button>
          </div>
        )}
      </div>
    )
  }

  return (
    <div className="page dash">
      <div className="page-header">
        <div>
          <h2>Dashboard</h2>
          <p className="page-subtitle">
            {activeApplication?.name || 'Application'} / {activeRelease?.name || 'All releases'} performance overview
          </p>
        </div>
      </div>

      <DashboardTestListStatus {...testListState} />
      {connectionState !== 'connected' && <p className="dashboard-context-note" role="status">Live stream: {connectionState}. Run metadata is polled separately; live workload samples may be stale.</p>}

      {testListState.ready && <DashboardLandingSummary compact={analysisActive}
        releaseName={activeRelease?.name || 'All releases'} completed={releaseCompleted} reports={archiveReports}
        activeCount={activeTests.length} queuedCount={pendingTests.length} updatedAt={testListUpdatedAt}
        stale={Boolean(testListState.error)} attention={visibleAttentionItems}
        attentionLoading={releaseCompleted.some(test => test.archive && !(test.id in archiveReports))}
        onQueue={() => { setActiveDashboardTab('active') }} onResults={navigateToResults}
        onDismissAttention={item => dismissAttentionItem(item.id)}
        onAttention={item => {
          if (item.destination === 'evidence') { setRunFilters({ ...emptyRunFilters, evidence: 'unavailable' }); setActiveDashboardTab('activity') }
          else if (item.destination === 'root-cause' && item.testId && onOpenRootCause) onOpenRootCause(item.testId, item.rootCause || {})
          else if (item.testId) { if (pendingTests.some(test => test.id === item.testId)) navigateToPendingRun(item.testId); else onSelectTest(item.testId) }
          else navigateToMonitoring()
        }}
      />}

      <div className={`dash-dashboard-layout ${releasePanelOpen ? 'snapshot-open' : 'snapshot-collapsed'}`}>
        <div className="dash-main-column">
          <div className="dash-primary-content">
            {!hasTopbarContributionProvider && dashboardTabControls}

            <div className="dash-tab-panel" role="tabpanel" aria-label={`${activeDashboardTabLabel} dashboard section`}>
        {testListState.ready && activeDashboardTab === 'performance' && (
          <section className="dash-section dash-performance-trend">
            <div className="dash-section-heading-row">
              <h3 className="dash-section-title">Application performance evidence</h3>
              <div className="dash-section-heading-actions">
                {performanceTrend.length > 0 && (
                  <a className="btn btn-secondary btn-sm" href={scopedDashboardHref('#/results')} onClick={primaryLinkClick(navigateToResults)}>
                    View results
                  </a>
                )}
                <span className="dash-context-chip">{archivedApplicationRuns.length || 0} archived runs across application releases</span>
              </div>
            </div>
            {archiveReportsError && (
              <div className="dash-empty small" role="alert">
                <span>{archiveReportsError}</span>
                <button type="button" className="btn btn-secondary btn-sm" onClick={retryArchiveReports}>Retry reports</button>
              </div>
            )}
            {trendDownloadError && (
              <div className="dash-empty small" role="alert">
                <span>{trendDownloadError}</span>
              </div>
            )}
            {performanceTrend.length === 0 ? (
              <div className="dash-empty small">
                <span>No archived performance reports yet</span>
              </div>
            ) : (
              <>
                {activeApplicationId && (
                  <LoadComparisonPanel
                    key={activeApplicationId}
                    applicationId={activeApplicationId}
                    runsById={releaseTestsById}
                    reportsById={archiveReports}
                    getLoadComparison={api.getLoadComparison}
                    testOptions={loadComparisonTestOptions}
                    selectedTestIds={selectedPerformanceTestIdList}
                    onSelectedTestIdsChange={ids => setSelectedPerformanceTestIds(new Set(ids))}
                  />
                )}
                <div className="trend-table-wrap" ref={performanceTableBounds.ref} style={performanceTableBounds.style}>
                  <table className="trend-table">
                    <thead>
                      <tr>
                        <th className="trend-table-checkbox-col">
                          <label className="trend-table-checkbox">
                            <input
                              ref={performanceSelectAllRef}
                              type="checkbox"
                              aria-label="Select all visible runs for load comparison"
                              checked={allVisiblePerformanceTestsSelected}
                              disabled={visiblePerformanceTestIds.length === 0}
                              onChange={event => setVisiblePerformanceTestsSelected(event.currentTarget.checked)}
                            />
                          </label>
                        </th>
                        {renderPerformanceSortHeader('run', 'Run')}
                        {renderPerformanceSortHeader('completed', 'Completed')}
                        {renderPerformanceSortHeader('peak_tps', 'Peak TPS', 'num')}
                        {renderPerformanceSortHeader('avg_ms', 'Archive avg ms', 'num')}
                        {renderPerformanceSortHeader('errors', 'Archive errors', 'num')}
                        {renderPerformanceSortHeader('sla', 'Acceptance', 'num')}
                        {renderPerformanceSortHeader('complete', 'Complete', 'num')}
                        {onOpenTestArchive && <th>Actions</th>}
                      </tr>
                    </thead>
                    <tbody>
                      {sortedPerformanceTrend.map(({ test, report, runtimeSummary }) => (
                        <tr
                          key={test.id}
                          onClick={event => {
                            const target = event.target as HTMLElement
                            if (target.closest('.trend-table-checkbox')) return
                            (onOpenTestArchive ?? onSelectTest)(test.id)
                          }}
                        >
                          <td className="trend-table-checkbox-col">
                            <label className="trend-table-checkbox">
                              <input
                                type="checkbox"
                                aria-label={`Select ${test.name} (${runReference(test)}) for load comparison`}
                                checked={effectiveSelectedPerformanceTestIds.has(test.id)}
                                onChange={event => setPerformanceTestSelected(test.id, event.currentTarget.checked)}
                              />
                            </label>
                          </td>
                          <td aria-label="Trend actions">
                            <a
                              className="dash-source-link"
                              title={test.name}
                              href={scopedDashboardHref(`#/report/${encodeURIComponent(test.id)}`)}
                              onClick={primaryLinkClick(() => (onOpenTestArchive ?? onSelectTest)(test.id), true)}
                            >
                              {test.name}
                            </a>
                            <span className="trend-run-meta">{runReference(test)} · {releaseNameById.get(test.release_id || '') || test.release_id} · {test.total_vusers} planned VUsers</span>
                            {runtimeSummary && <span className="trend-run-meta">{runtimeSummary}</span>}
                          </td>
                          <td>{formatDateTime(test.ended_at || test.start_time || test.created_at)}</td>
                          <td className="num strong">{formatNumber(report.overview.peak_tps, 1)}</td>
                          <td className="num">{formatNumber(report.overview.avg_response_ms)}</td>
                          <td className={`num ${report.overview.error_pct > 0 ? 'text-danger strong' : ''}`}>
                            {formatReportPercent(report.overview.error_pct)}
                          </td>
                          <td className={`num ${reportAcceptance(report).failed ? 'text-danger strong' : ''}`}>
                            {reportAcceptance(report).status}
                          </td>
                          <td className="num">{formatOptionalNumber(report.completeness?.score_pct, 0)}%</td>
                          {onOpenTestArchive && (
                            <td aria-label="Trend actions">
                              <div className="trend-row-actions">
                                <a className="btn btn-sm btn-primary" aria-label={`View results for ${test.name} (${runReference(test)})`} href={scopedDashboardHref(`#/report/${encodeURIComponent(test.id)}`)} onClick={primaryLinkClick(() => onOpenTestArchive(test.id), true)}>View results</a>
                              </div>
                            </td>
                          )}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </>
            )}
          </section>
        )}

        {testListState.ready && activeDashboardTab === 'active' && (
          <section className="dash-section">
            <h3 className="dash-section-title">
              Active tests
              {stats.active > 0 && <span className="dash-badge pulse">{stats.active}</span>}
            </h3>
            {pendingTests.length > 0 && <section className="dashboard-queue" aria-label="Queued runs">
              <div className="dashboard-summary-heading"><h3>Queued runs ({pendingTests.length})</h3><button type="button" className="btn btn-secondary btn-sm" onClick={() => navigateToPendingRun(pendingTests[0]?.id)}>View queued tests</button></div>
              {pendingTests.map(test => <div className="dashboard-queue-row" key={test.id}>
                <div><strong>{test.name}</strong><span>{runReference(test)} · {test.queue_position ? `Queue #${test.queue_position}` : test.status}</span><span>{pendingRunDetail(test)}</span></div>
                <a className="btn btn-secondary btn-sm" aria-label={`Open queued run ${test.name} (${runReference(test)})`} href={scopedDashboardHref(`#/command-center/${encodeURIComponent(test.id)}`)} onClick={primaryLinkClick(() => navigateToPendingRun(test.id))}>Open in Command Center</a>
              </div>)}
            </section>}
            {activeTests.length === 0 && pendingTests.length > 0 ? <p className="dashboard-context-note">No tests currently running. Generator readiness does not guarantee project capacity.</p> : activeTests.length === 0 ? (
              <div className="dash-empty compact">
                <span className="dash-empty-icon">
                  <svg width="32" height="32" viewBox="0 0 24 24" fill="none" stroke="var(--text-muted)" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
                    <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />
                  </svg>
                </span>
                <span>No tests currently running</span>
                <span className="dash-empty-hint">Start a scenario from the New run page</span>
                <a
                  className="btn btn-sm btn-primary"
                  href={scopedDashboardHref('#/new-test')}
                  onClick={primaryLinkClick(navigateToNewTest)}
                >
                  Start a new run
                </a>
              </div>
            ) : (
              <div className="dash-active-grid">
                {activeTests.map(test => {
                  const history = metricsHistory[test.id] || []
                  const latest = test.live_metrics
                  const population = livePopulation(latest)
                  const throughputPopulation = liveThroughputPopulation(test, population)
                  // Same trailing 10-second window as the Command Center hero, so
                  // both read the same throughput; 1-second samples jump around.
                  // Groups the run reports without configuring them average too.
                  const recent = recentMetricAverages(history, undefined, { groups: [...new Set([...(test.groups || []).map(group => group.name), ...Object.keys(latest?.groups ?? {})])] })
                  const recentRate = throughputPopulation === 'requests' ? recent.requestRate : recent.tps
                  const cardRate = recentRate ?? liveRate(latest, throughputPopulation)
                  const rateWindow = recentRate !== undefined ? RECENT_AVERAGE_LABEL : 'last sample'
                  const errorCounts = liveRunCounts(latest, population)
                  const cardArt = recent.art ?? latest?.avg_response_ms
                  const runtimeSummary = formatBrowserRuntimeSummary(runtimeBrowserSettings(test.runtime_settings))
                  const metricOption = graphMetricOptions[0]
                  const chartData = history.slice(-60).map(point => ({
                    ...point,
                    selectedMetric: getHistoryMetric(point, metricOption.key),
                  }))
                  const groupRows = buildActiveGroupMetricRows(test, population, throughputPopulation, recent)
                  return (
                    <div
                      key={test.id}
                      className="dash-active-card"
                    >
                      <div className="dac-header">
                        <div className="dac-title-wrap">
                          <a className="btn btn-ghost dac-name" aria-label={`Open live test ${test.name}`} title={test.name} href={scopedDashboardHref(`#/command-center/${encodeURIComponent(test.id)}`)} onClick={primaryLinkClick(() => onSelectTest(test.id))}>{test.name}</a>
                        </div>
                        <StatusBadge status={test.status} />
                      </div>
                      <div className="dac-metrics">
                        <div className="dac-metric">
                          <span className="dac-metric-value">{latest?.active_vusers ?? test.total_vusers}</span>
                          <span className="dac-metric-label">VUsers</span>
                        </div>
                        <div className="dac-metric">
                          <span className="dac-metric-value">{cardRate === undefined ? MISSING_VALUE : formatFixed(cardRate, 1)}</span>
                          <span className="dac-metric-label">{throughputLabel(throughputPopulation)} ({rateWindow})</span>
                        </div>
                        <div className="dac-metric">
                          <span className="dac-metric-value">{cardArt === undefined ? MISSING_VALUE : formatFixed(cardArt, 0)}</span>
                          <span className="dac-metric-label">{recent.art !== undefined ? `ART ms (${RECENT_AVERAGE_LABEL})` : 'ART ms'}</span>
                        </div>
                        <div className="dac-metric">
                          <span className={`dac-metric-value ${(liveRunErrorPercent(latest, population) ?? 0) > 0 ? 'text-danger' : ''}`}>
                            {formatFixed(liveRunErrorPercent(latest, population) ?? 0, 2)}%
                          </span>
                          <span className="dac-metric-label" title={errorCounts?.basis === 'window' ? 'Error rate of the last sample window' : 'Error rate since the run started'}>{errorRateLabel(population)} ({errorRateBasisLabel(errorCounts?.basis)})</span>
                        </div>
                      </div>
                      {chartData.length > 1 && (
                        <div className="dac-sparkline">
                          <SeriesChartExport id={`active-${test.id}`} title={`${test.name} ${metricOption.label}`} rows={chartData} axes={[{ key: "time", label: "Captured time", value: point => point.timestampMs === undefined ? point.time : new Date(point.timestampMs).toISOString() }]} series={[{ key: "selectedMetric", label: metricOption.label, unit: "/s" }]} context={{ run_id: test.id, window: "Last 60 retained intervals" }}><ResponsiveContainer width="100%" height={60}>
                            <AreaChart data={chartData}>
                              <defs>
                                <linearGradient id={`spark-${test.id}`} x1="0" y1="0" x2="0" y2="1">
                                  <stop offset="0%" stopColor={metricOption.color} stopOpacity={0.3} />
                                  <stop offset="100%" stopColor={metricOption.color} stopOpacity={0} />
                                </linearGradient>
                              </defs>
                              <Area
                                type="monotone"
                                dataKey="selectedMetric"
                                stroke={metricOption.color}
                                fill={`url(#spark-${test.id})`}
                                strokeWidth={1.5}
                                isAnimationActive={false}
                              />
                            </AreaChart>
                          </ResponsiveContainer></SeriesChartExport>
                          <span className="dac-chart-label">{metricOption.label}</span>
                        </div>
                      )}
                      {groupRows.length > 0 && (
                        <div className="dac-group-table-wrap">
                          <table className="dac-group-table" aria-label={`${test.name} group metrics`}>
                            <caption>
                              {throughputLabel(throughputPopulation)} {rateWindow === RECENT_AVERAGE_LABEL ? `averaged over the last ${RECENT_AVERAGE_WINDOW}` : 'from the last sample'}; {population === 'requests' ? 'request' : 'transaction'} error rates and counts {errorCounts?.basis === 'window' ? 'from the last sample' : 'run to date'}.
                            </caption>
                            <thead>
                              <tr>
                                <th>Group</th>
                                <th className="num">VUsers</th>
                                <th className="num">{throughputLabel(throughputPopulation)}</th>
                                <th className="num">{metricHeader('art')}</th>
                                <th className="num">{metricHeader('errorRate')}</th>
                                <th className="num">{population === 'requests' ? 'Requests' : 'Passed'}</th>
                                <th className="num">Failed</th>
                              </tr>
                            </thead>
                            <tbody>
                              {groupRows.map(row => (
                                <tr key={row.name} className={row.hasLiveMetrics ? undefined : 'is-pending'}>
                                  <td>
                                    <span className="dac-group-name" title={row.name}>{row.name}</span>
                                  </td>
                                  <td className="num strong">{formatOptionalCount(row.vusers)}</td>
                                  <td className="num">{formatOptionalNumber(row.rate, 1)}</td>
                                  <td className="num">{formatOptionalNumber(row.avgResponseMs, 0)}</td>
                                  <td className={`num ${(row.errorPct ?? 0) > 0 ? 'text-danger strong' : ''}`}>{formatOptionalPercent(row.errorPct)}</td>
                                  <td className="num">{formatOptionalCount(row.count)}</td>
                                  <td className={`num ${(row.failed ?? 0) > 0 ? 'text-danger strong' : ''}`}>{formatOptionalCount(row.failed)}</td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        </div>
                      )}
                      <div className="dac-footer">
                        <span className="dac-detail">{test.total_vusers} VUsers · {test.groups?.length || 1} group{(test.groups?.length || 1) > 1 ? 's' : ''}</span>
                        <span className="dac-detail">{formatDurationDisplay(test.duration)}{runtimeSummary ? ` · ${runtimeSummary}` : ''}</span>
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
            {activeTests.length > 0 && aggregateHistory.length > 1 && (
              <div className="dash-aggregate-chart">
                <button type="button" className="btn btn-ghost btn-sm aggregate-label" onClick={navigateToTests}>Aggregate TPS (active tests)</button>
                <SeriesChartExport id="active-aggregate" title="Aggregate TPS" rows={aggregateHistory} axes={[{ key: "time", label: "Aligned captured time", value: point => point.timestampMs === undefined ? point.time : new Date(point.timestampMs).toISOString() }]} series={[{ key: "tps", label: "Retained aggregate TPS", unit: "/s" }]} context={{ run_ids: activeTestIds, alignment: "Timestamp buckets; legacy clock-only samples align newest intervals", coverage: "Only retained samples contribute; this is not guaranteed complete fleet coverage" }}><ResponsiveContainer width="100%" height={70}>
                  <AreaChart data={aggregateHistory}>
                    <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" />
                    <XAxis dataKey="time" hide />
                    <YAxis hide />
                    <Tooltip
                      contentStyle={{ ...chartTooltipContentStyle, borderRadius: 6, fontSize: 12 }}
                      labelStyle={{ color: 'var(--text-primary)', fontWeight: 600 }}
                    />
                    <Area type="monotone" dataKey="tps" stroke="var(--chart-2)" fill="var(--chart-2)" fillOpacity={0.15} strokeWidth={1.5} isAnimationActive={false} />
                  </AreaChart>
                </ResponsiveContainer></SeriesChartExport>
              </div>
            )}
          </section>
        )}

        {testListState.ready && activeDashboardTab === 'activity' && (
          <section className="dash-section dash-activity">
            <div className="dashboard-summary-heading"><h3 className="dash-section-title">Recent completed runs</h3><button type="button" className="btn btn-secondary btn-sm" onClick={navigateToResults}>All results</button></div>
            {recentTests.length > 0 && <div className="dashboard-run-filters" role="search" aria-label="Filter completed runs">
              <label>Find a run<input type="search" autoComplete="off" value={runFilters.search} placeholder="Name or run reference" onChange={event => setRunFilters(current => ({ ...current, search: event.target.value }))} /></label>
              <label>Period<select value={runFilters.days} onChange={event => setRunFilters(current => ({ ...current, days: event.target.value }))}><option value="all">All time</option><option value="1">Last 24 hours</option><option value="7">Last 7 days</option><option value="30">Last 30 days</option><option value="90">Last 90 days</option></select></label>
              <label>Execution<select value={runFilters.status} onChange={event => setRunFilters(current => ({ ...current, status: event.target.value }))}><option value="all">All states</option><option value="COMPLETE">Complete</option><option value="STOPPED">Stopped by operator</option><option value="FAILED">Failed</option><option value="ABORTED">Aborted</option></select></label>
              <label>Evidence<select value={runFilters.evidence} onChange={event => setRunFilters(current => ({ ...current, evidence: event.target.value }))}><option value="all">All evidence</option><option value="available">Archive available</option><option value="unavailable">Archive unavailable</option></select></label>
              <label>Acceptance<select value={runFilters.acceptance} onChange={event => setRunFilters(current => ({ ...current, acceptance: event.target.value }))}><option value="all">All outcomes</option>{['Pass', 'Fail', 'Inconclusive', 'Not assessed', 'Unavailable', 'Loading'].map(value => <option key={value} value={value}>{value}</option>)}</select></label>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => setRunFilters(emptyRunFilters)}>Clear filters</button>
              <span>{sortedRecentTests.length} of {recentTests.length} runs</span>
            </div>}
            {recentTests.length > 0 && sortedRecentTests.length === 0 && <p role="status">No runs match these filters. Clear filters to see all completed runs.</p>}
            {recentTests.length === 0 ? (
              <div className="dash-empty compact">
                <span>No completed tests yet</span>
                <span className="dash-empty-hint">Start a test to build activity, performance, and release history.</span>
                <a className="btn btn-primary btn-sm" href={scopedDashboardHref('#/new-test')} onClick={primaryLinkClick(navigateToNewTest)}>Start a new run</a>
              </div>
            ) : (
              <div className="trend-table-wrap" ref={activityTableBounds.ref} style={activityTableBounds.style}>
                <table className="trend-table dash-activity-table">
                  <thead>
                    <tr>
                      {renderActivitySortHeader('run', 'Run')}
                      {renderActivitySortHeader('status', 'Status')}
                      {renderActivitySortHeader('vusers', 'VUsers', 'num')}
                      {renderActivitySortHeader('duration', 'Configured duration', 'num')}
                      {renderActivitySortHeader('transactions', 'Archive records', 'num')}
                      {renderActivitySortHeader('date', 'Date / time')}
                      {onOpenCommandCenter && <th>Actions</th>}
                    </tr>
                  </thead>
                  <tbody>
                    {sortedRecentTests.map(test => {
                      const runtimeSummary = formatBrowserRuntimeSummary(runtimeBrowserSettings(test.runtime_settings))
                      const completedAction = ['COMPLETE', 'FAILED', 'ABORTED'].includes(test.status) && Boolean(onOpenTestArchive)
                      return (
                        <tr key={test.id} onClick={event => { if (!insideRowDisclosure(event)) onSelectTest(test.id) }}>
                          <td>
                            <a
                              className="dash-source-link"
                              title={test.name}
                              href={scopedDashboardHref(`#/${completedAction ? 'report' : 'command-center'}/${encodeURIComponent(test.id)}`)}
                              onClick={primaryLinkClick(() => onSelectTest(test.id), true)}
                            >
                              {test.name}
                            </a>
                            <span className="trend-run-meta dashboard-run-reference">{runReference(test)}</span>
                            <span className="dashboard-evidence" title={test.archive ? 'A saved archive is available. Acceptance is assessed separately.' : 'Saved archive unavailable; publication progress is unknown.'}>{test.archive ? 'Archive available' : 'Archive unavailable'} · Acceptance: {dashboardAcceptance(test, archiveReports)}{dashboardRootCauseText(archiveReports[test.id])}</span>
                            <details className="dashboard-run-details">
                              <summary>Run details<span className="dashboard-sr-only"> for {test.name} ({runReference(test)})</span></summary>
                              <dl><div><dt>Configured VUsers</dt><dd>{test.total_vusers}</dd></div><div><dt>Configured duration</dt><dd>{formatDurationDisplay(test.duration) || 'Not recorded'}</dd></div><div><dt>Archive records</dt><dd>{test.archive ? test.archive.transaction_count.toLocaleString() : 'Unavailable — publication progress unknown'}</dd></div></dl>
                            </details>
                            {(test.script_name || runtimeSummary) && (
                              <span className="trend-run-meta">{[test.script_name, runtimeSummary].filter(Boolean).join(' · ')}</span>
                            )}
                          </td>
                          <td><StatusBadge status={test.status} stoppedByOperator={Boolean(test.stopped_by_subject)} /></td>
                          <td className="num">{test.total_vusers}</td>
                          <td className="num">{formatDurationDisplay(test.duration)}</td>
                          <td className="num">{test.archive ? test.archive.transaction_count.toLocaleString() : '—'}</td>
                          <td>{formatDateTime(test.ended_at || test.start_time || test.created_at)}</td>
                          {onOpenCommandCenter && (
                            <td>
                              <a
                                className="btn btn-sm btn-ghost"
                                aria-label={`${completedAction ? 'View results' : 'Command Center'} for ${test.name} (${runReference(test)})`}
                                href={scopedDashboardHref(`#/${completedAction ? 'report' : 'command-center'}/${encodeURIComponent(test.id)}`)}
                                onClick={primaryLinkClick(() => (completedAction && onOpenTestArchive ? onOpenTestArchive : onOpenCommandCenter)(test.id), true)}
                              >
                                {completedAction ? 'View results' : 'Command Center'}
                              </a>
                            </td>
                          )}
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        )}

        {testListState.ready && activeDashboardTab === 'releaseTrend' && (
          <section className="dash-section dash-release-trend-analysis">
            {trendDownloadError && <p role="alert">{trendDownloadError}</p>}
            {activeRelease?.id ? (
              <ReleaseTrendPanel
                key={activeApplicationId}
                applicationId={activeApplicationId}
                onOpenAnalysisReport={onOpenAnalysisReport}
                onExportRelease={() => void downloadTrendCsv()}
                releaseId={activeRelease.id}
                getReleaseTrend={api.getReleaseTrend}
                releaseOptions={releases}
                onReleaseChange={setActiveRelease}
                runsById={releaseTestsById}
                reportsById={archiveReports}
                scenarioNames={scenarioNames}
                onOpenRun={onSelectTest}
                onOpenRunArchive={onOpenTestArchive}
              />
            ) : (
              <div className="dash-empty small">
                <span>Select a release to view release trend analysis.</span>
              </div>
            )}
          </section>
        )}
          </div>
        </div>
        </div>
        <ReleaseSnapshotPanel
          open={releasePanelOpen}
          audience={snapshotAudience}
          activeRelease={activeRelease}
          releaseOptions={dashboardReleaseOptions}
          releaseStats={releaseStats}
          dashboardStats={stats}
          latestReleaseRun={latestReleaseRun}
          releaseTrendStats={releaseTrendStats}
          health={healthError ? null : health}
          healthUpdatedAt={healthUpdatedAt}
          statusLabel={statusLabel}
          statusColor={statusColor}
          activeTests={activeTests}
          pendingTests={pendingTests}
          testDataReady={testListState.ready}
          onToggle={() => {
            if (analysisActive) {
              setAnalysisReleasePanelOpen(value => !value)
              return
            }
            setUserReleasePanelOpen(value => {
              const next = !value
              writeStoredString(DASHBOARD_RELEASE_PANEL_OPEN_KEY, String(next))
              return next
            })
          }}
          onReleaseChange={setActiveRelease}
          onLatestResult={navigateToLatestResult}
          onPrimaryActiveRun={navigateToPrimaryActiveRun}
          onPendingRun={navigateToPendingRun}
          onResults={navigateToResults}
          onMonitoring={navigateToMonitoring}
          onNewTest={navigateToNewTest}
        />
      </div>
    </div>
  )
}
