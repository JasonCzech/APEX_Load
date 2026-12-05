import type { ScriptDataSource } from '../types/scripts'
import { isLinkedDataset } from './linkedDatasetModel'

/**
 * What this editor changed in shared test data while the script edit is not
 * saved yet: data pools it created (Move rows) and columns it added. Shared
 * data changes at once; the script change waits for Save. Nothing here is
 * ever deleted automatically: after an undo or a discard the author is
 * offered to delete a data pool, only when it is safe (deleteOfferProblem).
 */
export interface LedgerPool {
  poolId: string
  name: string
  /** The data pool as it was right after this editor filled it. */
  updatedAt: string
  rowCount: number
  /** The rows' revision the controller reported then, when it did. */
  revision?: string
  /**
   * A create whose answer never came, noted before it could be read back: the
   * next editor reads it back by this id first, and only then knows its
   * baseline (the data pool as created, with no rows).
   */
  unverified?: boolean
  /** When an unverified note was made (ms): one not found is checked again for a while, then let go. */
  notedAt?: number
  /** The data pool's columns then, when known: an import that only rewrote them moves neither updated_at nor the rows revision. */
  columns?: string[]
  /**
   * An import into it answered with how many rows it stored, but whether it
   * is as that import left it is not known yet (the read after it failed):
   * those rows. Read back, it is taken as the import left it only with
   * exactly that signature; until then it is not offered for deletion. An
   * import whose answer was lost is never recorded so: its data pool keeps
   * the as-created baseline, never offered once rows exist.
   */
  importUnknown?: number
}

export interface LedgerColumn {
  poolId: string
  poolName: string
  column: string
}

export interface SessionLedger {
  /** The script edit these belong to (project and script id); another starts empty. */
  scope: string
  pools: LedgerPool[]
  columns: LedgerColumn[]
}

export const emptyLedger = (scope: string): SessionLedger => ({ scope, pools: [], columns: [] })

/** The ledger for scope: the one held when it is for that scope, else an empty one. */
export function ledgerFor(ledger: SessionLedger, scope: string): SessionLedger {
  return ledger.scope === scope ? ledger : emptyLedger(scope)
}

export function recordCreatedPool(ledger: SessionLedger, pool: LedgerPool): SessionLedger {
  return { ...ledger, pools: [...ledger.pools.filter(entry => entry.poolId !== pool.poolId), pool] }
}

export function recordAddedColumn(ledger: SessionLedger, column: LedgerColumn): SessionLedger {
  const same = (entry: LedgerColumn) => entry.poolId === column.poolId && entry.column === column.column
  return ledger.columns.some(same) ? ledger : { ...ledger, columns: [...ledger.columns, column] }
}

/** Forgets a data pool (deleted, or the author chose to keep it). */
export function forgetPool(ledger: SessionLedger, poolId: string): SessionLedger {
  return { ...ledger, pools: ledger.pools.filter(entry => entry.poolId !== poolId) }
}

const listNames = (names: string[]) => names.length <= 1 ? names.join('') : `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`

/**
 * The note the leave prompt adds while the ledger holds anything: shared data
 * this editor changed stays as it is whether the script is saved or not.
 */
export function ledgerLeaveNote(ledger: SessionLedger): string {
  const notes: string[] = []
  if (ledger.pools.length > 0) {
    const names = ledger.pools.map(pool => pool.name)
    notes.push(`The data pool${names.length === 1 ? '' : 's'} ${listNames(names)} you created ${names.length === 1 ? 'stays' : 'stay'} in Test data either way.`)
  }
  for (const [poolName, columns] of groupColumns(ledger.columns)) {
    notes.push(`The column${columns.length === 1 ? '' : 's'} ${listNames(columns)} you added to ${poolName} ${columns.length === 1 ? 'stays' : 'stay'} either way.`)
  }
  return notes.join(' ')
}

function groupColumns(columns: LedgerColumn[]): Map<string, string[]> {
  const grouped = new Map<string, string[]>()
  for (const entry of columns) grouped.set(entry.poolName, [...(grouped.get(entry.poolName) || []), entry.column])
  return grouped
}

/** Whether the current script links the data pool. */
export function scriptLinksPool(sources: ScriptDataSource[] | undefined, poolId: string): boolean {
  return (sources || []).some(source => (isLinkedDataset(source) || (source.type || '').trim().toLowerCase() === 'live_table') && (source.pool_id || '').trim() === poolId)
}

/**
 * Whether a link differs from the saved script: no saved dataset of that
 * name, or the saved one is not a link to the same data pool.
 */
export function linkNotSaved(source: ScriptDataSource, saved: ScriptDataSource[] | undefined): boolean {
  if (!isLinkedDataset(source)) return false
  const key = source.name.trim().toLowerCase()
  const before = (saved || []).find(candidate => candidate.name.trim().toLowerCase() === key)
  return !before || !isLinkedDataset(before) || (before.pool_id || '').trim() !== (source.pool_id || '').trim()
}

/** The data pools the ledger holds that the current script no longer links: after an undo or a discard. */
export function unlinkedLedgerPools(ledger: SessionLedger, sources: ScriptDataSource[] | undefined): LedgerPool[] {
  return ledger.pools.filter(pool => !scriptLinksPool(sources, pool.poolId))
}

/** What the ledger keeps after a save: what the saved script now links is no longer pending. */
export function ledgerAfterSave(ledger: SessionLedger, saved: ScriptDataSource[] | undefined): SessionLedger {
  return {
    ...ledger,
    pools: ledger.pools.filter(pool => !scriptLinksPool(saved, pool.poolId)),
    columns: ledger.columns.filter(column => !scriptLinksPool(saved, column.poolId)),
  }
}

// The notes handed to a later editor live in a module of their own, so the
// sign-in shell can scope them to the user without loading the ledger.
export { clearPoolSessionNotes, discardedChangeMessage, forgetOrphanedPool, holdAdoptedPools, noteOrphanedPool, orphanedMoveMessage, poolSessionGeneration, releaseOrphanedPools, setPoolSessionOwner, takeOrphanedPools, withPools } from './poolSessionOrphans'

/** The datasets of the script as last saved, from the saved document (its JSON). */
export function savedScriptDataSources(savedJson: string): ScriptDataSource[] {
  try {
    const parsed = JSON.parse(savedJson || 'null') as { data_sources?: unknown; script?: { data_sources?: unknown } } | null
    const sources = parsed?.data_sources ?? parsed?.script?.data_sources
    return Array.isArray(sources) ? sources as ScriptDataSource[] : []
  } catch {
    return []
  }
}
