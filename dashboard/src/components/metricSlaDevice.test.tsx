// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it } from 'vitest'
import type { MetricSLA } from '../types/metricSla'
import MetricSlaFields from './MetricSlaFields'
import { DEVICE_METRICS, metricSlaApplicability, metricSlaMetricDisplayName, metricSlaSentence, validateMetricSlas } from './metricSlaModel'
import { metricSlaDeviceLines, metricSlaMonitorLines, metricSlaRouteLatencyLines, visibleMetricSlaDeviceLines } from './metricSlaChartLines'
import { formatMetricSlaFamilyLabel } from './runSetupDetailsModel'
import { buildDeviceCharts, chartPrimaryYAxisLabel } from './testExecutionChartModel'
import BaselineDevices from './baselineComparison/BaselineDevices'
import { DEVICE_REGRESSION_METRICS, deviceMeasurementText, deviceRowElementId, measurementValue, verdictAdvice, verdictBlockers, type ComparisonSnapshot } from './baselineComparison/model'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
let container: HTMLElement; let root: Root
beforeEach(() => { container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container) })
afterEach(async () => { await act(async () => root.unmount()); container.remove() })

const crashGate: MetricSLA = { id: 'no-crashes', family: 'device', metric: 'app_crashes', unit: 'count', statistic: 'max', comparator: 'eq', threshold: 0, severity: 'fail', enabled: true }

it('validates device SLAs against the device catalogue', () => {
  expect(validateMetricSlas([crashGate], { prefix: 'p', limit: 64, scope: 'default' })).toEqual([])
  const memory: MetricSLA = { ...crashGate, id: 'memory', metric: 'mem_pss_mb', unit: 'MiB', comparator: 'lte', threshold: 400, dimensions: { device_label: 'pixel-7' } }
  expect(validateMetricSlas([memory], { prefix: 'p', limit: 64, scope: 'scenario' })).toEqual([])
  const messages = (sla: MetricSLA) => validateMetricSlas([sla], { prefix: 'p', limit: 64, scope: 'scenario' }).map(issue => issue.message).join(' | ')
  expect(messages({ ...crashGate, statistic: 'min' })).toContain('no minimum')
  expect(messages({ ...crashGate, unit: 'percent' })).toContain('measured in count')
  expect(messages({ ...crashGate, metric: 'cpu_usage' })).toContain('device metric')
  expect(messages({ ...crashGate, source_id: 'src' })).toContain('cannot name a monitor source')
  expect(messages({ ...crashGate, dimensions: { host: 'a' } })).toContain('device_label')
  expect(metricSlaMetricDisplayName(crashGate)).toBe('device app crashes')
  expect(metricSlaSentence(crashGate)).toContain('device app crashes')
  expect(formatMetricSlaFamilyLabel('device')).toBe('Device')
  // A device SLA needs no monitor: it never blocks a start because monitoring is off.
  expect(metricSlaApplicability(crashGate, { sources: [], monitoringEnabled: false, subject: 'scenario', owner: 'scenario' }).state).not.toBe('blocks_start')
  expect(DEVICE_METRICS.map(entry => entry.metric)).toEqual(['app_crashes', 'app_not_responding', 'mem_pss_mb', 'mem_pss_growth_mb', 'cpu_pct', 'battery_drop_pct', 'janky_frames_pct'])
})

it('offers the device family and starts it as the crash gate', async () => {
  let latest: MetricSLA = { id: 'x', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'min', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true }
  function Host() {
    const [sla, setSla] = useState(latest)
    return <MetricSlaFields sla={sla} field="f" name="Metric SLA 1" scope="scenario" onChange={patch => setSla(current => { latest = { ...current, ...patch }; return latest })} />
  }
  await act(async () => root.render(<Host />))
  const family = container.querySelector<HTMLSelectElement>('[aria-label="Metric SLA 1 family"]')!
  expect(Array.from(family.options).map(option => option.value)).toContain('device')
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(family, 'device')
    family.dispatchEvent(new Event('change', { bubbles: true }))
  })
  expect(latest).toMatchObject({ family: 'device', metric: 'app_crashes', unit: 'count', statistic: 'max', comparator: 'eq', threshold: 0 })
  const metric = container.querySelector<HTMLSelectElement>('[aria-label="Metric SLA 1 metric"]')!
  expect(Array.from(metric.options).map(option => option.textContent)).toContain('Device app memory (PSS) (Android only)')
  expect(Array.from(metric.options).map(option => option.textContent)).toContain('Device app crashes')
  expect(container.textContent).toContain('measured on Android only')
  expect(container.textContent).toContain('Judged for each device')
  expect(container.querySelector<HTMLInputElement>('[aria-label="Metric SLA 1 minimum coverage (%)"]')!.placeholder).toBe('60')
})

