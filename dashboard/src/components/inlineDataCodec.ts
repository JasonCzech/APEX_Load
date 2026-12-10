import type { ScriptDataSource } from '../types/scripts'

type DataSourceConfig = ScriptDataSource

// Go's unicode.IsSpace set, which strings.TrimSpace uses. String.prototype.trim
// also strips U+FEFF, which Go keeps, so the editor must not use it here.
const GO_SPACE = '\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000'
const GO_SPACE_ENDS = new RegExp(`^[${GO_SPACE}]+|[${GO_SPACE}]+$`, 'g')
const GO_SPACE_CHAR = new RegExp(`[${GO_SPACE}]`)

/** strings.TrimSpace. */
export function trimGoSpace(value: string): string {
  return value.replace(GO_SPACE_ENDS, '')
}

/** True only when the source says its first record is a header (Go: `FirstRowHeader bool`, missing = false). */
export function hasHeaderRow(source: Pick<DataSourceConfig, 'first_row_header'> | null | undefined): boolean {
  return source?.first_row_header === true
}

/** csv, dat and an empty type are delimited text the grid can edit; jsonl and file are not. */
export function isDelimitedDataSource(source: Pick<DataSourceConfig, 'type'> | null | undefined): boolean {
  const type = (source?.type || '').trim().toLowerCase()
  return type === '' || type === 'csv' || type === 'dat'
}

/**
 * Splits delimited text into records the way the engine's reader does
 * (encoding/csv with LazyQuotes and TrimLeadingSpace), but keeps each cell's
 * text as stored: nothing is trimmed and an empty cell stays a cell.
 * `delimiter` is one UTF-16 code unit. Stops after `limit` records.
 */
export function parseInlineRecords(raw: string, delimiter: string, limit = Infinity): string[][] {
  const text = raw.replace(/\r\n/g, '\n').replace(/\r$/, '')
  const length = text.length
  const records: string[][] = []
  let pos = 0
  while (pos < length && records.length < limit) {
    if (text[pos] === '\n') { pos += 1; continue } // an empty line is not a record
    const record: string[] = []
    for (;;) {
      let probe = pos
      if (!GO_SPACE_CHAR.test(delimiter)) {
        while (probe < length && text[probe] !== '\n' && text[probe] !== delimiter && GO_SPACE_CHAR.test(text[probe])) probe += 1
      }
      if (text[probe] === '"') {
        let cell = ''
        pos = probe + 1
        for (;;) {
          const quote = text.indexOf('"', pos)
          if (quote < 0) { cell += text.slice(pos); pos = length; break } // unterminated: runs to the end
          cell += text.slice(pos, quote)
          const next = text[quote + 1]
          if (next === '"') { cell += '"'; pos = quote + 2; continue }
          if (next === delimiter || next === '\n' || next === undefined) { pos = quote + 1; break }
          cell += '"' // a bare quote inside quotes is data
          pos = quote + 1
        }
        record.push(cell)
      } else {
        let end = pos
        while (end < length && text[end] !== delimiter && text[end] !== '\n') end += 1
        record.push(text.slice(pos, end))
        pos = end
      }
      if (text[pos] === delimiter) { pos += 1; continue }
      if (text[pos] === '\n') pos += 1
      break
    }
    records.push(record)
  }
  return records
}

/** Serializes records so parseInlineRecords returns them unchanged. Records are joined with "\n", no trailing newline. */
export function stringifyInlineRecords(records: string[][], delimiter: string): string {
  // Single-cell empty rows would disappear as empty lines; tab-delimited empty cells stay explicit as "".
  const whitespaceDelimiter = GO_SPACE_CHAR.test(delimiter)
  // Quote comma/tab when either could re-sniff an auto delimiter on the next read.
  const alsoQuoteSniff = delimiter === ',' || delimiter === '\t'
  const needsQuotes = (cell: string) => cell.includes(delimiter)
    || (alsoQuoteSniff && (cell.includes(',') || cell.includes('\t')))
    || cell.includes('"')
    || cell.includes('\n')
    || cell.includes('\r')
  return records.map(record => {
    const quoteEmpty = record.length === 1 || whitespaceDelimiter
    return record.map(cell => cell === '' ? (quoteEmpty ? '""' : '') : needsQuotes(cell) ? `"${cell.replace(/"/g, '""')}"` : cell).join(delimiter)
  }).join('\n')
}

