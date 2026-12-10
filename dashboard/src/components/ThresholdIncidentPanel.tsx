import { useCallback, useEffect, useRef, useState } from 'react'
import { request } from '../hooks/apiClient'
import { settingsHref } from './settingsNavigation'
import { thresholdAlertMetricLabel } from '../thresholdAlerts'

import { incidentHealth, type Incident, type IncidentResponse, type IncidentHealth } from './thresholdIncidentModel'
import { formatDateTime } from '../utils/dateTime'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'

function buildIncidentLabelMap(incidents: Incident[]): Map<string, string> {
  const counts = new Map<string, number>()
  const bases = incidents.map(item => {
    const rawBase = `${item.test_name || item.test_id || ''} ${thresholdAlertMetricLabel(item.payload.metric || '')}`.trim()
    const base = rawBase || item.id || 'incident'
    counts.set(base, (counts.get(base) ?? 0) + 1)
    return { id: item.id, base }
  })
  return new Map(bases.map(({ id, base }) => [
    id,
    (counts.get(base) ?? 0) > 1 && base !== id ? `${base} (${id})` : base,
  ]))
}

function formatThresholdValue(value: number | undefined): string {
  if (value === undefined) return '—'
  if (!Number.isFinite(value)) return String(value)
  if (Number.isInteger(value)) return String(value)
  const abs = Math.abs(value)
  if (abs > 0 && abs < 0.01) return String(Number(value.toPrecision(2)))
  return String(Number(value.toFixed(2)))
}

function formatIncidentSeverity(severity: string): { label: string; tone: 'danger' | 'warning' | 'neutral' } {
  const normalized = severity.trim().toLowerCase()
  if (normalized === 'danger' || normalized === 'critical') return { label: 'Critical', tone: 'danger' }
  if (normalized === 'warning') return { label: 'Warning', tone: 'warning' }
  return {
    label: normalized ? normalized.replace(/^./, ch => ch.toUpperCase()) : 'Info',
    tone: 'neutral',
  }
}

