import type { ActivityResourceType, ObjectActivityEvent } from '../types/objectActivity'
import type { SortDirection, SortState } from './accessTypes'

const ACTION_LABELS: Record<string, string> = {
  create: 'Created', modify: 'Modified', delete: 'Deleted', move: 'Moved', archive: 'Archived', restore: 'Restored',
  start: 'Started', stop: 'Stopped', abort: 'Aborted', pause: 'Paused', resume: 'Resumed', prune: 'Result artifacts deleted',
}
export const ACTIVITY_ACTIONS = Object.keys(ACTION_LABELS)

export type ActivitySortField = 'created_at' | 'object' | 'type' | 'action' | 'actor' | 'status' | 'changes'

export const ACTIVITY_SORT_DEFAULTS: Record<ActivitySortField, SortDirection> = {
  created_at: 'desc',
  object: 'asc',
  type: 'asc',
  action: 'asc',
  actor: 'asc',
  status: 'asc',
  changes: 'asc',
}

const RESOURCE_TYPE_LABELS: Record<string, string> = {
  script: 'Script',
  scenario: 'Scenario',
  test: 'Run',
  external_result_import: 'Imported result',
}

const textCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

/** Operator wording for an activity action; unknown actions keep their recorded name. */
export function activityActionLabel(action: string): string {
  return ACTION_LABELS[action] || action.replace(/_/g, ' ')
}

/** Human-readable asset kind badge text for an activity event. */
export function activityResourceTypeLabel(type: ActivityResourceType | string): string {
  return RESOURCE_TYPE_LABELS[type] || type.replace(/_/g, ' ')
}

/** Preferred operator attribution name with subject fallback. */
export function activityActorLabel(event: ObjectActivityEvent): string {
  return event.actor_display_name || event.actor_subject || 'Unknown'
}

/** Table cell attribution displaying User ID first with display-name fallback. */
export function activityActorIdLabel(event: ObjectActivityEvent): string {
  return event.actor_subject?.trim() || event.actor_display_name?.trim() || 'Unknown'
}

/** Retained object title, annotating deleted entries while keeping their name inspectable. */
export function activityObjectDisplayName(event: ObjectActivityEvent): string {
  const base = event.resource_name || event.resource_id
  return event.deleted ? `${base} (deleted)` : base
}

/** Hash link to the underlying workspace resource for non-deleted objects. */
export function activityObjectHref(event: ObjectActivityEvent): string {
  const scope = `projectId=${encodeURIComponent(event.project_id)}`
  if (event.resource_type === 'script') {
    return `#/scripts?mode=edit&scriptId=${encodeURIComponent(event.resource_id)}&${scope}`
  }
  if (event.resource_type === 'test') {
    return `#/test/${encodeURIComponent(event.resource_id)}?${scope}`
  }
  if (event.resource_type === 'scenario') {
    return `#/tests?view=builder&scenarioId=${encodeURIComponent(event.resource_id)}&${scope}`
  }
  return `#/results?${scope}`
}

/** Visual badge tone for recorded activity outcome strings. */
export function activityStatusTone(status: string): 'healthy' | 'warning' | 'danger' | '' {
  const normalized = status.trim().toLowerCase()
  if (normalized === 'success' || normalized === 'ok' || normalized === 'complete') return 'healthy'
  if (normalized === 'failed' || normalized === 'error' || normalized === 'denied') return 'danger'
  if (normalized === 'warning' || normalized === 'partial') return 'warning'
  return ''
}

/** Single-line summary of changed fields for dense table rows. */
export function activityChangesSummary(changedFields?: string[]): string {
  if (!changedFields || changedFields.length === 0) return '—'
  if (changedFields.length === 1) return changedFields[0]
  return `${changedFields[0]} +${changedFields.length - 1}`
}

export type ActivityFilter = { search: string; actor: string; kind: string; action: string; after: string; before: string }
export const emptyActivityFilter: ActivityFilter = { search: '', actor: '', kind: '', action: '', after: '', before: '' }
const URL_KEYS: Record<keyof ActivityFilter, string> = { search: 'q', actor: 'actor', kind: 'type', action: 'action', after: 'after', before: 'before' }

/** Counts active secondary filters tucked behind the collapsible Filters panel. */
export function countSecondaryActivityFilters(filter: ActivityFilter): number {
  let count = 0
  if (filter.actor) count += 1
  if (filter.kind) count += 1
  if (filter.action) count += 1
  if (filter.after) count += 1
  if (filter.before) count += 1
  return count
}

/** Reports whether any search or secondary activity filter is currently populated. */
export function hasAnyActivityFilter(filter: ActivityFilter): boolean {
  return Boolean(filter.search || filter.actor || filter.kind || filter.action || filter.after || filter.before)
}

function eventTimestamp(event: ObjectActivityEvent): number {
  const parsed = Date.parse(event.created_at)
  return Number.isFinite(parsed) ? parsed : 0
}

/** Sorts a page of activity events by the selected column while preserving deterministic tie-breakers. */
export function sortActivityEvents(events: ObjectActivityEvent[], sort: SortState<ActivitySortField>): ObjectActivityEvent[] {
  const factor = sort.direction === 'asc' ? 1 : -1
  return [...events].sort((left, right) => {
    let delta = 0
    switch (sort.field) {
      case 'created_at':
        delta = eventTimestamp(left) - eventTimestamp(right)
        break
      case 'object':
        delta = textCollator.compare(activityObjectDisplayName(left), activityObjectDisplayName(right))
        break
      case 'type':
        delta = textCollator.compare(activityResourceTypeLabel(left.resource_type), activityResourceTypeLabel(right.resource_type))
        break
      case 'action':
        delta = textCollator.compare(activityActionLabel(left.action), activityActionLabel(right.action))
        break
      case 'actor':
        delta = textCollator.compare(activityActorIdLabel(left), activityActorIdLabel(right))
        break
      case 'status':
        delta = textCollator.compare(left.status || '', right.status || '')
        break
      case 'changes': {
        const leftChanges = left.changed_fields?.join(', ') || ''
        const rightChanges = right.changed_fields?.join(', ') || ''
        if (!leftChanges && !rightChanges) delta = 0
        else if (!leftChanges) delta = 1
        else if (!rightChanges) delta = -1
        else delta = textCollator.compare(leftChanges, rightChanges) || ((left.changed_fields?.length || 0) - (right.changed_fields?.length || 0))
        if (delta !== 0) return factor * delta
        break
      }
    }
    if (delta !== 0) return factor * delta
    const timeTie = eventTimestamp(right) - eventTimestamp(left)
    if (timeTie !== 0) return timeTie
    return textCollator.compare(left.id, right.id)
  })
}

// Filters and page live in the #/activity query (the app view's
// activityQuery) so a reload or shared link returns to the same events.
export function parseActivityQuery(query = ''): { filter: ActivityFilter; page: number } {
  const params = new URLSearchParams(query)
  const filter = { ...emptyActivityFilter }
  for (const field of Object.keys(URL_KEYS) as (keyof ActivityFilter)[]) filter[field] = params.get(URL_KEYS[field]) || ''
  const page = Number.parseInt(params.get('page') || '1', 10)
  return { filter, page: Number.isFinite(page) && page > 1 ? page - 1 : 0 }
}

export function activityQueryString(filter: ActivityFilter, page: number): string {
  const params = new URLSearchParams()
  for (const field of Object.keys(URL_KEYS) as (keyof ActivityFilter)[]) if (filter[field]) params.set(URL_KEYS[field], filter[field])
  if (page > 0) params.set('page', String(page + 1))
  return params.toString()
}
