import { useEffect, useId, useRef, useState, type FormEvent } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { ScriptDataSource } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { dialogBackdropProps } from './dialogBackdropProps'
import { linkRefresh, runColumnFacts, unfilledColumnNote } from './linkedDatasetModel'
import { reloadLinkedDataPool } from './useLinkedDataPool'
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
 * parameter hears of the column through onAdded. Whether the column the
 * parameter reads has values comes from what a run reads of the data pool
 * (run_columns), so it is said every time, not only right after adding it.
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
  /** The column the parameter reads now. */
  currentColumn?: string
  /** The saved parameter that reads the new column. */
  parameter?: { index: number; name: string }
  onAdded?: (column: string) => void
}) {
  const [open, setOpen] = useState(false)
  const [existingNote, setExistingNote] = useState<string | null>(null)
  const noteId = useId()
  const poolName = source.pool_name || 'the data pool'
  const poolId = source.pool_id || ''
  const access = linking.manageAccess ?? 'denied'
  const canManage = access === 'allowed'
  const reason = !poolId
    ? 'Choose the data pool this dataset links again before adding a column to it.'
    : access === 'denied'
      ? `Adding a column needs the manage data pools permission. Ask a project editor to add it to ${poolName}, or copy the data into this script.`
      : access === 'unknown'
        ? 'Checking permission…'
        : access === 'failed'
          ? 'Could not check whether you can add columns.'
          : ''
  // What a run reads of the data pool now: a column no active row fills blocks the runs that read it.
  const facts = linking.linkedColumns?.[source.name.trim().toLowerCase()]
  const column = (currentColumn || '').trim()
  const unfilled = Boolean(column && facts?.emptyColumns?.includes(column))
  const shownNote = existingNote && (currentColumn === undefined || existingNote === column) ? existingNote : null

  return (
    <>
      <button
        type="button"
        className="link-button"
        disabled={!canManage || !poolId}
        aria-describedby={reason ? noteId : undefined}
        onClick={() => setOpen(true)}
      >
        Add a column to this data pool
      </button>
      {reason && (
        <small id={noteId} className="parameter-info-help" tabIndex={-1}>
          {reason}
          {/* The button goes while the check runs: focus stays on the note, which says so. */}
          {access === 'failed' && linking.retryManageAccess && <>{' '}<button type="button" className="link-button" onClick={() => { document.getElementById(noteId)?.focus(); linking.retryManageAccess!() }}>Try again</button></>}
        </small>
      )}
      {unfilled && (
        <small className="parameter-info-help">
          <span role="status">{unfilledColumnNote(column, Boolean(facts?.complete))}</span>{' '}
          <button type="button" className="link-button" onClick={() => linking.onOpenDataPool(poolId)}>Fill in values</button>
        </small>
      )}
      {shownNote && !unfilled && (
        <small className="parameter-info-help" role="status">{poolName} already has the column {shownNote}; the parameter reads it.</small>
      )}
      {open && poolId && (
        <AddDataPoolColumnDialog
          linking={linking}
          source={source}
          sourceIndex={sourceIndex}
          defaultColumn={defaultColumn}
          parameter={parameter}
          onClose={() => setOpen(false)}
          onDone={(added, isNew) => {
            setOpen(false)
            setExistingNote(isNew ? null : added)
            onAdded?.(added)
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
  onDone: (column: string, isNew: boolean) => void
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
  // Set in the setup too: StrictMode runs the cleanup once before the dialog stays mounted.
  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])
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
  const problemId = `${titleId}-problem`

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (busy || problem || !poolId) return
    // Changing the data pool is shared and immediate: not while Source edits would be overwritten after it.
    const blocker = linking.editBlocker?.() || ''
    if (blocker) {
      setError(blocker)
      return
    }
    setBusy(true)
    setError('')
    try {
      // The columns a run reads (declared and every active row's keys), with the data pool's current edit token.
      const detail = await getDataPool(poolId, { limit: 1, runColumns: true })
      const pool = detail.data_pool
      const rows = detail.rows || []
      const facts = runColumnFacts(pool, rows, detail.total ?? detail.count ?? rows.length, detail.run_columns)
      const { columns } = facts
      // The link's columns as Update columns would save them: a saved column a partial read did not reach stays.
      const linkColumns = linkRefresh(source, pool, facts).columns
      // The server only refuses an exact duplicate; a column spelled another way is the same column to a reader.
      const existing = findColumn(columns, trimmed)
      if (!existing) {
        await updateDataPool(pool.id, { name: pool.name, columns: [...columns, trimmed], updated_at: pool.updated_at })
        linking.recordAddedColumn?.({ poolId: pool.id, poolName: pool.name, column: trimmed })
        // Pickers show the data pool's columns from the cached list; linked views read it again.
        invalidateDataPools(linking.projectId)
        reloadLinkedDataPool(pool.id)
      }
      if (!mountedRef.current) return
      const read = existing || trimmed
      const applied = linking.onUpdateLink?.(
        sourceIndex,
        { columns: existing || linkColumns.includes(trimmed) ? linkColumns : [...linkColumns, trimmed], pool_name: pool.name },
        { expected: source, parameter: parameter ? { ...parameter, column: read } : undefined },
      )
      setBusy(false)
      if (applied === false) {
        const what = parameter ? `the dataset or the parameter ${parameter.name} changed, or Source edits are waiting,` : 'the dataset changed, or Source edits are waiting,'
        setError(existing
          ? `Nothing was changed: ${what} while this was running. Try again.`
          : `The column ${trimmed} was added to ${pool.name}, but ${what} so the script was not changed. Choose the column again.`)
        return
      }
      onDone(read, !existing)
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
              <p>Adds the column for every script and scenario that uses this data pool, right away, even if this script is not saved. Existing rows have no value for it until you fill them in. If the data pool already has it, spelled any way, the parameter reads that column instead.</p>
              <label>
                Column name
                <input value={column} disabled={busy} aria-invalid={Boolean(problem)} aria-describedby={problem ? problemId : undefined} onChange={event => setColumn(event.target.value)} />
              </label>
              {problem && <p id={problemId} role="alert">{problem}</p>}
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
