// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import MonitorRuleEditor from './MonitorRuleEditor'
import type { MonitorRule } from '../types/runMonitoring'
const request = vi.hoisted(() => vi.fn())
const api = vi.hoisted(() => ({ createDynatraceOperation: vi.fn(), getDynatraceOperation: vi.fn() }))
vi.mock('../hooks/apiClient', () => ({ request }))
vi.mock('../hooks/api/useDynatraceConnectionsApi', () => ({ useDynatraceConnectionsApi: () => api }))
const monitoring = vi.hoisted(() => ({ enabled: true }))
vi.mock('./useMonitoringCapabilities', () => ({ useMonitoringEnabled: () => monitoring.enabled }))
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
it('does not ask for monitor sources when the project has no run monitoring', async () => {
  monitoring.enabled = false
  request.mockReset()
  const container = document.createElement('div'); document.body.appendChild(container); const root = createRoot(container)
  try {
    await act(async () => root.render(<MonitorRuleEditor projectId="project" value={[]} onChange={() => undefined} />))
    expect(request).not.toHaveBeenCalled()
  } finally {
    act(() => root.unmount()); container.remove(); monitoring.enabled = true
  }
})
it('selects an exact native Dynatrace series from preview without combining entity/resolution identities', async () => {
  const rule: MonitorRule = { source_id: 'source', metric: 'cpu', unit: '%', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0, evaluation_operation: 'time_average' }
  const source = { id: 'source', name: 'CPU', pack: 'dynatrace', enabled: true, connection_id: 'connection', dynatrace: { metrics: [{ name: 'cpu', metric_selector: 'builtin:host.cpu.usage', aggregation: 'avg', unit: '%', semantics: 'gauge' }] } }
  request.mockResolvedValue([source])
  const meta = { name: 'dynatrace', backend: 'classic', metric_id: 'metrics:fixture', entity_ids: { host: 'HOST-0123456789ABCDEF' }, statistic: 'time_average', resolution_seconds: 60 }
  const point = { source: 'source', metric_name: 'cpu', unit: '%', value: 0, quality: 'valid', dimensions: meta.entity_ids, timestamp_utc: '2026-10-03T12:00:00Z', provider: meta }
  api.createDynatraceOperation.mockResolvedValue({ id: 'op', kind: 'preview', status: 'complete', result: { preview: { points: [point, { ...point, timestamp_utc: '2026-10-03T12:01:00Z' }] } } })
  let selected: MonitorRule[] = []
  function Wrapper() { const [rules, setRules] = useState([rule]); selected = rules; return <MonitorRuleEditor projectId="project" value={rules} onChange={setRules} /> }
  const container = document.createElement('div'); document.body.appendChild(container); const root = createRoot(container)
  try {
    await act(async () => root.render(<Wrapper />))
    expect(container.textContent).toContain('Provider-pinned metric SLAs')
    await act(async () => [...container.querySelectorAll('button')].find(button => button.textContent === 'Preview exact series for pinned SLA 1')!.click())
    const buttons = [...container.querySelectorAll('button')].filter(button => button.textContent?.startsWith('Use cpu'))
    expect(buttons).toHaveLength(1)
    await act(async () => buttons[0].click())
    expect(selected[0]).toMatchObject({ provider: 'dynatrace', backend: 'classic', metric_id: 'metrics:fixture', source_statistic: 'time_average', resolution_seconds: 60, unit: '%', entity_ids: meta.entity_ids, dimensions: meta.entity_ids })
    expect(api.createDynatraceOperation).toHaveBeenCalledWith('project', 'connection', { kind: 'preview', source_id: source.id })
    const metric = [...container.querySelectorAll('label')].find(label => label.textContent?.startsWith('Pinned SLA 1 metric'))!.querySelector('select')!
    await act(async () => { metric.value = ''; metric.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(selected[0].metric_id).toBeUndefined()
    expect(selected[0].entity_ids).toBeUndefined()
    expect(selected[0].dimensions).toBeUndefined()
    expect(selected[0].evaluation_operation).toBeUndefined()
  } finally { act(() => root.unmount()); container.remove(); vi.clearAllMocks() }
})

it('selects declared whole-window Grail catalog metadata without freezing preview resolution', async () => {
  const rule: MonitorRule = { source_id: 'source', metric: 'errors', unit: 'count', statistic: 'sum', comparator: 'lte', threshold: 1, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 }
  const selection = { metrics: [], grail: [{ name: 'errors', kind: 'metric', query: 'fetch logs | summarize value=count()', unit: 'count', statistic: 'sum', value_field: 'value', bucket_seconds: 0 }], problems: false, events: false, settle_seconds: 120 }
  request.mockResolvedValue([{ id: 'source', name: 'Errors', pack: 'dynatrace', enabled: true, connection_id: 'connection', dynatrace: selection }])
  api.createDynatraceOperation.mockResolvedValue({ id: 'op', kind: 'preview', status: 'complete', result: { preview: { points: [{ source: 'source', metric_name: 'errors', unit: 'count', value: 3, quality: 'valid', timestamp_utc: '2026-10-03T12:00:00Z', provider: { name: 'dynatrace', backend: 'grail', metric_id: 'grail:catalog', statistic: 'sum', resolution_seconds: 300, query_window: true } }] } } })
  let selected: MonitorRule[] = []
  function Wrapper() { const [rules, setRules] = useState([rule]); selected = rules; return <MonitorRuleEditor projectId="project" value={rules} onChange={setRules} /> }
  const container = document.createElement('div'); document.body.appendChild(container); const root = createRoot(container)
  try {
    await act(async () => root.render(<Wrapper />))
    await act(async () => [...container.querySelectorAll('button')].find(button => button.textContent === 'Preview exact series for pinned SLA 1')!.click())
    const choice = [...container.querySelectorAll('button')].find(button => button.textContent?.startsWith('Use errors'))!
    expect(choice.textContent).toContain('query window')
    await act(async () => choice.click())
    expect(selected[0]).toMatchObject({ provider: 'dynatrace', backend: 'grail', metric_id: 'grail:catalog', unit: 'count', source_statistic: 'sum' })
    expect(selected[0].resolution_seconds).toBeUndefined()
  } finally { act(() => root.unmount()); container.remove(); vi.clearAllMocks() }
})

it('fences outstanding preview creation when switching projects and does not retain the old catalog', async () => {
  const rule: MonitorRule = { source_id: 'source', metric: 'cpu', unit: '%', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 }
  const source = { id: 'source', name: 'Old project CPU', pack: 'dynatrace', enabled: true, connection_id: 'connection', dynatrace: { metrics: [{ name: 'cpu', metric_selector: 'builtin:host.cpu.usage', aggregation: 'avg', unit: '%' }] } }
  let finish!: (operation: unknown) => void
  api.createDynatraceOperation.mockReturnValue(new Promise(resolve => { finish = resolve }))
  request.mockResolvedValueOnce([source]).mockRejectedValueOnce(new Error('New project sources unavailable'))
  const container = document.createElement('div'); document.body.appendChild(container); const root = createRoot(container)
  try {
    await act(async () => root.render(<MonitorRuleEditor projectId="old-project" value={[rule]} onChange={() => {}} />))
    const previewButton = [...container.querySelectorAll('button')].find(button => button.textContent === 'Preview exact series for pinned SLA 1')!
    await act(async () => previewButton.click())
    expect(previewButton.disabled).toBe(true)
    await act(async () => root.render(<MonitorRuleEditor projectId="new-project" value={[rule]} onChange={() => {}} />))
    expect(container.textContent).not.toContain('Old project CPU')
    expect(container.textContent).toContain('Unavailable source — review required')
    await act(async () => finish({ id: 'old-op', status: 'complete', message: 'Old project preview', result: { preview: { points: [] } } }))
    expect(container.textContent).not.toContain('Old project preview')
    expect(container.querySelector('[role="status"]')).toBeNull()
    expect(api.getDynatraceOperation).not.toHaveBeenCalled()
  } finally { act(() => root.unmount()); container.remove(); vi.clearAllMocks() }
})

it('does not let an older project preview replace a newer preview or its error state', async () => {
  const rule: MonitorRule = { source_id: 'source', metric: 'cpu', unit: '%', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 }
  const source = { id: 'source', name: 'CPU', pack: 'dynatrace', enabled: true, connection_id: 'connection', dynatrace: { metrics: [{ name: 'cpu', metric_selector: 'builtin:host.cpu.usage', aggregation: 'avg', unit: '%' }] } }
  let rejectOld!: (error: Error) => void
  api.createDynatraceOperation.mockReturnValueOnce(new Promise((_, reject) => { rejectOld = reject })).mockResolvedValueOnce({ id: 'new-op', status: 'complete', message: 'Current project preview' })
  request.mockResolvedValue([source])
  const container = document.createElement('div'); document.body.appendChild(container); const root = createRoot(container)
  const clickPreview = () => [...container.querySelectorAll('button')].find(button => button.textContent === 'Preview exact series for pinned SLA 1')!.click()
  try {
    await act(async () => root.render(<MonitorRuleEditor projectId="old-project" value={[rule]} onChange={() => {}} />))
    await act(async () => clickPreview())
    await act(async () => root.render(<MonitorRuleEditor projectId="new-project" value={[rule]} onChange={() => {}} />))
    await act(async () => clickPreview())
    await act(async () => rejectOld(new Error('Obsolete preview failure')))
    expect(container.textContent).toContain('Current project preview')
    expect(container.textContent).not.toContain('Obsolete preview failure')
    expect([...container.querySelectorAll('button')].find(button => button.textContent === 'Preview exact series for pinned SLA 1')!.disabled).toBe(false)
  } finally { act(() => root.unmount()); container.remove(); vi.clearAllMocks() }
})

it.each(['success', 'error'])('ignores an obsolete operation poll %s after a new preview starts', async outcome => {
  vi.useFakeTimers()
  const rule: MonitorRule = { source_id: 'source', metric: 'cpu', unit: '%', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 }
  const source = { id: 'source', name: 'CPU', pack: 'dynatrace', enabled: true, connection_id: 'connection', dynatrace: { metrics: [{ name: 'cpu', metric_selector: 'builtin:host.cpu.usage', aggregation: 'avg', unit: '%' }] } }
  let finishPoll!: () => void
  api.getDynatraceOperation.mockReturnValue(new Promise((resolve, reject) => { finishPoll = () => outcome === 'success' ? resolve({ id: 'old-op', status: 'complete', message: 'Obsolete poll result' }) : reject(new Error('Obsolete poll error')) }))
  api.createDynatraceOperation.mockResolvedValueOnce({ id: 'old-op', status: 'running' }).mockResolvedValueOnce({ id: 'new-op', status: 'complete', message: 'New preview result' })
  request.mockResolvedValue([source])
  const container = document.createElement('div'); document.body.appendChild(container); const root = createRoot(container)
  const clickPreview = () => [...container.querySelectorAll('button')].find(button => button.textContent === 'Preview exact series for pinned SLA 1')!.click()
  try {
    await act(async () => root.render(<MonitorRuleEditor projectId="project" value={[rule]} onChange={() => {}} />))
    await act(async () => clickPreview())
    await act(async () => { await vi.advanceTimersByTimeAsync(1500) })
    expect(api.getDynatraceOperation).toHaveBeenCalledWith('project', 'connection', 'old-op', expect.objectContaining({ signal: expect.any(AbortSignal) }))
    await act(async () => clickPreview())
    expect(api.getDynatraceOperation.mock.calls[0][3].signal.aborted).toBe(true)
    await act(async () => finishPoll())
    expect(container.textContent).toContain('New preview result')
    expect(container.textContent).not.toContain('Obsolete poll')
  } finally { act(() => root.unmount()); container.remove(); vi.clearAllMocks(); vi.useRealTimers() }
})

it('distinguishes grid quantile estimates from totals and disables raw counter rules', async () => {
  request.mockResolvedValue([{ id: 'prom', name: 'Target Prometheus', pack: 'prometheus-query', enabled: true, prometheus: { queries: [
    { id: 'quantile', name: 'request_p95', unit: 'seconds', semantics: 'quantile' },
    { id: 'counter', name: 'request_counter', unit: 'count', semantics: 'counter' },
    { id: 'total', name: 'request_total', unit: 'count', semantics: 'count', terminal_expression: 'sum(increase(requests_total[{{window.duration}}]))' },
    { id: 'cpu', name: 'cpu', unit: '%', semantics: 'gauge' },
  ] } }])
  const container = document.createElement('div'); document.body.appendChild(container); const root = createRoot(container)
  function Editor() { const [rules, setRules] = useState<MonitorRule[]>([]); return <><MonitorRuleEditor projectId="p" value={rules} onChange={setRules} /><output>{JSON.stringify(rules)}</output></> }
  async function select(name: string, value: string) { const input = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith(name))!.querySelector('select')!; await act(async () => { Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(input, value); input.dispatchEvent(new Event('change', { bubbles: true })) }) }
  try {
    await act(async () => root.render(<Editor />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add provider-pinned SLA')!.click())
    await select('Pinned SLA 1 source', 'prom')
    const counter = Array.from(container.querySelectorAll('option')).find(option => option.value === 'request_counter')!
    expect(counter.disabled).toBe(true)
    await select('Pinned SLA 1 metric', 'request_p95')
    expect(container.textContent).toContain('Mean of grid quantile estimates')
    await select('Pinned SLA 1 metric', 'request_total')
    await select('Pinned SLA 1 evaluation mode', 'exact_window')
    expect(JSON.parse(container.querySelector('output')!.textContent!)[0]).toMatchObject({ query_id: 'total', statistic: 'sum', evaluation_mode: 'exact_window' })
    await select('Pinned SLA 1 metric', 'cpu')
    expect(JSON.parse(container.querySelector('output')!.textContent!)[0]).toMatchObject({ query_id: 'cpu', statistic: 'avg', evaluation_mode: 'series_points' })
    expect(Array.from(container.querySelectorAll('option')).find(option => option.value === 'sum')!.disabled).toBe(true)
  } finally { act(() => root.unmount()); container.remove(); vi.clearAllMocks() }
})


describe('Elastic monitoring criteria', () => {
let root: Root; let container: HTMLElement
beforeEach(() => { container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container); request.mockResolvedValue([{ id: 'elastic', name: 'Elastic metrics', pack: 'elastic', enabled: true, elastic: { metrics: [{ name: 'interval_count', statistic: 'count', unit: 'count', bucket_seconds: 10 }, { name: 'bucket_p99', unit: 'us', statistic: 'p99', bucket_seconds: 10 }, { name: 'final_p99', unit: 'us', statistic: 'p99', exact_window: true }], queries: [{ name: 'esql_bucket_p99', language: 'esql', kind: 'metric', statistic: 'p99', unit: 'ms', bucket_seconds: 10 }] } }]) })
afterEach(() => { act(() => root.unmount()); container.remove() })
it('re-queries native percentile metrics for exact rule values while rejecting nonexact ES|QL and bucket aggregation', async () => {
  const onChange = vi.fn()
  function Harness() { const [rules, setRules] = useState<MonitorRule[]>([{ source_id: 'elastic', metric: '', unit: '', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 }]); return <MonitorRuleEditor projectId="p" value={rules} onChange={next => { onChange(next); setRules(next) }} /> }
  await act(async () => root.render(<Harness />))
  const metric = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Pinned SLA 1 metric'))!.querySelector('select')!
  expect(Array.from(metric.options).find(option => option.value === 'bucket_p99')!.disabled).toBe(false)
  expect(Array.from(metric.options).find(option => option.value === 'esql_bucket_p99')!.disabled).toBe(true)
  await act(async () => { metric.value = 'bucket_p99'; metric.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(onChange).toHaveBeenLastCalledWith([expect.objectContaining({ metric: 'bucket_p99', unit: 'ms', statistic: 'value' })])
  await act(async () => { metric.value = 'final_p99'; metric.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(onChange).toHaveBeenLastCalledWith([expect.objectContaining({ metric: 'final_p99', unit: 'ms', statistic: 'value' })])
  const statistic = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Pinned SLA 1 statistic'))!.querySelector('select')!
  expect(statistic.value).toBe('value')
  expect(Array.from(statistic.options).find(option => option.value === 'avg')!.disabled).toBe(true)
})

it('exposes summation of native DSL interval counts', async () => {
  const onChange = vi.fn()
  function Harness() { const [rules, setRules] = useState<MonitorRule[]>([{ source_id: 'elastic', metric: '', unit: '', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 }]); return <MonitorRuleEditor projectId="p" value={rules} onChange={next => { onChange(next); setRules(next) }} /> }
  await act(async () => root.render(<Harness />))
  const metric = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Pinned SLA 1 metric'))!.querySelector('select')!
  await act(async () => { metric.value = 'interval_count'; metric.dispatchEvent(new Event('change', { bubbles: true })) })
  const statistic = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Pinned SLA 1 statistic'))!.querySelector('select')!
  expect(Array.from(statistic.options).find(option => option.value === 'sum')!.disabled).toBe(false)
  await act(async () => { statistic.value = 'sum'; statistic.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(onChange).toHaveBeenLastCalledWith([expect.objectContaining({ metric: 'interval_count', unit: 'count', statistic: 'sum' })])
})

const fillInput = async (input: HTMLInputElement, value: string) => act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value); input.dispatchEvent(new Event('input', { bubbles: true })) })
const filterInput = (row: number, part: 'name' | 'value', filter = 1) => container.querySelector<HTMLInputElement>(`[aria-label="Pinned SLA ${row} filter ${filter} ${part}"]`)!

it('edits dimensions as filter rows and keeps a half-typed row across other edits', async () => {
  const onChange = vi.fn()
  function Harness() { const [rules, setRules] = useState<MonitorRule[]>([{ source_id: 'elastic', metric: 'interval_count', unit: 'count', statistic: 'sum', comparator: 'lte', threshold: 100, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0, dimensions: { host: 'old' } }]); return <MonitorRuleEditor projectId="p" value={rules} onChange={next => { setRules(next); onChange(next) }} /> }
  await act(async () => root.render(<Harness />))
  // The raw JSON input is gone: one name and one value input per filter.
  expect(container.querySelector('[aria-label="Pinned SLA 1 entity dimensions"]')).toBeNull()
  expect(filterInput(1, 'name').value).toBe('host')
  expect(filterInput(1, 'value').value).toBe('old')
  await fillInput(filterInput(1, 'value'), 'new')
  expect(onChange).toHaveBeenLastCalledWith([expect.objectContaining({ dimensions: { host: 'new' } })])
  // A filter still being typed (a name with no value) is not written, and survives another field's edit.
  await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add filter')!.click())
  await fillInput(filterInput(1, 'name', 2), 'zone')
  expect(onChange).toHaveBeenLastCalledWith([expect.objectContaining({ dimensions: { host: 'new' } })])
  const comparator = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Pinned SLA 1 comparator'))!.querySelector('select')!
  await act(async () => { comparator.value = 'lt'; comparator.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(filterInput(1, 'name', 2).value).toBe('zone')
  await fillInput(filterInput(1, 'value', 2), 'a')
  expect(onChange).toHaveBeenLastCalledWith([expect.objectContaining({ comparator: 'lt', dimensions: { host: 'new', zone: 'a' } })])
  // Removing every filter clears the dimensions.
  for (const label of ['Remove pinned sla 1 filter 2', 'Remove pinned sla 1 filter 1']) {
    await act(async () => container.querySelector<HTMLButtonElement>(`[aria-label="${label}"]`)!.click())
  }
  expect(onChange.mock.lastCall?.[0][0].dimensions).toBeUndefined()
})

it('keeps half-typed filters with their own rows when an identical earlier SLA is removed', async () => {
  const rule: MonitorRule = { source_id: 'elastic', metric: 'interval_count', unit: 'count', statistic: 'sum', comparator: 'lte', threshold: 100, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0, dimensions: { host: 'same' } }
  function Harness() { const [rules, setRules] = useState([rule, { ...rule }, { ...rule }]); return <MonitorRuleEditor projectId="p" value={rules} onChange={setRules} /> }
  await act(async () => root.render(<Harness />))
  const addFilter = (row: number) => act(async () => Array.from(container.querySelectorAll<HTMLFieldSetElement>('fieldset[data-scenario-row-index]'))[row - 1].querySelectorAll('button').forEach(button => { if (button.textContent === 'Add filter') button.click() }))
  await addFilter(1); await fillInput(filterInput(1, 'name', 2), 'removed')
  await addFilter(3); await fillInput(filterInput(3, 'name', 2), 'retained')
  await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Remove pinned SLA 1')!.click())
  expect(container.querySelector('[aria-label="Pinned SLA 1 filter 2 name"]')).toBeNull()
  expect(filterInput(2, 'name', 2).value).toBe('retained')
})
})
