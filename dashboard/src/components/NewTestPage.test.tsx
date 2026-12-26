// @vitest-environment jsdom

import { act, type ReactNode } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'

import NewTestPage from './NewTestPage'
import { runtimePanelButton } from './runtimeTabs/groupEditorTestNavigation'
import { CLEARABLE_RUNTIME_SECTIONS, type ClearableRuntimeSection } from './newTestRunModel'
import { pacingFromEdit } from './pacingEditModel'
import { PACING_TYPE_OPTIONS, THINK_TIME_TYPE_OPTIONS } from './runtime-settings/scenarioOverrideOptions'
import { resolveRuntimeOverrideFields } from './runtimeSettingsModel'
import { readNewTestDraft, saveNewTestDraft } from './newTestDraft'
import { persistNewTestQueueAttempt } from './newTestQueueAttempt'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { invalidateDataPools } from './useDataPools'
import type { EffectiveInputsResponse } from '../types/inputs'
import { ApiError } from '../hooks/apiClient'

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
const projectMock = vi.hoisted(() => ({
  activeProject: { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' } as {
    id: string
    name: string
    domain_id?: string
    created_at: string
    updated_at: string
  } | null,
}))

function scheduleWithDistinctWindowTimezones() {
  return {
    id: 'schedule-1',
    scenario_id: 'scenario-1',
    name: 'Regional Windows',
    cron_expr: '0 9 * * 1-5',
    timezone: 'America/New_York',
    enabled: true,
    revision: 4,
    approval_policy: 'auto',
    missed_run_policy: 'skip',
    blackout_windows: [{ name: 'UTC freeze', days_of_week: [1], start_time: '00:00', end_time: '01:00', timezone: 'UTC' }],
    maintenance_windows: [{ name: 'Berlin maintenance', days_of_week: [2], start_time: '02:00', end_time: '03:00', timezone: 'Europe/Berlin' }],
    availability_windows: [{ name: 'Tokyo business hours', days_of_week: [3], start_time: '09:00', end_time: '17:00', timezone: 'Asia/Tokyo' }],
    created_at: '2026-05-17T00:00:00Z',
    updated_at: '2026-05-18T00:00:00Z',
  }
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('../hooks/useProject', () => ({
  useProject: () => ({
    activeProject: projectMock.activeProject,
  }),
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
      <button type="button" onClick={() => props.onChange({ selection: 'unique' })}>
        stub change
      </button>
    </div>
  ),
}))

vi.mock('recharts', () => ({
  Area: () => <span data-testid="mock-area" />,
  AreaChart: ({ children }: { children?: ReactNode }) => <div data-testid="mock-load-profile-chart">{children}</div>,
  ComposedChart: ({ children }: { children?: ReactNode }) => <div data-testid="mock-load-profile-chart">{children}</div>,
  ReferenceLine: () => <span data-testid="mock-reference-line" />,
  CartesianGrid: () => <span data-testid="mock-cartesian-grid" />,
  Line: ({ dataKey, name }: { dataKey?: string; name?: string }) => <span data-testid="mock-line" data-key={dataKey || ''} data-name={name || ''} />,
  ReferenceArea: () => <span data-testid="mock-reference-area" />,
  ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div data-testid="mock-responsive-container">{children}</div>,
  Tooltip: () => <span data-testid="mock-tooltip" />,
  XAxis: ({ label, type, domain }: { label?: string | { value?: string }; type?: string; domain?: Array<string | number> }) => (
    <span
      data-testid="mock-x-axis"
      data-label={typeof label === 'string' ? label : label?.value ?? ''}
      data-type={type || ''}
      data-domain={domain?.join(',') || ''}
    />
  ),
  YAxis: ({ label, orientation }: { label?: string | { value?: string }; orientation?: string }) => (
    <span data-testid="mock-y-axis" data-label={typeof label === 'string' ? label : label?.value ?? ''} data-orientation={orientation || 'left'} />
  ),
}))

/** The first argument of a mock's most recent call. */
function lastCallArg(mock: { mock: { calls: unknown[][] } }): unknown {
  const calls = mock.mock.calls
  return calls.length ? calls[calls.length - 1][0] : undefined
}

