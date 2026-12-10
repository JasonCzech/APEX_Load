import { useMemo, useState } from 'react'
import SeriesChartExport from './SeriesChartExport'
import { LineChart, Line, ReferenceLine, XAxis, YAxis, Tooltip, ResponsiveContainer } from 'recharts'
import type { MetricsHistoryPoint } from '../types'
import type { AnalysisPoint } from '../types/analysis'
import type { MetricSlaMonitorLine } from './metricSlaChartLines'
import { chartTooltipContentStyle, chartTooltipLabelStyle } from './chartTooltipTheme'
import { buildMonitorTimelineRows, latestMonitorQueryAggregate, monitorLoadOverlays, type MonitorLoadOverlay, type MonitorTimelineRow } from './monitorTimelineModel'

export default function MonitorTimelinePlot({ points, history, window, runId, selection, slaLines }: { points: AnalysisPoint[]; history: MetricsHistoryPoint[]; window?: { from: string; to: string }; runId?: string; selection?: Record<string, unknown>; /** Metric SLA limits that judge this series, drawn on the monitor axis. */ slaLines?: readonly MetricSlaMonitorLine[] }) {
  const [overlay, setOverlay] = useState<MonitorLoadOverlay>('latency')
  const rows = useMemo(() => buildMonitorTimelineRows(points, history, overlay, window), [points, history, overlay, window])
  const load = monitorLoadOverlays[overlay]
  const aggregate = latestMonitorQueryAggregate(points)
  const displayedPoints = aggregate ? [aggregate] : points
  const pointByTime = new Map(points.map(point => [Date.parse(point.timestamp_utc), point]))
  const exportRows: (MonitorTimelineRow & { point?: AnalysisPoint })[] = aggregate
    ? [{ time: Date.parse(aggregate.timestamp_utc), monitor: aggregate.quality === 'valid' && Number.isFinite(aggregate.value) ? aggregate.value : null, point: aggregate }]
    : rows.map(row => ({ ...row, point: 'monitor' in row ? pointByTime.get(row.time) : undefined }))
  const axes = [
    { key: 'utc', label: 'UTC timestamp', value: (row: typeof exportRows[number]) => new Date(row.time).toISOString() },
    { key: 'quality', label: 'Monitor quality', value: (row: typeof exportRows[number]) => row.point?.quality },
    { key: 'host', label: 'Monitor host', value: (row: typeof exportRows[number]) => row.point?.host },
    { key: 'dimensions', label: 'Monitor dimensions', value: (row: typeof exportRows[number]) => row.point?.dimensions },
    { key: 'entity_ids', label: 'Provider entity identities', value: (row: typeof exportRows[number]) => row.point?.provider?.entity_ids },
    { key: 'bucket_end', label: 'Provider bucket end', value: (row: typeof exportRows[number]) => row.point?.provider?.bucket_end },
    { key: 'statistic', label: 'Provider statistic', value: (row: typeof exportRows[number]) => row.point?.provider?.statistic },
  ]
  return <SeriesChartExport id="run-monitors" title={aggregate ? 'Monitoring query window summary' : 'Run monitor timeline'} rows={exportRows} axes={axes}
    series={[{ key: 'monitor', label: points[0]?.metric_name || 'Monitor', unit: points[0]?.unit }, ...(!aggregate ? [{ key: 'load', label: load.label, unit: load.unit }] : [])]}
    context={{ run_id: runId ?? points[0]?.run_id, source: points[0]?.source, metric: points[0]?.metric_name, dimensions: points[0]?.dimensions, selection: selection ?? { source_id: points[0]?.source, metric: points[0]?.metric_name, dimensions: points[0]?.dimensions, window }, window: window || null, overlay: aggregate ? 'query_window' : overlay, ...(!aggregate && slaLines?.length ? { metric_sla_limits: slaLines.map(line => line.label) } : {}), valid_monitor_samples: displayedPoints.filter(point => point.quality === 'valid').length, observed_monitor_samples: displayedPoints.length }}>
    {aggregate ? <section aria-label="Monitoring query window summary"><h4>{aggregate.metric_name}: {aggregate.quality === 'valid' && Number.isFinite(aggregate.value) ? `${aggregate.value?.toLocaleString()} ${aggregate.unit}` : 'No valid aggregate'}</h4><p>Most recent query window: {aggregate.provider?.bucket_start} – {aggregate.provider?.bucket_end}. {aggregate.provider?.settled ? 'Settled' : 'Provisional'} · source statistic {aggregate.provider?.statistic}{aggregate.provider?.approximate ? ' · approximate' : ''}.</p><p>This value summarizes one complete query window. Queries can cover different windows; their aggregate values are not plotted as a bucket timeline. Terminal criteria require a matching complete evaluation window.</p></section> : <div aria-label="Monitoring metric timeline">
      <label>Load metric overlay<select value={overlay} onChange={event => setOverlay(event.target.value as MonitorLoadOverlay)}>{Object.entries(monitorLoadOverlays).map(([id, item]) => <option key={id} value={id}>{item.label} ({item.unit})</option>)}</select></label>
      <p>{points[0]?.provider?.window_kind === 'instant' ? 'Component health measurements are instantaneous observations. ' : 'Absent source buckets appear as gaps. '}Source or expression evaluation timestamps align with load metrics in UTC; cached values are not repeated as observations.</p>
      <ResponsiveContainer width="100%" height={260}><LineChart data={rows}>
        <XAxis dataKey="time" type="number" domain={['dataMin', 'dataMax']} tickFormatter={value => new Date(value).toLocaleTimeString()} />
        <YAxis yAxisId="monitor" unit={points[0]?.unit ? ` ${points[0].unit}` : undefined} />
        <YAxis yAxisId="load" orientation="right" unit={` ${load.unit}`} />
        <Tooltip labelFormatter={value => new Date(Number(value)).toISOString()} contentStyle={chartTooltipContentStyle} labelStyle={chartTooltipLabelStyle} />
        <Line name={points[0]?.metric_name || 'Monitor'} isAnimationActive={false} data={rows.filter(row => 'monitor' in row)} yAxisId="monitor" dataKey="monitor" stroke="var(--chart-1)" dot={false} connectNulls={false} />
        <Line name={load.label} isAnimationActive={false} data={rows.filter(row => 'load' in row)} yAxisId="load" dataKey="load" stroke="var(--chart-2)" dot={false} connectNulls={false} />
        {(slaLines ?? []).map(line => <ReferenceLine key={line.label} yAxisId="monitor" y={line.y} stroke="var(--warning)" strokeDasharray="4 3" ifOverflow="extendDomain" label={{ value: line.label, position: 'insideTopRight', fill: 'var(--text-secondary)', fontSize: 11 }} />)}
      </LineChart></ResponsiveContainer>
      {slaLines && slaLines.length > 0 && <p>Metric SLA {slaLines.length === 1 ? 'limit' : 'limits'} on this series: {slaLines.map(line => line.label).join(', ')}.</p>}
    </div>}
  </SeriesChartExport>
}
