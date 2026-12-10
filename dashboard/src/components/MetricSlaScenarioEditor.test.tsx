// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import MetricSlaScenarioEditor, { type MetricSlaDraft } from './MetricSlaScenarioEditor'

const request = vi.hoisted(() => vi.fn())
vi.mock('../hooks/apiClient', () => ({ request }))
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLElement; let root: Root
const flush = async () => { await act(async () => { await Promise.resolve(); await Promise.resolve() }) }

const routeDefault = { id: 'route-latency', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true }
const memDefault = { id: 'mem', family: 'monitor', metric: 'mem_total_mb', unit: 'percent', statistic: 'max', comparator: 'lt', threshold: 90, severity: 'warning', enabled: true }
const offDefault = { id: 'disabled', family: 'network_latency', metric: 'jitter_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 5, severity: 'fail', enabled: false }
const sources = [
  { id: 'hosts', name: 'Linux hosts', pack: 'linux-hosts', enabled: true, dynamic: false, metrics: [{ metric: 'mem_total_mb', unit: 'bytes', display_name: '' }, { metric: 'load_avg_1m', unit: 'cores', display_name: '' }] },
  { id: 'prom', name: 'Checkout Prometheus', pack: 'prometheus-query', enabled: true, dynamic: false, metrics: [{ metric: 'cpu_usage', unit: 'percent', display_name: '' }] },
]
let project: Record<string, unknown>

beforeEach(() => {
  project = { defaults: [routeDefault, memDefault, offDefault], settings_revision: 'r1', catalog: { route_latency: [{ metric: 'latency_ms', unit: 'ms', display_name: 'Route latency' }], packs: [] }, monitoring_enabled: true, sources, limits: {} }
  request.mockReset()
  request.mockImplementation((path: string) => {
    if (path.endsWith('/metric-slas')) return Promise.resolve(project)
    if (path.endsWith('/monitor-bindings')) return Promise.resolve({ sources: [{ source_id: 'prom', required: false }] })
    if (path.includes('/analysis/capabilities')) return Promise.resolve({ monitoring_enabled: true })
    if (path.endsWith('/monitor-sources')) return Promise.resolve([])
    return Promise.reject(new Error(`unexpected ${path}`))
  })
  container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container)
})
afterEach(async () => { await act(async () => root.unmount()); container.remove() })

const setValue = async (element: HTMLInputElement | HTMLSelectElement, value: string) => act(async () => {
  const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
  Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
  element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
})
const field = <T extends HTMLElement>(label: string) => container.querySelector<T>(`[aria-label="${label}"]`)!
const button = (text: string) => Array.from(container.querySelectorAll('button')).find(item => item.textContent === text)!
const defaultRow = (id: string) => container.querySelector<HTMLElement>(`[data-metric-sla-default="${id}"]`)!
const chips = (element: Element) => Array.from(element.querySelectorAll('.metric-sla-chip')).map(chip => chip.textContent)

let latest: MetricSlaDraft
function Harness(props: { initial?: MetricSlaDraft; surface?: 'scenario' | 'run'; inherited?: MetricSlaDraft; attached?: string[]; scenarioId?: string; canEdit?: boolean }) {
  const [value, setValue] = useState<MetricSlaDraft>(props.initial ?? {})
  latest = value
  return <MetricSlaScenarioEditor projectId="p" scenarioId={props.scenarioId} value={value} onChange={setValue} surface={props.surface ?? 'scenario'} inheritedValue={props.inherited} attachedSourceIds={props.attached} canEdit={props.canEdit} />
}
const render = async (props: Parameters<typeof Harness>[0] = {}) => { await act(async () => root.render(<Harness {...props} />)); await flush() }

