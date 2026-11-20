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

/**
 * The source with `rows` written back as its inline data. An auto (or unset)
 * delimiter sniffs the text again on every read, and a value full of commas
 * in a tab-delimited dataset (or tabs in a comma one) can tip it: when the
 * written text would read with another delimiter, the delimiter it was read
 * with is pinned, so an edit never changes how the dataset parses.
 */
export function withInlineDataRows(source: DataSourceConfig, columns: string[], rows: string[][]): DataSourceConfig {
  const delimiter = resolveInlineDataDelimiter(source)
  const next = { ...source, inline_data: stringifyInlineData(source, columns, rows) }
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
    const { columns, rows } = parseInlineData(source)
    const nextRows = rows.map(row => [...row])
    while (nextRows.length <= edit.rowIndex) nextRows.push(Array(columns.length).fill(''))
    while (nextRows[edit.rowIndex].length < columns.length) nextRows[edit.rowIndex].push('')
    nextRows[edit.rowIndex][edit.columnIndex] = edit.value
    const proposed = withInlineDataRows(source, columns, nextRows)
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
