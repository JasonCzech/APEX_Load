import { useMemo, useState, type MouseEvent } from 'react'

import type { MetricsHistoryPoint } from '../../../types'
import type { TimelineBreachWindow } from '../runReportModel'
import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import { formatElapsed, formatMetric, metricLabel } from '../metricVocabulary'
import ChartTableToggle from './ChartTableToggle'
import { linePath, niceCeil, round, useChartWidth } from './chartGeometry'
import { listedBreachWindows, RUN_SHAPE_LISTED_BANDS, runShapePoints, runShapeStagesFromHistory, runShapeWindowAt, steppedAreaPath, sustainedBreachWindows, type RunShapePoint, type RunShapeStage, type RunShapeWindow } from './runShapeModel'
import './charts.css'

interface Props {
  /** The merged summary history (mergeTimelineHistory). */
  history: readonly MetricsHistoryPoint[]
  /** The P95 limit. Without it the strip draws no rule and no bands. */
  slaMs?: number
  /** The error-rate limit; drawn instead of P95 when the run has no latency limit. */
  errorLimitPct?: number
  /** Load level changes at epoch ms; read from the history's VUser changes when omitted. */
  stages?: readonly RunShapeStage[]
  /** Epoch milliseconds of the run start; the first sample when omitted. */
  runStartMs?: number
  /** A click on the strip: the window to open in Performance, in ms from the run start. */
  onSelectWindow?: (window: RunShapeWindow) => void
  /**
   * The report's sustained breach periods (EX5.3), epoch ms, for the metric
   * the strip draws. When given they are the bands; otherwise the strip finds
   * them in the history (an older report).
   */
  sustainedWindows?: readonly TimelineBreachWindow<number>[]
}

const HEIGHT = 120
const MARGIN = { left: 40, right: 56, top: 10, bottom: 20 }
const STAGES_LISTED = 12

/**
 * PT2.4: the run at a glance. VUsers as a stepped area (left axis), P95 as a
 * line (right axis), the limit as a rule, sustained breaches as bands and
 * load level changes as ticks. The bands come from a rolling median, so a
 * value that flickers around the limit is one period; the line stays raw. A
 * run judged on error rate alone draws error rate.
 */
