import { Fragment, useMemo, useState } from 'react'

import type { RunArchiveLoadLevelSummary, RunArchiveReport } from '../../types'
import { formatFixed } from '../../utils/numberFormat'
import { formatTimeCompact } from '../../utils/timeUtils'
import PercentileQualityMark from '../PercentileQualityMark'
import SegmentedControl from '../ux/SegmentedControl'
import { groupBreakdown, groupBreakdownLabel, stageSummaryKey, type GroupBreakdownStats } from './groupBreakdownModel'
import { MISSING_VALUE, populationLabels, type MetricPopulation } from './reportPresentation'
import { formatMsValue, formatNumber, formatPct, type ReportKpi } from './runReportModel'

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
}

// Groups start expanded while the whole table stays short.
const EXPANDED_ROW_LIMIT = 60
const COLUMNS = 9

const TABLE_KPIS = new Set(['avgLatency', 'p95', 'p99', 'errorRate'])

function StatCells({ stats, deltas }: { stats?: GroupBreakdownStats; deltas?: Partial<Record<'avgLatency' | 'p95' | 'errorRate', ReportKpi>> }) {
  const delta = (kpi?: ReportKpi) => kpi?.delta ? <span className={`run-report-delta run-report-delta-${kpi.deltaTone || 'neutral'}`}>{kpi.delta}</span> : null
  const rate = stats?.average_rate_per_second
  return <>
    <td>{formatNumber(stats?.transactions, 0)}</td>
    <td>{formatNumber(stats?.errors, 0)}</td>
    <td>{formatPct(stats?.error_pct)}{delta(deltas?.errorRate)}</td>
    <td>{formatMsValue(stats?.avg_response_ms)}{delta(deltas?.avgLatency)}</td>
    <td>{formatMsValue(stats?.p90_ms)}</td>
    <td><PercentileQualityMark quality={stats?.percentile_quality} />{formatMsValue(stats?.p95_ms)}{delta(deltas?.p95)}</td>
    <td>{formatMsValue(stats?.max_response_ms)}</td>
    <td>{rate === undefined ? formatNumber(undefined) : formatNumber(rate, 2)}</td>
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
}: Props) {
  const breakdown = useMemo(() => groupBreakdown(report, population), [report, population])
  const itemCount = breakdown.groups.reduce((total, group) => total + group.items.length, 0)
  const [collapsed, setCollapsed] = useState<Set<string>>(() => itemCount > EXPANDED_ROW_LIMIT ? new Set(breakdown.groups.map(group => group.name)) : new Set())
  const [filter, setFilter] = useState('')
  const [mode, setMode] = useState<'groups' | 'stages'>('groups')
  const stages = loadLevels ?? report.load_level_summaries ?? []
  const hasStages = stages.length > 0
  const effectiveMode = hasStages ? mode : 'groups'
  const query = filter.trim().toLocaleLowerCase()
  const itemNoun = population === 'action' ? 'Request' : population === 'transaction' ? 'Transaction' : 'Record'
  type BreakdownFact = { id: string; label: string; value: string; tone: ReportKpi['tone']; percentileQuality?: ReportKpi['percentileQuality']; delta?: string; deltaTone?: ReportKpi['deltaTone'] }
  const deltas = Object.fromEntries(kpis.filter(kpi => TABLE_KPIS.has(kpi.id)).map(kpi => [kpi.id, kpi]))
  const facts: BreakdownFact[] = showFacts
    ? [
        ...kpis.filter(kpi => !TABLE_KPIS.has(kpi.id)),
        {
          id: 'completeness',
          label: 'Evidence coverage',
          value: report.completeness ? `${formatNumber(report.completeness.score_pct, 0)}%` : MISSING_VALUE,
          tone: report.completeness && report.completeness.score_pct >= 95 ? 'good' : report.completeness && report.completeness.score_pct >= 75 ? 'warn' : 'danger',
        },
      ]
    : []
  const toggle = (name: string) => setCollapsed(current => {
    const next = new Set(current)
    if (next.has(name)) next.delete(name)
    else next.add(name)
    return next
  })
  const groups = breakdown.groups.map(group => ({
    ...group,
    items: query ? group.items.filter(item => item.name.toLocaleLowerCase().includes(query) || groupBreakdownLabel(group.name).toLocaleLowerCase().includes(query)) : group.items,
  })).filter(group => !query || group.items.length > 0)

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
              : `${populationLabels[population]} · whole captured run.${breakdown.ungrouped && itemCount > 0 ? ' This report has no per-group breakdown, so each row covers every group.' : ''}`}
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
                <th scope="col">VUsers</th>
                <th scope="col">Observed</th>
                <th scope="col">Requests</th>
                <th scope="col">Errors</th>
                <th scope="col">Error rate (%)</th>
                <th scope="col">TPS (/s)</th>
                <th scope="col">P50 (ms)</th>
                <th scope="col">P90 (ms)</th>
                <th scope="col">P95 (ms)</th>
                <th scope="col">P99 (ms)</th>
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
                    <td>{level.target_vusers}</td>
                    <td>{formatTimeCompact(level.observed_duration_seconds)}</td>
                    <td>{level.requests.toLocaleString()}</td>
                    <td>{level.errors.toLocaleString()}</td>
                    <td>{formatFixed(level.error_rate_pct, 2)}%</td>
                    <td>{formatFixed(level.throughput, 1)}</td>
                    <td><PercentileQualityMark quality={level.percentile_quality} />{formatFixed(level.p50_ms, 1)}</td>
                    <td><PercentileQualityMark quality={level.percentile_quality} />{formatFixed(level.p90_ms, 1)}</td>
                    <td><PercentileQualityMark quality={level.percentile_quality} />{formatFixed(level.p95_ms, 1)}</td>
                    <td><PercentileQualityMark quality={level.percentile_quality} />{formatFixed(level.p99_ms, 1)}</td>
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
                <th scope="col">Count</th>
                <th scope="col">Errors</th>
                <th scope="col">Error rate</th>
                <th scope="col">Avg (ms)</th>
                <th scope="col">P90 (ms)</th>
                <th scope="col">P95 (ms)</th>
                <th scope="col">Max (ms)</th>
                <th scope="col">Rate (/s)</th>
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
                  {open && group.items.map(item => {
                    const isSelected = selectedTransaction === item.name
                    return (
                      <tr key={item.name} className={`run-report-group-breakdown-item${isSelected ? ' selected' : ''}`}>
                        <th scope="row">
                          {onSelectTransaction ? (
                            <button
                              type="button"
                              className="transaction-sla-select"
                              aria-pressed={isSelected}
                              onClick={() => onSelectTransaction(item.name, breakdown.ungrouped ? undefined : group.name)}
                            >
                              {item.name}
                            </button>
                          ) : item.name}
                        </th>
                        <StatCells stats={item.stats} />
                      </tr>
                    )
                  })}
                </Fragment>
              })}
              {groups.length === 0 && <tr><td colSpan={COLUMNS} className="run-report-muted">{query ? 'No group or name matches the filter.' : `No ${populationLabels[population].toLowerCase()} were recorded.`}</td></tr>}
            </tbody>
          </table>
        </div>
      )}
      {breakdown.truncated && effectiveMode === 'groups' && <p className="run-report-muted" role="note">This run recorded more group and name pairs than the report keeps; some rows are missing. Group totals and the whole-run row cover every record.</p>}
    </section>
  )
}
