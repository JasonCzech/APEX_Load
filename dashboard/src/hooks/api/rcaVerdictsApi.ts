import type { RcaAcceptCauseRequest, RcaAcceptedCause, RcaAnalystVerdict, RcaVerdictRequest } from '../../types/rca'
import { request } from '../apiClient'

// What analysts say of an analysis, and the causes a project accepts for a time.
// Each call spells its route out, so the API contract check can match it.
export const rcaVerdictsApi = {
  async list(testId: string, analysisId: string, signal?: AbortSignal) {
    return (await request<{ verdicts: RcaAnalystVerdict[] }>(`/tests/${encodeURIComponent(testId)}/archive/root-cause/analyses/${encodeURIComponent(analysisId)}/verdicts`, { signal })).verdicts
  },
  give(testId: string, analysisId: string, body: RcaVerdictRequest) {
    return request<RcaAnalystVerdict>(`/tests/${encodeURIComponent(testId)}/archive/root-cause/analyses/${encodeURIComponent(analysisId)}/verdicts`, { method: 'POST', body: JSON.stringify(body) })
  },
  async accepted(projectId: string, signal?: AbortSignal) {
    return (await request<{ causes: RcaAcceptedCause[] }>(`/projects/${encodeURIComponent(projectId)}/root-cause/accepted-causes`, { signal })).causes
  },
  accept(projectId: string, body: RcaAcceptCauseRequest) {
    return request<RcaAcceptedCause>(`/projects/${encodeURIComponent(projectId)}/root-cause/accepted-causes`, { method: 'PUT', body: JSON.stringify(body) })
  },
  removeAccepted(projectId: string, causeKey: string) {
    return request<void>(`/projects/${encodeURIComponent(projectId)}/root-cause/accepted-causes?${new URLSearchParams({ cause_key: causeKey })}`, { method: 'DELETE' })
  },
}