/** dsl.DetectDataSourceDelimiter: scores the first 20 lines; null when neither comma nor tab appears. */
export function detectInlineDataDelimiter(raw: string): string | null {
  let comma = 0
  let tab = 0
  let start = 0
  for (let line = 0; line < 20; line += 1) {
    const end = raw.indexOf('\n', start)
    const text = trimGoSpace(raw.slice(start, end < 0 ? raw.length : end))
    if (text) {
      const commas = text.split(',').length - 1
      if (commas > 0) comma += commas + 1
      const tabs = text.split('\t').length - 1
      if (tabs > 0) tab += tabs + 1
    }
    if (end < 0) break
    start = end + 1
  }
  if (comma === 0 && tab === 0) return null
  return tab > comma ? '\t' : ','
}

/** dsl.ResolveDataSourceDelimiter, branch for branch. */
export function resolveInlineDataDelimiter(source: DataSourceConfig, content: string = source.inline_data || ''): string {
  if (source.delimiter === '\t') return '\t'
  const delimiter = trimGoSpace(source.delimiter || '')
  const fallback = source.type === 'dat' ? '\t' : ','
  switch (delimiter.toLowerCase()) {
    case '':
      if (hasHeaderRow(source) || (source.columns?.length || 0) > 1) return detectInlineDataDelimiter(content) || fallback
      return fallback
    case 'auto':
      return detectInlineDataDelimiter(content) || fallback
    case '\\t':
    case 'tab':
      return '\t'
    case 'comma':
      return ','
    default:
      return Array.from(delimiter)[0]
  }
}

const recordCache = new WeakMap<object, { raw: string; delimiter: string; records: string[][] }>()

function recordsFor(source: DataSourceConfig): string[][] {
  const raw = source.inline_data || ''
  const delimiter = resolveInlineDataDelimiter(source)
  const cached = recordCache.get(source)
  if (cached && cached.raw === raw && cached.delimiter === delimiter) return cached.records
  const records = parseInlineRecords(raw, delimiter)
  recordCache.set(source, { raw, delimiter, records })
  return records
}

function hasBalancedCsvQuotes(text: string): boolean {
  let inQuotes = false
  let cellStart = true
  for (let i = 0; i < text.length; i += 1) {
    const ch = text[i]
    if (ch === '"') {
      if (inQuotes && text[i + 1] === '"') {
        i += 1
        cellStart = false
        continue
      }
      if (inQuotes || cellStart) {
        inQuotes = !inQuotes
        cellStart = false
        continue
      }
    }
    if (ch === ',' || ch === '\n') {
      cellStart = !inQuotes
      continue
    }
    if (cellStart && GO_SPACE_CHAR.test(ch)) continue
    cellStart = false
  }
  return !inQuotes
}

/**
 * Parses clipboard text for pasting into a dataset grid. Tab-separated pastes
 * split as TSV; plain pastes preserve single-column values (including commas
 * when the dataset itself is not comma-delimited, blank lines, and unclosed
 * quotes) and only split on commas when the dataset delimiter is comma, quotes
 * are balanced, no blank line would be dropped, and at least one row has >1 cell.
 */
export function parseDatasetPaste(raw: string, sourceDelimiter: string): string[][] {
  if (raw.includes('\t')) return parseInlineRecords(raw, '\t')
  const normalized = raw.replace(/\r\n/g, '\n').replace(/\r$/, '')
  const body = normalized.endsWith('\n') ? normalized.slice(0, -1) : normalized
  if (body === '') return []
  const lines = body.split('\n')
  if (
    sourceDelimiter === ','
    && !lines.some(line => line === '')
    && hasBalancedCsvQuotes(body)
  ) {
    const csvRecords = parseInlineRecords(body, ',')
    if (csvRecords.some(row => row.length > 1)) return csvRecords
  }
  return lines.map(line => [line])
}

const fitRow = (record: string[], width: number) => {
  const row = record.slice(0, width)
  while (row.length < width) row.push('')
  return row
}

export function parseInlineData(source: DataSourceConfig): { columns: string[]; rows: string[][] } {
  const declared = (source.columns || []).map(trimGoSpace)
  if (!isDelimitedDataSource(source)) return { columns: dataSourceColumns(source), rows: [] }
  const records = recordsFor(source)
  if (records.length === 0) return { columns: declared.length > 0 ? declared : ['col_1'], rows: [] }
  if (hasHeaderRow(source)) {
    const columns = records[0].map(trimGoSpace)
    return { columns, rows: records.slice(1).map(record => fitRow(record, columns.length)) }
  }
  const width = Math.max(declared.length, records.reduce((max, record) => Math.max(max, record.length), 0), 1)
  const columns = declared.length > 0 ? declared : Array.from({ length: width }, (_, index) => `col_${index + 1}`)
  return { columns, rows: records.map(record => fitRow(record, columns.length)) }
}

