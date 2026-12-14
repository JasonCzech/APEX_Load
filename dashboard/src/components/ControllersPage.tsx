import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import type {
  ControllerInstanceView,
  ControllerInstancesResponse,
  ControllerScaleStateView,
} from '../types/system'
import type { DashboardControllerScalingSettings, DashboardSystemSettings } from '../types/settings'
import { useApi } from '../hooks/useApi'
import { METRIC_LABELS, metricHeader, type MetricLabelId } from '../metricLabels'
import { formatDateTime } from '../utils/dateTime'
import { confirmAction } from './ux/confirmAction'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import Notice from './ux/Notice'

const DEFAULT_CONTROLLER_SCALING: DashboardControllerScalingSettings = {
  placement_threshold: 0.75,
  scale_out_threshold: 0.80,
  release_hysteresis: 0.10,
  max_active_metric_streams_per_slot: 64,
  max_hosted_sessions_per_slot: 32,
  scale_out_cooldown_seconds: 60,
  scale_in_cooldown_seconds: 300,
}

const MAX_CONTROLLER_CAPACITY_UNIT = 1_000_000
const CONTROLLER_POLL_INTERVAL_MS = 5000

const CONTROLLER_COMPONENT_METRICS: ReadonlyArray<{
  key: keyof NonNullable<ControllerInstanceView['load_components']>
  metricId: MetricLabelId
}> = [
  { key: 'cpu', metricId: 'controllerCpu' },
  { key: 'heap', metricId: 'controllerMemory' },
  { key: 'db_pool_wait', metricId: 'controllerDbPool' },
  { key: 'fanout_lag', metricId: 'controllerFanoutLag' },
  { key: 'websocket_clients', metricId: 'controllerWebsocketClients' },
  { key: 'metric_streams', metricId: 'controllerMetricStreams' },
  { key: 'sessions', metricId: 'controllerSessions' },
]

const LIVE_EVENT_FLAG_LABELS = {
  publishFailing: 'Live events: publishing to other controllers is failing',
  notSubscribed: 'Live events: not receiving other controllers\' events',
} as const

const CONTROLLER_STATE_LABELS: Record<string, string> = {
  accepting: 'Accepting',
  saturated: 'Saturated',
  draining: 'Draining',
  recovering: 'Recovering',
  retiring: 'Retiring',
  standby: 'Standby',
  degraded: 'Degraded',
}

const WRAPPING_KEY_STATUS_LABELS: Record<string, string> = {
  healthy: 'Healthy',
  unconfigured: 'Unconfigured',
  mismatch: 'Mismatch',
  unavailable: 'Unavailable',
}

interface ScalingFormDraft {
  maxSlots: string
  standbys: string
  placementThreshold: string
  scaleOutThreshold: string
  releaseHysteresis: string
  maxStreamsPerSlot: string
  maxSessionsPerSlot: string
  scaleOutCooldownSeconds: string
  scaleInCooldownSeconds: string
}

function scalingDraftFromSettings(cs?: DashboardControllerScalingSettings): ScalingFormDraft {
  const merged = { ...DEFAULT_CONTROLLER_SCALING, ...cs }
  return {
    maxSlots: merged.max_slots ? String(merged.max_slots) : '',
    standbys: merged.standbys !== undefined && merged.standbys !== null ? String(merged.standbys) : '',
    placementThreshold: String(merged.placement_threshold),
    scaleOutThreshold: String(merged.scale_out_threshold),
    releaseHysteresis: String(merged.release_hysteresis),
    maxStreamsPerSlot: String(merged.max_active_metric_streams_per_slot),
    maxSessionsPerSlot: String(merged.max_hosted_sessions_per_slot),
    scaleOutCooldownSeconds: String(merged.scale_out_cooldown_seconds),
    scaleInCooldownSeconds: String(merged.scale_in_cooldown_seconds),
  }
}

function scalingDraftsEqual(left: ScalingFormDraft | null, right: ScalingFormDraft | null): boolean {
  if (!left || !right) return left === right
  return (
    left.maxSlots === right.maxSlots
    && left.standbys === right.standbys
    && left.placementThreshold === right.placementThreshold
    && left.scaleOutThreshold === right.scaleOutThreshold
    && left.releaseHysteresis === right.releaseHysteresis
    && left.maxStreamsPerSlot === right.maxStreamsPerSlot
    && left.maxSessionsPerSlot === right.maxSessionsPerSlot
    && left.scaleOutCooldownSeconds === right.scaleOutCooldownSeconds
    && left.scaleInCooldownSeconds === right.scaleInCooldownSeconds
  )
}

