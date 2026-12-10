import { useCallback, useEffect, useMemo, useRef, useSyncExternalStore } from 'react'

import { ApiError } from '../../../hooks/apiClient'
import { getReportDraft, isRetryableSaveError, isRevisionConflict, retryAfterMs, saveReportDraft, type StoredReportDraft } from '../../../hooks/api/useReportDefinitionsApi'
import { getErrorMessage } from '../../../utils/errorUtils'

/**
 * The run's working report (EX3.5): the blocks added from the page, in order,
 * with the view each card was showing. The builder (ReportBuilder) turns it
 * into a ReportDefinition when it composes.
 *
 * EX4.1 persists it: once a page enables persistence for a run, the store
 * reads the run's shared draft (GET …/report/draft) and, for an editor,
 * saves every change after a short pause (PUT with the revision it holds).
 * A save the server refuses because someone else saved first (409) stops
 * autosaving until the editor reloads or overwrites. A viewer's changes stay
 * in this browser. Without persistence (tests, a page that never enables
 * it) the draft lives in memory for the session, as in EX3.
 *
 * This module is in the Run Results page chunk, so it imports no registry or
 * builder code: a block's view is kept as the page held it.
 */

/** The most blocks a definition holds (pkg/api maxReportDefinitionBlocks). */
export const MAX_DRAFT_BLOCKS = 40

/** How long a change waits before it is saved (more changes restart the wait). */
export const DRAFT_SAVE_DELAY_MS = 800

export type DraftBaseProfile = 'executive' | 'engineer' | 'audit'

export interface DraftBlock {
  /** Unique within the draft: "b1", "b2", … */
  id: string
  /** A catalog block id: "card.timeline", "section.verdict". */
  block: string
  title?: string
  note?: string
  hidden?: boolean
  /** The card's view as the page held it (its ReportViewState keys). */
  view?: object
}

export interface ReportDraft {
  name: string
  base_profile: DraftBaseProfile
  blocks: DraftBlock[]
}

export type DraftAddResult = { ok: true; count: number; id: string } | { ok: false; count: number; reason: string }

/** Where the run's draft stands against the server. */
export type DraftSyncState =
  /** Not persisted: the draft lives in this browser for the session. */
  | { kind: 'memory' }
  | { kind: 'loading' }
  /** A viewer: the saved draft was read, and changes are not saved. */
  | { kind: 'readonly' }
  | { kind: 'saved'; at?: string; by?: string }
  /** Changed; saved after the pause. */
  | { kind: 'pending' }
  | { kind: 'saving' }
  /** Someone else saved the draft since it was loaded: reload or overwrite. */
  | { kind: 'conflict' }
  | { kind: 'error'; message: string }

const MEMORY: DraftSyncState = Object.freeze({ kind: 'memory' })

interface Persistence {
  canSave: boolean
  /** The stored revision this browser's draft is based on (0: none stored). */
  revision: number
  loaded: boolean
  /** Changed before the stored draft arrived: rebased onto it. */
  changedBeforeLoad: boolean
  /** Changed here since it was last read or saved: a re-read would lose it. */
  localChanged: boolean
  timer?: ReturnType<typeof setTimeout>
  /** The retry after a save that failed for another reason than a conflict. */
  retryTimer?: ReturnType<typeof setTimeout>
  /** Consecutive failed saves (the retry backs off). */
  failures: number
  /**
   * Drafts whose save failed without an answer (offline, a timeout, 5xx)
   * since the last confirmed revision, newest last (at most
   * MAX_UNCERTAIN_SAVES): the server may have stored any of them. A later 409
   * is checked against them.
   */
  uncertain: ReportDraft[]
  inFlight: boolean
  inFlightPromise?: Promise<void>
  /** Bumped by reload and test resets, so an older request's answer is dropped. */
  epoch: number
}

/** The first retry after a failed save; each further failure doubles it, up to the cap. */
export const DRAFT_RETRY_BASE_MS = 2_000
const DRAFT_RETRY_MAX_MS = 60_000
/** How many unanswered saves a later conflict is checked against. */
const MAX_UNCERTAIN_SAVES = 8

const drafts = new Map<string, ReportDraft>()
const syncStates = new Map<string, DraftSyncState>()
const persistence = new Map<string, Persistence>()
const listeners = new Map<string, Set<() => void>>()

function emptyDraft(base: DraftBaseProfile = 'engineer'): ReportDraft {
  return { name: '', base_profile: base, blocks: [] }
}

function notify(testId: string) {
  for (const listener of listeners.get(testId) ?? []) listener()
}

