// Shaped like the audited CSI 2611 run: two script transactions, each
// wrapping one request; P95 1,149 / 818 ms against an 800 ms limit; request
// P95 753 / 519 ms; no connection reuse (connect ~78 ms + TLS ~83 ms per
// request); server 465 / 243 ms; ten load stages from 2 to 20 VUsers.
import type { RunArchiveReport } from '../../../../types'
import type { RunArchiveAnatomyRequest, RunArchivePhaseStat, RunArchiveTimeAnatomy, RunArchiveTransactionAnatomy } from '../../../../types/timeAnatomy'

export const SLA_MS = 800
export const RUN_START_MS = Date.parse('2026-11-02T15:00:00Z')

function stat(avg: number, p95 = avg): RunArchivePhaseStat {
  return { samples: 1000, avg_ms: avg, p50_ms: avg, p90_ms: p95, p95_ms: p95, p99_ms: p95, max_ms: p95 }
}

function request(name: string, server: number, download: number, totalP95: number, samples: number): RunArchiveAnatomyRequest {
  const total = 78 + 83 + server + download + 2
  return {
    key: `${name}#1`,
    action_name: name,
    occurrence: 1,
    samples,
    failed: 0,
    presence_pct: 100,
    offset_ms: stat(5),
    phases: { dns: stat(2), connect: stat(78), tls: stat(83), server: stat(server), download: stat(download), unsplit: stat(0), total: stat(total, totalP95) },
    connections: { new: samples, reused: 0, unknown: 0, inconsistent: 0, reuse_pct: 0 },
  }
}

function transaction(name: string, requestName: string, server: number, download: number, nonRequest: number, totalP95: number, requestP95: number, samples: number, failed: boolean): RunArchiveTransactionAnatomy {
  const phases = { dns_ms: 2, connect_ms: 78, tls_ms: 83, server_ms: server, download_ms: download, unsplit_ms: 0 }
  const requestTime = 2 + 78 + 83 + server + download
  return {
    name,
    instances: samples,
    joined_instances: samples,
    failed_instances: 0,
    interrupted_instances: 0,
    sla_status: failed ? 'failed' : 'passed',
    duration: stat(requestTime + nonRequest, totalP95),
    decomposition: { instances: samples, avg_duration_ms: requestTime + nonRequest, phases, non_request_ms: nonRequest, overlap_ms: 0, avg_requests_per_instance: 1 },
    requests: [request(requestName, server, download, requestP95, samples)],
  }
}

export const csiAnatomy: RunArchiveTimeAnatomy = {
  schema: 'apexload.time_anatomy.v1',
  phase_model: 'v1',
  join_rule: 'v1',
  transactions: [
    transaction('CSI_Inquiry', 'InquireCollectionData_POST', 465, 12, 180, 1149, 753, 1000, true),
    transaction('CSI_Update', 'UpdateCollectionData_POST', 243, 9, 160, 818, 519, 900, true),
  ],
  coverage: {} as RunArchiveTimeAnatomy['coverage'],
  truncation: { truncated: false, transactions_tracked: 2 },
}

const stats = (transactions: number, p95: number, errorPct: number, origin: 'script' | 'auto_request') => ({
  transactions, errors: 0, error_pct: errorPct, avg_ms: p95 * 0.7, p50_ms: p95 * 0.6, p90_ms: p95 * 0.9, p95_ms: p95, p99_ms: p95 * 1.1, min_ms: 100, max_ms: p95 * 1.5, tps: 1, origin,
})

export const csiReport = {
  manifest: { provenance: { goal_config: { p95_latency_ms: SLA_MS, max_error_pct: 1 } } },
  overview: {},
  by_action: {},
  resource_peaks: {},
  by_transaction: {
    CSI_Inquiry: stats(1000, 1149, 0.2, 'script'),
    CSI_Update: stats(900, 818, 0, 'script'),
    InquireCollectionData_POST: stats(1000, 753, 0.2, 'auto_request'),
    UpdateCollectionData_POST: stats(900, 519, 0, 'auto_request'),
  },
  sla_rows: {
    CSI_Inquiry: { name: 'CSI_Inquiry', volume: 1000, p95_ms: 1149, sla_ms: SLA_MS, has_sla: true, error_pct: 0.2, result: 'Fail', result_kind: 'fail', limit_pct: 143.6 },
    CSI_Update: { name: 'CSI_Update', volume: 900, p95_ms: 818, sla_ms: SLA_MS, has_sla: true, error_pct: 0, result: 'Fail', result_kind: 'fail', limit_pct: 102.3 },
    InquireCollectionData_POST: { name: 'InquireCollectionData_POST', volume: 1000, p95_ms: 753, sla_ms: SLA_MS, has_sla: true, error_pct: 0.2, result: 'Pass — near limit (94%)', result_kind: 'warn', limit_pct: 94.1 },
    UpdateCollectionData_POST: { name: 'UpdateCollectionData_POST', volume: 900, p95_ms: 519, sla_ms: SLA_MS, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass', limit_pct: 64.9 },
  },
  time_anatomy: csiAnatomy,
  network_phases: {
    overall: { count: 1900, avg_dns_ms: 2, avg_connect_ms: 78, avg_tls_ms: 83, avg_ttfb_ms: 520 },
    version_mix: { actions: 1900, by_version: { '1.1': 1900 } },
  },
} as unknown as RunArchiveReport

/** Ten stages of 2 to 20 VUsers. */
export const csiStages = Array.from({ length: 10 }, (_, index) => ({ atMs: RUN_START_MS + index * 60_000, label: `Stage ${index + 1}: ${(index + 1) * 2} VUsers` }))
