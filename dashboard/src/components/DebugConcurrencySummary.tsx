import { useEffect, useMemo, useRef, useState } from 'react'
import {
  Bar,
  CartesianGrid,
  ComposedChart,
  Legend,
  Line,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { metricHeader } from '../metricLabels'
import type {
  ScriptDebugConcurrencyErrorGroup,
  ScriptDebugConcurrencyMetricRow,
  ScriptDebugConcurrencyOptions,
  ScriptDebugConcurrencySummary,
} from '../types/replay'
import { formatDateTime } from '../utils/dateTime'
import { chartTooltipContentStyle, chartTooltipLabelStyle, preserveChartItemOrder } from './chartTooltipTheme'
import { formatConcurrencyVUserLabel } from './debugConcurrencyModel'
import type { DebugCompletionSnapshot } from './debugCompletionModel'
import {
  buildConcurrencyHeadlineFacts,
  buildConcurrencyNotices,
  buildConcurrencyTimelineSeries,
  concurrencyCaveatItems,
  concurrencyOutcomeTone,
  concurrencyVUserStatus,
  findConcurrencyOnlyFailures,
  formatConcurrencyOutcomeLabel,
  formatSummaryBytes,
  hasApproximatePercentiles,
  metricRowErrorPct,
  resolveErrorGroupSampleIndex,
  sortConcurrencyErrorGroups,
  sortConcurrencyMetricRows,
  sortConcurrencyVUserRows,
  type ConcurrencyErrorSortKey,
  type ConcurrencyMetricSortKey,
  type ConcurrencySummaryTab,
  type ConcurrencyVUserSortKey,
  type SortDirection,
} from './debugConcurrencySummaryModel'
import type { DebugRunRecord } from './debuggerExperience'
import DebugLoadComparisonPanel, { type DebugLoadComparisonSource } from './DebugLoadComparisonPanel'
import ExportableChart from './ExportableChart'
import PercentileQualityMark from './PercentileQualityMark'
import { formatMs, formatMsValue, formatNumber, formatPct } from './runReport/runReportModel'
import TabList from './ux/TabList'
import {
  DebugSavedRunBanner,
  DebugSaveRunForm,
  DebugSaveRunTrigger,
  type DebugSavedRunBannerData,
  type DebugSaveRunConfig,
} from './DebugSaveRunControl'
import { shouldAutoFocusSummaryHeading } from './savedDebugRunModel'
import './DebugCompletionSummary.css'
import './DebugConcurrencySummary.css'

export interface DebugConcurrencySummaryProps {
  snapshot: DebugCompletionSnapshot
  summary: ScriptDebugConcurrencySummary
  stale: boolean
  readOnlySaved?: boolean
  runtimeVariablesUnavailable?: boolean
  saveRun?: DebugSaveRunConfig | null
  savedRun?: DebugSavedRunBannerData | null
  loadComparison?: DebugLoadComparisonSource
  runHistory?: readonly DebugRunRecord[]
  currentContentFingerprint?: string
  onRerun?: (config: ScriptDebugConcurrencyOptions) => Promise<void> | void
  onEditAndRun?: (config: ScriptDebugConcurrencyOptions) => void
  onOpenTimeline: (vuserId?: number) => void
  onFilterVUsersLogs: (vuserIds: number[]) => void
  onSelectEvent: (index: number) => void
  onExportJSON: () => Promise<void> | void
  onExportCSV: () => Promise<void> | void
  onDownloadHAR?: () => Promise<void>
  onDownloadLog?: () => Promise<void> | void
  onReturnToDebugger?: () => void
}

function SortableHeaderCell<K extends string>({
  label,
  sortKey,
  activeKey,
  direction,
  onSort,
  numeric = false,
}: {
  label: string
  sortKey: K
  activeKey: K
  direction: SortDirection
  onSort: (key: K) => void
  numeric?: boolean
}) {
  const isSorted = activeKey === sortKey
  return (
    <th
      scope="col"
      className={numeric ? 'num' : undefined}
      aria-sort={isSorted ? (direction === 'asc' ? 'ascending' : 'descending') : undefined}
    >
      <button type="button" className="run-report-table-sort" onClick={() => onSort(sortKey)}>
        <span>{label}</span>
        {isSorted && <span aria-hidden="true">{direction === 'asc' ? ' ↑' : ' ↓'}</span>}
      </button>
    </th>
  )
}

function MetricTableSection({
  title,
  tableAriaLabel,
  caption,
  rows,
  includeBytes,
  filterValue,
  onFilterChange,
  filterLabel,
  filterPlaceholder,
  emptyMessage,
}: {
  title: string
  tableAriaLabel: string
  caption: string
  rows: readonly ScriptDebugConcurrencyMetricRow[]
  includeBytes?: boolean
  filterValue: string
  onFilterChange: (next: string) => void
  filterLabel: string
  filterPlaceholder: string
  emptyMessage: string
}) {
  const [sortKey, setSortKey] = useState<ConcurrencyMetricSortKey>('count')
  const [sortDir, setSortDir] = useState<SortDirection>('desc')

  const toggleSort = (nextKey: ConcurrencyMetricSortKey) => {
    if (sortKey === nextKey) {
      setSortDir(prev => (prev === 'asc' ? 'desc' : 'asc'))
      return
    }
    setSortKey(nextKey)
    setSortDir(nextKey === 'name' || nextKey === 'phase' ? 'asc' : 'desc')
  }

  const filteredAndSorted = useMemo(() => {
    const query = filterValue.trim().toLowerCase()
    const filtered = query
      ? rows.filter(row => row.name.toLowerCase().includes(query) || row.phase.toLowerCase().includes(query))
      : rows
    return sortConcurrencyMetricRows(filtered, sortKey, sortDir)
  }, [filterValue, rows, sortDir, sortKey])

  const sketchPresent = useMemo(() => hasApproximatePercentiles(filteredAndSorted), [filteredAndSorted])

  return (
    <div className="concurrency-summary-panel-body">
      <div className="concurrency-summary-toolbar">
        <label className="concurrency-summary-filter">
          <span>{filterLabel}</span>
          <input
            type="search"
            autoComplete="off"
            value={filterValue}
            placeholder={filterPlaceholder}
            onChange={event => onFilterChange(event.target.value)}
          />
        </label>
        <p className="concurrency-summary-table-status" role="status">
          {rows.length === 0
            ? emptyMessage
            : `${formatNumber(filteredAndSorted.length)} of ${formatNumber(rows.length)} ${title.toLowerCase()} shown · sorted by ${sortKey.replace(/_/g, ' ')} (${sortDir})`}
        </p>
      </div>

      {sketchPresent && (
        <p className="concurrency-summary-table-status">
          Values marked with ≈ are approximate percentiles computed from a merged duration sketch within 0.5% of rank.
        </p>
      )}

      {rows.length > 0 && (
        <div className="run-report-table-wrap" role="region" tabIndex={0} aria-label={tableAriaLabel}>
          <table className="run-report-table">
            <caption className="sr-only">{caption}</caption>
            <thead>
              <tr>
                <SortableHeaderCell label="Name" sortKey="name" activeKey={sortKey} direction={sortDir} onSort={toggleSort} />
                <SortableHeaderCell label="Phase" sortKey="phase" activeKey={sortKey} direction={sortDir} onSort={toggleSort} />
                <SortableHeaderCell label="Count" sortKey="count" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label="Failed" sortKey="failures" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label="Interrupted" sortKey="interrupted" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label={metricHeader('errorRate')} sortKey="error_rate" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label="Min (ms)" sortKey="min_ms" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label={metricHeader('avg')} sortKey="avg_ms" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label={metricHeader('p50')} sortKey="p50_ms" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label={metricHeader('p90')} sortKey="p90_ms" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label={metricHeader('p95')} sortKey="p95_ms" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label={metricHeader('p99')} sortKey="p99_ms" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                <SortableHeaderCell label="Max (ms)" sortKey="max_ms" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                {includeBytes && (
                  <SortableHeaderCell label="Bytes" sortKey="bytes" activeKey={sortKey} direction={sortDir} onSort={toggleSort} numeric />
                )}
              </tr>
            </thead>
            <tbody>
              {filteredAndSorted.length === 0 ? (
                <tr>
                  <td colSpan={includeBytes ? 14 : 13} className="debug-summary-issues-empty">
                    No matching rows.
                  </td>
                </tr>
              ) : (
                filteredAndSorted.map(row => (
                  <tr key={`${row.phase}:${row.name}`}>
                    <td>
                      <strong>{row.name}</strong>
                      {row.error_breakdown && Object.keys(row.error_breakdown).length > 0 && (
                        <div className="concurrency-error-breakdown">
                          {Object.entries(row.error_breakdown).map(([errClass, count]) => (
                            <span key={errClass} className="concurrency-error-chip">
                              {errClass}: {formatNumber(count)}
                            </span>
                          ))}
                        </div>
                      )}
                    </td>
                    <td>{row.phase || 'action'}</td>
                    <td className="num">{formatNumber(row.count)}</td>
                    <td className="num">{formatNumber(row.failures)}</td>
                    <td className="num">{formatNumber(row.interrupted)}</td>
                    <td className="num">{formatPct(metricRowErrorPct(row))}</td>
                    <td className="num">{formatMsValue(row.min_ms)}</td>
                    <td className="num">{formatMsValue(row.avg_ms)}</td>
                    <td className="num">
                      <PercentileQualityMark quality={row.percentile_quality} value={row.p50_ms} />
                      {formatMsValue(row.p50_ms)}
                    </td>
                    <td className="num">
                      <PercentileQualityMark quality={row.percentile_quality} value={row.p90_ms} />
                      {formatMsValue(row.p90_ms)}
                    </td>
                    <td className="num">
                      <PercentileQualityMark quality={row.percentile_quality} value={row.p95_ms} />
                      {formatMsValue(row.p95_ms)}
                    </td>
                    <td className="num">
                      <PercentileQualityMark quality={row.percentile_quality} value={row.p99_ms} />
                      {formatMsValue(row.p99_ms)}
                    </td>
                    <td className="num">{formatMsValue(row.max_ms)}</td>
                    {includeBytes && <td className="num">{formatSummaryBytes(row.bytes)}</td>}
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}

export default function DebugConcurrencySummary({
  snapshot,
  summary,
  stale,
  readOnlySaved = false,
  runtimeVariablesUnavailable = false,
  saveRun,
  savedRun,
  loadComparison,
  runHistory = [],
  currentContentFingerprint,
  onRerun,
  onEditAndRun,
  onOpenTimeline,
  onFilterVUsersLogs,
  onSelectEvent,
  onExportJSON,
  onExportCSV,
  onDownloadHAR,
  onDownloadLog,
  onReturnToDebugger,
}: DebugConcurrencySummaryProps) {
  const headingRef = useRef<HTMLHeadingElement>(null)
  const [activeTab, setActiveTab] = useState<ConcurrencySummaryTab>('overview')
  const [busyAction, setBusyAction] = useState<'' | 'json' | 'csv' | 'har' | 'log' | 'rerun'>('')
  const [actionError, setActionError] = useState('')
  const propSavedName = saveRun?.savedRunName ?? null
  const [saveFormOpen, setSaveFormOpen] = useState(false)
  const [savedName, setSavedName] = useState<string | null>(null)
  const [prevPropSavedName, setPrevPropSavedName] = useState<string | null>(propSavedName)
  if (prevPropSavedName !== propSavedName) {
    setPrevPropSavedName(propSavedName)
    if (!propSavedName && savedName) {
      setSavedName(null)
      setSaveFormOpen(false)
    }
  }
  const resolvedSavedName = propSavedName || savedName
  const isSavedView = Boolean(readOnlySaved || savedRun)
  const [txFilter, setTxFilter] = useState('')
  const [reqFilter, setReqFilter] = useState('')
  const [vuserSortKey, setVUserSortKey] = useState<ConcurrencyVUserSortKey>('vuser_id')
  const [vuserSortDir, setVUserSortDir] = useState<SortDirection>('asc')
  const [errSortKey, setErrSortKey] = useState<ConcurrencyErrorSortKey>('count')
  const [errSortDir, setErrSortDir] = useState<SortDirection>('desc')

  useEffect(() => {
    if (shouldAutoFocusSummaryHeading(headingRef.current, headingRef.current?.closest('section') ?? null)) {
      headingRef.current?.focus()
    }
  }, [snapshot.key])

  const retainedEvents = useMemo(
    () => (snapshot.report?.events?.length ? snapshot.report.events : snapshot.session.events) || [],
    [snapshot.report?.events, snapshot.session.events],
  )
  const headlineFacts = useMemo(() => buildConcurrencyHeadlineFacts(summary), [summary])
  const notices = useMemo(() => buildConcurrencyNotices(summary), [summary])
  const caveats = useMemo(() => concurrencyCaveatItems(summary), [summary])
  const outcomeLabel = formatConcurrencyOutcomeLabel(summary.outcome)
  const outcomeTone = concurrencyOutcomeTone(summary.outcome)
  const outcomeReasons = summary.outcome_reasons?.filter(Boolean) || []
  const txRows = summary.transactions || []
  const reqRows = summary.requests || []
  const vuserRows = useMemo(() => summary.vuser_rows || [], [summary.vuser_rows])
  const errorGroups = useMemo(() => summary.error_groups || [], [summary.error_groups])
  const timelineSeries = useMemo(() => buildConcurrencyTimelineSeries(summary.timeline), [summary.timeline])
  const timelineHasSketch = useMemo(() => hasApproximatePercentiles(timelineSeries), [timelineSeries])
  const concurrencyOnly = useMemo(
    () => findConcurrencyOnlyFailures({
      summary,
      currentContentFingerprint,
      currentContentHash: summary.content_hash,
      currentScriptRevision: summary.content_revision,
      currentEvents: retainedEvents,
      history: runHistory,
    }),
    [currentContentFingerprint, retainedEvents, runHistory, summary],
  )

  const sortedVUsers = useMemo(
    () => sortConcurrencyVUserRows(vuserRows, vuserSortKey, vuserSortDir),
    [vuserRows, vuserSortDir, vuserSortKey],
  )
  const sortedErrors = useMemo(
    () => sortConcurrencyErrorGroups(errorGroups, errSortKey, errSortDir),
    [errSortDir, errSortKey, errorGroups],
  )

  const toggleVUserSort = (key: ConcurrencyVUserSortKey) => {
    if (vuserSortKey === key) setVUserSortDir(prev => (prev === 'asc' ? 'desc' : 'asc'))
    else {
      setVUserSortKey(key)
      setVUserSortDir(key === 'vuser_id' || key === 'status' ? 'asc' : 'desc')
    }
  }

  const toggleErrorSort = (key: ConcurrencyErrorSortKey) => {
    if (errSortKey === key) setErrSortDir(prev => (prev === 'asc' ? 'desc' : 'asc'))
    else {
      setErrSortKey(key)
      setErrSortDir(key === 'action' || key === 'class' || key === 'phase' ? 'asc' : 'desc')
    }
  }

  const runAsyncAction = async (kind: 'json' | 'csv' | 'har' | 'log' | 'rerun', fn: () => Promise<void> | void) => {
    setBusyAction(kind)
    setActionError('')
    try {
      await fn()
    } catch (cause: unknown) {
      setActionError(cause instanceof Error && cause.message ? cause.message : 'Action failed.')
    } finally {
      setBusyAction('')
    }
  }

  const resolvedActiveTab = activeTab === 'load-comparison' && !loadComparison ? 'overview' : activeTab
  const har = snapshot.session.har
  const startedLabel = summary.started_at
    ? formatDateTime(summary.started_at)
    : snapshot.session.started_at
      ? formatDateTime(snapshot.session.started_at)
      : 'Not recorded'

  return (
    <section
      className="concurrency-debug-summary"
      aria-label="Multi-VUser debug run summary"
      data-testid="concurrency-debug-summary"
    >
      <header className="debug-summary-heading">
        <div>
          <div className="concurrency-summary-title-row">
            <h2 ref={headingRef} tabIndex={-1}>Debug summary</h2>
            <span className={`concurrency-outcome-pill ${outcomeTone}`}>{outcomeLabel}</span>
            {snapshot.draft && <span className="ux-type-chip">Draft</span>}
            {isSavedView && <span className="ux-type-chip">Saved run</span>}
          </div>
          <p className="concurrency-summary-subtitle" role="status">
            {summary.script_name || snapshot.scriptName || 'Script'} · {summary.vusers.planned} VUsers · Started {startedLabel}
          </p>
        </div>

        <div className="debug-summary-actions">
          {!isSavedView && onRerun && (
            <button
              type="button"
              className="btn btn-primary"
              disabled={Boolean(busyAction)}
              onClick={() => void runAsyncAction('rerun', () => onRerun(summary.config))}
            >
              {busyAction === 'rerun' ? 'Starting…' : 'Re-run'}
            </button>
          )}
          {!isSavedView && onEditAndRun && (
            <button
              type="button"
              className="btn btn-secondary"
              disabled={Boolean(busyAction)}
              onClick={() => onEditAndRun(summary.config)}
            >
              Edit &amp; run
            </button>
          )}
          <button
            type="button"
            className="btn btn-secondary"
            disabled={Boolean(busyAction)}
            onClick={() => void runAsyncAction('json', onExportJSON)}
          >
            {busyAction === 'json' ? 'Exporting…' : 'Export JSON'}
          </button>
          <button
            type="button"
            className="btn btn-secondary"
            disabled={Boolean(busyAction)}
            onClick={() => void runAsyncAction('csv', onExportCSV)}
          >
            {busyAction === 'csv' ? 'Exporting…' : 'Export CSV'}
          </button>
          {!isSavedView && saveRun && (
            <DebugSaveRunTrigger
              saveRun={saveRun}
              formOpen={saveFormOpen}
              onToggleForm={() => setSaveFormOpen(prev => !prev)}
              savedName={resolvedSavedName}
            />
          )}
          {!isSavedView && onDownloadHAR && (
            <button
              type="button"
              className="btn btn-secondary"
              disabled={Boolean(busyAction) || !har?.available}
              title={!har?.available ? (har?.reason || 'HAR export unavailable for this session') : 'Download HAR capture'}
              onClick={() => void runAsyncAction('har', onDownloadHAR)}
            >
              {busyAction === 'har' ? 'Downloading…' : 'Download HAR'}
            </button>
          )}
          {!isSavedView && onDownloadLog && (
            <button
              type="button"
              className="btn btn-secondary"
              disabled={Boolean(busyAction)}
              onClick={() => void runAsyncAction('log', onDownloadLog)}
            >
              {busyAction === 'log' ? 'Downloading…' : 'Download log'}
            </button>
          )}
          {onReturnToDebugger && (
            <button type="button" className="btn btn-ghost" onClick={onReturnToDebugger}>
              Return to debugger
            </button>
          )}
        </div>
      </header>

      {savedRun && <DebugSavedRunBanner savedRun={savedRun} />}
      {!savedRun && saveRun && !saveRun.canSave && saveRun.disabledReason && (
        <p className="debug-save-disabled-note" role="status">{saveRun.disabledReason}</p>
      )}
      {!savedRun && saveRun && saveRun.canSave && saveFormOpen && !resolvedSavedName && (
        <DebugSaveRunForm
          saveRun={saveRun}
          onCancel={() => setSaveFormOpen(false)}
          onSaved={name => {
            setSavedName(name)
            setSaveFormOpen(false)
          }}
        />
      )}

      {actionError && <p role="alert" className="error-message">{actionError}</p>}

      {outcomeReasons.length > 0 && (
        <ul className="concurrency-summary-reasons" aria-label="Outcome reasons">
          {outcomeReasons.map((reason, idx) => (
            <li key={`${idx}:${reason}`}>{reason}</li>
          ))}
        </ul>
      )}

      <dl className="debug-summary-facts">
        {headlineFacts.map(fact => (
          <div key={fact.label}>
            <dt>{fact.label}</dt>
            <dd title={fact.title || fact.value}>{fact.value}</dd>
          </div>
        ))}
      </dl>

      <div className="concurrency-summary-notices">
        {stale && (
          <p className="warning-message">
            These results describe an earlier draft. Start a new run from the Debug menu to check your current changes.
          </p>
        )}
        {runtimeVariablesUnavailable && (
          <p className="warning-message" role="status">
            Runtime variable values were unavailable or omitted for this session.
          </p>
        )}
        {notices.reconciliation && (
          <div
            role={notices.reconciliation.severity === 'error' ? 'alert' : 'status'}
            className={notices.reconciliation.severity === 'error' ? 'error-message' : 'warning-message'}
          >
            <strong>{notices.reconciliation.title}</strong> {notices.reconciliation.detail}
          </div>
        )}
        {notices.errorsTruncated && (
          <p className="warning-message" role="status">
            Error group table truncated at its cap; remaining failures are folded into the overflow group.
          </p>
        )}
        <p className={`concurrency-summary-evidence-notice ${notices.evidence.incomplete ? 'incomplete' : ''}`} role="status">
          <strong>{notices.evidence.headline}</strong>
          <small>{notices.evidence.detail}</small>
        </p>
        {notices.warnings.map((warning, idx) => (
          <p key={`${idx}:${warning}`} className="warning-message">{warning}</p>
        ))}
      </div>

      <details className="concurrency-caveats">
        <summary>How to read this</summary>
        <ul>
          {caveats.map((item, idx) => (
            <li key={`${idx}:${item}`}>{item}</li>
          ))}
        </ul>
      </details>

      <TabList className="debug-summary-tabs ux-underline-tabs" aria-label="Debug summary sections">
        <button
          type="button"
          role="tab"
          id="concurrency-summary-tab-overview"
          aria-selected={resolvedActiveTab === 'overview'}
          aria-controls="concurrency-summary-panel-overview"
          tabIndex={resolvedActiveTab === 'overview' ? 0 : -1}
          className={`debug-summary-tab ux-underline-tab ${resolvedActiveTab === 'overview' ? 'active' : ''}`}
          onClick={() => setActiveTab('overview')}
        >
          <span>Overview</span>
        </button>
        <button
          type="button"
          role="tab"
          id="concurrency-summary-tab-transactions"
          aria-selected={resolvedActiveTab === 'transactions'}
          aria-controls="concurrency-summary-panel-transactions"
          tabIndex={resolvedActiveTab === 'transactions' ? 0 : -1}
          className={`debug-summary-tab ux-underline-tab ${resolvedActiveTab === 'transactions' ? 'active' : ''}`}
          onClick={() => setActiveTab('transactions')}
        >
          <span>Transactions</span>
          <span className="debug-summary-tab-badge">{txRows.length}</span>
        </button>
        <button
          type="button"
          role="tab"
          id="concurrency-summary-tab-requests"
          aria-selected={resolvedActiveTab === 'requests'}
          aria-controls="concurrency-summary-panel-requests"
          tabIndex={resolvedActiveTab === 'requests' ? 0 : -1}
          className={`debug-summary-tab ux-underline-tab ${resolvedActiveTab === 'requests' ? 'active' : ''}`}
          onClick={() => setActiveTab('requests')}
        >
          <span>Requests</span>
          <span className="debug-summary-tab-badge">{reqRows.length}</span>
        </button>
        <button
          type="button"
          role="tab"
          id="concurrency-summary-tab-vusers"
          aria-selected={resolvedActiveTab === 'vusers'}
          aria-controls="concurrency-summary-panel-vusers"
          tabIndex={resolvedActiveTab === 'vusers' ? 0 : -1}
          className={`debug-summary-tab ux-underline-tab ${resolvedActiveTab === 'vusers' ? 'active' : ''}`}
          onClick={() => setActiveTab('vusers')}
        >
          <span>VUsers</span>
          <span className="debug-summary-tab-badge">{vuserRows.length || summary.vusers.planned}</span>
        </button>
        <button
          type="button"
          role="tab"
          id="concurrency-summary-tab-errors"
          aria-selected={resolvedActiveTab === 'errors'}
          aria-controls="concurrency-summary-panel-errors"
          tabIndex={resolvedActiveTab === 'errors' ? 0 : -1}
          className={`debug-summary-tab ux-underline-tab ${resolvedActiveTab === 'errors' ? 'active' : ''}`}
          onClick={() => setActiveTab('errors')}
        >
          <span>Errors</span>
          {errorGroups.length > 0 && <span className="debug-summary-tab-badge">{errorGroups.length}</span>}
        </button>
        <button
          type="button"
          role="tab"
          id="concurrency-summary-tab-timeline"
          aria-selected={resolvedActiveTab === 'timeline'}
          aria-controls="concurrency-summary-panel-timeline"
          tabIndex={resolvedActiveTab === 'timeline' ? 0 : -1}
          className={`debug-summary-tab ux-underline-tab ${resolvedActiveTab === 'timeline' ? 'active' : ''}`}
          onClick={() => setActiveTab('timeline')}
        >
          <span>Timeline</span>
        </button>
        {loadComparison && (
          <button
            type="button"
            role="tab"
            id="concurrency-summary-tab-load-comparison"
            aria-selected={resolvedActiveTab === 'load-comparison'}
            aria-controls="concurrency-summary-panel-load-comparison"
            tabIndex={resolvedActiveTab === 'load-comparison' ? 0 : -1}
            className={`debug-summary-tab ux-underline-tab ${resolvedActiveTab === 'load-comparison' ? 'active' : ''}`}
            onClick={() => setActiveTab('load-comparison')}
          >
            <span>Debug vs load</span>
          </button>
        )}
      </TabList>

      <div
        role="tabpanel"
        id="concurrency-summary-panel-overview"
        aria-labelledby="concurrency-summary-tab-overview"
        hidden={resolvedActiveTab !== 'overview'}
        className="concurrency-summary-tabpanel"
      >
        {resolvedActiveTab === 'overview' && (
          <div className="concurrency-summary-panel-body">
            {concurrencyOnly.items.length > 0 && (
              <section className="concurrency-only-failures" aria-label="Fails only under concurrency">
                <h3>Fails only under concurrency</h3>
                <p>
                  Passed in the latest single-VUser run of the same script content ({formatDateTime(concurrencyOnly.baselineRun?.report.started_at || '')}), failed here under {summary.vusers.planned} VUsers.
                </p>
                <ul className="concurrency-only-list">
                  {concurrencyOnly.items.map((item, idx) => (
                    <li key={`${item.phase}:${item.action}:${item.message}:${idx}`} className="concurrency-only-item">
                      <div>
                        <strong>{item.action}</strong> ({item.phase}) · {formatNumber(item.count)} {item.count === 1 ? 'failure' : 'failures'} — {item.message}
                        {item.vusersAffected.length > 0 && (
                          <span> · VUsers: {item.vusersAffected.map(id => formatConcurrencyVUserLabel(id)).join(', ')}</span>
                        )}
                      </div>
                      <div className="concurrency-row-actions">
                        {item.sampleEventIndex != null && (
                          <button type="button" className="btn btn-sm btn-secondary" onClick={() => onSelectEvent(item.sampleEventIndex!)}>
                            Inspect sample
                          </button>
                        )}
                        {item.vusersAffected.length > 0 && (
                          <button type="button" className="btn btn-sm btn-ghost" onClick={() => onFilterVUsersLogs(item.vusersAffected)}>
                            Filter logs
                          </button>
                        )}
                      </div>
                    </li>
                  ))}
                </ul>
              </section>
            )}

            <div className="concurrency-overview-cards">
              <section className="concurrency-overview-card" aria-label="Volume totals">
                <h3>Volume</h3>
                <dl>
                  <dt>Requests</dt><dd>{formatNumber(summary.totals.requests)}</dd>
                  <dt>Request failures</dt><dd>{formatNumber(summary.totals.request_failures)}</dd>
                  <dt>Requests interrupted</dt><dd>{formatNumber(summary.totals.request_interrupted)}</dd>
                  <dt>Transactions</dt><dd>{formatNumber(summary.totals.transactions)}</dd>
                  <dt>Transaction failures</dt><dd>{formatNumber(summary.totals.transaction_failures)}</dd>
                </dl>
              </section>

              <section className="concurrency-overview-card" aria-label="VUser lifecycle">
                <h3>VUsers and iterations</h3>
                <dl>
                  <dt>Planned VUsers</dt><dd>{formatNumber(summary.vusers.planned)}</dd>
                  <dt>Started VUsers</dt><dd>{formatNumber(summary.vusers.started)}</dd>
                  <dt>Peak concurrent VUsers</dt><dd>{formatNumber(summary.vusers.peak_active)}</dd>
                  <dt>Init failures</dt><dd>{formatNumber(summary.vusers.init_failures)}</dd>
                  <dt>Iterations passed</dt><dd>{formatNumber(summary.iterations.passed)}</dd>
                  <dt>Iterations failed</dt><dd>{formatNumber(summary.iterations.failed)}</dd>
                </dl>
              </section>

              <section className="concurrency-overview-card" aria-label="Rates and timing">
                <h3>Rates and timing</h3>
                <dl>
                  <dt>Elapsed time</dt><dd>{formatMs(summary.elapsed_ms)}</dd>
                  <dt>Ramp-up</dt><dd>{summary.ramp_up_ms != null ? formatMs(summary.ramp_up_ms) : '0 ms'}</dd>
                  <dt>Steady state</dt><dd>{summary.steady_state_ms != null ? formatMs(summary.steady_state_ms) : formatMs(summary.elapsed_ms)}</dd>
                  <dt>Overall throughput</dt><dd>{formatNumber(summary.totals.throughput_rps, 2)} req/s</dd>
                  <dt>Steady-state throughput</dt><dd>{formatNumber(summary.totals.steady_state_rps, 2)} req/s</dd>
                </dl>
              </section>

              <section className="concurrency-overview-card" aria-label="Evidence retention">
                <h3>Evidence</h3>
                <dl>
                  <dt>Sampled VUsers</dt><dd>{formatNumber(summary.evidence.sampled_vuser_ids?.length ?? 0)}</dd>
                  <dt>Events retained</dt><dd>{formatNumber(summary.evidence.events_retained)}</dd>
                  <dt>Events dropped</dt><dd>{formatNumber(summary.evidence.events_dropped)}</dd>
                  <dt>Logs retained</dt><dd>{formatNumber(summary.evidence.logs_retained)}</dd>
                  <dt>Logs dropped</dt><dd>{formatNumber(summary.evidence.logs_dropped)}</dd>
                </dl>
              </section>
            </div>
          </div>
        )}
      </div>

      <div
        role="tabpanel"
        id="concurrency-summary-panel-transactions"
        aria-labelledby="concurrency-summary-tab-transactions"
        hidden={resolvedActiveTab !== 'transactions'}
        className="concurrency-summary-tabpanel"
      >
        {resolvedActiveTab === 'transactions' && (
          <MetricTableSection
            title="Transactions"
            tableAriaLabel="Multi-VUser transaction summary"
            caption="Multi-VUser transaction latency and error summary"
            rows={txRows}
            filterValue={txFilter}
            onFilterChange={setTxFilter}
            filterLabel="Filter transactions"
            filterPlaceholder="Name or phase"
            emptyMessage="No named transactions were recorded in this run."
          />
        )}
      </div>

      <div
        role="tabpanel"
        id="concurrency-summary-panel-requests"
        aria-labelledby="concurrency-summary-tab-requests"
        hidden={resolvedActiveTab !== 'requests'}
        className="concurrency-summary-tabpanel"
      >
        {resolvedActiveTab === 'requests' && (
          <MetricTableSection
            title="Requests"
            tableAriaLabel="Multi-VUser request summary"
            caption="Multi-VUser request latency, bytes, and error summary"
            rows={reqRows}
            includeBytes
            filterValue={reqFilter}
            onFilterChange={setReqFilter}
            filterLabel="Filter requests"
            filterPlaceholder="Name or phase"
            emptyMessage="No requests were recorded in this run."
          />
        )}
      </div>

      <div
        role="tabpanel"
        id="concurrency-summary-panel-vusers"
        aria-labelledby="concurrency-summary-tab-vusers"
        hidden={resolvedActiveTab !== 'vusers'}
        className="concurrency-summary-tabpanel"
      >
        {resolvedActiveTab === 'vusers' && (
          <div className="concurrency-summary-panel-body">
            <p className="concurrency-summary-table-status" role="status">
              {vuserRows.length === 0
                ? 'Per-VUser summary rows were not recorded for this run.'
                : `${formatNumber(sortedVUsers.length)} VUser rows · sorted by ${vuserSortKey.replace(/_/g, ' ')} (${vuserSortDir})`}
            </p>
            {vuserRows.length > 0 && (
              <div className="run-report-table-wrap" role="region" tabIndex={0} aria-label="Per-VUser execution summary">
                <table className="run-report-table">
                  <caption className="sr-only">Per-VUser capture, iteration, request, and error counts</caption>
                  <thead>
                    <tr>
                      <SortableHeaderCell label="VUser" sortKey="vuser_id" activeKey={vuserSortKey} direction={vuserSortDir} onSort={toggleVUserSort} />
                      <SortableHeaderCell label="Capture" sortKey="sampled" activeKey={vuserSortKey} direction={vuserSortDir} onSort={toggleVUserSort} />
                      <SortableHeaderCell label="Status" sortKey="status" activeKey={vuserSortKey} direction={vuserSortDir} onSort={toggleVUserSort} />
                      <SortableHeaderCell label="Iterations" sortKey="iterations_completed" activeKey={vuserSortKey} direction={vuserSortDir} onSort={toggleVUserSort} numeric />
                      <SortableHeaderCell label="Failed iterations" sortKey="iterations_failed" activeKey={vuserSortKey} direction={vuserSortDir} onSort={toggleVUserSort} numeric />
                      <SortableHeaderCell label="Requests" sortKey="requests" activeKey={vuserSortKey} direction={vuserSortDir} onSort={toggleVUserSort} numeric />
                      <SortableHeaderCell label="Failures" sortKey="failures" activeKey={vuserSortKey} direction={vuserSortDir} onSort={toggleVUserSort} numeric />
                      <SortableHeaderCell label="Avg iteration (ms)" sortKey="avg_iteration_ms" activeKey={vuserSortKey} direction={vuserSortDir} onSort={toggleVUserSort} numeric />
                      <th scope="col">First error</th>
                      <th scope="col">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {sortedVUsers.map(row => {
                      const status = concurrencyVUserStatus(row)
                      const firstErr = row.init_error
                        || (row.first_error ? `${row.first_error.action}: ${row.first_error.message}` : '')
                      return (
                        <tr key={row.vuser_id}>
                          <td><strong>{formatConcurrencyVUserLabel(row.vuser_id)}</strong></td>
                          <td>{row.sampled ? 'Sampled' : 'Metrics only'}</td>
                          <td>{status}</td>
                          <td className="num">{formatNumber(row.iterations_completed)}</td>
                          <td className="num">{formatNumber(row.iterations_failed)}</td>
                          <td className="num">{formatNumber(row.requests)}</td>
                          <td className="num">{formatNumber(row.failures)}</td>
                          <td className="num">{formatMsValue(row.avg_iteration_ms)}</td>
                          <td>{firstErr || '—'}</td>
                          <td>
                            <div className="concurrency-row-actions">
                              {row.sampled && (
                                <button type="button" className="btn btn-sm btn-secondary" onClick={() => onOpenTimeline(row.vuser_id)}>
                                  View in timeline
                                </button>
                              )}
                              {row.sampled && (
                                <button type="button" className="btn btn-sm btn-ghost" onClick={() => onFilterVUsersLogs([row.vuser_id])}>
                                  Filter logs
                                </button>
                              )}
                            </div>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        )}
      </div>

      <div
        role="tabpanel"
        id="concurrency-summary-panel-errors"
        aria-labelledby="concurrency-summary-tab-errors"
        hidden={resolvedActiveTab !== 'errors'}
        className="concurrency-summary-tabpanel"
      >
        {resolvedActiveTab === 'errors' && (
          <div className="concurrency-summary-panel-body">
            <p className="concurrency-summary-table-status" role="status">
              {errorGroups.length === 0
                ? 'No errors were recorded in this multi-VUser run.'
                : `${formatNumber(sortedErrors.length)} grouped ${sortedErrors.length === 1 ? 'error' : 'errors'} · sorted by ${errSortKey.replace(/_/g, ' ')} (${errSortDir})`}
            </p>
            {errorGroups.length > 0 && (
              <div className="run-report-table-wrap" role="region" tabIndex={0} aria-label="Grouped concurrency errors">
                <table className="run-report-table">
                  <caption className="sr-only">Grouped error classes, affected VUsers, and sample actions</caption>
                  <thead>
                    <tr>
                      <SortableHeaderCell label="Action" sortKey="action" activeKey={errSortKey} direction={errSortDir} onSort={toggleErrorSort} />
                      <SortableHeaderCell label="Class" sortKey="class" activeKey={errSortKey} direction={errSortDir} onSort={toggleErrorSort} />
                      <SortableHeaderCell label="Phase" sortKey="phase" activeKey={errSortKey} direction={errSortDir} onSort={toggleErrorSort} />
                      <SortableHeaderCell label="Status" sortKey="status_code" activeKey={errSortKey} direction={errSortDir} onSort={toggleErrorSort} numeric />
                      <th scope="col">Message</th>
                      <SortableHeaderCell label="Count" sortKey="count" activeKey={errSortKey} direction={errSortDir} onSort={toggleErrorSort} numeric />
                      <SortableHeaderCell label="Affected VUsers" sortKey="vusers" activeKey={errSortKey} direction={errSortDir} onSort={toggleErrorSort} />
                      <SortableHeaderCell label="First seen (ms)" sortKey="first_seen_offset_ms" activeKey={errSortKey} direction={errSortDir} onSort={toggleErrorSort} numeric />
                      <th scope="col">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {sortedErrors.map((group: ScriptDebugConcurrencyErrorGroup, idx: number) => {
                      const sampleIdx = resolveErrorGroupSampleIndex(group, retainedEvents)
                      const affected = group.vusers_affected || []
                      const groupKey = `${group.class}:${group.phase || ''}:${group.action}:${group.status_code ?? 0}:${group.message}:${idx}`
                      return (
                        <tr key={groupKey}>
                          <td><strong>{group.action || group.class}</strong></td>
                          <td>{group.class}</td>
                          <td>{group.phase || 'action'}</td>
                          <td className="num">{group.status_code || '—'}</td>
                          <td>{group.message}</td>
                          <td className="num">{formatNumber(group.count)}</td>
                          <td>{affected.length > 0 ? affected.map(id => formatConcurrencyVUserLabel(id)).join(', ') : '—'}</td>
                          <td className="num">{formatMsValue(group.first_seen_offset_ms)}</td>
                          <td>
                            <div className="concurrency-row-actions">
                              {sampleIdx != null && (
                                <button type="button" className="btn btn-sm btn-secondary" onClick={() => onSelectEvent(sampleIdx)}>
                                  Inspect sample
                                </button>
                              )}
                              {affected.length > 0 && (
                                <button type="button" className="btn btn-sm btn-ghost" onClick={() => onFilterVUsersLogs(affected)}>
                                  Filter logs
                                </button>
                              )}
                            </div>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        )}
      </div>

      <div
        role="tabpanel"
        id="concurrency-summary-panel-timeline"
        aria-labelledby="concurrency-summary-tab-timeline"
        hidden={resolvedActiveTab !== 'timeline'}
        className="concurrency-summary-tabpanel"
      >
        {resolvedActiveTab === 'timeline' && (
          <div className="concurrency-summary-panel-body">
            <div className="concurrency-summary-toolbar">
              <p className="concurrency-summary-table-status" role="status">
                {timelineSeries.length > 0
                  ? `${formatNumber(timelineSeries.length)} one-second buckets plotted across all VUsers.${timelineHasSketch ? ' Latency percentiles marked ≈ use duration sketches.' : ''}`
                  : 'No timeline buckets were recorded for this run.'}
              </p>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => onOpenTimeline()}>
                Open per-VUser waterfall
              </button>
            </div>
            {timelineSeries.length > 0 && (
              <div className="concurrency-chart-grid">
                <ExportableChart
                  definitionId="concurrency-debug-throughput"
                  title="Active VUsers, requests/s, and failures/s"
                  description="Active VUsers, request rate, and failure count per second during the multi-VUser debug run"
                  rows={timelineSeries}
                  columns={[
                    { key: 'second_offset', label: 'Second', value: r => r.second_offset },
                    { key: 'timestamp', label: 'Timestamp', value: r => r.timestamp },
                    { key: 'active_vusers', label: 'Active VUsers', value: r => r.active_vusers },
                    { key: 'requests', label: 'Requests/s', value: r => r.requests },
                    { key: 'failures', label: 'Failures/s', value: r => r.failures },
                    { key: 'transactions', label: 'Transactions/s', value: r => r.transactions },
                  ]}
                >
                  <div className="concurrency-chart-box">
                    <ResponsiveContainer width="100%" height="100%">
                      <ComposedChart data={timelineSeries} margin={{ top: 8, right: 16, left: 4, bottom: 8 }}>
                        <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" />
                        <XAxis dataKey="timeLabel" stroke="var(--text-secondary)" fontSize={12} />
                        <YAxis yAxisId="left" stroke="var(--text-secondary)" fontSize={12} />
                        <YAxis yAxisId="right" orientation="right" stroke="var(--text-secondary)" fontSize={12} />
                        <Tooltip
                          contentStyle={chartTooltipContentStyle}
                          labelStyle={chartTooltipLabelStyle}
                          itemSorter={preserveChartItemOrder}
                        />
                        <Legend />
                        <Bar yAxisId="left" dataKey="requests" name="Requests/s" fill="var(--accent, #2563eb)" radius={[2, 2, 0, 0]} isAnimationActive={false} />
                        <Bar yAxisId="left" dataKey="failures" name="Failures/s" fill="var(--danger, #dc2626)" radius={[2, 2, 0, 0]} isAnimationActive={false} />
                        <Line yAxisId="right" type="monotone" dataKey="active_vusers" name="Active VUsers" stroke="var(--success, #16a34a)" strokeWidth={2} dot={false} isAnimationActive={false} />
                      </ComposedChart>
                    </ResponsiveContainer>
                  </div>
                </ExportableChart>

                <ExportableChart
                  definitionId="concurrency-debug-latency"
                  title="Request P95 latency over time"
                  description="Per-second request P95 response time across all VUsers"
                  note={timelineHasSketch ? 'Approximate percentiles (≈) computed from duration sketches.' : undefined}
                  rows={timelineSeries}
                  columns={[
                    { key: 'second_offset', label: 'Second', value: r => r.second_offset },
                    { key: 'request_p95_ms', label: 'Request P95 (ms)', value: r => r.request_p95_ms },
                    { key: 'percentile_quality', label: 'Percentile quality', value: r => r.percentile_quality || 'exact' },
                  ]}
                >
                  <div className="concurrency-chart-box">
                    <ResponsiveContainer width="100%" height="100%">
                      <ComposedChart data={timelineSeries} margin={{ top: 8, right: 16, left: 4, bottom: 8 }}>
                        <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" />
                        <XAxis dataKey="timeLabel" stroke="var(--text-secondary)" fontSize={12} />
                        <YAxis stroke="var(--text-secondary)" fontSize={12} unit=" ms" />
                        <Tooltip
                          contentStyle={chartTooltipContentStyle}
                          labelStyle={chartTooltipLabelStyle}
                          itemSorter={preserveChartItemOrder}
                          formatter={value => [typeof value === 'number' ? formatMs(value) : String(value), metricHeader('p95')]}
                        />
                        <Legend />
                        <Line type="monotone" dataKey="request_p95_ms" name={metricHeader('p95')} stroke="var(--warning, #d97706)" strokeWidth={2} dot={false} isAnimationActive={false} />
                      </ComposedChart>
                    </ResponsiveContainer>
                  </div>
                </ExportableChart>
              </div>
            )}
          </div>
        )}
      </div>

      {loadComparison && (
        <div
          role="tabpanel"
          id="concurrency-summary-panel-load-comparison"
          aria-labelledby="concurrency-summary-tab-load-comparison"
          hidden={resolvedActiveTab !== 'load-comparison'}
          className="concurrency-summary-tabpanel"
        >
          {resolvedActiveTab === 'load-comparison' && (
            <div className="concurrency-summary-panel-body">
              <p className="concurrency-load-note">
                Phase-level comparison aligns sampled-VUser request traces with archived load tests. Use the Requests tab for full multi-VUser metrics across all {summary.vusers.planned} VUsers.
              </p>
              <DebugLoadComparisonPanel
                active={resolvedActiveTab === 'load-comparison'}
                snapshot={snapshot}
                stale={stale}
                source={loadComparison}
              />
            </div>
          )}
        </div>
      )}
    </section>
  )
}
