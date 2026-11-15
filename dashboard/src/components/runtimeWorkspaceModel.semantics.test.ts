import { describe, expect, it } from 'vitest'

import type { ScriptConfig } from '../types/scripts'
import { canonicalWorkloadModel, effectiveThinkTimeLabel, runtimeTimingIssueEntries } from './runtimeWorkspaceModel'

/** The timing issue messages the Author view lists for a config. */
const runtimeTimingIssues = (config: ScriptConfig): string[] => runtimeTimingIssueEntries(config).map(issue => issue.message)

const config = (extra: Partial<ScriptConfig>): ScriptConfig => ({ base_url: '', ...extra }) as ScriptConfig

describe('runtimeTimingIssues runtime semantics', () => {
  it('reads the think-time type as the engine does: any case, any type with a maximum', () => {
    expect(runtimeTimingIssues(config({ think_time: { type: 'Uniform', min_ms: 6000, max_ms: 2000 } })))
      .toEqual(['Maximum think time must be at least the minimum think time.'])
    expect(runtimeTimingIssues(config({ think_time: { type: ' NORMAL ', mean_ms: 3000, min_ms: 6000, max_ms: 2000 } })))
      .toEqual(['Maximum think time must be at least the minimum think time.'])
    // DSL validation rejects min_ms > max_ms > 0 for every type.
    expect(runtimeTimingIssues(config({ think_time: { type: 'fixed', mean_ms: 3000, min_ms: 6000, max_ms: 2000 } })))
      .toEqual(['Maximum think time must be at least the minimum think time.'])
    expect(runtimeTimingIssues(config({ think_time: { type: 'Exponential', mean_ms: 3000, min_ms: 6000, max_ms: 2000 } })))
      .toEqual(['Cap base must be at least the minimum think time.'])
  })

  it('labels an empty think-time type as no delay, since the engine samples nothing for it', () => {
    expect(effectiveThinkTimeLabel(config({ think_time: { type: '', mean_ms: 3000 } }))).toBe('No think-time delay')
    expect(effectiveThinkTimeLabel(config({ think_time: { type: 'Uniform', min_ms: 1000, max_ms: 2000 } }))).toBe('Uniform · 1000–2000 ms (1–2 s) × 1')
    expect(effectiveThinkTimeLabel(config({ think_time: { type: '', distribution: 'exponential', mean_ms: 3000 } }))).toBe('Exponential · 3000 ms (3 s) × 1')
  })

  it('rejects an exponential minimum above max_ms, matching DSL validation (not the 4x engine cap)', () => {
    // validate.go rejects min_ms > max_ms for any type when max_ms > 0.
    expect(runtimeTimingIssues(config({ think_time: { type: 'exponential', mean_ms: 3000, min_ms: 6000, max_ms: 2000 } })))
      .toEqual(['Cap base must be at least the minimum think time.'])
    expect(runtimeTimingIssues(config({ think_time: { type: 'uniform', distribution: 'exponential', mean_ms: 3000, min_ms: 6000, max_ms: 2000 } as ScriptConfig['think_time'] })))
      .toEqual(['Cap base must be at least the minimum think time.'])
    expect(runtimeTimingIssues(config({ think_time: { type: 'exponential', mean_ms: 3000, min_ms: 2000, max_ms: 2000 } }))).toEqual([])
    expect(runtimeTimingIssues(config({ think_time: { type: 'exponential', mean_ms: 3000, min_ms: 6000 } }))).toEqual([])
    expect(runtimeTimingIssues(config({ think_time: { type: 'uniform', min_ms: 6000, max_ms: 2000 } })))
      .toEqual(['Maximum think time must be at least the minimum think time.'])
  })

  it('flags gamma arrivals without a burstiness in (0, 1000], matching DSL validation', () => {
    const gamma = (burstiness?: number) => config({ pacing: { type: 'tps', tps: 5, arrival_process: 'gamma', burstiness } })
    const issue = 'Gamma arrivals need a burstiness above 0 and at most 1000.'
    expect(runtimeTimingIssues(gamma(undefined))).toContain(issue)
    expect(runtimeTimingIssues(gamma(0))).toContain(issue)
    expect(runtimeTimingIssues(gamma(1001))).toContain(issue)
    expect(runtimeTimingIssues(gamma(1))).not.toContain(issue)
    expect(runtimeTimingIssues(config({ pacing: { type: 'tps', tps: 5, arrival_process: 'poisson' } }))).not.toContain(issue)
  })

  it('canonicalizes workload_model like dsl.CanonicalWorkloadModel', () => {
    expect(canonicalWorkloadModel(undefined)).toBe('closed')
    expect(canonicalWorkloadModel('  ')).toBe('closed')
    expect(canonicalWorkloadModel(' Open ')).toBe('open')
    expect(canonicalWorkloadModel('CLOSED')).toBe('closed')
    expect(runtimeTimingIssues(config({ run_logic: { workload_model: 'Open' }, pacing: { type: 'none' } })))
      .toContain('Open arrival-rate requires TPS pacing and a target greater than zero.')
    expect(runtimeTimingIssues(config({ run_logic: { workload_model: 'Closed', termination_mode: 'iterations', iterations: 3 } }))).toEqual([])
  })
})
