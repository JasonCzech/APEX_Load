// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { resetSharedTestListStoreForTests } from '../hooks/useSharedTestList'

import ResultsPage from './ResultsPage'
import ResultsDetailsPanel from './ResultsDetailsPanel'
import { COMPARISON_CHART_METRICS, buildComparisonSummarySeries, comparisonChartMetricValue, comparisonChartYAxisLabel, comparisonRunColor, comparisonTableSlaMissPct, getComparisonChartMetricConfig } from './resultsComparisonChartModel'
import { getResultsHelpTopic } from './resultsHelpCatalog'
import { downloadBlob } from '../utils/fileUtils'
import type { WailsDesktopBridge } from '../desktop/desktopBridge'

const apiMock = {
  listTests: vi.fn(),
  getReleaseSLAGovernance: vi.fn(),
  listExternalResultImports: vi.fn(),
  getTestArchiveReport: vi.fn(),
  getTestArchiveAnalysis: vi.fn(),
  getTestArchiveSummaries: vi.fn(),
  deleteTest: vi.fn(),
  pinComparisonBaseline: vi.fn(),
  unpinComparisonBaseline: vi.fn(),
  downloadTestArchive: vi.fn(),
  downloadTestArchiveComparison: vi.fn(),
  downloadTestArchiveMultiComparison: vi.fn(),
}

const libraryApiMock = {
  listRemotes: vi.fn(),
  localCatalog: vi.fn(),
  remoteCatalog: vi.fn(),
  pullRemoteItem: vi.fn(),
  pushLocalItem: vi.fn(),
  compareItems: vi.fn(),
}

