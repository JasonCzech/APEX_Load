import { useEffect, useMemo, useRef, useState } from 'react'

import type { MetricsHistoryPoint } from '../../../types'
import { MISSING_VALUE } from '../reportPresentation'
import { isolatedPoints, linePath, round } from './chartGeometry'
import { scoreboardMargin, sparklineSeries, type ScoreboardMarginRow } from './scoreboardCellsModel'
import { SLA_MARGIN_SCALE_CAP_PCT, slaMarginBarShare, slaMarginText } from './slaMarginModel'
import './charts.css'
import './distributionCharts.css'

const BAR_WIDTH = 80
const LIMIT_X = (100 / SLA_MARGIN_SCALE_CAP_PCT) * BAR_WIDTH
const SPARK_WIDTH = 80
const SPARK_HEIGHT = 20

/** PT2.8: the row's margin as the SLA margin chart draws it, 80 px, with its "44% over" beside. */
export function MarginCell({ row }: { row: ScoreboardMarginRow }) {
  const margin = scoreboardMargin(row)
  if (!margin) return <td className="rr-score-margin-cell">{MISSING_VALUE}</td>
  const { share, broken } = slaMarginBarShare(margin.pctOfLimit)
  return (
    <td className="rr-score-margin-cell" data-margin-pct={Number.isFinite(margin.pctOfLimit) ? Math.round(margin.pctOfLimit * 10) / 10 : 'inf'}>
      <span className="rr-score-margin">
        <svg viewBox={`0 0 ${BAR_WIDTH} 10`} preserveAspectRatio="none" aria-hidden="true" focusable="false">
          <rect className="rr-chart-track" width={BAR_WIDTH} height="10" />
          <rect className={`rr-chart-kind-${margin.kind}`} width={share * BAR_WIDTH} height="10" />
          {broken && <path className="rr-sla-margin-break" d={`M${BAR_WIDTH - 8} 11 L${BAR_WIDTH - 5} -1 M${BAR_WIDTH - 5} 11 L${BAR_WIDTH - 2} -1`} vectorEffect="non-scaling-stroke" />}
          <line className="rr-chart-limit" x1={LIMIT_X} x2={LIMIT_X} y1="-2" y2="12" strokeWidth="2" vectorEffect="non-scaling-stroke" />
        </svg>
        <small>{slaMarginText(margin)}</small>
      </span>
    </td>
  )
}

/**
 * PT2.8: average response time over the run (per-transaction percentiles are
 * not archived per interval). No series is an empty cell, never a flat line.
 * A lazy cell draws only once it scrolls into view.
 */
export function SparklineCell({ history, name, lazy = false }: { history?: readonly MetricsHistoryPoint[]; name: string; lazy?: boolean }) {
  const ref = useRef<HTMLTableCellElement | null>(null)
  const [seen, setSeen] = useState(!lazy || typeof IntersectionObserver === 'undefined')
  useEffect(() => {
    if (seen || !ref.current) return undefined
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) { setSeen(true); observer.disconnect() }
    })
    observer.observe(ref.current)
    return () => observer.disconnect()
  }, [seen])
  const series = useMemo(() => seen ? sparklineSeries(history, name) : undefined, [seen, history, name])
  if (!seen || !series) {
    return <td ref={ref} className="rr-score-spark-cell" data-spark={seen ? 'none' : 'pending'}
      aria-label={seen ? 'No average response time series' : 'Average response time over the run, drawn when in view'} />
  }
  const finite = series.filter((value): value is number => value !== null)
  const lo = Math.min(...finite)
  const hi = Math.max(...finite)
  const span = hi - lo || 1
  const step = series.length > 1 ? SPARK_WIDTH / (series.length - 1) : 0
  const coordinates = series.map((value, index) => [index * step, value === null ? null : SPARK_HEIGHT - 2 - ((value - lo) / span) * (SPARK_HEIGHT - 4)] as const)
  const path = linePath(coordinates)
  // A sample with no drawn neighbour still shows, as a dot.
  const dots = isolatedPoints(coordinates)
  return (
    <td ref={ref} className="rr-score-spark-cell" data-spark={series.length}>
      <svg className="rr-score-spark" viewBox={`0 0 ${SPARK_WIDTH} ${SPARK_HEIGHT}`} role="img"
        aria-label={`Average response time over the run, ${round(lo)} to ${round(hi)} ms`}>
        <path d={path} />
        {dots.map(([cx, cy]) => <circle key={cx} cx={round(cx)} cy={round(cy)} r="1.5" fill="var(--chart-1)" />)}
      </svg>
    </td>
  )
}
