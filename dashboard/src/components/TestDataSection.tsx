import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { ApiError } from '../hooks/apiClient'
import { useApi } from '../hooks/useApi'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import type { Project, SharedDataPoolListEntry } from '../types'
import type { ProjectLiveTableView } from '../types/projectLiveTables'
import type { SharedAssetScenarioUse, SharedAssetScriptUse } from '../types/sharedAssets'
import { getErrorMessage } from '../utils/errorUtils'
import { DataPoolCreateForm, DataPoolDeleteDialog, DataPoolDetail } from './DataPoolsManager'
import { ProjectLiveTableCreateForm, ProjectTableDetail, type LiveTableSeedRequest } from './ProjectLiveTablesPanel'
import { projectLiveTableCreateGuardId } from './projectLiveTableModel'
import { announceProjectLiveTablesChanged } from './projectLiveTablesEvents'
import type { TestDataKind } from './sharedAssetsNavigation'
import { dataPoolDraftGuardId, useDataPoolsController } from './useDataPoolsController'
import { dataPoolColumnNames } from './scenarioDataBindingModel'
import { useSharedAssetUsage } from './useSharedAssetUsage'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import './ProjectLiveTablesPanel.css'
import './TestDataSection.css'
import { groupThousands } from '../utils/numberFormat'

type Filter = 'all' | TestDataKind

// Project live table ids carry this prefix; data pool ids are bare UUIDs.
const LIVE_TABLE_ID_PREFIX = 'project-table-'
// What a seed can hold at most: a live table's columns and rows.
const MAX_LIVE_TABLE_COLUMNS = 128
const MAX_LIVE_TABLE_ROWS = 100_000
const USAGE_KINDS = ['data_pools', 'live_tables'] as const

type Row =
  | { kind: 'snapshot'; id: string; name: string; archived: boolean; pool: SharedDataPoolListEntry }
  | { kind: 'live'; id: string; name: string; archived: boolean; table: ProjectLiveTableView }

type LiveList =
  | { status: 'loading' }
  | { status: 'ready' }
  /** The domain's administrator turned live tables off. */
  | { status: 'off' }
  | { status: 'failed'; error: string; policyUnavailable: boolean }

const rowKey = (kind: TestDataKind, id: string) => `${kind}:${id}`
const profileLabel = (profile: string) => profile === 'native_queue' ? 'Work queue' : 'Shared columns'

/** "Used by N scenarios, M scripts": distinct scenarios and scripts, as one can use a pool under several names. */
function usedByText(uses: SharedAssetScenarioUse[] | undefined, scriptUses?: SharedAssetScriptUse[]): string {
  if (!uses) return ''
  const scenarios = new Set(uses.map(use => use.id)).size
  const scripts = new Set((scriptUses || []).map(use => use.id)).size
  if (scenarios === 0 && scripts === 0) return 'Not used by a script'
  const parts = [
    scenarios ? `${scenarios} ${scenarios === 1 ? 'scenario' : 'scenarios'}` : '',
    scripts ? `${scripts} ${scripts === 1 ? 'script' : 'scripts'}` : '',
  ].filter(Boolean)
  return `Used by ${parts.join(', ')}`
}

function rowsText(count: number | null | undefined): string {
  return typeof count === 'number' ? `${groupThousands(count)} ${count === 1 ? 'row' : 'rows'}` : ''
}

function stateChip(row: Row): string {
  if (row.kind === 'snapshot') return row.archived ? 'Archived' : ''
  switch (row.table.state) {
    case 'quiescing': return 'Quiescing'
    case 'quiesced': return 'Quiesced'
    case 'archived': return 'Archived'
    default: return ''
  }
}

