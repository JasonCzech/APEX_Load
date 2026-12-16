import { useEffect, useMemo, useRef, useState } from 'react'
import { formatThresholdAlertSummary, thresholdAlertMetricLabel, type ThresholdAlertEntry } from '../thresholdAlerts'
import type { RunEventCategory, RunEventItem, RunEventStreamSnapshot } from './runEventStreamModel'

export interface RunEventStreamPanelProps {
  runId?: string
  stream: RunEventStreamSnapshot
  compact?: boolean
  onAcknowledgeAlert?: (key: string) => void
  onAcknowledgeAllAlerts?: () => void
  onInspectError?: (errorId: string) => void
  onViewInfrastructure?: () => void
  onViewMetricSlas?: () => void
  onOpenAdjustRun?: () => void
  onOpenTestNotes?: () => void
}

const FILTER_TABS: Array<{ id: 'all' | RunEventCategory; label: string }> = [
  { id: 'all', label: 'All' },
  { id: 'alert', label: 'Alerts' },
  { id: 'error', label: 'Errors' },
  { id: 'infra', label: 'Infra' },
  { id: 'change', label: 'Changes' },
]

function actionLabel(item: RunEventItem): string | null {
  if (!item.action) return null
  switch (item.action.kind) {
    case 'ack_alert':
      return 'Ack'
    case 'inspect_error':
      return 'Inspect evidence'
    case 'view_infrastructure':
      return 'View infrastructure'
    case 'view_metric_slas':
      return 'View SLAs'
    case 'adjust_run':
      return 'Adjust run'
    case 'open_notes':
      return 'View notes'
  }
}