export function stringifyInlineData(source: DataSourceConfig, columns: string[], rows: string[][]): string {
  const body = rows.map(row => columns.map((_, index) => row[index] ?? ''))
  return stringifyInlineRecords(hasHeaderRow(source) ? [columns, ...body] : body, resolveInlineDataDelimiter(source))
}

const hasOwn = (obj: object, key: string): boolean => Object.prototype.hasOwnProperty.call(obj, key)
const clampInt = (limit: number, raw: number): number => Math.max(0, Math.min(limit, Math.trunc(raw)))
const maxCountOf = (values: readonly number[]): number => values.reduce((max, value) => (value > max ? value : max), 0)
function ensureRowWidth(rows: string[][], rowIdx: number, width: number): void {
  while (rows.length <= rowIdx) rows.push(Array(width).fill(''))
  while (rows[rowIdx].length < width) rows[rowIdx].push('')
}

/** Looks up an explicit per-column row count on a DataSource, matching trimmed column names case-sensitively like Go's loadDataSource. */
export function lookupExplicitColumnRowCount(
  counts: Readonly<Record<string, number>> | null | undefined,
  column: string,
): number | undefined {
  if (!counts) return undefined
  const trimmed = trimGoSpace(column)
  if (!trimmed) return undefined
  if (hasOwn(counts, trimmed)) return counts[trimmed]
  for (const [key, count] of Object.entries(counts)) {
    if (trimGoSpace(key) === trimmed) return count
  }
  return undefined
}

/** Effective row count for one parsed column, clamped to [0, parsed.rows.length]. */
export function effectiveColumnRowCount(
  source: Pick<DataSourceConfig, 'column_row_counts'> | null | undefined,
  parsed: { columns: string[]; rows: string[][] },
  colIdx: number,
): number {
  if (colIdx < 0 || colIdx >= parsed.columns.length) return 0
  const explicit = lookupExplicitColumnRowCount(source?.column_row_counts, parsed.columns[colIdx])
  return explicit === undefined || !Number.isFinite(explicit)
    ? parsed.rows.length
    : clampInt(parsed.rows.length, explicit)
}

/** Effective row counts for every column in `parsed.columns`. */
export function effectiveColumnRowCounts(
  source: Pick<DataSourceConfig, 'column_row_counts'> | null | undefined,
  parsed: { columns: string[]; rows: string[][] },
): number[] {
  return parsed.columns.map((_, colIdx) => effectiveColumnRowCount(source, parsed, colIdx))
}

/**
 * Normalizes per-column row counts for `columns` against `rowCount`.
 * Returns `undefined` when every named column uses the full `rowCount` so uniform datasets omit `column_row_counts`.
 */
export function normalizeColumnRowCounts(
  columns: readonly string[],
  rowCount: number,
  countsByIndex: readonly number[],
): Record<string, number> | undefined {
  const safeRowCount = Math.max(0, Math.trunc(rowCount))
  if (columns.length === 0) return undefined
  const out: Record<string, number> = {}
  let hasJagged = false
  let hasNamedColumn = false
  for (let i = 0; i < columns.length; i += 1) {
    const key = trimGoSpace(columns[i] || '')
    if (!key || hasOwn(out, key)) continue
    hasNamedColumn = true
    const raw = countsByIndex[i] ?? safeRowCount
    const clamped = Number.isFinite(raw) ? clampInt(safeRowCount, raw) : safeRowCount
    out[key] = clamped
    if (clamped !== safeRowCount) hasJagged = true
  }
  return hasNamedColumn && hasJagged ? out : undefined
}

/** Reports the min/max per-column row counts and whether columns have unequal row counts. */
export function summarizeColumnRowRange(source: DataSourceConfig): { min: number; max: number; jagged: boolean } {
  const summary = summarizeInlineData(source)
  if (!isDelimitedDataSource(source) || !source.column_row_counts) {
    return { min: summary.rows, max: summary.rows, jagged: false }
  }
  const parsed = parseInlineData(source)
  if (parsed.columns.length === 0) return { min: 0, max: 0, jagged: false }
  const counts = effectiveColumnRowCounts(source, parsed)
  const min = Math.min(...counts)
  const max = Math.max(...counts)
  const jagged = min !== max
  return { min, max, jagged }
}

/** True when `source` declares per-column row counts where columns have different row counts. */
export function hasUnequalColumnRowCounts(source: DataSourceConfig | null | undefined): boolean {
  if (!source || !isDelimitedDataSource(source) || !source.column_row_counts) return false
  return summarizeColumnRowRange(source).jagged
}

function lastNonEmptyRowCount(rows: readonly string[][], colIdx: number): number {
  for (let r = rows.length - 1; r >= 0; r -= 1) {
    if (trimGoSpace(rows[r]?.[colIdx] ?? '') !== '') return r + 1
  }
  return 0
}

