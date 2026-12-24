import type { RunArchiveReport, RunArchiveSLARow } from '../../../types'
import { formatMetricSlaValue, metricSlaMetricDisplayName, metricSlaResultsForReport, metricSlaStatisticLabel } from '../../metricSlaModel'
import { formatMetric, metricLabel, metricSlaStatusKind, slaRowStatusKind, slaStatusLabel, type SlaStatusKind } from '../metricVocabulary'
import type { TransactionCollapse } from '../transactionCollapseModel'
import { transactionSlaNotTimedCount } from '../../../utils/transactionSlaNotTimed'

/** Latency (P95), error rate, the share-within-a-threshold rule, or a metric SLA. */
export type SlaCriterion = 'latency' | 'error_rate' | 'response_time' | 'metric_sla'

export interface SlaMarginRow {
  key: string
  /** The transaction (with its group when it runs in several), or the metric SLA's name. */
  name: string
  /** The transaction the row judges; undefined for a metric SLA. */
  transaction?: string
  criterion: SlaCriterion
  /** "P95 response time", "Error rate", "≥ 95% within 800 ms", "Average route latency". */
  criterionLabel: string
  measured: number | null
  limit: number
  unit: string
  /**
   * How far the measured value is toward its limit, as a percentage, oriented
   * so that above 100 is past the limit for an upper and a lower bound alike.
   * Null when nothing was measured or the rule has no direction (equality).
   */
  pctOfLimit: number | null
  kind: SlaStatusKind
  /** The one SLA status label ("Pass — near limit (94%)", "Missed — warning only"). */
  statusLabel: string
  /** The limit is a floor (at least), not a ceiling. */
  lowerBound: boolean
  measuredText: string
  limitText: string
}

/** The bar scale stops here; longer bars carry a break mark. */
export const SLA_MARGIN_SCALE_CAP_PCT = 200
/** Rows shown before "Show all". */
export const SLA_MARGIN_ROW_CAP = 12
/** A pass at or above this share of its latency limit is near its limit (pkg/api slaRowNearLimitPct). */
const NEAR_LIMIT_PCT = 90

const KIND_RANK: Record<SlaStatusKind, number> = { fail: 0, warn: 1, pass: 2, not_timed: 3, not_observed: 4, no_sla: 5 }

/** measured ÷ limit as a percentage; a zero limit is passed by anything above zero. */
function ratioPct(value: number, limit: number): number {
  if (limit > 0) return (value / limit) * 100
  return value > 0 ? Number.POSITIVE_INFINITY : 0
}

/** Names are matched as the server matches them: trimmed, ignoring case. */
function nameKey(name: string): string {
  return name.trim().toLowerCase()
}

/** A share as the "≥ 95%" criterion states it: up to two decimals. */
function sharePct(value: number | null): string {
  return typeof value === 'number' && Number.isFinite(value) ? `${value.toLocaleString(undefined, { maximumFractionDigits: 2 })}%` : formatMetric('errorRate', null)
}

/**
 * The script transactions in scope: the collapsed rows, or every SLA row when
 * nothing is collapsed or the collapse has no origins to go by (an older
 * archive, whose SLA rows may be keyed by another population than
 * by_transaction).
 */
function scriptNames(report: RunArchiveReport | null | undefined, collapsed: TransactionCollapse | null | undefined): string[] {
  if (collapsed && collapsed.basis !== 'none') return collapsed.rows.map(row => row.name)
  return Object.keys(report?.sla_rows ?? {})
}

function slaRowFor(report: RunArchiveReport, name: string, byKey: Map<string, RunArchiveSLARow>): RunArchiveSLARow | undefined {
  return report.sla_rows?.[name] ?? byKey.get(nameKey(name))
}

/**
 * One row per SLA criterion of each script transaction (latency, error rate,
 * share within a threshold), then one per judged metric SLA, worst first:
 * failures, near misses, passes, then criteria with nothing observed; within
 * a kind, furthest toward the limit first.
 */
