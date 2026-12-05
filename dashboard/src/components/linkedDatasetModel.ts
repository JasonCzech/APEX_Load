import type { SharedDataPool } from '../types/dataPools'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { isLiveTableDataset } from './liveTableDatasetLabels'
import { isActiveDataPoolRowStatus } from './dataPoolRowStatus'
import { parameterReadsDataset } from './dslParameterCatalog'
import { scriptDataUsage, usesTableSteps } from './scriptDataUsageModel'
import { groupThousands } from '../utils/numberFormat'

/** The DSL type of a dataset whose rows come from a project data pool. */
export const DATA_POOL_LINK_TYPE = 'data_pool'

/** A dataset that links a project data pool instead of holding rows. */
export function isLinkedDataset(source: Pick<ScriptDataSource, 'type'> | null | undefined): boolean {
  return (source?.type || '').trim().toLowerCase() === DATA_POOL_LINK_TYPE
}

/** Whether runs read this data pool row, by the controller's rule (isActiveDataPoolRowStatus). */
export function isActiveDataPoolRow(row: { status?: string }): boolean {
  return isActiveDataPoolRowStatus(row.status)
}

/** Whether the dataset at an index is still the one an action started from. */
export function sameDataset(a: ScriptDataSource | undefined, b: ScriptDataSource | undefined): boolean {
  if (!a || !b) return false
  return a.name.trim().toLowerCase() === b.name.trim().toLowerCase()
    && (a.type || '').trim().toLowerCase() === (b.type || '').trim().toLowerCase()
    && (a.pool_id || '') === (b.pool_id || '')
    && (!isLiveTableDataset(a) || liveTableIdentity(a) === liveTableIdentity(b))
}

/** A live table declaration's whole content, independent of key order. */
function liveTableIdentity(source: ScriptDataSource): string {
  const link = (source.live_table || {}) as Record<string, unknown>
  return JSON.stringify([source.pool_name || '', source.columns || [], Object.keys(link).sort().map(key => [key, link[key]])])
}

/**
 * The column a parameter reads after it moves to a link: its own column when
 * the link has it, else the column named like the parameter, else the same
 * column spelled another way, else the first. With no columns known, its own.
 */
export function parameterColumnForLink(columns: string[], current: string | undefined, parameterName: string): string {
  const own = (current || '').trim()
  // With no column known yet, nothing says the parameter's own column is wrong.
  if (columns.length === 0) return own
  if (own && columns.includes(own)) return own
  const byName = columns.find(column => column.toLowerCase() === parameterName.trim().toLowerCase())
  if (byName) return byName
  const respelled = own ? columns.find(column => column.toLowerCase() === own.toLowerCase()) : undefined
  return respelled || columns[0] || ''
}

/** Why a dataset name cannot keep its rows in a data pool, or '': table steps read it as a live table. */
export function tableStepNameProblem(script: ScriptDefinition, name: string): string {
  const key = name.trim().toLowerCase()
  if (scriptDataUsage(script).some(usage => usage.alias.trim().toLowerCase() === key && usesTableSteps(usage))) {
    return `Table steps use ${name.trim()} as a live table, not a data pool. Remove this dataset, then link a live table under its name.`
  }
  return ''
}

/** A link to the data pool under the dataset name, with the columns it has now. */
export function linkedDatasetFor(pool: Pick<SharedDataPool, 'id' | 'name'>, name: string, columns: string[], strategy = 'sequential'): ScriptDataSource {
  return {
    name,
    type: DATA_POOL_LINK_TYPE,
    pool_id: pool.id,
    pool_name: pool.name,
    strategy,
    first_row_header: false,
    columns: [...columns],
  }
}

/** A dataset name no other dataset of the script uses, from the data pool's name. */
export function datasetNameForPool(script: Pick<ScriptDefinition, 'data_sources'>, poolName: string): string {
  const base = poolName.trim().toLowerCase().replace(/[^a-z0-9_-]+/g, '_').replace(/^_+|_+$/g, '') || 'data'
  const taken = new Set((script.data_sources || []).map(source => source.name.trim().toLowerCase()))
  if (!taken.has(base)) return base
  let suffix = 2
  while (taken.has(`${base}_${suffix}`)) suffix++
  return `${base}_${suffix}`
}

