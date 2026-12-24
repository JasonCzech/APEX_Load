import type { TransactionResponseTimeSLAResult } from '../types'

type Counts = Pick<TransactionResponseTimeSLAResult, 'total_count' | 'eligible_success_count' | 'excluded_error_count'>

/**
 * How many samples a response-time target left out because they were not
 * timed: on an iPad, a step whose screen was already there before its command,
 * or came at a time not known.
 */
export function transactionSlaNotTimedCount(row: Counts): number {
  return Math.max(0, row.total_count - row.eligible_success_count - row.excluded_error_count)
}

/** The words for those samples, as the report's exports write them. */
export function transactionSlaNotTimedReason(count: number): string {
  return `${count.toLocaleString()} not timed: ${count === 1 ? 'its screen was' : 'their screens were'} already there before the command or came at an unknown time`
}
