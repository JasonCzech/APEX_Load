import { useMemo, useState } from 'react'

import type { RunArchiveNetworkPhaseSummary } from '../../../types'
import type { RunArchiveTimeAnatomy } from '../../../types/timeAnatomy'
import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import { formatAnatomyMs } from '../timeAnatomyModel'
import type { TransactionCollapse } from '../transactionCollapseModel'
import ChartTableToggle from './ChartTableToggle'
import {
  ANATOMY_SEGMENT_COLORS,
  ANATOMY_SEGMENT_LABELS,
  ANATOMY_SEGMENT_ORDER,
  anatomyStackRows,
  anatomyTruncationCaption,
  networkPhasesFallbackBar,
  type AnatomyStackBar,
  type AnatomyStackRow,
} from './anatomyStackModel'
import './charts.css'

interface Props {
  timeAnatomy: RunArchiveTimeAnatomy | null | undefined
  /** The fallback when there is no anatomy: one bar from network_phases.overall. */
  networkPhases?: RunArchiveNetworkPhaseSummary | null
  collapsed?: TransactionCollapse | null
  /** The transaction the detail cards below show. */
  selected?: string
  onSelect?: (name: string) => void
}

type Mode = 'average' | 'tail'

const TITLE = 'Where the time goes, per transaction'
const FALLBACK_NAME = 'All requests, to the first byte'

type ExportRow = { name: string; band: string } & AnatomyStackBar

const COLUMNS: ChartExportColumn<ExportRow>[] = [
  { key: 'name', label: 'Transaction', value: row => row.name },
  { key: 'band', label: 'Band', value: row => row.band },
  { key: 'total_ms', label: 'Total (ms)', value: row => row.totalMs },
  ...ANATOMY_SEGMENT_ORDER.map(phase => ({ key: `${phase}_ms`, label: `${ANATOMY_SEGMENT_LABELS[phase]} (ms)`, value: (row: ExportRow) => row.segments.find(segment => segment.phase === phase)?.ms ?? 0 })),
  { key: 'overlap_ms', label: 'Overlap, not stacked (ms)', value: row => row.overlapMs },
]

/** The longest bar takes 70% of the row, leaving room for its total; the rest are to scale. */
const LONGEST_BAR_PCT = 70

function stackBarWidthPct(totalMs: number, maxMs: number): number {
  if (!(maxMs > 0) || !(totalMs > 0)) return 0
  return Math.round(Math.max(0.5, (totalMs / maxMs) * LONGEST_BAR_PCT) * 100) / 100
}

function StackBar({ bar, maxMs, label }: { bar: AnatomyStackBar; maxMs: number; label?: string }) {
  let offset = 0
  return (
    <span className="rr-stack-bar-line">
      {label && <span className="rr-stack-band">{label}</span>}
      <svg className="rr-stack-bar" viewBox="0 0 100 10" preserveAspectRatio="none" aria-hidden="true" focusable="false"
        style={{ width: `${stackBarWidthPct(bar.totalMs, maxMs)}%` }}>
        {bar.segments.map(segment => {
          const x = offset
          offset += segment.pct
          return <rect key={segment.phase} data-phase={segment.phase} x={x} width={segment.pct} height="10" fill={ANATOMY_SEGMENT_COLORS[segment.phase]} />
        })}
      </svg>
      <span className="rr-stack-total">{formatAnatomyMs(bar.totalMs)}</span>
      {bar.overlapMs > 0 && <span className="rr-stack-overlap"><span className="rr-stack-hatch" aria-hidden="true" /> {formatAnatomyMs(bar.overlapMs)} in parallel, not stacked</span>}
    </span>
  )
}

/**
 * PT2.9: one stacked bar per script transaction — DNS, connect, TLS, server,
 * download, time outside requests and request time that was not split —
 * longest first. "Tail vs median" sets the slowest 5% beside the median band.
 * Selecting a bar picks the transaction for the detail cards.
 */
