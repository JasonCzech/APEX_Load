import type { MetricsHistoryPoint, TestSummary } from '../../types'
import { plannedThroughputStages } from '../goalTargetComparisonModel'

// The planned/observed load card's planned TPS for a goal or traffic-profile
// run: the targets the run recorded (its real staircase), else the traffic
// profile it replayed, else the goal's target average.

export interface PlannedThroughputStageRow {
  fromSecond: number
  /** Unset: the stage runs to the end of the run. */
  toSecond?: number
  targetTps: number
}

export interface PlannedThroughput {
  source: 'recorded' | 'traffic_profile' | 'goal'
  stages: PlannedThroughputStageRow[]
  averageTps?: number
  peakTps?: number
}

const finite = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value)

function timeWeightedAverage(stages: readonly PlannedThroughputStageRow[]): number | undefined {
  let weight = 0
  let sum = 0
  for (const stage of stages) {
    if (stage.toSecond === undefined) continue
    const span = stage.toSecond - stage.fromSecond
    if (!(span > 0)) continue
    weight += span
    sum += stage.targetTps * span
  }
  if (weight > 0) return sum / weight
  return stages.length ? stages.reduce((total, stage) => total + stage.targetTps, 0) / stages.length : undefined
}

/** A traffic profile's TPS staircase: every mapping's step value summed at each offset. */
function profileStages(profile: NonNullable<TestSummary['traffic_profile']>): PlannedThroughputStageRow[] {
  if (profile.runtime_target !== 'tps') return []
  const offsets = [...new Set(profile.mappings.flatMap(mapping => mapping.points.map(point => point.offset_ms)))].filter(finite).sort((left, right) => left - right)
  const totals = offsets.map(offset => profile.mappings.reduce((total, mapping) => {
    // Step interpolation: the last point at or before the offset holds.
    let value = 0
    for (const point of mapping.points) {
      if (point.offset_ms <= offset && finite(point.target)) value = point.target
    }
    return total + value
  }, 0))
  const stages: PlannedThroughputStageRow[] = []
  offsets.forEach((offset, index) => {
    const last = stages[stages.length - 1]
    if (last && Math.abs(last.targetTps - totals[index]) < 1e-9) return
    if (last) last.toSecond = offset / 1000
    stages.push({ fromSecond: offset / 1000, targetTps: totals[index] })
  })
  return stages
}

export function plannedThroughput(test: Pick<TestSummary, 'scenario_mode' | 'goal_config' | 'traffic_profile'>, history: readonly MetricsHistoryPoint[], originMs?: number): PlannedThroughput | undefined {
  const recorded = plannedThroughputStages(history, originMs)
  if (recorded.length > 0) {
    const stages = recorded.map(stage => ({ ...stage }))
    return { source: 'recorded', stages, averageTps: timeWeightedAverage(stages), peakTps: Math.max(...stages.map(stage => stage.targetTps)) }
  }
  const profile = test.traffic_profile ? profileStages(test.traffic_profile) : []
  if (profile.length > 0) {
    return { source: 'traffic_profile', stages: profile, averageTps: timeWeightedAverage(profile), peakTps: Math.max(...profile.map(stage => stage.targetTps)) }
  }
  const target = test.goal_config?.target_average_tps
  if (test.scenario_mode === 'goal_oriented' && finite(target) && target > 0) {
    return { source: 'goal', stages: [{ fromSecond: 0, targetTps: target }], averageTps: target, peakTps: target }
  }
  return undefined
}
