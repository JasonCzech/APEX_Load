import type { RunArchiveNetworkPhaseSummary, RunArchiveSOAPPayloadTimelineBucket } from '../../../types'
import type { RunArchiveAnatomyRequest, RunArchiveTimeAnatomy } from '../../../types/timeAnatomy'
import { versionMixRows, type VersionMixRow } from '../httpVersionMixModel'

export interface ConnectionSummary {
  newCount: number
  reusedCount: number
  unknownCount: number
  /** Reused of the requests whose connection is known; undefined when none is. */
  reusePct?: number
  /** Mean connect + TLS time per new connection; undefined without a new connection. */
  setupMs?: number
  /** That setup time as a share of all request time. */
  setupSharePct?: number
  /** The negotiated HTTP version mix, largest first as the report lists it. */
  versions: VersionMixRow[]
  /** The anatomy left transactions or request rows out: the counts cover only what it kept. */
  truncated: boolean
}

function count(value: number | undefined): number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0
}

/**
 * The anatomy's requests, each counted once: the anatomy of an automatic
 * per-request row (a "transaction" whose only request is itself) repeats a
 * request already counted inside its script transaction, so it is skipped
 * when another transaction sends that request.
 */
function anatomyRequests(timeAnatomy: RunArchiveTimeAnatomy | null | undefined): RunArchiveAnatomyRequest[] {
  const transactions = timeAnatomy?.transactions ?? []
  const senders = new Map<string, number>()
  // As the collapse model counts senders: the request rows and the folded "other requests" row.
  for (const transaction of transactions) {
    const sent = new Set([...(transaction.requests ?? []).map(request => request.action_name), transaction.other_requests?.action_name])
    for (const name of sent) if (name && name !== transaction.name) senders.set(name, (senders.get(name) ?? 0) + 1)
  }
  return transactions.flatMap(transaction => {
    const requests = [...(transaction.requests ?? []), ...(transaction.other_requests ? [transaction.other_requests] : [])]
    const selfOnly = requests.length > 0 && requests.every(request => request.action_name === transaction.name)
    return selfOnly && (senders.get(transaction.name) ?? 0) > 0 ? [] : requests
  })
}

/**
 * PT2.11: how many requests opened a new connection, what each new
 * connection cost (connect + TLS, mean per new connection) and what share of
 * request time that was. Phase means are over every sample, reused ones at
 * zero, so mean × samples is each request's setup total.
 */
export function connectionSummary(timeAnatomy: RunArchiveTimeAnatomy | null | undefined, networkPhases: RunArchiveNetworkPhaseSummary | null | undefined): ConnectionSummary {
  let newCount = 0
  let reusedCount = 0
  let unknownCount = 0
  let setupTotal = 0
  let requestTotal = 0
  for (const request of anatomyRequests(timeAnatomy)) {
    const connections = request.connections
    newCount += count(connections?.new)
    reusedCount += count(connections?.reused)
    unknownCount += count(connections?.unknown) + count(connections?.inconsistent)
    const samples = count(request.samples)
    setupTotal += (count(request.phases?.connect?.avg_ms) + count(request.phases?.tls?.avg_ms)) * samples
    requestTotal += count(request.phases?.total?.avg_ms) * samples
  }
  const known = newCount + reusedCount
  return {
    newCount,
    reusedCount,
    unknownCount,
    reusePct: known > 0 ? (reusedCount / known) * 100 : undefined,
    setupMs: newCount > 0 ? setupTotal / newCount : undefined,
    setupSharePct: newCount > 0 && requestTotal > 0 ? (setupTotal / requestTotal) * 100 : undefined,
    versions: versionMixRows(networkPhases?.version_mix).filter(row => row.count > 0),
    // A transaction's folded request rows are counted through other_requests; a truncated anatomy lost more.
    truncated: Boolean(timeAnatomy?.truncation?.truncated),
  }
}

// Payload

export interface PayloadPoint {
  /** Epoch milliseconds. */
  t: number
  request: number | null
  response: number | null
  overhead: number | null
}

export interface PayloadSummary {
  points: PayloadPoint[]
  /** Sample-weighted means, in KB. */
  requestKb?: number
  responseKb?: number
  overheadKb?: number
  /** Request and response sizes did not change over the run (to the hundredth of a KB). */
  constant: boolean
}

function kb(value: number | undefined): number | null {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : null
}

function weightedMean(points: readonly PayloadPoint[], buckets: readonly RunArchiveSOAPPayloadTimelineBucket[], key: 'request' | 'response' | 'overhead'): number | undefined {
  let weight = 0
  let sum = 0
  points.forEach((point, index) => {
    const value = point[key]
    if (value === null) return
    const samples = Math.max(1, count(buckets[index].samples))
    weight += samples
    sum += value * samples
  })
  return weight > 0 ? sum / weight : undefined
}

/** Every present value within half a hundredth of a KB of the first. */
function unchanged(values: readonly (number | null)[]): boolean {
  const present = values.filter((value): value is number => value !== null)
  return present.length > 0 && present.every(value => Math.abs(value - present[0]) < 0.005)
}

/** The SOAP payload timeline as points, its means, and whether the payload stayed the same. */
export function payloadSummary(timeline: readonly RunArchiveSOAPPayloadTimelineBucket[] | null | undefined): PayloadSummary {
  const buckets = (timeline ?? []).filter(bucket => Number.isFinite(Date.parse(bucket.timestamp)))
    .slice().sort((left, right) => Date.parse(left.timestamp) - Date.parse(right.timestamp))
  const points = buckets.map(bucket => ({
    t: Date.parse(bucket.timestamp),
    request: kb(bucket.avg_request_payload_kb),
    response: kb(bucket.avg_response_payload_kb),
    overhead: kb(bucket.avg_envelope_overhead_kb),
  }))
  return {
    points,
    requestKb: weightedMean(points, buckets, 'request'),
    responseKb: weightedMean(points, buckets, 'response'),
    overheadKb: weightedMean(points, buckets, 'overhead'),
    // A varying envelope overhead is not hidden under "constant".
    constant: unchanged(points.map(point => point.request)) && unchanged(points.map(point => point.response))
      && (points.every(point => point.overhead === null) || unchanged(points.map(point => point.overhead))),
  }
}

export function formatKb(value: number | null | undefined): string {
  return typeof value === 'number' && Number.isFinite(value) ? `${value.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })} KB` : '—'
}

/** "Request 1.70 KB, response 1.01 KB, constant."; the envelope overhead joins it when recorded. */
export function constantPayloadSentence(summary: PayloadSummary): string {
  const overhead = summary.overheadKb === undefined ? '' : `, envelope overhead ${formatKb(summary.overheadKb)}`
  return `Request ${formatKb(summary.requestKb)}, response ${formatKb(summary.responseKb)}${overhead}, constant.`
}
