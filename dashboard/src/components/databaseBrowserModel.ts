import { ApiError, apiFetch, REQUEST_ID_HEADER, request } from '../hooks/apiClient'
import { downloadBlob, downloadFilenameFromDisposition, type DownloadOutcome } from '../utils/fileUtils'
import type { DataGridRow } from './ux/DataRowGrid'

// The read-only admin database browser (Settings › Platform › Database
// browser). The controller decides what may be read: secret material never
// leaves it, only whether a value is set and its size. This module is only
// imported by the lazily loaded page, so it stays out of the shell bundle.

export type DatabaseColumnClass = 'visible' | 'redacted' | 'binary' | 'conditional'

export interface DatabaseBrowserCapabilities {
  enabled: boolean
  disabled_reason?: string
  read_only: boolean
  backend?: string
  schema_version?: number
  applied_schema_version?: number
  pending_migrations?: number
  /** Where the live schema differed from this build's golden catalog when the store started. */
  drift?: SchemaDrift[]
  /** When this controller's start checked for drift (ISO time): the list is the database as this replica saw it then. */
  drift_checked_at?: string
  max_page_size: number
  timeout_seconds: number
}

/** One difference between the live schema and this build's (storage.SchemaDrift). */
export interface SchemaDrift {
  kind: string
  table?: string
  name?: string
  problem: string
  detail?: string
  repairable?: boolean
}

const driftProblemOrder = ['missing', 'changed', 'unexpected', 'unverified']

/** Drift an operator must restore first (missing, changed), then the rest, each group in the controller's order. */
export function orderDrift(drift: SchemaDrift[]): SchemaDrift[] {
  const rank = (item: SchemaDrift) => {
    const position = driftProblemOrder.indexOf(item.problem)
    return position < 0 ? driftProblemOrder.length : position
  }
  return drift.map((item, index) => ({ item, index }))
    .sort((a, b) => rank(a.item) - rank(b.item) || a.index - b.index)
    .map(entry => entry.item)
}

/** How many drift rows the list shows before "N more". */
export const schemaStatusListLimit = 50

export interface DatabaseReference {
  table: string
  /** The referenced table's column to filter on; absent when the row cannot be opened by one column. */
  column?: string
  declared: boolean
}

export interface DatabaseColumn {
  name: string
  type: string
  not_null?: boolean
  class: DatabaseColumnClass
  filterable?: boolean
  references?: DatabaseReference
}

export interface DatabaseTable {
  name: string
  domain: string
  columns: DatabaseColumn[]
  primary_key: string[]
  paging: 'key' | 'offset'
  estimated_rows?: number
}

export interface DatabaseCatalog {
  backend: string
  tables: DatabaseTable[]
}

export interface DatabaseCell {
  value?: string
  null?: boolean
  redacted?: boolean
  binary?: boolean
  truncated?: boolean
  bytes?: number
}

export interface DatabaseRow {
  key: string
  cells: DatabaseCell[]
}

export interface DatabaseRowsPage {
  table: string
  columns: string[]
  rows: DatabaseRow[]
  next_cursor?: string
  has_more: boolean
}

export interface DatabaseRowDetail {
  table: string
  columns: string[]
  row: DatabaseRow
}

export interface DatabaseRowsQuery {
  cursor?: string
  limit?: number
  filterColumn?: string
  filterValue?: string
  descending?: boolean
}

export interface DatabaseExportQuery {
  filterColumn?: string
  filterValue?: string
  descending?: boolean
}

const base = '/system/database'

// The controller builds an export for up to 45 s, then allows the send 30 s
// plus 1 s per 256 KiB (60 s for its 15 MiB cap); this bounds the request and
// the transfer together, with a little to spare.
const EXPORT_TIMEOUT_MS = 150_000

function viewParams(query: DatabaseExportQuery, params = new URLSearchParams()): URLSearchParams {
  if (query.filterColumn) {
    params.set('filter_column', query.filterColumn)
    params.set('filter_value', query.filterValue ?? '')
  }
  if (query.descending) params.set('order', 'desc')
  return params
}

export const databaseBrowserApi = {
  capabilities: () => request<DatabaseBrowserCapabilities>(`${base}/capabilities`),
  tables: () => request<DatabaseCatalog>(`${base}/tables`),
  rows: (table: string, query: DatabaseRowsQuery = {}) => {
    const params = new URLSearchParams()
    if (query.cursor) params.set('cursor', query.cursor)
    if (query.limit) params.set('limit', String(query.limit))
    const search = viewParams(query, params).toString()
    return request<DatabaseRowsPage>(`${base}/tables/${encodeURIComponent(table)}/rows${search ? `?${search}` : ''}`)
  },
  row: (table: string, key: string) =>
    request<DatabaseRowDetail>(`${base}/tables/${encodeURIComponent(table)}/rows/${encodeURIComponent(key)}`),
  /** Saves the view as the controller's redacted CSV; the file is built in full before it is sent. */
  exportCsv: async (table: string, query: DatabaseExportQuery = {}): Promise<DownloadOutcome> => {
    const search = viewParams(query).toString()
    // apiFetch's own timeout ends when the headers arrive; this one also
    // covers reading the file, and rejects even if the transport ignores it.
    const abort = new AbortController()
    let timer = 0
    const deadline = new Promise<never>((_resolve, reject) => {
      timer = window.setTimeout(() => {
        abort.abort()
        reject(new Error('The export took too long to arrive and was stopped. Try again, or filter the table to narrow it.'))
      }, EXPORT_TIMEOUT_MS)
    })
    try {
      const response = await Promise.race([
        apiFetch(`${base}/tables/${encodeURIComponent(table)}/export.csv${search ? `?${search}` : ''}`, { signal: abort.signal, cache: 'no-store' }),
        deadline,
      ])
      if (!response.ok) {
        const body = await Promise.race([response.json().catch(() => ({})), deadline]) as { error?: string }
        throw new ApiError(databaseExportErrorMessage(response.status, body.error), response.status, body, response.headers.get(REQUEST_ID_HEADER))
      }
      const blob = await Promise.race([
        response.blob().catch(() => {
          throw new Error('The export was cut off while it downloaded. Try again.')
        }),
        deadline,
      ])
      // The file is here; the save (a dialog on the desktop) is not timed.
      window.clearTimeout(timer)
      return await downloadBlob(blob, downloadFilenameFromDisposition(response.headers.get('Content-Disposition'), databaseExportFilename(table)))
    } finally {
      window.clearTimeout(timer)
    }
  },
}

