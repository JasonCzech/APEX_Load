import { useCallback, useEffect, useId, useRef, useState } from 'react'

import { useModalDialog } from '../hooks/useModalDialog'
import type { GoalCalibrationProbeRequest, GoalCalibrationProbeResponse, GoalGroupCalibration } from '../types/goals'
import { goalCalibrationProbeErrorMessage, goalCalibrationProbeShares } from './goalCalibrationModel'
import DialogLayer from './ux/DialogLayer'
import './GoalCalibrationProbePanel.css'

export interface GoalCalibrationProbeGroup {
  name: string
  scriptId: string
  peakTps: number
}

export type GoalCalibrationProbeCall = (
  scriptId: string,
  payload: GoalCalibrationProbeRequest,
  options?: { signal?: AbortSignal },
) => Promise<GoalCalibrationProbeResponse>

interface Props {
  groups: GoalCalibrationProbeGroup[]
  /** The run's VUser limit, split across groups by peak target (unset: none). */
  maxVUsers?: number
  /** The scenario's calibration headroom, sent so editor receipts fit the run's cycle (unset: the default). */
  headroomPct?: number
  calibrate: GoalCalibrationProbeCall
  /**
   * The form the probe is for. A probe started for one identity is
   * cancelled when it changes, and its receipts are never delivered.
   */
  identity: string
  /** Called when the author asks for a probe: the act that turns calibration on. */
  onStart?: () => void
  /** Receives each group's receipt as it is measured, with the identity the probe started for. */
  onReceipt: (group: string, receipt: GoalGroupCalibration, identity: string) => void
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

// One probe run at a time from this browser tab: a panel that remounts
// (or a second worksheet) waits until an earlier run's requests settle.
let probeRunInFlight = false

/**
 * Probes the worksheet's scripts now, from the editor, so their receipts are
 * stored with the scenario and its runs start without probing again. A dry
 * run first lists the hosts each probe would send traffic to; nothing is sent
 * until the author confirms them.
 */
export default function GoalCalibrationProbePanel({ groups, maxVUsers, headroomPct, calibrate, identity, onStart, onReceipt }: Props) {
  const [stored, setStored] = useState<{ identity: string; state: PanelState }>({ identity, state: { kind: 'idle' } })
  // A state set for another form is not this form's.
  const state: PanelState = stored.identity === identity ? stored.state : { kind: 'idle' }
  const runRef = useRef<AbortController | null>(null)
  const probeable = groups.filter(group => group.scriptId.trim() && group.peakTps > 0)

  // Changing form, resetting the builder or leaving the page cancels the
  // probe: its requests are aborted and nothing it measures is delivered.
  useEffect(() => () => {
    runRef.current?.abort()
    runRef.current = null
  }, [identity])

  const begin = useCallback((): AbortController | null => {
    if (probeRunInFlight || runRef.current) {
      setStored({ identity, state: { kind: 'error', message: 'Another calibration probe is still finishing. Try again when it ends.' } })
      return null
    }
    probeRunInFlight = true
    const controller = new AbortController()
    runRef.current = controller
    return controller
  }, [identity])

  const finish = useCallback((controller: AbortController) => {
    probeRunInFlight = false
    if (runRef.current === controller) runRef.current = null
  }, [])

  const plan = useCallback(async () => {
    const controller = begin()
    if (!controller) return
    onStart?.()
    const runIdentity = identity
    const update = (next: PanelState) => { if (!controller.signal.aborted) setStored({ identity: runIdentity, state: next }) }
    update({ kind: 'planning' })
    const headroom = headroomPct === undefined ? {} : { headroom_pct: headroomPct }
    const shares = goalCalibrationProbeShares(probeable.map(group => group.peakTps), maxVUsers)
    try {
      const planned: PlannedGroup[] = []
      for (const [index, group] of probeable.entries()) {
        const maxShare = shares[index]
        const response = await calibrate(group.scriptId, { group: group.name, peak_tps: group.peakTps, max_vusers: maxShare, ...headroom, dry_run: true }, { signal: controller.signal })
        if (controller.signal.aborted) return
        planned.push({ group, maxVUsers: maxShare, plan: response })
      }
      update({ kind: 'confirm', planned })
    } catch (error) {
      update({ kind: 'error', message: `Could not plan calibration: ${goalCalibrationProbeErrorMessage(error)}` })
    } finally {
      finish(controller)
    }
  }, [begin, calibrate, finish, headroomPct, identity, maxVUsers, onStart, probeable])

  const run = useCallback(async (planned: PlannedGroup[]) => {
    const controller = begin()
    if (!controller) return
    const runIdentity = identity
    const update = (next: PanelState) => { if (!controller.signal.aborted) setStored({ identity: runIdentity, state: next }) }
    const headroom = headroomPct === undefined ? {} : { headroom_pct: headroomPct }
    let calibrated = 0
    let current = ''
    const skipped: string[] = []
    try {
      for (const [index, entry] of planned.entries()) {
        if (entry.plan.deferred_reason) {
          skipped.push(entry.group.name)
          continue
        }
        current = entry.group.name
        update({ kind: 'running', planned, index })
        const response = await calibrate(entry.group.scriptId, { group: entry.group.name, peak_tps: entry.group.peakTps, max_vusers: entry.maxVUsers, ...headroom, expected_content_revision: entry.plan.content_revision ?? '', expected_target_hosts: entry.plan.target_hosts }, { signal: controller.signal })
        if (controller.signal.aborted) return
        if (response.receipt) {
          onReceipt(entry.group.name, response.receipt, runIdentity)
          if (response.receipt.deferred) skipped.push(entry.group.name)
          else calibrated += 1
        }
      }
    } catch (error) {
      update({ kind: 'error', message: `Calibrating ${current} failed: ${goalCalibrationProbeErrorMessage(error)}` })
      return
    } finally {
      finish(controller)
    }
    const parts = [`Calibrated ${calibrated} group${calibrated === 1 ? '' : 's'}.`]
    if (skipped.length > 0) parts.push(`Not probed here: ${skipped.join(', ')}; ${skipped.length === 1 ? 'it is' : 'they are'} calibrated when the run starts, if calibration is on.`)
    update({ kind: 'done', summary: parts.join(' ') })
  }, [begin, calibrate, finish, headroomPct, identity, onReceipt])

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
            : 'Turns calibration on and measures each script now with a short, rate-capped probe. The receipts are stored with the scenario.'}
        </small>
      </div>
      <div aria-live="polite" role="status" className="goal-calibration-probe-status">
        {state.kind === 'planning' && 'Asking the controller which hosts each probe would reach…'}
        {state.kind === 'running' && `Calibrating ${state.planned[state.index].group.name} (${state.index + 1} of ${state.planned.length})…`}
        {state.kind === 'done' && state.summary}
      </div>
      {state.kind === 'error' && <div className="settings-error-inline" role="alert">{state.message}</div>}
      {state.kind === 'confirm' && (
        <GoalCalibrationProbeConfirm
          planned={state.planned}
          onCancel={() => setStored({ identity, state: { kind: 'idle' } })}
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
