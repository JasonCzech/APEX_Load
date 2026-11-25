import { metricHeader } from '../metricLabels'
import type {
  BrowserReplayEvent,
  ScriptDebugConcurrencyErrorGroup,
  ScriptDebugConcurrencyMetricRow,
  ScriptDebugConcurrencySummary,
  ScriptDebugConcurrencyTimelinePoint,
  ScriptDebugConcurrencyVUserRow,
} from '../types/replay'
import { percentileQualityDescription } from '../utils/percentileQuality'
import { compareConcurrencyVUserIds, formatConcurrencyStopCondition, formatConcurrencyVUserLabel } from './debugConcurrencyModel'
import type { DebugRunRecord } from './debuggerExperience'
import { formatMs, formatNumber, formatPct } from './runReport/runReportModel'
import { formatBytesReadable } from './runtimeTiming'

export type ConcurrencySummaryTab =
  | 'overview'
  | 'transactions'
  | 'requests'
  | 'vusers'
  | 'errors'
  | 'timeline'
  | 'load-comparison'

export type SortDirection = 'asc' | 'desc'

export type ConcurrencyMetricSortKey =
  | 'name'
  | 'phase'
  | 'count'
  | 'failures'
  | 'interrupted'
  | 'error_rate'
  | 'min_ms'
  | 'avg_ms'
  | 'p50_ms'
  | 'p90_ms'
  | 'p95_ms'
  | 'p99_ms'
  | 'max_ms'
  | 'bytes'

export type ConcurrencyVUserSortKey =
  | 'vuser_id'
  | 'sampled'
  | 'status'
  | 'iterations_completed'
  | 'iterations_failed'
  | 'requests'
  | 'failures'
  | 'avg_iteration_ms'

export type ConcurrencyErrorSortKey =
  | 'action'
  | 'class'
  | 'phase'
  | 'status_code'
  | 'count'
  | 'vusers'
  | 'first_seen_offset_ms'
  | 'last_seen_offset_ms'

export interface ConcurrencyHeadlineFact {
  label: string
  value: string
  title?: string
}

export interface ConcurrencyNotices {
  reconciliation: {
    severity: 'warning' | 'error'
    title: string
    detail: string
  } | null
  evidence: {
    headline: string
    detail: string
    incomplete: boolean
  }
  errorsTruncated: boolean
  warnings: string[]
}

export interface ConcurrencyTimelineChartRow {
  second_offset: number
  timeLabel: string
  timestamp: string
  active_vusers: number
  requests: number
  failures: number
  transactions: number
  request_p95_ms: number
  percentile_quality?: string
}

export interface MultiVUserMetricDeltaRow {
  kind: 'transaction' | 'request'
  key: string
  name: string
  phase: string
  baselineCount: number
  currentCount: number
  countDelta: number
  baselineFailures: number
  currentFailures: number
  failuresDelta: number
  baselineP95Ms: number
  currentP95Ms: number
  p95DeltaMs: number
  baselineQuality?: string
  currentQuality?: string
}

export interface ConcurrencyOnlyFailureItem {
  action: string
  phase: string
  count: number
  message: string
  statusCode?: number
  vusersAffected: number[]
  sampleEventIndex: number | null
}

export interface ConcurrencyOnlyFailureAnalysis {
  baselineRun: DebugRunRecord | null
  items: ConcurrencyOnlyFailureItem[]
}

export function formatConcurrencyOutcomeLabel(outcome?: string): string {
  switch ((outcome || '').toLowerCase()) {
    case 'passed': return 'Passed'
    case 'stopped': return 'Stopped'
    case 'failed': return 'Failed'
    default: return outcome ? outcome.charAt(0).toUpperCase() + outcome.slice(1) : 'Completed'
  }
}

export function concurrencyOutcomeTone(outcome?: string): 'passed' | 'failed' | 'warning' {
  switch ((outcome || '').toLowerCase()) {
    case 'passed': return 'passed'
    case 'stopped': return 'warning'
    default: return 'failed'
  }
}

