import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useApi } from '../../hooks/useApi'
import type { RunArchiveReport } from '../../types'
import type { LinkedExemplar } from '../../types/rca'
import { getErrorMessage } from '../../utils/errorUtils'
import EmptyState from '../ux/EmptyState'
import FieldHelpTip from '../ux/FieldHelpTip'
import LoadingState from '../ux/LoadingState'
import SegmentedControl from '../ux/SegmentedControl'
import { useInfiniteScrollTrigger } from '../ux/useInfiniteScrollTrigger'
import { exemplarSampleKey, matchesSelectedExemplar } from './charts/exemplarScatterModel'
import { reportTime, reportTimeZone } from './metricVocabulary'
import { MISSING_VALUE, type MetricPopulation } from './reportPresentation'
import { formatMs } from './runReportModel'

const PAGE_LIMIT = 50

/** The orders the exemplar route serves: slowest first across the whole run (errors first when any exist), or file time order. */
export type ExemplarSort = 'duration_desc' | 'time'

type EventsSortKey = 'timestamp' | 'name' | 'group' | 'duration' | 'status' | 'reason' | 'traceId'
type SortDir = 'asc' | 'desc'

const DEFAULT_COLUMN_SORT_DIR: Record<EventsSortKey, SortDir> = {
  timestamp: 'asc',
  name: 'asc',
  group: 'asc',
  duration: 'desc',
  status: 'asc',
  reason: 'asc',
  traceId: 'asc',
}

/** Why the archive kept an exemplar; the route filters on these with `reason=`. */
const EXEMPLAR_REASONS = ['error', 'slowest_success', 'near_median'] as const

const reasonLabel = (reason: string) => reason.replace(/_/g, ' ')

function exemplarStatusText(item: LinkedExemplar): string {
  return item.success ? (item.status_code ? `${item.status_code}` : 'OK') : (item.error_class || item.status_code || 'Error') + ''
}

function compareExemplars(left: LinkedExemplar, right: LinkedExemplar, key: EventsSortKey, dir: SortDir): number {
  let delta = 0
  switch (key) {
    case 'timestamp': {
      const lt = Date.parse(left.timestamp)
      const rt = Date.parse(right.timestamp)
      if (Number.isFinite(lt) && Number.isFinite(rt)) delta = lt - rt
      else delta = left.timestamp.localeCompare(right.timestamp)
      break
    }
    case 'name':
      delta = left.name.localeCompare(right.name)
      break
    case 'group':
      delta = (left.group || '').localeCompare(right.group || '')
      break
    case 'duration':
      delta = left.duration_ms - right.duration_ms
      break
    case 'status':
      delta = (left.success ? 1 : 0) - (right.success ? 1 : 0)
      if (delta === 0) delta = exemplarStatusText(left).localeCompare(exemplarStatusText(right))
      break
    case 'reason':
      delta = reasonLabel(left.reason).localeCompare(reasonLabel(right.reason))
      break
    case 'traceId':
      delta = left.trace_id.localeCompare(right.trace_id)
      break
  }
  if (delta === 0) delta = right.duration_ms - left.duration_ms
  return dir === 'asc' ? delta : -delta
}

/** The Events card's two sources: the captured trace exemplars, or every archived event. */
export type EventSource = 'exemplars' | 'archived'

/**
 * Where the Events card opens: on exemplars when the manifest counts some.
 * A count of zero is omitted from the manifest, as it is on archives older
 * than the count, so otherwise the card asks ('auto'): it opens on exemplars
 * when the first request finds any, and on archived events when it finds none.
 */
// eslint-disable-next-line react-refresh/only-export-components
export function defaultEventSource(report: RunArchiveReport | null | undefined): EventSource | 'auto' {
  return (report?.manifest?.exemplar_count ?? 0) > 0 ? 'exemplars' : 'auto'
}

/** The timeline's zoom window: absolute RFC 3339 bounds (either may be open), and how to name and clear it. */
export interface EventTimeWindow {
  from?: string
  to?: string
  label: string
  onClear: () => void
}

