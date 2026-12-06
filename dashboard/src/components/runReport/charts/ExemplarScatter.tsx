import { useEffect, useMemo, useRef, useState, type MouseEvent, type PointerEvent, type ReactNode } from 'react'

import { useApi } from '../../../hooks/useApi'
import type { ExemplarPage, LinkedExemplar } from '../../../types/rca'
import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import LoadingState from '../../ux/LoadingState'
import { formatElapsed, formatMetric } from '../metricVocabulary'
import ChartTableToggle from './ChartTableToggle'
import { round, useChartWidth } from './chartGeometry'
import {
  EXEMPLAR_PAGE_LIMIT, EXEMPLAR_SCATTER_CAP, markerPath, nearestPoint, reasonLabel, reasonShape, scatterPoints, transactionColours, type ScatterPoint,
} from './exemplarScatterModel'
import { logDomain, logScale } from './latencyDistributionModel'
import './charts.css'
import './distributionCharts.css'

export interface ExemplarScatterWindow {
  /** Milliseconds from runStartMs (epoch milliseconds without it). */
  from: number
  to: number
}

export interface ExemplarScatterProps {
  testId: string
  /** transaction, action or request; 'unknown' leaves the population open. */
  population: string
  name?: string
  /** The page's zoom window as RFC 3339 instants; either may be open. */
  from?: string
  to?: string
  /** The P95 limit, drawn as a rule. */
  slaMs?: number
  /** A sample chosen on the plot or in the list. */
  onInspect: (traceId: string, exemplar: LinkedExemplar) => void
  /** A region brushed on the plot: the time window to filter the event list to. */
  onBrush?: (window: ExemplarScatterWindow) => void
  /** Epoch ms of the run start: the zero of the brushed window and the elapsed axis. */
  runStartMs?: number
  /** The sample open in the inspector, ringed on the plot. */
  selectedTraceId?: string
}

type LoadState = { key: string; exemplars?: LinkedExemplar[]; total?: number; captureTruncated?: boolean; error?: string; notFound?: boolean }

const TITLE = 'Slow and failed samples'
const HEIGHT = 220
const MARGIN = { left: 56, right: 16, top: 12, bottom: 24 }
const LIST_STEP = 50
const BRUSH_MIN_PX = 4
const ms = (value: number | undefined) => formatMetric('p95', value)

/**
 * PT2.12: individual exemplars over the run, duration on a log scale, the
 * limit as a rule. Marker shape is why the sample was kept; colour is its
 * transaction when no more than six are in scope. Clicking a point inspects
 * it, dragging across the plot brushes a time window, and every point is
 * reachable from the list beneath in duration order.
 */
