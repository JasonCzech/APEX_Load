// @vitest-environment jsdom

import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint } from '../../../types'
import { transactionChartSeriesKey } from '../../transactionChartSeries'
import { FigureCaptureError, figureFrameLayout, type CapturedFigure, type FigureMeta } from './captureFigure'
import { laneHeading, snapshotTimeline } from './timeline'
import TimelineStage from './TimelineStage'
import {
  pickTimelineView,
  resolveTimelineView,
  steadyStateWindow,
  timelineViewFromDefinition,
  timelineViewToDefinition,
  type TimelineBlockView,
} from './timelineView'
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

const point = (second: number, vusers: number, p95: number): MetricsHistoryPoint => ({
  time: `00:${String(second).padStart(2, '0')}`,
  timestampMs: START + second * 1000,
  vusers,
  tps: 20,
  avgMs: 100,
  errorPct: 0,
  p50: 80,
  p90: 95,
  p95,
  p99: 130,
}) as MetricsHistoryPoint

const history = [point(0, 2, 100), point(1, 5, 110), point(2, 10, 120), point(3, 10, 300), point(4, 10, 140), point(5, 10, 150), point(6, 4, 90)]

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: null,
  history,
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  startedAt: '2026-05-12T20:00:00Z',
  scoreboard: { rows: [] },
  ...overrides,
})

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const fakeCapture = vi.fn(async (svg: SVGSVGElement, meta?: FigureMeta): Promise<CapturedFigure> => ({
  svg_b64: '',
  png_b64: 'iVBORw0KGgo=',
  width: Number(svg.getAttribute('width')),
  height: Number(svg.getAttribute('height')),
  pngWidth: Number(svg.getAttribute('width')) * 2,
  pngHeight: Number(svg.getAttribute('height')) * 2,
}))

