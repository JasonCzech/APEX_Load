// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import type { BrowserInteractionAnalysis, BrowserInteractionHeatmap } from '../browserInteractionsModel'
import type { CapturedFigure } from './captureFigure'
import { interactionMapBlock, snapshotInteractionMap } from './interactionMap'
import InteractionMapStage from './InteractionMapStage'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../../../hooks/apiClient', () => ({ request: mocks.request }))

const heatmap = (key: string, points: number, extra: Partial<BrowserInteractionHeatmap> = {}): BrowserInteractionHeatmap => ({
  key, route: `/${key}`, layout_revision: 'L1', viewport_width: 1280, viewport_height: 720, orientation: 'landscape', engine: 'chromium', device_profile: '',
  columns: 16, rows: 9, cells: points ? [[1, 2, points]] : [], points, by_kind: {}, by_provenance: {}, ...extra,
})

const analysis = (extra: Partial<BrowserInteractionAnalysis> = {}): BrowserInteractionAnalysis => ({
  run_id: 'run-1', version: 'browser_interaction_patterns.v4', status: 'ready',
  thresholds: { repeat_min_gestures: 3, repeat_window_ms: 1500, repeat_radius_px: 24, heatmap_grid: 16 },
  coverage: { interactions: 40, records: 40, dropped: 2, incomplete: false, by_provenance: { scripted: 40 }, mapped: 38, pattern_eligible: 30, excluded: { no_point: 2 } },
  patterns: [{ id: 'p1', kind: 'retry', provenance: 'scripted', route: '/cart', action_name: 'Pay', count: 3, start: '', end: '', detail: '3 tries', interactions: ['a', 'b', 'c'] }],
  heatmaps: [heatmap('cart', 12, { targets: [{ role: 'button', label_sha256: 'abcdef0123456789', count: 4 }] }), heatmap('empty', 0)],
  notes: ['Grid cells are abstract.'],
  ...extra,
})

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1', report: {} as RunArchiveReport, history: [], kpis: [], population: 'transaction', populationLabel: 'Transactions', timeZone: 'UTC', scoreboard: { rows: [] },
  hasBrowserEvidence: true, ...overrides,
})

const fakeCapture = vi.fn(async (svg: SVGSVGElement): Promise<CapturedFigure> => ({
  svg_b64: '', png_b64: 'iVBORw0KGgo=', width: Number(svg.getAttribute('width')), height: Number(svg.getAttribute('height')), pngWidth: 512, pngHeight: 288,
}))

describe('interaction map block', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    fakeCapture.mockClear()
    mocks.request.mockReset()
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('fetches once for the stage and the snapshot, and captures the patterns, heatmaps and their grids', async () => {
    mocks.request.mockResolvedValue(analysis())
    const ctx = context()
    await act(async () => root.render(<InteractionMapStage ctx={ctx} view={{}} />))
    const snapshot = await snapshotInteractionMap(ctx, container, { capture: fakeCapture })
    expect(mocks.request).toHaveBeenCalledTimes(1)
    expect(mocks.request).toHaveBeenCalledWith('/tests/run-1/archive/browser-interactions', expect.anything())
    expect(snapshot.scope).toBe('Interaction patterns · 40 recorded gestures')
    expect(snapshot.facts?.map(fact => fact.label)).toEqual(['Recorded gestures', 'Mapped', 'Dropped', 'Qualifying gestures', 'Patterns found', 'Heatmaps'])
    expect(snapshot.facts?.[0].value).toBe('40 (40 scripted)')
    expect(snapshot.tables?.map(table => table.caption)).toEqual(['Interaction patterns found', 'Heatmaps', 'Keyboard targets'])
    expect(snapshot.tables?.[0].rows[0]).toEqual(['Retry', 'scripted', '/cart', 'Pay', '3', '3 tries'])
    expect(snapshot.tables?.[1].rows[0]).toEqual(['/cart', '1280×720 landscape', 'chromium / default', 'L1', '12', '4', '—'])
    expect(snapshot.tables?.[2].rows[0]).toEqual(['/cart', 'button', 'abcdef012345', '4'])
    expect(snapshot.notes).toContain('Not mapped: 2 no point.')
    // Only the map with pointer gestures is drawn.
    expect(snapshot.figures?.map(figure => figure.id)).toEqual(['heatmap-cart'])
    expect(snapshot.figures?.[0].alt).toContain('Dispatch grid for /cart: 12 gestures in 1 cells')
  })

  it('says the run recorded no interaction evidence', async () => {
    mocks.request.mockResolvedValue(analysis({ status: 'not_captured' }))
    const ctx = context()
    await act(async () => root.render(<InteractionMapStage ctx={ctx} view={{}} />))
    const snapshot = await snapshotInteractionMap(ctx, container, { capture: fakeCapture })
    expect(snapshot.notes).toEqual(['This run recorded no interaction evidence.'])
    expect(snapshot.figures).toEqual([])
  })

  it('fails plainly when the archive is not finalized', async () => {
    mocks.request.mockRejectedValue(Object.assign(new Error('the run archive is not finalized'), { status: 409 }))
    await expect(snapshotInteractionMap(context(), null)).rejects.toThrow(/once the run's archive is finalized/)
  })

  it('has no view and is unavailable without browser evidence', () => {
    expect(interactionMapBlock.toDefinitionView({})).toBeUndefined()
    expect(interactionMapBlock.available(context())).toBe(true)
    expect(interactionMapBlock.available(context({ hasBrowserEvidence: false }))).toBe(false)
  })
})