/** Why a dataset name cannot be used for a new link, or ''. */
export function linkNameProblem(script: ScriptDefinition, name: string): string {
  const trimmed = name.trim()
  if (!trimmed) return 'Enter a dataset name.'
  if (!/^[\w-]+$/.test(trimmed)) return 'Use letters, digits, - and _ only, so steps can read it as {{data.<name>.<column>}}.'
  if ((script.data_sources || []).some(source => source.name.trim().toLowerCase() === trimmed.toLowerCase())) return `The script already has a dataset named ${trimmed}.`
  if (tableStepNameProblem(script, trimmed)) return `Table steps use ${trimmed} as a live table. Link a live table under this name, or choose another name.`
  return ''
}

/** The columns the script reads from a dataset name: in steps, and by parameters. */
export function datasetReadColumns(script: ScriptDefinition, name: string): string[] {
  const key = name.trim().toLowerCase()
  const columns: string[] = []
  const add = (column: string | undefined) => {
    const trimmed = (column || '').trim()
    if (trimmed && !columns.includes(trimmed)) columns.push(trimmed)
  }
  for (const usage of scriptDataUsage(script)) {
    if (usage.alias.trim().toLowerCase() === key) usage.columns.forEach(add)
  }
  for (const parameter of script.parameters || []) {
    if (parameterReadsDataset(parameter) && (parameter.data_source || '').trim().toLowerCase() === key) add(parameter.column)
  }
  return columns
}

export interface LinkCompatibility {
  /** Columns the script reads that the data pool does not have. */
  missing: string[]
  /** Columns the data pool spells differently: [read, data pool]. */
  caseOnly: Array<[string, string]>
}

/** How well a data pool's columns serve the columns a script reads. Matches exactly, as runs do. */
export function linkCompatibility(read: string[], poolColumns: string[]): LinkCompatibility {
  const have = new Set(poolColumns)
  const missing: string[] = []
  const caseOnly: Array<[string, string]> = []
  for (const column of read) {
    if (have.has(column)) continue
    const other = poolColumns.find(candidate => candidate.toLowerCase() === column.toLowerCase())
    if (other) caseOnly.push([column, other])
    else missing.push(column)
  }
  return { missing, caseOnly }
}

/** A short verdict for a data pool in the picker. */
export function compatibilityLabel(read: string[], compatibility: LinkCompatibility | null): string {
  if (read.length === 0) return ''
  if (!compatibility) return 'Columns not known yet'
  const short = compatibility.missing.length + compatibility.caseOnly.length
  if (short === 0) return 'Has every column this script reads'
  return `Missing ${short} of ${read.length} column${read.length === 1 ? '' : 's'}`
}

/** A data pool row runs read, by the controller's rule. */
const isActiveRow = isActiveDataPoolRow

/**
 * The columns a link reads from a data pool, best known, by the rule runs
 * use: the columns the data pool declares, then the keys its active rows
 * hold. A schema entry alone is not a column, and neither is a key only rows
 * that runs skip carry.
 */
export function dataPoolColumns(pool: Pick<SharedDataPool, 'columns'> | null | undefined, rows: Array<{ data?: Record<string, string>; status?: string }> = []): string[] {
  const columns: string[] = []
  // The controller refuses blank or padded names on a link; it reads the
  // trimmed name, as runs do.
  const add = (column: string) => {
    const trimmed = column.trim()
    if (trimmed && !columns.includes(trimmed)) columns.push(trimmed)
  }
  ;(pool?.columns || []).forEach(add)
  for (const row of rows) if (isActiveRow(row)) Object.keys(row.data || {}).forEach(add)
  return columns
}

/**
 * What a run reads of a data pool's columns, as the controller reports it
 * (GET /data-pools/{id}?run_columns=true), or as far as a preview shows.
 */
export interface RunColumnFacts {
  /** Declared columns, then the other keys active rows carry. */
  columns: string[]
  /** The keys active rows carry: a different spelling is judged against these. */
  row_columns: string[]
  /** Columns, declared or carried, no active row fills. */
  empty_columns: string[]
  active_rows: number
  scanned_rows: number
  /** False when rows past the scan were not read: nothing unseen there is known. */
  complete: boolean
}

/**
 * The run columns of a data pool read: the controller's answer when it gave
 * one, else what the first rows show (complete only when they are every row).
 */
