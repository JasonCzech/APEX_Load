// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { TestSummary } from '../types'
import type { MetricSlaLiveStatus } from './useMetricSlaLiveStatus'

const liveStatus = vi.hoisted(() => ({ value: undefined as unknown, calls: [] as Array<[string | undefined, string | undefined]>, mounts: 0 }))
vi.mock('./useExecutionMetricsStream', () => ({
  useExecutionMetricsStream: () => ({ localMetricsHistory: [], latestMetrics: undefined }),
}))
vi.mock('./useMetricSlaLiveStatus', async importOriginal => {
  const { useEffect } = await import('react')
  return {
    ...await importOriginal<typeof import('./useMetricSlaLiveStatus')>(),
    useMetricSlaLiveStatus: (testId: string | undefined, status: string | undefined) => {
      liveStatus.calls.push([testId, status])
      // Each mount stands for a poller starting.
      useEffect(() => { liveStatus.mounts += 1 }, [])
      return liveStatus.value
    },
  }
})

import CommandCenterPrototype from './CommandCenterPrototype'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const EMPTY: MetricSlaLiveStatus = { slas: [], frozen: true, results: [], final: false, preparing: false, unavailable: false, ended: false, loaded: true, error: '' }
const sla = { id: 'lat', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default' }
const WITH_SLAS = {
  ...EMPTY,
  slas: [sla],
  results: [{ sla, status: 'fail', unit: 'ms', observed: 140, series_evaluated: 1, series_breached: 1, series_not_evaluated: 0, coverage_pct: 100, message: '' }],
  provisional: { complete: true },
} as unknown as MetricSlaLiveStatus

function runningTest(): TestSummary {
  const startedAt = new Date(Date.now() - 60_000).toISOString()
  return {
    id: 'live-slas',
    name: 'Metric SLA run',
    status: 'RUNNING',
    duration: '5m',
    total_vusers: 1,
    created_at: startedAt,
    started_at: startedAt,
    groups: [{ name: 'Checkout', protocol: 'http', script_id: 'script-checkout', script_name: 'Checkout', vusers: 1 }],
    live_metrics: {
      timestamp: new Date().toISOString(),
      active_vusers: 1,
      tps: 2,
      avg_response_ms: 40,
      error_pct: 0,
      total_transactions: 120,
      total_errors: 0,
      p50_ms: 30,
      p90_ms: 50,
      p95_ms: 60,
      p99_ms: 80,
    },
  }
}

describe('CommandCenterPrototype metric SLAs tab', () => {
  let container: HTMLDivElement
  let root: Root
  const metricSlasTab = () => tabs().find(tab => tab.textContent === 'Metric SLAs') as HTMLButtonElement | undefined
  const tabs = () => Array.from(container.querySelectorAll('[role="tablist"][aria-label="OPS data tables"] [role="tab"]'))
  const render = () => act(async () => {
    root.render(<CommandCenterPrototype testId="live-slas" initialTest={runningTest()} history={[]} />)
  })

  beforeEach(() => {
    window.localStorage.clear()
    liveStatus.value = EMPTY
    liveStatus.calls = []
    liveStatus.mounts = 0
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    vi.restoreAllMocks()
    container.remove()
  })

  it('has no Metric SLAs tab for a run without metric SLAs', async () => {
    await render()
    expect(tabs().map(tab => tab.textContent)).toEqual(['Groups', 'Transactions', 'Error details', 'Infrastructure', 'Diagnostics'])
    expect(liveStatus.calls[liveStatus.calls.length - 1]).toEqual(['live-slas', 'RUNNING'])
  })

  it('adds the tab for a run with metric SLAs and shows the provisional table in it', async () => {
    liveStatus.value = WITH_SLAS
    await render()
    expect(tabs().map(tab => tab.textContent)).toEqual(['Groups', 'Transactions', 'Error details', 'Infrastructure', 'Metric SLAs', 'Diagnostics'])
    await act(async () => { metricSlasTab()!.click() })
    // The table is a lazy chunk.
    await act(async () => { await vi.dynamicImportSettled() })
    expect(metricSlasTab()!.getAttribute('aria-selected')).toBe('true')
    const surface = container.querySelector('.command-table-surface')!
    // The tab's content is a tab panel named like the other tables' panels.
    const panel = surface.querySelector('[role="tabpanel"][aria-label="Metric SLAs"]')
    expect(panel?.getAttribute('tabindex')).toBe('0')
    expect(panel?.textContent).toContain('Metric SLAs so far')
    expect(surface.textContent).toContain('Metric SLAs so far')
    expect(surface.textContent).toContain('Breaching so far')
    expect(surface.textContent).toContain('Average route latency at most 100 ms')
    // The row filter does not apply to this table.
    expect(container.querySelector('.command-table-filter')).toBeNull()
  })

  it('shows a run\'s metric SLAs when it has no request samples, where neither view renders', async () => {
    liveStatus.value = WITH_SLAS
    const idle = runningTest()
    idle.live_metrics = { ...idle.live_metrics!, tps: 0, avg_response_ms: 0, total_transactions: 0 }
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-slas" initialTest={idle} history={[]} />)
    })
    await act(async () => { await vi.dynamicImportSettled() })
    expect(container.querySelector('[aria-label="No request samples"]')).not.toBeNull()
    expect(tabs()).toEqual([])
    const panel = container.querySelector('.command-no-samples-metric-slas')
    expect(panel?.textContent).toContain('Metric SLAs so far')
    expect(panel?.textContent).toContain('Average route latency at most 100 ms')
    liveStatus.value = EMPTY
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-slas" initialTest={idle} history={[]} />)
    })
    expect(container.querySelector('.command-no-samples-metric-slas')).toBeNull()
  })

  it('keeps one poller when the first request sample arrives and when the view changes', async () => {
    liveStatus.value = WITH_SLAS
    const idle = runningTest()
    idle.live_metrics = { ...idle.live_metrics!, tps: 0, avg_response_ms: 0, total_transactions: 0 }
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-slas" initialTest={idle} history={[]} />)
    })
    await act(async () => { await vi.dynamicImportSettled() })
    expect(container.querySelector('.command-no-samples-metric-slas')).not.toBeNull()
    expect(liveStatus.mounts).toBe(1)
    await render()
    await act(async () => { await vi.dynamicImportSettled() })
    expect(container.querySelector('[aria-label="No request samples"]')).toBeNull()
    expect(tabs().map(tab => tab.textContent)).toContain('Metric SLAs')
    expect(liveStatus.mounts).toBe(1)
    const graphWall = Array.from(container.querySelectorAll<HTMLElement>('.command-center-variant-toggle button, .command-center-variant-toggle [role="radio"]')).find(option => option.textContent?.includes('Graph Wall'))
    expect(graphWall).toBeDefined()
    await act(async () => { graphWall!.click() })
    expect(container.querySelector('[aria-label="Runtime graph wall"]')).not.toBeNull()
    expect(liveStatus.mounts).toBe(1)
  })

  it('falls back to Groups when the selected run no longer has metric SLAs', async () => {
    liveStatus.value = WITH_SLAS
    await render()
    await act(async () => { metricSlasTab()!.click() })
    await act(async () => { await vi.dynamicImportSettled() })
    liveStatus.value = EMPTY
    await render()
    expect(tabs().map(tab => tab.textContent)).toEqual(['Groups', 'Transactions', 'Error details', 'Infrastructure', 'Diagnostics'])
    expect(tabs()[0].getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.command-table-filter')).not.toBeNull()
  })
})
