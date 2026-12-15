import type { TestSummary } from '../types'
import type { ObjectActivityEvent, ObjectActivitySummary } from '../types/objectActivity'
import { formatDateOnly, formatDateTime } from '../utils/dateTime'

export interface ActorAttribution {
  subject?: string
  displayName?: string
  at?: string
  actorType?: string
  initiatedBy?: string
}

function clean(value?: string | null): string | undefined {
  const trimmed = value?.trim()
  return trimmed || undefined
}

/** Extracts normalized actor attribution from a single object activity audit event. */
export function actorFromEvent(event?: ObjectActivityEvent | null): ActorAttribution | null {
  if (!event) return null
  const subject = clean(event.actor_subject)
  const displayName = clean(event.actor_display_name)
  const at = clean(event.created_at)
  const actorType = clean(event.actor_type)
  const initiatedBy = clean(event.initiated_by)
  if (!subject && !displayName && !at && !actorType && !initiatedBy) return null
  return { subject, displayName, at, actorType, initiatedBy }
}

/** Builds normalized actor attribution from direct subject/display-name/timestamp fields. */
export function actorFromFields(subject?: string | null, displayName?: string | null, at?: string | null): ActorAttribution | null {
  const cleanSubject = clean(subject)
  const cleanDisplayName = clean(displayName)
  const cleanAt = clean(at)
  if (!cleanSubject && !cleanDisplayName && !cleanAt) return null
  return { subject: cleanSubject, displayName: cleanDisplayName, at: cleanAt }
}

/** Resolves object creator attribution by merging explicit creator fields with audit activity. */
export function resolveCreatorAttribution(
  activity?: ObjectActivitySummary | null,
  fallback?: { subject?: string | null; displayName?: string | null; createdAt?: string | null },
): ActorAttribution | null {
  const creator = actorFromEvent(activity?.creator)
  const subject = clean(fallback?.subject) || creator?.subject
  const displayName = clean(fallback?.displayName) || creator?.displayName
  const at = clean(fallback?.createdAt) || creator?.at
  const actorType = creator?.actorType
  const initiatedBy = creator?.initiatedBy
  if (!subject && !displayName && !at && !actorType && !initiatedBy) return null
  return { subject, displayName, at, actorType, initiatedBy }
}

const EXECUTION_ONLY_ACTIONS = new Set(['start', 'stop', 'abort', 'pause', 'resume'])

/** Resolves last-modifier attribution from audit activity and optional updated-at fallback. */
export function resolveLastEditorAttribution(
  activity?: ObjectActivitySummary | null,
  fallbackUpdatedAt?: string | null,
): ActorAttribution | null {
  const event = activity?.last_modifier
  const modifier = event && !EXECUTION_ONLY_ACTIONS.has(event.action) ? actorFromEvent(event) : null
  const fallbackAt = clean(fallbackUpdatedAt)
  if (modifier) {
    return modifier.at || !fallbackAt ? modifier : { ...modifier, at: fallbackAt }
  }
  return fallbackAt ? { at: fallbackAt } : null
}

/** Resolves the actor who explicitly started a test run. */
export function resolveStartedByAttribution(test?: TestSummary | null): ActorAttribution | null {
  if (!test) return null
  return actorFromFields(
    test.started_by_subject,
    test.started_by_display_name,
    test.start_time || test.started_at,
  )
}

/** Resolves who ran a test run, preferring starter fields and falling back to creator attribution. */
export function resolveRunByAttribution(test?: TestSummary | null): ActorAttribution | null {
  if (!test) return null
  const starter = actorFromFields(test.started_by_subject, test.started_by_display_name)
  const creator = resolveCreatorAttribution(test.activity, {
    subject: test.created_by_subject,
    displayName: test.created_by_display_name,
    createdAt: test.created_at,
  })
  const subject = starter?.subject || creator?.subject
  const displayName = starter?.displayName || creator?.displayName
  const at = clean(test.start_time) || clean(test.started_at) || clean(test.created_at) || creator?.at
  if (!subject && !displayName && !at) return null
  return {
    subject,
    displayName,
    at,
    actorType: starter ? undefined : creator?.actorType,
    initiatedBy: starter ? undefined : creator?.initiatedBy,
  }
}