export default function ExemplarScatter({ testId, population, name, from, to, slaMs, onInspect, onBrush, runStartMs, selectedTraceId }: ExemplarScatterProps) {
  const { getTestArchiveExemplars } = useApi()
  const key = [testId, population, name ?? '', from ?? '', to ?? ''].join('\u0000')
  const [state, setState] = useState<LoadState>({ key: '' })
  const [asTable, setAsTable] = useState(false)
  const [listOpen, setListOpen] = useState(false)
  const [listState, setListState] = useState({ key: '', shown: LIST_STEP })
  const [brush, setBrush] = useState<{ x0: number; x1: number } | null>(null)
  const drag = useRef<{ x0: number; x1: number } | null>(null)
  const suppressClick = useRef(false)
  const [wrapRef, width] = useChartWidth()

  useEffect(() => {
    const controller = new AbortController()
    const query = { population: population === 'unknown' ? undefined : population, name: name || undefined, from: from || undefined, to: to || undefined, sort: 'duration_desc' as const }
    // The route serves at most 1,000 a page: the slowest 2,000 are two pages.
    const load = async () => {
      const first: ExemplarPage = await getTestArchiveExemplars(testId, { ...query, limit: EXEMPLAR_PAGE_LIMIT, offset: 0 }, { signal: controller.signal })
      let exemplars = first.exemplars ?? []
      if ((first.total ?? 0) > EXEMPLAR_PAGE_LIMIT && exemplars.length >= EXEMPLAR_PAGE_LIMIT && !controller.signal.aborted) {
        const second = await getTestArchiveExemplars(testId, { ...query, limit: EXEMPLAR_SCATTER_CAP - EXEMPLAR_PAGE_LIMIT, offset: EXEMPLAR_PAGE_LIMIT }, { signal: controller.signal })
        exemplars = exemplars.concat(second.exemplars ?? [])
      }
      return { exemplars: exemplars.slice(0, EXEMPLAR_SCATTER_CAP), total: first.total ?? exemplars.length, captureTruncated: Boolean(first.capture_truncated) }
    }
    load()
      .then(result => { if (!controller.signal.aborted) setState({ key, ...result }) })
      .catch((reason: unknown) => {
        if (controller.signal.aborted) return
        // A 404 is an archive without exemplars: a state of the run, not an error.
        if ((reason as { status?: number } | null)?.status === 404) setState({ key, notFound: true })
        else setState({ key, error: reason instanceof Error ? reason.message : 'The samples could not be loaded.' })
      })
    return () => controller.abort()
  }, [getTestArchiveExemplars, key, testId, population, name, from, to])

  const current = state.key === key ? state : undefined
  // The list starts short again for each scope.
  const listShown = listState.key === key ? listState.shown : LIST_STEP
  const points = useMemo(() => scatterPoints(current?.exemplars ?? []), [current])
  const colours = useMemo(() => transactionColours(points), [points])
  const hasLimit = typeof slaMs === 'number' && slaMs > 0

  const shell = (body: ReactNode) => <section className="rr-chart-card" aria-label={TITLE} aria-busy={!current}>
    <h3 className="rr-chart-title">{TITLE}</h3>{body}
  </section>
  if (!current) return shell(<LoadingState what="samples" inline className="rr-chart-empty" />)
  if (current.notFound) return shell(<p className="rr-chart-empty" data-state="not-captured">Exemplars were not captured for this run.</p>)
  if (current.error) return shell(<p className="rr-chart-empty" role="alert">The samples could not be loaded: {current.error}</p>)
  if (points.length === 0) return shell(<p className="rr-chart-empty">No slow or failed samples were captured in this scope and window.</p>)

  const plotWidth = Math.max(1, width - MARGIN.left - MARGIN.right)
  const plotHeight = HEIGHT - MARGIN.top - MARGIN.bottom
  const base = MARGIN.top + plotHeight
  const times = points.map(point => point.t)
  const windowFrom = from ? Date.parse(from) : Number.NaN
  const windowTo = to ? Date.parse(to) : Number.NaN
  const t0 = Number.isFinite(windowFrom) ? windowFrom : Math.min(...times)
  const t1raw = Number.isFinite(windowTo) ? windowTo : Math.max(...times)
  const t1 = t1raw > t0 ? t1raw : t0 + 1000
  const origin = typeof runStartMs === 'number' && Number.isFinite(runStartMs) ? runStartMs : undefined
  const x = (t: number) => MARGIN.left + ((Math.min(Math.max(t, t0), t1) - t0) / (t1 - t0)) * plotWidth
  const tAt = (px: number) => t0 + (Math.min(Math.max(px, 0), plotWidth) / plotWidth) * (t1 - t0)
  const durations = points.map(point => Math.max(0.1, point.durationMs))
  const [lo, hi] = logDomain(Math.min(...durations, hasLimit ? slaMs : Number.POSITIVE_INFINITY), Math.max(...durations, hasLimit ? slaMs : 0))
  const y = logScale(lo, hi, base, MARGIN.top)
  const position = (point: ScatterPoint) => [x(point.t), y(Math.max(0.1, point.durationMs))] as const
  const elapsed = (t: number) => origin === undefined ? new Date(t).toISOString() : formatElapsed(t - origin)
  const reasons = [...new Set(points.map(point => point.reason))]
  const total = current.total ?? points.length
  const capped = total > points.length
  const description = `${TITLE}: ${points.length.toLocaleString()} sample${points.length === 1 ? '' : 's'} over time, response time on a log scale from ${ms(lo)} to ${ms(hi)}${hasLimit ? `, with the limit of ${ms(slaMs)}` : ''}. Choose a sample from the list below to inspect it.`

  const columns: ChartExportColumn<ScatterPoint>[] = [
    { key: 'timestamp', label: 'Timestamp (UTC)', value: point => new Date(point.t).toISOString() },
    ...(origin === undefined ? [] : [{ key: 'elapsed', label: 'Elapsed', value: (point: ScatterPoint) => formatElapsed(point.t - origin) }]),
    { key: 'name', label: 'Transaction', value: point => point.name },
    { key: 'reason', label: 'Kept because', value: point => reasonLabel(point.reason) },
    { key: 'duration_ms', label: 'Response time (ms)', value: point => point.durationMs },
    { key: 'trace_id', label: 'Trace ID', value: point => point.traceId },
  ]

  const local = (event: PointerEvent<HTMLButtonElement> | MouseEvent<HTMLButtonElement>) => {
    const box = event.currentTarget.getBoundingClientRect()
    return [event.clientX - box.left, event.clientY - box.top] as const
  }
  const pointerDown = (event: PointerEvent<HTMLButtonElement>) => {
    if (!onBrush || event.button !== 0) return
    const [px] = local(event)
    drag.current = { x0: px, x1: px }
    event.currentTarget.setPointerCapture?.(event.pointerId)
  }
  const pointerMove = (event: PointerEvent<HTMLButtonElement>) => {
    if (!drag.current) return
    drag.current = { ...drag.current, x1: local(event)[0] }
    if (Math.abs(drag.current.x1 - drag.current.x0) > BRUSH_MIN_PX) setBrush(drag.current)
  }
  const pointerUp = (event: PointerEvent<HTMLButtonElement>) => {
    const span = drag.current
    drag.current = null
    setBrush(null)
    if (!span || !onBrush) return
    const x1 = local(event)[0]
    if (Math.abs(x1 - span.x0) <= BRUSH_MIN_PX) return
    suppressClick.current = true
    const [start, end] = [tAt(Math.min(span.x0, x1)), tAt(Math.max(span.x0, x1))]
    const zero = origin ?? 0
    onBrush({ from: Math.round(start - zero), to: Math.round(end - zero) })
  }
  const pointerCancel = () => {
    drag.current = null
    setBrush(null)
  }
  const click = (event: MouseEvent<HTMLButtonElement>) => {
    if (suppressClick.current) { suppressClick.current = false; return }
    // A keyboard press has no position: it opens the list, where every sample is a button.
    if (event.detail === 0) { setListOpen(true); return }
    const [px, py] = local(event)
    const hit = nearestPoint(points, px + MARGIN.left, py + MARGIN.top, position)
    if (hit) onInspect(hit.traceId, hit.exemplar)
  }

  return (
    <ExportableChart definitionId="exemplar-scatter" title={TITLE} description={description} rows={points} columns={columns} allowSVG={!asTable}>
      <ChartTableToggle asTable={asTable} onToggle={() => setAsTable(value => !value)} />
      {asTable
        ? <div className="table-viewport-wrap"><table className="tx-table" data-table-pagination="off">
          <caption className="sr-only">{TITLE}, slowest first</caption>
          <thead><tr><th scope="col">Time</th><th scope="col">Transaction</th><th scope="col">Kept because</th><th scope="col">Response time</th><th scope="col">Trace</th></tr></thead>
          <tbody>{points.map(point => <tr key={point.key}>
            <th scope="row">{elapsed(point.t)}</th><td>{point.name}</td><td>{reasonLabel(point.reason)}</td><td>{ms(point.durationMs)}</td>
            <td><button type="button" className="btn btn-ghost btn-sm" onClick={() => onInspect(point.traceId, point.exemplar)}>Inspect</button></td>
          </tr>)}</tbody>
        </table></div>
        : <div ref={wrapRef} className="rr-scatter">
          <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
            {hasLimit && <line className="rr-chart-limit" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={round(y(slaMs))} y2={round(y(slaMs))} strokeWidth="1.5" strokeDasharray="4 3" />}
            {/* Slowest last, so the tail is drawn on top. */}
            {[...points].reverse().map(point => {
              const [px, py] = position(point)
              const colour = colours?.get(point.name) ?? 'var(--chart-1)'
              const shape = reasonShape(point.reason)
              return <path key={point.key} className="rr-scatter-point" data-trace={point.traceId} data-reason={point.reason}
                data-selected={point.traceId === selectedTraceId ? 'true' : undefined}
                d={markerPath(shape, px, py)} stroke={colour} fill={shape === 'cross' ? 'none' : colour} fillOpacity={shape === 'cross' ? undefined : 0.55} />
            })}
            {brush && <rect className="rr-scatter-brush" x={round(MARGIN.left + Math.min(brush.x0, brush.x1))} y={MARGIN.top} width={round(Math.abs(brush.x1 - brush.x0))} height={plotHeight} />}
            <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
            <text className="rr-chart-tick" x={MARGIN.left - 4} y={MARGIN.top + 8} textAnchor="end">{ms(hi)}</text>
            <text className="rr-chart-tick" x={MARGIN.left - 4} y={base} textAnchor="end">{ms(lo)}</text>
            <text className="rr-chart-tick" x={MARGIN.left} y={HEIGHT - 6}>{elapsed(t0)}</text>
            <text className="rr-chart-tick" x={MARGIN.left + plotWidth} y={HEIGHT - 6} textAnchor="end">{elapsed(t1)}</text>
          </svg>
          <button type="button" className="rr-scatter-hit" style={{ left: MARGIN.left, top: MARGIN.top, width: plotWidth, height: plotHeight }}
            aria-label={`Inspect the sample under the pointer${onBrush ? ', or drag to choose a time window' : ''}; the keyboard opens the list of samples`}
            onPointerDown={pointerDown} onPointerMove={pointerMove} onPointerUp={pointerUp} onPointerCancel={pointerCancel} onClick={click} />
        </div>}
      <ul className="rr-chart-legend" aria-label="Markers">
        {reasons.map(reason => <li key={reason}>
          <svg className="rr-scatter-shape" viewBox="0 0 12 12" aria-hidden="true" focusable="false">
            <path d={markerPath(reasonShape(reason), 6, 6, 4.5)} stroke="var(--text-secondary)" fill={reasonShape(reason) === 'cross' ? 'none' : 'var(--text-secondary)'} strokeWidth="1.5" />
          </svg>{reasonLabel(reason)}
        </li>)}
        {colours
          ? [...colours].map(([transaction, colour]) => <li key={transaction}><span className="rr-chart-swatch" style={{ background: colour }} aria-hidden="true" />{transaction}</li>)
          : <li>{new Set(points.map(point => point.name)).size.toLocaleString()} transactions in scope, in one colour</li>}
      </ul>
      {capped && <p className="rr-scatter-caption" data-caption="cap">
        The plot shows the first {points.length.toLocaleString()} of {total.toLocaleString()} samples in scope: errors first, then the slowest.
      </p>}
      {current.captureTruncated && <p className="rr-scatter-caption" data-caption="truncated">The run kept fewer samples than it saw: exemplar capture was truncated.</p>}
      <details className="rr-scatter-samples" open={listOpen} onToggle={event => setListOpen(event.currentTarget.open)}>
        <summary>Samples by response time ({points.length.toLocaleString()})</summary>
        {listOpen && <>
          <ol className="rr-scatter-list">
            {points.slice(0, listShown).map(point => <li key={point.key}>
              <button type="button" className="btn btn-ghost btn-sm" aria-pressed={point.traceId === selectedTraceId} onClick={() => onInspect(point.traceId, point.exemplar)}>
                {ms(point.durationMs)} · {point.name} · {reasonLabel(point.reason)} · {elapsed(point.t)}
              </button>
            </li>)}
          </ol>
          {points.length > listShown && <button type="button" className="btn btn-ghost btn-sm" onClick={() => setListState({ key, shown: listShown + LIST_STEP })}>
            Show {Math.min(LIST_STEP, points.length - listShown).toLocaleString()} more
          </button>}
        </>}
      </details>
    </ExportableChart>
  )
}
