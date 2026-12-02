import { useMemo, useRef, useState } from 'react'
import { useVirtualizer, type VirtualItem } from '@tanstack/react-virtual'

import type {
  RunArchiveActionStats,
  RunArchiveSLARow,
  TransactionEvent,
  TransactionResponseTimeSLAResult,
} from '../../types'
import { formatMs, formatMsValue, formatNumber, formatPct } from './runReportModel'
import { MISSING_VALUE, type MetricPopulation } from './reportPresentation'
import { formatDateTime } from '../../utils/dateTime'
import { formatFixed } from '../../utils/numberFormat'
import PercentileQualityMark from '../PercentileQualityMark'
import { formatTransactionSlaSourceLabel } from '../testExecutionChartModel'
import FieldHelpTip from '../ux/FieldHelpTip'

type SortKey = 'name' | 'volume' | 'avg' | 'p50' | 'p90' | 'p95' | 'p99' | 'errors' | 'error' | 'result'
type SortDir = 'asc' | 'desc'

interface Props {
  rows: RunArchiveSLARow[]
  actionsStats?: Record<string, RunArchiveActionStats>
  responseTimeSlaResults?: TransactionResponseTimeSLAResult[]
  population?: MetricPopulation
  selectedAction?: string
  drilldownTransactions?: TransactionEvent[]
  loadingTransactions?: boolean
  hideDrilldown?: boolean
  reportFocus?: string
  onSelectAction?: (action: string, group?: string) => void
}

type ScoreboardItem = RunArchiveSLARow & {
  avg_ms?: number
  errors?: number
  missed_pct?: number
  group_name?: string
}

const RESULT_FILTERS = ['all', 'fail', 'warn', 'pass', 'not_observed', 'na'] as const

function resultLabel(kind: string) {
  if (kind === 'fail') return 'Fail'
  if (kind === 'warn') return 'Warn'
  if (kind === 'pass') return 'Pass'
  if (kind === 'not_observed') return 'Not observed'
  // No SLA, no result: the same mark the SLA column shows.
  return MISSING_VALUE
}

function sortValue(row: ScoreboardItem, key: SortKey) {
  switch (key) {
    case 'volume': return row.volume
    case 'avg': return row.avg_ms ?? -1
    case 'p50': return row.p50_ms ?? -1
    case 'p90': return row.p90_ms ?? -1
    case 'p95': return row.p95_ms
    case 'p99': return row.p99_ms ?? -1
    case 'errors': return row.errors ?? -1
    case 'error': return row.error_pct
    case 'result': return row.result_kind
    case 'name':
    default:
      return row.name.toLowerCase()
  }
}

function compareRows(a: ScoreboardItem, b: ScoreboardItem, key: SortKey, dir: SortDir) {
  const left = sortValue(a, key)
  const right = sortValue(b, key)
  const factor = dir === 'asc' ? 1 : -1
  if (typeof left === 'number' && typeof right === 'number') return factor * (left - right)
  return factor * String(left).localeCompare(String(right))
}

function SortableTh({ label, sortKey, activeKey, direction, onSort }: {
  label: string
  sortKey: SortKey
  activeKey: SortKey
  direction: SortDir
  onSort: (key: SortKey) => void
}) {
  const active = activeKey === sortKey
  return (
    <th scope="col" aria-sort={active ? (direction === 'asc' ? 'ascending' : 'descending') : undefined}>
      <button className="run-report-table-sort" type="button" onClick={() => onSort(sortKey)}>
        {label}<span aria-hidden="true">{active ? (direction === 'asc' ? ' ↑' : ' ↓') : ''}</span>
      </button>
    </th>
  )
}

