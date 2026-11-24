import { useState } from 'react'
import type { ScriptDebugSavedRunHeader } from '../types/replay'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'
import {
  extractConcurrencyHeader,
  extractSingleUserHeader,
  formatSavedRunKindLabel,
  formatSavedRunOutcomeLabel,
} from './savedDebugRunModel'

export interface DebugSavedRunsProps {
  runs: readonly ScriptDebugSavedRunHeader[]
  loading?: boolean
  error?: string
  canEdit?: boolean
  activeRunId?: string | null
  openingRunId?: string | null
  deletingRunId?: string | null
  onOpenRun: (run: ScriptDebugSavedRunHeader) => Promise<void> | void
  onDeleteRun: (run: ScriptDebugSavedRunHeader) => Promise<void> | void
  onRefresh?: () => void
}

export default function DebugSavedRuns({
  runs,
  loading = false,
  error = '',
  canEdit = true,
  activeRunId = null,
  openingRunId = null,
  deletingRunId = null,
  onOpenRun,
  onDeleteRun,
  onRefresh,
}: DebugSavedRunsProps) {
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null)
  const [actionError, setActionError] = useState('')

  const handleOpen = async (run: ScriptDebugSavedRunHeader) => {
    setActionError('')
    try {
      await onOpenRun(run)
    } catch (err: unknown) {
      setActionError(err instanceof Error && err.message ? err.message : 'Failed to open saved run.')
    }
  }

  const handleConfirmDelete = async (run: ScriptDebugSavedRunHeader) => {
    setActionError('')
    try {
      await onDeleteRun(run)
      setConfirmDeleteId(null)
    } catch (err: unknown) {
      setActionError(err instanceof Error && err.message ? err.message : 'Failed to delete saved run.')
    }
  }

  return (
    <details className="debug-saved-runs" open={runs.length > 0 || Boolean(activeRunId)}>
      <summary>Saved runs ({runs.length})</summary>
      {!canEdit && (
        <p className="debug-saved-runs-viewer-note">
          Project editors can open or delete saved runs.
        </p>
      )}
      {onRefresh && (
        <div className="debug-saved-runs-header-bar">
          <span className="debug-saved-run-meta">Retained for 90 days</span>
          <button type="button" className="btn btn-ghost btn-sm" disabled={loading} onClick={onRefresh}>
            {loading ? 'Refreshing…' : 'Refresh'}
          </button>
        </div>
      )}
      {loading && runs.length === 0 && (
        <p className="debug-saved-runs-empty" role="status">Loading saved runs…</p>
      )}
      {error && (
        <p className="error-message" role="alert">{error}</p>
      )}
      {actionError && (
        <p className="error-message" role="alert">{actionError}</p>
      )}
      {!loading && !error && runs.length === 0 && (
        <p className="debug-saved-runs-empty">No saved debug runs for this script yet.</p>
      )}
      {runs.length > 0 && (
        <ul className="debug-saved-runs-list">
          {runs.map(run => {
            const singleHeader = run.mode === 'script_debug' ? extractSingleUserHeader(run.header) : null
            const concurrencyHeader = run.mode === 'concurrency' ? extractConcurrencyHeader(run.header) : null
            const outcomeLabel = formatSavedRunOutcomeLabel(run.outcome)
            const outcomeClass = outcomeLabel.toLowerCase()
            const isActive = activeRunId === run.id
            const isConfirming = confirmDeleteId === run.id
            const isBusy = openingRunId === run.id || deletingRunId === run.id
            const canOpenRow = canEdit && (run.mode === 'script_debug' || run.mode === 'concurrency')

            const metaParts = [formatDisplayDateTime(run.created_at, { milliseconds: false })]
            if (run.created_by) metaParts.push(run.created_by)
            if (singleHeader) {
              metaParts.push(`${singleHeader.passed_actions} passed, ${singleHeader.failed_actions} failed`)
              if (singleHeader.evidence_trimmed) metaParts.push('Trimmed')
            } else if (concurrencyHeader) {
              const errPct = concurrencyHeader.error_rate * 100
              const errLabel = errPct === 0
                ? '0% errors'
                : `${errPct < 0.1 ? errPct.toFixed(2) : errPct.toFixed(1)}% errors`
              metaParts.push(`${concurrencyHeader.iterations.toLocaleString()} iterations, ${errLabel}`)
              if (concurrencyHeader.evidence_trimmed) metaParts.push('Trimmed')
            }

            return (
              <li
                key={run.id}
                className="debug-saved-run-item"
                data-saved-run-id={run.id}
                data-active={isActive ? 'true' : undefined}
              >
                <div className="debug-saved-run-top">
                  <span className="debug-saved-run-name">{run.name}</span>
                  <div className="debug-saved-run-badges">
                    <span className="ux-type-chip">{formatSavedRunKindLabel(run)}</span>
                    <span className={`debug-saved-run-outcome outcome-${outcomeClass}`}>{outcomeLabel}</span>
                    {isActive && <span className="ux-type-chip">Opened</span>}
                  </div>
                </div>
                <p className="debug-saved-run-meta">{metaParts.join(' · ')}</p>
                {run.note && <p className="debug-saved-run-note">{run.note}</p>}
                {canEdit && (
                  <div className="debug-saved-run-actions">
                    {canOpenRow && (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        aria-label={`Open ${run.name}`}
                        disabled={isBusy}
                        onClick={() => { void handleOpen(run) }}
                      >
                        {openingRunId === run.id ? 'Opening…' : 'Open'}
                      </button>
                    )}
                    {isConfirming ? (
                      <div className="debug-saved-run-confirm" role="group" aria-label={`Confirm delete ${run.name}`}>
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          aria-label={`Confirm delete ${run.name}`}
                          disabled={deletingRunId === run.id}
                          onClick={() => { void handleConfirmDelete(run) }}
                        >
                          {deletingRunId === run.id ? 'Deleting…' : 'Confirm delete'}
                        </button>
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          disabled={deletingRunId === run.id}
                          onClick={() => setConfirmDeleteId(null)}
                        >
                          Cancel
                        </button>
                      </div>
                    ) : (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        aria-label={`Delete ${run.name}`}
                        disabled={isBusy}
                        onClick={() => {
                          setActionError('')
                          setConfirmDeleteId(run.id)
                        }}
                      >
                        Delete
                      </button>
                    )}
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </details>
  )
}
