import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import LazyLoadBoundary from './LazyLoadBoundary'
import RunManagementEvidence from './RunManagementEvidence'
import ElasticRunEvidence from './ElasticRunEvidence'
import MonitorTimelinePlot from './MonitorTimelinePlot'
import { metricSlaMonitorLines, type MetricSlaLineSource } from './metricSlaChartLines'
import { monitorSeriesIdentity, providerBucketRange, monitorEntityLabel } from './monitorTimelineModel'
import DependencyEvidence from './DependencyEvidence'
import MonitorRunEvidence from './MonitorRunEvidence'
import { monitorMetricCatalog, nativeMonitorProvider } from './monitorProviderModel'
import type { MonitorSource, RunMonitorJob } from '../types/runMonitoring'
import { request } from '../hooks/apiClient'
import type { JsonSuccessResponseBody } from '../types/generated/openapi'
import { useMonitoringEnabled } from './useMonitoringCapabilities'
import type { AnalysisPoint } from '../types/analysis'
import type { MetricsHistoryPoint } from '../types'

// The run monitor timeline renders only under the live run's Diagnostics tab,
// so it lives in its own module and TestExecution loads it on use. The source
// management forms stay in RunMonitoring, which shares the two source types
// below.
export type ManagementSource = JsonSuccessResponseBody<'handleMonitorSources', '200'>[number]
export type Source = MonitorSource & Pick<ManagementSource, 'management_scope' | 'management_identity'>
type Job = Omit<RunMonitorJob, 'source'> & { source: Source }

// Prometheus run evidence loads with the monitor evidence section, in its own chunk.
const PrometheusRunEvidence = lazy(() => import('./PrometheusRunEvidence'))

