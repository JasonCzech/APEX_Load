import { useState } from 'react'

import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import type { MetricsHistoryPoint } from '../../../types'
import SegmentedControl, { type SegmentedOption } from '../../ux/SegmentedControl'
import { formatMetric, reportTime } from '../metricVocabulary'
import ChartTableToggle from './ChartTableToggle'
import { isolatedPoints, linePath, niceCeil, round, useChartWidth } from './chartGeometry'
import {
  buildPhaseHistogram,
  NO_RESPONSE_COMPONENT,
  PHASE_COMPONENTS,
  PHASE_STATS,
  phaseHistogramAvailability,
  phaseHistogramNote,
  type PhaseBar,
  type PhaseStat,
} from './phaseHistogramModel'
import './charts.css'

interface Props {
  /** The run's interval history (archived summaries, optionally narrowed by VUsers); phases and percentiles are read from its points. */
  history: MetricsHistoryPoint[]
  /** Unfiltered archive interval history used to tell "run recorded no phases" apart from "filter excluded every interval". */
  unfilteredHistory?: MetricsHistoryPoint[]
  /** Epoch ms of the run start: the zoom window's zero and the elapsed axis's. */
  originMs?: number
  /** The page's zoom window, ms from the run start. */
  fromMs?: number
  toMs?: number
  /** True when the server returned a downsampled selection of intervals. */
  sampled?: boolean
  timeAxis: 'elapsed' | 'clock'
  loading?: boolean
  error?: string
}

const HEIGHT = 260
const MARGIN = { left: 56, right: 16, top: 16, bottom: 34 }
const TITLE = 'Response time by component over time'

const ms = (value: number | undefined) => (value === undefined ? '' : formatMetric('p95', value, false))