export function formatSummaryBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const readable = formatBytesReadable(bytes)
  return readable || `${Math.round(bytes)} B`
}

export function metricRowErrorPct(row: Pick<ScriptDebugConcurrencyMetricRow, 'count' | 'failures'>): number {
  if (!row.count || row.count <= 0) return 0
  return (row.failures / row.count) * 100
}

export function hasApproximatePercentiles(
  rows: ReadonlyArray<{ percentile_quality?: string }> | undefined,
): boolean {
  return Boolean(rows?.some(row => Boolean(percentileQualityDescription(row.percentile_quality))))
}

export function buildConcurrencyHeadlineFacts(summary: ScriptDebugConcurrencySummary): ConcurrencyHeadlineFact[] {
  const { vusers, iterations, totals } = summary
  const vuserDetail = [
    `${formatNumber(vusers.started)} started`,
    `${formatNumber(vusers.peak_active)} peak active`,
    vusers.init_failures > 0 ? `${formatNumber(vusers.init_failures)} init failed` : '',
  ].filter(Boolean).join(', ')
  const elapsedDetail = [
    summary.ramp_up_ms != null && summary.ramp_up_ms > 0 ? `${formatMs(summary.ramp_up_ms)} ramp-up` : '',
    summary.steady_state_ms != null && summary.steady_state_ms > 0 ? `${formatMs(summary.steady_state_ms)} steady` : '',
  ].filter(Boolean).join(' · ')
  const iterTotal = iterations.expected && iterations.expected > 0
    ? `${formatNumber(iterations.completed)} / ${formatNumber(iterations.expected)}`
    : formatNumber(iterations.completed)
  const iterDetail = [
    `${formatNumber(iterations.passed)} passed`,
    `${formatNumber(iterations.failed)} failed`,
    iterations.interrupted > 0 ? `${formatNumber(iterations.interrupted)} interrupted` : '',
  ].filter(Boolean).join(', ')
  const errorPct = metricRowErrorPct({ count: totals.requests, failures: totals.request_failures }) || (totals.error_rate ?? 0) * 100
  const rpsFormatted = formatNumber(totals.throughput_rps, totals.throughput_rps >= 100 ? 0 : 1)
  const steadyRps = totals.steady_state_rps > 0
    ? `${formatNumber(totals.steady_state_rps, totals.steady_state_rps >= 100 ? 0 : 1)} req/s steady`
    : ''
  const bytesTotal = (totals.bytes_sent || 0) + (totals.bytes_received || 0)

  return [
    { label: metricHeader('vusers'), value: `${formatNumber(vusers.planned)}`, title: vuserDetail },
    { label: 'Stop condition', value: formatConcurrencyStopCondition(summary.config) },
    { label: metricHeader('elapsedTime'), value: formatMs(summary.elapsed_ms), title: elapsedDetail || undefined },
    { label: 'Iterations', value: iterTotal, title: iterDetail },
    {
      label: metricHeader('errorRate'),
      value: formatPct(totals.requests > 0 ? (totals.error_rate ?? 0) * 100 : errorPct),
      title: `${formatNumber(totals.request_failures)} failed of ${formatNumber(totals.requests)} requests`,
    },
    { label: 'Throughput', value: `${rpsFormatted} req/s`, title: steadyRps || undefined },
    {
      label: 'Data transferred',
      value: formatSummaryBytes(bytesTotal),
      title: `${formatSummaryBytes(totals.bytes_sent)} sent · ${formatSummaryBytes(totals.bytes_received)} received`,
    },
  ]
}

