import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint, RunArchiveErrorPattern } from '../../types'
import type { ReportRootCauseSummary } from '../../types/rca'
import { timelineOverlayBands } from '../runReport/timelineOverlays'
import { rcaHypothesisAnnotation, rcaHypothesisFinding, rcaHypothesisNoteDraft } from './rcaActions'
import {
  normalizeRcaAssessment,
  rcaErrorPatternAnchor,
  rcaAnomalyCountText,
  rcaChangeCount,
  rcaLargestChanges,
  rcaPathText,
  rcaServerText,
  rcaReasonText,
  rcaSeriesInWords,
  rcaPatternHypotheses,
  rcaSummaryLine,
  rcaTimelineOverlays,
  rcaSentence,
} from './rcaModel'
import { rcaTestAssessment, rcaTestReportView, rcaTestSummary } from './rcaTestFixture'
import { rcaSummaryWithLatest, rcaSummaryWithResponse } from './useRootCauseSummary'

const assessment = () => normalizeRcaAssessment(rcaTestAssessment())

describe('rcaSummaryLine', () => {
  const line = (changes: Partial<ReportRootCauseSummary>) => rcaSummaryLine(rcaTestSummary(changes))
  it('names the leading hypothesis and invites investigating it', () => {
    expect(line({})).toMatchObject({ text: '#1 Resource pressure (medium confidence)', tone: 'warning', action: 'investigate', actionLabel: 'Investigate root cause', pending: false })
  })
  it('says no cause is supported, with the changes to review', () => {
    expect(line({ outcome: 'no_supported_hypothesis', top_hypothesis: undefined, anomaly_count: 1 })).toMatchObject({ text: 'No cause supported · 1 change detected', action: 'review' })
    expect(line({ outcome: 'no_supported_hypothesis', top_hypothesis: undefined, anomaly_count: 12 })?.text).toBe('No cause supported · 12 changes detected')
  })
  it('says when evidence was too thin', () => {
    expect(line({ outcome: 'insufficient_evidence', top_hypothesis: undefined })).toMatchObject({ text: 'Too little evidence to judge a cause', action: 'open' })
  })
  it('states the analysis when there is no verdict', () => {
    const empty = { analysis_id: undefined, outcome: undefined, top_hypothesis: undefined }
    expect(line({ ...empty, state: 'queued' })).toMatchObject({ text: 'Analysis queued', pending: true })
    expect(line({ ...empty, state: 'running' })).toMatchObject({ text: 'Analysis running', pending: true })
    expect(line({ ...empty, state: 'failed' })).toMatchObject({ text: 'Analysis failed', tone: 'danger' })
    expect(line({ ...empty, state: 'cancelled' })?.text).toBe('Analysis cancelled')
    expect(line({ ...empty, state: 'none' })?.text).toBe('No analysis yet')
    expect(line({ ...empty, state: 'not_enabled', presented: false, analysis_enabled: true })).toBeNull()
    expect(line({ ...empty, state: 'not_enabled', presented: false, analysis_enabled: false })).toBeNull()
    expect(rcaSummaryLine(undefined)).toBeNull()
  })
  it('notes a re-analysis, a failed newer analysis and a changed archive beside the verdict', () => {
    const latest = { analysis_id: 'rca-3', revision: 3, created_at: '2026-10-05T12:20:00Z' }
    expect(line({ state: 'running', latest: { ...latest, state: 'running' } })?.text).toBe('#1 Resource pressure (medium confidence) · re-analysis running')
    expect(line({ state: 'failed', latest: { ...latest, state: 'failed' } })?.text).toBe('#1 Resource pressure (medium confidence) · latest analysis failed')
    expect(line({ archive_changed: true })?.text).toBe('#1 Resource pressure (medium confidence) · archive changed since')
  })
})

