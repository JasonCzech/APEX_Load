import type { SharedDataPool } from '../types/dataPools'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { scriptDataUsage, usesTableSteps } from './scriptDataUsageModel'

/** The DSL type of a dataset whose rows come from a project data pool. */
export const DATA_POOL_LINK_TYPE = 'data_pool'

/** A dataset that links a project data pool instead of holding rows. */
export function isLinkedDataset(source: Pick<ScriptDataSource, 'type'> | null | undefined): boolean {
  return (source?.type || '').trim().toLowerCase() === DATA_POOL_LINK_TYPE
}

/** Row statuses runs skip, as the controller decides: any other status is active. */
const INACTIVE_ROW_STATUSES = new Set(['consumed', 'used', 'disabled', 'inactive', 'exhausted'])

/** Whether runs read this data pool row. Mirrors the controller's isActiveDataPoolRowStatus. */
export function isActiveDataPoolRow(row: { status?: string }): boolean {
  return !INACTIVE_ROW_STATUSES.has((row.status || '').trim().toLowerCase())
}

/** Whether the dataset at an index is still the one an action started from. */
export function sameDataset(a: ScriptDataSource | undefined, b: ScriptDataSource | undefined): boolean {
  if (!a || !b) return false
  return a.name.trim().toLowerCase() === b.name.trim().toLowerCase()
    && (a.type || '').trim().toLowerCase() === (b.type || '').trim().toLowerCase()
    && (a.pool_id || '') === (b.pool_id || '')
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
    return `Table steps use ${name.trim()} as a live table, which a scenario supplies. A data pool cannot stand in for it.`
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
  if (tableStepNameProblem(script, trimmed)) return `Table steps use ${trimmed} as a live table, which a scenario supplies. Choose another name.`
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
    if ((parameter.data_source || '').trim().toLowerCase() === key) add(parameter.column)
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

/** The columns a data pool's rows carry, best known: its column order, then any keys the rows hold. */
export function dataPoolColumns(pool: Pick<SharedDataPool, 'columns' | 'schema'> | null | undefined, rows: Array<{ data?: Record<string, string> }> = []): string[] {
  const columns: string[] = []
  // The controller refuses blank or padded names on a link; it reads the
  // trimmed name, as runs do.
  const add = (column: string) => {
    const trimmed = column.trim()
    if (trimmed && !columns.includes(trimmed)) columns.push(trimmed)
  }
  ;(pool?.columns || []).forEach(add)
  Object.keys(pool?.schema || {}).sort().forEach(add)
  for (const row of rows) Object.keys(row.data || {}).forEach(add)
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
  lookup: { loading: boolean; error: string; pool: SharedDataPool | null; rowCount: number | null; loaded: boolean; preview?: Array<{ status?: string }> },
): LinkedDatasetState {
  const poolId = (source.pool_id || '').trim()
  if (!poolId) return { kind: 'unresolved' }
  // Only an answer about this link's own data pool describes it.
  if (lookup.pool && lookup.pool.id === poolId) {
    if (lookup.pool.archived_at) return { kind: 'archived', pool: lookup.pool }
    if (lookup.rowCount === 0) return { kind: 'empty', pool: lookup.pool }
    // Every stored row is in the preview, and runs skip all of them.
    const preview = lookup.preview || []
    if (lookup.rowCount !== null && preview.length > 0 && lookup.rowCount <= preview.length && preview.every(row => !isActiveDataPoolRow(row))) {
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
  /** Columns the link lists that the data pool's column list no longer has. */
  removed: string[]
  /** The data pool's name, when it changed since the link was saved. */
  renamed: string
  /** The link's columns after a refresh. */
  columns: string[]
}

/**
 * What the saved link no longer matches about its data pool. Without the data
 * pool's own column list, only the first rows are known, so columns are added
 * but never dropped.
 */
export function linkRefresh(source: ScriptDataSource, pool: Pick<SharedDataPool, 'name' | 'columns'>, knownColumns: string[]): LinkRefresh {
  const saved = source.columns || []
  const hasColumnList = (pool.columns || []).some(column => column.trim())
  const added = knownColumns.filter(column => !saved.includes(column))
  const removed = hasColumnList ? saved.filter(column => !knownColumns.includes(column)) : []
  const columns = hasColumnList ? [...knownColumns] : [...saved, ...added]
  const renamed = pool.name && pool.name !== (source.pool_name || '') ? pool.name : ''
  return { added, removed, renamed, columns }
}

/** The nav subtitle of a linked dataset. */
export function linkedDatasetSubtitle(source: ScriptDataSource, parameterCount: number): string {
  const name = (source.pool_name || '').trim()
  const link = (source.pool_id || '').trim() ? `Data pool ${name || 'link'}` : 'Data pool to choose again'
  return parameterCount > 0 ? `${link} · ${parameterCount} parameter${parameterCount === 1 ? '' : 's'}` : link
}

/** How a parameter's data source picker names a dataset: a link names its data pool. */
export function linkedSourceLabel(source: Pick<ScriptDataSource, 'name' | 'type' | 'pool_name'>): string {
  return isLinkedDataset(source) ? `${source.name} (data pool ${source.pool_name || 'to choose again'})` : source.name
}
