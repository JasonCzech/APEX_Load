import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { request } from '../hooks/apiClient'
import type { ObjectActivityEvent, ObjectActivityResponse } from '../types/objectActivity'
import { formatDateTime } from '../utils/dateTime'
import { getErrorMessage } from '../utils/errorUtils'
import { downloadTextFile } from '../utils/fileUtils'
import ActivityDetailsPanel from './ActivityDetailsPanel'
import { ACTIVITY_DEFAULT_HELP_TOPIC, getActivityHelpTopic } from './activityHelpCatalog'
import type { SortState } from './accessTypes'
import './ObjectActivity.css'
import './ux/WorkspaceDataTable.css'
import { SortHeader } from './SortHeader'
import LibraryToolbar from './ux/LibraryToolbar'
import Notice from './ux/Notice'
import { useInfiniteScrollTrigger } from './ux/useInfiniteScrollTrigger'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import WorkspaceCompanionRail from './ux/WorkspaceCompanionRail'
import { useWorkspaceCompanionRailState, useWorkspaceHelpSelection, type WorkspaceHelpTopicTarget } from './ux/workspaceCompanionRailState'
import {
  ACTIVITY_ACTIONS,
  ACTIVITY_SORT_DEFAULTS,
  activityActionLabel,
  activityActorIdLabel,
  activityActorLabel,
  activityChangesSummary,
  activityObjectDisplayName,
  activityObjectHref,
  activityQueryString,
  activityResourceTypeLabel,
  activityStatusTone,
  countSecondaryActivityFilters,
  emptyActivityFilter,
  hasAnyActivityFilter,
  parseActivityQuery,
  sortActivityEvents,
  type ActivitySortField,
} from './objectActivityModel'

const PAGE_SIZE = 50

const ACTIVITY_SORT_LABELS: Record<ActivitySortField, string> = {
  created_at: 'Time',
  object: 'Object',
  type: 'Type',
  action: 'Action',
  actor: 'Actor',
  status: 'Outcome',
  changes: 'Changes',
}

