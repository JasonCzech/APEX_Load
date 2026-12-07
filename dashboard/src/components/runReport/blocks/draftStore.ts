import { useCallback, useMemo, useSyncExternalStore } from 'react'

/**
 * The run's working report (EX3.5): the blocks added from the page, in order,
 * with the view each card was showing. EX3 holds it in memory for the
 * session, one per run; EX4.1 persists it. The builder (ReportBuilder) turns
 * it into a ReportDefinition when it composes.
 *
 * This module is in the Run Results page chunk, so it imports no registry or
 * builder code: a block's view is kept as the page held it.
 */

/** The most blocks a definition holds (pkg/api maxReportDefinitionBlocks). */
export const MAX_DRAFT_BLOCKS = 40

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

const drafts = new Map<string, ReportDraft>()
const listeners = new Map<string, Set<() => void>>()

function emptyDraft(base: DraftBaseProfile = 'engineer'): ReportDraft {
  return { name: '', base_profile: base, blocks: [] }
}

function notify(testId: string) {
  for (const listener of listeners.get(testId) ?? []) listener()
}

/** The draft for a run, if one has been started. */
export function readReportDraft(testId: string): ReportDraft | undefined {
  return drafts.get(testId)
}

function write(testId: string, next: ReportDraft) {
  drafts.set(testId, next)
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

function subscribe(testId: string, listener: () => void) {
  const set = listeners.get(testId) ?? new Set()
  set.add(listener)
  listeners.set(testId, set)
  return () => {
    set.delete(listener)
    if (set.size === 0) listeners.delete(testId)
  }
}

/** Test seam: forget every draft. */
export function clearReportDraftsForTest() {
  const ids = [...drafts.keys()]
  drafts.clear()
  ids.forEach(notify)
}

export interface UseReportDraft {
  /** The draft; an empty one (not stored) until a block is added. */
  definition: ReportDraft
  add: (block: string, view?: object) => DraftAddResult
  update: (id: string, patch: Partial<Omit<DraftBlock, 'id'>>) => void
  remove: (id: string) => void
  move: (id: string, toIndex: number) => void
  reset: (next?: Partial<ReportDraft>) => void
  setBase: (base: DraftBaseProfile) => void
}

/**
 * The run's working draft. `initialBase` is the base profile a new draft
 * starts on (the page's audience).
 */
export function useReportDraft(testId: string, initialBase: DraftBaseProfile = 'engineer'): UseReportDraft {
  const subscribeRun = useCallback((listener: () => void) => subscribe(testId, listener), [testId])
  const stored = useSyncExternalStore(subscribeRun, () => drafts.get(testId))
  const definition = useMemo(() => stored ?? emptyDraft(initialBase), [initialBase, stored])
  return useMemo(() => ({
    definition,
    add: (block: string, view?: object) => addDraftBlock(testId, block, view, initialBase),
    update: (id: string, patch: Partial<Omit<DraftBlock, 'id'>>) => updateDraftBlock(testId, id, patch),
    remove: (id: string) => removeDraftBlock(testId, id),
    move: (id: string, toIndex: number) => moveDraftBlock(testId, id, toIndex),
    reset: (next?: Partial<ReportDraft>) => resetReportDraft(testId, { ...next, base_profile: next?.base_profile ?? drafts.get(testId)?.base_profile ?? initialBase }),
    setBase: (base: DraftBaseProfile) => setDraftBase(testId, base),
  }), [definition, initialBase, testId])
}
