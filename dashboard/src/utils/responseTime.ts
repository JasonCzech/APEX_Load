// Attempts that were not timed: an iPad step whose screen was already there
// before its command is counted and has no response time. The server leaves
// such attempts out of every average and percentile. A row of which none was
// timed (`not_timed` with the percentile quality "unavailable") has no
// response time at all, and its time fields arrive as 0.

interface ResponseTimeRow {
  not_timed?: number | boolean
  percentile_quality?: string
  /** The row's attempts, on rows that carry no percentile quality (other rows have their transactions by name here). */
  count?: number
  transactions?: unknown
  /** How many instances a transaction's duration figures are over. */
  samples?: number
}

const RESPONSE_TIME_FIELDS = [
  'avg_response_ms', 'min_response_ms', 'max_response_ms',
  'avg_ms', 'min_ms', 'max_ms', 'p50_ms', 'p90_ms', 'p95_ms', 'p99_ms',
]

/** How many of a row's attempts its response times are taken over. */
export function timedCount(attempts: number, notTimed: number | undefined): number {
  return Math.max(0, attempts - (notTimed ?? 0))
}

/** Whether a row has attempts and none of them was timed. */
export function hasNoResponseTime(row: ResponseTimeRow | null | undefined): boolean {
  if (row?.samples === 0 && row.percentile_quality === 'unavailable') return true
  if (!row?.not_timed) return false
  if (row.not_timed === true || row.percentile_quality === 'unavailable') return true
  if (row.percentile_quality !== undefined) return false
  // A load group's `transactions` leaves its errors out, so the count alone
  // cannot tell: a row with a response time has a timed attempt.
  const attempts = row.count ?? row.transactions
  const times = row as Record<string, unknown>
  return typeof attempts === 'number' && attempts <= row.not_timed
    && !RESPONSE_TIME_FIELDS.some(field => Number(times[field] ?? 0) > 0)
}

function clearUntimedTimes(value: unknown): void {
  if (Array.isArray(value)) {
    value.forEach(clearUntimedTimes)
    return
  }
  if (value === null || typeof value !== 'object') return
  const row = value as Record<string, unknown>
  if (hasNoResponseTime(row)) {
    RESPONSE_TIME_FIELDS.forEach(field => { if (typeof row[field] === 'number') row[field] = Number.NaN })
  }
  Object.values(row).forEach(clearUntimedTimes)
}

/**
 * Parses a server payload. Where none of a row's attempts was timed its
 * response times become NaN: unknown, which formatters show as missing and
 * charts as a gap, and which no limit judges. A payload without such attempts
 * is what JSON.parse returns.
 */
export function parseServerJSON(text: string): unknown {
  const value = JSON.parse(text) as unknown
  if (text.includes('"not_timed"')) clearUntimedTimes(value)
  return value
}
