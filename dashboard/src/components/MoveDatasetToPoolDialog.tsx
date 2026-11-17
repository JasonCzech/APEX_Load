import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'
import { useApi } from '../hooks/useApi'
import type { SharedDataPool } from '../types/dataPools'
import type { ScriptDataSource } from '../types/scripts'
import { datasetPoolCSV } from './datasetPoolMoveModel'
import { dialogBackdropProps } from './dialogBackdropProps'
import { invalidateDataPools, useDataPools } from './useDataPools'
import { useEditorDialogRef } from './useEditorDialogRef'
import DialogLayer from './ux/DialogLayer'

/**
 * Moves a dataset's rows into a new project data pool and links the dataset
 * to it: steps and parameters keep reading the dataset by its name.
 */
export default function MoveDatasetToPoolDialog({
  source,
  projectId,
  onMoved,
  onLinkExisting,
  onClose,
}: {
  source: ScriptDataSource
  projectId: string
  /** Called once the data pool exists and holds the rows, with the columns it holds. */
  onMoved: (pool: SharedDataPool, columns: string[]) => void
  /** A data pool with the chosen name exists: link the dataset to it instead. */
  onLinkExisting?: (pool: SharedDataPool) => void
  onClose: () => void
}) {
  const api = useApi()
  const titleId = useId()
  const pools = useDataPools(projectId)
  const [name, setName] = useState(source.name)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const safeClose = () => {
    if (!busy) onClose()
  }
  const dialogRef = useEditorDialogRef(safeClose)

  const { columns, csv, rows } = useMemo(() => datasetPoolCSV(source), [source])
  const existing = pools.activePools.find(pool => pool.name.trim().toLowerCase() === name.trim().toLowerCase()) || null
  // The controller accepts a duplicate name, so the list must be known first.
  const listKnown = !pools.loading || pools.pools.length > 0
  const listFailed = Boolean(pools.error) && pools.pools.length === 0
  const canCreate = !busy && Boolean(name.trim()) && !existing && listKnown && !listFailed

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault()
    const trimmed = name.trim()
    if (!canCreate || !trimmed) return
    setBusy(true)
    setError('')
    let createdPool: SharedDataPool
    try {
      createdPool = await api.createDataPool({
        name: trimmed,
        project_id: projectId,
        columns,
      })
    } catch (cause) {
      if (mountedRef.current) {
        setError(cause instanceof Error ? cause.message : 'Failed to create data pool.')
        setBusy(false)
      }
      return
    }

    try {
      const file = new File([csv], `${source.name || trimmed}.csv`, { type: 'text/csv' })
      const importResult = await api.importDataPoolRows(createdPool.id, file, {
        mode: 'replace',
        delimiter: 'comma',
      })
      if (importResult.imported !== rows) {
        throw new Error(`Imported ${importResult.imported} of ${rows} rows.`)
      }
    } catch (cause) {
      let cleanupFailed = false
      try {
        await api.deleteDataPool(createdPool.id)
      } catch {
        cleanupFailed = true
      }
      // Lists show the data pool that stayed, so a retry sees its name taken.
      if (cleanupFailed) invalidateDataPools(projectId)
      if (mountedRef.current) {
        const message = cause instanceof Error ? cause.message : 'Failed to import rows.'
        setError(
          cleanupFailed
            ? `Failed to import rows (${message}), and the empty data pool "${trimmed}" could not be deleted automatically.`
            : `The data pool was not created: ${message}`,
        )
        setBusy(false)
      }
      return
    }

    if (mountedRef.current) {
      setBusy(false)
      onMoved(createdPool, columns)
    }
  }

  return (
    <DialogLayer>
      <div className="editor-dialog-backdrop" {...dialogBackdropProps(safeClose)}>
        <div
          ref={dialogRef}
          className="editor-dialog move-dataset-pool-dialog"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          aria-busy={busy}
        >
          <form onSubmit={event => void handleSubmit(event)}>
            <div className="editor-dialog-header">
              <h3 id={titleId} className="panel-title">Move the rows of {source.name} to a data pool</h3>
              <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={safeClose}>
                Close
              </button>
            </div>
            <div className="editor-dialog-body">
              <p>
                Creates a data pool in this project with these {rows} rows and {columns.length} columns, and links{' '}
                <code>{source.name}</code> to it. Steps and parameters keep reading <code>{source.name}</code> as they do
                now. After this, its rows are edited in Test data, and other scripts and scenarios in the project can use them.
              </p>
              <p className="new-test-inline-note">Everyone who can view this project can read and export a data pool&apos;s rows.</p>
              <label>
                Data pool name
                <input
                  value={name}
                  maxLength={120}
                  disabled={busy}
                  aria-invalid={Boolean(existing)}
                  onChange={event => setName(event.target.value)}
                />
              </label>
              {existing && (
                <p role="alert">
                  A data pool named {existing.name} already exists.{' '}
                  {onLinkExisting && (
                    <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => onLinkExisting(existing)}>
                      Link it instead
                    </button>
                  )}
                </p>
              )}
              {!listKnown && <p role="status">Checking the names of this project&apos;s data pools…</p>}
              {listFailed && (
                <p role="alert">
                  Could not check the names of this project&apos;s data pools, so a data pool cannot be created yet.{' '}
                  <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => void pools.refresh()}>Try again</button>
                </p>
              )}
              {error && <p role="alert">{error}</p>}
            </div>
            <div className="editor-dialog-footer">
              <button type="submit" className="btn btn-primary" disabled={!canCreate}>
                {busy ? 'Creating…' : 'Create data pool and link'}
              </button>
              <button type="button" className="btn btn-ghost" disabled={busy} onClick={safeClose}>
                Cancel
              </button>
            </div>
          </form>
        </div>
      </div>
    </DialogLayer>
  )
}
