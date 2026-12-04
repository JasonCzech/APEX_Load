import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import type { ControllerInstanceView, ControllerInstancesResponse } from '../types/system'
import { useApi } from '../hooks/useApi'
import { formatDateTime } from '../utils/dateTime'

interface ControllersPageProps {
  /** System administrators only; the controller enforces this as well. */
  canManage: boolean
}

function controllerRoleLabel(inst: ControllerInstanceView): string {
  if (inst.execution_slot === 0) return 'Primary'
  if (inst.execution_slot !== null && inst.execution_slot >= 1) return 'Worker'
  return 'Standby'
}

function controllerLoadScoreLabel(score: number): string {
  const clamped = Number.isFinite(score) ? Math.max(0, Math.min(1, score)) : 0
  return `${Math.round(clamped * 100)}%`
}

function controllerLoadSummary(inst: ControllerInstanceView): string {
  const parts: string[] = []
  const components = inst.load_components
  if (components) {
    if (typeof components.sessions === 'number') {
      parts.push(`sessions: ${controllerLoadScoreLabel(components.sessions)}`)
    }
    if (typeof components.metric_streams === 'number') {
      parts.push(`streams: ${controllerLoadScoreLabel(components.metric_streams)}`)
    }
    if (typeof components.websocket_clients === 'number') {
      parts.push(`ws: ${controllerLoadScoreLabel(components.websocket_clients)}`)
    }
  }
  return parts.length > 0 ? parts.join(' · ') : '—'
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

export default function ControllersPage({ canManage }: ControllersPageProps) {
  const { getControllerInstances } = useApi()
  const [data, setData] = useState<ControllerInstancesResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState('')
  const requestSeq = useRef(0)

  const refresh = useCallback(async () => {
    if (!canManage) return
    const seq = ++requestSeq.current
    setLoading(true)
    setLoadError('')
    try {
      const response = await getControllerInstances()
      if (seq !== requestSeq.current) return
      setData(response)
    } catch (error) {
      if (seq !== requestSeq.current) return
      setLoadError(errorMessage(error))
    } finally {
      if (seq === requestSeq.current) {
        setLoading(false)
      }
    }
  }, [canManage, getControllerInstances])

  useEffect(() => {
    if (!canManage) return
    void refresh()
  }, [canManage, refresh])

  const controllers = useMemo(() => data?.controllers ?? [], [data])
  const summary = useMemo(() => {
    let primary = 0
    let workers = 0
    let standby = 0
    let saturated = 0
    for (const inst of controllers) {
      if (inst.execution_slot === 0) primary++
      else if (inst.execution_slot !== null && inst.execution_slot >= 1) workers++
      else standby++
      if (inst.state === 'saturated') saturated++
    }
    return { total: controllers.length, primary, workers, standby, saturated }
  }, [controllers])

  if (!canManage) {
    return (
      <p className="settings-notice" role="status">
        Only system administrators can view live controller instances.
      </p>
    )
  }

  return (
    <section className="settings-controllers" aria-label="Controller instances">
      <div className="settings-controllers-toolbar" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '0.75rem', marginBottom: '0.75rem', flexWrap: 'wrap' }}>
        <p className="setting-desc" style={{ margin: 0 }}>
          {data
            ? `${summary.total} live ${summary.total === 1 ? 'controller' : 'controllers'} (${summary.primary} primary, ${summary.workers} worker, ${summary.standby} standby${summary.saturated ? `, ${summary.saturated} saturated` : ''}) · Updated ${formatDateTime(data.generated_at)}`
            : 'Live controller instances, execution slots, state, and load telemetry.'}
        </p>
        <button
          type="button"
          className="btn btn-secondary"
          disabled={loading}
          onClick={() => void refresh()}
        >
          {loading ? 'Refreshing…' : 'Refresh controllers'}
        </button>
      </div>

      {loadError && (
        <p className="settings-error-inline" role="alert">
          Could not load controller instances: {loadError}
        </p>
      )}

      {!data && loading && (
        <p className="settings-notice" role="status" aria-live="polite">
          Loading controller instances…
        </p>
      )}

      {data && controllers.length === 0 && !loadError && (
        <p className="settings-notice" role="status">
          No live controller instances are registered yet.
        </p>
      )}

      {controllers.length > 0 && (
        <div className="settings-table-wrap" style={{ overflowX: 'auto' }}>
          <table className="settings-table">
            <thead>
              <tr>
                <th scope="col">Instance ID</th>
                <th scope="col">Role</th>
                <th scope="col">Slot</th>
                <th scope="col">State</th>
                <th scope="col">Load</th>
                <th scope="col">Activity</th>
                <th scope="col">Wrapping key</th>
                <th scope="col">Internal address</th>
                <th scope="col">Build</th>
                <th scope="col">Heartbeat</th>
              </tr>
            </thead>
            <tbody>
              {controllers.map(inst => (
                <tr key={inst.id}>
                  <td><code>{inst.id}</code></td>
                  <td>{controllerRoleLabel(inst)}</td>
                  <td>{inst.execution_slot === null || inst.execution_slot === undefined ? '—' : inst.execution_slot}</td>
                  <td>{inst.state || '—'}</td>
                  <td>{controllerLoadScoreLabel(inst.load_score)}</td>
                  <td>{controllerLoadSummary(inst)}</td>
                  <td>{inst.wrapping_key_status || '—'}</td>
                  <td><code>{inst.internal_addr || '—'}</code></td>
                  <td>{inst.build_version || '—'}{inst.build_commit ? ` (${inst.build_commit.slice(0, 7)})` : ''}</td>
                  <td>{inst.heartbeat_at ? formatDateTime(inst.heartbeat_at) : '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
