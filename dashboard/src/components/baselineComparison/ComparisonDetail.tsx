import JavaHTTPDiagnostics from '../JavaHTTPDiagnostics'
import SeriesChartExport from "../SeriesChartExport"
import { chartTooltipContentStyle, chartTooltipLabelStyle } from '../chartTooltipTheme'
import { useState } from 'react'
import { CartesianGrid, Legend, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import MessagingDiagnostics from '../MessagingDiagnostics'
import SlideOverDrawer from '../ux/SlideOverDrawer'
import { AnatomyDiffSection } from './AnatomyDiffSection'
import BaselineMetricSlas from './BaselineMetricSlas'
import type { AnatomyLoad } from './useAnatomyReports'
import { comparisonColors, comparisonVerdictLabel, difference, measurementValue, metricSlaComparisonRows, number, resourceMeanLabel, resourceProviderLabel, type ComparisonRow, type ComparisonSnapshot, type Measurement } from './model'
import { parseAppViewFromHash, scopeAppViewToWorkspace, viewToLocationHash, workspaceScopeForAppView } from '../../appRouting'


// anatomy holds each compared run's time anatomy for the transaction diff; without it the section is left out.
export function ComparisonDetail({ row, snapshot, onClose, anatomy, onRetryAnatomy, currentHash }: { row: ComparisonRow; snapshot: ComparisonSnapshot; onClose: () => void; anatomy?: Record<string, AnatomyLoad>; onRetryAnatomy?: () => void; currentHash?: string }) {
  const [chart, setChart] = useState<'load' | 'elapsed'>('load')
  const resource = row.id.startsWith('resource/')
  const prometheus = resource && row.provider?.name === 'prometheus'
  const meanLabel = resourceMeanLabel(row)
  const workspaceScope = workspaceScopeForAppView(parseAppViewFromHash(currentHash || window.location.hash))
  const withRelease = (releaseName: string | undefined, runName: string | undefined, fallback: string) => {
    const base = runName || fallback
    return releaseName ? `${releaseName} · ${base}` : base
  }
  const series = [{ id: snapshot.current.id, name: withRelease(snapshot.current.release_name, snapshot.current.name, 'Current'), measurement: row.current, window: row.window }, ...snapshot.baselines.map(run => ({ id: run.id, name: withRelease(run.release_name, run.name, run.id), measurement: row.baselines[run.id]?.measurement, window: row.baselines[run.id]?.window }))]
  const unitSuffix = resource ? (row.unit ? ` (${row.unit})` : '') : ' (ms)'
  const metrics: Array<[keyof Measurement, string]> = [['samples', prometheus ? 'Eligible grid evaluations' : 'Samples'], ['successes', 'Successful samples'], ['errors', 'Errors'], ['mean', resource ? meanLabel : 'Successful mean (ms)'], ...(!prometheus ? [['p50', `P50${unitSuffix}`], ['p90', `P90${unitSuffix}`], ['p95', `P95${unitSuffix}`], ['p99', `P99${unitSuffix}`]] as Array<[keyof Measurement, string]> : []), ['min', `Minimum${unitSuffix}`], ['max', `Maximum${unitSuffix}`], ['coverage_pct', prometheus ? 'Evaluation grid coverage %' : 'Coverage (%)'], ['instances', 'Instances']]
  if (resource) metrics.splice(1, 2)
  else if (series.some(run => run.measurement?.attempts)) metrics.unshift(['attempts', 'Attempts, timed or not'])
  if (!resource) metrics.push(['throughput', 'Attempts (/s)'], ['successful_throughput', 'Successful TPS (/s)'], ['error_pct', 'Error rate (%)'])
  const exportRows = series.flatMap(run => (chart === 'load' ? (run.measurement && run.window ? [{ coordinate: run.window.load, value: measurementValue(run.measurement, resource ? 'mean' : 'p95', resource) }] : []) : (run.measurement?.points ?? []).map(point => ({ coordinate: point.seconds, value: point.value }))).map(point => ({ ...point, run_id: run.id, run_name: run.name, coverage_pct: run.measurement?.coverage_pct, window: run.window, java_http: run.measurement?.java_http, java_population: run.measurement?.java_http?.population ?? run.measurement?.samples })))
  return (
    <SlideOverDrawer
      open
      headerTag="h2"
      widthPx={920}
      className="bc-drawer"
      title={row.name}
      subtitle={`${row.source} · ${row.group || 'Whole workload'}`}
      closeLabel="Close details"
      onClose={onClose}
    >
      <p>{snapshot.rule_version} · {row.unit || 'Unit unverified'} · Recorded window {number(row.window?.start_seconds)}–{number(row.window?.end_seconds)} seconds</p>
      {prometheus && <section aria-label="Prometheus comparison identity"><p>{resourceProviderLabel(row)}</p><p>Backend: {row.provider?.backend_profile}. Query definition: {row.provider?.definition_hash}. Statistic: {row.provider?.statistic}.</p><p>Only compatible saved queries, full label identities, units and evaluation steps are compared. Missing evaluations reduce coverage. Rates, totals and request percentiles are not reconstructed from these values.</p></section>}
      <label>Chart alignment <select value={chart} onChange={e => setChart(e.target.value as 'load' | 'elapsed')}><option value="load">Matched observed load</option><option value="elapsed">Elapsed time within run</option></select></label>
      <div className="bc-chart"><SeriesChartExport id="baseline-detail" title={`${row.name} comparison`} rows={exportRows} axes={[{ key: "coordinate", label: chart === "load" ? "Observed VUsers" : "Elapsed seconds", value: point => point.coordinate }, { key: "run", label: "Run ID", value: point => point.run_id }, { key: "name", label: "Run name", value: point => point.run_name }, { key: "coverage", label: "Coverage (%)", value: point => point.coverage_pct }, { key: "window", label: "Selected window", value: point => point.window }, { key: "java_population", label: "Java action population", value: point => point.java_http ? point.java_population : undefined }, { key: "java_http", label: "Java representation evidence (versioned)", value: point => point.java_http }]} series={[{ key: "value", label: chart === "load" ? (resource ? meanLabel : "Successful P95") : (resource ? prometheus ? "Prometheus expression evaluation" : "Resource observation" : "Maximum successful bucket latency"), unit: row.unit }]} context={{ source: row.source, identity: row.id, provider: row.provider, group: row.group, alignment: chart, policy: snapshot.rule_version }}><ResponsiveContainer width="100%" height={260}><LineChart><CartesianGrid strokeDasharray="3 3" /><XAxis dataKey={chart === 'load' ? 'load' : 'seconds'} type="number" domain={['dataMin', 'dataMax']} label={{ value: chart === 'load' ? 'Observed VUsers' : 'Seconds since run start', position: 'insideBottom', offset: -3 }} /><YAxis /><Tooltip contentStyle={chartTooltipContentStyle} labelStyle={chartTooltipLabelStyle} /><Legend />{series.map((run, i) => <Line key={run.id} name={run.name} data={chart === 'load' ? (run.measurement && run.window ? [{ load: run.window.load, value: measurementValue(run.measurement, resource ? 'mean' : 'p95', resource) }] : []) : run.measurement?.points || []} dataKey="value" stroke={comparisonColors[i]} dot={{ r: 3, fill: comparisonColors[i], stroke: comparisonColors[i], strokeOpacity: 1 }} strokeOpacity={chart === 'elapsed' ? 0 : 1} connectNulls={false} isAnimationActive={false} />)}</LineChart></ResponsiveContainer></SeriesChartExport></div>
      <p>{prometheus ? 'Points describe settled expression evaluations. The window mean weights each eligible evaluation equally; absent grid cells remain missing.' : chart === 'load' ? 'Each point is the selected stable window: successful P95 for transactions, time-weighted mean for resources.' : resource ? 'Captured resource measurements shown as points; gaps are excluded from coverage calculations.' : 'Each elapsed-time point shows maximum successful latency in its time bucket.'}</p>
      <div className="bc-table-scroll"><table data-table-pagination="off"><thead><tr><th scope="col">Metric</th>{series.map(run => <th scope="col" key={run.id}>{run.name}</th>)}</tr></thead><tbody>{metrics.map(([key, label]) => <tr key={key}><th scope="row">{label}</th>{series.map(run => <td key={run.id}>{number(measurementValue(run.measurement, key, resource))}</td>)}</tr>)}</tbody></table></div>
      {!resource && anatomy && <AnatomyDiffSection row={row} snapshot={snapshot} anatomy={anatomy} onRetry={onRetryAnatomy} />}
      {!resource && series.map(run => run.measurement?.java_http ? <section key={`java-${run.id}`} aria-label={`Java representation evidence for ${run.name}`}><h3>{run.name}</h3><JavaHTTPDiagnostics evidence={{ version: 1, actions: { [row.name]: { population: run.measurement.java_http.population ?? run.measurement.samples, diagnostics: run.measurement.java_http } } }} /></section> : null)}
      {!resource && <MessagingDiagnostics series={series.map(run => ({name: run.name, messaging: run.measurement?.messaging}))} />}
      <h3>Comparison evidence</h3>{snapshot.baselines.map((run, i) => { const cell = row.baselines[run.id]; return <section key={run.id} className="bc-detail-evidence"><h4 style={{ borderLeft: `4px solid ${comparisonColors[i + 1]}`, paddingLeft: 8 }}>{run.release_name} · {run.name}</h4><p>{cell?.approximate ? 'Approximate' : 'Exact or unavailable'} load match: {number(row.window?.load)} vs {number(cell?.window?.load)} VUsers. {resource ? 'Mean' : 'P95'} change: {resource && cell?.delta === undefined ? 'Change unavailable' : difference(measurementValue(row.current, resource ? 'mean' : 'p95', resource), measurementValue(cell?.measurement, resource ? 'mean' : 'p95', resource))} {row.unit}</p><p>Reference window {number(cell?.window?.start_seconds)}–{number(cell?.window?.end_seconds)} seconds · {cell?.window?.direction || 'unavailable'} load</p><ul>{cell?.qualification?.length ? cell.qualification.map((reason, index) => <li key={index}>{reason}</li>) : <li>Recorded comparison checks passed. Advisory only.</li>}</ul><a href={viewToLocationHash(scopeAppViewToWorkspace({ page: 'report', testId: run.id, section: 'setup', focus: 'telemetry' }, workspaceScope))}>Open baseline evidence</a></section> })}
      {!resource && series.some(run => run.measurement?.sla?.length) && <section><h3>Recorded whole-run SLA results</h3>{series.map(run => <div key={run.id}><h4>{run.name}</h4>{run.measurement?.sla?.map((sla, i) => <p key={i}>{sla.transaction}: {comparisonVerdictLabel(sla.status)} · {number(sla.met_pct)}% met · {number(sla.threshold_ms)} ms threshold</p>)}</div>)}</section>}
      {/* Run-level, so every row's detail shows it: after the transaction SLA results, as those are also whole-run outcomes. */}
      <BaselineMetricSlas rows={metricSlaComparisonRows(snapshot)} baselines={snapshot.baselines} />
      <details className="run-report-subdisclosure"><summary>Evaluation policy</summary><pre>{JSON.stringify(snapshot.policy, null, 2)}</pre></details>
      <p>Resource changes are contemporaneous evidence. They do not establish which transaction caused a system change.</p>
    </SlideOverDrawer>
  )
}
