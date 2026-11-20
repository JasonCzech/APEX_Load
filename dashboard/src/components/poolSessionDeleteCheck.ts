import type { DataPoolExpectation } from '../hooks/api/useScriptApi'
import type { SharedDataPool } from '../types/dataPools'
import type { SharedAssetUsage, SharedAssetUsageKind } from '../types/sharedAssets'
import { getErrorMessage } from '../utils/errorUtils'
import type { LedgerPool } from './scriptPoolSessionLedger'
import { confirmAction } from './ux/confirmAction'
import { groupThousands } from '../utils/numberFormat'

// Loaded only when a data pool an edit created may be deleted again: the one
// rule every such delete follows (the editor's offers and the Move rows dialog).

/** A new data pool's rows revision: it starts at 0, and every change to its rows advances it. */
export const CREATED_ROWS_REVISION = '0'

/**
 * The baseline of a data pool this attempt created, read back by its id: the
 * data pool as created. The create sends no rows, so rows found there are
 * someone else's; and a new data pool's updated_at equals its created_at, so
 * any edit of it since (a rename, its columns) shows. Either way it is never
 * offered for deletion while it differs.
 */
export function createdBaseline(pool: Pick<SharedDataPool, 'id' | 'name' | 'created_at' | 'columns'>, sentColumns?: string[]): LedgerPool {
  // The columns the create sent, when known: the read-back's may have been changed since.
  return { poolId: pool.id, name: pool.name, updatedAt: pool.created_at, rowCount: 0, revision: CREATED_ROWS_REVISION, columns: sentColumns ?? pool.columns ?? [] }
}

/** The same column list, in order, name for name; a baseline without one does not compare. */
export function sameColumns(current: string[] | undefined, expected: string[] | undefined): boolean {
  if (expected === undefined) return true
  const now = current || []
  return now.length === expected.length && now.every((column, at) => column === expected[at])
}

/** One import into a new data pool advances its rows revision once: from 0 to 1. */
export const IMPORTED_ROWS_REVISION = '1'

/** A data pool as read now: its rows and rows revision. */
export interface ReadPool {
  pool: SharedDataPool
  rows: number
  revision?: string
}

/** Not edited since it was created: its edit token and the columns the create sent. */
export const untouched = (read: ReadPool, entry: LedgerPool) => !read.pool.archived_at && read.pool.updated_at === entry.updatedAt && sameColumns(read.pool.columns, entry.columns)

/**
 * After an import whose outcome is not known: landed (one write since it was
 * created, of what the import sent, and nothing else changed), still as
 * created, or changed. Landed is only ever inferred when the import may have
 * written (mayHaveLanded): never after a refusal, whose signature someone
 * else's single write could share.
 */
export function importOutcome(read: ReadPool, entry: LedgerPool, mayHaveLanded: boolean, expectedRows: number): 'landed' | 'created' | 'changed' {
  if (!untouched(read, entry)) return 'changed'
  if (read.rows === 0 && read.revision === CREATED_ROWS_REVISION) return 'created'
  return mayHaveLanded && expectedRows > 0 && read.rows === expectedRows && read.revision === IMPORTED_ROWS_REVISION ? 'landed' : 'changed'
}

/** What the controller checks, under its lock, before a write to a data pool as the edit left it. */
export const expectationOf = (entry: LedgerPool): DataPoolExpectation => ({ ifUpdatedAt: entry.updatedAt || undefined, ifRowsRevision: entry.revision, ifColumns: entry.columns })

/** How long a handed-over create not found yet is checked again before it is let go: its create may still finish. */
export const UNVERIFIED_GRACE_MS = 10 * 60 * 1000

/** Why a data pool created empty, that holds rows now, is not offered. */
export const ROWS_ADDED_PROBLEM = 'Someone added rows to it since it was created: it is no longer yours to delete here.'
/** Why a data pool edited since (renamed, columns, rows, archived) is not offered. */
export const CHANGED_PROBLEM = 'It changed since you created it.'
const ARCHIVED_PROBLEM = 'It was archived since.'
/** Whether a problem says the data pool is not as it was left (rather than used now, or not checked). */
export const isChangedProblem = (problem: string) => problem === ROWS_ADDED_PROBLEM || problem === CHANGED_PROBLEM || problem === ARCHIVED_PROBLEM