function rowAlignKey(row: readonly string[]): string {
  return row.join('\u0000')
}

/**
 * Aligns unchanged rows between `prevRows` and `nextRows` via prefix/suffix
 * stripping and bounded LCS so per-column `prior` boundaries track row
 * insertions and deletions accurately in Raw mode.
 */
function computeAlignedRowAnchors(
  prevRows: readonly string[][],
  nextRows: readonly string[][],
): Array<[number, number]> {
  const prevLen = prevRows.length
  const nextLen = nextRows.length
  const prevKeys = prevRows.map(rowAlignKey)
  const nextKeys = nextRows.map(rowAlignKey)

  let prefix = 0
  while (prefix < prevLen && prefix < nextLen && prevKeys[prefix] === nextKeys[prefix]) {
    prefix += 1
  }
  let suffix = 0
  while (
    suffix < prevLen - prefix &&
    suffix < nextLen - prefix &&
    prevKeys[prevLen - 1 - suffix] === nextKeys[nextLen - 1 - suffix]
  ) {
    suffix += 1
  }

  const anchors: Array<[number, number]> = []
  for (let i = 0; i < prefix; i += 1) {
    anchors.push([i, i])
  }

  const prevMidLen = prevLen - prefix - suffix
  const nextMidLen = nextLen - prefix - suffix
  if (prevMidLen > 0 && nextMidLen > 0) {
    if (prevMidLen * nextMidLen <= 65536) {
      const stride = nextMidLen + 1
      const dp = new Int32Array((prevMidLen + 1) * stride)
      for (let i = prevMidLen - 1; i >= 0; i -= 1) {
        const pk = prevKeys[prefix + i]
        for (let j = nextMidLen - 1; j >= 0; j -= 1) {
          dp[i * stride + j] = pk === nextKeys[prefix + j]
            ? dp[(i + 1) * stride + (j + 1)] + 1
            : Math.max(dp[(i + 1) * stride + j], dp[i * stride + (j + 1)])
        }
      }
      let i = 0
      let j = 0
      while (i < prevMidLen && j < nextMidLen) {
        if (prevKeys[prefix + i] === nextKeys[prefix + j]) {
          anchors.push([prefix + i, prefix + j])
          i += 1
          j += 1
        } else if (dp[(i + 1) * stride + j] >= dp[i * stride + (j + 1)]) {
          i += 1
        } else {
          j += 1
        }
      }
    } else {
      let j = 0
      for (let i = 0; i < prevMidLen && j < nextMidLen; i += 1) {
        if (prevKeys[prefix + i] === nextKeys[prefix + j]) {
          anchors.push([prefix + i, prefix + j])
          j += 1
        }
      }
    }
  }

  for (let s = suffix - 1; s >= 0; s -= 1) {
    anchors.push([prevLen - 1 - s, nextLen - 1 - s])
  }
  return anchors
}

function mapPriorRowCount(
  anchors: ReadonlyArray<[number, number]>,
  prevLen: number,
  nextLen: number,
  prior: number,
): number {
  if (prior <= 0 || prevLen <= 0 || nextLen <= 0) return 0
  let pLo = -1
  let nLo = -1
  let pHi = prevLen
  let nHi = nextLen
  for (const [pIdx, nIdx] of anchors) {
    if (pIdx < prior) {
      pLo = pIdx
      nLo = nIdx
    } else {
      pHi = pIdx
      nHi = nIdx
      break
    }
  }
  const prevActiveInGap = prior - pLo - 1
  const prevInactiveInGap = pHi - prior
  const nextGap = nHi - nLo - 1
  let activeFromGap = 0
  if (prevActiveInGap > 0) {
    activeFromGap = prevInactiveInGap === 0
      ? nextGap
      : Math.max(0, Math.min(prevActiveInGap, nextGap - prevInactiveInGap))
  }
  return Math.max(0, Math.min(nextLen, nLo + 1 + activeFromGap))
}

