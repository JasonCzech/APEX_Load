import { afterEach, describe, expect, it } from 'vitest'

import {
  addDraftBlock,
  clearReportDraftsForTest,
  MAX_DRAFT_BLOCKS,
  moveDraftBlock,
  nextDraftBlockId,
  readReportDraft,
  removeDraftBlock,
  resetReportDraft,
  updateDraftBlock,
} from './draftStore'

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
})
