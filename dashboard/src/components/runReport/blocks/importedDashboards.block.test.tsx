// @vitest-environment jsdom

import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ImportedDashboardGraphsResponse, RunArchiveReport, TestSummary } from '../../../types'
import type { CapturedFigure } from './captureFigure'
import { importedDashboardsBlock, importedDashboardWindow, snapshotImportedDashboards } from './importedDashboards'
import ImportedDashboardsStage from './ImportedDashboardsStage'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  return {
    CartesianGrid: Mock,
    ComposedChart: ({ children }: { children?: ReactNode }) => <div className="recharts-wrapper"><svg className="recharts-surface" width="760" height="176">{children}</svg></div>,
    Line: ({ dataKey }: { dataKey?: string }) => <path data-key={dataKey} />,
    LineChart: Mock,
    ReferenceLine: () => null,
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
    Tooltip: () => null,
    XAxis: () => null,
    YAxis: Mock,
  }
})

const T0 = Date.parse('2026-12-01T10:00:00Z')
const points = (values: number[]) => values.map((value, index) => ({ timestamp: new Date(T0 + index * 15_000).toISOString(), timestamp_ms: T0 + index * 15_000, value }))

const response = (scale = 1): ImportedDashboardGraphsResponse => ({
  enabled: true, configured: true, generated_at: '',
  dashboards: [{
    dashboard_id: 'd1', dashboard_title: 'Node exporter',
    panels: [
      { panel_id: 1, title: 'CPU busy', kind: 'line', unit: '%', series: [{ key: 'a', label: 'node-a', values: points([10 * scale, 20 * scale, 30 * scale]) }] },
      { panel_id: 2, title: 'Uptime', kind: 'single_value', unit: 's', value: 1234.56789, threshold_evaluated: true, threshold_breached: false },
      { panel_id: 3, title: 'Disk', kind: 'line', error: 'query timed out' },
    ],
  }, { dashboard_id: 'd2', dashboard_title: 'Empty', panels: [] }],
})

const test = { id: 'run-1', project_id: 'proj-7', started_at: '2026-12-01T10:00:00Z', ended_at: '2026-12-01T10:30:00Z', status: "COMPLETED" } as unknown as TestSummary
const baselineTest = { ...test, id: 'run-0' } as TestSummary

const context = (get: ReturnType<typeof vi.fn>, overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1', report: {} as RunArchiveReport, history: [], kpis: [], population: 'transaction', populationLabel: 'Transactions', timeZone: 'UTC', scoreboard: { rows: [] },
  api: { getImportedDashboardGraphs: get } as unknown as BlockContext['api'], test, baselineTest, importedDashboardsPresent: true, ...overrides,
})

const fakeCapture = vi.fn(async (svg: SVGSVGElement): Promise<CapturedFigure> => ({
  svg_b64: '', png_b64: 'iVBORw0KGgo=', width: Number(svg.getAttribute('width')), height: Number(svg.getAttribute('height')), pngWidth: 1520, pngHeight: 352,
}))

describe('imported dashboards block', () => {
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

  it('asks over the run window the panels use, quantized to the step bucket', () => {
    expect(importedDashboardWindow(test)).toEqual({ start: '2026-12-01T10:00:00.000Z', end: '2026-12-01T10:30:00.000Z', step_seconds: 5 })
    expect(importedDashboardWindow({ id: 'x' } as TestSummary)).toBeNull()
  })

  it('fetches once per run for the stage and the snapshot, lists every panel and draws the time series', async () => {
    const get = vi.fn((params: { test_id: string }) => Promise.resolve(response(params.test_id === 'run-0' ? 0.5 : 1)))
    const ctx = context(get)
    await act(async () => root.render(<ImportedDashboardsStage ctx={ctx} view={{}} />))
    const snapshot = await snapshotImportedDashboards(ctx, container, { capture: fakeCapture })
    // The run and its baseline, once each.
    expect(get).toHaveBeenCalledTimes(2)
    expect(get).toHaveBeenCalledWith({ project_id: 'proj-7', test_id: 'run-1', start: '2026-12-01T10:00:00.000Z', end: '2026-12-01T10:30:00.000Z', step_seconds: 5 })
    expect(snapshot.scope).toBe('Imported dashboards · 1 dashboard, 3 panels · run window')
    const [panels, latest] = snapshot.tables!
    expect(panels.columns.map(column => column.label)).toEqual(['Dashboard', 'Panel', 'Kind', 'Value', 'Unit', 'Thresholds'])
    expect(panels.rows).toEqual([
      ['Node exporter', 'CPU busy', 'Time series', '1 series', '%', '—'],
      ['Node exporter', 'Uptime', 'Single value', `${(1234.568).toLocaleString(undefined, { maximumFractionDigits: 3 })} s (baseline ${(1234.568).toLocaleString(undefined, { maximumFractionDigits: 3 })} s)`, 's', 'Within thresholds'],
      ['Node exporter', 'Disk', 'Time series', 'query timed out', '—', '—'],
    ])
    expect(latest.rows).toEqual([['Node exporter · CPU busy', 'node-a', '30 %', expect.stringContaining('10:00:30')]])
    expect(snapshot.facts?.find(fact => fact.label === 'Panels with errors')?.value).toBe('1')
    expect(snapshot.figures?.map(figure => figure.id)).toEqual(['panel-d1:1'])
    expect(snapshot.figures?.[0].title).toBe('Node exporter · CPU busy')
    expect(snapshot.figures?.[0].alt).toContain('with the baseline run dashed')
  })

  it('fails plainly when the run has no panels', async () => {
    const get = vi.fn().mockResolvedValue({ enabled: false, configured: false, generated_at: '', dashboards: [] })
    await expect(snapshotImportedDashboards(context(get), null)).rejects.toThrow(/no imported dashboard panels/)
  })

  it('has no view and is unavailable unless the page found panels', () => {
    expect(importedDashboardsBlock.toDefinitionView({})).toBeUndefined()
    expect(importedDashboardsBlock.available(context(vi.fn()))).toBe(true)
    expect(importedDashboardsBlock.available(context(vi.fn(), { importedDashboardsPresent: false }))).toBe(false)
    expect(importedDashboardsBlock.available(context(vi.fn(), { importedDashboardsPresent: null }))).toBe(false)
  })
})
