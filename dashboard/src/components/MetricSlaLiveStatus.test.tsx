// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it } from 'vitest'
import type { MetricSLAResult, ResolvedMetricSLA } from '../types/metricSla'
import MetricSlaLiveStatus from './MetricSlaLiveStatus'
import { METRIC_SLA_LIVE_FOOTNOTE } from './metricSlaModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLElement; let root: Root
beforeEach(() => { container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container) })
afterEach(async () => { await act(async () => root.unmount()); container.remove() })

const sla = (id: string, overrides: Partial<ResolvedMetricSLA> = {}): ResolvedMetricSLA => ({
  id, family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default', ...overrides,
} as ResolvedMetricSLA)
const result = (base: ResolvedMetricSLA, status: MetricSLAResult['status'], overrides: Partial<MetricSLAResult> = {}): MetricSLAResult => ({
  sla: base, status, unit: base.unit, series_evaluated: 1, series_breached: status === 'fail' ? 1 : 0, series_not_evaluated: 0, coverage_pct: 100, message: '', ...overrides,
} as MetricSLAResult)
const today = new Date(new Date().setHours(10, 0, 0, 0)).toISOString()
const statuses = () => Array.from(container.querySelectorAll('tbody > tr:not([hidden]) > td:first-child .metric-sla-status')).map(cell => cell.textContent)

it('renders nothing for a run without metric SLAs', async () => {
  await act(async () => root.render(<MetricSlaLiveStatus slas={[]} results={[]} />))
  expect(container.textContent).toBe('')
  await act(async () => root.render(<MetricSlaLiveStatus slas={undefined} results={undefined} final />))
  expect(container.textContent).toBe('')
})

it('words a running run\'s statuses as provisional, worst first, with a placeholder until judged', async () => {
  const breaching = sla('a')
  const within = sla('b', { metric: 'jitter_ms', comparator: 'lt', threshold: 5, provenance: 'scenario' })
  const waiting = sla('c', { family: 'monitor', metric: 'cpu_usage', unit: 'percent', statistic: 'max', threshold: 80, severity: 'warning' })
  await act(async () => root.render(
    <MetricSlaLiveStatus
      slas={[within, breaching, waiting]}
      results={[result(within, 'pass', { observed: 2 }), result(breaching, 'fail', { observed: 140, series_evaluated: 4, series: [{ status: 'fail', observed: 140, coverage_pct: 100, samples: 12, dimensions: { target: 'api' } }] as MetricSLAResult['series'] })]}
      provisional={{ complete: true, partial_window: false, computed_at: '2026-12-05T10:05:00Z' }}
    />,
  ))
  expect(container.querySelector('h3')?.textContent).toBe('Metric SLAs so far Provisional')
  expect(statuses()).toEqual(['SLA status: Breaching so far', 'SLA status: Not enough data yet', 'SLA status: Within limit so far'])
  const headers = Array.from(container.querySelectorAll('.tx-table > thead th')).map(cell => cell.textContent)
  expect(headers).toEqual(['Status so far', 'Metric SLA', 'Observed so far', 'Limit', 'Series', 'Origin'])
  const first = container.querySelector('.tx-table > tbody > tr')!
  expect(first.textContent).toContain('Average route latency at most 100 ms')
  expect(first.textContent).toContain('140 ms')
  expect(first.textContent).toContain('System default')
  expect(container.textContent).toContain(METRIC_SLA_LIVE_FOOTNOTE)
  expect(container.textContent).not.toContain('Judged on data since')
  // Only the summary chip announces the refreshes.
  const live = container.querySelectorAll('[aria-live]')
  expect(live).toHaveLength(1)
  expect(live[0].getAttribute('aria-live')).toBe('polite')
  expect(live[0].textContent).toBe('1 breaching · 1 not enough data · 1 within limit')
})