export function buildConcurrencyNotices(summary: ScriptDebugConcurrencySummary): ConcurrencyNotices {
  const rec = summary.reconciliation
  let reconciliation: ConcurrencyNotices['reconciliation'] = null
  if (rec && rec.status !== 'consistent') {
    const isInconsistent = rec.status === 'inconsistent'
    reconciliation = {
      severity: isInconsistent ? 'error' : 'warning',
      title: isInconsistent
        ? 'Engine reconciliation detected inconsistent totals.'
        : 'Engine dropped metrics during the run.',
      detail: rec.note || `Sink recorded ${formatNumber(rec.sink_transactions)} transactions (${formatNumber(rec.sink_transaction_failures)} failed) and ${formatNumber(rec.sink_iterations_completed)} iterations; engine reported ${formatNumber(rec.engine_transactions)} transactions (${formatNumber(rec.engine_transaction_errors)} errors), ${formatNumber(rec.engine_iterations_completed)} iterations, and ${formatNumber(rec.engine_dropped_results)} dropped results.`,
    }
  }

  const ev = summary.evidence
  const sampledCount = ev?.sampled_vuser_ids?.length ?? 0
  const plannedCount = summary.vusers.planned
  const totalDroppedEvents = ev?.events_dropped ?? 0
  const failureDroppedEvents = ev?.failure_events_dropped ?? 0
  const sampledDroppedEvents = Math.max(0, totalDroppedEvents - failureDroppedEvents)
  const droppedLogs = ev?.logs_dropped ?? 0
  const incomplete = sampledCount < plannedCount || Math.max(totalDroppedEvents, failureDroppedEvents) > 0 || droppedLogs > 0 || Boolean(summary.errors_truncated)
  const sampledLabels = (ev?.sampled_vuser_ids || []).map(id => formatConcurrencyVUserLabel(id)).join(', ')
  const evidenceHeadline = sampledCount > 0
    ? `Sampled detailed traces from ${formatNumber(sampledCount)} of ${formatNumber(plannedCount)} VUsers (${sampledLabels}); aggregate metrics cover all ${formatNumber(plannedCount)} VUsers.`
    : `No per-VUser trace events were captured; aggregate metrics cover all ${formatNumber(plannedCount)} VUsers.`
  const detailParts = [
    `${formatNumber(ev?.events_retained ?? 0)} events retained`,
    sampledDroppedEvents > 0 ? `${formatNumber(sampledDroppedEvents)} sampled events dropped` : '',
    failureDroppedEvents > 0 ? `${formatNumber(failureDroppedEvents)} failure events dropped` : '',
    `${formatNumber(ev?.logs_retained ?? 0)} logs retained`,
    droppedLogs > 0 ? `${formatNumber(droppedLogs)} logs dropped` : '',
  ].filter(Boolean)

  return {
    reconciliation,
    evidence: {
      headline: evidenceHeadline,
      detail: detailParts.join(' · '),
      incomplete,
    },
    errorsTruncated: Boolean(summary.errors_truncated),
    warnings: [...new Set((summary.warnings || []).map(item => item.trim()).filter(Boolean))],
  }
}

const CAVEAT_DESCRIPTIONS: Record<string, string> = {
  closed_model: 'Closed-workload model: each VUser starts its next iteration only after the prior iteration finishes, rather than arriving on a fixed open-loop rate.',
  ramp_included: 'Overall throughput and totals include the ramp-up period; steady-state throughput covers only the full-concurrency window.',
  sketch_percentiles: 'Percentiles marked with ≈ are approximate values computed from a merged duration sketch within 0.5% of rank.',
  in_flight_excluded: 'Requests and iterations still in flight at the stop deadline or manual Stop were cancelled and excluded from completed iteration metrics.',
  controller_executed: 'VUsers executed inside the controller process under compact debug bounds; this does not replace a distributed load-generator test.',
  standard_redaction: 'Standard run redaction was applied across retained events, variables, and engine logs.',
  not_reproducible: 'Concurrent interleaving depends on target and scheduling timing; repeated runs can hit different error counts or ordering.',
}

