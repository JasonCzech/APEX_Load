import { useEffect, useRef, useState, type ReactNode } from 'react'
import type {
  RunArchiveActionStats,
  RunArchiveAnalysisEdge,
  RunArchiveAnalysisNode,
  RunArchiveAnalysisResponse,
  RunArchiveAnalysisStats,
  RunArchiveLoadLevelSummary,
  RunArchiveSLARow,
  TestSummary,
  TransactionEvent,
  TransactionResponseTimeSLAResult,
} from '../../types'
import type { MetricSLAResult } from '../../types/metricSla'
import type { LinkedExemplar } from '../../types/rca'
import type { RunArchiveAnatomyRequest } from '../../types/timeAnatomy'
import { formatDateTime } from '../../utils/dateTime'
import { formatFixed } from '../../utils/numberFormat'
import type { ComparisonRow, ComparisonSnapshot } from '../baselineComparison/model'
import { difference, measurementValue, number, withUnit } from '../baselineComparison/model'
import PercentileQualityMark from '../PercentileQualityMark'
import ReferenceKeyBadge from '../ReferenceKeyBadge'
import { formatTransactionSlaSourceLabel } from '../testExecutionChartModel'
import EmptyState from '../ux/EmptyState'
import WorkspaceCompanionRail, { type WorkspaceHelpTopic } from '../ux/WorkspaceCompanionRail'
import { metricLabel, metricSlaStatusKind, slaRowStatusLabel, slaStatusLabel } from './metricVocabulary'
import {
  formatMetricSlaCoverage,
  formatMetricSlaValue,
  metricSlaLimitText,
  metricSlaOriginLabel,
  metricSlaScopeText,
  metricSlaSentence,
  metricSlaSeriesNote,
  metricSlaSeriesSummary,
  metricSlaSeverityLabel,
} from '../metricSlaModel'
import { MISSING_VALUE, type MetricPopulation } from './reportPresentation'
import {
  formatMs,
  formatMsValue,
  formatNumber,
  formatPct,
} from './runReportModel'
import { lookupCaseInsensitive } from './runReportScopeModel'
import { ANATOMY_PHASE_LABELS, formatAnatomyMs, formatCount } from './timeAnatomyModel'

export type RunReportInspectorSelection =
  | {
      kind: 'transaction'
      name: string
      group?: string
      population: MetricPopulation
    }
  | {
      kind: 'anatomy-request'
      transactionName: string
      row: RunArchiveAnatomyRequest
    }
  | {
      kind: 'load-stage'
      stage: RunArchiveLoadLevelSummary
    }
  | {
      kind: 'exemplar'
      exemplar: LinkedExemplar
    }
  | {
      kind: 'comparison-row'
      row: ComparisonRow
      snapshot: ComparisonSnapshot
    }
  | {
      kind: 'analysis-node'
      node: RunArchiveAnalysisNode
      analysis: RunArchiveAnalysisResponse
    }
  | {
      kind: 'analysis-edge'
      edge: RunArchiveAnalysisEdge
      analysis: RunArchiveAnalysisResponse
    }
  | {
      kind: 'metric-sla'
      result: MetricSLAResult
    }
  | {
      kind: 'warning'
      title: string
      eyebrow?: string
      summary: string
      details?: string[]
    }

/**
 * The rail holds what the page does not: the selected row's details and
 * contextual help, under a facts strip naming the run. The run's verdict,
 * load, duration, confidence and entry points (export, notes, sign-off) are
 * the page header's alone. It is collapsed until something is selected.
 */
interface Props {
  test: TestSummary
  selection: RunReportInspectorSelection | null
  onClearSelection: () => void
  slaRows: RunArchiveSLARow[]
  responseTimeSlaRows?: TransactionResponseTimeSLAResult[]
  actionsStats?: Record<string, RunArchiveActionStats>
  drilldownTransactions?: TransactionEvent[]
  loadingTransactions?: boolean
  collapsed: boolean
  onToggleCollapsed: () => void
  /** Opens a collapsed rail: called when a selection asks for its details. */
  onOpen?: () => void
  detailsFocusTrigger: number
  helpFocusTrigger: number
  filtersFocusTrigger?: number
  filtersSlot?: ReactNode
  filtersActiveCount?: number
  defaultHelpTopic: WorkspaceHelpTopic
  activeHelpTopic?: WorkspaceHelpTopic | null
  onClearHelpTopic: () => void
  currentHash?: string
  onFocusTimeAnatomy?: (transactionName: string) => void
  onOpenExemplars?: (transactionName?: string, population?: MetricPopulation) => void
  onOpenEventDrilldown?: (transactionName?: string, group?: string, population?: MetricPopulation) => void
  onOpenComparisonDetail?: (row: ComparisonRow) => void
  onSelectAnalysisItem?: (selection: RunReportInspectorSelection) => void
}