/** Reconciles `column_row_counts` after a direct Raw-mode `inline_data` edit on a jagged dataset. */
export function reconcileRawInlineDataEdit(source: DataSourceConfig, rawInlineData: string): DataSourceConfig {
  if (!source.column_row_counts) {
    return { ...source, inline_data: rawInlineData }
  }
  const prevParsed = parseInlineData(source)
  const nextDraft: DataSourceConfig = { ...source, inline_data: rawInlineData }
  const nextParsed = parseInlineData(nextDraft)
  const anchors = computeAlignedRowAnchors(prevParsed.rows, nextParsed.rows)
  const countsByIndex = nextParsed.columns.map((col, colIdx) => {
    const nonEmptyCount = lastNonEmptyRowCount(nextParsed.rows, colIdx)
    const prevColIdx = prevParsed.columns.findIndex(c => trimGoSpace(c) === trimGoSpace(col))
    const explicitPrior = lookupExplicitColumnRowCount(source.column_row_counts, col)
    const prior = explicitPrior !== undefined
      ? clampInt(prevParsed.rows.length, explicitPrior)
      : prevColIdx >= 0
        ? prevParsed.rows.length
        : undefined
    if (prior === undefined) return nonEmptyCount
    const prevNonEmpty = prevColIdx >= 0 ? lastNonEmptyRowCount(prevParsed.rows, prevColIdx) : 0
    if (prevColIdx >= 0 && prior > prevNonEmpty) {
      const survivingPrior = mapPriorRowCount(anchors, prevParsed.rows.length, nextParsed.rows.length, prior)
      return Math.min(nextParsed.rows.length, Math.max(survivingPrior, nonEmptyCount))
    }
    return nonEmptyCount
  })
  const nextCounts = normalizeColumnRowCounts(nextParsed.columns, nextParsed.rows.length, countsByIndex)
  const result: DataSourceConfig = { ...nextDraft, column_row_counts: nextCounts }
  if (!nextCounts) delete result.column_row_counts
  return result
}

/** Reconciles `column_row_counts` across dataset format/schema property changes (`first_row_header`, `columns`, `delimiter`, `type`, `inline_data`). */
export function reconcileDatasetPropertyEdit(
  source: DataSourceConfig,
  field: keyof DataSourceConfig,
  value: unknown,
): DataSourceConfig {
  if (field === 'inline_data' && typeof value === 'string') {
    return reconcileRawInlineDataEdit(source, value)
  }
  const nextBase: DataSourceConfig = { ...source, [field]: value }
  if (field === 'first_row_header' && hasHeaderRow(nextBase)) {
    nextBase.columns = []
  }
  if (!source.column_row_counts) {
    return nextBase
  }
  if (!isDelimitedDataSource(nextBase)) {
    delete nextBase.column_row_counts
    return nextBase
  }
  if (field !== 'first_row_header' && field !== 'columns' && field !== 'delimiter' && field !== 'type') {
    return nextBase
  }
  if (field === 'first_row_header' && hasHeaderRow(source) === hasHeaderRow(nextBase)) {
    return nextBase
  }
  const prevParsed = parseInlineData(source)
  const prevCounts = effectiveColumnRowCounts(source, prevParsed)
  const nextParsed = parseInlineData({ ...nextBase, column_row_counts: undefined })
  const mapped = nextParsed.columns.map((col, idx) => {
    if (field === 'first_row_header') {
      const delta = hasHeaderRow(source) ? 1 : -1
      return clampInt(nextParsed.rows.length, (idx < prevCounts.length ? prevCounts[idx] : prevParsed.rows.length) + delta)
    }
    if (field === 'columns') {
      return idx < prevCounts.length ? prevCounts[idx] : nextParsed.rows.length
    }
    const explicit = lookupExplicitColumnRowCount(source.column_row_counts, col)
    if (explicit !== undefined) return clampInt(nextParsed.rows.length, explicit)
    const prevColIdx = prevParsed.columns.findIndex(c => trimGoSpace(c) === trimGoSpace(col))
    return prevColIdx >= 0
      ? clampInt(nextParsed.rows.length, prevCounts[prevColIdx] ?? prevParsed.rows.length)
      : lastNonEmptyRowCount(nextParsed.rows, idx)
  })
  const normalized = normalizeColumnRowCounts(nextParsed.columns, nextParsed.rows.length, mapped)
  const out: DataSourceConfig = { ...nextBase, column_row_counts: normalized }
  if (!normalized) delete out.column_row_counts
  return out
}

export interface InlineDataPasteInput {
  changes: ReadonlyArray<{
    row: { id: string }
    column: string
    rowIndex: number
    columnIndex: number
    value: string
  }>
  added: ReadonlyArray<Record<string, string>>
}

/** Clears cells at `rowIdx >= counts[colIdx]` so expanding a jagged column never resurrects hidden tail values. */
export function blankInactiveColumnCells(rows: string[][], counts: readonly number[]): void {
  for (let colIdx = 0; colIdx < counts.length; colIdx += 1) {
    const limit = Math.max(0, counts[colIdx] ?? 0)
    for (let rowIdx = limit; rowIdx < rows.length; rowIdx += 1) {
      if (colIdx < rows[rowIdx].length) {
        rows[rowIdx][colIdx] = ''
      }
    }
  }
}

