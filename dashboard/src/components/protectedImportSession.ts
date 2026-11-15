import { type SecretBindingRequirement } from '../types/scriptImports'
import { formatDateTime } from '../utils/dateTime'
import { type ScriptDefinition } from '../types/scripts'

export interface ProtectedImportCandidate {
  import_session_id?: string
  import_session_ids?: string[]
  expires_at?: string
  import_draft_expires_at?: string
}

/**
 * The protected sessions an apply moved its edit to: import_session_id for a
 * single-script draft, or import_session_ids by script position ('' where a
 * script's candidate was not replaced).
 */
export interface ReplacedImportSessions {
  import_session_id?: string
  import_session_ids?: string[]
  expires_at?: string
}

export interface CredentialPreservingImportCandidate {
  import_draft_expires_at?: string
}

export function credentialPreservingImportDraftRequiresSave(
  candidate: CredentialPreservingImportCandidate | null | undefined,
  script: ScriptDefinition | null | undefined,
  requirements: readonly SecretBindingRequirement[] = [],
): boolean {
  if (candidate?.import_draft_expires_at?.trim()) return true
  if (requirements.some(requirement => requirement.destination_value_preserved === true)) return true
  const token = script?.metadata?.import?.preserved?.server_import_attestation_v1
  return typeof token === 'string' && token.trim().length > 0
}

export function activeProtectedImportSessionId(
  candidate: ProtectedImportCandidate | null | undefined,
  now = Date.now(),
): string | undefined {
  const id = candidate?.import_session_id?.trim()
  if (!id) return undefined
  const rawExpiry = candidate?.expires_at?.trim()
  if (!rawExpiry) return id
  const expiry = Date.parse(rawExpiry)
  if (!Number.isFinite(expiry)) return id
  return expiry > now ? id : undefined
}

/**
 * The protected session of the generated script at index: the
 * import_session_ids entry of a multi-script import (CloudTest), or the
 * single-script import_session_id for index 0. Undefined when that script has
 * none or the sessions expired.
 */
export function protectedImportSessionForScript(
  candidate: ProtectedImportCandidate | null | undefined,
  index: number,
  now = Date.now(),
): string | undefined {
  const ids = candidate?.import_session_ids
  if (!ids?.length) return index === 0 ? activeProtectedImportSessionId(candidate, now) : undefined
  const id = ids[index]?.trim()
  if (!id) return undefined
  return activeProtectedImportSessionId({ import_session_id: id, expires_at: candidate?.expires_at }, now)
}

/**
 * Applies the outcome of a review mutation to the protected sessions of the
 * scripts it touched. replaced maps a script index to the session that now
 * holds that script's edited candidate, or to '' when the edit could not be
 * carried to it (that script's session is dropped and its source not kept).
 * Other scripts keep their sessions; when none is left the candidate is
 * invalidated as a whole.
 */
export function withReplacedProtectedImportSessions<T extends ProtectedImportCandidate>(
  candidate: T,
  replaced: ReadonlyMap<number, string>,
  expiresAt?: string,
): T {
  const ids = candidate.import_session_ids?.length
    ? [...candidate.import_session_ids]
    : [candidate.import_session_id ?? '']
  let renewed = false
  for (const [index, id] of replaced) {
    if (index < 0 || index >= ids.length) continue
    ids[index] = id.trim()
    if (ids[index]) renewed = true
  }
  if (!ids.some(id => id.trim())) return invalidateProtectedImportCandidate(candidate)
  const next = { ...candidate }
  if (candidate.import_session_ids?.length) next.import_session_ids = ids
  if (ids[0]) next.import_session_id = ids[0]
  else delete next.import_session_id
  if (renewed && expiresAt) next.expires_at = expiresAt
  return next
}

export function invalidateProtectedImportCandidate<T extends ProtectedImportCandidate>(candidate: T): T {
  if (!candidate.import_session_id && !candidate.import_session_ids && !candidate.expires_at && !candidate.import_draft_expires_at) return candidate
  const next = { ...candidate }
  delete next.import_session_id
  delete next.import_session_ids
  delete next.expires_at
  delete next.import_draft_expires_at
  return next
}

/**
 * Protected commits replay parameterization against the immutable server-side
 * candidate. The browser preview, however, is edited cumulatively. Retain every
 * previously applied suggestion so those two representations stay equivalent
 * across multiple review passes.
 */
export function mergeProtectedParameterizationSelectionIds(
  existing: readonly string[],
  added: readonly string[],
): string[] {
  return Array.from(new Set(
    [...existing, ...added]
      .map(id => id.trim())
      .filter(Boolean),
  )).sort()
}

/**
 * One sentence for every importer's review window: the wall-clock time with its
 * zone, and how long is left.
 */
export function importReviewExpiresText(expiry: number, now = Date.now()): string {
  const minutes = Math.max(1, Math.round((expiry - now) / 60_000))
  const left = minutes >= 120 ? `in ${Math.round(minutes / 60)} h` : `in ${minutes} min`
  return `This import review expires at ${formatDateTime(expiry)} (${left}).`
}

export function protectedImportExpiryLabel(raw: string | undefined, now = Date.now()): string {
  if (!raw?.trim()) return ''
  const expiry = Date.parse(raw)
  if (!Number.isFinite(expiry)) return ''
  if (expiry <= now) return 'The protected server candidate has expired.'
  return importReviewExpiresText(expiry, now)
}

export interface ImportDraftExpiryStatus {
  expired: boolean
  label: string
}

export function earliestImportDraftExpiry(values: readonly (string | null)[] | undefined): string | undefined {
	return values
		?.filter((value): value is string => !!value && Number.isFinite(Date.parse(value)))
		.sort((left, right) => Date.parse(left) - Date.parse(right))[0]
}

/**
 * The review's draft expiry after a mutation of one script renewed that script's draft: the
 * returned expiry for a single-script review, else the earlier of the review's and the returned
 * one, since the other scripts' drafts were not renewed.
 */
export function renewedImportDraftExpiry(current: string | undefined, returned: string | undefined, scriptCount: number): string | undefined {
  if (scriptCount <= 1) return returned || undefined
  return earliestImportDraftExpiry([current ?? null, returned ?? null])
}

export function importDraftExpiryStatus(
  raw: string | undefined,
  now = Date.now(),
): ImportDraftExpiryStatus | null {
  if (!raw?.trim()) return null
  const expiry = Date.parse(raw)
  if (!Number.isFinite(expiry)) return null
  if (expiry <= now) {
    return {
      expired: true,
      label: 'This credential-preserving import draft has expired. Re-run the import before saving or editing it.',
    }
  }
  return {
    expired: false,
    label: importReviewExpiresText(expiry, now),
  }
}
