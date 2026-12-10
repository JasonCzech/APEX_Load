// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { RunMonitorSources, ScenarioMonitorBindings } from './RunMonitoring'
import { RunMonitorTimeline } from './RunMonitorTimeline'
import type { AnalysisPoint } from '../types/analysis'

const request = vi.hoisted(() => vi.fn())
vi.mock('../hooks/apiClient', () => ({ request }))
vi.mock('./MonitorTimelinePlot', () => ({ default: ({ points, slaLines }: { points: AnalysisPoint[]; slaLines?: Array<{ label: string }> }) => <div data-chart-node={points[0]?.dimensions?.node} data-chart-sla-lines={(slaLines ?? []).map(line => line.label).join('|')} /> }))
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
let container: HTMLElement; let root: Root
beforeEach(() => { container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container); request.mockReset() })
afterEach(() => { act(() => root.unmount()); container.remove(); vi.useRealTimers() })

it('saves revisioned scenario bindings with required readiness', async () => {
  request.mockImplementation(async (path: string, opts?: { method?: string; body?: string }) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('monitor-sources')) return [{ id: 'source', name: 'Linux host', pack: 'linux-hosts' }]
    if (opts?.method === 'PUT') return { ...JSON.parse(opts.body!), revision: 8 }
    return { revision: 7, sources: [{ source_id: 'source', required: false }] }
  })
  const onDirtyChange = vi.fn()
  await act(async () => root.render(<ScenarioMonitorBindings projectId="p" scenarioId="scenario" canEdit onDirtyChange={onDirtyChange} />))
  expect(onDirtyChange).toHaveBeenLastCalledWith(false)
  const required = container.querySelectorAll<HTMLInputElement>('input[type=checkbox]')[1]
  await act(async () => required.click())
  expect(onDirtyChange).toHaveBeenLastCalledWith(true)
  await act(async () => container.querySelector('button')!.click())
  expect(onDirtyChange).toHaveBeenLastCalledWith(false)
  expect(request).toHaveBeenCalledWith('/scenarios/scenario/monitor-bindings', expect.objectContaining({ method: 'PUT', body: JSON.stringify({ revision: 7, sources: [{ source_id: 'source', required: true }] }) }))
  expect(container.textContent).toContain('Monitor bindings saved.')
})

it('presents the editor\'s scenario tag and hands a stale tag back to the editor', async () => {
  const saved = vi.fn(); const changed = vi.fn()
  let fail = false
  request.mockImplementation(async (path: string, opts?: { method?: string; body?: string }) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('monitor-sources')) return [{ id: 'source', name: 'Linux host', pack: 'linux-hosts' }]
    if (opts?.method === 'PUT') {
      if (fail) throw Object.assign(new Error('scenario authored content changed; reload before applying changes'), { status: 412 })
      return { ...JSON.parse(opts.body!), revision: 8 }
    }
    return { revision: 7, sources: [] }
  })
  const tag = `"scenario-authoring-v1:scn-v1-${'a'.repeat(64)}"`
  await act(async () => root.render(<ScenarioMonitorBindings projectId="p" scenarioId="scenario" canEdit scenarioTag={tag} onSaved={saved} onScenarioChanged={changed} />))
  await act(async () => container.querySelector('button')!.click())
  expect(request).toHaveBeenLastCalledWith('/scenarios/scenario/monitor-bindings', expect.objectContaining({ method: 'PUT', headers: { 'If-Match': tag } }))
  expect(saved).toHaveBeenCalledOnce()
  expect(changed).not.toHaveBeenCalled()
  fail = true
  await act(async () => container.querySelector('button')!.click())
  expect(changed).toHaveBeenCalledOnce()
  expect(saved).toHaveBeenCalledOnce()
  expect(container.textContent).toContain('The scenario changed after this builder loaded it')
})