/** Appends one row cleanly in either full-dataset view or focused-column view. */
export function addInlineDataRow(
  source: DataSourceConfig,
  focusedColumnIndexes?: readonly number[],
): DataSourceConfig {
  const parsed = parseInlineData(source)
  const { columns, rows } = parsed
  const focused = (focusedColumnIndexes || []).filter(colIdx => colIdx >= 0 && colIdx < columns.length)
  if (focused.length > 0) {
    const counts = effectiveColumnRowCounts(source, parsed)
    const focusedRowCount = maxCountOf(focused.map(colIdx => counts[colIdx] ?? 0))
    const nextRows = rows.map(row => [...row])
    blankInactiveColumnCells(nextRows, counts)
    ensureRowWidth(nextRows, focusedRowCount, columns.length)
    for (const colIdx of focused) {
      nextRows[focusedRowCount][colIdx] = ''
      counts[colIdx] = focusedRowCount + 1
    }
    return withInlineDataRows(source, columns, nextRows.slice(0, maxCountOf(counts)), counts)
  }
  if (!source.column_row_counts) {
    return withInlineDataRows(source, columns, [...rows, Array(columns.length).fill('')])
  }
  const counts = effectiveColumnRowCounts(source, parsed)
  const maxCount = counts.length > 0 ? maxCountOf(counts) : rows.length
  const activeRows = rows.slice(0, maxCount).map(row => [...row])
  blankInactiveColumnCells(activeRows, counts)
  const nextRows = [...activeRows, Array(columns.length).fill('')]
  const nextCounts = counts.map(count => (count >= maxCount ? maxCount + 1 : count))
  return withInlineDataRows(source, columns, nextRows, nextCounts)
}

/** Removes one row in either full-dataset view or focused-column view (preserving sibling columns when focused). */
export function removeInlineDataRow(
  source: DataSourceConfig,
  rowIdx: number,
  focusedColumnIndexes?: readonly number[],
): DataSourceConfig {
  if (rowIdx < 0) return source
  const parsed = parseInlineData(source)
  const { columns, rows } = parsed
  const focused = (focusedColumnIndexes || []).filter(colIdx => colIdx >= 0 && colIdx < columns.length)
  if (focused.length > 0) {
    const counts = effectiveColumnRowCounts(source, parsed)
    const nextRows = rows.map(row => [...row])
    blankInactiveColumnCells(nextRows, counts)
    for (const colIdx of focused) {
      const limit = counts[colIdx] ?? 0
      if (rowIdx < limit) {
        for (let r = rowIdx; r < limit - 1; r += 1) {
          nextRows[r][colIdx] = nextRows[r + 1]?.[colIdx] ?? ''
        }
        if (nextRows[limit - 1]) nextRows[limit - 1][colIdx] = ''
        counts[colIdx] = limit - 1
      }
    }
    blankInactiveColumnCells(nextRows, counts)
    return withInlineDataRows(source, columns, nextRows.slice(0, maxCountOf(counts)), counts)
  }
  if (rowIdx >= rows.length) return source
  const counts = source.column_row_counts
    ? effectiveColumnRowCounts(source, parsed).map(count => (count > rowIdx ? count - 1 : count))
    : undefined
  const rawNextRows = rows.filter((_, idx) => idx !== rowIdx).map(row => [...row])
  const nextRows = counts ? rawNextRows.slice(0, maxCountOf(counts)) : rawNextRows
  if (counts) blankInactiveColumnCells(nextRows, counts)
  return withInlineDataRows(source, columns, nextRows, counts)
}

/** Applies a grid cell paste in either full-dataset view or focused-column view without skipping rows. */
export function pasteInlineDataCells(
  source: DataSourceConfig,
  paste: InlineDataPasteInput,
  focusedColumnIndexes?: readonly number[],
): DataSourceConfig {
  const parsed = parseInlineData(source)
  const { columns, rows } = parsed
  const focused = (focusedColumnIndexes || []).filter(colIdx => colIdx >= 0 && colIdx < columns.length)
  const counts = (source.column_row_counts || focused.length > 0)
    ? effectiveColumnRowCounts(source, parsed)
    : undefined
  const pasteBaseRow = focused.length > 0
    ? maxCountOf(focused.map(colIdx => counts?.[colIdx] ?? 0))
    : counts
      ? (counts.length > 0 ? maxCountOf(counts) : rows.length)
      : rows.length
  const nextRows = rows.map(row => [...row])
  if (counts) blankInactiveColumnCells(nextRows, counts)
  for (const change of paste.changes) {
    const parsedRowIdx = Number(change.row.id)
    const rowIdx = Number.isInteger(parsedRowIdx) && parsedRowIdx >= 0 ? parsedRowIdx : change.rowIndex
    const parsedColIdx = Number(change.column)
    const colIdx = Number.isInteger(parsedColIdx) && parsedColIdx >= 0 ? parsedColIdx : change.columnIndex
    if (rowIdx < 0 || colIdx < 0 || colIdx >= columns.length) continue
    ensureRowWidth(nextRows, rowIdx, columns.length)
    nextRows[rowIdx][colIdx] = change.value
    if (counts) counts[colIdx] = Math.max(counts[colIdx], rowIdx + 1)
  }
  paste.added.forEach((addedRow, addedIdx) => {
    const targetRowIdx = pasteBaseRow + addedIdx
    ensureRowWidth(nextRows, targetRowIdx, columns.length)
    columns.forEach((_, colIdx) => {
      if (hasOwn(addedRow, String(colIdx))) {
        nextRows[targetRowIdx][colIdx] = addedRow[String(colIdx)] ?? ''
        if (counts) counts[colIdx] = Math.max(counts[colIdx], targetRowIdx + 1)
      }
    })
  })
  return withInlineDataRows(source, columns, counts ? nextRows.slice(0, maxCountOf(counts)) : nextRows, counts)
}

