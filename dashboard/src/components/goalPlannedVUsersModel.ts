import type { GoalConfig, TrafficProfile, TrafficProfileMapping } from '../types'
import type { GoalGroupCalibration } from '../types/goals'
import { parseDurationToSeconds } from '../utils/timeUtils'
import { trafficProfileMappingForGroup, trafficProfileTargetAt } from './trafficProfilePreviewModel'

// The controller's own sizing rules (pkg/api goalVUsersForTPS and
// trafficProfileHeldTarget): a warm reserve over what the rate needs, VUsers
// added a few seconds before a rise and kept for a hold after a fall.
const WARM_RESERVE = 0.12
const PREWARM_LEAD_SECONDS = 3
const VUSER_HOLD_SECONDS = 60
const VUSER_HOLD_CYCLES = 4

/**
 * The transactions per second one VUser of a calibrated group attempts; 0
 * when not known. A receipt a run has not applied yet (the worksheet's, or a
 * scenario's stored one) is read at its calibrated cycle when the run will
 * pace the group to it (willPace), as the run then sizes the group.
 */
export function goalPerVUserTps(receipt: GoalGroupCalibration | undefined, willPace = false): number {
  if (!receipt || receipt.deferred || !(receipt.transactions_per_iter > 0)) return 0
  if (receipt.pacing_applied) {
    return Number(receipt.applied_cycle_ms) > 0 ? receipt.transactions_per_iter * 1000 / Number(receipt.applied_cycle_ms) : 0
  }
  if (willPace && receipt.calibrated_cycle_ms > 0 && !receipt.pacing_skipped_reason) {
    return receipt.transactions_per_iter * 1000 / receipt.calibrated_cycle_ms
  }
  return receipt.step1_iter_ms > 0 ? receipt.transactions_per_iter * 1000 / receipt.step1_iter_ms : 0
}

/** The VUsers the controller gives a group for a target at a per-VUser rate; 0 when either is unknown. */
export function goalVUsersForTps(targetTps: number, perVUserTps: number): number {
  if (!(targetTps > 0) || !(perVUserTps > 0)) return 0
  return Math.max(1, Math.ceil(targetTps / perVUserTps * (1 + WARM_RESERVE) - 1e-9))
}

/**
 * How long a profile group keeps its VUsers after its target falls, in
 * seconds: longer for a group paced at a long cycle. A receipt a run has not
 * applied yet counts at its calibrated cycle when the run will pace to it.
 */
export function goalVUserHoldSeconds(receipt: GoalGroupCalibration | undefined, willPace = false): number {
  let cycle = 0
  if (receipt?.pacing_applied) cycle = Number(receipt.applied_cycle_ms)
  else if (willPace && receipt && !receipt.deferred && !receipt.pacing_skipped_reason) cycle = Number(receipt.calibrated_cycle_ms)
  return cycle > 0 ? Math.max(VUSER_HOLD_SECONDS, VUSER_HOLD_CYCLES * cycle / 1000) : VUSER_HOLD_SECONDS
}

/**
 * The target a profile group's VUsers are sized for at an elapsed second: the
 * highest in force from a hold before it to the pre-warm lead after it.
 */
export function trafficProfileHeldTargetAt(mapping: TrafficProfileMapping | undefined, elapsedSeconds: number, holdSeconds: number): number {
  const from = elapsedSeconds - holdSeconds
  const to = elapsedSeconds + PREWARM_LEAD_SECONDS
  const points = mapping?.points || []
  let held = Math.max(trafficProfileTargetAt(mapping, Math.max(0, from)), trafficProfileTargetAt(mapping, elapsedSeconds))
  // The first point after the window's start; only the window is scanned.
  let low = 0
  let high = points.length
  while (low < high) {
    const middle = (low + high) >> 1
    if (points[middle].offset_ms / 1000 > from) high = middle
    else low = middle + 1
  }
  for (let index = low; index < points.length; index++) {
    if (points[index].offset_ms / 1000 > to) break
    held = Math.max(held, Math.max(0, Number(points[index].target) || 0))
  }
  return held
}

export interface PlannedGoalVUsersInput {
  points: Array<Record<string, number>>
  preBaselineSeconds: number
  steadySeconds: number
  groups: Array<{ name?: string; vusers?: number; start_offset?: string; role?: string }>
  trafficProfile?: TrafficProfile
  goalConfig?: GoalConfig
  /** Each group's fixed target, for a goal run without a TPS profile. */
  groupTargets?: Record<string, number | undefined>
}

export interface PlannedGoalVUsers {
  /** The plan's points with each sized group's VUsers replaced by what its target needs. */
  points: Array<Record<string, number>>
  /** Groups with a target whose VUsers could be planned (a rate is known). */
  sizedGroups: string[]
  /** Groups with a target and no known rate: drawn at their starting VUsers. */
  unsizedGroups: string[]
  peakVUsers: number
}

