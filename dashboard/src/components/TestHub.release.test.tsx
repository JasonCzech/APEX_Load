// @vitest-environment jsdom

// The scenario builder's Release picker (#363): a save changes the scenario's
// release assignment only when the author changed the picker, changes only the
// release the picker showed, and "Add" creates a release without leaving the builder.

import { act } from 'react'
import type { ReactNode } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { type StoredScript, type StoredScenario } from '../types'
import TestHub from './TestHub'
import { withScenarioAuthoring } from '../test/scenarioAuthoringFixtures'
import { ApplicationContext, type ApplicationContextValue } from '../hooks/applicationContext'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  listScenarioDrafts: vi.fn(async () => ({ drafts: [] as Array<Record<string, unknown>>, count: 0 })),
  getScenarioDraft: vi.fn(),
  createScenarioDraft: vi.fn(async (projectId: string, draft: { name?: string; scenario_id?: string; document?: unknown }) => ({ id: 'scenario-draft-1', project_id: projectId, name: draft.name || 'Untitled scenario', scenario_id: draft.scenario_id, revision: 1, created_at: '', updated_at: '', document: draft.document })),
  updateScenarioDraft: vi.fn(async (projectId: string, id: string, draft: { name?: string; revision: number; document?: unknown }) => ({ id, project_id: projectId, name: draft.name || 'Untitled scenario', revision: draft.revision + 1, created_at: '', updated_at: '', document: draft.document })),
  deleteScenarioDraft: vi.fn(async (_projectId: string, id: string) => ({ deleted: id })),
  listScenarios: vi.fn(),
  listScripts: vi.fn(),
  listDataPools: vi.fn(),
  createDataPool: vi.fn(),
  createDataPoolRow: vi.fn(),
  listLoadModelTemplates: vi.fn(),
  getLoadModelSupportMatrix: vi.fn(),
  validateScenarioLoadModel: vi.fn(),
  getScenarioValidationContext: vi.fn(),
  estimateTest: vi.fn(),
  createScenario: vi.fn(),
  createScenarioKeyed: vi.fn(async (...args: [data: unknown, key?: string]) => ({ kind: 'created' as const, resource: await apiMock.createScenario(args[0]) })),
  getScenario: vi.fn(),
  getScenarioEffectiveInputs: vi.fn(),
  updateScenario: vi.fn(),
  deleteScenario: vi.fn(),
  listScenarioResults: vi.fn(),
  getAuthEffectiveAccess: vi.fn(),
  getSystemInventory: vi.fn(),
  getConfigDefaults: vi.fn().mockResolvedValue({ config: {} }),
  getTrafficProfileSources: vi.fn(),
  analyzeCSVDriven: vi.fn(),
  deriveCSVDriven: vi.fn(),
  getScript: vi.fn(),
  replaceLibraryAssignment: vi.fn(),
  createProjectRelease: vi.fn(),
}

const libraryApiMock = {
  listRemotes: vi.fn(),
  localCatalog: vi.fn(),
  remoteCatalog: vi.fn(),
  pullRemoteItem: vi.fn(),
  pushLocalItem: vi.fn(),
  compareItems: vi.fn(),
}

const projectState = vi.hoisted(() => ({
  activeProject: { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' } as { id: string; name: string; created_at: string; updated_at: string } | null,
}))

vi.mock('../hooks/useApi', () => ({ useApi: () => apiMock }))
vi.mock('../hooks/api/useLibraryApi', () => ({ useLibraryApi: () => libraryApiMock }))
vi.mock('../hooks/useProject', () => ({ useProject: () => projectState }))
vi.mock('../hooks/api/analysisPoliciesApi', () => ({ analysisPoliciesApi: { list: async () => [] } }))
vi.mock('./ScriptsPage', () => ({
  default: ({ onScriptSaved }: { onScriptSaved: (script: StoredScript) => void }) => (
    <section aria-label="Embedded script authoring"><button onClick={() => onScriptSaved({ id: 'x', name: 'x', protocol: 'http', version: '1', created_at: '' })}>noop</button></section>
  ),
}))
vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  const MockChart = ({ children }: { children?: ReactNode }) => <svg>{children}</svg>
  return {
    Area: () => <path />, CartesianGrid: Mock, ComposedChart: MockChart, Legend: Mock, Line: () => <path />, LineChart: MockChart,
    ReferenceArea: Mock, ReferenceLine: Mock, ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
    Tooltip: () => <g />, XAxis: () => <g />, YAxis: () => <g />,
  }
})

