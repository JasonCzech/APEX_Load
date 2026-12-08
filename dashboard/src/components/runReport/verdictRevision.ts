import type { ReportAnnotations } from '../../types'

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

type VerdictFields = Pick<ReportAnnotations, 'verdict_override' | 'verdict_explanation' | 'verdict_profile' | 'verdict_updated_at' | 'verdict_updated_by'>

/**
 * The annotations shown, with the verdict a verdict-only save returned. Only
 * the verdict is taken: that response's commentary is as stored, without the
 * generated text a read seeds into empty fields, and the commentary revision
 * shown stays the one its text was loaded at.
 */
export function withSavedVerdict<T extends VerdictFields>(shown: T, saved: VerdictFields): T {
  return {
    ...shown,
    verdict_override: saved.verdict_override,
    verdict_explanation: saved.verdict_explanation,
    verdict_profile: saved.verdict_profile,
    verdict_updated_at: saved.verdict_updated_at,
    verdict_updated_by: saved.verdict_updated_by,
  }
}

/** The code of a save refused, with nothing saved, because the verdict changed since it was loaded. */
export const VERDICT_CONFLICT_CODE = 'verdict_conflict'
/** The code of a save whose commentary was saved but whose verdict was not: it changed at the same time. */
export const VERDICT_CONFLICT_COMMENTARY_SAVED_CODE = 'verdict_conflict_commentary_saved'

function conflictFields(error: unknown): { code?: unknown; message?: unknown } | null {
  if (!error || typeof error !== 'object') return null
  const { status, code, message } = error as { status?: unknown; code?: unknown; message?: unknown }
  return status === 409 ? { code, message } : null
}

/**
 * A 409 refusing the verdict (another audience or tab changed it), not the
 * commentary revision: either code of pkg/api/handlers_report_annotations.go.
 * A server older than the codes is told apart by message: either verdict
 * refusal names "the analyst verdict".
 */
export function isVerdictConflict(error: unknown): boolean {
  const fields = conflictFields(error)
  if (!fields) return false
  if (fields.code === VERDICT_CONFLICT_CODE || fields.code === VERDICT_CONFLICT_COMMENTARY_SAVED_CODE) return true
  return typeof fields.code !== 'string' && typeof fields.message === 'string' && /analyst verdict/i.test(fields.message)
}

/**
 * The verdict conflict whose commentary was saved anyway: only the verdict
 * needs reloading. Older servers say so only in the message.
 */
export function isVerdictConflictCommentarySaved(error: unknown): boolean {
  const fields = conflictFields(error)
  if (!fields) return false
  if (typeof fields.code === 'string') return fields.code === VERDICT_CONFLICT_COMMENTARY_SAVED_CODE
  return typeof fields.message === 'string' && /analyst verdict/i.test(fields.message) && /commentary was saved/i.test(fields.message)
}
