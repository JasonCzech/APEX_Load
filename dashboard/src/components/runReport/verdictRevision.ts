/**
 * The verdict revision a save expects when no verdict was ever saved: the
 * zero time. The server skips its verdict check only when the request names
 * no revision, so a save started before any verdict existed sends this, and
 * a verdict saved since conflicts instead of being overwritten.
 */
export const ZERO_VERDICT_REVISION = '0001-01-01T00:00:00Z'

/**
 * The revision a save expects for a verdict loaded at `loaded` (its
 * verdict_updated_at); the zero revision when none was loaded.
 */
export function expectedVerdictRevision(loaded: string | null | undefined): string {
  return loaded || ZERO_VERDICT_REVISION
}

/**
 * A 409 refusing the verdict (another audience or tab changed it), not the
 * commentary revision. The route tells them apart only by message today
 * (pkg/api/handlers_report_annotations.go); either verdict refusal names
 * "the analyst verdict".
 */
export function isVerdictConflict(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false
  const { status, message } = error as { status?: unknown; message?: unknown }
  return status === 409 && typeof message === 'string' && /analyst verdict/i.test(message)
}