interface Props {
  testId: string
  report: RunArchiveReport | null
  population: MetricPopulation
  /** The transaction the card is filtered to: a scoreboard row or a rail selection sets it. */
  initialName?: string
  onNameFilterChange?: (name: string) => void
  selectedTraceId?: string
  selectedExemplar?: LinkedExemplar
  onInspectExemplar?: (exemplar: LinkedExemplar) => void
  /** The source shown; 'auto' decides from the first exemplar request; null waits for the report. */
  source: EventSource | 'auto' | null
  onSourceChange: (source: EventSource) => void
  /** The archived-event drill-down, shown when the source is all archived events. */
  archivedEvents: ReactNode
  /** Optional 1:N item scope from the global Filters rail when no single name is picked inside this card. */
  scopedNames?: readonly string[]
  vusersMin?: number
  vusersMax?: number
  vuserGroups?: readonly string[]
  /** The timeline's zoom window, applied to both sources. */
  timeWindow?: EventTimeWindow
  /**
   * Told the card's own filters whenever they change, so the page can add the
   * card to a report with the view it shows. Omitted, nothing is reported.
   */
  onViewChange?: (view: { name: string; reason: string; sort: ExemplarSort; source: EventSource | null }) => void
}

/**
 * The run's one list of individual events. Its source switch reads the
 * captured trace exemplars (slowest first across the whole run, errors first
 * when there are any) or every archived event; a scoreboard selection and the
 * timeline's zoom window filter both.
 */
