import type { RcaAnalysisResponse, RcaAssessment, RcaHistory, RcaHypothesisCharts, RcaMappingCandidates, RcaNarrative, RcaRevisionDiff, ReportRootCause, ReportRootCauseSummary } from '../../types/rca'

// The titles the server sends for the series the tests use.
export const rcaTestSeriesTitles: Record<string, string> = {
  'monitor/dynatrace/dt-src/builtin:service.cpu.time/abcdef012345': 'builtin:service.cpu.time · Dynatrace',
  'monitor/prometheus/prom/jvm_gc_seconds_rate/0123456789ab': 'jvm_gc_seconds_rate · Prometheus',
  'monitor/prometheus/prom/pool_used/0123456789ab': 'pool_used · Prometheus',
  'transaction/Checkout/p95_ms': 'Checkout · p95 latency',
}

// A completed assessment for tests: Checkout's p95 rose at 12:03:20 after the
// cart service's CPU rose at 12:02:30, right after a load step to 20 VUsers.
// Lists the controller leaves empty are null, as Go sends them.
export function rcaTestAssessment(): RcaAssessment {
  return {
    schema_version: 'apexload.root_cause.v2',
    analysis_id: 'rca-1',
    revision: 2,
    series_titles: rcaTestSeriesTitles,
    inputs: { archive: 'sha256:archive', evidence_revision: 1, engine: 'apexload.rca.engine.v2+test', signature_set: 'signatures.v1' },
    acceptance: { status: 'breached', details: ['Checkout p95 3,100 ms exceeds 2,000 ms'] },
    validity: { rules_version: 'validity.v1', verdict: 'unknown', reasons: ['generator_stats_missing'], windows: [
      { start: '2026-10-05T12:04:30Z', end: '2026-10-05T12:04:40Z', verdict: 'suspect', findings: [{ rule: 'generator_cpu', generator: 'gen-1', value: 92, threshold: 85 }] },
      { start: '2026-10-05T12:04:40Z', end: '2026-10-05T12:04:50Z', verdict: 'valid', findings: [] },
    ], limitations: null as never },
    anomalies: [
      {
        id: 'anomaly-cpu', series: 'monitor/dynatrace/dt-src/builtin:service.cpu.time/abcdef012345',
        onset: '2026-10-05T12:02:30Z', end: '2026-10-05T12:06:00Z', onset_uncertainty_ns: 10e9,
        scope: 'time', direction: 'increase', recovered: false, level: '', effect: 60, unit: '%', peak_z: 8,
        baseline: {}, evidence: [{ id: 'evidence-cpu', kind: 'monitor_series', locator: 'monitor_points.jsonl#monitor/dynatrace/dt-src/builtin:service.cpu.time/abcdef012345?from=2026-10-05T12:02:30Z' }],
      },
      {
        id: 'anomaly-sym', series: 'transaction/Checkout/p95_ms',
        onset: '2026-10-05T12:03:20Z', end: '2026-10-05T12:06:00Z', onset_uncertainty_ns: 10e9,
        scope: 'time', direction: 'increase', recovered: false, level: '', effect: 300, unit: 'ms', peak_z: 9,
        baseline: {}, evidence: [{ id: 'evidence-sym', kind: 'interval', locator: 'interval_distributions.jsonl#transaction=Checkout?from=2026-10-05T12:03:20Z' }],
      },
    ],
    hypotheses: [
      {
        id: 'hypothesis-cpu', signature: 'resource_pressure', symptoms: ['anomaly-sym'], rank: 1, score: 0.82, confidence: 'medium',
        confidence_reasons: ['the evidence is connected to the symptom through the run\'s graph', 'the evidence began before the symptom by more than both onsets\' uncertainty'],
        chain: [{ from: 'anomaly-cpu', to: 'anomaly-sym', relation: 'precedes' }],
        supporting: [{ id: 'evidence-cpu', kind: 'monitor_series', locator: 'monitor_points.jsonl#monitor/dynatrace/dt-src/builtin:service.cpu.time/abcdef012345' }],
        contradicting: [], competing: ['garbage_collection'],
        falsification: 'CPU stays below saturation while latency rises',
        limitations: ['competing database_wait could not be judged: db_wait not measured'],
        nodes: ['service:SERVICE-1'],
      },
      {
        id: 'hypothesis-gc', signature: 'garbage_collection', symptoms: ['anomaly-sym'], rank: 2, score: 0.4, confidence: 'low',
        confidence_reasons: ['no used graph path connects the evidence to the symptom; approve the dependency\'s mapping to connect it'],
        chain: null as never, supporting: [], contradicting: [{ id: 'evidence-gc', kind: 'monitor_series', locator: 'monitor_points.jsonl#monitor/prometheus/prom/jvm_gc_seconds_rate/0123456789ab' }],
        competing: ['resource_pressure'], falsification: 'GC pauses stay flat while latency rises', limitations: [], nodes: [],
      },
    ],
    outcome: 'supported',
    verdicts: [{
      symptom: 'anomaly-sym', series: 'transaction/Checkout/p95_ms', not_applicable: ['cold_start'],
      signatures: [
        { signature: 'resource_pressure', verdict: 'supported', hypothesis_id: 'hypothesis-cpu' },
        { signature: 'database_wait', verdict: 'missing_evidence', missing: ['db_wait'] },
      ],
    }],
    coverage: [
      { evidence: 'transactions', status: 'complete' },
      { evidence: 'monitor_sources', status: 'partial', detail: '1 of 2 sources reported' },
    ],
    limitations: [{ code: 'validity_caps_confidence', detail: 'run validity is unknown, so confidence is at most medium' }],
    detection: {
      status: 'complete', params_version: 'detect.v1', params: { level_settle_ns: 30e9 }, series_evaluated: 12, series_excluded: 0,
      levels: [
        { start: '2026-10-05T12:00:30Z', end: '2026-10-05T12:02:00Z', vusers: 10 },
        { start: '2026-10-05T12:02:30Z', end: '2026-10-05T12:08:00Z', vusers: 20 },
      ],
      spikes: null as never,
    },
    graph: { schema: 'apexload.rca.graph.v1', nodes: [{ id: 'service:SERVICE-1', kind: 'service', label: 'cart-service' }], edges: null as never, cycles: null as never },
    capacity: null as never,
    littles_law: null as never,
  }
}

