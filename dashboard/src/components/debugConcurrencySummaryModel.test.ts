import { describe, expect, it } from 'vitest'
import type { BrowserReplayEvent, BrowserReplayReport, ScriptDebugConcurrencySummary } from '../types/replay'
import {
  buildConcurrencyHeadlineFacts,
  buildConcurrencyNotices,
  buildConcurrencyTimelineSeries,
  buildMultiVUserRunDiff,
  concurrencyCaveatItems,
  concurrencyVUserStatus,
  findConcurrencyOnlyFailures,
  formatConcurrencyOutcomeLabel,
  formatSummaryBytes,
  hasApproximatePercentiles,
  metricRowErrorPct,
  resolveErrorGroupSampleIndex,
  sortConcurrencyErrorGroups,
  sortConcurrencyMetricRows,
  sortConcurrencyVUserRows,
} from './debugConcurrencySummaryModel'
import type { DebugRunRecord } from './debuggerExperience'
import { DEFAULT_REPLAY_OPTIONS } from './scriptEditorState'

function makeSummary(overrides: Partial<ScriptDebugConcurrencySummary> = {}): ScriptDebugConcurrencySummary {
  return {
    schema: 'apexload.script_debug_concurrency_summary.v1',
    outcome: 'failed',
    outcome_reasons: ['Error rate 25.00% (3/12 requests failed)'],
    config: {
      vusers: 4,
      stop: { mode: 'iterations', iterations_per_vuser: 3 },
      ramp_up_seconds: 0,
      think_time: 'script',
      capture: { sampled_vusers: 2 },
    },
    script_id: 'script-1',
    script_name: 'Checkout',
    content_revision: 'rev-1',
    content_hash: 'hash-1',
    started_at: '2026-11-24T12:00:00Z',
    completed_at: '2026-11-24T12:00:05Z',
    elapsed_ms: 5000,
    ramp_up_ms: 0,
    steady_state_ms: 5000,
    vusers: { planned: 4, started: 4, peak_active: 4, init_failures: 0 },
    iterations: { expected: 12, started: 12, completed: 12, passed: 9, failed: 3, interrupted: 0 },
    totals: {
      requests: 12,
      request_failures: 3,
      request_interrupted: 0,
      transactions: 12,
      transaction_failures: 3,
      transaction_interrupted: 0,
      error_rate: 0.25,
      bytes_sent: 2048,
      bytes_received: 6144,
      throughput_rps: 2.4,
      steady_state_rps: 2.4,
    },
    transactions: [
      {
        name: 'T_Checkout',
        phase: 'action',
        count: 12,
        failures: 3,
        interrupted: 0,
        min_ms: 12,
        avg_ms: 42,
        p50_ms: 35,
        p90_ms: 90,
        p95_ms: 110,
        p99_ms: 120,
        max_ms: 125,
        bytes: 0,
        percentile_quality: 'approximate',
      },
    ],
    requests: [
      {
        name: 'POST /checkout',
        phase: 'action',
        count: 12,
        failures: 3,
        interrupted: 0,
        min_ms: 10,
        avg_ms: 40,
        p50_ms: 30,
        p90_ms: 88,
        p95_ms: 105,
        p99_ms: 118,
        max_ms: 120,
        bytes: 8192,
        error_breakdown: { http_5xx: 3 },
      },
      {
        name: 'GET /health',
        phase: 'init',
        count: 1,
        failures: 0,
        interrupted: 0,
        min_ms: 4,
        avg_ms: 4,
        p50_ms: 4,
        p90_ms: 4,
        p95_ms: 4,
        p99_ms: 4,
        max_ms: 4,
        bytes: 128,
      },
    ],
    vuser_rows: [
      { vuser_id: 2, sampled: false, iterations_completed: 3, iterations_failed: 1, requests: 3, failures: 1, avg_iteration_ms: 45 },
      { vuser_id: 0, sampled: true, iterations_completed: 3, iterations_failed: 2, requests: 3, failures: 2, avg_iteration_ms: 55, first_error: { offset_ms: 300, action: 'POST /checkout', phase: 'action', message: 'HTTP 500' } },
      { vuser_id: 1, sampled: true, init_failed: true, init_error: 'seed exhausted', iterations_completed: 0, iterations_failed: 0, requests: 0, failures: 0, avg_iteration_ms: 0 },
    ],
    error_groups: [
      {
        class: 'http_5xx',
        action: 'POST /checkout',
        phase: 'action',
        status_code: 500,
        message: 'concurrent conflict',
        count: 3,
        vusers_affected: [0, 2],
        first_seen_offset_ms: 300,
        last_seen_offset_ms: 2100,
        sample_event_ids: ['ev-missing', 'ev-hit'],
      },
    ],
    timeline: [
      { second_offset: 0, timestamp: '2026-11-24T12:00:00Z', active_vusers: 2, requests: 4, failures: 1, transactions: 4, request_p95_ms: 95, percentile_quality: 'approximate' },
    ],
    evidence: {
      sampled_vuser_ids: [0, 1],
      events_retained: 8,
      events_dropped: 2,
      failure_events_retained: 3,
      failure_events_dropped: 0,
      logs_retained: 6,
      logs_dropped: 1,
    },
    reconciliation: {
      status: 'engine_metrics_dropped',
      note: 'Two results dropped on shutdown',
      sink_transactions: 12,
      engine_transactions: 14,
      sink_transaction_failures: 3,
      engine_transaction_errors: 3,
      sink_iterations_completed: 12,
      engine_iterations_completed: 12,
      engine_dropped_results: 2,
    },
    ...overrides,
  }
}