it('lists enabled system defaults and writes the right override shape for each choice', async () => {
  await render({ attached: ['hosts'] })
  expect(container.querySelector('legend')?.textContent).toBe('Metric SLAs')
  // A default that is off in Settings is not offered.
  expect(Array.from(container.querySelectorAll('[data-metric-sla-default]')).map(row => row.getAttribute('data-metric-sla-default'))).toEqual(['route-latency', 'mem'])
  const row = defaultRow('route-latency')
  expect(row.textContent).toContain('Average route latency at most 100 ms')
  expect(chips(row)).toEqual(['System default'])
  const choice = field<HTMLSelectElement>('Average route latency at most 100 ms: use, override or turn off')
  expect(Array.from(choice.options).map(option => option.textContent)).toEqual(['Use default', 'Override', 'Off'])

  await setValue(choice, 'override')
  // Override starts from the default's own limit and shows it beside the fields.
  expect(latest.metric_slas?.overrides).toEqual({ 'route-latency': { comparator: 'lte', threshold: 100, severity: 'fail' } })
  expect(chips(defaultRow('route-latency'))).toEqual(['Overridden in this scenario'])
  expect(defaultRow('route-latency').textContent).toContain('Default: at most 100 ms, fail the run')
  await setValue(field<HTMLInputElement>('Default 1 override limit (ms)'), '250')
  await setValue(field<HTMLSelectElement>('Default 1 override on breach'), 'warning')
  expect(latest.metric_slas?.overrides?.['route-latency']).toEqual({ comparator: 'lte', threshold: 250, severity: 'warning' })
  expect(defaultRow('route-latency').textContent).toContain('Average route latency at most 250 ms')
  // A blank override limit is held as NaN (never 0) and flagged.
  await setValue(field<HTMLInputElement>('Default 1 override limit (ms)'), '')
  expect(Number.isNaN(latest.metric_slas?.overrides?.['route-latency'].threshold)).toBe(true)
  expect(defaultRow('route-latency').querySelector('[role="alert"]')?.textContent).toBe('Enter a limit.')

  await setValue(field<HTMLSelectElement>('Average route latency at most 100 ms: use, override or turn off'), 'off')
  expect(latest.metric_slas?.overrides).toEqual({ 'route-latency': { disabled: true } })
  expect(chips(defaultRow('route-latency'))).toEqual(['Off in this scenario'])
  await setValue(field<HTMLSelectElement>('Average route latency at most 100 ms: use, override or turn off'), 'default')
  // Back to the default: nothing is left behind, so the layer is as it was.
  expect(latest.metric_slas).toBeUndefined()
})

it('hints where each SLA applies from the attached monitors, including a unit mismatch', async () => {
  await render({ attached: ['hosts'] })
  expect(defaultRow('route-latency').textContent).toContain('Applies to every endpoint the controller probes.')
  // The default asks for mem_total_mb in percent; the attached pack reports it in bytes.
  expect(defaultRow('mem').textContent).toContain('Not applicable: attached monitors report this metric in bytes, not %')
  expect(container.textContent).toContain('1 default does not apply to this scenario with the monitors attached now.')
})

it('loads the saved bindings itself for a saved scenario, and says "unknown" for an unsaved one', async () => {
  await render({ scenarioId: 'scn-1' })
  expect(request).toHaveBeenCalledWith('/scenarios/scn-1/monitor-bindings', expect.anything())
  // The scenario binds only Prometheus, which does not report the memory metric.
  expect(defaultRow('mem').textContent).toContain('Not applicable to this scenario: no attached monitor reports mem_total_mb (%)')
  await act(async () => root.unmount())
  root = createRoot(container)
  request.mockClear()
  await render()
  expect(request.mock.calls.some(call => String(call[0]).includes('monitor-bindings'))).toBe(false)
  expect(defaultRow('mem').textContent).toContain('Applicability is checked when the run starts')
})

