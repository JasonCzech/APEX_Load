import { describe, expect, expectTypeOf, it } from 'vitest'

import type { JsonSuccessResponseBody } from '../types/generated/openapi'
import type { MetricSLAResult, ResolvedMetricSLA } from '../types/metricSla'
import type { MonitorRule, MonitorRuleResult } from '../types/runMonitoring'
import {
  PROMETHEUS_RULE_COVERAGE_INCOMPLETE_MESSAGE,
  countMetricSlaResults,
  formatMetricSlaCoverage,
  formatMetricSlaValue,
  judgedMetricSlasForReport,
  legacyMetricSlaResult,
  metricSlaCountsText,
  metricSlaFindingSentence,
  metricSlaLiveCountsText,
  metricSlaLiveRows,
  metricSlaLiveStatusLabel,
  metricSlaNotApplicableText,
  metricSlaOriginLabel,
  metricSlaResultsForReport,
  metricSlaResultsFromManifest,
  metricSlaScopeText,
  metricSlaSentence,
  metricSlaSeriesLabel,
  metricSlaSeriesNote,
  metricSlaSeriesSummary,
  metricSlaSeverityLabel,
  metricSlaStatusLabel,
  sortMetricSlaResults,
  truncateMetricSlaText,
} from './metricSlaModel'

function sla(overrides: Partial<ResolvedMetricSLA> = {}): ResolvedMetricSLA {
  return {
    id: 'route-latency',
    family: 'network_latency',
    metric: 'latency_ms',
    unit: 'ms',
    statistic: 'avg',
    comparator: 'lte',
    threshold: 100,
    severity: 'fail',
    enabled: true,
    provenance: 'system_default',
    ...overrides,
  }
}

function result(status: MetricSLAResult['status'], overrides: Partial<MetricSLAResult> = {}): MetricSLAResult {
  return {
    sla: sla({ id: `sla-${status}` }),
    status,
    unit: 'ms',
    series_evaluated: 1,
    series_breached: status === 'fail' || status === 'warning' ? 1 : 0,
    series_not_evaluated: 0,
    coverage_pct: 100,
    message: '',
    ...overrides,
  }
}

describe('metric SLA sentence', () => {
  it.each([
    ['lt', 'Average route latency less than 100 ms'],
    ['lte', 'Average route latency at most 100 ms'],
    ['gt', 'Average route latency greater than 100 ms'],
    ['gte', 'Average route latency at least 100 ms'],
    ['eq', 'Average route latency equal to 100 ms'],
    ['neq', 'Average route latency not equal to 100 ms'],
  ] as const)('words comparator %s', (comparator, expected) => {
    expect(metricSlaSentence(sla({ comparator }))).toBe(expected)
  })

  it.each([
    ['avg', 'Average'],
    ['min', 'Minimum'],
    ['max', 'Maximum'],
    ['sum', 'Total'],
    ['value', 'Value of'], ['time_average', 'Time-weighted average'], ['\u001b[2J', 'Value of'],
  ] as const)('words statistic %s', (statistic, label) => {
    expect(metricSlaSentence(sla({ statistic: statistic as ResolvedMetricSLA['statistic'] }))).toBe(`${label} route latency at most 100 ms`)
  })

  it('names route latency metrics from the catalogue and other metrics by name', () => {
    expect(metricSlaSentence(sla({ metric: 'jitter_ms', comparator: 'lt', threshold: 20 }))).toBe('Average route jitter less than 20 ms')
    expect(metricSlaSentence(sla({ metric: 'probe_success_pct', unit: 'percent', comparator: 'gte', threshold: 99.5 })))
      .toBe('Average route probe success rate at least 99.5%')
    expect(metricSlaSentence(sla({ family: 'monitor', metric: 'cpu_utilization', unit: 'percent', statistic: 'max', comparator: 'lte', threshold: 85 })))
      .toBe('Maximum cpu_utilization at most 85%')
    // A monitor metric that shares a route latency key keeps its own name.
    expect(metricSlaSentence(sla({ family: 'monitor', metric: 'latency_ms' }))).toBe('Average latency_ms at most 100 ms')
  })
})

