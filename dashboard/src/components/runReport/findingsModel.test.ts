import { describe, expect, it } from 'vitest'

import type { ReportFinding, RunArchiveReport } from '../../types'
import type { MetricSLAResult } from '../../types/metricSla'
import { rankFindings } from './findingsModel'
import timeAnatomyFixture from './__fixtures__/timeAnatomyReport.json'

const metricSla = (status: MetricSLAResult['status'], id: string): MetricSLAResult => ({
  sla: { id, family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default' },
  status, unit: 'ms', observed: 180, series_evaluated: 1, series_breached: 1, series_not_evaluated: 0, coverage_pct: 100, message: '',
})

const explanation = '3 of 4 transactions exceeded P95 ≤ 800 ms. Worst: InquireDispatchWorkOrderList at 1,149 ms (44% over).'

// The generated list as the server derives it: positional ids, the SLA breach first.
const generated: ReportFinding[] = [
  { id: 'F-01', title: 'SLA target breached', severity: 'major', observed: explanation },
  { id: 'F-02', title: 'Recurring error pattern', severity: 'major', observed: '"got 503" occurred 915 times.' },
  { id: 'F-03', title: 'Evidence coverage: telemetry gaps', severity: 'minor', observed: 'Telemetry gaps in 3 intervals.' },
  { id: 'F-04', title: 'Throughput below target', severity: 'minor', observed: 'Throughput was below its stage-scaled pace in Shop step 2.' },
  { id: 'F-05', title: 'HTTP/3 preflight', severity: 'minor', observed: 'UDP blocked on one load generator.' },
]

const latencyReason = { kind: 'latency', criterion: 'P95 ≤ 800 ms', limit: 800, unit: 'ms', failed: 3, evaluated: 4, worst: { name: 'InquireDispatchWorkOrderList', value: 1149, over_pct: 43.6 } }
const errorReason = { kind: 'error_rate', criterion: 'error rate ≤ 1%', limit: 1, unit: 'percent', failed: 1, evaluated: 4, worst: { name: 'Checkout', value: 2.345, over_pct: 134.5 } }
const metricReason = { kind: 'metric_sla', criterion: 'Average route latency at most 100 ms', limit: 100, unit: 'ms', failed: 1, evaluated: 1 }

function failingReport(): RunArchiveReport {
  return {
    manifest: {},
    overview: {
      transactions: 100, throughput_missed_intervals: 41,
      throughput_attainment: { basis: 'stage_scaled_pace', stages: [{ group: 'Shop', stage_index: 1, name: 'step 2', expected: 10, achieved: 8, intervals: 6, missed: true }, { group: 'Shop', stage_index: 0, expected: 5, achieved: 5, intervals: 6, missed: false }], missed_stages: 1 },
    },
    verdict: { status: 'Fail', failed: true, conditional: false, explanation, reasons: [latencyReason] },
    completeness: { score_pct: 85, findings: [{ dimension: 'telemetry', severity: 'warning', penalty: 15, message: 'Telemetry gaps in 3 intervals.' }] },
    error_patterns: [
      { signature: 'a', sample: 'timeout', count: 4, first_seen: '', latest_seen: '' },
      { signature: 'b', sample: 'got 503', count: 915, first_seen: '', latest_seen: '' },
    ],
    metric_sla_results: [metricSla('fail', 'm1')],
    telemetry_acceptance: { outcome: 'fail' },
    time_anatomy: { transactions: [{ name: 'Checkout', tail: { status: 'ok', headline: 'P95 tail is +440 ms vs median' } }] },
    generated_findings: generated,
  } as unknown as RunArchiveReport
}

describe('rankFindings', () => {
  it('ranks in the fixed order, each finding once, with stable ids and one link each', () => {
    const findings = rankFindings(failingReport(), null, { continueOnErrorConflicts: 2 })
    expect(findings.map(finding => finding.id)).toEqual([
      'sla-breach', 'metric-slas', 'error-patterns', 'throughput', 'time-anatomy', 'telemetry', 'continue-on-error', 'config-http-3-preflight',
    ])
    expect(findings.every(finding => finding.jump?.label)).toBe(true)
    // The same run ranks the same way: ids are stable for the report builder.
    expect(rankFindings(failingReport(), null, { continueOnErrorConflicts: 2 }).map(finding => finding.id)).toEqual(findings.map(finding => finding.id))
    const byId = Object.fromEntries(findings.map(finding => [finding.id, finding]))
    expect(byId['continue-on-error'].sentence).toBe('2 groups override the scenario policy for continue on error.')
    expect(byId['time-anatomy']).toMatchObject({ sentence: 'Checkout: P95 tail is +440 ms vs median', jump: { section: 'time', focus: 'time-anatomy', transaction: 'Checkout' } })
    expect(byId['metric-slas']).toMatchObject({ severity: 'major', sentence: 'Metric SLAs: 1 failed.', jump: { focus: 'metric-slas', label: 'Review metric SLAs' } })
    expect(byId['error-patterns'].sentence).toBe('2 error patterns were captured across all populations; the most frequent, "got 503", occurred 915 times.')
  })

  it('states the SLA breach in the verdict\'s own words', () => {
    const [sla] = rankFindings(failingReport(), null)
    expect(sla).toMatchObject({ id: 'sla-breach', severity: 'major', sentence: explanation, jump: { section: 'performance', focus: 'action-summary' } })
    // A verdict that failed on its rollup alone still raises it, first.
    const rollupOnly = { ...failingReport(), generated_findings: generated.slice(1) } as RunArchiveReport
    expect(rankFindings(rollupOnly, null)[0]).toMatchObject({ id: 'sla-breach', sentence: explanation })
  })

  it('states a failed metric SLA once, in the metric SLA item, whatever else failed', () => {
    const withReasons = (reasons: object[], explanationText: string) => {
      const report = failingReport()
      report.verdict = { status: 'Fail', failed: true, conditional: false, explanation: explanationText, reasons } as RunArchiveReport['verdict']
      return rankFindings(report, null)
    }
    const metricSentence = 'Metric SLA breached: Average route latency at most 100 ms (1 of 1 series). Worst: route a at 180 ms (80% past the limit).'
    const errorSentence = '1 of 4 transactions exceeded error rate ≤ 1%. Worst: Checkout at 2.35% (135% over).'
    const endOfRun = 'End-of-run check: p95 latency exceeded 800 ms on the dashboard panel; and 2 more.'
    // Metric-only: no transaction SLA item, so no link to the transaction scoreboard.
    const metricOnly = withReasons([metricReason], metricSentence)
    expect(metricOnly.some(finding => finding.id === 'sla-breach')).toBe(false)
    expect(metricOnly[0]).toMatchObject({ id: 'metric-slas', sentence: 'Metric SLAs: 1 failed.', jump: { focus: 'metric-slas' } })
    expect(metricOnly.map(finding => finding.sentence).join(' ')).not.toContain('Average route latency')

    // Transaction-only: the server's explanation, as written.
    const transactionOnly = withReasons([latencyReason, errorReason], `${explanation} ${errorSentence}`)
    expect(transactionOnly[0]).toMatchObject({ id: 'sla-breach', sentence: `${explanation} ${errorSentence}`, jump: { focus: 'action-summary' } })

    // Mixed, with end-of-run details: only the metric SLA sentence leaves; the details and panel breaches stay.
    const mixed = withReasons([latencyReason, metricReason], `${explanation} ${metricSentence} ${endOfRun} SLA breached: error rate panel over 2%.`)
    expect(mixed.slice(0, 2).map(finding => [finding.id, finding.sentence])).toEqual([
      ['sla-breach', `${explanation} ${endOfRun} SLA breached: error rate panel over 2%.`],
      ['metric-slas', 'Metric SLAs: 1 failed.'],
    ])

    // Sentences that cannot be told apart are shown whole rather than lose the breach.
    expect(withReasons([latencyReason, metricReason], 'Something the page cannot split.')[0]).toMatchObject({ id: 'sla-breach', sentence: 'Something the page cannot split.' })
  })

  it('splits the explanation without a lookbehind, which older Safari and WebKit cannot parse', () => {
    const source = Object.values(import.meta.glob<string>('./findingsModel.ts', { query: '?raw', import: 'default', eager: true }))[0]
    expect(source).toContain('EXPLANATION_SENTENCE')
    expect(source).not.toMatch(/\(\?<[!=]/)
  })

  it('de-duplicates the two source lists: generated findings and the Summary\'s own signals are one item each', () => {
    const findings = rankFindings(failingReport(), null)
    // One throughput item, from the stage-aware attainment, never the interval tally beside it.
    const throughput = findings.filter(finding => finding.id === 'throughput')
    expect(throughput).toHaveLength(1)
    expect(throughput[0].sentence).toBe('Throughput was below its stage-scaled pace in Shop step 2.')
    expect(findings.map(finding => finding.sentence).join(' ')).not.toContain('41 intervals')
    expect(findings.filter(finding => finding.id === 'error-patterns')).toHaveLength(1)
    expect(findings.filter(finding => finding.id.startsWith('sla'))).toHaveLength(1)
    // Evidence coverage is the Confidence chip's unless confidence is low.
    expect(findings.some(finding => finding.id === 'evidence')).toBe(false)
    const low = { ...failingReport(), completeness: { score_pct: 60, findings: [] } } as unknown as RunArchiveReport
    expect(rankFindings(low, null).find(finding => finding.id === 'evidence')).toMatchObject({ severity: 'major', jump: { section: 'setup', focus: 'telemetry' } })
  })

  it('reads throughput from the stage-aware attainment, falling back to the interval tally only without it', () => {
    const met = failingReport()
    met.overview!.throughput_attainment = { basis: 'stage_scaled_pace', stages: [], missed_stages: 0 }
    expect(rankFindings(met, null).some(finding => finding.id === 'throughput')).toBe(false)
    const legacy = { ...failingReport(), generated_findings: [] } as unknown as RunArchiveReport
    delete legacy.overview!.throughput_attainment
    expect(rankFindings(legacy, null).find(finding => finding.id === 'throughput')?.sentence).toBe('Throughput fell short of target in 41 intervals.')
    const composed = { ...failingReport(), generated_findings: [] } as unknown as RunArchiveReport
    expect(rankFindings(composed, null).find(finding => finding.id === 'throughput')?.sentence).toBe('Throughput was below its stage-scaled pace in 1 of 2 stages (Shop step 2).')
  })

  it('lets an analyst\'s curated finding replace the generated one of the same id, keeping its rank and link', () => {
    const curated: ReportFinding[] = [
      { id: 'F-04', title: 'Throughput held by the payment stub', severity: 'info', observed: 'The stub caps at 8 TPS.' },
      { id: 'error-patterns', title: 'Known 503s from the staging gateway', severity: 'minor' },
      { id: 'F-09', title: 'Ramp profile differs from production', severity: 'minor' },
    ]
    const findings = rankFindings(failingReport(), { findings: curated })
    expect(findings.map(finding => finding.id)).toEqual([
      'sla-breach', 'metric-slas', 'error-patterns', 'throughput', 'time-anatomy', 'telemetry', 'config-http-3-preflight', 'F-09',
    ])
    const byId = Object.fromEntries(findings.map(finding => [finding.id, finding]))
    expect(byId.throughput).toMatchObject({ curated: true, severity: 'info', sentence: 'Throughput held by the payment stub — The stub caps at 8 TPS.', jump: { section: 'performance', label: 'Inspect timeline' } })
    expect(byId['error-patterns']).toMatchObject({ curated: true, sentence: 'Known 503s from the staging gateway', jump: { section: 'errors' } })
    // An analyst's own finding follows, without a link.
    expect(byId['F-09']).toMatchObject({ curated: true, sentence: 'Ramp profile differs from production' })
    expect(byId['F-09'].jump).toBeUndefined()
    // Untitled rows never replace anything.
    expect(rankFindings(failingReport(), { findings: [{ id: 'F-01', title: ' ', severity: 'info' }] })[0]).toMatchObject({ id: 'sla-breach', sentence: explanation })
  })

  it('sends what a run\'s devices were to the device results, not to the network diagnostics', () => {
    const report = failingReport()
    report.generated_findings = [
      { id: 'F-01', title: 'Device was hot during the run', severity: 'minor', observed: 'The iPad was hot.' },
      { id: 'F-02', title: "Device step times may include the driver's idle wait", severity: 'minor', observed: '3 device step runs.' },
      { id: 'F-03', title: 'HTTP/3 preflight', severity: 'minor', observed: 'UDP blocked.' },
    ]
    const findings = rankFindings(report, null).slice(-3)
    expect(findings.map(finding => [finding.id, finding.jump?.section])).toEqual([
      ['device-was-hot-during-the-run', 'device'], ['device-step-times-may-include-the-driver-s-idle-wait', 'device'], ['config-http-3-preflight', 'time'],
    ])
    expect(findings[0]).toMatchObject({ sentence: 'Device was hot during the run: The iPad was hot.', jump: { section: 'device', label: 'Review device results' } })
    // An analyst's copy keeps the link.
    expect(rankFindings(report, { findings: [{ id: 'F-01', title: 'Hot iPad', severity: 'info' }] }).find(finding => finding.curated)).toMatchObject({ sentence: 'Hot iPad', jump: { section: 'device' } })
  })

  it('has nothing to say about a clean run, and nothing before the report loads', () => {
    expect(rankFindings({ manifest: {}, overview: { transactions: 1 }, verdict: { status: 'Pass', failed: false, conditional: false, explanation: '' }, completeness: { score_pct: 100, findings: [] } } as unknown as RunArchiveReport, null)).toEqual([])
    expect(rankFindings(null, null)).toEqual([])
  })
})

describe('server insights in the findings list', () => {
  // Its headline transaction is Checkout, with an explained tail.
  const anatomy = timeAnatomyFixture.time_anatomy
  const insight = (id: string, severity: string, sentence: string, jump: { section: string; focus?: string }, subject?: string) => ({ id, severity, sentence, evidence: {}, jump, ...(subject ? { subject } : {}) })
  const report = (insights: unknown[], extra: Record<string, unknown> = {}) => ({
    manifest: {}, overview: { transactions: 1 }, completeness: { score_pct: 100, findings: [] }, insights, ...extra,
  }) as unknown as RunArchiveReport

  it('ranks majors after error patterns and the rest after the time anatomy, each with its link', () => {
    const ranked = rankFindings(report([
      insight('scalability_knee', 'info', 'Throughput stopped scaling at 12 VUsers.', { section: 'performance', focus: 'scalability' }),
      insight('connection_reuse_low', 'major', 'No request reused a connection.', { section: 'time', focus: 'connection-reuse' }),
    ], { error_patterns: [{ signature: 'a', sample: 'got 503', count: 2, first_seen: '', latest_seen: '' }], time_anatomy: anatomy }), null)
    expect(ranked.map(finding => finding.id)).toEqual(['error-patterns', 'insight-connection-reuse-low', 'time-anatomy', 'insight-scalability-knee'])
    expect(ranked[1].jump).toEqual({ section: 'time', focus: 'connection-reuse', label: 'Open connections' })
    expect(ranked[3]).toMatchObject({ severity: 'info', sentence: 'Throughput stopped scaling at 12 VUsers.', jump: { section: 'performance', focus: 'scalability', label: 'Open scalability curve' } })
  })

  it('states a transaction\'s time anatomy once: the insight with numbers replaces the tail headline', () => {
    const ranked = rankFindings(report([
      insight('time_outside_requests', 'major', 'Checkout fails its 800 ms limit at a P95 of 1,149 ms while its requests\' P95 is 753 ms.', { section: 'time', focus: 'time-anatomy' }, 'Checkout'),
      insight('time_outside_requests', 'major', 'Duplicate of the same rule and subject.', { section: 'time', focus: 'time-anatomy' }, 'Checkout'),
    ], { time_anatomy: anatomy }), null)
    expect(ranked.map(finding => finding.id)).toEqual(['insight-time-outside-requests-checkout'])
    expect(ranked[0].jump).toEqual({ section: 'time', focus: 'time-anatomy', transaction: 'Checkout', label: 'Open time anatomy' })
  })

  it('keeps subjects that differ only in case apart, each replaceable by its own analyst copy', () => {
    const ranked = rankFindings(report([
      insight('time_outside_requests', 'major', 'Login A is slow.', { section: 'time', focus: 'time-anatomy' }, 'Login A'),
      insight('time_outside_requests', 'major', 'login-a is slow.', { section: 'time', focus: 'time-anatomy' }, 'login-a'),
    ]), { findings: [{ id: 'insight-time-outside-requests-login-a-2', title: 'Second copy', severity: 'minor' }] })
    expect(ranked.map(finding => [finding.id, finding.sentence])).toEqual([
      ['insight-time-outside-requests-login-a', 'Login A is slow.'],
      ['insight-time-outside-requests-login-a-2', 'Second copy'],
    ])
  })

  it('lets an analyst\'s copy of an insight take its place, and ignores an unknown section', () => {
    const ranked = rankFindings(report([
      insight('sut_unobserved', 'info', 'No server-side monitoring was attached.', { section: 'infrastructure', focus: 'monitor-evidence' }),
      insight('future_rule', 'weird', 'A rule this page does not know.', { section: 'nowhere' }),
    ]), { findings: [{ id: 'sut_unobserved', title: 'Server not monitored', severity: 'minor' }] })
    expect(ranked[0]).toMatchObject({ id: 'insight-sut-unobserved', curated: true, severity: 'minor', jump: { section: 'infrastructure', focus: 'monitor-evidence' } })
    expect(ranked[1]).toEqual({ id: 'insight-future-rule', severity: 'info', sentence: 'A rule this page does not know.' })
  })
})
