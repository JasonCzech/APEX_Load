/**
 * Column order and clipboard parsing for DataRowGrid, the one row editor
 * shared by data pools, live tables and replay seeds.
 */

/**
 * The preferred order first (keeping only columns some row uses, unless
 * keepUnused), then any other column a row uses, alphabetically. Row data
 * arrives as JSON objects, so the preferred order is the only record of the
 * source's column order.
 */
export function orderedGridColumns(preferred: readonly string[] | undefined, rows: readonly Record<string, string>[], keepUnused = false): string[] {
  const present = new Set<string>()
  for (const row of rows) for (const key of Object.keys(row)) present.add(key)
  const ordered: string[] = []
  const listed = new Set<string>()
  for (const column of preferred || []) {
    if (listed.has(column) || (!keepUnused && !present.has(column))) continue
    listed.add(column)
    ordered.push(column)
  }
  const rest = [...present].filter(column => !listed.has(column)).sort((left, right) => left < right ? -1 : left > right ? 1 : 0)
  return [...ordered, ...rest]
}

/** True when scripts can reference the column as {{data.alias.column}}. */
export function isReferenceableColumnName(name: string): boolean {
  return /^[\w-]+$/.test(name)
}

export const COLUMN_NAME_RULE = 'Use only letters, numbers, underscores and hyphens, so scripts can reference the column as {{data.alias.column}}.'

/** Why a new column name can't be added, or '' when it can. */
export function newColumnError(name: string, columns: readonly string[], maxColumns?: number): string {
  const trimmed = name.trim()
  if (!trimmed) return 'Enter a column name.'
  if (!isReferenceableColumnName(trimmed)) return COLUMN_NAME_RULE
  if (columns.includes(trimmed)) return `There is already a column named "${trimmed}".`
  if (maxColumns !== undefined && columns.length >= maxColumns) return `This table can have at most ${maxColumns} columns.`
  return ''
}

/** True when pasted text spans more than one cell (a tab or a line break). */
export function isTabularText(text: string): boolean {
  return /[\t\r\n]/.test(text.replace(/(\r?\n)+$/, ''))
}

export function splitTabularLines(text: string): string[][] {
  const lines = text.replace(/\r\n?/g, '\n').replace(/\n+$/, '').split('\n')
  return lines.map(line => line.split('\t'))
}

export interface ParsedPaste {
  rows: Record<string, string>[]
  /** The first line named existing columns and was used as the header. */
  usedHeader: boolean
  /** Values that fell past the last column and were dropped. */
  droppedValues: number
  /** Names in a pasted header that the table lacks; nothing is parsed then. */
  unknownColumns: string[]
}

/**
 * Turns spreadsheet text (tab-separated lines) into rows. A first line whose
 * cells are filled and distinct, at least half of them naming columns, is a
 * header: values go to the named columns, and a header naming columns the table lacks
 * returns them in unknownColumns instead of rows. Otherwise values fill the
 * columns from startColumn rightward. Blank lines are skipped. Every pasted
 * cell is kept as given, so an empty pasted cell becomes an empty value rather
 * than an absent one.
 */
export function parseTabularPaste(text: string, columns: readonly string[], startColumn = 0): ParsedPaste {
  const lines = splitTabularLines(text).filter(cells => cells.some(cell => cell.trim() !== ''))
  if (lines.length === 0) return { rows: [], usedHeader: false, droppedValues: 0, unknownColumns: [] }
  const header = lines[0].map(cell => cell.trim())
  // At least half the cells must name columns: one data value that happens to
  // equal a column name doesn't make a header.
  const named = header.filter(cell => columns.includes(cell)).length
  const looksLikeHeader = lines.length > 1 && header.every(cell => cell !== '') && new Set(header).size === header.length && named > 0 && named * 2 >= header.length
  if (looksLikeHeader) {
    const unknownColumns = header.filter(cell => !columns.includes(cell))
    if (unknownColumns.length > 0) return { rows: [], usedHeader: true, droppedValues: 0, unknownColumns }
  }
  const targets = looksLikeHeader ? header : columns.slice(Math.max(0, startColumn))
  let droppedValues = 0
  const rows = (looksLikeHeader ? lines.slice(1) : lines).map(cells => {
    const row: Record<string, string> = {}
    cells.forEach((cell, index) => {
      if (index < targets.length) row[targets[index]] = cell
      else if (cell !== '') droppedValues += 1
    })
    return row
  })
  return { rows, usedHeader: looksLikeHeader, droppedValues, unknownColumns: [] }
}

