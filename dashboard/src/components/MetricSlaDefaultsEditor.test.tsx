// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { MetricSLA } from '../types/metricSla'
import MetricSlaDefaultsEditor from './MetricSlaDefaultsEditor'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
let container: HTMLElement; let root: Root
beforeEach(() => { container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container) })
afterEach(async () => { await act(async () => root.unmount()); container.remove() })

const catalog = {
  route_latency: [{ metric: 'latency_ms', unit: 'ms', display_name: 'Route latency' }, { metric: 'jitter_ms', unit: 'ms', display_name: 'Route jitter' }],
  packs: [{ pack: 'linux-hosts', dynamic: false, metrics: [{ metric: 'mem_total_mb', unit: 'bytes', display_name: 'Total memory' }] }],
}
const saved: MetricSLA = { id: 'route-latency', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true }

const setValue = async (element: HTMLInputElement | HTMLSelectElement, value: string) => act(async () => {
  const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
  Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
  element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
})
const field = <T extends HTMLElement>(label: string) => container.querySelector<T>(`[aria-label="${label}"]`)!
const button = (text: string) => Array.from(container.querySelectorAll('button')).find(item => item.textContent === text)!

function Harness({ initial = [], onSnapshot, disabled = false }: { initial?: MetricSLA[]; onSnapshot?: (value: MetricSLA[]) => void; disabled?: boolean }) {
  const [defaults, setDefaults] = useState<MetricSLA[]>(initial)
  onSnapshot?.(defaults)
  return (
    <fieldset disabled={disabled}>
      <MetricSlaDefaultsEditor
        defaults={defaults}
        onChange={setDefaults}
        catalog={catalog}
        savedIds={new Set(initial.map(sla => sla.id))}
        fieldAccessibility={name => ({ 'aria-describedby': `issue-${name}` })}
        renderFieldIssues={name => (name === 'metric_slas.defaults.0.threshold' ? <span id={`issue-${name}`} role="alert">Metric SLA 1: enter a limit.</span> : null)}
      />
    </fieldset>
  )
}

it('starts empty, adds a default with a blank id, and updates the summary as it is edited', async () => {
  let latest: MetricSLA[] = []
  await act(async () => root.render(<Harness onSnapshot={value => { latest = value }} />))
  expect(container.textContent).toContain('No metric SLAs yet.')
  expect(container.textContent).toContain('Add a default to judge every run that reports the metric.')
  await act(async () => button('Add metric SLA').click())
  // The server mints the id on save; a new row opens so it can be filled in.
  expect(latest).toEqual([expect.objectContaining({ id: '', family: 'network_latency', metric: 'latency_ms', unit: 'ms' })])
  expect(container.querySelector('details.metric-sla-row')?.hasAttribute('open')).toBe(true)
  expect(container.querySelector('.metric-sla-row-sentence')?.textContent).toBe('Average route latency at most 100 ms')
  await setValue(field<HTMLSelectElement>('Metric SLA 1 statistic'), 'max')
  await setValue(field<HTMLInputElement>('Metric SLA 1 limit (ms)'), '250')
  await setValue(field<HTMLSelectElement>('Metric SLA 1 on breach'), 'warning')
  expect(container.querySelector('.metric-sla-row-sentence')?.textContent).toBe('Maximum route latency at most 250 ms')
  expect(Array.from(container.querySelectorAll('.metric-sla-chip')).map(chip => chip.textContent)).toEqual(['Warning only'])
  // Clearing the limit never snaps to 0.
  await setValue(field<HTMLInputElement>('Metric SLA 1 limit (ms)'), '')
  expect(Number.isNaN(latest[0].threshold)).toBe(true)
  expect(field<HTMLInputElement>('Metric SLA 1 limit (ms)').value).toBe('')
  expect(container.querySelector('.metric-sla-row-sentence')?.textContent).toBe('Maximum route latency: enter a limit')
  await act(async () => field<HTMLButtonElement>('Remove metric sla 1').click())
  expect(latest).toEqual([])
})