export function runColumnFacts(
  pool: Pick<SharedDataPool, 'columns'>,
  rows: Array<{ data?: Record<string, string>; status?: string }>,
  rowCount: number | null | undefined,
  reported?: Partial<RunColumnFacts> | null,
): RunColumnFacts {
  if (reported && Array.isArray(reported.columns)) {
    return {
      columns: reported.columns,
      row_columns: reported.row_columns || [],
      empty_columns: reported.empty_columns || [],
      active_rows: reported.active_rows ?? 0,
      scanned_rows: reported.scanned_rows ?? 0,
      complete: Boolean(reported.complete),
    }
  }
  const active = rows.filter(isActiveRow)
  const rowColumns = dataPoolColumns({ columns: [] }, active)
  const columns = dataPoolColumns(pool, active)
  const filled = new Set(active.flatMap(row => Object.entries(row.data || {}).filter(([, value]) => String(value ?? '').trim() !== '').map(([key]) => key.trim())))
  return {
    columns,
    row_columns: rowColumns,
    empty_columns: columns.filter(column => !filled.has(column)),
    active_rows: active.length,
    scanned_rows: rows.length,
    complete: typeof rowCount === 'number' && rowCount <= rows.length,
  }
}

export type ReadColumnStatus =
  /** Active rows carry it and some fill it. */
  | { column: string; status: 'present' }
  /** No active row fills it: a run refuses the script. */
  | { column: string; status: 'empty' }
  /** Active rows spell it differently: runs match exactly, so a run refuses the script. */
  | { column: string; status: 'case'; spelled: string }
  /** The data pool has no such column: a run refuses the script. */
  | { column: string; status: 'missing' }
  /** Not in the rows read; later rows may still have it. */
  | { column: string; status: 'unseen'; scanned: number; spelled?: string }
  /** No value in the rows read; later rows may still fill it. */
  | { column: string; status: 'unfilled'; scanned: number }

/**
 * Each column the script reads, by the rules a run applies when a test is
 * created (linkedColumnProblem): no value first, then exact presence, then a
 * different spelling. When the read did not reach every row, only what is
 * certain is said; the rest is "not found in the first N rows".
 */
export function readColumnStatuses(read: string[], facts: RunColumnFacts): ReadColumnStatus[] {
  return read.map((column): ReadColumnStatus => {
    if (facts.empty_columns.includes(column)) {
      return facts.complete ? { column, status: 'empty' } : { column, status: 'unfilled', scanned: facts.scanned_rows }
    }
    if (facts.row_columns.includes(column)) return { column, status: 'present' }
    const spelled = facts.row_columns.find(candidate => candidate.toLowerCase() === column.toLowerCase())
    if (facts.complete) return spelled ? { column, status: 'case', spelled } : { column, status: 'missing' }
    return spelled ? { column, status: 'unseen', scanned: facts.scanned_rows, spelled } : { column, status: 'unseen', scanned: facts.scanned_rows }
  })
}

const firstRows = (count: number) => `the first ${groupThousands(count)} row${count === 1 ? '' : 's'}`

/** What the linked dataset view says about a column the script reads. */
export function readColumnStatusLabel(entry: ReadColumnStatus): string {
  switch (entry.status) {
    case 'present': return 'In the data pool'
    case 'empty': return 'No row has a value'
    case 'case': return `The data pool spells it ${entry.spelled}`
    case 'missing': return 'Missing from the data pool'
    case 'unfilled': return `No value in ${firstRows(entry.scanned)}`
    default: return `Not found in ${firstRows(entry.scanned)}${entry.spelled ? ` (spelled ${entry.spelled} there)` : ''}`
  }
}

/**
 * The note about a column the script reads that no row fills: the same words
 * in the dataset view and beside a parameter. complete: every row was read.
 */
export function unfilledColumnNote(column: string, complete: boolean): string {
  return complete
    ? `No row has a value for ${column} yet. Runs that read it are blocked until rows are filled in.`
    : `None of the rows read so far has a value for ${column}. Runs that read it are blocked if no row has one.`
}

const noColumnNote = (column: string) => `The data pool has no column ${column}, which this script reads.`
const spelledNote = (column: string, spelled: string) => `The script reads ${column}; the data pool spells it ${spelled}.`