it('exposes credential enrollment only for remote adapters', async () => {
  request.mockImplementation(async (path: string) => path.includes('capabilities') ? { monitoring_enabled: true } : path.includes('collectors?') ? { collectors: [] } : [])
  await act(async () => root.render(<RunMonitorSources projectId="p" canManage />))
  const pack = container.querySelectorAll('select')[1]
  await act(async () => { pack.value = 'ssh-linux'; pack.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(container.textContent).toContain('Collector X25519 public key')
  expect(container.textContent).toContain('Project credential secret name')
  await act(async () => { pack.value = 'otel-metrics'; pack.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(container.textContent).not.toContain('Collector X25519 public key')
})


it('says why a source cannot be saved and points to Collectors when none is registered', async () => {
  request.mockImplementation(async (path: string) => path.includes('capabilities') ? { monitoring_enabled: true } : path.includes('collectors?') ? { collectors: [] } : [])
  await act(async () => root.render(<RunMonitorSources projectId="p" canManage />))
  const save = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save monitor source') as HTMLButtonElement
  expect(save.disabled).toBe(true)
  expect(document.getElementById(save.getAttribute('aria-describedby') || '')?.textContent).toBe('Enter a name for the source.')
  const name = container.querySelector('input') as HTMLInputElement
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(name, 'Hosts')
    name.dispatchEvent(new Event('input', { bubbles: true }))
  })
  expect(document.getElementById(save.getAttribute('aria-describedby') || '')?.textContent).toBe('Register a collector for this project first.')
  expect(container.querySelector('.run-monitor-empty-collector')?.textContent).toContain('No collector is registered')
})

it('preserves an existing management pack and clears its identity when creating a new source or switching projects', async () => {
  const scope = { version: 1, kind: 'kafka_offsets', provider: 'broker', isolation: 'read_uncommitted', entities: [{ kafka: { topic: 'orders', partition: 0, group: 'workers' } }] }
  const source = { id: 'managed', project_id: 'a', name: 'Approved offsets', revision: 4, collector_id: 'collector', pack: 'kafka-offsets', interval_seconds: 10, enabled: true, destination: 'management://broker', management_scope: scope, management_identity: { mode: 'anonymous', principal: 'approved', policy_revision: 'v1' } }
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('collectors?')) return { collectors: [] }
    if (path.includes('management-state')) return { state: 'unavailable' }
    return path.includes('/projects/a/') ? [source] : []
  })
  const click = async (label: string) => act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === label)!.click())
  await act(async () => root.render(<RunMonitorSources projectId="a" canManage />))
  await click('Edit Approved offsets')
  const pack = container.querySelectorAll('select')[1]
  expect(pack.value).toBe('kafka-offsets')
  expect(container.querySelector<HTMLInputElement>('label input[value="management://broker"]')?.value).toBe('management://broker')
  await click('New source')
  expect(pack.value).toBe('linux-hosts')
  expect(container.textContent).not.toContain('Management collection ownership')
  await click('Edit Approved offsets')
  await act(async () => root.render(<RunMonitorSources projectId="b" canManage />))
  expect(container.querySelector<HTMLInputElement>('input')?.value).toBe('')
  expect(container.querySelectorAll('select')[1].value).toBe('linux-hosts')
  expect(container.textContent).not.toContain('Approved offsets')
  expect(container.textContent).not.toContain('Management collection ownership')
})


