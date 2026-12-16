import { describe, expect, it } from 'vitest'

import { REPORT_LIMITS, type BlockSnapshot } from '../blocks/types'
import { cleanSnapshotText } from '../blocks/snapshotText'
import { blocksWithoutData, definitionProblem, definitionToDraft, draftToDefinition, fitSnapshotsToRequest, liveDraft, pngPixels, relativeWindowsOnly, snapshotCacheKey, withoutEmptyViewEntries } from './builderModel'
import type { BlockContext } from '../blocks/types'

/** A base64 PNG header claiming width x height. */
function pngHeader(width: number, height: number): string {
  const bytes = new Uint8Array(24)
  bytes.set([137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 73, 72, 68, 82])
  new DataView(bytes.buffer).setUint32(16, width)
  new DataView(bytes.buffer).setUint32(20, height)
  return btoa(String.fromCharCode(...bytes))
}

const figure = (width: number, height: number) => ({ alt: 'chart', png_b64: pngHeader(width, height) })

describe('report builder model', () => {
  it('reads a PNG\'s pixels from its header', () => {
    expect(pngPixels(pngHeader(1640, 276))).toBe(1640 * 276)
    expect(pngPixels('not a png')).toBe(0)
  })

  it('keeps the snapshots that fit one request and names the ones left to their server section', () => {
    const big = (ref: string): BlockSnapshot => ({ ref, figures: Array.from({ length: 6 }, () => figure(10, 10)) })
    const captured = ['b1', 'b2', 'b3', 'b4', 'b5'].map(ref => ({ snapshot: big(ref), pixels: 600 }))
    const { snapshots, dropped } = fitSnapshotsToRequest(captured)
    expect(snapshots.map(snapshot => snapshot.ref)).toEqual(['b1', 'b2', 'b3', 'b4'])
    expect(dropped.get('b5')).toContain(`${REPORT_LIMITS.figuresPerRequest} figures`)
    const pixels = fitSnapshotsToRequest([{ snapshot: { ref: 'a', figures: [figure(1, 1)] }, pixels: 15_000_000 }, { snapshot: { ref: 'b', figures: [figure(1, 1)] }, pixels: 2_000_000 }])
    expect(pixels.snapshots.map(snapshot => snapshot.ref)).toEqual(['a'])
    expect(pixels.dropped.has('b')).toBe(true)
  })

  it('builds an inline definition: no title or note on a server-only block, text cut to the limits', () => {
    const definition = draftToDefinition({
      name: '',
      base_profile: 'executive',
      blocks: [
        { id: 'b1', block: 'section.verdict', title: 'Ours', note: 'Not allowed' },
        { id: 'b2', block: 'card.timeline', title: 'x'.repeat(600), note: 'Line one\nLine two', view: { graphs: ['p95'], tx: ['A'], from: 0, to: 5000 } },
        { id: 'b3', block: 'card.root_cause', view: { anything: true } },
      ],
    }, { population: 'action', history: [] })
    expect(definition.name).toBe('Executive')
    expect(definition.population).toBe('action')
    // EX5: collapsed Transactions export as script transactions; All recorded rows as transaction.
    const draft = { name: '', base_profile: 'engineer' as const, blocks: [{ id: 'b1', block: 'section.verdict' }] }
    expect(draftToDefinition(draft, { population: 'transaction', exportPopulation: 'script', history: [] }).population).toBe('script')
    expect(draftToDefinition(draft, { population: 'transaction', exportPopulation: 'transaction', history: [] }).population).toBe('transaction')
    expect(definition.blocks[0]).toEqual({ id: 'b1', block: 'section.verdict' })
    expect(new TextEncoder().encode(definition.blocks[1].title).byteLength).toBeLessThanOrEqual(REPORT_LIMITS.titleBytes)
    expect(definition.blocks[1].note).toBe('Line one\nLine two')
    // The Filters rail's selection (tx, no txOnly) is part of the timeline's view.
    expect(definition.blocks[1].view).toEqual({ graphs: ['p95'], transactions: ['A'], window: { mode: 'absolute', from_ms: 0, to_ms: 5000 } })
    // An unregistered card carries no view.
    expect(definition.blocks[2]).toEqual({ id: 'b3', block: 'card.root_cause' })
  })

  it('puts "Exactly what I see" on the Engineer base when the page is on Audit', () => {
    expect(liveDraft([{ block: 'card.timeline' }, { block: 'card.unknown' }], 'audit')).toEqual({ name: '', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'card.timeline', view: {} }] })
  })

  it('drops view entries that cleaning emptied, so the route never sees an empty name', () => {
    const bom = String.fromCharCode(0xfeff)
    const definition = draftToDefinition({
      name: '',
      base_profile: 'engineer',
      blocks: [
        { id: 'b1', block: 'card.timeline', view: { tx: [bom, `${bom}Checkout`], txOnly: true } },
        { id: 'b2', block: 'card.timeline', view: { tx: [bom], txOnly: true } },
      ],
    }, { population: 'transaction', history: [] })
    const { definition: cleaned, dropped } = withoutEmptyViewEntries(cleanSnapshotText(definition))
    expect(dropped).toBe(2)
    expect(cleaned.blocks[0].view).toEqual({ transactions: ['Checkout'] })
    expect(cleaned.blocks[1]).toEqual({ id: 'b2', block: 'card.timeline' })
  })

  it('names why a definition cannot be composed', () => {
    expect(definitionProblem({ schema_version: 1, id: '', name: 'x', base_profile: 'engineer', population: '', blocks: [] })).toMatch(/Add a block/)
    expect(definitionProblem({ schema_version: 1, id: '', name: 'x', base_profile: 'engineer', population: '', blocks: [{ id: 'b1', block: 'card.timeline', hidden: true }] })).toMatch(/hidden/)
  })

  it('keeps relative windows only in a template', () => {
    const { definition, widened } = relativeWindowsOnly({ schema_version: 1, id: '', name: 'x', base_profile: 'engineer', population: '', blocks: [
      { id: 'b1', block: 'card.timeline', view: { window: { mode: 'absolute', from_ms: 1000, to_ms: 5000 }, graphs: ['p95'] } },
      { id: 'b2', block: 'card.timeline', view: { window: { mode: 'steady' } } },
      { id: 'b3', block: 'section.verdict' },
    ] })
    expect(widened).toBe(1)
    expect(definition.blocks.map(block => block.view)).toEqual([{ window: { mode: 'full' }, graphs: ['p95'] }, { window: { mode: 'steady' } }, undefined])
  })

  it('finds the cards a run has no data for', () => {
    const ctx = { history: [], kpis: [], scoreboard: { rows: [] } } as unknown as BlockContext
    expect([...blocksWithoutData([{ id: 'b1', block: 'card.timeline' }, { id: 'b2', block: 'section.errors' }, { id: 'b3', block: 'card.kpi_scorecard' }], ctx)]).toEqual(['b1', 'b3'])
  })

  it('captures a block again once late data arrives: the manifest, the findings, the root cause, the time axis', () => {
    const block = { id: 'b1', block: 'card.setup' }
    const base = { testId: 'run-1', population: 'transaction', history: [], kpis: [] } as unknown as BlockContext
    const key = snapshotCacheKey(block, base)
    // The same inputs reuse the capture.
    expect(snapshotCacheKey(block, { ...base })).toBe(key)
    const manifest = {} as BlockContext['manifest']
    const withManifest = snapshotCacheKey(block, { ...base, manifest })
    expect(withManifest).not.toBe(key)
    expect(snapshotCacheKey(block, { ...base, manifest })).toBe(withManifest)
    expect(snapshotCacheKey(block, { ...base, findings: [] })).not.toBe(key)
    // Findings ranked anew with the same content reuse the capture; a changed finding does not.
    const ranked = (severity: 'major' | 'minor') => [{ id: 'F-01', severity, sentence: 'Checkout breached its SLA.' }] as unknown as BlockContext['findings']
    expect(snapshotCacheKey(block, { ...base, findings: ranked('major') })).toBe(snapshotCacheKey(block, { ...base, findings: ranked('major') }))
    expect(snapshotCacheKey(block, { ...base, findings: ranked('major') })).not.toBe(snapshotCacheKey(block, { ...base, findings: ranked('minor') }))
    const rootCause = (revision: number) => ({ loading: false, error: '', response: { state: 'completed', revision, presented: true } }) as unknown as BlockContext['rootCause']
    expect(snapshotCacheKey(block, { ...base, rootCause: rootCause(1) })).not.toBe(snapshotCacheKey(block, { ...base, rootCause: rootCause(2) }))
    expect(snapshotCacheKey(block, { ...base, timeAxis: 'clock' })).not.toBe(key)
  })

  it('captures a block again when a memoized input is replaced, even at the same length', () => {
    const block = { id: 'b1', block: 'card.timeline' }
    const base = { testId: 'run-1', population: 'transaction', history: [], kpis: [] } as unknown as BlockContext
    const key = snapshotCacheKey(block, base)
    // Resource history merged into the points: a new array of the same length.
    expect(snapshotCacheKey(block, { ...base, history: [] })).not.toBe(key)
    const recorded = [] as unknown as BlockContext['recordedHistory']
    expect(snapshotCacheKey(block, { ...base, recordedHistory: recorded })).not.toBe(key)
    expect(snapshotCacheKey(block, { ...base, recordedHistory: recorded })).toBe(snapshotCacheKey(block, { ...base, recordedHistory: recorded }))
    expect(snapshotCacheKey(block, { ...base, baselineTest: {} as BlockContext['baselineTest'] })).not.toBe(key)
    expect(snapshotCacheKey(block, { ...base, sustainedBreachWindows: [] })).not.toBe(key)
    expect(snapshotCacheKey(block, { ...base, slaPoliciesByGroup: {} as BlockContext['slaPoliciesByGroup'] })).not.toBe(key)
    expect(snapshotCacheKey(block, { ...base, goalConfig: {} as BlockContext['goalConfig'] })).not.toBe(key)
  })

  it('propagates header_unit and KPI scorecard mode between draft and definition', () => {
    const def = draftToDefinition({
      name: 'Q4 Signoff',
      header_unit: '  Site Reliability  ',
      base_profile: 'engineer',
      blocks: [{ id: 'b1', block: 'card.kpi_scorecard', view: { mode: 'group' } }],
    }, { population: 'transaction', history: [] })
    expect(def.header_unit).toBe('Site Reliability')
    expect(def.blocks[0].view).toEqual({ mode: 'group' })

    const backToDraft = definitionToDraft(def)
    expect(backToDraft.header_unit).toBe('Site Reliability')
    expect(backToDraft.blocks[0].view).toEqual({ mode: 'group' })

    const baseCtx = { testId: 'run-1', population: 'transaction', history: [], kpis: [] } as unknown as BlockContext
    const kpiOverallKey = snapshotCacheKey({ id: 'b1', block: 'card.kpi_scorecard', view: { mode: 'overall' } }, baseCtx)
    const kpiGroupKey = snapshotCacheKey({ id: 'b1', block: 'card.kpi_scorecard', view: { mode: 'group' } }, baseCtx)
    expect(kpiGroupKey).not.toBe(kpiOverallKey)
  })
})