describe('rcaSummaryWithResponse', () => {
  it('turns a completed newer analysis into the verdict', () => {
    const pending = rcaTestSummary({ state: 'queued', analysis_id: undefined, outcome: undefined, top_hypothesis: undefined, latest: { analysis_id: 'rca-1', revision: 2, state: 'queued', created_at: '2026-10-05T12:10:00Z' } })
    const next = rcaSummaryWithResponse(pending, { analysis_id: 'rca-1', revision: 2, state: 'completed', presented: true, origin: 'automatic', completed_at: '2026-10-05T12:10:05Z', assessment: assessment() })
    expect(next).toMatchObject({ state: 'completed', analysis_id: 'rca-1', outcome: 'supported', origin: 'automatic', hypothesis_count: 2, anomaly_count: 2, latest: undefined })
    expect(next.top_hypothesis).toMatchObject({ id: 'hypothesis-cpu', title: 'Resource pressure', confidence: 'medium' })
  })
  it('keeps the verdict beside a failed newer analysis', () => {
    const summary = rcaTestSummary({ state: 'running', latest: { analysis_id: 'rca-3', revision: 3, state: 'running', created_at: '2026-10-05T12:20:00Z' } })
    const next = rcaSummaryWithResponse(summary, { analysis_id: 'rca-3', revision: 3, state: 'failed', presented: true })
    expect(next).toMatchObject({ state: 'failed', analysis_id: 'rca-1', outcome: 'supported' })
    expect(next.latest?.state).toBe('failed')
  })
})

describe('rcaSummaryWithLatest', () => {
  const summary = rcaTestSummary()
  it('takes a newer analysis the panel started as the newest state', () => {
    const next = rcaSummaryWithLatest(summary, { analysis_id: 'rca-3', revision: 3, state: 'queued', presented: true, origin: 'requested', created_at: '2026-10-05T12:20:00Z' })
    expect(next).toMatchObject({ state: 'queued', analysis_id: 'rca-1', outcome: 'supported', latest: { analysis_id: 'rca-3', revision: 3, state: 'queued', origin: 'requested' } })
    expect(rcaSummaryLine(next)?.text).toBe('#1 Resource pressure (medium confidence) · re-analysis queued')
  })
  it('says at once that the leading cause was accepted in the panel, or raised again', () => {
    const accepted = { reason: 'known', accepted_by: 'Ann', expires_at: '2026-11-01T09:00:00Z', text: 'Accepted until 2026-11-01 09:00 UTC by Ann: known' }
    const view = rcaTestReportView()
    const response = (label?: typeof accepted) => ({ analysis_id: 'rca-1', revision: 2, state: 'completed' as const, presented: true, view: { ...view, attention_hypothesis_id: label && 'hypothesis-next', hypotheses: [...view.hypotheses.map(h => h.rank === 1 ? { ...h, accepted: label } : h), { ...view.hypotheses[1], id: 'hypothesis-next', rank: 3 }] } })
    const next = rcaSummaryWithLatest(summary, response(accepted))!
    // The one the server names, not the next in the list.
    expect(next.attention_hypothesis?.id).toBe('hypothesis-next')
    expect(rcaSummaryLine(next)).toMatchObject({ text: '#1 Resource pressure (medium confidence, accepted)', tone: 'info' })
    const raised = rcaSummaryWithLatest(next, response())!
    expect(raised.attention_hypothesis).toBeUndefined()
    expect(rcaSummaryLine(raised)).toMatchObject({ text: '#1 Resource pressure (medium confidence)', tone: 'warning' })
    expect(rcaSummaryWithLatest(summary, response())).toBe(summary)
  })
  it('takes the panel\'s newer completed analysis as the verdict', () => {
    const next = rcaSummaryWithLatest(summary, { analysis_id: 'rca-3', revision: 3, state: 'completed', presented: true, origin: 'requested', assessment: assessment() })
    expect(next).toMatchObject({ state: 'completed', analysis_id: 'rca-3', revision: 3, origin: 'requested', latest: undefined })
  })
  it('stops calling cancelled analyses pending, whichever the panel shows', () => {
    const at = (revision: number) => ({ analysis_id: `rca-${revision}`, revision, state: 'cancelled' as const, presented: true })
    const running = rcaTestSummary({ state: 'running', latest: { analysis_id: 'rca-3', revision: 3, state: 'running', created_at: '2026-10-05T12:20:00Z' } })
    const next = [at(3), at(4), { analysis_id: 'rca-1', revision: 2, state: 'completed' as const, presented: true, assessment: assessment() }].reduce(rcaSummaryWithLatest, running)
    expect(next).toMatchObject({ state: 'cancelled', analysis_id: 'rca-1', outcome: 'supported', latest: { analysis_id: 'rca-4', state: 'cancelled' } })
  })
  it('changes nothing for the same or an older analysis', () => {
    expect(rcaSummaryWithLatest(summary, { analysis_id: 'rca-1', revision: 2, state: 'completed', presented: true, assessment: assessment() })).toBe(summary)
    const newer = rcaTestSummary({ state: 'running', latest: { analysis_id: 'rca-4', revision: 4, state: 'running', created_at: '2026-10-05T12:30:00Z' } })
    expect(rcaSummaryWithLatest(newer, { analysis_id: 'rca-3', revision: 3, state: 'completed', presented: true, assessment: assessment() })).toBe(newer)
    expect(rcaSummaryWithLatest(summary, { state: 'none', presented: true })).toBe(summary)
    const off = rcaTestSummary({ state: 'not_enabled', presented: false })
    expect(rcaSummaryWithLatest(off, { analysis_id: 'rca-3', revision: 3, state: 'queued', presented: false })).toBe(off)
  })
})

