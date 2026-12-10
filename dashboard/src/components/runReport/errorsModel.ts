import type { RunArchiveReport } from '../../types'
import { scriptTransactionCount } from './transactionCollapseModel'

export type ErrorsState = 'none' | 'present'

const POPULATIONS = ['action', 'transaction', 'unknown'] as const

/**
 * PT2.13: whether the Errors section has anything to show. It is 'none' only
 * when every recorded population counted zero errors, no error pattern was
 * grouped and no SOAP fault was recorded; errors in any one population (the
 * request population alone, say) make it 'present'.
 */
export function errorsState(report: RunArchiveReport | null | undefined): ErrorsState {
  if (!report) return 'none'
  if ((report.error_patterns?.length ?? 0) > 0) return 'present'
  if (Object.values(report.by_soap_fault_code ?? {}).some(count => count > 0)) return 'present'
  const populations = report.metric_populations
  const counted = POPULATIONS.map(key => populations?.[key]).filter(population => population !== undefined)
  if (counted.length > 0) return counted.some(population => (population?.errors ?? 0) > 0) ? 'present' : 'none'
  return (report.overview?.errors ?? 0) > 0 ? 'present' : 'none'
}

function count(value: number, one: string, many: string): string {
  return `${value.toLocaleString()} ${value === 1 ? one : many}`
}

/**
 * The Errors section's one line when there were none: "No errors in 31,972
 * requests and 31,963 transactions." Transactions are the script
 * transactions when the archive counted them apart from automatic per-request
 * rows. A population with no records is not named.
 */
export function noErrorsSentence(report: RunArchiveReport | null | undefined): string {
  const populations = report?.metric_populations
  const parts: string[] = []
  const requests = populations?.action?.transactions ?? 0
  const transactions = scriptTransactionCount(report) ?? populations?.transaction?.transactions ?? 0
  if (requests > 0) parts.push(count(requests, 'request', 'requests'))
  if (transactions > 0) parts.push(count(transactions, 'transaction', 'transactions'))
  if (parts.length === 0) {
    const records = populations?.unknown?.transactions ?? (populations ? 0 : report?.overview?.transactions ?? 0)
    if (records > 0) parts.push(count(records, 'record', 'records'))
  }
  return parts.length ? `No errors in ${parts.join(' and ')}.` : 'No errors were recorded.'
}