/** Why a pool cannot seed a live table, or null when it can. */
function promoteBlock(pool: SharedDataPoolListEntry): string | null {
  if (pool.archived_at) return 'Archived: cannot seed a live table'
  if (dataPoolColumnNames(pool).length > MAX_LIVE_TABLE_COLUMNS) return `Over ${MAX_LIVE_TABLE_COLUMNS} columns: too wide for a live table`
  if ((pool.row_count ?? 0) > MAX_LIVE_TABLE_ROWS) return `Over ${groupThousands(MAX_LIVE_TABLE_ROWS)} rows: too long for a live table`
  return null
}

/** Name order without regard to case, then pools before tables, then id: names are not unique. */
function compareRows(left: Row, right: Row): number {
  return left.name.localeCompare(right.name, undefined, { sensitivity: 'base' })
    || (left.kind === right.kind ? 0 : left.kind === 'snapshot' ? -1 : 1)
    || left.id.localeCompare(right.id)
}

/** The project's live tables; a disabled domain feature is a state of its own, not a failure. */
function useLiveTableList(projectId: string) {
  const api = useApi()
  const [tables, setTables] = useState<ProjectLiveTableView[]>([])
  const [list, setList] = useState<LiveList>({ status: 'loading' })
  const generation = useRef(0)
  const load = useCallback(async (): Promise<ProjectLiveTableView[] | null> => {
    const current = ++generation.current
    try {
      const response = await api.listProjectLiveTables(projectId)
      if (current !== generation.current) return null
      const listed = response.tables || []
      setTables(listed)
      setList({ status: 'ready' })
      return listed
    } catch (cause) {
      if (current !== generation.current) return null
      if (cause instanceof ApiError && cause.status === 403 && cause.code === 'domain_feature_disabled') {
        setTables([])
        setList({ status: 'off' })
        return null
      }
      // A failed reload keeps the tables already shown.
      setList({ status: 'failed', error: getErrorMessage(cause, 'Unable to load project live tables.'), policyUnavailable: cause instanceof ApiError && cause.code === 'domain_feature_policy_unavailable' })
      return null
    }
  }, [api, projectId])
  useEffect(() => {
    setTables([])
    setList({ status: 'loading' })
    void load()
    const loads = generation
    return () => { loads.current++ }
  }, [load])
  // The open table's poll keeps its row's name and state current.
  const patchTable = useCallback((table: ProjectLiveTableView) => {
    setTables(current => current.some(candidate => candidate.id === table.id && (candidate.name !== table.name || candidate.state !== table.state))
      ? current.map(candidate => candidate.id === table.id ? { ...candidate, name: table.name, state: table.state } : candidate)
      : current)
  }, [])
  const addTable = useCallback((table: ProjectLiveTableView) => {
    setTables(current => current.some(candidate => candidate.id === table.id) ? current : [...current, table])
  }, [])
  return { tables, list, load, patchTable, addTable }
}

/**
 * Shared assets › Test data: the project's data pools and project live tables
 * in one list, each badged Snapshot or Live, with the selected item's own
 * editor beneath it. The two stay separate objects with their own endpoints,
 * permissions and editors; only the presentation is shared.
 */
