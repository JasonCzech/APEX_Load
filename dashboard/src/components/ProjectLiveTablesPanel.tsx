import { useEffect, useMemo, useRef, useState } from 'react'
import { useApi } from '../hooks/useApi'
import { ApiError } from '../hooks/apiClient'
import type { ProjectLiveTableCreate, ProjectLiveTableLifecycle, ProjectLiveTableMutation, ProjectLiveTableRow, ProjectLiveTableRows, ProjectLiveTableSaveAsPool, ProjectLiveTableSaveAsPoolResponse, ProjectLiveTableView } from '../types/projectLiveTables'
import type { DataPoolFilterQueryInput, SharedDataPool, SharedDataPoolListEntry } from '../types/dataPools'
import { getErrorMessage } from '../utils/errorUtils'
import SaveFilteredPoolDialog from './SaveFilteredPoolDialog'
import DataRowGrid from './ux/DataRowGrid'
import { gridView, hasActiveColumnFilters, type ColumnValueFilters, type GridSort } from './ux/dataRowGridModel'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import SharedAssetUsedBy from './SharedAssetUsedBy'
import type { SharedAssetDataPoolScriptUse, SharedAssetScenarioUse } from '../types/sharedAssets'
import { decimalInteger, parseTableColumns, projectLiveTableCreateGuardId, projectTableCreateErrors, projectTableLifecycleBlock, randomRequestKey } from './projectLiveTableModel'
import { dataPoolColumnNames } from './scenarioDataBindingModel'
import { useUnsavedWorkGuard } from '../hooks/NavigationGuardProvider'
import { groupThousands } from '../utils/numberFormat'
import './ProjectLiveTablesPanel.css'
import './parityPanels.css'

const profileLabel = (profile: string) => profile === 'native_queue' ? 'Work queue' : 'Shared columns'
const NEW_TABLE: ProjectLiveTableCreate = { name: '', profile: 'native_queue', columns: [], limits: { max_rows: 10000, max_bytes: 8388608 } }

/** A pool chosen with "Create live table from this pool"; nonce repeats a choice of the same pool. */
export interface LiveTableSeedRequest { poolId: string; nonce: number }

/**
 * The definition of a new project live table: a table runs read and change
 * that keeps its rows between runs. The draft is kept after any refusal.
 *
 * The server's refusals do not say enough on their own: a 5xx carries only a
 * reference, and an oversized seed answers with the same 429 as the project's
 * table limit. So each class of refusal gets the page's own words, and a
 * failure that might have followed a commit reloads the list first: a create
 * has no idempotency key, and a duplicate table could never be deleted.
 */
