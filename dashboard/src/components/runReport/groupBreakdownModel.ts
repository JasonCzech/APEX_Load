import type { RunArchiveActionStats, RunArchiveLoadLevelSummary, RunArchiveReport } from '../../types'
import { reportPopulationActions, type MetricPopulation } from './reportPresentation'
import { nestedCountsMatch, type TransactionCollapse } from './transactionCollapseModel'

export type GroupBreakdownStats = RunArchiveActionStats & { average_rate_per_second?: number }

export interface GroupBreakdownItem {
  name: string
  stats: GroupBreakdownStats
  /** Collapsed transactions: the one request a one-to-one wrapper sends, from the same group. */
  nested?: GroupBreakdownItem
  /** Under "Other requests": the group the row was recorded in ('' for none). */
  group?: string
}

export interface GroupBreakdownGroup {
  /** The group's name as recorded; '' for records without a group. */
  name: string
  /** Undefined when the report has no per-group totals (an older report). */
  totals?: GroupBreakdownStats
  items: GroupBreakdownItem[]
}

export interface GroupBreakdown {
  overall?: GroupBreakdownStats
  groups: GroupBreakdownGroup[]
  /** The report predates per-group breakdowns: items are whole-run, not per group. */
  ungrouped: boolean
  truncated: boolean
  /** Automatic per-request rows shown beneath their transaction instead of on their own (collapsed transactions); 0 otherwise. */
  hiddenAutomatic: number
  /** Collapsed transactions: automatic rows not nested anywhere, each with its group, for a trailing "Other requests" group. */
  otherRequests: GroupBreakdownItem[]
}

const byName = (left: { name: string }, right: { name: string }) => left.name.localeCompare(right.name, undefined, { numeric: true, sensitivity: 'base' })

function items(record: Record<string, GroupBreakdownStats> | undefined): GroupBreakdownItem[] {
  return Object.entries(record || {}).map(([name, stats]) => ({ name, stats })).sort(byName)
}

// groupBreakdown lays the selected population out by group, then by the
// transactions (or requests) inside each group. A report without the
// breakdown lists the population's names under one whole-run section.
//
// With a transaction collapse (the transaction population only), automatic
// per-request rows are left out, a one-to-one wrapper carries its request
// nested beneath it, and the whole-run row is the script-only total. Group
// totals stay as recorded: the report has no script-only total per group.
export function groupBreakdown(report: RunArchiveReport | null, population: MetricPopulation, collapse?: TransactionCollapse): GroupBreakdown {
  const collapsing = population === 'transaction' && collapse && collapse.basis !== 'none' ? collapse : undefined
  // A report from before metric populations has only its mixed overview.
  const recordedOverall = report?.metric_populations ? report.metric_populations[population] : report?.overview
  const overall = collapsing ? report?.metric_populations?.transaction?.script_only ?? recordedOverall : recordedOverall
  const automatic = new Set([...(collapsing?.hiddenAutomatic ?? []), ...(collapsing?.other ?? []).map(row => row.name)])
  const nestedFor = new Map<string, string>()
  for (const row of collapsing?.rows ?? []) if (row.nested) nestedFor.set(row.name, row.nested.name)
  const otherRequests: GroupBreakdownItem[] = []
  let hiddenAutomatic = 0
  const arrange = (record: Record<string, GroupBreakdownStats> | undefined, group: string): GroupBreakdownItem[] => {
    const all = items(record)
    if (!collapsing) return all
    const nestedHere = new Set<string>()
    const arranged = all.filter(item => !automatic.has(item.name)).map(item => {
      const request = nestedFor.get(item.name)
      const stats = request !== undefined ? record?.[request] : undefined
      // The group's own figures for the request, nested only when they are its transaction's.
      if (!stats || request === undefined || !nestedCountsMatch(item.stats.transactions, stats.transactions)) return item
      nestedHere.add(request)
      return { ...item, nested: { name: request, stats } }
    })
    for (const item of all) {
      if (!automatic.has(item.name)) continue
      if (nestedHere.has(item.name)) hiddenAutomatic++
      else otherRequests.push({ ...item, group })
    }
    return arranged
  }
  const breakdown = report?.group_breakdown
  if (!breakdown) {
    const names = arrange(reportPopulationActions(report, population), '')
    return { overall, groups: names.length ? [{ name: '', items: names }] : [], ungrouped: true, truncated: false, hiddenAutomatic, otherRequests }
  }
  const groups = Object.entries(breakdown[population] || {})
    .map(([name, group]) => ({ name, totals: group.totals, items: arrange(group.items, name) }))
    .sort((left, right) => left.name === '' ? 1 : right.name === '' ? -1 : byName(left, right))
  return { overall, groups, ungrouped: false, truncated: Boolean(report?.group_breakdown_truncated?.includes(population)), hiddenAutomatic, otherRequests }
}

export function groupBreakdownLabel(name: string): string {
  return name || 'No group'
}

export function stageSummaryKey(level: RunArchiveLoadLevelSummary): string {
  return `${level.group}:${level.stage_index}:${level.target_vusers}`
}
