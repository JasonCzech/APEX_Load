import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'

import { useModalDialog } from '../hooks/useModalDialog'
import type { DataPoolCommitRequest, DataPoolCommitResponse, DataPoolScriptImpact } from '../types/dataPools'
import { getErrorMessage } from '../utils/errorUtils'
import DialogLayer from './ux/DialogLayer'
import type { DataPoolEditSummary } from './useDataPoolEditSession'

export interface DataPoolCommitDialogProps {
  open: boolean
  poolId: string
  poolName: string
  summary: DataPoolEditSummary
  clientImpact: DataPoolScriptImpact
  conflictImpact?: DataPoolScriptImpact | null
  busy: boolean
  error: string
  onDryRun: () => Promise<DataPoolCommitResponse | null>
  onConfirm: (options: {
    mode: 'replace' | 'copy'
    targetName: string
    targetDescription: string
    allowBreakingScriptImpact: boolean
  }) => Promise<boolean>
  onCancel: () => void
}

/**
 * Confirmation dialog for staged data pool edits: previews linked-script
 * impact from the server and lets the operator replace the existing pool or
 * save a copy under a new name.
 */
export default function DataPoolCommitDialog({
  open,
  poolId,
  poolName,
  summary,
  clientImpact,
  conflictImpact,
  busy,
  error,
  onDryRun,
  onConfirm,
  onCancel,
}: DataPoolCommitDialogProps) {
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const cancelButtonRef = useRef<HTMLButtonElement | null>(null)
  const titleId = useId()
  const descriptionId = useId()
  useModalDialog({ dialogRef, enabled: open, initialFocusRef: cancelButtonRef, onClose: onCancel })

  const [mode, setMode] = useState<'replace' | 'copy'>(() => (clientImpact.breaking ? 'copy' : 'replace'))
  const [targetName, setTargetName] = useState(() => `${poolName} copy`)
  const [targetDescription, setTargetDescription] = useState('')
  const [acknowledgeBreaking, setAcknowledgeBreaking] = useState(false)
  const [serverImpact, setServerImpact] = useState<DataPoolScriptImpact | null>(null)
  const [previewLoading, setPreviewLoading] = useState(open)
  const [dryRunError, setDryRunError] = useState('')
  const [retryNonce, setRetryNonce] = useState(0)
  const userChoseModeRef = useRef(false)
  const wasOpenRef = useRef(false)
  const prevPoolIdRef = useRef(poolId)
  const clientBreakingRef = useRef(clientImpact.breaking)
  clientBreakingRef.current = clientImpact.breaking

  const onDryRunRef = useRef(onDryRun)
  onDryRunRef.current = onDryRun

  // Reset dialog fields synchronously before paint so the browser never exposes a
  // stale Render-1 radio selection before passive dry-run effects run.
  useLayoutEffect(() => {
    if (!open) {
      wasOpenRef.current = false
      prevPoolIdRef.current = poolId
      setPreviewLoading(false)
      return
    }
    const openedNow = !wasOpenRef.current || prevPoolIdRef.current !== poolId
    wasOpenRef.current = true
    prevPoolIdRef.current = poolId
    if (openedNow) {
      userChoseModeRef.current = false
      setTargetName(`${poolName} copy`)
      setTargetDescription('')
      setAcknowledgeBreaking(false)
      setServerImpact(null)
      setDryRunError('')
      setMode(clientBreakingRef.current ? 'copy' : 'replace')
      setPreviewLoading(true)
    }
  }, [open, poolId, poolName])

  useEffect(() => {
    if (!open) return
    setDryRunError('')
    let cancelled = false
    setPreviewLoading(true)
    void onDryRunRef.current()
      .then(result => {
        if (cancelled) return
        if (result?.script_impact) {
          setServerImpact(result.script_impact)
          if (!userChoseModeRef.current) {
            setMode(result.script_impact.breaking ? 'copy' : 'replace')
          }
        }
      })
      .catch((cause: unknown) => {
        if (!cancelled) {
          setDryRunError(getErrorMessage(cause, 'Unable to verify linked-script impact before saving'))
        }
      })
      .finally(() => {
        if (!cancelled) setPreviewLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [open, poolId, retryNonce])

  useEffect(() => {
    if (!open) setRetryNonce(0)
  }, [open])

  if (!open) return null

  const impact = conflictImpact ?? serverImpact ?? clientImpact
  const changeParts: string[] = []
  if (summary.editedRowCount > 0) changeParts.push(`${summary.editedRowCount} edited ${summary.editedRowCount === 1 ? 'row' : 'rows'}`)
  if (summary.addedRowCount > 0) changeParts.push(`${summary.addedRowCount} added ${summary.addedRowCount === 1 ? 'row' : 'rows'}`)
  if (summary.deletedRowCount > 0) changeParts.push(`${summary.deletedRowCount} deleted ${summary.deletedRowCount === 1 ? 'row' : 'rows'}`)
  if (summary.addedColumns.length > 0) changeParts.push(`${summary.addedColumns.length} added ${summary.addedColumns.length === 1 ? 'column' : 'columns'}`)
  if (summary.removedColumns.length > 0) changeParts.push(`${summary.removedColumns.length} removed ${summary.removedColumns.length === 1 ? 'column' : 'columns'}`)

  const confirmDisabled =
    busy ||
    previewLoading ||
    (mode === 'copy'
      ? !targetName.trim()
      : (Boolean(dryRunError) || (impact.breaking && !acknowledgeBreaking)))

  return (
    <DialogLayer>
      <div
        className="modal-overlay"
        role="presentation"
        onPointerDown={event => {
          if (event.target === event.currentTarget && !busy) onCancel()
        }}
      >
        <div
          ref={dialogRef}
          className="modal"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          aria-describedby={descriptionId}
        >
          <div className="modal-header">
            <h3 id={titleId}>Save data pool changes</h3>
            <button type="button" className="btn btn-secondary btn-sm" disabled={busy} onClick={onCancel} aria-label="Close dialog">Close</button>
          </div>
          <div className="monitor-body" id={descriptionId}>
            <p>
              Staged edits to <strong>{poolName}</strong>: {changeParts.join(', ') || 'no changes'}.
            </p>
            {previewLoading && <p className="setting-desc" role="status">Checking linked script impact…</p>}
            {dryRunError && (
              <div className="new-test-inline-note" role="alert">
                <span>{dryRunError}</span>{' '}
                <button type="button" className="btn btn-sm btn-ghost" disabled={busy || previewLoading} onClick={() => setRetryNonce(n => n + 1)}>
                  Retry check
                </button>
              </div>
            )}
            {impact.linked_script_count > 0 && !impact.breaking && impact.affected_scripts.length === 0 && (
              <p className="setting-desc">
                All {impact.linked_script_count} linked {impact.linked_script_count === 1 ? 'script remains' : 'scripts remain'} compatible with these changes.
              </p>
            )}
            {impact.affected_scripts.length > 0 && (
              <div className="new-test-inline-note" role={impact.breaking ? 'alert' : 'status'}>
                <strong>
                  {impact.breaking
                    ? 'Replacing the existing table will break linked scripts:'
                    : 'Archived linked scripts have missing or empty columns:'}
                </strong>
                <ul style={{ margin: '6px 0 0 18px' }}>
                  {impact.affected_scripts.map(item => (
                    <li key={`${item.script_id}:${item.dataset}`}>
                      <strong>{item.script_name}</strong> (as {item.dataset}{item.archived ? ', archived' : ''}): {(item.problems || []).join(' ')}
                    </li>
                  ))}
                </ul>
              </div>
            )}

            <fieldset style={{ display: 'grid', gap: 10, border: 0, padding: 0, margin: '8px 0' }} disabled={busy}>
              <legend className="setting-label">How would you like to save?</legend>
              <label style={{ display: 'flex', alignItems: 'flex-start', gap: 8 }}>
                <input
                  type="radio"
                  name="commit-mode"
                  checked={mode === 'replace'}
                  onChange={() => { userChoseModeRef.current = true; setMode('replace') }}
                />
                <span>
                  <strong>Replace existing data pool</strong>
                  <span className="setting-desc" style={{ display: 'block' }}>
                    Updates &ldquo;{poolName}&rdquo; in place for future test runs.
                  </span>
                </span>
              </label>
              <label style={{ display: 'flex', alignItems: 'flex-start', gap: 8 }}>
                <input
                  type="radio"
                  name="commit-mode"
                  checked={mode === 'copy'}
                  onChange={() => { userChoseModeRef.current = true; setMode('copy') }}
                />
                <span>
                  <strong>Create a copy with a new name</strong>
                  <span className="setting-desc" style={{ display: 'block' }}>
                    Leaves &ldquo;{poolName}&rdquo; and its linked scripts untouched.
                  </span>
                </span>
              </label>
            </fieldset>

            {mode === 'replace' && impact.breaking && (
              <label style={{ display: 'flex', alignItems: 'center', gap: 8, marginTop: 4 }}>
                <input
                  type="checkbox"
                  checked={acknowledgeBreaking}
                  disabled={busy}
                  onChange={event => setAcknowledgeBreaking(event.target.checked)}
                />
                <span>Replace anyway and update linked scripts afterward</span>
              </label>
            )}

            {mode === 'copy' && (
              <div style={{ display: 'grid', gap: 8, marginTop: 6 }}>
                <label style={{ display: 'grid', gap: 4 }}>
                  <span className="setting-label">New data pool name</span>
                  <input
                    className="settings-input"
                    value={targetName}
                    maxLength={256}
                    disabled={busy}
                    onChange={event => setTargetName(event.target.value)}
                    placeholder="Enter new data pool name"
                  />
                </label>
                <label style={{ display: 'grid', gap: 4 }}>
                  <span className="setting-label">Description (optional)</span>
                  <input
                    className="settings-input"
                    value={targetDescription}
                    maxLength={1024}
                    disabled={busy}
                    onChange={event => setTargetDescription(event.target.value)}
                    placeholder="Optional description"
                  />
                </label>
              </div>
            )}

            {error && <p className="settings-error-inline" role="alert">{error}</p>}

            <div className="settings-inline-actions" style={{ marginTop: 12 }}>
              <button ref={cancelButtonRef} className="btn btn-secondary" type="button" disabled={busy} onClick={onCancel}>Cancel</button>
              <button
                className={mode === 'replace' && impact.breaking ? 'btn btn-danger' : 'btn btn-primary'}
                type="button"
                disabled={confirmDisabled}
                onClick={() => void onConfirm({
                  mode,
                  targetName: targetName.trim(),
                  targetDescription: targetDescription.trim(),
                  allowBreakingScriptImpact: mode === 'replace' && impact.breaking && acknowledgeBreaking,
                })}
              >
                {busy ? 'Saving…' : mode === 'copy' ? 'Create copy' : 'Replace existing data pool'}
              </button>
            </div>
          </div>
        </div>
      </div>
    </DialogLayer>
  )
}

export type { DataPoolCommitRequest }