export function slaMarginRows(report: RunArchiveReport | null | undefined, collapsed?: TransactionCollapse | null): SlaMarginRow[] {
  if (!report) return []
  const rows: SlaMarginRow[] = []
  const names = scriptNames(report, collapsed)
  const inScope = new Set(names.map(nameKey))
  const byKey = new Map(Object.values(report.sla_rows ?? {}).map(row => [nameKey(row.name), row]))
  const maxErrorPct = report.manifest?.provenance?.goal_config?.max_error_pct
  const hasErrorLimit = typeof maxErrorPct === 'number' && Number.isFinite(maxErrorPct)

  for (const name of names) {
    const row = slaRowFor(report, name, byKey)
    if (!row) continue
    const observed = row.volume > 0 && slaRowStatusKind(row) !== 'not_observed'
    if (row.has_sla && typeof row.sla_ms === 'number' && row.sla_ms > 0) {
      // No success was timed: the row's times are its commands' own.
      const timed = observed && !row.latency_not_timed
      // The margin comes from the P95 itself, over the limit at full precision: 800.3 ms of 800 reads as over, not "0% under".
      const pct = !timed ? null : ratioPct(row.p95_ms, row.sla_ms)
      // Near-limit reads the server's one percentage (P95 × 100 / limit, unrounded), as its label does.
      const shownPct = pct === null ? null : typeof row.limit_pct === 'number' ? row.limit_pct : row.p95_ms * 100 / row.sla_ms
      // The verdict compares the P95 with the limit, never the rounded percentage.
      const kind: SlaStatusKind = shownPct === null ? (observed ? 'not_timed' : 'not_observed') : row.p95_ms > row.sla_ms ? 'fail' : shownPct >= NEAR_LIMIT_PCT ? 'warn' : 'pass'
      rows.push({
        key: `latency:${name}`,
        name,
        transaction: name,
        criterion: 'latency',
        criterionLabel: metricLabel('p95', 'tile'),
        measured: timed ? row.p95_ms : null,
        limit: row.sla_ms,
        unit: 'ms',
        pctOfLimit: pct,
        kind,
        statusLabel: slaStatusLabel(kind, { nearLimitPct: shownPct ?? undefined }),
        lowerBound: false,
        measuredText: formatMetric('p95', timed ? row.p95_ms : null),
        limitText: formatMetric('p95', row.sla_ms),
      })
    }
    if (hasErrorLimit) {
      const pct = observed ? ratioPct(row.error_pct, maxErrorPct) : null
      const kind: SlaStatusKind = pct === null ? 'not_observed' : row.error_pct > maxErrorPct ? 'fail' : 'pass'
      rows.push({
        key: `error_rate:${name}`,
        name,
        transaction: name,
        criterion: 'error_rate',
        criterionLabel: metricLabel('errorRate', 'tile'),
        measured: observed ? row.error_pct : null,
        limit: maxErrorPct,
        unit: '%',
        pctOfLimit: pct,
        kind,
        statusLabel: slaStatusLabel(kind, { errorRate: kind === 'fail' }),
        lowerBound: false,
        measuredText: formatMetric('errorRate', observed ? row.error_pct : null),
        limitText: formatMetric('errorRate', maxErrorPct),
      })
    }
  }

  const results = (report.transaction_response_time_sla_results ?? []).filter(result => inScope.has(nameKey(result.transaction)))
  const groupsOf = new Map<string, Set<string>>()
  for (const result of results) {
    const key = nameKey(result.transaction)
    groupsOf.set(key, (groupsOf.get(key) ?? new Set()).add(result.group))
  }
  for (const result of results) {
    const observed = result.status === 'pass' || result.status === 'fail'
    const kind: SlaStatusKind = observed ? result.status as 'pass' | 'fail' : transactionSlaNotTimedCount(result) > 0 ? 'not_timed' : 'not_observed'
    const severalGroups = (groupsOf.get(nameKey(result.transaction))?.size ?? 0) > 1
    rows.push({
      key: `response_time:${result.group}:${result.transaction}`,
      name: severalGroups && result.group ? `${result.transaction.trim()} (${result.group})` : result.transaction.trim(),
      transaction: result.transaction.trim(),
      criterion: 'response_time',
      criterionLabel: `≥ ${sharePct(result.required_met_pct)} within ${formatMetric('p95', result.threshold_ms)}`,
      measured: observed ? result.met_pct : null,
      limit: result.required_met_pct,
      unit: '%',
      // A floor: 90% met of 95% required is 106% of the way past it.
      pctOfLimit: observed ? ratioPct(result.required_met_pct, result.met_pct) : null,
      kind,
      statusLabel: slaStatusLabel(kind),
      lowerBound: true,
      measuredText: sharePct(observed ? result.met_pct : null),
      limitText: sharePct(result.required_met_pct),
    })
  }

  metricSlaResultsForReport(report).forEach((result, index) => {
    const status = metricSlaStatusKind(result.status)
    if (status === 'no_sla') return
    const sla = result.sla
    const observed = typeof result.observed === 'number' && Number.isFinite(result.observed) ? result.observed : null
    const upper = sla.comparator === 'lt' || sla.comparator === 'lte'
    const lower = sla.comparator === 'gt' || sla.comparator === 'gte'
    const pct = observed === null || (!upper && !lower) ? null : upper ? ratioPct(observed, sla.threshold) : ratioPct(sla.threshold, observed)
    const unit = result.unit || sla.unit || ''
    const kind: SlaStatusKind = observed === null && status !== 'fail' ? 'not_observed' : status
    rows.push({
      key: `metric_sla:${sla.id || index}`,
      name: sla.name || metricSlaMetricDisplayName(sla),
      criterion: 'metric_sla',
      criterionLabel: `${metricSlaStatisticLabel(sla.statistic)} ${metricSlaMetricDisplayName(sla)}`,
      measured: observed,
      limit: sla.threshold,
      unit,
      pctOfLimit: pct,
      kind,
      // A metric SLA's warning is its warning-only limit, missed.
      statusLabel: slaStatusLabel(kind, { warningOnly: kind === 'warn' }),
      lowerBound: lower,
      measuredText: formatMetricSlaValue(observed, unit),
      limitText: formatMetricSlaValue(sla.threshold, unit),
    })
  })

  return rows.sort((left, right) =>
    KIND_RANK[left.kind] - KIND_RANK[right.kind]
    || (right.pctOfLimit ?? Number.NEGATIVE_INFINITY) - (left.pctOfLimit ?? Number.NEGATIVE_INFINITY)
    || left.name.localeCompare(right.name))
}