const assignment = {
  application: { id: 'app-1', name: 'Storefront' },
  releases: [{ id: 'rel-1', name: 'R1', application_id: 'app-1' }],
  revision: 2,
}

const scenarioS: StoredScenario = {
  id: 'scenario-s', name: 'Checkout', duration: '5m', project_id: 'project-1',
  scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
  created_at: '2026-05-12T00:00:00Z', updated_at: '2026-05-12T00:00:00Z', script_count: 1,
  library_assignment: assignment,
} as StoredScenario

const workspace = {
  applications: [{ id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '', updated_at: '' }],
  applicationsLoading: false, applicationsError: '',
  releases: [
    { id: 'rel-1', application_id: 'app-1', name: 'R1', created_at: '', updated_at: '' },
    { id: 'rel-2', application_id: 'app-1', name: 'R2', created_at: '', updated_at: '' },
    { id: 'rel-3', application_id: 'app-1', name: 'R3', created_at: '', updated_at: '' },
  ],
  releasesLoading: false, releasesError: '',
  activeApplication: { id: 'app-1', project_id: 'project-1', name: 'Storefront', created_at: '', updated_at: '' },
  activeRelease: null,
  setActiveApplication: vi.fn(), setActiveRelease: vi.fn(), removeApplication: vi.fn(), removeRelease: vi.fn(),
  refreshApplications: vi.fn(async () => {}), refreshReleases: vi.fn(async () => {}),
  createAndSelectApplication: vi.fn(), createAndSelectRelease: vi.fn(async () => null),
} as unknown as ApplicationContextValue

