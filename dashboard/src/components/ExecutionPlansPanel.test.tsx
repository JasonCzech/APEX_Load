// @vitest-environment jsdom

import { act, type ComponentProps } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ExecutionPlansPanel from './ExecutionPlansPanel'
import { invalidateDataPools } from './useDataPools'
import { allRuntimePanelLabels, findInRuntimeGroups, runtimeLabelVariants, runtimePanelButton } from './runtimeTabs/groupEditorTestNavigation'
import { planEntryServerCredentialRefusal } from './executionPlanRuntimeSecrets'
import { ApiError } from '../hooks/apiClient'
import { ExecutionPlan } from '../types'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { ApplicationContext, type ApplicationContextValue } from '../hooks/applicationContext'
import type { ExecutionPlanRunView } from '../types/executionPlans'
import type { EffectiveInputsResponse } from '../types/inputs'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const plansApiMock = {
  listExecutionPlans: vi.fn(),
  getExecutionPlan: vi.fn(),
  createExecutionPlan: vi.fn(),
  updateExecutionPlan: vi.fn(),
  deleteExecutionPlan: vi.fn(),
  runExecutionPlan: vi.fn(),
  listExecutionPlanRuns: vi.fn(),
  getExecutionPlanRun: vi.fn(),
  stopExecutionPlanRun: vi.fn(),
  listExecutionPlanSchedules: vi.fn(),
  previewExecutionPlanSchedule: vi.fn(async () => ({ cron_expr: '', timezone: 'UTC', occurrences: [], count: 0 })),
  createExecutionPlanSchedule: vi.fn(),
  updateExecutionPlanSchedule: vi.fn(),
  deleteExecutionPlanSchedule: vi.fn(),
  listExecutionPlanScheduleOccurrences: vi.fn(),
  listExecutionPlanApprovals: vi.fn(),
  approveExecutionPlanApproval: vi.fn(),
  rejectExecutionPlanApproval: vi.fn(),
}

const confirmActionMock = vi.hoisted(() => vi.fn<(message: string) => Promise<boolean>>(async () => true))
vi.mock('./ux/confirmAction', () => ({ confirmAction: confirmActionMock }))

vi.mock('../hooks/api/useExecutionPlansApi', () => ({
  useExecutionPlansApi: () => plansApiMock,
}))

const applicationApiMock = vi.hoisted(() => ({
  listApplications: vi.fn(async () => ({ applications: [{ id: 'app-1', project_id: 'proj-a', name: 'Storefront', created_at: '', updated_at: '' }], count: 1 })),
  listReleases: vi.fn(async (applicationId: string) => ({
    releases: applicationId === 'app-1' ? [{ id: 'rel-1', application_id: 'app-1', name: 'R2026.11', created_at: '', updated_at: '' }] : [],
    count: 1,
  })),
}))
vi.mock('../hooks/api/useApplicationApi', () => ({
  useApplicationApi: () => applicationApiMock,
}))

const sharedApiMock = vi.hoisted(() => ({
  listDataPools: vi.fn(),
  listProjectLiveTables: vi.fn(),
  getDataPool: vi.fn(),
  listScripts: vi.fn(),
  getScript: vi.fn(),
  getScenarioEffectiveInputs: vi.fn(),
  getAuthEffectiveAccess: vi.fn(),
}))

