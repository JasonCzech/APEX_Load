// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint, RunArchiveReport } from '../../../types'
import type { ArchiveLatencyDistribution } from '../../../types/latencyDistribution'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { latencyDistributionBlock, snapshotLatencyDistribution, type LatencyDistributionBlockView } from './latencyDistribution'
import LatencyDistributionStage from './LatencyDistributionStage'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mocks = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('../../../hooks/useApi', () => ({ useApi: () => ({ getTestArchiveLatencyDistribution: mocks.get }) }))

const START = Date.parse('2026-11-02T15:00:00Z')
const EDGES = [100, 200, 400, 800, 1600, 3200]

function distribution(overrides: Partial<ArchiveLatencyDistribution> = {}): ArchiveLatencyDistribution {
  return {
    population: 'transaction',
    name: 'CSI_Inquiry',
    count: 1000,
    errors: 2,
    intervals: 10,
    quality: 'sketch',
    expected_count: 1030,
    coverage_pct: 97.09,
    histogram: { edges_ms: EDGES, counts: [20, 180, 560, 200, 40] },
    percentile_curve: [{ p: 50, ms: 520 }, { p: 90, ms: 980 }, { p: 95, ms: 1149 }, { p: 99, ms: 1400 }],
    heatmap: {
      time_edges: [0, 1, 2].map(minute => new Date(START + minute * 60_000).toISOString()),
      latency_edges_ms: EDGES,
      counts: [[10, 100, 300, 80, 10], [10, 80, 260, 120, 30]],
    },
    ...overrides,
  }
}

const history = [0, 60, 120].map(second => ({ time: '', timestampMs: START + second * 1000, vusers: 5, p95: 900 }) as MetricsHistoryPoint)

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: { manifest: {} } as unknown as RunArchiveReport,
  history,
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  startedAt: '2026-11-02T15:00:00Z',
  runStartMs: START,
  goalConfig: { p95_latency_ms: 800 } as BlockContext['goalConfig'],
  distributionPopulation: 'script',
  api: { getTestArchiveLatencyDistribution: mocks.get },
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

describe('Latency distribution block', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    fakeCapture.mockClear()
    mocks.get.mockReset()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  const stage = async (ctx: BlockContext, view: LatencyDistributionBlockView) => {
    await act(async () => root.render(<LatencyDistributionStage ctx={ctx} view={view} />))
    await act(async () => { await Promise.resolve() })
  }

  it('asks for the page\'s scope and window, and captures the histogram with its bins and the coverage line in the scope', async () => {
    mocks.get.mockResolvedValue(distribution())
    const ctx = context()
    const view = { tx: 'CSI_Inquiry', from: 60_000, to: 120_000 }
    await stage(ctx, view)
    const snapshot = await snapshotLatencyDistribution(ctx, view, container, { capture: fakeCapture })
    // The snapshot and the stage's card ask the same question.
    const query = { population: 'script', name: 'CSI_Inquiry', from: '2026-11-02T15:01:00.000Z', to: '2026-11-02T15:02:00.000Z' }
    expect(mocks.get).toHaveBeenCalledWith('run-1', query, expect.anything())
    expect(mocks.get.mock.calls.every(call => JSON.stringify(call[1]) === JSON.stringify(query))).toBe(true)
    expect(snapshot.scope).toMatch(/^Latency distribution for: CSI_Inquiry · Window 0:01:00–0:02:00 from run start · 1,000 samples · Covers 97% of the run's 1,030 samples/)
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].id).toBe('latency-histogram')
    const [table] = snapshot.tables ?? []
    expect(table.columns.map(column => column.label)).toEqual(['Response time', 'Samples'])
    expect(table.rows[2]).toEqual(['400 ms–800 ms', '560'])
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([['Samples', '1,000'], ['P50', '520 ms'], ['P95', '1,149 ms'], ['P99', '1,400 ms'], ['Limit', '800 ms']])
  })

  it('draws the chosen view: the heatmap\'s table has one row per time column', async () => {
    mocks.get.mockResolvedValue(distribution())
    const ctx = context()
    await stage(ctx, { mode: 'heatmap' })
    expect(container.querySelector('[aria-pressed="true"]')?.textContent).toBe('Over time')
    const snapshot = await snapshotLatencyDistribution(ctx, { mode: 'heatmap' }, container, { capture: fakeCapture })
    expect(snapshot.figures?.[0].title).toBe('Latency distribution over time')
    expect(snapshot.tables?.[0].columns.map(column => column.label)).toEqual(['From', 'To', 'Samples', 'P95'])
    expect(snapshot.tables?.[0].rows.map(row => row.slice(0, 3))).toEqual([['0:00', '1:00', '500'], ['1:00', '2:00', '500']])
    expect(snapshot.scope).toMatch(/^Latency distribution for: All transactions · Whole run/)
  })

  it('says so when the run kept no distributions', async () => {
    mocks.get.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))
    const snapshot = await snapshotLatencyDistribution(context(), {}, null)
    expect(snapshot.notes).toEqual(['Latency distributions were not captured for this run.'])
    expect(snapshot.figures).toEqual([])
  })

  it('maps its mode, window and one transaction, and is unavailable without a report', () => {
    const page = { graphs: ['vusers'], tx: ['Checkout'], txOnly: true, from: 1000, to: 5000, mode: 'curve', stage: true }
    const view = latencyDistributionBlock.pickView(page)
    expect(view).toEqual({ from: 1000, to: 5000, tx: 'Checkout', mode: 'curve' })
    expect(latencyDistributionBlock.toDefinitionView(view)).toEqual({ mode: 'curve', window: { mode: 'absolute', from_ms: 1000, to_ms: 5000 }, transactions: ['Checkout'] })
    // Several transactions on the timeline: the distribution is of all of them.
    expect(latencyDistributionBlock.pickView({ tx: ['A', 'B'] })).toEqual({})
    expect(latencyDistributionBlock.available(context({ report: null }))).toBe(false)
    expect(latencyDistributionBlock.available(context())).toBe(true)
  })
})
