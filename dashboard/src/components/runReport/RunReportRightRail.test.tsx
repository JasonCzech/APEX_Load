// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { RunArchiveReport, TestSummary } from '../../types'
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

  const report = {
    manifest: { test_id: 'run-1' },
    overview: { peak_active_vusers: 40 },
    verdict: { status: 'Pass', failed: false, conditional: false, explanation: 'All SLAs met' },
    completeness: { score_pct: 100, status: 'complete', findings: [] },
  } as unknown as RunArchiveReport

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

  it('renders Run gate & provenance by default and switches to selected transaction details', async () => {
    const onClearSelection = vi.fn()
    await act(async () => {
      root.render(
        <RunReportRightRail
          test={test}
          resolvedStatus="COMPLETE"
          report={report}
          annotations={null}
          selection={null}
          onClearSelection={onClearSelection}
          slaRows={[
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
          ]}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          detailsFocusTrigger={0}
          helpFocusTrigger={0}
          defaultHelpTopic={getRunReportDefaultHelpTopic('summary')}
          onClearHelpTopic={vi.fn()}
          currentHash="#/report/run-1"
          onOpenNotes={vi.fn()}
          onOpenExport={vi.fn()}
        />,
      )
    })

    const rail = container.querySelector('[data-testid="run-report-right-rail"]')!
    expect(rail).toBeTruthy()
    expect(rail.textContent).toContain('LOC-RUN-20261128-001')
    expect(rail.textContent).toContain('100%')
    const scenarioLink = Array.from(rail.querySelectorAll('a')).find(a => a.textContent?.includes('Open scenario'))
    expect(scenarioLink?.getAttribute('href')).toContain('returnTo=')

    await act(async () => {
      root.render(
        <RunReportRightRail
          test={test}
          resolvedStatus="COMPLETE"
          report={report}
          annotations={null}
          selection={{ kind: 'transaction', name: 'IDWOL_Lookup', population: 'transaction' }}
          onClearSelection={onClearSelection}
          slaRows={[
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
          ]}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          detailsFocusTrigger={1}
          helpFocusTrigger={0}
          defaultHelpTopic={getRunReportDefaultHelpTopic('performance')}
          onClearHelpTopic={vi.fn()}
          currentHash="#/report/run-1?section=performance"
          onOpenNotes={vi.fn()}
          onOpenExport={vi.fn()}
        />,
      )
    })

    expect(rail.textContent).toContain('IDWOL_Lookup')
    expect(rail.textContent).toContain('48,000')
    expect(rail.textContent).toContain('1,380 ms')
    // The row's SLA result in the scoreboard's words.
    const facts = Object.fromEntries(Array.from(rail.querySelectorAll('dt')).map(term => [term.textContent, term.nextElementSibling?.textContent]))
    expect(facts['SLA result']).toBe('Pass')
  })

  it('names an execution path node\'s response times as the rest of the report does', async () => {
    const node = {
      id: 'action:IDWOL_Lookup', kind: 'action', label: 'IDWOL_Lookup',
      runs: [{ run_id: 'run-1', transactions: 48000, errors: 12, error_pct: 0.03, avg_response_ms: 905.4, min_response_ms: 12.25, p95_ms: 1380, p99_ms: 1850, max_response_ms: 4100 }],
    }
    const analysis = { test_id: 'run-1', graph: { nodes: [node], edges: [] } }
    await act(async () => {
      root.render(
        <RunReportRightRail
          test={test}
          resolvedStatus="COMPLETE"
          report={report}
          annotations={null}
          selection={{ kind: 'analysis-node', node, analysis } as never}
          onClearSelection={vi.fn()}
          slaRows={[]}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          detailsFocusTrigger={1}
          helpFocusTrigger={0}
          defaultHelpTopic={getRunReportDefaultHelpTopic('diagnostics')}
          onClearHelpTopic={vi.fn()}
          currentHash="#/report/run-1?section=diagnostics"
          onOpenNotes={vi.fn()}
          onOpenExport={vi.fn()}
        />,
      )
    })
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

  it('summarises metric SLAs after the acceptance gate and shows a selected metric SLA', async () => {
    const metricSla = (status: MetricSLAResult['status'], id: string): MetricSLAResult => ({
      sla: { id, family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default' },
      status, unit: 'ms', observed: status === 'fail' ? 180 : 40, series_evaluated: 4, series_breached: status === 'fail' || status === 'warning' ? 1 : 0, series_not_evaluated: 0, coverage_pct: 100, message: status === 'fail' ? '1 target breached' : '',
    })
    const results = [metricSla('fail', 'a'), metricSla('warning', 'b'), ...['c', 'd', 'e', 'f'].map(id => metricSla('pass', id)), metricSla('not_applicable', 'g')]
    const onOpenMetricSlas = vi.fn()
    const baseProps = {
      test,
      resolvedStatus: 'COMPLETE',
      report,
      annotations: null,
      onClearSelection: vi.fn(),
      slaRows: [],
      collapsed: false,
      onToggleCollapsed: vi.fn(),
      helpFocusTrigger: 0,
      defaultHelpTopic: getRunReportDefaultHelpTopic('summary'),
      onClearHelpTopic: vi.fn(),
      currentHash: '#/report/run-1',
      onOpenNotes: vi.fn(),
      onOpenExport: vi.fn(),
      metricSlaResults: results,
      onOpenMetricSlas,
    }
    await act(async () => {
      root.render(<RunReportRightRail {...baseProps} selection={null} detailsFocusTrigger={0} />)
    })
    const terms = Array.from(container.querySelectorAll('[data-testid="run-report-rail-default"] dt')).map(dt => dt.textContent)
    expect(terms.indexOf('Metric SLAs')).toBe(terms.indexOf('Acceptance gate') + 1)
    const row = Array.from(container.querySelectorAll('[data-testid="run-report-rail-default"] dt')).find(dt => dt.textContent === 'Metric SLAs')!.parentElement!
    const button = row.querySelector('button')!
    expect(button.textContent).toBe('1 failed · 1 warning · 4 passed')
    await act(async () => button.click())
    expect(onOpenMetricSlas).toHaveBeenCalledTimes(1)

    await act(async () => {
      root.render(<RunReportRightRail {...baseProps} selection={{ kind: 'metric-sla', result: results[0] }} detailsFocusTrigger={1} />)
    })
    const card = container.querySelector('[data-testid="run-report-rail-metric-sla"]')!
    expect(card.textContent).toContain('Average route latency at most 100 ms')
    expect(card.textContent).toContain('SLA status: Fail')
    expect(card.textContent).toContain('180 ms')
    expect(card.textContent).toContain('1 of 4 breached')
    expect(card.textContent).toContain('System default')
    expect(card.textContent).toContain('1 target breached')

    // The one SLA vocabulary: a missed warning-only limit says so.
    await act(async () => {
      root.render(<RunReportRightRail {...baseProps} selection={{ kind: 'metric-sla', result: results[1] }} detailsFocusTrigger={2} />)
    })
    expect(container.querySelector('[data-testid="run-report-rail-metric-sla"]')!.textContent).toContain('SLA status: Missed — warning only')
  })

  it('omits the metric SLA row when the run has none', async () => {
    await act(async () => {
      root.render(
        <RunReportRightRail
          test={test}
          resolvedStatus="COMPLETE"
          report={report}
          annotations={null}
          selection={null}
          onClearSelection={vi.fn()}
          slaRows={[]}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          detailsFocusTrigger={0}
          helpFocusTrigger={0}
          defaultHelpTopic={getRunReportDefaultHelpTopic('summary')}
          onClearHelpTopic={vi.fn()}
          currentHash="#/report/run-1"
          onOpenNotes={vi.fn()}
          onOpenExport={vi.fn()}
        />,
      )
    })
    expect(container.textContent).not.toContain('Metric SLAs')
  })
})