/**
 * The source with `rows` (and optional per-column `countsByIndex`) written back as its inline data.
 * An auto (or unset) delimiter sniffs the text again on every read, and a value full of commas
 * in a tab-delimited dataset (or tabs in a comma one) can tip it: when the
 * written text would read with another delimiter, the delimiter it was read
 * with is pinned, so an edit never changes how the dataset parses.
 */
export function withInlineDataRows(
  source: DataSourceConfig,
  columns: string[],
  rows: string[][],
  countsByIndex?: readonly number[],
): DataSourceConfig {
  const delimiter = resolveInlineDataDelimiter(source)
  const normalizedCounts = countsByIndex !== undefined
    ? normalizeColumnRowCounts(columns, rows.length, countsByIndex)
    : source.column_row_counts
      ? normalizeColumnRowCounts(
          columns,
          rows.length,
          columns.map(col => lookupExplicitColumnRowCount(source.column_row_counts, col) ?? rows.length),
        )
      : undefined
  const next: DataSourceConfig = {
    ...source,
    inline_data: stringifyInlineData(source, columns, rows),
    column_row_counts: normalizedCounts,
  }
  if (!normalizedCounts) delete next.column_row_counts
  if (resolveInlineDataDelimiter(next) === delimiter) return next
  return { ...next, delimiter: delimiter === '\t' ? 'tab' : delimiter === ',' ? 'comma' : delimiter }
}

/** One grid cell edit: the value for a cell of a dataset's parsed rows. */
export interface InlineDataCellEdit {
  sourceIndex: number
  rowIndex: number
  columnIndex: number
  value: string
}

/**
 * Applies grid cell edits to a script's datasets, in order, each through
 * `validate` (it throws to refuse one, as the grid's own commit does). A
 * refused edit is left out and returned in `refused`; the others are written
 * with withInlineDataRows, so none can change how a dataset parses.
 */
export function applyInlineDataCellEdits<S extends { data_sources?: DataSourceConfig[] }, E extends InlineDataCellEdit>(
  script: S,
  edits: readonly E[],
  validate: (script: S, sourceIndex: number, proposed: DataSourceConfig) => void,
): { script: S; refused: E[] } {
  if (edits.length === 0) return { script, refused: [] }
  const dataSources = [...(script.data_sources || [])]
  const refused: E[] = []
  let changed = false
  for (const edit of edits) {
    const source = dataSources[edit.sourceIndex]
    if (!source) continue
    const parsed = parseInlineData(source)
    const { columns, rows } = parsed
    if (
      !Number.isInteger(edit.rowIndex) ||
      !Number.isInteger(edit.columnIndex) ||
      edit.rowIndex < 0 ||
      edit.columnIndex < 0 ||
      edit.columnIndex >= columns.length
    ) {
      continue
    }
    const counts = source.column_row_counts ? effectiveColumnRowCounts(source, parsed) : undefined
    const nextRows = rows.map(row => [...row])
    if (counts) blankInactiveColumnCells(nextRows, counts)
    ensureRowWidth(nextRows, edit.rowIndex, columns.length)
    nextRows[edit.rowIndex][edit.columnIndex] = edit.value
    if (counts && edit.columnIndex >= 0 && edit.columnIndex < counts.length) {
      counts[edit.columnIndex] = Math.max(counts[edit.columnIndex], edit.rowIndex + 1)
    }
    const proposed = withInlineDataRows(source, columns, counts ? nextRows.slice(0, maxCountOf(counts)) : nextRows, counts)
    try {
      validate({ ...script, data_sources: dataSources }, edit.sourceIndex, proposed)
    } catch {
      refused.push(edit)
      continue
    }
    dataSources[edit.sourceIndex] = proposed
    changed = true
  }
  return { script: changed ? { ...script, data_sources: dataSources } : script, refused }
}

