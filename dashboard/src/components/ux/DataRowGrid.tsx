import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ClipboardEvent,
  type CSSProperties,
  type KeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react'
import { useVirtualizer } from '@tanstack/react-virtual'
import { useAnchoredPopover } from './useAnchoredPopover'
import { useRoomToPaneBottom } from '../useRoomToPaneBottom'
import { isScrolledNearBottom } from './useInfiniteScrollTrigger'
import EmptyState from './EmptyState'
import {
  collectColumnFacets,
  gridView,
  hasActiveColumnFilters,
  hasActiveGridFilters,
  isTabularText,
  newColumnError,
  normalizeColumnFilters,
  parseTabularPaste,
  planCellPaste,
  splitTabularLines,
  type CellPasteChange,
  type ColumnFacet,
  type ColumnValueFilters,
  type GridSort,
} from './dataRowGridModel'
import './DataRowGrid.css'

export type { ColumnFacet, ColumnValueFilters, GridSort }

export interface DataGridLabels {
  search?: string
  filterColumn?: string
  columnName?: (column: string, columnIndex: number) => string
  cell?: (column: string, rowNumber: number) => string
}

export type DataGridCellChange = CellPasteChange<DataGridRow>

export interface DataGridPaste {
  changes: DataGridCellChange[]
  added: Record<string, string>[]
}

export interface DataGridRow {
  /** Stable key for the row. */
  id: string
  /** Cell values by column; a column the row doesn't set is absent, not empty. */
  values: Record<string, string>
  /** Shown beside the row number when the row is not in its normal state. */
  status?: string
  /** Row metadata shown when "Show row details" is on. */
  details?: ReactNode
}

interface DataRowGridProps {
  /** Accessible name of the table. */
  label: string
  columns: readonly string[]
  rows: readonly DataGridRow[]
  /** Number of the first row, for paged tables. */
  firstRowNumber?: number
  /** Heading for the details column. */
  detailsLabel?: string
  /** Disables every edit control, e.g. while a save is running. */
  disabled?: boolean
  emptyMessage?: ReactNode
  /** Empty-state content when rows is empty (takes precedence over emptyMessage). */
  noRowsMessage?: ReactNode
  /** Name empty and absent cells in words; live tables tell the two apart. */
  markEmpty?: boolean
  maxColumns?: number
  /** Enables client-side search across visible columns (not recommended for server-paged tables). */
  searchable?: boolean
  /** Enables client-side sorting by column header (not recommended for server-paged tables); blank cells sort last in both directions. */
  sortable?: boolean
  /** Virtualizes body rows when filtered/sorted row count exceeds this threshold. */
  virtualizeAbove?: number
  /** Omit the redundant unfiltered row count badge when a parent header already shows row totals. */
  hideUnfilteredRowCount?: boolean
  /** Scrolls the matching row index (0-based in `rows`) into view when `token` changes. */
  scrollRequest?: { row: number; token: number } | null
  /** Optional UI label overrides for search, filter, column headers and cells. */
  labels?: DataGridLabels
  /** Optional display labels for columns keyed by column key in `columns`. */
  columnLabels?: Readonly<Record<string, string>>
  /** Column keys to visually highlight as currently mapped or focused. */
  highlightedColumns?: readonly string[]
  /** Optional action controls rendered in each column header alongside sort/remove buttons. */
  columnActions?: (column: string, index: number) => ReactNode
  /** Column keys whose cell values should be masked like passwords. */
  maskedColumns?: readonly string[]
  /** Expands the scrollable viewport to fill available vertical space in a split pane. */
  fillPane?: boolean
  /**
   * Saves one changed cell. Resolve false (or reject) to keep the typed value
   * in the cell so it can be corrected or retried; resolve a string to say why
   * it failed, which the grid shows as the cell's description.
   */
  onCellCommit?: (row: DataGridRow, column: string, value: string) => Promise<boolean | string | void> | boolean | string | void
  /** Notified as an existing cell draft changes (`null` when cleared or matching stored value). */
  onCellDraftChange?: (row: DataGridRow, column: string, value: string | null) => void
  /** Pastes a tabular block starting at an existing cell; return false or error text to reject. */
  onPasteCells?: (paste: DataGridPaste) => Promise<boolean | string | void> | boolean | string | void
  /** Custom tabular clipboard parser for paste; defaults to TSV/line splitting. */
  parsePaste?: (text: string) => string[][]
  /** Renames a column header inline; return false or error text to revert. */
  onRenameColumn?: (column: string, name: string) => Promise<boolean | string | void> | boolean | string | void
  /** Adds rows typed into the new-row line or pasted from a spreadsheet. */
  onAddRows?: (rows: Record<string, string>[]) => Promise<boolean | void> | boolean | void
  onAddColumn?: (name: string) => Promise<boolean | void> | boolean | void
  /** Offered on columns no row sets, to take a column out of the table. */
  onRemoveColumn?: (name: string) => Promise<boolean | void> | boolean | void
  rowActions?: (row: DataGridRow, rowNumber: number) => ReactNode
  /** Incremented by positional-row callers to discard cached cell drafts after external row shifts/resets. */
  resetToken?: number
  /** Returns false when the grid is unmounting due to an external dataset replacement/shift that must not commit stale cell drafts. */
  shouldCommitOnUnmount?: () => boolean
  /** Optional cell drafts (`rowId\u0000column` -> value) preserved across a parent remount or dataset shift. */
  initialDrafts?: Record<string, string>
  /** Called when the scroll container nears the bottom or fits within its viewport. */
  onScrollNearBottom?: () => void
  /**
   * Server-driven sort: with `onSortChange` the header shows the sort control
   * and aria-sort from `sort`, a click reports the next sort (none → ascending
   * → descending → none), and the grid does not reorder rows itself.
   */
  sort?: GridSort | null
  onSortChange?: (next: GridSort | null) => void
  /** Enables interactive drag and keyboard column width resizing (default true). */
  resizableColumns?: boolean
  /** Enables per-column multi-select value filters in headers. */
  filterable?: boolean
  /** Controlled multi-select column value filters (values map column -> allowed values, "" for blank). */
  columnFilters?: ColumnValueFilters
  onColumnFiltersChange?: (next: ColumnValueFilters) => void
  /** Precomputed or server-returned column facets; computed locally when omitted. */
  columnFacets?: Readonly<Record<string, ColumnFacet>>
  /** Invoked when a column filter popover is opened. */
  onFilterOpen?: (column: string) => void
  /** Extra actions shown on the active-filters bar (e.g. Save filtered as data pool). */
  filterActions?: ReactNode
  /** Controlled search query and search column scope. */
  searchQuery?: string
  onSearchQueryChange?: (next: string) => void
  searchColumn?: string
  onSearchColumnChange?: (next: string) => void
  /** When true, rows/counts are pre-filtered and sorted by the parent/server. */
  externalFilter?: boolean
  matchedRowCount?: number
  totalRowCount?: number
  /** Clearing a cell unsets its key via onCellClear (instead of storing empty string). */
  clearCellToUnset?: boolean
  onCellClear?: (row: DataGridRow, column: string) => Promise<boolean | string | void> | boolean | string | void
  /** Toolbar action to add a blank row immediately without scrolling to the bottom. */
  onAddBlankRow?: () => Promise<boolean | void> | boolean | void
  /** Enables row checkboxes + Shift-click range selection + bulk delete. */
  selectableRows?: boolean
  onRowsDelete?: (rowIds: string[]) => Promise<boolean | void> | boolean | void
  /** Optional short badge shown in column headers (e.g. "Used"). */
  columnBadges?: Readonly<Record<string, string>>
}

const draftKey = (rowId: string, column: string) => `${rowId}\u0000${column}`
const DETAILS_RESIZE_KEY = '__details__'
const MIN_COL_WIDTH = 90
const MAX_COL_WIDTH = 720

function clampColumnWidth(width: number): number {
  return Math.max(MIN_COL_WIDTH, Math.min(MAX_COL_WIDTH, Math.round(width)))
}

function without<T>(record: Record<string, T>, key: string): Record<string, T> {
  if (!(key in record)) return record
  const next = { ...record }
  delete next[key]
  return next
}

/**
 * One table for tabular data: inline cell editing, column rename, masking,
 * client or server search/filter/sort, column resize, virtualized scrolling,
 * block paste, sticky new-row line, bulk selection, and add column.
 */
