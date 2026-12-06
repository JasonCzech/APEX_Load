import { useMemo, useState } from 'react'

import type { RunArchiveSOAPPayloadTimelineBucket } from '../../../types'
import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import { formatElapsed } from '../metricVocabulary'
import ChartTableToggle from './ChartTableToggle'
import { isolatedPoints, linePath, niceCeil, round, useChartWidth } from './chartGeometry'
import { constantPayloadSentence, formatKb, payloadSummary, type PayloadPoint } from './connectionPayloadModel'
import './charts.css'

interface Props {
  /** report.soap_payload_timeline: the only payload sizes the archive aggregates. */
  timeline: readonly RunArchiveSOAPPayloadTimelineBucket[] | null | undefined
  /** Epoch milliseconds of the run start; the first bucket when omitted. */
  runStartMs?: number
}

const TITLE = 'Message size'
const HEIGHT = 160
const MARGIN = { left: 60, right: 16, top: 10, bottom: 20 }
const SERIES = [
  { key: 'request', label: 'Request', className: 'rr-payload-request' },
  { key: 'response', label: 'Response', className: 'rr-payload-response' },
  { key: 'overhead', label: 'Envelope overhead', className: 'rr-payload-overhead', dash: '5 3' },
] as const satisfies ReadonlyArray<{ key: 'request' | 'response' | 'overhead'; label: string; className: string; dash?: string }>

/**
 * PT2.11: SOAP request and response size over the run, with the envelope
 * overhead; a payload that never changed is one sentence. Runs without the
 * SOAP payload timeline have no card.
 */
export default function PayloadCard({ timeline, runStartMs }: Props) {
  const summary = useMemo(() => payloadSummary(timeline), [timeline])
  const [wrapRef, width] = useChartWidth()
  const [asTable, setAsTable] = useState(false)
  const { points } = summary
  if (points.length === 0) return null

  if (summary.constant) {
    return <section className="rr-chart-card" aria-label={TITLE}>
      <h3 className="rr-chart-title">{TITLE}</h3>
      <p className="rr-payload-constant">{constantPayloadSentence(summary)}</p>
    </section>
  }

  const t0 = points[0].t
  const t1 = points[points.length - 1].t
  const origin = typeof runStartMs === 'number' && Number.isFinite(runStartMs) ? runStartMs : t0
  const span = t1 > t0 ? t1 - t0 : 1
  const plotWidth = Math.max(1, width - MARGIN.left - MARGIN.right)
  const plotHeight = HEIGHT - MARGIN.top - MARGIN.bottom
  const base = MARGIN.top + plotHeight
  const series = SERIES.filter(item => points.some(point => point[item.key] !== null))
  const max = niceCeil(Math.max(0, ...points.flatMap(point => series.map(item => point[item.key] ?? 0))))
  const x = (t: number) => MARGIN.left + ((t - t0) / span) * plotWidth
  const y = (value: number) => MARGIN.top + (1 - value / max) * plotHeight
  const columns: ChartExportColumn<PayloadPoint>[] = [
    { key: 'elapsed', label: 'Elapsed', value: point => formatElapsed(point.t - origin) },
    { key: 'timestamp', label: 'Timestamp (UTC)', value: point => new Date(point.t).toISOString() },
    ...series.map(item => ({ key: `${item.key}_kb`, label: `${item.label} (KB)`, value: (point: PayloadPoint) => point[item.key] })),
  ]
  const description = `${TITLE} over the run: average ${series.map(item => item.label.toLowerCase()).join(', ')} size in KB. Request ${formatKb(summary.requestKb)}, response ${formatKb(summary.responseKb)} on average.`

  return (
    <ExportableChart definitionId="payload-size" title={TITLE} description={description} rows={points} columns={columns} allowSVG={!asTable}>
      <ChartTableToggle asTable={asTable} onToggle={() => setAsTable(value => !value)} />
      {asTable
        ? <div className="table-viewport-wrap"><table className="tx-table" data-table-pagination="off">
          <caption className="sr-only">{TITLE} over the run</caption>
          <thead><tr><th scope="col">Elapsed</th>{series.map(item => <th key={item.key} scope="col">{item.label}</th>)}</tr></thead>
          <tbody>{points.map(point => <tr key={point.t}>
            <th scope="row">{formatElapsed(point.t - origin)}</th>{series.map(item => <td key={item.key}>{formatKb(point[item.key])}</td>)}
          </tr>)}</tbody>
        </table></div>
        : <div ref={wrapRef}>
          <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
            {series.map(item => {
              const coordinates = points.map(point => [x(point.t), point[item.key] === null ? null : y(point[item.key]!)] as const)
              return <g key={item.key}>
                <path className={`rr-payload-line ${item.className}`} d={linePath(coordinates)} fill="none" strokeWidth="2" strokeDasharray={'dash' in item ? item.dash : undefined} />
                {/* A value between two gaps has no line to sit on. */}
                {isolatedPoints(coordinates).map(([cx, cy]) => <circle key={cx} className={`rr-payload-dot ${item.className}`} cx={round(cx)} cy={round(cy)} r="2.5" />)}
              </g>
            })}
            <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
            <text className="rr-chart-tick" x={MARGIN.left - 6} y={MARGIN.top + 8} textAnchor="end">{formatKb(max)}</text>
            <text className="rr-chart-tick" x={MARGIN.left - 6} y={base} textAnchor="end">0</text>
            <text className="rr-chart-tick" x={MARGIN.left} y={HEIGHT - 4}>{formatElapsed(t0 - origin)}</text>
            <text className="rr-chart-tick" x={round(MARGIN.left + plotWidth)} y={HEIGHT - 4} textAnchor="end">{formatElapsed(t1 - origin)}</text>
          </svg>
          <ul className="rr-chart-legend" aria-hidden="true">
            {series.map(item => <li key={item.key}><span className={`rr-chart-swatch ${item.className}`} />{item.label}</li>)}
          </ul>
        </div>}
    </ExportableChart>
  )
}
