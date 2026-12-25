import type { ProvisionalReading } from '../types/provisionalReading'

/** A provisional reading as the controller sends it (tests only). */
export function provisionalReadingFixture(overrides: Partial<ProvisionalReading> = {}): ProvisionalReading {
  return {
    schema_version: 'apexload.root_cause_provisional.v1',
    label: 'Provisional',
    test_id: 'run-1',
    project_id: 'project-1',
    generation: 1,
    sequence: 1,
    state: 'reading',
    level: { start: '2026-12-20T10:00:30Z', end: '2026-12-20T10:04:00Z', vusers: 20, label: '20 VUsers' },
    evidence_through: '2026-12-20T10:04:00Z',
    computed_at: '2026-12-20T10:04:02Z',
    validity: { verdict: 'suspect', reasons: ['A load generator held high CPU'] },
    changes: [{ title: 'Checkout P95', direction: 'increase', amount: '+240 ms', onset: '2026-12-20T10:02:10Z' }],
    possible_explanations: [{ title: 'Resource pressure', confidence: 'low', reasons: ['No approved mapping links them'], evidence: ['Orders CPU (+30%)'] }],
    missing_evidence: ['Comparison with a baseline run', 'Approved system mappings'],
    ...overrides,
  }
}
