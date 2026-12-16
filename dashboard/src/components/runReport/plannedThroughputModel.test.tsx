import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import type { MetricsHistoryPoint, TestSummary } from '../../types'
import { plannedThroughput } from './plannedThroughputModel'
import { PlannedThroughputSummary } from './RunExecutionDetails'

const START = 1_700_000_000_000
const point = (second: number, values: Partial<MetricsHistoryPoint>): MetricsHistoryPoint => ({
  time: `t${second}`, timestampMs: START + second * 1000, vusers: 4, tps: 5, avgMs: null, errorPct: null, p50: null, p90: null, p99: null, ...values,
})

describe('plannedThroughput', () => {
  it('reads the staircase the run recorded', () => {
    const history = Array.from({ length: 30 }, (_, second) => point(second, { targetTps: second < 20 ? 10 : 40 }))
    const plan = plannedThroughput({ scenario_mode: 'goal_oriented' }, history, START)
    expect(plan).toMatchObject({ source: 'recorded', peakTps: 40, stages: [{ fromSecond: 0, toSecond: 20, targetTps: 10 }, { fromSecond: 20, toSecond: 29, targetTps: 40 }] })
    expect(plan?.averageTps).toBeCloseTo((10 * 20 + 40 * 9) / 29)
    const html = renderToStaticMarkup(<PlannedThroughputSummary plan={plan!} />)
    expect(html).toContain('Planned throughput')
    expect(html).toContain('the targets the run recorded')
    expect(html).toContain('<td>40.0</td>')
  })

  it('falls back to the traffic profile, then the goal target, and is absent for a VUser run', () => {
    const profile = {
      runtime_target: 'tps',
      mappings: [
        { group_name: 'a', points: [{ offset_ms: 0, target: 5 }, { offset_ms: 60_000, target: 10 }] },
        { group_name: 'b', points: [{ offset_ms: 0, target: 1 }, { offset_ms: 30_000, target: 1 }] },
      ],
    } as unknown as TestSummary['traffic_profile']
    expect(plannedThroughput({ traffic_profile: profile }, [])).toMatchObject({
      source: 'traffic_profile',
      stages: [{ fromSecond: 0, toSecond: 60, targetTps: 6 }, { fromSecond: 60, targetTps: 11 }],
      averageTps: 6,
      peakTps: 11,
    })
    expect(plannedThroughput({ scenario_mode: 'goal_oriented', goal_config: { target_average_tps: 25 } as TestSummary['goal_config'] }, [])).toMatchObject({ source: 'goal', averageTps: 25 })
    expect(plannedThroughput({}, [point(0, {})])).toBeUndefined()
  })
})