function setSync(testId: string, state: DraftSyncState) {
  syncStates.set(testId, state)
  notify(testId)
}

/** The draft for a run, if one has been started. */
export function readReportDraft(testId: string): ReportDraft | undefined {
  return drafts.get(testId)
}

/** Where a run's draft stands against the server. */
export function readReportDraftSync(testId: string): DraftSyncState {
  return syncStates.get(testId) ?? MEMORY
}

function write(testId: string, next: ReportDraft) {
  drafts.set(testId, next)
  const persisted = persistence.get(testId)
  if (persisted) {
    persisted.localChanged = true
    if (!persisted.loaded) persisted.changedBeforeLoad = true
    else if (persisted.canSave && readReportDraftSync(testId).kind !== 'conflict') scheduleSave(testId)
  }
  notify(testId)
}

/** The next free "bN" id. */
export function nextDraftBlockId(blocks: readonly Pick<DraftBlock, 'id'>[]): string {
  let highest = 0
  for (const block of blocks) {
    const match = /^b(\d{1,9})$/.exec(block.id)
    if (match) highest = Math.max(highest, Number(match[1]))
  }
  return `b${highest + 1}`
}

/** Plain JSON copy of a view, so a later change on the page does not move a block already added. */
function copyView(view: object | undefined): object | undefined {
  if (view === undefined) return undefined
  return JSON.parse(JSON.stringify(view)) as object
}

export function addDraftBlock(testId: string, block: string, view: object | undefined, base?: DraftBaseProfile): DraftAddResult {
  const current = drafts.get(testId) ?? emptyDraft(base)
  if (current.blocks.length >= MAX_DRAFT_BLOCKS) {
    return { ok: false, count: current.blocks.length, reason: `The report already holds ${MAX_DRAFT_BLOCKS} blocks, the most it can. Remove one in the report builder to add another.` }
  }
  const id = nextDraftBlockId(current.blocks)
  write(testId, { ...current, blocks: [...current.blocks, { id, block, view: copyView(view) }] })
  return { ok: true, count: current.blocks.length + 1, id }
}

export function updateDraftBlock(testId: string, id: string, patch: Partial<Omit<DraftBlock, 'id'>>) {
  const current = drafts.get(testId)
  if (!current) return
  write(testId, { ...current, blocks: current.blocks.map(block => block.id === id ? { ...block, ...patch } : block) })
}

export function removeDraftBlock(testId: string, id: string) {
  const current = drafts.get(testId)
  if (!current) return
  write(testId, { ...current, blocks: current.blocks.filter(block => block.id !== id) })
}

/** Moves a block to another position (clamped to the list). */
export function moveDraftBlock(testId: string, id: string, toIndex: number) {
  const current = drafts.get(testId)
  if (!current) return
  const from = current.blocks.findIndex(block => block.id === id)
  if (from < 0) return
  const to = Math.max(0, Math.min(current.blocks.length - 1, Math.trunc(toIndex)))
  if (to === from) return
  const blocks = [...current.blocks]
  const [moved] = blocks.splice(from, 1)
  blocks.splice(to, 0, moved)
  write(testId, { ...current, blocks })
}

/** Replaces the draft (a template), or clears it. */
export function resetReportDraft(testId: string, next?: Partial<ReportDraft>) {
  const blocks = (next?.blocks ?? []).slice(0, MAX_DRAFT_BLOCKS).map(block => ({ ...block, view: copyView(block.view) }))
  write(testId, { ...emptyDraft(next?.base_profile ?? drafts.get(testId)?.base_profile), name: next?.name ?? '', blocks })
}

export function setDraftBase(testId: string, base: DraftBaseProfile) {
  const current = drafts.get(testId) ?? emptyDraft(base)
  if (current.base_profile === base && drafts.has(testId)) return
  write(testId, { ...current, base_profile: base })
}

const BASES: readonly DraftBaseProfile[] = ['executive', 'engineer', 'audit']

/** A stored draft as the store holds it, or undefined when it is not one. */
function fromStored(stored: StoredReportDraft | undefined): ReportDraft | undefined {
  const definition = stored?.definition
  if (!definition || !Array.isArray(definition.blocks) || !BASES.includes(definition.base_profile)) return undefined
  return {
    name: typeof definition.name === 'string' ? definition.name : '',
    base_profile: definition.base_profile,
    blocks: definition.blocks
      .filter(block => block && typeof block.id === 'string' && typeof block.block === 'string')
      .slice(0, MAX_DRAFT_BLOCKS)
      .map(block => ({ ...block, view: copyView(block.view) })),
  }
}

