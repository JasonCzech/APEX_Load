import type { LedgerPool } from './scriptPoolSessionLedger'
import { poolSessionState as state } from './poolSessionOwner'

export { clearPoolSessionNotes, poolSessionOwnerOf, setPoolSessionOwner, suspendPoolSessionOwner } from './poolSessionOwner'

/**
 * Data pools this editor made that a later editor of the project is told
 * about: Move rows that finished after the editor closed, or a discarded
 * script change that used them. Kept in memory for this page load only (a
 * reload loses them; the data pools stay in Test data), and only for the
 * user signed in when each note was made: a note is only ever given back to
 * that user, and another user signing in, or signing out, forgets them all.
 * While nobody is known to be signed in (a session that expired in place),
 * the notes are kept but none is made or given.
 *
 * Each editor and dialog works under the owner generation current when it
 * opened (poolSessionGeneration); a change of user, a sign-out, or a switch
 * of the dev preview persona starts a new one, and what an older one writes
 * or asks for afterwards is dropped. The owner and the notes' state live in
 * poolSessionOwner.ts, which the app shell loads without this module.
 */
const keyOf = (projectId: string, poolId: string) => `${projectId}\n${poolId}`

/** The owner generation now: an editor or dialog captures it when it opens. */
export const poolSessionGeneration = () => state.generation

// Someone is known to be signed in, and the writer (when it says) works under the current generation.
const live = (at?: number) => Boolean(state.currentOwner) && (at === undefined || at === state.generation)

/** Notes a data pool for the next editor; at: the writer's generation (a stale one writes nothing). */
export function noteOrphanedPool(projectId: string, pool: LedgerPool, message: string, at?: number): void {
  // Nobody known to be signed in, or a writer from before: nobody to tell.
  if (!live(at)) return
  const key = keyOf(projectId, pool.poolId)
  // An unanswered create an open editor took: what the dialog learned since goes to that editor.
  const adopter = pool.unverified ? undefined : state.adopters.get(key)
  if (adopter) {
    state.adopters.delete(key)
    adopter(pool)
    return
  }
  const index = state.orphans.findIndex(entry => entry.projectId === projectId && entry.pool.poolId === pool.poolId)
  // A note of an unanswered create gives way to what the dialog learned since (it was read back, or filled).
  if (index >= 0 && state.orphans[index].pool.unverified && !pool.unverified) state.orphans.splice(index, 1)
  else if (index >= 0) return
  state.orphans.push({ owner: state.currentOwner, projectId, pool, message })
}

/** Forgets the note of a data pool deleted since (or, onlyUnverified, a note of an unanswered create now recorded elsewhere). */
export function forgetOrphanedPool(projectId: string, poolId: string, onlyUnverified = false): void {
  state.orphans = state.orphans.filter(entry => entry.projectId !== projectId || entry.pool.poolId !== poolId || (onlyUnverified && !entry.pool.unverified))
}

/** Takes the signed-in user's orphaned data pools of a project, once; at: the taker's generation (a stale one takes none). */
export function takeOrphanedPools(projectId: string, at?: number): Array<{ pool: LedgerPool; message: string }> {
  const taken: Array<{ pool: LedgerPool; message: string }> = []
  if (!live(at)) return taken
  for (let index = state.orphans.length - 1; index >= 0; index--) {
    if (state.orphans[index].projectId !== projectId || state.orphans[index].owner !== state.currentOwner) continue
    const { pool, message } = state.orphans[index]
    taken.unshift({ pool, message })
    state.orphans.splice(index, 1)
  }
  return taken
}

/**
 * The data pools an editor holds as handed over, now (idempotent): what a
 * dialog learns later about one of them goes to onLearned instead of a new
 * note. Any it held before and not now are let go.
 */
export function holdAdoptedPools(onLearned: (pool: LedgerPool) => void, projectId: string, poolIds: string[], at?: number): void {
  releaseOrphanedPools(onLearned)
  if (!live(at)) return
  for (const poolId of poolIds) state.adopters.set(keyOf(projectId, poolId), onLearned)
}

/** An editor letting go of what it holds: what its dialogs learn from now on is noted for the next editor again. */
export function releaseOrphanedPools(onLearned: (pool: LedgerPool) => void): void {
  for (const [key, adopter] of state.adopters) if (adopter === onLearned) state.adopters.delete(key)
}

/** Adds pools to a list, once each: a pool already there (by id) is not added again. */
export function withPools(pools: LedgerPool[], more: LedgerPool[]): LedgerPool[] {
  const out = [...pools]
  for (const pool of more) if (!out.some(entry => entry.poolId === pool.poolId)) out.push(pool)
  return out
}

/** What the next editor says about a data pool Move rows filled after its editor closed. */
export const orphanedMoveMessage = (pool: string, dataset: string) => `The data pool ${pool} was created with the rows of ${dataset}, but the editor closed before ${dataset} was linked to it. It stays in Test data.`

/** What the next editor says about a data pool a discarded script change used. */
export const discardedChangeMessage = (pool: string) => `You discarded the script change that used the data pool ${pool} you created. It stays in Test data.`