export function ProjectLiveTableCreateForm({ projectId, pools, isNameTaken, seedRequest, onCreated, onUnavailable, onSeedGone, reloadTables }: {
  projectId: string
  /** Pools that can seed a table; the page leaves archived pools out. */
  pools: SharedDataPoolListEntry[]
  /** Whether a pool or table in the project already has this name. */
  isNameTaken: (name: string) => boolean
  seedRequest?: LiveTableSeedRequest
  onCreated: (table: ProjectLiveTableView) => void
  /** This controller cannot create live tables right now (a 5xx). */
  onUnavailable: () => void
  /** The chosen seed pool no longer exists; the page reloads its pools. */
  onSeedGone?: () => void
  /** Reloads the project's tables; resolves to them, or null when the read failed. */
  reloadTables: () => Promise<ProjectLiveTableView[] | null>
}) {
  const api = useApi()
  const [creating, setCreating] = useState(false)
  const [create, setCreate] = useState<ProjectLiveTableCreate>(NEW_TABLE)
  const [columnsText, setColumnsText] = useState('')
  const [attempted, setAttempted] = useState(false)
  const [error, setError] = useState('')
  const [seedError, setSeedError] = useState('')
  // What choosing a seed last filled in. Choosing another seed replaces those
  // values, but never a name or columns the user typed.
  const autoFilled = useRef<{ name: string; columnsText: string }>({ name: '', columnsText: '' })
  const createGuardId = projectLiveTableCreateGuardId(projectId)
  const createDirty = Boolean(create.name.trim() || columnsText.trim() || create.seed_pool_id)
  useUnsavedWorkGuard(createGuardId, 'New project live table', createDirty, () => {
    setCreate(NEW_TABLE)
    setColumnsText(''); setAttempted(false); setError(''); setSeedError('')
    autoFilled.current = { name: '', columnsText: '' }
  })
  const chooseSeed = (poolId: string, fillName: boolean) => {
    const pool = pools.find(candidate => candidate.id === poolId)
    setSeedError('')
    const columnsReplaceable = !create.columns.length || (autoFilled.current.columnsText !== '' && columnsText === autoFilled.current.columnsText)
    const nameReplaceable = !create.name.trim() || (autoFilled.current.name !== '' && create.name === autoFilled.current.name)
    const seedColumns = poolId && pool && columnsReplaceable ? dataPoolColumnNames(pool) : null
    // A new name, never the pool's unchanged: the two would read the same in the
    // list. Choosing in the seed list names the table only to replace a name an
    // earlier seed filled in, and starting empty clears that name.
    const nameAutoFilled = autoFilled.current.name !== '' && create.name === autoFilled.current.name
    const seedName = pool && nameReplaceable && (fillName || nameAutoFilled) ? `${pool.name} (live)` : !pool && nameAutoFilled ? '' : null
    if (seedColumns) {
      const text = seedColumns.join(', ')
      setColumnsText(text)
      autoFilled.current.columnsText = text
    }
    if (seedName !== null) autoFilled.current.name = seedName
    setCreate({
      ...create,
      seed_pool_id: poolId || undefined,
      ...(seedColumns ? { columns: seedColumns } : {}),
      ...(seedName !== null ? { name: seedName } : {}),
    })
  }
  const seedNonce = seedRequest?.nonce
  useEffect(() => {
    if (seedRequest) chooseSeed(seedRequest.poolId, true)
    // Only a new request applies; pools arriving later must not re-apply it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [seedNonce])
  const seedPool = create.seed_pool_id ? pools.find(pool => pool.id === create.seed_pool_id) : undefined
  const nameTaken = create.name.trim() !== '' && isNameTaken(create.name.trim())
  const submitCreate = async () => {
    setAttempted(true)
    if (creating || projectTableCreateErrors(create).length) return
    const name = create.name.trim()
    setCreating(true); setError(''); setSeedError('')
    try {
      const result = await api.createProjectLiveTable(projectId, { ...create, name, seed_pool_id: create.seed_pool_id || undefined })
      setCreate({ ...create, name: '', columns: [], seed_pool_id: undefined }); setColumnsText(''); setAttempted(false)
      autoFilled.current = { name: '', columnsText: '' }
      onCreated(result)
    } catch (cause) {
      const status = cause instanceof ApiError ? cause.status : 0
      const message = getErrorMessage(cause, 'The table was not created.')
      // The server names the seed when the seed is the problem (too many columns, or gone).
      if (create.seed_pool_id && (status === 404 || status === 400) && /seed/i.test(message)) {
        if (status === 404) {
          setSeedError('The seed data pool is no longer in this project. Choose another, or start empty.')
          setCreate(current => ({ ...current, seed_pool_id: undefined }))
          onSeedGone?.()
        } else setSeedError(message)
      } else if (status === 429) {
        setError('The table was not created. The seed data pool may be larger than a seed allows (512 KiB, roughly a few thousand short rows), the project may already have 256 live tables (archived tables count), or this controller may lack room for the limits you set.')
      } else if (status >= 400 && status < 500) {
        setError(message)
      } else {
        // A timeout or a 5xx can follow a commit: look before allowing another submit.
        const reference = cause instanceof ApiError && cause.ref ? ` (reference ${cause.ref})` : ''
        if (status >= 500) onUnavailable()
        const tables = await reloadTables()
        const listed = tables?.some(table => table.name.trim().toLowerCase() === name.toLowerCase())
        setError(`Live tables cannot be created here right now${reference}.${listed ? ` A table named "${name}" is now listed. It may be the one you just created: open it before trying again.` : tables ? ' The list was reloaded and shows no table of that name.' : ' The list could not be reloaded, so check it before trying again: the table may have been created.'}`)
      }
    } finally { setCreating(false) }
  }
  return <fieldset className="project-live-table-create" disabled={creating}><legend>Starting definition</legend>
    <p>A live table cannot be deleted later. A project administrator can archive it.</p>
    <div className="settings-grid">
      <label>Name<input value={create.name} maxLength={200} onChange={event => setCreate({ ...create, name: event.target.value })} /></label>
      <label>Table behavior<select value={create.profile} onChange={event => setCreate({ ...create, profile: event.target.value as ProjectLiveTableCreate['profile'] })}><option value="native_queue">Work queue</option><option value="vts_columns">Shared columns</option></select></label>
      <label>Columns<input value={columnsText} placeholder="id,email" onChange={event => { setColumnsText(event.target.value); setCreate({ ...create, columns: parseTableColumns(event.target.value) }) }} /></label>
      <label>Seed from data pool<select value={create.seed_pool_id || ''} onChange={event => chooseSeed(event.target.value, false)}><option value="">Start empty</option>{pools.map(pool => <option key={pool.id} value={pool.id}>{pool.name}</option>)}</select></label>
      <label>Maximum rows<input type="number" min={1} max={100000} value={create.limits.max_rows} onChange={event => setCreate({ ...create, limits: { ...create.limits, max_rows: Number(event.target.value) } })} /></label>
      <label>Maximum table size (bytes)<input type="number" min={1024} max={8388608} value={create.limits.max_bytes} onChange={event => setCreate({ ...create, limits: { ...create.limits, max_bytes: Number(event.target.value) } })} /></label>
    </div>
    {seedError && <p role="alert" className="project-live-table-seed-error">{seedError}</p>}
    {seedPool ? <ul className="project-live-table-seed-terms" aria-label="What seeding from a data pool does">
      <li>{`${seedPool.name} is copied once. Later edits to it do not reach the table, and scenarios bound to it keep using the data pool.`}</li>
      <li>A seed is limited to 512 KiB, counted with per-row overhead and including rows that runs skip: roughly a few thousand short rows.</li>
      <li>Every column of the data pool comes along, even if fewer are typed, and a data pool with more than 128 columns cannot seed a table. The columns and the table behavior cannot change afterwards.</li>
      {typeof seedPool.row_count === 'number' && seedPool.row_count > create.limits.max_rows && <li role="alert">{`${seedPool.name} has ${groupThousands(seedPool.row_count)} rows, more than the table's maximum of ${groupThousands(create.limits.max_rows)}, so the create will be refused.`}</li>}
    </ul> : <p>The columns and the table behavior cannot change after the table is created.</p>}
    {nameTaken && <p role="status">A data pool or live table in this project already has this name. Both would appear in the list under it.</p>}
    {attempted && projectTableCreateErrors(create).map(issue => <p role="alert" key={issue}>{issue}</p>)}
    {error && <p role="alert">{error}</p>}
    <button type="button" className="btn btn-primary" onClick={() => void submitCreate()}>{creating ? 'Creating…' : 'Create table'}</button>
  </fieldset>
}

/**
 * A project live table's details: instance and revisions, capacity, leases,
 * attached runs, deliberate preview, conditional row commands, reconciliation
 * of an uncertain command, and lifecycle. It polls the table's metadata and
 * never reads row values without an explicit preview.
 */
export function ProjectTableDetail({ projectId, tableId, uses, scriptUses, archived = false, onChanged, onTable, onUnavailable, onPoolSaved, onOpenPool }: {
  projectId: string
  tableId: string
  /** The scenarios that bind it, once known. */
  uses?: SharedAssetScenarioUse[]
  /** Scripts whose datasets link this project live table, once known. */
  scriptUses?: SharedAssetDataPoolScriptUse[]
  /** The list shows it archived: a 404 then means its retained data expired. */
  archived?: boolean
  onChanged: () => void
  /** Each metadata read, so the list can show the table's current name and state. */
  onTable?: (table: ProjectLiveTableView) => void
  /** This controller cannot serve the table right now (a 5xx). */
  onUnavailable?: () => void
  /** A data pool was saved from the table; the page lists it. */
  onPoolSaved?: (pool: SharedDataPool) => void
  /** Opens a data pool the page lists, through its unsaved-work check. */
  onOpenPool?: (poolId: string) => void
}) {
  const api = useApi()
  const [table, setTable] = useState<ProjectLiveTableView | null>(null)
  const [rows, setRows] = useState<ProjectLiveTableRows | null>(null)
  const [rowsExhausted, setRowsExhausted] = useState(false)
  const [error, setError] = useState('')
  const [metadataError, setMetadataError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const [edit, setEdit] = useState<(ProjectLiveTableRow & { position: number; revision: string; instance: string }) | null>(null)
  const [values, setValues] = useState<Record<string, string>>({})
  const [operation, setOperation] = useState<ProjectLiveTableMutation['operation']>('append')
  const [columns, setColumns] = useState<string[]>([])
  const [delta, setDelta] = useState('1')
  const [lifecycle, setLifecycle] = useState<ProjectLiveTableLifecycle['action']>('quiesce')
  const [reason, setReason] = useState('')
  const [confirmed, setConfirmed] = useState(false)
  const [pending, setPending] = useState<ProjectLiveTableMutation | null>(null)
  // A save as data pool: its request while the outcome is unknown, whether it
  // is out, and what came back. Kept here, not in the save form, because the
  // form unmounts whenever a metadata read fails and a late answer must still
  // land where the next form will show it.
  const [pendingSave, setPendingSave] = useState<ProjectLiveTableSaveAsPool | null>(null)
  const [saveBusy, setSaveBusy] = useState(false)
  const [saveError, setSaveError] = useState('')
  const [saveResult, setSaveResult] = useState<ProjectLiveTableSaveAsPoolResponse | null>(null)
  const [previewSearchQuery, setPreviewSearchQuery] = useState('')
  const [previewSearchColumn, setPreviewSearchColumn] = useState('')
  const [previewColumnFilters, setPreviewColumnFilters] = useState<ColumnValueFilters>({})
  const [previewSort, setPreviewSort] = useState<GridSort | null>(null)
  const [filteredSaveOpen, setFilteredSaveOpen] = useState(false)
  const [filteredSaveSnapshot, setFilteredSaveSnapshot] = useState<{
    sourceName: string
    count: number
    countNote?: string
    filterQuery: DataPoolFilterQueryInput
    revision: string
    instanceId: string
  } | null>(null)
  const [filteredSaveBusy, setFilteredSaveBusy] = useState(false)
  const [filteredSaveError, setFilteredSaveError] = useState('')
  const [pendingExpired, setPendingExpired] = useState(false)
  const [reconciliationReviewed, setReconciliationReviewed] = useState(false)
  const mounted = useRef(true)
  const currentTable = useRef<ProjectLiveTableView | null>(null)
  const previewEpoch = useRef(0)
  const filteredSaveKeyRef = useRef<{ sig: string; key: string } | null>(null)
  const rowDirty = Boolean(edit) || Object.keys(values).length > 0 || columns.length > 0
  useUnsavedWorkGuard(`project-live-table-row-${tableId}`, edit ? 'Live table row edit' : 'New live table row', rowDirty, () => {
    setEdit(null); setValues({}); setColumns([]); setOperation('append'); setDelta('1')
  })
  useUnsavedWorkGuard(`project-live-table-lifecycle-${tableId}`, 'Live table lifecycle reason', Boolean(reason.trim()), () => {
    setReason(''); setConfirmed(false)
  })
  useUnsavedWorkGuard(
    `project-live-table-pending-${tableId}`,
    'Live table command',
    Boolean(pending),
    () => { setPending(null); setPendingExpired(false); setReconciliationReviewed(false) },
    undefined,
    `A command sent to ${table?.name || 'this table'} has an unknown outcome. Its retry key is kept only on this page: if you leave, the same command can no longer be retried and its original outcome can no longer be recovered here. Keep editing to retry it, or discard it and review the table before sending a new command.`,
  )
  useUnsavedWorkGuard(
    `project-live-table-save-${tableId}`,
    'Save as data pool',
    Boolean(pendingSave),
    () => { setPendingSave(null); setSaveError('') },
    undefined,
    `A save of ${table?.name || 'this table'} as data pool "${pendingSave?.output_pool_name || ''}" has an unknown outcome. Its request is kept only on this page: if you leave, saving again can make a second data pool. Keep editing to save again, or discard it and check the data pool list first.`,
  )
  const discardPendingSave = (message: string) => { setPendingSave(null); setSaveResult(null); setSaveError(message) }
  const saveAsPool = async (saveTable: ProjectLiveTableView, name: string) => {
    if (saveBusy) return
    const previous = pendingSave
    if (previous && previous.expected_instance_id !== saveTable.instance_id) {
      // The table was reset since: the same request would read the old instance,
      // and a new one could make a second pool. Say so before anything is sent.
      discardPendingSave(`The table was reset since the earlier save, which may have created a data pool named "${previous.output_pool_name}". Check the list, then save again to copy the current rows.`)
      return
    }
    const body = previous ?? { idempotency_key: randomRequestKey(), expected_instance_id: saveTable.instance_id, output_pool_name: name }
    // Uncertain until answered, so leaving while it is out asks first.
    setPendingSave(body)
    setSaveBusy(true); setSaveError(''); setSaveResult(null)
    try {
      const result = await api.saveProjectLiveTableAsPool(projectId, saveTable.id, body)
      // The page learns of the new pool even if this detail has gone away.
      onPoolSaved?.(result.data_pool)
      if (!mounted.current) return
      setPendingSave(null); setSaveResult(result)
    } catch (cause) {
      if (!mounted.current) return
      const status = cause instanceof ApiError ? cause.status : 0
      const message = getErrorMessage(cause, 'The table was not saved.')
      // No answer, a server failure, or a success whose body could not be read
      // can all follow the commit; only a 4xx says nothing was saved.
      if (status === 0 || status < 400 || status >= 500) {
        setSaveError(`${message} The data pool may have been created. Select Save again without changing the name: the same request never makes a second data pool.`)
      } else if (status === 429) {
        // Busy or out of room: nothing was saved by this attempt, and an earlier
        // uncertain one stays as it was.
        setPendingSave(previous)
        setSaveError(/busy/i.test(message) ? 'Another preview, export or save is running. Try again in a moment.' : message)
      } else if (previous) {
        // A refusal of the resend (signed out, access changed, table gone) says
        // nothing about the earlier attempt, which may still have saved.
        setSaveError(`${message} The earlier attempt may still have created the data pool "${body.output_pool_name}". Save again sends the same request once this is resolved.`)
      } else {
        setPendingSave(null)
        setSaveError(message)
      }
    } finally { if (mounted.current) setSaveBusy(false) }
  }
  // Callbacks change identity on every render; the poll reads the latest without restarting.
  const onTableRef = useRef(onTable)
  onTableRef.current = onTable
  const onUnavailableRef = useRef(onUnavailable)
  onUnavailableRef.current = onUnavailable
  const onChangedRef = useRef(onChanged)
  onChangedRef.current = onChanged
  const archivedRef = useRef(archived)
  archivedRef.current = archived
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; currentTable.current = null } }, [])
  useEffect(() => {
    previewEpoch.current++
    setRows(null)
    setRowsExhausted(false)
    setPreviewSearchQuery('')
    setPreviewSearchColumn('')
    setPreviewColumnFilters({})
    setPreviewSort(null)
    setFilteredSaveOpen(false)
    setFilteredSaveSnapshot(null)
    setFilteredSaveError('')
    filteredSaveKeyRef.current = null
  }, [projectId, tableId])
  useEffect(() => {
    const abort = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    let gone = false
    const read = async () => {
      try {
        const result = await api.getProjectLiveTable(projectId, tableId, { signal: abort.signal })
        if (abort.signal.aborted) return
        const prior = currentTable.current
        currentTable.current = result
        setTable(result)
        onTableRef.current?.(result)
        setMetadataError('')
        if (prior?.instance_id !== result.instance_id || prior?.stats?.revision !== result.stats?.revision || !result.permissions.can_view) setReconciliationReviewed(false)
        setRows(previous => prior?.instance_id === result.instance_id && previous?.revision === result.stats?.revision && result.permissions.can_view ? previous : null)
        if (!result.permissions.can_view || (prior && prior.instance_id !== result.instance_id)) { setEdit(null); setValues({}); setOperation('append') }
      } catch (cause) {
        if (!abort.signal.aborted) {
          currentTable.current = null; setTable(null); setRows(null); setReconciliationReviewed(false)
          if (cause instanceof ApiError && [401, 403, 404].includes(cause.status)) { setEdit(null); setValues({}) }
          // A 404 is final: the table is gone, or an archived table's retained data expired. Stop polling it.
          if (cause instanceof ApiError && cause.status === 404) {
            gone = true
            setMetadataError(archivedRef.current ? 'This archived table\'s retained data has expired, so it can no longer be inspected.' : 'This table is no longer available in this project.')
            // The list may still show it; let it catch up.
            onChangedRef.current()
            return
          }
          if (cause instanceof ApiError && cause.status >= 500) onUnavailableRef.current?.()
          setMetadataError(getErrorMessage(cause, 'Unable to refresh the table.'))
        }
      }
      finally { if (!abort.signal.aborted && !gone) timer = setTimeout(() => void read(), 5000) }
    }
    void read()
    return () => { abort.abort(); clearTimeout(timer) }
  }, [api, projectId, tableId, refresh])
  const loadRows = async (append = false) => {
    if (!table?.stats?.revision || busy) return
    if (append && (!rows || rowsExhausted || rows.revision !== table.stats.revision || rows.rows.length >= rows.total)) return
    const nextOffset = append && rows ? rows.rows.length : 0
    setBusy(true); setError(''); setReconciliationReviewed(false)
    if (!append) setRowsExhausted(false)
    const epoch = ++previewEpoch.current
    try {
      const result = await api.getProjectLiveTableRows(projectId, tableId, table.instance_id, table.stats.revision, nextOffset)
      if (mounted.current && previewEpoch.current === epoch && currentTable.current?.instance_id === table.instance_id && currentTable.current?.stats?.revision === result.revision && currentTable.current?.permissions.can_view) {
        setReconciliationReviewed(false)
        if (append && result.rows.length === 0) setRowsExhausted(true)
        setRows(previous => {
          if (!append || !previous || previous.revision !== result.revision) return result
          const seen = new Set(previous.rows.map(row => row.id).filter(Boolean))
          const fresh = result.rows.filter(row => !row.id || !seen.has(row.id))
          return { ...result, rows: [...previous.rows, ...fresh] }
        })
      }
    } catch (cause) { if (mounted.current) { setRows(null); setRowsExhausted(false); setError(getErrorMessage(cause, 'Unable to preview rows. Refresh the table and try again.')); setRefresh(value => value + 1) } }
    finally { if (mounted.current) setBusy(false) }
  }
  const mutate = async (retry?: ProjectLiveTableMutation) => {
    if (!table?.stats?.revision || busy) return
    const command = retry || { idempotency_key: randomRequestKey(), issued_at: new Date().toISOString(), expected_instance_id: edit?.instance || table.instance_id, expected_revision: edit?.revision || table.stats.revision, operation, ...(edit ? table.profile === 'native_queue' ? { record_id: edit.id, expected_version: edit.version } : { position: edit.position } : {}), ...(operation === 'append' || operation === 'update' ? { values } : { columns }), ...(operation === 'increment' ? { delta } : {}) }
    setBusy(true); setError(''); setNotice(''); setReconciliationReviewed(false)
    try {
      const response = await api.mutateProjectLiveTable(projectId, tableId, command)
      if (!mounted.current) return
      if (response.result.status !== 'ok') {
        setPending(null); setPendingExpired(false); setRows(null); setRefresh(value => value + 1)
        setError(`The command did not change the table (${response.result.status.replace(/_/g, ' ')}). Your draft is preserved; preview the current row before trying again.`)
        return
      }
      setPending(null); setPendingExpired(false); setNotice(`${response.replayed ? 'Original outcome recovered' : 'Command completed'}: ${response.result.status}. Revision ${response.result.revision}.`)
      setEdit(null); setValues({}); setOperation('append'); setRows(null); setRefresh(value => value + 1); onChanged()
    } catch (cause) {
      if (!mounted.current) return
      // A retry rejection cannot disprove a prior commit. Initial auth failures
      // can also follow a commit because the server rechecks access afterward.
      const unknown = !!retry || !(cause instanceof ApiError) || ![400, 409, 422].includes(cause.status)
      const expired = cause instanceof ApiError && cause.status === 410
      setPending(unknown ? command : null); setRows(null); setRefresh(value => value + 1)
      setPendingExpired(unknown && expired)
      setError(`${getErrorMessage(cause, 'The command outcome is unknown.')} ${expired ? 'The original outcome can no longer be recovered. Preview and review the table before clearing this pending command.' : unknown ? 'Retain and retry the same command when access and capacity allow; its original outcome is still unknown.' : 'Your draft is preserved. Refresh and review the current row before applying it again.'}`)
    } finally { if (mounted.current) setBusy(false) }
  }
  const changeLifecycle = async () => {
    if (!table?.stats?.revision || busy || !reason.trim() || !confirmed) return
    setBusy(true); setError('')
    try {
      await api.changeProjectLiveTableLifecycle(projectId, tableId, { action: lifecycle, expected_config_revision: table.config_revision, expected_instance_id: table.instance_id, expected_revision: table.stats.revision, reason: reason.trim() })
      if (mounted.current) { setRows(null); setEdit(null); setValues({}); setOperation('append'); setReason(''); setConfirmed(false); setRefresh(value => value + 1); onChanged() }
    } catch (cause) { if (mounted.current) { setRows(null); setError(`${getErrorMessage(cause, 'Unable to change the lifecycle.')} Refresh before retrying.`); setRefresh(value => value + 1) } }
    finally { if (mounted.current) setBusy(false) }
  }
  const exportRows = async () => {
    if (!table?.stats?.revision || busy) return
    setBusy(true); setError('')
    try {
      const data = await api.exportProjectLiveTable(projectId, tableId, table.instance_id, table.stats.revision)
      if (!mounted.current) return
      const current = currentTable.current
      if (!current?.permissions.can_view || current.instance_id !== table.instance_id || current.stats?.revision !== table.stats.revision) {
        setError('Table access or revision changed while exporting. Refresh and review the table before exporting again.')
        return
      }
      const url = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' }))
      const link = document.createElement('a'); link.href = url; link.download = `live-table-${table.id}.json`; link.click(); setTimeout(() => URL.revokeObjectURL(url), 1000)
    } catch (cause) { if (mounted.current) setError(getErrorMessage(cause, 'Unable to export the table.')) }
    finally { if (mounted.current) setBusy(false) }
  }
  const previewGridRows = useMemo(() => (
    rows ? rows.rows.map((row, index) => ({
      id: row.id || `position-${index + 1}`,
      values: row.values,
      status: row.state && row.state !== 'available' ? row.state : undefined,
    })) : []
  ), [rows])
  const previewMatchedCount = useMemo(() => {
    if (!rows) return 0
    return gridView(previewGridRows, rows.columns, previewSearchQuery, previewSearchColumn, previewSort, previewColumnFilters).length
  }, [rows, previewGridRows, previewSearchQuery, previewSearchColumn, previewSort, previewColumnFilters])
  const previewFilterQuery = useMemo<DataPoolFilterQueryInput>(() => ({
    search: previewSearchQuery.trim() || undefined,
    search_column: previewSearchColumn.trim() || undefined,
    column_filters: hasActiveColumnFilters(previewColumnFilters) ? previewColumnFilters : undefined,
    sort: previewSort?.column || undefined,
    order: previewSort?.direction || undefined,
  }), [previewSearchQuery, previewSearchColumn, previewColumnFilters, previewSort])
  const previewColumnBadges = useMemo(() => {
    const badges: Record<string, string> = {}
    for (const link of scriptUses ?? []) {
      for (const col of link.read_columns ?? []) {
        if (col && !badges[col]) badges[col] = 'Script'
      }
    }
    return Object.keys(badges).length > 0 ? badges : undefined
  }, [scriptUses])

  const saveFilteredLiveTableAsPool = async (name: string): Promise<boolean> => {
    const targetTableId = table?.id ?? tableId
    const expectedInstanceId = filteredSaveSnapshot?.instanceId ?? table?.instance_id
    if (!expectedInstanceId || filteredSaveBusy) return false
    if (filteredSaveSnapshot && table && table.instance_id !== filteredSaveSnapshot.instanceId) {
      setFilteredSaveError('The live table was reset since this preview. Close this dialog, preview the current rows, and save again.')
      return false
    }
    setFilteredSaveBusy(true)
    setFilteredSaveError('')
    const activeQuery = filteredSaveSnapshot?.filterQuery ?? previewFilterQuery
    const sig = JSON.stringify({
      projectId,
      tableId: targetTableId,
      instanceId: expectedInstanceId,
      name,
      filterQuery: activeQuery,
    })
    if (filteredSaveKeyRef.current?.sig !== sig) {
      filteredSaveKeyRef.current = { sig, key: randomRequestKey() }
    }
    try {
      const result = await api.saveProjectLiveTableAsPool(projectId, targetTableId, {
        idempotency_key: filteredSaveKeyRef.current.key,
        expected_instance_id: expectedInstanceId,
        output_pool_name: name,
        filter_query: activeQuery,
      })
      filteredSaveKeyRef.current = null
      onPoolSaved?.(result.data_pool)
      if (!mounted.current) return true
      setFilteredSaveOpen(false)
      setFilteredSaveSnapshot(null)
      setSaveResult(result)
      setNotice(`Saved ${groupThousands(result.row_count)} filtered ${result.row_count === 1 ? 'row' : 'rows'} as data pool "${result.data_pool.name}".`)
      return true
    } catch (cause) {
      if (cause instanceof ApiError && cause.status >= 400 && cause.status < 500 && cause.status !== 408 && cause.status !== 429) {
        filteredSaveKeyRef.current = null
      }
      if (mounted.current) {
        setFilteredSaveError(getErrorMessage(cause, 'Unable to save filtered rows as data pool.'))
      }
      return false
    } finally {
      if (mounted.current) setFilteredSaveBusy(false)
    }
  }

  const lifecycleBlock = table && (lifecycle === 'reset' || lifecycle === 'archive') ? projectTableLifecycleBlock(table, lifecycle) : null
  const reviewedRow = edit && rows && rows.revision === table?.stats?.revision ? table?.profile === 'native_queue' ? rows.rows.find(row => row.id === edit.id) : rows.rows[edit.position - 1] : undefined
  return <section className="settings-subsection" aria-label="Project live table details">
    {error && <p role="alert">{error}</p>}{metadataError && <p role="alert">{metadataError}</p>}{notice && <p role="status">{notice}</p>}
    {!table && metadataError && <button type="button" className="btn btn-ghost" onClick={() => setRefresh(value => value + 1)}>Try again</button>}
    {!table ? !error && !metadataError && <LoadingState what="table details" inline /> : <>
      <h3>{table.name}</h3><p className="test-data-banner">{table.state === 'archived' ? 'This live table is archived. Runs cannot attach to it, and its retained data can be inspected until retention ends.' : 'Runs change these rows while they run. Values load only when you preview.'}</p>{uses && <SharedAssetUsedBy kind="scenario" projectId={projectId} uses={uses} none="No scenario binds this table yet." />}{scriptUses !== undefined && <SharedAssetUsedBy kind="script" label="Linked by" projectId={projectId} uses={scriptUses} none="No script links this live table yet." />}<p>Project scope · {profileLabel(table.profile)} · {table.state} · Configuration revision {table.config_revision} · Data revision {table.stats?.revision || 'Unavailable'}</p>
      <p>Instance <code>{table.instance_id}</code>. Finishing a run detaches it; it does not clear or close this table.</p>
      <p>Available: {table.stats?.counts?.available ?? 'Unknown'} · Leased: {table.stats?.counts?.leased ?? 'Unknown'} · Size: {table.stats?.data_bytes ?? 'Unknown'} bytes · Capacity: {table.stats?.capacity?.max_rows ?? 'Unknown'} rows, {table.stats?.capacity?.max_bytes ?? 'Unknown'} bytes.</p>
      <p>Command retries retain the original outcome for {table.stats?.capacity?.retry_window_ms ? `${table.stats.capacity.retry_window_ms / 1000} seconds` : 'the configured retry window'}. After that window, inspect the table before starting a new command.</p>
      <h4>Attached runs</h4>{!table.attachments?.length ? <EmptyState compact title="No runs attached." hint="Runs that bind this table are listed here while they are attached." /> : <ul>{table.attachments.map((attachment, index) => <li key={attachment.id || index}><a href={`#/test/${encodeURIComponent(attachment.run_id)}?projectId=${encodeURIComponent(projectId)}`}>{attachment.run_id}</a> · {attachment.group_name} · {attachment.alias} · {attachment.state}</li>)}</ul>}
      <p>Preview and export reveal test data and are audited. Each preview is bound to the instance and revision shown above.</p>
      <div className="project-live-table-actions"><button type="button" className="btn btn-secondary" disabled={busy || !table.permissions.can_view || !table.stats?.revision} onClick={() => void loadRows()}>Preview up to 100 rows</button><button type="button" className="btn btn-secondary" disabled={busy || !table.permissions.can_view || !table.stats?.revision} onClick={() => void exportRows()}>Export table</button><button type="button" className="btn btn-ghost" onClick={() => { previewEpoch.current++; setRows(null); setReconciliationReviewed(false); setEdit(null); setValues({}); setOperation('append') }}>Hide row values</button><button type="button" className="btn btn-ghost" onClick={() => setRefresh(value => value + 1)}>Refresh table</button></div>
      {table.permissions.can_mutate && table.permissions.can_view && <SaveTableAsPool table={table} pending={pendingSave} busy={saveBusy} error={saveError} saved={saveResult} onSave={name => void saveAsPool(table, name)} onDiscardPending={discardPendingSave} onOpenPool={onOpenPool} />}
      {rows && <><p>Preview revision {rows.revision} · {rows.total ? `Showing 1–${Math.min(rows.rows.length, rows.total)} of ${rows.total} rows` : '0 of 0 rows'}{busy ? ' · Loading…' : !rowsExhausted && rows.rows.length < rows.total ? ' · scroll for more' : ''}.</p><DataRowGrid label="Project live table rows" columns={rows.columns} firstRowNumber={1} markEmpty searchable searchQuery={previewSearchQuery} onSearchQueryChange={setPreviewSearchQuery} searchColumn={previewSearchColumn} onSearchColumnChange={setPreviewSearchColumn} sortable sort={previewSort} onSortChange={setPreviewSort} filterable columnFilters={previewColumnFilters} onColumnFiltersChange={setPreviewColumnFilters} resizableColumns columnBadges={previewColumnBadges} filterActions={table.permissions.can_mutate && table.permissions.can_view ? <button type="button" className="btn btn-sm btn-primary" disabled={filteredSaveBusy || !table.stats?.revision} onClick={() => {
        setFilteredSaveError('')
        setFilteredSaveSnapshot({
          sourceName: table.name,
          count: previewMatchedCount,
          countNote: rows.rows.length < rows.total
            ? `Preview currently loaded ${groupThousands(rows.rows.length)} of ${groupThousands(rows.total)} rows; saving will filter all ${groupThousands(rows.total)} rows on the server.`
            : undefined,
          filterQuery: previewFilterQuery,
          revision: rows.revision,
          instanceId: table.instance_id,
        })
        setFilteredSaveOpen(true)
      }}>Save filtered as data pool…</button> : undefined} rows={previewGridRows} onScrollNearBottom={() => { if (!busy && !rowsExhausted && rows.rows.length < rows.total) void loadRows(true) }} rowActions={(_gridRow, rowNumber) => {
        const index = rowNumber - 1
        const row = rows.rows[index]
        return <button type="button" className="btn btn-ghost" aria-label={`Edit row ${rowNumber}`} disabled={!table.permissions.can_mutate || table.state !== 'active' || row.state === 'leased' || busy || !!pending} onClick={() => { setEdit({ ...row, position: index + 1, revision: rows.revision, instance: table.instance_id }); setValues({ ...row.values }); setOperation('update'); setColumns([]) }}>Edit row</button>
      }} /></>}
      {table.permissions.can_mutate && table.state === 'quiesced' && <p role="status">This table is quiesced. Resume it before applying new row changes.</p>}
      {table.permissions.can_mutate && table.state !== 'archived' && <fieldset disabled={busy || !!pending || table.state !== 'active'}><legend>{edit ? `Edit row ${edit.id} at version ${edit.version}` : 'Append a row'}</legend>
        <p>{edit ? 'Edits require the row version to match and reject leased rows. A conflict keeps your draft for review.' : 'Select the cells to include. An unchecked cell remains absent; a checked empty field is an empty string.'}</p>
        {edit && reviewedRow && edit.revision !== rows?.revision && <button type="button" className="btn btn-secondary" onClick={() => setEdit({ ...reviewedRow, position: edit.position, revision: rows!.revision, instance: table.instance_id })}>Use reviewed row version and keep my draft</button>}
        {edit && <label>Operation<select value={operation} onChange={event => setOperation(event.target.value as ProjectLiveTableMutation['operation'])}><option value="update">Conditional update</option><option value="clear">Clear selected cells</option><option value="increment">Increment a cell</option></select></label>}
        <div className="settings-grid">{table.columns.map(column => <label key={column}><span><input type="checkbox" aria-label={`${operation === 'clear' || operation === 'increment' ? 'Select' : 'Include'} ${column}`} checked={operation === 'clear' || operation === 'increment' ? columns.includes(column) : Object.prototype.hasOwnProperty.call(values, column)} onChange={event => {
          if (operation === 'clear' || operation === 'increment') setColumns(event.target.checked ? operation === 'increment' ? [column] : [...columns, column] : columns.filter(value => value !== column))
          else setValues(previous => { const next = { ...previous }; if (event.target.checked) next[column] = ''; else delete next[column]; return next })
        }} />{column}</span>{operation !== 'clear' && operation !== 'increment' && <input aria-label={`Value for ${column}`} disabled={!Object.prototype.hasOwnProperty.call(values, column)} value={values[column] ?? ''} onChange={event => setValues({ ...values, [column]: event.target.value })} />}</label>)}</div>
        {operation === 'increment' && <label>Integer delta<input value={delta} inputMode="numeric" maxLength={20} onChange={event => setDelta(event.target.value)} aria-invalid={!decimalInteger(delta)} /></label>}
        <button type="button" className="btn btn-primary" disabled={!table.stats?.revision || ((operation === 'append' || operation === 'update') && !Object.keys(values).length) || ((operation === 'clear' || operation === 'increment') && !columns.length) || (operation === 'increment' && !decimalInteger(delta))} onClick={() => void mutate()}>{edit ? 'Apply row change' : 'Append row'}</button>
        {edit && <button type="button" className="btn btn-ghost" onClick={() => { setEdit(null); setValues({}); setOperation('append') }}>Cancel row edit</button>}
      </fieldset>}
      {pending && <div><p role="status">A command needs reconciliation. Its original key and payload are retained. <button type="button" className="btn btn-secondary" disabled={busy || !table.permissions.can_mutate || pendingExpired} onClick={() => void mutate(pending)}>Retry same command</button></p>
        {!table.permissions.can_mutate && <p>Current data-management permission is required to recover the outcome.</p>}
        {pendingExpired && <><p>The retry window expired. The earlier command may have completed. Review a current preview and retained evidence before clearing its identity; clearing it sends no new command.</p><label><input type="checkbox" aria-label="Confirm reconciliation review" disabled={busy || !rows || rows.revision !== table.stats?.revision} checked={reconciliationReviewed} onChange={event => setReconciliationReviewed(event.target.checked)} />I reviewed the table and understand that the earlier command may have completed.</label><button type="button" className="btn btn-secondary" disabled={busy || !table.permissions.can_mutate || !reconciliationReviewed || !rows || rows.revision !== table.stats?.revision} onClick={() => { setPending(null); setPendingExpired(false); setReconciliationReviewed(false); setEdit(null); setValues({}); setColumns([]); setOperation('append'); setError(''); setNotice('Pending command cleared after review. No new command was sent.') }}>Clear pending command after review</button></>}
      </div>}
      {table.permissions.can_admin && <details><summary>Table lifecycle</summary><fieldset disabled={busy || !!pending}><legend>Governed lifecycle action</legend><label>Action<select value={lifecycle} onChange={event => { setLifecycle(event.target.value as ProjectLiveTableLifecycle['action']); setConfirmed(false) }}><option value="quiesce">Quiesce — stop new attachments</option><option value="resume">Resume — allow new attachments</option><option value="reset">Reset — create a fresh instance</option><option value="archive">Archive table</option></select></label><p>Reset and archive require quiescence, all attachment retry windows to finish and no leases. Reset changes the instance identity; old capabilities cannot be reused.</p>{lifecycleBlock && <p role="status">{lifecycleBlock}</p>}{lifecycle !== 'resume' && uses && uses.length > 0 && <SharedAssetUsedBy kind="scenario" label="This affects the runs of" projectId={projectId} uses={uses} none="" />}<label>Reason<textarea value={reason} maxLength={1024} onChange={event => setReason(event.target.value)} /></label><label><input type="checkbox" checked={confirmed} onChange={event => setConfirmed(event.target.checked)} />I confirm this lifecycle change for {table.name}.</label><button type="button" className="btn btn-secondary" disabled={!!lifecycleBlock || !confirmed || !reason.trim() || !table.stats?.revision} onClick={() => void changeLifecycle()}>Apply lifecycle change</button></fieldset></details>}
    </>}
    <SaveFilteredPoolDialog
      open={filteredSaveOpen}
      sourceName={filteredSaveSnapshot?.sourceName ?? table?.name ?? tableId}
      matchedCount={filteredSaveSnapshot?.count ?? previewMatchedCount}
      countNote={
        filteredSaveSnapshot && table && table.instance_id !== filteredSaveSnapshot.instanceId
          ? `The live table was reset since this preview (new instance ${table.instance_id}). Close this dialog, preview the current rows, and save again.`
          : filteredSaveSnapshot && table?.stats?.revision && table.stats.revision !== filteredSaveSnapshot.revision
            ? `The table updated to revision ${table.stats.revision} while this dialog was open; saving evaluates your filters against the live table's current active rows.`
            : filteredSaveSnapshot?.countNote
      }
      filterQuery={filteredSaveSnapshot?.filterQuery ?? previewFilterQuery}
      allowDescription={false}
      busy={filteredSaveBusy}
      submitDisabled={Boolean(filteredSaveSnapshot && table && table.instance_id !== filteredSaveSnapshot.instanceId)}
      error={filteredSaveError}
      onSave={name => saveFilteredLiveTableAsPool(name)}
      onCancel={() => { if (!filteredSaveBusy) { setFilteredSaveOpen(false); setFilteredSaveSnapshot(null) } }}
    />
  </section>
}

