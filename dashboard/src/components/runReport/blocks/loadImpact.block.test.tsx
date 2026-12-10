// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint } from '../../../types'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { loadImpactBlock, snapshotLoadImpact, type LoadImpactBlockView } from './loadImpact'
import LoadImpactStage from './LoadImpactStage'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const START = Date.parse('2026-05-12T20:00:00Z')
// Ten VUsers for the first minute (ART 100 ms), twenty for the second (ART 300 ms).
const recorded = Array.from({ length: 120 }, (_, second) => ({
  time: '', timestampMs: START + second * 1000, vusers: second < 60 ? 10 : 20, avgMs: second < 60 ? 100 : 300, tps: second < 60 ? 10 : 15, errorPct: 0,
}) as MetricsHistoryPoint)

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: null,
  history: [],
  recordedHistory: recorded,
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  startedAt: '2026-05-12T20:00:00Z',
  runStartMs: START,
  scoreboard: { rows: [] },
  ...overrides,
})

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const fakeCapture = vi.fn(async (svg: SVGSVGElement, _meta?: FigureMeta): Promise<CapturedFigure> => ({
  svg_b64: '',
  png_b64: 'iVBORw0KGgo=',
  width: Number(svg.getAttribute('width')),
  height: Number(svg.getAttribute('height')),
  pngWidth: Number(svg.getAttribute('width')),
  pngHeight: Number(svg.getAttribute('height')),
}))

describe('Load impact block', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    fakeCapture.mockClear()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  const stage = async (ctx: BlockContext, view: LoadImpactBlockView) => {
    await act(async () => root.render(<LoadImpactStage ctx={ctx} view={view} />))
  }

  it('captures the 2D summary as the figure and the heatmap\'s cells as a table in its labels', async () => {
    const ctx = context()
    await stage(ctx, {})
    const snapshot = await snapshotLoadImpact(ctx, {}, container, { capture: fakeCapture })
    expect(snapshot.figures).toHaveLength(1)
    // The hidden 2D summary the card's SVG export uses, never a 3D view.
    expect(fakeCapture.mock.calls[0][0].style.display).toBe('none')
    expect(snapshot.figures?.[0].alt).toMatch(/^Load impact, whole run: \d+ metrics by 2 VUser load points \(10 VUsers, 20 VUsers\)/)
    const [table] = snapshot.tables ?? []
    expect(table.columns.map(column => column.label)).toEqual(['Metric', '10 VUsers', '20 VUsers'])
    expect(table.rows.find(row => row[0].startsWith('ART'))).toEqual(['ART (ms)', '100 ms', '300 ms'])
    expect(table.rows[table.rows.length - 1]).toEqual(['Telemetry intervals', '60', '60'])
    expect(snapshot.scope).toBe('Whole run · 120 telemetry intervals · every recorded row')
  })

  it('reads only the window\'s samples', async () => {
    const ctx = context()
    const view = { from: 0, to: 30_000 }
    await stage(ctx, view)
    const snapshot = await snapshotLoadImpact(ctx, view, container, { capture: fakeCapture })
    expect(snapshot.tables?.[0].columns.map(column => column.label)).toEqual(['Metric', '10 VUsers'])
    expect(snapshot.notes).toContain('One observed load level: load sensitivity cannot be assessed from this run.')
    expect(snapshot.scope).toMatch(/^Window 0:00:00–0:00:30 from run start · 31 telemetry intervals/)
  })

  it('maps a window and is unavailable without recorded load', () => {
    expect(loadImpactBlock.pickView({ from: 1000, to: 5000, graphs: ['vusers'] })).toEqual({ from: 1000, to: 5000 })
    expect(loadImpactBlock.toDefinitionView({ from: 1000, to: 5000 })).toEqual({ window: { mode: 'absolute', from_ms: 1000, to_ms: 5000 } })
    expect(loadImpactBlock.available(context({ recordedHistory: [] }))).toBe(false)
    expect(loadImpactBlock.available(context({ recordedHistory: undefined }))).toBe(false)
    expect(loadImpactBlock.available(context())).toBe(true)
  })
})
