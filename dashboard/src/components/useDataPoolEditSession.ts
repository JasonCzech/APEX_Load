import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type {
  DataPoolCommitRequest,
  DataPoolFilterQueryInput,
  DataPoolScriptImpact,
  DataPoolScriptImpactItem,
  SharedDataPoolRow,
} from '../types/dataPools'
import type { SharedAssetDataPoolScriptUse } from '../types/sharedAssets'
import { isActiveDataPoolRowStatus } from './dataPoolRowStatus'
import { gridRowMatches, orderedGridColumns, type ColumnValueFilters } from './ux/dataRowGridModel'
import type { DataGridRow } from './ux/DataRowGrid'

const MAX_UNDO_HISTORY = 100

export interface StagedAddedRow {
  id: string
  position: 'top' | 'bottom'
  data: Record<string, string>
}

export interface DataPoolEditSnapshot {
  updatedRows: Record<string, Record<string, string>>
  deletedRowIds: string[]
  addedRows: StagedAddedRow[]
  addedColumns: string[]
  removedColumns: string[]
}

const EMPTY_SNAPSHOT: DataPoolEditSnapshot = {
  updatedRows: {},
  deletedRowIds: [],
  addedRows: [],
  addedColumns: [],
  removedColumns: [],
}

function shallowRecordEquals(a: Record<string, string>, b: Record<string, string>): boolean {
  const keysA = Object.keys(a)
  const keysB = Object.keys(b)
  if (keysA.length !== keysB.length) return false
  for (const key of keysA) {
    if (!Object.prototype.hasOwnProperty.call(b, key) || a[key] !== b[key]) return false
  }
  return true
}

function cloneSnapshot(s: DataPoolEditSnapshot): DataPoolEditSnapshot {
  const updatedRows: Record<string, Record<string, string>> = {}
  for (const [id, data] of Object.entries(s.updatedRows)) {
    updatedRows[id] = { ...data }
  }
  return {
    updatedRows,
    deletedRowIds: [...s.deletedRowIds],
    addedRows: s.addedRows.map(row => ({ ...row, data: { ...row.data } })),
    addedColumns: [...s.addedColumns],
    removedColumns: [...s.removedColumns],
  }
}

export function isEditSnapshotDirty(s: DataPoolEditSnapshot): boolean {
  return (
    Object.keys(s.updatedRows).length > 0 ||
    s.deletedRowIds.length > 0 ||
    s.addedRows.length > 0 ||
    s.addedColumns.length > 0 ||
    s.removedColumns.length > 0
  )
}

export interface DataPoolEditSummary {
  editedRowCount: number
  addedRowCount: number
  deletedRowCount: number
  addedColumns: string[]
  removedColumns: string[]
  totalChanges: number
}

export interface UseDataPoolEditSessionOptions {
  poolId: string
  poolName?: string
  declaredColumns?: readonly string[]
  serverRows: readonly SharedDataPoolRow[]
  serverTotal: number
  unfilteredTotal?: number
  rowsHasMore: boolean
  hasActiveServerFilter: boolean
  searchQuery?: string
  searchColumn?: string
  columnFilters?: ColumnValueFilters
  scriptUses?: readonly SharedAssetDataPoolScriptUse[]
  canManage: boolean
  archived?: boolean
}

export function isStagedRowId(rowId: string): boolean {
  return rowId.startsWith('staged-')
}