it('fills the unit from a catalogue suggestion for a monitored metric', async () => {
  let latest: MetricSLA[] = []
  await act(async () => root.render(<Harness onSnapshot={value => { latest = value }} />))
  await act(async () => button('Add metric SLA').click())
  await setValue(field<HTMLSelectElement>('Metric SLA 1 family'), 'monitor')
  expect(latest[0]).toMatchObject({ family: 'monitor', metric: '', unit: '' })
  expect(container.textContent).toContain('Applies to every run where an attached monitor reports this metric in this unit.')
  // The catalogue carries the unit the collector really reports (bytes, despite the "_mb" name).
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'mem_total_mb')
  expect(latest[0]).toMatchObject({ metric: 'mem_total_mb', unit: 'bytes' })
  // A free-typed metric keeps whatever unit the author gives it, including none.
  // A unit the editor filled in does not carry over to another metric; one the author typed is never replaced.
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'custom_metric')
  expect(latest[0]).toMatchObject({ metric: 'custom_metric', unit: '' })
  await setValue(field<HTMLInputElement>('Metric SLA 1 unit'), 'req per s')
  expect(latest[0]).toMatchObject({ metric: 'custom_metric', unit: 'req per s' })
  await setValue(field<HTMLInputElement>('Metric SLA 1 metric'), 'mem_total_mb')
  expect(latest[0]).toMatchObject({ metric: 'mem_total_mb', unit: 'req per s' })
  // A system default cannot pin a monitor source.
  expect(container.querySelector('[aria-label="Metric SLA 1 monitor"]')).toBeNull()
})

it('locks what a saved default judges and discloses the evidence fields', async () => {
  let latest: MetricSLA[] = []
  await act(async () => root.render(<Harness initial={[saved]} onSnapshot={value => { latest = value }} />))
  expect(container.querySelector('[aria-label="Metric SLA 1 family"]')).toBeNull()
  expect(container.querySelector('[aria-label="Metric SLA 1 metric"]')).toBeNull()
  expect(container.textContent).toContain('To judge a different metric, add a new SLA and remove this one.')
  // A saved row starts collapsed; its limit is still editable.
  expect(container.querySelector('details.metric-sla-row')?.hasAttribute('open')).toBe(false)
  await setValue(field<HTMLInputElement>('Metric SLA 1 limit (ms)'), '150')
  expect(latest[0].threshold).toBe(150)
  const advanced = container.querySelector('details.metric-sla-advanced')!
  expect(advanced.hasAttribute('open')).toBe(false)
  expect(advanced.querySelector('summary')?.textContent).toBe('Evidence and window')
  await setValue(field<HTMLInputElement>('Metric SLA 1 minimum coverage (%)'), '80')
  await setValue(field<HTMLInputElement>('Metric SLA 1 start offset (s)'), '30')
  await setValue(field<HTMLInputElement>('Metric SLA 1 end offset (s)'), '120')
  expect(latest[0]).toMatchObject({ min_coverage_pct: 80, start_offset_seconds: 30, end_offset_seconds: 120 })
  await act(async () => button('Add filter').click())
  await setValue(field<HTMLInputElement>('Metric SLA 1 filter 1 name'), 'target')
  expect(latest[0].dimensions).toBeUndefined()
  await setValue(field<HTMLInputElement>('Metric SLA 1 filter 1 value'), 'api')
  expect(latest[0].dimensions).toEqual({ target: 'api' })
})

it('ties field issues to their inputs and stops adding at the limit', async () => {
  await act(async () => root.render(<Harness initial={[saved]} />))
  expect(field<HTMLInputElement>('Metric SLA 1 limit (ms)').getAttribute('aria-describedby')).toBe('issue-metric_slas.defaults.0.threshold')
  expect(container.querySelector('[role="alert"]')?.textContent).toBe('Metric SLA 1: enter a limit.')
  await act(async () => root.unmount())
  root = createRoot(container)
  const full = Array.from({ length: 64 }, (_, index) => ({ ...saved, id: `d-${index}`, threshold: index }))
  await act(async () => root.render(<Harness initial={full} />))
  expect(button('Add metric SLA').disabled).toBe(true)
  expect(container.textContent).toContain('Metric SLAs are limited to 64.')
})

