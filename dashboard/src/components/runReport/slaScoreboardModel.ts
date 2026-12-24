import type { RunArchiveActionStats, RunArchiveSLARow, TransactionResponseTimeSLAResult } from '../../types'
import type { MetricPopulation } from './reportPresentation'
import { slaRowStatusKind, slaRowStatusLabel, slaStatusLabel, type SlaStatusKind } from './metricVocabulary'
import type { ReportScoreboardSort, ReportScoreboardSortKey, ReportScoreboardResult } from './reportViewState'
import { lookupCaseInsensitive } from './runReportScopeModel'
import { shortAutomaticName, type TransactionCollapse } from './transactionCollapseModel'
import type { ScoreboardGroup } from './charts/scoreboardGroupsModel'
import { transactionSlaNotTimedCount } from '../../utils/transactionSlaNotTimed'

/**
 * The SLA scoreboard's rows, their order and their result filter, apart from
 * the table that draws them, so the report builder's scoreboard block
 * (blocks/slaScoreboard.ts) lists the rows in the order the page shows them.
 */

export type ScoreboardSortKey = ReportScoreboardSortKey
export type ScoreboardSortDir = 'asc' | 'desc'
export type ScoreboardResultFilter = 'all' | ReportScoreboardResult

export type ScoreboardItem = RunArchiveSLARow & {
  avg_ms?: number
  errors?: number
  missed_pct?: number
  group_name?: string
  status: SlaStatusKind
  /** Shown in place of the name: a long automatic name's method and path tail. */
  display_name?: string
  nested?: { name: string; stats: RunArchiveActionStats }
  /** Under the trailing "Other requests" group (collapsed transactions). */
  other?: boolean
  /** The nested request's own SLA row, when it has one. */
  nestedRow?: ScoreboardItem
  /** A response-time SLA result's share met. */
  met_pct?: number
  /** 'share': the row's rule is a share within a threshold (scoreboardMargin). */
  margin_basis?: 'share'
  /** Beneath a group: the whole-run row, which the SLA result and margin judge. */
  whole?: ScoreboardItem
}

export const DEFAULT_SCOREBOARD_SORT: ReportScoreboardSort = { key: 'result', dir: 'desc' }

/** Worst first when sorted descending. */
const STATUS_RANK: Record<SlaStatusKind, number> = { fail: 5, warn: 4, pass: 3, not_timed: 2, not_observed: 1, no_sla: 0 }

/** The row's one SLA label: "Pass — near limit (94%)", "Fail — error rate". */
export function scoreboardRowStatusLabel(row: ScoreboardItem): string {
  return slaRowStatusLabel({ ...row, result_kind: row.status })
}

function sortValue(row: ScoreboardItem, key: ScoreboardSortKey) {
  switch (key) {
    case 'volume': return row.volume
    case 'avg': return row.avg_ms ?? -1
    case 'p50': return row.p50_ms ?? -1
    case 'p90': return row.p90_ms ?? -1
    case 'p95': return row.p95_ms
    case 'p99': return row.p99_ms ?? -1
    case 'errors': return row.errors ?? -1
    case 'error': return row.error_pct
    case 'result': return STATUS_RANK[row.status]
    case 'name':
    default:
      return row.name.toLowerCase()
  }
}

export function compareScoreboardRows(a: ScoreboardItem, b: ScoreboardItem, key: ScoreboardSortKey, dir: ScoreboardSortDir) {
  const left = sortValue(a, key)
  const right = sortValue(b, key)
  const factor = dir === 'asc' ? 1 : -1
  // A time that is unknown (no attempt was timed) sorts as a missing one does.
  if (typeof left === 'number' && typeof right === 'number') return factor * ((Number.isNaN(left) ? -1 : left) - (Number.isNaN(right) ? -1 : right))
  return factor * String(left).localeCompare(String(right))
}

