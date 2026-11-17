import { useEffect, useId, useRef, useState, type FormEvent } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { ScriptDataSource } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { dialogBackdropProps } from './dialogBackdropProps'
import { sampleDataPoolColumns } from './dataPoolColumnSample'
import { invalidateDataPools } from './useDataPools'
import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import { useEditorDialogRef } from './useEditorDialogRef'
import DialogLayer from './ux/DialogLayer'
import { isReferenceableColumnName } from './ux/dataRowGridModel'

/** Starts linking a data pool as a new dataset that the parameter then reads. */
export function LinkDataPoolForParameterButton({ onLink }: { onLink: (() => void) | undefined }) {
  if (!onLink) return null
  return (
    <button type="button" className="link-button" onClick={() => onLink()}>Link a data pool</button>
  )
}

const findColumn = (columns: string[], name: string) => columns.find(column => column.toLowerCase() === name.toLowerCase())

function isConflict(error: unknown): boolean {
  return typeof error === 'object' && error !== null && (error as { status?: unknown }).status === 409
}

/**
 * Adds a column to the data pool a parameter's dataset links, then points the
 * parameter at it. The column is new to every script and scenario that uses
 * the data pool, and no row has a value for it until someone fills it in. A
 * saved parameter (`parameter`) is updated with the link in one edit; a draft
 * parameter hears of the column through onAdded.
 */
export function AddDataPoolColumnButton({
  linking,
  source,
  sourceIndex,
  defaultColumn,
  currentColumn,
  parameter,
  onAdded,
}: {
  linking: DataPoolLinking
  source: ScriptDataSource
  sourceIndex: number
  defaultColumn: string
  /** The column the parameter reads now: the note about an added column shows only while it reads that one. */
  currentColumn?: string
  /** The saved parameter that reads the new column. */
  parameter?: { index: number; name: string }
  onAdded?: (column: string) => void
}) {
  const [open, setOpen] = useState(false)
  const [addedState, setAdded] = useState<{ column: string; isNew: boolean; sure: boolean } | null>(null)
  const added = addedState && (currentColumn === undefined || addedState.column === currentColumn) ? addedState : null
  const poolName = source.pool_name || 'the data pool'
  const poolId = source.pool_id || ''
  const access = linking.manageAccess ?? 'denied'
  const canManage = access === 'allowed'

  return (
    <>
      <button
        type="button"
        className="link-button"
        disabled={!canManage || !poolId}
        title={access === 'denied' ? 'Adding a column needs the manage data pools permission.' : undefined}
        onClick={() => setOpen(true)}
      >
        Add a column to this data pool
      </button>
      {!poolId ? (
        <small className="parameter-info-help">Choose the data pool this dataset links again before adding a column to it.</small>
      ) : access === 'denied' && (
        <small className="parameter-info-help">
          Adding a column needs the manage data pools permission. Ask a project editor to add it to {poolName}, or copy the data into this script.
        </small>
      )}
      {added && (added.isNew ? (
        <small className="parameter-info-help" role="status">
          {added.sure
            ? `No row of ${poolName} has a value for ${added.column} yet. Creating a test or starting a replay that reads it is refused until you fill it in.`
            : `${added.column} is now listed in ${poolName}. While no row has a value for it, creating a test or starting a replay that reads it is refused.`}{' '}
          <button type="button" className="link-button" onClick={() => linking.onOpenDataPool(poolId)}>Fill in values</button>
        </small>
      ) : (
        <small className="parameter-info-help" role="status">{poolName} already has the column {added.column}; the parameter reads it.</small>
      ))}
      {open && poolId && (
        <AddDataPoolColumnDialog
          linking={linking}
          source={source}
          sourceIndex={sourceIndex}
          defaultColumn={defaultColumn}
          parameter={parameter}
          onClose={() => setOpen(false)}
          onDone={(column, isNew, sure) => {
            setOpen(false)
            setAdded({ column, isNew, sure })
            onAdded?.(column)
          }}
        />
      )}
    </>
  )
}

