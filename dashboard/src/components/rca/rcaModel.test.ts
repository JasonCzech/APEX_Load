import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../types'
import {
  formatRcaDuration,
  formatRcaEffect,
  rcaMovedText,
  formatRcaWindow,
  normalizeRcaAssessment,
  normalizeRcaResponse,
  parseRcaWindow,
  rcaAddedTimeText,
  rcaScopeText,
  rcaErrorPatterns,
  rcaConfidenceReasons,
  rcaEvidenceLabel,
  rcaEvidenceLink,
  rcaHypothesisAnomalies,
  rcaHypothesisRelations,
  rcaRelationText,
  rcaHypothesisWindow,
  rcaLoadSteps,
  rcaClaimText,
  rcaServerText,
  rcaPhaseMarkers,
  rcaSeriesInWords,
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
  rcaValidityReasonList,
} from './rcaModel'
import { rcaHypothesisNoteDraft, rcaHypothesisSentence } from './rcaActions'
import { rcaTestAssessment, rcaTestNarrative, rcaTestResponse, rcaTestSummary } from './rcaTestFixture'

describe('rcaModel', () => {
  it('gives an uncertainty under a second in milliseconds, as the exports do', () => {
    expect([400e6, 10e9, 180e9].map(formatRcaDuration)).toEqual(['400 ms', '10 s', '3 min'])
  })

  it('joins validity reasons into one phrase and counts those it leaves out', () => {
    expect(rcaValidityReasonList(['generator_cpu', 'data_exhausted', 'generator_oom_kill', 'dropped_results', 'no_intervals']))
      .toBe('A load generator held high CPU; test data ran out; a load generator container was OOM-killed; 2 more')
    expect(rcaValidityReasonList([])).toBe('')
  })

  it('counts the failed targets that no change explains on the summary line', () => {
    expect(rcaSummaryLine(rcaTestSummary({ outcome: 'no_supported_hypothesis', anomaly_count: 0, unexplained_target_count: 1 }))?.text).toBe('No cause supported · 0 changes detected · 1 failed target without one')
  })

  it('writes the moments of a claim in the page\'s zone and changes no other word', () => {
    const [what, when] = rcaTestNarrative.claims
    expect(rcaClaimText(what, () => 'never')).toBe(what.text)
    expect(rcaClaimText(when, iso => `<${iso}>`)).toBe('Checkout · p95 latency began to change at <2026-10-05T12:03:20Z> ± 10 s and had not recovered when its load level ended at <2026-10-05T12:06:00Z>.')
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
    expect(rcaSymptomLabel(a, target.id)).toBe('Checkout: p95 duration ≤ 100 ms')
    expect(rcaStateLines(h, a)).toEqual(['pool_used · Prometheus stayed at 98% of its limit at vusers=50'])
    expect(rcaHypothesisSentence(h, a)).toContain('explains Checkout: p95 duration ≤ 100 ms.')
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

  it('names a series as the server titled it, in the engine\'s phrases too', () => {
    const longer = 'transaction/Checkout/p95_ms/extra'
    const a = { ...rcaTestAssessment(), series_titles: { 'transaction/Checkout/p95_ms': 'Checkout · p95 latency', [longer]: 'the longer one', 'action/a+b (c)/tps': 'a+b (c) · throughput' } }
    expect(rcaSeriesLabel(a, 'transaction/Checkout/p95_ms')).toBe('Checkout · p95 latency')
    expect(rcaSeriesLabel(a, 'odd')).toBe('odd')
    expect(rcaSeriesLabel({}, 'odd')).toBe('odd')
    const said = rcaSeriesInWords(a, `saw ${longer}, transaction/Checkout/p95_ms and action/a+b (c)/tps`, text => text)
    expect(said).toContain('the longer one, Checkout · p95 latency and a+b (c) · throughput')
    expect(rcaSeriesPopulation('transaction/Checkout/p95_ms')).toEqual({ population: 'transaction', name: 'Checkout' })
    expect(rcaSeriesPopulation('transaction/Cart/Add item/p95_ms')).toEqual({ population: 'transaction', name: 'Cart/Add item' })
    expect(rcaSeriesPopulation('transaction/Checkout/errors/timeout')).toEqual({ population: 'transaction', name: 'Checkout' })
    expect(rcaSeriesPopulation('dependency/http:api/dns_ms')).toBeNull()
  })

  it('readies a response: its lists filled and its titles beside the series', () => {
    const response = normalizeRcaResponse(rcaTestResponse())
    expect(response.assessment?.capacity).toEqual([])
    expect(response.assessment?.series_titles?.['transaction/Checkout/p95_ms']).toBe('Checkout · p95 latency')
    const pending = rcaTestResponse({ state: 'running', assessment: undefined })
    expect(normalizeRcaResponse(pending)).toBe(pending)
  })

  it('names a provider event by its title and links only to web pages', () => {
    const ref = { id: 'e', kind: 'provider_event', locator: 'monitor_diagnostics.v1.jsonl#id=1', source: 'prom', title: 'High latency', link: 'https://monitor.shop.local/alerts' }
    expect(rcaEvidenceLabel(ref)).toBe('High latency (event of prom)')
    expect(rcaEvidenceLink(ref)).toBe(ref.link)
    expect(rcaEvidenceLink({ ...ref, link: 'javascript:alert(1)' })).toBeUndefined()
    expect(rcaEvidenceLabel({ id: 'x', kind: 'interval', locator: 'interval_summaries.jsonl#x' })).toBe('interval_summaries.jsonl#x')
  })

  it('says how much of the added time was spent where the cause is', () => {
    const where = { explains_basis: 'mean', explains_where: ['http:payments'] }
    expect(rcaAddedTimeText({ ...where, explains_pct: 75 })).toBe('75% of the added mean time was spent in calls to http:payments')
    expect(rcaAddedTimeText({ ...where, explains_pct: 130, explains_phases: ['dns', 'connect', 'unsplit'] })).toBe('All of the added mean time was spent in the DNS, connect time of calls to http:payments')
    expect(rcaAddedTimeText({ ...where, explains_pct: -3, explains_basis: 'tail_band_mean' })).toBe('None of the time added to the slowest 5% was spent in calls to http:payments')
    expect(rcaAddedTimeText({})).toBe('')
  })

  it('formats effects with their units and sign', () => {
    expect(formatRcaEffect({ effect: 312.4, unit: 'ms' })).toBe('+312 ms')
    expect(formatRcaEffect({ effect: -4.25, unit: '%' })).toBe('−4.25 pts')
    expect(formatRcaEffect({ effect: 12.5, unit: '1/s' })).toBe('+12.5/s')
    expect(formatRcaEffect({ effect: Number.NaN, unit: 'ms' })).toBe('Not recorded')
    expect(formatRcaEffect({ effect: 120, unit: 'events', recurring: true })).toBe('+120 events, recurring')
    expect(rcaMovedText({ direction: 'decrease', effect: -40, unit: 'ms' })).toBe('fell −40 ms')
    expect(rcaMovedText({ direction: 'increase', effect: 40, unit: 'ms', pattern: 'tail' })).toBe('rose for its slowest results only (+40 ms)')
    expect(rcaMovedText({ direction: 'decrease', effect: -40, unit: 'ms', pattern: 'dispersion' })).toBe('became more variable (+40 ms spread)')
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

  it('names what a change was found by', () => {
    expect(rcaScopeText({ scope: 'level', level: '40 VUsers' })).toBe('As the load grew (from 40 VUsers)')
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
  it('says what follows from what', () => {
    const a = normalizeRcaAssessment(rcaTestAssessment())
    // An analysis from before faults has none.
    expect(rcaHypothesisRelations(a.hypotheses[1], a)).toEqual([])
    const [cause, effect] = a.hypotheses
    effect.secondary_to = cause.id
    effect.variants = [{ id: 'v', symptoms: [], confidence: 'low', score: 0.1 }]
    expect(rcaHypothesisRelations(effect, a)).toEqual(['Follows from #1 Resource pressure', 'Includes 1 other finding of this cause on mostly the same evidence'])
    expect(rcaHypothesisRelations({ ...effect, secondary_to: undefined, variants: undefined, possible_upstream: [cause.id] }, a)).toEqual(['May follow from #1 Resource pressure, which the evidence does not settle'])
    expect(rcaRelationText('leads_to')).toBe('came first and can lead to')
  })
  it('takes the reason that limits a confidence, and its moments, from the server\'s fields', () => {
    const at = (iso: string) => `<${iso}>`
    const a = rcaTestAssessment()
    const window = { start: '2026-10-05T23:58:00Z', end: '2026-10-06T00:04:00Z' }
    const doubt = 'the run was suspect from 23:58:00 to 00:04:00 (dropped_results), during the symptom'
    const h = { ...a.hypotheses[0], confidence_reasons: ['the evidence is large', doubt], confidence_cap: { reason: doubt, window } }
    const said = 'The run was suspect from 2026-10-05 23:58:00 UTC to 2026-10-06 00:04:00 UTC (results were dropped), during the symptom'
    const times = [window.start, window.end].map((moment, i) => ({ reference: h.id, field: i ? 'end' : 'start', at: moment, text: said.match(/\d{4}-\S+ \S+ UTC/g)![i] }))
    const told = { id: h.id, rank: 1, title: 'x', reasons: ['The evidence is large', said], confidence_limit: { reason: 1, times } }
    expect(rcaConfidenceReasons(a, h, told, at)).toEqual({ limit: 1, reasons: ['The evidence is large', `The run was suspect from <${window.start}> to <${window.end}> (results were dropped), during the symptom`] })
    // Any other wording is as good: the page looks for nothing in it.
    const reworded = { ...told, reasons: ['x', 'In doubt [2026/10/05 23:58] on'], confidence_limit: { reason: 1, times: [{ ...times[0], text: '2026/10/05 23:58' }] } }
    expect(rcaConfidenceReasons(a, h, reworded, at).reasons[1]).toBe(`In doubt [<${window.start}>] on`)
    expect(rcaConfidenceReasons(a, h, { ...told, confidence_limit: undefined }, at).limit).toBeUndefined()
    // Without the server's hypothesis the engine's words stand.
    expect(rcaConfidenceReasons(a, h, undefined, at)).toMatchObject({ limit: 1, reasons: ['The evidence is large', expect.stringContaining(`from <${window.start}> to <${window.end}> (`)] })
  })
  it('writes every moment the server puts in a text in the page\'s zone', () => {
    const at = (iso: string) => `<${iso}>`
    expect(rcaServerText('Accepted until 2026-11-01 09:00 UTC by Ann', at)).toBe('Accepted until <2026-11-01T09:00:00Z> by Ann')
    expect(rcaServerText('from 2026-10-05 12:03:20 UTC', at)).toBe('from <2026-10-05T12:03:20Z>')
    expect(rcaServerText('at Oct 5, 2026, 12:03:20 PM UTC.', at)).toBe('at <2026-10-05T12:03:20.000Z>.')
  })
})
