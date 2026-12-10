import './Access.css'
import { useCallback, type ReactNode } from 'react'
import type { DashboardAuditEvent } from '../types'
import { detailsSummary, eventResourceLabel, formatTimestamp } from './accessUtils'
import { useInfiniteScrollTrigger } from './ux/useInfiniteScrollTrigger'

/** Shared evidence presentation. Callers retain their authorized query/filter API. */
export function AuditEventTable({
  events,
  header,
  footer,
  scopeLabel,
  onSelect,
  selectedId,
  emptyMessage = 'No activity found',
  emptyHint = 'Adjust filters or select a broader timeframe.',
  paginated = false,
  onScrollNearBottom,
  hasMore = false,
  olderLoading = false,
  totalCount,
}: {
  paginated?: boolean
  /** Next step under the empty message; null where the surface has no filters to adjust. */
  emptyHint?: string | null
  events: DashboardAuditEvent[]
  header?: ReactNode
  /** Rendered at the end of the scrolling box, after the last row (e.g. LoadOlderEvents). */
  footer?: ReactNode
  scopeLabel?: (event: DashboardAuditEvent) => string
  onSelect?: (event: DashboardAuditEvent) => void
  selectedId?: string
  emptyMessage?: string
  onScrollNearBottom?: () => void
  hasMore?: boolean
  olderLoading?: boolean
  totalCount?: number
}) {
  const handleLoadMore = useCallback(() => {
    onScrollNearBottom?.()
  }, [onScrollNearBottom])
  const { scrollRef, handleScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
    hasMore: Boolean(onScrollNearBottom && hasMore),
    loading: olderLoading,
    onLoadMore: handleLoadMore,
    contentCount: totalCount ?? events.length,
  })
  // The table scrolls inside its box (wide columns, server-batched rows), so the
  // box must be reachable by keyboard.
  return <div ref={scrollRef} onScroll={handleScroll} className="access-table-wrap" data-table-pagination={paginated ? 'off' : undefined} tabIndex={0} role="region" aria-label="Audit events">
    <table className="access-data-table">
      <caption className="sr-only">Audit events</caption>
      <thead><tr>{header || ['Time', 'Actor', 'Action', 'Resource', 'Scope', 'Status', 'Details'].map(label => <th key={label} scope="col">{label}</th>)}</tr></thead>
      <tbody>{events.map(event => <tr key={event.id} className={selectedId === event.id ? 'selected' : ''} onClick={onSelect ? () => onSelect(event) : undefined}>
        <td>{formatTimestamp(event.created_at)}</td>
        <td>{onSelect ? <button type="button" className="access-row-primary" onClick={click => { click.stopPropagation(); onSelect(event) }}>{event.actor_display_name || event.actor_subject || event.actor_type}</button> : event.actor_display_name || event.actor_subject || event.actor_type}<span className="access-row-meta">{event.actor_type}</span></td>
        <td>{event.action}</td><td>{eventResourceLabel(event)}</td><td>{scopeLabel?.(event) || event.project_id || 'Deployment'}</td>
        <td><span className={`access-status-badge ${event.status === 'success' ? 'healthy' : 'warning'}`}>{event.status}</span></td>
        <td>{onSelect ? <span className="access-table-stack">{detailsSummary(event.details)}</span> : <details><summary>Event details</summary><pre>{JSON.stringify(event.details || {}, null, 2)}</pre></details>}</td>
      </tr>)}</tbody>
    </table>
    {!events.length && <div className="access-empty-state"><strong>{emptyMessage}</strong>{emptyHint && <span>{emptyHint}</span>}</div>}
    {footer}
  </div>
}

/**
 * End of a server-batched event list. Older events are appended to the same
 * scrolling table, so scrolling is the only way through the history.
 */
export function LoadOlderEvents({ loaded, hasMore, loading, error }: {
  loaded: number
  hasMore: boolean
  loading: boolean
  error?: string
  onLoad?: () => void
}) {
  if (!loaded) return null
  return <div className="access-load-older">
    {error && <span role="alert">{error}</span>}
    <span role="status">
      {loading
        ? 'Loading older events…'
        : hasMore
          ? `Showing ${loaded} matching event${loaded === 1 ? '' : 's'} · scroll for older`
          : `All ${loaded} matching event${loaded === 1 ? '' : 's'} loaded`}
    </span>
  </div>
}
