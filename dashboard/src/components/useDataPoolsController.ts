import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { ApiError } from '../hooks/apiClient'
import { type DataPoolImportResult } from '../hooks/api/useScriptApi'
import { useApi } from '../hooks/useApi'
import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type { Project, SharedDataPool, SharedDataPoolListEntry, SharedDataPoolRow } from '../types'
import type {
  DataPoolColumnFacet,
  DataPoolCommitResponse,
  DataPoolFilterQueryInput,
  DataPoolScriptImpact,
} from '../types/dataPools'
import type { SharedAssetDataPoolScriptUse, SharedAssetScenarioUse } from '../types/sharedAssets'
import { downloadBlob } from '../utils/fileUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { clearSettingsBreadcrumb, readSettingsBreadcrumb, writeSettingsBreadcrumb } from './settingsBreadcrumbs'
import { formatDateTime } from './settingsPageFormatters'
import { isActiveDataPoolRowStatus } from './dataPoolRowStatus'
import { type DataGridPaste, type DataGridRow } from './ux/DataRowGrid'
import {
  hasActiveColumnFilters,
  normalizeColumnFilters,
  type ColumnFacet,
  type ColumnValueFilters,
  type GridSort,
} from './ux/dataRowGridModel'
import { useDataPoolEditSession } from './useDataPoolEditSession'
import { randomRequestKey } from './projectLiveTableModel'
import { groupThousands } from '../utils/numberFormat'

const DATA_POOL_ROW_PAGE_SIZE = 100
const DATA_POOL_NOTICE_BREADCRUMB = 'apexload.settings.dataPoolNotice'
const EMPTY_COLUMN_FILTERS: ColumnValueFilters = {}

const noScriptUses = (): SharedAssetDataPoolScriptUse[] | undefined => []

/** The navigation guard id of a project's "New data pool" draft. */
export function dataPoolDraftGuardId(projectId: string | undefined): string {
  return `data-pool-draft-${projectId || 'none'}`
}

export interface DataPoolsControllerOptions {
  activeProject: Project | null | undefined
  /** The scenarios that bind a pool; undefined until known. */
  poolUses: (poolId: string) => SharedAssetScenarioUse[] | undefined
  /** The script datasets that link a pool; undefined until known. A linked pool cannot be deleted. */
  poolScriptUses?: (poolId: string) => SharedAssetDataPoolScriptUse[] | undefined
  /** Reads again what binds the pools, after a change that can alter it. */
  refreshUsage: () => void
  /** Whether the current viewer may edit pools and rows (defaults to true). */
  canManage?: boolean
}

/** Whether the list has answered yet: loading until its first answer, then ready or failed. */
export type DataPoolListStatus = 'loading' | 'ready' | 'failed'

/**
 * A project's shared data pools: the list, the open pool's rows, and every
 * change to them. Shared assets › Test data renders it beside the project's
 * live tables (TestDataSection); what can be changed follows the viewer's role.
 *
 * Archived pools are listed too. The page hides them until its Show archived
 * toggle is on, and a link can name one.
 */
