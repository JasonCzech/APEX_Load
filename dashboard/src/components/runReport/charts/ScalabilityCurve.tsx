import { useEffect, useRef, useState } from 'react'

import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import { formatMetric, metricLabel } from '../metricVocabulary'
import ChartTableToggle from './ChartTableToggle'
import { linePath, niceCeil, round, useChartWidth } from './chartGeometry'
import { scalabilityMarks, scalabilityNote, scalabilityPoints, type RunArchiveScalability, type ScalabilityPoint } from './scalabilityCurveModel'
import './charts.css'

interface Props {
  /** report.scalability; its sla_ms is the limit drawn and judged. */
  scalability: RunArchiveScalability | null | undefined
  /** "View as table": the page opens the load impact heatmap. */
  onViewTable?: () => void
  /** Controlled chart or table view (a report block's `mode`); omitted, the card keeps its own. */
  mode?: 'chart' | 'table'
  /** Called when the reader switches between the chart and its table. */
  onModeChange?: (mode: 'chart' | 'table') => void
}

const HEIGHT = 240
const MARGIN = { left: 52, right: 60, top: 28, bottom: 34 }
const TITLE = 'Scalability: throughput and P95 by VUsers'

const COLUMNS: ChartExportColumn<ScalabilityPoint>[] = [
  { key: 'stage_index', label: 'Stage', value: point => point.stageIndex },
  { key: 'vusers', label: metricLabel('vusers', 'column'), value: point => point.vusers },
  { key: 'throughput', label: metricLabel('throughput', 'column'), value: point => point.throughput },
  { key: 'p95_ms', label: metricLabel('p95', 'column'), value: point => point.p95 },
  { key: 'p95_group', label: 'P95 group', value: point => point.p95Group },
  { key: 'partial', label: 'Partial stage', value: point => point.partial },
  { key: 'ramp_down', label: 'Ramp-down stage', value: point => point.rampDown },
]

/**
 * PT2.5: throughput (left axis) and P95 (right axis) per load stage, with the
 * limit as a rule and the server's knee and SLA crossing marked. Partial
 * stages are hollow; ramp-down stages are their own dotted series, so the
 * ramp-up curve never folds back. Nothing about the knee is computed here.
 */
