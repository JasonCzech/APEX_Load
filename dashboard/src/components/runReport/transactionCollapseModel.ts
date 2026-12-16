import type { RunArchiveActionStats, RunArchiveMetricPopulation, RunArchiveReport } from '../../types'
import type { RunArchiveTransactionAnatomy } from '../../types/timeAnatomy'

/**
 * One row per script transaction (PT1.5). The archive marks each named
 * transaction row as the script's own or as an automatic per-request row
 * (`by_transaction[].origin`); this lays the transactions out the way the page
 * reads them: a transaction that wraps exactly one request shows that request
 * nested beneath it, and every other automatic row is listed in a trailing
 * "Other requests" group, so no row with an SLA result is lost.
 *
 * - `anatomy`: origins and the time anatomy are both present: one-to-one
 *   wrappers nest their request.
 * - `origin-only`: the time anatomy is missing or truncated: nothing is
 *   nested; every automatic row is under "Other requests".
 * - `none`: an older archive with no origins: every row, as recorded.
 */
export type TransactionCollapseBasis = 'anatomy' | 'origin-only' | 'none'

/** The population choice for the transaction rows as recorded, automatic ones included. */
export const ALL_RECORDED_ROWS_LABEL = 'All recorded rows'

/**
 * The Run Results page's population names when it collapses transactions.
 * Other surfaces (the composer, exports) keep reportPresentation's
 * populationLabels: their transaction figures are the rows as recorded.
 */
export const COLLAPSED_POPULATION_LABELS = { action: 'Requests', transaction: 'Transactions', unknown: 'Unclassified legacy records' } as const

export type TransactionOrigin = 'script' | 'auto_request'

export interface CollapsedTransactionRow {
  name: string
  stats: RunArchiveActionStats
  origin: TransactionOrigin
  /** The one request a one-to-one wrapper sends. */
  nested?: { name: string; stats: RunArchiveActionStats }
}

export interface TransactionCollapse {
  /** Script transactions, each with its nested request when it wraps exactly one. */
  rows: CollapsedTransactionRow[]
  /** The automatic rows shown nested beneath their transaction instead of on their own, by name. */
  hiddenAutomatic: string[]
  /** Automatic rows not nested anywhere: the trailing "Other requests" group. */
  other: CollapsedTransactionRow[]
  basis: TransactionCollapseBasis
}

/** Within 2% of one request per instance, and present in 98% of instances. */
const REQUESTS_PER_INSTANCE_TOLERANCE = 0.02
const MIN_PRESENCE_PCT = 98

/**
 * The request a transaction wraps one-to-one, or undefined: exactly one request
 * row, no other requests, about one request per instance, and that request in
 * (almost) every instance.
 */
export function oneToOneWrappedRequest(transaction: RunArchiveTransactionAnatomy): string | undefined {
  const requests = transaction.requests ?? []
  if (requests.length !== 1 || transaction.other_requests) return undefined
  const perInstance = transaction.decomposition?.avg_requests_per_instance
  // The epsilon keeps 0.98 and 1.02 inside "1 ± 0.02" despite binary rounding.
  if (typeof perInstance !== 'number' || Math.abs(perInstance - 1) > REQUESTS_PER_INSTANCE_TOLERANCE + 1e-9) return undefined
  if (!(requests[0].presence_pct >= MIN_PRESENCE_PCT)) return undefined
  return requests[0].action_name || undefined
}

function originOf(stats: RunArchiveActionStats): TransactionOrigin {
  return stats.origin === 'auto_request' ? 'auto_request' : 'script'
}

export function transactionCollapseBasis(report: RunArchiveReport | null | undefined): TransactionCollapseBasis {
  const rows = Object.values(report?.by_transaction ?? {})
  if (!rows.some(stats => stats.origin === 'script' || stats.origin === 'auto_request')) return 'none'
  const anatomy = report?.time_anatomy
  return anatomy && !anatomy.truncation?.truncated && (anatomy.transactions?.length ?? 0) > 0 ? 'anatomy' : 'origin-only'
}

/** A nested request's count must be within 2% of its transaction's: otherwise it is also sent elsewhere. */
const NESTED_COUNT_TOLERANCE = 0.02

export function nestedCountsMatch(parent: number, nested: number): boolean {
  if (!(parent > 0) || !(nested > 0)) return false
  return Math.abs(nested - parent) <= parent * NESTED_COUNT_TOLERANCE + 1e-9
}