function parseFiniteNumber(raw: string): number | null {
  const trimmed = raw.trim()
  if (trimmed === '') return null
  const value = Number(trimmed)
  return Number.isFinite(value) ? value : null
}

function validateAndBuildScalingPayload(draft: ScalingFormDraft): { payload?: DashboardControllerScalingSettings; error?: string } {
  const placementThreshold = parseFiniteNumber(draft.placementThreshold)
  if (placementThreshold === null || !(placementThreshold > 0 && placementThreshold <= 1)) {
    return { error: 'Placement threshold must be > 0 and <= 1.' }
  }
  const scaleOutThreshold = parseFiniteNumber(draft.scaleOutThreshold)
  if (scaleOutThreshold === null || !(scaleOutThreshold >= placementThreshold && scaleOutThreshold <= 1)) {
    return { error: 'Scale-out threshold must be >= placement threshold and <= 1.' }
  }
  const releaseHysteresis = parseFiniteNumber(draft.releaseHysteresis)
  if (releaseHysteresis === null || !(releaseHysteresis >= 0.01 && releaseHysteresis < placementThreshold)) {
    return { error: 'Release hysteresis must be >= 0.01 and < placement threshold.' }
  }
  const maxStreamsPerSlot = parseFiniteNumber(draft.maxStreamsPerSlot)
  if (
    maxStreamsPerSlot === null ||
    !Number.isInteger(maxStreamsPerSlot) ||
    maxStreamsPerSlot < 1 ||
    maxStreamsPerSlot > MAX_CONTROLLER_CAPACITY_UNIT
  ) {
    return { error: `Max metric streams per slot must be an integer between 1 and ${MAX_CONTROLLER_CAPACITY_UNIT}.` }
  }
  const maxSessionsPerSlot = parseFiniteNumber(draft.maxSessionsPerSlot)
  if (
    maxSessionsPerSlot === null ||
    !Number.isInteger(maxSessionsPerSlot) ||
    maxSessionsPerSlot < 1 ||
    maxSessionsPerSlot > MAX_CONTROLLER_CAPACITY_UNIT
  ) {
    return { error: `Max hosted sessions per slot must be an integer between 1 and ${MAX_CONTROLLER_CAPACITY_UNIT}.` }
  }
  const scaleOutCooldownSeconds = parseFiniteNumber(draft.scaleOutCooldownSeconds)
  if (
    scaleOutCooldownSeconds === null ||
    !Number.isInteger(scaleOutCooldownSeconds) ||
    scaleOutCooldownSeconds < 0 ||
    scaleOutCooldownSeconds > 86400
  ) {
    return { error: 'Scale-out cooldown must be an integer between 0 and 86400 seconds.' }
  }
  const scaleInCooldownSeconds = parseFiniteNumber(draft.scaleInCooldownSeconds)
  if (
    scaleInCooldownSeconds === null ||
    !Number.isInteger(scaleInCooldownSeconds) ||
    scaleInCooldownSeconds < 0 ||
    scaleInCooldownSeconds > 86400
  ) {
    return { error: 'Scale-in cooldown must be an integer between 0 and 86400 seconds.' }
  }
  const payload: DashboardControllerScalingSettings = {
    placement_threshold: placementThreshold,
    scale_out_threshold: scaleOutThreshold,
    release_hysteresis: releaseHysteresis,
    max_active_metric_streams_per_slot: maxStreamsPerSlot,
    max_hosted_sessions_per_slot: maxSessionsPerSlot,
    scale_out_cooldown_seconds: scaleOutCooldownSeconds,
    scale_in_cooldown_seconds: scaleInCooldownSeconds,
  }
  if (draft.maxSlots.trim() !== '') {
    const maxSlots = parseFiniteNumber(draft.maxSlots)
    if (maxSlots === null || !Number.isInteger(maxSlots) || maxSlots < 1 || maxSlots > 64) {
      return { error: 'Max slots must be an integer between 1 and 64.' }
    }
    payload.max_slots = maxSlots
  }
  if (draft.standbys.trim() !== '') {
    const standbys = parseFiniteNumber(draft.standbys)
    if (standbys === null || !Number.isInteger(standbys) || standbys < 0 || standbys > 64) {
      return { error: 'Standbys must be an integer between 0 and 64.' }
    }
    payload.standbys = standbys
  }
  return { payload }
}