const datasetApiMock = {
  downloadTestDataset: vi.fn(),
  importTestDataset: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('../hooks/api/useLibraryApi', () => ({
  useLibraryApi: () => libraryApiMock,
}))

vi.mock('../hooks/api/useDatasetApi', () => ({
  useDatasetApi: () => datasetApiMock,
}))

vi.mock('../utils/fileUtils', () => ({
  downloadBlob: vi.fn(),
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
;(globalThis as typeof globalThis & { ResizeObserver?: typeof ResizeObserver }).ResizeObserver = class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as typeof ResizeObserver

type BridgeWindow = typeof window & { go?: { main?: { App?: WailsDesktopBridge } } }

describe('ResultsPage', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    apiMock.listTests.mockResolvedValue({
      tests: [
        {
          id: 'run-a',
          ref_key: 'LOC-RUN-20260512-001',
          name: 'iPhone Checkout',
          status: 'COMPLETE',
          total_vusers: 10,
          duration: '10m',
          created_at: '2026-05-12T18:00:00Z',
          ended_at: '2026-05-12T18:05:00Z',
          groups: [{ name: 'buyers', script_id: 'script-1', script_name: 'Checkout', protocol: 'browser', vusers: 10 }],
          archive: { ref_key: 'LOC-RUN-20260512-001', transaction_count: 1000 },
        },
        {
          id: 'run-b',
          ref_key: 'LOC-RUN-20260512-002',
          name: 'iPad Checkout',
          status: 'COMPLETE',
          total_vusers: 12,
          duration: '5m',
          created_at: '2026-05-12T19:00:00Z',
          ended_at: '2026-05-12T19:05:00Z',
          groups: [{ name: 'buyers', script_id: 'script-2', script_name: 'Checkout', protocol: 'browser', vusers: 12 }],
          archive: { ref_key: 'LOC-RUN-20260512-002', transaction_count: 1100 },
        },
      ],
      count: 2,
      total: 2,
      limit: 1000,
      offset: 0,
    })
    apiMock.getReleaseSLAGovernance.mockResolvedValue({
      generated_at: '2026-05-12T20:00:00Z',
      release_id: 'rel-1',
      release_name: 'Sprint 24',
      application_id: 'app-1',
      project_id: 'project-1',
      owner: { type: 'project_admin', display_name: 'Project administrators' },
      status: 'failed',
      summary: {
        total_runs: 2,
        archived_runs: 2,
        passed_runs: 1,
        failed_runs: 1,
        waived_breaches: 1,
        unwaived_breaches: 0,
      },
      breach_history: [
        { test_id: 'run-b', test_name: 'iPad Checkout', status: 'COMPLETE', sla_breached: true, sla_details: ['P95 breached'], completed_at: '2026-05-12T19:05:00Z' },
      ],
      waivers: [
        {
          id: 'waiver-1',
          release_id: 'rel-1',
          scope: 'release',
          reason: 'Known CDN maintenance window',
          approved_by: 'perf-admin',
          status: 'active',
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
        },
      ],
      audit_trail: [
        {
          id: 'audit-1',
          action: 'release.sla_waiver.create',
          actor_type: 'user',
          status: 'success',
          resource_type: 'release',
          resource_id: 'rel-1',
          actor_subject: 'perf-admin',
          created_at: '2026-05-12T20:00:00Z',
          details: { reason: 'Known CDN maintenance window' },
        },
      ],
      next_actions: ['Review breach history before promotion.'],
    })
    apiMock.listExternalResultImports.mockResolvedValue({
      imports: [
        {
          id: 'import-1',
          provider: 'k6',
          name: 'checkout-smoke.json',
          release_id: 'rel-1',
          created_at: '2026-05-12T20:10:00Z',
          summary: { transactions: 1200, error_pct: 0.25 },
        },
      ],
      count: 1,
      limit: 50,
      offset: 0,
    })
    apiMock.getTestArchiveReport.mockImplementation(async (id: string) => ({
      manifest: {
        test_id: id,
        provenance: {
          runtime_settings: {
            browser: id === 'run-a'
              ? { device_profile: 'iphone_se', orientation: 'portrait', touch_mode: true, headless: false }
              : { device_profile: 'ipad_air', orientation: 'landscape', touch_mode: true, headless: true },
          },
        },
      },
      overview: {
        transactions: id === 'run-a' ? 1000 : 1100,
        errors: 0,
        error_pct: 0,
        avg_response_ms: id === 'run-a' ? 95 : 102,
        min_response_ms: 80,
        max_response_ms: 140,
        resource_samples: 0,
        interval_summaries: 0,
        peak_tps: id === 'run-a' ? 30 : 28,
        peak_active_vusers: id === 'run-a' ? 10 : 12,
        browser: {
          samples: 2,
          avg_lcp_ms: id === 'run-a' ? 240 : 280,
          avg_inp_ms: id === 'run-a' ? 56 : 64,
        },
      },
      by_action: {},
      browser_by_engine: id === 'run-a'
        ? {
            webkit: {
              samples: 5,
              browser_engine: 'webkit',
              avg_lcp_ms: 255,
              avg_cls_score: 0.03,
              avg_inp_ms: 69,
            },
            chromium: {
              samples: 1,
              browser_engine: 'chromium',
              avg_lcp_ms: 190,
              avg_cls_score: 0.015,
              avg_inp_ms: 41,
            },
          }
        : {
            webkit: {
              samples: 2,
              browser_engine: 'webkit',
              avg_lcp_ms: 280,
              avg_cls_score: 0.018,
              avg_inp_ms: 64,
            },
          },
      browser_by_platform: {
        [id === 'run-a' ? 'ios' : 'ipados']: {
          samples: id === 'run-a' ? 4 : 2,
          device_platform: id === 'run-a' ? 'ios' : 'ipados',
          browser_engine: 'webkit',
          avg_lcp_ms: id === 'run-a' ? 250 : 280,
          avg_cls_score: id === 'run-a' ? 0.029 : 0.018,
          avg_inp_ms: id === 'run-a' ? 68 : 64,
        },
      },
      browser_by_device: {
        [id === 'run-a' ? 'iPhone 14 Pro' : 'iPad Air']: {
          samples: 2,
          device_profile: id === 'run-a' ? 'iPhone 14 Pro' : 'iPad Air',
          device_platform: id === 'run-a' ? 'ios' : 'ipados',
          device_tier: id === 'run-a' ? 'mobile' : 'tablet',
          browser_engine: 'webkit',
          avg_lcp_ms: id === 'run-a' ? 240 : 280,
          avg_cls_score: id === 'run-a' ? 0.023 : 0.018,
          avg_inp_ms: id === 'run-a' ? 56 : 64,
        },
        ...(id === 'run-a'
          ? {
              'iPhone SE': {
                samples: 1,
                device_profile: 'iPhone SE',
                device_platform: 'ios',
                device_tier: 'low',
                browser_engine: 'webkit',
                avg_lcp_ms: 260,
                avg_cls_score: 0.031,
                avg_inp_ms: 72,
              },
            }
          : {}),
      },
      resource_peaks: {
        cpu_process_pct: 10,
        mem_process_mb: 100,
        net_sent_kbps: 0,
        net_recv_kbps: 0,
        disk_read_kbps: 0,
        disk_write_kbps: 0,
      },
    }))
    apiMock.getTestArchiveSummaries.mockResolvedValue({ summaries: [] })
    apiMock.deleteTest.mockResolvedValue(undefined)
    apiMock.downloadTestArchive.mockResolvedValue(new Blob())
    datasetApiMock.downloadTestDataset.mockResolvedValue(new Blob(['PK'], { type: 'application/zip' }))
    datasetApiMock.importTestDataset.mockResolvedValue({
      test: {
        id: 'imported-1',
        name: 'Imported Run',
        status: 'COMPLETE',
        groups: [],
        total_vusers: 10,
        duration: '1m',
        created_at: '2026-05-14T10:00:00Z',
        project_id: 'project-1',
      },
    })
    apiMock.downloadTestArchiveComparison.mockResolvedValue(new Blob(['backend comparison csv'], { type: 'text/csv' }))
    apiMock.downloadTestArchiveMultiComparison.mockResolvedValue(new Blob(['backend multi comparison csv'], { type: 'text/csv' }))
    libraryApiMock.listRemotes.mockResolvedValue({
      remotes: [{
        id: 'remote-1',
        name: 'Team AKS',
        base_url: 'https://apexload.example.test',
        default_project_id: 'project-1',
        project_mappings: { 'project-1': 'project-1' },
        application_mappings: { 'app-1': 'remote-storefront-app' },
        release_mappings: { 'rel-1': 'remote-rel-1', 'rel-2': 'remote-rel-2' },
        auth_method: 'service_account',
        credential_configured: true,
        status: 'healthy',
      }],
      count: 1,
    })
    libraryApiMock.localCatalog.mockResolvedValue({
      items: [
        {
          kind: 'result',
          id: 'run-a',
          name: 'iPhone Checkout',
          project_id: 'project-1',
          release_id: 'rel-1',
          release_name: 'Sprint 24',
          status: 'COMPLETE',
          content_hash: 'runahash123456',
          execution_run_date: '2026-05-12T18:00:00Z',
          updated_at: '2026-05-12T18:05:00Z',
          has_archive: true,
        },
        {
          kind: 'result',
          id: 'run-b',
          name: 'iPad Checkout',
          project_id: 'project-1',
          release_id: 'rel-1',
          release_name: 'Sprint 24',
          status: 'COMPLETE',
          content_hash: 'runbhash123456',
          execution_run_date: '2026-05-12T19:00:00Z',
          updated_at: '2026-05-12T19:05:00Z',
          has_archive: true,
        },
      ],
      count: 2,
    })
    libraryApiMock.remoteCatalog.mockResolvedValue({
      remote: { id: 'remote-1', name: 'Team AKS', base_url: 'https://apexload.example.test' },
      catalog: { items: [], count: 0 },
    })
    libraryApiMock.pullRemoteItem.mockResolvedValue({ import: { items: [{ kind: 'result', local_item_id: 'pulled-run', action: 'created' }] } })
    libraryApiMock.pushLocalItem.mockResolvedValue({ import: { items: [{ kind: 'result', local_item_id: 'run-a', action: 'updated' }] } })
    libraryApiMock.compareItems.mockResolvedValue({ kind: 'result', status: 'synced', local_hash: 'localhash123456', remote_hash: 'remotehash123456' })

    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    window.localStorage.clear()
    delete (window as BridgeWindow).go
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.clearAllMocks()
    resetSharedTestListStoreForTests()
  })

  it('uses one line color per compared run across TPS and P95 series', () => {
    const runs = [
      { id: '90328d19', label: 'ACME (90328d19)' },
      { id: '44641072', label: 'ACME (44641072)' },
      { id: 'f4389ac7', label: 'ACME (f4389ac7)' },
    ]
    const tpsSeries = buildComparisonSummarySeries(runs, 'tps')
    const p95Series = buildComparisonSummarySeries(runs, 'p95')

    expect(tpsSeries).toEqual([
      { dataKey: 'run_0_90328d19_tps', name: 'ACME (90328d19) TPS', stroke: 'var(--chart-1)', yAxisId: 'value' },
      { dataKey: 'run_1_44641072_tps', name: 'ACME (44641072) TPS', stroke: 'var(--chart-2)', yAxisId: 'value' },
      { dataKey: 'run_2_f4389ac7_tps', name: 'ACME (f4389ac7) TPS', stroke: 'var(--chart-3)', yAxisId: 'value' },
    ])
    expect(p95Series).toEqual([
      { dataKey: 'run_0_90328d19_p95', name: 'ACME (90328d19) P95', stroke: 'var(--chart-1)', yAxisId: 'value' },
      { dataKey: 'run_1_44641072_p95', name: 'ACME (44641072) P95', stroke: 'var(--chart-2)', yAxisId: 'value' },
      { dataKey: 'run_2_f4389ac7_p95', name: 'ACME (f4389ac7) P95', stroke: 'var(--chart-3)', yAxisId: 'value' },
    ])
  })

  it('labels comparison chart axes with the selected metric units', () => {
    expect(comparisonChartYAxisLabel({
      id: 'p95',
      label: 'P95',
      description: '95th percentile response time',
      valueFormat: 'ms',
    })).toBe('P95 (ms)')
    expect(comparisonChartYAxisLabel({
      id: 'errors',
      label: 'Errors',
      description: 'error percentage',
      valueFormat: 'percent',
    })).toBe('Error rate (%)')
  })

  it('shows a load failure with Retry instead of the empty library', async () => {
    apiMock.listTests.mockRejectedValue(new Error('Simulated failure'))
    apiMock.getReleaseSLAGovernance.mockResolvedValue(null)
    apiMock.listExternalResultImports.mockResolvedValue({ imports: [], count: 0, limit: 0, offset: 0 })
    await act(async () => {
      root.render(
        <ResultsPage
          onNavigate={vi.fn()}
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve() })
    const alert = container.querySelector('.results-load-error')
    expect(alert?.getAttribute('role')).toBe('alert')
    expect(alert?.textContent).toContain('Results could not be loaded.')
    expect(container.textContent).not.toContain('No result sources yet.')
    expect(container.textContent).not.toContain('0 matching runs')
    apiMock.listTests.mockResolvedValue({ tests: [] })
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Retry')!.click())
    for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve() })
    expect(container.textContent).toContain('No result sources yet.')
  })

  it('keeps a local load failure visible with Retry when remote results are still listed', async () => {
    apiMock.listTests.mockRejectedValue(new Error('Simulated failure'))
    apiMock.getReleaseSLAGovernance.mockResolvedValue(null)
    apiMock.listExternalResultImports.mockResolvedValue({ imports: [{ id: 'import-1', provider: 'k6', name: 'checkout-smoke.json', release_id: 'rel-1', created_at: '2026-05-12T20:10:00Z', summary: { transactions: 1200, error_pct: 0.25 } }], count: 1, limit: 50, offset: 0 })
    await act(async () => {
      root.render(
        <ResultsPage
          onNavigate={vi.fn()}
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve() })
    expect(container.querySelector('.results-load-error')).toBeNull()
    expect(container.textContent).toContain('showing remote results only')
    const banner = container.querySelector('.settings-error-inline[role="alert"]')
    expect(banner?.textContent).toContain('Local results could not be loaded')
    expect(Array.from(banner?.querySelectorAll('button') || []).some(button => button.textContent === 'Retry')).toBe(true)
  })

  it('shows a loading state before rendering an empty release result list', async () => {
    const navigate = vi.fn()
    let resolveTests: (value: { tests: never[] }) => void = () => {}
    apiMock.listTests.mockReturnValueOnce(new Promise(resolve => {
      resolveTests = resolve
    }))
    apiMock.getReleaseSLAGovernance.mockResolvedValueOnce(null)
    apiMock.listExternalResultImports.mockResolvedValueOnce({ imports: [], count: 0, limit: 0, offset: 0 })

    await act(async () => {
      root.render(
        <ResultsPage
          onNavigate={navigate}
          testStatuses={{}}
          onSelectTest={vi.fn()}
		  activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
		  activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })

    expect(container.textContent).toContain('Loading result sources…')
    expect(container.querySelector('.results-load-status')).toBeNull()
    expect(container.textContent).not.toContain('No result sources yet.')

    await act(async () => {
      resolveTests({ tests: [] })
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(container.textContent).not.toContain('Loading result sources…')
    expect(container.textContent).toContain('No result sources yet.')
    const createTestLink = buttonByText(container, 'Create a test') as HTMLAnchorElement | undefined
    expect(createTestLink?.tagName).toBe('A')
    expect(createTestLink?.getAttribute('href')).toContain('#/new-test')
    await act(async () => createTestLink!.click())
    expect(navigate).toHaveBeenCalledWith('new-test')
  })

  it('disambiguates comparison labels when selected runs have the same scenario name', async () => {
    apiMock.listTests.mockResolvedValueOnce({
      tests: [
        {
          id: 'run-a',
          ref_key: 'LOC-RUN-20260512-001',
          name: 'Checkout',
          status: 'COMPLETE',
          total_vusers: 10,
          duration: '5m',
          created_at: '2026-05-12T18:00:00Z',
          ended_at: '2026-05-12T18:05:00Z',
          archive: { ref_key: 'LOC-RUN-20260512-001', transaction_count: 1000 },
        },
        {
          id: 'run-b',
          ref_key: 'LOC-RUN-20260512-002',
          name: 'Checkout',
          status: 'COMPLETE',
          total_vusers: 12,
          duration: '5m',
          created_at: '2026-05-12T19:00:00Z',
          ended_at: '2026-05-12T19:05:00Z',
          archive: { ref_key: 'LOC-RUN-20260512-002', transaction_count: 1100 },
        },
      ],
    })
    apiMock.getTestArchiveReport.mockImplementation(async (id: string) => ({
      manifest: { test_id: id, provenance: { runtime_settings: {} } },
      overview: {
        transactions: id === 'run-a' ? 1000 : 1100,
        errors: 0,
        error_pct: 0,
        avg_response_ms: id === 'run-a' ? 95 : 102,
        min_response_ms: 80,
        max_response_ms: 140,
        resource_samples: 0,
        interval_summaries: 2,
        peak_tps: id === 'run-a' ? 30 : 28,
        peak_active_vusers: id === 'run-a' ? 10 : 12,
      },
      by_action: {
        Search: {
          transactions: 20,
          errors: 0,
          error_pct: 0,
          avg_response_ms: id === 'run-a' ? 90 : 120,
          min_response_ms: 60,
          max_response_ms: 180,
          peak_tps: id === 'run-a' ? 4 : 6,
          p95_ms: id === 'run-a' ? 110 : 145,
        },
      },
      resource_peaks: {
        cpu_process_pct: 10,
        mem_process_mb: 100,
        net_sent_kbps: 0,
        net_recv_kbps: 0,
        disk_read_kbps: 0,
        disk_write_kbps: 0,
      },
    }))
    apiMock.getTestArchiveSummaries.mockImplementation(async (id: string) => ({
      summaries: [
        { timestamp: '2026-05-12T18:01:00Z', tps: id === 'run-a' ? 10 : 12, p95_ms: id === 'run-a' ? 110 : 140 },
        { timestamp: '2026-05-12T18:02:00Z', tps: id === 'run-a' ? 11 : 13, p95_ms: id === 'run-a' ? 105 : 145 },
      ],
    }))

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
		  activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
		  activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
      await Promise.resolve()
    })

    const rowCheckboxes = Array.from(container.querySelectorAll('tbody input[type="checkbox"]')) as HTMLInputElement[]
    expect(rowCheckboxes).toHaveLength(2)

    await act(async () => {
      rowCheckboxes[0].dispatchEvent(new MouseEvent('click', { bubbles: true }))
      rowCheckboxes[0].dispatchEvent(new Event('change', { bubbles: true }))
      rowCheckboxes[1].dispatchEvent(new MouseEvent('click', { bubbles: true }))
      rowCheckboxes[1].dispatchEvent(new Event('change', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(apiMock.getTestArchiveReport).not.toHaveBeenCalled()
    expect(container.querySelector('.results-compare-card')).toBeNull()
    expect(container.textContent).toContain('Ready to compare 2 archived runs')
    const runComparisonButton = buttonByText(container, 'Run comparison')
    expect(runComparisonButton?.disabled).toBe(false)

    await act(async () => {
      runComparisonButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(container.textContent).toContain('LOC-RUN-20260512-001')
    expect(container.textContent).toContain('LOC-RUN-20260512-002')
    expect(container.textContent).toContain('Checkout (LOC-RUN-20260512-001)')
    expect(container.textContent).toContain('Checkout (LOC-RUN-20260512-002)')
    expect(container.textContent).toContain('Search')
    expect(container.textContent).toContain('Run')
    expect(apiMock.getTestArchiveSummaries).toHaveBeenCalledWith('run-a', { sample_limit: 5000, action: undefined })
    expect(apiMock.getTestArchiveSummaries).toHaveBeenCalledWith('run-b', { sample_limit: 5000, action: undefined })
    expect(container.textContent).toContain('Curves use up to 5,000 representative samples per run.')
    let comparisonTable = container.querySelector('.results-compare-table') as HTMLElement
    expect(comparisonTable.textContent).toContain('Peak TPS (/s)')
    expect(comparisonTable.textContent).toContain('4.0')
    expect(comparisonTable.textContent).toContain('6.0')
    expect(comparisonTable.textContent).toContain('+2.0')
    expect(comparisonTable.textContent).toContain('Baseline')
    expect(comparisonTable.textContent).toContain('Delta vs baseline')
    expect(container.querySelector('.results-compare-baseline-chip')).toBeNull()

    const tpsTab = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'TPS') as HTMLButtonElement | undefined
    const p95Tab = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'P95') as HTMLButtonElement | undefined
    expect(tpsTab?.getAttribute('aria-selected')).toBe('true')
    expect(p95Tab).toBeDefined()

    await act(async () => {
      p95Tab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(p95Tab?.getAttribute('aria-selected')).toBe('true')
    expect(container.textContent).toContain('Showing 95th percentile response time; color identifies the run.')
    comparisonTable = container.querySelector('.results-compare-table') as HTMLElement
    expect(comparisonTable.textContent).toContain('P95')
    expect(comparisonTable.textContent).toContain('110.0 ms')
    expect(comparisonTable.textContent).toContain('145.0 ms')
    expect(comparisonTable.textContent).toContain('+35.0 ms')
    expect(comparisonTable.textContent).not.toContain('Avg ART')
  })

  it('filters pairwise comparison cards, table, graph, and export by common transaction', async () => {
    apiMock.getTestArchiveReport.mockImplementation(async (id: string) => ({
      manifest: { test_id: id, provenance: { runtime_settings: {} } },
      overview: {
        transactions: id === 'run-a' ? 1000 : 1100,
        errors: 0,
        error_pct: 0,
        avg_response_ms: id === 'run-a' ? 95 : 102,
        min_response_ms: 80,
        max_response_ms: 140,
        resource_samples: 0,
        interval_summaries: 2,
        peak_tps: id === 'run-a' ? 30 : 28,
        peak_active_vusers: id === 'run-a' ? 10 : 12,
      },
      by_action: {
        Checkout: {
          transactions: id === 'run-a' ? 50 : 60,
          errors: id === 'run-a' ? 5 : 0,
          error_pct: id === 'run-a' ? 10 : 0,
          avg_response_ms: id === 'run-a' ? 120 : 150,
          p95_ms: id === 'run-a' ? 180 : 220,
          min_response_ms: 80,
          max_response_ms: 250,
        },
        [id === 'run-a' ? 'Search' : 'Browse']: {
          transactions: 10,
          errors: 0,
          error_pct: 0,
          avg_response_ms: 90,
          min_response_ms: 70,
          max_response_ms: 110,
        },
      },
      resource_peaks: {
        cpu_process_pct: 10,
        mem_process_mb: 100,
        net_sent_kbps: 0,
        net_recv_kbps: 0,
        disk_read_kbps: 0,
        disk_write_kbps: 0,
      },
    }))
    apiMock.getTestArchiveSummaries.mockImplementation(async (id: string, params?: { action?: string }) => ({
      summaries: params?.action === 'Checkout'
        ? [
            { timestamp: '2026-05-12T18:01:00Z', tps: id === 'run-a' ? 5 : 7, avg_response_ms: id === 'run-a' ? 120 : 150, p95_ms: id === 'run-a' ? 180 : 220, error_pct: id === 'run-a' ? 10 : 0 },
          ]
        : [
            { timestamp: '2026-05-12T18:01:00Z', tps: id === 'run-a' ? 30 : 28, avg_response_ms: id === 'run-a' ? 95 : 102, p95_ms: id === 'run-a' ? 110 : 140, error_pct: 0 },
          ],
    }))

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    const rowCheckboxes = Array.from(container.querySelectorAll('tbody input[type="checkbox"]')) as HTMLInputElement[]
    await act(async () => {
      rowCheckboxes[0].dispatchEvent(new MouseEvent('click', { bubbles: true }))
      rowCheckboxes[0].dispatchEvent(new Event('change', { bubbles: true }))
      rowCheckboxes[1].dispatchEvent(new MouseEvent('click', { bubbles: true }))
      rowCheckboxes[1].dispatchEvent(new Event('change', { bubbles: true }))
      await Promise.resolve()
    })

    await act(async () => {
      buttonByText(container, 'Run comparison')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })

    const transactionSelect = selectByLabel(container, 'Request / action')
    expect(transactionSelect).toBeTruthy()
    expect(Array.from(transactionSelect!.options).map(option => option.textContent)).toEqual(['All actions', 'Checkout'])
    const comparisonCard = container.querySelector('.results-compare-card') as HTMLElement
    expect(comparisonCard.textContent).toContain('Search')
    expect(comparisonCard.textContent).toContain('Browse')

    await changeSelect(transactionSelect!, 'Checkout')
    await flushPromises()

    expect(apiMock.getTestArchiveSummaries).toHaveBeenCalledWith('run-a', { sample_limit: 5000, action: 'Checkout' })
    expect(apiMock.getTestArchiveSummaries).toHaveBeenCalledWith('run-b', { sample_limit: 5000, action: 'Checkout' })
    expect(container.textContent).toContain('50')
    expect(container.textContent).toContain('60')
    expect(container.textContent).toContain('120.0 ms')
    expect(container.textContent).toContain('150.0 ms')
    expect(container.textContent).toContain('5.0')
    expect(container.textContent).toContain('7.0')
    let comparisonTable = container.querySelector('.results-compare-table') as HTMLElement
    expect(comparisonTable.textContent).toContain('Peak TPS')
    expect(comparisonTable.textContent).toContain('+2.0')
    expect(container.textContent).toContain('Showing transactions per second; color identifies the run.')
    expect(comparisonCard.textContent).not.toContain('Search')
    expect(comparisonCard.textContent).not.toContain('Browse')
    expect(comparisonCard.textContent).not.toContain('CPU peak')
    expect(comparisonCard.textContent).not.toContain('Peak VUsers')

    const p95Tab = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'P95') as HTMLButtonElement | undefined
    await act(async () => {
      p95Tab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    comparisonTable = container.querySelector('.results-compare-table') as HTMLElement
    expect(comparisonTable.textContent).toContain('P95')
    expect(comparisonTable.textContent).toContain('180.0 ms')
    expect(comparisonTable.textContent).toContain('220.0 ms')
    expect(comparisonTable.textContent).toContain('+40.0 ms')

    const exportButton = buttonByText(container, 'Export CSV')
    await act(async () => {
      exportButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.downloadTestArchiveComparison).toHaveBeenCalledWith('run-b', 'run-a', 'device', 'Checkout')
    const [, filename] = vi.mocked(downloadBlob).mock.calls[0]
    expect(filename).toBe('archive-comparison-run-b-run-a-device-Checkout.csv')
  })

  it('allows selecting more than two results without auto-running comparison', async () => {
    apiMock.listTests.mockResolvedValueOnce({
      tests: [
        {
          id: 'run-a',
          ref_key: 'LOC-RUN-20260512-001',
          name: 'Checkout A',
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 10,
          duration: '5m',
          created_at: '2026-05-12T18:00:00Z',
          ended_at: '2026-05-12T18:05:00Z',
          archive: { ref_key: 'LOC-RUN-20260512-001', transaction_count: 1000 },
        },
        {
          id: 'run-b',
          ref_key: 'LOC-RUN-20260512-002',
          name: 'Checkout B',
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 12,
          duration: '5m',
          created_at: '2026-05-12T19:00:00Z',
          ended_at: '2026-05-12T19:05:00Z',
          archive: { ref_key: 'LOC-RUN-20260512-002', transaction_count: 1100 },
        },
        {
          id: 'run-c',
          ref_key: 'LOC-RUN-20260512-003',
          name: 'Checkout C',
          status: 'COMPLETE',
          release_id: 'rel-1',
          total_vusers: 14,
          duration: '5m',
          created_at: '2026-05-12T20:00:00Z',
          ended_at: '2026-05-12T20:05:00Z',
          archive: { ref_key: 'LOC-RUN-20260512-003', transaction_count: 1200 },
        },
      ],
    })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
      await Promise.resolve()
    })

    expect(container.querySelector<HTMLInputElement>('input[aria-label="Select all matching local results"]')).not.toBeNull()
    const rowCheckboxes = Array.from(container.querySelectorAll('tbody input[type="checkbox"]')) as HTMLInputElement[]
    expect(rowCheckboxes).toHaveLength(3)

    await act(async () => {
      rowCheckboxes.forEach(checkbox => {
        checkbox.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        checkbox.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await Promise.resolve()
    })

    expect(container.textContent).toContain('3 selected')
    expect(container.textContent).toContain('Ready to compare 3 archived runs')
    const runComparisonButton = buttonByText(container, 'Run comparison')
    expect(runComparisonButton?.disabled).toBe(false)
    expect(apiMock.getTestArchiveReport).not.toHaveBeenCalled()
    expect(apiMock.getTestArchiveSummaries).not.toHaveBeenCalled()
    expect(container.querySelector('.results-compare-card')).toBeNull()

    await act(async () => {
      runComparisonButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(apiMock.getTestArchiveReport).toHaveBeenCalledTimes(3)
    expect(apiMock.getTestArchiveSummaries).toHaveBeenCalledTimes(3)
    expect(container.textContent).toContain('Compare 2-10 archived runs')
    expect(container.textContent).toContain('Baseline')
    expect(container.textContent).toContain('Run 2')
    expect(container.textContent).toContain('Run 3')
    expect(container.textContent).toContain('Checkout A')
    expect(container.textContent).toContain('Checkout B')
    expect(container.textContent).toContain('Checkout C')

    const exportButton = buttonByText(container, 'Export CSV')
    expect(exportButton).toBeDefined()

    await act(async () => {
      exportButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.downloadTestArchiveMultiComparison).toHaveBeenCalledWith('run-a', ['run-b', 'run-c'], 'device')
    expect(downloadBlob).toHaveBeenCalledTimes(1)
    const [blob, filename] = vi.mocked(downloadBlob).mock.calls[0]
    expect(filename).toBe('archive-comparison-run-a-3-runs-device.csv')
    expect(await blob.text()).toBe('backend multi comparison csv')
  })

  it('passes the transaction filter to multi-run comparison export', async () => {
    apiMock.listTests.mockResolvedValueOnce({
      tests: [
        {
          id: 'run-a',
          ref_key: 'LOC-RUN-20260512-001',
          name: 'Checkout A',
          status: 'COMPLETE',
          total_vusers: 10,
          duration: '5m',
          created_at: '2026-05-12T18:00:00Z',
          ended_at: '2026-05-12T18:05:00Z',
          archive: { ref_key: 'LOC-RUN-20260512-001', transaction_count: 1000 },
        },
        {
          id: 'run-b',
          ref_key: 'LOC-RUN-20260512-002',
          name: 'Checkout B',
          status: 'COMPLETE',
          total_vusers: 12,
          duration: '5m',
          created_at: '2026-05-12T19:00:00Z',
          ended_at: '2026-05-12T19:05:00Z',
          archive: { ref_key: 'LOC-RUN-20260512-002', transaction_count: 1100 },
        },
        {
          id: 'run-c',
          ref_key: 'LOC-RUN-20260512-003',
          name: 'Checkout C',
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 14,
          duration: '5m',
          created_at: '2026-05-12T20:00:00Z',
          ended_at: '2026-05-12T20:05:00Z',
          archive: { ref_key: 'LOC-RUN-20260512-003', transaction_count: 1200 },
        },
      ],
    })
    apiMock.getTestArchiveReport.mockImplementation(async (id: string) => ({
      manifest: { test_id: id, provenance: { runtime_settings: {} } },
      overview: {
        transactions: 1000,
        errors: 0,
        error_pct: 0,
        avg_response_ms: 100,
        min_response_ms: 80,
        max_response_ms: 140,
        resource_samples: 0,
        interval_summaries: 1,
        peak_tps: 30,
        peak_active_vusers: 10,
      },
      by_action: {
        Checkout: {
          transactions: id === 'run-a' ? 50 : id === 'run-b' ? 60 : 70,
          errors: 0,
          error_pct: 0,
          avg_response_ms: id === 'run-a' ? 100 : id === 'run-b' ? 120 : 140,
          min_response_ms: 80,
          max_response_ms: 180,
        },
      },
      resource_peaks: {
        cpu_process_pct: 10,
        mem_process_mb: 100,
        net_sent_kbps: 0,
        net_recv_kbps: 0,
        disk_read_kbps: 0,
        disk_write_kbps: 0,
      },
    }))
    apiMock.getTestArchiveSummaries.mockResolvedValue({ summaries: [{ timestamp: '2026-05-12T18:01:00Z', tps: 5, avg_response_ms: 100, p95_ms: 120, error_pct: 0 }] })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
      await Promise.resolve()
    })
    await flushPromises()

    const rowCheckboxes = Array.from(container.querySelectorAll('tbody input[type="checkbox"]')) as HTMLInputElement[]
    expect(rowCheckboxes).toHaveLength(3)
    await act(async () => {
      rowCheckboxes.forEach(checkbox => {
        checkbox.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        checkbox.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await Promise.resolve()
    })

    await act(async () => {
      buttonByText(container, 'Run comparison')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })
    await flushPromises()

    expect(container.textContent).toContain('Run 3')
    expect(Array.from(selectByLabel(container, 'Request / action')!.options).map(option => option.textContent)).toEqual(['All actions', 'Checkout'])

    await changeSelect(selectByLabel(container, 'Request / action')!, 'Checkout')
    await flushPromises()
    expect(apiMock.getTestArchiveSummaries).toHaveBeenCalledWith('run-c', expect.objectContaining({ action: 'Checkout' }))

    const exportButton = buttonByText(container, 'Export CSV')
    await act(async () => {
      exportButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.downloadTestArchiveMultiComparison).toHaveBeenCalledWith('run-a', ['run-b', 'run-c'], 'device', 'Checkout')
    const [, filename] = vi.mocked(downloadBlob).mock.calls[0]
    expect(filename).toBe('archive-comparison-run-a-3-runs-device-Checkout.csv')
  })

  it('disables comparison when more than ten archived runs are selected', async () => {
    apiMock.listTests.mockResolvedValueOnce({
      tests: Array.from({ length: 11 }, (_, index) => ({
        id: `run-${index + 1}`,
        ref_key: `LOC-RUN-20260512-${String(index + 1).padStart(3, '0')}`,
        name: `Checkout ${index + 1}`,
        status: 'COMPLETE',
        application_id: 'app-1',
        release_id: 'rel-1',
        total_vusers: 10 + index,
        duration: '5m',
        created_at: `2026-05-12T${String(8 + index).padStart(2, '0')}:00:00Z`,
        ended_at: `2026-05-12T${String(8 + index).padStart(2, '0')}:05:00Z`,
        archive: { ref_key: `LOC-RUN-20260512-${String(index + 1).padStart(3, '0')}`, transaction_count: 1000 + index },
      })),
    })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
      await Promise.resolve()
    })

    expect(container.querySelector<HTMLInputElement>('input[aria-label="Select all matching local results"]')).not.toBeNull()
    const rowCheckboxes = Array.from(container.querySelectorAll('tbody input[type="checkbox"]')) as HTMLInputElement[]
    expect(rowCheckboxes).toHaveLength(11)

    await act(async () => {
      rowCheckboxes.forEach(checkbox => {
        checkbox.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        checkbox.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await Promise.resolve()
    })

    expect(container.textContent).toContain('11 selected')
    expect(container.textContent).toContain('11 archived runs selected; choose 10 or fewer to compare')
    expect(buttonByText(container, 'Run comparison')?.disabled).toBe(true)
    expect(apiMock.getTestArchiveReport).not.toHaveBeenCalled()
  })

  it('shows archived browser metrics in the two-run comparison cards', async () => {
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })

    await act(async () => {
      await Promise.resolve()
    })

    expect(container.querySelector('a[href="/api/v1/tests/run-a/report"]')).toBeNull()
    expect(container.textContent).not.toContain('Download Report')

    const rowCheckboxes = Array.from(container.querySelectorAll('tbody input[type="checkbox"]')) as HTMLInputElement[]
    expect(rowCheckboxes).toHaveLength(2)

    await act(async () => {
      rowCheckboxes[0].dispatchEvent(new MouseEvent('click', { bubbles: true }))
      rowCheckboxes[0].dispatchEvent(new Event('change', { bubbles: true }))
      rowCheckboxes[1].dispatchEvent(new MouseEvent('click', { bubbles: true }))
      rowCheckboxes[1].dispatchEvent(new Event('change', { bubbles: true }))
      await Promise.resolve()
    })

    await act(async () => {
      expect(apiMock.getTestArchiveReport).not.toHaveBeenCalled()
      expect(container.querySelector('.results-compare-card')).toBeNull()
      buttonByText(container, 'Run comparison')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })

    const platformToggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Platform') as HTMLButtonElement | undefined
    const engineToggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Engine') as HTMLButtonElement | undefined
    const overallToggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Overall') as HTMLButtonElement | undefined
    const deviceToggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Device') as HTMLButtonElement | undefined
    const exportButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Export CSV') as HTMLButtonElement | undefined

    expect(platformToggle).toBeDefined()
    expect(engineToggle).toBeDefined()
    expect(overallToggle).toBeDefined()
    expect(deviceToggle).toBeDefined()
    expect(exportButton).toBeDefined()

    expect(container.textContent).toContain('Run comparison')
    expect(container.textContent).toContain('Browser Device Comparison (LCP / INP)')
    expect(container.textContent).toContain('Avg LCP')
    expect(container.textContent).toContain('Browser runtime')
    expect(container.textContent).toContain('iphone_se · Portrait · Touch enabled · Headed')
    expect(container.textContent).toContain('ipad_air · Landscape · Touch enabled · Headless')
    expect(container.textContent).toContain('240.0 ms')
    expect(container.textContent).toContain('280.0 ms')
    expect(container.textContent).toContain('Avg INP')
    expect(container.textContent).toContain('56.0 ms')
    expect(container.textContent).toContain('64.0 ms')
    expect(container.textContent).not.toContain('Platform rollup')
    expect(container.textContent).toContain('Devices')
    expect(container.textContent).toContain('iPhone 14 Pro')
    expect(container.textContent).toContain('iPhone SE')
    expect(container.textContent).toContain('iOS · WebKit · mobile tier')
    expect(container.textContent).toContain('iPad Air')
    expect(container.textContent).toContain('iPadOS · WebKit · tablet tier')

    expect(deviceToggle).toBeTruthy()
    expect(overallToggle).toBeTruthy()
    expect(engineToggle).toBeTruthy()
    expect(platformToggle).toBeTruthy()
    if (!platformToggle || !engineToggle || !overallToggle || !deviceToggle) {
      return
    }

    await act(async () => {
      platformToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Browser Platform Comparison (LCP / INP)')
    expect(container.textContent).toContain('Platform rollup')
    expect(container.textContent).toContain('iOS')
    expect(container.textContent).toContain('WebKit · 4 samples')
    expect(container.textContent).toContain('250.0 ms')
    expect(container.textContent).not.toContain('iPhone 14 Pro')

    await act(async () => {
      engineToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Browser Engine Comparison (LCP / INP)')
    expect(container.textContent).toContain('Engine rollup')
    expect(container.textContent).toContain('Chromium')
    expect(container.textContent).toContain('190.0 ms')
    expect(container.textContent).toContain('WebKit')
    expect(container.textContent).toContain('255.0 ms')
    expect(container.textContent).toContain('Series: solid LCP and dashed INP for each selected run.')
    expect(container.textContent).not.toContain('iPhone 14 Pro')

    expect(exportButton).toBeTruthy()
    if (!exportButton) {
      return
    }

    await act(async () => {
      exportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.downloadTestArchiveComparison).toHaveBeenCalledWith('run-b', 'run-a', 'engine')
    expect(downloadBlob).toHaveBeenCalledTimes(1)
    const [blob, filename] = vi.mocked(downloadBlob).mock.calls[0]
    expect(filename).toBe('archive-comparison-run-b-run-a-engine.csv')
    const csv = await blob.text()
    expect(csv).toBe('backend comparison csv')

    await act(async () => {
      overallToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Browser Overview Comparison (LCP / INP)')
    expect(container.textContent).not.toContain('Platform rollup')
    expect(container.textContent).not.toContain('Devices')
    expect(container.textContent).not.toContain('iPhone 14 Pro')

    await act(async () => {
      deviceToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Browser Device Comparison (LCP / INP)')
    expect(container.textContent).toContain('Devices')
    expect(container.textContent).toContain('iPhone 14 Pro')
  })

  it('renders comparison cards from the same admitted mixed and malformed cohorts as browser charts', async () => {
    const originalReport = apiMock.getTestArchiveReport.getMockImplementation()!
    apiMock.getTestArchiveReport.mockImplementation(async (id: string) => {
      const report = await originalReport(id)
      return {
        ...report,
        overview: { ...report.overview, browser: { samples: 0, avg_lcp_ms: 4000, avg_inp_ms: -1 } },
        browser_by_engine: id === 'run-a' ? {} : { broken: null, nested: { samples: 1, browser_engine: {}, avg_lcp_ms: -2, avg_inp_ms: 0 } },
        browser_by_platform: id === 'run-a' ? {} : { broken: 5, nested: { samples: 1, device_platform: {}, browser_engine: [], avg_lcp_ms: null, avg_inp_ms: 0 } },
        browser_by_device: id === 'run-a' ? {
          captured: { samples: 10, browser_engine: 'chromium', device_platform: 'ios', avg_lcp_ms: 4000, avg_inp_ms: 0, avg_cls_score: 0 },
          unavailable: { samples: 90, browser_engine: 'chromium', device_platform: 'ios', avg_inp_ms: 0, avg_cls_score: 0 },
          alias: { samples: 1, browser_engine: 'Chromium', device_platform: 'iOS', avg_lcp_ms: 8000, avg_inp_ms: 0, avg_cls_score: 0 },
          broken: null,
          primitive: false,
          nested: { samples: 1, browser_engine: {}, device_platform: {}, device_tier: {}, avg_lcp_ms: 0, avg_inp_ms: 0, avg_cls_score: 0 },
        } : { broken: null, primitive: 5, nested: { samples: 0, browser_engine: {}, device_platform: {}, device_tier: {}, avg_lcp_ms: 4000, avg_inp_ms: -1 } },
      }
    })
    await act(async () => {
      root.render(<ResultsPage testStatuses={{}} onSelectTest={vi.fn()}
        activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
        activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }} />)
      await Promise.resolve()
    })
    const checkboxes = Array.from(container.querySelectorAll<HTMLInputElement>('tbody input[type="checkbox"]'))
    expect(checkboxes).toHaveLength(2)
    await act(async () => {
      checkboxes.forEach(checkbox => checkbox.click())
      await Promise.resolve()
    })
    await act(async () => {
      buttonByText(container, 'Run comparison')!.click()
      await Promise.resolve()
      await Promise.resolve()
    })
    const panels = container.querySelectorAll('.results-compare-panel')
    expect(panels).toHaveLength(2)
    const cards = (panel: Element) => Array.from(panel.querySelectorAll<HTMLElement>('.browser-device-card'))
    const cohort = (panel: Element, key: string) => cards(panel).find(card => card.dataset.cohortKey === key)!
    expect(cards(panels[0])).toHaveLength(6)
    expect(cohort(panels[0], '["device","broken"]').textContent).toContain('Malformed summary: expected an object')
    expect(cohort(panels[0], '["device","primitive"]').textContent).toContain('LCP —')
    expect(cohort(panels[0], '["device","nested"]').textContent).toContain('unknown · browser · unknown tier')
    expect(cohort(panels[0], '["device","nested"]').textContent).toContain('LCP 0.0 ms')
    expect(cohort(panels[1], '["device","nested"]').textContent).toContain('LCP —')
    expect(cohort(panels[1], '["device","nested"]').textContent).toContain('INP —')
    // Overall cards apply the same sample population admission as the chart.
    const overallLCP = Array.from(panels[0].querySelectorAll('.results-compare-metric')).find(metric => metric.querySelector('.results-compare-label')?.textContent === 'Avg LCP')
    expect(overallLCP).toBeDefined()
    expect(overallLCP!.querySelector('.results-compare-value')!.textContent).toBe('—')
    for (const [mode, named, alias] of [['Engine', 'chromium', 'Chromium'], ['Platform', 'ios', 'iOS']] as const) {
      await act(async () => {
        buttonByText(container, mode)!.click()
        await Promise.resolve()
      })
      const kind = mode.toLowerCase()
      const mixed = cohort(panels[0], JSON.stringify([kind, named]))
      expect(mixed.textContent).toContain('LCP —')
      expect(mixed.textContent).toContain('INP 0.0 ms')
      expect(mixed.textContent).toContain('CLS 0.000')
      expect(mixed.textContent).toContain('Unavailable members are retained')
      expect(mixed.textContent).not.toContain('400.0 ms')
      expect(cohort(panels[0], JSON.stringify([kind, alias])).textContent).toContain('LCP 8,000.0 ms')
      expect(cards(panels[0])).toHaveLength(5)
      for (const profile of ['broken', 'primitive', 'nested']) {
        expect(cohort(panels[0], JSON.stringify([kind, 'unavailable', profile])).textContent).toContain('LCP —')
      }
      expect(cohort(panels[1], JSON.stringify([kind, 'broken'])).textContent).toContain('Malformed summary: expected an object')
      expect(cohort(panels[1], JSON.stringify([kind, 'nested'])).textContent).toContain('LCP —')
      expect(cohort(panels[1], JSON.stringify([kind, 'nested'])).textContent).toContain('INP 0.0 ms')
    }
  })

  it('keeps the active comparison from reloading during results auto-refresh', async () => {
    vi.useFakeTimers()

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    const rowCheckboxes = Array.from(container.querySelectorAll('tbody input[type="checkbox"]')) as HTMLInputElement[]
    expect(rowCheckboxes).toHaveLength(2)

    await act(async () => {
      rowCheckboxes[0].dispatchEvent(new MouseEvent('click', { bubbles: true }))
      rowCheckboxes[0].dispatchEvent(new Event('change', { bubbles: true }))
      rowCheckboxes[1].dispatchEvent(new MouseEvent('click', { bubbles: true }))
      rowCheckboxes[1].dispatchEvent(new Event('change', { bubbles: true }))
      await Promise.resolve()
    })

    await act(async () => {
      buttonByText(container, 'Run comparison')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(apiMock.getTestArchiveReport).toHaveBeenCalledTimes(2)
    expect(apiMock.getTestArchiveSummaries).toHaveBeenCalledTimes(2)
    expect(container.querySelector('.results-compare-hint')).toBeNull()
    expect(buttonByText(container, 'Comparison (2)')?.getAttribute('aria-pressed')).toBe('true')
    expect(container.textContent).not.toContain('Loading comparison…')

    apiMock.getTestArchiveReport.mockClear()
    apiMock.getTestArchiveSummaries.mockClear()

    await act(async () => {
      vi.advanceTimersByTime(10_000)
      await Promise.resolve()
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(apiMock.listTests).toHaveBeenCalledTimes(2)
    expect(apiMock.getTestArchiveReport).not.toHaveBeenCalled()
    expect(apiMock.getTestArchiveSummaries).not.toHaveBeenCalled()
    expect(buttonByText(container, 'Comparison (2)')?.getAttribute('aria-pressed')).toBe('true')
    expect(container.textContent).not.toContain('Loading comparison…')
  })

  it('inspects on single-click and opens the completed-run workspace on double-click or View results', async () => {
    const onSelectTest = vi.fn()
    const onOpenTestArchive = vi.fn()
    const onOpenReport = vi.fn()

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={onSelectTest}
          onOpenTestArchive={onOpenTestArchive}
          onOpenReport={onOpenReport}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const row = Array.from(container.querySelectorAll('tbody tr')).find(candidate => candidate.textContent?.includes('iPhone Checkout'))
    expect(row).toBeDefined()
    const rowButtons = Array.from(row?.querySelectorAll('button') ?? []) as HTMLButtonElement[]
    const viewResults = Array.from(row?.querySelectorAll('a') ?? []).find(link => link.textContent?.trim() === 'View results') as HTMLAnchorElement | undefined
    expect(viewResults).toBeDefined()
    expect(viewResults?.getAttribute('href')).toContain('#/report/run-a')
    expect(rowButtons.some(button => ['Run Dashboard', 'Run Archive', 'Open Report'].includes(button.textContent?.trim() || ''))).toBe(false)
    await act(async () => { row?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(onOpenReport).not.toHaveBeenCalled()
    expect(row?.querySelector('.workspace-row-primary')?.getAttribute('aria-current')).toBe('true')
    expect(container.querySelector('[data-testid="results-right-rail"]')?.textContent).toContain('iPhone Checkout')
    await act(async () => {
      viewResults?.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, metaKey: true }))
    })
    expect(onOpenReport).not.toHaveBeenCalled()
    await act(async () => { row?.dispatchEvent(new MouseEvent('dblclick', { bubbles: true })) })
    expect(onOpenReport).toHaveBeenCalledWith('run-a')
    onOpenReport.mockClear()
    await act(async () => viewResults?.click())
    expect(onOpenReport).toHaveBeenCalledWith('run-a')
    expect(onSelectTest).not.toHaveBeenCalled()
    expect(onOpenTestArchive).not.toHaveBeenCalled()
  })

  it('filters by inclusive calendar dates and resets the active search and date range', async () => {
    await act(async () => root.render(<ResultsPage testStatuses={{}} onSelectTest={vi.fn()} activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' }} activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '', updated_at: '' }} />))
    const dates = container.querySelectorAll<HTMLInputElement>('input[type="date"]')
    const update = async (input: HTMLInputElement, value: string) => act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value)
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await update(dates[0], '2026-05-12')
    await update(dates[1], '2026-05-12')
    expect(container.querySelectorAll('.library-source-table tbody tr')).toHaveLength(2)
    await update(dates[0], '2026-05-13')
    expect(container.textContent).toContain('No results match the current filters')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Reset result filters')?.click() })
    expect(dates[0].value).toBe('')
    expect(dates[1].value).toBe('')
    expect(container.querySelectorAll('.library-source-table tbody tr')).toHaveLength(2)
  })

  it('opens results directly on filters, library sources, and row actions', async () => {
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })

    expect(container.querySelector('.results-overview')).toBeNull()
    expect(container.querySelector('.results-governance-grid')).toBeNull()
    expect(container.textContent).not.toContain('Release SLA Gate')
    expect(container.textContent).not.toContain('External Results')
    expect(apiMock.getReleaseSLAGovernance).not.toHaveBeenCalled()
    expect(apiMock.listExternalResultImports).toHaveBeenCalledWith(expect.objectContaining({
      application_id: 'app-1',
      limit: 1000,
      offset: 0,
      release_id: 'rel-1',
    }))
    expect(container.querySelector('.results-filter-bar')).toBeNull()
    expect(selectByLabel(container, 'Associated release')?.value).toBe('rel-1')
    expect(inputByPlaceholder(container, 'Find runs by name, reference or scenario…')).toBeTruthy()
    expect(selectByLabel(container, 'Status')?.value).toBe('all')
    expect(selectByLabel(container, 'Archive state')?.value).toBe('all')
    expect(container.textContent).not.toContain('Release Results')
    expect(container.textContent).toContain('Result runs')
    expect(container.querySelectorAll('.library-source-panel')).toHaveLength(1)
    expect(container.querySelectorAll('.library-source-table')).toHaveLength(1)
    expect(container.querySelector('.library-source-table')?.getAttribute('data-table-pagination')).toBe('off')
    expect(apiMock.listTests).toHaveBeenCalledWith(expect.objectContaining({
      application_id: 'app-1',
      limit: 1000,
      release_id: 'rel-1',
      summary: true,
    }))
    expect(container.querySelector('.results-truncation-status')).toBeNull()
    expect(Array.from(container.querySelectorAll('h2.section-title')).map(header => header.textContent)).toEqual(['Result runs'])
    const headerLabels = Array.from(container.querySelectorAll('.library-source-table thead th'))
      .map(header => (header.textContent || '').replace(/[↕↑↓]/g, '').trim())
    expect(headerLabels).toEqual(['', 'Source', 'Run', 'Status', 'VUsers', 'Groups', 'Created by', 'Started', 'Elapsed', 'Archive', 'Actions'])
    const sourceSortButton = Array.from(container.querySelectorAll<HTMLButtonElement>('.library-source-table thead th.sortable > button'))
      .find(button => button.textContent?.includes('Source'))
    const startedSortButton = Array.from(container.querySelectorAll<HTMLButtonElement>('.library-source-table thead th.sortable > button'))
      .find(button => button.textContent?.includes('Started'))
    expect(sourceSortButton?.closest('th')?.getAttribute('aria-sort')).toBeNull()
    expect(startedSortButton?.closest('th')?.getAttribute('aria-sort')).toBe('descending')
    await act(async () => {
      sourceSortButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(sourceSortButton?.closest('th')?.getAttribute('aria-sort')).toBe('ascending')
    const sourceCell = sourceRowNamed(container, 'iPhone Checkout').querySelector('.results-source-cell')
    expect(sourceCell?.textContent?.trim()).toBe('Local')
    const actualDurationCell = sourceRowNamed(container, 'iPhone Checkout').querySelectorAll('td')[8]
    expect(actualDurationCell?.textContent?.trim()).toBe('Not recorded')
    expect(container.textContent).not.toContain('local only')
    expect(container.textContent).not.toContain('Visible Sources')
    expect(container.querySelector('.results-selection-bar')).toBeNull()
    expect(container.querySelector('.results-table-selection-toolbar')).toBeNull()
    expect((container.querySelector('.ux-library-filter-fields') as HTMLElement | null)?.hidden).toBe(true)
    expect(buttonByText(container, 'Run comparison')).toBeUndefined()
    expect(container.querySelector('.library-source-table .ux-row-actions-toggle')).not.toBeNull()
    expect(container.querySelector('.library-source-table thead th:last-child')?.classList.contains('results-actions-column')).toBe(true)
    const firstRow = sourceRowNamed(container, 'iPhone Checkout')
    expect(firstRow.querySelector('td:last-child .results-row-actions')).toBeTruthy()
    expect(buttonInRow(firstRow, 'View results')).toBeDefined()
    expect((firstRow.querySelector('.ux-row-actions-menu') as HTMLElement | null)?.hidden).toBe(true)

    await act(async () => {
      firstRow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    const rail = container.querySelector('[data-testid="results-right-rail"]') as HTMLElement
    expect(buttonByText(rail, 'Push')).toBeDefined()
    expect(buttonByText(rail, 'Pin baseline')).toBeDefined()
    expect(buttonByText(rail, 'Delete')).toBeDefined()

    await changeInput(inputByPlaceholder(container, 'Find runs by name, reference or scenario…'), 'LOC-RUN-20260512-001')
    expect(sourceRowNamed(container, 'iPhone Checkout')).toBeDefined()
    expect(container.textContent).not.toContain('iPad Checkout')
    expect(container.textContent).not.toContain('Visible Sources')
    expect(container.querySelector('.results-selection-bar')).toBeNull()
    await changeInput(inputByPlaceholder(container, 'Find runs by name, reference or scenario…'), '')

    expect(container.querySelector('a[href="/api/v1/tests/run-a/archive/root-cause"]')).toBeNull()
    expect(sourceRowNamed(container, 'iPhone Checkout').textContent).not.toContain('Root Cause')
  })

  it('reconciles partial bulk deletes, hides confirmed deletions, and retains only failed selections', async () => {
    vi.stubGlobal('confirm', vi.fn(() => true))
    apiMock.deleteTest.mockImplementation(async (id: string) => {
      if (id === 'run-b') throw new Error('result is locked')
    })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    const selectAll = container.querySelector<HTMLInputElement>('input[aria-label="Select all matching local results"]')
    expect(selectAll).not.toBeNull()
    await act(async () => {
      selectAll?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(Array.from(container.querySelectorAll<HTMLInputElement>('tbody input[type="checkbox"]')).every(checkbox => checkbox.checked)).toBe(true)
    expect(buttonByText(container, 'Delete selected (2)')).toBeDefined()

    await act(async () => {
      buttonByText(container, 'Delete selected (2)')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushPromises()

    expect(apiMock.deleteTest).toHaveBeenCalledTimes(2)
    expect(container.textContent).not.toContain('iPhone Checkout')
    expect(container.textContent).toContain('iPad Checkout')
    expect(container.textContent).toContain('Deleted 1 of 2 selected runs. run-b: result is locked')
    expect(container.querySelector('.results-table-selection-toolbar')?.textContent).toContain('1 selected')
    expect(buttonByText(container, 'Delete selected (1)')).toBeDefined()
  })

  it('coalesces repeated row delete clicks while the first request is in flight', async () => {
    const confirmDelete = vi.fn(() => true)
    vi.stubGlobal('confirm', confirmDelete)
    let resolveDelete: (() => void) | undefined
    apiMock.deleteTest.mockReturnValue(new Promise<void>(resolve => { resolveDelete = resolve }))

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    const row = sourceRowNamed(container, 'iPhone Checkout')
    expect((row.querySelector('.ux-row-actions-menu') as HTMLElement | null)?.hidden).toBe(true)
    await act(async () => {
      row.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    const rail = container.querySelector('[data-testid="results-right-rail"]') as HTMLElement
    const deleteButton = buttonByText(rail, 'Delete')
    expect(deleteButton).toBeDefined()
    await act(async () => {
      deleteButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      deleteButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(confirmDelete).toHaveBeenCalledTimes(1)
    expect(apiMock.deleteTest).toHaveBeenCalledTimes(1)
    expect(buttonByText(rail, 'Deleting…')?.disabled).toBe(true)

    await act(async () => resolveDelete?.())
    await flushPromises()
  })

  it('does not resurrect a deleted result when an older paginated tail resolves later', async () => {
    vi.stubGlobal('confirm', vi.fn(() => true))
    const runA = {
      id: 'run-a',
      name: 'iPhone Checkout',
      status: 'COMPLETE',
      total_vusers: 10,
      duration: '5m',
      created_at: '2026-05-12T18:00:00Z',
      ended_at: '2026-05-12T18:05:00Z',
      archive: { transaction_count: 1000 },
    }
    const runB = {
      id: 'run-b',
      name: 'iPad Checkout',
      status: 'COMPLETE',
      total_vusers: 12,
      duration: '5m',
      created_at: '2026-05-12T19:00:00Z',
      ended_at: '2026-05-12T19:05:00Z',
      archive: { transaction_count: 1100 },
    }
    let deleted = false
    let resolveStaleTail: ((value: { tests: typeof runA[]; total: number; count: number; limit: number; offset: number }) => void) | undefined
    apiMock.listTests.mockImplementation(async (params: { offset?: number }) => {
      if ((params.offset || 0) > 0) {
        return new Promise(resolve => { resolveStaleTail = resolve })
      }
      const tests = deleted ? [runB] : [runA, runB]
      return { tests, total: deleted ? 1 : 3, count: tests.length, limit: 1000, offset: 0 }
    })
    apiMock.deleteTest.mockImplementation(async () => { deleted = true })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()
    expect(resolveStaleTail).toBeDefined()

    await act(async () => {
      sourceRowNamed(container, 'iPhone Checkout').dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    const rail = container.querySelector('[data-testid="results-right-rail"]') as HTMLElement
    const deleteButton = buttonByText(rail, 'Delete')
    expect(deleteButton).toBeDefined()
    await act(async () => {
      deleteButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    const tableText = () => Array.from(container.querySelectorAll('table')).map(table => table.textContent).join(' ')
    expect(tableText()).not.toContain('iPhone Checkout')
    // The delete is confirmed by name in a single deduplicated status line.
    expect(container.querySelectorAll('.results-delete-notice')).toHaveLength(1)
    expect(container.querySelector('[role="status"].results-delete-notice')?.textContent).toMatch(/^Deleted run “iPhone Checkout \(.+\)”\.$/)

    await act(async () => {
      resolveStaleTail?.({ tests: [runA], total: 3, count: 1, limit: 1000, offset: 2 })
      await Promise.resolve()
    })
    await flushPromises()

    expect(tableText()).not.toContain('iPhone Checkout')
    expect(tableText()).toContain('iPad Checkout')
  })

  it('prunes destructive selections when filters hide the selected row', async () => {
    vi.stubGlobal('confirm', vi.fn(() => true))
    const onSelectTest = vi.fn()
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={onSelectTest}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    const checkbox = container.querySelector<HTMLInputElement>('td.results-compare-select-cell > label.library-selection-target > input[aria-label="Select iPhone Checkout"]')
    expect(checkbox).not.toBeNull()
    await act(async () => {
      checkbox?.closest('label.library-selection-target')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onSelectTest).not.toHaveBeenCalled()
    expect(buttonByText(container, 'Delete selected (1)')).toBeDefined()

    await changeInput(inputByPlaceholder(container, 'Find runs by name, reference or scenario…'), 'iPad Checkout')
    await flushPromises()

    expect(buttonByText(container, 'Delete selected (0)')).toBeUndefined()
    expect(container.querySelector('.results-table-selection-toolbar')).toBeNull()
    expect(apiMock.deleteTest).not.toHaveBeenCalled()
  })

  it('filters unified local and remote result sources by active release and exposes remote actions', async () => {
    const activeReleaseTests = [
      {
        id: 'run-a',
        name: 'iPhone Checkout',
        status: 'COMPLETE',
        application_id: 'app-1',
        release_id: 'rel-1',
        created_at: '2026-05-12T18:00:00Z',
        archive: { transaction_count: 1000 },
      },
      {
        id: 'run-b',
        name: 'iPad Checkout',
        status: 'COMPLETE',
        application_id: 'app-1',
        release_id: 'rel-1',
        created_at: '2026-05-12T19:00:00Z',
        archive: { transaction_count: 1100 },
      },
    ]
    apiMock.listTests.mockImplementation(async (params: { release_id?: string }) => {
      const tests = params.release_id
        ? activeReleaseTests
        : [
            ...activeReleaseTests,
            {
              id: 'run-other-release',
              name: 'Local Other Release',
              status: 'COMPLETE',
              application_id: 'app-1',
              release_id: 'rel-2',
              created_at: '2026-05-14T10:00:00Z',
              archive: { transaction_count: 1200 },
            },
          ]
      return { tests, count: tests.length, total: tests.length, limit: 1000, offset: 0 }
    })
    libraryApiMock.remoteCatalog.mockImplementation(async (_remoteId: string, _kind: string, _projectId: string, page?: { offset?: number }) => {
      if (page?.offset === 0) {
        return {
          remote: { id: 'remote-1', name: 'Team AKS', base_url: 'https://apexload.example.test' },
          catalog: {
            items: Array.from({ length: 50 }, (_, index) => ({
              kind: 'result',
              id: `remote-filler-${index}`,
              name: `Remote filler ${index}`,
              project_id: 'project-1',
              application_id: 'remote-back-office-app',
              release_id: 'rel-1',
              release_name: 'Sprint 24',
              status: 'COMPLETE',
            })),
            count: 50,
            total: 56,
            limit: 100,
            offset: 0,
            has_more: true,
          },
        }
      }
      return {
        remote: { id: 'remote-1', name: 'Team AKS', base_url: 'https://apexload.example.test' },
        catalog: {
          items: [
            {
              kind: 'result',
              id: 'remote-run-a',
              name: 'Remote ID Match',
              project_id: 'project-1',
              application_id: 'remote-storefront-app',
              release_id: 'remote-rel-1',
              release_name: 'Sprint 24',
              status: 'COMPLETE',
              content_hash: 'remoteidmatch123456',
              execution_run_date: '2026-05-13T12:00:00Z',
              updated_at: '2026-05-13T12:05:00Z',
              has_archive: true,
              sync_status: 'synced',
              local_item_id: 'run-a',
              remote_item_id: 'remote-run-a',
            },
            {
              kind: 'result',
              id: 'remote-name-match',
              name: 'Remote Name Match',
              project_id: 'project-1',
              application_id: 'remote-storefront-app',
              release_id: 'remote-rel-1',
              release_name: 'Sprint 24',
              status: 'FAILED',
              content_hash: 'remotenamematch123456',
              execution_run_date: '2026-05-13T13:00:00Z',
              updated_at: '2026-05-13T13:05:00Z',
              has_archive: false,
              sync_status: 'host only',
            },
            {
              kind: 'result',
              id: 'remote-same-name-other-app',
              name: 'Remote Same Name Other App',
              project_id: 'project-1',
              application_id: 'remote-back-office-app',
              release_id: 'remote-rel-1',
              release_name: 'Sprint 24',
              status: 'COMPLETE',
              content_hash: 'remoteotherapp123456',
              execution_run_date: '2026-05-13T14:00:00Z',
              updated_at: '2026-05-13T14:05:00Z',
              has_archive: true,
              sync_status: 'host only',
            },
            {
              kind: 'result',
              id: 'remote-unmapped-application',
              name: 'Remote Unmapped Application',
              project_id: 'project-1',
              application_id: 'remote-unmapped-app',
              release_id: 'remote-rel-1',
              release_name: 'Sprint 24',
              status: 'COMPLETE',
              content_hash: 'remoteunmapped123456',
              execution_run_date: '2026-05-13T14:30:00Z',
              updated_at: '2026-05-13T14:35:00Z',
              has_archive: true,
              sync_status: 'host only',
            },
            {
              kind: 'result',
              id: 'remote-other-release',
              name: 'Remote Other Release',
              project_id: 'project-1',
              application_id: 'remote-storefront-app',
              release_id: 'remote-rel-2',
              release_name: 'Sprint 25',
              status: 'COMPLETE',
              content_hash: 'remoteother123456',
              execution_run_date: '2026-05-14T12:00:00Z',
              updated_at: '2026-05-14T12:05:00Z',
              has_archive: true,
              sync_status: 'host only',
            },
            {
              kind: 'result',
              id: 'remote-duplicate-release-name',
              name: 'Remote Duplicate Release Name',
              project_id: 'project-1',
              application_id: 'remote-storefront-app',
              release_id: 'remote-rel-duplicate',
              release_name: 'Sprint 24',
              status: 'COMPLETE',
              content_hash: 'remoteduplicate123456',
              execution_run_date: '2026-05-13T15:00:00Z',
              updated_at: '2026-05-13T15:05:00Z',
              has_archive: true,
              sync_status: 'host only',
            },
          ],
          count: 6,
          total: 56,
          limit: 100,
          offset: 50,
          has_more: false,
        },
      }
    })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    expect(sourceRowNamed(container, 'Remote ID Match').textContent).toContain('Remote')
    expect(sourceRowNamed(container, 'Remote Name Match').textContent).toContain('FAILED')
    expect(libraryApiMock.remoteCatalog).toHaveBeenCalledWith(
      'remote-1',
      'result',
      'project-1',
      expect.objectContaining({ limit: 100, offset: 50 }),
    )
    expect(container.textContent).not.toContain('Remote Same Name Other App')
    expect(container.textContent).not.toContain('Remote Unmapped Application')
    expect(container.textContent).not.toContain('Remote Other Release')
    expect(container.textContent).not.toContain('Remote Duplicate Release Name')
    expect(container.textContent).not.toContain('Local Other Release')
    expect(sourceRowNamed(container, 'Remote ID Match').textContent).toContain('—')
    expect(selectByLabel(container, 'Associated release')?.value).toBe('rel-1')
    expect(apiMock.listTests).toHaveBeenCalledWith(expect.objectContaining({
      application_id: 'app-1',
      release_id: 'rel-1',
    }))

    await changeSelect(selectByLabel(container, 'Associated release')!, 'all')
    await flushPromises()
    expect(container.textContent).not.toContain('Remote Same Name Other App')
    expect(container.textContent).not.toContain('Remote Unmapped Application')
    expect(container.textContent).not.toContain('Remote Duplicate Release Name')
    const remoteOtherReleaseRow = sourceRowNamed(container, 'Remote Other Release')
    expect(remoteOtherReleaseRow).toBeDefined()
    expect(sourceRowNamed(container, 'Local Other Release')).toBeDefined()
    const applicationCatalogCall = apiMock.listTests.mock.calls.find(([params]) => !params.release_id)
    expect(applicationCatalogCall?.[0]).toEqual(expect.objectContaining({
      application_id: 'app-1',
      project_id: 'project-1',
    }))
    expect(applicationCatalogCall?.[0]).not.toHaveProperty('release_id')

    const otherReleasePull = buttonInRow(remoteOtherReleaseRow, 'Pull')
    expect(otherReleasePull?.disabled).toBe(false)
    await act(async () => {
      otherReleasePull?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(libraryApiMock.pullRemoteItem).toHaveBeenCalledWith('remote-1', expect.objectContaining({
      kind: 'result',
      id: 'remote-other-release',
      remote_id: 'remote-other-release',
      application_id: 'app-1',
      release_id: 'rel-2',
    }))

    await changeSelect(selectByLabel(container, 'Associated release')!, 'rel-1')
    await flushPromises()
    expect(container.textContent).not.toContain('Remote Same Name Other App')
    expect(container.textContent).not.toContain('Remote Unmapped Application')
    expect(container.textContent).not.toContain('Remote Duplicate Release Name')
    expect(container.textContent).not.toContain('Remote Other Release')
    expect(container.textContent).not.toContain('Local Other Release')

    const remoteIDRow = sourceRowNamed(container, 'Remote ID Match')
    const pullButton = buttonInRow(remoteIDRow, 'Pull')
    expect(pullButton).toBeDefined()
    expect(remoteIDRow.querySelector('.ux-row-actions-toggle')).not.toBeNull()
    expect(buttonInRow(remoteIDRow, 'Compare')).toBeUndefined()

    await act(async () => {
      remoteIDRow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    const rail = container.querySelector('[data-testid="results-right-rail"]') as HTMLElement
    const compareButton = buttonByText(rail, 'Compare remote sync')
    const remoteLink = Array.from(rail.querySelectorAll('a')).find(link => link.textContent?.trim() === 'Open in remote workspace') as HTMLAnchorElement | undefined
    expect(buttonByText(rail, 'Pull')).toBeDefined()
    expect(compareButton).toBeDefined()
    expect(remoteLink?.href).toBe('https://apexload.example.test/#/test/remote-run-a')

    await act(async () => {
      compareButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(libraryApiMock.compareItems).toHaveBeenCalledWith('remote-1', expect.objectContaining({
      kind: 'result',
      local_id: 'run-a',
      remote_id: 'remote-run-a',
    }))

    await act(async () => {
      pullButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(libraryApiMock.pullRemoteItem).toHaveBeenCalledWith('remote-1', expect.objectContaining({
      kind: 'result',
      id: 'remote-run-a',
      remote_id: 'remote-run-a',
      application_id: 'app-1',
      release_id: 'rel-1',
    }))

    const sourceTableText = () => container.querySelector('.library-source-table')?.textContent || ''
    await changeInput(inputByPlaceholder(container, 'Find runs by name, reference or scenario…'), 'Remote Name')
    expect(sourceRowNamed(container, 'Remote Name Match')).toBeDefined()
    expect(sourceTableText()).not.toContain('Remote ID Match')
    expect(sourceTableText()).not.toContain('iPhone Checkout')

    await changeInput(inputByPlaceholder(container, 'Find runs by name, reference or scenario…'), '')
    await changeSelect(selectByLabel(container, 'Status')!, 'failed')
    expect(sourceRowNamed(container, 'Remote Name Match')).toBeDefined()
    expect(sourceTableText()).not.toContain('Remote ID Match')

    await changeSelect(selectByLabel(container, 'Status')!, 'all')
    await changeSelect(selectByLabel(container, 'Archive state')!, 'pending')
    expect(sourceRowNamed(container, 'Remote Name Match')).toBeDefined()
    expect(sourceTableText()).not.toContain('iPhone Checkout')
    expect(sourceTableText()).not.toContain('Remote ID Match')
  })

  it('keeps pulled result evidence usable as a local archive row after its remote is disconnected', async () => {
    apiMock.listExternalResultImports.mockResolvedValue({
      imports: [{
        id: 'imported-result-1',
        provider: 'apexload',
        name: 'Pulled Checkout Evidence',
        project_id: 'project-1',
        application_id: 'app-1',
        release_id: 'rel-1',
        content_hash: 'sha256:durable-evidence',
        has_archive: true,
        summary: { status: 'complete', transactions: 321 },
        created_at: '2026-05-15T12:00:00Z',
      }],
      count: 1,
      limit: 1000,
      offset: 0,
    })
    libraryApiMock.listRemotes.mockResolvedValue({ remotes: [], count: 0 })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    const row = sourceRowNamed(container, 'Pulled Checkout Evidence')
    expect(row.querySelector('.results-source-cell')?.textContent?.trim()).toBe('Local')
    expect(row.textContent).toContain('321 tx')
    expect(buttonInRow(row, 'Push')).toBeUndefined()
    expect(buttonInRow(row, 'Pull')).toBeUndefined()
    const archiveLink = Array.from(row.querySelectorAll('a')).find(link => link.textContent?.trim() === 'Open archive')
    expect(archiveLink?.getAttribute('href')).toBe('/api/v1/library/results/imported-result-1/archive')
  })

  it('routes a pulled result archive through the native desktop resource bridge', async () => {
    const saveAPIResourceNative = vi.fn().mockResolvedValue('/tmp/Pulled Checkout Evidence.zip')
    ;(window as BridgeWindow).go = { main: { App: { SaveAPIResourceNative: saveAPIResourceNative } } }
    apiMock.listExternalResultImports.mockResolvedValue({
      imports: [{
        id: 'imported-result-1',
        provider: 'apexload',
        name: 'Pulled Checkout Evidence',
        project_id: 'project-1',
        application_id: 'app-1',
        release_id: 'rel-1',
        content_hash: 'sha256:durable-evidence',
        has_archive: true,
        summary: { status: 'complete', transactions: 321 },
        created_at: '2026-05-15T12:00:00Z',
      }],
      count: 1,
      limit: 1000,
      offset: 0,
    })
    libraryApiMock.listRemotes.mockResolvedValue({ remotes: [], count: 0 })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    const row = sourceRowNamed(container, 'Pulled Checkout Evidence')
    expect(Array.from(row.querySelectorAll('a')).some(link => link.textContent?.trim() === 'Open archive')).toBe(false)
    await act(async () => {
      buttonInRow(row, 'Open archive')?.click()
      await Promise.resolve()
    })

    expect(saveAPIResourceNative.mock.calls[0]?.slice(0, 2)).toEqual([
      '/api/v1/library/results/imported-result-1/archive',
      'Pulled Checkout Evidence-imported-result-1.zip',
    ])
  })

  it('compares a durable pulled result by its local import identity', async () => {
    apiMock.listExternalResultImports.mockResolvedValue({
      imports: [{
        id: 'imported-result-1',
        provider: 'apexload',
        name: 'Pulled Checkout Evidence',
        project_id: 'project-1',
        application_id: 'app-1',
        release_id: 'rel-1',
        content_hash: 'sha256:durable-evidence',
        has_archive: true,
        summary: { status: 'complete' },
        created_at: '2026-05-15T12:00:00Z',
      }],
      count: 1,
      limit: 1000,
      offset: 0,
    })
    libraryApiMock.remoteCatalog.mockResolvedValue({
      remote: { id: 'remote-1', name: 'Team AKS', base_url: 'https://apexload.example.test' },
      catalog: {
        items: [{
          kind: 'result',
          id: 'remote-result-1',
          remote_item_id: 'remote-result-1',
          local_item_id: 'imported-result-1',
          name: 'Remote Checkout Evidence',
          project_id: 'project-1',
          application_id: 'remote-storefront-app',
          release_id: 'remote-rel-1',
          release_name: 'Sprint 24',
          status: 'COMPLETE',
          content_hash: 'sha256:durable-evidence',
          has_archive: true,
          sync_status: 'synced',
        }],
        count: 1,
        total: 1,
        limit: 100,
        offset: 0,
        has_more: false,
      },
    })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    const row = sourceRowNamed(container, 'Pulled Checkout Evidence')
    expect(buttonInRow(row, 'Compare')).toBeUndefined()
    await act(async () => {
      row.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    const rail = container.querySelector('[data-testid="results-right-rail"]') as HTMLElement
    const compareButton = buttonByText(rail, 'Compare remote sync')
    expect(compareButton).toBeDefined()
    await act(async () => {
      compareButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(libraryApiMock.compareItems).toHaveBeenCalledWith('remote-1', expect.objectContaining({
      kind: 'result',
      local_id: 'imported-result-1',
      remote_id: 'remote-result-1',
    }))
  })

  it('keeps table rows single-line, loads on-demand assessment in Details, and allows closing comparison', async () => {
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    expect(container.querySelectorAll('.library-source-table tbody .result-headline')).toHaveLength(0)
    expect(container.querySelectorAll('.library-source-table tbody .ux-object-history')).toHaveLength(0)
    expect(apiMock.getTestArchiveReport).not.toHaveBeenCalled()

    const firstRow = sourceRowNamed(container, 'iPhone Checkout')
    await act(async () => {
      firstRow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const rail = container.querySelector('[data-testid="results-right-rail"]')!
    expect(rail.textContent).toContain('iPhone Checkout')
    expect(rail.textContent).toContain('run-a')
    expect(rail.querySelector('[data-testid="results-details-assessment"] .result-headline')).not.toBeNull()

    const checkboxes = Array.from(container.querySelectorAll<HTMLInputElement>('tbody input[type="checkbox"]'))
    await act(async () => {
      checkboxes.forEach(checkbox => {
        checkbox.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
    })
    await act(async () => {
      buttonByText(container, 'Run comparison')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const compareTable = container.querySelector('.results-compare-table')
    expect(compareTable?.getAttribute('data-table-pagination')).toBe('off')
    const closeButton = buttonByText(container, 'Close comparison')
    expect(closeButton).toBeDefined()
    await act(async () => {
      closeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.results-compare-card')).toBeNull()
  })

  it('gates destructive and Baseline write actions for read-only viewers while keeping comparison and help active', async () => {
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          onNavigate={vi.fn()}
          canManageTests={false}
          canManageProjects={false}
          canManageSystem={false}
          canOpenAdminSettingsPage={false}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
        />,
      )
    })
    await flushPromises()

    expect(container.querySelectorAll('tbody input[type="checkbox"]')).toHaveLength(2)
    expect(buttonByText(container, 'Delete selected (2)')).toBeUndefined()

    const row = sourceRowNamed(container, 'iPhone Checkout')
    expect(buttonInRow(row, 'View results')).toBeDefined()
    expect(buttonInRow(row, 'Delete')).toBeUndefined()
    expect(row.querySelector('.results-management')).toBeNull()

    await act(async () => {
      row.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const rail = container.querySelector('[data-testid="results-right-rail"]')!
    expect(buttonByText(rail as HTMLElement, 'Pin baseline')).toBeUndefined()
    expect(buttonByText(rail as HTMLElement, 'Delete')).toBeUndefined()
    expect(buttonByText(rail as HTMLElement, 'Add to comparison')).toBeDefined()

    const statusSortButton = Array.from(container.querySelectorAll('thead button')).find(button => button.textContent?.includes('Status')) as HTMLButtonElement | undefined
    await act(async () => {
      statusSortButton?.focus()
      statusSortButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const helpTab = Array.from(rail.querySelectorAll('[role="tab"]')).find(tab => tab.textContent?.includes('Contextual help')) as HTMLButtonElement | undefined
    await act(async () => {
      helpTab?.click()
    })
    expect(rail.textContent).toContain('Lifecycle status vs SLA verdict')
  })

  it('renders Push fallback and aria-describedby blocked transfer notes in ResultsDetailsPanel', async () => {
    const pushItem = {
      kind: 'result' as const,
      id: 'run-a',
      name: 'Checkout Run',
      project_id: 'project-1',
      status: 'COMPLETE',
      sync_status: 'local only',
      has_archive: true,
    }
    const onPushLocal = vi.fn()
    await act(async () => {
      root.render(
        <ResultsDetailsPanel
          row={{
            rowKey: 'local:run-a',
            source: 'Local',
            name: 'Checkout Run',
            status: 'COMPLETE',
            syncStatus: 'local only',
            hasArchive: true,
            test: {
              id: 'run-a',
              name: 'Checkout Run',
              status: 'COMPLETE',
              created_at: '2026-05-12T18:00:00Z',
              duration: '5m',
              total_vusers: 10,
              groups: [],
              archive: {
                test_id: 'run-a',
                schema_version: '1',
                archive_path: '/archives/run-a',
                manifest_path: '/archives/run-a/manifest.json',
                transaction_count: 100,
                resource_sample_count: 0,
                interval_summary_count: 0,
                created_at: '2026-05-12T18:05:00Z',
                completed_at: '2026-05-12T18:05:00Z',
              },
            },
          }}
          pushItem={pushItem}
          isSelectedForCompare={false}
          canSelectForCompare
          deleting={false}
          canManageTests
          federationActionBlocked
          federationActionBlockedReason="Connect a remote workspace before transferring."
          pullDestination={{}}
          onPushLocal={onPushLocal}
        />,
      )
    })

    const pushBtn = buttonByText(container, 'Push')
    expect(pushBtn?.disabled).toBe(true)
    expect(pushBtn?.getAttribute('aria-describedby')).toBe('push-blocked-run-a')
    expect(container.querySelector('#push-blocked-run-a')?.textContent).toContain('Connect a remote workspace')

    const onPullRemote = vi.fn()
    await act(async () => {
      root.render(
        <ResultsDetailsPanel
          row={{
            rowKey: 'remote:remote-1',
            source: 'Remote',
            name: 'Remote Run',
            status: 'COMPLETE',
            syncStatus: 'conflict',
            hasArchive: true,
            item: {
              kind: 'result',
              id: 'remote-1',
              name: 'Remote Run',
              project_id: 'remote-proj',
              status: 'COMPLETE',
              sync_status: 'conflict',
              has_archive: true,
            },
          }}
          isSelectedForCompare={false}
          canSelectForCompare={false}
          deleting={false}
          canManageTests
          federationActionBlocked={false}
          pullDestination={{}}
          onPullRemote={onPullRemote}
        />,
      )
    })

    const pullBtn = buttonByText(container, 'Pull')
    expect(pullBtn?.disabled).toBe(true)
    expect(pullBtn?.getAttribute('aria-describedby')).toBe('pull-blocked-remote-1')
    expect(container.querySelector('#pull-blocked-remote-1')?.textContent).toContain('Compare this conflict before transferring.')
  })

  it('displays User ID in Results table Created by column and full name + ID + dates in Details', async () => {
    apiMock.listTests.mockResolvedValue({
      tests: [
        {
          id: 'run-attr-1',
          name: 'Attributed Run A',
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 10,
          duration: '5m',
          created_at: '2026-05-12T18:00:00Z',
          started_at: '2026-05-12T18:01:00Z',
          ended_at: '2026-05-12T18:06:00Z',
          created_by_subject: 'user:zoe',
          created_by_display_name: 'Zoe',
          started_by_subject: 'svc:runner',
          started_by_display_name: 'CI Runner',
          stopped_by_subject: 'user:admin',
          stopped_by_display_name: 'Admin User',
          groups: [{ name: 'main', script_id: 'scr-1', protocol: 'http', vusers: 10 }],
          archive: { transaction_count: 250 },
        },
        {
          id: 'run-attr-2',
          name: 'Attributed Run B',
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 10,
          duration: '5m',
          created_at: '2026-05-12T19:00:00Z',
          started_at: '2026-05-12T19:01:00Z',
          created_by_subject: 'user:alice',
          created_by_display_name: 'Alice',
          activity: {
            last_modifier: {
              id: 'evt-start',
              project_id: 'project-1',
              resource_type: 'test',
              resource_id: 'run-attr-2',
              resource_name: 'Attributed Run B',
              action: 'start',
              actor_type: 'user',
              actor_subject: 'user:alice',
              actor_display_name: 'Alice',
              status: 'success',
              created_at: '2026-05-12T19:01:00Z',
            },
          },
          groups: [{ name: 'main', script_id: 'scr-1', protocol: 'http', vusers: 10 }],
          archive: { transaction_count: 300 },
        },
      ],
      count: 2,
      total: 2,
      limit: 1000,
      offset: 0,
    })

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '', updated_at: '' }}
        />,
      )
    })
    await flushPromises()

    const runARow = sourceRowNamed(container, 'Attributed Run A')
    const creatorCell = runARow.querySelector('td[data-column="created_by"]')
    expect(creatorCell?.textContent?.trim()).toBe('user:zoe')
    expect(creatorCell?.querySelector('span')?.getAttribute('title')).toBe('Zoe (user:zoe)')

    const createdBySort = Array.from(container.querySelectorAll<HTMLButtonElement>('.library-source-table thead th.sortable > button'))
      .find(button => button.textContent?.includes('Created by'))!
    await act(async () => { createdBySort.click() })
    const sortedNames = Array.from(container.querySelectorAll('.library-source-table tbody tr .workspace-row-primary'))
      .map(el => el.textContent?.trim())
    expect(sortedNames).toEqual(['Attributed Run B', 'Attributed Run A'])

    await act(async () => { sourceRowNamed(container, 'Attributed Run A').click() })
    await flushPromises()
    const rail = container.querySelector('[data-testid="results-right-rail"]')!
    expect(rail.textContent).toContain('Zoe (user:zoe)')
    expect(rail.textContent).toContain('CI Runner (svc:runner)')
    expect(rail.textContent).toContain('Admin User (user:admin)')

    await act(async () => { sourceRowNamed(container, 'Attributed Run B').click() })
    await flushPromises()
    expect(rail.textContent).not.toContain('Last edited by')
    const timelineCard = Array.from(rail.querySelectorAll('.settings-companion-card'))
      .find(card => card.textContent?.includes('Timeline & activity'))!
    expect(timelineCard.textContent).not.toContain('Not recorded')
  })

  it('shows Imported by and Last edited by attribution on external result details', async () => {
    await act(async () => {
      root.render(
        <ResultsDetailsPanel
          row={{
            rowKey: 'external:ext-1',
            source: 'Local',
            syncStatus: 'local only',
            name: 'JMeter Baseline',
            status: 'Complete',
            startedAt: '2026-05-12T10:00:00Z',
            hasArchive: false,
            externalImport: {
              id: 'ext-1',
              provider: 'jmeter',
              name: 'JMeter Baseline',
              project_id: 'project-1',
              created_at: '2026-05-12T10:00:00Z',
              activity: {
                creator: {
                  id: 'evt-1',
                  project_id: 'project-1',
                  resource_type: 'external_result_import',
                  resource_id: 'ext-1',
                  resource_name: 'JMeter Baseline',
                  action: 'create',
                  actor_type: 'user',
                  actor_subject: 'user:alice',
                  actor_display_name: 'Alice',
                  status: 'success',
                  created_at: '2026-05-12T10:00:00Z',
                },
                last_modifier: {
                  id: 'evt-2',
                  project_id: 'project-1',
                  resource_type: 'external_result_import',
                  resource_id: 'ext-1',
                  resource_name: 'JMeter Baseline',
                  action: 'modify',
                  actor_type: 'user',
                  actor_subject: 'user:bob',
                  actor_display_name: 'Bob',
                  status: 'success',
                  created_at: '2026-05-13T11:00:00Z',
                },
              },
            },
          }}
          isSelectedForCompare={false}
          canSelectForCompare={false}
          deleting={false}
          canManageTests
          federationActionBlocked={false}
          pullDestination={{}}
        />,
      )
    })

    expect(container.textContent).toContain('Imported by')
    expect(container.textContent).toContain('Alice (user:alice)')
    expect(container.textContent).toContain('Last edited by')
    expect(container.textContent).toContain('Bob (user:bob)')
  })

  it('shows Import results only for editors, exposes Export dataset to viewers, and renders Imported provenance', async () => {
    apiMock.listTests.mockResolvedValue({
      tests: [
        {
          id: 'run-imported',
          name: 'Cross Domain Peak',
          ref_key: 'LOC-RUN-20260514-009',
          status: 'COMPLETE',
          groups: [],
          total_vusers: 25,
          duration: '5m',
          created_at: '2026-05-14T10:00:00Z',
          start_time: '2026-05-14T10:00:00Z',
          application_id: 'app-1',
          release_id: 'rel-1',
          project_id: 'project-1',
          archive: {
            test_id: 'run-imported',
            schema_version: 2,
            archive_path: '/tmp/run-imported',
            manifest_path: '/tmp/run-imported/manifest.json',
            created_at: '2026-05-14T10:00:00Z',
            completed_at: '2026-05-14T10:05:00Z',
            transaction_count: 100,
          },
          imported_from: {
            imported_at: '2026-05-14T12:00:00Z',
            imported_by: 'alice@beta.test',
            source_domain_name: 'Alpha Domain',
            source_project_name: 'Checkout',
            source_ref_key: 'ALPHA-RUN-9',
          },
        },
      ],
      total: 1,
    })
    const viewerProps = {
      testStatuses: {},
      onSelectTest: vi.fn(),
      activeApplication: { id: 'app-1', name: 'Orders', project_id: 'project-1', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' },
      activeRelease: { id: 'rel-1', name: 'Release 1', application_id: 'app-1', project_id: 'project-1', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' },
      activeProjectName: 'Orders Project',
      canManageTests: false,
    }

    await act(async () => {
      root.render(<ResultsPage {...viewerProps} />)
    })
    await flushPromises()

    expect(buttonByText(container, 'Import results')).toBeUndefined()
    const row = sourceRowNamed(container, 'Cross Domain Peak')
    expect(row.textContent).toContain('Imported')

    await act(async () => {
      row.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const rail = container.querySelector('[data-testid="results-right-rail"]') as HTMLElement
    expect(rail.textContent).toContain('Import provenance')
    expect(rail.textContent).toContain('Imported from Alpha Domain / Checkout · run ALPHA-RUN-9')
    expect(rail.textContent).toContain('alice@beta.test')

    const exportBtn = buttonByText(rail, 'Export dataset')!
    expect(exportBtn).toBeDefined()
    await act(async () => exportBtn.click())
    await flushPromises()
    expect(datasetApiMock.downloadTestDataset).toHaveBeenCalledWith('run-imported', { includeHar: false })
    expect(downloadBlob).toHaveBeenCalled()

    await act(async () => {
      root.render(<ResultsPage {...viewerProps} canManageTests />)
    })
    await flushPromises()
    const importBtn = buttonByText(container, 'Import results')
    expect(importBtn).toBeDefined()
    await act(async () => importBtn!.click())
    expect(document.body.querySelector('[role="dialog"]')?.textContent).toContain('Import results dataset')
  })

  it('hydrates URL query state, unblocks All releases without an activeRelease, and wires scenario/script/data-pool links in Details', async () => {
    apiMock.listTests.mockResolvedValue({
      tests: [
        {
          id: 'run-q1',
          name: 'Checkout Baseline Run',
          ref_key: 'LOC-RUN-Q1',
          status: 'COMPLETE',
          project_id: 'project-1',
          application_id: 'app-1',
          scenario_id: 'scen-1',
          scenario_mode: 'goal_oriented',
          groups: [{ name: 'web', script_id: 'script-1', script_name: 'CheckoutScript', vusers: 20, protocol: 'http' }],
          data_pools: [{ pool_id: 'pool-1', alias: 'users', pool_name: 'Users CSV' }],
          total_vusers: 20,
          duration: '5m',
          created_at: '2026-05-14T10:00:00Z',
          start_time: '2026-05-14T10:00:00Z',
          ended_at: '2026-05-14T10:05:00Z',
          archive: { test_id: 'run-q1', schema_version: 2, archive_path: '/tmp/run-q1', manifest_path: '/tmp/m', created_at: '2026-05-14T10:00:00Z', completed_at: '2026-05-14T10:05:00Z', transaction_count: 100 },
        },
        {
          id: 'run-q2',
          name: 'Other Run',
          ref_key: 'LOC-RUN-Q2',
          status: 'COMPLETE',
          project_id: 'project-1',
          application_id: 'app-1',
          groups: [],
          total_vusers: 10,
          duration: '5m',
          created_at: '2026-05-13T10:00:00Z',
        },
      ],
      total: 2,
    })
    const onQueryChange = vi.fn()
    const onEditScript = vi.fn()
    const onOpenScenario = vi.fn()
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={vi.fn()}
          onEditScript={onEditScript}
          onOpenScenario={onOpenScenario}
          query="q=Checkout&releaseFilter=all"
          onQueryChange={onQueryChange}
          currentHash="#/results?q=Checkout&releaseFilter=all&projectId=project-1"
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '', updated_at: '' }}
          activeRelease={null}
        />,
      )
    })
    await flushPromises()

    expect(container.textContent).not.toContain('No release selected.')
    expect(container.textContent).toContain('All releases')
    const rows = container.querySelectorAll('.library-source-table tbody tr')
    expect(rows).toHaveLength(1)
    expect(rows[0].textContent).toContain('Checkout Baseline Run')

    await act(async () => {
      rows[0].dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const rail = container.querySelector('[data-testid="results-right-rail"]') as HTMLElement
    expect(buttonByText(rail, 'Open in Command Center')).toBeUndefined()
    expect(rail.textContent).toContain('Goal-oriented')
    const openScenarioLink = buttonByText(rail, 'Open scenario') as HTMLAnchorElement | undefined
    const editScriptLink = buttonByText(rail, 'Edit script') as HTMLAnchorElement | undefined
    expect(openScenarioLink?.getAttribute('href')).toContain('returnTo=')
    expect(editScriptLink?.getAttribute('href')).toContain('returnTo=')
    await act(async () => {
      openScenarioLink?.click()
      editScriptLink?.click()
    })
    expect(onOpenScenario).toHaveBeenCalledWith('scen-1', 'project-1', '#/results?q=Checkout&releaseFilter=all&projectId=project-1')
    expect(onEditScript).toHaveBeenCalledWith('script-1', 'project-1', '#/results?q=Checkout&releaseFilter=all&projectId=project-1')
    const poolLink = Array.from(rail.querySelectorAll('a')).find(link => link.textContent === 'users')
    expect(poolLink?.getAttribute('href')).toContain('#/shared-assets?section=test-data&kind=snapshot&resourceId=pool-1')
    expect(poolLink?.getAttribute('href')).toContain('returnTo=')
    expect(onQueryChange).toHaveBeenCalledWith(expect.stringContaining('inspect=local%3Arun-q1'))
  })

  it('uses named-transaction parity, pinned baseline default, Show all toggle, elapsed X-axis, and formal handoff in comparison', async () => {
    const mkTxStats = (prefix: string) => Object.fromEntries(
      Array.from({ length: 12 }, (_, idx) => [
        `${prefix}_${String(idx + 1).padStart(2, '0')}`,
        { transactions: 50, errors: idx, error_pct: idx * 0.5, avg_response_ms: 100 + idx * 10, p95_ms: 180 + idx * 10, peak_tps: 12 },
      ]),
    )
    apiMock.listTests.mockResolvedValue({
      tests: [
        {
          id: 'run-new',
          name: 'Candidate Run',
          status: 'COMPLETE',
          groups: [],
          total_vusers: 20,
          duration: '5m',
          created_at: '2026-05-15T10:00:00Z',
          start_time: '2026-05-15T10:00:00Z',
          application_id: 'app-1',
          release_id: 'rel-1',
          archive: { test_id: 'run-new', schema_version: 2, archive_path: '/tmp/new', manifest_path: '/tmp/m', created_at: '2026-05-15T10:00:00Z', completed_at: '2026-05-15T10:05:00Z', transaction_count: 600 },
        },
        {
          id: 'run-pin',
          name: 'Pinned Baseline Run',
          baseline_pinned: true,
          status: 'COMPLETE',
          groups: [],
          total_vusers: 20,
          duration: '5m',
          created_at: '2026-05-14T10:00:00Z',
          start_time: '2026-05-14T10:00:00Z',
          application_id: 'app-1',
          release_id: 'rel-1',
          archive: { test_id: 'run-pin', schema_version: 2, archive_path: '/tmp/pin', manifest_path: '/tmp/m', created_at: '2026-05-14T10:00:00Z', completed_at: '2026-05-14T10:05:00Z', transaction_count: 600 },
        },
      ],
      total: 2,
    })
    apiMock.getTestArchiveReport.mockImplementation(async (id: string) => ({
      overview: { transactions: 900, error_pct: 0, avg_response_ms: 50, p95_ms: 90, peak_tps: 50, peak_active_vusers: 20 },
      metric_populations: {
        transaction: { transactions: 600, error_pct: id === 'run-new' ? 2 : 0.5, avg_response_ms: id === 'run-new' ? 140 : 100, peak_tps: 12 },
        action: { transactions: 900, error_pct: 0, avg_response_ms: 25, peak_tps: 40 },
      },
      by_transaction: mkTxStats('Tx'),
      by_request: { RawHttp: { transactions: 900, errors: 0, error_pct: 0, avg_response_ms: 25, p95_ms: 55, peak_tps: 40 } },
      resource_peaks: { cpu_process_pct: 12 },
      manifest: { provenance: {} },
    }))
    apiMock.getTestArchiveSummaries.mockResolvedValue({
      summaries: [
        { timestamp: '2026-05-14T10:00:00Z', tps: 10, avg_response_ms: 100, p95_ms: 150, error_pct: 0 },
        { timestamp: '2026-05-14T10:00:30Z', tps: 12, avg_response_ms: 110, p95_ms: 160, error_pct: 0 },
      ],
    })
    const onOpenBaselineComparison = vi.fn()
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          onOpenBaselineComparison={onOpenBaselineComparison}
          activeApplication={{ id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '', updated_at: '' }}
        />,
      )
    })
    await flushPromises()

    const checkboxes = Array.from(container.querySelectorAll<HTMLInputElement>('tbody input[type="checkbox"]'))
    await act(async () => {
      checkboxes.forEach(cb => {
        cb.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        cb.dispatchEvent(new Event('change', { bubbles: true }))
      })
    })
    await act(async () => {
      buttonByText(container, 'Run comparison')?.click()
    })
    await flushPromises()

    expect(selectByLabel(container, 'Population')?.value).toBe('transaction')
    expect(selectByLabel(container, 'Baseline run')?.value).toBe('run-pin')
    expect(container.querySelectorAll('.results-compare-table [rowspan]')).toHaveLength(0)
    expect(container.querySelectorAll('.results-compare-table tbody tr')).toHaveLength(10)
    const showAllBtn = buttonByText(container, 'Show all 12 transactions')
    expect(showAllBtn).toBeDefined()
    await act(async () => { showAllBtn!.click() })
    expect(container.querySelectorAll('.results-compare-table tbody tr')).toHaveLength(12)

    const handoffLink = buttonByText(container, 'Open in baseline comparison') as HTMLAnchorElement | undefined
    expect(handoffLink?.tagName).toBe('A')
    expect(handoffLink?.getAttribute('href')).toContain('#/report/run-new')
    expect(handoffLink?.getAttribute('href')).toContain('compare=run-pin')
    await act(async () => {
      handoffLink?.click()
    })
    expect(onOpenBaselineComparison).toHaveBeenCalledWith('run-new', ['run-pin'])
  })

  it('loads external imports in All releases mode even when activeRelease is null', async () => {
    apiMock.listTests.mockResolvedValue({ tests: [], count: 0, limit: 1000, offset: 0 })
    apiMock.listExternalResultImports.mockResolvedValue({
      imports: [{ id: 'imp-all-rel', provider: 'k6', name: 'all-releases.json', project_id: 'project-1', application_id: 'app-1', release_id: 'rel-any', created_at: '2026-05-12T20:10:00Z', summary: { transactions: 500, error_pct: 0 } }],
      count: 1, limit: 1000, offset: 0,
    })
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
          activeRelease={null}
        />,
      )
    })
    await flushPromises()
    expect(apiMock.listExternalResultImports).toHaveBeenCalledWith(expect.objectContaining({
      project_id: 'project-1',
      application_id: 'app-1',
    }))
    expect(container.textContent).toContain('all-releases.json')
  })

  it('preserves deep-linked releaseFilter=all when async workspace scope resolves without flashing comparison errors', async () => {
    const onQueryChange = vi.fn()
    vi.useFakeTimers()
    try {
      await act(async () => {
        root.render(
          <ResultsPage
            testStatuses={{}}
            onSelectTest={vi.fn()}
            query="compare=run-a,run-b&inspect=local%3Arun-a&releaseFilter=all"
            onQueryChange={onQueryChange}
            activeApplication={undefined}
            activeRelease={undefined}
          />,
        )
      })
      expect(container.textContent).not.toContain('Selected comparison runs are no longer available')

      // Commit 2: activeApplication resolves before activeRelease (ApplicationProvider two-step hydration).
      await act(async () => {
        root.render(
          <ResultsPage
            testStatuses={{}}
            onSelectTest={vi.fn()}
            query="compare=run-a,run-b&inspect=local%3Arun-a&releaseFilter=all"
            onQueryChange={onQueryChange}
            activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
            activeRelease={undefined}
          />,
        )
      })
      await flushPromises()
      expect(selectByLabel(container, 'Associated release')?.value).toBe('all')

      // Commit 3: activeRelease resolves asynchronously without clobbering releaseFilter=all, inspect, or compare.
      await act(async () => {
        root.render(
          <ResultsPage
            testStatuses={{}}
            onSelectTest={vi.fn()}
            query="compare=run-a,run-b&inspect=local%3Arun-a&releaseFilter=all"
            onQueryChange={onQueryChange}
            activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '2026-05-01T00:00:00Z', updated_at: '2026-05-01T00:00:00Z' }}
            activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '2026-05-02T00:00:00Z', updated_at: '2026-05-02T00:00:00Z' }}
          />,
        )
      })
      await flushPromises()
      expect(selectByLabel(container, 'Associated release')?.value).toBe('all')
      expect(container.querySelector('[data-testid="results-right-rail"]')?.textContent).toContain('iPhone Checkout')
      expect(container.textContent).not.toContain('Selected comparison runs are no longer available')
      expect(apiMock.getTestArchiveReport).toHaveBeenCalledTimes(3)

      // Background poll on URL-hydrated ?compare= (no comparisonTestSnapshots) must not re-fetch comparison reports.
      apiMock.getTestArchiveReport.mockClear()
      apiMock.getTestArchiveSummaries.mockClear()
      await act(async () => {
        vi.advanceTimersByTime(10_000)
        await Promise.resolve()
        await Promise.resolve()
      })
      expect(apiMock.getTestArchiveReport).not.toHaveBeenCalled()
      expect(apiMock.getTestArchiveSummaries).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
  })

  it('supports SLA misses comparison metric across whole-run and action-filtered summaries', () => {
    expect(COMPARISON_CHART_METRICS.some(m => m.id === 'sla_misses' && m.label === 'SLA misses')).toBe(true)
    expect(comparisonChartYAxisLabel(getComparisonChartMetricConfig('sla_misses'))).toBe('SLA misses (%)')
    const summary = {
      sla_eligible: 50,
      sla_missed: 5,
      transactions: {
        Checkout: { name: 'Checkout', count: 20, errors: 0, avg_ms: 100, sla_eligible: 20, sla_missed: 4 },
        Empty: { name: 'Empty', count: 0, errors: 0, avg_ms: 0, sla_eligible: 0, sla_missed: 0 },
      },
    } as never
    expect(comparisonChartMetricValue(summary, 'sla_misses')).toBe(10)
    expect(comparisonChartMetricValue(summary, 'sla_misses', 'Checkout')).toBe(20)
    expect(comparisonChartMetricValue(summary, 'sla_misses', 'Empty')).toBeUndefined()
    expect(comparisonChartMetricValue({
      sla_eligible: 50,
      sla_missed: 5,
      transactions: {
        Checkout: { name: 'Checkout', count: 20, errors: 0, avg_ms: 100 },
      },
    } as never, 'sla_misses', 'Checkout')).toBeUndefined()

    expect(
      comparisonTableSlaMissPct(
        undefined,
        [
          {
            timestamp: '2026-05-14T10:00:00Z',
            test_id: 'r1',
            test_name: 'R1',
            active_vusers: 2,
            tps: 10,
            avg_response_ms: 100,
            error_pct: 0,
            total_transactions: 20,
            total_errors: 0,
            p50_ms: 90,
            p90_ms: 110,
            p95_ms: 120,
            p99_ms: 130,
            sla_eligible: 50,
            sla_missed: 25,
            transactions: {
              Browse: { name: 'Browse', tps: 5, count: 10, errors: 0, avg_ms: 80 },
            },
          },
        ],
        'Browse',
        true,
      ),
    ).toBeUndefined()
    expect(
      comparisonTableSlaMissPct(
        undefined,
        [
          {
            timestamp: '2026-05-14T10:00:00Z',
            test_id: 'r1',
            test_name: 'R1',
            active_vusers: 2,
            tps: 10,
            avg_response_ms: 100,
            error_pct: 0,
            total_transactions: 20,
            total_errors: 0,
            p50_ms: 90,
            p90_ms: 110,
            p95_ms: 120,
            p99_ms: 130,
            sla_eligible: 20,
            sla_missed: 4,
          },
        ],
        'Checkout',
        true,
      ),
    ).toBe(20)
  })

  it('uses theme-safe CSS custom property strokes across all ten comparison slots and gates Archive retention help link to admins', () => {
    const strokes = Array.from({ length: 10 }, (_, idx) => comparisonRunColor(idx))
    expect(strokes).toEqual([
      'var(--chart-1)',
      'var(--chart-2)',
      'var(--chart-3)',
      'var(--chart-4)',
      'var(--chart-5)',
      'var(--chart-6)',
      'var(--chart-7)',
      'var(--chart-8)',
      'var(--accent)',
      'var(--info)',
    ])
    expect(strokes.some(stroke => stroke.startsWith('#'))).toBe(false)

    const viewerHelp = getResultsHelpTopic(null, { canOpenAdminSettingsPage: false })
    const adminHelp = getResultsHelpTopic(null, { canOpenAdminSettingsPage: true })
    expect(viewerHelp.relatedLinks?.map(link => link.label)).toEqual(
      expect.arrayContaining(['Release trends', 'Command Center', 'Test schedules', 'Archive retention']),
    )
    expect(viewerHelp.relatedLinks?.find(link => link.label === 'Archive retention')?.allowed).toBe(false)
    expect(adminHelp.relatedLinks?.find(link => link.label === 'Archive retention')?.allowed).toBe(true)
    expect(getResultsHelpTopic('compare-baseline').title).toContain('Baseline run')
    expect(getResultsHelpTopic('compare-population').title).toContain('population')
    expect(getResultsHelpTopic('compare-summary-curves').title).toBe('Archived summary curves')
  })

  it('keeps filters collapsed across async release hydration, filters pinned baselines, surfaces active runs pill, and executes RowActions with rail collapsed', async () => {
    apiMock.pinComparisonBaseline.mockResolvedValue(undefined)
    apiMock.listTests.mockResolvedValue({
      tests: [
        {
          id: 'run-pinned',
          name: 'Golden Baseline',
          baseline_pinned: true,
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 10,
          duration: '5m',
          created_at: '2026-05-12T18:00:00Z',
          ended_at: '2026-05-12T18:05:00Z',
          archive: { transaction_count: 500 },
        },
        {
          id: 'run-candidate',
          name: 'Release Candidate',
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 15,
          duration: '5m',
          created_at: '2026-05-12T19:00:00Z',
          ended_at: '2026-05-12T19:05:00Z',
          archive: { transaction_count: 600 },
        },
      ],
      total: 2,
    })
    apiMock.listExternalResultImports.mockResolvedValue({ imports: [], count: 0, limit: 50, offset: 0 })
    const onOpenCommandCenter = vi.fn()
    const onOpenBaselineComparison = vi.fn()
    const onQueryChange = vi.fn()

    // Initial mount with activeRelease undefined (simulating async ApplicationProvider hydration).
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{ 'live-run-1': 'RUNNING' }}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={onOpenCommandCenter}
          onOpenBaselineComparison={onOpenBaselineComparison}
          onQueryChange={onQueryChange}
          currentHash="#/results?projectId=project-1&applicationId=app-1&releaseId=rel-1"
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '', updated_at: '' }}
          activeRelease={undefined}
        />,
      )
    })
    // Hydrate activeRelease on second commit: filter fields must stay collapsed!
    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{ 'live-run-1': 'RUNNING' }}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={onOpenCommandCenter}
          onOpenBaselineComparison={onOpenBaselineComparison}
          onQueryChange={onQueryChange}
          currentHash="#/results?projectId=project-1&applicationId=app-1&releaseId=rel-1"
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '', updated_at: '' }}
        />,
      )
    })
    await flushPromises()

    expect((container.querySelector('.ux-library-filter-fields') as HTMLElement).hidden).toBe(true)
    expect(container.querySelector('[aria-label="About elapsed lifecycle time"]')).not.toBeNull()

    const activePill = container.querySelector<HTMLAnchorElement>('.results-active-runs-pill')
    expect(activePill?.textContent).toBe('1 active run in Command Center')
    expect(activePill?.getAttribute('href')).toBe('#/command-center?projectId=project-1&applicationId=app-1&releaseId=rel-1')
    await act(async () => { activePill?.click() })
    expect(onOpenCommandCenter).toHaveBeenCalledWith('live-run-1')

    // Filter by Pinned baselines
    const baselineSelect = selectByLabel(container, 'Baseline')!
    expect(baselineSelect).toBeTruthy()
    await changeSelect(baselineSelect, 'pinned')
    await flushPromises()
    expect(container.querySelectorAll('.library-source-table tbody tr')).toHaveLength(1)
    expect(container.textContent).toContain('Golden Baseline')
    expect(onQueryChange).toHaveBeenCalledWith(expect.stringContaining('baseline=pinned'))
    await changeSelect(baselineSelect, 'all')
    await flushPromises()
    expect(container.querySelectorAll('.library-source-table tbody tr')).toHaveLength(2)

    // Collapse companion rail and execute secondary actions via RowActions
    const collapseRailBtn = container.querySelector<HTMLButtonElement>('[data-testid="results-right-rail"] button[aria-label*="Collapse"]')
    if (collapseRailBtn) {
      await act(async () => { collapseRailBtn.click() })
    }
    const candidateRow = sourceRowNamed(container, 'Release Candidate')
    const moreToggle = candidateRow.querySelector<HTMLButtonElement>('.ux-row-actions-toggle')!
    await act(async () => { moreToggle.click() })
    const portalMenu = document.body.querySelector('.ux-row-actions-menu:not([hidden])') as HTMLElement
    expect(portalMenu).toBeTruthy()
    await act(async () => {
      buttonByText(portalMenu, 'Compare against baseline')?.click()
    })
    expect(onOpenBaselineComparison).toHaveBeenCalledWith('run-candidate', ['run-pinned'])

    await act(async () => { moreToggle.click() })
    const reopenedMenu = document.body.querySelector('.ux-row-actions-menu:not([hidden])') as HTMLElement
    await act(async () => {
      buttonByText(reopenedMenu, 'Pin baseline')?.click()
    })
    expect(apiMock.pinComparisonBaseline).toHaveBeenCalledWith('run-candidate')
  })

  it('renders multi-select Comparison selection summary in Details, docks comparison inside .workspace-companion-layout, and orders multi-baseline handoff', async () => {
    apiMock.listTests.mockResolvedValue({
      tests: [
        {
          id: 'run-1',
          name: 'Oldest Run',
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 10,
          duration: '5m',
          start_time: '2026-05-10T10:00:00Z',
          created_at: '2026-05-10T10:00:00Z',
          archive: { transaction_count: 100 },
        },
        {
          id: 'run-2',
          name: 'Chosen Baseline',
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 10,
          duration: '5m',
          start_time: '2026-05-11T10:00:00Z',
          created_at: '2026-05-11T10:00:00Z',
          archive: { transaction_count: 100 },
        },
        {
          id: 'run-3',
          name: 'Newest Candidate',
          status: 'COMPLETE',
          application_id: 'app-1',
          release_id: 'rel-1',
          total_vusers: 10,
          duration: '5m',
          start_time: '2026-05-12T10:00:00Z',
          created_at: '2026-05-12T10:00:00Z',
          archive: { transaction_count: 100 },
        },
      ],
      total: 3,
    })
    apiMock.listExternalResultImports.mockResolvedValue({ imports: [], count: 0, limit: 50, offset: 0 })
    const onOpenBaselineComparison = vi.fn()

    await act(async () => {
      root.render(
        <ResultsPage
          testStatuses={{}}
          onSelectTest={vi.fn()}
          onOpenBaselineComparison={onOpenBaselineComparison}
          activeApplication={{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'rel-1', application_id: 'app-1', project_id: 'project-1', name: 'Sprint 24', created_at: '', updated_at: '' }}
        />,
      )
    })
    await flushPromises()

    const checkboxes = Array.from(container.querySelectorAll<HTMLInputElement>('tbody input[type="checkbox"]'))
    await act(async () => {
      checkboxes.forEach(cb => {
        cb.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        cb.dispatchEvent(new Event('change', { bubbles: true }))
      })
    })

    // With 3 runs selected and no row inspected, Details shows Comparison selection (3 runs)
    const selectionSummary = container.querySelector('[data-testid="results-selection-summary"]') as HTMLElement
    expect(selectionSummary).not.toBeNull()
    expect(selectionSummary.textContent).toContain('Comparison selection (3 runs)')
    expect(container.textContent).not.toContain('Select a run to inspect')

    // Click Compare selected directly from the companion rail
    await act(async () => {
      buttonByText(selectionSummary, 'Compare selected')?.click()
    })
    await flushPromises()

    // Comparison card lives inside .results-library-panel inside .workspace-companion-layout
    const compareCard = container.querySelector('.workspace-companion-layout .results-library-panel .results-compare-card') as HTMLElement
    expect(compareCard).not.toBeNull()
    expect(buttonByText(container, 'Comparison (3)')?.getAttribute('aria-pressed')).toBe('true')
    expect((container.querySelector('.results-history-view') as HTMLElement).hidden).toBe(true)

    // Choose run-2 as baseline: handoff targets newest non-baseline (run-3) with baselineIds starting with run-2 then run-1
    await changeSelect(selectByLabel(compareCard, 'Baseline run')!, 'run-2')
    const handoffLink = Array.from(compareCard.querySelectorAll<HTMLAnchorElement>('a')).find(link => link.textContent?.includes('Open in baseline comparison'))!
    expect(handoffLink.getAttribute('href')).toContain('#/report/run-3')
    expect(handoffLink.getAttribute('href')).toContain('compare=run-2%2Crun-1')
    await act(async () => { handoffLink.click() })
    expect(onOpenBaselineComparison).toHaveBeenCalledWith('run-3', ['run-2', 'run-1'])

    // Toggle SegmentedControl back to Run history without losing comparison
    await act(async () => {
      buttonByText(container, 'Run history')?.click()
    })
    expect((container.querySelector('.results-history-view') as HTMLElement).hidden).toBe(false)
    expect(container.querySelector('.results-compare-card')).toBeNull()
    expect(buttonByText(container, 'Comparison (3)')).toBeDefined()
  })
})

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
  })
}

function sourceRowNamed(container: HTMLElement, text: string) {
  const row = Array.from(container.querySelectorAll('.library-source-table tbody tr')).find(row => row.textContent?.includes(text))
  expect(row).toBeTruthy()
  return row as HTMLTableRowElement
}

function buttonInRow(row: HTMLTableRowElement, label: string) {
  return Array.from(row.querySelectorAll('button, a')).find(button => button.textContent?.trim() === label) as HTMLButtonElement | undefined
}

function buttonByText(container: HTMLElement, label: string) {
  return Array.from(container.querySelectorAll('button, a')).find(button => button.textContent?.trim() === label) as HTMLButtonElement | undefined
}

function inputByPlaceholder(container: HTMLElement, placeholder: string) {
  const input = container.querySelector<HTMLInputElement>(`input[placeholder="${placeholder}"]`)
  expect(input).toBeTruthy()
  return input as HTMLInputElement
}

function selectByLabel(container: HTMLElement, labelText: string) {
  const label = Array.from(container.querySelectorAll('label')).find(label => label.querySelector('span')?.textContent === labelText)
  return label?.querySelector('select') as HTMLSelectElement | null
}

async function changeInput(input: HTMLInputElement, value: string) {
  await act(async () => {
    const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    valueSetter?.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
    input.dispatchEvent(new Event('change', { bubbles: true }))
  })
}

async function changeSelect(select: HTMLSelectElement, value: string) {
  await act(async () => {
    select.value = value
    select.dispatchEvent(new Event('change', { bubbles: true }))
  })
}
