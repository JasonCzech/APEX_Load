// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport, TestSummary } from '../../types'
import { anatomyOf, requestRow, transaction } from './__fixtures__/anatomyDiff'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const { freeze, request } = vi.hoisted(() => ({ freeze: vi.fn(), request: vi.fn() }))
vi.mock('../browserPanelInputs', () => ({ freezeBrowserPanelDefinition: freeze }))
vi.mock('../../hooks/apiClient', async importOriginal => ({ ...(await importOriginal<typeof import('../../hooks/apiClient')>()), request }))
const api = vi.hoisted(() => ({
  candidates: vi.fn(async () => ({ runs: [], total: 0, suggested_baseline: null })),
  saved: vi.fn(async () => ({ comparisons: [{ id: 'cmp-1', created_at: '2026-10-08T10:00:00Z', verdict: 'not_evaluated', baselines: [{ id: 'run-a', name: 'Baseline (R2026.09)' }] }] })),
  policy: vi.fn(async () => ({})),
  snapshot: vi.fn(),
  evaluate: vi.fn(),
  savePolicy: vi.fn(),
  download: vi.fn(),
}))
vi.mock('./model', async importOriginal => ({ ...(await importOriginal<typeof import('./model')>()), comparisonApi: api }))

import BaselineComparisonWorkspace from './BaselineComparisonWorkspace'

