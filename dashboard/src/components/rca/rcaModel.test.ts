import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../types'
import {
  formatRcaEffect,
  formatRcaWindow,
  normalizeRcaAssessment,
  parseRcaSeries,
  parseRcaWindow,
  rcaAddedTimeText,
  rcaAttributionLines,
  rcaBreachedTargets,
  rcaLoadResponseText,
  rcaBaselineSelectionText,
  rcaRunChangeText,
  rcaScopeText,
  rcaAgainst,
  rcaErrorPatterns,
  rcaEvidenceLabel,
  rcaEvidenceLink,
  rcaFaultLines,
  rcaHypothesisAnomalies,
  rcaHypothesisRelations,
  rcaRelationText,
  rcaUnexplainedLabels,
  rcaHypothesisWindow,
  rcaLoadSteps,
  rcaNothingChanged,
  rcaPhaseMarkers,
  rcaSeriesLabel,
  rcaSeriesPopulation,
  rcaStateLines,
  rcaTemporalText,
  rcaSummaryLine,
  rcaSymptomLabel,
  rcaUnexplainedTargetCount,
  rcaTargetAmounts,
  rcaTimelinePhases,
  rcaTimelineRows,
  rcaTone,
  rcaValidityConcerns,
} from './rcaModel'
import { rcaHypothesisNoteDraft, rcaHypothesisSentence } from './rcaActions'
import { rcaTestAssessment, rcaTestSummary } from './rcaTestFixture'

