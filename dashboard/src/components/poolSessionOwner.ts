import type { AuthStatusState } from '../hooks/useAuthStatus'
import type { LedgerPool } from './scriptPoolSessionLedger'

/**
 * Who owns the notes about data pools a script editor left behind
 * (poolSessionOrphans.ts), split out so the app shell, which sets and clears
 * the owner, does not load the notes themselves: those load with the script
 * editor. The state lives here because a change of owner forgets the notes.
 */
export interface OrphanedPool {
  owner: string
  projectId: string
  pool: LedgerPool
  /** What the next editor says about it. */
  message: string
}

export const poolSessionState = {
  orphans: [] as OrphanedPool[],
  // The signed-in user as known now ('' while nobody is), and the user the notes belong to.
  currentOwner: '',
  notesOwner: '',
  generation: 0,
  // Unanswered creates an open editor took: what is learned about them later goes to that editor.
  adopters: new Map<string, (pool: LedgerPool) => void>(),
}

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

/**
 * The signed-in user (their subject), or '' when nobody is. Another user
 * forgets every note and starts a new generation; nobody signed in keeps them
 * (the same user may sign in again), while no note is made or given.
 */
export function setPoolSessionOwner(owner: string): void {
  const state = poolSessionState
  state.currentOwner = ownerTag(owner)
  if (!state.currentOwner || state.currentOwner === state.notesOwner) return
  if (state.notesOwner) {
    state.orphans = []
    state.adopters.clear()
    state.generation += 1
  }
  state.notesOwner = state.currentOwner
}

/** The dev preview persona is switching: nobody is known to be signed in until the new owner is set. */
export function suspendPoolSessionOwner(): void {
  poolSessionState.currentOwner = ''
  poolSessionState.adopters.clear()
  poolSessionState.generation += 1
}

/** The user signed out: every note is forgotten, and nobody is signed in until someone signs in. */
export function clearPoolSessionNotes(): void {
  const state = poolSessionState
  state.orphans = []
  state.adopters.clear()
  state.notesOwner = ''
  state.currentOwner = ''
  state.generation += 1
}