/** A row beneath a group shows the group's own figures; its SLA result and margin stay the run's. */
export function withGroupStats(row: ScoreboardItem, group: ScoreboardGroup): ScoreboardItem {
  const stats = group.stats?.[row.name]
  const nestedStats = row.nested ? group.stats?.[row.nested.name] : undefined
  if (!stats && !nestedStats) return row
  return {
    ...row,
    ...(stats ? {
      volume: stats.transactions,
      avg_ms: stats.avg_response_ms,
      min_ms: stats.min_response_ms,
      p50_ms: stats.p50_ms,
      p90_ms: stats.p90_ms,
      p95_ms: stats.p95_ms ?? 0,
      p99_ms: stats.p99_ms,
      max_ms: stats.max_response_ms,
      percentile_quality: stats.percentile_quality,
      errors: stats.errors,
      error_pct: stats.error_pct,
    } : {}),
    nested: row.nested && nestedStats ? { ...row.nested, stats: nestedStats } : row.nested,
    whole: row,
  }
}

export interface ScoreboardRowsInput {
  rows: RunArchiveSLARow[]
  actionsStats?: Record<string, RunArchiveActionStats>
  responseTimeSlaResults?: TransactionResponseTimeSLAResult[]
  population?: MetricPopulation
  collapse?: TransactionCollapse
}

/** Each transaction's worst response-time SLA result (a failure, else the largest miss). */
function responseTimeResultsByName(results: TransactionResponseTimeSLAResult[] | undefined): Map<string, TransactionResponseTimeSLAResult> {
  const map = new Map<string, TransactionResponseTimeSLAResult>()
  for (const item of results ?? []) {
    const key = item.transaction?.trim().toLowerCase()
    if (!key) continue
    const existing = map.get(key)
    if (!existing || item.status === 'fail' || (existing.status !== 'fail' && item.missed_pct > existing.missed_pct)) {
      map.set(key, item)
    }
  }
  return map
}

/** Whether the rows are collapsed to script transactions (TransactionSlaScoreboard's `collapse`). */
export function scoreboardCollapsing(input: Pick<ScoreboardRowsInput, 'population' | 'collapse'>): TransactionCollapse | undefined {
  const population = input.population ?? 'transaction'
  return population === 'transaction' && input.collapse && input.collapse.basis !== 'none' ? input.collapse : undefined
}