describe('rcaLargestChanges', () => {
  it('ranks by peak z, so changes in different units compare', () => {
    const a = assessment()
    expect(rcaLargestChanges(a).map(x => x.id)).toEqual(['anomaly-sym', 'anomaly-cpu'])
    expect(rcaLargestChanges(a, 1).map(x => x.id)).toEqual(['anomaly-sym'])
    expect(rcaLargestChanges(a, 0)).toEqual([])
  })
  it('ranks bursts that keep coming back last, however large', () => {
    const a = assessment()
    const logs = Array.from({ length: 5 }, (_, i) => ({ ...a.anomalies[1], id: `log-${i}`, series: `event/logs/SERVICE-${i}/error_log`, role: 'cause', peak_z: 200, recurring: true }))
    const first = { ...logs[0], id: 'log-first', peak_z: 5, recurring: undefined }
    const all = { ...a, hypotheses: [], anomalies: [...logs, first, ...a.anomalies] }
    expect(rcaLargestChanges(all).map(x => x.id)).toEqual(['anomaly-sym', 'anomaly-cpu', 'log-first', 'log-1', 'log-2'])
    expect(rcaTimelineOverlays(all, [], 2).filter(o => o.kind === 'anomaly').map(o => o.id)).toEqual(['anomaly-anomaly-sym', 'anomaly-anomaly-cpu'])
  })
})

describe('changes that chance explains', () => {
  it('are listed but count for nothing', () => {
    const a = assessment()
    const before = rcaChangeCount(a)
    const all = { ...a, anomalies: [...a.anomalies, { ...a.anomalies[0], id: 'chance', series: 'transaction/Other/p95_ms', role: 'symptom', peak_z: 300, fdr_rejected: true }] }
    expect(rcaChangeCount(all)).toBe(before)
    expect(rcaAnomalyCountText(all)).toBe(`${rcaAnomalyCountText(a)}, 1 within chance`)
    expect(rcaLargestChanges(all).map(x => x.id)).not.toContain('chance')
  })
})

