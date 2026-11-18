import type { ReplayPreflight, ReplayPreflightCheck, ScriptDefinition } from '../types/scripts'
import { isLinkedDataset } from './linkedDatasetModel'
import { groupThousands } from '../utils/numberFormat'

/** The id prefix of a preflight's account of one linked dataset, as the controller words it. */
export const LINKED_DATA_POOL_CHECK_PREFIX = 'linked-data-pool:'

/** Whether a preflight check says which data pool rows a linked dataset reads. */
export function isLinkedDataPoolCheck(check: Pick<ReplayPreflightCheck, 'id'>): boolean {
  return check.id.startsWith(LINKED_DATA_POOL_CHECK_PREFIX)
}

/** The check id for a dataset, as the controller forms it: the prefix and the dataset's stored name. */
export function linkedDataPoolCheckId(storedName: string): string {
  return `${LINKED_DATA_POOL_CHECK_PREFIX}${storedName}`
}

/** What the editor read of one linked data pool for a replay. */
export interface LinkedReplayPool {
  name: string
  archived: boolean
  /** The rows a run reads (rows runs skip left out); null when the controller did not say. */
  activeRows: number | null
}

/**
 * The editor's reads of the linked data pools, by id: null for one that is
 * not in this project (or not visible). An id with no entry could not be read
 * and is left to the controller to judge.
 */
export type LinkedReplayPools = ReadonlyMap<string, LinkedReplayPool | null>

export type LinkedReplayReadState = 'ready' | 'unresolved' | 'missing' | 'archived' | 'empty'

/** What a replay reads for one linked dataset. */
export interface LinkedReplayRead {
  dataset: string
  /** The dataset's name as the script stores it, untrimmed: how the controller quotes it. */
  storedName: string
  poolName: string
  /** The rows a run reads; null when unknown. */
  rowCount: number | null
  random: boolean
  state: LinkedReplayReadState
}

/** The distinct data pool ids the script's links name. */
export function linkedReplayPoolIds(script: Pick<ScriptDefinition, 'data_sources'>): string[] {
  return [...new Set((script.data_sources || []).filter(isLinkedDataset).map(source => (source.pool_id || '').trim()).filter(Boolean))].sort()
}

/**
 * The rows a replay reads for each linked dataset of the script. Without the
 * data pool reads (not loaded yet), only a link to choose again is known.
 */
export function linkedReplayReads(script: Pick<ScriptDefinition, 'data_sources'>, pools?: LinkedReplayPools): LinkedReplayRead[] {
  return (script.data_sources || []).filter(isLinkedDataset).flatMap((source): LinkedReplayRead[] => {
    const storedName = source.name || ''
    const dataset = storedName.trim() || 'unnamed'
    const poolId = (source.pool_id || '').trim()
    const random = (source.strategy || '').trim().toLowerCase() === 'random'
    const named = (source.pool_name || '').trim()
    if (!poolId) return [{ dataset, storedName, poolName: named, rowCount: null, random, state: 'unresolved' }]
    if (!pools || !pools.has(poolId)) return []
    const pool = pools.get(poolId)
    if (!pool) return [{ dataset, storedName, poolName: named, rowCount: null, random, state: 'missing' }]
    const state: LinkedReplayReadState = pool.archived ? 'archived' : pool.activeRows === 0 ? 'empty' : 'ready'
    return [{ dataset, storedName, poolName: pool.name || named, rowCount: pool.activeRows, random, state }]
  })
}

/** Where a read stops a replay from starting, worded as the controller refuses it. */
export function linkedReplayReadProblem(read: LinkedReplayRead): string {
  switch (read.state) {
    case 'unresolved': return `Data source ${read.dataset} links a data pool that must be chosen again.`
    case 'missing': return `Data source ${read.dataset} links a data pool that is not in this project; choose another data pool.`
    case 'archived': return `Data source ${read.dataset} links the data pool ${read.poolName}, which is archived.`
    case 'empty': return `Data source ${read.dataset} links the data pool ${read.poolName}, which has no active rows.`
    default: return ''
  }
}

/** Which rows a ready read takes: "data pool Customer accounts, 1,204 rows, first row for a single iteration". */
export function linkedReplayReadDetail(read: LinkedReplayRead): string {
  const rows = read.rowCount === null ? '' : `, ${groupThousands(read.rowCount)} row${read.rowCount === 1 ? '' : 's'}`
  return `Data pool ${read.poolName}${rows}, ${read.random ? 'a random row' : 'first row'} for a single iteration.`
}

/**
 * The preflight's checks for the linked datasets, before a replay starts: one
 * per link, saying which data pool and rows it reads, or why it cannot. Ids
 * and labels match the controller's, so its verdict replaces these.
 */
