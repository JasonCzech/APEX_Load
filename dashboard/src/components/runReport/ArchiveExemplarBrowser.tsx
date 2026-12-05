import { useCallback, useEffect, useMemo, useState } from 'react'
import { useApi } from '../../hooks/useApi'
import type { RunArchiveReport } from '../../types'
import type { LinkedExemplar } from '../../types/rca'
import { getErrorMessage } from '../../utils/errorUtils'
import EmptyState from '../ux/EmptyState'
import FieldHelpTip from '../ux/FieldHelpTip'
import LoadingState from '../ux/LoadingState'
import { useInfiniteScrollTrigger } from '../ux/useInfiniteScrollTrigger'
import { reportTime, reportTimeZone } from './metricVocabulary'
import { MISSING_VALUE, type MetricPopulation } from './reportPresentation'
import { formatMs } from './runReportModel'

const PAGE_LIMIT = 50

interface Props {
  testId: string
  report: RunArchiveReport | null
  population: MetricPopulation
  initialName?: string
  selectedTraceId?: string
  onInspectExemplar?: (exemplar: LinkedExemplar) => void
}

export default function ArchiveExemplarBrowser({
  testId,
  report,
  population,
  initialName = '',
  selectedTraceId,
  onInspectExemplar,
}: Props) {
  const { getTestArchiveExemplars } = useApi()
  const [nameFilter, setNameFilter] = useState(initialName)
  const [reasonFilter, setReasonFilter] = useState<string>('all')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [copiedTrace, setCopiedTrace] = useState('')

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
  const scopeKey = `${testId}\u0000${nameFilter}\u0000${queryPopulation ?? ''}`

  const [offsetState, setOffsetState] = useState<{ scopeKey: string; value: number }>({ scopeKey, value: 0 })
  const offset = offsetState.scopeKey === scopeKey ? offsetState.value : 0

  const [itemsState, setItemsState] = useState<{
    scopeKey: string
    items: LinkedExemplar[]
    total: number | null
    captureTruncated: boolean
  }>({ scopeKey, items: [], total: null, captureTruncated: false })

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError('')
    getTestArchiveExemplars(
        testId,
        {
          name: nameFilter || undefined,
          population: queryPopulation,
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
            total: result.total,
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
  }, [getTestArchiveExemplars, nameFilter, offset, queryPopulation, scopeKey, testId])

  const items = useMemo(() => (itemsState.scopeKey === scopeKey ? itemsState.items : []), [itemsState, scopeKey])
  const reasons = useMemo(
    () => Array.from(new Set(items.map(item => item.reason).filter(Boolean))).sort(),
    [items],
  )
  const filtered = useMemo(
    () => (reasonFilter === 'all' ? items : items.filter(item => item.reason === reasonFilter)),
    [items, reasonFilter],
  )

  const totalCount = (itemsState.scopeKey === scopeKey ? itemsState.total : null) ?? report?.manifest?.exemplar_count ?? 0
  const captureTruncated = (itemsState.scopeKey === scopeKey ? itemsState.captureTruncated : false) || Boolean(report?.manifest?.exemplars_truncated)
  const hasMore = items.length < totalCount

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
      className="run-report-panel run-report-exemplars"
      aria-label="Captured trace exemplars"
      data-report-focus="exemplars"
      data-help-topic="exemplars"
    >
      <div className="run-report-section-heading">
        <div>
          <div className="field-label-with-help">
            <h2>Captured trace exemplars</h2>
            <FieldHelpTip label="About captured trace exemplars">
              Representative W3C traceparent samples retained per interval for slowest successes, latency spikes, and failures. Click any row to inspect full trace metadata and APM links in Details.
            </FieldHelpTip>
          </div>
          <p className="run-report-muted">
            {items.length < totalCount
              ? `${items.length.toLocaleString()} of ${totalCount.toLocaleString()} exemplars loaded`
              : `${totalCount.toLocaleString()} ${totalCount === 1 ? 'exemplar' : 'exemplars'} retained`}
            {captureTruncated ? ' (bounded archive cap reached)' : ''}
            {/* The zone is named once here, not beside every timestamp. */}
            {items.length > 0 && ` · Times in ${reportTimeZone(items[0].timestamp)}, your time zone`}
          </p>
        </div>
        <div className="run-report-table-controls">
          <select
            aria-label="Filter exemplars by transaction or action"
            value={nameFilter}
            onChange={event => {
              const nextName = event.currentTarget.value
              const nextScopeKey = `${testId}\u0000${nextName}\u0000${queryPopulation ?? ''}`
              setNameFilter(nextName)
              setOffsetState({ scopeKey: nextScopeKey, value: 0 })
            }}
          >
            <option value="">All transactions / actions</option>
            {availableNames.map(name => (
              <option key={name} value={name}>{name}</option>
            ))}
          </select>
          {reasons.length > 1 && (
            <select
              aria-label="Filter exemplars by selection reason"
              value={reasonFilter}
              onChange={event => setReasonFilter(event.currentTarget.value)}
            >
              <option value="all">All reasons</option>
              {reasons.map(reason => (
                <option key={reason} value={reason}>{reason.replace(/_/g, ' ')}</option>
              ))}
            </select>
          )}
        </div>
      </div>

      {loading && items.length === 0 && <LoadingState what="captured exemplars" inline />}
      {error && <p className="run-report-error" role="alert">{error}</p>}

      {!loading && !error && filtered.length === 0 && !hasMore && (
        <EmptyState
          compact
          title="No trace exemplars matched this filter."
          hint={nameFilter ? 'Clear the transaction filter or switch metric population to view other captured exemplars.' : 'Trace exemplars are recorded when W3C traceparent propagation is active.'}
        />
      )}

      {!error && (filtered.length > 0 || (items.length > 0 && hasMore)) && (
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
                {filtered.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="run-report-muted">
                      No loaded exemplars match "{reasonFilter.replace(/_/g, ' ')}" yet ({items.length.toLocaleString()} of {totalCount.toLocaleString()} loaded). Scroll to load more.
                    </td>
                  </tr>
                ) : (
                  filtered.map((item, idx) => {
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
                        <td><span className="ux-type-chip">{item.reason.replace(/_/g, ' ')}</span></td>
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
                  })
                )}
              </tbody>
            </table>
          </div>
          {loading && <LoadingState what="captured exemplars" inline />}
        </>
      )}
    </section>
  )
}