it('lets a read-only viewer expand rows inside a disabled fieldset', async () => {
  await act(async () => root.render(<Harness initial={[saved]} disabled />))
  const row = container.querySelector<HTMLDetailsElement>('details.metric-sla-row')!
  // The page disables the whole fieldset for read-only viewers; a native disclosure still opens.
  expect(row.closest('fieldset')?.disabled).toBe(true)
  expect(row.querySelector('summary')).not.toBeNull()
  await act(async () => { row.open = true; row.dispatchEvent(new Event('toggle')) })
  expect(row.open).toBe(true)
  expect(container.textContent).toContain('Average route latency at most 100 ms')
})

it('says when monitored metric suggestions could not be loaded and offers a retry', async () => {
  const retry = vi.fn()
  await act(async () => root.render(<MetricSlaDefaultsEditor defaults={[]} onChange={() => {}} savedIds={new Set()} catalogError="Forbidden" onRetryCatalog={retry} />))
  expect(container.querySelector('[role="status"]')?.textContent).toContain('route latency metrics are still available')
  await act(async () => button('Retry').click())
  expect(retry).toHaveBeenCalledTimes(1)
})

it('keeps the state of each row with its own row when an earlier one is removed', async () => {
  let latest: MetricSLA[] = []
  const second = { ...saved, id: 'second', metric: 'jitter_ms', threshold: 5 }
  await act(async () => root.render(<Harness initial={[saved, second]} onSnapshot={value => { latest = value }} />))
  // A half-typed filter on the second row (a name, no value yet) lives only in that row.
  const secondRow = () => Array.from(container.querySelectorAll('details.metric-sla-row')).find(row => row.textContent?.includes('jitter'))!
  await act(async () => Array.from(secondRow().querySelectorAll('button')).find(item => item.textContent === 'Add filter')!.click())
  await setValue(field<HTMLInputElement>('Metric SLA 2 filter 1 name'), 'target')
  await act(async () => field<HTMLButtonElement>('Remove metric sla 1').click())
  expect(latest.map(sla => sla.id)).toEqual(['second'])
  // The remaining row is now "Metric SLA 1" and still shows its own half-typed filter.
  expect(field<HTMLInputElement>('Metric SLA 1 filter 1 name').value).toBe('target')
})

it('flags a filter name used twice instead of silently keeping one', async () => {
  await act(async () => root.render(<Harness initial={[{ ...saved, dimensions: { target: 'api' } }]} />))
  await act(async () => button('Add filter').click())
  await setValue(field<HTMLInputElement>('Metric SLA 1 filter 2 name'), 'target')
  await setValue(field<HTMLInputElement>('Metric SLA 1 filter 2 value'), 'cdn')
  expect(Array.from(container.querySelectorAll('[role="alert"]')).some(alert => alert.textContent?.includes('the filter name target is used twice'))).toBe(true)
})

it('opens Evidence and window for a problem inside it and keeps it open while the author fixes it', async () => {
  function Issues() {
    const [defaults, setDefaults] = useState<MetricSLA[]>([{ ...saved, start_offset_seconds: 60, end_offset_seconds: 30 }])
    const bad = (defaults[0].end_offset_seconds ?? 0) <= 60
    return <MetricSlaDefaultsEditor defaults={defaults} onChange={setDefaults} savedIds={new Set()} renderFieldIssues={name => (bad && name === 'metric_slas.defaults.0.end_offset_seconds' ? <span role="alert">after the start</span> : null)} />
  }
  await act(async () => root.render(<Issues />))
  const advanced = () => container.querySelector('details.metric-sla-advanced')!
  expect(advanced().hasAttribute('open')).toBe(true)
  await setValue(field<HTMLInputElement>('Metric SLA 1 end offset (s)'), '120')
  expect(container.querySelector('[role="alert"]')).toBeNull()
  expect(advanced().hasAttribute('open')).toBe(true)
})
