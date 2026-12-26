import { describe, expect, it } from 'vitest'

import type { RcaAnalysisResponse, RcaAssessment, RcaHypothesis, ReportRootCause } from '../../../types/rca'
import { normalizeRcaAssessment, rcaConfidenceLabel, rcaSignatureLabel } from '../../rca/rcaModel'
import { rcaTestImpact, rcaTestAssessment, rcaTestReportView } from '../../rca/rcaTestFixture'
import { rootCauseBlock, snapshotRootCause } from './rootCause'
import { context } from './timeErrorsTestFixtures'

const hypothesis = (rank: number, signature: string, extra: Partial<RcaHypothesis> = {}): RcaHypothesis => ({
  id: `h${rank}`,
  signature,
  symptoms: [],
  rank,
  score: 1 / rank,
  confidence: rank === 1 ? 'high' : 'low',
  confidence_reasons: [],
  chain: [],
  supporting: [],
  contradicting: [],
  competing: [],
  falsification: '',
  limitations: [],
  nodes: [],
  ...extra,
})

const assessment = (extra: Partial<RcaAssessment> = {}): RcaAssessment => ({
  schema_version: 'rca.v2',
  analysis_id: 'a-1',
  revision: 3,
  series_titles: { 'transaction/Checkout/error_rate': 'Checkout · error rate', 'transaction/Checkout/p95_ms': 'Checkout · p95 latency' },
  inputs: {} as RcaAssessment['inputs'],
  acceptance: { status: 'ok', details: [] },
  validity: { verdict: 'valid', reasons: [] } as unknown as RcaAssessment['validity'],
  anomalies: [],
  hypotheses: [hypothesis(1, 'connection_pool_exhaustion', { falsification: 'Pool waits stay flat.' }), hypothesis(2, 'gc_pause')],
  outcome: 'supported',
  coverage: [{ evidence: 'traces', status: 'partial' }],
  limitations: [],
  ...extra,
})

// A completed analysis comes with the server's view of it.
const rootCause = (presented: boolean, value: RcaAssessment = assessment(), view?: Partial<ReportRootCause>) => ({
  response: { analysis_id: 'a-1', revision: 3, origin: 'requested', presented, assessment: value, ...(view ? { view: { hypotheses: [], ...view } } : {}) } as unknown as RcaAnalysisResponse,
  loading: false,
  error: '',
})