export default function TimeAnatomyStack({ timeAnatomy, networkPhases, collapsed, selected, onSelect }: Props) {
  const rows = useMemo(() => anatomyStackRows(timeAnatomy, collapsed), [timeAnatomy, collapsed])
  const fallback = useMemo(() => rows.length ? null : networkPhasesFallbackBar(networkPhases?.overall), [rows, networkPhases])
  const [mode, setMode] = useState<Mode>('average')
  const [asTable, setAsTable] = useState(false)
  if (rows.length === 0 && !fallback) return null

  const hasTail = rows.some(row => row.tail)
  const tailMode = mode === 'tail' && hasTail
  const caption = anatomyTruncationCaption(timeAnatomy)
  const maxMs = Math.max(0, ...rows.flatMap(row => tailMode && row.tail ? [row.tail.median.totalMs, row.tail.tail.totalMs] : [row.totalMs]), fallback?.totalMs ?? 0)
  const exportRows: ExportRow[] = fallback
    ? [{ name: FALLBACK_NAME, band: 'average', ...fallback }]
    : rows.flatMap(row => tailMode && row.tail
      ? [{ name: row.name, band: 'median', ...row.tail.median }, { name: row.name, band: 'tail', ...row.tail.tail }]
      : [{ ...row, band: 'average' }])
  const present = ANATOMY_SEGMENT_ORDER.filter(phase => exportRows.some(row => row.segments.some(segment => segment.phase === phase)))

  const bars = (row: AnatomyStackRow) => tailMode
    ? row.tail
      ? <><StackBar bar={row.tail.median} maxMs={maxMs} label="Median" /><StackBar bar={row.tail.tail} maxMs={maxMs} label="Tail" /></>
      : <span className="rr-chart-muted">No tail split for this transaction.</span>
    : <StackBar bar={row} maxMs={maxMs} />

  return (
    <ExportableChart definitionId="time-anatomy-stack" title={TITLE} rows={exportRows} columns={COLUMNS} allowSVG={false}
      description={fallback
        ? 'No per-transaction anatomy was recorded: one bar of every request\'s average time to the first byte, split into DNS, connect, TLS and server.'
        : `${TITLE}: ${rows.length.toLocaleString()} transaction${rows.length === 1 ? '' : 's'}, ${tailMode ? 'the slowest 5% beside the median' : 'average time'} split into phases, longest first.`}
      note={caption ?? undefined}>
      <div className="rr-chart-toolbar">
        {hasTail && !fallback && <span className="rr-chart-switch" role="group" aria-label="Bars show">
          <button type="button" className="btn btn-ghost btn-sm" aria-pressed={!tailMode} onClick={() => setMode('average')}>Average</button>
          <button type="button" className="btn btn-ghost btn-sm" aria-pressed={tailMode} onClick={() => setMode('tail')}>Tail vs median</button>
        </span>}
        <ChartTableToggle asTable={asTable} onToggle={() => setAsTable(value => !value)} />
      </div>
      <ul className="rr-chart-legend" aria-label="Segments">
        {present.map(phase => <li key={phase}><span className="rr-chart-swatch" style={{ background: ANATOMY_SEGMENT_COLORS[phase] }} aria-hidden="true" />{ANATOMY_SEGMENT_LABELS[phase]}</li>)}
      </ul>
      {asTable
        ? <div className="table-viewport-wrap"><table className="tx-table" data-table-pagination="off">
          <caption className="sr-only">{TITLE}</caption>
          <thead><tr><th scope="col">Transaction</th>{tailMode && <th scope="col">Band</th>}<th scope="col">Total</th>
            {present.map(phase => <th key={phase} scope="col">{ANATOMY_SEGMENT_LABELS[phase]}</th>)}<th scope="col">In parallel</th></tr></thead>
          <tbody>{exportRows.map(row => <tr key={`${row.name}-${row.band}`}>
            <th scope="row">{row.name}</th>{tailMode && <td>{row.band === 'tail' ? 'Tail' : 'Median'}</td>}<td>{formatAnatomyMs(row.totalMs)}</td>
            {present.map(phase => <td key={phase}>{formatAnatomyMs(row.segments.find(segment => segment.phase === phase)?.ms ?? 0)}</td>)}
            <td>{row.overlapMs > 0 ? formatAnatomyMs(row.overlapMs) : '—'}</td>
          </tr>)}</tbody>
        </table></div>
        : fallback
          ? <div className="rr-stack-row"><span className="rr-stack-name">{FALLBACK_NAME}</span><StackBar bar={fallback} maxMs={maxMs} /></div>
          : <ul className="rr-stack-list">
            {rows.map(row => <li key={row.name} data-sla={row.slaStatus}>
              {onSelect
                ? <button type="button" className="rr-stack-row rr-stack-row-button" aria-pressed={selected === row.name} onClick={() => onSelect(row.name)}>
                  <span className="rr-stack-name">{row.name}{row.slaStatus === 'fail' && <small className="rr-chart-kind-text-fail"> · SLA failed</small>}</span>
                  {bars(row)}
                </button>
                : <div className="rr-stack-row">
                  <span className="rr-stack-name">{row.name}{row.slaStatus === 'fail' && <small className="rr-chart-kind-text-fail"> · SLA failed</small>}</span>
                  {bars(row)}
                </div>}
            </li>)}
          </ul>}
    </ExportableChart>
  )
}
