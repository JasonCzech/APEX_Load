import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { ApiError } from '../hooks/apiClient'
import { type DataPoolImportResult } from '../hooks/api/useScriptApi'
import { useApi } from '../hooks/useApi'
import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type { Project, SharedDataPool, SharedDataPoolListEntry, SharedDataPoolRow } from '../types'
import type { SharedAssetDataPoolScriptUse, SharedAssetScenarioUse } from '../types/sharedAssets'
import { downloadBlob } from '../utils/fileUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { confirmAction } from './ux/confirmAction'
import { clearSettingsBreadcrumb, readSettingsBreadcrumb, writeSettingsBreadcrumb } from './settingsBreadcrumbs'
import { formatDateTime } from './settingsPageFormatters'
import { isActiveDataPoolRowStatus } from './dataPoolRowStatus'
import { type DataGridRow } from './ux/DataRowGrid'
import { orderedGridColumns, rowsToCSV } from './ux/dataRowGridModel'
import { groupThousands } from '../utils/numberFormat'

const DATA_POOL_ROW_PAGE_SIZE = 100
const DATA_POOL_NOTICE_BREADCRUMB = 'apexload.settings.dataPoolNotice'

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
export function useDataPoolsController({ activeProject, poolUses, poolScriptUses = noScriptUses, refreshUsage }: DataPoolsControllerOptions) {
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
  const [dataPoolRowsNextCursor, setDataPoolRowsNextCursor] = useState<string | null>(null)
  const [dataPoolRowsHasMore, setDataPoolRowsHasMore] = useState(false)
  const [dataPoolRowsLoadBusy, setDataPoolRowsLoadBusy] = useState(false)
  const [dataPoolCatalogMutationBusy, setDataPoolCatalogMutationBusy] = useState(false)
  // The draft binds the uploaded file to the pool it was previewed against, so
  // a pool switch during the dry-run upload can never commit into another pool.
  const [dataPoolImportDraft, setDataPoolImportDraft] = useState<{ poolId: string; file: File; preview: DataPoolImportResult } | null>(null)
  const [dataPoolImportMode, setDataPoolImportMode] = useState<'append' | 'replace'>('append')
  const [dataPoolImportBusy, setDataPoolImportBusy] = useState(false)
  const [dataPoolExportBusy, setDataPoolExportBusy] = useState(false)
  const [dataPoolRowDeleteBusy, setDataPoolRowDeleteBusy] = useState(false)
  const dataPoolImportInputRef = useRef<HTMLInputElement | null>(null)
  // Cell saves read the latest row version from here and run one at a time.
  const dataPoolRowsRef = useRef<SharedDataPoolRow[]>([])
  const dataPoolCellQueueRef = useRef<Promise<unknown>>(Promise.resolve())
  const selectedDataPoolIdRef = useRef('')
  const dataPoolCatalogMutationBusyRef = useRef(false)
  const dataPoolRowDeleteBusyRef = useRef(false)
  const dataPoolLoadGenerationRef = useRef(0)
  const dataPoolRowsLoadGenerationRef = useRef(0)
  const activeDataPoolProjectIdRef = useRef(activeProject?.id)
  activeDataPoolProjectIdRef.current = activeProject?.id
  dataPoolRowsRef.current = dataPoolRows
  const dataPoolCreateProjectId = dataPoolProjectId || activeProject?.id || ''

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

  useEffect(() => {
    let cancelled = false
    const generation = ++dataPoolRowsLoadGenerationRef.current
    selectedDataPoolIdRef.current = selectedDataPoolId
    setDataPoolImportDraft(null)
    setDataPoolImportMode('append')
    setDataPoolRows([])
    setDataPoolRowsTotal(0)
    setDataPoolRowsNextCursor(null)
    setDataPoolRowsHasMore(false)
    setDataPoolRowsLoadBusy(Boolean(selectedDataPoolId))
    const loadRows = async () => {
      if (!selectedDataPoolId) {
        setDataPoolRows([])
        setDataPoolRowsTotal(0)
        setDataPoolRowsNextCursor(null)
        setDataPoolRowsHasMore(false)
        return
      }
      try {
        const response = await api.getDataPool(selectedDataPoolId, { limit: DATA_POOL_ROW_PAGE_SIZE, cursor: '' })
        if (!cancelled && generation === dataPoolRowsLoadGenerationRef.current) {
          const rows = response.rows || []
          setDataPoolRows(rows)
          setDataPoolRowsTotal(response.total ?? rows.length)
          setListedRowCount(selectedDataPoolId, response.total)
          setDataPoolRowsNextCursor(response.next_cursor || null)
          setDataPoolRowsHasMore(Boolean(response.next_cursor) && (response.has_more ?? true))
        }
      } catch (error: unknown) {
        if (
          !cancelled
          && selectedDataPoolIdRef.current === selectedDataPoolId
          && generation === dataPoolRowsLoadGenerationRef.current
        ) {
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
  }, [api, selectedDataPoolId, setListedRowCount])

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
  // The pool's stored order first, then columns only rows use; columns added
  // in the grid stay visible before any row fills them.
  const dataPoolGridColumns = orderedGridColumns(selectedDataPool?.columns, dataPoolRows.map(row => row.data || {}), true)
  const dataPoolGridRows: DataGridRow[] = dataPoolRows.map(row => {
    const status = (row.status || '').trim()
    return {
      id: row.id,
      values: row.data || {},
      status: isActiveDataPoolRowStatus(status) ? undefined : `${status}, skipped by runs`,
      details: `${status || 'active'} · version ${row.version} · updated ${formatDateTime(row.updated_at)}`,
    }
  })

  const replaceDataPoolRow = (updated: SharedDataPoolRow) => {
    dataPoolRowsRef.current = dataPoolRowsRef.current.map(row => row.id === updated.id ? updated : row)
    setDataPoolRows(current => current.map(row => row.id === updated.id ? updated : row))
  }

  const refreshDataPoolRows = async (poolId: string): Promise<boolean> => {
    // A late mutation from a pool the user has left must not invalidate the
    // active pool's generation or take ownership of its busy state; its
    // listed count is still brought up to date, from one bounded read.
    if (selectedDataPoolIdRef.current !== poolId) {
      void api.getDataPool(poolId, { limit: 1, cursor: '' }).then(details => setListedRowCount(poolId, details.total), () => undefined)
      return false
    }
    const generation = ++dataPoolRowsLoadGenerationRef.current
    // Reload as many rows as were showing, so a row the user reached through
    // "Load more" (and any value kept in its cells) doesn't vanish.
    const keep = Math.max(DATA_POOL_ROW_PAGE_SIZE, dataPoolRowsRef.current.length)
    setDataPoolRowsLoadBusy(true)
    try {
      let details = await api.getDataPool(poolId, { limit: DATA_POOL_ROW_PAGE_SIZE, cursor: '' })
      const stale = () => selectedDataPoolIdRef.current !== poolId || generation !== dataPoolRowsLoadGenerationRef.current
      // The user moved on while this read ran: its total still keeps the listed count current.
      if (stale()) { if (selectedDataPoolIdRef.current !== poolId) setListedRowCount(poolId, details.total); return false }
      const latest = details.data_pool
      const rows = [...(details.rows || [])]
      // Bounded: one extra page of slack, and stop when a page adds nothing.
      for (let pages = 1; rows.length < keep && details.next_cursor && (details.has_more ?? true) && pages <= Math.ceil(keep / DATA_POOL_ROW_PAGE_SIZE); pages++) {
        details = await api.getDataPool(poolId, { limit: DATA_POOL_ROW_PAGE_SIZE, cursor: details.next_cursor })
        if (stale()) { if (selectedDataPoolIdRef.current !== poolId) setListedRowCount(poolId, details.total); return false }
        const seen = new Set(rows.map(row => row.id))
        const fresh = (details.rows || []).filter(row => !seen.has(row.id))
        if (fresh.length === 0) break
        rows.push(...fresh)
      }
      // An import can change the pool's column order; take the server's copy,
      // keeping the listed count, which the total below brings up to date.
      if (latest?.id === poolId) setDataPools(current => current.map(pool => pool.id === poolId ? { ...latest, row_count: pool.row_count } : pool))
      setDataPoolRows(rows)
      setDataPoolRowsTotal(details.total ?? rows.length)
      setListedRowCount(poolId, details.total)
      setDataPoolRowsNextCursor(details.next_cursor || null)
      setDataPoolRowsHasMore(Boolean(details.next_cursor) && (details.has_more ?? true))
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

  // One cell is one row update carrying the version the row was loaded at.
  // Saves are queued so a second edit to the same row sends the version the
  // first one returned instead of conflicting with it.
  // Resolves true when saved, or why it wasn't; the grid shows that reason at
  // the cell, so a failed cell save doesn't also raise the page error.
  const commitDataPoolCell = (gridRow: DataGridRow, column: string, value: string): Promise<boolean | string> => {
    const poolId = selectedDataPoolId
    const save = async (): Promise<boolean | string> => {
      const row = dataPoolRowsRef.current.find(candidate => candidate.id === gridRow.id)
      if (!poolId || !row || selectedDataPoolIdRef.current !== poolId) return false
      setDataPoolActionNotice('')
      try {
        const updated = await api.updateDataPoolRow(poolId, row.id, { data: { ...(row.data || {}), [column]: value }, version: row.version })
        if (selectedDataPoolIdRef.current === poolId) {
          replaceDataPoolRow(updated)
          setDataPoolActionError('')
        }
        return true
      } catch (error: unknown) {
        if (selectedDataPoolIdRef.current !== poolId) return false
        const conflict = error instanceof ApiError && error.status === 409
        const deleted = error instanceof ApiError && error.status === 404
        if (conflict || deleted) {
          try {
            await refreshDataPoolRows(poolId)
          } catch {
            // The failed save stays the message; the list keeps its last state.
          }
        }
        if (deleted) {
          // The row and its cell are gone, so the page says what happened.
          setDataPoolActionError('The row you were editing was deleted, and the list has been reloaded.')
          return false
        }
        return conflict
          ? 'The row changed while you were editing, and the list now shows its latest values; Enter saves your value over them.'
          : getErrorMessage(error, 'The server refused the change.')
      }
    }
    const result = dataPoolCellQueueRef.current.then(save, save)
    dataPoolCellQueueRef.current = result.catch(() => undefined)
    return result
  }

  const addDataPoolRows = async (added: Record<string, string>[]): Promise<boolean> => {
    const poolId = selectedDataPoolId
    if (!poolId || added.length === 0) return false
    const single = added.length === 1
    setDataPoolActionNotice('')
    try {
      if (single) {
        await api.createDataPoolRow(poolId, { data: added[0] })
      } else {
        // Pasted rows go in as one append import: one request and one
        // transaction rather than a request per row.
        const columns = orderedGridColumns(dataPoolGridColumns, added)
        const file = new File([rowsToCSV(columns, added)], 'pasted-rows.csv', { type: 'text/csv' })
        await api.importDataPoolRows(poolId, file, { mode: 'append', delimiter: 'comma' })
      }
    } catch (error: unknown) {
      if (selectedDataPoolIdRef.current === poolId) {
        setDataPoolActionError(getErrorMessage(error, single ? 'Unable to add the row' : 'Unable to add the pasted rows'))
      }
      return false
    }
    // The rows are saved. A failed reload must not invite adding them again.
    const outcome = single ? 'Row added' : `${groupThousands(added.length)} rows added`
    try {
      const refreshed = await refreshDataPoolRows(poolId)
      if (!refreshed) return true
    } catch {
      if (selectedDataPoolIdRef.current === poolId) {
        setDataPoolActionError('')
        setDataPoolActionNotice(`${outcome}, but the row list could not be reloaded. The save succeeded—do not add ${single ? 'it' : 'them'} again. Refresh the list to verify it.`)
      }
      return true
    }
    if (selectedDataPoolIdRef.current === poolId) {
      setDataPoolActionError('')
      setDataPoolActionNotice(`${outcome}.`)
    }
    return true
  }

  // Columns are the pool's stored order; adding or removing one replaces it.
  const saveDataPoolColumns = async (columns: string[], done: string, failed: string): Promise<boolean> => {
    const pool = selectedDataPool
    if (!pool) return false
    try {
      const updated = await api.updateDataPool(pool.id, { name: pool.name, columns, updated_at: pool.updated_at })
      setDataPools(current => current.map(candidate => candidate.id === updated.id ? { ...updated, row_count: candidate.row_count } : candidate))
      setDataPoolActionError('')
      setDataPoolActionNotice(done)
      return true
    } catch (error: unknown) {
      if (selectedDataPoolIdRef.current !== pool.id) return false
      if (error instanceof ApiError && error.status === 409) {
        try {
          await refreshDataPoolRows(pool.id)
        } catch {
          // Reported below either way.
        }
        setDataPoolActionError('This data pool changed since it was loaded and has been reloaded. Try again.')
      } else {
        setDataPoolActionError(getErrorMessage(error, failed))
      }
      return false
    }
  }

  const addDataPoolColumn = (name: string) => saveDataPoolColumns([...dataPoolGridColumns, name], `Column ${name} added. Rows leave it unset until you fill it in.`, 'Unable to add the column')
  const removeDataPoolColumn = async (name: string) => {
    // Only a column no row fills can be removed, so a script reading it is refused already;
    // removing it means the script must stop reading it, not just fill it in.
    const linked = selectedDataPool ? poolScriptUses(selectedDataPool.id) : []
    const consequence = `A script that reads ${name} is refused now, because no row has a value for it. Once the column is removed, filling in values no longer fixes that: the script must stop reading ${name}, or the column must be added again.`
    if (linked === undefined) {
      const accepted = await confirmAction(`It is not known yet which scripts link this data pool. ${consequence}`, { title: `Remove the column ${name}?`, confirmLabel: 'Remove column', destructive: true })
      if (!accepted) return false
    } else if (linked.length > 0) {
      const names = [...new Set(linked.map(use => use.name))]
      const accepted = await confirmAction(
        `${names.length === 1 ? 'The script' : `${names.length} scripts`} ${names.slice(0, 3).join(', ')}${names.length > 3 ? ', …' : ''} ${names.length === 1 ? 'links' : 'link'} this data pool. ${consequence}`,
        { title: `Remove the column ${name}?`, confirmLabel: 'Remove column', destructive: true },
      )
      if (!accepted) return false
    }
    return saveDataPoolColumns(dataPoolGridColumns.filter(column => column !== name), `Column ${name} removed.`, 'Unable to remove the column')
  }

  const loadMoreDataPoolRows = async () => {
    const poolId = selectedDataPoolId
    if (!poolId || dataPoolRowsLoadBusy || !dataPoolRowsHasMore || !dataPoolRowsNextCursor) return
    const generation = dataPoolRowsLoadGenerationRef.current
    const cursor = dataPoolRowsNextCursor
    setDataPoolRowsLoadBusy(true)
    try {
      const details = await api.getDataPool(poolId, { limit: DATA_POOL_ROW_PAGE_SIZE, cursor })
      if (selectedDataPoolIdRef.current !== poolId || generation !== dataPoolRowsLoadGenerationRef.current) return
      const rows = details.rows || []
      setDataPoolRows(current => {
        const seen = new Set(current.map(row => row.id))
        return [...current, ...rows.filter(row => !seen.has(row.id))]
      })
      setDataPoolRowsTotal(details.total ?? dataPoolRowsTotal)
      setListedRowCount(poolId, details.total)
      setDataPoolRowsNextCursor(details.next_cursor || null)
      setDataPoolRowsHasMore(Boolean(details.next_cursor) && (details.has_more ?? true))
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
    const poolId = row.pool_id
    if (!poolId || dataPoolRowDeleteBusyRef.current) return
    dataPoolRowDeleteBusyRef.current = true
    setDataPoolRowDeleteBusy(true)
    setConfirmDeleteRow(null)
    setDataPoolActionNotice('')
    try {
      try {
        await api.deleteDataPoolRow(poolId, row.id)
      } catch (error: unknown) {
        if (selectedDataPoolIdRef.current === poolId) {
          setDataPoolActionError(getErrorMessage(error, 'Unable to delete data row'))
        }
        return
      }
      try {
        const refreshed = await refreshDataPoolRows(poolId)
        if (!refreshed) return
      } catch {
        if (selectedDataPoolIdRef.current === poolId) {
          setDataPoolActionError('')
          setDataPoolActionNotice('Row deleted, but the row list could not be reloaded. The delete succeeded—do not retry. Refresh the list to verify it.')
        }
        return
      }
      if (selectedDataPoolIdRef.current === poolId) {
        setDataPoolActionError('')
        setDataPoolActionNotice('Row deleted.')
      }
    } finally {
      dataPoolRowDeleteBusyRef.current = false
      setDataPoolRowDeleteBusy(false)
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
    rowsHasMore: dataPoolRowsHasMore,
    rowsNextCursor: dataPoolRowsNextCursor,
    rowsLoadBusy: dataPoolRowsLoadBusy,
    gridColumns: dataPoolGridColumns,
    gridRows: dataPoolGridRows,
    commitCell: commitDataPoolCell,
    addRows: addDataPoolRows,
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
    requestDeleteRow: (rowId: string) => setConfirmDeleteRow(dataPoolRows.find(row => row.id === rowId) || null),
    cancelDeleteRow: () => setConfirmDeleteRow(null),
    deleteRow: deleteDataPoolRow,
  }
}

export type DataPoolsController = ReturnType<typeof useDataPoolsController>