export function summarizeInlineData(source: DataSourceConfig): { rows: number; columns: number } {
  if (!isDelimitedDataSource(source)) {
    if ((source.type || '').trim().toLowerCase() !== 'jsonl') return { rows: 0, columns: 0 }
    const rows = (source.inline_data || '').split('\n').filter(line => trimGoSpace(line) !== '').length
    return { rows, columns: dataSourceColumns(source).length }
  }
  const records = recordsFor(source)
  if (records.length === 0) return { rows: 0, columns: 0 }
  const width = records.reduce((max, record) => Math.max(max, record.length), 0)
  return { rows: hasHeaderRow(source) ? records.length - 1 : records.length, columns: width }
}

export function validateInlineData(source: DataSourceConfig): string[] {
  if (!isDelimitedDataSource(source)) return []
  const warnings: string[] = []
  const records = recordsFor(source)
  const { columns } = parseInlineData(source)

  const explicitComma = ['comma', ','].includes(trimGoSpace(source.delimiter || '').toLowerCase())
  if (explicitComma && records.length > 0 && records.every(record => record.length === 1) && detectInlineDataDelimiter(source.inline_data || '') === '\t') {
    warnings.push('Delimiter is set to comma but the data looks tab-separated, so the engine reads one column. Set Delimiter to Tab or Auto.')
  }

  if (hasHeaderRow(source)) {
    const emptyHeaders = columns.filter(name => !name.trim()).length
    if (emptyHeaders > 0) {
      warnings.push(`Header row has ${emptyHeaders} empty column name${emptyHeaders > 1 ? 's' : ''}.`)
    }

    const seen = new Set<string>()
    const duplicates = new Set<string>()
    columns.forEach(name => {
      const key = name.trim().toLowerCase()
      if (!key) return
      if (seen.has(key)) duplicates.add(name.trim())
      seen.add(key)
    })
    if (duplicates.size > 0) {
      warnings.push(`Duplicate header name(s): ${Array.from(duplicates).join(', ')}.`)
    }
  }

  const expectedWidth = hasHeaderRow(source) ? records[0]?.length ?? 0 : columns.length
  if (expectedWidth > 0 && records.length > 0) {
    const startIdx = hasHeaderRow(source) ? 1 : 0
    const badRows: number[] = []
    for (let i = startIdx; i < records.length; i++) {
      if (records[i].length !== expectedWidth) badRows.push(i + 1)
    }
    if (badRows.length > 0) {
      warnings.push(
        `Row width mismatch on line${badRows.length > 1 ? 's' : ''} ${badRows.slice(0, 6).join(', ')}${badRows.length > 6 ? ', ...' : ''}. Expected ${expectedWidth} value${expectedWidth === 1 ? '' : 's'} per row.`,
      )
    }
  }

  return warnings
}

const columnCache = new WeakMap<object, { raw: string; key: string; columns: string[] }>()

/**
 * The column names the engine will use for a source, by position:
 * jsonl — sorted `fields` keys, else declared `columns` (unknown otherwise);
 * header — the first record's cells, trimmed (declared `columns` when the data is not inline);
 * no header — declared `columns`, else col_1…col_n from the first record. file sources have none.
 */
export function dataSourceColumns(source: DataSourceConfig | null | undefined): string[] {
  if (!source) return []
  const type = (source.type || '').trim().toLowerCase()
  if (type === 'file') return []
  const declared = (source.columns || []).map(trimGoSpace)
  if (type === 'jsonl') {
    const fields = Object.keys(source.fields || {}).map(trimGoSpace).filter(Boolean).sort()
    return fields.length > 0 ? fields : declared.filter(Boolean)
  }
  const raw = source.encoding === 'base64' ? '' : source.inline_data || ''
  const key = `${hasHeaderRow(source)}\u0000${source.delimiter || ''}\u0000${source.type}\u0000${declared.join('\u0001')}`
  const cached = columnCache.get(source)
  if (cached && cached.raw === raw && cached.key === key) return cached.columns
  // The engine reads inline data only when it is not blank (openDataSourceReader).
  const first = /\S/.test(raw) ? parseInlineRecords(raw, resolveInlineDataDelimiter(source), 1)[0] : undefined
  const columns = hasHeaderRow(source)
    ? (first ? first.map(trimGoSpace) : declared)
    : declared.length > 0 ? declared : (first ? first.map((_, index) => `col_${index + 1}`) : [])
  columnCache.set(source, { raw, key, columns })
  return columns
}
