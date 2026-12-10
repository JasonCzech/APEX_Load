import { useCallback, useEffect, useRef, useState, type Ref, type UIEventHandler } from 'react'
import { request } from '../hooks/apiClient'
import type { ActivityResourceType, ObjectActivityEvent, ObjectActivityResponse, ObjectActivitySummary } from '../types/objectActivity'
import { getErrorMessage } from '../utils/errorUtils'
import './ObjectActivity.css'
import Notice from './ux/Notice'
import { useInfiniteScrollTrigger } from './ux/useInfiniteScrollTrigger'
import { activityActionLabel } from './objectActivityModel'
import { formatDateTime } from '../utils/dateTime'

export function ActivityAttribution({ activity }: { activity?: ObjectActivitySummary }) {
  const actor = (event?: ObjectActivityEvent) => event?.actor_display_name || event?.actor_subject || 'Unknown'
  return <span className="object-activity-attribution">Created by {actor(activity?.creator)} · Last modified by {actor(activity?.last_modifier)}{activity?.last_archive && <> · {activity.last_archive.action === 'restore' ? 'Restored' : 'Archived'} by {actor(activity.last_archive)}</>}</span>
}

export function ActivityTable({ events, scrollRef, onScroll }: { events: ObjectActivityEvent[]; scrollRef?: Ref<HTMLDivElement>; onScroll?: UIEventHandler<HTMLDivElement> }) {
  return <div ref={scrollRef} onScroll={onScroll} className="object-activity-table"><table data-table-pagination="off"><caption className="sr-only">Object activity history</caption><thead><tr>{['Time', 'Actor', 'Action', 'Object', 'Outcome', 'Changes'].map(value => <th key={value} scope="col">{value}</th>)}</tr></thead><tbody>{events.map(event => {
    const scope = `projectId=${encodeURIComponent(event.project_id)}`
    const link = event.resource_type === 'script' ? `#/scripts?mode=edit&scriptId=${encodeURIComponent(event.resource_id)}&${scope}` : event.resource_type === 'test' ? `#/test/${encodeURIComponent(event.resource_id)}?${scope}` : event.resource_type === 'scenario' ? `#/tests?view=builder&scenarioId=${encodeURIComponent(event.resource_id)}&${scope}` : `#/results?${scope}`
    return <tr key={event.id}><td><time dateTime={event.created_at}>{formatDateTime(event.created_at, { seconds: true })}</time></td><td>{event.actor_display_name || event.actor_subject || 'Unknown'}<small>{event.actor_type}{event.initiated_by ? ` · Initiated by ${event.initiated_by}` : ''}</small></td><td>{activityActionLabel(event.action)}</td><td>{event.deleted ? <span>{event.resource_name || event.resource_id} (deleted)</span> : <a href={link}>{event.resource_name || event.resource_id}</a>}<small>{event.resource_type} · {event.resource_id}</small></td><td>{event.status}</td><td>{event.changed_fields?.join(', ') || '—'}</td></tr>
  })}</tbody></table>{!events.length && <p>No retained activity found. Historical attribution may be unknown.</p>}</div>
}

export function ActivityRailList({ events, scrollRef, onScroll }: { events: ObjectActivityEvent[]; scrollRef?: Ref<HTMLDivElement>; onScroll?: UIEventHandler<HTMLDivElement> }) {
  return (
    <div ref={scrollRef} onScroll={onScroll} className="object-activity-rail-scroll">
      {events.length > 0 ? (
        <ul className="object-activity-rail-list" aria-label="Object activity history">
          {events.map(event => {
            const actor = event.actor_display_name || event.actor_subject || 'Unknown'
            return (
              <li key={event.id} className="object-activity-rail-item">
                <div className="object-activity-rail-item-top">
                  <strong>{activityActionLabel(event.action)}</strong>
                  <span className="object-activity-rail-status">{event.status}</span>
                </div>
                <div className="object-activity-rail-meta">
                  <span>{actor}{event.initiated_by ? ` · Initiated by ${event.initiated_by}` : ''}</span>
                  <time dateTime={event.created_at}>{formatDateTime(event.created_at, { seconds: true })}</time>
                </div>
                {event.changed_fields && event.changed_fields.length > 0 && (
                  <p className="object-activity-rail-changes">{event.changed_fields.join(', ')}</p>
                )}
              </li>
            )
          })}
        </ul>
      ) : (
        <p className="object-activity-empty">No retained activity found. Historical attribution may be unknown.</p>
      )}
    </div>
  )
}

/**
 * compact: dense tables show only the History disclosure; who created and changed the object is inside it.
 * expanded: the history shows at once, with no disclosure, as in a dialog opened to show it.
 * hideAttribution: omit the summary attribution line when surrounding details already show creator/editor fields.
 * railLayout: render events as a compact vertical list instead of a wide 6-column table.
 */
