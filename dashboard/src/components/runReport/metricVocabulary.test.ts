import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../types'
import {
  formatMetric, METRIC_IDS, metricLabel, metricSlaStatusKind, metricUnit, SLA_SCOREBOARD_LABEL, SLA_STATUS_KINDS,
  slaRowStatusKey, slaRowStatusKind, slaRowStatusLabel, slaStatusLabel, slaStatusText, type MetricId, type MetricLabelForm,
} from './metricVocabulary'
import { MISSING_VALUE } from './reportPresentation'
import { buildReportKpis, formatMs, formatMsValue, formatNumber, formatPct } from './runReportModel'

const source = import.meta.glob<string>('./metricVocabulary.ts', { query: '?raw', import: 'default', eager: true })['./metricVocabulary.ts']

const FORMS: MetricLabelForm[] = ['tile', 'column', 'axis', 'sentence']

// The numbers are written in the viewer's locale; these read them back the same way.
const fixed = (value: number, digits: number) => value.toLocaleString(undefined, { minimumFractionDigits: digits, maximumFractionDigits: digits })

describe('metric vocabulary', () => {
  it('is a closed table whose one import is the server SLA vocabulary', () => {
    expect(source.match(/^\s*import\s.*$/gm)).toEqual(["import { REPORT_SLA_STATUS_VOCABULARY } from '../../types/generated/reportBlockCatalog'"])
    expect(METRIC_IDS).toEqual([
      'throughput', 'throughputPeak', 'throughputAverage', 'throughputTarget',
      'avgResponseTime', 'p50', 'p90', 'p95', 'p99',
      'count', 'errorRate', 'vusers', 'vusersPeak', 'vusersConfigured',
    ])
  })

  it('gives every id all four forms', () => {
    for (const id of METRIC_IDS) {
      for (const form of FORMS) {
        const label = metricLabel(id, form)
        expect(label, `${id} ${form}`).toBeTruthy()
        expect(label, `${id} ${form}`).toBe(label.trim())
      }
      // A unit, when there is one, is on the column and the axis and nowhere else.
      const unit = metricUnit(id)
      expect(metricLabel(id, 'tile')).not.toContain('(')
      expect(metricLabel(id, 'sentence')).not.toContain('(')
      expect(metricLabel(id, 'column').endsWith(`(${unit})`)).toBe(Boolean(unit))
      expect(metricLabel(id, 'axis').endsWith(`(${unit})`)).toBe(Boolean(unit))
    }
  })

  it.each<[MetricId, string, string, string, string]>([
    ['throughput', 'Throughput', 'Throughput (/s)', 'Throughput (/s)', 'throughput'],
    ['throughputPeak', 'Peak throughput', 'Peak throughput (/s)', 'Peak throughput (/s)', 'peak throughput'],
    ['throughputAverage', 'Run average throughput', 'Run average throughput (/s)', 'Run average throughput (/s)', 'run average throughput'],
    ['throughputTarget', 'Throughput target', 'Throughput target (/s)', 'Throughput target (/s)', 'throughput target'],
    ['avgResponseTime', 'Avg response time', 'Avg response time (ms)', 'Avg response time (ms)', 'avg response time'],
    ['p50', 'P50 response time', 'P50 (ms)', 'P50 response time (ms)', 'P50 response time'],
    ['p90', 'P90 response time', 'P90 (ms)', 'P90 response time (ms)', 'P90 response time'],
    ['p95', 'P95 response time', 'P95 (ms)', 'P95 response time (ms)', 'P95 response time'],
    ['p99', 'P99 response time', 'P99 (ms)', 'P99 response time (ms)', 'P99 response time'],
    ['count', 'Count', 'Count', 'Count', 'count'],
    ['errorRate', 'Error rate', 'Error rate (%)', 'Error rate (%)', 'error rate'],
    ['vusers', 'VUsers', 'VUsers', 'VUsers', 'VUsers'],
    ['vusersPeak', 'Peak VUsers', 'Peak VUsers', 'Peak VUsers', 'peak VUsers'],
    ['vusersConfigured', 'Configured VUsers', 'Configured VUsers', 'Configured VUsers', 'configured VUsers'],
  ])('labels %s', (id, tile, column, axis, sentence) => {
    expect(FORMS.map(form => metricLabel(id, form))).toEqual([tile, column, axis, sentence])
  })

  it('names the SLA table once', () => {
    expect(SLA_SCOREBOARD_LABEL).toBe('SLA scoreboard')
  })

  it.each<[MetricId, number, string, string]>([
    // Throughput: one decimal from 1/s, two below it, and never zero for a rate that is not.
    ['throughput', 83.84, `${fixed(83.8, 1)} /s`, fixed(83.8, 1)],
    ['throughputTarget', 1250, `${fixed(1250, 1)} /s`, fixed(1250, 1)],
    ['throughputAverage', 1, `${fixed(1, 1)} /s`, fixed(1, 1)],
    ['throughputAverage', 0.996, `${fixed(1, 2)} /s`, fixed(1, 2)],
    ['throughputAverage', 0.5, `${fixed(0.5, 2)} /s`, fixed(0.5, 2)],
    ['throughputAverage', 0.04, `${fixed(0.04, 2)} /s`, fixed(0.04, 2)],
    ['throughputPeak', 0.01, `${fixed(0.01, 2)} /s`, fixed(0.01, 2)],
    ['throughputPeak', 0.004, `<${fixed(0.01, 2)} /s`, `<${fixed(0.01, 2)}`],
    ['throughput', 0, `${fixed(0, 2)} /s`, fixed(0, 2)],
    // Response time: whole milliseconds from 100 ms, one decimal below.
    ['avgResponseTime', 99.94, `${fixed(99.9, 1)} ms`, fixed(99.9, 1)],
    ['p50', 100, `${fixed(100, 0)} ms`, fixed(100, 0)],
    ['p95', 1006.4, `${fixed(1006, 0)} ms`, fixed(1006, 0)],
    ['p99', 7.25, `${fixed(7.25, 1)} ms`, fixed(7.25, 1)],
    // Error rate: two decimals.
    ['errorRate', 0, `${fixed(0, 2)}%`, fixed(0, 2)],
    ['errorRate', 12.345, `${fixed(12.345, 2)}%`, fixed(12.345, 2)],
    ['errorRate', 0.004, `<${fixed(0.01, 2)}%`, `<${fixed(0.01, 2)}`],
    // Counts and VUsers: grouped integers.
    ['count', 63935, fixed(63935, 0), fixed(63935, 0)],
    ['vusers', 20, '20', '20'],
    ['vusersPeak', 1500.4, fixed(1500, 0), fixed(1500, 0)],
  ])('rounds %s %d', (id, value, withUnit, bare) => {
    expect(formatMetric(id, value)).toBe(withUnit)
    expect(formatMetric(id, value, false)).toBe(bare)
  })

  it('groups thousands', () => {
    expect(formatMetric('count', 63935)).toBe((63935).toLocaleString())
    expect(formatMetric('count', 63935)).not.toBe('63935')
  })

  it('shows the shared placeholder for a missing value', () => {
    for (const id of METRIC_IDS) {
      for (const value of [undefined, null, Number.NaN, Number.POSITIVE_INFINITY]) {
        expect(formatMetric(id, value)).toBe(MISSING_VALUE)
        expect(formatMetric(id, value, false)).toBe(MISSING_VALUE)
      }
    }
  })

  // The report model formats on the Test execution route, where this table is
  // not loaded; both must round a value the same way.
  it.each([0, 0.04, 7.25, 99.94, 99.95, 100, 250.5, 1006.4, 12345.6])('rounds %d as the report model does', value => {
    expect(formatMetric('p95', value)).toBe(formatMs(value))
    expect(formatMetric('avgResponseTime', value, false)).toBe(formatMsValue(value))
    expect(formatMetric('errorRate', value)).toBe(formatPct(value))
    expect(formatMetric('count', value)).toBe(formatNumber(value, 0))
  })

  // A small rate beside a non-zero count must not read 0.0: the model's tiles
  // follow the same throughput rule as the tables.
  it.each([0, 0.004, 0.01, 0.04, 0.5, 0.996, 1, 7.25, 83.84, 1250])('rounds a throughput of %d as the report model does', value => {
    const peak = { metric_populations: { transaction: { transactions: 1, peak_tps: value } } } as unknown as RunArchiveReport
    expect(buildReportKpis(peak, [], {}, 'transaction')[4].value).toBe(formatMetric('throughputPeak', value))
    const goal = { overview: { goal_attainment: { windows: 1, over_windows: 0, under_windows: 0, achieved_average_tps: value, target_average_tps: value, tolerance_pct: 10, window_seconds: 10 } } } as unknown as RunArchiveReport
    expect(buildReportKpis(goal, [])[4].value).toBe(`${formatMetric('throughput', value, false)} / ${formatMetric('throughputTarget', value)}`)
  })

  it('never shows a throughput that is not zero as zero', () => {
    for (const value of [0.0001, 0.004, 0.0099, 0.01, 0.04, 0.4]) {
      const text = formatMetric('throughputAverage', value, false)
      expect(Number(text.replace('<', '').replace(',', '.')), text).toBeGreaterThan(0)
    }
  })
})