const DEFAULT_CAVEATS = [
  'Counts, error rates, and latency percentiles come from the full action stream across all VUsers, not only sampled VUsers.',
  'Per-VUser trace panels (Engine logs and Timeline waterfall) include sampled VUsers and captured failures only.',
  'Approximate latency percentiles marked with ≈ come from a merged duration sketch within 0.5% of rank.',
]

export function concurrencyCaveatItems(summary: ScriptDebugConcurrencySummary): string[] {
  const fromSummary = (summary.caveats || [])
    .map(item => item.trim())
    .filter(Boolean)
    .map(item => CAVEAT_DESCRIPTIONS[item] || item)
  return fromSummary.length > 0 ? fromSummary : DEFAULT_CAVEATS
}

export function sortConcurrencyMetricRows(
  rows: readonly ScriptDebugConcurrencyMetricRow[],
  key: ConcurrencyMetricSortKey,
  direction: SortDirection,
): ScriptDebugConcurrencyMetricRow[] {
  const factor = direction === 'asc' ? 1 : -1
  return rows
    .map((row, index) => ({ row, index }))
    .sort((left, right) => {
      const a = left.row
      const b = right.row
      let cmp = 0
      if (key === 'name') cmp = a.name.localeCompare(b.name)
      else if (key === 'phase') cmp = a.phase.localeCompare(b.phase)
      else if (key === 'error_rate') cmp = metricRowErrorPct(a) - metricRowErrorPct(b)
      else cmp = (a[key] ?? 0) - (b[key] ?? 0)
      if (cmp !== 0) return factor * cmp
      return left.index - right.index
    })
    .map(entry => entry.row)
}

export function concurrencyVUserStatus(row: ScriptDebugConcurrencyVUserRow): 'Init failed' | 'Failed' | 'Completed' {
  if (row.init_failed) return 'Init failed'
  if (row.failures > 0 || row.iterations_failed > 0) return 'Failed'
  return 'Completed'
}

export function sortConcurrencyVUserRows(
  rows: readonly ScriptDebugConcurrencyVUserRow[],
  key: ConcurrencyVUserSortKey,
  direction: SortDirection,
): ScriptDebugConcurrencyVUserRow[] {
  const factor = direction === 'asc' ? 1 : -1
  return [...rows].sort((a, b) => {
    let cmp = 0
    switch (key) {
      case 'sampled':
        cmp = Number(a.sampled) - Number(b.sampled)
        break
      case 'status':
        cmp = concurrencyVUserStatus(a).localeCompare(concurrencyVUserStatus(b))
        break
      case 'iterations_completed':
      case 'iterations_failed':
      case 'requests':
      case 'failures':
      case 'avg_iteration_ms':
        cmp = a[key] - b[key]
        break
      case 'vuser_id':
      default:
        cmp = compareConcurrencyVUserIds(a.vuser_id, b.vuser_id)
        break
    }
    if (cmp !== 0) return factor * cmp
    return compareConcurrencyVUserIds(a.vuser_id, b.vuser_id)
  })
}

export function sortConcurrencyErrorGroups(
  groups: readonly ScriptDebugConcurrencyErrorGroup[],
  key: ConcurrencyErrorSortKey,
  direction: SortDirection,
): ScriptDebugConcurrencyErrorGroup[] {
  const factor = direction === 'asc' ? 1 : -1
  return groups
    .map((group, index) => ({ group, index }))
    .sort((left, right) => {
      const a = left.group
      const b = right.group
      let cmp = 0
      switch (key) {
        case 'action':
          cmp = (a.action || '').localeCompare(b.action || '')
          break
        case 'class':
          cmp = (a.class || '').localeCompare(b.class || '')
          break
        case 'phase':
          cmp = (a.phase || '').localeCompare(b.phase || '')
          break
        case 'status_code':
          cmp = (a.status_code ?? 0) - (b.status_code ?? 0)
          break
        case 'vusers':
          cmp = (a.vusers_affected?.length ?? 0) - (b.vusers_affected?.length ?? 0)
          break
        case 'first_seen_offset_ms':
          cmp = a.first_seen_offset_ms - b.first_seen_offset_ms
          break
        case 'last_seen_offset_ms':
          cmp = a.last_seen_offset_ms - b.last_seen_offset_ms
          break
        case 'count':
        default:
          cmp = a.count - b.count
          break
      }
      if (cmp !== 0) return factor * cmp
      return left.index - right.index
    })
    .map(entry => entry.group)
}

