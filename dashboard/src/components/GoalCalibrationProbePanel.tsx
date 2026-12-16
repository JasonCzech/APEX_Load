import { useCallback, useId, useRef, useState } from 'react'

import { useModalDialog } from '../hooks/useModalDialog'
import type { GoalCalibrationProbeRequest, GoalCalibrationProbeResponse, GoalGroupCalibration } from '../types/goals'
import { goalCalibrationProbeShares } from './goalCalibrationModel'
import DialogLayer from './ux/DialogLayer'
import './GoalCalibrationProbePanel.css'

export interface GoalCalibrationProbeGroup {
  name: string
  scriptId: string
  peakTps: number
}

interface Props {
  groups: GoalCalibrationProbeGroup[]
  /** The run's VUser limit, split across groups by peak target (unset: none). */
  maxVUsers?: number
  calibrate: (scriptId: string, payload: GoalCalibrationProbeRequest) => Promise<GoalCalibrationProbeResponse>
  /** Receives each group's receipt as it is measured. */
  onReceipt: (group: string, receipt: GoalGroupCalibration) => void
}

interface PlannedGroup {
  group: GoalCalibrationProbeGroup
  maxVUsers?: number
  plan: GoalCalibrationProbeResponse
}

type PanelState =
  | { kind: 'idle' }
  | { kind: 'planning' }
  | { kind: 'confirm'; planned: PlannedGroup[] }
  | { kind: 'running'; planned: PlannedGroup[]; index: number }
  | { kind: 'done'; summary: string }
  | { kind: 'error'; message: string }

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

/**
 * Probes the worksheet's scripts now, from the editor, so their receipts are
 * stored with the scenario and its runs start without probing again. A dry
 * run first lists the hosts each probe would send traffic to; nothing is sent
 * until the author confirms them.
 */
export default function GoalCalibrationProbePanel({ groups, maxVUsers, calibrate, onReceipt }: Props) {
  const [state, setState] = useState<PanelState>({ kind: 'idle' })
  const probeable = groups.filter(group => group.scriptId.trim() && group.peakTps > 0)

  const plan = useCallback(async () => {
    setState({ kind: 'planning' })
    const shares = goalCalibrationProbeShares(probeable.map(group => group.peakTps), maxVUsers)
    try {
      const planned: PlannedGroup[] = []
      for (const [index, group] of probeable.entries()) {
        const maxShare = shares[index]
        const response = await calibrate(group.scriptId, { group: group.name, peak_tps: group.peakTps, max_vusers: maxShare, dry_run: true })
        planned.push({ group, maxVUsers: maxShare, plan: response })
      }
      setState({ kind: 'confirm', planned })
    } catch (error) {
      setState({ kind: 'error', message: `Could not plan calibration: ${errorMessage(error)}` })
    }
  }, [calibrate, maxVUsers, probeable])

  const run = useCallback(async (planned: PlannedGroup[]) => {
    let calibrated = 0
    const skipped: string[] = []
    for (const [index, entry] of planned.entries()) {
      if (entry.plan.deferred_reason) {
        skipped.push(entry.group.name)
        continue
      }
      setState({ kind: 'running', planned, index })
      try {
        const response = await calibrate(entry.group.scriptId, { group: entry.group.name, peak_tps: entry.group.peakTps, max_vusers: entry.maxVUsers, expected_content_revision: entry.plan.content_revision ?? '', expected_target_hosts: entry.plan.target_hosts })
        if (response.receipt) {
          onReceipt(entry.group.name, response.receipt)
          if (response.receipt.deferred) skipped.push(entry.group.name)
          else calibrated += 1
        }
      } catch (error) {
        setState({ kind: 'error', message: `Calibrating ${entry.group.name} failed: ${errorMessage(error)}` })
        return
      }
    }
    const parts = [`Calibrated ${calibrated} group${calibrated === 1 ? '' : 's'}.`]
    if (skipped.length > 0) parts.push(`Not probed here: ${skipped.join(', ')}; ${skipped.length === 1 ? 'it is' : 'they are'} calibrated when the run starts, if calibration is on.`)
    setState({ kind: 'done', summary: parts.join(' ') })
  }, [calibrate, onReceipt])

  const busy = state.kind === 'planning' || state.kind === 'running'
  return (
    <div className="goal-calibration-probe-panel">
      <div className="goal-calibration-probe-row">
        <button type="button" className="btn btn-secondary" disabled={busy || probeable.length === 0} onClick={() => void plan()}>
          {state.kind === 'planning' ? 'Planning calibration…' : 'Auto-calibrate scripts now'}
        </button>
        <small>
          {probeable.length === 0
            ? 'Choose a script and a target for a group to calibrate it.'
            : 'Measures each script now (about 10 seconds a group) and stores the receipts with the scenario.'}
        </small>
      </div>
      <div aria-live="polite" className="goal-calibration-probe-status">
        {state.kind === 'running' && `Calibrating ${state.planned[state.index].group.name} (${state.index + 1} of ${state.planned.length})…`}
        {state.kind === 'done' && state.summary}
      </div>
      {state.kind === 'error' && <div className="settings-error-inline" role="alert">{state.message}</div>}
      {state.kind === 'confirm' && (
        <GoalCalibrationProbeConfirm
          planned={state.planned}
          onCancel={() => setState({ kind: 'idle' })}
          onConfirm={() => void run(state.planned)}
        />
      )}
    </div>
  )
}

