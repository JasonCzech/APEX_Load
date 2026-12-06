import { Fragment, useMemo, useState } from 'react'

import type { RunArchiveLoadLevelSummary, RunArchiveReport } from '../../types'
import { formatTimeCompact } from '../../utils/timeUtils'
import PercentileQualityMark from '../PercentileQualityMark'
import SegmentedControl from '../ux/SegmentedControl'
import { groupBreakdown, groupBreakdownLabel, stageSummaryKey, type GroupBreakdownItem, type GroupBreakdownStats } from './groupBreakdownModel'
import { formatMetric, metricLabel, slaRowStatusKind } from './metricVocabulary'
import { populationLabels, type MetricPopulation } from './reportPresentation'
import type { ReportViewState } from './reportViewState'
import { formatMsValue, formatNumber, type ReportKpi } from './runReportModel'
import { otherRequestsLabel, otherRequestsOpenByDefault, shortAutomaticName, type TransactionCollapse } from './transactionCollapseModel'

interface Props {
  report: RunArchiveReport
  population: MetricPopulation
  /** The run's KPIs: the table's whole-run row carries their baseline deltas; the rest are run facts. */
  kpis: ReportKpi[]
  showFacts?: boolean
  loadLevels?: RunArchiveLoadLevelSummary[]
  selectedTransaction?: string
  onSelectTransaction?: (name: string, group?: string) => void
  selectedStageKey?: string
  onSelectStage?: (stage: RunArchiveLoadLevelSummary) => void
  /** The report's shareable view state: `stage` shows results by load stage. Without it the choice is local. */
  viewState?: ReportViewState
  /** Reports the key a change touched; undefined returns it to its default. */
  onViewStateChange?: (change: ReportViewState) => void
  /** Collapsed transactions (TransactionSlaScoreboard's); without it every recorded row is listed. */
  collapse?: TransactionCollapse
  /** The population's name as the page's population choice reads it; the shared name otherwise. */
  populationLabel?: string
}

// Groups start expanded while the whole table stays short.
const EXPANDED_ROW_LIMIT = 60
const COLUMNS = 9

const TABLE_KPIS = new Set(['avgLatency', 'p95', 'p99', 'errorRate'])

function StatCells({ stats, deltas }: { stats?: GroupBreakdownStats; deltas?: Partial<Record<'avgLatency' | 'p95' | 'errorRate', ReportKpi>> }) {
  const delta = (kpi?: ReportKpi) => kpi?.delta ? <span className={`run-report-delta run-report-delta-${kpi.deltaTone || 'neutral'}`}>{kpi.delta}</span> : null
  return <>
    <td>{formatMetric('count', stats?.transactions)}</td>
    <td>{formatNumber(stats?.errors, 0)}</td>
    <td>{formatMetric('errorRate', stats?.error_pct, false)}{delta(deltas?.errorRate)}</td>
    <td>{formatMetric('avgResponseTime', stats?.avg_response_ms, false)}{delta(deltas?.avgLatency)}</td>
    <td>{formatMetric('p90', stats?.p90_ms, false)}</td>
    <td><PercentileQualityMark quality={stats?.percentile_quality} />{formatMetric('p95', stats?.p95_ms, false)}{delta(deltas?.p95)}</td>
    <td>{formatMsValue(stats?.max_response_ms)}</td>
    <td>{formatMetric('throughputAverage', stats?.average_rate_per_second, false)}</td>
  </>
}