export function resolveErrorGroupSampleIndex(
  group: ScriptDebugConcurrencyErrorGroup,
  retainedEvents: readonly BrowserReplayEvent[] | undefined,
): number | null {
  if (!retainedEvents?.length || !group.sample_event_ids?.length) return null
  for (const id of group.sample_event_ids) {
    const index = retainedEvents.findIndex(ev => ev.event_id === id)
    if (index >= 0) return index
  }
  return null
}

export function buildConcurrencyTimelineSeries(
  timeline: readonly ScriptDebugConcurrencyTimelinePoint[] | undefined,
): ConcurrencyTimelineChartRow[] {
  return (timeline || []).map(pt => ({
    second_offset: pt.second_offset,
    timeLabel: `${pt.second_offset}s`,
    timestamp: pt.timestamp,
    active_vusers: pt.active_vusers,
    requests: pt.requests,
    failures: pt.failures,
    transactions: pt.transactions,
    request_p95_ms: pt.request_p95_ms,
    percentile_quality: pt.percentile_quality,
  }))
}

export function buildMultiVUserRunDiff(
  baseline: ScriptDebugConcurrencySummary,
  current: ScriptDebugConcurrencySummary,
): MultiVUserMetricDeltaRow[] {
  const collect = (
    kind: 'transaction' | 'request',
    baseRows: readonly ScriptDebugConcurrencyMetricRow[] | undefined,
    currRows: readonly ScriptDebugConcurrencyMetricRow[] | undefined,
  ): MultiVUserMetricDeltaRow[] => {
    const baseMap = new Map<string, ScriptDebugConcurrencyMetricRow>()
    for (const row of baseRows || []) baseMap.set(`${row.phase}\0${row.name}`, row)
    const currMap = new Map<string, ScriptDebugConcurrencyMetricRow>()
    for (const row of currRows || []) currMap.set(`${row.phase}\0${row.name}`, row)
    const keys = [...new Set([...baseMap.keys(), ...currMap.keys()])]
    return keys.map(rawKey => {
      const base = baseMap.get(rawKey)
      const curr = currMap.get(rawKey)
      const [phase = 'action', name = ''] = rawKey.split('\0')
      const baselineCount = base?.count ?? 0
      const currentCount = curr?.count ?? 0
      const baselineFailures = base?.failures ?? 0
      const currentFailures = curr?.failures ?? 0
      const baselineP95Ms = base?.p95_ms ?? 0
      const currentP95Ms = curr?.p95_ms ?? 0
      return {
        kind,
        key: `${kind}:${rawKey}`,
        name: curr?.name || base?.name || name,
        phase: curr?.phase || base?.phase || phase,
        baselineCount,
        currentCount,
        countDelta: currentCount - baselineCount,
        baselineFailures,
        currentFailures,
        failuresDelta: currentFailures - baselineFailures,
        baselineP95Ms,
        currentP95Ms,
        p95DeltaMs: currentP95Ms - baselineP95Ms,
        baselineQuality: base?.percentile_quality,
        currentQuality: curr?.percentile_quality,
      }
    })
  }

  return [
    ...collect('transaction', baseline.transactions, current.transactions),
    ...collect('request', baseline.requests, current.requests),
  ].sort((a, b) => (
    Math.abs(b.failuresDelta) - Math.abs(a.failuresDelta)
    || Math.abs(b.p95DeltaMs) - Math.abs(a.p95DeltaMs)
    || a.kind.localeCompare(b.kind)
    || a.name.localeCompare(b.name)
  ))
}

