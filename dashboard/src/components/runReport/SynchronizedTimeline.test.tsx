// @vitest-environment jsdom

import { act, useState } from 'react'
import type { ComponentProps, ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint } from '../../types'
import { transactionChartSeriesKey } from '../transactionChartSeries'
import type { ReportViewState } from './reportViewState'
import SynchronizedTimeline from './SynchronizedTimeline'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

// hover is the x value the mocked tooltip is asked to label; downloads are the chart exports.
const probe = vi.hoisted(() => ({ hover: undefined as number | undefined, value: undefined as number | undefined, downloads: [] as Array<{ blob: Blob; filename: string }>, rows: new Map<string, Array<Record<string, unknown>>>() }))

vi.mock('../../utils/fileUtils', async importOriginal => ({
  ...await importOriginal<typeof import('../../utils/fileUtils')>(),
  downloadBlob: vi.fn(async (blob: Blob, filename: string) => { probe.downloads.push({ blob, filename }); return 'saved' as const }),
}))

vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  const MockChart = ({ children, data, syncId }: { children?: ReactNode; data?: unknown[]; syncId?: string }) => (
    <svg data-testid="mock-chart" data-sync-id={syncId || ''} data-length={String(data?.length ?? '')}>{children}</svg>
  )
  // The rows a stacked area lane was given, by its first series key.
  const Area = ({ dataKey, stackId, connectNulls }: { dataKey?: string; stackId?: string; connectNulls?: boolean }) => (
    <path data-testid="mock-area" data-key={dataKey || ''} data-stack-id={stackId || ''} data-connect-nulls={String(Boolean(connectNulls))} />
  )
  return {
    Area,
    CartesianGrid: Mock,
    ComposedChart: (props: { children?: ReactNode; data?: Array<Record<string, unknown>>; syncId?: string }) => {
      probe.rows.set(String(props.syncId), props.data ?? [])
      return MockChart(props)
    },
    Line: ({ dataKey, strokeDasharray, connectNulls, dot }: { dataKey?: string; strokeDasharray?: string; connectNulls?: boolean; dot?: unknown }) => (
      <path data-testid="mock-line" data-key={dataKey || ''} data-dash={strokeDasharray || ''} data-connect-nulls={String(Boolean(connectNulls))} data-dot={String(Boolean(dot))} />
    ),
    ReferenceArea: ({ x1, x2 }: { x1?: string; x2?: string }) => <path data-testid="mock-reference-area" data-x1={x1 || ''} data-x2={x2 || ''} />,
    ReferenceLine: ({ x, y, label }: { x?: string | number; y?: number; label?: { value?: string | number } | string }) => (
      <path
        data-testid="mock-reference-line"
        data-x={String(x ?? '')}
        data-y={String(y ?? '')}
        data-label={typeof label === 'object' && label ? String(label.value ?? '') : typeof label === 'string' ? label : ''}
      />
    ),
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div data-testid="mock-responsive">{children}</div>,
    // The tooltip labels the probed x value; the axis labels the ends of its domain.
    Tooltip: ({ labelFormatter, formatter }: { labelFormatter?: (value: unknown) => unknown; formatter?: (value: unknown, name: unknown) => unknown[] }) => (
      <>
        <text data-testid="mock-tooltip">{probe.hover !== undefined && labelFormatter ? String(labelFormatter(probe.hover)) : ''}</text>
        <text data-testid="mock-tooltip-value">{probe.value !== undefined && formatter ? String(formatter(probe.value, 'series')[0]) : ''}</text>
      </>
    ),
    XAxis: ({ tickFormatter, domain }: { tickFormatter?: (value: unknown, index: number) => string; domain?: unknown }) => (
      <text data-testid="mock-x-axis">{tickFormatter && Array.isArray(domain) ? domain.map((value, index) => tickFormatter(value, index)).join(' | ') : ''}</text>
    ),
    YAxis: Mock,
  }
})

const samplePoint = (time: string, p95: number, errorPct: number): MetricsHistoryPoint => ({
  time,
  timestampMs: Date.parse(`2026-05-12T20:00:${time}Z`),
  vusers: 10,
  tps: 20,
  targetTps: 18,
  avgMs: 100,
  errorPct,
  p50: 80,
  p90: 95,
  p95,
  p99: 130,
  baselineTps: 19,
  baselineP95: 110,
  baselineErrorPct: 0,
  [transactionChartSeriesKey('Checkout', 'tps')]: 8,
  [transactionChartSeriesKey('Checkout', 'avgMs')]: 92,
  [transactionChartSeriesKey('Checkout', 'errorPct')]: 1,
  [transactionChartSeriesKey('Search', 'tps')]: 12,
  [transactionChartSeriesKey('Search', 'avgMs')]: 108,
  [transactionChartSeriesKey('Search', 'errorPct')]: 0,
})

