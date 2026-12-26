// @vitest-environment jsdom

import { act, StrictMode, useEffect } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { ApiError } from '../hooks/apiClient'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import CreateTestModal from './CreateTestModal'
import { runtimePanelButton } from './runtimeTabs/groupEditorTestNavigation'
import { hasGoalModeConfiguration, validateGoalConfig } from './goalConfigValidation'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useNavigationGuard, useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { buildRuntimeSettingsDraft, buildScenarioDraftFromTest } from './scenarioDraftUtils'
import type { ScenarioDraft, TestSummary } from '../types'

const monitorRequest = vi.hoisted(() => vi.fn())
const confirmActionMock = vi.hoisted(() => vi.fn<(message: string, options?: unknown) => Promise<boolean>>(async () => true))
vi.mock('./ux/confirmAction', () => ({ confirmAction: confirmActionMock }))
vi.mock('../hooks/apiClient', async importOriginal => ({ ApiError: (await importOriginal<typeof import('../hooks/apiClient')>()).ApiError, request: monitorRequest }))

const apiMock = {
  estimateTest: vi.fn(),
  createTest: vi.fn(),
  // Keyed creates reach the createTest mock; intent tests assert the key.
  createTestKeyed: vi.fn(async (...args: [data: unknown, key?: string]): Promise<{ kind: 'created' | 'replayed'; resource: unknown }> => ({ kind: 'created', resource: await apiMock.createTest(args[0]) })),
  getSystemInventory: vi.fn(),
  listELKConnections: vi.fn(),
  listDynatraceConnections: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('./CreateTestCapacityPreview', () => ({
  default: () => <div data-testid="capacity-preview" />,
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('CreateTestModal', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    monitorRequest.mockImplementation((path: string) => Promise.resolve(path.includes('/analysis/capabilities') ? { monitoring_enabled: false } : []))
    vi.useFakeTimers()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.estimateTest.mockResolvedValue({
      duration: '1m',
      groups: [],
      assignment: { mode: 'auto' },
      footprint: {
        total_vusers: 10,
        duration: '1m',
        complexity_score: 1.2,
        estimated_cpu_cores: 0.1,
        estimated_memory_mb: 32,
        estimated_network_mbps: 1,
      },
      assignment_recommendation: {
        mode: 'auto',
        recommended_targets: ['gen-a'],
        summary: 'Auto-assignment recommends one host.',
      },
    })
    apiMock.createTest.mockResolvedValue({ id: 'test-1' })
    apiMock.listELKConnections.mockResolvedValue({ connections: [], count: 0 })
    apiMock.listDynatraceConnections.mockResolvedValue({ connections: [], count: 0 })
    apiMock.getSystemInventory.mockResolvedValue({
      execution_mode: 'distributed',
      controller: { id: 'controller-1', status: 'ready', address: ':8080', version: 'dev', execution_mode: 'distributed' },
      generators: [],
    })
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
    vi.useRealTimers()
  })

  it.each([
    ['inherit', undefined],
    ['off', []],
    ['custom', [{ source_id: 'elastic-metrics', required: true }, { source_id: 'opensearch-logs', required: false }]],
  ] as const)('preserves %s monitor bindings when revising a queued run', async (_mode, bindings) => {
    const initialScenario = weightedScenarioDraft()
    initialScenario.revisionContext = { projectId: 'p', sourceTestId: 'original', folderId: null, dataPools: [], monitorBindings: bindings?.map(binding => ({ ...binding })) }
    await act(async () => root.render(<CreateTestModal mode="revise-queued-run" scripts={[{ id: 'script-1', name: 'Checkout', protocol: 'http', created_at: '' } as never]} initialScenario={initialScenario} onClose={vi.fn()} onCreated={vi.fn()} />))
    await click('Create revised copy')
    const payload = apiMock.createTest.mock.calls[0][0]
    if (bindings === undefined) expect(payload).not.toHaveProperty('monitor_bindings')
    else expect(payload.monitor_bindings).toEqual(bindings)
  })

  it('allows several optional sources and an explicitly required source in the modal', async () => {
    monitorRequest.mockImplementation((path: string) => Promise.resolve(path.includes('/analysis/capabilities') ? { monitoring_enabled: true } : [
      { id: 'elastic-metrics', name: 'Elastic metrics', pack: 'elastic', enabled: true },
      { id: 'opensearch-logs', name: 'OpenSearch logs', pack: 'elastic', enabled: true },
    ]))
    await act(async () => root.render(<CreateTestModal projectId="p" scripts={[{ id: 'script-1', name: 'Checkout', protocol: 'http', created_at: '' } as never]} initialScenario={weightedScenarioDraft()} onClose={vi.fn()} onCreated={vi.fn()} />))
    const bindings = container.querySelector('[aria-label="Run monitor selection"]')!
    const mode = bindings.querySelector('select')!
    await act(async () => { mode.value = 'custom'; mode.dispatchEvent(new Event('change', { bubbles: true })) })
    const check = async (name: string) => {
      const input = Array.from(bindings.querySelectorAll('label')).find(label => label.textContent === name)!.querySelector<HTMLInputElement>('input')!
      await act(async () => input.click())
    }
    await check('Elastic metrics (elastic)')
    await check('OpenSearch logs (elastic)')
    await check('Require Elastic metrics readiness and complete evidence')
    await click('Create queued run')
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({ monitor_bindings: [{ source_id: 'elastic-metrics', required: true }, { source_id: 'opensearch-logs', required: false }] }))
  })

  it('places the metric SLA editor after the transaction SLAs, judges applicability from the run bindings and submits the layer', async () => {
    const paths: string[] = []
    monitorRequest.mockImplementation((path: string) => {
      paths.push(path)
      if (path.includes('/analysis/capabilities')) return Promise.resolve({ monitoring_enabled: true })
      if (path.includes('/metric-slas')) return Promise.resolve({
        defaults: [{ id: 'cpu', family: 'monitor', metric: 'cpu_usage', unit: 'percent', statistic: 'max', comparator: 'lt', threshold: 80, severity: 'fail', enabled: true }],
        settings_revision: 'r1', catalog: { route_latency: [], packs: [] }, monitoring_enabled: true,
        sources: [{ id: 'hosts', name: 'Linux hosts', pack: 'linux-hosts', enabled: true, dynamic: false, metrics: [{ metric: 'cpu_usage', unit: 'percent', display_name: 'CPU usage' }] }],
        limits: { max_defaults: 64, max_overrides: 64, max_additional: 64, max_reported_series: 20, default_min_coverage_pct: 95 },
      })
      return Promise.resolve([])
    })
    const initialScenario = weightedScenarioDraft()
    initialScenario.revisionContext = { projectId: 'p', sourceTestId: 'original', folderId: null, dataPools: [], monitorBindings: [{ source_id: 'hosts', required: false }] }
    await act(async () => root.render(<CreateTestModal projectId="p" scripts={[{ id: 'script-1', name: 'Checkout', protocol: 'http', created_at: '' } as never]} initialScenario={initialScenario} onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const editor = container.querySelector('fieldset[aria-label="Metric SLAs"]')!
    expect(editor).not.toBeNull()
    expect(paths).toContain('/projects/p/metric-slas')
    // Directly after the transaction SLA panel, before the run's monitor selection.
    const bindings = container.querySelector('[aria-label="Run monitor selection"]')
    if (bindings) expect(editor.compareDocumentPosition(bindings) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // The hint reads the run's own bindings (the attached "hosts" source reports the metric).
    expect(editor.textContent).toContain('Reported by Linux hosts')
    const choice = editor.querySelector<HTMLSelectElement>('[data-metric-sla-default="cpu"] select')!
    await act(async () => { choice.value = 'off'; choice.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(editor.textContent).toContain('Off in this run')
    await click('Create queued run')
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({ goal_config: expect.objectContaining({ metric_slas: { overrides: { cpu: { disabled: true } } } }) }))
  })

  it('keeps the submit buttons disabled while a metric SLA override has no limit', async () => {
    monitorRequest.mockImplementation((path: string) => Promise.resolve(path.includes('/analysis/capabilities') ? { monitoring_enabled: false } : path.includes('/metric-slas') ? {
      defaults: [{ id: 'route', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true }],
      settings_revision: 'r1', catalog: { route_latency: [], packs: [] }, monitoring_enabled: false, sources: [],
      limits: { max_defaults: 64, max_overrides: 64, max_additional: 64, max_reported_series: 20, default_min_coverage_pct: 95 },
    } : []))
    await act(async () => root.render(<CreateTestModal projectId="p" scripts={[{ id: 'script-1', name: 'Checkout', protocol: 'http', created_at: '' } as never]} initialScenario={weightedScenarioDraft()} onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const choice = container.querySelector<HTMLSelectElement>('[data-metric-sla-default="route"] select')!
    await act(async () => { choice.value = 'override'; choice.dispatchEvent(new Event('change', { bubbles: true })) })
    const limit = container.querySelector<HTMLInputElement>('[aria-label="Default 1 override limit (ms)"]')!
    expect(limit.value).toBe('100')
    const submit = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Create queued run'))!
    expect(submit().disabled).toBe(false)
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(limit, ''); limit.dispatchEvent(new Event('input', { bubbles: true })) })
    expect(submit().disabled).toBe(true)
    expect(container.textContent).toContain('Enter a limit.')
  })

  it('submits richer runtime overrides in the create payload', async () => {
    const onCreated = vi.fn()

    await act(async () => {
      root.render(
        <CreateTestModal
          scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]}
          onClose={vi.fn()}
          onCreated={onCreated}
        />,
      )
    })

    await act(async () => {
      vi.advanceTimersByTime(300)
      await Promise.resolve()
    })

    // The test-level overrides mount the shared runtime editor: drive its tabs.
    const clickRuntimeTab = async (label: string) => {
      const tab = runtimePanelButton(container, label)
      await act(async () => {
        tab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
    }
    const controlByLabel = <T extends HTMLElement>(labelText: string, selector: string): T | undefined =>
      Array.from(container.querySelectorAll('label'))
        .find(label => label.textContent?.includes(labelText))
        ?.querySelector(selector) as T | undefined

    await clickRuntimeTab('Iteration pacing')
    const pacingSelect = controlByLabel<HTMLSelectElement>('Pacing mode', 'select')
    expect(pacingSelect).toBeTruthy()
    if (!pacingSelect) return
    await act(async () => {
      pacingSelect.value = 'fixed_delay'
      pacingSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const delayInput = controlByLabel<HTMLInputElement>('Post-iteration delay (ms)', 'input')
    expect(delayInput).toBeTruthy()
    if (!delayInput) return
    await act(async () => {
      setInputValue(delayInput, '1200')
    })

    await clickRuntimeTab('Think time')
    const distributionSelect = controlByLabel<HTMLSelectElement>('Think time mode', 'select')
    expect(distributionSelect).toBeTruthy()
    if (!distributionSelect) return
    await act(async () => {
      distributionSelect.value = 'fixed'
      distributionSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const thinkTimeInput = controlByLabel<HTMLInputElement>('Mean delay (ms)', 'input')
    expect(thinkTimeInput).toBeTruthy()
    if (!thinkTimeInput) return
    await act(async () => {
      setInputValue(thinkTimeInput, '900')
    })

    await clickRuntimeTab('Error handling')
    const continueOnErrorSelect = container.querySelector('select[aria-label="Continue iteration on action error"]') as HTMLSelectElement | null
    const snapshotOnErrorSelect = container.querySelector('[data-override-path="error_handling.snapshot_on_error"] select') as HTMLSelectElement | null
    expect(continueOnErrorSelect).toBeTruthy()
    expect(snapshotOnErrorSelect).toBeTruthy()
    if (!continueOnErrorSelect || !snapshotOnErrorSelect) return
    // Continue-on-error is enabled for every scenario unless it is explicitly
    // disabled (a group's script may), so the field starts inheriting; choosing Disabled is
    // the explicit opt-out, which has to reach the payload as a literal false
    // rather than as silence.
    expect(continueOnErrorSelect.value).toBe('')
    expect(continueOnErrorSelect.selectedOptions[0]?.textContent).toBe('Inherit (on unless a script disables it)')
    expect(snapshotOnErrorSelect.value).toBe('')
    await act(async () => {
      continueOnErrorSelect.value = 'false'
      continueOnErrorSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      snapshotOnErrorSelect.value = 'true'
      snapshotOnErrorSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const submitButton = Array.from(container.querySelectorAll('button')).find(
      button => button.textContent?.includes('Create queued run'),
    ) as HTMLButtonElement | undefined

    expect(submitButton).toBeTruthy()
    if (!submitButton) {
      return
    }

    await act(async () => {
      submitButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      duration: '1m',
      scenario_mode: 'vuser_driven',
      runtime_settings: expect.objectContaining({
        pacing: { type: 'fixed_delay', delay_ms: 1200 },
        think_time: expect.objectContaining({ type: 'fixed', mean_ms: 900 }),
        error_handling: expect.objectContaining({ continue_on_error: false, snapshot_on_error: true }),
      }),
    }))
    const payload = apiMock.createTest.mock.calls[0][0] as { runtime_settings?: { override_fields?: string[] } }
    expect(payload.runtime_settings?.override_fields).toEqual(expect.arrayContaining([
      'error_handling.continue_on_error',
      'error_handling.snapshot_on_error',
    ]))
    expect(onCreated).toHaveBeenCalledWith({ id: 'test-1' })
  })

  it('submits a per-group runtime override edited in the group drawer as a partial row', async () => {
    const scripts = [{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '', script: { name: 'Checkout Script', protocol: 'http', config: { pacing: { type: 'none' } }, actions: [] } }]
    await act(async () => {
      root.render(<CreateTestModal scripts={scripts as never} onClose={vi.fn()} onCreated={vi.fn()} />)
    })
    await act(async () => { vi.advanceTimersByTime(300); await Promise.resolve() })
    const open = container.querySelector('[data-testid="create-test-group-0-runtime-settings"]') as HTMLButtonElement
    expect(open).toBeTruthy()
    await act(async () => { open.click() })
    const drawer = document.querySelector('[data-testid="create-test-group-runtime-dialog"]') as HTMLElement
    expect(drawer).toBeTruthy()
    const tab = runtimePanelButton(drawer, 'Iteration pacing')
    await act(async () => { tab.click() })
    const pacing = Array.from(drawer.querySelectorAll('label')).find(label => label.textContent?.includes('Pacing mode'))?.querySelector('select') as HTMLSelectElement
    await act(async () => { pacing.value = 'fixed_delay'; pacing.dispatchEvent(new Event('change', { bubbles: true })) })
    await act(async () => { (Array.from(drawer.querySelectorAll('button')).find(button => button.textContent === 'Apply to group') as HTMLButtonElement).click() })
    expect(document.querySelector('[data-testid="create-test-group-runtime-dialog"]')).toBeNull()
    expect(container.querySelector('[data-testid="create-test-group-0-runtime-overrides"]')).toBeTruthy()
    await click('Create queued run')
    const payload = apiMock.createTest.mock.calls[0][0] as { groups: Array<{ runtime_settings?: { override_fields?: string[]; pacing?: { type?: string } } }> }
    expect(payload.groups[0].runtime_settings?.override_fields).toEqual(['pacing.type'])
    expect(payload.groups[0].runtime_settings?.pacing?.type).toBe('fixed_delay')
  })

  describe('group drawer on a group whose runtime row owns the iteration', () => {
    const scripts = [{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '', script: { name: 'Checkout Script', protocol: 'http', config: { pacing: { type: 'none' } }, actions: [] } }]
    type GroupPayload = { iterations?: number; runtime_settings?: { override_fields?: string[]; pacing?: { type?: string }; run_logic?: { iterations?: number }; log?: { level?: string } } }

    async function openDrawer() {
      const initialScenario: ScenarioDraft = {
        ...weightedScenarioDraft(),
        assignment: { mode: 'auto' },
        groups: [{
          ...weightedScenarioDraft().groups[0],
          iterations: 10,
          iterationPayloadSource: 'runtime',
          runtimeSettings: buildRuntimeSettingsDraft({ run_logic: { iterations: 10 }, log: { level: 'extended' }, override_fields: ['run_logic.iterations', 'log.level'] } as never),
        }],
      }
      await act(async () => {
        root.render(<CreateTestModal scripts={scripts as never} initialScenario={initialScenario} onClose={vi.fn()} onCreated={vi.fn()} />)
      })
      await act(async () => { vi.advanceTimersByTime(300); await Promise.resolve() })
      await act(async () => { (container.querySelector('[data-testid="create-test-group-0-runtime-settings"]') as HTMLButtonElement).click() })
      const drawer = document.querySelector('[data-testid="create-test-group-runtime-dialog"]') as HTMLElement
      expect(drawer).toBeTruthy()
      return drawer
    }
    async function clickIn(scope: ParentNode, label: string) {
      const button = Array.from(scope.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent?.trim() === label || candidate.getAttribute('aria-label') === label)
      expect(button, label).toBeTruthy()
      await act(async () => { button!.click() })
    }
    async function editPacing(drawer: HTMLElement) {
      const pacing = Array.from(drawer.querySelectorAll('label')).find(label => label.textContent?.includes('Pacing mode'))?.querySelector('select') as HTMLSelectElement
      await act(async () => { pacing.value = 'fixed_delay'; pacing.dispatchEvent(new Event('change', { bubbles: true })) })
    }
    async function applyAndSubmit(drawer: HTMLElement): Promise<GroupPayload> {
      await clickIn(drawer, 'Apply to group')
      expect(document.querySelector('[data-testid="create-test-group-runtime-dialog"]')).toBeNull()
      await click('Create queued run')
      return (apiMock.createTest.mock.calls[0][0] as { groups: GroupPayload[] }).groups[0]
    }

    it('keeps both the drawer edit and the runtime iteration', async () => {
      const drawer = await openDrawer()
      await act(async () => { runtimePanelButton(drawer, 'Iteration pacing').click() })
      await editPacing(drawer)
      const group = await applyAndSubmit(drawer)
      expect(group.runtime_settings?.override_fields).toEqual(['run_logic.iterations', 'log.level', 'pacing.type'])
      expect(group.runtime_settings?.pacing?.type).toBe('fixed_delay')
      expect(group.runtime_settings?.run_logic?.iterations).toBe(10)
      expect(group.runtime_settings?.log?.level).toBe('extended')
      // The row owns the iteration, so it is never sent twice.
      expect(group.iterations).toBeUndefined()
    })

    it('resets the iteration alongside another drawer edit and keeps the other override', async () => {
      const drawer = await openDrawer()
      await clickIn(drawer, 'Reset to inherited (Iterations per VUser)')
      await act(async () => { runtimePanelButton(drawer, 'Iteration pacing').click() })
      await editPacing(drawer)
      const group = await applyAndSubmit(drawer)
      expect(group.runtime_settings?.override_fields).toEqual(['log.level', 'pacing.type'])
      expect(group.runtime_settings?.pacing?.type).toBe('fixed_delay')
      expect(group.runtime_settings?.log?.level).toBe('extended')
      expect(group.runtime_settings?.run_logic?.iterations).toBeUndefined()
      expect(group.iterations).toBeUndefined()
    })

    it('clears the whole row when every override is reset', async () => {
      const drawer = await openDrawer()
      await clickIn(drawer, 'Reset to inherited (Iterations per VUser)')
      await clickIn(drawer, 'Reset to inherited (VUser log level)')
      const group = await applyAndSubmit(drawer)
      expect(group.runtime_settings).toBeUndefined()
      expect(group.iterations).toBeUndefined()
    })
  })

  it('blocks an observer setup above the backend diagnostic envelope', async () => {
    const initialScenario: ScenarioDraft = {
      ...weightedScenarioDraft(),
      groups: [{
        ...weightedScenarioDraft().groups[0],
        scriptId: 'script-browser',
        role: 'observer',
        vusers: 11,
      }],
    }
    await act(async () => {
      root.render(
        <CreateTestModal
          scripts={[{ id: 'script-browser', name: 'Browser Journey', protocol: 'browser', created_at: '2026-05-12T00:00:00Z' } as never]}
          initialScenario={initialScenario}
          onClose={vi.fn()}
          onCreated={vi.fn()}
        />,
      )
    })

    await act(async () => {
      container.querySelector('form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
    })

    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('observer canaries must use between 1 and 5 VUsers')
  })

  it('sends a device group with a count of 0, and refuses a load-role one at a target TPS', async () => {
    const phones = { id: 'script-phones', name: 'Phones', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: { devices: [{ name: 'Pixel 8' }, { name: 'Pixel 7' }] } } } } as never
    const http = { id: 'script-1', name: 'Checkout', protocol: 'http', created_at: '' } as never
    const draft = (role: 'observer' | 'load', patch: Partial<ScenarioDraft> = {}): ScenarioDraft => ({
      ...weightedScenarioDraft(),
      assignment: { mode: 'auto' },
      groups: [weightedScenarioDraft().groups[0], { ...weightedScenarioDraft().groups[0], name: 'Phones', scriptId: 'script-phones', role, vusers: 1 }],
      ...patch,
    })
    await act(async () => root.render(<CreateTestModal scripts={[http, phones]} initialScenario={draft('observer')} onClose={vi.fn()} onCreated={vi.fn()} />))
    expect(Array.from(container.querySelectorAll('input')).some(input => input.value === '2 devices, 2 VUsers')).toBe(true)
    await click('Create queued run')
    expect(apiMock.createTest.mock.calls[0][0].groups.map((group: { vusers: number }) => group.vusers)).toEqual([10, 0])

    apiMock.createTest.mockClear()
    await act(async () => root.render(<CreateTestModal key="goal" scripts={[http, phones]} initialScenario={draft('load', { scenarioMode: 'goal_oriented', goalConfig: { target_average_tps: 20 } })} onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => {
      container.querySelector('form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
    })
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Phones: a target TPS')
  })

  it.each(['script', 'role'] as const)('gives a load group its VUsers back after a device list, by %s', async way => {
    const phones = { id: 'script-phones', name: 'Phones', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: { devices: [{ name: 'A' }, { name: 'B' }, { name: 'C' }] } } } } as never
    const plain = { id: 'script-plain', name: 'Plain phone', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: {} } } } as never
    const http = { id: 'script-1', name: 'Checkout', protocol: 'http', created_at: '' } as never
    const draft: ScenarioDraft = { ...weightedScenarioDraft(), assignment: { mode: 'auto' }, groups: [{ ...weightedScenarioDraft().groups[0], vusers: 10 }] }
    await act(async () => root.render(<CreateTestModal scripts={[http, phones, plain]} initialScenario={draft} onClose={vi.fn()} onCreated={vi.fn()} />))
    const pick = (option: string, value: string) => act(async () => {
      const select = Array.from(container.querySelectorAll<HTMLSelectElement>('.group-row select')).find(item => Array.from(item.options).some(entry => entry.value === option))!
      select.value = value
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await pick('script-phones', 'script-phones')
    expect(Array.from(container.querySelectorAll('input')).some(input => input.value === '3 devices, 3 VUsers')).toBe(true)
    if (way === 'role') {
      await pick('observer', 'load')
      await pick('script-plain', 'script-plain')
    } else {
      await pick('script-1', 'script-1')
    }
    expect(container.querySelector<HTMLInputElement>('.group-row input[type="number"]')?.value).toBe('10')
  })

  it('applies the one-device rule to an unchanged group of the run being revised', async () => {
    const ipad = { id: 'script-ipad', name: 'iPad Search', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: {} } } } as never
    const run = (group: object) => buildScenarioDraftFromTest({
      id: 'run-1', name: 'iPad run', status: 'queued', duration: '5m', scenario_mode: 'vuser_driven', groups: [{ name: 'iPads', script_id: 'script-ipad', role: 'observer', vusers: 1, initialization: 'at_runtime', ...group }],
    } as never)
    const atOnce = () => Array.from(container.querySelectorAll<HTMLOptionElement>('.group-row option')).find(option => option.value === 'at_once')!
    await act(async () => root.render(<CreateTestModal mode="revise-queued-run" scripts={[ipad]} initialScenario={run({ single_device_count: 1 })} onClose={vi.fn()} onCreated={vi.fn()} />))
    expect([atOnce().disabled, atOnce().textContent]).toEqual([true, 'At once (not with one device)'])
    // More than one device may share one initialization.
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('.group-row input[type="number"]')!, '2'))
    expect(atOnce().disabled).toBe(false)

    // One device that kept its stages runs an open workload: they stay.
    const stages = [{ type: 'hold', duration: '5m', target_vusers: 1 }]
    await act(async () => root.render(<CreateTestModal key="open" mode="revise-queued-run" scripts={[]} initialScenario={run({ single_device_count: 1, stages })} onClose={vi.fn()} onCreated={vi.fn()} />))
    expect(atOnce().disabled).toBe(false)
    expect(container.textContent).not.toContain('This group runs one device')
  })

  it('sends the stages and initialization of one device for the run to say what it leaves out', async () => {
    const ipad = { id: 'script-ipad', name: 'iPad Search', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: {} } } } as never
    const stages = [{ type: 'hold' as const, duration: '5m', target_vusers: 1 }]
    const draft: ScenarioDraft = { ...weightedScenarioDraft(), assignment: { mode: 'auto' }, groups: [{ ...weightedScenarioDraft().groups[0], scriptId: 'script-ipad', role: 'observer', vusers: 1, initialization: 'at_once', stages }] }
    await act(async () => root.render(<CreateTestModal scripts={[ipad]} initialScenario={draft} onClose={vi.fn()} onCreated={vi.fn()} />))
    expect(container.querySelector('.group-stages-note')?.textContent).not.toContain('kept')
    await click('Create queued run')
    expect(apiMock.createTest.mock.calls[0][0].groups[0]).toMatchObject({ vusers: 1, initialization: 'at_once', stages })
  })

  it('brings the stages of a group back at the size typed after one device hid them', async () => {
    const ipad = { id: 'script-ipad', name: 'iPad Search', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: {} } } } as never
    const http = { id: 'script-1', name: 'Checkout', protocol: 'http', created_at: '' } as never
    const stages = [{ type: 'ramp_up' as const, duration: '1m', target_vusers: 10 }, { type: 'hold' as const, duration: '5m', target_vusers: 20 }]
    const draft: ScenarioDraft = { ...weightedScenarioDraft(), assignment: { mode: 'auto' }, groups: [{ ...weightedScenarioDraft().groups[0], vusers: 20, stages }] }
    await act(async () => root.render(<CreateTestModal scripts={[http, ipad]} initialScenario={draft} onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => {
      const select = Array.from(container.querySelectorAll<HTMLSelectElement>('.group-row select')).find(item => Array.from(item.options).some(entry => entry.value === 'script-ipad'))!
      select.value = 'script-ipad'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const count = () => container.querySelector<HTMLInputElement>('.group-row input[type="number"]')!
    await act(async () => setInputValue(count(), '1'))
    expect(container.textContent).toContain('This group runs one device, so load stages do not apply to it')
    const ramps = ['Ramp-up', 'Ramp-down'].map(name => Array.from(container.querySelectorAll('.group-row label, .group-row .duration-field')).find(item => item.textContent?.startsWith(name))!.querySelector('input')!)
    expect(ramps.map(input => input.disabled)).toEqual([true, true])
    for (const input of [...ramps, count()]) {
      expect(document.getElementById(input.getAttribute('aria-describedby') || '')?.textContent).toContain('The new run leaves its stages out, and its ramps are off. To run the stages, set more VUsers.')
    }
    await act(async () => setInputValue(count(), '12'))
    expect([...ramps, count()].map(input => input.getAttribute('aria-describedby'))).toEqual([null, null, null])
    await click('Create queued run')
    expect(container.querySelector('[role="alert"]')?.textContent ?? '').not.toContain('peak stage target')
    expect(apiMock.createTest.mock.calls[0][0].groups[0]).toMatchObject({ vusers: 12, stages: [{ target_vusers: 6 }, { target_vusers: 12 }] })
  })

  it.each([
    ['traffic profile', 'iPad Search: a traffic profile cannot drive a group with a device list'],
    ['capacity sweep', 'iPad Search: a capacity sweep cannot change the VUsers of a group with a device list'],
  ])('finds a %s set for the name an unnamed device group runs under', async (kind, problem) => {
    const phones = { id: 'script-phones', name: 'iPad Search', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: { devices: [{ name: 'A' }] } } } } as never
    const draft: ScenarioDraft = {
      ...weightedScenarioDraft(), assignment: { mode: 'auto' },
      groups: [{ ...weightedScenarioDraft().groups[0], name: '', scriptId: 'script-phones', role: 'observer' }],
      ...(kind === 'capacity sweep' ? { goalConfig: { workload_shape_config: { capacity_sweep: { group: 'iPad Search', levels: [2, 4], measure_duration: '1m' } } } } : {
        trafficProfile: { version: 1, runtime_target: 'vusers', mappings: [{ series_key: 'a', group_name: 'iPad Search', peak_target: 2, points: [{ offset_ms: 0, target: 2 }] }] } as never,
      }),
    }
    await act(async () => root.render(<CreateTestModal scripts={[phones]} initialScenario={draft} onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => {
      container.querySelector('form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
    })
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain(problem)
  })

  it('blocks aggregate staged demand above the backend one-million VUser limit', async () => {
    const initialScenario: ScenarioDraft = {
      ...weightedScenarioDraft(),
      assignment: { mode: 'auto' },
      groups: [
        { ...weightedScenarioDraft().groups[0], name: 'Browse', scriptId: 'script-1', vusers: 600_000 },
        {
          ...weightedScenarioDraft().groups[0],
          name: 'Checkout',
          scriptId: 'script-2',
          vusers: 400_001,
          stages: [{ type: 'hold', duration: '2m', target_vusers: 400_001 }],
        },
      ],
    }
    await act(async () => {
      root.render(
        <CreateTestModal
          scripts={[
            { id: 'script-1', name: 'Browse Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never,
            { id: 'script-2', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never,
          ]}
          initialScenario={initialScenario}
          onClose={vi.fn()}
          onCreated={vi.fn()}
        />,
      )
    })

    await act(async () => {
      container.querySelector('form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
    })

    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('aggregate peak demand cannot exceed 1,000,000 VUsers')
  })

  it('shows and preserves a weighted queued-run assignment on a no-op revision', async () => {
    const initialScenario = weightedScenarioDraft()
    await act(async () => {
      root.render(
        <CreateTestModal
          scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]}
          initialScenario={initialScenario}
          onClose={vi.fn()}
          onCreated={vi.fn()}
        />,
      )
    })

    const placement = container.querySelector('[aria-label="Scenario generator placement"]')
    const weighted = Array.from(placement?.querySelectorAll('label') || [])
      .find(label => label.textContent?.includes('Region-weighted placement'))
    const auto = Array.from(placement?.querySelectorAll('label') || [])
      .find(label => label.textContent?.includes('Automatic placement'))
    expect(weighted?.querySelector('input')?.checked).toBe(true)
    expect(auto?.querySelector('input')?.checked).toBe(false)
    expect(container.textContent).toContain('east=70, west=30')

    await click('Create queued run')
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      assignment: {
        mode: 'region_weighted',
        region_weights: { east: 70, west: 30 },
        tolerate_generator_loss: true,
      },
    }))
  })

  it('authors the complete queued-run root placement instead of preserving weighted values read-only', async () => {
    await act(async () => {
      root.render(
        <CreateTestModal
          scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]}
          initialScenario={weightedScenarioDraft()}
          onClose={vi.fn()}
          onCreated={vi.fn()}
        />,
      )
    })

    const placement = container.querySelector('[aria-label="Scenario generator placement"]')
    expect(Array.from(placement?.querySelectorAll('label') || []).map(label => label.textContent)).toEqual(expect.arrayContaining([
      expect.stringContaining('Automatic placement'),
      expect.stringContaining('Pin to host(s)'),
      expect.stringContaining('Region-weighted placement'),
      expect.stringContaining('Load-zone-weighted placement'),
      expect.stringContaining('Require capability'),
    ]))

    const eastWeight = placement?.parentElement?.querySelector<HTMLInputElement>('[aria-label="Region east weight"]')
    const lossTolerance = Array.from(placement?.parentElement?.querySelectorAll('label') || [])
      .find(label => label.textContent?.includes('Tolerate generator loss'))
      ?.querySelector<HTMLInputElement>('input')
    expect(eastWeight).toBeTruthy()
    expect(lossTolerance?.checked).toBe(true)
    expect(lossTolerance).toBeTruthy()
    if (!eastWeight || !lossTolerance) return

    await act(async () => {
      setInputValue(eastWeight, '80')
      lossTolerance.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await click('Create queued run')

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      assignment: {
        mode: 'region_weighted',
        region_weights: { east: 80, west: 30 },
      },
    }))
  })

  it('clears queued-run weighting when the operator explicitly chooses auto', async () => {
    await act(async () => {
      root.render(
        <CreateTestModal
          scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]}
          initialScenario={weightedScenarioDraft()}
          onClose={vi.fn()}
          onCreated={vi.fn()}
        />,
      )
    })

    await clickPlacementMode('Automatic placement')
    await click('Create queued run')
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      assignment: { mode: 'auto', tolerate_generator_loss: true },
    }))
  })

  it('preserves hierarchy provenance and the data-pool snapshot on a queued-run revision', async () => {
    const initialScenario = {
      ...weightedScenarioDraft(),
      revisionContext: {
        sourceTestId: 'test-original',
        applicationId: 'application-original',
        releaseId: 'release-original',
        scenarioId: 'scenario-original',
        projectId: 'project-original',
        folderId: null,
        dataPools: [{
          id: 'binding-original',
          scenario_id: 'scenario-original',
          pool_id: 'pool-original',
          pool_name: 'Original Orders',
          alias: 'orders',
          access_mode: 'read_only',
          selection_strategy: 'sequential',
        }],
      },
    } as never

    await act(async () => {
      root.render(
        <CreateTestModal
          scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]}
          projectId="project-current"
          folderId="folder-current"
          initialScenario={initialScenario}
          mode="revise-queued-run"
          onClose={vi.fn()}
          onCreated={vi.fn()}
        />,
      )
    })

    await click('Create revised copy')

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      application_id: 'application-original',
      release_id: 'release-original',
      scenario_id: 'scenario-original',
      revision_source_test_id: 'test-original',
      project_id: 'project-original',
      folder_id: null,
      data_pools: [{
        id: 'binding-original',
        scenario_id: 'scenario-original',
        pool_id: 'pool-original',
        pool_name: 'Original Orders',
        alias: 'orders',
        access_mode: 'read_only',
        selection_strategy: 'sequential',
      }],
    }))
  })

  it('submits the complete queued-copy snapshot after an actual unrelated name edit', async () => {
    const sections = { results: { message_detail: { mode: 'off' as const, include_resources: false, sample_rate: 0, max_items: 0 }, property_analytics: [{ name: 'category', extraction: 'category', values: ['original'] }] }, websocket: { callback_interval_ms: 0, compression: false, reconnect: false } }
    const source: TestSummary = { id: 'queued-source', project_id: 'project-original', application_id: 'application-original', release_id: 'release-original', name: 'Original queued source', status: 'QUEUED', created_at: '2026-10-05T00:00:00Z', duration: '1m', total_vusers: 5, scenario_mode: 'vuser_driven', runtime_settings: sections, goal_config: { transaction_response_time_sla_ms: 0.001, workload_shape_config: { closed_vuser: { scope: 'scenario', scenario: { peak_vusers: 5, ramp_up: '3s', sustain: '57s', ramp_down_enabled: false, ramp_down: '0s' } } } }, groups: [
      { name: 'orders', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', role: 'load', vusers: 3, ramp_up: '3s', ramp_down: '4s', start_offset: '1s', transaction_response_time_sla_ms: 1250, initialization: 'at_once', runtime_settings: sections },
      { name: 'staged', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', role: 'load', vusers: 2, start_offset: '2s', transaction_response_time_sla_ms: 1500, stages: [{ type: 'hold', duration: '50s', target_vusers: 2 }], initialization: 'at_runtime', runtime_settings: { results: {}, websocket: {} } },
    ] }
    const before = structuredClone(source)
    await act(async () => root.render(<CreateTestModal scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: source.created_at } as never]} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    const name = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Scenario Name'))?.querySelector('input')
    expect(name).toBeDefined()
    await act(async () => setInputValue(name!, 'Revised name only'))
    await click('Create revised copy')
    expect(container.querySelector('[role="alert"]')?.textContent || Array.from(container.querySelectorAll<HTMLInputElement>('input')).filter(input => !input.checkValidity()).map(input => `${input.outerHTML}:${input.validationMessage}`).join('\n')).toBe('')
    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    const sent = JSON.parse(JSON.stringify(apiMock.createTest.mock.calls[0][0]))
    expect(sent).toMatchObject({ name: 'Revised name only', revision_source_test_id: source.id, project_id: source.project_id, application_id: source.application_id, release_id: source.release_id, runtime_settings: sections, goal_config: source.goal_config })
    expect(sent.groups).toMatchObject([{ name: 'orders', ramp_up: '3s', ramp_down: '4s', start_offset: '1s', transaction_response_time_sla_ms: 1250, initialization: 'at_once', runtime_settings: sections }, { name: 'staged', start_offset: '2s', transaction_response_time_sla_ms: 1500, stages: source.groups[1].stages, initialization: 'at_runtime', runtime_settings: { results: {}, websocket: {} } }])
    expect(source).toEqual(before)
    apiMock.createTest.mock.calls[0][0].runtime_settings.results.property_analytics[0].values[0] = 'copy-only'
    expect(source.runtime_settings?.results?.property_analytics?.[0].values).toEqual(['original'])
  })

  it('retains safe source capture IDs through strict mount, unrelated edit and actual copy submission', async () => {
    apiMock.listELKConnections.mockResolvedValue({ connections: [{ id: 'source-elk', name: 'Source logs', enabled: true, status: 'ready' }], count: 1 })
    // The actual modern response distinguishes legacy configuration from native readiness.
    apiMock.listDynatraceConnections.mockResolvedValue({ connections: [{ id: 'source-dt', name: 'Source SaaS', status: 'unverified', legacy_capture_status: 'ready' }], count: 1 })
    const source = captureSource()
    const before = structuredClone(source)
    await act(async () => root.render(<StrictMode><CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} /></StrictMode>))
    expect(captureSelect('Elastic log capture').value).toBe('source-elk')
    expect(captureSelect('Dynatrace SaaS capture').value).toBe('source-dt')
    expect(captureSelect('Dynatrace SaaS capture').selectedOptions[0].textContent).toBe('Source SaaS')
    expect(apiMock.listELKConnections).toHaveBeenCalledWith('project-original')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!, 'Renamed capture copy'))
    await click('Create revised copy')
    expect(apiMock.createTest).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ elk_capture: { connection_id: 'source-elk' }, dynatrace_capture: { connection_id: 'source-dt' } }))
    expect(source).toEqual(before)
  })

  it.each(['missing', 'failed'] as const)('retains %s source selections until capture is explicitly turned off', async failure => {
    if (failure === 'failed') {
      apiMock.listELKConnections.mockRejectedValue(new Error('List unavailable'))
      apiMock.listDynatraceConnections.mockRejectedValue(new Error('List unavailable'))
    }
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(captureSource())} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    const submit = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Create revised copy'))!
    for (const label of ['Elastic log capture', 'Dynatrace SaaS capture']) {
      const select = captureSelect(label)
      expect(select.value).not.toBe('')
      expect(select.selectedOptions[0].textContent).toContain('review required')
    }
    expect(submit.disabled).toBe(true)
    expect(apiMock.createTest).not.toHaveBeenCalled()
    for (const label of ['Elastic log capture', 'Dynatrace SaaS capture']) await act(async () => { const select = captureSelect(label); select.value = ''; select.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(submit.disabled).toBe(false)
    await click('Create revised copy')
    expect(apiMock.createTest).toHaveBeenCalledOnce()
    expect(apiMock.createTest.mock.calls[0][0]).not.toHaveProperty('elk_capture')
    expect(apiMock.createTest.mock.calls[0][0]).not.toHaveProperty('dynatrace_capture')
  })

  it('retains source capture review when peer listing APIs are unavailable', async () => {
    const originalELK = apiMock.listELKConnections
    const originalDynatrace = apiMock.listDynatraceConnections
    Reflect.deleteProperty(apiMock, 'listELKConnections')
    Reflect.deleteProperty(apiMock, 'listDynatraceConnections')
    try {
      await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(captureSource())} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
      expect(captureSelect('Elastic log capture').value).toBe('source-elk')
      expect(captureSelect('Dynatrace SaaS capture').value).toBe('source-dt')
      expect(container.textContent).toContain('review required')
      expect(Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Create revised copy'))?.disabled).toBe(true)
      expect(apiMock.createTest).not.toHaveBeenCalled()
    } finally {
      Reflect.set(apiMock, 'listELKConnections', originalELK)
      Reflect.set(apiMock, 'listDynatraceConnections', originalDynatrace)
    }
  })

  it('clears capture IDs only on a real project change and ignores old project list completions', async () => {
    let finishOld!: (value: { connections: { id: string; name: string; status: string }[]; count: number }) => void
    apiMock.listELKConnections.mockImplementation((project: string) => project === 'project-old' ? Promise.resolve({ connections: [{ id: 'old-elk', name: 'Old logs', enabled: true, status: 'ready' }], count: 1 }) : Promise.resolve({ connections: [], count: 0 }))
    apiMock.listDynatraceConnections.mockImplementation((project: string) => project === 'project-old' ? Promise.resolve({ connections: [{ id: 'old-dt', name: 'Old SaaS', status: 'ready' }], count: 1 }) : Promise.resolve({ connections: [], count: 0 }))
    const render = async (project: string) => { await act(async () => root.render(<CreateTestModal projectId={project} scripts={captureScripts} onClose={vi.fn()} onCreated={vi.fn()} />)) }
    await render('project-old')
    for (const [label, id] of [['Elastic log capture', 'old-elk'], ['Dynatrace SaaS capture', 'old-dt']]) await act(async () => { const select = captureSelect(label); select.value = id; select.dispatchEvent(new Event('change', { bubbles: true })) })
    await render('project-old')
    expect(captureSelect('Elastic log capture').value).toBe('old-elk')
    // Start an old-project refresh, then move scope before it completes.
    apiMock.listELKConnections.mockImplementation((project: string) => project === 'project-old' ? new Promise(resolve => { finishOld = resolve }) : Promise.resolve({ connections: [], count: 0 }))
    await render('project-intermediate')
    await render('project-old')
    await render('project-new')
    expect(captureSelect('Elastic log capture').value).toBe('')
    expect(captureSelect('Dynatrace SaaS capture').value).toBe('')
    await act(async () => finishOld({ connections: [{ id: 'old-elk', name: 'Stale old logs', status: 'ready' }], count: 1 }))
    expect(container.textContent).not.toContain('Stale old logs')
    await click('Create queued run')
    expect(apiMock.createTest.mock.calls[0][0].project_id).toBe('project-new')
    expect(apiMock.createTest.mock.calls[0][0]).not.toHaveProperty('elk_capture')
    expect(apiMock.createTest.mock.calls[0][0]).not.toHaveProperty('dynatrace_capture')
  })

  it.each([true, false])('submits an empty queued-copy goal only when clearing an originally present config (%s)', async hadConfig => {
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, scenario_mode: 'goal_oriented', ...(hadConfig ? { goal_config: { p95_latency_ms: 1000 } } : {}) } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    const p95 = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('P95 Latency Ceiling'))?.querySelector('input')
    if (!p95) throw new Error('P95 latency control not found')
    if (hadConfig) { expect(p95.value).toBe('1000'); await act(async () => setInputValue(p95, '')) }
    await click('VUser-Driven')
    await click('Create revised copy')
    expect(apiMock.createTest).toHaveBeenCalledOnce()
    const sent = JSON.parse(JSON.stringify(apiMock.createTest.mock.calls[0][0]))
    if (hadConfig) expect(sent.goal_config).toEqual({})
    else expect(sent).not.toHaveProperty('goal_config')
    expect(source.goal_config).toEqual(hadConfig ? { p95_latency_ms: 1000 } : undefined)
  })

  it('offers a goal run only the ceilings its groups can produce', async () => {
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, scenario_mode: 'goal_oriented', goal_config: { p95_latency_ms: 1000 } } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    const labels = Array.from(container.querySelectorAll('.goal-settings label > span')).map(span => span.textContent)
    expect(labels).toContain('Max Error Count')
    expect(labels).not.toContain('Max LCP (ms)')
    expect(labels).not.toContain('Max Partition Skew %')
  })

  it('offers a traffic-profile run its limits and guardrails, not a throughput target', async () => {
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, scenario_mode: 'goal_oriented', goal_config: { min_vusers: 1, max_vusers: 20 } } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} profileManaged mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    const labels = Array.from(container.querySelectorAll('.goal-settings label > span')).map(span => span.textContent)
    expect(labels).not.toContain('Target Avg TPS')
    expect(labels).toContain('Max VUsers')
    expect(container.querySelector('.goal-settings h4')?.textContent).toBe('Limits and guardrails')
  })

  it('treats a draft carrying a TPS traffic profile as profile-managed', async () => {
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, scenario_mode: 'goal_oriented', goal_config: { min_vusers: 1, max_vusers: 20 } } as TestSummary
    const profile = { version: 1, runtime_target: 'tps', mappings: [{ series_key: 'orders', group_name: 'orders', peak_target: 4, points: [{ offset_ms: 0, target: 4 }] }] } as unknown as NonNullable<ScenarioDraft['trafficProfile']>
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={{ ...buildScenarioDraftFromTest(source), trafficProfile: profile }} onClose={vi.fn()} onCreated={vi.fn()} />))
    const labels = Array.from(container.querySelectorAll('.goal-settings label > span')).map(span => span.textContent)
    expect(labels).not.toContain('Target Avg TPS')
    expect(labels).toContain('Min VUsers')
  })

  const captureScripts = [{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]
  function captureSource(): TestSummary {
    return { id: 'capture-source', project_id: 'project-original', name: 'Capture source', status: 'QUEUED', created_at: '2026-10-05T00:00:00Z', duration: '1m', total_vusers: 1, elk_capture: { connection_id: 'source-elk', connection_name: 'Source logs' }, dynatrace_capture: { connection_id: 'source-dt', connection_name: 'Source SaaS' }, groups: [{ name: 'orders', script_id: 'script-1', vusers: 1 }] } as TestSummary
  }
  function captureSelect(label: string): HTMLSelectElement {
    const select = Array.from(container.querySelectorAll('label')).find(candidate => candidate.querySelector('span')?.textContent === label)?.querySelector('select')
    expect(select).toBeDefined()
    return select!
  }

  it('accepts valid zero-valued SLA thresholds and detects them as configured', () => {
    const validZeros = {
      max_error_pct: 0,
      max_throttled_requests: 0,
      max_partition_skew_pct: 0,
      max_redelivery_rate_pct: 0,
      max_dead_letter_rate_pct: 0,
      stop_on_sla_breach: true,
    }

    expect(hasGoalModeConfiguration(validZeros)).toBe(true)
    expect(validateGoalConfig(validZeros)).toBeNull()
    expect(hasGoalModeConfiguration({ max_throttled_requests: 0 })).toBe(true)
    expect(validateGoalConfig({ max_throttled_requests: 0, stop_on_sla_breach: true })).toBeNull()
  })

  it('validates every goal threshold range and non-finite values', () => {
    const invalidCases = [
      [{ target_average_tps: 0 }, 'target average TPS'],
      [{ target_average_tps: Number.NaN }, 'target average TPS'],
      [{ p95_latency_ms: 0 }, 'P95 latency'],
      [{ max_error_pct: -0.1 }, 'max error %'],
      [{ max_error_pct: 100.1 }, 'max error %'],
      [{ max_avg_server_processing_ms: 0 }, 'server processing'],
      [{ max_avg_transfer_ms: 0 }, 'transfer time'],
      [{ min_vusers: 0 }, 'min VUsers'],
      [{ min_vusers: 1_000_001 }, 'min VUsers'],
      [{ max_vusers: 1_000_001 }, 'max VUsers'],
      [{ min_vusers: 20, max_vusers: 10 }, 'less than or equal'],
      [{ max_error_count: 0 }, 'max error count'],
      [{ max_error_count: Number.MAX_SAFE_INTEGER + 1 }, 'safe integer'],
      [{ max_lcp_ms: 0 }, 'max LCP'],
      [{ max_inp_ms: 0 }, 'max INP'],
      [{ max_cls: 0 }, 'max CLS'],
      [{ max_throttled_requests: -1 }, 'max throttled requests'],
      [{ max_throttled_requests: Number.MAX_SAFE_INTEGER + 1 }, 'safe integer'],
      [{ max_end_to_end_latency_ms: 0 }, 'end-to-end latency'],
      [{ max_partition_skew_pct: -0.1 }, 'partition skew'],
      [{ max_partition_skew_pct: 100.1 }, 'partition skew'],
      [{ max_redelivery_rate_pct: 100.1 }, 'redelivery rate'],
      [{ max_dead_letter_rate_pct: -0.1 }, 'dead-letter rate'],
      [{ sla_breach_window: 'not-a-duration' }, 'SLA breach window'],
      [{ stop_on_sla_breach: true }, 'SLA threshold'],
      [{ transaction_response_time_sla_ms: 3000, stop_on_sla_breach: true }, 'SLA threshold'],
      [{ stop_on_max_errors: true }, 'max error count'],
    ] as const

    for (const [goalConfig, expectedMessage] of invalidCases) {
      expect(validateGoalConfig(goalConfig)).toContain(expectedMessage)
    }
  })

  it.each([false, true])('acknowledges only its own successful save before guarded navigation (other dirty editor: %s)', async otherDirty => {
    const selected = vi.fn()
    const external = { id: 'other-editor', label: 'Other draft', isDirty: () => otherDirty, save: () => false, discard: vi.fn() }
    function Harness() {
      const { runGuarded } = useNavigationGuardRunner()
      useNavigationGuard(external, otherDirty)
      return <CreateTestModal scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]} onClose={vi.fn()} onCreated={test => runGuarded(() => selected(test.id))} />
    }
    await act(async () => root.render(<NavigationGuardProvider><Harness /></NavigationGuardProvider>))
    const input = container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!
    await act(async () => setInputValue(input, 'Saved queued draft'))
    await click('Create queued run')
    expect(apiMock.createTest).toHaveBeenCalledOnce()
    if (otherDirty) {
      expect(selected).not.toHaveBeenCalled()
      expect(container.textContent).toContain('Other draft has unsaved changes')
      expect(container.textContent).not.toContain('Create queued run has unsaved changes')
    } else {
      expect(selected).toHaveBeenCalledExactlyOnceWith('test-1')
      expect(container.textContent).not.toContain('Unsaved changes')
    }
  })

  it('retains an editable late draft and guard when the submitted snapshot succeeds', async () => {
    let complete!: (value: TestSummary) => void
    apiMock.createTest.mockReturnValue(new Promise<TestSummary>(resolve => { complete = resolve }))
    const selected = vi.fn()
    function Harness() {
      const { runGuarded } = useNavigationGuardRunner()
      return <><button onClick={() => runGuarded(selected)}>Leave draft</button><CreateTestModal scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]} onClose={vi.fn()} onCreated={selected} /></>
    }
    await act(async () => root.render(<NavigationGuardProvider><Harness /></NavigationGuardProvider>))
    const input = container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!
    await act(async () => setInputValue(input, 'Submitted name'))
    await click('Create queued run')
    expect(apiMock.createTest.mock.calls[0][0].name).toBe('Submitted name')
    expect(input.disabled).toBe(false)
    await act(async () => setInputValue(input, 'Later unsaved name'))
    await act(async () => complete({ id: 'created-receipt' } as TestSummary))
    expect(input.value).toBe('Later unsaved name')
    expect(selected).not.toHaveBeenCalled()
    expect(container.textContent).toContain('created-receipt')
    expect(container.textContent).toContain('Edits made while saving remain unsaved')
    await click('Leave draft')
    expect(selected).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Create queued run has unsaved changes')
    expect(apiMock.createTest).toHaveBeenCalledOnce()
  })

  it('joins a history guard save to the held direct operation without creating a second run', async () => {
    let complete!: (value: TestSummary) => void
    apiMock.createTest.mockReturnValue(new Promise<TestSummary>(resolve => { complete = resolve }))
    const selected = vi.fn()
    function Harness() {
      const { runGuarded } = useNavigationGuardRunner()
      useEffect(() => {
        const onPopState = () => runGuarded(selected)
        window.addEventListener('popstate', onPopState)
        return () => window.removeEventListener('popstate', onPopState)
      }, [runGuarded])
      return <CreateTestModal scripts={captureScripts} onClose={vi.fn()} onCreated={selected} />
    }
    await act(async () => root.render(<NavigationGuardProvider><Harness /></NavigationGuardProvider>))
    const input = container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!
    await act(async () => setInputValue(input, 'Submitted once'))
    await click('Create queued run')
    await act(async () => setInputValue(input, 'Later guarded edits'))
    await act(async () => window.dispatchEvent(new PopStateEvent('popstate')))
    expect(container.textContent).toContain('Create queued run has unsaved changes')
    await click('Save changes')
    try {
      expect(apiMock.createTest).toHaveBeenCalledOnce()
      expect(apiMock.createTest.mock.calls[0][0].name).toBe('Submitted once')
    } finally {
      await act(async () => complete({ id: 'single-created-receipt' } as TestSummary))
    }
    expect(selected).not.toHaveBeenCalled()
    expect(input.value).toBe('Later guarded edits')
    expect(container.textContent).toContain('single-created-receipt')
    expect(container.textContent).toContain('Save did not complete')
    await click('Keep editing')
    expect(input.value).toBe('Later guarded edits')
    expect(apiMock.createTest).toHaveBeenCalledOnce()
  })

  it('preserves iteration completion and its empty duration in the actual modal estimate and copy request', async () => {
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, termination_mode: 'iterations', duration: '', groups: [{ name: 'orders', script_id: 'script-1', vusers: 1, iterations: 3, iteration_override: 3, iteration_override_known: true }] } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    expect(container.textContent).toContain('All per-user iterations')
    const duration = container.querySelector<HTMLInputElement>('input[aria-label="Steady State Duration"]')!
    expect(duration.disabled).toBe(true)
    expect(duration.value).toBe('')
    await act(async () => vi.advanceTimersByTimeAsync(300))
    expect(apiMock.estimateTest).toHaveBeenCalledWith(expect.objectContaining({ termination_mode: 'iterations', duration: '', groups: [expect.objectContaining({ iterations: 3 })] }))
    await click('Create revised copy')
    const sent = apiMock.createTest.mock.calls[0][0]
    expect(sent).toMatchObject({ termination_mode: 'iterations', duration: '', revision_source_test_id: 'capture-source', groups: [expect.objectContaining({ iterations: 3 })] })
    expect(sent).not.toHaveProperty('start_delay')
    expect(sent).not.toHaveProperty('goal_config')
    expect(sent).not.toHaveProperty('runtime_settings')
  })

  it('retains finite iteration completion while clearing a positive source delay', async () => {
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, termination_mode: 'iterations', duration: '', start_delay: '10s', groups: [{ name: 'orders', script_id: 'script-1', vusers: 1, iterations: 3, iteration_override: 3, iteration_override_known: true }] } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    const delay = container.querySelector<HTMLInputElement>('input[aria-label="Global Start Delay"]')!
    expect(delay.value).toBe('10')
    await act(async () => setInputValue(delay, ''))
    await click('Create revised copy')
    const sent = apiMock.createTest.mock.calls[0][0]
    expect(sent).toMatchObject({ termination_mode: 'iterations', duration: '', start_delay: '0s', revision_source_test_id: 'capture-source', groups: [expect.objectContaining({ iterations: 3 })] })
    expect(sent).not.toHaveProperty('goal_config')
    expect(source.start_delay).toBe('10s')
  })

  it('does not release or navigate a replacement modal when an unmounted save completes', async () => {
    let complete!: (value: TestSummary) => void
    apiMock.createTest.mockReturnValue(new Promise<TestSummary>(resolve => { complete = resolve }))
    const selected = vi.fn()
    function Harness({ incarnation }: { incarnation: number }) {
      const { runGuarded } = useNavigationGuardRunner()
      return <><button onClick={() => runGuarded(selected)}>Leave draft</button><CreateTestModal key={incarnation} scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]} onClose={vi.fn()} onCreated={selected} /></>
    }
    const render = async (incarnation: number) => { await act(async () => root.render(<NavigationGuardProvider><Harness incarnation={incarnation} /></NavigationGuardProvider>)) }
    await render(1)
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!, 'Submitted old draft'))
    await click('Create queued run')
    await render(2)
    const current = container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!
    await act(async () => setInputValue(current, 'Replacement unsaved draft'))
    await act(async () => complete({ id: 'old-created-receipt' } as TestSummary))
    expect(selected).not.toHaveBeenCalled()
    expect(current.value).toBe('Replacement unsaved draft')
    await click('Leave draft')
    expect(selected).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Create queued run has unsaved changes')
  })

  it('retries a queued-run create under its draft-owned key and starts another only on Save as new (AUTH-1)', async () => {
    window.localStorage.clear()
    apiMock.createTest.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await act(async () => root.render(<NavigationGuardProvider><CreateTestModal scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]} onClose={vi.fn()} onCreated={vi.fn()} /></NavigationGuardProvider>))
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!, 'Keyed run'))
    await click('Create queued run')
    const key = apiMock.createTestKeyed.mock.calls[0][1]
    expect(key).toMatch(/^test-create-/)
    apiMock.createTestKeyed.mockRejectedValueOnce(new ApiError('reused', 409, { error: 'reused', code: 'idempotency_key_reused' }))
    await click('Create queued run')
    expect(apiMock.createTestKeyed.mock.calls[1][1]).toBe(key)
    expect(container.textContent).toContain('may already have created the run')
    apiMock.createTest.mockResolvedValueOnce({ id: 'run-2', name: 'Keyed run' })
    await click('Save as new')
    expect(apiMock.createTestKeyed).toHaveBeenCalledTimes(3)
    expect(apiMock.createTestKeyed.mock.calls[2][1]).not.toBe(key)
  })

  it('reports a replayed run instead of presenting it as a new queued run (AUTH-1)', async () => {
    window.localStorage.clear()
    const onCreated = vi.fn()
    apiMock.createTestKeyed.mockResolvedValueOnce({ kind: 'replayed', resource: { id: 'run-1', ref_key: 'RUN-1', status: 'RUNNING' } as never })
    await act(async () => root.render(<NavigationGuardProvider><CreateTestModal scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]} onClose={vi.fn()} onCreated={onCreated} /></NavigationGuardProvider>))
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!, 'Replayed run'))
    await click('Create queued run')
    expect(onCreated).not.toHaveBeenCalled()
    expect(container.textContent).toContain('This draft already created run RUN-1 (RUNNING); no new run was queued.')
    await click('Open run')
    expect(onCreated).toHaveBeenCalledWith(expect.objectContaining({ id: 'run-1' }))
  })

  it("shows the joint evidence a revised copy keeps from its source run (NA-B)", async () => {
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, joint_evidence: { population: 'action', dimensions: ['name', 'group', 'property:operation'] } } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    // No edit here stops a promotion, so there is nothing to warn about.
    expect(container.querySelector('[data-testid="revision-joint-evidence"]')?.textContent).toBe("Joint evidence: Actions by Name, Group and Property: operation. The revised copy keeps the source run's projection.")
    // The copy inherits it: the request does not resend it.
    await click('Create revised copy')
    expect(apiMock.createTest.mock.calls[0][0]).not.toHaveProperty('joint_evidence')
  })

  it("warns when a revised copy's edits stop promoting the kept property category (NA-B)", async () => {
    const scripts = [
      { id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z', script: { config: { results: { property_analytics: [{ name: 'operation', extraction: 'operation_type', values: ['checkout'] }] } } } },
      { id: 'script-2', name: 'Browse Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' },
    ] as never[]
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, joint_evidence: { population: 'action', dimensions: ['name', 'property:operation'] },
      groups: [{ name: 'orders', script_id: 'script-1', vusers: 1 }, { name: 'browse', script_id: 'script-2', vusers: 1 }] } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={scripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    const notice = () => container.querySelector('[data-testid="revision-joint-evidence"]')?.textContent
    expect(notice()).toBe("Joint evidence: Actions by Name and Property: operation. The revised copy keeps the source run's projection.")
    await act(async () => { container.querySelector<HTMLButtonElement>('button[title="Remove group"]')!.click() })
    expect(notice()).toContain('These changes stop promoting "operation": restore its promotion, or the copy may be refused.')
  })

  it("sends another telemetry acceptance policy a revised copy chooses (TEL-B)", async () => {
    const policies = [{ id: 'other-gate', project_id: 'project-a', kind: 'telemetry_acceptance_policy', name: 'Other gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' }]
    monitorRequest.mockImplementation((path: string) => Promise.resolve(path.includes('/analysis/capabilities') ? { monitoring_enabled: false } : path.includes('/analysis/policies') ? policies : []))
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, telemetry_acceptance_policy_id: 'strict-gate' } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    await act(async () => {
      select.value = 'other-gate'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    expect(apiMock.createTest.mock.calls[0][0]).toHaveProperty('telemetry_acceptance_policy_id', 'other-gate')
  })

  it("blocks a policy deleted after the modal loaded, judged by a fresh read while the modal shows it is busy (TEL-B)", async () => {
    const otherGate = { id: 'other-gate', project_id: 'project-a', kind: 'telemetry_acceptance_policy', name: 'Other gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' }
    // The select's first read offers other-gate; the create check's read is
    // held, then answers without it.
    let releaseCheck: (policies: unknown[]) => void = () => {}
    let policyReads = 0
    monitorRequest.mockImplementation((path: string) => {
      if (path.includes('/analysis/capabilities')) return Promise.resolve({ monitoring_enabled: false })
      if (!path.includes('/analysis/policies') || path.includes('kind=telemetry_policy')) return Promise.resolve([])
      policyReads += 1
      if (policyReads === 1) return Promise.resolve([otherGate])
      if (policyReads === 2) return new Promise(resolve => { releaseCheck = resolve })
      return Promise.resolve([])
    })
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const select = () => container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    await act(async () => {
      select().value = 'other-gate'
      select().dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    // Busy while the check's read is pending.
    expect(Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Creating revised copy'))?.disabled).toBe(true)
    // Fields stay editable, so keyboard focus is never lost.
    expect(select().matches(':disabled')).toBe(false)
    await act(async () => { releaseCheck([]) })
    await act(async () => { await Promise.resolve() })
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(container.textContent).toContain('"other-gate" no longer exists')
    // The select reloaded and marks the choice.
    expect(select().selectedOptions[0].textContent).toBe('other-gate (no longer available)')
  })

  it("creates nothing when the modal unmounts while its telemetry policy check is pending (TEL-B)", async () => {
    let releaseCheck: (policies: unknown[]) => void = () => {}
    let policyReads = 0
    monitorRequest.mockImplementation((path: string) => {
      if (path.includes('/analysis/capabilities')) return Promise.resolve({ monitoring_enabled: false })
      if (!path.includes('/analysis/policies') || path.includes('kind=telemetry_policy')) return Promise.resolve([])
      policyReads += 1
      return policyReads === 1 ? Promise.resolve([]) : new Promise(resolve => { releaseCheck = resolve })
    })
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, telemetry_acceptance_policy_id: 'strict-gate' } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    await click('Create revised copy')
    await act(async () => root.unmount())
    await act(async () => { releaseCheck([{ id: 'strict-gate', project_id: 'project-a', kind: 'telemetry_acceptance_policy', name: 'Strict gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' }]) })
    await act(async () => { await Promise.resolve() })
    expect(apiMock.createTest).not.toHaveBeenCalled()
    root = createRoot(container)
  })

  it("does not create a copy from settings changed while its telemetry policy was checked (TEL-B)", async () => {
    let releaseCheck: (policies: unknown[]) => void = () => {}
    let policyReads = 0
    const strictGate = { id: 'strict-gate', project_id: 'project-a', kind: 'telemetry_acceptance_policy', name: 'Strict gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' }
    monitorRequest.mockImplementation((path: string) => {
      if (path.includes('/analysis/capabilities')) return Promise.resolve({ monitoring_enabled: false })
      if (!path.includes('/analysis/policies') || path.includes('kind=telemetry_policy')) return Promise.resolve([])
      policyReads += 1
      return policyReads === 2 ? new Promise(resolve => { releaseCheck = resolve }) : Promise.resolve([strictGate])
    })
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, telemetry_acceptance_policy_id: 'strict-gate' } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    await click('Create revised copy')
    // Changed while the check is pending: the copy is not created from the
    // submitted snapshot, and the new choice is kept for the next create.
    await act(async () => {
      select.value = 'project_default'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => { releaseCheck([strictGate]) })
    await act(async () => { await Promise.resolve() })
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(container.textContent).toContain('changed while the telemetry policies were being checked')
    await click('Create revised copy')
    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    expect(apiMock.createTest.mock.calls[0][0]).toHaveProperty('telemetry_acceptance_policy_id', 'project_default')
  })

  it("keeps a revised copy's chosen telemetry acceptance policy unless another or the project default is chosen (TEL-B)", async () => {
    const policies = [
      { id: 'default-gate', project_id: 'project-a', kind: 'telemetry_acceptance_policy', name: 'Default gate', revision: 1, definition: { version: 1, apply_by_default: true }, deleted: false, created_at: '' },
      { id: 'strict-gate', project_id: 'project-a', kind: 'telemetry_acceptance_policy', name: 'Strict gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' },
    ]
    monitorRequest.mockImplementation((path: string) => Promise.resolve(path.includes('/analysis/capabilities') ? { monitoring_enabled: false } : path.includes('/analysis/policies') ? policies : []))
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, telemetry_acceptance_policy_id: 'strict-gate' } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    expect(monitorRequest).toHaveBeenCalledWith(expect.stringContaining('/analysis/policies?'), expect.anything())
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    expect(select.value).toBe('')
    expect(select.options[0].textContent).toBe("Keep the source run's choice (Strict gate)")
    // Kept: the copy inherits the choice, so the request does not resend it.
    await click('Create revised copy')
    expect(apiMock.createTest.mock.calls[0][0]).not.toHaveProperty('telemetry_acceptance_policy_id')
  })

  it("refuses a revised copy that would keep a source policy the project no longer has (TEL-B)", async () => {
    const policies = [{ id: 'default-gate', project_id: 'project-a', kind: 'telemetry_acceptance_policy', name: 'Default gate', revision: 1, definition: { version: 1, apply_by_default: true }, deleted: false, created_at: '' }]
    monitorRequest.mockImplementation((path: string) => Promise.resolve(path.includes('/analysis/capabilities') ? { monitoring_enabled: false } : path.includes('/analysis/policies') ? policies : []))
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, telemetry_acceptance_policy_id: 'gone-gate' } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    expect(select.options[0].textContent).toBe("Keep the source run's choice (gone-gate (no longer available))")
    await click('Create revised copy')
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(container.textContent).toContain(`The source run's telemetry acceptance policy "gone-gate" no longer exists`)
    // Choosing the project default sends it and creates the copy.
    await act(async () => {
      select.value = 'project_default'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    expect(apiMock.createTest.mock.calls[0][0]).toHaveProperty('telemetry_acceptance_policy_id', 'project_default')
  })

  it('sends project_default when a revised copy drops its source run\'s telemetry acceptance policy (TEL-B)', async () => {
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, telemetry_acceptance_policy_id: 'strict-gate' } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    await act(async () => {
      select.value = 'project_default'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    expect(apiMock.createTest.mock.calls[0][0]).toHaveProperty('telemetry_acceptance_policy_id', 'project_default')
  })

  it("keeps a revised copy's telemetry budget policy, drops it for the system threshold settings, or sends another (TEL-B)", async () => {
    const budgets = [
      { id: 'house-budgets', project_id: 'project-a', kind: 'telemetry_policy', name: 'House budgets', revision: 1, definition: { version: 1, apply_by_default: true }, deleted: false, created_at: '' },
      { id: 'tight-budgets', project_id: 'project-a', kind: 'telemetry_policy', name: 'Tight budgets', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' },
    ]
    monitorRequest.mockImplementation((path: string) => Promise.resolve(path.includes('/analysis/capabilities') ? { monitoring_enabled: false } : path.includes('kind=telemetry_policy') ? budgets : []))
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, telemetry_budget_policy_id: 'tight-budgets' } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-budget-policy-select"] select')!
    expect(Array.from(select.options).slice(0, 2).map(option => option.textContent)).toEqual(["Keep the source run's choice (Tight budgets)", 'System threshold settings'])
    // Kept: the copy inherits the choice, so the request does not resend it.
    await click('Create revised copy')
    expect(apiMock.createTest.mock.calls[0][0]).not.toHaveProperty('telemetry_budget_policy_id')
    apiMock.createTest.mockClear()
    // Dropped: project_default returns the copy to the system threshold settings.
    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest({ ...source, id: 'source-2' })} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const dropping = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-budget-policy-select"] select')!
    await act(async () => {
      dropping.value = 'project_default'
      dropping.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    expect(apiMock.createTest.mock.calls[0][0]).toHaveProperty('telemetry_budget_policy_id', 'project_default')
    apiMock.createTest.mockClear()
    // Another: choosing another usable policy sends its ID.
    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest({ ...source, id: 'source-3' })} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const another = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-budget-policy-select"] select')!
    await act(async () => {
      another.value = 'house-budgets'
      another.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    expect(apiMock.createTest.mock.calls[0][0]).toHaveProperty('telemetry_budget_policy_id', 'house-budgets')
  })

  it("refuses a revised copy whose kept or chosen telemetry budget policy is gone or unusable, judged by a fresh read (TEL-B)", async () => {
    const slow = { id: 'slow-window', project_id: 'project-a', kind: 'telemetry_policy', name: 'Slow window', revision: 1, definition: { version: 1, sustained_window_seconds: 30 }, deleted: false, created_at: '' }
    // drifting-budgets is usable when the select loads; every later read
    // (the create checks and the select's reloads) finds it revised to
    // another sustained window, so only a fresh read can refuse it.
    const drifting = { id: 'drifting-budgets', project_id: 'project-a', kind: 'telemetry_policy', name: 'Drifting budgets', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' }
    let budgetReads = 0
    monitorRequest.mockImplementation((path: string) => {
      if (path.includes('/analysis/capabilities')) return Promise.resolve({ monitoring_enabled: false })
      if (!path.includes('kind=telemetry_policy')) return Promise.resolve([])
      budgetReads += 1
      return Promise.resolve(budgetReads === 1 ? [slow, drifting] : [slow, { ...drifting, revision: 2, definition: { version: 1, sustained_window_seconds: 45 } }])
    })
    const source = { ...captureSource(), elk_capture: undefined, dynatrace_capture: undefined, telemetry_budget_policy_id: 'gone-budgets' } as TestSummary
    await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
    await act(async () => { await Promise.resolve() })
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-budget-policy-select"] select')!
    expect(select.options[0].textContent).toBe("Keep the source run's choice (gone-budgets (no longer available))")
    // The select's list offers drifting-budgets as usable; the create's
    // fresh read refuses it.
    await act(async () => {
      select.value = 'drifting-budgets'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(budgetReads).toBeGreaterThan(1)
    expect(container.textContent).toContain(`"drifting-budgets" cannot set a run's budgets: it sets a 45 s sustained window`)
    // A kept choice the project no longer has is refused too.
    await act(async () => {
      select.value = ''
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(container.textContent).toContain(`The source run's telemetry budget policy "gone-budgets" no longer exists`)
    // An unusable policy is refused too.
    await act(async () => {
      select.value = 'slow-window'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(container.textContent).toContain(`"slow-window" cannot set a run's budgets: it sets a 30 s sustained window`)
    await act(async () => {
      select.value = 'project_default'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Create revised copy')
    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    expect(apiMock.createTest.mock.calls[0][0]).toHaveProperty('telemetry_budget_policy_id', 'project_default')
  })

  it('replays rather than queues another when a replayed draft is created again (AUTH-1)', async () => {
    window.localStorage.clear()
    const replay = { kind: 'replayed' as const, resource: { id: 'run-1', ref_key: 'RUN-1', status: 'QUEUED' } as never }
    apiMock.createTestKeyed.mockResolvedValueOnce(replay)
    await act(async () => root.render(<NavigationGuardProvider><CreateTestModal scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]} onClose={vi.fn()} onCreated={vi.fn()} /></NavigationGuardProvider>))
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!, 'Replayed run'))
    await click('Create queued run')
    const key = apiMock.createTestKeyed.mock.calls[0][1]
    // The outcome is known: no reload record keeps the key.
    expect(window.localStorage.getItem('apexload.authoring.create-intents.v1') || '').not.toContain(String(key))
    apiMock.createTestKeyed.mockResolvedValueOnce(replay)
    await click('Create queued run')
    expect(apiMock.createTestKeyed.mock.calls[1][1]).toBe(key)
    expect(container.textContent).toContain('no new run was queued. To queue another, choose Save as new.')
    // A changed draft is refused under the same key, and the run it made stays one click away.
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!, 'Replayed run, changed'))
    apiMock.createTestKeyed.mockRejectedValueOnce(new ApiError('reused', 409, { error: 'reused', code: 'idempotency_key_reused' }))
    await click('Create queued run')
    expect(apiMock.createTestKeyed.mock.calls[2][1]).toBe(key)
    expect(container.textContent).toContain('This draft already created run RUN-1, and it has changed since. To queue another run with these changes, choose Save as new.')
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Open run')).toBe(true)
    expect(Array.from(container.querySelectorAll('button')).filter(button => button.textContent === 'Save as new')).toHaveLength(1)
    // Once that run is deleted, the notice that offered to open it goes.
    apiMock.createTestKeyed.mockRejectedValueOnce(new ApiError('deleted', 410, { error: 'deleted', code: 'idempotency_resource_deleted' }))
    await click('Create queued run')
    expect(container.textContent).toContain('was deleted and will not be recreated')
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Open run')).toBe(false)
    expect(Array.from(container.querySelectorAll('button')).filter(button => button.textContent === 'Save as new')).toHaveLength(1)
    apiMock.createTest.mockResolvedValueOnce({ id: 'run-2', name: 'Replayed run, changed' })
    await click('Save as new')
    expect(apiMock.createTestKeyed).toHaveBeenCalledTimes(5)
    expect(apiMock.createTestKeyed.mock.calls[4][1]).not.toBe(key)
  })

  it("never recalls one queued run's revise key for another revised with the same settings (AUTH-1)", async () => {
    window.localStorage.clear()
    const sourceA = { ...captureSource(), id: 'source-a', elk_capture: undefined, dynatrace_capture: undefined } as TestSummary
    const sourceB = { ...sourceA, id: 'source-b' } as TestSummary
    const revise = async (source: TestSummary) => {
      await act(async () => root.render(<></>))
      await act(async () => root.render(<CreateTestModal scripts={captureScripts} initialScenario={buildScenarioDraftFromTest(source)} mode="revise-queued-run" onClose={vi.fn()} onCreated={vi.fn()} />))
      apiMock.createTest.mockRejectedValueOnce(new TypeError('Failed to fetch'))
      await click('Create revised copy')
      const calls = apiMock.createTestKeyed.mock.calls
      return calls[calls.length - 1]?.[1]
    }
    const keyA = await revise(sourceA)
    expect(keyA).toMatch(/^test-create-/)
    expect(await revise(sourceB)).not.toBe(keyA)
    // Reopening the same source's revision recalls its own unanswered key.
    expect(await revise(sourceA)).toBe(keyA)
  })

  it('offers Save as new only beside the refusal it answers (AUTH-1)', async () => {
    window.localStorage.clear()
    await act(async () => root.render(<NavigationGuardProvider><CreateTestModal scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]} onClose={vi.fn()} onCreated={vi.fn()} /></NavigationGuardProvider>))
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!, 'Refused run'))
    apiMock.createTestKeyed.mockRejectedValueOnce(new ApiError('reused', 409, { error: 'reused', code: 'idempotency_key_reused' }))
    await click('Create queued run')
    const saveAsNew = () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save as new')
    expect(saveAsNew()).toBeDefined()
    // Another failure is not that refusal, and offers no Save as new.
    apiMock.createTestKeyed.mockRejectedValueOnce(new ApiError('The run exceeds project capacity', 409, { error: 'The run exceeds project capacity', code: 'capacity_exceeded' }))
    await click('Create queued run')
    expect(container.textContent).toContain('The run exceeds project capacity')
    expect(saveAsNew()).toBeUndefined()
  })

  it('opens a replayed run over later edits only after they are explicitly discarded (AUTH-1)', async () => {
    window.localStorage.clear()
    const onCreated = vi.fn()
    apiMock.createTestKeyed.mockResolvedValueOnce({ kind: 'replayed', resource: { id: 'run-1', ref_key: 'RUN-1', status: 'QUEUED' } as never })
    await act(async () => root.render(<NavigationGuardProvider><CreateTestModal scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]} onClose={vi.fn()} onCreated={onCreated} /></NavigationGuardProvider>))
    const input = container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!
    await act(async () => setInputValue(input, 'Replayed run'))
    await click('Create queued run')
    await act(async () => setInputValue(input, 'Edited after the replay'))
    confirmActionMock.mockResolvedValueOnce(false)
    await click('Open run')
    // Opening the existing run never saves the later edits: it only offers
    // to discard them.
    expect(confirmActionMock).toHaveBeenCalledWith(expect.stringContaining('Discard the edits made since and open run RUN-1'), expect.objectContaining({ confirmLabel: 'Discard edits' }))
    expect(onCreated).not.toHaveBeenCalled()
    confirmActionMock.mockResolvedValueOnce(true)
    await click('Open run')
    expect(onCreated).toHaveBeenCalledTimes(1)
    expect(onCreated).toHaveBeenCalledWith(expect.objectContaining({ id: 'run-1' }))
    expect(apiMock.createTestKeyed).toHaveBeenCalledTimes(1)
  })

  it('retains its navigation guard and draft after a refused create', async () => {
    apiMock.createTest.mockRejectedValue(new Error('Source has started'))
    const selected = vi.fn()
    function Harness() {
      const { runGuarded } = useNavigationGuardRunner()
      return <><button onClick={() => runGuarded(selected)}>Leave draft</button><CreateTestModal scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]} onClose={vi.fn()} onCreated={selected} /></>
    }
    await act(async () => root.render(<NavigationGuardProvider><Harness /></NavigationGuardProvider>))
    const input = container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')!
    await act(async () => setInputValue(input, 'Refused draft'))
    await click('Create queued run')
    expect(container.textContent).toContain('Source has started')
    expect(input.value).toBe('Refused draft')
    await click('Leave draft')
    expect(selected).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Create queued run has unsaved changes')
  })

  it('prompts before closing a dirty queued-run draft', async () => {
    const onClose = vi.fn()

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <CreateTestModal
            scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]}
            onClose={onClose}
            onCreated={vi.fn()}
          />
        </NavigationGuardProvider>,
      )
    })

    const nameInput = Array.from(container.querySelectorAll<HTMLInputElement>('input'))
      .find(input => input.placeholder?.includes('auto-generated'))
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Dirty queued run')
    })

    await click('Cancel')

    expect(onClose).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Unsaved changes')

    await click('Keep editing')
    expect(container.textContent).not.toContain('Unsaved changes')

    await click('Cancel')
    await click('Discard changes')

    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('closes a clean queued-run draft without prompting', async () => {
    const onClose = vi.fn()

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <CreateTestModal
            scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]}
            onClose={onClose}
            onCreated={vi.fn()}
          />
        </NavigationGuardProvider>,
      )
    })

    await click('Cancel')

    expect(onClose).toHaveBeenCalledTimes(1)
    expect(container.textContent).not.toContain('Unsaved changes')
  })

  it('exposes a labelled modal, focuses the scenario name, and supports Escape', async () => {
    const onClose = vi.fn()
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <CreateTestModal
            scripts={[{ id: 'script-1', name: 'Checkout Script', protocol: 'http', created_at: '2026-05-12T00:00:00Z' } as never]}
            onClose={onClose}
            onCreated={vi.fn()}
          />
        </NavigationGuardProvider>,
      )
    })
    await act(async () => {
      vi.advanceTimersByTime(0)
    })

    const dialog = container.querySelector<HTMLElement>('[role="dialog"]')
    const scenarioName = container.querySelector<HTMLInputElement>('input[placeholder*="auto-generated"]')
    expect(dialog?.getAttribute('aria-modal')).toBe('true')
    expect(document.getElementById(dialog?.getAttribute('aria-labelledby') || '')?.textContent).toBe('Create queued run')
    expect(document.activeElement).toBe(scenarioName)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('keeps an in-progress group SLA override draft when renaming the group, swapping its script, or deleting a later group', async () => {
    const scripts = [
      { id: 'script-1', name: 'Checkout', protocol: 'http', script: { config: {}, actions: [] } },
      { id: 'script-2', name: 'Browse', protocol: 'http', script: { config: {}, actions: [] } },
    ] as unknown as Parameters<typeof CreateTestModal>[0]['scripts']
    const initialScenario = {
      ...weightedScenarioDraft(),
      groups: [
        { name: 'Buyers', scriptId: 'script-1', vusers: 10, rampUp: '', rampDown: '', initialization: 'at_runtime' as const },
        { name: 'Sellers', scriptId: 'script-2', vusers: 5, rampUp: '', rampDown: '', initialization: 'at_runtime' as const },
      ],
    }

    await act(async () => {
      root.render(
        <CreateTestModal
          scripts={scripts}
          projectId="project-1"
          initialScenario={initialScenario}
          onClose={vi.fn()}
          onCreated={vi.fn()}
        />,
      )
    })

    const slaSelectBefore = container.querySelector<HTMLSelectElement>('select[aria-label="Buyers SLA source"]')!
    await act(async () => {
      slaSelectBefore.value = 'override'
      slaSelectBefore.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const slaInput = () => container.querySelector<HTMLInputElement>('.transaction-sla-override-input input')!
    await act(async () => {
      setInputValue(slaInput(), '0')
    })
    expect(slaInput().getAttribute('aria-invalid')).toBe('true')

    const groupRows = container.querySelectorAll('.group-row')
    const groupOneNameInput = groupRows[0].querySelector<HTMLInputElement>('input[type="text"]')!
    await act(async () => {
      setInputValue(groupOneNameInput, 'Buyers v2')
    })
    const groupOneScriptSelect = groupRows[0].querySelector<HTMLSelectElement>('select')!
    await act(async () => {
      groupOneScriptSelect.value = 'script-2'
      groupOneScriptSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const removeGroupTwoButton = container.querySelectorAll<HTMLButtonElement>('.group-row .btn-remove')[1]
    await act(async () => {
      removeGroupTwoButton.click()
    })

    const slaSelectAfter = container.querySelector<HTMLSelectElement>('select[aria-label="Buyers v2 SLA source"]')
    expect(slaSelectAfter?.value).toBe('override')
    expect(slaInput().value).toBe('0')
    expect(slaInput().getAttribute('aria-invalid')).toBe('true')
    const submitButton = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(candidate => candidate.type === 'submit' && candidate.textContent?.includes('Create queued run'))
    expect(submitButton()?.disabled).toBe(true)

    await act(async () => {
      setInputValue(slaInput(), '2')
    })
    expect(slaInput().getAttribute('aria-invalid')).toBeNull()
    expect(submitButton()?.disabled).toBe(false)
  })

  async function click(label: string) {
    const button = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(candidate => candidate.textContent?.includes(label))
    expect(button).toBeDefined()
    await act(async () => {
      button?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => Promise.resolve())
  }

  async function clickPlacementMode(label: string) {
    const placement = container.querySelector('[aria-label="Scenario generator placement"]')
    const input = Array.from(placement?.querySelectorAll('label') || [])
      .find(candidate => candidate.textContent?.includes(label))
      ?.querySelector<HTMLInputElement>('input')
    expect(input).toBeDefined()
    await act(async () => {
      input?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
  }
})

function weightedScenarioDraft(): ScenarioDraft {
  return {
    name: 'Weighted queued run',
    duration: '2m',
    startDelay: '',
    scenarioMode: 'vuser_driven',
    scriptShakeout: false,
    resourceBaseline: false,
    assignment: {
      mode: 'region_weighted',
      region_weights: { east: 70, west: 30 },
      tolerate_generator_loss: true,
    },
    goalConfig: {},
    runtimeSettings: { log_level: '', auto_transactions: '' },
    groups: [{
      name: 'Checkout',
      scriptId: 'script-1',
      vusers: 10,
      rampUp: '',
      rampDown: '',
      initialization: 'at_runtime',
    }],
  }
}

function setInputValue(input: HTMLInputElement, value: string) {
  const prototype = Object.getPrototypeOf(input) as HTMLInputElement
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event(input.type === 'number' ? 'change' : 'input', { bubbles: true }))
}
