import { ApiError, apiFetch, request } from '../apiClient'
import type { ReportDraft } from '../../components/runReport/blocks/draftStore'
import type { ReportDefinition, ReportDefinitionsResponse, ReportTemplate } from '../../components/runReport/blocks/types'

/**
 * The report template and draft routes (export track EX4): a project's saved
 * templates beside the built-in definitions, and a run's shared working
 * draft. Plain functions, so the Run Results page chunk can persist the draft
 * without the builder.
 */

/** The built-in definitions and the project's templates. */
export function listReportDefinitions(projectId: string, signal?: AbortSignal): Promise<ReportDefinitionsResponse> {
  return request<ReportDefinitionsResponse>(`/reports/definitions?project_id=${encodeURIComponent(projectId)}`, { signal })
}

/** Saves a new project template (the server assigns its id). */
export function createReportTemplate(projectId: string, definition: ReportDefinition): Promise<ReportTemplate> {
  return request<ReportTemplate>(`/reports/definitions?project_id=${encodeURIComponent(projectId)}`, {
    method: 'POST',
    body: JSON.stringify({ ...definition, id: '' }),
  })
}

/** Replaces a project template at the revision the editor loaded (409 when it moved on). */
export function updateReportTemplate(projectId: string, id: string, definition: ReportDefinition, expectedRevision: number): Promise<ReportTemplate> {
  return request<ReportTemplate>(`/reports/definitions/${encodeURIComponent(id)}?project_id=${encodeURIComponent(projectId)}`, {
    method: 'PUT',
    body: JSON.stringify({ definition: { ...definition, id }, expected_revision: expectedRevision }),
  })
}

/** Deletes a project template at the revision the editor loaded (409 when it moved on, 404 when it is gone). */
export function deleteReportTemplate(projectId: string, id: string, revision: number): Promise<{ deleted: string }> {
  return request<{ deleted: string }>(`/reports/definitions/${encodeURIComponent(id)}?project_id=${encodeURIComponent(projectId)}&revision=${revision}`, { method: 'DELETE' })
}

/** Whether a request failed because what it names no longer exists (404). */
export function isNotFound(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404
}

/** A run's draft as stored: no definition at revision 0 while it has none. */
export interface StoredReportDraft {
  definition: ReportDraft | null
  revision: number
  updated_at?: string
  updated_by?: string
}

export function getReportDraft(testId: string, signal?: AbortSignal): Promise<StoredReportDraft> {
  return request<StoredReportDraft>(`/tests/${encodeURIComponent(testId)}/report/draft`, { signal })
}

/** A refused draft save; retryAfterMs is the server's Retry-After, when it sent one. */
export class DraftSaveError extends ApiError {
  retryAfterMs?: number
}

/**
 * Replaces the run's draft at the expected revision (0 when it has none). It
 * reads the response itself, so a refusal carries the server's Retry-After.
 */
export async function saveReportDraft(testId: string, definition: ReportDraft, expectedRevision: number): Promise<StoredReportDraft> {
  const response = await apiFetch(`/tests/${encodeURIComponent(testId)}/report/draft`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    body: JSON.stringify({ definition, expected_revision: expectedRevision }),
  })
  if (response.ok) return await response.json() as StoredReportDraft
  const payload = await response.json().catch(() => undefined) as { error?: string } | undefined
  const error = new DraftSaveError(payload?.error || response.statusText || `The draft could not be saved (HTTP ${response.status}).`, response.status, payload)
  const retryAfter = Number(response.headers.get('Retry-After'))
  if (Number.isFinite(retryAfter) && retryAfter > 0) error.retryAfterMs = retryAfter * 1000
  throw error
}

/**
 * Whether a failed draft save is worth trying again: no answer (offline, a
 * timeout), a server failure (5xx) or a rate limit (429). Any other refusal
 * (400, 403, 404, 413) would fail the same way again.
 */
export function isRetryableSaveError(error: unknown): boolean {
  if (!(error instanceof ApiError)) return true
  return error.status >= 500 || error.status === 429
}

/** The server's Retry-After on a refused save, in milliseconds. */
export function retryAfterMs(error: unknown): number | undefined {
  if (!(error instanceof ApiError)) return undefined
  const value = (error as { retryAfterMs?: unknown }).retryAfterMs
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : undefined
}

/** Whether a request failed because what it changes moved on since it was loaded (409). */
export function isRevisionConflict(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409
}