export function RunMonitorTimeline({ projectId, testId, history, metricSlas }: { projectId?: string; testId: string; history: MetricsHistoryPoint[]; metricSlas?: readonly MetricSlaLineSource[] }) {
  const enabled = useMonitoringEnabled(projectId)
  const [jobs, setJobs] = useState<Job[]>([])
  const [source, setSource] = useState('')
  const [metric, setMetric] = useState('')
  const [dimensions, setDimensions] = useState('{}')
  const [window, setWindow] = useState<{ from: string; to: string }>()
  const [points, setPoints] = useState<(AnalysisPoint & { relative_time_ms?: number })[]>([])
  const [seriesIdentity, setSeriesIdentity] = useState('')
  const [evidenceSelection, setEvidenceSelection] = useState<Record<string, unknown>>({})
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const controller = useRef<AbortController | undefined>(undefined)
  const [loadedSelection, setLoadedSelection] = useState('')
  const selectionKey = JSON.stringify([testId, source, metric, dimensions, window])
  const selectedJob = jobs.find(job => job.source.id === source)
  const canonicalProvider = nativeMonitorProvider(selectedJob?.source.pack)
  const collecting = Boolean(selectedJob && ['collecting', 'reconciling', 'draining'].includes(selectedJob.state))
  useEffect(() => {
    const c = new AbortController()
    setLoadedSelection(''); setJobs([]); setPoints([]); setError(''); setBusy(false); setSource(''); setWindow(undefined)
    const refresh = () => { if (enabled) void request<Job[]>(`/tests/${encodeURIComponent(testId)}/monitors`, { signal: c.signal }).then(j => { if (!c.signal.aborted) setJobs(j) }).catch(e => { if (!c.signal.aborted) setError(String(e)) }) }
    refresh()
    const timer = globalThis.setInterval(refresh, 10000)
    return () => { clearInterval(timer); c.abort(); controller.current?.abort() }
  }, [testId, enabled])
  const load = useCallback(async () => {
    controller.current?.abort(); const c = new AbortController(); controller.current = c; setBusy(true); setError('')
    try {
      const filters = JSON.parse(dimensions) as Record<string, string>
      if (!filters || Array.isArray(filters) || typeof filters !== 'object' || Object.values(filters).some(v => typeof v !== 'string')) throw new Error('Dimensions must be a JSON object of string values.')
      const collected: typeof points = []; let afterJob = ''; let afterSequence = -1; let afterKey = ''
      for (let pageNumber = 0; ; pageNumber++) {
        if (pageNumber >= 100) throw new Error('Monitoring evidence exceeds the scan limit; narrow the requested selection.')
        const query = new URLSearchParams({ metric, source_id: source, dimensions: JSON.stringify(filters), ...(canonicalProvider ? { after_key: afterKey } : { after_job: afterJob, after_sequence: String(afterSequence) }) })
        if (window) { query.set('from', window.from); query.set('to', window.to) }
        const page = await request<{ points: typeof points; has_more: boolean; after_job: string; after_sequence: number; after_key?: string }>(`/tests/${encodeURIComponent(testId)}/monitor-series?${query}`, { signal: c.signal })
        collected.push(...page.points); if (collected.length > 10000) throw new Error('Series exceeds 10,000 points. Use a bounded comparison window in Analysis.')
        if (!page.has_more) break
        if (canonicalProvider) { if (!page.after_key || page.after_key === afterKey) throw new Error('Monitoring pagination did not advance.'); afterKey = page.after_key }
        else { afterJob = page.after_job; afterSequence = page.after_sequence }
      }
      const identities = new Set(collected.map(monitorSeriesIdentity))
      if (!c.signal.aborted) { setLoadedSelection(selectionKey); setPoints(collected); setEvidenceSelection({ source_id: source, metric, dimensions: filters, window }); setSeriesIdentity(current => identities.has(current) ? current : collected[0] ? monitorSeriesIdentity(collected[0]) : '') }
    } catch (e) { if (!c.signal.aborted) setError(String(e)) } finally { if (!c.signal.aborted) setBusy(false) }
  }, [testId, source, metric, dimensions, window, canonicalProvider, selectionKey])
  useEffect(() => {
    if (!enabled || !collecting || busy || loadedSelection !== selectionKey) return
    const timer = setInterval(() => void load(), 60000)
    return () => clearInterval(timer)
  }, [enabled, collecting, busy, loadedSelection, selectionKey, load])
  if (!enabled || !jobs.length) return <RunManagementEvidence projectId={projectId} testId={testId} />
  const clearLoaded = () => { controller.current?.abort(); setBusy(false); setPoints([]); setLoadedSelection('') }
  const identities = [...new Map(points.map(point => [monitorSeriesIdentity(point), point])).entries()]
  const selectedPoints = points.filter(point => monitorSeriesIdentity(point) === seriesIdentity)
  return <section className="tx-section" aria-label="Run monitor evidence">
    <RunManagementEvidence projectId={projectId} testId={testId} />
    <DependencyEvidence testId={testId} projectId={projectId} select={(source, metric, from, to) => { clearLoaded(); setSource(source); setMetric(metric); setDimensions('{}'); setWindow({ from, to }) }} />
    <LazyLoadBoundary title="Prometheus evidence could not be loaded."><Suspense fallback={null}><PrometheusRunEvidence testId={testId} jobs={jobs} sourceId={source || undefined} /></Suspense></LazyLoadBoundary>
    <MonitorRunEvidence testId={testId} jobs={jobs} sourceId={source || undefined} />
    <ElasticRunEvidence testId={testId} jobs={jobs} sourceId={source || undefined} />
    <h3>Run monitor evidence</h3>{window && <p>Selected interval: {window.from} – {window.to} <button type="button" className="btn btn-ghost btn-sm" onClick={() => { clearLoaded(); setWindow(undefined) }}>Clear time window</button></p>}<p>Aligned by elapsed wall time, including pauses. Associations do not establish causation. Loaded selections refresh every 60 seconds during collection and reconciliation.</p>
    <ul>{jobs.map(j => <li key={j.id}>{j.source.name} · {j.state} · {j.next_sequence} accepted batches{j.coverage_reason ? ` · ${j.coverage_reason}` : ''}</li>)}</ul>
    {error && <p role="alert">{error}</p>}
    <label>Monitor source<select value={source} onChange={e => { clearLoaded(); setSource(e.target.value) }}><option value="">Select a source</option>{jobs.map(j => <option key={j.id} value={j.source.id}>{j.source.name}</option>)}</select></label>
    <label>Metric name<input list={`monitor-metrics-${testId}`} value={metric} onChange={e => { clearLoaded(); setMetric(e.target.value) }} /></label>
    <datalist id={`monitor-metrics-${testId}`}>{monitorMetricCatalog(selectedJob?.source).map(item => <option key={item.name} value={item.name}>{item.unit} · {item.path}</option>)}</datalist>
    <label>Dimensions (JSON)<input value={dimensions} onChange={e => { clearLoaded(); setDimensions(e.target.value) }} /></label>
    <button type="button" className="btn btn-secondary btn-sm" disabled={busy || !source || !metric} onClick={() => void load()}>{busy ? 'Loading…' : 'Refresh monitor overlay'}</button>
    {points.length > 0 && <><label>Observed monitor series<select value={seriesIdentity} onChange={event => setSeriesIdentity(event.target.value)}>{identities.map(([identity, point]) => <option key={identity} value={identity}>{point.metric_name} ({point.unit}) · {monitorEntityLabel(point, jobs.find(job => job.source.id === source)?.topology)}{point.provider ? ` · ${point.provider.statistic} / ${point.provider.query_window ? 'query window' : point.provider.name === 'prometheus' ? `${point.provider.evaluation_step_seconds}s evaluation grid` : `${point.provider.resolution_seconds}s`}` : ''}</option>)}</select></label><p>{selectedPoints.filter(p => p.quality === 'valid').length} valid / {selectedPoints.length} observed samples in the selected series. Missing or stale evidence is excluded.</p>{['appdynamics', 'dynatrace', 'elasticsearch', 'opensearch'].includes(selectedPoints[0]?.provider?.name || '') && selectedPoints[0]?.provider && !selectedPoints[0].provider.query_window && selectedPoints[0].provider.window_kind !== 'instant' && <p>First retained bucket: {providerBucketRange(selectedPoints[0], jobs.find(job => job.source.id === source)?.started_at, jobs.find(job => job.source.id === source)?.load_ended_at)}.</p>}{['appdynamics', 'dynatrace', 'elasticsearch', 'opensearch'].includes(selectedPoints[0]?.provider?.name || '') && selectedPoints[0]?.provider && !selectedPoints[0].provider.query_window && selectedPoints[0].provider.window_kind !== 'instant' && <p>Source bucket statistic: {selectedPoints[0].provider.statistic} · resolution {selectedPoints[0].provider.resolution_seconds} seconds · {selectedPoints.filter(point => point.provider?.settled).length} settled buckets. Source buckets are not raw transaction samples.</p>}{selectedPoints[0]?.provider?.window_kind === 'instant' && <p>Instantaneous component observations are source API snapshots and carry no fabricated bucket interval.</p>}{selectedPoints[0]?.provider?.name === 'prometheus' && <p>Prometheus evaluation step: {selectedPoints[0].provider.evaluation_step_seconds}s. Source freshness: {selectedPoints.every(point => point.provider?.freshness_known) ? 'known' : 'unknown for some observations'}. Expression evaluation timestamps are not raw scrape timestamps.</p>}<MonitorTimelinePlot runId={testId} selection={evidenceSelection} points={selectedPoints} history={history} window={window} slaLines={metricSlaMonitorLines(metricSlas, selectedPoints[0] ? { ...selectedPoints[0], pack: selectedJob?.source.pack } : undefined)} /></>}
  </section>
}
