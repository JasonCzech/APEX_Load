import { useMemo, useState } from 'react'

import type { RunArchiveReport } from '../../../types'
import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import type { TransactionCollapse } from '../transactionCollapseModel'
import ChartTableToggle from './ChartTableToggle'
import { SLA_MARGIN_ROW_CAP, SLA_MARGIN_SCALE_CAP_PCT, slaMarginBarShare, slaMarginRows, slaMarginText, transactionsWithoutSla, type SlaMarginRow } from './slaMarginModel'
import './charts.css'

interface Props {
  report: RunArchiveReport | null | undefined
  /** The page's transaction collapse; without it every SLA row is a transaction. */
  collapsed?: TransactionCollapse | null
  /** Rows shown before "Show all" (12). */
  cap?: number
}

const TITLE = 'SLA margin'
const BAR_WIDTH = 200
const LIMIT_X = (100 / SLA_MARGIN_SCALE_CAP_PCT) * BAR_WIDTH

const COLUMNS: ChartExportColumn<SlaMarginRow>[] = [
  { key: 'name', label: 'Name', value: row => row.name },
  { key: 'criterion', label: 'Criterion', value: row => row.criterionLabel },
  { key: 'measured', label: 'Measured', value: row => row.measured },
  { key: 'limit', label: 'Limit', value: row => row.limit },
  { key: 'unit', label: 'Unit', value: row => row.unit },
  { key: 'pct_of_limit', label: 'Percent of limit', value: row => row.pctOfLimit },
  { key: 'status', label: 'Status', value: row => row.statusLabel },
]

/**
 * PT2.3: each SLA criterion's measured value as a percentage of its limit,
 * worst first, with the limit as a fixed marker at 100%. The scale stops at
 * 200%; a longer bar carries a break mark.
 */
export default function SlaMarginChart({ report, collapsed, cap = SLA_MARGIN_ROW_CAP }: Props) {
  const rows = useMemo(() => slaMarginRows(report, collapsed), [report, collapsed])
  const noSla = useMemo(() => transactionsWithoutSla(report, collapsed, rows), [report, collapsed, rows])
  const [showAll, setShowAll] = useState(false)
  const [asTable, setAsTable] = useState(false)

  if (rows.length === 0) {
    return <section className="rr-chart-card" aria-label={TITLE}>
      <h3 className="rr-chart-title">{TITLE}</h3>
      <p className="rr-chart-empty">No acceptance criteria were configured.</p>
    </section>
  }

  const shown = showAll ? rows : rows.slice(0, cap)
  return (
    <ExportableChart definitionId="sla-margin" title={TITLE} allowSVG={false} rows={rows} columns={COLUMNS}
      description="Each SLA criterion's measured value as a percentage of its limit, worst first. The limit is at 100%.">
      <ChartTableToggle asTable={asTable} onToggle={() => setAsTable(value => !value)} />
      {asTable
        ? <div className="table-viewport-wrap"><table className="tx-table" data-table-pagination="off">
          <caption className="sr-only">{TITLE}, worst first</caption>
          <thead><tr><th scope="col">Name</th><th scope="col">Criterion</th><th scope="col">Measured</th><th scope="col">Limit</th><th scope="col">Margin</th><th scope="col">Status</th></tr></thead>
          <tbody>{shown.map(row => <tr key={row.key} data-kind={row.kind}>
            <th scope="row">{row.name}</th><td>{row.criterionLabel}</td><td>{row.measuredText}</td><td>{row.limitText}</td>
            <td>{slaMarginText(row)}</td><td>{row.statusLabel}</td>
          </tr>)}</tbody>
        </table></div>
        : <ul className="rr-sla-margin-list" aria-label={`${TITLE}, worst first`}>
          {shown.map(row => {
            const { share, broken } = slaMarginBarShare(row.pctOfLimit)
            const width = share * BAR_WIDTH
            return <li key={row.key} className="rr-sla-margin-row" data-kind={row.kind}>
              <span className="rr-sla-margin-label"><strong>{row.name}</strong> <small>{row.criterionLabel}</small></span>
              <svg className="rr-sla-margin-bar" viewBox={`0 0 ${BAR_WIDTH} 12`} preserveAspectRatio="none" aria-hidden="true" focusable="false">
                <rect className="rr-chart-track" width={BAR_WIDTH} height="12" />
                <rect className={`rr-chart-kind-${row.kind}`} width={width} height="12" />
                {broken && <path className="rr-sla-margin-break" d={`M${BAR_WIDTH - 9} 13 L${BAR_WIDTH - 5} -1 M${BAR_WIDTH - 5} 13 L${BAR_WIDTH - 1} -1`} vectorEffect="non-scaling-stroke" />}
                <line className="rr-chart-limit" x1={LIMIT_X} x2={LIMIT_X} y1="-2" y2="14" vectorEffect="non-scaling-stroke" />
              </svg>
              <span className="rr-sla-margin-value">
                {row.measuredText} <span className="rr-chart-muted">/ {row.limitText}</span> · <strong>{slaMarginText(row)}</strong>
                <span className="sr-only"> · {row.statusLabel}</span>
              </span>
            </li>
          })}
        </ul>}
      {rows.length > cap && <button type="button" className="btn btn-ghost btn-sm" aria-expanded={showAll} onClick={() => setShowAll(value => !value)}>
        {showAll ? `Show the worst ${cap}` : `Show all ${rows.length.toLocaleString()}`}
      </button>}
      {noSla.length > 0 && <p className="rr-sla-margin-nosla"><strong>No SLA:</strong> {noSla.join(', ')}</p>}
    </ExportableChart>
  )
}