export default function ActivityPage({
  projectId,
  projectName,
  query,
  onQueryChange,
}: {
  projectId?: string
  projectName?: string
  query?: string
  onQueryChange?: (query: string) => void
}) {
  const [initial] = useState(() => parseActivityQuery(query))
  const [draft, setDraft] = useState(initial.filter)
  const [filter, setFilter] = useState(initial.filter)
  const [refresh, setRefresh] = useState(0)
  const [events, setEvents] = useState<ObjectActivityEvent[]>([])
  const [hasMore, setHasMore] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [loading, setLoading] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [error, setError] = useState('')
  const [olderError, setOlderError] = useState('')
  const [sort, setSort] = useState<SortState<ActivitySortField>>({ field: 'created_at', direction: 'desc' })
  const [sortAnnouncement, setSortAnnouncement] = useState('')
  const [inspectedEventId, setInspectedEventId] = useState<string | null>(null)
  const [selectedHelpTarget, setSelectedHelpTarget] = useState<WorkspaceHelpTopicTarget | null>(null)
  const generationRef = useRef(0)
  const loadingMoreRef = useRef(false)

  const railState = useWorkspaceCompanionRailState('apexload.activity')
  const helpSelection = useWorkspaceHelpSelection(setSelectedHelpTarget)
  const tableViewportRef = useViewportMaxHeight({
    maxHeightProperty: '--workspace-table-max-height',
    minWidthPx: 0,
    bottomGapPx: 88,
    minHeightPx: 220,
  })
  const tableCaptionId = useId()

  const invalidDates = Boolean(draft.after && draft.before && draft.after > draft.before)
  const lastProjectId = useRef(projectId)
  useEffect(() => {
    if (lastProjectId.current === projectId) return
    lastProjectId.current = projectId
    setEvents([])
    setHasMore(false)
    setLoaded(false)
    setInspectedEventId(null)
  }, [projectId])

  const onQueryChangeRef = useRef(onQueryChange)
  onQueryChangeRef.current = onQueryChange
  const currentQuery = activityQueryString(filter, 0)
  const currentQueryRef = useRef(currentQuery)
  currentQueryRef.current = currentQuery
  useEffect(() => {
    onQueryChangeRef.current?.(currentQuery)
  }, [currentQuery])

  useEffect(() => {
    // A link or edited address on this page replaces the filters in place.
    if (!onQueryChangeRef.current || (query || '') === currentQueryRef.current) return
    const next = parseActivityQuery(query || '')
    setDraft(next.filter)
    setFilter(next.filter)
  }, [query])

  const buildActivityParams = useCallback((offset: number) => {
    const params = new URLSearchParams({ limit: String(PAGE_SIZE), offset: String(offset) })
    if (filter.search) params.set('q', filter.search)
    if (filter.actor) params.set('actor_subject', filter.actor)
    if (filter.kind) params.set('resource_type', filter.kind)
    if (filter.action) params.set('action', filter.action)
    if (filter.after) params.set('created_after', new Date(filter.after).toISOString())
    if (filter.before) params.set('created_before', new Date(filter.before).toISOString())
    return params
  }, [filter])

  useEffect(() => {
    const generation = ++generationRef.current
    loadingMoreRef.current = false
    setEvents([])
    setHasMore(false)
    setLoaded(false)
    setLoadingMore(false)
    setError('')
    setOlderError('')
    if (!projectId) {
      setLoading(false)
      return
    }
    let cancelled = false
    setLoading(true)
    const params = buildActivityParams(0)
    void request<ObjectActivityResponse>(`/projects/${encodeURIComponent(projectId)}/activity?${params}`)
      .then(result => {
        if (cancelled || generationRef.current !== generation) return
        setEvents(result.events || [])
        setHasMore(Boolean(result.has_more))
        setLoaded(true)
      })
      .catch(err => {
        if (!cancelled && generationRef.current === generation) setError(getErrorMessage(err, 'Unable to load activity'))
      })
      .finally(() => {
        if (!cancelled && generationRef.current === generation) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [projectId, buildActivityParams, refresh])

  const loadOlder = useCallback(() => {
    if (!projectId || !hasMore || loading || loadingMoreRef.current) return
    const generation = generationRef.current
    loadingMoreRef.current = true
    setLoadingMore(true)
    setOlderError('')
    const params = buildActivityParams(events.length)
    void request<ObjectActivityResponse>(`/projects/${encodeURIComponent(projectId)}/activity?${params}`)
      .then(result => {
        if (generationRef.current !== generation) return
        const older = result.events || []
        setEvents(current => {
          const seen = new Set(current.map(item => item.id))
          return [...current, ...older.filter(item => !seen.has(item.id))]
        })
        setHasMore(Boolean(result.has_more) && older.length > 0)
      })
      .catch(err => {
        if (generationRef.current === generation) setOlderError(getErrorMessage(err, 'Unable to load older activity'))
      })
      .finally(() => {
        if (generationRef.current === generation) {
          loadingMoreRef.current = false
          setLoadingMore(false)
        }
      })
  }, [buildActivityParams, events.length, hasMore, loading, projectId])

  const { scrollRef, handleScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
    hasMore,
    loading: loading || loadingMore,
    onLoadMore: loadOlder,
    contentCount: events.length,
  })

  const sortedEvents = useMemo(
    () => sortActivityEvents(events, sort),
    [events, sort],
  )

  const inspectedEvent = useMemo(
    () => sortedEvents.find(item => item.id === inspectedEventId) ?? null,
    [inspectedEventId, sortedEvents],
  )

  const handleSort = useCallback((field: ActivitySortField) => {
    const nextDirection = sort.field === field
      ? (sort.direction === 'asc' ? 'desc' : 'asc')
      : ACTIVITY_SORT_DEFAULTS[field]
    setSort({ field, direction: nextDirection })
    setSortAnnouncement(
      `Sorted by ${ACTIVITY_SORT_LABELS[field]}, ${nextDirection === 'asc' ? 'ascending' : 'descending'}, ${sortedEvents.length} event${sortedEvents.length === 1 ? '' : 's'}`,
    )
  }, [sort.direction, sort.field, sortedEvents.length])

  const inspectEvent = useCallback((event: ObjectActivityEvent) => {
    setInspectedEventId(event.id)
    railState.openDetails()
  }, [railState])

  const handleFilterByObject = useCallback((event: ObjectActivityEvent) => {
    const nextFilter = {
      ...emptyActivityFilter,
      search: event.resource_name || event.resource_id,
      kind: event.resource_type,
    }
    setDraft(nextFilter)
    setFilter(nextFilter)
    setRefresh(value => value + 1)
  }, [])

  const handleFilterByActor = useCallback((event: ObjectActivityEvent) => {
    const nextFilter = {
      ...emptyActivityFilter,
      actor: event.actor_subject,
    }
    setDraft(nextFilter)
    setFilter(nextFilter)
    setRefresh(value => value + 1)
  }, [])

  const handleResetFilters = useCallback(() => {
    setDraft(emptyActivityFilter)
    setFilter(emptyActivityFilter)
    setRefresh(value => value + 1)
  }, [])

  const exportCsv = useCallback(async () => {
    const escapeCell = (value: string) => {
      const safe = /^[=+\-@\t\r]/.test(value) ? `'${value}` : value
      return `"${safe.replace(/"/g, '""')}"`
    }
    const header = ['Time', 'Object', 'Type', 'Action', 'Actor', 'Outcome', 'Changes']
    const lines = [
      header.map(escapeCell).join(','),
      ...sortedEvents.map(event => [
        formatDateTime(event.created_at, { seconds: true }),
        activityObjectDisplayName(event),
        activityResourceTypeLabel(event.resource_type),
        activityActionLabel(event.action),
        activityActorIdLabel(event),
        event.status,
        (event.changed_fields || []).join('; ') || '—',
      ].map(cell => escapeCell(String(cell ?? ''))).join(',')),
    ]
    await downloadTextFile(`${lines.join('\n')}\n`, `activity-${projectId || 'project'}.csv`, 'text/csv;charset=utf-8')
  }, [projectId, sortedEvents])

  if (!projectId) {
    return (
      <div className="page object-activity-page">
        <p className="object-activity-intro">Object history for {projectName || 'this project'}, including deleted objects.</p>
        <p>Select a project to view its activity.</p>
      </div>
    )
  }

  const secondaryFilterCount = countSecondaryActivityFilters(draft)
  const filtersActive = hasAnyActivityFilter(filter)
  const showResetFilters = filtersActive || hasAnyActivityFilter(draft)

  return (
    <div className="page object-activity-page">
      <div className={`workspace-companion-layout${railState.collapsed ? ' right-rail-collapsed' : ''}`}>
        <div className="workspace-companion-main" ref={helpSelection.callbackRef}>
          <div className="object-activity-intro">
            <p>Object history for {projectName || 'this project'}, including deleted objects.</p>
            <span className="object-activity-sort-note">Sorting applies to the currently loaded page.</span>
          </div>

          <form
            className="object-activity-form"
            onSubmit={event => {
              event.preventDefault()
              setFilter(draft)
              setRefresh(value => value + 1)
            }}
          >
            <LibraryToolbar
              label="Activity filters"
              filterCount={secondaryFilterCount}
              filtersActive={filtersActive}
              search={(
                <label className="activity-search-field" data-help-topic="filter-object">
                  <span>Object name</span>
                  <input
                    className="settings-input"
                    type="search"
                    autoComplete="off"
                    placeholder="Filter by object name…"
                    value={draft.search}
                    onChange={event => setDraft(value => ({ ...value, search: event.target.value }))}
                  />
                </label>
              )}
              filters={(
                <>
                  <label data-help-topic="filter-actor">
                    <span>Actor identity</span>
                    <input
                      className="settings-input"
                      value={draft.actor}
                      onChange={event => setDraft(value => ({ ...value, actor: event.target.value }))}
                    />
                  </label>
                  <label data-help-topic="filter-type">
                    <span>Object type</span>
                    <select
                      className="settings-input"
                      value={draft.kind}
                      onChange={event => setDraft(value => ({ ...value, kind: event.target.value }))}
                    >
                      <option value="">All objects</option>
                      <option value="script">Scripts</option>
                      <option value="scenario">Scenarios</option>
                      <option value="test">Runs and results</option>
                      <option value="external_result_import">Imported results</option>
                    </select>
                  </label>
                  <label data-help-topic="filter-action">
                    <span>Action</span>
                    <select
                      className="settings-input"
                      value={draft.action}
                      onChange={event => setDraft(value => ({ ...value, action: event.target.value }))}
                    >
                      <option value="">All actions</option>
                      {ACTIVITY_ACTIONS.map(action => (
                        <option key={action} value={action}>{activityActionLabel(action)}</option>
                      ))}
                    </select>
                  </label>
                  <label data-help-topic="filter-after">
                    <span>From (local time)</span>
                    <input
                      className="settings-input"
                      type="datetime-local"
                      value={draft.after}
                      onChange={event => setDraft(value => ({ ...value, after: event.target.value }))}
                    />
                  </label>
                  <label data-help-topic="filter-before">
                    <span>Through (local time)</span>
                    <input
                      className="settings-input"
                      type="datetime-local"
                      value={draft.before}
                      onChange={event => setDraft(value => ({ ...value, before: event.target.value }))}
                    />
                  </label>
                </>
              )}
              actions={(
                <>
                  <button
                    className="btn btn-primary"
                    type="submit"
                    disabled={invalidDates}
                    data-help-topic="filter-apply"
                  >
                    Apply filters
                  </button>
                  <button
                    className="btn btn-secondary"
                    type="button"
                    onClick={() => setRefresh(value => value + 1)}
                  >
                    Refresh
                  </button>
                  <button
                    className="btn btn-secondary"
                    type="button"
                    disabled={sortedEvents.length === 0}
                    onClick={() => { void exportCsv() }}
                  >
                    Export CSV
                  </button>
                  {showResetFilters && (
                    <button
                      className="btn btn-ghost"
                      type="button"
                      onClick={handleResetFilters}
                    >
                      Reset filters
                    </button>
                  )}
                </>
              )}
            />
          </form>

          {invalidDates && <p role="alert">The end date must follow the start date.</p>}
          <span className="sr-only" role="status">{sortAnnouncement}</span>

          {error ? (
            <Notice
              tone="error"
              title="Activity could not be loaded"
              details={error}
              action={(
                <button className="btn btn-secondary" type="button" onClick={() => setRefresh(value => value + 1)}>
                  Retry activity
                </button>
              )}
            >
              Check your connection or access, then retry.
            </Notice>
          ) : !loaded ? (
            <p role="status">Loading activity…</p>
          ) : (
            <>
              {sortedEvents.length === 0 ? (
                <div className="empty-card">
                  <p>No retained activity found. Historical attribution may be unknown.</p>
                </div>
              ) : (
                <div
                  ref={node => {
                    tableViewportRef(node)
                    scrollRef.current = node
                  }}
                  onScroll={handleScroll}
                  tabIndex={0}
                  role="region"
                  aria-labelledby={tableCaptionId}
                  className="workspace-table-wrap activity-events-table-wrap"
                >
                  <table data-table-pagination="off" className="workspace-data-table activity-events-table">
                    <caption id={tableCaptionId} className="sr-only">Object activity history</caption>
                    <thead>
                      <tr>
                        <SortHeader label="Time" field="created_at" sort={sort} onSort={handleSort} helpTopic="col-time" />
                        <SortHeader label="Object" field="object" sort={sort} onSort={handleSort} helpTopic="col-object" />
                        <SortHeader label="Type" field="type" sort={sort} onSort={handleSort} helpTopic="col-type" />
                        <SortHeader label="Action" field="action" sort={sort} onSort={handleSort} helpTopic="col-action" />
                        <SortHeader label="Actor" field="actor" sort={sort} onSort={handleSort} helpTopic="col-actor" />
                        <SortHeader label="Outcome" field="status" sort={sort} onSort={handleSort} helpTopic="col-status" />
                        <SortHeader label="Changes" field="changes" sort={sort} onSort={handleSort} helpTopic="col-changes" />
                        <th scope="col" className="workspace-col-actions activity-actions-column" data-help-topic="col-actions">
                          Actions
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {sortedEvents.map(event => {
                        const isInspected = inspectedEvent?.id === event.id
                        const objectLabel = activityObjectDisplayName(event)
                        const actorDisplay = activityActorLabel(event)
                        const actorId = activityActorIdLabel(event)
                        const actorTooltip = [
                          actorDisplay !== actorId && event.actor_subject ? `${actorDisplay} (${event.actor_subject})` : actorDisplay,
                          event.initiated_by ? `Initiated by ${event.initiated_by}` : '',
                        ].filter(Boolean).join(' · ')
                        const changesSummary = activityChangesSummary(event.changed_fields)
                        const typeLabel = activityResourceTypeLabel(event.resource_type)
                        const statusTone = activityStatusTone(event.status)
                        return (
                          <tr
                            key={event.id}
                            className={isInspected ? 'is-inspected' : undefined}
                            onClick={clickEvent => {
                              if ((clickEvent.target as HTMLElement | null)?.closest('button, a, input, select, summary, [role="dialog"]')) return
                              inspectEvent(event)
                            }}
                          >
                            <td className="activity-time-cell">
                              <time dateTime={event.created_at}>
                                {formatDateTime(event.created_at, { seconds: true })}
                              </time>
                            </td>
                            <td className="cell-name">
                              <div className="workspace-row-primary-wrap">
                                <button
                                  type="button"
                                  className="workspace-row-primary"
                                  aria-label={objectLabel}
                                  aria-pressed={isInspected}
                                  title={objectLabel}
                                  onClick={() => inspectEvent(event)}
                                >
                                  <span className="workspace-cell-truncate">{objectLabel}</span>
                                </button>
                              </div>
                            </td>
                            <td>
                              <span className="script-health-token">{typeLabel}</span>
                            </td>
                            <td>{activityActionLabel(event.action)}</td>
                            <td aria-label="Actor">
                              <span className="workspace-cell-truncate" title={actorTooltip}>
                                {actorId}
                              </span>
                            </td>
                            <td>
                              <span className={`script-health-token ${statusTone}`.trim()}>{event.status}</span>
                            </td>
                            <td>
                              <span className="workspace-cell-truncate" title={event.changed_fields?.join(', ') || undefined}>
                                {changesSummary}
                              </span>
                            </td>
                            <td className="workspace-col-actions">
                              <div className="workspace-inline-actions">
                                {event.deleted ? (
                                  <span className="cell-muted">Deleted</span>
                                ) : (
                                  <a
                                    className="btn btn-sm btn-secondary"
                                    href={activityObjectHref(event)}
                                    aria-label={`Open ${event.resource_name || event.resource_id}`}
                                    onClick={linkEvent => linkEvent.stopPropagation()}
                                  >
                                    Open
                                  </a>
                                )}
                              </div>
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
              )}
              {olderError && <p role="alert">{olderError}</p>}
              <p className="object-activity-sort-note" role="status">
                {loadingMore
                  ? `Showing ${events.length.toLocaleString()} ${events.length === 1 ? 'event' : 'events'} · Loading older events…`
                  : hasMore
                    ? `Showing ${events.length.toLocaleString()} ${events.length === 1 ? 'event' : 'events'} · scroll for older`
                    : `Showing all ${events.length.toLocaleString()} ${events.length === 1 ? 'event' : 'events'}`}
              </p>
            </>
          )}
        </div>

        <WorkspaceCompanionRail
          storagePrefix="apexload.activity"
          ariaLabel="Activity event inspector and contextual help"
          testId="activity-right-rail"
          panelName="activity details & contextual help panel"
          collapsedLabel="Details & help"
          collapsed={railState.collapsed}
          onToggleCollapsed={railState.toggleCollapsed}
          detailsFocusTrigger={railState.detailsFocusTrigger}
          helpFocusTrigger={railState.helpFocusTrigger}
          defaultHelpTopic={ACTIVITY_DEFAULT_HELP_TOPIC}
          activeHelpTopic={getActivityHelpTopic(selectedHelpTarget?.key)}
          onClearHelpTopic={() => setSelectedHelpTarget(null)}
          currentHash={typeof window !== 'undefined' ? window.location.hash : ''}
          detailsEmptyTitle="Select an activity event to inspect"
          detailsEmptyHint="Click any row to view full actor attribution, object identifiers, changed fields, and quick filters."
          detailsSlot={inspectedEvent ? (
            <ActivityDetailsPanel
              event={inspectedEvent}
              projectName={projectName}
              onFilterByObject={handleFilterByObject}
              onFilterByActor={handleFilterByActor}
              onCloseDetails={() => setInspectedEventId(null)}
            />
          ) : null}
        />
      </div>
    </div>
  )
}
