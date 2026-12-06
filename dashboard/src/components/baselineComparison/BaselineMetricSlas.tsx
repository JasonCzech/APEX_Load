import { formatMetricSlaValue, metricSlaStatusLabel } from '../metricSlaModel'
import { metricSlaComparisonLimit, type MetricSlaComparison, type MetricSlaComparisonSide, type RunIdentity } from './model'

function side(value: MetricSlaComparisonSide | undefined) {
  if (!value) return <span className="run-report-muted">Not judged</span>
  return <>
    <span className="sr-only">SLA status: </span>{metricSlaStatusLabel(value.status)}
    {value.observed !== undefined && <> · {formatMetricSlaValue(value.observed, value.unit)}</>}
    {/* Each side names its statistic: a baseline may have judged the same SLA differently. */}
    <small className="bc-document-tuple">Limit: {metricSlaComparisonLimit(value)}</small>
  </>
}

// BaselineMetricSlas pairs each metric SLA's outcome in the current run with each baseline's. Not part of the
// regression verdict. It is shown in the comparison detail after the transaction SLA results (placement "detail",
// a section of the drawer), and as a workspace panel when the comparison has no row whose detail could show it.
export default function BaselineMetricSlas({ rows, baselines, placement = 'detail' }: { rows?: MetricSlaComparison[]; baselines: RunIdentity[]; placement?: 'detail' | 'workspace' }) {
  if (!rows?.length) return null
  const Heading = placement === 'workspace' ? 'h2' : 'h3'
  // Two baselines of one scenario can share a run name: the release tells them apart, as in the detail's other tables.
  const columnName = (run: RunIdentity) => run.release_name ? `${run.release_name} · ${run.name || run.id}` : run.name || run.id
  return <section className={placement === 'workspace' ? 'run-report-panel' : undefined} aria-label="Metric SLA comparison">
    <Heading>Metric SLAs</Heading>
    <p className="run-report-muted">Each run's result against the limit it was judged with. Limits can differ between runs. Not part of the regression verdict.</p>
    <div className="bc-table-scroll"><table data-table-pagination="off"><thead><tr><th scope="col">Metric SLA</th><th scope="col">Current</th>{baselines.map(run => <th scope="col" key={run.id}>{columnName(run)}</th>)}</tr></thead><tbody>
      {rows.map(row => <tr key={row.key}>
        <th scope="row">{row.description}{row.legacy && <small className="bc-document-tuple">Provider-pinned</small>}</th>
        <td>{side(row.current)}</td>
        {baselines.map(run => <td key={run.id}>{side(row.baselines[run.id])}</td>)}
      </tr>)}
    </tbody></table></div>
  </section>
}
