import type { MetricsHistoryPoint } from '../../../types'
import { transactionChartSeriesKey } from '../../transactionChartSeries'
import type { SlaStatusKind } from '../metricVocabulary'

/** A sparkline draws at most this many points. */
export const SPARKLINE_MAX_POINTS = 60
/** Beyond this many rows, sparklines draw only for rows in view. */
export const SPARKLINE_EAGER_ROWS = 50

/** What the scoreboard's margin bar reads from a row: the latency limit, or else the share-within-a-threshold rule. */
export interface ScoreboardMarginRow {
  status: SlaStatusKind
  volume: number
  p95_ms: number
  /** No success was timed: p95_ms is the commands' own time, not judged. */
  latency_not_timed?: boolean
  has_sla?: boolean
  sla_ms?: number
  response_time_sla_required_met_pct?: number
  missed_pct?: number
  /** The share met, when known (a response-time SLA result's met_pct). */
  met_pct?: number
  /**
   * 'share': the row's only rule is a share within a threshold (a row built
   * from a response-time SLA result), judged as PT2.3 judges it, never as P95
   * against the threshold.
   */
  margin_basis?: 'share'
}

export interface ScoreboardMargin {
  pctOfLimit: number
  lowerBound: boolean
  measured: number
  limit: number
  kind: SlaStatusKind
}

/**
 * A row's margin, encoded as the SLA margin chart encodes it (PT2.3): the
 * measured P95 as a percentage of its limit or, for a share-within rule, the
 * required share over the met share. Undefined without a judged rule.
 */
export function scoreboardMargin(row: ScoreboardMarginRow): ScoreboardMargin | undefined {
  if (row.status === 'not_timed' || row.status === 'not_observed' || row.status === 'no_sla' || !(row.volume > 0)) return undefined
  if (row.margin_basis !== 'share' && !row.latency_not_timed && row.has_sla && typeof row.sla_ms === 'number' && row.sla_ms > 0 && Number.isFinite(row.p95_ms)) {
    return { pctOfLimit: (row.p95_ms / row.sla_ms) * 100, lowerBound: false, measured: row.p95_ms, limit: row.sla_ms, kind: row.status }
  }
  const required = row.response_time_sla_required_met_pct
  if (typeof required === 'number' && required > 0 && typeof row.missed_pct === 'number' && Number.isFinite(row.missed_pct)) {
    const met = typeof row.met_pct === 'number' && Number.isFinite(row.met_pct) ? row.met_pct : Math.max(0, 100 - row.missed_pct)
    return { pctOfLimit: met > 0 ? (required / met) * 100 : Number.POSITIVE_INFINITY, lowerBound: true, measured: met, limit: required, kind: row.status }
  }
  return undefined
}

/**
 * A transaction's average response time over the run, averaged into at most
 * SPARKLINE_MAX_POINTS buckets; a bucket with no sample is a gap. Undefined
 * when the history carries no series for the name (an older archive).
 */
export function sparklineSeries(history: readonly MetricsHistoryPoint[] | undefined, name: string, maxPoints = SPARKLINE_MAX_POINTS): (number | null)[] | undefined {
  if (!history?.length) return undefined
  const key = transactionChartSeriesKey(name, 'avgMs')
  const tpsKey = transactionChartSeriesKey(name, 'tps')
  // The history maps a missing per-transaction average to 0; an interval in
  // which the transaction completed nothing (no throughput) is a gap.
  const values = history.map(point => {
    const value = point[key]
    const tps = point[tpsKey]
    if (typeof value !== 'number' || !Number.isFinite(value)) return null
    return value > 0 || (typeof tps === 'number' && tps > 0) ? value : null
  })
  if (!values.some(value => value !== null)) return undefined
  const buckets = Math.min(maxPoints, values.length)
  const out: (number | null)[] = []
  for (let bucket = 0; bucket < buckets; bucket += 1) {
    const start = Math.floor((bucket * values.length) / buckets)
    const end = Math.floor(((bucket + 1) * values.length) / buckets)
    let sum = 0
    let count = 0
    for (let index = start; index < end; index += 1) {
      const value = values[index]
      if (value !== null) { sum += value; count += 1 }
    }
    out.push(count ? sum / count : null)
  }
  return out
}