function savedState(stored: StoredReportDraft, canSave: boolean): DraftSyncState {
  return canSave ? { kind: 'saved', at: stored.updated_at, by: stored.updated_by } : { kind: 'readonly' }
}

/** Blocks added on this page before the stored draft arrived go after the stored ones. */
function rebase(stored: ReportDraft, local: ReportDraft): ReportDraft {
  const blocks = [...stored.blocks]
  for (const block of local.blocks) {
    if (blocks.length >= MAX_DRAFT_BLOCKS) break
    blocks.push({ ...block, id: nextDraftBlockId(blocks) })
  }
  return { ...stored, blocks }
}

function clearTimers(persisted: Persistence) {
  if (persisted.timer !== undefined) clearTimeout(persisted.timer)
  if (persisted.retryTimer !== undefined) clearTimeout(persisted.retryTimer)
  persisted.timer = undefined
  persisted.retryTimer = undefined
}

function scheduleSave(testId: string) {
  const persisted = persistence.get(testId)
  if (!persisted) return
  clearTimers(persisted)
  setSync(testId, { kind: 'pending' })
  persisted.timer = setTimeout(() => {
    persisted.timer = undefined
    void flushReportDraft(testId)
  }, DRAFT_SAVE_DELAY_MS)
}

/** A draft as the server stores it (trimmed text, no empty fields), for comparing two copies. */
function canonicalDraft(draft: ReportDraft | null | undefined): string {
  if (!draft) return ''
  return JSON.stringify({
    name: (draft.name ?? '').trim(),
    base: String(draft.base_profile ?? '').trim().toLowerCase(),
    blocks: (draft.blocks ?? []).map(block => ({
      id: block.id.trim(),
      block: block.block.trim(),
      title: block.title?.trim() || undefined,
      note: block.note?.trim() || undefined,
      hidden: block.hidden || undefined,
      view: block.view ?? undefined,
    })),
  })
}

/** After a failed save: try again later (backing off), saving whatever is newest then. */
function scheduleRetry(testId: string, persisted: Persistence, serverDelay?: number) {
  clearTimers(persisted)
  const backoff = Math.min(DRAFT_RETRY_MAX_MS, DRAFT_RETRY_BASE_MS * 2 ** Math.max(0, persisted.failures - 1))
  const delay = serverDelay !== undefined ? Math.min(DRAFT_RETRY_MAX_MS, Math.max(backoff, serverDelay)) : backoff
  persisted.retryTimer = setTimeout(() => {
    persisted.retryTimer = undefined
    void flushReportDraft(testId)
  }, delay)
}

/** Saves the run's draft now (an editor's pending change). */
export function flushReportDraft(testId: string): Promise<void> {
  const persisted = persistence.get(testId)
  const draft = drafts.get(testId)
  if (!persisted || !persisted.canSave || !persisted.loaded || !draft) return Promise.resolve()
  // The save in flight is followed by another when it answers.
  if (persisted.inFlight) return persisted.inFlightPromise ?? Promise.resolve()
  clearTimers(persisted)
  persisted.inFlight = true
  const epoch = persisted.epoch
  setSync(testId, { kind: 'saving' })
  const run = async () => {
    try {
      const stored = await saveReportDraft(testId, draft, persisted.revision)
      if (persisted.epoch !== epoch) return
      persisted.revision = stored.revision
      persisted.failures = 0
      persisted.uncertain = []
      if (drafts.get(testId) !== draft) scheduleSave(testId)
      else {
        persisted.localChanged = false
        setSync(testId, savedState(stored, true))
      }
    } catch (error) {
      if (persisted.epoch !== epoch) return
      if (isRevisionConflict(error)) {
        // A save whose answer was lost may have been stored after all: when
        // the stored draft is that one, carry on from its revision.
        const uncertain = persisted.uncertain
        persisted.uncertain = []
        if (uncertain.length) {
          const stored = await getReportDraft(testId).catch(() => undefined)
          if (persisted.epoch !== epoch) return
          const storedKey = stored ? canonicalDraft(stored.definition) : ''
          if (stored && uncertain.some(candidate => canonicalDraft(candidate) === storedKey)) {
            persisted.revision = stored.revision
            persisted.failures = 0
            scheduleSave(testId)
            return
          }
        }
        setSync(testId, { kind: 'conflict' })
        return
      }
      const message = getErrorMessage(error, 'The draft could not be saved.').replace(/\.$/, '')
      if (!isRetryableSaveError(error)) {
        // Refused for what it is (400, 403, 404, 413): trying again would be
        // refused the same way. The next change is saved as usual.
        setSync(testId, { kind: 'error', message: `${message}.` })
        return
      }
      persisted.failures += 1
      // Not answered: the server may have stored it.
      if (!(error instanceof ApiError) || error.status >= 500) persisted.uncertain = [...persisted.uncertain, draft].slice(-MAX_UNCERTAIN_SAVES)
      setSync(testId, { kind: 'error', message: `${message}. Trying again shortly` })
      // Not while no page shows the run: the next page to show it retries.
      if (listeners.has(testId)) scheduleRetry(testId, persisted, retryAfterMs(error))
    } finally {
      if (persisted.epoch === epoch) {
        persisted.inFlight = false
        persisted.inFlightPromise = undefined
      }
    }
  }
  const promise = run()
  persisted.inFlightPromise = promise
  return promise
}

