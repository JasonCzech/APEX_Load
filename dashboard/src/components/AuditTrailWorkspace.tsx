import './Access.css'
import './AuditTrailWorkspace.css'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { useApi } from '../hooks/useApi'
import type {
  DashboardAuditEvent,
  DashboardAuditEventFilter,
  DashboardUserActivityResponse,
  Domain,
  Project,
} from '../types'
import { downloadBlob } from '../utils/fileUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { AuditEventTable, LoadOlderEvents } from './AuditEventTable'
import { SortHeader } from './SortHeader'
import { activityDateError, activitySnapshotBefore } from './accessReporting'
import type { ActivitySortField, AuditTrailFilterForm, SortState } from './accessTypes'
import {
  activitySortDefaults,
  appendNewEvents,
  detailsSummary,
  emptyAuditTrailFilter,
  eventResourceLabel,
  eventScopeLabel,
  formatTimestamp,
  includesQuery,
  nextSort,
  parseOptionalDateTime,
  stableSort,
  timestampValue,
} from './accessUtils'

export type { AuditTrailFilterForm }

export interface AuditTrailWorkspaceProps {
  mode: 'user-activity' | 'audit-events'
  canQuery: boolean
  permissionsLoading?: boolean
  canExportAll?: boolean
  projects: Project[]
  domains: Domain[]
  activeDomain?: Domain | null
  activeProject?: Project | null
  seedWorkspaceScope?: boolean
  selectedEventId?: string
  highlightSelection?: boolean
  autoSelectFirst?: boolean
  initialFilter?: AuditTrailFilterForm
  initialAppliedFilter?: AuditTrailFilterForm
  initialSnapshot?: string
  heading?: string
  description?: string
  emptyMessage?: string
  filterFieldKey?: string
  onSelectEvent?: (event: DashboardAuditEvent | null, options?: { userInitiated?: boolean }) => void
  onStateChange?: (state: { count: number; loading: boolean; hasMore: boolean; loadFailed: boolean; hasSettled?: boolean }) => void
  onUsageLoaded?: (usage: DashboardUserActivityResponse['usage']) => void
  onFilterChange?: (filter: AuditTrailFilterForm) => void
  onAppliedFilterChange?: (filter: AuditTrailFilterForm, snapshot: string) => void
}

const ACTOR_TYPE_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: '', label: 'All actors' },
  { value: 'user', label: 'User' },
  { value: 'service_account', label: 'Service account' },
  { value: 'system', label: 'System' },
  { value: 'anonymous', label: 'Anonymous' },
  { value: 'dev_mode', label: 'Development bypass' },
]

const SORT_LABELS: Record<ActivitySortField, string> = {
  time: 'Time',
  actor: 'Actor',
  action: 'Action',
  resource: 'Resource',
  scope: 'Scope',
  status: 'Status',
  details: 'Details',
}

const textCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

function buildRequestFilter(form: AuditTrailFilterForm, limit: number): DashboardAuditEventFilter {
  return {
    actor_subject: form.actorSubject.trim() || undefined,
    actor_type: form.actorType || undefined,
    domain_id: form.domainID || undefined,
    project_id: form.projectID || undefined,
    action: form.action.trim() || undefined,
    status: form.status || undefined,
    created_after: parseOptionalDateTime(form.createdAfter),
    created_before: parseOptionalDateTime(form.createdBefore),
    limit,
  }
}

