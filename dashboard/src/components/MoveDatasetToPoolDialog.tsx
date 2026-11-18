import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'
import { useApi } from '../hooks/useApi'
import type { SharedDataPool } from '../types/dataPools'
import type { ScriptDataSource } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { secureRandomUuid } from '../utils/secureUuid'
import { datasetPoolCSV } from './datasetPoolMoveModel'
import { dialogBackdropProps } from './dialogBackdropProps'
import { checkDeleteOffer, confirmAndDeletePool, createdBaseline, CREATED_ROWS_REVISION, expectationOf, IMPORTED_ROWS_REVISION, importOutcome, isChangedProblem, ROWS_ADDED_PROBLEM, untouched, type ReadPool } from './poolSessionDeleteCheck'
import { forgetOrphanedPool, noteOrphanedPool, orphanedMoveMessage, poolSessionGeneration, type LedgerPool } from './scriptPoolSessionLedger'
import { invalidateDataPools, useDataPools } from './useDataPools'
import { useEditorDialogRef } from './useEditorDialogRef'
import DialogLayer from './ux/DialogLayer'
import { groupThousands } from '../utils/numberFormat'

export interface MoveDatasetToPoolDialogProps {
  source: ScriptDataSource
  projectId: string
  /** Called once the data pool exists and holds the rows, with the columns it holds. */
  onMoved: (pool: SharedDataPool, columns: string[]) => void
  /**
   * Called as soon as a data pool this dialog made exists, before the link
   * lands (it may not), with its baseline: as the move left it, or (a create
   * whose answer was lost) as created. The editor records it, or tells the
   * next editor with orphanMessage. Answers true when it was recorded (or
   * handed on); otherwise the dialog notes it for the next editor.
   */
  onCreated?: (entry: LedgerPool, orphanMessage: string) => boolean
  /** A data pool this dialog made was deleted again: the editor forgets it. */
  onDeleted?: (poolId: string) => void
  /** A data pool with the chosen name exists: link the dataset to it instead. */
  onLinkExisting?: (pool: SharedDataPool) => void
  /** Why nothing may be created now (unapplied Source edits), or ''. */
  editBlocker?: () => string
  onClose: () => void
}

const sameName = (pool: Pick<SharedDataPool, 'name'>, name: string) => pool.name.trim().toLowerCase() === name.trim().toLowerCase()

const statusOf = (error: unknown) => (typeof error === 'object' && error !== null ? (error as { status?: unknown }).status : undefined)
// The controller's error code (ApiError.code, from the body's "code").
const codeOf = (error: unknown) => {
  const code = typeof error === 'object' && error !== null ? (error as { code?: unknown }).code : undefined
  return typeof code === 'string' ? code : ''
}

/** A failure that does not say whether the request took effect: a lost response, a timeout, a server error. */
function isAmbiguous(error: unknown): boolean {
  const status = statusOf(error)
  return typeof status !== 'number' || status >= 500
}

/** The data pool an unanswered create named by its id, read back: proven to be this dialog's. */
interface ProvenPool {
  /** Its baseline: the data pool as created (no rows; the create sends none), or as this import left it (filled). */
  entry: LedgerPool
  pool: SharedDataPool
  /**
   * empty: as created, to fill or delete here; others: someone added rows;
   * changed: someone edited it since it was created (both: neither filled nor
   * deleted here); filled: this attempt's import landed though its answer was
   * lost; unknown: whether that import landed is not known yet (read again).
   */
  state: 'empty' | 'others' | 'changed' | 'filled' | 'unknown'
  /** unknown: the rows the import said it stored, when it answered that much. */
  answered?: number
}

/** How a data pool read back compares with the one this attempt created. */
function provenState(read: ReadPool, entry: LedgerPool): ProvenPool['state'] {
  if (read.rows > 0) return 'others'
  return untouched(read, entry) && read.revision === entry.revision ? 'empty' : 'changed'
}