/** The controller's file name, for when its Content-Disposition is not readable. */
export function databaseExportFilename(table: string, now = new Date()): string {
  const name = table.replace(/[^A-Za-z0-9_-]/g, '') || 'table'
  return `apexload-${name}-${now.toISOString().slice(0, 10)}.csv`
}

/** One sentence for a failed export, from its status and the controller's message. */
export function databaseExportErrorMessage(status: number, serverMessage?: string): string {
  const detail = serverMessage?.trim()
  switch (status) {
    case 413:
      return `Too large to export: ${detail || 'filter the table to narrow it'}.`
    case 429:
      return 'Another database browser query is running. Try the export again in a moment.'
    case 503:
      return detail ? `The export was stopped: ${detail}.` : 'The controller could not complete the export. Try again in a moment.'
  }
  return detail ? `The export failed: ${detail}.` : `The export failed (HTTP ${status}).`
}

export interface DatabaseDomainGroup {
  domain: string
  tables: DatabaseTable[]
}

/** Tables grouped by domain in catalog order, narrowed to names (or domains) matching search. */
export function groupTablesByDomain(tables: readonly DatabaseTable[], search = ''): DatabaseDomainGroup[] {
  const needle = search.trim().toLowerCase()
  const groups: DatabaseDomainGroup[] = []
  for (const table of tables) {
    if (needle && !table.name.toLowerCase().includes(needle) && !table.domain.toLowerCase().includes(needle)) continue
    let group = groups.find(item => item.domain === table.domain)
    if (!group) {
      group = { domain: table.domain, tables: [] }
      groups.push(group)
    }
    group.tables.push(table)
  }
  return groups
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

/**
 * The text a cell shows. NULL returns undefined (the grid shows it as not set);
 * withheld values say why, and long values end in an ellipsis.
 */
export function cellText(cell: DatabaseCell | undefined): string | undefined {
  if (!cell || cell.null) return undefined
  if (cell.redacted) return `hidden · ${formatBytes(cell.bytes ?? 0)}`
  if (cell.binary) return `binary · ${formatBytes(cell.bytes ?? 0)}`
  const value = cell.value ?? ''
  return cell.truncated ? `${value}…` : value
}

/** Rows for DataRowGrid; a NULL cell is left out of values so the grid marks it as not set. */
export function toGridRows(page: Pick<DatabaseRowsPage, 'columns' | 'rows'>): DataGridRow[] {
  return page.rows.map(row => {
    const values: Record<string, string> = {}
    page.columns.forEach((column, index) => {
      const text = cellText(row.cells[index])
      if (text !== undefined) values[column] = text
    })
    return { id: row.key, values }
  })
}

/** Column headers that say when values are withheld. */
export function columnLabels(table: DatabaseTable): Record<string, string> {
  const labels: Record<string, string> = {}
  for (const column of table.columns) {
    if (column.class === 'redacted') labels[column.name] = `${column.name} (hidden)`
    else if (column.class === 'conditional') labels[column.name] = `${column.name} (hidden on some rows)`
    else if (column.class === 'binary') labels[column.name] = `${column.name} (binary)`
  }
  return labels
}

/** A parsed JSON object or array, for values worth showing as a tree; otherwise undefined. */
export function parseJsonValue(value: string | undefined): unknown {
  const trimmed = value?.trim()
  if (!trimmed || (trimmed[0] !== '{' && trimmed[0] !== '[')) return undefined
  try {
    return JSON.parse(trimmed) as unknown
  } catch {
    return undefined
  }
}

/** Where a cell's value leads: the referenced table filtered to that ID, when the browser can open it. */
export function referenceTarget(table: DatabaseTable, column: string, cell: DatabaseCell | undefined, tables: readonly DatabaseTable[]):
  { table: string; filterColumn: string; filterValue: string } | undefined {
  const reference = table.columns.find(item => item.name === column)?.references
  if (!reference?.column || !cell || cell.null || cell.redacted || cell.binary || cell.truncated || !cell.value) return undefined
  if (!tables.some(item => item.name === reference.table)) return undefined
  return { table: reference.table, filterColumn: reference.column, filterValue: cell.value }
}
