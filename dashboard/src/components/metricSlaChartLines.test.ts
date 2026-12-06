import { describe, expect, it } from 'vitest'
import { latencySeriesKeyForTarget } from './latencySeries'
import {
  MAX_METRIC_SLA_CHART_LINES,
  metricSlaLineLabel,
  metricSlaMonitorLines,
  metricSlaRouteLatencyLines,
  visibleMetricSlaChartLines,
} from './metricSlaChartLines'

const latency = (overrides: Record<string, unknown> = {}) => ({ family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, ...overrides })
const total = (overrides: Record<string, unknown> = {}) => latency({ metric: 'probe_total_ms', ...overrides })
const monitor = (overrides: Record<string, unknown> = {}) => ({ family: 'monitor', metric: 'cpu_usage', unit: 'percent', statistic: 'max', comparator: 'lt', threshold: 80, ...overrides })

describe('metricSlaLineLabel', () => {
  it('names the limit with its comparator and unit', () => {
    expect(metricSlaLineLabel({ comparator: 'lte', threshold: 100, unit: 'ms' })).toBe('SLA ≤ 100 ms')
    expect(metricSlaLineLabel({ comparator: 'gte', threshold: 99.5, unit: 'percent' })).toBe('SLA ≥ 99.5%')
    expect(metricSlaLineLabel({ comparator: 'lt', threshold: 5, unit: '' })).toBe('SLA < 5')
    expect(metricSlaLineLabel({ comparator: 'neq', threshold: 0, unit: 'count' })).toBe('SLA ≠ 0 count')
  })
})

