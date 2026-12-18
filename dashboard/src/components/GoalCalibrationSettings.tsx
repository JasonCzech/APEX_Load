import { useCallback, useId, useMemo, useState } from 'react'

import type { GoalConfig, GoalGroupCalibration } from '../types/goals'
import GoalCalibrationProbePanel, { type GoalCalibrationProbeCall, type GoalCalibrationProbeGroup } from './GoalCalibrationProbePanel'
import GoalCalibrationReceipt from './GoalCalibrationReceipt'
import {
  DEFAULT_GOAL_CALIBRATION_HEADROOM_PCT,
  MAX_GOAL_CALIBRATION_HEADROOM_PCT,
  goalCalibrationAppliesPacing,
  goalCalibrationEnabled,
  goalCalibrationGroupsRemeasuredAt,
  goalCalibrationHeadroom,
  goalCalibrationOutOfDateNotes,
  goalCalibrationRecommendedBounds,
  normalizeGoalCalibrationHeadroom,
  withGoalCalibration,
  withGoalCalibrationReceipt,
  withGoalCalibrationSettings,
} from './goalCalibrationModel'
import './GoalCalibrationProbePanel.css'

export type GoalConfigUpdate = (update: (goalConfig: GoalConfig | undefined) => GoalConfig) => void

interface Props {
  goalConfig?: GoalConfig
  /** Applies a change to the form's goal config (as a state updater). */
  onChange: GoalConfigUpdate
  /** The groups a run calibrates, each at its peak target. */
  groups: GoalCalibrationProbeGroup[]
  calibrate: GoalCalibrationProbeCall
  /** The form the worksheet edits; a probe for another is cancelled and dropped. */
  identity: string
  /** Whether a probe's identity is still the form being edited, checked as each receipt lands. */
  isCurrentIdentity?: (identity: string) => boolean
  /** Sets the run's VUser guardrails; defaults to writing min_vusers / max_vusers. */
  onApplyBounds?: (min: number, max: number) => void
  /** What a group's peak is called here ("peak target", "profile peak"). */
  peakLabel?: string
}

/**
 * The goal worksheet's calibration settings: whether runs calibrate before
 * load, the cycle's headroom and pacing, a probe from the editor, the
 * receipts it measured and the VUser bounds they suggest.
 */