/**
 * Why deleting a data pool an edit created is not offered, or '' when it may
 * be: something uses it (a scenario binds it, a script links it), or it is
 * not exactly as the edit left it (renamed, columns changed, rows added,
 * removed or edited), or it is gone. Without a rows revision from then, a
 * cell edit could not be told apart, so it is not offered.
 */
export function deleteOfferProblem(
  entry: LedgerPool,
  current: { pool: Pick<SharedDataPool, 'updated_at' | 'archived_at' | 'columns'> | null; rowCount: number | null; revision?: string },
  usage: Pick<SharedAssetUsage, 'data_pools' | 'data_pool_scripts'> | null,
): string {
  if (!current.pool) return 'It no longer exists.'
  if (!usage) return 'What uses it could not be checked.'
  const scenarios = usage.data_pools?.[entry.poolId] || []
  const scripts = usage.data_pool_scripts?.[entry.poolId] || []
  if (scenarios.length > 0 || scripts.length > 0) return 'Something uses it now: a scenario binds it, or a script links it.'
  if (current.pool.archived_at) return ARCHIVED_PROBLEM
  if (entry.rowCount === 0 && (current.rowCount ?? 0) > 0) return ROWS_ADDED_PROBLEM
  if (!entry.revision || !current.revision) return 'Whether its rows changed since you created it could not be checked.'
  const columnsChanged = !sameColumns(current.pool.columns, entry.columns)
  if (current.pool.updated_at !== entry.updatedAt || current.rowCount !== entry.rowCount || entry.revision !== current.revision || columnsChanged) return CHANGED_PROBLEM
  return ''
}

type PoolReader = (id: string, page: { limit: number }) => Promise<{ data_pool: SharedDataPool; total?: number; count?: number; revision?: string }>
type UsageReader = (projectId: string, include: SharedAssetUsageKind[]) => Promise<SharedAssetUsage>

export interface DeleteCheck {
  state: 'ready' | 'kept' | 'failed'
  problem: string
  /** An unverified entry, read back: its baseline from now on (the data pool as created). */
  resolved?: LedgerPool
}

/** Whether deleting a data pool an edit created is offered: checked against the controller now. */
export async function checkDeleteOffer(entry: LedgerPool, projectId: string, getDataPool: PoolReader, getSharedAssetUsage: UsageReader): Promise<DeleteCheck> {
  let current: Parameters<typeof deleteOfferProblem>[1]
  let baseline = entry
  let resolved: LedgerPool | undefined
  try {
    const detail = await getDataPool(entry.poolId, { limit: 1 })
    current = { pool: detail.data_pool, rowCount: detail.total ?? detail.count ?? null, revision: detail.revision }
    // A create whose answer never came, read back by its id: it was created, empty.
    if (entry.unverified) baseline = resolved = createdBaseline(detail.data_pool, entry.columns)
    // An import whose outcome was not known: landed only with exactly its signature, else as created (compared below).
    if (entry.importUnknown !== undefined) {
      const { importUnknown: expectedRows, ...asCreated } = entry
      const landed = importOutcome({ pool: detail.data_pool, rows: current.rowCount ?? 0, revision: detail.revision }, asCreated, true, expectedRows) === 'landed'
      baseline = resolved = landed ? { ...asCreated, rowCount: expectedRows, revision: IMPORTED_ROWS_REVISION } : asCreated
    }
  } catch (error) {
    if ((error as { status?: unknown })?.status === 404) {
      // A create not found yet may still finish: checked again (on retry, or by the next editor) for a while.
      if (entry.unverified && Date.now() - (entry.notedAt ?? 0) < UNVERIFIED_GRACE_MS) return { state: 'failed', problem: 'It was not found yet: its create may still finish. Check again in a moment.' }
      return { state: 'kept', problem: entry.unverified ? 'It was not found: it was not created.' : 'It no longer exists.' }
    }
    return { state: 'failed', problem: `Whether it can be deleted could not be checked: ${getErrorMessage(error, 'try again')}` }
  }
  let usage: Parameters<typeof deleteOfferProblem>[2]
  try {
    usage = await getSharedAssetUsage(projectId, ['data_pools'])
  } catch (error) {
    return { state: 'failed', problem: `What uses it could not be checked: ${getErrorMessage(error, 'try again')}`, resolved }
  }
  const problem = deleteOfferProblem(baseline, current, usage)
  return { state: problem ? 'kept' : 'ready', problem, resolved }
}

