import { describe, expect, it } from 'vitest'
import type { GoalGroupCalibration } from '../types/goals'
import { goalCalibrationRunOverride, trafficProfileGoalConfig, goalCalibrationAppliesPacing, goalCalibrationEnabled, goalCalibrationHeadroom, goalCalibrationProbeErrorMessage, goalCalibrationProbeShares, goalCalibrationProgressFromMessage, goalCalibrationProgressLabel, goalCalibrationRecommendedBounds, goalCalibrationTable, withGoalCalibration, withGoalCalibrationReceipt, withGoalCalibrationSettings, goalCalibrationGroupName, goalCalibrationGroupsRemeasuredAt, goalCalibrationOutOfDateNotes, goalCalibrationReceiptChanges, latestGoalCalibrationProgress } from './goalCalibrationModel'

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
    // The warm-up iteration before step 1 (live warm-up status never appeared).
    const warming = { group: 'Shop', index: 1, groups: 2, state: 'warming', step: 0, step_vusers: 1 }
    expect(goalCalibrationProgressFromMessage({ type: 'goal_calibration_progress', data: warming })).toEqual(warming)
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
    expect(goalCalibrationProgressLabel({ group: 'Shop', index: 1, groups: 1, state: 'warming', step: 0 }))
      .toBe('Calibrating Shop: one warm-up iteration before step 1. Load starts when calibration finishes.')
  })

  it('keeps whichever of the streamed and polled progress is further along', () => {
    const at = (index: number, state: 'warming' | 'probing' | 'reused' | 'calibrated' | 'deferred', step?: number) => ({ group: `G${index}`, index, groups: 3, state, ...(step === undefined ? {} : { step }) })
    expect(latestGoalCalibrationProgress(undefined, undefined)).toBeUndefined()
    expect(latestGoalCalibrationProgress(at(1, 'probing', 1), undefined)).toEqual(at(1, 'probing', 1))
    expect(latestGoalCalibrationProgress(undefined, at(1, 'warming', 0))).toEqual(at(1, 'warming', 0))
    // A missed message: the poll has moved on to a later step, state or group.
    expect(latestGoalCalibrationProgress(at(1, 'warming', 0), at(1, 'probing', 1))).toEqual(at(1, 'probing', 1))
    expect(latestGoalCalibrationProgress(at(1, 'probing', 1), at(1, 'probing', 2))).toEqual(at(1, 'probing', 2))
    expect(latestGoalCalibrationProgress(at(1, 'probing', 2), at(1, 'calibrated'))).toEqual(at(1, 'calibrated'))
    expect(latestGoalCalibrationProgress(at(1, 'probing', 2), at(1, 'deferred'))).toEqual(at(1, 'deferred'))
    expect(latestGoalCalibrationProgress(at(1, 'calibrated'), at(2, 'warming', 0))).toEqual(at(2, 'warming', 0))
    // A stale poll: the stream is ahead, or level.
    expect(latestGoalCalibrationProgress(at(2, 'reused'), at(1, 'calibrated'))).toEqual(at(2, 'reused'))
    expect(latestGoalCalibrationProgress(at(1, 'probing', 2), at(1, 'probing', 1))).toEqual(at(1, 'probing', 2))
    const streamed = at(1, 'probing', 1)
    expect(latestGoalCalibrationProgress(streamed, { ...streamed })).toBe(streamed)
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

describe('out-of-date worksheet receipts', () => {
  const receipt: GoalGroupCalibration = {
    group: 'Checkout', transactions_per_iter: 2.5, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 100, projected_peak_iter_ms: 900, calibrated_cycle_ms: 1200,
    baseline_think_cushion_ms: 0, recommended_peak_vusers: 60, peak_tps: 100, max_vusers: 80, headroom_pct: 25,
  }

  it('names what changed since a receipt was measured, with the controller\'s 1% tolerance on the peak', () => {
    const current = { name: 'Checkout', peakTps: 100, maxVUsers: 80 }
    expect(goalCalibrationReceiptChanges(receipt, current, 25)).toEqual([])
    expect(goalCalibrationReceiptChanges(receipt, { ...current, peakTps: 100.9 }, 25)).toEqual([])
    expect(goalCalibrationReceiptChanges(receipt, { ...current, peakTps: 102 }, 25)).toEqual(['target'])
    // The controller's share rule: the old share did not shorten the cycle
    // (free fit 1125 ms), so another share fits while it carries that cycle
    // (51 VUsers or more), as does no limit at all.
    expect(goalCalibrationReceiptChanges(receipt, { ...current, maxVUsers: 90 }, 25)).toEqual([])
    expect(goalCalibrationReceiptChanges(receipt, { ...current, maxVUsers: 60 }, 25)).toEqual([])
    expect(goalCalibrationReceiptChanges(receipt, { ...current, maxVUsers: undefined }, 25)).toEqual([])
    expect(goalCalibrationReceiptChanges(receipt, { ...current, maxVUsers: 50 }, 25)).toEqual(['max VUsers'])
    // A receipt whose share shortened the cycle (capacity limited or not), or
    // one without the measurements to tell, fits only the share it was measured with.
    expect(goalCalibrationReceiptChanges({ ...receipt, calibrated_cycle_ms: 1000 }, { ...current, maxVUsers: 90 }, 25)).toEqual(['max VUsers'])
    expect(goalCalibrationReceiptChanges({ ...receipt, calibrated_cycle_ms: 1000 }, current, 25)).toEqual([])
    expect(goalCalibrationReceiptChanges({ ...receipt, projected_peak_iter_ms: 0 }, { ...current, maxVUsers: undefined }, 25)).toEqual(['max VUsers'])
    expect(goalCalibrationReceiptChanges(receipt, current, 40)).toEqual(['headroom'])
    expect(goalCalibrationReceiptChanges(receipt, { name: 'Checkout', peakTps: 50, maxVUsers: 10 }, 0)).toEqual(['target', 'max VUsers', 'headroom'])
    // A receipt from before headroom was recorded used the default; no limit then and now matches.
    expect(goalCalibrationReceiptChanges({ ...receipt, headroom_pct: undefined, max_vusers: undefined }, { name: 'Checkout', peakTps: 100 }, 25)).toEqual([])
    // A receipt without a peak cannot be reused; a skipped group has nothing to go out of date.
    expect(goalCalibrationReceiptChanges({ ...receipt, peak_tps: undefined }, current, 25)).toEqual(['target'])
    expect(goalCalibrationReceiptChanges({ ...receipt, deferred: true, peak_tps: 1 }, current, 40)).toEqual([])
  })

  it('compares each group with its share of max VUsers and marks the table column', () => {
    const groups = [{ name: 'Checkout', scriptId: 's1', peakTps: 100 }, { name: 'Browse', scriptId: 's2', peakTps: 100 }]
    const browse = { ...receipt, group: 'Browse' }
    const config = { max_vusers: 160, calibration: { groups: { Checkout: receipt, Browse: browse } } }
    expect(goalCalibrationOutOfDateNotes(config, groups).size).toBe(0)
    // Raising the limit keeps the receipts: the old shares did not shorten the cycle.
    expect(goalCalibrationOutOfDateNotes({ ...config, max_vusers: 200 }, groups).size).toBe(0)
    expect(goalCalibrationGroupsRemeasuredAt(config, groups, 200)).toEqual([])
    // Lowering it below what the groups need does not.
    const narrowed = goalCalibrationOutOfDateNotes({ ...config, max_vusers: 100 }, groups)
    expect([...narrowed.keys()]).toEqual(['Checkout', 'Browse'])
    expect(narrowed.get('Checkout')).toBe('Out of date: the max VUsers changed since this was measured. The next run measures again before load starts.')
    expect(goalCalibrationGroupsRemeasuredAt(config, groups, 100)).toEqual(['Checkout', 'Browse'])
    // A receipt whose share shortened the cycle does not survive any change of it.
    const limited = { ...config, calibration: { groups: { Checkout: { ...receipt, calibrated_cycle_ms: 1000 }, Browse: browse } } }
    expect(goalCalibrationGroupsRemeasuredAt(limited, groups, 200)).toEqual(['Checkout'])
    const retargeted = goalCalibrationOutOfDateNotes({ ...config, max_vusers: 80, calibration: { ...config.calibration, headroom_pct: 50 } }, [{ ...groups[0], peakTps: 120 }, groups[1]])
    expect(retargeted.get('Checkout')).toContain('the target, max VUsers and headroom changed')
    expect(retargeted.get('Browse')).toContain('the max VUsers and headroom changed')
    expect(goalCalibrationOutOfDateNotes(undefined, groups).size).toBe(0)

    const table = goalCalibrationTable({ ...config, max_vusers: 200 }, 'worksheet', ['Checkout', 'Browse'], new Map([['Checkout', 'Out of date: test.']]))
    expect(table.columns.map(column => [column.group, column.outOfDate])).toEqual([['Browse', undefined], ['Checkout', 'Out of date: test.']])
  })
})

describe('calibration defaults and per-run choice', () => {
  it('turns calibration on for the first TPS traffic profile a scenario is given', () => {
    const derived = { target_average_tps: 40 }
    expect(goalCalibrationEnabled(trafficProfileGoalConfig(derived, 'tps', false))).toBe(true)
    expect(derived).toEqual({ target_average_tps: 40 })
    // A VUser profile, a scenario that already had a TPS profile, and a config that already says are left alone.
    expect(trafficProfileGoalConfig(derived, 'vusers', false)).toBe(derived)
    expect(trafficProfileGoalConfig(derived, 'tps', true)).toBe(derived)
    const off = { target_average_tps: 40, calibration: { pre_run_mode: 'disabled' as const } }
    expect(trafficProfileGoalConfig(off, 'tps', false)).toBe(off)
  })

  it('reports a run choice only when it differs from the scenario', () => {
    const on = { target_average_tps: 40, calibration: { pre_run_mode: 'auto' as const } }
    expect(goalCalibrationRunOverride(on, undefined)).toBeUndefined()
    expect(goalCalibrationRunOverride(on, true)).toBeUndefined()
    expect(goalCalibrationRunOverride(on, false)).toBe(false)
    expect(goalCalibrationRunOverride({ target_average_tps: 40 }, true)).toBe(true)
    expect(goalCalibrationRunOverride({ target_average_tps: 40 }, false)).toBeUndefined()
    expect(goalCalibrationRunOverride(undefined, true)).toBe(true)
  })
})