it('does not carry the crash gate to a metric it does not fit', async () => {
  let latest: MetricSLA = crashGate
  function Host() {
    const [sla, setSla] = useState(latest)
    return <MetricSlaFields sla={sla} field="f" name="Metric SLA 1" scope="scenario" onChange={patch => setSla(current => { latest = { ...current, ...patch }; return latest })} />
  }
  const choose = async (label: string, value: string) => {
    const select = container.querySelector<HTMLSelectElement>(`[aria-label="Metric SLA 1 ${label}"]`)!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(select, value)
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
  }
  await act(async () => root.render(<Host />))
  // Not-responding events are counted the same way: the gate stays.
  await choose('metric', 'app_not_responding')
  expect(latest).toMatchObject({ metric: 'app_not_responding', comparator: 'eq', threshold: 0 })
  // "Maximum memory equal to 0 MiB" would fail every run: the form asks for a limit.
  await choose('metric', 'mem_pss_mb')
  expect(latest).toMatchObject({ metric: 'mem_pss_mb', unit: 'MiB', comparator: 'lte', threshold: Number.NaN })
  expect(validateMetricSlas([latest], { prefix: 'p', limit: 64, scope: 'scenario' }).map(issue => issue.field)).toEqual(['p.0.threshold'])
  for (const family of ['network_latency', 'monitor'] as const) {
    // Choosing the device family starts the SLA as the gate again.
    await choose('family', 'network_latency')
    await choose('family', 'device')
    expect(latest).toMatchObject({ metric: 'app_crashes', comparator: 'eq', threshold: 0 })
    await choose('family', family)
    expect(latest).toMatchObject({ family, comparator: 'lte', threshold: Number.NaN })
  }
  // "At most 0" is the same gate.
  latest = { ...crashGate, comparator: 'lte', threshold: 0 }
  await act(async () => root.unmount())
  root = createRoot(container)
  await act(async () => root.render(<Host />))
  await choose('metric', 'mem_pss_mb')
  expect(latest).toMatchObject({ metric: 'mem_pss_mb', comparator: 'lte', threshold: Number.NaN })
  // A limit the author set stays.
  latest = { ...crashGate, comparator: 'lte', threshold: 3 }
  await act(async () => root.unmount())
  root = createRoot(container)
  await act(async () => root.render(<Host />))
  await choose('metric', 'mem_pss_mb')
  expect(latest).toMatchObject({ comparator: 'lte', threshold: 3 })
})

it('accepts a device label filter as long as the server does', async () => {
  const labelled = (value: string, patch: Partial<MetricSLA> = {}): MetricSLA => ({ ...crashGate, dimensions: { device_label: value }, ...patch })
  const issues = (sla: MetricSLA) => validateMetricSlas([sla], { prefix: 'p', limit: 64, scope: 'scenario' }).map(issue => issue.message).join(' | ')
  expect(issues(labelled('é'.repeat(192)))).toBe('')
  expect(issues(labelled('é'.repeat(193)))).toContain('384 bytes')
  // Every other filter keeps its 128 bytes, a monitor's own device_label among them.
  expect(issues(labelled('a'.repeat(129), { family: 'monitor', metric: 'cpu_usage', unit: 'percent' }))).toContain('128 bytes')
  await act(async () => root.render(<MetricSlaFields sla={labelled('pixel-7')} field="f" name="Metric SLA 1" scope="scenario" onChange={() => {}} />))
  expect(container.querySelector<HTMLInputElement>('[aria-label="Metric SLA 1 filter 1 value"]')!.maxLength).toBe(384)
  expect(container.querySelector<HTMLInputElement>('[aria-label="Metric SLA 1 filter 1 name"]')!.maxLength).toBe(128)
})