/**
 * A goal run's planned VUsers: for each group with a TPS target and a
 * calibrated rate, the VUsers the controller sizes it to through the run. A
 * group with a target and no calibration keeps its starting VUsers, since
 * the controller sizes it from what it measures once the run is under way.
 *
 * The controller only ever adds VUsers, except that a profile releases
 * those a fallen target no longer needs a hold later. So a group that
 * starts with more than its target needs keeps them until such a release,
 * and for the whole run when its target is fixed. The run's max_vusers
 * bounds the total.
 */
export function plannedGoalVUsers(input: PlannedGoalVUsersInput): PlannedGoalVUsers {
  const { preBaselineSeconds, steadySeconds, groups, trafficProfile, goalConfig } = input
  const profileTps = trafficProfile?.runtime_target === 'tps'
  const receipts = goalConfig?.calibration?.groups || {}
  const calibrating = Boolean(goalConfig?.calibration) && goalConfig?.calibration?.pre_run_mode !== 'disabled'
  const willPace = calibrating && goalConfig?.calibration?.apply_cycle_pacing !== false
  const maxVUsers = Number(goalConfig?.max_vusers) > 0 ? Number(goalConfig?.max_vusers) : Infinity
  const plans = groups.map((group, index) => {
    const name = group.name || ''
    const mapping = profileTps ? trafficProfileMappingForGroup(trafficProfile, name) : undefined
    const fixed = mapping ? undefined : Number(input.groupTargets?.[name]) || 0
    if (!mapping && !(Number(fixed) > 0)) return undefined
    const receipt = receipts[name]
    const rate = goalPerVUserTps(receipt, willPace)
    if (group.role === 'observer') return undefined
    return {
      index, name, mapping, fixed, rate,
      hold: goalVUserHoldSeconds(calibrating ? receipt : undefined, willPace),
      starting: Math.max(0, Math.round(Number(group.vusers) || 0)),
      startOffset: mapping ? 0 : parseDurationToSeconds(group.start_offset),
      current: 0,
      held: 0,
    }
  }).filter((plan): plan is NonNullable<typeof plan> => plan !== undefined)
  const sized = plans.filter(plan => plan.rate > 0)
  const unsizedGroups = plans.filter(plan => !(plan.rate > 0)).map(plan => plan.name)
  if (!sized.length) {
    const peak = input.points.reduce((max, point) => Math.max(max, Number(point.total) || 0), 0)
    return { points: input.points, sizedGroups: [], unsizedGroups, peakVUsers: peak }
  }

  // The plan changes where the held target does: the lead before a rise and
  // the hold after a fall. Rows are added there, carrying the row before.
  const seconds = new Set(input.points.map(point => point.second))
  const loadEnd = preBaselineSeconds + steadySeconds
  for (const plan of sized) {
    for (const point of plan.mapping?.points || []) {
      const offset = point.offset_ms / 1000
      for (const second of [offset - PREWARM_LEAD_SECONDS, offset + plan.hold]) {
        if (second > 0 && second < steadySeconds) seconds.add(preBaselineSeconds + second)
      }
    }
  }
  const source = [...input.points].sort((left, right) => left.second - right.second)
  let cursor = 0
  let peakVUsers = 0
  const points = [...seconds].sort((left, right) => left - right).map(second => {
    while (cursor + 1 < source.length && source[cursor + 1].second <= second) cursor++
    const row: Record<string, number> = { ...source[cursor], second }
    const loadSecond = second - preBaselineSeconds
    const loading = second >= preBaselineSeconds && second < loadEnd
    for (const plan of sized) {
      const key = `group${plan.index}`
      const before = Number(row[key]) || 0
      const running = loading && loadSecond >= plan.startOffset
      // A profile target of zero suspends the group.
      const suspended = Boolean(plan.mapping) && !(trafficProfileTargetAt(plan.mapping, loadSecond) > 0)
      let planned = 0
      if (running && !suspended) {
        const held = plan.mapping ? trafficProfileHeldTargetAt(plan.mapping, loadSecond, plan.hold) : Number(plan.fixed)
        const need = goalVUsersForTps(held, plan.rate)
        // Starting VUsers stay until a release; a release trims to the need.
        const carried = plan.current > 0 ? plan.current : plan.starting
        planned = held < plan.held ? need : Math.max(carried, need)
        plan.held = held
      } else {
        plan.held = 0
      }
      plan.current = planned
      row[key] = planned
      row.total = (Number(row.total) || 0) - before + planned
    }
    // max_vusers bounds the run: the sized groups give up what is over it.
    let over = (Number(row.total) || 0) - maxVUsers
    for (const plan of [...sized].reverse()) {
      if (!(over > 0)) break
      const key = `group${plan.index}`
      const cut = Math.min(over, Number(row[key]) || 0)
      row[key] = (Number(row[key]) || 0) - cut
      row.total = (Number(row.total) || 0) - cut
      over -= cut
    }
    peakVUsers = Math.max(peakVUsers, Number(row.total) || 0)
    return row
  })
  return { points, sizedGroups: sized.map(plan => plan.name), unsizedGroups, peakVUsers }
}
