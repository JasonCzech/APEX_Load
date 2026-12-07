import { apiFetch, request } from '../../../hooks/apiClient'
import { downloadFilenameFromDisposition } from '../../../utils/fileUtils'
import type { ComposeRequest, ReportDefinitionsResponse } from '../blocks/types'

export type ComposeFormat = 'html' | 'pdf' | 'docx'

/** The compose route refused because another compose is in flight (429). */
export class ComposeBusyError extends Error {
  retryAfterSeconds: number
  constructor(message: string, retryAfterSeconds: number) {
    super(message)
    this.name = 'ComposeBusyError'
    this.retryAfterSeconds = retryAfterSeconds
  }
}

/** The built-in definitions (and, from EX4, the project's templates). */
export function listReportDefinitions(projectId: string, signal?: AbortSignal): Promise<ReportDefinitionsResponse> {
  return request<ReportDefinitionsResponse>(`/reports/definitions?project_id=${encodeURIComponent(projectId)}`, { signal })
}

/**
 * Composes a report: the HTML preview, or the PDF or Word file, from one
 * request shape (EX2.4), so the file is the preview.
 */
export async function composeReport(testId: string, format: ComposeFormat, body: ComposeRequest, options: { comparisonId?: string; signal?: AbortSignal } = {}): Promise<{ blob: Blob; filename: string }> {
  const query = new URLSearchParams({ format })
  if (options.comparisonId) query.set('comparison_id', options.comparisonId)
  const response = await apiFetch(`/tests/${encodeURIComponent(testId)}/report/compose?${query.toString()}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: format === 'html' ? 'text/html' : '*/*' },
    body: JSON.stringify(body),
    signal: options.signal,
  })
  if (response.ok) {
    // The server names the file ("apexload-archive-report-<run>-<profile>.pdf").
    const filename = downloadFilenameFromDisposition(response.headers.get('Content-Disposition'), `apexload-report-${testId}.${format}`)
    return { blob: await response.blob(), filename }
  }
  const payload = await response.json().catch(() => undefined) as { error?: string } | undefined
  const message = payload?.error || response.statusText || `The report could not be composed (HTTP ${response.status}).`
  if (response.status === 429) {
    const retry = Number(response.headers.get('Retry-After'))
    const seconds = Number.isFinite(retry) && retry > 0 ? retry : 5
    throw new ComposeBusyError(`Another report is being composed for you right now. Try again in about ${seconds} seconds. (${message})`, seconds)
  }
  if (response.status === 413) throw new Error(`The report is too large to compose: ${message}. Hide or remove some blocks and try again.`)
  throw new Error(message)
}
