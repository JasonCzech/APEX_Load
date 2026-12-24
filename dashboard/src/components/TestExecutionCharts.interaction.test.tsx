// @vitest-environment jsdom

import { act, isValidElement, useCallback, useReducer, useRef, useState } from 'react'
import type { ComponentProps, ReactNode } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ImportedDashboardResult, MetricsHistoryPoint } from '../types'
import { downloadTextFile } from '../utils/fileUtils'
import { metricSlaRouteLatencyLines, type MetricSlaChartLine } from './metricSlaChartLines'
import TestExecutionCharts, { BoundedChartTooltipContent, chartTimeAxisPresentation, formatChartTimeMetricValue, formatMetricTableValue, type GraphCursorState } from './TestExecutionCharts'
import { isDistinctChartZoomSpan, type ChartZoomSpanState } from './commandCenterRightRailState'
import ContinuousStackedArea from './ContinuousStackedArea'
import { transactionChartSeriesKey } from './transactionChartSeries'
import { executionChartZoomReducer, initialExecutionChartZoomState, type ExecutionChartZoomAnchor, type ExecutionChartZoomState } from './testExecutionChartZoomModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('../utils/fileUtils', () => ({
  downloadTextFile: vi.fn(),
}))

vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  const labelText = (label?: string | { value?: string }) => (typeof label === 'string' ? label : label?.value ?? '')
  const labelPosition = (label?: string | { position?: string }) => (typeof label === 'string' ? '' : label?.position ?? '')
  const MockChart = ({
    children,
    data,
    syncId,
    onMouseDown,
    onMouseMove,
    onMouseUp,
  }: {
    children?: ReactNode
    data?: unknown[]
    syncId?: string
    onMouseDown?: (event: { activeLabel?: string; activeTooltipIndex?: number }, domEvent?: unknown) => void
    onMouseMove?: (event: { activeLabel?: string; activeTooltipIndex?: number }) => void
    onMouseUp?: (event?: unknown, domEvent?: unknown) => void
  }) => (
    <svg
      data-testid="mock-chart"
      data-length={String(data?.length ?? '')}
      data-sync-id={syncId ?? ''}
      width="640"
      height="200"
      onMouseDown={domEvent => onMouseDown?.((globalThis as { __mockChartDownState?: unknown }).__mockChartDownState ?? { activeLabel: '10:00:00', activeTooltipIndex: 0 }, domEvent)}
      onMouseMove={() => onMouseMove?.({ activeLabel: '10:00:01', activeTooltipIndex: 1 })}
      onMouseUp={domEvent => onMouseUp?.((globalThis as { __mockChartUpState?: unknown }).__mockChartUpState ?? {}, domEvent)}
    >
      {children}
    </svg>
  )
  const MockTooltip = ({
    content,
    formatter,
    labelFormatter,
    labelStyle,
  }: {
    content?: () => ReactNode
    formatter?: (value: unknown, name: unknown, item?: { dataKey?: string }) => ReactNode | [ReactNode, ReactNode]
    labelFormatter?: (value: string | number) => ReactNode
    labelStyle?: { display?: string }
  }) => {
    const formatted = formatter?.(123.4567, 'TPS')
    const formattedValue = Array.isArray(formatted) ? formatted[0] : formatted
    const formattedMsEntry = formatter?.(1500, 'Average', { dataKey: 'average' })
    const formattedMsValue = Array.isArray(formattedMsEntry) ? formattedMsEntry[0] : formattedMsEntry
    if (content) {
      return (
        <g
          data-testid="mock-tooltip"
          data-content-hidden="true"
          data-label-display={labelStyle?.display ?? ''}
          data-label-text={labelFormatter ? String(labelFormatter('10:00:01') ?? '') : ''}
          data-formatted-value={formattedValue === undefined ? '' : String(formattedValue)}
          data-formatted-ms-value={formattedMsValue === undefined ? '' : String(formattedMsValue)}
        />
      )
    }
    return (
      <g
        data-testid="mock-tooltip"
        data-label-display={labelStyle?.display ?? ''}
        data-label-text={labelFormatter ? String(labelFormatter('10:00:01') ?? '') : ''}
        data-formatted-value={formattedValue === undefined ? '' : String(formattedValue)}
        data-formatted-ms-value={formattedMsValue === undefined ? '' : String(formattedMsValue)}
      />
    )
  }

  return {
    Area: ({ dataKey, name, yAxisId, fill, connectNulls, shape }: { dataKey?: string; name?: string; yAxisId?: string | number; fill?: string; connectNulls?: boolean; shape?: unknown }) => {
      const continuousShape = isValidElement<{ stackKeys: string[] }>(shape) && shape.type === ContinuousStackedArea ? shape : undefined
      return <path data-testid="mock-area" data-key={dataKey} data-name={name} data-y-axis-id={String(yAxisId ?? '')} data-fill={fill ?? ''} data-connect-nulls={String(connectNulls ?? false)} data-gap-shape={continuousShape ? 'continuous-stacked' : undefined} data-gap-stack-keys={continuousShape?.props.stackKeys.join(',')} />
    },
    AreaRevealShape: Mock,
    CartesianGrid: Mock,
    ComposedChart: MockChart,
    Legend: Mock,
    Line: ({
      dataKey,
      name,
      yAxisId,
      stroke,
      strokeWidth,
      strokeDasharray,
      strokeOpacity,
      connectNulls,
      dot,
    }: {
      dataKey?: string
      name?: string
      yAxisId?: string | number
      stroke?: string
      strokeWidth?: number
      strokeDasharray?: string
      strokeOpacity?: number
      connectNulls?: boolean
      dot?: boolean | { r?: number }
    }) => (
      <path
        data-testid="mock-line"
        data-key={dataKey}
        data-name={name}
        data-y-axis-id={String(yAxisId ?? '')}
        data-stroke={stroke ?? ''}
        data-stroke-width={String(strokeWidth ?? '')}
        data-stroke-dasharray={strokeDasharray ?? ''}
        data-stroke-opacity={String(strokeOpacity ?? '')}
        data-connect-nulls={String(connectNulls ?? false)}
        data-dot-radius={typeof dot === 'object' ? String(dot.r ?? '') : ''}
      />
    ),
    LineChart: MockChart,
    ReferenceLine: ({ x, y, yAxisId }: { x?: string | number; y?: string | number; yAxisId?: string | number }) => (
      <path data-testid="mock-reference-line" data-x={String(x ?? '')} data-y={String(y ?? '')} data-y-axis-id={String(yAxisId ?? '')} />
    ),
    ReferenceArea: ({ x1, x2, yAxisId }: { x1?: string | number; x2?: string | number; yAxisId?: string | number }) => (
      <rect data-testid="mock-reference-area" data-x1={String(x1 ?? '')} data-x2={String(x2 ?? '')} data-y-axis-id={String(yAxisId ?? '')} />
    ),
    ResponsiveContainer: ({ children, height }: { children?: ReactNode; height?: number }) => <div data-testid="mock-responsive-container" data-height={String(height ?? '')}>{children}</div>,
    Tooltip: MockTooltip,
    XAxis: ({ dataKey, label }: { dataKey?: string; label?: string | { value?: string; position?: string } }) => (
      <g data-testid="mock-x-axis" data-key={dataKey ?? ''} data-label={labelText(label)} data-label-position={labelPosition(label)} />
    ),
    YAxis: ({
      yAxisId,
      label,
      orientation,
      domain,
      tick,
      ...props
    }: {
      yAxisId?: string | number
      label?: string | { value?: string; position?: string }
      orientation?: string
      domain?: Array<string | number>
      tick?: (props: { x: number; y: number; index: number; payload: { value: number } }) => ReactNode
      'aria-label'?: string
    }) => {
      const firstTick = typeof tick === 'function' ? tick({ x: 10, y: 20, index: 0, payload: { value: 0 } }) : null
      const secondTick = typeof tick === 'function' ? tick({ x: 10, y: 40, index: 1, payload: { value: 100 } }) : null
      const firstTickProps = (firstTick as { props?: Record<string, unknown> } | null)?.props
      return <g
        data-testid="mock-y-axis"
        data-y-axis-id={String(yAxisId ?? '')}
        data-orientation={orientation ?? 'left'}
        data-label={labelText(label)}
        data-label-position={labelPosition(label)}
        data-domain={Array.isArray(domain) ? domain.join('|') : ''}
        data-axis-aria-label={String(firstTickProps?.['aria-label'] ?? props['aria-label'] ?? '')}
      >
        {firstTick}
        {secondTick}
      </g>
    },
  }
})

describe('chartTimeAxisPresentation', () => {
  it('converts millisecond time axes to seconds without changing non-time axes', () => {
    const seconds = chartTimeAxisPresentation('Response time (ms)', 'seconds')
    expect(seconds.label).toBe('Response time (s)')
    expect(seconds.tickFormatter?.(2500)).toBe('2.5')
    expect(formatChartTimeMetricValue(2500, 'ms', 'seconds')).toBe('2.5 s')
    expect(formatChartTimeMetricValue(2500, 'ms', 'milliseconds')).toBe('2,500 ms')

    expect(chartTimeAxisPresentation('Fleet CPU (%)', 'seconds')).toEqual({
      label: 'Fleet CPU (%)',
      tickFormatter: undefined,
    })
    expect(chartTimeAxisPresentation('Route latency (ms)', 'milliseconds')).toEqual({
      label: 'Route latency (ms)',
      tickFormatter: undefined,
    })
  })

  it('converts response-time table values without rounding positive seconds to zero', () => {
    expect(formatMetricTableValue(0.7, 'ms', 'seconds')).toBe('0.0007 s')
    expect(formatMetricTableValue(110, 'ms', 'seconds')).toBe('0.11 s')
    expect(formatMetricTableValue(110, 'ms', 'milliseconds')).toBe('110ms')
    expect(formatMetricTableValue(12, '%', 'seconds')).toBe('12%')
  })
})

