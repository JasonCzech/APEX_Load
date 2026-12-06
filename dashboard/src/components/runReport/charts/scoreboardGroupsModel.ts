import type { RunArchiveActionStats, RunArchiveReport } from '../../../types'
import { groupBreakdown, groupBreakdownLabel } from '../groupBreakdownModel'
import type { MetricPopulation } from '../reportPresentation'
import type { TransactionCollapse } from '../transactionCollapseModel'

/** A scoreboard group parent (PT2.8): the group's own totals and the rows listed beneath it. */
export interface ScoreboardGroup {
  /** As recorded; '' for records without a group. */
  name: string
  label: string
  totals?: RunArchiveActionStats
  /** Scoreboard row names beneath the group, nested requests included. */
  members: string[]
  /** The group's own figures per member: rows beneath the group show these, not the whole run's. */
  stats?: Record<string, RunArchiveActionStats>
}

/**
 * The old Summary table's groups for the scoreboard: none when the report
 * has no per-group breakdown (an older report), whose rows stay flat.
 */
export function scoreboardGroups(report: RunArchiveReport | null | undefined, population: MetricPopulation, collapse?: TransactionCollapse): ScoreboardGroup[] {
  const breakdown = groupBreakdown(report ?? null, population, collapse)
  if (breakdown.ungrouped) return []
  return breakdown.groups.map(group => ({
    name: group.name,
    label: groupBreakdownLabel(group.name),
    totals: group.totals,
    members: group.items.flatMap(item => item.nested ? [item.name, item.nested.name] : [item.name]),
    stats: Object.fromEntries(group.items.flatMap(item => item.nested ? [[item.name, item.stats], [item.nested.name, item.nested.stats]] : [[item.name, item.stats]])),
  }))
}
