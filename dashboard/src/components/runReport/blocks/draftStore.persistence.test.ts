import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError } from '../../../hooks/apiClient'
import type { StoredReportDraft } from '../../../hooks/api/useReportDefinitionsApi'
import {
  addDraftBlock,
  clearReportDraftsForTest,
  DRAFT_RETRY_BASE_MS,
  DRAFT_SAVE_DELAY_MS,
  enableReportDraftPersistence,
  flushReportDraft,
  overwriteReportDraft,
  readReportDraft,
  readReportDraftSync,
  reloadReportDraft,
  removeDraftBlock,
  saveDraftBlock,
  setDraftHeaderUnit,
  subscribeReportDraft,
  type ReportDraft,
} from './draftStore'
import { getReportDraft, saveReportDraft } from '../../../hooks/api/useReportDefinitionsApi'

const routes = vi.hoisted(() => ({
  stored: { definition: null, revision: 0 } as StoredReportDraft,
  conflict: false,
  /** The next save fails with 503; 'committed' stores it first, as a lost answer would. */
  failNext: '' as '' | 'lost' | 'committed',
  /** The next save is refused with this status (and Retry-After, in ms). */
  refuseNext: undefined as undefined | { status: number; retryAfterMs?: number },
  saves: [] as Array<{ definition: ReportDraft; expected: number }>,
}))

vi.mock('../../../hooks/api/useReportDefinitionsApi', async importOriginal => ({
  ...await importOriginal<typeof import('../../../hooks/api/useReportDefinitionsApi')>(),
  getReportDraft: vi.fn(async () => JSON.parse(JSON.stringify(routes.stored)) as StoredReportDraft),
  saveReportDraft: vi.fn(async (_testId: string, definition: ReportDraft, expected: number) => {
    routes.saves.push({ definition: JSON.parse(JSON.stringify(definition)) as ReportDraft, expected })
    if (routes.refuseNext) {
      const { status, retryAfterMs } = routes.refuseNext
      routes.refuseNext = undefined
      throw Object.assign(new ApiError('refused', status), { retryAfterMs })
    }
    if (routes.failNext) {
      const committed = routes.failNext === 'committed'
      routes.failNext = ''
      if (committed) routes.stored = { definition, revision: routes.stored.revision + 1, updated_by: 'lead' }
      throw new ApiError('controller unavailable', 503)
    }
    if (routes.conflict || expected !== routes.stored.revision) {
      routes.conflict = false
      throw new ApiError('changed elsewhere', 409)
    }
    routes.stored = { definition, revision: routes.stored.revision + 1, updated_by: 'lead' }
    return routes.stored
  }),
}))

const settle = async () => {
  for (let index = 0; index < 5; index += 1) await Promise.resolve()
}

beforeEach(() => {
  vi.useFakeTimers()
  routes.stored = { definition: null, revision: 0 }
  routes.conflict = false
  routes.failNext = ''
  routes.refuseNext = undefined
  routes.saves = []
  // A page follows the run, so failed saves are retried.
  unsubscribe = subscribeReportDraft('run-1', () => undefined)
})

let unsubscribe = () => undefined as void

afterEach(() => {
  unsubscribe()
  clearReportDraftsForTest()
  vi.useRealTimers()
})