it('draws device CPU and memory limits only on the device charts', () => {
  const cpu: MetricSLA = { ...crashGate, id: 'cpu', metric: 'cpu_pct', unit: 'percent', statistic: 'avg', comparator: 'lte', threshold: 80 }
  const pinned: MetricSLA = { ...crashGate, id: 'memory', metric: 'mem_pss_mb', unit: 'MiB', comparator: 'lte', threshold: 400, severity: 'warning', dimensions: { device_label: 'pixel-7' } }
  const lines = metricSlaDeviceLines([crashGate, cpu, pinned])
  expect(lines.map(line => line.metric)).toEqual(['cpu_pct', 'mem_pss_mb'])
  expect(visibleMetricSlaDeviceLines(lines, 'mem_pss_mb', label => label === 'galaxy')).toEqual([])
  expect(visibleMetricSlaDeviceLines(lines, 'mem_pss_mb', label => label === 'pixel-7')[0]).toMatchObject({ y: 400, deviceLabel: 'pixel-7' })
  // Two SLAs on one limit draw one line, ranked as a fail when either fails the run, so the cap does not drop it.
  const limit = (threshold: number): MetricSLA => ({ ...cpu, id: `cpu-${threshold}`, threshold })
  const merged = metricSlaDeviceLines([{ ...cpu, severity: 'warning' }, { ...cpu, id: 'cpu-max', statistic: 'max' }, limit(85), limit(90), limit(95)])
  expect(merged).toHaveLength(4)
  expect(visibleMetricSlaDeviceLines(merged, 'cpu_pct', () => true).map(line => line.y)).toEqual([80, 85, 90])
  // The other families' charts ignore device SLAs.
  expect(metricSlaRouteLatencyLines([cpu])).toEqual([])
  expect(metricSlaMonitorLines([cpu], { metric_name: 'cpu_pct', unit: 'percent' })).toEqual([])
  const charts = buildDeviceCharts(['pixel-7'], ['pixel-7'])
  expect(charts.map(chart => chartPrimaryYAxisLabel(chart))).toEqual(['Device CPU (%)', 'Memory PSS (MB)'])
})