describe('anomaly roles', () => {
  // Checkout slowed because its payment did; the payment's own series moved
  // the most, and its action's twice.
  const withDetail = (recorded: boolean) => {
    const a = assessment()
    const base = a.anomalies[1]
    const of = (id: string, series: string, role: string, peak_z: number) => ({ ...base, id, series, peak_z, ...(recorded ? { role } : {}) })
    return { ...a, hypotheses: [], anomalies: [
      of('act', 'action/POST /pay/p95_ms', 'detail', 90), of('act-2', 'action/POST /pay/p95_ms', 'detail', 80), of('total', 'dependency/http:pay/total_ms', 'detail', 85),
      of('dep', 'dependency/http:pay/server_ms', 'cause', 40), of('tx', 'transaction/Checkout/p95_ms', 'symptom', 12),
    ] }
  }
  it('leads with the symptom and the cause, and lists a series once', () => {
    for (const recorded of [true, false]) {
      expect(rcaLargestChanges(withDetail(recorded)).map(x => x.id)).toEqual(['tx', 'dep', 'act', 'total'])
      expect(rcaTimelineOverlays(withDetail(recorded), [], 2).filter(o => o.kind === 'anomaly').map(o => o.id)).toEqual(['anomaly-tx', 'anomaly-dep'])
      expect(rcaAnomalyCountText(withDetail(recorded))).toBe('2 and 3 of detail')
    }
    expect(rcaAnomalyCountText(assessment())).toBe('2')
  })
  it('judges actions of a run without transactions as symptoms', () => {
    const a = withDetail(false)
    expect(rcaLargestChanges({ ...a, anomalies: a.anomalies.filter(x => x.id !== 'tx') })[0].id).toBe('act')
  })
})

describe('reason and path text', () => {
  it('names signatures by their titles', () => {
    // A device's, a hub's or a load generator's metric, and the devices' own validity reasons.
    expect(rcaReasonText('mem_pss_mb of Pixel 8 held at least 420 MiB')).toBe('App memory of Pixel 8 held at least 420 MiB')
    expect(rcaReasonText('some_thing of Pixel 8 stays')).toBe('Some_thing of Pixel 8 stays')
    expect(rcaReasonText('the run was suspect from 10:00:00 to 10:01:30 (device_lost), during the symptom')).toBe('The run was suspect from 10:00:00 to 10:01:30 UTC (devices were lost during the run), during the symptom')
    expect(rcaReasonText('a supported cause lies behind this dependency: database_wait, pool_exhaustion')).toBe('A supported cause lies behind this dependency: database wait, pool exhaustion')
  })
  it('writes the times of the server\'s texts in the page\'s zone', () => {
    const say = (iso: string) => `<${iso}>`
    expect(rcaServerText('First at 2026-10-05 12:03:20 UTC in POST /pay, HTTP 503: down', say)).toBe('First at <2026-10-05T12:03:20Z> in POST /pay, HTTP 503: down')
    expect(rcaServerText('Checkout: p95 ≤ 500 ms on 2026-10-05', say)).toBe('Checkout: p95 ≤ 500 ms on 2026-10-05')
  })
  // The Go test TestRCAReasonsNameSeriesInWords has the same phrases.
  it('names series by their titles, in the title\'s own case', () => {
    const [cpu] = assessment().anomalies
    const unlisted = 'monitor/dynatrace/dt-src/builtin:service.pool usage/c1520d84bec2'
    const a = {
      ...assessment(), anomalies: [cpu, { ...cpu, id: 'slow', series: 'transaction/Add to cart/p95_ms' }],
      series_titles: { [cpu.series]: 'builtin:service.cpu.time · Dynatrace', [unlisted]: 'builtin:service.pool usage · Dynatrace', 'transaction/Add to cart/p95_ms': 'Add to cart · p95 latency' },
    }
    expect(rcaSeriesInWords(a, `${cpu.series} is connected to the symptom`, rcaReasonText)).toBe('builtin:service.cpu.time · Dynatrace is connected to the symptom')
    expect(rcaSeriesInWords(a, `the symptom's changes follow those of ${cpu.series} by 10 s`, rcaReasonText)).toBe("The symptom's changes follow those of builtin:service.cpu.time · Dynatrace by 10 s")
    expect(rcaSeriesInWords(a, 'transaction/Add to cart/p95_ms bends between 10 and 20 VUsers', rcaReasonText)).toBe('Add to cart · p95 latency bends between 10 and 20 VUsers')
  })
  it('says a cause is not connected only when the engine did', () => {
    const a = assessment()
    const path = (path: string[], reasons: string[] = []) => rcaPathText(a, { path, confidence_reasons: reasons })
    expect(path(['transaction:Checkout', 'service:SERVICE-1'])).toContain(' → cart-service')
    expect(path(['service:SERVICE-1'])).toBe('cart-service (measured on it directly)')
    expect(path([], a.hypotheses[1].confidence_reasons)).toBe('Not connected')
    expect(path([], ['the run recorded no call from the symptom to any dependency, so nothing connects this one to it'])).toBe('Not connected')
    expect(path([])).toBe('Not recorded')
  })
})

