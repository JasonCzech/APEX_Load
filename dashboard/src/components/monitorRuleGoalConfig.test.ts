import { expect, it } from 'vitest'
import { validateGoalConfig } from './goalConfigValidation'
import { buildGoalConfigPayload } from './scenarioPayloadUtils'
import type { MonitorRule } from '../types/runMonitoring'

// Provider-pinned monitor rules on a scenario's goal config. Their run-end
// results are shown as metric SLAs (MetricSlaScoreboard); these cases guard
// only how the rules are saved and validated.
const rule: MonitorRule = { source_id: 'source', metric: 'response_time', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 }

it('retains terminal monitor rules in both scenario modes without changing runtime stop policy', () => {
  for (const mode of ['vuser_driven', 'goal_oriented'] as const) {
    expect(buildGoalConfigPayload(mode, { monitor_rules: [rule] })).toEqual({ monitor_rules: [rule] })
    expect(buildGoalConfigPayload(mode, { monitor_rules: [] })).toEqual({ monitor_rules: [] })
  }
  expect(validateGoalConfig({ monitor_rules: [rule] })).toBeNull()
  expect(validateGoalConfig({ monitor_rules: [{ ...rule, metric: '' }] })).toContain('Monitoring criterion 1')
  expect(validateGoalConfig({ monitor_rules: [{ ...rule, threshold: Number.NaN }] })).toContain('Monitoring criterion 1')
  expect(validateGoalConfig({ monitor_rules: [{ ...rule, start_offset_seconds: 100, end_offset_seconds: 90 }] })).toContain('Monitoring criterion 1')
  expect(validateGoalConfig({ monitor_rules: [{ ...rule, dimensions: { node: 123 } as never }] })).toContain('string entity dimensions')
  expect(validateGoalConfig({ monitor_rules: [{ ...rule, dimensions: Object.fromEntries(Array.from({ length: 17 }, (_, i) => [`node_${i}`, '123'])) }] })).toContain('string entity dimensions')
})

it('preserves Prometheus query mode and freshness requirements in run criteria', () => {
  const selected = { ...rule, query_id: 'cpu', evaluation_mode: 'series_points' as const, require_freshness: true }
  expect(validateGoalConfig({ monitor_rules: [selected] })).toBeNull()
  expect(buildGoalConfigPayload('vuser_driven', { monitor_rules: [selected] })).toEqual({ monitor_rules: [selected] })
  expect(validateGoalConfig({ monitor_rules: [{ ...selected, evaluation_mode: 'future' as never }] })).toContain('evaluation mode')
})
