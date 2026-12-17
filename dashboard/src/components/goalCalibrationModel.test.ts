import { describe, expect, it } from 'vitest'
import type { GoalGroupCalibration } from '../types/goals'
import { goalCalibrationAppliesPacing, goalCalibrationEnabled, goalCalibrationHeadroom, goalCalibrationProbeErrorMessage, goalCalibrationProbeShares, goalCalibrationProgressFromMessage, goalCalibrationProgressLabel, goalCalibrationRecommendedBounds, goalCalibrationTable, withGoalCalibration, withGoalCalibrationReceipt, withGoalCalibrationSettings, goalCalibrationGroupName } from './goalCalibrationModel'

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

  it('keeps headroom and pacing settings when calibration is turned off, and never turns it on by changing them', () => {
    expect(goalCalibrationHeadroom(undefined)).toBe(25)
    expect(goalCalibrationAppliesPacing(undefined)).toBe(true)
    const off = withGoalCalibrationSettings({ target_average_tps: 10 }, { headroom_pct: 40 })
    expect(goalCalibrationEnabled(off)).toBe(false)
    expect(goalCalibrationHeadroom(off)).toBe(40)
    const on = withGoalCalibrationSettings(withGoalCalibration(off, true), { apply_cycle_pacing: false })
    expect(on.calibration).toEqual({ pre_run_mode: 'auto', headroom_pct: 40, apply_cycle_pacing: false })
    expect(withGoalCalibration(on, false).calibration).toEqual({ pre_run_mode: 'disabled', headroom_pct: 40, apply_cycle_pacing: false })
    expect(goalCalibrationHeadroom(withGoalCalibrationSettings(on, { headroom_pct: 900 }))).toBe(200)
    expect(goalCalibrationHeadroom(withGoalCalibrationSettings(on, { headroom_pct: -5 }))).toBe(0)
    expect(withGoalCalibrationSettings(on, { headroom_pct: null }).calibration?.headroom_pct).toBeUndefined()
    expect(withGoalCalibrationSettings(on, { apply_cycle_pacing: true }).calibration?.apply_cycle_pacing).toBeUndefined()
  })
})

const search: GoalGroupCalibration = {
  group: 'Search', transactions_per_iter: 2, warmup_iter_ms: 650, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 180, step2_tps: 18, step2_iter_ms: 520, step2_art_ms: 240,
  latency_slope_ms_per_tps: 9.23, projected_peak_iter_ms: 1861, peak_tps: 100, headroom_pct: 25, calibrated_cycle_ms: 2327, baseline_think_cushion_ms: 1927,
  recommended_peak_vusers: 131, recommended_start_vusers: 40, recommended_min_vusers: 20, recommended_max_vusers: 160, applied_start_vusers: 40,
  pacing_applied: true, applied_cycle_ms: 1500, pacing_note: 'shortened from 2327 ms so the starting VUsers hold the starting target', measured_by: 'editor',
}
const login: GoalGroupCalibration = { group: 'Login', transactions_per_iter: 1, step1_tps: 1, step1_iter_ms: 2000, step1_art_ms: 900, projected_peak_iter_ms: 2700, calibrated_cycle_ms: 1785, baseline_think_cushion_ms: 0, recommended_peak_vusers: 200, capacity_limited: true, recommended_min_vusers: 10, recommended_max_vusers: 50, pacing_skipped_reason: 'the group sets its own pacing', measured_by: 'run' }
const stream: GoalGroupCalibration = { group: 'Stream', deferred: true, deferred_reason: 'open-workload groups set their own arrival rate', transactions_per_iter: 0, step1_tps: 0, step1_iter_ms: 0, step1_art_ms: 0, projected_peak_iter_ms: 0, calibrated_cycle_ms: 0, baseline_think_cushion_ms: 0, recommended_peak_vusers: 0 }

