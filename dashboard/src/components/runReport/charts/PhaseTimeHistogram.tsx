import { useEffect, useId, useRef, useState, type CSSProperties, type KeyboardEvent, type MouseEvent, type PointerEvent } from 'react'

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
  PHASE_HISTOGRAM_MAX_BARS,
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
const roundPx = (value: number) => Math.round(value * 1000) / 1000

export default function PhaseTimeHistogram({ history, unfilteredHistory, originMs, fromMs, toMs, sampled = false, timeAxis, loading = false, error = '' }: Props) {
  const [stat, setStat] = useState<PhaseStat>('avg')
  const [asTable, setAsTable] = useState(false)
  const [activeIndex, setActiveIndex] = useState<number | null>(null)
  const pointerDownRef = useRef(false)
  const tooltipId = useId()
  const [wrapRef, width] = useChartWidth()

  const sourceHistory = unfilteredHistory ?? history
  const runAvailability = phaseHistogramAvailability(sourceHistory)
  const percentilesAvailable = runAvailability.percentilesAvailable
  const hasAnyPhases = runAvailability.avgAvailable || percentilesAvailable
  // Fall back to avg when the history (or a newly opened older run) recorded no component percentiles.
  const activeStat: PhaseStat = stat !== 'avg' && !percentilesAvailable ? 'avg' : stat
  const plotWidth = Math.max(1, width - MARGIN.left - MARGIN.right)
  const maxBars = Math.min(PHASE_HISTOGRAM_MAX_BARS, Math.max(1, Math.floor(plotWidth)))
  const base = buildPhaseHistogram(history, activeStat, { originMs, fromMs, toMs, sampled, maxBars })
  const options: SegmentedOption<PhaseStat>[] = PHASE_STATS.map(option => ({
    ...option,
    disabled: option.value !== 'avg' && !percentilesAvailable,
    title: option.value !== 'avg' && !percentilesAvailable ? 'Percentiles per component were not recorded for this run (older archive or no split request timings).' : undefined,
  }))
  const bars = base.bars

  useEffect(() => {
    setActiveIndex(null)
    pointerDownRef.current = false
  }, [asTable, activeStat, originMs, fromMs, toMs, sampled, history, maxBars, bars.length])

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

  const plotRight = MARGIN.left + plotWidth
  const minBarStep = roundPx(Math.min(0.001, plotWidth / Math.max(1, bars.length)))
  const remContigAfter = new Array<number>(bars.length).fill(0)
  const clusterCeiling = new Array<number>(bars.length).fill(plotRight)
  for (let i = bars.length - 1; i >= 0; i -= 1) {
    const cur = bars[i]
    const nxt = bars[i + 1]
    const contiguousNext = nxt !== undefined && !nxt.afterGap && nxt.startMs <= cur.endMs + 1
    if (contiguousNext) {
      remContigAfter[i] = remContigAfter[i + 1] + 1
      clusterCeiling[i] = clusterCeiling[i + 1]
    } else {
      remContigAfter[i] = 0
      clusterCeiling[i] = roundPx(Math.min(plotRight, nxt ? x(nxt.startMs) : plotRight))
    }
  }
  const barLayout: Array<{ x0: number; x1: number; barWidth: number; contiguousNext: boolean }> = []
  let prevContiguousX1: number | undefined
  for (let barIndex = 0; barIndex < bars.length; barIndex += 1) {
    const bar = bars[barIndex]
    const prevBar = bars[barIndex - 1]
    const nextBar = bars[barIndex + 1]
    const contiguousPrev = prevBar !== undefined && !bar.afterGap && bar.startMs <= prevBar.endMs + 1
    const contiguousNext = remContigAfter[barIndex] > 0
    const floorBound = contiguousPrev && prevContiguousX1 !== undefined
      ? prevContiguousX1
      : (prevBar ? (prevContiguousX1 ?? roundPx(x(prevBar.endMs))) : MARGIN.left)
    const remTotalAfter = bars.length - 1 - barIndex
    // Every following bar (inside this contiguous cluster or after a gap) must keep minBarStep inside plotRight.
    const globalCeiling = roundPx(Math.max(roundPx(floorBound + minBarStep), plotRight - remTotalAfter * minBarStep))
    const preferredCeiling = roundPx(clusterCeiling[barIndex] - remContigAfter[barIndex] * minBarStep)
    const ceilingBound = Math.min(globalCeiling, Math.max(roundPx(floorBound + minBarStep), preferredCeiling))
    const x0Raw = contiguousPrev && prevContiguousX1 !== undefined ? prevContiguousX1 : x(bar.startMs)
    const rawEnd = contiguousNext ? x(nextBar.startMs) : x(bar.endMs)
    let x0 = x0Raw
    let x1 = rawEnd
    if (contiguousNext) {
      x1 = Math.max(x0, rawEnd)
    } else {
      const ceiling = Math.min(ceilingBound, nextBar ? x(nextBar.startMs) : plotRight)
      x1 = Math.min(ceiling, Math.max(x0 + 1, rawEnd))
      if (x1 - x0 < 1 && !contiguousPrev) {
        const floor = prevBar ? (prevContiguousX1 ?? x(prevBar.endMs)) : MARGIN.left
        x0 = Math.max(floor, Math.min(x0, x1 - 1))
      }
    }
    const maxStart = roundPx(ceilingBound - minBarStep)
    const rX0 = contiguousPrev
      ? roundPx(Math.min(Math.max(MARGIN.left, floorBound), maxStart))
      : roundPx(Math.max(floorBound, Math.min(x0, maxStart)))
    const rX1 = roundPx(Math.max(roundPx(rX0 + minBarStep), Math.min(ceilingBound, x1)))
    const barWidth = Math.max(0, roundPx(rX1 - rX0))
    barLayout.push({ x0: rX0, x1: rX1, barWidth, contiguousNext })
    prevContiguousX1 = rX1
  }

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

  const hitBarIndex = (event: Pick<MouseEvent<HTMLElement>, 'clientX' | 'currentTarget'>): number | null => {
    if (bars.length === 1 && t0 === t1) return 0
    const rect = event.currentTarget.getBoundingClientRect()
    const relX = rect.width > 0
      ? Math.max(0, Math.min(plotWidth, (event.clientX - rect.left) * (plotWidth / rect.width)))
      : Math.max(0, Math.min(plotWidth, event.clientX))
    const targetX = MARGIN.left + relX
    for (let index = 0; index < barLayout.length; index += 1) {
      const layout = barLayout[index]
      if (layout.barWidth <= 0) continue
      if (targetX < layout.x0) return null
      if (targetX < layout.x1 || (!layout.contiguousNext && targetX <= layout.x1)) {
        return index
      }
    }
    return null
  }

  const handlePointerDown = (event: PointerEvent<HTMLButtonElement>) => {
    pointerDownRef.current = true
    setActiveIndex(hitBarIndex(event))
  }

  const handlePointerMove = (event: PointerEvent<HTMLButtonElement>) => {
    setActiveIndex(hitBarIndex(event))
  }

  const handlePointerUp = () => {
    pointerDownRef.current = false
  }

  const handleFocus = () => {
    if (pointerDownRef.current) {
      pointerDownRef.current = false
      return
    }
    setActiveIndex(current => (current !== null && current < bars.length ? current : 0))
  }

  const handleKeyDown = (event: KeyboardEvent<HTMLButtonElement>) => {
    if (bars.length === 0) return
    if (event.key === 'ArrowRight') {
      event.preventDefault()
      setActiveIndex(current => Math.min(bars.length - 1, (current !== null && current < bars.length ? current : -1) + 1))
    } else if (event.key === 'ArrowLeft') {
      event.preventDefault()
      setActiveIndex(current => Math.max(0, (current !== null && current < bars.length ? current : bars.length) - 1))
    } else if (event.key === 'Home') {
      event.preventDefault()
      setActiveIndex(0)
    } else if (event.key === 'End') {
      event.preventDefault()
      setActiveIndex(bars.length - 1)
    } else if (event.key === 'Escape') {
      event.preventDefault()
      setActiveIndex(null)
    }
  }

  const handleHitClick = (event: MouseEvent<HTMLButtonElement>) => {
    pointerDownRef.current = false
    if (event.detail === 0) {
      setActiveIndex(null)
      setAsTable(true)
    }
  }

  const hoveredIndex = activeIndex !== null && activeIndex >= 0 && activeIndex < bars.length ? activeIndex : null
  const hoveredBar = hoveredIndex !== null ? bars[hoveredIndex] : null
  const hoveredBounds = hoveredBar && hoveredIndex !== null ? barLayout[hoveredIndex] : null
  const hoveredRows = hoveredBar
    ? [
        ...PHASE_COMPONENTS.flatMap(component => {
          const value = hoveredBar.parts[component.key]
          return value === undefined ? [] : [{ key: component.key, label: component.label, color: component.color, value }]
        }),
        ...(hoveredBar.noResponse === undefined
          ? []
          : [{ key: 'noResponse', label: NO_RESPONSE_COMPONENT.label, color: NO_RESPONSE_COMPONENT.color, value: hoveredBar.noResponse }]),
      ]
    : []
  const tooltipStyle: CSSProperties | undefined = hoveredBounds
    ? (() => {
        const desiredMax = 280
        const minPreferredSide = 204
        const centerX = (hoveredBounds.x0 + hoveredBounds.x1) / 2
        const preferLeft = centerX > width * 0.56
        const leftRoom = hoveredBounds.x0 - 16
        const rightRoom = width - hoveredBounds.x1 - 16
        const useLeftSide = preferLeft
          ? (leftRoom >= minPreferredSide || leftRoom >= rightRoom)
          : (rightRoom < minPreferredSide && leftRoom > rightRoom)
        const sideRoom = useLeftSide ? leftRoom : rightRoom
        if (width < 372 || sideRoom < minPreferredSide) {
          return {
            top: MARGIN.top + 4,
            maxWidth: Math.max(96, Math.min(desiredMax, round(width - 12))),
            minWidth: 0,
            ...(preferLeft ? { left: 6 } : { right: 6 }),
          }
        }
        return {
          top: MARGIN.top + 4,
          maxWidth: Math.min(desiredMax, round(sideRoom)),
          ...(useLeftSide
            ? { right: Math.max(6, round(width - hoveredBounds.x0 + 10)) }
            : { left: Math.max(6, round(hoveredBounds.x1 + 10)) }),
        }
      })()
    : undefined

  return (
    <ExportableChart definitionId="phase-time-histogram" title={TITLE} description={description} rows={bars} columns={exportColumns} allowSVG={!asTable} note={note}>
      <div className="rr-chart-toolbar">
        <SegmentedControl ariaLabel="Statistic" value={activeStat} options={options} onChange={setStat} />
        <ChartTableToggle asTable={asTable} onToggle={() => { setActiveIndex(null); setAsTable(value => !value) }} />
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
        <div ref={wrapRef} className="rr-phase-stage">
          <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg" data-testid="phase-histogram-svg">
            <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base0} y2={base0} />
            {[0, 0.5, 1].map(fraction => <text key={fraction} className="rr-chart-tick" x={MARGIN.left - 6} y={fraction === 0 ? base0 : y(yMax * fraction) + 4} textAnchor="end">{fraction === 0 ? '0' : formatMetric('p95', yMax * fraction)}</text>)}
            {ticks.map((tick, index) => <text key={index} className="rr-chart-tick" x={round(x(tick))} y={base0 + 14} textAnchor={index === 0 ? 'start' : index === ticks.length - 1 ? 'end' : 'middle'}>{timeLabel(tick, origin, timeAxis, index === 0 ? origin : ticks[index - 1])}</text>)}
            {bars.map((bar, barIndex) => {
              const { x0, barWidth } = barLayout[barIndex]
              if (barWidth <= 0) return null
              return (
                <g key={`${bar.startMs}-${barIndex}`} className="rr-phase-bar" data-intervals={bar.intervals}>
                  {segments(bar).map(segment => {
                    const yTop = round(y(segment.from + segment.value))
                    const yBottom = round(y(segment.from))
                    const segHeight = Math.max(1, round(yBottom - yTop))
                    const segY = Math.min(yTop, round(yBottom - 1))
                    return (
                      <rect key={segment.key} data-component={segment.key} x={x0} width={barWidth} y={segY} height={segHeight} fill={segment.color} />
                    )
                  })}
                </g>
              )
            })}
            {hoveredBounds && (() => {
              const hlW = Math.max(1, hoveredBounds.barWidth)
              const hlX = roundPx(Math.max(MARGIN.left, Math.min(hoveredBounds.x0, plotRight - hlW)))
              return (
                <rect
                  className="rr-phase-bar-highlight"
                  x={hlX}
                  y={MARGIN.top}
                  width={hlW}
                  height={plotHeight}
                />
              )
            })()}
            <path className="rr-phase-total-line" data-testid="phase-histogram-total" d={linePath(totalPoints)} fill="none" strokeWidth="2" />
            {isolatedPoints(totalPoints).map(([cx, cy], dotIndex) => <circle key={dotIndex} className="rr-phase-total-dot" cx={round(cx)} cy={round(cy)} r="2.5" />)}
            {hoveredBar?.total !== undefined && (
              <circle
                className="rr-phase-total-active-dot"
                cx={round(x((hoveredBar.startMs + hoveredBar.endMs) / 2))}
                cy={round(y(hoveredBar.total))}
                r="3.5"
              />
            )}
          </svg>
          <button
            type="button"
            className="rr-phase-hit"
            data-testid="phase-histogram-hit"
            style={{ left: MARGIN.left, top: MARGIN.top, width: plotWidth, height: plotHeight }}
            aria-label="Inspect response time by component over time; use Left and Right arrows to inspect intervals, or press Enter to view as table"
            aria-describedby={hoveredBar ? tooltipId : undefined}
            onPointerDown={handlePointerDown}
            onPointerMove={handlePointerMove}
            onPointerUp={handlePointerUp}
            onPointerCancel={() => { pointerDownRef.current = false; setActiveIndex(null) }}
            onPointerLeave={() => { pointerDownRef.current = false; setActiveIndex(null) }}
            onMouseLeave={() => { pointerDownRef.current = false; setActiveIndex(null) }}
            onFocus={handleFocus}
            onBlur={() => setActiveIndex(null)}
            onKeyDown={handleKeyDown}
            onClick={handleHitClick}
          />
          {hoveredBar && tooltipStyle && (
            <div
              id={tooltipId}
              className="rr-phase-tooltip"
              data-testid="phase-histogram-tooltip"
              role="tooltip"
              style={tooltipStyle}
            >
              <div className="rr-phase-tooltip-head">
                <strong>
                  {timeLabel(hoveredBar.startMs, origin, timeAxis, origin)} – {timeLabel(hoveredBar.endMs, origin, timeAxis, hoveredBar.startMs)}
                </strong>
                {hoveredBar.intervals > 1 && (
                  <span className="rr-phase-tooltip-meta">{hoveredBar.intervals.toLocaleString()} intervals</span>
                )}
              </div>
              {hoveredRows.map(row => (
                <div
                  key={row.key}
                  className="rr-phase-tooltip-row"
                  data-component={row.key}
                  style={{ '--phase-color': row.color } as CSSProperties}
                >
                  <span className="rr-phase-tooltip-series">
                    <span className="rr-phase-tooltip-swatch" style={{ background: row.color }} aria-hidden="true" />
                    <span>{row.label}</span>
                  </span>
                  <span className="rr-phase-tooltip-value">{ms(row.value)}</span>
                </div>
              ))}
              {hoveredBar.total !== undefined && (
                <div className="rr-phase-tooltip-row rr-phase-tooltip-total" data-component="total">
                  <span className="rr-phase-tooltip-series">
                    <span className="rr-phase-total-swatch" aria-hidden="true" />
                    <span>Total {activeStat === 'avg' ? 'average' : activeStat.toUpperCase()}</span>
                  </span>
                  <span className="rr-phase-tooltip-value">{ms(hoveredBar.total)}</span>
                </div>
              )}
            </div>
          )}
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