it('offers only executable enabled management packs and sends the separate pinned identity', async () => {
  const scope = { version: 1, kind: 'kafka_offsets', provider: 'cluster-id', isolation: 'read_committed', entities: [{ kafka: { topic: 'orders', partition: 0, group: 'workers' } }] }
  const source = { id: 'managed', project_id: 'p', name: 'Approved offsets', revision: 4, collector_id: 'collector', pack: 'kafka-offsets', interval_seconds: 10, enabled: true, destination: 'management://broker', collector_public_key: 'public-key', management_scope: scope, management_identity: { mode: 'sasl_plain', principal: 'reader', policy_revision: 'v1', credential_ref: 'management-secret', credential_version: 'saved-version' } }
  request.mockImplementation(async (path: string, options?: { method?: string; body?: string }) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true, messaging_management_enabled: true, messaging_management_packs: ['kafka-offsets', 'unimplemented-pack'] }
    if (path.includes('collectors?')) return { collectors: [{ id: 'collector', name: 'Collector', health: 'healthy' }] }
    if (path.includes('management-state')) return { state: 'unavailable' }
    if (options?.method === 'PUT') return { ...JSON.parse(options.body!), revision: 5 }
    return [source]
  })
  await act(async () => root.render(<RunMonitorSources projectId="p" canManage />))
  const pack = container.querySelectorAll('select')[1]
  expect(Array.from(pack.options).map(option => option.value)).toContain('kafka-offsets')
  expect(Array.from(pack.options).map(option => option.value)).not.toContain('unimplemented-pack')
  await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit Approved offsets')!.click())
  const label = Array.from(container.querySelectorAll('label')).find(element => element.textContent?.startsWith('Management credential project-secret reference'))!
  await act(async () => { const input = label.querySelector('input')!; Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'rotated-secret'); input.dispatchEvent(new Event('input', { bubbles: true })); input.dispatchEvent(new Event('change', { bubbles: true })) })
  await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save monitor source')!.click())
  const mutation = request.mock.calls.find(([, options]) => options?.method === 'PUT')!
  const payload = JSON.parse(mutation[1].body)
  expect(payload.management_identity).toEqual({ mode: 'sasl_plain', principal: 'reader', policy_revision: 'v1', credential_ref: 'rotated-secret' })
  expect(payload.credential_ref).toBeUndefined()
  expect(payload.management_scope).toEqual(scope)
})

it('does not offer management creation when the project flag or executable inventory is absent', async () => {
  for (const capability of [{ messaging_management_enabled: false, messaging_management_packs: ['kafka-offsets'] }, { messaging_management_enabled: true, messaging_management_packs: [] }]) {
    request.mockImplementation(async (path: string) => path.includes('capabilities') ? { monitoring_enabled: true, ...capability } : path.includes('collectors?') ? { collectors: [] } : [])
    await act(async () => root.render(<RunMonitorSources projectId={JSON.stringify(capability)} canManage />))
    expect(Array.from(container.querySelectorAll('select')[1].options).map(option => option.value)).not.toContain('kafka-offsets')
  }
})

it('lets operators select individual entity series instead of merging wildcard metric results', async () => {
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true, diagnostics_enabled: false }
    if (path.endsWith('/monitors')) return [{ id: 'run:apm', source: { id: 'apm', name: 'APM', pack: 'appdynamics' }, state: 'stopped', next_sequence: 1 }]
    if (path.includes('monitor-evidence')) return { evidence: [], has_more: false, after_key: '' }
    if (path.includes('monitor-series')) return { points: [1, 2].map(node => ({ source: 'apm', metric_name: 'cpu', value: node * 5, unit: '%', quality: 'valid', timestamp_utc: '2026-10-03T12:00:00Z', dimensions: { node: String(node) }, provider: { name: 'appdynamics', statistic: 'value', resolution_seconds: 60, settled: true, bucket_start: '2026-10-03T12:00:00Z', bucket_end: '2026-10-03T12:01:00Z' } })), has_more: false }
    return []
  })
  await act(async () => root.render(<RunMonitorTimeline projectId="p" testId="run" history={[]} />))
  const source = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Monitor source'))!.querySelector('select')!
  await act(async () => { source.value = 'apm'; source.dispatchEvent(new Event('change', { bubbles: true })) })
  const metric = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Metric name'))!.querySelector('input')!
  await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(metric, 'cpu'); metric.dispatchEvent(new Event('input', { bubbles: true })) })
  await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Refresh monitor overlay')!.click())
  const series = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Observed monitor series'))!.querySelector('select')!
  expect(series.options).toHaveLength(2); expect(container.querySelector('[data-chart-node]')?.getAttribute('data-chart-node')).toBe('1')
  await act(async () => { series.value = series.options[1].value; series.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(container.querySelector('[data-chart-node]')?.getAttribute('data-chart-node')).toBe('2')
  expect(container.textContent).toContain('1 valid / 1 observed samples in the selected series')
  expect(container.textContent).toContain('resolution 60 seconds')
})


