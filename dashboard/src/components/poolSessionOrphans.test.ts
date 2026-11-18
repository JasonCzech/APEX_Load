// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest'

const pool = { poolId: 'pool-1', name: 'Users', updatedAt: 'u1', rowCount: 2, revision: '1' }
const other = { ...pool, poolId: 'pool-2', name: 'Orders' }
// Each test starts from a fresh page load: the notes live in memory only.
const fresh = async () => {
  vi.resetModules()
  return import('./poolSessionOrphans')
}

describe('poolSessionOrphans', () => {
  it('keeps notes in memory only: nothing reaches session storage, and a new page load starts empty', async () => {
    const before = await fresh()
    before.setPoolSessionOwner('alice@example.test')
    before.noteOrphanedPool('p1', pool, 'Handed over.')
    expect(window.sessionStorage.length).toBe(0)
    const after = await fresh()
    after.setPoolSessionOwner('alice@example.test')
    expect(after.takeOrphanedPools('p1')).toEqual([])
  })

  it('makes and gives no note while nobody is signed in', async () => {
    const module = await fresh()
    module.noteOrphanedPool('p1', pool, 'Handed over.')
    module.setPoolSessionOwner('alice')
    // Never adopted by whoever signs in next.
    expect(module.takeOrphanedPools('p1')).toEqual([])
    module.noteOrphanedPool('p1', pool, 'Handed over.')
    module.setPoolSessionOwner('')
    expect(module.takeOrphanedPools('p1')).toEqual([])
    module.noteOrphanedPool('p1', other, 'Dropped.')
    // The session expired in place, and the same user signs in again: their note, and only it, is there.
    module.setPoolSessionOwner('alice')
    expect(module.takeOrphanedPools('p1')).toEqual([{ pool, message: 'Handed over.' }])
  })

  it('forgets every note when another user signs in, or when the user signs out', async () => {
    const module = await fresh()
    module.setPoolSessionOwner('alice')
    module.noteOrphanedPool('p1', pool, 'Handed over.')
    module.setPoolSessionOwner('')
    module.setPoolSessionOwner('bob')
    expect(module.takeOrphanedPools('p1')).toEqual([])
    module.setPoolSessionOwner('alice')
    expect(module.takeOrphanedPools('p1')).toEqual([])

    module.noteOrphanedPool('p1', pool, 'Handed over.')
    module.clearPoolSessionNotes()
    module.setPoolSessionOwner('alice')
    expect(module.takeOrphanedPools('p1')).toEqual([])
  })

  it('forgets the note of a deleted data pool, and only an unverified one when asked to', async () => {
    const module = await fresh()
    module.setPoolSessionOwner('alice')
    module.noteOrphanedPool('p1', pool, 'Handed over.')
    module.noteOrphanedPool('p1', other, 'Handed over.')
    module.forgetOrphanedPool('p1', 'pool-2')
    // A verified note stays when only an unverified one is to go.
    module.forgetOrphanedPool('p1', 'pool-1', true)
    expect(module.takeOrphanedPools('p1')).toEqual([{ pool, message: 'Handed over.' }])
    module.noteOrphanedPool('p1', { ...other, unverified: true }, 'Not known.')
    module.forgetOrphanedPool('p1', 'pool-2', true)
    expect(module.takeOrphanedPools('p1')).toEqual([])
  })

  it('gives what a dialog learns about a data pool an open editor holds to that editor, not to a later editor', async () => {
    const module = await fresh()
    module.setPoolSessionOwner('alice')
    const unanswered = { ...pool, updatedAt: '', rowCount: 0, revision: '0', unverified: true }
    module.noteOrphanedPool('p1', unanswered, 'Not known.')
    const learned = vi.fn()
    expect(module.takeOrphanedPools('p1')).toEqual([{ pool: unanswered, message: 'Not known.' }])
    // Held (idempotently, as often as the editor says so).
    module.holdAdoptedPools(learned, 'p1', ['pool-1'])
    module.holdAdoptedPools(learned, 'p1', ['pool-1'])
    // The dialog reads it back after all: the editor holding it hears, and nobody else is told.
    const proven = { ...pool, rowCount: 0, revision: '0' }
    module.noteOrphanedPool('p1', proven, 'Created.')
    expect(learned).toHaveBeenCalledWith(proven)
    expect(module.takeOrphanedPools('p1')).toEqual([])
    // No longer held (let go as kept, or handed back): a note is made again.
    module.holdAdoptedPools(learned, 'p1', ['pool-1'])
    module.holdAdoptedPools(learned, 'p1', [])
    module.noteOrphanedPool('p1', proven, 'Created.')
    expect(learned).toHaveBeenCalledTimes(1)
    expect(module.takeOrphanedPools('p1')).toEqual([{ pool: proven, message: 'Created.' }])
    module.holdAdoptedPools(learned, 'p1', ['pool-1'])
    module.releaseOrphanedPools(learned)
    module.noteOrphanedPool('p1', proven, 'Created again.')
    expect(learned).toHaveBeenCalledTimes(1)
  })

  it('drops what an editor opened under another user writes or asks for, after the user changes without a reload', async () => {
    const module = await fresh()
    module.setPoolSessionOwner('alice')
    const alices = module.poolSessionGeneration()
    module.setPoolSessionOwner('bob')
    // Alice's editor closes now: nothing it holds reaches Bob.
    module.noteOrphanedPool('p1', pool, 'Handed over.', alices)
    expect(module.takeOrphanedPools('p1')).toEqual([])
    expect(module.takeOrphanedPools('p1', alices)).toEqual([])
    // Bob's own editor works as usual.
    const bobs = module.poolSessionGeneration()
    module.noteOrphanedPool('p1', pool, 'Handed over.', bobs)
    expect(module.takeOrphanedPools('p1', bobs)).toEqual([{ pool, message: 'Handed over.' }])
  })

  it('shows a dev persona that signs out and in again nothing from before, not even what its editors wrote while closing', async () => {
    const module = await fresh()
    module.setPoolSessionOwner('dev-admin')
    const before = module.poolSessionGeneration()
    module.noteOrphanedPool('p1', pool, 'Handed over.', before)
    module.clearPoolSessionNotes()
    // The editors unmount after the sign-out and hand their pools on.
    module.noteOrphanedPool('p1', other, 'Handed over.', before)
    module.setPoolSessionOwner('dev-admin')
    expect(module.takeOrphanedPools('p1', module.poolSessionGeneration())).toEqual([])
  })

  it('gives nothing while a dev persona switch is under way, and only the new persona\'s notes after', async () => {
    const module = await fresh()
    module.setPoolSessionOwner('dev-admin')
    module.noteOrphanedPool('p1', pool, 'Handed over.')
    module.suspendPoolSessionOwner()
    // An editor opening during the switch takes nothing, and notes nothing.
    const during = module.poolSessionGeneration()
    expect(module.takeOrphanedPools('p1', during)).toEqual([])
    module.noteOrphanedPool('p1', other, 'During the switch.', during)
    module.setPoolSessionOwner('dev-editor')
    expect(module.takeOrphanedPools('p1', module.poolSessionGeneration())).toEqual([])
  })

  it('says whose notes apply from the auth status', async () => {
    const { poolSessionOwnerOf } = await fresh()
    const ready = (auth: Record<string, unknown>) => ({ status: 'ready', auth } as unknown as Parameters<typeof poolSessionOwnerOf>[0])
    expect(poolSessionOwnerOf({ status: 'loading' } as unknown as Parameters<typeof poolSessionOwnerOf>[0], false)).toBeNull()
    expect(poolSessionOwnerOf(ready({ enabled: true, mode: 'local', authenticated: true, user: { subject: 'alice' } }), false)).toBe('alice')
    expect(poolSessionOwnerOf(ready({ enabled: true, mode: 'oidc', authenticated: false }), false)).toBe('')
    expect(poolSessionOwnerOf(ready({ enabled: false, mode: 'dev', authenticated: false }), false)).toBe('auth-disabled')
    expect(poolSessionOwnerOf(ready({ enabled: false, mode: 'dev', authenticated: true, user: { subject: 'dev-admin' } }), true)).toBe('')
  })
})
