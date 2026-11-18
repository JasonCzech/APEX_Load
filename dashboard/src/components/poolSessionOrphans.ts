import type { AuthStatusState } from '../hooks/useAuthStatus'
import type { LedgerPool } from './scriptPoolSessionLedger'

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
 * or asks for afterwards is dropped.
 */
interface OrphanedPool {
  owner: string
  projectId: string
  pool: LedgerPool
  /** What the next editor says about it. */
  message: string
}
let orphans: OrphanedPool[] = []
// The signed-in user as known now ('' while nobody is), and the user the notes belong to.
let currentOwner = ''
let notesOwner = ''
let generation = 0
// Unanswered creates an open editor took: what is learned about them later goes to that editor.
const adopters = new Map<string, (pool: LedgerPool) => void>()
const keyOf = (projectId: string, poolId: string) => `${projectId}\n${poolId}`

/** A short non-reversible tag of the signed-in user's subject: enough to tell users apart. */
function ownerTag(subject: string): string {
  if (!subject) return ''
  let h1 = 0xdeadbeef
  let h2 = 0x41c6ce57
  for (let at = 0; at < subject.length; at++) {
    const code = subject.charCodeAt(at)
    h1 = Math.imul(h1 ^ code, 2654435761)
    h2 = Math.imul(h2 ^ code, 1597334677)
  }
  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^ Math.imul(h2 ^ (h2 >>> 13), 3266489909)
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^ Math.imul(h1 ^ (h1 >>> 13), 3266489909)
  return `u${(h2 >>> 0).toString(36)}${(h1 >>> 0).toString(36)}`
}

/**
 * Whose notes about data pools a script editor left behind apply now: the
 * signed-in user's subject, one owner for a deployment without
 * authentication, '' while nobody is signed in (or the dev persona signed
 * out), or null while the auth status is not known.
 */
export function poolSessionOwnerOf(state: AuthStatusState, devPersonaSignedOut: boolean): string | null {
  if (state.status !== 'ready') return null
  if (state.auth.mode === 'dev' && devPersonaSignedOut) return ''
  if (state.auth.authenticated) return state.auth.user?.subject || 'anonymous'
  return state.auth.enabled ? '' : 'auth-disabled'
}

/** The owner generation now: an editor or dialog captures it when it opens. */
export const poolSessionGeneration = () => generation

// Someone is known to be signed in, and the writer (when it says) works under the current generation.
const live = (at?: number) => Boolean(currentOwner) && (at === undefined || at === generation)

/**
 * The signed-in user (their subject), or '' when nobody is. Another user
 * forgets every note and starts a new generation; nobody signed in keeps them
 * (the same user may sign in again), while no note is made or given.
 */
export function setPoolSessionOwner(owner: string): void {
  currentOwner = ownerTag(owner)
  if (!currentOwner || currentOwner === notesOwner) return
  if (notesOwner) {
    orphans = []
    adopters.clear()
    generation += 1
  }
  notesOwner = currentOwner
}

/** The dev preview persona is switching: nobody is known to be signed in until the new owner is set. */
export function suspendPoolSessionOwner(): void {
  currentOwner = ''
  adopters.clear()
  generation += 1
}

/** The user signed out: every note is forgotten, and nobody is signed in until someone signs in. */
export function clearPoolSessionNotes(): void {
  orphans = []
  adopters.clear()
  notesOwner = ''
  currentOwner = ''
  generation += 1
}

/** Notes a data pool for the next editor; at: the writer's generation (a stale one writes nothing). */
export function noteOrphanedPool(projectId: string, pool: LedgerPool, message: string, at?: number): void {
  // Nobody known to be signed in, or a writer from before: nobody to tell.
  if (!live(at)) return
  const key = keyOf(projectId, pool.poolId)
  // An unanswered create an open editor took: what the dialog learned since goes to that editor.
  const adopter = pool.unverified ? undefined : adopters.get(key)
  if (adopter) {
    adopters.delete(key)
    adopter(pool)
    return
  }
  const index = orphans.findIndex(entry => entry.projectId === projectId && entry.pool.poolId === pool.poolId)
  // A note of an unanswered create gives way to what the dialog learned since (it was read back, or filled).
  if (index >= 0 && orphans[index].pool.unverified && !pool.unverified) orphans.splice(index, 1)
  else if (index >= 0) return
  orphans.push({ owner: currentOwner, projectId, pool, message })
}

/** Forgets the note of a data pool deleted since (or, onlyUnverified, a note of an unanswered create now recorded elsewhere). */
export function forgetOrphanedPool(projectId: string, poolId: string, onlyUnverified = false): void {
  orphans = orphans.filter(entry => entry.projectId !== projectId || entry.pool.poolId !== poolId || (onlyUnverified && !entry.pool.unverified))
}

/** Takes the signed-in user's orphaned data pools of a project, once; at: the taker's generation (a stale one takes none). */
export function takeOrphanedPools(projectId: string, at?: number): Array<{ pool: LedgerPool; message: string }> {
  const taken: Array<{ pool: LedgerPool; message: string }> = []
  if (!live(at)) return taken
  for (let index = orphans.length - 1; index >= 0; index--) {
    if (orphans[index].projectId !== projectId || orphans[index].owner !== currentOwner) continue
    const { pool, message } = orphans[index]
    taken.unshift({ pool, message })
    orphans.splice(index, 1)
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
  for (const poolId of poolIds) adopters.set(keyOf(projectId, poolId), onLearned)
}

/** An editor letting go of what it holds: what its dialogs learn from now on is noted for the next editor again. */
export function releaseOrphanedPools(onLearned: (pool: LedgerPool) => void): void {
  for (const [key, adopter] of adopters) if (adopter === onLearned) adopters.delete(key)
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