/** The width at which RunReportPage.css turns the rail into an overlay. */
function railIsOverlay(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia('(width <= 1320px)').matches
}

const ANATOMY_PHASES: ReadonlyArray<[keyof RunArchiveAnatomyRequest['phases'], string]> = [
  ['dns', ANATOMY_PHASE_LABELS.dns],
  ['connect', ANATOMY_PHASE_LABELS.connect],
  ['tls', ANATOMY_PHASE_LABELS.tls],
  ['server', ANATOMY_PHASE_LABELS.wait],
  ['download', ANATOMY_PHASE_LABELS.receive],
  ['unsplit', ANATOMY_PHASE_LABELS.total],
  ['total', 'Total'],
]

export default function RunReportRightRail({
  test,
  selection,
  onClearSelection,
  slaRows,
  responseTimeSlaRows = [],
  actionsStats,
  drilldownTransactions = [],
  loadingTransactions = false,
  collapsed,
  onToggleCollapsed,
  onOpen,
  detailsFocusTrigger,
  helpFocusTrigger,
  filtersFocusTrigger = 0,
  filtersSlot,
  filtersActiveCount = 0,
  defaultHelpTopic,
  activeHelpTopic,
  onClearHelpTopic,
  currentHash = '',
  onFocusTimeAnatomy,
  onOpenExemplars,
  onOpenEventDrilldown,
  onOpenComparisonDetail,
  onSelectAnalysisItem,
}: Props) {
  const [copiedToken, setCopiedToken] = useState('')
  const hasFilters = filtersSlot !== undefined
  const [railTab, setRailTab] = useState<string>(() => {
    if (helpFocusTrigger > 0) return 'help'
    if (detailsFocusTrigger > 0) return 'details'
    return hasFilters ? 'filters' : 'details'
  })

  // A selection that asks for its details opens a collapsed rail. Only a new
  // request does: collapsing the rail afterwards keeps it collapsed.
  const openRef = useRef(onOpen)
  openRef.current = onOpen
  const seenTriggerRef = useRef(detailsFocusTrigger)
  const seenHelpTriggerRef = useRef(helpFocusTrigger)
  const seenFiltersTriggerRef = useRef(filtersFocusTrigger)
  // Below the two-column width the rail is an overlay: a selection moves the
  // focus into its details, and Escape closes it and returns the focus to the
  // row that opened it.
  const returnFocusRef = useRef<HTMLElement | null>(null)
  const focusDetailsRef = useRef(false)
  useEffect(() => {
    if (seenTriggerRef.current === detailsFocusTrigger) return
    seenTriggerRef.current = detailsFocusTrigger
    if (detailsFocusTrigger <= 0) return
    if (hasFilters) setRailTab('details')
    if (railIsOverlay()) {
      const active = document.activeElement
      returnFocusRef.current = active instanceof HTMLElement && active !== document.body ? active : null
      focusDetailsRef.current = true
    }
    if (collapsed) openRef.current?.()
  }, [collapsed, detailsFocusTrigger, hasFilters])
  useEffect(() => {
    if (seenHelpTriggerRef.current === helpFocusTrigger) return
    seenHelpTriggerRef.current = helpFocusTrigger
    if (helpFocusTrigger <= 0) return
    if (hasFilters) setRailTab('help')
    if (collapsed) openRef.current?.()
  }, [collapsed, hasFilters, helpFocusTrigger])
  useEffect(() => {
    if (seenFiltersTriggerRef.current === filtersFocusTrigger) return
    seenFiltersTriggerRef.current = filtersFocusTrigger
    if (filtersFocusTrigger <= 0) return
    if (hasFilters) setRailTab('filters')
    if (collapsed) openRef.current?.()
  }, [collapsed, filtersFocusTrigger, hasFilters])
  useEffect(() => {
    if (collapsed || !focusDetailsRef.current) return
    focusDetailsRef.current = false
    const details = document.querySelector<HTMLElement>('[data-testid="run-report-right-rail-details"]')
    if (!details) return
    if (!details.hasAttribute('tabindex')) details.tabIndex = -1
    details.focus()
  })
  const focusRestoreRef = useRef(false)
  const toggleRef = useRef(onToggleCollapsed)
  toggleRef.current = onToggleCollapsed
  useEffect(() => {
    if (collapsed) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || !railIsOverlay()) return
      const target = event.target instanceof Element ? event.target : null
      if (!target?.closest('[data-testid="run-report-right-rail"]')) return
      event.preventDefault()
      const returnTo = returnFocusRef.current
      returnFocusRef.current = null
      toggleRef.current()
      if (returnTo?.isConnected) returnTo.focus()
      // The row is gone (re-rendered or scrolled away): the rail's own restore control keeps the focus.
      else focusRestoreRef.current = true
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [collapsed])
  useEffect(() => {
    if (!collapsed || !focusRestoreRef.current) return
    focusRestoreRef.current = false
    document.querySelector<HTMLElement>('.settings-right-rail-restore')?.focus()
  }, [collapsed])

  const copyText = async (value: string) => {
    if (!value) return
    try {
      await navigator.clipboard?.writeText(value)
      setCopiedToken(value)
    } catch {
      setCopiedToken('')
    }
  }

  const routeHash = currentHash || (typeof window !== 'undefined' ? window.location.hash : '') || `#/report/${encodeURIComponent(test.id)}`

  // The run's identity, to copy: its reference and run ID. Nothing the header states.
  const factsStrip = (
    <dl className="settings-help-kv run-report-rail-facts" data-testid="run-report-rail-facts" aria-label="Run identifiers">
      {test.ref_key && (
        <div>
          <dt>Reference</dt>
          <dd><ReferenceKeyBadge value={test.ref_key} /></dd>
        </div>
      )}
      <div>
        <dt>Run ID</dt>
        <dd>
          <code>{test.id.slice(0, 8)}…</code>{' '}
          <button type="button" className="btn btn-sm btn-ghost" aria-label="Copy run ID" onClick={() => { void copyText(test.id) }}>
            {copiedToken === test.id ? 'Copied' : 'Copy'}
          </button>
        </dd>
      </div>
    </dl>
  )

  const renderSelection = () => {
    if (!selection) {
      return <EmptyState compact title="Nothing selected" hint="Select a transaction, load stage, exemplar or path to see its details here." />
    }

    if (selection.kind === 'transaction') {
      const targetNameLower = selection.name.trim().toLowerCase()
      const targetGroupLower = selection.group?.trim().toLowerCase()
      const slaRow = slaRows.find(item => item.name === selection.name || item.name.trim().toLowerCase() === targetNameLower)
      const rtSla = responseTimeSlaRows.find(
        item => (item.transaction === selection.name || item.transaction.trim().toLowerCase() === targetNameLower)
          && (!targetGroupLower || item.group.trim().toLowerCase() === targetGroupLower),
      )
      const stats = lookupCaseInsensitive(actionsStats, selection.name)
      const targetMs = rtSla?.threshold_ms ?? slaRow?.response_time_sla_ms ?? (slaRow?.has_sla ? slaRow.sla_ms : undefined)
      const requiredPct = rtSla?.required_met_pct ?? slaRow?.response_time_sla_required_met_pct
      const sourceLabel = formatTransactionSlaSourceLabel(rtSla?.threshold_source ?? slaRow?.response_time_sla_threshold_source)

      return (
        <div className="settings-right-rail-panel-body" data-testid="run-report-rail-transaction">
          <div className="settings-companion-card">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">
                  {selection.population === 'action' ? 'Selected request / action' : 'Selected transaction'}
                </h3>
                <strong>{selection.name}</strong>
              </div>
              <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
                Clear
              </button>
            </div>

            <dl className="settings-help-kv">
              {selection.group && <div><dt>Group</dt><dd>{selection.group}</dd></div>}
              <div><dt>Samples</dt><dd>{formatNumber(stats?.transactions ?? slaRow?.volume ?? rtSla?.eligible_success_count, 0)}</dd></div>
              <div><dt>Avg</dt><dd>{formatMs(stats?.avg_response_ms)}</dd></div>
              <div><dt>Min</dt><dd>{formatMs(stats?.min_response_ms ?? slaRow?.min_ms)}</dd></div>
              <div>
                <dt>P50</dt>
                <dd>
                  <PercentileQualityMark quality={stats?.percentile_quality ?? slaRow?.percentile_quality} />
                  {formatMs(stats?.p50_ms ?? slaRow?.p50_ms)}
                </dd>
              </div>
              <div>
                <dt>P90</dt>
                <dd>
                  <PercentileQualityMark quality={stats?.percentile_quality ?? slaRow?.percentile_quality} />
                  {formatMs(stats?.p90_ms ?? slaRow?.p90_ms)}
                </dd>
              </div>
              <div>
                <dt>P95</dt>
                <dd>
                  <PercentileQualityMark quality={stats?.percentile_quality ?? slaRow?.percentile_quality} />
                  {formatMs(stats?.p95_ms ?? slaRow?.p95_ms)}
                </dd>
              </div>
              <div>
                <dt>P99</dt>
                <dd>
                  <PercentileQualityMark quality={stats?.percentile_quality ?? slaRow?.percentile_quality} />
                  {formatMs(stats?.p99_ms ?? slaRow?.p99_ms)}
                </dd>
              </div>
              <div><dt>Max</dt><dd>{formatMs(stats?.max_response_ms ?? slaRow?.max_ms)}</dd></div>
              <div>
                <dt>Errors</dt>
                <dd>{formatNumber(stats?.errors ?? rtSla?.excluded_error_count, 0)} ({formatPct(stats?.error_pct ?? slaRow?.error_pct)})</dd>
              </div>
              {targetMs !== undefined && (
                <div>
                  <dt>SLA target</dt>
                  <dd>
                    {formatMs(targetMs)}
                    {requiredPct !== undefined ? ` · ${formatFixed(requiredPct, requiredPct % 1 === 0 ? 0 : 2)}% must meet` : ''}
                    {sourceLabel ? ` (${sourceLabel})` : ''}
                  </dd>
                </div>
              )}
              {rtSla && (
                <div>
                  <dt>SLA missed</dt>
                  <dd>{rtSla.status === 'not_observed' || rtSla.status === 'not_evaluated' ? MISSING_VALUE : `${rtSla.missed_count.toLocaleString()} (${formatFixed(rtSla.missed_pct, 2)}%)`}</dd>
                </div>
              )}
              {slaRow && (
                <div>
                  <dt>SLA result</dt>
                  <dd>{slaRowStatusLabel(slaRow)}</dd>
                </div>
              )}
            </dl>

            <div className="settings-inline-actions">
              {selection.population === 'transaction' && onFocusTimeAnatomy && (
                <button type="button" className="btn btn-sm btn-secondary" onClick={() => onFocusTimeAnatomy(selection.name)}>
                  Time anatomy
                </button>
              )}
              {onOpenExemplars && (
                <button type="button" className="btn btn-sm btn-secondary" onClick={() => onOpenExemplars(selection.name, selection.population)}>
                  Exemplars
                </button>
              )}
              {onOpenEventDrilldown && (
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => onOpenEventDrilldown(selection.name, selection.group, selection.population)}>
                  Event drill-down
                </button>
              )}
            </div>
          </div>

          <div className="settings-companion-card">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Archived samples</h3>
                <strong>Recent records</strong>
              </div>
            </div>
            {loadingTransactions ? (
              <p className="settings-help-copy" role="status">Loading archived samples…</p>
            ) : (() => {
              const matchingSamples = drilldownTransactions.filter(ev => !ev.action_name || ev.action_name === selection.name)
              return matchingSamples.length > 0 ? (
                <dl className="settings-help-kv">
                  {matchingSamples.slice(0, 5).map((event, idx) => (
                    <div key={`${event.timestamp}-${event.duration_ms}-${idx}`}>
                      <dt>{formatDateTime(event.timestamp, { seconds: true })}</dt>
                      <dd>
                        <strong>{formatMs(event.duration_ms)}</strong> · {event.success ? 'ok' : (event.error_message || 'error')}
                      </dd>
                    </div>
                  ))}
                </dl>
              ) : (
                <p className="settings-help-copy">No archived sample rows matched this selection.</p>
              )
            })()}
          </div>
        </div>
      )
    }

    if (selection.kind === 'anatomy-request') {
      const { row } = selection
      const conn = row.connections
      return (
        <div className="settings-right-rail-panel-body" data-testid="run-report-rail-anatomy-request">
          <div className="settings-companion-card">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Waterfall request · {selection.transactionName}</h3>
                <strong>{row.action_name}{row.occurrence > 1 ? ` #${row.occurrence}` : ''}</strong>
              </div>
              <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
                Clear
              </button>
            </div>
            <dl className="settings-help-kv">
              <div><dt>Samples</dt><dd>{formatCount(row.samples)}</dd></div>
              <div><dt>Failed</dt><dd>{formatCount(row.failed)}</dd></div>
              <div><dt>In instances</dt><dd>{Math.round(row.presence_pct)}%</dd></div>
              <div>
                <dt>Connections</dt>
                <dd>
                  {formatCount(conn?.new)} new · {formatCount(conn?.reused)} reused
                  {conn?.reuse_pct !== undefined ? ` (${Math.round(conn.reuse_pct)}% reuse)` : ''}
                </dd>
              </div>
              {ANATOMY_PHASES.map(([phaseKey, label]) => {
                const stat = row.phases?.[phaseKey]
                if (!stat) return null
                return (
                  <div key={phaseKey}>
                    <dt>{label}</dt>
                    <dd>
                      P50 {formatAnatomyMs(stat.p50_ms)} · P95 {formatAnatomyMs(stat.p95_ms)}
                      {stat.observed_pct !== undefined ? ` (${Math.round(stat.observed_pct)}% obs)` : ''}
                    </dd>
                  </div>
                )
              })}
            </dl>
          </div>
        </div>
      )
    }

    if (selection.kind === 'metric-sla') {
      const { result } = selection
      const scope = metricSlaScopeText(result.sla)
      const seriesNote = metricSlaSeriesNote(result)
      return (
        <div className="settings-right-rail-panel-body" data-testid="run-report-rail-metric-sla">
          <div className="settings-companion-card">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">{result.legacy ? 'Provider-pinned metric SLA' : 'Metric SLA'}</h3>
                <strong>{metricSlaSentence(result.sla)}</strong>
              </div>
              <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
                Clear
              </button>
            </div>
            <dl className="settings-help-kv">
              <div><dt>Result</dt><dd><span className="sr-only">SLA status: </span>{slaStatusLabel(metricSlaStatusKind(result.status), { warningOnly: true })}</dd></div>
              {result.sla.name && <div><dt>Name</dt><dd>{result.sla.name}</dd></div>}
              {scope && <div><dt>Scope</dt><dd>{scope}</dd></div>}
              <div><dt>Observed</dt><dd>{formatMetricSlaValue(result.observed, result.unit || result.sla.unit)}</dd></div>
              <div><dt>Limit</dt><dd>{metricSlaLimitText(result.sla)}</dd></div>
              <div><dt>Series</dt><dd>{metricSlaSeriesSummary(result)}</dd></div>
              <div><dt>Coverage</dt><dd>{formatMetricSlaCoverage(result.coverage_pct)}</dd></div>
              <div><dt>Severity</dt><dd>{metricSlaSeverityLabel(result.sla.severity)}</dd></div>
              <div><dt>Origin</dt><dd>{metricSlaOriginLabel(result)}</dd></div>
              {result.message && <div><dt>Message</dt><dd>{result.message}</dd></div>}
            </dl>
            {seriesNote && <p className="settings-help-copy">{seriesNote}</p>}
          </div>
        </div>
      )
    }

    if (selection.kind === 'load-stage') {
      const { stage } = selection
      return (
        <div className="settings-right-rail-panel-body" data-testid="run-report-rail-stage">
          <div className="settings-companion-card">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Load stage</h3>
                <strong>{stage.name}{stage.partial ? ' (partial)' : ''}</strong>
              </div>
              <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
                Clear
              </button>
            </div>
            <dl className="settings-help-kv">
              <div><dt>Group</dt><dd>{stage.group === '__total__' ? 'Total (all groups)' : stage.group}</dd></div>
              <div><dt>Target VUsers</dt><dd>{stage.target_vusers.toLocaleString()}</dd></div>
              <div><dt>Duration</dt><dd>Planned {stage.configured_duration || MISSING_VALUE} · observed {Math.round(stage.observed_duration_seconds)}s</dd></div>
              <div><dt>Requests</dt><dd>{stage.requests.toLocaleString()}</dd></div>
              <div><dt>Throughput</dt><dd>{formatFixed(stage.throughput, 1)} /s</dd></div>
              <div>
                <dt>P50 / P90</dt>
                <dd>
                  <PercentileQualityMark quality={stage.percentile_quality} />
                  {formatMsValue(stage.p50_ms)} / {formatMsValue(stage.p90_ms)}
                </dd>
              </div>
              <div>
                <dt>P95 / P99</dt>
                <dd>
                  <PercentileQualityMark quality={stage.percentile_quality} />
                  {formatMsValue(stage.p95_ms)} / {formatMsValue(stage.p99_ms)}
                </dd>
              </div>
              <div><dt>Errors</dt><dd>{stage.errors.toLocaleString()} ({formatFixed(stage.error_rate_pct, 2)}%)</dd></div>
            </dl>
          </div>
        </div>
      )
    }

    if (selection.kind === 'exemplar') {
      const { exemplar } = selection
      return (
        <div className="settings-right-rail-panel-body" data-testid="run-report-rail-exemplar">
          <div className="settings-companion-card">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Trace exemplar</h3>
                <strong>{exemplar.name}</strong>
              </div>
              <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
                Clear
              </button>
            </div>
            <dl className="settings-help-kv">
              {exemplar.group && <div><dt>Group</dt><dd>{exemplar.group}</dd></div>}
              <div><dt>Captured at</dt><dd>{formatDateTime(exemplar.timestamp, { seconds: true })}</dd></div>
              <div><dt>Duration</dt><dd><strong>{formatMs(exemplar.duration_ms)}</strong></dd></div>
              <div>
                <dt>Outcome</dt>
                <dd>
                  {exemplar.success ? 'Success' : 'Failed'}
                  {exemplar.status_code ? ` · HTTP ${exemplar.status_code}` : ''}
                  {exemplar.error_class ? ` · ${exemplar.error_class}` : ''}
                </dd>
              </div>
              <div><dt>Selection reason</dt><dd>{exemplar.reason.replace(/_/g, ' ')}</dd></div>
              <div>
                <dt>Trace ID</dt>
                <dd>
                  <code>{exemplar.trace_id.slice(0, 12)}…</code>{' '}
                  <button type="button" className="btn btn-sm btn-ghost" onClick={() => { void copyText(exemplar.trace_id) }}>
                    {copiedToken === exemplar.trace_id ? 'Copied' : 'Copy'}
                  </button>
                </dd>
              </div>
              {exemplar.span_id && (
                <div>
                  <dt>Span ID</dt>
                  <dd><code>{exemplar.span_id}</code></dd>
                </div>
              )}
            </dl>
            <div className="settings-inline-actions">
              {exemplar.links?.map(link => (
                <a
                  key={`${link.connection_id}:${link.provider}`}
                  className="btn btn-sm btn-secondary"
                  href={link.url}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  Open in {link.provider}
                </a>
              ))}
              {onOpenEventDrilldown && (
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => onOpenEventDrilldown(exemplar.name, exemplar.group)}>
                  Filter events
                </button>
              )}
            </div>
          </div>
        </div>
      )
    }

    if (selection.kind === 'comparison-row') {
      const { row, snapshot } = selection
      const isResource = snapshot.resources.some(item => item.id === row.id)
      const unit = isResource ? row.unit : 'ms'
      const selectedMetric = isResource ? 'mean' : 'p95'
      const currentVal = measurementValue(row.current, selectedMetric, isResource)

      return (
        <div className="settings-right-rail-panel-body" data-testid="run-report-rail-comparison">
          <div className="settings-companion-card">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Comparison row</h3>
                <strong>{row.name}</strong>
              </div>
              <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
                Clear
              </button>
            </div>
            <dl className="settings-help-kv">
              <div><dt>Scope</dt><dd>{row.group || row.source || MISSING_VALUE}</dd></div>
              <div><dt>Observed load</dt><dd>{number(row.window?.load)} VUsers</dd></div>
              <div><dt>Current ({isResource ? 'mean' : 'P95'})</dt><dd>{withUnit(number(currentVal), unit)}</dd></div>
              {snapshot.baselines.map((base, idx) => {
                const cell = row.baselines[base.id]
                const baseVal = measurementValue(cell?.measurement, selectedMetric, isResource)
                return (
                  <div key={base.id}>
                    <dt>Baseline {idx + 1} ({base.name})</dt>
                    <dd>
                      {withUnit(number(baseVal), unit)} · {difference(currentVal, baseVal, unit)}
                    </dd>
                  </div>
                )
              })}
            </dl>
            {onOpenComparisonDetail && (
              <div className="settings-inline-actions">
                <button type="button" className="btn btn-sm btn-primary" onClick={() => onOpenComparisonDetail(row)}>
                  Open waterfall &amp; curves
                </button>
              </div>
            )}
          </div>
        </div>
      )
    }

    if (selection.kind === 'analysis-node' || selection.kind === 'analysis-edge') {
      const { analysis } = selection
      const nodeById = new Map((analysis.graph.nodes || []).map(item => [item.id, item]))
      const pickStats = (runs: RunArchiveAnalysisStats[] = []) => runs.find(r => r.run_id === test.id) || runs[runs.length - 1]
      const pickBaseline = (runs: RunArchiveAnalysisStats[] = []) => runs.find(r => r.run_id !== test.id)
      const isNode = selection.kind === 'analysis-node'
      const item = isNode ? selection.node : selection.edge
      const stats = pickStats(item.runs)
      const baseline = pickBaseline(item.runs)
      const fromNode = !isNode ? nodeById.get(selection.edge.from) : undefined
      const toNode = !isNode ? nodeById.get(selection.edge.to) : undefined
      const titleText = isNode ? selection.node.label : `${fromNode?.label || selection.edge.from} → ${toNode?.label || selection.edge.to}`
      const kindLabel = item.kind.split('_').filter(Boolean).map(p => p.charAt(0).toUpperCase() + p.slice(1)).join(' ')
      const outgoing = isNode ? analysis.graph.edges.filter(e => e.from === selection.node.id) : []
      const incoming = isNode ? analysis.graph.edges.filter(e => e.to === selection.node.id) : []
      const singleIncomingAction = isNode && selection.node.kind === 'dependency' && incoming.length === 1
        ? nodeById.get(incoming[0].from)
        : undefined
      const actionFilterName = isNode
        ? ((selection.node.kind === 'action' || selection.node.kind === 'source_transaction')
            ? selection.node.label
            : (singleIncomingAction?.kind === 'action' || singleIncomingAction?.kind === 'source_transaction'
                ? singleIncomingAction.label
                : undefined))
        : (fromNode?.kind === 'action'
            ? fromNode.label
            : (toNode?.kind === 'action'
                ? toNode.label
                : (fromNode?.kind === 'source_transaction' ? fromNode.label : undefined)))
      const analysisPopulation: MetricPopulation | undefined =
        analysis.filters?.population === 'transaction' || analysis.filters?.population === 'action'
          ? analysis.filters.population
          : undefined
      const actionFilterPopulation: MetricPopulation | undefined = isNode
        ? (selection.node.kind === 'source_transaction'
            ? 'transaction'
            : (selection.node.kind === 'dependency'
                ? (singleIncomingAction?.kind === 'source_transaction' ? 'transaction' : analysisPopulation)
                : (selection.node.kind === 'action' ? analysisPopulation : undefined)))
        : (fromNode?.kind === 'action' || toNode?.kind === 'action'
            ? analysisPopulation
            : (fromNode?.kind === 'source_transaction' ? 'transaction' : undefined))
      const groupFilterName = isNode
        ? (selection.node.kind === 'group' ? selection.node.label : undefined)
        : (fromNode?.kind === 'group' ? fromNode.label : undefined)

      return (
        <div className="settings-right-rail-panel-body" data-testid="run-report-rail-analysis">
          <div className="settings-companion-card">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">{isNode ? 'Execution path node' : 'Execution path link'}</h3>
                <span className="ux-type-chip">{kindLabel}</span>
              </div>
              <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
                Clear
              </button>
            </div>
            <p className="settings-help-copy">
              <code className="run-execution-code">{titleText}</code>{' '}
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => { void copyText(titleText) }}>
                {copiedToken === titleText ? 'Copied' : 'Copy'}
              </button>
            </p>
            <dl className="settings-help-kv">
              <div><dt>Transactions</dt><dd>{stats ? stats.transactions.toLocaleString() : MISSING_VALUE}</dd></div>
              <div><dt>Errors</dt><dd>{stats ? `${stats.errors.toLocaleString()} (${formatPct(stats.error_pct)})` : MISSING_VALUE}</dd></div>
              <div><dt>{metricLabel('avgResponseTime', 'tile')}</dt><dd>{stats ? formatMs(stats.avg_response_ms) : MISSING_VALUE}</dd></div>
              {stats?.min_response_ms !== undefined && <div><dt>Min response time</dt><dd>{formatMs(stats.min_response_ms)}</dd></div>}
              {stats?.p95_ms !== undefined && <div><dt>{metricLabel('p95', 'tile')}</dt><dd>{formatMs(stats.p95_ms)}</dd></div>}
              {stats?.p99_ms !== undefined && <div><dt>{metricLabel('p99', 'tile')}</dt><dd>{formatMs(stats.p99_ms)}</dd></div>}
              {stats?.max_response_ms !== undefined && <div><dt>Max response time</dt><dd>{formatMs(stats.max_response_ms)}</dd></div>}
              {stats?.bytes_received !== undefined && <div><dt>Bytes received</dt><dd>{stats.bytes_received.toLocaleString()} B</dd></div>}
              {baseline && (
                <div>
                  <dt>Baseline ({baseline.run_name || baseline.run_id})</dt>
                  <dd>{baseline.transactions.toLocaleString()} tx · {formatPct(baseline.error_pct)} err · avg {formatMs(baseline.avg_response_ms)}</dd>
                </div>
              )}
            </dl>
            {(actionFilterName || groupFilterName) && (
              <div className="settings-inline-actions">
                {actionFilterName && onOpenExemplars && (
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => onOpenExemplars(actionFilterName, actionFilterPopulation)}>
                    Filter exemplars
                  </button>
                )}
                {actionFilterName && onOpenEventDrilldown && (
                  <button type="button" className="btn btn-sm btn-ghost" onClick={() => onOpenEventDrilldown(actionFilterName, groupFilterName, actionFilterPopulation)}>
                    Inspect events
                  </button>
                )}
                {!actionFilterName && groupFilterName && onOpenEventDrilldown && (
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => onOpenEventDrilldown(undefined, groupFilterName)}>
                    Inspect group events
                  </button>
                )}
              </div>
            )}
          </div>

          {isNode && (incoming.length > 0 || outgoing.length > 0) && (
            <div className="settings-companion-card">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3 className="settings-companion-eyebrow">Connected paths</h3>
                  <strong>{incoming.length + outgoing.length} {incoming.length + outgoing.length === 1 ? 'link' : 'links'}</strong>
                </div>
              </div>
              <div className="run-report-rail-link-list">
                {incoming.map(edge => {
                  const source = nodeById.get(edge.from)
                  return (
                    <button
                      key={`in-${edge.id}`}
                      type="button"
                      className="btn btn-sm btn-ghost run-report-rail-link-btn"
                      onClick={() => onSelectAnalysisItem?.({ kind: 'analysis-edge', edge, analysis })}
                    >
                      From: {source?.label || edge.from}
                    </button>
                  )
                })}
                {outgoing.map(edge => {
                  const target = nodeById.get(edge.to)
                  return (
                    <button
                      key={`out-${edge.id}`}
                      type="button"
                      className="btn btn-sm btn-ghost run-report-rail-link-btn"
                      onClick={() => onSelectAnalysisItem?.({ kind: 'analysis-edge', edge, analysis })}
                    >
                      To: {target?.label || edge.to}
                    </button>
                  )
                })}
              </div>
            </div>
          )}

          {!isNode && (fromNode || toNode) && (
            <div className="settings-companion-card">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3 className="settings-companion-eyebrow">Connected endpoints</h3>
                </div>
              </div>
              <div className="settings-inline-actions">
                {fromNode && (
                  <button
                    type="button"
                    className="btn btn-sm btn-secondary"
                    onClick={() => onSelectAnalysisItem?.({ kind: 'analysis-node', node: fromNode, analysis })}
                  >
                    Inspect source node
                  </button>
                )}
                {toNode && (
                  <button
                    type="button"
                    className="btn btn-sm btn-secondary"
                    onClick={() => onSelectAnalysisItem?.({ kind: 'analysis-node', node: toNode, analysis })}
                  >
                    Inspect target node
                  </button>
                )}
              </div>
            </div>
          )}
        </div>
      )
    }

    return (
      <div className="settings-right-rail-panel-body" data-testid="run-report-rail-warning">
        <div className="settings-companion-card">
          <div className="settings-companion-card-header">
            <div className="settings-companion-card-heading">
              <h3 className="settings-companion-eyebrow">{selection.eyebrow || 'Run advisory'}</h3>
              <strong>{selection.title}</strong>
            </div>
            <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
              Clear
            </button>
          </div>
          <p className="settings-help-copy">{selection.summary}</p>
          {selection.details && selection.details.length > 0 && (
            <ul className="workspace-help-points">
              {selection.details.map(detail => (
                <li key={detail}>{detail}</li>
              ))}
            </ul>
          )}
        </div>
      </div>
    )
  }

  const companionTabs = hasFilters
    ? [
        {
          id: 'filters',
          label: 'Filters',
          badge: filtersActiveCount > 0 ? String(filtersActiveCount) : undefined,
          content: (
            <div className="settings-right-rail-panel-body" data-testid="run-report-right-rail-filters">
              {filtersSlot}
            </div>
          ),
        },
        { id: 'details', label: 'Details' },
        { id: 'help', label: 'Contextual help' },
      ]
    : undefined

  return (
    <WorkspaceCompanionRail
      storagePrefix="apexload.runReport"
      ariaLabel={hasFilters ? 'Run report filters, inspector and contextual help' : 'Run report inspector and contextual help'}
      testId="run-report-right-rail"
      panelName={hasFilters ? 'run report filters, details & contextual help panel' : 'run report details & contextual help panel'}
      collapsedLabel={
        hasFilters
          ? (filtersActiveCount > 0 ? `Filters (${filtersActiveCount}) & details` : 'Filters & details')
          : 'Details & help'
      }
      tabs={companionTabs}
      activeTab={hasFilters ? railTab : undefined}
      defaultTab={hasFilters ? 'filters' : 'details'}
      onTabChange={hasFilters ? setRailTab : undefined}
      collapsed={collapsed}
      onToggleCollapsed={onToggleCollapsed}
      detailsFocusTrigger={detailsFocusTrigger}
      helpFocusTrigger={helpFocusTrigger}
      defaultHelpTopic={defaultHelpTopic}
      activeHelpTopic={activeHelpTopic}
      onClearHelpTopic={onClearHelpTopic}
      currentHash={routeHash}
      detailsSlot={<>{factsStrip}{renderSelection()}</>}
    />
  )
}