export default function TestDataSection({ project, canManage, resourceId, initialKind }: {
  project: Project
  /** Whether the viewer may create and change pools and tables (manage_data_pools). */
  canManage: boolean
  /** A pool or table a link names. */
  resourceId?: string
  /** The filter the address asks for on arrival. */
  initialKind?: TestDataKind
}) {
  const runner = useNavigationGuardRunner()
  const { usage, error: usageError, refresh: refreshUsage } = useSharedAssetUsage(project.id, USAGE_KINDS)
  const poolUses = useCallback((id: string) => usage ? usage.data_pools?.[id] || [] : undefined, [usage])
  const poolScriptUses = useCallback((id: string) => usage ? usage.data_pool_scripts?.[id] || [] : undefined, [usage])
  const tableUses = useCallback((id: string) => usage ? usage.live_tables?.[id] || [] : undefined, [usage])
  const tableScriptUses = useCallback((id: string) => usage ? usage.live_table_scripts?.[id] || [] : undefined, [usage])
  const c = useDataPoolsController({ activeProject: project, poolUses, poolScriptUses, refreshUsage, canManage })
  const live = useLiveTableList(project.id)
  const [liveSelected, setLiveSelected] = useState('')
  const [filter, setFilter] = useState<Filter>(initialKind ?? 'all')
  const [showArchived, setShowArchived] = useState(false)
  const [newOpen, setNewOpen] = useState(false)
  const [newKind, setNewKind] = useState<'pool' | 'live'>('pool')
  const [seedRequest, setSeedRequest] = useState<LiveTableSeedRequest>()
  // Once the live form was chosen, its draft stays reachable even while creation is unavailable.
  const [liveFormChosen, setLiveFormChosen] = useState(false)
  const [liveUnservable, setLiveUnservable] = useState(false)
  const [link, setLink] = useState<{ state: 'pending' | 'resolved' | 'unresolved'; message: string }>(() => ({ state: resourceId ? 'pending' : 'resolved', message: '' }))
  const [focusRequest, setFocusRequest] = useState<{ target: 'detail' } | { target: 'new' } | { target: 'row'; key: string } | { target: 'index'; index: number } | null>(null)
  const detailRef = useRef<HTMLDivElement | null>(null)
  const newRef = useRef<HTMLDivElement | null>(null)
  const rowButtons = useRef(new Map<string, HTMLButtonElement>())

  const liveOff = live.list.status === 'off'
  const liveCreatable = canManage && live.list.status === 'ready' && !liveUnservable
  // The live form is offered only while live tables can be created here. One
  // already open stays open, with its draft and the refusal it is showing, so a
  // failed create or a list blip never swaps it for the pool form.
  const liveFormOffered = !liveOff && canManage && (liveCreatable || liveFormChosen)
  const shownNewKind = liveFormOffered ? newKind : 'pool'
  const selected = useMemo<{ kind: TestDataKind; id: string } | null>(() => liveSelected
    ? { kind: 'live', id: liveSelected }
    : c.selectedId ? { kind: 'snapshot', id: c.selectedId } : null, [c.selectedId, liveSelected])

  const rows = useMemo<Row[]>(() => [
    ...c.pools.map(pool => ({ kind: 'snapshot' as const, id: pool.id, name: pool.name, archived: Boolean(pool.archived_at), pool })),
    ...live.tables.map(table => ({ kind: 'live' as const, id: table.id, name: table.name, archived: table.state === 'archived', table })),
  ].sort(compareRows), [c.pools, live.tables])
  const inFilter = (row: Row) => filter === 'all' || row.kind === filter
  const visibleRows = rows.filter(row => inFilter(row) && (showArchived || !row.archived))
  const hiddenArchived = showArchived ? [] : rows.filter(row => inFilter(row) && row.archived)
  const boundHiddenArchived = hiddenArchived.filter(row => (row.kind === 'snapshot' ? poolUses(row.id) : tableUses(row.id))?.length)
  // A script that links an archived data pool cannot create a test or replay.
  const linkedHiddenArchived = hiddenArchived.filter(row => row.kind === 'snapshot' && poolScriptUses(row.id)?.length)
  const selectedRow = selected ? rows.find(row => row.kind === selected.kind && row.id === selected.id) : undefined
  const selectedOutOfView = Boolean(selectedRow && !visibleRows.includes(selectedRow))

  // Turned off for the domain: no Live filter, so never leave the list filtered to it.
  useEffect(() => { if (liveOff && filter === 'live') setFilter('all') }, [liveOff, filter])

  // Every question about unsaved work goes through here; New drafts are kept, never asked about.
  const runSelection = useCallback((proceed: () => void) => {
    runner.runGuarded(proceed, [dataPoolDraftGuardId(project.id), projectLiveTableCreateGuardId(project.id)])
  }, [project.id, runner])

  const { selectPool, clearError } = c
  const openRow = useCallback((kind: TestDataKind, id: string) => {
    // An earlier error belongs to what was open before, not to what opens now.
    clearError()
    if (kind === 'snapshot') { setLiveSelected(''); selectPool(id) }
    else { selectPool(''); setLiveSelected(id) }
    // What the user opens settles a link, even one still waiting for its list:
    // a later answer must never replace their choice without the unsaved-work check.
    setLink(current => current.state === 'resolved' ? current : { state: 'resolved', message: '' })
  }, [clearError, selectPool])

  const selectRow = (row: Row) => {
    if (selected && selected.kind === row.kind && selected.id === row.id) {
      setFocusRequest({ target: 'detail' })
      return
    }
    runSelection(() => {
      c.clearNotice()
      openRow(row.kind, row.id)
      setFocusRequest({ target: 'detail' })
    })
  }

  // A link opens what it names, from either list, once that list has answered.
  useEffect(() => {
    if (link.state !== 'pending' || !resourceId) return
    const pool = c.pools.find(candidate => candidate.id === resourceId)
    const table = live.tables.find(candidate => candidate.id === resourceId)
    if (pool || table) {
      openRow(pool ? 'snapshot' : 'live', resourceId)
      if (pool?.archived_at || table?.state === 'archived') setShowArchived(true)
      setLink({ state: 'resolved', message: '' })
      // Arriving by a link scrolls to what it names; focus stays where the page puts it.
      requestAnimationFrame(() => detailRef.current?.scrollIntoView?.({ block: 'nearest' }))
      return
    }
    const tableId = resourceId.startsWith(LIVE_TABLE_ID_PREFIX)
    if (tableId ? live.list.status === 'loading' : c.listStatus === 'loading') return
    // A list that failed may still answer on Retry: the link waits for it.
    const waiting = tableId ? live.list.status === 'failed' : c.listStatus === 'failed'
    if (waiting) {
      const message = tableId ? 'The link names a live table, but live tables could not be loaded. Retry below.' : 'The link names a data pool, but data pools could not be loaded. Retry below.'
      setLink(current => current.message === message ? current : { state: 'pending', message })
      return
    }
    setLink({ state: 'unresolved', message: tableId && live.list.status === 'off' ? 'The link names a live table, but live tables are turned off for this domain.' : 'The linked item is not in this project. Choose one from the list.' })
  }, [c.listStatus, c.pools, link.state, live.list.status, live.tables, openRow, resourceId])

  // Nothing open: the first pool in view opens, as the pool list always did. A
  // live table never opens by itself (it loads on the execution leader and polls).
  useEffect(() => {
    if (link.state !== 'resolved' || selected || c.listStatus !== 'ready') return
    const first = visibleRows.find(row => row.kind === 'snapshot')
    if (first) selectPool(first.id)
  }, [c.listStatus, link.state, selectPool, selected, visibleRows])

  useEffect(() => {
    if (!focusRequest) return
    let target: HTMLElement | null | undefined
    if (focusRequest.target === 'detail') target = detailRef.current
    // The first field of the form the chooser shows; the other form is hidden.
    else if (focusRequest.target === 'new') target = newRef.current?.querySelector<HTMLElement>(`[data-new-kind="${shownNewKind}"] input:not([type=checkbox]), [data-new-kind="${shownNewKind}"] select`)
    else if (focusRequest.target === 'row') target = rowButtons.current.get(focusRequest.key)
    else {
      const row = visibleRows[Math.min(focusRequest.index, visibleRows.length - 1)]
      target = row ? rowButtons.current.get(rowKey(row.kind, row.id)) : undefined
    }
    target?.focus({ preventScroll: true })
    target?.scrollIntoView?.({ block: 'nearest' })
    setFocusRequest(null)
  }, [focusRequest, shownNewKind, visibleRows])

  // Refresh also asks again whether this controller can serve live tables:
  // the next open or create says so if it still cannot.
  const refreshAll = () => {
    setLiveUnservable(false)
    void c.reloadWithRows()
    void live.load()
    refreshUsage()
  }

  const afterCreate = (kind: TestDataKind, id: string) => {
    setNewOpen(false)
    if (filter !== 'all' && filter !== kind) setFilter('all')
    runSelection(() => {
      openRow(kind, id)
      setFocusRequest({ target: 'row', key: rowKey(kind, id) })
    })
  }

  const promote = (pool: SharedDataPoolListEntry) => {
    setNewKind('live')
    setLiveFormChosen(true)
    setNewOpen(true)
    setSeedRequest(current => ({ poolId: pool.id, nonce: (current?.nonce ?? 0) + 1 }))
    setFocusRequest({ target: 'new' })
  }

  const isNameTaken = (name: string) => {
    const wanted = name.trim().toLowerCase()
    return rows.some(row => row.name.trim().toLowerCase() === wanted)
  }

  const poolsSettled = c.listStatus !== 'loading'
  const liveSettled = live.list.status !== 'loading'
  // A failed read is never "none yet".
  const nothingListed = poolsSettled && liveSettled && rows.length === 0 && c.listStatus === 'ready' && live.list.status !== 'failed'
  const seedPools = c.pools.filter(pool => !pool.archived_at)

  const renderRow = (row: Row) => {
    const key = rowKey(row.kind, row.id)
    const isSelected = Boolean(selected && selected.kind === row.kind && selected.id === row.id)
    const chip = stateChip(row)
    const second = row.kind === 'snapshot'
      ? [row.pool.description || `Updated ${new Date(row.pool.updated_at).toLocaleDateString()}`, rowsText(row.pool.row_count), usedByText(poolUses(row.id), poolScriptUses(row.id))]
      : [profileLabel(row.table.profile), usedByText(tableUses(row.id), tableScriptUses(row.id))]
    const block = row.kind === 'snapshot' ? promoteBlock(row.pool) : null
    return <li key={key} className={`settings-release-row test-data-row ${isSelected ? 'active' : ''}`}>
      <button
        type="button"
        className="settings-release-main test-data-row-main"
        aria-current={isSelected ? 'true' : undefined}
        ref={element => { if (element) rowButtons.current.set(key, element); else rowButtons.current.delete(key) }}
        onClick={() => selectRow(row)}
      >
        <span className="test-data-row-title">
          <span className={`test-data-badge is-${row.kind}`}>{row.kind === 'snapshot' ? 'Snapshot' : 'Live'}</span>
          <span className="test-data-row-name">{row.name}</span>
        </span>
        <small>{second.filter(Boolean).join(' · ')}</small>
      </button>
      <div className="settings-inline-actions test-data-row-actions">
        {chip && <span className="test-data-chip">{chip}</span>}
        {row.kind === 'snapshot' && canManage && liveCreatable && (block
          ? <span className="test-data-withheld">{block}</span>
          : <button type="button" className="btn btn-ghost btn-sm" onClick={() => promote(row.pool)} aria-label={`Create live table from ${row.name}`}>Create live table</button>)}
        {row.kind === 'snapshot' && canManage && <button className="btn btn-ghost btn-sm" style={{ color: 'var(--danger-text)' }} type="button" disabled={c.catalogBusy} aria-label={`Delete ${row.name}`} onClick={() => c.requestDeletePool(row.pool)}>
          Delete
        </button>}
      </div>
    </li>
  }

  return <div className="test-data">
    {!canManage && <p className="settings-notice" role="note">{liveOff
      ? 'You can view and export these data pools. Editors and project admins can create and change them.'
      : 'You can view and export these data pools, and preview and export live tables (audited). Editors and project admins can create and change them.'}</p>}

    <div className="test-data-toolbar">
      <div className="test-data-filter" role="group" aria-label="Show">
        {(['all', 'snapshot', ...(liveOff ? [] : ['live'])] as Filter[]).map(value => <button
          key={value}
          type="button"
          className={`test-data-filter-option ${filter === value ? 'is-active' : ''}`}
          aria-pressed={filter === value}
          onClick={() => setFilter(value)}
        >{value === 'all' ? 'All' : value === 'snapshot' ? 'Snapshot' : 'Live'}</button>)}
      </div>
      <label className="test-data-archived-toggle">
        <input type="checkbox" checked={showArchived} onChange={event => setShowArchived(event.target.checked)} />
        Show archived
      </label>
      <span className="test-data-toolbar-spacer" />
      <button type="button" className="btn btn-ghost btn-sm" onClick={refreshAll}>Refresh</button>
      {canManage && <button type="button" className="btn btn-secondary btn-sm" aria-expanded={newOpen} aria-controls="test-data-new" onClick={() => setNewOpen(open => !open)}>New</button>}
    </div>

    {canManage && <div id="test-data-new" className="test-data-new" ref={newRef} hidden={!newOpen}>
      <div className="test-data-new-kind" role="group" aria-label="Kind of test data">
        <button type="button" className={`test-data-filter-option ${shownNewKind === 'pool' ? 'is-active' : ''}`} aria-pressed={shownNewKind === 'pool'} onClick={() => setNewKind('pool')}>Data pool</button>
        {liveFormOffered && <button type="button" className={`test-data-filter-option ${shownNewKind === 'live' ? 'is-active' : ''}`} aria-pressed={shownNewKind === 'live'} onClick={() => { setNewKind('live'); setLiveFormChosen(true) }}>Live table</button>}
        <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNewOpen(false)}>Close</button>
      </div>
      <div data-new-kind="pool" hidden={shownNewKind !== 'pool'}>
        <DataPoolCreateForm c={c} onCreated={pool => afterCreate('snapshot', pool.id)} />
      </div>
      {/* Mounted whenever live tables exist for the domain, so a typed draft is never dropped silently. */}
      {!liveOff && <div className="project-live-tables" data-new-kind="live" hidden={shownNewKind !== 'live'}>
        <p className="test-data-new-explainer">Runs read and change the rows while they run. Rows stay between runs.</p>
        <ProjectLiveTableCreateForm
          projectId={project.id}
          pools={seedPools}
          isNameTaken={isNameTaken}
          seedRequest={seedRequest}
          onCreated={table => { setLiveUnservable(false); live.addTable(table); void live.load(); refreshUsage(); announceProjectLiveTablesChanged(project.id); afterCreate('live', table.id) }}
          onUnavailable={() => setLiveUnservable(true)}
          onSeedGone={() => { void c.reload() }}
          reloadTables={async () => {
            // An uncertain create may have made a table: every list of them should look.
            const tables = await live.load()
            announceProjectLiveTablesChanged(project.id)
            return tables
          }}
        />
      </div>}
    </div>}

    {link.message && <p className="settings-notice" role="status">{link.message}</p>}
    {liveOff && <p className="new-test-inline-note" role="note">Live tables are turned off for this domain.</p>}
    {liveUnservable && <p className="settings-notice" role="status">This controller cannot open, change or create live tables right now. Data pools are unaffected.</p>}
    {c.notice && <p className="settings-notice" role="status" aria-live="polite">{c.notice}</p>}
    {c.error && selected?.kind !== 'snapshot' && <p className="settings-error-inline" role="alert">{c.error.charAt(0).toUpperCase() + c.error.slice(1)}</p>}
    {usageError && <p className="new-test-inline-note" role="status">{usageError}</p>}

    <div className="settings-subsection test-data-list-section">
      <div className="settings-manager-summary">
        <div>
          <span className="setting-label">{liveOff ? 'Data pools' : 'Data pools and live tables'}</span>
          <span className="setting-desc">Select one to see its rows.</span>
        </div>
        <strong>{`${visibleRows.length} shown`}</strong>
      </div>
      {c.listStatus === 'loading' && <LoadingState what="data pools" inline />}
      {c.listError && <p className="settings-error-inline" role="alert">
        {c.listStatus === 'failed' ? `Data pools could not be loaded. ${c.listError}` : `The data pool list could not be reloaded. ${c.listError}`}
        {' '}<button type="button" className="btn btn-ghost btn-sm" onClick={() => void c.reloadWithRows()}>Retry</button>
      </p>}
      {live.list.status === 'loading' && <LoadingState what="live tables" inline />}
      {live.list.status === 'failed' && <p className="settings-error-inline" role="alert">
        {live.list.policyUnavailable ? 'Live tables could not be loaded: the domain\'s feature policy is unavailable.' : `Live tables could not be loaded. ${live.list.error}`}
        {' '}<button type="button" className="btn btn-ghost btn-sm" onClick={() => { setLiveUnservable(false); void live.load() }}>Retry</button>
      </p>}
      {visibleRows.length > 0 && <ul className="settings-release-list test-data-list" aria-label={liveOff ? 'Data pools' : 'Data pools and live tables'}>
        {visibleRows.map(renderRow)}
      </ul>}
      {nothingListed && <EmptyState compact title={liveOff ? 'No data pools yet.' : 'No data pools or live tables yet.'} hint={canManage ? 'Use New to create one.' : 'Editors and project admins can create them in this project.'} />}
      {!nothingListed && poolsSettled && liveSettled && visibleRows.length === 0 && hiddenArchived.length === 0 && rows.length > 0 && <p className="new-test-inline-note">Nothing matches this filter.</p>}
      {hiddenArchived.length > 0 && <p className="test-data-archived-hidden">
        {`${hiddenArchived.length} archived hidden · `}
        <button type="button" className="link-button" onClick={() => setShowArchived(true)}>Show archived</button>
        {boundHiddenArchived.length > 0 && <span>{` Still bound by scenarios, so their launches will fail: ${boundHiddenArchived.map(row => row.name).join(', ')}.`}</span>}
        {linkedHiddenArchived.length > 0 && <span>{` Still linked by scripts, which cannot create a test or start a replay while these are archived: ${linkedHiddenArchived.map(row => row.name).join(', ')}.`}</span>}
      </p>}
    </div>

    {selectedRow && selectedOutOfView && <p className="new-test-inline-note" role="status">{`${selectedRow.name} is open but outside the current view.`}</p>}
    <div className="test-data-detail-region" ref={detailRef} tabIndex={-1} aria-label={selectedRow ? `Details of ${selectedRow.name}` : 'Details'}>
      {selected?.kind === 'snapshot' && <DataPoolDetail c={c} canManage={canManage} />}
      {selected?.kind === 'live' && <div className="project-live-tables">
        <ProjectTableDetail
          key={`${project.id}:${selected.id}`}
          projectId={project.id}
          tableId={selected.id}
          uses={tableUses(selected.id)}
          scriptUses={tableScriptUses(selected.id)}
          archived={selectedRow?.kind === 'live' && selectedRow.archived}
          onChanged={() => { void live.load(); refreshUsage(); announceProjectLiveTablesChanged(project.id) }}
          onTable={table => { live.patchTable(table); setLiveUnservable(false) }}
          onUnavailable={() => setLiveUnservable(true)}
          onPoolSaved={() => { void c.reload(); refreshUsage() }}
          onOpenPool={poolId => {
            if (filter === 'live') setFilter('all')
            runSelection(() => { c.clearNotice(); openRow('snapshot', poolId); setFocusRequest({ target: 'detail' }) })
          }}
        />
      </div>}
    </div>

    <DataPoolDeleteDialog c={c} onDeleted={pool => {
      const index = visibleRows.findIndex(row => row.kind === 'snapshot' && row.id === pool.id)
      setFocusRequest({ target: 'index', index: Math.max(index, 0) })
    }} />
  </div>
}