export default function ArchiveExemplarBrowser({
  testId,
  report,
  population,
  initialName = '',
  onNameFilterChange,
  selectedTraceId,
  selectedExemplar,
  onInspectExemplar,
  source,
  onSourceChange,
  archivedEvents,
  scopedNames,
  vusersMin,
  vusersMax,
  vuserGroups,
  timeWindow,
  onViewChange,
}: Props) {
  const { getTestArchiveExemplars } = useApi()
  const [nameFilter, setNameFilter] = useState(initialName)
  const [reasonFilter, setReasonFilter] = useState<string>('')
  const [sort, setSort] = useState<ExemplarSort>('duration_desc')
  const [columnSort, setColumnSort] = useState<{ key: EventsSortKey; dir: SortDir } | null>(null)
  const onViewChangeRef = useRef(onViewChange)
  useEffect(() => {
    onViewChangeRef.current = onViewChange
  })
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [copiedTrace, setCopiedTrace] = useState('')
  // What an 'auto' source settled on, for this run.
  const [probed, setProbed] = useState<{ testId: string; source: EventSource } | null>(null)
  const resolved: EventSource | null = source === 'auto' ? (probed?.testId === testId ? probed.source : null) : source
  const probing = source === 'auto' && resolved === null
  // The source shown is part of the view: null while an 'auto' source is still deciding.
  useEffect(() => {
    onViewChangeRef.current?.({ name: nameFilter, reason: reasonFilter, sort, source: resolved })
  }, [nameFilter, reasonFilter, sort, resolved, testId])
  // An 'auto' source asks once whether the run kept any exemplar: one row,
  // with no transaction, population or time filter, so a filtered view that
  // happens to be empty does not settle the source for the whole run.
  useEffect(() => {
    if (!probing) return
    const controller = new AbortController()
    getTestArchiveExemplars(testId, { limit: 1, offset: 0 }, { signal: controller.signal })
      .then(result => {
        if (!controller.signal.aborted) setProbed({ testId, source: (result.exemplars ?? []).length === 0 && !result.total ? 'archived' : 'exemplars' })
      })
      .catch(() => {
        // Unknown: the exemplars open, and say why they could not load.
        if (!controller.signal.aborted) setProbed({ testId, source: 'exemplars' })
      })
    return () => controller.abort()
  }, [getTestArchiveExemplars, probing, testId])

  useEffect(() => {
    setNameFilter(initialName)
  }, [initialName, testId])

  const availableNames = useMemo(() => {
    const names = new Set<string>()
    for (const key of Object.keys(report?.sla_rows || {})) names.add(key)
    for (const key of Object.keys(report?.by_transaction || {})) names.add(key)
    for (const key of Object.keys(report?.by_request || {})) names.add(key)
    for (const key of Object.keys(report?.by_action || {})) names.add(key)
    const allowed = scopedNames && scopedNames.length > 0 ? new Set(scopedNames) : null
    return Array.from(names)
      .filter(name => !allowed || allowed.has(name))
      .sort((a, b) => a.localeCompare(b))
  }, [report, scopedNames])

  const effectiveNameFilter =
    scopedNames && scopedNames.length > 0
      ? (scopedNames.includes(nameFilter) ? nameFilter : '')
      : nameFilter
  const queryPopulation = population === 'unknown' ? undefined : population
  // An 'auto' source loads exemplars to find out whether there are any.
  const showExemplars = resolved === 'exemplars'
  const windowFrom = timeWindow?.from
  const windowTo = timeWindow?.to
  const scopedNamesKey = scopedNames?.join('\u0001') ?? ''
  const vuserGroupsKey = vuserGroups?.join('\u0001') ?? ''
  const scopeOf = (name: string) =>
    `${testId}\u0000${name}\u0000${name ? '' : scopedNamesKey}\u0000${queryPopulation ?? ''}\u0000${reasonFilter}\u0000${sort}\u0000${windowFrom ?? ''}\u0000${windowTo ?? ''}\u0000${vusersMin ?? ''}\u0000${vusersMax ?? ''}\u0000${vuserGroupsKey}`
  const scopeKey = scopeOf(effectiveNameFilter)

  const [offsetState, setOffsetState] = useState<{ scopeKey: string; value: number }>({ scopeKey, value: 0 })
  const offset = offsetState.scopeKey === scopeKey ? offsetState.value : 0

  const [itemsState, setItemsState] = useState<{
    scopeKey: string
    items: LinkedExemplar[]
    total: number | null
    captureTruncated: boolean
  }>({ scopeKey, items: [], total: null, captureTruncated: false })

  const scopedNamesRef = useRef(scopedNames)
  scopedNamesRef.current = scopedNames
  const vuserGroupsRef = useRef(vuserGroups)
  vuserGroupsRef.current = vuserGroups
  useEffect(() => {
    // The archived events are the drill-down's own; exemplars load only while shown.
    if (!showExemplars) return
    const controller = new AbortController()
    const currentScopedNames = scopedNamesRef.current
    const currentVUserGroups = vuserGroupsRef.current
    setLoading(true)
    setError('')
    getTestArchiveExemplars(
      testId,
      {
        name: effectiveNameFilter || undefined,
        names: !effectiveNameFilter && currentScopedNames && currentScopedNames.length > 0 ? currentScopedNames : undefined,
        population: queryPopulation,
        reason: reasonFilter || undefined,
        sort,
        from: windowFrom,
        to: windowTo,
        vusers_min: vusersMin,
        vusers_max: vusersMax,
        vuser_group: currentVUserGroups && currentVUserGroups.length > 0 ? currentVUserGroups : undefined,
        limit: PAGE_LIMIT,
        offset,
      },
      { signal: controller.signal },
    )
      .then(result => {
        if (controller.signal.aborted) return
        const incoming = result.exemplars ?? []
        setItemsState(prev => {
          const base = prev.scopeKey === scopeKey && offset > 0 ? prev.items : []
          const seen = new Set(base.map(item => exemplarSampleKey(item)))
          const merged = [...base]
          for (const item of incoming) {
            const key = exemplarSampleKey(item)
            if (seen.has(key)) continue
            seen.add(key)
            merged.push(item)
          }
          return {
            scopeKey,
            items: merged,
            total: result.total ?? null,
            captureTruncated: Boolean(result.capture_truncated),
          }
        })
      })
      .catch(cause => {
        if (!controller.signal.aborted) {
          if (offset === 0) {
            setItemsState({ scopeKey, items: [], total: null, captureTruncated: false })
          }
          setError(getErrorMessage(cause, 'Unable to load captured exemplars.'))
        }
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })
    return () => controller.abort()
  }, [effectiveNameFilter, getTestArchiveExemplars, offset, queryPopulation, reasonFilter, scopeKey, scopedNamesKey, showExemplars, sort, testId, vuserGroupsKey, vusersMax, vusersMin, windowFrom, windowTo])

  const items = useMemo(() => (itemsState.scopeKey === scopeKey ? itemsState.items : []), [itemsState, scopeKey])

  // If a point past the currently loaded page was selected on the scatter plot
  // and matches the active filters, include it so its table row can highlight.
  const rowsWithSelected = useMemo(() => {
    if (!selectedExemplar) return items
    if (queryPopulation && selectedExemplar.population && selectedExemplar.population !== queryPopulation) return items
    if (nameFilter && selectedExemplar.name !== nameFilter) return items
    if (!nameFilter && scopedNames && scopedNames.length > 0 && !scopedNames.includes(selectedExemplar.name)) return items
    if (vuserGroups && vuserGroups.length > 0 && (!selectedExemplar.group || !vuserGroups.includes(selectedExemplar.group))) return items
    if (vusersMin !== undefined || vusersMax !== undefined) return items
    if (reasonFilter && selectedExemplar.reason !== reasonFilter) return items
    if (windowFrom || windowTo) {
      const ts = Date.parse(selectedExemplar.timestamp)
      if (!Number.isFinite(ts)) return items
      if (windowFrom && ts < Date.parse(windowFrom)) return items
      if (windowTo && ts > Date.parse(windowTo)) return items
    }
    if (items.some(item => matchesSelectedExemplar(item, selectedExemplar, selectedTraceId))) return items
    return items.length > 0 ? [...items, selectedExemplar] : items
  }, [items, nameFilter, queryPopulation, reasonFilter, scopedNames, selectedExemplar, selectedTraceId, vuserGroups, vusersMax, vusersMin, windowFrom, windowTo])

  const displayedItems = useMemo(() => {
    if (!columnSort) return rowsWithSelected
    return [...rowsWithSelected].sort((left, right) => compareExemplars(left, right, columnSort.key, columnSort.dir))
  }, [columnSort, rowsWithSelected])

  // The route's total counts the exemplars matching every filter, across all pages.
  // Until it is known for the current filters no total is shown: the
  // manifest's count covers every exemplar, not the filtered set.
  const totalCount = itemsState.scopeKey === scopeKey ? itemsState.total : null
  const capturedCount = report?.manifest?.exemplar_count
  const captureTruncated = (itemsState.scopeKey === scopeKey ? itemsState.captureTruncated : false) || Boolean(report?.manifest?.exemplars_truncated)
  const hasMore = totalCount !== null && items.length < totalCount

  const handleLoadMore = useCallback(() => {
    if (!hasMore || loading) return
    setOffsetState({ scopeKey, value: items.length })
  }, [hasMore, items.length, loading, scopeKey])

  const { scrollRef, handleScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
    hasMore,
    loading,
    onLoadMore: handleLoadMore,
    contentCount: items.length,
  })

  const selectedSampleKey = selectedExemplar ? exemplarSampleKey(selectedExemplar) : selectedTraceId ?? ''
  useEffect(() => {
    if (!showExemplars || !selectedSampleKey || !scrollRef.current) return
    const selectedRow = scrollRef.current.querySelector<HTMLElement>('tbody tr[data-selected="true"]')
    selectedRow?.scrollIntoView?.({ block: 'nearest' })
  }, [displayedItems.length, scrollRef, selectedSampleKey, showExemplars])

  const toggleColumnSort = (key: EventsSortKey) => {
    setColumnSort(current => {
      if (current?.key === key) {
        return { key, dir: current.dir === 'asc' ? 'desc' : 'asc' }
      }
      return { key, dir: DEFAULT_COLUMN_SORT_DIR[key] }
    })
  }

  const ariaSortFor = (key: EventsSortKey): 'ascending' | 'descending' | 'none' => {
    if (columnSort?.key !== key) return 'none'
    return columnSort.dir === 'asc' ? 'ascending' : 'descending'
  }

  const sortIndicator = (key: EventsSortKey) => {
    if (columnSort?.key !== key) return '↕'
    return columnSort.dir === 'asc' ? '↑' : '↓'
  }

  const copyTrace = async (traceId: string) => {
    try {
      await navigator.clipboard?.writeText(traceId)
      setCopiedTrace(traceId)
    } catch {
      setCopiedTrace('')
    }
  }

  return (
    <section
      className="run-report-panel run-report-exemplars run-report-events"
      aria-label="Events"
      data-report-focus="transaction-drilldown"
      data-help-topic="events"
    >
      <div className="run-report-section-heading">
        <div className="field-label-with-help">
          <h2>Events</h2>
          <FieldHelpTip label="About events">
            Individual events from the archive. Trace exemplars are the W3C traceparent samples kept for slowest successes, latency spikes and failures, slowest first across the whole run with errors first when there are any; all archived events is every retained record. Selecting a scoreboard row filters both, and so does the timeline&apos;s time window.
          </FieldHelpTip>
        </div>
        <SegmentedControl<EventSource>
          ariaLabel="Event source"
          value={resolved ?? 'exemplars'}
          onChange={onSourceChange}
          options={[
            { value: 'exemplars', label: 'Trace exemplars' },
            { value: 'archived', label: 'All archived events' },
          ]}
        />
      </div>
      {timeWindow && (
        <p className="run-report-muted run-report-events-window" role="status">
          {timeWindow.label}{' '}
          <button type="button" className="btn btn-ghost btn-sm" onClick={timeWindow.onClear}>Whole run</button>
        </p>
      )}
      {resolved === null ? <LoadingState what="events" inline /> : resolved === 'archived' ? archivedEvents : (
        <>
          <div className="run-report-section-heading">
            <div>
              {totalCount !== null && (
                <p className="run-report-muted run-report-exemplar-count">
                  {`${items.length.toLocaleString()} of ${totalCount.toLocaleString()} ${totalCount === 1 ? 'exemplar' : 'exemplars'}`}
                  {/* The zone is named once here, not beside every timestamp. */}
                  {items.length > 0 && ` · Times in ${reportTimeZone(items[0].timestamp)}, your time zone`}
                </p>
              )}
              {captureTruncated && (
                <p className="run-report-muted run-report-exemplar-cap">
                  {capturedCount
                    ? `Capture cap reached: the archive kept ${capturedCount.toLocaleString()} exemplars and dropped the rest.`
                    : 'Capture cap reached: the archive dropped exemplars beyond its cap.'}
                </p>
              )}
            </div>
            <div className="run-report-table-controls">
              <select
                aria-label="Filter exemplars by transaction or action"
                value={effectiveNameFilter}
                onChange={event => {
                  const nextName = event.currentTarget.value
                  setNameFilter(nextName)
                  onNameFilterChange?.(nextName)
                  setOffsetState({ scopeKey: scopeOf(nextName), value: 0 })
                }}
              >
                <option value="">All transactions / actions</option>
                {availableNames.map(name => (
                  <option key={name} value={name}>{name}</option>
                ))}
              </select>
              <select
                aria-label="Filter exemplars by selection reason"
                value={reasonFilter}
                onChange={event => setReasonFilter(event.currentTarget.value)}
              >
                <option value="">All reasons</option>
                {EXEMPLAR_REASONS.map(reason => (
                  <option key={reason} value={reason}>{reasonLabel(reason)}</option>
                ))}
              </select>
              <select
                aria-label="Order exemplars"
                value={sort}
                onChange={event => {
                  setSort(event.currentTarget.value === 'time' ? 'time' : 'duration_desc')
                  setColumnSort(null)
                }}
              >
                <option value="duration_desc">Slowest first</option>
                <option value="time">In time order</option>
              </select>
            </div>
          </div>

          {loading && items.length === 0 && <LoadingState what="captured exemplars" inline />}
          {error && <p className="run-report-error" role="alert">{error}</p>}

          {!loading && !error && displayedItems.length === 0 && (
            <EmptyState
              compact
              title="No trace exemplars matched this filter."
              hint={nameFilter || reasonFilter ? 'Clear the transaction or reason filter, or switch metric population, to view other captured exemplars.' : 'Trace exemplars are recorded when W3C traceparent propagation is active.'}
            />
          )}

          {!error && displayedItems.length > 0 && (
            <>
              <div ref={scrollRef} onScroll={handleScroll} className="run-report-table-wrap">
                <table data-table-pagination="off" className="run-report-table">
                  <thead>
                    <tr>
                      <th scope="col" aria-sort={ariaSortFor('timestamp')}>
                        <button type="button" className={`run-report-events-th-sort ${columnSort?.key === 'timestamp' ? 'active' : ''}`} onClick={() => toggleColumnSort('timestamp')}>
                          <span>Timestamp</span>
                          <span aria-hidden="true">{sortIndicator('timestamp')}</span>
                        </button>
                      </th>
                      <th scope="col" aria-sort={ariaSortFor('name')}>
                        <button type="button" className={`run-report-events-th-sort ${columnSort?.key === 'name' ? 'active' : ''}`} onClick={() => toggleColumnSort('name')}>
                          <span>Name</span>
                          <span aria-hidden="true">{sortIndicator('name')}</span>
                        </button>
                      </th>
                      <th scope="col" aria-sort={ariaSortFor('group')}>
                        <button type="button" className={`run-report-events-th-sort ${columnSort?.key === 'group' ? 'active' : ''}`} onClick={() => toggleColumnSort('group')}>
                          <span>Group</span>
                          <span aria-hidden="true">{sortIndicator('group')}</span>
                        </button>
                      </th>
                      <th scope="col" aria-sort={ariaSortFor('duration')}>
                        <button type="button" className={`run-report-events-th-sort ${columnSort?.key === 'duration' ? 'active' : ''}`} onClick={() => toggleColumnSort('duration')}>
                          <span>Duration (ms)</span>
                          <span aria-hidden="true">{sortIndicator('duration')}</span>
                        </button>
                      </th>
                      <th scope="col" aria-sort={ariaSortFor('status')}>
                        <button type="button" className={`run-report-events-th-sort ${columnSort?.key === 'status' ? 'active' : ''}`} onClick={() => toggleColumnSort('status')}>
                          <span>Status</span>
                          <span aria-hidden="true">{sortIndicator('status')}</span>
                        </button>
                      </th>
                      <th scope="col" aria-sort={ariaSortFor('reason')}>
                        <button type="button" className={`run-report-events-th-sort ${columnSort?.key === 'reason' ? 'active' : ''}`} onClick={() => toggleColumnSort('reason')}>
                          <span>Why picked</span>
                          <span aria-hidden="true">{sortIndicator('reason')}</span>
                        </button>
                      </th>
                      <th scope="col" aria-sort={ariaSortFor('traceId')}>
                        <button type="button" className={`run-report-events-th-sort ${columnSort?.key === 'traceId' ? 'active' : ''}`} onClick={() => toggleColumnSort('traceId')}>
                          <span>Trace ID</span>
                          <span aria-hidden="true">{sortIndicator('traceId')}</span>
                        </button>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {displayedItems.map((item, idx) => {
                      const isSelected = matchesSelectedExemplar(item, selectedExemplar, selectedTraceId)
                      return (
                        <tr
                          key={`${exemplarSampleKey(item)}:${idx}`}
                          data-trace-id={item.trace_id}
                          data-selected={isSelected ? 'true' : undefined}
                          className={isSelected ? 'selected' : ''}
                          onClick={onInspectExemplar ? () => onInspectExemplar(item) : undefined}
                        >
                          <td>{reportTime(item.timestamp, 'cell', { fallback: item.timestamp || MISSING_VALUE })}</td>
                          <td className="tx-name">
                            {onInspectExemplar ? (
                              <button
                                type="button"
                                className="transaction-sla-select"
                                aria-pressed={isSelected}
                                onClick={event => {
                                  event.stopPropagation()
                                  onInspectExemplar(item)
                                }}
                              >
                                {item.name}
                              </button>
                            ) : (
                              item.name
                            )}
                          </td>
                          <td>{item.group || MISSING_VALUE}</td>
                          <td>{formatMs(item.duration_ms)}</td>
                          <td>
                            <span className={`run-report-sla-pill run-report-sla-${item.success ? 'pass' : 'fail'}`}>
                              {exemplarStatusText(item)}
                            </span>
                          </td>
                          <td><span className="ux-type-chip">{reasonLabel(item.reason)}</span></td>
                          <td>
                            <code>{item.trace_id.slice(0, 12)}…</code>{' '}
                            <button
                              type="button"
                              className="btn btn-sm btn-ghost"
                              onClick={event => {
                                event.stopPropagation()
                                void copyTrace(item.trace_id)
                              }}
                            >
                              {copiedTrace === item.trace_id ? 'Copied' : 'Copy'}
                            </button>
                            {item.links?.map(link => (
                              <a
                                key={`${link.connection_id}:${link.provider}`}
                                className="btn btn-sm btn-ghost"
                                href={link.url}
                                target="_blank"
                                rel="noopener noreferrer"
                                onClick={event => event.stopPropagation()}
                              >
                                {link.provider}
                              </a>
                            ))}
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              {loading && <LoadingState what="captured exemplars" inline />}
            </>
          )}
        </>
      )}
    </section>
  )
}