/**
 * Saves one consistent snapshot of the table as a new data pool. The table is
 * not changed. One request identity is kept until the save is known to have
 * finished or been refused, so trying again after an uncertain failure finds
 * the pool the first attempt made instead of making a second one.
 */
function SaveTableAsPool({ table, pending, busy, error, saved, onSave, onDiscardPending, onOpenPool }: {
  table: ProjectLiveTableView
  /** The request whose outcome is unknown, kept verbatim so trying again is the same request. */
  pending: ProjectLiveTableSaveAsPool | null
  /** A request is out; after a remount too, so it is never sent twice at once. */
  busy: boolean
  error: string
  saved: ProjectLiveTableSaveAsPoolResponse | null
  onSave: (name: string) => void
  /** Drops the pending request, showing why. */
  onDiscardPending: (message: string) => void
  onOpenPool?: (poolId: string) => void
}) {
  // After a remount the pending request's name is the one to save again.
  const [name, setName] = useState(() => pending?.output_pool_name ?? `${table.name} snapshot`)
  const [open, setOpen] = useState(Boolean(pending || busy))
  useEffect(() => { if (pending) setOpen(true) }, [pending])
  const rename = (next: string) => {
    setName(next)
    // Another name is another save. An earlier one whose outcome is unknown may
    // still have created its pool, so say which name to look for.
    if (pending) onDiscardPending(`The earlier save may have created a data pool named "${pending.output_pool_name}". Check the list before saving again.`)
  }
  const save = () => {
    const trimmed = name.trim()
    if (trimmed && !busy) onSave(trimmed)
  }
  // The form opens for an unknown outcome, also after a remount, and otherwise
  // stays as the user leaves it: clearing the outcome never closes it.
  return <details className="project-live-table-save-as-pool" open={open} onToggle={event => setOpen(event.currentTarget.open)}><summary>Save as data pool</summary>
    <fieldset disabled={busy}><legend>Save the rows as a new data pool</legend>
      <p>Copies every row of this instance, as it is at one revision, into a new data pool. The table is not changed. Rows a worker holds leased, and quarantined rows, are saved as disabled rows, which runs skip, so work in progress is not done twice.</p>
      <p>Anyone who can view the project can read the new data pool&apos;s rows, without the audit that previews and exports of this table record.</p>
      <label>Data pool name<input value={name} maxLength={256} onChange={event => rename(event.target.value)} /></label>
      {error && <p role="alert">{error}</p>}
      {!error && !busy && pending && <p role="status">{`An earlier save as data pool "${pending.output_pool_name}" has an unknown outcome. Select Save again: the same request never makes a second data pool.`}</p>}
      {saved && <p role="status">{`${saved.replayed ? 'Already saved' : 'Saved'} ${groupThousands(saved.row_count)} ${saved.row_count === 1 ? 'row' : 'rows'} as data pool "${saved.data_pool.name}"${saved.revision ? ` (table revision ${saved.revision})` : ''}.${saved.leased_rows ? ` ${groupThousands(saved.leased_rows)} ${saved.leased_rows === 1 ? 'row was' : 'rows were'} leased by workers and saved as disabled rows; enable them in the data pool once that work is settled.` : saved.replayed ? ' Rows that workers held leased then, if any, were saved as disabled rows.' : ''}`} {onOpenPool && <button type="button" className="btn btn-ghost btn-sm" onClick={() => onOpenPool(saved.data_pool.id)}>{`Open ${saved.data_pool.name}`}</button>}</p>}
      <button type="button" className="btn btn-secondary" disabled={!name.trim() || !table.stats?.revision} onClick={save}>{busy ? 'Saving…' : pending ? 'Save again' : 'Save as data pool'}</button>
    </fieldset>
  </details>
}