export default function RunEventStreamPanel({
  runId,
  stream,
  compact = false,
  onAcknowledgeAlert,
  onAcknowledgeAllAlerts,
  onInspectError,
  onViewInfrastructure,
  onViewMetricSlas,
  onOpenAdjustRun,
  onOpenTestNotes,
}: RunEventStreamPanelProps) {
  const [filter, setFilter] = useState<'all' | RunEventCategory>('all')
  const [userScrolled, setUserScrolled] = useState(false)
  const [unseenCount, setUnseenCount] = useState(0)
  const [liveAnnouncement, setLiveAnnouncement] = useState('')
  const feedRef = useRef<HTMLDivElement | null>(null)
  const prevRunIdRef = useRef(runId)
  const announcedForRunRef = useRef(runId)
  const latestStreamTopIdRef = useRef<string | undefined>(stream.items[0]?.id)
  latestStreamTopIdRef.current = stream.items[0]?.id
  const prevScopeKeyRef = useRef<string>(`${runId ?? ''}:all`)
  const prevTopItemIdRef = useRef<string | undefined>(stream.items[0]?.id)
  const announcedAlertKeysRef = useRef<Set<string>>(new Set())

  useEffect(() => {
    if (prevRunIdRef.current === runId) return
    prevRunIdRef.current = runId
    setFilter('all')
    setUserScrolled(false)
    setUnseenCount(0)
    setLiveAnnouncement('')
    prevScopeKeyRef.current = `${runId ?? ''}:all`
    prevTopItemIdRef.current = latestStreamTopIdRef.current
    announcedAlertKeysRef.current.clear()
    if (feedRef.current) feedRef.current.scrollTop = 0
  }, [runId])

  const visibleItems = useMemo(
    () => (filter === 'all' ? stream.items : stream.items.filter(item => item.category === filter)),
    [filter, stream.items],
  )

  const scopeKey = `${runId ?? ''}:${filter}`
  const latestTopId = visibleItems[0]?.id
  useEffect(() => {
    if (prevScopeKeyRef.current !== scopeKey) {
      prevScopeKeyRef.current = scopeKey
      prevTopItemIdRef.current = latestTopId
      return
    }
    if (latestTopId && latestTopId !== prevTopItemIdRef.current) {
      const prevIndex = prevTopItemIdRef.current
        ? visibleItems.findIndex(item => item.id === prevTopItemIdRef.current)
        : -1
      const delta = prevIndex > 0 ? prevIndex : 1
      prevTopItemIdRef.current = latestTopId
      if (userScrolled) {
        setUnseenCount(count => count + delta)
      }
    }
  }, [latestTopId, scopeKey, userScrolled, visibleItems])

  // Announce newly raised unacknowledged breaches once per onset/re-breach in an effect so StrictMode double-renders never suppress announcements.
  useEffect(() => {
    if (announcedForRunRef.current !== runId) {
      announcedForRunRef.current = runId
      announcedAlertKeysRef.current.clear()
    }
    const activeTokens = new Set(stream.pinnedAlerts.map(alert => `${alert.key}:${alert.occurrences}`))
    for (const token of Array.from(announcedAlertKeysRef.current)) {
      if (!activeTokens.has(token)) {
        announcedAlertKeysRef.current.delete(token)
      }
    }
    const fresh: ThresholdAlertEntry[] = []
    for (const alert of stream.pinnedAlerts) {
      const token = `${alert.key}:${alert.occurrences}`
      if (!announcedAlertKeysRef.current.has(token)) {
        announcedAlertKeysRef.current.add(token)
        fresh.push(alert)
      }
    }
    if (fresh.length > 0) {
      setLiveAnnouncement(fresh.map(formatThresholdAlertSummary).join('. '))
    }
  }, [runId, stream.pinnedAlerts])

  const jumpToLatest = () => {
    if (feedRef.current) feedRef.current.scrollTop = 0
    setUserScrolled(false)
    setUnseenCount(0)
  }

  const triggerAction = (item: RunEventItem) => {
    if (!item.action) return
    switch (item.action.kind) {
      case 'ack_alert':
        onAcknowledgeAlert?.(item.action.alertKey)
        break
      case 'inspect_error':
        onInspectError?.(item.action.errorId)
        break
      case 'view_infrastructure':
        onViewInfrastructure?.()
        break
      case 'view_metric_slas':
        onViewMetricSlas?.()
        break
      case 'adjust_run':
        onOpenAdjustRun?.()
        break
      case 'open_notes':
        onOpenTestNotes?.()
        break
    }
  }

  return (
    <section
      className={`command-panel command-event-stream-panel${compact ? ' compact' : ''}`}
      aria-label="Run event stream"
    >
      <div className="command-panel-header command-event-stream-header">
        <div>
          <h3>Run event stream</h3>
          <p>
            {stream.unacknowledgedAlertCount > 0
              ? `${stream.unacknowledgedAlertCount} active threshold alert${stream.unacknowledgedAlertCount === 1 ? '' : 's'} awaiting acknowledgement.`
              : 'Live SLA transitions, anomalies, error onsets, infrastructure pressure, and run changes.'}
          </p>
        </div>
        <div className="command-event-stream-header-actions">
          {onAcknowledgeAllAlerts && stream.unacknowledgedAlertCount > 1 && (
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              onClick={onAcknowledgeAllAlerts}
            >
              Ack all
            </button>
          )}
          {onOpenTestNotes && (
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              onClick={onOpenTestNotes}
            >
              Add note
            </button>
          )}
        </div>
      </div>

      <div className="command-event-stream-filters" role="group" aria-label="Filter run events">
        {FILTER_TABS.map(tab => {
          const count = stream.counts[tab.id]
          const active = filter === tab.id
          return (
            <button
              key={tab.id}
              type="button"
              className={`command-event-filter-chip${active ? ' active' : ''}`}
              aria-pressed={active}
              onClick={() => {
                const nextVisible = tab.id === 'all'
                  ? stream.items
                  : stream.items.filter(item => item.category === tab.id)
                prevTopItemIdRef.current = nextVisible[0]?.id
                if (feedRef.current) feedRef.current.scrollTop = 0
                setUserScrolled(false)
                setFilter(tab.id)
                setUnseenCount(0)
              }}
            >
              <span>{tab.label}</span>
              <span className="command-event-filter-count">{count}</span>
            </button>
          )
        })}
      </div>

      {stream.pinnedAlerts.length > 0 && (
        <div className="command-event-pinned-alerts" role="region" aria-label="Unacknowledged threshold alerts">
          {stream.pinnedAlerts.map(alert => {
            const metricLabel = thresholdAlertMetricLabel(alert.metric)
            return (
              <div
                key={alert.key}
                className={`command-event-pinned-row ${alert.action === 'stop_requested' ? 'danger' : 'warning'}`}
              >
                <div className="command-event-pinned-copy">
                  <div className="command-event-title-line">
                    <span className="command-event-badge">
                      {alert.action === 'stop_requested' ? 'Auto-stop' : alert.action === 'advisory' ? 'Anomaly' : 'Active breach'}
                      {alert.occurrences > 1 ? ` · ×${alert.occurrences}` : ''}
                    </span>
                    <strong>{formatThresholdAlertSummary(alert)}</strong>
                  </div>
                </div>
                {onAcknowledgeAlert && (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    aria-label={`Ack ${metricLabel} alert`}
                    onClick={() => onAcknowledgeAlert(alert.key)}
                  >
                    Ack
                  </button>
                )}
              </div>
            )
          })}
        </div>
      )}

      <div
        ref={feedRef}
        className="command-event-stream-feed"
        onScroll={event => {
          const scrolled = event.currentTarget.scrollTop > 24
          setUserScrolled(scrolled)
          if (!scrolled) setUnseenCount(0)
        }}
      >
        {visibleItems.length === 0 ? (
          <div className="command-event-stream-empty">
            <strong>No matching run events yet</strong>
            <span>Threshold transitions, anomalies, error signatures, infrastructure pressure, and runtime changes will stream here.</span>
          </div>
        ) : (
          <ul className="command-event-stream-list">
            {visibleItems.map(item => {
              const label = actionLabel(item)
              const canRunAction = Boolean(
                item.action
                && ((item.action.kind === 'ack_alert' && onAcknowledgeAlert)
                  || (item.action.kind === 'inspect_error' && onInspectError)
                  || (item.action.kind === 'view_infrastructure' && onViewInfrastructure)
                  || (item.action.kind === 'view_metric_slas' && onViewMetricSlas)
                  || (item.action.kind === 'adjust_run' && onOpenAdjustRun)
                  || (item.action.kind === 'open_notes' && onOpenTestNotes)),
              )
              return (
                <li
                  key={item.id}
                  className={`command-event-row ${item.severity}${item.acknowledged ? ' acknowledged' : ''}`}
                >
                  <div className="command-event-time">
                    {item.elapsedLabel && <span className="command-event-elapsed">{item.elapsedLabel}</span>}
                    <time>{item.wallTime}</time>
                  </div>
                  <div className="command-event-body">
                    <div className="command-event-meta">
                      {item.badge && <span className={`command-event-badge ${item.severity}`}>{item.badge}</span>}
                      {item.occurrences && item.occurrences > 1 && (
                        <span className="command-event-occurrences">×{item.occurrences}</span>
                      )}
                      <strong className="command-event-title">{item.title}</strong>
                    </div>
                    {item.detail && <p className="command-event-detail">{item.detail}</p>}
                  </div>
                  {canRunAction && label && item.action && (
                    <div className="command-event-action">
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        aria-label={item.action.kind === 'ack_alert' ? item.action.label : `${label}: ${item.title}`}
                        onClick={() => triggerAction(item)}
                      >
                        {label}
                      </button>
                    </div>
                  )}
                </li>
              )
            })}
          </ul>
        )}
        {userScrolled && unseenCount > 0 && (
          <div className="command-event-jump-bar">
            <button type="button" className="btn btn-sm btn-secondary" onClick={jumpToLatest}>
              Jump to latest ({unseenCount})
            </button>
          </div>
        )}
      </div>

      <p className="sr-only" role="status">{liveAnnouncement}</p>
    </section>
  )
}