describe('SLA status vocabulary', () => {
  it('gives each kind one label, with its detail', () => {
    expect(SLA_STATUS_KINDS.map(kind => slaStatusLabel(kind))).toEqual(['Fail', 'Pass — near limit', 'Pass', 'Not timed', 'Not observed', 'No SLA'])
    expect(slaStatusLabel('warn', { nearLimitPct: 94.4 })).toBe('Pass — near limit (94%)')
    expect(slaStatusLabel('fail', { errorRate: true })).toBe('Fail — error rate')
    expect(slaStatusLabel('warn', { warningOnly: true })).toBe('Missed — warning only')
  })

  it('reads a transaction row\'s kind, splitting the older `na`', () => {
    expect(slaRowStatusKind({ result_kind: 'warn' })).toBe('warn')
    expect(slaRowStatusKind({ result_kind: 'no_sla' })).toBe('no_sla')
    expect(slaRowStatusLabel({ result_kind: 'not_timed', p95_ms: 480, sla_ms: 400, has_sla: true })).toBe('Not timed')
    expect(slaRowStatusKind({ result_kind: 'na', volume: 0 })).toBe('not_observed')
    expect(slaRowStatusKind({ result_kind: 'na', result: 'Not evaluated', volume: 3 })).toBe('not_observed')
    expect(slaRowStatusKind({ result_kind: 'na', result: '—', volume: 3 })).toBe('no_sla')
    expect(slaRowStatusKind({ result_kind: 'something new' })).toBe('no_sla')
    expect(slaRowStatusLabel({ result_kind: 'warn', p95_ms: 752, sla_ms: 800, has_sla: true })).toBe('Pass — near limit (94%)')
    // The controller's percentage wins over one worked out from the row.
    expect(slaRowStatusLabel({ result_kind: 'warn', p95_ms: 752, sla_ms: 800, has_sla: true, limit_pct: 91.2 })).toBe('Pass — near limit (91%)')
    expect(slaRowStatusLabel({ result_kind: 'fail', result: 'Fail — error rate' })).toBe('Fail — error rate')
    // EX5.2: the controller's stable status key decides, not the wording of its label.
    expect(slaRowStatusLabel({ result_kind: 'fail', result_status: 'fail_error_rate', result: 'Fail' })).toBe('Fail — error rate')
    expect(slaRowStatusKey({ result_kind: 'fail', result_status: 'fail_error_rate' })).toBe('fail_error_rate')
    // A key that is not of the row's kind is not believed.
    expect(slaRowStatusKey({ result_kind: 'pass', result_status: 'fail_error_rate' })).toBe('pass')
    expect(slaStatusText('no_such_status')).toBe('No SLA')
    expect(slaStatusText('warn', 94.4)).toBe('Pass — near limit (94%)')
  })

  it('reads a metric SLA status in the same words', () => {
    expect(['pass', 'fail', 'warning', 'not_evaluated', 'not_applicable', undefined].map(metricSlaStatusKind)).toEqual(['pass', 'fail', 'warn', 'not_observed', 'no_sla', 'not_observed'])
  })
})
