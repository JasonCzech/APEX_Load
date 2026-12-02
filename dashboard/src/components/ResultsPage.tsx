import SeriesChartExport from "./SeriesChartExport"
import { testOutcomeStatus } from '../utils/testStatusUtils'
import BulkActions from './ux/BulkActions'
import FieldHelpTip from './ux/FieldHelpTip'
import RowActions from './ux/RowActions'
import SegmentedControl from './ux/SegmentedControl'
import { lifecycleElapsedSeconds, formatElapsedSeconds } from './runReport/executionPresentation'
import TabList from './ux/TabList'
import WorkspaceCompanionRail from './ux/WorkspaceCompanionRail'
import './ux/WorkspaceDataTable.css'
import { useWorkspaceCompanionRailState, useWorkspaceHelpSelection, type WorkspaceHelpTopicTarget } from './ux/workspaceCompanionRailState'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import { confirmAction } from './ux/confirmAction'
import { handleTabKey } from './tabKeyboard'
import ResultsDetailsPanel from './ResultsDetailsPanel'
import ImportRunDatasetModal from './ImportRunDatasetModal'
import { exportRunDatasetZip } from '../utils/datasetExport'
import { formatImportProvenanceSummary } from '../utils/importProvenance'
import { getResultsHelpTopic } from './resultsHelpCatalog'
import { formatBaselinePin, formatShortRunId, resultSourceStatusTone, type ResultSourceRow } from './resultsModels'
import {
  actorFromFields,
  formatActorSortValue,
  formatActorTooltip,
  formatTableActorId,
} from './objectAttribution'
import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { parseAppViewFromHash, scopeAppViewToWorkspace, viewToLocationHash, workspaceScopeForAppView } from '../appRouting'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { useVirtualizer } from '@tanstack/react-virtual'
import { CartesianGrid, Legend, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'

import { buildComparisonActionCsv, comparisonCsvFilename } from './comparisonCsv'
import { downloadBlob } from '../utils/fileUtils'
import { isCompletedTestStatus, resolveTestStatus } from '../utils/testStatusUtils'
import { Application, ExternalResultImport, IntervalSummaryRecord, Release, RunArchiveActionStats, RunArchiveReport, TestSummary } from '../types'
import { useApi } from '../hooks/useApi'
import { useDatasetApi } from '../hooks/api/useDatasetApi'
import { getErrorMessage } from '../utils/errorUtils'
import BrowserBreakdownChart from './BrowserBreakdownChart'
import DesktopApiResourceLink from './DesktopApiResourceLink'
import { SortHeader } from './SortHeader'
import SelectAllCheckbox from './SelectAllCheckbox'
import {
  BrowserBreakdown,
  BrowserBreakdownDatum,
  browserMetricRecord,
  buildBrowserBreakdownData,
  finiteBrowserMetric,
  formatBrowserSampleCount,
  buildComparisonBrowserBreakdownData,
  buildComparisonBrowserBreakdownSeries,
  formatBrowserEngineLabel,
  formatDevicePlatformLabel,
  getBrowserBreakdownChartCopy,
  getBrowserBreakdownSegmentLabel,
  getBrowserBreakdownTitle,
} from './browserBreakdownModel'
import { formatBrowserRuntimeSummary } from './browserRuntimeSummary'
import { runtimeBrowserSettings } from './runtimeSettingsModel'
import { chartTooltipContentStyle, chartTooltipLabelStyle } from './chartTooltipTheme'
import {
  COMPARISON_CHART_METRICS,
  buildComparisonSummarySeries,
  comparisonChartMetricValue,
  comparisonChartYAxisLabel,
  comparisonRunColor,
  comparisonSummaryDataKey,
  comparisonTableSlaMissPct,
  formatComparisonChartValue,
  getComparisonChartMetricConfig,
  type ComparisonChartMetric,
} from './resultsComparisonChartModel'
import StatusBadge from './StatusBadge'
import LibraryFederationControls from './LibraryFederationControls'
import ReferenceKeyBadge from './ReferenceKeyBadge'
import { useLibraryFederation } from './useLibraryFederation'
import { useSharedTestList } from '../hooks/useSharedTestList'
import type { NavPage } from './Sidebar'
import type { LibraryCatalogItem } from '../types/library'
import { requestSettingsFocus } from './settingsSectionLayout'
import { loadAllExternalResultImports } from './externalResultImportPagination'
import { loadResultTestTail } from './resultTestPagination'
import { parseDurationToSeconds } from '../utils/timeUtils'
import { ARCHIVE_CHART_MAX_SAMPLES } from './archiveHistorySampling'
import { boundedAllSettled } from '../utils/boundedAllSettled'
import { formatFixed } from '../utils/numberFormat'
import LoadingState from './ux/LoadingState'
import EmptyState from './ux/EmptyState'
import { formatRunClock } from '../utils/timeUtils'
import {
  MISSING_VALUE,
  populationLabels,
  reportPopulationActions,
  reportPopulationOverview,
  type MetricPopulation,
} from './runReport/reportPresentation'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'

interface Props {
  testStatuses: Record<string, string>
  onSelectTest: (id: string) => void
  onOpenCommandCenter?: (id: string) => void
  onOpenTestArchive?: (id: string) => void
  onOpenReport?: (id: string) => void
  onOpenBaselineComparison?: (id: string, baselineIds?: string[]) => void
  onEditScript?: (scriptId: string, projectId?: string, returnTo?: string) => void
  onOpenScenario?: (scenarioId: string, projectId?: string, returnTo?: string) => void
  onNavigate?: (page: NavPage) => void
  query?: string
  onQueryChange?: (query: string) => void
  currentHash?: string
  activeApplication?: Application | null
  activeRelease?: Release | null
  activeProjectName?: string
  canManageTests?: boolean
  canManageProjects?: boolean
  canManageSystem?: boolean
  canOpenAdminSettingsPage?: boolean
}

type SortField = 'source' | 'name' | 'status' | 'total_vusers' | 'groups' | 'created_by' | 'started' | 'duration' | 'archive'
type StatusFilter = 'all' | 'complete' | 'stopped' | 'failed' | 'aborted'
type ArchiveFilter = 'all' | 'ready' | 'pending'
type BaselineFilter = 'all' | 'pinned'
type ResultsWorkspaceView = 'history' | 'compare'
type ComparisonBreakdown = BrowserBreakdown
const MAX_COMPARISON_RUNS = 10
const MAX_BASELINE_HANDOFF_IDS = 5
const DEFAULT_COMPARISON_ROWS = 10
const ALL_COMPARISON_ACTIONS = 'all'
const EMPTY_EXTERNAL_IMPORTS: ExternalResultImport[] = []
const ACTIVE_LIVE_RUN_STATUSES = new Set(['RUNNING', 'INITIALIZING', 'PAUSED', 'STOPPING'])
const VALID_SORT_FIELDS: readonly SortField[] = ['source', 'name', 'status', 'total_vusers', 'groups', 'created_by', 'started', 'duration', 'archive']
const VALID_STATUS_FILTERS: readonly StatusFilter[] = ['all', 'complete', 'stopped', 'failed', 'aborted']
const VALID_ARCHIVE_FILTERS: readonly ArchiveFilter[] = ['all', 'ready', 'pending']
const VALID_BASELINE_FILTERS: readonly BaselineFilter[] = ['all', 'pinned']
const COMPARISON_BREAKDOWN_OPTIONS: ReadonlyArray<{ value: ComparisonBreakdown; label: string }> = [
  { value: 'overall', label: 'Overall' },
  { value: 'platform', label: 'Platform' },
  { value: 'engine', label: 'Engine' },
  { value: 'device', label: 'Device' },
]

function parseResultsQueryState(rawQuery: string | undefined, defaultReleaseFilter: string) {
  const params = new URLSearchParams(rawQuery || '')
  const status = params.get('status')
  const archive = params.get('archive')
  const baseline = params.get('baseline')
  const source = params.get('source')
  const view = params.get('view')
  const sort = params.get('sort')
  const dir = params.get('dir')
  const compare = (params.get('compare') || '').split(',').map(id => id.trim()).filter(Boolean).slice(0, MAX_COMPARISON_RUNS)
  const hasExplicitReleaseFilter = params.has('releaseFilter')
  return {
    search: params.get('q') || '',
    fromDate: params.get('from') || '',
    toDate: params.get('to') || '',
    releaseFilter: params.get('releaseFilter') || defaultReleaseFilter,
    hasExplicitReleaseFilter,
    statusFilter: (VALID_STATUS_FILTERS.includes(status as StatusFilter) ? status : 'all') as StatusFilter,
    archiveFilter: (VALID_ARCHIVE_FILTERS.includes(archive as ArchiveFilter) ? archive : 'all') as ArchiveFilter,
    baselineFilter: (VALID_BASELINE_FILTERS.includes(baseline as BaselineFilter) ? baseline : 'all') as BaselineFilter,
    sourceFilter: (source === 'all' || source === 'local' || source === 'host' ? source : 'all') as 'all' | 'local' | 'host',
    resultsView: (compare.length >= 2 && view !== 'history' ? 'compare' : 'history') as ResultsWorkspaceView,
    sortField: (VALID_SORT_FIELDS.includes(sort as SortField) ? sort : 'started') as SortField,
    sortDirection: (dir === 'asc' || dir === 'desc' ? dir : 'desc') as 'asc' | 'desc',
    inspectedRowKey: params.get('inspect') || null,
    comparisonTestIds: compare.length >= 2 ? compare : [],
  }
}

function formatDate(value?: string) {
  return formatDisplayDateTime(value, { fallback: 'Never' })
}

function runStartedAt(test: TestSummary) {
  return new Date(test.start_time || test.created_at || 0).getTime()
}

function sortTestsByStartAscending(tests: TestSummary[]) {
  return [...tests].sort((left, right) => {
    const startedDelta = runStartedAt(left) - runStartedAt(right)
    if (startedDelta !== 0) return startedDelta
    return left.id.localeCompare(right.id)
  })
}

function rowStartedAt(row: ResultSourceRow) {
  return new Date(row.startedAt || 0).getTime()
}

function catalogItemForTest(test: TestSummary): LibraryCatalogItem {
  return {
    kind: 'result',
    id: test.id,
    name: test.name,
    project_id: test.project_id,
    application_id: test.application_id,
    release_id: test.release_id,
    status: testOutcomeStatus(test.status, Boolean(test.stopped_by_subject)),
    execution_run_date: test.start_time || test.started_at || test.created_at,
    updated_at: test.ended_at || test.created_at,
    has_archive: Boolean(test.archive),
  }
}

function resultReleaseValue(row: ResultSourceRow, localReleaseByRemoteId?: Map<string, string>) {
  if (row.source === 'Remote' && row.releaseId) {
    return localReleaseByRemoteId?.get(row.releaseId) || '__unmapped__'
  }
  if (row.releaseId) return row.releaseId
  if (row.releaseName && row.applicationId) {
    return `application:${row.applicationId}:release-name:${normalizedReleaseKey(row.releaseName)}`
  }
  return row.releaseName ? `release-name:${normalizedReleaseKey(row.releaseName)}` : '__unassigned__'
}

function resultReleaseLabel(row: ResultSourceRow) {
  return row.releaseName || row.releaseId || 'Unassigned'
}

function normalizedReleaseKey(value?: string) {
  return (value || '').trim().toLowerCase()
}

function rowMatchesActiveApplication(row: ResultSourceRow, activeRelease?: Release | null, activeApplication?: Application | null, mappedRemoteApplicationId?: string) {
  const activeApplicationId = activeRelease?.application_id || activeApplication?.id
  // Local results came from the already application-scoped list API (and are
  // release-scoped there while the active release filter is selected);
  // older local summaries may omit application_id without becoming ambiguous.
  if (row.source === 'Local') {
    if (row.externalImport) {
      return Boolean(activeApplicationId && row.applicationId === activeApplicationId)
    }
    return !row.applicationId || Boolean(activeApplicationId && row.applicationId === activeApplicationId)
  }
  // Remote UUIDs live in a separate namespace. Only an administrator-saved
  // mapping may correlate them; matching by mutable/non-unique display names
  // would admit results from the wrong application.
  return Boolean(mappedRemoteApplicationId && row.applicationId === mappedRemoteApplicationId)
}

function rowMatchesReleaseFilter(
  row: ResultSourceRow,
  releaseFilter: string,
  activeRelease?: Release | null,
  activeApplication?: Application | null,
  mappedRemoteApplicationId?: string,
  mappedRemoteReleaseId?: string,
  localReleaseByRemoteId?: Map<string, string>,
) {
  if (releaseFilter === 'all') return true
  if (releaseFilter === activeRelease?.id) {
    const releaseMatches = row.source === 'Remote'
      ? Boolean(mappedRemoteReleaseId && row.releaseId === mappedRemoteReleaseId)
      : row.releaseId === activeRelease.id
    return releaseMatches && rowMatchesActiveApplication(row, activeRelease, activeApplication, mappedRemoteApplicationId)
  }
  return resultReleaseValue(row, localReleaseByRemoteId) === releaseFilter
}

function externalResultStatus(result: ExternalResultImport) {
  const status = result.summary?.status
  return typeof status === 'string' && status.trim() ? status : 'imported'
}

function externalResultNumber(result: ExternalResultImport, key: string) {
  const value = result.summary?.[key]
  return typeof value === 'number' && Number.isFinite(value) ? value : undefined
}

function formatBrowserMetric(value: unknown, suffix = '', digits = 1) {
  const observed = finiteBrowserMetric(value)
  return observed === undefined ? MISSING_VALUE : `${formatFixed(observed, digits)}${suffix}`
}

function hasBrowserOverview(report?: RunArchiveReport) {
  return report?.overview.browser !== undefined
}

function browserBreakdownSource(report?: RunArchiveReport) {
  return { summary: report?.overview.browser, devices: report?.browser_by_device, platforms: report?.browser_by_platform, engines: report?.browser_by_engine }
}

// Cards and charts use the same admitted measurements and exact cohort keys.
// Direct metadata is independently shape-checked; derived rows cannot claim a
// population count or engine identity that the shared projection does not carry.
function getBrowserCardEntries(breakdown: Exclude<BrowserBreakdown, 'overall'>, report?: RunArchiveReport) {
  const source = browserBreakdownSource(report)
  const direct = Object.entries(breakdown === 'device' ? source.devices ?? {} : breakdown === 'platform' ? source.platforms ?? {} : source.engines ?? {})
  const rawByCohort = new Map(direct.map(([identity, value]) => [JSON.stringify([breakdown, identity]), value]))
  const derived = breakdown !== 'device' && direct.length === 0
  return buildBrowserBreakdownData(breakdown, source).map(row => {
    const metrics = browserMetricRecord(rawByCohort.get(row.cohortKey!))
    return { row, metrics, derived, malformed: !derived && !metrics }
  })
}

function BrowserComparisonBreakdownCards({ breakdown, report }: { breakdown: Exclude<BrowserBreakdown, 'overall'>; report?: RunArchiveReport }) {
  const entries = getBrowserCardEntries(breakdown, report)
  if (entries.length === 0) return null
  return (
    <>
      <span className="results-compare-label">{breakdown === 'platform' ? 'Platform rollup' : breakdown === 'engine' ? 'Engine rollup' : 'Devices'}</span>
      <div className="browser-device-grid archive-browser-device-grid">
        {entries.map(({ row, metrics, derived, malformed }) => (
          <div key={row.cohortKey} data-cohort-key={row.cohortKey} className="browser-device-card">
            <div className="browser-device-header">
              <span className="browser-device-name">{row.segment}</span>
              <span className="browser-device-tier">{breakdown === 'device'
                ? `${formatDevicePlatformLabel(metrics?.device_platform)} · ${formatBrowserEngineLabel(metrics?.browser_engine)} · ${typeof metrics?.device_tier === 'string' && metrics.device_tier ? metrics.device_tier : 'unknown'} tier`
                : derived ? 'Device-summary cohort · Sample count unavailable'
                  : `${breakdown === 'platform' ? `${formatBrowserEngineLabel(metrics?.browser_engine)} · ` : ''}${formatBrowserSampleCount(metrics?.samples)}`}</span>
            </div>
            {malformed && <p className="browser-ux-qualification">Malformed summary: expected an object. Measurements unavailable.</p>}
            {derived && (row.lcp === undefined || row.inp === undefined || row.cls === undefined) && <p className="browser-ux-qualification">Cohort measurements unavailable: identity, population, or required fields were not captured or are invalid. Unavailable members are retained.</p>}
            <div className="browser-device-stats">
              <span>LCP {formatBrowserMetric(row.lcp, ' ms')}</span>
              <span>CLS {formatBrowserMetric(row.cls, '', 3)}</span>
              <span>INP {formatBrowserMetric(row.inp, ' ms')}</span>
            </div>
          </div>
        ))}
      </div>
    </>
  )
}

function resolveStatus(test: TestSummary, testStatuses: Record<string, string>) {
  return resolveTestStatus(test, testStatuses)
}

function isCompletedStatus(status?: string) {
  return isCompletedTestStatus(status)
}

function formatComparisonRunLabel(test: TestSummary) {
  const name = test.name || 'Unnamed run'
  return `${name} (${test.ref_key || formatShortRunId(test.id)})`
}

function comparisonFilenameToken(value: string) {
  return value.trim().replace(/[^A-Za-z0-9_-]+/g, '_').replace(/^_+|_+$/g, '') || 'transaction'
}


function comparisonActionsForReport(report: RunArchiveReport | null | undefined, population: MetricPopulation): Record<string, RunArchiveActionStats> {
  if (!report) return {}
  return report.metric_populations ? reportPopulationActions(report, population) : (report.by_action || {})
}

function comparisonOverviewForReport(report: RunArchiveReport | null | undefined, population: MetricPopulation) {
  if (!report) return undefined
  return report.metric_populations ? reportPopulationOverview(report, population) : report.overview
}

function peakComparisonSummaryMetric(summaries: IntervalSummaryRecord[], metric: ComparisonChartMetric) {
  const values = summaries
    .map(summary => comparisonChartMetricValue(summary, metric))
    .filter((value): value is number => typeof value === 'number' && Number.isFinite(value))
  if (values.length === 0) return undefined
  return Math.max(...values)
}

function buildBaselineComparisonHandoff(
  runs: TestSummary[],
  preferredBaselineId = '',
): { candidate: TestSummary; baselineIds: string[] } | null {
  if (runs.length < 2) return null
  const chronological = sortTestsByStartAscending(runs)
  const baselineId = preferredBaselineId && chronological.some(run => run.id === preferredBaselineId)
    ? preferredBaselineId
    : chronological[0].id
  const nonBaselineRuns = chronological.filter(run => run.id !== baselineId)
  const candidate = nonBaselineRuns[nonBaselineRuns.length - 1]
  if (!candidate) return null
  const otherBaselineIds = chronological
    .filter(run => run.id !== candidate.id && run.id !== baselineId)
    .map(run => run.id)
  return {
    candidate,
    baselineIds: [baselineId, ...otherBaselineIds].slice(0, MAX_BASELINE_HANDOFF_IDS),
  }
}

function comparisonTableMetricLabel(metric: ComparisonChartMetric) {
  switch (metric) {
    case 'art':
      return 'Avg ART (ms)'
    case 'p50':
      return 'P50 (ms)'
    case 'p90':
      return 'P90 (ms)'
    case 'p95':
      return 'P95 (ms)'
    case 'p99':
      return 'P99 (ms)'
    case 'tps':
      return 'Peak TPS (/s)'
    case 'errors':
      return 'Error rate (%)'
    case 'sla_misses':
      return 'SLA misses (%)'
  }
}

function comparisonTableMetricValue(
  stats: RunArchiveActionStats | undefined,
  summaries: IntervalSummaryRecord[],
  metric: ComparisonChartMetric,
  actionFiltered: boolean,
  report?: RunArchiveReport,
  actionName?: string,
) {
  if (!stats || stats.transactions === 0) return undefined
  switch (metric) {
    case 'art':
      return finiteComparisonValue(stats?.avg_response_ms)
    case 'p50':
      return finiteComparisonValue(stats?.p50_ms)
    case 'p90':
      return finiteComparisonValue(stats?.p90_ms)
    case 'p95':
      return finiteComparisonValue(stats?.p95_ms)
    case 'p99':
      return finiteComparisonValue(stats?.p99_ms)
    case 'errors':
      return finiteComparisonValue(stats?.error_pct)
    case 'sla_misses':
      return actionName ? comparisonTableSlaMissPct(report, summaries, actionName, actionFiltered) : undefined
    case 'tps':
      return finiteComparisonValue(stats?.peak_tps) ?? (actionFiltered ? peakComparisonSummaryMetric(summaries, metric) : undefined)
    default:
      return undefined
  }
}

function finiteComparisonValue(value: number | undefined) {
  return typeof value === 'number' && Number.isFinite(value) ? value : undefined
}

function formatComparisonTableMetricValue(value: number | undefined, metric: ComparisonChartMetric) {
  if (value === undefined) return MISSING_VALUE
  return formatComparisonChartValue(value, getComparisonChartMetricConfig(metric).valueFormat)
}

function formatComparisonTableDelta(delta: number | undefined, metric: ComparisonChartMetric) {
  if (delta === undefined) return MISSING_VALUE
  const formatted = formatComparisonChartValue(Math.abs(delta), getComparisonChartMetricConfig(metric).valueFormat)
  return `${delta >= 0 ? '+' : '-'}${formatted}`
}

function comparisonTableDeltaClass(delta: number | undefined, metric: ComparisonChartMetric) {
  if (delta === undefined || delta === 0) return 'cell-muted'
  if (metric === 'tps') return delta > 0 ? 'text-success' : 'text-danger'
  return delta > 0 ? 'text-danger' : 'text-success'
}

function ResultsPage({
  testStatuses,
  onSelectTest,
  onOpenCommandCenter,
  onOpenTestArchive,
  onOpenReport,
  onOpenBaselineComparison,
  onEditScript,
  onOpenScenario,
  onNavigate,
  query,
  onQueryChange,
  currentHash,
  activeApplication,
  activeRelease,
  activeProjectName,
  canManageTests = true,
  canManageProjects = false,
  canManageSystem = false,
  canOpenAdminSettingsPage = false,
}: Props) {
  const api = useApi()
  const datasetApi = useDatasetApi()
  const defaultReleaseFilter = activeRelease?.id || 'all'
  const initialQueryState = useRef(parseResultsQueryState(query, defaultReleaseFilter)).current
  const resultsRailState = useWorkspaceCompanionRailState('apexload.results')
  const [selectedHelpTarget, setSelectedHelpTarget] = useState<WorkspaceHelpTopicTarget | null>(null)
  const { callbackRef: helpSelectionCallbackRef } = useWorkspaceHelpSelection(setSelectedHelpTarget)
  const [inspectedRowKey, setInspectedRowKey] = useState<string | null>(initialQueryState.inspectedRowKey)
  const openResultReport = useCallback((id: string) => {
    ;(onOpenReport ?? onOpenTestArchive ?? onSelectTest)(id)
  }, [onOpenReport, onOpenTestArchive, onSelectTest])
  const [releaseFilterOverride, setReleaseFilterOverride] = useState<string | null>(
    initialQueryState.hasExplicitReleaseFilter ? initialQueryState.releaseFilter : null,
  )
  const releaseFilter = releaseFilterOverride ?? defaultReleaseFilter
  const setReleaseFilter = useCallback((nextValue: string) => {
    setReleaseFilterOverride(nextValue === (activeRelease?.id || 'all') ? null : nextValue)
  }, [activeRelease?.id])
  const testListParams = useMemo(() => activeApplication?.id ? {
    project_id: activeApplication.project_id,
    application_id: activeApplication.id,
    ...(activeRelease?.id && releaseFilter === activeRelease.id ? { release_id: activeRelease.id } : {}),
    summary: true,
    limit: 1000,
    offset: 0,
  } : null, [activeApplication?.id, activeApplication?.project_id, activeRelease?.id, releaseFilter])
  const listResultPage = useCallback(
    (params: Parameters<typeof api.listTests>[0]) => api.listTests(params),
    [api],
  )
  const {
    tests: firstResultPage,
    total: resultListTotal,
    error: listError,
    loading: resultsLoading,
    refreshing: resultsRefreshing,
    updatedAt: resultListUpdatedAt,
    refresh,
  } = useSharedTestList(testListParams, { loader: listResultPage, pollIntervalMs: 10000 })
  const resultCatalogScopeKey = useMemo(() => JSON.stringify(testListParams || {}), [testListParams])
  const resultCatalogScopeKeyRef = useRef(resultCatalogScopeKey)
  resultCatalogScopeKeyRef.current = resultCatalogScopeKey
  const [resultCatalog, setResultCatalog] = useState<{
    scopeKey: string
    tests: TestSummary[]
    total: number
  }>({ scopeKey: '', tests: [], total: 0 })
  const resultCatalogRef = useRef(resultCatalog)
  const resultTailGenerationRef = useRef(0)
  const resultTailScopeRef = useRef('')
  const [resultTailLoading, setResultTailLoading] = useState(false)
  const [resultTailError, setResultTailError] = useState('')
  const commitResultCatalog = useCallback((next: typeof resultCatalog) => {
    resultCatalogRef.current = next
    setResultCatalog(next)
  }, [])
  const invalidateResultTailAfterDelete = useCallback((deletedIDs: string[]) => {
    if (deletedIDs.length === 0) return
    resultTailGenerationRef.current += 1
    resultTailScopeRef.current = ''
    setResultTailLoading(false)
    setResultTailError('')

    // The delete response is authoritative. Remove committed rows from the
    // local catalog immediately and fence every older tail page so a response
    // that was already in flight cannot merge a deleted result back in.
    const deleted = new Set(deletedIDs)
    const current = resultCatalogRef.current
    const remaining = current.tests.filter(test => !deleted.has(test.id))
    commitResultCatalog({
      ...current,
      tests: remaining,
      total: Math.max(remaining.length, current.total - (current.tests.length - remaining.length)),
    })
  }, [commitResultCatalog])

  useEffect(() => {
    resultTailGenerationRef.current += 1
    resultTailScopeRef.current = ''
    commitResultCatalog({ scopeKey: resultCatalogScopeKey, tests: [], total: 0 })
    setResultTailLoading(false)
    setResultTailError('')
  }, [commitResultCatalog, resultCatalogScopeKey])

  useEffect(() => {
    if (!testListParams || resultListUpdatedAt === null) return
    const current = resultCatalogRef.current
    const shouldReset = current.scopeKey !== resultCatalogScopeKey || resultListTotal < current.total
    const testsByID = new Map<string, TestSummary>()
    if (!shouldReset) current.tests.forEach(test => testsByID.set(test.id, test))
    firstResultPage.forEach(test => testsByID.set(test.id, test))
    if (testsByID.size > resultListTotal) {
      testsByID.clear()
      firstResultPage.forEach(test => testsByID.set(test.id, test))
    }
    const next = {
      scopeKey: resultCatalogScopeKey,
      tests: Array.from(testsByID.values()),
      total: resultListTotal,
    }
    commitResultCatalog(next)
    if (next.tests.length >= resultListTotal || resultTailScopeRef.current === resultCatalogScopeKey) {
      if (next.tests.length >= resultListTotal) {
        setResultTailLoading(false)
        setResultTailError('')
      }
      return
    }

    const requestGeneration = ++resultTailGenerationRef.current
    resultTailScopeRef.current = resultCatalogScopeKey
    setResultTailLoading(true)
    setResultTailError('')
    void loadResultTestTail(listResultPage, testListParams, {
      startOffset: firstResultPage.length,
      total: resultListTotal,
      onPage: (pageTests, nextTotal) => {
        if (
          requestGeneration !== resultTailGenerationRef.current
          || resultTailScopeRef.current !== resultCatalogScopeKey
        ) return
        const latest = resultCatalogRef.current
        const merged = new Map(latest.tests.map(test => [test.id, test]))
        pageTests.forEach(test => {
          if (!merged.has(test.id)) merged.set(test.id, test)
        })
        commitResultCatalog({
          scopeKey: resultCatalogScopeKey,
          tests: Array.from(merged.values()),
          total: nextTotal,
        })
      },
    }).catch(error => {
      if (
        requestGeneration === resultTailGenerationRef.current
        && resultTailScopeRef.current === resultCatalogScopeKey
      ) setResultTailError(getErrorMessage(error, 'Unable to load older results'))
    }).finally(() => {
      if (
        requestGeneration === resultTailGenerationRef.current
        && resultTailScopeRef.current === resultCatalogScopeKey
      ) {
        resultTailScopeRef.current = ''
        setResultTailLoading(false)
      }
    })
  }, [commitResultCatalog, firstResultPage, listResultPage, resultCatalogScopeKey, resultListTotal, resultListUpdatedAt, testListParams])

  const tests = resultCatalog.scopeKey === resultCatalogScopeKey ? resultCatalog.tests : firstResultPage
  const resultsTruncated = tests.length < resultListTotal
  const externalImportsScopeKey = `${activeApplication?.project_id || activeRelease?.project_id || ''}\u0000${activeApplication?.id || ''}\u0000${releaseFilter}`
  const externalImportsScopeKeyRef = useRef(externalImportsScopeKey)
  externalImportsScopeKeyRef.current = externalImportsScopeKey
  const externalImportsGenerationRef = useRef(0)
  const externalImportsMountedRef = useRef(true)
  const [externalImportsState, setExternalImportsState] = useState<{
    scopeKey: string
    imports: ExternalResultImport[]
    error: string
  }>({ scopeKey: '', imports: [], error: '' })
  const [externalImportsLoadingScopeKey, setExternalImportsLoadingScopeKey] = useState('')
  const externalImports = externalImportsState.scopeKey === externalImportsScopeKey ? externalImportsState.imports : EMPTY_EXTERNAL_IMPORTS
  const externalImportsError = externalImportsState.scopeKey === externalImportsScopeKey ? externalImportsState.error : ''
  const externalImportsLoading = externalImportsLoadingScopeKey === externalImportsScopeKey
  const refreshExternalImports = useCallback(async () => {
    const requestScopeKey = externalImportsScopeKey
    const requestGeneration = ++externalImportsGenerationRef.current
    if (!activeApplication?.id) {
      setExternalImportsState({ scopeKey: requestScopeKey, imports: [], error: '' })
      setExternalImportsLoadingScopeKey('')
      return
    }
    setExternalImportsLoadingScopeKey(requestScopeKey)
    const requestIsCurrent = () => externalImportsMountedRef.current
      && requestGeneration === externalImportsGenerationRef.current
      && externalImportsScopeKeyRef.current === requestScopeKey
    try {
      const imports = await loadAllExternalResultImports(params => api.listExternalResultImports(params), {
        project_id: activeApplication.project_id || activeRelease?.project_id,
        application_id: activeApplication.id,
        ...(activeRelease?.id && releaseFilter === activeRelease.id ? { release_id: activeRelease.id } : {}),
      }, {
        isCurrent: requestIsCurrent,
      })
      if (imports === null || !requestIsCurrent()) return
      setExternalImportsState({ scopeKey: requestScopeKey, imports, error: '' })
    } catch (error) {
      if (!requestIsCurrent()) return
      setExternalImportsState({ scopeKey: requestScopeKey, imports: [], error: getErrorMessage(error, 'Unable to load imported results') })
    } finally {
      if (requestIsCurrent()) {
        setExternalImportsLoadingScopeKey(current => current === requestScopeKey ? '' : current)
      }
    }
  }, [activeApplication?.id, activeApplication?.project_id, activeRelease?.id, activeRelease?.project_id, api, externalImportsScopeKey, releaseFilter])

  useEffect(() => {
    externalImportsMountedRef.current = true
    return () => {
      externalImportsMountedRef.current = false
      externalImportsGenerationRef.current += 1
    }
  }, [])

  useEffect(() => {
    void refreshExternalImports()
  }, [refreshExternalImports])

  const refreshLocalResults = useCallback(async () => {
    await Promise.all([refresh(), refreshExternalImports()])
  }, [refresh, refreshExternalImports])
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set())
  const [deletedResultIds, setDeletedResultIds] = useState<Set<string>>(new Set())
  const [deletingResultIds, setDeletingResultIds] = useState<Set<string>>(new Set())
  const deletingResultIdsRef = useRef<Set<string>>(new Set())
  const [comparisonTestIds, setComparisonTestIds] = useState<string[]>(initialQueryState.comparisonTestIds)
  const [comparisonTestSnapshots, setComparisonTestSnapshots] = useState<TestSummary[]>([])
  const [comparisonReports, setComparisonReports] = useState<Record<string, RunArchiveReport>>({})
  const [comparisonSummaries, setComparisonSummaries] = useState<Record<string, IntervalSummaryRecord[]>>({})
  const [comparisonLoading, setComparisonLoading] = useState(false)
  const [comparisonError, setComparisonError] = useState('')
  const [comparisonBreakdown, setComparisonBreakdown] = useState<ComparisonBreakdown>('device')
  const [comparisonChartMetric, setComparisonChartMetric] = useState<ComparisonChartMetric>('tps')
  const [comparisonActionFilter, setComparisonActionFilter] = useState(ALL_COMPARISON_ACTIONS)
  const [comparePopulationChoice, setComparePopulationChoice] = useState<MetricPopulation | null>(null)
  const [showAllComparisonRows, setShowAllComparisonRows] = useState(false)
  const [operationError, setError] = useState('')
  const [showImportDatasetModal, setShowImportDatasetModal] = useState(false)
  const [exportingDatasetId, setExportingDatasetId] = useState('')
  // Completion of a delete, announced in the page's status line.
  const [deleteNotice, setDeleteNotice] = useState('')
  // A delete confirmation belongs to the catalog it happened in.
  useEffect(() => { setDeleteNotice('') }, [resultCatalogScopeKey])
  const [sortField, setSortField] = useState<SortField>(initialQueryState.sortField)
  const [sortDirection, setSortDirection] = useState<'asc' | 'desc'>(initialQueryState.sortDirection)
  const [search, setSearch] = useState(initialQueryState.search)
  const [fromDate, setFromDate] = useState(initialQueryState.fromDate)
  const [toDate, setToDate] = useState(initialQueryState.toDate)
  const [statusFilter, setStatusFilter] = useState<StatusFilter>(initialQueryState.statusFilter)
  const [archiveFilter, setArchiveFilter] = useState<ArchiveFilter>(initialQueryState.archiveFilter)
  const [baselineFilter, setBaselineFilter] = useState<BaselineFilter>(initialQueryState.baselineFilter)
  const [resultsView, setResultsView] = useState<ResultsWorkspaceView>(initialQueryState.resultsView)
  // A failed list load is not an empty library: report it, with a Retry.
  const resultsLoadFailed = Boolean(listError) && firstResultPage.length === 0
  const error = operationError || listError || resultTailError || externalImportsError
  // Older local pages stream in behind the first page. Keep the usable first
  // page visible while that background work continues.
  const resultsSourcesLoading = resultsLoading || externalImportsLoading
  const allowConfigureRemotes = Boolean(
    onNavigate && (canOpenAdminSettingsPage || canManageSystem || canManageProjects),
  )
  const openRemoteSettings = useCallback(() => {
    if (!allowConfigureRemotes) return
    requestSettingsFocus('integrations')
    onNavigate?.('settings')
  }, [allowConfigureRemotes, onNavigate])

  const libraryProjectId = activeRelease?.project_id || activeApplication?.project_id
  const federation = useLibraryFederation({
    kind: 'result',
    projectId: libraryProjectId,
    applicationId: activeApplication?.id,
    releaseId: activeRelease?.id,
    onRefreshLocal: refreshLocalResults,
  })
  const {
    sourceFilter,
    setSourceFilter,
    localItems,
    remoteItems,
    actionBlockedReason,
    transferBlockReasonForItem,
    pullRemoteItem,
    pushLocalItem,
    compareItems,
    hostItemForLocal,
    syncStatusForLocal,
    remoteItemHref,
    selectedRemote,
  } = federation

  const hydratedSourceRef = useRef(false)
  useEffect(() => {
    if (hydratedSourceRef.current) return
    hydratedSourceRef.current = true
    if (initialQueryState.sourceFilter !== 'all') {
      setSourceFilter(initialQueryState.sourceFilter)
    }
  }, [initialQueryState.sourceFilter, setSourceFilter])

  const lastHandledExternalQueryRef = useRef(query || '')
  useEffect(() => {
    const incoming = query || ''
    if (incoming === lastHandledExternalQueryRef.current) return
    lastHandledExternalQueryRef.current = incoming
    const parsed = parseResultsQueryState(incoming, activeRelease?.id || 'all')
    setSearch(parsed.search)
    setFromDate(parsed.fromDate)
    setToDate(parsed.toDate)
    setReleaseFilterOverride(parsed.hasExplicitReleaseFilter ? parsed.releaseFilter : null)
    setStatusFilter(parsed.statusFilter)
    setArchiveFilter(parsed.archiveFilter)
    setBaselineFilter(parsed.baselineFilter)
    setSourceFilter(parsed.sourceFilter)
    setSortField(parsed.sortField)
    setSortDirection(parsed.sortDirection)
    setInspectedRowKey(parsed.inspectedRowKey)
    if (parsed.comparisonTestIds.length >= 2) {
      setComparisonTestIds(parsed.comparisonTestIds)
      setResultsView(parsed.resultsView)
    } else if (!incoming.includes('compare=')) {
      setComparisonTestIds([])
      setComparisonTestSnapshots([])
      setResultsView('history')
    }
  }, [activeRelease?.id, query, setSourceFilter])

  const currentSerializedQuery = useMemo(() => {
    const params = new URLSearchParams()
    if (search.trim()) params.set('q', search.trim())
    if (fromDate) params.set('from', fromDate)
    if (toDate) params.set('to', toDate)
    const explicitAllRelease = new URLSearchParams(query || '').get('releaseFilter') === 'all'
    if (releaseFilter !== (activeRelease?.id || 'all') || (releaseFilter === 'all' && explicitAllRelease)) {
      params.set('releaseFilter', releaseFilter)
    }
    if (statusFilter !== 'all') params.set('status', statusFilter)
    if (archiveFilter !== 'all') params.set('archive', archiveFilter)
    if (baselineFilter !== 'all') params.set('baseline', baselineFilter)
    if (sourceFilter !== 'all') params.set('source', sourceFilter)
    if (sortField !== 'started') params.set('sort', sortField)
    if (sortDirection !== 'desc') params.set('dir', sortDirection)
    if (inspectedRowKey) params.set('inspect', inspectedRowKey)
    if (comparisonTestIds.length >= 2) {
      params.set('compare', comparisonTestIds.join(','))
      params.set('view', resultsView)
    }
    return params.toString()
  }, [activeRelease?.id, archiveFilter, baselineFilter, comparisonTestIds, fromDate, inspectedRowKey, query, releaseFilter, resultsView, search, sortDirection, sortField, sourceFilter, statusFilter, toDate])

  useEffect(() => {
    if (!onQueryChange) return
    if (currentSerializedQuery === (query || '')) return
    lastHandledExternalQueryRef.current = currentSerializedQuery
    onQueryChange(currentSerializedQuery)
  }, [currentSerializedQuery, onQueryChange, query])
  const mappedRemoteApplicationId = activeApplication?.id
    ? selectedRemote?.application_mappings?.[activeApplication.id]
    : undefined
  const mappedRemoteReleaseId = activeRelease?.id
    ? selectedRemote?.release_mappings?.[activeRelease.id]
    : undefined
  const localReleaseByRemoteId = useMemo(() => {
    const mapped = new Map<string, string>()
    const ambiguous = new Set<string>()
    Object.entries(selectedRemote?.release_mappings || {}).forEach(([localReleaseId, remoteReleaseId]) => {
      const localID = localReleaseId.trim()
      const remoteID = remoteReleaseId.trim()
      if (!localID || !remoteID || ambiguous.has(remoteID)) return
      const existing = mapped.get(remoteID)
      if (existing && existing !== localID) {
        mapped.delete(remoteID)
        ambiguous.add(remoteID)
        return
      }
      mapped.set(remoteID, localID)
    })
    return mapped
  }, [selectedRemote?.release_mappings])

  const latestQueryRef = useRef(query)
  latestQueryRef.current = query
  const prevScopeRef = useRef({ applicationId: activeApplication?.id, releaseId: activeRelease?.id })
  useEffect(() => {
    const prev = prevScopeRef.current
    if (prev.applicationId === activeApplication?.id && prev.releaseId === activeRelease?.id) return
    prevScopeRef.current = { applicationId: activeApplication?.id, releaseId: activeRelease?.id }
    const switchingResolvedScope =
      (prev.applicationId !== undefined && prev.applicationId !== activeApplication?.id) ||
      (prev.releaseId !== undefined && prev.releaseId !== activeRelease?.id)
    if (switchingResolvedScope) {
      setSelectedIds(new Set())
      setInspectedRowKey(null)
      setDeletedResultIds(new Set())
      setDeletingResultIds(new Set())
      setComparisonTestIds([])
      setComparisonTestSnapshots([])
      setResultsView('history')
      setComparisonActionFilter(ALL_COMPARISON_ACTIONS)
      setComparePopulationChoice(null)
      setShowAllComparisonRows(false)
      setReleaseFilterOverride(null)
      setBaselineFilter('all')
      setShowImportDatasetModal(false)
      return
    }
    if (!new URLSearchParams(latestQueryRef.current || '').has('releaseFilter')) {
      setReleaseFilterOverride(null)
    }
  }, [activeApplication?.id, activeRelease?.id])

  const completed = useMemo(
    () =>
      tests.filter(test => {
        if (deletedResultIds.has(test.id)) return false
        const status = resolveStatus(test, testStatuses)
        return isCompletedStatus(status)
      }),
    [deletedResultIds, tests, testStatuses],
  )

  const localCatalogById = useMemo(() => {
    const map = new Map<string, LibraryCatalogItem>()
    localItems.forEach(item => {
      if (item.kind === 'result') map.set(item.id, item)
    })
    return map
  }, [localItems])

  const sourceRows = useMemo<ResultSourceRow[]>(() => {
    const rows: ResultSourceRow[] = []

    if (sourceFilter !== 'host') {
      completed.forEach(test => {
        const item = localCatalogById.get(test.id) ?? catalogItemForTest(test)
        rows.push({
          rowKey: `local:${test.id}`,
          source: 'Local',
          syncStatus: syncStatusForLocal(test.id),
          name: test.name,
          status: testOutcomeStatus(resolveStatus(test, testStatuses), Boolean(test.stopped_by_subject)),
          startedAt: test.start_time || test.started_at || test.created_at,
          duration: formatElapsedSeconds(lifecycleElapsedSeconds(test)),
          durationSeconds: lifecycleElapsedSeconds(test),
          applicationId: item.application_id || test.application_id,
          releaseId: test.release_id || item.release_id,
          releaseName: item.release_name || (test.release_id === activeRelease?.id ? activeRelease?.name : undefined),
          hasArchive: Boolean(test.archive),
          archiveCount: test.archive?.transaction_count,
          totalVusers: test.total_vusers,
          groupCount: test.groups?.length || 1,
          createdBySubject: test.created_by_subject || test.activity?.creator?.actor_subject,
          createdByDisplayName: test.created_by_display_name || test.activity?.creator?.actor_display_name,
          startedBySubject: test.started_by_subject,
          startedByDisplayName: test.started_by_display_name,
          test,
          item,
        })
      })
      externalImports.forEach(imported => {
        const item: LibraryCatalogItem = {
          kind: 'result',
          id: imported.id,
          name: imported.name,
          project_id: imported.project_id,
          application_id: imported.application_id,
          release_id: imported.release_id,
          status: externalResultStatus(imported),
          content_hash: imported.content_hash,
          execution_run_date: imported.created_at,
          updated_at: imported.created_at,
          has_archive: imported.has_archive,
        }
        rows.push({
          rowKey: `external:${imported.id}`,
          source: 'Local',
          syncStatus: syncStatusForLocal(imported.id),
          name: imported.name,
          status: externalResultStatus(imported),
          startedAt: imported.created_at,
          applicationId: imported.application_id,
          releaseId: imported.release_id,
          releaseName: imported.release_id === activeRelease?.id ? activeRelease?.name : undefined,
          hasArchive: Boolean(imported.has_archive),
          archiveCount: externalResultNumber(imported, 'transactions'),
          totalVusers: externalResultNumber(imported, 'total_vusers'),
          createdBySubject: imported.activity?.creator?.actor_subject,
          createdByDisplayName: imported.activity?.creator?.actor_display_name,
          externalImport: imported,
          item,
        })
      })
    }

    if (sourceFilter !== 'local') {
      remoteItems
        .filter(item => item.kind === 'result')
        .forEach(item => {
          rows.push({
            rowKey: `remote:${item.remote_item_id || item.id}`,
            source: 'Remote',
            syncStatus: item.sync_status || 'host only',
            name: item.name || item.id,
            status: item.status || 'Unknown',
            startedAt: item.execution_run_date || item.updated_at,
            applicationId: item.application_id,
            releaseId: item.release_id,
            releaseName: item.release_name,
            hasArchive: Boolean(item.has_archive),
            item,
          })
        })
    }

    return rows
  }, [activeRelease?.id, activeRelease?.name, completed, externalImports, localCatalogById, remoteItems, sourceFilter, syncStatusForLocal, testStatuses])
  // With nothing to show, the failure replaces the empty library; with remote
  // rows still listed, it stays in the banner above the table.
  const showResultsLoadErrorCard = resultsLoadFailed && sourceRows.length === 0

  const applicationQualifiedRows = useMemo(
    () => sourceRows.filter(row => (
      rowMatchesActiveApplication(row, activeRelease, activeApplication, mappedRemoteApplicationId)
      && (row.source === 'Local' || Boolean(row.releaseId && localReleaseByRemoteId.has(row.releaseId)))
    )),
    [activeApplication, activeRelease, localReleaseByRemoteId, mappedRemoteApplicationId, sourceRows],
  )

  const releaseOptions = useMemo(() => {
    const options = new Map<string, string>()
    applicationQualifiedRows.forEach(row => {
      options.set(resultReleaseValue(row, localReleaseByRemoteId), resultReleaseLabel(row))
    })
    if (activeRelease?.id) {
      options.set(activeRelease.id, activeRelease.name)
    }
    return Array.from(options.entries())
      .map(([value, label]) => ({ value, label }))
      .sort((left, right) => left.label.localeCompare(right.label))
  }, [activeRelease?.id, activeRelease?.name, applicationQualifiedRows, localReleaseByRemoteId])

  const filteredRows = useMemo(() => {
    const normalizedSearch = search.trim().toLowerCase()
    return applicationQualifiedRows.filter(row => {
      if (!rowMatchesReleaseFilter(row, releaseFilter, activeRelease, activeApplication, mappedRemoteApplicationId, mappedRemoteReleaseId, localReleaseByRemoteId)) return false
      if (statusFilter !== 'all' && row.status.toLowerCase() !== statusFilter) return false
      if (archiveFilter === 'ready' && !row.hasArchive) return false
      if (archiveFilter === 'pending' && row.hasArchive) return false
      if (baselineFilter === 'pinned' && !row.test?.baseline_pinned) return false
      const started = row.startedAt ? new Date(row.startedAt).getTime() : NaN
      if (fromDate && (!Number.isFinite(started) || started < new Date(`${fromDate}T00:00:00`).getTime())) return false
      if (toDate) {
        const end = new Date(`${toDate}T00:00:00`)
        end.setDate(end.getDate() + 1)
        if (!Number.isFinite(started) || started >= end.getTime()) return false
      }
      if (!normalizedSearch) return true
      const haystack = [
        row.source,
        row.name,
        row.duration,
        row.status,
        row.releaseId,
        row.releaseName,
        row.totalVusers !== undefined ? String(row.totalVusers) : '',
        row.groupCount !== undefined ? String(row.groupCount) : '',
        row.item?.content_hash,
        row.item?.id,
        row.item?.local_item_id,
        row.item?.remote_item_id,
        row.test?.id,
        row.test?.ref_key,
        row.test?.scenario_id,
        row.test?.archive?.ref_key,
        row.createdBySubject,
        row.createdByDisplayName,
        row.startedBySubject,
        row.startedByDisplayName,
        ...(row.test?.groups || []).map(group => group.name || group.script_name || group.script_id),
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase()
      return haystack.includes(normalizedSearch)
    })
  }, [activeApplication, activeRelease, applicationQualifiedRows, archiveFilter, baselineFilter, localReleaseByRemoteId, mappedRemoteApplicationId, mappedRemoteReleaseId, releaseFilter, search, statusFilter, fromDate, toDate])

  const sortedRows = useMemo(() => {
    return [...filteredRows].sort((a, b) => {
      let aValue: string | number = ''
      let bValue: string | number = ''
      switch (sortField) {
        case 'source':
          aValue = a.source
          bValue = b.source
          break
        case 'status':
          aValue = a.status.toLowerCase()
          bValue = b.status.toLowerCase()
          break
        case 'total_vusers':
          aValue = a.totalVusers ?? -1
          bValue = b.totalVusers ?? -1
          break
        case 'groups':
          aValue = a.groupCount ?? -1
          bValue = b.groupCount ?? -1
          break
        case 'created_by':
          aValue = formatActorSortValue(actorFromFields(a.createdBySubject || a.startedBySubject, a.createdByDisplayName || a.startedByDisplayName))
          bValue = formatActorSortValue(actorFromFields(b.createdBySubject || b.startedBySubject, b.createdByDisplayName || b.startedByDisplayName))
          break
        case 'started':
          aValue = rowStartedAt(a)
          bValue = rowStartedAt(b)
          break
        case 'duration':
          if (a.test && a.durationSeconds === undefined) return b.test && b.durationSeconds === undefined ? 0 : 1
          if (b.test && b.durationSeconds === undefined) return -1
          aValue = a.durationSeconds ?? parseDurationToSeconds(a.duration)
          bValue = b.durationSeconds ?? parseDurationToSeconds(b.duration)
          break
        case 'archive':
          aValue = a.archiveCount ?? (a.hasArchive ? 1 : 0)
          bValue = b.archiveCount ?? (b.hasArchive ? 1 : 0)
          break
        case 'name':
        default:
          aValue = (a.name || '').toLowerCase()
          bValue = (b.name || '').toLowerCase()
      }
      if (aValue < bValue) return sortDirection === 'asc' ? -1 : 1
      if (aValue > bValue) return sortDirection === 'asc' ? 1 : -1
      return a.rowKey.localeCompare(b.rowKey)
    })
  }, [filteredRows, sortDirection, sortField])
  const resultsTableRef = useRef<HTMLDivElement | null>(null)
  const setResultsTableViewport = useViewportMaxHeight({
    maxHeightProperty: '--workspace-table-max-height',
    minWidthPx: 0,
    bottomGapPx: 36,
    minHeightPx: 220,
  })
  const attachResultsTableRef = useCallback((element: HTMLDivElement | null) => {
    resultsTableRef.current = element
    setResultsTableViewport(element)
  }, [setResultsTableViewport])
  const shouldVirtualizeRows = sortedRows.length > 100
  const rowVirtualizer = useVirtualizer({
    count: sortedRows.length,
    getScrollElement: () => resultsTableRef.current,
    estimateSize: () => 38,
    overscan: 12,
    getItemKey: index => sortedRows[index]?.rowKey ?? index,
  })
  const virtualRows = shouldVirtualizeRows ? rowVirtualizer.getVirtualItems() : []
  const virtualPaddingTop = shouldVirtualizeRows ? (virtualRows[0]?.start ?? 0) : 0
  const virtualPaddingBottom = shouldVirtualizeRows && virtualRows.length > 0
    ? Math.max(0, rowVirtualizer.getTotalSize() - virtualRows[virtualRows.length - 1].end)
    : 0

  const visibleSelectableIds = useMemo(
    () => sortedRows.flatMap(row => row.test ? [row.test.id] : []),
    [sortedRows],
  )
  const visibleSelectedIds = useMemo(
    () => visibleSelectableIds.filter(id => selectedIds.has(id)),
    [selectedIds, visibleSelectableIds],
  )

  useEffect(() => {
    setSelectedIds(current => {
      const visible = new Set(visibleSelectableIds)
      const next = new Set(Array.from(current).filter(id => visible.has(id)))
      return next.size === current.size ? current : next
    })
  }, [visibleSelectableIds])

  const selectedTests = useMemo(
    () => sortedRows.flatMap(row => (row.test && visibleSelectedIds.includes(row.test.id) ? [row.test] : [])),
    [sortedRows, visibleSelectedIds],
  )

  const selectedArchivedTests = useMemo(
    () => selectedTests.filter(test => Boolean(test.archive)),
    [selectedTests],
  )

  const selectionState = useMemo(() => {
    if (selectedArchivedTests.length > MAX_COMPARISON_RUNS) return `${selectedArchivedTests.length} archived runs selected; choose ${MAX_COMPARISON_RUNS} or fewer to compare`
    if (selectedArchivedTests.length >= 2) return `Ready to compare ${selectedArchivedTests.length} archived runs`
    if (selectedArchivedTests.length === 1) return 'Select one more archived run to compare'
    if (selectedTests.length > 0) return 'Archive comparison requires archived runs'
    return ''
  }, [selectedArchivedTests.length, selectedTests.length])

  const canCompareSelected = selectedArchivedTests.length >= 2 && selectedArchivedTests.length <= MAX_COMPARISON_RUNS

  const comparisonTestIdKey = useMemo(() => comparisonTestIds.join('|'), [comparisonTestIds])
  const comparisonSnapshotIdKey = useMemo(() => comparisonTestSnapshots.map(test => test.id).join('|'), [comparisonTestSnapshots])

  const comparisonTests = useMemo(
    () => {
      if (comparisonTestIdKey && comparisonSnapshotIdKey === comparisonTestIdKey) {
        return comparisonTestSnapshots
      }
      const testById = new Map(completed.map(test => [test.id, test]))
      return sortTestsByStartAscending(comparisonTestIds.flatMap(id => {
        const test = testById.get(id)
        return test?.archive ? [test] : []
      }))
    },
    [completed, comparisonSnapshotIdKey, comparisonTestIdKey, comparisonTestIds, comparisonTestSnapshots],
  )

  const comparisonTestsRef = useRef(comparisonTests)
  comparisonTestsRef.current = comparisonTests
  const comparisonResolvedKey = useMemo(
    () => comparisonTests.map(test => `${test.id}:${test.archive ? '1' : '0'}`).join('|'),
    [comparisonTests],
  )

  const comparisonSummaryAction = comparisonActionFilter === ALL_COMPARISON_ACTIONS ? undefined : comparisonActionFilter

  const loadComparisonSummaries = useCallback(async (testId: string) => {
    const response = await api.getTestArchiveSummaries(testId, {
      sample_limit: ARCHIVE_CHART_MAX_SAMPLES,
      action: comparisonSummaryAction,
    })
    return response.summaries || []
  }, [api, comparisonSummaryAction])

  const comparisonCatalogPending = Boolean(testListParams)
    && !listError
    && !resultTailError
    && (resultListUpdatedAt === null || tests.length < resultListTotal)

  useEffect(() => {
    const activeTests = comparisonTestsRef.current
    if (comparisonTestIds.length < 2 || comparisonTestIds.length > MAX_COMPARISON_RUNS) {
      setComparisonReports({})
      setComparisonSummaries({})
      setComparisonLoading(false)
      setComparisonError('')
      return
    }
    if (activeTests.length !== comparisonTestIds.length) {
      if (!activeApplication?.id || resultsLoading || resultTailLoading || comparisonCatalogPending) {
        setComparisonLoading(true)
        setComparisonError('')
        return
      }
      setComparisonReports({})
      setComparisonSummaries({})
      setComparisonLoading(false)
      setComparisonError('Selected comparison runs are no longer available')
      return
    }

    let cancelled = false
    const loadComparison = async () => {
      setComparisonLoading(true)
      setComparisonError('')
      try {
        const reports = await Promise.all(
          activeTests.map(async test => [test.id, (await api.getTestArchiveReport(test.id)) as RunArchiveReport] as const),
        )
        const summaries = await Promise.all(
          activeTests.map(async test => [test.id, await loadComparisonSummaries(test.id)] as const),
        )
        if (!cancelled) {
          setComparisonReports(Object.fromEntries(reports))
          setComparisonSummaries(Object.fromEntries(summaries))
        }
      } catch (error: unknown) {
        if (!cancelled) {
          setComparisonReports({})
          setComparisonSummaries({})
          setComparisonError(getErrorMessage(error, 'Unable to load comparison reports'))
        }
      } finally {
        if (!cancelled) setComparisonLoading(false)
      }
    }

    loadComparison()
    return () => {
      cancelled = true
    }
  }, [activeApplication?.id, api, comparisonCatalogPending, comparisonResolvedKey, comparisonSummaryAction, comparisonTestIdKey, comparisonTestIds.length, loadComparisonSummaries, resultTailLoading, resultsLoading])

  const [comparisonBaselineId, setComparisonBaselineId] = useState('')
  const effectiveComparisonBaselineId = useMemo(() => {
    if (comparisonBaselineId && comparisonTests.some(test => test.id === comparisonBaselineId)) {
      return comparisonBaselineId
    }
    return comparisonTests.find(test => test.baseline_pinned)?.id || ''
  }, [comparisonBaselineId, comparisonTests])
  const comparisonCards = useMemo(() => {
    if (comparisonTests.length < 2 || comparisonTests.length > MAX_COMPARISON_RUNS) return []
    const ordered = [...comparisonTests].sort((a, b) => Number(b.id === effectiveComparisonBaselineId) - Number(a.id === effectiveComparisonBaselineId))
    return ordered.map(test => ({ test, report: comparisonReports[test.id] }))
  }, [comparisonReports, comparisonTests, effectiveComparisonBaselineId])

  const comparisonSupportsPopulations = useMemo(
    () => comparisonCards.some(({ report }) => Boolean(report?.metric_populations)),
    [comparisonCards],
  )
  const defaultComparePopulation = useMemo<MetricPopulation>(
    () => (comparisonCards.some(({ report }) => (report?.metric_populations?.transaction?.transactions ?? 0) > 0) ? 'transaction' : 'action'),
    [comparisonCards],
  )
  const comparePopulation = comparePopulationChoice || defaultComparePopulation

  const comparisonActionOptions = useMemo(() => {
    if (comparisonCards.length < 2 || !comparisonCards.every(item => item.report)) return []
    const actionSets = comparisonCards.map(({ report }) => new Set(Object.keys(comparisonActionsForReport(report, comparePopulation)).filter(Boolean)))
    if (actionSets.some(set => set.size === 0)) return []
    const [first, ...rest] = actionSets
    return Array.from(first)
      .filter(action => rest.every(set => set.has(action)))
      .sort((left, right) => left.localeCompare(right))
  }, [comparePopulation, comparisonCards])

  const comparisonActionFiltered = comparisonActionFilter !== ALL_COMPARISON_ACTIONS

  useEffect(() => {
    if (comparisonActionFilter !== ALL_COMPARISON_ACTIONS && !comparisonActionOptions.includes(comparisonActionFilter)) {
      setComparisonActionFilter(ALL_COMPARISON_ACTIONS)
    }
  }, [comparisonActionFilter, comparisonActionOptions])

  const comparisonHasBrowserBreakdowns = useMemo(
    () => !comparisonActionFiltered && comparisonCards.some(({ report }) => getBrowserCardEntries('device', report).length > 0 || getBrowserCardEntries('platform', report).length > 0 || getBrowserCardEntries('engine', report).length > 0),
    [comparisonActionFiltered, comparisonCards],
  )

  const selectedComparisonBreakdown = comparisonBreakdown
  const exportComparison = useCallback(async () => {
    if (comparisonCards.length < 2 || comparisonCards.length > MAX_COMPARISON_RUNS || !comparisonCards.every(item => item.report)) {
      return
    }

    const [baseline, ...comparisonRuns] = comparisonCards
    const action = comparisonActionFiltered ? comparisonActionFilter : undefined
    const actionFilename = action ? `-${comparisonFilenameToken(action)}` : ''
    if (!action && !comparisonHasBrowserBreakdowns) {
      // Export the comparison on screen (per action and run, with deltas);
      // a browser breakdown would be empty for protocol-level runs.
      try {
        await downloadBlob(
          new Blob([buildComparisonActionCsv(comparisonCards, comparisonSupportsPopulations ? comparePopulation : undefined)], { type: 'text/csv' }),
          comparisonCsvFilename(comparisonCards),
        )
        setComparisonError('')
      } catch (error: unknown) {
        setComparisonError(getErrorMessage(error, 'Unable to export comparison CSV'))
      }
      return
    }
    const comparisonBreakdown = action || comparisonHasBrowserBreakdowns ? selectedComparisonBreakdown : 'overall'
    try {
      if (comparisonCards.length === 2) {
        const [current] = comparisonRuns
        const blob = action
          ? await api.downloadTestArchiveComparison(current.test.id, baseline.test.id, comparisonBreakdown, action)
          : await api.downloadTestArchiveComparison(current.test.id, baseline.test.id, comparisonBreakdown)
        await downloadBlob(blob, `archive-comparison-${current.test.id}-${baseline.test.id}-${comparisonBreakdown}${actionFilename}.csv`)
      } else {
        const comparisonIds = comparisonRuns.map(item => item.test.id)
        const blob = action
          ? await api.downloadTestArchiveMultiComparison(baseline.test.id, comparisonIds, comparisonBreakdown, action)
          : await api.downloadTestArchiveMultiComparison(baseline.test.id, comparisonIds, comparisonBreakdown)
        await downloadBlob(blob, `archive-comparison-${baseline.test.id}-${comparisonCards.length}-runs-${comparisonBreakdown}${actionFilename}.csv`)
      }
      setComparisonError('')
    } catch (error: unknown) {
      setComparisonError(getErrorMessage(error, 'Unable to export comparison CSV'))
    }
  }, [api, comparePopulation, comparisonActionFilter, comparisonActionFiltered, selectedComparisonBreakdown, comparisonCards, comparisonHasBrowserBreakdowns, comparisonSupportsPopulations])

  const comparisonActionRows = useMemo(() => {
    if (comparisonCards.length < 2 || !comparisonCards.every(item => item.report)) return []
    const [baseline] = comparisonCards
    const baselineActions = comparisonActionsForReport(baseline.report, comparePopulation)
    const actionNames = new Set<string>()
    if (comparisonActionFiltered) {
      actionNames.add(comparisonActionFilter)
    } else {
      comparisonCards.forEach(({ report }) => {
        Object.keys(comparisonActionsForReport(report, comparePopulation)).forEach(name => actionNames.add(name))
      })
    }
    return Array.from(actionNames)
      .map(name => {
        const baselineMetricValue = comparisonTableMetricValue(
          baselineActions[name] as RunArchiveActionStats | undefined,
          comparisonSummaries[baseline.test.id] || [],
          comparisonChartMetric,
          comparisonActionFiltered,
          baseline.report,
          name,
        )
        const runs = comparisonCards.map((card, index) => {
          const stats = comparisonActionsForReport(card.report, comparePopulation)[name] as RunArchiveActionStats | undefined
          const metricValue = comparisonTableMetricValue(
            stats,
            comparisonSummaries[card.test.id] || [],
            comparisonChartMetric,
            comparisonActionFiltered,
            card.report,
            name,
          )
          const metricDelta = metricValue !== undefined && baselineMetricValue !== undefined ? metricValue - baselineMetricValue : undefined
          return {
            test: card.test,
            stats,
            metricValue,
            metricDelta,
            isBaseline: index === 0,
            color: comparisonRunColor(index),
          }
        })
        return {
          name,
          runs,
          maxDelta: Math.max(...runs.map(run => Math.abs(run.metricDelta ?? 0))),
        }
      })
      .sort((a, b) => b.maxDelta - a.maxDelta)
  }, [comparePopulation, comparisonActionFilter, comparisonActionFiltered, comparisonCards, comparisonChartMetric, comparisonSummaries])

  const visibleComparisonActionRows = useMemo(
    () => (showAllComparisonRows ? comparisonActionRows : comparisonActionRows.slice(0, DEFAULT_COMPARISON_ROWS)),
    [comparisonActionRows, showAllComparisonRows],
  )

  const { rows: comparisonChartData, usesElapsed: comparisonChartUsesElapsed } = useMemo(() => {
    if (comparisonCards.length < 2 || !comparisonCards.every(item => item.report)) {
      return { rows: [] as Array<Record<string, number | undefined> & { sample: number }>, usesElapsed: false }
    }
    const actionName = comparisonActionFiltered ? comparisonActionFilter : undefined
    const runSeries = comparisonCards.map((card, runIndex) => {
      const series = comparisonSummaries[card.test.id] || []
      const firstValidMs = series.map(point => Date.parse(point.timestamp)).find(ms => Number.isFinite(ms))
      return { card, runIndex, series, firstValidMs }
    })
    const allTimestamped = runSeries.every(item => item.series.length === 0 || item.firstValidMs !== undefined)
    if (!allTimestamped) {
      const maxLength = Math.max(0, ...runSeries.map(item => item.series.length))
      return {
        usesElapsed: false,
        rows: Array.from({ length: maxLength }, (_, sampleIndex) => {
          const row: Record<string, number | undefined> & { sample: number } = { sample: sampleIndex + 1 }
          runSeries.forEach(({ card, runIndex, series }) => {
            row[comparisonSummaryDataKey(card.test.id, comparisonChartMetric, runIndex)] = comparisonChartMetricValue(
              series[sampleIndex],
              comparisonChartMetric,
              actionName,
            )
          })
          return row
        }),
      }
    }
    const bucketed = new Map<number, Record<string, number | undefined> & { sample: number }>()
    runSeries.forEach(({ card, runIndex, series, firstValidMs }) => {
      if (firstValidMs === undefined) return
      series.forEach(point => {
        const ms = Date.parse(point.timestamp)
        if (!Number.isFinite(ms)) return
        const elapsed = Math.max(0, Math.round((ms - firstValidMs) / 1000))
        const row = bucketed.get(elapsed) || { sample: elapsed }
        row[comparisonSummaryDataKey(card.test.id, comparisonChartMetric, runIndex)] = comparisonChartMetricValue(
          point,
          comparisonChartMetric,
          actionName,
        )
        bucketed.set(elapsed, row)
      })
    })
    return {
      usesElapsed: true,
      rows: Array.from(bucketed.values()).sort((left, right) => left.sample - right.sample),
    }
  }, [comparisonActionFilter, comparisonActionFiltered, comparisonCards, comparisonChartMetric, comparisonSummaries])

  const comparisonChartMetricConfig = useMemo(
    () => getComparisonChartMetricConfig(comparisonChartMetric),
    [comparisonChartMetric],
  )

  const comparisonSummarySeries = useMemo(() => {
    if (comparisonCards.length < 2) return []
    return buildComparisonSummarySeries(
      comparisonCards.map(({ test }) => ({ id: test.id, label: formatComparisonRunLabel(test) })),
      comparisonChartMetric,
    )
  }, [comparisonCards, comparisonChartMetric])

  const browserBreakdownChartData = useMemo(() => {
    if (comparisonActionFiltered || comparisonCards.length < 2 || !comparisonCards.every(item => item.report)) {
      return [] as BrowserBreakdownDatum[]
    }

    return buildComparisonBrowserBreakdownData(comparisonBreakdown, comparisonCards.flatMap(({ test, report }) => report ? [{
      id: test.id,
      source: browserBreakdownSource(report),
    }] : []))
  }, [comparisonActionFiltered, comparisonBreakdown, comparisonCards])

  const browserBreakdownChartSeries = useMemo(
    () => buildComparisonBrowserBreakdownSeries(comparisonCards.map(({ test }) => ({ id: test.id, name: formatComparisonRunLabel(test) }))),
    [comparisonCards],
  )

  const browserBreakdownChartTitle = useMemo(
    () => getBrowserBreakdownTitle(comparisonBreakdown, 'Comparison', 'LCP / INP'),
    [comparisonBreakdown],
  )

  const browserBreakdownChartCopy = useMemo(
    () => getBrowserBreakdownChartCopy(browserBreakdownChartSeries),
    [browserBreakdownChartSeries],
  )

  const browserBreakdownSegmentLabel = useMemo(
    () => getBrowserBreakdownSegmentLabel(comparisonBreakdown),
    [comparisonBreakdown],
  )

  const handleSort = (field: SortField) => {
    if (sortField === field) {
      setSortDirection(prev => (prev === 'asc' ? 'desc' : 'asc'))
      return
    }
    setSortField(field)
    setSortDirection(field === 'started' || field === 'archive' ? 'desc' : 'asc')
  }

  const toggleSelect = (id: string, event: React.MouseEvent | React.ChangeEvent) => {
    event.stopPropagation()
    setSelectedIds(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  const toggleCompareById = useCallback((id: string) => {
    setSelectedIds(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }, [])

  const closeComparison = useCallback(() => {
    setComparisonTestIds([])
    setComparisonTestSnapshots([])
    setResultsView('history')
    setComparisonBaselineId('')
    setComparisonActionFilter(ALL_COMPARISON_ACTIONS)
    setComparePopulationChoice(null)
    setShowAllComparisonRows(false)
    setComparisonError('')
  }, [])

  const inspectResultRow = useCallback((row: ResultSourceRow) => {
    setInspectedRowKey(row.rowKey)
    resultsRailState.openDetails()
    if (typeof window !== 'undefined' && window.innerWidth <= 1320) {
      window.requestAnimationFrame(() => {
        document.querySelector<HTMLElement>('.settings-right-rail')?.scrollIntoView?.({ behavior: 'smooth', block: 'nearest' })
      })
    }
  }, [resultsRailState])

  const inspectedRow = useMemo(
    () => (inspectedRowKey ? applicationQualifiedRows.find(row => row.rowKey === inspectedRowKey) ?? null : null),
    [applicationQualifiedRows, inspectedRowKey],
  )

  const runSelectedComparison = useCallback(() => {
    if (!canCompareSelected) return
    const sortedSelection = sortTestsByStartAscending(selectedArchivedTests)
    setComparisonBaselineId('')
    setComparisonActionFilter(ALL_COMPARISON_ACTIONS)
    setComparePopulationChoice(null)
    setShowAllComparisonRows(false)
    setComparisonTestSnapshots(sortedSelection)
    setComparisonTestIds(sortedSelection.map(test => test.id))
    setResultsView('compare')
  }, [canCompareSelected, selectedArchivedTests])

  const deleteResult = async (test: TestSummary) => {
    const id = test.id
    const label = formatComparisonRunLabel(test)
    if (deletingResultIdsRef.current.has(id)) return
    if (!(await confirmAction(`Delete run “${label}”? Its archived evidence and report are removed. This cannot be undone.`, { title: 'Delete run', confirmLabel: 'Delete run', destructive: true }))) return
    if (deletingResultIdsRef.current.has(id)) return
    const requestScopeKey = resultCatalogScopeKey
    deletingResultIdsRef.current.add(id)
    setDeletingResultIds(new Set(deletingResultIdsRef.current))
    setError('')
    setDeleteNotice('')
    try {
      await api.deleteTest(id)
      if (resultCatalogScopeKeyRef.current === requestScopeKey) {
        setDeleteNotice(`Deleted run “${label}”.`)
        invalidateResultTailAfterDelete([id])
        setDeletedResultIds(current => new Set(current).add(id))
        if (comparisonTestIds.includes(id)) {
          setComparisonTestIds([])
          setComparisonTestSnapshots([])
          setResultsView('history')
          setComparisonActionFilter(ALL_COMPARISON_ACTIONS)
        }
        setSelectedIds(prev => {
          const next = new Set(prev)
          next.delete(id)
          return next
        })
      }
    } catch (error: unknown) {
      if (resultCatalogScopeKeyRef.current === requestScopeKey) {
        setError(getErrorMessage(error, 'Unable to delete the result'))
      }
    } finally {
      deletingResultIdsRef.current.delete(id)
      setDeletingResultIds(new Set(deletingResultIdsRef.current))
      await refresh()
    }
  }

  const deleteSelected = async () => {
    const ids = visibleSelectedIds.filter(id => !deletingResultIdsRef.current.has(id))
    const runs = `${ids.length} selected run${ids.length === 1 ? '' : 's'}`
    if (ids.length === 0 || !(await confirmAction(`Delete ${runs}? Their archived evidence and reports are removed. This cannot be undone.`, { title: 'Delete runs', confirmLabel: `Delete ${ids.length === 1 ? 'run' : 'runs'}`, destructive: true }))) return
    const requestScopeKey = resultCatalogScopeKey
    ids.forEach(id => deletingResultIdsRef.current.add(id))
    setDeletingResultIds(new Set(deletingResultIdsRef.current))
    setError('')
    setDeleteNotice('')
    const outcomes = await boundedAllSettled(ids, id => api.deleteTest(id))
    const deletedIDs = ids.filter((_, index) => outcomes[index]?.status === 'fulfilled')
    const failed = outcomes.flatMap((outcome, index) => outcome.status === 'rejected'
      ? [{ id: ids[index], reason: getErrorMessage(outcome.reason, 'delete failed') }]
      : [])
    if (deletedIDs.length > 0 && resultCatalogScopeKeyRef.current === requestScopeKey) {
      if (failed.length === 0) setDeleteNotice(`Deleted ${deletedIDs.length} run${deletedIDs.length === 1 ? '' : 's'}.`)
      invalidateResultTailAfterDelete(deletedIDs)
      setDeletedResultIds(current => {
        const next = new Set(current)
        deletedIDs.forEach(id => next.add(id))
        return next
      })
    }
    if (resultCatalogScopeKeyRef.current === requestScopeKey && deletedIDs.some(id => comparisonTestIds.includes(id))) {
      setComparisonTestIds([])
      setComparisonTestSnapshots([])
      setResultsView('history')
      setComparisonActionFilter(ALL_COMPARISON_ACTIONS)
    }
    if (resultCatalogScopeKeyRef.current === requestScopeKey) {
      setSelectedIds(current => {
        const next = new Set(current)
        deletedIDs.forEach(id => next.delete(id))
        return next
      })
    }
    ids.forEach(id => deletingResultIdsRef.current.delete(id))
    setDeletingResultIds(new Set(deletingResultIdsRef.current))
    await refresh()
    if (failed.length > 0 && resultCatalogScopeKeyRef.current === requestScopeKey) {
      const failureSummary = failed.slice(0, 3).map(item => `${item.id}: ${item.reason}`).join('; ')
      const suffix = failed.length > 3 ? `; ${failed.length - 3} more failed` : ''
      setError(`Deleted ${deletedIDs.length} of ${ids.length} selected runs. ${failureSummary}${suffix}`)
    }
  }

  const toggleAllVisible = (checked: boolean) => {
    setSelectedIds(current => {
      const next = new Set(current)
      visibleSelectableIds.forEach(id => checked ? next.add(id) : next.delete(id))
      return next
    })
  }

  const selectedDeletePending = visibleSelectedIds.some(id => deletingResultIds.has(id))
  const resolvedRouteHash = currentHash || (typeof window !== 'undefined' ? window.location.hash : '#/results') || '#/results'
  const parsedRouteScope = useMemo(
    () => workspaceScopeForAppView(parseAppViewFromHash(resolvedRouteHash)),
    [resolvedRouteHash],
  )
  const scopeForTest = useCallback((test?: TestSummary) => {
    const fallbackProjectId = libraryProjectId || parsedRouteScope.projectId
    const crossProject = Boolean(test?.project_id && fallbackProjectId && test.project_id !== fallbackProjectId)
    return {
      projectId: test?.project_id || fallbackProjectId,
      applicationId: test?.application_id || (crossProject ? undefined : (activeApplication?.id || parsedRouteScope.applicationId)),
      releaseId: test?.release_id || (crossProject ? undefined : (activeRelease?.id || parsedRouteScope.releaseId)),
    }
  }, [activeApplication?.id, activeRelease?.id, libraryProjectId, parsedRouteScope])
  const reportHrefForTest = useCallback(
    (test: TestSummary) => viewToLocationHash(scopeAppViewToWorkspace({ page: 'report', testId: test.id }, scopeForTest(test))),
    [scopeForTest],
  )
  const baselineComparisonHrefForTest = useCallback(
    (test: TestSummary, baselineIds?: string[]) => viewToLocationHash(scopeAppViewToWorkspace({
      page: 'report',
      testId: test.id,
      section: 'comparison',
      ...(baselineIds?.length ? { compare: baselineIds.slice(0, MAX_BASELINE_HANDOFF_IDS).join(',') } : {}),
    }, scopeForTest(test))),
    [scopeForTest],
  )
  const pinnedBaselineIdsForTest = useCallback(
    (excludeTestId?: string) => completed
      .filter(candidate => candidate.baseline_pinned && Boolean(candidate.archive) && candidate.id !== excludeTestId)
      .map(candidate => candidate.id)
      .slice(0, MAX_BASELINE_HANDOFF_IDS),
    [completed],
  )
  const activeLiveRunIds = useMemo(() => {
    const ids = new Set<string>()
    const knownTests = new Map(tests.map(test => [test.id, test]))
    tests.forEach(test => {
      if (deletedResultIds.has(test.id)) return
      const resolved = (resolveStatus(test, testStatuses) || '').toUpperCase()
      if (ACTIVE_LIVE_RUN_STATUSES.has(resolved)) ids.add(test.id)
    })
    Object.entries(testStatuses || {}).forEach(([id, rawStatus]) => {
      if (deletedResultIds.has(id) || knownTests.has(id)) return
      if (ACTIVE_LIVE_RUN_STATUSES.has((rawStatus || '').toUpperCase())) ids.add(id)
    })
    return Array.from(ids)
  }, [deletedResultIds, testStatuses, tests])

  const toggleBaselinePinByTest = useCallback(async (test: TestSummary) => {
    try {
      await (test.baseline_pinned
        ? api.unpinComparisonBaseline(test.id)
        : api.pinComparisonBaseline(test.id))
      setError('')
      await refresh()
    } catch (error: unknown) {
      setError(getErrorMessage(error, 'Unable to update pinned comparison baseline'))
    }
  }, [api, refresh])

  const exportDatasetForTest = useCallback(async (test: TestSummary) => {
    if (!test.archive || exportingDatasetId) return
    setExportingDatasetId(test.id)
    setError('')
    try {
      await exportRunDatasetZip(test.id, datasetApi.downloadTestDataset, { testName: test.name })
    } catch (cause: unknown) {
      setError(getErrorMessage(cause, 'Unable to export results dataset'))
    } finally {
      setExportingDatasetId(current => (current === test.id ? '' : current))
    }
  }, [datasetApi, exportingDatasetId])

  const hasRemoteConfigured = Boolean(selectedRemote) || federation.remotes.length > 0

  const renderResultRow = (row: ResultSourceRow, measureElement?: (element: HTMLTableRowElement | null) => void, dataIndex?: number) => {
    const test = row.test
    const externalImport = row.externalImport
    const item = row.item
    const externalArchiveHref = externalImport?.has_archive
      ? `/api/v1/library/results/${encodeURIComponent(externalImport.id)}/archive`
      : ''
    const resultDestination = row.source === 'Remote'
      ? {
          applicationId: activeApplication?.id,
          releaseId: row.releaseId ? localReleaseByRemoteId.get(row.releaseId) : undefined,
        }
      : {
          applicationId: row.applicationId || activeApplication?.id,
          releaseId: row.releaseId || activeRelease?.id,
        }
    const rowActionBlockedReason = item
      ? transferBlockReasonForItem(item, resultDestination)
      : actionBlockedReason
    const rowActionBlocked = Boolean(rowActionBlockedReason)
    const transferBlockedByConflict = row.syncStatus === 'conflict'
    const transferBlockTitle = transferBlockedByConflict ? 'Compare this conflict before transferring.' : rowActionBlockedReason
    const isInspected = inspectedRowKey === row.rowKey
    const rowCreator = actorFromFields(
      row.createdBySubject || row.startedBySubject,
      row.createdByDisplayName || row.startedByDisplayName,
    )
    const rowPushItem = test ? (item ?? catalogItemForTest(test)) : item
    const rowHostItem = row.source === 'Local' && (item || test)
      ? hostItemForLocal(item?.id || test!.id)
      : undefined
    const rowPinnedBaselines = test ? pinnedBaselineIdsForTest(test.id) : []
    const canCompareRow = Boolean(test && (test.archive || selectedIds.has(test.id)))
    const canCompareAgainstBaselineRow = Boolean(test?.archive && onOpenBaselineComparison)
    const canPinRow = Boolean(test && canManageTests && (test.archive || test.baseline_pinned))
    const canExportRow = Boolean(test?.archive)
    const canPushRow = Boolean(row.source === 'Local' && canManageTests && rowPushItem && hasRemoteConfigured)
    const canCompareSyncRow = Boolean(
      (row.source === 'Local' && rowHostItem?.local_item_id)
      || (row.source === 'Remote' && item?.local_item_id),
    )
    const canDeleteRow = Boolean(test && canManageTests)
    const hasOverflowActions = canCompareRow
      || canCompareAgainstBaselineRow
      || canPinRow
      || canExportRow
      || canPushRow
      || canCompareSyncRow
      || canDeleteRow

    return (
      <tr
        key={row.rowKey}
        ref={measureElement}
        data-index={dataIndex}
        className={`clickable-row${test && selectedIds.has(test.id) ? ' selected' : ''}${isInspected ? ' is-inspected' : ''}`}
        onClick={event => {
          if ((event.target as HTMLElement | null)?.closest('.library-selection-target, button, a, input, select, summary, [role="dialog"], .ux-row-actions')) return
          inspectResultRow(row)
        }}
        onDoubleClick={test ? event => {
          if ((event.target as HTMLElement | null)?.closest('.library-selection-target, button, a, input, select, summary, [role="dialog"], .ux-row-actions')) return
          openResultReport(test.id)
        } : undefined}
      >
        <td className="results-compare-select-cell">
          {test ? (
            <label className="library-selection-target">
              <input
                aria-label={`Select ${row.name}`}
                type="checkbox"
                checked={selectedIds.has(test.id)}
                onClick={event => event.stopPropagation()}
                onChange={event => toggleSelect(test.id, event)}
              />
            </label>
          ) : (
            <span className="cell-muted">{MISSING_VALUE}</span>
          )}
        </td>
        <td className="results-source-cell">
          <span className="script-health-token">{row.source}</span>
        </td>
        <td className="cell-name">
          <div className="workspace-row-primary-wrap">
            <button
              type="button"
              className="workspace-row-primary"
              aria-label={row.name}
              aria-current={isInspected ? 'true' : undefined}
              title={test?.baseline_pinned ? `${row.name} · Pinned comparison baseline` : row.name}
              onClick={() => inspectResultRow(row)}
            >
              <span className="workspace-cell-truncate">{row.name}</span>
            </button>
            {test?.baseline_pinned && (
              <span className="script-health-token healthy" title={`Pinned comparison baseline${test.baseline_pinned_at ? ` · ${formatBaselinePin(test.baseline_pinned_at)}` : ''}`}>
                Baseline
              </span>
            )}
            {test?.imported_from && (
              <span className="script-health-token" title={formatImportProvenanceSummary(test.imported_from)}>
                Imported
              </span>
            )}
          </div>
        </td>
        <td>
          {test ? (
            <StatusBadge status={row.status} stoppedByOperator={Boolean(test.stopped_by_subject)} />
          ) : (
            <span className={`script-health-token ${resultSourceStatusTone(row.status)}`}>{row.status}</span>
          )}
        </td>
        <td className="num">{row.totalVusers ?? MISSING_VALUE}</td>
        <td className="num">{row.groupCount ?? MISSING_VALUE}</td>
        <td data-column="created_by">
          <span className="workspace-cell-truncate" title={formatActorTooltip(rowCreator)}>
            {formatTableActorId(rowCreator)}
          </span>
        </td>
        <td className="cell-muted">
          <span className="workspace-cell-truncate">{row.startedAt ? formatDate(row.startedAt) : MISSING_VALUE}</span>
        </td>
        <td className="num cell-muted" title={!row.test && row.duration ? 'Source-reported elapsed time' : undefined}>{row.duration || MISSING_VALUE}</td>
        <td className="cell-muted">
          {test
            ? (test.archive ? <span className="workspace-cell-truncate" title="Raw archive rows (requests + transactions): each request and each named transaction that wraps it is a separate row, so this exceeds the transaction count.">{test.archive.transaction_count.toLocaleString()} rows</span> : 'Unavailable')
            : (externalImport && row.archiveCount !== undefined ? `${row.archiveCount} tx` : (row.hasArchive ? 'Ready' : MISSING_VALUE))}
        </td>
        <td className="workspace-col-actions">
          <div className="workspace-inline-actions results-row-actions">
            {test ? (
              <a
                className="btn btn-sm btn-primary"
                href={reportHrefForTest(test)}
                aria-label={`View results for ${test.name}`}
                onClick={event => {
                  event.stopPropagation()
                  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                  event.preventDefault()
                  openResultReport(test.id)
                }}
              >
                View results
              </a>
            ) : externalImport && item ? (
              externalArchiveHref ? (
                <DesktopApiResourceLink
                  className="btn btn-sm btn-secondary"
                  href={externalArchiveHref}
                  filename={`${externalImport.name || externalImport.id}-${externalImport.id}.zip`}
                  target="_blank"
                  rel="noreferrer"
                >
                  Open archive
                </DesktopApiResourceLink>
              ) : (
                <span className="cell-muted">{MISSING_VALUE}</span>
              )
            ) : item ? (
              canManageTests ? (
                <button
                  className="btn btn-sm btn-secondary"
                  type="button"
                  onClick={event => { event.stopPropagation(); void pullRemoteItem(item, resultDestination) }}
                  disabled={rowActionBlocked || transferBlockedByConflict}
                  title={transferBlockTitle}
                >
                  Pull
                </button>
              ) : (
                <span className="cell-muted">Read-only</span>
              )
            ) : (
              <span className="cell-muted">{MISSING_VALUE}</span>
            )}
            {hasOverflowActions && (
              <RowActions label={row.name}>
                {canCompareRow && test && (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => toggleCompareById(test.id)}
                  >
                    {selectedIds.has(test.id) ? 'Remove from comparison' : 'Add to comparison'}
                  </button>
                )}
                {canCompareAgainstBaselineRow && test && onOpenBaselineComparison && (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => onOpenBaselineComparison(test.id, rowPinnedBaselines.length > 0 ? rowPinnedBaselines : undefined)}
                  >
                    Compare against baseline
                  </button>
                )}
                {canPinRow && test && (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => { void toggleBaselinePinByTest(test) }}
                  >
                    {test.baseline_pinned ? 'Unpin baseline' : 'Pin baseline'}
                  </button>
                )}
                {canExportRow && test && (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    disabled={exportingDatasetId === test.id}
                    onClick={() => { void exportDatasetForTest(test) }}
                  >
                    {exportingDatasetId === test.id ? 'Exporting dataset…' : 'Export dataset'}
                  </button>
                )}
                {canPushRow && rowPushItem && (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    disabled={rowActionBlocked || transferBlockedByConflict}
                    title={transferBlockTitle}
                    onClick={() => { void pushLocalItem(rowPushItem) }}
                  >
                    Push
                  </button>
                )}
                {canCompareSyncRow && (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => {
                      if (row.source === 'Remote' && item?.local_item_id) {
                        void compareItems(item.local_item_id, item)
                      } else if (rowHostItem?.local_item_id) {
                        void compareItems(externalImport?.id || test!.id, rowHostItem)
                      }
                    }}
                  >
                    Compare remote sync
                  </button>
                )}
                {canDeleteRow && test && (
                  <button
                    type="button"
                    className="btn btn-sm btn-danger"
                    disabled={deletingResultIds.has(test.id)}
                    onClick={() => { void deleteResult(test) }}
                  >
                    {deletingResultIds.has(test.id) ? 'Deleting…' : 'Delete'}
                  </button>
                )}
              </RowActions>
            )}
          </div>
        </td>
      </tr>
    )
  }

  if (!activeApplication?.id) {
    return (
      <div className="page">
        <EmptyState
          title="No application selected."
          hint="Select an application to browse archived runs."
        />
      </div>
    )
  }

  const selectedReleaseLabel = releaseFilter === 'all'
    ? 'All releases'
    : (releaseOptions.find(option => option.value === releaseFilter)?.label || activeRelease?.name || releaseFilter)

  const activeFilterCount = [
    fromDate,
    toDate,
    releaseFilter !== (activeRelease?.id || 'all') ? releaseFilter : '',
    statusFilter !== 'all' ? statusFilter : '',
    archiveFilter !== 'all' ? archiveFilter : '',
    baselineFilter !== 'all' ? baselineFilter : '',
  ].filter(Boolean).length
  const filtersActive = Boolean(search.trim()) || sourceFilter !== 'all' || activeFilterCount > 0
  const resetAllResultFilters = () => {
    setSearch('')
    setFromDate('')
    setToDate('')
    setStatusFilter('all')
    setArchiveFilter('all')
    setBaselineFilter('all')
    setReleaseFilterOverride(null)
    setSourceFilter('all')
  }

  const activeFilterSummaryParts: string[] = []
  if (baselineFilter === 'pinned') activeFilterSummaryParts.push('Pinned baselines')
  if (statusFilter !== 'all') activeFilterSummaryParts.push(`Status: ${statusFilter}`)
  if (archiveFilter === 'ready') activeFilterSummaryParts.push('Archive ready')
  if (archiveFilter === 'pending') activeFilterSummaryParts.push('Archive unavailable')
  if (fromDate || toDate) activeFilterSummaryParts.push(`${fromDate || '…'}–${toDate || '…'}`)
  const activeFilterSummarySuffix = activeFilterSummaryParts.length > 0 ? ` · ${activeFilterSummaryParts.join(' · ')}` : ''
  const truncationSuffix = resultTailLoading
    ? ` · Loading older results (${tests.length.toLocaleString()} of ${resultListTotal.toLocaleString()})…`
    : resultsTruncated
      ? ` · Loaded ${tests.length.toLocaleString()} of ${resultListTotal.toLocaleString()} local results`
      : ''

  const resultsStatusText = resultsSourcesLoading
    ? 'Loading result sources…'
    : resultsRefreshing
      ? `Refreshing… · ${filteredRows.length} matching run${filteredRows.length === 1 ? '' : 's'} · ${selectedReleaseLabel}`
      : showResultsLoadErrorCard
        ? 'Results could not be loaded.'
        : `${resultsLoadFailed ? 'Local results could not be loaded; showing remote results only. ' : ''}${filteredRows.length} matching run${filteredRows.length === 1 ? '' : 's'} · ${selectedReleaseLabel}${activeFilterSummarySuffix}${truncationSuffix}`

  const commandCenterHref = preserveWorkspaceScopeHref('#/command-center', resolvedRouteHash)
  const newTestHref = viewToLocationHash(scopeAppViewToWorkspace({ page: 'new-test' }, scopeForTest()))
  const activeRunsPill = activeLiveRunIds.length > 0 ? (
    <a
      className="script-health-token healthy results-active-runs-pill"
      href={commandCenterHref}
      onClick={event => {
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
        if (activeLiveRunIds.length === 1 && onOpenCommandCenter) {
          event.preventDefault()
          onOpenCommandCenter(activeLiveRunIds[0])
        } else if (onNavigate) {
          event.preventDefault()
          onNavigate('command-center')
        }
      }}
    >
      {`${activeLiveRunIds.length} active ${activeLiveRunIds.length === 1 ? 'run' : 'runs'} in Command Center`}
    </a>
  ) : null

  const hasComparisonWorkspace = comparisonTestIds.length >= 2 || comparisonCards.length >= 2 || comparisonLoading || Boolean(comparisonError)
  const activeResultsView: ResultsWorkspaceView = hasComparisonWorkspace && resultsView === 'compare' ? 'compare' : 'history'
  const comparisonCount = comparisonCards.length || comparisonTestIds.length
  const helpAccessOptions = { canOpenAdminSettingsPage: canOpenAdminSettingsPage || canManageSystem }

  return (
    <div className="page">
      <p
        className={deleteNotice && !error ? 'settings-notice results-delete-notice' : 'sr-only'}
        role="status"
        aria-live="polite"
      >
        {!error ? deleteNotice : ''}
      </p>
      {error && !(showResultsLoadErrorCard && error === listError) && <div className="settings-error-inline" role="alert">
        {resultsLoadFailed && error === listError ? `Local results could not be loaded: ${listError}` : error}
        {resultsLoadFailed && error === listError && <button className="btn btn-secondary btn-sm" type="button" onClick={() => { void refreshLocalResults() }}>Retry</button>}
      </div>}

      <div className="page-section">
        <div className={`workspace-companion-layout${resultsRailState.collapsed ? ' right-rail-collapsed' : ''}`}>
          <div className="workspace-companion-main" ref={helpSelectionCallbackRef}>
            <div className="library-source-panel results-library-panel">
              {hasComparisonWorkspace && (
                <div className="results-workspace-view-bar">
                  <SegmentedControl
                    ariaLabel="Results workspace view"
                    value={activeResultsView}
                    onChange={setResultsView}
                    options={[
                      { value: 'history', label: 'Run history' },
                      { value: 'compare', label: `Comparison (${comparisonCount})` },
                    ]}
                  />
                  {activeResultsView === 'compare' && activeRunsPill}
                </div>
              )}

              <div className="results-history-view" hidden={activeResultsView === 'compare'}>
                <LibraryFederationControls
                  kind="result"
                  headingLevel="h2"
                  filtersActive={filtersActive}
                  filterCount={activeFilterCount}
                  onResetFilters={resetAllResultFilters}
                  federation={federation}
                  projectName={activeProjectName}
                  titleHelp={(
                    <FieldHelpTip label="About elapsed lifecycle time" title="Elapsed lifecycle time">
                      Elapsed is the run’s lifecycle time from its recorded start and end; configured duration is never substituted. Report evidence windows may differ.
                    </FieldHelpTip>
                  )}
                  headerAccessory={activeRunsPill}
                  primaryAction={canManageTests && libraryProjectId ? (
                    <button
                      type="button"
                      className="btn btn-primary"
                      onClick={() => setShowImportDatasetModal(true)}
                    >
                      Import results
                    </button>
                  ) : undefined}
                  onConfigureRemotes={allowConfigureRemotes ? openRemoteSettings : undefined}
                  searchControl={(<label className="project-redaction-rule-field" data-help-topic="results-search">
                    <span>Search results</span>
                    <input
                      className="settings-input"
                      type="search" autoComplete="off"
                      value={search}
                      onChange={event => setSearch(event.target.value)}
                      placeholder="Find runs by name, reference or scenario…"
                    />
                  </label>)}
                  filterControls={(
                    <>
                      <label className="project-redaction-rule-field" data-help-topic="from-date"><span>Started from</span><input className="settings-input" type="date" value={fromDate} max={toDate || undefined} onInput={event => setFromDate(event.currentTarget.value)} onChange={event => setFromDate(event.currentTarget.value)} /></label>
                      <label className="project-redaction-rule-field" data-help-topic="to-date"><span>Started through</span><input className="settings-input" type="date" value={toDate} min={fromDate || undefined} onInput={event => setToDate(event.currentTarget.value)} onChange={event => setToDate(event.currentTarget.value)} /></label>
                      <label className="project-redaction-rule-field" data-help-topic="release-filter">
                        <span>Associated release</span>
                        <select
                          className="settings-input library-source-select library-release-filter"
                          value={releaseFilter}
                          onChange={event => setReleaseFilter(event.target.value)}
                        >
                          <option value="all">All releases</option>
                          {releaseFilter !== 'all' && !releaseOptions.some(option => option.value === releaseFilter) && (
                            <option value={releaseFilter}>{releaseFilter}</option>
                          )}
                          {releaseOptions.map(option => (
                            <option key={option.value} value={option.value}>{option.label}</option>
                          ))}
                        </select>
                      </label>

                      <label className="project-redaction-rule-field" data-help-topic="status-filter">
                        <span>Status</span>
                        <select className="settings-input library-source-select" value={statusFilter} onChange={event => setStatusFilter(event.target.value as StatusFilter)}>
                          <option value="all">All statuses</option>
                          <option value="complete">Complete</option>
                          <option value="stopped">Stopped by operator</option>
                          <option value="failed">Failed</option>
                          <option value="aborted">Aborted</option>
                        </select>
                      </label>
                      <label className="project-redaction-rule-field" data-help-topic="archive-filter">
                        <span>Archive state</span>
                        <select className="settings-input library-source-select" value={archiveFilter} onChange={event => setArchiveFilter(event.target.value as ArchiveFilter)}>
                          <option value="all">All archive states</option>
                          <option value="ready">Archive ready</option>
                          <option value="pending">Archive unavailable</option>
                        </select>
                      </label>
                      <label className="project-redaction-rule-field" data-help-topic="baseline-filter">
                        <span>Baseline</span>
                        <select className="settings-input library-source-select" value={baselineFilter} onChange={event => setBaselineFilter(event.target.value as BaselineFilter)}>
                          <option value="all">All runs</option>
                          <option value="pinned">Pinned baselines</option>
                        </select>
                      </label>
                    </>
                  )}
                  summaryText={resultsStatusText}
                />
                <BulkActions count={visibleSelectedIds.length} className="results-table-selection-toolbar">
                  <strong>{selectionState}</strong>
                  <button type="button" className="btn btn-secondary" onClick={runSelectedComparison} disabled={!canCompareSelected}>
                    Run comparison
                  </button>
                  <button type="button" className="btn btn-ghost" onClick={() => setSelectedIds(new Set())} disabled={visibleSelectedIds.length === 0}>
                    Clear
                  </button>
                  {canManageTests && (
                    <button type="button" className="btn btn-danger" onClick={deleteSelected} disabled={visibleSelectedIds.length === 0 || selectedDeletePending}>
                      Delete selected ({visibleSelectedIds.length})
                    </button>
                  )}
                </BulkActions>
                {resultsSourcesLoading ? (
                  <LoadingState what="result sources" />
                ) : showResultsLoadErrorCard ? (
                  <div className="empty-card results-load-error" role="alert">
                    <p>Results could not be loaded.</p>
                    <p className="empty-hint">{listError}</p>
                    <button className="btn btn-secondary" type="button" onClick={() => { void refreshLocalResults() }}>Retry</button>
                  </div>
                ) : sourceRows.length === 0 ? (
                  <EmptyState
                    title="No result sources yet."
                    hint="Run a scenario or pull a remote result for this release to populate the library."
                    action={onNavigate && canManageTests ? (
                      <a
                        className="btn btn-primary"
                        href={newTestHref}
                        onClick={event => {
                          if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                          event.preventDefault()
                          onNavigate('new-test')
                        }}
                      >
                        Create a test
                      </a>
                    ) : undefined}
                  />
                ) : filteredRows.length === 0 ? (
                  <EmptyState
                    title="No results match the current filters."
                    hint="Clear the search or filter values to bring the result sources back into view."
                    action={<button className="btn btn-secondary" type="button" onClick={resetAllResultFilters}>Reset result filters</button>}
                  />
                ) : (
                  <div
                    ref={attachResultsTableRef}
                    tabIndex={0}
                    role="region"
                    aria-label="Results table"
                    className={`workspace-table-wrap library-source-table-wrap${shouldVirtualizeRows ? ' results-virtual-table-wrap' : ''}`}
                  >
                    <table data-table-pagination="off" className="workspace-data-table library-source-table results-library-source-table">
                      <colgroup>
                        <col className="results-select-col" />
                        <col className="results-source-col" />
                        <col className="results-scenario-col" />
                        <col className="results-status-col" />
                        <col className="results-number-col" />
                        <col className="results-number-col" />
                        <col className="results-actor-col" />
                        <col className="results-started-col" />
                        <col className="results-duration-col" />
                        <col className="results-archive-col" />
                        <col className="results-actions-col" />
                      </colgroup>
                      <thead>
                        <tr>
                          <th scope="col" className="workspace-col-select results-compare-select-header">
                            <SelectAllCheckbox
                              selectedCount={visibleSelectedIds.length}
                              visibleCount={visibleSelectableIds.length}
                              ariaLabel="Select all matching local results"
                              onChange={toggleAllVisible}
                            />
                          </th>
                          <SortHeader label="Source" field="source" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-source" />
                          <SortHeader label="Run" field="name" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-name" />
                          <SortHeader label="Status" field="status" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-status" />
                          <SortHeader label="VUsers" field="total_vusers" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} numeric helpTopic="col-vusers" />
                          <SortHeader label="Groups" field="groups" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} numeric helpTopic="col-groups" />
                          <SortHeader label="Created by" field="created_by" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-created-by" />
                          <SortHeader label="Started" field="started" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-started" />
                          <SortHeader label="Elapsed" field="duration" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} numeric helpTopic="col-elapsed" />
                          <SortHeader label="Archive" field="archive" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-archive" />
                          <th scope="col" className="workspace-col-actions results-actions-column">Actions</th>
                        </tr>
                      </thead>
                      <tbody>
                        {shouldVirtualizeRows && virtualPaddingTop > 0 && (
                          <tr aria-hidden="true" className="results-virtual-spacer-row">
                            <td colSpan={11} aria-hidden="true" style={{ height: virtualPaddingTop }} />
                          </tr>
                        )}
                        {shouldVirtualizeRows
                          ? virtualRows.map(virtualRow => renderResultRow(
                            sortedRows[virtualRow.index],
                            rowVirtualizer.measureElement as (element: HTMLTableRowElement | null) => void,
                            virtualRow.index,
                          ))
                          : sortedRows.map(row => renderResultRow(row))}
                        {shouldVirtualizeRows && virtualPaddingBottom > 0 && (
                          <tr aria-hidden="true" className="results-virtual-spacer-row">
                            <td colSpan={11} aria-hidden="true" style={{ height: virtualPaddingBottom }} />
                          </tr>
                        )}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>

              {activeResultsView === 'compare' && (comparisonCards.length >= 2 || comparisonLoading || comparisonError) && (
                <div className="results-compare-card">
                  <div className="results-compare-header">
                    <div>
                      <h3 className="section-title">Run comparison</h3>
                      <p className="page-subtitle">Compare 2-{MAX_COMPARISON_RUNS} archived runs. Select the baseline below; the oldest selected run is the initial reference.</p>
                    </div>
                    <div className="results-compare-controls">
                      {comparisonCards.length >= 2 && comparisonCards.every(item => item.report) && (
                        <>
                          <label className="project-redaction-rule-field" data-help-topic="compare-baseline">
                            <span>Baseline run</span>
                            <select
                              className="settings-input"
                              value={comparisonCards[0].test.id}
                              onChange={event => setComparisonBaselineId(event.target.value)}
                            >
                              {comparisonTests.map(run => <option key={run.id} value={run.id}>{formatComparisonRunLabel(run)}</option>)}
                            </select>
                          </label>
                          {comparisonSupportsPopulations && (
                            <label className="results-compare-filter" data-help-topic="compare-population">
                              <span>Population</span>
                              <select
                                className="settings-input library-source-select"
                                value={comparePopulation}
                                onChange={event => {
                                  setComparePopulationChoice(event.target.value as MetricPopulation)
                                  setComparisonActionFilter(ALL_COMPARISON_ACTIONS)
                                  setShowAllComparisonRows(false)
                                }}
                              >
                                <option value="transaction">{populationLabels.transaction}</option>
                                <option value="action">{populationLabels.action}</option>
                              </select>
                            </label>
                          )}
                          <label className="results-compare-filter" data-help-topic="compare-action">
                            <span>{comparePopulation === 'transaction' ? 'Transaction / action' : 'Request / action'}</span>
                            <select
                              className="settings-input library-source-select"
                              value={comparisonActionFilter}
                              onChange={event => setComparisonActionFilter(event.target.value)}
                            >
                              <option value={ALL_COMPARISON_ACTIONS}>
                                {comparisonSupportsPopulations ? `${populationLabels[comparePopulation]} overview` : 'All actions'}
                              </option>
                              {comparisonActionOptions.map(action => (
                                <option key={action} value={action}>{action}</option>
                              ))}
                            </select>
                          </label>
                          {comparisonHasBrowserBreakdowns && (
                            <SegmentedControl
                              ariaLabel="Comparison breakdown mode"
                              value={comparisonBreakdown}
                              onChange={setComparisonBreakdown}
                              options={COMPARISON_BREAKDOWN_OPTIONS}
                            />
                          )}
                          {onOpenBaselineComparison && (() => {
                            const handoff = buildBaselineComparisonHandoff(
                              comparisonCards.map(card => card.test),
                              effectiveComparisonBaselineId,
                            )
                            if (!handoff) return null
                            return (
                              <a
                                className="btn btn-secondary"
                                href={baselineComparisonHrefForTest(handoff.candidate, handoff.baselineIds)}
                                onClick={event => {
                                  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                                  event.preventDefault()
                                  onOpenBaselineComparison(handoff.candidate.id, handoff.baselineIds)
                                }}
                              >
                                Open in baseline comparison
                              </a>
                            )
                          })()}
                          <button type="button" className="btn btn-secondary" onClick={exportComparison}>
                            Export CSV
                          </button>
                        </>
                      )}
                      <button type="button" className="btn btn-secondary" onClick={closeComparison}>
                        Close comparison
                      </button>
                    </div>
                  </div>

                  {comparisonLoading && <p className="results-compare-status">Loading comparison…</p>}
                  {comparisonError && <p className="results-compare-status error">{comparisonError}</p>}

                  {comparisonCards.length >= 2 && comparisonCards.every(item => item.report) && (
                    <>
                      <div className="results-compare-grid">
                        {comparisonCards.map(({ test, report }, index) => (
                          <div key={test.id} className="results-compare-panel" style={{ borderTopColor: comparisonRunColor(index), borderTopWidth: 3 }}>
                            {(() => {
                              const browserOverview = buildBrowserBreakdownData('overall', browserBreakdownSource(report))[0]
                              const browserRuntimeSummary = formatBrowserRuntimeSummary(runtimeBrowserSettings(report?.manifest.provenance?.runtime_settings))
                              const actionStats = comparisonActionFiltered ? comparisonActionsForReport(report, comparePopulation)[comparisonActionFilter] : undefined
                              const populationOverview = comparisonOverviewForReport(report, comparePopulation)
                              const cardTransactions = comparisonActionFiltered ? actionStats?.transactions ?? 0 : populationOverview?.transactions
                              const cardAvgResponseMs = comparisonActionFiltered ? actionStats?.avg_response_ms : populationOverview?.avg_response_ms
                              const cardErrorPct = comparisonActionFiltered ? actionStats?.error_pct : populationOverview?.error_pct
                              const cardPeakTPS = comparisonActionFiltered ? actionStats?.peak_tps : populationOverview?.peak_tps

                              return (
                                <>
                                  <div className="results-compare-panel-header">
                                    <div>
                                      <h4>
                                        <a
                                          className="results-compare-run-link"
                                          href={reportHrefForTest(test)}
                                          onClick={event => {
                                            if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                                            event.preventDefault()
                                            openResultReport(test.id)
                                          }}
                                        >
                                          {test.name}
                                        </a>
                                      </h4>
                                      <p>{formatDate(test.start_time || test.created_at)}</p>
                                      <span className="results-compare-run-label results-compare-run-label-inline">
                                        <span className="results-run-dot" style={{ background: comparisonRunColor(index) }} aria-hidden="true" />
                                        {index === 0 ? 'Baseline' : `Run ${index + 1}`}
                                      </span>
                                      {test.ref_key ? (
                                        <ReferenceKeyBadge value={test.ref_key} />
                                      ) : (
                                        <span className="results-run-id" title={test.id}>Run ID {formatShortRunId(test.id)}</span>
                                      )}
                                    </div>
                                    <div className="results-compare-panel-badges">
                                      <StatusBadge status={resolveStatus(test, testStatuses)} stoppedByOperator={Boolean(test.stopped_by_subject)} />
                                    </div>
                                  </div>
                                  <div className="results-compare-metrics">
                                    <div className="results-compare-metric">
                                      <span className="results-compare-label">{comparePopulation === 'transaction' && !comparisonActionFiltered ? 'Named transactions' : 'Requests / actions'}</span>
                                      <span className="results-compare-value">{cardTransactions ?? MISSING_VALUE}</span>
                                    </div>
                                    <div className="results-compare-metric">
                                      <span className="results-compare-label">Avg latency</span>
                                      <span className="results-compare-value">{cardAvgResponseMs === undefined ? MISSING_VALUE : `${cardAvgResponseMs.toFixed(1)} ms`}</span>
                                    </div>
                                    <div className="results-compare-metric">
                                      <span className="results-compare-label">Error rate</span>
                                      <span className="results-compare-value">{cardErrorPct === undefined ? MISSING_VALUE : `${formatFixed(cardErrorPct, 2)}%`}</span>
                                    </div>
                                    <div className="results-compare-metric">
                                      <span className="results-compare-label">Peak {comparePopulation === 'transaction' && !comparisonActionFiltered ? 'transaction' : 'request'} attempts/s</span>
                                      <span className="results-compare-value">{cardPeakTPS !== undefined && Number.isFinite(cardPeakTPS) ? cardPeakTPS.toFixed(1) : MISSING_VALUE}</span>
                                    </div>
                                    {!comparisonActionFiltered && (
                                      <>
                                        <div className="results-compare-metric">
                                          <span className="results-compare-label">Peak VUsers</span>
                                          <span className="results-compare-value">{report!.overview.peak_active_vusers}</span>
                                        </div>
                                        <div className="results-compare-metric">
                                          <span className="results-compare-label">CPU peak</span>
                                          <span className="results-compare-value">{formatFixed(report!.resource_peaks.cpu_process_pct, 1)}%</span>
                                        </div>
                                      </>
                                    )}
                                    {!comparisonActionFiltered && (hasBrowserOverview(report) || comparisonCards.some(item => hasBrowserOverview(item.report))) && (
                                      <>
                                        {browserRuntimeSummary && (
                                          <div className="results-compare-metric">
                                            <span className="results-compare-label">Browser runtime</span>
                                            <span className="results-compare-value">{browserRuntimeSummary}</span>
                                          </div>
                                        )}
                                        <div className="results-compare-metric">
                                          <span className="results-compare-label">Avg LCP</span>
                                          <span className="results-compare-value">{formatBrowserMetric(browserOverview?.lcp, ' ms')}</span>
                                        </div>
                                        <div className="results-compare-metric">
                                          <span className="results-compare-label">Avg INP</span>
                                          <span className="results-compare-value">{formatBrowserMetric(browserOverview?.inp, ' ms')}</span>
                                        </div>
                                      </>
                                    )}
                                  </div>
                                  {!comparisonActionFiltered && comparisonBreakdown !== 'overall' && (
                                    <BrowserComparisonBreakdownCards breakdown={comparisonBreakdown} report={report} />
                                  )}
                                </>
                              )
                            })()}
                          </div>
                        ))}
                      </div>

                      <div className="results-compare-table-wrap">
                        {browserBreakdownChartData.length > 0 && comparisonCards.length >= 2 && (
                          <BrowserBreakdownChart
                            title={browserBreakdownChartTitle}
                            copy={browserBreakdownChartCopy}
                            data={browserBreakdownChartData}
                            series={browserBreakdownChartSeries}
                            height={280}
                            segmentLabel={browserBreakdownSegmentLabel}
                          />
                        )}

                        {comparisonChartData.length > 0 && (
                          <div className="results-compare-chart-card" data-help-topic="compare-summary-curves">
                            <div className="results-compare-chart-header">
                              <div>
                                <h4 className="results-compare-chart-title">Archived summary curves</h4>
                                <p className="results-compare-chart-copy">
                                  Showing {comparisonChartMetricConfig.description}; color identifies the run. Curves use up to {ARCHIVE_CHART_MAX_SAMPLES.toLocaleString()} representative samples per run.
                                </p>
                              </div>
                              <TabList className="results-compare-metric-tabs ux-underline-tabs" role="tablist" aria-label="Comparison metric" onKeyDown={handleTabKey}>
                                {COMPARISON_CHART_METRICS.map(metric => (
                                  <button
                                    key={metric.id}
                                    type="button"
                                    role="tab"
                                    id={`results-compare-metric-tab-${metric.id}`}
                                    aria-controls="results-compare-metric-panel"
                                    aria-selected={comparisonChartMetric === metric.id}
                                    className={`ux-underline-tab${comparisonChartMetric === metric.id ? ' active' : ''}`}
                                    onClick={() => setComparisonChartMetric(metric.id)}
                                    tabIndex={(comparisonChartMetric === metric.id) ? 0 : -1}
                                  >
                                    {metric.label}
                                  </button>
                                ))}
                              </TabList>
                            </div>
                            <div id="results-compare-metric-panel" role="tabpanel" aria-labelledby={`results-compare-metric-tab-${comparisonChartMetric}`}>
                            <SeriesChartExport id="archive-comparison" title={`${comparisonChartMetricConfig.label} run comparison`} rows={comparisonChartData} axes={[{ key: "sample", label: comparisonChartUsesElapsed ? "Elapsed time (s)" : "Representative sample index", value: point => point.sample }]} series={comparisonSummarySeries.map(item => ({ key: item.dataKey, label: item.name, unit: comparisonChartMetricConfig.valueFormat === "ms" ? "ms" : comparisonChartMetricConfig.valueFormat === "percent" ? "%" : "/s" }))} context={{ runs: comparisonCards.map(card => card.test.id), sampling: `Up to ${ARCHIVE_CHART_MAX_SAMPLES} representative samples per run`, metric: comparisonChartMetric }}><ResponsiveContainer width="100%" height={260}>
                              <LineChart data={comparisonChartData} margin={{ top: 10, right: 16, bottom: 12, left: 24 }}>
                                <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" />
                                <XAxis
                                  dataKey="sample"
                                  stroke="var(--text-muted)"
                                  fontSize={11}
                                  height={42}
                                  tickFormatter={comparisonChartUsesElapsed ? (value => formatRunClock(Number(value))) : undefined}
                                  label={{ value: comparisonChartUsesElapsed ? 'Elapsed' : 'Sample', position: 'insideBottom', offset: -4, fill: 'var(--text-muted)', fontSize: 11 }}
                                />
                                <YAxis
                                  yAxisId="value"
                                  stroke="var(--text-muted)"
                                  fontSize={11}
                                  width={86}
                                  domain={comparisonChartMetric === 'sla_misses' ? [0, 100] : undefined}
                                  label={{ value: comparisonChartYAxisLabel(comparisonChartMetricConfig), angle: -90, position: 'left', fill: 'var(--text-muted)', fontSize: 11 }}
                                />
                                <Tooltip
                                  contentStyle={chartTooltipContentStyle}
                                  labelStyle={chartTooltipLabelStyle}
                                  labelFormatter={value => comparisonChartUsesElapsed ? `Elapsed ${formatRunClock(Number(value))}` : `Sample ${value}`}
                                  formatter={(value) => formatComparisonChartValue(value, comparisonChartMetricConfig.valueFormat)}
                                  isAnimationActive={false}
                                />
                                <Legend />
                                {comparisonSummarySeries.map(series => (
                                  <Line
                                    key={series.dataKey}
                                    yAxisId={series.yAxisId}
                                    type="monotone"
                                    dataKey={series.dataKey}
                                    name={series.name}
                                    stroke={series.stroke}
                                    dot={false}
                                    connectNulls
                                    isAnimationActive={false}
                                  />
                                ))}
                              </LineChart>
                            </ResponsiveContainer></SeriesChartExport>
                            </div>
                          </div>
                        )}

                        <div className="workspace-table-wrap results-compare-matrix-wrap">
                          <table data-table-pagination="off" className="workspace-data-table results-compare-table">
                            <thead>
                              <tr>
                                <th scope="col">
                                  <span>{comparePopulation === 'transaction' ? 'Transaction' : 'Action'}</span>
                                  <span className="results-compare-col-sub">{comparisonTableMetricLabel(comparisonChartMetric)}</span>
                                </th>
                                {comparisonCards.map(({ test }, index) => (
                                  <th key={test.id} scope="col" className="num">
                                    <span className="results-compare-run-label results-compare-run-label-inline">
                                      <span className="results-run-dot" style={{ background: comparisonRunColor(index) }} aria-hidden="true" />
                                      {formatComparisonRunLabel(test)}
                                    </span>
                                    <span className="results-compare-col-sub">{index === 0 ? 'Baseline' : 'Delta vs baseline'}</span>
                                  </th>
                                ))}
                              </tr>
                            </thead>
                            <tbody>
                              {visibleComparisonActionRows.map(row => (
                                <tr key={row.name}>
                                  <td className="cell-name">{row.name}</td>
                                  {row.runs.map(run => (
                                    <td key={`${row.name}-${run.test.id}`} className="num">
                                      <div className="results-compare-matrix-cell">
                                        <span className="results-compare-matrix-primary">
                                          {formatComparisonTableMetricValue(run.metricValue, comparisonChartMetric)}
                                        </span>
                                        {!run.isBaseline && (
                                          <span className={`results-compare-matrix-delta ${comparisonTableDeltaClass(run.metricDelta, comparisonChartMetric)}`}>
                                            {formatComparisonTableDelta(run.metricDelta, comparisonChartMetric)}
                                          </span>
                                        )}
                                        <span className="results-compare-matrix-meta">
                                          {`${run.stats?.errors || 0} ${run.stats?.errors === 1 ? 'error' : 'errors'}`}
                                        </span>
                                      </div>
                                    </td>
                                  ))}
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        </div>
                        {comparisonActionRows.length > DEFAULT_COMPARISON_ROWS && (
                          <div className="settings-inline-actions">
                            <button
                              type="button"
                              className="btn btn-ghost btn-sm"
                              onClick={() => setShowAllComparisonRows(current => !current)}
                            >
                              {showAllComparisonRows
                                ? `Show top ${DEFAULT_COMPARISON_ROWS} deltas`
                                : `Show all ${comparisonActionRows.length} ${comparePopulation === 'transaction' ? 'transactions' : 'requests'}`}
                            </button>
                          </div>
                        )}
                      </div>
                    </>
                  )}
                </div>
              )}
            </div>
          </div>

          <WorkspaceCompanionRail
            storagePrefix="apexload.results"
            ariaLabel="Results inspector and contextual help"
            testId="results-right-rail"
            panelName="run details & contextual help panel"
            collapsedLabel="Details & help"
            collapsed={resultsRailState.collapsed}
            onToggleCollapsed={resultsRailState.toggleCollapsed}
            detailsFocusTrigger={resultsRailState.detailsFocusTrigger}
            helpFocusTrigger={resultsRailState.helpFocusTrigger}
            defaultHelpTopic={getResultsHelpTopic(null, helpAccessOptions)}
            activeHelpTopic={getResultsHelpTopic(selectedHelpTarget?.key, helpAccessOptions)}
            onClearHelpTopic={() => setSelectedHelpTarget(null)}
            currentHash={resolvedRouteHash}
            detailsEmptyTitle="Select a run to inspect"
            detailsEmptyHint="Click any run row to inspect its SLA verdict, script groups, generator shards, archive status, and activity."
            detailsSlot={inspectedRow ? (() => {
              const inspectedItem = inspectedRow.item
              const inspectedTest = inspectedRow.test
              const inspectedPushItem = inspectedItem ?? (inspectedTest ? catalogItemForTest(inspectedTest) : undefined)
              const inspectedHostItem = inspectedRow.source === 'Local' && (inspectedItem || inspectedTest)
                ? hostItemForLocal(inspectedItem?.id || inspectedTest!.id)
                : undefined
              const inspectedPullDest = inspectedRow.source === 'Remote'
                ? {
                    applicationId: activeApplication?.id,
                    releaseId: inspectedRow.releaseId ? localReleaseByRemoteId.get(inspectedRow.releaseId) : undefined,
                  }
                : {
                    applicationId: inspectedRow.applicationId || activeApplication?.id,
                    releaseId: inspectedRow.releaseId || activeRelease?.id,
                  }
              const inspectedBlockedReason = inspectedItem
                ? transferBlockReasonForItem(inspectedItem, inspectedPullDest)
                : actionBlockedReason
              return (
                <ResultsDetailsPanel
                  row={inspectedRow}
                  pushItem={inspectedPushItem}
                  applicationName={activeApplication?.name}
                  releaseName={inspectedRow.releaseName || (inspectedRow.releaseId === activeRelease?.id ? activeRelease?.name : undefined)}
                  resolvedStatus={inspectedTest ? testOutcomeStatus(resolveStatus(inspectedTest, testStatuses), Boolean(inspectedTest.stopped_by_subject)) : inspectedRow.status}
                  isSelectedForCompare={Boolean(inspectedTest && selectedIds.has(inspectedTest.id))}
                  canSelectForCompare={Boolean(inspectedTest?.archive)}
                  deleting={Boolean(inspectedTest && deletingResultIds.has(inspectedTest.id))}
                  exportingDataset={Boolean(inspectedTest && exportingDatasetId === inspectedTest.id)}
                  canManageTests={canManageTests}
                  hostItem={inspectedHostItem}
                  remoteItemHref={inspectedRow.source === 'Remote' && inspectedItem ? remoteItemHref(inspectedItem) : undefined}
                  currentHash={resolvedRouteHash}
                  federationActionBlocked={Boolean(inspectedBlockedReason)}
                  federationActionBlockedReason={inspectedBlockedReason}
                  pullDestination={inspectedPullDest}
                  onOpenReport={openResultReport}
                  onOpenBaselineComparison={onOpenBaselineComparison}
                  baselineIdsForComparison={inspectedTest ? pinnedBaselineIdsForTest(inspectedTest.id) : undefined}
                  onExportDataset={test => { void exportDatasetForTest(test) }}
                  onOpenCommandCenter={onOpenCommandCenter}
                  onEditScript={onEditScript}
                  onOpenScenario={onOpenScenario}
                  onToggleCompare={toggleCompareById}
                  onToggleBaselinePin={test => { void toggleBaselinePinByTest(test) }}
                  onDelete={test => { void deleteResult(test) }}
                  onPushLocal={item => { void pushLocalItem(item) }}
                  onPullRemote={(item, dest) => { void pullRemoteItem(item, dest) }}
                  onCompareFederation={(localId, host) => { void compareItems(localId, host) }}
                />
              )
            })() : selectedTests.length >= 2 ? (() => {
              const preferredPinId = selectedArchivedTests.find(test => test.baseline_pinned)?.id || ''
              const selectionHandoff = onOpenBaselineComparison
                ? buildBaselineComparisonHandoff(selectedArchivedTests, preferredPinId)
                : null
              return (
                <div className="settings-companion-card results-selection-summary-card" data-testid="results-selection-summary">
                  <div className="settings-companion-card-header">
                    <div className="settings-companion-card-heading">
                      <h3 className="settings-companion-eyebrow">Multi-run selection</h3>
                      <strong>{`Comparison selection (${selectedTests.length} runs)`}</strong>
                    </div>
                  </div>
                  <p className="settings-help-copy">{selectionState}</p>
                  <div className="settings-inline-actions results-details-primary-actions">
                    <button
                      type="button"
                      className="btn btn-sm btn-primary"
                      disabled={!canCompareSelected}
                      onClick={runSelectedComparison}
                    >
                      Compare selected
                    </button>
                    {selectionHandoff && onOpenBaselineComparison && (
                      <a
                        className="btn btn-sm btn-secondary"
                        href={baselineComparisonHrefForTest(selectionHandoff.candidate, selectionHandoff.baselineIds)}
                        onClick={event => {
                          if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                          event.preventDefault()
                          onOpenBaselineComparison(selectionHandoff.candidate.id, selectionHandoff.baselineIds)
                        }}
                      >
                        Open in baseline comparison
                      </a>
                    )}
                  </div>
                  <ul className="workspace-details-list">
                    {selectedTests.map(test => (
                      <li key={test.id} className="workspace-details-list-item">
                        <div className="workspace-details-list-main">
                          <strong>{test.name}</strong>
                          <span>
                            {[
                              test.ref_key || formatShortRunId(test.id),
                              test.baseline_pinned ? 'Pinned baseline' : '',
                              test.archive ? 'Archive ready' : 'Archive unavailable',
                            ].filter(Boolean).join(' · ')}
                          </span>
                        </div>
                        <button
                          type="button"
                          className="btn btn-sm btn-ghost"
                          aria-label={`Remove ${test.name} from selection`}
                          onClick={() => toggleCompareById(test.id)}
                        >
                          Remove
                        </button>
                      </li>
                    ))}
                  </ul>
                </div>
              )
            })() : null}
          />
        </div>
      </div>
      {showImportDatasetModal && libraryProjectId && (
        <ImportRunDatasetModal
          projectId={libraryProjectId}
          projectName={activeProjectName}
          applicationId={activeApplication.id}
          applicationName={activeApplication.name}
          releaseId={activeRelease?.id}
          releaseName={activeRelease?.name}
          onClose={() => setShowImportDatasetModal(false)}
          onImport={datasetApi.importTestDataset}
          onImported={() => {
            void refreshLocalResults()
          }}
          onOpenReport={openResultReport}
        />
      )}
    </div>
  )
}

export default memo(ResultsPage)
