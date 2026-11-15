import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'
import { useApi } from '../hooks/useApi'
import type { SharedDataPool } from '../types/dataPools'
import type { ScriptDataSource } from '../types/scripts'
import { datasetPoolCSV } from './datasetPoolMoveModel'
import { dialogBackdropProps } from './dialogBackdropProps'
import { useEditorDialogRef } from './useEditorDialogRef'
import DialogLayer from './ux/DialogLayer'

export default function MoveDatasetToPoolDialog({
  source,
  projectId,
  hasForEachConsumer = false,
  onMoved,
  onClose,
}: {
  source: ScriptDataSource
  projectId: string
  hasForEachConsumer?: boolean
  /** Called once the pool exists and holds the rows. */
  onMoved: (pool: SharedDataPool) => void
  onClose: () => void
}) {
  const api = useApi()
  const titleId = useId()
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

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault()
    const trimmed = name.trim()
    if (busy || !trimmed) return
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
      onMoved(createdPool)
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
              <h3 id={titleId} className="panel-title">Move {source.name} to a data pool</h3>
              <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={safeClose}>
                Close
              </button>
            </div>
            <div className="editor-dialog-body">
              <p>
                Creates a data pool in this project with this dataset&apos;s {rows} rows and {columns.length}{' '}
                columns, then removes the dataset from the script. Steps keep reading{' '}
                <code>{`{{data.${source.name}.<column>}}`}</code>. Bind the alias{' '}
                <code>{source.name}</code> to the new data pool in each scenario that runs this script.
              </p>
              {hasForEachConsumer && (
                <p className="new-test-inline-note" role="status">
                  One or more <code>for_each</code> loops iterate <code>{source.name}</code>. Bind{' '}
                  <code>{source.name}</code> in each scenario that runs this script, or those loops will run no rows.
                </p>
              )}
              <label>
                Data pool name
                <input
                  value={name}
                  maxLength={120}
                  disabled={busy}
                  onChange={event => setName(event.target.value)}
                />
              </label>
              {error && <p role="alert">{error}</p>}
            </div>
            <div className="editor-dialog-footer">
              <button type="submit" className="btn btn-primary" disabled={busy || !name.trim()}>
                {busy ? 'Creating…' : 'Create data pool'}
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
