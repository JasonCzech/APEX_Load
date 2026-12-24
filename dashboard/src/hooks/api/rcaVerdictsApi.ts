import type { RcaAcceptCauseRequest, RcaAcceptedCause, RcaAnalystVerdict, RcaVerdictRequest } from '../../types/rca'
import { request } from '../apiClient'

const verdicts = (testId: string, analysisId: string) => `/tests/${encodeURIComponent(testId)}/archive/root-cause/analyses/${encodeURIComponent(analysisId)}/verdicts`
const accepted = (projectId: string) => `/projects/${encodeURIComponent(projectId)}/root-cause/accepted-causes`

// What analysts say of an analysis, and the causes a project accepts for a time.
export const rcaVerdictsApi = {
  async list(testId: string, analysisId: string, signal?: AbortSignal) {
    return (await request<{ verdicts: RcaAnalystVerdict[] }>(verdicts(testId, analysisId), { signal })).verdicts
  },
  give(testId: string, analysisId: string, body: RcaVerdictRequest) {
    return request<RcaAnalystVerdict>(verdicts(testId, analysisId), { method: 'POST', body: JSON.stringify(body) })
  },
  async accepted(projectId: string, signal?: AbortSignal) {
    return (await request<{ causes: RcaAcceptedCause[] }>(accepted(projectId), { signal })).causes
  },
  accept(projectId: string, body: RcaAcceptCauseRequest) {
    return request<RcaAcceptedCause>(accepted(projectId), { method: 'PUT', body: JSON.stringify(body) })
  },
  removeAccepted(projectId: string, causeKey: string) {
    return request<void>(`${accepted(projectId)}?${new URLSearchParams({ cause_key: causeKey })}`, { method: 'DELETE' })
  },
}