describe('metric SLA value formatting', () => {
  it('puts the unit after the number, percent without a space, and drops an empty unit', () => {
    expect(formatMetricSlaValue(100, 'ms')).toBe('100 ms')
    expect(formatMetricSlaValue(99.5, 'percent')).toBe('99.5%')
    expect(formatMetricSlaValue(99.5, '%')).toBe('99.5%')
    expect(formatMetricSlaValue(42, '')).toBe('42')
    expect(formatMetricSlaValue(42, undefined)).toBe('42')
    expect(formatMetricSlaValue(0, 'ms')).toBe('0 ms')
  })

  it('rounds like the report: three decimals small, two from 10, none from 1000', () => {
    expect(formatMetricSlaValue(1.23456, 'ms')).toBe('1.235 ms')
    expect(formatMetricSlaValue(12.3456, 'ms')).toBe('12.35 ms')
    expect(formatMetricSlaValue(1234.56, 'ms')).toBe('1235 ms')
  })

  it('shows a dash for a missing or non-finite value', () => {
    expect(formatMetricSlaValue(undefined, 'ms')).toBe('—')
    expect(formatMetricSlaValue(null, 'ms')).toBe('—')
    expect(formatMetricSlaValue(Number.NaN, 'ms')).toBe('—')
  })

  it('formats coverage with two decimals', () => {
    expect(formatMetricSlaCoverage(100)).toBe('100.00%')
    expect(formatMetricSlaCoverage(0.001)).toBe('<0.01%')
    expect(formatMetricSlaCoverage(undefined)).toBe('0.00%')
  })
})

describe('metric SLA labels', () => {
  it('labels status, severity and origin', () => {
    expect(['pass', 'fail', 'warning', 'not_evaluated', 'not_applicable', 'bogus'].map(metricSlaStatusLabel))
      .toEqual(['Pass', 'Fail', 'Warn', 'Not evaluated', 'Not applicable', 'Not evaluated'])
    expect(metricSlaSeverityLabel('fail')).toBe('Fail the run')
    expect(metricSlaSeverityLabel('warning')).toBe('Warning only')
    expect(metricSlaOriginLabel({ sla: sla({ provenance: 'system_default' }) })).toBe('System default')
    expect(metricSlaOriginLabel({ sla: sla({ provenance: 'scenario_override' }) })).toBe('Overridden in this scenario')
    expect(metricSlaOriginLabel({ sla: sla({ provenance: 'scenario' }) })).toBe('Scenario')
    expect(metricSlaOriginLabel({ sla: sla({ provenance: 'scenario' }), legacy: true })).toBe('Provider-pinned')
  })

  it('describes scope and series', () => {
    expect(metricSlaScopeText(sla())).toBe('')
    expect(metricSlaScopeText(sla({ source_id: 'prom-1', pack: 'prometheus', dimensions: { pod: 'api', node: 'n1' } })))
      .toBe('Source prom-1 · Pack prometheus · Filter node=n1, pod=api')
    expect(metricSlaSeriesLabel({ status: 'pass', coverage_pct: 100, samples: 3, source_id: 's1', source_name: 'Prod Prometheus', dimensions: { target: 'api' } }))
      .toBe('Prod Prometheus · target=api')
    expect(metricSlaSeriesLabel({ status: 'pass', coverage_pct: 100, samples: 3 })).toBe('All samples')
  })

  it('summarises series counts and the truncation note', () => {
    expect(metricSlaSeriesSummary(result('fail', { series_evaluated: 4, series_breached: 1 }))).toBe('1 of 4 breached')
    expect(metricSlaSeriesSummary(result('fail', { series_evaluated: 4, series_breached: 1, series_not_evaluated: 2 }))).toBe('1 of 4 breached (2 not evaluated)')
    expect(metricSlaSeriesSummary(result('not_evaluated', { series_evaluated: 0, series_not_evaluated: 2 }))).toBe('None evaluated')
    expect(metricSlaSeriesSummary(result('not_evaluated', { series_evaluated: 0 }))).toBe('No series')
    const series = Array.from({ length: 20 }, () => ({ status: 'pass' as const, coverage_pct: 100, samples: 1 }))
    expect(metricSlaSeriesNote(result('pass', { series, series_truncated: true, series_evaluated: 140, series_not_evaluated: 3 })))
      .toBe('Showing the 20 worst of 143 series.')
    expect(metricSlaSeriesNote(result('pass', { series, series_evaluated: 20 }))).toBe('')
  })
})