/**
 * Moves a dataset's rows into a new project data pool and links the dataset
 * to it: steps and parameters keep reading the dataset by its name.
 *
 * Each attempt names the new data pool's id itself, so after a lost answer
 * the data pool can be read back by that id: only then is it this attempt's.
 * A data pool that merely has the same name is never taken as this one's. A
 * data pool proven this way is filled or deleted only while it is exactly as
 * created; a failed fill of it never deletes it automatically.
 */
export default function MoveDatasetToPoolDialog({
  source,
  projectId,
  onMoved,
  onCreated,
  onDeleted,
  onLinkExisting,
  editBlocker,
  onClose,
}: MoveDatasetToPoolDialogProps) {
  const api = useApi()
  const titleId = useId()
  const pools = useDataPools(projectId)
  const [name, setName] = useState(source.name)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  // The id (and name) the current attempt sent: kept, and read back first, until the attempt is settled.
  const attempt = useRef<{ id: string; name: string } | null>(null)
  // Its id, as rendered: a data pool with that id is this attempt's, whatever its name says.
  const [attemptId, setAttemptId] = useState('')
  const setAttempt = (next: { id: string; name: string } | null) => {
    attempt.current = next
    if (mountedRef.current) setAttemptId(next?.id || '')
  }
  // A create whose answer was lost: its id and name, until it is read back or found missing.
  const [lost, setLostState] = useState<{ id: string; name: string } | null>(null)
  const lostRef = useRef(lost)
  const setLost = (next: { id: string; name: string } | null) => {
    lostRef.current = next
    setLostState(next)
  }
  const [proven, setProven] = useState<ProvenPool | null>(null)
  // The owner generation this dialog opened under: after a change of user, nothing it learns is noted.
  const [generation] = useState(poolSessionGeneration)
  const mountedRef = useRef(true)
  const noteIfClosedRef = useRef<() => void>(() => undefined)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      noteIfClosedRef.current()
    }
  }, [])

  const safeClose = () => {
    if (!busy) onClose()
  }
  const dialogRef = useEditorDialogRef(safeClose)

  const { columns, csv, rows } = useMemo(() => datasetPoolCSV(source), [source])
  const existing = pools.activePools.find(pool => sameName(pool, name) && pool.id !== proven?.entry.poolId && pool.id !== attemptId) || null
  // The controller accepts a duplicate name, so the list must be known first.
  const listKnown = !pools.loading || pools.pools.length > 0
  const listFailed = Boolean(pools.error) && pools.pools.length === 0
  const canCreate = !busy && !proven && Boolean(name.trim()) && !existing && listKnown && !listFailed
  const existingId = `${titleId}-existing`

  /** Tells the editor about a data pool this dialog made, or the next editor when nobody records it. */
  const record = (entry: LedgerPool, orphanMessage: string) => {
    const recorded = onCreated?.(entry, orphanMessage) ?? false
    if (!recorded) noteOrphanedPool(projectId, entry, orphanMessage, generation)
    // Known now: a note of it as an unanswered create gives way.
    else forgetOrphanedPool(projectId, entry.poolId, true)
  }
  const createdMessage = (pool: string) => `The data pool ${pool} was created for the rows of ${source.name}, but the editor closed before the rows were imported into it. It stays in Test data.`
  /** The dialog closed before an unanswered create could be read back: the next editor reads it back by its id. */
  const noteUnverified = (id: string, label: string) => {
    noteOrphanedPool(
      projectId,
      { poolId: id, name: label, updatedAt: '', rowCount: 0, revision: CREATED_ROWS_REVISION, columns, unverified: true, notedAt: Date.now() },
      `The editor closed before it was known whether the data pool ${label} was created for the rows of ${source.name}. If it was, it stays in Test data.`,
      generation,
    )
  }
  /**
   * Closed with an attempt not settled (not read back, or not found yet): it
   * is noted at once, to be read back by its id; a request still running
   * replaces the note with what it learns (a verified note wins).
   */
  const noteIfClosed = () => {
    if (mountedRef.current) return
    const pending = lostRef.current ?? attempt.current
    if (pending) noteUnverified(pending.id, pending.name)
  }
  noteIfClosedRef.current = noteIfClosed
  /** Runs a request of this dialog; when the dialog closed meanwhile, what it left unsettled is noted once it ends. */
  const track = async (run: () => Promise<unknown>) => {
    try {
      await run()
    } finally {
      noteIfClosed()
    }
  }
  /** Deleted again by this dialog: nobody records it or is told about it any more. */
  const deleted = (poolId: string) => {
    forgetOrphanedPool(projectId, poolId)
    onDeleted?.(poolId)
  }

  /** Reads back the data pool an unanswered attempt named: it is this attempt's only if that id exists. */
  const readBack = async (id: string): Promise<ReadPool | 'missing'> => {
    try {
      const detail = await api.getDataPool(id, { limit: 1 })
      return { pool: detail.data_pool, rows: detail.total ?? detail.count ?? (detail.rows || []).length, revision: detail.revision }
    } catch (cause) {
      if (statusOf(cause) === 404) return 'missing'
      throw cause
    }
  }

  /** A data pool read back by this attempt's id: recorded at once (as created), so it is never left behind unnoticed. */
  const prove = (answer: ReadPool) => {
    setAttempt(null)
    lostRef.current = null
    // As created: with the columns this attempt sent.
    const entry = createdBaseline(answer.pool, columns)
    record(entry, createdMessage(answer.pool.name))
    if (!mountedRef.current) return
    setLost(null)
    setProven({ entry, pool: answer.pool, state: provenState(answer, entry) })
    setError('')
  }

  const settleLost = async (id: string, label: string) => {
    let answer: ReadPool | 'missing'
    try {
      answer = await readBack(id)
    } catch (cause) {
      // Closed meanwhile: noted once this request settles.
      if (mountedRef.current) setError(`Whether the data pool ${label} was created could not be checked: ${getErrorMessage(cause, 'try again')}. Check Test data, or check again here.`)
      return
    }
    if (answer !== 'missing') {
      prove(answer)
      return
    }
    // Not found yet: the create may still finish, so a retry reads this id back first.
    if (!mountedRef.current) return
    setLost(null)
    setError(`The data pool ${label} was not found yet: its create may still finish. Try again: this attempt is read back first, so it is never created twice.`)
  }

  /**
   * Records a data pool as this attempt's import leaves it: one write since
   * it was created (the rows revision 1), its edit token and the columns sent
   * unchanged, holding these rows. A read-back that differs makes it not
   * offered for deletion, since then someone changed it.
   */
  const recordFilled = (baseline: LedgerPool, held: number): LedgerPool => {
    const entry: LedgerPool = { poolId: baseline.poolId, name: baseline.name, updatedAt: baseline.updatedAt, rowCount: held, revision: IMPORTED_ROWS_REVISION, columns }
    record(entry, orphanedMoveMessage(baseline.name, source.name))
    return entry
  }

  /**
   * Fills a data pool this attempt created with the rows, while it is exactly
   * as created (the controller checks it, under its lock), then records it
   * and links the dataset. A failed import never deletes it unless a fresh
   * read shows it still exactly as created, nothing uses it, and the
   * controller did not say it changed meanwhile; even then the controller
   * deletes it only while it is still so. A proven one (read back after a lost
   * answer) is never deleted automatically.
   */
  const fill = async (pool: SharedDataPool, label: string, provenEntry?: LedgerPool): Promise<boolean> => {
    const baseline = provenEntry ?? createdBaseline(pool, columns)
    let answered: number | undefined
    try {
      const file = new File([csv], `${source.name || label}.csv`, { type: 'text/csv' })
      const importResult = await api.importDataPoolRows(pool.id, file, {
        mode: 'replace',
        delimiter: 'comma',
        ifUpdatedAt: provenEntry ? provenEntry.updatedAt : pool.updated_at,
        ifRowsRevision: baseline.revision,
        ifColumns: columns,
      })
      answered = importResult.imported ?? 0
      if (importResult.imported !== rows) {
        throw new Error(`Imported ${groupThousands(answered)} of ${groupThousands(rows)} rows.`)
      }
    } catch (cause) {
      await afterFailedFill(pool, label, baseline, Boolean(provenEntry), cause, answered)
      return false
    }

    // The data pool now holds the rows: recorded as the import leaves it, before anything else can fail.
    recordFilled(baseline, rows)
    let filled: SharedDataPool = pool
    try {
      const detail = await readBack(pool.id)
      if (detail !== 'missing') filled = detail.pool
    } catch {
      // The data pool as created still names it.
    }
    if (!mountedRef.current) return true
    setBusy(false)
    onMoved(filled, columns)
    return true
  }

  /** What a failed import left, read back, and what is done about it. */
  const afterFailedFill = async (pool: SharedDataPool, label: string, baseline: LedgerPool, provenPath: boolean, cause: unknown, answered?: number) => {
    const message = getErrorMessage(cause, 'Failed to import rows.')
    // The controller refused it because the data pool changed meanwhile: someone else touched it.
    const conflict = statusOf(cause) === 409
    // Only an answer that says what it stored, or one lost on the way, leaves the import's own rows behind.
    const mayHaveLanded = answered !== undefined || (isAmbiguous(cause) && !conflict)
    invalidateDataPools(projectId)
    let read: ReadPool | 'missing' | null = null
    try {
      read = await readBack(pool.id)
    } catch {
      // Not known.
    }
    const say = (text: string) => {
      if (!mountedRef.current) return
      setError(text)
      setBusy(false)
    }
    const kept = (reason: string) => `Failed to import rows (${message}). The data pool "${label}" was not deleted automatically: ${reason} It stays in Test data.`
    if (read === 'missing') {
      deleted(pool.id)
      if (mountedRef.current) setProven(null)
      say(`Failed to import rows (${message}), and the data pool "${label}" no longer exists.`)
      return
    }
    if (read === null) {
      if (mayHaveLanded) {
        // Whether the import landed is asked again on the next read here. The editor's record takes it as
        // landed later only when the import answered what it stored; a lost answer keeps the as-created baseline.
        record(answered !== undefined ? { ...baseline, importUnknown: answered } : baseline, createdMessage(pool.name))
        if (mountedRef.current) setProven({ entry: baseline, pool, state: 'unknown', answered })
        say(`Failed to import rows (${message}), and the data pool "${label}" could not be read, so whether the rows are in it is not known. It stays in Test data.`)
        return
      }
      record(baseline, createdMessage(pool.name))
      say(provenPath ? `Failed to import rows (${message}). The data pool "${label}" stays in Test data.` : kept('whether it changed since it was created could not be checked.'))
      return
    }
    const outcome = importOutcome(read, baseline, mayHaveLanded, answered ?? rows)
    if (outcome === 'landed') {
      const entry = recordFilled(baseline, read.rows)
      if (read.rows === rows) {
        // The answer was lost, but the rows are there: the move can finish.
        if (mountedRef.current) setProven({ entry, pool: read.pool, state: 'filled' })
        say('')
        return
      }
      if (mountedRef.current) setProven(null)
      say(`Only ${groupThousands(read.rows)} of the ${groupThousands(rows)} rows were imported (${message}). The data pool "${label}" stays in Test data with them; it is offered for deletion while it is as the move left it.`)
      return
    }
    const asCreated = outcome === 'created'
    if (provenPath) {
      // Recorded already, as created: offered for deletion only while it is still so.
      if (mountedRef.current) setProven(current => (current ? { ...current, pool: read.pool, state: provenState(read, baseline) } : current))
      say(`Failed to import rows (${message}). The data pool "${label}" stays in Test data${asCreated ? ', empty as it was created.' : '.'}`)
      return
    }
    if (!asCreated || conflict) {
      record(baseline, createdMessage(pool.name))
      say(kept(conflict ? 'someone changed it while the rows were being imported.' : 'it changed since it was created.'))
      return
    }
    // Still exactly as this attempt created it: deleted again, after the same fresh checks as any delete.
    const check = await checkDeleteOffer(baseline, projectId, api.getDataPool, api.getSharedAssetUsage)
    if (check.state !== 'ready') {
      record(baseline, createdMessage(pool.name))
      say(kept(check.problem))
      return
    }
    try {
      // The controller deletes it only while it is still exactly as created.
      await api.deleteDataPool(pool.id, expectationOf(baseline))
      deleted(pool.id)
    } catch (deleteError) {
      record(baseline, createdMessage(pool.name))
      // Changed since the check, used now (a scenario bound it, a script linked it), or failed.
      if (codeOf(deleteError) === 'data_pool_changed') say(kept('it changed since it was created.'))
      else if (statusOf(deleteError) === 409 && codeOf(deleteError) === 'data_pool_in_use') say(kept(`${getErrorMessage(deleteError, 'something uses it now')}.`))
      else say(kept('deleting it failed.'))
      return
    }
    say(`The data pool was not created: ${message}`)
  }

  /** Reads again a data pool whose import outcome was not known, with the same rule as right after the import. */
  const recheckImport = () => track(async () => {
    if (!proven || busy) return
    setBusy(true)
    const { entry } = proven
    let read: ReadPool | 'missing'
    try {
      read = await readBack(entry.poolId)
    } catch (cause) {
      if (mountedRef.current) {
        setError(`The data pool ${entry.name} could not be read: ${getErrorMessage(cause, 'try again')}`)
        setBusy(false)
      }
      return
    }
    if (read === 'missing') {
      deleted(entry.poolId)
      if (mountedRef.current) {
        setProven(null)
        setError(`The data pool ${entry.name} no longer exists. Create it again.`)
        setBusy(false)
      }
      return
    }
    const expected = proven.answered ?? rows
    const outcome = importOutcome(read, entry, true, expected)
    // Answered either way now: the editor's record says so too.
    const filledEntry = outcome === 'landed' ? recordFilled(entry, expected) : entry
    if (outcome !== 'landed') record(entry, createdMessage(entry.name))
    if (!mountedRef.current) return
    if (outcome === 'landed' && expected !== rows) {
      setProven(null)
      setError(`Only ${groupThousands(expected)} of the ${groupThousands(rows)} rows were imported. The data pool "${entry.name}" stays in Test data with them; it is offered for deletion while it is as the move left it.`)
      setBusy(false)
      return
    }
    setProven({ entry: filledEntry, pool: read.pool, state: outcome === 'landed' ? 'filled' : provenState(read, entry) })
    setError('')
    setBusy(false)
  })

  const handleSubmit = (event: FormEvent) => {
    event.preventDefault()
    return track(submit)
  }

  const submit = async () => {
    const trimmed = name.trim()
    if (!canCreate || !trimmed) return
    const blocker = editBlocker?.() || ''
    if (blocker) {
      setError(blocker)
      return
    }
    setBusy(true)
    setError('')
    // An unanswered attempt is settled first: read back by its id, never guessed from a name.
    if (lost) {
      await settleLost(lost.id, lost.name)
      if (mountedRef.current) setBusy(false)
      return
    }
    // An earlier attempt not found yet: read it back again before trusting any name, since its create may have finished.
    const earlier = attempt.current
    if (earlier) {
      let answer: ReadPool | 'missing'
      try {
        answer = await readBack(earlier.id)
      } catch (cause) {
        // Closed meanwhile: noted once this request settles.
        if (mountedRef.current) {
          setError(`Whether the data pool ${earlier.name} was created could not be checked, so no data pool was created: ${getErrorMessage(cause, 'try again')}`)
          setBusy(false)
        }
        return
      }
      if (answer !== 'missing') {
        invalidateDataPools(projectId)
        prove(answer)
        if (mountedRef.current) setBusy(false)
        return
      }
    }
    // Read the names again first, and create nothing when they cannot be read.
    let latest: SharedDataPool[]
    try {
      latest = (await api.listDataPools(projectId, true)).data_pools || []
    } catch (cause) {
      if (mountedRef.current) {
        setError(`Could not read the names of this project's data pools, so no data pool was created: ${getErrorMessage(cause, 'try again')}`)
        setBusy(false)
      }
      return
    }
    if (!mountedRef.current) return
    // A data pool with this attempt's own id is not a clash: the create below then answers that its id exists.
    if (latest.some(pool => !pool.archived_at && sameName(pool, trimmed) && pool.id !== earlier?.id)) {
      invalidateDataPools(projectId)
      setError(`A data pool named ${trimmed} exists now. Link it instead, or choose another name.`)
      setBusy(false)
      return
    }
    // The same id again for a retry of an attempt not found: it is created once at most.
    const id = earlier?.id || secureRandomUuid()
    setAttempt(id ? { id, name: trimmed } : null)
    let createdPool: SharedDataPool
    try {
      createdPool = await api.createDataPool({ ...(id ? { id } : {}), name: trimmed, project_id: projectId, columns })
    } catch (cause) {
      // The id is in use: only this attempt knows it, so an earlier try of it created the data pool.
      const idTaken = id && statusOf(cause) === 409 && codeOf(cause) === 'data_pool_id_exists'
      if (idTaken || (id && isAmbiguous(cause))) {
        invalidateDataPools(projectId)
        if (mountedRef.current) setLost({ id, name: trimmed })
        // Read back even when the dialog closed meanwhile: then the next editor is told.
        await settleLost(id, trimmed)
        if (mountedRef.current) setBusy(false)
        return
      }
      // Refused outright: nothing was created; a new attempt gets a new id. No note of this one stays,
      // unless an earlier request with this id (this was its retry) may still land.
      setAttempt(null)
      if (id && !earlier) forgetOrphanedPool(projectId, id, true)
      if (isAmbiguous(cause)) invalidateDataPools(projectId)
      if (mountedRef.current) {
        const message = getErrorMessage(cause, 'Failed to create data pool.')
        setError(isAmbiguous(cause) ? `${message} The data pool may have been created anyway: check Test data before trying again.` : message)
        setBusy(false)
      }
      return
    }
    setAttempt(null)
    await fill(createdPool, trimmed)
  }

  /** Imports the rows into the data pool this attempt created, after a fresh read shows it is still exactly as created. */
  const finishProven = () => track(async () => {
    if (!proven || busy) return
    const blocker = editBlocker?.() || ''
    if (blocker) {
      setError(blocker)
      return
    }
    setBusy(true)
    setError('')
    const { entry } = proven
    let now: ReadPool | 'missing'
    try {
      now = await readBack(entry.poolId)
    } catch (cause) {
      if (mountedRef.current) {
        setError(`The data pool ${entry.name} could not be read, so no rows were imported: ${getErrorMessage(cause, 'try again')}`)
        setBusy(false)
      }
      return
    }
    if (!mountedRef.current) return
    if (now === 'missing') {
      setProven(null)
      deleted(entry.poolId)
      setError(`The data pool ${entry.name} no longer exists. Create it again.`)
      setBusy(false)
      return
    }
    // Rows there now are someone's (a replace would remove them); any other change is someone's too.
    const state = provenState(now, entry)
    if (state !== 'empty') {
      setProven(current => (current ? { ...current, pool: now.pool, state } : current))
      setError(state === 'others'
        ? `Someone added rows to the data pool ${now.pool.name} since it was created, so no rows were imported. It is no longer yours to fill or delete here: check it in Test data.`
        : `The data pool ${now.pool.name} changed since it was created (renamed, archived, or its columns or rows changed), so no rows were imported. Check it in Test data.`)
      setBusy(false)
      return
    }
    if (await fill(now.pool, now.pool.name, entry)) setProven(null)
  })

  /** Deletes the data pool this attempt created, after a confirm, with the checks every such delete makes, run after the confirm. */
  const deleteProven = () => track(async () => {
    if (!proven || busy || !projectId) return
    setBusy(true)
    setError('')
    const { entry } = proven
    try {
      const result = await confirmAndDeletePool(entry, 'dialog', projectId, {
        // The dataset links it only once its rows are in it.
        linkedNow: () => false,
        getDataPool: api.getDataPool,
        getSharedAssetUsage: api.getSharedAssetUsage,
        deleteDataPool: api.deleteDataPool,
      })
      if (result.outcome === 'cancelled') return
      if (result.outcome !== 'deleted') {
        if (!mountedRef.current) return
        if (isChangedProblem(result.problem)) setProven(current => (current ? { ...current, state: result.problem === ROWS_ADDED_PROBLEM ? 'others' : 'changed' } : current))
        setError(result.message)
        return
      }
      invalidateDataPools(projectId)
      deleted(entry.poolId)
      if (mountedRef.current) setProven(null)
    } catch (cause) {
      if (mountedRef.current) setError(`The data pool ${entry.name} was not deleted: ${getErrorMessage(cause, 'try again')}`)
    } finally {
      if (mountedRef.current) setBusy(false)
    }
  })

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
                Creates a data pool in this project with these {groupThousands(rows)} rows and {columns.length} columns, and links{' '}
                <code>{source.name}</code> to it. Steps and parameters keep reading <code>{source.name}</code> as they do
                now. After this, its rows are edited in Test data, and other scripts and scenarios in the project can use them.
              </p>
              <p className="new-test-inline-note">
                Everyone who can view this project can read and export a data pool&apos;s rows. The data pool is created now;
                it stays in Test data even if this script change is undone or never saved.
              </p>
              <label>
                Data pool name
                <input
                  value={name}
                  maxLength={120}
                  disabled={busy || Boolean(proven) || Boolean(lost)}
                  aria-invalid={Boolean(existing)}
                  aria-describedby={existing ? existingId : undefined}
                  onChange={event => setName(event.target.value)}
                />
              </label>
              {proven?.state === 'empty' && (
                <p role="status">
                  The answer to creating the data pool {proven.pool.name} was lost, but it was created (read back by the id this
                  attempt gave it). It holds no rows yet.{' '}
                  <button type="button" className="btn btn-sm btn-primary" disabled={busy} onClick={() => void finishProven()}>Import the rows into it</button>{' '}
                  <button type="button" className="btn btn-sm btn-danger" disabled={busy} onClick={() => void deleteProven()}>Delete it</button>
                </p>
              )}
              {proven?.state === 'filled' && (
                <p role="status">
                  The answer to importing the rows was lost, but the data pool {proven.pool.name} holds them (read back).{' '}
                  <button type="button" className="btn btn-sm btn-primary" disabled={busy} onClick={() => onMoved(proven.pool, columns)}>Link {source.name} to it</button>
                </p>
              )}
              {proven?.state === 'unknown' && (
                <p role="status">
                  Whether the rows were imported into the data pool {proven.pool.name} is not known yet.{' '}
                  <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => void recheckImport()}>Check again</button>
                </p>
              )}
              {(proven?.state === 'others' || proven?.state === 'changed') && (
                <p role="status">
                  The data pool {proven.pool.name} was created by this attempt (read back by the id it gave it), but{' '}
                  {proven.state === 'others' ? 'someone added rows to it since' : 'someone changed it since'}: it is no longer yours
                  to fill or delete here. Check it in Test data.
                </p>
              )}
              {lost && !proven && (
                <p role="status">
                  Whether the data pool {lost.name} was created is not known yet.{' '}
                  <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => void track(async () => { setBusy(true); await settleLost(lost.id, lost.name); if (mountedRef.current) setBusy(false) })}>Check again</button>
                </p>
              )}
              {existing && !proven && (
                <p id={existingId} role="alert">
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
