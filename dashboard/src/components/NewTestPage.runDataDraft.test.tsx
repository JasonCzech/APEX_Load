// @vitest-environment jsdom

// New Test run data bindings are part of the saved draft: Save draft / Restore
// keep them, and after a save the leave prompt still guards a binding change.

import { act, type ReactNode } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import NewTestPage from './NewTestPage'
import { readNewTestDraft } from './newTestDraft'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { invalidateDataPools } from './useDataPools'
import type { EffectiveInputsResponse } from '../types/inputs'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  listApplications: vi.fn(),
  listScripts: vi.fn(),
  listReleases: vi.fn(),
  createRelease: vi.fn(),
  listScenarios: vi.fn(),
  previewScenarioSchedule: vi.fn(),
  getScript: vi.fn(),
  listScenarioSchedules: vi.fn(),
  listScenarioScheduleOccurrences: vi.fn(),
  createScenarioSchedule: vi.fn(),
  updateScenarioSchedule: vi.fn(),
  deleteScenarioSchedule: vi.fn(),
  approveScenarioScheduleApproval: vi.fn(),
  rejectScenarioScheduleApproval: vi.fn(),
  createTest: vi.fn(),
  getTest: vi.fn(),
  estimateTest: vi.fn(),
  preflightTest: vi.fn(),
  startTest: vi.fn(),
  getAuthEffectiveAccess: vi.fn(),
  getSystemSettings: vi.fn(),
  getSystemInventory: vi.fn(),
  listTimeslots: vi.fn(),
  bindTimeslot: vi.fn(),
  listDataPools: vi.fn(),
  getDataPool: vi.fn(),
  getScenarioEffectiveInputs: vi.fn(),
  listProjectLiveTables: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({ useApi: () => apiMock }))