it('adds a scenario SLA by monitor, fills its unit, and stores it under additional with an id', async () => {
  await render({ attached: ['prom'] })
  expect(container.textContent).toContain('No metric SLAs of its own yet.')
  await act(async () => button('Add metric SLA').click())
  expect(latest.metric_slas?.additional).toHaveLength(1)
  expect(latest.metric_slas?.additional?.[0].id).toMatch(/^sla-[0-9a-f]{12}$/)
  expect(latest.monitor_rules).toBeUndefined()
  await setValue(field<HTMLSelectElement>('Metric SLA 1 family'), 'monitor')
  // Attached monitors come first in the picker.
  const monitor = field<HTMLSelectElement>('Metric SLA 1 monitor')
  expect(Array.from(monitor.options).map(option => option.textContent)).toEqual(['Any attached monitor', 'Checkout Prometheus', 'Linux hosts (not attached)'])
  // A monitor that is not attached would stop the run from starting, and the hint says so.
  await setValue(monitor, 'hosts')
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'load_avg_1m')
  expect(container.textContent).toContain('A run cannot start with this SLA: Linux hosts is not attached to this scenario')
  await setValue(monitor, 'prom')
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'cpu_usage')
  expect(latest.metric_slas?.additional?.[0]).toMatchObject({ family: 'monitor', source_id: 'prom', metric: 'cpu_usage', unit: 'percent' })
  expect(container.textContent).toContain('Reported by Checkout Prometheus')
  // A blank limit is flagged on the row; nothing here blocks or drops the draft.
  await setValue(field<HTMLInputElement>('Metric SLA 1 limit (%)'), '')
  expect(container.querySelector('.metric-sla-row [role="alert"]')?.textContent).toBe('Metric SLA 1: enter a limit.')
  expect(Number.isNaN(latest.metric_slas?.additional?.[0].threshold)).toBe(true)
  await act(async () => field<HTMLButtonElement>('Remove metric sla 1').click())
  expect(latest.metric_slas).toBeUndefined()
})

it('shows an override whose default was removed and lets it be cleared', async () => {
  await render({ initial: { metric_slas: { overrides: { gone: { disabled: true }, 'route-latency': { disabled: true } } } }, attached: [] })
  expect(container.textContent).toContain('Default removed')
  await act(async () => button('Remove override').click())
  expect(latest.metric_slas?.overrides).toEqual({ 'route-latency': { disabled: true } })
})

it('keeps provider-pinned SLAs in their own disclosure, open only when any exist', async () => {
  await render({ attached: [] })
  const disclosure = () => Array.from(container.querySelectorAll('details')).find(details => details.querySelector(':scope > summary')?.textContent?.startsWith('Provider-pinned metric SLAs'))!
  expect(disclosure().hasAttribute('open')).toBe(false)
  await act(async () => root.unmount())
  root = createRoot(container)
  const pinned = { source_id: 'prom', metric: 'cpu_usage', unit: 'percent', statistic: 'sum' as const, comparator: 'lte' as const, threshold: 5, severity: 'fail' as const, min_coverage_pct: 95, start_offset_seconds: 0 }
  await render({ initial: { monitor_rules: [pinned] }, attached: [] })
  expect(disclosure().hasAttribute('open')).toBe(true)
  expect(disclosure().querySelector(':scope > summary')?.textContent).toBe('Provider-pinned metric SLAs (1)')
  expect(disclosure().textContent).toContain('Pinned SLA 1')
  // The stored rule is untouched by edits elsewhere in the editor.
  await act(async () => button('Add metric SLA').click())
  expect(latest.monitor_rules).toEqual([pinned])
})

it('marks what a run changed and resets it to the scenario settings', async () => {
  const inherited: MetricSlaDraft = { metric_slas: { overrides: { 'route-latency': { threshold: 250, comparator: 'lte', severity: 'fail' } } } }
  await render({ surface: 'run', initial: structuredClone(inherited), inherited, attached: [] })
  expect(container.textContent).not.toContain('Changed for this run')
  expect(chips(defaultRow('route-latency'))).toEqual(['Overridden in this run'])
  await setValue(field<HTMLInputElement>('Default 1 override limit (ms)'), '400')
  expect(chips(defaultRow('route-latency'))).toEqual(['Overridden in this run', 'Changed for this run'])
  await act(async () => button('Reset to scenario settings').click())
  expect(latest).toEqual(inherited)
  expect(container.textContent).not.toContain('Changed for this run')
})

