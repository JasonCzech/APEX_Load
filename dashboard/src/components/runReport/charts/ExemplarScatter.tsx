import { useEffect, useMemo, useRef, useState, type MouseEvent, type PointerEvent, type ReactNode } from 'react'

import { useApi } from '../../../hooks/useApi'
import type { ExemplarPage, LinkedExemplar } from '../../../types/rca'
import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import LoadingState from '../../ux/LoadingState'
import { formatElapsed, formatMetric, reportTime } from '../metricVocabulary'
import ChartTableToggle from './ChartTableToggle'
import { round, useChartWidth } from './chartGeometry'
import {
  EXEMPLAR_PAGE_LIMIT,
  EXEMPLAR_SCATTER_CAP,
  markerPath,
  matchesSelectedExemplar,
  nearestPoint,
  reasonLabel,
  reasonShape,
  scatterPoints,
  transactionColours,
  type ScatterPoint,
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
  names?: readonly string[]
  /** The page's zoom window as RFC 3339 instants; either may be open. */
  from?: string
  to?: string
  vusersMin?: number
  vusersMax?: number
  vuserGroups?: readonly string[]
  /** The P95 limit, drawn as a rule. */
  slaMs?: number
  /** A sample chosen on the plot. */
  onInspect: (traceId: string, exemplar: LinkedExemplar) => void
  /** A region brushed on the plot: the time window to filter the event list to. */
  onBrush?: (window: ExemplarScatterWindow) => void
  /** Epoch ms of the run start: the zero of the brushed window and the elapsed axis. */
  runStartMs?: number
  /** The sample open in the inspector or selected in the Events table, highlighted on the plot. */
  selectedTraceId?: string
  selectedExemplar?: LinkedExemplar
}

type LoadState = { key: string; exemplars?: LinkedExemplar[]; total?: number; captureTruncated?: boolean; error?: string; notFound?: boolean }

const TITLE = 'Slow and failed samples'
const HEIGHT = 220
const MARGIN = { left: 56, right: 16, top: 12, bottom: 24 }
const BRUSH_MIN_PX = 4
const ms = (value: number | undefined) => formatMetric('p95', value)

function exemplarStatusText(exemplar: LinkedExemplar): string {
  if (exemplar.success) return exemplar.status_code ? `HTTP ${exemplar.status_code}` : 'OK'
  return exemplar.error_class || (exemplar.status_code ? `HTTP ${exemplar.status_code}` : 'Error')
}

/**
 * PT2.12: individual exemplars over the run, duration on a log scale, the
 * limit as a rule. Marker shape is why the sample was kept; colour is its
 * transaction when no more than six are in scope. Hovering inspects details,
 * clicking selects the sample and highlights it alongside the Events table
 * below, and dragging across the plot brushes a time window.
 */
