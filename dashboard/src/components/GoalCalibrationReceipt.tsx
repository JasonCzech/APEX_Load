import { useId } from 'react'
import type { GoalConfig } from '../types/goals'
import './GoalCalibrationReceipt.css'
import { goalCalibrationEnabled, goalCalibrationTable, type GoalCalibrationTableContext } from './goalCalibrationModel'

interface Props {
  goalConfig?: GoalConfig
  /** Where the receipts are shown: a run's report (default) or the scenario editor. */
  context?: GoalCalibrationTableContext
  /** Only these groups' receipts (the editor's current groups); all when unset. */
  groupNames?: readonly string[]
  /** Groups whose receipt no longer matches the goal being edited, with the reason to show. */
  outOfDate?: ReadonlyMap<string, string>
}

function introduction(context: GoalCalibrationTableContext, enabled: boolean): string {
  if (context === 'worksheet') {
    return enabled
      ? 'What each group’s probe measured. Runs reuse these receipts until a group’s script, target or VUser limit changes.'
      : 'Calibration is off, so these stored receipts are not used. Turn calibration on to use them.'
  }
  return enabled
    ? 'Each group’s script ran briefly at a small, capped fraction of its peak target, before load started or earlier in the scenario editor. The cycle is the iteration interval pacing holds each VUser to; VUser figures include the controller’s warm reserve.'
    : 'Calibration was off for this run. These receipts were stored with the scenario: no calibrated pacing or starting VUsers were applied.'
}

/**
 * Goal calibration receipts: what the probe measured for each group, and the
 * cycle and VUsers it derived, one column per group. Nothing renders when
 * there are no receipts.
 */
export default function GoalCalibrationReceipt({ goalConfig, context = 'run', groupNames, outOfDate }: Props) {
  const titleId = useId()
  const table = goalCalibrationTable(goalConfig, context, groupNames, outOfDate)
  if (table.columns.length === 0) return null
  const enabled = goalCalibrationEnabled(goalConfig)
  const title = context === 'worksheet' ? 'Calibration results' : 'Goal calibration'
  const Heading = context === 'worksheet' ? 'h6' : 'h3'
  return (
    <section className={`goal-calibration-receipt goal-calibration-receipt-${context}`} aria-labelledby={titleId} data-calibration-used={enabled ? 'true' : 'false'}>
      <Heading id={titleId}>{title}{!enabled && <span className="goal-calibration-receipt-off"> · stored, not used</span>}</Heading>
      <p className="run-report-muted">{introduction(context, enabled)}</p>
      <div className="run-report-table-wrap">
        <table className="run-report-table goal-calibration-receipt-table" data-table-pagination="off" aria-labelledby={titleId}>
          <thead>
            <tr>
              <th scope="col">Measure</th>
              {table.columns.map(column => (
                <th key={column.group} scope="col" data-out-of-date={column.outOfDate ? 'true' : undefined}>
                  {column.group}
                  {column.status === 'deferred' && <span className="run-report-muted"> · not calibrated</span>}
                  {column.outOfDate && <span className="goal-calibration-receipt-stale"> · out of date</span>}
                  {column.outOfDate && <small className="goal-calibration-receipt-note">{column.outOfDate}</small>}
                  {column.measuredBy && <small className="goal-calibration-receipt-note">{column.measuredBy}</small>}
                  {column.notes.map(note => <small key={note} className="goal-calibration-receipt-note">{note}</small>)}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {table.rows.map(row => (
              <tr key={row.label}>
                <th scope="row">{row.label}</th>
                {row.cells.map((cell, index) => <td key={table.columns[index].group}>{cell}</td>)}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}
