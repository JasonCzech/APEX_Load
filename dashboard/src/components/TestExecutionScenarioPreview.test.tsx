// @vitest-environment jsdom

import { act, type ReactNode, useState } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import TestExecutionScenarioPreview from './TestExecutionScenarioPreview'
import { formatPacingTiming } from './runtimeTiming'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <div>{children}</div>
  const labelText = (label?: string | { value?: string }) => (typeof label === 'string' ? label : label?.value ?? '')

  return {
    ResponsiveContainer: Mock,
    AreaChart: Mock,
    ComposedChart: Mock,
    Area: () => null,
    Line: () => null,
    ReferenceLine: () => null,
    XAxis: ({ label, type, domain }: { label?: string | { value?: string }; type?: string; domain?: Array<string | number> }) => (
      <div data-testid="mock-x-axis" data-label={labelText(label)} data-type={type || ''} data-domain={domain?.join(',') || ''} />
    ),
    YAxis: ({ label }: { label?: string | { value?: string } }) => <div data-testid="mock-y-axis" data-label={labelText(label)} />,
    CartesianGrid: () => null,
    Tooltip: () => null,
    Legend: () => null,
    ReferenceArea: ({ x1, x2 }: { x1?: number | string; x2?: number | string }) => (
      <div data-testid="mock-reference-area" data-x1={String(x1 ?? '')} data-x2={String(x2 ?? '')} />
    ),
  }
})


const effectiveLabelPaths: Record<string, string[]> = {
  'Base URL': ['base_url'],
  'Think time': ['think_time'],
  Pacing: ['pacing'],
  Iterations: ['run_logic.iterations'],
  'Auto transactions': ['run_logic.auto_transactions'],
  'Log level': ['log.level'],
  'Snapshot on error': ['error_handling.snapshot_on_error'],
  'HTTP runtime': ['http.version', 'http.max_conns_per_host'],
}