export default function AuditTrailWorkspace({
  mode,
  canQuery,
  permissionsLoading = false,
  canExportAll = mode === 'user-activity',
  projects,
  domains,
  activeDomain,
  activeProject,
  seedWorkspaceScope = false,
  selectedEventId,
  highlightSelection = true,
  autoSelectFirst = false,
  initialFilter,
  initialAppliedFilter,
  initialSnapshot,
  heading,
  description,
  emptyMessage,
  filterFieldKey,
  onSelectEvent,
  onStateChange,
  onUsageLoaded,
  onFilterChange,
  onAppliedFilterChange,
}: AuditTrailWorkspaceProps) {
  const api = useApi()
  const batchSize = mode === 'user-activity' ? 50 : 20
  const effectiveExportAll = mode === 'user-activity' && canExportAll
  const resolvedFilterFieldKey = filterFieldKey ?? (mode === 'audit-events' ? 'access.governance.audit' : 'access.events.filters')
  const dateErrorId = useId()

  const [filter, setFilter] = useState<AuditTrailFilterForm>(
    () => initialFilter ?? emptyAuditTrailFilter(
      seedWorkspaceScope ? (activeDomain?.id || '') : '',
      seedWorkspaceScope ? (activeProject?.id || '') : '',
    ),
  )
  const [appliedFilter, setAppliedFilter] = useState<AuditTrailFilterForm>(
    () => initialAppliedFilter ?? initialFilter ?? emptyAuditTrailFilter(
      seedWorkspaceScope ? (activeDomain?.id || '') : '',
      seedWorkspaceScope ? (activeProject?.id || '') : '',
    ),
  )
  const [snapshot, setSnapshot] = useState(() => initialSnapshot || new Date().toISOString())
  const [tableSearch, setTableSearch] = useState('')
  const [sort, setSort] = useState<SortState<ActivitySortField>>({ field: 'time', direction: 'desc' })
  const [sortAnnouncement, setSortAnnouncement] = useState('')

  const [events, setEvents] = useState<DashboardAuditEvent[]>([])
  const [loading, setLoading] = useState(canQuery)
  const [loadFailed, setLoadFailed] = useState(false)
  const [hasSettled, setHasSettled] = useState(false)
  const [hasMore, setHasMore] = useState(false)
  const [olderLoading, setOlderLoading] = useState(false)
  const [olderError, setOlderError] = useState('')
  const [exporting, setExporting] = useState(false)
  const [errorMessage, setErrorMessage] = useState('')
  const [statusMessage, setStatusMessage] = useState('')

  const loadGenerationRef = useRef(0)
  const canQueryRef = useRef(canQuery)
  canQueryRef.current = canQuery
  const olderLoadingRef = useRef(false)
  const mountedWorkspaceRef = useRef(`${activeDomain?.id || ''}:${activeProject?.id || ''}`)
  const onSelectEventRef = useRef(onSelectEvent)
  onSelectEventRef.current = onSelectEvent
  const onStateChangeRef = useRef(onStateChange)
  onStateChangeRef.current = onStateChange
  const onUsageLoadedRef = useRef(onUsageLoaded)
  onUsageLoadedRef.current = onUsageLoaded
  const onFilterChangeRef = useRef(onFilterChange)
  onFilterChangeRef.current = onFilterChange
  const onAppliedFilterChangeRef = useRef(onAppliedFilterChange)
  onAppliedFilterChangeRef.current = onAppliedFilterChange

  const dateError = activityDateError(filter.createdAfter, filter.createdBefore)

  useEffect(() => {
    onFilterChangeRef.current?.(filter)
  }, [filter])

  useEffect(() => {
    onAppliedFilterChangeRef.current?.(appliedFilter, snapshot)
  }, [appliedFilter, snapshot])

  useEffect(() => {
    if (!seedWorkspaceScope) return
    const nextWorkspace = `${activeDomain?.id || ''}:${activeProject?.id || ''}`
    if (mountedWorkspaceRef.current === nextWorkspace) return
    mountedWorkspaceRef.current = nextWorkspace
    const reset = emptyAuditTrailFilter(activeDomain?.id || '', activeProject?.id || '')
    setFilter(reset)
    setAppliedFilter(reset)
    setSnapshot(new Date().toISOString())
  }, [activeDomain?.id, activeProject?.id, seedWorkspaceScope])

  const loadInitial = useCallback(async () => {
    const generation = ++loadGenerationRef.current
    const isCurrent = () => loadGenerationRef.current === generation
    olderLoadingRef.current = false
    if (!canQuery) {
      if (isCurrent()) {
        setEvents([])
        setHasMore(false)
        setLoadFailed(false)
        setHasSettled(false)
        setLoading(false)
        setOlderLoading(false)
        setOlderError('')
        setErrorMessage('')
        setStatusMessage('')
      }
      return
    }
    setLoading(true)
    setLoadFailed(false)
    setErrorMessage('')
    setOlderLoading(false)
    setOlderError('')
    try {
      if (mode === 'user-activity') {
        const response = await api.getAuthUserActivity({
          ...buildRequestFilter(appliedFilter, batchSize),
          created_before: activitySnapshotBefore(appliedFilter.createdBefore, snapshot),
          offset: 0,
        })
        if (!isCurrent()) return
        const nextEvents = response.events || []
        setEvents(nextEvents)
        setHasMore(response.has_more ?? nextEvents.length === batchSize)
        if (response.usage) onUsageLoadedRef.current?.(response.usage)
        setErrorMessage('')
        setLoadFailed(false)
        setHasSettled(true)
      } else {
        const response = await api.listAuthAuditEvents({
          ...buildRequestFilter(appliedFilter, batchSize),
          offset: 0,
        })
        if (!isCurrent()) return
        const nextEvents = response.events || []
        setEvents(nextEvents)
        setHasMore(nextEvents.length === batchSize)
        setErrorMessage('')
        setLoadFailed(false)
        setHasSettled(true)
      }
    } catch (error: unknown) {
      if (!isCurrent()) return
      setEvents([])
      setHasMore(false)
      setLoadFailed(true)
      setHasSettled(true)
      setErrorMessage(
        getErrorMessage(
          error,
          mode === 'user-activity'
            ? 'Unable to load activity'
            : 'Unable to load audit history. Retry or check your access.',
        ),
      )
    } finally {
      if (isCurrent()) setLoading(false)
    }
  }, [api, appliedFilter, batchSize, canQuery, mode, snapshot])

  useEffect(() => {
    void loadInitial()
    return () => {
      loadGenerationRef.current += 1
    }
  }, [loadInitial])

  const loadOlder = useCallback(async () => {
    if (!canQuery || olderLoadingRef.current || olderLoading) return
    olderLoadingRef.current = true
    const generation = loadGenerationRef.current
    const isCurrent = () => loadGenerationRef.current === generation
    setOlderLoading(true)
    setOlderError('')
    try {
      if (mode === 'user-activity') {
        const response = await api.getAuthUserActivity({
          ...buildRequestFilter(appliedFilter, batchSize),
          created_before: activitySnapshotBefore(appliedFilter.createdBefore, snapshot),
          offset: events.length,
        })
        if (!isCurrent()) return
        const older = response.events || []
        setEvents(current => appendNewEvents(current, older))
        setHasMore(response.has_more ?? older.length === batchSize)
      } else {
        const response = await api.listAuthAuditEvents({
          ...buildRequestFilter(appliedFilter, batchSize),
          offset: events.length,
        })
        if (!isCurrent()) return
        const older = response.events || []
        setEvents(current => appendNewEvents(current, older))
        setHasMore(older.length === batchSize)
      }
    } catch (error: unknown) {
      if (isCurrent()) {
        setOlderError(
          getErrorMessage(
            error,
            mode === 'user-activity' ? 'Unable to load older events' : 'Unable to load older audit events. Try again.',
          ),
        )
      }
    } finally {
      if (isCurrent()) {
        olderLoadingRef.current = false
        setOlderLoading(false)
      }
    }
  }, [api, appliedFilter, batchSize, canQuery, events.length, mode, olderLoading, snapshot])

  const hasAnyFilter = Boolean(
    filter.actorSubject || filter.actorType || filter.domainID || filter.projectID
    || filter.action || filter.status || filter.createdAfter || filter.createdBefore
    || appliedFilter.actorSubject || appliedFilter.actorType || appliedFilter.domainID || appliedFilter.projectID
    || appliedFilter.action || appliedFilter.status || appliedFilter.createdAfter || appliedFilter.createdBefore,
  )

  const handleSubmit = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!canQuery || loading || dateError) return
    setAppliedFilter(filter)
    setSnapshot(new Date().toISOString())
    setStatusMessage('')
    setErrorMessage('')
  }

  const handleClearFilters = () => {
    if (!canQuery || loading) return
    const cleared = emptyAuditTrailFilter()
    setFilter(cleared)
    setAppliedFilter(cleared)
    setSnapshot(new Date().toISOString())
    setStatusMessage('')
    setErrorMessage('')
  }

  const handleExport = async () => {
    if (!canQuery || exporting || dateError) return
    const exportGeneration = loadGenerationRef.current
    const canCommitExport = () => loadGenerationRef.current === exportGeneration && canQueryRef.current
    setExporting(true)
    setStatusMessage('')
    setErrorMessage('')
    try {
      const date = new Date().toISOString().slice(0, 10)
      if (mode === 'user-activity') {
        const blob = await api.downloadAuthUserActivity({
          ...buildRequestFilter(appliedFilter, 1000),
          created_before: activitySnapshotBefore(appliedFilter.createdBefore, snapshot),
          ...(effectiveExportAll ? { all: 'true' } : {}),
        })
        if (!canCommitExport()) return
        const outcome = await downloadBlob(blob, `apexload-user-activity-${date}.csv`)
        if (!canCommitExport() || outcome === 'cancelled') return
        setStatusMessage('Activity export downloaded.')
      } else {
        const blob = await api.downloadAuthAuditEvents(buildRequestFilter(appliedFilter, 1000))
        if (!canCommitExport()) return
        const outcome = await downloadBlob(blob, `apexload-audit-events-${date}.csv`)
        if (!canCommitExport() || outcome === 'cancelled') return
        setStatusMessage('Audit export downloaded (up to 1,000 matching events).')
      }
    } catch (error: unknown) {
      if (!canCommitExport()) return
      setErrorMessage(
        getErrorMessage(error, mode === 'user-activity' ? 'Unable to export activity' : 'Unable to export audit events'),
      )
    } finally {
      setExporting(false)
    }
  }

  const filteredEvents = useMemo(() => {
    const filtered = events.filter(event => includesQuery([
      event.actor_subject,
      event.actor_display_name,
      event.actor_type,
      event.action,
      eventResourceLabel(event),
      eventScopeLabel(event, projects, domains),
      event.status,
      detailsSummary(event.details),
    ], tableSearch))

    const order = sort.direction === 'asc' ? 1 : -1
    return stableSort(filtered, (a, b) => {
      if (sort.field === 'time') {
        return (timestampValue(a.created_at) - timestampValue(b.created_at)) * order
      }
      const valueFor = (event: DashboardAuditEvent): string => {
        switch (sort.field) {
          case 'actor': return event.actor_display_name || event.actor_subject || event.actor_type
          case 'action': return event.action
          case 'resource': return eventResourceLabel(event)
          case 'scope': return eventScopeLabel(event, projects, domains)
          case 'status': return event.status
          case 'details': return detailsSummary(event.details)
          default: return ''
        }
      }
      return textCollator.compare(valueFor(a), valueFor(b)) * order
    })
  }, [domains, events, projects, sort, tableSearch])

  const handleSort = (field: ActivitySortField) => {
    const next = nextSort(sort, field, activitySortDefaults)
    setSort(next)
    setSortAnnouncement(
      `Sorted by ${SORT_LABELS[field]}, ${next.direction === 'asc' ? 'ascending' : 'descending'}, ${filteredEvents.length} rows`,
    )
  }

  useEffect(() => {
    onStateChangeRef.current?.({ count: events.length, loading, hasMore, loadFailed, hasSettled })
  }, [events.length, hasMore, hasSettled, loadFailed, loading])

  useEffect(() => {
    if (!autoSelectFirst) return
    if (events.length === 0) {
      if (selectedEventId) onSelectEventRef.current?.(null, { userInitiated: false })
      return
    }
    if (selectedEventId && events.some(item => item.id === selectedEventId)) return
    onSelectEventRef.current?.(events[0], { userInitiated: false })
  }, [autoSelectFirst, events, selectedEventId])

  return (
    <div className="audit-trail-workspace">
      {(heading || description || !canQuery) && (
        <div className="audit-trail-header-row">
          {(heading || description) ? (
            <div className="audit-trail-header-copy">
              {heading && <h4>{heading}</h4>}
              {description && <p>{description}</p>}
            </div>
          ) : permissionsLoading ? (
            <span className="audit-trail-header-copy" role="status">
              Checking permissions…
            </span>
          ) : (
            <span className="audit-trail-header-copy" role="status">
              Audit queries are restricted for your current role.
            </span>
          )}
          {!canQuery && !permissionsLoading && (
            <span className="access-status-badge warning">Restricted</span>
          )}
        </div>
      )}

      <div>
        <form
          className="audit-trail-filter-form"
          aria-label="Audit event filters"
          data-setting-field={resolvedFilterFieldKey}
          onSubmit={handleSubmit}
        >
          <label>
            <span>User</span>
            <input
              name="actor_subject"
              value={filter.actorSubject}
              onChange={event => setFilter(prev => ({ ...prev, actorSubject: event.target.value }))}
              placeholder="actor subject"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
            />
          </label>
          <label>
            <span>Actor type</span>
            <select
              name="actor_type"
              value={filter.actorType}
              onChange={event => setFilter(prev => ({ ...prev, actorType: event.target.value }))}
            >
              {ACTOR_TYPE_OPTIONS.map(option => (
                <option key={option.value} value={option.value}>{option.label}</option>
              ))}
            </select>
          </label>
          <label>
            <span>Domain</span>
            <select
              name="domain_id"
              value={filter.domainID}
              onChange={event => setFilter(prev => ({ ...prev, domainID: event.target.value }))}
            >
              <option value="">All domains</option>
              {domains.map(domain => <option key={domain.id} value={domain.id}>{domain.name}</option>)}
            </select>
          </label>
          <label>
            <span>Project</span>
            <select
              name="project_id"
              value={filter.projectID}
              onChange={event => setFilter(prev => ({ ...prev, projectID: event.target.value }))}
            >
              <option value="">All projects</option>
              {projects.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
            </select>
          </label>
          <label>
            <span>Action</span>
            <input
              name="action"
              value={filter.action}
              onChange={event => setFilter(prev => ({ ...prev, action: event.target.value }))}
              placeholder="auth.user.create"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
            />
          </label>
          <label>
            <span>Status</span>
            <select
              name="status"
              value={filter.status}
              onChange={event => setFilter(prev => ({ ...prev, status: event.target.value }))}
            >
              <option value="">Any</option>
              <option value="success">Success</option>
              <option value="failure">Failure</option>
            </select>
          </label>
          <label>
            <span>From (local time)</span>
            <input
              name="created_after"
              type="datetime-local"
              value={filter.createdAfter}
              onChange={event => setFilter(prev => ({ ...prev, createdAfter: event.target.value }))}
              aria-invalid={Boolean(dateError) || undefined}
              aria-describedby={dateError ? dateErrorId : undefined}
            />
          </label>
          <label>
            <span>Until (local time)</span>
            <input
              name="created_before"
              type="datetime-local"
              value={filter.createdBefore}
              onChange={event => setFilter(prev => ({ ...prev, createdBefore: event.target.value }))}
              aria-invalid={Boolean(dateError) || undefined}
              aria-describedby={dateError ? dateErrorId : undefined}
            />
          </label>
          <div className="audit-trail-filter-actions">
            <button
              className="btn btn-primary btn-sm"
              type="submit"
              disabled={!canQuery || loading || Boolean(dateError)}
            >
              {loading ? 'Applying…' : 'Apply filters'}
            </button>
            <button
              className="btn btn-secondary btn-sm"
              type="button"
              onClick={handleClearFilters}
              disabled={!canQuery || loading || !hasAnyFilter}
            >
              Clear filters
            </button>
            <button
              className="btn btn-secondary btn-sm"
              type="button"
              onClick={() => void handleExport()}
              disabled={!canQuery || exporting || Boolean(dateError)}
            >
              {exporting
                ? 'Exporting…'
                : effectiveExportAll
                  ? 'Export all matching events CSV'
                  : 'Export matching events CSV'}
            </button>
          </div>
        </form>
      </div>

      {dateError && (
        <p id={dateErrorId} className="audit-trail-date-error" role="alert">
          {dateError}
        </p>
      )}

      <div role="search" aria-label="Filter loaded events" className="audit-trail-search-bar">
        <label>
          <span>Table search</span>
          <input
            name="table_search"
            type="search"
            autoComplete="off"
            value={tableSearch}
            onChange={event => setTableSearch(event.target.value)}
            placeholder="actor, action, resource, details"
            autoCorrect="off"
            autoCapitalize="none"
            spellCheck={false}
          />
        </label>
      </div>

      {(errorMessage || statusMessage) && (
        <div
          className={`access-alert ${errorMessage ? 'error' : 'success'}`}
          role={errorMessage ? 'alert' : 'status'}
          aria-live={errorMessage ? undefined : 'polite'}
        >
          {errorMessage || statusMessage}
          {loadFailed && (
            <button
              className="btn btn-secondary btn-sm"
              type="button"
              onClick={() => { void loadInitial() }}
              disabled={loading}
            >
              {mode === 'user-activity' ? 'Retry activity' : 'Retry audit history'}
            </button>
          )}
        </div>
      )}

      <p className="access-query-summary">
        {mode === 'user-activity'
          ? `History snapshot: ${formatTimestamp(snapshot)}. Filters apply when you choose Apply filters. Table search and sorting cover the loaded events; `
          : 'Filters apply when you choose Apply filters. Table search and sorting cover the loaded events; '}
        {effectiveExportAll
          ? 'export includes all events matching the applied filters.'
          : 'CSV export includes up to 1,000 matching events.'}
      </p>

      <span className="sr-only" role="status">{sortAnnouncement}</span>

      <AuditEventTable
        paginated
        events={filteredEvents}
        selectedId={highlightSelection ? selectedEventId : undefined}
        onSelect={onSelectEvent ? event => onSelectEvent(event, { userInitiated: true }) : undefined}
        scopeLabel={event => eventScopeLabel(event, projects, domains)}
        emptyMessage={permissionsLoading ? 'Checking permissions…' : loading ? 'Loading activity…' : emptyMessage}
        hasMore={hasMore && !loadFailed}
        olderLoading={loading || olderLoading}
        totalCount={events.length}
        onScrollNearBottom={() => { void loadOlder() }}
        footer={(
          <LoadOlderEvents
            loaded={events.length}
            hasMore={hasMore && !loadFailed}
            loading={loading || olderLoading}
            error={olderError}
          />
        )}
        header={(
          <>
            <SortHeader label="Time" field="time" sort={sort} onSort={handleSort} />
            <SortHeader label="Actor" field="actor" sort={sort} onSort={handleSort} />
            <SortHeader label="Action" field="action" sort={sort} onSort={handleSort} />
            <SortHeader label="Resource" field="resource" sort={sort} onSort={handleSort} />
            <SortHeader label="Scope" field="scope" sort={sort} onSort={handleSort} />
            <SortHeader label="Status" field="status" sort={sort} onSort={handleSort} />
            <SortHeader label="Details" field="details" sort={sort} onSort={handleSort} />
          </>
        )}
      />
    </div>
  )
}
