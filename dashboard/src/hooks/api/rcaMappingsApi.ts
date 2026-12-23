import type { RcaAnalysisResponse, RcaMappingCandidateRun, RcaMappingCandidates, RcaMappingDecision, RcaMappingDefinition } from '../../types/rca'
import { request } from '../apiClient'

// Root-cause mappings: what a run's dependency is in monitoring. A pair of
// dependency and target has one decision, saved as revisions; the controller
// refuses a save against a revision that has changed, and a second decision
// for a pair, with 409.

const DECISION_PAGE = 100
const DECISIONS_PER_PROJECT = 1000

const scoped = (projectId: string, extra: Record<string, string> = {}) => new URLSearchParams({ project_id: projectId, ...extra }).toString()

export const rcaMappingsApi = {
  candidates(projectId: string, signal?: AbortSignal) {
    return request<RcaMappingCandidates>(`/analysis/rca-mapping-candidates?${scoped(projectId)}`, { signal })
  },
  // list reads every page: the controller serves at most 100 at a time. It
  // lists a deleted decision by its last revision, which decides nothing.
  async list(projectId: string, signal?: AbortSignal) {
    const decisions: RcaMappingDecision[] = []
    for (let offset = 0; offset < DECISIONS_PER_PROJECT; offset += DECISION_PAGE) {
      const page = await request<RcaMappingDecision[] | null>(`/analysis/rca-mappings?${scoped(projectId, { limit: String(DECISION_PAGE), offset: String(offset) })}`, { signal })
      decisions.push(...(page || []).filter(decision => !decision.deleted))
      if (!page || page.length < DECISION_PAGE) break
    }
    return decisions
  },
  create(projectId: string, name: string, definition: RcaMappingDefinition) {
    return request<RcaMappingDecision>(`/analysis/rca-mappings?${scoped(projectId)}`, { method: 'POST', body: JSON.stringify({ name, definition }) })
  },
  update(projectId: string, current: RcaMappingDecision, definition: RcaMappingDefinition) {
    return request<RcaMappingDecision>(`/analysis/rca-mappings/${encodeURIComponent(current.id)}?${scoped(projectId)}`, { method: 'PUT', body: JSON.stringify({ name: current.name, revision: current.revision, definition }) })
  },
  remove(projectId: string, current: RcaMappingDecision) {
    return request<RcaMappingDecision>(`/analysis/rca-mappings/${encodeURIComponent(current.id)}?${scoped(projectId, { revision: String(current.revision) })}`, { method: 'DELETE' })
  },
  // analyzeAgain asks the run the question its analysis answered, now with
  // the project's current decisions.
  analyzeAgain(run: RcaMappingCandidateRun) {
    return request<RcaAnalysisResponse>(`/tests/${encodeURIComponent(run.test_id)}/archive/root-cause/analyses`, {
      method: 'POST',
      body: JSON.stringify({ ...(run.baseline_test_id ? { baseline_test_id: run.baseline_test_id } : {}), ...(run.browser_symptoms ? { browser_symptoms: true } : {}), ...(run.enrich ? { enrich: true } : {}) }),
    })
  },
}
