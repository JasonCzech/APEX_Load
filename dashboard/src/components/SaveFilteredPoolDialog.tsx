import { useId, useLayoutEffect, useRef, useState } from 'react'

import { useModalDialog } from '../hooks/useModalDialog'
import type { DataPoolFilterQueryInput } from '../types/dataPools'
import { groupThousands } from '../utils/numberFormat'
import DialogLayer from './ux/DialogLayer'

export interface SaveFilteredPoolDialogProps {
  open: boolean
  sourceName: string
  matchedCount: number
  countNote?: string
  filterQuery: DataPoolFilterQueryInput
  allowDescription?: boolean
  busy: boolean
  submitDisabled?: boolean
  error: string
  onSave: (name: string, description: string) => Promise<boolean>
  onCancel: () => void
}

/** Saves the currently filtered (and sorted) dataset view into a new data pool. */
export default function SaveFilteredPoolDialog({
  open,
  sourceName,
  matchedCount,
  countNote,
  filterQuery,
  allowDescription = true,
  busy,
  submitDisabled = false,
  error,
  onSave,
  onCancel,
}: SaveFilteredPoolDialogProps) {
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const cancelButtonRef = useRef<HTMLButtonElement | null>(null)
  const titleId = useId()
  const descriptionId = useId()
  useModalDialog({ dialogRef, enabled: open, initialFocusRef: cancelButtonRef, onClose: onCancel })

  const [name, setName] = useState(() => `${sourceName} (filtered)`)
  const [description, setDescription] = useState('')
  const wasOpenRef = useRef(false)

  // Apply default copy name before paint so callers never see an empty Render-1 input.
  useLayoutEffect(() => {
    if (!open) {
      wasOpenRef.current = false
      return
    }
    if (!wasOpenRef.current) {
      wasOpenRef.current = true
      setName(`${sourceName} (filtered)`)
      setDescription('')
    }
  }, [open, sourceName])

  if (!open) return null

  const activeFilters: string[] = []
  if (filterQuery.search?.trim()) {
    activeFilters.push(
      filterQuery.search_column
        ? `${filterQuery.search_column} contains "${filterQuery.search.trim()}"`
        : `search "${filterQuery.search.trim()}"`,
    )
  }
  for (const [col, vals] of Object.entries(filterQuery.column_filters ?? {})) {
    if (vals.length > 0) {
      activeFilters.push(`${col}: ${vals.map(v => (v === '' ? '(Blank)' : v)).join(', ')}`)
    }
  }
  if (filterQuery.sort) {
    activeFilters.push(`sorted by ${filterQuery.sort} (${filterQuery.order || 'asc'})`)
  }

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
            <h3 id={titleId}>Save filtered as data pool</h3>
            <button type="button" className="btn btn-secondary btn-sm" disabled={busy} onClick={onCancel} aria-label="Close dialog">Close</button>
          </div>
          <div className="monitor-body" id={descriptionId}>
            <p>
              {countNote
                ? <>Creates a new data pool from all matching rows in <strong>{sourceName}</strong> ({groupThousands(matchedCount)} matching in the loaded preview). The existing dataset is unchanged.</>
                : <>Creates a new data pool with the {groupThousands(matchedCount)} matching {matchedCount === 1 ? 'row' : 'rows'} from <strong>{sourceName}</strong>. The existing dataset is unchanged.</>}
            </p>
            {countNote && <p className="setting-desc">{countNote}</p>}
            {activeFilters.length > 0 && (
              <p className="setting-desc">Active selection: {activeFilters.join(' · ')}</p>
            )}
            <div style={{ display: 'grid', gap: 8, marginTop: 8 }}>
              <label style={{ display: 'grid', gap: 4 }}>
                <span className="setting-label">New data pool name</span>
                <input
                  className="settings-input"
                  value={name}
                  maxLength={256}
                  disabled={busy}
                  onChange={event => setName(event.target.value)}
                  placeholder="Enter new data pool name"
                />
              </label>
              {allowDescription && (
                <label style={{ display: 'grid', gap: 4 }}>
                  <span className="setting-label">Description (optional)</span>
                  <input
                    className="settings-input"
                    value={description}
                    maxLength={1024}
                    disabled={busy}
                    onChange={event => setDescription(event.target.value)}
                    placeholder="Optional description"
                  />
                </label>
              )}
            </div>
            {error && <p className="settings-error-inline" role="alert">{error}</p>}
            <div className="settings-inline-actions" style={{ marginTop: 12 }}>
              <button ref={cancelButtonRef} className="btn btn-secondary" type="button" disabled={busy} onClick={onCancel}>Cancel</button>
              <button
                className="btn btn-primary"
                type="button"
                disabled={busy || submitDisabled || !name.trim()}
                onClick={() => void onSave(name.trim(), description.trim())}
              >
                {busy ? 'Saving…' : 'Create filtered data pool'}
              </button>
            </div>
          </div>
        </div>
      </div>
    </DialogLayer>
  )
}