describe('TestExecutionCharts context menu', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    vi.mocked(downloadTextFile).mockResolvedValue('saved')
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
  })

  it('opens graph actions from right click and resets zoom', async () => {
    const onResetZoom = vi.fn()

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130 },
            { time: '10:00:01', vusers: 4, tps: 2, avgMs: 110, errorPct: 0, p50: 85, p90: 105, p99: 135 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={onResetZoom}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
        />,
      )
    })

    const firstChart = container.querySelector('.chart-card')
    expect(firstChart).not.toBeNull()

    await act(async () => {
      firstChart?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 100, clientY: 120 }))
    })

    expect(container.querySelector('.chart-context-menu-title')?.textContent).toBe('VUsers')
    expect(menuActionTexts()).toContain('Reset Zoom')
    expect(menuActionTexts()).toContain('Download Snapshot')
    expect(menuActionTexts()).toContain('Export Graph Data')

    await act(async () => {
      firstChart?.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: 130, clientY: 150 }))
      window.dispatchEvent(new Event('scroll'))
    })

    expect(container.querySelector('.chart-context-menu')).not.toBeNull()

    await act(async () => {
      menuButton('Reset Zoom')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onResetZoom).toHaveBeenCalledTimes(1)
    expect(container.querySelector('.chart-context-menu')).toBeNull()
  })

  it('opens graph actions from a keyboard-focusable button and restores focus on Escape', async () => {
    await renderCharts()
    const actionsButton = container.querySelector<HTMLButtonElement>('button[aria-label="VUsers actions"]')
    expect(actionsButton).toBeTruthy()
    if (!actionsButton) return
    actionsButton.focus()

    await act(async () => {
      actionsButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })

    const resetZoom = menuButton('Reset Zoom')
    expect(resetZoom).toBeDefined()
    expect(document.activeElement).toBe(resetZoom)
    expect(actionsButton.getAttribute('aria-expanded')).toBe('true')

    const menuItems = Array.from(container.querySelectorAll<HTMLButtonElement>('.chart-context-menu [role="menuitem"]'))
    await act(async () => {
      resetZoom?.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true }))
    })
    expect(document.activeElement).toBe(menuItems[1])
    await act(async () => {
      menuItems[1]?.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true, cancelable: true }))
    })
    expect(document.activeElement).toBe(resetZoom)

    await act(async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })

    expect(container.querySelector('.chart-context-menu')).toBeNull()
    expect(document.activeElement).toBe(actionsButton)
  })

  it('includes the current run identity in displayed live data exports', async () => {
    await renderCharts(null, true, false, 'run-export-source')
    const card = container.querySelector('.chart-card')
    await act(async () => card?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 100, clientY: 120 })))
    await act(async () => { menuButton('Export Graph Data')?.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve(); await Promise.resolve() })
    expect(vi.mocked(downloadTextFile).mock.calls[0][0]).toContain('run-export-source')
    expect(vi.mocked(downloadTextFile).mock.calls[0][0]).toContain('displayed_samples')
  })

  it('surfaces a native chart export failure from the graph action caller', async () => {
    vi.mocked(downloadTextFile).mockRejectedValueOnce(new Error('native save failed'))
    await renderCharts()

    const firstChart = container.querySelector('.chart-card')
    await act(async () => {
      firstChart?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 100, clientY: 120 }))
    })
    await act(async () => {
      menuButton('Export Graph Data')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(downloadTextFile).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Could not save the chart file: native save failed')
  })

  it('toggles a VUsers overlay line from the graph context menu', async () => {
    await renderCharts()

    const tpsChart = container.querySelectorAll('.chart-card')[1]
    expect(tpsChart?.textContent).toContain('Transactions Per Second')

    await act(async () => {
      tpsChart?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 180, clientY: 160 }))
    })

    expect(container.querySelector('.chart-context-menu-title')?.textContent).toBe('Transactions Per Second')
    expect(menuActionTexts()).toContain('Overlay VUsers')

    await act(async () => {
      menuButton('Overlay VUsers')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.chart-context-menu')).toBeNull()
    const vuserOverlay = container.querySelector('path[data-testid="mock-line"][data-name="Active VUsers"]')
    expect(vuserOverlay).not.toBeNull()
    expect(vuserOverlay?.getAttribute('data-connect-nulls')).toBe('true')
    expect(container.querySelector('path[data-testid="mock-area"][data-name="Active VUsers"]')).toBeNull()
    expect(tpsChart?.textContent).toContain('Active VUsers')
    expect(window.localStorage.getItem('apexload.execution.vuserOverlayCharts')).toBe('["tps"]')

    await act(async () => {
      tpsChart?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 180, clientY: 160 }))
    })

    expect(menuActionTexts()).toContain('Hide VUsers Overlay')
  })

  it('toggles ART and TPS overlay lines from the graph context menu', async () => {
    await renderCharts()

    const vusersChart = container.querySelectorAll('.chart-card')[0]
    expect(vusersChart?.textContent).toContain('VUsers')
    expect(vusersChart?.querySelector('[data-testid="mock-x-axis"]')?.getAttribute('data-label')).toBe('')
    expect(axisLabels(vusersChart)).toEqual([])
    expect(axisAriaLabels(vusersChart)).toContain('Show VUsers axis label')
    const vuserAxis = vusersChart?.querySelector('[data-testid="mock-y-axis"]')
    expect(vuserAxis?.querySelectorAll('[role="button"][tabindex="0"]')).toHaveLength(1)
    expect(vusersChart?.querySelector('path[data-testid="mock-area"][data-key="vusers"]')?.getAttribute('data-connect-nulls')).toBe('true')

    await act(async () => {
      vuserAxis?.querySelector<SVGTextElement>('[role="button"]')?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    })

    expect(container.querySelector('.chart-axis-label-popover-title')?.textContent).toBe('Y-axis')
    expect(container.querySelector('.chart-axis-label-popover-value')?.textContent).toBe('VUsers')

    await act(async () => {
      vusersChart?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 180, clientY: 160 }))
    })

    expect(menuActionTexts()).not.toContain('Overlay VUsers')
    expect(menuActionTexts()).toContain('Overlay ART')
    expect(menuActionTexts()).toContain('Overlay TPS')

    await act(async () => {
      menuButton('Overlay ART')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(vusersChart?.querySelector('path[data-testid="mock-line"][data-name="ART"]')).not.toBeNull()
    expect(vusersChart?.querySelector('.chart-title')?.textContent).toBe('VUsers + ART')
    expect(axisLabels(vusersChart)).toEqual([])
    expect(axisAriaLabels(vusersChart)).toEqual(expect.arrayContaining(['Show VUsers axis label', 'Show ART (ms) axis label']))
    expect(window.localStorage.getItem('apexload.execution.artOverlayCharts')).toBe('["vusers"]')

    await act(async () => {
      vusersChart?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 180, clientY: 160 }))
    })

    expect(menuActionTexts()).toContain('Hide ART Overlay')
    expect(menuActionTexts()).toContain('Overlay TPS')
    expect(container.querySelector('.chart-context-menu-title')?.textContent).toBe('VUsers + ART')

    await act(async () => {
      menuButton('Overlay TPS')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(vusersChart?.querySelector('path[data-testid="mock-line"][data-name="TPS"]')).not.toBeNull()
    expect(vusersChart?.querySelector('.chart-title')?.textContent).toBe('VUsers + ART + TPS')
    expect(axisLabels(vusersChart)).toEqual([])
    expect(axisAriaLabels(vusersChart)).toContain('Show ART (ms) / TPS axis label')
    expect(window.localStorage.getItem('apexload.execution.tpsOverlayCharts')).toBe('["vusers"]')
  })

  it('keeps synced graph tooltips while only the hovered chart displays the time label', async () => {
    await renderCharts()

    const mockCharts = Array.from(container.querySelectorAll('[data-testid="mock-chart"]'))
    expect(mockCharts).toHaveLength(18)
    expect(mockCharts.map(chart => chart.getAttribute('data-sync-id'))).toEqual([...Array(15).fill('metrics'), '', '', ''])
    expect(Array.from(container.querySelectorAll('[data-testid="mock-tooltip"]')).map(tooltip => tooltip.getAttribute('data-label-display'))).toEqual(Array(18).fill('none'))

    const tpsChart = mockCharts[1]
    await act(async () => {
      tpsChart.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await flushAnimationFrame()
    })

    const tooltips = Array.from(container.querySelectorAll('[data-testid="mock-tooltip"]'))
    expect(tooltips.map(tooltip => tooltip.getAttribute('data-label-display'))).toEqual([
      'none',
      '',
      ...Array(16).fill('none'),
    ])
    expect(tooltips.map(tooltip => tooltip.getAttribute('data-label-text'))).toEqual([
      '',
      '10:00:01',
      ...Array(16).fill(''),
    ])
    expect(tooltips.map(tooltip => tooltip.getAttribute('data-formatted-value'))).toEqual([
      ...Array(15).fill('123.46'),
      '123',
      '123',
      '123',
    ])
  })

  it('filters graph series from the metric table rows', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            {
              time: '10:00:00',
              vusers: 2,
              tps: 3,
              avgMs: 100,
              errorPct: 0,
              p50: 80,
              p90: 100,
              p99: 130,
              Checkout_tps: 2,
              Search_tps: 1,
              Checkout_avgMs: 90,
              Search_avgMs: 120,
            },
            {
              time: '10:00:01',
              vusers: 4,
              tps: 6,
              avgMs: 110,
              errorPct: 0,
              p50: 85,
              p90: 105,
              p99: 135,
              Checkout_tps: 4,
              Search_tps: 2,
              Checkout_avgMs: 95,
              Search_avgMs: 125,
            },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup
          groupNames={['Checkout', 'Search']}
          groupColors={['#00a3ff', '#ffaa00']}
        />,
      )
    })

    const tpsChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Transactions Per Second'))
    expect(tpsChart?.querySelector('path[data-testid="mock-line"][data-key="Checkout_tps"]')).not.toBeNull()
    expect(tpsChart?.querySelector('path[data-testid="mock-line"][data-key="Search_tps"]')).not.toBeNull()
    expect(tpsChart?.textContent).toContain('Avg')
    expect(tpsChart?.textContent).toContain('Max')

    const responseChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Response Time (ms)'))
    expect(responseChart?.querySelector('path[data-testid="mock-line"][data-key="avgMs"][data-name="Total"]')).not.toBeNull()
    expect(responseChart?.querySelector('path[data-testid="mock-line"][data-key="Checkout_avgMs"][data-name="Checkout"]')).not.toBeNull()
    expect(responseChart?.querySelector('path[data-testid="mock-line"][data-key="Search_avgMs"][data-name="Search"]')).not.toBeNull()
    expect(responseChart?.textContent).toContain('Total')
    expect(responseChart?.textContent).toContain('Checkout')
    expect(responseChart?.textContent).toContain('Search')

    const checkoutHighlight = Array.from(tpsChart?.querySelectorAll<HTMLButtonElement>('button.chart-metric-name') ?? [])
      .find(button => button.textContent?.includes('Checkout'))
    expect(checkoutHighlight?.getAttribute('aria-pressed')).toBe('false')
    await act(async () => {
      checkoutHighlight?.click()
    })
    expect(checkoutHighlight?.getAttribute('aria-pressed')).toBe('true')

    const checkoutToggle = Array.from(tpsChart?.querySelectorAll<HTMLInputElement>('input[type="checkbox"]') ?? [])
      .find(input => input.getAttribute('aria-label') === 'Show Checkout')
    expect(checkoutToggle).not.toBeUndefined()

    await act(async () => {
      checkoutToggle?.click()
    })

    expect(tpsChart?.querySelector('path[data-testid="mock-line"][data-key="Checkout_tps"]')).toBeNull()
    expect(tpsChart?.querySelector('path[data-testid="mock-line"][data-key="Search_tps"]')).not.toBeNull()
    expect(window.localStorage.getItem('apexload.execution.chartMetricFilters')).toContain('"tps":["tps","Search_tps"]')
  })

  it('connects sparse network phases, emphasis, and overlays without inventing measurements', async () => {
    const base = { vusers: 10, tps: 5, avgMs: 100, errorPct: 0, p50: 80, p90: 120, p99: 160 }
    const samples: MetricsHistoryPoint[] = [
      { ...base, time: '10:00:00', txDnsMs: 2, txConnectMs: 4, txTlsMs: 6, txServerMs: 8, txDownloadMs: 10, txNoResponseMs: 3 },
      { ...base, time: '10:00:01', tps: Number.NaN },
      { ...base, time: '10:00:02', txDnsMs: 6, txConnectMs: 8, txTlsMs: 10, txServerMs: 12, txDownloadMs: 14, txNoResponseMs: 5 },
    ]
    await renderGraphSourceState({ filteredData: samples, activeGraphGroupTab: 'infrastructure', expandedChart: 'tx_network_phases' })
    const chart = container.querySelector<HTMLElement>('[data-chart-id="tx_network_phases"]')!
    const phaseKeys = ['txDnsMs', 'txConnectMs', 'txTlsMs', 'txServerMs', 'txDownloadMs', 'txNoResponseMs']
    for (const [index, key] of phaseKeys.entries()) {
      const area = chart.querySelector(`path[data-testid="mock-area"][data-key="${key}__smoothed"]`)
      expect(area, `${key} phase area`).not.toBeNull()
      // Keep missing stack inputs missing; only the drawing shape connects them.
      expect(area?.getAttribute('data-connect-nulls')).toBe('false')
      expect(area?.getAttribute('data-gap-shape')).toBe('continuous-stacked')
      expect(area?.getAttribute('data-gap-stack-keys')).toBe(phaseKeys.slice(0, index + 1).map(phase => `${phase}__smoothed`).join(','))
    }

    const dnsButton = Array.from(chart.querySelectorAll<HTMLButtonElement>('.chart-metric-name'))
      .find(button => button.textContent === 'DNS')!
    await act(async () => dnsButton.click())
    const emphasis = chart.querySelector('path[data-testid="mock-line"][data-key="txDnsMs__smoothed"]')
    expect(emphasis?.getAttribute('data-connect-nulls')).toBe('true')
    expect(Number(emphasis?.getAttribute('data-stroke-width'))).toBeGreaterThan(3)
    expect(dnsButton.closest('tr')?.querySelectorAll('td')[3].textContent?.replace(/\s/g, '')).toBe('4ms')

    await act(async () => chart.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true })))
    await act(async () => menuButton('Overlay TPS')!.click())
    const overlay = chart.querySelector('path[data-testid="mock-line"][data-name="TPS"]')
    expect(overlay?.getAttribute('data-connect-nulls')).toBe('true')

    await act(async () => chart.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true })))
    await act(async () => menuButton('Export Graph Data')!.click())
    const downloads = vi.mocked(downloadTextFile).mock.calls
    const csvRows = downloads[downloads.length - 1][0].split('\n')
    // All six phases and the TPS overlay are absent at the middle timestamp.
    // Connecting their paths must not export zero or a fabricated interpolation.
    expect(csvRows[2].split(',').slice(0, 8)).toEqual(['10:00:01', '', '', '', '', '', '', ''])
    expect(csvRows[1].split(',').slice(0, 7)).toEqual(['10:00:00', '2', '4', '6', '8', '10', '3'])
    expect(csvRows[3].split(',').slice(0, 7)).toEqual(['10:00:02', '6', '8', '10', '12', '14', '5'])
    expect(samples[1].txDnsMs).toBeUndefined()
    expect(samples[1].tps).toBeNaN()

    // A protocol with no TLS measurements must not suppress its later phases.
    const withoutTls = samples.map(point => {
      const next = { ...point }
      delete next.txTlsMs
      return next
    })
    await renderGraphSourceState({ filteredData: withoutTls, activeGraphGroupTab: 'infrastructure', expandedChart: 'tx_network_phases' })
    const server = chart.querySelector('[data-testid="mock-area"][data-key="txServerMs__smoothed"]')
    const download = chart.querySelector('[data-testid="mock-area"][data-key="txDownloadMs__smoothed"]')
    const noResponse = chart.querySelector('[data-testid="mock-area"][data-key="txNoResponseMs__smoothed"]')
    expect(server?.getAttribute('data-gap-stack-keys')).toBe('txDnsMs__smoothed,txConnectMs__smoothed,txServerMs__smoothed')
    expect(download?.getAttribute('data-gap-stack-keys')).toBe('txDnsMs__smoothed,txConnectMs__smoothed,txServerMs__smoothed,txDownloadMs__smoothed')
    expect(noResponse?.getAttribute('data-gap-stack-keys')).toBe('txDnsMs__smoothed,txConnectMs__smoothed,txServerMs__smoothed,txDownloadMs__smoothed,txNoResponseMs__smoothed')
  })

  it('connects sparse group lines and their gradient underlays while exports retain gaps', async () => {
    const base = { vusers: 10, tps: 5, avgMs: 100, errorPct: 0, p50: 80, p90: 120, p99: 160, Search_tps: 5 }
    const samples: MetricsHistoryPoint[] = [
      { ...base, time: '10:00:00', Checkout_tps: 20 },
      { ...base, time: '10:00:01' },
      { ...base, time: '10:00:02', Checkout_tps: 40 },
    ]
    await renderGraphSourceState({
      filteredData: samples,
      isMultiGroup: true,
      groupNames: ['Checkout', 'Search'],
      groupColors: ['#00a3ff', '#ffaa00'],
      expandedChart: 'tps',
    })
    const chart = container.querySelector<HTMLElement>('[data-chart-id="tps"]')!
    const groupLine = chart.querySelector('path[data-testid="mock-line"][data-name="Checkout"]')
    const underlay = chart.querySelector('path[data-testid="mock-area"][data-name="Checkout"]')
    expect(groupLine?.getAttribute('data-connect-nulls')).toBe('true')
    expect(underlay?.getAttribute('data-connect-nulls')).toBe('true')

    const highlight = Array.from(chart.querySelectorAll<HTMLButtonElement>('.chart-metric-name'))
      .find(button => button.textContent === 'Checkout')!
    await act(async () => highlight.click())
    const groupPaths = chart.querySelectorAll('path[data-testid="mock-line"][data-key="Checkout_tps__smoothed"]')
    expect(groupPaths).toHaveLength(2)
    expect(Array.from(groupPaths).every(path => path.getAttribute('data-connect-nulls') === 'true')).toBe(true)
    expect(highlight.closest('tr')?.textContent).toContain('30')

    await act(async () => chart.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true })))
    await act(async () => menuButton('Export Graph Data')!.click())
    const downloads = vi.mocked(downloadTextFile).mock.calls
    const csvRows = downloads[downloads.length - 1][0].split('\n')
    const headers = csvRows[0].split(',')
    const groupColumn = headers.findIndex(header => header.includes('[Checkout_tps]'))
    const totalColumn = headers.findIndex(header => header.includes('[tps]'))
    expect(groupColumn).toBeGreaterThan(0)
    expect(totalColumn).toBeGreaterThan(0)
    expect(csvRows.slice(1).map(row => row.split(',')[groupColumn])).toEqual(['20', '', '40'])
    expect(csvRows[2].split(',')[totalColumn]).toBe('5')
    expect(samples[1].Checkout_tps).toBeUndefined()
  })

  it('renders every live transaction and gates sole-group duplicates after response carry-forward', async () => {
    const transactionValues = (loginTps: number, searchTps?: number) => ({
      [transactionChartSeriesKey('Login', 'tps')]: loginTps,
      [transactionChartSeriesKey('Login', 'avgMs')]: 90,
      [transactionChartSeriesKey('Login', 'errorPct')]: 0,
      ...(searchTps === undefined ? {} : {
        [transactionChartSeriesKey('Search', 'tps')]: searchTps,
        [transactionChartSeriesKey('Search', 'avgMs')]: 130,
        [transactionChartSeriesKey('Search', 'errorPct')]: 5,
      }),
    })

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 2, tps: 3, avgMs: 100, errorPct: 2, p50: 80, p90: 120, p99: 160, Only_tps: 3, Only_avgMs: 100, Only_errorPct: 2, ...transactionValues(1, 2) },
            { time: '10:00:01', vusers: 4, tps: 6, avgMs: 110, errorPct: 3, p50: 85, p90: 125, p99: 170, Only_tps: 6, Only_avgMs: 110, Only_errorPct: 3, ...transactionValues(2) },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={['Only']}
          groupColors={['#00a3ff', '#ffaa00']}
        />,
      )
    })

    const chartFor = (title: string) => Array.from(container.querySelectorAll('.chart-card'))
      .find(chart => chart.textContent?.includes(title))
    const expectTransactionLines = (chart: Element | undefined, metric: 'tps' | 'avgMs' | 'errorPct') => {
      const loginLine = chart?.querySelector(`path[data-testid="mock-line"][data-key="${transactionChartSeriesKey('Login', metric)}"]`)
      const searchLine = chart?.querySelector(`path[data-testid="mock-line"][data-key="${transactionChartSeriesKey('Search', metric)}"]`)
      expect(loginLine).not.toBeNull()
      expect(searchLine).not.toBeNull()
      expect(loginLine?.getAttribute('data-connect-nulls')).toBe('true')
      expect(searchLine?.getAttribute('data-connect-nulls')).toBe('true')
      expect(loginLine?.getAttribute('data-dot-radius')).toBe('')
      expect(searchLine?.getAttribute('data-dot-radius')).toBe(metric === 'avgMs' ? '' : '3')
      expect(chart?.querySelector(`path[data-testid="mock-line"][data-key="Only_${metric}"]`)).toBeNull()
      expect(chart?.textContent).toContain('Transaction · Login')
      expect(chart?.textContent).toContain('Transaction · Search')
    }

    expectTransactionLines(chartFor('Transactions Per Second'), 'tps')
    expectTransactionLines(chartFor('Response Time (ms)'), 'avgMs')
    expectTransactionLines(chartFor('Error Rate (%)'), 'errorPct')
  })

  it('shows group and transaction series on their own toggles, never both off', async () => {
    const point = (time: string, tps: number): MetricsHistoryPoint => ({
      time, vusers: 4, tps, avgMs: 100, errorPct: 0, p50: 80, p90: 120, p99: 160,
      Checkout_tps: tps / 2, Checkout_avgMs: 100, Checkout_errorPct: 0,
      Browse_tps: tps / 2, Browse_avgMs: 100, Browse_errorPct: 0,
      [transactionChartSeriesKey('Login', 'tps')]: tps, [transactionChartSeriesKey('Login', 'avgMs')]: 90, [transactionChartSeriesKey('Login', 'errorPct')]: 0,
    })
    const renderSeriesCharts = async () => {
      await act(async () => {
        root.render(
          <TestExecutionCharts
            filteredData={[point('10:00:00', 4), point('10:00:01', 6)]}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="3m"
            onTimeRangeChange={vi.fn()}
            isMultiGroup
            groupNames={['Checkout', 'Browse']}
            groupColors={['#00a3ff', '#ffaa00']}
          />,
        )
      })
    }
    await renderSeriesCharts()
    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const tpsChart = () => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.querySelector('.chart-title')?.textContent === 'Transactions Per Second')
    const line = (key: string) => tpsChart()?.querySelector(`path[data-testid="mock-line"][data-key="${key}"]`) ?? null
    const loginKey = transactionChartSeriesKey('Login', 'tps')
    const groupsToggle = () => container.querySelector<HTMLInputElement>('input[aria-label="Show group series on graphs"]')!
    const transactionsToggle = () => container.querySelector<HTMLInputElement>('input[aria-label="Show transaction series on graphs"]')!

    expect(line('Checkout_tps')).not.toBeNull()
    expect(line(loginKey)).not.toBeNull()
    expect(groupsToggle().checked).toBe(true)
    expect(transactionsToggle().checked).toBe(true)
    expect(groupsToggle().getAttribute('aria-disabled')).toBe('false')

    // Transactions off: the groups and the total stay, and groups is the last one on.
    await act(async () => { transactionsToggle().click() })
    expect(line(loginKey)).toBeNull()
    expect(line('Checkout_tps')).not.toBeNull()
    expect(line('Browse_tps')).not.toBeNull()
    expect(line('tps')).not.toBeNull()
    expect(tpsChart()?.textContent).not.toContain('Transaction · Login')
    // It stays reachable and says why it cannot be turned off.
    expect(groupsToggle().disabled).toBe(false)
    expect(groupsToggle().getAttribute('aria-disabled')).toBe('true')
    const note = document.getElementById(groupsToggle().getAttribute('aria-describedby')!)
    expect(note?.textContent).toContain('At least one of groups and transactions stays shown')
    await act(async () => { groupsToggle().click() })
    expect(groupsToggle().checked).toBe(true)
    expect(line('Checkout_tps')).not.toBeNull()

    // Row choices made while transactions are hidden are their own: showing
    // transactions again brings back the choices made with both shown.
    await act(async () => { tpsChart()?.querySelector<HTMLInputElement>('input[aria-label="Show Browse"]')?.click() })
    expect(line('Browse_tps')).toBeNull()
    await act(async () => { transactionsToggle().click() })
    expect(line(loginKey)).not.toBeNull()
    expect(line('Checkout_tps')).not.toBeNull()
    expect(line('Browse_tps')).not.toBeNull()
    // And a choice made with both shown survives hiding a kind and back.
    await act(async () => { tpsChart()?.querySelector<HTMLInputElement>('input[aria-label="Show Checkout"]')?.click() })
    expect(line('Checkout_tps')).toBeNull()
    await act(async () => { transactionsToggle().click() })
    expect(line('Browse_tps')).toBeNull()
    expect(line('Checkout_tps')).not.toBeNull()
    await act(async () => { transactionsToggle().click() })
    expect(line('Checkout_tps')).toBeNull()
    expect(line(loginKey)).not.toBeNull()
    await act(async () => { tpsChart()?.querySelector<HTMLInputElement>('input[aria-label="Show Checkout"]')?.click() })
    await act(async () => { transactionsToggle().click() })
    await act(async () => { tpsChart()?.querySelector<HTMLInputElement>('input[aria-label="Show Browse"]')?.click() })

    // Groups off instead: the transactions and the total stay.
    await act(async () => { transactionsToggle().click() })
    await act(async () => { groupsToggle().click() })
    expect(line('Checkout_tps')).toBeNull()
    expect(line('Browse_tps')).toBeNull()
    expect(line(loginKey)).not.toBeNull()
    expect(line('tps')).not.toBeNull()
    expect(transactionsToggle().getAttribute('aria-disabled')).toBe('true')
    expect(window.localStorage.getItem('apexload.execution.groupSeries')).toBe('false')

    // The table under the graph follows the same choice.
    const table = () => tpsChart()?.querySelector('.chart-metrics-table')
    expect(table()).not.toBeNull()
    expect(table()?.textContent).toContain('Login')
    expect(table()?.textContent).not.toContain('Checkout')

    // The choice is remembered on the next visit.
    await act(async () => { root.unmount() })
    root = createRoot(container)
    await renderSeriesCharts()
    expect(line('Checkout_tps')).toBeNull()
    expect(line(loginKey)).not.toBeNull()

    // Reset Graphs shows both again.
    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => { buttonByText('Reset Graphs')?.click() })
    expect(line('Checkout_tps')).not.toBeNull()
    expect(line(loginKey)).not.toBeNull()
    expect(window.localStorage.getItem('apexload.execution.groupSeries')).toBe('true')

    // A stored pair that hides both falls back to both.
    window.localStorage.setItem('apexload.execution.groupSeries', 'false')
    window.localStorage.setItem('apexload.execution.transactionSeries', 'false')
    await act(async () => { root.unmount() })
    root = createRoot(container)
    await renderSeriesCharts()
    expect(line('Checkout_tps')).not.toBeNull()
    expect(line(loginKey)).not.toBeNull()
  })

  it('shows an overlay in every series setting', async () => {
    const point = (time: string, tps: number): MetricsHistoryPoint => ({
      time, vusers: 4, tps, avgMs: 100, errorPct: 0, p50: 80, p90: 120, p99: 160,
      Checkout_tps: tps / 2, Checkout_avgMs: 100, Checkout_errorPct: 0,
      Browse_tps: tps / 2, Browse_avgMs: 100, Browse_errorPct: 0,
      [transactionChartSeriesKey('Login', 'tps')]: tps, [transactionChartSeriesKey('Login', 'avgMs')]: 90, [transactionChartSeriesKey('Login', 'errorPct')]: 0,
      [transactionChartSeriesKey('Search', 'tps')]: tps, [transactionChartSeriesKey('Search', 'avgMs')]: 90, [transactionChartSeriesKey('Search', 'errorPct')]: 0,
    })
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[point('10:00:00', 4), point('10:00:01', 6)]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup
          groupNames={['Checkout', 'Browse']}
          groupColors={['#00a3ff', '#ffaa00']}
        />,
      )
    })
    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    // The overlay adds itself to the title.
    const tpsChart = () => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.querySelector('.chart-title')?.textContent?.startsWith('Transactions Per Second'))
    const groupsToggle = () => container.querySelector<HTMLInputElement>('input[aria-label="Show group series on graphs"]')!
    const vusersOverlay = () => tpsChart()?.querySelector('path[data-testid="mock-line"][data-name="Active VUsers"]') ?? null

    // Rows chosen with groups hidden, then the overlay turned on with both shown.
    await act(async () => { groupsToggle().click() })
    await act(async () => { tpsChart()?.querySelector<HTMLInputElement>('input[aria-label="Show Transaction · Search"]')?.click() })
    await act(async () => { groupsToggle().click() })
    await act(async () => {
      tpsChart()?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 180, clientY: 160 }))
    })
    await act(async () => {
      menuButton('Overlay VUsers')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(vusersOverlay()).not.toBeNull()

    await act(async () => { groupsToggle().click() })
    expect(vusersOverlay()).not.toBeNull()
  })

  it('keeps row choices across a window without transactions', async () => {
    const point = (time: string, tps: number, withTransactions: boolean): MetricsHistoryPoint => ({
      time, vusers: 4, tps, avgMs: 100, errorPct: 0, p50: 80, p90: 120, p99: 160,
      Checkout_tps: tps / 2, Checkout_avgMs: 100, Checkout_errorPct: 0,
      Browse_tps: tps / 2, Browse_avgMs: 100, Browse_errorPct: 0,
      ...(withTransactions ? { [transactionChartSeriesKey('Login', 'tps')]: tps, [transactionChartSeriesKey('Login', 'avgMs')]: 90, [transactionChartSeriesKey('Login', 'errorPct')]: 0 } : {}),
    })
    const renderWindow = async (withTransactions: boolean) => {
      await act(async () => {
        root.render(
          <TestExecutionCharts
            runId="run-1"
            filteredData={[point('10:00:00', 4, withTransactions), point('10:00:01', 6, withTransactions)]}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="3m"
            onTimeRangeChange={vi.fn()}
            isMultiGroup
            groupNames={['Checkout', 'Browse']}
            groupColors={['#00a3ff', '#ffaa00']}
          />,
        )
      })
    }
    await renderWindow(true)
    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const tpsChart = () => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.querySelector('.chart-title')?.textContent === 'Transactions Per Second')
    const browseLine = () => tpsChart()?.querySelector('path[data-testid="mock-line"][data-key="Browse_tps"]') ?? null

    await act(async () => { container.querySelector<HTMLInputElement>('input[aria-label="Show transaction series on graphs"]')!.click() })
    await act(async () => { tpsChart()?.querySelector<HTMLInputElement>('input[aria-label="Show Browse"]')?.click() })
    expect(browseLine()).toBeNull()

    // A zoom onto a stretch before the first transaction keeps the choice.
    await renderWindow(false)
    expect(browseLine()).toBeNull()
    await renderWindow(true)
    expect(browseLine()).toBeNull()
  })

  it('keeps row choices on graphs without group or transaction lines', async () => {
    const point = (time: string, tps: number): MetricsHistoryPoint => ({
      time, vusers: 4, tps, avgMs: 100, errorPct: 0, p50: 80, p90: 120, p99: 160,
      netSent: 10, netRecv: 20, diskRead: 30, diskWrite: 40,
      Checkout_tps: tps / 2, Checkout_avgMs: 100, Checkout_errorPct: 0,
      Browse_tps: tps / 2, Browse_avgMs: 100, Browse_errorPct: 0,
      [transactionChartSeriesKey('Login', 'tps')]: tps, [transactionChartSeriesKey('Login', 'avgMs')]: 90, [transactionChartSeriesKey('Login', 'errorPct')]: 0,
    })
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[point('10:00:00', 4), point('10:00:01', 6)]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup
          groupNames={['Checkout', 'Browse']}
          groupColors={['#00a3ff', '#ffaa00']}
        />,
      )
    })
    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const ioChart = () => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.querySelector('.chart-title')?.textContent?.startsWith('Network & Disk I/O'))
    const diskWriteRow = () => ioChart()?.querySelector<HTMLInputElement>('input[aria-label="Show Disk write"]') ?? null
    expect(diskWriteRow()?.checked).toBe(true)

    await act(async () => { diskWriteRow()?.click() })
    expect(diskWriteRow()?.checked).toBe(false)
    await act(async () => { container.querySelector<HTMLInputElement>('input[aria-label="Show transaction series on graphs"]')!.click() })
    expect(diskWriteRow()?.checked).toBe(false)
    await act(async () => { container.querySelector<HTMLInputElement>('input[aria-label="Show transaction series on graphs"]')!.click() })
    await act(async () => { container.querySelector<HTMLInputElement>('input[aria-label="Show group series on graphs"]')!.click() })
    expect(diskWriteRow()?.checked).toBe(false)
  })

  it('keeps row choices when a series toggle has nothing to hide', async () => {
    const point = (time: string, tps: number): MetricsHistoryPoint => ({
      time, vusers: 4, tps, avgMs: 100, errorPct: 0, p50: 80, p90: 120, p99: 160,
      [transactionChartSeriesKey('Login', 'tps')]: tps, [transactionChartSeriesKey('Login', 'avgMs')]: 90, [transactionChartSeriesKey('Login', 'errorPct')]: 0,
      [transactionChartSeriesKey('Search', 'tps')]: tps, [transactionChartSeriesKey('Search', 'avgMs')]: 90, [transactionChartSeriesKey('Search', 'errorPct')]: 0,
    })
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[point('10:00:00', 4), point('10:00:01', 6)]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={['Only']}
          groupColors={['#00a3ff']}
        />,
      )
    })
    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const tpsChart = () => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.querySelector('.chart-title')?.textContent === 'Transactions Per Second')
    const searchLine = () => tpsChart()?.querySelector(`path[data-testid="mock-line"][data-key="${transactionChartSeriesKey('Search', 'tps')}"]`) ?? null

    await act(async () => { tpsChart()?.querySelector<HTMLInputElement>('input[aria-label="Show Transaction · Search"]')?.click() })
    expect(searchLine()).toBeNull()
    // A single-group run draws no group lines, so hiding groups changes nothing.
    await act(async () => { container.querySelector<HTMLInputElement>('input[aria-label="Show group series on graphs"]')!.click() })
    expect(searchLine()).toBeNull()
  })

  it('bounds transaction legends with an explicit overflow count while retaining every line', async () => {
    const transactionNames = Array.from({ length: 30 }, (_, index) => `Transaction ${String(index).padStart(2, '0')}`)
    const point: MetricsHistoryPoint = {
      time: '10:00:00',
      vusers: 10,
      tps: 30,
      avgMs: 100,
      errorPct: 0,
      p50: 90,
      p90: 110,
      p99: 150,
    }
    transactionNames.forEach(name => {
      point[transactionChartSeriesKey(name, 'tps')] = 1
      point[transactionChartSeriesKey(name, 'avgMs')] = 100
      point[transactionChartSeriesKey(name, 'errorPct')] = 0
    })

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[point]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
        />,
      )
    })

    const tpsChart = Array.from(container.querySelectorAll('.chart-card'))
      .find(chart => chart.textContent?.includes('Transactions Per Second'))
    const responseTimeChart = Array.from(container.querySelectorAll('.chart-card'))
      .find(chart => chart.textContent?.includes('Response Time (ms)'))
    const transactionLines = tpsChart?.querySelectorAll('path[data-testid="mock-line"][data-key^="transaction:"]')

    expect(transactionLines).toHaveLength(transactionNames.length)
    expect(tpsChart?.querySelectorAll('.chart-series-legend-item')).toHaveLength(24)
    expect(tpsChart?.querySelector('.chart-series-legend-overflow')?.textContent).toBe('+7 more visible series')
    expect(responseTimeChart?.querySelector('.chart-series-legend-overflow')?.textContent).toBe('+7 more visible transaction series')
  })

  it('caps tooltip entries and reports how many visible series were omitted', async () => {
    const payload = Array.from({ length: 20 }, (_, index) => ({
      dataKey: `transaction-${index}`,
      name: `Transaction ${index}`,
      value: index,
      color: '#00a3ff',
      payload: {},
    }))

    await act(async () => {
      root.render(<BoundedChartTooltipContent active payload={payload} label="10:00:00" />)
    })

    expect(container.querySelectorAll('.bounded-chart-tooltip-item')).toHaveLength(12)
    expect(container.querySelector('.chart-tooltip-overflow')?.textContent).toBe('+8 more visible series')
    expect(container.textContent).toContain('10:00:00')
  })

  it('exposes chart labels, hidden measurement tables, and terminal status cues', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 2, tps: 3, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130 },
            { time: '10:00:01', vusers: 4, tps: 6, avgMs: 110, errorPct: 0, p50: 85, p90: 105, p99: 135 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          terminalStatus="FAILED"
        />,
      )
    })

    expect(container.querySelector('.chart-terminal-status')?.textContent).toContain('Run ended with FAILED')
    const tpsChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Transactions Per Second'))
    const chartVisual = tpsChart?.querySelector('.chart-visual')
    const tableId = chartVisual?.getAttribute('aria-describedby')
    // role=group: the Recharts surface inside is focusable, which role=img forbids.
    expect(chartVisual?.getAttribute('role')).toBe('group')
    expect(chartVisual?.getAttribute('aria-label')).toContain('Transactions Per Second chart. 2 samples.')
    expect(tableId).toBeTruthy()
    expect(tpsChart?.querySelector(`#${tableId}`)?.textContent).toContain('Transactions Per Second measurements')
    expect(tpsChart?.querySelector(`#${tableId}`)?.textContent).toContain('Latest')
    expect(tpsChart?.querySelector('button[aria-label="Expand Transactions Per Second"]')).not.toBeNull()
  })

  it('uses one summary source for visible measurements and screen-reader tables', async () => {
    const longFilteredData = Array.from({ length: 520 }, (_, index) => ({
      time: `10:${String(Math.floor(index / 60)).padStart(2, '0')}:${String(index % 60).padStart(2, '0')}`,
      vusers: index + 1,
      tps: index / 10,
      avgMs: index * 1.5 + 100,
      errorPct: index % 13 === 0 ? 0.4 : 0.0,
      p50: index * 1.5 + 110,
      p90: index * 1.5 + 130,
      p99: index * 1.5 + 150,
    }))

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={longFilteredData}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
          latestLatency={{ targets: [] }}
        />,
      )
    })

    const responseChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Response Time (ms)'))
    expect(responseChart).toBeTruthy()
    if (!responseChart) return

    const visibleRows = Array.from(responseChart.querySelectorAll('.chart-metrics-table tbody tr'))
    const a11yRows = Array.from(responseChart.querySelectorAll('table.chart-a11y-table tbody tr'))

    expect(visibleRows.length).toBeGreaterThan(0)
    expect(a11yRows.length).toBeGreaterThan(0)
    expect(visibleRows.length).toBe(a11yRows.length)

    const normalize = (rows: Element[]) => rows.map(row => row.textContent?.replace(/\s+/g, ' ').trim())
    expect(normalize(visibleRows)).toEqual(normalize(a11yRows))
  })

  it('adds dash patterns when group colors repeat', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            {
              time: '10:00:00',
              vusers: 2,
              tps: 6,
              avgMs: 100,
              errorPct: 0,
              p50: 80,
              p90: 100,
              p99: 130,
              Checkout_tps: 2,
              Search_tps: 1,
              Browse_tps: 3,
              Checkout_avgMs: 90,
              Search_avgMs: 120,
              Browse_avgMs: 105,
            },
            {
              time: '10:00:01',
              vusers: 4,
              tps: 9,
              avgMs: 110,
              errorPct: 0,
              p50: 85,
              p90: 105,
              p99: 135,
              Checkout_tps: 4,
              Search_tps: 2,
              Browse_tps: 3,
              Checkout_avgMs: 95,
              Search_avgMs: 125,
              Browse_avgMs: 112,
            },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup
          groupNames={['Checkout', 'Search', 'Browse']}
          groupColors={['#00a3ff', '#ffaa00']}
        />,
      )
    })

    const tpsChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Transactions Per Second'))
    expect(tpsChart?.querySelector('path[data-testid="mock-line"][data-key="Checkout_tps"]')?.getAttribute('data-stroke-dasharray')).toBe('')
    expect(tpsChart?.querySelector('path[data-testid="mock-line"][data-key="Browse_tps"]')?.getAttribute('data-stroke-dasharray')).toBe('5 3')
    const responseChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Response Time (ms)'))
    expect(responseChart?.querySelector('path[data-testid="mock-line"][data-key="Browse_avgMs"]')?.getAttribute('data-stroke-dasharray')).toBe('5 3')
    expect(responseChart?.querySelector('.chart-series-legend-item.dashed')?.textContent).toContain('Browse')
  })

  it('rescales the graph axis when a dominant visible metric is hidden', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 2, tps: 3, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p95: 115, p99: 2200, Checkout_p99: 2200, Browse_p99: 90 },
            { time: '10:00:01', vusers: 4, tps: 6, avgMs: 110, errorPct: 0, p50: 85, p90: 105, p95: 118, p99: 2400, Checkout_p99: 2400, Browse_p99: 95 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup
          groupNames={['Checkout', 'Browse']}
          groupColors={['#00a3ff', '#ffaa00']}
        />,
      )
    })

    const p99Chart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('P99 Response Time (ms)'))
    expect(primaryAxisDomain(p99Chart)).toBe('0|2592')
    expect(p99Chart?.querySelector('path[data-testid="mock-line"][data-key="p99"]')).not.toBeNull()
    expect(p99Chart?.querySelector('path[data-testid="mock-line"][data-key="Checkout_p99"]')).not.toBeNull()
    expect(p99Chart?.querySelector('path[data-testid="mock-line"][data-key="Browse_p99"]')).not.toBeNull()

    const hideTotal = Array.from(p99Chart?.querySelectorAll<HTMLInputElement>('input[type="checkbox"]') ?? [])
      .find(input => input.getAttribute('aria-label') === 'Show Total')
    const hideCheckout = Array.from(p99Chart?.querySelectorAll<HTMLInputElement>('input[type="checkbox"]') ?? [])
      .find(input => input.getAttribute('aria-label') === 'Show Checkout')
    expect(hideTotal).not.toBeUndefined()
    expect(hideCheckout).not.toBeUndefined()

    await act(async () => {
      hideTotal?.click()
    })
    await act(async () => {
      hideCheckout?.click()
    })

    expect(p99Chart?.querySelector('path[data-testid="mock-line"][data-key="Checkout_p99"]')).toBeNull()
    expect(primaryAxisDomain(p99Chart)).toBe('0|102.6')
    expect(window.localStorage.getItem('apexload.execution.chartMetricFilters')).toContain('"latency_p99":["Browse_p99"]')
  })

  it('scales the graph axis to the smoothed line rather than the raw spike', async () => {
    const spikeIndex = 20
    const spikeData: MetricsHistoryPoint[] = Array.from({ length: 41 }, (_, index) => {
      const avgMs = index === spikeIndex ? 5000 : 100
      return {
        time: `10:00:${String(index).padStart(2, '0')}`,
        vusers: 2,
        tps: 3,
        avgMs,
        errorPct: 0,
        p50: avgMs,
        p90: avgMs,
        p95: avgMs,
        p99: avgMs,
      }
    })

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={spikeData}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          surface="command-center"
        />,
      )
    })

    const responseChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Response Time (ms)'))
    // Command Center smooths the drawn series, so the spike never reaches 5000 on
    // screen. Scaling to the raw peak would flatten the 100ms baseline against the
    // x-axis; the axis must follow what is actually plotted.
    const [floor, ceiling] = (primaryAxisDomain(responseChart) ?? '').split('|').map(Number)
    expect(floor).toBe(0)
    expect(ceiling).toBeGreaterThan(100)
    expect(ceiling).toBeLessThan(5000)
  })

  it('toggles and persists ART rolling standard-deviation bands', async () => {
    await renderCharts()

    let responseChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Response Time (ms)'))
    const bandToggleLabel = () => Array.from(responseChart?.querySelectorAll<HTMLLabelElement>('.chart-card-checkbox') ?? [])
      .find(label => label.textContent?.includes('σ Bands'))
    const bandToggle = () => bandToggleLabel()?.querySelector<HTMLInputElement>('input[type="checkbox"]')

    expect(bandToggle()?.checked).toBe(false)
    expect(responseChart?.querySelector('path[data-testid="mock-area"][data-key="avgMsStdDevBand"]')).toBeNull()

    await act(async () => {
      bandToggle()?.click()
    })

    expect(bandToggle()?.checked).toBe(true)
    expect(responseChart?.querySelector('path[data-testid="mock-area"][data-key="avgMsStdDevBand"][data-name="±1σ"]')).not.toBeNull()
    expect(window.localStorage.getItem('apexload.execution.artStdDevBands')).toBe('true')

    await act(async () => {
      root.unmount()
    })
    root = createRoot(container)
    await renderCharts()

    responseChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Response Time (ms)'))
    expect(bandToggle()?.checked).toBe(true)
    expect(responseChart?.querySelector('path[data-testid="mock-area"][data-key="avgMsStdDevBand"]')).not.toBeNull()
  })

  it('keeps percentiles off the response time graph and draws one graph per percentile', async () => {
    await renderCharts()

    const chartCard = (title: string) => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes(title))
    const responseChart = chartCard('Response Time (ms)')
    expect(responseChart?.querySelector('.chart-series-legend')?.textContent).not.toContain('Percentiles')
    expect(responseChart?.querySelector('path[data-testid="mock-line"][data-name="Total"]')?.getAttribute('data-stroke-width')).toBe('2.5')
    expect(responseChart?.querySelector('path[data-testid="mock-line"][data-name="Total"]')?.getAttribute('data-stroke-dasharray')).toBe('')
    expect(responseChart?.querySelector('path[data-testid="mock-line"][data-key="p95"]')).toBeNull()
    expect(responseChart?.querySelector('path[data-testid="mock-line"][data-key="p99"]')).toBeNull()

    const titles = chartTitles()
    expect(titles).toContain('P50 Response Time (ms)')
    expect(titles).toContain('P90 Response Time (ms)')
    expect(titles).toContain('P95 Response Time (ms)')
    expect(titles).toContain('P99 Response Time (ms)')

    const p99Chart = chartCard('P99 Response Time (ms)')
    expect(p99Chart?.querySelector('path[data-testid="mock-line"][data-key="p99"]')?.getAttribute('data-stroke-width')).toBe('2')
    expect(p99Chart?.querySelector('path[data-testid="mock-line"][data-key="p50"]')).toBeNull()
  })

  it('renders load-under graphs as selectable runtime graph cards', async () => {
    await renderCharts(null, false)

    const artUnderLoad = () => Array.from(container.querySelectorAll('.chart-card'))
      .find(chart => chart.textContent?.includes('ART Under Load'))

    expect(chartTitles()).toContain('ART Under Load')
    expect(chartTitles()).toContain('TPS Under Load')
    expect(chartTitles()).toContain('Error rate Under Load')
    expect(chartTitles()).toContain('Load impact heatmap')
    expect(chartTitles()).not.toContain('P Values Under Load')
    expect(chartTitles()).not.toContain('P99 Under Load')
    expect(artUnderLoad()?.querySelector('[data-testid="mock-x-axis"]')?.getAttribute('data-label')).toBe('')
    expect(artUnderLoad()?.querySelector('path[data-testid="mock-line"][data-key="average"][data-name="Average"]')).not.toBeNull()
    expect(artUnderLoad()?.querySelector('path[data-testid="mock-line"][data-key="max"][data-name="Max"]')).toBeNull()

    const maxToggle = Array.from(artUnderLoad()?.querySelectorAll<HTMLInputElement>('input[type="checkbox"]') ?? [])
      .find(input => input.getAttribute('aria-label') === 'Show Max')
    expect(maxToggle).not.toBeUndefined()

    await act(async () => {
      maxToggle?.click()
    })

    expect(artUnderLoad()?.querySelector('path[data-testid="mock-line"][data-key="max"][data-name="Max"]')).not.toBeNull()
    expect(window.localStorage.getItem('apexload.execution.chartMetricFilters')).toContain('"load_impact_avgMs":["average","max"]')

    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const p99Toggle = container.querySelector<HTMLInputElement>('input[aria-label="Show P99 Under Load"]')
    expect(p99Toggle?.checked).toBe(false)

    await act(async () => {
      p99Toggle?.click()
    })

    expect(chartTitles()).toContain('P99 Under Load')
    expect(window.localStorage.getItem('apexload.execution.visibleLoadImpactCharts')).toContain('load_impact_p99')

    const pValuesToggle = container.querySelector<HTMLInputElement>('input[aria-label="Show P Values Under Load"]')
    expect(pValuesToggle?.checked).toBe(false)

    await act(async () => {
      pValuesToggle?.click()
    })

    const pValuesUnderLoad = () => Array.from(container.querySelectorAll('.chart-card'))
      .find(chart => chart.textContent?.includes('P Values Under Load'))
    expect(chartTitles()).toContain('P Values Under Load')
    expect(pValuesUnderLoad()?.querySelector('path[data-testid="mock-line"][data-key="p50"][data-name="P50"]')).not.toBeNull()
    expect(pValuesUnderLoad()?.querySelector('path[data-testid="mock-line"][data-key="p90"][data-name="P90"]')).not.toBeNull()
    expect(pValuesUnderLoad()?.querySelector('path[data-testid="mock-line"][data-key="p95"][data-name="P95"]')).not.toBeNull()
    expect(pValuesUnderLoad()?.querySelector('path[data-testid="mock-line"][data-key="p99"][data-name="P99"]')).not.toBeNull()
    expect(window.localStorage.getItem('apexload.execution.visibleLoadImpactCharts')).toContain('load_impact_percentiles')

    const p90Toggle = Array.from(pValuesUnderLoad()?.querySelectorAll<HTMLInputElement>('input[type="checkbox"]') ?? [])
      .find(input => input.getAttribute('aria-label') === 'Show P90')
    expect(p90Toggle).not.toBeUndefined()

    await act(async () => {
      p90Toggle?.click()
    })

    expect(pValuesUnderLoad()?.querySelector('path[data-testid="mock-line"][data-key="p90"][data-name="P90"]')).toBeNull()
    expect(window.localStorage.getItem('apexload.execution.chartMetricFilters')).toContain('"load_impact_percentiles":["p50","p95","p99"]')
  })

  it('carries empty response intervals into explicit Under Load data', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[]}
          loadImpactData={[
            { time: '10:00:00', vusers: 5, tps: 1, avgMs: 100, errorPct: 0, p50: 90, p90: 120, p95: 140, p99: 160 },
            { time: '10:00:01', vusers: 5, tps: 1, avgMs: 0, errorPct: 0, p50: 0, p90: 0, p95: 0, p99: 0 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
        />,
      )
    })

    const artUnderLoad = Array.from(container.querySelectorAll('.chart-card'))
      .find(chart => chart.textContent?.includes('ART Under Load'))
    const averageRow = Array.from(artUnderLoad?.querySelectorAll('tbody tr') ?? [])
      .find(row => row.querySelector('th')?.textContent === 'Average')
    expect(averageRow?.textContent).toContain('100ms100ms100ms100ms')
  })

  it('normalizes zero response-time sentinels at the chart boundary', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', timestampMs: 0, vusers: 5, tps: 2, avgMs: 100, errorPct: 0, p50: 90, p90: 120, p95: 140, p99: 160 },
            { time: '10:00:01', timestampMs: 1_000, vusers: 5, tps: 2, avgMs: 0, errorPct: 0, p50: 0, p90: 0, p95: 0, p99: 0 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
        />,
      )
    })

    const responseTimeChart = Array.from(container.querySelectorAll('.chart-card'))
      .find(chart => chart.textContent?.includes('Response Time (ms)'))
    const totalRow = Array.from(responseTimeChart?.querySelectorAll('tbody tr') ?? [])
      .find(row => row.querySelector('th')?.textContent === 'Total')
    expect(totalRow?.textContent).toContain('100ms100ms100ms100ms')
  })

  it('shows the Device tab only once a device chart has a series (MP4.2)', async () => {
    const base = [
      { time: '10:00:00', vusers: 5, tps: 2.5, avgMs: 115, errorPct: 0, p50: 105, p90: 132, p95: 145, p99: 180 },
      { time: '10:01:00', vusers: 15, tps: 6.7, avgMs: 150, errorPct: 0.5, p50: 138, p90: 196, p95: 218, p99: 268 },
    ]
    const renderCharts = (filteredData: MetricsHistoryPoint[], runId = 'run-1') => root.render(
      <TestExecutionCharts
        filteredData={filteredData}
        runId={runId}
        latestMetrics={{ device: { sample_count: 0, skipped_ticks: 3, devices: { pixel: { device_label: 'Pixel 8', sample_count: 0, skipped_ticks: 3 } } } } as never}
        expandedChart={null}
        onExpandedChartChange={vi.fn()}
        onChartMouseDown={vi.fn()}
        onChartMouseMove={vi.fn()}
        onZoom={vi.fn()}
        onResetZoom={vi.fn()}
        showRefArea={false}
        refAreaLeft=""
        refAreaEnd=""
        timeRange="3m"
        onTimeRangeChange={vi.fn()}
        isMultiGroup={false}
        groupNames={[]}
        groupColors={['#00a3ff']}
        enableGraphGroupTabs
      />,
    )
    const deviceTab = () => Array.from(container.querySelectorAll('button[role="tab"]')).find(button => button.textContent?.includes('Device'))
    // A device that has reported a window but no CPU or memory sample yet: no empty tab.
    await act(async () => { renderCharts(base as MetricsHistoryPoint[]) })
    expect(deviceTab()).toBeUndefined()
    await act(async () => { renderCharts(base.map(point => ({ ...point, 'device:cpu_pct:Pixel%208': 30 })) as MetricsHistoryPoint[]) })
    expect(deviceTab()).toBeDefined()
    await act(async () => { (deviceTab() as HTMLButtonElement).click() })
    expect(deviceTab()!.getAttribute('aria-selected')).toBe('true')
    // A shorter time range whose slice has no CPU sample keeps the tab, and
    // the viewer on it.
    await act(async () => { renderCharts(base as MetricsHistoryPoint[]) })
    expect(deviceTab()).toBeDefined()
    expect(deviceTab()!.getAttribute('aria-selected')).toBe('true')
    // Another run starts afresh.
    await act(async () => { renderCharts(base as MetricsHistoryPoint[], 'run-2') })
    expect(deviceTab()).toBeUndefined()
  })

  it('scopes the Configure Graphs card list to the graph page in view', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 5, tps: 2.5, avgMs: 115, errorPct: 0, p50: 105, p90: 132, p95: 145, p99: 180 },
            { time: '10:01:00', vusers: 15, tps: 6.7, avgMs: 150, errorPct: 0.5, p50: 138, p90: 196, p95: 218, p99: 268 },
            { time: '10:02:00', vusers: 30, tps: 11.6, avgMs: 224, errorPct: 1.1, p50: 202, p90: 308, p95: 340, p99: 410 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          enableGraphGroupTabs
        />,
      )
    })

    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const cardLabels = () => Array.from(container.querySelectorAll<HTMLInputElement>('.charts-config-option input[type="checkbox"]'))
      .map(input => input.getAttribute('aria-label'))

    // Live Metrics is in view: only its cards are listed.
    expect(cardLabels()).toContain('Show Response Time (ms)')
    expect(cardLabels()).toContain('Show P95 Response Time (ms)')
    expect(cardLabels()).not.toContain('Show ART Under Load')
    expect(cardLabels()).not.toContain('Show Load impact heatmap')
    expect(cardLabels()).not.toContain('Show CPU Usage — Fleet (%)')
    expect(container.querySelector('.charts-config-panel-section span')?.textContent).toBe('Add or remove live metrics graph cards')

    await act(async () => {
      Array.from(container.querySelectorAll('button[role="tab"]')).find(button => button.textContent?.includes('Under Load'))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // Switching pages re-scopes the list, and hidden cards stay listed so they
    // can be switched back on.
    expect(cardLabels()).toContain('Show ART Under Load')
    expect(cardLabels()).toContain('Show Load impact heatmap')
    expect(cardLabels()).toContain('Show P Values Under Load')
    expect(cardLabels()).not.toContain('Show Response Time (ms)')
    expect(cardLabels()).not.toContain('Show P95 Response Time (ms)')

    await act(async () => {
      Array.from(container.querySelectorAll('button[role="tab"]')).find(button => button.textContent?.includes('Infrastructure'))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(cardLabels()).toEqual([
      'Show CPU Usage — Fleet (%)',
      'Show Memory — Fleet total (MB)',
      'Show Network & Disk I/O (KB/s)',
      'Show Network Phase Breakdown — Transaction Traffic (ms)',
      'Show Live waterfall',
      'Show Phase share heatmap',
      'Show Generator Impact',
      'Show Route Latency (ms)',
    ])
  })

  it('shows the load impact heatmap in Under Load by default and lets it be hidden', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 5, tps: 2.5, avgMs: 115, errorPct: 0, p50: 105, p90: 132, p95: 145, p99: 180 },
            { time: '10:01:00', vusers: 15, tps: 6.7, avgMs: 150, errorPct: 0.5, p50: 138, p90: 196, p95: 218, p99: 268 },
            { time: '10:02:00', vusers: 30, tps: 11.6, avgMs: 224, errorPct: 1.1, p50: 202, p90: 308, p95: 340, p99: 410 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
          enableGraphGroupTabs
        />,
      )
    })

    const underLoadTab = Array.from(container.querySelectorAll('button[role="tab"]')).find(button => button.textContent?.includes('Under Load'))
    expect(underLoadTab?.textContent).toContain('5')

    await act(async () => {
      underLoadTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(chartTitles()).toContain('Load impact heatmap')
    const heatmapCard = container.querySelector('.load-impact-card.load-impact-card-graph')
    expect(heatmapCard).not.toBeNull()
    expect(heatmapCard?.className).toContain('load-impact-graph-card-span-2')

    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const heatmapToggle = container.querySelector<HTMLInputElement>('input[aria-label="Show Load impact heatmap"]')
    expect(heatmapToggle?.checked).toBe(true)

    await act(async () => {
      heatmapToggle?.click()
    })

    expect(chartTitles()).not.toContain('Load impact heatmap')
    expect(window.localStorage.getItem('apexload.execution.hiddenCharts')).toContain('load_impact_heatmap')
  })

  it.each([undefined, false])('does not advertise unconfirmed graph sources (%s) during loading or errors', async available => {
    const availability = { prometheusAvailable: available, importedDashboardsAvailable: available }
    await renderGraphSourceState({ ...availability, prometheusLoading: true, importedDashboardsLoading: true })
    expect(container.querySelector('[role="tablist"][aria-label="Graph groups"]')?.textContent).not.toMatch(/Prometheus|Dashboards/)
    expect(container.textContent).not.toContain('Loading Prometheus')

    await renderGraphSourceState({ ...availability, prometheusError: 'Query failed', importedDashboardsError: 'Query failed' })
    expect(container.querySelector('[role="tablist"][aria-label="Graph groups"]')?.textContent).not.toMatch(/Prometheus|Dashboards/)
  })

  it('retains confirmed source tabs and the selected tab through empty, loading and failed refreshes', async () => {
    const availability = { prometheusAvailable: true, importedDashboardsAvailable: true, filteredData: [] }
    const sourceTab = (label: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes(label))
    await renderGraphSourceState(availability)
    expect(sourceTab('Prometheus')).toBeDefined()
    expect(sourceTab('Dashboards')).toBeDefined()
    await act(async () => sourceTab('Dashboards')!.click())

    await renderGraphSourceState({ ...availability, prometheusLoading: true, importedDashboardsLoading: true })
    expect(sourceTab('Prometheus')).toBeDefined()
    expect(sourceTab('Dashboards')?.getAttribute('aria-selected')).toBe('true')

    await renderGraphSourceState({ ...availability, prometheusError: 'Query failed', importedDashboardsError: 'Query failed' })
    expect(sourceTab('Prometheus')).toBeDefined()
    expect(sourceTab('Dashboards')?.getAttribute('aria-selected')).toBe('true')
    expect(container.textContent).toContain('Imported dashboards unavailable')

    await renderGraphSourceState({ prometheusAvailable: false, importedDashboardsAvailable: false })
    expect(sourceTab('Prometheus')).toBeUndefined()
    expect(sourceTab('Dashboards')).toBeUndefined()
    expect(sourceTab('Live Metrics')?.getAttribute('aria-selected')).toBe('true')
  })

  it('shows Prometheus graphs as a graph group and supports metric row filtering', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', timestampMs: 1781272800000, vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130 },
            { time: '10:00:15', timestampMs: 1781272815000, vusers: 4, tps: 2, avgMs: 110, errorPct: 0, p50: 85, p90: 105, p99: 135 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
          enableGraphGroupTabs
          prometheusGraphs={[
            {
              id: 'prometheus_scaling_vusers',
              title: 'Scaling VUsers',
              unit: 'VUsers',
              series: [
                {
                  key: 'prometheus_scaling_vusers_state_active',
                  label: 'active',
                  values: [
                    { timestamp: '2026-06-12T14:00:00Z', timestamp_ms: 1781272800000, value: 12 },
                    { timestamp: '2026-06-12T14:00:15Z', timestamp_ms: 1781272815000, value: 18 },
                  ],
                },
                {
                  key: 'prometheus_scaling_vusers_state_pending',
                  label: 'pending',
                  values: [
                    { timestamp: '2026-06-12T14:00:00Z', timestamp_ms: 1781272800000, value: 3 },
                    { timestamp: '2026-06-12T14:00:15Z', timestamp_ms: 1781272815000, value: 1 },
                  ],
                },
              ],
            },
          ]}
        />,
      )
    })

    const prometheusTab = Array.from(container.querySelectorAll('button[role="tab"]')).find(button => button.textContent?.includes('Prometheus'))
    expect(prometheusTab?.textContent).toContain('1')

    await act(async () => {
      prometheusTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(chartTitles()).toEqual(['Scaling VUsers'])
    const prometheusCard = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Scaling VUsers'))
    expect(prometheusCard?.querySelector('path[data-testid="mock-line"][data-key="prometheus_scaling_vusers_state_active"][data-name="active"]')).not.toBeNull()
    expect(prometheusCard?.querySelector('path[data-testid="mock-line"][data-key="prometheus_scaling_vusers_state_pending"][data-name="pending"]')).not.toBeNull()

    const pendingToggle = Array.from(prometheusCard?.querySelectorAll<HTMLInputElement>('input[type="checkbox"]') ?? [])
      .find(input => input.getAttribute('aria-label') === 'Show pending')
    expect(pendingToggle).not.toBeUndefined()

    await act(async () => {
      pendingToggle?.click()
    })

    expect(prometheusCard?.querySelector('path[data-testid="mock-line"][data-key="prometheus_scaling_vusers_state_active"][data-name="active"]')).not.toBeNull()
    expect(prometheusCard?.querySelector('path[data-testid="mock-line"][data-key="prometheus_scaling_vusers_state_pending"][data-name="pending"]')).toBeNull()
    expect(window.localStorage.getItem('apexload.execution.chartMetricFilters')).toContain('"prometheus_scaling_vusers":["prometheus_scaling_vusers_state_active"]')
  })

  it('uses dedicated Under Load heatmap mode with map controls and detail rows', async () => {
    const data = [
      { time: '10:00:00', vusers: 5, tps: 2.5, avgMs: 115, errorPct: 0, p50: 105, p90: 132, p95: 145, p99: 180 },
      { time: '10:01:00', vusers: 15, tps: 6.7, avgMs: 150, errorPct: 0.5, p50: 138, p90: 196, p95: 218, p99: 268 },
      { time: '10:02:00', vusers: 30, tps: 11.6, avgMs: 224, errorPct: 1.1, p50: 202, p90: 308, p95: 340, p99: 410 },
    ]

    const renderUnderLoadMode = async (underLoadDisplayMode: 'graphs' | 'heatmap') => {
      await act(async () => {
        root.render(
          <TestExecutionCharts
            filteredData={data}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="3m"
            onTimeRangeChange={vi.fn()}
            isMultiGroup={false}
            groupNames={[]}
            groupColors={['#00a3ff']}
            showLoadImpact={false}
            surface="command-center"
            storageScope="apexload.commandCenter.grafana"
            enableGraphGroupTabs
            activeGraphGroupTab="under_load"
            underLoadDisplayMode={underLoadDisplayMode}
          />,
        )
      })
    }

    await renderUnderLoadMode('graphs')

    expect(chartTitles()).toContain('ART Under Load')
    expect(chartTitles()).not.toContain('Load impact heatmap')
    expect(container.querySelector('.load-impact-card.load-impact-map-mode')).toBeNull()

    await renderUnderLoadMode('heatmap')

    expect(chartTitles()).toEqual(['Load impact heatmap'])
    const heatmapCard = container.querySelector('.load-impact-card.load-impact-map-mode')
    expect(heatmapCard).not.toBeNull()
    expect(heatmapCard?.className).toContain('load-impact-graph-card-span-3')
    expect(heatmapCard?.textContent).toContain('2D')
    expect(heatmapCard?.textContent).toContain('3D')

    const enabledCell = Array.from(heatmapCard!.querySelectorAll<HTMLButtonElement>('.load-impact-cell')).find(cell => !cell.disabled)
    expect(enabledCell).toBeDefined()

    await act(async () => {
      enabledCell?.click()
    })

    expect(heatmapCard?.querySelector('.load-impact-detail')).not.toBeNull()
    expect(heatmapCard?.textContent).toContain('telemetry intervals')
  })

  it('draws one Under Load line per selected group instead of a single aggregate line', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 10, tps: 5, avgMs: 150, errorPct: 0, p50: 130, p90: 180, p95: 200, p99: 240, Checkout_vusers: 10, Search_vusers: 10, Checkout_avgMs: 100, Search_avgMs: 200 },
            { time: '10:01:00', vusers: 20, tps: 9, avgMs: 300, errorPct: 0, p50: 260, p90: 360, p95: 400, p99: 480, Checkout_vusers: 20, Search_vusers: 20, Checkout_avgMs: 200, Search_avgMs: 400 },
          ]}
          expandedChart="load_impact_avgMs"
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup
          groupNames={['Checkout', 'Search']}
          // The keyed mapping is authoritative on Graph Wall; the positional
          // fallback is deliberately reversed to catch color/order coupling.
          groupColors={['#ff8a00', '#00a3ff']}
          groupColorByName={{ Checkout: '#00a3ff', Search: '#ff8a00' }}
          showLoadImpact={false}
          surface="command-center"
          storageScope="apexload.commandCenter.grafana"
          enableGraphGroupTabs
          activeGraphGroupTab="under_load"
          underLoadDisplayMode="graphs"
        />,
      )
    })

    const artUnderLoad = () => Array.from(container.querySelectorAll('.chart-card'))
      .find(chart => chart.textContent?.includes('ART Under Load'))
    const lineFor = (key: string) => artUnderLoad()?.querySelector(`path[data-testid="mock-line"][data-key="${key}"]`)

    expect(lineFor('Checkout__loadImpactAverage')?.getAttribute('data-name')).toBe('Checkout')
    expect(lineFor('Checkout__loadImpactAverage')?.getAttribute('data-stroke')).toBe('#00a3ff')
    expect(lineFor('Checkout__loadImpactAverage')?.getAttribute('data-stroke-dasharray')).toBe('')
    expect(lineFor('Search__loadImpactAverage')?.getAttribute('data-name')).toBe('Search')
    expect(lineFor('Search__loadImpactAverage')?.getAttribute('data-stroke')).toBe('#ff8a00')
    expect(lineFor('average')).toBeNull()
    // Each group line keeps its gradient underlay, as a single average line does.
    for (const key of ['Checkout__loadImpactAverage', 'Search__loadImpactAverage']) {
      expect(artUnderLoad()?.querySelector(`path[data-testid="mock-area"][data-key="${key}"]`)?.getAttribute('data-fill')).toMatch(/^url\(#/)
    }
    expect(artUnderLoad()?.querySelectorAll('linearGradient')).toHaveLength(2)
    expect(new Set(Array.from(artUnderLoad()?.querySelectorAll('linearGradient') ?? []).map(node => node.id)).size).toBe(2)
    expect(artUnderLoad()?.querySelector('[data-testid="mock-x-axis"]')?.getAttribute('data-key')).toBe('vusers')
    expect(artUnderLoad()?.querySelector('.chart-series-legend')?.textContent).toContain('Checkout')
    expect(artUnderLoad()?.querySelector('.chart-series-legend')?.textContent).toContain('Search')

    const searchToggle = Array.from(artUnderLoad()?.querySelectorAll<HTMLInputElement>('input[type="checkbox"]') ?? [])
      .find(input => input.getAttribute('aria-label') === 'Show Search')
    expect(searchToggle?.checked).toBe(true)

    await act(async () => {
      searchToggle?.click()
    })

    expect(lineFor('Search__loadImpactAverage')).toBeNull()
    expect(lineFor('Checkout__loadImpactAverage')).not.toBeNull()
  })

  it('gives groups whose names differ only in case their own Under Load gradients', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 10, tps: 5, avgMs: 150, errorPct: 0, p50: 130, p90: 180, p95: 200, p99: 240, Checkout_vusers: 10, checkout_vusers: 10, Checkout_avgMs: 100, checkout_avgMs: 200 },
            { time: '10:01:00', vusers: 20, tps: 9, avgMs: 300, errorPct: 0, p50: 260, p90: 360, p95: 400, p99: 480, Checkout_vusers: 20, checkout_vusers: 20, Checkout_avgMs: 200, checkout_avgMs: 400 },
          ]}
          expandedChart="load_impact_avgMs"
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup
          groupNames={['Checkout', 'checkout']}
          groupColors={['#ff8a00', '#00a3ff']}
          showLoadImpact={false}
          surface="command-center"
          storageScope="apexload.commandCenter.grafana"
          enableGraphGroupTabs
          activeGraphGroupTab="under_load"
          underLoadDisplayMode="graphs"
        />,
      )
    })
    const artUnderLoad = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('ART Under Load'))
    const fills = ['Checkout__loadImpactAverage', 'checkout__loadImpactAverage'].map(key => artUnderLoad?.querySelector(`path[data-testid="mock-area"][data-key="${key}"]`)?.getAttribute('data-fill'))
    expect(fills.every(fill => fill?.startsWith('url(#'))).toBe(true)
    expect(fills[0]).not.toBe(fills[1])
  })

  it('applies default load-under visibility when old graph preferences are stored', async () => {
    window.localStorage.setItem('apexload.execution.hiddenCharts', '[]')

    await renderCharts(null, false)

    expect(chartTitles()).toContain('ART Under Load')
    expect(chartTitles()).toContain('TPS Under Load')
    expect(chartTitles()).not.toContain('P99 Under Load')
    expect(window.localStorage.getItem('apexload.execution.hiddenCharts')).toContain('load_impact_p99')
    expect(window.localStorage.getItem('apexload.execution.visibleLoadImpactCharts')).toBe('[]')
  })

  it('applies default load-under visibility when archive samples arrive after mount', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[]}
          loadImpactData={[]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
        />,
      )
    })

    expect(container.querySelector('.chart-card')).toBeNull()

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[]}
          loadImpactData={[
            { time: '10:00:00', vusers: 5, tps: 2.5, avgMs: 115, errorPct: 0, p50: 105, p90: 132, p95: 145, p99: 180 },
            { time: '10:01:00', vusers: 15, tps: 6.7, avgMs: 150, errorPct: 0.5, p50: 138, p90: 196, p95: 218, p99: 268 },
            { time: '10:02:00', vusers: 30, tps: 11.6, avgMs: 224, errorPct: 1.1, p50: 202, p90: 308, p95: 340, p99: 410 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
        />,
      )
    })

    expect(chartTitles()).toContain('ART Under Load')
    expect(chartTitles()).toContain('P95 Under Load')
    expect(chartTitles()).not.toContain('P99 Under Load')
  })

  it('moves the expanded graph to the top of the graph grid', async () => {
    await renderCharts('latency')

    let titles = chartTitles()
    expect(titles[0]).toBe('Response Time (ms)')
    expect(container.querySelector('.chart-card')?.className).toContain('expanded')

    await renderCharts(null)

    titles = chartTitles()
    expect(titles[0]).toBe('VUsers')
    expect(titles[1]).toBe('Transactions Per Second')
  })

  it('can suppress the chart-grid Load Impact card when the archive report owns it', async () => {
    await renderCharts(null, false)

    expect(container.querySelector('.load-impact-card:not(.load-impact-card-graph)')).toBeNull()
    expect(container.querySelector('.load-impact-card.load-impact-card-graph')).not.toBeNull()
    expect(chartTitles()[0]).toBe('VUsers')
  })

  it('rearranges graph cards by dragging a chart grabber', async () => {
    await renderCharts()

    expect(chartTitles().slice(0, 3)).toEqual([
      'VUsers',
      'Transactions Per Second',
      'Response Time (ms)',
    ])

    const cards = () => Array.from(container.querySelectorAll<HTMLElement>('.chart-card'))
    const responseCard = cards().find(card => card.textContent?.includes('Response Time (ms)'))
    const vusersCard = cards().find(card => card.textContent?.includes('VUsers'))
    const responseGrabber = responseCard?.querySelector<HTMLElement>('.chart-drag-handle')
    expect(responseGrabber).not.toBeNull()

    const dataTransfer = createDragDataTransfer()
    await act(async () => {
      dispatchDragEvent(responseGrabber!, 'dragstart', dataTransfer)
      dispatchDragEvent(vusersCard!, 'dragover', dataTransfer, { clientX: 0, clientY: 0 })
      dispatchDragEvent(vusersCard!, 'drop', dataTransfer, { clientX: 0, clientY: 0 })
      dispatchDragEvent(responseGrabber!, 'dragend', dataTransfer)
    })

    expect(chartTitles()[0]).toBe('Response Time (ms)')
    expect(window.localStorage.getItem('apexload.execution.chartOrder')).toContain('["latency","vusers","tps"')
  })

  it('rearranges graph cards from the grabber keyboard controls', async () => {
    await renderCharts()

    const tpsGrabber = Array.from(container.querySelectorAll<HTMLElement>('.chart-card'))
      .find(card => card.textContent?.includes('Transactions Per Second'))
      ?.querySelector<HTMLElement>('.chart-drag-handle')
    expect(tpsGrabber).not.toBeNull()

    await act(async () => {
      tpsGrabber?.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, key: 'Home' }))
    })

    expect(chartTitles()[0]).toBe('Transactions Per Second')
    expect(window.localStorage.getItem('apexload.execution.chartOrder')).toContain('["tps","vusers"')
  })

  it('opens final graph settings from a Configure Graphs drawer', async () => {
    await renderCharts(null, false)

    expect(container.querySelector('.charts-customize-bar')).toBeNull()
    expect(container.querySelector('.charts-customize-actions')).toBeNull()
    expect(container.querySelector('.monitor-preset-buttons')).toBeNull()
    expect(container.querySelector('.charts-customize-panel')).toBeNull()
    expect(container.querySelector('.charts-toolbar')?.textContent).toContain('Runtime Graphs')
    expect(container.querySelector('.charts-toolbar')?.textContent).toContain('21 graphs')
    expect(container.querySelector('.charts-config-drawer')).toBeNull()

    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const drawer = container.querySelector('.charts-config-drawer')
    expect(drawer?.textContent).toContain('Graph configuration')
    expect(drawer?.textContent).toContain('Graph Cards')
    expect(drawer?.textContent).toContain('Display Window')
    expect(drawer?.textContent).not.toContain('Max')
    expect(drawer?.textContent).not.toContain('Custom')
    const displayWindowSlider = drawer?.querySelector<HTMLInputElement>('input[aria-label="Graph display window"]')
    expect(displayWindowSlider?.min).toBe('1')
    expect(displayWindowSlider?.max).toBe('61')
    expect(displayWindowSlider?.step).toBe('1')
    expect(displayWindowSlider?.value).toBe('3')
    expect(displayWindowSlider?.getAttribute('aria-valuetext')).toBe('3m')
    const displayWindowControl = drawer?.querySelector<HTMLElement>('.chart-window-slider-control')
    expect(displayWindowControl?.style.getPropertyValue('--chart-window-slider-position')).toBe('3.3333%')
    expect(displayWindowControl?.querySelector('.chart-window-slider-value')?.textContent).toBe('3m')
    expect(displayWindowControl?.querySelector('.chart-window-slider-scale')).toBeNull()
    expect(drawer?.textContent).toContain('Zoom')
    expect(drawer?.textContent).toContain('6 Graphs')
    expect(drawer?.textContent).not.toContain('Role View')
    expect(drawer?.textContent).not.toContain('Graph preset')
    expect(drawer?.textContent).toContain('Display time')
    expect(drawer?.textContent).toContain('Cursor Labels')
    expect(drawer?.textContent).not.toContain('Network latency')
    expect(drawer?.textContent).not.toContain('Removed')
    expect(container.querySelector('.btn-expand')?.hasAttribute('disabled')).toBe(false)
    expect(buttonByText('Clock time')?.getAttribute('aria-pressed')).toBe('true')
    expect(buttonByText('Relative time')?.getAttribute('aria-pressed')).toBe('false')
    expect(buttonByText('Standard')?.getAttribute('aria-pressed')).toBe('true')
    expect(buttonByText('6 Graphs')?.getAttribute('aria-pressed')).toBe('false')
    const cursorLabelToggle = container.querySelector<HTMLInputElement>('input[aria-label="Show cursor labels on graphs"]')
    expect(cursorLabelToggle?.checked).toBe(true)

    const roleSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Graph role view"]')
    expect(roleSelect).toBeNull()

    const errorRateGraphToggle = container.querySelector<HTMLInputElement>('input[aria-label="Show Error Rate (%)"]')
    expect(errorRateGraphToggle?.checked).toBe(true)

    await act(async () => {
      errorRateGraphToggle?.click()
    })

    expect(container.querySelectorAll('.chart-card')).toHaveLength(20)
    expect(container.querySelector('.charts-toolbar')?.textContent).toContain('20 graphs')
    expect(window.localStorage.getItem('apexload.execution.hiddenCharts')).toContain('errors')

    await act(async () => {
      cursorLabelToggle?.click()
    })

    expect(cursorLabelToggle?.checked).toBe(false)
    expect(window.localStorage.getItem('apexload.execution.cursorLabels')).toBe('false')

    await act(async () => {
      container.querySelector<SVGElement>('[data-testid="mock-chart"]')?.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await flushAnimationFrame()
    })

    const hiddenTooltips = Array.from(container.querySelectorAll('[data-testid="mock-tooltip"]'))
    expect(hiddenTooltips.length).toBeGreaterThan(0)
    expect(hiddenTooltips.every(tooltip => tooltip.getAttribute('data-content-hidden') === 'true')).toBe(true)

    await act(async () => {
      buttonByText('Relative time')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(buttonByText('Clock time')?.getAttribute('aria-pressed')).toBe('false')
    expect(buttonByText('Relative time')?.getAttribute('aria-pressed')).toBe('true')
    expect(window.localStorage.getItem('apexload.execution.chartTimeAxisMode')).toBe('relative')

    await act(async () => {
      buttonByText('6 Graphs')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.charts-grid')?.className).toContain('six-up')
    expect(buttonByText('Standard')?.getAttribute('aria-pressed')).toBe('false')
    expect(buttonByText('6 Graphs')?.getAttribute('aria-pressed')).toBe('true')
    expect(window.localStorage.getItem('apexload.execution.chartDensity')).toBe('six_up')
    expect(Array.from(container.querySelectorAll('[data-testid="mock-responsive-container"]')).map(container => container.getAttribute('data-height'))).toEqual(Array(17).fill('132'))
    expect(container.querySelector('.chart-metrics-table')).toBeNull()

    await act(async () => {
      buttonByText('Standard')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.charts-grid')?.className).not.toContain('six-up')
    expect(window.localStorage.getItem('apexload.execution.chartDensity')).toBe('standard')
    expect(container.querySelector('.chart-metrics-table')).not.toBeNull()

    const responseChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Response Time (ms)'))
    const responseLatencyCheckbox = responseChart?.querySelector<HTMLInputElement>('.chart-card-checkbox input[type="checkbox"]')
    expect(responseChart?.textContent).toContain('Include network latency')
    expect(responseLatencyCheckbox?.checked).toBe(true)
    expect(responseChart?.textContent).toContain('110ms')

    await act(async () => {
      responseLatencyCheckbox?.click()
    })

    expect(responseLatencyCheckbox?.checked).toBe(false)
    expect(window.localStorage.getItem('apexload.execution.responseTimeNetworkMode')).toBe('application')
    expect(responseChart?.textContent).toContain('82.6ms')

    expect(container.querySelectorAll('.chart-card')).toHaveLength(20)

    const resetButton = buttonByText('Reset Graphs')
    expect(resetButton?.className).toContain('btn-chip')

    await act(async () => {
      resetButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelectorAll('.chart-card')).toHaveLength(21)
  })

  it('traps graph configuration focus, closes on Escape, and restores its trigger', async () => {
    await renderCharts(null, false)
    const trigger = buttonByText('Configure Graphs')
    trigger?.focus()
    await act(async () => trigger?.click())
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })

    const drawer = container.querySelector<HTMLElement>('.charts-config-drawer')
    const closeButton = drawer?.querySelector<HTMLButtonElement>('button[aria-label="Close"]')
    expect(drawer?.getAttribute('aria-modal')).toBe('true')
    expect(document.activeElement).toBe(closeButton)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true }))
    })
    expect(drawer?.contains(document.activeElement)).toBe(true)
    expect(document.activeElement).not.toBe(closeButton)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(container.querySelector('.charts-config-drawer')).toBeNull()
    expect(document.activeElement).toBe(trigger)
  })

  it('changes the graph display window from the minute slider', async () => {
    const onTimeRangeChange = vi.fn()
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130 },
            { time: '10:00:01', vusers: 4, tps: 2, avgMs: 110, errorPct: 0, p50: 85, p90: 105, p99: 135 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={onTimeRangeChange}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
        />,
      )
    })

    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const displayWindowSlider = container.querySelector<HTMLInputElement>('input[aria-label="Graph display window"]')
    expect(displayWindowSlider).not.toBeNull()
    const setSliderValue = (value: string) => {
      const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      valueSetter?.call(displayWindowSlider, value)
      displayWindowSlider!.dispatchEvent(new Event('input', { bubbles: true }))
      displayWindowSlider!.dispatchEvent(new Event('change', { bubbles: true }))
    }

    await act(async () => {
      setSliderValue('30')
    })
    expect(onTimeRangeChange).toHaveBeenLastCalledWith('30m')

    await act(async () => {
      setSliderValue('31')
    })
    expect(onTimeRangeChange).toHaveBeenLastCalledWith('31m')

    const presetGroup = container.querySelector('[aria-label="Graph display window presets"]')
    expect(presetGroup?.textContent).toContain('1m')
    expect(presetGroup?.textContent).toContain('3m')
    expect(presetGroup?.textContent).toContain('5m')
    expect(presetGroup?.textContent).toContain('10m')
    expect(presetGroup?.textContent).toContain('1h')
    await act(async () => {
      Array.from(presetGroup?.querySelectorAll<HTMLButtonElement>('button') ?? []).find(button => button.textContent === '10m')?.click()
    })
    expect(onTimeRangeChange).toHaveBeenLastCalledWith('10m')
    await act(async () => {
      presetGroup?.querySelector<HTMLButtonElement>('button:last-child')?.click()
    })
    expect(onTimeRangeChange).toHaveBeenLastCalledWith('60m')
  })

  it('runs the display window slider to the scheduled run length', async () => {
    const onTimeRangeChange = vi.fn()
    const renderWindow = async (timeRange: '10m' | '40m' | 'all', displayWindowMaxMinutes: number) => {
      await act(async () => {
        root.render(
          <TestExecutionCharts
            filteredData={[
              { time: '10:00:00', vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130 },
              { time: '10:00:01', vusers: 4, tps: 2, avgMs: 110, errorPct: 0, p50: 85, p90: 105, p99: 135 },
            ]}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange={timeRange}
            onTimeRangeChange={onTimeRangeChange}
            displayWindowMaxMinutes={displayWindowMaxMinutes}
            isMultiGroup={false}
            groupNames={[]}
            groupColors={['#00a3ff']}
          />,
        )
      })
    }
    await renderWindow('10m', 25)
    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const slider = () => container.querySelector<HTMLInputElement>('input[aria-label="Graph display window"]')!
    // A 25-minute schedule: minutes 1-25, then All.
    expect(slider().max).toBe('26')
    expect(slider().value).toBe('10')
    const presets = () => Array.from(container.querySelectorAll('[aria-label="Graph display window presets"] button')).map(button => button.textContent)
    expect(presets()).toEqual(['1m', '3m', '5m', '10m'])

    const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      valueSetter?.call(slider(), '25')
      slider().dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onTimeRangeChange).toHaveBeenLastCalledWith('25m')
    await act(async () => {
      valueSetter?.call(slider(), '26')
      slider().dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onTimeRangeChange).toHaveBeenLastCalledWith('all')

    // A window longer than the schedule becomes All, so a run that outlasts
    // its schedule is not trimmed while the slider reads All.
    onTimeRangeChange.mockClear()
    await renderWindow('40m', 25)
    expect(onTimeRangeChange).toHaveBeenCalledWith('all')
    expect(slider().value).toBe('26')
    expect(slider().getAttribute('aria-valuetext')).toBe('All')

    // A two-hour schedule reaches past the old one-hour limit.
    await renderWindow('all', 120)
    expect(slider().max).toBe('121')
    expect(presets()).toEqual(['1m', '3m', '5m', '10m', '1h'])
  })

  it('applies seconds to the live response-time graph title and axis', async () => {
    await renderCharts(null, true, true)
    const responseChart = () => Array.from(container.querySelectorAll<HTMLElement>('.chart-card'))
      .find(chart => chart.querySelector('.chart-title')?.textContent === 'Response Time (ms)')

    expect(responseChart()).not.toBeNull()
    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const drawer = container.querySelector('.charts-config-drawer')
    const secondsButton = Array.from(drawer?.querySelectorAll('button') ?? [])
      .find(button => button.textContent?.trim() === 'Seconds')
    expect(secondsButton).toBeDefined()
    await act(async () => {
      secondsButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })

    const secondsResponseChart = Array.from(container.querySelectorAll<HTMLElement>('.chart-card'))
      .find(chart => chart.querySelector('.chart-title')?.textContent === 'Response Time (s)')
    expect(secondsResponseChart).not.toBeNull()
    expect(secondsResponseChart?.querySelector('[data-testid="mock-y-axis"]')?.textContent).toContain('0.1')
    expect(secondsResponseChart?.textContent).toContain('0.11 s')
    expect(secondsResponseChart?.textContent).not.toContain('110ms')

    const underLoadTab = Array.from(container.querySelectorAll('button'))
      .find(button => button.textContent?.includes('Under Load'))
    await act(async () => {
      underLoadTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const secondsArtUnderLoad = Array.from(container.querySelectorAll<HTMLElement>('.chart-card'))
      .find(chart => chart.querySelector('.chart-title')?.textContent === 'ART Under Load')
    expect(secondsArtUnderLoad?.textContent).toContain('0.11 s')

    const millisecondsButton = Array.from(drawer?.querySelectorAll('button') ?? [])
      .find(button => button.textContent?.trim() === 'Milliseconds')
    await act(async () => {
      millisecondsButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })
    expect(secondsArtUnderLoad?.textContent).toContain('110ms')
  })

  it('switches the route latency graph between total, phase, and stability diagnostics', async () => {
    await renderCharts()

    const routeChart = () => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Route Latency (ms)'))
    const routeButton = (label: string) => Array.from(routeChart()?.querySelectorAll('button') ?? []).find(button => button.textContent === label)

    expect(routeChart()?.querySelector('path[data-testid="mock-line"][data-key="latency_edge"][data-name="edge"]')).not.toBeNull()
    expect(routeChart()?.textContent).toContain('HTTP 204')
    expect(routeChart()?.textContent).toContain('192.0.2.10')
    expect(routeChart()?.textContent).toContain('91.7%')

    await act(async () => {
      routeButton('Phases')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(window.localStorage.getItem('apexload.execution.routeLatencyMode')).toBe('phases')
    expect(routeChart()?.querySelector('path[data-testid="mock-line"][data-key="latency_dns_edge"][data-name="DNS"]')).not.toBeNull()
    expect(routeChart()?.querySelector('path[data-testid="mock-line"][data-key="latency_connect_edge"][data-name="TCP Connect"]')).not.toBeNull()
    expect(routeChart()?.querySelector('path[data-testid="mock-line"][data-key="latency_ttfb_edge"][data-name="TTFB"]')).not.toBeNull()

    await act(async () => {
      routeButton('Stability')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(window.localStorage.getItem('apexload.execution.routeLatencyMode')).toBe('stability')
    expect(axisLabels(routeChart())).toEqual([])
    expect(axisAriaLabels(routeChart())).toEqual(expect.arrayContaining(['Show Jitter (ms) axis label', 'Show Success (%) axis label']))
    expect(routeChart()?.querySelector('path[data-testid="mock-line"][data-key="latency_jitter_edge"][data-name="Jitter"]')).not.toBeNull()
    expect(routeChart()?.querySelector('path[data-testid="mock-line"][data-key="latency_success_rate_edge"][data-name="Success Rate"][data-y-axis-id="successRate"]')).not.toBeNull()
  })

  it('draws metric SLA limits on the route latency view each one judges', async () => {
    const lines = metricSlaRouteLatencyLines([
      { family: 'network_latency', metric: 'probe_total_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100 },
      { family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 40 },
      { family: 'network_latency', metric: 'jitter_ms', unit: 'ms', statistic: 'max', comparator: 'lt', threshold: 5 },
      { family: 'network_latency', metric: 'probe_success_pct', unit: 'percent', statistic: 'avg', comparator: 'gte', threshold: 99 },
      { family: 'network_latency', metric: 'probe_total_ms', unit: 'ms', statistic: 'max', comparator: 'lte', threshold: 250, dimensions: { endpoint: 'other' } },
      { family: 'network_latency', metric: 'dns_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 30 },
    ])
    await renderCharts(null, true, false, undefined, lines)

    const routeChart = () => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Route Latency (ms)'))
    const routeButton = (label: string) => Array.from(routeChart()?.querySelectorAll('button') ?? []).find(button => button.textContent === label)
    const limits = () => Array.from(routeChart()?.querySelectorAll('[data-testid="mock-reference-line"]') ?? [])
      .filter(line => line.getAttribute('data-y') !== '')
      .map(line => `${line.getAttribute('data-y')}@${line.getAttribute('data-y-axis-id')}`)
    const tableLimits = () => Array.from(routeChart()?.querySelectorAll('.chart-a11y-table tr') ?? [])
      .filter(row => row.querySelector('th')?.textContent === 'Metric SLA limit')
      .map(row => row.querySelector('td')?.textContent)

    // All targets plot the whole probe, so only probe total limits belong there (a route latency
    // limit judges the TCP connect time). The one pinned to an endpoint the chart does not plot is not drawn.
    expect(limits().map(limit => limit.split('@')[0])).toEqual(['100'])
    expect(tableLimits()).toEqual(['SLA ≤ 100 ms'])

    await act(async () => {
      routeButton('Phases')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    // One target: a limit pinned to a different endpoint is not drawn, the route latency limit sits
    // beside the TCP row, and the DNS metric gets no line.
    expect(limits().map(limit => limit.split('@')[0])).toEqual(['100', '40'])
    expect(tableLimits()).toEqual(['SLA ≤ 100 ms', 'TCP Connect SLA ≤ 40 ms'])

    await act(async () => {
      routeButton('Stability')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(limits().find(limit => limit.startsWith('5@'))).toBeDefined()
    expect(limits()).toContain('99@successRate')
    expect(tableLimits()).toEqual(['SLA < 5 ms', 'SLA ≥ 99%'])
  })

  async function renderRouteLatencyCharts(lines: MetricSlaChartLine[], options: { routeLatencyTargetNames?: ReadonlyMap<string, string>; live?: boolean } = {}) {
    const point = (time: string, offset: number) => ({
      time, vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130,
      'latency_edge.example.test': 20 + offset,
      'latency_connect_edge.example.test': 8 + offset,
      'latency_api.example.test': 30 + offset,
      'latency_connect_api.example.test': 9 + offset,
    })
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[point('10:00:00', 0), point('10:00:01', 1)]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
          metricSlaLines={lines}
          routeLatencyTargetNames={options.routeLatencyTargetNames}
          latestLatency={options.live ? {
            targets: [
              { name: 'edge', endpoint: 'edge.example.test', latency_ms: 21, sample_count: 2 },
              { name: 'api', endpoint: 'api.example.test', latency_ms: 31, sample_count: 2 },
            ],
          } as never : undefined}
        />,
      )
    })
  }
  const routeLatencyChart = () => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.querySelector('.chart-title')?.textContent?.startsWith('Route Latency ('))
  const routeLatencyLimits = () => Array.from(routeLatencyChart()?.querySelectorAll('[data-testid="mock-reference-line"]') ?? [])
    .map(line => line.getAttribute('data-y'))
    .filter(value => value !== '')
  const routeLatencyTableLimits = () => Array.from(routeLatencyChart()?.querySelectorAll('.chart-a11y-table tr') ?? [])
    .filter(row => row.querySelector('th')?.textContent === 'Metric SLA limit')
    .map(row => row.querySelector('td')?.textContent)

  it('labels metric SLA limits in seconds without moving them when the graphs show seconds', async () => {
    window.localStorage.setItem('apexload.execution.chartTimeUnit', 'seconds')
    await renderRouteLatencyCharts(metricSlaRouteLatencyLines([
      { family: 'network_latency', metric: 'probe_total_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 250 },
      { family: 'network_latency', metric: 'probe_success_pct', unit: 'percent', statistic: 'avg', comparator: 'gte', threshold: 99 },
    ]))
    expect(routeLatencyChart()?.querySelector('.chart-title')?.textContent).toBe('Route Latency (s)')
    // The plotted values stay in milliseconds (only the axis ticks are shown in seconds), so the line does too.
    expect(routeLatencyLimits()).toEqual(['250'])
    expect(routeLatencyTableLimits()).toEqual(['SLA ≤ 0.25 s'])
  })

  it('draws a pinned limit on the all-targets view only while its own target is shown', async () => {
    const lines = metricSlaRouteLatencyLines([
      { family: 'network_latency', metric: 'probe_total_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100 },
      { family: 'network_latency', metric: 'probe_total_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 200, dimensions: { endpoint: 'edge.example.test' } },
      { family: 'network_latency', metric: 'probe_total_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 300, dimensions: { target: 'api' } },
      { family: 'network_latency', metric: 'probe_total_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 400, dimensions: { endpoint: 'elsewhere.example.test' } },
    ])
    // The api target is keyed by its endpoint: its name comes from the run's archive.
    await renderRouteLatencyCharts(lines, { routeLatencyTargetNames: new Map([['latency_api.example.test', 'api']]) })
    expect(routeLatencyLimits()).toEqual(['100', '200', '300'])
    expect(routeLatencyTableLimits()).toEqual(['SLA ≤ 100 ms', 'SLA ≤ 200 ms · edge.example.test', 'SLA ≤ 300 ms · api'])

    const showSeries = (label: string) => routeLatencyChart()?.querySelector<HTMLInputElement>(`input[aria-label="Show ${label}"]`)
    await act(async () => { showSeries('edge.example.test')?.click() })
    expect(routeLatencyLimits()).toEqual(['100', '300'])
    await act(async () => { showSeries('edge.example.test')?.click() })
    await act(async () => { showSeries('api.example.test')?.click() })
    expect(routeLatencyLimits()).toEqual(['100', '200'])
  })

  it('finds a target pinned by name on the phase view once live metrics are gone', async () => {
    const lines = metricSlaRouteLatencyLines([
      { family: 'network_latency', metric: 'connect_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 40, dimensions: { target: 'api' } },
    ])
    window.localStorage.setItem('apexload.execution.routeLatencyMode', 'phases')
    await renderRouteLatencyCharts(lines)
    const select = () => routeLatencyChart()?.querySelector<HTMLSelectElement>('select[aria-label="Route latency target"]')
    await act(async () => {
      const element = select()!
      element.value = 'latency_api.example.test'
      element.dispatchEvent(new Event('change', { bubbles: true }))
    })
    // Without a name for the endpoint-keyed series, the name-pinned limit has nothing to match.
    expect(routeLatencyLimits()).toEqual([])
    await renderRouteLatencyCharts(lines, { routeLatencyTargetNames: new Map([['latency_api.example.test', 'api']]) })
    expect(routeLatencyLimits()).toEqual(['40'])
    expect(routeLatencyTableLimits()).toEqual(['TCP Connect SLA ≤ 40 ms · api'])
  })

  it('draws no metric SLA limit without one', async () => {
    await renderCharts()
    const routeChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Route Latency (ms)'))
    expect(Array.from(routeChart?.querySelectorAll('[data-testid="mock-reference-line"]') ?? []).filter(line => line.getAttribute('data-y') !== '')).toEqual([])
    expect(routeChart?.textContent).not.toContain('Metric SLA limit')
  })

  it('renders generator impact metrics and per-generator verdict rows', async () => {
    await renderCharts()

    const impactChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Generator Impact'))

    expect(impactChart?.querySelector('path[data-testid="mock-line"][data-key="containerCPUUsagePct"][data-name="Container CPU"]')).not.toBeNull()
    expect(impactChart?.querySelector('path[data-testid="mock-line"][data-key="containerCPUThrottledSecondsRate"][data-name="CPU Throttle"]')).not.toBeNull()
    expect(impactChart?.textContent).toContain('Likely impact')
    expect(impactChart?.textContent).toContain('gen-a')
    expect(impactChart?.textContent).toContain('gen-b')
    expect(impactChart?.textContent).toContain('CPU saturation')
    expect(impactChart?.textContent).toContain('Generator imbalance')
    expect(impactChart?.textContent).toContain('n/a')
  })

  it('pages imported graphs by nine and resets or clamps pages as the dashboard changes', async () => {
    const dashboard = (id: string, count: number): ImportedDashboardResult => ({
      dashboard_id: id,
      dashboard_title: `Dashboard ${id}`,
      panels: Array.from({ length: count }, (_, panelId) => ({
        panel_id: panelId,
        title: `Panel ${panelId}`,
        kind: 'line',
        series: [],
      })),
    })
    const renderImported = async (dashboards: ImportedDashboardResult[], runId = 'run-a') => {
      await act(async () => {
        root.render(
          <TestExecutionCharts
            filteredData={[]}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="all"
            onTimeRangeChange={vi.fn()}
            isMultiGroup={false}
            groupNames={[]}
            groupColors={[]}
            showLoadImpact={false}
            surface="command-center"
            storageScope="apexload.commandCenter.grafana"
            runId={runId}
            enableGraphGroupTabs
            activeGraphGroupTab="imported"
            importedDashboards={dashboards}
          />,
        )
      })
    }
    const ids = () => Array.from(container.querySelectorAll<HTMLElement>('.chart-card[data-chart-id]')).map(card => card.dataset.chartId)
    const pageSummary = () => container.querySelector('[aria-label="Graph pages"]')?.textContent
    const nextPage = async () => {
      await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="Next graph page"]')!.click())
    }

    const dashboards = [dashboard('a', 12), dashboard('b', 11)]
    await renderImported(dashboards)
    expect(ids()).toEqual(Array.from({ length: 9 }, (_, id) => `gdash_a_${id}`))
    expect(pageSummary()).toContain('Graphs 1–9 of 12 · Page 1 of 2')

    await nextPage()
    expect(ids()).toEqual(['gdash_a_9', 'gdash_a_10', 'gdash_a_11'])

    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Imported dashboards"] button'))
      .find(button => button.textContent?.startsWith('Dashboard b'))!.click())
    expect(ids()).toEqual(Array.from({ length: 9 }, (_, id) => `gdash_b_${id}`))
    expect(pageSummary()).toContain('Page 1 of 2')

    await nextPage()
    expect(ids()).toEqual(['gdash_b_9', 'gdash_b_10'])

    await renderImported([dashboards[0], dashboard('b', 2)])
    expect(ids()).toEqual(['gdash_b_0', 'gdash_b_1'])
    expect(pageSummary()).toContain('Page 1 of 1')

    await renderImported(dashboards)
    expect(pageSummary()).toContain('Page 1 of 2')
    await nextPage()
    await renderImported(dashboards, 'run-b')
    expect(pageSummary()).toContain('Page 1 of 2')

    await nextPage()
    await act(async () => buttonByText('Configure Graphs')!.click())
    await act(async () => buttonByText('Reset Graphs')!.click())
    expect(pageSummary()).toContain('Page 1 of 2')
    expect(ids()).toHaveLength(9)
  })

  it('renders compact command-center graph cards with a shared cursor crosshair', async () => {
    const onActiveCursorChange = vi.fn()
    window.localStorage.setItem('apexload.commandCenter.ops.chartDensity', 'six_up')

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', timestampMs: 0, vusers: 2, tps: 1, targetTps: 3, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p95: 115, p99: 130 },
            { time: '10:00:01', timestampMs: 1_000, vusers: 4, tps: 2, targetTps: 3, avgMs: 110, errorPct: 0.1, p50: 85, p90: 105, p95: 118, p99: 135 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
          surface="command-center"
          storageScope="apexload.commandCenter.ops"
          defaultDensity="command_center"
          activeCursor={{ label: '10:00:01', timestampMs: 1_000 }}
          onActiveCursorChange={onActiveCursorChange}
        />,
      )
    })

    expect(container.querySelector('.charts-grid')?.className).toContain('command-center-compact')
    expect(window.localStorage.getItem('apexload.commandCenter.ops.chartDensity')).toBe('command_center')
    expect(container.querySelector('.chart-card')?.className).toContain('command-center-chart-card')
    const compactHeatmapCard = container.querySelector('.load-impact-card.load-impact-card-graph')
    expect(compactHeatmapCard?.className).toContain('load-impact-graph-card-span-3')
    expect(compactHeatmapCard?.className).toContain('command-center-chart-card')
    const compactHeights = Array.from(container.querySelectorAll('[data-testid="mock-responsive-container"]')).map(item => item.getAttribute('data-height'))
    expect(compactHeights.length).toBeGreaterThan(0)
    expect(compactHeights.every(height => height === '170')).toBe(true)

    const cursorLines = Array.from(container.querySelectorAll('[data-testid="mock-reference-line"]'))
    expect(cursorLines.length).toBeGreaterThan(1)
    const cursorXValues = cursorLines.map(line => line.getAttribute('data-x'))
    expect(cursorXValues).toContain('10:00:01')
    expect(cursorXValues.every(value => Boolean(value))).toBe(true)

    const tpsChart = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Transactions Per Second'))
    expect(tpsChart?.querySelector('path[data-testid="mock-line"][data-name="Total"]')?.getAttribute('data-key')).toBe('tps__smoothed')
    expect(tpsChart?.querySelector('path[data-testid="mock-line"][data-name="Target"]')?.getAttribute('data-key')).toBe('targetTps')

    await act(async () => {
      tpsChart?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 180, clientY: 160 }))
    })

    expect(container.querySelector('.chart-context-menu-title')?.textContent).toBe('Transactions Per Second')
    expect(menuActionTexts()).toContain('Overlay VUsers')

    await act(async () => {
      menuButton('Overlay VUsers')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const tpsChartWithOverlay = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Transactions Per Second + VUsers'))
    expect(tpsChartWithOverlay).not.toBeUndefined()
    expect(tpsChartWithOverlay?.querySelector('path[data-testid="mock-line"][data-name="Active VUsers"]')?.getAttribute('data-key')).toBe('vusers')
    expect(tpsChartWithOverlay?.querySelector('path[data-testid="mock-line"][data-name="Total"]')?.getAttribute('data-key')).toBe('tps__smoothed')
    expect(tpsChartWithOverlay?.querySelector('path[data-testid="mock-reference-line"]')?.getAttribute('data-y-axis-id')).toBe('metric')

    await act(async () => {
      tpsChartWithOverlay?.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 200, clientY: 170 }))
    })

    expect(menuActionTexts()).toContain('Overlay ART')

    await act(async () => {
      menuButton('Overlay ART')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const tpsChartWithArtOverlay = Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Transactions Per Second + VUsers + ART'))
    expect(tpsChartWithArtOverlay).not.toBeUndefined()
    expect(tpsChartWithArtOverlay?.querySelector('path[data-testid="mock-line"][data-name="ART"]')?.getAttribute('data-key')).toBe('avgMs__smoothed')

    await act(async () => {
      container.querySelector<SVGElement>('[data-testid="mock-chart"]')?.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await flushAnimationFrame()
    })

    // The shared cursor resolves the hovered index against this chart's exact
    // rendered data, keeping differently-downsampled charts aligned by time.
    expect(onActiveCursorChange).toHaveBeenCalledWith(expect.objectContaining({ label: '10:00:01', timestampMs: 1_000 }))
  })

  it('cancels a pending mouse-move frame when the pointer leaves the chart', async () => {
    let pendingFrame: FrameRequestCallback | undefined
    const requestFrame = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(callback => {
      pendingFrame = callback
      return 91
    })
    const cancelFrame = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => undefined)
    const onActiveCursorChange = vi.fn()
    const onChartMouseMove = vi.fn()

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', timestampMs: 0, vusers: 2, tps: 1, avgMs: 0, errorPct: 0, p50: 0, p90: 0, p99: 0 },
            { time: '10:00:01', timestampMs: 1_000, vusers: 4, tps: 2, avgMs: 0, errorPct: 0, p50: 0, p90: 0, p99: 0 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={onChartMouseMove}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={[]}
          surface="command-center"
          onActiveCursorChange={onActiveCursorChange}
        />,
      )
    })
    const chart = container.querySelector<SVGElement>('[data-testid="mock-chart"]')
    const card = chart?.closest('.chart-card')
    await act(async () => chart?.dispatchEvent(new MouseEvent('mousemove', { bubbles: true })))
    expect(requestFrame).toHaveBeenCalled()
    await act(async () => card?.dispatchEvent(new MouseEvent('mouseout', { bubbles: true })))
    expect(cancelFrame).toHaveBeenCalledWith(91)
    pendingFrame?.(0)
    expect(onChartMouseMove).not.toHaveBeenCalled()
    expect(onActiveCursorChange).not.toHaveBeenCalled()
    requestFrame.mockRestore()
    cancelFrame.mockRestore()
  })

  it('flushes the pending drag anchor before applying a quick mouse-up zoom', async () => {
    let pendingFrame: FrameRequestCallback | undefined
    const requestFrame = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(callback => {
      pendingFrame = callback
      return 92
    })
    const cancelFrame = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => undefined)
    const calls: string[] = []
    const onChartMouseDown = vi.fn(() => calls.push('down'))
    const onChartMouseMove = vi.fn(() => calls.push('move'))
    const onZoom = vi.fn(() => calls.push('zoom'))

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', timestampMs: 0, vusers: 2, tps: 1, avgMs: 0, errorPct: 0, p50: 0, p90: 0, p99: 0 },
            { time: '10:00:01', timestampMs: 1_000, vusers: 4, tps: 2, avgMs: 0, errorPct: 0, p50: 0, p90: 0, p99: 0 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={onChartMouseDown}
          onChartMouseMove={onChartMouseMove}
          onZoom={onZoom}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={[]}
        />,
      )
    })

    const chart = container.querySelector<SVGElement>('[data-testid="mock-chart"]')
    await act(async () => {
      chart?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
      chart?.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      chart?.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }))
    })

    expect(requestFrame).toHaveBeenCalled()
    expect(cancelFrame).toHaveBeenCalledWith(92)
    expect(onChartMouseDown).toHaveBeenCalledWith({ label: '10:00:00', timestampMs: 0 })
    expect(onChartMouseMove).toHaveBeenCalledWith({ label: '10:00:01', timestampMs: 1_000 })
    expect(calls).toEqual(['down', 'move', 'zoom'])
    pendingFrame?.(0)
    expect(onChartMouseMove).toHaveBeenCalledTimes(1)

    requestFrame.mockRestore()
    cancelFrame.mockRestore()
  })

  it('toggles gradient underlays and dense chart downsampling from graph options', async () => {
    const denseData = Array.from({ length: 600 }, (_, index) => ({
      time: `10:${String(Math.floor(index / 60)).padStart(2, '0')}:${String(index % 60).padStart(2, '0')}`,
      vusers: index % 40,
      tps: index === 320 ? 120 : index % 8,
      targetTps: 40,
      avgMs: index === 410 ? 1800 : 100 + (index % 13),
      errorPct: index % 25 === 0 ? 2 : 0,
      p50: 90,
      p90: 120,
      p95: 150,
      p99: 220,
    }))

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={denseData}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
          surface="command-center"
          storageScope="apexload.commandCenter.ops"
          defaultDensity="command_center"
        />,
      )
    })

    const dataLengths = () => Array.from(container.querySelectorAll('[data-testid="mock-chart"]'))
      .map(chart => Number(chart.getAttribute('data-length')))
      .filter(value => Number.isFinite(value) && value > 0)
    const tpsChart = () => Array.from(container.querySelectorAll('.chart-card')).find(chart => chart.textContent?.includes('Transactions Per Second'))
    const tpsGradientUnderlay = () => tpsChart()?.querySelector('path[data-testid="mock-area"][data-name="Total"]')

    expect(Math.max(...dataLengths())).toBeLessThan(denseData.length)
    expect(tpsGradientUnderlay()).not.toBeNull()

    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const gradientCheckbox = container.querySelector<HTMLInputElement>('input[aria-label="Show gradient underlay on graphs"]')
    const downsampleCheckbox = container.querySelector<HTMLInputElement>('input[aria-label="Downsample dense charts"]')

    expect(gradientCheckbox?.checked).toBe(true)
    expect(downsampleCheckbox?.checked).toBe(true)

    await act(async () => {
      gradientCheckbox?.click()
    })

    expect(window.localStorage.getItem('apexload.commandCenter.ops.gradientUnderlays')).toBe('false')
    expect(tpsGradientUnderlay()).toBeNull()

    await act(async () => {
      downsampleCheckbox?.click()
    })

    expect(window.localStorage.getItem('apexload.commandCenter.ops.downsampleCharts')).toBe('false')
    expect(Math.max(...dataLengths())).toBe(denseData.length)
  })

  it('keeps selected graph granularity after an immediate remount', async () => {
    window.localStorage.setItem('apexload.execution.chartGranularity', '1')
    await renderCharts()

    // The granularity control lives in the "Configure Graphs" drawer.
    const openGranularityDrawer = async () => {
      const configureButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.trim() === 'Configure Graphs')
      expect(configureButton).toBeDefined()
      await act(async () => configureButton?.click())
      return container.querySelector<HTMLSelectElement>('select[aria-label="Graph granularity"]')
    }

    const granularitySelect = await openGranularityDrawer()
    expect(granularitySelect).toBeTruthy()
    if (!granularitySelect) return

    await act(async () => {
      granularitySelect.value = '15'
      granularitySelect.dispatchEvent(new Event('change', { bubbles: true }))
      // Simulate a rapid remount from surrounding workspace/live-refresh churn.
      root.render(<div />)
    })

    await renderCharts()

    const remountedSelect = await openGranularityDrawer()
    expect(remountedSelect?.value).toBe('15')
    expect(window.localStorage.getItem('apexload.execution.chartGranularity')).toBe('15')
  })

  it('preserves underlying Command Center chart series when Overlay VUsers is toggled over stale or stranded metric filters', async () => {
    window.localStorage.setItem(
      'apexload.commandCenter.grafana.chartMetricFilters',
      JSON.stringify({
        tps: ['Checkout_tps'],
        latency: ['vusers'],
        errors: ['transaction:OldCheckout:errorPct'],
      }),
    )

    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', timestampMs: 0, vusers: 50, tps: 12, targetTps: 20, Browse_tps: 12, avgMs: 110, Browse_avgMs: 110, errorPct: 0.4, Browse_errorPct: 0.4, p50: 80, p90: 100, p95: 115, p99: 130 },
            { time: '10:00:01', timestampMs: 1_000, vusers: 100, tps: 18, targetTps: 20, Browse_tps: 18, avgMs: 120, Browse_avgMs: 120, errorPct: 0.5, Browse_errorPct: 0.5, p50: 85, p90: 105, p95: 118, p99: 135 },
          ]}
          expandedChart="tps"
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea
          refAreaLeft="10:00:00"
          refAreaEnd="10:00:01"
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup
          groupNames={['Browse']}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
          surface="command-center"
          storageScope="apexload.commandCenter.grafana"
          defaultDensity="command_center"
        />,
      )
    })

    const cardById = (id: string) => container.querySelector<HTMLElement>(`[data-chart-id="${id}"]`)

    // Target TPS belongs only on the TPS chart, never on Error Rate or Response Percentile charts.
    expect(cardById('tps')?.querySelector('path[data-testid="mock-line"][data-name="Target"]')).not.toBeNull()
    expect(cardById('errors')?.querySelector('path[data-testid="mock-line"][data-name="Target"]')).toBeNull()
    expect(cardById('latency_p95')?.querySelector('path[data-testid="mock-line"][data-name="Target"]')).toBeNull()

    for (const chartId of ['tps', 'latency', 'errors']) {
      const card = cardById(chartId)!
      await act(async () => {
        card.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 180, clientY: 160 }))
      })
      await act(async () => {
        menuButton('Overlay VUsers')?.click()
      })
    }

    const tpsCard = cardById('tps')!
    expect(tpsCard.querySelector('path[data-testid="mock-line"][data-name="Total"]')).not.toBeNull()
    expect(tpsCard.querySelector('path[data-testid="mock-line"][data-name="Browse"]')).not.toBeNull()
    expect(tpsCard.querySelector('path[data-testid="mock-line"][data-name="Target"]')).not.toBeNull()
    expect(tpsCard.querySelector('path[data-testid="mock-line"][data-name="Active VUsers"]')?.getAttribute('data-y-axis-id')).toBe('vusers')
    expect(tpsCard.querySelector('rect[data-testid="mock-reference-area"]')?.getAttribute('data-y-axis-id')).toBe('metric')

    const latencyCard = cardById('latency')!
    expect(latencyCard.querySelector('path[data-testid="mock-line"][data-name="Total"]')).not.toBeNull()
    expect(latencyCard.querySelector('path[data-testid="mock-line"][data-name="Browse"]')).not.toBeNull()
    expect(latencyCard.querySelector('path[data-testid="mock-line"][data-name="Active VUsers"]')?.getAttribute('data-y-axis-id')).toBe('vusers')

    const errorsCard = cardById('errors')!
    expect(errorsCard.querySelector('path[data-testid="mock-line"][data-name="Total"]')).not.toBeNull()
    expect(errorsCard.querySelector('path[data-testid="mock-line"][data-name="Browse"]')).not.toBeNull()
    expect(errorsCard.querySelector('path[data-testid="mock-line"][data-name="Active VUsers"]')?.getAttribute('data-y-axis-id')).toBe('vusers')

    // Unchecking one of two primary series keeps the last primary series locked so the
    // chart can never be left showing only the VUsers overlay.
    const hideTotal = tpsCard.querySelector<HTMLInputElement>('input[aria-label="Show Total"]')!
    const showBrowse = tpsCard.querySelector<HTMLInputElement>('input[aria-label="Show Browse"]')!
    const showVusers = tpsCard.querySelector<HTMLInputElement>('input[aria-label="Show Active VUsers"]')!
    expect(hideTotal.disabled).toBe(false)
    await act(async () => {
      hideTotal.click()
    })
    expect(tpsCard.querySelector('path[data-testid="mock-line"][data-name="Total"]')).toBeNull()
    expect(tpsCard.querySelector('path[data-testid="mock-line"][data-name="Browse"]')).not.toBeNull()
    expect(showBrowse.disabled).toBe(true)
    expect(showVusers.disabled).toBe(false)

    // Hiding the VUsers overlay on latency removes the stranded ['vusers'] filter entry cleanly.
    await act(async () => {
      latencyCard.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 180, clientY: 160 }))
    })
    await act(async () => {
      menuButton('Hide VUsers Overlay')?.click()
    })
    const persistedFilters = JSON.parse(window.localStorage.getItem('apexload.commandCenter.grafana.chartMetricFilters') ?? '{}') as Record<string, string[]>
    expect(persistedFilters.latency).toBeUndefined()
  })

  it('keeps overlays off the primary Y-axis on Generator Impact, Route Latency, and selected-series highlights, and renders overlays on Under Load graphs', async () => {
    await renderGraphSourceState({
      activeGraphGroupTab: 'infrastructure',
      expandedChart: 'generator_impact',
      filteredData: [
        {
          time: '10:00:00',
          timestampMs: 0,
          vusers: 2500,
          tps: 80,
          avgMs: 110,
          errorPct: 0,
          p50: 80,
          p90: 100,
          p95: 120,
          p99: 150,
          containerCPUUsagePct: 42,
          gcPauseMs: 4,
          latency_api_443: 6,
          latency_api_443__jitter: 1.2,
          latency_api_443__successRate: 99.5,
        },
        {
          time: '10:00:01',
          timestampMs: 1_000,
          vusers: 3000,
          tps: 95,
          avgMs: 125,
          errorPct: 0,
          p50: 85,
          p90: 105,
          p95: 130,
          p99: 165,
          containerCPUUsagePct: 48,
          gcPauseMs: 5,
          latency_api_443: 7,
          latency_api_443__jitter: 1.5,
          latency_api_443__successRate: 99.8,
        },
      ],
    })

    const impactCard = container.querySelector<HTMLElement>('[data-chart-id="generator_impact"]')!
    await act(async () => {
      impactCard.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }))
    })
    await act(async () => {
      menuButton('Overlay VUsers')!.click()
    })

    const impactVuserLines = Array.from(impactCard.querySelectorAll('path[data-testid="mock-line"][data-name="Active VUsers"]'))
    expect(impactVuserLines).toHaveLength(1)
    expect(impactVuserLines[0]?.getAttribute('data-y-axis-id')).toBe('vusers')
    expect(impactCard.querySelector('path[data-testid="mock-line"][data-name="Container CPU"]')?.getAttribute('data-y-axis-id')).toBe('metric')

    // Highlighting Active VUsers in Measurements must bind the bold emphasis line to the 'vusers' axis, not 'metric'.
    const highlightVusers = Array.from(impactCard.querySelectorAll<HTMLButtonElement>('button.chart-metric-name'))
      .find(button => button.textContent?.includes('Active VUsers'))!
    await act(async () => {
      highlightVusers.click()
    })
    const vuserKeyLines = Array.from(impactCard.querySelectorAll('path[data-testid="mock-line"][data-key="vusers"]'))
    expect(vuserKeyLines).toHaveLength(2)
    expect(vuserKeyLines.every(line => line.getAttribute('data-y-axis-id') === 'vusers')).toBe(true)

    const networkCard = container.querySelector<HTMLElement>('[data-chart-id="network_latency"]')!
    await act(async () => {
      networkCard.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }))
    })
    await act(async () => {
      menuButton('Overlay VUsers')!.click()
    })
    const networkVuserLines = Array.from(networkCard.querySelectorAll('path[data-testid="mock-line"][data-name="Active VUsers"]'))
    expect(networkVuserLines).toHaveLength(1)
    expect(networkVuserLines[0]?.getAttribute('data-y-axis-id')).toBe('vusers')
    expect(networkCard.querySelector('path[data-testid="mock-line"][data-key="latency_api_443__smoothed"]')?.getAttribute('data-y-axis-id')).toBe('metric')

    // Switch to Under Load graphs and verify Overlay ART renders alongside defaultMetricKeys ('average').
    await renderGraphSourceState({
      activeGraphGroupTab: 'under_load',
      filteredData: [
        { time: '10:00:00', timestampMs: 0, vusers: 10, tps: 20, avgMs: 95, errorPct: 0, p50: 70, p90: 90, p95: 110, p99: 140 },
        { time: '10:00:01', timestampMs: 1_000, vusers: 50, tps: 80, avgMs: 140, errorPct: 0.2, p50: 95, p90: 130, p95: 165, p99: 210 },
      ],
    })
    const p95UnderLoad = container.querySelector<HTMLElement>('[data-chart-id="load_impact_p95"]')!
    expect(p95UnderLoad.querySelector('path[data-testid="mock-line"][data-name="Average"]')).not.toBeNull()
    await act(async () => {
      p95UnderLoad.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }))
    })
    await act(async () => {
      menuButton('Overlay ART')!.click()
    })
    expect(p95UnderLoad.querySelector('path[data-testid="mock-line"][data-name="Average"]')?.getAttribute('data-y-axis-id')).toBe('metric')
    expect(p95UnderLoad.querySelector('path[data-testid="mock-line"][data-name="ART"]')?.getAttribute('data-y-axis-id')).toBe('rateOverlay')
  })

  function menuActionTexts() {
    return Array.from(container.querySelectorAll('.chart-context-menu button')).map(button => button.textContent)
  }

  function menuButton(label: string) {
    return Array.from(container.querySelectorAll<HTMLButtonElement>('.chart-context-menu button')).find(button => button.textContent === label)
  }

  function buttonByText(label: string) {
    return Array.from(container.querySelectorAll('button')).find(button => button.textContent === label)
  }

  function chartTitles() {
    return Array.from(container.querySelectorAll('.chart-card .chart-title')).map(title => title.textContent)
  }

  function axisLabels(chart: Element | undefined) {
    return Array.from(chart?.querySelectorAll('[data-testid="mock-y-axis"]') ?? [])
      .map(axis => axis.getAttribute('data-label'))
      .filter(Boolean)
  }

  function axisAriaLabels(chart: Element | undefined) {
    return Array.from(chart?.querySelectorAll('[data-testid="mock-y-axis"]') ?? [])
      .map(axis => axis.getAttribute('data-axis-aria-label'))
      .filter(Boolean)
  }

  async function flushAnimationFrame() {
    await new Promise<void>(resolve => window.requestAnimationFrame(() => resolve()))
  }

  function primaryAxisDomain(chart: Element | undefined) {
    return Array.from(chart?.querySelectorAll('[data-testid="mock-y-axis"]') ?? [])
      .find(axis => axis.getAttribute('data-orientation') !== 'right')
      ?.getAttribute('data-domain')
  }

  function createDragDataTransfer() {
    const data = new Map<string, string>()
    return {
      dropEffect: 'move',
      effectAllowed: 'move',
      getData: vi.fn((type: string) => data.get(type) ?? ''),
      setData: vi.fn((type: string, value: string) => data.set(type, value)),
    } as unknown as DataTransfer
  }

  function dispatchDragEvent(element: HTMLElement, type: string, dataTransfer: DataTransfer, coordinates: { clientX?: number; clientY?: number } = {}) {
    const event = new Event(type, { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(event, 'dataTransfer', { value: dataTransfer })
    Object.defineProperty(event, 'clientX', { value: coordinates.clientX ?? 0 })
    Object.defineProperty(event, 'clientY', { value: coordinates.clientY ?? 0 })
    element.dispatchEvent(event)
  }

  async function renderGraphSourceState(overrides: Partial<ComponentProps<typeof TestExecutionCharts>>) {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130 },
            { time: '10:00:01', vusers: 4, tps: 2, avgMs: 110, errorPct: 0, p50: 85, p90: 105, p99: 135 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={[]}
          showLoadImpact={false}
          surface="command-center"
          enableGraphGroupTabs
          {...overrides}
        />,
      )
    })
  }

  async function renderCharts(expandedChart: string | null = null, showLoadImpact = true, commandCenter = false, runId?: string, metricSlaLines?: MetricSlaChartLine[]) {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          runId={runId}
          filteredData={[
            {
              time: '10:00:00',
              vusers: 2,
              tps: 1,
              avgMs: 100,
              errorPct: 0,
              p50: 80,
              p90: 100,
              p99: 130,
              latency_edge: 20,
              latency_dns_edge: 2,
              latency_connect_edge: 8,
              latency_tls_edge: 3,
              latency_ttfb_edge: 18,
              latency_jitter_edge: 1,
              latency_success_rate_edge: 100,
              containerCPUUsagePct: 70,
              containerCPUThrottledSecondsRate: 0.1,
              containerMemoryUsagePct: 62,
              gcPauseMs: 8,
              netDropsPerSec: 0,
              netErrorsPerSec: 0,
              tcpRetransmitsPerSec: 0,
              diskIOTimePct: 18,
            },
            {
              time: '10:00:01',
              vusers: 4,
              tps: 2,
              avgMs: 110,
              errorPct: 0,
              p50: 85,
              p90: 105,
              p99: 135,
              latency_edge: 27.4,
              latency_dns_edge: 3,
              latency_connect_edge: 9,
              latency_tls_edge: 4,
              latency_ttfb_edge: 24,
              latency_jitter_edge: 2.2,
              latency_success_rate_edge: 91.7,
              containerCPUUsagePct: 96,
              containerCPUThrottledSecondsRate: 0.4,
              containerMemoryUsagePct: 91,
              gcPauseMs: 140,
              netDropsPerSec: 2,
              netErrorsPerSec: 1,
              tcpRetransmitsPerSec: 3,
              diskIOTimePct: 72,
            },
          ]}
          expandedChart={expandedChart}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="3m"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={showLoadImpact}
          surface={commandCenter ? 'command-center' : 'execution'}
          metricSlaLines={metricSlaLines}
          latestLatency={{
            targets: [{
              name: 'edge',
              endpoint: 'edge',
              latency_ms: 21.4,
              probe_total_ms: 27.4,
              dns_ms: 3,
              connect_ms: 9,
              tls_ms: 4,
              ttfb_ms: 24,
              http_status: 204,
              probe_method: 'HEAD',
              ip: '192.0.2.10',
              hops: 3,
              last_success: true,
              jitter_ms: 2.2,
              success_rate_pct: 91.7,
              sample_count: 12,
              route_status: 'ok',
              timestamp: '2026-05-12T20:05:05Z',
            }],
          }}
          latestMetrics={{
            timestamp: '2026-05-12T20:05:05Z',
            active_vusers: 20,
            tps: 4,
            avg_response_ms: 110,
            error_pct: 1,
            total_transactions: 4,
            total_errors: 1,
            p50_ms: 85,
            p90_ms: 105,
            p95_ms: 1300,
            p99_ms: 1500,
            resources: {
              cpu_process_pct: 96,
              cpu_free_pct: 4,
              mem_process_mb: 512,
              mem_free_mb: 1024,
              net_sent_kbps: 20,
              net_recv_kbps: 18,
              disk_read_kbps: 2,
              disk_write_kbps: 3,
              container_cpu_usage_pct: 96,
              container_cpu_throttled_seconds_rate: 0.4,
              container_memory_usage_pct: 91,
              gc_pause_ms: 140,
              net_drop_in_per_sec: 2,
              net_error_in_per_sec: 1,
              tcp_retransmits_per_sec: 3,
              disk_io_time_pct: 72,
            },
            generator_resources: {
              'gen-a': {
                generator_id: 'gen-a',
                target: '10.0.0.1',
                region: 'east',
                active_vusers: 16,
                tps: 3.5,
                p95_ms: 1300,
                p99_ms: 1500,
                error_pct: 1,
                resources: {
                  cpu_process_pct: 97,
                  cpu_free_pct: 3,
                  mem_process_mb: 512,
                  mem_free_mb: 1024,
                  net_sent_kbps: 20,
                  net_recv_kbps: 18,
                  disk_read_kbps: 2,
                  disk_write_kbps: 3,
                  container_cpu_usage_pct: 97,
                  container_cpu_throttled_seconds_rate: 0.4,
                  container_memory_usage_pct: 91,
                  gc_pause_ms: 140,
                  net_drop_in_per_sec: 2,
                  tcp_retransmits_per_sec: 3,
                  disk_io_time_pct: 72,
                },
                timestamp: '2026-05-12T20:05:05Z',
              },
              'gen-b': {
                generator_id: 'gen-b',
                target: '10.0.0.2',
                region: 'west',
                active_vusers: 4,
                tps: 0.5,
                p95_ms: 90,
                p99_ms: 120,
                error_pct: 0,
                resources: {
                  cpu_process_pct: 15,
                  cpu_free_pct: 70,
                  mem_process_mb: 128,
                  mem_free_mb: 2048,
                  net_sent_kbps: 5,
                  net_recv_kbps: 4,
                  disk_read_kbps: 0,
                  disk_write_kbps: 0,
                },
                timestamp: '2026-05-12T20:05:05Z',
              },
            },
          }}
        />,
      )
    })
  }
})