describe('debugConcurrencySummaryModel', () => {
  it('formats outcomes, headline facts, bytes, error pct, and percentile sketch markers', () => {
    const summary = makeSummary()
    expect(formatConcurrencyOutcomeLabel('passed')).toBe('Passed')
    expect(formatConcurrencyOutcomeLabel('stopped')).toBe('Stopped')
    expect(formatSummaryBytes(0)).toBe('0 B')
    expect(formatSummaryBytes(512)).toBe('512 B')
    expect(formatSummaryBytes(8192)).toBe('8 KiB')
    expect(metricRowErrorPct(summary.requests![0])).toBeCloseTo(25, 4)
    expect(metricRowErrorPct({ count: 0, failures: 0 })).toBe(0)
    expect(hasApproximatePercentiles(summary.transactions)).toBe(true)
    expect(hasApproximatePercentiles(summary.requests)).toBe(false)

    const facts = buildConcurrencyHeadlineFacts(summary)
    const map = Object.fromEntries(facts.map(f => [f.label, f.value]))
    expect(map.VUsers).toBe('4')
    expect(map.Iterations).toBe('12 / 12')
    expect(map['Error rate (%)']).toBe('25.00%')
    expect(map.Throughput).toContain('2.4 req/s')
    expect(map['Data transferred']).toBe('8 KiB')
  })

  it('builds reconciliation, truncation, evidence, and caveat notices cleanly', () => {
    const summary = makeSummary({
      errors_truncated: true,
      warnings: ['Pool low', 'Pool low'],
      caveats: ['Custom caveat 1'],
    })
    const notices = buildConcurrencyNotices(summary)
    expect(notices.reconciliation?.severity).toBe('warning')
    expect(notices.reconciliation?.detail).toContain('Two results dropped on shutdown')
    expect(notices.errorsTruncated).toBe(true)
    expect(notices.evidence.incomplete).toBe(true)
    expect(notices.evidence.headline).toContain('2 of 4 VUsers')
    expect(notices.evidence.detail).toContain('2 sampled events dropped')
    expect(notices.evidence.detail).toContain('1 logs dropped')
    expect(notices.warnings).toEqual(['Pool low'])
    expect(concurrencyCaveatItems(summary)).toEqual(['Custom caveat 1'])
    expect(concurrencyCaveatItems(makeSummary({ caveats: [] })).length).toBeGreaterThanOrEqual(3)

    // Backend machine caveat tokens map to readable sentences without leaking raw keys.
    const translated = concurrencyCaveatItems(makeSummary({
      caveats: ['closed_model', 'ramp_included', 'sketch_percentiles', 'in_flight_excluded', 'controller_executed', 'standard_redaction', 'not_reproducible'],
    }))
    expect(translated).toHaveLength(7)
    expect(translated.some(item => /closed_model|ramp_included|not_reproducible/.test(item))).toBe(false)
    expect(translated[0]).toContain('Closed-workload model')

    // Total events_dropped includes failure_events_dropped; never subtract/add them twice or label failure drops as sampled drops.
    const failureOnlyDrops = buildConcurrencyNotices(makeSummary({
      evidence: {
        sampled_vuser_ids: [0, 1],
        events_retained: 8,
        events_dropped: 5,
        failure_events_retained: 200,
        failure_events_dropped: 5,
        logs_retained: 6,
        logs_dropped: 0,
      },
    }))
    expect(failureOnlyDrops.evidence.detail).not.toContain('sampled events dropped')
    expect(failureOnlyDrops.evidence.detail).toContain('5 failure events dropped')

    const mixedDrops = buildConcurrencyNotices(makeSummary({
      evidence: {
        sampled_vuser_ids: [0, 1],
        events_retained: 8,
        events_dropped: 8,
        failure_events_retained: 200,
        failure_events_dropped: 3,
        logs_retained: 6,
        logs_dropped: 0,
      },
    }))
    expect(mixedDrops.evidence.detail).toContain('5 sampled events dropped')
    expect(mixedDrops.evidence.detail).toContain('3 failure events dropped')

    const consistent = buildConcurrencyNotices(makeSummary({
      reconciliation: {
        status: 'consistent',
        sink_transactions: 12,
        engine_transactions: 12,
        sink_transaction_failures: 0,
        engine_transaction_errors: 0,
        sink_iterations_completed: 12,
        engine_iterations_completed: 12,
        engine_dropped_results: 0,
      },
    }))
    expect(consistent.reconciliation).toBeNull()
  })

  it('sorts metric, VUser, error, and timeline collections and resolves error samples', () => {
    const summary = makeSummary()
    expect(sortConcurrencyMetricRows(summary.requests!, 'name', 'asc').map(r => r.name)).toEqual(['GET /health', 'POST /checkout'])
    expect(sortConcurrencyMetricRows(summary.requests!, 'error_rate', 'desc').map(r => r.name)).toEqual(['POST /checkout', 'GET /health'])

    const vusers = sortConcurrencyVUserRows(summary.vuser_rows!, 'vuser_id', 'asc')
    expect(vusers.map(v => v.vuser_id)).toEqual([0, 1, 2])
    expect(concurrencyVUserStatus(vusers[0])).toBe('Failed')
    expect(concurrencyVUserStatus(vusers[1])).toBe('Init failed')

    expect(sortConcurrencyErrorGroups(summary.error_groups!, 'count', 'desc')).toHaveLength(1)
    expect(buildConcurrencyTimelineSeries(summary.timeline)[0].timeLabel).toBe('0s')

    const events: BrowserReplayEvent[] = [
      { event_id: 'ev-0', phase: 'action', action_index: 0, action_name: 'GET /health', action_type: 'request', target: '/health', success: true, started_at: '2026-11-24T12:00:00Z', completed_at: '2026-11-24T12:00:00Z', duration_ms: 4 },
      { event_id: 'ev-hit', phase: 'action', action_index: 1, action_name: 'POST /checkout', action_type: 'request', target: '/checkout', success: false, started_at: '2026-11-24T12:00:00Z', completed_at: '2026-11-24T12:00:01Z', duration_ms: 100 },
    ]
    expect(resolveErrorGroupSampleIndex(summary.error_groups![0], events)).toBe(1)
  })

  it('computes multi-VUser deltas and Fails only under concurrency for matching script content', () => {
    const baseline = makeSummary()
    const candidate = makeSummary({
      transactions: [{ ...baseline.transactions![0], count: 16, failures: 1, p95_ms: 70 }],
      requests: [{ ...baseline.requests![0], count: 16, failures: 1, p95_ms: 65 }],
    })
    const deltas = buildMultiVUserRunDiff(baseline, candidate)
    const checkoutReq = deltas.find(d => d.kind === 'request' && d.name === 'POST /checkout')!
    expect(checkoutReq.countDelta).toBe(4)
    expect(checkoutReq.failuresDelta).toBe(-2)
    expect(checkoutReq.p95DeltaMs).toBe(-40)

    const passingSingleReport: BrowserReplayReport = {
      replay_session_id: 'single-pass',
      group: 'g',
      protocol: 'http',
      started_at: '2026-11-24T11:55:00Z',
      completed_at: '2026-11-24T11:55:01Z',
      success: true,
      events: [
        { event_id: 's1', phase: 'action', action_index: 0, action_name: 'POST /checkout', action_type: 'request', target: '/checkout', success: true, started_at: '2026-11-24T11:55:00Z', completed_at: '2026-11-24T11:55:01Z', duration_ms: 20 },
      ],
    }
    const matchingSingle: DebugRunRecord = {
      id: 'single-pass',
      report: passingSingleReport,
      options: DEFAULT_REPLAY_OPTIONS,
      breakpoints: [],
      target: 'http://shop.test',
      draft: true,
      failurePolicy: 'Stop on error',
      contentFingerprint: 'fp-1',
    }
    const mismatchedSingle: DebugRunRecord = {
      ...matchingSingle,
      id: 'single-other-draft',
      contentFingerprint: 'fp-other',
    }

    expect(findConcurrencyOnlyFailures({
      summary: baseline,
      currentContentFingerprint: 'fp-1',
      history: [mismatchedSingle],
    }).items).toEqual([])

    const result = findConcurrencyOnlyFailures({
      summary: baseline,
      currentContentFingerprint: 'fp-1',
      history: [matchingSingle],
    })
    expect(result.baselineRun?.id).toBe('single-pass')
    expect(result.items.map(i => i.action)).toEqual(['POST /checkout'])
    expect(result.items[0].vusersAffected).toEqual([0, 2])

    // Cross-scheme legacy script_hash (unprefixed) falls through to script_revision cleanly.
    const crossScheme = findConcurrencyOnlyFailures({
      summary: { ...baseline, content_hash: 'sha256:action-graph-1', content_revision: 'rev-42' },
      history: [{
        ...matchingSingle,
        draft: false,
        contentFingerprint: undefined,
        report: { ...passingSingleReport, script_hash: 'deadbeef01234567', script_revision: 'rev-42' },
      }],
    })
    expect(crossScheme.baselineRun?.id).toBe('single-pass')
    expect(crossScheme.items.map(i => i.action)).toEqual(['POST /checkout'])
  })
})