describe('metric SLA order and counts', () => {
  it('sorts fail, warning, not evaluated, pass and keeps the controller order within a status', () => {
    const list = [result('pass', { message: 'p1' }), result('not_evaluated'), result('warning'), result('fail', { message: 'f1' }), result('pass', { message: 'p2' }), result('fail', { message: 'f2' })]
    expect(sortMetricSlaResults(list).map(item => `${item.status}${item.message}`))
      .toEqual(['failf1', 'failf2', 'warning', 'not_evaluated', 'passp1', 'passp2'])
  })

  it('counts by status and words the rail summary and the findings sentence', () => {
    const counts = countMetricSlaResults([result('fail'), result('warning'), ...Array.from({ length: 4 }, () => result('pass')), result('not_applicable')])
    expect(counts).toEqual({ total: 7, failed: 1, warned: 1, notEvaluated: 0, passed: 4, notApplicable: 1 })
    expect(metricSlaCountsText(counts)).toBe('1 failed · 1 warning · 4 passed')
    expect(metricSlaFindingSentence(counts)).toBe('Metric SLAs: 1 failed and 1 breached a warning limit.')
    expect(metricSlaFindingSentence(countMetricSlaResults([result('not_evaluated'), result('pass')]))).toBe('Metric SLAs: 1 could not be evaluated.')
    expect(metricSlaFindingSentence(countMetricSlaResults([result('pass'), result('not_applicable')]))).toBe('')
    // A warning-severity SLA that was not evaluated is still named; it just never blocks the verdict.
    const thinWarning = result('not_evaluated')
    thinWarning.sla = { ...thinWarning.sla, severity: 'warning' }
    const thin = countMetricSlaResults([thinWarning, result('not_evaluated'), result('pass')])
    expect(thin.notEvaluated).toBe(2)
    expect(metricSlaFindingSentence(thin)).toBe('Metric SLAs: 2 could not be evaluated.')
    expect(metricSlaFindingSentence(countMetricSlaResults([thinWarning, result('pass')]))).toBe('Metric SLAs: 1 could not be evaluated.')
  })

  it('words the not-applicable footer for one, many and mixed origins', () => {
    const na = (provenance: ResolvedMetricSLA['provenance']) => result('not_applicable', { sla: sla({ provenance }) })
    expect(metricSlaNotApplicableText([result('pass')])).toBe('')
    expect(metricSlaNotApplicableText([na('system_default')])).toBe('1 system default did not apply to this run')
    expect(metricSlaNotApplicableText([na('system_default'), na('system_default'), na('system_default')])).toBe('3 system defaults did not apply to this run')
    expect(metricSlaNotApplicableText([na('scenario_override')])).toBe('1 metric SLA did not apply to this run')
    expect(metricSlaNotApplicableText([na('system_default'), na('scenario_override')])).toBe('2 metric SLAs did not apply to this run')
  })
})