describe('TestExecutionCharts live exemplars and waterfall', () => {
  let container: HTMLDivElement
  let root: Root
  const T0 = Date.parse('2026-05-12T20:05:00Z')
  const retention = {
    firstWindowMs: T0,
    stable: { phase: 'waiting' as const, steadyWindows: 0, windows: 0, sums: {} },
    exemplars: [{ tsMs: T0, timestamp: '2026-05-12T20:05:00Z', transactions: [{ name: 'Checkout', exemplars: [{ trace_id: '0af7651916cd43dd8448eb211c80319c', duration_ms: 812, success: true, reason: 'slowest_success', timestamp: '2026-05-12T20:05:00Z' }] }] }],
  }

  // The live waterfall and the exemplar drawer are lazy chunks (kept off the
  // route's static bundle): load them once so each render resolves in its act().
  beforeAll(async () => {
    await Promise.all([import('./LiveWaterfallPanel'), import('./LiveExemplarDrawer')])
  })

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  // The real zoom reducer behind the chart's callbacks, so a test can see what a click leaves zoomed.
  let zoom: ExecutionChartZoomState
  const zoomHandlers = () => ({
    onChartMouseDown: vi.fn((anchor?: ExecutionChartZoomAnchor) => { zoom = executionChartZoomReducer(zoom, { type: 'beginSelection', anchor }) }),
    onChartMouseMove: vi.fn((anchor?: ExecutionChartZoomAnchor) => { zoom = executionChartZoomReducer(zoom, { type: 'updateSelection', anchor }) }),
    onZoom: vi.fn(() => { zoom = executionChartZoomReducer(zoom, { type: 'applySelection' }) }),
  })

  async function render(overrides: Partial<ComponentProps<typeof TestExecutionCharts>> = {}) {
    zoom = initialExecutionChartZoomState
    await act(async () => {
      root.render(
        <TestExecutionCharts
          runId="run-live"
          filteredData={[
            { time: '20:05:00', timestampMs: T0, vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130 },
            { time: '20:05:01', timestampMs: T0 + 1000, vusers: 2, tps: 1, avgMs: 110, errorPct: 0, p50: 85, p90: 105, p99: 135 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          {...zoomHandlers()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          showLoadImpact={false}
          enableGraphGroupTabs
          liveRetention={retention}
          latestMetrics={{
            timestamp: '2026-05-12T20:05:01Z', active_vusers: 2, tps: 1, avg_response_ms: 110, error_pct: 0, total_transactions: 1, total_errors: 0,
            p50_ms: 85, p90_ms: 105, p95_ms: 120, p99_ms: 135,
            transactions: { Checkout: { name: 'Checkout', count: 1, errors: 0, avg_ms: 110, p50_ms: 85, p90_ms: 105, p99_ms: 135, avg_server_ms: 90, avg_no_response_ms: 0 } },
          }}
          {...overrides}
        />,
      )
    })
  }

  const latencyChart = () => container.querySelector<SVGElement>('[data-chart-id="latency"] [data-testid="mock-chart"]')!
  const press = async (downX: number, upX: number) => {
    await act(async () => {
      latencyChart().dispatchEvent(new MouseEvent('mousedown', { bubbles: true, clientX: downX, clientY: 50 }))
      latencyChart().dispatchEvent(new MouseEvent('mouseup', { bubbles: true, clientX: upX, clientY: 50 }))
    })
  }

  // Recharts sets the point under the pointer on a throttled mousemove: a
  // press in the same frame as the move has none, and the release supplies it.
  it('opens exemplars when only the release knows the point under the pointer', async () => {
    const mockState = globalThis as { __mockChartDownState?: unknown; __mockChartUpState?: unknown }
    mockState.__mockChartDownState = { isTooltipActive: false }
    mockState.__mockChartUpState = { activeLabel: '20:05:00', activeTooltipIndex: 0 }
    try {
      await render()
      await press(100, 101)
      expect(document.querySelector('.live-exemplar-drawer')?.textContent).toContain('0af7651916cd43dd8448eb211c80319c')
    } finally {
      delete mockState.__mockChartDownState
      delete mockState.__mockChartUpState
    }
  })

  it('opens the window\'s exemplars on a click but not on a zoom drag', async () => {
    await render()
    await press(100, 140)
    expect(document.querySelector('.live-exemplar-drawer')).toBeNull()
    await press(100, 102)
    const drawer = document.querySelector('.live-exemplar-drawer')
    expect(drawer?.textContent).toContain('0af7651916cd43dd8448eb211c80319c')
    expect(drawer?.textContent).toContain('Slowest success')
  })

  it('opens the slowest traced window of a time-bucketed point, not only the bucket\'s first window', async () => {
    // A 10 s granularity: both windows average into the point stamped T0.
    window.localStorage.setItem('apexload.execution.chartGranularity', '10')
    const at = (ts: number, traceId: string, ms: number) => ({
      tsMs: ts, timestamp: new Date(ts).toISOString(),
      transactions: [{ name: 'Checkout', exemplars: [{ trace_id: traceId, duration_ms: ms, success: true, reason: 'slowest_success', timestamp: new Date(ts).toISOString() }] }],
    })
    await render({
      filteredData: [
        { time: '20:05:00', timestampMs: T0, vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130 },
        { time: '20:05:07', timestampMs: T0 + 7000, vusers: 2, tps: 1, avgMs: 900, errorPct: 0, p50: 85, p90: 900, p99: 1300 },
      ],
      liveRetention: { ...retention, exemplars: [at(T0, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 90), at(T0 + 7000, 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 1400)] },
    })
    await press(100, 102)
    const text = document.querySelector('.live-exemplar-drawer')?.textContent ?? ''
    expect(text).toContain('bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb')
    expect(text).not.toContain('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa')
    expect(text).toContain('The clicked point averages every window from')
  })

  it('does not zoom when a click wobbles across a data point', async () => {
    await render()
    await act(async () => {
      latencyChart().dispatchEvent(new MouseEvent('mousedown', { bubbles: true, clientX: 100, clientY: 50 }))
      // 2 px of movement that crosses into the next point, applied on its frame.
      latencyChart().dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: 102, clientY: 50 }))
      await new Promise<void>(resolve => window.requestAnimationFrame(() => resolve()))
    })
    expect(zoom.refAreaRight?.timestampMs).toBe(T0 + 1000)
    await act(async () => {
      latencyChart().dispatchEvent(new MouseEvent('mouseup', { bubbles: true, clientX: 102, clientY: 50 }))
    })
    expect(document.querySelector('.live-exemplar-drawer')).not.toBeNull()
    expect(zoom.zoomRange).toBeNull()
    expect(zoom.refAreaLeft).toBeNull()
    // A real drag still zooms.
    await act(async () => document.querySelector<HTMLButtonElement>('.live-exemplar-drawer button[aria-label="Close"]')!.click())
    await act(async () => {
      latencyChart().dispatchEvent(new MouseEvent('mousedown', { bubbles: true, clientX: 100, clientY: 50 }))
      latencyChart().dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: 160, clientY: 50 }))
      latencyChart().dispatchEvent(new MouseEvent('mouseup', { bubbles: true, clientX: 160, clientY: 50 }))
    })
    expect(document.querySelector('.live-exemplar-drawer')).toBeNull()
    expect(zoom.zoomRange).toEqual({ startTimestampMs: T0, endTimestampMs: T0 + 1000 })
  })

  it('offers no exemplar click or menu item on a run this page never received live windows for', async () => {
    // A run that ended before the page loaded: the stream never ran.
    await render({ liveRetention: { exemplars: [], stable: retention.stable } })
    await press(100, 101)
    expect(document.querySelector('.live-exemplar-drawer')).toBeNull()
    const actions = container.querySelector<HTMLButtonElement>('button[aria-label="Response Time (ms) actions"]')!
    await act(async () => actions.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(Array.from(container.querySelectorAll('.chart-context-menu [role="menuitem"]')).map(b => b.textContent)).not.toContain('Show Trace Exemplars')
  })

  it('keeps plain clicks inert on a live run with no exemplars, but explains it from the menu', async () => {
    await render({ liveRetention: { ...retention, exemplars: [] } })
    await press(100, 101)
    expect(document.querySelector('.live-exemplar-drawer')).toBeNull()
    const actions = container.querySelector<HTMLButtonElement>('button[aria-label="Response Time (ms) actions"]')!
    await act(async () => actions.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    const item = Array.from(container.querySelectorAll<HTMLButtonElement>('.chart-context-menu [role="menuitem"]')).find(b => b.textContent === 'Show Trace Exemplars')!
    await act(async () => item.click())
    expect(document.querySelector('.live-exemplar-drawer')?.textContent).toContain('No trace exemplars received yet')
  })

  it('shows every transaction’s exemplars when the Total line is visible', async () => {
    const twoTx = {
      ...retention,
      exemplars: [{ tsMs: T0, timestamp: '2026-05-12T20:05:00Z', transactions: [
        { name: 'Checkout', exemplars: [{ trace_id: '0af7651916cd43dd8448eb211c80319c', duration_ms: 812, success: true, reason: 'slowest_success', timestamp: '2026-05-12T20:05:00Z' }] },
        { name: 'Login', exemplars: [{ trace_id: '4bf92f3577b34da6a3ce929d0e0e4736', duration_ms: 20, success: true, reason: 'sample', timestamp: '2026-05-12T20:05:00Z' }] },
      ] }],
    }
    const data: MetricsHistoryPoint[] = [
      { time: '20:05:00', timestampMs: T0, vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 80, p90: 100, p99: 130, [transactionChartSeriesKey('Login', 'avgMs')]: 20, [transactionChartSeriesKey('Checkout', 'avgMs')]: 800 } as MetricsHistoryPoint,
      { time: '20:05:01', timestampMs: T0 + 1000, vusers: 2, tps: 1, avgMs: 110, errorPct: 0, p50: 85, p90: 105, p99: 135, [transactionChartSeriesKey('Login', 'avgMs')]: 21, [transactionChartSeriesKey('Checkout', 'avgMs')]: 810 } as MetricsHistoryPoint,
    ]
    // Total plus only Login visible.
    window.localStorage.setItem('apexload.execution.chartMetricFilters', JSON.stringify({ latency: ['avgMs', transactionChartSeriesKey('Login', 'avgMs')] }))
    await render({ liveRetention: twoTx, filteredData: data })
    await press(100, 101)
    const text = document.querySelector('.live-exemplar-drawer')?.textContent ?? ''
    expect(text).toContain('Login')
    expect(text).toContain('Checkout')
  })

  it('offers the exemplars from the graph actions menu for keyboard users and returns focus to Actions', async () => {
    await render()
    const actions = container.querySelector<HTMLButtonElement>('button[aria-label="Response Time (ms) actions"]')!
    await act(async () => actions.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    const item = Array.from(container.querySelectorAll<HTMLButtonElement>('.chart-context-menu [role="menuitem"]')).find(b => b.textContent === 'Show Trace Exemplars')
    expect(item).toBeDefined()
    await act(async () => item!.click())
    expect(document.querySelector('.live-exemplar-drawer')?.textContent).toContain('Checkout')
    await act(async () => document.querySelector<HTMLButtonElement>('.live-exemplar-drawer button[aria-label="Close"]')!.click())
    expect(document.querySelector('.live-exemplar-drawer')).toBeNull()
    expect(document.activeElement).toBe(container.querySelector('[data-chart-id="latency"] .chart-actions-button'))
  })

  it('opens the menu\'s exemplars at the right-clicked time only; the Actions button, a left card and a new run use the newest window', async () => {
    const win = (ts: number, traceId: string) => ({
      tsMs: ts, timestamp: new Date(ts).toISOString(),
      transactions: [{ name: 'Checkout', exemplars: [{ trace_id: traceId, duration_ms: 812, success: true, reason: 'slowest_success', timestamp: new Date(ts).toISOString() }] }],
    })
    const OLD = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
    const NEW = 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb'
    const ring = { ...retention, exemplars: [win(T0 + 1000, OLD), win(T0 + 60_000, NEW)] }
    const card = () => container.querySelector<HTMLElement>('[data-chart-id="latency"]')!
    const hover = async () => act(async () => { latencyChart().dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: 120, clientY: 50 })) })
    const leave = async () => act(async () => { card().dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: document.body })) })
    const showFromMenu = async () => {
      const item = Array.from(container.querySelectorAll<HTMLButtonElement>('.chart-context-menu [role="menuitem"]')).find(b => b.textContent === 'Show Trace Exemplars')!
      await act(async () => item.click())
      const text = document.querySelector('.live-exemplar-drawer')?.textContent ?? ''
      await act(async () => document.querySelector<HTMLButtonElement>('.live-exemplar-drawer button[aria-label="Close"]')!.click())
      return text
    }
    const rightClick = async () => act(async () => { latencyChart().dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 120, clientY: 50 })) })
    const fromActions = async () => act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Response Time (ms) actions"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true })))

    await render({ liveRetention: ring })
    // A right-click while hovering names that time.
    await hover()
    await rightClick()
    let text = await showFromMenu()
    expect(text).toContain(OLD)
    expect(text).not.toContain(NEW)
    // The Actions button never uses a hover time, even while one is held.
    await hover()
    await fromActions()
    text = await showFromMenu()
    expect(text).toContain(NEW)
    // Leaving the card forgets the hover time.
    await hover()
    await leave()
    await rightClick()
    text = await showFromMenu()
    expect(text).toContain(NEW)
    // A new run forgets the previous run's hover time.
    await hover()
    await render({ liveRetention: ring, runId: 'run-other' })
    await rightClick()
    text = await showFromMenu()
    expect(text).toContain(NEW)
  })

  it('renders the live waterfall card in the infrastructure group', async () => {
    await render()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(b => b.textContent?.includes('Infrastructure'))?.click()
    })
    const card = container.querySelector('[data-chart-id="tx_live_waterfall"]')
    expect(card?.textContent).toContain('Live waterfall')
    expect(card?.querySelector('[data-node-id="tx:Checkout"]')).not.toBeNull()
    // Full width from its own rule, not the heatmap's span classes (scoped to the heatmap card).
    expect(card?.className).toContain('live-waterfall-card')
    expect(card?.className).not.toContain('load-impact-graph-card-span')
    // The full-width rule itself is checked in liveWaterfallModel.test.ts (node environment).
  })

  it('offers no shared Reset Zoom or Expand Graph for the live waterfall, which has its own zoom and full width', async () => {
    await render()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(b => b.textContent?.includes('Infrastructure'))?.click()
    })
    const actions = container.querySelector<HTMLButtonElement>('[data-chart-id="tx_live_waterfall"] .chart-actions-button')!
    await act(async () => actions.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    const items = Array.from(container.querySelectorAll<HTMLButtonElement>('.chart-context-menu [role="menuitem"]')).map(b => b.textContent)
    expect(items).not.toContain('Reset Zoom')
    expect(items).not.toContain('Expand Graph')
    expect(items).toContain('Hide Graph')
    // Focus still lands on the first item.
    expect(document.activeElement?.textContent).toBe(items[0])
  })
})

