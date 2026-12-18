// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import CommandCenterLiveTables from './CommandCenterLiveTables'
import CommandCenterOverview from './CommandCenterOverview'
import TestExecutionManifestCard from './TestExecutionManifestCard'
import TestExecutionRunState from './TestExecutionRunState'
import { sanitizeReturnToOrigin, sharedAssetsHrefWithReturn } from './sharedAssetsNavigation'
import { returnToOriginLabel } from './returnToOriginLabel'
import type { TestRunManifest, TestSummary } from '../types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('Live run UX audit panels and deep links', () => {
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
    vi.restoreAllMocks()
  })

  it('preserves returnTo for command-center run deep links and renders live table links', async () => {
    const href = sharedAssetsHrefWithReturn('test-data', '#/command-center/run-42?projectId=proj-7', 'tbl-1', 'live')
    expect(href).toContain('kind=live')
    expect(href).toContain('resourceId=tbl-1')
    expect(decodeURIComponent(href)).toContain('returnTo=#/command-center/run-42?projectId=proj-7')

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
      if (url.includes('/live-tables')) {
        return new Response(JSON.stringify({ tables: [], project_tables: [{ attachment_id: 'att-1', table_id: 'tbl-1', alias: 'orders', state: 'active' }] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      return new Response(JSON.stringify({}), { status: 200, headers: { 'Content-Type': 'application/json' } })
    })

    const onOpen = vi.fn()
    await act(async () => {
      root.render(<CommandCenterLiveTables testId="run-42" projectId="proj-7" returnTo="#/command-center/run-42?projectId=proj-7" onOpen={onOpen} />)
      await Promise.resolve()
      await Promise.resolve()
    })
    await act(async () => { await Promise.resolve() })

    const link = container.querySelector<HTMLAnchorElement>('a')
    expect(link?.getAttribute('href')).toContain('returnTo=')
    expect(decodeURIComponent(link?.getAttribute('href') || '')).toContain('#/command-center/run-42?projectId=proj-7')
    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Open live tables')?.click()
    })
    expect(onOpen).toHaveBeenCalledTimes(1)
  })

  it('formats status filter labels, shows P95 (ms), and appends % to error rate in CommandCenterOverview', async () => {
    const run: TestSummary = {
      id: 'run-1',
      ref_key: 'RUN-1',
      name: 'Checkout load',
      status: 'RUNNING',
      total_vusers: 20,
      duration: '10m',
      created_at: '2026-06-08T13:00:00Z',
      started_at: '2026-06-08T13:00:00Z',
      groups: [{ name: 'api', protocol: 'http', vusers: 20 }],
      live_metrics: {
        timestamp: new Date().toISOString(),
        active_vusers: 12,
        tps: 45,
        request_rate: 90,
        requests: 90,
        request_errors: 9,
        run_total_requests: 100,
        run_request_errors: 10,
        p95_ms: 142.4,
      },
    } as unknown as TestSummary
    const shakeoutRun: TestSummary = {
      ...run,
      id: 'run-2',
      ref_key: 'RUN-2',
      name: 'Waiting shakeout',
      status: 'SHAKEOUT_REVIEW',
      live_metrics: undefined,
    }

    await act(async () => {
      root.render(
        <CommandCenterOverview
          runs={[run, shakeoutRun]}
          loading={false}
          error=""
          scopeLabel="Project"
          scopeReady
          onRefresh={vi.fn()}
          onSelectRun={vi.fn()}
        />,
      )
    })

    const statusOptions = Array.from(container.querySelectorAll<HTMLOptionElement>('select option')).map(option => option.textContent)
    expect(statusOptions).toContain('Running')
    expect(statusOptions).toContain('Shakeout review')
    const headers = Array.from(container.querySelectorAll('th')).map(th => th.textContent)
    expect(headers).toContain('P95 (ms)')
    expect(container.querySelector('[data-label="P95 (ms)"]')?.textContent).toBe('142.4')
    expect(container.querySelector('[data-label="Error % (run to date)"]')?.textContent).toBe('10.00%')
  })

  it('renders actionable Command Center, Scenario, and Script navigation controls in Advanced run details sub-cards', async () => {
    const onOpenCommandCenter = vi.fn()
    const onOpenScenario = vi.fn()
    const onEditScript = vi.fn()
    const test: TestSummary = {
      id: 'run-1',
      project_id: 'proj-1',
      scenario_id: 'scen-1',
      name: 'Checkout run',
      status: 'RUNNING',
      total_vusers: 10,
      duration: '5m',
      created_at: '2026-06-08T13:00:00Z',
      groups: [{ name: 'api', protocol: 'http', script_id: 'scr-1', script_name: 'Checkout Script', vusers: 10 }],
    }

    await act(async () => {
      root.render(
        <TestExecutionRunState
          test={test}
          groupMetrics={[]}
          remainingSeconds={120}
          onOpenCommandCenter={onOpenCommandCenter}
          onOpenScenario={onOpenScenario}
        />,
      )
    })

    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Open Command Center')?.click()
      Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Open scenario')?.click()
    })
    expect(onOpenCommandCenter).toHaveBeenCalledTimes(1)
    expect(onOpenScenario).toHaveBeenCalledTimes(1)

    const manifest: TestRunManifest = {
      schema_version: '1',
      test_id: 'run-1',
      test_name: 'Checkout run',
      status: 'RUNNING',
      source: 'live',
      generated_at: '2026-06-08T13:00:00Z',
      identity: {
        project_id: 'proj-1',
        scenario_id: 'scen-1',
        created_at: '2026-06-08T13:00:00Z',
      },
      initial_configuration: {
        status: 'QUEUED',
        duration: '5m',
        total_vusers: 10,
      },
      current_configuration: {
        status: 'RUNNING',
        duration: '5m',
        total_vusers: 10,
      },
      scripts: [{
        group_name: 'api',
        script_id: 'scr-1',
        script_name: 'Checkout Script',
        protocol: 'http',
        vusers: 10,
      }],
      load_generators: { generator_shards: [] },
      runtime_changes: [],
    }

    await act(async () => {
      root.render(
        <TestExecutionManifestCard
          compact
          manifest={manifest}
          error=""
          loading={false}
          onReload={vi.fn().mockResolvedValue(undefined)}
          onEditScript={onEditScript}
          onOpenScenario={onOpenScenario}
        />,
      )
    })

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLElement>('a, button')).find(el => el.textContent === 'scen-1')?.click()
      Array.from(container.querySelectorAll<HTMLElement>('a, button')).find(el => el.textContent === 'Checkout Script')?.click()
    })
    expect(onOpenScenario).toHaveBeenCalledWith('scen-1', 'proj-1')
    expect(onEditScript).toHaveBeenCalledWith('scr-1', 'proj-1')
  })

  it('distinguishes queued vs running empty-state messaging in CommandCenterLiveTables', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () =>
      new Response(JSON.stringify({ tables: [], project_tables: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )

    await act(async () => {
      root.render(<CommandCenterLiveTables testId="run-q" runStatus="QUEUED" onOpen={vi.fn()} />)
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(container.textContent).toContain('No live tables yet; they appear when the run starts.')

    await act(async () => {
      root.render(<CommandCenterLiveTables testId="run-r" runStatus="RUNNING" onOpen={vi.fn()} />)
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(container.textContent).toContain('No live tables yet; none have been opened by running groups so far.')
  })

  it('expands bare command-center returnTo to include run id and formats return labels including report routes', async () => {
    expect(sanitizeReturnToOrigin('#/report/run-42?projectId=proj-7')).toBe('#/report/run-42?projectId=proj-7')
    expect(returnToOriginLabel('#/command-center/run-42?projectId=proj-7')).toBe('Return to Command Center')
    expect(returnToOriginLabel('#/test/run-42?tab=overview')).toBe('Return to Run details')
    expect(returnToOriginLabel('#/report/run-42?section=diagnostics')).toBe('Return to Run report')

    vi.spyOn(globalThis, 'fetch').mockImplementation(async () =>
      new Response(JSON.stringify({ tables: [], project_tables: [{ attachment_id: 'att-1', table_id: 'tbl-1', alias: 'orders', state: 'active' }] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )

    await act(async () => {
      root.render(<CommandCenterLiveTables testId="run-42" projectId="proj-7" returnTo="#/command-center?projectId=proj-7" />)
      await Promise.resolve()
      await Promise.resolve()
    })

    const link = container.querySelector<HTMLAnchorElement>('a')
    expect(decodeURIComponent(link?.getAttribute('href') || '')).toContain('returnTo=#/command-center/run-42?projectId=proj-7')
  })
})
