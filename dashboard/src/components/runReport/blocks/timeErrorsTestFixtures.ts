// Fixtures for the Where time goes and Errors block tests (EX6.1); test-only.

import type { RunArchiveReport } from '../../../types'
import type { RunArchiveAnatomyRequest, RunArchivePhaseStat, RunArchiveTimeAnatomy, RunArchiveTransactionAnatomy } from '../../../types/timeAnatomy'
import type { BlockContext } from './types'

export const RUN_START = Date.parse('2026-05-12T20:00:00Z')

export function stat(avg: number, extra: Partial<RunArchivePhaseStat> = {}): RunArchivePhaseStat {
  return { samples: 100, avg_ms: avg, p50_ms: avg, p90_ms: avg * 1.5, p95_ms: avg * 2, p99_ms: avg * 3, max_ms: avg * 4, ...extra }
}

export function request(key: string, offset: number, phases: { dns?: number; connect?: number; tls?: number; server?: number; download?: number; unsplit?: number }, extra: Partial<RunArchiveAnatomyRequest> = {}): RunArchiveAnatomyRequest {
  const total = Object.values(phases).reduce((sum, value) => sum + (value ?? 0), 0)
  return {
    key,
    action_name: key,
    occurrence: 1,
    samples: 100,
    failed: 0,
    presence_pct: 100,
    offset_ms: stat(offset),
    phases: {
      dns: stat(phases.dns ?? 0),
      connect: stat(phases.connect ?? 0),
      tls: stat(phases.tls ?? 0),
      server: stat(phases.server ?? 0),
      download: stat(phases.download ?? 0),
      unsplit: stat(phases.unsplit ?? 0),
      total: stat(total),
    },
    connections: { new: 10, reused: 90, unknown: 0, inconsistent: 0, reuse_pct: 90 },
    ...extra,
  }
}

export function transaction(name: string, avgMs: number, extra: Partial<RunArchiveTransactionAnatomy> = {}): RunArchiveTransactionAnatomy {
  return {
    name,
    instances: 200,
    joined_instances: 200,
    failed_instances: 0,
    interrupted_instances: 0,
    duration: stat(avgMs, { p50_ms: avgMs, p95_ms: avgMs * 2 }),
    decomposition: {
      instances: 200,
      avg_duration_ms: avgMs,
      phases: { dns_ms: 0, connect_ms: 10, tls_ms: 10, server_ms: avgMs - 60, download_ms: 20, unsplit_ms: 0 },
      non_request_ms: 20,
      overlap_ms: 0,
      avg_requests_per_instance: 1,
    },
    requests: [request(`${name}_GET`, 5, { connect: 10, tls: 10, server: avgMs - 60, download: 20 })],
    ...extra,
  }
}

export function anatomy(transactions: RunArchiveTransactionAnatomy[], extra: Partial<RunArchiveTimeAnatomy> = {}): RunArchiveTimeAnatomy {
  return {
    schema: 'apexload.time_anatomy.v1',
    phase_model: 'ttfb',
    join_rule: 'vuser_lifetime',
    transactions,
    coverage: {
      transaction_rows: 400, joined_transaction_rows: 400, transaction_rows_without_requests: 0, unjoinable_transaction_rows: 0, interrupted_transaction_rows: 0,
      request_rows: 400, requests_in_transactions: 400, requests_outside_transactions: 0, requests_claimed_across_iteration: 0, late_request_rows: 0,
      requests_ending_after_transaction: 0, clamped_request_samples: 0, retried_request_samples: 0, legacy_identity_rows: 0, unknown_population_rows: 0,
    },
    truncation: { truncated: false, transactions_tracked: transactions.length },
    ...extra,
  }
}

export function context(report: Partial<RunArchiveReport> | null, overrides: Partial<BlockContext> = {}): BlockContext {
  return {
    testId: 'run-1',
    report: report as RunArchiveReport | null,
    history: [],
    kpis: [],
    population: 'transaction',
    populationLabel: 'Transactions',
    timeZone: 'UTC',
    startedAt: '2026-05-12T20:00:00Z',
    runStartMs: RUN_START,
    scoreboard: { rows: [] },
    ...overrides,
  }
}
