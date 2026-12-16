// @vitest-environment jsdom
import { act, useState, type ComponentProps } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { TestSummary } from '../../types'
import type { MetricSLAResult } from '../../types/metricSla'
import RunReportRightRail from './RunReportRightRail'
import { getRunReportDefaultHelpTopic } from './runReportHelpCatalog'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('RunReportRightRail', () => {
  let container: HTMLDivElement
  let root: Root

  const test: TestSummary = {
    id: 'run-1',
    ref_key: 'LOC-RUN-20261128-001',
    name: 'CSI 2611',
    status: 'COMPLETE',
    duration: '30m',
    total_vusers: 40,
    scenario_id: 'scn-2611',
    project_id: 'proj-1',
    created_at: '2026-11-28T15:00:00Z',
    started_at: '2026-11-28T15:00:00Z',
    ended_at: '2026-11-28T15:30:00Z',
    groups: [
      { name: '2611+IDWOL', script_id: 'scr-1', script_name: '2611+IDWOL', protocol: 'soap', vusers: 20 },
    ],
  } as TestSummary

  const slaRows = [
    {
      name: 'IDWOL_Lookup',
      volume: 48000,
      p50_ms: 810,
      p90_ms: 1120,
      p95_ms: 1380,
      p99_ms: 1850,
      error_pct: 0,
      has_sla: true,
      sla_ms: 2000,
      result_kind: 'pass',
      result: 'Pass',
    },
  ]

  const baseProps = (): ComponentProps<typeof RunReportRightRail> => ({
    test,
    selection: null,
    onClearSelection: vi.fn(),
    slaRows: [],
    collapsed: false,
    onToggleCollapsed: vi.fn(),
    detailsFocusTrigger: 0,
    helpFocusTrigger: 0,
    defaultHelpTopic: getRunReportDefaultHelpTopic('verdict'),
    onClearHelpTopic: vi.fn(),
    currentHash: '#/report/run-1',
  })

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('shows no summary rows: only the run\'s reference and ID to copy, then the selection', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    const clipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    try {
      await act(async () => root.render(<RunReportRightRail {...baseProps()} />))
      const rail = container.querySelector('[data-testid="run-report-right-rail"]')!
      expect(rail).toBeTruthy()
      const facts = container.querySelector('[data-testid="run-report-rail-facts"]')!
      expect(Array.from(facts.querySelectorAll('dt')).map(term => term.textContent)).toEqual(['Reference', 'Run ID'])
      expect(facts.textContent).toContain('LOC-RUN-20261128-001')
      // The header, verdict and Confidence chip hold the rest; the toolbar holds the entry points.
      const terms = Array.from(rail.querySelectorAll('dt')).map(term => term.textContent)
      for (const removed of ['Acceptance gate', 'Metric SLAs', 'Load', 'Duration', 'Evidence coverage', 'Telemetry health', 'Continue on error']) {
        expect(terms).not.toContain(removed)
      }
      const buttons = Array.from(rail.querySelectorAll('button')).map(button => button.textContent)
      for (const removed of ['Export & share', 'Run notes', 'Sign off', 'Edit sign-off']) expect(buttons).not.toContain(removed)
      expect(rail.textContent).not.toContain('Workload & provenance')
      expect(rail.textContent).not.toContain('Open scenario')
      expect(rail.textContent).toContain('Nothing selected')

      await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Copy run ID"]')!.click())
      expect(writeText).toHaveBeenCalledWith('run-1')
    } finally {
      if (clipboard) Object.defineProperty(navigator, 'clipboard', clipboard)
      else delete (navigator as { clipboard?: unknown }).clipboard
    }

    await act(async () => root.render(
      <RunReportRightRail
        {...baseProps()}
        selection={{ kind: 'transaction', name: 'IDWOL_Lookup', population: 'transaction' }}
        slaRows={slaRows}
        detailsFocusTrigger={1}
        defaultHelpTopic={getRunReportDefaultHelpTopic('performance')}
        currentHash="#/report/run-1?section=performance"
      />,
    ))
    const rail = container.querySelector('[data-testid="run-report-right-rail"]')!
    expect(rail.textContent).toContain('IDWOL_Lookup')
    expect(rail.textContent).toContain('48,000')
    expect(rail.textContent).toContain('1,380 ms')
    // The facts strip stays above the selection.
    expect(container.querySelector('[data-testid="run-report-rail-facts"]')).not.toBeNull()
    // The row's SLA result in the scoreboard's words.
    const card = container.querySelector('[data-testid="run-report-rail-transaction"]')!
    const facts = Object.fromEntries(Array.from(card.querySelectorAll('dt')).map(term => [term.textContent, term.nextElementSibling?.textContent]))
    expect(facts['SLA result']).toBe('Pass')
  })

  it('opens on selection: a new details request opens a collapsed rail, and only a new one', async () => {
    const onOpen = vi.fn()
    const render = (props: Partial<ComponentProps<typeof RunReportRightRail>>) => act(async () => root.render(<RunReportRightRail {...baseProps()} collapsed onOpen={onOpen} {...props} />))
    await render({})
    // Collapsed: only the restore control, and nothing asks to open it.
    expect(container.querySelector('[data-testid="run-report-right-rail"]')).toBeNull()
    expect(container.querySelector('button')?.getAttribute('aria-expanded')).toBe('false')
    expect(onOpen).not.toHaveBeenCalled()

    await render({ selection: { kind: 'transaction', name: 'IDWOL_Lookup', population: 'transaction' }, detailsFocusTrigger: 1 })
    expect(onOpen).toHaveBeenCalledTimes(1)
    // Collapsed again by the reader with the same selection: it stays collapsed.
    await render({ selection: { kind: 'transaction', name: 'IDWOL_Lookup', population: 'transaction' }, detailsFocusTrigger: 1 })
    expect(onOpen).toHaveBeenCalledTimes(1)
    await render({ selection: { kind: 'transaction', name: 'IDWOL_Lookup', population: 'transaction' }, detailsFocusTrigger: 2 })
    expect(onOpen).toHaveBeenCalledTimes(2)
    // An open rail is not asked to open.
    await render({ collapsed: false, detailsFocusTrigger: 3 })
    expect(onOpen).toHaveBeenCalledTimes(2)
  })

  it('as a narrow-width overlay, moves focus into the details on selection, and Escape closes it and returns focus to the row', async () => {
    const matchMedia = Object.getOwnPropertyDescriptor(window, 'matchMedia')
    let narrow = true
    Object.defineProperty(window, 'matchMedia', { configurable: true, value: (query: string) => ({ matches: narrow && query.includes('1320px'), media: query }) })
    function Harness() {
      const [collapsed, setCollapsed] = useState(true)
      const [trigger, setTrigger] = useState(0)
      return (
        <>
          <button type="button" data-testid="row" onClick={() => setTrigger(value => value + 1)}>IDWOL_Lookup row</button>
          <RunReportRightRail
            {...baseProps()}
            selection={trigger ? { kind: 'transaction', name: 'IDWOL_Lookup', population: 'transaction' } : null}
            collapsed={collapsed}
            onToggleCollapsed={() => setCollapsed(value => !value)}
            onOpen={() => setCollapsed(false)}
            detailsFocusTrigger={trigger}
          />
        </>
      )
    }
    try {
      await act(async () => root.render(<Harness />))
      const row = container.querySelector<HTMLButtonElement>('[data-testid="row"]')!
      row.focus()
      await act(async () => row.click())
      const details = container.querySelector<HTMLElement>('[data-testid="run-report-right-rail-details"]')!
      expect(details).not.toBeNull()
      expect(details.contains(document.activeElement)).toBe(true)
      // Escape from inside the overlay closes it and hands the focus back.
      await act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
      expect(container.querySelector('[data-testid="run-report-right-rail"]')).toBeNull()
      expect(document.activeElement).toBe(row)

      // A row that is gone by the time Escape is pressed: the restore control takes the focus.
      await act(async () => row.click())
      expect(container.querySelector('[data-testid="run-report-right-rail-details"]')!.contains(document.activeElement)).toBe(true)
      const parent = row.parentNode!
      row.remove()
      await act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
      expect(document.activeElement).toBe(container.querySelector('.settings-right-rail-restore'))
      parent.insertBefore(row, parent.firstChild)
      row.focus()

      // At full width the rail is a column: Escape leaves it open and the focus stays on the row.
      narrow = false
      await act(async () => row.click())
      expect(container.querySelector('[data-testid="run-report-right-rail"]')).not.toBeNull()
      expect(document.activeElement).toBe(row)
      await act(async () => { container.querySelector('[data-testid="run-report-right-rail"] button')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
      expect(container.querySelector('[data-testid="run-report-right-rail"]')).not.toBeNull()
    } finally {
      if (matchMedia) Object.defineProperty(window, 'matchMedia', matchMedia)
      else delete (window as { matchMedia?: unknown }).matchMedia
    }
  })

  it('names an execution path node\'s response times as the rest of the report does', async () => {
    const node = {
      id: 'action:IDWOL_Lookup', kind: 'action', label: 'IDWOL_Lookup',
      runs: [{ run_id: 'run-1', transactions: 48000, errors: 12, error_pct: 0.03, avg_response_ms: 905.4, min_response_ms: 12.25, p95_ms: 1380, p99_ms: 1850, max_response_ms: 4100 }],
    }
    const analysis = { test_id: 'run-1', graph: { nodes: [node], edges: [] } }
    await act(async () => root.render(
      <RunReportRightRail
        {...baseProps()}
        selection={{ kind: 'analysis-node', node, analysis } as never}
        detailsFocusTrigger={1}
        defaultHelpTopic={getRunReportDefaultHelpTopic('time')}
        currentHash="#/report/run-1?section=time"
      />,
    ))
    const panel = container.querySelector('[data-testid="run-report-rail-analysis"]')!
    expect(panel).toBeTruthy()
    const facts = Object.fromEntries(Array.from(panel.querySelectorAll('dt')).map(term => [term.textContent, term.nextElementSibling?.textContent]))
    expect(facts).toMatchObject({
      'Avg response time': '905 ms',
      'Min response time': '12.3 ms',
      'P95 response time': '1,380 ms',
      'P99 response time': '1,850 ms',
      'Max response time': '4,100 ms',
    })
    expect(panel.textContent).not.toMatch(/latency/i)
  })

  it('shows a selected metric SLA in the one SLA vocabulary', async () => {
    const metricSla = (status: MetricSLAResult['status'], id: string): MetricSLAResult => ({
      sla: { id, family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default' },
      status, unit: 'ms', observed: status === 'fail' ? 180 : 40, series_evaluated: 4, series_breached: status === 'fail' || status === 'warning' ? 1 : 0, series_not_evaluated: 0, coverage_pct: 100, message: status === 'fail' ? '1 target breached' : '',
    })
    const results = [metricSla('fail', 'a'), metricSla('warning', 'b')]
    await act(async () => root.render(<RunReportRightRail {...baseProps()} selection={{ kind: 'metric-sla', result: results[0] }} detailsFocusTrigger={1} />))
    const card = container.querySelector('[data-testid="run-report-rail-metric-sla"]')!
    expect(card.textContent).toContain('Average route latency at most 100 ms')
    expect(card.textContent).toContain('SLA status: Fail')
    expect(card.textContent).toContain('180 ms')
    expect(card.textContent).toContain('1 of 4 breached')
    expect(card.textContent).toContain('System default')
    expect(card.textContent).toContain('1 target breached')

    // A missed warning-only limit says so.
    await act(async () => root.render(<RunReportRightRail {...baseProps()} selection={{ kind: 'metric-sla', result: results[1] }} detailsFocusTrigger={2} />))
    expect(container.querySelector('[data-testid="run-report-rail-metric-sla"]')!.textContent).toContain('SLA status: Missed — warning only')
  })

  it('defaults to the Filters tab when filtersSlot is provided and switches cleanly on triggers', async () => {
    const onOpen = vi.fn()
    await act(async () => root.render(
      <RunReportRightRail
        {...baseProps()}
        filtersSlot={<div data-testid="custom-filters-panel">Filters body</div>}
        filtersActiveCount={2}
        onOpen={onOpen}
      />,
    ))
    const filtersTab = Array.from(container.querySelectorAll('[role="tab"]')).find(tab => tab.textContent?.includes('Filters'))!
    expect(filtersTab.getAttribute('aria-selected')).toBe('true')
    expect(filtersTab.textContent).toContain('2')
    const filtersBody = container.querySelector('[data-testid="run-report-right-rail-filters"]')
    expect(filtersBody?.classList.contains('settings-right-rail-panel-body')).toBe(true)
    expect(filtersBody?.querySelector('[data-testid="custom-filters-panel"]')).not.toBeNull()

    await act(async () => root.render(
      <RunReportRightRail
        {...baseProps()}
        filtersSlot={<div data-testid="custom-filters-panel">Filters body</div>}
        filtersActiveCount={2}
        detailsFocusTrigger={1}
        selection={{ kind: 'transaction', name: 'IDWOL_Lookup', population: 'transaction' }}
        onOpen={onOpen}
      />,
    ))
    const detailsTab = Array.from(container.querySelectorAll('[role="tab"]')).find(tab => tab.textContent?.includes('Details'))!
    expect(detailsTab.getAttribute('aria-selected')).toBe('true')

    await act(async () => root.render(
      <RunReportRightRail
        {...baseProps()}
        filtersSlot={<div data-testid="custom-filters-panel">Filters body</div>}
        filtersActiveCount={2}
        detailsFocusTrigger={1}
        filtersFocusTrigger={1}
        onOpen={onOpen}
      />,
    ))
    const filtersTabAfter = Array.from(container.querySelectorAll('[role="tab"]')).find(tab => tab.textContent?.includes('Filters'))!
    expect(filtersTabAfter.getAttribute('aria-selected')).toBe('true')
  })

  it('matches actionsStats case-insensitively in the transaction inspector', async () => {
    await act(async () => root.render(
      <RunReportRightRail
        {...baseProps()}
        detailsFocusTrigger={1}
        selection={{ kind: 'transaction', name: 'IDWOL_Lookup', population: 'transaction' }}
        actionsStats={{
          idwol_lookup: {
            transactions: 48000,
            errors: 12,
            error_pct: 0.025,
            avg_response_ms: 777,
            min_response_ms: 100,
            max_response_ms: 2100,
          },
        }}
      />,
    ))
    const panel = container.querySelector('[data-testid="run-report-rail-transaction"]')!
    expect(panel.textContent).toContain('777 ms')
  })
})