export default function ExemplarScatter({
  testId,
  population,
  name,
  names,
  from,
  to,
  vusersMin,
  vusersMax,
  vuserGroups,
  slaMs,
  onInspect,
  onBrush,
  runStartMs,
  selectedTraceId,
  selectedExemplar,
}: ExemplarScatterProps) {
  const { getTestArchiveExemplars } = useApi()
  const namesKey = names?.join('\u0001') ?? ''
  const vuserGroupsKey = vuserGroups?.join('\u0001') ?? ''
  const key = [testId, population, name ?? '', namesKey, from ?? '', to ?? '', vusersMin ?? '', vusersMax ?? '', vuserGroupsKey].join('\u0000')
  const [state, setState] = useState<LoadState>({ key: '' })
  const [asTable, setAsTable] = useState(false)
  const [hoverState, setHoverState] = useState<{ key: string; pointKey: string } | null>(null)
  const [brush, setBrush] = useState<{ x0: number; x1: number } | null>(null)
  const drag = useRef<{ x0: number; x1: number } | null>(null)
  const suppressClick = useRef(false)
  const [wrapRef, width] = useChartWidth()

  const namesRef = useRef(names)
  namesRef.current = names
  const vuserGroupsRef = useRef(vuserGroups)
  vuserGroupsRef.current = vuserGroups
  useEffect(() => {
    const controller = new AbortController()
    const currentNames = namesRef.current
    const currentGroups = vuserGroupsRef.current
    const query = {
      population: population === 'unknown' ? undefined : population,
      name: currentNames && currentNames.length > 0 ? undefined : name || undefined,
      names: currentNames && currentNames.length > 0 ? currentNames : undefined,
      from: from || undefined,
      to: to || undefined,
      vusers_min: vusersMin,
      vusers_max: vusersMax,
      vuser_group: currentGroups && currentGroups.length > 0 ? currentGroups : undefined,
      sort: 'duration_desc' as const,
    }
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
  }, [getTestArchiveExemplars, key, testId, population, name, namesKey, from, to, vusersMin, vusersMax, vuserGroupsKey])

  const current = state.key === key ? state : undefined
  const points = useMemo(() => scatterPoints(current?.exemplars ?? []), [current])
  const colours = useMemo(() => transactionColours(points), [points])
  const hoveredPoint = useMemo(
    () => (hoverState?.key === key ? points.find(point => point.key === hoverState.pointKey) ?? null : null),
    [hoverState, key, points],
  )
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
  const description = `${TITLE}: ${points.length.toLocaleString()} sample${points.length === 1 ? '' : 's'} over time, response time on a log scale from ${ms(lo)} to ${ms(hi)}${hasLimit ? `, with the limit of ${ms(slaMs)}` : ''}. Hover a point for details or click to highlight it in the Events table below.`

  const columns: ChartExportColumn<ScatterPoint>[] = [
    { key: 'timestamp', label: 'Timestamp (UTC)', value: point => new Date(point.t).toISOString() },
    ...(origin === undefined ? [] : [{ key: 'elapsed', label: 'Elapsed', value: (point: ScatterPoint) => formatElapsed(point.t - origin) }]),
    { key: 'name', label: 'Transaction', value: point => point.name },
    { key: 'reason', label: 'Kept because', value: point => reasonLabel(point.reason) },
    { key: 'duration_ms', label: 'Response time (ms)', value: point => point.durationMs },
    { key: 'trace_id', label: 'Trace ID', value: point => point.traceId },
  ]

  const clampX = (px: number) => Math.min(Math.max(px, 0), plotWidth)
  const local = (event: PointerEvent<HTMLButtonElement> | MouseEvent<HTMLButtonElement>) => {
    const box = event.currentTarget.getBoundingClientRect()
    return [event.clientX - box.left, event.clientY - box.top] as const
  }
  const pointerDown = (event: PointerEvent<HTMLButtonElement>) => {
    if (!onBrush || event.button !== 0) return
    const px = clampX(local(event)[0])
    drag.current = { x0: px, x1: px }
    event.currentTarget.setPointerCapture?.(event.pointerId)
  }
  const pointerMove = (event: PointerEvent<HTMLButtonElement>) => {
    const [px, py] = local(event)
    if (drag.current) {
      drag.current = { ...drag.current, x1: clampX(px) }
      if (Math.abs(drag.current.x1 - drag.current.x0) > BRUSH_MIN_PX) {
        setHoverState(null)
        setBrush(drag.current)
      }
      return
    }
    const hit = nearestPoint(points, px + MARGIN.left, py + MARGIN.top, position, 12)
    setHoverState(currentHover => {
      const nextKey = hit?.key
      if (!nextKey) return currentHover === null ? null : null
      if (currentHover?.key === key && currentHover.pointKey === nextKey) return currentHover
      return { key, pointKey: nextKey }
    })
  }
  const pointerUp = (event: PointerEvent<HTMLButtonElement>) => {
    const span = drag.current
    drag.current = null
    setBrush(null)
    if (!span || !onBrush) return
    const x1 = clampX(local(event)[0])
    if (Math.abs(x1 - span.x0) <= BRUSH_MIN_PX) return
    suppressClick.current = true
    const [start, end] = [tAt(Math.min(span.x0, x1)), tAt(Math.max(span.x0, x1))]
    if (origin === undefined) return
    onBrush({ from: Math.round(start - origin), to: Math.round(end - origin) })
  }
  const pointerCancel = () => {
    drag.current = null
    setBrush(null)
    setHoverState(null)
  }
  const click = (event: MouseEvent<HTMLButtonElement>) => {
    if (suppressClick.current) { suppressClick.current = false; return }
    // A keyboard press has no position: switch to the accessible table view.
    if (event.detail === 0) { setAsTable(true); return }
    const [px, py] = local(event)
    const hit = nearestPoint(points, px + MARGIN.left, py + MARGIN.top, position, 12)
    if (hit) onInspect(hit.traceId, hit.exemplar)
  }

  const orderedPoints = [...points].reverse()
  const unselectedPoints = orderedPoints.filter(
    point => !matchesSelectedExemplar(point.exemplar, selectedExemplar, selectedTraceId),
  )
  const selectedPoints = orderedPoints.filter(
    point => matchesSelectedExemplar(point.exemplar, selectedExemplar, selectedTraceId),
  )

  const renderMarker = (point: ScatterPoint, selected: boolean) => {
    const [px, py] = position(point)
    const colour = colours?.get(point.name) ?? 'var(--chart-1)'
    const shape = reasonShape(point.reason)
    if (!selected) {
      return (
        <path
          key={point.key}
          className="rr-scatter-point"
          data-trace={point.traceId}
          data-reason={point.reason}
          d={markerPath(shape, px, py)}
          stroke={colour}
          fill={shape === 'cross' ? 'none' : colour}
          fillOpacity={shape === 'cross' ? undefined : 0.55}
        />
      )
    }
    return (
      <g key={point.key}>
        <circle className="rr-scatter-selected-halo" cx={round(px)} cy={round(py)} r={11} />
        <circle className="rr-scatter-selected-ring" cx={round(px)} cy={round(py)} r={7} />
        <path
          className="rr-scatter-point"
          data-trace={point.traceId}
          data-reason={point.reason}
          data-selected="true"
          d={markerPath(shape, px, py, 5.5)}
          stroke={colour}
          fill={shape === 'cross' ? 'none' : colour}
          fillOpacity={shape === 'cross' ? undefined : 0.9}
        />
      </g>
    )
  }

  const tooltipPlacement = hoveredPoint && !brush ? (() => {
    const [hx, hy] = position(hoveredPoint)
    const alignRight = hx > width * 0.58
    return {
      hx,
      hy,
      style: {
        top: Math.max(8, Math.min(hy - 14, HEIGHT - 104)),
        ...(alignRight
          ? { right: Math.max(8, width - hx + 12) }
          : { left: Math.min(Math.max(MARGIN.left, hx + 12), Math.max(MARGIN.left, width - 220)) }),
      },
    }
  })() : null

  return (
    <ExportableChart definitionId="exemplar-scatter" title={TITLE} description={description} rows={points} columns={columns} allowSVG={!asTable}>
      <ChartTableToggle asTable={asTable} onToggle={() => setAsTable(value => !value)} />
      {asTable
        ? <div className="table-viewport-wrap"><table className="tx-table" data-table-pagination="off">
          <caption className="sr-only">{TITLE}, slowest first</caption>
          <thead><tr><th scope="col">Time</th><th scope="col">Transaction</th><th scope="col">Kept because</th><th scope="col">Response time</th><th scope="col">Trace</th></tr></thead>
          <tbody>{points.map(point => {
            const isSelected = matchesSelectedExemplar(point.exemplar, selectedExemplar, selectedTraceId)
            return (
              <tr key={point.key} className={isSelected ? 'selected' : undefined} data-selected={isSelected ? 'true' : undefined}>
                <th scope="row">{elapsed(point.t)}</th><td>{point.name}</td><td>{reasonLabel(point.reason)}</td><td>{ms(point.durationMs)}</td>
                <td><button type="button" className="btn btn-ghost btn-sm" onClick={() => onInspect(point.traceId, point.exemplar)}>Inspect</button></td>
              </tr>
            )
          })}</tbody>
        </table></div>
        : <div ref={wrapRef} className="rr-scatter">
          <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
            {hasLimit && <line className="rr-chart-limit" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={round(y(slaMs))} y2={round(y(slaMs))} strokeWidth="1.5" strokeDasharray="4 3" />}
            {/* Unselected slowest last, then hover halo, then selected highlight on top. */}
            {unselectedPoints.map(point => renderMarker(point, false))}
            {tooltipPlacement && (
              <circle
                className="rr-scatter-hover-ring"
                cx={round(tooltipPlacement.hx)}
                cy={round(tooltipPlacement.hy)}
                r={7}
              />
            )}
            {selectedPoints.map(point => renderMarker(point, true))}
            {brush && <rect className="rr-scatter-brush" x={round(MARGIN.left + Math.min(brush.x0, brush.x1))} y={MARGIN.top} width={round(Math.abs(brush.x1 - brush.x0))} height={plotHeight} />}
            <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
            <text className="rr-chart-tick" x={MARGIN.left - 4} y={MARGIN.top + 8} textAnchor="end">{ms(hi)}</text>
            <text className="rr-chart-tick" x={MARGIN.left - 4} y={base} textAnchor="end">{ms(lo)}</text>
            <text className="rr-chart-tick" x={MARGIN.left} y={HEIGHT - 6}>{elapsed(t0)}</text>
            <text className="rr-chart-tick" x={MARGIN.left + plotWidth} y={HEIGHT - 6} textAnchor="end">{elapsed(t1)}</text>
          </svg>
          <button
            type="button"
            className="rr-scatter-hit"
            style={{
              left: MARGIN.left,
              top: MARGIN.top,
              width: plotWidth,
              height: plotHeight,
              cursor: hoveredPoint ? 'pointer' : onBrush ? 'crosshair' : 'default',
            }}
            aria-label={`Inspect the sample under the pointer${onBrush ? ', or drag to choose a time window' : ''}; keyboard switches to table view`}
            onPointerDown={pointerDown}
            onPointerMove={pointerMove}
            onPointerUp={pointerUp}
            onPointerCancel={pointerCancel}
            onPointerLeave={() => setHoverState(null)}
            onMouseLeave={() => setHoverState(null)}
            onClick={click}
          />
          {hoveredPoint && tooltipPlacement && (
            <div className="rr-scatter-tooltip" data-testid="exemplar-scatter-tooltip" role="tooltip" style={tooltipPlacement.style}>
              <div className="rr-scatter-tooltip-head">
                <span
                  className="rr-chart-swatch"
                  style={{ background: colours?.get(hoveredPoint.name) ?? 'var(--chart-1)' }}
                  aria-hidden="true"
                />
                <strong>{hoveredPoint.name}</strong>
              </div>
              {hoveredPoint.exemplar.group && (
                <div className="rr-scatter-tooltip-meta">Group: {hoveredPoint.exemplar.group}</div>
              )}
              <div className="rr-scatter-tooltip-row">
                <span>Response time: <strong>{ms(hoveredPoint.durationMs)}</strong></span>
                {hasLimit && hoveredPoint.durationMs > slaMs && (
                  <span className="rr-scatter-tooltip-sla">{`> ${ms(slaMs)} SLA`}</span>
                )}
              </div>
              <div className="rr-scatter-tooltip-meta">
                {exemplarStatusText(hoveredPoint.exemplar)} · {reasonLabel(hoveredPoint.reason)}
              </div>
              <div className="rr-scatter-tooltip-meta">
                {origin !== undefined ? `${elapsed(hoveredPoint.t)} elapsed · ` : ''}
                {reportTime(hoveredPoint.exemplar.timestamp, 'cell', { fallback: hoveredPoint.exemplar.timestamp })}
              </div>
              <div className="rr-scatter-tooltip-trace">Trace: {hoveredPoint.traceId.slice(0, 12)}…</div>
            </div>
          )}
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
    </ExportableChart>
  )
}