describe('rcaPatternHypotheses', () => {
  const pattern = (changes: Partial<RunArchiveErrorPattern>) => ({ signature: 's', sample: 'HTTP 503', count: 3, first_seen: '2026-10-05T12:04:00Z', latest_seen: '2026-10-05T12:05:00Z', actions: ['Checkout'], ...changes }) as RunArchiveErrorPattern
  it('finds the hypotheses whose symptom the pattern names inside their span', () => {
    expect(rcaPatternHypotheses(assessment(), pattern({})).map(h => h.id)).toEqual(['hypothesis-cpu', 'hypothesis-gc'])
  })
  it('attributes nothing to a pattern outside the span, about another action, or naming none', () => {
    expect(rcaPatternHypotheses(assessment(), pattern({ first_seen: '2026-10-05T13:00:00Z', latest_seen: '2026-10-05T13:05:00Z' }))).toEqual([])
    expect(rcaPatternHypotheses(assessment(), pattern({ actions: ['Login'] }))).toEqual([])
    expect(rcaPatternHypotheses(assessment(), pattern({ actions: [] }))).toEqual([])
  })
})

describe('rcaErrorPatternAnchor', () => {
  it('is a stable element ID per signature', () => {
    expect(rcaErrorPatternAnchor('checkout-503')).toBe(rcaErrorPatternAnchor('checkout-503'))
    expect(rcaErrorPatternAnchor('checkout-503')).not.toBe(rcaErrorPatternAnchor('login-401'))
    expect(rcaErrorPatternAnchor('checkout-503')).toMatch(/^error-pattern-[0-9a-f]{8}$/)
  })
})

describe('rcaTimelineOverlays', () => {
  it('marks cited anomalies under their hypothesis, uncited ones, invalid spans and load steps', () => {
    const overlays = rcaTimelineOverlays(assessment(), [{ at: Date.parse('2026-10-05T12:02:00Z'), label: 'Load step to 20 VUsers' }])
    const byId = Object.fromEntries(overlays.map(o => [o.id, o]))
    expect(byId['anomaly-anomaly-sym']).toMatchObject({ tone: 'danger', ref: 'hypothesis:hypothesis-cpu' })
    expect(byId['anomaly-anomaly-sym'].label).toContain('Symptom: Checkout · p95 latency')
    expect(byId['anomaly-anomaly-cpu']).toMatchObject({ tone: 'warning', ref: 'hypothesis:hypothesis-cpu' })
    expect(overlays.filter(o => o.kind === 'validity')).toHaveLength(1)
    expect(overlays.filter(o => o.kind === 'phase')[0].label).toBe('Load step to 20 VUsers')
  })
  it('opens an uncited change by its window', () => {
    const a = assessment()
    const overlays = rcaTimelineOverlays({ ...a, hypotheses: [] })
    expect(overlays.filter(o => o.kind === 'anomaly').every(o => o.tone === 'accent' && o.ref?.startsWith('window:'))).toBe(true)
  })
})

