import { useEffect, useMemo, useState, type ReactNode } from 'react'

import { useApi } from '../../../hooks/useApi'
import type { ArchiveLatencyDistribution } from '../../../types/latencyDistribution'
import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import LoadingState from '../../ux/LoadingState'
import { formatElapsed, formatMetric } from '../metricVocabulary'
import ChartTableToggle from './ChartTableToggle'
import { linePath, niceCeil, round, useChartWidth } from './chartGeometry'
import {
  binIndexOf, coverageText, HEAT_COLOURS, heatLegend, heatLevel, heatmapCells, heatmapColumns, LATENCY_MARKED_PERCENTILES, latencyViews, limitPlacement, logDomain, logScale, ninesOf, percentileAt,
  type HeatmapCell, type HeatmapColumnSummary,
} from './latencyDistributionModel'
import './charts.css'
import './distributionCharts.css'

export interface LatencyDistributionProps {
  testId: string
  /** transaction, script, action or request; 'unknown' asks for the route's default (transaction). */
  population: string
  name?: string
  group?: string
  /** The page's zoom window as RFC 3339 instants; either may be open. */
  from?: string
  to?: string
  /** The P95 limit, marked on every view. */
  slaMs?: number
  /** Epoch ms of the run start: the heatmap's time axis reads as elapsed time from it (else from its first column). */
  runStartMs?: number
  /** Controlled view (a report block's `mode`); omitted, the card keeps its own. One this scope cannot draw falls back as the card's own choice does. */
  mode?: LatencyDistributionView
  /** Called when the reader picks another view. */
  onModeChange?: (mode: LatencyDistributionView) => void
}

export type LatencyDistributionView = 'histogram' | 'curve' | 'heatmap'
type View = LatencyDistributionView
type LoadState = { key: string; data?: ArchiveLatencyDistribution; notFound?: boolean; error?: string }

const TITLE = 'Latency distribution'
const HEIGHT = 200
const MARGIN = { left: 52, right: 16, top: 18, bottom: 24 }
const VIEW_LABELS: Record<View, string> = { histogram: 'Histogram', curve: 'Percentile curve', heatmap: 'Over time' }
const ms = (value: number | undefined) => formatMetric('p95', value)

const HISTOGRAM_COLUMNS: ChartExportColumn<{ lower: number; upper: number; count: number }>[] = [
  { key: 'lower_ms', label: 'From (ms)', value: row => row.lower },
  { key: 'upper_ms', label: 'To (ms)', value: row => row.upper },
  { key: 'count', label: 'Samples', value: row => row.count },
]
const CURVE_COLUMNS: ChartExportColumn<{ p: number; ms: number }>[] = [
  { key: 'percentile', label: 'Percentile', value: row => row.p },
  { key: 'ms', label: 'Response time (ms)', value: row => row.ms },
]
const HEATMAP_COLUMNS: ChartExportColumn<HeatmapCell>[] = [
  { key: 'time_start', label: 'From (UTC)', value: cell => cell.timeStart },
  { key: 'time_end', label: 'To (UTC)', value: cell => cell.timeEnd },
  { key: 'lower_ms', label: 'Latency from (ms)', value: cell => cell.lowerMs },
  { key: 'upper_ms', label: 'Latency to (ms)', value: cell => cell.upperMs },
  { key: 'count', label: 'Samples', value: cell => cell.count },
]

/**
 * PT2.7: how latency is distributed in the page's scope and window, and how
 * that changed over the run. A histogram with P50, P95, P99 and the limit; the
 * percentile curve; and a time × latency heatmap with the P95 line. An archive
 * that kept only scalar percentiles draws the curve alone.
 */
