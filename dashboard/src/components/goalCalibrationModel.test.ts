import { describe, expect, it } from 'vitest'
import { goalCalibrationEnabled, goalCalibrationProbeShares, goalCalibrationProgressFromMessage, goalCalibrationProgressLabel, goalCalibrationRows, withGoalCalibration, withGoalCalibrationReceipt, goalCalibrationGroupName } from './goalCalibrationModel'

describe('goal calibration model', () => {
  it('turns calibration on and off, keeping receipts when off', () => {
    const on = withGoalCalibration({ target_average_tps: 10 }, true)
    expect(goalCalibrationEnabled(on)).toBe(true)
    expect(on.calibration?.pre_run_mode).toBe('auto')
    expect(withGoalCalibration(on, false).calibration).toBeUndefined()

    const withReceipts = { ...on, calibration: { ...on.calibration, groups: { A: { group: 'A', transactions_per_iter: 1, step1_tps: 1, step1_iter_ms: 100, step1_art_ms: 50, projected_peak_iter_ms: 135, calibrated_cycle_ms: 250, baseline_think_cushion_ms: 150, recommended_peak_vusers: 3 } } } }
    const off = withGoalCalibration(withReceipts, false)
    expect(goalCalibrationEnabled(off)).toBe(false)
    expect(off.calibration?.groups?.A).toBeDefined()
    expect(goalCalibrationEnabled(withGoalCalibration(off, true))).toBe(true)
  })

  it('formats receipts and explains deferred and limited groups', () => {
    const rows = goalCalibrationRows({
      calibration: {
        groups: {
          Search: { group: 'Search', transactions_per_iter: 2, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 180, projected_peak_iter_ms: 1861, calibrated_cycle_ms: 2327, baseline_think_cushion_ms: 1927, recommended_peak_vusers: 131, pacing_applied: true, applied_cycle_ms: 1500, pacing_note: 'shortened from 2327 ms so the starting VUsers hold the starting target' },
          Login: { group: 'Login', transactions_per_iter: 1, step1_tps: 1, step1_iter_ms: 2000, step1_art_ms: 900, projected_peak_iter_ms: 2700, calibrated_cycle_ms: 1785, baseline_think_cushion_ms: 0, recommended_peak_vusers: 200, capacity_limited: true },
          Stream: { group: 'Stream', deferred: true, deferred_reason: 'open-workload groups set their own arrival rate', transactions_per_iter: 0, step1_tps: 0, step1_iter_ms: 0, step1_art_ms: 0, projected_peak_iter_ms: 0, calibrated_cycle_ms: 0, baseline_think_cushion_ms: 0, recommended_peak_vusers: 0 },
        },
      },
    })
    expect(rows.map(row => row.group)).toEqual(['Login', 'Search', 'Stream'])
    expect(rows[1]).toMatchObject({ status: 'calibrated', transactionsPerIteration: '2.00', unloadedIteration: '400 ms', cycle: '2.33 s', peakVUsers: '131', pacing: 'Applied at 1.50 s' })
    expect(rows[1].note).toBe('Cycle shortened from 2327 ms so the starting VUsers hold the starting target.')
    expect(rows[0].note).toMatch(/Max VUsers/)
    expect(rows[2]).toMatchObject({ status: 'deferred', note: 'open-workload groups set their own arrival rate' })
  })
})

describe('goal calibration progress', () => {
  it('reads only well-formed progress messages', () => {
    const data = { group: 'Shop', index: 1, groups: 2, state: 'probing', step: 2, step_tps: 18, step_vusers: 6, step_seconds: 30 }
    expect(goalCalibrationProgressFromMessage({ type: 'goal_calibration_progress', data })).toEqual(data)
    expect(goalCalibrationProgressFromMessage({ type: 'metrics_update', data })).toBeUndefined()
    expect(goalCalibrationProgressFromMessage({ type: 'goal_calibration_progress', data: { ...data, state: 'exploded' } })).toBeUndefined()
    expect(goalCalibrationProgressFromMessage({ type: 'goal_calibration_progress', data: { state: 'probing' } })).toBeUndefined()
  })

  it('describes each state', () => {
    expect(goalCalibrationProgressLabel({ group: 'Shop', index: 1, groups: 2, state: 'probing', step: 2, step_tps: 18, step_vusers: 6, step_seconds: 30 }))
      .toBe('Calibrating Shop (group 1 of 2): step 2 of 2 at 18.0 TPS with 6 VUsers for about 30 s. Load starts when calibration finishes.')
    expect(goalCalibrationProgressLabel({ group: 'Shop', index: 1, groups: 1, state: 'probing', step: 1, step_tps: 5, step_vusers: 1, step_seconds: 20 }))
      .toBe('Calibrating Shop: step 1 of 2 at 5.0 TPS with 1 VUser for about 20 s. Load starts when calibration finishes.')
    expect(goalCalibrationProgressLabel({ group: 'Shop', index: 2, groups: 2, state: 'deferred', detail: 'open-workload groups set their own arrival rate' }))
      .toBe('Calibration skipped Shop (group 2 of 2): open-workload groups set their own arrival rate. It runs uncalibrated.')
    expect(goalCalibrationProgressLabel({ group: 'Shop', index: 1, groups: 1, state: 'reused' })).toBe("Calibration: reusing Shop's earlier receipt.")
    expect(goalCalibrationProgressLabel({ group: 'Shop', index: 1, groups: 1, state: 'calibrated' })).toBe('Calibrated Shop.')
  })
})

describe('worksheet calibration receipts', () => {
  it('splits max VUsers by peak like the controller', () => {
    expect(goalCalibrationProbeShares([100, 300], 200)).toEqual([50, 150])
    expect(goalCalibrationProbeShares([1, 999], 10)).toEqual([1, 9])
    expect(goalCalibrationProbeShares([100, 300])).toEqual([undefined, undefined])
  })

  it('stores a receipt and turns calibration on unless it was turned off', () => {
    const receipt = { group: 'Shop', transactions_per_iter: 2, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 180, projected_peak_iter_ms: 900, calibrated_cycle_ms: 1200, baseline_think_cushion_ms: 800, recommended_peak_vusers: 60 }
    expect(withGoalCalibrationReceipt({ target_average_tps: 10 }, 'Shop', receipt).calibration).toEqual({ pre_run_mode: 'auto', groups: { Shop: receipt } })
    const off = withGoalCalibrationReceipt({ calibration: { pre_run_mode: 'disabled', groups: { Other: receipt } } }, 'Shop', receipt).calibration
    expect(off?.pre_run_mode).toBe('disabled')
    expect(Object.keys(off?.groups ?? {})).toEqual(['Other', 'Shop'])
  })
})

describe('goalCalibrationGroupName', () => {
  it('names groups the way a run does', () => {
    expect(goalCalibrationGroupName(' Checkout ', 'Shop', 0, 2)).toBe('Checkout')
    expect(goalCalibrationGroupName('', 'Shop', 0, 1)).toBe('Shop')
    expect(goalCalibrationGroupName('', 'Shop', 1, 3)).toBe('Shop (#2)')
  })
})