describe('timelineOverlayBands', () => {
  // Samples carry their interval's end; 10 s intervals from 12:00:10.
  const data = Array.from({ length: 12 }, (_, i) => ({ time: `t${i}`, timestampMs: Date.parse('2026-10-05T12:00:10Z') + i * 10_000 }) as MetricsHistoryPoint)
  const at = (iso: string) => Date.parse(iso)
  it('places spans and instants on the sample whose interval starts nearest', () => {
    const bands = timelineOverlayBands([
      { id: 'span', kind: 'anomaly', start: at('2026-10-05T12:00:30Z'), end: at('2026-10-05T12:01:00Z'), label: 'span', tone: 'danger' },
      { id: 'step', kind: 'phase', start: at('2026-10-05T12:00:20Z'), label: 'step', tone: 'muted' },
    ], data)
    expect(bands.map(b => [b.overlay.id, b.x1, b.x2])).toEqual([['span', 't3', 't6'], ['step', 't2', undefined]])
  })
  it('uses distinct numeric coordinates when formatted clock labels repeat', () => {
    const repeated = data.map(point => ({ ...point, time: 'same clock label' }))
    const bands = timelineOverlayBands([
      { id: 'span', kind: 'anomaly', start: at('2026-10-05T12:00:30Z'), end: at('2026-10-05T12:01:00Z'), label: 'span', tone: 'danger' },
    ], repeated, point => point.timestampMs!)
    expect(bands.map(b => [b.x1, b.x2])).toEqual([[data[3].timestampMs, data[6].timestampMs]])
  })
  it('leaves out what lies outside the samples and cuts spans at the edges', () => {
    const bands = timelineOverlayBands([
      { id: 'before', kind: 'phase', start: at('2026-10-05T11:00:00Z'), label: 'before', tone: 'muted' },
      { id: 'over', kind: 'anomaly', start: at('2026-10-05T11:59:00Z'), end: at('2026-10-05T13:00:00Z'), label: 'over', tone: 'danger' },
    ], data)
    expect(bands.map(b => [b.overlay.id, b.x1, b.x2])).toEqual([['over', 't0', 't11']])
    expect(timelineOverlayBands(undefined, data)).toEqual([])
  })
})

describe('rcaSentence', () => {
  it('says an invalid run\'s reason codes in words', () => {
    expect(rcaSentence('the run is invalid (dropped_results, generator_oom_kill), so its symptoms may differ'))
      .toBe('The run is invalid (results were dropped; a load generator container was OOM-killed), so its symptoms may differ')
    expect(rcaSentence('the evidence began before the symptom')).toBe('The evidence began before the symptom')
  })
})