/**
 * What a run will refuse about the columns the script reads, as the
 * controller would: only certain answers, only for the columns a run checks
 * (runRead, from linkRunReadColumns), and none when the data pool has no
 * active rows (a run refuses that first; the link dialog still names a
 * column such a data pool lacks, see linkColumnProblems).
 */
export function refusedReadColumns(statuses: ReadColumnStatus[], facts: RunColumnFacts, runRead: string[]): string[] {
  if (facts.active_rows === 0) return []
  return statuses.flatMap(entry => {
    if (!runRead.includes(entry.column)) return []
    if (entry.status === 'missing') return [noColumnNote(entry.column)]
    if (entry.status === 'case') return [spelledNote(entry.column, entry.spelled)]
    if (entry.status === 'empty') return [`No row of the data pool has a value for ${entry.column}, which this script reads.`]
    return []
  })
}

/**
 * What the link dialog says about the columns the script reads (runRead)
 * once it has read the chosen data pool, and what stops a dataset from
 * keeping its name over it (Replace, Change): what a run refuses and, for a
 * data pool with no active rows, each column it does not have. A run refuses
 * such a data pool for its rows before it judges a column, but adding rows
 * would not supply a column the data pool never declared. Only certain
 * answers: nothing when the read stopped before the last row.
 */
export function linkColumnProblems(runRead: string[], facts: RunColumnFacts): string[] {
  const statuses = readColumnStatuses(runRead, facts)
  if (facts.active_rows > 0) return refusedReadColumns(statuses, facts, runRead)
  // With no active row, the data pool's columns are the ones it declares.
  return statuses.flatMap(entry => {
    if (entry.status !== 'missing') return []
    const spelled = facts.columns.find(candidate => candidate.toLowerCase() === entry.column.toLowerCase())
    return [spelled ? spelledNote(entry.column, spelled) : noColumnNote(entry.column)]
  })
}

/**
 * The link dialog's verdict for a data pool in its list. Before the data pool
 * is read, from the columns it declares. Once it is chosen and read, from
 * what a run reads of it (the columns it declares and the keys its active
 * rows carry), so the row says "Missing" exactly when linkColumnProblems
 * names a column it lacks; a read that stopped before the last row and did
 * not find a column leaves it unknown, as rows past it may carry it.
 */
export function linkPickerVerdict(read: string[], pool: Pick<SharedDataPool, 'columns'>, facts: RunColumnFacts | null): string {
  if (!facts) {
    const declared = dataPoolColumns(pool)
    return compatibilityLabel(read, declared.length ? linkCompatibility(read, declared) : null)
  }
  const compatibility = linkCompatibility(read, facts.columns)
  const short = compatibility.missing.length + compatibility.caseOnly.length
  return compatibilityLabel(read, short > 0 && !facts.complete ? null : compatibility)
}

// The controller's data reference pattern (pkg/dsl/data_references.go), with
// Go's \s and \w spelled out.
const RUN_DATA_REFERENCE = /\{\{[ \t\n\f\r]*data\.([A-Za-z0-9_-]+)\.([A-Za-z0-9_-]+)[ \t\n\f\r]*\}\}/g

/**
 * The columns a run checks for a dataset name, exactly as the controller
 * reads them (dsl.ScriptDataReferences ColumnSpellings): {{data.<name>.<col>}}
 * in the config, steps and parameters (never in datasets' own content), and
 * the column of each dataset-backed parameter (file, list, or omitted type
 * without inline values) that reads the name.
 */
export function linkRunReadColumns(script: ScriptDefinition, name: string): string[] {
  const key = name.trim().toLowerCase()
  const columns: string[] = []
  const add = (column: string | undefined) => {
    const trimmed = (column || '').trim()
    if (trimmed && !columns.includes(trimmed)) columns.push(trimmed)
  }
  const scanned = JSON.stringify({ config: script.config, init: script.init, actions: script.actions, teardown: script.teardown, parameters: script.parameters })
  for (const match of scanned.matchAll(RUN_DATA_REFERENCE)) {
    if (match[1].toLowerCase() === key) add(match[2])
  }
  for (const parameter of script.parameters || []) {
    if (parameterReadsDataset(parameter) && (parameter.data_source || '').trim().toLowerCase() === key) add(parameter.column)
  }
  return columns
}

