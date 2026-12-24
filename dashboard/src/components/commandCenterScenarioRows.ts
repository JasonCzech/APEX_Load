import type { LiveMetrics, TransactionResponseTimeSLAResult, TxMetrics, VUserRampStatus } from '../types'
import { filterAndSortRows, type CommandTableSort } from './commandCenterTableSort'
import { groupTransactionKey } from './testExecutionMetricsModel'
import { timedCount } from '../utils/responseTime'

export interface CommandGroup {
  key: string
  name: string
  scriptId?: string
  protocol: string
  role?: 'load' | 'observer'
  current: number
  target: number
  targetVusers: number
  targetMode: 'vusers' | 'tps'
  /** The group's TPS target; in a goal run it includes a staged, unapplied draft. */
  targetTps?: number
  /** A goal run's applied TPS target. */
  committedTargetTps?: number
  /** The targets the engine held a goal group to over its goal window, which its gap is measured against. */
  goalWindowTargetTps?: number
  throughputGapPct?: number
  throughputTargetMissed?: boolean
  suggestedVusers?: number
  /** A traffic-profile group's place in its profile. */
  profile?: import('./goalThroughputModel').ProfilePosition
  minVusers?: number
  maxVusers?: number
  activeVuserRamp?: VUserRampStatus
  /** Transactions per second in the last sample window; goal targets are in TPS. */
  tps: number
  /** The throughput the page shows: the page's population (requests/s or TPS) over its window. */
  rate: number
  /** Requests per second over the page's window; a browser group's are the requests its pages make. */
  requestRate?: number
  /** Completed iterations per minute over the last minute; unset when not reported. */
  journeysPerMin?: number
  art: number
  p95?: number
  /** Failed over attempted in the page's error population, run to date where reported. */
  errorPct: number
  p99: number
  /** The attempts and failures behind errorPct. */
  attempts: number
  errors: number
  color: string
}

export interface GroupRunRow {
  id: string
  name: string
  protocol: string
  currentVusers?: number
  targetVusers?: number
  rate: number
  /** A browser group's completed iterations per minute; unset for other groups. */
  journeysPerMin?: number
  targetTps?: number
  throughputGap?: number
  attempts: number
  errors: number
  /** Undefined before the group's first attempt. */
  errorPct?: number
  art: number
  p50: number
  p90: number
  p95?: number
  p99: number
}

export interface TransactionRunRow {
  id: string
  name: string
  /** The group whose share the row is; absent when the source does not say. */
  group?: string
  protocol: string
  tps: number
  attempts: number
  errors: number
  errorPct: number
  /** Attempts without a response time: in attempts, in none of the times. */
  notTimed?: number
  art: number
  p50: number
  p90: number
  p95?: number
  p99: number
  slaThresholdMs?: number
  slaRequiredMetPct?: number
  slaThresholdSource?: string
  slaMissedPct?: number
  slaEligibleCount?: number
  slaStatus?: TransactionResponseTimeSLAResult['status']
}

/** A group whose VUsers drive a real browser: its iterations are user journeys. */
export function isBrowserGroup(group: { protocol?: string }): boolean {
  return group.protocol === 'browser'
}

// A transaction's `count` already includes its errors.
function errorPctFromAttempts(errors: number, attempts: number) {
  if (attempts <= 0) return errors > 0 ? 100 : 0
  return Math.min(100, errors / attempts * 100)
}

function calculateThroughputGap(tps: number, targetTps?: number) {
  // No configured/reported target means there is no gap to report: returning 0 here
  // would render a fabricated "0.00%" next to a "--" target on every ordinary run.
  if (!targetTps || targetTps <= 0) return undefined
  return (targetTps - tps) / targetTps * 100
}

// Group rows show the same figures as Group Load: the group's rate over the
// page's window, and its attempts, failures and error rate run to date.
// Throughput targets and gaps are in TPS: a goal run's gap is the one Group
// Load shows, and another run's is the engine's, from its last sample.
export function buildGroupRunRows(groups: CommandGroup[], metrics?: LiveMetrics): GroupRunRow[] {
  return groups.map(group => {
    const groupMetrics = metrics?.groups?.[group.name]
    // A goal run shows the applied target its gap is measured against; a
    // staged draft lives in Group Load's input until it is applied.
    // (Measured over the engine's goal window, that is the window's target.)
    const targetTps = group.targetMode === 'tps'
      ? group.goalWindowTargetTps ?? group.committedTargetTps ?? group.targetTps ?? group.target
      : groupMetrics?.target_tps ?? group.targetTps
    return {
      id: `group-${group.key}`,
      name: group.name,
      protocol: group.protocol,
      currentVusers: groupMetrics?.vusers ?? group.current,
      targetVusers: group.targetVusers,
      rate: group.rate,
      journeysPerMin: isBrowserGroup(group) ? group.journeysPerMin : undefined,
      targetTps,
      // The gap Group Load shows: a goal run's is measured on its averaged
      // rate against its committed target.
      throughputGap: group.targetMode === 'tps'
        ? group.throughputGapPct
        : groupMetrics?.throughput_gap_pct ?? calculateThroughputGap(group.tps, targetTps),
      attempts: group.attempts,
      errors: group.errors,
      errorPct: group.attempts > 0 ? group.errorPct : undefined,
      art: groupMetrics?.avg_response_ms ?? group.art,
      p50: groupMetrics?.p50_ms ?? group.art * 0.72,
      p90: groupMetrics?.p90_ms ?? group.art * 1.55,
      p95: groupMetrics?.p95_ms ?? group.art * 1.95,
      p99: groupMetrics?.p99_ms ?? group.p99,
    }
  })
}

