import { afterEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import type { BrowserFinding, RunBrowserFindings } from '../browserFindingsModel'
import { browserFindingsBlock, snapshotBrowserFindings } from './browserFindings'
import type { BlockContext } from './types'

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../../../hooks/apiClient', () => ({ request: mocks.request }))

const finding = (index: number, extra: Partial<BrowserFinding> = {}): BrowserFinding => ({
  id: `f-${index}`, key: `k-${index}`, rule_set: 'browser', rule_id: 'metric.p75', rule_version: 1, category: 'application_outcome',
  metric: 'lcp', unit: 'ms', cohort: { engine: 'chromium', device_profile: 'desktop', frame_scope: 'main_frame', lifecycle_phase: 'navigation' },
  window: { start: '', end: '' }, applicable: true, statistic: 'p75', observed: 3100, good: 2500, poor: 4000, severity: 'needs_improvement',
  quality: { eligible_final: 4, unqualified_final: 0, unavailable_final: 0, censored: 0, provisional: 0 },
  baseline: { mode: 'none', status: 'not_selected' },
  evidence: { documents: [{ document_id: 'doc-000000001234abcd', source_generation: 'g', value: 3412.4, resources: '' }] },
  state: 'active', summary: `Finding ${String(index).padStart(3, '0')}`,
  ...extra,
})

const ready = (findings: BrowserFinding[]): RunBrowserFindings => ({
  run_id: 'run-1', status: 'ready',
  result: {
    schema_version: 'browser_findings.v2', rule_set: 'browser', input_fingerprint: 'x', run_id: 'run-1',
    policy: { id: 'pol-1', name: 'Web vitals', revision: 3, sha256: 'abcdef0123456789', source: 'pinned' },
    window: { start: '', end: '' },
    score: {
      version: 'browser_score.v1', score: 72.25, severity: 'needs_improvement', coverage: { observed: 2, required: 3 }, missing: ['inp'],
      components: [
        { metric: 'lcp', weight: 0.5, required: true, good: 2500, poor: 4000, observed: 3100, samples: 4, score: 60, contribution: 30 },
        { metric: 'cls', weight: 0, required: false, good: 0.1, poor: 0.25, observed: 0.0423, samples: 4 },
      ],
    },
    findings, counts: { active: findings.length, suppressed: 0 }, notes: ['Evaluated from the finalized archive.'],
  },
})

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1', report: { manifest: {} } as unknown as RunArchiveReport, history: [], kpis: [], population: 'transaction', populationLabel: 'Transactions', timeZone: 'UTC', scoreboard: { rows: [] },
  projectId: 'proj-7', hasBrowserEvidence: true, ...overrides,
})

describe('browser findings block', () => {
  afterEach(() => mocks.request.mockReset())

  it('reads the panel\'s findings call and captures the score, its components and the findings', async () => {
    mocks.request.mockResolvedValue(ready([finding(2), finding(1, { state: 'suppressed', reason: 'engine_not_applicable' })]))
    const snapshot = await snapshotBrowserFindings(context())
    expect(mocks.request).toHaveBeenCalledWith('/tests/run-1/archive/browser-findings?project_id=proj-7', expect.anything())
    expect(snapshot.scope).toBe('Browser findings · 2 findings')
    expect(snapshot.facts?.find(fact => fact.label === 'Score')).toEqual({ label: 'Score', value: '72.3/100 (needs improvement)', tone: 'warn' })
    expect(snapshot.facts?.find(fact => fact.label === 'Policy')?.value).toBe("Web vitals revision 3 (the run's pinned policy) · sha256 …23456789")
    expect(snapshot.facts?.find(fact => fact.label === 'Missing')?.value).toBe('INP')
    const [components, findings] = snapshot.tables!
    expect(components.columns.map(column => column.label)).toEqual(['Metric', 'Weight', 'p75', 'Good / poor', 'Component', 'Contribution', 'Samples'])
    expect(components.rows[0]).toEqual(['LCP', '0.5', '3100 ms', '2500 ms / 4000 ms', '60.0', '30.0', '4'])
    expect(components.rows[1]).toEqual(['CLS (not weighted)', '0', '0.042', '0.100 / 0.250', 'Unscored', '—', '4'])
    // Active first, as the panel lists them.
    expect(findings.rows.map(row => row[1])).toEqual(['needs improvement', 'suppressed: outside the policy’s engines'])
    expect(findings.rows[0].slice(0, 1)).toEqual(['LCP · chromium · desktop'])
    expect(findings.rows[0][3]).toBe('3412 ms (document …1234abcd)')
    expect(findings.rows[0][4]).toBe('Baseline (none): not selected.')
    expect(snapshot.notes).toContain('Evaluated from the finalized archive.')
  })

  it('caps the findings at 50 and says so in the scope', async () => {
    mocks.request.mockResolvedValue(ready(Array.from({ length: 73 }, (_, index) => finding(index))))
    const snapshot = await snapshotBrowserFindings(context())
    expect(snapshot.tables?.[1].rows).toHaveLength(50)
    expect(snapshot.scope).toBe('Browser findings · first 50 of 73 findings')
    expect(snapshot.notes?.some(note => note.includes('23 more'))).toBe(true)
  })

  it('says what the page says of a run without an evaluation', async () => {
    mocks.request.mockResolvedValue({ run_id: 'run-1', status: 'not_evaluated' })
    const snapshot = await snapshotBrowserFindings(context())
    expect(snapshot.tables).toEqual([])
    expect(snapshot.notes?.[0]).toMatch(/^This run has no browser evaluation\. It pinned no browser policy/)
  })

  it('has no view and is unavailable without browser evidence', () => {
    expect(browserFindingsBlock.toDefinitionView({})).toBeUndefined()
    expect(browserFindingsBlock.available(context())).toBe(true)
    expect(browserFindingsBlock.available(context({ hasBrowserEvidence: false }))).toBe(false)
    expect(browserFindingsBlock.available(context({ report: null }))).toBe(false)
  })
})
