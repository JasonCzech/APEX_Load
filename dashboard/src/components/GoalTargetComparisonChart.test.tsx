// @vitest-environment jsdom
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MetricsHistoryPoint } from '../types'
import GoalTargetComparisonChart from './GoalTargetComparisonChart'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

type Handler = (event: { activeTooltipIndex?: number }) => void
const chart = vi.hoisted(() => ({
  data: [] as Array<Record<string, number | undefined>>,
  lines: [] as Array<{ dataKey: string; connectNulls?: boolean }>,
  areas: [] as string[],
  references: [] as Array<{ x1: number; x2: number; fill: string }>,
  handlers: {} as Record<string, Handler | undefined>,
}))

vi.mock('recharts', () => ({
  ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  ComposedChart: ({ children, data, onMouseDown, onMouseMove, onMouseUp }: { children?: ReactNode; data: Array<Record<string, number | undefined>>; onMouseDown?: Handler; onMouseMove?: Handler; onMouseUp?: Handler }) => {
    chart.data = data
    chart.handlers = { onMouseDown, onMouseMove, onMouseUp }
    return <div>{children}</div>
  },
  ReferenceArea: (props: { x1: number; x2: number; fill: string }) => { chart.references.push(props); return null },
  CartesianGrid: () => null,
  Legend: () => null,
  Tooltip: () => null,
  XAxis: () => null,
  YAxis: () => null,
  Area: ({ dataKey }: { dataKey: string }) => { chart.areas.push(dataKey); return null },
  Line: ({ dataKey, connectNulls }: { dataKey: string; connectNulls?: boolean }) => { chart.lines.push({ dataKey, connectNulls }); return null },
}))

const point = (second: number, values: Record<string, unknown>): MetricsHistoryPoint => ({
  time: `t${second}`, timestampMs: 1_700_000_000_000 + second * 1000, vusers: 4, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p99: null, ...values,
}) as MetricsHistoryPoint

describe('GoalTargetComparisonChart', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    Object.assign(chart, { data: [], lines: [], areas: [], references: [], handlers: {} })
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
    expect(chart.lines.map(line => line.dataKey)).toEqual(expect.arrayContaining(['target', 'achieved', 'attempted']))
    // The target never bridges a stage without one.
    expect(chart.lines.find(line => line.dataKey === 'target')?.connectNulls).toBe(false)
    expect(chart.areas).toEqual(expect.arrayContaining(['bandLow', 'bandSpan', 'vusers']))
    expect(container.querySelector('select')?.textContent).toContain('checkout')
  })

  it('switches to an accessible table', () => {
    act(() => root.render(<GoalTargetComparisonChart history={history} tolerancePct={5} surface="command-center" />))
    const toggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Show table')
    act(() => toggle?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(container.querySelectorAll('table tbody tr')).toHaveLength(20)
    // The table carries each row's window standing, as the chart shades it.
    expect(Array.from(container.querySelectorAll('table thead th')).map(cell => cell.textContent)).toContain('Window')
    expect(container.querySelector('table tbody tr td:last-child')?.textContent).toBe('Under')
    // The table scrolls inside a named region the keyboard can reach, so a narrow card does not clip it.
    const region = container.querySelector('.goal-comparison-table-wrap')
    expect(region?.getAttribute('role')).toBe('region')
    expect(region?.getAttribute('tabindex')).toBe('0')
    expect(region?.getAttribute('aria-label')).toBe('Target vs. achieved throughput table, All groups, Whole run')
    expect(region?.querySelector('table')).not.toBeNull()
  })

  it('shades off-target windows, names the calibration and the span, and selects a dragged window', () => {
    const onSelectWindow = vi.fn()
    const calibration = { groups: { checkout: { group: 'checkout', transactions_per_iter: 1, step1_tps: 1, step1_iter_ms: 1, step1_art_ms: 1, projected_peak_iter_ms: 1, calibrated_cycle_ms: 800, baseline_think_cushion_ms: 0, recommended_peak_vusers: 4, pacing_applied: true } } }
    act(() => root.render(<GoalTargetComparisonChart history={history} tolerancePct={5} surface="run-report" originMs={1_700_000_000_000} intervalLabel="Window 0:00:00–0:00:19 from run start" calibration={calibration} sampled onSelectWindow={onSelectWindow} />))
    // 9 against 10 is 10% under: both windows shade as one band.
    expect(chart.references).toEqual([expect.objectContaining({ x1: 0, x2: 19, fill: 'var(--danger)' })])
    expect(container.querySelector('[data-testid="goal-comparison-scope"]')?.textContent).toBe('Window 0:00:00–0:00:19 from run start')
    expect(container.querySelector('[data-testid="goal-calibration-chip"]')?.textContent).toContain('Calibrated · 800 ms cycle')
    expect(container.textContent).toContain('Sampled')
    act(() => chart.handlers.onMouseDown?.({ activeTooltipIndex: 2 }))
    act(() => chart.handlers.onMouseMove?.({ activeTooltipIndex: 8 }))
    act(() => chart.handlers.onMouseUp?.({}))
    expect(onSelectWindow).toHaveBeenCalledWith({ from: 2000, to: 8000 })
  })

  it('labels a trimmed live history by the span it still holds', () => {
    act(() => root.render(<GoalTargetComparisonChart history={history} tolerancePct={5} surface="command-center" originMs={1_700_000_000_000} windowAnchor="origin" historyTrimmed calibration={null} />))
    expect(container.querySelector('[data-testid="goal-comparison-scope"]')?.textContent).toBe('Last 19 s')
    expect(container.querySelector('[data-testid="goal-calibration-chip"]')?.textContent).toContain('Uncalibrated')
    // The first window may be partial: only the second is judged.
    expect(container.textContent).toContain('0 of 1')
  })

  it('leaves receipts of groups the run no longer has out of the chip', () => {
    const receipt = { group: 'removed', transactions_per_iter: 1, step1_tps: 1, step1_iter_ms: 1, step1_art_ms: 1, projected_peak_iter_ms: 1, calibrated_cycle_ms: 800, baseline_think_cushion_ms: 0, recommended_peak_vusers: 4, pacing_applied: true }
    act(() => root.render(<GoalTargetComparisonChart history={history} tolerancePct={5} surface="command-center" calibration={{ groups: { removed: receipt } }} calibrationGroupNames={['checkout']} />))
    expect(container.querySelector('[data-testid="goal-calibration-chip"]')?.textContent).toContain('Uncalibrated')
  })

  it('says so when nothing was measured against a target', () => {
    act(() => root.render(<GoalTargetComparisonChart history={[point(0, { tps: 5 })]} tolerancePct={5} surface="run-report" compact />))
    expect(container.textContent).toContain('No throughput has been measured against a target yet.')
  })
})