function recordMatchesScriptContent(
  candidate: DebugRunRecord,
  currentContentFingerprint?: string,
  currentContentHash?: string,
  currentRevision?: string,
): boolean {
  if (currentContentFingerprint && candidate.contentFingerprint) {
    return candidate.contentFingerprint === currentContentFingerprint
  }
  const candHash = candidate.contentHash || candidate.report.script_hash || ''
  if (currentContentHash && candHash) {
    if (candHash.startsWith('sha256:') === currentContentHash.startsWith('sha256:')) {
      return candHash === currentContentHash
    }
  }
  const candRev = candidate.report.script_revision || ''
  if (!candidate.draft && currentRevision && candRev) {
    return candRev === currentRevision
  }
  return false
}

export function findConcurrencyOnlyFailures({
  summary,
  currentContentFingerprint,
  currentContentHash,
  currentScriptRevision,
  currentEvents,
  history,
}: {
  summary: ScriptDebugConcurrencySummary
  currentContentFingerprint?: string
  currentContentHash?: string
  currentScriptRevision?: string
  currentEvents?: readonly BrowserReplayEvent[]
  history: readonly DebugRunRecord[]
}): ConcurrencyOnlyFailureAnalysis {
  const effectiveHash = currentContentHash || summary.content_hash
  const effectiveRev = currentScriptRevision || summary.content_revision
  const singleRuns = history.filter(record => (
    !record.concurrency
    && !record.concurrencySummary
    && !record.report.runtime_evidence_unavailable
  ))
  const baselineRun = singleRuns.find(record => (
    recordMatchesScriptContent(record, currentContentFingerprint, effectiveHash, effectiveRev)
  )) ?? null

  if (!baselineRun) return { baselineRun: null, items: [] }

  const passedSingleActions = new Map<string, { passed: boolean }>()
  for (const ev of baselineRun.report.events) {
    const phase = (ev.phase || 'action').toLowerCase()
    const name = (ev.action_name || '').trim()
    if (!name) continue
    const key = `${phase}\0${name}`
    const prev = passedSingleActions.get(key)
    const nextPassed = prev ? (prev.passed && ev.success) : Boolean(ev.success)
    passedSingleActions.set(key, { passed: nextPassed })
  }

  const seen = new Set<string>()
  const items: ConcurrencyOnlyFailureItem[] = []

  for (const group of summary.error_groups || []) {
    const phase = (group.phase || 'action').toLowerCase()
    const action = (group.action || '').trim()
    if (!action) continue
    const key = `${phase}\0${action}`
    const singleState = passedSingleActions.get(key)
    const nameOnlyMatch = !singleState && [...passedSingleActions.entries()].find(([k, v]) => k.endsWith(`\0${action}`) && v.passed)
    if (!(singleState?.passed || nameOnlyMatch)) continue
    seen.add(key)
    items.push({
      action,
      phase,
      count: group.count,
      message: group.message,
      statusCode: group.status_code,
      vusersAffected: group.vusers_affected || [],
      sampleEventIndex: resolveErrorGroupSampleIndex(group, currentEvents),
    })
  }

  for (const row of [...(summary.transactions || []), ...(summary.requests || [])]) {
    if (row.failures <= 0) continue
    const phase = (row.phase || 'action').toLowerCase()
    const key = `${phase}\0${row.name}`
    if (seen.has(key)) continue
    const singleState = passedSingleActions.get(key)
    if (!singleState?.passed) continue
    seen.add(key)
    items.push({
      action: row.name,
      phase,
      count: row.failures,
      message: `${formatNumber(row.failures)} failed under concurrency`,
      vusersAffected: [],
      sampleEventIndex: null,
    })
  }

  return { baselineRun, items }
}