describe('TestExecutionScenarioPreview', () => {
  let container: HTMLDivElement
  let root: Root
  let consoleErrorSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    consoleErrorSpy.mockRestore()
    vi.clearAllMocks()
  })

  it('renders the summary row without nested button warnings and keeps edit separate from expand', async () => {
    const onExpandedScenarioScriptChange = vi.fn()
    const onEditScript = vi.fn()

    function PreviewHarness() {
      const [expandedScenarioScript, setExpandedScenarioScript] = useState<string | null>(null)

      return (
        <TestExecutionScenarioPreview
          test={{
            id: 'test-1',
            name: 'Queued Scenario',
            status: 'QUEUED',
            scenario_mode: 'goal_oriented',
            total_vusers: 10,
            duration: '5m',
            start_delay: '30s',
            goal_config: {
              target_average_tps: 300,
              p95_latency_ms: 800,
              max_error_pct: 2.5,
              max_error_count: 25,
              min_vusers: 5,
              max_vusers: 25,
              stop_on_sla_breach: true,
              stop_on_max_errors: true,
              sla_breach_window: '45s',
            },
            runtime_settings: {
              pacing: { type: 'fixed_delay', delay_ms: 1200 },
              think_time: { type: 'fixed', mean_ms: 900 },
              browser: {
                device_profile: 'iphone_se',
                orientation: 'portrait',
                touch_mode: true,
                headless: false,
              },
              error_handling: { continue_on_error: true, snapshot_on_error: true },
            },
            created_at: '2026-05-12T20:00:00Z',
            groups: [{
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              ramp_up: '30s',
              ramp_down: '15s',
              iterations: 3,
              initialization: 'at_runtime',
            }],
          } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{
            points: [{ second: 0, group0: 10, total: 10 }],
            totalVUsers: 10, showVUsers: true, peakVUsers: 10,
            totalSeconds: 300,
            steadySeconds: 300,
            startDelaySeconds: 30,
            preBaselineSeconds: 0,
            postBaselineSeconds: 0,
          }}
          queuedScenarioRows={[{
            group: {
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              ramp_up: '30s',
              ramp_down: '15s',
              iterations: 3,
              initialization: 'at_runtime',
            },
            detail: {
              id: 'script-1',
              name: 'Checkout Script',
              protocol: 'http',
              script: { config: { http: { version: '2' } }, actions: [] },
            },
            actionCount: 0,
            initCount: 0,
            teardownCount: 0,
            dataSourceCount: 0,
          }]}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript={expandedScenarioScript}
          onExpandedScenarioScriptChange={(value) => {
            onExpandedScenarioScriptChange(value)
            setExpandedScenarioScript(value)
          }}
          onEditScript={onEditScript}
          groupColors={['#0a84ff']}
        />
      )
    }

    await act(async () => {
      root.render(<PreviewHarness />)
    })

    const summaryRow = container.querySelector('.scenario-script-summary')
    const editButton = Array.from(container.querySelectorAll('button')).find((button) => button.textContent?.includes('Open Current Library Script'))

    expect(summaryRow?.getAttribute('role')).toBe('button')
    expect(editButton).toBeDefined()
    expect(container.textContent).toContain('Start delay')
    expect(container.textContent).toContain('30s')
    expect(container.textContent).toContain('Target Avg TPS')
    expect(container.textContent).toContain('P95 Latency Ceiling')
    expect(container.textContent).toContain('800 ms')
    expect(container.textContent).toContain('Max Error %')
    expect(container.textContent).toContain('2.5%')
    expect(container.textContent).toContain('Max Error Count')
    expect(container.textContent).toContain('25')
    expect(container.textContent).toContain('VUser Guardrails')
    expect(container.textContent).toContain('5 - 25')
    expect(container.textContent).toContain('SLA Breach Window')
    expect(container.textContent).toContain('45s')
    expect(container.textContent).toContain('Stop On SLA Breach')
    expect(container.textContent).toContain('Stop On Max Errors')
    expect(container.textContent).toContain('Pacing')
    expect(container.textContent).toContain('Fixed delay · 1200 ms (1.2 s)')
    expect(container.textContent).toContain('Think time')
    expect(container.textContent).toContain('Fixed · 900 ms')
    expect(container.textContent).toContain('Browser runtime')
    expect(container.textContent).toContain('iphone_se · Portrait · Touch enabled · Headed')
    expect(container.textContent).toContain('Continue on error')
    expect(container.textContent).toContain('Enabled')
    expect(container.textContent).toContain('immutable queued snapshot')
    expect(container.textContent).toContain('Full script bodies are not included')
    expect(container.querySelector('[data-testid="mock-x-axis"]')?.getAttribute('data-label')).toBe('Elapsed time')
    expect(container.querySelector('[data-testid="mock-y-axis"]')?.getAttribute('data-label')).toBe('VUsers')

    const nestingWarning = consoleErrorSpy.mock.calls.some(([message]: unknown[]) =>
      typeof message === 'string' && message.includes('validateDOMNesting'),
    )

    expect(nestingWarning).toBe(false)

    expect(editButton).toBeTruthy()
    expect(summaryRow).toBeTruthy()
    if (!summaryRow || !editButton) {
      return
    }

    await act(async () => {
      summaryRow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onExpandedScenarioScriptChange).toHaveBeenCalledWith('Checkout')
    // A legacy group row reports the effective count without the layer that set it.
    const iterationsCard = Array.from(container.querySelectorAll('.scenario-script-detail-card'))
      .find(card => card.querySelector('.scenario-script-detail-label')?.textContent === 'Iterations')
    expect(iterationsCard?.querySelector('.scenario-script-detail-value')?.textContent).toBe('3')
    expect(container.textContent).toContain('HTTP/2 required (no fallback) · 100 conns/host')

    await act(async () => {
      editButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEditScript).toHaveBeenCalledWith('script-1')
    expect(onExpandedScenarioScriptChange).toHaveBeenCalledTimes(1)
  })

  it.each([
    { protocol: 'http', version: undefined, expected: 'Auto-negotiate (HTTP/2 or HTTP/1.1)' },
    { protocol: 'http/1.1', version: '', expected: 'HTTP/1.1 required' },
    { protocol: 'http/2', version: undefined, expected: 'HTTP/2 required (no fallback)' },
    { protocol: 'http/2', version: '1.1', expected: 'HTTP/1.1 required' },
    { protocol: 'http/1.1', version: 'HTTP/2', expected: 'HTTP/2 required (no fallback)' },
    { protocol: 'http/2', version: 'auto', expected: 'Unsupported script HTTP version' },
    { protocol: 'http/2', version: null, expected: 'Unsupported script HTTP version' },
  ])('shows the snapshot effective global policy for $protocol with $version', async ({ protocol, version, expected }) => {
    const group = { name: 'Version', script_id: 'script-1', script_name: 'Version script', protocol, vusers: 1 }
    const detail = { id: 'script-1', name: 'Version script', protocol, script: { config: { http: { version, max_conns_per_host: 7 } }, actions: [] } }
    await act(async () => root.render(<TestExecutionScenarioPreview
      test={{ id: 'version-test', name: 'Version', status: 'QUEUED', total_vusers: 1, duration: '1m', groups: [group] } as never}
      startCapacityConflict={null} startShakeoutConflict={null} startFeedback="" onDismissStartConflict={vi.fn()}
      onConfirmStartAnyway={vi.fn()} onContinueAfterShakeoutFailure={vi.fn()} onCancelShakeoutRun={vi.fn()}
      queuedScenarioPreview={{ points: [{ second: 0, group0: 1, total: 1 }], totalVUsers: 1, showVUsers: true, peakVUsers: 1, totalSeconds: 60, steadySeconds: 60, startDelaySeconds: 0, preBaselineSeconds: 0, postBaselineSeconds: 0 }}
      queuedScenarioRows={[{ group, detail: detail as never, actionCount: 0, initCount: 0, teardownCount: 0, dataSourceCount: 0 }]}
      snapshotSource="immutable_manifest" snapshotLoading={false} snapshotError="" expandedScenarioScript="Version"
      onExpandedScenarioScriptChange={vi.fn()} onEditScript={vi.fn()} groupColors={['#0a84ff']} />))
    const card = Array.from(container.querySelectorAll('.scenario-script-detail-card')).find(item => item.querySelector('.scenario-script-detail-label')?.textContent === 'HTTP runtime')!
    expect(card.querySelector('.scenario-script-detail-value')?.textContent).toBe(`${expected} · 7 conns/host`)
    expect(detail.script.config.http.version).toBe(version)
  })

  it('resolves error handling section-wise, never inheriting the half the winning section omits', async () => {
    // The controller applies error_handling as a whole SECTION: mergeRuntimeSettings swaps the
    // run-level section for the group's outright, and applyRuntimeOverrides then assigns
    // script.Config.ErrorHandling = *overrides.ErrorHandling. dsl.ErrorHandlingConfig holds plain
    // bools, so this group executes continue_on_error=true / snapshot_on_error=FALSE — the run
    // level's snapshot_on_error:true is discarded, not merged in.
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{
            id: 'test-eh',
            name: 'Section Wise',
            status: 'QUEUED',
            total_vusers: 10,
            duration: '5m',
            created_at: '2026-05-12T20:00:00Z',
            runtime_settings: { error_handling: { snapshot_on_error: true } },
            groups: [{
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: { error_handling: { continue_on_error: true } },
            }],
          } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{
            points: [{ second: 0, group0: 10, total: 10 }],
            totalVUsers: 10, showVUsers: true, peakVUsers: 10,
            totalSeconds: 300,
            steadySeconds: 300,
            startDelaySeconds: 0,
            preBaselineSeconds: 0,
            postBaselineSeconds: 0,
          }}
          queuedScenarioRows={[{
            group: {
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: { error_handling: { continue_on_error: true } },
            },
            detail: {
              id: 'script-1',
              name: 'Checkout Script',
              protocol: 'http',
              script: { config: { error_handling: { snapshot_on_error: true } }, actions: [] },
            },
            actionCount: 0,
            initCount: 0,
            teardownCount: 0,
            dataSourceCount: 0,
          }] as never}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript="Checkout"
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })

    const cardValue = (selector: string, label: string) => Array.from(container.querySelectorAll(selector))
      .find(card => card.querySelector('.scenario-setting-label, .scenario-script-detail-label')?.textContent === label)
      ?.querySelector('.scenario-setting-value, .scenario-script-detail-value')
      ?.textContent

    // The group's section wins whole, so the omitted snapshot half executes false. Reporting the
    // run-level 'Enabled (run default)' here would claim snapshots the run never takes.
    expect(cardValue('.scenario-script-detail-card', 'Snapshot on error')).toBe('Disabled (group override)')

    // continue_on_error is the exception: a section omitting it states nothing, so the
    // scenario policy stays enabled by default (continue_on_error_policy.go).
    expect(cardValue('.scenario-setting-card', 'Continue on error')).toBe('Enabled (default)')
    expect(cardValue('.scenario-setting-card', 'Snapshot on error')).toBe('Enabled')
  })

  it('resolves partial (override_fields) group and run rows per path, canonical sections included', async () => {
    const groupRuntime = {
      run_logic: { iterations: 5, auto_transactions: 'actions' },
      log: { level: 'debug' },
      error_handling: { continue_on_error: true },
      override_fields: ['run_logic.iterations', 'run_logic.auto_transactions', 'log.level', 'error_handling.continue_on_error'],
    }
    const runRuntime = {
      run_logic: { iterations: 7 },
      log: { level: 'extended' },
      error_handling: { snapshot_on_error: true },
      browser_config: { device_profile: 'iphone-15' },
      override_fields: ['run_logic.iterations', 'log.level', 'error_handling.snapshot_on_error', 'browser.device_profile'],
    }
    const group = { name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10, runtime_settings: groupRuntime }
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{ id: 'test-partial', name: 'Partial', status: 'QUEUED', total_vusers: 10, duration: '5m', created_at: '2026-05-12T20:00:00Z', runtime_settings: runRuntime, groups: [group] } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{ points: [{ second: 0, group0: 10, total: 10 }], totalVUsers: 10, showVUsers: true, peakVUsers: 10, totalSeconds: 300, steadySeconds: 300, startDelaySeconds: 0, preBaselineSeconds: 0, postBaselineSeconds: 0 }}
          queuedScenarioRows={[{
            group,
            detail: { id: 'script-1', name: 'Checkout Script', protocol: 'http', script: { config: { error_handling: { snapshot_on_error: false }, run_logic: { iterations: 1 } }, actions: [] } },
            actionCount: 0, initCount: 0, teardownCount: 0, dataSourceCount: 0,
          }] as never}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript="Checkout"
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })
    const cardValue = (selector: string, label: string) => Array.from(container.querySelectorAll(selector))
      .find(card => card.querySelector('.scenario-setting-label, .scenario-script-detail-label')?.textContent === label)
      ?.querySelector('.scenario-setting-value, .scenario-script-detail-value')
      ?.textContent
    // The partial group lists only continue_on_error, so the run's snapshot setting applies.
    expect(cardValue('.scenario-script-detail-card', 'Snapshot on error')).toBe('Enabled (run default)')
    expect(cardValue('.scenario-setting-card', 'Iterations')).toBe('7')
    expect(cardValue('.scenario-setting-card', 'Log level')).toBe('Extended')
    expect(cardValue('.scenario-setting-card', 'Continue on error')).toBe('Enabled (default)')
    expect(cardValue('.scenario-setting-card', 'Browser runtime')).toBe('iphone-15')
    const text = container.textContent || ''
    expect(text).toContain('5 (group override)')
    expect(text).toContain('debug (group override)')
    expect(text).toContain('actions (group override)')
  })

  it('lists each group runtime setting once: the effective list leaves out what the cards show', async () => {
    const groupRuntime = {
      think_time: { type: 'fixed', mean_ms: 800 },
      log: { level: 'debug' },
      http: { request_timeout_ms: 45000 },
      override_fields: ['think_time.type', 'think_time.mean_ms', 'log.level', 'http.request_timeout_ms'],
    }
    const group = { name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10, runtime_settings: groupRuntime }
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{ id: 'test-dedupe', name: 'Dedupe', status: 'QUEUED', total_vusers: 10, duration: '5m', created_at: '2026-05-12T20:00:00Z', groups: [group] } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{ points: [{ second: 0, group0: 10, total: 10 }], totalVUsers: 10, showVUsers: true, peakVUsers: 10, totalSeconds: 300, steadySeconds: 300, startDelaySeconds: 0, preBaselineSeconds: 0, postBaselineSeconds: 0 }}
          queuedScenarioRows={[{
            group,
            detail: { id: 'script-1', name: 'Checkout Script', protocol: 'http', script: { config: { base_url: 'https://script.example.test', run_logic: { auto_transactions: 'actions' }, http: { max_conns_per_host: 7 } }, actions: [] } },
            actionCount: 0, initCount: 0, teardownCount: 0, dataSourceCount: 0,
          }] as never}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript="Checkout"
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })
    const cardValue = (label: string) => Array.from(container.querySelectorAll('.scenario-script-detail-card'))
      .find(card => card.querySelector('.scenario-script-detail-label')?.textContent === label)
      ?.querySelector('.scenario-script-detail-value')?.textContent
    const view = container.querySelector('[data-testid="effective-runtime-settings"]')
    const listedPaths = Array.from(view?.querySelectorAll('[data-runtime-path]') ?? []).map(entry => entry.getAttribute('data-runtime-path') ?? '')
    // The cards carry these settings, with their layer.
    expect(cardValue('Think time')).toBe('Fixed · 800 ms (group override)')
    expect(cardValue('Log level')).toBe('debug (group override)')
    expect(cardValue('Base URL')).toBe('https://script.example.test')
    // No list entry repeats a card.
    for (const paths of Object.values(effectiveLabelPaths)) {
      for (const prefix of paths) expect(listedPaths.filter(path => path === prefix || path.startsWith(`${prefix}.`))).toEqual([])
    }
    // Settings no card shows stay in the list.
    expect(listedPaths).toContain('http.request_timeout_ms')
  })

  it('resolves partial pacing and think_time leaves over the run row and the script section', async () => {
    const groupRuntime = {
      pacing: { delay_ms: 500 },
      think_time: { mean_ms: 800 },
      override_fields: ['pacing.delay_ms', 'think_time.mean_ms'],
    }
    const runRuntime = {
      // pacing.type is not listed, so the run row contributes only delay_ms.
      pacing: { type: 'tps', delay_ms: 300 },
      think_time: { type: 'random', mean_ms: 200 },
      override_fields: ['pacing.delay_ms', 'think_time'],
    }
    const group = { name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10, runtime_settings: groupRuntime }
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{ id: 'test-partial-timing', name: 'Partial timing', status: 'QUEUED', total_vusers: 10, duration: '5m', created_at: '2026-05-12T20:00:00Z', runtime_settings: runRuntime, groups: [group] } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{ points: [{ second: 0, group0: 10, total: 10 }], totalVUsers: 10, showVUsers: true, peakVUsers: 10, totalSeconds: 300, steadySeconds: 300, startDelaySeconds: 0, preBaselineSeconds: 0, postBaselineSeconds: 0 }}
          queuedScenarioRows={[{
            group,
            detail: { id: 'script-1', name: 'Checkout Script', protocol: 'http', script: { config: { pacing: { type: 'fixed_delay', delay_ms: 100 }, think_time: { type: 'fixed', mean_ms: 50 } }, actions: [] } },
            actionCount: 0, initCount: 0, teardownCount: 0, dataSourceCount: 0,
          }] as never}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript="Checkout"
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })
    const cardValue = (selector: string, label: string) => Array.from(container.querySelectorAll(selector))
      .find(card => card.querySelector('.scenario-setting-label, .scenario-script-detail-label')?.textContent === label)
      ?.querySelector('.scenario-setting-value, .scenario-script-detail-value')
      ?.textContent
    // The group's think_time leaf lands on the run row's random section, not a defaulted 'fixed'.
    expect(cardValue('.scenario-script-detail-card', 'Think time')).toBe('Random · 800 ms (group override)')
    // The group's pacing leaf lands on the script's fixed_delay pacing instead of being skipped.
    expect(cardValue('.scenario-script-detail-card', 'Pacing')).toBe(`${formatPacingTiming({ type: 'fixed_delay', delay_ms: 500 })} (group override)`)
    // Run-level cards: the unlisted pacing.type never applies, so the script's own pacing runs.
    expect(cardValue('.scenario-setting-card', 'Pacing')).toBe('Script pacing with overridden fields')
    expect(cardValue('.scenario-setting-card', 'Think time')).toBe('Random · 200 ms')
  })

  it('discloses when the manifest preview was synthesized from retained run state', async () => {
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{
            id: 'test-retained',
            name: 'Retained Scenario',
            status: 'QUEUED',
            total_vusers: 10,
            duration: '5m',
            created_at: '2026-05-12T20:00:00Z',
            groups: [{
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
            }],
          } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{
            points: [{ second: 0, group0: 10, total: 10 }],
            totalVUsers: 10, showVUsers: true, peakVUsers: 10,
            totalSeconds: 300,
            steadySeconds: 300,
            startDelaySeconds: 0,
            preBaselineSeconds: 0,
            postBaselineSeconds: 0,
          }}
          queuedScenarioRows={[]}
          snapshotSource="retained_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript={null}
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })

    expect(container.textContent).toContain('synthesized from retained controller state')
    expect(container.textContent).toContain('may reflect later changes')
    expect(container.textContent).not.toContain('Load shape and runtime values come from this run’s immutable queued snapshot')
  })

  it('shows pending queue metadata for queued starts waiting on capacity', async () => {
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{
            id: 'test-pending',
            name: 'Pending Scenario',
            status: 'PENDING',
            total_vusers: 10,
            duration: '5m',
            created_at: '2026-05-12T20:00:00Z',
            pending_since: '2026-05-12T20:01:00Z',
            queue_position: 2,
            pending_reason: 'waiting for project test slot (1 max concurrent tests)',
            groups: [{
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
            }],
          } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{
            points: [],
            totalVUsers: 10, showVUsers: true, peakVUsers: 10,
            totalSeconds: 300,
            steadySeconds: 300,
            startDelaySeconds: 0,
            preBaselineSeconds: 0,
            postBaselineSeconds: 0,
          }}
          queuedScenarioRows={[]}
          snapshotSource="summary"
          snapshotLoading={false}
          snapshotError="manifest not found"
          expandedScenarioScript={null}
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })

    expect(container.textContent).toContain('Queued for project capacity')
    expect(container.textContent).toContain('Queue position #2')
    expect(container.textContent).toContain('waiting for project test slot')
    expect(container.textContent).toContain('Waiting since')
    expect(container.textContent).toContain('immutable queued snapshot is unavailable')
  })

  it('shows script shakeout evidence and routes continue or cancel actions', async () => {
    const onContinueAfterShakeoutFailure = vi.fn()
    const onCancelShakeoutRun = vi.fn()

    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{
            id: 'test-shakeout',
            name: 'Shakeout Scenario',
            status: 'SHAKEOUT_REVIEW',
            script_shakeout: true,
            total_vusers: 10,
            duration: '5m',
            created_at: '2026-05-12T20:00:00Z',
            error: 'Script shakeout failed',
            groups: [{
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
            }],
          } as never}
          startCapacityConflict={null}
          startShakeoutConflict={{
            passed: false,
            summary: 'Script shakeout failed; full load test has not started.',
            results: [{
              group_name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              status: 'failed',
              error: 'request Login returned 500',
            }],
          }}
          startFeedback="Review the evidence before continuing."
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={onContinueAfterShakeoutFailure}
          onCancelShakeoutRun={onCancelShakeoutRun}
          queuedScenarioPreview={{
            points: [],
            totalVUsers: 10, showVUsers: true, peakVUsers: 10,
            totalSeconds: 300,
            steadySeconds: 300,
            startDelaySeconds: 0,
            preBaselineSeconds: 0,
            postBaselineSeconds: 0,
          }}
          queuedScenarioRows={[]}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript={null}
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })

    expect(container.textContent).toContain('Script shakeout needs review')
    expect(container.textContent).toContain('Checkout · Checkout Script')
    expect(container.textContent).toContain('request Login returned 500')

    const cancelButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Cancel Run'))
    const continueButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Continue Full Load'))
    expect(cancelButton).toBeDefined()
    expect(continueButton).toBeDefined()

    await act(async () => {
      cancelButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      continueButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onCancelShakeoutRun).toHaveBeenCalledTimes(1)
    expect(onContinueAfterShakeoutFailure).toHaveBeenCalledTimes(1)
  })

  it('shades phase bands against a numeric time axis so boundaries off the sampled points still map', async () => {
    // 10m steady run with a resource baseline: sampled every 42s, so none of the phase
    // boundaries (300, 900, 960) is a sampled value. A category axis cannot map them.
    const totalSeconds = 1260
    const points: Array<Record<string, number>> = []
    for (let second = 0; second <= totalSeconds; second += 42) {
      points.push({ second, group0: 10, total: 10 })
    }

    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{
            id: 'test-bands',
            name: 'Baseline Scenario',
            status: 'QUEUED',
            total_vusers: 10,
            duration: '10m',
            resource_baseline: true,
            created_at: '2026-05-12T20:00:00Z',
            groups: [{
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
            }],
          } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{
            points,
            totalVUsers: 10, showVUsers: true, peakVUsers: 10,
            totalSeconds,
            steadySeconds: 600,
            startDelaySeconds: 0,
            preBaselineSeconds: 300,
            postBaselineSeconds: 300,
          }}
          queuedScenarioRows={[]}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript={null}
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })

    const xAxis = container.querySelector('[data-testid="mock-x-axis"]')
    expect(xAxis?.getAttribute('data-type')).toBe('number')
    expect(xAxis?.getAttribute('data-domain')).toBe('0,1260')

    const bands = Array.from(container.querySelectorAll('[data-testid="mock-reference-area"]'))
      .map(band => [band.getAttribute('data-x1'), band.getAttribute('data-x2')])
    expect(bands).toEqual([['0', '300'], ['300', '900'], ['960', '1260']])
    const sampledSeconds = new Set(points.map(point => point.second))
    expect([300, 900, 960].some(boundary => sampledSeconds.has(boundary))).toBe(false)
  })

  it('displays overridden http.version and http.max_conns_per_host from group and scenario runtime_settings before script defaults', async () => {
    const cardValue = (selector: string, label: string) => {
      const card = Array.from(container.querySelectorAll(selector)).find(
        element => element.querySelector('.scenario-script-detail-label')?.textContent === label,
      )
      return card?.querySelector('.scenario-script-detail-value')?.textContent
    }

    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{
            id: 'test-http-override',
            name: 'HTTP Override Scenario',
            status: 'QUEUED',
            total_vusers: 10,
            duration: '5m',
            created_at: '2026-05-12T20:00:00Z',
            runtime_settings: {
              http: { version: '2', max_conns_per_host: 64 },
            },
            groups: [
              {
                name: 'GroupOverride',
                script_id: 'script-1',
                script_name: 'Script 1',
                protocol: 'http',
                vusers: 5,
                runtime_settings: {
                  http: { version: '3', max_conns_per_host: 32 },
                },
              },
              {
                name: 'ScenarioOverride',
                script_id: 'script-2',
                script_name: 'Script 2',
                protocol: 'http',
                vusers: 5,
              },
            ],
          } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{
            points: [{ second: 0, group0: 5, group1: 5, total: 10 }],
            totalVUsers: 10,
            showVUsers: true,
            peakVUsers: 10,
            totalSeconds: 300,
            steadySeconds: 300,
            startDelaySeconds: 0,
            preBaselineSeconds: 0,
            postBaselineSeconds: 0,
          }}
          queuedScenarioRows={[
            {
              group: {
                name: 'GroupOverride',
                script_id: 'script-1',
                script_name: 'Script 1',
                protocol: 'http',
                vusers: 5,
                runtime_settings: {
                  http: { version: '3', max_conns_per_host: 32 },
                },
              } as never,
              detail: {
                protocol: 'http',
                script: { config: { http: { version: '1.1', max_conns_per_host: 100 } }, actions: [] },
              } as never,
              actionCount: 1,
              initCount: 0,
              teardownCount: 0,
              dataSourceCount: 0,
            },
            {
              group: {
                name: 'ScenarioOverride',
                script_id: 'script-2',
                script_name: 'Script 2',
                protocol: 'http',
                vusers: 5,
              } as never,
              detail: {
                protocol: 'http',
                script: { config: { http: { version: '1.1', max_conns_per_host: 100 } }, actions: [] },
              } as never,
              actionCount: 1,
              initCount: 0,
              teardownCount: 0,
              dataSourceCount: 0,
            },
          ]}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript="GroupOverride"
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff', '#30d158']}
        />,
      )
    })

    expect(cardValue('.scenario-script-detail-card', 'HTTP runtime')).toBe('HTTP/3 required (no fallback) · 32 conns/host (group override)')
  })

  it('shows group base_url, SOAP and TLS overrides in the shared effective runtime view, credentials masked', async () => {
    const groupRuntime = {
      base_url: 'https://group.example.test',
      soap: { version: '1.2', fault_handling: { fail_on_fault: false }, ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]' } } },
      http: { tls: { max_version: '1.2' } },
      override_fields: ['base_url', 'soap.version', 'soap.fault_handling.fail_on_fault', 'soap.ws_security.username_token', 'http.tls.max_version'],
    }
    const group = { name: 'Orders', script_id: 'script-soap', script_name: 'Orders Script', protocol: 'soap', vusers: 2, runtime_settings: groupRuntime }
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{ id: 'test-soap', name: 'Soap', status: 'QUEUED', total_vusers: 2, duration: '5m', created_at: '2026-05-12T20:00:00Z', runtime_settings: { log_level: 'debug' }, groups: [group] } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{ points: [{ second: 0, group0: 2, total: 2 }], totalVUsers: 2, showVUsers: true, peakVUsers: 2, totalSeconds: 300, steadySeconds: 300, startDelaySeconds: 0, preBaselineSeconds: 0, postBaselineSeconds: 0 }}
          queuedScenarioRows={[{
            group,
            detail: { id: 'script-soap', name: 'Orders Script', protocol: 'soap', script: { config: { base_url: 'https://script.example.test', soap: { version: '1.1' } }, actions: [] } },
            actionCount: 0, initCount: 0, teardownCount: 0, dataSourceCount: 0,
          }] as never}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript="Orders"
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })
    const baseURLCard = Array.from(container.querySelectorAll('.scenario-script-detail-card'))
      .find(card => card.querySelector('.scenario-script-detail-label')?.textContent === 'Base URL')
    expect(baseURLCard?.querySelector('.scenario-script-detail-value')?.textContent).toBe('https://group.example.test (group override)')
    const view = container.querySelector('[data-testid="effective-runtime-settings"]')
    expect(view).toBeTruthy()
    if (!view) return
    const provenance = (path: string) => view.querySelector(`[data-runtime-path="${path}"]`)?.getAttribute('data-provenance')
    expect(provenance('soap.version')).toBe('group_override')
    expect(view.querySelector('[data-runtime-path="soap.version"]')?.textContent).toContain('1.2')
    expect(provenance('soap.fault_handling.fail_on_fault')).toBe('group_override')
    expect(provenance('http.tls.max_version')).toBe('group_override')
    // Base URL and log level read once, on their cards; the list leaves them out.
    expect(provenance('base_url')).toBeUndefined()
    expect(provenance('log.level')).toBeUndefined()
    expect(view.querySelector('[data-runtime-path="soap.ws_security.username_token.password"]')?.textContent).toContain('Stored secret (hidden)')
    expect(view.textContent).not.toContain('[REDACTED]')
  })

  it('shows a duration schedule overriding the script iteration cap, and the API continue-on-error resolution', async () => {
    const group = {
      name: 'Imported', script_id: 'script-lr', script_name: 'Imported Script', protocol: 'http', vusers: 2,
      iteration_override_known: true,
      runtime_settings: { error_handling: { max_retries: 2 } },
      continue_on_error: { effective: true, source: 'scenario_default', scenario_value: true, scenario_explicit: false },
    }
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{ id: 'test-lr', name: 'Imported', status: 'QUEUED', termination_mode: 'duration', total_vusers: 2, duration: '5m', created_at: '2026-05-12T20:00:00Z', groups: [group] } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{ points: [{ second: 0, group0: 2, total: 2 }], totalVUsers: 2, showVUsers: true, peakVUsers: 2, totalSeconds: 300, steadySeconds: 300, startDelaySeconds: 0, preBaselineSeconds: 0, postBaselineSeconds: 0 }}
          queuedScenarioRows={[{
            group,
            detail: { id: 'script-lr', name: 'Imported Script', protocol: 'http', script: { config: { run_logic: { iterations: 1 } }, actions: [] } },
            actionCount: 0, initCount: 0, teardownCount: 0, dataSourceCount: 0,
          }] as never}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript="Imported"
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })
    const view = container.querySelector('[data-testid="effective-runtime-settings"]')
    expect(view).toBeTruthy()
    if (!view) return
    // The Iterations card gives the shared model's answer; the list does not repeat it.
    expect(view.querySelector('[data-runtime-path="run_logic.iterations"]')).toBeNull()
    const iterationsCard = Array.from(container.querySelectorAll('.scenario-script-detail-card'))
      .find(card => card.querySelector('.scenario-script-detail-label')?.textContent === 'Iterations')
    expect(iterationsCard?.querySelector('.scenario-script-detail-value')?.textContent).toBe('Script cap 1 (overridden by the schedule)')
    const continueOnError = view.querySelector('[data-runtime-path="error_handling.continue_on_error"]')
    expect(continueOnError?.textContent).toContain('Enabled')
    // The policy default is no row's value: it reads as Default, not as the run row.
    expect(continueOnError?.getAttribute('data-provenance')).toBe('engine_default')
    expect(continueOnError?.querySelector('.runtime-field-provenance')?.textContent).toBe('Default')
  })

  it('labels a scenario-row iteration count the way the shared runtime view does', async () => {
    const group = {
      name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 2,
      iterations: 5, iteration_override_known: true,
    }
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{ id: 'test-iter', name: 'Iterations', status: 'QUEUED', termination_mode: 'iterations', total_vusers: 2, created_at: '2026-05-12T20:00:00Z', runtime_settings: { run_logic: { iterations: 5 }, override_fields: ['run_logic.iterations'] }, groups: [group] } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{ points: [{ second: 0, group0: 2, total: 2 }], totalVUsers: 2, showVUsers: true, peakVUsers: 2, totalSeconds: 300, steadySeconds: 300, startDelaySeconds: 0, preBaselineSeconds: 0, postBaselineSeconds: 0 }}
          queuedScenarioRows={[{
            group,
            detail: { id: 'script-1', name: 'Checkout Script', protocol: 'http', script: { config: { run_logic: { iterations: 1 } }, actions: [] } },
            actionCount: 0, initCount: 0, teardownCount: 0, dataSourceCount: 0,
          }] as never}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript="Checkout"
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })
    const iterationsCard = Array.from(container.querySelectorAll('.scenario-script-detail-card'))
      .find(card => card.querySelector('.scenario-script-detail-label')?.textContent === 'Iterations')
    expect(iterationsCard?.querySelector('.scenario-script-detail-value')?.textContent).toBe('5 (run default)')
    // The card carries the count once; the list below does not repeat it.
    expect(container.querySelector('[data-testid="effective-runtime-settings"] [data-runtime-path="run_logic.iterations"]')).toBeNull()
  })

  it('reads a listed group clear the way the shared runtime view and execution do, in one provenance vocabulary', async () => {
    // The group lists base_url and log.level with no value: execution applies the clear, so the
    // scenario row's and the script's values below do not run.
    const group = {
      name: 'Orders', script_id: 'script-1', script_name: 'Orders Script', protocol: 'http', vusers: 2,
      runtime_settings: { base_url: '', log: { level: '' }, override_fields: ['base_url', 'log.level'] },
    }
    await act(async () => {
      root.render(
        <TestExecutionScenarioPreview
          test={{ id: 'test-clear', name: 'Clear', status: 'QUEUED', total_vusers: 2, duration: '5m', created_at: '2026-05-12T20:00:00Z', runtime_settings: { base_url: 'https://scenario.example.test', log: { level: 'debug' }, run_logic: { auto_transactions: 'actions' }, override_fields: ['base_url', 'log.level', 'run_logic.auto_transactions'] }, groups: [group] } as never}
          startCapacityConflict={null}
          startShakeoutConflict={null}
          startFeedback=""
          onDismissStartConflict={vi.fn()}
          onConfirmStartAnyway={vi.fn()}
          onContinueAfterShakeoutFailure={vi.fn()}
          onCancelShakeoutRun={vi.fn()}
          queuedScenarioPreview={{ points: [{ second: 0, group0: 2, total: 2 }], totalVUsers: 2, showVUsers: true, peakVUsers: 2, totalSeconds: 300, steadySeconds: 300, startDelaySeconds: 0, preBaselineSeconds: 0, postBaselineSeconds: 0 }}
          queuedScenarioRows={[{
            group,
            detail: { id: 'script-1', name: 'Orders Script', protocol: 'http', script: { config: { base_url: 'https://script.example.test', log: { level: 'standard' } }, actions: [] } },
            actionCount: 0, initCount: 0, teardownCount: 0, dataSourceCount: 0,
          }] as never}
          snapshotSource="immutable_manifest"
          snapshotLoading={false}
          snapshotError=""
          expandedScenarioScript="Orders"
          onExpandedScenarioScriptChange={vi.fn()}
          onEditScript={vi.fn()}
          groupColors={['#0a84ff']}
        />,
      )
    })
    const cardValue = (label: string) => Array.from(container.querySelectorAll('.scenario-script-detail-card'))
      .find(card => card.querySelector('.scenario-script-detail-label')?.textContent === label)
      ?.querySelector('.scenario-script-detail-value')?.textContent
    expect(cardValue('Base URL')).toBe('Not set (engine default applies) (group override)')
    expect(cardValue('Log level')).toBe('Not set (engine default applies) (group override)')
    // The scenario row's layer reads as the shared view names it.
    expect(cardValue('Auto transactions')).toBe('actions (run default)')
    const view = container.querySelector('[data-testid="effective-runtime-settings"]')
    // The cards are the one place these read; the list leaves them out.
    for (const path of ['base_url', 'log.level']) expect(view?.querySelector(`[data-runtime-path="${path}"]`)).toBeNull()
    expect(container.textContent).not.toContain('scenario override')
  })

  function renderPreview(test: Record<string, unknown>, detail?: Record<string, unknown>) {
    const group = (test.groups as Array<Record<string, unknown>>)[0]
    return act(async () => root.render(<TestExecutionScenarioPreview
      test={{ id: 'preview-test', name: 'Preview', status: 'QUEUED', total_vusers: 1, duration: '1m', created_at: '2026-05-12T20:00:00Z', ...test } as never}
      startCapacityConflict={null} startShakeoutConflict={null} startFeedback="" onDismissStartConflict={vi.fn()}
      onConfirmStartAnyway={vi.fn()} onContinueAfterShakeoutFailure={vi.fn()} onCancelShakeoutRun={vi.fn()}
      queuedScenarioPreview={{ points: [{ second: 0, group0: 1, total: 1 }], totalVUsers: 1, showVUsers: true, peakVUsers: 1, totalSeconds: 60, steadySeconds: 60, startDelaySeconds: 0, preBaselineSeconds: 0, postBaselineSeconds: 0 }}
      queuedScenarioRows={[{ group, detail, actionCount: detail ? 0 : null, initCount: detail ? 0 : null, teardownCount: detail ? 0 : null, dataSourceCount: detail ? 0 : null }] as never}
      snapshotSource="immutable_manifest" snapshotLoading={false} snapshotError="" expandedScenarioScript={String(group.name)}
      onExpandedScenarioScriptChange={vi.fn()} onEditScript={vi.fn()} groupColors={['#0a84ff']} />))
  }

  const settingCard = (label: string) => Array.from(container.querySelectorAll('.scenario-setting-card'))
    .find(card => card.querySelector('.scenario-setting-label')?.textContent === label)
    ?.querySelector('.scenario-setting-value')?.textContent
  const detailCard = (label: string) => Array.from(container.querySelectorAll('.scenario-script-detail-card'))
    .find(card => card.querySelector('.scenario-script-detail-label')?.textContent === label)
    ?.querySelector('.scenario-script-detail-value')?.textContent

  it.each([
    { name: 'a v1 error_handling section omitting the flag', runtime: { error_handling: { max_retries: 2 } }, expected: 'Enabled (default)' },
    { name: 'no run row', runtime: undefined, expected: 'Enabled (default)' },
    { name: 'an explicit false', runtime: { error_handling: { continue_on_error: false } }, expected: 'Disabled' },
    { name: 'an explicit true', runtime: { error_handling: { continue_on_error: true } }, expected: 'Enabled' },
  ])('shows the run continue-on-error policy for $name', async ({ runtime, expected }) => {
    const group = { name: 'Checkout', script_id: 'script-1', script_name: 'Checkout', protocol: 'http', vusers: 1 }
    await renderPreview({ runtime_settings: runtime, groups: [group] })
    expect(settingCard('Continue on error')).toBe(expected)
    if (runtime?.error_handling && 'max_retries' in runtime.error_handling) {
      // The v1 section does replace snapshot_on_error, which then executes false.
      expect(settingCard('Snapshot on error')).toBe('Disabled')
    }
  })

  it('shows the HTTP runtime card only for HTTP replay groups', async () => {
    const runRow = { http: { version: '2', max_conns_per_host: 12 }, override_fields: ['http.version', 'http.max_conns_per_host'] }
    for (const protocol of ['browser', 'kafka']) {
      const group = { name: 'Shop', script_id: 'script-1', script_name: 'Shop', protocol, vusers: 1 }
      await renderPreview({ groups: [group], runtime_settings: runRow }, { id: 'script-1', name: 'Shop', protocol, script: { config: { base_url: '' }, actions: [] } })
      expect(detailCard('HTTP runtime'), protocol).toBeUndefined()
      expect(container.textContent, protocol).not.toContain('conns/host')
    }
    const group = { name: 'Api', script_id: 'script-2', script_name: 'Api', protocol: 'http/2', vusers: 1 }
    await renderPreview({ groups: [group], runtime_settings: runRow }, { id: 'script-2', name: 'Api', protocol: 'http/2', script: { config: { base_url: '' }, actions: [] } })
    expect(detailCard('HTTP runtime')).toBe('HTTP/2 required (no fallback) · 12 conns/host (run default)')
  })

  it('names the script\'s auto transactions and log level by their option labels', async () => {
    const group = { name: 'Api', script_id: 'script-1', script_name: 'Api', protocol: 'http', vusers: 1 }
    await renderPreview({ groups: [group] }, { id: 'script-1', name: 'Api', protocol: 'http', script: { config: { base_url: '', run_logic: { auto_transactions: 'per_action' }, log: { level: 'extended' } }, actions: [] } })
    expect(detailCard('Auto transactions')).toBe('Per action')
    expect(detailCard('Log level')).toBe('Extended')
    await renderPreview({ groups: [{ ...group, name: 'Bare' }] }, { id: 'script-1', name: 'Api', protocol: 'http', script: { config: { base_url: '' }, actions: [] } })
    expect(detailCard('Auto transactions')).toBe('None')
    expect(detailCard('Log level')).toBe('Standard')
  })

  it('prints no defaulted think time or HTTP value for a partial row when the script is not loaded', async () => {
    const group = {
      name: 'Checkout', script_id: 'script-1', script_name: 'Checkout', protocol: 'http', vusers: 1,
      runtime_settings: { think_time: { mean_ms: 800 }, http: { version: '2' }, override_fields: ['think_time.mean_ms', 'http.version'] },
    }
    await renderPreview({ groups: [group], runtime_settings: { think_time: { mean_ms: 500 }, override_fields: ['think_time.mean_ms'] } })
    expect(detailCard('Think time')).toBe('Script think time with overridden fields (group override)')
    expect(settingCard('Think time')).toBe('Script think time with overridden fields')
    const http = detailCard('HTTP runtime') ?? ''
    expect(http).not.toContain('100 conns/host')
    expect(http).toContain('script conns/host')
    // Each part names the layer that decides it; the script's own part names none.
    expect(http).toBe('HTTP/2 required (no fallback) (group override) · script conns/host')
  })

  it('lays a partial think time row over the loaded script type', async () => {
    const group = {
      name: 'Checkout', script_id: 'script-1', script_name: 'Checkout', protocol: 'http', vusers: 1,
      runtime_settings: { think_time: { mean_ms: 800 }, override_fields: ['think_time.mean_ms'] },
    }
    await renderPreview({ groups: [group] }, { id: 'script-1', name: 'Checkout', protocol: 'http', script: { config: { think_time: { type: 'random', mean_ms: 300 } }, actions: [] } })
    expect(detailCard('Think time')).toBe('Random · 800 ms (group override)')
  })

  it.each([
    { name: 'a v1 http section omitting it', runtime: { http: { version: '2' } } },
    { name: 'a partial row listing it with no value', runtime: { http: {}, override_fields: ['http.max_conns_per_host'] } },
  ])('shows the engine connection default, not the script value, for $name', async ({ runtime }) => {
    const group = { name: 'Checkout', script_id: 'script-1', script_name: 'Checkout', protocol: 'http', vusers: 1, runtime_settings: runtime }
    await renderPreview({ groups: [group] }, { id: 'script-1', name: 'Checkout', protocol: 'http', script: { config: { http: { max_conns_per_host: 7 } }, actions: [] } })
    expect(detailCard('HTTP runtime')).toMatch(/ · 100 conns\/host \(group override\)$/)
  })

  it.each([
    { source: 'run_snapshot' as const, expected: 'Script values come from the copy compiled when this run was queued' },
    { source: 'library' as const, expected: 'The run executes the copy compiled when it was queued, so later library edits are not part of it.' },
  ])('says where the script values of a $source detail come from', async ({ source, expected }) => {
    const group = { name: 'Checkout', script_id: 'script-1', script_name: 'Checkout', protocol: 'http', vusers: 1 }
    await renderPreview({ groups: [group] }, { id: 'script-1', name: 'Checkout', protocol: 'http', source, script: { config: {}, actions: [] } })
    expect(container.querySelector('[data-testid="scenario-script-settings-source"]')?.textContent).toContain(expected)
  })

  it('names the layer of each HTTP runtime part when the group and the run decide different parts', async () => {
    const group = {
      name: 'Checkout', script_id: 'script-1', script_name: 'Checkout', protocol: 'http', vusers: 1,
      runtime_settings: { http: { version: '2' }, override_fields: ['http.version'] },
    }
    await renderPreview(
      { groups: [group], runtime_settings: { http: { max_conns_per_host: 12 }, override_fields: ['http.max_conns_per_host'] } },
      { id: 'script-1', name: 'Checkout', protocol: 'http', script: { config: { http: { max_conns_per_host: 7 } }, actions: [] } },
    )
    expect(detailCard('HTTP runtime')).toBe('HTTP/2 required (no fallback) (group override) · 12 conns/host (run default)')
  })
})