it('draws a metric SLA limit only on the monitor series it judges', async () => {
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true, diagnostics_enabled: false }
    if (path.endsWith('/monitors')) return [{ id: 'run:apm', source: { id: 'apm', name: 'APM', pack: 'appdynamics' }, state: 'stopped', next_sequence: 1 }]
    if (path.includes('monitor-evidence')) return { evidence: [], has_more: false, after_key: '' }
    if (path.includes('monitor-series')) return { points: [1, 2].map(node => ({ source: 'apm', metric_name: 'cpu', value: node * 5, unit: '%', quality: 'valid', timestamp_utc: '2026-10-03T12:00:00Z', dimensions: { node: String(node) }, provider: { name: 'appdynamics', statistic: 'value', resolution_seconds: 60, settled: true, bucket_start: '2026-10-03T12:00:00Z', bucket_end: '2026-10-03T12:01:00Z' } })), has_more: false }
    return []
  })
  const metricSlas = [{ id: 'cpu', family: 'monitor', metric: 'cpu', unit: '%', statistic: 'max', comparator: 'lt', threshold: 8, dimensions: { node: '2' } }]
  await act(async () => root.render(<RunMonitorTimeline projectId="p" testId="run" history={[]} metricSlas={metricSlas} />))
  const source = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Monitor source'))!.querySelector('select')!
  await act(async () => { source.value = 'apm'; source.dispatchEvent(new Event('change', { bubbles: true })) })
  const metric = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Metric name'))!.querySelector('input')!
  await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(metric, 'cpu'); metric.dispatchEvent(new Event('input', { bubbles: true })) })
  await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Refresh monitor overlay')!.click())
  const series = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Observed monitor series'))!.querySelector('select')!
  const limits = () => container.querySelector('[data-chart-node]')?.getAttribute('data-chart-sla-lines')
  expect(limits()).toBe('')
  await act(async () => { series.value = series.options[1].value; series.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(limits()).toBe('SLA < 8%')
})

it('refreshes a loaded canonical series during reconciliation and stops after collection closes', async () => {
  vi.useFakeTimers()
  let state = 'reconciling'
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true, diagnostics_enabled: false }
    if (path.endsWith('/monitors')) return [{ id: 'run:apm', source: { id: 'apm', name: 'APM', pack: 'appdynamics' }, state, next_sequence: 1 }]
    if (path.includes('monitor-evidence')) return { evidence: [], has_more: false, after_key: '' }
    if (path.includes('monitor-series')) return { points: [], has_more: false }
    return []
  })
  await act(async () => root.render(<RunMonitorTimeline projectId="p" testId="run" history={[]} />))
  const source = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Monitor source'))!.querySelector('select')!
  await act(async () => { source.value = 'apm'; source.dispatchEvent(new Event('change', { bubbles: true })) })
  const metric = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Metric name'))!.querySelector('input')!
  await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(metric, 'cpu'); metric.dispatchEvent(new Event('input', { bubbles: true })) })
  await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Refresh monitor overlay')!.click())
  const seriesRequests = () => request.mock.calls.filter(([path]) => path.includes('monitor-series')).length
  expect(seriesRequests()).toBe(1)
  await act(async () => vi.advanceTimersByTimeAsync(60000))
  expect(seriesRequests()).toBe(2)
  state = 'stopped'
  await act(async () => vi.advanceTimersByTimeAsync(10000))
  await act(async () => vi.advanceTimersByTimeAsync(60000))
  expect(seriesRequests()).toBe(2)
})