/** Script transactions in scope that no criterion judged: the "No SLA" list. */
export function transactionsWithoutSla(report: RunArchiveReport | null | undefined, collapsed: TransactionCollapse | null | undefined, rows: readonly SlaMarginRow[]): string[] {
  const judged = new Set(rows.flatMap(row => row.transaction === undefined ? [] : [nameKey(row.transaction)]))
  return scriptNames(report, collapsed).filter(name => !judged.has(nameKey(name))).sort((left, right) => left.localeCompare(right))
}

/** "44% over", "6% under"; a floor reads "5% below" or "4% above". */
export function slaMarginText(row: Pick<SlaMarginRow, 'pctOfLimit' | 'lowerBound' | 'measured' | 'limit'>): string {
  if (row.measured === null) return 'Not observed'
  if (row.pctOfLimit === null) return 'No margin'
  if (row.lowerBound) {
    // Anything meets a floor of zero; a measured zero is all the way below any other.
    if (!(row.limit > 0)) return 'meets a zero floor'
    const diff = (row.measured / row.limit - 1) * 100
    return `${percentText(diff)} ${diff < 0 ? 'below' : 'above'}`
  }
  if (!Number.isFinite(row.pctOfLimit)) return 'over a zero limit'
  const diff = row.pctOfLimit - 100
  return `${percentText(diff)} ${diff > 0 ? 'over' : 'under'}`
}

function percentText(diff: number): string {
  const magnitude = Math.abs(diff)
  const rounded = Math.round(magnitude)
  return rounded === 0 && magnitude > 0 ? '<1%' : `${rounded.toLocaleString()}%`
}

/** The bar's length on the capped scale, as a share (0–1) of the scale. */
export function slaMarginBarShare(pctOfLimit: number | null): { share: number; broken: boolean } {
  if (pctOfLimit === null) return { share: 0, broken: false }
  const broken = pctOfLimit > SLA_MARGIN_SCALE_CAP_PCT
  return { share: Math.max(0, Math.min(pctOfLimit, SLA_MARGIN_SCALE_CAP_PCT)) / SLA_MARGIN_SCALE_CAP_PCT, broken }
}