async function loadStored(testId: string, persisted: Persistence) {
  const epoch = persisted.epoch
  setSync(testId, { kind: 'loading' })
  try {
    const stored = await getReportDraft(testId)
    if (persisted.epoch !== epoch) return
    persisted.loaded = true
    persisted.revision = typeof stored?.revision === 'number' ? stored.revision : 0
    const server = fromStored(stored)
    const local = drafts.get(testId)
    if (persisted.changedBeforeLoad && local) {
      persisted.changedBeforeLoad = false
      drafts.set(testId, server ? rebase(server, local) : local)
      notify(testId)
      if (persisted.canSave) scheduleSave(testId)
      else setSync(testId, { kind: 'readonly' })
      return
    }
    persisted.localChanged = false
    if (server) drafts.set(testId, server)
    else drafts.delete(testId)
    setSync(testId, savedState(stored ?? { definition: null, revision: 0 }, persisted.canSave))
  } catch (error) {
    if (persisted.epoch !== epoch) return
    // The page still works on a draft in this browser; a later save finds out
    // whether one was stored (409) and offers to reload it.
    persisted.loaded = true
    setSync(testId, { kind: 'error', message: getErrorMessage(error, 'The saved draft could not be loaded.') })
  }
}

/**
 * Turns persistence on for a run: the stored draft is read, and an editor's
 * changes are saved. Called again with `reread` (the run's page mounting
 * again), it re-reads the stored draft when nothing here is waiting to be
 * saved, so a draft someone else saved meanwhile is what the page shows, and
 * resumes a save left failing. Otherwise (the builder opening, the role
 * arriving) it only updates canSave.
 */
export function enableReportDraftPersistence(testId: string, canSave: boolean, options: { reread?: boolean } = {}) {
  const existing = persistence.get(testId)
  if (existing) {
    const changedRole = existing.canSave !== canSave
    existing.canSave = canSave
    if (!existing.loaded) return
    const state = readReportDraftSync(testId)
    const waiting = existing.timer !== undefined || existing.retryTimer !== undefined || existing.inFlight
    if (options.reread && !waiting && state.kind !== 'conflict') {
      if (!existing.localChanged) {
        void reloadReportDraft(testId)
        return
      }
      if (canSave && state.kind === 'error') {
        void flushReportDraft(testId)
        return
      }
    }
    if (!changedRole) return
    if (!canSave) {
      clearTimers(existing)
      setSync(testId, { kind: 'readonly' })
    } else if (state.kind === 'readonly') {
      if (existing.localChanged) scheduleSave(testId)
      else setSync(testId, { kind: 'saved' })
    }
    return
  }
  const persisted: Persistence = { canSave, revision: 0, loaded: false, changedBeforeLoad: drafts.has(testId), localChanged: drafts.has(testId), failures: 0, uncertain: [], inFlight: false, epoch: 0 }
  persistence.set(testId, persisted)
  void loadStored(testId, persisted)
}

/** Replaces this browser's draft with the stored one (after a conflict, or a re-read). */
export async function reloadReportDraft(testId: string): Promise<void> {
  const persisted = persistence.get(testId)
  if (!persisted) return
  clearTimers(persisted)
  persisted.epoch += 1
  persisted.inFlight = false
  persisted.inFlightPromise = undefined
  persisted.failures = 0
  persisted.uncertain = []
  persisted.loaded = false
  persisted.changedBeforeLoad = false
  persisted.localChanged = false
  await loadStored(testId, persisted)
}

