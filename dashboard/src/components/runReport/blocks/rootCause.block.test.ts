import { describe, expect, it } from 'vitest'

import type { RcaAnalysisResponse, RcaAssessment, RcaHypothesis } from '../../../types/rca'
import { normalizeRcaAssessment, rcaConfidenceLabel, rcaSignatureLabel } from '../../rca/rcaModel'
import { rcaTestAssessment } from '../../rca/rcaTestFixture'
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

const rootCause = (presented: boolean, value: RcaAssessment = assessment()) => ({
  response: { analysis_id: 'a-1', revision: 3, origin: 'requested', presented, assessment: value } as unknown as RcaAnalysisResponse,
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
    expect(table.columns.map(column => column.label)).toEqual(['Rank', 'Hypothesis', 'Confidence', 'Explains', 'Would disprove it', 'Contradicting evidence', 'Onset', 'Confidence reasons'])
    expect(table.rows.map(row => row[0])).toEqual(['#1', '#2'])
    expect(table.rows[0][1]).toBe(rcaSignatureLabel('connection_pool_exhaustion'))
    expect(table.rows[0][2]).toBe(rcaConfidenceLabel('high'))
    expect(table.rows[0][4]).toBe('Pool waits stay flat.')
    expect(table.rows[1][4]).toBe('No falsification check is defined for this signature.')
    // No anomalies: no empty second table.
    expect(snapshot.tables).toHaveLength(1)
    expect(snapshot.notes?.some(note => note.startsWith('Evidence coverage gaps'))).toBe(true)
  })

  it('gives each hypothesis its onset and confidence reasons, and says the validity reasons in words', async () => {
    const a = rcaTestAssessment()
    const snapshot = await snapshotRootCause(context({}, { timeZone: 'UTC', rootCause: rootCause(true, normalizeRcaAssessment(a)) }))
    const [first] = snapshot.tables![0].rows
    expect(first[6]).toMatch(/12:03:20.* ± 10 s/)
    expect(first[7]).toBe("The evidence is connected to the symptom through the run's graph; The evidence began before the symptom by more than both onsets' uncertainty")
    expect(snapshot.tables![0].rows).toHaveLength(2)
    expect(snapshot.notes).toContain('Load generator statistics are missing')
    expect(snapshot.notes?.some(note => note.includes('ranked by evidence score'))).toBe(true)
    // Without a recorded anomaly there is no onset to give.
    const bare = await snapshotRootCause(context({}, { rootCause: rootCause(true) }))
    expect(bare.tables![0].rows[0].slice(6)).toEqual(['Not recorded', 'No reason recorded'])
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