export type DeleteOutcome =
  | { outcome: 'cancelled' }
  | { outcome: 'deleted' }
  /** Not deleted: kept (a reason it is not offered) or failed (try again), with what to tell the author. */
  | { outcome: 'kept' | 'failed'; problem: string; message: string }

/** A 4xx answer the server gave about the data pool; a timeout or rate limit is transient, not a refusal. */
function isRefusal(error: unknown): boolean {
  const status = (error as { status?: unknown })?.status
  return typeof status === 'number' && status >= 400 && status < 500 && status !== 408 && status !== 429
}

/** Who made the data pool: the Move rows attempt in the open dialog, this script edit, or an earlier one. */
export type PoolMaker = 'dialog' | 'own' | 'handed'

const MADE_BY: Record<PoolMaker, string> = {
  dialog: 'This attempt created it',
  own: 'You created it while editing this script',
  handed: 'An earlier edit of a script in this project created it',
}

/**
 * Deletes a data pool an edit created: the author confirms first, then every
 * condition is checked again immediately before the delete (the script does
 * not link it again, nothing uses it, it is exactly as the edit left it).
 */
export async function confirmAndDeletePool(
  entry: LedgerPool,
  maker: PoolMaker,
  projectId: string,
  deps: {
    linkedNow: () => boolean
    getDataPool: PoolReader
    getSharedAssetUsage: UsageReader
    deleteDataPool: (id: string, expect?: DataPoolExpectation) => Promise<unknown>
  },
): Promise<DeleteOutcome> {
  const notDeleted = (outcome: 'kept' | 'failed', problem: string): DeleteOutcome => ({ outcome, problem, message: `The data pool ${entry.name} was not deleted: ${problem}` })
  // Its baseline is known only once it was read back.
  if (entry.unverified) return notDeleted('failed', 'Whether it was created is not checked yet.')
  if (entry.importUnknown !== undefined) return notDeleted('failed', 'Whether its rows were imported is not checked yet.')
  const rows = entry.rowCount > 0 ? ` and its ${groupThousands(entry.rowCount)} row${entry.rowCount === 1 ? '' : 's'}` : ''
  const as = entry.rowCount > 0 ? 'exactly as the move left it' : 'empty, exactly as it was created'
  const accepted = await confirmAction(
    `Delete the data pool ${entry.name}${rows}? ${MADE_BY[maker]}. It is deleted only if nothing uses it and it is still ${as}. This cannot be undone.`,
    { title: 'Delete data pool?', confirmLabel: 'Delete data pool', destructive: true },
  )
  if (!accepted) return { outcome: 'cancelled' }
  // Checked after the confirm, immediately before the delete: the script (a redo) or someone else may use or change it now.
  if (deps.linkedNow()) return { outcome: 'kept', problem: 'This script links it again.', message: `The data pool ${entry.name} was not deleted: this script links it again.` }
  const answer = await checkDeleteOffer(entry, projectId, deps.getDataPool, deps.getSharedAssetUsage)
  if (answer.state !== 'ready') return notDeleted(answer.state, answer.problem)
  try {
    // The controller deletes it only while it is still exactly as the edit left it, under its own lock.
    await deps.deleteDataPool(entry.poolId, expectationOf(entry))
  } catch (error) {
    if ((error as { code?: unknown })?.code === 'data_pool_changed') return notDeleted('kept', CHANGED_PROBLEM)
    // Only the server's real refusal (a 4xx: something uses it now) is why it
    // stays. No answer (a network drop) or a server failure says nothing about
    // the data pool, so the offer can be checked again.
    if (isRefusal(error)) return notDeleted('kept', getErrorMessage(error, 'try again'))
    return notDeleted('failed', `It could not be deleted: ${getErrorMessage(error, 'try again')}`)
  }
  return { outcome: 'deleted' }
}
