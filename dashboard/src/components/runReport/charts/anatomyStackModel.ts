import type { RunArchiveNetworkPhases } from '../../../types'
import type { RunArchivePhaseMeans, RunArchiveTimeAnatomy, RunArchiveTransactionAnatomy } from '../../../types/timeAnatomy'
import type { TransactionCollapse } from '../transactionCollapseModel'

/** The stacked segments, in their fixed order. */
export type AnatomySegmentPhase = 'dns' | 'connect' | 'tls' | 'server' | 'download' | 'outside' | 'unsplit'

export const ANATOMY_SEGMENT_ORDER: readonly AnatomySegmentPhase[] = ['dns', 'connect', 'tls', 'server', 'download', 'outside', 'unsplit']

export const ANATOMY_SEGMENT_LABELS: Record<AnatomySegmentPhase, string> = {
  dns: 'DNS',
  connect: 'Connect',
  tls: 'TLS',
  server: 'Server',
  download: 'Download',
  outside: 'Outside requests',
  unsplit: 'Not split',
}

/**
 * Fixed segment colours, shared with the phases-over-time graph (PT2.10).
 * The phases use the anatomy palette's theme series (TimeAnatomy.css
 * --phase-*): tuned per theme for colour-vision separation, red left out.
 * "Not split" is the neutral slate the anatomy hatches.
 */
export const ANATOMY_SEGMENT_COLORS: Record<AnatomySegmentPhase, string> = {
  dns: 'var(--chart-6)',
  connect: 'var(--chart-3)',
  tls: 'var(--chart-1)',
  server: 'var(--chart-5)',
  download: 'var(--chart-2)',
  outside: 'var(--chart-7)',
  unsplit: 'var(--text-muted)',
}

export interface AnatomySegment {
  phase: AnatomySegmentPhase
  ms: number
  /** Share of the bar's total. */
  pct: number
}

export interface AnatomyStackBar {
  totalMs: number
  /** Sum to totalMs. */
  segments: AnatomySegment[]
  /** Request time that ran in parallel: noted, never stacked. */
  overlapMs: number
}

export interface AnatomyStackRow extends AnatomyStackBar {
  name: string
  slaStatus?: 'pass' | 'fail'
  /** Tail band (above P95) beside the median band (at or below P50), when the tail was split. */
  tail?: { median: AnatomyStackBar; tail: AnatomyStackBar }
}

interface Band {
  avg_duration_ms: number
  phases: RunArchivePhaseMeans
  non_request_ms: number
  overlap_ms: number
}

function positive(value: number | undefined): number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0
}

/**
 * One bar: time outside requests as recorded, and the request phases scaled
 * so that together they fill the rest of the transaction. Requests that ran
 * in parallel make the phase means add up to more than the wall-clock time
 * (by overlap_ms); scaling them keeps the segments equal to the total, and
 * the overlap is reported beside the bar instead. Request time with no
 * phase split at all is "Not split".
 */
export function anatomyStackBar(band: Band): AnatomyStackBar {
  const totalMs = positive(band.avg_duration_ms)
  const outside = Math.min(positive(band.non_request_ms), totalMs)
  const requestWall = totalMs - outside
  const phases = band.phases
  const parts: [AnatomySegmentPhase, number][] = [
    ['dns', positive(phases?.dns_ms)],
    ['connect', positive(phases?.connect_ms)],
    ['tls', positive(phases?.tls_ms)],
    ['server', positive(phases?.server_ms)],
    ['download', positive(phases?.download_ms)],
    ['unsplit', positive(phases?.unsplit_ms)],
  ]
  const requestSum = parts.reduce((sum, [, ms]) => sum + ms, 0)
  const scale = requestSum > 0 ? requestWall / requestSum : 0
  const byPhase = new Map<AnatomySegmentPhase, number>(parts.map(([phase, ms]) => [phase, ms * scale]))
  if (requestSum === 0 && requestWall > 0) byPhase.set('unsplit', requestWall)
  byPhase.set('outside', outside)
  const segments = ANATOMY_SEGMENT_ORDER
    .map(phase => ({ phase, ms: byPhase.get(phase) ?? 0 }))
    .filter(segment => segment.ms > 1e-9)
    .map(segment => ({ ...segment, pct: totalMs > 0 ? (segment.ms / totalMs) * 100 : 0 }))
  return { totalMs, segments, overlapMs: positive(band.overlap_ms) }
}

function tailSplit(entry: RunArchiveTransactionAnatomy): AnatomyStackRow['tail'] {
  const tail = entry.tail
  if (!tail || tail.status === 'insufficient_samples' || tail.status === 'no_tail') return undefined
  if (!(tail.tail?.count > 0) || !(tail.median?.count > 0)) return undefined
  return { median: anatomyStackBar(tail.median), tail: anatomyStackBar(tail.tail) }
}

/**
 * One stacked bar per script transaction (the collapsed rows; every
 * transaction when nothing is collapsed), longest average first. A
 * transaction with no joined instances has nothing to split and is left out.
 */
export function anatomyStackRows(timeAnatomy: RunArchiveTimeAnatomy | null | undefined, collapsed?: TransactionCollapse | null): AnatomyStackRow[] {
  const scripts = collapsed && collapsed.basis !== 'none' ? new Set(collapsed.rows.map(row => row.name)) : undefined
  return (timeAnatomy?.transactions ?? [])
    .filter(entry => !scripts || scripts.has(entry.name))
    .filter(entry => entry.decomposition && entry.decomposition.instances > 0)
    .map(entry => ({
      name: entry.name,
      ...anatomyStackBar(entry.decomposition),
      slaStatus: entry.sla_status === 'failed' ? 'fail' as const : entry.sla_status === 'passed' ? 'pass' as const : undefined,
      tail: tailSplit(entry),
    }))
    .filter(row => row.totalMs > 0)
    .sort((left, right) => right.totalMs - left.totalMs || left.name.localeCompare(right.name))
}

/**
 * With no anatomy: every request's average connection setup and server time
 * up to the first byte, from network_phases.overall. The controller counts
 * TTFB from the request start, so server = TTFB minus DNS, connect and TLS.
 */
export function networkPhasesFallbackBar(overall: RunArchiveNetworkPhases | null | undefined): AnatomyStackBar | null {
  if (!overall || !(positive(overall.avg_ttfb_ms) > 0)) return null
  const dns = positive(overall.avg_dns_ms)
  const connect = positive(overall.avg_connect_ms)
  const tls = positive(overall.avg_tls_ms)
  const ttfb = Math.max(positive(overall.avg_ttfb_ms), dns + connect + tls)
  return anatomyStackBar({
    avg_duration_ms: ttfb,
    phases: { dns_ms: dns, connect_ms: connect, tls_ms: tls, server_ms: ttfb - dns - connect - tls, download_ms: 0, unsplit_ms: 0 },
    non_request_ms: 0,
    overlap_ms: 0,
  })
}

/** The truncation caption: how many transactions the anatomy left out. */
export function anatomyTruncationCaption(timeAnatomy: RunArchiveTimeAnatomy | null | undefined): string | null {
  const truncation = timeAnatomy?.truncation
  // The count truncationNotices reads ("Showing N of M transactions").
  const omitted = truncation?.transactions_not_emitted ?? 0
  if (omitted <= 0) return null
  return `${omitted.toLocaleString()} more transaction${omitted === 1 ? ' was' : 's were'} not split: the anatomy keeps a bounded number (SLA-failed first).`
}