export function useDataPoolEditSession({
  poolId,
  poolName,
  declaredColumns,
  serverRows,
  serverTotal,
  unfilteredTotal,
  rowsHasMore,
  hasActiveServerFilter,
  searchQuery = '',
  searchColumn = '',
  columnFilters,
  scriptUses,
  canManage,
  archived = false,
}: UseDataPoolEditSessionOptions) {
  const [history, setHistory] = useState<{
    past: DataPoolEditSnapshot[]
    present: DataPoolEditSnapshot
    future: DataPoolEditSnapshot[]
  }>({
    past: [],
    present: EMPTY_SNAPSHOT,
    future: [],
  })
  const stagedCounterRef = useRef(0)

  // Reset staged history whenever switching pools.
  useEffect(() => {
    setHistory({ past: [], present: EMPTY_SNAPSHOT, future: [] })
  }, [poolId])

  const commitSnapshot = useCallback((transform: (current: DataPoolEditSnapshot) => DataPoolEditSnapshot | null) => {
    setHistory(prev => {
      const next = transform(cloneSnapshot(prev.present))
      if (!next) return prev
      const past = prev.past.length >= MAX_UNDO_HISTORY
        ? [...prev.past.slice(prev.past.length - MAX_UNDO_HISTORY + 1), prev.present]
        : [...prev.past, prev.present]
      return {
        past,
        present: next,
        future: [],
      }
    })
  }, [])

  const present = history.present
  const isDirty = canManage && !archived && isEditSnapshotDirty(present)
  const canUndo = canManage && !archived && history.past.length > 0
  const canRedo = canManage && !archived && history.future.length > 0

  const undo = useCallback(() => {
    setHistory(prev => {
      if (prev.past.length === 0) return prev
      const previous = prev.past[prev.past.length - 1]
      return {
        past: prev.past.slice(0, -1),
        present: previous,
        future: [prev.present, ...prev.future].slice(0, MAX_UNDO_HISTORY),
      }
    })
  }, [])

  const redo = useCallback(() => {
    setHistory(prev => {
      if (prev.future.length === 0) return prev
      const [next, ...rest] = prev.future
      return {
        past: [...prev.past, prev.present].slice(-MAX_UNDO_HISTORY),
        present: next,
        future: rest,
      }
    })
  }, [])

  const discard = useCallback(() => {
    setHistory({ past: [], present: EMPTY_SNAPSHOT, future: [] })
  }, [])

  const serverRowMap = useMemo(() => {
    const map = new Map<string, SharedDataPoolRow>()
    for (const row of serverRows) map.set(row.id, row)
    return map
  }, [serverRows])

  const setCell = useCallback((rowId: string, column: string, value: string | null) => {
    commitSnapshot(next => {
      if (isStagedRowId(rowId)) {
        const idx = next.addedRows.findIndex(r => r.id === rowId)
        if (idx < 0) return null
        const row = next.addedRows[idx]
        const data = { ...row.data }
        if (value === null) {
          if (!Object.prototype.hasOwnProperty.call(data, column)) return null
          delete data[column]
        } else {
          if (Object.prototype.hasOwnProperty.call(data, column) && data[column] === value) return null
          data[column] = value
        }
        next.addedRows[idx] = { ...row, data }
        return next
      }

      const base = serverRowMap.get(rowId)?.data ?? {}
      const current = next.updatedRows[rowId] ?? { ...base }
      const updated = { ...current }
      if (value === null) {
        if (!Object.prototype.hasOwnProperty.call(updated, column)) return null
        delete updated[column]
      } else {
        if (Object.prototype.hasOwnProperty.call(updated, column) && updated[column] === value) return null
        updated[column] = value
      }
      if (shallowRecordEquals(updated, base)) {
        delete next.updatedRows[rowId]
      } else {
        next.updatedRows[rowId] = updated
      }
      return next
    })
  }, [commitSnapshot, serverRowMap])

  const addRows = useCallback((rows: Record<string, string>[], position: 'top' | 'bottom' = 'bottom') => {
    if (rows.length === 0) return
    commitSnapshot(next => {
      for (const raw of rows) {
        stagedCounterRef.current += 1
        const item: StagedAddedRow = {
          id: `staged-${stagedCounterRef.current}`,
          position,
          data: { ...raw },
        }
        if (position === 'top') {
          next.addedRows.unshift(item)
        } else {
          next.addedRows.push(item)
        }
      }
      return next
    })
  }, [commitSnapshot])

  const addBlankRow = useCallback(() => {
    addRows([{}], 'top')
  }, [addRows])

  const pasteCells = useCallback((
    changes: Array<{ rowId: string; column: string; value: string }>,
    added: Record<string, string>[],
  ) => {
    if (changes.length === 0 && added.length === 0) return
    commitSnapshot(next => {
      let mutated = false
      for (const change of changes) {
        if (isStagedRowId(change.rowId)) {
          const idx = next.addedRows.findIndex(r => r.id === change.rowId)
          if (idx < 0) continue
          const data = { ...next.addedRows[idx].data, [change.column]: change.value }
          next.addedRows[idx] = { ...next.addedRows[idx], data }
          mutated = true
          continue
        }
        const base = serverRowMap.get(change.rowId)?.data ?? {}
        const updated = { ...(next.updatedRows[change.rowId] ?? base), [change.column]: change.value }
        if (shallowRecordEquals(updated, base)) {
          delete next.updatedRows[change.rowId]
        } else {
          next.updatedRows[change.rowId] = updated
        }
        mutated = true
      }
      for (const raw of added) {
        stagedCounterRef.current += 1
        next.addedRows.push({
          id: `staged-${stagedCounterRef.current}`,
          position: 'bottom',
          data: { ...raw },
        })
        mutated = true
      }
      return mutated ? next : null
    })
  }, [commitSnapshot, serverRowMap])

  const deleteRows = useCallback((rowIds: string[]) => {
    if (rowIds.length === 0) return
    commitSnapshot(next => {
      let mutated = false
      const toRemove = new Set(rowIds)
      const remainingAdded = next.addedRows.filter(row => !toRemove.has(row.id))
      if (remainingAdded.length !== next.addedRows.length) {
        next.addedRows = remainingAdded
        mutated = true
      }
      const deletedSet = new Set(next.deletedRowIds)
      for (const id of rowIds) {
        if (isStagedRowId(id) || deletedSet.has(id)) continue
        deletedSet.add(id)
        delete next.updatedRows[id]
        mutated = true
      }
      if (!mutated) return null
      next.deletedRowIds = Array.from(deletedSet)
      return next
    })
  }, [commitSnapshot])

  const addColumn = useCallback((name: string) => {
    const trimmed = name.trim()
    if (!trimmed) return
    commitSnapshot(next => {
      next.removedColumns = next.removedColumns.filter(col => col !== trimmed)
      if (!next.addedColumns.includes(trimmed)) {
        next.addedColumns.push(trimmed)
      }
      return next
    })
  }, [commitSnapshot])

  const removeColumn = useCallback((name: string) => {
    const trimmed = name.trim()
    if (!trimmed) return
    commitSnapshot(next => {
      next.addedColumns = next.addedColumns.filter(col => col !== trimmed)
      if (!next.removedColumns.includes(trimmed)) {
        next.removedColumns.push(trimmed)
      }
      for (const added of next.addedRows) {
        if (Object.prototype.hasOwnProperty.call(added.data, trimmed)) {
          const copy = { ...added.data }
          delete copy[trimmed]
          added.data = copy
        }
      }
      return next
    })
  }, [commitSnapshot])

  const removedSet = useMemo(() => new Set(present.removedColumns), [present.removedColumns])
  const deletedSet = useMemo(() => new Set(present.deletedRowIds), [present.deletedRowIds])

  const baseColumns = useMemo(() => {
    const serverOrdered = orderedGridColumns(declaredColumns, serverRows.map(r => r.data || {}), true)
    return serverOrdered
  }, [declaredColumns, serverRows])

  const displayColumns = useMemo(() => {
    const cols = baseColumns.filter(col => !removedSet.has(col))
    for (const col of present.addedColumns) {
      if (!removedSet.has(col) && !cols.includes(col)) {
        cols.push(col)
      }
    }
    return cols
  }, [baseColumns, removedSet, present.addedColumns])

  const stripRemoved = useCallback((raw: Record<string, string>): Record<string, string> => {
    if (removedSet.size === 0) return raw
    const out: Record<string, string> = {}
    for (const [k, v] of Object.entries(raw)) {
      if (!removedSet.has(k)) out[k] = v
    }
    return out
  }, [removedSet])

  const effectiveSearchColumn = searchColumn && displayColumns.includes(searchColumn) ? searchColumn : ''

  const displayRows: DataGridRow[] = useMemo(() => {

    const matchesFilter = (added: StagedAddedRow) => {
      // Only pre-filter staged rows during server-side queries; local grids filter via gridView.
      if (!hasActiveServerFilter) return true
      // Blank top-added rows remain visible so clicking "+ Add blank row" gives immediate focus.
      if (added.position === 'top' && Object.keys(added.data).length === 0) return true
      return gridRowMatches({ values: added.data }, displayColumns, searchQuery, effectiveSearchColumn, columnFilters)
    }

    const matchesPersisted = (row: SharedDataPoolRow, values: Record<string, string>) => {
      if (!hasActiveServerFilter) return true
      if (!Object.prototype.hasOwnProperty.call(present.updatedRows, row.id)) return true
      return gridRowMatches({ values }, displayColumns, searchQuery, effectiveSearchColumn, columnFilters)
    }

    const toStagedGridRow = (added: StagedAddedRow): DataGridRow => ({
      id: added.id,
      values: stripRemoved(added.data),
      status: 'New',
      details: 'Pending save (unsaved new row)',
    })

    const topAdded = present.addedRows
      .filter(r => r.position === 'top' && matchesFilter(r))
      .map(toStagedGridRow)

    const persisted = serverRows
      .filter(row => !deletedSet.has(row.id))
      .flatMap((row): DataGridRow[] => {
        const edited = Boolean(present.updatedRows[row.id])
        const values = stripRemoved(present.updatedRows[row.id] ?? (row.data || {}))
        if (!matchesPersisted(row, values)) return []
        const statusParts: string[] = []
        if (row.status && row.status !== 'active') statusParts.push(row.status)
        if (edited) statusParts.push('Edited')
        return [{
          id: row.id,
          values,
          status: statusParts.join(' · ') || undefined,
          details: [row.status || 'active', `v${row.version}`, row.updated_at ? new Date(row.updated_at).toLocaleString() : '']
            .filter(Boolean)
            .join(' · '),
        }]
      })

    const bottomAdded = present.addedRows
      .filter(r => r.position === 'bottom' && matchesFilter(r))
      .map(toStagedGridRow)

    return [...topAdded, ...persisted, ...bottomAdded]
  }, [
    present.addedRows,
    present.updatedRows,
    serverRows,
    deletedSet,
    displayColumns,
    stripRemoved,
    hasActiveServerFilter,
    searchQuery,
    effectiveSearchColumn,
    columnFilters,
  ])

  const deletedLoadedCount = useMemo(
    () => serverRows.filter(row => deletedSet.has(row.id)).length,
    [serverRows, deletedSet],
  )

  const summary: DataPoolEditSummary = useMemo(() => {
    const editedRowCount = Object.keys(present.updatedRows).length
    const addedRowCount = present.addedRows.length
    const deletedRowCount = present.deletedRowIds.length
    return {
      editedRowCount,
      addedRowCount,
      deletedRowCount,
      addedColumns: present.addedColumns,
      removedColumns: present.removedColumns,
      totalChanges:
        editedRowCount +
        addedRowCount +
        deletedRowCount +
        present.addedColumns.length +
        present.removedColumns.length,
    }
  }, [present])

  const matchedAddedCount = hasActiveServerFilter
    ? present.addedRows.filter(r => gridRowMatches({ values: r.data }, displayColumns, searchQuery, effectiveSearchColumn, columnFilters)).length
    : present.addedRows.length
  const filteredOutEditedCount = hasActiveServerFilter
    ? serverRows.filter(row => {
        if (deletedSet.has(row.id)) return false
        if (!Object.prototype.hasOwnProperty.call(present.updatedRows, row.id)) return false
        const values = stripRemoved(present.updatedRows[row.id])
        return !gridRowMatches({ values }, displayColumns, searchQuery, effectiveSearchColumn, columnFilters)
      }).length
    : 0
  const effectiveTotalRows = Math.max(0, serverTotal - deletedLoadedCount - filteredOutEditedCount + matchedAddedCount)

  const clientScriptImpact: DataPoolScriptImpact = useMemo(() => {
    const links = scriptUses ?? []
    const impact: DataPoolScriptImpact = {
      linked_script_count: links.length,
      breaking: false,
      has_no_active_rows: false,
      affected_scripts: [],
    }
    if (links.length === 0) return impact

    const visibleActiveRows = displayRows.filter(row => {
      const tokens = (row.status || '')
        .split('·')
        .map(part => part.trim())
        .filter(part => part && !/^edited$/i.test(part) && !/^new$/i.test(part))
      return tokens.every(isActiveDataPoolRowStatus)
    })
    const canTrustEmptyCount = !rowsHasMore && !hasActiveServerFilter
    const unfilteredRemaining = Math.max(0, (unfilteredTotal ?? serverTotal) - present.deletedRowIds.length + present.addedRows.length)
    const hasNoActiveRows = canTrustEmptyCount
      ? visibleActiveRows.length === 0
      : hasActiveServerFilter
        ? unfilteredRemaining === 0
        : effectiveTotalRows === 0
    impact.has_no_active_rows = hasNoActiveRows

    const colSet = new Set(displayColumns)
    const filledInLoaded = new Set<string>()
    for (const row of visibleActiveRows) {
      for (const [k, v] of Object.entries(row.values)) {
        if (v !== undefined && v.trim() !== '') filledInLoaded.add(k)
      }
    }

    for (const link of links) {
      const readCols = link.read_columns ?? []
      const missingCols: string[] = []
      const emptyCols: string[] = []
      const problems: string[] = []
      if (hasNoActiveRows) {
        problems.push(`Data source "${link.dataset}" links "${poolName || poolId}", which would have no active rows left.`)
      }
      for (const col of readCols) {
        if (!colSet.has(col)) {
          missingCols.push(col)
          problems.push(`Data source "${link.dataset}" reads column "${col}", which would be removed.`)
        } else if (canTrustEmptyCount && !filledInLoaded.has(col)) {
          emptyCols.push(col)
          problems.push(`Data source "${link.dataset}" reads column "${col}", which would have no filled value in any active row.`)
        }
      }
      const breaking = !link.archived && (hasNoActiveRows || problems.length > 0)
      if (breaking) impact.breaking = true
      if (hasNoActiveRows || problems.length > 0) {
        const item: DataPoolScriptImpactItem = {
          script_id: link.id,
          script_name: link.name,
          dataset: link.dataset,
          archived: link.archived,
          read_columns: readCols,
          missing_columns: missingCols,
          empty_columns: emptyCols,
          problems,
          breaking,
        }
        impact.affected_scripts.push(item)
      }
    }
    return impact
  }, [scriptUses, displayRows, displayColumns, rowsHasMore, hasActiveServerFilter, effectiveTotalRows, serverTotal, unfilteredTotal, present.deletedRowIds.length, present.addedRows.length, poolName, poolId])

  const buildCommitRequest = useCallback((options: {
    mode: DataPoolCommitRequest['mode']
    dryRun?: boolean
    idempotencyKey?: string
    targetName?: string
    targetDescription?: string
    allowBreakingScriptImpact?: boolean
    filterQuery?: DataPoolFilterQueryInput
    ifUpdatedAt?: string
    ifRowsRevision?: string
    ifColumns?: string[]
  }): DataPoolCommitRequest => {
    const columnsChanged = present.addedColumns.length > 0 || present.removedColumns.length > 0
    const orderedAdded = [
      ...present.addedRows.filter(r => r.position === 'top').map(r => ({ ...r.data })),
      ...present.addedRows.filter(r => r.position === 'bottom').map(r => ({ ...r.data })),
    ]
    return {
      mode: options.mode,
      dry_run: options.dryRun || undefined,
      idempotency_key: options.idempotencyKey || undefined,
      if_updated_at: options.ifUpdatedAt || undefined,
      if_rows_revision: options.ifRowsRevision || undefined,
      if_columns: options.ifColumns,
      columns: columnsChanged ? displayColumns : undefined,
      has_columns: columnsChanged || undefined,
      removed_columns: present.removedColumns.length > 0 ? present.removedColumns : undefined,
      updated_rows: Object.keys(present.updatedRows).length > 0 ? present.updatedRows : undefined,
      deleted_row_ids: present.deletedRowIds.length > 0 ? present.deletedRowIds : undefined,
      added_rows: orderedAdded.length > 0 ? orderedAdded : undefined,
      filter_query: options.filterQuery,
      target_name: options.targetName?.trim() || undefined,
      target_description: options.targetDescription?.trim() || undefined,
      allow_breaking_script_impact: options.allowBreakingScriptImpact || undefined,
    }
  }, [present, displayColumns])

  // Protect staged unsaved edits from accidental pool switches or page navigation.
  const guardRef = useRef({ isDirty, discard })
  guardRef.current = { isDirty, discard }
  const navGuard = useMemo<NavigationGuard>(() => ({
    id: `data-pool-staged-edits-${poolId || 'none'}`,
    label: poolName ? `Unsaved edits to ${poolName}` : 'Unsaved data pool edits',
    canSave: false,
    description: 'You have staged changes that have not been confirmed yet (replace existing table or save as a copy). Discard them to leave.',
    isDirty: () => guardRef.current.isDirty,
    save: () => false,
    discard: () => guardRef.current.discard(),
  }), [poolId, poolName])
  useNavigationGuard(navGuard, isDirty)

  return {
    isDirty,
    canUndo,
    canRedo,
    undo,
    redo,
    discard,
    setCell,
    addRows,
    addBlankRow,
    pasteCells,
    deleteRows,
    addColumn,
    removeColumn,
    summary,
    displayColumns,
    displayRows,
    effectiveTotalRows,
    clientScriptImpact,
    buildCommitRequest,
  }
}

export type DataPoolEditSession = ReturnType<typeof useDataPoolEditSession>