/**
 * The groups a transaction has rows for in the Transactions table: each group
 * whose share it carries, or else the one group that ran all of it (the run's
 * only group, soleGroup, when the source does not say). undefined is a row
 * with no group.
 */
export function transactionRowGroups(tx: TxMetrics, soleGroup?: string): Array<string | undefined> {
  const shares = Object.keys(tx.by_group ?? {}).filter(group => tx.by_group?.[group])
  if (shares.length > 1) return shares.sort((left, right) => left.localeCompare(right))
  return [tx.groups?.length === 1 ? tx.groups[0] : tx.groups?.length ? undefined : soleGroup]
}

function matchingTransactionSlaResult(
  slaResults: ReadonlyArray<TransactionResponseTimeSLAResult> | undefined,
  txName: string,
  group?: string,
): TransactionResponseTimeSLAResult | undefined {
  if (!slaResults?.length) return undefined
  const normalizedTx = txName.trim().toLowerCase()
  if (!normalizedTx) return undefined
  const normalizedGroup = group?.trim().toLowerCase()
  const candidates = slaResults.filter(
    res => res.transaction.trim().toLowerCase() === normalizedTx
      && (!normalizedGroup || res.group.trim().toLowerCase() === normalizedGroup),
  )
  if (candidates.length === 0) return undefined
  if (candidates.length === 1) return candidates[0]
  // When ungrouped rows aggregate across groups, aggregate eligible/missed counts.
  const first = candidates[0]
  const totalEligible = candidates.reduce((sum, item) => sum + item.eligible_success_count, 0)
  const totalMissed = candidates.reduce((sum, item) => sum + item.missed_count, 0)
  const totalExcluded = candidates.reduce((sum, item) => sum + item.excluded_error_count, 0)
  const totalCount = candidates.reduce((sum, item) => sum + item.total_count, 0)
  const agreesThreshold = candidates.every(item => Math.abs(item.threshold_ms - first.threshold_ms) < 1e-6)
  const agreesReqPct = candidates.every(item => Math.abs(item.required_met_pct - first.required_met_pct) < 1e-6)
  const status: TransactionResponseTimeSLAResult['status'] = candidates.some(item => item.status === 'fail')
    ? 'fail'
    : candidates.some(item => item.status === 'pass')
      ? 'pass'
      : candidates.some(item => item.status === 'not_evaluated')
        ? 'not_evaluated'
        : 'not_observed'
  return {
    group: '',
    transaction: first.transaction,
    threshold_ms: agreesThreshold ? first.threshold_ms : 0,
    threshold_source: agreesThreshold ? first.threshold_source : undefined,
    total_count: totalCount,
    eligible_success_count: totalEligible,
    excluded_error_count: totalExcluded,
    missed_count: totalMissed,
    missed_pct: totalEligible > 0 ? (totalMissed / totalEligible) * 100 : 0,
    met_pct: totalEligible > 0 ? ((totalEligible - totalMissed) / totalEligible) * 100 : 0,
    required_met_pct: agreesReqPct ? first.required_met_pct : 0,
    status,
  }
}

