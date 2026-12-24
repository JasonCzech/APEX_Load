import { describe, expect, it } from 'vitest'
import type { MetricsHistoryPoint } from '../../types'
import { transactionChartSeriesKey } from '../transactionChartSeries'
import { deviceSeriesKey } from '../deviceHistorySeries'
import { DEFAULT_TIMELINE_GRAPHS, DEVICE_AREA_TIMELINE_GRAPHS, graphHasData, graphSupportsTransactions, TIMELINE_GRAPHS, timelineGraphsDefaultIn, timelineGraphsForSection, timelineMetricKeys, type TimelinePickerSection } from './timelineGraphModel'
import { resolveLaneSeries, seriesColor } from './timelineLaneSeries'

describe('timeline picker sections', () => {
  const sections: TimelinePickerSection[] = ['performance', 'errors', 'time', 'infrastructure']

  it('offers each tab its own graphs, all of them real catalog graphs', () => {
    const ids = (section: TimelinePickerSection, shown?: string[]) => timelineGraphsForSection(section, new Set(shown)).map(graph => graph.id)
    expect(ids('performance')).toEqual(['vusers', 'throughput', 'latency', 'errors', 'slaMisses', 'p50', 'p90', 'p95', 'p99', 'messaging'])
    expect(ids('errors')).toEqual(['errors', 'slaMisses', 'errorTypes'])
    expect(ids('time')).toEqual(['latency', 'p95', 'networkPhases'])
    expect(ids('infrastructure')).toEqual(['cpu', 'memory', 'network', 'disk', 'cpuPressure', 'containerCPU', 'containerMemory', 'diskBusy', 'gc', 'networkHealth', 'throttling', 'oom'])
    for (const section of sections) expect(ids(section).length).toBeGreaterThan(0)
  })

  it('keeps a graph that is already shown, wherever it comes from, and gives each tab\'s defaults a place', () => {
    expect(timelineGraphsForSection('errors', new Set(['cpu'])).map(graph => graph.id)).toContain('cpu')
    expect(timelineGraphsDefaultIn('time').every(id => timelineGraphsForSection('time').some(graph => graph.id === id))).toBe(true)
    for (const id of ['errorTypes', 'errors']) expect(timelineGraphsForSection('errors').some(graph => graph.id === id)).toBe(true)
    for (const id of ['cpu', 'memory', 'network', 'disk', 'gc']) expect(timelineGraphsForSection('infrastructure').some(graph => graph.id === id)).toBe(true)
  })
})

describe('timeline graph catalog', () => {
  it('has unique IDs and valid defaults', () => {
    expect(new Set(TIMELINE_GRAPHS.map(graph => graph.id)).size).toBe(TIMELINE_GRAPHS.length)
    expect(DEFAULT_TIMELINE_GRAPHS.every(id => TIMELINE_GRAPHS.some(graph => graph.id === id))).toBe(true)
  })

  it('recognizes observed zeroes but not missing, nonfinite, or nonnumeric metrics', () => {
    const keys = timelineMetricKeys([{ time: '00', cpuProcess: 0, memProcess: NaN, diskRead: Infinity, netSent: undefined } as MetricsHistoryPoint])
    expect([...keys]).toEqual(['cpuProcess'])
    expect(timelineMetricKeys([]).size).toBe(0)
  })

  it('checks selected transaction evidence independently of aggregates and unrelated transactions', () => {
    const graph = TIMELINE_GRAPHS.find(item => item.id === 'p99')!
    const keys = new Set(['p99', transactionChartSeriesKey('Checkout / ✓', 'p99')])
    expect(graphSupportsTransactions(graph)).toBe(true)
    expect(graphHasData(graph, keys)).toBe(true)
    expect(graphHasData(graph, keys, [])).toBe(false)
    expect(graphHasData(graph, keys, ['Search'])).toBe(false)
    expect(graphHasData(graph, keys, ['Checkout / ✓'])).toBe(true)
    const cpu = TIMELINE_GRAPHS.find(item => item.id === 'cpu')!
    expect(graphSupportsTransactions(cpu)).toBe(false)
    expect(graphHasData(cpu, new Set(['cpuProcess']), ['Search'])).toBe(true)
  })

  it('includes the slaMisses lane when fleet or per-transaction SLA keys are present', () => {
    const slaLane = TIMELINE_GRAPHS.find(item => item.id === 'slaMisses')!
    expect(slaLane).toMatchObject({ id: 'slaMisses', title: 'SLA Misses', unit: '%' })
    expect(graphHasData(slaLane, new Set(['tps']))).toBe(false)
    expect(graphHasData(slaLane, new Set(['slaMissPct']))).toBe(true)
    expect(graphHasData(slaLane, new Set([transactionChartSeriesKey('Checkout', 'slaMissPct')]))).toBe(true)
    expect(graphHasData(slaLane, new Set([transactionChartSeriesKey('Checkout', 'slaMissPct')]), ['Checkout'])).toBe(true)
  })

  it('stacks network phases by default in Where time goes, the unsplit remainder last', () => {
    const phases = TIMELINE_GRAPHS.find(item => item.id === 'networkPhases')!
    expect(phases).toMatchObject({ title: 'Network Timing', stacked: true, defaultIn: ['time'] })
    expect(phases.series.map(series => series.key)).toEqual(['txDnsMs', 'txConnectMs', 'txTlsMs', 'txServerMs', 'txDownloadMs', 'txNoResponseMs'])
    expect(phases.series[phases.series.length - 1].name).toBe('No TTFB (unsplit)')
    expect(timelineGraphsDefaultIn('time')).toEqual(['networkPhases'])
    // No other graph stacks, and the Performance defaults are unchanged.
    expect(TIMELINE_GRAPHS.filter(graph => graph.stacked).map(graph => graph.id)).toEqual(['networkPhases'])
    expect(DEFAULT_TIMELINE_GRAPHS).toEqual(['vusers', 'throughput', 'latency', 'errors'])
  })
})