export default function PhaseTimeHistogram({ history, unfilteredHistory, originMs, fromMs, toMs, sampled = false, timeAxis, loading = false, error = '' }: Props) {
  const [stat, setStat] = useState<PhaseStat>('avg')
  const [asTable, setAsTable] = useState(false)
  const [wrapRef, width] = useChartWidth()

  const sourceHistory = unfilteredHistory ?? history
  const runAvailability = phaseHistogramAvailability(sourceHistory)
  const percentilesAvailable = runAvailability.percentilesAvailable
  const hasAnyPhases = runAvailability.avgAvailable || percentilesAvailable
  // Fall back to avg when the history (or a newly opened older run) recorded no component percentiles.
  const activeStat: PhaseStat = stat !== 'avg' && !percentilesAvailable ? 'avg' : stat
  const base = buildPhaseHistogram(history, activeStat, { originMs, fromMs, toMs, sampled })
  const options: SegmentedOption<PhaseStat>[] = PHASE_STATS.map(option => ({
    ...option,
    disabled: option.value !== 'avg' && !percentilesAvailable,
    title: option.value !== 'avg' && !percentilesAvailable ? 'Percentiles per component were not recorded for this run (older archive or no split request timings).' : undefined,
  }))
  const bars = base.bars

  const renderTitledMessage = (content: JSX.Element) => (
    <figure className="report-chart-card exportable-chart" aria-label={TITLE} data-chart-definition="phase-time-histogram">
      <div className="exportable-chart-heading">
        <figcaption>{TITLE}</figcaption>
      </div>
      {content}
    </figure>
  )

  if (loading && sourceHistory.length === 0) return renderTitledMessage(<p className="run-report-muted" role="status">Loading the interval history…</p>)
  if (error && sourceHistory.length === 0) return renderTitledMessage(<p className="run-report-muted" role="alert">{error}</p>)
  if (!hasAnyPhases) {
    return renderTitledMessage(
      <p className="run-report-muted" data-testid="phase-histogram-empty">This run recorded no per-component timings (DNS, connect, TLS, server, download), so there is nothing to chart over time.</p>,
    )
  }

  const showUnsplit = activeStat === 'avg' && bars.some(bar => bar.noResponse !== undefined)
  const note = phaseHistogramNote(activeStat, base.mergedIntervals, sampled)
  if (bars.length === 0) {
    return renderTitledMessage(
      <>
        <p className="report-chart-note">{note}</p>
        <div className="rr-chart-toolbar">
          <SegmentedControl ariaLabel="Statistic" value={activeStat} options={options} onChange={setStat} />
        </div>
        <p className="run-report-muted" data-testid="phase-histogram-no-bars">No intervals in the current time window or VUsers filter report {activeStat === 'avg' ? 'average' : activeStat.toUpperCase()} component times.</p>
      </>,
    )
  }

  const origin = originMs ?? bars[0]?.startMs ?? 0
  const metricColumns: ChartExportColumn<PhaseBar>[] = [
    { key: 'intervals', label: 'Intervals', value: bar => bar.intervals },
    ...PHASE_COMPONENTS.map(component => ({ key: component.key, label: `${component.label} (ms)`, value: (bar: PhaseBar) => bar.parts[component.key] })),
    ...(showUnsplit ? [{ key: 'no_ttfb', label: `${NO_RESPONSE_COMPONENT.label} (ms)`, value: (bar: PhaseBar) => bar.noResponse }] : []),
    { key: 'total', label: `Total ${activeStat === 'avg' ? 'average' : activeStat.toUpperCase()} (ms)`, value: bar => bar.total },
  ]
  const tableColumns: ChartExportColumn<PhaseBar>[] = [
    { key: 'from', label: timeAxis === 'elapsed' ? 'From (elapsed)' : 'From', value: bar => timeLabel(bar.startMs, origin, timeAxis, origin) },
    { key: 'to', label: timeAxis === 'elapsed' ? 'To (elapsed)' : 'To', value: bar => timeLabel(bar.endMs, origin, timeAxis, origin) },
    ...metricColumns,
  ]
  const exportColumns: ChartExportColumn<PhaseBar>[] = [
    tableColumns[0],
    tableColumns[1],
    { key: 'from_utc', label: 'From (UTC)', value: bar => new Date(bar.startMs).toISOString() },
    { key: 'to_utc', label: 'To (UTC)', value: bar => new Date(bar.endMs).toISOString() },
    ...metricColumns,
  ]

  const description = `${TITLE}, ${activeStat === 'avg' ? 'average' : activeStat.toUpperCase()}, ${bars.length.toLocaleString()} bar${bars.length === 1 ? '' : 's'}.`
  const plotWidth = Math.max(1, width - MARGIN.left - MARGIN.right)
  const plotHeight = HEIGHT - MARGIN.top - MARGIN.bottom
  const base0 = MARGIN.top + plotHeight
  const t0 = bars[0].startMs
  const t1 = bars[bars.length - 1].endMs
  const span = Math.max(1, t1 - t0)
  const yMax = niceCeil(Math.max(0, ...bars.map(bar => Math.max(bar.stack, bar.total ?? 0))))
  const x = (time: number) => MARGIN.left + ((time - t0) / span) * plotWidth
  const y = (value: number) => MARGIN.top + (1 - value / yMax) * plotHeight
  const ticks = [0, 0.25, 0.5, 0.75, 1].map(fraction => t0 + fraction * span)
  const totalPoints: Array<readonly [number, number | null]> = []
  bars.forEach((bar, index) => {
    if (index > 0 && (bar.afterGap || bar.startMs > bars[index - 1].endMs + 1)) {
      totalPoints.push([0, null])
    }
    totalPoints.push([x((bar.startMs + bar.endMs) / 2), bar.total === undefined ? null : y(bar.total)])
  })

  const segments = (bar: PhaseBar) => {
    let acc = 0
    const rows: Array<{ key: string; label: string; color: string; value: number; from: number }> = []
    for (const component of PHASE_COMPONENTS) {
      const value = bar.parts[component.key]
      if (value === undefined || value <= 0) continue
      rows.push({ key: component.key, label: component.label, color: component.color, value, from: acc })
      acc += value
    }
    if (bar.noResponse) rows.push({ key: 'noResponse', label: NO_RESPONSE_COMPONENT.label, color: NO_RESPONSE_COMPONENT.color, value: bar.noResponse, from: acc })
    return rows
  }
  const barTitle = (bar: PhaseBar) => [
    `${timeLabel(bar.startMs, origin, timeAxis, origin)} – ${timeLabel(bar.endMs, origin, timeAxis, bar.startMs)}${bar.intervals > 1 ? ` (${bar.intervals} intervals)` : ''}`,
    ...PHASE_COMPONENTS.flatMap(component => bar.parts[component.key] === undefined ? [] : [`${component.label}: ${ms(bar.parts[component.key])}`]),
    ...(bar.noResponse !== undefined ? [`${NO_RESPONSE_COMPONENT.label}: ${ms(bar.noResponse)}`] : []),
    ...(bar.total !== undefined ? [`Total ${activeStat === 'avg' ? 'average' : activeStat.toUpperCase()}: ${ms(bar.total)}`] : []),
  ].join('\n')

  return (
    <ExportableChart definitionId="phase-time-histogram" title={TITLE} description={description} rows={bars} columns={exportColumns} allowSVG={!asTable} note={note}>
      <div className="rr-chart-toolbar">
        <SegmentedControl ariaLabel="Statistic" value={activeStat} options={options} onChange={setStat} />
        <ChartTableToggle asTable={asTable} onToggle={() => setAsTable(value => !value)} />
      </div>
      {asTable && (
        <div className="table-viewport-wrap">
          <table className="tx-table" data-table-pagination="off">
            <caption className="sr-only">{description}</caption>
            <thead><tr>{tableColumns.map(column => <th key={column.key} scope="col">{column.label}</th>)}</tr></thead>
            <tbody>{bars.map((bar, barIndex) => <tr key={`${bar.startMs}-${barIndex}`}>
              {tableColumns.map((column, index) => {
                const value = column.value(bar)
                const cell = column.key === 'from' || column.key === 'to'
                  ? String(value ?? '—')
                  : column.key === 'intervals'
                    ? (typeof value === 'number' ? value.toLocaleString() : '—')
                    : formatMetric('p95', typeof value === 'number' ? value : undefined, false)
                return index === 0 ? <th key={column.key} scope="row">{cell}</th> : <td key={column.key}>{cell}</td>
              })}
            </tr>)}</tbody>
          </table>
        </div>
      )}
      {!asTable && (
        <div ref={wrapRef}>
          <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg" data-testid="phase-histogram-svg">
            <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base0} y2={base0} />
            {[0, 0.5, 1].map(fraction => <text key={fraction} className="rr-chart-tick" x={MARGIN.left - 6} y={fraction === 0 ? base0 : y(yMax * fraction) + 4} textAnchor="end">{fraction === 0 ? '0' : formatMetric('p95', yMax * fraction)}</text>)}
            {ticks.map((tick, index) => <text key={index} className="rr-chart-tick" x={round(x(tick))} y={base0 + 14} textAnchor={index === 0 ? 'start' : index === ticks.length - 1 ? 'end' : 'middle'}>{timeLabel(tick, origin, timeAxis, index === 0 ? origin : ticks[index - 1])}</text>)}
            {bars.map((bar, barIndex) => {
              const x0 = Math.round(x(bar.startMs))
              const x1 = Math.max(x0 + 1, Math.round(x(bar.endMs)))
              const barWidth = x1 - x0
              return (
                <g key={`${bar.startMs}-${barIndex}`} className="rr-phase-bar" data-intervals={bar.intervals}>
                  <title>{barTitle(bar)}</title>
                  {segments(bar).map(segment => {
                    const yTop = Math.round(y(segment.from + segment.value))
                    const yBottom = Math.round(y(segment.from))
                    const segHeight = Math.max(1, yBottom - yTop)
                    const segY = Math.min(yTop, yBottom - 1)
                    return (
                      <rect key={segment.key} data-component={segment.key} x={x0} width={barWidth} y={segY} height={segHeight} fill={segment.color} shapeRendering="crispEdges" />
                    )
                  })}
                </g>
              )
            })}
            <path className="rr-phase-total-line" data-testid="phase-histogram-total" d={linePath(totalPoints)} fill="none" strokeWidth="2" />
            {isolatedPoints(totalPoints).map(([cx, cy], dotIndex) => <circle key={dotIndex} className="rr-phase-total-dot" cx={round(cx)} cy={round(cy)} r="2.5" />)}
          </svg>
          <ul className="rr-chart-legend" aria-label="Components">
            {PHASE_COMPONENTS.map(component => <li key={component.key}><span className="rr-chart-swatch" style={{ background: component.color }} />{component.label}</li>)}
            {showUnsplit && <li><span className="rr-chart-swatch" style={{ background: NO_RESPONSE_COMPONENT.color }} />{NO_RESPONSE_COMPONENT.label}</li>}
            <li><span className="rr-phase-total-swatch" />Total {activeStat === 'avg' ? 'average' : activeStat.toUpperCase()}</li>
          </ul>
        </div>
      )}
    </ExportableChart>
  )
}

function timeLabel(time: number, origin: number, axis: 'elapsed' | 'clock', previous?: number): string {
  return reportTime(time, 'axis', { origin, clock: axis === 'clock', ...(previous !== undefined ? { previous } : {}) })
}
