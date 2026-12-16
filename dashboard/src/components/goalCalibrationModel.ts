import type { GoalCalibrationConfig, GoalCalibrationProgress, GoalConfig, GoalGroupCalibration } from '../types/goals'

/** Whether a goal config asks for calibration before load. */
export function goalCalibrationEnabled(goalConfig?: GoalConfig): boolean {
  const calibration = goalConfig?.calibration
  return Boolean(calibration && calibration.pre_run_mode !== 'disabled')
}

/**
 * The goal config with calibration turned on or off. Turning it off keeps
 * stored receipts (as disabled) so turning it back on can reuse them; turning
 * it on keeps a mode already chosen (always), else auto.
 */
export function withGoalCalibration(goalConfig: GoalConfig | undefined, enabled: boolean): GoalConfig {
  const current = goalConfig?.calibration
  let calibration: GoalCalibrationConfig | undefined
  if (enabled) calibration = { ...current, pre_run_mode: current?.pre_run_mode === 'always' ? 'always' : 'auto' }
  else if (current?.groups && Object.keys(current.groups).length > 0) calibration = { ...current, pre_run_mode: 'disabled' }
  const next: GoalConfig = { ...goalConfig }
  if (calibration) next.calibration = calibration
  else delete next.calibration
  return next
}

export interface GoalCalibrationRow {
  group: string
  status: 'calibrated' | 'deferred'
  transactionsPerIteration: string
  unloadedIteration: string
  projectedPeakIteration: string
  cycle: string
  peakVUsers: string
  pacing: string
  note?: string
}

function ms(value?: number): string {
  if (value === undefined || !Number.isFinite(value) || value <= 0) return '—'
  return value >= 1000 ? `${(value / 1000).toFixed(2)} s` : `${Math.round(value)} ms`
}

/** Table rows for a goal config's calibration receipts, by group name. */
export function goalCalibrationRows(goalConfig?: GoalConfig): GoalCalibrationRow[] {
  const groups = goalConfig?.calibration?.groups
  if (!groups) return []
  return Object.values(groups)
    .sort((a, b) => a.group.localeCompare(b.group))
    .map((receipt: GoalGroupCalibration) => {
      if (receipt.deferred) {
        return { group: receipt.group, status: 'deferred', transactionsPerIteration: '—', unloadedIteration: '—', projectedPeakIteration: '—', cycle: '—', peakVUsers: '—', pacing: '—', note: receipt.deferred_reason }
      }
      return {
        group: receipt.group,
        status: 'calibrated',
        transactionsPerIteration: receipt.transactions_per_iter.toFixed(2),
        unloadedIteration: ms(receipt.step1_iter_ms),
        projectedPeakIteration: ms(receipt.projected_peak_iter_ms),
        cycle: ms(receipt.calibrated_cycle_ms),
        peakVUsers: receipt.recommended_peak_vusers > 0 ? receipt.recommended_peak_vusers.toLocaleString() : '—',
        pacing: receipt.pacing_applied
          ? (receipt.applied_cycle_ms && receipt.applied_cycle_ms !== receipt.calibrated_cycle_ms ? `Applied at ${ms(receipt.applied_cycle_ms)}` : 'Applied')
          : 'Not applied',
        note: [
          receipt.capacity_limited ? 'Max VUsers forced a cycle shorter than the projected iteration: pacing cannot absorb rising latency.' : '',
          receipt.pacing_applied && receipt.pacing_note ? `Cycle ${receipt.pacing_note}.` : '',
          !receipt.pacing_applied ? receipt.pacing_skipped_reason ?? '' : '',
        ].filter(Boolean).join(' ') || undefined,
      }
    })
}

const GOAL_CALIBRATION_PROGRESS_STATES = new Set(['probing', 'reused', 'calibrated', 'deferred'])

/** The calibration progress a WebSocket message carries, if it is one. */
export function goalCalibrationProgressFromMessage(message: { type: string; data?: unknown }): GoalCalibrationProgress | undefined {
  if (message.type !== 'goal_calibration_progress' || !message.data || typeof message.data !== 'object') return undefined
  const data = message.data as Partial<GoalCalibrationProgress>
  if (typeof data.group !== 'string' || typeof data.index !== 'number' || typeof data.groups !== 'number') return undefined
  if (typeof data.state !== 'string' || !GOAL_CALIBRATION_PROGRESS_STATES.has(data.state)) return undefined
  return data as GoalCalibrationProgress
}

/** One line for the Command Center status while a run calibrates. */
export function goalCalibrationProgressLabel(progress: GoalCalibrationProgress): string {
  const which = progress.groups > 1 ? ` (group ${progress.index} of ${progress.groups})` : ''
  switch (progress.state) {
    case 'probing': {
      const rate = progress.step_tps ? ` at ${progress.step_tps.toFixed(1)} TPS` : ''
      const vusers = progress.step_vusers ? ` with ${progress.step_vusers} VUser${progress.step_vusers === 1 ? '' : 's'}` : ''
      const length = progress.step_seconds ? ` for about ${progress.step_seconds} s` : ''
      return `Calibrating ${progress.group}${which}: step ${progress.step ?? 1} of 2${rate}${vusers}${length}. Load starts when calibration finishes.`
    }
    case 'reused':
      return `Calibration: reusing ${progress.group}'s earlier receipt${which}.`
    case 'deferred':
      return `Calibration skipped ${progress.group}${which}${progress.detail ? `: ${progress.detail}` : ''}. It runs uncalibrated.`
    default:
      return `Calibrated ${progress.group}${which}.`
  }
}

/**
 * Each group's share of the run's VUser limit, by peak target, as the
 * controller splits it (undefined: no limit).
 */
export function goalCalibrationProbeShares(peaks: number[], maxVUsers?: number): Array<number | undefined> {
  const total = peaks.reduce((sum, peak) => sum + (peak > 0 ? peak : 0), 0)
  if (!maxVUsers || maxVUsers <= 0 || total <= 0) return peaks.map(() => undefined)
  return peaks.map(peak => Math.max(1, Math.floor(maxVUsers * (peak > 0 ? peak : 0) / total)))
}

/**
 * The goal config with a group's receipt stored, so the scenario's runs can
 * reuse it. Calibrating from the worksheet turns calibration on (auto, which
 * reuses the receipt) unless it was turned off.
 */
export function withGoalCalibrationReceipt(goalConfig: GoalConfig | undefined, group: string, receipt: GoalGroupCalibration): GoalConfig {
  const current = goalConfig?.calibration
  return {
    ...goalConfig,
    calibration: {
      ...current,
      pre_run_mode: current?.pre_run_mode ?? 'auto',
      groups: { ...current?.groups, [group]: receipt },
    },
  }
}

// goalCalibrationGroupName is the name a run gives a group, which keys its
// calibration receipt: the group's own name, else its script's name, with
// "(#n)" when the scenario has more than one group (group_inputs.go,
// effectiveGroupName).
export function goalCalibrationGroupName(explicit: string | undefined, scriptName: string | undefined, index: number, total: number): string {
  const name = (explicit || '').trim()
  if (name) return name
  const base = scriptName || ''
  return total > 1 ? `${base} (#${index + 1})` : base
}
