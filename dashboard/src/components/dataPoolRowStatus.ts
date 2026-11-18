// Row statuses that runs skip, as the controller decides them
// (isActiveDataPoolRowStatus in pkg/api/handlers_data_pools.go). Status is
// legacy free text, so only these block a row: any other value, "ready" or
// "Active" included, is active.
const INACTIVE_DATA_POOL_ROW_STATUSES = new Set(['consumed', 'used', 'disabled', 'inactive', 'exhausted'])

/** Whether runs read a data pool row with this status: trimmed, any case. */
export function isActiveDataPoolRowStatus(status: string | null | undefined): boolean {
  return !INACTIVE_DATA_POOL_ROW_STATUSES.has((status || '').trim().toLowerCase())
}