function csvCell(value: string): string {
  return /[",\r\n]/.test(value) || value !== value.trim() ? `"${value.replace(/"/g, '""')}"` : value
}

/**
 * A CSV file of rows under the given columns, for appending pasted rows in one
 * import. Cells a row doesn't set are written empty.
 */
/** Write header + rows as CRLF-delimited CSV for data pool CSV imports. */
export function rowsToCSV(columns: readonly string[], rows: readonly Record<string, string>[]): string {
  const lines = [columns.map(csvCell).join(',')]
  for (const row of rows) {
    // Quote single-column blank cells so Go's CSV reader keeps the row instead of skipping blank lines.
    if (columns.length === 1 && (row[columns[0]] ?? '') === '') {
      lines.push('""')
      continue
    }
    lines.push(columns.map(column => csvCell(row[column] ?? '')).join(','))
  }
  return `${lines.join('\r\n')}\r\n`
}

export interface GridSort {
  column: string
  direction: 'asc' | 'desc'
}

export type ColumnValueFilters = Record<string, string[]>

export interface ColumnFacetValue {
  value: string
  count: number
}

export interface ColumnFacet {
  values: ColumnFacetValue[]
  truncated?: boolean
}

export interface GridRowLike {
  values: Record<string, string | undefined>
  status?: string
  details?: unknown
}

export interface GridViewEntry<Row extends GridRowLike = GridRowLike> {
  row: Row
  index: number
}

export function hasActiveColumnFilters(columnFilters?: Readonly<ColumnValueFilters>): boolean {
  if (!columnFilters) return false
  return Object.values(columnFilters).some(values => Array.isArray(values) && values.length > 0)
}

export function hasActiveGridFilters(query: string, columnFilters?: Readonly<ColumnValueFilters>): boolean {
  return query.trim().length > 0 || hasActiveColumnFilters(columnFilters)
}

function normalizeFilterValue(value: string | undefined): string {
  const raw = value ?? ''
  return raw.trim() === '' ? '' : raw
}

export function normalizeColumnFilters(
  columnFilters?: Readonly<ColumnValueFilters>,
  allowedColumns?: readonly string[],
): ColumnValueFilters {
  if (!columnFilters) return {}
  const allowedSet = allowedColumns !== undefined ? new Set(allowedColumns) : null
  const next: ColumnValueFilters = {}
  for (const [column, values] of Object.entries(columnFilters)) {
    if (!column.trim() || !Array.isArray(values) || values.length === 0) continue
    if (allowedSet && !allowedSet.has(column)) continue
    next[column] = Array.from(new Set(values.map(v => normalizeFilterValue(v))))
  }
  return next
}

function rowMatchesColumnFilters(
  row: GridRowLike,
  columnFilters?: Readonly<ColumnValueFilters>,
  columns?: readonly string[],
): boolean {
  if (!columnFilters) return true
  const allowedSet = columns !== undefined ? new Set(columns) : null
  for (const [column, allowed] of Object.entries(columnFilters)) {
    if (allowedSet && !allowedSet.has(column)) continue
    if (!Array.isArray(allowed) || allowed.length === 0) continue
    const raw = normalizeFilterValue(row.values[column])
    if (!allowed.some(v => normalizeFilterValue(v) === raw)) return false
  }
  return true
}

/** Whether a row matches a case-insensitive grid search and active multi-select column filters. */
export function gridRowMatches(
  row: GridRowLike,
  columns: readonly string[],
  query: string,
  filterColumn = '',
  columnFilters?: Readonly<ColumnValueFilters>,
): boolean {
  if (!rowMatchesColumnFilters(row, columnFilters, columns)) return false
  const needle = query.trim().toLowerCase()
  if (!needle) return true
  const effectiveColumn = filterColumn && columns.includes(filterColumn) ? filterColumn : ''
  if (effectiveColumn) return (row.values[effectiveColumn] ?? '').toLowerCase().includes(needle)
  return columns.some(column => (row.values[column] ?? '').toLowerCase().includes(needle))
}

const NUMERIC_VALUE_PATTERN = /^-?\d+(?:\.\d+)?$/
const GRID_COLLATOR = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

/** Orders grid cell strings naturally (numbers numerically, text locale-aware, blanks last). */
export function compareGridValues(a: string | undefined, b: string | undefined): number {
  const left = (a ?? '').trim()
  const right = (b ?? '').trim()
  if (left === right) return 0
  if (!left) return 1
  if (!right) return -1
  if (NUMERIC_VALUE_PATTERN.test(left) && NUMERIC_VALUE_PATTERN.test(right)) {
    const diff = Number(left) - Number(right)
    if (diff !== 0) return diff
  }
  return GRID_COLLATOR.compare(left, right)
}

/** Computes cross-column faceted value counts respecting search and other column filters. */
export function collectColumnFacets<Row extends GridRowLike>(
  rows: readonly Row[],
  columns: readonly string[],
  query = '',
  filterColumn = '',
  columnFilters?: Readonly<ColumnValueFilters>,
  maxValues = 250,
): Record<string, ColumnFacet> {
  const effectiveFilter = filterColumn && columns.includes(filterColumn) ? filterColumn : ''
  const needle = query.trim().toLowerCase()
  const normalizedFilters = normalizeColumnFilters(columnFilters, columns)
  const out: Record<string, ColumnFacet> = {}

  for (const column of columns) {
    const counts = new Map<string, number>()
    for (const row of rows) {
      let otherMatches = true
      for (const [filterCol, allowed] of Object.entries(normalizedFilters)) {
        if (filterCol === column) continue
        if (!allowed.includes(normalizeFilterValue(row.values[filterCol]))) {
          otherMatches = false
          break
        }
      }
      if (!otherMatches) continue
      if (needle) {
        const textMatch = effectiveFilter
          ? (row.values[effectiveFilter] ?? '').toLowerCase().includes(needle)
          : columns.some(col => (row.values[col] ?? '').toLowerCase().includes(needle))
        if (!textMatch) continue
      }
      const val = normalizeFilterValue(row.values[column])
      counts.set(val, (counts.get(val) ?? 0) + 1)
    }
    const entries: ColumnFacetValue[] = Array.from(counts.entries())
      .map(([value, count]) => ({ value, count }))
      .sort((a, b) => compareGridValues(a.value, b.value))
    out[column] = {
      values: entries.length > maxValues ? entries.slice(0, maxValues) : entries,
      truncated: entries.length > maxValues || undefined,
    }
  }
  return out
}

/** Filters and optionally sorts grid rows while keeping each row's 0-based source index. */
export function gridView<Row extends GridRowLike>(
  rows: readonly Row[],
  columns: readonly string[],
  query: string,
  filterColumn = '',
  sort: GridSort | null = null,
  columnFilters?: Readonly<ColumnValueFilters>,
): GridViewEntry<Row>[] {
  const effectiveFilter = filterColumn && columns.includes(filterColumn) ? filterColumn : ''
  const entries = rows
    .map((row, index) => ({ row, index }))
    .filter(({ row }) => gridRowMatches(row, columns, query, effectiveFilter, columnFilters))
  if (!sort || !columns.includes(sort.column)) return entries
  const sortColumn = sort.column
  const direction = sort.direction
  return [...entries].sort((a, b) => {
    const av = a.row.values[sortColumn]
    const bv = b.row.values[sortColumn]
    const aBlank = (av ?? '').trim() === ''
    const bBlank = (bv ?? '').trim() === ''
    if (aBlank || bBlank) {
      if (aBlank && bBlank) return a.index - b.index
      return aBlank ? 1 : -1
    }
    const cmp = compareGridValues(av, bv)
    if (cmp !== 0) return direction === 'desc' ? -cmp : cmp
    return a.index - b.index
  })
}

export interface CellPasteChange<Row extends GridRowLike = GridRowLike> {
  row: Row
  rowIndex: number
  column: string
  columnIndex: number
  value: string
}

export interface CellPastePlan<Row extends GridRowLike = GridRowLike> {
  changes: CellPasteChange<Row>[]
  added: Record<string, string>[]
  overflow: number
}

/** Maps a parsed rectangular paste starting at `(startRow, startColumn)` onto existing and appended rows. */
export function planCellPaste<Row extends GridRowLike>(
  lines: readonly (readonly string[])[],
  columns: readonly string[],
  rows: readonly Row[],
  startRow: number,
  startColumn = 0,
): CellPastePlan<Row> {
  const trimmed = [...lines]
  while (
    trimmed.length > 0 &&
    (trimmed[trimmed.length - 1].length === 0 ||
      (trimmed[trimmed.length - 1].length === 1 && trimmed[trimmed.length - 1][0] === ''))
  ) {
    trimmed.pop()
  }
  if (trimmed.length === 0) return { changes: [], added: [], overflow: 0 }

  let overflow = 0
  for (const cells of trimmed) {
    for (let colOffset = 0; colOffset < cells.length; colOffset += 1) {
      if (startColumn + colOffset >= columns.length && cells[colOffset].trim() !== '') {
        overflow += 1
      }
    }
  }
  if (overflow > 0 || startColumn < 0 || columns.length === 0) {
    return { changes: [], added: [], overflow: overflow > 0 ? overflow : 1 }
  }

  const originRow = Math.max(0, startRow)
  const changes: CellPasteChange<Row>[] = []
  const added: Record<string, string>[] = []

  trimmed.forEach((cells, rowOffset) => {
    const rowIndex = originRow + rowOffset
    if (rowIndex < rows.length) {
      const row = rows[rowIndex]
      cells.forEach((value, colOffset) => {
        const columnIndex = startColumn + colOffset
        if (columnIndex >= columns.length) return
        changes.push({
          row,
          rowIndex,
          column: columns[columnIndex],
          columnIndex,
          value,
        })
      })
      return
    }
    const nextRow: Record<string, string> = {}
    cells.forEach((value, colOffset) => {
      const columnIndex = startColumn + colOffset
      if (columnIndex >= columns.length) return
      nextRow[columns[columnIndex]] = value
    })
    added.push(nextRow)
  })

  return { changes, added, overflow: 0 }
}
