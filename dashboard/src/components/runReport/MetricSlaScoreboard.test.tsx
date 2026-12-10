// @vitest-environment jsdom
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricSLAResult, ResolvedMetricSLA } from '../../types/metricSla'
import { legacyMetricSlaResult } from '../metricSlaModel'
import MetricSlaScoreboard from './MetricSlaScoreboard'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function sla(overrides: Partial<ResolvedMetricSLA> = {}): ResolvedMetricSLA {
  return { id: 'route-latency', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default', ...overrides }
}

function result(status: MetricSLAResult['status'], overrides: Partial<MetricSLAResult> = {}): MetricSLAResult {
  return { sla: sla({ id: `sla-${status}` }), status, unit: 'ms', series_evaluated: 1, series_breached: status === 'fail' || status === 'warning' ? 1 : 0, series_not_evaluated: 0, coverage_pct: 100, message: '', ...overrides }
}

describe('MetricSlaScoreboard', () => {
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
  })

  const render = async (node: ReactNode) => {
    await act(async () => root.render(node))
  }
  const bodyRows = () => Array.from(container.querySelectorAll<HTMLTableRowElement>('table.run-report-table > tbody > tr:not([hidden])'))
  const statusTexts = () => bodyRows().map(row => row.cells[0]?.textContent ?? '')

  it('renders nothing without results', async () => {
    await render(<MetricSlaScoreboard results={[]} />)
    expect(container.innerHTML).toBe('')
    await render(<MetricSlaScoreboard results={undefined} />)
    expect(container.innerHTML).toBe('')
  })

  it('lists results worst first with a screen-reader status prefix and the report columns', async () => {
    await render(
      <MetricSlaScoreboard
        results={[
          result('pass', { observed: 42 }),
          result('not_evaluated', { sla: sla({ id: 'jitter', metric: 'jitter_ms', comparator: 'lt', threshold: 20, severity: 'warning', provenance: 'scenario' }), series_evaluated: 0, series_not_evaluated: 2, message: 'No probes reached the target.' }),
          result('fail', { observed: 180.456, series_evaluated: 4, series_breached: 1, sla: sla({ id: 'fail-one', provenance: 'scenario_override' }) }),
          result('warning'),
        ]}
      />,
    )
    const section = container.querySelector('section[data-report-focus="metric-slas"]')
    expect(section?.getAttribute('aria-label')).toBe('Metric SLAs')
    expect(statusTexts()).toEqual(['SLA status: Fail', 'SLA status: Missed — warning only', 'SLA status: Not observed', 'SLA status: Pass'])
    const headers = Array.from(container.querySelectorAll('table.run-report-table > thead th')).map(th => th.textContent?.replace(/[↑↓]/g, '').trim())
    expect(headers).toEqual(['Result', 'Metric SLA', 'Observed', 'Limit', 'Series', 'Severity', 'Origin'])
    const failRow = bodyRows()[0]
    expect(failRow.textContent).toContain('Average route latency at most 100 ms')
    expect(failRow.textContent).toContain('180.46 ms')
    expect(failRow.textContent).toContain('1 of 4 breached')
    expect(failRow.textContent).toContain('Fail the run')
    expect(failRow.textContent).toContain('Overridden in this scenario')
    const notEvaluated = bodyRows()[2]
    expect(notEvaluated.textContent).toContain('Average route jitter less than 20 ms')
    expect(notEvaluated.textContent).toContain('No probes reached the target.')
    expect(notEvaluated.textContent).toContain('None evaluated')
    expect(notEvaluated.textContent).toContain('Warning only')
    expect(notEvaluated.textContent).toContain('Scenario')
  })

  it('filters by result and text and toggles the result sort', async () => {
    await render(
      <MetricSlaScoreboard
        results={[
          result('pass', { sla: sla({ id: 'p', metric: 'dns_ms' }) }),
          result('fail'),
          result('warning', { sla: sla({ id: 'w', family: 'monitor', metric: 'cpu', unit: 'percent' }) }),
        ]}
      />,
    )
    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Filter by metric SLA result"]')!
    // The page's one SLA vocabulary (metricVocabulary slaStatusLabel), as in the result column.
    expect(Array.from(select.options).map(option => option.textContent)).toEqual(['All results', 'Fail', 'Missed — warning only', 'Not observed', 'Pass'])
    await act(async () => {
      select.value = 'pass'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(statusTexts()).toEqual(['SLA status: Pass'])
    expect(container.textContent).toContain('1 of 3 shown')
    await act(async () => {
      select.value = 'all'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const input = container.querySelector<HTMLInputElement>('input[aria-label="Filter metric SLAs"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(input, 'cpu')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(statusTexts()).toEqual(['SLA status: Missed — warning only'])
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(input, '')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const resultSort = Array.from(container.querySelectorAll<HTMLButtonElement>('button.run-report-table-sort')).find(button => button.textContent?.startsWith('Result'))!
    await act(async () => resultSort.click())
    expect(statusTexts()).toEqual(['SLA status: Pass', 'SLA status: Missed — warning only', 'SLA status: Fail'])
    expect(resultSort.closest('th')?.getAttribute('aria-sort')).toBe('descending')
  })

  it('expands a row to its series and notes truncation', async () => {
    const series = Array.from({ length: 20 }, (_, index) => ({ source_name: 'Route probe', dimensions: { target: `t${index}` }, status: index === 0 ? 'fail' as const : 'pass' as const, observed: 200 - index, coverage_pct: 100, samples: 30 }))
    await render(<MetricSlaScoreboard results={[result('fail', { series, series_truncated: true, series_evaluated: 140, series_breached: 1, series_not_evaluated: 3 })]} />)
    const toggle = container.querySelector<HTMLButtonElement>('button.metric-sla-series-toggle')!
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    const controlled = toggle.getAttribute('aria-controls')!
    expect(controlled).toBeTruthy()
    const panel = document.getElementById(controlled)
    expect(panel?.closest('tr')?.hidden).toBe(true)
    await act(async () => toggle.click())
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    expect(panel?.closest('tr')?.hidden).toBe(false)
    const seriesRows = panel?.querySelectorAll(':scope table > tbody > tr') ?? []
    expect(seriesRows).toHaveLength(20)
    expect(seriesRows[0].textContent).toContain('Route probe · target=t0')
    expect(seriesRows[0].textContent).toContain('200 ms')
    expect(seriesRows[0].textContent).toContain('SLA status: Fail')
    expect(panel?.textContent).toContain('Showing the 20 worst of 143 series.')
    await act(async () => toggle.click())
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
  })

  it('collapses not-applicable results into a footer disclosure', async () => {
    await render(
      <MetricSlaScoreboard
        results={[
          result('pass'),
          result('not_applicable', { sla: sla({ id: 'na-1', metric: 'tls_ms' }), message: 'No route latency probes were recorded.' }),
          result('not_applicable', { sla: sla({ id: 'na-2', metric: 'dns_ms' }) }),
          result('not_applicable', { sla: sla({ id: 'na-3', metric: 'connect_ms' }) }),
        ]}
      />,
    )
    expect(statusTexts()).toEqual(['SLA status: Pass'])
    const details = container.querySelector('details.metric-sla-footer')
    expect(details?.querySelector('summary')?.textContent).toBe('3 system defaults did not apply to this run')
    expect(details?.textContent).toContain('Average route TLS time at most 100 ms')
    expect(details?.textContent).toContain('No route latency probes were recorded.')
  })

  it('renders only the footer when every result is not applicable', async () => {
    await render(<MetricSlaScoreboard results={[result('not_applicable', { sla: sla({ provenance: 'scenario_override' }) })]} />)
    expect(container.querySelector('table')).toBeNull()
    expect(container.querySelector('details summary')?.textContent).toBe('1 metric SLA did not apply to this run')
  })

  it('shows provider-pinned rows and selects a row', async () => {
    const legacy = legacyMetricSlaResult(0, {
      rule: { source_id: 'prom', metric: 'cpu', unit: 'percent', statistic: 'max', comparator: 'lte', threshold: 80, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 },
      status: 'fail', observed: 93, coverage_pct: 100, eligible_buckets: 10, message: 'breached',
    })
    const onSelect = vi.fn()
    await render(<MetricSlaScoreboard results={[legacy]} onSelect={onSelect} selectedId="provider-pinned:1" />)
    const row = bodyRows()[0]
    expect(row.textContent).toContain('Maximum cpu at most 80%')
    expect(row.textContent).toContain('Source prom')
    expect(row.textContent).toContain('93%')
    expect(row.textContent).toContain('Provider-pinned')
    const select = row.querySelector<HTMLButtonElement>('button.metric-sla-name-button')!
    expect(select.getAttribute('aria-pressed')).toBe('true')
    await act(async () => select.click())
    expect(onSelect).toHaveBeenCalledWith(legacy)
  })

  it('renders a compact archive form without controls', async () => {
    await render(<MetricSlaScoreboard compact reportFocus="archive-metric-slas" results={[result('pass', { sla: sla({ severity: 'warning' }) }), result('fail')]} />)
    expect(container.querySelector('h3')?.textContent).toBe('Metric SLAs')
    expect(container.querySelector('select')).toBeNull()
    expect(container.querySelector('input')).toBeNull()
    const wrap = container.querySelector<HTMLElement>('.advanced-group-table-wrap[role="region"]')
    expect(wrap?.getAttribute('tabindex')).toBe('0')
    const headers = Array.from(wrap?.querySelectorAll(':scope > table > thead th') ?? []).map(th => th.textContent)
    expect(headers).toEqual(['Result', 'Metric SLA', 'Observed', 'Limit', 'Series'])
    const rows = Array.from(wrap?.querySelectorAll<HTMLTableRowElement>(':scope > table > tbody > tr:not([hidden])') ?? [])
    expect(rows.map(item => item.cells[0].textContent)).toEqual(['SLA status: Fail', 'SLA status: Pass'])
    expect(rows[1].textContent).toContain('System default · Warning only')
  })
})