describe('goal calibration table', () => {
  it('lays receipts out one column per group with step 2, slope, cushion and recommendations', () => {
    const table = goalCalibrationTable({ calibration: { groups: { Search: search, Login: login, Stream: stream } } }, 'run')
    expect(table.columns.map(column => column.group)).toEqual(['Login', 'Search', 'Stream'])
    const cell = (label: string, group: number) => table.rows.find(row => row.label === label)?.cells[group]
    expect(cell('Warm-up iteration', 1)).toBe('650 ms')
    expect(cell('Step 2', 1)).toBe('18.0 TPS · 520 ms iteration · 240 ms response time')
    expect(cell('Iteration time, step 1 to step 2', 1)).toBe('400 ms → 520 ms (+30%)')
    expect(cell('Latency slope', 1)).toBe('9.23 ms per TPS')
    expect(cell('Projected iteration at peak', 1)).toBe('1.86 s at 100.0 TPS')
    expect(cell('Think-time cushion', 1)).toBe('1.93 s')
    expect(cell('Recommended starting VUsers', 1)).toBe('40')
    expect(cell('Recommended VUser bounds', 1)).toBe('20–160')
    expect(cell('Starting VUsers applied', 1)).toBe('40')
    expect(cell('Pacing', 1)).toBe('Applied at 1.50 s')
    expect(cell('Pacing', 2)).toBe('—')
    expect(table.columns[1].notes).toEqual(['Cycle shortened from 2327 ms so the starting VUsers hold the starting target.'])
    expect(table.columns[0].notes[0]).toMatch(/^Capacity limited/)
    expect(table.columns[0].notes[1]).toBe('Pacing not applied: the group sets its own pacing.')
    expect(table.columns[2]).toMatchObject({ status: 'deferred', notes: ['Not calibrated: open-workload groups set their own arrival rate.'] })
    expect(table.columns[1].measuredBy).toBe('Measured in the scenario editor')
    expect(table.columns[0].measuredBy).toBe('Measured by a run before load started')
  })

  it('shows a headroom of 0 as 0%, not as missing', () => {
    const table = goalCalibrationTable({ calibration: { groups: { Search: { ...search, headroom_pct: 0 } } } }, 'run')
    expect(table.rows.find(row => row.label === 'Headroom')?.cells).toEqual(['0%'])
  })

  it('leaves run-only rows out of the worksheet and filters to the current groups', () => {
    const table = goalCalibrationTable({ calibration: { groups: { Search: search, Login: login } } }, 'worksheet', ['Search'])
    expect(table.columns.map(column => column.group)).toEqual(['Search'])
    expect(table.rows.map(row => row.label)).not.toContain('Pacing')
    expect(table.rows.map(row => row.label)).not.toContain('Starting VUsers applied')
    expect(table.columns[0].notes).toEqual([])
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

  it('stores a receipt without ever changing whether calibration is on', () => {
    const receipt = { group: 'Shop', transactions_per_iter: 2, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 180, projected_peak_iter_ms: 900, calibrated_cycle_ms: 1200, baseline_think_cushion_ms: 800, recommended_peak_vusers: 60 }
    // No calibration yet: the receipt is stored, calibration stays off.
    const stored = withGoalCalibrationReceipt({ target_average_tps: 10 }, 'Shop', receipt)
    expect(stored.calibration).toEqual({ pre_run_mode: 'disabled', groups: { Shop: receipt } })
    expect(goalCalibrationEnabled(stored)).toBe(false)
    // Turned off mid-probe: a late receipt does not turn it back on.
    const off = withGoalCalibrationReceipt({ calibration: { pre_run_mode: 'disabled', groups: { Other: receipt } } }, 'Shop', receipt).calibration
    expect(off?.pre_run_mode).toBe('disabled')
    expect(Object.keys(off?.groups ?? {})).toEqual(['Other', 'Shop'])
    expect(withGoalCalibrationReceipt({ calibration: { pre_run_mode: 'always', headroom_pct: 50 } }, 'Shop', receipt).calibration).toEqual({ pre_run_mode: 'always', headroom_pct: 50, groups: { Shop: receipt } })
  })

  it('sums the recommended VUser bounds of the current groups', () => {
    const goalConfig = { calibration: { groups: { Search: search, Login: login, Stream: stream, Old: { ...login, group: 'Old' } } } }
    expect(goalCalibrationRecommendedBounds(goalConfig, ['Search', 'Login', 'Stream'])).toEqual({ min: 30, max: 210, groups: ['Login', 'Search'], missing: [] })
    const partial = goalCalibrationRecommendedBounds({ calibration: { groups: { Search: search, Plain: { ...stream, group: 'Plain', deferred: false } } } })
    expect(partial).toMatchObject({ min: 20, max: 160, missing: ['Plain'] })
    expect(goalCalibrationRecommendedBounds({ calibration: { groups: { Stream: stream } } })).toBeUndefined()
  })

  it('tells the author to try again when the controller is busy', () => {
    expect(goalCalibrationProbeErrorMessage(Object.assign(new Error('Service Unavailable'), { status: 503 }))).toBe('The controller is busy with other calibration probes. Try again shortly.')
    expect(goalCalibrationProbeErrorMessage(new Error('script not found'))).toBe('script not found')
  })
})

describe('goalCalibrationGroupName', () => {
  it('names groups the way a run does', () => {
    expect(goalCalibrationGroupName(' Checkout ', 'Shop', 0, 2)).toBe('Checkout')
    expect(goalCalibrationGroupName('', 'Shop', 0, 1)).toBe('Shop')
    expect(goalCalibrationGroupName('', 'Shop', 1, 3)).toBe('Shop (#2)')
  })
})
