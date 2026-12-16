import { describe, expect, it } from 'vitest'
import { goalCalibrationEnabled, goalCalibrationRows, withGoalCalibration } from './goalCalibrationModel'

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