describe('metricSlaRouteLatencyLines', () => {
  it('maps each route latency metric to the chart view, axis and series that plots it', () => {
    const lines = metricSlaRouteLatencyLines([
      latency({ metric: 'probe_total_ms' }),
      latency({ threshold: 40, severity: 'warning' }),
      latency({ metric: 'jitter_ms', comparator: 'lt', threshold: 5 }),
      latency({ metric: 'probe_success_pct', unit: 'percent', comparator: 'gte', threshold: 99 }),
    ])
    expect(new Set(lines.map(line => line.key)).size).toBe(lines.length)
    expect(lines.map(line => ({ ...line, key: undefined }))).toEqual([
      { axis: 'left', mode: 'total', series: 'total', y: 100, label: 'SLA ≤ 100 ms', labelSeconds: 'SLA ≤ 0.1 s', fail: true },
      { axis: 'left', mode: 'phases', series: 'total', y: 100, label: 'SLA ≤ 100 ms', labelSeconds: 'SLA ≤ 0.1 s', fail: true },
      // Route latency is an HTTP probe's TCP connect time: never beside the whole-probe series.
      { axis: 'left', mode: 'phases', series: 'connect', y: 40, label: 'TCP Connect SLA ≤ 40 ms', labelSeconds: 'TCP Connect SLA ≤ 0.04 s' },
      { axis: 'left', mode: 'stability', series: 'jitter', y: 5, label: 'SLA < 5 ms', labelSeconds: 'SLA < 0.005 s', fail: true },
      { axis: 'right', mode: 'stability', series: 'success', y: 99, label: 'SLA ≥ 99%', fail: true },
    ])
  })

  it('draws nothing for the other phase metrics, monitored metrics or unusable limits', () => {
    expect(metricSlaRouteLatencyLines([
      latency({ metric: 'dns_ms' }),
      latency({ metric: 'tls_ms' }),
      latency({ metric: 'ttfb_ms' }),
      monitor(),
      latency({ threshold: Number.NaN }),
      latency({ comparator: 'between' }),
      latency({ dimensions: { region: 'eu' } }),
    ])).toEqual([])
    expect(metricSlaRouteLatencyLines(undefined)).toEqual([])
  })

  it('draws a connect time limit on the phases TCP Connect row, like route latency', () => {
    expect(metricSlaRouteLatencyLines([latency({ metric: 'connect_ms', threshold: 30 })]).map(line => ({ ...line, key: undefined }))).toEqual([
      { axis: 'left', mode: 'phases', series: 'connect', y: 30, label: 'TCP Connect SLA ≤ 30 ms', labelSeconds: 'TCP Connect SLA ≤ 0.03 s', fail: true },
    ])
    // The same limit on route latency and connect time is one line on the same row.
    expect(metricSlaRouteLatencyLines([latency({ threshold: 30 }), latency({ metric: 'connect_ms', threshold: 30 })])).toHaveLength(1)
  })

  it('names a pinned target and carries how to recognise it', () => {
    const [byEndpoint] = metricSlaRouteLatencyLines([total({ dimensions: { target: 'api', endpoint: 'api.example.test:443' } })])
    expect(byEndpoint).toMatchObject({ label: 'SLA ≤ 100 ms · api.example.test:443', labelSeconds: 'SLA ≤ 0.1 s · api.example.test:443', targetName: 'api', targetKey: latencySeriesKeyForTarget({ name: 'api', endpoint: 'api.example.test:443' }) })
    const [byName] = metricSlaRouteLatencyLines([total({ dimensions: { target: 'api' } })])
    expect(byName).toMatchObject({ label: 'SLA ≤ 100 ms · api', targetName: 'api' })
    expect(byName.targetKey).toBeUndefined()
  })

  it('keeps one line for SLAs that draw the same limit, and separate lines for endpoints that only read alike', () => {
    expect(metricSlaRouteLatencyLines([total(), total({ statistic: 'max' })]).filter(line => line.mode === 'total')).toHaveLength(1)
    const long = 'https://a-very-long-host-name.example.test/with/a/long/shared/path/prefix/'
    const lines = metricSlaRouteLatencyLines([total({ dimensions: { endpoint: `${long}one` } }), total({ dimensions: { endpoint: `${long}two` } })]).filter(line => line.mode === 'phases')
    expect(lines).toHaveLength(2)
    expect(lines[0].label).toBe(lines[1].label)
    // A shortened name says so.
    expect(lines[0].label).toBe(`SLA ≤ 100 ms · ${Array.from(long).slice(0, 63).join('')}…`)
    expect(lines[0].targetKey).not.toBe(lines[1].targetKey)
    expect(lines[0].key).not.toBe(lines[1].key)
    // The same endpoint pinned under two target names also reads alike but keeps its own key.
    const named = metricSlaRouteLatencyLines([total({ dimensions: { endpoint: 'api', target: 'one' } }), total({ dimensions: { endpoint: 'api', target: 'two' } })]).filter(line => line.mode === 'total')
    expect(named.map(line => line.label)).toEqual(['SLA ≤ 100 ms · api', 'SLA ≤ 100 ms · api'])
    expect(named[0].key).not.toBe(named[1].key)
    expect(metricSlaRouteLatencyLines([total({ dimensions: { endpoint: 'x'.repeat(64) } })])[0].label).toBe(`SLA ≤ 100 ms · ${'x'.repeat(64)}`)
  })

  it('ranks a merged line as a fail when any SLA that draws it has fail severity', () => {
    const merged = metricSlaRouteLatencyLines([total({ severity: 'warning' }), total({ statistic: 'max' })]).filter(line => line.mode === 'total')
    expect(merged).toHaveLength(1)
    expect(merged[0].fail).toBe(true)
    const capped = metricSlaRouteLatencyLines([
      total({ threshold: 1, severity: 'warning' }),
      total({ threshold: 2 }),
      total({ threshold: 3 }),
      total({ threshold: 4 }),
      total({ threshold: 1, statistic: 'max' }),
    ])
    expect(visibleMetricSlaChartLines(capped, 'total').map(line => line.y)).toEqual([1, 2, 3])
    expect(metricSlaRouteLatencyLines([total({ severity: 'warning' }), total({ severity: 'warning', statistic: 'max' })])[0].fail).toBeUndefined()
  })
})