export function rcaTestResponse(overrides: Partial<RcaAnalysisResponse> = {}): RcaAnalysisResponse {
  return {
    analysis_id: 'rca-1', revision: 2, state: 'completed', created_at: '2026-10-05T12:10:00Z', completed_at: '2026-10-05T12:10:05Z',
    presented: true, series_titles: rcaTestSeriesTitles, assessment: rcaTestAssessment(), view: rcaTestReportView(), ...overrides,
  }
}

// rcaTestNarrative is the assessment above as the controller's newRCANarrative
// tells it.
export const rcaTestNarrative: RcaNarrative = {
  version: 'rca_narrative.v1', template: 'supported',
  headline: 'Checkout · p95 latency rose by 300 ms, consistent with resource pressure (medium confidence).',
  claims: [
    { kind: 'what', text: 'Resource pressure is the leading hypothesis: builtin:service.cpu.time · Dynatrace (+60 pts) began before Checkout · p95 latency.', references: ['hypothesis-cpu', 'anomaly-sym', 'anomaly-cpu'], hypothesis_id: 'hypothesis-cpu' },
    { kind: 'when', text: 'Checkout · p95 latency began to change at Oct 5, 2026, 12:03:20 PM UTC ± 10 s and had not recovered when its load level ended at Oct 5, 2026, 12:06:00 PM UTC.', references: ['anomaly-sym'], hypothesis_id: 'hypothesis-cpu', values: [
      { reference: 'anomaly-sym', field: 'onset', at: '2026-10-05T12:03:20Z', text: 'Oct 5, 2026, 12:03:20 PM UTC' },
      { reference: 'anomaly-sym', field: 'end', at: '2026-10-05T12:06:00Z', text: 'Oct 5, 2026, 12:06:00 PM UTC' },
    ] },
    { kind: 'magnitude', text: 'Checkout · p95 latency rose by 300 ms against earlier intervals at the same load. Minor impact: no SLA was breached.', references: ['anomaly-sym', 'hypothesis-cpu'], hypothesis_id: 'hypothesis-cpu', values: [{ reference: 'anomaly-sym', field: 'effect', value: 300, unit: 'ms' }] },
    { kind: 'missing', text: 'Causes that could not be judged: database wait.', references: ['anomaly-sym'] },
  ],
}

