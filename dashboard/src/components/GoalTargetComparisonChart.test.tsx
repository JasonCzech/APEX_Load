// @vitest-environment jsdom
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MetricsHistoryPoint } from '../types'
import GoalTargetComparisonChart from './GoalTargetComparisonChart'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const chart = vi.hoisted(() => ({ data: [] as Array<Record<string, number | undefined>>, lines: [] as string[], areas: [] as string[] }))

vi.mock('recharts', () => ({
  ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  ComposedChart: ({ children, data }: { children?: ReactNode; data: Array<Record<string, number | undefined>> }) => { chart.data = data; return <div>{children}</div> },
  CartesianGrid: () => null,
  Tooltip: () => null,
  XAxis: () => null,
  YAxis: () => null,
  Area: ({ dataKey }: { dataKey: string }) => { chart.areas.push(dataKey); return null },
  Line: ({ dataKey }: { dataKey: string }) => { chart.lines.push(dataKey); return null },
}))

const point = (second: number, values: Record<string, unknown>): MetricsHistoryPoint => ({
  time: `t${second}`, timestampMs: 1_700_000_000_000 + second * 1000, vusers: 4, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p99: null, ...values,
}) as MetricsHistoryPoint

describe('GoalTargetComparisonChart', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    Object.assign(chart, { data: [], lines: [], areas: [] })
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const history = Array.from({ length: 20 }, (_, second) => point(second, {
    targetTps: 10, tps: 9, attemptedTps: second >= 10 ? 10 : undefined, checkout_targetTps: 10, checkout_tps: 9, checkout_vusers: 4,
  }))

  it('shows the standing and draws target, band, achieved and attempted', () => {
    act(() => root.render(<GoalTargetComparisonChart history={history} tolerancePct={5} surface="run-report" />))
    const text = container.textContent ?? ''
    expect(text).toContain('9.0 / 10.0 TPS')
    expect(text).toContain('10.0% under')
    expect(text).toContain('Windows on target')
    expect(text).toContain('Attempted (with failures)')
    expect(chart.lines).toEqual(expect.arrayContaining(['target', 'achieved', 'attempted']))
    expect(chart.areas).toEqual(expect.arrayContaining(['bandLow', 'bandSpan', 'vusers']))
    expect(container.querySelector('select')?.textContent).toContain('checkout')
  })

  it('switches to an accessible table', () => {
    act(() => root.render(<GoalTargetComparisonChart history={history} tolerancePct={5} surface="command-center" />))
    const toggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Show table')
    act(() => toggle?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(container.querySelectorAll('table tbody tr')).toHaveLength(20)
  })

  it('says so when nothing was measured against a target', () => {
    act(() => root.render(<GoalTargetComparisonChart history={[point(0, { tps: 5 })]} tolerancePct={5} surface="run-report" compact />))
    expect(container.textContent).toContain('No throughput has been measured against a target yet.')
  })
})