describe('visibleMetricSlaChartLines', () => {
  const key = latencySeriesKeyForTarget({ name: 'api', endpoint: 'api.example.test:443' })
  const lines = metricSlaRouteLatencyLines([
    total(),
    total({ threshold: 200, dimensions: { endpoint: 'api.example.test:443' } }),
    total({ threshold: 300, dimensions: { target: 'edge' } }),
  ])

  it('shows every line on the all-targets view', () => {
    expect(visibleMetricSlaChartLines(lines, 'total').map(line => line.y)).toEqual([100, 200, 300])
  })

  it('shows a pinned line on a single-target view only while its target is selected', () => {
    expect(visibleMetricSlaChartLines(lines, 'phases', { key, name: 'api' }).map(line => line.y)).toEqual([100, 200])
    expect(visibleMetricSlaChartLines(lines, 'phases', { key: 'latency_edge', name: 'edge' }).map(line => line.y)).toEqual([100, 300])
    expect(visibleMetricSlaChartLines(lines, 'phases').map(line => line.y)).toEqual([100])
    expect(visibleMetricSlaChartLines(lines, 'stability', { key, name: 'api' })).toEqual([])
  })

  it('caps a chart at three lines, limits on every target and fail severity first', () => {
    const many = metricSlaRouteLatencyLines([
      total({ threshold: 1, dimensions: { target: 'a' } }),
      total({ threshold: 2, severity: 'warning' }),
      total({ threshold: 3, dimensions: { target: 'b' }, severity: 'warning' }),
      total({ threshold: 4 }),
      total({ threshold: 5, dimensions: { target: 'c' } }),
    ])
    expect(visibleMetricSlaChartLines(many, 'total').map(line => line.y)).toEqual([4, 2, 1])
    expect(visibleMetricSlaChartLines(undefined, 'total')).toEqual([])
  })

  it('drops lines whose series is hidden before applying the cap', () => {
    const stability = metricSlaRouteLatencyLines([
      ...[1, 2, 3].map(threshold => latency({ metric: 'jitter_ms', threshold })),
      latency({ metric: 'probe_success_pct', unit: 'percent', comparator: 'gte', threshold: 99 }),
    ])
    expect(visibleMetricSlaChartLines(stability, 'stability').map(line => line.series)).toEqual(['jitter', 'jitter', 'jitter'])
    expect(visibleMetricSlaChartLines(stability, 'stability', undefined, line => line.series !== 'jitter').map(line => line.y)).toEqual([99])
  })
})

describe('metricSlaMonitorLines', () => {
  const series = { metric_name: 'cpu_usage', unit: 'percent', source: 'src-1', dimensions: { host: 'a', region: 'eu' } }

  it('matches on metric, unit, source pin and a dimension subset', () => {
    expect(metricSlaMonitorLines([monitor()], series)).toEqual([{ y: 80, label: 'SLA < 80%' }])
    expect(metricSlaMonitorLines([monitor({ source_id: 'src-1', dimensions: { host: 'a' } })], series)).toHaveLength(1)
    expect(metricSlaMonitorLines([monitor({ source_id: 'src-2' })], series)).toEqual([])
    expect(metricSlaMonitorLines([monitor({ dimensions: { host: 'b' } })], series)).toEqual([])
    expect(metricSlaMonitorLines([monitor({ dimensions: { zone: '1' } })], series)).toEqual([])
    expect(metricSlaMonitorLines([monitor({ unit: 'ratio' })], series)).toEqual([])
    expect(metricSlaMonitorLines([monitor({ metric: 'mem_used' })], series)).toEqual([])
  })

  it('respects a pack filter when the series pack is known', () => {
    expect(metricSlaMonitorLines([monitor({ pack: 'linux' })], { ...series, pack: 'linux' })).toHaveLength(1)
    expect(metricSlaMonitorLines([monitor({ pack: 'linux' })], { ...series, pack: 'jmx' })).toEqual([])
    expect(metricSlaMonitorLines([monitor({ pack: 'linux' })], series)).toHaveLength(1)
  })

  it('draws no line for a provider-pinned rule', () => {
    expect(metricSlaMonitorLines([monitor({ id: 'provider-pinned:1', source_id: 'src-1' })], series)).toEqual([])
    expect(metricSlaMonitorLines([monitor({ id: 'cpu' })], series)).toHaveLength(1)
  })

  it('draws only limits comparable with plotted values, and never a route latency one', () => {
    expect(metricSlaMonitorLines([monitor({ statistic: 'sum' }), monitor({ statistic: 'value' }), latency({ metric: 'cpu_usage', unit: 'percent' })], series)).toEqual([])
    expect(metricSlaMonitorLines([monitor()], undefined)).toEqual([])
    expect(metricSlaMonitorLines([1, 2, 3, 4].map(threshold => monitor({ threshold })), series)).toHaveLength(MAX_METRIC_SLA_CHART_LINES)
  })
})