vi.mock('../hooks/useProject', () => ({
  useProject: () => ({ activeProject: { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' } }),
}))
vi.mock('./dslParameterCatalog', async importOriginal => ({
  ...(await importOriginal<typeof import('./dslParameterCatalog')>()),
  useDslParameterCatalog: () => ({
    catalog: {
      types: [{ type: 'list', label: 'Custom list', description: 'List values' }],
      fields: [{ name: 'selection', label: 'Selection', description: 'Row selection', kind: 'enum', group: 'selection', types: ['list'], overridable: true }],
      data_source_fields: [],
    },
    status: 'ready' as const,
    retry: vi.fn(),
  }),
  parameterTypeMeta: (type: string) => (type === 'list' ? { type: 'list', label: 'Custom list' } : null),
}))
vi.mock('./ParameterForm', () => ({
  default: (props: { onChange: (delta: Record<string, unknown>) => void }) => (
    <div data-testid="mock-parameter-form">
      <button type="button" onClick={() => props.onChange({ selection: 'unique' })}>stub change</button>
    </div>
  ),
}))
vi.mock('recharts', () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>
  const Leaf = () => <span />
  return {
    Area: Leaf, AreaChart: Box, ComposedChart: Box, ReferenceLine: Leaf, CartesianGrid: Leaf, Line: Leaf,
    ReferenceArea: Leaf, ResponsiveContainer: Box, Tooltip: Leaf, XAxis: Leaf, YAxis: Leaf,
  }
})

const effectiveInputs: EffectiveInputsResponse = {
  editable: true,
  groups: [
    {
      name: 'Checkout',
      group_index: 0,
      script_id: 'script-1',
      script_name: 'Checkout Script',
      data: [
        {
          alias: 'users',
          columns: ['email'],
          available_columns: ['email'],
          source: 'data_pool',
          pool_id: 'pool-old',
          pool_name: 'Old Users',
          replaces_script_source: true,
          layer: 'scenario',
          strategy: 'sequential',
        },
      ],
      parameters: [
        {
          name: 'user',
          script: { name: 'user', type: 'list', values: ['alice', 'bob'], selection: 'sequential' },
          effective: { name: 'user', type: 'list', values: ['alice', 'bob'], selection: 'sequential' },
          overridden_fields: {},
        },
      ],
    },
  ],
}

describe('NewTestPage draft keeps run data bindings', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('no network in this test')))
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    window.localStorage.clear()
    window.sessionStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)

    apiMock.listApplications.mockResolvedValue({ applications: [{ id: 'app-1', name: 'ACC', project_id: 'project-1' }] })
    apiMock.listScripts.mockResolvedValue({ scripts: [] })
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [
        { id: 'pool-old', name: 'Old Users', columns: ['email'] },
        { id: 'pool-customers', name: 'Customers', columns: ['email'] },
      ],
      count: 2,
    })
    apiMock.getDataPool.mockResolvedValue({ rows: [], total: 0 })
    apiMock.listProjectLiveTables.mockResolvedValue({ tables: [] })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue(effectiveInputs)
    apiMock.listReleases.mockResolvedValue({ releases: [{ id: 'release-1', name: 'PI29', application_id: 'app-1' }] })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1',
        name: 'Checkout scenario',
        duration: '30m0s',
        scenario_mode: 'vuser_driven',
        scripts: [{ order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10 }],
        script_count: 1,
        created_at: '2026-05-12T20:00:00Z',
        updated_at: '2026-05-12T20:00:00Z',
        associated_releases: [{ id: 'release-1', name: 'PI29', application_id: 'app-1' }],
        // The scenario binds alias "users" to pool A (pool-old).
        data_pools: [
          { id: 'bind-1', scenario_id: 'scenario-1', alias: 'users', pool_id: 'pool-old', access_mode: 'read_only', selection_strategy: 'sequential' },
        ],
      }],
    })
    apiMock.previewScenarioSchedule.mockResolvedValue({ occurrences: [] })
    apiMock.getScript.mockRejectedValue(new Error('No script access'))
    apiMock.createTest.mockResolvedValue({ id: 'test-1' })
    apiMock.getTest.mockRejectedValue(new Error('test not found'))
    apiMock.estimateTest.mockResolvedValue({})
    apiMock.preflightTest.mockResolvedValue({
      decision: 'start_now', start_now_allowed: true, schedule_allowed: false, queue_allowed: false,
      candidate_window: { start_at: '2026-05-12T20:00:00Z', end_at: '2026-05-12T20:10:00Z', duration_seconds: 600 },
      blocking_conflicts: [], warnings: [],
    })
    apiMock.startTest.mockResolvedValue({})
    apiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
    apiMock.bindTimeslot.mockResolvedValue({})
    apiMock.listScenarioSchedules.mockResolvedValue({ schedules: [], count: 0 })
    apiMock.listScenarioScheduleOccurrences.mockResolvedValue({ occurrences: [], count: 0 })
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true, authenticated: true, project_id: 'project-1',
      resources: [{
        id: 'tests_and_scenarios', name: 'Tests and Scenarios', description: '',
        operations: [
          { id: 'view_tests', label: 'View tests', allowed: true, grant_source: 'project' },
          { id: 'manage_tests', label: 'Manage tests', allowed: true, grant_source: 'project' },
          { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'project' },
        ],
      }],
    })
    apiMock.getSystemSettings.mockResolvedValue({ schedule_defaults: { approval_policy: 'auto', missed_run_policy: 'skip' } })
    apiMock.getSystemInventory.mockResolvedValue({
      execution_mode: 'distributed',
      controller: { id: 'controller-1', status: 'ready', address: ':8080', version: 'dev', execution_mode: 'distributed' },
      generators: [{
        target: 'gen-a:9090', generator_id: 'gen-a', region: 'east', status: 'connected', supported_protocols: ['http'],
        compatibility_state: 'compatible', drain_state: 'active', capacity_state: 'available', health_score: 100,
        available_capacity: 100, active_vusers: 0, cpu_percent: 0, memory_bytes: 0, goroutine_count: 1,
        cpu_limit_cores: 4, memory_limit_bytes: 8_589_934_592, max_vusers: 100,
      }],
    })
  })

  afterEach(async () => {
    await act(async () => { root.unmount() })
    container.remove()
    document.querySelectorAll('.ux-dialog-layer').forEach(node => node.remove())
    invalidateDataPools('project-1')
    window.localStorage.clear()
    window.sessionStorage.clear()

    vi.clearAllMocks()
    vi.unstubAllGlobals()
  })

  const left = vi.fn()
  function LeaveRunSetup() {
    const { runGuarded } = useNavigationGuardRunner()
    return <button type="button" onClick={() => runGuarded(left)}>Leave Run setup</button>
  }
  async function renderPage() {
    await act(async () => root.render(<NavigationGuardProvider><NewTestPage
      activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
      activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
      releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
      onSelectTest={vi.fn()} onCreateRelease={vi.fn().mockResolvedValue(null)}
    /><LeaveRunSetup /></NavigationGuardProvider>))
    await flushPromises()
  }
  const button = (name: string) => Array.from(document.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === name)
  const inputsSection = () => container.querySelector('.new-test-inputs') as HTMLElement

  async function openInputs() {
    const section = inputsSection()
    expect(section).toBeTruthy()
    if (!(section as HTMLDetailsElement).open) await act(async () => { section.querySelector<HTMLElement>('summary')?.click() })
    await flushPromises()
  }
  // Rebind alias "users" from the scenario's pool A (pool-old) to pool B (pool-customers).
  async function bindUsersToPoolB() {
    await openInputs()
    await act(async () => { inputsSection().querySelector<HTMLButtonElement>('button[aria-label="Override users"]')?.click() })
    await flushPromises()
    const poolSelect = Array.from(inputsSection().querySelectorAll('label'))
      .find(label => label.querySelector('span')?.textContent === 'Data pool')
      ?.querySelector('select') as HTMLSelectElement
    expect(poolSelect).toBeTruthy()
    await act(async () => setSelectValue(poolSelect, 'pool-customers'))
    await flushPromises()
    // Sanity: the page now holds one changed run data binding.
    expect(inputsSection().textContent).toContain('1 data binding changed')
  }
  async function addParameterOverride() {
    await openInputs()
    await act(async () => { inputsSection().querySelector<HTMLButtonElement>('button[aria-label="Edit user"]')?.click() })
    await flushPromises()
    const dialog = document.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
    await act(async () => { Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'stub change')?.click() })
    await flushPromises()
    await act(async () => { Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Apply')?.click() })
    await flushPromises()
  }

  it('Save draft persists the run data binding next to the parameter override', async () => {
    await renderPage()
    await addParameterOverride()
    await bindUsersToPoolB()
    await act(async () => button('Save draft')?.click())
    expect(container.textContent).toContain('Draft saved in this browser tab')

    const saved = readNewTestDraft('project-1', 'app-1')
    expect(saved).not.toBeNull()
    // Control: the parameter override (kept in groupRunOverrides) IS saved.
    expect(JSON.stringify(saved?.groupRunOverrides)).toContain('"selection":"unique"')
    // Correct behaviour: the run data binding users -> pool-customers is saved too.
    const raw = window.sessionStorage.getItem('apexload.newTest.draft.v1.project-1.app-1') || ''
    expect(raw, 'saved draft should hold the run data binding users -> pool-customers').toContain('pool-customers')
  })

  it('Restore saved draft launches with the saved run binding, not the scenario pool', async () => {
    await renderPage()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')!, 'Bound run'))
    await selectLaunchRelease()
    await bindUsersToPoolB()
    await act(async () => button('Save draft')?.click())
    expect(container.textContent).toContain('Draft saved in this browser tab')

    await act(async () => root.render(null))
    await renderPage()
    await act(async () => button('Restore saved draft')?.click())
    await flushPromises()
    // Control: the restore happened (run name came back).
    expect(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')?.value).toBe('Bound run')
    await selectLaunchRelease()
    await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 700)) })
    await flushPromises()
    expect(button('Start now')?.disabled).toBe(false)
    await act(async () => button('Start now')?.click())
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    const payload = apiMock.createTest.mock.calls[0][0] as { data_pools?: Array<{ alias: string; pool_id: string }> }
    // Correct behaviour: the restored run still binds users -> pool-customers (pool B).
    expect(payload.data_pools, 'restored run should launch with users -> pool-customers').toEqual(
      expect.arrayContaining([expect.objectContaining({ alias: 'users', pool_id: 'pool-customers' })]),
    )
  })

  it('after Save draft, a newly added run binding still triggers the leave prompt', async () => {
    left.mockClear()
    await renderPage()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')!, 'Saved run'))
    await act(async () => button('Save draft')?.click())
    expect(container.textContent).toContain('Draft saved in this browser tab')
    // Control: right after the save the page matches the draft, so leaving does not prompt.
    await act(async () => button('Leave Run setup')?.click())
    expect(left).toHaveBeenCalledTimes(1)

    // The only change after the save: a run data binding.
    await bindUsersToPoolB()
    await act(async () => button('Leave Run setup')?.click())
    // Correct behaviour: the unsaved binding is guarded (prompt shown, no navigation).
    expect(left, 'leaving with an unsaved run data binding must prompt, not navigate').toHaveBeenCalledTimes(1)
    expect(button('Discard changes')).toBeTruthy()
  })

  it('without a prior save, a run binding does trigger the leave prompt', async () => {
    left.mockClear()
    await renderPage()
    await bindUsersToPoolB()
    await act(async () => button('Leave Run setup')?.click())
    expect(left).not.toHaveBeenCalled()
    expect(button('Discard changes')).toBeTruthy()
  })
})

async function selectLaunchRelease() {
  const select = document.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')
  if (select && !select.value) await act(async () => setSelectValue(select, 'release-1'))
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

function setInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input) as HTMLInputElement, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

function setSelectValue(select: HTMLSelectElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(select) as HTMLSelectElement, 'value')?.set
  setter?.call(select, value)
  select.dispatchEvent(new Event('change', { bubbles: true }))
}
