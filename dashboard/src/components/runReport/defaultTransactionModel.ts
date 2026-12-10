import type { RunArchiveReport } from '../../types'
import type { TransactionCollapse } from './transactionCollapseModel'

const RESULT_RANK: Record<string, number> = { fail: 0, warn: 1, pass: 2 }

/**
 * The transaction the report opens on under the collapsed presentation
 * (PT1.5): the script transaction that fails its SLA worst (highest P95 as a
 * share of its limit), then the nearest to failing, then the busiest. Never
 * an automatic per-request row. Undefined when there are no script rows.
 */
export function defaultScriptTransaction(report: RunArchiveReport | null | undefined, collapse: TransactionCollapse): string | undefined {
  const rows = collapse.rows.filter(row => row.origin !== 'auto_request')
  if (rows.length === 0) return undefined
  const sla = report?.sla_rows ?? {}
  const rank = (name: string) => RESULT_RANK[sla[name]?.result_kind ?? ''] ?? 3
  const margin = (name: string) => sla[name]?.limit_pct ?? -1
  return [...rows].sort((a, b) =>
    rank(a.name) - rank(b.name)
    || margin(b.name) - margin(a.name)
    || (b.stats.transactions ?? 0) - (a.stats.transactions ?? 0)
    || a.name.localeCompare(b.name),
  )[0].name
}