describe('report draft persistence', () => {
  it('reads the stored draft, then saves a change after the pause at the revision it holds', async () => {
    routes.stored = { definition: { name: 'Shared', base_profile: 'executive', blocks: [{ id: 'b1', block: 'section.verdict' }] }, revision: 3 }
    enableReportDraftPersistence('run-1', true)
    expect(readReportDraftSync('run-1').kind).toBe('loading')
    await settle()
    expect(readReportDraft('run-1')?.blocks.map(block => block.id)).toEqual(['b1'])
    expect(readReportDraftSync('run-1').kind).toBe('saved')
    addDraftBlock('run-1', 'card.timeline', { from: 1, to: 2 })
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    expect(readReportDraftSync('run-1').kind).toBe('pending')
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS - 10)
    expect(routes.saves).toHaveLength(0)
    await vi.advanceTimersByTimeAsync(20)
    await settle()
    // Two quick changes are one save.
    expect(routes.saves).toHaveLength(1)
    expect(routes.saves[0].expected).toBe(3)
    expect(routes.saves[0].definition.blocks.map(block => block.block)).toEqual(['section.verdict', 'card.timeline', 'card.kpi_scorecard'])
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'saved', at: undefined, by: 'lead' })
  })

  it('puts blocks added before the stored draft arrived after its blocks', async () => {
    routes.stored = { definition: { name: '', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'section.errors' }, { id: 'b2', block: 'card.timeline' }] }, revision: 1 }
    enableReportDraftPersistence('run-1', true)
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await settle()
    expect(readReportDraft('run-1')?.blocks).toEqual([
      { id: 'b1', block: 'section.errors' },
      { id: 'b2', block: 'card.timeline' },
      { id: 'b3', block: 'card.kpi_scorecard', view: undefined },
    ])
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(routes.saves[0]?.expected).toBe(1)
  })

  it('stops saving on a conflict until the draft is reloaded or overwritten', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()
    routes.conflict = true
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('conflict')
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS * 3)
    expect(routes.saves).toHaveLength(1)
    // Someone else saved meanwhile; overwrite saves this draft at their revision.
    routes.stored = { definition: { name: 'Theirs', base_profile: 'engineer', blocks: [] }, revision: 5 }
    await overwriteReportDraft('run-1')
    await settle()
    expect(routes.saves[routes.saves.length - 1]?.expected).toBe(5)
    expect(routes.stored.revision).toBe(6)
    expect(routes.stored.definition?.blocks).toHaveLength(2)
    // A reload replaces this draft with the stored one.
    routes.stored = { definition: { name: 'Theirs', base_profile: 'audit', blocks: [{ id: 'b1', block: 'section.verdict' }] }, revision: 9 }
    await reloadReportDraft('run-1')
    expect(readReportDraft('run-1')).toEqual({ name: 'Theirs', base_profile: 'audit', blocks: [{ id: 'b1', block: 'section.verdict', view: undefined }] })
    expect(readReportDraftSync('run-1').kind).toBe('saved')
  })

  it('never saves a viewer\'s changes', async () => {
    enableReportDraftPersistence('run-1', false)
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('readonly')
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS * 3)
    expect(routes.saves).toHaveLength(0)
    expect(readReportDraftSync('run-1').kind).toBe('readonly')
  })

  it('re-reads the stored draft when the page comes back with nothing waiting to be saved', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(routes.stored.revision).toBe(1)
    // Someone else saves; the builder opening or the role arriving does not re-read.
    routes.stored = { definition: { name: 'B', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'section.errors' }] }, revision: 2 }
    const reads = vi.mocked(getReportDraft).mock.calls.length
    enableReportDraftPersistence('run-1', true)
    enableReportDraftPersistence('run-1', false)
    enableReportDraftPersistence('run-1', true)
    await settle()
    expect(vi.mocked(getReportDraft).mock.calls.length).toBe(reads)
    // This browser comes back to the run's page: it re-reads.
    enableReportDraftPersistence('run-1', true, { reread: true })
    await settle()
    expect(readReportDraft('run-1')?.blocks.map(block => block.block)).toEqual(['section.errors'])
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    // Saved on top of B's revision, keeping B's block.
    expect(routes.saves[routes.saves.length - 1]?.expected).toBe(2)
    expect(routes.stored.definition?.blocks.map(block => block.block)).toEqual(['section.errors', 'card.kpi_scorecard'])
    // With a change waiting, coming back does not re-read.
    addDraftBlock('run-1', 'card.timeline', undefined)
    enableReportDraftPersistence('run-1', true, { reread: true })
    await settle()
    expect(readReportDraft('run-1')?.blocks).toHaveLength(3)
  })

  it('retries a failed save with the newest draft', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()
    routes.failNext = 'lost'
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('error')
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(routes.stored.definition?.blocks).toHaveLength(2)
    expect(readReportDraftSync('run-1').kind).toBe('saved')
  })

  it('carries on when a save whose answer was lost had been stored', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()
    routes.failNext = 'committed'
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(routes.stored.revision).toBe(1)
    expect(readReportDraftSync('run-1').kind).toBe('error')
    // The retry is refused (revision 0 is stale), but the stored draft is this one.
    await vi.advanceTimersByTimeAsync(DRAFT_RETRY_BASE_MS + 10)
    await settle()
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('saved')
    expect(routes.stored.revision).toBe(2)
  })

  it('lets a save in flight answer before it overwrites', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()
    routes.conflict = true
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    routes.stored = { definition: null, revision: 7 }
    await overwriteReportDraft('run-1')
    await settle()
    expect(routes.saves.map(save => save.expected)).toEqual([0, 7])
    expect(readReportDraftSync('run-1').kind).toBe('saved')
  })

  it('stops on a refusal that would repeat, and waits for Retry-After on a rate limit', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()
    routes.refuseNext = { status: 413 }
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'error', message: 'refused.' })
    await vi.advanceTimersByTimeAsync(120_000)
    expect(routes.saves).toHaveLength(1)
    routes.refuseNext = { status: 429, retryAfterMs: 10_000 }
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(routes.saves).toHaveLength(2)
    await vi.advanceTimersByTimeAsync(9_000)
    expect(routes.saves).toHaveLength(2)
    await vi.advanceTimersByTimeAsync(1_100)
    await settle()
    expect(routes.saves).toHaveLength(3)
    expect(readReportDraftSync('run-1').kind).toBe('saved')
  })

  it('stops retrying when no page follows the run', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()
    routes.failNext = 'lost'
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    unsubscribe()
    unsubscribe = () => undefined
    await vi.advanceTimersByTimeAsync(120_000)
    expect(routes.saves).toHaveLength(1)
    // The page coming back resumes the failed save.
    unsubscribe = subscribeReportDraft('run-1', () => undefined)
    enableReportDraftPersistence('run-1', true, { reread: true })
    await settle()
    expect(routes.saves).toHaveLength(2)
    expect(readReportDraftSync('run-1').kind).toBe('saved')
  })

  it('checks a conflict against every unanswered save since the last confirmed one', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()
    // A is stored but its answer is lost; B is not answered either.
    routes.failNext = 'committed'
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    routes.failNext = 'lost'
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(routes.stored.revision).toBe(1)
    expect(routes.stored.definition?.blocks).toHaveLength(1)
    // C (the retry) is refused at revision 0: the stored draft is A, an
    // unanswered save of this browser, so it carries on from revision 1.
    await vi.advanceTimersByTimeAsync(60_000)
    await settle()
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('saved')
    expect(routes.stored.revision).toBe(2)
    expect(routes.stored.definition?.blocks).toHaveLength(2)
  })

  it('preserves pre-load draft name, base profile and prepend placement during rebase', async () => {
    let resolveLoad!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveLoad = resolve }),
    )
    enableReportDraftPersistence('run-1', true)

    // Pre-load prepend + append + draft metadata edits before GET resolves.
    saveDraftBlock('run-1', {
      block: 'card.kpi_scorecard',
      title: 'Appended KPI',
      draftName: 'Pre-load custom name',
      baseProfile: 'executive',
      placement: { mode: 'append' },
    })
    saveDraftBlock('run-1', {
      block: 'card.timeline',
      title: 'Prepended timeline',
      placement: { mode: 'prepend' },
    })

    resolveLoad({
      definition: {
        name: 'Server name',
        base_profile: 'engineer',
        blocks: [{ id: 'b1', block: 'section.verdict', title: 'Stored verdict' }],
      },
      revision: 4,
    })
    await settle()

    const merged = readReportDraft('run-1')!
    expect(merged.name).toBe('Pre-load custom name')
    expect(merged.base_profile).toBe('executive')
    expect(merged.blocks.map(item => item.block)).toEqual([
      'card.timeline',
      'section.verdict',
      'card.kpi_scorecard',
    ])
  })

  it('keeps readonly sync state if canSave flips to false while a save is in flight', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()

    let resolveSave!: (stored: StoredReportDraft) => void
    vi.mocked(saveReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveSave = resolve }),
    )

    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    expect(readReportDraftSync('run-1').kind).toBe('saving')

    // Another local edit occurs, and then the user's role drops to viewer while PUT is in flight.
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    enableReportDraftPersistence('run-1', false)
    expect(readReportDraftSync('run-1').kind).toBe('readonly')

    resolveSave({
      definition: { name: '', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'card.timeline' }] },
      revision: 1,
    })
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('readonly')
  })

  it('schedules a save for newer edits queued while a non-retryable 413 save is in flight', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()

    let rejectFirstSave!: (error: Error) => void
    vi.mocked(saveReportDraft).mockImplementationOnce(
      (_id, definition, expected) => {
        routes.saves.push({ definition: JSON.parse(JSON.stringify(definition)) as ReportDraft, expected })
        return new Promise<StoredReportDraft>((_resolve, reject) => { rejectFirstSave = reject })
      },
    )

    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    expect(readReportDraftSync('run-1').kind).toBe('saving')

    // Edit while the first save is in flight and let its debounce timer coalesce into inFlightPromise.
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    expect(routes.saves).toHaveLength(1)

    // First save rejects with non-retryable 413: the newer draft must still be saved!
    rejectFirstSave(new ApiError('payload too large', 413))
    await settle()
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()

    expect(routes.saves).toHaveLength(2)
    expect(routes.saves[1].definition.blocks).toHaveLength(2)
    expect(readReportDraftSync('run-1').kind).toBe('saved')
  })

  it('does not duplicate stored blocks when a block is added while a re-read is in flight', async () => {
    routes.stored = { definition: { name: '', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'section.verdict' }, { id: 'b2', block: 'card.timeline' }] }, revision: 1 }
    enableReportDraftPersistence('run-1', true)
    await settle()
    expect(readReportDraft('run-1')?.blocks).toHaveLength(2)

    let resolveReload!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveReload = resolve }),
    )
    const reloading = reloadReportDraft('run-1')
    saveDraftBlock('run-1', { block: 'card.kpi_scorecard', title: 'New' })
    resolveReload({ definition: { name: '', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'section.verdict' }, { id: 'b2', block: 'card.timeline' }] }, revision: 2 })
    await reloading
    await settle()
    expect(readReportDraft('run-1')?.blocks.map(block => block.block)).toEqual(['section.verdict', 'card.timeline', 'card.kpi_scorecard'])
  })

  it('keeps a block removed during a re-read removed when nobody else changed the stored draft, and offers a choice when they did', async () => {
    const storedDraft = (): ReportDraft => ({ name: '', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'section.verdict' }, { id: 'b2', block: 'card.timeline' }] })
    routes.stored = { definition: storedDraft(), revision: 1 }
    enableReportDraftPersistence('run-1', true)
    await settle()

    let resolveReload!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(() => new Promise<StoredReportDraft>(resolve => { resolveReload = resolve }))
    const reloading = reloadReportDraft('run-1')
    removeDraftBlock('run-1', 'b1')
    resolveReload({ definition: storedDraft(), revision: 1 })
    await reloading
    await settle()
    expect(readReportDraft('run-1')?.blocks.map(block => block.id)).toEqual(['b2'])
    expect(readReportDraftSync('run-1').kind).not.toBe('conflict')

    // Someone else changed the stored draft meanwhile: this browser's removal is not merged silently.
    routes.stored = { definition: storedDraft(), revision: 2 }
    await reloadReportDraft('run-1')
    await settle()
    vi.mocked(getReportDraft).mockImplementationOnce(() => new Promise<StoredReportDraft>(resolve => { resolveReload = resolve }))
    const second = reloadReportDraft('run-1')
    removeDraftBlock('run-1', 'b1')
    resolveReload({ definition: { ...storedDraft(), blocks: [...storedDraft().blocks, { id: 'b3', block: 'card.kpi_scorecard' }] }, revision: 3 })
    await second
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('conflict')
  })

  it('treats views that differ only in key order as the same draft, and ignores a remove of a block that is not there', async () => {
    const draftWith = (view: object): ReportDraft => ({ name: '', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'card.timeline', view }] })
    routes.stored = { definition: draftWith({ from: 1, to: 2, graphs: ['vusers'] }), revision: 1 }
    enableReportDraftPersistence('run-1', true)
    await settle()

    let resolveReload!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(() => new Promise<StoredReportDraft>(resolve => { resolveReload = resolve }))
    const reloading = reloadReportDraft('run-1')
    // A remove of an id that is not there changes nothing: no pending save, no structural edit.
    removeDraftBlock('run-1', 'b9')
    expect(readReportDraftSync('run-1').kind).toBe('loading')
    removeDraftBlock('run-1', 'b1')
    resolveReload({ definition: draftWith({ graphs: ['vusers'], to: 2, from: 1 }), revision: 1 })
    await reloading
    await settle()
    expect(readReportDraft('run-1')?.blocks).toEqual([])
    expect(readReportDraftSync('run-1').kind).not.toBe('conflict')
  })

  it('ignores a remove of a block that is not in the draft: no pending save', async () => {
    routes.stored = { definition: { name: '', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'card.timeline' }] }, revision: 1 }
    enableReportDraftPersistence('run-1', true)
    await settle()
    const before = readReportDraft('run-1')
    removeDraftBlock('run-1', 'nope')
    expect(readReportDraft('run-1')).toBe(before)
    expect(readReportDraftSync('run-1').kind).toBe('saved')
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS * 3)
    expect(routes.saves).toHaveLength(0)
  })

  it('keeps readonly sync state if canSave flips to false during overwriteReportDraft', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()

    let resolveGet!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveGet = resolve }),
    )

    const overwritePromise = overwriteReportDraft('run-1')
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('saving')

    enableReportDraftPersistence('run-1', false)
    expect(readReportDraftSync('run-1').kind).toBe('readonly')

    resolveGet({ definition: null, revision: 2 })
    await overwritePromise
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('readonly')
    expect(routes.saves).toHaveLength(0)
  })

  it('preserves saved metadata, conflict and non-retryable 413 across remount role bounces while resuming retryable 503', async () => {
    // 1. Initial load while canSave === false preserves { at, by } once canSave resolves true.
    routes.stored = {
      definition: { name: 'Shared', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'section.verdict' }] },
      revision: 3,
      updated_at: '2026-12-11T19:00:00Z',
      updated_by: 'alice',
    }
    enableReportDraftPersistence('run-1', false, { reread: true })
    await settle()
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'readonly' })

    enableReportDraftPersistence('run-1', true)
    expect(readReportDraftSync('run-1')).toEqual({
      kind: 'saved',
      at: '2026-12-11T19:00:00Z',
      by: 'alice',
    })
    expect(routes.saves).toHaveLength(0)

    // 2. Conflict survives remount role bounce (false w/ reread -> true) with zero extra PUTs.
    routes.conflict = true
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'conflict' })
    expect(routes.saves).toHaveLength(1)

    enableReportDraftPersistence('run-1', false, { reread: true })
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'readonly' })
    enableReportDraftPersistence('run-1', true)
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'conflict' })
    await flushReportDraft('run-1')
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS * 3)
    await settle()
    expect(routes.saves).toHaveLength(1)

    // Clear conflict via reload, then verify non-retryable 413 survives remount role bounce with zero extra PUTs.
    await reloadReportDraft('run-1')
    routes.saves = []
    routes.refuseNext = { status: 413 }
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'error', message: 'refused.' })
    expect(routes.saves).toHaveLength(1)

    enableReportDraftPersistence('run-1', false, { reread: true })
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'readonly' })
    enableReportDraftPersistence('run-1', true)
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'error', message: 'refused.' })
    await vi.advanceTimersByTimeAsync(120_000)
    await settle()
    expect(routes.saves).toHaveLength(1)

    // 3. A genuine new edit clears the 413 refusal; if that save hits a retryable 503 and the page remounts
    // with canSave === false before flipping to true, the 503 save resumes once canSave becomes true.
    routes.failNext = 'lost'
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('error')
    expect(routes.saves).toHaveLength(2)

    // Simulate page unmount -> remount where effective-access starts false and then resolves true.
    unsubscribe()
    unsubscribe = subscribeReportDraft('run-1', () => undefined)
    enableReportDraftPersistence('run-1', false, { reread: true })
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'readonly' })
    await settle()
    expect(routes.saves).toHaveLength(2)

    enableReportDraftPersistence('run-1', true)
    await settle()
    expect(routes.saves).toHaveLength(3)
    expect(readReportDraftSync('run-1').kind).toBe('saved')
  })

  it('serializes edits during overwriteReportDraft so no stale-revision PUT fires and latest draft is saved', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()

    routes.conflict = true
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('conflict')
    routes.saves = []

    let resolveGet!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveGet = resolve }),
    )

    const overwritePromise = overwriteReportDraft('run-1')
    await settle()
    expect(readReportDraftSync('run-1').kind).toBe('saving')

    // Edit while overwriteReportDraft is awaiting getReportDraft and advance past DRAFT_SAVE_DELAY_MS:
    // no stale-revision PUT must fire!
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS * 3)
    await settle()
    expect(routes.saves).toHaveLength(0)

    routes.stored = {
      definition: { name: 'Other user draft', base_profile: 'engineer', blocks: [] },
      revision: 8,
    }
    resolveGet(JSON.parse(JSON.stringify(routes.stored)) as StoredReportDraft)
    await overwritePromise
    await settle()

    expect(routes.saves).toHaveLength(1)
    expect(routes.saves[0].expected).toBe(8)
    expect(routes.saves[0].definition.blocks.map(item => item.block)).toEqual([
      'card.timeline',
      'card.kpi_scorecard',
    ])
    expect(readReportDraftSync('run-1').kind).toBe('saved')
  })

  it('cancels any debounce timer armed during a 409 uncertain check once conflict is confirmed', async () => {
    enableReportDraftPersistence('run-1', true)
    await settle()

    // First save fails with 503 so uncertain holds a candidate snapshot.
    routes.failNext = 'lost'
    addDraftBlock('run-1', 'card.timeline', undefined)
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS + 10)
    await settle()
    expect(routes.saves).toHaveLength(1)

    // Retry hits 409 because someone else saved a different draft at revision 2.
    routes.stored = {
      definition: { name: 'Someone else', base_profile: 'executive', blocks: [{ id: 'b1', block: 'section.verdict' }] },
      revision: 2,
    }
    let resolveUncertainGet!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveUncertainGet = resolve }),
    )

    await vi.advanceTimersByTimeAsync(DRAFT_RETRY_BASE_MS + 10)
    await settle()
    expect(routes.saves).toHaveLength(2)

    // Local edit arrives while flushReportDraft is awaiting getReportDraft during the 409 uncertain check.
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)

    // getReportDraft resolves with the other user's draft -> conflict is confirmed.
    resolveUncertainGet(JSON.parse(JSON.stringify(routes.stored)) as StoredReportDraft)
    await settle()
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'conflict' })

    // Advancing past DRAFT_SAVE_DELAY_MS must NOT fire another PUT.
    await vi.advanceTimersByTimeAsync(DRAFT_SAVE_DELAY_MS * 5)
    await settle()
    expect(routes.saves).toHaveLength(2)
    expect(readReportDraftSync('run-1')).toEqual({ kind: 'conflict' })
  })

  it('clearing header_unit before initial server draft load finishes does not resurrect stored header_unit on rebase', async () => {
    let resolveLoad!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveLoad = resolve }),
    )
    enableReportDraftPersistence('run-1', true)

    // User clears header_unit before initial GET completes.
    setDraftHeaderUnit('run-1', '')

    // Server resolves with an older draft holding a non-empty header_unit.
    resolveLoad({
      definition: { name: 'Server', base_profile: 'engineer', header_unit: 'Legacy Unit', blocks: [] },
      revision: 1,
    })
    await settle()
    expect(readReportDraft('run-1')?.header_unit).toBeUndefined()
  })
})
