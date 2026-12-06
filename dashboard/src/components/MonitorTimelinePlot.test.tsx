// @vitest-environment jsdom
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { AnalysisPoint } from '../types/analysis'
import MonitorTimelinePlot from './MonitorTimelinePlot'

interface ExportRow { time: number; monitor?: number | null; point?: AnalysisPoint }
interface ExportProps {
  rows: ExportRow[]
  axes: { key: string; value: (row: ExportRow) => unknown }[]
  series: { key: string }[]
  context: Record<string, unknown>
  children: ReactNode
}
const capture = vi.hoisted(() => ({ value: undefined as ExportProps | undefined }))
vi.mock('./SeriesChartExport', () => ({ default: (props: ExportProps) => { capture.value = props; return <div>{props.children}</div> } }))
vi.mock('recharts', () => ({
  ResponsiveContainer: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  LineChart: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  Line: () => null, XAxis: () => null, YAxis: () => null, Tooltip: () => null,
  ReferenceLine: ({ y, yAxisId, label }: { y?: number; yAxisId?: string; label?: { value?: string } }) => <span data-testid="sla-line" data-y={String(y)} data-axis={yAxisId}>{label?.value}</span>,
}))
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
let root: Root; let container: HTMLElement
beforeEach(() => { container = document.createElement('div'); root = createRoot(container); capture.value = undefined })
afterEach(() => act(() => root.unmount()))

it('retains displayed zero and provenance in the chart export', async () => {
  const point: AnalysisPoint = { timestamp_utc: '2026-10-03T12:00:00Z', source: 'source', metric_name: 'calls', unit: 'count', value: 0, quality: 'valid', host: 'node', dimensions: { application: '1' } }
  const selection = { source_id: 'source', metric: 'calls', dimensions: { application: '1' }, window: { from: '2026-10-03T12:00:00Z', to: '2026-10-03T12:01:00Z' } }
  await act(async () => root.render(<MonitorTimelinePlot runId="run" selection={selection} points={[point]} history={[]} />))
  const exported = capture.value!
  expect(exported.rows).toHaveLength(1)
  expect(exported.rows[0].monitor).toBe(0)
  expect(exported.axes.find(axis => axis.key === 'quality')?.value(exported.rows[0])).toBe('valid')
  expect(exported.axes.find(axis => axis.key === 'dimensions')?.value(exported.rows[0])).toEqual({ application: '1' })
  expect(exported.series.map(series => series.key)).toEqual(['monitor', 'load'])
  expect(exported.context).toMatchObject({ run_id: 'run', source: 'source', metric: 'calls', dimensions: { application: '1' }, selection, valid_monitor_samples: 1, observed_monitor_samples: 1 })
})

it('exports only the displayed latest whole-query aggregate', async () => {
  const point: AnalysisPoint = { timestamp_utc: '2026-10-03T12:00:00Z', metric_name: 'calls', unit: 'count', value: 10, quality: 'valid', provider: { name: 'appdynamics', metric_id: 'analytics', bucket_start: '2026-10-03T12:00:00Z', bucket_end: '2026-10-03T12:01:00Z', resolution_seconds: 60, statistic: 'sum', settled: true, aggregation_eligible: true, query_window: true } }
  const latest = { ...point, value: 0, provider: { ...point.provider!, bucket_end: '2026-10-03T12:02:00Z', resolution_seconds: 120 } }
  await act(async () => root.render(<MonitorTimelinePlot points={[point, latest]} history={[]} />))
  expect(container.textContent).toContain('Most recent query window')
  expect(capture.value!.rows).toHaveLength(1)
  expect(capture.value!.rows[0].monitor).toBe(0)
  expect(capture.value!.series.map(series => series.key)).toEqual(['monitor'])
  expect(capture.value!.context).toMatchObject({ valid_monitor_samples: 1, observed_monitor_samples: 1 })
})


it('retains missing evidence in exported population counts and infers the archived run identity', async () => {
  const valid: AnalysisPoint = { run_id: 'archived-run', source: 'source', timestamp_utc: '2026-10-03T12:00:00Z', metric_name: 'calls', unit: 'count', value: 0, quality: 'valid', dimensions: { node: '1' } }
  const missing: AnalysisPoint = { ...valid, timestamp_utc: '2026-10-03T12:01:00Z', value: undefined, quality: 'missing' }
  await act(async () => root.render(<MonitorTimelinePlot points={[valid, missing]} history={[]} />))
  expect(capture.value!.context).toMatchObject({ run_id: 'archived-run', dimensions: { node: '1' }, valid_monitor_samples: 1, observed_monitor_samples: 2 })
  expect(capture.value!.rows.find(row => row.point?.quality === 'missing')?.monitor).toBeNull()
})

it('draws metric SLA limits on the monitor axis and names them in the export', async () => {
  const point: AnalysisPoint = { timestamp_utc: '2026-10-03T12:00:00Z', source: 'source', metric_name: 'cpu_usage', unit: 'percent', value: 40, quality: 'valid' }
  await act(async () => root.render(<MonitorTimelinePlot runId="run" points={[point]} history={[]} slaLines={[{ y: 80, label: 'SLA < 80%' }]} />))
  const lines = Array.from(container.querySelectorAll('[data-testid="sla-line"]'))
  expect(lines.map(line => [line.getAttribute('data-y'), line.getAttribute('data-axis'), line.textContent])).toEqual([['80', 'monitor', 'SLA < 80%']])
  expect(container.textContent).toContain('Metric SLA limit on this series: SLA < 80%.')
  expect(capture.value!.context).toMatchObject({ metric_sla_limits: ['SLA < 80%'] })
})

it('draws no limit and adds nothing to the export without a metric SLA', async () => {
  const point: AnalysisPoint = { timestamp_utc: '2026-10-03T12:00:00Z', source: 'source', metric_name: 'cpu_usage', unit: 'percent', value: 40, quality: 'valid' }
  await act(async () => root.render(<MonitorTimelinePlot runId="run" points={[point]} history={[]} />))
  expect(container.querySelector('[data-testid="sla-line"]')).toBeNull()
  expect(container.textContent).not.toContain('Metric SLA limit')
  expect(capture.value!.context).not.toHaveProperty('metric_sla_limits')
})