async function flushPromises() {
  await act(async () => { await Promise.resolve(); await Promise.resolve() })
}
async function flushTimeouts() {
  await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 0)) })
}
function setInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}
function setSelectValue(select: HTMLSelectElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(select), 'value')?.set
  setter?.call(select, value)
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('TestHub scenario release picker', () => {
  let container: HTMLDivElement
  let root: Root

  const render = async () => {
    await act(async () => root.render(
      <ApplicationContext.Provider value={workspace}><TestHub testStatuses={{}} onSelectTest={vi.fn()} /></ApplicationContext.Provider>,
    ))
    await flushPromises()
    await flushTimeouts()
  }
  const clickButton = async (text: string, exact = false) => {
    const button = Array.from(container.querySelectorAll('button')).find(item => exact ? item.textContent === text : item.textContent?.includes(text))
    expect(button, text).toBeTruthy()
    await act(async () => { button!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    await flushTimeouts()
  }
  const selectFirstScenarioRow = async () => {
    const row = container.querySelector<HTMLTableRowElement>('.scenario-library-table tbody tr.clickable-row')
    expect(row).not.toBeNull()
    await act(async () => { row!.click() })
    await flushPromises()
    await flushTimeouts()
  }
  const nameInput = () => container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!
  const releaseSelect = () => Array.from(container.querySelectorAll('label')).find(label => label.querySelector('span')?.textContent === 'Release')?.querySelector('select') as HTMLSelectElement | undefined

  beforeEach(() => {
    sessionStorage.clear()
    localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenarioS], count: 1 })
    apiMock.listScenarioDrafts.mockResolvedValue({ drafts: [], count: 0 })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({ groups: [], issues: [] })
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' }], count: 1 })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [], count: 0 })
    apiMock.getTrafficProfileSources.mockResolvedValue({ sources: [], limits: { upload_bytes: 25, derive_bytes: 8, upstream_bytes: 16, points_per_series: 10_000, points_per_profile: 50_000 } })
    apiMock.listLoadModelTemplates.mockResolvedValue({ templates: [], count: 0 })
    apiMock.getLoadModelSupportMatrix.mockResolvedValue({ support_matrix: [], status_counts: {}, notes: [] })
    apiMock.validateScenarioLoadModel.mockResolvedValue({ status: 'ready', status_counts: {}, total_vusers: 10, items: [] })
    apiMock.estimateTest.mockResolvedValue({ duration: '1m', groups: [], assignment: { mode: 'auto' } })
    // Durable reads return the listed scenario, release assignment included.
    apiMock.getScenario.mockImplementation(async (id: string) => withScenarioAuthoring({ ...scenarioS, id }, 'a'))
    // The controller decorates the update response with library_assignment
    // (pkg/api/handlers_scenarios.go scenarioLibraryAssignments).
    apiMock.updateScenario.mockImplementation(async (id: string, payload: { name?: string }) =>
      withScenarioAuthoring({ ...scenarioS, id, name: payload?.name || scenarioS.name, library_assignment: assignment }, 'b'))
    apiMock.replaceLibraryAssignment.mockResolvedValue({ ...assignment, releases: [], revision: 3 })
    apiMock.listScenarioResults.mockResolvedValue({ tests: [], count: 0 })
    libraryApiMock.listRemotes.mockResolvedValue({ remotes: [], count: 0 })
    libraryApiMock.localCatalog.mockResolvedValue({ items: [], count: 0 })
    libraryApiMock.remoteCatalog.mockResolvedValue({ catalog: { items: [], count: 0 } })
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: false, authenticated: false,
      resources: [{ id: 'tests_and_scenarios', name: 'Tests and Scenarios', description: '', operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: true }] }],
    })
    apiMock.getSystemInventory.mockResolvedValue({ execution_mode: 'distributed', controller: { id: 'c', status: 'ready', address: ':8080', version: 'dev', execution_mode: 'distributed' }, generators: [] })
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
    vi.useRealTimers()
  })

  it('keeps the release of a resumed edit and shows it again', async () => {
    await render()
    await clickButton('Edit', true)
    // Opened through Edit, the picker shows the scenario's release.
    expect(releaseSelect()?.value).toBe('rel-1')

    // Edit the name and let the browser checkpoint autosave.
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await act(async () => setInputValue(nameInput(), 'Local name'))
    await act(async () => { vi.advanceTimersByTime(2000) })
    vi.useRealTimers()
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1.scenario%3Ascenario-s')).toContain('Local name')

    // Reload, then "Resume draft" from this browser's unsaved work.
    await act(async () => root.unmount())
    root = createRoot(container)
    await render()
    await clickButton('Resume draft')
    expect(nameInput().value).toBe('Local name')
    expect(container.textContent).not.toContain('Resumed as a new scenario')
    expect(releaseSelect()?.value).toBe('rel-1')

    await clickButton('Save scenario')
    expect(apiMock.updateScenario).toHaveBeenCalledWith('scenario-s', expect.objectContaining({ name: 'Local name' }), expect.anything())
    // The release the author never touched survives.
    expect(apiMock.replaceLibraryAssignment).not.toHaveBeenCalled()
  })

  it('treats a pending "+ Add new release" choice as no change', async () => {
    await render()
    await clickButton('Edit', true)
    expect(releaseSelect()?.value).toBe('rel-1')
    await act(async () => setSelectValue(releaseSelect()!, '__new__'))
    await act(async () => setInputValue(nameInput(), 'Local name'))
    await clickButton('Save scenario')
    expect(apiMock.updateScenario).toHaveBeenCalledWith('scenario-s', expect.objectContaining({ name: 'Local name' }), expect.anything())
    expect(apiMock.replaceLibraryAssignment).not.toHaveBeenCalled()
  })

  it('replaces only the shown release of a scenario assigned to several', async () => {
    const several = {
      ...assignment,
      releases: [{ id: 'rel-1', name: 'R1', application_id: 'app-1' }, { id: 'rel-2', name: 'R2', application_id: 'app-1' }],
    }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [{ ...scenarioS, library_assignment: several }], count: 1 })
    apiMock.getScenario.mockImplementation(async (id: string) => withScenarioAuthoring({ ...scenarioS, id, library_assignment: several }, 'a'))
    apiMock.updateScenario.mockImplementation(async (id: string, payload: { name?: string }) =>
      withScenarioAuthoring({ ...scenarioS, id, name: payload?.name || scenarioS.name, library_assignment: several }, 'b'))
    await render()
    await clickButton('Edit', true)
    expect(releaseSelect()?.value).toBe('rel-1')
    await act(async () => setSelectValue(releaseSelect()!, 'rel-3'))
    await clickButton('Save scenario')
    expect(apiMock.replaceLibraryAssignment).toHaveBeenCalledTimes(1)
    expect(apiMock.replaceLibraryAssignment).toHaveBeenCalledWith('scenarios', 'scenario-s', 'app-1', ['rel-3', 'rel-2'], 2)

    // Clearing the picker removes only the release it showed.
    apiMock.replaceLibraryAssignment.mockClear()
    await act(async () => root.unmount())
    root = createRoot(container)
    sessionStorage.clear()
    localStorage.clear()
    await render()
    await clickButton('Edit', true)
    await act(async () => setSelectValue(releaseSelect()!, ''))
    await clickButton('Save scenario')
    expect(apiMock.replaceLibraryAssignment).toHaveBeenCalledWith('scenarios', 'scenario-s', 'app-1', ['rel-2'], 2)
  })

  it('starts a copy with the source release only when it belongs to the active application', async () => {
    await render()
    await selectFirstScenarioRow()
    await clickButton('Duplicate', true)
    expect(nameInput().value).toBe('Checkout (Copy)')
    expect(releaseSelect()?.value).toBe('rel-1')

    const otherApplication = { application: { id: 'app-2', name: 'Admin' }, releases: [{ id: 'rel-9', name: 'R9', application_id: 'app-2' }], revision: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [{ ...scenarioS, library_assignment: otherApplication }], count: 1 })
    await act(async () => root.unmount())
    root = createRoot(container)
    sessionStorage.clear()
    localStorage.clear()
    await render()
    await selectFirstScenarioRow()
    await clickButton('Duplicate', true)
    expect(nameInput().value).toBe('Checkout (Copy)')
    expect(releaseSelect()?.value).toBe('')
    // Saving the copy does not try to give it the other application's release.
    apiMock.createScenario.mockImplementation(async (payload: { name?: string }) =>
      withScenarioAuthoring({ ...scenarioS, id: 'scenario-copy', name: payload?.name || 'copy', library_assignment: undefined }, 'c'))
    await clickButton('Save scenario')
    expect(apiMock.createScenario).toHaveBeenCalled()
    expect(apiMock.replaceLibraryAssignment).not.toHaveBeenCalled()
  })

  it('adds a new release from the builder without selecting it as the workspace release', async () => {
    apiMock.createProjectRelease.mockResolvedValue({ id: 'family-1', group_id: 'family-1', member_ids: { 'app-1': 'rel-new' }, application_id: 'app-1', name: 'R-new', created_at: '', updated_at: '' })
    await render()
    await clickButton('Edit', true)
    await act(async () => setSelectValue(releaseSelect()!, '__new__'))
    const newName = container.querySelector<HTMLInputElement>('input[aria-label="New release name"]')!
    await act(async () => setInputValue(newName, 'R-new'))
    await clickButton('Add', true)
    expect(apiMock.createProjectRelease).toHaveBeenCalledWith('project-1', { name: 'R-new', application_id: 'app-1' })
    // Selecting it as the workspace release would leave the builder unguarded.
    expect(workspace.createAndSelectRelease).not.toHaveBeenCalled()
    expect(workspace.setActiveRelease).not.toHaveBeenCalled()
    expect(workspace.refreshReleases).toHaveBeenCalledWith('app-1', { preserveRelease: expect.objectContaining({ id: 'rel-new', application_id: 'app-1' }) })
    // Still in the builder, and the save assigns the new release in place of the shown one.
    expect(nameInput()).toBeTruthy()
    await clickButton('Save scenario')
    expect(apiMock.replaceLibraryAssignment).toHaveBeenCalledWith('scenarios', 'scenario-s', 'app-1', ['rel-new'], 2)
  })
})