describe('SynchronizedTimeline', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    probe.hover = undefined
    probe.value = undefined
    probe.downloads = []
    probe.rows.clear()
  })

  const phasePoint = (second: number, phases: Partial<Record<'txDnsMs' | 'txConnectMs' | 'txTlsMs' | 'txServerMs' | 'txDownloadMs' | 'txNoResponseMs', number>>): MetricsHistoryPoint => ({
    time: String(second).padStart(2, '0'),
    timestampMs: Date.parse('2026-05-12T20:00:00Z') + second * 1000,
    vusers: 10,
    ...phases,
  }) as MetricsHistoryPoint

  it('opens on the given default graphs, restores them, and keeps hover on its own sync id', async () => {
    await act(async () => root.render(
      <SynchronizedTimeline data={[phasePoint(0, { txDnsMs: 2, txServerMs: 400 }), phasePoint(1, { txDnsMs: 3, txServerMs: 420 })]} defaultGraphs={['networkPhases', 'vusers']} syncId="time" />,
    ))
    const lanes = () => Array.from(container.querySelectorAll('[data-lane]')).map(lane => lane.getAttribute('data-lane'))
    expect(lanes()).toEqual(['vusers', 'networkPhases'])
    const charts = Array.from(container.querySelectorAll('[data-testid="mock-chart"]'))
    expect(charts.every(chart => chart.getAttribute('data-sync-id') === 'time')).toBe(true)
    await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="Remove VUsers graph"]')!.click())
    expect(lanes()).toEqual(['networkPhases'])
    await act(async () => Array.from(container.querySelectorAll('button')).find(item => item.textContent?.startsWith('Graphs'))!.click())
    await act(async () => Array.from(container.querySelectorAll('button')).find(item => item.textContent === 'Restore defaults')!.click())
    expect(lanes()).toEqual(['vusers', 'networkPhases'])
  })

  it('offers only the tab\'s graphs in the picker, and keeps a graph already shown from another tab', async () => {
    const data = [phasePoint(0, { txDnsMs: 2, txServerMs: 400 }), phasePoint(1, { txDnsMs: 3, txServerMs: 420 })]
    const options = () => Array.from(container.querySelectorAll<HTMLInputElement>('.run-report-timeline-option input')).map(input => input.getAttribute('aria-label'))
    const openPicker = async () => act(async () => Array.from(container.querySelectorAll('button')).find(item => item.textContent?.startsWith('Graphs'))!.click())

    await act(async () => root.render(<SynchronizedTimeline key="infra" data={data} defaultGraphs={['cpu']} pickerSection="infrastructure" />))
    await openPicker()
    expect(options()).toContain('CPU Usage')
    expect(options()).toContain('GC Pause')
    expect(options()).not.toContain('VUsers')
    expect(options()).not.toContain('Response time')
    expect(Array.from(container.querySelectorAll('.run-report-timeline-catalog legend')).map(legend => legend.textContent)).toEqual(['Resources', 'Diagnostics'])

    await act(async () => root.render(<SynchronizedTimeline key="errors" data={data} defaultGraphs={['errorTypes']} pickerSection="errors" />))
    await openPicker()
    expect(options()).toEqual(['Error rate', 'SLA Misses', 'Error Breakdown'])

    await act(async () => root.render(<SynchronizedTimeline key="time" data={data} defaultGraphs={['networkPhases']} pickerSection="time" />))
    await openPicker()
    expect(options()).toEqual(['Response time', 'P95 response time', 'Network Timing'])

    // A graph already shown (a link carried it) stays listed so it can be removed.
    await act(async () => root.render(<SynchronizedTimeline key="carried" data={data} defaultGraphs={['networkPhases', 'cpu']} pickerSection="time" />))
    await openPicker()
    expect(options()).toContain('CPU Usage')

    // Without a section, every graph is offered.
    await act(async () => root.render(<SynchronizedTimeline key="all" data={data} defaultGraphs={['networkPhases']} />))
    await openPicker()
    expect(options()).toContain('VUsers')
    expect(options()).toContain('CPU Usage')
  })

  it('draws a stacked lane as stacked areas, unsplit last, with gaps for intervals without phase data', async () => {
    const data = [
      phasePoint(0, { txDnsMs: 2, txConnectMs: 78, txTlsMs: 83, txServerMs: 465, txDownloadMs: 12 }),
      phasePoint(1, {}),
      phasePoint(2, { txDnsMs: 4, txServerMs: 500, txNoResponseMs: 30 }),
    ]
    await act(async () => root.render(<SynchronizedTimeline data={data} defaultGraphs={['networkPhases']} syncId="time" />))
    const areas = Array.from(container.querySelectorAll('[data-lane="networkPhases"] [data-testid="mock-area"]'))
    expect(areas.map(area => area.getAttribute('data-key'))).toEqual(['txDnsMs', 'txConnectMs', 'txTlsMs', 'txServerMs', 'txDownloadMs', 'txNoResponseMs'])
    expect(areas.every(area => area.getAttribute('data-stack-id') === 'networkPhases-stack' && area.getAttribute('data-connect-nulls') === 'false')).toBe(true)
    expect(container.querySelectorAll('[data-lane="networkPhases"] [data-testid="mock-line"]')).toHaveLength(0)
    const rows = probe.rows.get('time')!
    // The empty interval is a gap; a missing phase inside a measured one is zero.
    expect(rows[1].txServerMs).toBeNull()
    expect(rows[1].txDnsMs).toBeNull()
    expect(rows[2].txConnectMs).toBe(0)
    expect(rows[0].txNoResponseMs).toBe(0)
    // The legend carries each phase's average over the window with canonical phase colors (no --chart-4).
    const legend = container.querySelector('[aria-label="Network Timing series"]')!
    expect(legend.textContent).toContain('Server · interval mean 482.5 ms')
    const swatchColors = Array.from(legend.querySelectorAll<HTMLElement>('span > i')).map(el => el.style.borderColor)
    expect(swatchColors).toEqual([
      'var(--chart-6)',
      'var(--chart-3)',
      'var(--chart-1)',
      'var(--chart-5)',
      'var(--chart-2)',
      'var(--text-muted)',
    ])
  })

  it('shares zoom with a stacked lane: the window applies to it like any other', async () => {
    const data = Array.from({ length: 5 }, (_, second) => phasePoint(second, { txDnsMs: 1, txServerMs: 100 + second }))
    await act(async () => root.render(<SynchronizedTimeline data={data} defaultGraphs={['vusers', 'networkPhases']} />))
    const end = container.querySelector<HTMLInputElement>('[aria-label="Timeline window end"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
      setter.call(end, '2')
      end.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const lengths = Array.from(container.querySelectorAll('[data-testid="mock-chart"]')).map(chart => chart.getAttribute('data-length'))
    expect(lengths).toEqual(['3', '3'])
  })

  it('renders four synced lanes with SLA lines, breach bands, and baseline overlays', async () => {
    await act(async () => {
      root.render(
        <SynchronizedTimeline
          data={[samplePoint('00', 100, 0), samplePoint('01', 700, 0), samplePoint('02', 100, 8)]}
          goalConfig={{ p95_latency_ms: 500, max_error_pct: 5 }}
          showBaseline
        />,
      )
    })

    const charts = Array.from(container.querySelectorAll('[data-testid="mock-chart"]'))
    expect(charts).toHaveLength(4)
    expect(charts.every(chart => chart.getAttribute('data-sync-id') === 'metrics')).toBe(true)
    expect(container.querySelectorAll('[data-testid="mock-reference-line"]').length).toBeGreaterThanOrEqual(2)
    expect(container.querySelectorAll('[data-testid="mock-reference-area"]')).toHaveLength(4)
    expect(container.querySelector('[data-key="baselineTps"]')).not.toBeNull()
  })

  it('marks root-cause spans on every lane and opens them from the legend', async () => {
    const onOverlaySelect = vi.fn()
    // Samples end at :00, :01 and :02, one second apart, so they start a
    // second earlier.
    const at = (second: string) => Date.parse(`2026-05-12T20:00:${second}Z`)
    await act(async () => {
      root.render(
        <SynchronizedTimeline
          data={[samplePoint('00', 100, 0), samplePoint('01', 700, 0), samplePoint('02', 100, 0)]}
          overlays={[
            { id: 'sym', kind: 'anomaly', start: at('00'), end: at('01'), label: 'Symptom: Checkout · p95 latency +600 ms (#1 Pool exhaustion)', tone: 'danger', ref: 'hypothesis:h-1' },
            { id: 'step', kind: 'phase', start: at('00'), label: 'Load step to 20 VUsers', tone: 'muted' },
            { id: 'suspect', kind: 'validity', start: at('00'), end: at('01'), label: 'Suspect run', tone: 'muted' },
          ]}
          onOverlaySelect={onOverlaySelect}
        />,
      )
    })
    const spans = Array.from(container.querySelectorAll('[data-testid="mock-reference-area"]')).map(area => [area.getAttribute('data-x1'), area.getAttribute('data-x2')])
    // One span per lane, from the sample starting at :00 to the one at :01.
    expect(spans).toEqual(Array(8).fill([String(at('01')), String(at('02'))]))
    const legend = container.querySelector('[aria-label="Root-cause markers"]')!
    expect(legend.textContent).toContain('Load step to 20 VUsers')
    await act(async () => (legend.querySelector('button') as HTMLButtonElement).click())
    expect(onOverlaySelect).toHaveBeenCalledWith(expect.objectContaining({ id: 'sym', ref: 'hypothesis:h-1' }))
    // A load step or a suspect span has nothing to open.
    expect(legend.querySelectorAll('button')).toHaveLength(1)
    expect(legend.textContent).toContain('Suspect run')
  })

  it('draws continuous lines across resource-only samples', async () => {
    // A resource sample between two intervals has no throughput or latency:
    // it is left out of the performance lanes, so it does not break them.
    const resourceOnly = { ...samplePoint('01', Number.NaN, 0), tps: Number.NaN, avgMs: Number.NaN, p95: Number.NaN, errorPct: Number.NaN, baselineTps: undefined, baselineP95: undefined, baselineErrorPct: undefined, targetTps: undefined, resourceSampleOnly: 1 }
    await act(async () => {
      root.render(<SynchronizedTimeline data={[samplePoint('00', 100, 0), resourceOnly, samplePoint('02', 120, 0)]} defaultGraphs={['vusers', 'throughput', 'latency', 'errors']} syncId="resources" />)
    })
    const lines = Array.from(container.querySelectorAll('[data-testid="mock-line"]'))
    expect(lines.length).toBeGreaterThan(0)
    expect(lines.every(line => line.getAttribute('data-connect-nulls') === 'false')).toBe(true)
    for (const lane of ['throughput', 'latency', 'errors']) {
      expect(container.querySelector(`[data-lane="${lane}"] [data-testid="mock-chart"]`)!.getAttribute('data-length')).toBe('2')
    }
    // VUsers is a gauge every sample carries, and keeps connecting them.
    expect(container.querySelector('[data-lane="vusers"] [data-testid="mock-area"]')!.getAttribute('data-connect-nulls')).toBe('true')
  })

  it('breaks performance lines where an interval measured nothing or was lost, and leaves resource lanes connected', async () => {
    const empty = { ...samplePoint('01', 100, 0), tps: 0, avgMs: null, p50: null, p90: null, p95: null, p99: null, errorPct: null, cpuProcess: 40 }
    const lost: MetricsHistoryPoint = { time: '02', timestampMs: Date.parse('2026-05-12T20:00:02Z'), vusers: Number.NaN, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null, isGapBoundary: 1 }
    const data = [
      { ...samplePoint('00', 100, 0), cpuProcess: 30 },
      empty,
      lost,
      { ...samplePoint('03', 120, 0), cpuProcess: 50 },
    ]
    const lanes = new Map<string, Array<Record<string, unknown>>>()
    // Read the rows each lane is given by rendering one lane at a time.
    for (const lane of ['throughput', 'latency', 'cpu']) {
      await act(async () => root.render(<SynchronizedTimeline key={lane} data={data} defaultGraphs={[lane]} syncId={lane} />))
      lanes.set(lane, probe.rows.get(lane)!)
    }
    // Throughput: the measured zero is a 0; the lost interval is a gap.
    expect(lanes.get('throughput')!.map(row => row.tps)).toEqual([20, 0, null, 20])
    // Latency: the interval with no response is a gap, not 0 ms, and so is the lost one.
    expect(lanes.get('latency')!.map(row => row.p95)).toEqual([100, null, null, 120])
    expect(lanes.get('latency')!.map(row => row.avgMs)).toEqual([100, null, null, 100])
    // CPU comes from the generators: a lost summary interval is no gap in it, and its line connects across.
    expect(lanes.get('cpu')!.map(row => row.cpuProcess)).toEqual([30, 40, undefined, 50])
    await act(async () => root.render(<SynchronizedTimeline key="all" data={data} defaultGraphs={['throughput', 'cpu']} syncId="all" />))
    expect(container.querySelector('[data-lane="throughput"] [data-key="tps"]')!.getAttribute('data-connect-nulls')).toBe('false')
    expect(container.querySelector('[data-lane="cpu"] [data-key="cpuProcess"]')!.getAttribute('data-connect-nulls')).toBe('true')
  })

  it('draws a selected transaction that had no attempts in an observed interval as 0, and a lost or overflowed one as a gap', async () => {
    const checkoutTps = transactionChartSeriesKey('Checkout', 'tps')
    const checkoutAvg = transactionChartSeriesKey('Checkout', 'avgMs')
    const without = (second: string, values: Partial<MetricsHistoryPoint> = {}) => ({ ...samplePoint(second, 100, 0), transactionBreakdown: 1, [checkoutTps]: undefined, [checkoutAvg]: undefined, [transactionChartSeriesKey('Checkout', 'errorPct')]: undefined, ...values })
    const lost: MetricsHistoryPoint = { time: '03', timestampMs: Date.parse('2026-05-12T20:00:03Z'), vusers: Number.NaN, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null, isGapBoundary: 1 }
    const data = [
      { ...samplePoint('00', 100, 0), transactionBreakdown: 1 },
      without('01'),
      without('02', { [transactionChartSeriesKey('[other]', 'tps')]: 3 }),
      lost,
      { ...samplePoint('04', 100, 0), transactionBreakdown: 1 },
    ]
    const view: ReportViewState = { txOnly: true, tx: ['Checkout'], graphs: ['throughput'] }
    await act(async () => root.render(<SynchronizedTimeline data={data} viewState={view} syncId="tx" />))
    expect(probe.rows.get('tx')!.map(row => row[checkoutTps])).toEqual([8, 0, null, null, 8])
    await act(async () => root.render(<SynchronizedTimeline data={data} viewState={{ ...view, graphs: ['latency'] }} syncId="txl" />))
    expect(probe.rows.get('txl')!.map(row => row[checkoutAvg])).toEqual([92, null, null, null, 92])
  })

  it('says why script-only throughput has gaps where transaction names overflowed', async () => {
    const unsplit = { ...samplePoint('01', 100, 0), tps: null, errorPct: null, countBasisUnsplit: 1 }
    await act(async () => root.render(<SynchronizedTimeline data={[samplePoint('00', 100, 0), unsplit]} countBasis="script" />))
    expect(container.querySelector('[data-lane="throughput"] [data-testid="timeline-unsplit-note"]')).not.toBeNull()
    expect(container.querySelector('[data-lane="latency"] [data-testid="timeline-unsplit-note"]')).toBeNull()
  })

  it('names what throughput and error rate count when the page gives a basis', async () => {
    await act(async () => root.render(<SynchronizedTimeline data={[samplePoint('00', 100, 0), samplePoint('01', 100, 0)]} countBasis="script" />))
    const throughput = container.querySelector('[data-lane="throughput"]')!
    expect(throughput.querySelector('.run-report-lane-label')!.textContent).toContain('/s · Script transactions · Whole run')
    expect(throughput.querySelector('.run-report-timeline-legend')!.textContent).toContain('Throughput · script transactions')
    expect(container.querySelector('[data-lane="errors"] .run-report-timeline-legend')!.textContent).toContain('Error rate · script transactions')
    // Response times are not counts: no basis.
    expect(container.querySelector('[data-lane="latency"] .run-report-lane-label')!.textContent).not.toContain('Script')
  })

  it('keeps one continuous line across unreported intervals', async () => {
    const points = Array.from({ length: 12 }, (_, i) => ({ ...samplePoint(String(i).padStart(2, '0'), 100, 0), tps: i <= 3 || i >= 10 ? 20 : Number.NaN }))
    await act(async () => {
      root.render(<SynchronizedTimeline data={points} />)
    })
    const throughput = Array.from(container.querySelectorAll('[data-lane="throughput"] [data-testid="mock-line"]')).map(line => line.getAttribute('data-key'))
    expect(throughput.filter(key => key?.startsWith('tps'))).toEqual(['tps'])
  })

  it('draws a series with only one recorded sample as a dot', async () => {
    const points = Array.from({ length: 15 }, (_, i) => ({ ...samplePoint(String(i).padStart(2, '0'), 100, 0), tps: i === 8 ? 20 : Number.NaN }))
    await act(async () => {
      root.render(<SynchronizedTimeline data={points} />)
    })
    const lines = Array.from(container.querySelectorAll('[data-lane="throughput"] [data-testid="mock-line"]')).filter(line => line.getAttribute('data-key')?.startsWith('tps'))
    expect(lines.map(line => line.getAttribute('data-dot'))).toEqual(['true'])
  })

  it('raises the start thumb where the thumbs meet in the right half', async () => {
    await act(async () => {
      root.render(<SynchronizedTimeline data={[0, 1, 2, 3, 4].map(i => samplePoint(String(i).padStart(2, '0'), 100, 0))} />)
    })
    const start = container.querySelector('[aria-label="Timeline window start"]') as HTMLInputElement
    const end = container.querySelector('[aria-label="Timeline window end"]') as HTMLInputElement
    for (const [input, value] of [[start, '3'], [end, '3']] as const) {
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value)
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }
    expect(start.hasAttribute('data-raised')).toBe(true)
    for (const [input, value] of [[start, '1'], [end, '1']] as const) {
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value)
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }
    expect(start.hasAttribute('data-raised')).toBe(false)
  })

  it('provides named bounded keyboard sliders and applies their window to every lane', async () => {
    await act(async () => {
      root.render(
        <SynchronizedTimeline
          data={[samplePoint('00', 100, 0), samplePoint('01', 100, 0), samplePoint('02', 100, 0), samplePoint('03', 100, 0)]}
        />,
      )
    })

    const start = container.querySelector('[aria-label="Timeline window start"]') as HTMLInputElement
    const end = container.querySelector('[aria-label="Timeline window end"]') as HTMLInputElement
    expect(start.min).toBe('0')
    expect(end.max).toBe('3')
    expect(start.getAttribute('aria-valuetext')).toBe('0:00')
    for (const [input, value] of [[start, '1'], [end, '2']] as const) {
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value)
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }
    expect(start.getAttribute('aria-valuetext')).toBe('0:01')
    // Both thumbs share one track; a thumb stops at the other.
    expect(start.closest('.run-report-timeline-window-range')).toBe(end.closest('.run-report-timeline-window-range'))
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(start, '3')
      start.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(start.value).toBe('2')
    expect(end.value).toBe('2')
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(start, '1')
      start.dispatchEvent(new Event('input', { bubbles: true }))
    })

    const charts = Array.from(container.querySelectorAll('[data-testid="mock-chart"]'))
    expect(charts.every(chart => chart.getAttribute('data-length') === '2')).toBe(true)
    await act(async () => button('Graphs').click())
    await act(async () => checkbox('P99 response time').click())
    const addedChart = container.querySelector('[data-lane="p99"] [data-testid="mock-chart"]')
    expect(addedChart?.getAttribute('data-length')).toBe('2')
    expect(addedChart?.getAttribute('data-sync-id')).toBe('metrics')
  })

  const button = (text: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(item => item.textContent?.startsWith(text))!
  const checkbox = (label: string) => container.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`)!
  const inputValue = async (input: HTMLInputElement, value: string) => {
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value)
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }
  const selectTransactions = async () => {
    await act(async () => button('Transactions').click())
    await act(async () => {
      const select = container.querySelector<HTMLSelectElement>('.run-report-timeline-picker select')!
      select.value = 'selected'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
  }

  it('offers a searchable graph catalog, enforces six graphs, and permits removal at the limit', async () => {
    await act(async () => {
      root.render(<SynchronizedTimeline data={[samplePoint('00', 100, 0), samplePoint('01', 100, 0)]} />)
    })
    await act(async () => button('Graphs').click())
    // 24 graphs plus the Device group's UI time, CPU and memory (MP4.2).
    expect(container.querySelectorAll('input[type="checkbox"]')).toHaveLength(27)
    expect(checkbox('CPU Usage').disabled).toBe(true)
    expect(checkbox('Device CPU').disabled).toBe(true)
    await act(async () => checkbox('P50 response time').click())
    await act(async () => checkbox('P99 response time').click())
    expect(container.querySelectorAll('[data-testid="mock-chart"]')).toHaveLength(6)
    expect(checkbox('P90 response time').disabled).toBe(true)
    expect(checkbox('VUsers').disabled).toBe(false)
    expect(container.textContent).toContain('Remove a graph to add another.')
    await act(async () => checkbox('VUsers').click())
    expect(checkbox('P90 response time').disabled).toBe(false)
    await inputValue(container.querySelector('input[type="search"]')!, 'p90')
    expect(container.querySelectorAll('input[type="checkbox"]')).toHaveLength(1)
    await act(async () => checkbox('P90 response time').click())
    expect(container.querySelector('[data-lane="p90"] [data-key="p90"]')).not.toBeNull()
    await act(async () => button('Restore defaults').click())
    expect(container.querySelectorAll('[data-testid="mock-chart"]')).toHaveLength(4)
    await inputValue(container.querySelector('input[type="search"]')!, 'not-a-graph')
    expect(container.textContent).toContain('No graphs match your search.')
  })

  it('filters performance to selected transactions, preserving choices across search and leaving load whole-run', async () => {
    await act(async () => root.render(<SynchronizedTimeline data={[samplePoint('00', 700, 8), samplePoint('01', 100, 0)]} goalConfig={{ p95_latency_ms: 500, max_error_pct: 5 }} showBaseline />))
    const transactionLines = () => Array.from(container.querySelectorAll('[data-testid="mock-line"]')).filter(line => line.getAttribute('data-key')?.startsWith('transaction:'))
    expect(transactionLines()).toHaveLength(0)
    await selectTransactions()
    expect(container.textContent).toContain('No transactions selected.')
    await inputValue(container.querySelector('input[type="search"]')!, 'check')
    const choices = container.querySelector('[aria-label="Transaction selection"]')!
    expect(choices.textContent).toContain('Checkout')
    expect(choices.textContent).not.toContain('Search')
    await act(async () => choices.querySelector<HTMLInputElement>('input')!.click())
    expect(transactionLines()).toHaveLength(3)
    expect(transactionLines().every(line => line.getAttribute('data-key')?.includes('Checkout'))).toBe(true)
    expect(container.querySelector('[data-key="tps"]')).toBeNull()
    expect(container.querySelector('[data-key="avgMs"]')).toBeNull()
    expect(container.querySelector('[data-key="baselineTps"]')).toBeNull()
    expect(container.querySelectorAll('[data-testid="mock-reference-area"], [data-testid="mock-reference-line"]')).toHaveLength(0)
    expect(container.querySelector('[data-key="vusers"]')).not.toBeNull()
    await inputValue(container.querySelector('input[type="search"]')!, 'search')
    expect(transactionLines()).toHaveLength(3) // Searching options does not change the applied filter.
    await act(async () => button('Transactions').click())
    expect(container.textContent).toContain('Showing only: Checkout.')
    expect(Array.from(container.querySelectorAll('[data-testid="mock-chart"]')).every(chart => chart.getAttribute('data-sync-id') === 'metrics')).toBe(true)
    await act(async () => button('Transactions').click())
    await act(async () => button('Clear selection').click())
    expect(transactionLines()).toHaveLength(0)
    await act(async () => {
      const select = container.querySelector<HTMLSelectElement>('.run-report-timeline-picker select')!
      select.value = 'all'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('[data-key="tps"]')).not.toBeNull()
    expect(container.querySelector('[data-key="baselineTps"]')).not.toBeNull()
  })

  it('limits transaction series, while keeping checked transactions removable', async () => {
    const point = samplePoint('00', 100, 0)
    for (let index = 0; index < 20; index++) point[transactionChartSeriesKey(`Tx ${index}`, 'tps')] = index
    await act(async () => root.render(<SynchronizedTimeline data={[point]} />))
    await selectTransactions()
    const inputs = Array.from(container.querySelectorAll<HTMLInputElement>('[aria-label="Transaction selection"] input'))
    for (const input of inputs.slice(0, 12)) await act(async () => input.click())
    expect(inputs[12].disabled).toBe(true)
    expect(inputs[0].disabled).toBe(false)
    await act(async () => inputs[0].click())
    expect(inputs[12].disabled).toBe(false)
  })

  it('uses transaction-specific percentile availability instead of the whole-run percentile', async () => {
    const point = samplePoint('00', 100, 0)
    point[transactionChartSeriesKey('Search', 'p99')] = 140
    await act(async () => root.render(<SynchronizedTimeline data={[point]} />))
    await selectTransactions()
    const choices = container.querySelector('[aria-label="Transaction selection"]')!
    await act(async () => choices.querySelector<HTMLInputElement>('input')!.click()) // Checkout has no P99.
    await act(async () => button('Graphs').click())
    expect(checkbox('P99 response time').disabled).toBe(true)
    await act(async () => button('Transactions').click())
    const searchChoice = Array.from(container.querySelectorAll<HTMLLabelElement>('[aria-label="Transaction selection"] label')).find(label => label.textContent === 'Search')!
    await act(async () => searchChoice.querySelector<HTMLInputElement>('input')!.click())
    await act(async () => button('Graphs').click())
    expect(checkbox('P99 response time').disabled).toBe(false)
    await act(async () => checkbox('P99 response time').click())
    const lines = Array.from(container.querySelectorAll('[data-lane="p99"] [data-testid="mock-line"]'))
    expect(lines.map(line => line.getAttribute('data-key'))).toEqual([transactionChartSeriesKey('Search', 'p99')])
  })

  it('explains unavailable transaction evidence and resource metrics without inventing values', async () => {
    const point = { time: '00', vusers: 0, tps: 0, avgMs: 0, errorPct: 0, p50: 0, p90: 0, p99: 0, cpuProcess: 0, memProcess: Number.NaN }
    await act(async () => root.render(<SynchronizedTimeline data={[point]} />))
    await act(async () => button('Transactions').click())
    expect(container.textContent).toContain('no recorded transaction-level timeline data')
    expect(container.querySelector<HTMLOptionElement>('option[value="selected"]')?.disabled).toBe(true)
    await act(async () => button('Graphs').click())
    expect(checkbox('CPU Usage').disabled).toBe(false)
    expect(checkbox('Memory').disabled).toBe(true)
    await act(async () => checkbox('CPU Usage').click())
    expect(container.querySelector('[data-key="cpuProcess"]')).not.toBeNull()
    expect(container.querySelector('[data-key="cpuFree"]')).toBeNull()
    for (const input of Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]:checked'))) await act(async () => input.click())
    expect(container.textContent).toContain('No graphs selected.')
  })
  it('applies relative and local clock time ranges to every lane, validates bounds, and resets', async () => {
    await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={[0, 1, 2, 3].map(i => samplePoint(String(i).padStart(2, '0'), 100, 0))} />))
    const form = container.querySelector('form')!
    const [start, end] = Array.from(form.querySelectorAll<HTMLInputElement>('input'))
    const apply = async () => act(async () => { form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
    await inputValue(start, '1s')
    await inputValue(end, '00:02')
    await apply()
    expect(Array.from(container.querySelectorAll('[data-testid="mock-chart"]')).every(chart => chart.getAttribute('data-length') === '2')).toBe(true)
    await inputValue(end, '9s')
    await apply()
    expect(form.querySelector('[role="alert"]')).not.toBeNull()
    expect((container.querySelector('[aria-label="Timeline window end"]') as HTMLInputElement).value).toBe('2')
    await act(async () => { const mode = form.querySelector('select')!; mode.value = 'clock'; mode.dispatchEvent(new Event('change', { bubbles: true })) })
    // Clock time is the viewer's: a bare time is local, on the run's local
    // date; an ISO timestamp names its own zone. The hint keeps the UTC range.
    expect(form.querySelector('select')!.selectedOptions[0].textContent).toBe('Clock time (local)')
    expect(form.textContent).toContain('Recorded range in UTC: 2026-05-12T20:00:00.000Z – 2026-05-12T20:00:03.000Z.')
    const local = new Date('2026-05-12T20:00:02Z')
    const pad = (value: number) => String(value).padStart(2, '0')
    await inputValue(start, `${pad(local.getHours())}:${pad(local.getMinutes())}:${pad(local.getSeconds())}`)
    await inputValue(end, '2026-05-12T20:00:03Z')
    await apply()
    expect((container.querySelector('[aria-label="Timeline window start"]') as HTMLInputElement).value).toBe('2')
    expect((container.querySelector('[aria-label="Timeline window end"]') as HTMLInputElement).value).toBe('3')
    await act(async () => button('Reset zoom').click())
    expect(Array.from(container.querySelectorAll('[data-testid="mock-chart"]')).every(chart => chart.getAttribute('data-length') === '4')).toBe(true)
    // The drafts are local timestamps with their offset, each one instant.
    const localTimestamp = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}[+-]\d{2}:\d{2}$/
    expect(start.value).toMatch(localTimestamp)
    expect(Date.parse(start.value)).toBe(Date.parse('2026-05-12T20:00:00.000Z'))
    expect(Date.parse(end.value)).toBe(Date.parse('2026-05-12T20:00:03.000Z'))
    await inputValue(end, 'invalid draft')
    await inputValue(container.querySelector('[aria-label="Timeline window start"]')!, '1')
    expect(Date.parse(start.value)).toBe(Date.parse('2026-05-12T20:00:01.000Z'))
    expect(end.value).toMatch(localTimestamp)
    expect(Date.parse(end.value)).toBe(Date.parse('2026-05-12T20:00:03.000Z'))
  })

  it('bounds large histories at display resolution and restores detail when zoomed', async () => {
    const data = Array.from({ length: 10000 }, (_, i) => ({ ...samplePoint('00', 100, 0), time: String(i), timestampMs: Date.parse('2026-05-12T20:00:00Z') + i * 1000 }))
    await act(async () => root.render(<SynchronizedTimeline data={data} />))
    expect(Array.from(container.querySelectorAll('[data-testid="mock-chart"]')).every(chart => Number(chart.getAttribute('data-length')) <= 1200)).toBe(true)
    await inputValue(container.querySelector('[aria-label="Timeline window end"]')!, '10')
    expect(Array.from(container.querySelectorAll('[data-testid="mock-chart"]')).every(chart => chart.getAttribute('data-length') === '11')).toBe(true)
  })

  it('keeps annotations, SLA bands and root-cause overlays at distinct timestamps when labels repeat', async () => {
    const data = [0, 1, 2, 3].map(i => ({ ...samplePoint(String(i).padStart(2, '0'), i < 2 ? 700 : 100, 0), time: 'Repeated clock label' }))
    await act(async () => root.render(<SynchronizedTimeline data={data} goalConfig={{ p95_latency_ms: 500 }}
      annotations={[{ id: 'note', label: 'First observation', timestamp: new Date(data[0].timestampMs!).toISOString() }]}
      overlays={[{ id: 'span', kind: 'anomaly', label: 'Early anomaly', start: data[0].timestampMs!, end: data[1].timestampMs!, tone: 'danger' }]} />))
    const spans = Array.from(container.querySelectorAll('[data-lane="latency"] [data-testid="mock-reference-area"]'))
    expect(spans.map(area => [area.getAttribute('data-x1'), area.getAttribute('data-x2')])).toEqual([
      [String(data[0].timestampMs), String(data[1].timestampMs)],
      [String(data[1].timestampMs), String(data[2].timestampMs)],
    ])
    const marker = container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-x]')!
    expect(marker.getAttribute('data-x')).toBe(String(data[0].timestampMs))
  })

  it('supports a zero relative start when interval evidence starts after the run', async () => {
    await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={[1, 2, 3].map(i => samplePoint(String(i).padStart(2, '0'), 100, 0))} />))
    const form = container.querySelector('form')!
    const [start, end] = Array.from(form.querySelectorAll<HTMLInputElement>('input'))
    await inputValue(start, '0')
    await inputValue(end, '2s')
    await act(async () => { form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
    expect(form.querySelector('[role="alert"]')).toBeNull()
    expect((container.querySelector('[aria-label="Timeline window start"]') as HTMLInputElement).value).toBe('0')
    expect((container.querySelector('[aria-label="Timeline window end"]') as HTMLInputElement).value).toBe('1')
    expect(start.value).toBe('1s')
    expect(end.value).toBe('2s')
  })

  it('names the relative origin accurately when the run start is unknown and clears drafts when switching modes', async () => {
    await act(async () => root.render(<SynchronizedTimeline data={[samplePoint('00', 100, 0), samplePoint('01', 100, 0)]} />))
    const form = container.querySelector('form')!
    expect(form.textContent).toContain('Relative to first sample')
    const [start, end] = Array.from(form.querySelectorAll<HTMLInputElement>('input'))
    await inputValue(start, 'invalid draft')
    await act(async () => { form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
    expect(form.querySelector('[role="alert"]')).not.toBeNull()
    const mode = form.querySelector('select')!
    for (const value of ['clock', 'relative']) {
      await act(async () => { mode.value = value; mode.dispatchEvent(new Event('change', { bubbles: true })) })
    }
    expect(start.value).toBe('0s')
    expect(end.value).toBe('1s')
    expect(form.querySelector('[role="alert"]')).toBeNull()
  })

  it('keeps legacy history usable with a run start but missing sample timestamps', async () => {
    const data = [samplePoint('00', 100, 0), { ...samplePoint('01', 100, 0), timestampMs: undefined }]
    await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={data} />))
    expect(container.querySelector('form')).toBeNull()
    expect(container.querySelector('[aria-label="Timeline window start"]')).not.toBeNull()
    expect(container.querySelectorAll('[data-testid="mock-chart"]')).toHaveLength(4)
  })

  it('auto-includes SLA Misses lane with breach budget and draws single-transaction target line on latency', async () => {
    const slaKey = transactionChartSeriesKey('Checkout', 'slaMissPct')
    const avgKey = transactionChartSeriesKey('Checkout', 'avgMs')
    const data: MetricsHistoryPoint[] = [
      { ...samplePoint('00', 100, 0), slaEligible: 10, slaMissed: 1, slaMissPct: 10, [transactionChartSeriesKey('Checkout', 'slaEligible')]: 10, [transactionChartSeriesKey('Checkout', 'slaMissed')]: 1, [slaKey]: 10, [avgKey]: 100 },
      { ...samplePoint('01', 200, 0), slaEligible: 10, slaMissed: 2, slaMissPct: 20, [transactionChartSeriesKey('Checkout', 'slaEligible')]: 10, [transactionChartSeriesKey('Checkout', 'slaMissed')]: 2, [slaKey]: 20, [avgKey]: 200 },
    ]
    await act(async () => {
      root.render(
        <SynchronizedTimeline
          data={data}
          slaPoliciesByGroup={{
            buyers: {
              default_required_met_pct: 95,
              transactions: { Checkout: { name: 'Checkout', threshold_ms: 500, required_met_pct: 95, threshold_source: 'script' } },
            },
          }}
        />,
      )
    })
    const slaLane = container.querySelector('[data-lane="slaMisses"]')
    expect(slaLane).not.toBeNull()
    expect(slaLane?.querySelector('[data-testid="mock-reference-line"][data-y="5"]')).not.toBeNull()

    await selectTransactions()
    const checkoutInput = Array.from(container.querySelectorAll<HTMLLabelElement>('[aria-label="Transaction selection"] label'))
      .find(label => label.textContent?.trim() === 'Checkout')
      ?.querySelector<HTMLInputElement>('input')
    expect(checkoutInput).toBeTruthy()
    await act(async () => checkoutInput!.click())
    expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="500"]')).not.toBeNull()
  })

  describe('time rule', () => {
    const runStart = Date.parse('2026-05-12T20:00:00Z')
    // Samples at the run start and 65 s into it.
    const data = () => [samplePoint('00', 100, 0), { ...samplePoint('00', 100, 0), time: 'later', timestampMs: runStart + 65_000 }]
    const axis = (lane = 'throughput') => container.querySelector(`[data-lane="${lane}"] [data-testid="mock-x-axis"]`)?.textContent
    const timeAxis = (label: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Time axis"] button')).find(item => item.textContent?.startsWith(label))!
    const clockTime = (timestamp: number) => new Date(timestamp).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit', second: '2-digit' })
    const blobText = (blob: Blob) => new Promise<string>(resolve => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result))
      reader.readAsText(blob)
    })
    const exported = async (label: string) => {
      probe.downloads = []
      await act(async () => container.querySelector<HTMLButtonElement>(`[aria-label="${label}"]`)!.click())
      expect(probe.downloads).toHaveLength(1)
      return blobText(probe.downloads[0].blob)
    }

    it('shows elapsed time from the run start on every axis by default', async () => {
      await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={data()} />))
      for (const lane of ['vusers', 'throughput', 'latency', 'errors']) expect(axis(lane)).toBe('0:00 | 1:05')
      expect(timeAxis('Elapsed time').getAttribute('aria-pressed')).toBe('true')
      expect(timeAxis('Clock time').getAttribute('aria-pressed')).toBe('false')
      // The window's ends read as the axis does.
      expect(container.querySelector('.run-report-timeline-window-labels')?.textContent).toBe('Window start: 0:00Window end: 1:05')
      expect(container.querySelector('[aria-label="Timeline window end"]')?.getAttribute('aria-valuetext')).toBe('1:05')
    })

    it('switches the axis to the viewer\'s clock time, naming the zone once on the control', async () => {
      await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={data()} />))
      const zone = new Intl.DateTimeFormat(undefined, { timeZoneName: 'short' }).formatToParts(new Date(runStart)).find(part => part.type === 'timeZoneName')?.value
      expect(timeAxis('Clock time').textContent).toBe(`Clock time (${zone})`)
      await act(async () => timeAxis('Clock time').click())
      expect(timeAxis('Clock time').getAttribute('aria-pressed')).toBe('true')
      expect(axis()).toBe(`${clockTime(runStart)} | ${clockTime(runStart + 65_000)}`)
      expect(axis()).not.toContain(String(zone))
      expect(container.querySelector('[aria-label="Timeline window end"]')?.getAttribute('aria-valuetext')).toBe(clockTime(runStart + 65_000))
      await act(async () => timeAxis('Elapsed time').click())
      expect(axis()).toBe('0:00 | 1:05')
    })

    it('carries elapsed time and the UTC instant on hover and in CSV, whichever the axis shows', async () => {
      probe.hover = runStart + 65_000
      await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" runId="run-1" data={data()} />))
      const hover = () => container.querySelector('[data-lane="throughput"] [data-testid="mock-tooltip"]')?.textContent
      expect(hover()).toBe('1:05 elapsed · 2026-05-12T20:01:05.000Z')
      const rows = (csv: string) => csv.replace(/^\uFEFF/, '').trim().split('\r\n')
      const elapsedCsv = rows(await exported('Export Throughput data as CSV'))
      expect(elapsedCsv[0].startsWith('"Elapsed seconds from run start","UTC timestamp","Throughput (/s) [tps]","Throughput target (/s) [targetTps]"')).toBe(true)
      expect(elapsedCsv[1].startsWith('"0","2026-05-12T20:00:00.000Z","20","18"')).toBe(true)
      expect(elapsedCsv[2].startsWith('"65","2026-05-12T20:01:05.000Z","20","18"')).toBe(true)
      expect(elapsedCsv[0]).toContain('"time_axis"')
      expect(elapsedCsv[1]).toContain('"elapsed time from run start","2026-05-12T20:00:00.000Z"')
      await act(async () => timeAxis('Clock time').click())
      expect(hover()).toBe('1:05 elapsed · 2026-05-12T20:01:05.000Z')
      const clockCsv = rows(await exported('Export Throughput data as CSV'))
      expect(clockCsv[2].startsWith('"65","2026-05-12T20:01:05.000Z","20","18"')).toBe(true)
      expect(clockCsv[1]).toContain('clock time in the viewer')
    })

    it('says in an exported SVG what the axis counts and from which UTC instant', async () => {
      await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={data()} />))
      const svg = await exported('Export Throughput image as SVG')
      expect(svg).toContain('elapsed time from run start')
      expect(svg).toContain('2026-05-12T20:00:00.000Z')
    })

    it('counts from the first sample when the run start is unknown', async () => {
      probe.hover = runStart + 65_000
      await act(async () => root.render(<SynchronizedTimeline data={data()} />))
      expect(axis()).toBe('0:00 | 1:05')
      expect(timeAxis('Elapsed time').title).toBe('Time since first sample')
      expect((await exported('Export Throughput data as CSV')).replace(/^\uFEFF/, '').startsWith('"Elapsed seconds from first sample","UTC timestamp"')).toBe(true)
    })

    it('keeps a history without timestamps on its recorded labels', async () => {
      const untimed = [{ ...samplePoint('00', 100, 0), timestampMs: undefined }, { ...samplePoint('01', 100, 0), timestampMs: undefined }]
      await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={untimed} />))
      expect(container.querySelector('[aria-label="Time axis"]')).toBeNull()
      expect(axis()).toBe('')
      expect(container.querySelector('[aria-label="Timeline window start"]')?.getAttribute('aria-valuetext')).toBe('00')
      expect((await exported('Export Throughput data as CSV')).replace(/^\uFEFF/, '').startsWith('"Run time","UTC timestamp (when retained)"')).toBe(true)
    })
  })

  describe('view state', () => {
    const points = () => [0, 1, 2, 3, 4].map(i => samplePoint(String(i).padStart(2, '0'), 100, 0))
    const lanes = () => Array.from(container.querySelectorAll('[data-lane]')).map(lane => lane.getAttribute('data-lane'))
    const windowValues = () => ['start', 'end'].map(end => container.querySelector<HTMLInputElement>(`[aria-label="Timeline window ${end}"]`)!.value)
    const chartLengths = () => Array.from(new Set(Array.from(container.querySelectorAll('[data-testid="mock-chart"]')).map(chart => chart.getAttribute('data-length'))))

    // The owner holds the view state, applies each reported change and hands it back.
    const applied = (current: ReportViewState, change: ReportViewState) => {
      const next = { ...current, ...change }
      for (const key of Object.keys(next) as (keyof ReportViewState)[]) if (next[key] === undefined) delete next[key]
      return next
    }
    let setView: (next: ReportViewState) => void
    let heldView: ReportViewState
    function Held({ initial, onChange, ...props }: { initial: ReportViewState; onChange: (change: ReportViewState) => void } & ComponentProps<typeof SynchronizedTimeline>) {
      const [view, update] = useState(initial)
      setView = update
      heldView = view
      return <SynchronizedTimeline {...props} viewState={view} onViewStateChange={change => { onChange(change); update(current => applied(current, change)) }} />
    }

    it('restores graphs, transaction scope and zoom from the view state without reporting a change', async () => {
      const onChange = vi.fn()
      await act(async () => root.render(
        <Held startedAt="2026-05-12T20:00:00Z" data={points()} onChange={onChange}
          initial={{ graphs: ['vusers', 'p99', 'not-a-graph'], tx: ['Checkout', 'Retired transaction'], txOnly: true, from: 1000, to: 3000 }} />,
      ))
      expect(lanes()).toEqual(['vusers', 'p99'])
      expect(button('Graphs').textContent).toContain('2 / 6')
      expect(windowValues()).toEqual(['1', '3'])
      expect(chartLengths()).toEqual(['3'])
      // A name the run does not have is not shown, and nothing is invented for it.
      expect(container.textContent).toContain('Showing only: Checkout. VUsers, resources, and diagnostics show the whole run.')
      expect(container.querySelector('[data-lane="p99"] [data-testid="mock-line"]')).toBeNull()
      expect(button('Reset zoom')).toBeTruthy()
      expect(onChange).not.toHaveBeenCalled()
    })

    it('places the zoom window once the history that locates it has loaded', async () => {
      const onChange = vi.fn()
      const page = (data: MetricsHistoryPoint[], loading: boolean) => <Held startedAt="2026-05-12T20:00:00Z" data={data} loading={loading} onChange={onChange} initial={{ from: 2000, to: 4000 }} />
      await act(async () => root.render(page([], true)))
      await act(async () => root.render(page(points(), false)))
      expect(windowValues()).toEqual(['2', '4'])
      expect(chartLengths()).toEqual(['3'])
      expect(onChange).not.toHaveBeenCalled()
    })

    it('places a linked zoom window on the whole history, not on the part that arrived first', async () => {
      // Summary samples arrive before the resource samples that interleave
      // with them: the same window is other sample indices once both are in.
      const onChange = vi.fn()
      const whole = points()
      const summaryOnly = [whole[0], whole[2], whole[4]]
      const page = (data: MetricsHistoryPoint[], loading: boolean) => <Held startedAt="2026-05-12T20:00:00Z" data={data} loading={loading} onChange={onChange} initial={{ from: 2000, to: 4000 }} />
      await act(async () => root.render(page(summaryOnly, true)))
      await act(async () => root.render(page(whole, true)))
      await act(async () => root.render(page(whole, false)))
      expect(windowValues()).toEqual(['2', '4'])
      expect(chartLengths()).toEqual(['3'])
      // The next nudge reports the window the reader sees.
      await inputValue(container.querySelector('[aria-label="Timeline window start"]')!, '3')
      expect(onChange.mock.calls).toStrictEqual([[{ from: 3000, to: 4000 }]])
    })

    it('keeps the window on the same moments when the history gains rows after it was placed', async () => {
      const onChange = vi.fn()
      const whole = points()
      const page = (data: MetricsHistoryPoint[], viewState: ReportViewState) => <SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={data} viewState={viewState} onViewStateChange={onChange} />
      // A linked window, placed on a history that then gains the rows between.
      const linked = { from: 2000, to: 4000 }
      await act(async () => root.render(page([whole[0], whole[2], whole[4]], linked)))
      expect(windowValues()).toEqual(['1', '2'])
      await act(async () => root.render(page(whole, linked)))
      expect(windowValues()).toEqual(['2', '4'])
      expect(chartLengths()).toEqual(['3'])
      // The reader's own window, likewise: 1 s to 3 s, before and after the rows change.
      await inputValue(container.querySelector('[aria-label="Timeline window start"]')!, '1')
      await inputValue(container.querySelector('[aria-label="Timeline window end"]')!, '3')
      expect(onChange.mock.lastCall).toStrictEqual([{ from: 1000, to: 3000 }])
      await act(async () => root.render(page([whole[0], whole[1], whole[3], whole[4]], linked)))
      expect(windowValues()).toEqual(['1', '2'])
      expect(onChange).toHaveBeenCalledTimes(2)
    })

    it('takes up an edited address after a drag went out and came back to where it started', async () => {
      const onChange = vi.fn()
      const data = points()
      const page = (viewState: ReportViewState) => <SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={data} viewState={viewState} onViewStateChange={onChange} />
      const initial = {}
      await act(async () => root.render(page(initial)))
      // Out to 1 s – 4 s and back to the whole run before the address was written:
      // the view state never changes, so nothing comes back.
      await inputValue(container.querySelector('[aria-label="Timeline window start"]')!, '1')
      await inputValue(container.querySelector('[aria-label="Timeline window start"]')!, '0')
      expect(onChange.mock.calls).toStrictEqual([[{ from: 1000, to: 4000 }], [{ from: undefined, to: undefined }]])
      expect(windowValues()).toEqual(['0', '4'])
      // The address is later edited to the window the drag passed through.
      await act(async () => root.render(page({ from: 1000, to: 4000 })))
      expect(windowValues()).toEqual(['1', '4'])
    })

    it('rounds a hovered rate as the tables do, so a small one is not zero', async () => {
      const hovered = (lane: string) => container.querySelector(`[data-lane="${lane}"] [data-testid="mock-tooltip-value"]`)?.textContent
      const local = (value: number, digits: number) => value.toLocaleString(undefined, { minimumFractionDigits: digits, maximumFractionDigits: digits })
      const page = <SynchronizedTimeline data={points()} />
      probe.value = 0.04
      await act(async () => root.render(page))
      expect(hovered('throughput')).toBe(`${local(0.04, 2)} /s`)
      // The other lanes keep their own rounding.
      expect(hovered('latency')).toBe('0.0 ms')
      expect(hovered('errors')).toBe('0.04 %')
      probe.value = 0.004
      await act(async () => root.render(<SynchronizedTimeline key="tiny" data={points()} />))
      expect(hovered('throughput')).toBe(`<${local(0.01, 2)} /s`)
      probe.value = 59.14
      await act(async () => root.render(<SynchronizedTimeline key="large" data={points()} />))
      expect(hovered('throughput')).toBe(`${local(59.1, 1)} /s`)
    })

    it('keeps the selected transactions in the order they are listed, whatever order they were chosen in', async () => {
      const onChange = vi.fn()
      await act(async () => root.render(<Held data={points()} onChange={onChange} initial={{}} />))
      await selectTransactions()
      const choices = () => Array.from(container.querySelectorAll<HTMLLabelElement>('[aria-label="Transaction selection"] label'))
      const listed = choices().map(label => label.textContent?.trim())
      expect(listed).toEqual(['Checkout', 'Search'])
      // Chosen last-listed first.
      for (const name of [...listed].reverse()) await act(async () => choices().find(label => label.textContent?.trim() === name)!.querySelector('input')!.click())
      expect(onChange.mock.lastCall).toStrictEqual([{ tx: ['Checkout', 'Search'] }])
      expect(heldView.tx).toEqual(listed)
      expect(container.querySelector('.run-report-timeline-scope')?.textContent).toContain('Showing only: Checkout, Search.')
    })

    it('says how many selected transactions a link carries when their names outgrow an address', async () => {
      const names = Array.from({ length: 6 }, (_, index) => `Transaction ${index + 1} ${'x'.repeat(300)}`)
      const point = samplePoint('00', 100, 0)
      for (const name of names) point[transactionChartSeriesKey(name, 'tps')] = 1
      const next = { ...point, time: '01', timestampMs: point.timestampMs! + 1000 }
      await act(async () => root.render(<Held data={[point, next]} onChange={vi.fn()} initial={{ tx: names, txOnly: true }} />))
      const scope = () => container.querySelector('.run-report-timeline-scope')?.textContent || ''
      expect(scope()).toContain('Showing only: Transaction 1 ')
      expect(scope()).toContain('A link to this view carries the first 4 of them: the names are longer than an address can hold.')
      // A selection that fits says nothing.
      await act(async () => setView({ tx: names.slice(0, 4), txOnly: true }))
      expect(scope()).toContain('Showing only: Transaction 1 ')
      expect(scope()).not.toContain('A link to this view')
      // Nor does a timeline whose choices are not shared.
      await act(async () => root.render(<SynchronizedTimeline key="local" data={[point, next]} />))
      await selectTransactions()
      for (const input of Array.from(container.querySelectorAll<HTMLInputElement>('[aria-label="Transaction selection"] input'))) await act(async () => input.click())
      expect(scope()).toContain('Showing only: ')
      expect(scope()).not.toContain('A link to this view')
    })

    it('reports the keys each change touched, the zoom window in milliseconds from the run start', async () => {
      const onChange = vi.fn()
      // A key the timeline does not own is the owner's to keep.
      await act(async () => root.render(<Held startedAt="2026-05-12T20:00:00Z" data={points()} onChange={onChange} initial={{ stage: true }} />))
      expect(lanes()).toEqual(['vusers', 'throughput', 'latency', 'errors'])

      await inputValue(container.querySelector('[aria-label="Timeline window start"]')!, '1')
      expect(onChange.mock.lastCall).toStrictEqual([{ from: 1000, to: 4000 }])
      await inputValue(container.querySelector('[aria-label="Timeline window end"]')!, '3')
      expect(onChange.mock.lastCall).toStrictEqual([{ from: 1000, to: 3000 }])
      expect(chartLengths()).toEqual(['3'])

      await act(async () => button('Graphs').click())
      await act(async () => checkbox('P99 response time').click())
      await act(async () => checkbox('VUsers').click())
      // Graphs are named in catalog order, whatever order they were chosen in.
      expect(onChange.mock.lastCall).toStrictEqual([{ graphs: ['throughput', 'latency', 'errors', 'p99'] }])
      expect(lanes()).toEqual(['throughput', 'latency', 'errors', 'p99'])

      await selectTransactions()
      expect(onChange.mock.lastCall).toStrictEqual([{ txOnly: true }])
      await act(async () => container.querySelector<HTMLInputElement>('[aria-label="Transaction selection"] input')!.click())
      expect(onChange.mock.lastCall).toStrictEqual([{ tx: ['Checkout'] }])
      expect(heldView).toStrictEqual({ stage: true, from: 1000, to: 3000, graphs: ['throughput', 'latency', 'errors', 'p99'], txOnly: true, tx: ['Checkout'] })

      // A default is reported as the key's absence: the default view is an empty one.
      await act(async () => button('Clear selection').click())
      expect(onChange.mock.lastCall).toStrictEqual([{ tx: undefined }])
      await act(async () => {
        const select = container.querySelector<HTMLSelectElement>('.run-report-timeline-picker select')!
        select.value = 'all'
        select.dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(onChange.mock.lastCall).toStrictEqual([{ txOnly: undefined }])
      await act(async () => button('Graphs').click())
      await act(async () => button('Restore defaults').click())
      expect(onChange.mock.lastCall).toStrictEqual([{ graphs: undefined }])
      await act(async () => button('Reset zoom').click())
      expect(onChange.mock.lastCall).toStrictEqual([{ from: undefined, to: undefined }])
      expect(heldView).toStrictEqual({ stage: true })
      expect(lanes()).toEqual(['vusers', 'throughput', 'latency', 'errors'])
      expect(windowValues()).toEqual(['0', '4'])
    })

    it('draws a zoom drag itself, and is not pulled back by its own earlier report', async () => {
      // The owner here takes a zoom step up only later, as the report page does.
      const onChange = vi.fn()
      const data = points()
      const page = (viewState: ReportViewState, history = data) => <SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={history} viewState={viewState} onViewStateChange={onChange} />
      const initial = {}
      await act(async () => root.render(page(initial)))
      await inputValue(container.querySelector('[aria-label="Timeline window start"]')!, '1')
      await inputValue(container.querySelector('[aria-label="Timeline window start"]')!, '2')
      expect(onChange.mock.calls).toStrictEqual([[{ from: 1000, to: 4000 }], [{ from: 2000, to: 4000 }]])
      expect(windowValues()).toEqual(['2', '4'])
      expect(chartLengths()).toEqual(['3'])
      // New history for the same run (a baseline arriving) leaves the window alone.
      await act(async () => root.render(page(initial, [...data])))
      expect(windowValues()).toEqual(['2', '4'])
      // The first step comes back while the drag has moved on; then the last one.
      await act(async () => root.render(page({ from: 1000, to: 4000 })))
      expect(windowValues()).toEqual(['2', '4'])
      await act(async () => root.render(page({ from: 2000, to: 4000 })))
      expect(windowValues()).toEqual(['2', '4'])
      // Once the view state has caught up, a window it names is an opened link, even one seen before.
      await act(async () => root.render(page({ from: 1000, to: 4000 })))
      expect(windowValues()).toEqual(['1', '4'])
      expect(onChange).toHaveBeenCalledTimes(2)
    })

    it('follows the view state when the page changes it, and drops a window the run does not cover', async () => {
      const onChange = vi.fn()
      await act(async () => root.render(<Held startedAt="2026-05-12T20:00:00Z" data={points()} onChange={onChange} initial={{ from: 1000, to: 3000 }} />))
      expect(windowValues()).toEqual(['1', '3'])
      await act(async () => setView({ graphs: [], from: 0, to: 2000 }))
      expect(windowValues()).toEqual(['0', '2'])
      expect(container.textContent).toContain('No graphs selected.')
      // A window that runs past the recorded range is clamped to it; one that misses it is the whole run.
      await act(async () => setView({ from: 3000, to: 900_000 }))
      expect(windowValues()).toEqual(['3', '4'])
      await act(async () => setView({ from: 900_000, to: 950_000 }))
      expect(windowValues()).toEqual(['0', '4'])
      await act(async () => setView({ from: 1000, to: 2000 }))
      expect(windowValues()).toEqual(['1', '2'])
      await act(async () => setView({}))
      expect(windowValues()).toEqual(['0', '4'])
      expect(lanes()).toEqual(['vusers', 'throughput', 'latency', 'errors'])
      expect(onChange).not.toHaveBeenCalled()
    })

    it('takes a linked graph choice as given, without adding the SLA misses lane', async () => {
      const slaPoint = { ...samplePoint('00', 100, 0), slaEligible: 10, slaMissed: 1, slaMissPct: 10 }
      await act(async () => root.render(<Held data={[slaPoint, { ...slaPoint, time: '01', timestampMs: slaPoint.timestampMs! + 1000 }]} onChange={vi.fn()} initial={{ graphs: ['vusers'] }} />))
      expect(lanes()).toEqual(['vusers'])
      // With no choice in the view state the lane joins the defaults.
      await act(async () => setView({}))
      expect(lanes()).toEqual(['vusers', 'throughput', 'latency', 'errors', 'slaMisses'])
    })

    it('keeps its own state, and still reports it, when no view state is supplied', async () => {
      const onChange = vi.fn()
      await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={points()} onViewStateChange={onChange} />))
      await inputValue(container.querySelector('[aria-label="Timeline window end"]')!, '2')
      expect(windowValues()).toEqual(['0', '2'])
      expect(onChange.mock.lastCall).toStrictEqual([{ from: 0, to: 2000 }])
      await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="Remove VUsers graph"]')!.click())
      expect(lanes()).toEqual(['throughput', 'latency', 'errors'])
      expect(onChange.mock.lastCall).toStrictEqual([{ graphs: ['throughput', 'latency', 'errors'] }])
      expect(windowValues()).toEqual(['0', '2'])
    })

    it('hides duplicate Transactions picker and window controls when hideWindowControls is true', async () => {
      await act(async () => root.render(<SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={points()} hideWindowControls />))
      expect(button('Transactions')).toBeUndefined()
      expect(container.querySelector('.run-report-timeline-window-bar')).toBeNull()
      expect(container.querySelector('.run-report-timeline-range-details')).toBeNull()
      expect(button('Graphs')).toBeDefined()
    })

    it('renders separate lines for each transaction or scenario group contained in the right-rail filter', async () => {
      const multiGroupPoint = (second: string): MetricsHistoryPoint => ({
        time: second,
        timestampMs: Date.parse(`2026-05-12T20:00:${second}Z`),
        vusers: 20,
        tps: 30,
        avgMs: 115,
        errorPct: 1,
        p50: null,
        p90: null,
        p95: 220,
        p99: null,
        '2611+ICD+T3_vusers': 10,
        '2611+IDWOL_vusers': 10,
        '2611+ICD+T3_p95': 190,
        '2611+IDWOL_p95': 250,
        [transactionChartSeriesKey('InquireCollectionData', 'tps')]: 14,
        [transactionChartSeriesKey('InquireCollectionData', 'avgMs')]: 95,
        [transactionChartSeriesKey('InquireCollectionData', 'errorPct')]: 0,
        [transactionChartSeriesKey('InquireDispatchWorkOrderList', 'tps')]: 16,
        [transactionChartSeriesKey('InquireDispatchWorkOrderList', 'avgMs')]: 135,
        [transactionChartSeriesKey('InquireDispatchWorkOrderList', 'errorPct')]: 2,
      })
      const multiData = [multiGroupPoint('00'), multiGroupPoint('01')]

      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={multiData}
            hideWindowControls
            filterTransactions={['InquireCollectionData', 'InquireDispatchWorkOrderList']}
            filterGroups={['2611+ICD+T3', '2611+IDWOL']}
            filterIsSubset={false}
            goalConfig={{ p95_latency_ms: 500, max_error_pct: 5 }}
          />,
        )
      })

      const laneKeys = (lane: string) =>
        Array.from(container.querySelectorAll(`[data-lane="${lane}"] [data-testid="mock-line"]`)).map(el => el.getAttribute('data-key'))

      expect(laneKeys('vusers')).toEqual(['2611+ICD+T3_vusers', '2611+IDWOL_vusers'])
      expect(laneKeys('throughput')).toEqual([
        transactionChartSeriesKey('InquireCollectionData', 'tps'),
        transactionChartSeriesKey('InquireDispatchWorkOrderList', 'tps'),
      ])
      expect(laneKeys('latency')).toEqual([
        transactionChartSeriesKey('InquireCollectionData', 'avgMs'),
        transactionChartSeriesKey('InquireDispatchWorkOrderList', 'avgMs'),
        '2611+ICD+T3_p95',
        '2611+IDWOL_p95',
      ])
      expect(laneKeys('errors')).toEqual([
        transactionChartSeriesKey('InquireCollectionData', 'errorPct'),
        transactionChartSeriesKey('InquireDispatchWorkOrderList', 'errorPct'),
      ])
      expect(container.querySelector('[data-lane="vusers"] .run-report-lane-label')?.textContent).toContain('By group')
      expect(container.querySelector('[data-lane="throughput"] .run-report-lane-label')?.textContent).toContain('By transaction')
      // Whole-run SLA goal lines remain visible when All items in the filter are active.
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="500"]')).not.toBeNull()

      // Narrowing the filter to 1 transaction and 1 group narrows every lane and displays the single-transaction SLA target.
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={multiData}
            hideWindowControls
            filterTransactions={['InquireCollectionData']}
            filterGroups={['2611+ICD+T3']}
            filterIsSubset
            goalConfig={{ p95_latency_ms: 500, max_error_pct: 5 }}
            slaPoliciesByGroup={{
              '2611+ICD+T3': {
                default_required_met_pct: 95,
                transactions: {
                  InquireCollectionData: { name: 'InquireCollectionData', threshold_ms: 350, required_met_pct: 95, threshold_source: 'script' },
                },
              },
            }}
          />,
        )
      })
      expect(laneKeys('vusers')).toEqual(['2611+ICD+T3_vusers'])
      expect(laneKeys('throughput')).toEqual([transactionChartSeriesKey('InquireCollectionData', 'tps')])
      expect(laneKeys('latency')).toEqual([
        transactionChartSeriesKey('InquireCollectionData', 'avgMs'),
        '2611+ICD+T3_p95',
      ])
      expect(laneKeys('errors')).toEqual([transactionChartSeriesKey('InquireCollectionData', 'errorPct')])
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="500"]')).toBeNull()
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="350"]')).not.toBeNull()
    })

    it('caps per-entity timeline series at MAX_TIMELINE_TRANSACTIONS and falls back cleanly when ungrouped/aggregate', async () => {
      const point = samplePoint('00', 100, 0)
      const manyTx = Array.from({ length: 15 }, (_, index) => {
        const name = `Tx_${String(index + 1).padStart(2, '0')}`
        point[transactionChartSeriesKey(name, 'tps')] = index + 1
        return name
      })
      const next = { ...point, time: '01', timestampMs: point.timestampMs! + 1000 }

      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={[point, next]}
            hideWindowControls
            filterTransactions={manyTx}
            filterGroups={[]}
            filterIsSubset={false}
          />,
        )
      })
      expect(container.querySelector('.run-report-timeline-scope')?.textContent).toContain('Showing top 12 of 15 items in filter on timeline.')
      const throughputLines = Array.from(container.querySelectorAll('[data-lane="throughput"] [data-testid="mock-line"][data-key^="transaction:"]'))
      expect(throughputLines).toHaveLength(12)
      expect(throughputLines.slice(0, 8).every(line => line.getAttribute('data-dash') === '')).toBe(true)
      expect(throughputLines.slice(8).every(line => line.getAttribute('data-dash') === '8 3')).toBe(true)

      // Aggregate fallback when points carry no per-transaction or per-group keys.
      const aggregateOnly: MetricsHistoryPoint[] = [
        { time: '00', timestampMs: Date.parse('2026-05-12T20:00:00Z'), vusers: 5, tps: 12, avgMs: 80, p50: 60, p90: 100, p95: 120, p99: 140, errorPct: 0 },
        { time: '01', timestampMs: Date.parse('2026-05-12T20:00:01Z'), vusers: 5, tps: 12, avgMs: 80, p50: 60, p90: 100, p95: 120, p99: 140, errorPct: 0 },
      ]
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={aggregateOnly}
            hideWindowControls
            filterTransactions={[]}
            filterGroups={[]}
            filterIsSubset={false}
          />,
        )
      })
      expect(container.querySelector('[data-lane="vusers"] [data-testid="mock-area"]')?.getAttribute('data-key')).toBe('vusers')
      expect(Array.from(container.querySelectorAll('[data-lane="throughput"] [data-testid="mock-line"]')).map(el => el.getAttribute('data-key'))).toEqual(['tps'])
    })

    it('scopes multi-group SLA defaults to active groups on single-transaction lanes and aligns whole-run uniform RT SLA', async () => {
      const multiGroupData: MetricsHistoryPoint[] = [
        {
          ...samplePoint('00', 220, 0),
          'BrowseGroup_p95': 210,
          'CheckoutGroup_p95': 240,
          [transactionChartSeriesKey('BrowseTx', 'avgMs')]: 180,
          [transactionChartSeriesKey('CheckoutTx', 'avgMs')]: 200,
        },
        {
          ...samplePoint('01', 260, 0),
          'BrowseGroup_p95': 250,
          'CheckoutGroup_p95': 270,
          [transactionChartSeriesKey('BrowseTx', 'avgMs')]: 220,
          [transactionChartSeriesKey('CheckoutTx', 'avgMs')]: 240,
        },
      ]

      // Single-tx in BrowseGroup must resolve 1,000 ms (not conflict with CheckoutGroup's 3,000 ms).
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={multiGroupData}
            hideWindowControls
            filterTransactions={['BrowseTx']}
            filterGroups={['BrowseGroup']}
            filterIsSubset
            goalConfig={{ p95_latency_ms: 800, max_error_pct: 5 }}
            slaPoliciesByGroup={{
              BrowseGroup: { default_threshold_ms: 1000, default_required_met_pct: 95 },
              CheckoutGroup: { default_threshold_ms: 3000, default_required_met_pct: 95 },
            }}
          />,
        )
      })
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="1000"]')).not.toBeNull()

      // Whole-run scope with uniform 2,000 ms RT SLA overrides global goalConfig.p95_latency_ms (800 ms).
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={multiGroupData}
            hideWindowControls
            filterTransactions={['BrowseTx', 'CheckoutTx']}
            filterGroups={['BrowseGroup', 'CheckoutGroup']}
            filterIsSubset={false}
            goalConfig={{ p95_latency_ms: 800, max_error_pct: 5 }}
            slaPoliciesByGroup={{
              BrowseGroup: { default_threshold_ms: 2000, default_required_met_pct: 95 },
              CheckoutGroup: { default_threshold_ms: 2000, default_required_met_pct: 95 },
            }}
          />,
        )
      })
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="2000"]')).not.toBeNull()
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="800"]')).toBeNull()
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="2000"]')?.getAttribute('data-label')).toBe('SLA ≤ 2,000 ms')
    })

    it('uses uncapped filterTransactions for whole-run SLA, respects countBasis=requests and auto-requests, and intersects multi-group policies', async () => {
      // 13 transactions: first 12 at 800 ms, 13th at 3000 ms -> chart caps series at 12, but whole-run SLA sees Tx13 conflict.
      const manyNames = Array.from({ length: 13 }, (_, idx) => `Tx_${idx + 1}`)
      const uncappedData: MetricsHistoryPoint[] = [
        {
          ...samplePoint('00', 220, 0),
          ...Object.fromEntries(manyNames.map(name => [transactionChartSeriesKey(name, 'avgMs'), 200])),
        },
        {
          ...samplePoint('01', 260, 0),
          ...Object.fromEntries(manyNames.map(name => [transactionChartSeriesKey(name, 'avgMs'), 240])),
        },
      ]
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={uncappedData}
            hideWindowControls
            filterTransactions={manyNames}
            filterGroups={['GroupA']}
            filterIsSubset={false}
            goalConfig={{ p95_latency_ms: 800, max_error_pct: 5 }}
            slaResults={[
              ...manyNames.slice(0, 12).map(name => ({
                group: 'GroupA',
                transaction: name,
                threshold_ms: 800,
                required_met_pct: 95,
                total_count: 100,
                eligible_success_count: 100,
                excluded_error_count: 0,
                missed_count: 0,
                missed_pct: 0,
                met_pct: 100,
                status: 'pass' as const,
                threshold_source: 'script',
              })),
              {
                group: 'GroupA',
                transaction: 'Tx_13',
                threshold_ms: 3000,
                required_met_pct: 95,
                total_count: 100,
                eligible_success_count: 100,
                excluded_error_count: 0,
                missed_count: 0,
                missed_pct: 0,
                met_pct: 100,
                status: 'pass' as const,
                threshold_source: 'script',
              },
            ]}
          />,
        )
      })
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="800"]')).toBeNull()
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="3000"]')).toBeNull()

      // countBasis="requests": uses global P95 SLA ('P95 SLA') instead of RT SLA on whole run, and omits single-request RT SLA.
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={uncappedData}
            hideWindowControls
            countBasis="requests"
            filterTransactions={['Tx_1', 'Tx_2']}
            filterGroups={['GroupA']}
            filterIsSubset={false}
            goalConfig={{ p95_latency_ms: 600, max_error_pct: 5 }}
            slaPoliciesByGroup={{ GroupA: { default_threshold_ms: 2000, default_required_met_pct: 95 } }}
          />,
        )
      })
      const reqLine = container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="600"]')
      expect(reqLine).not.toBeNull()
      expect(reqLine?.getAttribute('data-label')).toBe('P95 SLA')
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="2000"]')).toBeNull()

      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={uncappedData}
            hideWindowControls
            countBasis="requests"
            filterTransactions={['Tx_1']}
            filterGroups={['GroupA']}
            filterIsSubset
            goalConfig={{ p95_latency_ms: 600, max_error_pct: 5 }}
            slaPoliciesByGroup={{ GroupA: { default_threshold_ms: 2000, default_required_met_pct: 95 } }}
          />,
        )
      })
      expect(container.querySelectorAll('[data-lane="latency"] [data-testid="mock-reference-line"]')).toHaveLength(0)

      // countBasis="recorded" + slaIsAutoRequest: auto-request item skips RT SLA on single-select and suppresses mixed whole-run SLA.
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={uncappedData}
            hideWindowControls
            countBasis="recorded"
            filterTransactions={['Tx_13']}
            filterGroups={['GroupA']}
            filterIsSubset
            slaIsAutoRequest={name => name === 'Tx_13'}
            goalConfig={{ p95_latency_ms: 600, max_error_pct: 5 }}
            slaPoliciesByGroup={{ GroupA: { default_threshold_ms: 2000, default_required_met_pct: 95 } }}
          />,
        )
      })
      expect(container.querySelectorAll('[data-lane="latency"] [data-testid="mock-reference-line"]')).toHaveLength(0)

      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={uncappedData}
            hideWindowControls
            countBasis="recorded"
            filterTransactions={['Tx_1', 'Tx_13']}
            filterGroups={['GroupA']}
            filterIsSubset={false}
            slaIsAutoRequest={name => name === 'Tx_13'}
            goalConfig={{ p95_latency_ms: 600, max_error_pct: 5 }}
            slaPoliciesByGroup={{ GroupA: { default_threshold_ms: 2000, default_required_met_pct: 95 } }}
          />,
        )
      })
      expect(container.querySelectorAll('[data-lane="latency"] [data-testid="mock-reference-line"]')).toHaveLength(0)

      // Partial-policy multi-group with slaGroupsOf: GroupA=2000ms, GroupB=null.
      const partialPolicies = {
        GroupA: { default_threshold_ms: 2000, default_required_met_pct: 95 },
        GroupB: null,
      }
      const groupsOf = (name: string) => (name === 'Tx_2' ? ['GroupA', 'GroupB'] : ['GroupA'])
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={uncappedData}
            hideWindowControls
            filterTransactions={['Tx_1']}
            filterGroups={['GroupA', 'GroupB']}
            filterIsSubset
            slaGroupsOf={groupsOf}
            goalConfig={{ p95_latency_ms: 600, max_error_pct: 5 }}
            slaPoliciesByGroup={partialPolicies}
          />,
        )
      })
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="2000"]')).not.toBeNull()

      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={uncappedData}
            hideWindowControls
            filterTransactions={['Tx_2']}
            filterGroups={['GroupA', 'GroupB']}
            filterIsSubset
            slaGroupsOf={groupsOf}
            goalConfig={{ p95_latency_ms: 600, max_error_pct: 5 }}
            slaPoliciesByGroup={partialPolicies}
          />,
        )
      })
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="2000"]')).toBeNull()

      // Multi-group per-transaction script SLAs without slaGroupsOf / by_group:
      // unrelated groups not owning Checkout must NOT trigger false uncovered-group conflicts.
      const perTxPolicies = {
        Orders: {
          default_required_met_pct: 95,
          transactions: { Checkout: { name: 'Checkout', threshold_ms: 2000, required_met_pct: 95, threshold_source: 'script' } },
        },
        Accounts: {
          default_required_met_pct: 95,
          transactions: { Login: { name: 'Login', threshold_ms: 2000, required_met_pct: 95, threshold_source: 'script' } },
        },
      }
      const multiGroupTxData: MetricsHistoryPoint[] = [
        {
          ...samplePoint('00', 220, 0),
          [transactionChartSeriesKey('Checkout', 'avgMs')]: 180,
          [transactionChartSeriesKey('Login', 'avgMs')]: 200,
        },
        {
          ...samplePoint('01', 260, 0),
          [transactionChartSeriesKey('Checkout', 'avgMs')]: 220,
          [transactionChartSeriesKey('Login', 'avgMs')]: 240,
        },
      ]
      // Case A: policies only (no slaResults), whole-run scope + single-select Checkout without slaGroupsOf.
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={multiGroupTxData}
            hideWindowControls
            filterTransactions={['Checkout', 'Login']}
            filterGroups={['Orders', 'Accounts']}
            filterIsSubset={false}
            goalConfig={{ p95_latency_ms: 800, max_error_pct: 5 }}
            slaPoliciesByGroup={perTxPolicies}
          />,
        )
      })
      const wholePerTxLine = container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="2000"]')
      expect(wholePerTxLine).not.toBeNull()
      expect(wholePerTxLine?.getAttribute('data-label')).toBe('SLA ≤ 2,000 ms')

      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={multiGroupTxData}
            hideWindowControls
            filterTransactions={['Checkout']}
            filterGroups={['Orders', 'Accounts']}
            filterIsSubset
            goalConfig={{ p95_latency_ms: 800, max_error_pct: 5 }}
            slaPoliciesByGroup={perTxPolicies}
          />,
        )
      })
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="2000"]')).not.toBeNull()

      // Case B: with slaResults populated per group, still draws 2000 without slaGroupsOf.
      await act(async () => {
        root.render(
          <SynchronizedTimeline
            startedAt="2026-05-12T20:00:00Z"
            data={multiGroupTxData}
            hideWindowControls
            filterTransactions={['Checkout', 'Login']}
            filterGroups={['Orders', 'Accounts']}
            filterIsSubset={false}
            goalConfig={{ p95_latency_ms: 800, max_error_pct: 5 }}
            slaPoliciesByGroup={perTxPolicies}
            slaResults={[
              {
                group: 'Orders',
                transaction: 'Checkout',
                threshold_ms: 2000,
                required_met_pct: 95,
                total_count: 100,
                eligible_success_count: 100,
                excluded_error_count: 0,
                missed_count: 0,
                missed_pct: 0,
                met_pct: 100,
                status: 'pass',
                threshold_source: 'script',
              },
              {
                group: 'Accounts',
                transaction: 'Login',
                threshold_ms: 2000,
                required_met_pct: 95,
                total_count: 100,
                eligible_success_count: 100,
                excluded_error_count: 0,
                missed_count: 0,
                missed_pct: 0,
                met_pct: 100,
                status: 'pass',
                threshold_source: 'script',
              },
            ]}
          />,
        )
      })
      expect(container.querySelector('[data-lane="latency"] [data-testid="mock-reference-line"][data-y="2000"]')).not.toBeNull()
    })
  })

  it('renders each lane summary table directly below its chart, and hides them when hideDataTable is set', async () => {
    const sampleData: MetricsHistoryPoint[] = [
      { time: '00:01', timestampMs: 1_000, vusers: 10, tps: 20, avgMs: 100, errorPct: 0, p50: 80, p90: 95, p95: 120, p99: 150 },
      { time: '00:02', timestampMs: 2_000, vusers: 20, tps: 30, avgMs: 200, errorPct: 0, p50: 150, p90: 175, p95: 200, p99: 240 },
    ]
    await act(async () => {
      root.render(
        <SynchronizedTimeline
          startedAt="2026-05-12T20:00:00Z"
          data={sampleData}
          viewState={{ graphs: ['vusers', 'p95'] }}
        />,
      )
    })
    const vusersLane = container.querySelector('[data-lane="vusers"]')!
    const vusersChart = vusersLane.querySelector('[data-testid="mock-chart"]')!
    const vusersTable = vusersLane.querySelector('table[aria-label="VUsers data table"]')!
    expect(vusersTable).not.toBeNull()
    expect(Boolean(vusersChart.compareDocumentPosition(vusersTable) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true)
    expect(vusersTable.textContent).toContain('10')
    expect(vusersTable.textContent).toContain('15')
    expect(vusersTable.textContent).toContain('20')

    const p95Table = container.querySelector('[data-lane="p95"] table[aria-label="P95 response time data table"]')!
    expect(p95Table).not.toBeNull()
    expect(p95Table.textContent).toContain('120')
    expect(p95Table.textContent).toContain('160')
    expect(p95Table.textContent).toContain('200')

    await act(async () => {
      root.render(
        <SynchronizedTimeline
          startedAt="2026-05-12T20:00:00Z"
          data={sampleData}
          viewState={{ graphs: ['vusers', 'p95'] }}
          hideDataTable
        />,
      )
    })
    expect(container.querySelector('.run-report-timeline-data-table')).toBeNull()
  })

})