vi.mock('../hooks/useApi', () => ({
  useApi: () => sharedApiMock,
  useOptionalApi: () => sharedApiMock,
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

let container: HTMLElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  invalidateDataPools('proj-a')
  sharedApiMock.listDataPools.mockResolvedValue({
    data_pools: [{ id: 'pool-1', name: 'Orders', columns: ['id', 'email'], created_at: '', updated_at: '' }],
  })
  sharedApiMock.listProjectLiveTables.mockResolvedValue({ tables: [] })
  sharedApiMock.getDataPool.mockResolvedValue({ rows: [], total: 0 })
  sharedApiMock.listScripts.mockResolvedValue({ scripts: [] })
  sharedApiMock.getScript.mockResolvedValue({})
  sharedApiMock.getScenarioEffectiveInputs.mockResolvedValue({ editable: true, groups: [] } satisfies EffectiveInputsResponse)
  sharedApiMock.getAuthEffectiveAccess.mockResolvedValue({ resources: [] })
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  document.querySelectorAll('.ux-dialog-layer').forEach(node => node.remove())
  invalidateDataPools('proj-a')
  vi.clearAllMocks()
})

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

// Drive a React-controlled input (onChange listens for the native input event).
function setValue(el: Element | null, value: string) {
  if (!el) throw new Error('input not found')
  const input = el as HTMLInputElement
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

function plan(overrides: Partial<ExecutionPlan>): ExecutionPlan {
  return {
    id: 'p1',
    project_id: 'proj-a',
    revision: 7,
    name: 'nightly',
    run_mode: 'sequential',
    entries: [
      { order: 0, scenario_id: 's1', enabled: true },
      { order: 1, scenario_id: 's2', enabled: false },
    ],
    status: 'draft',
    created_at: '',
    updated_at: '',
    ...overrides,
  }
}

describe('ExecutionPlansPanel', () => {
  it('shows the empty state and New action for an active project', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [], count: 0 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    expect(plansApiMock.listExecutionPlans).toHaveBeenCalledWith({ project_id: 'proj-a', limit: 100, offset: 0, include_activity: 'true' })
    expect(container.textContent).toContain('No execution plans yet')
    expect(container.textContent).toContain('New execution plan')
  })

  it('exposes the plan editor as a labelled modal and closes it with Escape', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [], count: 0 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    const newButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'New execution plan')
    await act(async () => newButton?.click())

    const dialog = container.querySelector<HTMLElement>('[role="dialog"]')
    expect(dialog?.getAttribute('aria-labelledby')).toBe('execution-plan-editor-title')
    expect(dialog?.getAttribute('aria-modal')).toBe('true')

    await act(async () => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })))
    expect(container.querySelector('[role="dialog"]')).toBeNull()
  })

  it('renders plans with run-mode pill and enabled-entry count', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ entries: [
      { order: 0, scenario_id: 's1', scenario_name: 'Browse catalog', enabled: true, failure_policy: 'skip' },
      { order: 1, scenario_id: 's2', enabled: false },
    ] })], count: 1 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage scenarioOptions={[{ id: 's2', name: 'Checkout peak hour' }]} />)
    })
    await flush()
    expect(container.textContent).toContain('nightly')
    expect(container.querySelector('.pp-pill-info')?.textContent).toBe('One after another')
    expect(container.textContent).toContain('2 entries')
    expect(container.textContent).toContain('1 enabled')
    // The card lists its entries in order, with what each does if it fails.
    const entries = [...container.querySelectorAll('.pp-plan-entries li')].map(item => item.textContent)
    expect(entries).toEqual(['Browse catalog · continues if it fails', 'Checkout peak hour · turned off'])
    // The plan's status ("draft") changes nothing, so the card does not show it.
    expect(container.textContent).not.toMatch(/draft/i)
    // Run is the card's one action; the rest wait in More, Delete among them.
    const actions = container.querySelector('.pp-row-actions') as HTMLElement
    expect([...actions.children].map(child => child.tagName === 'BUTTON' ? child.textContent : child.querySelector('.ux-row-actions-toggle')?.textContent)).toEqual(['Run', 'More'])
    expect([...actions.querySelectorAll('.ux-row-actions-menu button')].map(button => button.textContent)).toEqual(['Edit', 'Schedules', 'Approvals', 'Delete'])
  })

  it('omits the More menu when paired with the Details inspector and selects on row click', async () => {
    const onInspectPlan = vi.fn()
    const onRequestOpenDetails = vi.fn()
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({})], count: 1 })
    await act(async () => {
      root.render(
        <ExecutionPlansPanel
          projectId="proj-a"
          canManage
          onInspectPlan={onInspectPlan}
          onRequestOpenDetails={onRequestOpenDetails}
        />,
      )
    })
    await flush()

    const actions = container.querySelector('.pp-row-actions') as HTMLElement
    expect(actions.querySelector('.ux-row-actions-toggle')).toBeNull()
    expect([...actions.querySelectorAll('button')].map(button => button.textContent?.trim())).toEqual(['Run'])

    onInspectPlan.mockClear()
    onRequestOpenDetails.mockClear()
    const titleButton = container.querySelector('.pp-row .workspace-row-primary') as HTMLButtonElement
    await act(async () => { titleButton.click() })
    expect(onRequestOpenDetails).toHaveBeenCalled()
    expect(onInspectPlan).toHaveBeenCalledWith(expect.objectContaining({
      plan: expect.objectContaining({ id: 'p1', name: 'nightly' }),
    }))
  })

  it('names each entry for its scenario and tells duplicate scenario names apart', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ entries: [{ order: 0, scenario_id: 's1', enabled: true }] })], count: 1 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage scenarioOptions={[
        { id: 's1', name: 'Checkout peak hour', ref_key: 'SCN-1' },
        { id: 's2', name: 'checkout peak hour ', ref_key: 'SCN-2' },
        { id: 's3', name: 'Browse' },
      ]} />)
    })
    await flush()
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Edit') as HTMLElement).click()
    })
    await flush()
    const dialog = document.querySelector('[aria-labelledby="execution-plan-editor-title"]') as HTMLElement
    expect(dialog.classList.contains('pp-modal-wide')).toBe(true)
    expect(dialog.querySelector('h3')?.textContent).toBe('Edit execution plan')
    // One way out: no header Close beside the footer's Cancel.
    expect([...dialog.querySelectorAll('button')].some(button => button.textContent === 'Close')).toBe(false)
    expect([...dialog.querySelectorAll<HTMLOptionElement>('select[aria-label="Entry 1 scenario"] option')].map(option => option.textContent)).toEqual([
      'Choose a scenario',
      'Checkout peak hour (SCN-1) · duplicate name',
      'checkout peak hour  (SCN-2) · duplicate name',
      'Browse',
    ])
    expect([...dialog.querySelectorAll<HTMLOptionElement>('select[aria-label="Entry 1: if this run fails"] option')].map(option => option.textContent)).toEqual(['Stop the plan', 'Continue with the next'])
    expect(dialog.querySelector('input[type="checkbox"]')?.getAttribute('aria-label')).toBe('Enabled: entry 1, Checkout peak hour (SCN-1)')
    expect([...dialog.querySelectorAll<HTMLOptionElement>('.pp-modal-form > .pp-field-row select option')].slice(0, 2).map(option => option.textContent)).toEqual(['In parallel', 'One after another'])
  })

  it('sends the current revision when saving an existing plan', async () => {
    const existing = plan({ revision: 7 })
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [existing], count: 1 })
    plansApiMock.updateExecutionPlan.mockResolvedValue(plan({ revision: 8, name: 'renamed' }))
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
    })
    await act(async () => setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'renamed'))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Save')?.click()
    })
    await flush()
    expect(plansApiMock.updateExecutionPlan).toHaveBeenCalledWith('p1', expect.objectContaining({ revision: 7, name: 'renamed' }))
  })

  it('keeps a live override as saved and shows the scenario live tables', async () => {
    const live = { pool_id: '', alias: 'work', access_mode: 'live' as const, selection_strategy: 'lease' as const, scope: 'run' as const, live_options: { profile: 'native_queue' as const, seed_policy: 'empty' as const, columns: ['job_id'] } }
    const existing = plan({ run_mode: 'sequential', entries: [{ order: 0, scenario_id: 's1', enabled: true, data_pools: [live] }] })
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [existing], count: 1 })
    plansApiMock.updateExecutionPlan.mockResolvedValue(existing)
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage scenarioOptions={[{ id: 's1', name: 'Checkout', data_pools: [
        { pool_id: '', alias: 'jobs', access_mode: 'live', selection_strategy: 'manual', scope: 'run' },
      ] }]} />)
    })
    await flush()
    expect(document.querySelector('[data-testid="plan-entry-0-inputs-badge"]')?.textContent).toBe('1 data binding')
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
    })
    await flush()
    expect(document.querySelector('[data-testid="entry-1-inputs-badge"]')?.textContent).toBe('1 data binding')
    await act(async () => {
      ;(document.querySelector('[data-testid="entry-1-inputs"]') as HTMLButtonElement).click()
    })
    await flush()
    const inputsDialog = document.querySelector('[data-testid="plan-entry-inputs-dialog"]')
    expect(inputsDialog?.textContent).toContain('work — live table, this run only')
    expect(inputsDialog?.textContent).toContain("The scenario's live tables: jobs (this run only).")
    expect(inputsDialog?.textContent).toContain('rows do not pass from one entry to the next')
    await act(async () => {
      Array.from(inputsDialog?.querySelectorAll<HTMLButtonElement>('button') || []).find(button => button.textContent === 'Cancel')?.click()
    })
    await flush()
    await act(async () => setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'renamed'))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Save')?.click()
    })
    await flush()
    const saved = plansApiMock.updateExecutionPlan.mock.calls[0][1]
    expect(saved.entries[0].data_pools).toEqual([live])
  })

  it('saves a read-only override back with the strategy it was saved with', async () => {
    const uniqueOverride = { pool_id: 'pool-1', pool_name: 'Customers', alias: 'customers', access_mode: 'read_only' as const, selection_strategy: 'unique' as const }
    const existing = plan({ entries: [{ order: 0, scenario_id: 's1', enabled: true, data_pools: [uniqueOverride] }] })
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [existing], count: 1 })
    plansApiMock.updateExecutionPlan.mockResolvedValue(existing)
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
    })
    await act(async () => setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'renamed'))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Save')?.click()
    })
    await flush()
    expect(plansApiMock.updateExecutionPlan.mock.calls[0][1].entries[0].data_pools).toEqual([uniqueOverride])
  })

  it('shows a refused save inside the open editor', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ revision: 7 })], count: 1 })
    plansApiMock.updateExecutionPlan.mockRejectedValue(new ApiError('schedule "nightly" files its runs under a release of another application', 409))
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
    })
    await act(async () => setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'renamed'))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Save')?.click()
    })
    await flush()
    const editor = document.querySelector('[aria-labelledby="execution-plan-editor-title"]')
    expect(editor?.querySelector('[role="alert"]')?.textContent).toContain('files its runs under a release of another application')
    expect(document.querySelectorAll('.pp-error')).toHaveLength(1)
  })

  it('hides management actions without permission', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({})], count: 1 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage={false} />)
    })
    await flush()
    expect(container.textContent).not.toContain('New execution plan')
    expect([...container.querySelectorAll('button')].some(button => button.textContent?.trim() === 'Run')).toBe(false)
  })

  it('prompts to select a project when none is active', async () => {
    await act(async () => {
      root.render(<ExecutionPlansPanel canManage />)
    })
    await flush()
    expect(plansApiMock.listExecutionPlans).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Select a project')
  })

  it('runs a sequential plan and shows gated per-entry progress', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({})], count: 1 })
    plansApiMock.runExecutionPlan.mockResolvedValue({
      execution_plan_id: 'p1',
      run_mode: 'sequential',
      run_id: 'epr-1',
      status: 'running',
      results: [
        { order: 0, scenario_id: 's1', test_id: 't1', status: 'running' },
        { order: 1, scenario_id: 's2', status: 'pending' },
      ],
      materialized_at: '',
    })
    plansApiMock.getExecutionPlanRun.mockResolvedValue({
      id: 'epr-1',
      plan_id: 'p1',
      run_mode: 'sequential',
      status: 'completed',
      entries: [
        { order: 0, scenario_id: 's1', test_id: 't1', status: 'complete' },
        { order: 1, scenario_id: 's2', test_id: 't2', status: 'complete' },
      ],
      created_at: '',
      updated_at: '',
    })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    const runBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Run')
    await act(async () => {
      ;(runBtn as HTMLElement).click()
    })
    await flush()
    expect(plansApiMock.runExecutionPlan).toHaveBeenCalledWith('p1')
    expect(plansApiMock.getExecutionPlanRun).toHaveBeenCalledWith('p1', 'epr-1')
    expect(container.textContent).toContain('each entry starts only after the previous run finishes')
    expect(container.textContent).toContain('completed')
  })

  it('asks before starting load and describes a parallel run accurately', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ run_mode: 'parallel' })], count: 1 })
    plansApiMock.runExecutionPlan.mockResolvedValue({ execution_plan_id: 'p1', run_mode: 'parallel', run_id: 'epr-2', status: 'running', results: [{ order: 0, scenario_id: 's1', test_id: 't1', status: 'created' }], materialized_at: '' })
    plansApiMock.getExecutionPlanRun.mockResolvedValue({ id: 'epr-2', plan_id: 'p1', run_mode: 'parallel', status: 'completed', entries: [{ order: 0, scenario_id: 's1', test_id: 't1', status: 'created' }], created_at: '', updated_at: '' })
    await act(async () => { root.render(<ExecutionPlansPanel projectId="proj-a" canManage />) })
    await flush()
    const runBtn = () => [...container.querySelectorAll('button')].find(b => b.textContent === 'Run') as HTMLElement
    confirmActionMock.mockResolvedValueOnce(false)
    await act(async () => { runBtn().click() })
    await flush()
    expect(confirmActionMock.mock.calls[0][0]).toContain('all at the same time')
    expect(plansApiMock.runExecutionPlan).not.toHaveBeenCalled()
    await act(async () => { runBtn().click() })
    await flush()
    expect(plansApiMock.runExecutionPlan).toHaveBeenCalledWith('p1')
    expect(container.textContent).toContain('parallel — every enabled entry starts at once')
    expect(container.textContent).toContain('All runs started')
    expect(container.textContent).not.toContain('each entry starts only after the previous run finishes')
  })

  it('names the entries and the real outcome when a plan run only partly starts', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ run_mode: 'parallel', entries: [{ order: 0, scenario_id: 's1', scenario_name: 'Browse catalog', enabled: true }, { order: 1, scenario_id: 's2', scenario_name: 'Checkout', enabled: true }] })], count: 1 })
    plansApiMock.runExecutionPlan.mockResolvedValue({ execution_plan_id: 'p1', run_mode: 'parallel', status: 'completed', results: [{ order: 0, scenario_id: 's1', test_id: 't1', status: 'created' }, { order: 1, scenario_id: 's2', status: 'failed', detail: 'scenario archived' }], created_count: 1, failed_count: 1, materialized_at: '' })
    await act(async () => { root.render(<ExecutionPlansPanel projectId="proj-a" canManage />) })
    await flush()
    await act(async () => { ([...container.querySelectorAll('button')].find(b => b.textContent === 'Run') as HTMLElement).click() })
    await flush()
    const dialog = document.querySelector('[aria-labelledby="execution-plan-result-title"]')
    expect(dialog?.querySelector('h3')?.textContent).toBe('Plan run partly started: “nightly”')
    expect(dialog?.textContent).toContain('#1 Browse catalog')
    expect(dialog?.textContent).toContain('#2 Checkout')
    expect(dialog?.textContent).toContain('1 failed to start')
  })

  it('authors per-entry timeslot and data pools into the create payload', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [], count: 0 })
    plansApiMock.createExecutionPlan.mockResolvedValue(plan({}))
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    const newBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'New execution plan')
    await act(async () => {
      ;(newBtn as HTMLElement).click()
    })
    await flush()
    await act(async () => {
      setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'plan x')
      setValue(container.querySelector('input[placeholder="scenario id"]'), 's1')
      setValue(container.querySelector('input[placeholder="optional timeslot id"]'), 'slot-1')
    })
    await flush()
    await act(async () => {
      ;(document.querySelector('[data-testid="entry-1-inputs"]') as HTMLButtonElement).click()
    })
    await flush()
    const inputsDialog = document.querySelector('[data-testid="plan-entry-inputs-dialog"]') as HTMLElement
    const addBindingBtn = [...inputsDialog.querySelectorAll('button')].find(b => b.textContent === 'Add data binding')
    await act(async () => {
      addBindingBtn?.click()
    })
    await flush()
    const poolSelect = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Data pool')?.querySelector('select') as HTMLSelectElement
    const aliasInput = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Alias')?.querySelector('input') as HTMLInputElement
    await act(async () => {
      poolSelect.value = 'pool-1'
      poolSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    await act(async () => {
      setValue(aliasInput, 'users')
    })
    await flush()
    await act(async () => {
      ;[...inputsDialog.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'Apply to entry')?.click()
    })
    await flush()
    const createBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Create')
    await act(async () => {
      ;(createBtn as HTMLElement).click()
    })
    await flush()
    expect(plansApiMock.createExecutionPlan).toHaveBeenCalledTimes(1)
    const payload = plansApiMock.createExecutionPlan.mock.calls[0][0] as {
      entries: { timeslot_id?: string; data_pools?: { pool_id: string; alias: string }[] }[]
    }
    expect(payload.entries[0].timeslot_id).toBe('slot-1')
    expect(payload.entries[0].data_pools?.[0]).toMatchObject({ pool_id: 'pool-1', alias: 'users' })
  })

  it('authors a strategy for a read-only override', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [], count: 0 })
    plansApiMock.createExecutionPlan.mockResolvedValue(plan({}))
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    const newBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'New execution plan')
    await act(async () => {
      ;(newBtn as HTMLElement).click()
    })
    await flush()
    await act(async () => {
      setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'plan x')
      setValue(container.querySelector('input[placeholder="scenario id"]'), 's1')
    })
    await flush()
    await act(async () => {
      ;(document.querySelector('[data-testid="entry-1-inputs"]') as HTMLButtonElement).click()
    })
    await flush()
    const inputsDialog = document.querySelector('[data-testid="plan-entry-inputs-dialog"]') as HTMLElement
    const addBindingBtn = [...inputsDialog.querySelectorAll('button')].find(b => b.textContent === 'Add data binding')
    await act(async () => {
      addBindingBtn?.click()
    })
    await flush()
    const poolSelect = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Data pool')?.querySelector('select') as HTMLSelectElement
    const aliasInput = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Alias')?.querySelector('input') as HTMLInputElement
    await act(async () => {
      poolSelect.value = 'pool-1'
      poolSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    await act(async () => {
      setValue(aliasInput, 'users')
    })
    await flush()
    const strategySelect = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Selection strategy')?.querySelector('select') as HTMLSelectElement
    expect([...strategySelect.options].map(option => option.textContent)).toEqual(['Sequential rows', 'Random rows', 'Unique rows', 'Each row once'])
    await act(async () => {
      strategySelect.value = 'pop'
      strategySelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    await act(async () => {
      ;[...inputsDialog.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'Apply to entry')?.click()
    })
    await flush()
    const createBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Create')
    await act(async () => {
      ;(createBtn as HTMLElement).click()
    })
    await flush()
    const payload = plansApiMock.createExecutionPlan.mock.calls[0][0] as {
      entries: { data_pools?: unknown[] }[]
    }
    expect(payload.entries[0].data_pools?.[0]).toEqual({ pool_id: 'pool-1', alias: 'users', access_mode: 'read_only', selection_strategy: 'pop' })
  })

  it('blocks applying an entry binding while it is incomplete', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [], count: 0 })
    plansApiMock.createExecutionPlan.mockResolvedValue(plan({}))
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    const newBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'New execution plan')
    await act(async () => {
      ;(newBtn as HTMLElement).click()
    })
    await flush()
    await act(async () => {
      setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'plan x')
      setValue(container.querySelector('input[placeholder="scenario id"]'), 's1')
    })
    await flush()
    await act(async () => {
      ;(document.querySelector('[data-testid="entry-1-inputs"]') as HTMLButtonElement).click()
    })
    await flush()
    const inputsDialog = document.querySelector('[data-testid="plan-entry-inputs-dialog"]') as HTMLElement
    await act(async () => {
      ;[...inputsDialog.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'Add data binding')?.click()
    })
    await flush()
    const aliasInput = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Alias')?.querySelector('input') as HTMLInputElement
    await act(async () => {
      setValue(aliasInput, 'users')
    })
    await flush()
    const applyBtn = [...inputsDialog.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'Apply to entry') as HTMLButtonElement
    expect(applyBtn.disabled).toBe(true)
    expect(inputsDialog.textContent).toContain('select a data pool')

    const poolSelect = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Data pool')?.querySelector('select') as HTMLSelectElement
    await act(async () => {
      poolSelect.value = 'pool-1'
      poolSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    expect(applyBtn.disabled).toBe(false)
    await act(async () => {
      applyBtn.click()
    })
    await flush()
    const createBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Create')
    await act(async () => {
      ;(createBtn as HTMLElement).click()
    })
    await flush()
    expect(plansApiMock.createExecutionPlan).toHaveBeenCalledTimes(1)
    expect(plansApiMock.createExecutionPlan.mock.calls[0][0].entries[0].data_pools).toHaveLength(1)
  })

  it('opens the schedules modal for a plan', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({})], count: 1 })
    plansApiMock.listExecutionPlanSchedules.mockResolvedValue({ schedules: [], count: 0 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    const schedBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Schedules')
    await act(async () => {
      ;(schedBtn as HTMLElement).click()
    })
    await flush()
    expect(plansApiMock.listExecutionPlanSchedules).toHaveBeenCalledWith('p1')
    expect(container.textContent).toContain('Schedules — “nightly”')
    expect(container.textContent).toContain('No schedules yet')
  })

  it('creates a plan schedule with the authored cron + policy payload', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({})], count: 1 })
    plansApiMock.listExecutionPlanSchedules.mockResolvedValue({ schedules: [], count: 0 })
    plansApiMock.createExecutionPlanSchedule.mockResolvedValue({ id: 'sch-1' })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Schedules') as HTMLElement).click()
    })
    await flush()
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'New schedule') as HTMLElement).click()
    })
    await flush()
    await act(async () => {
      setValue(container.querySelector('input[placeholder="e.g. nightly"]'), 'nightly run')
      setValue(container.querySelector('input[aria-label="Raw cron expression"]'), '0 3 * * 1-5')
    })
    await flush()
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Create') as HTMLElement).click()
    })
    await flush()
    expect(plansApiMock.createExecutionPlanSchedule).toHaveBeenCalledTimes(1)
    const [planId, payload] = plansApiMock.createExecutionPlanSchedule.mock.calls[0] as [string, { name: string; cron_expr: string; enabled?: boolean; missed_run_policy?: string }]
    expect(planId).toBe('p1')
    expect(payload.name).toBe('nightly run')
    expect(payload.cron_expr).toBe('0 3 * * 1-5')
    expect(payload.enabled).toBe(true)
    expect(payload.missed_run_policy).toBe('skip')
  })

  it('surfaces a quota-blocked run by opening the approvals modal', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({})], count: 1 })
    plansApiMock.runExecutionPlan.mockRejectedValue(
      new ApiError('blocked', 409, {
        execution_plan_id: 'p1',
        status: 'blocked',
        reason: 'approval_required',
        approval: { id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'pending', requested_at: '' },
      }),
    )
    plansApiMock.listExecutionPlanApprovals.mockResolvedValue({
      approvals: [
        { id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'pending', required_role: 'ProjectAdmin', requested_at: '', created_at: '', updated_at: '' },
      ],
      count: 1,
    })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage canAdmin />)
    })
    await flush()
    const runBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Run')
    await act(async () => {
      ;(runBtn as HTMLElement).click()
    })
    await flush()
    expect(plansApiMock.runExecutionPlan).toHaveBeenCalledWith('p1')
    expect(plansApiMock.listExecutionPlanApprovals).toHaveBeenCalledWith('p1')
    // The list is read again, so the card shows the request now waiting.
    expect(plansApiMock.listExecutionPlans).toHaveBeenCalledTimes(2)
    // The dialog itself says why it opened; nothing under its overlay does.
    const approvals = document.querySelector('[role="dialog"]') as HTMLElement
    expect(approvals.querySelector('[role="status"]')?.textContent).toContain('Nothing has started: this run is over the project\'s VUser limit')
    expect(container.querySelector('.pp-error')).toBeNull()
    expect(container.textContent).toContain('Approvals — “nightly”')
    // The pending request is actionable.
    expect([...container.querySelectorAll('button')].some(b => b.textContent === 'Approve')).toBe(true)
  })

  it('approves a pending plan approval with the entered reason', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({})], count: 1 })
    plansApiMock.listExecutionPlanApprovals.mockResolvedValue({
      approvals: [
        { id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'pending', required_role: 'ProjectAdmin', requested_at: '', created_at: '', updated_at: '' },
      ],
      count: 1,
    })
    plansApiMock.approveExecutionPlanApproval.mockResolvedValue({ id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'approved', requested_at: '', created_at: '', updated_at: '' })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage canAdmin />)
    })
    await flush()
    const apprBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Approvals')
    await act(async () => {
      ;(apprBtn as HTMLElement).click()
    })
    await flush()
    await act(async () => {
      setValue(container.querySelector('.pp-approval-reason'), 'capacity confirmed')
    })
    await flush()
    const approveBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Approve')
    await act(async () => {
      ;(approveBtn as HTMLElement).click()
    })
    await flush()
    expect(plansApiMock.approveExecutionPlanApproval).toHaveBeenCalledWith('p1', 'appr-1', 'capacity confirmed')
  })

  it('lets editors inspect pending approvals without exposing project-admin decisions', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({})], count: 1 })
    plansApiMock.listExecutionPlanApprovals.mockResolvedValue({
      approvals: [
        { id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'pending', required_role: 'ProjectAdmin', requested_at: '', created_at: '', updated_at: '' },
      ],
      count: 1,
    })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage canAdmin={false} />)
    })
    await flush()
    const approvalsButton = [...container.querySelectorAll('button')].find(button => button.textContent === 'Approvals')
    await act(async () => {
      ;(approvalsButton as HTMLElement).click()
    })
    await flush()
    expect(container.textContent).toContain('Approvals — “nightly”')
    expect([...container.querySelectorAll('button')].some(button => button.textContent === 'Approve')).toBe(false)
    expect([...container.querySelectorAll('button')].some(button => button.textContent === 'Reject')).toBe(false)
  })

  it('opens a pre-seeded draft from a handed-in scenario and consumes the seed', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [], count: 0 })
    const onSeedConsumed = vi.fn()
    await act(async () => {
      root.render(
        <ExecutionPlansPanel
          projectId="proj-a"
          canManage
          scenarioOptions={[{ id: 's1', name: 'Checkout' }]}
          seedScenarioId="s1"
          onSeedConsumed={onSeedConsumed}
        />,
      )
    })
    await flush()
    // Draft modal opens, pre-named from the scenario, and the seed is consumed.
    expect(container.textContent).toContain('New execution plan')
    const nameInput = container.querySelector<HTMLInputElement>('.pp-modal-form input')
    expect(nameInput?.value).toContain('Checkout')
    expect(onSeedConsumed).toHaveBeenCalledTimes(1)
  })

  it('ignores a late execution-plan response from the previous project', async () => {
    let resolveProjectA: ((value: { execution_plans: ExecutionPlan[]; count: number }) => void) | undefined
    plansApiMock.listExecutionPlans.mockImplementation(({ project_id }: { project_id: string }) => {
      if (project_id === 'proj-a') return new Promise(resolve => { resolveProjectA = resolve })
      return Promise.resolve({ execution_plans: [plan({ id: 'p-b', project_id: 'proj-b', name: 'project-b-plan' })], count: 1 })
    })
    await act(async () => { root.render(<ExecutionPlansPanel projectId="proj-a" canManage />) })
    await act(async () => { root.render(<ExecutionPlansPanel projectId="proj-b" canManage />) })
    await flush()
    expect(container.textContent).toContain('project-b-plan')

    await act(async () => {
      resolveProjectA?.({ execution_plans: [plan({ name: 'stale-project-a-plan' })], count: 1 })
    })
    await flush()
    expect(container.textContent).toContain('project-b-plan')
    expect(container.textContent).not.toContain('stale-project-a-plan')
  })

  it('closes and clears an execution-plan draft when the project changes', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [], count: 0 })
    await act(async () => { root.render(<ExecutionPlansPanel projectId="proj-a" canManage />) })
    await flush()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'New execution plan')?.click()
    })
    await act(async () => setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'project-a-draft'))

    await act(async () => { root.render(<ExecutionPlansPanel projectId="proj-b" canManage />) })
    await flush()
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'New execution plan')?.click()
    })
    expect(container.querySelector<HTMLInputElement>('input[placeholder="e.g. nightly regression"]')?.value).toBe('')
  })

  it('keeps the last good execution-plan list when a same-project refresh fails', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValueOnce({ execution_plans: [plan({ name: 'retained-plan', run_mode: 'parallel' })], count: 1 })
    plansApiMock.runExecutionPlan.mockResolvedValue({
      execution_plan_id: 'p1',
      run_mode: 'parallel',
      status: 'completed',
      results: [],
      created_count: 0,
      failed_count: 0,
      materialized_at: '',
    })
    await act(async () => { root.render(<ExecutionPlansPanel projectId="proj-a" canManage />) })
    await flush()
    plansApiMock.listExecutionPlans.mockRejectedValueOnce(new ApiError('plan refresh unavailable', 503))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Run')?.click()
    })
    await flush()
    expect(container.textContent).toContain('retained-plan')
    expect(container.textContent).toContain('plan refresh unavailable')
  })

	it('guards a dirty execution-plan draft before closing the editor', async () => {
		plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [], count: 0 })
		await act(async () => {
			root.render(
				<NavigationGuardProvider>
					<ExecutionPlansPanel projectId="proj-a" canManage />
				</NavigationGuardProvider>,
			)
		})
		await flush()
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'New execution plan')?.click()
		})
		await act(async () => setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'unsaved plan'))
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Cancel')?.click()
		})

		expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()
		expect(container.querySelector<HTMLInputElement>('input[placeholder="e.g. nightly regression"]')?.value).toBe('unsaved plan')
		const discard = Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button'))
			.find(button => button.textContent === 'Discard changes')
		await act(async () => discard?.click())
		expect(document.querySelector('.unsaved-changes-modal')).toBeFalsy()
		expect(container.querySelector('input[placeholder="e.g. nightly regression"]')).toBeNull()
	})
  it('files a new plan under the workspace release and saves its overlap policy', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [], count: 0 })
    plansApiMock.createExecutionPlan.mockResolvedValue(plan({}))
    const workspace = {
      activeApplication: { id: 'app-1', project_id: 'proj-a', name: 'Storefront', created_at: '', updated_at: '' },
      activeRelease: { id: 'rel-1', application_id: 'app-1', name: 'R2026.11', created_at: '', updated_at: '' },
    } as unknown as ApplicationContextValue
    await act(async () => {
      root.render(<ApplicationContext.Provider value={workspace}><ExecutionPlansPanel projectId="proj-a" canManage /></ApplicationContext.Provider>)
    })
    await flush()
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'New execution plan') as HTMLElement).click()
    })
    await flush()
    await flush()
    const application = container.querySelector<HTMLSelectElement>('select[aria-label="Application the plan\'s runs are filed under"]')
    const release = container.querySelector<HTMLSelectElement>('select[aria-label="Release the plan\'s runs are filed under"]')
    expect(application?.value).toBe('app-1')
    expect(release?.value).toBe('rel-1')
    expect(release?.textContent).toContain('R2026.11')
    expect(container.textContent).toContain('is filed under this release and shows in its workspace')
    const overlap = container.querySelector<HTMLSelectElement>('select[aria-label="If the plan is started while a run of it is still running"]')
    expect(overlap?.value).toBe('skip')
    await act(async () => {
      setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'workspace plan')
      setValue(container.querySelector('input[placeholder="scenario id"]'), 's1')
      overlap!.value = 'queue'
      overlap!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    expect(container.textContent).toContain('A scheduled run waits and starts when the previous run finishes')
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Create') as HTMLElement).click()
    })
    await flush()
    expect(plansApiMock.createExecutionPlan).toHaveBeenCalledWith(expect.objectContaining({ application_id: 'app-1', release_id: 'rel-1', overlap_policy: 'queue' }))
  })

  function activeRun(overrides: Partial<ExecutionPlanRunView> = {}): ExecutionPlanRunView {
    const started = new Date(Date.now() - 5 * 60_000).toISOString()
    return {
      id: 'run-1', plan_id: 'p1', run_mode: 'parallel', status: 'completed', created_at: started, updated_at: started,
      active: true, outcome: 'running', started_at: started, estimated_end_at: new Date(Date.now() + 10 * 60_000).toISOString(),
      entries: [{ order: 0, scenario_id: 's1', scenario_name: 'Checkout', status: 'created', test_id: 't1', test_status: 'RUNNING' }],
      ...overrides,
    }
  }

  it('shows a running plan with its progress, a way back to it and Stop plan', async () => {
    const onOpenTest = vi.fn()
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [{ ...plan({ run_mode: 'parallel', overlap_policy: 'skip' }), activity: { active_run: activeRun(), active_runs: 1 } }], count: 1 })
    plansApiMock.getExecutionPlanRun.mockResolvedValue(activeRun())
    plansApiMock.stopExecutionPlanRun.mockResolvedValue({ run: activeRun({ active: false, outcome: 'stopped', ended_at: new Date().toISOString() }), stop_requested: true })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage onOpenTest={onOpenTest} />)
    })
    await flush()
    expect(container.textContent).toContain('Running')
    expect(container.textContent).toContain('1 of 1 run active')
    expect(container.textContent).toMatch(/5 min elapsed · about 10 min left/)
    const run = [...container.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Run') as HTMLButtonElement
    expect(run.disabled).toBe(true)
    expect(run.title).toContain('does not start another alongside it')
    expect(document.getElementById(run.getAttribute('aria-describedby') || '')?.textContent).toBe('Run is unavailable until this run ends.')

    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'View progress') as HTMLElement).click()
    })
    await flush()
    const dialog = document.querySelector('[aria-labelledby="execution-plan-progress-title"]') as HTMLElement
    expect(dialog.textContent).toContain('Running')
    expect(dialog.textContent).toContain('elapsed')
    expect(dialog.textContent).not.toContain('updating…')
    await act(async () => {
      ;([...dialog.querySelectorAll('a, button')].find(b => b.textContent === 'Open run') as HTMLElement).click()
    })
    expect(onOpenTest).toHaveBeenCalledWith('t1')

    await act(async () => {
      ;([...dialog.querySelectorAll('button')].find(b => b.textContent === 'Stop plan') as HTMLElement).click()
    })
    await flush()
    expect(confirmActionMock).toHaveBeenCalledWith(expect.stringContaining('Stop “nightly”?'), expect.objectContaining({ confirmLabel: 'Stop plan' }))
    expect(plansApiMock.stopExecutionPlanRun).toHaveBeenCalledWith('p1', 'run-1')
    expect(dialog.textContent).toContain('Stopped')
  })

  it('shows a run held for approval on the card with a way to review it', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [{
      ...plan({}),
      activity: {
        pending_approval: { id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'pending', requested_at: '', created_at: '', updated_at: '' },
        waiting: [{ schedule_id: 'sch-1', schedule_name: 'Nightly', planned_at: '2026-10-12T06:30:00Z', reason_code: 'approval_required', approval_id: 'appr-1' }],
      },
    }], count: 1 })
    plansApiMock.listExecutionPlanApprovals.mockResolvedValue({ approvals: [], count: 0 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage canAdmin />)
    })
    await flush()
    expect(container.textContent).toContain('Waiting for approval')
    expect(container.textContent).toContain('held until a project admin approves it')
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Review approval') as HTMLElement).click()
    })
    await flush()
    expect(plansApiMock.listExecutionPlanApprovals).toHaveBeenCalledWith('p1')
  })

  it('explains a run the overlap policy kept from starting', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ overlap_policy: 'queue' })], count: 1 })
    plansApiMock.runExecutionPlan.mockRejectedValue(new ApiError('plan running', 409, {
      status: 'plan_running',
      overlap: { overlap_policy: 'queue', active_run_id: 'run-0', started_at: '', message: '"nightly" is already running (started Oct 12 06:27 UTC).' },
    }))
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Run') as HTMLElement).click()
    })
    await flush()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('is already running (started Oct 12 06:27 UTC)')
    // The editor opened next starts without that refusal.
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Edit') as HTMLElement).click()
    })
    expect(document.querySelector('[aria-labelledby="execution-plan-editor-title"] [role="alert"]')).toBeNull()
  })

  it('names how the last run ended and reopens it', async () => {
    const ended = new Date().toISOString()
    const last = activeRun({ active: false, outcome: 'failed', ended_at: ended, estimated_end_at: undefined })
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [{ ...plan({}), activity: { last_run: last } }], count: 1 })
    plansApiMock.getExecutionPlanRun.mockResolvedValue(last)
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    expect(container.textContent).toContain('Last run: Failed')
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'View last run') as HTMLElement).click()
    })
    await flush()
    const dialog = document.querySelector('[aria-labelledby="execution-plan-progress-title"]') as HTMLElement
    expect(dialog.textContent).toContain('Failed')
    expect(dialog.textContent).toContain('Finished')
    expect([...dialog.querySelectorAll('button')].some(b => b.textContent === 'Stop plan')).toBe(false)
  })
  it('shows a scheduled run held for approval under the run in progress, without a live region', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [{
      ...plan({}),
      activity: {
        active_run: activeRun(),
        active_runs: 1,
        waiting: [{ schedule_id: 'sch-1', schedule_name: 'Nightly', planned_at: '2026-10-12T06:30:00Z', reason_code: 'approval_required', approval_id: 'appr-1' }],
      },
    }], count: 1 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage canAdmin />)
    })
    await flush()
    expect(container.textContent).toContain('Running')
    expect(container.textContent).toContain('Waiting for approval')
    expect([...container.querySelectorAll('button')].some(b => b.textContent === 'Review approval')).toBe(true)
    // The elapsed time changes on every refresh; it must not be re-announced.
    expect(container.querySelector('.pp-plan-state[role="status"]')).toBeNull()
  })

  it('does not leave the list loading when a refresh overtakes a reload', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const running = { ...plan({ overlap_policy: 'allow' }), activity: { active_run: activeRun(), active_runs: 1 } }
      let releaseReload: (value: unknown) => void = () => {}
      plansApiMock.listExecutionPlans.mockReset()
      plansApiMock.listExecutionPlans
        .mockResolvedValueOnce({ execution_plans: [running], count: 1 })
        .mockImplementationOnce(() => new Promise(resolve => { releaseReload = resolve }))
        .mockResolvedValue({ execution_plans: [running], count: 1 })
      plansApiMock.updateExecutionPlan.mockResolvedValue(running)
      await act(async () => {
        root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
      })
      await flush()
      // Saving reloads the list; the reload is slow.
      await act(async () => {
        ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Edit') as HTMLElement).click()
      })
      await flush()
      await act(async () => {
        ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Save') as HTMLElement).click()
      })
      await flush()
      expect(plansApiMock.updateExecutionPlan).toHaveBeenCalled()
      expect(container.textContent).toContain('Loading execution plans')
      // The activity refresh fires and finishes first, then the reload.
      await act(async () => { vi.advanceTimersByTime(5100) })
      await flush()
      await act(async () => { releaseReload({ execution_plans: [running], count: 1 }) })
      await flush()
      expect(container.textContent).not.toContain('Loading execution plans')
      expect(container.textContent).toContain('nightly')
    } finally {
      vi.useRealTimers()
    }
  })

  it('refreshes slowly while a run only waits', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      plansApiMock.listExecutionPlans.mockReset()
      plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [{
        ...plan({}),
        activity: { pending_approval: { id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'pending', requested_at: '', created_at: '', updated_at: '' } },
      }], count: 1 })
      await act(async () => {
        root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
      })
      await flush()
      expect(plansApiMock.listExecutionPlans).toHaveBeenCalledTimes(1)
      await act(async () => { vi.advanceTimersByTime(6000) })
      await flush()
      expect(plansApiMock.listExecutionPlans).toHaveBeenCalledTimes(1)
      await act(async () => { vi.advanceTimersByTime(25000) })
      await flush()
      expect(plansApiMock.listExecutionPlans).toHaveBeenCalledTimes(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('refreshes often while a run is in progress', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      plansApiMock.listExecutionPlans.mockReset()
      plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [{ ...plan({}), activity: { active_run: activeRun(), active_runs: 1 } }], count: 1 })
      await act(async () => {
        root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
      })
      await flush()
      expect(plansApiMock.listExecutionPlans).toHaveBeenCalledTimes(1)
      await act(async () => { vi.advanceTimersByTime(5100) })
      await flush()
      expect(plansApiMock.listExecutionPlans).toHaveBeenCalledTimes(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it("keeps the plan's application while the editor re-reads the lists", async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ application_id: 'app-1', release_id: 'rel-1' })], count: 1 })
    let resolveApplications: (value: unknown) => void = () => {}
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    applicationApiMock.listApplications.mockImplementationOnce(() => new Promise(resolve => { resolveApplications = resolve }) as never)
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Edit') as HTMLElement).click()
    })
    await flush()
    const application = container.querySelector<HTMLSelectElement>('select[aria-label="Application the plan\'s runs are filed under"]')
    expect(application?.value).toBe('app-1')
    expect(application?.selectedOptions[0]?.textContent).toBe('Storefront')
    expect(container.textContent).toContain('Runs are filed under Storefront › R2026.11')
    await act(async () => { resolveApplications({ applications: [{ id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' }], count: 1 }) })
    await flush()
  })

  it('re-reads releases each time the editor opens', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ application_id: 'app-1', release_id: 'rel-1' })], count: 1 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    const before = applicationApiMock.listReleases.mock.calls.length
    for (let open = 0; open < 2; open++) {
      await act(async () => {
        ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Edit') as HTMLElement).click()
      })
      await flush()
      await act(async () => {
        ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Cancel') as HTMLElement).click()
      })
      await flush()
    }
    expect(applicationApiMock.listReleases.mock.calls.length - before).toBeGreaterThanOrEqual(2)
  })
  it('says before asking that a plan over the VUser limit needs approval, and shows a request already waiting', async () => {
    const pending = { id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'pending', requested_at: '', created_at: '', updated_at: '' }
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [
      { ...plan({ id: 'p1', name: 'over' }), activity: { quota: { peak_vusers: 8, max_vusers: 5 } } },
      { ...plan({ id: 'p2', name: 'waiting' }), activity: { quota: { peak_vusers: 8, max_vusers: 5 }, pending_approval: { ...pending, plan_id: 'p2' } } },
    ], count: 2 })
    plansApiMock.listExecutionPlanApprovals.mockResolvedValue({ approvals: [{ ...pending, plan_id: 'p2' }], count: 1 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage canAdmin />)
    })
    await flush()
    const runButtons = [...container.querySelectorAll('button')].filter(b => b.textContent === 'Run') as HTMLElement[]
    confirmActionMock.mockResolvedValueOnce(false)
    await act(async () => { runButtons[0].click() })
    await flush()
    const [asked, askedOptions] = confirmActionMock.mock.calls[0] as unknown as [string, { confirmLabel?: string }]
    expect(asked).toContain('Its peak of 8 VUsers is over the project limit of 5, so this asks a project admin to approve it first. Nothing starts until it is approved. You can approve it next.')
    expect(askedOptions).toEqual(expect.objectContaining({ confirmLabel: 'Request approval' }))
    expect(plansApiMock.runExecutionPlan).not.toHaveBeenCalled()

    // A request already waiting is shown, not asked again.
    await act(async () => { runButtons[1].click() })
    await flush()
    expect(confirmActionMock).toHaveBeenCalledTimes(1)
    expect(plansApiMock.runExecutionPlan).not.toHaveBeenCalled()
    const dialog = document.querySelector('[role="dialog"]') as HTMLElement
    expect(dialog.textContent).toContain('Approvals — “waiting”')
    expect(dialog.querySelector('[role="status"]')?.textContent).toBe("Its peak of 8 VUsers is over the project limit of 5, so its run needs a project admin's approval. Nothing has started.")
  })

  it('offers Run now on the approval the next run uses, and starts the plan with it', async () => {
    const approved = { id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'approved', requested_at: '2026-10-12T06:00:00Z', created_at: '', updated_at: '' }
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [
      { ...plan({ run_mode: 'parallel' }), activity: { quota: { peak_vusers: 8, max_vusers: 5, ready_approval_id: 'appr-1' } } },
    ], count: 1 })
    // appr-0 is used; appr-2 was granted for the plan before it changed.
    plansApiMock.listExecutionPlanApprovals.mockResolvedValue({ approvals: [
      { ...approved, id: 'appr-2', requested_at: '2026-10-12T07:00:00Z' },
      approved,
      { ...approved, id: 'appr-0', requested_at: '2026-10-11T06:00:00Z', run_id: 'epr-0' },
    ], count: 3 })
    plansApiMock.runExecutionPlan.mockResolvedValue({ execution_plan_id: 'p1', run_mode: 'parallel', status: 'completed', results: [{ order: 0, scenario_id: 's1', test_id: 't1', status: 'created' }], created_count: 1, failed_count: 0, materialized_at: '' })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage canAdmin />)
    })
    await flush()
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Approvals') as HTMLElement).click()
    })
    await flush()
    const rows = [...document.querySelectorAll('[role="dialog"] .pp-list > .pp-row')]
    expect(rows.map(row => [...row.querySelectorAll('button')].some(button => button.textContent === 'Run now'))).toEqual([false, true, false])
    await act(async () => { ([...rows[1].querySelectorAll('button')].find(b => b.textContent === 'Run now') as HTMLElement).click() })
    await flush()
    const [asked, askedOptions] = confirmActionMock.mock.calls[confirmActionMock.mock.calls.length - 1] as unknown as [string, { confirmLabel?: string }]
    expect(asked).toContain('Its peak of 8 VUsers is over the project limit of 5; the approval granted for it lets this run start.')
    expect(askedOptions).toEqual(expect.objectContaining({ confirmLabel: 'Start runs' }))
    expect(plansApiMock.runExecutionPlan).toHaveBeenCalledWith('p1')
    expect(document.querySelector('[aria-labelledby="execution-plan-result-title"]')).toBeTruthy()
  })

  it('names the load of the runs in progress when a run alongside them goes over the limit', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [
      { ...plan({ run_mode: 'parallel', overlap_policy: 'allow' }), activity: { active_run: activeRun(), active_runs: 1, quota: { peak_vusers: 4, active_vusers: 3, max_vusers: 5 } } },
    ], count: 1 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()
    confirmActionMock.mockResolvedValueOnce(false)
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Run') as HTMLElement).click()
    })
    await flush()
    const [asked, askedOptions] = confirmActionMock.mock.calls[0] as unknown as [string, { confirmLabel?: string }]
    expect(asked).toContain('Its peak of 4 VUsers, with the 3 VUsers of its runs already in progress, is over the project limit of 5, so this asks a project admin to approve it first.')
    expect(askedOptions).toEqual(expect.objectContaining({ confirmLabel: 'Request approval' }))
  })

  it('holds Run now, as Run, while a run of the plan is in progress', async () => {
    const approved = { id: 'appr-1', plan_id: 'p1', policy: 'quota_burst', status: 'approved', requested_at: '', created_at: '', updated_at: '' }
    plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [
      { ...plan({ run_mode: 'parallel', overlap_policy: 'skip' }), activity: { active_run: activeRun(), active_runs: 1, quota: { peak_vusers: 8, max_vusers: 5, ready_approval_id: 'appr-1' } } },
    ], count: 1 })
    plansApiMock.listExecutionPlanApprovals.mockResolvedValue({ approvals: [approved], count: 1 })
    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage canAdmin />)
    })
    await flush()
    await act(async () => {
      ;([...container.querySelectorAll('button')].find(b => b.textContent === 'Approvals') as HTMLElement).click()
    })
    await flush()
    const runNow = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Run now')
    expect(runNow?.disabled).toBe(true)
    expect(document.getElementById(runNow?.getAttribute('aria-describedby') || '')?.textContent).toBe('A run of this plan is in progress; Run now is available when it ends.')
  })

  it('flags a plan entry saved without the schema marker whose native sections its runs ignore', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({
      execution_plans: [
        plan({
          revision: 2,
          entries: [
            { order: 0, scenario_id: 's1', scenario_name: 'Orders', enabled: true, runtime_overrides: { kafka: { client_id: 'apex' } } },
            { order: 1, scenario_id: 's2', scenario_name: 'Orders (current)', enabled: true, runtime_overrides: { kafka: { client_id: 'apex' } }, runtime_overrides_schema: 1 },
          ],
        }),
      ],
      count: 1,
    })

    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()

    const legacy = container.querySelector('[data-testid="plan-entry-0-legacy-ignored-badge"]')
    expect(legacy?.textContent).toBe('Settings not applied')
    expect(legacy?.getAttribute('title')).toContain('kafka')
    expect(container.querySelector('[data-testid="plan-entry-1-legacy-ignored-badge"]')).toBeNull()
  })

  it('preserves entry runtime_overrides across edit and save and renders a read-only indicator badge', async () => {
    const runtimeOverrides = {
      log_level: 'extended',
      error_handling: { continue_on_error: false, max_retries: 3 },
      http: { version: '2', max_conns_per_host: 64 },
    }
    plansApiMock.listExecutionPlans.mockResolvedValue({
      execution_plans: [
        plan({
          revision: 4,
          entries: [
            { order: 0, scenario_id: 's1', scenario_name: 'Checkout Smoke', enabled: true, failure_policy: 'halt', runtime_overrides: runtimeOverrides },
            { order: 1, scenario_id: 's2', scenario_name: 'Search Spike', enabled: true, failure_policy: 'continue' },
          ],
        }),
      ],
      count: 1,
    })
    plansApiMock.updateExecutionPlan.mockResolvedValue({ id: 'p1' })

    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()

    expect(container.querySelector('[data-testid="plan-entry-0-runtime-overrides-badge"]')?.textContent).toBe('Runtime overrides')
    expect(container.querySelector('[data-testid="plan-entry-1-runtime-overrides-badge"]')).toBeNull()
    // A row with no native section is not flagged.
    expect(container.querySelector('[data-testid="plan-entry-0-legacy-ignored-badge"]')).toBeNull()

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
    })
    expect(document.querySelector('[data-testid="entry-1-runtime-overrides-badge"]')?.textContent).toBe('Runtime overrides')
    expect(document.querySelector('[data-testid="entry-2-runtime-overrides-badge"]')).toBeNull()

    await act(async () => setValue(container.querySelector('input[placeholder="e.g. nightly regression"]'), 'nightly-with-overrides'))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Save')?.click()
    })
    await flush()

    const saved = plansApiMock.updateExecutionPlan.mock.calls[0][1]
    expect(saved.entries[0].runtime_overrides).toEqual(runtimeOverrides)
    expect(saved.entries[1].runtime_overrides).toBeUndefined()
  })

  describe('entry runtime settings', () => {
    function mockConfigDefaults() {
      vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify({ config: {} }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    }
    async function openEditor(entries: ExecutionPlan['entries'], scenarioOptions?: ComponentProps<typeof ExecutionPlansPanel>['scenarioOptions']) {
      mockConfigDefaults()
      plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ revision: 2, entries })], count: 1 })
      plansApiMock.updateExecutionPlan.mockResolvedValue({ id: 'p1' })
      await act(async () => { root.render(<ExecutionPlansPanel projectId="proj-a" canManage scenarioOptions={scenarioOptions} />) })
      await flush()
      await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click() })
    }
    async function openEntryRuntime(entryNumber: number) {
      await act(async () => { (document.querySelector(`[data-testid="entry-${entryNumber}-runtime-settings"]`) as HTMLButtonElement).click() })
      await flush()
      return document.querySelector('[data-testid="plan-entry-runtime-dialog"]') as HTMLElement
    }
    async function clickIn(scope: ParentNode, label: string) {
      const button = Array.from(scope.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent === label || candidate.getAttribute('aria-label') === label)
      if (!button) throw new Error(`button ${label} not found`)
      await act(async () => button.click())
      await flush()
    }
    /** An input by its label, in the canonical group that shows it. */
    function inputLabelled(dialog: HTMLElement, label: string) {
      const names = runtimeLabelVariants(label)
      return findInRuntimeGroups(dialog, () => Array.from(dialog.querySelectorAll('label')).find(candidate => names.includes(candidate.querySelector('span')?.textContent ?? ''))?.querySelector('input')) ?? null
    }
    /** Types into a labelled input, found (in its canonical group) before the edit. */
    async function typeLabelled(dialog: HTMLElement, label: string, value: string) {
      const input = inputLabelled(dialog, label)
      await act(async () => setValue(input, value))
    }
    async function savePlan() {
      await clickIn(document, 'Save')
      return plansApiMock.updateExecutionPlan.mock.calls[0][1] as { entries: ExecutionPlan['entries'] }
    }
    afterEach(() => vi.restoreAllMocks())

    it('sends back the schema each stored row was saved under so the server can refuse rewriting a newer row', async () => {
      await openEditor([
        { order: 0, scenario_id: 's1', enabled: true, runtime_overrides: { http: { request_timeout_ms: 5000 } }, runtime_overrides_schema: 2 },
        { order: 1, scenario_id: 's2', enabled: true, runtime_overrides: { http: { request_timeout_ms: 6000 } }, runtime_overrides_schema: 1 },
        { order: 2, scenario_id: 's3', enabled: true, runtime_overrides: { http: { request_timeout_ms: 7000 } } },
      ])
      const saved = await savePlan()
      expect(saved.entries[0].runtime_overrides_schema).toBe(2)
      expect(saved.entries[1].runtime_overrides_schema).toBe(1)
      expect(saved.entries[2].runtime_overrides_schema).toBeUndefined()
    })

    it('says when a legacy row holds native protocol settings its runs ignore', async () => {
      await openEditor([
        { order: 0, scenario_id: 's1', enabled: true, runtime_overrides: { kafka: { client_id: 'apex' } } },
        { order: 1, scenario_id: 's2', enabled: true, runtime_overrides: { kafka: { client_id: 'apex' } }, runtime_overrides_schema: 1 },
      ])
      const legacy = await openEntryRuntime(1)
      expect(legacy.querySelector('[data-testid="plan-entry-runtime-legacy-notice"]')?.textContent)
        .toBe('This entry was saved before plan runs applied kafka, so its runs ignore that setting. Save the plan to apply it.')
      await clickIn(legacy, 'Cancel')
      const current = await openEntryRuntime(2)
      expect(current.querySelector('[data-testid="plan-entry-runtime-legacy-notice"]')).toBeNull()
    })

    it('says a legacy partial row naming a native protocol setting is refused at run', async () => {
      await openEditor([
        { order: 0, scenario_id: 's1', enabled: true, runtime_overrides: { kafka: { client_id: 'apex' }, override_fields: ['kafka.client_id'] } },
      ])
      const legacy = await openEntryRuntime(1)
      expect(legacy.querySelector('[data-testid="plan-entry-runtime-legacy-notice"]')?.textContent)
        .toBe('This entry was saved before plan runs applied kafka.client_id, so plan runs refuse it while it sets that setting. Save the plan to apply it.')
    })

    it('edits one entry as a partial row and keeps every other entry exactly as saved', async () => {
      const partial = { log: { level: 'extended' }, http: { request_timeout_ms: 5000 }, override_fields: ['log.level', 'http.request_timeout_ms'] }
      const emptyRow = {}
      await openEditor([
        { order: 0, scenario_id: 's1', enabled: true, runtime_overrides: structuredClone(partial) },
        { order: 1, scenario_id: 's2', enabled: true, runtime_overrides: emptyRow },
      ])
      const dialog = await openEntryRuntime(1)
      expect(dialog.textContent).toContain("layer over the scenario's runtime defaults")
      expect(dialog.textContent).toContain("With no field set, the entry has no override")
      // A scenario group's own overrides win over the entry's (the run merges the entry into its root row).
      expect(dialog.textContent).toContain("group's own overrides still take precedence for that group")
      expect(dialog.textContent).not.toMatch(/\breplace/i)
      await clickIn(dialog, 'Reset to inherited (VUser log level)')
      await clickIn(dialog, 'Apply to entry')
      expect(document.querySelector('[data-testid="plan-entry-runtime-dialog"]')).toBeNull()
      const saved = await savePlan()
      // Only the cleared path left the row; the sibling path stays listed with its value.
      expect(saved.entries[0].runtime_overrides).toEqual({ http: { request_timeout_ms: 5000 }, override_fields: ['http.request_timeout_ms'] })
      // An untouched entry keeps even an empty row exactly as saved.
      expect(saved.entries[1].runtime_overrides).toEqual({})
    })

    it('keeps a stored row byte-for-byte when the editor is applied without a change', async () => {
      const v1 = { log_level: 'extended', error_handling: { continue_on_error: false, max_retries: 3 } }
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true, runtime_overrides: structuredClone(v1) }])
      const dialog = await openEntryRuntime(1)
      await clickIn(dialog, 'Apply to entry')
      const saved = await savePlan()
      expect(saved.entries[0].runtime_overrides).toEqual(v1)
    })

    it('keeps stored Kafka and gRPC sections through a sibling edit, in v1 and partial rows', async () => {
      const kafka = { topic: 'orders', acks: 'leader' }
      const grpc = { metadata: { 'x-trace': '1' } }
      await openEditor([
        { order: 0, scenario_id: 's1', enabled: true, runtime_overrides: { kafka: structuredClone(kafka), grpc: structuredClone(grpc), pacing: { type: 'fixed_delay', delay_ms: 5 } } },
        { order: 1, scenario_id: 's2', enabled: true, runtime_overrides: { kafka: { topic: 'orders' }, grpc: structuredClone(grpc), http: { request_timeout_ms: 5000 }, override_fields: ['kafka.topic', 'grpc.metadata.x-trace', 'http.request_timeout_ms'] } },
      ])
      let dialog = await openEntryRuntime(1)
      await clickIn(dialog, 'Reset to inherited (Pacing)')
      await clickIn(dialog, 'Apply to entry')
      dialog = await openEntryRuntime(2)
      await clickIn(dialog, 'Reset to inherited (HTTP transport)')
      await clickIn(dialog, 'Apply to entry')
      const saved = await savePlan()
      // A v1 row's untouched sections stay whole; a partial row keeps its listed leaves.
      const v1 = saved.entries[0].runtime_overrides
      expect(v1?.kafka).toEqual(kafka)
      expect(v1?.grpc).toEqual(grpc)
      expect(v1?.override_fields).toEqual(expect.arrayContaining(['kafka', 'grpc']))
      expect(v1?.pacing).toBeUndefined()
      expect(saved.entries[1].runtime_overrides).toEqual({ kafka: { topic: 'orders' }, grpc, override_fields: ['kafka.topic', 'grpc.metadata.x-trace'] })
    })

    it('keeps a stored Kafka override when a sibling override is cleared', async () => {
      const partial = { kafka: { client_id: 'orders' }, log: { level: 'extended' }, override_fields: ['kafka.client_id', 'log.level'] }
      const v1 = { kafka: { client_id: 'orders' }, log_level: 'extended' }
      await openEditor([
        { order: 0, scenario_id: 's1', enabled: true, runtime_overrides: structuredClone(partial) },
        { order: 1, scenario_id: 's2', enabled: true, runtime_overrides: structuredClone(v1) },
      ])
      for (const entry of [1, 2]) {
        const dialog = await openEntryRuntime(entry)
        await clickIn(dialog, 'Reset to inherited (VUser log level)')
        await clickIn(dialog, 'Apply to entry')
      }
      const saved = await savePlan()
      expect(saved.entries[0].runtime_overrides).toEqual({ kafka: { client_id: 'orders' }, override_fields: ['kafka.client_id'] })
      expect((saved.entries[1].runtime_overrides as { kafka?: unknown } | undefined)?.kafka).toEqual({ client_id: 'orders' })
    })

    it('keeps a v1 row as saved when an edit is undone', async () => {
      const v1 = { kafka: { client_id: 'orders' }, log_level: 'extended' }
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true, runtime_overrides: structuredClone(v1) }])
      const dialog = await openEntryRuntime(1)
      const kafka = runtimePanelButton(dialog, 'Kafka')
      await act(async () => kafka!.click())
      await flush()
      await typeLabelled(dialog, 'Kafka client ID', 'changed')
      await typeLabelled(dialog, 'Kafka client ID', 'orders')
      await clickIn(dialog, 'Apply to entry')
      const saved = await savePlan()
      expect(saved.entries[0].runtime_overrides).toEqual(v1)
    })

    it("shows the scenario's runtime defaults as the inherited layer", async () => {
      await openEditor(
        [{ order: 0, scenario_id: 's1', enabled: true }],
        [{ id: 's1', name: 'Checkout', runtime_settings: { log_level: 'debug' } }],
      )
      const dialog = await openEntryRuntime(1)
      // The scenario's log level is shown as the value the entry inherits.
      expect(dialog.querySelector('.runtime-source-badge.source-scenario')?.textContent).toBe('Scenario default')
    })

    it('asks before Escape, the backdrop, Close or Cancel drop an entry edit, and closes an untouched entry at once', async () => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true, runtime_overrides: { http: { request_timeout_ms: 5000 }, override_fields: ['http.request_timeout_ms'] } }])
      const pressEscape = async () => {
        await act(async () => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })) })
        await flush()
      }
      let dialog = await openEntryRuntime(1)
      expect(dialog.querySelector('[data-testid="runtime-dialog-staging-note"]')?.textContent).toBe('Apply keeps these overrides on the entry. Nothing is saved until you save or create the plan.')
      const asked = confirmActionMock.mock.calls.length
      await pressEscape()
      expect(confirmActionMock.mock.calls.length).toBe(asked)
      expect(document.querySelector('[data-testid="plan-entry-runtime-dialog"]')).toBeNull()

      dialog = await openEntryRuntime(1)
      await clickIn(dialog, 'Reset to inherited (HTTP transport)')
      confirmActionMock.mockResolvedValue(false)
      await pressEscape()
      await act(async () => { (dialog.parentElement as HTMLElement).click() })
      await flush()
      await clickIn(dialog, 'Close')
      await clickIn(dialog, 'Cancel')
      expect(confirmActionMock.mock.calls.length).toBe(asked + 4)
      expect(String(confirmActionMock.mock.calls[asked][0])).toContain('Discard')
      expect(document.querySelector('[data-testid="plan-entry-runtime-dialog"]')).not.toBeNull()
      // The edit is still in the dialog: Apply hands it to the entry.
      await clickIn(dialog, 'Apply to entry')
      confirmActionMock.mockResolvedValue(true)
      expect(document.querySelector('[data-testid="entry-1-runtime-overrides-badge"]')).toBeNull()
    })

    it('removes the overrides when every field is reset and Cancel discards edits', async () => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true, runtime_overrides: { http: { request_timeout_ms: 5000 }, override_fields: ['http.request_timeout_ms'] } }])
      let dialog = await openEntryRuntime(1)
      await clickIn(dialog, 'Reset to inherited (HTTP transport)')
      await clickIn(dialog, 'Cancel')
      expect(document.querySelector('[data-testid="entry-1-runtime-overrides-badge"]')).not.toBeNull()
      dialog = await openEntryRuntime(1)
      await clickIn(dialog, 'Reset to inherited (HTTP transport)')
      await clickIn(dialog, 'Apply to entry')
      expect(document.querySelector('[data-testid="entry-1-runtime-overrides-badge"]')).toBeNull()
      const saved = await savePlan()
      expect(saved.entries[0].runtime_overrides).toBeUndefined()
    })

    it('round-trips a SOAP credential reference and refuses a masked SOAP password', async () => {
      const soap = { version: '1.2', ws_security: { username_token: { username: 'svc', password: '{{secret.SOAP_PASSWORD}}' } } }
      await openEditor([
        { order: 0, scenario_id: 's1', enabled: true, runtime_overrides: { soap: structuredClone(soap), pacing: { type: 'fixed_delay', delay_ms: 5 } } },
        // A plan read returns a legacy row's typed password as the mask.
        { order: 1, scenario_id: 's2', scenario_name: 'Checkout', enabled: true, runtime_overrides: { soap: { ws_security: { username_token: { username: 'svc', password: '[REDACTED]' } } }, pacing: { type: 'fixed_delay', delay_ms: 5 } } },
      ])
      // The masked entry is flagged in the list before anything is opened.
      expect(document.querySelector('[data-testid="entry-1-masked-credential-badge"]')).toBeNull()
      expect(document.querySelector('[data-testid="entry-2-masked-credential-badge"]')?.textContent).toBe('Masked credential')
      let dialog = await openEntryRuntime(1)
      await clickIn(dialog, 'Reset to inherited (Pacing)')
      await clickIn(dialog, 'Apply to entry')
      dialog = await openEntryRuntime(2)
      // The dialog says what to replace as soon as it opens.
      expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('soap.ws_security.username_token.password still hold the [REDACTED] placeholder')
      await clickIn(dialog, 'Reset to inherited (Pacing)')
      await clickIn(dialog, 'Apply to entry')
      expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('{{secret.NAME}}')
      await clickIn(dialog, 'Cancel')
      // The server refuses a row that still holds the placeholder
      // (validateExecutionPlanRuntimeOverrideRedactions), so Save is blocked
      // before any request and names the entry to open.
      await clickIn(document, 'Save')
      expect(plansApiMock.updateExecutionPlan).not.toHaveBeenCalled()
      const editor = document.querySelector('[aria-labelledby="execution-plan-editor-title"]')
      expect(editor, 'the editor stays open after a refused save').not.toBeNull()
      const alert = editor?.querySelector('[role="alert"]')?.textContent ?? ''
      expect(alert).toContain('Entry 2 (Checkout)')
      expect(alert).toContain('soap.ws_security.username_token.password still hold the [REDACTED] placeholder')
      // Without the masked entry the plan saves, the reference round-tripped.
      const remove = document.querySelector<HTMLButtonElement>('[aria-label="Remove entry 2"]')
      await act(async () => remove!.click())
      await flush()
      const saved = await savePlan()
      expect(saved.entries).toHaveLength(1)
      expect(saved.entries[0].runtime_overrides).toEqual({ soap, override_fields: ['soap'] })
    })

    it('shows the SOAP tab so a typed SOAP password can be replaced with a reference', async () => {
      await openEditor([
        { order: 0, scenario_id: 's1', enabled: true, runtime_overrides: { soap: { ws_security: { username_token: { username: 'svc', password: 'hunter2' } } } } },
      ])
      const dialog = await openEntryRuntime(1)
      const soapTab = runtimePanelButton(dialog, 'SOAP WS-Security')
      expect(soapTab).toBeDefined()
      await act(async () => soapTab!.click())
      await flush()
      const password = Array.from(dialog.querySelectorAll('label')).find(candidate => candidate.querySelector('span')?.textContent === 'WS-Security password')?.querySelector('input') ?? null
      expect(password).not.toBeNull()
      await act(async () => setValue(password, '{{secret.SOAP_PASSWORD}}'))
      await clickIn(dialog, 'Apply to entry')
      expect(document.querySelector('[data-testid="plan-entry-runtime-dialog"]')).toBeNull()
      const saved = await savePlan()
      expect(JSON.stringify(saved)).not.toContain('hunter2')
      expect(saved.entries[0].runtime_overrides?.soap?.ws_security?.username_token).toEqual({ username: 'svc', password: '{{secret.SOAP_PASSWORD}}' })
    })

    /** Opens the canonical group that shows an HTTP panel (Authentication and Proxy: Security, proxy & auth). */
    async function openHttpSubTab(dialog: HTMLElement, label: string) {
      const tab = runtimePanelButton(dialog, label)
      await act(async () => tab.click())
      await flush()
    }

    it.each([
      ['Authentication', 'Authentication password', 'hunter2'],
      ['Authentication', 'Bearer token', 'eyJhbGciOi.typed'],
      ['Proxy', 'Proxy password', 'hunter2'],
      ['Proxy', 'Proxy server URL', 'http://ops:hunter2@proxy.example.test:8080'],
    ])('refuses a typed %s credential (%s) and never sends it to the plan API', async (subTab, label, typed) => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true }])
      const dialog = await openEntryRuntime(1)
      await openHttpSubTab(dialog, subTab)
      await typeLabelled(dialog, label, typed)
      await clickIn(dialog, 'Apply to entry')
      const alert = dialog.querySelector('[role="alert"]')?.textContent ?? ''
      expect(alert).toContain('{{secret.NAME}}')
      expect(document.querySelector('[data-testid="plan-entry-runtime-dialog"]')).not.toBeNull()
      await clickIn(dialog, 'Cancel')
      const saved = await savePlan()
      expect(JSON.stringify(saved)).not.toContain('hunter2')
      expect(JSON.stringify(saved)).not.toContain('eyJhbGciOi')
      expect(saved.entries[0].runtime_overrides).toBeUndefined()
    })

    it('accepts an HTTP auth password typed as a project credential reference', async () => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true }])
      const dialog = await openEntryRuntime(1)
      await openHttpSubTab(dialog, 'Authentication')
      await typeLabelled(dialog, 'Authentication password', '{{secret.API_PASSWORD}}')
      await clickIn(dialog, 'Apply to entry')
      expect(document.querySelector('[data-testid="plan-entry-runtime-dialog"]')).toBeNull()
      const saved = await savePlan()
      expect(saved.entries[0].runtime_overrides).toEqual({ http: { auth: { password: '{{secret.API_PASSWORD}}' } }, override_fields: ['http.auth.password'] })
    })

    // A JWT is a shape only the server refuses; its 400 names the field, and
    // the entry editor shows the reason beside that field.
    it('shows a server credential refusal beside the refused field', async () => {
      const jwt = 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJzdmMifQ.c2lnbmF0dXJlLXZhbHVlLXNlcnZlcg'
      await openEditor([{ order: 0, scenario_id: 's1', scenario_name: 'Checkout', enabled: true, runtime_overrides: { http: { auth: { username: jwt } }, override_fields: ['http.auth.username'] } }])
      plansApiMock.updateExecutionPlan.mockRejectedValue(new ApiError('entry 1 (Checkout): runtime_overrides http.auth.username must be a {{secret.NAME}} reference to a project credential; typed passwords, tokens, URL credentials and credential-shaped usernames are not stored in execution plans', 400))
      await clickIn(document, 'Save')
      expect(plansApiMock.updateExecutionPlan).toHaveBeenCalledTimes(1)
      const dialog = await openEntryRuntime(1)
      await openHttpSubTab(dialog, 'Authentication')
      const field = dialog.querySelector('[data-override-path="http.auth.username"]')
      expect(field?.querySelector('[role="alert"]')?.textContent).toContain('{{secret.NAME}}')
      expect(dialog.querySelector('[data-override-path="http.auth.password"] [role="alert"]')).toBeNull()
      // Editing the row clears the stale refusal.
      await typeLabelled(dialog, 'Authentication username', '{{secret.API_USER}}')
      expect(dialog.querySelector('[data-override-path="http.auth.username"] [role="alert"]')).toBeNull()
    })

    it('maps a plan save refusal to its entry and fields', () => {
      expect(planEntryServerCredentialRefusal('entry 2 (Checkout (EU)): runtime_overrides env.BUILD_SHA, http.auth.username must be {{secret.NAME}} references to project credentials; typed ...'))
        .toEqual({ entryIndex: 1, paths: ['env.BUILD_SHA', 'http.auth.username'] })
      expect(planEntryServerCredentialRefusal('entry 1 (Checkout): runtime_overrides http.auth.password must be a {{secret.NAME}} reference to a project credential; typed ...'))
        .toEqual({ entryIndex: 0, paths: ['http.auth.password'] })
      expect(planEntryServerCredentialRefusal('entry 1 (Checkout): runtime_overrides exceeds the 65536-byte limit')).toBeNull()
    })

    it('takes entry credentials as readable references and flags a typed one before Apply', async () => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true }])
      let dialog = await openEntryRuntime(1)
      expect(dialog.textContent).toContain('must be {{secret.NAME}} references to project secrets')
      await openHttpSubTab(dialog, 'Proxy')
      const proxyPassword = inputLabelled(dialog, 'Proxy password')!
      expect(proxyPassword.type).toBe('text')
      expect(proxyPassword.placeholder).toBe('{{secret.NAME}}')
      await typeLabelled(dialog, 'Proxy password', 'hunter2')
      expect(dialog.querySelector('[data-override-path="http.proxy.password"] [role="alert"]')?.textContent).toContain('{{secret.NAME}}')
      await typeLabelled(dialog, 'Proxy password', '{{secret.PROXY_PASSWORD}}')
      expect(dialog.querySelector('[data-override-path="http.proxy.password"] [role="alert"]')).toBeNull()
      await clickIn(dialog, 'Apply to entry')
      expect(document.querySelector('[data-testid="plan-entry-runtime-dialog"]')).toBeNull()
      // Reopened, the stored reference reads as text.
      dialog = await openEntryRuntime(1)
      await openHttpSubTab(dialog, 'Proxy')
      const reopened = inputLabelled(dialog, 'Proxy password')!
      expect(reopened.type).toBe('text')
      expect(reopened.value).toBe('{{secret.PROXY_PASSWORD}}')
    })

    it('lists each refused field with a Remove action, also an environment variable and a browser credential with no control', async () => {
      const row = {
        env: { API_TOKEN: '[REDACTED]', REGION: 'east' },
        browser_config: { http_credentials: { username: 'svc', password: '[REDACTED]' } },
        pacing: { type: 'fixed_delay', delay_ms: 5 },
      }
      await openEditor([{ order: 0, scenario_id: 's1', scenario_name: 'Checkout', enabled: true, runtime_overrides: structuredClone(row) as never }])
      const dialog = await openEntryRuntime(1)
      // The Summary names the entry's environment variables, never their values.
      const envRow = dialog.querySelector('[data-testid="runtime-summary-row-env"]')
      expect(envRow?.textContent).toContain('API_TOKEN, REGION')
      expect(envRow?.textContent).not.toContain('east')
      const refused = () => Array.from(dialog.querySelectorAll('[data-testid="plan-entry-runtime-refused-fields"] [data-refused-path]')).map(item => item.getAttribute('data-refused-path'))
      expect(refused()).toEqual(['browser_config.http_credentials.password', 'env.API_TOKEN'])
      for (const path of ['env.API_TOKEN', 'browser_config.http_credentials.password']) {
        const remove = dialog.querySelector<HTMLButtonElement>(`[data-refused-path="${path}"] button`)
        if (!remove) throw new Error(`no Remove action for ${path}`)
        await act(async () => remove.click())
        await flush()
      }
      expect(refused()).toEqual([])
      await clickIn(dialog, 'Apply to entry')
      expect(document.querySelector('[data-testid="plan-entry-runtime-dialog"]')).toBeNull()
      const saved = await savePlan()
      expect(plansApiMock.updateExecutionPlan).toHaveBeenCalledTimes(1)
      const stored = saved.entries[0].runtime_overrides as Record<string, unknown>
      expect(JSON.stringify(stored)).not.toContain('[REDACTED]')
      expect(stored.pacing).toEqual({ type: 'fixed_delay', delay_ms: 5 })
      expect(stored.env).toEqual({ REGION: 'east' })
      expect((stored.browser_config as { http_credentials?: { username?: string } } | undefined)?.http_credentials?.username).toBe('svc')
    })

    it('opens and lists a refused field after Apply is refused, and its Remove action clears it', async () => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true }])
      const dialog = await openEntryRuntime(1)
      expect(dialog.querySelector('[data-testid="plan-entry-runtime-refused-fields"]')).toBeNull()
      await openHttpSubTab(dialog, 'Authentication')
      await typeLabelled(dialog, 'Bearer token', 'tok-literal')
      await act(async () => dialog.querySelector<HTMLButtonElement>('[data-testid="runtime-editor-summary-entry"]')!.click())
      await clickIn(dialog, 'Apply to entry')
      expect(dialog.querySelector('[data-refused-path="http.auth.token"]')).not.toBeNull()
      // The editor opens the refused field's group and focuses the field.
      expect(dialog.querySelector('[data-runtime-view]')?.getAttribute('data-runtime-view')).toBe('security_proxy_auth')
      expect((document.activeElement as HTMLInputElement | null)?.getAttribute('aria-label')).toBe('Bearer token')
      await clickIn(dialog, 'Remove Bearer token override')
      expect(dialog.querySelector('[data-testid="plan-entry-runtime-refused-fields"]')).toBeNull()
      await clickIn(dialog, 'Apply to entry')
      const saved = await savePlan()
      expect(saved.entries[0].runtime_overrides).toBeUndefined()
    })

    it('opens the overridden settings of an entry from its pill by keyboard', async () => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true, runtime_overrides: { http: { request_timeout_ms: 5000 }, override_fields: ['http.request_timeout_ms'] } }])
      const pill = document.querySelector<HTMLElement>('[data-testid="entry-1-runtime-overrides-badge"]')!
      expect(pill.tagName).toBe('SUMMARY')
      expect(pill.parentElement?.tagName).toBe('DETAILS')
      expect(pill.parentElement?.querySelector('ul')?.textContent).toContain('http.request_timeout_ms')
    })

    it('refuses a controller-reserved credential reference for the HTTP proxy password', async () => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true }])
      const dialog = await openEntryRuntime(1)
      await openHttpSubTab(dialog, 'Proxy')
      await typeLabelled(dialog, 'Proxy password', '{{secret.APEX_RUNTIME_OVERRIDE_X}}')
      // The field flags the value as it is typed; Apply names the field.
      expect(dialog.querySelector('[data-override-path="http.proxy.password"] [role="alert"]')?.textContent).toContain('{{secret.NAME}}')
      await clickIn(dialog, 'Apply to entry')
      expect(dialog.querySelector('.pp-error[role="alert"]')?.textContent).toContain('Proxy password')
    })

    it('offers the native protocol tabs and refuses a typed Kafka SASL password', async () => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true }])
      const dialog = await openEntryRuntime(1)
      const tabs = allRuntimePanelLabels(dialog)
      expect(tabs).toEqual(expect.arrayContaining(['Kafka', 'JMS', 'Event Hubs', 'gRPC', 'Database', 'Network', 'Appium', 'Java over HTTP']))
      const kafka = runtimePanelButton(dialog, 'Kafka')
      await act(async () => kafka!.click())
      await flush()
      await typeLabelled(dialog, 'SASL password', 'hunter2')
      await clickIn(dialog, 'Apply to entry')
      expect(dialog.querySelector('.pp-error[role="alert"]')?.textContent).toContain('SASL password')
      await clickIn(dialog, 'Cancel')
      const saved = await savePlan()
      expect(JSON.stringify(saved)).not.toContain('hunter2')
    })

    it('offers the WebSocket section, since an entry row applies to every group of its scenario', async () => {
      await openEditor([{ order: 0, scenario_id: 's1', enabled: true }])
      const dialog = await openEntryRuntime(1)
      const tab = runtimePanelButton(dialog, 'Error Handling')
      if (!tab) throw new Error('Error Handling tab not found')
      await act(async () => tab.click())
      await flush()
      const label = findInRuntimeGroups(dialog, () => Array.from(dialog.querySelectorAll('label')).find(candidate => candidate.querySelector('span')?.textContent === 'Callback dispatch interval (ms)'))
      await act(async () => setValue(label?.querySelector('input') ?? null, '250'))
      await clickIn(dialog, 'Apply to entry')
      const saved = await savePlan()
      expect(saved.entries[0].runtime_overrides).toEqual({ websocket: { callback_interval_ms: 250 }, override_fields: ['websocket.callback_interval_ms'] })
    })
  })

  describe('entry inputs dialog', () => {
    const effectiveResponse: EffectiveInputsResponse = {
      editable: true,
      groups: [
        {
          name: 'Buyers',
          group_index: 0,
          script_id: 'script-1',
          script_name: 'Checkout',
          data: [
            {
              alias: 'orders',
              columns: ['id'],
              source: 'missing',
              reads_each_iteration: true,
            },
          ],
          parameters: [
            {
              name: 'user',
              script: { name: 'user', type: 'list', values: ['a', 'b'], selection: 'sequential' },
              effective: { name: 'user', type: 'list', values: ['a', 'b'], selection: 'sequential' },
              overridden_fields: {},
            },
          ],
        },
      ],
    }

    it('entry inputs dialog saves bindings and parameter overrides', async () => {
      sharedApiMock.getScenarioEffectiveInputs.mockResolvedValue(effectiveResponse)
      plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ revision: 2 })], count: 1 })
      plansApiMock.updateExecutionPlan.mockResolvedValue(plan({ revision: 3 }))
      await act(async () => {
        root.render(<ExecutionPlansPanel projectId="proj-a" canManage scenarioOptions={[{ id: 's1', name: 'Checkout' }]} />)
      })
      await flush()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
      })
      await flush()
      await act(async () => {
        ;(document.querySelector('[data-testid="entry-1-inputs"]') as HTMLButtonElement).click()
      })
      await flush()
      const inputsDialog = document.querySelector('[data-testid="plan-entry-inputs-dialog"]') as HTMLElement
      await act(async () => {
        inputsDialog.querySelector<HTMLButtonElement>('button[aria-label="Edit user"]')?.click()
      })
      await flush()
      const overrideDialog = document.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
      await act(async () => {
        Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'stub change')?.click()
      })
      await flush()
      await act(async () => {
        Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply')?.click()
      })
      await flush()
      await act(async () => {
        inputsDialog.querySelector<HTMLButtonElement>('button[aria-label="Bind orders"]')?.click()
      })
      await flush()
      const poolSelect = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Data pool')?.querySelector('select') as HTMLSelectElement
      await act(async () => {
        poolSelect.value = 'pool-1'
        poolSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await flush()
      const strategySelect = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Selection strategy')?.querySelector('select') as HTMLSelectElement
      await act(async () => {
        strategySelect.value = 'unique'
        strategySelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await flush()
      await act(async () => {
        Array.from(inputsDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply to entry')?.click()
      })
      await flush()
      expect(document.querySelector('[data-testid="entry-1-inputs-badge"]')?.textContent).toBe('1 data binding · 1 parameter override')
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Save')?.click()
      })
      await flush()
      const saved = plansApiMock.updateExecutionPlan.mock.calls[0][1] as { entries: ExecutionPlan['entries'] }
      expect(saved.entries[0].parameter_overrides).toEqual({ Buyers: { user: { selection: 'unique' } } })
      expect(saved.entries[0].data_pools).toEqual([
        { pool_id: 'pool-1', alias: 'orders', access_mode: 'read_only', selection_strategy: 'unique' },
      ])
    })

    it('the old data pool override rows are gone', async () => {
      plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ revision: 2 })], count: 1 })
      await act(async () => {
        root.render(<ExecutionPlansPanel projectId="proj-a" canManage scenarioOptions={[{ id: 's1', name: 'Checkout' }]} />)
      })
      await flush()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
      })
      await flush()
      const editor = document.querySelector('[aria-labelledby="execution-plan-editor-title"]') as HTMLElement
      expect(editor.textContent).not.toContain('Data pool overrides')
      expect([...editor.querySelectorAll('button')].some(button => button.textContent?.trim() === '+ Add data pool')).toBe(false)
    })

    it('changing the scenario clears parameter overrides', async () => {
      const liveBinding = { pool_id: 'pool-1', alias: 'orders', access_mode: 'read_only' as const, selection_strategy: 'sequential' as const }
      const existing = plan({
        revision: 2,
        entries: [{
          order: 0,
          scenario_id: 's1',
          enabled: true,
          data_pools: [liveBinding],
          parameter_overrides: { Buyers: { user: { selection: 'unique' } } },
        }],
      })
      plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [existing], count: 1 })
      plansApiMock.updateExecutionPlan.mockResolvedValue(existing)
      await act(async () => {
        root.render(<ExecutionPlansPanel projectId="proj-a" canManage scenarioOptions={[{ id: 's1', name: 'Checkout' }, { id: 's2', name: 'Browse' }]} />)
      })
      await flush()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
      })
      await flush()
      const scenarioSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Entry 1 scenario"]')!
      await act(async () => {
        scenarioSelect.value = 's2'
        scenarioSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await flush()
      expect(container.querySelector('[role="status"]')?.textContent).toBe('Parameter overrides for entry 1 were removed because its scenario changed.')
      expect(document.querySelector('[data-testid="entry-1-inputs-badge"]')?.textContent).toBe('1 data binding')
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Save')?.click()
      })
      await flush()
      const saved = plansApiMock.updateExecutionPlan.mock.calls[0][1] as { entries: ExecutionPlan['entries'] }
      expect(saved.entries[0].parameter_overrides).toBeUndefined()
      expect(saved.entries[0].data_pools).toEqual([liveBinding])
    })

    it('live binding on an entry is kept as saved', async () => {
      const liveBinding = {
        pool_id: '',
        alias: 'work',
        access_mode: 'live' as const,
        selection_strategy: 'lease' as const,
        scope: 'run' as const,
        live_options: { profile: 'native_queue' as const, seed_policy: 'empty' as const, columns: ['job_id'] },
      }
      const existing = plan({ revision: 2, entries: [{ order: 0, scenario_id: 's1', enabled: true, data_pools: [liveBinding] }] })
      plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [existing], count: 1 })
      plansApiMock.updateExecutionPlan.mockResolvedValue(existing)
      await act(async () => {
        root.render(<ExecutionPlansPanel projectId="proj-a" canManage scenarioOptions={[{ id: 's1', name: 'Checkout' }]} />)
      })
      await flush()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
      })
      await flush()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Save')?.click()
      })
      await flush()
      const saved = plansApiMock.updateExecutionPlan.mock.calls[0][1] as { entries: ExecutionPlan['entries'] }
      expect(saved.entries[0].data_pools).toEqual([liveBinding])
    })

    it('clearing existing parameter overrides removes them when applied and saved', async () => {
      sharedApiMock.getScenarioEffectiveInputs.mockResolvedValue(effectiveResponse)
      const existing = plan({
        revision: 2,
        entries: [{
          order: 0,
          scenario_id: 's1',
          enabled: true,
          parameter_overrides: { Buyers: { user: { selection: 'unique' } } },
        }],
      })
      plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [existing], count: 1 })
      plansApiMock.updateExecutionPlan.mockResolvedValue(plan({ revision: 3 }))
      await act(async () => {
        root.render(<ExecutionPlansPanel projectId="proj-a" canManage scenarioOptions={[{ id: 's1', name: 'Checkout' }]} />)
      })
      await flush()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
      })
      await flush()
      expect(document.querySelector('[data-testid="entry-1-inputs-badge"]')?.textContent).toBe('1 parameter override')
      await act(async () => {
        ;(document.querySelector('[data-testid="entry-1-inputs"]') as HTMLButtonElement).click()
      })
      await flush()
      const inputsDialog = document.querySelector('[data-testid="plan-entry-inputs-dialog"]') as HTMLElement
      await act(async () => {
        inputsDialog.querySelector<HTMLButtonElement>('button[aria-label="Reset user"]')?.click()
      })
      await flush()
      await act(async () => {
        Array.from(inputsDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply to entry')?.click()
      })
      await flush()
      expect(document.querySelector('[data-testid="entry-1-inputs-badge"]')).toBeNull()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Save')?.click()
      })
      await flush()
      const saved = plansApiMock.updateExecutionPlan.mock.calls[0][1] as { entries: ExecutionPlan['entries'] }
      expect(saved.entries[0].parameter_overrides).toBeUndefined()
    })

    it('shows checked.error with Retry and disables Apply when validation fails, and gates pool management via useCanManageDataPools', async () => {
      sharedApiMock.getAuthEffectiveAccess.mockResolvedValue({
        resources: [{ operations: [{ id: 'manage_data_pools', allowed: false }] }],
      })
      sharedApiMock.getScenarioEffectiveInputs
        .mockResolvedValueOnce(effectiveResponse)
        .mockRejectedValueOnce(new Error('More than 10000 values in override'))
      plansApiMock.listExecutionPlans.mockResolvedValue({ execution_plans: [plan({ revision: 2 })], count: 1 })

      await act(async () => {
        root.render(<ExecutionPlansPanel projectId="proj-a" canManage canAdmin scenarioOptions={[{ id: 's1', name: 'Checkout' }]} />)
      })
      await flush()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
      })
      await flush()
      await act(async () => {
        ;(document.querySelector('[data-testid="entry-1-inputs"]') as HTMLButtonElement).click()
      })
      await flush()

      const inputsDialog = document.querySelector('[data-testid="plan-entry-inputs-dialog"]') as HTMLElement
      // Bind "orders" -> opens pool preview & import fieldset gated by manage_data_pools: false
      await act(async () => {
        inputsDialog.querySelector<HTMLButtonElement>('button[aria-label="Bind orders"]')?.click()
      })
      await flush()
      const poolSelect = [...inputsDialog.querySelectorAll('label')].find(l => l.querySelector('span')?.textContent === 'Data pool')?.querySelector('select') as HTMLSelectElement
      await act(async () => {
        poolSelect.value = 'pool-1'
        poolSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await flush()
      const preview = [...inputsDialog.querySelectorAll('summary')].find(el => el.textContent === 'Preview rows and import CSV')!.parentElement as HTMLDetailsElement
      await act(async () => {
        preview.open = true
        preview.dispatchEvent(new Event('toggle'))
      })
      await flush()
      const csvFieldset = preview.querySelector('fieldset') as HTMLFieldSetElement
      expect(csvFieldset.disabled).toBe(true)
      expect(preview.textContent).toContain('Importing rows requires data-pool management permission.')

      // Trigger debounced validation call that fails -> error Notice + Retry + disabled Apply to entry
      vi.useFakeTimers()
      try {
        await act(async () => {
          inputsDialog.querySelector<HTMLButtonElement>('button[aria-label="Edit user"]')?.click()
        })
        const overrideDialog = document.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
        await act(async () => {
          Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'stub change')?.click()
        })
        await act(async () => {
          Array.from(overrideDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply')?.click()
        })
        await act(async () => {
          await vi.advanceTimersByTimeAsync(650)
          await Promise.resolve()
          await Promise.resolve()
        })
      } finally {
        vi.useRealTimers()
      }

      const checkNotice = inputsDialog.querySelector('.ux-notice-error[role="alert"]')
      expect(checkNotice?.textContent).toContain('More than 10000 values in override')
      const applyBtn = Array.from(inputsDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply to entry')!
      expect(applyBtn.disabled).toBe(true)

      sharedApiMock.getScenarioEffectiveInputs.mockResolvedValueOnce(effectiveResponse)
      await act(async () => {
        Array.from(checkNotice!.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Retry')?.click()
      })
      await flush()
      expect(inputsDialog.querySelector('.ux-notice-error')).toBeNull()
      expect(applyBtn.disabled).toBe(false)
    })
  })

  it('tracks active run mode filters accurately in LibraryToolbar filterCount', async () => {
    plansApiMock.listExecutionPlans.mockResolvedValue({
      execution_plans: [plan({ id: 'p1', name: 'nightly', run_mode: 'sequential' }), plan({ id: 'p2', name: 'burst', run_mode: 'parallel' })],
      count: 2,
    })

    await act(async () => {
      root.render(<ExecutionPlansPanel projectId="proj-a" canManage />)
    })
    await flush()

    const filtersToggle = container.querySelector<HTMLButtonElement>('button.ux-library-filters-toggle')!
    expect(filtersToggle).not.toBeNull()
    expect(filtersToggle.querySelector('.ux-library-filters-count')).toBeNull()

    await act(async () => { filtersToggle.click() })
    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Filter execution plans by run mode"]')!
    await act(async () => {
      select.value = 'parallel'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(filtersToggle.querySelector('.ux-library-filters-count')?.textContent).toBe('1')

    await act(async () => {
      select.value = 'all'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(filtersToggle.querySelector('.ux-library-filters-count')).toBeNull()
  })
})