interface ControllersPageProps {
  /** System administrators only; the controller enforces this as well. */
  canManage: boolean
}

function controllerRoleLabel(inst: ControllerInstanceView): string {
  if (inst.execution_slot === 0) return 'Primary'
  if (inst.execution_slot !== null && inst.execution_slot >= 1) return 'Worker'
  return 'Standby'
}

function formatEnumStatus(raw: string | undefined, labels: Record<string, string>): string {
  const key = (raw ?? '').trim().toLowerCase()
  if (!key) return '—'
  if (labels[key]) return labels[key]
  return key.replace(/[_-]+/g, ' ').replace(/\b[a-z]/g, ch => ch.toUpperCase())
}

function formatPercentRatio(value: number): string {
  const clamped = Number.isFinite(value) ? Math.max(0, Math.min(1, value)) : 0
  return `${Math.round(clamped * 100)}${METRIC_LABELS.controllerLoadScore.unit}`
}

function controllerLoadSummary(inst: ControllerInstanceView): string {
  const components = inst.load_components
  if (!components) return '—'
  const parts: string[] = []
  for (const { key, metricId } of CONTROLLER_COMPONENT_METRICS) {
    const val = components[key]
    if (typeof val === 'number') {
      const { label, unit } = METRIC_LABELS[metricId]
      const clamped = Number.isFinite(val) ? Math.max(0, Math.min(1, val)) : 0
      parts.push(`${label}: ${Math.round(clamped * 100)}${unit}`)
    }
  }
  // Live-event fan-out health flags (1/0), not ratios: only a problem is shown.
  if (components.fanout_publish_failing === 1) {
    parts.push(LIVE_EVENT_FLAG_LABELS.publishFailing)
  }
  if (components.fanout_subscribed === 0) {
    parts.push(LIVE_EVENT_FLAG_LABELS.notSubscribed)
  }
  return parts.length > 0 ? parts.join(' · ') : '—'
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

export default function ControllersPage({ canManage }: ControllersPageProps) {
  const api = useApi() as ReturnType<typeof useApi> | undefined
  const getControllerInstances = api?.getControllerInstances
  const drainControllerSlot = api?.drainControllerSlot
  const resumeControllerSlot = api?.resumeControllerSlot
  const getSystemSettings = api?.getSystemSettings
  const updateSystemSettings = api?.updateSystemSettings

  const [data, setData] = useState<ControllerInstancesResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [slotActionBusy, setSlotActionBusy] = useState<number | null>(null)
  const [slotActionNotice, setSlotActionNotice] = useState('')
  const [slotActionError, setSlotActionError] = useState('')
  const [loadedSettings, setLoadedSettings] = useState<DashboardSystemSettings | null>(null)
  const [scalingDraft, setScalingDraft] = useState<ScalingFormDraft | null>(null)
  const [scalingLoadError, setScalingLoadError] = useState('')
  const [savingScaling, setSavingScaling] = useState(false)
  const [scalingNotice, setScalingNotice] = useState('')
  const [scalingError, setScalingError] = useState('')
  const requestSeq = useRef(0)
  const pollSeq = useRef(0)

  const serverScalingDraft = useMemo(
    () => (loadedSettings ? scalingDraftFromSettings(loadedSettings.controller_scaling) : null),
    [loadedSettings],
  )
  const isScalingDirty = useMemo(
    () => Boolean(scalingDraft && serverScalingDraft && !scalingDraftsEqual(scalingDraft, serverScalingDraft)),
    [scalingDraft, serverScalingDraft],
  )
  const isScalingDirtyRef = useRef(false)
  isScalingDirtyRef.current = isScalingDirty

  const refresh = useCallback(async () => {
    if (!canManage || typeof getControllerInstances !== 'function') return
    const seq = ++requestSeq.current
    pollSeq.current += 1
    setLoading(true)
    setLoadError('')
    setScalingLoadError('')
    try {
      const response = await getControllerInstances()
      if (seq !== requestSeq.current) return
      setData(response)
      if (typeof getSystemSettings === 'function') {
        try {
          const settings = await getSystemSettings()
          if (seq !== requestSeq.current) return
          // While the scaling draft has unsaved edits, keep the settings it
          // was based on: the save compares them with a fresh read to catch a
          // change made elsewhere, which a refresh here would hide.
          if (settings && !isScalingDirtyRef.current) {
            setLoadedSettings(settings)
            setScalingDraft(scalingDraftFromSettings(settings.controller_scaling))
          }
        } catch (error) {
          if (seq !== requestSeq.current) return
          setScalingLoadError(errorMessage(error))
        }
      }
    } catch (error) {
      if (seq !== requestSeq.current) return
      setLoadError(errorMessage(error))
    } finally {
      if (seq === requestSeq.current) {
        setLoading(false)
      }
    }
  }, [canManage, getControllerInstances, getSystemSettings])

  const pollControllers = useCallback(async () => {
    if (!canManage || typeof getControllerInstances !== 'function') return
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
    const seq = ++pollSeq.current
    const manualSeq = requestSeq.current
    try {
      const response = await getControllerInstances()
      if (seq !== pollSeq.current || manualSeq !== requestSeq.current) return
      setData(response)
      setLoadError('')
    } catch {
      // Background polling preserves the last good view on transient hiccups;
      // manual refresh surfaces errors directly.
    }
  }, [canManage, getControllerInstances])

  useEffect(() => {
    if (!canManage) return
    void refresh()
  }, [canManage, refresh])

  useEffect(() => {
    if (!canManage || typeof getControllerInstances !== 'function') return
    const intervalId = window.setInterval(() => {
      void pollControllers()
    }, CONTROLLER_POLL_INTERVAL_MS)
    return () => window.clearInterval(intervalId)
  }, [canManage, getControllerInstances, pollControllers])

  const controllers = useMemo(() => data?.controllers ?? [], [data])
  const scaleState: ControllerScaleStateView | undefined = data?.scale_state
  const scaleOutActive = Boolean(data?.scale_out_enabled ?? data?.scale_state)

  const summary = useMemo(() => {
    let primary = 0
    let workers = 0
    let standby = 0
    let saturated = 0
    let draining = 0
    let recovering = 0
    let retiring = 0
    for (const inst of controllers) {
      if (inst.execution_slot === 0) primary++
      else if (inst.execution_slot !== null && inst.execution_slot >= 1) workers++
      else standby++
      if (inst.state === 'saturated') saturated++
      if (inst.state === 'draining') draining++
      if (inst.state === 'recovering') recovering++
      if (inst.state === 'retiring') retiring++
    }
    return { total: controllers.length, primary, workers, standby, saturated, draining, recovering, retiring }
  }, [controllers])

  const handleDrainOrResume = useCallback(async (slot: number, resume: boolean) => {
    const fn = resume ? resumeControllerSlot : drainControllerSlot
    if (typeof fn !== 'function') return
    if (!resume) {
      const confirmed = await confirmAction(
        `New runs and interactive sessions will stop routing to slot ${slot}, while existing work finishes cleanly.`,
        {
          title: `Drain slot ${slot}`,
          confirmLabel: `Drain slot ${slot}`,
          destructive: true,
        },
      )
      if (!confirmed) return
    }
    setSlotActionBusy(slot)
    setSlotActionNotice('')
    setSlotActionError('')
    try {
      const nextState = await fn(slot)
      setData(prev => (prev ? { ...prev, scale_state: nextState } : prev))
      setSlotActionNotice(resume ? `Slot ${slot} resumed for new runs and sessions.` : `Slot ${slot} marked draining; existing work will finish cleanly.`)
      await refresh()
    } catch (error) {
      setSlotActionError(error instanceof Error ? error.message : String(error))
    } finally {
      setSlotActionBusy(null)
    }
  }, [drainControllerSlot, refresh, resumeControllerSlot])

  const handleSaveScaling = useCallback(async (event: React.FormEvent) => {
    event.preventDefault()
    if (!scaleOutActive || !scalingDraft || !loadedSettings || typeof updateSystemSettings !== 'function') return
    const { payload, error: validationError } = validateAndBuildScalingPayload(scalingDraft)
    if (!payload) {
      setScalingNotice('')
      setScalingError(validationError ?? 'Invalid controller scaling configuration.')
      return
    }
    setSavingScaling(true)
    setScalingNotice('')
    setScalingError('')
    try {
      // Save only the scaling section: start from the current settings (and
      // their revision) so edits made elsewhere since this page loaded are kept.
      // If that read fails, the loaded copy's revision still stops a stale save.
      let current: DashboardSystemSettings | null | undefined = null
      if (typeof getSystemSettings === 'function') {
        current = await getSystemSettings().catch(() => null)
      }
      // Someone else changed the scaling policy since this page loaded: do not
      // overwrite it with this page's older draft.
      if (current && JSON.stringify(current.controller_scaling ?? null) !== JSON.stringify(loadedSettings.controller_scaling ?? null)) {
        setLoadedSettings(current)
        setScalingError('The controller scaling policy was changed elsewhere since this page loaded. Review the current values, then save again.')
        return
      }
      const saved = await updateSystemSettings({ ...(current ?? loadedSettings), controller_scaling: payload })
      if (saved) {
        setLoadedSettings(saved)
        setScalingDraft(scalingDraftFromSettings(saved.controller_scaling ?? payload))
      } else {
        setScalingDraft(scalingDraftFromSettings(payload))
      }
      isScalingDirtyRef.current = false
      setScalingNotice('Controller scaling policy saved.')
      await refresh()
    } catch (error) {
      setScalingError(error instanceof Error ? error.message : String(error))
    } finally {
      setSavingScaling(false)
    }
  }, [getSystemSettings, loadedSettings, refresh, scaleOutActive, scalingDraft, updateSystemSettings])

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
            ? `${summary.total} live ${summary.total === 1 ? 'controller' : 'controllers'} (${summary.primary} primary, ${summary.workers} worker, ${summary.standby} standby${summary.saturated ? `, ${summary.saturated} saturated` : ''}${summary.draining ? `, ${summary.draining} draining` : ''}${summary.recovering ? `, ${summary.recovering} recovering` : ''}${summary.retiring ? `, ${summary.retiring} retiring` : ''}) · Updated ${formatDateTime(data.generated_at)}`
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

      {scaleState && (
        <div className="settings-subsection" style={{ marginBottom: '0.85rem', padding: '0.75rem 1rem', borderRadius: '0.5rem', border: '1px solid var(--border-subtle, #334155)' }}>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '1rem', alignItems: 'center', justifyContent: 'space-between' }}>
            <div>
              <strong>Fleet target:</strong> {scaleState.desired_slots} / {scaleState.max_slots} active slots ·{' '}
              {scaleState.desired_replicas} desired replicas ({scaleState.standbys} standby{scaleState.standbys === 1 ? '' : 's'})
              {scaleState.held_desired_replicas > 0 ? ` · Hold floor: ${scaleState.held_desired_replicas}` : ''}
              {scaleState.retiring_instance_id ? ` · Retiring pod: ${scaleState.retiring_instance_id}` : ''}
            </div>
            {(scaleState.draining_slots?.length > 0 || scaleState.manual_drain_slots?.length > 0 || scaleState.retired_slots?.length > 0) && (
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.5rem', alignItems: 'center' }}>
                {scaleState.manual_drain_slots?.map(slot => (
                  <button
                    key={`resume-manual-${slot}`}
                    type="button"
                    className="btn btn-secondary btn-sm"
                    disabled={slotActionBusy === slot}
                    onClick={() => void handleDrainOrResume(slot, true)}
                  >
                    {slotActionBusy === slot ? 'Resuming…' : `Resume slot ${slot}`}
                  </button>
                ))}
                {scaleState.draining_slots?.length > 0 && (
                  <span className="setting-desc">Auto-draining: {scaleState.draining_slots.join(', ')}</span>
                )}
                {scaleState.retired_slots?.length > 0 && (
                  <span className="setting-desc">Retired: {scaleState.retired_slots.join(', ')}</span>
                )}
              </div>
            )}
          </div>
        </div>
      )}

      {slotActionNotice && (
        <p className="settings-notice" role="status" style={{ marginBottom: '0.5rem' }}>
          {slotActionNotice}
        </p>
      )}
      {slotActionError && (
        <p className="settings-error-inline" role="alert" style={{ marginBottom: '0.5rem' }}>
          {slotActionError}
        </p>
      )}

      {loadError && (
        <p className="settings-error-inline" role="alert">
          Could not load controller instances: {loadError}
        </p>
      )}

      {!data && loading && (
        <LoadingState what="controller instances" inline className="settings-notice" />
      )}

      {data && controllers.length === 0 && !loadError && (
        <EmptyState
          title="No live controller instances yet."
          hint="Controllers appear here once they start and register with the metadata store."
          compact
        />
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
                <th scope="col">{metricHeader('controllerLoadScore')}</th>
                <th scope="col">Activity</th>
                <th scope="col">Wrapping key</th>
                <th scope="col">Internal address</th>
                <th scope="col">Build</th>
                <th scope="col">Heartbeat</th>
                <th scope="col">Actions</th>
              </tr>
            </thead>
            <tbody>
              {controllers.map(inst => {
                const slot = inst.execution_slot
                const isWorker = slot !== null && slot !== undefined && slot >= 1
                const isManualDraining = isWorker && Boolean(scaleState?.manual_drain_slots?.includes(slot))
                const isAutoDraining = isWorker && !isManualDraining && Boolean(
                  scaleState?.draining_slots?.includes(slot) ||
                  inst.state === 'draining',
                )
                return (
                  <tr key={inst.id}>
                    <td><code>{inst.id}</code></td>
                    <td>{controllerRoleLabel(inst)}</td>
                    <td>{slot === null || slot === undefined ? '—' : slot}</td>
                    <td>{formatEnumStatus(inst.state, CONTROLLER_STATE_LABELS)}</td>
                    <td>{formatPercentRatio(inst.load_score)}</td>
                    <td>{controllerLoadSummary(inst)}</td>
                    <td>{formatEnumStatus(inst.wrapping_key_status, WRAPPING_KEY_STATUS_LABELS)}</td>
                    <td><code>{inst.internal_addr || '—'}</code></td>
                    <td>{inst.build_version || '—'}{inst.build_commit ? ` (${inst.build_commit.slice(0, 7)})` : ''}</td>
                    <td>{inst.heartbeat_at ? formatDateTime(inst.heartbeat_at) : '—'}</td>
                    <td>
                      {isWorker && isAutoDraining ? (
                        <span className="setting-desc">Auto-draining</span>
                      ) : isWorker && typeof drainControllerSlot === 'function' && typeof resumeControllerSlot === 'function' ? (
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          disabled={slotActionBusy === slot}
                          onClick={() => void handleDrainOrResume(slot, isManualDraining)}
                        >
                          {slotActionBusy === slot
                            ? (isManualDraining ? 'Resuming…' : 'Draining…')
                            : (isManualDraining ? `Resume slot ${slot}` : `Drain slot ${slot}`)}
                        </button>
                      ) : '—'}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}

      {scalingLoadError && (
        <p className="settings-error-inline" role="alert" style={{ marginTop: '0.75rem' }}>
          Could not load controller scaling settings: {scalingLoadError}
        </p>
      )}

      {scalingDraft && typeof updateSystemSettings === 'function' && (
        <form noValidate onSubmit={event => void handleSaveScaling(event)} className="settings-subsection" style={{ marginTop: '1.25rem' }}>
          <h3 style={{ marginTop: 0, marginBottom: '0.5rem', fontSize: '0.95rem' }}>Controller autoscaling &amp; capacity thresholds</h3>
          {data !== null && !scaleOutActive && (
            <Notice tone="info" className="settings-notice" title="Multi-controller scale-out is disabled">
              Enable <code>APEXLOAD_CONTROLLER_SCALE_OUT</code> on the controller deployment to activate worker slots and autoscaling thresholds.
            </Notice>
          )}
          {data !== null && scaleOutActive && data.autoscaling_enabled === false && (
            <Notice tone="info" className="settings-notice" title="Fixed-replica scale-out mode">
              Controller autoscaling is disabled (<code>APEXLOAD_CONTROLLER_AUTOSCALING=false</code>); replica count stays fixed while placement and drain controls remain active.
            </Notice>
          )}
          <fieldset disabled={data !== null && !scaleOutActive} style={{ border: 0, padding: 0, margin: 0 }}>
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(170px, 1fr))', gap: '0.75rem' }}>
              <label className="setting-field">
                <span>Max slots</span>
                <input
                  type="number"
                  min={1}
                  max={64}
                  placeholder="Default (env)"
                  value={scalingDraft.maxSlots}
                  onChange={e => setScalingDraft({ ...scalingDraft, maxSlots: e.target.value })}
                />
              </label>
              <label className="setting-field">
                <span>Standbys</span>
                <input
                  type="number"
                  min={0}
                  max={64}
                  placeholder="Default (env)"
                  value={scalingDraft.standbys}
                  onChange={e => setScalingDraft({ ...scalingDraft, standbys: e.target.value })}
                />
              </label>
              <label className="setting-field">
                <span>Placement threshold</span>
                <input
                  type="number"
                  step="0.01"
                  min={0.01}
                  max={1}
                  value={scalingDraft.placementThreshold}
                  onChange={e => setScalingDraft({ ...scalingDraft, placementThreshold: e.target.value })}
                />
              </label>
              <label className="setting-field">
                <span>Scale-out threshold</span>
                <input
                  type="number"
                  step="0.01"
                  min={0.01}
                  max={1}
                  value={scalingDraft.scaleOutThreshold}
                  onChange={e => setScalingDraft({ ...scalingDraft, scaleOutThreshold: e.target.value })}
                />
              </label>
              <label className="setting-field">
                <span>Release hysteresis</span>
                <input
                  type="number"
                  step="0.01"
                  min={0.01}
                  max={0.99}
                  value={scalingDraft.releaseHysteresis}
                  onChange={e => setScalingDraft({ ...scalingDraft, releaseHysteresis: e.target.value })}
                />
              </label>
              <label className="setting-field">
                <span>Max metric streams / slot</span>
                <input
                  type="number"
                  min={1}
                  max={MAX_CONTROLLER_CAPACITY_UNIT}
                  value={scalingDraft.maxStreamsPerSlot}
                  onChange={e => setScalingDraft({ ...scalingDraft, maxStreamsPerSlot: e.target.value })}
                />
              </label>
              <label className="setting-field">
                <span>Max hosted sessions / slot</span>
                <input
                  type="number"
                  min={1}
                  max={MAX_CONTROLLER_CAPACITY_UNIT}
                  value={scalingDraft.maxSessionsPerSlot}
                  onChange={e => setScalingDraft({ ...scalingDraft, maxSessionsPerSlot: e.target.value })}
                />
              </label>
              <label className="setting-field">
                <span>Scale-out cooldown (s)</span>
                <input
                  type="number"
                  min={0}
                  max={86400}
                  value={scalingDraft.scaleOutCooldownSeconds}
                  onChange={e => setScalingDraft({ ...scalingDraft, scaleOutCooldownSeconds: e.target.value })}
                />
              </label>
              <label className="setting-field">
                <span>Scale-in cooldown (s)</span>
                <input
                  type="number"
                  min={0}
                  max={86400}
                  value={scalingDraft.scaleInCooldownSeconds}
                  onChange={e => setScalingDraft({ ...scalingDraft, scaleInCooldownSeconds: e.target.value })}
                />
              </label>
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: '0.75rem', marginTop: '0.75rem', flexWrap: 'wrap' }}>
              <button type="submit" className="btn btn-primary btn-sm" disabled={savingScaling || (data !== null && !scaleOutActive)}>
                {savingScaling ? 'Saving…' : 'Save scaling settings'}
              </button>
              {isScalingDirty && serverScalingDraft && (
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  disabled={savingScaling}
                  onClick={() => {
                    setScalingDraft(serverScalingDraft)
                    setScalingError('')
                    setScalingNotice('')
                  }}
                >
                  Reset changes
                </button>
              )}
              {scalingNotice && <span className="setting-desc" role="status">{scalingNotice}</span>}
              {scalingError && <span className="settings-error-inline" role="alert">{scalingError}</span>}
            </div>
          </fieldset>
        </form>
      )}
    </section>
  )
}
