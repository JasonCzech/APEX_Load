// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { scalabilityBlock, snapshotScalability, type ScalabilityBlockView } from './scalability'
import ScalabilityStage from './ScalabilityStage'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const report = {
  manifest: {},
  scalability: {
    sla_ms: 800,
    knee_at_vusers: 10,
    sla_crossed_at_vusers: 14,
    points: [
      { stage_index: 0, vusers: 2, throughput: 1.5, p95_ms: 420, p95_group: 'Shoppers' },
      { stage_index: 1, vusers: 10, throughput: 7.25, p95_ms: 610, p95_group: 'Shoppers' },
      { stage_index: 2, vusers: 14, throughput: 7.5, p95_ms: 905, p95_group: 'Shoppers', partial: true },
    ],
  },
} as unknown as RunArchiveReport

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report,
  history: [],
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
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

describe('Scalability block', () => {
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

  const stage = async (ctx: BlockContext, view: ScalabilityBlockView) => {
    await act(async () => root.render(<ScalabilityStage ctx={ctx} view={view} />))
  }

  it('captures the curve as a figure with its points table in the card\'s labels', async () => {
    const ctx = context()
    await stage(ctx, {})
    const snapshot = await snapshotScalability(ctx, {}, container, { capture: fakeCapture })
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].alt).toMatch(/^Scalability: throughput and P95 by VUsers, 3 load stages\. Knee at 10 VUsers/)
    expect(fakeCapture.mock.calls[0][1]?.legend?.map(item => item.label)).toEqual(['Throughput (/s), left', 'P95 response time (ms), right', 'Limit 800 ms'])
    const [table] = snapshot.tables ?? []
    expect(table.columns.map(column => column.label)).toEqual(['VUsers', 'Throughput (/s)', 'P95 (ms)', 'Stage'])
    expect(table.rows).toEqual([
      ['2', '1.5', '420 (Shoppers)', 'Full'],
      ['10', '7.3', '610 (Shoppers)', 'Full'],
      ['14', '7.5', '905 (Shoppers)', 'Partial'],
    ])
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([['Knee', '10 VUsers'], ['SLA crossed', '14 VUsers'], ['P95 limit', '800 ms']])
    expect(snapshot.scope).toBe('3 load stages · P95 limit 800 ms')
    expect(snapshot.notes?.some(note => note.startsWith('Hollow markers are partial stages'))).toBe(true)
  })

  it('captures the table alone in the table mode', async () => {
    const ctx = context()
    await stage(ctx, { mode: 'table' })
    expect(container.querySelector('svg.rr-chart-svg')).toBeNull()
    const snapshot = await snapshotScalability(ctx, { mode: 'table' }, container, { capture: fakeCapture })
    expect(snapshot.figures).toEqual([])
    expect(snapshot.tables?.[0].rows).toHaveLength(3)
    expect(fakeCapture).not.toHaveBeenCalled()
  })

  it('maps its mode and is unavailable for a run without a curve', () => {
    expect(scalabilityBlock.pickView({ mode: 'table', stage: true })).toEqual({ mode: 'table' })
    expect(scalabilityBlock.toDefinitionView({ mode: 'table' })).toEqual({ mode: 'table' })
    expect(scalabilityBlock.toDefinitionView({})).toBeUndefined()
    expect(scalabilityBlock.fromDefinitionView({ mode: 'heatmap' })).toEqual({})
    expect(scalabilityBlock.available(context({ report: { manifest: {} } as unknown as RunArchiveReport }))).toBe(false)
    expect(scalabilityBlock.available(context())).toBe(true)
  })
})
