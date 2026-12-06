// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { RunArchiveReport, TestSummary } from '../../types'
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
})