export default function ObjectHistory({
  projectId,
  resourceType,
  resourceId,
  activity,
  revision = 0,
  compact = false,
  expanded = false,
  hideAttribution = false,
  railLayout = false,
}: {
  projectId?: string
  resourceType: ActivityResourceType
  resourceId: string
  activity?: ObjectActivitySummary
  revision?: number
  compact?: boolean
  expanded?: boolean
  hideAttribution?: boolean
  railLayout?: boolean
}) {
  const [open, setOpen] = useState(expanded)
  const [events, setEvents] = useState<ObjectActivityEvent[]>([])
  const [activitySummary, setActivitySummary] = useState<ObjectActivitySummary | undefined>(undefined)
  const [hasMore, setHasMore] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [loading, setLoading] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [error, setError] = useState('')
  const [olderError, setOlderError] = useState('')
  const [refresh, setRefresh] = useState(0)
  const generationRef = useRef(0)
  const loadingMoreRef = useRef(false)
  useEffect(() => { const refreshHistory = () => setRefresh(value => value + 1); window.addEventListener('apexload:activity-changed', refreshHistory); return () => window.removeEventListener('apexload:activity-changed', refreshHistory) }, [])
  useEffect(() => {
    const generation = ++generationRef.current
    loadingMoreRef.current = false
    setEvents([])
    setActivitySummary(undefined)
    setHasMore(false)
    setLoaded(false)
    setLoadingMore(false)
    setError('')
    setOlderError('')
    if (!open || !projectId) {
      setLoading(false)
      return
    }
    let cancelled = false
    setLoading(true)
    const query = new URLSearchParams({ resource_type: resourceType, resource_id: resourceId, limit: '25', offset: '0' })
    void request<ObjectActivityResponse>(`/projects/${encodeURIComponent(projectId)}/activity?${query}`)
      .then(value => {
        if (cancelled || generationRef.current !== generation) return
        setEvents(value.events || [])
        setActivitySummary(value.activity)
        setHasMore(Boolean(value.has_more))
        setLoaded(true)
      })
      .catch(err => {
        if (!cancelled && generationRef.current === generation) setError(getErrorMessage(err, 'Unable to load history'))
      })
      .finally(() => {
        if (!cancelled && generationRef.current === generation) setLoading(false)
      })
    return () => { cancelled = true }
  }, [open, projectId, resourceType, resourceId, revision, refresh])
  const loadOlder = useCallback(() => {
    if (!open || !projectId || !hasMore || loading || loadingMoreRef.current) return
    const generation = generationRef.current
    loadingMoreRef.current = true
    setLoadingMore(true)
    setOlderError('')
    const query = new URLSearchParams({ resource_type: resourceType, resource_id: resourceId, limit: '25', offset: String(events.length) })
    void request<ObjectActivityResponse>(`/projects/${encodeURIComponent(projectId)}/activity?${query}`)
      .then(value => {
        if (generationRef.current !== generation) return
        const older = value.events || []
        setEvents(current => {
          const seen = new Set(current.map(item => item.id))
          return [...current, ...older.filter(item => !seen.has(item.id))]
        })
        if (value.activity) setActivitySummary(value.activity)
        setHasMore(Boolean(value.has_more) && older.length > 0)
      })
      .catch(err => {
        if (generationRef.current === generation) setOlderError(getErrorMessage(err, 'Unable to load older history'))
      })
      .finally(() => {
        if (generationRef.current === generation) {
          loadingMoreRef.current = false
          setLoadingMore(false)
        }
      })
  }, [events.length, hasMore, loading, open, projectId, resourceId, resourceType])
  const { scrollRef, handleScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
    hasMore,
    loading: loading || loadingMore,
    onLoadMore: loadOlder,
    contentCount: events.length,
  })
  const countLabel = `${events.length.toLocaleString()} ${events.length === 1 ? 'event' : 'events'}`
  const historyList = railLayout
    ? <ActivityRailList events={events} scrollRef={scrollRef} onScroll={handleScroll} />
    : <ActivityTable events={events} scrollRef={scrollRef} onScroll={handleScroll} />
  const body = !projectId ? <p>Select a project to view history.</p> : error ? <Notice tone="error" title="History could not be loaded" details={error} action={<button className="btn btn-secondary" type="button" onClick={() => setRefresh(value => value + 1)}>Retry history</button>} /> : !loaded ? (open ? <p role="status">Loading history…</p> : null) : <>{historyList}{olderError && <p role="alert">{olderError}</p>}<p className="object-activity-sort-note" role="status">{loadingMore ? `Showing ${countLabel} · Loading older events…` : hasMore ? `Showing ${countLabel} · scroll for older` : `Showing all ${countLabel}`}</p><button className="btn btn-secondary" type="button" onClick={() => setRefresh(value => value + 1)}>Refresh history</button></>
  return <section className={`object-history${compact ? ' compact' : ''}${railLayout ? ' rail-layout' : ''}`} aria-label="Object history">{!compact && !hideAttribution && <ActivityAttribution activity={activitySummary || activity} />}{expanded ? body : <details open={open} onToggle={event => setOpen(event.currentTarget.open)}><summary><span>History</span>{loaded && <span className="object-history-count-pill">{countLabel}</span>}</summary>{compact && !hideAttribution && <ActivityAttribution activity={activitySummary || activity} />}{body}</details>}</section>
}