function ScoreboardRow({
  row,
  showResponseTimeColumns,
  showMissedColumn,
  selected,
  onSelect,
}: {
  row: ScoreboardItem
  showResponseTimeColumns: boolean
  showMissedColumn: boolean
  selected?: boolean
  onSelect?: (action: string, group?: string) => void
}) {
  const targetMs = row.response_time_sla_ms ?? (row.has_sla ? row.sla_ms : undefined)
  const requiredPct = row.response_time_sla_required_met_pct
  const sourceLabel = formatTransactionSlaSourceLabel(row.response_time_sla_threshold_source)
  const isNotObserved = row.result_kind === 'not_observed'
  return (
    <tr className={selected ? 'selected' : ''} onClick={() => (row.group_name !== undefined ? onSelect?.(row.name, row.group_name) : onSelect?.(row.name))}>
      <td className="tx-name">
        {onSelect ? (
          <button
            type="button"
            className="transaction-sla-select"
            aria-pressed={Boolean(selected)}
            onClick={event => {
              event.stopPropagation()
              if (row.group_name !== undefined) onSelect(row.name, row.group_name)
              else onSelect(row.name)
            }}
          >
            {row.name}
          </button>
        ) : row.name}
      </td>
      <td>{formatNumber(row.volume, 0)}</td>
      <td>{formatMsValue(isNotObserved ? undefined : row.avg_ms)}</td>
      <td>{formatMsValue(isNotObserved ? undefined : row.min_ms)}</td>
      <td><PercentileQualityMark quality={row.percentile_quality} value={isNotObserved ? undefined : row.p50_ms} />{formatMsValue(isNotObserved ? undefined : row.p50_ms)}</td>
      <td><PercentileQualityMark quality={row.percentile_quality} value={isNotObserved ? undefined : row.p90_ms} />{formatMsValue(isNotObserved ? undefined : row.p90_ms)}</td>
      <td><PercentileQualityMark quality={row.percentile_quality} value={isNotObserved ? undefined : row.p95_ms} />{formatMsValue(isNotObserved ? undefined : row.p95_ms)}</td>
      <td><PercentileQualityMark quality={row.percentile_quality} value={isNotObserved ? undefined : row.p99_ms} />{formatMsValue(isNotObserved ? undefined : row.p99_ms)}</td>
      <td>{formatMsValue(isNotObserved ? undefined : row.max_ms)}</td>
      <td>{targetMs !== undefined ? formatMsValue(targetMs) : MISSING_VALUE}</td>
      {showResponseTimeColumns && (
        <>
          <td>{requiredPct !== undefined ? `${requiredPct % 1 === 0 ? requiredPct : formatFixed(requiredPct, 2)}%` : MISSING_VALUE}</td>
          {showMissedColumn && (
            <td>{isNotObserved || row.missed_pct === undefined ? MISSING_VALUE : `${formatFixed(row.missed_pct, 2)}%`}</td>
          )}
          <td>{sourceLabel ?? MISSING_VALUE}</td>
        </>
      )}
      <td>{isNotObserved ? MISSING_VALUE : formatNumber(row.errors, 0)}</td>
      <td>{isNotObserved ? MISSING_VALUE : formatPct(row.error_pct)}</td>
      {/* Only a judged result is a status pill; no SLA is plain text, as in the SLA column. */}
      <td>{row.result_kind === 'na' ? <span title="No SLA">{MISSING_VALUE}</span> : <span className={`run-report-sla-pill run-report-sla-${row.result_kind}`}>{resultLabel(row.result_kind)}</span>}</td>
    </tr>
  )
}

