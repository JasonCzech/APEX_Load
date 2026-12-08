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
import { reportTime, reportTimeZone } from './metricVocabulary'
import { MISSING_VALUE, type MetricPopulation } from './reportPresentation'
import { formatMs } from './runReportModel'

const PAGE_LIMIT = 50

/** The orders the exemplar route serves: slowest first across the whole run (errors first when any exist), or file time order. */
export type ExemplarSort = 'duration_desc' | 'time'

/** Why the archive kept an exemplar; the route filters on these with `reason=`. */
const EXEMPLAR_REASONS = ['error', 'slowest_success', 'near_median'] as const

const reasonLabel = (reason: string) => reason.replace(/_/g, ' ')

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
  selectedTraceId?: string
  onInspectExemplar?: (exemplar: LinkedExemplar) => void
  /** The source shown; 'auto' decides from the first exemplar request; null waits for the report. */
  source: EventSource | 'auto' | null
  onSourceChange: (source: EventSource) => void
  /** The archived-event drill-down, shown when the source is all archived events. */
  archivedEvents: ReactNode
  /** The timeline's zoom window, applied to both sources. */
  timeWindow?: EventTimeWindow
  /**
   * Told the card's own filters whenever they change, so the page can add the
   * card to a report with the view it shows. Omitted, nothing is reported.
   */
  onViewChange?: (view: { name: string; reason: string; sort: ExemplarSort }) => void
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
  selectedTraceId,
  onInspectExemplar,
  source,
  onSourceChange,
  archivedEvents,
  timeWindow,
  onViewChange,
}: Props) {
  const { getTestArchiveExemplars } = useApi()
  const [nameFilter, setNameFilter] = useState(initialName)
  const [reasonFilter, setReasonFilter] = useState<string>('')
  const [sort, setSort] = useState<ExemplarSort>('duration_desc')
  const onViewChangeRef = useRef(onViewChange)
  useEffect(() => {
    onViewChangeRef.current = onViewChange
  })
  useEffect(() => {
    onViewChangeRef.current?.({ name: nameFilter, reason: reasonFilter, sort })
  }, [nameFilter, reasonFilter, sort])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [copiedTrace, setCopiedTrace] = useState('')
  // What an 'auto' source settled on, for this run.
  const [probed, setProbed] = useState<{ testId: string; source: EventSource } | null>(null)
  const resolved: EventSource | null = source === 'auto' ? (probed?.testId === testId ? probed.source : null) : source
  const probing = source === 'auto' && resolved === null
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
    return Array.from(names).sort((a, b) => a.localeCompare(b))
  }, [report])

  const queryPopulation = population === 'unknown' ? undefined : population
  // An 'auto' source loads exemplars to find out whether there are any.
  const showExemplars = resolved === 'exemplars'
  const windowFrom = timeWindow?.from
  const windowTo = timeWindow?.to
  const scopeOf = (name: string) => `${testId}\u0000${name}\u0000${queryPopulation ?? ''}\u0000${reasonFilter}\u0000${sort}\u0000${windowFrom ?? ''}\u0000${windowTo ?? ''}`
  const scopeKey = scopeOf(nameFilter)

  const [offsetState, setOffsetState] = useState<{ scopeKey: string; value: number }>({ scopeKey, value: 0 })
  const offset = offsetState.scopeKey === scopeKey ? offsetState.value : 0

  const [itemsState, setItemsState] = useState<{
    scopeKey: string
    items: LinkedExemplar[]
    total: number | null
    captureTruncated: boolean
  }>({ scopeKey, items: [], total: null, captureTruncated: false })

  useEffect(() => {
    // The archived events are the drill-down's own; exemplars load only while shown.
    if (!showExemplars) return
    const controller = new AbortController()
    setLoading(true)
    setError('')
    getTestArchiveExemplars(
        testId,
        {
          name: nameFilter || undefined,
          population: queryPopulation,
          reason: reasonFilter || undefined,
          sort,
          from: windowFrom,
          to: windowTo,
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
          const seen = new Set(base.map(item => `${item.trace_id}:${item.span_id || ''}:${item.timestamp}:${item.name}`))
          const merged = [...base]
          for (const item of incoming) {
            const key = `${item.trace_id}:${item.span_id || ''}:${item.timestamp}:${item.name}`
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
  }, [getTestArchiveExemplars, nameFilter, offset, queryPopulation, reasonFilter, scopeKey, showExemplars, sort, testId, windowFrom, windowTo])

  const items = useMemo(() => (itemsState.scopeKey === scopeKey ? itemsState.items : []), [itemsState, scopeKey])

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
                value={nameFilter}
                onChange={event => {
                  const nextName = event.currentTarget.value
                  setNameFilter(nextName)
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
                onChange={event => setSort(event.currentTarget.value === 'time' ? 'time' : 'duration_desc')}
              >
                <option value="duration_desc">Slowest first</option>
                <option value="time">In time order</option>
              </select>
            </div>
          </div>

          {loading && items.length === 0 && <LoadingState what="captured exemplars" inline />}
          {error && <p className="run-report-error" role="alert">{error}</p>}

          {!loading && !error && items.length === 0 && (
            <EmptyState
              compact
              title="No trace exemplars matched this filter."
              hint={nameFilter || reasonFilter ? 'Clear the transaction or reason filter, or switch metric population, to view other captured exemplars.' : 'Trace exemplars are recorded when W3C traceparent propagation is active.'}
            />
          )}

          {!error && items.length > 0 && (
            <>
              <div ref={scrollRef} onScroll={handleScroll} className="run-report-table-wrap">
                <table data-table-pagination="off" className="run-report-table">
                  <thead>
                    <tr>
                      <th scope="col">Timestamp</th>
                      <th scope="col">Name</th>
                      <th scope="col">Group</th>
                      <th scope="col">Duration (ms)</th>
                      <th scope="col">Status</th>
                      <th scope="col">Why picked</th>
                      <th scope="col">Trace ID</th>
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((item, idx) => {
                      const isSelected = Boolean(selectedTraceId && selectedTraceId === item.trace_id)
                      return (
                        <tr
                          key={`${item.trace_id}:${item.span_id || ''}:${item.timestamp}:${idx}`}
                          className={isSelected ? 'selected' : ''}
                        >
                          <td>{reportTime(item.timestamp, 'cell', { fallback: item.timestamp || MISSING_VALUE })}</td>
                          <td className="tx-name">
                            {onInspectExemplar ? (
                              <button
                                type="button"
                                className="transaction-sla-select"
                                aria-pressed={isSelected}
                                onClick={() => onInspectExemplar(item)}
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
                              {item.success ? (item.status_code ? `${item.status_code}` : 'OK') : (item.error_class || item.status_code || 'Error')}
                            </span>
                          </td>
                          <td><span className="ux-type-chip">{reasonLabel(item.reason)}</span></td>
                          <td>
                            <code>{item.trace_id.slice(0, 12)}…</code>{' '}
                            <button
                              type="button"
                              className="btn btn-sm btn-ghost"
                              onClick={() => { void copyTrace(item.trace_id) }}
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
