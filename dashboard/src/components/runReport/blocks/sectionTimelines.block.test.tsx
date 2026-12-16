// @vitest-environment jsdom

import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint, RunArchiveReport } from '../../../types'
import type { CapturedFigure } from './captureFigure'
import ErrorsTimelineStage from './ErrorsTimelineStage'
import InfrastructureTimelineStage from './InfrastructureTimelineStage'
import PhasesTimelineStage from './PhasesTimelineStage'
import { TIMELINE_GRAPHS } from '../timelineGraphModel'
import { errorsTimelineBlock, infrastructureTimelineBlock, phasesTimelineBlock, SECTION_TIMELINE_LANES } from './sectionTimelines'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

// Recharts as the browser renders it: a wrapper holding the chart surface.
vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  return {
    Area: () => <path />,
    CartesianGrid: Mock,
    ComposedChart: ({ children }: { children?: ReactNode }) => (
      <div className="recharts-wrapper"><svg className="recharts-surface" width="760" height="138">{children}</svg></div>
    ),
    Line: ({ dataKey }: { dataKey?: string }) => <path data-key={dataKey} />,
    ReferenceArea: () => <path />,
    ReferenceLine: () => <path />,
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
    Tooltip: () => null,
    XAxis: () => null,
    YAxis: Mock,
  }
})

const START = Date.parse('2026-05-12T20:00:00Z')

const point = (second: number): MetricsHistoryPoint => ({
  time: `00:${String(second).padStart(2, '0')}`,
  timestampMs: START + second * 1000,
  vusers: 10,
  tps: 20,
  avgMs: 100,
  errorPct: second % 2,
  p95: 120,
  errTimeout: second,
  cpuProcess: 40 + second,
  memProcess: 500,
  txDnsMs: 2,
  txServerMs: 80,
}) as MetricsHistoryPoint

const history = Array.from({ length: 7 }, (_, second) => point(second))

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: { metric_populations: { transaction: { transactions: 100, errors: 3 } } } as unknown as RunArchiveReport,
  history,
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  startedAt: '2026-05-12T20:00:00Z',
  scoreboard: { rows: [] },
  ...overrides,
})

const fakeCapture = vi.fn(async (svg: SVGSVGElement): Promise<CapturedFigure> => ({
  svg_b64: '',
  png_b64: 'iVBORw0KGgo=',
  width: Number(svg.getAttribute('width')),
  height: Number(svg.getAttribute('height')),
  pngWidth: Number(svg.getAttribute('width')) * 2,
  pngHeight: Number(svg.getAttribute('height')) * 2,
}))

describe('section timeline blocks', () => {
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

  it('draws the errors section\'s own lanes on the window and captures one figure per lane, with the summary table', async () => {
    const ctx = context()
    const view = errorsTimelineBlock.pickView({ graphs: ['vusers'], tx: ['Checkout'], txOnly: true, from: 1000, to: 5000 })
    // Errors holds the window only: no lanes, no transaction scope.
    expect(view).toEqual({ from: 1000, to: 5000 })
    await act(async () => root.render(<ErrorsTimelineStage ctx={ctx} view={view} />))
    expect([...container.querySelectorAll<HTMLElement>('[data-lane]')].map(lane => lane.dataset.lane)).toEqual(['errors', 'errorTypes'])
    const snapshot = await errorsTimelineBlock.snapshot(ctx, view, container, { capture: fakeCapture } as never)
    expect(snapshot.figures?.map(figure => figure.id)).toEqual(['errors', 'errorTypes'])
    expect(snapshot.figures?.every(figure => figure.alt.length > 0)).toBe(true)
    expect(snapshot.scope).toBe('Window 0:00:01–0:00:05 from run start')
    expect(snapshot.tables?.[0].caption).toBe('Error rate (%) — Window summary')
  })

  it('keeps the infrastructure lanes a reader chose, and the phases block the transaction scope', async () => {
    const ctx = context()
    const infra = infrastructureTimelineBlock.pickView({ graphs: ['cpu'], tx: ['Checkout'], txOnly: true })
    expect(infra).toEqual({ graphs: ['cpu'] })
    await act(async () => root.render(<InfrastructureTimelineStage ctx={ctx} view={infra} />))
    const snapshot = await infrastructureTimelineBlock.snapshot(ctx, infra, container, { capture: fakeCapture } as never)
    expect(snapshot.figures?.map(figure => figure.id)).toEqual(['cpu'])
    expect(snapshot.scope).toBe('Whole run')

    const phases = phasesTimelineBlock.pickView({ graphs: ['cpu'], tx: ['Checkout'], txOnly: true, steady: true })
    expect(phases).toEqual({ tx: ['Checkout'], txOnly: true, steady: true })
    expect(phasesTimelineBlock.toDefinitionView(phases)).toEqual({ transactions: ['Checkout'], window: { mode: 'steady' } })
    await act(async () => root.render(<PhasesTimelineStage ctx={ctx} view={{}} />))
    expect([...container.querySelectorAll<HTMLElement>('[data-lane]')].map(lane => lane.dataset.lane)).toEqual(TIMELINE_GRAPHS.filter(graph => SECTION_TIMELINE_LANES.time.includes(graph.id)).map(graph => graph.id))
  })

  it('is unavailable when the run has nothing for the section', () => {
    expect(phasesTimelineBlock.available(context({ history: history.map(point => ({ ...point, txDnsMs: undefined, txServerMs: undefined }) as MetricsHistoryPoint) }))).toBe(false)
    expect(phasesTimelineBlock.available(context())).toBe(true)
    expect(errorsTimelineBlock.available(context({ report: { metric_populations: { transaction: { transactions: 100, errors: 0 } } } as unknown as RunArchiveReport }))).toBe(false)
    expect(errorsTimelineBlock.available(context())).toBe(true)
    expect(infrastructureTimelineBlock.available(context({ history: [] }))).toBe(false)
  })
})