export default function TransactionSlaScoreboard({
  rows,
  actionsStats,
  responseTimeSlaResults,
  population = 'transaction',
  selectedAction,
  drilldownTransactions = [],
  loadingTransactions,
  hideDrilldown = false,
  reportFocus,
  onSelectAction,
}: Props) {
  const [filter, setFilter] = useState('')
  const [resultFilter, setResultFilter] = useState<(typeof RESULT_FILTERS)[number]>('all')
  const [sortKey, setSortKey] = useState<SortKey>(population === 'transaction' ? 'result' : 'volume')
  const [sortDir, setSortDir] = useState<SortDir>('desc')
  const tableWrapRef = useRef<HTMLDivElement | null>(null)

  const rtByName = useMemo(() => {
    const map = new Map<string, TransactionResponseTimeSLAResult>()
    for (const item of responseTimeSlaResults ?? []) {
      if (!item.transaction) continue
      const existing = map.get(item.transaction)
      if (!existing || item.status === 'fail' || (existing.status !== 'fail' && item.missed_pct > existing.missed_pct)) {
        map.set(item.transaction, item)
      }
    }
    return map
  }, [responseTimeSlaResults])

  const combinedRows = useMemo<ScoreboardItem[]>(() => {
    if ((population === 'action' || (population !== 'transaction' && rows.length === 0)) && actionsStats) {
      return Object.entries(actionsStats).map(([name, stats]) => ({
        name,
        volume: stats.transactions,
        avg_ms: stats.avg_response_ms,
        min_ms: stats.min_response_ms,
        p50_ms: stats.p50_ms,
        p90_ms: stats.p90_ms,
        p95_ms: stats.p95_ms ?? 0,
        p99_ms: stats.p99_ms,
        max_ms: stats.max_response_ms,
        percentile_quality: stats.percentile_quality,
        errors: stats.errors,
        error_pct: stats.error_pct,
        has_sla: false,
        result_kind: 'na' as const,
        result: 'N/A',
      }))
    }
    if (rows.length === 0 && population === 'transaction' && (responseTimeSlaResults?.length ?? 0) > 0) {
      return (responseTimeSlaResults ?? []).map(rt => {
        const stats = actionsStats?.[rt.transaction]
        const resultKind = rt.status === 'fail' ? 'fail' : rt.status === 'not_observed' ? 'not_observed' : rt.status === 'pass' ? 'pass' : 'na'
        return {
          name: rt.transaction || 'No named transaction observed',
          group_name: rt.group,
          volume: stats?.transactions ?? rt.eligible_success_count,
          avg_ms: stats?.avg_response_ms,
          min_ms: stats?.min_response_ms,
          p50_ms: stats?.p50_ms,
          p90_ms: stats?.p90_ms,
          p95_ms: stats?.p95_ms ?? 0,
          p99_ms: stats?.p99_ms,
          max_ms: stats?.max_response_ms,
          percentile_quality: stats?.percentile_quality,
          errors: stats?.errors ?? rt.excluded_error_count,
          error_pct: stats?.error_pct ?? 0,
          has_sla: true,
          sla_ms: rt.threshold_ms,
          response_time_sla_ms: rt.threshold_ms,
          response_time_sla_required_met_pct: rt.required_met_pct > 0 ? rt.required_met_pct : 95,
          response_time_sla_threshold_source: rt.threshold_source,
          missed_pct: rt.missed_pct,
          result_kind: resultKind,
          result: resultLabel(resultKind),
        }
      })
    }
    return rows.map(row => {
      const stats = actionsStats?.[row.name]
      const rt = rtByName.get(row.name)
      return {
        ...row,
        group_name: rt?.group,
        avg_ms: stats?.avg_response_ms,
        errors: stats?.errors,
        response_time_sla_ms: row.response_time_sla_ms ?? rt?.threshold_ms,
        response_time_sla_required_met_pct: row.response_time_sla_required_met_pct ?? (rt ? (rt.required_met_pct > 0 ? rt.required_met_pct : 95) : undefined),
        response_time_sla_threshold_source: row.response_time_sla_threshold_source ?? rt?.threshold_source,
        missed_pct: rt?.missed_pct ?? (row.response_time_sla_met_pct !== undefined ? Math.max(0, 100 - row.response_time_sla_met_pct) : undefined),
      }
    })
  }, [actionsStats, population, responseTimeSlaResults, rows, rtByName])

  const isActionPopulation = population === 'action'
  const effectiveSortKey: SortKey = isActionPopulation && sortKey === 'result' ? 'volume' : sortKey

  const filteredRows = useMemo(() => {
    const needle = filter.trim().toLowerCase()
    return combinedRows
      .filter(row => isActionPopulation || resultFilter === 'all' || row.result_kind === resultFilter)
      .filter(row => !needle || row.name.toLowerCase().includes(needle) || row.result.toLowerCase().includes(needle))
      .sort((a, b) => compareRows(a, b, effectiveSortKey, sortDir))
  }, [combinedRows, effectiveSortKey, filter, isActionPopulation, resultFilter, sortDir])

  const virtualizeRows = filteredRows.length > 80
  const rowVirtualizer = useVirtualizer({
    count: filteredRows.length,
    getScrollElement: () => tableWrapRef.current,
    estimateSize: () => 44,
    overscan: 10,
  })
  const showResponseTimeColumns = useMemo(
    () => combinedRows.some(
      row =>
        row.response_time_sla_ms !== undefined
        || row.response_time_sla_required_met_pct !== undefined
        || Boolean(row.response_time_sla_threshold_source),
    ),
    [combinedRows],
  )
  const showMissedColumn = useMemo(
    () => showResponseTimeColumns && Boolean(responseTimeSlaResults && responseTimeSlaResults.length > 0),
    [responseTimeSlaResults, showResponseTimeColumns],
  )
  const colCount = !isActionPopulation && showResponseTimeColumns
    ? (showMissedColumn ? 16 : 15)
    : 13
  const virtualRows = rowVirtualizer.getVirtualItems()
  const virtualTotalSize = rowVirtualizer.getTotalSize()
  const virtualPaddingTop = virtualRows.length > 0 ? virtualRows[0].start : 0
  const virtualPaddingBottom = virtualRows.length > 0 ? virtualTotalSize - virtualRows[virtualRows.length - 1].end : 0
  const rowsToRender = virtualizeRows
    ? virtualRows.map(virtualRow => ({ row: filteredRows[virtualRow.index], virtualItem: virtualRow }))
    : filteredRows.map(row => ({ row, virtualItem: null as VirtualItem | null }))

  const sort = (key: SortKey) => {
    if (effectiveSortKey === key) {
      setSortDir(current => current === 'asc' ? 'desc' : 'asc')
      return
    }
    setSortKey(key)
    setSortDir(key === 'name' ? 'asc' : 'desc')
  }

  const headingTitle = isActionPopulation ? 'Request / action summary' : 'Transaction SLA scoreboard'
  const itemNoun = isActionPopulation ? 'requests / actions' : 'transactions'

  if (combinedRows.length === 0) {
    return (
      <section className="run-report-panel" aria-label={headingTitle} data-report-focus={reportFocus} data-help-topic="sla-scoreboard">
        <h2>{headingTitle}</h2>
        <p>No {itemNoun} samples are available for this run.</p>
      </section>
    )
  }

  return (
    <section className="run-report-panel run-report-scoreboard" aria-label={headingTitle} data-report-focus={reportFocus} data-help-topic="sla-scoreboard">
      <div className="run-report-section-heading">
        <div>
          <div className="field-label-with-help">
            <h2>{headingTitle}</h2>
            {!isActionPopulation && showResponseTimeColumns && (
              <FieldHelpTip label="About SLA compliance evaluation">
                Response-time SLA compliance evaluates successful named transactions against each threshold; technical failures are counted in Errors and Error rate.
              </FieldHelpTip>
            )}
          </div>
          <p>{filteredRows.length} of {combinedRows.length} {itemNoun} shown</p>
        </div>
        <div className="run-report-table-controls">
          <input aria-label={`Filter ${itemNoun}`} value={filter} onChange={event => setFilter(event.currentTarget.value)} placeholder={isActionPopulation ? 'Filter request or action' : 'Filter transaction'} />
          {!isActionPopulation && (
            <select aria-label="Filter by SLA result" value={resultFilter} onChange={event => setResultFilter(event.currentTarget.value as (typeof RESULT_FILTERS)[number])}>
              {RESULT_FILTERS.map(value => <option key={value} value={value}>{value === 'all' ? 'All results' : value === 'na' ? 'No SLA' : resultLabel(value)}</option>)}
            </select>
          )}
        </div>
      </div>
      <div className="run-report-table-wrap" ref={tableWrapRef}>
        <table data-table-pagination="off" className="run-report-table">
          <thead>
            <tr>
              <SortableTh label={isActionPopulation ? 'Action' : 'Transaction'} sortKey="name" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label="Count" sortKey="volume" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label="Avg (ms)" sortKey="avg" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <th scope="col">Min (ms)</th>
              <SortableTh label="P50 (ms)" sortKey="p50" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label="P90 (ms)" sortKey="p90" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label="P95 (ms)" sortKey="p95" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label="P99 (ms)" sortKey="p99" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <th scope="col">Max (ms)</th>
              <th scope="col">SLA (ms)</th>
              {!isActionPopulation && showResponseTimeColumns && (
                <>
                  <th scope="col">Must meet</th>
                  {showMissedColumn && <th scope="col">Missed (%)</th>}
                  <th scope="col">Source</th>
                </>
              )}
              <SortableTh label="Errors" sortKey="errors" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label="Error rate" sortKey="error" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              {isActionPopulation ? <th scope="col">Result</th> : <SortableTh label="Result" sortKey="result" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />}
            </tr>
          </thead>
          <tbody>
            {virtualizeRows && virtualPaddingTop > 0 && <tr aria-hidden="true"><td aria-hidden="true" colSpan={colCount} style={{ height: virtualPaddingTop }} /></tr>}
            {rowsToRender.map(({ row }) => (
              <ScoreboardRow
                key={row.name}
                row={row}
                showResponseTimeColumns={!isActionPopulation && showResponseTimeColumns}
                showMissedColumn={!isActionPopulation && showMissedColumn}
                selected={selectedAction === row.name}
                onSelect={onSelectAction}
              />
            ))}
            {virtualizeRows && virtualPaddingBottom > 0 && <tr aria-hidden="true"><td aria-hidden="true" colSpan={colCount} style={{ height: virtualPaddingBottom }} /></tr>}
          </tbody>
        </table>
      </div>
      {virtualizeRows && (
        <table className="sr-only" aria-label="Complete transaction SLA scoreboard">
          <tbody>
            {filteredRows.map(row => (
              <tr key={row.name}>
                <td>{row.name}</td>
                <td>{formatNumber(row.volume, 0)}</td>
                <td>{row.result_kind === 'na' ? 'No SLA' : resultLabel(row.result_kind)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {!hideDrilldown && (
        <div className="run-report-drilldown">
          <h3>{selectedAction || 'Select a transaction'}</h3>
          {loadingTransactions ? (
            <p role="status">Loading drill-down…</p>
          ) : selectedAction && drilldownTransactions.length > 0 ? (
            <ul>
              {drilldownTransactions.slice(0, 5).map((event, index) => (
                <li key={`${event.timestamp}-${event.duration_ms}-${index}`}>
                  <span>{formatDateTime(event.timestamp, { seconds: true })}</span>
                  <strong>{formatMs(event.duration_ms)}</strong>
                  <em>{event.success ? 'ok' : event.error_message || 'error'}</em>
                </li>
              ))}
            </ul>
          ) : (
            <p>Drill-down samples appear here after selecting a transaction.</p>
          )}
        </div>
      )}
    </section>
  )
}