function GoalCalibrationProbeConfirm({ planned, onConfirm, onCancel }: { planned: PlannedGroup[]; onConfirm: () => void; onCancel: () => void }) {
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const cancelRef = useRef<HTMLButtonElement | null>(null)
  const titleId = useId()
  const descriptionId = useId()
  useModalDialog({ dialogRef, initialFocusRef: cancelRef, onClose: onCancel })
  const probing = planned.filter(entry => !entry.plan.deferred_reason)
  const hosts = [...new Set(probing.flatMap(entry => entry.plan.target_hosts))].sort()
  const incomplete = probing.some(entry => entry.plan.hosts_incomplete)
  const seconds = probing.reduce((sum, entry) => sum + (entry.plan.steps ?? []).reduce((total, step) => total + step.seconds, 0), 0)
  return (
    <DialogLayer><div className="modal-overlay" role="presentation" onPointerDown={event => { if (event.target === event.currentTarget) onCancel() }}>
      <div ref={dialogRef} className="modal goal-calibration-probe-modal" role="dialog" aria-modal="true" aria-labelledby={titleId} aria-describedby={descriptionId}>
        <div className="modal-header">
          <div>
            <h3 id={titleId}>Send calibration traffic?</h3>
            <p id={descriptionId} className="page-subtitle">
              {probing.length > 0
                ? `This sends real, rate-capped requests from the controller for about ${seconds} seconds, one group at a time.`
                : 'None of these groups can be probed from the editor.'}
            </p>
          </div>
        </div>
        {probing.length > 0 && (
          <div className="goal-calibration-probe-hosts">
            <strong>Target host{hosts.length === 1 ? '' : 's'}</strong>
            {hosts.length > 0 ? <ul>{hosts.map(host => <li key={host} className="cell-mono">{host}</li>)}</ul> : <p>No host could be determined ahead of time.</p>}
            {incomplete && <p>Some targets are only known while the script runs, so other hosts may also be contacted.</p>}
          </div>
        )}
        <table className="goal-calibration-probe-plan">
          <thead><tr><th scope="col">Group</th><th scope="col">Probe</th></tr></thead>
          <tbody>
            {planned.map(entry => (
              <tr key={entry.group.name}>
                <th scope="row">{entry.group.name}</th>
                <td>{entry.plan.deferred_reason
                  ? `Not probed: ${entry.plan.deferred_reason}`
                  : (entry.plan.steps ?? []).map(step => `${step.tps.toFixed(1)} TPS for ${step.seconds} s`).join(', then ')}</td>
              </tr>
            ))}
          </tbody>
        </table>
        <div className="modal-actions">
          <button ref={cancelRef} type="button" className="btn btn-secondary" onClick={onCancel}>Cancel</button>
          {probing.length > 0 && <button type="button" className="btn btn-primary" onClick={onConfirm}>Send traffic and calibrate</button>}
        </div>
      </div>
    </div></DialogLayer>
  )
}
