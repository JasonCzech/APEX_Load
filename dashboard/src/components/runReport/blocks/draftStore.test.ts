import { afterEach, describe, expect, it } from 'vitest'

import {
  addDraftBlock,
  clearReportDraftsForTest,
  MAX_BLOCK_NOTE_BYTES,
  MAX_BLOCK_TITLE_BYTES,
  MAX_DRAFT_BLOCKS,
  MAX_DRAFT_NAME_BYTES,
  MAX_HEADER_UNIT_BYTES,
  moveDraftBlock,
  nextDraftBlockId,
  readReportDraft,
  removeDraftBlock,
  resetReportDraft,
  saveDraftBlock,
  setDraftHeaderUnit,
  setDraftName,
  updateDraftBlock,
} from './draftStore'
import { utf8Bytes } from './snapshotText'

afterEach(() => clearReportDraftsForTest())

const ids = (testId: string) => readReportDraft(testId)?.blocks.map(block => block.id)

describe('report draft store', () => {
  it('adds blocks with unique ids and a copy of the view', () => {
    const view = { graphs: ['vusers'], from: 1000, to: 2000 }
    expect(addDraftBlock('run-1', 'card.timeline', view, 'executive')).toEqual({ ok: true, count: 1, id: 'b1' })
    view.graphs.push('p95')
    // The same card twice, with another view, is allowed.
    expect(addDraftBlock('run-1', 'card.timeline', { graphs: ['p99'] })).toEqual({ ok: true, count: 2, id: 'b2' })
    const draft = readReportDraft('run-1')!
    expect(draft.base_profile).toBe('executive')
    expect(draft.blocks[0].view).toEqual({ graphs: ['vusers'], from: 1000, to: 2000 })
    // Drafts are per run.
    expect(readReportDraft('run-2')).toBeUndefined()
  })

  it('atomically saves block title, note, placement, draft name and base profile', () => {
    expect(saveDraftBlock('run-1', {
      block: 'card.kpi_scorecard',
      title: 'Headline KPIs',
      note: 'Steady-state target met.',
      draftName: 'Release 24.4 sign-off',
      baseProfile: 'executive',
    })).toEqual({ ok: true, count: 1, id: 'b1', position: 1, replaced: false })

    // Prepend places the new block at index 0 while updating the base profile.
    expect(saveDraftBlock('run-1', {
      block: 'card.timeline',
      view: { from: 0, to: 5000 },
      title: 'Ramp-up window',
      placement: { mode: 'prepend' },
      baseProfile: 'engineer',
    })).toEqual({ ok: true, count: 2, id: 'b2', position: 1, replaced: false })

    const draft = readReportDraft('run-1')!
    expect(draft.name).toBe('Release 24.4 sign-off')
    expect(draft.base_profile).toBe('engineer')
    expect(draft.blocks.map(block => ({ id: block.id, block: block.block, title: block.title, note: block.note }))).toEqual([
      { id: 'b2', block: 'card.timeline', title: 'Ramp-up window', note: undefined },
      { id: 'b1', block: 'card.kpi_scorecard', title: 'Headline KPIs', note: 'Steady-state target met.' },
    ])
  })

  it('replaces an existing block in place, including at the 40-block cap, and refuses missing targets', () => {
    for (let index = 0; index < MAX_DRAFT_BLOCKS; index += 1) {
      addDraftBlock('run-1', index === 2 ? 'card.timeline' : 'card.kpi_scorecard', { step: index })
    }
    updateDraftBlock('run-1', 'b3', { hidden: true, title: 'Old title' })

    // Replacing b3 at the 40-block cap succeeds, preserves its position, and unhides it.
    expect(saveDraftBlock('run-1', {
      block: 'card.timeline',
      view: { from: 1000, to: 3000 },
      title: 'Updated timeline',
      note: 'Zoomed onto spike',
      placement: { mode: 'replace', targetId: 'b3' },
    })).toEqual({ ok: true, count: MAX_DRAFT_BLOCKS, id: 'b3', position: 3, replaced: true })

    const replaced = readReportDraft('run-1')!.blocks[2]
    expect(replaced).toEqual({
      id: 'b3',
      block: 'card.timeline',
      title: 'Updated timeline',
      note: 'Zoomed onto spike',
      view: { from: 1000, to: 3000 },
    })

    const missing = saveDraftBlock('run-1', {
      block: 'card.timeline',
      placement: { mode: 'replace', targetId: 'b999' },
    })
    expect(missing.ok).toBe(false)
  })

  it('clips multi-byte UTF-8 draft names, block titles and notes to server byte caps', () => {
    const emojiStream = '🔥'.repeat(2000)
    saveDraftBlock('run-1', {
      block: 'card.timeline',
      title: emojiStream,
      note: emojiStream,
      draftName: emojiStream,
    })
    const draft = readReportDraft('run-1')!
    expect(utf8Bytes(draft.name)).toBeLessThanOrEqual(MAX_DRAFT_NAME_BYTES)
    expect(utf8Bytes(draft.blocks[0].title!)).toBeLessThanOrEqual(MAX_BLOCK_TITLE_BYTES)
    expect(utf8Bytes(draft.blocks[0].note!)).toBeLessThanOrEqual(MAX_BLOCK_NOTE_BYTES)

    setDraftName('run-1', 'Checkout load review ')
    expect(readReportDraft('run-1')?.name).toBe('Checkout load review ')
  })

  it('moves, updates and removes blocks', () => {
    for (const block of ['card.kpi_scorecard', 'card.timeline', 'card.sla_scoreboard']) addDraftBlock('run-1', block, undefined)
    moveDraftBlock('run-1', 'b3', 0)
    expect(ids('run-1')).toEqual(['b3', 'b1', 'b2'])
    moveDraftBlock('run-1', 'b3', 99)
    expect(ids('run-1')).toEqual(['b1', 'b2', 'b3'])
    updateDraftBlock('run-1', 'b2', { title: 'Zoomed timeline', hidden: true })
    expect(readReportDraft('run-1')?.blocks[1]).toMatchObject({ title: 'Zoomed timeline', hidden: true })
    removeDraftBlock('run-1', 'b1')
    expect(ids('run-1')).toEqual(['b2', 'b3'])
    // A new block never reuses a removed id's number below the highest.
    expect(addDraftBlock('run-1', 'card.timeline', undefined)).toMatchObject({ id: 'b4' })
  })

  it('resets to a template or to nothing', () => {
    addDraftBlock('run-1', 'card.timeline', undefined, 'engineer')
    resetReportDraft('run-1', { base_profile: 'audit', blocks: [{ id: 'b1', block: 'section.verdict' }] })
    expect(readReportDraft('run-1')).toEqual({ name: '', base_profile: 'audit', blocks: [{ id: 'b1', block: 'section.verdict' }] })
    resetReportDraft('run-1')
    expect(readReportDraft('run-1')?.blocks).toEqual([])
    expect(readReportDraft('run-1')?.base_profile).toBe('audit')
  })

  it('refuses a block past the cap', () => {
    for (let index = 0; index < MAX_DRAFT_BLOCKS; index += 1) addDraftBlock('run-1', 'card.timeline', undefined)
    const refused = addDraftBlock('run-1', 'card.timeline', undefined)
    expect(refused.ok).toBe(false)
    expect(refused.count).toBe(MAX_DRAFT_BLOCKS)
    expect(ids('run-1')).toHaveLength(MAX_DRAFT_BLOCKS)
  })

  it('numbers ids past the highest one', () => {
    expect(nextDraftBlockId([])).toBe('b1')
    expect(nextDraftBlockId([{ id: 'b2' }, { id: 'custom' }, { id: 'b9' }])).toBe('b10')
  })

  it('stores and clips header_unit to the 128-byte limit', () => {
    addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    setDraftHeaderUnit('run-1', 'Platform Engineering')
    expect(readReportDraft('run-1')?.header_unit).toBe('Platform Engineering')
    setDraftHeaderUnit('run-1', '🔧'.repeat(80))
    expect(utf8Bytes(readReportDraft('run-1')?.header_unit ?? '')).toBeLessThanOrEqual(MAX_HEADER_UNIT_BYTES)
    setDraftHeaderUnit('run-1', '')
    expect(readReportDraft('run-1')?.header_unit).toBeUndefined()
  })
})
