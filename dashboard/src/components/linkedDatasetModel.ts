import type { SharedDataPool } from '../types/dataPools'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { scriptDataUsage, usesTableSteps } from './scriptDataUsageModel'

/** The DSL type of a dataset whose rows come from a project data pool. */
export const DATA_POOL_LINK_TYPE = 'data_pool'

/** A dataset that links a project data pool instead of holding rows. */
export function isLinkedDataset(source: Pick<ScriptDataSource, 'type'> | null | undefined): boolean {
  return (source?.type || '').trim().toLowerCase() === DATA_POOL_LINK_TYPE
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
  if (scriptDataUsage(script).some(usage => usage.alias.trim().toLowerCase() === trimmed.toLowerCase() && usesTableSteps(usage))) {
    return `Table steps use ${trimmed} as a live table, which a scenario supplies. Choose another name.`
  }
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
    if (lookup.rowCount !== null && preview.length > 0 && lookup.rowCount <= preview.length && preview.every(row => (row.status || 'active') !== 'active')) {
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