describe('root cause block', () => {
  it('lists the presented hypotheses in rank order, in the panel\'s words', async () => {
    const snapshot = await snapshotRootCause(context({}, { rootCause: rootCause(true) }))
    expect(snapshot.scope).toMatch(/^Whole run · .* analysis, revision 3/)
    expect(snapshot.facts?.[0]).toMatchObject({ label: 'Outcome', tone: 'good' })
    expect(snapshot.facts?.[0].value).toContain('2 supported hypotheses')
    const table = snapshot.tables![0]
    expect(table.caption).toBe('Hypotheses')
    expect(table.columns.map(column => column.label)).toEqual(['Rank', 'Hypothesis', 'Confidence', 'Explains', 'Impact', 'Added time', 'Path', 'Would disprove it', 'Contradicting evidence', 'Onset', 'Confidence reasons', 'Disproof check', 'Next steps', 'Likely owner'])
    expect(table.rows.map(row => row[0])).toEqual(['#1', '#2'])
    expect(table.rows[0][1]).toBe(rcaSignatureLabel('connection_pool_exhaustion'))
    expect(table.rows[0][2]).toBe(rcaConfidenceLabel('high'))
    expect(table.rows[0][4]).toBe('Not recorded')
    expect(table.rows[0][5]).toBe('Not known')
    expect(table.rows[0][7]).toBe('Pool waits stay flat.')
    expect(table.rows[1][7]).toBe('No falsification check is defined for this signature.')
    // No anomalies: no empty second table.
    expect(snapshot.tables).toHaveLength(1)
    expect(snapshot.notes?.some(note => note.startsWith('Evidence coverage gaps'))).toBe(true)
  })

  it('tells the analysis in the server\'s words, with its times in the report\'s zone', async () => {
    const presented = rootCause(true)
    presented.response.view = rcaTestReportView()
    const snapshot = await snapshotRootCause(context({}, { timeZone: 'America/Chicago', rootCause: presented }))
    expect(snapshot.notes?.[0]).toBe('Checkout · p95 latency rose by 300 ms, consistent with resource pressure (medium confidence).')
    const told = snapshot.tables!.find(t => t.caption === 'What the analysis found')!
    // The hypotheses' own table says what each cost, in the same words.
    presented.response.view.hypotheses[0].id = 'h1'
    const [first] = (await snapshotRootCause(context({}, { rootCause: presented }))).tables![0].rows
    expect(first[4]).toBe(rcaTestImpact.join(' '))
    // How likely a cause is and what that rests on, once it is measured.
    expect(first[10]).not.toContain('were right')
    presented.response.view.hypotheses[0].probability_text = 'about 81.5% of such causes were right'
    presented.response.view.confidence_model = ['Model m1 was fitted to 48 labelled trials.']
    presented.response.view.change_tests = ['Symptoms: 4 tests for a change.']
    const calibrated = await snapshotRootCause(context({}, { rootCause: presented }))
    expect(calibrated.tables![0].rows[0][10]).toContain('about 81.5% of such causes were right')
    expect(calibrated.notes).toContain('How confidence was measured: Model m1 was fitted to 48 labelled trials.')
    expect(calibrated.notes).toContain('Changes tested against chance: Symptoms: 4 tests for a change.')
    // A link is of no use on paper.
    expect(first.slice(-3)).toEqual([
      'not met. builtin:service.cpu.time · Dynatrace changed as the cause would.',
      'On cart-service, compare CPU and memory with their limits and requests, before and during the symptom. Likely fix: give it more CPU or memory, or add replicas.',
      'Service owner',
    ])
    expect(told.rows.map(row => row[0])).toEqual(['What happened', 'When', 'How much', 'What is missing'])
    expect(told.rows[1][1]).toMatch(/7:03:20.* ± 10 s and had not recovered/)
    expect(told.rows[1][1]).not.toContain('UTC')
  })

  it('lists what became of every cause, as the exports do', async () => {
    const presented = rootCause(true)
    presented.response.view = rcaTestReportView()
    const snapshot = await snapshotRootCause(context({}, { rootCause: presented }))
    const table = snapshot.tables!.find(t => t.caption === 'Causes considered')!
    expect(table.rows).toEqual([
      ['Resource pressure', 'Supported', 'Hypothesis #1 (medium confidence)', ''],
      ['Database wait', 'Not measured', 'Nothing measured database waits', ''],
    ])
    expect(snapshot.notes).toContain(`Decision needed: ${rcaTestReportView().decision}`)
    expect(snapshot.notes).toContain(`Causes considered: ${rcaTestReportView().causes_summary}`)
    expect(snapshot.notes).toContain('Also observed in the run, not ranked as causes: Oracle DB: Oracle database telemetry needs review (warning). lock waits peaked at 4.0.')
  })

  it('names the tables it has no room for', async () => {
    const change = 'Checkout · p95 latency (+300 ms, against earlier intervals at the same load) from 2026-10-05 12:03:20 UTC'
    const presented = rootCause(true, normalizeRcaAssessment(rcaTestAssessment()), rcaTestReportView({
      changes: ['Build changed'], targets: [{ target: 'Checkout: p95 duration ≤ 500 ms', status: 'fail', findings: [change] }],
      contributions: [{ change, steps: ['POST /pay: +270 ms mean, 90% of the change'] }], errors: [{ change, details: ['Only failed results changed'] }],
    }))
    const snapshot = await snapshotRootCause(context({}, { rootCause: presented }))
    expect(snapshot.tables).toHaveLength(6)
    expect(snapshot.notes?.[0]).toBe('On the page only: changed since the baseline; steps behind each change; results behind each change; the count of causes considered, left out.')
    expect(snapshot.tables!.map(t => t.caption)).toEqual(['Hypotheses', 'What the analysis found', 'Causes considered', 'Anomalies', 'Breached targets', 'Limitations'])
  })

  it('lists the limitations of the analysis and of each hypothesis', async () => {
    const snapshot = await snapshotRootCause(context({}, { rootCause: rootCause(true, assessment(), rcaTestReportView({ limitations: ['Only the 200 largest changes were kept', 'Read from 2026-10-05 12:03:20 UTC on'] })) }))
    const rows = snapshot.tables!.find(t => t.caption === 'Limitations')!.rows
    expect(rows.map(row => row[0])).toEqual(['The analysis', 'The analysis', '#1 Resource pressure'])
    expect(rows[0][1]).toBe('Only the 200 largest changes were kept')
    expect(rows[1][1]).not.toContain('UTC')
    expect(rows[2][1]).toBe('The competing cause Database wait could not be judged: db wait not measured')
  })

  it('keeps every caveat when there are more notes than a block holds, and names what it left out', async () => {
    const presented = rootCause(true, assessment({
      validity: { verdict: 'suspect', reasons: ['generator_gc'] } as unknown as RcaAssessment['validity'],
    }))
    Object.assign(presented.response, { archive_changed: true, view: { ...rcaTestReportView(), baseline_selection: 'No baseline was chosen: the run is of no saved scenario.', faults: ['#1 A, with #2 B'], confidence_model: ['Fitted.'], change_tests: ['Tested.'] } })
    const { notes = [] } = await snapshotRootCause(context({}, { rootCause: presented }))
    expect(notes).toHaveLength(8)
    expect(notes).toContain('This analysis judged an earlier revision of the run\'s archive; evidence archived since is not in it.')
    expect(notes).toContain('Evidence coverage gaps: Traces (Partial).')
    expect(notes[0]).toBe('On the page only: how the baseline was chosen; how hypotheses are ranked; the count of causes considered; how confidence was measured; changes tested against chance, left out.')
  })

  it('says a change was there from the first judged moment, not that it began then', async () => {
    const a = rcaTestAssessment()
    const cause = a.anomalies[1]
    a.anomalies = a.anomalies.map(item => ({ ...item, scope: 'load' as const }))
    a.detection = { ...a.detection, params: { ...a.detection?.params, level_settle_ns: 30e9 }, levels: [{ start: cause.onset, end: cause.end }] } as unknown as RcaAssessment['detection']
    const snapshot = await snapshotRootCause(context({}, { rootCause: rootCause(true, normalizeRcaAssessment(a)) }))
    expect(snapshot.tables!.find(t => t.caption === 'Anomalies')!.rows[1][2]).toMatch(/^Already differed from the baseline run when first judged, at /)
  })

  it('tells contradicting evidence in the words the panel uses, not by where it is stored', async () => {
    const event = { id: 'e', kind: 'event', locator: 'monitor_events.jsonl#e', title: 'Pod restarted', source: 'k8s' }
    const value = assessment({ hypotheses: [hypothesis(1, 'gc_pause', { contradicting: [event] as unknown as RcaHypothesis['contradicting'] })] })
    const snapshot = await snapshotRootCause(context({}, { rootCause: rootCause(true, value) }))
    expect(snapshot.tables![0].rows[0][8]).toBe('Pod restarted (event of k8s)')
  })

  it('says what follows from what', async () => {
    const value = assessment({ hypotheses: [hypothesis(1, 'database_wait'), hypothesis(2, 'pool_exhaustion', { secondary_to: 'h1' })], faults: [{ root: 'h1', members: ['h1', 'h2'], symptoms: [] }] })
    const faults = [`#1 Database wait, with #2 ${rcaSignatureLabel('pool_exhaustion')}`]
    const snapshot = await snapshotRootCause(context({}, { rootCause: rootCause(true, value, { faults }) }))
    expect(snapshot.tables![0].rows[1][3]).toBe('No symptom recorded. Follows from #1 Database wait')
    expect(snapshot.notes).toContain(`Faults and what follows from them: #1 Database wait, with #2 ${rcaSignatureLabel('pool_exhaustion')}.`)
  })

  it('lists what the server says of each change, with its times in the report\'s zone', async () => {
    const change = (clock: string) => `Checkout · error rate (+30 pts, against the baseline run) from 2026-10-05 ${clock} UTC`
    const view = {
      contributions: ['12:03:20', '12:40:00'].map(clock => ({ change: change(clock), steps: ['POST /pay: +600 failures, 100% of the change'] })),
      attributions: [{ change: change('12:03:20'), lines: ['The mean changed by +200 ms over 100 instances against 90', 'Server time: +150 ms, 75% of the added time, rising from 2026-10-05 12:03:20 UTC'] }],
      errors: [{ change: change('12:03:20'), details: ['First at 2026-10-05 12:03:20 UTC in POST /pay, HTTP 503'] }],
    }
    const snapshot = await snapshotRootCause(context({}, { timeZone: 'America/Chicago', rootCause: rootCause(true, assessment({ hypotheses: [] }), view) }))
    const rows = (caption: string) => snapshot.tables!.find(t => t.caption === caption)!.rows
    // Two alike changes of one series are told apart by when they began.
    expect(rows('Steps behind each change').map(row => String(row[0]).match(/7:\d\d:\d\d/)?.[0])).toEqual(['7:03:20', '7:40:00'])
    expect(rows('Steps behind each change')[0][1]).toBe('POST /pay: +600 failures, 100% of the change')
    expect(rows('Where the added time went').map(row => row[1])).toEqual(['The mean changed by +200 ms over 100 instances against 90', expect.stringMatching(/rising from .*7:03:20/)])
    expect(rows('Results behind each change')[0][1]).toMatch(/^First at .*7:03:20.* in POST \/pay, HTTP 503$/)
    expect(JSON.stringify(snapshot.tables)).not.toContain('UTC')
  })

  it('says when a larger change took over', async () => {
    const change = {
      id: 'a1', series: 'transaction/Checkout/error_rate', onset: '2026-10-05T12:03:20Z', end: '2026-10-05T12:06:00Z', onset_uncertainty_ns: 0, scope: 'time', direction: 'increase',
      recovered: false, superseded: true, level: '', effect: 30, unit: '%', peak_z: 9, baseline: {}, evidence: [],
    } as unknown as RcaAssessment['anomalies'][number]
    const anomalies = [change, { ...change, id: 'a2', onset: '2026-10-05T12:40:00Z', superseded: false }]
    const snapshot = await snapshotRootCause(context({}, { rootCause: rootCause(true, assessment({ hypotheses: [], anomalies })) }))
    expect(snapshot.tables!.find(t => t.caption === 'Anomalies')!.rows.map(row => row[4])).toEqual(['No, a larger change took over', 'No'])
  })

  it('lists breached targets and does not say nothing was found', async () => {
    const targets = [{ target: 'Checkout: p95 duration ≤ 500 ms', status: 'fail', findings: ['No change found at any one steady load'] }]
    const snapshot = await snapshotRootCause(context({}, { rootCause: rootCause(true, assessment({ outcome: 'no_supported_hypothesis', hypotheses: [] }), { targets }) }))
    expect(snapshot.tables!.find(t => t.caption === 'Breached targets')?.rows).toEqual([['Checkout: p95 duration ≤ 500 ms', 'Failed', 'No change found at any one steady load']])
    expect(snapshot.notes?.some(note => note.includes('disprove'))).toBe(false)
  })

  it('lists what changed since the baseline, without a commit', async () => {
    const presented = rootCause(true)
    presented.response.view = rcaTestReportView({ baseline_selection: 'No baseline was chosen: the run is of no saved scenario.', changes: ['Build changed', 'Pacing of shop changed'], changes_with_build: ['Build changed from cafe to beef', 'Pacing of shop changed'] })
    const snapshot = await snapshotRootCause(context({}, { rootCause: presented }))
    expect(JSON.stringify(snapshot)).not.toContain('cafe')
    expect(snapshot.tables!.find(t => t.caption === 'Changed since the baseline')?.rows).toEqual([['Build changed'], ['Pacing of shop changed']])
    expect(snapshot.notes).toContain('No baseline was chosen: the run is of no saved scenario.')
  })

  it('lists what ran out or bends as the load grew', async () => {
    const load_response = ['Checkout · p95 latency bends between 30 and 40 VUsers (strong fit)']
    const snapshot = await snapshotRootCause(context({}, { rootCause: rootCause(true, assessment(), { load_response }) }))
    expect(snapshot.tables!.find(t => t.caption === 'As the load grew')?.rows).toEqual([['Checkout · p95 latency bends between 30 and 40 VUsers (strong fit)']])
  })

  it('gives each hypothesis its onset and confidence reasons, and says the validity reasons in words', async () => {
    const a = rcaTestAssessment()
    a.hypotheses[1].confidence_reasons = [`${a.anomalies[0].series} is connected to the symptom through the run's graph`]
    const snapshot = await snapshotRootCause(context({}, { timeZone: 'UTC', rootCause: rootCause(true, normalizeRcaAssessment(a)) }))
    const [first] = snapshot.tables![0].rows
    expect(first[9]).toMatch(/12:03:20.* ± 10 s/)
    expect(first[10]).toBe("The evidence is connected to the symptom through the run's graph; The evidence began before the symptom by more than both onsets' uncertainty")
    expect(snapshot.tables![0].rows[1][10]).toBe("builtin:service.cpu.time · Dynatrace is connected to the symptom through the run's graph")
    expect(snapshot.tables![0].rows).toHaveLength(2)
    expect(snapshot.notes).toContain('Load generator statistics are missing.')
    expect(snapshot.notes?.some(note => note.includes('a cause comes before the dependency it lies behind'))).toBe(true)
    // Without a recorded anomaly there is no onset to give.
    const bare = await snapshotRootCause(context({}, { rootCause: rootCause(true) }))
    expect(bare.tables![0].rows[0].slice(9, 11)).toEqual(['Not recorded', 'No reason recorded'])
    // A breached target without a change has none, whatever its cause's is; the
    // codes behind a doubt of the run's own time are in words.
    const target = { id: 't', source: 'transaction_rule', name: 'Checkout', metric: 'p95_duration_ms', comparator: 'lte', threshold: 500, unit: 'ms', status: 'fail' }
    const doubt = 'the run was suspect from 10:00:00 to 10:01:00 (generator_gc), during the symptom'
    const steady = { ...a, state_symptoms: [{ target, state: 'no_onset' }], hypotheses: [{ ...a.hypotheses[0], symptoms: ['t'], confidence_reasons: [doubt], confidence_cap: { reason: doubt, window: { start: '2026-10-05T10:00:00Z', end: '2026-10-05T10:01:00Z' } } }] } as unknown as RcaAssessment
    const undated = await snapshotRootCause(context({}, { timeZone: 'America/Chicago', rootCause: rootCause(true, normalizeRcaAssessment(steady)) }))
    expect(undated.tables![0].rows[0].slice(9, 11)).toEqual(['No onset: the target was breached without a detected change', expect.stringMatching(/^Limited: The run was suspect from .*5:00:00.* to .*5:01:00.* \(a load generator was often paused for garbage collection\), during the symptom$/)])
  })

  it('gives the doubt that limits a confidence once, in the page\'s zone', async () => {
    const start = '2026-10-05T23:58:00Z'
    const reason = 'The run was suspect from 2026-10-05 23:58:00 UTC on, during the symptom'
    const doubt = 'the run was suspect from 23:58:00 on (dropped_results), during the symptom'
    const limited = assessment({ hypotheses: [hypothesis(1, 'gc_pause', { confidence_reasons: [doubt], confidence_cap: { reason: doubt } } as Partial<RcaHypothesis>)] })
    const told = { id: 'h1', rank: 1, title: 'x', reasons: [reason, 'The evidence is large'], confidence_limit: { reason: 0, times: [{ reference: 'h1', field: 'confidence_cap.window.start', at: start, text: '2026-10-05 23:58:00 UTC' }] } }
    const snapshot = await snapshotRootCause(context({}, { timeZone: 'America/Chicago', rootCause: rootCause(true, limited, { hypotheses: [told] }) }))
    expect(snapshot.tables![0].rows[0][10]).toMatch(/^Limited: The run was suspect from .*6:58:00.* on, during the symptom; The evidence is large$/)
  })

  it('says when no cause was supported', async () => {
    const snapshot = await snapshotRootCause(context({}, { rootCause: rootCause(true, assessment({ outcome: 'insufficient_evidence', hypotheses: [] })) }))
    expect(snapshot.facts?.find(fact => fact.label === 'Hypotheses')?.value).toBe('Too little evidence was measured to judge any cause.')
    expect(snapshot.tables).toEqual([])
  })

  it('is unavailable without a presented analysis', () => {
    expect(rootCauseBlock.available(context({}))).toBe(false)
    expect(rootCauseBlock.available(context({}, { rootCause: rootCause(false) }))).toBe(false)
    expect(rootCauseBlock.available(context({}, { rootCause: rootCause(true) }))).toBe(true)
  })
})