/** Every scoreboard row, before the reader's filter and order. */
export function buildScoreboardItems(input: ScoreboardRowsInput): ScoreboardItem[] {
  const { rows, actionsStats, responseTimeSlaResults } = input
  const population = input.population ?? 'transaction'
  const collapsing = scoreboardCollapsing(input)
  const rtByName = responseTimeResultsByName(responseTimeSlaResults)
  if ((population === 'action' || (population !== 'transaction' && rows.length === 0)) && actionsStats) {
    return Object.entries(actionsStats).map(([name, stats]) => ({
      name,
      volume: stats.transactions,
      avg_ms: stats.avg_response_ms,
      min_ms: stats.min_response_ms,
      p50_ms: stats.p50_ms,
      p90_ms: stats.p90_ms,
      p95_ms: stats.p95_ms ?? 0,
      p99_ms: stats.p99_ms,
      max_ms: stats.max_response_ms,
      percentile_quality: stats.percentile_quality,
      errors: stats.errors,
      error_pct: stats.error_pct,
      has_sla: false,
      result_kind: 'no_sla',
      status: 'no_sla' as const,
      result: slaStatusLabel('no_sla'),
    }))
  }
  let combined: ScoreboardItem[]
  if (rows.length === 0 && population === 'transaction' && (responseTimeSlaResults?.length ?? 0) > 0) {
    combined = (responseTimeSlaResults ?? []).map(rt => {
      const stats = lookupCaseInsensitive(actionsStats, rt.transaction)
      const status: SlaStatusKind = rt.status === 'fail' ? 'fail' : rt.status === 'not_observed' ? 'not_observed' : rt.status === 'pass' ? 'pass' : transactionSlaNotTimedCount(rt) > 0 ? 'not_timed' : 'no_sla'
      return {
        name: rt.transaction || 'No named transaction observed',
        group_name: rt.group,
        volume: stats?.transactions ?? rt.eligible_success_count,
        avg_ms: stats?.avg_response_ms,
        min_ms: stats?.min_response_ms,
        p50_ms: stats?.p50_ms,
        p90_ms: stats?.p90_ms,
        p95_ms: stats?.p95_ms ?? 0,
        p99_ms: stats?.p99_ms,
        max_ms: stats?.max_response_ms,
        percentile_quality: stats?.percentile_quality,
        errors: stats?.errors ?? rt.excluded_error_count,
        error_pct: stats?.error_pct ?? 0,
        has_sla: true,
        sla_ms: rt.threshold_ms,
        response_time_sla_ms: rt.threshold_ms,
        response_time_sla_required_met_pct: rt.required_met_pct > 0 ? rt.required_met_pct : 95,
        response_time_sla_threshold_source: rt.threshold_source,
        missed_pct: rt.missed_pct,
        met_pct: rt.met_pct,
        margin_basis: 'share' as const,
        result_kind: status,
        status,
        result: slaStatusLabel(status),
      }
    })
  } else {
    combined = rows.map(row => {
      const stats = lookupCaseInsensitive(actionsStats, row.name)
      const rt = rtByName.get(row.name.trim().toLowerCase())
      return {
        ...row,
        status: slaRowStatusKind(row),
        group_name: rt?.group,
        avg_ms: stats?.avg_response_ms,
        errors: stats?.errors,
        response_time_sla_ms: row.response_time_sla_ms ?? rt?.threshold_ms,
        response_time_sla_required_met_pct: row.response_time_sla_required_met_pct ?? (rt ? (rt.required_met_pct > 0 ? rt.required_met_pct : 95) : undefined),
        response_time_sla_threshold_source: row.response_time_sla_threshold_source ?? rt?.threshold_source,
        missed_pct: rt?.missed_pct ?? (row.response_time_sla_met_pct !== undefined ? Math.max(0, 100 - row.response_time_sla_met_pct) : undefined),
      }
    })
  }
  if (!collapsing) {
    // Every recorded row: automatic names read as their method and path tail.
    return combined.map(row => {
      const stats = lookupCaseInsensitive(actionsStats, row.name)
      return stats?.origin === 'auto_request' || stats?.origin === 'automatic_request'
        ? { ...row, display_name: shortAutomaticName(row.name) }
        : row
    })
  }
  // One row per script transaction, its one request beneath it; every other
  // automatic row (with its own SLA result) under the trailing "Other requests".
  const hidden = new Set(collapsing.hiddenAutomatic)
  const hiddenLower = new Set(collapsing.hiddenAutomatic.map(name => name.trim().toLowerCase()))
  const other = new Set(collapsing.other.map(row => row.name))
  const otherLower = new Set(collapsing.other.map(row => row.name.trim().toLowerCase()))
  const nestedFor = new Map(collapsing.rows.map(row => [row.name, row.nested] as const))
  const nestedForLower = new Map(collapsing.rows.map(row => [row.name.trim().toLowerCase(), row.nested] as const))
  const byName = new Map(combined.map(row => [row.name, row] as const))
  const byNameLower = new Map(combined.map(row => [row.name.trim().toLowerCase(), row] as const))
  return combined
    .filter(row => !hidden.has(row.name) && !hiddenLower.has(row.name.trim().toLowerCase()))
    .map(row => {
      const rowLower = row.name.trim().toLowerCase()
      if (other.has(row.name) || otherLower.has(rowLower)) return { ...row, other: true, display_name: shortAutomaticName(row.name) }
      const nested = nestedFor.get(row.name) ?? nestedForLower.get(rowLower)
      // The nested request keeps its own SLA result, when it has one.
      return nested
        ? { ...row, nested, nestedRow: byName.get(nested.name) ?? byNameLower.get(nested.name.trim().toLowerCase()) }
        : row
    })
}

export interface ScoreboardOrder {
  sort: ReportScoreboardSort
  result: ScoreboardResultFilter
  /** The free-text filter the reader typed (not part of the shared view). */
  needle?: string
  population?: MetricPopulation
}

