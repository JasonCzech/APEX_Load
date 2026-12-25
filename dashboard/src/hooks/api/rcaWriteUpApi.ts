import type { RcaWriteUp } from '../../types/rca'
import { request } from '../apiClient'

export const rcaWriteUpApi = {
  // Asks the configured AI model to write a completed analysis up.
  create(testId: string, analysisId: string, signal?: AbortSignal) {
    return request<RcaWriteUp>(`/tests/${encodeURIComponent(testId)}/archive/root-cause/analyses/${encodeURIComponent(analysisId)}/narrative`, { method: 'POST', signal })
  },
}