// rcaTestImpact is what the assessment above, from before the engine recorded an
// impact, tells of it.
export const rcaTestImpact = [
  'Minor impact: no SLA was breached.',
  'Checkout · p95 latency rose by 300 ms against earlier intervals at the same load.',
  'It had not recovered when its load level ended, 2 min 40 s after it began.',
]

// rcaTestReportView is the report's root-cause model for the assessment
// above, as the controller's reportRootCauseFromV2 builds it.
export function rcaTestReportView(overrides: Partial<ReportRootCause> = {}): ReportRootCause {
  return {
    source: 'v2', schema_version: 'apexload.root_cause.v2', analysis_id: 'rca-1', revision: 2, engine: 'apexload.rca.engine.v2+test',
    outcome: 'supported', summary: rcaTestNarrative.headline, narrative: rcaTestNarrative,
    decision: 'Accept the breach or hold the release while the likely cause is confirmed: the run breached its acceptance criteria. Whether the run is valid is not known.',
    validity: 'unknown', validity_reasons: ['generator_stats_missing'], acceptance: 'breached',
    hypotheses: [
      { id: 'hypothesis-cpu', rank: 1, title: 'Resource pressure', confidence: 'medium', severity: 'minor', explains: ['Checkout · p95 latency'],
        impact: rcaTestImpact,
        chain: ['builtin:service.cpu.time · Dynatrace (+60 pts) began before Checkout · p95 latency'], competing: ['Garbage collection'],
        reasons: ['The evidence is connected to the symptom through the run\'s graph', 'The evidence began before the symptom by more than both onsets\' uncertainty'],
        limitations: ['The competing cause Database wait could not be judged: db wait not measured'],
        falsification: 'CPU stays below saturation while latency rises',
        disproof_status: 'holds', disproof: 'not met. builtin:service.cpu.time · Dynatrace changed as the cause would.', owner: 'Service owner',
        next_steps: [
          { kind: 'check', text: 'On cart-service, compare CPU and memory with their limits and requests, before and during the symptom.' },
          { kind: 'link', text: 'Open cart-service in Dynatrace.', provider: 'dynatrace', connection_id: 'dt', url: 'https://dt.example.test/ui/entity/SERVICE-1' },
          { kind: 'fix', text: 'Likely fix: give it more CPU or memory, or add replicas.' },
        ] },
      { id: 'hypothesis-gc', rank: 2, title: 'Garbage collection', confidence: 'low', severity: 'minor', explains: ['Checkout · p95 latency'],
        impact: rcaTestImpact,
        reasons: ['No used graph path connects the evidence to the symptom; approve the dependency\'s mapping to connect it'], competing: ['Resource pressure'],
        contradicting: ['monitor_points.jsonl#monitor/prometheus/prom/jvm_gc_seconds_rate/0123456789ab'], falsification: 'GC pauses stay flat while latency rises' },
    ],
    observations: [{ category: 'oracle_db', severity: 'warning', title: 'Oracle database telemetry needs review', text: 'lock waits peaked at 4.0.', evidence: ['oracle_db'] }],
    causes_summary: '1 supported, 0 ruled out, 0 not supported (weak evidence), 1 not measured, 1 not applicable.',
    causes: [
      { signature: 'resource_pressure', title: 'Resource pressure', status: 'supported', reason: 'Hypothesis #1 (medium confidence)', symptom_count: 1, applicable_symptom_count: 1, references: ['hypothesis-cpu'] },
      { signature: 'database_wait', title: 'Database wait', status: 'not_measured', reason: 'Nothing measured database waits', symptom_count: 1, applicable_symptom_count: 1 },
    ],
    considered: [{ symptom: 'Checkout · p95 latency (+300 ms, against earlier intervals at the same load) from 2026-10-05 12:03:20 UTC', not_applicable: 1, causes: [
      { title: 'Resource pressure', verdict: 'supported', status: 'supported' },
      { title: 'Database wait', verdict: 'missing_evidence', status: 'not_measured', reasons: ['Not measured: db wait'] },
    ] }],
    limitations: ['Validity caps confidence: run validity is unknown, so confidence is at most medium'],
    ...overrides,
  }
}