it('expands a row to its series', async () => {
  const base = sla('a')
  await act(async () => root.render(
    <MetricSlaLiveStatus slas={[base]} results={[result(base, 'fail', { observed: 140, series: [{ status: 'fail', observed: 140, coverage_pct: 100, samples: 12, dimensions: { target: 'api' } }] as MetricSLAResult['series'] })]} />,
  ))
  const toggle = container.querySelector<HTMLButtonElement>('.metric-sla-series-toggle')!
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  const panel = document.getElementById(toggle.getAttribute('aria-controls')!)!
  expect(panel.closest('tr')?.hidden).toBe(true)
  await act(async () => toggle.click())
  expect(toggle.getAttribute('aria-expanded')).toBe('true')
  expect(panel.closest('tr')?.hidden).toBe(false)
  expect(panel.textContent).toContain('target=api')
  expect(panel.textContent).toContain('Breaching so far')
  expect(Array.from(panel.querySelectorAll('th')).map(cell => cell.textContent)).toContain('Status so far')
})

it('says when the data judged does not reach the start of the run or is still catching up', async () => {
  const base = sla('a')
  await act(async () => root.render(
    <MetricSlaLiveStatus slas={[base]} results={[result(base, 'pass')]} provisional={{ partial_window: true, evidence_from: today, complete: false, computed_at: today }} />,
  ))
  expect(container.textContent).toContain(`Judged on data since ${new Date(today).toLocaleTimeString()}.`)
  expect(container.textContent).toContain('Some collected data has not been judged yet.')
  // A soak run's data can start on an earlier day: the date is then part of the time.
  const earlier = '2020-01-02T10:00:00Z'
  await act(async () => root.render(
    <MetricSlaLiveStatus slas={[base]} results={[result(base, 'pass')]} provisional={{ partial_window: true, evidence_from: earlier, complete: true, computed_at: today }} />,
  ))
  expect(container.textContent).toContain(`Judged on data since ${new Date(earlier).toLocaleString()}.`)
})

it('keeps a row expanded and its button in place when a refresh reorders the rows', async () => {
  const a = sla('a')
  const b = sla('b', { metric: 'jitter_ms', threshold: 5 })
  const series = [{ status: 'pass', observed: 2, coverage_pct: 100, samples: 12, dimensions: { target: 'api' } }] as MetricSLAResult['series']
  const draw = (statusA: MetricSLAResult['status'], statusB: MetricSLAResult['status']) => act(async () => root.render(
    <MetricSlaLiveStatus slas={[a, b]} results={[result(a, statusA, { series }), result(b, statusB, { series })]} />,
  ))
  await draw('pass', 'fail')
  const toggles = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.metric-sla-series-toggle'))
  // Worst first: b, then a. Expand a.
  const toggleA = toggles()[1]
  await act(async () => toggleA.click())
  toggleA.focus()
  await draw('fail', 'pass')
  // Now a is first; its row is still expanded and is the same button, so focus is kept.
  expect(toggles()[0]).toBe(toggleA)
  expect(toggles().map(toggle => toggle.getAttribute('aria-expanded'))).toEqual(['true', 'false'])
  expect(document.activeElement).toBe(toggleA)
  expect(new Set(toggles().map(toggle => toggle.getAttribute('aria-controls'))).size).toBe(2)
})

it('says when the last refresh failed and how old the rows are', async () => {
  const base = sla('a')
  await act(async () => root.render(
    <MetricSlaLiveStatus slas={[base]} results={[result(base, 'pass')]} provisional={{ partial_window: false, complete: true, computed_at: today }} refreshFailed />,
  ))
  expect(container.textContent).toContain(`Could not refresh metric SLA status. Showing results as of ${new Date(today).toLocaleTimeString()}.`)
  await act(async () => root.render(<MetricSlaLiveStatus slas={[base]} results={[result(base, 'pass')]} refreshFailed />))
  expect(container.textContent).toContain('Could not refresh metric SLA status. Showing the last results received.')
  // Only the summary chip announces changes: the failure note is not a second live region.
  const note = Array.from(container.querySelectorAll('p')).find(paragraph => paragraph.textContent?.startsWith('Could not refresh'))
  expect(note?.getAttribute('role')).toBeNull()
  expect(container.querySelectorAll('[aria-live], [role="status"]')).toHaveLength(1)
})