/** Resolves the actor who stopped a test run, when recorded. */
export function resolveStoppedByAttribution(test?: TestSummary | null): ActorAttribution | null {
  if (!test) return null
  return actorFromFields(test.stopped_by_subject, test.stopped_by_display_name, test.ended_at)
}

/** Table cell label: displays User ID first, falling back to display name or an empty marker. */
export function formatTableActorId(actor?: ActorAttribution | null, emptyFallback = '—'): string {
  return clean(actor?.subject) || clean(actor?.displayName) || emptyFallback
}

/** Normalized sort key matching the table's User ID display. */
export function formatActorSortValue(actor?: ActorAttribution | null): string {
  return (clean(actor?.subject) || clean(actor?.displayName) || '').toLowerCase()
}

/** Companion rail text combining full display name and User ID without duplicating identical values. */
export function formatRailActorText(actor?: ActorAttribution | null, emptyFallback = 'Not recorded'): string {
  const subject = clean(actor?.subject)
  const displayName = clean(actor?.displayName)
  if (displayName && subject && displayName !== subject) return `${displayName} (${subject})`
  return displayName || subject || emptyFallback
}

/** Tooltip text pairing full display name, User ID, and initiating principal when available. */
export function formatActorTooltip(actor?: ActorAttribution | null): string | undefined {
  const subject = clean(actor?.subject)
  const displayName = clean(actor?.displayName)
  const initiatedBy = clean(actor?.initiatedBy)
  const identity = displayName && subject && displayName !== subject
    ? `${displayName} (${subject})`
    : displayName || subject
  if (!identity && !initiatedBy) return undefined
  return [identity, initiatedBy ? `Initiated by ${initiatedBy}` : undefined].filter(Boolean).join(' · ')
}

/** Non-empty searchable attribution tokens (subject ID, display name, initiating principal). */
export function actorSearchTerms(actor?: ActorAttribution | null): string[] {
  return [clean(actor?.subject), clean(actor?.displayName), clean(actor?.initiatedBy)].filter(Boolean) as string[]
}

function parseValidLibraryDate(value?: string | null): Date | null {
  const trimmed = clean(value)
  if (!trimmed) return null
  const date = new Date(trimmed)
  if (Number.isNaN(date.getTime()) || date.getUTCFullYear() <= 1) return null
  return date
}

/**
 * Resolve the effective creation timestamp from a library record, falling back
 * to the creator activity event timestamp when the record timestamp is absent
 * or a Go zero-time value.
 */
export function resolveLibraryCreatedAt(
  createdAt?: string | null,
  activity?: ObjectActivitySummary | null,
): string | undefined {
  const primary = clean(createdAt)
  if (parseValidLibraryDate(primary)) return primary
  const creatorAt = clean(activity?.creator?.created_at)
  if (parseValidLibraryDate(creatorAt)) return creatorAt
  return undefined
}

/** Epoch milliseconds for sorting library records by creation date (0 when missing or invalid). */
export function getLibraryCreatedTimestamp(
  createdAt?: string | null,
  activity?: ObjectActivitySummary | null,
): number {
  const date = parseValidLibraryDate(resolveLibraryCreatedAt(createdAt, activity))
  return date ? date.getTime() : 0
}

/** Library table creation date label: formats valid timestamps concisely and renders `'—'` when missing or invalid. */
export function formatLibraryCreatedDate(
  createdAt?: string | null,
  activity?: ObjectActivitySummary | null,
): string {
  const date = parseValidLibraryDate(resolveLibraryCreatedAt(createdAt, activity))
  if (!date) return '—'
  return formatDateOnly(date)
}

/** Full local timestamp tooltip (with timezone abbreviation) for library creation date cells. */
export function formatLibraryCreatedDateTooltip(
  createdAt?: string | null,
  activity?: ObjectActivitySummary | null,
): string | undefined {
  const date = parseValidLibraryDate(resolveLibraryCreatedAt(createdAt, activity))
  if (!date) return undefined
  return formatDateTime(date)
}