// rcaTestSummary is the report's root-cause summary for the assessment
// above, as the controller's rootCauseSummaries builds it.
export function rcaTestSummary(overrides: Partial<ReportRootCauseSummary> = {}): ReportRootCauseSummary {
  return {
    state: 'completed', presented: true, analysis_enabled: true, analysis_id: 'rca-1', revision: 2, origin: 'automatic', outcome: 'supported', validity: 'unknown', headline: rcaTestNarrative.headline,
    top_hypothesis: { id: 'hypothesis-cpu', rank: 1, title: 'Resource pressure', confidence: 'medium', severity: 'minor', explains: ['Checkout · p95 latency'] },
    hypothesis_count: 2, anomaly_count: 2, completed_at: '2026-10-05T12:10:05Z', ...overrides,
  }
}

// rcaTestMappingCandidates are a project's undecided mappings: a dependency
// whose name two services share, one of which would raise the low
// garbage-collection hypothesis above, and one that would change nothing.
export function rcaTestMappingCandidates(testId = 'run-1'): RcaMappingCandidates {
  const run = { test_id: testId, test_name: 'Checkout soak', analysis_id: 'rca-1', completed_at: '2026-10-05T12:10:05Z' }
  return {
    analyses_read: 3,
    candidates: [
      { id: 'mapping-cart', dependency: 'http:cart.shop.local', target: 'entity:dynatrace:SERVICE-1', label: 'cart-service', type: 'SERVICE', provider: 'dynatrace', entity_id: 'SERVICE-1', ambiguous: true, gain: 1, run_count: 2,
        runs: [{ ...run, baseline_test_id: 'run-0', gain: 1, impact: [{ hypothesis_id: 'hypothesis-gc', signature: 'garbage_collection', before: 'low', after: 'medium', connects: true }] },
          { ...run, test_id: 'run-quiet', test_name: 'Quiet run', gain: 0 }] },
      { id: 'mapping-pay', dependency: 'http:pay.shop.local', target: 'workload:shop/pay', label: 'shop/pay', type: 'workload', node_id: 'workload:shop/pay', ambiguous: false, gain: 0, run_count: 1, runs: [{ ...run, gain: 0 }] },
      { id: 'mapping-cart-old', dependency: 'http:cart.shop.local', target: 'entity:dynatrace:SERVICE-9', label: 'cart-service', type: 'SERVICE', provider: 'dynatrace', entity_id: 'SERVICE-9', ambiguous: true, gain: 0, run_count: 2, runs: [{ ...run, gain: 0 }] },
    ],
  }
}