describe('BaselineComparisonWorkspace saved assessments', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} unobserve() {} })
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.unstubAllGlobals()
  })

  it('lists saved comparisons for the run and opens one', async () => {
    const onSnapshot = vi.fn()
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} onSnapshot={onSnapshot} />))
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    const saved = container.querySelector('[aria-label="Saved assessments"]')
    expect(saved?.textContent).toContain('Not evaluated')
    expect(saved?.textContent).toContain('Baseline (R2026.09)')
    expect(saved?.textContent).not.toContain('not_evaluated')
    await act(async () => saved!.querySelector('button')!.click())
    expect(onSnapshot).toHaveBeenCalledWith('cmp-1')
  })

  it('names each baseline once and tags its findings and setup rows by number', async () => {
    const run = (id: string, release: string, name: string) => ({ id, name, release_id: id, release_name: release, scenario_id: 's', status: 'COMPLETE', vusers: 4, peak_vusers: 4, pinned: true, archive_available: true })
    const a = run('run-a', 'R2026.10 (Peak readiness)', 'Peak Hour — Baseline rerun (R2026.10-rc1)')
    const b = run('run-c', 'R2026.09', 'Peak Hour — Baseline')
    api.snapshot.mockResolvedValue({
      id: 'cmp-1', project_id: 'p', created_at: '2026-10-08T10:00:00Z', rule_version: 'v1', current: { ...run('run-b', 'R2026.11', 'Candidate'), app_version: '4.2.0', app_build: '120' }, baselines: [a, { ...b, app_build: '112' }],
      request: { baseline_ids: ['run-a', 'run-c'] }, policy: {}, transactions: [], resources: [], warnings: [],
      setup: [{ baseline_id: 'run-c', field: 'Environment', current: 'perf', baseline: 'unverified', status: 'unverified' }],
      findings: [{ baseline_id: 'run-a', row_id: 'tx/1', category: 'latency', metric: 'successful P95', message: 'Checkout: successful P95 +1,302 ms (+323.8%)', status: 'changed' }],
      verdict: { status: 'not_evaluated', evaluated: 0, unavailable: 1, metrics: [], evidence: [] },
    })
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} comparisonId="cmp-1" onSnapshot={vi.fn()} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    const findings = container.querySelector('[aria-label="Comparison findings"]')!
    const key = findings.querySelector('[aria-label="Baselines compared"]')!
    expect(key.textContent).toContain('Baseline 1 R2026.10 (Peak readiness) · Peak Hour — Baseline rerun (R2026.10-rc1)')
    expect(key.textContent).toContain('Baseline 2 R2026.09 · Peak Hour — Baseline · app build 112')
    expect(key.textContent).toContain('Current R2026.11 · Candidate · app 4.2.0 (120)')
    const card = findings.querySelector('.bc-finding')!
    expect(card.textContent).toContain('Baseline 1 · View evidence')
    expect(card.textContent).not.toContain('Peak Hour')
    expect(card.querySelector('.bc-baseline-tag')?.getAttribute('title')).toBe('R2026.10 (Peak readiness) · Peak Hour — Baseline rerun (R2026.10-rc1)')
  })

  it('opens a device finding on its row, whatever view is selected, and says why no device check ran', async () => {
    const run = (id: string, name: string) => ({ id, name, release_id: id, release_name: 'R1', scenario_id: 's', status: 'COMPLETE', vusers: 1, peak_vusers: 1, pinned: true, archive_available: true })
    const step = (p90: number) => ({ samples: 40, successes: 40, p90, available_statistics: ['p90'], device: { device: 'pixel-7', step: 'Login', ui_p90_ms: p90, ui_samples: 40 } })
    api.snapshot.mockResolvedValue({
      id: 'cmp-1', project_id: 'p', created_at: '2026-10-08T10:00:00Z', rule_version: 'v1', current: run('run-b', 'Candidate'), baselines: [run('run-a', 'Baseline'), run('run-c', 'No devices')],
      request: { baseline_ids: ['run-a', 'run-c'], regression_metrics: ['device_ui_p90'] }, policy: {}, resources: [], warnings: [], setup: [],
      transactions: [{ id: 'tx/0', name: 'Checkout', group: 'web', source: 'transaction', unit: 'ms', baselines: { 'run-a': { qualification: ['No matching stable observed load'], approximate: false } } }],
      devices: [{ id: 'device/1', name: 'Login', group: 'devices', device: 'pixel-7', source: 'device', unit: 'ms', current: step(800), baselines: { 'run-a': { measurement: step(600), delta: 200, qualification: ['Fewer than 100 device UI samples'], approximate: false } } }],
      findings: [{ baseline_id: 'run-a', row_id: 'device/1', category: 'device', metric: 'device UI P90', message: 'pixel-7 / Login: device UI P90 +200 ms', status: 'unverified' }],
      verdict: { status: 'not_evaluated', evaluated: 0, unavailable: 2, metrics: ['device_ui_p90'], evidence: [
        { row_id: 'device/1', baseline_id: 'run-a', metric: 'device_ui_p90', status: 'not_evaluated', reason: 'Too few samples: 40 and 40 device UI times (100 needed on each side)' },
        { row_id: '', baseline_id: 'run-c', metric: 'device_ui_p90', status: 'not_evaluated', reason: 'No selected device step is in both runs with a UI time to compare: the baseline has no device observer rows' },
      ] },
    })
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} comparisonId="cmp-1" onSnapshot={vi.fn()} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    // Only a device metric was asked for: the reasons and the advice are about device steps, not transactions.
    const why = container.querySelector('.bc-verdict-blockers')!.textContent!
    expect(why).toContain('Device steps: Fewer than 100 device UI samples (1 row).')
    expect(why).toContain('device ui p90 against No devices: No selected device step is in both runs')
    expect(why).toContain('100 UI times')
    expect(why).not.toContain('No matching stable observed load')
    expect(why).not.toContain('100 successful samples')

    const scrolled = vi.fn()
    Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', { configurable: true, value: scrolled })
    const setup = [...container.querySelectorAll('[aria-label="Comparison views"] button, [aria-label="Comparison views"] [role="radio"]')].find(item => item.textContent?.includes('Setup differences')) as HTMLElement
    await act(async () => setup.click())
    expect(container.querySelector('[aria-label="transactions comparison table"]')).toBeNull()
    await act(async () => container.querySelector<HTMLButtonElement>('.bc-finding')!.click())
    expect(document.activeElement?.id).toBe('bc-device-row-device-1')
    expect(document.activeElement?.textContent).toContain('pixel-7')
    expect(scrolled).toHaveBeenCalled()
    delete (HTMLElement.prototype as { scrollIntoView?: unknown }).scrollIntoView
  })

  it('explains a verdict that some checks hold back', async () => {
    const run = (id: string, name: string) => ({ id, name, release_id: id, release_name: 'R1', scenario_id: 's', status: 'COMPLETE', vusers: 1, peak_vusers: 1, pinned: true, archive_available: true })
    const step = (p90: number) => ({ samples: 40, successes: 40, p90, available_statistics: ['p90'], device: { device: 'pixel-7', step: 'Login', ui_p90_ms: p90, ui_samples: 40 } })
    api.snapshot.mockResolvedValue({
      id: 'cmp-1', project_id: 'p', created_at: '2026-10-08T10:00:00Z', rule_version: 'v1', current: run('run-b', 'Candidate'), baselines: [run('run-a', 'Baseline'), run('run-c', 'No devices')],
      request: { baseline_ids: ['run-a', 'run-c'], regression_metrics: ['successful_p95', 'device_ui_p90'] }, policy: {}, resources: [], warnings: [], setup: [],
      transactions: [{ id: 'tx/0', name: 'Checkout', group: 'web', source: 'transaction', unit: 'ms', baselines: { 'run-a': { qualification: ['No matching stable observed load'], approximate: false } } }],
      devices: [{ id: 'device/1', name: 'Login', group: 'devices', device: 'pixel-7', source: 'device', unit: 'ms', current: step(800), baselines: { 'run-a': { measurement: step(600), delta: 200, qualification: ['Fewer than 100 device UI samples'], approximate: false } } }],
      findings: [{ baseline_id: 'run-a', row_id: 'device/1', category: 'device', metric: 'device UI P90', message: 'pixel-7 / Login: device UI P90 +200 ms', status: 'unverified' }],
      verdict: { status: 'not_evaluated', evaluated: 3, unavailable: 2, metrics: ['successful_p95', 'device_ui_p90'], evidence: [
        { row_id: 'device/1', baseline_id: 'run-a', metric: 'device_ui_p90', status: 'not_evaluated', reason: 'Too few samples: 40 and 40 device UI times (100 needed on each side)' },
        { row_id: '', baseline_id: 'run-c', metric: 'device_ui_p90', status: 'not_evaluated', reason: 'No selected device step is in both runs with a UI time to compare: the baseline has no device observer rows' },
      ] },
    })
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} comparisonId="cmp-1" onSnapshot={vi.fn()} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    const why = container.querySelector('.bc-verdict-blockers')!.textContent!
    expect(why).toContain('Some acceptance checks could not be evaluated')
    expect(why).toContain('device ui p90 against No devices')
  })

  it('saves a frozen query_version 5 comparison panel with selection receipt and policy pins', async () => {
    const run = (id: string, release: string, name: string) => ({ id, name, release_id: id, release_name: release, scenario_id: 's', status: 'COMPLETE', vusers: 4, peak_vusers: 4, pinned: true, archive_available: true })
    api.snapshot.mockResolvedValue({
      id: 'cmp-1', project_id: 'p', created_at: '2026-10-08T10:00:00Z', rule_version: 'v1', current: run('run-b', 'R2026.11', 'Candidate'), baselines: [run('run-a', 'R2026.10', 'Baseline')],
      request: { baseline_ids: ['run-a'], windows: { 'run-b': { start_seconds: 10, end_seconds: 70 } } }, policy: {}, transactions: [], resources: [], warnings: [],
      browser_documents: [{ baseline_id: 'run-a', metric: 'fcp', unit: 'ms', frame_scope: 'main_frame', lifecycle_phase: 'navigation', engine: 'chromium', device_profile: 'desktop', comparable: true, current_final: 10, baseline_final: 10 }],
      setup: [], findings: [], verdict: { status: 'passed', evaluated: 1, unavailable: 0, metrics: [], evidence: [] },
    })
    const pinnedInputs = {
      version: 2,
      query_sha256: 'a'.repeat(64),
      selection_receipt_sha256: 'b'.repeat(64),
      policy_pins: [{ kind: 'browser_policy', id: 'pol-1', revision: 1, sha256: 'c'.repeat(64) }],
      current: {
        run_id: 'run-b',
        manifest_sha256: 'd'.repeat(64),
        tuple_ids: ['e'.repeat(64)],
        policy_pins: [{ kind: 'browser_policy', id: 'pol-1', revision: 1, sha256: 'c'.repeat(64) }],
      },
      baseline: { run_id: 'run-a', manifest_sha256: 'f'.repeat(64), tuple_ids: ['e'.repeat(64)] },
    }
    freeze.mockImplementation(async (_runId, draft) => {
      draft.tabs[0].panels[0].query.browser_inputs = pinnedInputs
      return draft
    })
    request.mockResolvedValue({
      id: 'panel-1',
      project_id: 'p',
      name: 'Candidate browser comparison',
      revision: 1,
      tabs: [{ id: 'main', title: 'Main', panels: [{ id: 'browser-comparison', title: 'Candidate browser comparison', kind: 'line', x: 0, y: 0, w: 24, h: 8, query: { query_version: 5, browser_inputs: pinnedInputs } }] }],
    })
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} comparisonId="cmp-1" onSnapshot={vi.fn()} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    const saveButton = [...container.querySelectorAll('button')].find(btn => btn.textContent === 'Save to panel')!
    expect(saveButton).toBeTruthy()
    await act(async () => saveButton.click())
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    expect(freeze).toHaveBeenCalledWith('run-b', expect.objectContaining({
      tabs: [expect.objectContaining({
        panels: [expect.objectContaining({
          query: expect.objectContaining({
            query_version: 5,
            metric: 'document_fcp',
            comparison_run_id: 'run-a',
            start_seconds: 10,
            end_seconds: 70,
          }),
        })],
      })],
    }))
    expect(request).toHaveBeenCalledWith('/monitoring/dashboard-definitions', expect.objectContaining({ method: 'POST' }))
    expect(container.textContent).toContain('Saved panel: panel-1 (revision 1)')
    expect(container.textContent).toContain(`selection receipt ${'b'.repeat(64)}`)
  })

  it('loads the baseline time anatomy once when a transaction opens, reusing the page report for the current run', async () => {
    const run = (id: string, name: string) => ({ id, name, release_id: id, release_name: 'R1', scenario_id: 's', status: 'COMPLETE', vusers: 4, peak_vusers: 4, pinned: true, archive_available: true })
    const tx = { id: 'tx/0', name: 'Login', group: 'g', source: 'transaction', unit: 'ms', current: { samples: 10, p95: 20 }, baselines: { 'run-a': { measurement: { samples: 10, p95: 10 }, qualification: [], approximate: false } } }
    api.snapshot.mockResolvedValue({
      id: 'cmp-1', project_id: 'p', created_at: '2026-10-08T10:00:00Z', rule_version: 'v1', current: run('run-b', 'Candidate'), baselines: [run('run-a', 'Baseline')],
      request: { baseline_ids: ['run-a'], population: 'transaction' }, policy: {}, transactions: [tx], resources: [], warnings: [], setup: [], findings: [],
      verdict: { status: 'not_evaluated', evaluated: 0, unavailable: 0, metrics: [], evidence: [] },
    })
    const anatomy = (server: number) => anatomyOf([transaction('Login', [requestRow(1, 'POST /login', { server })], { server })])
    request.mockReset()
    request.mockImplementation(async (path: string) => {
      if (path.startsWith('/tests/run-a/archive/report')) return { manifest: { test_id: 'run-a' }, time_anatomy: anatomy(100) }
      throw new Error(`unexpected ${path}`)
    })
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    const seeds = [{ manifest: { test_id: 'run-b' }, time_anatomy: anatomy(150) } as unknown as RunArchiveReport]
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} comparisonId="cmp-1" reportSeeds={seeds} onSnapshot={vi.fn()} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    expect(request).not.toHaveBeenCalled()
    const open = async () => {
      await act(async () => (container.querySelector('.bc-matrix tbody th[scope="row"] button') as HTMLButtonElement).click())
      for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    }
    await open()
    const dialog = document.querySelector('[role="dialog"]')!
    expect(dialog.textContent).toContain('Time anatomy diff')
    expect(dialog.textContent).toContain('Mean +50.0 ms: 100% server')
    expect(request).toHaveBeenCalledTimes(1)
    expect(request.mock.calls[0][0]).toBe('/tests/run-a/archive/report?include_release_trend=false')
    await act(async () => ([...dialog.querySelectorAll('button')].find(b => b.textContent === 'Close details') as HTMLButtonElement).click())
    await open()
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Mean +50.0 ms')
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('retries a failed baseline time anatomy from the details without closing them', async () => {
    const run = (id: string, name: string) => ({ id, name, release_id: id, release_name: 'R1', scenario_id: 's', status: 'COMPLETE', vusers: 4, peak_vusers: 4, pinned: true, archive_available: true })
    const tx = { id: 'tx/0', name: 'Login', group: 'g', source: 'transaction', unit: 'ms', current: { samples: 10, p95: 20 }, baselines: { 'run-a': { measurement: { samples: 10, p95: 10 }, qualification: [], approximate: false } } }
    api.snapshot.mockResolvedValue({
      id: 'cmp-1', project_id: 'p', created_at: '2026-10-08T10:00:00Z', rule_version: 'v1', current: run('run-b', 'Candidate'), baselines: [run('run-a', 'Baseline')],
      request: { baseline_ids: ['run-a'], population: 'transaction' }, policy: {}, transactions: [tx], resources: [], warnings: [], setup: [], findings: [],
      verdict: { status: 'not_evaluated', evaluated: 0, unavailable: 0, metrics: [], evidence: [] },
    })
    const anatomy = (server: number) => anatomyOf([transaction('Login', [requestRow(1, 'POST /login', { server })], { server })])
    request.mockReset()
    let calls = 0
    request.mockImplementation(async (path: string) => {
      if (!path.startsWith('/tests/run-a/archive/report')) throw new Error(`unexpected ${path}`)
      calls++
      if (calls === 1) throw new Error('Service unavailable')
      return { manifest: { test_id: 'run-a' }, time_anatomy: anatomy(100) }
    })
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    const seeds = [{ manifest: { test_id: 'run-b' }, time_anatomy: anatomy(150) } as unknown as RunArchiveReport]
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} comparisonId="cmp-1" reportSeeds={seeds} onSnapshot={vi.fn()} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    await act(async () => (container.querySelector('.bc-matrix tbody th[scope="row"] button') as HTMLButtonElement).click())
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    const dialog = document.querySelector('[role="dialog"]')!
    expect(dialog.querySelector('.bc-anatomy [role="alert"]')?.textContent).toContain('Baseline: Service unavailable')
    await act(async () => (dialog.querySelector('.bc-anatomy [role="alert"] button') as HTMLButtonElement).click())
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    expect(request).toHaveBeenCalledTimes(2)
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Mean +50.0 ms')
  })

  it('pins and selects an unpinned completed run inline and marks virtualized tables off pagination', async () => {
    request.mockReset()
    request.mockImplementation(async (path: string, init?: { method?: string }) => {
      if (path.startsWith('/tests?') && !init?.method) {
        return {
          tests: [
            { id: 'run-unpinned', name: 'Older Archived Run', status: 'COMPLETED', project_id: 'p', application_id: 'a', archive: { test_id: 'run-unpinned' }, created_at: '2026-10-01T00:00:00Z' },
          ],
        }
      }
      if (path === '/tests/run-unpinned/comparison-baseline/pin' && init?.method === 'POST') {
        return { id: 'run-unpinned', baseline_pinned: true }
      }
      return {}
    })
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETED', project_id: 'p', application_id: 'a', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} canEditPolicy onSnapshot={vi.fn()} />))
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    const pinDetails = container.querySelector<HTMLDetailsElement>('.bc-pin-unpinned')!
    expect(pinDetails).toBeTruthy()
    pinDetails.open = true
    await act(async () => { pinDetails.dispatchEvent(new Event('toggle')) })
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    const pinBtn = Array.from(pinDetails.querySelectorAll('button')).find(btn => btn.textContent === 'Pin & select')!
    expect(pinBtn).toBeTruthy()
    await act(async () => pinBtn.click())
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    expect(request).toHaveBeenCalledWith('/tests/run-unpinned/comparison-baseline/pin', expect.objectContaining({ method: 'POST' }))
    expect(container.querySelector('[aria-label="Selected baselines"]')?.textContent).toContain('run-unpinned')
  })

  it('sets data-table-pagination="off" on comparison and setup tables', async () => {
    const run = (id: string, name: string) => ({ id, name, release_id: id, release_name: 'R1', scenario_id: 's', status: 'COMPLETE', vusers: 4, peak_vusers: 4, pinned: true, archive_available: true })
    const tx = { id: 'tx/0', name: 'Login', group: 'g', source: 'transaction', unit: 'ms', current: { samples: 10, p95: 20 }, baselines: { 'run-a': { measurement: { samples: 10, p95: 10 }, qualification: [], approximate: false } } }
    api.snapshot.mockResolvedValue({
      id: 'cmp-1', project_id: 'p', created_at: '2026-10-08T10:00:00Z', rule_version: 'v1', current: run('run-b', 'Candidate'), baselines: [run('run-a', 'Baseline')],
      request: { baseline_ids: ['run-a'], population: 'transaction' }, policy: {}, transactions: [tx], resources: [], warnings: [], setup: [], findings: [],
      verdict: { status: 'not_evaluated', evaluated: 0, unavailable: 0, metrics: [], evidence: [] },
    })
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} comparisonId="cmp-1" onSnapshot={vi.fn()} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    expect(container.querySelector('.bc-matrix table')?.getAttribute('data-table-pagination')).toBe('off')
    const setupBtn = Array.from(container.querySelectorAll('.bc-views button')).find(btn => btn.textContent === 'Setup differences') as HTMLButtonElement
    await act(async () => setupBtn.click())
    expect(container.querySelector('.bc-table-scroll table')?.getAttribute('data-table-pagination')).toBe('off')
  })

  it('clears baseline selection when initialBaseline is cleared without re-suggesting a baseline', async () => {
    const test = { id: 'run-b', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} initialBaseline="run-a" onSnapshot={vi.fn()} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    expect(container.querySelector('[aria-label="Selected baselines"]')?.textContent).toContain('run-a')

    await act(async () => root.render(<BaselineComparisonWorkspace test={test} initialBaseline="" onSnapshot={vi.fn()} />))
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    expect(container.querySelector('[aria-label="Selected baselines"]')?.textContent).toBe('0/5 baselines')
  })

  it('retains up to 5 baselines when onSnapshot sets comparisonId, aborts pending apply on clear, and resets on bare ?compare= switch', async () => {
    const run = (id: string, name: string) => ({ id, name, release_id: id, release_name: 'R1', scenario_id: 's', status: 'COMPLETE', vusers: 4, peak_vusers: 4, pinned: true, archive_available: true })
    const allIds = ['run-1', 'run-2', 'run-3', 'run-4', 'run-5']
    api.candidates.mockResolvedValueOnce({
      runs: allIds.map(id => run(id, id)),
      total: 5,
      suggested_baseline: null,
    } as never)
    api.snapshot.mockReset()
    api.evaluate.mockReset()
    api.evaluate.mockResolvedValueOnce({
      id: 'cmp-5', project_id: 'p', created_at: '2026-10-08T10:00:00Z', rule_version: 'v1', current: run('run-cur', 'Candidate'),
      baselines: allIds.map(id => run(id, id)),
      request: { baseline_ids: allIds, population: 'transaction' },
      policy: {}, transactions: [], resources: [], warnings: [], setup: [], findings: [],
      verdict: { status: 'not_evaluated', evaluated: 0, unavailable: 0, metrics: [], evidence: [] },
    })
    const onSnapshot = vi.fn()
    const test = { id: 'run-cur', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} initialBaseline="" onSnapshot={onSnapshot} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    for (const id of allIds) {
      const cb = Array.from(container.querySelectorAll<HTMLInputElement>('.bc-candidates label')).find(label => label.textContent?.includes(id))?.querySelector('input')
      await act(async () => cb?.click())
    }
    expect(container.querySelector('[aria-label="Selected baselines"]')?.textContent).toContain('5/5 baselines')

    // Apply calls api.evaluate + onSnapshot('cmp-5', 'run-1'); parent updates comparisonId + initialBaseline.
    await act(async () => { (Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Compare selected baselines') as HTMLButtonElement).click() })
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    expect(onSnapshot).toHaveBeenCalledWith('cmp-5', 'run-1')
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} initialBaseline="run-1" comparisonId="cmp-5" onSnapshot={onSnapshot} />))
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    expect(api.snapshot).not.toHaveBeenCalled()
    expect(container.querySelector('[aria-label="Selected baselines"]')?.textContent).toContain('5/5 baselines')

    // Direct ?compare=run-2 navigation (without comparisonId) resets selection to run-2 only and clears snapshot.
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} initialBaseline="run-2" onSnapshot={onSnapshot} />))
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    expect(container.querySelector('[aria-label="Selected baselines"]')?.textContent).toContain('1/5 baselines')
    const run2Cb = Array.from(container.querySelectorAll<HTMLInputElement>('.bc-candidates label')).find(label => label.textContent?.includes('run-2'))?.querySelector('input')
    expect(run2Cb?.checked).toBe(true)
    expect(container.querySelector('.bc-empty')).not.toBeNull()

    // In-flight apply() must be aborted if Clear baseline clears initialBaseline mid-request.
    let rejectEval!: (reason?: unknown) => void
    let capturedSignal!: AbortSignal
    api.evaluate.mockImplementationOnce((_testId: string, _req: unknown, signal: AbortSignal) => new Promise((_resolve, reject) => {
      capturedSignal = signal
      rejectEval = reject
      signal.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
    }))
    await act(async () => { (Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Compare selected baselines') as HTMLButtonElement).click() })
    expect(capturedSignal.aborted).toBe(false)
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} initialBaseline="" onSnapshot={onSnapshot} />))
    expect(capturedSignal.aborted).toBe(true)
    await act(async () => { rejectEval(new DOMException('Aborted', 'AbortError')); await Promise.resolve() })
    expect(container.querySelector('[aria-label="Selected baselines"]')?.textContent).toBe('0/5 baselines')
  })

  it('hydrates up to five comma-separated baselines from initialBaseline excluding current run', async () => {
    const test = { id: 'run-cur', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} initialBaseline="run-1, run-cur, run-2, run-1, run-3" onSnapshot={vi.fn()} />))
    for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve() })
    const chips = container.querySelector('[aria-label="Selected baselines"]')!
    expect(chips.textContent).toContain('3/5 baselines')
    expect(chips.textContent).toContain('run-1')
    expect(chips.textContent).toContain('run-2')
    expect(chips.textContent).toContain('run-3')
    expect(chips.textContent).not.toContain('run-cur')
  })

  it('accumulates candidates on scroll inside .bc-candidates without Previous/Next paging buttons', async () => {
    const run = (index: number) => ({
      id: `run-${index}`,
      name: `Candidate ${index}`,
      release_id: 'rel-1',
      release_name: 'R1',
      scenario_id: 's',
      status: 'COMPLETE',
      vusers: 4,
      peak_vusers: 4,
      pinned: true,
      archive_available: true,
      completed_at: '2026-10-08T09:00:00Z',
    })
    const firstBatch = Array.from({ length: 50 }, (_, index) => run(index))
    const secondBatch = Array.from({ length: 15 }, (_, index) => run(50 + index))

    api.candidates
      .mockResolvedValueOnce({ runs: firstBatch, total: 65, suggested_baseline: null } as never)
      .mockResolvedValueOnce({ runs: secondBatch, total: 65, suggested_baseline: null } as never)

    const test = { id: 'run-cur', name: 'Candidate', status: 'COMPLETE', created_at: '2026-10-08T09:00:00Z', groups: [] } as unknown as TestSummary
    await act(async () => root.render(<BaselineComparisonWorkspace test={test} initialBaseline="" onSnapshot={vi.fn()} />))
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })

    expect(Array.from(container.querySelectorAll('button')).some(btn => btn.textContent === 'Previous baselines' || btn.textContent === 'Next baselines')).toBe(false)
    expect(container.querySelectorAll('.bc-candidates .bc-candidate')).toHaveLength(50)
    expect(container.textContent).toContain('50 of 65 baselines loaded')

    const candidatesWrap = container.querySelector<HTMLDivElement>('.bc-candidates')!
    Object.defineProperty(candidatesWrap, 'clientHeight', { configurable: true, value: 300 })
    Object.defineProperty(candidatesWrap, 'scrollHeight', { configurable: true, value: 1200 })
    Object.defineProperty(candidatesWrap, 'scrollTop', { configurable: true, value: 850 })

    await act(async () => {
      candidatesWrap.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })

    expect(api.candidates).toHaveBeenLastCalledWith('run-cur', false, '', 50, expect.anything())
    expect(container.querySelectorAll('.bc-candidates .bc-candidate')).toHaveLength(65)
    expect(container.textContent).toContain('65 of 65 baselines loaded')
  })
})
