import { useId, useMemo } from 'react'

import type { TransactionEvent, TransactionResponseTimeSLAResult } from '../types'
import { formatFixed } from '../utils/numberFormat'
import { transactionSlaNotTimedCount, transactionSlaNotTimedReason } from '../utils/transactionSlaNotTimed'
import { formatTransactionSlaSourceLabel } from './testExecutionChartModel'

interface Props {
  rows: TransactionResponseTimeSLAResult[]
  title?: string
  selectedGroup?: string
  selectedTransaction?: string
  onSelect?: (row: TransactionResponseTimeSLAResult) => void
  drilldownTransactions?: TransactionEvent[]
  loadingTransactions?: boolean
}

const statusRank: Record<TransactionResponseTimeSLAResult['status'], number> = {
  fail: 0,
  not_evaluated: 1,
  not_observed: 2,
  pass: 3,
}

function statusLabel(status: TransactionResponseTimeSLAResult['status']): string {
  if (status === 'not_evaluated') return 'Not evaluated'
  if (status === 'not_observed') return 'Not observed'
  return status === 'fail' ? 'Fail' : 'Pass'
}

export default function TransactionResponseTimeSLATable({
  rows,
  title = 'Transaction SLA compliance',
  selectedGroup,
  selectedTransaction,
  onSelect,
  drilldownTransactions = [],
  loadingTransactions,
}: Props) {
  const titleId = useId()
  const orderedRows = useMemo(() => [...rows].sort((left, right) =>
    statusRank[left.status] - statusRank[right.status] ||
    right.missed_pct - left.missed_pct ||
    left.group.localeCompare(right.group) ||
    left.transaction.localeCompare(right.transaction),
  ), [rows])
  const requirementSummary = useMemo(() => {
    const pcts = Array.from(new Set(rows.map(r => (r.required_met_pct > 0 ? r.required_met_pct : 95))))
    if (pcts.length === 1) {
      const pct = pcts[0]
      return `${pct % 1 === 0 ? pct : formatFixed(pct, 2)}% required`
    }
    return 'Per-transaction pass targets'
  }, [rows])

  if (rows.length === 0) return null

  return (
    <section className="tx-section transaction-sla-compliance" aria-labelledby={titleId}>
      <div className="transaction-sla-compliance-heading">
        <div>
          <h3 className="chart-title" id={titleId}>{title}</h3>
          <p>Cumulative successful named business transactions; technical failures are shown separately and excluded from compliance.</p>
        </div>
        <span>{requirementSummary}</span>
      </div>
      <div className="tx-table-scroll" role="region" aria-label={`${title} table`} tabIndex={0}>
        <table className="tx-table">
          <thead><tr><th>Group</th><th>Transaction</th><th>Target</th><th>Must meet</th><th>Source</th><th>Eligible successes</th><th>Excluded errors</th><th>Missed</th><th>Missed %</th><th>Status</th></tr></thead>
          <tbody>
            {orderedRows.map(row => {
              const selected = selectedGroup === row.group && selectedTransaction === row.transaction
              const transactionLabel = row.transaction || 'No named transaction observed'
              const requiredPct = row.required_met_pct > 0 ? row.required_met_pct : 95
              const sourceLabel = formatTransactionSlaSourceLabel(row.threshold_source) ?? '—'
              const judged = row.status === 'pass' || row.status === 'fail'
              const notTimed = transactionSlaNotTimedCount(row)
              return (
                <tr
                  key={`${row.group}\u0000${row.transaction}`}
                  className={selected ? 'selected' : ''}
                >
                  <td>{row.group}</td>
                  <td className="tx-name">
                    {onSelect && row.transaction ? (
                      <button
                        type="button"
                        className="transaction-sla-select"
                        aria-label={`Show archived samples for ${row.transaction} in ${row.group}`}
                        aria-pressed={selected}
                        onClick={() => onSelect(row)}
                      >
                        {transactionLabel}
                      </button>
                    ) : transactionLabel}
                  </td>
                  <td>{row.threshold_ms.toLocaleString()} ms</td>
                  <td>{requiredPct % 1 === 0 ? requiredPct : formatFixed(requiredPct, 2)}%</td>
                  <td>{sourceLabel}</td>
                  <td>{row.eligible_success_count.toLocaleString()}</td>
                  <td>{row.excluded_error_count.toLocaleString()}</td>
                  <td>{!judged ? '—' : row.missed_count.toLocaleString()}</td>
                  <td>{!judged ? '—' : `${formatFixed(row.missed_pct, 2)}%`}</td>
                  <td><span className={`transaction-sla-status transaction-sla-status-${row.status}`}><span className="sr-only">SLA status: </span>{statusLabel(row.status)}</span>{notTimed > 0 && <small className="analysis-id">{transactionSlaNotTimedReason(notTimed)}</small>}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      {(selectedGroup || selectedTransaction) && (
        <div className="run-report-drilldown">
          <h3>{selectedGroup} / {selectedTransaction || 'No named transaction observed'}</h3>
          {loadingTransactions ? (
            <p role="status">Loading drill-down…</p>
          ) : selectedTransaction && drilldownTransactions.length > 0 ? (
            <ul>
              {drilldownTransactions.slice(0, 5).map((event, index) => (
                <li key={`${event.timestamp}-${event.duration_ms}-${index}`}>
                  <span>{new Date(event.timestamp).toLocaleTimeString()}</span>
                  <strong>{event.duration_ms.toLocaleString()} ms</strong>
                  <em>{event.success ? 'ok' : event.error_message || 'error'}</em>
                </li>
              ))}
            </ul>
          ) : (
            <p>No matching archived samples are available.</p>
          )}
        </div>
      )}
    </section>
  )
}
