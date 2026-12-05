import { formatMetricSlaValue, metricSlaStatisticLabel, metricSlaStatusLabel } from '../metricSlaModel'
import type { MetricSlaComparison, MetricSlaComparisonSide, RunIdentity } from './model'

const comparatorText: Record<string, string> = { lt: 'less than', lte: 'at most', gt: 'greater than', gte: 'at least', eq: 'equal to', neq: 'not equal to' }

function side(value: MetricSlaComparisonSide | undefined) {
  if (!value) return <span className="run-report-muted">Not judged</span>
  return <>
    <span className="sr-only">SLA status: </span>{metricSlaStatusLabel(value.status)}
    {value.observed !== undefined && <> · {formatMetricSlaValue(value.observed, value.unit)}</>}
    {/* Each side names its statistic: a baseline may have judged the same SLA differently. */}
    <small className="bc-document-tuple">Limit: {metricSlaStatisticLabel(value.statistic).toLowerCase()} {comparatorText[value.comparator] || value.comparator} {formatMetricSlaValue(value.threshold, value.unit)}</small>
  </>
}

// BaselineMetricSlas pairs each metric SLA's outcome in the current run with each baseline's. Not part of the regression verdict.
export default function BaselineMetricSlas({ rows, baselines }: { rows?: MetricSlaComparison[]; baselines: RunIdentity[] }) {
  if (!rows?.length) return null
  return <section className="run-report-panel" aria-label="Metric SLA comparison">
    <h2>Metric SLAs</h2>
    <p className="run-report-muted">Each run's result against the limit it was judged with. Limits can differ between runs. Not part of the regression verdict.</p>
    <div className="bc-table-scroll"><table data-table-pagination="off"><thead><tr><th scope="col">Metric SLA</th><th scope="col">Current</th>{baselines.map(run => <th scope="col" key={run.id}>{run.name || run.id}</th>)}</tr></thead><tbody>
      {rows.map(row => <tr key={row.key}>
        <th scope="row">{row.description}{row.legacy && <small className="bc-document-tuple">Provider-pinned</small>}</th>
        <td>{side(row.current)}</td>
        {baselines.map(run => <td key={run.id}>{side(row.baselines[run.id])}</td>)}
      </tr>)}
    </tbody></table></div>
  </section>
}