export default function RunShapeStrip({ history, slaMs, errorLimitPct, stages, runStartMs, onSelectWindow, sustainedWindows }: Props) {
  const [wrapRef, width] = useChartWidth()
  const [asTable, setAsTable] = useState(false)
  const hasP95Limit = typeof slaMs === 'number' && slaMs > 0
  const hasErrorLimit = typeof errorLimitPct === 'number' && Number.isFinite(errorLimitPct)
  const errorOnly = !hasP95Limit && hasErrorLimit
  const metric = errorOnly ? 'errorPct' : 'p95'
  const metricId = errorOnly ? 'errorRate' : 'p95'
  const limit = errorOnly ? errorLimitPct : hasP95Limit ? slaMs : undefined
  const points = useMemo(() => runShapePoints(history, metric), [history, metric])
  const bands = useMemo<readonly TimelineBreachWindow<number>[]>(() => {
    if (limit === undefined) return []
    return sustainedWindows ?? sustainedBreachWindows(history, metric, limit)
  }, [history, limit, metric, sustainedWindows])
  const listedBands = useMemo(() => listedBreachWindows(bands), [bands])
  const levelStages = useMemo(() => stages ?? runShapeStagesFromHistory(history, runStartMs), [stages, history, runStartMs])
  if (points.length === 0) return null

  const t0 = points[0].t
  const t1 = points[points.length - 1].t
  const origin = typeof runStartMs === 'number' && Number.isFinite(runStartMs) ? runStartMs : t0
  const plotWidth = Math.max(1, width - MARGIN.left - MARGIN.right)
  const plotHeight = HEIGHT - MARGIN.top - MARGIN.bottom
  const span = t1 > t0 ? t1 - t0 : 1
  const x = (t: number) => MARGIN.left + ((Math.min(Math.max(t, t0), t1) - t0) / span) * plotWidth
  const vusersMax = niceCeil(Math.max(0, ...points.map(point => point.vusers ?? 0)))
  const valueMax = niceCeil(Math.max(0, ...points.map(point => point.value ?? 0), limit ? limit * 1.1 : 0))
  const yLeft = (value: number) => MARGIN.top + (1 - value / vusersMax) * plotHeight
  const yRight = (value: number) => MARGIN.top + (1 - value / valueMax) * plotHeight
  const base = MARGIN.top + plotHeight

  const area = steppedAreaPath(points, x, yLeft, base, t1)
  const line = linePath(points.map(point => [x(point.t), point.value === null ? null : yRight(point.value)]))
  const metricName = metricLabel(metricId, 'tile')
  const title = `Run shape: VUsers and ${metricLabel(metricId, 'sentence')}`
  const visibleStages = levelStages.filter(stage => stage.atMs > t0 && stage.atMs <= t1)

  const select = (event: MouseEvent<HTMLButtonElement>) => {
    if (!onSelectWindow) return
    // A keyboard press has no position: it opens the whole run.
    if (event.detail === 0) { onSelectWindow({ from: t0 - origin, to: t1 - origin }); return }
    const box = event.currentTarget.getBoundingClientRect()
    const fraction = box.width > 0 ? Math.min(1, Math.max(0, (event.clientX - box.left) / box.width)) : 0
    const window = runShapeWindowAt(points, bands, t0 + fraction * span, origin)
    if (window) onSelectWindow(window)
  }

  const columns: ChartExportColumn<RunShapePoint>[] = [
    { key: 'elapsed', label: 'Elapsed', value: point => formatElapsed(point.t - origin) },
    { key: 'timestamp', label: 'Timestamp (UTC)', value: point => new Date(point.t).toISOString() },
    { key: 'vusers', label: metricLabel('vusers', 'column'), value: point => point.vusers },
    { key: metric, label: metricLabel(metricId, 'column'), value: point => point.value },
  ]
  const limitNote = limit === undefined ? '' : `, with the ${metricLabel(metricId, 'sentence')} limit of ${formatMetric(metricId, limit)}. Bands mark sustained breaches: ${bands.length.toLocaleString()} period${bands.length === 1 ? '' : 's'} where ${metricLabel(metricId, 'sentence')} stayed over the ${formatMetric(metricId, limit)} limit`

  return (
    <ExportableChart definitionId="run-shape" title={title} rows={points} columns={columns} allowSVG={!asTable} description={`${title}${limitNote}.`}>
      <ChartTableToggle asTable={asTable} onToggle={() => setAsTable(value => !value)} />
      {asTable
        ? <div className="table-viewport-wrap"><table className="tx-table" data-table-pagination="off">
          <caption className="sr-only">{title}</caption>
          <thead><tr><th scope="col">Elapsed</th><th scope="col">{metricLabel('vusers', 'column')}</th><th scope="col">{metricLabel(metricId, 'column')}</th></tr></thead>
          <tbody>{points.map(point => <tr key={point.t}>
            <th scope="row">{formatElapsed(point.t - origin)}</th><td>{formatMetric('vusers', point.vusers)}</td><td>{formatMetric(metricId, point.value, false)}</td>
          </tr>)}</tbody>
        </table></div>
        : <div ref={wrapRef} className="rr-run-shape">
          <svg width={width} height={HEIGHT} role="img" aria-label={title} className="rr-chart-svg">
            {bands.map(band => <rect key={`${band.start}-${band.end}`} className="rr-run-shape-band" data-start={band.start} data-end={band.end}
              x={round(x(band.start))} y={MARGIN.top} width={Math.max(2, round(x(band.end) - x(band.start)))} height={plotHeight} />)}
            {area && <path className="rr-run-shape-vusers" d={area} strokeWidth="1" />}
            {limit !== undefined && <line className="rr-chart-limit" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={round(yRight(limit))} y2={round(yRight(limit))} strokeWidth="1.5" strokeDasharray="4 3" />}
            <path className="rr-run-shape-line" d={line} fill="none" strokeWidth="1.75" />
            {visibleStages.map(stage => <line key={`${stage.atMs}-${stage.label}`} className="rr-run-shape-stage" data-at={stage.atMs}
              x1={round(x(stage.atMs))} x2={round(x(stage.atMs))} y1={base - 6} y2={base} strokeWidth="1.5"><title>{stage.label}</title></line>)}
            <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
            <text className="rr-chart-tick" x={MARGIN.left - 4} y={MARGIN.top + 8} textAnchor="end">{formatMetric('vusers', vusersMax)}</text>
            <text className="rr-chart-tick" x={MARGIN.left - 4} y={base} textAnchor="end">0</text>
            <text className="rr-chart-tick" x={MARGIN.left + plotWidth + 4} y={MARGIN.top + 8}>{formatMetric(metricId, valueMax)}</text>
            <text className="rr-chart-tick" x={MARGIN.left} y={HEIGHT - 4}>{formatElapsed(t0 - origin)}</text>
            <text className="rr-chart-tick" x={MARGIN.left + plotWidth} y={HEIGHT - 4} textAnchor="end">{formatElapsed(t1 - origin)}</text>
          </svg>
          {onSelectWindow && <button type="button" className="rr-run-shape-hit" onClick={select}
            style={{ left: MARGIN.left, top: MARGIN.top, width: plotWidth, height: plotHeight }}
            aria-label={`Open Performance at this point of the run (${metricName}); the keyboard opens the whole run`} />}
        </div>}
      {/* The tick titles sit under the click target, so the levels are also listed here. */}
      {visibleStages.length > 0 && <p className="rr-run-shape-stages">
        Load levels: {visibleStages.slice(0, STAGES_LISTED).map(stage => stage.label).join(' · ')}
        {visibleStages.length > STAGES_LISTED ? ` · and ${(visibleStages.length - STAGES_LISTED).toLocaleString()} more` : ''}
      </p>}
      {onSelectWindow && bands.length > 0 && <>
        <ul className="rr-chart-chips" aria-label="Breach windows">
          {listedBands.map(band => <li key={`${band.start}-${band.end}`}>
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => onSelectWindow({ from: band.start - origin, to: band.end - origin })}>
              Breach {formatElapsed(band.start - origin)}–{formatElapsed(band.end - origin)}
            </button>
          </li>)}
        </ul>
        {bands.length > RUN_SHAPE_LISTED_BANDS && <p className="rr-run-shape-stages" data-more-bands={bands.length - RUN_SHAPE_LISTED_BANDS}>
          and {(bands.length - RUN_SHAPE_LISTED_BANDS).toLocaleString()} shorter period{bands.length - RUN_SHAPE_LISTED_BANDS === 1 ? '' : 's'}; select one on the strip
        </p>}
      </>}
    </ExportableChart>
  )
}