it('preserves existing cloud polling minimums and retained intervals when switching packs', async () => {
  request.mockImplementation(async (path: string) => path.includes('capabilities') ? { monitoring_enabled: true } : path.includes('collectors?') ? { collectors: [] } : [])
  await act(async () => root.render(<RunMonitorSources projectId="p" canManage />))
  const pack = container.querySelectorAll('select')[1]
  const interval = container.querySelector<HTMLInputElement>('input[type=number]')!
  await act(async () => { pack.value = 'cloudwatch'; pack.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(interval.value).toBe('60')
  await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(interval, '120'); interval.dispatchEvent(new Event('input', { bubbles: true })) })
  for (const value of ['azure-monitor', 'linux-hosts']) {
    await act(async () => { pack.value = value; pack.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(interval.value).toBe('120')
  }
})

it('keeps provider sources available beside management packs and clears management approval on a provider switch', async () => {
  const source = { id: 'managed', project_id: 'p', name: 'Combined monitoring', revision: 4, collector_id: 'collector', pack: 'kafka-offsets', interval_seconds: 10, enabled: true, destination: 'management://broker', collector_public_key: 'public-key', management_scope: { version: 1, kind: 'kafka_offsets', provider: 'cluster-id', isolation: 'read_committed', entities: [{ kafka: { topic: 'orders', partition: 0, group: 'workers' } }] }, management_identity: { mode: 'sasl_plain', principal: 'reader', policy_revision: 'v1', credential_ref: 'management-secret' } }
  request.mockImplementation(async (path: string, options?: { method?: string; body?: string }) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true, messaging_management_enabled: true, messaging_management_packs: ['kafka-offsets'] }
    if (path.includes('appdynamics-connections')) return { connections: [{ id: 'connection', name: 'APM', enabled: true, revision: 1, verified_revision: 1, collection_mode: 'direct' }] }
    if (path.includes('collectors?')) return { collectors: [{ id: 'collector', name: 'Collector', health: 'healthy' }] }
    if (path.includes('management-state')) return { state: 'unavailable' }
    if (options?.method === 'PUT') return { ...JSON.parse(options.body!), revision: 5 }
    return [source]
  })
  await act(async () => root.render(<RunMonitorSources projectId="p" canManage />))
  const pack = container.querySelectorAll('select')[1]
  expect(Array.from(pack.options).map(option => option.value)).toEqual(expect.arrayContaining(['dynatrace', 'prometheus-query', 'kafka-offsets']))
  await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit Combined monitoring')!.click())
  await act(async () => { pack.value = 'dynatrace'; pack.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(container.querySelectorAll('select')[0].disabled).toBe(true)
  expect(container.textContent).not.toContain('Management collection ownership')
  expect(container.textContent).not.toContain('Approved destination')
  expect(Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Collection interval (seconds)'))!.querySelector<HTMLInputElement>('input[type=number]')!.value).toBe('60')
  expect(Array.from(pack.options).map(option => option.value)).not.toContain('appdynamics')
})

it('clears provider connection fields when switching back to a host collection pack', async () => {
  const source = { id: 'provider', project_id: 'p', name: 'Prometheus source', revision: 3, collector_id: 'collector', pack: 'prometheus-query', interval_seconds: 30, enabled: true, connection_id: 'connection', executor_mode: 'collector', prometheus: { queries: [], settle_seconds: 30 } }
  request.mockImplementation(async (path: string, options?: { method?: string; body?: string }) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('prometheus-connections')) return { connections: [] }
    if (path.includes('collectors?')) return { collectors: [{ id: 'collector', name: 'Collector', health: 'healthy' }] }
    if (options?.method === 'PUT') return { ...JSON.parse(options.body!), revision: 4 }
    return [source]
  })
  await act(async () => root.render(<RunMonitorSources projectId="p" canManage />))
  await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit Prometheus source')!.click())
  const pack = container.querySelectorAll('select')[1]
  await act(async () => { pack.value = 'linux-hosts'; pack.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(container.querySelectorAll('select')[0].disabled).toBe(false)
  const save = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save monitor source')!
  expect(save.disabled).toBe(false)
  await act(async () => save.click())
  const payload = JSON.parse(request.mock.calls.find(([, options]) => options?.method === 'PUT')![1].body)
  expect(payload.pack).toBe('linux-hosts')
  for (const field of ['connection_id', 'executor_mode', 'prometheus', 'appdynamics', 'management_scope', 'management_identity']) expect(payload[field]).toBeUndefined()
})

it('keeps exact management evidence available when generic run monitoring is disabled', async () => {
  request.mockImplementation(async (path: string) => path.includes('capabilities') ? { monitoring_enabled: false, messaging_management_version: 1 } : [])
  await act(async () => root.render(<RunMonitorTimeline projectId="p" testId="run" history={[]} />))
  expect(container.querySelector('[aria-label="Messaging management evidence"]')).not.toBeNull()
  expect(container.textContent).toContain('Read management evidence')
  expect(request.mock.calls.some(([path]) => path.endsWith('/monitors'))).toBe(false)
})

it('reports no-project, checking, disabled, and enabled states via onSummaryChange on RunMonitorSources', async () => {
  const onSummaryChange = vi.fn()
  await act(async () => root.render(<RunMonitorSources canManage onSummaryChange={onSummaryChange} />))
  expect(onSummaryChange).toHaveBeenLastCalledWith({ status: 'no-project', sourceCount: 0, collectorCount: 0 })

  onSummaryChange.mockClear()
  let resolveCaps!: (val: { monitoring_enabled: boolean }) => void
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return new Promise(resolve => { resolveCaps = resolve })
    if (path.includes('collectors?')) return { collectors: [] }
    return []
  })
  await act(async () => root.render(<RunMonitorSources projectId="p1" canManage onSummaryChange={onSummaryChange} />))
  expect(onSummaryChange).toHaveBeenLastCalledWith({ status: 'checking', sourceCount: 0, collectorCount: 0 })

  await act(async () => resolveCaps({ monitoring_enabled: false }))
  expect(onSummaryChange).toHaveBeenLastCalledWith({ status: 'disabled', sourceCount: 0, collectorCount: 0 })

  let resolveSources!: (val: unknown[]) => void
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('collectors?')) return { collectors: [{ id: 'c1', name: 'C1', health: 'healthy' }] }
    return new Promise<unknown[]>(resolve => { resolveSources = resolve })
  })
  await act(async () => root.render(<RunMonitorSources projectId="p2" canManage onSummaryChange={onSummaryChange} />))
  // Capabilities enabled, but /monitor-sources is still in flight -> stays checking instead of emitting 0 configured
  expect(onSummaryChange).toHaveBeenLastCalledWith({ status: 'checking', sourceCount: 0, collectorCount: 0 })

  await act(async () => resolveSources([{ id: 's1', project_id: 'p2', name: 'Hosts', revision: 1, collector_id: 'c1', pack: 'linux-hosts', interval_seconds: 15, enabled: true }]))
  expect(onSummaryChange).toHaveBeenLastCalledWith({ status: 'enabled', sourceCount: 1, collectorCount: 1 })

  // A failed save() shows form alert without turning Configured's Run monitor sources into Unavailable
  onSummaryChange.mockClear()
  request.mockImplementation(async (path: string, opts?: { method?: string }) => {
    if (opts?.method === 'POST') throw new Error('save rejected')
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('collectors?')) return { collectors: [{ id: 'c1', name: 'C1', health: 'healthy' }] }
    return []
  })
  const nameInput = container.querySelector('input') as HTMLInputElement
  const collectorSelect = container.querySelector('select') as HTMLSelectElement
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(nameInput, 'Bad source')
    nameInput.dispatchEvent(new Event('input', { bubbles: true }))
    collectorSelect.value = 'c1'
    collectorSelect.dispatchEvent(new Event('change', { bubbles: true }))
  })
  const saveBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Save monitor source')
  await act(async () => saveBtn?.click())
  expect(container.querySelector('[role="alert"]')?.textContent).toContain('save rejected')
  expect(onSummaryChange).not.toHaveBeenCalledWith(expect.objectContaining({ error: expect.anything() }))

  // A read fetch failure settles out of 'checking' and emits fetchError via onSummaryChange, then reload clears it
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('collectors?')) return { collectors: [] }
    throw new Error('sources fetch failed')
  })
  await act(async () => root.render(<RunMonitorSources projectId="p3" canManage onSummaryChange={onSummaryChange} />))
  expect(onSummaryChange).toHaveBeenLastCalledWith({
    status: 'enabled',
    sourceCount: 0,
    collectorCount: 0,
    error: 'Error: sources fetch failed',
  })

  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('collectors?')) return { collectors: [{ id: 'c2', name: 'C2', health: 'healthy' }] }
    return [{ id: 's2', project_id: 'p4', name: 'Recovered', revision: 1, collector_id: 'c2', pack: 'linux-hosts', interval_seconds: 15, enabled: true }]
  })
  await act(async () => root.render(<RunMonitorSources projectId="p4" canManage onSummaryChange={onSummaryChange} />))
  expect(onSummaryChange).toHaveBeenLastCalledWith({ status: 'enabled', sourceCount: 1, collectorCount: 1 })

  // A capabilities failure reports error + Retry instead of getting stuck on 'checking'
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) throw new Error('capabilities down')
    return []
  })
  await act(async () => root.render(<RunMonitorSources projectId="p5" canManage onSummaryChange={onSummaryChange} />))
  expect(onSummaryChange).toHaveBeenLastCalledWith({
    status: 'error',
    sourceCount: 0,
    collectorCount: 0,
    error: 'capabilities down',
  })
  expect(container.querySelector('[role="alert"]')?.textContent).toContain('capabilities down')

  // An empty-message Error falls back to a non-empty error so it never leaves status stuck on 'checking'
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) throw new Error('')
    return []
  })
  await act(async () => root.render(<RunMonitorSources projectId="p6" canManage onSummaryChange={onSummaryChange} />))
  expect(onSummaryChange).toHaveBeenLastCalledWith({
    status: 'error',
    sourceCount: 0,
    collectorCount: 0,
    error: 'Failed to load monitoring capabilities.',
  })
  expect(container.querySelector('[role="alert"]')?.textContent).toContain('Failed to load monitoring capabilities.')

  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('collectors?')) return { collectors: [{ id: 'c3', name: 'C3', health: 'healthy' }] }
    return []
  })
  const retryBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Retry')
  await act(async () => retryBtn?.click())
  expect(onSummaryChange).toHaveBeenLastCalledWith({ status: 'enabled', sourceCount: 0, collectorCount: 1 })
})

