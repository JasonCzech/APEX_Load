import { useEffect, useRef, useState } from 'react'
import { request } from '../hooks/apiClient'
import type { JsonSuccessResponseBody } from '../types/generated/openapi'
import type { MonitorSource } from '../types/runMonitoring'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { useMonitoringEnabled } from './useMonitoringCapabilities'

type ManagementSource = JsonSuccessResponseBody<'handleMonitorSources', '200'>[number]
type Source = MonitorSource & Pick<ManagementSource, 'management_scope' | 'management_identity'>
interface Bindings { revision: number; sources: { source_id: string; required: boolean }[] }
const sourcesPath = (project: string) => `/projects/${encodeURIComponent(project)}/monitor-sources`

// The bindings' own revision guards the binding set; scenarioTag is the
// scenario baseline the surrounding editor loaded. A stale tag (412) hands the
// conflict to that editor, and a saved binding set lets it advance its
// baseline.
export function ScenarioMonitorBindings({ projectId, scenarioId, canEdit, scenarioTag, onSaved, onScenarioChanged, onDirtyChange }: { projectId: string; scenarioId: string; canEdit: boolean; scenarioTag?: string; onSaved?: () => void; onScenarioChanged?: () => void; onDirtyChange?: (dirty: boolean) => void }) {
  const enabled = useMonitoringEnabled(projectId)
  const [sources, setSources] = useState<Source[]>([])
  const [bindings, setBindings] = useState<Bindings>({ revision: 0, sources: [] })
  const [loadedBindingsJson, setLoadedBindingsJson] = useState<string | null>(null)
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)
  const onDirtyChangeRef = useRef(onDirtyChange)
  onDirtyChangeRef.current = onDirtyChange
  const operation = useRef<AbortController | undefined>(undefined)
  const saveButton = useRef<HTMLButtonElement>(null)
  const path = `/scenarios/${encodeURIComponent(scenarioId)}/monitor-bindings`
  useEffect(() => () => { onDirtyChangeRef.current?.(false) }, [])
  useEffect(() => {
    setLoadedBindingsJson(null)
    const c = new AbortController()
    if (enabled) void Promise.all([request<Source[]>(sourcesPath(projectId), { signal: c.signal }), request<Bindings>(path, { signal: c.signal })]).then(([s, b]) => { if (!c.signal.aborted) { setSources(s); setBindings(b); setLoadedBindingsJson(JSON.stringify(b.sources)) } }).catch(e => { if (!c.signal.aborted) setMessage(String(e)) })
    return () => { c.abort(); operation.current?.abort() }
  }, [enabled, projectId, path])
  useEffect(() => {
    const dirty = enabled && loadedBindingsJson !== null && JSON.stringify(bindings.sources) !== loadedBindingsJson
    onDirtyChangeRef.current?.(dirty)
  }, [bindings.sources, enabled, loadedBindingsJson])
  if (!enabled) return null
  const dirty = loadedBindingsJson !== null && JSON.stringify(bindings.sources) !== loadedBindingsJson
  // Returns to the address as it is when the link is followed (the builder's
  // address changes with its tab without re-rendering this editor).
  const monitoringHref = () => {
    const currentHash = typeof window !== 'undefined' ? window.location.hash : ''
    return preserveWorkspaceScopeHref(`#/monitoring?category=telemetry&returnTo=${encodeURIComponent(currentHash || '#/tests')}`, currentHash)
  }
  return <fieldset disabled={busy || !canEdit} aria-label="Scenario monitor bindings" data-scenario-field="run.monitor_bindings">
    <legend>Run-bound monitors</legend><p>Save bindings separately. Required sources block Start when their collection path is unavailable. Missing required evidence makes the final result inconclusive.</p>
    {message && <p role="status">{message}</p>}
    {loadedBindingsJson !== null && sources.length === 0 && (
      <p className="cell-muted">
        No monitor sources configured in this project yet.{' '}
        <a href={monitoringHref()} onClick={event => { event.currentTarget.href = monitoringHref() }}>Configure monitor sources</a>
      </p>
    )}
    {sources.map(source => { const binding = bindings.sources.find(b => b.source_id === source.id); return <div key={source.id}>
      <label className="scenario-monitor-bindings-option"><input type="checkbox" checked={!!binding} disabled={(!binding && bindings.sources.length >= 32) || (source.pack === 'appdynamics' && !binding)} onChange={e => setBindings({ ...bindings, sources: e.target.checked ? [...bindings.sources, { source_id: source.id, required: false }] : bindings.sources.filter(b => b.source_id !== source.id) })} /><span>{source.name} ({source.pack})</span></label>
      {binding && source.pack !== 'appdynamics' && <label className="scenario-monitor-bindings-option scenario-monitor-bindings-required"><input type="checkbox" checked={binding.required} onChange={e => setBindings({ ...bindings, sources: bindings.sources.map(b => b.source_id === source.id ? { ...b, required: e.target.checked } : b) })} /><span>Require {source.name} readiness</span></label>}
    </div> })}
    {canEdit && <button ref={saveButton} type="button" className="btn btn-primary btn-sm" onClick={() => { const c = new AbortController(); operation.current = c; setBusy(true); setMessage(''); void request<Bindings>(path, { method: 'PUT', signal: c.signal, ...(scenarioTag ? { headers: { 'If-Match': scenarioTag } } : {}), body: JSON.stringify(bindings) }).then(b => { if (!c.signal.aborted) { setBindings(b); setLoadedBindingsJson(JSON.stringify(b.sources)); setMessage('Monitor bindings saved.'); onSaved?.() } }).catch(e => { if (c.signal.aborted) return; if ((e as { status?: unknown } | null)?.status === 412) { setMessage('The scenario changed after this builder loaded it. Review the current scenario before saving bindings again.'); onScenarioChanged?.() } else setMessage(String(e)) }).finally(() => { if (!c.signal.aborted) setBusy(false) }) }}>Save monitor bindings</button>}
    {canEdit && dirty && <button type="button" className="btn btn-secondary btn-sm" onClick={() => { setBindings({ ...bindings, sources: JSON.parse(loadedBindingsJson) }); setMessage(''); saveButton.current?.focus() }}>Discard changes</button>}
  </fieldset>
}

export default ScenarioMonitorBindings