export function useDataPoolsController({ activeProject, poolUses, poolScriptUses = noScriptUses, refreshUsage, canManage = true }: DataPoolsControllerOptions) {
  const api = useApi()
  const [confirmDeletePool, setConfirmDeletePool] = useState<SharedDataPool | null>(null)
  const [confirmDeleteRow, setConfirmDeleteRow] = useState<SharedDataPoolRow | null>(null)
  const [dataPools, setDataPools] = useState<SharedDataPoolListEntry[]>([])
  const [listStatus, setListStatus] = useState<DataPoolListStatus>('loading')
  const [listError, setListError] = useState('')
  const [selectedDataPoolId, setSelectedDataPoolId] = useState('')
  const [dataPoolRows, setDataPoolRows] = useState<SharedDataPoolRow[]>([])
  const [dataPoolName, setDataPoolName] = useState('')
  const [dataPoolDescription, setDataPoolDescription] = useState('')
  const [dataPoolProjectId, setDataPoolProjectId] = useState('')
  const [dataPoolActionError, setDataPoolActionError] = useState('')
  const [dataPoolActionNotice, setDataPoolActionNotice] = useState('')
  const [dataPoolRowsTotal, setDataPoolRowsTotal] = useState(0)
  const [dataPoolUnfilteredTotal, setDataPoolUnfilteredTotal] = useState(0)
  const [dataPoolRowsRevision, setDataPoolRowsRevision] = useState('')
  const [dataPoolRowsNextCursor, setDataPoolRowsNextCursor] = useState<string | null>(null)
  const [dataPoolRowsHasMore, setDataPoolRowsHasMore] = useState(false)
  const [poolHasMultiplePages, setPoolHasMultiplePages] = useState(false)
  const [dataPoolRowsLoadBusy, setDataPoolRowsLoadBusy] = useState(false)
  const [dataPoolRowsLoadedKey, setDataPoolRowsLoadedKey] = useState('')
  const [searchQuery, setSearchQuery] = useState('')
  const [debouncedSearchQuery, setDebouncedSearchQuery] = useState('')
  const [searchColumn, setSearchColumn] = useState('')
  const [columnFilters, setColumnFilters] = useState<ColumnValueFilters>({})
  const [sort, setSort] = useState<GridSort | null>(null)
  const [knownPoolColumns, setKnownPoolColumns] = useState<string[]>([])
  const [serverFacets, setServerFacets] = useState<Record<string, DataPoolColumnFacet> | undefined>(undefined)
  const [commitDialogOpen, setCommitDialogOpen] = useState(false)
  const [filteredSaveOpen, setFilteredSaveOpen] = useState(false)
  const [commitBusy, setCommitBusy] = useState(false)
  const [commitError, setCommitError] = useState('')
  const [commitConflictImpact, setCommitConflictImpact] = useState<DataPoolScriptImpact | null>(null)
  const [filteredSaveError, setFilteredSaveError] = useState('')
  const [dataPoolCatalogMutationBusy, setDataPoolCatalogMutationBusy] = useState(false)
  // The draft binds the uploaded file to the pool it was previewed against, so
  // a pool switch during the dry-run upload can never commit into another pool.
  const [dataPoolImportDraft, setDataPoolImportDraft] = useState<{ poolId: string; file: File; preview: DataPoolImportResult } | null>(null)
  const [dataPoolImportMode, setDataPoolImportMode] = useState<'append' | 'replace'>('append')
  const [dataPoolImportBusy, setDataPoolImportBusy] = useState(false)
  const [dataPoolExportBusy, setDataPoolExportBusy] = useState(false)
  const dataPoolRowDeleteBusy = false
  const dataPoolImportInputRef = useRef<HTMLInputElement | null>(null)
  const dataPoolRowsRef = useRef<SharedDataPoolRow[]>([])
  const selectedDataPoolIdRef = useRef('')
  const dataPoolCatalogMutationBusyRef = useRef(false)
  const dataPoolLoadGenerationRef = useRef(0)
  const dataPoolRowsLoadGenerationRef = useRef(0)
  const activeDataPoolProjectIdRef = useRef(activeProject?.id)
  const previousLoadedPoolIdRef = useRef('')
  const skipEffectLoadKeyRef = useRef('')
  const prevGridColumnsRef = useRef<{ poolId: string; cols: string[] }>({ poolId: '', cols: [] })
  const copyIdempotencyRef = useRef<{ sig: string; key: string } | null>(null)
  const filteredSaveIdempotencyRef = useRef<{ sig: string; key: string } | null>(null)
  activeDataPoolProjectIdRef.current = activeProject?.id
  dataPoolRowsRef.current = dataPoolRows
  const dataPoolCreateProjectId = dataPoolProjectId || activeProject?.id || ''

  useEffect(() => {
    if (!searchQuery.trim()) {
      setDebouncedSearchQuery('')
      return
    }
    const timer = setTimeout(() => setDebouncedSearchQuery(searchQuery), 180)
    return () => clearTimeout(timer)
  }, [searchQuery])

  // The list keeps a row count; a single-pool read reports the total instead,
  // so every read of the open pool's rows keeps the listed count current.
  const setListedRowCount = useCallback((poolId: string, total: number | undefined) => {
    if (typeof total !== 'number') return
    setDataPools(current => current.map(pool => pool.id === poolId && pool.row_count !== total ? { ...pool, row_count: total } : pool))
  }, [])

  // Reloads the list and keeps the open pool while it is still listed. Which
  // pool opens otherwise is the page's choice (TestDataSection).
  const loadDataPools = useCallback(async (): Promise<boolean> => {
    const generation = ++dataPoolLoadGenerationRef.current
    const projectId = activeProject?.id
    try {
      const response = await api.listDataPools(projectId, true)
      if (generation !== dataPoolLoadGenerationRef.current || projectId !== activeDataPoolProjectIdRef.current) return false
      const pools: SharedDataPoolListEntry[] = response.data_pools || []
      setDataPools(pools)
      // Only ids from this response are selectable: a project switch must not
      // carry the previous project's selection into the new project's panel.
      const currentSelection = selectedDataPoolIdRef.current
      const nextSelected = currentSelection && pools.some(pool => pool.id === currentSelection) ? currentSelection : ''
      // Row loading belongs to the selection effect, which carries the
      // cancellation guard; fetching here as well raced it with stale results.
      selectedDataPoolIdRef.current = nextSelected
      setSelectedDataPoolId(nextSelected)
      if (!nextSelected) {
        setDataPoolRows([])
        setDataPoolRowsTotal(0)
        setDataPoolRowsNextCursor(null)
        setDataPoolRowsHasMore(false)
      }
      setListStatus('ready')
      setListError('')
      return true
    } catch (error: unknown) {
      if (generation !== dataPoolLoadGenerationRef.current || projectId !== activeDataPoolProjectIdRef.current) return false
      // A failed reload keeps the pools already shown; only a first load fails the list.
      setListStatus(status => status === 'ready' ? 'ready' : 'failed')
      setListError(getErrorMessage(error, 'Unable to load data pools'))
      return false
    }
  }, [activeProject?.id, api])

  useEffect(() => {
    // Never show or retain a selection from the previous project while the
    // newly scoped request is in flight.
    dataPoolLoadGenerationRef.current += 1
    selectedDataPoolIdRef.current = ''
    setDataPools([])
    setListStatus('loading')
    setListError('')
    setSelectedDataPoolId('')
    setDataPoolRows([])
    setDataPoolRowsTotal(0)
    setDataPoolRowsNextCursor(null)
    setDataPoolRowsHasMore(false)
    setDataPoolRowsLoadBusy(false)
    // A create committed just before a scope switch leaves its confirmation as
    // a breadcrumb, because the switch remounts this page (the route boundary
    // is keyed on the hash) and destroys the live notice. Surface it once;
    // otherwise start the newly scoped list with a clean slate.
    const breadcrumb = readSettingsBreadcrumb<string>(DATA_POOL_NOTICE_BREADCRUMB)
    setDataPoolActionNotice(breadcrumb || '')
    void loadDataPools()
    return () => {
      dataPoolLoadGenerationRef.current += 1
    }
  }, [loadDataPools])

  const normalizedFilters = useMemo(() => normalizeColumnFilters(columnFilters), [columnFilters])
  const hasServerQuery = poolHasMultiplePages && Boolean(
    debouncedSearchQuery.trim() || hasActiveColumnFilters(normalizedFilters) || sort,
  )
  const serverQuerySignature = hasServerQuery
    ? JSON.stringify({
        q: debouncedSearchQuery.trim(),
        col: searchColumn.trim(),
        f: normalizedFilters,
        s: sort,
      })
    : ''
  const queryRef = useRef({
    debouncedSearchQuery,
    searchColumn,
    normalizedFilters,
    sort,
    hasServerQuery,
    dataPoolRowsRevision,
  })
  queryRef.current = {
    debouncedSearchQuery,
    searchColumn,
    normalizedFilters,
    sort,
    hasServerQuery,
    dataPoolRowsRevision,
  }

  const currentLoadKey = selectedDataPoolId ? `${selectedDataPoolId}\u0000${serverQuerySignature}` : ''
  const currentLoadKeyRef = useRef(currentLoadKey)
  currentLoadKeyRef.current = currentLoadKey

  const mergeKnownPoolColumns = useCallback((latestPool?: SharedDataPool | null, rows: readonly SharedDataPoolRow[] = [], authoritative = false) => {
    const seenCols = new Set<string>(latestPool?.columns || [])
    for (const row of rows) {
      for (const key of Object.keys(row.data || {})) seenCols.add(key)
    }
    if (authoritative) {
      const next = Array.from(seenCols)
      setKnownPoolColumns(prev => (prev.length === next.length && prev.every((col, index) => col === next[index]) ? prev : next))
      return
    }
    if (seenCols.size === 0) return
    setKnownPoolColumns(prev => {
      const merged = new Set(prev)
      let changed = false
      for (const col of seenCols) {
        if (!merged.has(col)) {
          merged.add(col)
          changed = true
        }
      }
      return changed ? Array.from(merged) : prev
    })
  }, [])

  useEffect(() => {
    setSearchQuery('')
    setDebouncedSearchQuery('')
    setSearchColumn('')
    setColumnFilters(current => (Object.keys(current).length === 0 ? current : EMPTY_COLUMN_FILTERS))
    setSort(null)
    setKnownPoolColumns([])
    setServerFacets(undefined)
    setDataPoolRowsRevision('')
    setDataPoolUnfilteredTotal(0)
    setPoolHasMultiplePages(false)
    setDataPoolRowsLoadedKey('')
    setCommitDialogOpen(false)
    setFilteredSaveOpen(false)
    setCommitError('')
    setCommitConflictImpact(null)
    setFilteredSaveError('')
    skipEffectLoadKeyRef.current = ''
    copyIdempotencyRef.current = null
    filteredSaveIdempotencyRef.current = null
  }, [selectedDataPoolId])

  useEffect(() => {
    let cancelled = false
    const switchedPool = previousLoadedPoolIdRef.current !== selectedDataPoolId
    if (!switchedPool && currentLoadKey && skipEffectLoadKeyRef.current === currentLoadKey) {
      skipEffectLoadKeyRef.current = ''
      return
    }
    skipEffectLoadKeyRef.current = ''
    const generation = ++dataPoolRowsLoadGenerationRef.current
    selectedDataPoolIdRef.current = selectedDataPoolId
    setDataPoolImportDraft(null)
    setDataPoolImportMode('append')
    setDataPoolRowsLoadedKey('')
    if (switchedPool) {
      setDataPoolRows([])
      setDataPoolRowsTotal(0)
      setDataPoolUnfilteredTotal(0)
      setDataPoolRowsNextCursor(null)
      setDataPoolRowsHasMore(false)
    }
    setDataPoolRowsLoadBusy(Boolean(selectedDataPoolId))
    const activeQ = queryRef.current
    if (switchedPool && activeQ.hasServerQuery) {
      // Wait for the pool-switch filter reset effect to clear stale query state before fetching.
      return () => {
        cancelled = true
      }
    }
    previousLoadedPoolIdRef.current = selectedDataPoolId
    const loadRows = async () => {
      if (!selectedDataPoolId) {
        setDataPoolRows([])
        setDataPoolRowsTotal(0)
        setDataPoolUnfilteredTotal(0)
        setDataPoolRowsNextCursor(null)
        setDataPoolRowsHasMore(false)
        setDataPoolRowsRevision('')
        setServerFacets(undefined)
        return
      }
      try {
        const response = activeQ.hasServerQuery
          ? await api.getDataPool(selectedDataPoolId, {
              limit: DATA_POOL_ROW_PAGE_SIZE,
              offset: 0,
              search: activeQ.debouncedSearchQuery,
              searchColumn: activeQ.searchColumn,
              filters: activeQ.normalizedFilters,
              facets: true,
              sort: activeQ.sort?.column,
              order: activeQ.sort?.direction,
            })
          : await api.getDataPool(selectedDataPoolId, { limit: DATA_POOL_ROW_PAGE_SIZE, cursor: '' })
        if (!cancelled && generation === dataPoolRowsLoadGenerationRef.current) {
          const rows = response.rows || []
          const total = response.total ?? rows.length
          const more = activeQ.hasServerQuery ? (response.has_more ?? rows.length < total) : Boolean(response.next_cursor) && (response.has_more ?? true)
          if (response.data_pool?.id === selectedDataPoolId) {
            setDataPools(current => current.map(pool => (pool.id === selectedDataPoolId ? { ...response.data_pool!, row_count: pool.row_count } : pool)))
          }
          setDataPoolActionError('')
          setDataPoolRows(rows)
          mergeKnownPoolColumns(response.data_pool, rows, !activeQ.hasServerQuery && !more)
          setDataPoolRowsTotal(total)
          setDataPoolUnfilteredTotal(response.unfiltered_total ?? total)
          setListedRowCount(selectedDataPoolId, response.unfiltered_total ?? response.total)
          setDataPoolRowsRevision(response.revision || '')
          setServerFacets(response.facets)
          setDataPoolRowsNextCursor(response.next_cursor || null)
          setDataPoolRowsHasMore(more)
          if (!activeQ.hasServerQuery) setPoolHasMultiplePages(more)
          setDataPoolRowsLoadedKey(currentLoadKey)
        }
      } catch (error: unknown) {
        if (
          !cancelled
          && selectedDataPoolIdRef.current === selectedDataPoolId
          && generation === dataPoolRowsLoadGenerationRef.current
        ) {
          setDataPoolRowsLoadedKey('')
          setDataPoolActionError(getErrorMessage(error, 'Unable to load data pool rows'))
        }
      } finally {
        if (!cancelled && generation === dataPoolRowsLoadGenerationRef.current) {
          setDataPoolRowsLoadBusy(false)
        }
      }
    }
    loadRows()
    return () => {
      cancelled = true
    }
  }, [api, selectedDataPoolId, serverQuerySignature, currentLoadKey, mergeKnownPoolColumns, setListedRowCount])

  /** Opens a pool's rows, or closes them with ''. The page runs its unsaved-work check first. */
  const selectPool = useCallback((id: string) => {
    selectedDataPoolIdRef.current = id
    setSelectedDataPoolId(id)
  }, [])

  /** Drops an error about pools once the user has moved to something else. */
  const clearError = useCallback(() => setDataPoolActionError(''), [])

  /** Drops a notice the user has moved on from, and the breadcrumb that would bring it back. */
  const clearNotice = useCallback(() => {
    setDataPoolActionNotice('')
    clearSettingsBreadcrumb(DATA_POOL_NOTICE_BREADCRUMB)
  }, [])

  // Resolves to the new pool when it was created in the project on screen,
  // for the page to open; null when nothing was created or it went elsewhere.
  const createDataPool = async (): Promise<SharedDataPool | null> => {
    const name = dataPoolName.trim()
    if (!name) return null
    const projectId = dataPoolProjectId || activeProject?.id
    // Without a project the server would file the pool under the installation's
    // default project, which is not where the operator is looking.
    if (!projectId) {
      setDataPoolActionError('Select a project before creating a data pool.')
      setDataPoolActionNotice('')
      return null
    }
    if (dataPoolCatalogMutationBusyRef.current) return null
    dataPoolCatalogMutationBusyRef.current = true
    setDataPoolCatalogMutationBusy(true)
    setDataPoolActionNotice('')
    try {
      const pool = await api.createDataPool({ name, description: dataPoolDescription.trim(), project_id: projectId })
      // Commit is complete. Clear the bound draft and publish the authoritative
      // row before attempting the best-effort list reconciliation.
      setDataPoolName('')
      setDataPoolDescription('')
      setDataPoolProjectId('')
      const sameProject = activeDataPoolProjectIdRef.current === projectId
      if (sameProject) {
        setDataPools(previous => [{ ...pool, row_count: 0 }, ...previous.filter(candidate => candidate.id !== pool.id)])
      }
      const targetName = activeProject?.id === projectId ? activeProject.name : projectId
      const reloaded = await loadDataPools()
      const crossProject = activeDataPoolProjectIdRef.current !== projectId
      // Name the project in every outcome: a guard-save commits here first and
      // the workspace switch that follows remounts this page, so the message
      // is also written as a breadcrumb for the next mount to surface — the
      // pool list only shows the active project, and without this the pool
      // would vanish silently.
      const notice = crossProject
        ? `Created data pool "${pool.name}" in project "${targetName}". Switch to that project to manage it.`
        : reloaded
          ? `Created data pool "${pool.name}" in project "${targetName}".`
          : `Data pool "${pool.name}" was created in project "${targetName}", but the list could not be reloaded. The create succeeded—do not retry. Refresh the list to verify it.`
      writeSettingsBreadcrumb(DATA_POOL_NOTICE_BREADCRUMB, notice)
      setDataPoolActionError('')
      setDataPoolActionNotice(notice)
      if (!reloaded && !crossProject) {
        // Keep the created pool selectable although the reconciliation failed.
        setDataPools(previous => previous.some(candidate => candidate.id === pool.id) ? previous : [{ ...pool, row_count: 0 }, ...previous])
      }
      return crossProject ? null : pool
    } catch (error: unknown) {
      if (activeDataPoolProjectIdRef.current === projectId) {
        setDataPoolActionError(getErrorMessage(error, 'Unable to create data pool'))
      }
      return null
    } finally {
      dataPoolCatalogMutationBusyRef.current = false
      setDataPoolCatalogMutationBusy(false)
    }
  }

  /** Asks before a delete, after reading again what binds the pool. */
  const requestDeletePool = (pool: SharedDataPool) => {
    refreshUsage()
    setConfirmDeletePool(pool)
  }

  // Resolves true when the pool was deleted.
  const deleteDataPool = async (pool: SharedDataPool): Promise<boolean> => {
    if (dataPoolCatalogMutationBusyRef.current) return false
    dataPoolCatalogMutationBusyRef.current = true
    setDataPoolCatalogMutationBusy(true)
    const projectId = activeProject?.id
    setConfirmDeletePool(null)
    setDataPoolActionNotice('')
    // A delete supersedes any created-pool breadcrumb; without this a remount
    // within the freshness window would announce a pool that no longer exists.
    clearSettingsBreadcrumb(DATA_POOL_NOTICE_BREADCRUMB)
    try {
      await api.deleteDataPool(pool.id)
      const reloaded = await loadDataPools()
      if (!reloaded) {
        // The pool is gone either way; never offer it again from a stale list.
        setDataPools(current => current.filter(candidate => candidate.id !== pool.id))
        if (selectedDataPoolIdRef.current === pool.id) selectPool('')
      }
      if (activeDataPoolProjectIdRef.current !== projectId) return true
      setDataPoolActionError('')
      setDataPoolActionNotice(reloaded
        ? `Deleted data pool "${pool.name}".`
        : `Data pool "${pool.name}" was deleted, but the list could not be reloaded. The delete succeeded—do not retry. Refresh the list to verify it.`)
      return true
    } catch (error: unknown) {
      if (activeDataPoolProjectIdRef.current === projectId) {
        setDataPoolActionError(getErrorMessage(error, 'Unable to delete data pool'))
        // A scenario may have bound it since the confirmation listed its users.
        refreshUsage()
      }
      return false
    } finally {
      dataPoolCatalogMutationBusyRef.current = false
      setDataPoolCatalogMutationBusy(false)
    }
  }

  const selectedDataPool = dataPools.find(pool => pool.id === selectedDataPoolId) || null
  const activeScriptUses = useMemo(
    () => (selectedDataPoolId ? poolScriptUses(selectedDataPoolId) : undefined),
    [selectedDataPoolId, poolScriptUses],
  )
  const declaredColumnsForSession = useMemo(() => {
    if (knownPoolColumns.length > 0) return knownPoolColumns
    return selectedDataPool?.columns ?? []
  }, [knownPoolColumns, selectedDataPool?.columns])

  const editSession = useDataPoolEditSession({
    poolId: selectedDataPoolId,
    poolName: selectedDataPool?.name,
    declaredColumns: declaredColumnsForSession,
    serverRows: dataPoolRows,
    serverTotal: dataPoolRowsTotal,
    unfilteredTotal: dataPoolUnfilteredTotal,
    rowsHasMore: dataPoolRowsHasMore,
    hasActiveServerFilter: hasServerQuery,
    searchQuery,
    searchColumn,
    columnFilters: normalizedFilters,
    scriptUses: activeScriptUses,
    canManage,
    archived: Boolean(selectedDataPool?.archived_at),
  })

  // Format row details to match existing controller display strings while preserving staged indicators.
  const dataPoolGridColumns = editSession.displayColumns
  const rowsLoaded = Boolean(selectedDataPoolId) && dataPoolRowsLoadedKey === currentLoadKey && !dataPoolRowsLoadBusy

  useEffect(() => {
    const prev = prevGridColumnsRef.current
    prevGridColumnsRef.current = { poolId: selectedDataPoolId, cols: dataPoolGridColumns }
    if (prev.poolId !== selectedDataPoolId) return
    const currentSet = new Set(dataPoolGridColumns)
    if (!prev.cols.some(col => !currentSet.has(col))) return
    setSearchColumn(curr => (curr && !currentSet.has(curr) ? '' : curr))
    setColumnFilters(curr => {
      const entries = Object.entries(curr).filter(([col]) => currentSet.has(col))
      if (entries.length === Object.keys(curr).length) return curr
      return entries.length === 0 ? EMPTY_COLUMN_FILTERS : Object.fromEntries(entries)
    })
    setSort(curr => (curr && !currentSet.has(curr.column) ? null : curr))
  }, [selectedDataPoolId, dataPoolGridColumns])
  const serverRowById = useMemo(() => {
    const map = new Map<string, SharedDataPoolRow>()
    for (const row of dataPoolRows) map.set(row.id, row)
    return map
  }, [dataPoolRows])
  const dataPoolGridRows: DataGridRow[] = useMemo(() => {
    return editSession.displayRows.map(gridRow => {
      const serverRow = serverRowById.get(gridRow.id)
      if (!serverRow) return gridRow
      const rawStatus = (serverRow.status || '').trim()
      const statusParts: string[] = []
      if (!isActiveDataPoolRowStatus(rawStatus)) statusParts.push(`${rawStatus}, skipped by runs`)
      if (gridRow.status?.includes('Edited')) statusParts.push('edited')
      return {
        ...gridRow,
        status: statusParts.join(' · ') || undefined,
        details: `${rawStatus || 'active'} · version ${serverRow.version} · updated ${formatDateTime(serverRow.updated_at)}`,
      }
    })
  }, [editSession.displayRows, serverRowById])

  const columnBadges = useMemo(() => {
    const badges: Record<string, string> = {}
    for (const link of activeScriptUses ?? []) {
      for (const col of link.read_columns ?? []) {
        if (col && !badges[col]) badges[col] = 'Script'
      }
    }
    return Object.keys(badges).length > 0 ? badges : undefined
  }, [activeScriptUses])

  const gridColumnFacets = useMemo<Record<string, ColumnFacet> | undefined>(() => {
    // Small pools with all rows loaded compute facets live from staged + loaded rows inside DataRowGrid.
    if (!hasServerQuery && !dataPoolRowsHasMore) return undefined
    return serverFacets
  }, [hasServerQuery, dataPoolRowsHasMore, serverFacets])

  const refreshDataPoolRows = async (poolId: string): Promise<boolean> => {
    if (selectedDataPoolIdRef.current !== poolId) {
      void api.getDataPool(poolId, { limit: 1, cursor: '' }).then(details => setListedRowCount(poolId, details.total), () => undefined)
      return false
    }
    const generation = ++dataPoolRowsLoadGenerationRef.current
    const keep = Math.max(DATA_POOL_ROW_PAGE_SIZE, dataPoolRowsRef.current.length)
    const activeQ = queryRef.current
    setDataPoolRowsLoadBusy(true)
    try {
      let details = activeQ.hasServerQuery
        ? await api.getDataPool(poolId, {
            limit: keep,
            offset: 0,
            search: activeQ.debouncedSearchQuery,
            searchColumn: activeQ.searchColumn,
            filters: activeQ.normalizedFilters,
            facets: true,
            sort: activeQ.sort?.column,
            order: activeQ.sort?.direction,
          })
        : await api.getDataPool(poolId, { limit: DATA_POOL_ROW_PAGE_SIZE, cursor: '' })
      const stale = () => selectedDataPoolIdRef.current !== poolId || generation !== dataPoolRowsLoadGenerationRef.current
      if (stale()) { if (selectedDataPoolIdRef.current !== poolId && !activeQ.hasServerQuery) setListedRowCount(poolId, details.total); return false }
      const latest = details.data_pool
      const rows = [...(details.rows || [])]
      if (!activeQ.hasServerQuery) {
        for (let pages = 1; rows.length < keep && details.next_cursor && (details.has_more ?? true) && pages <= Math.ceil(keep / DATA_POOL_ROW_PAGE_SIZE); pages++) {
          details = await api.getDataPool(poolId, { limit: DATA_POOL_ROW_PAGE_SIZE, cursor: details.next_cursor })
          if (stale()) { if (selectedDataPoolIdRef.current !== poolId) setListedRowCount(poolId, details.total); return false }
          const seen = new Set(rows.map(row => row.id))
          const fresh = (details.rows || []).filter(row => !seen.has(row.id))
          if (fresh.length === 0) break
          rows.push(...fresh)
        }
      }
      if (latest?.id === poolId) setDataPools(current => current.map(pool => pool.id === poolId ? { ...latest, row_count: pool.row_count } : pool))
      const total = details.total ?? rows.length
      const more = activeQ.hasServerQuery ? (details.has_more ?? rows.length < total) : Boolean(details.next_cursor) && (details.has_more ?? true)
      setDataPoolRows(rows)
      mergeKnownPoolColumns(latest, rows, !activeQ.hasServerQuery && !more)
      setDataPoolRowsTotal(total)
      setDataPoolUnfilteredTotal(details.unfiltered_total ?? total)
      setListedRowCount(poolId, details.unfiltered_total ?? details.total)
      setDataPoolRowsRevision(details.revision || '')
      setServerFacets(details.facets)
      setDataPoolRowsNextCursor(details.next_cursor || null)
      setDataPoolRowsHasMore(more)
      if (!activeQ.hasServerQuery) setPoolHasMultiplePages(more)
      setDataPoolRowsLoadedKey(currentLoadKeyRef.current)
      return true
    } finally {
      if (selectedDataPoolIdRef.current === poolId && generation === dataPoolRowsLoadGenerationRef.current) {
        setDataPoolRowsLoadBusy(false)
      }
    }
  }

  // Refresh and the list's Retry: the list, then the open pool's rows. A
  // change whose row reload failed tells the user to refresh to verify it,
  // so reloading the list alone would leave those stale rows on screen.
  const reloadDataPoolsAndRows = async (): Promise<boolean> => {
    const listed = await loadDataPools()
    const poolId = selectedDataPoolIdRef.current
    if (!poolId) return listed
    try {
      return (await refreshDataPoolRows(poolId)) && listed
    } catch (error: unknown) {
      if (selectedDataPoolIdRef.current === poolId) {
        setDataPoolActionError(getErrorMessage(error, 'Unable to load data pool rows'))
      }
      return false
    }
  }

  // Staging edit callbacks feed the Undo/Redo session and commit on confirmation.
  const commitDataPoolCell = (gridRow: DataGridRow, column: string, value: string): boolean => {
    setDataPoolActionNotice('')
    setDataPoolActionError('')
    editSession.setCell(gridRow.id, column, value)
    return true
  }

  const clearDataPoolCell = (gridRow: DataGridRow, column: string): boolean => {
    setDataPoolActionNotice('')
    setDataPoolActionError('')
    editSession.setCell(gridRow.id, column, null)
    return true
  }

  const addDataPoolRows = (added: Record<string, string>[]): boolean => {
    if (added.length === 0) return false
    setDataPoolActionNotice('')
    setDataPoolActionError('')
    editSession.addRows(added, 'bottom')
    return true
  }

  const addDataPoolBlankRow = (): boolean => {
    setDataPoolActionNotice('')
    setDataPoolActionError('')
    editSession.addBlankRow()
    return true
  }

  const pasteDataPoolCells = (paste: DataGridPaste): boolean => {
    setDataPoolActionNotice('')
    setDataPoolActionError('')
    editSession.pasteCells(
      paste.changes.map(ch => ({ rowId: ch.row.id, column: ch.column, value: ch.value })),
      paste.added,
    )
    return true
  }

  const addDataPoolColumn = (name: string): boolean => {
    const trimmed = name.trim()
    if (!trimmed) return false
    setDataPoolActionNotice('')
    setDataPoolActionError('')
    editSession.addColumn(trimmed)
    return true
  }

  const removeDataPoolColumn = (name: string): boolean => {
    setDataPoolActionNotice('')
    setDataPoolActionError('')
    setSearchColumn(current => (current === name ? '' : current))
    setColumnFilters(current => {
      if (!(name in current)) return current
      const next = { ...current }
      delete next[name]
      return Object.keys(next).length === 0 ? EMPTY_COLUMN_FILTERS : next
    })
    setSort(current => (current?.column === name ? null : current))
    editSession.removeColumn(name)
    return true
  }

  const deleteStagedRows = (rowIds: string[]): boolean => {
    if (rowIds.length === 0) return false
    setDataPoolActionNotice('')
    setDataPoolActionError('')
    editSession.deleteRows(rowIds)
    return true
  }

  const ensureServerFacets = async () => {
    const poolId = selectedDataPoolId
    if (!poolId || serverFacets || !dataPoolRowsHasMore) return
    const generation = dataPoolRowsLoadGenerationRef.current
    try {
      const details = await api.getDataPool(poolId, { limit: 1, offset: 0, facets: true })
      if (
        selectedDataPoolIdRef.current === poolId
        && generation === dataPoolRowsLoadGenerationRef.current
        && details.facets
      ) {
        setServerFacets(details.facets)
      }
    } catch {
      // Fall back to loaded rows if facet prefetch fails.
    }
  }

  const loadMoreDataPoolRows = async () => {
    const poolId = selectedDataPoolId
    const activeQ = queryRef.current
    if (!poolId || dataPoolRowsLoadBusy || !dataPoolRowsHasMore) return
    if (!activeQ.hasServerQuery && !dataPoolRowsNextCursor) return
    const generation = dataPoolRowsLoadGenerationRef.current
    const cursor = dataPoolRowsNextCursor
    setDataPoolRowsLoadBusy(true)
    try {
      const details = activeQ.hasServerQuery
        ? await api.getDataPool(poolId, {
            limit: DATA_POOL_ROW_PAGE_SIZE,
            offset: dataPoolRowsRef.current.length,
            search: activeQ.debouncedSearchQuery,
            searchColumn: activeQ.searchColumn,
            filters: activeQ.normalizedFilters,
            facets: true,
            sort: activeQ.sort?.column,
            order: activeQ.sort?.direction,
            revision: activeQ.dataPoolRowsRevision || undefined,
          })
        : await api.getDataPool(poolId, { limit: DATA_POOL_ROW_PAGE_SIZE, cursor: cursor || undefined })
      if (selectedDataPoolIdRef.current !== poolId || generation !== dataPoolRowsLoadGenerationRef.current) return
      const rows = details.rows || []
      mergeKnownPoolColumns(details.data_pool, rows)
      setDataPoolRows(current => {
        const seen = new Set(current.map(row => row.id))
        return [...current, ...rows.filter(row => !seen.has(row.id))]
      })
      const total = details.total ?? dataPoolRowsTotal
      setDataPoolRowsTotal(total)
      setDataPoolUnfilteredTotal(details.unfiltered_total ?? total)
      setListedRowCount(poolId, details.unfiltered_total ?? details.total)
      if (details.revision) setDataPoolRowsRevision(details.revision)
      if (details.facets) setServerFacets(details.facets)
      setDataPoolRowsNextCursor(details.next_cursor || null)
      setDataPoolRowsHasMore(activeQ.hasServerQuery
        ? (details.has_more ?? (dataPoolRowsRef.current.length + rows.length) < total)
        : Boolean(details.next_cursor) && (details.has_more ?? true))
      setDataPoolActionError('')
    } catch (error: unknown) {
      if (selectedDataPoolIdRef.current === poolId && generation === dataPoolRowsLoadGenerationRef.current) {
        if (error instanceof ApiError && error.status === 409) {
          try {
            await refreshDataPoolRows(poolId)
            if (selectedDataPoolIdRef.current === poolId) {
              setDataPoolActionError('')
              setDataPoolActionNotice('Data pool rows changed while the next page was loading. The list was refreshed from the beginning.')
            }
          } catch {
            if (selectedDataPoolIdRef.current === poolId) {
              setDataPoolActionError('Data pool rows changed while the next page was loading, and the automatic refresh failed. Refresh the list before continuing.')
            }
          }
          return
        }
        setDataPoolActionError(getErrorMessage(error, 'Unable to load more data pool rows'))
      }
    } finally {
      if (selectedDataPoolIdRef.current === poolId && generation === dataPoolRowsLoadGenerationRef.current) {
        setDataPoolRowsLoadBusy(false)
      }
    }
  }

  const beginDataPoolImport = async (file: File) => {
    const poolId = selectedDataPoolId
    if (!poolId) return
    setDataPoolImportBusy(true)
    setDataPoolActionNotice('')
    try {
      const preview = await api.importDataPoolRows(poolId, file, { dryRun: true })
      if (selectedDataPoolIdRef.current !== poolId) return
      setDataPoolImportDraft({ poolId, file, preview })
      // append_warning means an append commit is known to be rejected. Start
      // on the safe replacement path while keeping both choices visible.
      setDataPoolImportMode(preview.mode === 'replace' || preview.append_warning ? 'replace' : 'append')
      setDataPoolActionError('')
    } catch (error: unknown) {
      if (selectedDataPoolIdRef.current === poolId) {
        setDataPoolImportDraft(null)
        setDataPoolActionError(getErrorMessage(error, 'Unable to read the uploaded file'))
      }
    } finally {
      setDataPoolImportBusy(false)
    }
  }

  const cancelDataPoolImport = () => {
    setDataPoolImportDraft(null)
    setDataPoolImportMode('append')
  }

  const confirmDataPoolImport = async (): Promise<boolean> => {
    const draft = dataPoolImportDraft
    if (!draft) return true
    const mode = dataPoolImportMode
    const poolName = dataPools.find(candidate => candidate.id === draft.poolId)?.name || draft.poolId
    setDataPoolImportBusy(true)
    try {
      let result: DataPoolImportResult
      try {
        result = await api.importDataPoolRows(draft.poolId, draft.file, { mode })
      } catch (error: unknown) {
        if (selectedDataPoolIdRef.current === draft.poolId) {
          setDataPoolActionError(getErrorMessage(error, `Unable to import rows into "${poolName}"`))
        }
        return false
      }
      if (selectedDataPoolIdRef.current === draft.poolId) {
        setDataPoolImportDraft(null)
        setDataPoolImportMode('append')
        editSession.discard()
        setCommitDialogOpen(false)
        setCommitError('')
        setCommitConflictImpact(null)
        setServerFacets(undefined)
        if (mode === 'replace') {
          const importedCols = result.columns || []
          const allowed = new Set(importedCols)
          const prevQ = queryRef.current
          const nextSearchCol = prevQ.searchColumn && allowed.has(prevQ.searchColumn) ? prevQ.searchColumn : ''
          const normalizedEntries = Object.entries(prevQ.normalizedFilters).filter(([col]) => allowed.has(col))
          const nextNormalizedFilters = normalizedEntries.length === 0 ? EMPTY_COLUMN_FILTERS : Object.fromEntries(normalizedEntries)
          const nextSort = prevQ.sort && allowed.has(prevQ.sort.column) ? prevQ.sort : null
          const importedHasMore = (result.total ?? 0) > DATA_POOL_ROW_PAGE_SIZE
          const nextHasServerQuery = importedHasMore && Boolean(
            prevQ.debouncedSearchQuery.trim() || hasActiveColumnFilters(nextNormalizedFilters) || nextSort,
          )
          const nextSig = nextHasServerQuery
            ? JSON.stringify({
                q: prevQ.debouncedSearchQuery.trim(),
                col: nextSearchCol.trim(),
                f: nextNormalizedFilters,
                s: nextSort,
              })
            : ''
          const nextLoadKey = `${draft.poolId}\u0000${nextSig}`
          if (nextLoadKey !== currentLoadKeyRef.current) {
            skipEffectLoadKeyRef.current = nextLoadKey
          }
          queryRef.current = {
            ...prevQ,
            searchColumn: nextSearchCol,
            normalizedFilters: nextNormalizedFilters,
            sort: nextSort,
            hasServerQuery: nextHasServerQuery,
          }
          currentLoadKeyRef.current = nextLoadKey
          setKnownPoolColumns(importedCols)
          setDataPools(current => current.map(pool => (pool.id === draft.poolId ? { ...pool, columns: importedCols.length > 0 ? importedCols : undefined } : pool)))
          setSearchColumn(nextSearchCol)
          setColumnFilters(current => {
            const entries = Object.entries(current).filter(([col]) => allowed.has(col))
            if (entries.length === Object.keys(current).length) return current
            return entries.length === 0 ? EMPTY_COLUMN_FILTERS : Object.fromEntries(entries)
          })
          setSort(current => (current && allowed.has(current.column) ? current : null))
          setPoolHasMultiplePages(importedHasMore)
        }
      }
      try {
        const refreshed = await refreshDataPoolRows(draft.poolId)
        if (!refreshed) return true
      } catch {
        if (selectedDataPoolIdRef.current === draft.poolId) {
          setDataPoolActionError('')
          setDataPoolActionNotice(`Imported ${groupThousands(result.imported ?? 0)} row(s) in ${mode} mode, but the row list could not be reloaded. The import succeeded—do not import the file again. Refresh the list to verify it.`)
        }
        return true
      }
      // Only speak for the pool the user is still looking at; the import
      // itself is done either way.
      if (selectedDataPoolIdRef.current === draft.poolId) {
        setDataPoolActionError('')
        setDataPoolActionNotice(`Imported ${groupThousands(result.imported ?? 0)} row(s) in ${mode} mode; the data pool now holds ${groupThousands(result.total ?? 0)} row(s).`)
      }
      return true
    } finally {
      setDataPoolImportBusy(false)
    }
  }

  const exportDataPool = async () => {
    const poolId = selectedDataPoolId
    if (!poolId) return
    const pool = dataPools.find(candidate => candidate.id === poolId)
    setDataPoolExportBusy(true)
    try {
      const { blob, filename } = await api.exportDataPoolRows(poolId)
      const safeName = (pool?.name || 'data-pool').trim().replace(/[^A-Za-z0-9_-]+/g, '-') || 'data-pool'
      const downloadName = filename || `${safeName}.apexload.csv`
      const outcome = await downloadBlob(blob, downloadName)
      if (selectedDataPoolIdRef.current === poolId) {
        setDataPoolActionError('')
        if (outcome !== 'cancelled') {
          setDataPoolActionNotice(`Exported ${downloadName}.`)
        }
      }
    } catch (error: unknown) {
      if (selectedDataPoolIdRef.current === poolId) {
        setDataPoolActionError(getErrorMessage(error, `Unable to export data pool "${pool?.name || poolId}"`))
      }
    } finally {
      setDataPoolExportBusy(false)
    }
  }

  const deleteDataPoolRow = async (row: SharedDataPoolRow) => {
    editSession.deleteRows([row.id])
    setConfirmDeleteRow(null)
  }

  const activeFilterQuery = useMemo<DataPoolFilterQueryInput>(() => {
    const allowed = new Set(dataPoolGridColumns)
    const trimmed = searchColumn.trim()
    const filteredEntries = Object.entries(normalizedFilters).filter(([col]) => allowed.has(col))
    const activeSort = sort && allowed.has(sort.column) ? sort : null
    return {
      search: searchQuery.trim() || undefined,
      search_column: trimmed && allowed.has(trimmed) ? trimmed : undefined,
      column_filters: filteredEntries.length > 0 ? Object.fromEntries(filteredEntries) : undefined,
      sort: activeSort?.column || undefined,
      order: activeSort?.direction || undefined,
    }
  }, [searchQuery, searchColumn, normalizedFilters, sort, dataPoolGridColumns])

  const dryRunCommit = async (): Promise<DataPoolCommitResponse | null> => {
    const pool = selectedDataPool
    if (!pool || !api.commitDataPoolChanges) return null
    setCommitConflictImpact(null)
    const req = editSession.buildCommitRequest({
      mode: 'replace',
      dryRun: true,
      ifUpdatedAt: pool.updated_at,
      ifRowsRevision: dataPoolRowsRevision || undefined,
      ifColumns: pool.columns,
    })
    return api.commitDataPoolChanges(pool.id, req)
  }

  const commitEdits = async (options: {
    mode: 'replace' | 'copy'
    targetName: string
    targetDescription: string
    allowBreakingScriptImpact: boolean
  }): Promise<boolean> => {
    const pool = selectedDataPool
    if (!pool || commitBusy) return false
    setCommitBusy(true)
    setCommitError('')
    try {
      const baseReq = editSession.buildCommitRequest({
        mode: options.mode,
        targetName: options.targetName,
        targetDescription: options.targetDescription,
        allowBreakingScriptImpact: options.allowBreakingScriptImpact,
        ifUpdatedAt: pool.updated_at,
        ifRowsRevision: dataPoolRowsRevision || undefined,
        ifColumns: pool.columns,
      })
      let req = baseReq
      if (options.mode === 'copy') {
        const copySig = JSON.stringify({
          poolId: pool.id,
          targetName: baseReq.target_name,
          targetDescription: baseReq.target_description,
          hasColumns: baseReq.has_columns,
          columns: baseReq.columns,
          removedColumns: baseReq.removed_columns,
          updatedRows: baseReq.updated_rows,
          deletedRowIds: baseReq.deleted_row_ids,
          addedRows: baseReq.added_rows,
        })
        if (copyIdempotencyRef.current?.sig !== copySig) {
          copyIdempotencyRef.current = { sig: copySig, key: randomRequestKey() }
        }
        req = { ...baseReq, idempotency_key: copyIdempotencyRef.current.key }
      }
      const result = await api.commitDataPoolChanges(pool.id, req)
      copyIdempotencyRef.current = null
      editSession.discard()
      setCommitDialogOpen(false)
      setCommitError('')
      setCommitConflictImpact(null)
      refreshUsage()
      if (options.mode === 'replace') {
        setServerFacets(undefined)
        if (result.revision) setDataPoolRowsRevision(result.revision)
        if (!result.data_pool.columns?.length && result.row_count === 0) {
          setKnownPoolColumns([])
        }
        setDataPools(current => current.map(p => (p.id === result.data_pool.id ? { ...result.data_pool, row_count: result.row_count } : p)))
        try {
          const refreshed = await refreshDataPoolRows(pool.id)
          if (selectedDataPoolIdRef.current === pool.id) {
            setDataPoolActionError('')
            setDataPoolActionNotice(refreshed
              ? `Saved changes to "${result.data_pool.name}".`
              : `Saved changes to "${result.data_pool.name}", but the row list could not be reloaded. The changes were saved—do not save them again. Refresh the list to verify them.`)
          }
        } catch (reloadError: unknown) {
          if (selectedDataPoolIdRef.current === pool.id) {
            const detail = getErrorMessage(reloadError, 'Unable to load data pool rows')
            setDataPoolActionError('')
            setDataPoolActionNotice(`Saved changes to "${result.data_pool.name}", but the row list could not be reloaded (${detail}). The changes were saved—do not save them again. Refresh the list to verify them.`)
          }
        }
      } else {
        const listed = await loadDataPools()
        if (activeDataPoolProjectIdRef.current !== pool.project_id) return true
        if (listed) selectPool(result.data_pool.id)
        setDataPoolActionError('')
        setDataPoolActionNotice(listed
          ? `Created data pool copy "${result.data_pool.name}" with ${groupThousands(result.row_count)} ${result.row_count === 1 ? 'row' : 'rows'}.`
          : `Created data pool copy "${result.data_pool.name}" with ${groupThousands(result.row_count)} ${result.row_count === 1 ? 'row' : 'rows'}, but the pool list could not be reloaded.`)
      }
      return true
    } catch (error: unknown) {
      if (error instanceof ApiError && error.status >= 400 && error.status < 500 && error.status !== 408 && error.status !== 429) {
        copyIdempotencyRef.current = null
      }
      if (error instanceof ApiError && error.status === 409 && error.code === 'data_pool_script_impact') {
        const payloadImpact = (error.payload as { script_impact?: DataPoolScriptImpact } | undefined)?.script_impact
        if (payloadImpact) setCommitConflictImpact(payloadImpact)
        setCommitError(error.message || 'Saving these changes breaks linked scripts. Confirm replace anyway or save as a copy.')
      } else {
        setCommitError(getErrorMessage(error, 'Unable to save changes'))
      }
      return false
    } finally {
      setCommitBusy(false)
    }
  }

  const saveFilteredAsPool = async (targetName: string, targetDescription: string): Promise<boolean> => {
    const pool = selectedDataPool
    if (!pool || commitBusy) return false
    setCommitBusy(true)
    setFilteredSaveError('')
    try {
      const baseReq = editSession.buildCommitRequest({
        mode: 'filtered_copy',
        targetName,
        targetDescription,
        filterQuery: activeFilterQuery,
        ifRowsRevision: dataPoolRowsRevision || undefined,
      })
      const filterSig = JSON.stringify({
        poolId: pool.id,
        targetName: baseReq.target_name,
        targetDescription: baseReq.target_description,
        hasColumns: baseReq.has_columns,
        columns: baseReq.columns,
        removedColumns: baseReq.removed_columns,
        updatedRows: baseReq.updated_rows,
        deletedRowIds: baseReq.deleted_row_ids,
        addedRows: baseReq.added_rows,
        filterQuery: baseReq.filter_query,
      })
      if (filteredSaveIdempotencyRef.current?.sig !== filterSig) {
        filteredSaveIdempotencyRef.current = { sig: filterSig, key: randomRequestKey() }
      }
      const result = await api.commitDataPoolChanges(pool.id, {
        ...baseReq,
        idempotency_key: filteredSaveIdempotencyRef.current.key,
      })
      filteredSaveIdempotencyRef.current = null
      setFilteredSaveOpen(false)
      setFilteredSaveError('')
      refreshUsage()
      const listed = await loadDataPools()
      if (activeDataPoolProjectIdRef.current !== pool.project_id) return true
      setDataPoolActionError('')
      setDataPoolActionNotice(listed
        ? `Created filtered data pool "${result.data_pool.name}" with ${groupThousands(result.row_count)} ${result.row_count === 1 ? 'row' : 'rows'}.`
        : `Created filtered data pool "${result.data_pool.name}" with ${groupThousands(result.row_count)} ${result.row_count === 1 ? 'row' : 'rows'}, but the pool list could not be reloaded.`)
      return true
    } catch (error: unknown) {
      if (error instanceof ApiError && error.status >= 400 && error.status < 500 && error.status !== 408 && error.status !== 429) {
        filteredSaveIdempotencyRef.current = null
      }
      setFilteredSaveError(getErrorMessage(error, 'Unable to save filtered data pool'))
      return false
    } finally {
      setCommitBusy(false)
    }
  }

  // The typed draft, for Shared assets: closing the dialog or leaving the page asks about it.
  const draftDirty = Boolean(dataPoolName.trim() || dataPoolDescription.trim())
  const draftReady = Boolean(dataPoolName.trim()) && Boolean(dataPoolCreateProjectId)
  const draftDirtyRef = useRef(draftDirty)
  draftDirtyRef.current = draftDirty
  const saveDraftRef = useRef<() => Promise<boolean>>(async () => true)
  saveDraftRef.current = async () => !draftDirty || (await createDataPool()) !== null
  const discardDraftRef = useRef<() => void>(() => undefined)
  discardDraftRef.current = () => { setDataPoolName(''); setDataPoolDescription(''); setDataPoolProjectId('') }
  const draftGuard = useMemo<NavigationGuard>(() => ({
    id: dataPoolDraftGuardId(activeProject?.id),
    label: 'New data pool',
    canSave: draftReady,
    isDirty: () => draftDirtyRef.current,
    save: () => saveDraftRef.current(),
    discard: () => discardDraftRef.current(),
  }), [activeProject?.id, draftReady])
  useNavigationGuard(draftGuard, draftDirty)

  // Typing into an empty draft binds it to the project on screen, so a
  // workspace switch mid-draft cannot file the pool somewhere else.
  const setDraftField = (field: 'name' | 'description', next: string) => {
    const other = field === 'name' ? dataPoolDescription : dataPoolName
    const current = field === 'name' ? dataPoolName : dataPoolDescription
    if (!current.trim() && !other.trim() && next.trim()) setDataPoolProjectId(activeProject?.id || '')
    if (!next.trim() && !other.trim()) setDataPoolProjectId('')
    if (field === 'name') setDataPoolName(next)
    else setDataPoolDescription(next)
  }

  return {
    activeProject,
    poolUses,
    poolScriptUses,
    pools: dataPools,
    listStatus,
    listError,
    reload: loadDataPools,
    /** Reloads the list and the open pool's rows (the page's Refresh and Retry). */
    reloadWithRows: reloadDataPoolsAndRows,
    selectedId: selectedDataPoolId,
    selectedPool: selectedDataPool,
    selectPool,
    notice: dataPoolActionNotice,
    clearNotice,
    error: dataPoolActionError,
    clearError,
    draft: { name: dataPoolName, description: dataPoolDescription, projectId: dataPoolCreateProjectId, setField: setDraftField },
    create: createDataPool,
    catalogBusy: dataPoolCatalogMutationBusy,
    confirmDeletePool,
    requestDeletePool,
    cancelDeletePool: () => setConfirmDeletePool(null),
    deletePool: deleteDataPool,
    rows: dataPoolRows,
    rowsTotal: dataPoolRowsTotal,
    unfilteredRowsTotal: dataPoolUnfilteredTotal,
    rowsHasMore: dataPoolRowsHasMore,
    rowsNextCursor: dataPoolRowsNextCursor,
    rowsLoadBusy: dataPoolRowsLoadBusy,
    rowsLoaded,
    effectiveTotalRows: editSession.effectiveTotalRows,
    gridColumns: dataPoolGridColumns,
    gridRows: dataPoolGridRows,
    columnBadges,
    columnFacets: gridColumnFacets,
    ensureServerFacets,
    searchQuery,
    setSearchQuery,
    searchColumn,
    setSearchColumn,
    columnFilters: normalizedFilters,
    setColumnFilters,
    sort,
    setSort,
    hasServerQuery,
    poolHasMultiplePages,
    debouncedSearchQuery,
    activeFilterQuery,
    editSession,
    commitDialogOpen,
    openCommitDialog: () => { setCommitError(''); setCommitConflictImpact(null); setCommitDialogOpen(true) },
    closeCommitDialog: () => { if (!commitBusy) { setCommitDialogOpen(false); setCommitError(''); setCommitConflictImpact(null) } },
    filteredSaveOpen,
    openFilteredSaveDialog: () => { setFilteredSaveError(''); setFilteredSaveOpen(true) },
    closeFilteredSaveDialog: () => { if (!commitBusy) { setFilteredSaveOpen(false); setFilteredSaveError('') } },
    commitBusy,
    commitError,
    commitConflictImpact,
    filteredSaveError,
    dryRunCommit,
    commitEdits,
    saveFilteredAsPool,
    commitCell: commitDataPoolCell,
    clearCell: clearDataPoolCell,
    addRows: addDataPoolRows,
    addBlankRow: addDataPoolBlankRow,
    pasteCells: pasteDataPoolCells,
    deleteStagedRows,
    addColumn: addDataPoolColumn,
    removeColumn: removeDataPoolColumn,
    loadMoreRows: loadMoreDataPoolRows,
    importInputRef: dataPoolImportInputRef,
    importDraft: dataPoolImportDraft,
    importMode: dataPoolImportMode,
    setImportMode: setDataPoolImportMode,
    importBusy: dataPoolImportBusy,
    beginImport: beginDataPoolImport,
    cancelImport: cancelDataPoolImport,
    confirmImport: confirmDataPoolImport,
    exportBusy: dataPoolExportBusy,
    exportPool: exportDataPool,
    rowDeleteBusy: dataPoolRowDeleteBusy,
    confirmDeleteRow,
    requestDeleteRow: (rowId: string) => editSession.deleteRows([rowId]),
    cancelDeleteRow: () => setConfirmDeleteRow(null),
    deleteRow: deleteDataPoolRow,
  }
}

export type DataPoolsController = ReturnType<typeof useDataPoolsController>
