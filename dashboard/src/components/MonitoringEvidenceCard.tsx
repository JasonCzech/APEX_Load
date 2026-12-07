import SeriesChartExport from "./SeriesChartExport"
import { useCallback, useEffect, useRef, useState } from 'react'
import { CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { request } from '../hooks/apiClient'
import type { PrometheusGraphsResponse } from '../types'
import { settingsHref } from './settingsNavigation'
import { formatDateTime } from '../utils/dateTime'
import { chartTooltipContentStyle, chartTooltipLabelStyle } from './chartTooltipTheme'

// access says whether the session may read the deployment-wide graphs (the
// controller's view_global_observers); they are not asked for otherwise.
export default function MonitoringEvidenceCard({
  canManage,
  access = 'allowed',
  currentHash,
  highlighted = false,
  onSummaryChange,
  onOpenHelp,
}: {
  canManage: boolean
  access?: 'allowed' | 'denied' | 'loading'
  currentHash?: string
  highlighted?: boolean
  onSummaryChange?: (summary: { loaded: boolean; seriesCount: number; error: string; access: 'allowed' | 'denied' | 'loading' }) => void
  onOpenHelp?: () => void
}) {
  const onSummaryChangeRef = useRef(onSummaryChange)
  onSummaryChangeRef.current = onSummaryChange
  const [minutes, setMinutes] = useState(60)
  const [data, setData] = useState<PrometheusGraphsResponse | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const generation = useRef(0)
  const invalidate = useCallback(() => { generation.current++ }, [])
  const refresh = useCallback(async () => {
    if (access !== 'allowed') return
    const current = ++generation.current
    setBusy(true)
    const end = new Date()
    const params = new URLSearchParams({ start: new Date(end.getTime() - minutes * 60000).toISOString(), end: end.toISOString(), step_seconds: String(Math.max(15, Math.ceil(minutes * 60 / 240))) })
    try {
      const result = await request<PrometheusGraphsResponse>(`/monitoring/prometheus/graphs?${params}`, { timeoutMs: 15000 })
      if (current === generation.current) { setData(result); setError('') }
    } catch (err) { if (current === generation.current) setError(err instanceof Error ? err.message : 'Unable to query datasource.') }
    finally { if (current === generation.current) setBusy(false) }
  }, [access, minutes])
  useEffect(() => { setData(null); setError(''); void refresh(); return invalidate }, [refresh, invalidate])
  const seriesCount = data?.graphs.reduce((sum, graph) => sum + graph.series.length, 0) ?? 0
  const loadedEvidence = Boolean(data)
  useEffect(() => {
    onSummaryChangeRef.current?.({ loaded: loadedEvidence, seriesCount, error, access })
  }, [access, error, loadedEvidence, seriesCount])
  const points = data?.graphs.flatMap(graph => graph.series.flatMap(series => series.values)).filter(point => Number.isFinite(point.value)) || []
  const latest = points.reduce((value, point) => Math.max(value, point.timestamp_ms || Date.parse(point.timestamp) || 0), 0)
  return <section className={`monitor-card monitor-evidence${highlighted ? ' monitor-card-highlighted' : ''}`} data-card-id="target-evidence" aria-labelledby="monitor-evidence-title">
    <div className="monitor-header">
      <h3 id="monitor-evidence-title">Datasource evidence</h3>
      {onOpenHelp && (
        <div className="monitor-header-actions">
          <button
            type="button"
            className="monitor-card-help-btn"
            aria-label="Explain Datasource evidence"
            data-monitor-help="target-evidence"
            onClick={onOpenHelp}
          >
            ?
          </button>
        </div>
      )}
    </div>
    <div className="monitor-body">
      <p>Deployment-wide Prometheus metrics. APM traces and collector snapshots have separate delivery checks below.</p>
      {access === 'denied' ? <p className="monitor-status-note">Deployment-wide metrics are shown to workspace-wide viewers and administrators.</p> : <>
      <div className="monitor-workflow-actions"><label>Metric timeframe<select value={minutes} onChange={event => setMinutes(Number(event.target.value))}><option value={15}>Last 15 minutes</option><option value={60}>Last hour</option><option value={1440}>Last 24 hours</option></select></label><button type="button" className="btn btn-secondary btn-sm" disabled={busy || access !== 'allowed'} onClick={() => void refresh()}>{busy ? 'Querying…' : 'Refresh evidence'}</button>{canManage && <a className="related-link" href={settingsHref('prometheus', currentHash)}>Configure datasource</a>}</div>
      {error && <p role="alert">{error} Previously loaded samples may be stale.</p>}
      <p role="status">{busy || access === 'loading' ? 'Checking datasource…' : !data ? 'Datasource unavailable' : !data.enabled || !data.configured ? 'Datasource not enabled or configured' : !points.length ? 'Configured; no samples returned in this timeframe' : `${points.length.toLocaleString()} samples returned · Latest sample ${formatDateTime(latest, { seconds: true })}`}</p>
      {data && <p className="monitor-status-note">Query completed {formatDateTime(data.generated_at, { seconds: true })}. Refresh to check for newer data.</p>}
      {Boolean(data?.graphs.length) && (
        <div className="monitor-evidence-graphs">
          {data!.graphs.map(graph => (
            <article key={graph.id} className="monitor-evidence-graph-card">
              <header className="monitor-evidence-graph-header">
                <h4>{graph.title}</h4>
                <span className="telemetry-status-pill muted">
                  {graph.series.length} series{graph.unit ? ` · ${graph.unit}` : ''}
                </span>
              </header>
              <div className="monitor-evidence-series-scroll" tabIndex={0} role="region" aria-label={`${graph.title} series charts`}>
                {graph.series.map(series => (
                  <figure key={series.key} style={{ margin: '12px 0' }}>
                    <figcaption>{series.label}</figcaption>
                    <SeriesChartExport
                      id={`monitor-${graph.id}-${series.key}`}
                      title={series.label}
                      rows={series.values}
                      axes={[
                        { key: 'utc', label: 'Source timestamp (UTC)', value: point => point.timestamp },
                        { key: 'epoch', label: 'Timestamp (ms)', value: point => point.timestamp_ms },
                      ]}
                      series={[{ key: 'value', label: graph.title, unit: graph.unit }]}
                      context={{
                        graph_id: graph.id,
                        series_key: series.key,
                        labels: series.labels,
                        query_start: data!.start,
                        query_end: data!.end,
                        step_seconds: data!.step_seconds,
                        generated_at: data!.generated_at,
                      }}
                    >
                      <ResponsiveContainer width="100%" height={180}>
                        <LineChart data={series.values.map(point => ({ ...point, time: point.timestamp_ms || Date.parse(point.timestamp) }))}>
                          <CartesianGrid strokeDasharray="3 3" />
                          <XAxis dataKey="time" type="number" domain={['dataMin', 'dataMax']} tickFormatter={value => new Date(value).toLocaleTimeString()} />
                          <YAxis width={64} />
                          <Tooltip labelFormatter={value => formatDateTime(Number(value), { seconds: true })} contentStyle={chartTooltipContentStyle} labelStyle={chartTooltipLabelStyle} />
                          <Line dataKey="value" name={graph.unit || graph.title} stroke="var(--accent, #4f86ff)" dot={false} isAnimationActive={false} />
                        </LineChart>
                      </ResponsiveContainer>
                    </SeriesChartExport>
                    <p className="monitor-status-note">
                      {series.values.length} samples · Latest value {series.values[series.values.length - 1]?.value ?? 'None'} {graph.unit}
                    </p>
                  </figure>
                ))}
              </div>
            </article>
          ))}
        </div>
      )}
      </>}
    </div>
  </section>
}
