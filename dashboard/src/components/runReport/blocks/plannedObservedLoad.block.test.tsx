// @vitest-environment jsdom

import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint, TestSummary } from '../../../types'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { loadPhaseRows, plannedObservedLoadBlock, snapshotPlannedObservedLoad } from './plannedObservedLoad'
import PlannedObservedLoadStage from './PlannedObservedLoadStage'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

// Recharts as the browser renders it: a wrapper holding the chart surface.
vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  return {
    Area: () => <path />,
    CartesianGrid: Mock,
    ComposedChart: ({ children }: { children?: ReactNode }) => (
      <div className="recharts-wrapper"><svg className="recharts-surface" width="760" height="240">{children}</svg></div>
    ),
    Line: () => <path />,
    ReferenceArea: () => <path />,
    ReferenceLine: () => <path />,
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
    Tooltip: () => null,
    XAxis: () => null,
    YAxis: Mock,
  }
})

const START = Date.parse('2026-05-12T20:00:00Z')

const test = {
  id: 'run-1',
  name: 'Checkout',
  status: 'completed',
  started_at: '2026-05-12T20:00:00Z',
  ended_at: '2026-05-12T20:01:00Z',
  duration: '60s',
  total_vusers: 10,
  groups: [{ name: 'Shoppers', script_id: 's1', script_name: 'Checkout', vusers: 10, ramp_up: '10s' }],
} as unknown as TestSummary

const sample = (second: number, vusers: number): MetricsHistoryPoint => ({ time: '', timestampMs: START + second * 1000, vusers, tps: 1, avgMs: 1, errorPct: 0 }) as MetricsHistoryPoint
const recordedHistory = [sample(0, 1), sample(5, 5), sample(10, 10), sample(30, 9), sample(59, 10)]

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: null,
  history: [],
  recordedHistory,
  test,
  manifest: null,
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
  ...overrides,
})

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const fakeCapture = vi.fn(async (svg: SVGSVGElement, meta?: FigureMeta): Promise<CapturedFigure> => ({
  svg_b64: '',
  png_b64: 'iVBORw0KGgo=',
  width: 760,
  height: 240,
  pngWidth: 1520,
  pngHeight: 480,
}))

describe('planned and observed load block', () => {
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

  it('captures the page\'s load chart with alt text, its legend and the phase table', async () => {
    const ctx = context()
    await act(async () => root.render(<PlannedObservedLoadStage ctx={ctx} view={{}} />))
    const snapshot = await snapshotPlannedObservedLoad(ctx, container, { capture: fakeCapture })
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].alt).toMatch(/^Planned and observed load: planned peak 10 VUsers over 1:00; observed peak 10 VUsers\./)
    expect(fakeCapture.mock.calls[0][1]?.legend?.map(item => item.label)).toEqual(['Shoppers', 'Observed VUsers'])
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([
      ['Configured VUsers', '10'],
      ['Planned peak VUsers', '10'],
      ['Observed peak VUsers', '10'],
      ['Planned length', '1:00'],
      ['Observed samples', '5'],
      ['Configuration', 'Retained record; may reflect later changes'],
    ])
    const table = snapshot.tables?.[0]
    expect(table?.columns.map(column => column.label)).toEqual(['Phase', 'From', 'To', 'Planned VUsers', 'Observed min', 'Observed max', 'Samples'])
    // The one-VUser-a-second ramp is one row, then the hold.
    expect(table?.rows.map(row => row[0])).toEqual(['Ramp up', 'Hold'])
    expect(table?.rows[1]).toEqual(['Hold', '0:09', '1:00', '10', '9', '10', '3'])
    expect(snapshot.scope).toBe('Whole run · elapsed time from the run start')
    expect(snapshot.notes?.[0]).toMatch(/^The plan is the engine's schedule for the retained configuration/)
  })

  it('groups a staircase into ramps and holds', () => {
    const rows = loadPhaseRows({
      totalSeconds: 100,
      points: [
        { second: 0, total: 0 }, { second: 20, total: 1 }, { second: 21, total: 2 }, { second: 22, total: 3 },
        { second: 23, total: 3 }, { second: 80, total: 2 }, { second: 81, total: 1 }, { second: 82, total: 0 },
      ],
    }, [{ second: 50, vusers: 3 }])
    expect(rows.map(row => [row.phase, row.planned])).toEqual([
      ['Before load', '0'], ['Ramp up', '0 → 3'], ['Hold', '3'], ['Ramp down', '3 → 0'], ['After load', '0'],
    ])
    expect(rows[2]).toMatchObject({ observedMin: 3, observedMax: 3, samples: 1 })
  })

  it('is unavailable without a plan or observed load', () => {
    expect(plannedObservedLoadBlock.toDefinitionView({})).toBeUndefined()
    expect(plannedObservedLoadBlock.available(context())).toBe(true)
    expect(plannedObservedLoadBlock.available(context({ test: undefined }))).toBe(false)
    expect(plannedObservedLoadBlock.available(context({ test: { ...test, groups: [] } as TestSummary, recordedHistory: [] }))).toBe(false)
  })
})