describe('legacy monitor rule projection', () => {
  const rule: MonitorRule = { source_id: 'prom', metric: 'cpu', unit: 'percent', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'warning', min_coverage_pct: 95, start_offset_seconds: 30, end_offset_seconds: 600, dimensions: { node: 'a' } }

  it('projects a rule result the way the controller does', () => {
    const legacy: MonitorRuleResult = { rule, status: 'warning', observed: 91.2, coverage_pct: 97, eligible_buckets: 12, message: 'breached' }
    const projected = legacyMetricSlaResult(1, legacy)
    expect(projected).toMatchObject({
      sla: { id: 'provider-pinned:2', family: 'monitor', metric: 'cpu', unit: 'percent', source_id: 'prom', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'warning', min_coverage_pct: 95, start_offset_seconds: 30, end_offset_seconds: 600, enabled: true, provenance: 'scenario', dimensions: { node: 'a' } },
      status: 'warning', observed: 91.2, unit: 'percent', series_evaluated: 1, series_breached: 1, series_not_evaluated: 0, coverage_pct: 97, message: 'breached', legacy: true,
      series: [{ source_id: 'prom', status: 'warning', observed: 91.2, coverage_pct: 97, samples: 12, message: 'breached', dimensions: { node: 'a' } }],
    })
    expect(metricSlaSentence(projected.sla)).toBe('Average cpu at most 80%')
    expect(metricSlaOriginLabel(projected)).toBe('Provider-pinned')
  })

  it('reads the coverage guard message and unknown statuses as not evaluated', () => {
    const guarded = legacyMetricSlaResult(0, { rule, status: 'warning', coverage_pct: 40, eligible_buckets: 2, message: PROMETHEUS_RULE_COVERAGE_INCOMPLETE_MESSAGE })
    expect(guarded).toMatchObject({ status: 'not_evaluated', series_evaluated: 0, series_breached: 0, series_not_evaluated: 1 })
    expect(legacyMetricSlaResult(0, { rule, status: 'not_applicable', coverage_pct: 0, eligible_buckets: 0, message: '' }).status).toBe('not_evaluated')
    expect(legacyMetricSlaResult(0, { rule, status: 'pass', observed: 0, coverage_pct: 100, eligible_buckets: 3, message: 'met' }))
      .toMatchObject({ status: 'pass', observed: 0, series_evaluated: 1, series_breached: 0 })
    expect(legacyMetricSlaResult(0, { rule: { ...rule, severity: '' as never }, status: 'fail', coverage_pct: 100, eligible_buckets: 3, message: '' }).sla.severity).toBe('fail')
  })

  it('lists provider-pinned rules first, then metric SLAs, and prefers the report list', () => {
    const real = result('pass')
    const manifest = { monitor_rule_results: [{ rule, status: 'fail', observed: 99, coverage_pct: 100, eligible_buckets: 4, message: 'breached' }], metric_sla_results: [real] }
    const fromManifest = metricSlaResultsFromManifest(manifest)
    expect(fromManifest.map(item => item.sla.id)).toEqual(['provider-pinned:1', real.sla.id])
    expect(metricSlaResultsFromManifest(undefined)).toEqual([])
    expect(metricSlaResultsForReport({ manifest: manifest as never })).toEqual(fromManifest)
    expect(metricSlaResultsForReport({ manifest: manifest as never, metric_sla_results: [real] })).toEqual([real])
    expect(metricSlaResultsForReport({ manifest: manifest as never, interval_scope: { from: '2026-05-12T20:00:00Z' } })).toEqual([])
    expect(metricSlaResultsForReport(null)).toEqual([])
  })
})

describe('metric SLA contract', () => {
  it('keeps the hand-narrowed result keys in step with the generated report contract', () => {
    type Generated = NonNullable<NonNullable<JsonSuccessResponseBody<'handleGetRunArchiveReport', '200'>>['metric_sla_results']>[number]
    expectTypeOf<keyof MetricSLAResult>().toEqualTypeOf<keyof Generated>()
    expectTypeOf<keyof MetricSLAResult['sla']>().toEqualTypeOf<keyof Generated['sla']>()
    expect(true).toBe(true)
  })
})