describe('rcaActions', () => {
  it('turns a hypothesis into an analyst finding that says where it came from', () => {
    const a = assessment()
    const finding = rcaHypothesisFinding(a.hypotheses[0], a, 'rca-1', 2)
    expect(finding).toMatchObject({ id: '', title: 'Resource pressure', severity: 'minor' })
    expect(finding.observed).toBe('Resource pressure (medium confidence) explains Checkout · p95 latency.')
    expect(finding.root_cause).toContain('Generated hypothesis #1 of root-cause analysis rca-1 (revision 2)')
    expect(finding.root_cause).toContain('CPU stays below saturation while latency rises')
    expect(finding.evidence).toContain('began before Checkout · p95 latency')
  })
  it('takes a finding\'s severity and impact from what the hypothesis cost, not its confidence or the run\'s acceptance', () => {
    const a = assessment()
    const told = (severity: string) => ({ id: 'hypothesis-cpu', rank: 1, title: 'Resource pressure', severity, impact: [`${severity} impact: why.`, 'Checkout · p95 latency rose from 600 ms to 900 ms (+50%).'] })
    const finding = (severity: string, confidence = 'high') => rcaHypothesisFinding({ ...a.hypotheses[0], confidence: confidence as never }, a, 'rca-1', 2, told(severity))
    expect([finding('critical', 'low'), finding('major'), finding('minor'), finding('info')].map(f => f.severity)).toEqual(['major', 'major', 'minor', 'info'])
    expect(finding('critical').impact).toBe('critical impact: why.\nCheckout · p95 latency rose from 600 ms to 900 ms (+50%).')
    // Without the server's words, the assessment's own impact still ranks it.
    expect(rcaHypothesisFinding({ ...a.hypotheses[0], impact: { severity: 'major', symptom: 'anomaly-sym' } }, a, 'rca-1').severity).toBe('major')
    expect(rcaHypothesisFinding(a.hypotheses[0], a, 'rca-1')).toMatchObject({ severity: 'minor', impact: 'Checkout · p95 latency' })
  })
  it('places a timeline note at the earliest symptom onset', () => {
    const a = assessment()
    expect(rcaHypothesisAnnotation(a.hypotheses[0], a)).toMatchObject({ timestamp: '2026-10-05T12:03:20.000Z', label: 'Root cause #1: Resource pressure' })
    expect(rcaHypothesisAnnotation({ ...a.hypotheses[0], symptoms: [], chain: [] }, a)).toBeNull()
    // A target breached without a change has no onset, and its cause's is not it.
    const target = { id: 't', source: 'transaction_rule', name: 'Checkout', metric: 'p95_duration_ms', comparator: 'lte', threshold: 500, unit: 'ms', status: 'fail' }
    const steady = { ...a, state_symptoms: [{ target, state: 'no_onset' }] } as unknown as typeof a
    expect(rcaHypothesisAnnotation({ ...a.hypotheses[0], symptoms: ['t'] }, steady)).toBeNull()
  })
  it('places a timeline note at the onset the server states, when that is not the earliest', () => {
    const a = assessment()
    const told = { id: 'hypothesis-cpu', rank: 1, title: 'Resource pressure', onset: '2026-10-05T12:05:00Z', onset_symptom: 'Login · p95 latency' }
    expect(rcaHypothesisAnnotation(a.hypotheses[0], a, told)).toMatchObject({ timestamp: '2026-10-05T12:05:00.000Z', text: expect.not.stringContaining('did not begin') })
    expect(rcaHypothesisAnnotation(a.hypotheses[0], a, { ...told, changed_throughout: true })!.text).toContain('It did not begin here: Login · p95 latency already differed from the baseline run')
    expect(rcaHypothesisAnnotation(a.hypotheses[0], a, { ...told, onset_symptom: undefined, changed_throughout: true })!.text).toContain('It did not begin here: what it rests on already differed')
    // The server states no onset, so the earliest symptom's does not stand in for it.
    expect(rcaHypothesisAnnotation(a.hypotheses[0], a, { ...told, onset: undefined })).toBeNull()
  })
  it('says in a finding what the analysis does not claim of the cause', () => {
    const a = assessment()
    const told = { id: 'hypothesis-cpu', rank: 1, title: 'Resource pressure' }
    const cause = (caveats: object) => rcaHypothesisFinding(a.hypotheses[0], a, 'rca-1', 2, { ...told, ...caveats }).root_cause
    expect(cause({ place_only: true })).toMatch(/\nThis is where it happened; what caused it there is not known\.$/)
    expect(cause({ changed_throughout: true, onset_symptom: undefined })).toMatch(/\nWhat it rests on already differed from the baseline run when first judged\.$/)
    expect(cause({ changed_throughout: true, onset_symptom: 'Login · p95 latency' })).toMatch(/\nWhat it explains already differed from the baseline run when first judged\.$/)
    expect(cause({})).not.toMatch(/where it happened|already differed/)
  })
  it('carries the disproof check and the next steps, without links, into a finding and a note', () => {
    const a = assessment()
    const told = rcaTestReportView().hypotheses[0]
    expect(rcaHypothesisFinding(a.hypotheses[0], a, 'rca-1', 2, told).root_cause).toMatch(/while latency rises\nDisproof check: not met\. /)
    const draft = rcaHypothesisNoteDraft(a.hypotheses[0], a, 'link', told)
    expect(draft).toContain('Disproof check: not met. ')
    expect(draft).toContain('Next steps:\n- On cart-service, compare CPU')
    expect(draft).not.toContain('Open cart-service')
  })
  it('drafts a test note with the link that reopens the hypothesis', () => {
    const a = assessment()
    const draft = rcaHypothesisNoteDraft(a.hypotheses[0], a, 'https://apex.example/#/report/run-1?section=diagnostics&hypothesis=hypothesis-cpu')
    expect(draft).toContain('Root cause #1: Resource pressure')
    expect(draft).toContain('- Symptom: Checkout · p95 latency')
    expect(draft.trim().endsWith('hypothesis=hypothesis-cpu')).toBe(true)
  })
})