describe('timeline block', () => {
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

  const stage = async (ctx: BlockContext, view: TimelineBlockView) => {
    await act(async () => root.render(<TimelineStage ctx={ctx} view={view} />))
  }

  it('draws a line per item in the Filters rail, as the page does, and states the VUsers range and the selection', async () => {
    const keyA = transactionChartSeriesKey('Checkout', 'p95')
    const keyB = transactionChartSeriesKey('Login', 'p95')
    const data = history.map((item, index) => ({ ...item, [keyA]: 200 + index, [keyB]: 50 }) as MetricsHistoryPoint)
    const filters: BlockContext['filters'] = {
      selected: ['Checkout', 'Login'],
      all: ['Checkout', 'Login', 'Search'],
      groups: [],
      allGroups: [],
      groupsOf: () => [],
      displayName: name => name === 'Checkout' ? 'Checkout page' : name,
      vusersMin: 5,
      vusersMax: 10,
    }
    const ctx = context({ history: data, filters })
    // The rail's selection: tx without txOnly.
    const view: TimelineBlockView = { graphs: ['p95'], tx: ['Checkout', 'Login'] }
    await stage(ctx, view)
    const drawn = [...container.querySelectorAll('[data-lane="p95"] path[data-key]')].map(path => path.getAttribute('data-key'))
    expect(drawn).toEqual([keyA, keyB])
    const snapshot = await snapshotTimeline(ctx, view, container, { capture: fakeCapture })
    // The table paired with the p95 figure reads the lines drawn: one per selected item, no whole-run line.
    const [table] = snapshot.tables ?? []
    expect(table.figure_id).toBe('p95')
    expect(table.rows.map(row => row[0])).toEqual([expect.stringMatching(/^Checkout · /), expect.stringMatching(/^Login · /)])
    expect(table.rows[0].slice(1, 4)).toEqual(['200', '203', '206'])
    expect(snapshot.scope).toBe('VUsers 5–10 · Selected transactions: Checkout page, Login')
    expect(timelineViewToDefinition(view)).toEqual({ graphs: ['p95'], transactions: ['Checkout', 'Login'] })

    // Nothing selected: a line per item in the population, and the scope names no selection.
    const all = context({ history: data, filters: { ...filters, selected: [] } })
    await stage(all, { graphs: ['p95'] })
    const whole = await snapshotTimeline(all, { graphs: ['p95'] }, container, { capture: fakeCapture })
    expect(whole.tables?.[0].figure_id).toBe('p95')
    expect(whole.tables?.[0].rows.map(row => row[0])).toEqual([expect.stringMatching(/^Checkout · /), expect.stringMatching(/^Login · /)])
    expect(whole.scope).toBe('VUsers 5–10')
  })

  it('captures one figure per visible lane and names the window in its scope', async () => {
    const ctx = context()
    const view: TimelineBlockView = { graphs: ['vusers', 'p95'], from: 2000, to: 5000 }
    await stage(ctx, view)
    const snapshot = await snapshotTimeline(ctx, view, container, { capture: fakeCapture })
    expect(snapshot.figures?.map(figure => figure.id)).toEqual(['vusers', 'p95'])
    expect(snapshot.figures?.every(figure => figure.alt.length > 0 && figure.png_b64)).toBe(true)
    // The window once: no second "Whole run" for the transaction scope.
    expect(snapshot.scope).toBe('Window 0:00:02–0:00:05 from run start')
    // Each figure carries its lane's heading and legend.
    const meta = fakeCapture.mock.calls[1][1]
    expect(meta?.heading).toBe('P95 response time (ms)')
    expect(meta?.legend?.map(item => item.label)).toEqual(['P95 response time'])
    expect(snapshot.figures?.[1].alt).toContain('Series: P95 response time')
    // Each lane emits a paired summary table directly after its figure: P95 over 0:02–0:05 is 120–300
    // (mean 177.5, whole from 100 like the page's milliseconds).
    expect(snapshot.tables?.map(table => table.figure_id)).toEqual(['vusers', 'p95'])
    const p95Table = snapshot.tables?.find(table => table.figure_id === 'p95')
    const p95Row = p95Table?.rows.find(row => row[0].startsWith('P95'))
    expect(p95Row?.slice(1, 4)).toEqual(['120', '178', '300'])
    expect(fakeCapture).toHaveBeenCalledTimes(2)
  })

  it('includes bracketing intervals in the paired summary table for narrow zoom windows matching the stage', async () => {
    const ctx = context()
    const view: TimelineBlockView = { graphs: ['p95'], from: 2200, to: 2800 }
    await stage(ctx, view)
    const snapshot = await snapshotTimeline(ctx, view, container, { capture: fakeCapture })
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.tables).toHaveLength(1)
    expect(snapshot.tables?.[0].figure_id).toBe('p95')
    expect(snapshot.tables?.[0].rows[0][4]).toBe('2')
  })

  it('draws the page\'s clock axis and says so in its scope and alt text', async () => {
    const ctx = context({ timeAxis: 'clock', runStartMs: Date.parse('2026-05-12T20:00:00Z') })
    const view: TimelineBlockView = { graphs: ['p95'] }
    await stage(ctx, view)
    // The stage's axis control is the page's choice, not the timeline's own elapsed default.
    const pressed = [...container.querySelectorAll('[aria-pressed="true"]')].map(button => button.textContent)
    expect(pressed.some(text => text?.startsWith('Clock time'))).toBe(true)
    const snapshot = await snapshotTimeline(ctx, view, container, { capture: fakeCapture, pageTimeAxis: true })
    expect(snapshot.scope).toMatch(/Clock time \(UTC\)$/)
    expect(snapshot.figures?.[0].alt).toContain('on clock time (UTC)')
    // The section timelines keep their own elapsed axis.
    const section = await snapshotTimeline(ctx, view, container, { capture: fakeCapture })
    expect(section.scope).not.toContain('Clock time')
  })

  it('names the clock axis zone at the run\'s origin, not at capture time', async () => {
    // No run start: the page's control names the zone at the scope origin (winter, EST) even when captured in summer.
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse('2026-07-01T12:00:00Z') })
    try {
      const ctx = context({ timeAxis: 'clock', timeZone: 'America/New_York', runStartMs: undefined, scopeOriginMs: Date.parse('2026-01-12T20:00:00Z') })
      const view: TimelineBlockView = { graphs: ['p95'] }
      await stage(ctx, view)
      const snapshot = await snapshotTimeline(ctx, view, container, { capture: fakeCapture, pageTimeAxis: true })
      expect(snapshot.scope).toMatch(/Clock time \(EST\)$/)
    } finally {
      vi.useRealTimers()
    }
  })

  it('drops a lane this version does not have, with a note', async () => {
    const ctx = context()
    const view: TimelineBlockView = { graphs: ['vusers', 'retired-lane'] }
    await stage(ctx, view)
    const snapshot = await snapshotTimeline(ctx, view, container, { capture: fakeCapture })
    expect(snapshot.figures?.map(figure => figure.id)).toEqual(['vusers'])
    expect(snapshot.notes?.some(note => note.includes('retired-lane'))).toBe(true)
  })

  it('leaves out one lane the report cannot take, and fails when nothing is left', async () => {
    const ctx = context()
    const view: TimelineBlockView = { graphs: ['vusers', 'p95'] }
    await stage(ctx, view)
    const oneTooLarge = vi.fn(async (svg: SVGSVGElement, meta: { title: string }) => {
      if (meta.title.startsWith('P95')) throw new FigureCaptureError('The chart image is over 1 MiB and cannot be added to a report.')
      return fakeCapture(svg)
    })
    const snapshot = await snapshotTimeline(ctx, view, container, { capture: oneTooLarge })
    expect(snapshot.figures?.map(figure => figure.id)).toEqual(['vusers'])
    expect(snapshot.notes?.some(note => note.startsWith('P95 response time: The chart image is over 1 MiB'))).toBe(true)

    // No lane drawn and no summary row: the block is not captured (the builder flags it).
    await stage(ctx, { graphs: [] })
    await expect(snapshotTimeline(ctx, { graphs: [] }, container, { capture: fakeCapture })).rejects.toThrow(/nothing to draw/)
  })

  it('sizes each figure by its framed height (heading and wrapped legend) against the pixel budget', async () => {
    const ctx = context()
    const view: TimelineBlockView = { graphs: ['vusers', 'p95'] }
    await stage(ctx, view)
    const budget = 1_000_000
    const calls: number[] = []
    const record = vi.fn(async (svg: SVGSVGElement, _meta: FigureMeta, options?: { scale?: number }) => {
      calls.push(options?.scale ?? 0)
      return fakeCapture(svg)
    })
    await snapshotTimeline(ctx, view, container, { capture: record as never, pixelBudget: budget })
    const lane = container.querySelector('[data-lane="vusers"]')!
    const legend = [...lane.querySelectorAll('.run-report-timeline-legend > span')].map(span => ({ label: span.textContent!.trim(), color: '' }))
    // The unit is not repeated when it is the lane's own name.
    expect(laneHeading({ title: 'VUsers', unit: 'VUsers' })).toBe('VUsers')
    const frame = figureFrameLayout(760, { heading: 'VUsers', legend })
    expect(calls[0]).toBeCloseTo(Math.sqrt(budget / 2 / (760 * (138 + frame.headingHeight + frame.legendHeight))), 6)
  })

  it('stops when the capture is cancelled', async () => {
    const ctx = context()
    await stage(ctx, {})
    const abort = new AbortController()
    abort.abort()
    await expect(snapshotTimeline(ctx, {}, container, { capture: fakeCapture, signal: abort.signal })).rejects.toThrow('Capture cancelled.')
  })
})