export default function DataRowGrid({
  label, columns, rows, firstRowNumber = 1, detailsLabel = 'Row details', disabled = false, emptyMessage, markEmpty = false,
  maxColumns, onCellCommit, onAddRows, onAddColumn, onRemoveColumn, rowActions,
  virtualizeAbove, hideUnfilteredRowCount = false, scrollRequest, searchable = false, sortable = false, labels,
  onPasteCells, parsePaste, onRenameColumn, maskedColumns,
  columnLabels, highlightedColumns, columnActions, onCellDraftChange, noRowsMessage, fillPane = false, resetToken, shouldCommitOnUnmount, initialDrafts, onScrollNearBottom,
  sort: controlledSort, onSortChange,
  resizableColumns = true, filterable = false, columnFilters: controlledFilters, onColumnFiltersChange,
  columnFacets, onFilterOpen, filterActions, searchQuery: controlledQuery, onSearchQueryChange,
  searchColumn: controlledSearchColumn, onSearchColumnChange, externalFilter = false,
  matchedRowCount, totalRowCount, clearCellToUnset = false, onCellClear, onAddBlankRow,
  selectableRows = false, onRowsDelete, columnBadges,
}: DataRowGridProps) {
  const tableId = useId()
  const [drafts, setDrafts] = useState<Record<string, string>>(() => (initialDrafts ? { ...initialDrafts } : {}))
  const [failed, setFailed] = useState<Record<string, true>>({})
  const [newRow, setNewRow] = useState<Record<string, string>>({})
  const [showDetails, setShowDetails] = useState(false)
  const [addingColumn, setAddingColumn] = useState(false)
  const [columnName, setColumnName] = useState('')
  const [columnError, setColumnError] = useState('')
  const [notice, setNotice] = useState('')
  // The latest failed save, kept apart from notice so a failed cell is never
  // described by other text.
  const [failure, setFailure] = useState<{ key: string; message: string } | null>(null)
  const [announcement, setAnnouncement] = useState('')
  const [busy, setBusy] = useState(false)
  const rootRef = useRef<HTMLDivElement | null>(null)
  const tableRef = useRef<HTMLTableElement | null>(null)
  const columnInputRef = useRef<HTMLInputElement | null>(null)
  // Opening the add-column form moves focus into it.
  useEffect(() => { if (addingColumn) columnInputRef.current?.focus() }, [addingColumn])
  // Saves run after awaits, so they read the latest drafts and rows from refs.
  const draftsRef = useRef(drafts)
  draftsRef.current = drafts
  const rowsRef = useRef(rows)
  rowsRef.current = rows
  const committing = useRef(new Set<string>())
  const recommit = useRef(new Set<string>())
  const busyRef = useRef(false)
  const hasDetails = rows.some(row => row.details !== undefined)
  // Computed per data change, not per keystroke; suppressed when rows are externally filtered.
  const unusedColumns = useMemo(() => {
    if (externalFilter || !onRemoveColumn) return []
    const used = new Set(rows.flatMap(row => Object.keys(row.values)))
    return columns.filter(column => !used.has(column))
  }, [columns, rows, externalFilter, onRemoveColumn])
  const scrollRef = useRef<HTMLDivElement>(null)
  useRoomToPaneBottom(scrollRef, fillPane)
  const onScrollNearBottomRef = useRef(onScrollNearBottom)
  onScrollNearBottomRef.current = onScrollNearBottom
  const hasScrollNearBottom = Boolean(onScrollNearBottom)
  useEffect(() => {
    if (!hasScrollNearBottom) return
    const el = scrollRef.current
    if (!el) return
    if (el.clientHeight > 0 && el.scrollHeight > 0 && el.scrollHeight <= el.clientHeight) {
      onScrollNearBottomRef.current?.()
    }
  }, [rows.length, columns.length, hasScrollNearBottom])
  const failedRef = useRef(failed)
  failedRef.current = failed
  const onCellCommitRef = useRef(onCellCommit)
  onCellCommitRef.current = onCellCommit
  const onCellDraftChangeRef = useRef(onCellDraftChange)
  onCellDraftChangeRef.current = onCellDraftChange
  const shouldCommitOnUnmountRef = useRef(shouldCommitOnUnmount)
  shouldCommitOnUnmountRef.current = shouldCommitOnUnmount
  const [internalQuery, setInternalQuery] = useState('')
  const [internalFilterColumn, setInternalFilterColumn] = useState('')
  const [internalColumnFilters, setInternalColumnFilters] = useState<ColumnValueFilters>({})
  const [sort, setSort] = useState<GridSort | null>(null)
  const [columnWidths, setColumnWidths] = useState<Record<string, number>>({})
  const [resizingColumn, setResizingColumn] = useState<string | null>(null)
  const [openFilterColumn, setOpenFilterColumn] = useState<string | null>(null)
  const [filterOptionSearch, setFilterOptionSearch] = useState('')
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set())
  const lastSelectedAnchorRef = useRef<string | null>(null)
  const selectAllRef = useRef<HTMLInputElement | null>(null)
  const filterPopover = useAnchoredPopover<HTMLButtonElement>({ align: 'start', portal: false })
  const {
    open: filterPopoverOpen,
    openAnchor: openFilterPopoverAnchor,
    close: closeFilterPopover,
    triggerRef: filterPopoverTriggerRef,
    containerRef: filterPopoverContainerRef,
    panelRef: filterPopoverRef,
  } = filterPopover
  const filterSearchInputRef = useRef<HTMLInputElement | null>(null)
  const filterTriggerRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const resizeStopRef = useRef<(() => void) | null>(null)

  const queryControlled = controlledQuery !== undefined && Boolean(onSearchQueryChange)
  const query = queryControlled ? controlledQuery : internalQuery
  const setQuery = (next: string) => {
    if (queryControlled) {
      onSearchQueryChange?.(next)
    } else {
      setInternalQuery(next)
    }
  }
  const searchColumnControlled = controlledSearchColumn !== undefined && Boolean(onSearchColumnChange)
  const filterColumn = searchColumnControlled ? controlledSearchColumn : internalFilterColumn
  const setFilterColumn = (next: string) => {
    if (searchColumnControlled) {
      onSearchColumnChange?.(next)
    } else {
      setInternalFilterColumn(next)
    }
  }
  const filtersControlled = controlledFilters !== undefined && Boolean(onColumnFiltersChange)
  const activeColumnFilters = useMemo(
    () => normalizeColumnFilters(filtersControlled ? controlledFilters : internalColumnFilters, columns),
    [filtersControlled, controlledFilters, internalColumnFilters, columns],
  )
  const setColumnFilters = (next: ColumnValueFilters) => {
    const normalized = normalizeColumnFilters(next)
    if (filtersControlled) {
      onColumnFiltersChange?.(normalized)
    } else {
      setInternalColumnFilters(normalized)
    }
  }
  const [headerDrafts, setHeaderDrafts] = useState<Record<string, string>>({})
  const [headerFailed, setHeaderFailed] = useState<string | null>(null)
  const headerDraftsRef = useRef(headerDrafts)
  headerDraftsRef.current = headerDrafts
  const headerCommittingRef = useRef(new Set<string>())
  const headerCancelRef = useRef<string | null>(null)
  const lastScrollTokenRef = useRef<number | null>(null)
  const lastResetTokenRef = useRef(resetToken)
  const prevRowsRef = useRef(rows)
  const unmountedRef = useRef(false)
  const unmountShouldCommitRef = useRef(true)
  useEffect(() => {
    if (resetToken === undefined || lastResetTokenRef.current === resetToken) return
    lastResetTokenRef.current = resetToken
    draftsRef.current = {}
    failedRef.current = {}
    headerDraftsRef.current = {}
    headerCancelRef.current = null
    recommit.current.clear()
    setDrafts({})
    setFailed({})
    setHeaderDrafts({})
    setHeaderFailed(null)
    setNewRow({})
    setNotice('')
    setFailure(null)
  }, [resetToken])
  useEffect(() => {
    const prevRows = prevRowsRef.current
    prevRowsRef.current = rows
    const keys = Object.keys(draftsRef.current)
    if (keys.length === 0) return
    let draftsChanged = false
    let failedChanged = false
    const clearedKeys = new Set<string>()
    const prunedCells: Array<{ row: DataGridRow; column: string }> = []
    const nextDrafts = { ...draftsRef.current }
    const nextFailed = { ...failedRef.current }
    for (const key of keys) {
      if (committing.current.has(key)) continue
      const sep = key.indexOf('\u0000')
      if (sep < 0) continue
      const rowId = key.slice(0, sep)
      const column = key.slice(sep + 1)
      const row = rows.find(candidate => candidate.id === rowId)
      const prevRow = prevRows.find(candidate => candidate.id === rowId)
      const columnRemoved = !columns.includes(column)
      const isPresent = Boolean(row && Object.prototype.hasOwnProperty.call(row.values, column))
      const wasPresent = Boolean(prevRow && Object.prototype.hasOwnProperty.call(prevRow.values, column))
      const cellRemovedFromRow = !row || (wasPresent && !isPresent)
      const matchesStored = Boolean(row && isPresent && row.values[column] === nextDrafts[key])
      if (columnRemoved || cellRemovedFromRow || matchesStored) {
        delete nextDrafts[key]
        draftsChanged = true
        clearedKeys.add(key)
        prunedCells.push({ row: row ?? { id: rowId, values: {} }, column })
        if (nextFailed[key]) {
          delete nextFailed[key]
          failedChanged = true
        }
      }
    }
    if (draftsChanged) {
      draftsRef.current = nextDrafts
      setDrafts(nextDrafts)
    }
    if (failedChanged) {
      failedRef.current = nextFailed
      setFailed(nextFailed)
    }
    if (clearedKeys.size > 0) {
      setFailure(current => (current && clearedKeys.has(current.key) ? null : current))
    }
    for (const item of prunedCells) {
      onCellDraftChangeRef.current?.(item.row, item.column, null)
    }
  }, [columns, rows])

  const rawColumnName = (column: string) =>
    columnLabels && Object.prototype.hasOwnProperty.call(columnLabels, column) ? columnLabels[column] : column
  const columnLabel = (column: string, colIndex?: number) => {
    const raw = rawColumnName(column)
    if (raw.trim()) return raw
    const resolvedIndex = colIndex ?? columns.indexOf(column)
    return `Column ${resolvedIndex >= 0 ? resolvedIndex + 1 : 1}`
  }

  const effectiveColumn = columns.includes(filterColumn) ? filterColumn : ''
  const sortControlled = Boolean(onSortChange) && (!sortable || externalFilter)
  const activeControlledSort = controlledSort && columns.includes(controlledSort.column) ? controlledSort : null
  const activeSort = onSortChange ? activeControlledSort : (sort && columns.includes(sort.column) ? sort : null)
  // A server-controlled sort does not reorder rows on the client.
  const effectiveSort = !sortControlled && sortable ? activeSort : null
  const headerSort = sortControlled ? activeControlledSort : effectiveSort
  const showSortControls = sortable || sortControlled
  const view = useMemo(
    () => externalFilter
      ? rows.map((row, index) => ({ row, index }))
      : gridView(rows, columns, searchable ? query : '', effectiveColumn, effectiveSort, filterable ? activeColumnFilters : undefined),
    [externalFilter, rows, columns, searchable, query, effectiveColumn, effectiveSort, filterable, activeColumnFilters],
  )
  const localFacets = useMemo(
    () => (filterable && !columnFacets
      ? collectColumnFacets(rows, columns, searchable ? query : '', effectiveColumn, activeColumnFilters)
      : null),
    [filterable, columnFacets, rows, columns, searchable, query, effectiveColumn, activeColumnFilters],
  )
  const resolvedFacets = columnFacets ?? localFacets ?? {}
  const hasFilters = hasActiveGridFilters(searchable ? query : '', filterable ? activeColumnFilters : undefined)
  const viewRef = useRef(view)
  viewRef.current = view
  const columnsRef = useRef(columns)
  columnsRef.current = columns
  const maskedSet = useMemo(() => new Set(maskedColumns ?? []), [maskedColumns])
  const highlightedSet = useMemo(() => new Set(highlightedColumns ?? []), [highlightedColumns])

  // Prune row selections that disappeared from the visible view (so hidden rows aren't bulk-deleted).
  useEffect(() => {
    if (!selectableRows) return
    setSelectedIds(current => {
      if (current.size === 0) return current
      const existing = new Set(view.map(entry => entry.row.id))
      let changed = false
      const next = new Set<string>()
      for (const id of current) {
        if (existing.has(id)) next.add(id)
        else changed = true
      }
      return changed ? next : current
    })
  }, [view, selectableRows])

  useEffect(() => {
    return () => {
      resizeStopRef.current?.()
    }
  }, [])

  const filterWasOpenRef = useRef(false)
  useEffect(() => {
    if (filterPopoverOpen) {
      filterWasOpenRef.current = true
    } else if (filterWasOpenRef.current) {
      filterWasOpenRef.current = false
      if (openFilterColumn !== null) {
        setOpenFilterColumn(null)
      }
    }
  }, [filterPopoverOpen, openFilterColumn])

  const activeFiltersBarRef = useRef<HTMLDivElement | null>(null)
  const activeFilterLayoutSignature = useMemo(() => {
    if (!hasFilters) return ''
    return JSON.stringify([query.trim(), activeColumnFilters])
  }, [hasFilters, activeColumnFilters, query])

  useLayoutEffect(() => {
    if (!openFilterColumn) return
    if (!columns.includes(openFilterColumn)) {
      closeFilterPopover(false)
      setOpenFilterColumn(null)
      return
    }
    const trigger = filterTriggerRefs.current[openFilterColumn]
    filterPopoverTriggerRef.current = trigger
    filterPopoverContainerRef.current = trigger
    openFilterPopoverAnchor()
  }, [openFilterColumn, columns, hasFilters, activeFilterLayoutSignature, openFilterPopoverAnchor, closeFilterPopover, filterPopoverContainerRef, filterPopoverTriggerRef])

  useEffect(() => {
    if (!openFilterColumn || !hasFilters || typeof ResizeObserver === 'undefined') return
    const bar = activeFiltersBarRef.current
    if (!bar) return
    const observer = new ResizeObserver(() => {
      openFilterPopoverAnchor()
    })
    observer.observe(bar)
    return () => observer.disconnect()
  }, [openFilterColumn, hasFilters, openFilterPopoverAnchor])

  useEffect(() => {
    if (!openFilterColumn) return
    filterSearchInputRef.current?.focus({ preventScroll: true })
  }, [openFilterColumn])

  useEffect(() => {
    if (!openFilterColumn || !columns.includes(openFilterColumn)) return
    const handleOutsideClick = (event: MouseEvent) => {
      const target = event.target as Node | null
      if (!target) return
      if (filterPopoverRef.current?.contains(target)) return
      if (Object.values(filterTriggerRefs.current).some(node => node?.contains(target))) return
      closeFilterPopover(false)
      setOpenFilterColumn(null)
    }
    document.addEventListener('click', handleOutsideClick)
    return () => {
      document.removeEventListener('click', handleOutsideClick)
    }
  }, [openFilterColumn, columns, closeFilterPopover, filterPopoverRef])

  // A failure is shown only while its row is still in the table.
  const shownFailure = failure && rows.some(row => failure.key.startsWith(`${row.id}\u0000`)) ? failure : null
  const editable = Boolean(onCellCommit || onCellClear)
  const canAddRows = Boolean(onAddRows) && columns.length > 0
  const showActions = Boolean(rowActions) || canAddRows
  const visibleDetails = hasDetails && showDetails
  const canSelectRows = selectableRows && rows.length > 0
  const visibleRowIds = useMemo(() => view.map(entry => entry.row.id), [view])
  const selectedVisibleCount = useMemo(
    () => (canSelectRows ? visibleRowIds.filter(id => selectedIds.has(id)).length : 0),
    [canSelectRows, visibleRowIds, selectedIds],
  )
  const allVisibleSelected = visibleRowIds.length > 0 && selectedVisibleCount === visibleRowIds.length
  const someVisibleSelected = selectedVisibleCount > 0 && !allVisibleSelected
  useEffect(() => {
    if (selectAllRef.current) {
      selectAllRef.current.indeterminate = someVisibleSelected
    }
  }, [someVisibleSelected])
  const virtualized = virtualizeAbove !== undefined && view.length > virtualizeAbove
  const rowVirtualizer = useVirtualizer({
    count: view.length,
    enabled: virtualized,
    useFlushSync: false,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 34,
    overscan: 12,
  })
  const virtualItems = virtualized ? rowVirtualizer.getVirtualItems() : []
  const topSpacer = virtualItems[0]?.start ?? 0
  const bottomSpacer = virtualItems.length > 0
    ? Math.max(0, rowVirtualizer.getTotalSize() - virtualItems[virtualItems.length - 1].end)
    : 0
  const renderedEntries = virtualized
    ? virtualItems.flatMap(item => {
        const entry = view[item.index]
        return entry ? [{ position: item.index, entry }] : []
      })
    : view.map((entry, position) => ({ position, entry }))
  const renderedEntriesRef = useRef(renderedEntries)
  renderedEntriesRef.current = renderedEntries
  const trackScrollOut = virtualized || Boolean(searchable)
  const mountedIdsKey = trackScrollOut ? renderedEntries.map(({ entry }) => entry.row.id).join('\u0001') : ''
  // Inputs stay enabled while rows are added, so focus stays where it is;
  // only the buttons wait for the request.
  const locked = disabled || busy
  const failureId = `${tableId}-cell-failure`
  const stageCell = (key: string, value: string, row?: DataGridRow, column?: string) => {
    const next = { ...draftsRef.current, [key]: value }
    draftsRef.current = next
    setDrafts(current => ({ ...current, [key]: value }))
    if (failedRef.current[key]) {
      const nextFailed = without(failedRef.current, key)
      failedRef.current = nextFailed
      setFailed(nextFailed)
      setFailure(current => (current?.key === key ? null : current))
    }
    if (row && column !== undefined) {
      const hasStored = Object.prototype.hasOwnProperty.call(row.values, column)
      onCellDraftChangeRef.current?.(row, column, hasStored && value === row.values[column] ? null : value)
    }
  }

  // A live region only speaks when its text changes, so a repeat of the same
  // message alternates a trailing no-break space.
  const announce = (text: string) => setAnnouncement(current => current === text ? `${text}\u00a0` : text)

  const focusCell = (rowIndex: number, columnIndex: number) => {
    const selector = `[data-grid-cell="${rowIndex}:${columnIndex}"]`
    const cell = tableRef.current?.querySelector<HTMLInputElement>(selector)
    if (cell) {
      cell.focus()
      cell.select()
      return
    }
    if (virtualized && rowIndex >= 0 && rowIndex < view.length) {
      rowVirtualizer.scrollToIndex(rowIndex, { align: 'auto' })
      requestAnimationFrame(() => {
        const mounted = tableRef.current?.querySelector<HTMLInputElement>(selector)
        if (mounted) {
          mounted.focus()
          mounted.select()
        }
      })
    }
  }

  // force skips the unchanged check: right after a save the parent may not
  // have re-rendered the saved value yet, so the rows here can be stale.
  const commitCell = async (rowId: string, column: string, force = false) => {
    const key = draftKey(rowId, column)
    if (!onCellCommit) return
    // A newer edit of a cell that is still saving goes out once that save ends.
    if (committing.current.has(key)) { recommit.current.add(key); return }
    const row = rowsRef.current.find(candidate => candidate.id === rowId)
    if (!row || !(key in draftsRef.current)) return
    const value = draftsRef.current[key]
    const labelText = columnLabel(column)
    const shouldClear = clearCellToUnset && value === '' && Boolean(onCellClear)
    const unchanged = !shouldClear && Object.prototype.hasOwnProperty.call(row.values, column) && row.values[column] === value
    if (unchanged && !force) {
      const nextDrafts = without(draftsRef.current, key)
      const nextFailed = without(failedRef.current, key)
      draftsRef.current = nextDrafts
      failedRef.current = nextFailed
      setDrafts(nextDrafts)
      setFailed(nextFailed)
      setFailure(current => current?.key === key ? null : current)
      onCellDraftChangeRef.current?.(row, column, null)
      return
    }
    const rowNumber = firstRowNumber + rowsRef.current.indexOf(row)
    committing.current.add(key)
    let outcome: boolean | string | void = false
    try {
      outcome = shouldClear ? await onCellClear!(row, column) : await onCellCommit!(row, column, value)
    } catch {
      outcome = false
    } finally {
      committing.current.delete(key)
    }
    if (unmountedRef.current) {
      const hasNewerDraft = key in draftsRef.current && draftsRef.current[key] !== value
      recommit.current.delete(key)
      if (hasNewerDraft && !failedRef.current[key] && unmountShouldCommitRef.current && onCellCommitRef.current) {
        const latestRow = rowsRef.current.find(candidate => candidate.id === rowId) ?? row
        let settledSync = false
        let syncResult: unknown
        try {
          syncResult = onCellCommitRef.current(latestRow, column, draftsRef.current[key])
          settledSync = !(syncResult && typeof (syncResult as PromiseLike<unknown>).then === 'function')
        } catch {
          settledSync = true
        }
        if (!settledSync) {
          void Promise.resolve(syncResult)
            .catch(() => {})
            .finally(() => {
              onCellDraftChangeRef.current?.(row, column, null)
            })
          return
        }
      }
      onCellDraftChangeRef.current?.(row, column, null)
      return
    }
    if (outcome !== false && typeof outcome !== 'string') {
      if (draftsRef.current[key] === value) {
        draftsRef.current = without(draftsRef.current, key)
      }
      failedRef.current = without(failedRef.current, key)
      setDrafts(current => current[key] === value ? without(current, key) : current)
      setFailed(current => without(current, key))
      setFailure(current => current?.key === key ? null : current)
      if (!Object.prototype.hasOwnProperty.call(draftsRef.current, key)) onCellDraftChangeRef.current?.(row, column, null)
      announce(`Saved ${labelText} in row ${rowNumber}.`)
    } else if (key in draftsRef.current) {
      failedRef.current = { ...failedRef.current, [key]: true }
      setFailed(current => ({ ...current, [key]: true }))
      setFailure({ key, message: `${labelText} in row ${rowNumber} was not saved. ${typeof outcome === 'string' ? `${outcome} ` : ''}Press Enter in the cell to try again, or Escape to undo the change.` })
    }
    // Only an edit made while this save ran goes out again; the blur that
    // follows Enter lands here too and must not repeat the same value.
    if (recommit.current.delete(key) && key in draftsRef.current && draftsRef.current[key] !== value) void commitCell(rowId, column, true)
  }

  const commitCellRef = useRef(commitCell)
  commitCellRef.current = commitCell

  useEffect(() => {
    if (!trackScrollOut) return
    const mounted = new Set(renderedEntriesRef.current.map(({ entry }) => entry.row.id))
    for (const key of Object.keys(draftsRef.current)) {
      if (failedRef.current[key]) continue
      const sep = key.indexOf('\u0000')
      if (sep < 0) continue
      const rowId = key.slice(0, sep)
      const column = key.slice(sep + 1)
      if (!mounted.has(rowId)) {
        void commitCellRef.current(rowId, column)
      }
    }
  }, [mountedIdsKey, trackScrollOut])

  useEffect(() => {
    if (!scrollRequest || rows.length === 0) return
    if (lastScrollTokenRef.current === scrollRequest.token) return
    lastScrollTokenRef.current = scrollRequest.token
    const requested = Math.trunc(scrollRequest.row) || 0
    const clamped = Math.max(0, Math.min(rows.length - 1, requested))
    const position = viewRef.current.findIndex(entry => entry.index === clamped)
    if (position < 0) {
      const hiddenNotice = `Row ${firstRowNumber + clamped} is hidden by the current search.`
      setAnnouncement(current => (current === hiddenNotice ? `${hiddenNotice}\u00a0` : hiddenNotice))
      return
    }
    if (virtualized) {
      rowVirtualizer.scrollToIndex(position, { align: 'start' })
    } else {
      tableRef.current?.querySelector(`[data-grid-row="${position}"]`)?.scrollIntoView?.({ block: 'nearest' })
    }
  }, [firstRowNumber, rows.length, scrollRequest, virtualized, rowVirtualizer])

  useEffect(() => {
    const rootNode = rootRef.current
    const wasConnectedAtMount = Boolean(rootNode?.isConnected)
    const committingCells = committing.current
    unmountedRef.current = false
    if (onCellDraftChangeRef.current) {
      for (const key of Object.keys(draftsRef.current)) {
        const sep = key.indexOf('\u0000')
        if (sep < 0) continue
        const rowId = key.slice(0, sep)
        const column = key.slice(sep + 1)
        const row = rowsRef.current.find(candidate => candidate.id === rowId) ?? { id: rowId, values: {} }
        const hasStored = Object.prototype.hasOwnProperty.call(row.values, column)
        const seededValue = draftsRef.current[key]
        if (!hasStored || row.values[column] !== seededValue) {
          onCellDraftChangeRef.current(row, column, seededValue)
        }
      }
    }
    return () => {
      // React StrictMode double-invokes passive effect cleanup while the DOM node remains connected.
      if (wasConnectedAtMount && rootNode?.isConnected) return
      unmountedRef.current = true
      if (!onCellDraftChangeRef.current) return
      const canCommit = !shouldCommitOnUnmountRef.current || shouldCommitOnUnmountRef.current()
      unmountShouldCommitRef.current = canCommit
      for (const key of Object.keys(draftsRef.current)) {
        if (committingCells.has(key)) continue
        const sep = key.indexOf('\u0000')
        if (sep < 0) continue
        const rowId = key.slice(0, sep)
        const column = key.slice(sep + 1)
        const row = rowsRef.current.find(candidate => candidate.id === rowId)
        const targetRow = row ?? { id: rowId, values: {} }
        if (!failedRef.current[key] && canCommit && row && onCellCommitRef.current) {
          const hasStored = Object.prototype.hasOwnProperty.call(row.values, column)
          const nextValue = draftsRef.current[key]
          if (!hasStored || row.values[column] !== nextValue) {
            let settledSync = false
            let syncResult: unknown
            try {
              syncResult = onCellCommitRef.current(row, column, nextValue)
              settledSync = !(syncResult && typeof (syncResult as PromiseLike<unknown>).then === 'function')
            } catch {
              settledSync = true
            }
            if (!settledSync) {
              void Promise.resolve(syncResult)
                .catch(() => {})
                .finally(() => {
                  onCellDraftChangeRef.current?.(targetRow, column, null)
                })
              continue
            }
          }
        }
        onCellDraftChangeRef.current(targetRow, column, null)
      }
    }
  }, [])

  const cycleSort = (column: string) => {
    if (onSortChange) {
      const current = headerSort
      onSortChange(!current || current.column !== column
        ? { column, direction: 'asc' }
        : current.direction === 'asc' ? { column, direction: 'desc' } : null)
      return
    }
    setSort(current => {
      if (!current || current.column !== column) return { column, direction: 'asc' }
      if (current.direction === 'asc') return { column, direction: 'desc' }
      return null
    })
  }

  const commitHeader = async (column: string) => {
    if (headerCancelRef.current === column) {
      headerCancelRef.current = null
      const next = without(headerDraftsRef.current, column)
      headerDraftsRef.current = next
      setHeaderDrafts(next)
      setHeaderFailed(current => (current === column ? null : current))
      setNotice('')
      return
    }
    if (!onRenameColumn || !(column in headerDraftsRef.current) || headerCommittingRef.current.has(column)) return
    const rawDraft = headerDraftsRef.current[column]
    const nextValue = rawDraft.trim()
    const currentRaw = rawColumnName(column).trim()
    if (nextValue === currentRaw) {
      const next = without(headerDraftsRef.current, column)
      headerDraftsRef.current = next
      setHeaderDrafts(next)
      setHeaderFailed(current => (current === column ? null : current))
      setNotice('')
      return
    }
    headerCommittingRef.current.add(column)
    let outcome: boolean | string | void = true
    try {
      outcome = await onRenameColumn(column, nextValue)
    } catch (err) {
      outcome = err instanceof Error && err.message ? err.message : false
    } finally {
      headerCommittingRef.current.delete(column)
    }
    if (unmountedRef.current) return
    if (outcome !== false && typeof outcome !== 'string') {
      if (headerDraftsRef.current[column] === rawDraft) {
        const cleared = without(headerDraftsRef.current, column)
        headerDraftsRef.current = cleared
        setHeaderDrafts(cleared)
      }
      setHeaderFailed(current => (current === column ? null : current))
      setNotice('')
      return
    }
    if (headerDraftsRef.current[column] === rawDraft) {
      setHeaderFailed(column)
      setNotice(`The column was not renamed.${typeof outcome === 'string' && outcome ? ` ${outcome}` : ''}`)
    }
  }

  const addRows = async (added: Record<string, string>[]): Promise<boolean> => {
    if (!onAddRows || added.length === 0 || busyRef.current) return false
    busyRef.current = true
    setBusy(true)
    try {
      return (await onAddRows(added)) !== false
    } catch {
      return false
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  const submitNewRow = async (refocus: boolean) => {
    // The draft contains only touched columns. An explicitly cleared cell is
    // present with an empty string; untouched columns remain absent.
    const values = { ...newRow }
    if (Object.keys(values).length === 0) {
      setNotice('Type at least one value before adding the row.')
      return
    }
    if (busyRef.current) {
      setNotice('The previous row is still being added. Press Enter again once it is saved.')
      return
    }
    setNotice('')
    if (await addRows([values])) {
      // Keep anything typed for the next row while this one was being added.
      setNewRow(current => Object.fromEntries(Object.entries(current).filter(([column, value]) => value !== values[column])))
      if (refocus) focusCell(viewRef.current.length, 0)
    }
  }

  const submitColumn = async () => {
    const problem = newColumnError(columnName, columns, maxColumns)
    if (problem) { setColumnError(problem); return }
    if (!onAddColumn || busyRef.current) return
    busyRef.current = true
    setBusy(true)
    try {
      if ((await onAddColumn(columnName.trim())) !== false) {
        setAddingColumn(false)
        setColumnName('')
        setColumnError('')
      }
    } catch {
      // The caller reports why the column was not added.
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  const clearCellValue = async (row: DataGridRow, column: string) => {
    const key = draftKey(row.id, column)
    recommit.current.delete(key)
    const nextDrafts = without(draftsRef.current, key)
    const nextFailed = without(failedRef.current, key)
    draftsRef.current = nextDrafts
    failedRef.current = nextFailed
    setDrafts(nextDrafts)
    setFailed(nextFailed)
    setFailure(current => (current?.key === key ? null : current))
    onCellDraftChangeRef.current?.(row, column, null)
    const handler = onCellClear ?? (onCellCommit ? (r: DataGridRow, col: string) => onCellCommit(r, col, '') : undefined)
    if (!handler) return
    committing.current.add(key)
    try {
      const outcome = await handler(row, column)
      if (outcome === false || typeof outcome === 'string') {
        const msg = typeof outcome === 'string' && outcome ? outcome : `Could not clear ${columnLabel(column)}.`
        failedRef.current = { ...failedRef.current, [key]: true }
        setFailed(current => ({ ...current, [key]: true }))
        setFailure({ key, message: msg })
      } else {
        announce(`Cleared ${columnLabel(column)} in row ${firstRowNumber + rowsRef.current.indexOf(row)}.`)
      }
    } finally {
      committing.current.delete(key)
    }
  }

  const startResize = (key: string, event: ReactPointerEvent<HTMLButtonElement>) => {
    event.preventDefault()
    event.stopPropagation()
    resizeStopRef.current?.()
    const th = event.currentTarget.closest('th')
    const measured = th?.getBoundingClientRect().width ?? 0
    const startWidth = columnWidths[key] ?? (measured > 0 ? measured : (key === DETAILS_RESIZE_KEY ? 280 : 180))
    const startX = event.clientX
    setResizingColumn(key)
    const handleMove = (moveEvent: PointerEvent) => {
      const nextWidth = clampColumnWidth(startWidth + (moveEvent.clientX - startX))
      setColumnWidths(current => (current[key] === nextWidth ? current : { ...current, [key]: nextWidth }))
    }
    const stop = () => {
      window.removeEventListener('pointermove', handleMove)
      window.removeEventListener('pointerup', stop)
      window.removeEventListener('pointercancel', stop)
      setResizingColumn(null)
      resizeStopRef.current = null
    }
    resizeStopRef.current = stop
    window.addEventListener('pointermove', handleMove)
    window.addEventListener('pointerup', stop)
    window.addEventListener('pointercancel', stop)
  }

  const onResizeKeyDown = (key: string, event: KeyboardEvent<HTMLButtonElement>) => {
    if (event.key === 'Home') {
      event.preventDefault()
      setColumnWidths(current => without(current, key))
      return
    }
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
    event.preventDefault()
    const step = event.shiftKey ? 48 : 16
    const delta = event.key === 'ArrowRight' ? step : -step
    const rectWidth = event.currentTarget.closest('th')?.getBoundingClientRect().width ?? 0
    const currentWidth = columnWidths[key]
      ?? (rectWidth > 0 ? rectWidth : (key === DETAILS_RESIZE_KEY ? 280 : 180))
    const nextWidth = clampColumnWidth(currentWidth + delta)
    setColumnWidths(current => ({ ...current, [key]: nextWidth }))
  }

  const autoFitOrResetColumn = (key: string, labelText: string) => {
    if (key in columnWidths) {
      setColumnWidths(current => without(current, key))
      return
    }
    let maxChars = labelText.length
    if (key !== DETAILS_RESIZE_KEY) {
      for (const entry of viewRef.current) {
        const len = (entry.row.values[key] ?? '').length
        if (len > maxChars) maxChars = len
      }
    } else {
      maxChars = Math.max(maxChars, 36)
    }
    setColumnWidths(current => ({ ...current, [key]: clampColumnWidth(Math.max(180, maxChars * 8 + 48)) }))
  }

  const widthStyleFor = (key: string): CSSProperties | undefined => {
    const width = columnWidths[key]
    return width ? { width: `${width}px`, minWidth: `${width}px`, maxWidth: 'none' } : undefined
  }

  const toggleRowSelection = (rowId: string, event: ReactMouseEvent<HTMLInputElement>) => {
    const isShift = event.shiftKey
    const anchorId = lastSelectedAnchorRef.current
    setSelectedIds(current => {
      const next = new Set(current)
      if (isShift && anchorId && visibleRowIds.includes(anchorId) && visibleRowIds.includes(rowId)) {
        const start = visibleRowIds.indexOf(anchorId)
        const end = visibleRowIds.indexOf(rowId)
        const lo = Math.min(start, end)
        const hi = Math.max(start, end)
        const shouldSelect = !current.has(rowId)
        for (let i = lo; i <= hi; i += 1) {
          if (shouldSelect) next.add(visibleRowIds[i])
          else next.delete(visibleRowIds[i])
        }
      } else if (next.has(rowId)) {
        next.delete(rowId)
      } else {
        next.add(rowId)
      }
      return next
    })
    lastSelectedAnchorRef.current = rowId
  }

  const toggleAllVisibleSelection = () => {
    setSelectedIds(current => {
      const next = new Set(current)
      if (allVisibleSelected) {
        for (const id of visibleRowIds) next.delete(id)
      } else {
        for (const id of visibleRowIds) next.add(id)
      }
      return next
    })
  }

  const deleteSelectedRows = async () => {
    if (!onRowsDelete || selectedIds.size === 0 || busyRef.current) return
    const ids = Array.from(selectedIds)
    busyRef.current = true
    setBusy(true)
    try {
      const result = await onRowsDelete(ids)
      if (result !== false) {
        setSelectedIds(new Set())
        lastSelectedAnchorRef.current = null
        announce(`Deleted ${ids.length} selected ${ids.length === 1 ? 'row' : 'rows'}.`)
      }
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  const handleAddBlankRow = async () => {
    if (!onAddBlankRow || busyRef.current) return
    busyRef.current = true
    setBusy(true)
    try {
      const result = await onAddBlankRow()
      if (result !== false) {
        announce('Added blank row.')
      }
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  const clearAllFilters = () => {
    setQuery('')
    setColumnFilters({})
    filterPopover.close(false)
    setOpenFilterColumn(null)
  }

  const toggleColumnFilterValue = (column: string, value: string) => {
    const current = activeColumnFilters[column] ?? []
    const nextValues = current.includes(value)
      ? current.filter(v => v !== value)
      : [...current, value]
    const next = { ...activeColumnFilters }
    if (nextValues.length === 0) delete next[column]
    else next[column] = nextValues
    setColumnFilters(next)
  }

  const selectAllColumnFilterValues = (column: string, values: readonly string[]) => {
    const next = { ...activeColumnFilters }
    if (values.length === 0) delete next[column]
    else next[column] = Array.from(new Set(values))
    setColumnFilters(next)
  }

  const clearColumnFilter = (column: string) => {
    setColumnFilters(without(activeColumnFilters, column))
  }

  const removeColumn = async (name: string) => {
    if (!onRemoveColumn || busyRef.current) return
    busyRef.current = true
    setBusy(true)
    try {
      await onRemoveColumn(name)
    } catch {
      // The caller reports why the column was not removed.
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  const onNewRowPaste = (event: ClipboardEvent<HTMLInputElement>, columnIndex: number) => {
    const text = event.clipboardData.getData('text/plain')
    if (!isTabularText(text)) return
    event.preventDefault()
    if (busyRef.current) {
      setNotice('Nothing was pasted: rows are still being added. Paste again once they are saved.')
      return
    }
    const parsed = parseTabularPaste(text, columns, columnIndex)
    // Nothing is added when values would be lost, so pasting again after
    // adding the columns can't duplicate rows. The caller reports success.
    if (parsed.unknownColumns.length > 0) {
      setNotice(`Nothing was pasted: the pasted header names columns this table doesn't have (${parsed.unknownColumns.join(', ')}). Add them, then paste again.`)
      return
    }
    if (parsed.droppedValues > 0) {
      setNotice(`Nothing was pasted: ${parsed.droppedValues} value(s) fall past the last column. Add those columns, then paste again.`)
      return
    }
    if (parsed.rows.length === 0) return
    setNotice('')
    void addRows(parsed.rows)
  }

  // A block pasted into an existing cell would land as one tab-joined value.
  const onCellPaste = async (event: ClipboardEvent<HTMLInputElement>, position: number, columnIndex: number) => {
    const text = event.clipboardData.getData('text/plain')
    if (!isTabularText(text)) return
    event.preventDefault()
    if (!onPasteCells) {
      setNotice(canAddRows
        ? 'Several cells can\'t be pasted into one cell. To add rows, paste them into the last line; to change existing cells, edit them one at a time.'
        : 'Several cells can\'t be pasted into one cell; edit them one at a time.')
      return
    }
    if (disabled) {
      setNotice('Cells cannot be pasted while editing is disabled.')
      return
    }
    if ((searchable && query.trim() !== '') || (filterable && hasActiveColumnFilters(activeColumnFilters)) || headerSort !== null) {
      setNotice('Clear the search, column filters, and column sort before pasting a block of cells.')
      return
    }
    if (busyRef.current) {
      setNotice('Wait for the current change to finish before pasting.')
      return
    }
    const parsedLines = (parsePaste ?? splitTabularLines)(text)
    const plan = planCellPaste(parsedLines, columns, view.map(entry => entry.row), position, columnIndex)
    if (plan.overflow > 0) {
      setNotice(`Nothing was pasted: ${plan.overflow} value(s) fall past the last column.`)
      return
    }
    if (plan.changes.length === 0 && plan.added.length === 0) return

    busyRef.current = true
    setBusy(true)
    setNotice('')
    try {
      const outcome = await onPasteCells({ changes: plan.changes, added: plan.added })
      if (outcome === false || typeof outcome === 'string') {
        setNotice(typeof outcome === 'string' && outcome ? outcome : 'Could not paste those cells.')
        return
      }
      const nextDrafts = { ...draftsRef.current }
      const nextFailed = { ...failedRef.current }
      const pastedKeys = new Set<string>()
      for (const change of plan.changes) {
        const key = draftKey(change.row.id, change.column)
        delete nextDrafts[key]
        delete nextFailed[key]
        pastedKeys.add(key)
        onCellDraftChangeRef.current?.(change.row, change.column, null)
      }
      draftsRef.current = nextDrafts
      failedRef.current = nextFailed
      setDrafts(nextDrafts)
      setFailed(nextFailed)
      if (pastedKeys.size > 0) {
        setFailure(current => (current && pastedKeys.has(current.key) ? null : current))
      }
      const pastedCells = plan.changes.length + plan.added.reduce((sum, addedRow) => sum + Object.keys(addedRow).length, 0)
      announce(`Pasted ${pastedCells} ${pastedCells === 1 ? 'cell' : 'cells'}.`)
    } catch (err) {
      setNotice(err instanceof Error && err.message ? err.message : 'Could not paste those cells.')
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  const onCellKeyDown = (event: KeyboardEvent<HTMLInputElement>, rowIndex: number, columnIndex: number, row?: DataGridRow) => {
    if (event.key === 'Escape' && row) {
      const column = columns[columnIndex]
      const key = draftKey(row.id, column)
      recommit.current.delete(key)
      const nextDrafts = without(draftsRef.current, key)
      const nextFailed = without(failedRef.current, key)
      draftsRef.current = nextDrafts
      failedRef.current = nextFailed
      setDrafts(nextDrafts)
      setFailed(nextFailed)
      setFailure(current => current?.key === key ? null : current)
      onCellDraftChangeRef.current?.(row, column, null)
      return
    }
    if (event.key === 'Enter' && !row) {
      event.preventDefault()
      void submitNewRow(false)
      return
    }
    const nextRow = event.key === 'Enter' || event.key === 'ArrowDown' ? rowIndex + 1 : event.key === 'ArrowUp' ? rowIndex - 1 : -2
    if (nextRow === -2) return
    event.preventDefault()
    if (event.key === 'Enter' && row) void commitCell(row.id, columns[columnIndex])
    if (nextRow >= 0) focusCell(nextRow, columnIndex)
  }

  const columnCount = (canSelectRows ? 1 : 0) + 1 + columns.length + (visibleDetails ? 1 : 0) + (showActions ? 1 : 0)
  const hasHeadControls = Boolean(onRenameColumn || showSortControls || filterable || columnActions || columnBadges)
  const displayMatchedCount = matchedRowCount ?? view.length
  const displayTotalCount = totalRowCount ?? rows.length
  const showToolbar = Boolean(
    hasDetails || onAddColumn || onAddBlankRow || (canSelectRows && onRowsDelete) || (onRemoveColumn && unusedColumns.length > 0),
  )

  return <div ref={rootRef} className="data-grid">
    {showToolbar && <div className="data-grid-toolbar">
      {hasDetails && <label className="data-grid-toggle">
        <input type="checkbox" checked={showDetails} onChange={event => setShowDetails(event.target.checked)} />
        Show row details
      </label>}
      {onAddBlankRow && columns.length > 0 && <button type="button" className="btn btn-sm btn-secondary" disabled={locked} onClick={() => void handleAddBlankRow()}>+ Add blank row</button>}
      {canSelectRows && onRowsDelete && selectedIds.size > 0 && <button type="button" className="btn btn-sm btn-danger" disabled={locked} onClick={() => void deleteSelectedRows()}>Delete selected ({selectedIds.size})</button>}
      {onRemoveColumn && unusedColumns.length > 0 && <div className="data-grid-empty-columns" role="group" aria-labelledby={`${tableId}-empty-columns`}>
        <span id={`${tableId}-empty-columns`}>Columns no row uses:</span>
        {unusedColumns.map(column => <button key={column} type="button" className="btn btn-sm btn-ghost" disabled={locked} onClick={() => void removeColumn(column)}>Remove {columnLabel(column)}</button>)}
      </div>}
      {onAddColumn && !addingColumn && <button type="button" className="btn btn-sm btn-secondary" disabled={locked} onClick={() => { setAddingColumn(true); setColumnError('') }}>Add column</button>}
      {onAddColumn && addingColumn && <form className="data-grid-add-column" onSubmit={event => { event.preventDefault(); void submitColumn() }}>
        <label>
          <span>Column name</span>
          <input
            ref={columnInputRef}
            className="settings-input"
            value={columnName}
            disabled={disabled}
            aria-invalid={Boolean(columnError)}
            aria-describedby={columnError ? `${tableId}-column-error` : undefined}
            onChange={event => { setColumnName(event.target.value); setColumnError('') }}
            onKeyDown={event => { if (event.key === 'Escape') { setAddingColumn(false); setColumnName(''); setColumnError('') } }}
          />
        </label>
        <button type="submit" className="btn btn-sm btn-primary" disabled={locked}>Add</button>
        <button type="button" className="btn btn-sm btn-ghost" onClick={() => { setAddingColumn(false); setColumnName(''); setColumnError('') }}>Cancel</button>
        {columnError && <span id={`${tableId}-column-error`} className="data-grid-error" role="alert">{columnError}</span>}
      </form>}
    </div>}
    {searchable && columns.length > 0 && <div className="data-grid-search" role="search">
      <label>
        <span>Search</span>
        <input
          type="search"
          autoComplete="off"
          aria-label={labels?.search ?? 'Search rows'}
          value={query}
          onChange={event => setQuery(event.target.value)}
          placeholder="Filter rows"
        />
      </label>
      <label>
        <span>Column</span>
        <select
          aria-label={labels?.filterColumn ?? 'Filter column'}
          value={effectiveColumn}
          onChange={event => setFilterColumn(event.target.value)}
        >
          <option value="">All columns</option>
          {columns.map((column, colIndex) => (
            <option key={column} value={column}>{columnLabel(column, colIndex)}</option>
          ))}
        </select>
      </label>
      {(hasFilters || !hideUnfilteredRowCount) && (
        <span className="data-grid-search-count">
          {hasFilters ? `${displayMatchedCount}/${displayTotalCount} rows` : `${displayTotalCount} ${displayTotalCount === 1 ? 'row' : 'rows'}`}
        </span>
      )}
      {query.trim() && (
        <button type="button" className="btn btn-sm btn-ghost" onClick={() => setQuery('')}>
          Clear search
        </button>
      )}
    </div>}
    {(hasFilters || (filterActions && columns.length > 0 && rows.length > 0 && hasFilters)) && <div ref={activeFiltersBarRef} className="data-grid-active-filters" aria-label="Active filters">
      <span className="data-grid-active-filters-label">Active filters:</span>
      {query.trim() && <span className="data-grid-filter-chip">
        <span>{effectiveColumn ? `${columnLabel(effectiveColumn)} contains "${query.trim()}"` : `Search "${query.trim()}"`}</span>
        <button type="button" aria-label="Remove search filter" onClick={() => setQuery('')}>×</button>
      </span>}
      {Object.entries(activeColumnFilters).map(([column, values]) => (
        <span key={column} className="data-grid-filter-chip">
          <span>{columnLabel(column)}: {values.map(v => (v === '' ? '(Blank)' : v)).join(', ')}</span>
          <button type="button" aria-label={`Remove ${columnLabel(column)} filter`} onClick={() => clearColumnFilter(column)}>×</button>
        </span>
      ))}
      <div className="data-grid-active-filters-actions">
        {hasFilters && <button type="button" className="btn btn-sm btn-ghost" onClick={clearAllFilters}>Clear filters</button>}
        {filterActions}
      </div>
    </div>}
    {columns.length === 0 && rows.length === 0 ? <div className="data-grid-empty">{noRowsMessage ?? emptyMessage ?? 'No rows yet.'}</div> : <div
      ref={scrollRef}
      tabIndex={0}
      role="region"
      aria-label={label}
      className={`data-grid-scroll${fillPane ? ' data-grid-scroll-fill' : ''}`}
      onScroll={onScrollNearBottom ? event => {
        if (isScrolledNearBottom(event.currentTarget, 120)) {
          onScrollNearBottom()
        }
      } : undefined}
    >
      <table
        ref={tableRef}
        className="data-grid-table"
        aria-label={label}
        data-table-pagination={virtualized ? 'off' : undefined}
        aria-rowcount={virtualized ? view.length + 1 + (canAddRows ? 1 : 0) : undefined}
      >
        <thead>
          <tr>
            {canSelectRows && <th scope="col" className="data-grid-select">
              <input
                ref={selectAllRef}
                type="checkbox"
                aria-label="Select all visible rows"
                checked={allVisibleSelected}
                disabled={locked || visibleRowIds.length === 0}
                onChange={toggleAllVisibleSelection}
              />
            </th>}
            <th scope="col" className="data-grid-number"><span className="sr-only">Row</span>#</th>
            {columns.map((column, colIndex) => {
              const labelText = columnLabel(column, colIndex)
              const rawName = rawColumnName(column)
              const sortDir = headerSort?.column === column ? headerSort.direction : null
              const sortLabel = sortDir === 'asc'
                ? `Sort ${labelText} descending`
                : sortDir === 'desc'
                  ? `Clear sort on ${labelText}`
                  : `Sort ${labelText} ascending`
              const colFilterCount = activeColumnFilters[column]?.length ?? 0
              const widthStyle = widthStyleFor(column)
              const colBadge = columnBadges?.[column]
              const thClass = [
                highlightedSet.has(column) ? 'data-grid-highlight' : '',
                widthStyle ? 'data-grid-resized' : '',
              ].filter(Boolean).join(' ') || undefined
              return <th
                scope="col"
                key={column}
                style={widthStyle}
                title={hasHeadControls ? undefined : labelText}
                aria-sort={showSortControls ? (sortDir === 'asc' ? 'ascending' : sortDir === 'desc' ? 'descending' : 'none') : undefined}
                className={thClass}
              >
                {!hasHeadControls ? labelText : <div className="data-grid-head">
                  {onRenameColumn ? <input
                    className="data-grid-input data-grid-head-input"
                    aria-label={labels?.columnName ? labels.columnName(column, colIndex) : `Column ${colIndex + 1} name`}
                    aria-invalid={headerFailed === column || undefined}
                    value={column in headerDrafts ? headerDrafts[column] : rawName}
                    disabled={locked}
                    autoComplete="off"
                    onFocus={() => {
                      if (headerCancelRef.current === column) headerCancelRef.current = null
                    }}
                    onChange={event => {
                      if (headerCancelRef.current === column) headerCancelRef.current = null
                      setHeaderFailed(current => (current === column ? null : current))
                      const next = { ...headerDraftsRef.current, [column]: event.target.value }
                      headerDraftsRef.current = next
                      setHeaderDrafts(next)
                    }}
                    onBlur={() => void commitHeader(column)}
                    onKeyDown={event => {
                      if (event.key === 'Enter') {
                        event.preventDefault()
                        void commitHeader(column)
                        event.currentTarget.blur()
                      } else if (event.key === 'Escape') {
                        headerCancelRef.current = column
                        const next = without(headerDraftsRef.current, column)
                        headerDraftsRef.current = next
                        setHeaderDrafts(next)
                        setHeaderFailed(current => (current === column ? null : current))
                        setNotice('')
                        event.currentTarget.blur()
                      }
                    }}
                  /> : <span className="data-grid-head-label" title={labelText}>{labelText}</span>}
                  {colBadge && <span className="data-grid-col-badge" title={`Read by linked scripts (${colBadge})`}>{colBadge}</span>}
                  {(showSortControls || filterable || columnActions) && <div className="data-grid-head-actions">
                    {showSortControls && <button
                      type="button"
                      className={`btn-icon data-grid-sort${sortDir ? ' active' : ''}`}
                      aria-label={sortLabel}
                      title={sortLabel}
                      onClick={() => cycleSort(column)}
                    >
                      {sortDir === 'asc' ? '↑' : sortDir === 'desc' ? '↓' : '↕'}
                    </button>}
                    {filterable && <button
                      ref={el => { filterTriggerRefs.current[column] = el }}
                      type="button"
                      className={`btn-icon data-grid-filter${colFilterCount > 0 ? ' active' : ''}`}
                      aria-label={colFilterCount > 0 ? `Filter ${labelText} (${colFilterCount} selected)` : `Filter ${labelText}`}
                      aria-expanded={openFilterColumn === column}
                      title={`Filter ${labelText}`}
                      onClick={() => {
                        setFilterOptionSearch('')
                        if (openFilterColumn === column) {
                          filterWasOpenRef.current = false
                          filterPopover.close(false)
                          setOpenFilterColumn(null)
                        } else {
                          const trigger = filterTriggerRefs.current[column]
                          filterPopover.triggerRef.current = trigger
                          filterPopover.containerRef.current = trigger
                          setOpenFilterColumn(column)
                          onFilterOpen?.(column)
                        }
                      }}
                    >
                      {colFilterCount > 0 ? `▼${colFilterCount}` : '▾'}
                    </button>}
                    {columnActions?.(column, colIndex)}
                  </div>}
                </div>}
                {resizableColumns && <button
                  type="button"
                  className={`data-grid-resize-handle${resizingColumn === column ? ' active' : ''}`}
                  aria-label={`Resize ${labelText} column`}
                  title={`Drag or press Left/Right arrows to resize ${labelText}; double-click to auto-fit or reset`}
                  onPointerDown={event => startResize(column, event)}
                  onKeyDown={event => onResizeKeyDown(column, event)}
                  onDoubleClick={() => autoFitOrResetColumn(column, labelText)}
                />}
              </th>
            })}
            {visibleDetails && <th
              scope="col"
              style={widthStyleFor(DETAILS_RESIZE_KEY)}
              className={`data-grid-details-col${widthStyleFor(DETAILS_RESIZE_KEY) ? ' data-grid-resized' : ''}`}
              title={detailsLabel}
            >
              <span>{detailsLabel}</span>
              {resizableColumns && <button
                type="button"
                className={`data-grid-resize-handle${resizingColumn === DETAILS_RESIZE_KEY ? ' active' : ''}`}
                aria-label={`Resize ${detailsLabel} column`}
                title={`Drag or press Left/Right arrows to resize ${detailsLabel}; double-click to auto-fit or reset`}
                onPointerDown={event => startResize(DETAILS_RESIZE_KEY, event)}
                onKeyDown={event => onResizeKeyDown(DETAILS_RESIZE_KEY, event)}
                onDoubleClick={() => autoFitOrResetColumn(DETAILS_RESIZE_KEY, detailsLabel)}
              />}
            </th>}
            {showActions && <th scope="col"><span className="sr-only">Actions</span></th>}
          </tr>
        </thead>
        <tbody>
          {virtualized && topSpacer > 0 && <tr aria-hidden="true" className="data-grid-spacer"><td aria-hidden="true" colSpan={columnCount} style={{ height: topSpacer }} /></tr>}
          {rows.length === 0 && noRowsMessage && <tr className="data-grid-empty-row-tr">
            <td colSpan={columnCount} className="data-grid-empty-cell">{noRowsMessage}</td>
          </tr>}
          {rows.length > 0 && view.length === 0 && <tr className="data-grid-empty-row-tr">
            <td colSpan={columnCount} className="data-grid-empty-cell">
              <div className="data-grid-no-match">
                <EmptyState
                  compact
                  title={hasActiveColumnFilters(activeColumnFilters) ? 'No rows match the active filters.' : 'No rows match the search.'}
                  action={<button type="button" className="btn btn-sm btn-ghost" onClick={clearAllFilters}>{hasActiveColumnFilters(activeColumnFilters) ? 'Clear filters' : 'Clear search'}</button>}
                />
              </div>
            </td>
          </tr>}
          {renderedEntries.map(({ position, entry }) => {
            const row = entry.row
            const number = firstRowNumber + entry.index
            const rowSelected = canSelectRows && selectedIds.has(row.id)
            return <tr
              key={row.id}
              data-grid-row={position}
              aria-rowindex={virtualized ? position + 2 : undefined}
              data-status={row.status || undefined}
              className={rowSelected ? 'data-grid-row-selected' : undefined}
            >
              {canSelectRows && <td className="data-grid-select">
                <input
                  type="checkbox"
                  aria-label={`Select row ${number}`}
                  checked={rowSelected}
                  disabled={locked}
                  onClick={event => toggleRowSelection(row.id, event)}
                  onChange={() => {}}
                />
              </td>}
              <th scope="row" className="data-grid-number">
                {number}
                {row.status && <span className="data-grid-status">{row.status}</span>}
              </th>
              {columns.map((column, columnIndex) => {
                const present = Object.prototype.hasOwnProperty.call(row.values, column)
                const value = present ? row.values[column] : ''
                const masked = maskedSet.has(column)
                const highlighted = highlightedSet.has(column)
                const labelText = columnLabel(column, columnIndex)
                const widthStyle = widthStyleFor(column)
                if (!editable) {
                  return <td
                    key={column}
                    style={widthStyle}
                    className={`data-grid-value${highlighted ? ' data-grid-highlight' : ''}${widthStyle ? ' data-grid-resized' : ''}`}
                    title={present && !masked ? value : undefined}
                  >
                    {!present
                      ? markEmpty ? <span className="data-grid-empty-value">absent</span> : <><span className="data-grid-absent" aria-hidden="true">—</span><span className="sr-only">Not set</span></>
                      : masked && value !== '' ? <><span aria-hidden="true">••••••••</span><span className="sr-only">Hidden value</span></>
                      : value !== '' ? value : markEmpty ? <span className="data-grid-empty-value">empty</span> : <span className="sr-only">Empty</span>}
                  </td>
                }
                const key = draftKey(row.id, column)
                const tdClasses = [
                  failed[key] ? 'data-grid-cell-failed' : '',
                  highlighted ? 'data-grid-highlight' : '',
                  widthStyle ? 'data-grid-resized' : '',
                ].filter(Boolean).join(' ') || undefined
                const canClearThisCell = clearCellToUnset && !markEmpty && (present || (key in drafts && drafts[key] !== ''))
                return <td key={column} style={widthStyle} className={tdClasses}>
                  <div className="data-grid-cell-wrap">
                    <input
                      type={masked ? 'password' : undefined}
                      autoComplete={masked ? 'off' : undefined}
                      className="data-grid-input"
                      data-grid-cell={`${position}:${columnIndex}`}
                      aria-label={labels?.cell ? labels.cell(labelText, number) : `${labelText}, row ${number}`}
                      aria-invalid={failed[key] || undefined}
                      aria-describedby={failed[key] && shownFailure?.key === key ? failureId : undefined}
                      placeholder={!present ? (markEmpty ? 'absent' : '—') : markEmpty && value === '' ? 'empty' : undefined}
                      value={key in drafts ? drafts[key] : value}
                      disabled={disabled}
                      onChange={event => {
                        const next = event.target.value
                        stageCell(key, next, row, column)
                      }}
                      onPaste={event => void onCellPaste(event, position, columnIndex)}
                      onBlur={event => {
                        if (!event.currentTarget.isConnected || failedRef.current[key]) return
                        void commitCell(row.id, column)
                      }}
                      onKeyDown={event => onCellKeyDown(event, position, columnIndex, row)}
                    />
                    {canClearThisCell && <button
                      type="button"
                      className="data-grid-cell-clear"
                      disabled={locked}
                      aria-label={`Clear ${labelText}, row ${number}`}
                      title={`Clear ${labelText} (unset value)`}
                      onMouseDown={event => event.preventDefault()}
                      onClick={() => void clearCellValue(row, column)}
                    >×</button>}
                  </div>
                  {markEmpty && !present && !(key in drafts) && <button type="button" className="data-grid-set-empty" disabled={disabled} aria-label={`Set ${labelText} empty, row ${number}`} onClick={() => { stageCell(key, '', row, column); focusCell(position, columnIndex); void commitCell(row.id, column) }}>Set empty</button>}
                </td>
              })}
              {visibleDetails && <td style={widthStyleFor(DETAILS_RESIZE_KEY)} className={`data-grid-details${widthStyleFor(DETAILS_RESIZE_KEY) ? ' data-grid-resized' : ''}`}>{row.details}</td>}
              {showActions && <td className="data-grid-actions">{rowActions?.(row, number)}</td>}
            </tr>
          })}
          {virtualized && bottomSpacer > 0 && <tr aria-hidden="true" className="data-grid-spacer"><td aria-hidden="true" colSpan={columnCount} style={{ height: bottomSpacer }} /></tr>}
        </tbody>
        {canAddRows && <tfoot>
          <tr className="data-grid-new-row">
            {canSelectRows && <td className="data-grid-select"><span className="sr-only">Not selectable</span></td>}
            <th scope="row" className="data-grid-number"><span className="sr-only">New row</span>+</th>
            {columns.map((column, columnIndex) => {
              const masked = maskedSet.has(column)
              const highlighted = highlightedSet.has(column)
              const labelText = columnLabel(column, columnIndex)
              const widthStyle = widthStyleFor(column)
              return <td key={column} style={widthStyle} className={[highlighted ? 'data-grid-highlight' : '', widthStyle ? 'data-grid-resized' : ''].filter(Boolean).join(' ') || undefined}>
                <input
                  type={masked ? 'password' : undefined}
                  autoComplete={masked ? 'off' : undefined}
                  className="data-grid-input"
                  data-grid-cell={`${view.length}:${columnIndex}`}
                  aria-label={`${labelText}, new row`}
                  value={newRow[column] ?? ''}
                  disabled={disabled}
                  onChange={event => {
                    const next = event.target.value
                    setNewRow(current => ({ ...current, [column]: next }))
                  }}
                  onPaste={event => onNewRowPaste(event, columnIndex)}
                  onKeyDown={event => onCellKeyDown(event, view.length, columnIndex)}
                />
                {markEmpty && !(column in newRow) && <button type="button" className="data-grid-set-empty" disabled={disabled} aria-label={`Set ${labelText} empty, new row`} onClick={() => { setNewRow(current => ({ ...current, [column]: '' })); focusCell(view.length, columnIndex) }}>Set empty</button>}
              </td>
            })}
            {visibleDetails && <td style={widthStyleFor(DETAILS_RESIZE_KEY)}><span className="sr-only">No details until the row is added</span></td>}
            <td className="data-grid-actions">
              <button type="button" className="btn btn-sm btn-secondary" disabled={locked} onClick={() => void submitNewRow(true)}>Add row</button>
            </td>
          </tr>
        </tfoot>}
      </table>
    </div>}
    {openFilterColumn && (() => {
      const facet = resolvedFacets[openFilterColumn]
      const rawOptions = facet?.values ?? []
      const selectedValues = activeColumnFilters[openFilterColumn] ?? []
      const optionMap = new Map<string, number>()
      for (const item of rawOptions) optionMap.set(item.value, item.count)
      for (const sel of selectedValues) {
        if (!optionMap.has(sel)) optionMap.set(sel, 0)
      }
      const allValues = Array.from(optionMap.entries())
      const optNeedle = filterOptionSearch.trim().toLowerCase()
      const filteredOptions = optNeedle
        ? allValues.filter(([val]) => (val === '' ? '(blank)' : val.toLowerCase()).includes(optNeedle))
        : allValues
      const labelText = columnLabel(openFilterColumn)
      return <div
        ref={filterPopoverRef}
        className="data-grid-filter-popover"
        data-escape-closes-menu="true"
        role="dialog"
        aria-label={`Filter ${labelText}`}
        style={filterPopover.position ?? { top: '48px', right: '16px' }}
      >
        <div className="data-grid-filter-popover-head">
          <span>Filter {labelText}</span>
          <button type="button" className="btn btn-sm btn-ghost" aria-label={`Close ${labelText} filter`} onClick={() => { filterWasOpenRef.current = false; filterPopover.close(true); setOpenFilterColumn(null) }}>Close</button>
        </div>
        <input
          ref={filterSearchInputRef}
          type="search"
          autoComplete="off"
          aria-label={`Search ${labelText} values`}
          placeholder="Search values"
          value={filterOptionSearch}
          onChange={event => setFilterOptionSearch(event.target.value)}
        />
        <div className="data-grid-filter-popover-controls">
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            onClick={() => selectAllColumnFilterValues(openFilterColumn, filteredOptions.map(([val]) => val))}
          >
            Select all
          </button>
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            disabled={selectedValues.length === 0}
            onClick={() => {
              clearColumnFilter(openFilterColumn)
              filterSearchInputRef.current?.focus({ preventScroll: true })
            }}
          >
            Clear
          </button>
        </div>
        <div className="data-grid-filter-list">
          {filteredOptions.length === 0 ? (
            <span className="data-grid-empty-value">No matching values</span>
          ) : filteredOptions.map(([val, count]) => (
            <label key={val || '__blank__'} className="data-grid-filter-option">
              <input
                type="checkbox"
                checked={selectedValues.includes(val)}
                onChange={() => toggleColumnFilterValue(openFilterColumn, val)}
              />
              <span className="data-grid-filter-value">{val === '' ? '(Blank)' : val}</span>
              <span className="data-grid-filter-count">{count}</span>
            </label>
          ))}
        </div>
        {facet?.truncated && <span className="data-grid-hint">Showing top {rawOptions.length} distinct values; use Search for more.</span>}
      </div>
    })()}
    {canAddRows && <p className="data-grid-hint">Type in the last line and press Enter to add a row, or paste rows copied from a spreadsheet there. A pasted header row that names the columns sets which column each value goes to.</p>}
    {shownFailure && <p id={failureId} className="data-grid-notice" role="status">{shownFailure.message}</p>}
    {notice && <p className="data-grid-notice" role="status">{notice}</p>}
    <p className="sr-only" role="status" aria-live="polite">{announcement}</p>
  </div>
}