// The chart of the assessment's first hypothesis: the CPU rose, then p95, while
// the memory beside it stayed as it was.
// rcaTestHistory is a run whose first cause came back, whose device cause is new
// and whose run before had one that went and one this run could not have found.
export function rcaTestHistory(testId = 'run-1'): RcaHistory {
  const finding = (cause_key: string, title: string, place: string, status: RcaHistory['runs'][0]['found'][0]['status'], status_text: string) => ({ cause_key, hypothesis_id: 'h', rank: 1, signature: 's', title, place, confidence: 'high' as const, status, status_text })
  const ref = { test_id: 'run-0', test_name: 'Checkout soak, Monday', analysis_id: 'rca-0', started_at: '2026-10-04T12:00:00Z' }
  const run = { revision: 1, engine: '1', outcome: 'supported', validity: 'valid', acceptance: 'breached', summary: 'Supported. Valid. Acceptance criteria: breached.' }
  return {
    schema: 'apexload.rca_history.v1', project_id: 'p', scenario_id: 'nightly',
    runs: [
      { ...run, test_id: testId, test_name: 'Checkout soak', analysis_id: 'rca-1', revision: 2, started_at: '2026-10-05T12:00:00Z', completed_at: '2026-10-05T12:11:00Z', previous: ref, comparison: 'Compared with Checkout soak, Monday.',
        found: [finding('k1', 'Resource pressure', 'shop/cart', 'recurring', 'It was also found in the previous comparable run.'), finding('k2', 'Device memory', 'Pixel 8 · Android 15', 'new', 'It was looked for in the previous comparable run and not found.')],
        gone: [finding('k3', 'Pool exhaustion', 'orders', 'resolved', 'It was found in the previous comparable run, and looked for and not found in this one.'), finding('k4', 'Retries', 'payments', 'unknown', 'Whether it is resolved is not known: this run did not measure what would show it.')] },
      { ...run, ...ref, completed_at: '2026-10-04T12:11:00Z', comparison: 'No earlier analyzed run of the scenario.', found: [finding('k1', 'Resource pressure', 'shop/cart', 'unknown', 'There is no earlier comparable run to say whether it is new.')], gone: [] },
    ],
    causes: [{ cause_key: 'k1', title: 'Resource pressure', place: 'shop/cart', tests: [testId, 'run-0'], first_found: '2026-10-04T12:00:00Z', last_found: '2026-10-05T12:00:00Z', text: 'Found in 2 of 2 analyzed runs' }],
    last_good: { test_id: 'run-good', test_name: 'Checkout soak, Friday', analysis_id: 'rca-good', started_at: '2026-10-01T12:00:00Z' },
    last_good_text: 'The last valid run that met its acceptance criteria.', notes: [],
  }
}

export function rcaTestRevisionDiff(testId = 'run-1'): RcaRevisionDiff {
  return {
    schema: 'apexload.rca_revision_diff.v1', test_id: testId,
    analysis: { analysis_id: 'rca-1', revision: 2, engine: '1', outcome: 'supported' }, against: { analysis_id: 'rca-first', revision: 1, engine: '1', outcome: 'supported' },
    summary: '1 hypothesis added, 0 removed, 0 changed in rank or confidence.',
    hypotheses: [{ cause_key: 'k2', title: 'Device memory', place: 'Pixel 8 · Android 15', change: 'added', rank_after: 2, confidence_after: 'high', text: 'Added at #2 with high confidence' }],
    inputs: [{ input: 'evidence', text: 'Evidence revision 2 was read, not 1.' }], notes: [],
  }
}

export function rcaTestCharts(): RcaHypothesisCharts {
  const step = (from: number, before: number, after: number) => Array.from({ length: 34 }, (_, i) => (i < from ? before : after))
  return {
    analysis_id: 'rca-1',
    charts: [{
      hypothesis_id: 'hypothesis-cpu',
      start: '2026-10-05T12:00:20Z',
      step_ms: 10_000,
      series: [
        { role: 'symptom', series: 'transaction/Checkout/p95_ms', title: 'Checkout · p95 latency', role_title: 'Symptom', unit: 'ms', values: step(18, 300, 600), onset: '2026-10-05T12:03:20Z', onset_uncertainty_ms: 10_000 },
        { role: 'cause', series: 'monitor/dynatrace/dt-src/builtin:service.cpu.time/abcdef012345', title: 'builtin:service.cpu.time · Dynatrace', role_title: 'Cause', unit: '%', values: step(13, 30, 90), onset: '2026-10-05T12:02:30Z', onset_uncertainty_ms: 10_000 },
        { role: 'contradicting', series: 'monitor/dynatrace/dt-src/builtin:service.memory.usage/abcdef012345', title: 'builtin:service.memory.usage · Dynatrace', role_title: 'Stayed within its baseline', unit: '%', flat: true, values: step(0, 50, 50) },
        { role: 'load', title: 'Steady load', role_title: 'Load', unit: 'VUsers', values: step(10, 10, 20) },
      ],
      load_steps: ['2026-10-05T12:02:00Z'],
    }],
  }
}