describe('NewTestPage', () => {
  let container: HTMLDivElement
  let root: Root
  let consoleErrorSpy: ReturnType<typeof vi.spyOn>

  it('serializes newly selected random pacing with explicit safe bounds, reading typed amounts in milliseconds', () => {
    expect(pacingFromEdit('random_delay', '', undefined)).toEqual({
      type: 'random_delay',
      min_delay_ms: 1000,
      max_delay_ms: 1000,
    })
    expect(pacingFromEdit('random_interval', '', {
      type: 'random_interval',
      min_interval_ms: 7500,
      max_interval_ms: 2500,
    })).toEqual({
      type: 'random_interval',
      min_interval_ms: 2500,
      max_interval_ms: 7500,
    })
    expect(pacingFromEdit('fixed_delay', '750')).toEqual({
      type: 'fixed_delay',
      delay_ms: 750,
    })
    expect(pacingFromEdit('fixed_interval', '5000')).toEqual({
      type: 'fixed_interval',
      interval_ms: 5000,
    })
    expect(pacingFromEdit('random_delay', '2500')).toEqual({
      type: 'random_delay',
      min_delay_ms: 2500,
      max_delay_ms: 2500,
    })
  })

  beforeEach(() => {
    // Child monitoring controls use the shared transport directly. Keep their
    // unavailable-capability state local instead of contacting jsdom's origin.
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('Monitoring capabilities unavailable in this fixture')))
    window.localStorage.clear()
    window.sessionStorage.clear()
    projectMock.activeProject = { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)

    consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => undefined)

    apiMock.listApplications.mockResolvedValue({ applications: [{ id: 'app-1', name: 'ACC', project_id: 'project-1' }] })
    apiMock.listScripts.mockResolvedValue({ scripts: [] })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [{ id: 'pool-customers', name: 'Customers' }], count: 1 })
    apiMock.getDataPool.mockResolvedValue({ rows: [], total: 0 })
    apiMock.listProjectLiveTables.mockResolvedValue({ tables: [] })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({ editable: true, groups: [] } satisfies EffectiveInputsResponse)
    apiMock.listReleases.mockResolvedValue({ releases: [{ id: 'release-1', name: 'PI29', application_id: 'app-1' }] })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Multi-group (3 groups)',
          duration: '30m0s',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [
            { id: 'release-1', name: 'PI29', application_id: 'app-1' },
            { id: 'release-2', name: 'PI29', application_id: 'app-1' },
          ],
        },
      ],
    })
    window.sessionStorage.clear()
    apiMock.previewScenarioSchedule.mockResolvedValue({ occurrences: ['2026-09-14T13:00:00Z'] })
    apiMock.getScript.mockRejectedValue(new Error('No script access'))
    apiMock.createTest.mockResolvedValue({ id: 'test-1' })
    apiMock.getTest.mockRejectedValue(new Error('test not found'))
    apiMock.estimateTest.mockResolvedValue({})
    apiMock.preflightTest.mockResolvedValue({
      decision: 'start_now',
      start_now_allowed: true,
      schedule_allowed: false,
      queue_allowed: false,
      candidate_window: {
        start_at: '2026-05-12T20:00:00Z',
        end_at: '2026-05-12T20:10:00Z',
        duration_seconds: 600,
      },
      blocking_conflicts: [],
      warnings: [],
    })
    apiMock.startTest.mockResolvedValue({})
    apiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
    apiMock.bindTimeslot.mockResolvedValue({})
    apiMock.listScenarioSchedules.mockResolvedValue({ schedules: [], count: 0 })
    apiMock.listScenarioScheduleOccurrences.mockResolvedValue({ occurrences: [], count: 0 })
    apiMock.createScenarioSchedule.mockResolvedValue({ id: 'schedule-1' })
    apiMock.approveScenarioScheduleApproval.mockResolvedValue({ schedule: { id: 'schedule-1' } })
    apiMock.rejectScenarioScheduleApproval.mockResolvedValue({ schedule: { id: 'schedule-1' } })
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'tests_and_scenarios',
          name: 'Tests and Scenarios',
          description: 'Scenario definitions and runs.',
          operations: [
            { id: 'view_tests', label: 'View tests', allowed: true, grant_source: 'project' },
            { id: 'manage_tests', label: 'Manage tests', allowed: true, grant_source: 'project' },
            { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'project' },
          ],
        },
      ],
    })
    apiMock.getSystemSettings.mockResolvedValue({
      schedule_defaults: {
        approval_policy: 'auto',
        missed_run_policy: 'skip',
        blackout_start_time: '',
        blackout_end_time: '',
        availability_start_time: '',
        availability_end_time: '',
      },
    })
    apiMock.getSystemInventory.mockResolvedValue({
      execution_mode: 'distributed',
      controller: { id: 'controller-1', status: 'ready', address: ':8080', version: 'dev', execution_mode: 'distributed' },
      generators: [
        {
          target: 'gen-a:9090',
          generator_id: 'gen-a',
          region: 'east',
          status: 'connected',
          supported_protocols: ['http'],
          compatibility_state: 'compatible',
          drain_state: 'active',
          capacity_state: 'available',
          health_score: 100,
          available_capacity: 100,
          active_vusers: 0,
          cpu_percent: 0,
          memory_bytes: 0,
          goroutine_count: 1,
          cpu_limit_cores: 4,
          memory_limit_bytes: 8_589_934_592,
          max_vusers: 100,
        },
        {
          target: 'gen-b:9090',
          generator_id: 'gen-b',
          region: 'west',
          status: 'connected',
          supported_protocols: ['http'],
          compatibility_state: 'compatible',
          drain_state: 'active',
          capacity_state: 'available',
          health_score: 100,
          available_capacity: 200,
          active_vusers: 0,
          cpu_percent: 0,
          memory_bytes: 0,
          goroutine_count: 1,
          cpu_limit_cores: 4,
          memory_limit_bytes: 8_589_934_592,
          max_vusers: 200,
        },
      ],
    })
  })

  it('keeps archived scenario execution and schedule changes read-only', async () => {
    const initial = await apiMock.listScenarios()
    initial.scenarios[0].archived_at = '2026-10-02T00:00:00Z'
    apiMock.listScenarios.mockResolvedValue(initial)
    await act(async () => root.render(<NewTestPage activeApplication={{ id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }} activeRelease={{ id: 'release-1', name: 'Release', application_id: 'app-1', created_at: '', updated_at: '' }} releases={[]} initialScenarioId="scenario-1" onSelectTest={vi.fn()} onCreateRelease={vi.fn()} />))
    await flushPromises()
    expect(container.textContent).toContain('This scenario is archived')
    const start = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Start now')!
    expect(start.disabled).toBe(true)
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Schedules')!.click())
    expect(container.querySelector<HTMLInputElement>('[aria-label="Raw cron expression"]')?.disabled).toBe(true)
    expect(apiMock.createScenarioSchedule).not.toHaveBeenCalled()
  })

  it('suggests assigned applications, starts them without a release, and returns to the workspace release with the workspace application', async () => {
    const initial = await apiMock.listScenarios()
    initial.scenarios[0].library_assignment = { application: { id: 'app-2', name: 'Assigned App' }, releases: [{ id: 'release-2', name: 'Assigned Release', application_id: 'app-2' }], revision: 1 }
    apiMock.listScenarios.mockResolvedValue(initial)
    apiMock.listApplications.mockResolvedValue({ applications: [{ id: 'app-1', name: 'Workspace App', project_id: 'project-1' }, { id: 'app-2', name: 'Assigned App', project_id: 'project-1' }] })
    apiMock.listReleases.mockImplementation((id: string) => Promise.resolve({ releases: [{ id: id === 'app-2' ? 'release-2' : 'release-1', name: 'Assigned Release', application_id: id }] }))
    await act(async () => root.render(<NewTestPage activeApplication={{ id: 'app-1', name: 'Workspace App', created_at: '', updated_at: '' }} activeRelease={{ id: 'release-1', name: 'Workspace Release', application_id: 'app-1', created_at: '', updated_at: '' }} releases={[]} initialScenarioId={initial.scenarios[0].id} onSelectTest={vi.fn()} onCreateRelease={vi.fn()} />))
    await flushPromises()
    const application = Array.from(container.querySelectorAll('select')).find(select => select.closest('label')?.textContent?.includes('Launch application'))!
    const release = container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')!
    expect(application.value).toBe('app-2')
    expect(release.value).toBe('')
    expect(release.textContent).toContain('assigned')
    await act(async () => setSelectValue(release, 'release-2'))
    expect(release.value).toBe('release-2')
    // The workspace's release is the user's own choice of context.
    await act(async () => setSelectValue(application, 'app-1'))
    expect(release.value).toBe('release-1')
  })

  it('does not offer the legacy application or release, but keeps a selection already on them', async () => {
    const initial = await apiMock.listScenarios()
    apiMock.listScenarios.mockResolvedValue(initial)
    apiMock.listApplications.mockResolvedValue({ applications: [{ id: 'legacy-8c5e77bc13a2', name: 'Legacy', project_id: 'project-1' }, { id: 'app-1', name: 'Storefront', project_id: 'project-1' }] })
    const releases = [{ id: 'release-1', name: 'R1', application_id: 'app-1', created_at: '', updated_at: '' }, { id: 'legacy-imported', name: 'Imported Legacy', application_id: 'app-1', created_at: '', updated_at: '' }]
    apiMock.listReleases.mockResolvedValue({ releases })
    await act(async () => root.render(<NewTestPage activeApplication={{ id: 'app-1', name: 'Storefront', project_id: 'project-1', created_at: '', updated_at: '' }} activeRelease={releases[0]} releases={releases} initialScenarioId={initial.scenarios[0].id} onSelectTest={vi.fn()} onCreateRelease={vi.fn()} />))
    await flushPromises()
    const application = Array.from(container.querySelectorAll('select')).find(select => select.closest('label')?.textContent?.includes('Launch application'))!
    const release = container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')!
    expect(Array.from(application.options).map(option => option.textContent)).toEqual(['Select application', 'Storefront'])
    expect(Array.from(release.options).map(option => option.textContent)).toEqual(['Select release', 'R1'])
    // The schedule form offers the same releases.
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Schedules')!.click())
    const scheduleRelease = container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-release-label"]')!
    expect(Array.from(scheduleRelease.options).map(option => option.textContent)).toEqual(['Select release', 'R1'])
  })

  it('leaves the release to the user when the scenario is assigned to another release of the application', async () => {
    const initial = await apiMock.listScenarios()
    initial.scenarios[0].library_assignment = { application: { id: 'app-1', name: 'App' }, releases: [{ id: 'release-2', name: 'Assigned Release', application_id: 'app-1' }], revision: 1 }
    apiMock.listScenarios.mockResolvedValue(initial)
    const releases = [{ id: 'release-1', name: 'Workspace Release', application_id: 'app-1', created_at: '', updated_at: '' }, { id: 'release-2', name: 'Assigned Release', application_id: 'app-1', created_at: '', updated_at: '' }]
    apiMock.listReleases.mockResolvedValue({ releases })
    await act(async () => root.render(<NewTestPage activeApplication={{ id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }} activeRelease={releases[0]} releases={releases} initialScenarioId={initial.scenarios[0].id} onSelectTest={vi.fn()} onCreateRelease={vi.fn()} />))
    await flushPromises()
    const release = container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')!
    expect(release.value).toBe('')
    expect(Array.from(release.options).find(option => option.value === 'release-2')?.textContent).toBe('Assigned Release — assigned')
  })

  it('starts at the workspace release and links each launch blocker to its field', async () => {
    const initial = await apiMock.listScenarios()
    const workspace = { activeApplication: { id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }, releases: [{ id: 'release-1', name: 'Release', application_id: 'app-1', created_at: '', updated_at: '' }], initialScenarioId: initial.scenarios[0].id, onSelectTest: vi.fn(), onCreateRelease: vi.fn() }
    await act(async () => root.render(<NewTestPage {...workspace} activeRelease={{ id: 'release-1', name: 'Release', application_id: 'app-1', created_at: '', updated_at: '' }} />))
    await flushPromises()
    const release = container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')!
    expect(release.value).toBe('release-1')
    expect(container.querySelector('#new-test-launch-blockers')?.textContent ?? '').not.toContain('release')
    // Required fields come before the optional ones.
    const application = container.querySelector<HTMLSelectElement>('[aria-label="Launch application"]')!
    const runName = container.querySelector('[aria-labelledby="new-test-run-name-label"]')!
    const monitoring = container.querySelector('.new-test-monitoring')!
    expect(application.compareDocumentPosition(release) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(release.compareDocumentPosition(runName) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(runName.compareDocumentPosition(monitoring) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    // Without a workspace release, the blocker takes the user to the field.
    await act(async () => root.render(null))
    await act(async () => root.render(<NewTestPage {...workspace} activeRelease={null} />))
    await flushPromises()
    const link = Array.from(container.querySelectorAll<HTMLButtonElement>('#new-test-launch-blockers button')).find(button => button.textContent === 'Select or create a release')
    expect(link).toBeTruthy()
    await act(async () => link!.click())
    expect(document.activeElement).toBe(container.querySelector('[aria-labelledby="new-test-release-label"]'))
  })

  it('says why the launch buttons are disabled until a release is chosen', async () => {
    const initial = await apiMock.listScenarios()
    await act(async () => root.render(<NewTestPage activeApplication={{ id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }} activeRelease={null} releases={[{ id: 'release-1', name: 'Release', application_id: 'app-1', created_at: '', updated_at: '' }]} initialScenarioId={initial.scenarios[0].id} onSelectTest={vi.fn()} onCreateRelease={vi.fn()} />))
    await flushPromises()
    const blockers = container.querySelector('#new-test-launch-blockers')
    expect(blockers?.textContent).toContain('Select or create a release')
    const start = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Start now')!
    expect(start.getAttribute('aria-describedby')?.split(' ')).toContain('new-test-launch-blockers')
    await selectLaunchRelease()
    expect(container.querySelector('#new-test-launch-blockers')?.textContent ?? '').not.toContain('release')
  })

  it('keeps an explicit release through transient workspace application hydration', async () => {
    const props = { activeApplication: { id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }, activeRelease: null, releases: [{ id: 'release-1', name: 'Release', application_id: 'app-1', created_at: '', updated_at: '' }], onSelectTest: vi.fn(), onCreateRelease: vi.fn() }
    await act(async () => root.render(<NewTestPage {...props} />))
    await flushPromises()
    await selectLaunchRelease()
    await act(async () => root.render(<NewTestPage {...props} activeApplication={{ ...props.activeApplication, id: 'transient-app' }} />))
    await act(async () => root.render(<NewTestPage {...props} />))
    expect(container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')?.value).toBe('release-1')
  })

  it('does not replace a release choice when assignment suggestions arrive late', async () => {
    const initial = await apiMock.listScenarios()
    initial.scenarios[0].library_assignment = { application: { id: 'app-2', name: 'Assigned App' }, releases: [], revision: 1 }
    apiMock.listScenarios.mockResolvedValue(initial)
    let resolveApplications!: (value: unknown) => void
    apiMock.listApplications.mockImplementation(() => new Promise(resolve => { resolveApplications = resolve }))
    await act(async () => root.render(<NewTestPage activeApplication={{ id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }} activeRelease={null} releases={[{ id: 'release-1', name: 'Release', application_id: 'app-1', created_at: '', updated_at: '' }]} initialScenarioId={initial.scenarios[0].id} onSelectTest={vi.fn()} onCreateRelease={vi.fn()} />))
    await selectLaunchRelease()
    await act(async () => resolveApplications({ applications: [{ id: 'app-1', name: 'App', project_id: 'project-1' }, { id: 'app-2', name: 'Assigned App', project_id: 'project-1' }] }))
    expect(container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')?.value).toBe('release-1')
    expect(container.querySelector<HTMLSelectElement>('[aria-label="Launch application"]')?.value).toBe('app-1')
  })

  it('keeps an explicit application override when scenario assignments arrive before a release is chosen', async () => {
    const initial = await apiMock.listScenarios()
    initial.scenarios[0].library_assignment = { application: { id: 'app-1', name: 'Assigned App' }, releases: [], revision: 1 }
    let resolveScenarios!: (value: unknown) => void
    apiMock.listScenarios.mockImplementation(() => new Promise(resolve => { resolveScenarios = resolve }))
    apiMock.listApplications.mockResolvedValue({ applications: [{ id: 'app-1', name: 'Assigned App', project_id: 'project-1' }, { id: 'app-2', name: 'Override App', project_id: 'project-1' }] })
    await act(async () => root.render(<NewTestPage activeApplication={{ id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }} activeRelease={null} releases={[]} initialScenarioId={initial.scenarios[0].id} onSelectTest={vi.fn()} onCreateRelease={vi.fn()} />))
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-label="Launch application"]')!, 'app-2'))
    await act(async () => resolveScenarios(initial))
    expect(container.querySelector<HTMLSelectElement>('[aria-label="Launch application"]')?.value).toBe('app-2')
    expect(container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')?.value).toBe('')
  })

  it('keeps a schedule release choice through transient workspace hydration', async () => {
    const props = { activeApplication: { id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }, activeRelease: null, releases: [{ id: 'release-1', name: 'Release', application_id: 'app-1', created_at: '', updated_at: '' }], onSelectTest: vi.fn(), onCreateRelease: vi.fn() }
    await act(async () => root.render(<NewTestPage {...props} />))
    await flushPromises()
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Schedules')!.click())
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-release-label"]')!, 'release-1'))
    await act(async () => root.render(<NewTestPage {...props} activeApplication={{ ...props.activeApplication, id: 'transient-app' }} />))
    await act(async () => root.render(<NewTestPage {...props} />))
    expect(container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-release-label"]')?.value).toBe('release-1')
  })

  it('fences duplicate release creation and ignores its result after application changes', async () => {
    const apps = [{ id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }, { id: 'app-2', name: 'Other', project_id: 'project-1', created_at: '', updated_at: '' }]
    apiMock.listApplications.mockResolvedValue({ applications: apps })
    let resolveRelease!: (value: { id: string; name: string; application_id: string; created_at: string; updated_at: string }) => void
    const create = vi.fn(() => new Promise<Parameters<typeof resolveRelease>[0]>(resolve => { resolveRelease = resolve }))
    await act(async () => root.render(<NewTestPage activeApplication={apps[0]} activeRelease={null} releases={[]} onSelectTest={vi.fn()} onCreateRelease={create} />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === '+ New Release')!.click())
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('[aria-label="New release name"]')!, 'Created release'))
    const add = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add')!
    await act(async () => { add.click(); add.click() })
    expect(create).toHaveBeenCalledTimes(1)
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-label="Launch application"]')!, 'app-2'))
    await act(async () => resolveRelease({ id: 'created', name: 'Created release', application_id: 'app-1', created_at: '', updated_at: '' }))
    const release = container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')!
    expect(release.value).toBe('')
    expect(release.textContent).not.toContain('Created release')
  })

  it('reports release creation failures in an override application', async () => {
    const apps = [{ id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }, { id: 'app-2', name: 'Other', project_id: 'project-1', created_at: '', updated_at: '' }]
    apiMock.listApplications.mockResolvedValue({ applications: apps })
    apiMock.createRelease.mockRejectedValue(new Error('Release creation unavailable'))
    await act(async () => root.render(<NewTestPage activeApplication={apps[0]} activeRelease={null} releases={[]} onSelectTest={vi.fn()} onCreateRelease={vi.fn()} />))
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-label="Launch application"]')!, 'app-2'))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === '+ New Release')!.click())
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('[aria-label="New release name"]')!, 'Created release'))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add')!.click())
    expect(apiMock.createRelease).toHaveBeenCalledWith('app-2', { name: 'Created release' })
    expect(container.textContent).toContain('Release creation unavailable')
  })

  it('preserves a newly created release when an older catalog read resolves late', async () => {
    const created = { id: 'created', name: 'Created release', application_id: 'app-1', created_at: '', updated_at: '' }
    let resolveOldCatalog!: (value: { releases: typeof created[] }) => void
    apiMock.listReleases.mockImplementationOnce(() => new Promise(resolve => { resolveOldCatalog = resolve }))
      .mockResolvedValue({ releases: [created] })
    await act(async () => root.render(<NewTestPage activeApplication={{ id: 'app-1', name: 'App', project_id: 'project-1', created_at: '', updated_at: '' }} activeRelease={null} releases={[]} onSelectTest={vi.fn()} onCreateRelease={vi.fn().mockResolvedValue(created)} />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === '+ New Release')!.click())
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('[aria-label="New release name"]')!, created.name))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add')!.click())
    await act(async () => resolveOldCatalog({ releases: [] }))
    expect(container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')?.value).toBe(created.id)
    expect(apiMock.listReleases).toHaveBeenCalledTimes(2)
  })

  it('reapplies assignment suggestions when returning through a project without scenarios', async () => {
    const initial = await apiMock.listScenarios()
    initial.scenarios[0].library_assignment = { application: { id: 'app-2', name: 'Assigned App' }, releases: [], revision: 1 }
    apiMock.listScenarios.mockImplementation(() => Promise.resolve(projectMock.activeProject?.id === 'project-1' ? initial : { scenarios: [] }))
    apiMock.listApplications.mockResolvedValue({ applications: [{ id: 'app-1', name: 'Workspace', project_id: 'project-1' }, { id: 'app-2', name: 'Assigned App', project_id: 'project-1' }] })
    const props = { activeApplication: { id: 'app-1', name: 'Workspace', project_id: 'project-1', created_at: '', updated_at: '' }, activeRelease: null, releases: [], initialScenarioId: initial.scenarios[0].id, onSelectTest: vi.fn(), onCreateRelease: vi.fn() }
    await act(async () => root.render(<NewTestPage {...props} />))
    expect(container.querySelector<HTMLSelectElement>('[aria-label="Launch application"]')?.value).toBe('app-2')
    projectMock.activeProject = { id: 'project-2', name: 'Empty', created_at: '', updated_at: '' }
    await act(async () => root.render(<NewTestPage {...props} activeApplication={null} />))
    projectMock.activeProject = { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    await act(async () => root.render(<NewTestPage {...props} />))
    expect(container.querySelector<HTMLSelectElement>('[aria-label="Launch application"]')?.value).toBe('app-2')
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    document.querySelectorAll('.ux-dialog-layer').forEach(node => node.remove())
    invalidateDataPools('project-1')
    consoleErrorSpy.mockRestore()
    window.localStorage.clear()
    window.sessionStorage.clear()
    vi.clearAllMocks()
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('edits and round-trips random delay bounds in the global run-default editor', async () => {
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const runtimeDefaultsToggle = container.querySelector('.new-test-runtime-defaults summary')
    await act(async () => runtimeDefaultsToggle?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    const pacingCard = Array.from(container.querySelectorAll('button.new-test-default-card'))
      .find(button => button.textContent?.includes('Pacing'))
    expect(pacingCard).toBeTruthy()
    await act(async () => pacingCard?.dispatchEvent(new MouseEvent('click', { bubbles: true })))

    const modal = document.querySelector('.run-default-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const pacing = findControlByLabel<HTMLSelectElement>(modal, 'Pacing', 'select')
    expect(pacing).toBeTruthy()
    if (!pacing) return
    await act(async () => setSelectValue(pacing, 'random_delay'))

    const minimum = findControlByLabel<HTMLInputElement>(modal, 'Minimum delay (ms)', 'input')
    const maximum = findControlByLabel<HTMLInputElement>(modal, 'Maximum delay (ms)', 'input')
    expect(minimum?.value).toBe('1000')
    expect(maximum?.value).toBe('1000')
    expect(maximum).toBeTruthy()
    expect(minimum).toBeTruthy()
    if (!minimum || !maximum) return
    await act(async () => {
      setInputValue(minimum, '250')
      setInputValue(maximum, '750')
    })
    const save = Array.from(modal.querySelectorAll('button'))
      .find(button => button.textContent === 'Apply to this run')
    await act(async () => save?.dispatchEvent(new MouseEvent('click', { bubbles: true })))

    expect(pacingCard?.textContent).toContain('Random delay · 250–750 ms')
    await act(async () => pacingCard?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    const reopened = document.querySelector('.run-default-modal') as HTMLElement | null
    expect(reopened).toBeTruthy()
    if (!reopened) return
    expect(findControlByLabel<HTMLInputElement>(reopened, 'Minimum delay (ms)', 'input')?.value).toBe('250')
    expect(findControlByLabel<HTMLInputElement>(reopened, 'Maximum delay (ms)', 'input')?.value).toBe('750')
  })

  it('links from the scenario selection section to the scenario builder', async () => {
    const openScenarioBuilder = vi.fn()

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
          onOpenScenarioBuilder={openScenarioBuilder}
        />,
      )
    })

    await flushPromises()

    const builderLink = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Open scenario builder')
    expect(builderLink).toBeTruthy()
    expect(builderLink?.className).toContain('new-test-builder-button')

    await act(async () => {
      builderLink?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(openScenarioBuilder).toHaveBeenCalledTimes(1)
  })

  it('shows a first-run scenario state and does not complete Run setup without a name', async () => {
    apiMock.listScenarios.mockResolvedValue({ scenarios: [] })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
          onOpenScenarioBuilder={vi.fn()}
        />,
      )
    })
    await flushPromises()

    expect(container.textContent).toContain('No scenarios are available yet. Create the first reusable workload in the scenario builder.')
    expect(container.textContent).not.toContain('No scenarios match this search.')
    const runSetupStep = Array.from(container.querySelectorAll<HTMLElement>('.new-test-step'))
      .find(step => step.querySelector('h2')?.textContent === 'Run setup')
    const stepIndicator = runSetupStep?.querySelector('.new-test-step-index')
    expect(stepIndicator?.textContent).toBe('2')
    expect(stepIndicator?.classList.contains('complete')).toBe(false)
  })

  it('defaults to the provided scenario when opening from the scenario builder', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            { order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10 },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
        {
          id: 'scenario-2',
          name: 'Builder Created Scenario',
          duration: '20m',
          scenario_mode: 'goal_oriented',
          scripts: [
            { order: 1, name: 'Orders', script_id: 'script-2', script_name: 'Order API', protocol: 'http', vusers: 25 },
          ],
          script_count: 1,
          created_at: '2026-05-13T20:00:00Z',
          updated_at: '2026-05-13T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          initialScenarioId="scenario-2"
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    // A scenario the user arrives with is chosen: the list folds away and
    // the scenario's card shows its groups.
    const card = container.querySelector('[aria-label="Selected scenario"]')
    expect(card?.querySelector('h3')?.textContent).toContain('Builder Created Scenario')
    expect(card?.textContent).toContain('Goal')
    expect(card?.querySelector('.new-test-script-table')?.textContent).toContain('Order API')
    expect(container.querySelector('.new-test-scenario-table')).toBeNull()
    expect(Array.from(card!.querySelectorAll('button')).some(button => button.textContent === 'Change scenario')).toBe(true)
  })

  it('treats the calendar date prefill as navigation context rather than an unsaved edit', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <NewTestPage
            activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
            activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
            releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
            initialScenarioId="scenario-1"
            initialPrefillStartLocal="2026-10-01T09:00"
            onSelectTest={vi.fn()}
            onCreateRelease={vi.fn().mockResolvedValue(null)}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const schedulesButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Schedules')
    expect(schedulesButton).toBeDefined()
    await act(async () => {
      schedulesButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).not.toContain('Unsaved changes')
    expect(container.textContent).toContain('Scenario schedule')
  })

  it('preserves a run name entered before the scenario catalog finishes loading', async () => {
    const catalog = await apiMock.listScenarios()
    let resolveCatalog!: (value: typeof catalog) => void
    apiMock.listScenarios.mockReturnValue(new Promise(resolve => { resolveCatalog = resolve }))
    await act(async () => {
      root.render(<NewTestPage
        activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
        activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
        releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
        initialScenarioId="scenario-1" onSelectTest={vi.fn()}
        onCreateRelease={vi.fn().mockResolvedValue(null)}
      />)
    })
    const name = container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')!
    expect(name).toBeTruthy()
    await act(async () => { setInputValue(name, 'Operator launch name') })
    expect(name.value).toBe('Operator launch name')
    await act(async () => { resolveCatalog(catalog) })
    await flushPromises()
    expect(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')?.value).toBe('Operator launch name')
  })

  it('reseeds the run name when explicitly reselecting a cleared scenario', async () => {
    await act(async () => root.render(<NewTestPage
      activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
      activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
      releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
      initialScenarioId="scenario-1" onSelectTest={vi.fn()}
      onCreateRelease={vi.fn().mockResolvedValue(null)}
    />))
    await flushPromises()
    const tab = (name: string) => Array.from(container.querySelectorAll('button')).find(button => button.textContent === name)!
    await act(async () => tab('Schedules').click())
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-scenario-label"]')!, ''))
    await act(async () => tab('Run setup').click())
    const row = container.querySelector<HTMLTableRowElement>('.new-test-scenario-table-row')!
    await act(async () => row.click())
    expect(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')?.value).toBe('Multi-group (3 groups)')
  })

  it('retains a dirty run setup when switching tabs without creating a test', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <NewTestPage
            activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
            activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
            releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
            initialScenarioId="scenario-1"
            onSelectTest={vi.fn()}
            onCreateRelease={vi.fn().mockResolvedValue(null)}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const runNameInput = container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')
    expect(runNameInput).toBeTruthy()
    if (!runNameInput) return

    await act(async () => {
      setInputValue(runNameInput, 'Dirty run setup')
      runNameInput.dispatchEvent(new Event('input', { bubbles: true }))
    })

    const schedulesButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Schedules')
    expect(schedulesButton).toBeDefined()
    await act(async () => {
      schedulesButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).not.toContain('Unsaved changes')
    expect(container.textContent).toContain('Scenario schedule')
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Run setup')?.click())
    expect(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')?.value).toBe('Dirty run setup')
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(apiMock.startTest).not.toHaveBeenCalled()
  })

  it('guards scenario row changes that would discard dirty launch overrides', async () => {
    const currentScenarios = await apiMock.listScenarios()
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        ...currentScenarios.scenarios,
        {
          id: 'scenario-2',
          name: 'Alternate Checkout',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [{ order: 1, name: 'Alternate', script_id: 'script-2', script_name: 'Alternate Script', protocol: 'http', vusers: 5 }],
          script_count: 1,
          created_at: '2026-05-13T20:00:00Z',
          updated_at: '2026-05-13T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <NewTestPage
            activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
            activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
            releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
            initialScenarioId="scenario-1"
            onSelectTest={vi.fn()}
            onCreateRelease={vi.fn().mockResolvedValue(null)}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const runNameInput = container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Change scenario')?.click())
    const alternateRow = Array.from(container.querySelectorAll<HTMLTableRowElement>('.new-test-scenario-table-row'))
      .find(row => row.textContent?.includes('Alternate Checkout'))
    expect(runNameInput).toBeTruthy()
    expect(alternateRow).toBeTruthy()
    await act(async () => {
      if (runNameInput) setInputValue(runNameInput, 'Dirty launch name')
      alternateRow?.click()
    })

    expect(container.textContent).toContain('Unsaved changes')
    expect(container.querySelector('.new-test-scenario-table-row.selected')?.textContent).toContain('Multi-group')

    const discardButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Discard changes'))
    await act(async () => discardButton?.click())

    expect(container.querySelector('[aria-label="Selected scenario"] h3')?.textContent).toContain('Alternate Checkout')
    expect(container.querySelector('.new-test-scenario-table')).toBeNull()
    expect(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')?.value).not.toBe('Dirty launch name')
  })

  it('preserves an open run-default editor when the page tab changes', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <NewTestPage
            activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
            activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
            releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
            initialScenarioId="scenario-1"
            onSelectTest={vi.fn()}
            onCreateRelease={vi.fn().mockResolvedValue(null)}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const durationCard = Array.from(container.querySelectorAll<HTMLButtonElement>('button.new-test-default-card'))
      .find(button => button.textContent?.includes('Duration'))
    await act(async () => durationCard?.click())
    const durationInput = document.querySelector<HTMLInputElement>('.run-default-modal input[aria-label="Run duration"]')
    expect(durationInput).toBeTruthy()
    await act(async () => {
      if (durationInput) setInputValue(durationInput, '45')
    })

    const schedulesButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Schedules')
    await act(async () => schedulesButton?.click())

    expect(container.textContent).not.toContain('Unsaved changes')
    expect(document.querySelector('.run-default-modal')).toBeTruthy()
  })

  it('rejects invalid duration text in run and group overrides', async () => {
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          initialScenarioId="scenario-1"
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const durationCard = Array.from(container.querySelectorAll<HTMLButtonElement>('button.new-test-default-card'))
      .find(button => button.textContent?.includes('Duration'))
    await act(async () => durationCard?.click())
    const durationModal = document.querySelector('.run-default-modal') as HTMLElement
    // The shared number + unit duration control: a non-positive amount is invalid.
    const durationInput = durationModal.querySelector<HTMLInputElement>('input[aria-label="Run duration"]')
    await act(async () => {
      if (durationInput) setInputValue(durationInput, '0')
    })
    expect(durationInput?.getAttribute('aria-invalid')).toBe('true')
    await act(async () => {
      Array.from(durationModal.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply to this run')?.click()
    })
    expect(document.querySelector('.run-default-modal')).toBe(durationModal)
    expect(container.textContent).toContain('Run duration must be a positive Go duration')

    await act(async () => {
      Array.from(durationModal.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Cancel')?.click()
    })
    const selectedScenario = container.querySelector<HTMLTableRowElement>('.new-test-scenario-table-row.selected')
    await act(async () => selectedScenario?.click())
    await act(async () => container.querySelector<HTMLTableRowElement>('.new-test-script-row')?.click())
    const groupModal = document.querySelector('.run-group-modal') as HTMLElement
    const rampUp = groupModal.querySelector<HTMLInputElement>('input[aria-label="Ramp up"]')
    await act(async () => {
      if (rampUp) setInputValue(rampUp, '-5')
    })
    expect(rampUp?.getAttribute('aria-invalid')).toBe('true')
    await act(async () => {
      Array.from(groupModal.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply to this run')?.click()
    })
    expect(document.querySelector('.run-group-modal')).toBe(groupModal)
    expect(container.textContent).toContain('Ramp up must be a non-negative Go duration')

    // Zero is a valid ramp (start the group at once).
    await act(async () => {
      if (rampUp) setInputValue(rampUp, '0')
    })
    expect(rampUp?.getAttribute('aria-invalid')).toBe('false')
    await act(async () => {
      Array.from(groupModal.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply to this run')?.click()
    })
    expect(document.querySelector('.run-group-modal')).toBeNull()
  })

  it('lets an operator intentionally clear the seeded run name', async () => {
    const props = {
      activeApplication: { id: 'app-1', name: 'ACC', created_at: '', updated_at: '' },
      activeRelease: { id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' },
      releases: [{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }],
      initialScenarioId: 'scenario-1',
      onSelectTest: vi.fn(),
      onCreateRelease: vi.fn().mockResolvedValue(null),
    }
    await act(async () => { root.render(<NewTestPage {...props} />) })
    await flushPromises()
    const runNameInput = container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')
    expect(runNameInput?.value).toBe('Multi-group (3 groups)')

    await act(async () => {
      if (runNameInput) setInputValue(runNameInput, '')
    })
    await flushPromises()
    await act(async () => { root.render(<NewTestPage {...props} />) })
    await flushPromises()

    expect(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')?.value).toBe('')
  })

  it('saves a local draft with pending group edits without creating or starting a test', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <NewTestPage
            activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
            activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
            releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
            initialScenarioId="scenario-1"
            onSelectTest={vi.fn()}
            onCreateRelease={vi.fn().mockResolvedValue(null)}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const selectedScenario = container.querySelector<HTMLTableRowElement>('.new-test-scenario-table-row.selected')
    await act(async () => selectedScenario?.click())
    const groupRow = container.querySelector<HTMLTableRowElement>('.new-test-script-row')
    await act(async () => groupRow?.click())
    const groupModal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(groupModal).toBeTruthy()
    const vusersInput = groupModal ? findControlByLabel<HTMLInputElement>(groupModal, 'VUsers', 'input') : null
    await act(async () => {
      if (vusersInput) setInputValue(vusersInput, '25')
    })

    const saveDraft = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save draft')
    await act(async () => saveDraft?.click())
    const saved = readNewTestDraft('project-1', 'app-1')
    expect(saved).not.toBeNull()
    expect(Object.values(saved!.groupRunOverrides)[0].vusers).toBe(25)
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(apiMock.startTest).not.toHaveBeenCalled()
    expect(apiMock.createScenarioSchedule).not.toHaveBeenCalled()
  })

  it('omits previously tested release tags without duplicate key warnings', async () => {
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    expect(apiMock.listScenarios).toHaveBeenCalledWith('project-1', 'all')

    const duplicateKeyWarning = consoleErrorSpy.mock.calls.some(([message]: unknown[]) =>
      typeof message === 'string' && message.includes('Encountered two children with the same key'),
    )

    expect(duplicateKeyWarning).toBe(false)

    const releaseTags = Array.from(container.querySelectorAll('.new-test-tag')).map((element) => element.textContent)
    expect(releaseTags).toEqual([])
    expect(container.textContent).not.toContain('Previously Tested')
  })

  it('creates a scenario schedule from the schedules view', async () => {
    apiMock.getSystemSettings.mockResolvedValueOnce({
      schedule_defaults: {
        approval_policy: 'production',
        missed_run_policy: 'catch_up_once',
        blackout_start_time: '00:00',
        blackout_end_time: '06:00',
        availability_start_time: '09:00',
        availability_end_time: '17:00',
      },
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    const runSetupButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Run setup')
    const schedulesButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Schedules')
    expect(runSetupButton).toBeTruthy()
    expect(schedulesButton).toBeTruthy()
    expect(runSetupButton?.getAttribute('aria-pressed')).toBe('true')
    expect(schedulesButton?.getAttribute('aria-pressed')).toBe('false')

    await act(async () => {
      schedulesButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(runSetupButton?.getAttribute('aria-pressed')).toBe('false')
    expect(schedulesButton?.getAttribute('aria-pressed')).toBe('true')

    const scheduleRelease = container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-release-label"]')!
    await act(async () => setSelectValue(scheduleRelease, 'release-1'))
    const saveButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Create schedule')
    expect(saveButton).toBeTruthy()
    // The form's submit sits at its end, after the fields it saves.
    expect(saveButton?.closest('.new-test-schedule-actions')).toBeTruthy()
    expect(saveButton?.closest('.new-test-schedule-fields')?.lastElementChild?.contains(saveButton!)).toBe(true)
    const scheduleStepHeader = Array.from(container.querySelectorAll('.new-test-step-header')).find(header => header.querySelector('h2')?.textContent === 'Scenario schedule')
    expect(scheduleStepHeader?.querySelector('button')).toBeNull()
    expect(container.textContent).not.toContain('Calendar Windows')
    expect(container.textContent).not.toContain('Missed Run Policy')

    await flushDebouncedPreflight()
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.listScenarioSchedules).toHaveBeenCalledWith('scenario-1')
    expect(apiMock.createScenarioSchedule).toHaveBeenCalledWith('scenario-1', expect.objectContaining({
      name: 'Multi-group (3 groups) Schedule',
      cron_expr: '0 9 * * 1-5',
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
      enabled: true,
      approval_policy: 'production',
      missed_run_policy: 'catch_up_once',
      blackout_windows: [expect.objectContaining({ start_time: '00:00', end_time: '06:00', timezone: Intl.DateTimeFormat().resolvedOptions().timeZone })],
      availability_windows: [expect.objectContaining({ start_time: '09:00', end_time: '17:00', timezone: Intl.DateTimeFormat().resolvedOptions().timeZone })],
    }))
  })

  it('preserves per-window timezones when an existing schedule is saved without window edits', async () => {
    apiMock.listScenarioSchedules.mockResolvedValue({ schedules: [scheduleWithDistinctWindowTimezones()], count: 1 })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const schedulesButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Schedules')
    await act(async () => schedulesButton?.click())
    await flushPromises()

    const editButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')
    await act(async () => editButton?.click())
    const updateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save schedule')
    await flushDebouncedPreflight()
    await act(async () => updateButton?.click())
    await flushPromises()

    expect(apiMock.updateScenarioSchedule).toHaveBeenCalledWith('scenario-1', 'schedule-1', expect.objectContaining({
      timezone: 'America/New_York',
      expected_revision: 4,
      blackout_windows: [expect.objectContaining({ name: 'UTC freeze', timezone: 'UTC' })],
      maintenance_windows: [expect.objectContaining({ name: 'Berlin maintenance', timezone: 'Europe/Berlin' })],
      availability_windows: [expect.objectContaining({ name: 'Tokyo business hours', timezone: 'Asia/Tokyo' })],
    }))
  })

  it('confirms a schedule delete with the shared destructive confirmation', async () => {
    apiMock.listScenarioSchedules.mockResolvedValue({ schedules: [scheduleWithDistinctWindowTimezones()], count: 1 })
    apiMock.deleteScenarioSchedule.mockResolvedValue(undefined)
    const confirm = vi.fn(() => false)
    vi.stubGlobal('confirm', confirm)

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Schedules')?.click())
    await flushPromises()

    const deleteButton = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Delete')
    await act(async () => deleteButton()?.click())
    await flushPromises()
    expect(confirm).toHaveBeenCalledWith(expect.stringMatching(/^Permanently delete schedule “.+”\? Future runs managed by this schedule will no longer fire\. This cannot be undone\.$/))
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    expect(apiMock.deleteScenarioSchedule).not.toHaveBeenCalled()

    confirm.mockReturnValue(true)
    await act(async () => deleteButton()?.click())
    await flushPromises()
    expect(apiMock.deleteScenarioSchedule).toHaveBeenCalledWith('scenario-1', 'schedule-1')
  })

  it('shows and edits a per-window timezone independently of the cron timezone', async () => {
    apiMock.listScenarioSchedules.mockResolvedValue({ schedules: [scheduleWithDistinctWindowTimezones()], count: 1 })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const schedulesButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Schedules')
    await act(async () => schedulesButton?.click())
    await flushPromises()

    const editButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')
    await act(async () => editButton?.click())
    const maintenanceStart = container.querySelector<HTMLInputElement>('[aria-label="Maintenance window 1 start time"]')
    const maintenanceTimezone = container.querySelector<HTMLInputElement>('[aria-label="Maintenance window 1 timezone"]')
    expect(maintenanceStart).toBeTruthy()
    expect(maintenanceTimezone?.value).toBe('Europe/Berlin')
    await act(async () => {
      if (maintenanceStart) setInputValue(maintenanceStart, '02:30')
      if (maintenanceTimezone) setInputValue(maintenanceTimezone, 'Asia/Tokyo')
    })
    const updateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save schedule')
    await flushDebouncedPreflight()
    await act(async () => updateButton?.click())
    await flushPromises()

    expect(apiMock.updateScenarioSchedule).toHaveBeenCalledWith('scenario-1', 'schedule-1', expect.objectContaining({
      maintenance_windows: [expect.objectContaining({
        name: 'Berlin maintenance',
        start_time: '02:30',
        end_time: '03:00',
        timezone: 'Asia/Tokyo',
      })],
    }))
  })

  it('ignores a stale schedule response after the selected scenario changes', async () => {
    let resolveScenarioOne: ((value: { schedules: ReturnType<typeof scheduleWithDistinctWindowTimezones>[]; count: number }) => void) | undefined
    const scenarioOneSchedules = new Promise<{ schedules: ReturnType<typeof scheduleWithDistinctWindowTimezones>[]; count: number }>(resolve => {
      resolveScenarioOne = resolve
    })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Scenario One',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [],
          script_count: 0,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
        {
          id: 'scenario-2',
          name: 'Scenario Two',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [],
          script_count: 0,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })
    apiMock.listScenarioSchedules.mockImplementation((scenarioID: string) => {
      if (scenarioID === 'scenario-1') return scenarioOneSchedules
      return Promise.resolve({
        schedules: [{
          ...scheduleWithDistinctWindowTimezones(),
          id: 'schedule-2',
          scenario_id: 'scenario-2',
          name: 'Scenario Two Schedule',
        }],
        count: 1,
      })
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    expect(apiMock.listScenarioSchedules).toHaveBeenCalledWith('scenario-1')

    const schedulesButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Schedules')
    await act(async () => schedulesButton?.click())
    const scenarioSelect = container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-scenario-label"]')
    expect(scenarioSelect).toBeTruthy()
    await act(async () => {
      if (scenarioSelect) setSelectValue(scenarioSelect, 'scenario-2')
    })
    await flushPromises()
    expect(container.textContent).toContain('Scenario Two Schedule')

    await act(async () => {
      resolveScenarioOne?.({
        schedules: [{ ...scheduleWithDistinctWindowTimezones(), name: 'Stale Scenario One Schedule' }],
        count: 1,
      })
    })
    await flushPromises()

    expect(container.textContent).toContain('Scenario Two Schedule')
    expect(container.querySelector('[aria-label="Selected scenario schedules"]')?.textContent).not.toContain('Stale Scenario One Schedule')
  })

  it('preserves a dirty recurring draft across both page tabs', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <NewTestPage
            activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
            activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
            releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
            onSelectTest={vi.fn()}
            onCreateRelease={vi.fn().mockResolvedValue(null)}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const schedulesButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Schedules')
    await act(async () => schedulesButton?.click())
    const scheduleNameInput = container.querySelector<HTMLInputElement>('[aria-labelledby="schedule-name-label"]')
    expect(scheduleNameInput).toBeTruthy()
    await act(async () => {
      if (scheduleNameInput) setInputValue(scheduleNameInput, 'Dirty recurring schedule')
    })

    const runSetupButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Run setup')
    await act(async () => runSetupButton?.click())
    expect(container.textContent).not.toContain('Unsaved changes')
    await act(async () => schedulesButton?.click())
    expect(container.querySelector<HTMLInputElement>('[aria-labelledby="schedule-name-label"]')?.value).toBe('Dirty recurring schedule')
    expect(apiMock.createScenarioSchedule).not.toHaveBeenCalled()
    expect(apiMock.createTest).not.toHaveBeenCalled()
  })

  it('guards editing another schedule when the current schedule draft is dirty', async () => {
    apiMock.listScenarioSchedules.mockResolvedValue({
      schedules: [
        scheduleWithDistinctWindowTimezones(),
        { ...scheduleWithDistinctWindowTimezones(), id: 'schedule-2', name: 'Second Schedule', revision: 2 },
      ],
      count: 2,
    })
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <NewTestPage
            activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
            activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
            releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
            onSelectTest={vi.fn()}
            onCreateRelease={vi.fn().mockResolvedValue(null)}
          />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const schedulesButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Schedules')
    await act(async () => schedulesButton?.click())
    await flushPromises()
    const editButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).filter(button => button.textContent === 'Edit')
    expect(editButtons).toHaveLength(2)
    await act(async () => editButtons[0]?.click())
    const scheduleNameInput = container.querySelector<HTMLInputElement>('[aria-labelledby="schedule-name-label"]')
    expect(scheduleNameInput?.value).toBe('Regional Windows')
    await act(async () => {
      if (scheduleNameInput) setInputValue(scheduleNameInput, 'Dirty first schedule')
      editButtons[1]?.click()
    })

    expect(container.textContent).toContain('Unsaved changes')
    expect(scheduleNameInput?.value).toBe('Dirty first schedule')

    const discardButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Discard changes'))
    await act(async () => discardButton?.click())
    expect(container.querySelector<HTMLInputElement>('[aria-labelledby="schedule-name-label"]')?.value).toBe('Second Schedule')
  })

  it('sorts, filters, and expands launch scenarios from the scenario table', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            { order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10 },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
        {
          id: 'scenario-2',
          name: 'Java Batch Review',
          duration: '45m',
          scenario_mode: 'goal_oriented',
          scripts: [
            { order: 1, name: 'Batch', script_id: 'script-2', script_name: 'Batch Script', protocol: 'java_http', vusers: 40 },
          ],
          data_pools: [{ pool_id: 'pool-1', alias: 'orders', pool_name: 'Order Rows', selection_strategy: 'sequential' }],
          script_count: 1,
          created_at: '2026-05-13T20:00:00Z',
          updated_at: '2026-05-13T20:00:00Z',
          associated_releases: [{ id: 'release-1', name: 'PI29', application_id: 'app-1' }],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    expect(container.textContent).toContain('2 available scenarios')
    expect(container.querySelector('.new-test-scenario-table')?.textContent).toContain('Most recent run')
    expect(container.querySelector('.new-test-scenario-table')?.textContent).toContain('Releases')
    // The scenario the page picked leaves the list open: no groups in its card yet.
    expect(container.querySelector('[aria-label="Selected scenario"] .new-test-scenario-groups-panel')).toBeNull()
    const releaseFilter = container.querySelector('.new-test-scenario-filter select') as HTMLSelectElement | null
    const searchLabel = container.querySelector('.new-test-scenario-search')
    expect(releaseFilter).toBeTruthy()
    expect(searchLabel).toBeTruthy()
    if (!releaseFilter || !searchLabel) return
    const releaseFilterLabel = releaseFilter.closest('label')
    expect(releaseFilterLabel).toBeTruthy()
    if (!releaseFilterLabel) return
    expect(releaseFilterLabel.compareDocumentPosition(searchLabel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(releaseFilter?.options[releaseFilter.selectedIndex]?.textContent).toBe('All releases')
    await act(async () => {
      setSelectValue(releaseFilter, 'PI29')
    })
    expect(container.textContent).toContain('1 matching scenario')
    expect(scenarioRowTexts(container)).toHaveLength(1)
    expect(scenarioRowTexts(container)[0]).toContain('Java Batch Review')
    await act(async () => {
      setSelectValue(releaseFilter, '')
    })
    expect(scenarioRowTexts(container)[0]).toContain('Checkout Smoke')

    const vusersHeader = Array.from(container.querySelectorAll<HTMLButtonElement>('.new-test-scenario-table th.sortable > button')).find(button => button.textContent?.includes('VUsers'))
    expect(vusersHeader).toBeTruthy()
    expect(vusersHeader?.closest('th')?.getAttribute('aria-sort')).toBe('none')
    expect(vusersHeader?.tabIndex).toBe(0)
    await act(async () => {
      vusersHeader?.click()
    })
    expect(scenarioRowTexts(container)[0]).toContain('Java Batch Review')
    expect(vusersHeader?.closest('th')?.getAttribute('aria-sort')).toBe('descending')

    const searchInput = Array.from(container.querySelectorAll('input[type="search"]')).find(input => input.getAttribute('placeholder')?.includes('Find by scenario')) as HTMLInputElement | undefined
    expect(searchInput).toBeTruthy()
    if (!searchInput) return

    await act(async () => {
      setInputValue(searchInput, 'java_http')
    })

    expect(container.textContent).toContain('1 matching scenario')
    expect(container.textContent).toContain('Java Batch Review')
    expect(container.querySelectorAll('.new-test-scenario-table-row')).toHaveLength(1)

    const javaRow = Array.from(container.querySelectorAll('.new-test-scenario-table-row')).find(row => row.textContent?.includes('Java Batch Review'))
    expect(javaRow).toBeTruthy()
    if (!javaRow) return

    await act(async () => {
      javaRow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // Choosing a scenario folds the list away; its card shows its groups.
    const card = container.querySelector('[aria-label="Selected scenario"]')
    expect(card?.textContent).toContain('Goal')
    expect(card?.textContent).toContain('40')
    expect(card?.textContent).toContain('Batch Script')
    expect(card?.querySelector('.new-test-script-table')?.textContent).toContain('Iterations')
    expect(card?.querySelector('.new-test-script-table')?.textContent).toContain('Log level')
    expect(container.querySelector('.new-test-scenario-table')).toBeNull()
    expect(document.activeElement).toBe(card?.querySelector('h3'))

    await act(async () => Array.from(card!.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Change scenario')?.click())
    const reopenedSearch = Array.from(container.querySelectorAll('input[type="search"]')).find(input => input.getAttribute('placeholder')?.includes('Find by scenario')) as HTMLInputElement
    expect(document.activeElement).toBe(reopenedSearch)
    await act(async () => {
      setInputValue(reopenedSearch, 'does-not-exist')
    })

    expect(container.textContent).toContain('0 matching scenarios')
    expect(container.textContent).toContain('No scenarios match this search.')
  })

  it('places scenario first, merges launch summary, and saves card edits as run-only overrides', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          runtime_settings: {
            log_level: 'standard',
            auto_transactions: 'per_iteration',
            error_handling: { snapshot_on_error: true },
          },
          script_shakeout: true,
          resource_baseline: true,
          scripts: [
            { order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10 },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [
            { id: 'release-0', name: 'PI28', application_id: 'app-1' },
          ],
        },
      ],
    })
    const selectTest = vi.fn()

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={selectTest}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    const headers = Array.from(container.querySelectorAll('.new-test-step-header h2'))
    const scenarioHeader = headers.find(element => element.textContent === 'Scenario')
    const setupHeader = headers.find(element => element.textContent === 'Run setup')
    const defaultsHeader = headers.find(element => element.textContent === 'Global run settings')
    const groupsHeader = headers.find(element => element.textContent === 'Script groups')
    expect(scenarioHeader).toBeTruthy()
    expect(setupHeader).toBeTruthy()
    expect(defaultsHeader).toBeTruthy()
    expect(groupsHeader).toBeFalsy()
    if (!scenarioHeader || !setupHeader || !defaultsHeader) return
    expect(scenarioHeader.compareDocumentPosition(setupHeader) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(setupHeader.compareDocumentPosition(defaultsHeader) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    const setupSettingsRow = setupHeader.closest('.new-test-run-config-row')
    expect(setupSettingsRow).toBeTruthy()
    expect(defaultsHeader.closest('.new-test-run-config-row')).toBe(setupSettingsRow)
    const scenarioSection = scenarioHeader.closest('.new-test-step')
    expect(scenarioSection?.querySelector('.new-test-scenario-browser')).toBeTruthy()
    expect(scenarioSection?.querySelector('.new-test-scenario-table')).toBeTruthy()
    expect(scenarioSection?.querySelector('.new-test-scenario-facts')).toBeNull()
    expect(scenarioSection?.querySelector('.new-test-detail-grid.compact')).toBeNull()
    expect(scenarioSection?.textContent).toContain('Most recent run')
    expect(scenarioSection?.textContent).toContain('Releases')
    expect(scenarioSection?.textContent).toContain('VUsers')
    expect(scenarioSection?.textContent).toContain('Duration')
    expect(scenarioSection?.textContent).toContain('PI28')
    // The scenario the page picked leaves the list open: no groups in its card yet.
    expect(scenarioSection?.querySelector('[aria-label="Selected scenario"] .new-test-scenario-groups-panel')).toBeNull()
    const selectedScenarioRow = scenarioSection?.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    expect(selectedScenarioRow).toBeTruthy()
    await act(async () => {
      selectedScenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    // Keeping the scenario folds the list; its card shows its groups.
    expect(scenarioSection?.querySelector('[aria-label="Selected scenario"] .new-test-scenario-groups-panel')?.textContent).toContain('Script groups')
    expect(scenarioSection?.querySelector('.new-test-scenario-table')).toBeNull()
    const setupSection = setupHeader.closest('.new-test-step')
    expect(setupSection?.textContent).not.toContain('Application')
    expect(setupSection?.textContent).not.toContain('Previously Tested')
    const runOnlyNotice = container.querySelector('.new-test-run-only-callout')
    expect(runOnlyNotice?.textContent).toContain('Note: Changes on this page only override the default settings for the current run.')
    expect(runOnlyNotice?.textContent).toContain('To change scenario defaults, edit the scenario in the scenario builder.')
    expect(runOnlyNotice).toBeTruthy()
    if (!runOnlyNotice) return
    expect(scenarioHeader.compareDocumentPosition(runOnlyNotice) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(runOnlyNotice.compareDocumentPosition(setupHeader) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    const sidebar = container.querySelector('.new-test-sidebar-column')
    const readinessCard = sidebar?.querySelector('.new-test-summary')
    const profileCard = sidebar?.querySelector('.new-test-profile-card')
    const launchCard = sidebar?.querySelector('.new-test-launch-card')
    expect(readinessCard).toBeTruthy()
    expect(profileCard).toBeTruthy()
    expect(launchCard).toBeTruthy()
    if (!readinessCard || !profileCard || !launchCard) return
    expect(sidebar?.firstElementChild).toBe(profileCard)
    expect(readinessCard.textContent).toContain('Run summary')
    expect(readinessCard.querySelector('.readiness-list')).toBeNull()
    expect(readinessCard.querySelector('.new-test-summary-grid')).toBeNull()
    expect(readinessCard.textContent).not.toContain('Hold for manual start')
    expect(readinessCard.textContent).not.toContain('Schedule run')
    const summaryList = readinessCard.querySelector('.new-test-summary-list')
    expect(summaryList).toBeTruthy()
    expect(summaryList?.textContent).toContain('Run name')
    expect(summaryList?.textContent).toContain('Checkout Smoke')
    expect(summaryList?.textContent).toContain('Release')
    // The workspace's release, without a selection.
    expect(summaryList?.textContent).toContain('ReleasePI29')
    expect(summaryList?.textContent).toContain('Total VUsers')
    expect(summaryList?.textContent).toContain('Script groups')
    expect(summaryList?.textContent).toContain('Capacity')
    expect(readinessCard.textContent).not.toContain('Application')
    expect(profileCard.textContent).toContain('Modeled load profile')
    expect(profileCard.textContent).toContain('Planned VUsers for this run.')
    expect(profileCard.textContent).toContain('10peak')
    expect(profileCard.textContent).toContain('20m total')
    expect(profileCard.querySelector('[data-testid="mock-responsive-container"]')).toBeTruthy()
    expect(profileCard.querySelector('[data-testid="mock-x-axis"]')?.getAttribute('data-label')).toBe('Elapsed time')
    expect(profileCard.querySelector('[data-testid="mock-x-axis"]')?.getAttribute('data-type')).toBe('number')
    // Elapsed time across the whole plan (20 m), on round ticks.
    expect(profileCard.querySelector('[data-testid="mock-x-axis"]')?.getAttribute('data-domain')).toBe('0,1200')
    expect(profileCard.querySelector('[data-testid="mock-y-axis"]')?.getAttribute('data-label')).toBe('VUsers')
    expect(launchCard.textContent).toContain('Run timing')
    expect(launchCard.textContent).toContain('Hold for manual start')
    expect(launchCard.textContent).toContain('Schedule run')
    expect(profileCard.compareDocumentPosition(launchCard) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(launchCard.compareDocumentPosition(readinessCard) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(container.textContent).toContain('Apply runtime defaults to all script groups')
    const scriptGroupsTable = container.querySelector('.new-test-script-table')
    expect(scriptGroupsTable).toBeTruthy()
    const scriptGroupsTableText = scriptGroupsTable?.textContent || ''
    expect(scriptGroupsTableText).toContain('Iterations')
    expect(scriptGroupsTableText).toContain('Pacing')
    expect(scriptGroupsTableText).toContain('Think time')
    expect(scriptGroupsTableText).toContain('Log level')
    expect(scriptGroupsTableText).toContain('Auto transactions')
    expect(scriptGroupsTableText).toContain('Duration driven')
    expect(scriptGroupsTableText).toContain('Script timing')
    expect(scriptGroupsTableText).toContain('Script think time')
    // The scenario row sets log level standard.
    expect(scriptGroupsTableText).toContain('Standard')
    expect(scriptGroupsTableText).toContain('Per iteration')
    // The group section pins snapshot; continue-on-error is resolved by the enabled policy.
    expect(scriptGroupsTableText).toContain('Continue / Snapshot')
    expect(scriptGroupsTableText).toContain('Auto')

    const runtimeDefaultsToggle = container.querySelector('.new-test-runtime-defaults summary') as HTMLElement | null
    expect(runtimeDefaultsToggle).toBeTruthy()
    await act(async () => {
      runtimeDefaultsToggle?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const logLevelCard = Array.from(container.querySelectorAll('button.new-test-default-card')).find(button => button.textContent?.includes('Log level'))
    expect(logLevelCard).toBeTruthy()

    await act(async () => {
      logLevelCard?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Edit Log level')
    expect(container.textContent).toContain('Changes apply only to the run created from this page')
    expect(container.textContent).toContain('Scenario default')
    expect(container.textContent).toContain('standard')

    const logLevelSelect = container.querySelector('.run-default-modal select') as HTMLSelectElement | null
    expect(logLevelSelect).toBeTruthy()
    if (!logLevelSelect) return
    // An unset run default clears through to each group's script.
    expect(logLevelSelect.options[0].textContent).toBe('Inherit (script value)')

    await act(async () => {
      setSelectValue(logLevelSelect, 'extended')
    })

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run')
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Saved log level for this run only. Scenario defaults were not changed.')
    const overriddenLogLevelCard = Array.from(container.querySelectorAll('button.new-test-default-card')).find(button => button.textContent?.includes('Log level'))
    expect(overriddenLogLevelCard?.textContent).toContain('extended')
    expect(overriddenLogLevelCard?.textContent).toContain('Run override')

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Checkout Smoke',
      duration: '10m',
      scenario_id: 'scenario-1',
      reserve_launch_window: true,
      scheduled_start_at: '2026-05-12T20:00:00.000Z',
      runtime_settings: {
        log_level: 'extended',
        auto_transactions: 'per_iteration',
        error_handling: {
          snapshot_on_error: true,
        },
      },
    }))
    expect(apiMock.startTest).not.toHaveBeenCalled()
    expect(selectTest).toHaveBeenCalledWith('test-1')
  })

  it('renders a production traffic TPS curve in the modeled load profile', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-profile', name: 'Production Replay', duration: '3m', scenario_mode: 'goal_oriented', script_shakeout: false, resource_baseline: false,
        traffic_profile: {
          version: 1,
          source: { kind: 'file', file: { filename: 'traffic.csv', timestamp_column: 'time', value_columns: ['transactions'] } },
          value_semantics: 'transactions_per_bucket', runtime_target: 'tps', interpolation: 'step', source_duration: '3m', target_duration: '3m', refreshed_at: '2026-08-31T00:00:00Z',
          mappings: [{ series_key: 'requests', series_name: 'Requests', group_name: 'Checkout', peak_target: 12, points: [{ offset_ms: 0, target: 3 }, { offset_ms: 60_000, target: 12 }, { offset_ms: 120_000, target: 5 }] }],
        },
        scripts: [{ order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 9 }],
        script_count: 1, created_at: '2026-08-31T00:00:00Z', updated_at: '2026-08-31T00:00:00Z', associated_releases: [],
      }],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    // The profile drives the load, so the scenario reads as one with its
    // peak, not as a Goal scenario with the seed VUsers.
    const card = container.querySelector('[aria-label="Selected scenario"]')
    expect(card?.querySelector('.new-test-scenario-card-mode')?.textContent).toBe('Traffic Profile')
    expect(card?.querySelector('.new-test-selected-meta')?.textContent).toContain('1 group · peak 12 TPS')
    expect(card?.textContent).not.toContain('9 VUsers')

    const profileCard = container.querySelector('.new-test-profile-card')
    expect(profileCard?.textContent).toContain('Production-derived adaptive TPS targets')
    expect(profileCard?.textContent).toContain('3minimum TPS')
    expect(profileCard?.textContent).toContain('6.67average TPS')
    expect(profileCard?.textContent).toContain('12peak TPS')
    expect(profileCard?.querySelector('[data-key="totalTps"]')?.getAttribute('data-name')).toBe('Production target TPS')
    expect(Array.from(profileCard?.querySelectorAll('[data-testid="mock-y-axis"]') || []).map(axis => axis.getAttribute('data-label'))).toEqual(['TPS'])
    expect(profileCard?.querySelector('[data-testid="mock-y-axis"]')?.getAttribute('data-orientation')).toBe('left')
    expect(profileCard?.textContent).not.toContain('peak VUsers')
  })

  it('renders the configured TPS target for a goal-oriented scenario without a traffic profile', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-goal', name: 'Adaptive Goal', duration: '3m', scenario_mode: 'goal_oriented', script_shakeout: false, resource_baseline: false,
        goal_config: { target_average_tps: 75, min_vusers: 1, max_vusers: 100 },
        scripts: [{ order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 9 }],
        script_count: 1, created_at: '2026-08-31T00:00:00Z', updated_at: '2026-08-31T00:00:00Z', associated_releases: [],
      }],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const profileCard = container.querySelector('.new-test-profile-card')
    expect(profileCard?.textContent).toContain('75minimum TPS')
    expect(profileCard?.textContent).toContain('75average TPS')
    expect(profileCard?.textContent).toContain('75peak TPS')
    expect(profileCard?.querySelector('[data-key="totalTps"]')?.getAttribute('data-name')).toBe('Target TPS')
    expect(Array.from(profileCard?.querySelectorAll('[data-testid="mock-y-axis"]') || []).map(axis => axis.getAttribute('data-label'))).toEqual(['TPS'])
    expect(profileCard?.textContent).not.toContain('peak VUsers')
  })

  it('offers calibration for a goal run in Run timing and sends the choice only when it differs from the scenario', async () => {
    const goalScenario = (goalConfig: Record<string, unknown>) => ({
      scenarios: [{
        id: 'scenario-goal', name: 'Adaptive Goal', duration: '3m', scenario_mode: 'goal_oriented', script_shakeout: false, resource_baseline: false,
        goal_config: goalConfig,
        scripts: [{ order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 9 }],
        script_count: 1, created_at: '2026-08-31T00:00:00Z', updated_at: '2026-08-31T00:00:00Z', associated_releases: [],
      }],
    })
    apiMock.listScenarios.mockResolvedValue(goalScenario({ target_average_tps: 75, min_vusers: 1, max_vusers: 100 }))
    // The controller reports the time calibration is given only for a run that calibrates.
    apiMock.preflightTest.mockImplementation(async (payload: { goal_calibration?: boolean }) => ({
      decision: 'start_now', start_now_allowed: true, schedule_allowed: false, queue_allowed: false,
      candidate_window: { start_at: '2026-05-12T20:00:00Z', end_at: '2026-05-12T20:04:10Z', duration_seconds: 250 },
      blocking_conflicts: [], warnings: [],
      ...(payload.goal_calibration ? { calibration_seconds: 70 } : {}),
    }))

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await flushDebouncedPreflight()

    const timing = container.querySelector('section[aria-label="Run timing"]') as HTMLElement
    const toggle = () => timing.querySelector<HTMLInputElement>('#new-test-calibration-toggle')!
    const hint = () => timing.querySelector('#new-test-calibration-hint')?.textContent || ''
    const lastPreflight = () => lastCallArg(apiMock.preflightTest) as Record<string, unknown>
    expect(toggle().checked).toBe(false)
    expect(toggle().closest('label')?.textContent).toContain('Calibrate scripts before load starts')
    expect(hint()).toContain('Off.')
    expect(lastPreflight()).not.toHaveProperty('goal_calibration')

    await act(async () => { toggle().click() })
    await flushDebouncedPreflight()
    expect(toggle().checked).toBe(true)
    expect(lastPreflight()).toMatchObject({ goal_calibration: true })
    expect(hint()).toContain('Adds up to 1m 10s before load starts')
    expect(hint()).toContain("part of the run's window")
    expect(hint()).toContain('This run only')
    expect(timing.textContent).toContain('3m + up to 1m 10s calibration')

    // Back at the scenario's own setting, nothing is sent for it.
    await act(async () => { toggle().click() })
    await flushDebouncedPreflight()
    expect(toggle().checked).toBe(false)
    expect(lastPreflight()).not.toHaveProperty('goal_calibration')
    expect(hint()).not.toContain('This run only')
    expect(timing.textContent).not.toContain('calibration')

    // The launch carries the choice too.
    await act(async () => { toggle().click() })
    await flushDebouncedPreflight()
    const start = Array.from(timing.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Start now') as HTMLButtonElement
    expect(start.disabled).toBe(false)
    await act(async () => { start.click() })
    await flushPromises()
    expect(lastCallArg(apiMock.createTest)).toMatchObject({ goal_calibration: true })
  })

  it('starts the calibration choice at a scenario that calibrates, and turns it off for one run', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-goal', name: 'Adaptive Goal', duration: '3m', scenario_mode: 'goal_oriented', script_shakeout: false, resource_baseline: false,
        goal_config: { target_average_tps: 75, min_vusers: 1, max_vusers: 100, calibration: { pre_run_mode: 'auto' } },
        scripts: [{ order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 9 }],
        script_count: 1, created_at: '2026-08-31T00:00:00Z', updated_at: '2026-08-31T00:00:00Z', associated_releases: [],
      }],
    })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await flushDebouncedPreflight()
    const toggle = container.querySelector<HTMLInputElement>('#new-test-calibration-toggle')!
    expect(toggle.checked).toBe(true)
    expect(lastCallArg(apiMock.preflightTest)).not.toHaveProperty('goal_calibration')
    await act(async () => { toggle.click() })
    await flushDebouncedPreflight()
    expect(lastCallArg(apiMock.preflightTest)).toMatchObject({ goal_calibration: false })
  })

  it('does not offer calibration for a VUser-driven scenario', async () => {
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('section[aria-label="Run timing"]')).not.toBeNull()
    expect(container.querySelector('#new-test-calibration-toggle')).toBeNull()
  })

  it('sends run-level trace context for approved origins', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1', name: 'Checkout Smoke', duration: '10m', scenario_mode: 'vuser_driven',
        scripts: [{ order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10, ramp_up: '1m', ramp_down: '30s' }],
        script_count: 1, created_at: '2026-05-12T20:00:00Z', updated_at: '2026-05-12T20:00:00Z', associated_releases: [],
      }],
    })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const traceToggle = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Propagate W3C trace context'))?.querySelector('input') as HTMLInputElement | null
    expect(traceToggle).toBeTruthy()
    if (!traceToggle) return
    await act(async () => {
      traceToggle.click()
    })
    const summaryBeforeOrigins = container.querySelector('.new-test-summary-list')?.textContent || ''
    expect(summaryBeforeOrigins).toContain('Origins need review')
    const originsInput = container.querySelector('.run-trace-context textarea') as HTMLTextAreaElement | null
    expect(originsInput).toBeTruthy()
    if (!originsInput) return
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
      setter?.call(originsInput, 'https://shop.example.test\n')
      originsInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(container.querySelector('.new-test-summary-list')?.textContent).toContain('traceparent to 1 approved origin')

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      scenario_id: 'scenario-1',
      trace_context: { enabled: true, transaction_marker: false, origins: ['https://shop.example.test'] },
    }))
  })

  it('shows a device group by its list and sends the run a count of 0', async () => {
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-phones', name: 'Phones script', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: { devices: [{ name: 'Pixel 8' }, { name: 'Pixel 7' }, { udid: '[REDACTED:a1b2c3]' }] } } } }] })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1', name: 'Phones Smoke', duration: '10m', scenario_mode: 'vuser_driven', script_count: 1, associated_releases: [],
        scripts: [{ order: 1, name: 'Phones', script_id: 'script-phones', script_name: 'Phones script', protocol: 'appium', role: 'observer', vusers: 0 }],
        created_at: '2026-05-12T20:00:00Z', updated_at: '2026-05-12T20:00:00Z',
      }],
    })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await act(async () => {
      container.querySelector('.new-test-scenario-table-row')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(item => item.textContent?.includes('Phones'))
    expect(row?.textContent).toContain('3 devices, 3 VUsers')
    await act(async () => {
      row?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement
    const count = findControlByLabel<HTMLInputElement>(modal, 'VUsers', 'input')
    expect(count?.value).toBe('3 devices, 3 VUsers')
    expect(count?.readOnly).toBe(true)
    await act(async () => {
      setInputValue(findControlByLabel<HTMLInputElement>(modal, 'Iterations', 'input')!, '4')
    })
    await act(async () => {
      Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run')?.click()
    })
    await flushDebouncedPreflight()
    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')?.click()
    })
    await flushPromises()
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      groups: [expect.objectContaining({ name: 'Phones', role: 'observer', vusers: 0, runtime_settings: { iterations: 4 } })],
    }))
  })

  it.each([true, false])('says that one device runs no load stages and sends them for the run to say so too (stages: %s)', async staged => {
    const stages = [{ type: 'ramp_up', duration: '30s', target_vusers: 1 }, { type: 'hold', duration: '5m', target_vusers: 1 }]
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-ipad', name: 'iPad script', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: {} } } }] })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1', name: 'iPad Smoke', duration: '10m', scenario_mode: 'vuser_driven', script_count: 1, associated_releases: [],
        scripts: [{ order: 1, name: 'iPads', script_id: 'script-ipad', script_name: 'iPad script', protocol: 'appium', role: 'load', vusers: 1, initialization: 'at_once', ...(staged ? { stages } : {}) }],
        created_at: '2026-05-12T20:00:00Z', updated_at: '2026-05-12T20:00:00Z',
      }],
    })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await act(async () => {
      container.querySelector('.new-test-scenario-table-row')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      Array.from(container.querySelectorAll('.new-test-script-row')).find(item => item.textContent?.includes('iPads'))?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement
    const vusers = modal.querySelector<HTMLInputElement>('input[type="number"][min="1"]')!
    const atOnce = () => modal.querySelector<HTMLOptionElement>('option[value="at_once"]')!
    expect(modal.textContent?.includes('This group runs one device, so load stages do not apply to it')).toBe(staged)
    expect(vusers.disabled).toBe(staged)
    expect(atOnce().disabled).toBe(true)
    const initialization = atOnce().closest('select')!
    expect(initialization.value).toBe('at_runtime')
    const ramps = Array.from(modal.querySelectorAll<HTMLInputElement>('.duration-field-number')).slice(0, 2)
    expect(ramps.map(input => input.disabled)).toEqual([staged, staged])
    if (staged) {
      // The note takes the full row of the dialog's two-column grid.
      // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
      const { readFileSync } = await import('node:fs')
      const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
      const style = document.createElement('style')
      style.textContent = (readFileSync(`${cwd}/src/components/Pages.css`, 'utf8') as string).match(/^[^\n{}]*\.new-test-inline-note \{[^}]*\}/gm)!.join('\n')
      document.head.appendChild(style)
      expect(getComputedStyle(document.getElementById('new-test-group-stages-note')!).getPropertyValue('grid-column')).toBe('1 / -1')
      style.remove()
    }
    for (const input of [vusers, ...ramps]) {
      const note = document.getElementById(input.getAttribute('aria-describedby') || '')?.textContent
      if (staged) expect(note).toContain('until they are removed, the ramps are off. VUsers is locked here too.')
      else expect(note).toBeUndefined()
    }
    if (!staged) {
      await act(async () => setInputValue(vusers, '3'))
      expect(atOnce().disabled).toBe(false)
      // The dialog shows the scenario's own choice, which three devices run with.
      expect(initialization.value).toBe('at_once')
    }
    await act(async () => {
      setInputValue(findControlByLabel<HTMLInputElement>(modal, 'Iterations', 'input')!, '4')
    })
    await act(async () => {
      Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run')?.click()
    })
    await flushDebouncedPreflight()
    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')?.click()
    })
    await flushPromises()
    const group = apiMock.createTest.mock.calls[0][0].groups[0]
    expect(group).toMatchObject({ vusers: staged ? 1 : 3, initialization: staged ? 'at_runtime' : 'at_once', runtime_settings: { iterations: 4 } })
    expect(group.stages).toEqual(staged ? stages : undefined)
  })

  it('neither marks nor stores an initialization chosen for more devices once the group is back at one', async () => {
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-ipad', name: 'iPad script', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: {} } } }] })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1', name: 'iPad Smoke', duration: '10m', scenario_mode: 'vuser_driven', script_count: 1, associated_releases: [],
        scripts: [{ order: 1, name: 'iPads', script_id: 'script-ipad', script_name: 'iPad script', protocol: 'appium', role: 'load', vusers: 1, initialization: 'at_runtime' }],
        created_at: '2026-05-12T20:00:00Z', updated_at: '2026-05-12T20:00:00Z',
      }],
    })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await act(async () => {
      container.querySelector('.new-test-scenario-table-row')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const open = async () => {
      await act(async () => {
        Array.from(container.querySelectorAll('.new-test-script-row')).find(item => item.textContent?.includes('iPads'))?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      return document.querySelector('.run-group-modal') as HTMLElement
    }
    const apply = (modal: HTMLElement) => act(async () => {
      Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run')?.click()
    })
    const vusers = (modal: HTMLElement) => modal.querySelector<HTMLInputElement>('input[type="number"][min="1"]')!
    const init = (modal: HTMLElement) => modal.querySelector<HTMLOptionElement>('option[value="at_once"]')!.closest('select')!
    const badge = (modal: HTMLElement) => init(modal).closest('label')!.textContent?.includes('Changed')
    const chooseAtOnce = async (modal: HTMLElement) => {
      await act(async () => setInputValue(vusers(modal), '3'))
      await act(async () => {
        init(modal).value = 'at_once'
        init(modal).dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(badge(modal)).toBe(true)
    }

    // Typed back to one before Apply.
    let modal = await open()
    await chooseAtOnce(modal)
    await act(async () => setInputValue(vusers(modal), '1'))
    expect([init(modal).value, badge(modal)]).toEqual(['at_runtime', false])
    await act(async () => setInputValue(findControlByLabel<HTMLInputElement>(modal, 'Iterations', 'input')!, '4'))
    await apply(modal)
    modal = await open()
    await act(async () => setInputValue(vusers(modal), '3'))
    expect([init(modal).value, badge(modal)]).toEqual(['at_runtime', false])

    // Applied for three, then applied again for one.
    await chooseAtOnce(modal)
    await apply(modal)
    modal = await open()
    await act(async () => setInputValue(vusers(modal), '1'))
    await apply(modal)
    modal = await open()
    await act(async () => setInputValue(vusers(modal), '3'))
    expect(init(modal).value).toBe('at_runtime')
  })

  it.each([
    ['loaded', '3 VUsers', '3 devices, 3 VUsers'],
    ['not loaded', 'one VUser per listed device', 'One VUser per listed device'],
  ])('never says a device group runs 0 VUsers, its script %s', async (state, total, row) => {
    const phones = { id: 'script-phones', name: 'Phones script', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: { devices: [{ name: 'A' }, { name: 'B' }, { name: 'C' }] } } } }
    apiMock.listScripts.mockResolvedValue({ scripts: state === 'loaded' ? [phones] : [] })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1', name: 'Phones Smoke', duration: '10m', scenario_mode: 'vuser_driven', script_count: 1, associated_releases: [],
        scripts: [{ order: 1, name: 'Phones', script_id: 'script-phones', script_name: 'Phones script', protocol: 'appium', role: 'observer', vusers: 0 }],
        created_at: '2026-05-12T20:00:00Z', updated_at: '2026-05-12T20:00:00Z',
      }],
    })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await act(async () => {
      container.querySelector('.new-test-scenario-table-row')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const group = Array.from(container.querySelectorAll('.new-test-script-row')).find(item => item.textContent?.includes('Phones'))
    expect(group?.textContent).toContain(row)
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Schedules')?.click())
    const picker = container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-scenario-label"]')
    expect(Array.from(picker?.options ?? []).find(option => option.value === 'scenario-1')?.textContent).toMatch(new RegExp(` · ${total}$`))
  })

  it.each([
    ['traffic profile', 'iPad Search: a traffic profile cannot drive a group with a device list'],
    ['capacity sweep', 'iPad Search: a capacity sweep cannot change the VUsers of a group with a device list'],
  ])('finds a %s set for the name an unnamed device group runs under', async (kind, problem) => {
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-phones', name: 'iPad Search', protocol: 'appium', created_at: '', script: { config: { base_url: '', appium: { devices: [{ name: 'A' }] } } } }] })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1', name: 'Mapped devices', duration: '5m', scenario_mode: 'vuser_driven', script_count: 1, associated_releases: [],
        ...(kind === 'capacity sweep' ? { goal_config: { workload_shape_config: { capacity_sweep: { group: 'iPad Search', levels: [2, 4], measure_duration: '1m' } } } } : {
          traffic_profile: { version: 1, runtime_target: 'vusers', interpolation: 'step', value_semantics: 'vusers', source_duration: '5m0s', target_duration: '5m0s', source: { kind: 'file', file: { filename: 'traffic.csv', timestamp_column: 'timestamp', value_columns: ['a'] } }, mappings: [{ series_key: 'a', series_name: 'a', group_name: 'iPad Search', points: [{ offset_ms: 0, target: 2 }], peak_target: 2 }] },
        }),
        scripts: [{ order: 1, script_id: 'script-phones', script_name: 'iPad Search', protocol: 'appium', role: 'observer', vusers: 0 }],
        created_at: '2026-05-12T20:00:00Z', updated_at: '2026-05-12T20:00:00Z',
      }],
    })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await act(async () => {
      container.querySelector('.new-test-scenario-table-row')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(container.textContent).toContain(problem)
  })

  it('saves per-script runtime settings as run-only group overrides', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          runtime_settings: {
            log_level: 'standard',
            auto_transactions: 'per_iteration',
          },
          scripts: [
            { order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10, ramp_up: '1m', ramp_down: '30s' },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    // The scenario the page picked leaves the list open: no groups in its card yet.
    expect(container.querySelector('[aria-label="Selected scenario"] .new-test-scenario-groups-panel')).toBeNull()
    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    expect(scenarioRow).toBeTruthy()
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    expect(scriptGroupRow).toBeTruthy()
    expect(container.querySelector('.new-test-script-table')?.textContent).not.toContain('Browser')
    expect(container.querySelector('.new-test-script-table')?.textContent).toContain('Edit settings')

    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    expect(modal.textContent).toContain('Changes apply only to the run created from this page')

    const vusersInput = findControlByLabel<HTMLInputElement>(modal, 'VUsers', 'input')
    const iterationsInput = findControlByLabel<HTMLInputElement>(modal, 'Iterations', 'input')
    const logLevelSelect = findControlByLabel<HTMLSelectElement>(modal, 'Log level', 'select')
    const pacingSelect = findControlByLabel<HTMLSelectElement>(modal, 'Pacing', 'select')
    expect(vusersInput).toBeTruthy()
    expect(iterationsInput).toBeTruthy()
    expect(logLevelSelect).toBeTruthy()
    expect(pacingSelect).toBeTruthy()
    if (!vusersInput || !iterationsInput || !logLevelSelect || !pacingSelect) return
    // The group sets no log level, so the select sits on inherit and names the run default.
    expect(logLevelSelect.value).toBe('')
    expect(logLevelSelect.options[logLevelSelect.selectedIndex]?.textContent).toBe('Inherit (Standard)')
    expect(pacingSelect.options[pacingSelect.selectedIndex]?.textContent).toBe('Script timing')
    const initiallyDisabledSaveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(initiallyDisabledSaveButton?.disabled).toBe(true)
    expect(modal.textContent).not.toContain('Use default')

    await act(async () => {
      setInputValue(vusersInput, '25')
      setInputValue(iterationsInput, '4')
      setSelectValue(logLevelSelect, 'extended')
      setSelectValue(pacingSelect, 'fixed_delay')
    })
    expect(initiallyDisabledSaveButton?.disabled).toBe(false)
    expect(modal.querySelectorAll('.new-test-changed-pill').length).toBeGreaterThanOrEqual(4)

    const pacingAmountInput = Array.from(modal.querySelectorAll('label')).find(label => label.textContent?.includes('Delay (ms)'))?.querySelector('input') as HTMLInputElement | null
    expect(pacingAmountInput).toBeTruthy()
    if (!pacingAmountInput) return

    await act(async () => {
      setInputValue(pacingAmountInput, '750')
    })
    expect(pacingAmountInput.closest('label')?.querySelector('[data-duration-hint]')).toBeNull()

    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run')
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Saved script settings for this run only. Scenario defaults were not changed.')
    expect(container.textContent).toContain('25 VUsers')
    const scriptGroupsTable = container.querySelector('.new-test-script-table')
    expect(scriptGroupsTable).toBeTruthy()
    const scriptGroupsTableText = scriptGroupsTable?.textContent || ''
    expect(scriptGroupsTableText).toContain('4')
    expect(scriptGroupsTableText).toContain('Fixed delay · 750 ms')
    expect(scriptGroupsTableText).toContain('Extended')
    expect(scriptGroupsTableText).toContain('Script value')
    expect(container.textContent).toContain('Run override')

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      scenario_id: 'scenario-1',
      reserve_launch_window: true,
      scheduled_start_at: '2026-05-12T20:00:00.000Z',
      groups: [expect.objectContaining({
        name: 'Checkout',
        script_id: 'script-1',
        vusers: 25,
        ramp_up: '1m',
        ramp_down: '30s',
        runtime_settings: {
          iterations: 4,
          log_level: 'extended',
          pacing: { type: 'fixed_delay', delay_ms: 750 },
        },
      })],
    }))
    expect(apiMock.startTest).not.toHaveBeenCalled()
  })

  it('keeps inherited error handling selectable as Script value and overrides only the edited half', async () => {
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const continueSelect = findControlByLabel<HTMLSelectElement>(modal, 'Continue on error', 'select')
    const snapshotSelect = findControlByLabel<HTMLSelectElement>(modal, 'Snapshot on error', 'select')
    expect(continueSelect).toBeTruthy()
    expect(snapshotSelect).toBeTruthy()
    if (!continueSelect || !snapshotSelect) return

    // The scenario leaves runtime_settings.error_handling unset, so both selects must offer and
    // display the inherit option rather than silently reading as an explicit Disabled. The two
    // halves name different levels: continue-on-error inherits the scenario policy that enables
    // it, while snapshot-on-error still falls back to the script's own config.
    for (const [select, expectedLabel] of [
      [continueSelect, 'Inherit (on unless a script disables it)'],
      [snapshotSelect, 'Inherit (script value)'],
    ] as const) {
      const inheritOption = Array.from(select.options).find(option => option.value === '')
      expect(inheritOption?.textContent).toBe(expectedLabel)
      expect(select.value).toBe('')
      expect(select.options[select.selectedIndex]?.textContent).toBe(expectedLabel)
    }

    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(true)

    await act(async () => {
      setSelectValue(snapshotSelect, 'true')
    })
    expect(saveButton?.disabled).toBe(false)
    expect(continueSelect.value).toBe('')

    await act(async () => {
      setSelectValue(snapshotSelect, '')
    })
    expect(saveButton?.disabled).toBe(true)

    await act(async () => {
      setSelectValue(snapshotSelect, 'true')
    })
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // Nothing pins an error_handling section, so the edited half is its own path: a flags-only
    // v1 section would be applied whole and replace the script's retry policy and other flag.
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      groups: [expect.objectContaining({
        script_id: 'script-1',
        runtime_settings: { error_handling: { snapshot_on_error: true }, override_fields: ['error_handling.snapshot_on_error'] },
      })],
    }))
  })

  it('carries the untouched error handling half into the group override payload', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          runtime_settings: { error_handling: { continue_on_error: true } },
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: { error_handling: { snapshot_on_error: false } },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const continueSelect = findControlByLabel<HTMLSelectElement>(modal, 'Continue on error', 'select')
    const snapshotSelect = findControlByLabel<HTMLSelectElement>(modal, 'Snapshot on error', 'select')
    expect(continueSelect).toBeTruthy()
    expect(snapshotSelect).toBeTruthy()
    if (!continueSelect || !snapshotSelect) return
    // The group carries its own error_handling section, and the API applies the winning
    // section wholesale (mergeRuntimeSettings + applyRuntimeOverrides), so the omitted snapshot
    // executes false. continue_on_error is resolved after that by the continue-on-error policy:
    // the group states none, so the scenario's explicit true is what runs.
    expect(continueSelect.value).toBe('true')
    expect(snapshotSelect.value).toBe('false')

    await act(async () => {
      setSelectValue(snapshotSelect, 'true')
    })
    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // The API replaces error_handling wholesale, and the group already carries its own
    // section, so the scenario's continue_on_error:true must NOT be folded back in on save:
    // the untouched continue half stays omitted, and the policy keeps resolving it to true.
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      groups: [expect.objectContaining({
        script_id: 'script-1',
        runtime_settings: { error_handling: { snapshot_on_error: true } },
      })],
    }))
  })

  it('seeds the untouched error handling half from the run defaults when the group has no section', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          runtime_settings: { error_handling: { continue_on_error: true } },
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const continueSelect = findControlByLabel<HTMLSelectElement>(modal, 'Continue on error', 'select')
    const snapshotSelect = findControlByLabel<HTMLSelectElement>(modal, 'Snapshot on error', 'select')
    expect(continueSelect).toBeTruthy()
    expect(snapshotSelect).toBeTruthy()
    if (!continueSelect || !snapshotSelect) return
    // No group section of its own, so the scenario's section is the one that executes.
    expect(continueSelect.value).toBe('true')
    expect(snapshotSelect.value).toBe('false')

    await act(async () => {
      setSelectValue(snapshotSelect, 'true')
    })
    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // Writing a group section pins BOTH halves, so the displayed continue_on_error:true has to
    // be carried into it — dropping it would silently flip the group to stop-on-first-error.
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      groups: [expect.objectContaining({
        script_id: 'script-1',
        runtime_settings: { error_handling: { continue_on_error: true, snapshot_on_error: true } },
      })],
    }))
  })

  it('clears a pinned group error handling section back to the script default', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: { error_handling: { continue_on_error: true, snapshot_on_error: true } },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const openGroupDialog = async () => {
      const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(element => element.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
      await act(async () => {
        row?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      return document.querySelector('.run-group-modal') as HTMLElement | null
    }

    const modal = await openGroupDialog()
    expect(modal).toBeTruthy()
    if (!modal) return
    const continueSelect = findControlByLabel<HTMLSelectElement>(modal, 'Continue on error', 'select')
    const snapshotSelect = findControlByLabel<HTMLSelectElement>(modal, 'Snapshot on error', 'select')
    expect(continueSelect).toBeTruthy()
    expect(snapshotSelect).toBeTruthy()
    if (!continueSelect || !snapshotSelect) return
    expect(continueSelect.value).toBe('true')
    expect(snapshotSelect.value).toBe('true')
    // Nothing above the group pins a section, so clearing the group's really does hand the run
    // back to the script's own config.error_handling — except for continue-on-error, which the
    // scenario policy enables whenever no layer explicitly disables it.
    expect(Array.from(continueSelect.options).find(option => option.value === '')?.textContent).toBe('Inherit (on unless a script disables it)')
    expect(Array.from(snapshotSelect.options).find(option => option.value === '')?.textContent).toBe('Inherit (script value)')

    await act(async () => {
      setSelectValue(continueSelect, '')
      setSelectValue(snapshotSelect, '')
    })
    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('Saved script settings for this run only.')

    // Re-opening has to show the clear the operator just saved, not the stale stored section.
    const reopened = await openGroupDialog()
    expect(reopened).toBeTruthy()
    if (!reopened) return
    expect(findControlByLabel<HTMLSelectElement>(reopened, 'Continue on error', 'select')?.value).toBe('')
    expect(findControlByLabel<HTMLSelectElement>(reopened, 'Snapshot on error', 'select')?.value).toBe('')
    const closeButton = Array.from(reopened.querySelectorAll('button')).find(button => button.textContent === 'Cancel')
    await act(async () => {
      closeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // The group override is overlaid back onto the group's stored runtime_settings to build the
    // payload, so an absent key would silently re-apply the section the operator just cleared.
    expect(apiMock.createTest).toHaveBeenCalled()
    const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<Record<string, unknown>> }
    expect(payload.groups).toHaveLength(1)
    expect(payload.groups?.[0]).toEqual(expect.objectContaining({ script_id: 'script-1' }))
    expect(payload.groups?.[0].runtime_settings).toBeUndefined()
  })

  it('reads an empty group error handling section as no snapshot with continue-on-error left to the policy', async () => {
    // dsl.ErrorHandlingConfig is all-omitempty behind a pointer, so a group that pinned
    // continue_on_error:false / snapshot_on_error:false comes back from the API as a NON-NIL
    // `{}` — the most common section shape there is. The backend still applies it whole
    // (mergeRuntimeSettings -> `script.Config.ErrorHandling = *overrides.ErrorHandling`), so
    // reading `{}` as "no section" claims the script's own values survive when they do not.
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: { error_handling: {} },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    // `{}` states no continue-on-error, so the enabled-by-default policy applies.
    expect(scriptGroupRow?.textContent).toContain('Continue / No snapshot')
    expect(scriptGroupRow?.textContent).not.toContain('Script value snapshot')

    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    expect(findControlByLabel<HTMLSelectElement>(modal, 'Continue on error', 'select')?.value).toBe('')
    expect(findControlByLabel<HTMLSelectElement>(modal, 'Snapshot on error', 'select')?.value).toBe('false')
  })

  it('clears a legacy flat browser section for this run instead of re-applying the stored one', async () => {
    // The browser block offers the same inherit affordance as pacing/think time/error handling
    // ("Standard" on each select, a blankable device profile), and clearing it deletes the
    // section from the run override. The override is overlaid back onto the group's STORED
    // runtime_settings, so without a null tombstone the delete is invisible and the run keeps
    // the emulation the operator just cleared.
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'browser',
              vusers: 10,
              runtime_settings: { browser: { device_profile: 'iPhone 14 Pro', headless: true }, log_level: 'debug' },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const openGroupDialog = async () => {
      const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(element => element.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
      await act(async () => {
        row?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      return document.querySelector('.run-group-modal') as HTMLElement | null
    }

    const modal = await openGroupDialog()
    expect(modal).toBeTruthy()
    if (!modal) return
    const deviceProfile = findControlByLabel<HTMLInputElement>(modal, 'Device profile', 'input')
    const headless = findControlByLabel<HTMLSelectElement>(modal, 'Headless', 'select')
    expect(deviceProfile?.value).toBe('iPhone 14 Pro')
    expect(headless?.value).toBe('true')
    expect(headless).toBeTruthy()
    expect(deviceProfile).toBeTruthy()
    if (!deviceProfile || !headless) return

    await act(async () => {
      setInputValue(deviceProfile, '')
    })
    await act(async () => {
      setSelectValue(headless, '')
    })
    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('Saved script settings for this run only.')

    // Re-opening must show the clear, not the stored section the read path used to fall back to.
    const reopened = await openGroupDialog()
    expect(reopened).toBeTruthy()
    if (!reopened) return
    expect(findControlByLabel<HTMLInputElement>(reopened, 'Device profile', 'input')?.value).toBe('')
    expect(findControlByLabel<HTMLSelectElement>(reopened, 'Headless', 'select')?.value).toBe('')
    const closeButton = Array.from(reopened.querySelectorAll('button')).find(button => button.textContent === 'Cancel')
    await act(async () => {
      closeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalled()
    const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<Record<string, unknown>> }
    expect(payload.groups).toHaveLength(1)
    // The unedited sibling section survives; only the cleared browser section is removed.
    expect(payload.groups?.[0].runtime_settings).toEqual({ log_level: 'debug' })
  })

  it('lists only the edited paths for a group with no stored row under a partial scenario', async () => {
    // A partial scenario row lists only its own leaves, so its sections are projections. Copying
    // one into a whole-section v1 group row would replace the script's run_logic and browser
    // config with those few leaves; the group row must be partial and list only what was edited.
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          runtime_settings: {
            run_logic: { iterations: 2 },
            browser_config: { headless: true },
            override_fields: ['run_logic.iterations', 'browser.headless'],
          },
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'browser',
              vusers: 10,
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(element => element.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      row?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const iterations = findControlByLabel<HTMLInputElement>(modal, 'Iterations', 'input')
    const deviceProfile = findControlByLabel<HTMLInputElement>(modal, 'Device profile', 'input')
    expect(iterations).toBeTruthy()
    expect(deviceProfile).toBeTruthy()
    if (!iterations || !deviceProfile) return
    await act(async () => {
      setInputValue(iterations, '7')
    })
    await act(async () => {
      setInputValue(deviceProfile, 'iphone')
    })
    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('Saved script settings for this run only.')

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalled()
    const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<{ runtime_settings?: Record<string, unknown> }> }
    const groupRow = payload.groups?.[0].runtime_settings as (Record<string, unknown> & { override_fields?: string[] }) | undefined
    expect(resolveRuntimeOverrideFields(groupRow).sort()).toEqual(['browser.device_profile', 'run_logic.iterations'])
    expect(groupRow?.run_logic).toEqual({ iterations: 7 })
  })

  describe('group runtime inherit and full editor', () => {
    const page = () => (
      <NewTestPage
        activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
        activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
        releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
        onSelectTest={vi.fn()}
        onCreateRelease={vi.fn().mockResolvedValue(null)}
      />
    )
    function scenarioWith(groupRuntime: Record<string, unknown> | undefined, scenarioRuntime?: Record<string, unknown>) {
      apiMock.listScenarios.mockResolvedValue({
        scenarios: [{
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          ...(scenarioRuntime ? { runtime_settings: scenarioRuntime } : {}),
          scripts: [{ order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 10, ...(groupRuntime ? { runtime_settings: groupRuntime } : {}) }],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        }],
      })
    }
    async function openGroupDialog() {
      await act(async () => { root.render(page()) })
      await flushPromises()
      await act(async () => { container.querySelector('.new-test-scenario-table-row')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(element => element.textContent?.includes('Checkout'))
      await act(async () => { row?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushPromises()
      return document.querySelector('.run-group-modal') as HTMLElement
    }
    async function createAndReadGroupRow() {
      await flushDebouncedPreflight()
      const hold = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
      await act(async () => { hold?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushPromises()
      expect(apiMock.createTest).toHaveBeenCalled()
      const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<{ runtime_settings?: Record<string, unknown> & { override_fields?: string[] } }> }
      return payload.groups?.[0]?.runtime_settings
    }
    function selectedText(select: HTMLSelectElement | null | undefined) {
      return select?.options[select.selectedIndex]?.textContent
    }

    it('names the script value an unset log level and auto transactions inherit', async () => {
      scenarioWith(undefined)
      apiMock.getScript.mockResolvedValue({ id: 'script-1', script: { config: { log: { level: 'extended' }, run_logic: { auto_transactions: 'per_action' } } } })
      const modal = await openGroupDialog()
      expect(apiMock.getScript).toHaveBeenCalledWith('script-1')
      const logLevel = findControlByLabel<HTMLSelectElement>(modal, 'Log level', 'select')
      const autoTransactions = findControlByLabel<HTMLSelectElement>(modal, 'Auto transactions', 'select')
      expect(logLevel?.value).toBe('')
      expect(selectedText(logLevel)).toBe('Inherit (Extended)')
      expect(autoTransactions?.value).toBe('')
      expect(selectedText(autoTransactions)).toBe('Inherit (Per action)')
      // The group table agrees with the dialog once the script is read, never 'Standard' / 'None'.
      const tableText = container.querySelector('.new-test-script-table')?.textContent || ''
      expect(tableText).toContain('Script value (Extended)')
      expect(tableText).toContain('Script value (Per action)')
      expect(tableText).not.toContain('Standard')
    })

    it('resets a v1 group log level to inherited without pinning the rest of its log section', async () => {
      scenarioWith({ log: { level: 'extended', on_error_only: true } }, { log_level: 'disabled' })
      const modal = await openGroupDialog()
      const logLevel = findControlByLabel<HTMLSelectElement>(modal, 'Log level', 'select')
      expect(logLevel?.value).toBe('extended')
      expect(logLevel?.querySelector('option[value=""]')?.textContent).toBe('Inherit (Disabled)')
      await act(async () => { if (logLevel) setSelectValue(logLevel, '') })
      const save = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run')
      await act(async () => { save?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      const groupRow = await createAndReadGroupRow()
      // The v1 section is upgraded without changing meaning: every other log leaf stays pinned
      // (as the whole section pinned them), and only the level is no longer listed, so the run
      // default applies to it.
      const fields = resolveRuntimeOverrideFields(groupRow)
      expect(fields).toContain('log.on_error_only')
      expect(fields).not.toContain('log.level')
      expect(fields).not.toContain('log')
      expect(groupRow?.log).toMatchObject({ on_error_only: true })
      expect(groupRow?.log).not.toHaveProperty('level')
    })

    it('edits every runtime setting of a group through the full editor and refreshes the quick controls', async () => {
      scenarioWith({ http: { request_timeout_ms: 5000 }, log: { level: 'extended' }, override_fields: ['http.request_timeout_ms', 'log.level'] })
      const modal = await openGroupDialog()
      const open = modal.querySelector('[data-testid="run-group-open-full-runtime"]') as HTMLButtonElement
      // Pending quick edits must be saved or cancelled first, so neither editor discards the other.
      const iterations = findControlByLabel<HTMLInputElement>(modal, 'Iterations', 'input')
      await act(async () => { if (iterations) setInputValue(iterations, '3') })
      expect(open.disabled).toBe(true)
      await act(async () => { if (iterations) setInputValue(iterations, '') })
      expect(open.disabled).toBe(false)
      await act(async () => { open.click() })
      await flushPromises()
      const editor = document.querySelector('[data-testid="run-group-runtime-editor"]') as HTMLElement
      expect(editor).toBeTruthy()
      const clear = editor.querySelector('button[aria-label="Reset to inherited (HTTP transport)"]') as HTMLButtonElement
      expect(clear).toBeTruthy()
      await act(async () => { clear.click() })
      const apply = Array.from(editor.querySelectorAll('button')).find(button => button.textContent === 'Apply for this run')
      await act(async () => { apply?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      expect(document.querySelector('[data-testid="run-group-runtime-editor"]')).toBeNull()
      expect(findControlByLabel<HTMLSelectElement>(modal, 'Log level', 'select')?.value).toBe('extended')
      expect((Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement).disabled).toBe(true)
      const close = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Close')
      await act(async () => { close?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      const groupRow = await createAndReadGroupRow()
      expect(resolveRuntimeOverrideFields(groupRow)).toEqual(['log.level'])
      expect(groupRow?.http).toBeUndefined()
    })

    async function openFullEditor() {
      const modal = await openGroupDialog()
      await act(async () => { (modal.querySelector('[data-testid="run-group-open-full-runtime"]') as HTMLButtonElement).click() })
      await flushPromises()
      return document.querySelector('[data-testid="run-group-runtime-editor"]') as HTMLElement
    }
    const sourceBadges = (editor: HTMLElement) => Array.from(editor.querySelectorAll('.runtime-source-badge')).map(badge => badge.textContent)

    it('names hidden timing the group inherits by the layer above it', async () => {
      scenarioWith(undefined, { think_time: { mean_ms: 800 }, override_fields: ['think_time.mean_ms'] })
      const modal = await openGroupDialog()
      const note = modal.querySelector('[data-testid="group-hidden-think-time"]')
      expect(note?.textContent).toContain('(scenario or run default)')
      expect(modal.textContent).not.toContain('scenario override')
    })

    it('badges values from the run-level row as Run default in the full editor', async () => {
      scenarioWith(undefined, { log_level: 'debug' })
      apiMock.getScript.mockResolvedValue({ id: 'script-1', script: { config: {} } })
      const editor = await openFullEditor()
      const logRow = Array.from(editor.querySelectorAll('.runtime-override-summary tr')).find(row => row.textContent?.startsWith('VUser log level'))
      expect(logRow?.querySelector('.runtime-source-badge')?.textContent).toBe('Run default')
      expect(editor.textContent).not.toContain('Scenario default')
      expect(editor.querySelector('[role="status"], [role="alert"]')?.textContent ?? '').not.toContain("script's runtime settings")
    })

    it('says while the script loads, and when its read fails, that inherited values cannot name the script value', async () => {
      scenarioWith(undefined)
      let reject: (error: Error) => void = () => {}
      apiMock.getScript.mockReturnValue(new Promise((_, fail) => { reject = fail }))
      const editor = await openFullEditor()
      expect(editor.querySelector('[role="status"]')?.textContent).toBe("Loading the script's runtime settings…")
      expect(sourceBadges(editor)).not.toContain('Engine default')
      await act(async () => { reject(new Error('unavailable')) })
      await flushPromises()
      const failed = document.querySelector('[data-testid="run-group-runtime-editor"]') as HTMLElement
      expect(failed.querySelector('[role="alert"]')?.textContent).toContain("script's own runtime settings could not be loaded")
      expect(sourceBadges(failed)).toContain('Script value')
      expect(sourceBadges(failed)).not.toContain('Engine default')
    })

    async function openFullEditorPacing() {
      const modal = await openGroupDialog()
      await act(async () => { (modal.querySelector('[data-testid="run-group-open-full-runtime"]') as HTMLButtonElement).click() })
      await flushPromises()
      const editor = document.querySelector('[data-testid="run-group-runtime-editor"]') as HTMLElement
      const tab = runtimePanelButton(editor, 'Iteration pacing')
      await act(async () => { tab.click() })
      return editor
    }

    it('hides the LLM quota override in the full editor when the group script runs no LLM actions', async () => {
      scenarioWith(undefined)
      apiMock.getScript.mockResolvedValue({ id: 'script-1', script: { config: {}, actions: [{ name: 'get', type: 'http' }] } })
      const editor = await openFullEditorPacing()
      expect(editor.querySelector('[data-testid="pacing-quota-editor"]')).toBeNull()
    })

    it('offers the LLM quota override in the full editor when the group script runs LLM actions', async () => {
      scenarioWith(undefined)
      apiMock.getScript.mockResolvedValue({ id: 'script-1', script: { config: {}, teardown: [{ name: 'chat', type: 'llm_request' }] } })
      const editor = await openFullEditorPacing()
      expect(editor.querySelector('[data-testid="pacing-quota-editor"]')).not.toBeNull()
    })

    it('asks before Escape or the backdrop drop a full-editor edit, and applies it when the page is saved', async () => {
      scenarioWith({ http: { request_timeout_ms: 5000 }, log: { level: 'extended' }, override_fields: ['http.request_timeout_ms', 'log.level'] })
      const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
      const modal = await openGroupDialog()
      const openEditor = async () => {
        await act(async () => { (modal.querySelector('[data-testid="run-group-open-full-runtime"]') as HTMLButtonElement).click() })
        await flushPromises()
        return document.querySelector('[data-testid="run-group-runtime-editor"]') as HTMLElement
      }
      const pressEscape = async () => {
        await act(async () => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })) })
        await flushPromises()
      }
      let editor = await openEditor()
      expect(editor.textContent).toContain('Apply keeps these overrides for this run. Nothing is saved until you queue or start the run.')
      // An untouched editor closes at once.
      await pressEscape()
      expect(confirm).not.toHaveBeenCalled()
      expect(document.querySelector('[data-testid="run-group-runtime-editor"]')).toBeNull()

      editor = await openEditor()
      await act(async () => { (editor.querySelector('button[aria-label="Reset to inherited (HTTP transport)"]') as HTMLButtonElement).click() })
      await pressEscape()
      await act(async () => { (editor.parentElement as HTMLElement).click() })
      await flushPromises()
      expect(confirm).toHaveBeenCalledTimes(2)
      expect(document.querySelector('[data-testid="run-group-runtime-editor"]')).not.toBeNull()
      expect(editor.querySelector('button[aria-label="Reset to inherited (HTTP transport)"]')).toBeNull()
      confirm.mockRestore()
    })

    it('reads the script again after a failed read and says inherited values cannot show the script meanwhile', async () => {
      scenarioWith(undefined)
      let offline = true
      apiMock.getScript.mockImplementation(async () => {
        if (offline) throw new Error('offline')
        return { id: 'script-1', script: { config: { log: { level: 'extended' } } } }
      })
      const modal = await openGroupDialog()
      await act(async () => { (modal.querySelector('[data-testid="run-group-open-full-runtime"]') as HTMLButtonElement).click() })
      await flushPromises()
      const editor = document.querySelector('[data-testid="run-group-runtime-editor"]') as HTMLElement
      expect(editor.querySelector('[data-testid="run-group-runtime-script-failed"]')?.textContent).toContain('inherited values cannot show what the script sets')
      offline = false
      const reads = apiMock.getScript.mock.calls.length
      const retry = Array.from(editor.querySelectorAll('button')).find(button => button.textContent === 'Retry') as HTMLButtonElement
      await act(async () => { retry.click() })
      await flushPromises()
      expect(apiMock.getScript.mock.calls.length).toBe(reads + 1)
      expect(editor.querySelector('[data-testid="run-group-runtime-script-failed"]')).toBeNull()
    })

    it('reads a script again when its group is reopened after a failed read', async () => {
      scenarioWith(undefined)
      let offline = true
      apiMock.getScript.mockImplementation(async () => {
        if (offline) throw new Error('offline')
        return { id: 'script-1', script: { config: { log: { level: 'extended' } } } }
      })
      let modal = await openGroupDialog()
      expect(selectedText(findControlByLabel<HTMLSelectElement>(modal, 'Log level', 'select'))).not.toBe('Inherit (Extended)')
      offline = false
      const reads = apiMock.getScript.mock.calls.length
      const close = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Close')
      await act(async () => { close?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushPromises()
      const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(element => element.textContent?.includes('Checkout'))
      await act(async () => { row?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushPromises()
      modal = document.querySelector('.run-group-modal') as HTMLElement
      expect(apiMock.getScript.mock.calls.length).toBeGreaterThan(reads)
      expect(selectedText(findControlByLabel<HTMLSelectElement>(modal, 'Log level', 'select'))).toBe('Inherit (Extended)')
    })

    it('keeps a stored v1 Kafka override when the full editor clears a sibling override', async () => {
      scenarioWith({ kafka: { client_id: 'orders' }, http: { request_timeout_ms: 5000 } })
      const modal = await openGroupDialog()
      await act(async () => { (modal.querySelector('[data-testid="run-group-open-full-runtime"]') as HTMLButtonElement).click() })
      await flushPromises()
      const editor = document.querySelector('[data-testid="run-group-runtime-editor"]') as HTMLElement
      await act(async () => { (editor.querySelector('button[aria-label="Reset to inherited (HTTP transport)"]') as HTMLButtonElement).click() })
      const apply = Array.from(editor.querySelectorAll('button')).find(button => button.textContent === 'Apply for this run')
      await act(async () => { apply?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      const close = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Close')
      await act(async () => { close?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      const groupRow = await createAndReadGroupRow()
      expect(resolveRuntimeOverrideFields(groupRow)).toEqual(['kafka'])
      expect(groupRow?.http).toBeUndefined()
      expect((groupRow as { kafka?: unknown } | undefined)?.kafka).toEqual({ client_id: 'orders' })
    })
  })

  it('names a hidden untyped partial think time override in the group dialog and resets its leaves', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: {
                think_time: { mean_ms: 800 },
                log: { level: 'debug' },
                override_fields: ['think_time.mean_ms', 'log.level'],
              },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(element => element.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      row?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const note = modal.querySelector('[data-testid="group-hidden-think-time"]')
    expect(note?.textContent).toContain('Script think time · Mean delay 800 ms (group override)')
    const reset = Array.from(note?.querySelectorAll('button') ?? []).find(button => button.textContent === 'Reset to script think time') as HTMLButtonElement | undefined
    expect(reset).toBeTruthy()
    await act(async () => {
      reset?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(modal.querySelector('[data-testid="group-hidden-think-time"]')).toBeNull()
    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalled()
    const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<{ runtime_settings?: Record<string, unknown> }> }
    const groupRow = payload.groups?.[0].runtime_settings as (Record<string, unknown> & { override_fields?: string[] }) | undefined
    expect(resolveRuntimeOverrideFields(groupRow)).toEqual(['log.level'])
    expect(groupRow?.think_time).toBeUndefined()
  })

  it('clears a whole-section browser_config for this run instead of pinning an empty one', async () => {
    // Same operator action and same promise as the flat-shape test above, in the OTHER wire
    // shape the scenario editor writes (RuntimeSettingsGroupEditor's patchBrowserConfig always
    // emits browser_config). Leaving the section behind as `{}` is not a clear: the API applies
    // it as `script.Config.Browser = *cloneViaJSON(BrowserConfig)`, so the script's own engine,
    // viewport and timeouts are replaced with the zero value while the dialog says "Standard".
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'browser',
              vusers: 10,
              runtime_settings: { browser_config: { device_profile: 'iPhone 14 Pro', headless: true }, log_level: 'debug' },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const openGroupDialog = async () => {
      const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(element => element.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
      await act(async () => {
        row?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      return document.querySelector('.run-group-modal') as HTMLElement | null
    }

    const modal = await openGroupDialog()
    expect(modal).toBeTruthy()
    if (!modal) return
    const deviceProfile = findControlByLabel<HTMLInputElement>(modal, 'Device profile', 'input')
    const headless = findControlByLabel<HTMLSelectElement>(modal, 'Headless', 'select')
    expect(deviceProfile?.value).toBe('iPhone 14 Pro')
    expect(headless?.value).toBe('true')
    expect(headless).toBeTruthy()
    expect(deviceProfile).toBeTruthy()
    if (!deviceProfile || !headless) return

    await act(async () => {
      setInputValue(deviceProfile, '')
    })
    await act(async () => {
      setSelectValue(headless, '')
    })
    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('Saved script settings for this run only.')

    const reopened = await openGroupDialog()
    expect(reopened).toBeTruthy()
    if (!reopened) return
    expect(findControlByLabel<HTMLInputElement>(reopened, 'Device profile', 'input')?.value).toBe('')
    expect(findControlByLabel<HTMLSelectElement>(reopened, 'Headless', 'select')?.value).toBe('')
    const closeButton = Array.from(reopened.querySelectorAll('button')).find(button => button.textContent === 'Cancel')
    await act(async () => {
      closeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalled()
    const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<Record<string, unknown>> }
    expect(payload.groups).toHaveLength(1)
    // Identical to the flat shape: the section is released, not replaced with an empty pin.
    expect(payload.groups?.[0].runtime_settings).toEqual({ log_level: 'debug' })
  })

  it('refuses to offer an error handling inherit option a group retry policy would keep pinned', async () => {
    // The dialog edits only the two booleans, so a stored section carrying retry fields can
    // never be emptied — the section stays pinned and (being applied whole) keeps executing both
    // booleans as false. Offering "Script value" there promises a clear that silently does
    // nothing, which is the exact defect this control exists to prevent.
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: { error_handling: { max_retries: 3 } },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const continueSelect = findControlByLabel<HTMLSelectElement>(modal, 'Continue on error', 'select')
    const snapshotSelect = findControlByLabel<HTMLSelectElement>(modal, 'Snapshot on error', 'select')
    // The retry-only section pins snapshot (false); continue-on-error states nothing, so the
    // select sits on its inherit option, which names the enabled policy the run resolves.
    expect(continueSelect?.value).toBe('')
    expect(snapshotSelect?.value).toBe('false')
    const inheritOf = (select?: HTMLSelectElement | null) => Array.from(select?.options || []).find(option => option.value === '')
    for (const select of [continueSelect, snapshotSelect]) expect(inheritOf(select)?.disabled).toBe(true)
    expect(inheritOf(snapshotSelect)?.textContent).toBe('Pinned by group retry policy')
    expect(inheritOf(continueSelect)?.textContent).toBe('Inherit (on unless a script disables it), kept by the group retry policy')
  })

  it('releases a group error handling section back to the scenario default without re-seeding it', async () => {
    // The group pins nothing of its own; the scenario does. Picking the inherit option on BOTH
    // halves means "this group transmits no section", so the save must not seed one from the run
    // level — a seeded section is applied whole and would drive the scenario's continue_on_error
    // back to false, the opposite of the "Scenario default" the option promises.
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          runtime_settings: { error_handling: { continue_on_error: true, max_retries: 3 } },
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const continueSelect = findControlByLabel<HTMLSelectElement>(modal, 'Continue on error', 'select')
    const snapshotSelect = findControlByLabel<HTMLSelectElement>(modal, 'Snapshot on error', 'select')
    expect(continueSelect?.value).toBe('true')
    expect(snapshotSelect?.value).toBe('false')
    expect(snapshotSelect).toBeTruthy()
    expect(continueSelect).toBeTruthy()
    if (!continueSelect || !snapshotSelect) return
    // The group itself pins nothing, so the option is available and names the value that wins.
    const inheritOption = Array.from(continueSelect.options).find(option => option.value === '')
    expect(inheritOption?.disabled).toBe(false)
    expect(inheritOption?.textContent).toBe('Inherit (Enabled)')
    // The run-level section pins snapshot off; the full editor names that row Run default, so the
    // option names the value rather than a second name for the same layer.
    expect(Array.from(snapshotSelect.options).find(option => option.value === '')?.textContent).toBe('Inherit (Disabled)')
    expect(modal.textContent).not.toContain('Scenario default (')

    await act(async () => {
      setSelectValue(continueSelect, '')
    })
    await act(async () => {
      setSelectValue(snapshotSelect, '')
    })
    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalled()
    const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<Record<string, unknown>> }
    // No group section at all: the scenario's continue_on_error:true and its retries execute.
    expect(payload.groups?.[0]?.runtime_settings).toBeUndefined()
  })

  it('releases the whole error handling section when the inherit option is picked on one half', async () => {
    // The inherit option is a SECTION-level statement: error_handling is applied whole, so a
    // group cannot stop pinning ONE half. Picking it on Continue on error alone used to leave
    // the other half behind as a brand new group section ({snapshot_on_error:true}), which
    // executes continue_on_error as false — the exact opposite of the "Scenario default" the
    // option names, on a group that pinned nothing before the edit.
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          runtime_settings: { error_handling: { continue_on_error: true, snapshot_on_error: true } },
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const continueSelect = findControlByLabel<HTMLSelectElement>(modal, 'Continue on error', 'select')
    const snapshotSelect = findControlByLabel<HTMLSelectElement>(modal, 'Snapshot on error', 'select')
    expect(continueSelect?.value).toBe('true')
    expect(snapshotSelect?.value).toBe('true')
    expect(snapshotSelect).toBeTruthy()
    expect(continueSelect).toBeTruthy()
    if (!continueSelect || !snapshotSelect) return
    const inheritOption = Array.from(continueSelect.options).find(option => option.value === '')
    expect(inheritOption?.disabled).toBe(false)
    expect(inheritOption?.textContent).toBe('Inherit (Enabled)')

    await act(async () => {
      setSelectValue(continueSelect, '')
    })
    // Releasing is the only thing the option can mean, so the dialog shows it on both halves.
    expect(continueSelect.value).toBe('')
    expect(snapshotSelect.value).toBe('')

    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalled()
    const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<Record<string, unknown>> }
    // No group section at all: the scenario's continue_on_error:true is what the run executes.
    expect(payload.groups?.[0]?.runtime_settings).toBeUndefined()
  })

  it('carries the scenario value into a half left on inherit when the other half re-pins the section', async () => {
    // Once the operator pins a half again the section is back on the wire, and it is applied
    // whole — so the half still showing "Scenario default" has to be written with the scenario's
    // value. Omitting it would execute false while the select names the scenario default.
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          runtime_settings: { error_handling: { continue_on_error: true, snapshot_on_error: true } },
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const continueSelect = findControlByLabel<HTMLSelectElement>(modal, 'Continue on error', 'select')
    const snapshotSelect = findControlByLabel<HTMLSelectElement>(modal, 'Snapshot on error', 'select')
    expect(snapshotSelect).toBeTruthy()
    expect(continueSelect).toBeTruthy()
    if (!continueSelect || !snapshotSelect) return

    await act(async () => {
      setSelectValue(continueSelect, '')
    })
    await act(async () => {
      setSelectValue(snapshotSelect, 'false')
    })
    expect(continueSelect.value).toBe('')
    expect(snapshotSelect.value).toBe('false')

    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      groups: [expect.objectContaining({
        script_id: 'script-1',
        runtime_settings: { error_handling: { continue_on_error: true, snapshot_on_error: false } },
      })],
    }))
  })

  it('clears think time back to the script default instead of pinning the leftover mean', async () => {
    // "Script think time" clears the section, but the mean stayed in the draft, and
    // thinkTimeFromEdit only bails out on an EMPTY mean — so the inherit selection used to be
    // reconstituted as a FIXED pin, silently downgrading the stored distribution.
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: { think_time: { type: 'gaussian', mean_ms: 900, std_ms: 100 }, log_level: 'debug' },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const openGroupDialog = async () => {
      const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(element => element.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
      await act(async () => {
        row?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      return document.querySelector('.run-group-modal') as HTMLElement | null
    }

    const modal = await openGroupDialog()
    expect(modal).toBeTruthy()
    if (!modal) return
    const modeSelect = findControlByLabel<HTMLSelectElement>(modal, 'Think time mode', 'select')
    expect(modeSelect?.value).toBe('gaussian')
    expect(findControlByLabel<HTMLInputElement>(modal, 'Think time mean (ms)', 'input')?.value).toBe('900')
    expect(modeSelect).toBeTruthy()
    if (!modeSelect) return

    await act(async () => {
      setSelectValue(modeSelect, '')
    })
    // The inherit option carries no mean, so the field goes away with the value it held.
    expect(findControlByLabel<HTMLInputElement>(modal, 'Think time mean (ms)', 'input')).toBeNull()

    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const reopened = await openGroupDialog()
    expect(findControlByLabel<HTMLSelectElement>(reopened as HTMLElement, 'Think time mode', 'select')?.value).toBe('')
    const closeButton = Array.from((reopened as HTMLElement).querySelectorAll('button')).find(button => button.textContent === 'Cancel')
    await act(async () => {
      closeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalled()
    const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<Record<string, unknown>> }
    expect(payload.groups?.[0]?.runtime_settings).toEqual({ log_level: 'debug' })
  })

  it('offers every catalog pacing and think time mode in the group dialog and keeps a stored exponential and quota selected', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: {
                pacing: { type: 'quota' },
                think_time: { type: 'exponential', mean_ms: 45000, min_ms: 1000, max_ms: 5000 },
              },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const row = Array.from(container.querySelectorAll('.new-test-script-row')).find(element => element.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      row?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return

    const pacing = findControlByLabel<HTMLSelectElement>(modal, 'Pacing', 'select')
    expect(pacing?.value).toBe('quota')
    expect(Array.from(pacing?.options ?? []).map(option => option.value)).toEqual(['', ...PACING_TYPE_OPTIONS.map(option => option.value)])
    const think = findControlByLabel<HTMLSelectElement>(modal, 'Think time mode', 'select')
    expect(think?.value).toBe('exponential')
    expect(Array.from(think?.options ?? []).map(option => option.value)).toEqual(['', ...THINK_TIME_TYPE_OPTIONS.map(option => option.value)])
    expect(findControlByLabel<HTMLInputElement>(modal, 'Cap base (ms)', 'input')?.value).toBe('5000')
    // R4: the think time millisecond fields read at a glance.
    const meanLabel = findControlByLabel<HTMLInputElement>(modal, 'Think time mean (ms)', 'input')?.closest('label')
    expect(meanLabel?.querySelector('[data-duration-hint]')?.textContent).toBe('45 s')
  })

  it('offers exponential think time in the run-default dialog with readable millisecond hints', async () => {
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const runtimeDefaultsToggle = container.querySelector('.new-test-runtime-defaults summary')
    await act(async () => runtimeDefaultsToggle?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    const thinkCard = Array.from(container.querySelectorAll('button.new-test-default-card'))
      .find(button => button.textContent?.includes('Think time'))
    await act(async () => thinkCard?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    const modal = document.querySelector('.run-default-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const mode = findControlByLabel<HTMLSelectElement>(modal, 'Think time mode', 'select')
    expect(Array.from(mode?.options ?? []).map(option => option.value)).toEqual(['', ...THINK_TIME_TYPE_OPTIONS.map(option => option.value)])
    if (!mode) throw new Error('think time mode select missing')
    await act(async () => setSelectValue(mode, 'exponential'))
    expect(mode.value).toBe('exponential')
    const mean = findControlByLabel<HTMLInputElement>(modal, 'Think time mean (ms)', 'input')
    if (!mean) throw new Error('mean input missing')
    await act(async () => setInputValue(mean, '45000'))
    expect(mean.closest('label')?.querySelector('[data-duration-hint]')?.textContent).toBe('45 s')
    expect(findControlByLabel<HTMLInputElement>(modal, 'Cap base (ms)', 'input')).toBeTruthy()
  })

  it('tombstones every runtime section the group dialog offers an inherit option for', async () => {
    // Construction guard for CLEARABLE_RUNTIME_SECTIONS, driven from BOTH ends so neither half
    // can go vacuous:
    //   * the stored group section is built FROM the constant, so a listed section cannot quietly
    //     drop out of the fixture and leave the terminal assertion with nothing to catch;
    //   * the inherit affordances are discovered from the rendered dialog and their count is
    //     pinned EXACTLY, so a newly clearable control fails here instead of silently re-applying
    //     the stored section at run time (which is how the browser section was missed twice).
    const storedSections: Record<ClearableRuntimeSection, Record<string, unknown>> = {
      pacing: { type: 'fixed_delay', delay_ms: 1000 },
      think_time: { type: 'gaussian', mean_ms: 900, std_ms: 100 },
      error_handling: { continue_on_error: true, snapshot_on_error: true },
      // The two browser wire shapes are one logical section: the dialog's four controls write
      // whichever one the level carries, and both have to end up tombstoned.
      browser: { device_profile: 'iPhone 14 Pro', headless: true, touch_mode: true, orientation: 'portrait' },
      browser_config: { device_profile: 'pixel_8', headless: false, touch_mode: false, orientation: 'landscape' },
    }
    const groupRuntimeSettings = Object.fromEntries(
      CLEARABLE_RUNTIME_SECTIONS.map(section => {
        expect(storedSections[section]).toBeTruthy()
        return [section, storedSections[section]]
      }),
    )
    expect(Object.keys(groupRuntimeSettings)).toHaveLength(CLEARABLE_RUNTIME_SECTIONS.length)
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'browser',
              vusers: 10,
              runtime_settings: groupRuntimeSettings,
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return

    const inheritControls = () => {
      const runtimeSections = Array.from(modal.querySelectorAll('section')).filter(section => {
        const heading = section.querySelector('h4')?.textContent?.trim() || ''
        return heading === 'Runtime settings' || heading === 'Browser runtime'
      })
      const controls: Array<HTMLSelectElement | HTMLInputElement> = []
      for (const section of runtimeSections) {
        section.querySelectorAll('select').forEach(select => {
          if (Array.from(select.options).some(option => option.value === '' && !option.disabled)) controls.push(select)
        })
        section.querySelectorAll('input').forEach(input => {
          if (/^(Script|Standard)/.test(input.placeholder || '')) controls.push(input)
        })
      }
      return controls
    }

    // Log level, auto transactions, pacing, think time mode + mean, continue/snapshot on error,
    // device profile, orientation, headless, touch mode. Pinned EXACTLY: a lower count means the
    // discovery selector stopped matching and the guard would pass vacuously, and a higher one
    // means a clearable control was added to the dialog — which has to fail here until its
    // section is carried through CLEARABLE_RUNTIME_SECTIONS, the stored fixture above and the
    // tombstone pass. The two text selects reset one leaf each, which a save writes as partial
    // paths instead of a tombstone (covered by the inherit tests).
    expect(inheritControls().length).toBe(11)

    for (let pass = 0; pass < 20; pass += 1) {
      const pending = inheritControls().find(control => control.value !== '')
      if (!pending) break
      await act(async () => {
        if (pending instanceof HTMLSelectElement) setSelectValue(pending, '')
        else setInputValue(pending, '')
      })
    }
    expect(inheritControls().every(control => control.value === '')).toBe(true)

    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('Saved script settings for this run only.')

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalled()
    const payload = apiMock.createTest.mock.calls[0][0] as { groups?: Array<Record<string, unknown>> }
    expect(payload.groups).toHaveLength(1)
    // Every stored section the dialog just cleared has to be gone from the submitted group.
    expect(payload.groups?.[0]?.runtime_settings).toBeUndefined()
  })

  it('clears a stored group pacing section back to script timing', async () => {
    // Same overlay limitation as the error handling clear: the pacing select's inherit option
    // ("Script timing") has to remove the group's stored section, not leave it standing.
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 10,
              runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 }, log_level: 'debug' },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const groupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      groupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const pacingSelect = findControlByLabel<HTMLSelectElement>(modal, 'Pacing', 'select')
    expect(pacingSelect?.value).toBe('fixed_delay')
    expect(pacingSelect).toBeTruthy()
    if (!pacingSelect) return

    await act(async () => {
      setSelectValue(pacingSelect, '')
    })
    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      groups: [expect.objectContaining({
        script_id: 'script-1',
        runtime_settings: { log_level: 'debug' },
      })],
    }))
  })

  it('edits and round-trips random interval bounds in the per-script run editor', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1',
        name: 'Random pacing',
        duration: '10m',
        scenario_mode: 'vuser_driven',
        scripts: [{
          order: 1,
          name: 'Checkout',
          script_id: 'script-1',
          script_name: 'Checkout Script',
          protocol: 'http',
          vusers: 10,
        }],
        script_count: 1,
        created_at: '2026-05-12T20:00:00Z',
        updated_at: '2026-05-12T20:00:00Z',
        associated_releases: [],
      }],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row')
    await act(async () => scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    const groupRow = Array.from(container.querySelectorAll('.new-test-script-row'))
      .find(row => row.textContent?.includes('Checkout'))
    await act(async () => groupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true })))

    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return
    const pacing = findControlByLabel<HTMLSelectElement>(modal, 'Pacing', 'select')
    expect(pacing).toBeTruthy()
    if (!pacing) return
    await act(async () => setSelectValue(pacing, 'random_interval'))

    const minimum = findControlByLabel<HTMLInputElement>(modal, 'Minimum interval (ms)', 'input')
    const maximum = findControlByLabel<HTMLInputElement>(modal, 'Maximum interval (ms)', 'input')
    expect(minimum?.value).toBe('1000')
    expect(maximum?.value).toBe('1000')
    expect(maximum).toBeTruthy()
    expect(minimum).toBeTruthy()
    if (!minimum || !maximum) return
    await act(async () => {
      setInputValue(minimum, '2500')
      setInputValue(maximum, '7500')
    })
    expect(minimum.closest('label')?.querySelector('[data-duration-hint]')?.textContent).toBe('2.5 s')
    const save = Array.from(modal.querySelectorAll('button'))
      .find(button => button.textContent === 'Apply to this run')
    await act(async () => save?.dispatchEvent(new MouseEvent('click', { bubbles: true })))

    expect(container.querySelector('.new-test-script-table')?.textContent)
      .toContain('Random interval · 2500–7500 ms (2.5–7.5 s)')

    await act(async () => groupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    const reopened = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(reopened).toBeTruthy()
    if (!reopened) return
    expect(findControlByLabel<HTMLInputElement>(reopened, 'Minimum interval (ms)', 'input')?.value).toBe('2500')
    expect(findControlByLabel<HTMLInputElement>(reopened, 'Maximum interval (ms)', 'input')?.value).toBe('7500')
  })

  it('keeps staged group VUsers immutable at the peak stage target', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1',
        name: 'Staged Checkout',
        duration: '10m',
        scenario_mode: 'vuser_driven',
        scripts: [{
          order: 1,
          name: 'Checkout',
          script_id: 'script-1',
          script_name: 'Checkout Script',
          protocol: 'http',
          vusers: 20,
          stages: [
            { type: 'ramp_up', duration: '1m', target_vusers: 10 },
            { type: 'hold', duration: '8m', target_vusers: 30 },
            { type: 'ramp_down', duration: '1m', target_vusers: 0 },
          ],
        }],
        script_count: 1,
        created_at: '2026-05-12T20:00:00Z',
        updated_at: '2026-05-12T20:00:00Z',
        associated_releases: [],
      }],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector<HTMLTableRowElement>('.new-test-scenario-table-row')
    await act(async () => scenarioRow?.click())
    const groupRow = container.querySelector<HTMLTableRowElement>('.new-test-script-row')
    await act(async () => groupRow?.click())

    const modal = document.querySelector<HTMLElement>('.run-group-modal')
    expect(modal).toBeTruthy()
    if (!modal) return
    const stagedVUsers = findControlByLabel<HTMLInputElement>(modal, 'Peak VUsers (stage-derived)', 'input')
    expect(stagedVUsers?.value).toBe('30')
    expect(stagedVUsers?.disabled).toBe(true)
    expect(modal.textContent).toContain('fixed at its peak stage target of 30 VUsers')
    expect(modal.textContent).toContain('Edit the scenario stages to change it')
    expect(container.textContent).toContain('Scenario: group 1 VUsers must match its peak stage target of 30')
    const holdButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Hold for manual start')
    expect(holdButton?.disabled).toBe(true)
  })

  it('portals the run-group dialog and keeps its header outside the scrollable body', async () => {
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector<HTMLTableRowElement>('.new-test-scenario-table-row')
    await act(async () => scenarioRow?.click())
    const groupRow = container.querySelector<HTMLTableRowElement>('.new-test-script-row')
    await act(async () => groupRow?.click())

    const modal = document.querySelector<HTMLElement>('.run-group-modal')
    expect(modal).toBeTruthy()
    if (!modal) return
    expect(modal.closest('.modal-overlay')).not.toBeNull()
    expect(modal.parentElement?.classList.contains('modal-overlay')).toBe(true)
    expect(modal.firstElementChild?.classList.contains('modal-header')).toBe(true)
    expect(modal.children.item(1)?.classList.contains('run-group-modal-body')).toBe(true)

    const closeButton = Array.from(modal.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Close')
    await act(async () => closeButton?.click())
    expect(document.querySelector('.run-group-modal')).toBeNull()
  })

  it('blocks observer VUsers above five with inline validation instead of a global diagnostic', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1',
        name: 'Browser Canary',
        duration: '10m',
        scenario_mode: 'vuser_driven',
        scripts: [{
          order: 1,
          name: 'Checkout Canary',
          script_id: 'script-1',
          script_name: 'Checkout Canary Script',
          protocol: 'browser',
          role: 'observer',
          vusers: 5,
        }],
        script_count: 1,
        created_at: '2026-05-12T20:00:00Z',
        updated_at: '2026-05-12T20:00:00Z',
        associated_releases: [],
      }],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const scenarioRow = container.querySelector<HTMLTableRowElement>('.new-test-scenario-table-row')
    await act(async () => scenarioRow?.click())
    const groupRow = container.querySelector<HTMLTableRowElement>('.new-test-script-row')
    await act(async () => groupRow?.click())

    const modal = document.querySelector<HTMLElement>('.run-group-modal')
    expect(modal).toBeTruthy()
    if (!modal) return
    const vusersInput = findControlByLabel<HTMLInputElement>(modal, 'VUsers', 'input')
    const saveButton = Array.from(modal.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply to this run')
    expect(vusersInput?.max).toBe('5')
    expect(saveButton).toBeTruthy()
    expect(vusersInput).toBeTruthy()
    if (!vusersInput || !saveButton) return

    await act(async () => setInputValue(vusersInput, '6'))

    const inlineError = modal.querySelector<HTMLElement>('#new-test-group-vusers-error')
    expect(vusersInput.getAttribute('aria-invalid')).toBe('true')
    expect(vusersInput.getAttribute('aria-describedby')).toBe('new-test-group-vusers-error')
    expect(inlineError?.getAttribute('role')).toBe('alert')
    expect(inlineError?.textContent).toBe('Checkout Canary: observer canaries must use between 1 and 5 VUsers.')
    expect(saveButton.disabled).toBe(true)
    expect(container.querySelector('.new-test-error-diagnostic')).toBeNull()

    await act(async () => saveButton.click())
    expect(document.querySelector('.run-group-modal')).toBe(modal)
    expect(container.querySelector('.new-test-error-diagnostic')).toBeNull()

    await act(async () => setInputValue(vusersInput, '4'))
    expect(modal.querySelector('#new-test-group-vusers-error')).toBeNull()
    expect(vusersInput.getAttribute('aria-invalid')).toBe('false')
    expect(saveButton.disabled).toBe(false)
  })

  it('saves per-group host sharding as a run-only assignment override', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Checkout Smoke',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            { order: 1, name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Script', protocol: 'http', vusers: 30, ramp_up: '1m' },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    // The scenario the page picked leaves the list open: no groups in its card yet.
    expect(container.querySelector('[aria-label="Selected scenario"] .new-test-scenario-groups-panel')).toBeNull()
    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    expect(scenarioRow).toBeTruthy()
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    expect(scriptGroupRow).toBeTruthy()
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal).toBeTruthy()
    if (!modal) return

    const shardingRadio = Array.from(modal.querySelectorAll('label')).find(label => label.textContent?.includes('Pin to host'))?.querySelector('input') as HTMLInputElement | null
    expect(shardingRadio).toBeTruthy()
    await act(async () => {
      shardingRadio?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const hostCheckboxes = Array.from(modal.querySelectorAll('.new-test-generator-option input')) as HTMLInputElement[]
    expect(hostCheckboxes).toHaveLength(2)
    await act(async () => {
      hostCheckboxes.forEach(checkbox => checkbox.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    })

    expect(modal.textContent).toContain('Sharded: 2 hosts, capacity weighted')
    expect(modal.textContent).toContain('300 selected VUser capacity')

    const saveButton = Array.from(modal.querySelectorAll('button')).find(button => button.textContent === 'Apply to this run')
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const scriptGroupsTableText = container.querySelector('.new-test-script-table')?.textContent || ''
    expect(scriptGroupsTableText).toContain('Runtime / placement')
    expect(scriptGroupsTableText).toContain('Sharded: 2 hosts, capacity weighted')
    expect(container.textContent).toContain('Host Placement')
    expect(container.textContent).toContain('1 sharded group')

    await flushDebouncedPreflight()
    const createQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      createQueuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      scenario_id: 'scenario-1',
      reserve_launch_window: true,
      scheduled_start_at: '2026-05-12T20:00:00.000Z',
      groups: [expect.objectContaining({
        name: 'Checkout',
        script_id: 'script-1',
        vusers: 30,
        ramp_up: '1m',
        assignment: {
          mode: 'specific_hosts',
          selected_targets: ['gen-a:9090', 'gen-b:9090'],
          shard_strategy: 'capacity_weighted',
        },
      })],
    }))
    expect(apiMock.startTest).not.toHaveBeenCalled()
  })

  it('uses saved per-group placement as the New Test baseline and clears it with explicit auto for launch only', async () => {
    apiMock.getSystemInventory.mockResolvedValue({
      execution_mode: 'distributed',
      controller: { id: 'controller-1', status: 'ready', address: ':8080', version: 'dev', execution_mode: 'distributed' },
      generators: [],
    })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-1',
          name: 'Pinned Checkout',
          duration: '10m',
          scenario_mode: 'vuser_driven',
          scripts: [
            {
              order: 1,
              name: 'Checkout',
              script_id: 'script-1',
              script_name: 'Checkout Script',
              protocol: 'http',
              vusers: 30,
              ramp_up: '1m',
              assignment: { mode: 'specific_hosts', selected_targets: ['gen-a:9090'] },
            },
          ],
          script_count: 1,
          created_at: '2026-05-12T20:00:00Z',
          updated_at: '2026-05-12T20:00:00Z',
          associated_releases: [],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    const scenarioRow = container.querySelector('.new-test-scenario-table-row') as HTMLTableRowElement | null
    expect(scenarioRow).toBeTruthy()
    await act(async () => {
      scenarioRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.new-test-script-table')?.textContent).toContain('Pinned: gen-a:9090')

    const scriptGroupRow = Array.from(container.querySelectorAll('.new-test-script-row')).find(row => row.textContent?.includes('Checkout')) as HTMLTableRowElement | undefined
    await act(async () => {
      scriptGroupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const modal = document.querySelector('.run-group-modal') as HTMLElement | null
    expect(modal?.textContent).toContain('Capacity estimates may include configured or local execution capacity')
    expect(modal?.textContent).toContain('gen-a:9090')
    const autoRadio = Array.from(modal?.querySelectorAll('label') || []).find(label => label.textContent?.includes('Automatic placement'))?.querySelector('input') as HTMLInputElement | null
    expect(autoRadio).toBeTruthy()
    await act(async () => {
      autoRadio?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const saveButton = Array.from(modal?.querySelectorAll('button') || []).find(button => button.textContent === 'Apply to this run')
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.new-test-script-table')?.textContent).toContain('Auto')
    expect(container.textContent).toContain('Run override')

    await flushDebouncedPreflight()
    const reserveButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      reserveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      scenario_id: 'scenario-1',
      groups: [expect.objectContaining({
        script_id: 'script-1',
        assignment: { mode: 'auto' },
      })],
    }))
  })

  it('surfaces governed schedule policies and approval actions', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-06-02T12:34:00Z'))
    apiMock.listScenarioSchedules.mockResolvedValue({
      schedules: [
        {
          id: 'schedule-1',
          scenario_id: 'scenario-1',
          name: 'Production Nightly',
          cron_expr: '0 2 * * 1-5',
          release_id: 'release-1',
          run_name_template: 'Production Nightly',
          enabled: true,
          revision: 2,
          timezone: 'America/New_York',
          owner_display_name: 'Project Admin',
          governance: {
            rbac_review: { decision: 'allowed', review_source: 'project_role' },
            quota_review: {
              decision: 'blocked',
              estimated_peak_vusers: 1500,
              findings: ['Estimated VUsers exceed project quota.'],
            },
          },
          blackout_windows: [{ name: 'maintenance', start_time: '00:00', end_time: '06:00', timezone: 'America/New_York' }],
          maintenance_windows: [{ name: 'shared-maintenance', start_time: '22:00', end_time: '23:00', timezone: 'America/New_York' }],
          availability_windows: [{ name: 'business-hours', start_time: '09:00', end_time: '17:00', timezone: 'America/New_York' }],
          approval_policy: 'production',
          missed_run_policy: 'catch_up_once',
          next_required_action: 'approval_required',
          pending_approval_id: 'approval-1',
          conflict_summary: 'Project quota exceeded by 20 VUsers.',
          last_occurrence: {
            id: 'occ-1',
            schedule_id: 'schedule-1',
            scenario_id: 'scenario-1',
            schedule_revision: 2,
            planned_at: '2026-05-18T06:00:00Z',
            status: 'blocked',
            reason_code: 'approval_required',
            approval_id: 'approval-1',
            created_at: '2026-05-18T06:00:00Z',
            updated_at: '2026-05-18T06:00:00Z',
          },
          created_at: '2026-05-17T00:00:00Z',
          updated_at: '2026-05-18T00:00:00Z',
        },
      ],
      count: 1,
      clock_changes: { 'schedule-1': [{ date: '2027-03-14', kind: 'skipped', local_times: ['02:00'], matches: 1, at: '2027-03-14T07:00:00Z' }] },
    })
    apiMock.listScenarioScheduleOccurrences.mockResolvedValue({
      occurrences: [
        {
          id: 'occ-1',
          schedule_id: 'schedule-1',
          scenario_id: 'scenario-1',
          schedule_revision: 2,
          planned_at: '2026-05-18T06:00:00Z',
          materialized_at: '2026-05-18T06:00:03Z',
          status: 'blocked',
          reason_code: 'schedule_conflict',
          approval_id: 'approval-1',
          conflict_summary: 'Project quota exceeded by 20 VUsers.',
          created_at: '2026-05-18T06:00:00Z',
          updated_at: '2026-05-18T06:00:00Z',
        },
        {
          id: 'occ-2',
          schedule_id: 'schedule-1',
          scenario_id: 'scenario-1',
          schedule_revision: 2,
          planned_at: '2026-05-17T06:00:00Z',
          materialized_at: '2026-05-17T06:00:05Z',
          status: 'materialized',
          reason_code: 'started',
          test_id: 'test-17',
          created_at: '2026-05-17T06:00:00Z',
          updated_at: '2026-05-17T06:00:00Z',
        },
      ],
      count: 2,
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    const schedulesButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Schedules')
    await act(async () => {
      schedulesButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(container.querySelector('.new-test-schedule-health-card')).toBeNull()
    expect(container.textContent).not.toContain('Schedule Health')
    expect(container.textContent).not.toContain('Enabled Schedules')
    expect(container.textContent).toContain('Production Nightly')
    expect(container.textContent).toContain('rev 2')
    expect(container.textContent).toContain('owner Project Admin')
    expect(container.textContent).toContain('America/New_York')
    expect(container.textContent).toContain('Current UTC: 12:34 UTC')
    // The zone picker lists each zone with its current offset and time.
    const timezoneInput = container.querySelector<HTMLInputElement>('#schedule-timezone-input')!
    await act(async () => timezoneInput.focus())
    const zoneOptions = Array.from(document.getElementById(timezoneInput.getAttribute('list') || '')?.querySelectorAll('option') || [])
    expect(zoneOptions.find(option => option.value === 'UTC')?.label).toMatch(/^UTC\+00:00 · 12:34 now/)
    expect(zoneOptions.find(option => option.value === 'America/New_York')?.label).toMatch(/^UTC-04:00 · 08:34 now/)
    expect(container.textContent).toContain("Sun, Mar 14, 2027: 2:00 AM doesn't exist (clocks go forward), so that run is skipped.")
    expect(container.textContent).toContain('1 blackout')
    expect(container.textContent).toContain('1 maintenance')
    expect(container.textContent).toContain('1 availability')
    expect(container.textContent).toContain('production')
    expect(container.textContent).toContain('catch up once')
    expect(container.textContent).toContain('approval required')
    expect(container.textContent).toContain('Project quota exceeded by 20 VUsers.')
    expect(container.textContent).toContain('RBAC allowed via project role')
    expect(container.textContent).toContain('Quota blocked · peak 1500 VUsers')
    expect(container.textContent).toContain('Estimated VUsers exceed project quota.')

    const auditButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Audit Trail')
    expect(auditButton).toBeTruthy()
    await act(async () => {
      auditButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.listScenarioScheduleOccurrences).toHaveBeenCalledWith('scenario-1', 'schedule-1')
    expect(container.textContent).toContain('Occurrence Audit Trail')
    expect(container.textContent).toContain('2 records')
    expect(container.textContent).toContain('schedule conflict')
    expect(container.textContent).toContain('test-17')
    expect(container.textContent).toContain('Blackout maintenance: 00:00-06:00 America/New_York')
    expect(container.textContent).toContain('Availability business-hours: 09:00-17:00 America/New_York')

    const approveButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Approve')
    expect(approveButton).toBeTruthy()
    await act(async () => {
      approveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.approveScenarioScheduleApproval).toHaveBeenCalledWith('scenario-1', 'schedule-1', 'approval-1', 'Approved from schedule dashboard.')
  })

  it('blocks launch and explains a failed preflight instead of failing open', async () => {
    apiMock.preflightTest.mockRejectedValue(new Error('Capacity service unavailable'))
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()
    await flushDebouncedPreflight()

    // Other parts of the page may report their own failures; the preflight's is among them.
    expect(Array.from(container.querySelectorAll('[role="alert"]')).some(alert => alert.textContent?.includes('Capacity service unavailable'))).toBe(true)
    const start = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Start now')
    expect(start?.disabled).toBe(true)
    expect(apiMock.createTest).not.toHaveBeenCalled()
  })

  it('distinguishes 4xx validation preflight rejections from host inventory failures', async () => {
    apiMock.estimateTest.mockRejectedValueOnce(new ApiError('data binding "customers" has no active rows', 400))
    apiMock.preflightTest.mockRejectedValueOnce(new ApiError('data binding "customers" has no active rows', 400))
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()
    await flushDebouncedPreflight()

    const rejectionAlert = Array.from(container.querySelectorAll('[role="alert"]'))
      .map(node => node.textContent || '')
      .find(text => text.includes('data binding "customers" has no active rows'))
    expect(rejectionAlert).toContain('Launch readiness check rejected')
    expect(rejectionAlert).toContain('Review scenario configuration, Inputs, and Data bindings.')
    expect(rejectionAlert).not.toContain('Use Refresh host inventory to retry.')
    expect(container.textContent).toContain('Estimate unavailable. Review scenario configuration, Inputs, and Data bindings.')
    expect(container.textContent).not.toContain('Estimate unavailable. Use Refresh host inventory to retry.')
  })

  it('shows a disabled start action and queued-run action when immediate preflight returns queue', async () => {
    const selectTest = vi.fn()
    const openCommandCenter = vi.fn()
    apiMock.preflightTest.mockResolvedValue({
      decision: 'queue',
      start_now_allowed: false,
      schedule_allowed: false,
      queue_allowed: true,
      queue_reason: 'Controller concurrency is currently full.',
      candidate_window: {
        start_at: '2026-05-12T20:00:00Z',
        end_at: '2026-05-12T20:10:00Z',
        duration_seconds: 600,
      },
      blocking_conflicts: [],
      warnings: [{ code: 'current_capacity_unavailable', severity: 'warning', source: 'controller', message: 'Controller concurrency is currently full.' }],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={selectTest}
          onOpenCommandCenter={openCommandCenter}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()
    await flushDebouncedPreflight()

    const startNowButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start') as HTMLButtonElement | undefined
    expect(startNowButton).toBeTruthy()
    expect(startNowButton?.disabled).toBe(true)
    const queuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Create queued run')
    expect(queuedButton).toBeTruthy()
    // The reason sits beside the disabled buttons and describes them.
    const reason = container.querySelector('#new-test-start-blocker')
    expect(reason?.textContent).toBe('Not enough capacity right now: Controller concurrency is currently full. Create queued run starts it as soon as capacity frees up.')
    expect(startNowButton?.getAttribute('aria-describedby')).toContain('new-test-start-blocker')

    await act(async () => {
      queuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await vi.waitFor(() => {
      expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
        scenario_id: 'scenario-1',
        release_id: 'release-1',
      }))
      expect(apiMock.startTest).toHaveBeenCalledWith('test-1')
      expect(openCommandCenter).toHaveBeenCalledWith('test-1')
    })
    expect(selectTest).not.toHaveBeenCalled()
  })

  it('says beside Start now why a run larger than the project cap can never start, without offering a queue', async () => {
    apiMock.preflightTest.mockResolvedValue({
      decision: 'blocked',
      start_now_allowed: false,
      schedule_allowed: false,
      queue_allowed: false,
      candidate_window: { start_at: '2026-05-12T20:00:00Z', end_at: '2026-05-12T20:10:00Z', duration_seconds: 600 },
      blocking_conflicts: [{ code: 'exceeds_project_vuser_cap', severity: 'blocking', source: 'project', message: 'This run needs 20 VUsers at its peak, but the project allows 5 at a time, so it can never start.' }],
      warnings: [],
    })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await flushDebouncedPreflight()

    const start = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Start now')
    expect(start?.disabled).toBe(true)
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Create queued run')).toBe(false)
    const reason = container.querySelector('#new-test-start-blocker')
    expect(reason?.textContent).toContain('needs 20 VUsers at its peak, but the project allows 5 at a time')
    expect(start?.getAttribute('aria-describedby')).toContain('new-test-start-blocker')
    expect(Array.from(reason?.querySelectorAll('a') || []).map(link => link.textContent)).toEqual(['Project limits & quotas', 'Execution plans'])
  })

  it('recovers an uncertain queued-run create response by its client-requested ID', async () => {
    const openCommandCenter = vi.fn()
    let requestedTestId = ''
    apiMock.preflightTest.mockResolvedValue({
      decision: 'queue',
      start_now_allowed: false,
      schedule_allowed: false,
      queue_allowed: true,
      queue_reason: 'Controller concurrency is currently full.',
      candidate_window: { start_at: '2026-05-12T20:00:00Z', end_at: '2026-05-12T20:10:00Z', duration_seconds: 600 },
      blocking_conflicts: [],
      warnings: [],
    })
    apiMock.createTest.mockImplementation(async (payload: { requested_test_id?: string }) => {
      requestedTestId = payload.requested_test_id || ''
      throw new Error('connection closed after create')
    })
    apiMock.getTest.mockImplementation(async (id: string) => ({
      id,
      name: 'Recovered Queue Run',
      status: 'QUEUED',
      project_id: 'project-1',
      application_id: 'app-1',
      release_id: 'release-1',
      scenario_id: 'scenario-1',
      total_vusers: 10,
      duration: '30m0s',
      created_at: '2026-05-12T20:00:00Z',
      groups: [],
    }))

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={openCommandCenter}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await flushDebouncedPreflight()

    let queuedButton: HTMLButtonElement | undefined
    await vi.waitFor(() => {
      queuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Create queued run')
      expect(queuedButton).toBeTruthy()
      expect(queuedButton?.disabled).toBe(false)
    })
    await act(async () => queuedButton!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await vi.waitFor(() => expect(openCommandCenter).toHaveBeenCalled())

    expect(requestedTestId).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({ requested_test_id: requestedTestId }))
    expect(apiMock.getTest).toHaveBeenCalledWith(requestedTestId)
    expect(apiMock.startTest).toHaveBeenCalledWith(requestedTestId)
    expect(openCommandCenter).toHaveBeenCalledWith(requestedTestId)
    expect(window.localStorage.length).toBe(0)
  })

  it('recovers the same queued run after unmount and remount instead of creating a duplicate', async () => {
    const openCommandCenter = vi.fn()
    let createdRun: Record<string, unknown> | null = null
    apiMock.preflightTest.mockResolvedValue({
      decision: 'queue',
      start_now_allowed: false,
      schedule_allowed: false,
      queue_allowed: true,
      queue_reason: 'Controller concurrency is currently full.',
      candidate_window: { start_at: '2026-05-12T20:00:00Z', end_at: '2026-05-12T20:10:00Z', duration_seconds: 600 },
      blocking_conflicts: [],
      warnings: [],
    })
    apiMock.createTest.mockImplementation(async (payload: { requested_test_id?: string }) => {
      createdRun = {
        id: payload.requested_test_id,
        name: 'Preserved Queue Run',
        status: 'QUEUED',
        project_id: 'project-1',
        application_id: 'app-1',
        release_id: 'release-1',
        scenario_id: 'scenario-1',
        total_vusers: 10,
        duration: '30m0s',
        created_at: '2026-05-12T20:00:00Z',
        groups: [],
      }
      return createdRun
    })
    apiMock.getTest.mockImplementation(async () => createdRun)
    apiMock.startTest.mockRejectedValueOnce(new Error('start acknowledgement lost')).mockResolvedValueOnce({})

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={openCommandCenter}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await flushDebouncedPreflight()

    const queuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Create queued run')
    await vi.waitFor(() => expect(queuedButton?.disabled).toBe(false))
    await act(async () => queuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()
    await vi.waitFor(() => expect(container.textContent).toContain('queued run was preserved for recovery'))

    const requestedTestId = apiMock.createTest.mock.calls[0][0].requested_test_id as string
    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    expect(apiMock.startTest).toHaveBeenLastCalledWith(requestedTestId)
    expect(window.localStorage.length).toBe(1)

    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={openCommandCenter}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await flushDebouncedPreflight()

    expect(container.textContent).toContain('Preserved queued run')
    const remountedRunName = container.querySelector<HTMLInputElement>('input[aria-labelledby="new-test-run-name-label"]')
    expect(remountedRunName).toBeTruthy()
    if (remountedRunName) {
      await act(async () => setInputValue(remountedRunName, 'Different replacement draft'))
    }
    await flushDebouncedPreflight()
    const remountedQueuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Create queued run') as HTMLButtonElement | undefined
    expect(remountedQueuedButton?.disabled).toBe(true)
    const resumeButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Resume queued run')
    await act(async () => resumeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    expect(apiMock.getTest).toHaveBeenCalledWith(requestedTestId)
    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    expect(apiMock.startTest).toHaveBeenCalledTimes(2)
    expect(apiMock.startTest).toHaveBeenLastCalledWith(requestedTestId)
    expect(window.localStorage.length).toBe(0)
  })

  it('requires explicit confirmation before replacing a preserved queued-run attempt', async () => {
    const preserved = persistNewTestQueueAttempt(
      'old-payload',
      'queued-existing',
      { projectId: 'project-1', applicationId: 'app-1' },
    )
    apiMock.getTest.mockResolvedValue({
      id: preserved.requestedTestId,
      name: 'Existing Queue Run',
      status: 'QUEUED',
      project_id: 'project-1',
      application_id: 'app-1',
      release_id: 'release-1',
      scenario_id: 'scenario-1',
      total_vusers: 10,
      duration: '30m0s',
      created_at: '2026-05-12T20:00:00Z',
      groups: [],
    })
    apiMock.preflightTest.mockResolvedValue({
      decision: 'queue',
      start_now_allowed: false,
      schedule_allowed: false,
      queue_allowed: true,
      queue_reason: 'Controller concurrency is currently full.',
      candidate_window: { start_at: '2026-05-12T20:00:00Z', end_at: '2026-05-12T20:10:00Z', duration_seconds: 600 },
      blocking_conflicts: [],
      warnings: [],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await flushDebouncedPreflight()

    expect(container.textContent).toContain('Existing Queue Run')
    const queuedButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Create queued run') as HTMLButtonElement | undefined
    expect(queuedButton?.disabled).toBe(true)

    const createAnother = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Create another run')
    await act(async () => createAnother?.dispatchEvent(new MouseEvent('click', { bubbles: true })))

    expect(container.textContent).toContain('existing queued run was not deleted')
    expect(queuedButton?.disabled).toBe(false)
    expect(window.localStorage.length).toBe(0)

    await act(async () => queuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await vi.waitFor(() => expect(apiMock.createTest).toHaveBeenCalledTimes(1))
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      requested_test_id: expect.not.stringMatching(/^queued-existing$/),
    }))
  })

  it('binds a selected reserved timeslot to the run it launches', async () => {
    const openCommandCenter = vi.fn()
    apiMock.listTimeslots.mockResolvedValue({
      timeslots: [
        { id: 'slot-1', project_id: 'project-1', start_at: '2026-07-01T10:00:00Z', end_at: '2026-07-01T12:00:00Z', approval_state: 'approved', created_at: '', updated_at: '' },
        { id: 'slot-2', project_id: 'project-1', start_at: '2026-07-02T10:00:00Z', end_at: '2026-07-02T12:00:00Z', approval_state: 'pending', created_at: '', updated_at: '' },
        { id: 'slot-3', project_id: 'project-1', start_at: '2026-07-03T10:00:00Z', end_at: '2026-07-03T12:00:00Z', approval_state: 'approved', bound_test_id: 'other', created_at: '', updated_at: '' },
      ],
      count: 3,
    })
    apiMock.preflightTest.mockResolvedValue({
      decision: 'queue',
      start_now_allowed: false,
      schedule_allowed: false,
      queue_allowed: true,
      candidate_window: { start_at: '2026-05-12T20:00:00Z', end_at: '2026-05-12T20:10:00Z', duration_seconds: 600 },
      blocking_conflicts: [],
      warnings: [],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={openCommandCenter}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()
    await flushDebouncedPreflight()

    // Only the approved + unbound slot is offered (pending and already-bound are filtered out).
    const slotSelect = Array.from(container.querySelectorAll('select')).find(select =>
      Array.from(select.options).some(option => option.value === 'slot-1'),
    ) as HTMLSelectElement | undefined
    expect(slotSelect).toBeTruthy()
    expect(Array.from(slotSelect!.options).map(option => option.value)).toEqual(['', 'slot-1'])

    await act(async () => {
      slotSelect!.value = 'slot-1'
      slotSelect!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushDebouncedPreflight()

    const queuedButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Create queued run')
    await act(async () => {
      queuedButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // The timeslot is now bound strictly as part of creation (timeslot_id in the
    // create payload), not via a best-effort post-create bind call.
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({ timeslot_id: 'slot-1' }))
    expect(apiMock.bindTimeslot).not.toHaveBeenCalled()
    expect(apiMock.startTest).toHaveBeenCalledWith('test-1')
    expect(openCommandCenter).toHaveBeenCalledWith('test-1')
  })

  it('reserves the next 15-minute timeslot without starting the run', async () => {
    const openCommandCenter = vi.fn()
    apiMock.preflightTest.mockResolvedValue({
      decision: 'start_now',
      start_now_allowed: true,
      schedule_allowed: false,
      queue_allowed: false,
      candidate_window: {
        start_at: '2026-05-12T20:07:30Z',
        end_at: '2026-05-12T20:17:30Z',
        duration_seconds: 600,
      },
      blocking_conflicts: [],
      warnings: [],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={openCommandCenter}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()
    await flushDebouncedPreflight()

    expect(container.textContent).toContain('Hold for manual start')
    expect(container.textContent).toContain('Proposed launch window')

    const reserveButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => {
      reserveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      scenario_id: 'scenario-1',
      reserve_launch_window: true,
      scheduled_start_at: '2026-05-12T20:15:00.000Z',
    }))
    expect(apiMock.startTest).not.toHaveBeenCalled()
    expect(openCommandCenter).toHaveBeenCalledWith('test-1')
  })

  it('starts an immediately allowed run and opens its command center', async () => {
    const openCommandCenter = vi.fn()
    apiMock.preflightTest.mockResolvedValue({
      decision: 'start_now',
      start_now_allowed: true,
      schedule_allowed: false,
      queue_allowed: false,
      candidate_window: {
        start_at: '2026-05-12T20:07:30Z',
        end_at: '2026-05-12T20:17:30Z',
        duration_seconds: 600,
      },
      blocking_conflicts: [],
      warnings: [],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onOpenCommandCenter={openCommandCenter}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()
    await flushDebouncedPreflight()

    const startButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Start now')
    expect(startButton).toBeTruthy()
    await act(async () => {
      startButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      scenario_id: 'scenario-1',
      release_id: 'release-1',
    }))
    expect(apiMock.createTest).not.toHaveBeenCalledWith(expect.objectContaining({ reserve_launch_window: true }))
    expect(apiMock.startTest).toHaveBeenCalledWith('test-1')
    expect(openCommandCenter).toHaveBeenCalledWith('test-1')
  })

  it('sends scheduled_start_at when one-time scheduled preflight is allowed', async () => {
    const selectTest = vi.fn()
    // Always a future start: a past one is rejected before preflight.
    const scheduledLocal = `${new Date().getFullYear() + 1}-06-02T13:30`
    const scheduledISO = new Date(scheduledLocal).toISOString()
    apiMock.preflightTest.mockImplementation((payload: { intent?: string }) => Promise.resolve(payload.intent === 'scheduled'
      ? {
          decision: 'schedule',
          start_now_allowed: false,
          schedule_allowed: true,
          queue_allowed: false,
          candidate_window: {
            start_at: scheduledISO,
            end_at: new Date(Date.parse(scheduledISO) + 30 * 60_000).toISOString(),
            duration_seconds: 1800,
          },
          blocking_conflicts: [],
          warnings: [],
        }
      : {
          decision: 'start_now',
          start_now_allowed: true,
          schedule_allowed: false,
          queue_allowed: false,
          candidate_window: {
            start_at: '2026-05-12T20:00:00Z',
            end_at: '2026-05-12T20:10:00Z',
            duration_seconds: 600,
          },
          blocking_conflicts: [],
          warnings: [],
        }))

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={selectTest}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()
    await flushDebouncedPreflight()
    const scheduledInput = container.querySelector('input[type="datetime-local"]') as HTMLInputElement | null
    expect(scheduledInput).toBeTruthy()

    await act(async () => {
      if (scheduledInput) setInputValue(scheduledInput, scheduledLocal)
    })
    await flushDebouncedPreflight()

    expect(container.textContent).toContain('Scheduled window clear')
    const scheduleButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Schedule run')
    expect((scheduleButton as HTMLButtonElement | undefined)?.disabled).toBe(false)

    await act(async () => {
      scheduleButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.preflightTest).toHaveBeenCalledWith(expect.objectContaining({
      intent: 'scheduled',
      scheduled_start_at: scheduledISO,
    }))
    expect(apiMock.createTest).toHaveBeenCalledWith(expect.objectContaining({
      scenario_id: 'scenario-1',
      scheduled_start_at: scheduledISO,
    }))
    expect(apiMock.startTest).not.toHaveBeenCalled()
    expect(selectTest).toHaveBeenCalledWith('test-1')
  })

  it('reports a scheduled start in the past instead of checking it', async () => {
    apiMock.preflightTest.mockResolvedValue({ decision: 'start_now', start_now_allowed: true, schedule_allowed: true, queue_allowed: false, candidate_window: { start_at: '2026-01-01T10:00:00Z', end_at: '2026-01-01T10:06:00Z', duration_seconds: 360 }, blocking_conflicts: [], warnings: [] })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()
    await flushDebouncedPreflight()
    apiMock.preflightTest.mockClear()
    const scheduledInput = container.querySelector('input[type="datetime-local"]') as HTMLInputElement
    await act(async () => setInputValue(scheduledInput, '2020-01-01T10:00'))
    await flushDebouncedPreflight()
    expect(container.querySelector('#new-test-scheduled-start-error')?.textContent).toContain('already passed')
    expect(scheduledInput.getAttribute('aria-invalid')).toBe('true')
    expect(container.textContent).not.toContain('Scheduled window clear')
    expect(apiMock.preflightTest).not.toHaveBeenCalledWith(expect.objectContaining({ intent: 'scheduled' }))
  })

  it('disables run and schedule mutations when effective RBAC denies test management', async () => {
    const listELKConnections = vi.fn().mockResolvedValue({ connections: [] })
    Object.assign(apiMock, { listELKConnections })
    onTestFinished(() => { delete (apiMock as Record<string, unknown>).listELKConnections })
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'tests_and_scenarios',
          name: 'Tests and Scenarios',
          description: 'Scenario definitions and runs.',
          operations: [
            { id: 'view_tests', label: 'View tests', allowed: true, grant_source: 'project' },
            { id: 'manage_tests', label: 'Manage tests', allowed: false },
          ],
        },
      ],
    })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })

    await flushPromises()

    await flushDebouncedPreflight()
    const startNowButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start') as HTMLButtonElement | undefined
    const scheduleButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Schedule run') as HTMLButtonElement | undefined
    expect(startNowButton?.disabled).toBe(true)
    expect(scheduleButton?.disabled).toBe(true)
    expect(container.textContent).toContain('Current session can view scenarios but cannot create runs or schedules for this project.')
    expect(container.querySelector('[role="alert"]')?.classList.contains('page-error-banner')).toBe(true)
    // Nothing the controller would refuse this role is asked for.
    expect(apiMock.estimateTest).not.toHaveBeenCalled()
    expect(apiMock.preflightTest).not.toHaveBeenCalled()
    expect(listELKConnections).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Not checked: your role cannot start runs in this project')

    const schedulesButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Schedules')
    expect(schedulesButton).toBeTruthy()
    await act(async () => {
      schedulesButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const saveScheduleButton = Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Create schedule') as HTMLButtonElement | undefined
    expect(saveScheduleButton?.disabled).toBe(true)
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(apiMock.createScenarioSchedule).not.toHaveBeenCalled()
  })

  it('does not show an RBAC denial while project access is still loading', async () => {
    apiMock.getAuthEffectiveAccess.mockImplementation(() => new Promise(() => {}))

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
      await Promise.resolve()
    })

    expect(apiMock.getAuthEffectiveAccess).toHaveBeenCalled()
    expect(container.textContent).not.toContain('Current session can view scenarios but cannot create runs or schedules for this project.')
  })

  it('shows a retryable access error instead of misreporting an RBAC denial', async () => {
    apiMock.getAuthEffectiveAccess
      .mockRejectedValueOnce(new Error('access service unavailable'))
      .mockResolvedValueOnce({
        enabled: true,
        authenticated: true,
        project_id: 'project-1',
        resources: [{
          id: 'tests_and_scenarios',
          name: 'Tests and Scenarios',
          description: 'Scenario definitions and runs.',
          operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: true, grant_source: 'project' }],
        }],
      })

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    expect(container.textContent).toContain('access service unavailable')
    expect(container.textContent).not.toContain('Current session can view scenarios but cannot create runs or schedules for this project.')
    const retry = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Retry permissions')
    expect(retry).toBeTruthy()

    await act(async () => retry?.click())
    await flushPromises()
    expect(apiMock.getAuthEffectiveAccess).toHaveBeenCalledTimes(2)
    expect(container.textContent).not.toContain('access service unavailable')
  })

  it('waits for a project scope and ignores scenarios returned from the previous project', async () => {
    let resolveProjectOne: ((value: { scenarios: Array<Record<string, unknown>> }) => void) | undefined
    apiMock.listScenarios
      .mockImplementationOnce(() => new Promise(resolve => { resolveProjectOne = resolve }))
      .mockResolvedValueOnce({
        scenarios: [{
          id: 'scenario-project-2',
          name: 'Project Two Scenario',
          duration: '5m',
          scenario_mode: 'vuser_driven',
          scripts: [],
          script_count: 0,
          created_at: '',
          updated_at: '',
          associated_releases: [],
        }],
      })

    const renderPage = () => root.render(
      <NewTestPage
        activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
        activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
        releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
        onSelectTest={vi.fn()}
        onCreateRelease={vi.fn().mockResolvedValue(null)}
      />,
    )

    await act(async () => {
      renderPage()
      await Promise.resolve()
    })
    expect(apiMock.listScenarios).toHaveBeenCalledWith('project-1', 'all')

    projectMock.activeProject = { id: 'project-2', name: 'Project Two', created_at: '', updated_at: '' }
    await act(async () => {
      renderPage()
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(apiMock.listScenarios).toHaveBeenCalledWith('project-2', 'all')
    expect(container.textContent).toContain('Project Two Scenario')

    await act(async () => {
      resolveProjectOne?.({ scenarios: [{
        id: 'scenario-project-1',
        name: 'Stale Project One Scenario',
        duration: '5m',
        scenario_mode: 'vuser_driven',
        scripts: [],
        script_count: 0,
        created_at: '',
        updated_at: '',
        associated_releases: [],
      }] })
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(container.textContent).toContain('Project Two Scenario')
    expect(container.textContent).not.toContain('Stale Project One Scenario')
  })

  it('does not issue project-scoped requests before a project is resolved', async () => {
    projectMock.activeProject = null

    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
      await Promise.resolve()
    })

    expect(apiMock.listScenarios).not.toHaveBeenCalled()
    expect(apiMock.listTimeslots).not.toHaveBeenCalled()
    expect(apiMock.getAuthEffectiveAccess).not.toHaveBeenCalled()
    expect(container.textContent).not.toContain('Current session can view scenarios but cannot create runs or schedules for this project.')
  })

  it('traps focus in the run-default dialog, closes on Escape, and restores its opener', async () => {
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    const runtimeDefaultsToggle = container.querySelector<HTMLElement>('.new-test-runtime-defaults summary')
    await act(async () => runtimeDefaultsToggle?.click())
    const opener = Array.from(container.querySelectorAll<HTMLButtonElement>('button.new-test-default-card'))
      .find(button => button.textContent?.includes('Log level'))
    expect(opener).toBeDefined()
    opener?.focus()
    await act(async () => {
      opener?.click()
    })
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })

    const dialog = container.querySelector<HTMLElement>('.run-default-modal')
    expect(dialog?.getAttribute('aria-labelledby')).toBe('new-test-run-default-dialog-title')
    expect(dialog?.contains(document.activeElement)).toBe(true)
    const focusable = Array.from(dialog?.querySelectorAll<HTMLButtonElement>('button:not([disabled])') || [])
    focusable[focusable.length - 1]?.focus()
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }))
    })
    expect(document.activeElement).toBe(focusable[0])

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(container.querySelector('.run-default-modal')).toBeNull()
    expect(document.activeElement).toBe(opener)
  })

  it('programmatically labels run setup and repeated schedule-window controls', async () => {
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />,
      )
    })
    await flushPromises()

    expect(container.querySelector('[aria-labelledby="new-test-run-name-label"]')).toBeInstanceOf(HTMLInputElement)
    expect(container.querySelector('[aria-labelledby="new-test-release-label"]')).toBeInstanceOf(HTMLSelectElement)
    // Each scenario row is chosen with a real button, named by its visible
    // text, that carries the current choice.
    const selectedRow = container.querySelector<HTMLTableRowElement>('.new-test-scenario-table-row.selected')!
    const rowToggle = selectedRow.querySelector<HTMLButtonElement>('button.new-test-row-toggle')!
    expect(rowToggle.getAttribute('aria-current')).toBe('true')
    expect(rowToggle.hasAttribute('aria-label')).toBe(false)
    expect(rowToggle.hasAttribute('aria-expanded')).toBe(false)

    const schedulesButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Schedules')
    await act(async () => schedulesButton?.click())

    expect(container.querySelector('[aria-labelledby="schedule-scenario-label"]')).toBeInstanceOf(HTMLSelectElement)
    expect(container.querySelector('[aria-labelledby="schedule-name-label"]')).toBeInstanceOf(HTMLInputElement)
    const scheduleTimezone = container.querySelector<HTMLInputElement>('#schedule-timezone-input')!
    expect(scheduleTimezone).toBeInstanceOf(HTMLInputElement)
    expect(scheduleTimezone.getAttribute('list')).toBeNull()
    await act(async () => { scheduleTimezone.focus() })
    expect(scheduleTimezone.getAttribute('list')).toBeTruthy()
    expect(container.querySelector('[aria-labelledby="schedule-release-label"]')).toBeInstanceOf(HTMLSelectElement)

    const addWindowButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === '+ Add window')
    await act(async () => addWindowButton?.click())
    expect(container.querySelector('[aria-label="Blackout window 1 name"]')).toBeInstanceOf(HTMLInputElement)
    expect(container.querySelector('[aria-label="Blackout window 1 start time"]')).toBeInstanceOf(HTMLInputElement)
    expect(container.querySelector('[aria-label="Blackout window 1 end time"]')).toBeInstanceOf(HTMLInputElement)
    expect(container.querySelector('[aria-label="Blackout window 1 days of week"]')).not.toBeNull()
    // Each entry is "a blackout window", never "blackout windows window".
    expect(container.querySelector('[aria-label="Add blackout window"]')).toBeInstanceOf(HTMLButtonElement)
    expect(container.innerHTML).not.toContain('windows window')
  })
  async function renderAuditPage(extra?: ReactNode) {
    await act(async () => root.render(<NavigationGuardProvider><NewTestPage
      activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
      activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
      releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
      onSelectTest={vi.fn()} onCreateRelease={vi.fn().mockResolvedValue(null)}
    />{extra}</NavigationGuardProvider>))
    await flushPromises()
  }
  const auditButton = (name: string) => Array.from(document.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === name)

  const metricSlaRule = { source_id: 'elastic', metric: 'interval_count', unit: 'count', statistic: 'sum', comparator: 'lte', threshold: 100, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0, dimensions: { host: 'inherited' } }
  const withScenarioGoals = async (goalConfig: Record<string, unknown>, project?: string) => {
    const catalog = project ? await apiMock.listScenarios(project) : await apiMock.listScenarios()
    apiMock.listScenarios.mockResolvedValue({ ...catalog, scenarios: catalog.scenarios.map((scenario: Record<string, unknown>) => ({ ...scenario, goal_config: goalConfig })) })
  }
  const metricSlaInput = (label: string) => container.querySelector<HTMLInputElement>(`[aria-label="${label}"]`)

  it('retains an unfinished metric SLA across schedule views and discards back to the scenario layer', async () => {
    await withScenarioGoals({ monitor_rules: [metricSlaRule] }, 'project-1')
    const left = vi.fn()
    function LeaveRunSetup() { const { runGuarded } = useNavigationGuardRunner(); return <button type="button" onClick={() => runGuarded(left)}>Leave Run setup</button> }
    await renderAuditPage(<LeaveRunSetup />)
    // The scenario's provider-pinned SLA shows its filter as a name and a value, not as JSON.
    expect(container.querySelector('fieldset[aria-label="Provider-pinned metric SLAs"]')).not.toBeNull()
    expect(metricSlaInput('Pinned SLA 1 filter 1 name')?.value).toBe('host')
    expect(metricSlaInput('Pinned SLA 1 filter 1 value')?.value).toBe('inherited')
    expect(container.querySelector('[aria-label="Criterion 1 entity dimensions"]')).toBeNull()
    await act(async () => auditButton('Add metric SLA')?.click())
    await act(async () => setInputValue(metricSlaInput('Metric SLA 1 limit (ms)')!, ''))
    await act(async () => auditButton('Schedules')?.click())
    expect(metricSlaInput('Metric SLA 1 limit (ms)')!.closest('[hidden]')).not.toBeNull()
    await act(async () => auditButton('Run setup')?.click())
    expect(metricSlaInput('Metric SLA 1 limit (ms)')!.value).toBe('')
    await act(async () => auditButton('Save draft')?.click())
    expect(readNewTestDraft('project-1', 'app-1')).toBeNull()
    expect(container.textContent).toContain('Metric SLA 1: enter a limit.')
    await act(async () => auditButton('Leave Run setup')?.click())
    expect(left).not.toHaveBeenCalled()
    await act(async () => auditButton('Discard changes')?.click())
    expect(left).toHaveBeenCalledOnce()
    expect(metricSlaInput('Metric SLA 1 limit (ms)')).toBeNull()
    expect(metricSlaInput('Pinned SLA 1 filter 1 value')?.value).toBe('inherited')
  })

  it('sends no goal config for a run that leaves the metric SLA layer untouched', async () => {
    await withScenarioGoals({ p95_latency_ms: 900, monitor_rules: [metricSlaRule], metric_slas: { overrides: { 'route-latency': { disabled: true } } } }, 'project-1')
    await renderAuditPage()
    await flushDebouncedPreflight()
    const hold = () => Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')
    await act(async () => { hold()?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    // Untouched: the run inherits the scenario's goal config, so the request carries none.
    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    expect(apiMock.createTest.mock.calls[0][0]).not.toHaveProperty('goal_config')
  })

  it('carries a changed metric SLA layer and the provider-pinned SLAs in the launch payload', async () => {
    await withScenarioGoals({ p95_latency_ms: 900, monitor_rules: [metricSlaRule], metric_slas: { overrides: { 'route-latency': { disabled: true } } } }, 'project-1')
    await renderAuditPage()
    await act(async () => auditButton('Add metric SLA')?.click())
    expect(container.querySelector('details.new-test-monitoring > summary small')?.textContent).toContain('3 metric SLAs')
    expect(auditButton('Reset to scenario settings')).toBeTruthy()
    await flushDebouncedPreflight()
    await act(async () => { Array.from(container.querySelectorAll('button')).find(element => element.textContent === 'Hold for manual start')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    const goalConfig = apiMock.createTest.mock.calls[0][0].goal_config
    // A whole-layer replacement beside the scenario's other goals.
    expect(goalConfig.p95_latency_ms).toBe(900)
    expect(goalConfig.monitor_rules).toEqual([metricSlaRule])
    expect(goalConfig.metric_slas.overrides).toEqual({ 'route-latency': { disabled: true } })
    expect(goalConfig.metric_slas.additional).toEqual([expect.objectContaining({ family: 'network_latency', metric: 'latency_ms', unit: 'ms', threshold: 100, enabled: true, id: expect.stringMatching(/^sla-[0-9a-f]{12}$/) })])
  })

  it('returns to the scenario layer with Reset to scenario settings', async () => {
    await withScenarioGoals({ monitor_rules: [metricSlaRule] }, 'project-1')
    await renderAuditPage()
    const summary = () => container.querySelector('details.new-test-monitoring > summary small')?.textContent
    expect(summary()).toContain('1 metric SLA')
    await act(async () => auditButton('Add metric SLA')?.click())
    expect(summary()).toContain('2 metric SLAs')
    await act(async () => auditButton('Reset to scenario settings')?.click())
    expect(summary()).toContain('1 metric SLA')
    expect(summary()).not.toContain('2 metric SLAs')
    expect(auditButton('Reset to scenario settings')).toBeUndefined()
    expect(metricSlaInput('Metric SLA 1 limit (ms)')).toBeNull()
  })

  it('restores the run metric SLA layer from a draft, including one saved with monitor rules only', async () => {
    await withScenarioGoals({ monitor_rules: [metricSlaRule], metric_slas: { overrides: { 'route-latency': { disabled: true } } } }, 'project-1')
    await renderAuditPage()
    await act(async () => auditButton('Add metric SLA')?.click())
    await act(async () => auditButton('Save draft')?.click())
    const saved = readNewTestDraft('project-1', 'app-1')!
    expect(saved.metricSlaDraft?.metric_slas?.additional).toHaveLength(1)
    expect(saved.metricSlaDraft?.monitor_rules).toEqual([metricSlaRule])
    expect(saved).not.toHaveProperty('monitorRules')

    await act(async () => root.render(null))
    await renderAuditPage()
    await act(async () => auditButton('Restore saved draft')?.click())
    await flushPromises()
    expect(metricSlaInput('Metric SLA 1 limit (ms)')?.value).toBe('100')

    // A draft from before metric SLAs: only the run's monitor rules. The scenario's own layer stays.
    const legacyRule = { ...metricSlaRule, dimensions: { host: 'from-draft' } }
    window.sessionStorage.setItem('apexload.newTest.draft.v1.project-1.app-1', JSON.stringify({ ...saved, metricSlaDraft: undefined, monitorRules: [legacyRule] }))
    await act(async () => root.render(null))
    await renderAuditPage()
    await act(async () => auditButton('Restore saved draft')?.click())
    await flushPromises()
    expect(metricSlaInput('Pinned SLA 1 filter 1 value')?.value).toBe('from-draft')
    expect(metricSlaInput('Metric SLA 1 limit (ms)')).toBeNull()
    await act(async () => auditButton('Save draft')?.click())
    expect(readNewTestDraft('project-1', 'app-1')?.metricSlaDraft).toEqual({ metric_slas: { overrides: { 'route-latency': { disabled: true } } }, monitor_rules: [legacyRule] })
  })

  it('keeps the selected scenario identity visible when filtering excludes its row', async () => {
    await renderAuditPage()
    const search = container.querySelector<HTMLInputElement>('input[type="search"]')!
    await act(async () => setInputValue(search, 'No matching scenario'))
    expect(container.querySelectorAll('.new-test-scenario-table-row')).toHaveLength(0)
    expect(container.querySelector('[aria-label="Selected scenario"]')?.textContent).toContain('scenario-1')
    expect(container.querySelector('.new-test-launch-card')?.textContent).toContain('scenario-1')
    // Keeping the scenario the page picked folds the list away and shows its groups.
    await act(async () => auditButton('Keep this scenario')?.click())
    expect(container.querySelector('.new-test-scenario-table')).toBeNull()
    expect(container.querySelector('[aria-label="Selected scenario"] .new-test-script-table')).not.toBeNull()
    await act(async () => auditButton('Change scenario')?.click())
    expect(document.activeElement).toBe(container.querySelector('input[type="search"]'))
  })

  it('restores a saved run draft after unmount without executing or modifying a schedule', async () => {
    await renderAuditPage()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')!, 'Saved draft run'))
    await act(async () => auditButton('Save draft')?.click())
    expect(readNewTestDraft('project-1', 'app-1')?.runName).toBe('Saved draft run')
    const catalog = await apiMock.listScenarios('project-1')
    let finishCatalog!: (value: unknown) => void
    apiMock.listScenarios.mockReturnValue(new Promise(resolve => { finishCatalog = resolve }))
    await act(async () => root.render(null))
    await renderAuditPage()
    expect(auditButton('Restore saved draft')?.disabled).toBe(true)
    expect(container.textContent).toContain('The scenario list must load')
    await act(async () => { finishCatalog(catalog) })
    expect(auditButton('Restore saved draft')?.disabled).toBe(false)
    await act(async () => auditButton('Restore saved draft')?.click())
    await flushPromises()
    expect(container.querySelector<HTMLInputElement>('[aria-labelledby="new-test-run-name-label"]')?.value).toBe('Saved draft run')
    expect(apiMock.createTest).not.toHaveBeenCalled()
    expect(apiMock.startTest).not.toHaveBeenCalled()
    expect(apiMock.createScenarioSchedule).not.toHaveBeenCalled()
  })

  it('refuses to save a run draft holding a typed credential and says which one', async () => {
    await renderAuditPage()
    await act(async () => auditButton('Save draft')?.click())
    const saved = readNewTestDraft('project-1', 'app-1')!
    // A draft holding a typed default header (as an earlier version wrote it).
    const typed = { ...saved, runDefaultOverrides: { ...saved.runDefaultOverrides, runtime_settings: { ...saved.runDefaultOverrides.runtime_settings, http: { default_headers: { 'X-Api-Key': 'typed-key' } } } } }
    window.sessionStorage.setItem('apexload.newTest.draft.v1.project-1.app-1', JSON.stringify(typed))
    await act(async () => root.render(null))
    await renderAuditPage()
    await act(async () => auditButton('Restore saved draft')?.click())
    await flushPromises()
    window.sessionStorage.clear()
    await act(async () => auditButton('Save draft')?.click())
    expect(container.textContent).toContain('http.default_headers.X-Api-Key (run defaults)')
    expect(JSON.stringify(Object.values(window.sessionStorage))).not.toContain('typed-key')
  })

  it('keeps a missing saved reservation bound and applies current policies when restoring a new schedule draft', async () => {
    await renderAuditPage()
    await act(async () => auditButton('Save draft')?.click())
    const saved = readNewTestDraft('project-1', 'app-1')!
    saveNewTestDraft({ ...saved, selectedTimeslotId: 'missing-reservation' })
    await act(async () => root.render(null))
    apiMock.getSystemSettings.mockResolvedValue({ schedule_defaults: { approval_policy: 'manual_review', missed_run_policy: 'skip' } })
    await renderAuditPage()
    await act(async () => auditButton('Restore saved draft')?.click())
    await flushPromises()
    expect(container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-timeslot-label"]')?.value).toBe('missing-reservation')
    expect(auditButton('Start now')?.disabled).toBe(true)
    expect(container.textContent).toContain('saved capacity reservation is unavailable')
    await act(async () => auditButton('Schedules')?.click())
    expect(container.querySelector('[aria-label="Effective schedule policies"]')?.textContent).toContain('manual review')
    expect(apiMock.createTest).not.toHaveBeenCalled()
  })

  it('explains empty required schedule fields instead of only disabling save', async () => {
    await renderAuditPage()
    await act(async () => auditButton('Schedules')?.click())
    await act(async () => {
      setInputValue(container.querySelector<HTMLInputElement>('[aria-labelledby="schedule-name-label"]')!, '')
      setInputValue(container.querySelector<HTMLInputElement>('[aria-label="Raw cron expression"]')!, '')
    })
    expect(auditButton('Create schedule')?.disabled).toBe(true)
    expect(container.querySelector('#new-test-schedule-name-error')?.textContent).toBe('Enter a schedule name.')
    expect(container.querySelector('#new-test-cron-error')?.textContent).toContain('Enter a schedule frequency')
    expect(container.querySelector('[aria-labelledby="schedule-name-label"]')?.getAttribute('aria-invalid')).toBe('true')
    expect(apiMock.createScenarioSchedule).not.toHaveBeenCalled()
  })

  it('blocks invalid cron and hides stale occurrences while the new preview is pending', async () => {
    await renderAuditPage()
    await act(async () => auditButton('Schedules')?.click())
    await flushDebouncedPreflight()
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-release-label"]')!, 'release-1'))
    expect(auditButton('Create schedule')?.disabled).toBe(false)
    apiMock.previewScenarioSchedule.mockRejectedValueOnce(new Error('Invalid cron expression'))
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('[aria-label="Raw cron expression"]')!, 'invalid'))
    expect(auditButton('Create schedule')?.disabled).toBe(true)
    expect(container.querySelector('.cron-next-runs')).toBeNull()
    expect(container.textContent).toContain('Refreshing next runs')
    await flushDebouncedPreflight()
    expect(container.querySelector('[aria-label="Raw cron expression"]')?.getAttribute('aria-invalid')).toBe('true')
    expect(auditButton('Create schedule')?.disabled).toBe(true)
    await act(async () => auditButton('Create schedule')?.click())
    expect(apiMock.createScenarioSchedule).not.toHaveBeenCalled()
  })

  it('does not claim that fallback schedule policies are verified after a settings failure', async () => {
    apiMock.getSystemSettings.mockRejectedValue(new Error('Settings unavailable'))
    await renderAuditPage()
    await act(async () => auditButton('Schedules')?.click())
    await flushDebouncedPreflight()
    expect(auditButton('Create schedule')?.disabled).toBe(true)
    expect(container.textContent).toContain('Scheduling defaults could not be loaded')
    apiMock.getSystemSettings.mockResolvedValue({ schedule_defaults: { approval_policy: 'manual_review', missed_run_policy: 'skip' } })
    await act(async () => auditButton('Retry scheduling defaults')?.click())
    await flushPromises()
    expect(container.querySelector('[aria-label="Effective schedule policies"]')?.textContent).toContain('manual review')
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-release-label"]')!, 'release-1'))
    expect(auditButton('Create schedule')?.disabled).toBe(false)
  })

  it('reviews nested assertions, safe target origins, missing SLAs and unknown monitoring coverage', async () => {
    apiMock.getScript.mockResolvedValue({ script: { config: { base_url: 'https://private:secret@example.com/hidden?key=hidden' }, actions: [{ type: 'if', steps: [{ type: 'http', url: '/orders', assertions: [{ type: 'status', expected: 200 }] }] }] } })
    await renderAuditPage()
    await flushPromises()
    const review = container.querySelector('[aria-label="Run readiness review"]')!
    expect(review.textContent).toContain('https://example.com')
    expect(review.textContent).not.toContain('private:secret')
    expect(review.textContent).not.toContain('?key=hidden')
    expect(review.textContent).toContain('1 script assertions configured')
    expect(review.textContent).toContain('No group response-time SLA configured')
    expect(review.textContent).toContain('Target monitoring coverage is not verified')
    // New Test shows the review once, folded to a one-line summary.
    expect(review.tagName).toBe('DETAILS')
    expect((review as HTMLDetailsElement).open).toBe(false)
    expect(review.querySelector('summary')?.textContent).toBe('Run readiness1 script · no response-time SLA')
    expect(Array.from(review.querySelectorAll('h3')).map(heading => heading.textContent)).toEqual([
      'Response-time acceptance',
      'Data requirements',
      'Monitoring',
    ])
    expect(review.querySelectorAll('h4, h5')).toHaveLength(0)
  })

  it('folds capture options under Monitoring for this run and keeps archive and history in More', async () => {
    const initial = await apiMock.listScenarios()
    await act(async () => root.render(<NavigationGuardProvider><NewTestPage
      activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
      activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
      releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
      initialScenarioId={initial.scenarios[0].id}
      onSelectTest={vi.fn()} onCreateRelease={vi.fn().mockResolvedValue(null)}
    /></NavigationGuardProvider>))
    await flushPromises()
    const monitoring = container.querySelector<HTMLDetailsElement>('details.new-test-monitoring')!
    expect(monitoring.open).toBe(false)
    expect(monitoring.querySelector('summary')?.textContent).toBe('Monitoring for this runNone for this run')
    expect(monitoring.querySelector('[aria-labelledby="new-test-elk-label"]')).not.toBeNull()

    // The scenario card leads with the scenario, not with Archive or history.
    const card = container.querySelector('[aria-label="Selected scenario"]')!
    const header = card.querySelector('.new-test-selected-header')!
    expect(Array.from(header.querySelectorAll(':scope button')).filter(button => !button.closest('.ux-row-actions-menu')).map(button => button.textContent)).toEqual(['Change scenario', 'More'])
    expect(card.querySelector('.object-activity-attribution')).toBeNull()
    expect(card.textContent).not.toContain('Created by')
    const menu = card.querySelector('.ux-row-actions-menu')!
    expect(Array.from(menu.querySelectorAll('button')).map(button => button.textContent)).toEqual(['History', 'Archive'])
    await act(async () => (menu.querySelector('button') as HTMLButtonElement).click())
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(`History · ${initial.scenarios[0].name}`)
  })

  it('follows a changed workspace release without leaving unsaved changes', async () => {
    const releases = [{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }, { id: 'release-2', name: 'PI30', application_id: 'app-1', created_at: '', updated_at: '' }]
    apiMock.listReleases.mockResolvedValue({ releases })
    const left = vi.fn()
    function LeaveRunSetup() { const { runGuarded } = useNavigationGuardRunner(); return <button type="button" onClick={() => runGuarded(left)}>Leave Run setup</button> }
    const renderWith = (activeRelease: typeof releases[number]) => root.render(<NavigationGuardProvider><NewTestPage
      activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
      activeRelease={activeRelease} releases={releases} initialScenarioId="scenario-1"
      onSelectTest={vi.fn()} onCreateRelease={vi.fn().mockResolvedValue(null)}
    /><LeaveRunSetup /></NavigationGuardProvider>)
    await act(async () => renderWith(releases[0]))
    await flushPromises()
    const release = container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')!
    expect(release.value).toBe('release-1')

    // The workspace moves to another release: the untouched run and schedule
    // follow it, and nothing is left for the user to save or discard.
    await act(async () => renderWith(releases[1]))
    await flushPromises()
    expect(release.value).toBe('release-2')
    await act(async () => auditButton('Schedules')?.click())
    expect(container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-release-label"]')?.value).toBe('release-2')
    await act(async () => auditButton('Leave Run setup')?.click())
    expect(left).toHaveBeenCalledOnce()
  })

  it('waits for script assignments before starting at the workspace release', async () => {
    let resolveScripts!: (value: { scripts: unknown[] }) => void
    apiMock.listScripts.mockImplementation(() => new Promise(resolve => { resolveScripts = resolve }))
    await renderAuditPage()
    const release = container.querySelector<HTMLSelectElement>('[aria-labelledby="new-test-release-label"]')!
    // Which releases the scenario's scripts are assigned to is not known yet,
    // so no release is offered that might be withdrawn.
    expect(release.value).toBe('')
    await act(async () => resolveScripts({ scripts: [{ id: 'script-1', name: 'Checkout Script', project_id: 'project-1', library_assignment: { application: { id: 'app-1', name: 'ACC' }, releases: [{ id: 'release-2', name: 'PI30', application_id: 'app-1' }], revision: 1 } }] }))
    await flushPromises()
    // Assigned to another release of the application: the user chooses.
    expect(release.value).toBe('')
  })

  it('flags a stored schedule whose release an application change cleared', async () => {
    apiMock.listApplications.mockResolvedValue({ applications: [{ id: 'app-1', name: 'ACC', project_id: 'project-1' }, { id: 'app-2', name: 'Other App', project_id: 'project-1' }] })
    apiMock.listScenarioSchedules.mockResolvedValue({ schedules: [{ ...scheduleWithDistinctWindowTimezones(), release_id: 'release-1' }], count: 1 })
    const left = vi.fn()
    function LeaveRunSetup() { const { runGuarded } = useNavigationGuardRunner(); return <button type="button" onClick={() => runGuarded(left)}>Leave Run setup</button> }
    await renderAuditPage(<LeaveRunSetup />)
    await act(async () => auditButton('Schedules')?.click())
    await flushPromises()
    await act(async () => auditButton('Edit')?.click())
    const scheduleRelease = () => container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-release-label"]')!
    expect(scheduleRelease().value).toBe('release-1')

    await act(async () => auditButton('Run setup')?.click())
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-label="Launch application"]')!, 'app-2'))
    await flushPromises()
    await act(async () => auditButton('Schedules')?.click())
    expect(scheduleRelease().value).toBe('')
    // The schedule lost its release: the user saves or discards that, it is
    // not dropped silently.
    await act(async () => auditButton('Leave Run setup')?.click())
    expect(left).not.toHaveBeenCalled()
    expect(auditButton('Discard changes')).toBeTruthy()
  })

  it('opens monitoring from its launch blocker even after the user folded it', async () => {
    await withScenarioGoals({ monitor_rules: [metricSlaRule] })
    await renderAuditPage()
    const monitoring = container.querySelector<HTMLDetailsElement>('details.new-test-monitoring')!
    expect(monitoring.open).toBe(false)
    expect(monitoring.querySelector('summary')?.textContent).toBe('Monitoring for this run1 metric SLA')

    // A metric SLA that needs fixing opens the section and says so.
    await act(async () => auditButton('Add metric SLA')?.click())
    await act(async () => setInputValue(metricSlaInput('Metric SLA 1 limit (ms)')!, ''))
    expect(monitoring.open).toBe(true)
    expect(monitoring.querySelector('summary small')?.textContent).toBe('Needs review')

    // Folded by the user, it opens again from the blocker that names it.
    await act(async () => monitoring.querySelector('summary')!.click())
    expect(monitoring.open).toBe(false)
    const blocker = Array.from(container.querySelectorAll<HTMLButtonElement>('#new-test-launch-blockers button')).find(button => button.textContent === 'Fix the metric SLAs')
    expect(blocker).toBeTruthy()
    await act(async () => blocker!.click())
    expect(monitoring.open).toBe(true)
    expect(document.activeElement).toBe(monitoring.querySelector('summary'))
  })

  it('counts the scenario monitor bindings a run inherits in the monitoring summary', async () => {
    const respond = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input instanceof Request ? input.url : input)
      if (url.includes('/monitor-bindings')) return respond({ sources: [{ source_id: 'elastic', required: false }, { source_id: 'dynatrace', required: true }] })
      // Bindings are read only while run monitoring is on.
      if (url.includes('/analysis/capabilities')) return respond({ monitoring_enabled: true })
      if (url.includes('/monitor-sources')) return respond([])
      return new Response('{}', { status: 404, headers: { 'Content-Type': 'application/json' } })
    }))
    onTestFinished(() => { vi.unstubAllGlobals() })
    await renderAuditPage()
    await flushPromises()
    expect(container.querySelector('details.new-test-monitoring > summary small')?.textContent).toBe('2 monitor bindings from the scenario')
  })

  it('pins and clears browser and journey policy revisions on recurring scenario schedules', async () => {
    const respond = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input instanceof Request ? input.url : input)
      if (url.includes('/api/v1/analysis/policies') && url.includes('kind=browser_policy')) {
        return respond([{ id: 'browser-policy-1', project_id: 'project-1', kind: 'browser_policy', name: 'Core Web Vitals', revision: 2, deleted: false }])
      }
      if (url.includes('/api/v1/analysis/policies') && url.includes('kind=journey_policy')) {
        return respond([{ id: 'journey-policy-1', project_id: 'project-1', kind: 'journey_policy', name: 'Checkout Funnel', revision: 1, deleted: false }])
      }
      return new Response('{}', { status: 404, headers: { 'Content-Type': 'application/json' } })
    }))
    onTestFinished(() => { vi.unstubAllGlobals() })
    apiMock.listScenarioSchedules.mockResolvedValue({
      schedules: [{
        ...scheduleWithDistinctWindowTimezones(),
        release_id: 'release-1',
        analysis_policy_selections: {
          browser: { id: 'browser-policy-1', revision: 1 },
          journey: { id: 'journey-policy-1', revision: 1 },
        },
      }],
      count: 1,
    })
    apiMock.updateScenarioSchedule.mockResolvedValue({ id: 'schedule-1' })

    await renderAuditPage()
    await act(async () => auditButton('Schedules')?.click())
    await flushPromises()

    expect(container.querySelectorAll('details.run-policy-selector')).toHaveLength(1)
    expect(container.textContent).toContain('browser policy r1')
    expect(container.textContent).toContain('journey policy r1')

    await act(async () => {
      const details = container.querySelector<HTMLDetailsElement>('details.run-policy-selector')!
      details.open = true
      details.dispatchEvent(new Event('toggle', { bubbles: true }))
    })
    await flushPromises()

    const browserSelect = findControlByLabel<HTMLSelectElement>(container, 'Browser policy', 'select')
      || Array.from(container.querySelectorAll<HTMLSelectElement>('details.run-policy-selector select'))[0]
    await act(async () => setSelectValue(browserSelect, 'browser-policy-1'))
    const revisionInput = container.querySelector<HTMLInputElement>('details.run-policy-selector input[type="number"]')!
    expect(revisionInput.value).toBe('2')
    await act(async () => setInputValue(revisionInput, '1'))
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-labelledby="schedule-release-label"]')!, 'release-1'))
    await flushDebouncedPreflight()

    expect(apiMock.previewScenarioSchedule).toHaveBeenLastCalledWith('scenario-1', expect.objectContaining({
      analysis_policy_selections: { browser: { id: 'browser-policy-1', revision: 1 } },
    }), 5)

    await act(async () => auditButton('Create schedule')?.click())
    await flushPromises()
    expect(apiMock.createScenarioSchedule).toHaveBeenCalledWith('scenario-1', expect.objectContaining({
      analysis_policy_selections: { browser: { id: 'browser-policy-1', revision: 1 } },
    }))

    await act(async () => auditButton('Edit')?.click())
    await flushPromises()
    expect(browserSelect.value).toBe('browser-policy-1')
    const journeySelect = Array.from(container.querySelectorAll<HTMLSelectElement>('details.run-policy-selector select'))[1]
    expect(journeySelect.value).toBe('journey-policy-1')
    await act(async () => {
      setSelectValue(browserSelect, '')
      setSelectValue(journeySelect, '')
    })
    await flushDebouncedPreflight()
    await act(async () => auditButton('Save schedule')?.click())
    await flushPromises()
    expect(apiMock.updateScenarioSchedule).toHaveBeenCalledWith('scenario-1', 'schedule-1', expect.objectContaining({
      analysis_policy_selections: {},
      expected_revision: 4,
    }))
  })

  it('run inputs feed the create request', async () => {
    const catalog = await apiMock.listScenarios('project-1')
    apiMock.listScenarios.mockResolvedValue({
      ...catalog,
      scenarios: catalog.scenarios.map((scenario: Record<string, unknown>) => ({
        ...scenario,
        data_pools: [
          { id: 'bind-1', scenario_id: 'scenario-1', alias: 'users', pool_id: 'pool-old', access_mode: 'read_only', selection_strategy: 'sequential' },
          { id: 'bind-2', scenario_id: 'scenario-1', alias: 'orders', pool_id: 'pool-orders', access_mode: 'read_only', selection_strategy: 'unique' },
        ],
      })),
    })
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [
        { id: 'pool-old', name: 'Old Users', columns: ['email'] },
        { id: 'pool-customers', name: 'Customers', columns: ['email'] },
        { id: 'pool-orders', name: 'Orders', columns: ['id'] },
      ],
      count: 3,
    })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({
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
    } satisfies EffectiveInputsResponse)

    await renderAuditPage()
    const inputsSection = container.querySelector('.new-test-inputs') as HTMLElement
    await act(async () => {
      inputsSection.querySelector<HTMLElement>('summary')?.click()
    })
    await flushPromises()

    await act(async () => {
      inputsSection.querySelector<HTMLButtonElement>('button[aria-label="Edit user"]')?.click()
    })
    await flushPromises()
    const overrideDialog = document.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'stub change')?.click()
    })
    await flushPromises()
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply')?.click()
    })
    await flushPromises()

    await act(async () => {
      inputsSection.querySelector<HTMLButtonElement>('button[aria-label="Override users"]')?.click()
    })
    await flushPromises()
    const poolSelect = Array.from(inputsSection.querySelectorAll('label'))
      .find(label => label.querySelector('span')?.textContent === 'Data pool')
      ?.querySelector('select') as HTMLSelectElement
    await act(async () => {
      setSelectValue(poolSelect, 'pool-customers')
    })
    await selectLaunchRelease()
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 650))
    })
    await flushPromises()

    await act(async () => {
      auditButton('Start now')?.click()
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    const createPayload = apiMock.createTest.mock.calls[0][0] as {
      data_pools?: Array<{ alias: string; pool_id: string }>
      groups?: Array<{ script_id?: string; parameter_overrides?: unknown }>
    }
    // Scenario data bindings are retired: the run sends only its own.
    expect(createPayload.data_pools).toEqual([
      expect.objectContaining({ alias: 'users', pool_id: 'pool-customers' }),
    ])
    expect(createPayload.groups).toEqual([
      expect.objectContaining({
        script_id: 'script-1',
        parameter_overrides: { user: { selection: 'unique' } },
      }),
    ])
  })

  it('a blocking input issue disables launch', async () => {
    const baseResponse: EffectiveInputsResponse = {
      editable: true,
      groups: [
        {
          name: 'Checkout',
          group_index: 0,
          script_id: 'script-1',
          script_name: 'Checkout Script',
          data: [],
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
    apiMock.getScenarioEffectiveInputs.mockImplementation((req: { run?: unknown }) => Promise.resolve(
      req.run
        ? {
            ...baseResponse,
            issues: [{
              severity: 'error',
              code: 'insufficient_values',
              group: 'Checkout',
              parameter: 'user',
              message: 'Unique parameter lacks enough values for this workload',
            }],
          }
        : baseResponse,
    ))

    await renderAuditPage()
    await flushDebouncedPreflight()
    expect(auditButton('Start now')?.disabled).toBe(false)

    const inputsSection = container.querySelector('.new-test-inputs') as HTMLElement
    await act(async () => {
      inputsSection.querySelector<HTMLElement>('summary')?.click()
    })
    await flushPromises()
    await act(async () => {
      inputsSection.querySelector<HTMLButtonElement>('button[aria-label="Edit user"]')?.click()
    })
    await flushPromises()
    const overrideDialog = document.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'stub change')?.click()
    })
    await flushPromises()
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply')?.click()
    })
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 650))
    })
    await flushPromises()

    expect(container.textContent).toContain('Unique parameter lacks enough values for this workload')
    expect(container.textContent).toContain('Fix the run inputs')
    expect(auditButton('Start now')?.disabled).toBe(true)
  })

  it('unchanged inputs send neither data_pools nor parameter_overrides', async () => {
    const catalog = await apiMock.listScenarios('project-1')
    apiMock.listScenarios.mockResolvedValue({
      ...catalog,
      scenarios: catalog.scenarios.map((scenario: Record<string, unknown>) => ({
        ...scenario,
        data_pools: [
          { id: 'bind-1', scenario_id: 'scenario-1', alias: 'orders', pool_id: 'pool-orders', access_mode: 'read_only', selection_strategy: 'unique' },
        ],
      })),
    })

    await renderAuditPage()
    await flushDebouncedPreflight()
    await act(async () => {
      auditButton('Start now')?.click()
    })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    const createPayload = apiMock.createTest.mock.calls[0][0] as Record<string, unknown>
    expect(createPayload.data_pools).toBeUndefined()
    expect(createPayload.groups).toBeUndefined()
  })

  it('keeps scenario group parameter overrides alongside distinct run overrides in readiness preview', async () => {
    const catalog = await apiMock.listScenarios('project-1')
    apiMock.listScenarios.mockResolvedValue({
      ...catalog,
      scenarios: catalog.scenarios.map((scenario: Record<string, unknown>) => ({
        ...scenario,
        scripts: ((scenario.scripts as Array<Record<string, unknown>>) || []).map((group, index) => (
          index === 0 ? { ...group, parameter_overrides: { env: { values: ['staging'] } } } : group
        )),
      })),
    })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({
      editable: true,
      groups: [
        {
          name: 'Checkout',
          group_index: 0,
          script_id: 'script-1',
          script_name: 'Checkout Script',
          data: [],
          parameters: [
            {
              name: 'user',
              script: { name: 'user', type: 'list', values: ['alice', 'bob'], selection: 'sequential' },
              effective: { name: 'user', type: 'list', values: ['alice', 'bob'], selection: 'sequential' },
              overridden_fields: {},
            },
            {
              name: 'env',
              script: { name: 'env', type: 'list', values: ['prod'], selection: 'sequential' },
              effective: { name: 'env', type: 'list', values: ['staging'], selection: 'sequential' },
              overridden_fields: { values: 'scenario' },
            },
          ],
        },
      ],
    })

    await renderAuditPage()
    const inputsSection = container.querySelector('.new-test-inputs') as HTMLElement
    await act(async () => {
      inputsSection.querySelector<HTMLElement>('summary')?.click()
    })
    await flushPromises()
    await act(async () => {
      inputsSection.querySelector<HTMLButtonElement>('button[aria-label="Edit user"]')?.click()
    })
    await flushPromises()
    const overrideDialog = document.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'stub change')?.click()
    })
    await flushPromises()
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply')?.click()
    })
    await flushPromises()

    expect(container.textContent).toContain('2 parameter overrides applied on top of the scripts.')
  })

  it('blocks launch and offers Retry check when validating modified run inputs fails', async () => {
    const baseResponse: EffectiveInputsResponse = {
      editable: true,
      groups: [
        {
          name: 'Checkout',
          group_index: 0,
          script_id: 'script-1',
          script_name: 'Checkout Script',
          data: [],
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
    apiMock.getScenarioEffectiveInputs.mockImplementation((req: { run?: unknown }) => (
      req.run
        ? Promise.reject(new Error('Input check unavailable'))
        : Promise.resolve(baseResponse)
    ))

    await renderAuditPage()
    await selectLaunchRelease()
    await flushDebouncedPreflight()

    const inputsSection = container.querySelector('.new-test-inputs') as HTMLElement
    await act(async () => {
      inputsSection.querySelector<HTMLElement>('summary')?.click()
    })
    await flushPromises()
    await act(async () => {
      inputsSection.querySelector<HTMLButtonElement>('button[aria-label="Edit user"]')?.click()
    })
    await flushPromises()
    const overrideDialog = document.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'stub change')?.click()
    })
    await flushPromises()
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply')?.click()
    })
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 650))
    })
    await flushPromises()

    expect(inputsSection.textContent).toContain('Could not verify run inputs')
    expect(inputsSection.textContent).toContain('Input check unavailable')
    expect(auditButton('Start now')?.disabled).toBe(true)

    apiMock.getScenarioEffectiveInputs.mockResolvedValue(baseResponse)
    await act(async () => {
      auditButton('Retry check')?.click()
    })
    await flushPromises()

    expect(inputsSection.textContent).not.toContain('Could not verify run inputs')
    expect(auditButton('Start now')?.disabled).toBe(false)
  })

  it('promotes Schedules catalog to h2, opens Run inputs from Fix the run inputs, classifies estimateTest 4xx, and skips duplicate effectiveAccess/getScript calls', async () => {
    apiMock.getAuthEffectiveAccess.mockClear()
    apiMock.getScript.mockClear()
    apiMock.getScript.mockResolvedValue({
      id: 'script-1',
      name: 'Checkout Script',
      protocol: 'http',
      version: '1.0.0',
      created_at: '',
      script: {
        name: 'Checkout Script',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://example.com' },
        actions: [],
      },
    })
    const baseResponse: EffectiveInputsResponse = {
      editable: true,
      groups: [{
        name: 'Checkout',
        group_index: 0,
        script_id: 'script-1',
        script_name: 'Checkout Script',
        data: [],
        parameters: [{
          name: 'user',
          script: { name: 'user', type: 'list', values: ['alice', 'bob'], selection: 'sequential' },
          effective: { name: 'user', type: 'list', values: ['alice', 'bob'], selection: 'sequential' },
          overridden_fields: {},
        }],
      }],
    }
    apiMock.getScenarioEffectiveInputs.mockImplementation((req: { run?: unknown }) => (
      req.run
        ? Promise.resolve({ ...baseResponse, issues: [{ severity: 'error', group: 'Checkout', parameter: 'user', message: 'Missing pool rows' }] })
        : Promise.resolve(baseResponse)
    ))

    await act(async () => root.render(
      <NavigationGuardProvider>
        <NewTestPage
          activeApplication={{ id: 'app-1', name: 'ACC', created_at: '', updated_at: '' }}
          activeRelease={{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }}
          releases={[{ id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }]}
          effectiveAccessResources={[{ id: 'authoring', name: 'Authoring', description: '', operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: true }] }]}
          effectiveAccessLoaded
          effectiveAccessError={false}
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn().mockResolvedValue(null)}
        />
      </NavigationGuardProvider>,
    ))
    await flushPromises()

    // Parent effectiveAccess skips redundant getAuthEffectiveAccess calls.
    expect(apiMock.getAuthEffectiveAccess).not.toHaveBeenCalled()

    // Schedule catalog promotes All scenario schedules to h2 without skipping heading levels.
    await act(async () => {
      auditButton('Schedules')?.click()
    })
    await flushPromises()
    const scheduleHeading = Array.from(container.querySelectorAll('h2')).find(h => h.textContent === 'All scenario schedules')
    expect(scheduleHeading).toBeTruthy()
    await act(async () => {
      auditButton('Run setup')?.click()
    })
    await flushPromises()

    // 4xx estimateTest + preflightTest rejection sets validation-rejected copy and lets FormErrorSummary open collapsed Run inputs.
    apiMock.estimateTest.mockRejectedValueOnce(new ApiError('invalid input binding', 422))
    apiMock.preflightTest.mockRejectedValueOnce(new ApiError('invalid input binding', 422))
    await flushDebouncedPreflight()

    expect(container.textContent).toContain('Estimate unavailable. Review scenario configuration, Inputs, and Data bindings.')
    const inputsDetails = container.querySelector<HTMLDetailsElement>('details.new-test-inputs')!
    expect(inputsDetails.open).toBe(false)
    const preflightFixBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('section.ux-form-errors button')).find(btn => (
      btn.textContent?.includes('Launch readiness check rejected')
    ))!
    expect(preflightFixBtn).toBeTruthy()
    await act(async () => { preflightFixBtn.click() })
    expect(inputsDetails.open).toBe(true)

    // ScenarioScriptDetailsProvider deduplicates script-1 fetch across InputsPanel and NewTestReadiness.
    expect(apiMock.getScript.mock.calls.filter(([id]) => id === 'script-1').length).toBeLessThanOrEqual(1)

    // "Fix the run inputs" blocker link also opens collapsed Run inputs when runInputsCheck fails after an override edit.
    await act(async () => { inputsDetails.querySelector<HTMLButtonElement>('button[aria-label="Edit user"]')?.click() })
    await flushPromises()
    const overrideDialog = document.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'stub change')?.click()
    })
    await flushPromises()
    await act(async () => {
      Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply')?.click()
    })
    const groupDetails = inputsDetails.querySelector<HTMLDetailsElement>('details.inputs-group')!
    if (groupDetails.open) {
      await act(async () => {
        groupDetails.open = false
        groupDetails.dispatchEvent(new Event('toggle'))
      })
    }
    inputsDetails.open = false
    await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 650)) })
    await flushPromises()

    const fixInputsBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button.new-test-blocker-link')).find(btn => btn.textContent === 'Fix the run inputs')!
    expect(fixInputsBtn).toBeTruthy()
    expect(inputsDetails.open).toBe(false)
    expect(groupDetails.open).toBe(false)
    await act(async () => { fixInputsBtn.click() })
    expect(inputsDetails.open).toBe(true)
    expect(groupDetails.open).toBe(true)
    const issueButton = inputsDetails.querySelector<HTMLButtonElement>('button[aria-label="Edit user"]')!
    expect(issueButton.getAttribute('data-has-issue')).toBe('true')
    expect(document.activeElement).toBe(issueButton)
  })

  it('omits aria-invalid on disabled live pool select and focuses enabled Alias input from Fix the run inputs', async () => {
    apiMock.getScript.mockResolvedValue({
      id: 'script-1',
      name: 'Checkout Script',
      protocol: 'http',
      version: '1.0.0',
      created_at: '',
      script: {
        name: 'Checkout Script',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://example.com' },
        actions: [
          {
            id: 'a1',
            type: 'http_request',
            params: { method: 'GET', url: 'https://example.com/{{data.orders.email}}' },
          } as never,
        ],
      },
    })
    apiMock.getScenarioEffectiveInputs.mockImplementation((req: { run?: unknown }) => Promise.resolve({
      editable: true,
      groups: [{
        name: 'Checkout',
        group_index: 0,
        script_id: 'script-1',
        script_name: 'Checkout Script',
        data: [],
        parameters: [],
      }],
      ...(req.run ? { issues: [{ severity: 'error', group: 'Checkout', message: 'Check live binding' }] } : {}),
    }))

    await renderAuditPage()
    await selectLaunchRelease()
    await flushDebouncedPreflight()

    const inputsDetails = container.querySelector<HTMLDetailsElement>('details.new-test-inputs')!
    await act(async () => {
      inputsDetails.querySelector<HTMLElement>('summary')?.click()
    })
    await flushPromises()

    const addBindingBtn = Array.from(inputsDetails.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Add data binding')!
    expect(addBindingBtn).toBeTruthy()
    await act(async () => { addBindingBtn.click() })
    await flushPromises()

    const runRadio = inputsDetails.querySelector<HTMLInputElement>('fieldset.scenario-data-table-choice input[type="radio"][value="run"]')!
    expect(runRadio).toBeTruthy()
    await act(async () => { runRadio.click() })

    const aliasInput = findControlByLabel<HTMLInputElement>(inputsDetails, 'Alias', 'input')!
    await act(async () => { setInputValue(aliasInput, 'orders') })
    const seedPolicySelect = findControlByLabel<HTMLSelectElement>(inputsDetails, 'Starting data', 'select')!
    await act(async () => { setSelectValue(seedPolicySelect, 'empty') })
    const strategySelect = findControlByLabel<HTMLSelectElement>(inputsDetails, 'At each iteration', 'select')!
    await act(async () => { setSelectValue(strategySelect, 'manual') })

    await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 650)) })
    await flushPromises()

    const poolSelect = findControlByLabel<HTMLSelectElement>(inputsDetails, 'Data pool', 'select')!
    expect(poolSelect.disabled).toBe(true)
    expect(poolSelect.hasAttribute('aria-invalid')).toBe(false)
    expect(aliasInput.disabled).toBe(false)
    expect(aliasInput.getAttribute('aria-invalid')).toBe('true')

    const fixInputsBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button.new-test-blocker-link')).find(btn => btn.textContent === 'Fix the run inputs')!
    expect(fixInputsBtn).toBeTruthy()
    inputsDetails.open = false
    await act(async () => { fixInputsBtn.click() })
    expect(inputsDetails.open).toBe(true)
    expect(document.activeElement).toBe(aliasInput)
  })

  it('marks invalid alias with aria-invalid when mismatches is empty so Fix the run inputs focuses Alias over Edit buttons', async () => {
    apiMock.getScript.mockResolvedValue({
      id: 'script-1',
      name: 'Checkout Script',
      protocol: 'http',
      version: '1.0.0',
      created_at: '',
      script: {
        name: 'Checkout Script',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://example.com' },
        actions: [],
      },
    })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({
      editable: true,
      groups: [{
        name: 'Checkout',
        group_index: 0,
        script_id: 'script-1',
        script_name: 'Checkout Script',
        data: [],
        parameters: [{
          name: 'user',
          script: { name: 'user', type: 'list', values: ['alice', 'bob'], selection: 'sequential' },
          effective: { name: 'user', type: 'list', values: ['alice', 'bob'], selection: 'sequential' },
          overridden_fields: {},
        }],
      }],
    })

    await renderAuditPage()
    await selectLaunchRelease()
    await flushDebouncedPreflight()

    const inputsDetails = container.querySelector<HTMLDetailsElement>('details.new-test-inputs')!
    await act(async () => {
      inputsDetails.querySelector<HTMLElement>('summary')?.click()
    })
    await flushPromises()

    const addBindingBtn = Array.from(inputsDetails.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Add data binding')!
    await act(async () => { addBindingBtn.click() })
    await flushPromises()

    const aliasInput = findControlByLabel<HTMLInputElement>(inputsDetails, 'Alias', 'input')!
    const poolSelect = findControlByLabel<HTMLSelectElement>(inputsDetails, 'Data pool', 'select')!
    await act(async () => { setSelectValue(poolSelect, 'pool-customers') })
    await act(async () => { setInputValue(aliasInput, '123bad') })
    await flushPromises()

    expect(poolSelect.hasAttribute('aria-invalid')).toBe(false)
    expect(aliasInput.getAttribute('aria-invalid')).toBe('true')

    const fixInputsBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button.new-test-blocker-link')).find(btn => btn.textContent === 'Fix the run inputs')!
    expect(fixInputsBtn).toBeTruthy()
    inputsDetails.open = false
    await act(async () => { fixInputsBtn.click() })
    expect(inputsDetails.open).toBe(true)
    expect(document.activeElement).toBe(aliasInput)
  })

  it('supports stop-at wall-clock deadline override for duration and iteration scenarios, accessible validation, and draft persistence', async () => {
    const app = { id: 'app-1', name: 'ACC', project_id: 'project-1', created_at: '', updated_at: '' }
    const release = { id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={app}
          activeRelease={release}
          releases={[release]}
          initialScenarioId="scenario-1"
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn()}
        />,
      )
    })
    await flushDebouncedPreflight()

    const toggle = container.querySelector<HTMLInputElement>('#new-test-stop-at-toggle')!
    expect(toggle).toBeTruthy()
    expect(toggle.checked).toBe(false)

    await act(async () => { toggle.click() })
    await flushDebouncedPreflight()

    const stopAtInput = container.querySelector<HTMLInputElement>('#new-test-stop-at')!
    expect(stopAtInput).toBeTruthy()
    expect(stopAtInput.value).not.toBe('')
    expect(stopAtInput.hasAttribute('aria-invalid')).toBe(false)
    expect(stopAtInput.getAttribute('aria-describedby')).toBe('new-test-stop-at-hint')
    expect(container.querySelector('#new-test-stop-at-hint')?.textContent).toContain('Entire run vacates by')

    // Step 3 Duration card is disabled and shows the stop-at override while enabled.
    const durationCard = Array.from(container.querySelectorAll<HTMLButtonElement>('.new-test-default-card')).find(btn => btn.textContent?.includes('Duration'))!
    expect(durationCard.disabled).toBe(true)
    expect(durationCard.textContent).toContain('Until ')
    expect(durationCard.textContent).toContain('Run override')

    // Past stop time triggers accessible validation and a focusable launch blocker.
    await act(async () => {
      setInputValue(stopAtInput, '2020-01-01T00:00')
      stopAtInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    expect(stopAtInput.getAttribute('aria-invalid')).toBe('true')
    expect(stopAtInput.getAttribute('aria-describedby')).toBe('new-test-stop-at-error')
    expect(container.querySelector('#new-test-stop-at-error')?.textContent).toContain('already passed')

    const startNowBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Start now')!
    expect(startNowBtn.disabled).toBe(true)
    const blockerBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button.new-test-blocker-link')).find(btn => btn.textContent?.includes('already passed'))!
    expect(blockerBtn).toBeTruthy()
    await act(async () => { blockerBtn.click() })
    expect(document.activeElement).toBe(stopAtInput)

    // Entering a valid future stop time clears the error, updates preflight, saves in draft, and submits stop_at with empty duration.
    const futureDate = new Date(Date.now() + 45 * 60_000)
    futureDate.setSeconds(0, 0)
    const pad = (n: number) => String(n).padStart(2, '0')
    const futureLocal = `${futureDate.getFullYear()}-${pad(futureDate.getMonth() + 1)}-${pad(futureDate.getDate())}T${pad(futureDate.getHours())}:${pad(futureDate.getMinutes())}`

    await act(async () => {
      setInputValue(stopAtInput, futureLocal)
      stopAtInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushDebouncedPreflight()

    expect(stopAtInput.hasAttribute('aria-invalid')).toBe(false)
    expect(startNowBtn.disabled).toBe(false)

    const saveDraftBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Save draft')!
    await act(async () => { saveDraftBtn.click() })
    const saved = readNewTestDraft('project-1', 'app-1')
    expect(saved?.stopAtEnabled).toBe(true)
    expect(saved?.stopAtLocal).toBe(futureLocal)

    apiMock.createTest.mockClear()
    await act(async () => { startNowBtn.click() })
    await flushPromises()

    expect(apiMock.createTest).toHaveBeenCalledTimes(1)
    expect(apiMock.createTest.mock.calls[0][0]).toMatchObject({
      duration: '',
      stop_at: futureDate.toISOString(),
    })

    // Iteration-based scenarios also support stop_at as a wall-clock time cap.
    const iterScenarios = await apiMock.listScenarios()
    iterScenarios.scenarios[0].termination_mode = 'iterations'
    iterScenarios.scenarios[0].duration = ''
    apiMock.listScenarios.mockResolvedValue(iterScenarios)

    await act(async () => { root.render(null) })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={app}
          activeRelease={release}
          releases={[release]}
          initialScenarioId="scenario-1"
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn()}
        />,
      )
    })
    await flushDebouncedPreflight()

    const iterToggle = container.querySelector<HTMLInputElement>('#new-test-stop-at-toggle')!
    await act(async () => { iterToggle.click() })
    await flushDebouncedPreflight()

    const completionCard = Array.from(container.querySelectorAll<HTMLButtonElement>('.new-test-default-card')).find(btn => btn.textContent?.includes('Completion'))!
    expect(completionCard.textContent).toContain('All per-user iterations (until ')
    expect(container.querySelector('#new-test-stop-at-hint')?.textContent).toContain('Time cap')

    // When stop_at is valid for immediate Start now (+5m) but earlier than the rounded Hold for manual start window (+20m candidate), Hold for manual start is disabled with a clear explanation while Start now stays enabled.
    const reserveCandidateStart = new Date(Date.now() + 20 * 60_000).toISOString()
    apiMock.preflightTest.mockResolvedValue({
      decision: 'start_now',
      start_now_allowed: true,
      queue_allowed: false,
      schedule_allowed: false,
      candidate_window: {
        start_at: reserveCandidateStart,
        end_at: new Date(Date.now() + 50 * 60_000).toISOString(),
        duration_seconds: 1800,
      },
      blocking_conflicts: [],
      warnings: [],
    })
    const future5m = new Date(Date.now() + 5 * 60_000)
    const shortLocal = `${future5m.getFullYear()}-${pad(future5m.getMonth() + 1)}-${pad(future5m.getDate())}T${pad(future5m.getHours())}:${pad(future5m.getMinutes())}`
    const iterInput = container.querySelector<HTMLInputElement>('#new-test-stop-at')!
    await act(async () => {
      setInputValue(iterInput, shortLocal)
    })
    await flushDebouncedPreflight()
    const startBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Start now')
    const holdBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Hold for manual start')
    expect(startBtn?.disabled).toBe(false)
    expect(holdBtn?.disabled).toBe(true)
    expect(holdBtn?.title).toContain('Holding for manual start rounds the launch window up to')

    // Having a future Scheduled start filled in does not block Start now when stop_at is now + 15m; instead Schedule run stays disabled with the scheduled-window reason until stop_at moves past scheduled_start_at.
    const scheduledInput = container.querySelector<HTMLInputElement>('.new-test-schedule-launch input[type="datetime-local"]')!
    const tomorrow = new Date(Date.now() + 24 * 60 * 60_000)
    tomorrow.setSeconds(0, 0)
    const tomorrowLocal = `${tomorrow.getFullYear()}-${pad(tomorrow.getMonth() + 1)}-${pad(tomorrow.getDate())}T${pad(tomorrow.getHours())}:${pad(tomorrow.getMinutes())}`
    const future15m = new Date(Date.now() + 15 * 60_000)
    future15m.setSeconds(0, 0)
    const future15mLocal = `${future15m.getFullYear()}-${pad(future15m.getMonth() + 1)}-${pad(future15m.getDate())}T${pad(future15m.getHours())}:${pad(future15m.getMinutes())}`
    await act(async () => {
      setInputValue(scheduledInput, tomorrowLocal)
      setInputValue(iterInput, future15mLocal)
    })
    await flushDebouncedPreflight()
    const scheduleBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Schedule run')!
    expect(iterInput.hasAttribute('aria-invalid')).toBe(false)
    expect(startBtn?.disabled).toBe(false)
    expect(scheduleBtn.disabled).toBe(true)
    expect(container.querySelector('#new-test-scheduled-stop-at-error')?.textContent).toContain('Stop time must be after the scheduled start time.')

    apiMock.preflightTest.mockResolvedValue({
      decision: 'start_now',
      start_now_allowed: true,
      queue_allowed: false,
      schedule_allowed: true,
      candidate_window: {
        start_at: tomorrow.toISOString(),
        end_at: new Date(tomorrow.getTime() + 15 * 60_000).toISOString(),
        duration_seconds: 900,
      },
      blocking_conflicts: [],
      warnings: [],
    })
    const tomorrowPlus15m = new Date(tomorrow.getTime() + 15 * 60_000)
    const tomorrowPlus15mLocal = `${tomorrowPlus15m.getFullYear()}-${pad(tomorrowPlus15m.getMonth() + 1)}-${pad(tomorrowPlus15m.getDate())}T${pad(tomorrowPlus15m.getHours())}:${pad(tomorrowPlus15m.getMinutes())}`
    await act(async () => {
      setInputValue(iterInput, tomorrowPlus15mLocal)
    })
    await flushDebouncedPreflight()
    expect(scheduleBtn.disabled).toBe(false)
    expect(container.querySelector('#new-test-scheduled-stop-at-error')).toBeNull()

    // Unchecking Stop at a specific time clears draft persistence of stopAtLocal and leaves saved drafts free of stale timestamps.
    await act(async () => { iterToggle.click() })
    await flushDebouncedPreflight()
    const saveDraftAfterUncheck = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Save draft')!
    await act(async () => { saveDraftAfterUncheck.click() })
    const savedAfterUncheck = readNewTestDraft('project-1', 'app-1')
    expect(savedAfterUncheck?.stopAtEnabled).toBeUndefined()
    expect(savedAfterUncheck?.stopAtLocal).toBeUndefined()
  })

  it('uses second precision on #new-test-stop-at for sub-minute traffic_profile scenarios', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.setSystemTime(new Date(2026, 11, 14, 19, 23, 10, 200))
    onTestFinished(() => { vi.useRealTimers() })
    const app = { id: 'app-1', name: 'ACC', project_id: 'project-1', created_at: '', updated_at: '' }
    const release = { id: 'release-1', name: 'PI29', application_id: 'app-1', created_at: '', updated_at: '' }
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-submin-profile',
        name: 'Sub-minute Profile Scenario',
        termination_mode: 'duration',
        duration: '30s',
        scenario_mode: 'vuser_driven',
        resource_baseline: false,
        scripts: [{
          order: 1,
          script_id: 'script-1',
          script_name: 'Script 1',
          name: 'Script 1',
          protocol: 'http',
          vusers: 5,
          ramp_up: '0s',
          ramp_down: '0s',
        }],
        script_count: 1,
        created_at: '2026-05-12T20:00:00Z',
        traffic_profile: {
          version: 1,
          source: { kind: 'file', file: { filename: 'p.csv', timestamp_column: 'ts', value_columns: ['vusers'] } },
          value_semantics: 'vusers',
          runtime_target: 'vusers',
          interpolation: 'step',
          source_duration: '30s',
          target_duration: '30s',
          refreshed_at: '2026-05-12T20:00:00Z',
          mappings: [{ series_key: 'vusers', series_name: 'vusers', group_name: 'Script 1', points: [], peak_target: 5 }],
        },
      }],
    })
    apiMock.preflightTest.mockResolvedValue({
      decision: 'start_now',
      start_now_allowed: true,
      queue_allowed: false,
      schedule_allowed: true,
      candidate_window: {
        start_at: new Date().toISOString(),
        end_at: new Date(Date.now() + 30_000).toISOString(),
        duration_seconds: 30,
      },
      blocking_conflicts: [],
      warnings: [],
    })
    await act(async () => {
      root.render(
        <NewTestPage
          activeApplication={app}
          activeRelease={release}
          releases={[release]}
          initialScenarioId="scenario-submin-profile"
          onSelectTest={vi.fn()}
          onCreateRelease={vi.fn()}
        />,
      )
    })
    await flushDebouncedPreflight()

    const toggle = container.querySelector<HTMLInputElement>('#new-test-stop-at-toggle')!
    await act(async () => {
      toggle.click()
    })
    await flushDebouncedPreflight()

    const input = container.querySelector<HTMLInputElement>('#new-test-stop-at')!
    expect(input.getAttribute('step')).toBe('1')
    expect(input.min).toMatch(/T\d{2}:\d{2}:\d{2}$/)
    expect(input.value).toMatch(/T\d{2}:\d{2}:\d{2}$/)
    expect(input.hasAttribute('aria-invalid')).toBe(false)
    expect(container.querySelector('#new-test-stop-at-error')).toBeNull()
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

async function flushDebouncedPreflight() {
  await selectLaunchRelease()
  await act(async () => {
    await new Promise(resolve => window.setTimeout(resolve, 450))
  })
  await flushPromises()
}

function setInputValue(input: HTMLInputElement, value: string) {
  const prototype = Object.getPrototypeOf(input) as HTMLInputElement
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

function setSelectValue(select: HTMLSelectElement, value: string) {
  const prototype = Object.getPrototypeOf(select) as HTMLSelectElement
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  setter?.call(select, value)
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

function scenarioRowTexts(root: HTMLElement) {
  return Array.from(root.querySelectorAll('.new-test-scenario-table-row')).map(row => row.textContent || '')
}

function findControlByLabel<T extends HTMLElement>(root: HTMLElement, labelText: string, selector: string): T | null {
  const label = Array.from(root.querySelectorAll('label')).find(element => element.textContent?.includes(labelText))
  return (label?.querySelector(selector) as T | null) || null
}