// Transaction rows, one for each group that ran the transaction: TPS over
// the page's window where the history has it (recentTps by transaction,
// recentGroupTps by groupTransactionKey), else the last sample's; attempts,
// failures and response times are the last sample window's, as live
// transaction counts are only kept per window. A transaction the source does
// not attribute belongs to soleGroup, the run's only group, if it has one.
export function buildTransactionRunRows(
  metrics?: LiveMetrics,
  transactionSnapshot?: Record<string, TxMetrics>,
  recentTps?: Record<string, number>,
  recentGroupTps?: Record<string, number>,
  soleGroup?: string,
  slaSnapshot?: ReadonlyArray<TransactionResponseTimeSLAResult>,
): TransactionRunRow[] {
  const transactions = (metrics?.transactions && Object.keys(metrics.transactions).length > 0)
    ? metrics.transactions
    : transactionSnapshot
  const slaResults = (metrics?.transaction_response_time_sla && metrics.transaction_response_time_sla.length > 0)
    ? metrics.transaction_response_time_sla
    : slaSnapshot
  const row = (key: string, name: string, group: string | undefined, protocol: string, tps: number, figures: Pick<TxMetrics, 'count' | 'errors' | 'not_timed' | 'avg_ms' | 'p50_ms' | 'p90_ms' | 'p95_ms' | 'p99_ms'>): TransactionRunRow => {
    const sla = matchingTransactionSlaResult(slaResults, name, group)
    return {
      id: `transaction-${encodeURIComponent(group ?? '')}:${encodeURIComponent(key)}`,
      name: key,
      group,
      protocol,
      tps: (group === undefined ? undefined : recentGroupTps?.[groupTransactionKey(group, name)]) ?? tps,
      attempts: figures.count,
      errors: figures.errors,
      ...(figures.not_timed ? { notTimed: figures.not_timed } : {}),
      errorPct: errorPctFromAttempts(figures.errors, figures.count),
      art: figures.avg_ms,
      p50: figures.p50_ms,
      p90: figures.p90_ms,
      p95: figures.p95_ms,
      p99: figures.p99_ms,
      ...(sla ? {
        ...(sla.threshold_ms > 0 ? { slaThresholdMs: sla.threshold_ms } : {}),
        ...(sla.required_met_pct > 0 ? { slaRequiredMetPct: sla.required_met_pct } : {}),
        ...(sla.threshold_source ? { slaThresholdSource: sla.threshold_source } : {}),
        slaMissedPct: sla.missed_pct,
        slaEligibleCount: sla.eligible_success_count,
        slaStatus: sla.status,
      } : {}),
    }
  }
  return Object.entries(transactions || {}).flatMap(([key, tx]) => {
    if (!tx) return []
    const name = tx.name?.trim() || key
    const protocol = tx.dependency_type || 'transaction'
    return transactionRowGroups(tx, soleGroup).map(group => {
      const share = group === undefined ? undefined : tx.by_group?.[group]
      return share
        ? row(key, name, group, protocol, share.tps ?? 0, share)
        : row(key, name, group, protocol, recentTps?.[name] ?? tx.tps ?? 0, tx)
    })
  })
}

export interface TransactionTableSection {
  id: string
  label: string
  noun: string
  /** The group's heading row: its transactions' TPS, attempts and failures added up, their ART weighted by timed attempts, the group's own percentiles. */
  summary: TransactionRunRow
  rows: TransactionRunRow[]
}

// transactionTableSections nests transaction rows under their groups. rows are
// the table's filtered, sorted rows and keep their order inside each group;
// allRows (unfiltered) give each heading its totals. Groups sort by their
// headings on the table's sort, rows the source does not attribute last.
export function transactionTableSections(
  rows: TransactionRunRow[],
  allRows: TransactionRunRow[],
  groupRows: GroupRunRow[],
  sort: CommandTableSort,
): TransactionTableSection[] {
  const byGroup = new Map<string, TransactionRunRow[]>()
  for (const row of rows) {
    const key = row.group ?? ''
    byGroup.set(key, [...(byGroup.get(key) ?? []), row])
  }
  const sections = [...byGroup.entries()].map(([group, groupTransactions]): TransactionTableSection => {
    const members = allRows.filter(row => (row.group ?? '') === group)
    const attempts = members.reduce((total, row) => total + row.attempts, 0)
    const errors = members.reduce((total, row) => total + row.errors, 0)
    const own = group ? groupRows.find(row => row.name === group) : undefined
    // Over the timed attempts: a transaction without one has no ART.
    const timed = members.reduce((total, row) => total + timedCount(row.attempts, row.notTimed), 0)
    const weightedArt = timed > 0 ? members.reduce((total, row) => total + (Number.isNaN(row.art) ? 0 : row.art * timedCount(row.attempts, row.notTimed)), 0) / timed : Number.NaN
    const label = group || 'No group'
    return {
      id: `group-${encodeURIComponent(group)}`,
      label,
      noun: 'transaction',
      rows: groupTransactions,
      summary: {
        id: `group-${encodeURIComponent(group)}`,
        name: label,
        group: group || undefined,
        protocol: own?.protocol ?? '',
        tps: members.reduce((total, row) => total + row.tps, 0),
        attempts,
        errors,
        errorPct: errorPctFromAttempts(errors, attempts),
        art: weightedArt,
        p50: own?.p50 ?? Number.NaN,
        p90: own?.p90 ?? Number.NaN,
        p95: own ? own.p95 : undefined,
        p99: own?.p99 ?? Number.NaN,
      },
    }
  })
  const order = filterAndSortRows(sections.filter(section => section.summary.group !== undefined).map(section => section.summary), '', sort).map(summary => summary.id)
  const rank = new Map(order.map((id, index) => [id, index]))
  return sections.sort((left, right) => (rank.get(left.id) ?? Number.MAX_SAFE_INTEGER) - (rank.get(right.id) ?? Number.MAX_SAFE_INTEGER))
}