export default function GoalCalibrationSettings({ goalConfig, onChange, groups, calibrate, identity, isCurrentIdentity, onApplyBounds, peakLabel = 'peak target' }: Props) {
  const headroomId = useId()
  const headroomHelpId = useId()
  const [headroomDraft, setHeadroomDraft] = useState<string | null>(null)
  const [boundsNotice, setBoundsNotice] = useState('')
  const enabled = goalCalibrationEnabled(goalConfig)
  const headroom = goalCalibrationHeadroom(goalConfig)
  const groupNames = groups.map(group => group.name)
  const bounds = goalCalibrationRecommendedBounds(goalConfig, groupNames)
  const outOfDate = useMemo(() => goalCalibrationOutOfDateNotes(goalConfig, groups), [goalConfig, groups])

  const onReceipt = useCallback((group: string, receipt: GoalGroupCalibration, runIdentity: string) => {
    if (runIdentity !== identity || (isCurrentIdentity && !isCurrentIdentity(runIdentity))) return
    onChange(previous => withGoalCalibrationReceipt(previous, group, receipt))
  }, [identity, isCurrentIdentity, onChange])

  // A receipt is reused only while the group's share of max VUsers still fits
  // it. Raising the limit to the suggestion normally does; when it would not
  // (a capacity-limited receipt, a share below its peak VUsers), say so, since
  // the next run then sends real probe traffic again.
  const remeasured = useMemo(() => bounds ? goalCalibrationGroupsRemeasuredAt(goalConfig, groups, bounds.max) : [], [bounds, goalConfig, groups])
  const remeasureNote = remeasured.length > 0
    ? `With these bounds the results for ${remeasured.join(', ')} no longer fit: the next run will measure again before load starts unless you calibrate again here.`
    : ''

  const applyBounds = () => {
    if (!bounds) return
    const was = `were ${goalConfig?.min_vusers?.toLocaleString() ?? 'not set'} and ${goalConfig?.max_vusers?.toLocaleString() ?? 'not set'}`
    if (onApplyBounds) onApplyBounds(bounds.min, bounds.max)
    else onChange(previous => ({ ...previous, min_vusers: bounds.min, max_vusers: bounds.max }))
    setBoundsNotice(`Min VUsers set to ${bounds.min.toLocaleString()} and max VUsers to ${bounds.max.toLocaleString()} (${was}).${remeasureNote ? ` ${remeasureNote}` : ''}`)
  }

  return (
    <div className="goal-calibration-settings">
      <label className="stepped-ramp-toggle" data-scenario-field="run.goal_calibration">
        <input type="checkbox" checked={enabled} onChange={event => { const next = event.target.checked; onChange(previous => withGoalCalibration(previous, next)) }} />
        <span>
          <strong>Calibrate scripts before load starts</strong>
          <small>Sends real traffic to the system under test before the load clock starts: each group&apos;s script runs one warm-up iteration, then about a minute (up to 90 seconds for a slow script) at roughly 5%, then 18%, of its {peakLabel} (at most 25 VUsers, held by the throughput cap). A stored receipt is reused while the script is unchanged. Runs on the controller, also for distributed runs; Java and browser groups of distributed runs are not calibrated.</small>
        </span>
      </label>
      <div className="goal-calibration-settings-grid">
        <div className="scenario-field">
          <label htmlFor={headroomId}>Calibration headroom</label>
          <div className="stepped-ramp-unit-input">
            <input
              id={headroomId}
              className="settings-input"
              type="number"
              min={0}
              max={MAX_GOAL_CALIBRATION_HEADROOM_PCT}
              step={1}
              disabled={!enabled}
              aria-describedby={headroomHelpId}
              value={headroomDraft ?? String(headroom)}
              onChange={event => {
                const raw = event.target.value
                setHeadroomDraft(raw)
                const value = raw.trim() === '' ? null : Number(raw)
                if (value === null || Number.isFinite(value)) onChange(previous => withGoalCalibrationSettings(previous, { headroom_pct: value }))
              }}
              onBlur={() => setHeadroomDraft(null)}
            />
            <span>%</span>
          </div>
          <small id={headroomHelpId}>The cycle is at least this much longer than the iteration time projected at peak (0–{MAX_GOAL_CALIBRATION_HEADROOM_PCT}%, default {DEFAULT_GOAL_CALIBRATION_HEADROOM_PCT}%). More headroom absorbs more latency growth but needs more VUsers.</small>
        </div>
        <label className="stepped-ramp-toggle">
          <input type="checkbox" disabled={!enabled} checked={goalCalibrationAppliesPacing(goalConfig)} onChange={event => { const next = event.target.checked; onChange(previous => withGoalCalibrationSettings(previous, { apply_cycle_pacing: next })) }} />
          <span>
            <strong>Apply the calibrated cycle as pacing</strong>
            <small>Groups whose pacing you left unset pace each VUser to the calibrated cycle. Pacing you set is never replaced.</small>
          </span>
        </label>
      </div>
      <GoalCalibrationProbePanel
        key={identity}
        identity={identity}
        groups={groups}
        maxVUsers={goalConfig?.max_vusers}
        headroomPct={normalizeGoalCalibrationHeadroom(goalConfig?.calibration?.headroom_pct)}
        calibrate={calibrate}
        onStart={() => onChange(previous => withGoalCalibration(previous, true))}
        onReceipt={onReceipt}
      />
      <GoalCalibrationReceipt goalConfig={goalConfig} context="worksheet" groupNames={groupNames} outOfDate={outOfDate} />
      {bounds && (
        <div className="goal-calibration-probe-row">
          <button type="button" className="btn btn-secondary" onClick={applyBounds}>
            Use recommended VUser bounds ({bounds.min.toLocaleString()}–{bounds.max.toLocaleString()})
          </button>
          <small>
            Sets min and max VUsers to the sum of the groups&apos; suggestions; current {goalConfig?.min_vusers?.toLocaleString() ?? 'not set'}–{goalConfig?.max_vusers?.toLocaleString() ?? 'not set'}.
            {remeasureNote && ` ${remeasureNote}`}
            {bounds.missing.length > 0 && ` ${bounds.missing.join(', ')} ${bounds.missing.length === 1 ? 'has' : 'have'} no suggestion; calibrate again to include ${bounds.missing.length === 1 ? 'it' : 'them'}.`}
          </small>
        </div>
      )}
      <div role="status" aria-live="polite" className="goal-calibration-probe-status">{boundsNotice}</div>
    </div>
  )
}
