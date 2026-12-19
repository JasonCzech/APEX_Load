import { describe, expect, it } from 'vitest'
import type { GoalConfig, TrafficProfile } from '../types'
import { goalPerVUserTps, goalVUserHoldSeconds, goalVUsersForTps, plannedGoalVUsers, trafficProfileHeldTargetAt } from './goalPlannedVUsersModel'

const receipt = (overrides: Record<string, unknown> = {}) => ({
  group: 'A', transactions_per_iter: 5, step1_tps: 1, step1_iter_ms: 1000, step1_art_ms: 200,
  pacing_applied: true, applied_cycle_ms: 2500, ...overrides,
})

// 5, 10, 5, 10 TPS every 15 s, as a profile maps group A.
const profile = {
  version: 1,
  runtime_target: 'tps',
  mappings: [{ group_name: 'A', points: [
    { offset_ms: 0, target: 5 }, { offset_ms: 15000, target: 10 }, { offset_ms: 30000, target: 5 }, { offset_ms: 45000, target: 10 },
  ] }],
} as unknown as TrafficProfile

const rows = (seconds: number[]) => seconds.map(second => ({ second, total: 2, group0: 2, group0Tps: 0, totalTps: 0 }))

describe('goal planned VUsers', () => {
  it('sizes a VUser count as the controller does', () => {
    expect(goalPerVUserTps(receipt() as never)).toBe(2)
    expect(goalPerVUserTps(receipt({ pacing_applied: false }) as never)).toBe(5)
    expect(goalPerVUserTps(receipt({ deferred: true }) as never)).toBe(0)
    // Not applied yet, and the run will pace to the calibrated cycle.
    expect(goalPerVUserTps(receipt({ pacing_applied: false, calibrated_cycle_ms: 2000 }) as never, true)).toBe(2.5)
    expect(goalPerVUserTps(receipt({ pacing_applied: false, calibrated_cycle_ms: 2000 }) as never, false)).toBe(5)
    expect(goalPerVUserTps(undefined)).toBe(0)
    // 10 TPS at 2 TPS a VUser, plus the 12% reserve.
    expect(goalVUsersForTps(10, 2)).toBe(6)
    expect(goalVUsersForTps(25, 1.12)).toBe(25)
    expect(goalVUsersForTps(10, 0)).toBe(0)
  })

  it('holds longer for a group paced at a long cycle, applied or about to be', () => {
    expect(goalVUserHoldSeconds(receipt({ applied_cycle_ms: 20000 }) as never)).toBe(80)
    expect(goalVUserHoldSeconds(receipt({ pacing_applied: false, calibrated_cycle_ms: 20000 }) as never, true)).toBe(80)
    expect(goalVUserHoldSeconds(receipt({ pacing_applied: false, calibrated_cycle_ms: 20000 }) as never, false)).toBe(60)
    expect(goalVUserHoldSeconds(undefined, true)).toBe(60)
  })

  it('reads the held target of a long profile from its window alone', () => {
    // A day of 15 s steps alternating 5 and 10 TPS.
    const points = Array.from({ length: 5760 }, (_, index) => ({ offset_ms: index * 15000, target: index % 2 ? 10 : 5 }))
    const mapping = { ...profile.mappings[0], points }
    expect(trafficProfileHeldTargetAt(mapping as never, 43200, 60)).toBe(10)
    expect(trafficProfileHeldTargetAt({ ...mapping, points: points.map(point => ({ ...point, target: point.offset_ms === 43215000 ? 40 : 5 })) } as never, 43213, 60)).toBe(40)
    expect(trafficProfileHeldTargetAt({ ...mapping, points: points.map(point => ({ ...point, target: point.offset_ms === 43215000 ? 40 : 5 })) } as never, 43290, 60)).toBe(5)
  })

  it('holds the higher target through a dip shorter than the hold and before a rise', () => {
    const mapping = profile.mappings?.[0]
    expect(trafficProfileHeldTargetAt(mapping, 5, 60)).toBe(5)
    // Three seconds before the rise to 10.
    expect(trafficProfileHeldTargetAt(mapping, 12, 60)).toBe(10)
    // In the 5 TPS dip, a minute has not passed since 10.
    expect(trafficProfileHeldTargetAt(mapping, 35, 60)).toBe(10)
    // With a short hold the dip releases.
    expect(trafficProfileHeldTargetAt(mapping, 38, 5)).toBe(5)
  })

  it('draws the VUsers the targets need, not the starting VUsers', () => {
    const goalConfig = { calibration: { groups: { A: receipt() } } } as unknown as GoalConfig
    const plan = plannedGoalVUsers({
      points: rows([0, 10, 15, 30, 45, 60]), preBaselineSeconds: 0, steadySeconds: 60,
      groups: [{ name: 'A' }], trafficProfile: profile, goalConfig,
    })
    expect(plan.sizedGroups).toEqual(['A'])
    expect(plan.unsizedGroups).toEqual([])
    const at = (second: number) => plan.points.find(point => point.second === second)
    expect(at(0)?.group0).toBe(3) // 5 TPS
    expect(at(12)?.group0).toBe(6) // pre-warmed for 10 TPS
    expect(at(30)?.group0).toBe(6) // kept through the dip
    expect(at(60)?.group0).toBe(0) // the load has ended
    expect(plan.peakVUsers).toBe(6)
    expect(at(30)?.total).toBe(6)
  })

  it('keeps starting VUsers above the need until a release, and a start offset', () => {
    const goalConfig = { calibration: { groups: { A: receipt() } } } as unknown as GoalConfig
    // Ten starting VUsers where 10 TPS needs six: no step down lasts the hold, so none are released.
    const held = plannedGoalVUsers({
      points: rows([0, 15, 30, 45, 60]), preBaselineSeconds: 0, steadySeconds: 60,
      groups: [{ name: 'A', vusers: 10 }], trafficProfile: profile, goalConfig,
    })
    expect(held.points.filter(point => point.second < 60).every(point => point.group0 === 10)).toBe(true)
    // A long profile: 10 TPS, then 5 TPS for good. A hold after the fall the group is trimmed to what 5 TPS needs.
    const falling = { ...profile, mappings: [{ group_name: 'A', points: [{ offset_ms: 0, target: 10 }, { offset_ms: 20000, target: 5 }] }] } as unknown as TrafficProfile
    const released = plannedGoalVUsers({
      points: rows([0, 20, 100, 200]), preBaselineSeconds: 0, steadySeconds: 200,
      groups: [{ name: 'A', vusers: 10 }], trafficProfile: falling, goalConfig,
    })
    const at = (second: number) => released.points.find(point => point.second === second)
    expect(at(20)?.group0).toBe(10)
    expect(at(80)?.group0).toBe(3) // 20 s + the 60 s hold
    expect(at(100)?.group0).toBe(3)
    // A fixed-target group that starts 30 s in has no VUsers before then.
    const late = plannedGoalVUsers({
      points: rows([0, 30, 60]), preBaselineSeconds: 0, steadySeconds: 60,
      groups: [{ name: 'A', vusers: 2, start_offset: '30s' }], goalConfig, groupTargets: { A: 10 },
    })
    expect(late.points.find(point => point.second === 0)?.group0).toBe(0)
    expect(late.points.find(point => point.second === 30)?.group0).toBe(6)
  })

  it('keeps the starting VUsers of a group with no calibration', () => {
    const points = rows([0, 30, 60])
    const plan = plannedGoalVUsers({ points, preBaselineSeconds: 0, steadySeconds: 60, groups: [{ name: 'A' }], trafficProfile: profile })
    expect(plan.sizedGroups).toEqual([])
    expect(plan.unsizedGroups).toEqual(['A'])
    expect(plan.points).toBe(points)
    expect(plan.peakVUsers).toBe(2)
  })

  it('sizes a fixed goal target and respects the VUser limit', () => {
    const goalConfig = { max_vusers: 4, calibration: { groups: { A: receipt() } } } as unknown as GoalConfig
    const plan = plannedGoalVUsers({
      points: rows([0, 30, 60]), preBaselineSeconds: 0, steadySeconds: 60,
      groups: [{ name: 'A' }], goalConfig, groupTargets: { A: 20 },
    })
    expect(plan.points.find(point => point.second === 30)?.group0).toBe(4)
  })
})
