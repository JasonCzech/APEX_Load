// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint } from '../../../types'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { runShapeBlock, snapshotRunShape, type RunShapeBlockView } from './runShape'
import RunShapeStage from './RunShapeStage'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const START = Date.parse('2026-05-12T20:00:00Z')
const point = (second: number, vusers: number, p95: number): MetricsHistoryPoint => ({
  time: '', timestampMs: START + second * 1000, vusers, tps: 20, avgMs: 100, errorPct: 0, p50: 80, p90: 95, p95, p99: 130,
}) as MetricsHistoryPoint

// Ten VUsers for a minute, then twenty; P95 over the 800 ms limit from 0:40 to 1:20.
const history = Array.from({ length: 121 }, (_, second) => point(second, second < 60 ? 10 : 20, second >= 40 && second <= 80 ? 900 : 500))

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: null,
  history,
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  startedAt: '2026-05-12T20:00:00Z',
  runStartMs: START,
  goalConfig: { p95_latency_ms: 800, max_error_pct: 1 } as BlockContext['goalConfig'],
  sustainedBreachWindows: [{ start: START + 40_000, end: START + 80_000 }],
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

describe('Run shape block', () => {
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

  const stage = async (ctx: BlockContext, view: RunShapeBlockView) => {
    await act(async () => root.render(<RunShapeStage ctx={ctx} view={view} />))
  }

  it('captures the strip with its limit in the scope, and the window summary and breach periods as tables', async () => {
    const ctx = context()
    await stage(ctx, {})
    const snapshot = await snapshotRunShape(ctx, {}, container, { capture: fakeCapture })
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].title).toBe('Run shape: VUsers and P95 response time')
    expect(snapshot.figures?.[0].alt).toMatch(/limit of 800 ms\. Bands mark sustained breaches: 1 period/)
    expect(snapshot.scope).toBe('Whole run · P95 response time limit 800 ms')
    const [summary, breaches] = snapshot.tables ?? []
    expect(summary.columns.map(column => column.label)).toEqual(['Series', 'Min', 'Mean', 'Max'])
    expect(summary.rows).toEqual([['VUsers', '10', '15', '20'], ['P95 (ms)', '500', '636', '900']])
    expect(breaches.columns.map(column => column.label)).toEqual(['From', 'To', 'Duration'])
    expect(breaches.rows).toEqual([['0:40', '1:20', '0:40']])
    expect(snapshot.facts?.find(fact => fact.label === 'Sustained breaches')).toMatchObject({ value: '1', tone: 'bad' })
    expect(snapshot.notes?.some(note => note.startsWith('Load levels: '))).toBe(true)
  })

  it('draws a window of the run with its breach period cut to it', async () => {
    const ctx = context()
    const view = { from: 60_000, to: 120_000 }
    await stage(ctx, view)
    const snapshot = await snapshotRunShape(ctx, view, container, { capture: fakeCapture })
    expect(snapshot.scope).toBe('Window 0:01:00–0:02:00 from run start · P95 response time limit 800 ms')
    expect(snapshot.tables?.[0].rows[0]).toEqual(['VUsers', '20', '20', '20'])
    expect(snapshot.tables?.[1].rows).toEqual([['1:00', '1:20', '0:20']])
    expect(container.querySelectorAll('.rr-run-shape-band')).toHaveLength(1)
  })

  it('maps a window and is unavailable without a history', () => {
    const page = { from: 1000, to: 5000, tx: ['Checkout'], stage: true }
    expect(runShapeBlock.pickView(page)).toEqual({ from: 1000, to: 5000 })
    expect(runShapeBlock.toDefinitionView({ from: 1000, to: 5000 })).toEqual({ window: { mode: 'absolute', from_ms: 1000, to_ms: 5000 } })
    expect(runShapeBlock.toDefinitionView({})).toBeUndefined()
    expect(runShapeBlock.fromDefinitionView({ window: { mode: 'steady' } })).toEqual({ steady: true })
    expect(runShapeBlock.available(context({ history: [] }))).toBe(false)
    expect(runShapeBlock.available(context())).toBe(true)
  })
})