/** Saves this browser's draft over the stored one (after a conflict). */
export async function overwriteReportDraft(testId: string): Promise<void> {
  const persisted = persistence.get(testId)
  if (!persisted || !persisted.canSave) return
  // A save still in flight answers first, so its revision is not read twice.
  await persisted.inFlightPromise?.catch(() => undefined)
  clearTimers(persisted)
  const epoch = ++persisted.epoch
  persisted.inFlight = false
  persisted.inFlightPromise = undefined
  persisted.uncertain = []
  setSync(testId, { kind: 'saving' })
  try {
    const stored = await getReportDraft(testId)
    if (persisted.epoch !== epoch) return
    persisted.revision = typeof stored?.revision === 'number' ? stored.revision : 0
    persisted.loaded = true
  } catch (error) {
    if (persisted.epoch === epoch) setSync(testId, { kind: 'error', message: getErrorMessage(error, 'The saved draft could not be read.') })
    return
  }
  if (!drafts.has(testId)) drafts.set(testId, emptyDraft())
  await flushReportDraft(testId)
}

/** Follows a run's draft and its save state; a failed save is retried only while someone follows it. */
export function subscribeReportDraft(testId: string, listener: () => void) {
  const set = listeners.get(testId) ?? new Set()
  set.add(listener)
  listeners.set(testId, set)
  return () => {
    set.delete(listener)
    if (set.size === 0) {
      listeners.delete(testId)
      // No page shows the run: stop retrying a failed save (the next page to
      // show it resumes it).
      const persisted = persistence.get(testId)
      if (persisted?.retryTimer !== undefined) {
        clearTimeout(persisted.retryTimer)
        persisted.retryTimer = undefined
      }
    }
  }
}

/** Test seam: forget every draft and stop every save. */
export function clearReportDraftsForTest() {
  const ids = [...new Set([...drafts.keys(), ...syncStates.keys(), ...persistence.keys()])]
  for (const persisted of persistence.values()) {
    clearTimers(persisted)
    persisted.epoch += 1
  }
  drafts.clear()
  syncStates.clear()
  persistence.clear()
  ids.forEach(notify)
}

export interface UseReportDraft {
  /** The draft; an empty one (not stored) until a block is added. */
  definition: ReportDraft
  /** Where the draft stands against the server. */
  sync: DraftSyncState
  /** False while the stored draft is being read for the first time. */
  loaded: boolean
  add: (block: string, view?: object) => DraftAddResult
  update: (id: string, patch: Partial<Omit<DraftBlock, 'id'>>) => void
  remove: (id: string) => void
  move: (id: string, toIndex: number) => void
  reset: (next?: Partial<ReportDraft>) => void
  setBase: (base: DraftBaseProfile) => void
  reload: () => Promise<void>
  overwrite: () => Promise<void>
}

/**
 * The run's working draft. `initialBase` is the base profile a new draft
 * starts on (the page's audience).
 */
export function useReportDraft(testId: string, initialBase: DraftBaseProfile = 'engineer'): UseReportDraft {
  const subscribeRun = useCallback((listener: () => void) => subscribeReportDraft(testId, listener), [testId])
  const stored = useSyncExternalStore(subscribeRun, () => drafts.get(testId))
  const sync = useSyncExternalStore(subscribeRun, () => readReportDraftSync(testId))
  const loaded = sync.kind !== 'loading'
  const definition = useMemo(() => stored ?? emptyDraft(initialBase), [initialBase, stored])
  return useMemo(() => ({
    definition,
    sync,
    loaded,
    add: (block: string, view?: object) => addDraftBlock(testId, block, view, initialBase),
    update: (id: string, patch: Partial<Omit<DraftBlock, 'id'>>) => updateDraftBlock(testId, id, patch),
    remove: (id: string) => removeDraftBlock(testId, id),
    move: (id: string, toIndex: number) => moveDraftBlock(testId, id, toIndex),
    reset: (next?: Partial<ReportDraft>) => resetReportDraft(testId, { ...next, base_profile: next?.base_profile ?? drafts.get(testId)?.base_profile ?? initialBase }),
    setBase: (base: DraftBaseProfile) => setDraftBase(testId, base),
    reload: () => reloadReportDraft(testId),
    overwrite: () => overwriteReportDraft(testId),
  }), [definition, initialBase, loaded, sync, testId])
}

/**
 * Persists the run's draft while the page is open (editors save, viewers
 * read). `reread` (the run's page) re-reads the stored draft when the page
 * mounts; a role arriving later, or the builder opening, does not re-read.
 */
export function useReportDraftPersistence(testId: string, canSave: boolean, options: { reread?: boolean } = {}) {
  const reread = options.reread ?? false
  const canSaveRef = useRef(canSave)
  canSaveRef.current = canSave
  useEffect(() => {
    if (testId) enableReportDraftPersistence(testId, canSaveRef.current, { reread })
  }, [reread, testId])
  useEffect(() => {
    if (testId) enableReportDraftPersistence(testId, canSave)
  }, [canSave, testId])
}
