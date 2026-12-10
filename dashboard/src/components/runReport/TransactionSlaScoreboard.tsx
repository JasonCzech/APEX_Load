import { useMemo, useRef, useState } from 'react'
import { useVirtualizer, type VirtualItem } from '@tanstack/react-virtual'

import type {
  MetricsHistoryPoint,
  RunArchiveActionStats,
  RunArchiveSLARow,
  TransactionEvent,
  TransactionResponseTimeSLAResult,
} from '../../types'
import { formatMs, formatMsValue, formatNumber } from './runReportModel'
import { MISSING_VALUE, type MetricPopulation } from './reportPresentation'
import { formatDateTime } from '../../utils/dateTime'
import { formatFixed } from '../../utils/numberFormat'
import PercentileQualityMark from '../PercentileQualityMark'
import { formatTransactionSlaSourceLabel } from '../testExecutionChartModel'
import FieldHelpTip from '../ux/FieldHelpTip'
import { formatMetric, metricLabel, SLA_SCOREBOARD_LABEL, SLA_STATUS_KINDS, slaStatusLabel } from './metricVocabulary'
import type { ReportScoreboardSort, ReportViewState } from './reportViewState'
import { otherRequestsLabel, otherRequestsOpenByDefault, shortAutomaticName, type TransactionCollapse } from './transactionCollapseModel'
import {
  buildScoreboardItems,
  DEFAULT_SCOREBOARD_SORT,
  groupScoreboardRows,
  orderScoreboardItems,
  scoreboardCollapsing,
  scoreboardGroupList,
  scoreboardRowStatusLabel,
  UNGROUPED_SCOREBOARD_GROUP,
  type ScoreboardEntry,
  type ScoreboardItem,
  type ScoreboardResultFilter,
  type ScoreboardSortDir,
  type ScoreboardSortKey,
} from './slaScoreboardModel'
import { MarginCell, SparklineCell } from './charts/ScoreboardCells'
import { SPARKLINE_EAGER_ROWS } from './charts/scoreboardCellsModel'
import type { ScoreboardGroup } from './charts/scoreboardGroupsModel'

type SortKey = ScoreboardSortKey
type SortDir = ScoreboardSortDir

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
  /**
   * The transaction population, collapsed: automatic per-request rows left
   * out and a one-to-one wrapper's request nested beneath it. Without it (or
   * with basis 'none') every recorded row is listed.
   */
  collapse?: TransactionCollapse
  /** The report's shareable view state: `sort` and `result`. Without it both are local. */
  viewState?: ReportViewState
  /** Reports the key a change touched; undefined returns it to its default. */
  onViewStateChange?: (change: ReportViewState) => void
  /**
   * The merged summary history (mergeTimelineHistory): each row's average
   * response time over the run is drawn from it as a sparkline. Without it
   * the column is not shown.
   */
  history?: readonly MetricsHistoryPoint[]
  /** Group parents (scoreboardGroups): rows are listed beneath their groups, each collapsible. */
  groups?: readonly ScoreboardGroup[]
}

/** Groups open by themselves while the table has no more rows than this. */
const GROUPS_OPEN_MAX_ROWS = 50

/** The header of rows that belong to no group. */
const UNGROUPED: ScoreboardGroup = UNGROUPED_SCOREBOARD_GROUP

type ResultFilter = ScoreboardResultFilter

const DEFAULT_SORT: ReportScoreboardSort = DEFAULT_SCOREBOARD_SORT

const rowStatusLabel = scoreboardRowStatusLabel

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

function NameText({ name, display }: { name: string; display?: string }) {
  // The full name stays on hover (and in every export); a button carrying it says it in its accessible name.
  return display && display !== name ? <span title={name}>{display}</span> : <>{name}</>
}

/** A shortened name's full text, as the accessible name of the button that shows it. */
function fullNameLabel(name: string, display: string | undefined, prefix = ''): string | undefined {
  return display && display !== name ? `${prefix}${name}` : undefined
}