describe('TestExecutionCharts right-rail details readout', () => {
  let container: HTMLDivElement
  let root: Root
  let detailsHost: HTMLDivElement
  let controlsHost: HTMLDivElement

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    detailsHost = document.createElement('div')
    controlsHost = document.createElement('div')
    document.body.appendChild(container)
    document.body.appendChild(detailsHost)
    document.body.appendChild(controlsHost)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    detailsHost.remove()
    controlsHost.remove()
    vi.clearAllMocks()
  })

  it('portals cursor details into externalDetailsTarget, respects Seconds and Relative Time, and supports held cursors', async () => {
    const onClearHeldCursor = vi.fn()
    const baseProps = {
      filteredData: [
        { time: '10:00:00', relativeMs: 0, timestampMs: 1_000, vusers: 10, tps: 20, avgMs: 250, errorPct: 1.5, p50: 150, p90: 400, p99: 1200 },
        { time: '10:00:05', relativeMs: 5_000, timestampMs: 6_000, vusers: 25, tps: 45, avgMs: 2500, errorPct: 2.0, p50: 1800, p90: 3200, p99: 4500 },
      ],
      expandedChart: null,
      onExpandedChartChange: vi.fn(),
      onChartMouseDown: vi.fn(),
      onChartMouseMove: vi.fn(),
      onZoom: vi.fn(),
      onResetZoom: vi.fn(),
      showRefArea: false,
      refAreaLeft: '',
      refAreaEnd: '',
      timeRange: 'all' as const,
      onTimeRangeChange: vi.fn(),
      isMultiGroup: false,
      groupNames: [],
      groupColors: ['#00a3ff'],
      suppressCursorOverlay: true,
      surface: 'command-center' as const,
      externalDetailsTarget: detailsHost,
      externalControlsTarget: controlsHost,
      activeCursor: { label: '10:00:05', timestampMs: 6_000, vusers: 25, chartId: 'latency' },
      isCursorHeld: true,
      onClearHeldCursor,
    }

    await act(async () => {
      root.render(<TestExecutionCharts {...baseProps} />)
    })

    const panel = detailsHost.querySelector('[aria-label="Graph cursor details"]')
    expect(panel).not.toBeNull()
    expect(panel?.textContent).toContain('Held cursor')
    expect(panel?.textContent).toContain('10:00:05')
    expect(panel?.textContent).toContain('Response Time (ms)')
    expect(panel?.textContent).toContain('2,500 ms')

    const followLive = Array.from(detailsHost.querySelectorAll('button')).find(b => b.textContent?.includes('Follow live'))
    expect(followLive).toBeDefined()
    await act(async () => {
      followLive!.click()
    })
    expect(onClearHeldCursor).toHaveBeenCalledTimes(1)

    // Portaled controls display Seconds, Relative time, and cursor label helper note.
    const secondsBtn = Array.from(controlsHost.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Seconds')!
    const relativeBtn = Array.from(controlsHost.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Relative time')!
    expect(secondsBtn).toBeDefined()
    expect(relativeBtn).toBeDefined()
    await act(async () => {
      secondsBtn.click()
      relativeBtn.click()
    })

    expect(detailsHost.textContent).toContain('5s')
    expect(detailsHost.textContent).toContain('2.5 s')
    expect(controlsHost.textContent).toContain('Shown on graphs when Details is not open.')
  })

  it('shows vusers and Under Load metrics in externalDetailsTarget when viewing Under Load graphs', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', timestampMs: 1_000, vusers: 10, tps: 20, avgMs: 100, errorPct: 0, p50: 80, p90: 110, p99: 140 },
            { time: '10:00:05', timestampMs: 6_000, vusers: 30, tps: 60, avgMs: 190, errorPct: 1, p50: 140, p90: 210, p99: 290 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          enableGraphGroupTabs
          activeGraphGroupTab="under_load"
          suppressCursorOverlay
          externalDetailsTarget={detailsHost}
          activeCursor={{ label: '30 VUsers', vusers: 30 }}
        />,
      )
    })

    expect(detailsHost.textContent).toContain('Cursor')
    expect(detailsHost.textContent).toContain('30 VUsers')
    expect(detailsHost.textContent).toContain('ART Under Load')
    expect(detailsHost.textContent).toContain('190 ms')
  })

  it('formats Under Load Live latest with VUsers in Relative Time and preserves portals on empty/1-sample states', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', relativeMs: 0, timestampMs: 1_000, vusers: 10, tps: 20, avgMs: 100, errorPct: 0, p50: 80, p90: 110, p99: 140 },
            { time: '10:00:05', relativeMs: 5_000, timestampMs: 6_000, vusers: 30, tps: 60, avgMs: 190, errorPct: 1, p50: 140, p90: 210, p99: 290 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          surface="command-center"
          enableGraphGroupTabs
          activeGraphGroupTab="under_load"
          suppressCursorOverlay
          externalDetailsTarget={detailsHost}
          externalControlsTarget={controlsHost}
        />,
      )
    })

    const relativeBtn = Array.from(controlsHost.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Relative time')!
    await act(async () => {
      relativeBtn.click()
    })

    const loadHeader = detailsHost.querySelector('.command-cursor-details-time')?.textContent
    expect(loadHeader).toBe('Load: 30 VUsers')

    // Re-render with empty filteredData (including when Prometheus is enabled):
    // non-Prometheus tabs keep awaitingMetrics empty state + portals mounted.
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          prometheusAvailable
          prometheusGraphs={[
            {
              id: 'prom_cpu',
              title: 'Host CPU',
              unit: '%',
              series: [{ key: 'prom_cpu_total', label: 'cpu', values: [{ timestamp: '2026-11-28T10:00:00Z', timestamp_ms: 1795860000000, value: 42 }] }],
            },
          ]}
          surface="command-center"
          enableGraphGroupTabs
          activeGraphGroupTab="test_results"
          suppressCursorOverlay
          externalDetailsTarget={detailsHost}
          externalControlsTarget={controlsHost}
        />,
      )
    })

    expect(container.textContent).toContain('Awaiting metrics')
    expect(container.querySelector('[role="tablist"][aria-label="Graph groups"]')).not.toBeNull()
    expect(controlsHost.textContent).toContain('Display Window')
    expect(detailsHost.textContent).toContain('Awaiting metrics for the selected groups or time window.')
  })

  it('keeps only one .is-hovered card when hovering another card header while a cursor is held', async () => {
    await act(async () => {
      root.render(
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', timestampMs: 1_000, vusers: 10, tps: 20, avgMs: 100, errorPct: 0, p50: 80, p90: 110, p99: 140 },
            { time: '10:00:05', timestampMs: 6_000, vusers: 30, tps: 60, avgMs: 190, errorPct: 1, p50: 140, p90: 210, p99: 290 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          surface="command-center"
          suppressCursorOverlay
          externalDetailsTarget={detailsHost}
          activeCursor={{ label: '10:00:05', timestampMs: 6_000, chartId: 'latency' }}
          isCursorHeld
        />,
      )
    })

    expect(detailsHost.querySelectorAll('.command-cursor-details-card.is-hovered')).toHaveLength(1)
    const tpsCard = container.querySelector<HTMLElement>('[data-chart-id="tps"]')!
    await act(async () => {
      tpsCard.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    expect(detailsHost.querySelectorAll('.command-cursor-details-card.is-hovered')).toHaveLength(1)
    expect(detailsHost.querySelector('.command-cursor-details-card.is-hovered')?.textContent).toContain('Transactions Per Second')
  })

  it('transitions Live latest -> Cursor on mousemove -> Held cursor on mouseout -> Live latest on Follow live', async () => {
    function StatefulDetailsHarness() {
      const [active, setActive] = useState<{ label?: string | number; timestampMs?: number; vusers?: number; chartId?: string } | null>(null)
      const [held, setHeld] = useState<{ label?: string | number; timestampMs?: number; vusers?: number; chartId?: string } | null>(null)
      return (
        <TestExecutionCharts
          filteredData={[
            { time: '10:00:00', timestampMs: 1_000, vusers: 10, tps: 20, avgMs: 100, errorPct: 0, p50: 80, p90: 110, p99: 140 },
            { time: '10:00:05', timestampMs: 6_000, vusers: 30, tps: 60, avgMs: 190, errorPct: 1, p50: 140, p90: 210, p99: 290 },
          ]}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          surface="command-center"
          suppressCursorOverlay
          externalDetailsTarget={detailsHost}
          activeCursor={active ?? held}
          onActiveCursorChange={next => {
            setActive(next)
            if (next !== null) setHeld(next)
          }}
          isCursorHeld={active === null && held !== null}
          onClearHeldCursor={() => {
            setActive(null)
            setHeld(null)
          }}
        />
      )
    }

    await act(async () => {
      root.render(<StatefulDetailsHarness />)
    })
    expect(detailsHost.textContent).toContain('Live latest')

    const latencyCard = container.querySelector<HTMLElement>('[data-chart-id="latency"]')!
    const mockChart = latencyCard.querySelector<SVGElement>('[data-testid="mock-chart"]')!
    expect(mockChart).not.toBeNull()

    await act(async () => {
      mockChart.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    expect(detailsHost.textContent).toContain('Cursor')
    expect(detailsHost.textContent).toContain('190 ms')

    await act(async () => {
      latencyCard.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: document.body }))
    })
    expect(detailsHost.textContent).toContain('Held cursor')

    const followLive = Array.from(detailsHost.querySelectorAll('button')).find(b => b.textContent?.includes('Follow live'))!
    await act(async () => {
      followLive.click()
    })
    expect(detailsHost.textContent).toContain('Live latest')

    // Re-hover latency and unmount it directly via Hide Graph without mouseout:
    // cursor transitions cleanly off the active hovered state without leaving stale hover focus.
    await act(async () => {
      mockChart.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    expect(detailsHost.textContent).toContain('Cursor')
    const actionsBtn = latencyCard.querySelector<HTMLButtonElement>('button[aria-label="Response Time (ms) actions"]')!
    await act(async () => {
      actionsBtn.click()
    })
    const hideItem = Array.from(container.querySelectorAll<HTMLButtonElement>('.chart-context-menu [role="menuitem"]'))
      .find(btn => btn.textContent === 'Hide Graph')!
    await act(async () => {
      hideItem.click()
    })
    expect(container.querySelector('[data-chart-id="latency"]')).toBeNull()
    expect(detailsHost.textContent).toContain('Live latest')
  })

  it('clears stale hover state on awaitingMetrics unmounts and runId switches, and formats Under Load values in Seconds', async () => {
    const sampleData: MetricsHistoryPoint[] = [
      { time: '10:00:00', timestampMs: 1_000, vusers: 10, tps: 20, avgMs: 250, errorPct: 0, p50: 150, p90: 300, p99: 400 },
      { time: '10:00:05', timestampMs: 6_000, vusers: 30, tps: 60, avgMs: 1500, errorPct: 1, p50: 900, p90: 1800, p99: 2400 },
    ]
    const onActiveCursorChange = vi.fn()
    const onClearHeldCursor = vi.fn()

    const ControlledHarness = ({ runId, filteredData, suppressCursorOverlay }: { runId: string; filteredData: MetricsHistoryPoint[]; suppressCursorOverlay: boolean }) => {
      const [active, setActive] = useState<GraphCursorState | null>(null)
      const [held, setHeld] = useState<GraphCursorState | null>(null)
      return (
        <TestExecutionCharts
          runId={runId}
          filteredData={filteredData}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          surface="command-center"
          enableGraphGroupTabs
          activeGraphGroupTab="under_load"
          suppressCursorOverlay={suppressCursorOverlay}
          activeCursor={active ?? held}
          isCursorHeld={active === null && held !== null}
          onActiveCursorChange={(cursor) => {
            onActiveCursorChange(cursor)
            setActive(cursor)
            if (cursor !== null) setHeld(cursor)
          }}
          onClearHeldCursor={() => {
            onClearHeldCursor()
            setActive(null)
            setHeld(null)
          }}
          externalDetailsTarget={detailsHost}
          externalControlsTarget={controlsHost}
        />
      )
    }

    await act(async () => {
      root.render(<ControlledHarness runId="run-a" filteredData={sampleData} suppressCursorOverlay={false} />)
    })

    // Under Load ms metrics in both Details and hover tooltips obey Options -> Time Units -> Seconds.
    const secondsBtn = Array.from(controlsHost.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Seconds')!
    await act(async () => {
      secondsBtn.click()
    })
    expect(detailsHost.textContent).toContain('ART Under Load')
    expect(detailsHost.textContent).toContain('1.5 s')
    const underLoadTooltip = container.querySelector<SVGElement>('[data-chart-id="load_impact_avgMs"] [data-testid="mock-tooltip"]')!
    expect(underLoadTooltip.getAttribute('data-formatted-ms-value')).toBe('1.5 s')

    // Re-render with suppressCursorOverlay=true for Details rail interaction, hover -> Cursor active.
    await act(async () => {
      root.render(<ControlledHarness runId="run-a" filteredData={sampleData} suppressCursorOverlay />)
    })
    const underLoadPlot = container.querySelector<SVGElement>('[data-chart-id="load_impact_avgMs"] [data-testid="mock-chart"]')!
    await act(async () => {
      underLoadPlot.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    expect(onActiveCursorChange).toHaveBeenLastCalledWith(expect.objectContaining({ chartId: 'load_impact_avgMs' }))
    expect(detailsHost.textContent).toContain('Cursor')
    expect(detailsHost.querySelector('.command-cursor-details-card.is-hovered')).not.toBeNull()

    // Transition to awaitingMetrics -> active & held cursors reset to Live latest rather than resurrecting Held cursor on recovery.
    await act(async () => {
      root.render(<ControlledHarness runId="run-a" filteredData={[]} suppressCursorOverlay />)
    })
    expect(container.textContent).toContain('Awaiting metrics')
    expect(onActiveCursorChange).toHaveBeenLastCalledWith(null)
    expect(onClearHeldCursor).toHaveBeenCalled()
    expect(detailsHost.textContent).toContain('Live latest')

    await act(async () => {
      root.render(<ControlledHarness runId="run-a" filteredData={sampleData} suppressCursorOverlay />)
    })
    expect(detailsHost.textContent).toContain('Live latest')
    expect(detailsHost.textContent).not.toContain('Held cursor')
    expect(detailsHost.querySelector('.command-cursor-details-card.is-hovered')).toBeNull()

    // Re-hover and switch runId -> active & held cursors reset cleanly.
    const nextPlot = container.querySelector<SVGElement>('[data-chart-id="load_impact_avgMs"] [data-testid="mock-chart"]')!
    await act(async () => {
      nextPlot.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    expect(detailsHost.textContent).toContain('Cursor')
    expect(detailsHost.querySelector('.command-cursor-details-card.is-hovered')).not.toBeNull()

    const clearCountBeforeSwitch = onClearHeldCursor.mock.calls.length
    await act(async () => {
      root.render(<ControlledHarness runId="run-b" filteredData={sampleData} suppressCursorOverlay />)
    })
    expect(onActiveCursorChange).toHaveBeenLastCalledWith(null)
    expect(onClearHeldCursor.mock.calls.length).toBeGreaterThan(clearCountBeforeSwitch)
    expect(detailsHost.textContent).toContain('Live latest')
    expect(detailsHost.querySelector('.command-cursor-details-card.is-hovered')).toBeNull()
  })

  it('resets uncontrolled shared cursor state cleanly when runId changes', async () => {
    const sampleData: MetricsHistoryPoint[] = [
      { time: '10:00:00', timestampMs: 1_000, vusers: 10, tps: 20, avgMs: 250, errorPct: 0, p50: 150, p90: 300, p99: 400 },
      { time: '10:00:05', timestampMs: 6_000, vusers: 30, tps: 60, avgMs: 1500, errorPct: 1, p50: 900, p90: 1800, p99: 2400 },
    ]
    const renderUncontrolled = (runId: string) => (
      <TestExecutionCharts
        runId={runId}
        filteredData={sampleData}
        expandedChart={null}
        onExpandedChartChange={vi.fn()}
        onChartMouseDown={vi.fn()}
        onChartMouseMove={vi.fn()}
        onZoom={vi.fn()}
        onResetZoom={vi.fn()}
        showRefArea={false}
        refAreaLeft=""
        refAreaEnd=""
        timeRange="all"
        onTimeRangeChange={vi.fn()}
        isMultiGroup={false}
        groupNames={[]}
        groupColors={['#00a3ff']}
        surface="command-center"
        enableGraphGroupTabs
        activeGraphGroupTab="under_load"
        suppressCursorOverlay
        externalDetailsTarget={detailsHost}
        externalControlsTarget={controlsHost}
      />
    )

    await act(async () => {
      root.render(renderUncontrolled('run-a'))
    })
    const plotA = container.querySelector<SVGElement>('[data-chart-id="load_impact_avgMs"] [data-testid="mock-chart"]')!
    await act(async () => {
      plotA.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    expect(detailsHost.textContent).toContain('Cursor')
    expect(detailsHost.querySelector('.command-cursor-details-card.is-hovered')).not.toBeNull()

    await act(async () => {
      root.render(renderUncontrolled('run-b'))
    })
    expect(detailsHost.textContent).toContain('Live latest')
    expect(detailsHost.textContent).not.toContain('Held cursor')
    expect(detailsHost.querySelector('.command-cursor-details-card.is-hovered')).toBeNull()

    // Re-hovering the same point on run-b still triggers Cursor (proving sharedCursorRef was cleared).
    const plotB = container.querySelector<SVGElement>('[data-chart-id="load_impact_avgMs"] [data-testid="mock-chart"]')!
    await act(async () => {
      plotB.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    expect(detailsHost.textContent).toContain('Cursor')
  })

  it('keeps active/held cursor on plain non-drag exemplar and regular chart clicks and clears it on genuine drag zooms', async () => {
    await import('./LiveExemplarDrawer')
    const sampleData: MetricsHistoryPoint[] = [
      { time: '10:00:00', timestampMs: 1_000, vusers: 10, tps: 20, avgMs: 250, errorPct: 0, p50: 150, p90: 300, p99: 400 },
      { time: '10:00:01', timestampMs: 2_000, vusers: 20, tps: 40, avgMs: 500, errorPct: 0, p50: 300, p90: 600, p99: 800 },
      { time: '10:00:05', timestampMs: 6_000, vusers: 30, tps: 60, avgMs: 1500, errorPct: 1, p50: 900, p90: 1800, p99: 2400 },
    ]
    const liveRetention = {
      firstWindowMs: 1_000,
      stable: { phase: 'waiting' as const, steadyWindows: 0, windows: 0, sums: {} },
      exemplars: [{
        tsMs: 1_000,
        timestamp: '1970-01-01T00:00:01Z',
        transactions: [{
          name: 'Checkout',
          exemplars: [{ trace_id: '0af7651916cd43dd8448eb211c80319c', duration_ms: 250, success: true, reason: 'slowest_success', timestamp: '1970-01-01T00:00:01Z' }],
        }],
      }],
    }
    const onClearHeldCursor = vi.fn()

    const ZoomCursorHarness = () => {
      const [zoomState, dispatchZoom] = useReducer(executionChartZoomReducer, initialExecutionChartZoomState)
      const [active, setActive] = useState<GraphCursorState | null>(null)
      const [held, setHeld] = useState<GraphCursorState | null>(null)
      const pendingZoomSpanRef = useRef<ChartZoomSpanState>({})
      const filteredData = zoomState.zoomRange
        ? sampleData.filter(point => point.timestampMs! >= zoomState.zoomRange!.startTimestampMs && point.timestampMs! <= zoomState.zoomRange!.endTimestampMs)
        : sampleData

      const handleMouseDown = useCallback((anchor?: ExecutionChartZoomAnchor) => {
        if (anchor) {
          pendingZoomSpanRef.current = { startMs: anchor.timestampMs, endMs: anchor.timestampMs }
        }
        dispatchZoom({ type: 'beginSelection', anchor })
      }, [])

      const handleMouseMove = useCallback((anchor?: ExecutionChartZoomAnchor) => {
        if (anchor && typeof pendingZoomSpanRef.current.startMs === 'number') {
          pendingZoomSpanRef.current = { ...pendingZoomSpanRef.current, endMs: anchor.timestampMs }
        }
        dispatchZoom({ type: 'updateSelection', anchor })
      }, [])

      const handleZoom = useCallback(() => {
        const span = pendingZoomSpanRef.current
        pendingZoomSpanRef.current = {}
        if (isDistinctChartZoomSpan(span)) {
          onClearHeldCursor()
          setActive(null)
          setHeld(null)
        }
        dispatchZoom({ type: 'applySelection' })
      }, [])

      return (
        <TestExecutionCharts
          runId="run-zoom-cursor"
          filteredData={filteredData}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={handleMouseDown}
          onChartMouseMove={handleMouseMove}
          onZoom={handleZoom}
          onResetZoom={() => {
            pendingZoomSpanRef.current = {}
            onClearHeldCursor()
            setActive(null)
            setHeld(null)
            dispatchZoom({ type: 'setZoomRange', zoomRange: null })
          }}
          showRefArea={zoomState.refAreaLeft !== null}
          refAreaLeft={zoomState.refAreaLeft?.label ?? ''}
          refAreaEnd={(zoomState.refAreaRight ?? zoomState.refAreaLeft)?.label ?? ''}
          timeRange={zoomState.timeRange}
          onTimeRangeChange={() => {
            pendingZoomSpanRef.current = {}
            onClearHeldCursor()
            setActive(null)
            setHeld(null)
          }}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          surface="command-center"
          enableGraphGroupTabs
          activeGraphGroupTab="test_results"
          liveRetention={liveRetention}
          latestMetrics={{
            timestamp: '1970-01-01T00:00:02Z',
            active_vusers: 20,
            tps: 40,
            avg_response_ms: 500,
            error_pct: 0,
            total_transactions: 1,
            total_errors: 0,
            p50_ms: 300,
            p90_ms: 600,
            p95_ms: 700,
            p99_ms: 800,
            transactions: {
              Checkout: {
                name: 'Checkout',
                count: 1,
                errors: 0,
                avg_ms: 500,
                p50_ms: 300,
                p90_ms: 600,
                p99_ms: 800,
                avg_server_ms: 400,
                avg_no_response_ms: 0,
              },
            },
          }}
          suppressCursorOverlay
          activeCursor={active ?? held}
          isCursorHeld={active === null && held !== null}
          onActiveCursorChange={(cursor) => {
            setActive(cursor)
            if (cursor !== null) setHeld(cursor)
          }}
          onClearHeldCursor={() => {
            onClearHeldCursor()
            setActive(null)
            setHeld(null)
          }}
          externalDetailsTarget={detailsHost}
          externalControlsTarget={controlsHost}
        />
      )
    }

    await act(async () => {
      root.render(<ZoomCursorHarness />)
    })

    const latencyPlot = container.querySelector<SVGElement>('[data-chart-id="latency"] [data-testid="mock-chart"]')!
    // Hover to lock cursor at 10:00:01 (MockChart mousemove sets 10:00:01).
    await act(async () => {
      latencyPlot.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    expect(detailsHost.textContent).toContain('Cursor')
    expect(detailsHost.textContent).toContain('10:00:01')

    // Plain click on latency with 2px pointer wobble onto adjacent index inside 4px slop:
    // opens live exemplars, applySelection discards selection, and cursor remains intact.
    ;(globalThis as { __mockChartDownState?: unknown }).__mockChartDownState = { activeLabel: '10:00:00', activeTooltipIndex: 0 }
    await act(async () => {
      latencyPlot.dispatchEvent(new MouseEvent('mousedown', { clientX: 100, clientY: 100, bubbles: true }))
    })
    await act(async () => {
      latencyPlot.dispatchEvent(new MouseEvent('mousemove', { clientX: 102, clientY: 101, bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    await act(async () => {
      latencyPlot.dispatchEvent(new MouseEvent('mouseup', { clientX: 102, clientY: 101, bubbles: true }))
    })
    delete (globalThis as { __mockChartDownState?: unknown }).__mockChartDownState
    expect(document.querySelector('.live-exemplar-drawer')).not.toBeNull()
    expect(onClearHeldCursor).not.toHaveBeenCalled()
    expect(detailsHost.textContent).toContain('Cursor')

    // Close exemplar drawer and test a plain click (without wobble) on regular TPS chart -> cursor stays intact.
    const closeDrawer = document.querySelector<HTMLButtonElement>('.live-exemplar-drawer button[aria-label="Close"]')!
    await act(async () => {
      closeDrawer.click()
    })
    const tpsPlot = container.querySelector<SVGElement>('[data-chart-id="tps"] [data-testid="mock-chart"]')!
    await act(async () => {
      tpsPlot.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    ;(globalThis as { __mockChartDownState?: unknown }).__mockChartDownState = { activeLabel: '10:00:01', activeTooltipIndex: 1 }
    await act(async () => {
      tpsPlot.dispatchEvent(new MouseEvent('mousedown', { clientX: 120, clientY: 100, bubbles: true }))
    })
    await act(async () => {
      tpsPlot.dispatchEvent(new MouseEvent('mouseup', { clientX: 120, clientY: 100, bubbles: true }))
    })
    delete (globalThis as { __mockChartDownState?: unknown }).__mockChartDownState
    expect(onClearHeldCursor).not.toHaveBeenCalled()
    expect(detailsHost.textContent).toContain('Cursor')

    // Genuine drag (> 4px slop across distinct timestamps 10:00:00 -> 10:00:01) zooms and clears cursor.
    ;(globalThis as { __mockChartDownState?: unknown }).__mockChartDownState = { activeLabel: '10:00:00', activeTooltipIndex: 0 }
    await act(async () => {
      latencyPlot.dispatchEvent(new MouseEvent('mousedown', { clientX: 100, clientY: 100, bubbles: true }))
    })
    await act(async () => {
      latencyPlot.dispatchEvent(new MouseEvent('mousemove', { clientX: 220, clientY: 100, bubbles: true }))
      latencyPlot.dispatchEvent(new MouseEvent('mouseup', { clientX: 220, clientY: 100, bubbles: true }))
    })
    delete (globalThis as { __mockChartDownState?: unknown }).__mockChartDownState
    expect(onClearHeldCursor).toHaveBeenCalledTimes(1)
    expect(detailsHost.textContent).toContain('Live latest')
    expect(detailsHost.textContent).not.toContain('Held cursor')
  })

  it('auto-shows sla_misses with per-transaction lines even when global Transactions toggle is off and hides when no SLAs exist', async () => {
    const noSlaData: MetricsHistoryPoint[] = [
      { time: '10:00:00', timestampMs: 1000, vusers: 5, tps: 10, avgMs: 80, errorPct: 0, p50: 70, p90: 90, p99: 110 },
      { time: '10:00:01', timestampMs: 2000, vusers: 5, tps: 10, avgMs: 85, errorPct: 0, p50: 75, p90: 95, p99: 115 },
    ]
    await act(async () => {
      root.render(
        <TestExecutionCharts
          runId="run-no-sla"
          filteredData={noSlaData}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['var(--chart-1)']}
          surface="command-center"
          initialPresetId="run_operator"
          storageScope="apexload.test.slaHidden"
        />,
      )
    })
    expect(container.querySelector('[data-chart-id="sla_misses"]')).toBeNull()

    window.localStorage.setItem('apexload.test.slaShown.transactionSeries', 'false')
    const slaData: MetricsHistoryPoint[] = [
      {
        time: '10:00:00',
        timestampMs: 1000,
        vusers: 5,
        tps: 10,
        avgMs: 80,
        errorPct: 0,
        p50: 70,
        p90: 90,
        p99: 110,
        slaEligible: 10,
        slaMissed: 2,
        [transactionChartSeriesKey('Checkout', 'slaEligible')]: 10,
        [transactionChartSeriesKey('Checkout', 'slaMissed')]: 2,
      },
      {
        time: '10:00:01',
        timestampMs: 2000,
        vusers: 5,
        tps: 10,
        avgMs: 120,
        errorPct: 0,
        p50: 100,
        p90: 140,
        p99: 180,
        slaEligible: 10,
        slaMissed: 4,
        [transactionChartSeriesKey('Checkout', 'slaEligible')]: 10,
        [transactionChartSeriesKey('Checkout', 'slaMissed')]: 4,
      },
    ]
    await act(async () => {
      root.render(
        <TestExecutionCharts
          runId="run-with-sla"
          filteredData={slaData}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['var(--chart-1)']}
          storageScope="apexload.test.slaShown"
          slaPoliciesByGroup={{
            buyers: {
              default_required_met_pct: 95,
              transactions: { Checkout: { name: 'Checkout', threshold_ms: 100, required_met_pct: 95, threshold_source: 'script' } },
            },
          }}
        />,
      )
    })
    const slaCard = container.querySelector('[data-chart-id="sla_misses"]')
    expect(slaCard).not.toBeNull()
    expect(slaCard?.textContent).toContain('All SLA transactions')
    expect(slaCard?.textContent).toContain('Checkout')
    expect(slaCard?.querySelector('[data-testid="mock-reference-line"][data-y="5"]')).not.toBeNull()
  })

  it('reorders cards in the main workbench when dragged or keyboard-reordered inside Configure Graphs', async () => {
    window.localStorage.clear()
    const history: MetricsHistoryPoint[] = [
      { time: '10:00:00', timestampMs: 1000, vusers: 5, tps: 10, avgMs: 80, errorPct: 0, p50: 70, p90: 90, p99: 110 },
      { time: '10:00:01', timestampMs: 2000, vusers: 5, tps: 12, avgMs: 90, errorPct: 0, p50: 75, p90: 95, p99: 120 },
    ]
    await act(async () => {
      root.render(
        <TestExecutionCharts
          runId="run-config-reorder"
          filteredData={history}
          expandedChart={null}
          onExpandedChartChange={vi.fn()}
          onChartMouseDown={vi.fn()}
          onChartMouseMove={vi.fn()}
          onZoom={vi.fn()}
          onResetZoom={vi.fn()}
          showRefArea={false}
          refAreaLeft=""
          refAreaEnd=""
          timeRange="all"
          onTimeRangeChange={vi.fn()}
          isMultiGroup={false}
          groupNames={[]}
          groupColors={['#00a3ff']}
          enableGraphGroupTabs
          storageScope="apexload.test.configDrawerReorder"
        />,
      )
    })

    const gridChartIds = () => Array.from(container.querySelectorAll<HTMLElement>('.charts-grid > [data-chart-id]'))
      .map(el => el.dataset.chartId!)
    const configRowIds = () => Array.from(container.querySelectorAll<HTMLElement>('.charts-config-option[data-config-chart-id]'))
      .map(el => el.dataset.configChartId!)
    const visibleConfigRowIds = () => configRowIds().filter(
      id => container.querySelector<HTMLInputElement>(`.charts-config-option[data-config-chart-id="${id}"] input[type="checkbox"]`)?.checked,
    )

    await act(async () => {
      const configureBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')
      configureBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const initialGridOrder = gridChartIds()
    expect(initialGridOrder.length).toBeGreaterThanOrEqual(3)
    expect(visibleConfigRowIds()).toEqual(initialGridOrder)

    const sourceId = initialGridOrder[0]
    const targetId = initialGridOrder[2]
    const sourceRow = container.querySelector<HTMLElement>(`.charts-config-option[data-config-chart-id="${sourceId}"]`)!
    const targetRow = container.querySelector<HTMLElement>(`.charts-config-option[data-config-chart-id="${targetId}"]`)!

    const createDataTransfer = (initialText = '') => {
      const store = new Map<string, string>()
      if (initialText) store.set('text/plain', initialText)
      return {
        effectAllowed: 'all',
        dropEffect: 'move',
        setData: (type: string, val: string) => { store.set(type, val) },
        getData: (type: string) => store.get(type) ?? '',
      }
    }

    const dt = createDataTransfer()
    await act(async () => {
      const dragStart = new Event('dragstart', { bubbles: true, cancelable: true })
      Object.defineProperty(dragStart, 'dataTransfer', { value: dt })
      sourceRow.dispatchEvent(dragStart)
    })
    await act(async () => {
      const dragOver = new Event('dragover', { bubbles: true, cancelable: true })
      Object.defineProperty(dragOver, 'dataTransfer', { value: dt })
      Object.defineProperty(dragOver, 'clientY', { value: 100 })
      targetRow.dispatchEvent(dragOver)
    })
    expect(targetRow.classList.contains('drop-after')).toBe(true)
    await act(async () => {
      const drop = new Event('drop', { bubbles: true, cancelable: true })
      Object.defineProperty(drop, 'dataTransfer', { value: dt })
      Object.defineProperty(drop, 'clientY', { value: 100 })
      targetRow.dispatchEvent(drop)
    })

    const afterDropConfigOrder = configRowIds()
    expect(afterDropConfigOrder.indexOf(sourceId)).toBeGreaterThan(afterDropConfigOrder.indexOf(targetId))
    expect(gridChartIds().slice(0, 3)).toEqual(afterDropConfigOrder.slice(0, 3))
    expect(window.localStorage.getItem('apexload.test.configDrawerReorder.chartOrder')).toContain(sourceId)

    // Foreign / unknown dataTransfer drops must be ignored without altering order.
    const foreignDt = createDataTransfer('not-in-tab')
    await act(async () => {
      const drop = new Event('drop', { bubbles: true, cancelable: true })
      Object.defineProperty(drop, 'dataTransfer', { value: foreignDt })
      targetRow.dispatchEvent(drop)
    })
    expect(configRowIds()).toEqual(afterDropConfigOrder)

    // Keyboard reorder via handle moves within the active tab and keeps focus in the drawer.
    const movedHandle = container.querySelector<HTMLButtonElement>(`.charts-config-option[data-config-chart-id="${sourceId}"] .charts-config-drag-handle`)!
    await act(async () => {
      movedHandle.focus()
      movedHandle.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true, cancelable: true }))
    })
    expect(configRowIds()[0]).toBe(sourceId)
    expect(gridChartIds()[0]).toBe(sourceId)
    expect(document.activeElement).toBe(
      container.querySelector(`.charts-config-option[data-config-chart-id="${sourceId}"] .charts-config-drag-handle`),
    )
    expect(container.querySelector('.charts-config-panel [role="status"]')?.textContent).toContain('position 1')

    await act(async () => {
      container.querySelector<HTMLButtonElement>(`.charts-config-option[data-config-chart-id="${sourceId}"] .charts-config-drag-handle`)!
        .dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true }))
    })
    expect(configRowIds()[1]).toBe(sourceId)
    expect(gridChartIds()[1]).toBe(sourceId)

    // No-op adjacent drag/drop (row 0 onto top half 'before' row 1) must not reorder or announce a move,
    // and dragLeave out of a target row must clear its drop indicator class.
    const currentOrder = configRowIds()
    const firstRow = container.querySelector<HTMLElement>(`.charts-config-option[data-config-chart-id="${currentOrder[0]}"]`)!
    const secondRow = container.querySelector<HTMLElement>(`.charts-config-option[data-config-chart-id="${currentOrder[1]}"]`)!
    Object.defineProperty(secondRow, 'getBoundingClientRect', {
      configurable: true,
      value: () => ({ top: 0, height: 40, bottom: 40, left: 0, width: 240, right: 240 }),
    })
    const prevAnnouncement = container.querySelector('.charts-config-panel [role="status"]')?.textContent ?? ''
    const noopDt = createDataTransfer()
    await act(async () => {
      const dragStart = new Event('dragstart', { bubbles: true, cancelable: true })
      Object.defineProperty(dragStart, 'dataTransfer', { value: noopDt })
      firstRow.dispatchEvent(dragStart)
    })
    await act(async () => {
      const dragOver = new Event('dragover', { bubbles: true, cancelable: true })
      Object.defineProperty(dragOver, 'dataTransfer', { value: noopDt })
      Object.defineProperty(dragOver, 'clientY', { value: 5 })
      secondRow.dispatchEvent(dragOver)
    })
    expect(secondRow.classList.contains('drop-before')).toBe(true)
    await act(async () => {
      const dragLeave = new Event('dragleave', { bubbles: true, cancelable: true })
      Object.defineProperty(dragLeave, 'relatedTarget', { value: container })
      secondRow.dispatchEvent(dragLeave)
    })
    expect(secondRow.classList.contains('drop-before')).toBe(false)
    await act(async () => {
      const drop = new Event('drop', { bubbles: true, cancelable: true })
      Object.defineProperty(drop, 'dataTransfer', { value: noopDt })
      Object.defineProperty(drop, 'clientY', { value: 5 })
      secondRow.dispatchEvent(drop)
    })
    expect(configRowIds()).toEqual(currentOrder)
    expect(container.querySelector('.charts-config-panel [role="status"]')?.textContent ?? '').toBe(prevAnnouncement)

    // Checkbox visibility toggle inside the reorderable row still toggles visibility.
    const checkbox = container.querySelector<HTMLInputElement>(`.charts-config-option[data-config-chart-id="${sourceId}"] input[type="checkbox"]`)!
    await act(async () => {
      checkbox.click()
    })
    expect(gridChartIds()).not.toContain(sourceId)
  })

  it('scopes Configure Graphs to active imported dashboard and under-load mode, and preserves SVG gradient stops on Download Snapshot', async () => {
    window.localStorage.clear()
    vi.mocked(downloadTextFile).mockClear()
    vi.mocked(downloadTextFile).mockResolvedValue('saved')
    document.documentElement.style.setProperty('--chart-1', '#2563eb')
    document.documentElement.style.setProperty('--chart-2', '#0891b2')
    document.documentElement.style.setProperty('--chart-3', '#d97706')
    document.documentElement.style.setProperty('--chart-4', '#dc2626')
    document.documentElement.style.setProperty('--chart-5', '#059669')
    document.documentElement.style.setProperty('--chart-6', '#7c3aed')
    document.documentElement.style.setProperty('--phase-dns-alias', 'var(--chart-6)')
    document.documentElement.style.setProperty('--bg-secondary', '#f8fafc')

    try {
      const dashboard = (id: string, panels: number): ImportedDashboardResult => ({
        dashboard_id: id,
        dashboard_title: `Dash ${id.toUpperCase()}`,
        panels: Array.from({ length: panels }, (_, panelId) => ({
          panel_id: panelId,
          title: `Panel ${id.toUpperCase()} ${panelId}`,
          kind: 'line',
          series: [],
        })),
      })
      const history: MetricsHistoryPoint[] = [
        { time: '10:00:00', timestampMs: 1000, vusers: 5, tps: 10, avgMs: 80, errorPct: 0, p50: 70, p90: 90, p99: 110, txDnsMs: 10, txServerMs: 40 },
        { time: '10:00:01', timestampMs: 2000, vusers: 10, tps: 14, avgMs: 95, errorPct: 0, p50: 80, p90: 100, p99: 130, txDnsMs: 12, txServerMs: 48 },
      ]

      // 1) SVG snapshot on gradient chart resolves var(--chart-*) on <linearGradient><stop> and keeps single <title>.
      await act(async () => {
        root.render(
          <TestExecutionCharts
            runId="run-snapshot-grad"
            filteredData={history}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="all"
            onTimeRangeChange={vi.fn()}
            isMultiGroup={false}
            groupNames={[]}
            groupColors={['#00a3ff']}
            enableGraphGroupTabs
            activeGraphGroupTab="infrastructure"
            storageScope="apexload.test.snapshotGradient"
          />,
        )
      })
      const phaseCard = container.querySelector<HTMLElement>('[data-chart-id="tx_network_phases"]')!
      const actionsBtn = phaseCard.querySelector<HTMLButtonElement>('button[aria-label$=" actions"]')!
      await act(async () => {
        actionsBtn.click()
      })
      const snapshotBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.chart-context-menu [role="menuitem"]'))
        .find(btn => btn.textContent?.includes('Download Snapshot'))!
      await act(async () => {
        snapshotBtn.click()
      })
      expect(downloadTextFile).toHaveBeenCalledTimes(1)
      const [svgText, fileName] = vi.mocked(downloadTextFile).mock.calls[0]
      expect(fileName).toContain('-snapshot.svg')
      expect(svgText).toContain('stop-color="#7c3aed"')
      // Card defaults to transparent rgba(0, 0, 0, 0) in jsdom, so background falls back to --bg-secondary.
      expect(svgText).toContain('fill="#f8fafc"')
      expect(svgText).not.toContain('var(')
      expect(svgText.match(/<title>/g)).toHaveLength(1)

      // 2) Under Load in heatmap mode pins Load impact heatmap; graphs mode lists only non-heatmap graphs.
      await act(async () => {
        root.render(
          <TestExecutionCharts
            runId="run-underload-scope"
            filteredData={history}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="all"
            onTimeRangeChange={vi.fn()}
            isMultiGroup={false}
            groupNames={[]}
            groupColors={['#00a3ff']}
            enableGraphGroupTabs
            activeGraphGroupTab="under_load"
            underLoadDisplayMode="heatmap"
            storageScope="apexload.test.underLoadScope"
          />,
        )
      })
      await act(async () => {
        Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Configure Graphs')?.click()
      })
      const configIds = () => Array.from(container.querySelectorAll<HTMLElement>('.charts-config-option[data-config-chart-id]'))
        .map(el => el.dataset.configChartId!)
      expect(configIds()).toEqual(['load_impact_heatmap'])
      expect(container.querySelector('.charts-config-option[data-config-chart-id="load_impact_heatmap"]')?.textContent).toContain('Pinned in heatmap view')
      expect(container.querySelector('.charts-config-option input[type="checkbox"]')?.hasAttribute('disabled')).toBe(true)
      expect(container.querySelectorAll('.charts-config-drag-handle')).toHaveLength(0)

      // Card context menu on pinned load_impact_heatmap in heatmap mode must omit Hide Graph.
      const heatmapCard = container.querySelector<HTMLElement>('[data-chart-id="load_impact_heatmap"]')!
      await act(async () => {
        heatmapCard.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 120, clientY: 140 }))
      })
      const heatmapMenuTexts = Array.from(container.querySelectorAll('.chart-context-menu [role="menuitem"]')).map(el => el.textContent?.trim())
      expect(heatmapMenuTexts.length).toBeGreaterThan(0)
      expect(heatmapMenuTexts).not.toContain('Hide Graph')
      await act(async () => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      })

      await act(async () => {
        root.render(
          <TestExecutionCharts
            runId="run-underload-scope"
            filteredData={history}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="all"
            onTimeRangeChange={vi.fn()}
            isMultiGroup={false}
            groupNames={[]}
            groupColors={['#00a3ff']}
            enableGraphGroupTabs
            activeGraphGroupTab="under_load"
            underLoadDisplayMode="graphs"
            storageScope="apexload.test.underLoadScope"
          />,
        )
      })
      expect(configIds()).not.toContain('load_impact_heatmap')
      expect(configIds().length).toBeGreaterThanOrEqual(2)

      // 3) Imported Dashboards tab scopes Configure Graphs to the selected dashboard's panels.
      await act(async () => {
        root.render(
          <TestExecutionCharts
            runId="run-imported-scope"
            filteredData={[]}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="all"
            onTimeRangeChange={vi.fn()}
            isMultiGroup={false}
            groupNames={[]}
            groupColors={[]}
            enableGraphGroupTabs
            activeGraphGroupTab="imported"
            importedDashboards={[dashboard('a', 2), dashboard('b', 2)]}
            storageScope="apexload.test.importedScope"
          />,
        )
      })
      expect(configIds()).toEqual(['gdash_a_0', 'gdash_a_1'])
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Imported dashboards"] button'))
          .find(button => button.textContent?.startsWith('Dash B'))!.click()
      })
      expect(configIds()).toEqual(['gdash_b_0', 'gdash_b_1'])

      // 4) Passing activeGraphGroupTab="imported" with enableGraphGroupTabs={false} must not show imported tabs or scope Configure Graphs down to imported panels.
      await act(async () => {
        root.render(
          <TestExecutionCharts
            runId="run-tabs-off-imported"
            filteredData={history}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="all"
            onTimeRangeChange={vi.fn()}
            isMultiGroup={false}
            groupNames={[]}
            groupColors={['#00a3ff']}
            enableGraphGroupTabs={false}
            activeGraphGroupTab="imported"
            importedDashboards={[dashboard('a', 2), dashboard('b', 2)]}
            storageScope="apexload.test.tabsOffImported"
          />,
        )
      })
      expect(container.querySelector('[aria-label="Imported dashboards"]')).toBeNull()
      expect(configIds()).not.toEqual(['gdash_a_0', 'gdash_a_1'])
      expect(configIds()).not.toEqual(['gdash_b_0', 'gdash_b_1'])

      // Empty state with enableGraphGroupTabs={false} + activeGraphGroupTab="imported" must show 'All graphs are hidden', not imported loading/error copy.
      await act(async () => {
        root.render(
          <TestExecutionCharts
            runId="run-tabs-off-empty"
            filteredData={history}
            expandedChart={null}
            onExpandedChartChange={vi.fn()}
            onChartMouseDown={vi.fn()}
            onChartMouseMove={vi.fn()}
            onZoom={vi.fn()}
            onResetZoom={vi.fn()}
            showRefArea={false}
            refAreaLeft=""
            refAreaEnd=""
            timeRange="all"
            onTimeRangeChange={vi.fn()}
            isMultiGroup={false}
            groupNames={[]}
            groupColors={['#00a3ff']}
            enableGraphGroupTabs={false}
            activeGraphGroupTab="imported"
            importedDashboards={[dashboard('a', 2)]}
            importedDashboardsLoading
            storageScope="apexload.test.tabsOffImported"
          />,
        )
      })
      for (const box of Array.from(container.querySelectorAll<HTMLInputElement>('.charts-config-option input[type="checkbox"]:checked'))) {
        await act(async () => {
          box.click()
        })
      }
      expect(container.querySelector('.charts-empty')?.textContent).toContain('All graphs are hidden')
      expect(container.querySelector('.charts-empty')?.textContent).not.toContain('Loading imported dashboards')

      // Passing enableGraphGroupTabs={false} + activeGraphGroupTab="under_load" with externalDetailsTarget must show time header, not 'Load: ... VUsers'.
      const externalDetails = document.createElement('div')
      document.body.appendChild(externalDetails)
      try {
        await act(async () => {
          root.render(
            <TestExecutionCharts
              runId="run-tabs-off-details"
              filteredData={history}
              expandedChart={null}
              onExpandedChartChange={vi.fn()}
              onChartMouseDown={vi.fn()}
              onChartMouseMove={vi.fn()}
              onZoom={vi.fn()}
              onResetZoom={vi.fn()}
              showRefArea={false}
              refAreaLeft=""
              refAreaEnd=""
              timeRange="all"
              onTimeRangeChange={vi.fn()}
              isMultiGroup={false}
              groupNames={[]}
              groupColors={['#00a3ff']}
              surface="command-center"
              externalDetailsTarget={externalDetails}
              enableGraphGroupTabs={false}
              activeGraphGroupTab="under_load"
              storageScope="apexload.test.tabsOffDetails"
            />,
          )
        })
        expect(externalDetails.textContent).not.toContain('Load:')
        expect(externalDetails.textContent).toContain('10:00:01')
      } finally {
        externalDetails.remove()
      }
    } finally {
      for (const token of ['--chart-1', '--chart-2', '--chart-3', '--chart-4', '--chart-5', '--chart-6', '--phase-dns-alias', '--bg-secondary']) {
        document.documentElement.style.removeProperty(token)
      }
    }
  })
})
