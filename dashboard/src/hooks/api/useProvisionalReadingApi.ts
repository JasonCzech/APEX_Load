import type { ProvisionalReadingsResponse } from '../../types/provisionalReading'
import { request } from '../apiClient'

/** The provisional readings the controller holds of a run in progress. */
export function fetchProvisionalReadings(testId: string, signal?: AbortSignal): Promise<ProvisionalReadingsResponse> {
  return request<ProvisionalReadingsResponse>(`/tests/${encodeURIComponent(testId)}/provisional-analysis`, { signal })
}
