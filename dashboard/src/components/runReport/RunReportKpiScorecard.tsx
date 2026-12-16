import { useMemo, useState } from 'react'

import type { MetricsHistoryPoint, RunArchiveReport } from '../../types'
import PercentileQualityMark from '../PercentileQualityMark'
import SegmentedControl from '../ux/SegmentedControl'
import { buildKpiBreakdown, formatKpiBreakdownThroughput, kpiBreakdownEntityLabel, type KpiBreakdownMode } from './kpiScorecardModel'
import { formatMetric } from './metricVocabulary'
import type { MetricPopulation } from './reportPresentation'
import { formatMsValue, formatNumber, type ReportKpi } from './runReportModel'
import type { TransactionCollapse } from './transactionCollapseModel'

interface Props {
  kpis: ReportKpi[]
  report?: RunArchiveReport | null
  population?: MetricPopulation
  collapse?: TransactionCollapse
  history?: readonly MetricsHistoryPoint[]
  mode?: KpiBreakdownMode
  onModeChange?: (mode: KpiBreakdownMode) => void
}

function sparklinePath(values: number[]): string {
  if (values.length < 2) return ''
  const min = Math.min(...values)
  const max = Math.max(...values)
  const span = max - min || 1
  return values.map((value, index) => {
    const x = values.length === 1 ? 0 : (index / (values.length - 1)) * 96
    const y = 26 - ((value - min) / span) * 22
    return `${index === 0 ? 'M' : 'L'} ${x.toFixed(2)} ${y.toFixed(2)}`
  }).join(' ')
}

function Sparkline({ values }: { values: number[] }) {
  const path = sparklinePath(values)
  if (!path) return null
  return (
    <svg className="run-report-sparkline" viewBox="0 0 96 28" role="img" aria-label="Recent trend">
      <path d={path} fill="none" stroke="currentColor" strokeWidth="1.75" vectorEffect="non-scaling-stroke" />
    </svg>
  )
}

export default function RunReportKpiScorecard({
  kpis,
  report,
  population = 'transaction',
  collapse,
  history,
  mode: controlledMode,
  onModeChange,
}: Props) {
  const [localMode, setLocalMode] = useState<KpiBreakdownMode>('overall')
  const mode = controlledMode ?? localMode
  const setMode = (next: KpiBreakdownMode) => {
    if (controlledMode === undefined) setLocalMode(next)
    onModeChange?.(next)
  }
  const breakdown = useMemo(
    () => buildKpiBreakdown(report, population, collapse, history, mode),
    [collapse, history, mode, population, report],
  )
  const entityOptionLabel = `By ${kpiBreakdownEntityLabel('transaction', population).toLowerCase()}`

  const tiles = (
    <div className="run-report-kpis">
      {kpis.map(kpi => {
        const hasSparkline = kpi.sparkline.length >= 2
        return (
          <article key={kpi.id} className={`run-report-kpi run-report-tone-${kpi.tone}${hasSparkline ? '' : ' run-report-kpi--no-sparkline'}`}>
            <div className="run-report-kpi-top">
              <p>{kpi.label}</p>
              <Sparkline values={kpi.sparkline} />
            </div>
            <div className="run-report-kpi-metric">
              <strong><PercentileQualityMark quality={kpi.percentileQuality} />{kpi.value}</strong>
              {kpi.delta && <span className={`run-report-delta run-report-delta-${kpi.deltaTone || 'neutral'}`}>{kpi.delta}</span>}
            </div>
          </article>
        )
      })}
    </div>
  )

  return (
    <section className="run-report-kpi-scorecard" aria-label="Run KPI scorecard" data-help-topic="kpi-scorecard">
      {report && (
        <div className="run-report-kpi-scorecard-bar">
          <span className="run-report-kpi-scorecard-heading">KPI breakdown</span>
          <SegmentedControl<KpiBreakdownMode>
            ariaLabel="KPI scorecard breakdown"
            value={mode}
            onChange={setMode}
            options={[
              { value: 'overall', label: 'Overall' },
              { value: 'group', label: 'By group' },
              { value: 'transaction', label: entityOptionLabel },
            ]}
          />
        </div>
      )}
      {tiles}
      {breakdown && (
        breakdown.rows.length > 0 ? (
          <div className="run-report-table-wrap run-report-kpi-breakdown-wrap" tabIndex={0} role="region" aria-label={`KPI scorecard breakdown by ${breakdown.entityLabel.toLowerCase()}, scrollable`}>
            <table
              data-table-pagination="off"
              className="run-report-table run-report-kpi-breakdown-table"
              aria-label={`KPI scorecard breakdown by ${breakdown.entityLabel.toLowerCase()}`}
            >
              <thead>
                <tr>
                  <th scope="col">{breakdown.entityLabel}</th>
                  <th scope="col" className="num">Count</th>
                  <th scope="col" className="num">Avg (ms)</th>
                  <th scope="col" className="num">P95 (ms)</th>
                  <th scope="col" className="num">P99 (ms)</th>
                  <th scope="col" className="num">Error rate</th>
                  <th scope="col" className="num">{breakdown.throughputLabel}</th>
                  {breakdown.hasPeakVusers && <th scope="col" className="num">Peak VUsers</th>}
                </tr>
              </thead>
              <tbody>
                {breakdown.rows.map(row => (
                  <tr key={row.key}>
                    <th scope="row">{row.name}</th>
                    <td className="num">{formatMetric('count', row.count)}</td>
                    <td className="num">{row.count > 0 ? formatMsValue(row.avgMs) : '—'}</td>
                    <td className="num"><PercentileQualityMark quality={typeof row.p95Ms === 'number' ? row.percentileQuality : undefined} />{formatMsValue(row.p95Ms)}</td>
                    <td className="num"><PercentileQualityMark quality={typeof row.p99Ms === 'number' ? row.percentileQuality : undefined} />{formatMsValue(row.p99Ms)}</td>
                    <td className="num">{formatMetric('errorRate', row.errorPct)}</td>
                    <td className="num">{formatKpiBreakdownThroughput(row.throughput)}</td>
                    {breakdown.hasPeakVusers && <td className="num">{formatNumber(row.peakVusers, 0)}</td>}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          breakdown.ungroupedNote && <p className="run-report-muted run-report-kpi-breakdown-note">{breakdown.ungroupedNote}</p>
        )
      )}
    </section>
  )
}