describe('timeline view mapping', () => {
  it('reuses the page view state and maps it to the definition view', () => {
    const page = { graphs: ['vusers', 'p95'], tx: ['Checkout'], txOnly: true, from: 2000, to: 5000, sort: { key: 'p95', dir: 'asc' }, stage: true }
    const view = pickTimelineView(page)
    expect(view).toEqual({ graphs: ['vusers', 'p95'], tx: ['Checkout'], txOnly: true, from: 2000, to: 5000 })
    const definition = timelineViewToDefinition(view, history, '2026-05-12T20:00:00Z')
    expect(definition).toEqual({ graphs: ['vusers', 'p95'], transactions: ['Checkout'], window: { mode: 'absolute', from_ms: 2000, to_ms: 5000 } })
    // The selection reads back as the Filters rail holds it: tx alone.
    expect(timelineViewFromDefinition(definition)).toEqual({ graphs: ['vusers', 'p95'], tx: ['Checkout'], from: 2000, to: 5000 })
  })

  it('holds the Filters rail\'s selection without txOnly, and leaves out the default view', () => {
    expect(timelineViewToDefinition({ tx: ['Checkout', 'Login'] })).toEqual({ transactions: ['Checkout', 'Login'] })
    expect(timelineViewToDefinition({})).toBeUndefined()
    expect(timelineViewToDefinition({ steady: true })).toEqual({ window: { mode: 'steady' } })
    // A one-sided window ends at the recorded end.
    expect(timelineViewToDefinition({ from: 1000 }, history, '2026-05-12T20:00:00Z')).toEqual({ window: { mode: 'absolute', from_ms: 1000, to_ms: 6000 } })
  })

  it('resolves a steady-state window against this run\'s peak load', () => {
    expect(steadyStateWindow(history, '2026-05-12T20:00:00Z')).toEqual({ from: 2000, to: 5000 })
    const { view } = resolveTimelineView({ steady: true }, history, '2026-05-12T20:00:00Z')
    expect(view).toEqual({ from: 2000, to: 5000 })
  })

  it('clamps an absolute window to the recorded range, and shows the whole run for one that misses it', () => {
    const clamped = resolveTimelineView({ from: 4000, to: 60_000 }, history, '2026-05-12T20:00:00Z')
    expect(clamped.view).toEqual({ from: 4000, to: 6000 })
    expect(clamped.notes).toHaveLength(1)
    const missed = resolveTimelineView({ from: 60_000, to: 90_000 }, history, '2026-05-12T20:00:00Z')
    expect(missed.view).toEqual({})
    expect(missed.notes[0]).toContain('whole run')
  })
})
