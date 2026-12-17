import { apiFetch } from '../../../hooks/apiClient'
import { downloadFilenameFromDisposition } from '../../../utils/fileUtils'
import type { ComposeRequest } from '../blocks/types'

/** The compose route's formats (`format=` on POST …/report/compose). */
export type ComposeFormat = 'html' | 'light_html' | 'pdf' | 'docx' | 'pptx'

/** The compose route refused because another compose is in flight (429). */
export class ComposeBusyError extends Error {
  retryAfterSeconds: number
  constructor(message: string, retryAfterSeconds: number) {
    super(message)
    this.name = 'ComposeBusyError'
    this.retryAfterSeconds = retryAfterSeconds
  }
}

/**
 * Composes a report: the HTML preview, interactive Light HTML dashboard, or the
 * PDF, Word or PowerPoint file, from one request shape (EX2.4), so the file is
 * the preview.
 */
export async function composeReport(
  testId: string,
  format: ComposeFormat,
  body: ComposeRequest,
  options: {
    preview?: boolean
    comparisonId?: string
    from?: string
    to?: string
    vusersMin?: number
    vusersMax?: number
    vuserGroups?: readonly string[]
    signal?: AbortSignal
  } = {},
): Promise<{ blob: Blob; filename: string }> {
  const query = new URLSearchParams({ format })
  if (options.preview) query.set('preview', '1')
  if (options.comparisonId) query.set('comparison_id', options.comparisonId)
  if (options.from) query.set('from', options.from)
  if (options.to) query.set('to', options.to)
  if (options.vusersMin !== undefined) query.set('vusers_min', String(options.vusersMin))
  if (options.vusersMax !== undefined) query.set('vusers_max', String(options.vusersMax))
  if (options.vuserGroups?.length) {
    for (const group of options.vuserGroups) {
      if (group) query.append('vuser_group', group)
    }
  }
  const ext = format === 'light_html' ? 'html' : format
  const response = await apiFetch(`/tests/${encodeURIComponent(testId)}/report/compose?${query.toString()}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: format === 'html' || format === 'light_html' ? 'text/html' : '*/*' },
    body: JSON.stringify(body),
    signal: options.signal,
  })
  if (response.ok) {
    // The server names the file ("apexload-archive-report-<run>-<profile>.pdf").
    const filename = downloadFilenameFromDisposition(response.headers.get('Content-Disposition'), `apexload-report-${testId}.${ext}`)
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