describe('timeline Error Breakdown colours', () => {
  it('gives every error class its own colour, as the live chart does', () => {
    const lane = TIMELINE_GRAPHS.find(graph => graph.id === 'errorTypes')
    expect(lane).toBeDefined()
    const colors = lane!.series.map((series, index) => series.color ?? seriesColor(index))
    expect(colors.length).toBeGreaterThan(8)
    expect(new Set(colors).size).toBe(colors.length)
    const other = lane!.series.find(series => series.key === 'errOther')
    expect(other?.color).toBe('var(--chart-8)')
  })
})

describe('device timeline graphs', () => {
  const keys = new Set([
    'vusers',
    deviceSeriesKey('cpu_pct', 'Pixel 8 · Android 15 · a1b2c3'),
    deviceSeriesKey('cpu_pct', 'Galaxy S24 · Android 14 · d4e5f6'),
    deviceSeriesKey('mem_pss_mb', 'Pixel 8 · Android 15 · a1b2c3'),
  ])
  const graph = (id: string) => TIMELINE_GRAPHS.find(item => item.id === id)!
  const resolve = (id: string, metricKeys: Set<string>) => resolveLaneSeries({ lane: graph(id), metricKeys, filterMode: false, filterIsSubset: false, transactionScoped: false, slaTransactionNames: [] })

  it('offers a Device group with UI time, CPU and memory in the Device picker', () => {
    const device = TIMELINE_GRAPHS.filter(item => item.group === 'Device').map(item => item.id)
    expect(device).toEqual(['deviceUiTime', 'deviceCpu', 'deviceMemory'])
    expect(timelineGraphsForSection('device').map(item => item.id)).toEqual(expect.arrayContaining(device))
    expect(DEVICE_AREA_TIMELINE_GRAPHS.every(id => TIMELINE_GRAPHS.some(item => item.id === id))).toBe(true)
    // The device area draws the devices' own times under the load curves.
    expect(DEVICE_AREA_TIMELINE_GRAPHS).toContain('deviceUiTime')
  })

  it('resolves one series per device label, in label order, on the device graphs only', () => {
    expect(resolve('deviceCpu', keys).series.map(item => [item.key, item.name])).toEqual([
      [deviceSeriesKey('cpu_pct', 'Galaxy S24 · Android 14 · d4e5f6'), 'Galaxy S24 · Android 14 · d4e5f6'],
      [deviceSeriesKey('cpu_pct', 'Pixel 8 · Android 15 · a1b2c3'), 'Pixel 8 · Android 15 · a1b2c3'],
    ])
    expect(resolve('deviceMemory', keys).series.map(item => item.name)).toEqual(['Pixel 8 · Android 15 · a1b2c3'])
    expect(resolve('deviceUiTime', keys).series).toEqual([])
    expect(resolve('deviceUiTime', new Set([deviceSeriesKey('ui_ms', '__other__')])).series.map(item => item.name)).toEqual(['Other devices'])
  })

  it('has data only when a device sent the metric', () => {
    expect(graphHasData(graph('deviceCpu'), keys)).toBe(true)
    expect(graphHasData(graph('deviceUiTime'), keys)).toBe(false)
    expect(graphHasData(graph('deviceCpu'), new Set(['cpuProcess']))).toBe(false)
    // Device samples belong to no transaction, so a transaction filter keeps them.
    expect(graphHasData(graph('deviceCpu'), keys, ['Search'])).toBe(true)
  })
})