describe('rcaModel', () => {
  it('gathers breached targets, failures first, with or without a change', () => {
    const a = rcaTestAssessment()
    const target = { source: 'transaction_rule', metric: 'p95_duration_ms', comparator: 'lte', threshold: 500, unit: 'ms' }
    a.anomalies[1].targets = [{ ...target, id: 'w', name: 'Checkout', status: 'warning', observed: 1234.5678 }]
    a.state_symptoms = [{ state: 'no_onset', target: { ...target, id: 's', source: 'transaction_sla', name: 'shop / Search within 200 ms', metric: 'met_pct', comparator: 'gte', threshold: 90, unit: '%', status: 'fail' } }]
    const found = rcaBreachedTargets(a, iso => iso)
    expect(found.map(t => t.text)).toEqual(['shop / Search within 200 ms: met by ≥ 90%', 'Checkout: p95 duration ms ≤ 500 ms, observed 1234.57 ms'])
    expect(found[0].findings).toEqual(['No change found at any one steady load: it held throughout, was breached only while the load changed, or drifted too slowly to detect'])
    expect(found[1].findings[0]).toBe('Checkout · p95 latency (+300 ms, against earlier intervals at the same load) from 2026-10-05T12:03:20Z')
    expect(rcaNothingChanged(a)).toContain('The run failed a target')
    expect(rcaSummaryLine(rcaTestSummary({ outcome: 'no_supported_hypothesis', anomaly_count: 0, unexplained_target_count: 1 }))?.text).toBe('No cause supported · 0 changes detected · 1 failed target without one')
  })

  it('names the devices that missed a target most', () => {
    const a = rcaTestAssessment()
    a.state_symptoms = [{ state: 'no_onset', target: { id: 's', source: 'transaction_sla', name: 'app / Open search: Built-in 2 s target for screen transitions (not set by the script)', metric: 'met_pct', comparator: 'gte', threshold: 95, observed: 75, unit: '%', status: 'fail',
      threshold_ms: 2000, threshold_source: 'builtin', transitions_only: true, devices: [{ label: 'Pixel 8', judged: 90, missed: 45 }, { label: 'Pixel 7', judged: 90, missed: 2 }], missed_elsewhere: 9 } }]
    const [found] = rcaBreachedTargets(a, iso => iso)
    expect(found.text).toBe('app / Open search: Built-in 2 s target for screen transitions (not set by the script): met by ≥ 95%, observed 75%')
    expect(found.findings[0]).toBe('Missed most on Pixel 8 (45 of 90), Pixel 7 (2 of 90); 9 more misses on other devices, or on ones not known')
    expect(found.findings).toHaveLength(2)
  })

  it('names a breach without a change, and what stayed at its limit', () => {
    const a = normalizeRcaAssessment(rcaTestAssessment())
    const target = { id: 'transaction_rule:1', source: 'transaction_rule', name: 'Checkout', series: 'transaction/Checkout/p95_ms', metric: 'p95_duration_ms', comparator: 'lte', threshold: 100, unit: 'ms', status: 'fail' }
    a.state_symptoms = [{ state: 'no_onset', target }]
    a.state_evidence = [{ id: 'held', series: 'monitor/prometheus/prom/pool_used/0123456789ab', kind: 'pool', level: 'vusers=50', start: '', end: '', bound: 20, bound_source: 'measured', polarity: 'higher_is_worse', median: 19.5, utilization: 0.975, headroom: 0.025, saturated_share: 1, buckets: 36, state: 'saturated', throughout: true, evidence: [] }]
    expect(rcaUnexplainedTargetCount(a)).toBe(1)
    const h = { ...a.hypotheses[0], symptoms: [target.id], states: ['held'], chain: [] }
    a.hypotheses = [h]
    expect(rcaUnexplainedTargetCount(a)).toBe(0)
    expect(rcaSymptomLabel(a, target.id)).toBe('Checkout: p95 duration ms ≤ 100 ms')
    expect(rcaStateLines(h, a)).toEqual(['pool_used · Prometheus stayed at 98% of its limit at vusers=50'])
    expect(rcaHypothesisSentence(h, a)).toContain('explains Checkout: p95 duration ms ≤ 100 ms.')
    expect(rcaHypothesisNoteDraft(h, a, 'link')).toContain('- Cause: pool_used · Prometheus stayed at 98% of its limit at vusers=50')
  })

  it('writes amounts in full, as the report does', () => {
    const cases: [number[], string[]][] = [
      [[1e6], ['1000000']], [[2147483648, 2147490000], ['2147483648', '2147490000']], [[1 / 3, 12.5], ['0.333333', '12.5']],
      [[500, 500.0004], ['500', '500.0004']], [[1e-7, 0], ['0.0000001', '0']], [[5, 5], ['5', '5']],
    ]
    for (const [values, want] of cases) expect(rcaTargetAmounts(...values)).toEqual(want)
  })

  it('fills every list the controller sent as null', () => {
    const a = normalizeRcaAssessment(rcaTestAssessment())
    expect(a.validity.limitations).toEqual([])
    expect(a.detection?.spikes).toEqual([])
    expect(a.graph?.edges).toEqual([])
    expect(a.capacity).toEqual([])
    expect(a.littles_law).toEqual([])
    expect(a.hypotheses[1].chain).toEqual([])
    const bare = normalizeRcaAssessment({ ...rcaTestAssessment(), anomalies: null as never, hypotheses: null as never, coverage: null as never, limitations: null as never })
    expect([bare.anomalies, bare.hypotheses, bare.coverage, bare.limitations]).toEqual([[], [], [], []])
  })

  it('parses and labels each kind of series', () => {
    expect(parseRcaSeries('transaction/Cart/Add item/p95_ms')).toEqual({ dimension: 'transaction', name: 'Cart/Add item', metric: 'p95_ms' })
    expect(rcaSeriesLabel('action/Login/error_rate')).toBe('Login · error rate')
    expect(rcaSeriesLabel('dependency/http:api.shop.local/dns_ms')).toBe('http:api.shop.local · DNS time')
    expect(rcaSeriesLabel('imported/0f3c2a9e-1111-2222-3333-444455556666/host.cpu.usage/abcdef012345')).toBe('host.cpu.usage · imported dataset 0f3c2a9e')
    expect(rcaSeriesLabel('action_dimensions/["Login","fast-3g","","action"]/p95_ms')).toBe('Login · fast-3g · action · p95 latency')
    expect(rcaSeriesLabel('browser_document/lcp/3fa9c1e0b2d4/p75')).toBe('LCP p75 · tuple 3fa9c1e0')
    expect(rcaSeriesLabel('monitor/dynatrace/dt-src/builtin:service.cpu.time/abcdef012345')).toBe('builtin:service.cpu.time · Dynatrace')
    expect(rcaSeriesLabel('transaction/Checkout/errors/timeout')).toBe('Checkout · timeouts')
    expect(rcaSeriesLabel('transaction/Checkout/success_p95_ms')).toBe('Checkout · p95 latency of successes')
    expect(rcaSeriesLabel('dependency/http:pay/response_bytes')).toBe('http:pay · response size')
    expect(rcaSeriesLabel('event/prom/checkout/target_down')).toBe('checkout · targets down')
    expect(rcaSeriesLabel('dependency/jms_queue:shop/orders/messaging/age_ms')).toBe('jms_queue:shop/orders · message age')
    expect(rcaSeriesLabel('dependency/kafka_topic:orders/broker/billing/lag')).toBe('kafka_topic:orders/billing · consumer lag at the broker')
    expect(rcaSeriesLabel('broker/bus-1/orders/depth')).toBe('bus-1/orders · queue depth')
    expect(rcaSeriesLabel('dependency/broker/server_ms')).toBe('broker · server time')
    expect(rcaSeriesLabel('dependency/browser:cdn.shop.local/browser/total_ms')).toBe('browser:cdn.shop.local · total time')
    expect(rcaSeriesLabel('dependency/database:db.shop.local/database/query_ms')).toBe('database:db.shop.local · query time')
    expect(rcaSeriesLabel('event/browser/console_error')).toBe('browser · console errors')
    expect(rcaSeriesLabel('generator/gen-1:7070/ephemeral_port_pct')).toBe('gen-1:7070 · ephemeral ports in use')
    expect(rcaSeriesLabel('generator/all generators/refused_requests_pct')).toBe('all generators · requests refused by the generator')
    expect(rcaSeriesLabel('event/continuity/failover')).toBe('continuity · controller failovers')
    expect(rcaSeriesLabel('odd')).toBe('odd')
    expect(rcaSeriesPopulation('transaction/Checkout/p95_ms')).toEqual({ population: 'transaction', name: 'Checkout' })
    expect(rcaSeriesPopulation('dependency/http:api/dns_ms')).toBeNull()
  })

  it('names a provider event by its title and links only to web pages', () => {
    const ref = { id: 'e', kind: 'provider_event', locator: 'monitor_diagnostics.v1.jsonl#id=1', source: 'prom', title: 'High latency', link: 'https://monitor.shop.local/alerts' }
    expect(rcaEvidenceLabel(ref)).toBe('High latency (event of prom)')
    expect(rcaEvidenceLink(ref)).toBe(ref.link)
    expect(rcaEvidenceLink({ ...ref, link: 'javascript:alert(1)' })).toBeUndefined()
    expect(rcaEvidenceLabel({ id: 'x', kind: 'interval', locator: 'interval_summaries.jsonl#x' })).toBe('interval_summaries.jsonl#x')
  })

  // The Go report states the same lines (TestReportAttributionTexts).
  it('says where the added time went', () => {
    const lines = rcaAttributionLines({
      symptom: 's', transaction: 'Checkout', basis: 'tail_band_mean', against: 'earlier_intervals', reference_ms: 200, change_ms: 200, error_ms: 5,
      phases: [{ phase: 'server', delta_ms: 210, share_pct: 105, onset: '2026-10-05T12:03:20Z' }, { phase: 'overlap', delta_ms: -10, share_pct: -5 }, { phase: 'dns', delta_ms: 0.2, share_pct: 0.1 }],
      components: [{ action: 'POST /pay', dependency: 'http:payments', delta_ms: 150, share_pct: 75, calls: 4, reference_calls: 2, count_ms: 150, time_ms: 0 }],
      residual_ms: 50, instances: 100, reference_instances: 90,
    }, value => value)
    expect(lines).toEqual([
      'The mean of the slowest 5% changed by +200 ms over 100 instances against 90',
      'Server time: +210 ms, 105% of the added time, rising from 2026-10-05T12:03:20Z',
      'Overlap between parallel requests: −10 ms, -5% of the added time',
      'POST /pay (http:payments): +150 ms, 75% of the added time; +150 ms of it from 4.0 calls each instead of 2.0',
      'Other calls, time outside requests and overlap: +50 ms, 25% of the added time',
    ])
    const where = { explains_basis: 'mean', explains_where: ['http:payments'] }
    expect(rcaAddedTimeText({ ...where, explains_pct: 75 })).toBe('75% of the added mean time was spent in calls to http:payments')
    expect(rcaAddedTimeText({ ...where, explains_pct: 130, explains_phases: ['dns', 'connect', 'unsplit'] })).toBe('All of the added mean time was spent in the DNS, connect time of calls to http:payments')
    expect(rcaAddedTimeText({ ...where, explains_pct: -3, explains_basis: 'tail_band_mean' })).toBe('None of the time added to the slowest 5% was spent in calls to http:payments')
    expect(rcaAddedTimeText({})).toBe('')
    expect(rcaSeriesLabel('transaction/Checkout/phase_server_ms')).toBe('Checkout · mean server time')
  })

  it('formats effects with their units and sign', () => {
    expect(formatRcaEffect({ effect: 312.4, unit: 'ms' })).toBe('+312 ms')
    expect(formatRcaEffect({ effect: -4.25, unit: '%' })).toBe('−4.25 pts')
    expect(formatRcaEffect({ effect: 12.5, unit: '1/s' })).toBe('+12.5/s')
    expect(formatRcaEffect({ effect: Number.NaN, unit: 'ms' })).toBe('Not recorded')
    expect(formatRcaEffect({ effect: 120, unit: 'events', recurring: true })).toBe('+120 events, recurring')
    expect(formatRcaEffect({ effect: 120, unit: 'ms', pattern: 'bursts' })).toBe('+120 ms, in short bursts')
    expect(formatRcaEffect({ effect: 120, unit: 'ms', pattern: 'tail', fdr_rejected: true })).toBe('+120 ms, slowest results only, within chance')
    // A small change keeps two significant digits rather than reading as zero.
    expect(formatRcaEffect({ effect: 0.0012, unit: '%' })).toBe('+0.0012 pts')
    expect(formatRcaEffect({ effect: -0.5, unit: 'ms' })).toBe('−0.5 ms')
  })

  it('round-trips windows and rejects malformed ones', () => {
    const w = { start: Date.parse('2026-10-05T12:01:25Z'), end: Date.parse('2026-10-05T12:06:55Z') }
    expect(formatRcaWindow(w)).toBe('2026-10-05T12:01:25.000Z~2026-10-05T12:06:55.000Z')
    expect(parseRcaWindow(formatRcaWindow(w))).toEqual(w)
    expect(parseRcaWindow('2026-10-05T12:06:55Z~2026-10-05T12:01:25Z')).toBeNull()
    expect(parseRcaWindow('nonsense')).toBeNull()
    expect(parseRcaWindow(undefined)).toBeNull()
  })

  it('spans a hypothesis from its earliest possible onset with context', () => {
    const a = normalizeRcaAssessment(rcaTestAssessment())
    const h = a.hypotheses[0]
    expect(rcaHypothesisAnomalies(h, a.anomalies).map(x => [x.anomaly.id, x.role])).toEqual([['anomaly-sym', 'symptom'], ['anomaly-cpu', 'cause']])
    // 12:02:20 (onset less its uncertainty) to 12:06:00 is 220 s; a quarter
    // of it, 55 s, pads each side.
    expect(formatRcaWindow(rcaHypothesisWindow(h, a.anomalies)!)).toBe('2026-10-05T12:01:25.000Z~2026-10-05T12:06:55.000Z')
    expect(rcaHypothesisWindow({ ...h, symptoms: ['gone'], chain: [] }, a.anomalies)).toBeNull()
  })

  it('places load steps before their settle period', () => {
    const levels = normalizeRcaAssessment(rcaTestAssessment()).detection!.levels
    expect(rcaLoadSteps(levels, 30e9).map(step => [new Date(step.at).toISOString(), step.label])).toEqual([
      ['2026-10-05T12:00:00.000Z', 'Load step to 10 VUsers'],
      ['2026-10-05T12:02:00.000Z', 'Load step to 20 VUsers'],
    ])
    expect(rcaLoadSteps([{ start: '2026-10-05T12:00:30Z', end: '2026-10-05T12:01:00Z', rate: 50 }], 0)[0].label).toBe('Load step to 50/s')
  })

  it('reads archived phase events, skipping what it cannot read', () => {
    const jsonl = [
      '{"schema":"apexload.phase_event.v1","kind":"level_reached","level":20,"target":"checkout","at":"2026-10-05T12:02:00Z","deliveries":[{"sink":"grafana","format":"grafana","status":"delivered"}]}',
      'not json',
      '{"kind":"ramp_start","level":20,"target":"checkout","at":"2026-10-05T12:01:30Z"}',
      '{"kind":"stop","at":"2026-10-05T12:10:00Z"}',
      '{"kind":"pause"}',
      '',
    ].join('\n')
    expect(rcaPhaseMarkers(jsonl).map(m => [new Date(m.at).toISOString().slice(11, 19), m.label])).toEqual([
      ['12:01:30', 'checkout began ramping to 20 VUsers'],
      ['12:02:00', 'checkout reached 20 VUsers'],
      ['12:10:00', 'The run stopped'],
    ])
  })

  it('infers load steps when the archived events mark no level', () => {
    const inferred = rcaLoadSteps([{ start: '2026-10-05T12:00:30Z', end: '2026-10-05T12:02:00Z', vusers: 4 }], 30e9)
    // A run that held one level archives only its stop.
    const stopOnly = rcaPhaseMarkers('{"kind":"stop","at":"2026-10-05T12:02:00Z"}')
    const held = rcaTimelinePhases(stopOnly, inferred)
    expect(held.inferred).toBe(true)
    expect(held.phases.map(p => p.label)).toEqual(['Load step to 4 VUsers', 'The run stopped'])
    // Archived level events are used as they are.
    const ramped = rcaPhaseMarkers('{"kind":"level_reached","level":4,"at":"2026-10-05T12:00:05Z"}\n{"kind":"stop","at":"2026-10-05T12:02:00Z"}')
    expect(rcaTimelinePhases(ramped, inferred)).toEqual({ phases: ramped, inferred: false })
    expect(rcaTimelinePhases(null, inferred)).toEqual({ phases: inferred, inferred: true })
    expect(rcaTimelinePhases(null, [])).toEqual({ phases: [], inferred: false })
  })

  it('draws each interval at its start, as onsets are', () => {
    const point = (iso: string, p95?: number) => ({ time: iso, timestampMs: Date.parse(iso), vusers: 20, tps: 5, avgMs: 1, errorPct: 0, p50: 1, p90: 2, p95, p99: 3 })
    // Summaries carry interval ends, 10 s apart, here out of order.
    const history = [point('2026-10-05T12:00:20Z', 300), point('2026-10-05T12:00:10Z', 200), point('2026-10-05T12:00:40Z'), point('2026-10-05T12:00:30Z', 400)]
    expect(rcaTimelineRows(history, null).map(row => [new Date(row.t).toISOString().slice(11, 19), row.p95])).toEqual([
      ['12:00:00', 200], ['12:00:10', 300], ['12:00:20', 400], ['12:00:30', 2],
    ])
    const window = { start: Date.parse('2026-10-05T12:00:10Z'), end: Date.parse('2026-10-05T12:00:20Z') }
    expect(rcaTimelineRows(history, window).map(row => row.p95)).toEqual([300, 400])
    expect(rcaTimelineRows([point('2026-10-05T12:00:10Z', 1)], null).map(row => new Date(row.t).toISOString())).toEqual(['2026-10-05T12:00:10.000Z'])
  })

  it('says what changed since the baseline, and which run that is', () => {
    const build = { kind: 'build', scope: 'run', before: 'aaaa', after: 'bbbb', evidence: [] }
    expect(rcaRunChangeText(build)).toBe('Build changed from aaaa to bbbb')
    expect(rcaRunChangeText(build, true)).toBe('Build changed')
    expect(rcaRunChangeText({ ...build, after: 'unrecorded' })).toBe('Build: not recorded for both runs, so it is not known whether it changed')
    expect(rcaRunChangeText({ kind: 'runtime_setting', scope: 'shop', subject: 'http.timeout_ms', evidence: [] })).toBe('Runtime setting http.timeout_ms of shop changed')
    expect(rcaRunChangeText({ kind: 'script', scope: 'shop', before: 'a', after: 'b', uncertain: true, evidence: [] })).toBe('Script of shop changed from a to b, which may be of no consequence')
    const app = { kind: 'app_build', scope: 'phones', subject: 'com.example.shop', before: '4.2.0 (120)', after: '4.3.0 (131)', evidence: [] }
    expect(rcaRunChangeText(app, true)).toBe('App build com.example.shop of phones changed from 4.2.0 (120) to 4.3.0 (131)')
    expect(rcaRunChangeText({ ...app, uncertain: true })).toBe('App build com.example.shop of phones changed from 4.2.0 (120) to 4.3.0 (131), though nothing confirms that this is what the devices ran')
    expect(rcaRunChangeText({ kind: 'runtime_setting', scope: 'phones', subject: 'web_runtime.network_profiles', context: true, evidence: [] })).toBe('Runtime setting web_runtime.network_profiles of phones changed, for context: it shapes the load generators\' own traffic, not the devices\' link')
    const selection = { version: 'baseline_selection.v1', status: 'selected', inventory_count: 4, inspected: 3, selected_test_id: 'base', acceptance: 'passed', rolling: [1, 2, 3].map(n => ({ test_id: `r${n}`, digest: 'd' })) }
    expect(rcaBaselineSelectionText(selection)).toBe('Run base was chosen as the baseline: the newest valid earlier run of the scenario at this load that passed its SLA. Its levels are judged by how 3 such runs differ.')
    expect(rcaBaselineSelectionText({ ...selection, status: 'no_qualified_baseline' })).toBe('No baseline was chosen: none of the scenario\'s earlier runs qualified (4 listed, 3 opened).')
    expect(rcaBaselineSelectionText()).toBe('')
  })

  it('says where a series ran out or bends as the load grew', () => {
    const response = { series: 'transaction/Checkout/p95_ms', role: 'symptom', kind: 'latency', class: 'bends', load_unit: 'vusers', levels: [], slope_before: 0, slope_after: 20, last_good_load: 30, first_degraded_load: 40, quality: 'strong' }
    expect(rcaLoadResponseText(response)).toBe('Checkout · p95 latency bends between 30 and 40 VUsers (strong fit)')
    expect(rcaLoadResponseText({ ...response, load_unit: 'rate', class: 'reaches_bound', bound_at_load: 40 })).toBe('Checkout · p95 latency reached its limit at 40 per second')
    expect(rcaLoadResponseText({ ...response, class: 'expected_with_load', last_good_load: undefined, first_degraded_load: undefined })).toBe('')
    expect(rcaScopeText({ scope: 'level', level: '40 VUsers' })).toBe('As the load grew (from 40 VUsers)')
    expect((['time', 'load', 'level'] as const).map(scope => rcaAgainst({ scope }))).toEqual(['earlier intervals at the same load', 'the baseline run', 'what the lower loads predict'])
  })

  it('keeps the spans that were not valid and tones the controller statuses', () => {
    const windows = normalizeRcaAssessment(rcaTestAssessment()).validity.windows
    expect(rcaValidityConcerns(windows).map(w => w.verdict)).toEqual(['suspect'])
    expect(['passed', 'breached', 'not_configured', 'unknown', 'suspect', 'invalid'].map(rcaTone)).toEqual(['success', 'danger', 'info', 'info', 'warning', 'danger'])
  })

  it('filters error patterns to the window and the symptom\'s names', () => {
    const window = { start: Date.parse('2026-10-05T12:02:00Z'), end: Date.parse('2026-10-05T12:04:00Z') }
    const pattern = (signature: string, first: string, latest: string, actions?: string[]) => ({ signature, sample: signature, count: 1, first_seen: first, latest_seen: latest, actions })
    const report = { error_patterns: [
      pattern('inside', '2026-10-05T12:03:00Z', '2026-10-05T12:03:30Z', ['Checkout']),
      pattern('spanning', '2026-10-05T12:00:00Z', '2026-10-05T12:09:00Z'),
      pattern('other action', '2026-10-05T12:03:00Z', '2026-10-05T12:03:30Z', ['Login']),
      pattern('before', '2026-10-05T12:00:00Z', '2026-10-05T12:01:00Z', ['Checkout']),
    ] } as unknown as RunArchiveReport
    expect(rcaErrorPatterns(report, ['Checkout'], window).map(p => p.signature)).toEqual(['inside', 'spanning'])
    expect(rcaErrorPatterns(report, ['Checkout'], null).map(p => p.signature)).toEqual(['inside', 'spanning', 'before'])
  })
})

