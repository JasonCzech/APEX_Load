import { describe, expect, it } from 'vitest'

import type { DeviceSummary, MetricsHistoryPoint } from '../types'
import { deviceHistoryValues, deviceLabelText, deviceSeriesKey, deviceSeriesLabels, mergeDeviceSeriesLabels } from './deviceHistorySeries'
import { buildDeviceCharts, DEVICE_BATTERY_CHART_ID, DEVICE_CPU_CHART_ID, DEVICE_MEMORY_CHART_ID, isDeviceChart, presetExemptChartIds } from './testExecutionChartModel'

const PIXEL = 'Pixel 8 · Android 15 · a1b2c3'
const metric = (avg: number, count = 3) => ({ count, avg, max: avg, last: avg })

describe('device history series', () => {
  it('flattens each device’s window averages into per-label keys, counts only when crashes were watched, and skipped sampling ticks', () => {
    const summary: DeviceSummary = {
      sample_count: 6,
      devices: {
        a: { device_label: PIXEL, sample_count: 3, skipped_ticks: 4, crash_watch: true, app_crashes: 1, metrics: { cpu_pct: metric(41.26), mem_pss_mb: metric(212.04), battery_pct: metric(0, 0) } },
        b: { device_label: '__other__', sample_count: 3, metrics: { cpu_pct: metric(12) } },
      },
    }
    expect(deviceHistoryValues(summary)).toEqual({
      [deviceSeriesKey('cpu_pct', PIXEL)]: 41.3,
      [deviceSeriesKey('mem_pss_mb', PIXEL)]: 212,
      [deviceSeriesKey('app_crashes', PIXEL)]: 1,
      [deviceSeriesKey('app_not_responding', PIXEL)]: 0,
      [deviceSeriesKey('skipped_ticks', PIXEL)]: 4,
      [deviceSeriesKey('cpu_pct', '__other__')]: 12,
    })
    expect(deviceHistoryValues(undefined)).toEqual({})
  })

  it('has no not-responding count on a device where a frozen app is not detected', () => {
    const device = { device_label: 'iPad Air', sample_count: 0, crash_watch: true, no_hang_watch: true }
    expect(deviceHistoryValues({ sample_count: 0, devices: { a: device } })).toEqual({ [deviceSeriesKey('app_crashes', 'iPad Air')]: 0 })
    // An event counted under the label is still shown.
    expect(deviceHistoryValues({ sample_count: 0, devices: { a: { ...device, app_not_responding: 1 } } })).toMatchObject({ [deviceSeriesKey('app_not_responding', 'iPad Air')]: 1 })
  })

  it('has no not-responding count while the freeze check has had no answered look', () => {
    const device = { device_label: 'iPad', sample_count: 0, crash_watch: true, no_hang_pending: true }
    expect(deviceHistoryValues({ sample_count: 0, devices: { a: device } })).toEqual({ [deviceSeriesKey('app_crashes', 'iPad')]: 0 })
    expect(deviceHistoryValues({ sample_count: 0, devices: { a: { ...device, no_hang_proved: true } } })).toMatchObject({ [deviceSeriesKey('app_not_responding', 'iPad')]: 0 })
  })

  it('lists the labels with a value, other devices last', () => {
    const points = [
      { time: '1', [deviceSeriesKey('cpu_pct', '__other__')]: 4, [deviceSeriesKey('cpu_pct', PIXEL)]: 30 },
      { time: '2', [deviceSeriesKey('cpu_pct', 'Galaxy S24 · Android 14 · d4e5f6')]: 22, [deviceSeriesKey('mem_pss_mb', PIXEL)]: 200 },
    ] as unknown as MetricsHistoryPoint[]
    expect(deviceSeriesLabels(points, 'cpu_pct')).toEqual(['Galaxy S24 · Android 14 · d4e5f6', PIXEL, '__other__'])
    expect(deviceLabelText('__other__')).toBe('Other devices')
  })
})

describe('live device charts', () => {
  it('builds CPU and memory charts with one line per device, only for metrics a device sent', () => {
    const charts = buildDeviceCharts([PIXEL, '__other__'], [PIXEL])
    expect(charts.map(chart => [chart.id, chart.title])).toEqual([[DEVICE_CPU_CHART_ID, 'Device CPU (%)'], [DEVICE_MEMORY_CHART_ID, 'Device memory (MB)']])
    expect(charts[0].keys?.map(key => [key.k, key.n])).toEqual([[deviceSeriesKey('cpu_pct', PIXEL), PIXEL], [deviceSeriesKey('cpu_pct', '__other__'), 'Other devices']])
    expect(charts.every(isDeviceChart)).toBe(true)
    // Monitor presets curate the static charts only; the device charts stay visible.
    expect(presetExemptChartIds(charts)).toEqual([DEVICE_CPU_CHART_ID, DEVICE_MEMORY_CHART_ID])
    expect(buildDeviceCharts([], [])).toEqual([])
  })

  it('merges the labels seen so far with a window’s, in label order with other devices last', () => {
    const seen = [PIXEL, '__other__']
    expect(mergeDeviceSeriesLabels(seen, [PIXEL])).toBe(seen)
    expect(mergeDeviceSeriesLabels(seen, [])).toBe(seen)
    expect(mergeDeviceSeriesLabels(seen, ['Galaxy S24'])).toEqual(['Galaxy S24', PIXEL, '__other__'])
  })
})

describe('the live battery chart', () => {
  it('is drawn for an iPad, which has no CPU or memory series, and for no Android device', () => {
    const ipad = 'iOS 27.3 · 3fa9c1'
    const charts = buildDeviceCharts(['Pixel 8 · Android 15'], [], [ipad, 'Pixel 8 · Android 15', 'Galaxy · Android 14'])
    expect(charts.map(chart => chart.id)).toEqual([DEVICE_CPU_CHART_ID, DEVICE_BATTERY_CHART_ID])
    expect(charts[1].keys?.map(key => key.n)).toEqual([ipad])
    expect(isDeviceChart(charts[1])).toBe(true)
  })
})
