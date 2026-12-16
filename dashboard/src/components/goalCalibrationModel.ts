import type { GoalCalibrationConfig, GoalConfig, GoalGroupCalibration } from '../types/goals'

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