it('is read-only without edit rights and explains a project with monitoring off', async () => {
  project = { ...project, monitoring_enabled: false, sources: [] }
  await render({ canEdit: false })
  expect(container.querySelector('fieldset')?.disabled).toBe(true)
  expect(container.textContent).toContain('Run monitoring is off for this project, so only route latency can be judged.')
  // Route latency defaults are still listed.
  expect(defaultRow('route-latency')).not.toBeNull()
})

it('reports a catalogue failure with a retry instead of an empty list', async () => {
  request.mockImplementation((path: string) => (path.endsWith('/metric-slas') ? Promise.reject(new Error('boom')) : Promise.resolve([])))
  await render()
  expect(container.querySelector('[role="alert"]')?.textContent).toBe('boom')
  expect(button('Retry')).toBeDefined()
  // Scenario SLAs can still be added while the defaults are unavailable.
  expect(button('Add metric SLA').disabled).toBe(false)
})

it('lets a catalogue unit follow the metric for an SLA that was saved earlier', async () => {
  // Reopened: the editor has no memory of having filled this unit, yet cpu_usage/percent is a catalogue pair.
  const stored = { id: 'sla-own', family: 'monitor' as const, source_id: 'prom', metric: 'cpu_usage', unit: 'percent', statistic: 'max' as const, comparator: 'lt' as const, threshold: 80, severity: 'fail' as const, enabled: true }
  await render({ initial: { metric_slas: { additional: [stored] } }, attached: ['prom', 'hosts'] })
  await setValue(field<HTMLSelectElement>('Metric SLA 1 monitor'), 'hosts')
  // Still cpu_usage, which the new monitor does not declare: the catalogue unit is kept until the metric changes.
  expect(latest.metric_slas?.additional?.[0]).toMatchObject({ source_id: 'hosts', metric: 'cpu_usage', unit: 'percent' })
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'load_avg_1m')
  expect(latest.metric_slas?.additional?.[0]).toMatchObject({ metric: 'load_avg_1m', unit: 'cores' })
  // Pinning a monitor that declares the same metric in another unit takes that monitor's unit.
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'mem_total_mb')
  expect(latest.metric_slas?.additional?.[0]).toMatchObject({ metric: 'mem_total_mb', unit: 'bytes' })
  // A metric the catalogue does not know clears the catalogue unit instead of keeping a wrong one.
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'custom')
  expect(latest.metric_slas?.additional?.[0]).toMatchObject({ metric: 'custom', unit: '' })
  // A unit the author typed is never replaced.
  await setValue(field<HTMLInputElement>('Metric SLA 1 unit'), 'widgets')
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'mem_total_mb')
  expect(latest.metric_slas?.additional?.[0]).toMatchObject({ metric: 'mem_total_mb', unit: 'widgets' })
  // Even a typed unit that equals the catalogue's is the author's: typing the metric on does not clear it.
  await setValue(field<HTMLInputElement>('Metric SLA 1 unit'), 'bytes')
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'mem_total_mb_free')
  expect(latest.metric_slas?.additional?.[0]).toMatchObject({ metric: 'mem_total_mb_free', unit: 'bytes' })
})

it('does not suggest reviewing monitors when run monitoring is off', async () => {
  project = { ...project, monitoring_enabled: false, sources: [] }
  await render({ attached: [] })
  expect(defaultRow('mem').textContent).toContain('Not applicable: run monitoring is off for this project')
  expect(container.textContent).not.toContain('with the monitors attached now')
})
