import type { GoalConfig } from '../types/goals'
import './GoalCalibrationReceipt.css'
import { goalCalibrationRows } from './goalCalibrationModel'

/**
 * A goal run's calibration receipts: what the pre-run probe measured for
 * each group, and the cycle and VUsers it derived. Nothing renders for a run
 * that was not calibrated.
 */
export default function GoalCalibrationReceipt({ goalConfig }: { goalConfig?: GoalConfig }) {
  const rows = goalCalibrationRows(goalConfig)
  if (rows.length === 0) return null
  return (
    <section className="goal-calibration-receipt" aria-labelledby="goal-calibration-receipt-title">
      <h3 id="goal-calibration-receipt-title">Goal calibration</h3>
      <p className="run-report-muted">Before load started, each group&apos;s script ran briefly at a small, capped fraction of its peak target. The cycle is the iteration interval its pacing holds each VUser to; peak VUsers include the controller&apos;s warm reserve.</p>
      <div className="run-report-table-wrap">
        <table className="run-report-table" data-table-pagination="off">
          <thead>
            <tr>
              <th scope="col">Group</th>
              <th scope="col">Transactions / iteration</th>
              <th scope="col">Unloaded iteration</th>
              <th scope="col">Projected at peak</th>
              <th scope="col">Cycle</th>
              <th scope="col">Peak VUsers</th>
              <th scope="col">Pacing</th>
            </tr>
          </thead>
          <tbody>
            {rows.map(row => (
              <tr key={row.group}>
                <th scope="row">
                  {row.group}
                  {row.status === 'deferred' && <span className="run-report-muted"> · not calibrated</span>}
                  {row.note && <small className="goal-calibration-receipt-note">{row.note}</small>}
                </th>
                <td>{row.transactionsPerIteration}</td>
                <td>{row.unloadedIteration}</td>
                <td>{row.projectedPeakIteration}</td>
                <td>{row.cycle}</td>
                <td>{row.peakVUsers}</td>
                <td>{row.pacing}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}