/** The sort key the table applies: an action population has no SLA result to sort by. */
export function effectiveScoreboardSortKey(order: Pick<ScoreboardOrder, 'sort' | 'population'>): ScoreboardSortKey {
  return order.population === 'action' && order.sort.key === 'result' ? 'volume' : order.sort.key
}

/** The header of rows that belong to no group. */
export const UNGROUPED_SCOREBOARD_GROUP: ScoreboardGroup = { name: '\u0000ungrouped', label: 'Ungrouped transactions', members: [] }

export type ScoreboardEntry =
  | { kind: 'row'; row: ScoreboardItem; group?: string }
  | { kind: 'group-header'; group: ScoreboardGroup; rows: number; open: boolean }

/** The groups the table lists rows under: the transaction population's groups that have members. */
export function scoreboardGroupList(groups: readonly ScoreboardGroup[] | undefined, population: MetricPopulation | undefined): ScoreboardGroup[] {
  return ((population ?? 'transaction') === 'transaction' ? groups ?? [] : []).filter(group => group.members.length > 0)
}

/**
 * The main rows (not "Other requests") as the table lists them (PT2.8): each
 * group's header, then its rows with the group's own figures, ordered by
 * those; rows in no group under their own header last. Without groups the
 * rows as they are. `isOpen` decides whether a group's rows follow its
 * header; while filtering, a group with no matching row is left out.
 */
export function groupScoreboardRows(
  mainRows: readonly ScoreboardItem[],
  groups: readonly ScoreboardGroup[],
  options: { sortKey: ScoreboardSortKey; sortDir: ScoreboardSortDir; filtering: boolean; isOpen: (group: ScoreboardGroup, rows: number) => boolean },
): ScoreboardEntry[] {
  if (groups.length === 0) return mainRows.map(row => ({ kind: 'row' as const, row }))
  const list: ScoreboardEntry[] = []
  const grouped = new Set<string>()
  for (const group of groups) {
    const members = new Set(group.members)
    const rows = mainRows.filter(row => members.has(row.name))
    rows.forEach(row => grouped.add(row.name))
    if (options.filtering && rows.length === 0) continue
    const open = options.isOpen(group, rows.length)
    list.push({ kind: 'group-header', group, rows: rows.length, open })
    // Ordered by the figures shown: the group's own, not the run's.
    if (open) list.push(...rows.map(row => withGroupStats(row, group)).sort((a, b) => compareScoreboardRows(a, b, options.sortKey, options.sortDir)).map(row => ({ kind: 'row' as const, row, group: group.name })))
  }
  // Rows in no group get a header of their own, so they never read as the last group's.
  const rest = mainRows.filter(row => !grouped.has(row.name))
  if (rest.length > 0) {
    const open = options.isOpen(UNGROUPED_SCOREBOARD_GROUP, rest.length)
    list.push({ kind: 'group-header', group: UNGROUPED_SCOREBOARD_GROUP, rows: rest.length, open })
    if (open) list.push(...rest.map(row => ({ kind: 'row' as const, row })))
  }
  return list
}

/** The rows the filters keep, in the table's order. */
export function orderScoreboardItems(items: readonly ScoreboardItem[], order: ScoreboardOrder): ScoreboardItem[] {
  const isActionPopulation = order.population === 'action'
  const key = effectiveScoreboardSortKey(order)
  const needle = (order.needle ?? '').trim().toLowerCase()
  return items
    // A transaction matches when it or its nested request has the chosen result (shown together).
    .filter(row => isActionPopulation || order.result === 'all' || row.status === order.result || row.nestedRow?.status === order.result)
    .filter(row => !needle
      || row.name.toLowerCase().includes(needle)
      || Boolean(row.nested?.name.toLowerCase().includes(needle))
      || scoreboardRowStatusLabel(row).toLowerCase().includes(needle))
    .sort((a, b) => compareScoreboardRows(a, b, key, order.sort.dir))
}