function ScoreboardRow({
  row,
  showResponseTimeColumns,
  showMissedColumn,
  showMargin,
  sparkHistory,
  lazySpark,
  selected,
  selectedAction,
  onSelect,
}: {
  row: ScoreboardItem
  showResponseTimeColumns: boolean
  showMissedColumn: boolean
  showMargin: boolean
  /** Set when the sparkline column is shown. */
  sparkHistory?: readonly MetricsHistoryPoint[]
  lazySpark: boolean
  selected?: boolean
  selectedAction?: string
  onSelect?: (action: string, group?: string) => void
}) {
  const targetMs = row.response_time_sla_ms ?? (row.has_sla ? row.sla_ms : undefined)
  const requiredPct = row.response_time_sla_required_met_pct
  const sourceLabel = formatTransactionSlaSourceLabel(row.response_time_sla_threshold_source)
  const isNotObserved = row.status === 'not_observed'
  const select = (name: string) => (row.group_name !== undefined ? onSelect?.(name, row.group_name) : onSelect?.(name))
  const nested = row.nested
  const nestedSelected = nested !== undefined && selectedAction === nested.name
  const nestedRow = row.nestedRow
  const nestedTargetMs = nestedRow ? nestedRow.response_time_sla_ms ?? (nestedRow.has_sla ? nestedRow.sla_ms : undefined) : undefined
  return (
    <>
      <tr className={selected ? 'selected' : ''} onClick={() => select(row.name)}>
        <td className="tx-name">
          {onSelect ? (
            <button
              type="button"
              className="transaction-sla-select"
              aria-pressed={Boolean(selected)}
              aria-label={fullNameLabel(row.name, row.display_name)}
              onClick={event => {
                event.stopPropagation()
                select(row.name)
              }}
            >
              <NameText name={row.name} display={row.display_name} />
            </button>
          ) : row.display_name && row.display_name !== row.name ? <abbr title={row.name}>{row.display_name}</abbr> : row.name}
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
        <td>{isNotObserved ? MISSING_VALUE : formatMetric('errorRate', row.error_pct, false)}</td>
        {/* Only a judged result is a status pill; no SLA is plain text. */}
        <td>{row.status === 'no_sla' ? slaStatusLabel('no_sla') : <span className={`run-report-sla-pill run-report-sla-${row.status}`}>{rowStatusLabel(row)}</span>}</td>
        {showMargin && <MarginCell row={row.whole ?? row} />}
        {sparkHistory && <SparklineCell history={sparkHistory} name={row.name} lazy={lazySpark} />}
      </tr>
      {nested && (
        // The one request this transaction sends: its own times and SLA result.
        <tr className={`run-report-scoreboard-nested${nestedSelected ? ' selected' : ''}`} onClick={() => select(nested.name)}>
          <td className="tx-name">
            <span aria-hidden="true">↳ </span>
            <span className="sr-only">Request: </span>
            {onSelect ? (
              <button
                type="button"
                className="transaction-sla-select"
                aria-pressed={nestedSelected}
                aria-label={fullNameLabel(nested.name, shortAutomaticName(nested.name))}
                onClick={event => {
                  event.stopPropagation()
                  select(nested.name)
                }}
              >
                <NameText name={nested.name} display={shortAutomaticName(nested.name)} />
              </button>
            ) : shortAutomaticName(nested.name) !== nested.name ? <abbr title={nested.name}>{shortAutomaticName(nested.name)}</abbr> : nested.name}
          </td>
          <td>{formatNumber(nested.stats.transactions, 0)}</td>
          <td>{formatMsValue(nested.stats.avg_response_ms)}</td>
          <td>{formatMsValue(nested.stats.min_response_ms)}</td>
          <td><PercentileQualityMark quality={nested.stats.percentile_quality} value={nested.stats.p50_ms} />{formatMsValue(nested.stats.p50_ms)}</td>
          <td><PercentileQualityMark quality={nested.stats.percentile_quality} value={nested.stats.p90_ms} />{formatMsValue(nested.stats.p90_ms)}</td>
          <td><PercentileQualityMark quality={nested.stats.percentile_quality} value={nested.stats.p95_ms} />{formatMsValue(nested.stats.p95_ms)}</td>
          <td><PercentileQualityMark quality={nested.stats.percentile_quality} value={nested.stats.p99_ms} />{formatMsValue(nested.stats.p99_ms)}</td>
          <td>{formatMsValue(nested.stats.max_response_ms)}</td>
          <td>{nestedTargetMs !== undefined ? formatMsValue(nestedTargetMs) : MISSING_VALUE}</td>
          {showResponseTimeColumns && (
            <>
              <td>{MISSING_VALUE}</td>
              {showMissedColumn && <td>{MISSING_VALUE}</td>}
              <td>{MISSING_VALUE}</td>
            </>
          )}
          <td>{formatNumber(nested.stats.errors, 0)}</td>
          <td>{formatMetric('errorRate', nested.stats.error_pct, false)}</td>
          {/* The request's own SLA result, when it has one; the transaction's is the row above. */}
          <td>{nestedRow && nestedRow.status !== 'no_sla' ? <span className={`run-report-sla-pill run-report-sla-${nestedRow.status}`}>{rowStatusLabel(nestedRow)}</span> : MISSING_VALUE}</td>
          {showMargin && (nestedRow ? <MarginCell row={nestedRow} /> : <td>{MISSING_VALUE}</td>)}
          {sparkHistory && <SparklineCell history={sparkHistory} name={nested.name} lazy={lazySpark} />}
        </tr>
      )}
    </>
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
  collapse,
  viewState,
  onViewStateChange,
  history,
  groups,
}: Props) {
  const [filter, setFilter] = useState('')
  const [localResult, setLocalResult] = useState<ResultFilter>('all')
  const [localSort, setLocalSort] = useState<ReportScoreboardSort>(DEFAULT_SORT)
  const resultFilter: ResultFilter = viewState ? (viewState.result ?? 'all') : localResult
  const sortState = viewState ? (viewState.sort ?? DEFAULT_SORT) : localSort
  const setResultFilter = (next: ResultFilter) => {
    if (!viewState) setLocalResult(next)
    onViewStateChange?.({ result: next === 'all' ? undefined : next })
  }
  const setSort = (next: ReportScoreboardSort) => {
    if (!viewState) setLocalSort(next)
    onViewStateChange?.({ sort: next.key === DEFAULT_SORT.key && next.dir === DEFAULT_SORT.dir ? undefined : next })
  }
  const tableWrapRef = useRef<HTMLDivElement | null>(null)

  const collapsing = scoreboardCollapsing({ population, collapse })

  const combinedRows = useMemo<ScoreboardItem[]>(
    () => buildScoreboardItems({ rows, actionsStats, responseTimeSlaResults, population, collapse }),
    [actionsStats, collapse, population, responseTimeSlaResults, rows],
  )

  const isActionPopulation = population === 'action'
  const effectiveSortKey: SortKey = isActionPopulation && sortState.key === 'result' ? 'volume' : sortState.key
  const sortDir = sortState.dir

  const needle = filter.trim().toLowerCase()
  const matchingRows = useMemo(
    () => orderScoreboardItems(combinedRows, { sort: sortState, result: resultFilter, needle, population }),
    [combinedRows, needle, population, resultFilter, sortState],
  )
  const mainRows = useMemo(() => matchingRows.filter(row => !row.other), [matchingRows])
  const otherMatches = useMemo(() => matchingRows.filter(row => row.other), [matchingRows])
  const otherTotal = useMemo(() => combinedRows.filter(row => row.other), [combinedRows])

  // "Other requests" opens by itself when one of its rows failed or came near
  // its limit, holds the selection, or matches a filter the reader set.
  const [otherOpen, setOtherOpen] = useState<boolean | undefined>(undefined)
  const filtering = needle !== '' || (resultFilter !== 'all' && !isActionPopulation)
  const otherIsOpen = (filtering && otherMatches.length > 0)
    || (otherOpen ?? otherRequestsOpenByDefault(otherTotal.map(row => row.status), otherTotal.some(row => row.name === selectedAction)))

  // Group parents (PT2.8): each group's rows beneath it, in the table's order;
  // rows in no group follow. A filter holds open the groups it matches in.
  const groupList = useMemo(() => scoreboardGroupList(groups, population), [groups, population])
  const [groupToggles, setGroupToggles] = useState<Record<string, boolean>>({})
  const groupsOpenByDefault = mainRows.length <= GROUPS_OPEN_MAX_ROWS
  type Entry = ScoreboardEntry | { kind: 'other-header' }
  const entries = useMemo<Entry[]>(() => {
    const list: Entry[] = groupScoreboardRows(mainRows, groupList, {
      sortKey: effectiveSortKey,
      sortDir,
      filtering,
      isOpen: (group, rows) => (filtering && (rows > 0 || group === UNGROUPED)) || (groupToggles[group.name] ?? groupsOpenByDefault),
    })
    if (otherMatches.length > 0 || (!filtering && otherTotal.length > 0)) list.push({ kind: 'other-header' })
    if (otherIsOpen) list.push(...otherMatches.map(row => ({ kind: 'row' as const, row })))
    return list
  }, [effectiveSortKey, filtering, groupList, groupToggles, groupsOpenByDefault, mainRows, otherIsOpen, otherMatches, otherTotal.length, sortDir])
  const entryKey = (entry: Entry | undefined, index: number) => !entry ? index
    : entry.kind === 'row' ? `row\n${entry.group ?? ''}\n${entry.row.name}`
      : entry.kind === 'group-header' ? `group\n${entry.group.name}` : 'other-header'

  const virtualizeRows = entries.length > 80
  const rowVirtualizer = useVirtualizer({
    count: entries.length,
    getScrollElement: () => tableWrapRef.current,
    estimateSize: index => (entries[index]?.kind === 'row' && (entries[index] as { row: ScoreboardItem }).row.nested ? 88 : 44),
    // Cached sizes follow their rows when a sort or filter moves them.
    getItemKey: index => entryKey(entries[index], index),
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
  const showMargin = !isActionPopulation
  const sparkHistory = history && !isActionPopulation ? history : undefined
  const lazySpark = entries.length > SPARKLINE_EAGER_ROWS
  const colCount = (!isActionPopulation && showResponseTimeColumns
    ? (showMissedColumn ? 16 : 15)
    : 13) + (showMargin ? 1 : 0) + (sparkHistory ? 1 : 0)
  const virtualRows = rowVirtualizer.getVirtualItems()
  const virtualTotalSize = rowVirtualizer.getTotalSize()
  const virtualPaddingTop = virtualRows.length > 0 ? virtualRows[0].start : 0
  const virtualPaddingBottom = virtualRows.length > 0 ? virtualTotalSize - virtualRows[virtualRows.length - 1].end : 0
  const entriesToRender = virtualizeRows
    ? virtualRows.map(virtualRow => ({ entry: entries[virtualRow.index], index: virtualRow.index, virtualItem: virtualRow }))
    : entries.map((entry, index) => ({ entry, index, virtualItem: null as VirtualItem | null }))

  const sort = (key: SortKey) => {
    if (effectiveSortKey === key) {
      setSort({ key, dir: sortDir === 'asc' ? 'desc' : 'asc' })
      return
    }
    setSort({ key, dir: key === 'name' ? 'asc' : 'desc' })
  }

  const headingTitle = isActionPopulation ? 'Request / action summary' : SLA_SCOREBOARD_LABEL
  const itemNoun = isActionPopulation ? 'requests / actions' : 'transactions'
  const collapseNote = !collapsing
    ? ''
    : collapsing.basis === 'anatomy'
      ? 'One row per script transaction: a transaction that sends exactly one request shows it beneath; other automatic per-request rows are under Other requests.'
      : 'One row per script transaction. The time anatomy is not available in full, so requests are not shown beneath their transactions; automatic per-request rows are under Other requests.'
  // Other requests are counted on their own, not as transactions.
  const mainTotal = combinedRows.length - otherTotal.length
  const otherCaption = otherTotal.length > 0 ? ` · ${otherTotal.length.toLocaleString()} other ${otherTotal.length === 1 ? 'request' : 'requests'}` : ''
  // While a filter holds Other requests open, the toggle has nothing to do.
  const otherForcedOpen = filtering && otherMatches.length > 0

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
          <p>{mainRows.length} of {mainTotal} {itemNoun} shown{otherCaption}</p>
          {collapseNote && <p className="run-report-muted" role="note">{collapseNote}</p>}
        </div>
        <div className="run-report-table-controls">
          <input aria-label={`Filter ${itemNoun}`} value={filter} onChange={event => setFilter(event.currentTarget.value)} placeholder={isActionPopulation ? 'Filter request or action' : 'Filter transaction'} />
          {!isActionPopulation && (
            <select aria-label="Filter by SLA result" value={resultFilter} onChange={event => setResultFilter(event.currentTarget.value as ResultFilter)}>
              <option value="all">All results</option>
              {SLA_STATUS_KINDS.map(kind => <option key={kind} value={kind}>{slaStatusLabel(kind)}</option>)}
            </select>
          )}
        </div>
      </div>
      <div className="run-report-table-wrap" ref={tableWrapRef}>
        <table data-table-pagination="off" className="run-report-table">
          <thead>
            <tr>
              <SortableTh label={isActionPopulation ? 'Action' : 'Transaction'} sortKey="name" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label={metricLabel('count', 'column')} sortKey="volume" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label={metricLabel('avgResponseTime', 'column')} sortKey="avg" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <th scope="col">Min (ms)</th>
              <SortableTh label={metricLabel('p50', 'column')} sortKey="p50" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label={metricLabel('p90', 'column')} sortKey="p90" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label={metricLabel('p95', 'column')} sortKey="p95" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              <SortableTh label={metricLabel('p99', 'column')} sortKey="p99" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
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
              <SortableTh label={metricLabel('errorRate', 'column')} sortKey="error" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />
              {isActionPopulation ? <th scope="col">Result</th> : <SortableTh label="Result" sortKey="result" activeKey={effectiveSortKey} direction={sortDir} onSort={sort} />}
              {showMargin && <th scope="col">SLA margin</th>}
              {sparkHistory && <th scope="col">Avg response time over run</th>}
            </tr>
          </thead>
          <tbody>
            {virtualizeRows && virtualPaddingTop > 0 && <tr aria-hidden="true"><td aria-hidden="true" colSpan={colCount} style={{ height: virtualPaddingTop }} /></tr>}
            {entriesToRender.map(({ entry, index }) => entry.kind === 'group-header' ? (
              <tr key={entryKey(entry, index)} className="rr-score-group" data-group={entry.group.name}>
                <th scope="rowgroup" colSpan={colCount}>
                  <button type="button" className="btn btn-ghost btn-sm" aria-expanded={entry.open} disabled={filtering && entry.rows > 0}
                    onClick={() => setGroupToggles(current => ({ ...current, [entry.group.name]: !entry.open }))}>
                    <span aria-hidden="true">{entry.open ? '▾' : '▸'}</span> {entry.group.label}
                  </button>
                  <small>
                    {' '}{entry.rows.toLocaleString()} {entry.rows === 1 ? 'transaction' : 'transactions'}
                    {entry.group.totals && <> · {formatNumber(entry.group.totals.transactions, 0)} samples · {metricLabel('avgResponseTime', 'tile')} {formatMetric('avgResponseTime', entry.group.totals.avg_response_ms)} · {metricLabel('p95', 'tile')} {formatMetric('p95', entry.group.totals.p95_ms)} · {metricLabel('errorRate', 'tile')} {formatMetric('errorRate', entry.group.totals.error_pct)}</>}
                    {entry.group.stats && ' · rows show this group\u2019s figures; SLA result and margin are across the run'}
                  </small>
                </th>
              </tr>
            ) : entry.kind === 'other-header' ? (
              <tr key={entryKey(entry, index)} className="run-report-scoreboard-other">
                <th scope="rowgroup" colSpan={colCount}>
                  <button type="button" className="btn btn-ghost btn-sm" aria-expanded={otherIsOpen} onClick={() => setOtherOpen(!otherIsOpen)} disabled={otherForcedOpen}>
                    <span aria-hidden="true">{otherIsOpen ? '▾' : '▸'}</span> {otherRequestsLabel(otherTotal.length)}
                  </button>
                  <small> Automatic per-request rows not shown beneath a transaction.</small>
                </th>
              </tr>
            ) : (
              <ScoreboardRow
                key={entryKey(entry, index)}
                row={entry.row}
                showResponseTimeColumns={!isActionPopulation && showResponseTimeColumns}
                showMissedColumn={!isActionPopulation && showMissedColumn}
                showMargin={showMargin}
                sparkHistory={sparkHistory}
                lazySpark={lazySpark}
                selected={selectedAction === entry.row.name}
                selectedAction={selectedAction}
                onSelect={onSelectAction}
              />
            ))}
            {virtualizeRows && virtualPaddingBottom > 0 && <tr aria-hidden="true"><td aria-hidden="true" colSpan={colCount} style={{ height: virtualPaddingBottom }} /></tr>}
          </tbody>
        </table>
      </div>
      {virtualizeRows && (
        <table className="sr-only" aria-label={`Complete ${SLA_SCOREBOARD_LABEL}`}>
          <tbody>
            {[...mainRows, ...otherMatches].flatMap(row => [
              <tr key={row.name}>
                <td>{row.other ? `${otherRequestsLabel(otherTotal.length)}: ${row.name}` : row.name}</td>
                <td>{formatNumber(row.volume, 0)}</td>
                <td>{rowStatusLabel(row)}</td>
              </tr>,
              ...(row.nested ? [
                <tr key={`${row.name}\n${row.nested.name}`}>
                  <td>Request of {row.name}: {row.nested.name}</td>
                  <td>{formatNumber(row.nested.stats.transactions, 0)}</td>
                  <td>{row.nestedRow && row.nestedRow.status !== 'no_sla' ? rowStatusLabel(row.nestedRow) : MISSING_VALUE}</td>
                </tr>,
              ] : []),
            ])}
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