export function collapseTransactions(report: RunArchiveReport | null | undefined): TransactionCollapse {
  const byTransaction = report?.by_transaction ?? {}
  const basis = transactionCollapseBasis(report)
  if (basis === 'none') {
    return {
      rows: Object.entries(byTransaction).map(([name, stats]) => ({ name, stats, origin: 'script' })),
      hiddenAutomatic: [],
      other: [],
      basis,
    }
  }
  const wrapped = new Map<string, string>()
  if (basis === 'anatomy') {
    const transactions = report?.time_anatomy?.transactions ?? []
    // How many transactions send each request (a transaction named like its
    // own request, an automatic row's anatomy, does not count).
    const senders = new Map<string, number>()
    for (const transaction of transactions) {
      const sent = new Set([...(transaction.requests ?? []).map(request => request.action_name), transaction.other_requests?.action_name])
      for (const request of sent) if (request && request !== transaction.name) senders.set(request, (senders.get(request) ?? 0) + 1)
    }
    for (const transaction of transactions) {
      if (transaction.requests_truncated) continue
      const request = oneToOneWrappedRequest(transaction)
      // A request another transaction also sends would show run-wide figures beneath one of them.
      if (request && request !== transaction.name && senders.get(request) === 1) wrapped.set(transaction.name, request)
    }
  }
  const lookupCI = <T>(record: Record<string, T> | null | undefined, name: string): T | undefined => {
    if (!record || !name) return undefined
    if (Object.prototype.hasOwnProperty.call(record, name)) return record[name]
    const lower = name.trim().toLowerCase()
    if (!lower) return undefined
    for (const [key, value] of Object.entries(record)) {
      if (key.trim().toLowerCase() === lower) return value
    }
    return undefined
  }
  const wrappedLower = new Map<string, string>()
  for (const [txName, requestName] of wrapped.entries()) {
    wrappedLower.set(txName.trim().toLowerCase(), requestName)
  }
  const rows: CollapsedTransactionRow[] = []
  const nestedNames = new Set<string>()
  const nestedNamesLower = new Set<string>()
  for (const [name, stats] of Object.entries(byTransaction)) {
    if (originOf(stats) !== 'script') continue
    const request = wrapped.get(name) ?? wrappedLower.get(name.trim().toLowerCase())
    const requestStats = request !== undefined ? lookupCI(byTransaction, request) ?? lookupCI(report?.by_request, request) : undefined
    // Nested only when the request's own count is its transaction's (one
    // request per instance, sent nowhere else), and its own SLA result is not
    // a failure or near miss: those stay in view under Other requests.
    const requestKind = request !== undefined ? lookupCI(report?.sla_rows, request)?.result_kind : undefined
    if (request !== undefined && requestStats && requestKind !== 'fail' && requestKind !== 'warn' && nestedCountsMatch(stats.transactions, requestStats.transactions)) {
      nestedNames.add(request)
      nestedNamesLower.add(request.trim().toLowerCase())
      rows.push({ name, stats, origin: 'script', nested: { name: request, stats: requestStats } })
    } else {
      rows.push({ name, stats, origin: 'script' })
    }
  }
  // An automatic row is left out only when it is shown beneath its transaction;
  // every other one (a script transaction named exactly like its request
  // included) stays reachable under "Other requests", with its SLA result.
  const hiddenAutomatic: string[] = []
  const other: CollapsedTransactionRow[] = []
  for (const [name, stats] of Object.entries(byTransaction)) {
    if (originOf(stats) !== 'auto_request') continue
    if (nestedNames.has(name) || nestedNamesLower.has(name.trim().toLowerCase())) hiddenAutomatic.push(name)
    else other.push({ name, stats, origin: 'auto_request' })
  }
  return { rows, hiddenAutomatic, other, basis }
}

/** The label of the trailing group of automatic rows not shown beneath a transaction. */
export function otherRequestsLabel(count: number): string {
  return `Other requests (${count.toLocaleString()})`
}

/** Shown open when any row in it failed or came near its limit, or holds the selection. */
export function otherRequestsOpenByDefault(kinds: readonly (string | undefined)[], containsSelection = false): boolean {
  return containsSelection || kinds.some(kind => kind === 'fail' || kind === 'warn')
}

/**
 * The report the headline reads when transactions are collapsed: the
 * transaction population's totals over script rows only, as the archive
 * computed them (a subset's percentiles and peak rate cannot be had by
 * subtraction). Unchanged when the archive has no script-only totals.
 */
export function scriptOnlyHeadlineReport<T extends RunArchiveReport | null>(report: T): T {
  const transaction = report?.metric_populations?.transaction
  const scriptOnly = transaction?.script_only
  if (!report || !transaction || !scriptOnly) return report
  const population: RunArchiveMetricPopulation = { ...scriptOnly }
  return { ...report, metric_populations: { ...report.metric_populations, transaction: population } }
}

/** The count the population choice shows for script transactions. */
export function scriptTransactionCount(report: RunArchiveReport | null | undefined): number | undefined {
  return report?.metric_populations?.transaction?.script_only?.transactions
}

const METHOD_IN_NAME = /_(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)_(?:https?_)?(.+)$/i
const LONG_NAME = 40
const TAIL_SEGMENTS = 2

/**
 * A long automatic name ("InquireCollectionData_POST_https_host_38443_Services_co")
 * as its method and path tail ("POST …/Services_co"). Short names, and names
 * that carry no method, are kept. The full name stays on hover and in CSV.
 */
export function shortAutomaticName(name: string): string {
  if (name.length <= LONG_NAME) return name
  const match = METHOD_IN_NAME.exec(name)
  if (!match) return name
  const segments = match[2].split('_').filter(Boolean)
  if (segments.length === 0) return name
  return `${match[1].toUpperCase()} …/${segments.slice(-TAIL_SEGMENTS).join('_')}`
}