export function linkedDataPoolReplayChecks(reads: readonly LinkedReplayRead[]): ReplayPreflightCheck[] {
  return reads.map(read => ({
    id: linkedDataPoolCheckId(read.storedName),
    label: `Data pool for "${read.storedName}"`,
    status: read.state === 'ready' ? 'pass' : 'fail',
    detail: read.state === 'ready' ? linkedReplayReadDetail(read) : linkedReplayReadProblem(read),
  }))
}

/**
 * A stored preflight (a validation's, a run's) without its verdicts on the
 * linked datasets the editor has read again since it answered, so the
 * editor's newer read of each stands until the next Recheck: a data pool
 * archived, restored, emptied or refilled meanwhile is neither refused nor
 * passed from the older answer. Reads are the editor's newer ones; a dataset
 * it could not read keeps the controller's verdict.
 *
 * A refused link's check goes with the issue the controller listed for it
 * (worded as the check's detail), and the data source check and the verdict
 * then say what is left. The controller still judges when a replay starts.
 */
export function withoutRereadLinkedDataPoolChecks(preflight: ReplayPreflight, reads: readonly LinkedReplayRead[]): ReplayPreflight {
  const reread = new Set(reads.map(read => linkedDataPoolCheckId(read.storedName)))
  const stored = preflight.checks || []
  const dropped = stored.filter(check => reread.has(check.id))
  if (dropped.length === 0) return preflight
  const kept = stored.filter(check => !reread.has(check.id))
  const refusals = new Set(dropped.filter(check => check.status === 'fail' && check.detail).map(check => check.detail || ''))
  if (refusals.size === 0) return { ...preflight, checks: kept }
  const issues = (preflight.issues || []).filter(issue => !refusals.has(issue))
  const dataIssues = (preflight.data_source_issues || []).filter(issue => !refusals.has(issue))
  // The data source check failed for these issues too; it says what is left, as the controller words it.
  const sources = preflight.data_source_count
  const checks = kept.map(check => {
    if (check.id !== 'data_sources' || check.status !== 'fail') return check
    if (dataIssues.length > 0) return { ...check, detail: dataIssues.join('; ') }
    return { ...check, status: sources > 0 ? 'warn' : 'pass', detail: sources > 0 ? `${sources} data source${sources === 1 ? '' : 's'} ready` : 'No data sources configured.' }
  })
  // Valid again only when nothing else the preflight lists refuses the start.
  const refused = issues.length > 0 || dataIssues.length > 0 || (preflight.blocking_variables || []).length > 0 || checks.some(check => check.status === 'fail')
  return {
    ...preflight,
    valid: preflight.valid || !refused,
    checks,
    ...(preflight.issues ? { issues } : {}),
    ...(preflight.data_source_issues ? { data_source_issues: dataIssues } : {}),
  }
}

/**
 * Adds the editor's linked data pool checks to whichever preflight is shown:
 * one per linked dataset the preflight does not account for already. The
 * controller's own check for a dataset (same id: it reports one for every
 * link it judges, refused ones included) keeps its verdict. Its detail stays
 * as the controller wrote it, except that a passing check of a dataset the
 * editor read as ready leads with the editor's detail (the data pool, its row
 * count, and the row a single iteration takes), which validation's generic
 * pass does not say. A failing check added here also refuses the start.
 */
export function withLinkedDataPoolChecks(preflight: ReplayPreflight, reads: readonly LinkedReplayRead[]): ReplayPreflight {
  const byId = new Map(reads.map(read => [linkedDataPoolCheckId(read.storedName), read]))
  const present = new Set((preflight.checks || []).map(check => check.id))
  const added = reads.filter(read => !present.has(linkedDataPoolCheckId(read.storedName)))
  let detailed = false
  const checks = (preflight.checks || []).map(check => {
    const read = byId.get(check.id)
    if (!read || read.state !== 'ready' || check.status !== 'pass') return check
    const lead = linkedReplayReadDetail(read)
    const detail = check.detail || ''
    // A preflight this already ran through keeps its detail.
    if (detail.startsWith(lead)) return check
    detailed = true
    return { ...check, detail: detail ? `${lead} ${detail}` : lead }
  })
  if (added.length === 0 && !detailed) return preflight
  const known = new Set(preflight.data_source_issues || [])
  const problems = added.filter(read => read.state !== 'ready').map(linkedReplayReadProblem).filter(problem => !known.has(problem))
  return {
    ...preflight,
    valid: preflight.valid && problems.length === 0,
    checks: [...checks, ...linkedDataPoolReplayChecks(added).map(check => ({ ...check, detail: check.detail || '' }))],
    ...(problems.length > 0 ? { data_source_issues: [...(preflight.data_source_issues || []), ...problems] } : {}),
  }
}