export default function RunReportGroupBreakdown({
  report,
  population,
  kpis,
  showFacts = true,
  loadLevels,
  selectedTransaction,
  onSelectTransaction,
  selectedStageKey,
  onSelectStage,
  viewState,
  onViewStateChange,
  collapse,
  populationLabel = populationLabels[population],
}: Props) {
  const breakdown = useMemo(() => groupBreakdown(report, population, collapse), [report, population, collapse])
  // Automatic names read as their method and path tail; the full name is on hover.
  const displayName = (name: string) => report.by_transaction?.[name]?.origin === 'auto_request' ? shortAutomaticName(name) : name
  const itemCount = breakdown.groups.reduce((total, group) => total + group.items.length, 0)
  const [collapsed, setCollapsed] = useState<Set<string>>(() => itemCount > EXPANDED_ROW_LIMIT ? new Set(breakdown.groups.map(group => group.name)) : new Set())
  const [filter, setFilter] = useState('')
  const [localMode, setLocalMode] = useState<'groups' | 'stages'>('groups')
  const mode = viewState ? (viewState.stage ? 'stages' : 'groups') : localMode
  const setMode = (next: 'groups' | 'stages') => {
    if (!viewState) setLocalMode(next)
    onViewStateChange?.({ stage: next === 'stages' ? true : undefined })
  }
  const stages = loadLevels ?? report.load_level_summaries ?? []
  const hasStages = stages.length > 0
  const effectiveMode = hasStages ? mode : 'groups'
  const query = filter.trim().toLocaleLowerCase()
  const itemNoun = population === 'action' ? 'Request' : population === 'transaction' ? 'Transaction' : 'Record'
  type BreakdownFact = { id: string; label: string; value: string; tone: ReportKpi['tone']; percentileQuality?: ReportKpi['percentileQuality']; delta?: string; deltaTone?: ReportKpi['deltaTone'] }
  const deltas = Object.fromEntries(kpis.filter(kpi => TABLE_KPIS.has(kpi.id)).map(kpi => [kpi.id, kpi]))
  // Evidence coverage is the header's Confidence chip, not a run fact here.
  const facts: BreakdownFact[] = showFacts ? kpis.filter(kpi => !TABLE_KPIS.has(kpi.id)) : []
  const toggle = (name: string) => setCollapsed(current => {
    const next = new Set(current)
    if (next.has(name)) next.delete(name)
    else next.add(name)
    return next
  })
  const groups = breakdown.groups.map(group => ({
    ...group,
    items: query ? group.items.filter(item => item.name.toLocaleLowerCase().includes(query) || Boolean(item.nested?.name.toLocaleLowerCase().includes(query)) || groupBreakdownLabel(group.name).toLocaleLowerCase().includes(query)) : group.items,
  })).filter(group => !query || group.items.length > 0)

  // Automatic rows not shown beneath a transaction: closed unless one of them
  // failed or came near its limit, or holds the selection.
  const [otherOpen, setOtherOpen] = useState<boolean | undefined>(undefined)
  const otherItems = query
    ? breakdown.otherRequests.filter(item => item.name.toLocaleLowerCase().includes(query) || groupBreakdownLabel(item.group ?? '').toLocaleLowerCase().includes(query))
    : breakdown.otherRequests
  const otherIsOpen = Boolean(query) || (otherOpen ?? otherRequestsOpenByDefault(
    breakdown.otherRequests.map(item => report.sla_rows?.[item.name] ? slaRowStatusKind(report.sla_rows[item.name]) : undefined),
    breakdown.otherRequests.some(item => item.name === selectedTransaction),
  ))

  const itemRow = (entry: GroupBreakdownItem, groupName: string, key: string, nested = false, showGroup = false) => {
    const isSelected = selectedTransaction === entry.name
    const shown = nested ? shortAutomaticName(entry.name) : displayName(entry.name)
    const shortened = shown !== entry.name
    const content = <>{shown}{showGroup && !breakdown.ungrouped && <small> · {groupBreakdownLabel(groupName)}</small>}</>
    return (
      <tr key={key} className={`run-report-group-breakdown-item${nested ? ' run-report-group-breakdown-nested' : ''}${isSelected ? ' selected' : ''}`}>
        <th scope="row" title={shortened ? entry.name : undefined}>
          {nested && <><span aria-hidden="true">↳ </span><span className="sr-only">Request: </span></>}
          {onSelectTransaction ? (
            <button
              type="button"
              className="transaction-sla-select"
              aria-pressed={isSelected}
              aria-label={shortened ? entry.name : undefined}
              onClick={() => onSelectTransaction(entry.name, breakdown.ungrouped ? undefined : groupName)}
            >
              {content}
            </button>
          ) : shortened ? <span aria-label={entry.name}>{content}</span> : content}
        </th>
        <StatCells stats={entry.stats} />
      </tr>
    )
  }

  return (
    <section
      className="run-report-panel run-report-group-breakdown"
      aria-label="Results by group and transaction"
      data-help-topic="group-breakdown"
    >
      <div className="run-report-section-heading">
        <div>
          <h2>
            {effectiveMode === 'stages'
              ? 'Performance by load stage'
              : `Results by group and ${itemNoun.toLowerCase()}`}
          </h2>
          <p>
            {effectiveMode === 'stages'
              ? 'Retained interval metrics for each stepped concurrency stage and aggregate load level.'
              : `${populationLabel} · whole captured run.${breakdown.ungrouped && itemCount > 0 ? ' This report has no per-group breakdown, so each row covers every group.' : ''}`}
          </p>
        </div>
        <div className="run-report-table-controls">
          {hasStages && (
            <SegmentedControl<'groups' | 'stages'>
              ariaLabel="Summary breakdown view"
              value={effectiveMode}
              onChange={setMode}
              options={[
                { value: 'groups', label: 'By group & transaction' },
                { value: 'stages', label: `By load stage (${stages.length})` },
              ]}
            />
          )}
          {effectiveMode === 'groups' && itemCount > 15 && (
            <input
              type="search"
              autoComplete="off"
              aria-label={`Filter groups and ${itemNoun.toLowerCase()}s`}
              value={filter}
              onChange={event => setFilter(event.currentTarget.value)}
              placeholder={`Filter group or ${itemNoun.toLowerCase()}`}
            />
          )}
        </div>
      </div>
      {facts.length > 0 && <dl className="run-report-group-breakdown-facts" aria-label="Run facts">
        {facts.map(kpi => <div key={kpi.id} className={`run-report-tone-${kpi.tone}`}>
          <dt>{kpi.label}</dt>
          <dd><PercentileQualityMark quality={kpi.percentileQuality} />{kpi.value}{kpi.delta && <span className={`run-report-delta run-report-delta-${kpi.deltaTone || 'neutral'}`}>{kpi.delta}</span>}</dd>
        </div>)}
      </dl>}

      {effectiveMode === 'stages' ? (
        <div className="run-report-table-wrap">
          <table data-table-pagination="off" className="run-report-table run-report-stage-table">
            <thead>
              <tr>
                <th scope="col">Group</th>
                <th scope="col">Stage</th>
                <th scope="col">{metricLabel('vusers', 'column')}</th>
                <th scope="col">Observed</th>
                <th scope="col">Requests</th>
                <th scope="col">Errors</th>
                <th scope="col">{metricLabel('errorRate', 'column')}</th>
                <th scope="col">{metricLabel('throughput', 'column')}</th>
                <th scope="col">{metricLabel('p50', 'column')}</th>
                <th scope="col">{metricLabel('p90', 'column')}</th>
                <th scope="col">{metricLabel('p95', 'column')}</th>
                <th scope="col">{metricLabel('p99', 'column')}</th>
              </tr>
            </thead>
            <tbody>
              {stages.map(level => {
                const key = stageSummaryKey(level)
                const isSelected = selectedStageKey === key
                return (
                  <tr key={key} className={isSelected ? 'selected' : ''}>
                    <td>{level.group === '__total__' ? 'Total' : level.group}</td>
                    <th scope="row">
                      {onSelectStage ? (
                        <button
                          type="button"
                          className="transaction-sla-select"
                          aria-pressed={isSelected}
                          onClick={() => onSelectStage(level)}
                        >
                          {level.name}{level.partial ? ' (partial)' : ''}
                        </button>
                      ) : (
                        <>{level.name}{level.partial ? ' (partial)' : ''}</>
                      )}
                    </th>
                    <td>{formatMetric('vusers', level.target_vusers)}</td>
                    <td>{formatTimeCompact(level.observed_duration_seconds)}</td>
                    <td>{level.requests.toLocaleString()}</td>
                    <td>{level.errors.toLocaleString()}</td>
                    <td>{formatMetric('errorRate', level.error_rate_pct, false)}</td>
                    <td>{formatMetric('throughput', level.throughput, false)}</td>
                    <td><PercentileQualityMark quality={level.percentile_quality} />{formatMetric('p50', level.p50_ms, false)}</td>
                    <td><PercentileQualityMark quality={level.percentile_quality} />{formatMetric('p90', level.p90_ms, false)}</td>
                    <td><PercentileQualityMark quality={level.percentile_quality} />{formatMetric('p95', level.p95_ms, false)}</td>
                    <td><PercentileQualityMark quality={level.percentile_quality} />{formatMetric('p99', level.p99_ms, false)}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="run-report-table-wrap">
          <table data-table-pagination="off" className="run-report-table run-report-group-breakdown-table">
            <thead>
              <tr>
                <th scope="col">Group / {itemNoun.toLowerCase()}</th>
                <th scope="col">{metricLabel('count', 'column')}</th>
                <th scope="col">Errors</th>
                <th scope="col">{metricLabel('errorRate', 'column')}</th>
                <th scope="col">{metricLabel('avgResponseTime', 'column')}</th>
                <th scope="col">{metricLabel('p90', 'column')}</th>
                <th scope="col">{metricLabel('p95', 'column')}</th>
                <th scope="col">Max (ms)</th>
                <th scope="col">{metricLabel('throughputAverage', 'column')}</th>
              </tr>
            </thead>
            <tbody>
              <tr className="run-report-group-breakdown-overall">
                <th scope="row">Whole run</th>
                <StatCells stats={breakdown.overall} deltas={deltas} />
              </tr>
              {groups.map(group => {
                const open = Boolean(query) || !collapsed.has(group.name)
                const label = breakdown.ungrouped ? 'All groups' : groupBreakdownLabel(group.name)
                return <Fragment key={group.name}>
                  <tr className="run-report-group-breakdown-group">
                    <th scope="row">
                      <button type="button" className="btn btn-ghost btn-sm" aria-expanded={open} onClick={() => toggle(group.name)} disabled={Boolean(query)}>
                        <span aria-hidden="true">{open ? '▾' : '▸'}</span> {label}
                      </button>
                      <small>{group.items.length.toLocaleString()} {group.items.length === 1 ? itemNoun.toLowerCase() : `${itemNoun.toLowerCase()}s`}</small>
                    </th>
                    {group.totals ? <StatCells stats={group.totals} /> : <td colSpan={COLUMNS - 1} className="run-report-muted">Group totals are not in this report.</td>}
                  </tr>
                  {open && group.items.flatMap(item => item.nested
                    ? [itemRow(item, group.name, item.name), itemRow(item.nested, group.name, `${item.name}\n${item.nested.name}`, true)]
                    : [itemRow(item, group.name, item.name)])}
                </Fragment>
              })}
              {otherItems.length > 0 && <Fragment>
                <tr className="run-report-group-breakdown-group run-report-group-breakdown-other">
                  <th scope="row">
                    <button type="button" className="btn btn-ghost btn-sm" aria-expanded={otherIsOpen} onClick={() => setOtherOpen(!otherIsOpen)} disabled={Boolean(query)}>
                      <span aria-hidden="true">{otherIsOpen ? '▾' : '▸'}</span> {otherRequestsLabel(breakdown.otherRequests.length)}
                    </button>
                    <small>Automatic per-request rows not shown beneath a transaction</small>
                  </th>
                  <td colSpan={COLUMNS - 1} className="run-report-muted">Each row is counted in its own group's totals.</td>
                </tr>
                {otherIsOpen && otherItems.map(item => itemRow(item, item.group ?? '', `other\n${item.group ?? ''}\n${item.name}`, false, true))}
              </Fragment>}
              {groups.length === 0 && otherItems.length === 0 && <tr><td colSpan={COLUMNS} className="run-report-muted">{query ? 'No group or name matches the filter.' : `No ${populationLabel.toLowerCase()} were recorded.`}</td></tr>}
            </tbody>
          </table>
        </div>
      )}
      {collapse && collapse.basis !== 'none' && population === 'transaction' && effectiveMode === 'groups' && <p className="run-report-muted" role="note">One row per script transaction: a transaction that sends exactly one request shows it beneath, other automatic per-request rows are under Other requests. The whole-run row counts script transactions only; group totals include every recorded row.</p>}
      {breakdown.truncated && effectiveMode === 'groups' && <p className="run-report-muted" role="note">This run recorded more group and name pairs than the report keeps; some rows are missing. Group totals and the whole-run row cover every record.</p>}
    </section>
  )
}