export type LinkedDatasetState =
  | { kind: 'unresolved' }
  | { kind: 'loading' }
  | { kind: 'failed'; message: string }
  | { kind: 'missing' }
  | { kind: 'archived'; pool: SharedDataPool }
  | { kind: 'empty'; pool: SharedDataPool }
  | { kind: 'ready'; pool: SharedDataPool }

/** The link's state from what the editor knows about its data pool. */
export function linkedDatasetState(
  source: ScriptDataSource,
  lookup: { loading: boolean; error: string; pool: SharedDataPool | null; rowCount: number | null; loaded: boolean; preview?: Array<{ status?: string }>; facts?: RunColumnFacts | null },
): LinkedDatasetState {
  const poolId = (source.pool_id || '').trim()
  if (!poolId) return { kind: 'unresolved' }
  // Only an answer about this link's own data pool describes it.
  if (lookup.pool && lookup.pool.id === poolId) {
    if (lookup.pool.archived_at) return { kind: 'archived', pool: lookup.pool }
    if (lookup.rowCount === 0) return { kind: 'empty', pool: lookup.pool }
    // Every stored row was read, and runs skip all of them.
    if (lookup.facts?.complete && lookup.facts.active_rows === 0) return { kind: 'empty', pool: lookup.pool }
    // Every stored row is in the preview, and runs skip all of them.
    const preview = lookup.preview || []
    if (lookup.rowCount !== null && preview.length > 0 && lookup.rowCount <= preview.length && preview.every(row => !isActiveRow(row))) {
      return { kind: 'empty', pool: lookup.pool }
    }
    return { kind: 'ready', pool: lookup.pool }
  }
  if (lookup.error) return { kind: 'failed', message: lookup.error }
  if (lookup.loading || !lookup.loaded) return { kind: 'loading' }
  return { kind: 'missing' }
}

export interface LinkRefresh {
  /** Columns the data pool has that the link does not list. */
  added: string[]
  /** Columns the link lists that the data pool no longer has. */
  removed: string[]
  /** The data pool's name, when it changed since the link was saved. */
  renamed: string
  /** The link's columns after a refresh. */
  columns: string[]
}

/**
 * What the saved link no longer matches about its data pool, from what a run
 * reads of its columns. A saved column the read did not find is dropped only
 * when the read reached every row and the data pool has active rows; with no
 * active row, nothing is known about its columns and the link keeps its own.
 */
export function linkRefresh(source: ScriptDataSource, pool: Pick<SharedDataPool, 'name'>, facts: RunColumnFacts): LinkRefresh {
  const saved = source.columns || []
  const known = facts.columns
  const added = known.filter(column => !saved.includes(column))
  const unseen = saved.filter(column => !known.includes(column))
  const certain = facts.complete && facts.active_rows > 0
  const removed = certain ? unseen : []
  const columns = certain ? [...known] : [...known, ...unseen]
  const renamed = pool.name && pool.name !== (source.pool_name || '') ? pool.name : ''
  return { added, removed, renamed, columns }
}

/**
 * The columns steps can read from a link, from a read of its data pool: what
 * "Update link" would save, so a column added in Test data autocompletes and
 * one removed stops, before the link is updated.
 */
export function linkedSourceColumns(source: ScriptDataSource, read: { pool: Pick<SharedDataPool, 'name'>; facts: RunColumnFacts }): string[] {
  return linkRefresh(source, read.pool, read.facts).columns
}

/** The nav subtitle of a linked dataset. */
export function linkedDatasetSubtitle(source: ScriptDataSource, parameterCount: number): string {
  const name = (source.pool_name || '').trim()
  const link = (source.pool_id || '').trim() ? `Data pool ${name || 'link'}` : 'Data pool to choose again'
  return parameterCount > 0 ? `${link} · ${parameterCount} parameter${parameterCount === 1 ? '' : 's'}` : link
}

/** How a parameter's data source picker names a dataset: a link names its data pool. */
export function linkedSourceLabel(source: Pick<ScriptDataSource, 'name' | 'type' | 'pool_name'>): string {
  if ((source.type || '').trim().toLowerCase() === 'live_table') return `${source.name} (live table)`
  return isLinkedDataset(source) ? `${source.name} (data pool ${source.pool_name || 'to choose again'})` : source.name
}