it('lists baseline device rows with unmatched ones qualified', async () => {
  expect(DEVICE_REGRESSION_METRICS).toEqual(['device_ui_p90', 'device_launch_p90'])
  const measurement = (device: Record<string, unknown>) => ({ samples: 150, successes: 150, errors: 0, mean: 0, min: 0, max: 0, p50: 0, p90: 800, p95: 0, p99: 0, throughput: 0, successful_throughput: 0, error_pct: 0, coverage_pct: 100, instances: 1, device: { device: 'pixel-7', ...device } })
  expect(deviceMeasurementText(measurement({ step: 'Launch app', launch: true, launch_p90_ms: 1500, ui_samples: 120 }))).toBe('launch P90 1500 ms · 120 samples')
  expect(deviceMeasurementText(measurement({ memory_max_mb: 412, crashes: 1 }))).toBe('memory max 412.0 MiB · 1 crash')
  expect(deviceMeasurementText(measurement({ crashes: 0, not_responding_unavailable: 'not measured on iOS' }))).toBe('0 crashes · not responding not measured on iOS')
  // A missing crash count says why, beside the figures the row has; a shared label's memory says what it covers.
  expect(deviceMeasurementText(measurement({ memory_max_mb: 74.4, unavailable: 'crash detection was off' }))).toBe('memory max 74.4 MiB · crashes not available: crash detection was off')
  expect(deviceMeasurementText(measurement({ memory_max_mb: 97.9, memory_label_shared: true, crashes: 0 }))).toBe('memory max 97.9 MiB (over every VUser on this device label) · 0 crashes')
  const snapshot: Pick<ComparisonSnapshot, 'devices' | 'baselines'> = {
    baselines: [{ id: 'b', name: 'Baseline', release_id: '', release_name: '', scenario_id: 's', status: 'COMPLETE', vusers: 1, peak_vusers: 1, pinned: false, archive_available: true }],
    devices: [
      { id: 'device/0', name: 'Login', group: 'devices', device: 'pixel-7', source: 'device', unit: 'ms', current: measurement({ step: 'Login', ui_p90_ms: 800, ui_samples: 150 }), baselines: { b: { measurement: measurement({ step: 'Login', ui_p90_ms: 600, ui_samples: 160 }), qualification: [], approximate: false, delta: 200 } } },
      { id: 'device/1', name: 'Login', group: 'devices', device: 'galaxy-s23', source: 'device', unit: 'ms', current: measurement({ device: 'galaxy-s23', step: 'Login', ui_p90_ms: 900, ui_samples: 10 }), baselines: { b: { qualification: ['Device or step absent from one run: listed, not part of the regression verdict'], approximate: false } } },
    ],
  }
  await act(async () => root.render(<BaselineDevices snapshot={snapshot} />))
  expect(container.textContent).toContain('800 ms150 samples')
  expect(container.textContent).toContain('+200 ms')
  expect(container.textContent).toContain('Not in this run')
  expect(container.textContent).toContain('absent from one run')
  // Only a row paired by its place in a device list says so.
  expect(container.textContent).not.toContain("place in the list")
  const listed = snapshot.devices!.map(row => ({ ...row, device: `${row.device} · #2` }))
  await act(async () => root.render(<BaselineDevices snapshot={{ ...snapshot, devices: listed }} />))
  expect(container.querySelector(`#${deviceRowElementId('device/0')} th`)?.textContent).toContain("Paired by the device's place in the list: after a reorder this compares two different phones.")
  expect(container.querySelector(`#${deviceRowElementId('device/1')} th`)?.textContent).not.toContain('Paired by')
  // A run whose report could not be read did not lack the device.
  await act(async () => root.render(<BaselineDevices snapshot={{ ...snapshot, baselines: [{ ...snapshot.baselines[0], devices_unavailable: 'device observer rows are unavailable (the run report could not be read)' }] }} />))
  expect(container.textContent).toContain('Not available')
  expect(container.textContent).not.toContain('Not in this run')
  // The verdict note counts only the rows the asked-for metric judges, and says what helps a launch mix.
  const mix = 'Launch times mix cold and warm launches: the current run has 30 cold and 170 warm, the baseline has 4 cold and 196 warm'
  const noted = (evidence: Record<string, string>[], metric = 'device_launch_p90') => ({ ...snapshot, current: snapshot.baselines[0], setup: [], transactions: [], request: { regression_metrics: [metric] }, verdict: { status: 'not_evaluated', metrics: [metric], evidence },
    devices: [{ ...snapshot.devices![0], id: 'device/7', name: 'Launch app', current: measurement({ step: 'Launch app', launch: true, launch_p90_ms: 1500, ui_samples: 200 }), baselines: { b: { qualification: [mix], approximate: false } } }] }) as unknown as ComparisonSnapshot
  const mixed = noted([{ row_id: 'device/7', baseline_id: 'b', metric: 'device_launch_p90', status: 'not_evaluated', reason: 'Too few samples: 60 and 60 device UI times (100 needed on each side)' }])
  expect(verdictBlockers(mixed).join(' ')).toContain('Launch times mix')
  expect(verdictAdvice(mixed)).toContain('at least 95% of them in one mode')
  // Another metric, or an acceptance filter, left the launch row out: it held nothing back.
  for (const metric of ['device_ui_p90', 'device_launch_p90']) {
    const other = noted([{ row_id: 'device/3', baseline_id: 'b', metric, status: 'not_evaluated', reason: 'Too few samples' }], metric)
    expect(verdictBlockers(other).join(' ')).not.toContain('Launch times mix')
    expect(verdictAdvice(other)).not.toContain('95%')
  }
  await act(async () => root.render(<BaselineDevices snapshot={snapshot} />))
  // A device finding's "View evidence" scrolls to its row: the row carries the id the finding names.
  const row = container.querySelector<HTMLTableRowElement>(`#${deviceRowElementId('device/0')}`)
  expect(row?.querySelector('th')?.textContent).toBe('pixel-7devices')
  // A device row's generic latency statistics are not measurements (LAB-2).
  const whole = { ...measurement({ memory_max_mb: 412 }), available_statistics: ['samples', 'successes', 'errors', 'error_pct'] }
  expect(measurementValue(whole, 'mean')).toBeUndefined()
  expect(measurementValue(whole, 'p90')).toBeUndefined()
  expect(measurementValue(whole, 'samples')).toBe(150)
})

