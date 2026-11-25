import type {
  ScriptDebugConcurrencyOptions,
  ScriptDebugConcurrencyProgress,
  ScriptDebugSession,
} from '../types/replay'
import { formatConcurrencyClock } from './debugConcurrencyModel'
import './DebugConcurrencyStatusStrip.css'

export interface DebugConcurrencyStatusStripProps {
  session: ScriptDebugSession | null
  progress: ScriptDebugConcurrencyProgress | null
  config?: ScriptDebugConcurrencyOptions | null
  replaying: boolean
  onStop?: () => void
}

function formatPhaseLabel(phase: string | undefined, sessionStatus: string | undefined, replaying: boolean): string {
  const raw = phase || (!replaying ? sessionStatus : 'preparing') || 'preparing'
  switch (raw.toLowerCase()) {
    case 'preparing': return 'Preparing'
    case 'ramping': return 'Ramping'
    case 'steady': return 'Steady'
    case 'stopping': return 'Stopping'
    case 'finalizing': return 'Finalizing'
    case 'completed': return 'Completed'
    case 'stopped': return 'Stopped'
    case 'failed': return 'Failed'
    default: return raw.charAt(0).toUpperCase() + raw.slice(1)
  }
}

export default function DebugConcurrencyStatusStrip({
  session,
  progress,
  config,
  replaying,
  onStop,
}: DebugConcurrencyStatusStripProps) {
  const effectiveProgress = progress || session?.concurrency?.progress || null
  const summary = session?.concurrency?.summary
  const plannedVUsers = effectiveProgress?.planned_vusers ?? summary?.vusers.planned ?? config?.vusers ?? 0
  const activeVUsers = replaying ? (effectiveProgress?.active_vusers ?? 0) : 0
  const iterationsCompleted = effectiveProgress?.iterations_completed ?? summary?.iterations.completed ?? 0
  const requestFails = summary?.totals.request_failures ?? 0
  const initFails = summary?.vusers.init_failures ?? 0
  const txFails = summary?.totals.transaction_failures ?? 0
  const initErrorGroupFails = (summary?.error_groups || [])
    .filter(group => group.phase === 'init')
    .reduce((sum, group) => sum + group.count, 0)
  const otherErrorGroupFails = (summary?.error_groups || [])
    .filter(group => group.phase !== 'init')
    .reduce((sum, group) => sum + group.count, 0)
  // OnVUserInitFailed overlaps init-phase error groups (both count VUser init failures)
  // while remaining disjoint from action/request/transaction failures.
  const terminalFailures = Math.max(initFails, initErrorGroupFails) + Math.max(requestFails, txFails, otherErrorGroupFails)
  const failures = effectiveProgress?.failures ?? terminalFailures
  const elapsedMs = effectiveProgress?.elapsed_ms ?? summary?.elapsed_ms ?? 0
  const durationMs = effectiveProgress?.duration_ms
    ?? (config?.stop.mode === 'duration' && config.stop.duration_seconds ? config.stop.duration_seconds * 1000 : undefined)
  const phaseLabel = formatPhaseLabel(replaying ? effectiveProgress?.phase : session?.status, session?.status, replaying)
  const phaseClass = `phase-${phaseLabel.toLowerCase()}`
  const clockText = durationMs && durationMs > 0
    ? `${formatConcurrencyClock(elapsedMs)} of ${formatConcurrencyClock(durationMs)}`
    : formatConcurrencyClock(elapsedMs)
  const stopping = effectiveProgress?.phase === 'stopping'

  return (
    <div className="concurrency-status-strip" data-testid="concurrency-status-strip">
      <div className="concurrency-status-strip-main">
        <span className={`concurrency-status-phase ${phaseClass}`} role="status" aria-live="polite">{phaseLabel}</span>
        <span className="concurrency-status-metrics">
          {activeVUsers} of {plannedVUsers} VUsers active · {iterationsCompleted.toLocaleString()} {iterationsCompleted === 1 ? 'iteration' : 'iterations'} · {failures.toLocaleString()} {failures === 1 ? 'error' : 'errors'} · {clockText}
        </span>
        {effectiveProgress && (
          <span className="concurrency-status-rate">
            {effectiveProgress.requests.toLocaleString()} req · {effectiveProgress.requests_per_sec.toFixed(1)} req/s
          </span>
        )}
      </div>
      {replaying && onStop && (
        <div className="concurrency-status-strip-actions">
          <button
            type="button"
            className="btn btn-sm btn-danger"
            onClick={onStop}
            title={stopping ? 'Request immediate stop' : 'Gracefully stop multi-VUser run'}
          >
            {stopping ? 'Stop immediately' : 'Stop'}
          </button>
        </div>
      )}
    </div>
  )
}