describe('rcaTemporalText', () => {
  it('says what orders a cause whose onset does not', () => {
    const lag = { seconds: 40, low_seconds: 25, high_seconds: 55, correlation: 0.9, pairs: 40 }
    expect(rcaTemporalText({ order_basis: 'lag', lag, dose: 0.8, co_recovered: true })).toBe(' (by 25 to 55 s; larger at the same times; ended together)')
    // A lag that did not settle the order is not told as one.
    expect(rcaTemporalText({ order_basis: 'unknown', lag })).toBe('')
    expect(rcaTemporalText(undefined)).toBe('')
  })
})

describe('faults', () => {
  it('says what follows from what, and what nothing explains', () => {
    const a = normalizeRcaAssessment(rcaTestAssessment())
    // An analysis from before faults has none.
    expect([rcaFaultLines(a), rcaUnexplainedLabels(a), rcaHypothesisRelations(a.hypotheses[1], a)]).toEqual([[], [], []])
    const [cause, effect] = a.hypotheses
    a.faults = [{ root: cause.id, members: [cause.id], symptoms: [] }, { root: effect.id, members: [effect.id], symptoms: [] }]
    expect(rcaFaultLines(a)).toEqual([])
    effect.secondary_to = cause.id
    effect.variants = [{ id: 'v', symptoms: [], confidence: 'low', score: 0.1 }]
    a.faults = [{ root: cause.id, members: [cause.id, effect.id], symptoms: [] }]
    a.unexplained_symptoms = ['anomaly-sym']
    expect(rcaFaultLines(a)).toEqual(['#1 Resource pressure, with #2 Garbage collection'])
    expect(rcaUnexplainedLabels(a)).toEqual(['Checkout · p95 latency'])
    expect(rcaHypothesisRelations(effect, a)).toEqual(['Follows from #1 Resource pressure', 'Includes 1 other finding of this cause on mostly the same evidence'])
    expect(rcaHypothesisRelations({ ...effect, secondary_to: undefined, variants: undefined, possible_upstream: [cause.id] }, a)).toEqual(['May follow from #1 Resource pressure, which the evidence does not settle'])
    expect(rcaRelationText('leads_to')).toBe('came first and can lead to')
  })
})