/** The dialog itself: mounted only while open, so it joins the dialog stack as a modal. */
function AddDataPoolColumnDialog({
  linking,
  source,
  sourceIndex,
  defaultColumn,
  parameter,
  onClose,
  onDone,
}: {
  linking: DataPoolLinking
  source: ScriptDataSource
  sourceIndex: number
  defaultColumn: string
  parameter?: { index: number; name: string }
  onClose: () => void
  /** sure: every row was read, so a new column surely has no value yet. */
  onDone: (column: string, isNew: boolean, sure: boolean) => void
}) {
  const api = useMaybeApi()
  const scriptApi = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptApi.getDataPool
  const updateDataPool = api?.updateDataPool ?? scriptApi.updateDataPool
  const titleId = useId()
  const [column, setColumn] = useState(defaultColumn)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const mountedRef = useRef(true)
  useEffect(() => () => { mountedRef.current = false }, [])
  const close = () => { if (!busy) onClose() }
  const dialogRef = useEditorDialogRef(close)
  const poolName = source.pool_name || 'the data pool'
  const poolId = source.pool_id || ''
  const trimmed = column.trim()
  // The link's saved columns may be stale: the data pool's own decide on add.
  const problem = !trimmed
    ? 'Enter a column name.'
    : !isReferenceableColumnName(trimmed)
      ? 'Use letters, digits, - and _ only, so steps can read it.'
      : ''

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (busy || problem || !poolId) return
    setBusy(true)
    setError('')
    try {
      // The declared column list may lag the rows: read enough of them to see their columns too.
      const sample = await sampleDataPoolColumns(getDataPool, poolId, [trimmed])
      const { pool, columns } = sample
      // The server only refuses an exact duplicate; a column spelled another way is the same column to a reader.
      const existing = findColumn(columns, trimmed)
      if (!existing) {
        await updateDataPool(pool.id, { name: pool.name, columns: [...columns, trimmed], updated_at: pool.updated_at })
        // Pickers show the data pool's columns from the cached list.
        invalidateDataPools(linking.projectId)
      }
      if (!mountedRef.current) return
      const read = existing || trimmed
      const applied = linking.onUpdateLink?.(
        sourceIndex,
        { columns: existing ? columns : [...columns, trimmed], pool_name: pool.name },
        { expected: source, parameter: parameter ? { ...parameter, column: read } : undefined },
      )
      setBusy(false)
      if (applied === false) {
        const what = parameter ? `the dataset or the parameter ${parameter.name} changed` : 'the dataset changed'
        setError(existing
          ? `${what[0].toUpperCase()}${what.slice(1)} while this was running, so nothing was changed. Try again.`
          : `The column ${trimmed} was added to ${pool.name}, but ${what} while this was running, so the script was not changed. Choose the column again.`)
        return
      }
      onDone(read, !existing, sample.complete)
    } catch (cause) {
      if (!mountedRef.current) return
      setError(isConflict(cause)
        ? 'This data pool changed while you were adding the column. Try again.'
        : getErrorMessage(cause, 'Could not add the column.'))
      setBusy(false)
    }
  }

  return (
    <DialogLayer>
      <div className="editor-dialog-backdrop" {...dialogBackdropProps(close)}>
        <div ref={dialogRef} className="editor-dialog" role="dialog" aria-modal="true" aria-labelledby={titleId} aria-busy={busy}>
          <form onSubmit={event => void submit(event)}>
            <div className="editor-dialog-header">
              <h3 id={titleId} className="panel-title">Add a column to {poolName}</h3>
              <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={close}>Close</button>
            </div>
            <div className="editor-dialog-body">
              <p>Adds the column for every script and scenario that uses this data pool. Existing rows have no value for it until you fill them in. If the data pool already has it, spelled any way, the parameter reads that column instead.</p>
              <label>
                Column name
                <input value={column} disabled={busy} aria-invalid={Boolean(problem)} aria-describedby={problem ? `${titleId}-problem` : undefined} onChange={event => setColumn(event.target.value)} />
              </label>
              {problem && column && <p id={`${titleId}-problem`} role="alert">{problem}</p>}
              {error && <p role="alert">{error}</p>}
            </div>
            <div className="editor-dialog-footer">
              <button type="submit" className="btn btn-primary" disabled={busy || Boolean(problem)}>{busy ? 'Adding…' : 'Add column'}</button>
              <button type="button" className="btn btn-ghost" disabled={busy} onClick={close}>Cancel</button>
            </div>
          </form>
        </div>
      </div>
    </DialogLayer>
  )
}