export default function ThresholdIncidentPanel({ projectId, canManage, onSelectTest, onHealth, currentHash }: { projectId?: string; canManage: boolean; onSelectTest?: (id: string) => void; onHealth: (health: IncidentHealth) => void; currentHash?: string }) {
 const [data, setData] = useState<IncidentResponse | null>(null)
 const [error, setError] = useState<string | null>(null)
 const [busy, setBusy] = useState(false)
 const [ackBusy, setAckBusy] = useState<string | null>(null)
 const [ackError, setAckError] = useState<string | null>(null)
 const [status, setStatus] = useState('')
 const [severity, setSeverity] = useState('')
 const [query, setQuery] = useState('')
 const [search, setSearch] = useState('')
 const [sinceHours, setSinceHours] = useState('')
 const [offset, setOffset] = useState(0)
 const generation = useRef(0)
 const pending = useRef(false)
 const invalidate = useCallback(() => { generation.current++; pending.current = false }, [])
 const load = useCallback(async () => {
  if (!projectId || pending.current) return
  const current = generation.current
  pending.current = true; setBusy(true)
  const params = new URLSearchParams({ project_id: projectId, limit: '50', offset: String(offset) })
  if (status) params.set('status', status)
  if (severity) params.set('severity', severity)
  if (query) params.set('q', query)
  if (sinceHours) params.set('since', new Date(Date.now() - Number(sinceHours) * 3600_000).toISOString())
  try {
   const result = await request<IncidentResponse>(`/monitoring/threshold-incidents?${params}`, { timeoutMs: 4000 })
   if (current === generation.current) { setData(result); setError(null) }
  } catch (err) { if (current === generation.current) setError(err instanceof Error ? err.message : 'Unable to retrieve alert history.') }
  finally { if (current === generation.current) { pending.current = false; setBusy(false) } }
 }, [projectId, status, severity, query, offset, sinceHours])
 useEffect(() => {
  generation.current++; pending.current = false; setData(null); setError(null); setAckError(null); setAckBusy(null)
  void load()
  const refresh = () => { if (document.visibilityState === 'visible') void load() }
  const timer = window.setInterval(refresh, 5000)
  document.addEventListener('visibilitychange', refresh)
  return () => { invalidate(); window.clearInterval(timer); document.removeEventListener('visibilitychange', refresh) }
 }, [load, invalidate])
 useEffect(() => { const timer = window.setTimeout(() => { setOffset(0); setQuery(search.trim()) }, 300); return () => window.clearTimeout(timer) }, [search])
 useEffect(() => { onHealth(incidentHealth(data, error)) }, [data, error, onHealth])
 const health = incidentHealth(data, error)
 const incidentLabels = buildIncidentLabelMap(data?.incidents ?? [])
 const acknowledge = async (incident: Incident) => {
  let current = generation.current; setAckBusy(incident.id); setAckError(null)
  try {
   const saved = await request<Incident>(`/monitoring/threshold-incidents/${encodeURIComponent(incident.id)}/ack`, { method: 'PATCH', body: JSON.stringify({ acknowledged: !incident.acknowledged_at }) })
   if (generation.current !== current) return
   invalidate(); current = generation.current
   setData(value => value ? { ...value, incidents: value.incidents.map(item => item.id === saved.id ? saved : item) } : value)
   await load()
  } catch (err) { if (generation.current === current) setAckError(err instanceof Error ? err.message : 'Unable to acknowledge alert.') }
  finally { if (generation.current === current) setAckBusy(null) }
 }
  const incidentCount = data?.incidents.length ?? 0
  const rangeSummary = incidentCount > 0
    ? `Showing ${offset + 1}–${offset + incidentCount}`
    : '0 matching incidents'
  return <div className="monitor-body">
   <strong role="status">{projectId ? health.label : 'Select a project'}</strong>
   <p className="monitor-status-note">{health.summary}</p>
   {data && <p className="monitor-status-note">{data.global_policy_count} global policies enabled · Last evaluation: {data.last_evaluated_at ? formatDateTime(data.last_evaluated_at, { seconds: true }) : 'None received'}. History is shared across operators and retained across reloads.</p>}
   {error && <p role="alert">{error} Previously loaded incidents may be stale.</p>}
   {ackError && <p role="alert">{ackError}</p>}
   <div className="monitor-workflow-actions">
    {canManage && <a className="btn btn-secondary btn-sm" href={settingsHref('thresholds', currentHash)}>Configure policies</a>}
    <button type="button" className="btn btn-secondary btn-sm" disabled={busy || !projectId} onClick={() => void load()}>{busy ? 'Refreshing history…' : 'Refresh history'}</button>
   </div>
   <section className="monitor-incident-history" aria-labelledby="shared-sla-incident-history">
    <h3 id="shared-sla-incident-history">Shared SLA incident history</h3>
    <div className="monitor-incident-filters" role="search" aria-label="Filter SLA incidents">
     <label className="monitor-incident-filter-field" htmlFor="sla-incident-search"><span>Search incidents</span><input id="sla-incident-search" name="q" type="search" autoComplete="off" value={search} maxLength={200} onChange={event => setSearch(event.target.value)} placeholder="Test, transaction, or metric" /></label>
     <label className="monitor-incident-filter-field" htmlFor="sla-incident-status"><span>Incident status</span><select id="sla-incident-status" name="status" value={status} onChange={event => { setOffset(0); setStatus(event.target.value) }}><option value="">All statuses</option><option value="active">Active</option><option value="unacknowledged">Needs acknowledgement</option><option value="acknowledged">Acknowledged</option><option value="resolved">Resolved</option></select></label>
     <label className="monitor-incident-filter-field" htmlFor="sla-incident-severity"><span>Severity</span><select id="sla-incident-severity" name="severity" value={severity} onChange={event => { setOffset(0); setSeverity(event.target.value) }}><option value="">All severities</option><option value="danger">Danger</option><option value="warning">Warning</option></select></label>
     <label className="monitor-incident-filter-field" htmlFor="sla-incident-window"><span>Incident timeframe</span><select id="sla-incident-window" name="sinceHours" value={sinceHours} onChange={event => { setOffset(0); setSinceHours(event.target.value) }}><option value="">All history</option><option value="24">Last 24 hours</option><option value="168">Last 7 days</option><option value="720">Last 30 days</option></select></label>
    </div>
    {incidentCount > 0 ? (
     <div className="monitor-alert-history-scroll" tabIndex={0} role="region" aria-labelledby="shared-sla-incident-history">
      <div className="monitor-alert-history">{data!.incidents.map(incident => {
       const incidentLabel = incidentLabels.get(incident.id) || incident.id || 'incident'
       const severityBadge = formatIncidentSeverity(incident.severity)
       const metricTitle = thresholdAlertMetricLabel(incident.payload.metric || '')
       return <article key={incident.id} className="monitor-incident-item">
        <div className="monitor-incident-item-head">
         <div className="monitor-incident-item-title-group">
          <strong>{incident.test_name || incident.test_id}{metricTitle ? ` · ${metricTitle}` : ''}</strong>
          <div className="monitor-incident-pills">
           <span className={`monitor-incident-pill ${severityBadge.tone}`}>{severityBadge.label}</span>
           <span className={`monitor-incident-pill ${incident.active ? 'warning' : 'neutral'}`}>{incident.active ? 'Active breach' : 'Resolved'}</span>
           {incident.payload.action === 'stop_requested' && <span className="monitor-incident-pill danger">Auto-stop requested</span>}
          </div>
         </div>
         <div className="monitor-incident-item-actions">
          {onSelectTest && <a className="btn btn-secondary btn-sm" aria-label={`Open test for ${incidentLabel}`} href={preserveWorkspaceScopeHref(`#/test/${encodeURIComponent(incident.test_id)}`, currentHash || '')} onClick={event => { if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return; event.preventDefault(); onSelectTest(incident.test_id) }}>Open test</a>}
          {canManage && <button type="button" className="btn btn-secondary btn-sm" disabled={!!ackBusy} aria-label={`${incident.acknowledged_at ? 'Clear acknowledgement for' : 'Acknowledge'} ${incidentLabel}`} onClick={() => void acknowledge(incident)}>{ackBusy === incident.id ? 'Saving…' : incident.acknowledged_at ? 'Clear acknowledgement' : 'Acknowledge'}</button>}
         </div>
        </div>
        <div className="monitor-incident-item-meta">
         <span>{formatThresholdValue(incident.payload.value)} / threshold {formatThresholdValue(incident.payload.threshold)}{incident.payload.transaction ? ` · ${incident.payload.transaction}` : ''}</span>
         <span className="monitor-status-note">First observed {formatDateTime(incident.first_seen_at, { seconds: true })} · Last observed {formatDateTime(incident.last_seen_at, { seconds: true })}</span>
         {incident.acknowledged_at && <span className="monitor-status-note">Acknowledged by {incident.acknowledged_by} at {formatDateTime(incident.acknowledged_at, { seconds: true })}</span>}
        </div>
       </article>
      })}</div>
     </div>
    ) : (
     data?.incidents.length === 0 && <p className="monitor-status-note">No persisted incidents match these filters.</p>
    )}
    <div className="monitor-incident-pagination">
     <span className="monitor-status-note" role="status">{data ? rangeSummary : 'Loading incidents…'}</span>
     <div className="monitor-incident-pagination-controls">
      <button type="button" className="btn btn-secondary btn-sm" disabled={busy || offset === 0} onClick={() => setOffset(value => Math.max(0, value - 50))}>Newer incidents</button>
      <span>Page {offset / 50 + 1}</span>
      <button type="button" className="btn btn-secondary btn-sm" disabled={busy || !data || data.incidents.length < 50} onClick={() => setOffset(value => value + 50)}>Older incidents</button>
     </div>
    </div>
   </section>
  </div>
}
