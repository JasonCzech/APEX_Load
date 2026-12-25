import { request } from '../apiClient'
import type { JsonSuccessResponseBody } from '../../types/generated/openapi'
import type { MetricSLAStatusResponse } from '../../types/metricSla'

type GeneratedProjectMetricSlas = JsonSuccessResponseBody<'handleProjectMetricSLAs', '200'>

export interface MetricSlaCatalogEntry { metric: string; unit: string; display_name: string }
/** What a metric SLA can name. (The generated contract leaves a pack's metric entries untyped.) */
export interface MetricSlaCatalog {
  route_latency: MetricSlaCatalogEntry[]
  /** Device observer metrics (family `device`), one series per device label. Absent from an older controller. */
  device?: MetricSlaCatalogEntry[]
  packs: Array<{ pack: string; dynamic: boolean; metrics: MetricSlaCatalogEntry[] }>
}
/** Deployment-wide defaults, what a metric SLA can name, and the project's monitor sources. */
export type ProjectMetricSlas = Omit<GeneratedProjectMetricSlas, 'catalog'> & { catalog: MetricSlaCatalog }
/** The SLAs a scenario's next run would freeze, with where each applies. */
export type ScenarioMetricSlas = JsonSuccessResponseBody<'handleScenarioMetricSLAs', '200'>
export type MetricSlaSourceSummary = ProjectMetricSlas['sources'][number]

export function fetchProjectMetricSlas(projectId: string, signal?: AbortSignal): Promise<ProjectMetricSlas> {
  return request<ProjectMetricSlas>(`/projects/${encodeURIComponent(projectId)}/metric-slas`, { signal })
}

export function fetchScenarioMetricSlas(scenarioId: string, signal?: AbortSignal): Promise<ScenarioMetricSlas> {
  return request<ScenarioMetricSlas>(`/scenarios/${encodeURIComponent(scenarioId)}/metric-slas`, { signal })
}

/** A run's metric SLA set and, while it runs or once it has ended, its results. */
export function fetchMetricSlaStatus(testId: string, signal?: AbortSignal): Promise<MetricSLAStatusResponse> {
  return request<MetricSLAStatusResponse>(`/tests/${encodeURIComponent(testId)}/sla-status`, { signal })
}