it('never words a finished run as provisional while its final results are awaited or unavailable', async () => {
  const base = sla('a')
  await act(async () => root.render(<MetricSlaLiveStatus slas={[base]} results={[result(base, 'pass')]} ended />))
  expect(container.querySelector('h3')?.textContent).toBe('Metric SLAs')
  expect(container.textContent).toContain('The run has ended. Loading its final metric SLA results.')
  expect(container.textContent).not.toContain('being prepared')
  await act(async () => root.render(<MetricSlaLiveStatus slas={[base]} results={[result(base, 'pass')]} ended preparing />))
  expect(container.textContent).toContain('The run has ended. Its final metric SLA results are being prepared.')
  expect(container.textContent).toContain('Average route latency at most 100 ms')
  expect(container.textContent).not.toContain('so far')
  expect(container.textContent).not.toContain('Provisional')
  expect(container.querySelector('table')).toBeNull()
  await act(async () => root.render(<MetricSlaLiveStatus slas={[base]} results={[]} ended unavailable />))
  expect(container.textContent).toContain('Final metric SLA results are not available for this run.')
  expect(container.textContent).toContain('Average route latency at most 100 ms')
  expect(container.textContent).not.toContain('Provisional')
})

it('says when a finished run\'s final results could not be loaded, rather than that they are being prepared', async () => {
  const base = sla('a')
  await act(async () => root.render(<MetricSlaLiveStatus slas={[base]} results={[result(base, 'pass')]} ended refreshFailed />))
  expect(container.querySelector('[role="status"]')?.textContent).toBe('Could not load the final metric SLA results. Retrying.')
  expect(container.textContent).not.toContain('being prepared')
  expect(container.textContent).not.toContain('so far')
  // A failure while the server still says "being prepared" is still a failure.
  await act(async () => root.render(<MetricSlaLiveStatus slas={[base]} results={[]} ended preparing refreshFailed />))
  expect(container.querySelector('[role="status"]')?.textContent).toBe('Could not load the final metric SLA results. Retrying.')
  // Once the retries are spent, the run has none to show.
  await act(async () => root.render(<MetricSlaLiveStatus slas={[base]} results={[]} ended refreshFailed unavailable />))
  expect(container.querySelector('[role="status"]')?.textContent).toBe('Final metric SLA results are not available for this run.')
  expect(container.textContent).toContain('Average route latency at most 100 ms')
})

it('folds defaults that do not apply into a footer', async () => {
  const applies = sla('a')
  const skipped = sla('b', { family: 'monitor', metric: 'cpu_usage', unit: 'percent' })
  await act(async () => root.render(
    <MetricSlaLiveStatus slas={[applies, skipped]} results={[result(applies, 'pass'), result(skipped, 'not_applicable', { series_evaluated: 0 })]} />,
  ))
  expect(statuses()).toEqual(['SLA status: Within limit so far'])
  expect(container.querySelector('details summary')?.textContent).toBe('1 system default did not apply to this run')
})

it('shows a finished run\'s final results without provisional wording', async () => {
  const base = sla('a')
  await act(async () => root.render(<MetricSlaLiveStatus slas={[base]} results={[result(base, 'fail', { observed: 140 })]} final />))
  expect(container.textContent).not.toContain('Provisional')
  expect(container.textContent).not.toContain('so far')
  expect(container.querySelector('h3')?.textContent).toBe('Metric SLAs')
  expect(container.querySelector('.metric-sla-status')?.textContent).toBe('SLA status: Fail')
})
