import { describe, expect, it } from 'vitest'

import { ApiError } from '../../hooks/apiClient'
import { expectedVerdictRevision, isVerdictConflict, isVerdictConflictCommentarySaved, ZERO_VERDICT_REVISION } from './verdictRevision'

// The server's texts (pkg/api/handlers_report_annotations.go).
const STALE = 'the analyst verdict was changed from another report audience since it was loaded; reload the latest revision before saving'
const SAVED_ANYWAY = 'report commentary was saved, but the analyst verdict changed from another report audience at the same time; reload and set the verdict again'
const COMMENTARY = 'report commentary changed since it was loaded; reload the latest revision before saving'

const apiError = (status: number, message: string, code?: string) => new ApiError(message, status, code ? { error: message, code } : { error: message })

describe('verdictRevision', () => {
  it('expects the zero revision when no verdict was loaded', () => {
    expect(expectedVerdictRevision(undefined)).toBe(ZERO_VERDICT_REVISION)
    expect(expectedVerdictRevision(null)).toBe(ZERO_VERDICT_REVISION)
    expect(expectedVerdictRevision('2026-12-01T00:00:00Z')).toBe('2026-12-01T00:00:00Z')
  })

  it('tells either verdict refusal by its code', () => {
    expect(isVerdictConflict(apiError(409, STALE, 'verdict_conflict'))).toBe(true)
    expect(isVerdictConflictCommentarySaved(apiError(409, STALE, 'verdict_conflict'))).toBe(false)
    expect(isVerdictConflict(apiError(409, SAVED_ANYWAY, 'verdict_conflict_commentary_saved'))).toBe(true)
    expect(isVerdictConflictCommentarySaved(apiError(409, SAVED_ANYWAY, 'verdict_conflict_commentary_saved'))).toBe(true)
    // The code decides over the message.
    expect(isVerdictConflict(apiError(409, 'reworded', 'verdict_conflict'))).toBe(true)
    expect(isVerdictConflict(apiError(409, STALE, 'data_pool_changed'))).toBe(false)
  })

  it('falls back to the message for a server without the codes', () => {
    expect(isVerdictConflict(apiError(409, STALE))).toBe(true)
    expect(isVerdictConflictCommentarySaved(apiError(409, STALE))).toBe(false)
    expect(isVerdictConflict(apiError(409, SAVED_ANYWAY))).toBe(true)
    expect(isVerdictConflictCommentarySaved(apiError(409, SAVED_ANYWAY))).toBe(true)
  })

  it('is not the commentary revision conflict, nor any other status', () => {
    expect(isVerdictConflict(apiError(409, COMMENTARY))).toBe(false)
    expect(isVerdictConflictCommentarySaved(apiError(409, COMMENTARY))).toBe(false)
    expect(isVerdictConflict(apiError(400, STALE, 'verdict_conflict'))).toBe(false)
    expect(isVerdictConflictCommentarySaved(apiError(500, SAVED_ANYWAY))).toBe(false)
    expect(isVerdictConflict(new Error(STALE))).toBe(false)
    expect(isVerdictConflict(null)).toBe(false)
  })
})