it('applies requestedPack pre-selection with pack intervals and exposes config links when disabled', async () => {
  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: false }
    return []
  })
  await act(async () => {
    root.render(<RunMonitorSources projectId="p1" canManage showEnableHint currentHash="#/monitoring?category=telemetry&projectId=p1" />)
  })
  const controllerLink = container.querySelector<HTMLAnchorElement>('a[href*="setting=platform"]')
  expect(controllerLink?.textContent).toBe('Controller settings')
  expect(container.querySelector<HTMLAnchorElement>('a[href*="article=monitoring-governance"]')?.textContent).toBe('Monitoring governance guide')

  request.mockImplementation(async (path: string) => {
    if (path.includes('capabilities')) return { monitoring_enabled: true }
    if (path.includes('collectors?')) return { collectors: [{ id: 'c1', name: 'C1', health: 'healthy' }] }
    return []
  })
  await act(async () => {
    root.render(
      <RunMonitorSources
        projectId="p2"
        canManage
        showEnableHint
        requestedPack={{ pack: 'cloudwatch', nonce: 1 }}
      />,
    )
  })
  expect(container.querySelectorAll('select')[1]?.value).toBe('cloudwatch')
  expect(container.querySelector<HTMLInputElement>('input[type="number"]')?.value).toBe('60')
})