export default function ScalabilityCurve({ scalability, onViewTable, mode, onModeChange }: Props) {
  const [wrapRef, width] = useChartWidth()
  const [localAsTable, setLocalAsTable] = useState(false)
  const asTable = mode ? mode === 'table' : localAsTable
  const toggleTable = () => {
    const next = !asTable
    if (!mode) setLocalAsTable(next)
    else onModeChange?.(next ? 'table' : 'chart')
  }
  // The card's own choice is reported as it stands, on mount too (see LatencyDistribution).
  const onModeChangeRef = useRef(onModeChange)
  onModeChangeRef.current = onModeChange
  useEffect(() => {
    if (!mode) onModeChangeRef.current?.(localAsTable ? 'table' : 'chart')
  }, [localAsTable, mode, scalability])
  const points = scalabilityPoints(scalability)
  if (!scalability || points.length === 0) return null

  const limit = typeof scalability.sla_ms === 'number' && scalability.sla_ms > 0 ? scalability.sla_ms : undefined
  const marks = scalabilityMarks(scalability)
  const rampUp = points.filter(point => !point.rampDown)
  const rampDown = points.filter(point => point.rampDown)
  const plotWidth = Math.max(1, width - MARGIN.left - MARGIN.right)
  const plotHeight = HEIGHT - MARGIN.top - MARGIN.bottom
  const base = MARGIN.top + plotHeight
  const vusersMax = niceCeil(Math.max(...points.map(point => point.vusers), ...marks.map(mark => mark.vusers)))
  const throughputMax = niceCeil(Math.max(0, ...points.map(point => point.throughput)))
  const p95Max = niceCeil(Math.max(0, ...points.map(point => point.p95 ?? 0), limit ? limit * 1.1 : 0))
  const x = (vusers: number) => MARGIN.left + (Math.max(0, vusers) / vusersMax) * plotWidth
  const yLeft = (value: number) => MARGIN.top + (1 - value / throughputMax) * plotHeight
  const yRight = (value: number) => MARGIN.top + (1 - value / p95Max) * plotHeight
  const description = `${TITLE}, ${points.length.toLocaleString()} load stage${points.length === 1 ? '' : 's'}${marks.length ? `. ${marks.map(mark => [mark.label, mark.detail].filter(Boolean).join(': ')).join('. ')}` : ''}.`
  const series = (subset: readonly ScalabilityPoint[], suffix: string, dash?: string) => <>
    <path className={`rr-scalability-throughput${suffix}`} d={linePath(subset.map(point => [x(point.vusers), yLeft(point.throughput)]))} fill="none" strokeWidth="2" strokeDasharray={dash} />
    <path className={`rr-scalability-p95${suffix}`} d={linePath(subset.map(point => [x(point.vusers), point.p95 === null ? null : yRight(point.p95)]))} fill="none" strokeWidth="2" strokeDasharray={dash ?? '6 3'} />
  </>

  return (
    <ExportableChart definitionId="scalability-curve" title={TITLE} description={description} rows={points} columns={COLUMNS} allowSVG={!asTable}
      note={scalabilityNote(points, scalability.throughput_basis)}>
      {/* With the page's table (the load impact heatmap) the link opens it, and the data table stays for screen readers. */}
      {onViewTable
        ? <button type="button" className="btn btn-ghost btn-sm rr-chart-table-toggle" onClick={onViewTable}>View as table</button>
        : <ChartTableToggle asTable={asTable} onToggle={toggleTable} />}
      {(asTable || onViewTable) && <div className={onViewTable ? 'sr-only' : 'table-viewport-wrap'}><table className="tx-table" data-table-pagination="off">
        <caption className="sr-only">{TITLE}</caption>
        <thead><tr>{COLUMNS.slice(1, 4).map(column => <th key={column.key} scope="col">{column.label}</th>)}<th scope="col">Stage</th></tr></thead>
        <tbody>{points.map((point, index) => <tr key={`${point.stageIndex}-${index}`}>
          <th scope="row">{formatMetric('vusers', point.vusers)}</th><td>{formatMetric('throughput', point.throughput, false)}</td>
          <td>{formatMetric('p95', point.p95, false)}{point.p95Group ? ` (${point.p95Group})` : ''}</td>
          <td>{[point.partial && 'Partial', point.rampDown && 'Ramp-down'].filter(Boolean).join(', ') || 'Full'}</td>
        </tr>)}</tbody>
      </table></div>}
      {!asTable && <div ref={wrapRef}>
        <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
          {marks.map((mark, index) => <g key={mark.kind} className={`rr-scalability-mark rr-scalability-mark-${mark.kind}`} data-vusers={mark.vusers}>
            <line x1={round(x(mark.vusers))} x2={round(x(mark.vusers))} y1={MARGIN.top - 4} y2={base} strokeDasharray="2 3" />
            <text x={round(x(mark.vusers))} y={MARGIN.top - 8 - index * 12} textAnchor={x(mark.vusers) > MARGIN.left + plotWidth / 2 ? 'end' : 'start'}>{mark.label}</text>
          </g>)}
          {limit !== undefined && <line className="rr-chart-limit" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={round(yRight(limit))} y2={round(yRight(limit))} strokeWidth="1.5" strokeDasharray="4 3" />}
          {series(rampUp, '')}
          {rampDown.length > 0 && series(rampDown, ' rr-scalability-ramp-down-line', '1 3')}
          {points.map((point, index) => <g key={`${point.stageIndex}-${index}`} data-stage={point.stageIndex}
            className={[point.partial && 'rr-scalability-partial', point.rampDown && 'rr-scalability-ramp-down'].filter(Boolean).join(' ') || undefined}
            data-partial={point.partial ? 'true' : undefined} data-ramp-down={point.rampDown ? 'true' : undefined}>
            <circle className="rr-scalability-throughput-marker" cx={round(x(point.vusers))} cy={round(yLeft(point.throughput))} r="4" strokeWidth="1.5" />
            {point.p95 !== null && <rect className="rr-scalability-p95-marker" x={round(x(point.vusers)) - 3.5} y={round(yRight(point.p95)) - 3.5} width="7" height="7" strokeWidth="1.5" />}
          </g>)}
          <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
          <text className="rr-chart-tick" x={MARGIN.left - 6} y={MARGIN.top + 4} textAnchor="end">{formatMetric('throughput', throughputMax)}</text>
          <text className="rr-chart-tick" x={MARGIN.left - 6} y={base} textAnchor="end">0</text>
          <text className="rr-chart-tick" x={MARGIN.left + plotWidth + 6} y={MARGIN.top + 4}>{formatMetric('p95', p95Max)}</text>
          <text className="rr-chart-tick" x={MARGIN.left + plotWidth + 6} y={base}>0 ms</text>
          <text className="rr-chart-tick" x={MARGIN.left} y={base + 14} textAnchor="middle">0</text>
          <text className="rr-chart-tick" x={MARGIN.left + plotWidth} y={base + 14} textAnchor="end">{formatMetric('vusers', vusersMax)}</text>
          <text className="rr-chart-tick" x={MARGIN.left + plotWidth / 2} y={HEIGHT - 4} textAnchor="middle">{metricLabel('vusers', 'axis')}</text>
        </svg>
        <p className="rr-chart-legend" aria-hidden="true">
          <span className="rr-legend-throughput">● {metricLabel('throughput', 'axis')}, left</span>
          <span className="rr-legend-p95">■ {metricLabel('p95', 'axis')}, right</span>
          {limit !== undefined && <span className="rr-legend-limit">— Limit {formatMetric('p95', limit)}</span>}
        </p>
      </div>}
    </ExportableChart>
  )
}