describe('metric SLA parity with the controller', () => {
  it('rounds halves away from zero, never prints -0 and keeps plain notation', () => {
    expect(formatMetricSlaValue(-1234.5, 'ms')).toBe('-1235 ms')
    expect(formatMetricSlaValue(-0.0005, '')).toBe('-0.001')
    expect(formatMetricSlaValue(-0.0004, '')).toBe('0')
    expect(formatMetricSlaValue(1e21, '')).toBe('1000000000000000000000')
    // Go prints the shortest round-trip digits padded with zeros, not the exact binary expansion.
    expect(formatMetricSlaValue(1e23, '')).toBe('100000000000000000000000')
    expect(formatMetricSlaValue(-2.5e22, 'ms')).toBe('-25000000000000000000000 ms')
    expect(formatMetricSlaValue(1.2345678901234567e30, '')).toBe('1234567890123456700000000000000')
  })

  it('truncates long names the way the export does', () => {
    const long = 'm'.repeat(200)
    const sentence = metricSlaSentence({ statistic: 'avg', family: 'monitor', metric: long, comparator: 'lte', threshold: 1, unit: '' })
    expect(sentence).toBe(`Average ${'m'.repeat(127)}… at most 1`)
    expect(truncateMetricSlaText('abc', 3)).toBe('abc')
  })
})

describe('live preview wording', () => {
  const base = { id: 'a', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default' } as ResolvedMetricSLA
  const judged = (sla: ResolvedMetricSLA, status: MetricSLAResult['status']) => ({ sla, status, unit: sla.unit, series_evaluated: 1, series_breached: 0, series_not_evaluated: 0, coverage_pct: 100, message: '' } as MetricSLAResult)

  it('labels each status as provisional', () => {
    expect(['pass', 'fail', 'warning', 'not_evaluated', 'not_applicable', undefined].map(metricSlaLiveStatusLabel)).toEqual([
      'Within limit so far', 'Breaching so far', 'Warning so far', 'Not enough data yet', 'Not applicable', 'Not enough data yet',
    ])
  })

  it('summarises only the statuses that occurred', () => {
    expect(metricSlaLiveCountsText({ total: 4, failed: 1, warned: 0, notEvaluated: 1, passed: 2, notApplicable: 0 })).toBe('1 breaching · 1 not enough data · 2 within limit')
    expect(metricSlaLiveCountsText({ total: 3, failed: 0, warned: 2, notEvaluated: 0, passed: 0, notApplicable: 1 })).toBe('2 warnings')
    expect(metricSlaLiveCountsText({ total: 1, failed: 0, warned: 0, notEvaluated: 0, passed: 0, notApplicable: 1 })).toBe('1 not applicable')
  })

  it('gives every frozen SLA a row, worst first, with a placeholder until it is judged', () => {
    const second = { ...base, id: 'b' }
    const third = { ...base, id: 'c' }
    const rows = metricSlaLiveRows([base, second, third], [judged(second, 'pass'), judged(third, 'fail')])
    expect(rows.map(row => [row.sla.id, row.status])).toEqual([['c', 'fail'], ['a', 'not_evaluated'], ['b', 'pass']])
    expect(rows[1]).toMatchObject({ series_evaluated: 0, series_not_evaluated: 0, unit: 'ms' })
    expect(metricSlaLiveRows([], [])).toEqual([])
  })

  it('lists the SLAs that judged a finished run, leaving out the ones that did not apply', () => {
    const skipped = { ...base, id: 'skip' }
    expect(judgedMetricSlasForReport({ metric_sla_results: [judged(base, 'pass'), judged(skipped, 'not_applicable')] } as never).map(sla => sla.id)).toEqual(['a'])
    expect(judgedMetricSlasForReport(undefined)).toEqual([])
  })
})