export default function LatencyDistribution({ testId, population, name, group, from, to, slaMs, runStartMs, mode, onModeChange }: LatencyDistributionProps) {
  const { getTestArchiveLatencyDistribution } = useApi()
  const key = [testId, population, name ?? '', group ?? '', from ?? '', to ?? ''].join('\u0000')
  const [state, setState] = useState<LoadState>({ key: '' })
  const [localChosen, setLocalChosen] = useState<View>('histogram')
  const chosen = mode ?? localChosen
  const setChosen = (next: View) => {
    if (!mode) setLocalChosen(next)
    onModeChange?.(next)
  }
  const [asTable, setAsTable] = useState(false)
  const [wrapRef, width] = useChartWidth()

  useEffect(() => {
    // A newer scope aborts the request in flight, so a slow answer never replaces a newer one.
    const controller = new AbortController()
    const query = { population: population === 'unknown' ? undefined : population, name: name || undefined, group: group || undefined, from: from || undefined, to: to || undefined }
    getTestArchiveLatencyDistribution(testId, query, { signal: controller.signal })
      .then(data => { if (!controller.signal.aborted) setState({ key, data }) })
      .catch((reason: unknown) => {
        if (controller.signal.aborted) return
        const status = (reason as { status?: number } | null)?.status
        setState(status === 404 ? { key, notFound: true } : { key, error: reason instanceof Error ? reason.message : 'The latency distribution could not be loaded.' })
      })
    return () => controller.abort()
  }, [getTestArchiveLatencyDistribution, key, testId, population, name, group, from, to])

  const current = state.key === key ? state : undefined
  const data = current?.data
  const views = useMemo(() => latencyViews(data), [data])
  const view: View | undefined = views.includes(chosen) ? chosen : views[0]
  const curve = useMemo(() => (data?.percentile_curve ?? []).filter(point => Number.isFinite(point.ms) && point.ms >= 0), [data])
  const cells = useMemo(() => heatmapCells(data?.heatmap), [data])
  const columns = useMemo(() => heatmapColumns(data?.heatmap), [data])
  const hasLimit = typeof slaMs === 'number' && slaMs > 0
  const marks = LATENCY_MARKED_PERCENTILES.flatMap(p => { const value = percentileAt(curve, p); return value === undefined ? [] : [{ p, value }] })

  const shell = (body: ReactNode) => <section className="rr-chart-card" aria-label={TITLE} aria-busy={!current}>
    <h3 className="rr-chart-title">{TITLE}</h3>{body}
  </section>
  if (!current) return shell(<LoadingState what="latency distribution" inline className="rr-chart-empty" />)
  if (current.notFound) return shell(<p className="rr-chart-empty">Latency distributions were not captured for this run.</p>)
  if (current.error) return shell(<p className="rr-chart-empty" role="alert">The latency distribution could not be loaded: {current.error}</p>)
  if (data?.unavailable_reason) return shell(<p className="rr-chart-empty" data-unavailable="true">The distribution of script transactions is not available for this run: {data.unavailable_reason}.</p>)
  if (!data || !view || data.count === 0) return shell(<p className="rr-chart-empty">No samples were recorded in this scope and window.</p>)

  const plotWidth = Math.max(1, width - MARGIN.left - MARGIN.right)
  const plotHeight = HEIGHT - MARGIN.top - MARGIN.bottom
  const base = MARGIN.top + plotHeight
  const scalar = data.quality === 'scalar'
  const markText = marks.map(mark => `P${mark.p} ${ms(mark.value)}`).join(', ')
  const limitText = hasLimit ? `; limit ${ms(slaMs)}` : ''
  const sampleText = `${data.count.toLocaleString()} sample${data.count === 1 ? '' : 's'}`
  const captions = [
    scalar && 'Only the P50, P90, P95 and P99 were recorded for this scope, so the curve is drawn through them and there is no histogram or heatmap.',
    coverageText(data) ?? (data.incomplete && 'Some intervals were incomplete or kept only scalar percentiles; the distribution leaves them out.'),
  ].filter(Boolean) as string[]

  let chart: ReactNode = null
  let table: ReactNode = null
  let exportRows: readonly unknown[] = []
  let exportColumns: readonly ChartExportColumn<never>[] = []
  let description = ''

  if (view === 'histogram' && data.histogram) {
    const { edges_ms: edges, counts } = data.histogram
    const rows = counts.map((count, index) => ({ lower: edges[index], upper: edges[index + 1], count }))
    const x = logScale(edges[0], edges[edges.length - 1], MARGIN.left, MARGIN.left + plotWidth)
    const countMax = niceCeil(Math.max(1, ...counts))
    const y = (count: number) => MARGIN.top + (1 - count / countMax) * plotHeight
    description = `${TITLE}: ${sampleText} in ${counts.length} log-spaced bins from ${ms(edges[0])} to ${ms(edges[edges.length - 1])}. ${markText}${limitText}.`
    exportRows = rows
    exportColumns = HISTOGRAM_COLUMNS as ChartExportColumn<never>[]
    chart = <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
      {rows.map((row, index) => row.count > 0 && <rect key={index} className="rr-latency-bar" data-bin={index}
        x={round(x(row.lower))} y={round(y(row.count))} width={Math.max(1, round(x(row.upper) - x(row.lower) - 1))} height={round(base - y(row.count))}>
        <title>{`${ms(row.lower)}–${ms(row.upper)}: ${row.count.toLocaleString()}`}</title>
      </rect>)}
      {marks.map((mark, index) => <g key={mark.p} className="rr-latency-mark" data-percentile={mark.p} data-bin={binIndexOf(edges, mark.value)}>
        <line x1={round(x(mark.value))} x2={round(x(mark.value))} y1={MARGIN.top} y2={base} strokeWidth="1.5" strokeDasharray="3 2" />
        <text x={round(x(mark.value)) + 3} y={MARGIN.top + 10 + index * 12}>P{mark.p}</text>
      </g>)}
      {hasLimit && (limitPlacement(slaMs, edges[0], edges[edges.length - 1]) === 'in'
        ? <g className="rr-latency-limit" data-bin={binIndexOf(edges, slaMs)}>
          <line className="rr-chart-limit" x1={round(x(slaMs))} x2={round(x(slaMs))} y1={MARGIN.top - 6} y2={base} strokeWidth="2" />
          <text className="rr-chart-tick" x={round(x(slaMs))} y={MARGIN.top - 8} textAnchor="middle">Limit</text>
        </g>
        // Off the scale: named at the edge it lies beyond, never drawn as if reached.
        : <text className="rr-chart-tick rr-latency-limit" data-off-scale={limitPlacement(slaMs, edges[0], edges[edges.length - 1])}
          x={limitPlacement(slaMs, edges[0], edges[edges.length - 1]) === 'above' ? MARGIN.left + plotWidth : MARGIN.left} y={MARGIN.top - 6}
          textAnchor={limitPlacement(slaMs, edges[0], edges[edges.length - 1]) === 'above' ? 'end' : 'start'}>
          {limitPlacement(slaMs, edges[0], edges[edges.length - 1]) === 'above' ? `Limit ${ms(slaMs)} →` : `← Limit ${ms(slaMs)}`}
        </text>)}
      <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
      <text className="rr-chart-tick" x={MARGIN.left - 4} y={MARGIN.top + 8} textAnchor="end">{countMax.toLocaleString()}</text>
      <text className="rr-chart-tick" x={MARGIN.left - 4} y={base} textAnchor="end">0</text>
      <text className="rr-chart-tick" x={MARGIN.left} y={HEIGHT - 6}>{ms(edges[0])}</text>
      <text className="rr-chart-tick" x={MARGIN.left + plotWidth} y={HEIGHT - 6} textAnchor="end">{ms(edges[edges.length - 1])} (log)</text>
    </svg>
    table = <table className="tx-table" data-table-pagination="off">
      <caption className="sr-only">{TITLE}: histogram</caption>
      <thead><tr><th scope="col">Response time</th><th scope="col">Samples</th></tr></thead>
      <tbody>{rows.map((row, index) => <tr key={index}><th scope="row">{ms(row.lower)}–{ms(row.upper)}</th><td>{row.count.toLocaleString()}</td></tr>)}</tbody>
    </table>
  } else if (view === 'curve') {
    const values = [...curve.map(point => point.ms).filter(value => value > 0), ...(hasLimit ? [slaMs] : [])]
    // An all-zero curve with no limit still has a scale to draw its axis on.
    const [lo, hi] = logDomain(values.length ? Math.min(...values) : 1, values.length ? Math.max(...values) : 10)
    const y = logScale(lo, hi, base, MARGIN.top)
    const xMax = Math.max(3, ...curve.map(point => ninesOf(point.p)))
    const x = (p: number) => MARGIN.left + (ninesOf(p) / xMax) * plotWidth
    description = `${TITLE}: percentile curve from P${curve[0]?.p} to P${curve[curve.length - 1]?.p}. ${markText}${limitText}.`
    exportRows = curve
    exportColumns = CURVE_COLUMNS as ChartExportColumn<never>[]
    chart = <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
      {hasLimit && <line className="rr-chart-limit" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={round(y(slaMs))} y2={round(y(slaMs))} strokeWidth="1.5" strokeDasharray="4 3" />}
      <path className="rr-latency-curve" d={linePath(curve.map(point => [x(point.p), point.ms > 0 ? y(point.ms) : null]))} fill="none" strokeWidth="2" />
      {curve.map(point => point.ms > 0 && <circle key={point.p} className="rr-latency-curve-point" data-percentile={point.p} cx={round(x(point.p))} cy={round(y(point.ms))} r="3">
        <title>{`P${point.p}: ${ms(point.ms)}`}</title>
      </circle>)}
      {[50, 90, 99, 99.9].filter(p => ninesOf(p) <= xMax).map(p => <text key={p} className="rr-chart-tick" x={round(x(p))} y={HEIGHT - 6} textAnchor="middle">P{p}</text>)}
      <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
      <text className="rr-chart-tick" x={MARGIN.left - 4} y={MARGIN.top + 8} textAnchor="end">{ms(hi)}</text>
      <text className="rr-chart-tick" x={MARGIN.left - 4} y={base} textAnchor="end">{ms(lo)}</text>
    </svg>
    table = <table className="tx-table" data-table-pagination="off">
      <caption className="sr-only">{TITLE}: percentile curve</caption>
      <thead><tr><th scope="col">Percentile</th><th scope="col">Response time</th></tr></thead>
      <tbody>{curve.map(point => <tr key={point.p}><th scope="row">P{point.p}</th><td>{ms(point.ms)}</td></tr>)}</tbody>
    </table>
  } else if (view === 'heatmap' && data.heatmap) {
    const heatmap = data.heatmap
    const edges = heatmap.latency_edges_ms
    const times = heatmap.time_edges.map(at => Date.parse(at))
    const t0 = times[0]
    const t1 = times[times.length - 1]
    const origin = typeof runStartMs === 'number' && Number.isFinite(runStartMs) ? runStartMs : t0
    const x = (t: number) => MARGIN.left + (t1 > t0 ? (t - t0) / (t1 - t0) : 0) * plotWidth
    const y = logScale(edges[0], edges[edges.length - 1], base, MARGIN.top)
    const max = Math.max(0, ...cells.map(cell => cell.count))
    const legend = heatLegend(max)
    const p95Line = linePath(columns.map((column: HeatmapColumnSummary) => [x((Date.parse(column.timeStart) + Date.parse(column.timeEnd)) / 2), column.p95Ms === undefined ? null : y(column.p95Ms)]))
    description = `${TITLE} over time: ${sampleText} in ${heatmap.counts.length} time columns and ${edges.length - 1} log-spaced latency rows; colour is the sample count, up to ${max.toLocaleString()} in one cell. The line is the P95 of each column${limitText}.`
    exportRows = cells
    exportColumns = HEATMAP_COLUMNS as ChartExportColumn<never>[]
    chart = <>
      <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
        {cells.map(cell => {
          const level = heatLevel(cell.count, max)
          if (level < 0) return null
          const left = x(times[cell.column])
          const top = y(cell.upperMs)
          return <rect key={`${cell.column}:${cell.row}`} data-count={cell.count} fill={HEAT_COLOURS[level]}
            x={round(left)} y={round(top)} width={Math.max(1, round(x(times[cell.column + 1]) - left))} height={Math.max(1, round(y(cell.lowerMs) - top))}>
            <title>{`${formatElapsed(times[cell.column] - origin)}–${formatElapsed(times[cell.column + 1] - origin)} · ${ms(cell.lowerMs)}–${ms(cell.upperMs)}: ${cell.count.toLocaleString()} samples`}</title>
          </rect>
        })}
        {hasLimit && (limitPlacement(slaMs, edges[0], edges[edges.length - 1]) === 'in'
          ? <line className="rr-chart-limit" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={round(y(slaMs))} y2={round(y(slaMs))} strokeWidth="1.5" strokeDasharray="4 3" />
          : <text className="rr-chart-tick rr-latency-limit" data-off-scale={limitPlacement(slaMs, edges[0], edges[edges.length - 1])} x={MARGIN.left + plotWidth} textAnchor="end"
            y={limitPlacement(slaMs, edges[0], edges[edges.length - 1]) === 'above' ? MARGIN.top - 2 : base - 4}>
            {limitPlacement(slaMs, edges[0], edges[edges.length - 1]) === 'above' ? `Limit ${ms(slaMs)} ↑` : `Limit ${ms(slaMs)} ↓`}
          </text>)}
        <path className="rr-latency-p95" d={p95Line} fill="none" strokeWidth="2" />
        <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
        <text className="rr-chart-tick" x={MARGIN.left - 4} y={MARGIN.top + 8} textAnchor="end">{ms(edges[edges.length - 1])}</text>
        <text className="rr-chart-tick" x={MARGIN.left - 4} y={base} textAnchor="end">{ms(edges[0])}</text>
        <text className="rr-chart-tick" x={MARGIN.left} y={HEIGHT - 6}>{formatElapsed(t0 - origin)}</text>
        <text className="rr-chart-tick" x={MARGIN.left + plotWidth} y={HEIGHT - 6} textAnchor="end">{formatElapsed(t1 - origin)}</text>
      </svg>
      <ul className="rr-chart-legend rr-heat-legend" aria-label="Samples per cell">
        {legend.map(step => <li key={step.colour}><span className="rr-chart-swatch" style={{ background: step.colour }} aria-hidden="true" />{step.from.toLocaleString()}+</li>)}
        <li><span className="rr-latency-p95-swatch" aria-hidden="true" />P95 of each column</li>
        {hasLimit && <li><span className="rr-latency-limit-swatch" aria-hidden="true" />Limit {ms(slaMs)}</li>}
      </ul>
    </>
    table = <table className="tx-table" data-table-pagination="off">
      <caption className="sr-only">{TITLE} over time, one row per time column (the CSV has every cell)</caption>
      <thead><tr><th scope="col">From</th><th scope="col">To</th><th scope="col">Samples</th><th scope="col">P95</th></tr></thead>
      <tbody>{columns.map(column => <tr key={column.column}>
        <th scope="row">{formatElapsed(Date.parse(column.timeStart) - origin)}</th><td>{formatElapsed(Date.parse(column.timeEnd) - origin)}</td>
        <td>{column.count.toLocaleString()}</td><td>{ms(column.p95Ms)}</td>
      </tr>)}</tbody>
    </table>
  }

  return (
    <ExportableChart definitionId={`latency-${view}`} title={view === 'heatmap' ? `${TITLE} over time` : TITLE} description={description}
      rows={exportRows as never[]} columns={exportColumns} allowSVG={!asTable}>
      <div className="rr-chart-toolbar">
        {views.length > 1 && <div className="rr-chart-switch" role="group" aria-label="Latency view">
          {views.map(item => <button key={item} type="button" className="btn btn-ghost btn-sm" aria-pressed={item === view} onClick={() => setChosen(item)}>{VIEW_LABELS[item]}</button>)}
        </div>}
        <ChartTableToggle asTable={asTable} onToggle={() => setAsTable(value => !value)} />
      </div>
      <p className="rr-chart-muted rr-latency-summary">{sampleText}{markText ? ` · ${markText}` : ''}{limitText.replace(';', ' ·')}</p>
      {asTable ? <div className="table-viewport-wrap">{table}</div> : <div ref={wrapRef}>{chart}</div>}
      {view !== 'heatmap' && !asTable && <ul className="rr-chart-legend" aria-label="Marks">
        {view === 'histogram' && <li><span className="rr-latency-mark-swatch" aria-hidden="true" />P50, P95, P99</li>}
        {hasLimit && <li><span className="rr-latency-limit-swatch" aria-hidden="true" />Limit {ms(slaMs)}</li>}
      </ul>}
      {captions.map(caption => <p key={caption} className="rr-chart-muted rr-latency-caption">{caption}</p>)}
    </ExportableChart>
  )
}