it('labels a simulator beside a comparison\'s device figures and lists how the iPad\'s conditions differ', async () => {
  const measurement = (kind?: string) => ({ samples: 150, successes: 150, errors: 0, mean: 0, min: 0, max: 0, p50: 0, p90: 800, p95: 0, p99: 0, throughput: 0, successful_throughput: 0, error_pct: 0, coverage_pct: 100, instances: 1, device: { device: 'iPad', step: 'Login', ui_p90_ms: 800, ui_samples: 150, device_kind: kind } })
  expect(deviceMeasurementText(measurement('simulator'))).toBe('UI P90 800 ms · 150 samples · simulator, not iPad performance')
  expect(deviceMeasurementText(measurement('not_confirmed'))).toBe('UI P90 800 ms · 150 samples · device not confirmed')
  expect(deviceMeasurementText(measurement('real'))).toBe('UI P90 800 ms · 150 samples')
  const note = 'Release 1: not in the same conditions in both runs (orientation portrait in the current run, landscape in the baseline): iOS 26.1 · 0a1b2c.'
  const snapshot = {
    baselines: [{ id: 'b', name: 'Release 1', release_id: '', release_name: '', scenario_id: 's', status: 'COMPLETE', vusers: 1, peak_vusers: 1, pinned: false, archive_available: true }],
    devices: [{ id: 'device/0', name: 'Login', group: 'devices', device: 'iPad', source: 'device', unit: 'ms', current: measurement('real'), baselines: {} }],
  }
  await act(async () => root.render(<BaselineDevices snapshot={{ ...snapshot, device_notes: [note] }} />))
  expect([...container.querySelectorAll('ul[aria-label="Device conditions"] li')].map(item => item.textContent)).toEqual([note])
  await act(async () => root.render(<BaselineDevices snapshot={snapshot} />))
  expect(container.querySelector('ul[aria-label="Device conditions"]')).toBeNull()
})

it('states the setup differences of device rows once, and keeps a row’s own notes in its cell', async () => {
  const measurement = { samples: 150, successes: 150, errors: 0, mean: 0, min: 0, max: 0, p50: 0, p90: 800, p95: 0, p99: 0, throughput: 0, successful_throughput: 0, error_pct: 0, coverage_pct: 100, instances: 1, device: { device: 'iPad', step: 'Login', ui_p90_ms: 800, ui_samples: 150 } }
  const run = (id: string) => ({ id, name: `Release ${id}`, release_id: '', release_name: '', scenario_id: 's', status: 'COMPLETE', vusers: 1, peak_vusers: 1, pinned: false, archive_available: true })
  const cell = (more: string[]) => ({ measurement, qualification: ['Group HTTP / VUsers unverified', 'Baseline run did not complete', ...more], approximate: false })
  const row = (id: string, more: string[]) => ({ id, name: id, group: 'devices', device: 'iPad', source: 'device', unit: 'ms', current: measurement, baselines: { b: cell(more) } })
  const snapshot = { baselines: [run('b')], setup: [{ baseline_id: 'b', field: 'Group HTTP / VUsers', current: '', baseline: '', status: 'unverified' }], devices: [row('device/0', ['Fewer than 100 device UI samples']), row('device/1', [])] }
  await act(async () => root.render(<BaselineDevices snapshot={snapshot} />))
  expect([...container.querySelectorAll('ul[aria-label="Differences between the runs"] li')].map(item => item.textContent)).toEqual(['All rows against Release b: Group HTTP / VUsers unverified; Baseline run did not complete.'])
  const body = container.querySelector('tbody')!.textContent
  expect(body).toContain('Fewer than 100 device UI samples')
  expect(body).not.toContain('Group HTTP')
  expect(body).not.toContain('did not complete')
  expect(container.querySelectorAll('ul[aria-label="How device rows are compared"] li')).toHaveLength(5)
})
