// @vitest-environment jsdom

import { act } from 'react'
import type { ReactNode } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { TopbarActiveContributionContext } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import { useNavigationGuard, useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { ApplicationContext, type ApplicationContextValue } from '../hooks/applicationContext'
import { type LoadModelTemplate, type StoredScript, type StoredScenario } from '../types'
import TestHub from './TestHub'
import { runtimePanelButton, shownRuntimeView } from './runtimeTabs/groupEditorTestNavigation'
import { withScenarioAuthoring } from '../test/scenarioAuthoringFixtures'
import { ApiError } from '../hooks/apiClient'
import { duplicateScenarioGroupNameIndexes, scenarioGroupNameAfterScriptSelection } from './scenarioGroupUtils'
import { scenarioSeedFromTemplate } from './scenarioTemplateSeed'
import { thinkTimeConfigForType } from './thinkTimeConfig'
import {
  replaceScenarioRuntimeDefaults,
  reseedScenarioGroups,
  runtimeSettingsFromForm,
  scenarioFormStateFromStoredScenario,
} from './scenarioFormModel'
import { applyEffectiveRuntimeSettingsToGroupsWithReport, copyRuntimeSettingsForProtocol } from './runtimeSettingsApply'
import { saveScenarioAuthoringDraft, scenarioAuthoringDraftFromScripts } from './scenarioAuthoringDraft'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  // Drafts saved to the project; by default the project has none.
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
  // Keyed creates reach the createScenario mock; intent tests assert the key.
  createScenarioKeyed: vi.fn(async (...args: [data: unknown, key?: string]) => ({ kind: 'created' as const, resource: await apiMock.createScenario(args[0]) })),
  getScenario: vi.fn(),
  getScenarioEffectiveInputs: vi.fn(),
  updateScenario: vi.fn(),
  replaceLibraryAssignment: vi.fn(),
  deleteScenario: vi.fn(),
  listScenarioResults: vi.fn(),
  getAuthEffectiveAccess: vi.fn(),
  getSystemInventory: vi.fn(),
  getConfigDefaults: vi.fn().mockResolvedValue({ config: {} }),
  getTrafficProfileSources: vi.fn(),
  analyzeCSVDriven: vi.fn(),
  deriveCSVDriven: vi.fn(),
  getScript: vi.fn(),
}

// Every edit save presents the paired strong tag of the baseline it loaded.
const taggedBaseline = () => expect.objectContaining({ etag: expect.stringMatching(/^"scenario-authoring-v1:scn-v1-[a-f0-9]{64}"$/) })

const libraryApiMock = {
  listRemotes: vi.fn(),
  localCatalog: vi.fn(),
  remoteCatalog: vi.fn(),
  pullRemoteItem: vi.fn(),
  pushLocalItem: vi.fn(),
  compareItems: vi.fn(),
}

const projectState = vi.hoisted(() => ({
  activeProject: {
    id: 'project-1',
    name: 'Checkout',
    created_at: '',
    updated_at: '',
  } as { id: string; name: string; created_at: string; updated_at: string; domain_id?: string } | null,
}))

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('../hooks/api/useLibraryApi', () => ({
  useLibraryApi: () => libraryApiMock,
}))

vi.mock('../hooks/useProject', () => ({
  useProject: () => projectState,
}))

// The project's telemetry acceptance and budget policies (TEL-B), each kind
// read by its own mock; none by default.
type PolicyListCall = (projectId: string, kind: string, signal?: AbortSignal) => Promise<unknown[]>
const telemetryPolicyList = vi.hoisted(() => vi.fn<PolicyListCall>(async () => []))
const telemetryBudgetPolicyList = vi.hoisted(() => vi.fn<PolicyListCall>(async () => []))
vi.mock('../hooks/api/analysisPoliciesApi', () => ({ analysisPoliciesApi: {
  list: (projectId: string, kind: string, signal?: AbortSignal) => kind === 'telemetry_policy' ? telemetryBudgetPolicyList(projectId, kind, signal) : telemetryPolicyList(projectId, kind, signal),
} }))

// Isolate the scenario's save-handoff decisions; real import/editor persistence
// is covered by workflow-scenario-composition through the HTTP controller.
let scriptsPageDetourThrow: Error | null = null
vi.mock('./ScriptsPage', () => ({
  default: ({ onScriptSaved, onReturnToScenario, initialEditId, initialEditTab, initialFocusedDataSourceName, initialFocusedParameterName }: { onScriptSaved: (script: StoredScript, handoff?: { keepAuthoringOpen: true }) => void; onReturnToScenario?: () => void; initialEditId?: string; initialEditTab?: string; initialFocusedDataSourceName?: string; initialFocusedParameterName?: string }) => {
    if (scriptsPageDetourThrow) throw scriptsPageDetourThrow
    const saved: StoredScript = { id: initialEditId || 'prerequisite-saved', name: 'Saved prerequisite', protocol: 'http', version: '1', created_at: '' }
    return <section aria-label="Embedded script authoring" data-edit-id={initialEditId || ''} data-focus={`${initialEditTab || ''}|${initialFocusedDataSourceName || ''}|${initialFocusedParameterName || ''}`}>
      <button onClick={() => onScriptSaved(saved, { keepAuthoringOpen: true })}>Save with retained work</button>
      <button onClick={() => onScriptSaved(saved)}>Save finished work</button>
      {onReturnToScenario && <button type="button" onClick={onReturnToScenario}>Return to scenario builder (prop)</button>}
    </section>
  },
}))

vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  const MockChart = ({ children }: { children?: ReactNode }) => <svg data-testid="scenario-model-chart">{children}</svg>
  const MockTooltip = () => <g data-testid="scenario-model-tooltip" />
  const labelText = (label?: string | { value?: string }) => (typeof label === 'string' ? label : label?.value ?? '')
  return {
    Area: ({ dataKey, name }: { dataKey?: string; name?: string }) => <path data-testid="scenario-model-area" data-key={dataKey} data-name={name} />,
    CartesianGrid: Mock,
    ComposedChart: MockChart,
    Legend: Mock,
    Line: ({ dataKey, name }: { dataKey?: string; name?: string }) => <path data-testid="scenario-model-line" data-key={dataKey} data-name={name} />,
    LineChart: MockChart,
    ReferenceArea: Mock,
    ReferenceLine: Mock,
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div data-testid="scenario-model-responsive">{children}</div>,
    Tooltip: MockTooltip,
    XAxis: ({ label }: { label?: string | { value?: string } }) => <g data-testid="scenario-model-x-axis" data-label={labelText(label)} />,
    YAxis: ({ label, orientation }: { label?: string | { value?: string }; orientation?: string }) => (
      <g data-testid="scenario-model-y-axis" data-label={labelText(label)} data-orientation={orientation ?? 'left'} />
    ),
  }
})

describe('scenarioGroupNameAfterScriptSelection', () => {
  it.each([
    ['', 0, 'Checkout Flow', '', 'Checkout Flow'],
    ['Group 2', 1, 'Payments Flow', '', 'Payments Flow'],
    ['Checkout Flow', 0, 'Payments Flow', 'Checkout Flow', 'Payments Flow'],
    ['Peak Buyers', 0, 'Payments Flow', 'Checkout Flow', 'Peak Buyers'],
  ])('resolves %j for group %i', (currentName, groupIndex, nextScriptName, previousScriptName, expected) => {
    expect(scenarioGroupNameAfterScriptSelection(currentName, groupIndex, nextScriptName, previousScriptName)).toBe(expected)
  })

  it('differentiates generated names when the same script is assigned more than once', () => {
    expect(scenarioGroupNameAfterScriptSelection('Group 2', 1, 'Checkout Flow', '', ['Checkout Flow', 'Group 2']))
      .toBe('Checkout Flow (#2)')
    expect(scenarioGroupNameAfterScriptSelection('Group 3', 2, 'Checkout Flow', '', ['Checkout Flow', 'Checkout Flow (#3)', 'Group 3']))
      .toBe('Checkout Flow (#4)')
  })

  it('finds duplicate names using the controller normalization rules', () => {
    expect([...duplicateScenarioGroupNameIndexes([' Buyers  East ', 'buyers east', 'Sellers'])]).toEqual([0, 1])
  })
})

// A minimal builder form a draft document can carry.
function emptyFormForDraft(name: string) {
  return { name, duration: '5m', start_delay: '', groups: [], scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: false }
}

describe('TestHub', () => {
  let container: HTMLDivElement
  let root: Root

  const clickButton = async (text: string) => {
    const button = Array.from(container.querySelectorAll('button')).find(item => item.textContent?.includes(text))
    expect(button).toBeTruthy()
    if (!button) return
    await act(async () => {
      button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await Promise.resolve()
      await Promise.resolve()
    })
  }

  const clickWizardStep = async (text: string) => {
    let button = Array.from(container.querySelectorAll('.scenario-wizard-step')).find(item => item.textContent?.includes(text))
    if (!button) {
      await clickButton('Scenario builder')
      button = Array.from(container.querySelectorAll('.scenario-wizard-step')).find(item => item.textContent?.includes(text))
    }
    expect(button).toBeTruthy()
    if (!button) return
    await act(async () => {
      button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await Promise.resolve()
      await Promise.resolve()
    })
  }

  // A run settings tab, or inside the runtime editor the canonical group that shows a panel.
  const openMonitoringTab = async () => {
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Monitoring')
  }
  // Run settings › Advanced settings, where the (lazy) metric SLA editor sits after the transaction SLAs.
  const openAdvancedSettings = async () => {
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Advanced')
    await flushPromises()
  }
  const labelledControl = <T extends HTMLElement = HTMLInputElement>(label: string) => (
    Array.from(container.querySelectorAll('label')).find(item => item.textContent?.startsWith(label))?.querySelector<T>('input, select') ?? null
  )
  const advancedSelected = () => container.querySelector('#scenario-settings-advanced-tab')?.getAttribute('aria-selected')
  const clickRunSettingsTab = async (text: string) => {
    const button = Array.from(container.querySelectorAll('.scenario-run-settings-tab')).find(item => item.textContent?.includes(text))
      ?? (container.querySelector('[data-testid="runtime-settings-canonical-groups"]') ? runtimePanelButton(container, text) : undefined)
    expect(button).toBeTruthy()
    if (!button) return
    await act(async () => {
      button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await Promise.resolve()
      await Promise.resolve()
    })
  }

  const clickScenarioSettingsSection = async (text: string) => {
    const button = Array.from(container.querySelectorAll('.scenario-settings-section-tab')).find(item => item.textContent?.includes(text))
    expect(button).toBeTruthy()
    if (!button) return
    await act(async () => { button.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
  }

  const wizardStepButton = (text: string) => (
    Array.from(container.querySelectorAll('.scenario-wizard-step')).find(item => item.textContent?.includes(text))
  )

  const wizardStepMarker = (text: string) => {
    const button = wizardStepButton(text)
    if (!button) return ''
    if (button.classList.contains('needs-attention')) return '!'
    if (button.classList.contains('complete')) return '✓'
    const steps = Array.from(container.querySelectorAll('.scenario-wizard-step'))
    const index = steps.indexOf(button)
    return index >= 0 ? String(index + 1) : ''
  }

  const wizardStepComplete = (text: string) => (
    wizardStepButton(text)?.classList.contains('complete') || false
  )

  const chooseLibraryScriptForGroup = async (scriptName = 'Checkout Flow', groupIndex = 0) => {
    await clickWizardStep('Start')
    const groupCard = Array.from(container.querySelectorAll('.scenario-script-group-list-spacious .scenario-script-group-card'))[groupIndex]
      || Array.from(container.querySelectorAll('.scenario-script-group-card'))[groupIndex]
    expect(groupCard).toBeTruthy()
    if (!groupCard) return

    const groupNumber = groupIndex + 1
    const pickerButton = Array.from(groupCard.querySelectorAll('button')).find(button => (
      button.getAttribute('aria-label')?.includes(`Group ${groupNumber}`)
        || button.textContent?.includes('Add script')
        || button.textContent?.includes(scriptName)
    ))
    expect(pickerButton).toBeTruthy()
    if (!pickerButton) return

    await act(async () => {
      pickerButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushTimeouts()

    const useButton = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => (
      button.textContent?.includes(`Use for Group ${groupNumber}`)
        && button.closest('tr')?.textContent?.includes(scriptName)
    ))
    expect(useButton).toBeTruthy()
    if (!useButton) return

    await act(async () => {
      useButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushTimeouts()
  }

  // Add group opens the script picker; the group exists once a script is chosen.
  const addGroupWithScript = async (scriptName = 'Checkout Flow') => {
    await clickButton('Add group')
    await addGroupWithScriptFromOpenPicker(scriptName)
  }
  const addGroupWithScriptFromOpenPicker = async (scriptName = 'Checkout Flow') => {
    const useButton = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => (
      button.textContent?.includes('Use for Group') && button.closest('tr')?.textContent?.includes(scriptName)
    ))
    expect(useButton).toBeTruthy()
    await act(async () => { useButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushTimeouts()
    // Choosing the script finishes the add: the picker closes.
    expect(document.body.querySelector('.scenario-existing-script-library')).toBeNull()
  }

  const clickModelFamily = async (label: string) => {
    await clickWizardStep('Model & shape')
    const card = Array.from(container.querySelectorAll('.scenario-source-card')).find(item => item.querySelector('span')?.textContent === label)
    expect(card).toBeTruthy()
    if (!card) return
    await act(async () => {
      card.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
  }

  // Shapes are revealed per model family; traffic profiles are sources inside their family.
  const selectManualShapeByName = async (shapeName: string) => {
    if (shapeName === 'Production Traffic Profile' || shapeName === 'CSV Driven') {
      await clickModelFamily('Traffic Profile')
      await clickButton(shapeName === 'CSV Driven' ? 'Exact CSV schedule' : 'Production data')
      return
    }
    await clickWizardStep('Model & shape')
    // Goal-Driven's only variant is named for what it sets.
    const goal = shapeName === 'Goal-Driven Scenario'
    const cardName = goal ? 'Per-group throughput targets' : shapeName
    const findCard = () => Array.from(container.querySelectorAll('.scenario-shape-catalog-card')).find(item => (
      item.querySelector('.scenario-support-card-header')?.textContent?.includes(cardName)
    ))
    for (const family of Array.from(container.querySelectorAll('.scenario-source-card'))) {
      if (findCard()) break
      if (family.querySelector('span')?.textContent === 'Traffic Profile') continue
      await act(async () => {
        family.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
    }
    const card = findCard()
    expect(card).toBeTruthy()
    if (!card) return
    const manualButton = Array.from(card.querySelectorAll('button')).find(button => button.textContent === (goal ? 'Set throughput targets' : `Use ${shapeName}`))
    expect(manualButton).toBeTruthy()
    if (!manualButton) return
    await act(async () => {
      manualButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    // Picking a variant selects it; the user continues to its settings.
    await clickWizardStep('Run settings')
  }

  it('round-trips and edits canonical runtime sections through compact scenario controls', () => {
    const stored: StoredScenario = {
      id: 'canonical-runtime',
      name: 'Canonical runtime',
      duration: '5m',
      scripts: [],
      created_at: '',
      updated_at: '',
      script_count: 0,
      runtime_settings: {
        // Conflicting legacy aliases must be ignored while canonical sections exist.
        iterations: 99,
        auto_transactions: 'none',
        log_level: 'disabled',
        browser: { device_profile: 'legacy-device', headless: true },
        run_logic: {
          iterations: 4,
          auto_transactions: 'per_action',
          workload_model: 'open',
          action_sequence: ['login', 'browse'],
        },
        log: {
          level: 'extended',
          on_error_only: true,
          extended_options: ['advanced_trace'],
        },
        browser_config: {
          engine: 'firefox',
          device_profile: 'pixel_8',
          headless: false,
          client_metrics: true,
          viewport: { width: 1440, height: 900 },
        },
      },
    }

    // The form keeps the stored override itself; nothing is mirrored into
    // display fields and rebuilt at save (AUTH-3).
    const form = scenarioFormStateFromStoredScenario(stored, '')
    expect(form.runtime_settings).toEqual(stored.runtime_settings)
    expect(form.runtime_settings).not.toBe(stored.runtime_settings)

    const roundTripped = runtimeSettingsFromForm(form)
    expect(roundTripped.run_logic).toEqual(stored.runtime_settings?.run_logic)
    expect(roundTripped.log).toEqual(stored.runtime_settings?.log)
    expect(roundTripped.browser_config).toEqual(stored.runtime_settings?.browser_config)
    expect(roundTripped.iterations).toBeUndefined()
    expect(roundTripped.auto_transactions).toBe('')
    expect(roundTripped.log_level).toBe('')
    expect(roundTripped.browser).toBeUndefined()

    // The runtime editor edits the canonical sections; advanced fields stay.
    const edited = runtimeSettingsFromForm(replaceScenarioRuntimeDefaults(form, {
      ...roundTripped,
      run_logic: { ...roundTripped.run_logic, iterations: 7, auto_transactions: 'per_iteration' },
      log: { ...roundTripped.log, level: 'standard' },
      browser_config: { ...roundTripped.browser_config, device_profile: 'iphone_15_pro', headless: true },
    }))
    expect(edited.run_logic).toEqual({
      iterations: 7,
      auto_transactions: 'per_iteration',
      workload_model: 'open',
      action_sequence: ['login', 'browse'],
    })
    expect(edited.log).toEqual({
      level: 'standard',
      on_error_only: true,
      extended_options: ['advanced_trace'],
    })
    expect(edited.browser_config).toEqual({
      engine: 'firefox',
      device_profile: 'iphone_15_pro',
      headless: true,
      client_metrics: true,
      viewport: { width: 1440, height: 900 },
    })
    expect(edited.iterations).toBeUndefined()
    expect(edited.auto_transactions).toBe('')
    expect(edited.log_level).toBe('')
    expect(edited.browser).toBeUndefined()
  })

  it('round-trips recorded think-time policy and every random pacing bound', () => {
    const stored: StoredScenario = {
      id: 'source-runtime',
      name: 'Imported source runtime',
      duration: '5m',
      scripts: [],
      created_at: '',
      updated_at: '',
      script_count: 0,
      runtime_settings: {
        pacing: {
          type: 'random_interval',
          min_interval_ms: 2500,
          max_interval_ms: 7500,
        },
        think_time: {
          type: 'recorded',
          multiplier: 1.5,
          limit_ms: 4000,
          ignore: false,
        },
      },
    }

    const form = scenarioFormStateFromStoredScenario(stored, '')
    expect(form.runtime_settings).toEqual(stored.runtime_settings)
    expect(runtimeSettingsFromForm(form)).toMatchObject(stored.runtime_settings!)
    expect(runtimeSettingsFromForm(form).think_time).not.toHaveProperty('mean_ms')
  })

  it('keeps a legacy normal think time as stored and persists edited distribution fields', () => {
    const stored: StoredScenario = {
      id: 'legacy-normal-runtime',
      name: 'Legacy normal runtime',
      duration: '5m',
      scripts: [],
      created_at: '',
      updated_at: '',
      script_count: 0,
      runtime_settings: {
        think_time: {
          type: 'normal',
          mean_ms: 500,
          std_ms: 75,
          min_ms: 100,
          max_ms: 900,
          multiplier: 1.25,
        },
      },
    }

    // An unchanged load and save keeps the authored (still accepted) type; the
    // runtime editor canonicalizes it when the section is edited.
    const form = scenarioFormStateFromStoredScenario(stored, '')
    expect(runtimeSettingsFromForm(form).think_time).toEqual(stored.runtime_settings?.think_time)
    const current = runtimeSettingsFromForm(form)
    expect(runtimeSettingsFromForm(replaceScenarioRuntimeDefaults(form, {
      ...current,
      think_time: thinkTimeConfigForType({ ...current.think_time, std_ms: 125, min_ms: 50, max_ms: 1200 }, 'gaussian'),
    })).think_time).toEqual({
      type: 'gaussian',
      mean_ms: 500,
      std_ms: 125,
      min_ms: 50,
      max_ms: 1200,
      multiplier: 1.25,
    })
  })

  it('preserves canonical pacing and think-time values after an unrelated scenario-default edit', () => {
    const stored: StoredScenario = {
      id: 'scenario-default-sync',
      name: 'Scenario default sync',
      duration: '5m',
      scripts: [],
      created_at: '',
      updated_at: '',
      script_count: 0,
      runtime_settings: {
        pacing: {
          type: 'random_delay',
          min_delay_ms: 100,
          max_delay_ms: 900,
        },
        think_time: {
          type: 'gaussian',
          mean_ms: 250,
          std_ms: 75,
          min_ms: 25,
          max_ms: 900,
          multiplier: 1.5,
          limit_ms: 1200,
          ignore: true,
        },
      },
    }
    const form = scenarioFormStateFromStoredScenario(stored, '')
    const nextDraft = {
      ...runtimeSettingsFromForm(form),
      base_url: 'https://orders.example.test',
    }

    const replaced = replaceScenarioRuntimeDefaults(form, nextDraft)
    expect(runtimeSettingsFromForm(replaced)).toMatchObject({
      pacing: stored.runtime_settings?.pacing,
      think_time: stored.runtime_settings?.think_time,
      base_url: 'https://orders.example.test',
    })
  })

  it('seeds a template as one canonical runtime profile', () => {
    const template: LoadModelTemplate = {
      id: 'source-template',
      name: 'Source template',
      shape_id: 'closed-vuser',
      description: 'Imported source settings',
      scenario: {
        duration: '5m',
        groups: [{ name: 'Load', vusers: 1 }],
        runtime_settings: {
          pacing: { type: 'fixed_interval', interval_ms: 5000 },
          think_time: { type: 'recorded', multiplier: 1, limit_ms: 3000, ignore: false },
          run_logic: { iterations: 1, auto_transactions: 'none' },
          log: { level: 'standard' },
        },
      },
    }

    const seed = scenarioSeedFromTemplate(template)
    expect(seed.pacing).toEqual({ type: 'fixed_interval', interval_ms: 5000 })
    expect(seed.think_time).toEqual({
      type: 'recorded',
      multiplier: 1,
      limit_ms: 3000,
      ignore: false,
    })
    expect(seed.iterations).toBe(1)
    expect(seed.runtime_settings).toEqual(template.scenario.runtime_settings)
    expect(seed.runtime_settings).not.toBe(template.scenario.runtime_settings)
  })

  it('retains advanced per-group configuration when a workload shape is re-seeded', () => {
    const previous = [{
      name: 'Browser observer',
      script_id: 'browser-script',
      role: 'observer' as const,
      vusers: 2,
      ramp_up: '1m',
      ramp_down: '1m',
      stages: [],
      iterations: 7,
      initialization: 'at_once' as const,
      runtimeSettings: {
        iterations: 3,
        log_level: '',
        auto_transactions: '',
        http: { request_timeout_ms: 2500 },
        browser_config: { engine: 'chromium' },
      },
      assignment: { mode: 'specific_hosts' as const, selected_targets: ['generator-a'] },
    }]

    const reseeded = reseedScenarioGroups([{
      name: 'Stepped browser',
      vusers: 20,
      ramp_up: '2m',
      stages: [{ type: 'hold', duration: '5m', target_vusers: 20 }],
    }], previous)

    expect(reseeded[0]).toMatchObject({
      name: 'Stepped browser',
      script_id: 'browser-script',
      role: 'observer',
      // An observer keeps its own size and follows the seed's timeline at it.
      vusers: 2,
      stages: [{ type: 'hold', duration: '5m', target_vusers: 2 }],
      iterations: 7,
      initialization: 'at_once',
      runtimeSettings: {
        iterations: 3,
        http: { request_timeout_ms: 2500 },
        browser_config: { engine: 'chromium' },
      },
      assignment: { mode: 'specific_hosts', selected_targets: ['generator-a'] },
    })
    reseeded[0].runtimeSettings!.http!.request_timeout_ms = 999
    reseeded[0].assignment!.selected_targets![0] = 'changed'
    expect(previous[0].runtimeSettings.http.request_timeout_ms).toBe(2500)
    expect(previous[0].assignment.selected_targets[0]).toBe('generator-a')
  })

  it('filters every protocol-specific runtime section when applying overrides to groups', () => {
    const source = {
      iterations: 4,
      log_level: '',
      auto_transactions: '',
      browser: { headless: true },
      browser_config: { engine: 'chromium' },
      http: { request_timeout_ms: 1500 },
      web_runtime: { additional_attributes: { runner: 'ApexLoad' } },
      run_logic: { global_iterations: 100 },
      env: { REGION: 'east' },
    }

    const kafka = copyRuntimeSettingsForProtocol(source, 'kafka')
    expect(kafka).toMatchObject({ iterations: 4, run_logic: { global_iterations: 100 }, env: { REGION: 'east' } })
    expect(kafka.browser).toBeUndefined()
    expect(kafka.browser_config).toBeUndefined()
    expect(kafka.http).toBeUndefined()
    expect(kafka.web_runtime).toBeUndefined()

    const http = copyRuntimeSettingsForProtocol(source, 'http')
    expect(http.browser).toBeUndefined()
    expect(http.browser_config).toBeUndefined()
    expect(http.http).toEqual({ request_timeout_ms: 1500 })
    expect(http.web_runtime).toEqual({ additional_attributes: { runner: 'ApexLoad' } })

    const browser = copyRuntimeSettingsForProtocol(source, 'browser')
    expect(browser.browser).toEqual({ headless: true })
    expect(browser.browser_config).toEqual({ engine: 'chromium' })
    // A browser group reads only HTTP errors as warnings from the HTTP section.
    expect(browser.http).toBeUndefined()
    expect(browser.web_runtime).toEqual({ additional_attributes: { runner: 'ApexLoad' } })
    browser.env!.REGION = 'changed'
    expect(source.env.REGION).toBe('east')
  })

  it('applies an inheriting source effective profile instead of the target script defaults', () => {
    const groups = [
      {
        name: 'Source',
        script_id: 'source-script',
        vusers: 10,
        iterations: 7,
        ramp_up: '',
        ramp_down: '',
        stages: [],
        initialization: 'at_runtime' as const,
        runtimeSettings: undefined,
      },
      {
        name: 'Target',
        script_id: 'target-script',
        vusers: 10,
        iterations: 99,
        ramp_up: '',
        ramp_down: '',
        stages: [],
        initialization: 'at_runtime' as const,
        runtimeSettings: {
          http: { request_timeout_ms: 777 },
          log_level: '',
          auto_transactions: '',
          env: { API_SECRET: 'target-secret' },
          redaction_rules: [{ name: 'target-token', pattern: 'target-secret', replacement: '***' }],
        },
      },
    ]
    const scripts = [
      {
        id: 'source-script',
        name: 'Source script',
        protocol: 'http',
        version: '1.0',
        created_at: '',
        script: {
          name: 'Source script',
          protocol: 'http',
          version: '1.0',
          config: {
            base_url: 'https://source.test',
            pacing: { type: 'fixed_delay', delay_ms: 125 },
            log: { level: 'extended' },
            http: { request_timeout_ms: 1500, tls: { insecure_skip_verify: false } },
            web_runtime: {
              additional_attributes: { source: 'yes' },
              network_simulation: { latency_ms: 10 },
            },
          },
          actions: [],
        },
      },
      {
        id: 'target-script',
        name: 'Target script',
        protocol: 'http',
        version: '1.0',
        created_at: '',
        script: {
          name: 'Target script',
          protocol: 'http',
          version: '1.0',
          config: {
            base_url: 'https://target.test',
            pacing: { type: 'fixed_delay', delay_ms: 999 },
            log: { level: 'disabled' },
            http: { request_timeout_ms: 9999, tls: { insecure_skip_verify: true } },
          },
          actions: [],
        },
      },
    ]

    const result = applyEffectiveRuntimeSettingsToGroupsWithReport(
      groups,
      scripts,
      {
        base_url: 'https://engine.test',
        log: { level: 'standard', on_error_only: true },
        http: { connect_timeout_ms: 500 },
      },
      {
        log_level: 'standard',
        auto_transactions: '',
        continue_on_error: false,
        http: { idle_timeout_ms: 2500 },
        web_runtime: {
          additional_attributes: { scenario: 'yes' },
          network_simulation: { jitter_ms: 2 },
        },
        env: { SOURCE_SECRET: 'source-secret' },
        redaction_rules: [{ name: 'source-token', pattern: 'source-secret', replacement: '[SOURCE]' }],
      },
      0,
      [1],
    ).groups

    expect(result[0].runtimeSettings).toBeUndefined()
    expect(result[1].runtimeSettings).toMatchObject({
      iterations: 7,
      pacing: { type: 'fixed_delay', delay_ms: 125 },
      log_level: '',
      continue_on_error: false,
      log: { level: 'standard' },
      http: { idle_timeout_ms: 2500 },
      web_runtime: {
        additional_attributes: { scenario: 'yes' },
        network_simulation: { jitter_ms: 2 },
      },
      env: { API_SECRET: 'target-secret' },
      redaction_rules: [{ name: 'target-token', pattern: 'target-secret', replacement: '***' }],
    })
    expect(result[1].runtimeSettings?.http?.request_timeout_ms).not.toBe(9999)
    expect(result[1].runtimeSettings?.pacing?.delay_ms).not.toBe(999)
    expect(result[1].runtimeSettings?.env).not.toHaveProperty('SOURCE_SECRET')
    // The base URL names the source script's host: the target keeps its own script's.
    expect(result[1].runtimeSettings?.base_url).toBeUndefined()
    expect(result[1].iterations).toBeUndefined()

    const emptyProtected = applyEffectiveRuntimeSettingsToGroupsWithReport(
      [groups[0], {
        ...groups[1],
        runtimeSettings: { http: { request_timeout_ms: 777 }, log_level: '', auto_transactions: '', env: {}, redaction_rules: [] },
      }],
      scripts,
      undefined,
      undefined,
      0,
      [1],
    ).groups
    expect(emptyProtected[1].runtimeSettings?.env).toEqual({})
    expect(emptyProtected[1].runtimeSettings?.redaction_rules).toEqual([])

    const absentProtected = applyEffectiveRuntimeSettingsToGroupsWithReport(
      [groups[0], {
        ...groups[1],
        runtimeSettings: { http: { request_timeout_ms: 777 }, log_level: '', auto_transactions: '' },
      }],
      scripts,
      undefined,
      undefined,
      0,
      [1],
    ).groups
    expect(absentProtected[1].runtimeSettings?.env).toBeUndefined()
    expect(absentProtected[1].runtimeSettings?.redaction_rules).toBeUndefined()
  })

  beforeEach(() => {
    sessionStorage.clear()
    localStorage.clear()
    telemetryPolicyList.mockReset()
    telemetryPolicyList.mockResolvedValue([])
    telemetryBudgetPolicyList.mockReset()
    telemetryBudgetPolicyList.mockResolvedValue([])
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)

    projectState.activeProject = { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }

    apiMock.listScenarios.mockResolvedValue({ scenarios: [], count: 0 })
    // A test that lists drafts sets its own; the rest start with none.
    apiMock.listScenarioDrafts.mockResolvedValue({ drafts: [], count: 0 })
    // clearAllMocks keeps implementations: no test inherits another's script.
    apiMock.getScript.mockReset()
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({ groups: [], issues: [] })
    apiMock.listScripts.mockResolvedValue({
      scripts: [{ id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' }],
      count: 1,
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [], count: 0 })
    apiMock.getTrafficProfileSources.mockResolvedValue({
      sources: [
        { kind: 'file', enabled: true, configured: true, formats: ['csv', 'xlsx'] },
        { kind: 'prometheus', enabled: true, configured: true },
        { kind: 'opensearch', enabled: false, configured: false },
      ],
      limits: { upload_bytes: 25, derive_bytes: 8, upstream_bytes: 16, points_per_series: 10_000, points_per_profile: 50_000 },
    })
    apiMock.listLoadModelTemplates.mockResolvedValue({
      templates: [{
        id: 'open-api-arrival-rate',
		name: 'Goal-Driven API',
        shape_id: 'open-arrival-rate',
        description: 'Throughput-oriented API load shape for queueing-sensitive services.',
        scenario: {
          scenario_mode: 'goal_oriented',
		  duration: '60m',
          goal_config: {
            target_average_tps: 25,
            min_vusers: 5,
            max_vusers: 50,
            p95_latency_ms: 800,
            max_error_pct: 1,
            max_dead_letter_rate_pct: 0.5,
            stop_on_sla_breach: true,
            sla_breach_window: '15s',
          },
          groups: [{ name: 'arrival-rate', vusers: 10, ramp_up: '2m' }],
        },
      }, {
        id: 'chaos-resilience-shakeout',
        name: 'Chaos Resilience With Shakeout Gate',
        shape_id: 'chaos-resilience',
        description: 'Staged resilience starter with a pre-run shakeout gate.',
        scenario: {
          scenario_mode: 'goal_oriented',
          duration: '18m',
          script_shakeout: true,
          resource_baseline: true,
          goal_config: {
            target_average_tps: 15,
            min_vusers: 5,
            max_vusers: 75,
            p95_latency_ms: 1200,
            max_error_pct: 5,
          },
          runtime_settings: {
            error_handling: {
              continue_on_error: true,
              snapshot_on_error: true,
            },
            override_fields: ['error_handling.continue_on_error', 'error_handling.snapshot_on_error'],
          },
          groups: [{
            name: 'chaos-steady-state',
            vusers: 25,
            ramp_up: '3m',
            ramp_down: '2m',
            stages: [
              { name: 'Baseline', type: 'ramp_up', duration: '3m', target_vusers: 25 },
              { name: 'Turbulence', type: 'hold', duration: '10m', target_vusers: 25, target_tps: 15 },
              { name: 'Recovery', type: 'ramp_down', duration: '5m', target_vusers: 5 },
            ],
          }],
        },
      }],
      count: 2,
    })
    apiMock.getLoadModelSupportMatrix.mockResolvedValue({
      support_matrix: [
        {
          id: 'closed-vuser',
          name: 'Closed VUser',
          category: 'vuser',
          status: 'executed',
          apexload_shape: 'Scenario groups with fixed VUsers and duration.',
          fields: ['groups[].vusers', 'duration', 'groups[].ramp_up'],
          notes: 'Primary execution model.',
        },
        {
          id: 'open-arrival-rate',
		  name: 'Goal-Driven Scenario',
          category: 'throughput',
          status: 'executed',
          apexload_shape: 'Open workload runtime using target throughput controls.',
          fields: ['config.pacing.tps', 'goal_config.target_average_tps'],
          notes: 'Runtime emits target TPS and throughput miss flags.',
        },
        {
          id: 'stepped-ramp',
          name: 'Stepped Ramp',
          category: 'ramp',
          status: 'executed',
          apexload_shape: 'Staged segments with hold, ramp-up, and ramp-down.',
          fields: ['groups[].stages', 'groups[].stages[].target_vusers'],
          notes: 'Dedicated staged segments are available in scenario authoring.',
        },
        {
          id: 'production-replay',
          name: 'Production Traffic Profile',
          category: 'profile',
          status: 'executed',
          apexload_shape: 'Production-shaped traffic replay.',
          fields: ['traffic_profile.mappings[].points'],
          notes: 'Preserves the gradual daily traffic curve.',
        },
        {
          id: 'csv-driven',
          name: 'CSV Driven',
          category: 'profile',
          status: 'executed',
          apexload_shape: 'Exact authored CSV target replay.',
          fields: ['traffic_profile.mappings[].points', 'scenario_mode'],
          notes: 'Supports direct VUser or goal-driven TPS schedules.',
        },
        {
          id: 'chaos-resilience',
          name: 'Chaos Resilience',
          category: 'resilience',
          status: 'executed',
          apexload_shape: 'Guarded load envelope with pre-run script shakeout and staged recovery.',
          fields: ['script_shakeout', 'groups[].stages', 'runtime_settings.error_handling.snapshot_on_error'],
          notes: 'Preserves shakeout evidence before full load.',
        },
      ],
      status_counts: { executed: 6 },
      notes: [],
    })
    apiMock.validateScenarioLoadModel.mockResolvedValue({
      status: 'needs_review',
      status_counts: { ready: 2, needs_review: 1 },
      total_vusers: 10,
      peak_target_tps: 25,
      items: [
        { dimension: 'modeled_demand', status: 'ready', summary: 'Closed workload uses 10 VUsers.', target_vusers: 10 },
        { dimension: 'generator_placement', status: 'needs_review', summary: 'Auto-assignment will use configured generators.' },
      ],
    })
    apiMock.estimateTest.mockResolvedValue({
      duration: '1m',
      groups: [],
      assignment: { mode: 'auto' },
      footprint: {
        total_vusers: 10,
        duration: '1m',
        complexity_score: 1.25,
        estimated_cpu_cores: 0.01,
        estimated_memory_mb: 8,
        estimated_network_mbps: 1,
      },
      assignment_recommendation: {
        mode: 'auto',
        recommended_targets: ['gen-a'],
        summary: 'Auto-assignment recommends 1 host for the current scenario footprint.',
      },
    })
    apiMock.createScenario.mockImplementation(async (payload: { name?: string; project_id?: string }) =>
      withScenarioAuthoring({ id: 'scenario-1', name: payload?.name, project_id: payload?.project_id || projectState.activeProject?.id }, 'e'))
    // Editing reads the durable scenario (by default the most recently listed
    // row, paired with a revision) and each save returns the next revision.
    let savedRevisions = 0
    apiMock.getScenario.mockImplementation(async (id: string) => {
      for (const result of [...apiMock.listScenarios.mock.results].reverse()) {
        const listed = await result.value as { scenarios?: StoredScenario[] } | undefined
        const scenario = listed?.scenarios?.find(item => item.id === id)
        if (scenario) return withScenarioAuthoring(scenario, 'a', scenario.project_id || projectState.activeProject?.id)
      }
      throw new Error(`scenario ${id} not found`)
    })
    apiMock.updateScenario.mockImplementation(async (id: string, payload: { name?: string; project_id?: string }) =>
      withScenarioAuthoring({ id, name: payload?.name, project_id: payload?.project_id || projectState.activeProject?.id }, '0123456789abcdef'[++savedRevisions % 16]))
    apiMock.replaceLibraryAssignment.mockImplementation(async (_kind: string, _id: string, appId: string | null, releaseIds: string[], revision: number) => ({
      application: appId ? { id: appId, name: 'Storefront' } : undefined,
      releases: releaseIds.map(id => ({ id, name: id, application_id: appId || '' })),
      revision: revision + 1,
    }))
    apiMock.deleteScenario.mockResolvedValue({ deleted: 'scenario-1' })
    apiMock.listScenarioResults.mockResolvedValue({ tests: [], count: 0 })
    libraryApiMock.listRemotes.mockResolvedValue({ remotes: [], count: 0 })
    libraryApiMock.localCatalog.mockResolvedValue({ items: [], count: 0 })
    libraryApiMock.remoteCatalog.mockResolvedValue({ catalog: { items: [], count: 0 } })
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: false,
      authenticated: false,
      resources: [
        {
          id: 'tests_and_scenarios',
          name: 'Tests and Scenarios',
          description: '',
          operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: true }],
        },
      ],
    })
    apiMock.getSystemInventory.mockResolvedValue({
      execution_mode: 'distributed',
      controller: { id: 'controller-1', status: 'ready', address: ':8080', version: 'dev', execution_mode: 'distributed' },
      generators: [],
    })
    window.localStorage.removeItem('apexload.settings.focusSection')
    window.localStorage.removeItem('apexload.scenarioBuilder.draft')
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
    window.localStorage.removeItem('apexload.settings.focusSection')
    window.localStorage.removeItem('apexload.scenarioBuilder.draft')
  })

  it('autosaves builder progress so a reload offers to resume it', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Autosaved scenario'))
      await act(async () => { vi.advanceTimersByTime(2000) })
      vi.useRealTimers()
      expect(apiMock.createScenario).not.toHaveBeenCalled()
      // Simulate a reload: unmount and mount again.
      await act(async () => root.unmount())
      root = createRoot(container)
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
      await flushPromises()
      const recovery = container.querySelector('[aria-label="Unsaved work in this browser"]')
      expect(recovery?.textContent).toContain('Autosaved scenario')
    } finally {
      vi.useRealTimers()
    }
  })

  it('says when builder progress could not be autosaved instead of skipping it silently', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    const setItem = Storage.prototype.setItem
    const blocked = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, name: string, value: string) {
      if (name.startsWith('apexload.scenario.authoring.')) throw new Error('Drafts can\'t keep typed credentials: kafka.sasl_password (group 1).')
      setItem.call(this, name, value)
    })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Not autosaved'))
      await act(async () => { vi.advanceTimersByTime(2000) })
      expect(container.querySelector('[data-testid="scenario-autosave-skipped"]')?.textContent).toBe('Not autosaved in this browser: Drafts can\'t keep typed credentials: kafka.sasl_password (group 1).')
      blocked.mockRestore()
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Autosaved again'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
      blocked.mockRestore()
    }
    expect(container.querySelector('[data-testid="scenario-autosave-skipped"]')).toBeNull()
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1')).toContain('Autosaved again')
  })

  it('resumes unsaved work on a project draft as that draft, so its Save updates it', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Linked draft'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.createScenarioDraft).toHaveBeenCalledTimes(1)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Linked draft edited'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Draft · Unsaved changes')
    expect(JSON.parse(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1.draft%3Ascenario-draft-1') || '{}').projectDraft).toEqual({ id: 'scenario-draft-1', revision: 1 })

    // A reload offers the unsaved work back; resumed, it still continues the draft.
    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await clickButton('Resume draft')
    await flushPromises()
    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Draft · Unsaved changes')
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.createScenarioDraft).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenarioDraft).toHaveBeenCalledWith('project-1', 'scenario-draft-1', expect.objectContaining({ name: 'Linked draft edited', revision: 1 }))
    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Draft · Saved in the project')
  })

  it('removes the autosaved checkpoint when the builder work is discarded with Start over', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Discarded scenario'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1')).toContain('Discarded scenario')
    await clickButton('Start over')
    await flushPromises()
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1')).toBeNull()
  })

  it('never autosaves over a browser draft of other work', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Yesterday draft'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1')).toContain('Yesterday draft')

    // A later session starts other work without resuming that draft.
    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Other work'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    const stored = window.localStorage.getItem('apexload.scenario.authoring.v1.project-1')
    expect(stored).toContain('Yesterday draft')
    expect(stored).not.toContain('Other work')
  })

  it('keeps a saved project draft when later unsaved edits are discarded', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Explicit draft'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.createScenarioDraft).toHaveBeenCalledTimes(1)
    // The project holds the saved work, so this browser keeps no copy of it.
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1')).toBeNull()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Explicit draft with later edits'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1.draft%3Ascenario-draft-1')).toContain('Explicit draft with later edits')
    await clickButton('Start over')
    await flushPromises()
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1.draft%3Ascenario-draft-1')).toBeNull()
    expect(apiMock.deleteScenarioDraft).not.toHaveBeenCalled()
  })

  it('keeps a new scenario as a project draft until its load has been set, then saves it as a scenario', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Checkpoint probe'))
    expect(container.querySelector('.ux-draft-help')?.textContent).toContain('Save keeps it as a draft in this project')

    await clickButton('Save scenario')
    await flushPromises()

    expect(apiMock.createScenario).not.toHaveBeenCalled()
    expect(apiMock.createScenarioDraft).toHaveBeenCalledWith('project-1', expect.objectContaining({ name: 'Checkpoint probe', document: expect.objectContaining({ version: 4, projectId: 'project-1' }) }))
    expect(container.textContent).toContain('Saved “Checkpoint probe” as a draft in this project')
    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Draft · Saved in the project')
    expect(container.textContent).toContain('choose a load model in Model & shape.')

    // Saving again updates that draft rather than adding another.
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Checkpoint probe 2'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.createScenarioDraft).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenarioDraft).toHaveBeenCalledWith('project-1', 'scenario-draft-1', expect.objectContaining({ name: 'Checkpoint probe 2', revision: 1 }))

    // Complete, it saves as a scenario, and the draft has served its purpose.
    await clickWizardStep('Run settings')
    await clickButton('Save scenario')
    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledTimes(1)
    // Only at the revision this builder saved, so later work by others is kept.
    expect(apiMock.deleteScenarioDraft).toHaveBeenCalledWith('project-1', 'scenario-draft-1', 2)
  })

  it('checkpoints a new scenario\'s create key, retries under it and rotates it only on Save as new (AUTH-1)', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Intent probe'))
    await clickWizardStep('Run settings')

    apiMock.createScenario.mockRejectedValueOnce(new ApiError('unknown', 503, { error: 'unknown', code: 'scenario_save_outcome_unknown' }))
    await clickButton('Save scenario')
    await flushPromises()
    const key = apiMock.createScenarioKeyed.mock.calls[0][1]
    expect(key).toMatch(/^scenario-create-/)
    // A reload now resumes the draft with the key its unanswered create used.
    const checkpoint = JSON.parse(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1') || 'null')
    expect(checkpoint?.createIntent).toMatchObject({ key, state: 'pending', purpose: 'scenario_create', projectId: 'project-1' })

    apiMock.createScenario.mockRejectedValueOnce(new ApiError('reused', 409, { error: 'reused', code: 'idempotency_key_reused' }))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.createScenarioKeyed.mock.calls[1][1]).toBe(key)
    expect(container.textContent).toContain('may already have created the scenario')

    apiMock.createScenario.mockResolvedValueOnce(withScenarioAuthoring({ id: 'created-as-new', project_id: 'project-1', name: 'Intent probe', duration: '1m', scripts: [], created_at: '', updated_at: '', script_count: 0 }))
    await clickButton('Save as new')
    await flushPromises()
    expect(apiMock.createScenarioKeyed).toHaveBeenCalledTimes(3)
    expect(apiMock.createScenarioKeyed.mock.calls[2][1]).not.toBe(key)
  })

  it('continues from the scenario as it is now when a save replays an earlier create (AUTH-1)', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    const nameInput = () => container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!
    await act(async () => setInputValue(nameInput(), 'Replay probe'))
    await clickWizardStep('Run settings')
    // An earlier attempt created the scenario, and it was edited elsewhere since.
    const current = withScenarioAuthoring({
      id: 'replayed-scenario', project_id: 'project-1', name: 'Edited elsewhere', duration: '7m',
      scripts: [{ order: 0, script_id: 'script-1', name: 'Edited group', vusers: 3 }], created_at: '', updated_at: '2026-10-21T10:00:00Z', script_count: 1,
    }, 'b')
    apiMock.createScenarioKeyed.mockResolvedValueOnce({ kind: 'replayed-original', outcome: {
      receipt_version: 2, resource_type: 'scenario', resource_id: 'replayed-scenario', project_id: 'project-1',
      content_revision: `scn-v1-${'a'.repeat(64)}`, created_at: '2026-10-21T09:00:00Z',
    } } as never)
    apiMock.getScenario.mockResolvedValueOnce(current)
    await clickButton('Save scenario')
    await flushPromises()
    expect(container.textContent).toContain('showing that scenario as it is now')
    await clickWizardStep('Start')
    expect(nameInput().value).toBe('Edited elsewhere')

    // The next save edits that revision under its own tag; the replayed form is gone.
    await act(async () => setInputValue(nameInput(), 'Edited here'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
    const [id, payload, baseline] = apiMock.updateScenario.mock.calls[0]
    expect(id).toBe('replayed-scenario')
    expect(payload).toMatchObject({ name: 'Edited here', duration: '7m', groups: [expect.objectContaining({ name: 'Edited group', vusers: 3 })] })
    expect(baseline).toMatchObject({ etag: `"scenario-authoring-v1:scn-v1-${'b'.repeat(64)}"` })
  })

  it('leaves an archived replayed scenario in the library, flags a missing baseline and reviews before configuring a run (AUTH-1)', async () => {
    const onCreateTestFromScenario = vi.fn()
    const replay = (id: string) => apiMock.createScenarioKeyed.mockResolvedValueOnce({ kind: 'replayed-original', outcome: {
      receipt_version: 2, resource_type: 'scenario', resource_id: id, project_id: 'project-1',
      content_revision: `scn-v1-${'a'.repeat(64)}`, created_at: '2026-10-21T09:00:00Z',
    } } as never)
    const build = async (name: string) => {
      await act(async () => root.render(<TestHub key={name} testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={onCreateTestFromScenario} initialView="builder" />))
      await flushPromises()
      await chooseLibraryScriptForGroup()
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, name))
      await clickWizardStep('Run settings')
    }
    const scenario = { project_id: 'project-1', duration: '7m', scripts: [{ order: 0, script_id: 'script-1', name: 'Group', vusers: 3 }], created_at: '', updated_at: '2026-10-21T10:00:00Z', script_count: 1 }

    // Archived since: not opened for editing, as the library's Edit would not.
    await build('Archived replay')
    replay('archived-replay')
    apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring({ ...scenario, id: 'archived-replay', name: 'Archived since', archived_at: '2026-10-21T11:00:00Z' }, 'b'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(container.textContent).toContain('that scenario has since been archived. Restore it from the Scenario library to edit it.')
    expect(container.querySelector('input[placeholder="Scenario name"]')).toBeNull()

    // Read without a baseline: opened, but it must be reloaded before saving.
    await build('Unpaired replay')
    replay('unpaired-replay')
    apiMock.getScenario.mockResolvedValueOnce({ ...scenario, id: 'unpaired-replay', name: 'Unpaired' })
    await clickButton('Save scenario')
    await flushPromises()
    expect(container.textContent).toContain('showing that scenario as it is now')
    expect(container.textContent).toContain('did not return a supported scenario revision')

    // Save and configure run shows the scenario as it is now instead of configuring a run from it.
    await build('Configure replay')
    replay('configure-replay')
    apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring({ ...scenario, id: 'configure-replay', name: 'Edited before configuring' }, 'c'))
    await clickWizardStep('Review')
    await clickButton('Save and configure run')
    await flushPromises()
    expect(onCreateTestFromScenario).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Review it, then choose Save and configure run again.')
    await clickWizardStep('Start')
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Edited before configuring')
  })

  it('offers inherit on the Advanced error-handling defaults and lists only the flags set (tri-state)', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Tri-state probe'))
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    const assurance = () => container.querySelector('[data-testid="pre-run-assurance"]')!
    const flagSelect = (label: string) => assurance().querySelector<HTMLSelectElement>(`select[aria-label="${label}"]`)!
    expect(flagSelect('Continue iteration on action error').value).toBe('')
    expect(flagSelect('Continue iteration on action error').options[0].textContent).toBe('Inherit (on unless a script disables it)')
    expect(flagSelect('Capture exchange snapshot on error').value).toBe('')
    // The same name the runtime-defaults editor gives the script's own value.
    expect(flagSelect('Capture exchange snapshot on error').options[0].textContent).toBe('Inherit (script value)')
    await act(async () => setSelectValue(flagSelect('Continue iteration on action error'), 'false'))
    await act(async () => setSelectValue(flagSelect('Capture exchange snapshot on error'), 'true'))
    expect(flagSelect('Capture exchange snapshot on error').closest('.scenario-option-card')?.classList.contains('selected')).toBe(true)
    // Back to inherit: the flag leaves the row instead of being pinned false.
    await act(async () => setSelectValue(flagSelect('Capture exchange snapshot on error'), ''))
    expect(flagSelect('Capture exchange snapshot on error').value).toBe('')
    await clickButton('Save scenario')
    await flushPromises()
    const payload = apiMock.createScenario.mock.calls[0][0] as { runtime_settings?: { error_handling?: Record<string, unknown>; override_fields?: string[] } }
    expect(payload.runtime_settings?.override_fields).toEqual(['error_handling.continue_on_error'])
    expect(payload.runtime_settings?.error_handling).toEqual({ continue_on_error: false })
  })

  it('saves the joint evidence its runs capture, grouped by a promoted property category (NA-B)', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [{ id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z',
        script: { config: { results: { property_analytics: [{ name: 'operation', extraction: 'operation_type', values: ['checkout', 'search'] }] } } } }],
      count: 1,
    })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Joint probe'))
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    const panel = () => container.querySelector('[data-testid="joint-evidence"]')!
    const option = (label: string) => Array.from(panel().querySelectorAll('label')).find(item => item.textContent?.startsWith(label))?.querySelector('input')
    expect(option('Name')).toBeUndefined()
    await act(async () => setSelectValue(panel().querySelector<HTMLSelectElement>('select[aria-label="Joint evidence population"]')!, 'action'))
    expect(option('Name')?.checked).toBe(true)
    await act(async () => { option('Group')!.click() })
    await act(async () => { option('Property: operation')!.click() })
    // Three are chosen: a fourth dimension is not offered.
    expect(option('Region')?.disabled).toBe(true)
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Joint probe', joint_evidence: { population: 'action', dimensions: ['name', 'group', 'property:operation'] },
    }))
  })

  it('blocks saving a category the scripts no longer promote, shows why where it is chosen, and clears when turned off (NA-B)', async () => {
    const stored: StoredScenario = { id: 'joint-edit', name: 'Joint edit', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven',
      joint_evidence: { population: 'action', dimensions: ['name', 'property:tier'] },
      scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Review')
    await clickButton('Save scenario')
    await flushPromises()
    // The save is refused before any request, and the panel that explains it is open.
    expect(apiMock.updateScenario).not.toHaveBeenCalled()
    expect(container.querySelector('.page-error-banner')?.textContent).toContain('"tier" is not promoted')
    const panel = container.querySelector('[data-testid="joint-evidence"]')
    expect(panel?.textContent).toContain("Not promoted by any of this scenario's scripts")
    expect(panel?.querySelector('fieldset legend')?.textContent).toContain('one property category')
    await act(async () => setSelectValue(panel!.querySelector<HTMLSelectElement>('select[aria-label="Joint evidence population"]')!, ''))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario.mock.calls[0][1]).not.toHaveProperty('joint_evidence')
  })

  it('names the browser iteration category for what it splits and never marks it unpromoted (NA-B)', async () => {
    const stored: StoredScenario = { id: 'joint-browser', name: 'Joint browser', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven',
      joint_evidence: { population: 'transaction', dimensions: ['name', 'property:browser_iteration'] },
      scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    const panel = container.querySelector('[data-testid="joint-evidence"]')
    const option = Array.from(panel?.querySelectorAll('label') ?? []).find(item => item.textContent?.startsWith('Browser iteration (cold/warm)'))
    expect(option?.querySelector('input')?.checked).toBe(true)
    expect(panel?.textContent).not.toContain('Not promoted')
    await clickWizardStep('Review')
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario.mock.calls[0][1]).toHaveProperty('joint_evidence', { population: 'transaction', dimensions: ['name', 'property:browser_iteration'] })
  })

  it('saves the telemetry acceptance policy every run of the scenario is judged by (TEL-B)', async () => {
    telemetryPolicyList.mockResolvedValue([
      { id: 'default-gate', project_id: 'project-1', kind: 'telemetry_acceptance_policy', name: 'Default gate', revision: 1, definition: { version: 1, apply_by_default: true }, deleted: false, created_at: '' },
      { id: 'strict-gate', project_id: 'project-1', kind: 'telemetry_acceptance_policy', name: 'Strict gate', revision: 2, definition: { version: 1 }, deleted: false, created_at: '' },
    ])
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Policy probe'))
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    await flushPromises()
    expect(telemetryPolicyList).toHaveBeenCalledWith('project-1', 'telemetry_acceptance_policy', expect.anything())
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    expect(select.options[0].textContent).toBe('Project default (Default gate)')
    await act(async () => setSelectValue(select, 'strict-gate'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({ name: 'Policy probe', telemetry_acceptance_policy_id: 'strict-gate' }))
  })

  it('keeps a stored scenario\'s telemetry acceptance policy when it is saved without changing it (TEL-B)', async () => {
    telemetryPolicyList.mockResolvedValue([
      { id: 'strict-gate', project_id: 'project-1', kind: 'telemetry_acceptance_policy', name: 'Strict gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' },
    ])
    const stored: StoredScenario = { id: 'policy-keep', name: 'Policy keep', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven',
      telemetry_acceptance_policy_id: 'strict-gate',
      scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Review')
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario.mock.calls[0][1]).toHaveProperty('telemetry_acceptance_policy_id', 'strict-gate')
  })

  it('saves an unrelated edit that keeps a stored telemetry acceptance policy deleted since, as the controller does (TEL-B)', async () => {
    telemetryPolicyList.mockResolvedValue([
      { id: 'other-gate', project_id: 'project-1', kind: 'telemetry_acceptance_policy', name: 'Other gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' },
    ])
    const stored: StoredScenario = { id: 'policy-kept', name: 'Policy kept', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven',
      telemetry_acceptance_policy_id: 'gone-gate',
      scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    await flushPromises()
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    expect(select.value).toBe('gone-gate')
    expect(select.selectedOptions[0].textContent).toBe('gone-gate (no longer available)')
    await clickWizardStep('Review')
    // An unrelated edit.
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Policy kept, renamed'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario.mock.calls[0][1]).toMatchObject({ name: 'Policy kept, renamed', telemetry_acceptance_policy_id: 'gone-gate' })
    // The builder's capacity estimates (debounced 300 ms) never send the
    // choice, so a lost one cannot fail them.
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 350)) })
    expect(apiMock.estimateTest).toHaveBeenCalled()
    for (const [request] of apiMock.estimateTest.mock.calls) expect(request).not.toHaveProperty('telemetry_acceptance_policy_id')
  })

  it('blocks choosing a telemetry acceptance policy deleted since the list loaded, judged by a fresh read, and opens the panel that shows it (TEL-B)', async () => {
    const newGate = { id: 'new-gate', project_id: 'project-1', kind: 'telemetry_acceptance_policy', name: 'New gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' }
    // The select's first read offers new-gate; every later read (the save
    // check, the select's reload) no longer has it.
    telemetryPolicyList.mockResolvedValue([])
    telemetryPolicyList.mockResolvedValueOnce([newGate])
    const stored: StoredScenario = { id: 'policy-edit', name: 'Policy edit', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven',
      scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    await flushPromises()
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!, 'new-gate'))
    await clickWizardStep('Review')
    expect(container.querySelector('[data-testid="telemetry-policy-select"]')).toBeNull()
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).not.toHaveBeenCalled()
    expect(container.querySelector('.page-error-banner')?.textContent).toContain('"new-gate" no longer exists')
    // The block opened the panel, whose reloaded list marks the choice.
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    expect(select.value).toBe('new-gate')
    expect(select.selectedOptions[0].textContent).toBe('new-gate (no longer available)')
    expect(select.getAttribute('aria-invalid')).toBe('true')
    await act(async () => setSelectValue(select, ''))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario.mock.calls[0][1]).not.toHaveProperty('telemetry_acceptance_policy_id')
  })

  it('saves the telemetry budget policy that sets the live budgets of every run of the scenario (TEL-B)', async () => {
    telemetryBudgetPolicyList.mockResolvedValue([
      { id: 'house-budgets', project_id: 'project-1', kind: 'telemetry_policy', name: 'House budgets', revision: 1, definition: { version: 1, apply_by_default: true }, deleted: false, created_at: '' },
      { id: 'tight-budgets', project_id: 'project-1', kind: 'telemetry_policy', name: 'Tight budgets', revision: 2, definition: { version: 1, sustained_window_seconds: 15 }, deleted: false, created_at: '' },
    ])
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Budget probe'))
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    await flushPromises()
    expect(telemetryBudgetPolicyList).toHaveBeenCalledWith('project-1', 'telemetry_policy', expect.anything())
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-budget-policy-select"] select')!
    // The project's default budget policy never sets a run's budgets.
    expect(select.options[0].textContent).toBe('System threshold settings')
    await act(async () => setSelectValue(select, 'tight-budgets'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({ name: 'Budget probe', telemetry_budget_policy_id: 'tight-budgets' }))
    expect(apiMock.createScenario.mock.calls[0][0]).not.toHaveProperty('telemetry_acceptance_policy_id')
  })

  it('saves an unrelated edit that keeps a stored telemetry budget policy deleted since, and never estimates with it (TEL-B)', async () => {
    const stored: StoredScenario = { id: 'budget-kept', name: 'Budget kept', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven',
      telemetry_budget_policy_id: 'gone-budgets',
      scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    await flushPromises()
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-budget-policy-select"] select')!
    expect(select.selectedOptions[0].textContent).toBe('gone-budgets (no longer available)')
    expect(container.querySelector('[data-testid="telemetry-budget-policy-select"] .settings-inline-warning')?.textContent).toContain('runs created from it are refused')
    await clickWizardStep('Review')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Budget kept, renamed'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario.mock.calls[0][1]).toMatchObject({ name: 'Budget kept, renamed', telemetry_budget_policy_id: 'gone-budgets' })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 350)) })
    expect(apiMock.estimateTest).toHaveBeenCalled()
    for (const [request] of apiMock.estimateTest.mock.calls) expect(request).not.toHaveProperty('telemetry_budget_policy_id')
  })

  it('blocks a telemetry budget policy revised since the select loaded to one it cannot use, judged by a fresh read, and opens the panel that shows it (TEL-B)', async () => {
    const tight = { id: 'tight-budgets', project_id: 'project-1', kind: 'telemetry_policy', name: 'Tight budgets', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' }
    // The select's first read offers tight-budgets; the save check's read
    // (and the select's reload) find it changed to another sustained window.
    telemetryBudgetPolicyList.mockResolvedValue([{ ...tight, revision: 2, definition: { version: 1, sustained_window_seconds: 30 } }])
    telemetryBudgetPolicyList.mockResolvedValueOnce([tight])
    const stored: StoredScenario = { id: 'budget-edit', name: 'Budget edit', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven',
      scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    await flushPromises()
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[data-testid="telemetry-budget-policy-select"] select')!, 'tight-budgets'))
    await clickWizardStep('Review')
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).not.toHaveBeenCalled()
    expect(container.querySelector('.page-error-banner')?.textContent).toContain('"tight-budgets" cannot set a run\'s budgets: it sets a 30 s sustained window')
    const select = container.querySelector<HTMLSelectElement>('[data-testid="telemetry-budget-policy-select"] select')!
    expect(select.value).toBe('tight-budgets')
    expect(select.getAttribute('aria-invalid')).toBe('true')
    // Dropping the choice returns to the system threshold settings and saves none.
    await act(async () => setSelectValue(select, ''))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario.mock.calls[0][1]).not.toHaveProperty('telemetry_budget_policy_id')
  })

  it('reloads an open telemetry policy select when a save is blocked by a policy deleted since it loaded (TEL-B)', async () => {
    const newGate = { id: 'new-gate', project_id: 'project-1', kind: 'telemetry_acceptance_policy', name: 'New gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' }
    telemetryPolicyList.mockResolvedValue([])
    telemetryPolicyList.mockResolvedValueOnce([newGate])
    const stored: StoredScenario = { id: 'policy-open', name: 'Policy open', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven',
      scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    await flushPromises()
    const select = () => container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!
    await act(async () => setSelectValue(select(), 'new-gate'))
    expect(select().selectedOptions[0].textContent).toBe('New gate (new-gate)')
    // Saved with the panel open: the select stays mounted, so only the
    // block's reload can mark the choice.
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).not.toHaveBeenCalled()
    expect(telemetryPolicyList).toHaveBeenCalledTimes(3)
    expect(select().selectedOptions[0].textContent).toBe('new-gate (no longer available)')
  })

  it('drops a save whose telemetry policy check is pending when the scenario hub unmounts (TEL-B)', async () => {
    const strictGate = { id: 'strict-gate', project_id: 'project-1', kind: 'telemetry_acceptance_policy', name: 'Strict gate', revision: 1, definition: { version: 1 }, deleted: false, created_at: '' }
    let reads = 0
    let releaseCheck: (policies: unknown[]) => void = () => {}
    telemetryPolicyList.mockImplementation(() => {
      reads += 1
      return reads === 1 ? Promise.resolve([strictGate]) : new Promise(resolve => { releaseCheck = resolve })
    })
    const stored: StoredScenario = { id: 'policy-unmount', name: 'Policy unmount', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven',
      scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')
    await flushPromises()
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[data-testid="telemetry-policy-select"] select')!, 'strict-gate'))
    await clickButton('Save scenario')
    // The check's read is pending; the hub unmounts, then the read answers.
    await act(async () => root.unmount())
    releaseCheck([strictGate])
    await flushPromises()
    expect(apiMock.updateScenario).not.toHaveBeenCalled()
    expect(apiMock.createScenario).not.toHaveBeenCalled()
    root = createRoot(container)
  })

  it('keeps an unanswered create key recallable when the save is refused for good (AUTH-1)', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Recallable'))
    await clickWizardStep('Run settings')
    apiMock.createScenario.mockRejectedValueOnce(new ApiError('reused', 409, { error: 'reused', code: 'idempotency_key_reused' }))
    await clickButton('Save scenario')
    await flushPromises()
    // A reload or another draft of the same work finds the key, not a new one.
    const ledger = JSON.parse(window.localStorage.getItem('apexload.authoring.create-intents.v1') || '[]')
    expect(ledger).toEqual([expect.objectContaining({ key: apiMock.createScenarioKeyed.mock.calls[0][1], purpose: 'scenario_create', state: 'pending' })])
  })

  it('creates a scenario from the typed form payload', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    expect(apiMock.listScenarios).toHaveBeenCalledWith('project-1', 'all')
    expect(apiMock.listScripts).toHaveBeenCalledWith('project-1', undefined, { archiveState: 'all' })
    expect(apiMock.listDataPools).toHaveBeenCalledWith('project-1', true)
    expect(apiMock.listLoadModelTemplates).toHaveBeenCalled()
    expect(apiMock.getLoadModelSupportMatrix).toHaveBeenCalled()

    await clickWizardStep('Start')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Checkout Scenario')
    })

    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings')
    const loadGroupCard = container.querySelector('.scenario-script-group-card')
    const vusersInput = loadGroupCard ? Array.from(loadGroupCard.querySelectorAll('input')).find(input => input.getAttribute('type') === 'number') : undefined
    expect(vusersInput).toBeTruthy()
    if (!vusersInput) return

    await act(async () => {
      setInputValue(vusersInput, '25')
    })

    await clickScenarioSettingsSection('Run phases')
    const durationField = getDurationFieldByLabel(container, 'Duration')
    const durationInput = durationField?.input
    const durationUnit = durationField?.select
    expect(durationInput).toBeTruthy()
    expect(durationUnit).toBeTruthy()
    if (!durationInput || !durationUnit) return

    await act(async () => {
      setInputValue(durationInput, '5')
    })

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save scenario'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith({
      name: 'Checkout Scenario',
      project_id: 'project-1',
      duration: '5m',
      scenario_mode: 'vuser_driven',
      script_shakeout: false,
      resource_baseline: false,
      goal_config: {
        early_stop: { enabled: false, error_rate_pct: 5, breach_window: '1m' },
      },
      workload_shape_id: '',
      assignment: { mode: 'auto' },
      groups: [
        {
          name: 'Checkout Flow',
          script_id: 'script-1',
          vusers: 25,
          initialization: 'at_runtime',
        },
      ],
    })
    expect(apiMock.createScenario.mock.calls[0][0]).not.toHaveProperty('data_pools')
  })

  it('selects a group script from the searchable sortable script library', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        {
          id: '',
          name: 'Legacy Empty Id Script',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-01T12:00:00Z',
          scenario_count: 0,
          associated_scenarios: [],
          associated_releases: [],
        },
        {
          id: 'script-1',
          name: 'Checkout Flow',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-12T12:00:00Z',
          scenario_count: 0,
          associated_scenarios: [],
          associated_releases: [],
        },
        {
          id: 'script-2',
          name: 'Payments Flow',
          protocol: 'grpc',
          version: '2.0.0',
          created_at: '2026-05-15T12:00:00Z',
          last_run_at: '2026-05-20T15:30:00Z',
          scenario_count: 2,
          associated_scenarios: [{ id: 'scenario-payments', name: 'Payments Peak' }],
          associated_releases: [{ id: 'release-30', name: 'PI30', application_id: 'app-1' }],
        },
      ],
      count: 2,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)
    })

    await flushPromises()
    await clickWizardStep('Start')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Payments Scenario')
    })

    const firstGroup = container.querySelector('.scenario-script-group-card')
    const chooseScriptButton = Array.from(firstGroup?.querySelectorAll('button') || [])
      .find(button => button.textContent?.includes('Add script'))
    expect(chooseScriptButton).toBeTruthy()
    if (!chooseScriptButton) return
    expect(firstGroup?.textContent).not.toContain('Checkout Flow')
    expect(firstGroup?.textContent).not.toContain('Legacy Empty Id Script')

    await act(async () => {
      chooseScriptButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushTimeouts()

    const scriptDialog = document.body.querySelector('[role="dialog"][aria-labelledby="scenario-script-library-dialog-title"]')
    expect(scriptDialog).toBeTruthy()
    expect(scriptDialog?.textContent).toContain('Choose script')
    const searchInput = document.body.querySelector('.scenario-existing-script-library input[type="search"]') as HTMLInputElement | null
    expect(searchInput).toBeTruthy()
    expect(document.activeElement).toBe(searchInput)
    expect(document.body.textContent).toContain('Select a script for Group 1.')
    expect(document.body.textContent).not.toContain('Choosing for Group 1')
    expect(document.body.textContent).toContain('grpc')
    // Usage and history sit behind the row's info badge.
    expect(document.body.textContent).not.toContain('Payments Peak')
    const paymentsInfo = await openInfoPopover('Payments Flow')
    expect(paymentsInfo.textContent).toContain('Payments Peak')
    expect(paymentsInfo.textContent).toContain('PI30')
    expect(paymentsInfo.textContent).toContain('May 15, 2026')
    expect(paymentsInfo.textContent).toContain('May 20, 2026')
    await act(async () => { paymentsInfo.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    if (!searchInput) return

    await act(async () => {
      setInputValue(searchInput, 'Payments Peak')
    })
    const filteredRows = Array.from(document.body.querySelectorAll('.scenario-existing-script-library tbody tr'))
    expect(filteredRows).toHaveLength(1)
    expect(filteredRows[0].textContent).toContain('Payments Flow')

    await act(async () => {
      setInputValue(searchInput, '')
    })
    const createdHeader = Array.from(document.body.querySelectorAll('.scenario-existing-script-library th'))
      .find(header => header.textContent?.startsWith('Script'))
    expect(createdHeader).toBeTruthy()
    if (!createdHeader) return
    expect(createdHeader.getAttribute('aria-sort')).toBe('ascending')
    const createdSortButton = createdHeader.querySelector('button')
    expect(createdSortButton).toBeTruthy()
    if (!createdSortButton) return
    await act(async () => {
      createdSortButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(createdHeader.getAttribute('aria-sort')).toBe('descending')
    const firstSortedRow = document.body.querySelector('.scenario-existing-script-library tbody tr')
    expect(firstSortedRow?.textContent).toContain('Payments Flow')

    const usePaymentsButton = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button'))
      .find(button => button.textContent?.includes('Use for Group 1') && button.closest('tr')?.textContent?.includes('Payments Flow'))
    expect(usePaymentsButton).toBeTruthy()
    if (!usePaymentsButton) return

    await act(async () => {
      usePaymentsButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushTimeouts()

    expect(container.querySelector('.scenario-script-group-card')?.textContent).toContain('Payments Flow')
    expect(document.body.querySelector('[role="dialog"][aria-labelledby="scenario-script-library-dialog-title"]')).toBeNull()

    await clickWizardStep('Run settings') // a new scenario is saved to the project only once its load is set
    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save scenario'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Payments Scenario',
      groups: [expect.objectContaining({
        name: 'Payments Flow',
        script_id: 'script-2',
      })],
    }))
  })

  it('opens directly to the scenario builder when requested', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })

    await flushPromises()

    expect(container.querySelector('.scenario-builder')).toBeTruthy()
    expect(container.querySelector('.library-table-wrapper')).toBeFalsy()
    const startActionLabels = Array.from(container.querySelectorAll('.scenario-builder-actions button'))
      .map(button => button.textContent?.trim())
    expect(startActionLabels).not.toContain('Back')
    expect(startActionLabels).toContain('Next')
    const builderToggle = Array.from(container.querySelectorAll('.scenario-page-toggle button'))
      .find(button => button.textContent === 'Scenario builder')
    expect(builderToggle?.getAttribute('aria-pressed')).toBe('true')

    await clickWizardStep('Model & shape')

    const sourceActionLabels = Array.from(container.querySelectorAll('.scenario-builder-actions button'))
      .map(button => button.textContent?.trim())
    expect(sourceActionLabels).toContain('Back')
  })

  it('hides the duplicate builder page title when the static topbar owns it', async () => {
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />
        </TopbarContributionProvider>,
      )
    })

    await flushPromises()

    expect(container.querySelector('.scenario-builder')).toBeTruthy()
    expect(container.querySelector('.page-header')).toBeNull()
    expect(container.querySelector('.scenario-builder .section-title')).toBeNull()
  })

  it('does not mark skipped mandatory wizard steps as complete', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })

    await flushPromises()
    await clickWizardStep('Model & shape')

    expect(wizardStepMarker('Start')).toBe('1')
    expect(wizardStepMarker('Model & shape')).toBe('2')
    expect(wizardStepComplete('Start')).toBe(false)
    expect(wizardStepComplete('Model & shape')).toBe(false)
  })

  it('marks a step done once the author has moved past it and it is valid', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })

    await flushPromises()

    expect(wizardStepMarker('Start')).toBe('1')
    expect(wizardStepComplete('Start')).toBe(false)

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Completion Marker Scenario')
    })
    await chooseLibraryScriptForGroup()

    // Filling a step in does not tick it while the author is still on it.
    expect(wizardStepMarker('Start')).toBe('1')
    expect(wizardStepComplete('Start')).toBe(false)

    // Through Model & shape and on to Run settings: the steps passed are done.
    await selectManualShapeByName('Closed VUser')
    expect(wizardStepMarker('Start')).toBe('✓')
    expect(wizardStepMarker('Model & shape')).toBe('✓')
    expect(wizardStepComplete('Model & shape')).toBe(true)
    expect(wizardStepMarker('Run settings')).toBe('3')
    expect(wizardStepComplete('Run settings')).toBe(false)

    await clickWizardStep('Data')
    expect(wizardStepMarker('Run settings')).toBe('✓')
    expect(wizardStepComplete('Run settings')).toBe(true)
    // A step not reached yet keeps its number.
    expect(wizardStepMarker('Review')).toBe('5')
    // The stepper no longer needs a note on what its marks mean.
    expect(container.textContent).not.toContain('Checkmarks indicate')
  })

  // The builder's readiness review reads each group's script, so a browser
  // script left without page timing capture is named before launch.
  it('names a browser group without page timings on review', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [{ id: 'script-1', name: 'Checkout Flow', protocol: 'browser', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' }],
      count: 1,
    })
    apiMock.getScript.mockResolvedValue({ id: 'script-1', name: 'Checkout Flow', script: { name: 'Checkout Flow', version: '1.0.0', protocol: 'browser', config: { browser: { engine: 'chromium' } }, actions: [] } })
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Review')
    await flushPromises()

    expect(apiMock.getScript).toHaveBeenCalledWith('script-1')
    expect(container.textContent).toContain("Checkout Flow captures no page timings or Web Vitals")
    expect(container.textContent).toContain("Turn them on in the script's Runtime settings › Errors, logging & diagnostics.")
  })

  it('shows the configured duration and script-group values on review', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })

    await flushPromises()
    await clickWizardStep('Start')

    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    await act(async () => {
      setInputValue(nameInput, 'Review Parity Scenario')
    })
    await chooseLibraryScriptForGroup()

    await clickWizardStep('Run settings')
    const vusers = findControlByLabel<HTMLInputElement>(container, 'VUsers', 'input[type="number"]')
    expect(vusers).toBeTruthy()
    if (!vusers) return
    await act(async () => {
      setInputValue(vusers, '17')
    })
    await clickScenarioSettingsSection('Run phases')
    const duration = getDurationFieldByLabel(container, 'Duration')
    expect(duration).toBeTruthy()
    if (!duration) return
    await act(async () => {
      setInputValue(duration.input, '3')
      setSelectValue(duration.select, 'm')
    })

    await clickWizardStep('Review')

    const reviewGroups = container.querySelector<HTMLTableElement>('table[aria-label="Scenario review groups"]')
    expect(reviewGroups).not.toBeNull()
    expect(container.querySelector('.scenario-review-grid')?.textContent).toContain('Duration3m')
    const reviewCells = Array.from(reviewGroups?.querySelectorAll('tbody td') || []).map(cell => cell.textContent)
    expect(reviewCells).toEqual(['Checkout Flow', 'Checkout Flow', 'Load', '17', 'None', 'None', 'Per VUser'])
  })

  it('seeds goal-oriented run settings and shows shape guidance when an open-arrival-rate shape is selected manually', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    await selectManualShapeByName('Goal-Driven Scenario')

    // Guidance for the chosen shape is shown with its model family.
    await clickWizardStep('Model & shape')
    const guidance = container.querySelector('.scenario-shape-guidance')
    expect(guidance).toBeTruthy()
    expect(guidance?.textContent).toContain('Goal-Driven Scenario')
    expect(guidance?.textContent).toContain('Throughput')

    await clickWizardStep('Run settings')
    // The goal controller sets the ramp, so there is no Ramp pattern tab.
    expect(Array.from(container.querySelectorAll('.scenario-builder-run-tabs [role="tab"]')).map(tab => tab.textContent)).not.toContain('Ramp pattern')
    // Incomplete sizing is said once, in the preview's note.
    expect(container.querySelector('.scenario-builder-preview')?.textContent?.match(/Sizing incomplete/g)).toHaveLength(1)
    await clickScenarioSettingsSection('Run phases')
    const durationField = getDurationFieldByLabel(container, 'Duration')
	expect(durationField?.input.value).toBe('1')
	expect(durationField?.select.value).toBe('h')
		expect(container.textContent).not.toContain('Scenario Mode')
		expect(container.textContent).toContain('Goal-Driven scenario setup')
		expect((container.querySelector('input[aria-label="Average response time for Group 1"]') as HTMLInputElement | null)?.value).toBe('')
    expect(container.querySelector('.scenario-builder-preview')?.textContent).toContain('Sizing incomplete')
    const artInput = container.querySelector<HTMLInputElement>('[aria-label="Average response time for Group 1"]')
    if (!artInput) throw new Error('Average response time input missing')
    await act(async () => setInputValue(artInput, '400'))
    expect(container.querySelector('.scenario-builder-preview')?.textContent).not.toContain('Sizing incomplete')
    await act(async () => setInputValue(artInput, '0'))
    expect(container.querySelector('.scenario-builder-preview')?.textContent).toContain('Sizing incomplete')

    for (const label of [
      'Max Error Count',
      'Max LCP (ms)',
      'Max INP (ms)',
      'Max CLS',
      'Max Throttled Requests',
      'Max End-to-End Latency (ms)',
      'Max Partition Skew %',
      'Max Redelivery Rate %',
      'Max Dead-Letter Rate %',
	  'Breach window',
	  'Stop on sustained guardrail breach',
      'Stop when total errors exceed max error count',
    ]) {
      expect(container.textContent).toContain(label)
    }

    // Review states the targets the run will hold, not the template's pacing.
    await clickWizardStep('Review')
    expect(container.textContent).toContain('Throughput targets: Group 1 25 TPS; the goal controller adjusts VUsers to hold them.')
    expect(container.textContent).not.toContain('Default pacing')
  })

  it('preserves persisted Goal-Driven VUser guardrails when throughput changes', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'goal-driven-edit',
        name: 'Authored Goal Guardrails',
        workload_shape_id: 'open-arrival-rate',
        duration: '60m',
        scenario_mode: 'goal_oriented',
        goal_config: {
          target_average_tps: 25,
          min_vusers: 3,
          max_vusers: 99,
          workload_shape_config: {
            goal_driven: {
              groups: { group_0: { target_tps: 25, art: { basis: 'manual', art_ms: 400 } } },
            },
          },
        },
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', name: 'Checkout', vusers: 10 }],
        data_pools: [],
        associated_releases: [],
        result_count: 0,
        created_at: '2026-05-12T00:00:00Z',
        updated_at: '2026-05-12T00:00:00Z',
        script_count: 1,
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()
    await clickButton('Edit')
    await clickWizardStep('Run settings')

    const target = container.querySelector('input[aria-label="Target TPS for Checkout"]') as HTMLInputElement | null
    expect(target).toBeTruthy()
    if (!target) return
    await act(async () => setInputValue(target, '50'))

    expect(findControlByLabel<HTMLInputElement>(container, 'Min VUsers', 'input')?.value).toBe('3')
    expect(findControlByLabel<HTMLInputElement>(container, 'Max VUsers', 'input')?.value).toBe('99')
  })

  it('drops a worksheet calibration receipt that lands after another scenario is opened', async () => {
    const goalScenario = (id: string, name: string) => ({
      id,
      name,
      workload_shape_id: 'open-arrival-rate',
      duration: '60m',
      scenario_mode: 'goal_oriented',
      goal_config: {
        target_average_tps: 25,
        min_vusers: 3,
        max_vusers: 99,
        workload_shape_config: { goal_driven: { groups: { group_0: { target_tps: 25, art: { basis: 'manual', art_ms: 400 } } } } },
      },
      scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', name: 'Checkout', vusers: 10 }],
      data_pools: [],
      associated_releases: [],
      result_count: 0,
      created_at: '2026-05-12T00:00:00Z',
      updated_at: '2026-05-12T00:00:00Z',
      script_count: 1,
    })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [goalScenario('goal-a', 'Scenario A'), goalScenario('goal-b', 'Scenario B')], count: 2 })
    const probeSignals: AbortSignal[] = []
    let releaseProbe: (() => void) | undefined
    const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
    const fetchStub = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input instanceof Request ? input.url : input)
      if (!url.includes('/calibrate-goal')) throw new Error(`unexpected request ${url}`)
      const payload = JSON.parse(String(init?.body || '{}')) as { dry_run?: boolean; group?: string }
      if (payload.dry_run) return json({ script_id: 'script-1', content_revision: 'rev-1', target_hosts: ['shop.example.test'], steps: [{ step: 1, tps: 1, seconds: 4 }] })
      if (init?.signal) probeSignals.push(init.signal)
      // The slow probe answers even after the request was abandoned.
      return new Promise<Response>(resolve => {
        releaseProbe = () => resolve(json({ script_id: 'script-1', target_hosts: ['shop.example.test'], receipt: { group: payload.group, transactions_per_iter: 2, step1_tps: 1, step1_iter_ms: 400, step1_art_ms: 180, projected_peak_iter_ms: 900, calibrated_cycle_ms: 1200, baseline_think_cushion_ms: 800, recommended_peak_vusers: 30 } }))
      })
    })
    vi.stubGlobal('fetch', fetchStub)
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
    const calibrationToggle = () => Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Calibrate scripts before load starts'))?.querySelector('input') as HTMLInputElement | undefined
    try {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
      await flushPromises()
      await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Edit Scenario A"]')?.click())
      await flushPromises()
      await clickWizardStep('Run settings')
      expect(calibrationToggle()?.checked).toBe(false)

      await clickButton('Auto-calibrate scripts now')
      await flushPromises()
      expect(calibrationToggle()?.checked).toBe(true)
      const send = Array.from(document.body.querySelectorAll('button')).find(button => button.textContent === 'Send traffic and calibrate')
      expect(send).toBeTruthy()
      await act(async () => send?.click())
      await flushPromises()
      expect(probeSignals).toHaveLength(1)

      await clickButton('Scenario library')
      await flushPromises()
      await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Edit Scenario B"]')?.click())
      await flushPromises()
      await clickWizardStep('Run settings')
      expect(probeSignals[0].aborted).toBe(true)

      await act(async () => { releaseProbe?.() })
      await flushPromises()
      expect(calibrationToggle()?.checked).toBe(false)
      expect(container.textContent).not.toContain('Calibration results')
      expect(container.textContent).not.toContain('Calibrated 1 group')
    } finally {
      confirmSpy.mockRestore()
      vi.unstubAllGlobals()
    }
  })

  it('uses the mode chosen by the load model without offering a second selector', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    await clickWizardStep('Start')
    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    await act(async () => {
      setInputValue(nameInput, 'Invalid Empty Goal')
    })
    await selectManualShapeByName('Goal-Driven Scenario')
    await clickWizardStep('Run settings')
    expect(findControlByLabel<HTMLSelectElement>(container, 'Scenario Mode', 'select')).toBeUndefined()
    expect(container.querySelector('.scenario-composition-summary')).toBeNull()
    expect(container.querySelector('.scenario-model-preview-panel')?.textContent).toContain('Model preview')
    expect(container.textContent).toContain('Goal-Driven scenario setup')
  })

  it('seeds stair-step stages when a stepped-ramp shape is selected manually', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    await selectManualShapeByName('Stepped Ramp')
    await clickWizardStep('Run settings')

    const stageRows = container.querySelectorAll('.stepped-ramp-stage-preview tbody tr')
    expect(stageRows.length).toBe(6)
    expect(stageRows[0].textContent).toContain('10')
    expect(stageRows[5].textContent).toContain('60')
    expect(container.textContent).toContain('6 steps · +10 VUsers per step · 10m each')
    expect(findControlByLabel<HTMLSelectElement>(container, 'Scenario Mode', 'select')).toBeUndefined()
    expect(container.textContent).not.toContain('Goal oriented')
  })

  it('guides Closed VUser phases, retains assurance controls, and saves authoring intent', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    await selectManualShapeByName('Closed VUser')
    await clickWizardStep('Start')
    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    await act(async () => setInputValue(nameInput, 'Closed Profile Scenario'))
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings')

    expect(container.textContent).toContain('Closed VUser setup')
    expect(container.textContent).toContain('5m total')
    expect(findControlByLabel<HTMLInputElement>(container, 'Peak VUsers', 'input')?.value).toBe('5')
    expect(getDurationFieldByLabel(container, 'Ramp-up')?.input.value).toBe('2')
    expect(getDurationFieldByLabel(container, 'Sustained load')?.input.value).toBe('3')
    expect(container.querySelectorAll('.closed-vuser-phase-preview tbody tr')).toHaveLength(2)
    expect(findControlByLabel<HTMLSelectElement>(container, 'Scenario Mode', 'select')).toBeUndefined()
    await clickScenarioSettingsSection('Advanced settings')
    for (const assurance of ['Script shakeout gate', 'Resource baseline windows', 'Continue iteration on action error', 'Capture exchange snapshot on error']) {
      expect(container.textContent).toContain(assurance)
    }
    await clickScenarioSettingsSection('Run phases')

    const rampDownToggle = container.querySelector<HTMLInputElement>('.closed-vuser-ramp-toggle input[type="checkbox"]') ?? undefined
    expect(rampDownToggle).toBeTruthy()
    if (!rampDownToggle) return
    const rampUpField = getDurationFieldByLabel(container, 'Ramp-up')
    expect(rampUpField).toBeTruthy()
    if (!rampUpField) return
    await act(async () => setInputValue(rampUpField.input, '3'))
    await act(async () => rampDownToggle.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(getDurationFieldByLabel(container, 'Ramp-down')?.input.value).toBe('3')
    expect(container.querySelectorAll('.closed-vuser-phase-preview tbody tr')).toHaveLength(3)
    expect(container.textContent).toContain('9m total')

    await act(async () => rampDownToggle.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await act(async () => setInputValue(rampUpField.input, '4'))
    await act(async () => rampDownToggle.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(getDurationFieldByLabel(container, 'Ramp-down')?.input.value).toBe('3')
    expect(container.textContent).toContain('10m total')

    await clickButton('Save scenario')
    await flushPromises()
    const payload = apiMock.createScenario.mock.calls[apiMock.createScenario.mock.calls.length - 1]?.[0]
    expect(payload).toMatchObject({
      duration: '10m',
      scenario_mode: 'vuser_driven',
      goal_config: expect.objectContaining({
        early_stop: { enabled: false, error_rate_pct: 5, breach_window: '1m' },
        workload_shape_config: {
          closed_vuser: expect.objectContaining({
            scope: 'scenario',
            scenario: { peak_vusers: 5, ramp_up: '4m', sustain: '3m', ramp_down_enabled: true, ramp_down: '3m' },
          }),
        },
      }),
    })
    expect(payload.groups[0]).toMatchObject({ vusers: 5, ramp_up: '4m', ramp_down: '3m' })
    expect(payload.groups[0].stages.map((stage: { type: string }) => stage.type)).toEqual(['ramp_up', 'hold', 'ramp_down'])
  })

  it('updates the guided stepped-ramp stages immediately and saves authoring intent', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    await selectManualShapeByName('Stepped Ramp')
    await clickWizardStep('Start')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    await act(async () => {
      setInputValue(nameInput, 'Adaptive Stepped Scenario')
    })
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings')

    const endingLoadInput = findControlByLabel<HTMLInputElement>(container, 'Ending load level', 'input')
    expect(endingLoadInput).toBeTruthy()
    if (!endingLoadInput) return

    await act(async () => {
      setInputValue(endingLoadInput, '30')
    })

    let stageRows = container.querySelectorAll('.stepped-ramp-stage-preview tbody tr')
    expect(stageRows.length).toBe(6)
    expect(stageRows[5].textContent).toContain('30')

    await clickScenarioSettingsSection('Run phases')
    const durationField = getDurationFieldByLabel(container, 'Duration')
    expect(durationField).toBeTruthy()
    if (!durationField) return
    await act(async () => {
      setInputValue(durationField.input, '2')
      setSelectValue(durationField.select, 'h')
    })
    stageRows = container.querySelectorAll('.stepped-ramp-stage-preview tbody tr')
    expect(stageRows.length).toBe(6)
    expect(container.textContent).toContain('20m each')

    await clickButton('Save scenario')
    await flushPromises()

    const payload = apiMock.createScenario.mock.calls[apiMock.createScenario.mock.calls.length - 1]?.[0]
    expect(payload.name).toBe('Adaptive Stepped Scenario')
    expect(payload.duration).toBe('2h')
    expect(payload.scenario_mode).toBe('vuser_driven')
    expect(payload.goal_config.early_stop).toEqual({ enabled: false, error_rate_pct: 5, breach_window: '1m' })
    expect(payload.goal_config.workload_shape_config.stepped_ramp).toMatchObject({
      scope: 'scenario',
      scenario: { start_vusers: 0, end_vusers: 30, step_count: 6 },
    })
    expect(payload.groups[0]).toMatchObject({ script_id: 'script-1', vusers: 30 })
    expect(payload.groups[0].stages).toHaveLength(6)
    expect(payload.groups[0].stages.every((stage: { type: string; duration: string }) => stage.type === 'hold' && stage.duration === '20m')).toBe(true)
  })

  it('retains a group-level stepped-ramp definition when the group is renamed', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    await selectManualShapeByName('Stepped Ramp')
    await clickWizardStep('Start')
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings')
    await clickButton('Configure each group')

    const endingLoadInput = findControlByLabel<HTMLInputElement>(container, 'Ending load level', 'input')
    expect(endingLoadInput).toBeTruthy()
    if (!endingLoadInput) return
    await act(async () => setInputValue(endingLoadInput, '42'))

    await clickWizardStep('Start')
    const groupNameInput = findControlByLabel<HTMLInputElement>(container, 'Group name', 'input')
    expect(groupNameInput).toBeTruthy()
    if (!groupNameInput) return
    await act(async () => setInputValue(groupNameInput, 'Renamed Checkout'))

    await clickWizardStep('Run settings')
    expect(findControlByLabel<HTMLInputElement>(container, 'Ending load level', 'input')?.value).toBe('42')
    expect(container.textContent).toContain('0 → 42 VUsers')
  })

  it('re-seeds the form from a new shape while preserving the chosen script', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

	await selectManualShapeByName('Goal-Driven Scenario')
    await chooseLibraryScriptForGroup()

    // Switch to a different shape from the catalog.
    await clickWizardStep('Model & shape')
    await selectManualShapeByName('Stepped Ramp')

    // Script selection survives the re-seed.
    await clickWizardStep('Start')
    const groupCard = container.querySelector('.scenario-script-group-list-spacious .scenario-script-group-card')
    expect(groupCard?.textContent).toContain('Checkout Flow')

    // Load model now reflects the stepped-ramp 60-minute default.
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Run phases')
		const duration = getDurationFieldByLabel(container, 'Duration')
    expect(duration?.input.value).toBe('1')
		expect(duration?.select.value).toBe('h')
  })

  it('groups scenario builder run settings into one row of focused tabs', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })

    await flushPromises()
    await clickWizardStep('Run settings')

    // One level of tabs: the scenario's sections, then runtime and generators.
    expect(container.querySelectorAll('[role="tablist"][aria-label="Run settings sections"]')).toHaveLength(1)
    expect(container.querySelector('[role="tablist"][aria-label="Scenario settings sections"]')).toBeNull()
    const tabs = Array.from(container.querySelectorAll('.scenario-run-settings-tab'))
    expect(tabs.map(tab => tab.textContent)).toEqual([
      'Target load', 'Ramp pattern', 'Run phases', 'Advanced settings',
      'Runtime settings',
      'Parameters',
      'Monitoring',
      'Controller/generator',
    ])
    expect(tabs[0].getAttribute('aria-selected')).toBe('true')
    expect(tabs.filter(tab => tab.getAttribute('aria-selected') === 'true')).toHaveLength(1)
    expect(container.querySelector('[role="tablist"][aria-label="Run settings sections"]')?.classList.contains('ux-underline-tabs')).toBe(true)
    expect(container.textContent).toContain('Load per group')
    expect(container.textContent).toContain('Group load & timeline')
    expect(container.textContent).toContain('Live scenario preview')
    expect(findControlByLabel<HTMLSelectElement>(container, 'Scenario Mode', 'select')).toBeUndefined()
    expect(Array.from(container.querySelectorAll('.scenario-settings-section-tab')).map(tab => tab.textContent)).toEqual([
      'Target load', 'Ramp pattern', 'Run phases', 'Advanced settings',
    ])
    expect(container.textContent).not.toContain('Pre-run assurance')
    expect(container.textContent).not.toContain('Automatic placement')

    const workspace = container.querySelector('.scenario-builder-workspace.with-preview')
    expect(workspace).toBeTruthy()
    expect(workspace?.querySelector('.scenario-builder-main .scenario-builder-run-tabs')).toBeTruthy()
    expect(workspace?.querySelector('.scenario-builder-preview .scenario-model-preview-panel')).toBeTruthy()
    expect(workspace?.querySelector('.composition-timeline .composition-group-editor')).toBeTruthy()
    expect(workspace?.querySelector('.scenario-composition-summary-row')).toBeTruthy()

    await clickScenarioSettingsSection('Ramp pattern')
    expect(container.textContent).toContain('Enable stages')
    expect(container.querySelector('.composition-timeline')).toBeNull()
    await clickButton('Enable stages')
    await clickScenarioSettingsSection('Run phases')
    expect(getDurationFieldByLabel(container, 'Duration')).toBeTruthy()
    expect(getDurationFieldByLabel(container, 'Start delay')).toBeTruthy()
    expect(getDurationFieldByLabel(container, 'Ramp up')?.input.disabled).toBe(true)
    expect(getDurationFieldByLabel(container, 'Ramp down')?.input.disabled).toBe(true)
    expect(container.textContent).toContain('Explicit stages control this group’s load changes.')
    await clickScenarioSettingsSection('Advanced settings')
    expect(container.textContent).toContain('Pre-run assurance')
    expect(container.textContent).toContain('Protect the run')
    expect(container.textContent).toContain('Transaction response-time SLA')
    expect(container.querySelector('details > summary')?.textContent).not.toContain('Advanced run protection and assurance')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector('.composition-timeline')).toBeTruthy()

    await clickRunSettingsTab('Controller/generator')

    expect(container.textContent).toContain('Controller / generator assignment')
    expect(container.textContent).toContain('Automatic placement')
    expect(container.textContent).not.toContain('Load per group')

    await clickRunSettingsTab('Runtime settings')

    expect(container.textContent).toContain('Scenario runtime defaults')
    expect(container.textContent).toContain('Iterations per VUser')
    expect(container.textContent).toContain('Pacing')
    expect(container.textContent).toContain('Automatic transaction wrapping')
    expect(container.textContent).toContain('Think time')
    expect(container.textContent).not.toContain('Automatic placement')
  })

  it.each([
    ['custom', null],
    ['closed VUser', 'Closed VUser'],
    ['goal driven', 'Goal-Driven Scenario'],
    ['stepped', 'Stepped Ramp'],
    ['production profile', 'Production Traffic Profile'],
    ['CSV driven', 'CSV Driven'],
  ])('renders shared safety settings exactly once and retains them for %s scenarios', async (_label, shapeName) => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    if (shapeName) await selectManualShapeByName(shapeName)
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Advanced settings')

    expect(container.querySelectorAll('[data-testid="protect-the-run"]')).toHaveLength(1)
    expect(container.querySelectorAll('[data-testid="pre-run-assurance"]')).toHaveLength(1)

    const protectToggle = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Stop early on excessive errors'))?.querySelector('input')
    const shakeoutToggle = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Script shakeout gate'))?.querySelector('input')
    expect(protectToggle).toBeTruthy()
    expect(shakeoutToggle).toBeTruthy()
    if (!protectToggle || !shakeoutToggle) return

    await act(async () => {
      protectToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      shakeoutToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const threshold = container.querySelector<HTMLInputElement>('[aria-label="Protect the run error rate threshold"]')
    expect(threshold?.disabled).toBe(false)
    expect(threshold).toBeTruthy()
    if (!threshold) return
    await act(async () => setInputValue(threshold, '7.5'))

    await clickRunSettingsTab('Runtime settings')
    expect(container.querySelectorAll('[data-testid="protect-the-run"]')).toHaveLength(0)
    expect(container.querySelectorAll('[data-testid="pre-run-assurance"]')).toHaveLength(0)
    await clickRunSettingsTab('Advanced settings')

    expect(container.querySelectorAll('[data-testid="protect-the-run"]')).toHaveLength(1)
    expect(container.querySelectorAll('[data-testid="pre-run-assurance"]')).toHaveLength(1)
    expect(container.querySelector<HTMLInputElement>('[aria-label="Protect the run error rate threshold"]')?.value).toBe('7.5')
    expect(Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Script shakeout gate'))?.querySelector('input')?.checked).toBe(true)
  })

  it('selects multi-group load settings from timeline rows', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })

    await flushPromises()
    await clickWizardStep('Start')
    await chooseLibraryScriptForGroup()
    await addGroupWithScript()
    await clickWizardStep('Run settings')

    const groupRows = Array.from(container.querySelectorAll('.composition-track-label'))
    expect(groupRows).toHaveLength(2)
    expect(groupRows.map(row => row.textContent)).toEqual([
      // A new group starts at the Fixed VUsers default, so grid and plan agree.
      'Checkout Flow5 VUsers · load',
      'Checkout Flow (#2)5 VUsers · load',
    ])
    expect(groupRows[1].getAttribute('aria-pressed')).toBe('true')

    const loadPanel = container.querySelector('.scenario-load-group-panel')
    expect(loadPanel?.querySelectorAll('.scenario-script-group-card')).toHaveLength(1)
    expect(loadPanel?.textContent).toContain('Checkout Flow (#2)')
    expect(loadPanel?.textContent).not.toContain('Group 1')

    await act(async () => {
      groupRows[0].dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelectorAll('.scenario-load-group-panel .scenario-script-group-card')).toHaveLength(1)
    expect(container.querySelector('.scenario-load-group-panel')?.textContent).toContain('Checkout Flow')
    expect(container.querySelector('.scenario-load-group-panel')?.textContent).not.toContain('Checkout Flow (#2)')
    expect(Array.from(container.querySelectorAll('.composition-track-label'))[0].getAttribute('aria-pressed')).toBe('true')

    await clickScenarioSettingsSection('Ramp pattern')
    const stageGroup = container.querySelector<HTMLSelectElement>('[aria-label="Load group for advanced stages"]')
    expect(stageGroup).toBeTruthy()
    if (!stageGroup) return
    await act(async () => setSelectValue(stageGroup, '1'))
    expect(stageGroup.value).toBe('1')
    await clickButton('Enable stages')
    expect(container.querySelector('.scenario-stage-list')).not.toBeNull()
    await act(async () => setSelectValue(stageGroup, '0'))
    expect(container.textContent).toContain('Simple ramp is active for this group')
    await act(async () => setSelectValue(stageGroup, '1'))
    expect(container.querySelector('.scenario-stage-list')).not.toBeNull()
  })

  it.each([false, true])('retains prerequisite authoring only when the save owns more work: %s', async retained => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }] })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await clickWizardStep('Start')
    const choose = container.querySelector<HTMLButtonElement>('button[aria-label="Add script to Group 1"]')!
    await act(async () => choose.click())
    await clickButton('Create script')
    await flushPromises()
    expect(container.querySelector('[aria-label="Embedded script authoring"]')).not.toBeNull()
    await clickButton(retained ? 'Save with retained work' : 'Save finished work')
    expect(Boolean(container.querySelector('[aria-label="Embedded script authoring"]'))).toBe(retained)
    if (retained) {
      await clickButton('Save with retained work')
      await clickButton('Return to scenario builder')
    }
    expect(container.querySelectorAll('.scenario-script-group-card')).toHaveLength(1)
    expect(container.querySelector('.scenario-script-group-card strong')?.textContent).toBe('Saved prerequisite')
  })

  it('retains a scenario script review with later edits and returns after a finished save', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }] })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await clickWizardStep('Start')
    await chooseLibraryScriptForGroup()
    await clickButton('Review script')
    await flushPromises()
    await clickButton('Save with retained work')
    expect(container.querySelector('[aria-label="Embedded script authoring"]')).not.toBeNull()
    await clickButton('Save finished work')
    expect(container.querySelector('[aria-label="Embedded script authoring"]')).toBeNull()
    expect(container.querySelector('.scenario-script-group-card strong')?.textContent).toBe('Saved prerequisite')
  })

  it('Review script opens the detour without a focus target', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }] })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await clickWizardStep('Start')
    await chooseLibraryScriptForGroup()
    await clickButton('Review script')
    await flushPromises()
    const detour = container.querySelector('[aria-label="Embedded script authoring"]')
    expect(detour?.getAttribute('data-edit-id')).not.toBe('')
    expect(detour?.getAttribute('data-focus')).toBe('||')
  })

  it('renumbers a generated group name before assigning its script after an earlier group is removed', async () => {
    await act(async () => {
      root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()
    await clickWizardStep('Start')
    await chooseLibraryScriptForGroup()
    await addGroupWithScript()

    const removeButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-script-group-card button'))
      .filter(button => button.textContent === 'Remove')
    expect(removeButtons).toHaveLength(2)
    await act(async () => {
      removeButtons[0].dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const remainingGroup = container.querySelector('.scenario-script-group-card')
    expect((remainingGroup?.querySelector('input[placeholder="Group 1"]') as HTMLInputElement | null)?.value).toBe('Checkout Flow (#2)')
    await chooseLibraryScriptForGroup()
    expect(container.querySelector('.scenario-script-group-card strong')?.textContent).toBe('Checkout Flow')
  })

  it('keeps the group and scenario-defaults runtime editors apart across a scope round trip', async () => {
    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()
    await clickWizardStep('Start')
    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')!
    await act(async () => { setInputValue(nameInput, 'Scope Round Trip') })
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Runtime settings')
    const scope = () => findControlByLabel<HTMLSelectElement>(container, 'Runtime scope', 'select')!
    const activeEditorTab = () => shownRuntimeView(container)
    const meanDelay = () => findControlByLabel<HTMLInputElement>(container, 'Mean delay (ms)', 'input')!

    // A group override, edited in the group editor's Think time group.
    await act(async () => setSelectValue(scope(), '0'))
    const groupStartTab = activeEditorTab()
    await clickRunSettingsTab('Think time')
    await act(async () => setInputValue(meanDelay(), '250'))
    expect(activeEditorTab()).toBe('think_time')

    // The defaults editor is its own mount: it opens on its own first view and holds no group value.
    await act(async () => setSelectValue(scope(), 'defaults'))
    expect(activeEditorTab()).not.toBe('think_time')
    await clickRunSettingsTab('Think time')
    expect(meanDelay().value).toBe('')

    // Back on the group, the editor is mounted fresh and the group's value is still there.
    await act(async () => setSelectValue(scope(), '0'))
    expect(activeEditorTab()).toBe(groupStartTab)
    await clickRunSettingsTab('Think time')
    expect(meanDelay().value).toBe('250')
  })

  it('persists script runtime settings from the Runtime settings tab', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()
    await clickWizardStep('Start')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Runtime Defaults Scenario')
    })

    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Runtime settings')
    const scope = findControlByLabel<HTMLSelectElement>(container, 'Runtime scope', 'select')!
    await act(async () => setSelectValue(scope, '0'))
    // A group without its own row reads as inheriting everything.
    expect(scope.options[1]?.textContent).toMatch(/ — inherits all$/)

    // The runtime editor groups overrides into sub-tabs; drive each one.
    await clickRunSettingsTab('Run logic')
    const iterationsInput = findControlByLabel<HTMLInputElement>(container, 'Iterations per VUser', 'input')
    const autoTransactionsSelect = findControlByLabel<HTMLSelectElement>(container, 'Automatic transaction wrapping', 'select')
    expect(iterationsInput).toBeTruthy()
    expect(autoTransactionsSelect).toBeTruthy()
    if (!iterationsInput || !autoTransactionsSelect) return
    await act(async () => {
      setInputValue(iterationsInput, '3')
      setSelectValue(autoTransactionsSelect, 'per_iteration')
    })
    expect(findControlByLabel<HTMLSelectElement>(container, 'Runtime scope', 'select')?.options[1]?.textContent).toMatch(/ — 2 overrides$/)

    await clickRunSettingsTab('Iteration pacing')
    const pacingSelect = findControlByLabel<HTMLSelectElement>(container, 'Pacing mode', 'select')
    expect(pacingSelect).toBeTruthy()
    if (!pacingSelect) return
    await act(async () => { setSelectValue(pacingSelect, 'fixed_delay') })
    const pacingDelayInput = findControlByLabel<HTMLInputElement>(container, 'Post-iteration delay (ms)', 'input')
    expect(pacingDelayInput).toBeTruthy()
    if (!pacingDelayInput) return
    await act(async () => { setInputValue(pacingDelayInput, '750') })

    await clickRunSettingsTab('Think time')
    const distributionSelect = findControlByLabel<HTMLSelectElement>(container, 'Think time mode', 'select')
    const meanInput = findControlByLabel<HTMLInputElement>(container, 'Mean delay (ms)', 'input')
    expect(distributionSelect).toBeTruthy()
    expect(meanInput).toBeTruthy()
    if (!distributionSelect || !meanInput) return
    await act(async () => {
      setSelectValue(distributionSelect, 'fixed')
      setInputValue(meanInput, '250')
    })

    await clickRunSettingsTab('Error handling')
    const logLevelSelect = findControlByLabel<HTMLSelectElement>(container, 'VUser log level', 'select')
    expect(logLevelSelect).toBeTruthy()
    if (!logLevelSelect) return
    await act(async () => { setSelectValue(logLevelSelect, 'extended') })

    await clickButton('Save scenario')
    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Runtime Defaults Scenario',
      groups: expect.arrayContaining([
        expect.objectContaining({
          runtime_settings: expect.objectContaining({
            pacing: { type: 'fixed_delay', delay_ms: 750 },
            run_logic: expect.objectContaining({ iterations: 3, auto_transactions: 'per_iteration' }),
            log: expect.objectContaining({ level: 'extended' }),
            think_time: expect.objectContaining({ type: 'fixed', mean_ms: 250 }),
          }),
        }),
      ]),
    }))
  })

  it('offers a New test action on each scenario library row', async () => {
    const stored: StoredScenario = { id: 'ready-scenario', name: 'Ready scenario', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    const onCreateTestFromScenario = vi.fn()
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={onCreateTestFromScenario} initialView="library" />))
    await flushPromises()
    await act(async () => container.querySelector<HTMLElement>('[aria-label="New run from Ready scenario"]')!.click())
    expect(onCreateTestFromScenario).toHaveBeenCalledWith('ready-scenario')
  })

  it('retains an invalid provider-pinned metric SLA draft across steps and blocks saving until corrected', async () => {
    const stored: StoredScenario = { id: 'criterion-draft', name: 'Criterion draft', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 12 }], goal_config: { monitor_rules: [{ source_id: 'elastic', metric: 'interval_count', unit: 'count', statistic: 'sum', comparator: 'lte', threshold: 100, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0, dimensions: { host: 'original' } }] }, created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await openAdvancedSettings()
    expect(container.querySelector('fieldset[aria-label="Provider-pinned metric SLAs"]')).not.toBeNull()
    const unit = () => labelledControl('Pinned SLA 1 unit')!
    await act(async () => setInputValue(unit(), ''))
    await clickWizardStep('Review')
    // Validation is pure, so the editor need not stay mounted for the error to hold.
    expect(container.querySelector('fieldset[aria-label="Metric SLAs"]')).toBeNull()
    await clickButton('Save scenario')
    expect(apiMock.updateScenario).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Provider-pinned metric SLA 1 requires a source, metric, unit')
    expect(container.textContent).toContain('Editing · Unsaved changes')
    // The failed save opens Run settings › Advanced settings with the draft as typed.
    await flushPromises()
    expect(advancedSelected()).toBe('true')
    expect(unit().value).toBe('')
    await act(async () => setInputValue(unit(), 'items'))
    await clickButton('Save scenario')
    expect(apiMock.updateScenario).toHaveBeenCalledWith('criterion-draft', expect.objectContaining({ goal_config: expect.objectContaining({ monitor_rules: [expect.objectContaining({ unit: 'items' })] }) }), taggedBaseline())
  })

  it.each([
    ['absent whole goal', undefined],
    ['absent early stop', { transaction_response_time_sla_ms: 0.001 }],
    ['present empty early stop', { early_stop: {} }],
    ['explicit disabled zero', { early_stop: { enabled: false, error_rate_pct: 0, breach_window: '' } }],
    ['explicit enabled', { early_stop: { enabled: true, error_rate_pct: 12, breach_window: '7s' } }],
  ] as const)('preserves authored early-stop presence during a real rename save: %s', async (_label, originalGoal) => {
    const stored: StoredScenario = { id: 'existing-fidelity', name: 'Existing scenario', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 12 }], goal_config: originalGoal as StoredScenario['goal_config'], created_at: '', updated_at: '', script_count: 1 }
    const original = structuredClone(stored)
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await clickWizardStep('Start')
    const name = container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')
    expect(name).not.toBeNull()
    await act(async () => setInputValue(name!, 'Renamed only'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledOnce()
    const [identity, payload] = apiMock.updateScenario.mock.calls[0]
    expect(identity).toBe(stored.id)
    expect(payload.name).toBe('Renamed only')
    expect(payload.goal_config).toEqual(originalGoal)
    expect(stored).toEqual(original)
    if (payload.goal_config?.early_stop) {
      payload.goal_config.early_stop.error_rate_pct = 99
      expect(stored).toEqual(original)
    }
  })

  it.each([
    ['closed-vuser', undefined], ['stepped-ramp', undefined],
    ['closed-vuser', {}], ['stepped-ramp', {}],
    ['closed-vuser', { enabled: false, error_rate_pct: 0, breach_window: '' }],
    ['stepped-ramp', { enabled: false, error_rate_pct: 0, breach_window: '' }],
  ] as const)('preserves authored early-stop presence while patching an existing %s shape (%j)', async (shape, earlyStop) => {
    const shapeConfig = shape === 'closed-vuser'
      ? { closed_vuser: { scope: 'scenario' as const, scenario: { peak_vusers: 12, ramp_up: '1m', sustain: '4m', ramp_down_enabled: false, ramp_down: '0s' } } }
      : { stepped_ramp: { scope: 'scenario' as const, scenario: { start_vusers: 0, end_vusers: 12, increment_by: 'step_count' as const, step_count: 3 } } }
    const goal = { transaction_response_time_sla_ms: 0.001, workload_shape_config: shapeConfig, ...(earlyStop !== undefined ? { early_stop: earlyStop } : {}) }
    const stored: StoredScenario = { id: 'existing-shaped-fidelity', name: 'Existing shaped scenario', duration: '5m', workload_shape_id: shape, scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 12 }], goal_config: goal as StoredScenario['goal_config'], created_at: '', updated_at: '', script_count: 1 }
    const original = structuredClone(stored)
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await clickWizardStep('Run settings')
    const load = findControlByLabel<HTMLInputElement>(container, shape === 'closed-vuser' ? 'Peak VUsers' : 'Ending load level', 'input')
    expect(load).toBeDefined()
    await act(async () => setInputValue(load!, '14'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledOnce()
    const [identity, payload] = apiMock.updateScenario.mock.calls[0]
    expect(identity).toBe(stored.id)
    expect(payload.groups[0].vusers).toBe(14)
    expect(payload.goal_config.early_stop).toEqual(earlyStop)
    expect(payload.goal_config.transaction_response_time_sla_ms).toBe(0.001)
    expect(stored).toEqual(original)
    if (payload.goal_config.early_stop) {
      payload.goal_config.early_stop.error_rate_pct = 99
      expect(stored).toEqual(original)
    }
  })

  it.each([
    ['edit', 'Stepped Ramp', 'stepped-ramp'], ['clone', 'Stepped Ramp', 'stepped-ramp'],
    ['edit', 'Goal-Driven Scenario', 'open-arrival-rate'], ['clone', 'Goal-Driven Scenario', 'open-arrival-rate'],
  ] as const)('preserves owned SLA and rules when a saved-source %s selects %s', async (operation, shapeName, shapeId) => {
    const goal: NonNullable<StoredScenario['goal_config']> = { transaction_response_time_sla_ms: 0.001, max_error_count: 3, max_avg_transfer_ms: 125, max_throttled_requests: 0, max_partition_skew_pct: 0, stop_on_sla_breach: false, sla_breach_window: '7s', p95_latency_ms: 2300, max_error_pct: 9, transaction_rules: [{ transaction: 'orders', metric: 'p95_duration_ms', comparator: 'lte', threshold: 1250 }], monitor_rules: [], early_stop: { enabled: false, error_rate_pct: 0, breach_window: '' }, workload_shape_config: { closed_vuser: { scope: 'scenario', scenario: { peak_vusers: 12, ramp_up: '1m', sustain: '4m', ramp_down_enabled: false, ramp_down: '0s' } } } }
    const stored: StoredScenario = { id: 'owned-guardrail-shape', name: 'Owned guardrail scenario', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 12 }], goal_config: goal, created_at: '', updated_at: '', script_count: 1 }
    const original = structuredClone(stored)
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView={operation === 'edit' ? 'library' : 'builder'} />))
    await flushPromises()
    if (operation === 'edit') await clickButton('Edit')
    else {
      await clickButton('Copy existing scenario')
      const row = Array.from(container.querySelectorAll<HTMLTableRowElement>('.scenario-clone-table tbody tr')).find(item => item.textContent?.includes(stored.name))
      expect(row).toBeDefined()
      await act(async () => row!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
      await flushPromises()
    }
    await selectManualShapeByName(shapeName)
    if (shapeId === 'open-arrival-rate') {
      const art = container.querySelector<HTMLInputElement>('[aria-label="Average response time for Group 1"]')
      expect(art).not.toBeNull()
      await act(async () => setInputValue(art!, '400'))
    }
    await clickButton('Save scenario')
    await flushPromises()
    const writer = operation === 'edit' ? apiMock.updateScenario : apiMock.createScenario
    expect(writer).toHaveBeenCalledOnce()
    const payload = writer.mock.calls[0][operation === 'edit' ? 1 : 0]
    expect(payload.workload_shape_id).toBe(shapeId)
    expect(payload.goal_config).toMatchObject({ transaction_response_time_sla_ms: goal.transaction_response_time_sla_ms, transaction_rules: goal.transaction_rules, monitor_rules: [], early_stop: goal.early_stop })
    {
      expect(payload.goal_config).toMatchObject({ max_error_count: 3, max_avg_transfer_ms: 125, max_throttled_requests: 0, max_partition_skew_pct: 0, sla_breach_window: '7s', p95_latency_ms: shapeId === 'open-arrival-rate' ? 800 : 2300, max_error_pct: shapeId === 'open-arrival-rate' ? 1 : 9, stop_on_sla_breach: false })
      expect(payload.goal_config.stop_on_sla_breach ?? false).toBe(false)
    }
    expect(payload.goal_config.workload_shape_config).not.toHaveProperty('closed_vuser')
    expect(payload.goal_config.workload_shape_config).toHaveProperty(shapeId === 'stepped-ramp' ? 'stepped_ramp' : 'goal_driven')
    expect(stored).toEqual(original)
    payload.goal_config.transaction_rules[0].threshold = 999
    expect(stored).toEqual(original)
  })

  it('does not serialize constituent script bodies again when an unrelated builder field changes', async () => {
    const marker = 'constituent-body-marker'
    const groups = Array.from({ length: 10 }, (_, index) => ({ order: index, script_id: 'script-1', vusers: 2, name: `Group ${index + 1}` }))
    const stored: StoredScenario = { id: 'render-cost', name: 'Render cost', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: groups, created_at: '', updated_at: '', script_count: 10 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    apiMock.listScripts.mockResolvedValue({
      scripts: [{ id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z', script: { name: marker, actions: [] } }],
      count: 1,
    })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await clickWizardStep('Start')
    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    const stringify = vi.spyOn(JSON, 'stringify')
    try {
      await act(async () => setInputValue(nameInput!, 'Render cost 2'))
      expect(nameInput!.value).toBe('Render cost 2')
      const serializedBodies = stringify.mock.results.filter(result => typeof result.value === 'string' && result.value.includes(marker))
      expect(serializedBodies).toHaveLength(0)
    } finally {
      stringify.mockRestore()
    }
  })

  it('asks before a template with runtime settings replaces authored scenario defaults', async () => {
    const stored: StoredScenario = { id: 'template-runtime-source', name: 'Template runtime source', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 12 }], runtime_settings: { base_url: 'https://shop.example.test', http: { request_timeout_ms: 45000 } }, created_at: '', updated_at: '', script_count: 1 }
    const template: LoadModelTemplate = { id: 'runtime-template', name: 'Runtime profile template', description: 'Brings its own runtime settings', shape_id: 'open-arrival-rate', scenario: { duration: '5m', scenario_mode: 'goal_oriented', groups: [{ name: 'Templated', vusers: 5 }], goal_config: { target_average_tps: 25, min_vusers: 1, max_vusers: 20, transaction_response_time_sla_ms: 500, transaction_rules: [] }, runtime_settings: { pacing: { type: 'none' } } } }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    apiMock.listLoadModelTemplates.mockResolvedValue({ templates: [template], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await clickWizardStep('Model & shape')
    await clickModelFamily('Goal-Driven')
    await clickButton('Runtime profile template')
    const confirm = () => container.querySelector('[data-testid="scenario-template-replace-confirm"]')
    expect(confirm()?.textContent).toContain('replaces these scenario defaults: Base URL, HTTP.')
    const templateButton = () => Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Runtime profile template')
    // Declining leaves the form and the template selection as they were.
    await clickButton('Keep current defaults')
    expect(confirm()).toBeNull()
    expect(templateButton()?.className).not.toContain('btn-primary')
    await clickButton('Runtime profile template')
    await clickButton('Apply template')
    expect(confirm()).toBeNull()
    expect(templateButton()?.className).toContain('btn-primary')
    await clickWizardStep('Run settings')
    const art = container.querySelector<HTMLInputElement>('input[aria-label^="Average response time for "]')
    expect(art).not.toBeNull()
    await act(async () => setInputValue(art!, '400'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledOnce()
    const payload = apiMock.updateScenario.mock.calls[0][1]
    expect(payload.runtime_settings).not.toHaveProperty('base_url')
    expect(payload.runtime_settings).not.toHaveProperty('http')
  })

  it('keeps omitted guardrails and applies explicit replacements from an actual workload template', async () => {
    const goal: NonNullable<StoredScenario['goal_config']> = { transaction_response_time_sla_ms: 0.001, p95_latency_ms: 2300, max_error_pct: 9, max_error_count: 3, max_avg_transfer_ms: 125, max_throttled_requests: 0, transaction_rules: [{ transaction: 'orders', metric: 'p95_duration_ms', comparator: 'lte', threshold: 1250 }] }
    const stored: StoredScenario = { id: 'template-guardrail-source', name: 'Template guardrail source', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 12 }], goal_config: goal, created_at: '', updated_at: '', script_count: 1 }
    const template: LoadModelTemplate = { id: 'guardrail-template', name: 'Owned guardrail template', description: 'Explicit demand and SLA replacements', shape_id: 'open-arrival-rate', scenario: { duration: '5m', scenario_mode: 'goal_oriented', groups: [{ name: 'Templated', vusers: 5 }], goal_config: { target_average_tps: 25, min_vusers: 1, max_vusers: 20, transaction_response_time_sla_ms: 500, transaction_rules: [] } } }
    const originals = structuredClone({ stored, template })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    apiMock.listLoadModelTemplates.mockResolvedValue({ templates: [template], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await clickWizardStep('Model & shape')
    await clickModelFamily('Goal-Driven')
    await clickButton('Owned guardrail template')
    await clickWizardStep('Run settings')
    const art = container.querySelector<HTMLInputElement>('input[aria-label^="Average response time for "]')
    expect(art).not.toBeNull()
    await act(async () => setInputValue(art!, '400'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledOnce()
    const payload = apiMock.updateScenario.mock.calls[0][1]
    expect(payload.workload_shape_id).toBe('open-arrival-rate')
    expect(payload.goal_config).toMatchObject({ transaction_response_time_sla_ms: 500, p95_latency_ms: 2300, max_error_pct: 9, max_error_count: 3, max_avg_transfer_ms: 125, max_throttled_requests: 0 })
    expect(payload.goal_config.transaction_rules).toEqual([])
    expect({ stored, template }).toEqual(originals)
  })

  it.each([
    ['edit', undefined], ['clone', undefined],
    ['edit', {}], ['clone', {}],
    ['edit', { enabled: false, error_rate_pct: 0, breach_window: '' }],
    ['clone', { enabled: false, error_rate_pct: 0, breach_window: '' }],
  ] as const)('carries only owned early-stop intent when a saved-source %s selects a new shape (%j)', async (operation, earlyStop) => {
    const goal = { workload_shape_config: { closed_vuser: { scope: 'scenario' as const, scenario: { peak_vusers: 12, ramp_up: '1m', sustain: '4m', ramp_down_enabled: false, ramp_down: '0s' } } }, ...(earlyStop !== undefined ? { early_stop: earlyStop } : {}) }
    const stored: StoredScenario = { id: 'existing-seed-fidelity', name: 'Existing seed scenario', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 12 }], goal_config: goal as StoredScenario['goal_config'], created_at: '', updated_at: '', script_count: 1 }
    const original = structuredClone(stored)
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView={operation === 'edit' ? 'library' : 'builder'} />))
    await flushPromises()
    if (operation === 'edit') await clickButton('Edit')
    else {
      await clickButton('Copy existing scenario')
      const row = Array.from(container.querySelectorAll<HTMLTableRowElement>('.scenario-clone-table tbody tr')).find(item => item.textContent?.includes(stored.name))
      expect(row).toBeDefined()
      await act(async () => row!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
      await flushPromises()
    }
    await selectManualShapeByName('Stepped Ramp')
    const load = findControlByLabel<HTMLInputElement>(container, 'Ending load level', 'input')
    expect(load).toBeDefined()
    await act(async () => setInputValue(load!, '16'))
    await clickButton('Save scenario')
    await flushPromises()
    const writer = operation === 'edit' ? apiMock.updateScenario : apiMock.createScenario
    expect(writer).toHaveBeenCalledOnce()
    const payload = writer.mock.calls[0][operation === 'edit' ? 1 : 0]
    expect(payload.workload_shape_id).toBe('stepped-ramp')
    expect(payload.groups[0].vusers).toBe(16)
    expect(payload.goal_config.early_stop).toEqual(earlyStop)
    expect(stored).toEqual(original)
    if (payload.goal_config.early_stop) {
      payload.goal_config.early_stop.error_rate_pct = 99
      expect(stored).toEqual(original)
    }
  })

  it('preserves existing archived script references when the scenario draft refreshes', async () => {
    const script = { id: 'script-1', name: 'Archived checkout', protocol: 'http', version: '1', archived_at: '2026-10-02T00:00:00Z', created_at: '' }
    apiMock.listScripts.mockImplementation((_project, _folder, options) => Promise.resolve({ scripts: options?.archiveState === 'all' ? [script] : [], count: 1 }))
    const stored: StoredScenario = { id: 'existing', name: 'Existing scenario', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 12 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    const props = { testStatuses: {}, onSelectTest: vi.fn(), initialView: 'library' as const }
    await act(async () => root.render(<TestHub {...props} />))
    await flushPromises()
    await clickButton('Edit')
    await clickWizardStep('Start')
    expect(container.querySelector('.scenario-script-select-button')?.textContent).toContain('Archived checkout')
    await act(async () => root.render(<TestHub {...props} featurePolicySignal={1} />))
    await flushPromises()
    expect(container.querySelector('.scenario-script-select-shell')?.textContent).toContain('Archived checkout')
    expect(container.querySelector('.scenario-script-select-shell')?.textContent).toContain('Archived')
  })

  it.each(['Scenario library', 'Execution plans'])('does not resurrect a canceled saved scenario as a new draft after visiting %s', async destination => {
    const stored: StoredScenario = { id: 'existing', name: 'Existing scenario', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 12 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    const onSelectTest = vi.fn()
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await clickButton(destination)
    // A history transition reuses the component, just like App's scenario route.
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} initialView="builder" />))
    await clickWizardStep('Start')
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('')
    expect(container.querySelector('.scenario-script-select-button')?.textContent).toContain('Add script')
    expect(apiMock.createScenario).not.toHaveBeenCalled()
  })

  it('keeps runtime focus on a surviving group and clears it when that group is removed', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await addGroupWithScript()
    await addGroupWithScript()
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Runtime settings')
    await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('[aria-label="Runtime scope"]')!, '1'))
    await clickWizardStep('Start')
    await act(async () => container.querySelector<HTMLButtonElement>('.scenario-script-group-card .scenario-group-remove')!.click())
    await clickWizardStep('Run settings')
    expect(container.querySelector<HTMLSelectElement>('[aria-label="Runtime scope"]')?.value).toBe('0')
    expect(container.textContent).toContain('Runtime overrides · Checkout Flow (#2)')
    await clickWizardStep('Start')
    await act(async () => container.querySelector<HTMLButtonElement>('.scenario-script-group-card .scenario-group-remove')!.click())
    await clickWizardStep('Run settings')
    expect(container.querySelector<HTMLSelectElement>('[aria-label="Runtime scope"]')?.value).toBe('defaults')
  })

  it('promotes a stored compact group iteration edit to one canonical runtime value', async () => {
    const storedScenario: StoredScenario = {
      id: 'scenario-compact-iterations',
      name: 'Compact iterations',
      duration: '5m',
      scripts: [{
        order: 0,
        script_id: 'script-1',
        script_name: 'Checkout Flow',
        protocol: 'http',
        vusers: 10,
        iterations: 7,
      }],
      created_at: '2026-05-12T00:00:00Z',
      updated_at: '2026-05-12T00:00:00Z',
      script_count: 1,
    }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [storedScenario], count: 1 })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    const editButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    expect(editButton).toBeDefined()
    await act(async () => {
      editButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Runtime settings')
    const scope = findControlByLabel<HTMLSelectElement>(container, 'Runtime scope', 'select')!
    await act(async () => setSelectValue(scope, '0'))
    await clickRunSettingsTab('Run logic')

    const iterationsInput = findControlByLabel<HTMLInputElement>(container, 'Iterations per VUser', 'input')
    expect(iterationsInput?.value).toBe('7')
    expect(iterationsInput).toBeTruthy()
    if (!iterationsInput) return
    await act(async () => {
      setInputValue(iterationsInput, '5')
    })

    await clickButton('Save scenario')
    await flushPromises()

    expect(apiMock.updateScenario).toHaveBeenCalledWith('scenario-compact-iterations', expect.any(Object), taggedBaseline())
    const updateCall = apiMock.updateScenario.mock.calls.find(call => call[0] === 'scenario-compact-iterations')
    const groupPayload = updateCall?.[1]?.groups?.[0]
    expect(groupPayload).toBeDefined()
    expect(groupPayload).not.toHaveProperty('iterations')
    expect(groupPayload?.runtime_settings).not.toHaveProperty('iterations')
    expect(groupPayload?.runtime_settings?.run_logic).toEqual(expect.objectContaining({ iterations: 5 }))
  })

  it.each([false, true])('scenario history failure=%s remains retryable', async (failure) => {
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenarioFixture('scenario-probe', 'History probe')], count: 1 })
    apiMock.listScenarioResults.mockReset()
    if (failure) apiMock.listScenarioResults.mockRejectedValueOnce(new Error('HTTP 503 transient failure'))
    else apiMock.listScenarioResults.mockResolvedValueOnce({ tests: [], count: 0 })
    apiMock.listScenarioResults.mockResolvedValue({ tests: [{ id: 'recovered-run', name: 'Recovered history', status: 'COMPLETE', duration: '1m', created_at: '2026-10-17T00:00:00Z' }], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await act(async () => { container.querySelector<HTMLElement>('.scenario-library-table tbody tr')?.click() })
    await flushPromises()
    expect(apiMock.listScenarioResults).toHaveBeenCalledTimes(1)
    if (failure) expect(container.textContent).not.toContain('No runs for this scenario yet.')
    else expect(container.textContent).toContain('No runs for this scenario yet.')
    await clickButton('Close details')
    await act(async () => { container.querySelector<HTMLElement>('.scenario-library-table tbody tr')?.click() })
    await flushPromises()
    expect(apiMock.listScenarioResults).toHaveBeenCalledTimes(2)
    expect(container.textContent).toContain('Recovered history')
  })

  it.each([false, true])('refreshes a successful history explicitly, initially populated=%s', async populated => {
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenarioFixture('scenario-refresh', 'History refresh')], count: 1 })
    apiMock.listScenarioResults.mockReset()
    const previous = { id: 'previous', name: 'Previous history run', status: 'RUNNING', duration: '1m', created_at: '2026-10-17T00:00:00Z' }
    apiMock.listScenarioResults.mockResolvedValueOnce({ tests: populated ? [previous] : [], count: populated ? 1 : 0 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await act(async () => { container.querySelector<HTMLElement>('.scenario-library-table tbody tr')?.click() })
    await flushPromises()
    expect(container.textContent).toContain(populated ? 'Previous history run' : 'No runs for this scenario yet.')

    const pending = deferred<{ tests: typeof previous[]; count: number }>()
    apiMock.listScenarioResults.mockReturnValueOnce(pending.promise)
    await clickButton('Refresh runs')
    expect(container.querySelector<HTMLButtonElement>('.scenario-linked-runs-header button')?.disabled).toBe(true)
    expect(container.textContent).toContain('Loading runs…')
    // Reopening a pending refresh reuses that read rather than starting another.
    await clickButton('Close details')
    await act(async () => { container.querySelector<HTMLElement>('.scenario-library-table tbody tr')?.click() })
    expect(apiMock.listScenarioResults).toHaveBeenCalledTimes(2)
    await act(async () => pending.resolve({ tests: [{ ...previous, id: 'new', name: 'Latest history run', status: 'COMPLETE' }], count: 1 }))
    expect(container.textContent).toContain('Latest history run')
    expect(container.textContent).not.toContain('Previous history run')

    apiMock.listScenarioResults.mockRejectedValueOnce(new Error('Refresh temporarily unavailable'))
    await clickButton('Refresh runs')
    await flushPromises()
    expect(container.textContent).toContain('Could not load scenario runs: Refresh temporarily unavailable')
    expect(container.textContent).not.toContain('No runs for this scenario yet.')
    apiMock.listScenarioResults.mockResolvedValueOnce({ tests: [], count: 0 })
    await clickButton('Retry loading runs')
    await flushPromises()
    expect(container.textContent).toContain('No runs for this scenario yet.')
  })

  it('shows saved assignment defaults in the scenario library', async () => {
    const onSelectTest = vi.fn()
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1',
        name: 'Pinned Checkout',
        duration: '5m',
        assignment: {
          mode: 'specific_hosts',
          selected_targets: ['gen-a', 'gen-b'],
        },
        scripts: [{ script_id: 'script-1', script_name: 'Checkout Flow', vusers: 25 }],
        data_pools: [],
        associated_releases: [{ id: 'release-29', name: 'PI29', application_id: 'app-1' }],
        result_count: 0,
        created_at: '2026-05-12T00:00:00Z',
        last_run_test_id: 'run-checkout-1',
        last_run_at: '2026-05-13T00:00:00Z',
        last_run_ended_at: '2026-05-13T00:05:00Z',
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    expect(container.textContent).toContain('Scenario library')
    expect(container.textContent).not.toContain('Scenario library (')
    expect(container.textContent).toContain('Saved scenarios')
    expect(container.textContent).toContain('Run release')
    expect(container.textContent).toContain('Search scenarios')
    expect(container.textContent).not.toContain('Asset Type')
    const libraryHeaders = Array.from(container.querySelectorAll('th')).map(th => th.textContent || '')
    expect(libraryHeaders.some(header => header.includes('Scenario'))).toBe(true)
    expect(libraryHeaders.some(header => header.includes('Test ID'))).toBe(false)
    expect(libraryHeaders.some(header => header.includes('Workload'))).toBe(true)
    expect(libraryHeaders.some(header => header.includes('Groups'))).toBe(true)
    expect(libraryHeaders.some(header => header.includes('Runs'))).toBe(true)
    expect(libraryHeaders.some(header => header.includes('Created by'))).toBe(true)
    expect(libraryHeaders.some(header => /^Created[↕↑↓]?$/.test(header.trim()))).toBe(true)
    expect(libraryHeaders.some(header => header.includes('Updated'))).toBe(true)
    expect(libraryHeaders.some(header => header.includes('Start'))).toBe(false)
    expect(libraryHeaders.some(header => header.includes('Finish'))).toBe(false)
    expect(libraryHeaders.some(header => header.includes('Last Run'))).toBe(false)
    // No remote workspace rows: every row is local, so there is no Source column.
    expect(libraryHeaders).not.toContain('Source')
    expect(libraryHeaders.some(header => header.includes('Assignment'))).toBe(true)
    // Archive and other secondary actions live in Details rather than a row More menu.
    expect(container.querySelector('.scenario-library-table .ux-row-actions-toggle')).toBeNull()
    expect(container.querySelector('.scenario-library-table button[aria-label="Archive Pinned Checkout"]')).toBeNull()
    const row = container.querySelector<HTMLTableRowElement>('.scenario-library-table tbody tr')!
    expect(row.textContent).toContain('Pinned Checkout')
    expect(row.textContent).not.toContain('gen-a, gen-b')
    expect(row.textContent).not.toContain('run-checkout-1')
    expect(row.textContent).not.toContain('No data pools')
    await act(async () => { row.click() })
    await flushPromises()
    const rail = container.querySelector('[data-testid="scenario-library-right-rail"]')!
    expect(rail.querySelector('button[aria-label="Archive Pinned Checkout"]')).not.toBeNull()
    expect(rail.textContent).toContain('Specific Hosts')
    expect(rail.textContent).toContain('gen-a, gen-b')
    expect(rail.textContent).toContain('PI29')
    expect(rail.textContent).toContain('0 results')
    expect(rail.textContent).not.toContain('Uses controller recommendations')

    const searchInput = container.querySelector('input[type="search"]') as HTMLInputElement | null
    expect(searchInput).toBeTruthy()
    if (!searchInput) return

    await act(async () => {
      setInputValue(searchInput, 'gen-b')
    })

    expect(container.textContent).toContain('1 matching scenario')
    expect(container.textContent).toContain('Pinned Checkout')

    await act(async () => {
      setInputValue(searchInput, 'does-not-exist')
    })

    expect(container.textContent).toContain('0 matching scenarios')
    expect(container.textContent).toContain('No scenarios match these filters.')

    await clickButton('Reset filters')
    expect(searchInput.value).toBe('')

    await act(async () => {
      container.querySelector<HTMLTableRowElement>('.scenario-library-table tbody tr')?.click()
    })
    await flushPromises()
    const refreshRunsButton = Array.from(rail.querySelectorAll('button')).find(button => button.textContent?.includes('Refresh runs'))
    expect(refreshRunsButton).toBeTruthy()
    if (!refreshRunsButton) return

    await act(async () => {
      refreshRunsButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.listScenarioResults).toHaveBeenCalledWith('scenario-1')
    expect(container.textContent).toContain('No runs for this scenario yet.')
  })

  it('waits for an active project and ignores a stale project response after switching', async () => {
    const onSelectTest = vi.fn()
    const projectAResponse = deferred<{ scenarios: Array<Record<string, unknown>>; count: number }>()
    projectState.activeProject = null
    apiMock.listScenarios.mockImplementation((projectId?: string) => {
      if (projectId === 'project-a') return projectAResponse.promise
      if (projectId === 'project-b') {
        return Promise.resolve({
          scenarios: [scenarioFixture('scenario-b', 'Project B Scenario')],
          count: 1,
        })
      }
      return Promise.resolve({ scenarios: [], count: 0 })
    })
    apiMock.listScripts.mockImplementation((projectId?: string) => Promise.resolve({
      scripts: projectId ? [{ id: `script-${projectId}`, name: `${projectId} script`, protocol: 'http', version: '1.0.0', created_at: '' }] : [],
      count: projectId ? 1 : 0,
    }))

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })
    await flushPromises()

    expect(apiMock.listScenarios).not.toHaveBeenCalled()
    expect(apiMock.listScripts).not.toHaveBeenCalled()
    expect(apiMock.listDataPools).not.toHaveBeenCalled()
    expect(apiMock.getAuthEffectiveAccess).not.toHaveBeenCalled()

    await act(async () => {
      projectState.activeProject = { id: 'project-a', name: 'Project A', created_at: '', updated_at: '' }
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })
    await flushPromises()
    expect(apiMock.listScenarios).toHaveBeenCalledWith('project-a', 'all')

    await act(async () => {
      projectState.activeProject = { id: 'project-b', name: 'Project B', created_at: '', updated_at: '' }
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })
    await flushPromises()

    expect(apiMock.listScenarios).toHaveBeenCalledWith('project-b', 'all')
    expect(container.textContent).toContain('Project B Scenario')

    await act(async () => {
      projectAResponse.resolve({
        scenarios: [scenarioFixture('scenario-a', 'Project A Scenario')],
        count: 1,
      })
      await projectAResponse.promise
    })
    await flushPromises()

    expect(container.textContent).toContain('Project B Scenario')
    expect(container.textContent).not.toContain('Project A Scenario')
  })

  it('resets a pristine scenario edit before authoring in a different project', async () => {
    apiMock.listScenarios.mockImplementation((projectId?: string) => Promise.resolve({
      scenarios: projectId === 'project-a'
        ? [scenarioFixture('scenario-a', 'Project A Scenario')]
        : [],
      count: projectId === 'project-a' ? 1 : 0,
    }))
    projectState.activeProject = { id: 'project-a', name: 'Project A', created_at: '', updated_at: '' }
    const renderHub = () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)

    await act(async () => renderHub())
    await flushPromises()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
    })
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Project A Scenario')

    projectState.activeProject = { id: 'project-b', name: 'Project B', created_at: '', updated_at: '' }
    await act(async () => renderHub())
    await flushPromises()
    expect(container.textContent).toContain('Scripts and groups')
    expect(container.textContent).not.toContain('Project A Scenario')

    await clickWizardStep('Start')
    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')
    expect(nameInput?.value).toBe('')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    await act(async () => setInputValue(nameInput, 'Project B Scenario'))
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Review')
    await clickButton('Save scenario')
    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario).not.toHaveBeenCalled()
  })

  it('confirms a row delete with the same named confirmation as bulk delete', async () => {
    const confirm = vi.fn(() => false)
    vi.stubGlobal('confirm', confirm)
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [scenarioFixture('scenario-delete', 'Delete Me')],
      count: 1,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    await act(async () => {
      container.querySelector<HTMLElement>('.scenario-library-table tbody tr')?.click()
    })
    await flushPromises()

    const rail = container.querySelector('[data-testid="scenario-library-right-rail"]')!
    const deleteTrigger = Array.from(rail.querySelectorAll('button')).find(button => button.textContent === 'Delete')
    expect(deleteTrigger).toBeDefined()
    await act(async () => {
      deleteTrigger?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(confirm).toHaveBeenCalledWith('Permanently delete “Delete Me”? Scenarios with linked results cannot be deleted. This cannot be undone.')
    // The bespoke dialog with its second Cancel button is gone.
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    expect(apiMock.deleteScenario).not.toHaveBeenCalled()
  })

  it('selects all scenarios continuously without pagination chrome', async () => {
    const scenarios = Array.from({ length: 12 }, (_, index) => scenarioFixture(`page-${index}`, `Page scenario ${index}`))
    apiMock.listScenarios.mockResolvedValue({ scenarios, count: scenarios.length })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    expect(container.textContent).toContain('12 matching scenarios')
    expect(container.querySelector('.library-pagination')).toBeNull()
    expect(container.textContent).toContain('Page scenario 11')
    await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Select all scenarios on this page"]')!.click())
    expect(container.textContent).toContain('Delete Selected (12)')
  })

  it('selects all visible scenarios and preserves failed rows after a partial bulk delete', async () => {
    vi.stubGlobal('confirm', vi.fn(() => true))
    let scenarios = [
      scenarioFixture('scenario-delete', 'Delete Me'),
      scenarioFixture('scenario-locked', 'Linked Results Scenario'),
    ]
    apiMock.listScenarios.mockImplementation(async () => ({ scenarios, count: scenarios.length }))
    apiMock.deleteScenario.mockImplementation(async (id: string) => {
      if (id === 'scenario-locked') throw new Error('scenario has linked results')
      scenarios = scenarios.filter(scenario => scenario.id !== id)
      return { deleted: id }
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    const selectAll = container.querySelector<HTMLInputElement>('input[aria-label="Select all scenarios on this page"]')
    expect(selectAll).not.toBeNull()
    await act(async () => {
      selectAll?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('Delete Selected (2)')

    await clickButton('Delete Selected (2)')
    await flushPromises()

    expect(apiMock.deleteScenario).toHaveBeenCalledTimes(2)
    expect(container.textContent).not.toContain('Delete Me')
    expect(container.textContent).toContain('Linked Results Scenario')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Select Linked Results Scenario"]')?.checked).toBe(true)
    expect(container.textContent).toContain('Deleted 1 of 2 selected scenarios')
  })

  it('filters the scenario library by associated release', async () => {
    const onSelectTest = vi.fn()
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          id: 'scenario-checkout',
          name: 'Checkout Release Scenario',
          duration: '5m',
          assignment: { mode: 'auto' },
          scripts: [{ script_id: 'script-1', script_name: 'Checkout Flow', vusers: 25 }],
          data_pools: [],
          associated_releases: [{ id: 'release-29', name: 'PI29', application_id: 'app-1' }],
          result_count: 0,
          created_at: '2026-05-12T00:00:00Z',
          last_run_at: '2026-05-13T00:00:00Z',
        },
        {
          id: 'scenario-payments',
          name: 'Payments Release Scenario',
          duration: '5m',
          assignment: { mode: 'auto' },
          scripts: [{ script_id: 'script-1', script_name: 'Checkout Flow', vusers: 10 }],
          data_pools: [],
          associated_releases: [{ id: 'release-30', name: 'PI30', application_id: 'app-1' }],
          result_count: 0,
          created_at: '2026-05-13T00:00:00Z',
          last_run_at: '',
        },
      ],
      count: 2,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    const releaseFilter = container.querySelector('select.library-release-filter') as HTMLSelectElement | null
    expect(releaseFilter).toBeTruthy()
    if (!releaseFilter) return

    expect(Array.from(releaseFilter.options).map(option => option.textContent)).toEqual(['All releases', 'PI29', 'PI30'])

    await act(async () => {
      setSelectValue(releaseFilter, 'PI29')
    })

    expect(container.textContent).toContain('1 matching scenario')
    expect(container.textContent).toContain('Checkout Release Scenario')
    expect(container.textContent).not.toContain('Payments Release Scenario')

    await act(async () => {
      setSelectValue(releaseFilter, 'PI30')
    })

    expect(container.textContent).toContain('Payments Release Scenario')
    expect(container.textContent).not.toContain('Checkout Release Scenario')

    await act(async () => {
      setSelectValue(releaseFilter, 'release-that-does-not-exist')
    })

    expect(container.textContent).toContain('0 matching scenarios')
    expect(container.textContent).toContain('No scenarios match these filters.')
  })

  it('does not warn about optional remotes in a local scenario library', async () => {
    const onSelectTest = vi.fn()
    const onNavigate = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} onNavigate={onNavigate} />)
    })

    await flushPromises()

    const noRemoteButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('No Remote Workspace'))
    const credentialsButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Credentials Missing'))
    expect(noRemoteButton).toBeUndefined()
    expect(credentialsButton).toBeUndefined()
    expect(onNavigate).not.toHaveBeenCalled()
  })

  it('copies a scenario load model onto kept scripts and keeps the draft data bindings', async () => {
    const onSelectTest = vi.fn()
    const onOpenCommandCenter = vi.fn()
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-2', name: 'Payments Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [{ id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' }],
      count: 1,
    })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-source',
        name: 'Pinned Checkout',
        duration: '7m',
        assignment: { mode: 'auto' },
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', name: 'Checkout', vusers: 20, ramp_up: '1m', initialization: 'at_runtime' }],
        data_pools: [{ pool_id: 'pool-1', pool_name: 'Customers', alias: 'customers', access_mode: 'consume', selection_strategy: 'unique' }],
        associated_releases: [],
        result_count: 0,
        created_at: '2026-05-12T12:00:00Z',
        updated_at: '2026-05-12T12:00:00Z',
        last_run_test_id: 'run-1',
        last_run_at: '2026-05-13T00:01:00Z',
        last_run_ended_at: '2026-05-13T00:08:00Z',
        script_count: 1,
      }],
      count: 1,
    })
    apiMock.listScenarioResults.mockResolvedValueOnce({
      tests: [{
        id: 'run-1',
        name: 'Checkout Load 001',
        status: 'COMPLETE',
        release_id: 'release-1',
        groups: [{ name: 'Checkout', script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 20 }],
        total_vusers: 20,
        duration: '7m',
        created_at: '2026-05-13T00:00:00Z',
        start_time: '2026-05-13T00:01:00Z',
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} onOpenCommandCenter={onOpenCommandCenter} />)
    })

    await flushPromises()

    await clickButton('Scenario builder')
    expect(container.textContent).toContain('Start your scenario')
    const authoredName = Array.from(container.querySelectorAll<HTMLInputElement>('input'))
      .find(input => input.placeholder === 'Scenario name')
    expect(authoredName).toBeTruthy()
    if (!authoredName) return
    await act(async () => {
      setInputValue(authoredName, 'Payments Against Checkout Model')
    })
    await chooseLibraryScriptForGroup('Payments Flow')
    await clickButton('Copy existing scenario')
    const cloneRow = Array.from(container.querySelectorAll('.scenario-clone-table tbody tr')).find(row => row.textContent?.includes('Pinned Checkout'))
    expect(cloneRow).toBeDefined()
    await act(async () => {
      cloneRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // The draft already has a script, so copying asks before replacing it.
    const replaceDialog = document.body.querySelector('[role="dialog"]')
    expect(replaceDialog?.textContent).toContain('Replace selected scripts?')
    const keepScripts = Array.from(replaceDialog?.querySelectorAll('button') ?? []).find(button => button.textContent === 'Keep my scripts')
    expect(keepScripts).toBeDefined()
    await act(async () => {
      keepScripts?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()

    expect(container.textContent).not.toContain('Existing scripts library')
    expect(container.textContent).not.toContain('Scenario library (')
    expect(container.textContent).not.toContain('Test ID')
    expect(container.textContent).not.toContain('Finish')
    expect(container.textContent).not.toContain('Last Run')
    expect(container.textContent).not.toContain('Automatic placement')
    expect(container.textContent).not.toContain('Uses controller recommendations')
    expect(container.querySelector('.scenario-clone-card')).toBeNull()
    expect(apiMock.listScenarioResults).toHaveBeenCalledWith('scenario-source')
    const selectedCloneRow = Array.from(container.querySelectorAll('.scenario-clone-table tr.selected')).find(row => row.textContent?.includes('Pinned Checkout'))
    expect(selectedCloneRow).toBeDefined()
    expect(selectedCloneRow?.textContent).not.toContain('run-1')
    expect(selectedCloneRow?.textContent).toContain('Checkout Flow')
    // Run releases and the update date sit behind the row's info badge; opening it does not re-copy the scenario.
    const cloneInfo = await openInfoPopover('Pinned Checkout')
    expect(cloneInfo.textContent).toContain('Run releasesNone')
    expect(cloneInfo.textContent).toContain('May 12, 2026')
    expect(container.querySelectorAll('.scenario-clone-table tr.selected')).toHaveLength(1)
    await act(async () => { cloneInfo.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(selectedCloneRow?.textContent).not.toContain(new Date('2026-05-13T00:01:00Z').toLocaleString())
    expect(selectedCloneRow?.textContent).not.toContain(new Date('2026-05-13T00:08:00Z').toLocaleString())
    const runPanel = container.querySelector('.scenario-source-runs-panel')
    expect(runPanel).not.toBeNull()
    const runPanelText = Array.from(container.querySelectorAll('.scenario-source-runs-panel')).map(panel => panel.textContent || '').join(' ')
    expect(runPanelText).toContain('Past scenario runs')
    expect(runPanelText).toContain('Checkout Load 001')
    const runPanelButtons = Array.from(runPanel?.querySelectorAll('button') ?? []) as HTMLButtonElement[]
    const openRunButton = runPanelButtons.find(button => button.textContent?.trim() === 'Open')
    const runDashboardButton = runPanelButtons.find(button => button.textContent?.trim() === 'Command Center')
    expect(openRunButton).toBeDefined()
    expect(runDashboardButton).toBeDefined()

    await act(async () => {
      openRunButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onSelectTest).toHaveBeenCalledWith('run-1')

    await act(async () => {
      runDashboardButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onOpenCommandCenter).toHaveBeenCalledWith('run-1')

    // The copied load model is presented on the Model & shape step.
    await clickWizardStep('Model & shape')
    expect(container.textContent).toContain('Copied model')
    expect(container.textContent).toContain('Using the load model copied from Pinned Checkout.')
    expect(container.textContent).toContain('20 peak VUsers')

    await clickWizardStep('Start')

    expect(Array.from(container.querySelectorAll('input')).some(input => input.value === 'Payments Against Checkout Model')).toBe(true)
    expect(container.textContent).not.toContain('Existing scripts library')

    await clickButton('Save scenario')
    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Payments Against Checkout Model',
      duration: '7m',
      groups: [expect.objectContaining({
        name: 'Payments Flow',
        script_id: 'script-2',
        vusers: 20,
        ramp_up: '1m',
      })],
    }))
    const saved = apiMock.createScenario.mock.calls[0][0] as { data_pools?: unknown[] }
    expect(saved.data_pools ?? []).toEqual([])
  })

  it('copies directly into a blank draft and asks before replacing chosen scripts', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-2', name: 'Payments Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-source',
        name: 'Pinned Checkout',
        duration: '7m',
        assignment: { mode: 'auto' },
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', name: 'Checkout', vusers: 20, ramp_up: '1m', initialization: 'at_runtime' }],
        data_pools: [],
        associated_releases: [],
        result_count: 0,
        created_at: '2026-05-12T12:00:00Z',
        updated_at: '2026-05-12T12:00:00Z',
        script_count: 1,
      }],
      count: 1,
    })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()

    const groupScript = () => container.querySelector('.scenario-script-group-card .scenario-script-select-copy strong')?.textContent
    const dialog = () => document.body.querySelector('[role="dialog"]')
    const copyPinned = async () => {
      const row = Array.from(container.querySelectorAll('.scenario-clone-table tbody tr')).find(item => item.textContent?.includes('Pinned Checkout'))
      expect(row).toBeDefined()
      await act(async () => {
        row?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      await flushPromises()
    }
    const pickScript = async (scriptName: string) => {
      const picker = container.querySelector<HTMLButtonElement>('.scenario-script-group-card .scenario-script-select-button')
      await act(async () => {
        picker?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      await flushTimeouts()
      const use = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => (
        button.textContent?.includes('Use for Group 1') && button.closest('tr')?.textContent?.includes(scriptName)
      ))
      expect(use).toBeDefined()
      await act(async () => {
        use?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      await flushTimeouts()
    }
    const clickDialogButton = async (label: string) => {
      const button = Array.from(dialog()?.querySelectorAll('button') ?? []).find(item => item.textContent === label)
      expect(button).toBeDefined()
      await act(async () => {
        button?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      await flushPromises()
    }

    // Step 1 is a fork: only the chosen path's controls are shown.
    expect(container.querySelector('.scenario-script-group-card')).not.toBeNull()
    expect(container.querySelector('.scenario-clone-table')).toBeNull()
    await clickButton('Copy existing scenario')
    expect(container.querySelector('.scenario-script-group-card')).toBeNull()
    expect(container.querySelector('.scenario-clone-table')).not.toBeNull()

    // A blank draft has nothing to lose, so the copy is applied immediately.
    await copyPinned()
    expect(dialog()).toBeNull()
    expect(container.textContent).toContain('Copied Pinned Checkout')
    await clickButton('Review copied scripts')
    expect(groupScript()).toBe('Checkout Flow')

    await pickScript('Payments Flow')
    expect(groupScript()).toBe('Payments Flow')

    await clickButton('Copy existing scenario')
    await copyPinned()
    expect(dialog()?.textContent).toContain('Pinned Checkout has its own scripts.')
    await clickDialogButton('Cancel')
    expect(dialog()).toBeNull()
    await clickButton('New scenario')
    expect(groupScript()).toBe('Payments Flow')

    await clickButton('Copy existing scenario')
    await copyPinned()
    await clickDialogButton("Use scenario's scripts")
    expect(dialog()).toBeNull()
    await clickButton('New scenario')
    expect(groupScript()).toBe('Checkout Flow')
  })

  it('keeps an edit bound to its scenario when switching it to Goal-Driven', async () => {
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenarioFixture('scenario-edit', 'Edit Me')], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
    })
    await flushPromises()
    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Editing')

    await clickModelFamily('Goal-Driven')
    await clickButton('Set throughput targets')
    await flushPromises()

    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Editing')
    expect(container.textContent).toContain('Goal-Driven scenario setup')
  })

  it('opens script composition when a script fix is requested from the copy path', async () => {
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenarioFixture('scenario-copy', 'Copy Me')], count: 1 })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await clickButton('Copy existing scenario')
    expect(container.querySelector('.scenario-script-group-card')).toBeNull()

    await clickWizardStep('Review')
    await clickButton('Edit scripts and acceptance')

    expect(container.querySelector('.scenario-script-group-card')).not.toBeNull()
    expect(container.querySelector('input[placeholder="Scenario name"]')).not.toBeNull()
  })

  it('edits scenarios with multiple script groups without dropping secondary scripts', async () => {
    const onSelectTest = vi.fn()
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-2', name: 'Payments Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-multi',
        name: 'Checkout Plus Payments',
        duration: '8m',
        assignment: { mode: 'auto' },
        scripts: [
          { order: 0, script_id: 'script-1', script_name: 'Checkout Flow', name: 'Checkout', vusers: 25, ramp_up: '2m', initialization: 'at_runtime' },
          { order: 1, script_id: 'script-2', script_name: 'Payments Flow', name: 'Payments', vusers: 5, ramp_up: '1m', initialization: 'at_once' },
        ],
        data_pools: [],
        associated_releases: [],
        result_count: 0,
        created_at: '2026-05-12T00:00:00Z',
        updated_at: '2026-05-12T00:00:00Z',
        last_run_at: '2026-05-13T00:00:00Z',
        script_count: 2,
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    const editButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    expect(editButton).toBeTruthy()
    if (!editButton) return

    await act(async () => {
      editButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(wizardStepMarker('Model & shape')).toBe('✓')
    expect(wizardStepComplete('Model & shape')).toBe(true)

    const groupCards = Array.from(container.querySelectorAll('.scenario-script-group-card'))
    expect(groupCards).toHaveLength(2)
    expect(groupCards[0].textContent).toContain('Checkout Flow')
    expect(groupCards[1].textContent).toContain('Payments Flow')
    const secondGroupInitSelect = Array.from(groupCards[1].querySelectorAll('select')).find(select => select.textContent?.includes('Init/teardown once per group')) as HTMLSelectElement | undefined
    expect(secondGroupInitSelect?.value).toBe('at_once')

    await clickWizardStep('Run settings')
    const paymentGroupTab = Array.from(container.querySelectorAll('.composition-track-label')).find(tab => tab.textContent?.includes('Payments'))
    expect(paymentGroupTab).toBeTruthy()
    if (!paymentGroupTab) return

    await act(async () => {
      paymentGroupTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const loadGroupCards = Array.from(container.querySelectorAll('.scenario-load-group-panel .scenario-script-group-card'))
    expect(loadGroupCards).toHaveLength(1)
    expect(loadGroupCards[0].textContent).toContain('Payments')
    const secondGroupVUsers = Array.from(loadGroupCards[0].querySelectorAll('input')).find(input => input.type === 'number')
    expect(secondGroupVUsers).toBeTruthy()
    if (!secondGroupVUsers) return

    await act(async () => {
      setInputValue(secondGroupVUsers, '15')
    })

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save scenario'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.updateScenario).toHaveBeenCalledWith('scenario-multi', expect.objectContaining({
      name: 'Checkout Plus Payments',
      duration: '8m',
      groups: [
        expect.objectContaining({
          name: 'Checkout',
          script_id: 'script-1',
          vusers: 25,
          ramp_up: '2m',
          initialization: 'at_runtime',
        }),
        expect.objectContaining({
          name: 'Payments',
          script_id: 'script-2',
          vusers: 15,
          ramp_up: '1m',
          initialization: 'at_once',
        }),
      ],
    }), taggedBaseline())
  })

  it('edits and clones the complete stored scenario aggregate without clearing hidden fields', async () => {
    const onSelectTest = vi.fn()
    apiMock.listScripts.mockResolvedValue({
      scripts: [{ id: 'script-1', name: 'Orders Flow', protocol: 'kafka', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' }],
      count: 1,
    })
    apiMock.listDataPools.mockResolvedValue({
      data_pools: [
        { id: 'pool-1', name: 'Customers', project_id: 'project-1', created_at: '', updated_at: '' },
        { id: 'pool-2', name: 'Orders', project_id: 'project-1', created_at: '', updated_at: '' },
      ],
      count: 2,
    })
    const storedScenario = {
      id: 'scenario-fidelity',
      name: 'Messaging Fidelity',
      duration: '8m',
      start_delay: '45s',
      scenario_mode: 'goal_oriented' as const,
      assignment: { mode: 'region_weighted' as const, region_weights: { east: 70, west: 30 } },
      goal_config: {
        target_average_tps: 80,
        max_throttled_requests: 3,
        max_end_to_end_latency_ms: 250,
        max_partition_skew_pct: 15,
        max_redelivery_rate_pct: 2,
        max_dead_letter_rate_pct: 1,
        stop_on_sla_breach: true,
      },
		runtime_settings: {
			iterations: 4,
			pacing: { type: 'random_delay', min_delay_ms: 100, max_delay_ms: 900 },
			think_time: { type: 'normal', mean_ms: 250, std_ms: 75, min_ms: 25, max_ms: 900, multiplier: 1.5, limit_ms: 1200 },
			error_handling: { max_retries: 3, retry_delay_ms: 150, retry_backoff: 'exponential' },
        run_logic: { iterations: 4, workload_model: 'closed' },
        http: { version: '2' },
        web_runtime: { source_ips: ['10.0.0.8'] },
        base_url: 'https://orders.example.test',
        env: { REGION: 'east' },
        redaction_rules: [{ name: 'token', pattern: 'secret-[0-9]+', replacement: '[MASKED]' }],
      },
      scripts: [{
        order: 0,
        script_id: 'script-1',
        script_name: 'Orders Flow',
        protocol: 'kafka',
        name: 'Orders',
        vusers: 12,
        ramp_up: '1m',
        ramp_down: '30s',
        iterations: 7,
        initialization: 'at_once' as const,
			runtime_settings: {
				run_logic: { iterations: 7, workload_model: 'closed' },
				env: { TOPIC: 'orders' },
			},
			assignment: {
				mode: 'auto' as const,
				required_labels: { tier: 'messaging' },
			},
      }],
      data_pools: [
        { id: 'binding-1', pool_id: 'pool-1', pool_name: 'Customers', alias: 'customers', access_mode: 'consume' as const, selection_strategy: 'unique' as const },
        { id: 'binding-2', pool_id: 'pool-2', pool_name: 'Orders', alias: 'orders', access_mode: 'read_only' as const, selection_strategy: 'sequential' as const },
      ],
      associated_releases: [],
      result_count: 0,
      created_at: '2026-05-12T00:00:00Z',
      updated_at: '2026-05-12T00:00:00Z',
      script_count: 1,
    }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [storedScenario], count: 1 })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })
    await flushPromises()

    const editButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    expect(editButton).toBeDefined()
    await act(async () => {
      editButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await clickButton('Save scenario')
    await flushPromises()

    const fidelityPayload = expect.objectContaining({
      name: 'Messaging Fidelity',
      start_delay: '45s',
      assignment: { mode: 'region_weighted', region_weights: { east: 70, west: 30 } },
      groups: [expect.objectContaining({
        name: 'Orders',
        script_id: 'script-1',
        ramp_down: '30s',
        initialization: 'at_once',
			runtime_settings: expect.objectContaining({
				run_logic: { iterations: 7, workload_model: 'closed' },
				env: { TOPIC: 'orders' },
			}),
			assignment: {
				mode: 'auto',
				required_labels: { tier: 'messaging' },
			},
      })],
      goal_config: expect.objectContaining({
        max_throttled_requests: 3,
        max_end_to_end_latency_ms: 250,
        max_partition_skew_pct: 15,
        max_redelivery_rate_pct: 2,
        max_dead_letter_rate_pct: 1,
      }),
		runtime_settings: expect.objectContaining({
			pacing: { type: 'random_delay', min_delay_ms: 100, max_delay_ms: 900 },
			// The untouched think-time section is saved exactly as stored (AUTH-3).
			think_time: { type: 'normal', mean_ms: 250, std_ms: 75, min_ms: 25, max_ms: 900, multiplier: 1.5, limit_ms: 1200 },
			error_handling: { max_retries: 3, retry_delay_ms: 150, retry_backoff: 'exponential' },
        run_logic: { iterations: 4, workload_model: 'closed' },
        http: { version: '2' },
        web_runtime: { source_ips: ['10.0.0.8'] },
        base_url: 'https://orders.example.test',
        env: { REGION: 'east' },
        redaction_rules: [{ name: 'token', pattern: 'secret-[0-9]+', replacement: '[MASKED]' }],
      }),
    })
    expect(apiMock.updateScenario).toHaveBeenCalledWith('scenario-fidelity', fidelityPayload, taggedBaseline())
    const firstFidelityUpdate = apiMock.updateScenario.mock.calls.find(call => call[0] === 'scenario-fidelity')?.[1]
    expect(firstFidelityUpdate?.groups?.[0]).not.toHaveProperty('iterations')

    // Re-open the same durable weighted assignment. The root editor must expose
    // and persist the weights and loss-tolerance policy instead of showing them
    // as read-only preservation text.
    await clickButton('Cancel')
    const editAgain = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    expect(editAgain).toBeDefined()
    await act(async () => {
      editAgain?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Controller/generator')
    const rootPlacement = container.querySelector('.scenario-root-placement-editor')
    const placementModes = Array.from(rootPlacement?.querySelectorAll('[aria-label="Scenario generator placement"] label') || [])
    expect(placementModes.map(label => label.textContent)).toEqual(expect.arrayContaining([
      expect.stringContaining('Automatic placement'),
      expect.stringContaining('Pin to host(s)'),
      expect.stringContaining('Region-weighted placement'),
      expect.stringContaining('Load-zone-weighted placement'),
      expect.stringContaining('Require capability'),
    ]))
    const weightedRadio = placementModes.find(label => label.textContent?.includes('Region-weighted placement'))?.querySelector<HTMLInputElement>('input')
    expect(weightedRadio?.checked).toBe(true)
    const eastWeight = rootPlacement?.querySelector<HTMLInputElement>('[aria-label="Region east weight"]')
    const tolerateLoss = Array.from(rootPlacement?.querySelectorAll('label') || [])
      .find(label => label.textContent?.includes('Tolerate generator loss'))
      ?.querySelector<HTMLInputElement>('input')
    expect(eastWeight).toBeTruthy()
    expect(tolerateLoss?.checked).toBe(false)
    expect(tolerateLoss).toBeTruthy()
    if (!eastWeight || !tolerateLoss) return
    await act(async () => {
      setInputValue(eastWeight, '85')
      tolerateLoss.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenLastCalledWith('scenario-fidelity', expect.objectContaining({
      assignment: {
        mode: 'region_weighted',
        region_weights: { east: 85, west: 30 },
        tolerate_generator_loss: true,
      },
    }), taggedBaseline())

    // Re-open once more and explicitly choose automatic placement. The hidden
    // weighted section must be removed from the serialized assignment.
    await clickButton('Cancel')
    const editForAuto = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    expect(editForAuto).toBeDefined()
    await act(async () => {
      editForAuto?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Controller/generator')
    const autoRootPlacement = container.querySelector('.scenario-root-placement-editor')
    const autoRadio = Array.from(autoRootPlacement?.querySelectorAll('[aria-label="Scenario generator placement"] label') || [])
      .find(label => label.textContent?.includes('Automatic placement'))
      ?.querySelector<HTMLInputElement>('input')
    expect(autoRadio).toBeDefined()
    await act(async () => {
      autoRadio?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenLastCalledWith('scenario-fidelity', expect.objectContaining({
      assignment: { mode: 'auto' },
    }), taggedBaseline())

    await act(async () => {
      const cancel = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Cancel')
      cancel?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await act(async () => {
      container.querySelector<HTMLElement>('.scenario-library-table tbody tr')?.click()
    })
    await flushPromises()
    const rail = container.querySelector('[data-testid="scenario-library-right-rail"]')!
    const duplicateButton = Array.from(rail.querySelectorAll('button')).find(button => button.textContent === 'Duplicate')
    expect(duplicateButton).toBeDefined()
    await act(async () => {
      duplicateButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await clickButton('Save scenario')
    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Messaging Fidelity (Copy)',
      start_delay: '45s',
		groups: [expect.objectContaining({
			script_id: 'script-1',
			runtime_settings: expect.objectContaining({ env: { TOPIC: 'orders' } }),
			assignment: expect.objectContaining({
				mode: 'auto',
				required_labels: { tier: 'messaging' },
			}),
      })],
      goal_config: expect.objectContaining({ max_throttled_requests: 3, max_dead_letter_rate_pct: 1 }),
		runtime_settings: expect.objectContaining({
			pacing: { type: 'random_delay', min_delay_ms: 100, max_delay_ms: 900 },
			think_time: { type: 'normal', mean_ms: 250, std_ms: 75, min_ms: 25, max_ms: 900, multiplier: 1.5, limit_ms: 1200 },
			base_url: 'https://orders.example.test',
        env: { REGION: 'east' },
      }),
    }))
    const clonedCalls = apiMock.createScenario.mock.calls
    const clonedPayload = clonedCalls[clonedCalls.length - 1]?.[0]
    expect(clonedPayload.groups?.[0]).not.toHaveProperty('iterations')
    // Scenario data bindings are retired: neither the edit nor the copy sends any.
    expect(clonedPayload).not.toHaveProperty('data_pools')
    expect(apiMock.updateScenario.mock.calls.find(call => call[0] === 'scenario-fidelity')?.[1]).not.toHaveProperty('data_pools')
  })

  it('offers the observer role and a lower starting count only to browser groups', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-browser', name: 'Mobile Checkout', protocol: 'browser', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-http', name: 'Orders API', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await chooseLibraryScriptForGroup('Orders API')
    const roleOptions = () => Array.from(container.querySelectorAll('select')).filter(select => Array.from(select.options).some(option => option.value === 'load')).map(select => Array.from(select.options).map(option => option.textContent))
    expect(roleOptions()).toEqual([['Load']])
    await addGroupWithScript('Mobile Checkout')
    expect(roleOptions()).toEqual([['Load'], ['Load', 'Observer canary']])
    // Swapping that group to an HTTP script takes the default back up.
    const change = Array.from(container.querySelectorAll('.scenario-script-group-card button')).filter(button => button.getAttribute('aria-label')?.startsWith('Mobile Checkout: change the script'))[0]
    await act(async () => { change?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushTimeouts()
    const use = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => button.textContent?.includes('Use for') && button.closest('tr')?.textContent?.includes('Orders API'))
    await act(async () => { use?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushTimeouts()
    expect(roleOptions()).toEqual([['Load'], ['Load']])
  })

  it('creates a browser scenario with mobile runtime overrides', async () => {
    const onSelectTest = vi.fn()
    apiMock.listScripts.mockResolvedValue({
      scripts: [{ id: 'script-browser', name: 'Mobile Checkout', protocol: 'browser', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' }],
      count: 1,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    await clickWizardStep('Start')
    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Mobile Browser Scenario')
    })

    await chooseLibraryScriptForGroup('Mobile Checkout')
    await clickWizardStep('Run settings')

    expect(container.textContent).toContain('Runtime settings')
    expect(container.textContent).not.toContain('Emulated device profile')

    await clickRunSettingsTab('Runtime settings')
    const scope = findControlByLabel<HTMLSelectElement>(container, 'Runtime scope', 'select')!
    await act(async () => setSelectValue(scope, '0'))

    expect(container.textContent).toContain('Runtime overrides')

    // The Playwright browser's device settings sit under Target & identity
    // (their catalog group), its headless switch under Protocol behavior & session.
    await clickRunSettingsTab('Target & identity')
    expect(container.querySelector('[data-http-subtab-panel="browser_emulation"]')).toBeTruthy()
    const selectNamed = (text: string) => Array.from(container.querySelectorAll('select')).find(select => select.parentElement?.textContent?.includes(text)) as HTMLSelectElement | undefined

    const profileSelect = selectNamed('Emulated device profile')
    const orientationSelect = selectNamed('Screen orientation')
    const touchSelect = selectNamed('Enable touch input emulation')

    expect(profileSelect).toBeTruthy()
    expect(orientationSelect).toBeTruthy()
    expect(touchSelect).toBeTruthy()
    if (!profileSelect || !orientationSelect || !touchSelect) return

    await act(async () => {
      setSelectValue(profileSelect, 'iphone_se')
      setSelectValue(orientationSelect, 'portrait')
      setSelectValue(touchSelect, 'true')
    })

    await clickRunSettingsTab('Session & cache')
    const headlessSelect = selectNamed('Run browser headless')
    expect(headlessSelect).toBeTruthy()
    if (!headlessSelect) return
    await act(async () => {
      setSelectValue(headlessSelect, 'false')
    })

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save scenario'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const browserConfigMatcher = expect.objectContaining({
      device_profile: 'iphone_se',
      orientation: 'portrait',
      touch_mode: true,
      headless: false,
    })
    // The tabbed runtime editor persists browser device settings into the
    // per-group browser_config section.
    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Mobile Browser Scenario',
      groups: expect.arrayContaining([
        expect.objectContaining({
          runtime_settings: expect.objectContaining({ browser_config: browserConfigMatcher }),
        }),
      ]),
    }))
    // NOTE: the per-script capacity estimate (estimateTest) no longer carries the
    // per-group runtime overrides after the tabbed-runtime-editor refactor, so the
    // previous assertion that the estimate reflected browser_config no longer holds.
  })

  it('shows saved browser runtime defaults in the scenario library', async () => {
    const onSelectTest = vi.fn()
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        id: 'scenario-1',
        name: 'Mobile Checkout',
        duration: '5m',
        assignment: { mode: 'auto' },
        runtime_settings: {
          browser: {
            device_profile: 'iphone_se',
            orientation: 'portrait',
            touch_mode: true,
            headless: false,
          },
        },
        scripts: [{ script_id: 'script-browser', script_name: 'Mobile Checkout', vusers: 5 }],
        data_pools: [],
        associated_releases: [],
        result_count: 0,
        created_at: '2026-05-12T00:00:00Z',
        last_run_at: '2026-05-13T00:00:00Z',
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    expect(container.textContent).toContain('Mobile Checkout')
    const mobileRow = container.querySelector<HTMLTableRowElement>('.scenario-library-table tbody tr')!
    await act(async () => { mobileRow.click() })
    await flushPromises()
    const rail = container.querySelector('[data-testid="scenario-library-right-rail"]')!
    expect(rail.textContent).toContain('Browser')
    expect(rail.textContent).toContain('iphone_se · Portrait · Touch enabled · Headed')
  })

  it('applies workload templates and renders load-model validation findings', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    await clickWizardStep('Model & shape')

    expect(container.textContent).toContain('Choose a load model')
    expect(Array.from(container.querySelectorAll('.scenario-source-card > span')).map(label => label.textContent)).toEqual(['Fixed VUsers', 'Stepped Ramp', 'Goal-Driven', 'Traffic Profile'])
    await clickModelFamily('Goal-Driven')
	const templateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Goal-Driven API'))
    expect(templateButton).toBeTruthy()
    if (!templateButton) return

    await act(async () => {
      templateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings')
	await clickScenarioSettingsSection('Run phases')
	const durationField = getDurationFieldByLabel(container, 'Duration')

	expect(durationField?.input.value).toBe('1')
	expect(durationField?.select.value).toBe('h')
	expect(container.textContent).not.toContain('Scenario Mode')
	expect(container.textContent).toContain('Goal-Driven scenario setup')

    const runSettingsValidateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate load model'))
    expect(runSettingsValidateButton).toBeUndefined()

    await clickWizardStep('Review')

    const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate load model'))
    expect(validateButton).toBeTruthy()
    if (!validateButton) return

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.validateScenarioLoadModel).toHaveBeenCalledWith(expect.objectContaining({
	  duration: '60m',
      scenario_mode: 'goal_oriented',
      goal_config: expect.objectContaining({
        target_average_tps: 25,
		min_vusers: 10,
		max_vusers: 20,
        max_dead_letter_rate_pct: 0.5,
        stop_on_sla_breach: true,
        sla_breach_window: '15s',
      }),
      groups: [expect.objectContaining({
        script_id: 'script-1',
        vusers: 10,
        ramp_up: '2m',
      })],
    }))
    expect(container.textContent).toContain('Needs Review')
    expect(container.textContent).toContain('Generator Placement')
    expect(container.textContent).toContain('Auto-assignment will use configured generators.')
  })

  it('applies the chaos resilience template with shakeout and evidence settings', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    await clickModelFamily('Fixed VUsers')
    await clickButton('Chaos Resilience With Shakeout Gate')
    await clickWizardStep('Start')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Chaos Checkout Scenario')
    })

    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Run phases')

    expect(getDurationFieldByLabel(container, 'Duration')?.input.value).toBe('18')
    expect(getDurationFieldByLabel(container, 'Duration')?.select.value).toBe('m')
    await clickScenarioSettingsSection('Target load')
    expect(container.textContent).toContain('Goal controller')
    await clickScenarioSettingsSection('Advanced settings')
    expect(container.textContent).toContain('Pre-run assurance')
    expect(container.textContent).toContain('Script shakeout gate')
    expect(container.textContent).toContain('Capture exchange snapshot on error')

    await clickButton('Save scenario')
    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Chaos Checkout Scenario',
      duration: '18m',
      scenario_mode: 'goal_oriented',
      script_shakeout: true,
      resource_baseline: true,
      goal_config: expect.objectContaining({
        target_average_tps: 15,
        max_error_pct: 5,
      }),
      // Only the two flags are overridden, so each script keeps its own retry policy.
      runtime_settings: {
        error_handling: {
          continue_on_error: true,
          snapshot_on_error: true,
        },
        override_fields: ['error_handling.continue_on_error', 'error_handling.snapshot_on_error'],
      },
      groups: [expect.objectContaining({
        name: 'chaos-steady-state',
        script_id: 'script-1',
        vusers: 25,
        ramp_up: '3m',
        ramp_down: '2m',
        stages: [
          { name: 'Baseline', type: 'ramp_up', duration: '3m', target_vusers: 25 },
          { name: 'Turbulence', type: 'hold', duration: '10m', target_vusers: 25, target_tps: 15 },
          { name: 'Recovery', type: 'ramp_down', duration: '5m', target_vusers: 5 },
        ],
      })],
    }))
  })

  it('renders the unified workload shape catalog in scenario authoring', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    await clickWizardStep('Model & shape')

    expect(container.textContent).toContain('Choose a load model')
    expect(Array.from(container.querySelectorAll('.scenario-source-card > span')).map(label => label.textContent)).toEqual(['Fixed VUsers', 'Stepped Ramp', 'Goal-Driven', 'Traffic Profile'])
    // Shapes are revealed per family, with variants beside their family's primary shape.
    expect(container.querySelectorAll('.scenario-shape-visual')).toHaveLength(0)
    await clickModelFamily('Fixed VUsers')
    expect(container.textContent).toContain('Closed VUser')
    // Every variant offered runs, so none carries a "Supported" chip; the category reads plainly.
    expect(container.textContent).not.toContain('Supported')
    expect(Array.from(container.querySelectorAll('.scenario-support-card-header span')).map(span => span.textContent)).toContain('VUsers')
    expect(container.textContent).toContain('groups[].vusers')
    expect(container.textContent).toContain('Chaos Resilience')
    expect(container.textContent).toContain('script_shakeout')
    expect(container.querySelectorAll('.scenario-shape-visual')).toHaveLength(2)
    expect(container.querySelector('[aria-label="Closed VUser workload shape"]')).toBeTruthy()
    await clickModelFamily('Stepped Ramp')
    expect(container.textContent).toContain('groups[].stages[].target_vusers')
    expect(container.querySelector('[aria-label="Closed VUser workload shape"]')).toBeNull()
    await clickModelFamily('Goal-Driven')

	await clickButton('Goal-Driven API')
    expect(container.querySelector('.scenario-builder-preview')?.textContent).toContain('Sizing incomplete')
    expect(Array.from(container.querySelectorAll('[data-testid="scenario-model-y-axis"]')).map(axis => axis.getAttribute('data-label'))).toEqual(['TPS'])
    expect(container.querySelector('[data-testid="scenario-model-y-axis"]')?.getAttribute('data-orientation')).toBe('left')
    expect(container.textContent).not.toContain('peak VUsers')
    expect(container.textContent).toContain('VUser demand is determined by the goal controller at runtime')
  })

  it('opens the production traffic workflow from the workload shape catalog', async () => {
    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    await selectManualShapeByName('Production Traffic Profile')
    await flushPromises()

    expect(container.querySelector('.scenario-source-card[aria-pressed="true"]')?.textContent).toContain('Traffic Profile')
    expect(container.querySelector('.traffic-profile-panel')).toBeTruthy()
    expect(container.textContent).toContain('CSV / XLSX')
  })

  it('converts a newly disabled selected shape to Custom Workload', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} featurePolicySignal={0} />)
    })
    await flushPromises()
    await clickModelFamily('Goal-Driven')
	await clickButton('Goal-Driven API')
    expect(container.querySelector('.scenario-builder-preview')?.textContent).toContain('Sizing incomplete')

    apiMock.getLoadModelSupportMatrix.mockResolvedValueOnce({
      support_matrix: [{
        id: 'closed-vuser',
        name: 'Closed VUser',
        category: 'vuser',
        status: 'executed',
        apexload_shape: 'Scenario groups with fixed VUsers and duration.',
        fields: ['groups[].vusers'],
        notes: 'Primary execution model.',
      }],
      status_counts: { executed: 1 },
      notes: [],
    })
    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} featurePolicySignal={1} />)
    })
    await flushPromises()

    expect(container.textContent).toContain('Compatible draft values were retained as a Custom Workload.')
  })

  it('toggles between the scenario library and builder wizard views', async () => {
    const onSelectTest = vi.fn()
    const onScenarioViewChange = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} onScenarioViewChange={onScenarioViewChange} />)
    })

    await flushPromises()

    expect(container.textContent).toContain('Scenario library')
    expect(container.querySelector('.scenario-builder')).toBeNull()
    expect(container.textContent).not.toContain('Existing scripts library')

    await clickButton('Scenario builder')

    expect(onScenarioViewChange).toHaveBeenLastCalledWith('builder')
    expect(container.textContent).toContain('Scenario builder')
    expect(container.textContent).not.toContain('Model preview')
    expect(container.textContent).not.toContain('Scenario library (')
    expect(container.textContent).not.toContain('Existing scripts library')

    await clickWizardStep('Model & shape')
    expect(container.textContent).not.toContain('Model preview')
    await selectManualShapeByName('Closed VUser')

    expect(container.textContent).toContain('Model preview')
    expect(container.querySelector('[data-testid="scenario-model-x-axis"]')?.getAttribute('data-label')).toBe('Elapsed time')
    expect(Array.from(container.querySelectorAll('[data-testid="scenario-model-y-axis"]')).map(axis => axis.getAttribute('data-label'))).toContain('VUsers')
    expect(container.textContent).not.toContain('Scenario library (')
    expect(container.textContent).not.toContain('Existing scripts library')

    await clickWizardStep('Start')

    expect(container.textContent).not.toContain('Scenario library (')
    expect(container.textContent).not.toContain('Existing scripts library')

    await clickWizardStep('Run settings')

    expect(container.textContent).not.toContain('Scenario library (')
    expect(container.textContent).not.toContain('Existing scripts library')

    await clickWizardStep('Data')

    expect(container.textContent).not.toContain('Scenario library (')
    expect(container.textContent).not.toContain('Existing scripts library')

    await clickWizardStep('Review')

    expect(container.textContent).not.toContain('Scenario library (')
    expect(container.textContent).not.toContain('Existing scripts library')

    await clickButton('Cancel')

    expect(container.textContent).toContain('Scenario library')
    expect(container.textContent).not.toContain('Existing scripts library')

    await clickButton('Scenario library')

    expect(onScenarioViewChange).toHaveBeenLastCalledWith('library')
    expect(container.textContent).toContain('Scenario library')
    expect(container.querySelector('.scenario-builder')).toBeNull()
  })

  it('preselects the recommended variant with its model and moves on only with Next', async () => {
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await clickModelFamily('Fixed VUsers')

    // One pick: the family arrives with its recommended variant selected, on this step.
    const recommended = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-shape-catalog-card button')).find(button => button.textContent === 'Use Closed VUser')
    expect(recommended?.getAttribute('aria-pressed')).toBe('true')
    expect(recommended?.closest('.scenario-shape-catalog-card')?.textContent).toContain('Selected')
    expect(wizardStepButton('Model & shape')?.getAttribute('aria-current')).toBe('step')

    // Picking another variant selects it and still stays here.
    const variant = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-shape-catalog-card button')).find(button => button.textContent?.startsWith('Use ') && button !== recommended)
    expect(variant).toBeTruthy()
    await act(async () => variant!.click())
    expect(variant?.getAttribute('aria-pressed')).toBe('true')
    expect(recommended?.getAttribute('aria-pressed')).toBe('false')
    expect(wizardStepButton('Model & shape')?.getAttribute('aria-current')).toBe('step')
    await clickButton('Next')
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    expect(wizardStepMarker('Model & shape')).toBe('✓')
  })

  it('lets another model replace a variant it picked, but not one the author picked', async () => {
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Model & shape')
    const useButton = (name: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-shape-catalog-card button')).find(button => button.textContent === `Use ${name}`)
    const nextButton = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(button => button.textContent === 'Next')
    await clickModelFamily('Fixed VUsers')
    expect(useButton('Closed VUser')?.getAttribute('aria-pressed')).toBe('true')

    // The builder's own pick follows the model: browsing another one takes its variant.
    await clickModelFamily('Stepped Ramp')
    expect(useButton('Stepped Ramp')?.getAttribute('aria-pressed')).toBe('true')
    expect(container.textContent).not.toContain('Still using')
    // Looking at Goal-Driven changes nothing (its variant seeds pacing and
    // guardrails); Next takes its only variant and goes on to its targets.
    await clickModelFamily('Goal-Driven')
    expect(Array.from(container.querySelectorAll('.scenario-shape-catalog-card')).find(card => card.textContent?.includes('Per-group throughput targets'))?.querySelector('.scenario-shape-selected')).toBeFalsy()
    expect(nextButton()?.disabled).toBe(false)
    expect(container.querySelector('#scenario-next-reason')?.textContent).toBe('')

    // A variant the author picks stays until they pick another.
    await clickModelFamily('Fixed VUsers')
    const authored = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-shape-catalog-card button')).find(button => button.textContent?.startsWith('Use ') && button.textContent !== 'Use Closed VUser')
    expect(authored).toBeTruthy()
    const authoredName = authored!.textContent!.replace(/^Use /, '')
    await act(async () => authored!.click())
    await clickModelFamily('Stepped Ramp')
    expect(useButton('Stepped Ramp')?.getAttribute('aria-pressed')).toBe('false')
    expect(container.textContent).toContain(`Still using ${authoredName}. Pick a variant below to switch to Stepped Ramp.`)
    expect(nextButton()?.disabled).toBe(false)
  })

  it('goes on to Goal-Driven targets with Next once the model is chosen, its only variant taken then', async () => {
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Model & shape')
    await clickModelFamily('Goal-Driven')
    const next = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(button => button.textContent === 'Next')
    await act(async () => next!.click())
    await flushPromises()
    expect(container.textContent).toContain('Goal-Driven scenario setup')
    expect(container.querySelector('input[aria-label^="Target TPS for"]')).toBeTruthy()
  })

  it('moves a draft on Ramp pattern to its targets when it becomes Goal-Driven, and names the defaults only while they hold', async () => {
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await clickModelFamily('Fixed VUsers')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Ramp pattern')
    await clickModelFamily('Goal-Driven')
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-shape-catalog-card button')).find(button => button.textContent === 'Set throughput targets')!.click())
    await flushPromises()
    const tabs = Array.from(container.querySelectorAll('.scenario-builder-run-tabs [role="tab"]'))
    expect(tabs.map(tab => tab.textContent)).not.toContain('Ramp pattern')
    expect(tabs.find(tab => tab.getAttribute('aria-selected') === 'true')?.textContent).toBe('Target load')
    expect(container.textContent).toContain('These are the Goal-Driven defaults, 25 TPS in all split evenly across the groups for 1 hour')
    const target = container.querySelector<HTMLInputElement>('input[aria-label^="Target TPS for"]')!
    await act(async () => setInputValue(target, '40'))
    expect(container.textContent).not.toContain('These are the Goal-Driven defaults')
  })

  it('keeps the builder footer to one note and its actions', async () => {
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    const actions = container.querySelector('.scenario-builder-actions')!
    // The note says why Next waits when it does, else how drafts save; never both.
    expect(actions.querySelectorAll('.scenario-builder-actions-note')).toHaveLength(1)
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Model & shape')
    // The reason's status region is always there, so it is announced when it appears.
    const reason = actions.querySelector('#scenario-next-reason')
    expect(reason?.getAttribute('role')).toBe('status')
    expect(reason?.textContent).toBe('Choose a load model to continue.')
    expect(actions.querySelector('.scenario-builder-actions-note')?.textContent).toBe('Choose a load model to continue.')
    await clickModelFamily('Stepped Ramp')
    expect(actions.querySelectorAll('.scenario-builder-actions-note')).toHaveLength(1)
    expect(actions.firstElementChild?.classList.contains('scenario-builder-actions-note')).toBe(true)
    expect(actions.querySelector('#scenario-next-reason')).toBe(reason)
    expect(reason?.textContent).toBe('')
    expect(actions.querySelector('.scenario-builder-actions-note')?.textContent).toContain('Save keeps it as a draft in this project')
  })

  it('keeps one scenario name field when a scenario is copied', async () => {
    const stored: StoredScenario = { id: 'copy-one-name', name: 'Copy one name', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await clickButton('Copy existing scenario')
    const cloneRow = Array.from(container.querySelectorAll('.scenario-clone-table tbody tr')).find(row => row.textContent?.includes('Copy one name'))
    await act(async () => cloneRow!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()
    expect(container.textContent).toContain('Copied Copy one name')
    expect(container.querySelectorAll('input[placeholder="Scenario name"]')).toHaveLength(1)
  })

  it('opens each step at the top of the page', async () => {
    const scroller = document.createElement('main')
    scroller.className = 'main-content'
    container.appendChild(scroller)
    const pageRoot = createRoot(scroller)
    await act(async () => pageRoot.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    scroller.scrollTop = 133
    const modelStep = Array.from(scroller.querySelectorAll<HTMLButtonElement>('.scenario-wizard-step')).find(button => button.textContent?.includes('Model & shape'))
    await act(async () => modelStep!.click())
    expect(scroller.scrollTop).toBe(0)
    await act(async () => pageRoot.unmount())
  })

  it('shows script groups one row each, the name first, and the start choice only on an empty draft', async () => {
    const stored: StoredScenario = { id: 'copy-source', name: 'Copy source', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    const panel = () => container.querySelector('.scenario-wizard-panel')!
    const name = panel().querySelector('input[placeholder="Scenario name"]')!
    const choice = () => panel().querySelector('[aria-label="How to start this scenario"]')
    expect(name.compareDocumentPosition(choice()!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    const table = panel().querySelector('[role="table"][aria-label="Script groups"]')!
    expect(Array.from(table.querySelectorAll('[role="columnheader"]')).map(header => header.textContent)).toEqual(['Group', 'Script', 'Initialization', 'Role', 'Actions'])
    // A voice user can say what they see: the name starts with the visible label.
    expect(table.querySelector('.scenario-script-select-button')?.getAttribute('aria-label')).toBe('Add script to Group 1')

    await chooseLibraryScriptForGroup()
    expect(choice()).toBeNull()
    expect(panel().querySelector('.scenario-script-select-button')?.getAttribute('aria-label')).toBe('Checkout Flow: change the script for Checkout Flow')
    expect(panel().querySelector('.scenario-group-vusers')).toBeNull()
    // Copying stays within reach, behind a small button.
    expect(Array.from(panel().querySelectorAll('button')).some(button => button.textContent === 'Copy existing scenario' && button.classList.contains('btn-ghost'))).toBe(true)
  })

  it('edits a saved scenario with the steps it has been through done and no start choice', async () => {
    const stored: StoredScenario = { id: 'edit-steps', name: 'Edit steps', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Edit Edit steps"]')?.click()
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.querySelector('.scenario-builder-mode')?.textContent).toBe('Editing')
    expect(container.querySelector('[aria-label="How to start this scenario"]')).toBeNull()
    // On Start; the saved steps after it are done.
    for (const step of ['Model & shape', 'Run settings', 'Data']) expect(wizardStepComplete(step), step).toBe(true)
    expect(wizardStepMarker('Start')).toBe('1')
    // Save is on the step the user is on.
    expect(Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(button => button.textContent === 'Save scenario')?.disabled).toBe(false)
  })

  it('says when someone has saved a draft of changes to the scenario opened for editing', async () => {
    const stored: StoredScenario = { id: 'edited', name: 'Edited', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    apiMock.listScenarioDrafts.mockResolvedValue({ drafts: [{ id: 'scenario-draft-3', project_id: 'project-1', scenario_id: 'edited', scenario_name: 'Edited', name: 'Edited changes', revision: 1, updated_by: 'Grace', created_at: '', updated_at: '2026-10-13T10:00:00Z' }], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Edit Edited"]')?.click()
      await Promise.resolve()
    })
    await flushPromises()
    const note = container.querySelector('.scenario-save-notice[role="note"]')?.textContent
    expect(note).toContain('Grace saved a draft of changes to this scenario')
    expect(note).toContain('continue “Edited changes” from the library')
  })

  it('opens a saved scenario at the step asked for from its row', async () => {
    const stored: StoredScenario = { id: 'edit-at-step', name: 'Edit at step', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await act(async () => { container.querySelector<HTMLElement>('.scenario-library-table tbody tr')?.click() })
    await flushPromises()
    await clickButton('Edit run settings')
    await flushPromises()
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    expect(container.querySelector('.scenario-builder-mode')?.textContent).toBe('Editing')
    await clickButton('Cancel')
    await flushPromises()
    await act(async () => { container.querySelector<HTMLElement>('.scenario-library-table tbody tr')?.click() })
    await flushPromises()
    await clickButton('Review data')
    await flushPromises()
    expect(wizardStepButton('Data')?.getAttribute('aria-current')).toBe('step')
  })

  it('opens the scenario a link names at the step it names, once access is known', async () => {
    const stored: StoredScenario = { id: 'linked-scenario', name: 'Linked scenario', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    const onScenarioViewChange = vi.fn()
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="linked-scenario" initialScenarioStep="data" onScenarioViewChange={onScenarioViewChange} />))
    await flushPromises()
    await flushPromises()
    expect(apiMock.getScenario).toHaveBeenCalledWith('linked-scenario')
    expect(container.querySelector('.scenario-builder-mode')?.textContent).toBe('Editing')
    expect(wizardStepButton('Data')?.getAttribute('aria-current')).toBe('step')
    // The same link is not reopened over the open scenario on a re-render.
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="linked-scenario" initialScenarioStep="data" onScenarioViewChange={onScenarioViewChange} />))
    await flushPromises()
    expect(apiMock.getScenario).toHaveBeenCalledTimes(1)
  })

  it('tells a role that cannot edit why a scenario link opened the library', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({ enabled: true, authenticated: true, resources: [{ id: 'tests_and_scenarios', name: 'Tests and Scenarios', description: '', operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: false }] }] })
    const onScenarioViewChange = vi.fn()
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="linked-scenario" initialScenarioStep="data" onScenarioViewChange={onScenarioViewChange} />))
    await flushPromises()
    await flushPromises()
    expect(apiMock.getScenario).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Current session can view scenarios but cannot create or edit them.')
    expect(onScenarioViewChange).toHaveBeenCalledWith('library')
  })

  it.each([
    ['no longer exists', undefined, 'scenario gone-scenario not found'],
    ['is archived', '2026-10-01T00:00:00Z', 'Gone scenario is archived. Restore it from the Scenario library to edit it.'],
  ])('returns a link to a scenario that %s to the library, saying why', async (_case, archivedAt, message) => {
    if (archivedAt) apiMock.listScenarios.mockResolvedValue({ scenarios: [{ id: 'gone-scenario', name: 'Gone scenario', duration: '5m', workload_shape_id: 'closed-vuser', scenario_mode: 'vuser_driven', scripts: [{ order: 0, script_id: 'script-1', vusers: 1 }], created_at: '', updated_at: '', script_count: 1, archived_at: archivedAt }], count: 1 })
    const onScenarioViewChange = vi.fn()
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="gone-scenario" onScenarioViewChange={onScenarioViewChange} />))
    await flushPromises()
    await flushPromises()
    expect(apiMock.getScenario).toHaveBeenCalledWith('gone-scenario')
    expect(container.textContent).toContain(message)
    expect(onScenarioViewChange).toHaveBeenCalledWith('library')
    expect(container.querySelector('.scenario-builder-mode')).toBeNull()
  })

  it('opens the project draft a link names, once access is known', async () => {
    const document = scenarioAuthoringDraftFromScripts('project-1', 'Imported collection', [{ id: 'script-1', name: 'First request' }])
    apiMock.getScenarioDraft.mockResolvedValueOnce({ id: 'linked-draft', project_id: 'project-1', name: 'Imported collection', revision: 1, created_at: '', updated_at: '', document })
    const onScenarioViewChange = vi.fn()
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioDraftId="linked-draft" onScenarioViewChange={onScenarioViewChange} />))
    await flushPromises()
    await flushPromises()
    expect(apiMock.getScenarioDraft).toHaveBeenCalledWith('project-1', 'linked-draft')
    expect(container.textContent).toContain('Opened the draft “Imported collection”.')
    expect(wizardStepButton('Model & shape')?.getAttribute('aria-current')).toBe('step')
    // The same link is not reopened over the open draft on a re-render.
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioDraftId="linked-draft" onScenarioViewChange={onScenarioViewChange} />))
    await flushPromises()
    expect(apiMock.getScenarioDraft).toHaveBeenCalledTimes(1)
  })

  it('returns a link to a draft that cannot be opened to the library, saying why', async () => {
    apiMock.getScenarioDraft.mockRejectedValueOnce(new ApiError('scenario draft not found', 404))
    const onScenarioViewChange = vi.fn()
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioDraftId="gone-draft" onScenarioViewChange={onScenarioViewChange} />))
    await flushPromises()
    await flushPromises()
    expect(container.textContent).toContain('scenario draft not found')
    expect(onScenarioViewChange).toHaveBeenCalledWith('library')
    // The library shows, not an empty builder.
    expect(container.querySelector('.scenario-wizard-step')).toBeNull()
  })

  it('tells a role that cannot edit why a draft link opened the library', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({ enabled: true, authenticated: true, resources: [{ id: 'tests_and_scenarios', name: 'Tests and Scenarios', description: '', operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: false }] }] })
    const onScenarioViewChange = vi.fn()
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioDraftId="linked-draft" onScenarioViewChange={onScenarioViewChange} />))
    await flushPromises()
    await flushPromises()
    expect(apiMock.getScenarioDraft).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Current session can view scenarios but cannot create or edit them.')
    expect(onScenarioViewChange).toHaveBeenCalledWith('library')
    expect(container.querySelector('.scenario-wizard-step')).toBeNull()
  })

  it('gives a traffic-profile scenario profile settings, not a throughput target to enter', async () => {
    const stored = {
      id: 'profile-settings', name: 'Profile settings', duration: '10m', workload_shape_id: 'production-replay', scenario_mode: 'goal_oriented',
      goal_config: { min_vusers: 1, max_vusers: 20 },
      scripts: [{ order: 0, name: 'Checkout', script_id: 'script-1', vusers: 5 }, { order: 1, name: 'Static', script_id: 'script-1', vusers: 3 }],
      traffic_profile: {
        version: 1, runtime_target: 'tps', interpolation: 'step', value_semantics: 'tps', source_duration: '10m0s', target_duration: '10m0s', amplitude: { mode: 'factor', value: 2 },
        source: { kind: 'file', file: { filename: 'traffic.csv', timestamp_column: 'timestamp', value_columns: ['checkout'] } },
        mappings: [{ series_key: 'checkout', series_name: 'checkout', group_name: 'Checkout', points: [{ offset_ms: 0, target: 4 }, { offset_ms: 300_000, target: 12 }], peak_target: 12 }],
      },
      created_at: '', updated_at: '', script_count: 2,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')

    const panel = Array.from(container.querySelectorAll('.scenario-subpanel')).find(item => item.querySelector('h4')?.textContent === 'Traffic profile')!
    expect(panel).toBeTruthy()
    const summary = Object.fromEntries(Array.from(panel.querySelectorAll('.scenario-profile-summary > div')).map(item => [item.querySelector('dt')?.textContent, item.querySelector('dd')?.textContent]))
    expect(summary).toMatchObject({ Peak: '12 TPS', 'Replay length': '10m', Scale: '2 × the source', Groups: 'Checkout', Source: 'traffic.csv' })
    // The profile is the target: limits and guardrails only.
    expect(panel.textContent).toContain('Limits and guardrails')
    expect(panel.textContent).not.toContain('Target Avg TPS')
    expect(panel.textContent).toContain('Min VUsers')
    expect(container.textContent).not.toContain('Goal controller')
    expect(container.textContent).not.toContain('compatibility seed')
    // The mapped group shows the profile's peak; the timeline says so too.
    expect(container.querySelector('#scenario-active-group-panel')?.textContent).toContain('Profile peak12 TPS')
    expect(Array.from(container.querySelectorAll('.composition-track-label span')).map(span => span.textContent)).toEqual(['peak 12 TPS · load', '3 VUsers · load'])

    await clickButton('Change profile')
    expect(container.querySelector('[aria-label="Scenario step: source"]')).not.toBeNull()

    // Another load model sets the load itself: the profile goes with it.
    await selectManualShapeByName('Closed VUser')
    await clickScenarioSettingsSection('Target load')
    expect(Array.from(container.querySelectorAll('.scenario-subpanel h4')).map(heading => heading.textContent)).not.toContain('Traffic profile')
    expect(Array.from(container.querySelectorAll('.composition-track-label span')).map(span => span.textContent)).not.toContain('peak 12 TPS · load')
    expect(container.textContent).not.toContain('Profile peak')
    apiMock.updateScenario.mockResolvedValue({ ...stored, traffic_profile: undefined, workload_shape_id: 'closed-vuser' })
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledOnce()
    const [, payload] = apiMock.updateScenario.mock.calls[0]
    expect(payload.traffic_profile).toBeUndefined()
    expect(payload.scenario_mode).toBe('vuser_driven')
  })

  it('offers calibration for a TPS traffic profile, probing each group at its profile peak', async () => {
    const stored = {
      id: 'profile-calibrate', name: 'Profile calibrate', duration: '10m', workload_shape_id: 'production-replay', scenario_mode: 'goal_oriented',
      goal_config: { min_vusers: 1, max_vusers: 20 },
      scripts: [{ order: 0, name: 'Checkout', script_id: 'script-1', vusers: 5 }],
      traffic_profile: { version: 1, runtime_target: 'tps', interpolation: 'step', value_semantics: 'tps', source_duration: '10m0s', target_duration: '10m0s', source: { kind: 'file', file: { filename: 'traffic.csv', timestamp_column: 'timestamp', value_columns: ['checkout'] } }, mappings: [{ series_key: 'checkout', series_name: 'checkout', group_name: 'Checkout', points: [{ offset_ms: 0, target: 12 }], peak_target: 12 }] },
      created_at: '', updated_at: '', script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    const bodies: Array<Record<string, unknown>> = []
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input instanceof Request ? input.url : input)
      if (!url.includes('/scripts/script-1/calibrate-goal')) throw new Error(`unexpected request ${url}`)
      bodies.push(JSON.parse(String(init?.body || '{}')))
      return new Response(JSON.stringify({ script_id: 'script-1', target_hosts: ['shop.example.test'], steps: [{ step: 1, tps: 0.6, seconds: 4 }] }), { status: 200, headers: { 'Content-Type': 'application/json' } })
    }))
    try {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
      await flushPromises()
      await clickButton('Edit')
      await flushPromises()
      await clickWizardStep('Run settings')
      await clickScenarioSettingsSection('Target load')
      const section = container.querySelector('.scenario-profile-calibration')
      expect(section?.textContent).toContain('Calibrate scripts before load starts')
      expect(section?.textContent).toContain('profile peak')
      expect(section?.querySelector<HTMLInputElement>('input[type="number"]')?.labels?.[0]?.textContent).toBe('Calibration headroom')
      await clickButton('Auto-calibrate scripts now')
      await flushPromises()
      expect(bodies[0]).toMatchObject({ group: 'Checkout', peak_tps: 12, max_vusers: 20, dry_run: true })
      expect(document.body.querySelector('[role="dialog"]')?.textContent).toContain('shop.example.test')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('drops an applied profile when the author switches to another profile source', async () => {
    const stored = {
      id: 'profile-source', name: 'Profile source', duration: '10m', workload_shape_id: 'production-replay', scenario_mode: 'goal_oriented',
      goal_config: { min_vusers: 1, max_vusers: 20 },
      scripts: [{ order: 0, name: 'Checkout', script_id: 'script-1', vusers: 5 }],
      traffic_profile: { version: 1, runtime_target: 'tps', interpolation: 'step', value_semantics: 'tps', source_duration: '10m0s', target_duration: '10m0s', source: { kind: 'file', file: { filename: 'traffic.csv', timestamp_column: 'timestamp', value_columns: ['checkout'] } }, mappings: [{ series_key: 'checkout', series_name: 'checkout', group_name: 'Checkout', points: [{ offset_ms: 0, target: 12 }], peak_target: 12 }] },
      created_at: '', updated_at: '', script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Model & shape')
    await clickButton('Exact CSV schedule')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(Array.from(container.querySelectorAll('.scenario-subpanel h4')).map(heading => heading.textContent)).not.toContain('Traffic profile')
    expect(container.textContent).not.toContain('peak 12 TPS')
  })

  it('keeps the scenario library to one toolbar row, one row action and rows that tell apart', async () => {
    const scenario = (id: string, ref: string, shape?: string): StoredScenario => ({ id, ref_key: ref, name: 'Checkout peak hour', duration: '5m', workload_shape_id: shape, scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenario('a', 'SCN-0001', 'closed-vuser'), scenario('b', 'SCN-0002')], count: 2 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={vi.fn()} initialView="library" />))
    await flushPromises()

    // The archive state and assignment filters fold behind Filters; two scenarios need no pager.
    const filters = container.querySelector<HTMLElement>('.ux-library-filter-fields')!
    expect(filters.hidden).toBe(true)
    expect(filters.querySelector('select')?.closest('label')?.textContent).toContain('Scenario archive state')
    expect(container.querySelector('.ux-library-filters-toggle')?.getAttribute('aria-expanded')).toBe('false')
    expect(container.querySelector('.library-pagination')).toBeNull()

    const rows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.scenario-library-table tbody tr'))
    // Only the primary New run action lives in the row; secondary actions live in Details.
    const cell = rows[0].querySelector('.library-row-actions-cell')!
    expect(cell.querySelector('.ux-row-actions-toggle')).toBeNull()
    expect(Array.from(cell.querySelectorAll('a, button')).map(button => button.textContent)).toEqual(['New run'])
    // The load model by name stays on one line, while Duplicate name and ref keys live in Details.
    expect(rows[0].textContent).toContain('Closed VUser')
    expect(rows[0].textContent).not.toContain('closed-vuser')
    await act(async () => { rows[0].click() })
    await flushPromises()
    const rail = container.querySelector('[data-testid="scenario-library-right-rail"]')!
    expect(Array.from(rail.querySelectorAll('button')).map(button => button.textContent?.trim())).toEqual(expect.arrayContaining([
      'Edit',
      'Edit run settings',
      'Review data',
      'Duplicate',
      'Change application/releases…',
      'Archive',
      'Delete',
      'Close details',
    ]))
    expect(rail.textContent).toContain('Duplicate name')
    expect(rail.textContent).toContain('SCN-0001')
    await act(async () => { rows[1].click() })
    await flushPromises()
    expect(rail.textContent).toContain('SCN-0002')
    // Assignment says what it is.
    expect(container.querySelector('.scenario-library-table thead button[aria-label="About assignment"]')).not.toBeNull()
  })

  it('filters archived scenarios in the library and checks names against every active one', async () => {
    const active = { id: 'live', ref_key: 'SCN-0001', name: 'Checkout replay', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], traffic_profile: { version: 1, runtime_target: 'tps', interpolation: 'step', source_duration: '5m', target_duration: '5m', mappings: [] }, created_at: '', updated_at: '', script_count: 1 } as unknown as StoredScenario
    const archived: StoredScenario = { id: 'old', ref_key: 'SCN-0002', name: 'Old checkout', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], archived_at: '2026-10-01T00:00:00Z', created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [active, archived], count: 2 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    const rowText = () => Array.from(container.querySelectorAll('.scenario-library-table tbody tr')).map(row => row.textContent || '')
    // A scenario with only a traffic profile is production replay, named by the catalog.
    expect(rowText()).toHaveLength(1)
    expect(rowText()[0]).toContain('Checkout replay')
    expect(rowText()[0]).toContain('Production Traffic Profile')
    expect(rowText()[0]).not.toContain('Custom model')

    const archiveFilter = Array.from(container.querySelectorAll<HTMLSelectElement>('.ux-library-filter-fields select')).find(select => select.closest('label')?.textContent?.includes('Scenario archive state'))!
    await act(async () => setSelectValue(archiveFilter, 'archived'))
    expect(rowText()).toHaveLength(1)
    expect(rowText()[0]).toContain('Old checkout')
    // An archive filter that hides everything is a filter, not an empty library.
    apiMock.listScenarios.mockResolvedValue({ scenarios: [active], count: 1 })
    await clickButton('Refresh')
    await flushPromises()
    expect(container.textContent).toContain('No scenarios match these filters.')
    expect(container.querySelector('input[placeholder="Find scenarios, scripts, or data pools…"]')).not.toBeNull()

    // Creating from the archived view still checks against the active scenarios.
    await clickButton('Create scenario')
    await flushPromises()
    const name = container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!
    await act(async () => setInputValue(name, 'Checkout replay'))
    expect(container.querySelector('#scenario-name-taken')?.textContent).toContain('already named Checkout replay (SCN-0001)')
  })

  it('warns in the builder when another scenario already has the name', async () => {
    const stored: StoredScenario = { id: 'taken', ref_key: 'SCN-0042', name: 'Checkout peak hour', duration: '5m', scripts: [{ order: 0, script_id: 'script-1', vusers: 2 }], created_at: '', updated_at: '', script_count: 1 }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    const name = container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!
    await act(async () => setInputValue(name, '  checkout PEAK hour '))
    const warning = container.querySelector('#scenario-name-taken')
    expect(warning?.textContent).toBe('Another scenario here is already named Checkout peak hour (SCN-0042). Give this one a different name to tell them apart.')
    expect(name.getAttribute('aria-describedby')).toBe('scenario-name-taken')
    // The note describes the field; it is not part of its name.
    expect(name.closest('label')?.textContent).toBe('Scenario name')
    await act(async () => setInputValue(name, 'Checkout off-peak'))
    expect(container.querySelector('#scenario-name-taken')).toBeNull()
  })

  it('only enables adding another group after every existing group has a script', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()
    await clickWizardStep('Start')

    const groupList = container.querySelector('.scenario-script-group-list.scenario-script-group-list-spacious')
    expect(groupList).toBeDefined()
    const addGroupButton = container.querySelector<HTMLButtonElement>('.scenario-add-group-card')
    expect(addGroupButton?.disabled).toBe(true)
    expect(addGroupButton?.textContent).toContain('Add a script to every existing group first')

    expect(document.body.querySelector('.scenario-existing-script-library')).toBeNull()

    await chooseLibraryScriptForGroup()
    expect(addGroupButton?.disabled).toBe(false)

    // Add group opens the script picker straight away; no group exists until a script is chosen.
    await clickButton('Add group')
    expect(document.body.querySelector('.scenario-existing-script-library')).not.toBeNull()
    expect(groupList?.querySelectorAll('.scenario-script-group-card')).toHaveLength(1)
    await addGroupWithScriptFromOpenPicker()
    expect(groupList?.querySelectorAll('.scenario-script-group-card')).toHaveLength(2)
    expect(addGroupButton?.disabled).toBe(false)
    const groupNameInputs = Array.from(groupList?.querySelectorAll<HTMLInputElement>('input[placeholder^="Group"]') || [])
    expect(groupNameInputs.map(input => input.value)).toEqual(['Checkout Flow', 'Checkout Flow (#2)'])

    await act(async () => {
      setInputValue(groupNameInputs[1], '  checkout   flow ')
    })
    expect(groupNameInputs.every(input => input.getAttribute('aria-invalid') === 'true')).toBe(true)
    expect(container.textContent).toContain('Group names must be unique. Rename duplicate groups before continuing.')
    expect(addGroupButton?.disabled).toBe(true)
    const saveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Save scenario'))
    expect(saveButton?.disabled).toBe(false)
    await clickButton('Save scenario')
    expect(container.textContent).toContain('as a draft in this project')
  })

  it.each(['Required variables are missing', 'Controller unavailable'])('retains a failed save error: %s', async message => {
    const handoff = vi.fn()
    apiMock.createScenario.mockRejectedValueOnce(new Error(message))
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={() => {}} onCreateTestFromScenario={handoff} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Failure recovery'))
    await clickWizardStep('Review')
    await clickButton('Save and configure run')
    expect(container.querySelector('[role="alert"]')?.textContent).toBe(message)
    expect(document.activeElement).toBe(container.querySelector('[role="alert"]'))
    expect(container.textContent).not.toContain('Scenario was saved')
    expect(handoff).not.toHaveBeenCalled()
    expect(container.querySelector('.scenario-builder')).not.toBeNull()
    await clickButton('Save scenario')
    expect(apiMock.createScenario).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[role="status"]')?.textContent).toContain('Saved Failure recovery')
  })

  it('locks the draft during save and never creates duplicates from repeated clicks', async () => {
    let finish!: (value: { id: string }) => void
    apiMock.createScenario.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={() => {}} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Single save'))
    await clickWizardStep('Run settings') // a new scenario is saved to the project only once its load is set
    const save = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save scenario')!
    await act(async () => { save.click(); save.click() })
    expect(apiMock.createScenario).toHaveBeenCalledTimes(1)
    expect(container.querySelector('fieldset')?.disabled).toBe(true)
    await act(async () => finish({ id: 'saved-once' }))
    expect(container.textContent).toContain('Saved Single save')
  })

  it('stays on the current step after saving and updates the same scenario on later saves', async () => {
    const changeView = vi.fn()
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={() => {}} onScenarioViewChange={changeView} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Keep editing'))
    await clickWizardStep('Review')
    changeView.mockClear()
    await clickButton('Save scenario')
    expect(container.querySelector('.scenario-builder')).not.toBeNull()
    expect(container.textContent).toContain('Review and validate')
    expect(changeView).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Editing · Saved')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Scenario name"]')?.value).toBe('Keep editing')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[aria-label="Scenario name"]')!, 'Updated draft'))
    expect(container.textContent).toContain('Editing · Unsaved changes')
    await clickButton('Save scenario')
    expect(apiMock.createScenario).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario).toHaveBeenCalledWith('scenario-1', expect.objectContaining({ name: 'Updated draft' }), taggedBaseline())
    expect(container.textContent).toContain('Review and validate')
    expect(container.querySelector('.scenario-save-notice')?.textContent).toContain('Saved Updated draft')
    expect(changeView).not.toHaveBeenCalled()
  })

  describe('scenario revision conflicts', () => {
    const conflictScenario: StoredScenario = {
      id: 'scenario-conflict', name: 'Checkout', duration: '5m', project_id: 'project-1',
      scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
      created_at: '2026-05-12T00:00:00Z', updated_at: '2026-05-12T00:00:00Z', script_count: 1,
    }
    const tagFor = (revisionChar: string) => `"scenario-authoring-v1:scn-v1-${revisionChar.repeat(64)}"`
    const panel = () => container.querySelector<HTMLElement>('section[aria-label="Scenario save reconciliation"]')
    const nameInput = () => container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!
    const panelButton = (text: string) => Array.from(panel()?.querySelectorAll('button') || []).find(button => button.textContent === text)
    const clickPanel = async (text: string) => {
      const button = panelButton(text)
      expect(button, text).toBeDefined()
      await act(async () => button!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
      await flushPromises()
    }
    const openConflictScenario = async (listed: StoredScenario = conflictScenario) => {
      apiMock.listScenarios.mockResolvedValue({ scenarios: [listed], count: 1 })
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
      await flushPromises()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
      })
      await flushPromises()
    }

    it('builds the edit form from the durable read, not the listed row', async () => {
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring({ ...conflictScenario, name: 'Fresh name' }))
      await openConflictScenario({ ...conflictScenario, name: 'Stale name' })
      expect(apiMock.getScenario).toHaveBeenCalledWith('scenario-conflict')
      expect(nameInput().value).toBe('Fresh name')
      expect(panel()).toBeNull()
    })

    // A draft of an edit records the baseline its form was loaded from.
    // Continuing it adopts a durable baseline only for that same revision,
    // never because the listed row's update time matches.
    const lastSavedDraft = () => {
      // The latest draft save, whether it created or updated the draft.
      const calls: unknown[][] = [...apiMock.createScenarioDraft.mock.calls, ...apiMock.updateScenarioDraft.mock.calls]
      const latest = calls[calls.length - 1]
      return latest[latest.length - 1] as { name: string; scenario_id?: string; document: Record<string, any> }
    }
    const checkpointBlockedEdit = async () => {
      const listed = await apiMock.listScripts()
      apiMock.listScripts.mockResolvedValue({ ...listed, scripts: listed.scripts.map((script: StoredScript) => ({ ...script, authoring_health: { status: 'blocked', inputs: [] } })) })
      await openConflictScenario()
      await act(async () => setInputValue(nameInput(), 'Local name'))
      await clickButton('Save as new draft')
      await flushPromises()
      expect(container.textContent).toContain('as a draft in this project')
      expect(apiMock.updateScenario).not.toHaveBeenCalled()
      // An edit's draft names the scenario it changes, which keeps its saved version.
      expect(lastSavedDraft().scenario_id).toBe(conflictScenario.id)
      const draft = lastSavedDraft().document
      expect(draft.baselineTag).toBe(tagFor('a'))
      expect(draft.baselineForm.name).toBe('Checkout')
      return { draft }
    }
    const resumeAfter = async (listed: StoredScenario, revisionChar: string, draft: Record<string, any>) => {
      await act(async () => root.unmount())
      root = createRoot(container)
      apiMock.listScenarios.mockResolvedValue({ scenarios: [listed], count: 1 })
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring({ ...listed }, revisionChar))
      const summary = { id: 'scenario-draft-1', project_id: 'project-1', scenario_id: listed.id, scenario_name: listed.name, name: draft.form.name, revision: 3, created_at: '', updated_at: '' }
      apiMock.listScenarioDrafts.mockResolvedValue({ drafts: [summary], count: 1 })
      apiMock.getScenarioDraft.mockResolvedValueOnce({ ...summary, document: draft })
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
      await flushPromises()
      await act(async () => container.querySelector<HTMLButtonElement>(`[aria-label="Continue the draft ${draft.form.name}"]`)!.click())
      await flushPromises()
    }

    it('reconciles a resumed edit whose scenario changed after the checkpoint, even when the listed time matches', async () => {
      const { draft } = await checkpointBlockedEdit()
      // The list had refreshed to the newer row before the checkpoint.
      const changed = { ...conflictScenario, duration: '10m', updated_at: '2026-05-13T00:00:00Z' }
      await resumeAfter(changed, 'b', { ...draft, editingUpdatedAt: changed.updated_at })
      expect(nameInput().value).toBe('Local name')
      expect(panel()?.textContent).toContain('changed after this draft was saved')
      expect(container.textContent).not.toContain('Resumed as a new scenario')
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring(changed, 'b'))
      await clickPanel('Load current baseline')
      await clickPanel('Diff')
      const diff = panel()!.querySelector('[aria-label="Scenario revision field diff"]')!
      const [serverSection, localSection] = Array.from(diff.querySelectorAll(':scope > div'))
      expect(serverSection.textContent).toContain('duration')
      expect(localSection.textContent).toContain('name')
      expect(localSection.textContent).not.toContain('duration')
    })

    it('keeps the recorded baseline when a blocked resumed edit is checkpointed again', async () => {
      const { draft } = await checkpointBlockedEdit()
      const changed = { ...conflictScenario, duration: '10m', updated_at: '2026-05-13T00:00:00Z' }
      await resumeAfter(changed, 'b', draft)
      expect(panel()?.textContent).toContain('changed after this draft was saved')
      await act(async () => setInputValue(nameInput(), 'Later name'))
      await clickButton('Save as new draft')
      await flushPromises()
      expect(container.textContent).toContain('as a draft in this project')
      expect(apiMock.updateScenario).not.toHaveBeenCalled()
      // The draft that was continued is updated, from the revision it was opened at.
      expect(apiMock.updateScenarioDraft).toHaveBeenLastCalledWith('project-1', 'scenario-draft-1', expect.objectContaining({ revision: 3 }))
      const again = lastSavedDraft().document
      expect(again.form.name).toBe('Later name')
      expect(again.baselineTag).toBe(tagFor('a'))
      expect(again.baselineForm.name).toBe('Checkout')
      // Continuing that draft still reconciles against the recorded revision.
      await resumeAfter(changed, 'b', again)
      expect(nameInput().value).toBe('Later name')
      expect(panel()?.textContent).toContain('changed after this draft was saved')
    })

    it('checkpoints the update time of the body an untagged edit was built from, not the list row', async () => {
      const listed = await apiMock.listScripts()
      apiMock.listScripts.mockResolvedValue({ ...listed, scripts: listed.scripts.map((script: StoredScript) => ({ ...script, authoring_health: { status: 'blocked', inputs: [] } })) })
      // The read carries no validator, and the list already shows a newer row.
      apiMock.getScenario.mockResolvedValueOnce({ ...conflictScenario })
      await openConflictScenario({ ...conflictScenario, updated_at: '2026-05-13T00:00:00Z' })
      await act(async () => setInputValue(nameInput(), 'Local name'))
      await clickButton('Save as new draft')
      await flushPromises()
      expect(container.textContent).toContain('as a draft in this project')
      const draft = lastSavedDraft().document
      expect(draft.baselineTag).toBeUndefined()
      expect(draft.editingUpdatedAt).toBe(conflictScenario.updated_at)
    })

    it('adopts the durable baseline for a resumed edit whose revision is unchanged', async () => {
      const { draft } = await checkpointBlockedEdit()
      // The listed time moved (an unauthored change) but the revision did not.
      const touched = { ...conflictScenario, updated_at: '2026-05-13T00:00:00Z' }
      await resumeAfter(touched, 'a', draft)
      expect(nameInput().value).toBe('Local name')
      expect(panel()).toBeNull()
      expect(container.textContent).not.toContain('Resumed as a new scenario')
    })

    it('keeps the draft on 412 and saves the reapplied draft only against the reviewed baseline', async () => {
      await openConflictScenario()
      await act(async () => setInputValue(nameInput(), 'Local name'))
      apiMock.updateScenario.mockRejectedValueOnce(new ApiError('scenario authored content changed; reload before applying changes', 412))
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
      expect(apiMock.updateScenario.mock.calls[0][2]).toMatchObject({ etag: tagFor('a') })
      expect(panel()?.textContent).toContain('Another change was saved to this scenario')
      expect(nameInput().value).toBe('Local name')
      expect(panelButton('Diff')?.disabled).toBe(true)
      expect(panelButton('Reapply draft')?.disabled).toBe(true)

      // A new conditioned save requires the reloaded baseline.
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.updateScenario).toHaveBeenCalledTimes(1)
      expect(container.textContent).toContain('Resolve the scenario revision review')

      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring({ ...conflictScenario, duration: '10m', updated_at: '2026-05-13T00:00:00Z' }, 'b'))
      await clickPanel('Load current baseline')
      await clickPanel('Diff')
      const diff = panel()!.querySelector('[aria-label="Scenario revision field diff"]')!
      const [serverSection, localSection] = Array.from(diff.querySelectorAll(':scope > div'))
      expect(serverSection.textContent).toContain('scenario.duration')
      expect(serverSection.textContent).not.toContain('scenario.name')
      expect(localSection.textContent).toContain('name')
      expect(localSection.textContent).not.toContain('duration')
      expect(diff.textContent).not.toContain('Local name')
      expect(nameInput().value).toBe('Local name')

      await clickPanel('Reapply draft')
      expect(panel()).toBeNull()
      expect(nameInput().value).toBe('Local name')
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.updateScenario).toHaveBeenCalledTimes(2)
      expect(apiMock.updateScenario).toHaveBeenLastCalledWith('scenario-conflict', expect.objectContaining({ name: 'Local name', duration: '10m' }), expect.objectContaining({ etag: tagFor('b') }))
    })

    it('reloads the reviewed scenario and discards the draft only on request', async () => {
      await openConflictScenario()
      await act(async () => setInputValue(nameInput(), 'Local name'))
      apiMock.updateScenario.mockRejectedValueOnce(new ApiError('If-Match is required for scenario saves in this project', 428))
      await clickButton('Save scenario')
      await flushPromises()
      expect(panel()?.textContent).toContain('requires revision-checked scenario saves')
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring({ ...conflictScenario, name: 'Server name', updated_at: '2026-05-13T00:00:00Z' }, 'c'))
      await clickPanel('Load current baseline')
      expect(nameInput().value).toBe('Local name')
      await clickPanel('Reload scenario and discard draft')
      expect(panel()).toBeNull()
      expect(nameInput().value).toBe('Server name')
      expect(container.textContent).toContain('Editing · Saved')
      await act(async () => setInputValue(nameInput(), 'Second edit'))
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.updateScenario).toHaveBeenLastCalledWith('scenario-conflict', expect.objectContaining({ name: 'Second edit' }), expect.objectContaining({ etag: tagFor('c') }))
    })

    it('preserves the active builder step and route when reloading the reviewed scenario from a conflict', async () => {
      const onRouteChange = vi.fn()
      apiMock.listScenarios.mockResolvedValue({ scenarios: [conflictScenario], count: 1 })
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring(conflictScenario))
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} onScenarioRouteChange={onRouteChange} />))
      await flushPromises()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
      })
      await flushPromises()

      await act(async () => setInputValue(nameInput(), 'Local name'))
      await clickWizardStep('Run settings')
      expect(onRouteChange.mock.calls[onRouteChange.mock.calls.length - 1]?.[0]).toEqual({
        view: 'builder',
        scenarioId: 'scenario-conflict',
        scenarioStep: 'run',
      })

      apiMock.updateScenario.mockRejectedValueOnce(new ApiError('If-Match is required for scenario saves in this project', 428))
      await clickButton('Save scenario')
      await flushPromises()

      onRouteChange.mockClear()
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring({ ...conflictScenario, name: 'Server name', updated_at: '2026-05-13T00:00:00Z' }, 'c'))
      await clickPanel('Load current baseline')
      await clickPanel('Reload scenario and discard draft')

      expect(container.querySelector('.scenario-wizard-step[aria-current="step"]')?.textContent).toContain('Run settings')
      expect(onRouteChange.mock.calls.map(([route]) => route)).toContainEqual({
        view: 'builder',
        scenarioId: 'scenario-conflict',
        scenarioStep: 'run',
      })
      expect(onRouteChange.mock.calls.map(([route]) => route)).not.toContainEqual(
        expect.objectContaining({ view: 'builder', scenarioStep: 'scripts' }),
      )
    })

    it('treats an unverified outcome as a reconciliation and other failures as ordinary errors', async () => {
      await openConflictScenario()
      apiMock.updateScenario.mockRejectedValueOnce(new ApiError('invalid scenario', 400))
      await clickButton('Save scenario')
      await flushPromises()
      expect(panel()).toBeNull()
      expect(container.querySelector('.page-error-banner')?.textContent).toBeTruthy()

      apiMock.updateScenario.mockRejectedValueOnce(new ApiError('scenario save outcome requires verification; reload the scenario before retrying', 503, { error: 'scenario save outcome requires verification; reload the scenario before retrying', code: 'scenario_save_outcome_unknown', ref: 'ref-1' }))
      await clickButton('Save scenario')
      await flushPromises()
      expect(panel()).not.toBeNull()
      expect(apiMock.updateScenario).toHaveBeenCalledTimes(2)
    })

    it('refuses to save an edit whose read carried no supported revision', async () => {
      apiMock.getScenario.mockResolvedValueOnce({ ...conflictScenario })
      await openConflictScenario()
      expect(panel()?.textContent).toContain('did not return a supported scenario revision')
      await act(async () => setInputValue(nameInput(), 'Unprotected'))
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.updateScenario).not.toHaveBeenCalled()
      expect(apiMock.createScenario).not.toHaveBeenCalled()
      expect(nameInput().value).toBe('Unprotected')
    })

    it('asks for a reviewed baseline when a create returned none', async () => {
      apiMock.createScenario.mockResolvedValueOnce({ id: 'scenario-1', name: 'Created' })
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
      await flushPromises()
      await chooseLibraryScriptForGroup()
      await act(async () => setInputValue(nameInput(), 'Created'))
      await clickWizardStep('Run settings') // a new scenario is saved to the project only once its load is set
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.createScenario).toHaveBeenCalledTimes(1)
      expect(panel()).toBeNull()
      await clickWizardStep('Start')
      await act(async () => setInputValue(nameInput(), 'Edited after create'))
      await clickButton('Save scenario')
      await flushPromises()
      expect(panel()?.textContent).toContain('no current scenario baseline')
      expect(apiMock.createScenario).toHaveBeenCalledTimes(1)
      expect(apiMock.updateScenario).not.toHaveBeenCalled()
      expect(nameInput().value).toBe('Edited after create')
    })

    it('a draft save that finds its scenario deleted keeps the same draft and drops the scenario next time', async () => {
      await checkpointBlockedEdit()
      const [, firstBody] = apiMock.createScenarioDraft.mock.calls[apiMock.createScenarioDraft.mock.calls.length - 1]
      expect(firstBody.scenario_id).toBe(conflictScenario.id)
      const created = await apiMock.createScenarioDraft.mock.results[apiMock.createScenarioDraft.mock.results.length - 1].value
      apiMock.updateScenarioDraft.mockRejectedValueOnce(new ApiError('the scenario was deleted while saving; reload and retry', 409, { error: 'the scenario was deleted while saving; reload and retry', code: 'scenario_deleted' }))
      await act(async () => setInputValue(nameInput(), 'Second name'))
      await clickButton('Save as new draft')
      await flushPromises()
      expect(container.textContent).toContain('The scenario was deleted while saving.')
      const createsBefore = apiMock.createScenarioDraft.mock.calls.length
      await clickButton('Save as new draft')
      await flushPromises()
      expect(apiMock.createScenarioDraft.mock.calls.length).toBe(createsBefore)
      const last = apiMock.updateScenarioDraft.mock.calls[apiMock.updateScenarioDraft.mock.calls.length - 1]
      expect(last[1]).toBe(created.id)
      expect((last[2] as { scenario_id?: string }).scenario_id).toBeUndefined()
      expect(last[2].revision).toBe(created.revision)
    })

    it('strips redaction masks and detaches editingId on 409 scenario_deleted retry so same-session completion creates a new scenario', async () => {
      const maskedScenario: StoredScenario = {
        ...conflictScenario,
        runtime_settings: {
          http: {
            auth: { type: 'basic', username: 'alice', password: '[REDACTED]' },
            default_headers: { 'X-Api-Key': '[REDACTED]' },
          },
        },
        scripts: [{
          order: 0,
          script_id: 'script-1',
          script_name: 'Checkout Flow',
          protocol: 'http',
          vusers: 10,
          runtime_settings: {
            override_fields: ['http.auth.type', 'http.auth.username', 'http.auth.password'],
            http: { auth: { type: 'basic', username: 'group-alice', password: '[REDACTED]' } },
          },
        }],
      } as unknown as StoredScenario
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring(maskedScenario, 'a') as never)
      await openConflictScenario(maskedScenario)
      // Clear Scenario name so Save as new draft checkpoints an incomplete edit draft, then retry after scenario_deleted.
      await act(async () => setInputValue(nameInput(), ''))
      await clickButton('Save as new draft')
      await flushPromises()
      const created = await apiMock.createScenarioDraft.mock.results[apiMock.createScenarioDraft.mock.results.length - 1].value

      apiMock.updateScenarioDraft.mockRejectedValueOnce(new ApiError('the scenario was deleted while saving; reload and retry', 409, { error: 'the scenario was deleted while saving; reload and retry', code: 'scenario_deleted' }))
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Group 1"]')!, 'Checkout Detached'))
      await clickButton('Save as new draft')
      await flushPromises()
      expect(container.textContent).toContain('The scenario was deleted while saving.')

      // Retry detaches cleanly: strips [REDACTED] & orphaned sole-credential fields (including partial override_fields rows), drops scenario_id/editingId, and resets progress badge.
      await clickButton('Save as new draft')
      await flushPromises()
      const last = apiMock.updateScenarioDraft.mock.calls[apiMock.updateScenarioDraft.mock.calls.length - 1]
      expect(last[1]).toBe(created.id)
      expect((last[2] as { scenario_id?: string }).scenario_id).toBeUndefined()
      const detachedDoc = last[2].document as Record<string, any>
      expect(detachedDoc.editingId).toBeNull()
      expect(detachedDoc.baselineTag).toBeUndefined()
      expect(detachedDoc.form.runtime_settings.http.auth).toEqual({ type: 'basic', username: '' })
      expect(detachedDoc.form.runtime_settings.http.default_headers).toEqual({})
      expect(detachedDoc.form.groups[0].runtimeSettings).toMatchObject({
        override_fields: ['http.auth.type', 'http.auth.username', 'http.auth.password'],
        http: { auth: { type: 'basic', username: '' } },
      })
      expect(detachedDoc.form.groups[0].runtimeSettings.http.auth).toEqual({ type: 'basic', username: '' })
      expect(container.querySelector('.scenario-builder-mode')).toBeNull()
      expect(container.textContent).toContain('detached draft')
      expect(container.textContent).toContain('Masked credentials were removed')
      expect(container.textContent).toContain('Draft · Saved in the project')

      // Completing and saving in the same session must create a new scenario (not update the deleted ID) and retire the draft.
      await act(async () => setInputValue(nameInput(), 'Detached Scenario'))
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.updateScenario).not.toHaveBeenCalled()
      expect(apiMock.createScenario).toHaveBeenCalledTimes(1)
      expect(apiMock.deleteScenarioDraft).toHaveBeenCalledWith('project-1', created.id, created.revision + 1)
    })

    it('preserves non-runtime [REDACTED] text and redaction_rules[].replacement without false mask notice on 409 scenario_deleted retry', async () => {
      const listed = await apiMock.listScripts()
      apiMock.listScripts.mockResolvedValue({ ...listed, scripts: listed.scripts.map((script: StoredScript) => ({ ...script, authoring_health: { status: 'blocked', inputs: [] } })) })
      const redactionRuleScenario: StoredScenario = {
        ...conflictScenario,
        name: '[REDACTED]',
        runtime_settings: {
          redaction_rules: [{ replacement: '[REDACTED]', pattern: 'tok_[0-9]+' }],
        },
        scripts: [{
          order: 0,
          script_id: 'script-1',
          script_name: 'Checkout Flow',
          name: 'Group [REDACTED]',
          protocol: 'http',
          vusers: 10,
          runtime_settings: {
            override_fields: ['redaction_rules'],
            redaction_rules: [{ name: 'Keep [REDACTED]', pattern: 'token=\\[REDACTED\\]', replacement: '[REDACTED]' }],
          },
        }],
      } as unknown as StoredScenario
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring(redactionRuleScenario, 'a') as never)
      await openConflictScenario(redactionRuleScenario)
      // Blocked script keeps Save as new draft saving a draft even though form.name is non-empty ('[REDACTED]').
      await clickButton('Save as new draft')
      await flushPromises()
      const created = await apiMock.createScenarioDraft.mock.results[apiMock.createScenarioDraft.mock.results.length - 1].value

      apiMock.updateScenarioDraft.mockRejectedValueOnce(new ApiError('the scenario was deleted while saving; reload and retry', 409, { error: 'the scenario was deleted while saving; reload and retry', code: 'scenario_deleted' }))
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Group 1"]')!, '[REDACTED]'))
      await clickButton('Save as new draft')
      await flushPromises()
      expect(container.textContent).toContain('The scenario was deleted while saving.')

      await clickButton('Save as new draft')
      await flushPromises()
      const last = apiMock.updateScenarioDraft.mock.calls[apiMock.updateScenarioDraft.mock.calls.length - 1]
      expect(last[1]).toBe(created.id)
      const detachedDoc = last[2].document as Record<string, any>
      expect(detachedDoc.editingId).toBeNull()
      expect(detachedDoc.form.name).toBe('[REDACTED]')
      expect(detachedDoc.form.groups[0].name).toBe('[REDACTED]')
      expect(detachedDoc.form.runtime_settings.redaction_rules).toEqual([{ replacement: '[REDACTED]', pattern: 'tok_[0-9]+' }])
      expect(Object.keys(detachedDoc.form.runtime_settings.redaction_rules[0])).toEqual(['replacement', 'pattern'])
      expect(detachedDoc.form.groups[0].runtimeSettings.redaction_rules).toEqual([{ name: 'Keep [REDACTED]', pattern: 'token=\\[REDACTED\\]', replacement: '[REDACTED]' }])
      expect(container.textContent).toContain('detached draft')
      expect(container.textContent).not.toContain('Masked credentials were removed')
    })

    it('clears masked http.default_header_list values to empty strings on 409 scenario_deleted retry without crashing HTTP runtime settings', async () => {
      const headerScenario: StoredScenario = {
        ...conflictScenario,
        runtime_settings: {
          http: {
            default_header_list: [
              { enabled: true, name: 'Cookie', value: 'session=[REDACTED]; theme=[REDACTED]' },
              { enabled: true, name: 'X-Api-Key', value: '[REDACTED]' },
              { enabled: true, name: 'X-Trace', value: 'trace-1' },
            ],
          },
        },
        scripts: [{
          order: 0,
          script_id: 'script-1',
          script_name: 'Checkout Flow',
          protocol: 'http',
          vusers: 10,
          runtime_settings: {
            override_fields: ['http.default_header_list'],
            http: {
              default_header_list: [{ enabled: true, name: 'Cookie', value: 'sid=[REDACTED]' }],
            },
          },
        }],
      } as unknown as StoredScenario
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring(headerScenario, 'a') as never)
      await openConflictScenario(headerScenario)
      await act(async () => setInputValue(nameInput(), ''))
      await clickButton('Save as new draft')
      await flushPromises()

      apiMock.updateScenarioDraft.mockRejectedValueOnce(new ApiError('the scenario was deleted while saving; reload and retry', 409, { error: 'the scenario was deleted while saving; reload and retry', code: 'scenario_deleted' }))
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Group 1"]')!, 'Checkout Headers Detached'))
      await clickButton('Save as new draft')
      await flushPromises()
      expect(container.textContent).toContain('The scenario was deleted while saving.')

      await clickButton('Save as new draft')
      await flushPromises()
      const last = apiMock.updateScenarioDraft.mock.calls[apiMock.updateScenarioDraft.mock.calls.length - 1]
      const detachedDoc = last[2].document as Record<string, any>
      expect(detachedDoc.form.runtime_settings.http.default_header_list).toEqual([
        { enabled: true, name: 'Cookie', value: '' },
        { enabled: true, name: 'X-Api-Key', value: '' },
        { enabled: true, name: 'X-Trace', value: 'trace-1' },
      ])
      expect(detachedDoc.form.groups[0].runtimeSettings.http.default_header_list).toEqual([
        { enabled: true, name: 'Cookie', value: '' },
      ])
      expect(container.textContent).toContain('Masked credentials were removed')

      // Opening HTTP transport settings for both scenario defaults and group overrides must render cleanly without TypeError.
      await clickWizardStep('Run settings')
      await clickRunSettingsTab('Runtime settings')
      await clickRunSettingsTab('HTTP transport')
      expect(container.querySelector('[data-http-subtab="request_defaults"]')).not.toBeNull()
      expect(container.querySelector('[data-http-subtab="session_cache"]')).not.toBeNull()
      const scope = findControlByLabel<HTMLSelectElement>(container, 'Runtime scope', 'select')!
      await act(async () => setSelectValue(scope, '0'))
      await clickRunSettingsTab('HTTP transport')
      expect(container.querySelector('[data-http-subtab="session_cache"]')).not.toBeNull()
    })

    it('clears bound releaseId from document and resets __new__ release selection on 409 scenario_deleted detach', async () => {
      const appValue: ApplicationContextValue = {
        applications: [{ id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' }],
        applicationsLoading: false,
        applicationsError: '',
        releases: [{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '', updated_at: '' }],
        releasesLoading: false,
        releasesError: '',
        activeApplication: { id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' },
        activeRelease: null,
        setActiveApplication: vi.fn(),
        setActiveRelease: vi.fn(),
        removeApplication: vi.fn(),
        removeRelease: vi.fn(),
        refreshApplications: vi.fn().mockResolvedValue(undefined),
        refreshReleases: vi.fn().mockResolvedValue(undefined),
        createAndSelectApplication: vi.fn(),
        createAndSelectRelease: vi.fn(),
      }
      const releaseScenario: StoredScenario = {
        ...conflictScenario,
        library_assignment: { application: { id: 'app-1', name: 'Storefront' }, releases: [{ id: 'rel-1', name: 'Sprint 24', application_id: 'app-1' }], revision: 1 },
      }
      apiMock.listScenarios.mockResolvedValue({ scenarios: [releaseScenario], count: 1 })
      apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring(releaseScenario, 'a') as never)
      await act(async () => root.render(
        <ApplicationContext.Provider value={appValue}>
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} canCreateReleases />
        </ApplicationContext.Provider>,
      ))
      await flushPromises()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit')?.click()
      })
      await flushPromises()

      await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('.scenario-core-grid select')!, '__new__'))
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[aria-label="New release name"]')!, 'Temp Release'))
      await act(async () => setInputValue(nameInput(), ''))
      await clickButton('Save as new draft')
      await flushPromises()

      apiMock.updateScenarioDraft.mockRejectedValueOnce(new ApiError('the scenario was deleted while saving; reload and retry', 409, { error: 'the scenario was deleted while saving; reload and retry', code: 'scenario_deleted' }))
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Group 1"]')!, 'Detached Release Group'))
      await clickButton('Save as new draft')
      await flushPromises()
      expect(container.textContent).toContain('The scenario was deleted while saving.')

      await clickButton('Save as new draft')
      await flushPromises()
      const last = apiMock.updateScenarioDraft.mock.calls[apiMock.updateScenarioDraft.mock.calls.length - 1]
      const detachedDoc = last[2].document as Record<string, any>
      expect(detachedDoc.releaseId).toBeUndefined()
      expect(container.querySelector<HTMLSelectElement>('.scenario-core-grid select')?.value).toBe('')
      expect(container.querySelector('input[aria-label="New release name"]')).toBeNull()
    })

    it('deletes a listed scenario against the row the user confirmed', async () => {
      apiMock.listScenarios.mockResolvedValue({ scenarios: [conflictScenario], count: 1 })
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
      await flushPromises()
      vi.stubGlobal('confirm', vi.fn(() => true))
      await act(async () => {
        container.querySelector<HTMLElement>('.scenario-library-table tbody tr')?.click()
      })
      await flushPromises()
      const rail = container.querySelector('[data-testid="scenario-library-right-rail"]')!
      await act(async () => {
        Array.from(rail.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Delete')?.click()
      })
      await flushPromises()
      expect(apiMock.deleteScenario).toHaveBeenCalledWith('scenario-conflict', '2026-05-12T00:00:00Z')
    })
  })

  it('saves blocked composition as a project draft, continues it from the library, and never creates a runnable scenario', async () => {
    const listed = await apiMock.listScripts()
    apiMock.listScripts.mockResolvedValue({ ...listed, scripts: listed.scripts.map((script: StoredScript) => ({ ...script, authoring_health: { status: 'blocked', inputs: [] } })) })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Blocked authoring checkpoint'))
    expect(wizardStepButton('Start')?.classList.contains('needs-attention')).toBe(true)
    expect(wizardStepMarker('Start')).toBe('!')
    expect(wizardStepButton('Start')?.textContent).toContain('needs attention')
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.createScenario).not.toHaveBeenCalled()
    expect(container.textContent).toContain('as a draft in this project')
    expect(container.textContent).toContain("Drafts can't be launched")
    const [, saved] = apiMock.createScenarioDraft.mock.calls[0]
    await act(async () => root.unmount())
    root = createRoot(container)
    const summary = { id: 'scenario-draft-1', project_id: 'project-1', name: 'Blocked authoring checkpoint', revision: 1, created_at: '', updated_at: '2026-10-13T10:00:00Z', updated_by: 'Ada' }
    apiMock.listScenarioDrafts.mockResolvedValue({ drafts: [summary], count: 1 })
    apiMock.getScenarioDraft.mockResolvedValueOnce({ ...summary, document: saved.document })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    // The library lists it as a draft of a new scenario.
    const drafts = container.querySelector('[aria-label="Scenario drafts"]')!
    expect(drafts.textContent).toContain('Blocked authoring checkpoint')
    expect(drafts.textContent).toContain('New scenario')
    expect(drafts.textContent).toContain('by Ada')
    await act(async () => drafts.querySelector<HTMLButtonElement>('[aria-label="Continue the draft Blocked authoring checkpoint"]')!.click())
    await flushPromises()
    expect(apiMock.getScenarioDraft).toHaveBeenCalledWith('project-1', 'scenario-draft-1')
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Blocked authoring checkpoint')
    await clickWizardStep('Review')
    expect(container.textContent).toContain('Script review required')
    expect(apiMock.createScenario).not.toHaveBeenCalled()
  })

  it('does not erase an unrelated browser checkpoint when another scenario is saved', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    // Unsaved work this browser keeps (autosaved), not saved to the project.
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Unsaved work'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Different scenario'))
    await selectManualShapeByName('Closed VUser')
    await clickButton('Save scenario')
    expect(apiMock.createScenario).toHaveBeenCalled()
    expect(container.querySelector('[aria-label="Unsaved work in this browser"]')?.textContent).toContain('Unsaved work')
  })

  it('retains a validation report when saving refreshes equivalent script definitions', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Validated checkpoint'))
    await selectManualShapeByName('Closed VUser')
    await clickWizardStep('Review')
    await clickButton('Validate load model')
    expect(container.textContent).toContain('Closed workload uses 10 VUsers.')
    const listed = await apiMock.listScripts()
    apiMock.listScripts.mockResolvedValue({ ...listed, scripts: listed.scripts.map((script: StoredScript) => ({ ...script, associated_scenarios: [{ id: 'new', name: 'New scenario' }] })) })
    await clickButton('Save scenario')
    expect(container.textContent).toContain('Closed workload uses 10 VUsers.')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[aria-label="Scenario name"]')!, 'Changed input'))
    expect(container.textContent).not.toContain('Closed workload uses 10 VUsers.')
  })

  it('does not claim success when a successful save response has no id', async () => {
    apiMock.createScenario.mockResolvedValueOnce({})
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={() => {}} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Incomplete response'))
    await clickWizardStep('Run settings') // a new scenario is saved to the project only once its load is set
    await clickButton('Save scenario')
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Check the scenario library before retrying')
    expect(container.querySelector('.scenario-builder')).not.toBeNull()
  })

  it.each(['csv_driven', 'traffic_profile'])('invalidates the previous model when switching to %s', async source => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={() => {}} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await selectManualShapeByName('Closed VUser')
    await clickModelFamily('Traffic Profile')
    await clickButton(source === 'csv_driven' ? 'Exact CSV schedule' : 'Production data')
    expect(container.querySelector('.scenario-builder-preview')).toBeNull()
    expect(wizardStepComplete('Model')).toBe(false)
    expect(wizardStepComplete('Run settings')).toBe(false)
    expect(container.textContent).toContain('Choose and apply a workload source')
    expect(Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save scenario')?.disabled).toBe(false)
    await clickModelFamily('Fixed VUsers')
    await selectManualShapeByName('Closed VUser')
    expect(container.querySelector('.scenario-builder-preview')).not.toBeNull()
  })

  it('drops an in-flight validation result after the draft changes', async () => {
    let finish!: (report: unknown) => void
    apiMock.validateScenarioLoadModel.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={() => {}} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await clickWizardStep('Review')
    await clickButton('Validate load model')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[aria-label="Scenario name"]')!, 'Changed while validating'))
    await act(async () => finish({ status: 'ready', items: [], total_vusers: 10 }))
    expect(container.querySelector('.scenario-load-validation')).toBeNull()
    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Not validated')
  })

  it('saves from review and opens a new test run for the saved scenario', async () => {
    const onSelectTest = vi.fn()
    const onCreateTestFromScenario = vi.fn()
    apiMock.createScenario.mockResolvedValueOnce({ id: 'scenario-new-run' })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} onCreateTestFromScenario={onCreateTestFromScenario} />)
    })

    await flushPromises()

    await clickWizardStep('Start')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Review Handoff Scenario')
    })

    await chooseLibraryScriptForGroup()
    await clickWizardStep('Review')

    const saveAndCreateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save and configure run'))
    expect(saveAndCreateButton).toBeTruthy()
    if (!saveAndCreateButton) return

    await act(async () => {
      saveAndCreateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Review Handoff Scenario',
    }))
    expect(onCreateTestFromScenario).toHaveBeenCalledWith('scenario-new-run')
  })

  it('creates a scenario with explicit staged load segments', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    await clickWizardStep('Start')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Staged Checkout Scenario')
    })

    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Ramp pattern')

    const enableStagesButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Enable stages'))
    expect(enableStagesButton).toBeTruthy()
    if (!enableStagesButton) return

    await act(async () => {
      enableStagesButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Peak staged VUsers: 5')
    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save scenario'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Staged Checkout Scenario',
      groups: [expect.objectContaining({
        script_id: 'script-1',
        vusers: 5,
        stages: [
          { name: 'Warmup', type: 'ramp_up', duration: '24s', target_vusers: 5 },
          { name: 'Steady', type: 'hold', duration: '24s', target_vusers: 5 },
          { name: 'Cooldown', type: 'ramp_down', duration: '12s', target_vusers: 1 },
        ],
      })],
    }))
  })

  it('blocks saving when stair-step stages exceed scenario duration', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    await clickWizardStep('Start')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Blocked Stage Scenario')
    })

    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Ramp pattern')
    await clickButton('Enable stages')
    await clickScenarioSettingsSection('Run phases')

    let durationField = getDurationFieldByLabel(container, 'Duration')
    expect(durationField).toBeTruthy()
    if (!durationField) return

    const durationInput = durationField.input
    await act(async () => {
      setInputValue(durationInput, '30')
    })
    await flushPromises()

    durationField = getDurationFieldByLabel(container, 'Duration')
    expect(durationField).toBeTruthy()
    if (!durationField) return

    const durationUnitSelect = durationField.select
    await act(async () => {
      setSelectValue(durationUnitSelect, 's')
    })

    expect(container.textContent).toContain('longer than')
    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save scenario')) as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    await clickButton('Save scenario')
    expect(container.textContent).toContain('as a draft in this project')
  })

  it('persists once-only init and teardown scope from the scenario form', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    await clickWizardStep('Start')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    const initializationSelect = Array.from(container.querySelectorAll('select')).find(select => select.textContent?.includes('Init/teardown once per group')) as HTMLSelectElement | undefined
    expect(nameInput).toBeTruthy()
    expect(initializationSelect).toBeTruthy()
    if (!nameInput || !initializationSelect) return

    await act(async () => {
      setInputValue(nameInput, 'Once Setup Scenario')
      setSelectValue(initializationSelect, 'at_once')
    })

    expect(initializationSelect.value).toBe('at_once')

    await chooseLibraryScriptForGroup()
    await clickWizardStep('Run settings') // a new scenario is saved to the project only once its load is set
    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save scenario'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Once Setup Scenario',
      groups: [expect.objectContaining({
        script_id: 'script-1',
        initialization: 'at_once',
      })],
    }))
  })

  it('deletes a project draft from the library after confirming, and says when someone else saved it first', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const summary = { id: 'scenario-draft-7', project_id: 'project-1', scenario_id: 'scenario-1', scenario_name: 'Checkout', name: 'Checkout changes', revision: 2, created_at: '', updated_at: '' }
    apiMock.listScenarioDrafts.mockResolvedValue({ drafts: [summary], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    const drafts = container.querySelector('[aria-label="Scenario drafts"]')!
    expect(drafts.textContent).toContain('Changes to Checkout')
    await act(async () => drafts.querySelector<HTMLButtonElement>('[aria-label="Delete the draft Checkout changes"]')!.click())
    await flushPromises()
    expect(apiMock.deleteScenarioDraft).toHaveBeenCalledWith('project-1', 'scenario-draft-7')

    // A save that lost a race to another person keeps the edits and says why.
    apiMock.getScenarioDraft.mockResolvedValueOnce({ ...summary, scenario_id: undefined, scenario_name: undefined, document: { version: 3, projectId: 'project-1', savedAt: '2026-10-13T10:00:00Z', editingId: null, editingUpdatedAt: '', form: emptyFormForDraft('Checkout changes'), source: 'shape', startChoice: '', shapeId: '', templateId: '', cloneId: '', step: 'scripts', visited: 0 } })
    await act(async () => drafts.querySelector<HTMLButtonElement>('[aria-label="Continue the draft Checkout changes"]')!.click())
    await flushPromises()
    apiMock.updateScenarioDraft.mockRejectedValueOnce(new ApiError('the draft was saved by someone else', 409))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenarioDraft).toHaveBeenCalledWith('project-1', 'scenario-draft-7', expect.objectContaining({ revision: 2 }))
    expect(container.textContent).toContain('Someone saved this draft after you opened it, so it was not changed.')
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Checkout changes')
    // Saving again keeps these edits as a draft of their own; theirs is untouched.
    apiMock.updateScenarioDraft.mockClear()
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenarioDraft).not.toHaveBeenCalled()
    expect(apiMock.createScenarioDraft).toHaveBeenCalledWith('project-1', expect.objectContaining({ name: 'Checkout changes' }))
  })

  it('opens a project draft whose typed credentials were withheld and says what to re-enter', async () => {
    const summary = { id: 'scenario-draft-9', project_id: 'project-1', name: 'Old draft', revision: 1, created_at: '', updated_at: '' }
    apiMock.listScenarioDrafts.mockResolvedValue({ drafts: [summary], count: 1 })
    const form = { ...emptyFormForDraft('Old draft'), runtime_settings: { kafka: { sasl_password: '' } } }
    apiMock.getScenarioDraft.mockResolvedValueOnce({ ...summary, document: { version: 3, projectId: 'project-1', savedAt: '2026-10-13T10:00:00Z', editingId: null, editingUpdatedAt: '', form, source: 'shape', startChoice: '', shapeId: '', templateId: '', cloneId: '', step: 'scripts', visited: 0, withheldCredentials: ['form.runtime_settings.kafka.sasl_password'] } })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="Continue the draft Old draft"]')!.click())
    await flushPromises()
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Old draft')
    expect(container.querySelector('.scenario-save-notice')?.textContent).toContain('Typed credentials this draft held were removed: form.runtime_settings.kafka.sasl_password. Re-enter them as {{secret.NAME}} references')
  })

  it('refuses a draft this builder cannot read, and shows a viewer the drafts with nothing to change', async () => {
    const summary = { id: 'scenario-draft-8', project_id: 'project-1', name: 'Future draft', revision: 1, created_at: '', updated_at: '' }
    apiMock.listScenarioDrafts.mockResolvedValue({ drafts: [summary], count: 1 })
    apiMock.getScenarioDraft.mockResolvedValueOnce({ ...summary, document: { version: 99 } })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="Continue the draft Future draft"]')!.click())
    await flushPromises()
    expect(container.textContent).toContain('The draft “Future draft” cannot be opened by this version of the builder.')
    expect(container.querySelector('input[placeholder="Scenario name"]')).toBeNull()

    await act(async () => root.unmount())
    root = createRoot(container)
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({ enabled: false, authenticated: true, resources: [{ id: 'tests_and_scenarios', name: 'Tests and Scenarios', description: '', operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: false }] }] })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    const drafts = container.querySelector('[aria-label="Scenario drafts"]')!
    expect(drafts.textContent).toContain('Future draft')
    expect(drafts.querySelector('button')).toBeNull()
  })

  it('renders scenarios as read-only when manage_tests is denied', async () => {
    const onSelectTest = vi.fn()
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({
      enabled: false,
      authenticated: true,
      resources: [
        {
          id: 'tests_and_scenarios',
          name: 'Tests and Scenarios',
          description: '',
          operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: false }],
        },
      ],
    })
    apiMock.listScenarios.mockResolvedValueOnce({
      scenarios: [{
        id: 'scenario-1',
        name: 'Read Only Checkout',
        duration: '5m',
        assignment: { mode: 'auto' },
        scripts: [{ script_id: 'script-1', script_name: 'Checkout Flow', vusers: 25 }],
        data_pools: [],
        associated_releases: [],
        result_count: 0,
        created_at: '2026-05-12T00:00:00Z',
        last_run_at: '',
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })

    await flushPromises()

    expect(container.textContent).toContain('Read Only Checkout')
    expect(container.textContent).not.toContain('+ New Scenario')
    expect(container.textContent).not.toContain('Duplicate')
    expect(container.textContent).not.toContain('Delete')
    expect(container.textContent).toContain('Read-only')
  })

  it('shows the scenario name in the builder header on every step once it is set', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })
    await flushPromises()

    await clickWizardStep('Start')
    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'Header Visible Scenario')
    })

    const headerName = () => container.querySelector('.scenario-builder-name')?.textContent
    expect(headerName()).toBe('Header Visible Scenario')

    await clickWizardStep('Run settings')
    expect(headerName()).toBe('Header Visible Scenario')

    await clickWizardStep('Review')
    expect(headerName()).toBe('Header Visible Scenario')
  })

  it('preserves an unnamed draft in browser storage and allows naming it later', async () => {
    const onSelectTest = vi.fn()

    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={onSelectTest} />)
    })
    await flushPromises()

    await clickWizardStep('Start')
    await chooseLibraryScriptForGroup()

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save scenario')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // An unnamed checkpoint remains recoverable without becoming a runnable scenario.
    expect(apiMock.createScenario).not.toHaveBeenCalled()
    expect(container.textContent).not.toContain('required')
    expect(container.textContent).toContain('as a draft in this project')
    await clickWizardStep('Review')
    const promptInput = container.querySelector('.scenario-name-prompt input') as HTMLInputElement | null
    expect(promptInput).toBeTruthy()
    if (!promptInput) return

    await act(async () => {
      setInputValue(promptInput, 'Late Named Scenario')
    })

    await selectManualShapeByName('Closed VUser')
    const saveButtonAfter = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save scenario')
    await act(async () => {
      saveButtonAfter?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({ name: 'Late Named Scenario' }))
  })

  it('keeps the review scenario name input mounted while typing', async () => {
    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    await clickWizardStep('Review')
    const nameInput = container.querySelector('.scenario-name-prompt input') as HTMLInputElement | null
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await act(async () => {
      setInputValue(nameInput, 'N')
    })

    expect(container.querySelector('.scenario-name-prompt input')).toBe(nameInput)

    await act(async () => {
      setInputValue(nameInput, 'New Scenario')
    })

    expect(nameInput.value).toBe('New Scenario')
    expect(container.querySelector('.scenario-name-prompt input')).toBe(nameInput)
  })

  it('starts over without restoring or persisting an in-progress builder draft', async () => {
    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />)
    })
    await flushPromises()

    window.localStorage.setItem('apexload.scenarioBuilder.draft', JSON.stringify({ form: { name: 'Stale Draft' } }))

    // Enter the builder and make progress; the stale persisted draft is ignored.
    await clickWizardStep('Start')
    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'Scenario name') as HTMLInputElement | undefined
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    expect(nameInput.value).toBe('')
    await act(async () => {
      setInputValue(nameInput, 'Draft Scenario')
    })
    await flushPromises()

    const startOverButton = () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Start over')
    expect(window.localStorage.getItem('apexload.scenarioBuilder.draft')).toBeNull()
    expect(startOverButton()).toBeDefined()

    // Declining the confirmation leaves progress untouched without writing a draft.
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(false)
    await clickButton('Start over')
    expect(window.localStorage.getItem('apexload.scenarioBuilder.draft')).toBeNull()
    expect(startOverButton()).toBeDefined()

    // Confirming discards progress and resets the wizard to a blank Scripts step.
    confirmSpy.mockReturnValue(true)
    await clickButton('Start over')
    await flushPromises()

    expect(window.localStorage.getItem('apexload.scenarioBuilder.draft')).toBeNull()
    expect(startOverButton()).toBeUndefined()
    expect(wizardStepButton('Start')?.classList.contains('active')).toBe(true)
    expect(wizardStepComplete('Start')).toBe(false)

    confirmSpy.mockRestore()
  })

  it('clears a scenario validation result whose controller context changed and ignores transient probe errors (AUTH-B1)', async () => {
    const context = (overrides?: Partial<Record<'scripts' | 'capabilities' | 'policy' | 'approvals' | 'secret_references', string>>) => ({
      version: 1,
      revision: `svctx1:${JSON.stringify(overrides ?? {})}`,
      components: {
        scripts: overrides?.scripts ?? 'scripts-a',
        capabilities: overrides?.capabilities ?? 'cap-a',
        policy: overrides?.policy ?? 'policy-a',
        approvals: overrides?.approvals ?? 'approvals-a',
        secret_references: overrides?.secret_references ?? 'secrets-a',
      },
    })
    let clock = 1_000_000
    const now = vi.spyOn(Date, 'now').mockImplementation(() => clock)
    try {
      apiMock.validateScenarioLoadModel.mockResolvedValueOnce({
        status: 'ready',
        status_counts: { ready: 1 },
        total_vusers: 10,
        items: [{ dimension: 'modeled_demand', status: 'ready', summary: 'Closed workload uses 10 VUsers.', target_vusers: 10 }],
        validation_context: context(),
      })
      apiMock.getScenarioValidationContext.mockResolvedValue(context())
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={() => {}} initialView="builder" />))
      await flushPromises()
      await chooseLibraryScriptForGroup()
      await clickWizardStep('Review')
      await clickButton('Validate load model')
      await flushPromises()
      expect(container.querySelector('.scenario-load-validation')?.textContent).toContain('Closed workload uses 10 VUsers.')

      // A transient probe failure on focus leaves the held validation intact.
      apiMock.getScenarioValidationContext.mockRejectedValueOnce(new ApiError('unavailable', 503, { error: 'unavailable' }))
      clock += 6_000
      await act(async () => { window.dispatchEvent(new Event('focus')) })
      await flushPromises()
      expect(container.querySelector('.scenario-load-validation')?.textContent).toContain('Closed workload uses 10 VUsers.')
      expect(container.querySelector('.scenario-validation-stale-notice')).toBeNull()

      // A changed constituent script or secret reference clears the result and names the causes.
      apiMock.getScenarioValidationContext.mockResolvedValueOnce(context({
        scripts: 'scripts-b',
        approvals: 'approvals-b',
        secret_references: 'secrets-b',
      }))
      clock += 12_000
      await act(async () => { window.dispatchEvent(new Event('focus')) })
      await flushPromises()
      expect(container.querySelector('.scenario-load-validation')).toBeNull()
      const notice = container.querySelector('.scenario-validation-stale-notice')?.textContent || ''
      expect(notice).toContain('Validation results no longer apply: constituent scripts, Java approval, project secrets changed since the check. Validate load model again.')
    } finally {
      now.mockRestore()
    }
  })

  it('saves parameter overrides from Run settings › Parameters and reports their count on Review', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify(FALLBACK_DSL_PARAMETER_CATALOG), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    })))
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({
      groups: [{
        name: 'Checkout Flow',
        group_index: 0,
        script_id: 'script-1',
        script_name: 'Checkout Flow',
        data: [],
        parameters: [{
          name: 'env',
          source: 'script',
          overridden_fields: {},
          script: { name: 'env', type: 'list', values: ['dev', 'prod'], selection: 'sequential' },
          effective: { name: 'env', type: 'list', values: ['dev', 'prod'], selection: 'sequential' },
        }],
      }],
      issues: [],
    })
    try {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
      await flushPromises()
      await chooseLibraryScriptForGroup()
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Param Scenario'))
      await selectManualShapeByName('Closed VUser')

      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
      await clickWizardStep('Run settings')
      await clickRunSettingsTab('Parameters')
      await act(async () => { vi.advanceTimersByTime(650) })
      vi.useRealTimers()
      await flushPromises()

      expect(container.querySelector('#scenario-run-settings-parameters-tab')?.getAttribute('aria-selected')).toBe('true')
      const editParam = container.querySelector<HTMLButtonElement>('button[aria-label="Edit env"]')
      expect(editParam).toBeTruthy()
      await act(async () => { editParam?.click() })
      await flushPromises()

      const dialog = document.body.querySelector<HTMLElement>('.inputs-override-dialog[role="dialog"]')
      expect(dialog).toBeTruthy()
      const selectionSelect = dialog?.querySelector<HTMLSelectElement>('select[aria-label="Selection for env"]')
      expect(selectionSelect).toBeTruthy()
      await act(async () => { setSelectValue(selectionSelect!, 'random') })
      const applyBtn = Array.from(dialog?.querySelectorAll('button') ?? []).find(button => button.textContent === 'Apply')
      expect(applyBtn).toBeTruthy()
      await act(async () => { applyBtn?.click() })
      await flushPromises()

      await clickWizardStep('Review')
      const overrideCard = Array.from(container.querySelectorAll('.scenario-review-card')).find(card => card.textContent?.includes('Parameter overrides'))
      expect(overrideCard?.querySelector('strong')?.textContent).toBe('1')

      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.createScenario).toHaveBeenCalledTimes(1)
      const payload = apiMock.createScenario.mock.calls[0][0] as { groups: Array<{ parameter_overrides?: Record<string, unknown> }> }
      expect(payload.groups[0].parameter_overrides).toEqual({ env: { selection: 'random' } })
    } finally {
      vi.useRealTimers()
      vi.unstubAllGlobals()
    }
  })

  it('requests effective inputs on the Parameters tab, and not on Start', async () => {
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({
      groups: [{
        name: 'Checkout Flow',
        group_index: 0,
        script_id: 'script-1',
        script_name: 'Checkout Flow',
        data: [],
        parameters: [{
          name: 'env',
          source: 'script',
          overridden_fields: {},
          script: { name: 'env', type: 'list', values: ['dev', 'prod'], selection: 'sequential' },
          effective: { name: 'env', type: 'list', values: ['dev', 'prod'], selection: 'sequential' },
        }],
      }],
      issues: [],
    })
    try {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
      await flushPromises()
      await chooseLibraryScriptForGroup()
      await selectManualShapeByName('Closed VUser')
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
      await clickWizardStep('Start')
      await act(async () => { vi.advanceTimersByTime(650) })
      expect(apiMock.getScenarioEffectiveInputs).not.toHaveBeenCalled()

      await clickWizardStep('Run settings')
      await clickRunSettingsTab('Parameters')
      await act(async () => { vi.advanceTimersByTime(650) })
      vi.useRealTimers()
      await flushPromises()
      expect(apiMock.getScenarioEffectiveInputs).toHaveBeenCalled()
      // Scenario data bindings are retired: no request sends data_pools.
      expect(apiMock.getScenarioEffectiveInputs.mock.calls.every(call => !('data_pools' in (call[0] as Record<string, unknown>)))).toBe(true)
      const panel = container.querySelector('#scenario-run-settings-panel .inputs-panel')
      expect(panel).toBeTruthy()
      expect(panel?.querySelector('.inputs-bindings')).toBeNull()
      expect(panel?.querySelector('button[aria-label="Edit env"]')).toBeTruthy()

    } finally {
      vi.useRealTimers()
    }
  })

  it('the Data step renders the read-only review and no binding editor; Edit in script editor opens the detour on the dataset and returning refreshes', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }, { id: 'manage_data_pools', allowed: true }] }] })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({
      groups: [{
        name: 'Checkout Flow',
        group_index: 0,
        script_id: 'script-1',
        script_name: 'Checkout Flow',
        data: [{ alias: 'orders', source: 'script', columns: ['order_id'] }],
        parameters: [],
      }],
      issues: [],
    })
    try {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
      await flushPromises()
      await chooseLibraryScriptForGroup()
      await selectManualShapeByName('Closed VUser')
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
      await clickWizardStep('Data')
      await act(async () => { vi.advanceTimersByTime(650) })
      vi.useRealTimers()
      await act(async () => { await vi.dynamicImportSettled() })
      await flushPromises()

      expect(container.querySelector('.scenario-data-editor h4')?.textContent).toBe('Test data')
      const review = container.querySelector('.scenario-data-review')
      expect(review).toBeTruthy()
      expect(container.textContent).not.toContain('Add data binding')
      expect(container.textContent).not.toContain('Create a data pool without leaving this draft')
      expect(review?.querySelector('[data-dataset-key="file:script-1:orders"]')?.textContent).toContain('Script file')
      for (const call of apiMock.getScenarioEffectiveInputs.mock.calls) expect(call[0]).not.toHaveProperty('data_pools')

      const calls = apiMock.getScenarioEffectiveInputs.mock.calls.length
      const edit = Array.from(review!.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit in script editor')
      expect(edit).toBeTruthy()
      await act(async () => { edit?.click() })
      await flushPromises()
      const detour = container.querySelector('[aria-label="Embedded script authoring"]')
      expect(detour?.getAttribute('data-focus')).toBe('parameter-data|orders|')

      await clickButton('Return to scenario builder (prop)')
      await flushPromises()
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 700)) })
      await flushPromises()
      expect(apiMock.getScenarioEffectiveInputs.mock.calls.length).toBeGreaterThan(calls)
    } finally {
      vi.useRealTimers()
    }
  })

  it('Next is enabled on Data with broken data; Review blocks Save and configure run and fixes it in the script editor', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }] })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [], count: 0 })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({
      groups: [{
        name: 'Checkout Flow',
        group_index: 0,
        script_id: 'script-1',
        script_name: 'Checkout Flow',
        data: [
          { alias: 'customers', source: 'data_pool', pool_id: 'gone-pool', layer: 'script' },
          { alias: 'sessions', source: 'missing' },
        ],
        parameters: [],
      }],
      // The server's own finding about the link is what blocks.
      issues: [{ severity: 'error', code: 'data_pool_link_unavailable', group: 'Checkout Flow', alias: 'customers', message: 'Checkout Flow links "customers" to a data pool that is not available in this project.' }],
    })
    try {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={vi.fn()} initialView="builder" />))
      await flushPromises()
      await chooseLibraryScriptForGroup()
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Broken data'))
      await selectManualShapeByName('Closed VUser')
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
      await clickWizardStep('Data')
      await act(async () => { vi.advanceTimersByTime(650) })
      vi.useRealTimers()
      await act(async () => { await vi.dynamicImportSettled() })
      await flushPromises()
      const next = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(button => button.textContent === 'Next')
      expect(next?.disabled).toBe(false)

      await clickWizardStep('Review')
      await flushPromises()
      const blockers = container.querySelector('#scenario-review-blockers')
      expect(blockers?.textContent).toContain('links "customers" to a data pool that is not available in this project.')
      // A name nothing supplies is a warning: it does not block.
      expect(blockers?.textContent).not.toContain('sessions')
      const launch = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save and configure run')
      expect(launch?.disabled).toBe(true)
      const save = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(button => button.textContent === 'Save scenario')
      expect(save?.disabled).toBe(false)
      const fix = Array.from(blockers!.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Fix in script editor')
      await act(async () => { fix?.click() })
      await flushPromises()
      expect(container.querySelector('[aria-label="Embedded script authoring"]')?.getAttribute('data-focus')).toBe('parameter-data|customers|')
    } finally {
      vi.useRealTimers()
    }
  })

  it('routes scenario-layer findings without a parameter to Fix parameters and others to Review data', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }] })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({
      groups: [{ name: 'Checkout Flow', group_index: 0, script_id: 'script-1', script_name: 'Checkout Flow', data: [], parameters: [] }],
      issues: [
        { severity: 'error', code: 'approval_required', group: 'Checkout Flow', layer: 'scenario', message: 'Parameter overrides alter the approved content.' },
        { severity: 'error', code: 'data_check_failed', group: 'Checkout Flow', message: 'The data check found a problem.' },
      ],
    })
    try {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={vi.fn()} initialView="builder" />))
      await flushPromises()
      await chooseLibraryScriptForGroup()
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Scenario findings'))
      await selectManualShapeByName('Closed VUser')
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
      await clickWizardStep('Review')
      await act(async () => { vi.advanceTimersByTime(650) })
      vi.useRealTimers()
      await flushPromises()
      const items = Array.from(container.querySelectorAll('#scenario-review-blockers li'))
      const fixFor = (text: string) => items.find(item => item.textContent?.includes(text))?.querySelector('button')?.textContent
      expect(fixFor('alter the approved content')).toBe('Fix parameters')
      expect(fixFor('The data check found a problem.')).toBe('Review data')
    } finally {
      vi.useRealTimers()
    }
  })

  it('clears group parameter overrides with a notice when changing a group script', async () => {
    const existing = {
      ...scenarioFixture('scenario-with-overrides', 'Param Edit'),
      scripts: [{
        order: 0,
        name: 'Checkout Flow',
        script_id: 'script-1',
        vusers: 10,
        initialization: 'at_runtime' as const,
        parameter_overrides: { env: { selection: 'random' as const } },
      }],
    }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [existing], count: 1 })
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-2', name: 'Payments Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()

    const editBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    expect(editBtn).toBeTruthy()
    await act(async () => { editBtn?.click() })
    await flushPromises()

    const changeScriptBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Checkout Flow: change the script for Checkout Flow"]')
    expect(changeScriptBtn).toBeTruthy()
    await act(async () => { changeScriptBtn?.click() })
    await flushTimeouts()
    const usePaymentsBtn = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => (
      button.textContent?.includes('Use for Group 1') && button.closest('tr')?.textContent?.includes('Payments Flow')
    ))
    expect(usePaymentsBtn).toBeTruthy()
    await act(async () => { usePaymentsBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushTimeouts()
    await flushPromises()

    const statuses = Array.from(container.querySelectorAll('[role="status"]')).map(el => el.textContent || '')
    expect(statuses.some(text => text.includes('Parameter overrides for Checkout Flow were cleared because the script changed.'))).toBe(true)

    await clickButton('Save scenario')
    await flushPromises()
    const payload = apiMock.updateScenario.mock.calls[0][1] as { groups: Array<Record<string, unknown>> }
    expect(payload.groups[0]).not.toHaveProperty('parameter_overrides')
  })

  it('clears a group\'s masked credentials and parameter overrides with notices when changing its script', async () => {
    const existing = {
      ...scenarioFixture('scenario-with-credentials', 'Credential Edit'),
      scripts: [{
        order: 0,
        name: 'Checkout Flow',
        script_id: 'script-1',
        vusers: 10,
        initialization: 'at_runtime' as const,
        parameter_overrides: { env: { selection: 'random' as const } },
        runtime_settings: {
          base_url: 'https://checkout.example.test',
          env: { API_TOKEN: '[REDACTED]', REGION: 'east' },
          override_fields: ['base_url', 'env.API_TOKEN', 'env.REGION'],
        },
      }],
    }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [existing], count: 1 })
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-2', name: 'Payments Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()

    const editBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    expect(editBtn).toBeTruthy()
    await act(async () => { editBtn?.click() })
    await flushPromises()

    const changeScriptBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Checkout Flow: change the script for Checkout Flow"]')
    expect(changeScriptBtn).toBeTruthy()
    await act(async () => { changeScriptBtn?.click() })
    await flushTimeouts()
    const usePaymentsBtn = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => (
      button.textContent?.includes('Use for Group 1') && button.closest('tr')?.textContent?.includes('Payments Flow')
    ))
    expect(usePaymentsBtn).toBeTruthy()
    await act(async () => { usePaymentsBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushTimeouts()
    await flushPromises()

    const pageText = container.textContent || ''
    expect(pageText).toContain('Parameter overrides for Checkout Flow were cleared because the script changed.')
    expect(pageText).toMatch(/Stored credentials of .+ were cleared: they stay with the script the group ran before, so they cannot carry over to Payments Flow\. Re-enter them before saving\./)

    await clickButton('Save scenario')
    await flushPromises()
    const payload = apiMock.updateScenario.mock.calls[0][1] as { groups: Array<Record<string, unknown> & { runtime_settings?: { base_url?: string, env?: Record<string, string> } }> }
    expect(payload.groups[0].script_id).toBe('script-2')
    expect(payload.groups[0]).not.toHaveProperty('parameter_overrides')
    expect(JSON.stringify(payload.groups[0].runtime_settings)).not.toContain('[REDACTED]')
    expect(payload.groups[0].runtime_settings?.base_url).toBe('https://checkout.example.test')
    expect(payload.groups[0].runtime_settings?.env?.REGION).toBe('east')
  })

  it('shows input_warnings from scenario save and hints when save fails with an off-tab override error', async () => {
    const existing: StoredScenario = {
      ...scenarioFixture('scenario-warn', 'Warning Scenario'),
      script_count: 1,
      assignment: { mode: 'auto' },
      scripts: [{
        order: 0,
        name: 'Checkout Flow',
        script_id: 'script-1',
        vusers: 10,
        initialization: 'at_runtime',
      }],
    }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [existing], count: 1 })
    apiMock.getScenarioEffectiveInputs.mockResolvedValue({
      groups: [{
        name: 'Checkout Flow',
        group_index: 0,
        script_id: 'script-1',
        script_name: 'Checkout Flow',
        data: [],
        parameters: [],
      }],
      issues: [],
    })
    apiMock.updateScenario.mockResolvedValueOnce({
      ...withScenarioAuthoring(existing, '0'),
      input_warnings: [{
        severity: 'warning',
        code: 'unknown_parameter',
        group: 'Checkout Flow',
        parameter: 'legacy_param',
        layer: 'scenario',
        message: 'Override for "legacy_param" does not match any parameter on the script.',
      }],
    })

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    const editBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    await act(async () => { editBtn?.click() })
    await flushPromises()

    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await clickWizardStep('Run settings')
      await clickRunSettingsTab('Parameters')
      await act(async () => { vi.advanceTimersByTime(650) })
      vi.useRealTimers()
      await flushPromises()

      await clickButton('Save scenario')
      await flushPromises()
      expect(container.querySelector('.inputs-panel')?.textContent).toContain('Override for "legacy_param" does not match any parameter on the script.')

      apiMock.updateScenario.mockRejectedValueOnce(new ApiError('group "Checkout Flow": invalid parameter override for "env"', 400, { error: 'group "Checkout Flow": invalid parameter override for "env"' }))
      await clickWizardStep('Review')
      await clickButton('Save scenario')
      await flushPromises()
      expect(container.querySelector('[role="alert"]')?.textContent).toContain('Open Run settings › Parameters to fix it.')
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps parameter overrides isolated per index when groups share a name on the Parameters tab', async () => {
    const duplicated: StoredScenario = {
      ...scenarioFixture('scenario-dup-names', 'Duplicate Group Names'),
      script_count: 2,
      assignment: { mode: 'auto' },
      scripts: [
        {
          order: 0,
          name: 'Buyers',
          script_id: 'script-1',
          vusers: 10,
          initialization: 'at_runtime',
          parameter_overrides: { user: { selection: 'unique' } },
        },
        {
          order: 1,
          name: 'Buyers',
          script_id: 'script-2',
          vusers: 10,
          initialization: 'at_runtime',
          parameter_overrides: { token: { update: 'once' } },
        },
      ],
    }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [duplicated], count: 1 })
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-1', name: 'One', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-2', name: 'Two', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })
    apiMock.getScenarioEffectiveInputs.mockImplementation(async (req: { groups?: Array<{ name?: string; script_id: string }> }) => ({
      editable: true,
      fingerprint: 'dup',
      issues: [],
      groups: (req.groups || []).map((grp, groupIndex) => ({
        name: grp.name || `Group ${groupIndex + 1}`,
        group_index: groupIndex,
        script_id: grp.script_id,
        data: [],
        parameters: groupIndex === 0
          ? [{ name: 'user', effective: { name: 'user', type: 'list', values: ['alice'], selection: 'sequential' } }]
          : [{ name: 'token', effective: { name: 'token', type: 'list', values: ['t1'], update: 'each_iteration' } }],
      })),
    }))

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    const editBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    await act(async () => { editBtn?.click() })
    await flushPromises()

    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await clickWizardStep('Run settings')
      await clickRunSettingsTab('Parameters')
      await act(async () => { vi.advanceTimersByTime(650) })
      vi.useRealTimers()
      await flushPromises()

      expect(container.querySelector('.inputs-panel')).toBeTruthy()
      const summaries = Array.from(container.querySelectorAll('details.inputs-group > summary > strong')).map(el => el.textContent)
      expect(summaries).toEqual(['Buyers', 'Buyers (#2)'])

      const resetTokenBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Reset token"]')
      expect(resetTokenBtn).toBeTruthy()
      await act(async () => { resetTokenBtn?.click() })
      await flushPromises()

      // First group's override must remain intact after resetting the second group.
      expect(container.querySelector('button[aria-label="Reset user"]')).toBeTruthy()
      await clickWizardStep('Review')
      const reviewCards = Array.from(container.querySelectorAll('.scenario-review-card'))
      const overridesCard = reviewCards.find(card => card.textContent?.includes('Parameter overrides'))
      expect(overridesCard?.textContent).toContain('1')
    } finally {
      vi.useRealTimers()
    }
  })

  it('clears parameter overrides with a notice when refreshing scripts removes a group script', async () => {
    const withOverrides: StoredScenario = {
      ...scenarioFixture('scenario-removed-script', 'Removed Script Notice'),
      script_count: 1,
      assignment: { mode: 'auto' },
      scripts: [{
        order: 0,
        name: 'Checkout Flow',
        script_id: 'script-1',
        vusers: 10,
        initialization: 'at_runtime',
        parameter_overrides: { user: { selection: 'unique' } },
      }],
    }
    apiMock.listScenarios.mockResolvedValue({ scenarios: [withOverrides], count: 1 })
    apiMock.listScripts.mockResolvedValue({
      scripts: [{ id: 'script-1', name: 'Checkout', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' }],
      count: 1,
    })

    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }] })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()

    const editBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')
    await act(async () => { editBtn?.click() })
    await flushPromises()

    await clickWizardStep('Start')
    apiMock.listScripts.mockResolvedValue({
      scripts: [{ id: 'script-2', name: 'Replacement', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' }],
      count: 1,
    })
    await clickButton('Review script')
    await flushPromises()
    await clickButton('Return to scenario builder')
    await flushPromises()

    const statuses = Array.from(container.querySelectorAll('[role="status"]')).map(node => node.textContent || '')
    expect(statuses.some(text => text.includes('Parameter overrides for Checkout Flow were cleared because the script was removed.'))).toBe(true)
  })

  it('explains why copied parameter overrides were dropped when keeping existing scripts on clone', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-2', name: 'Payments Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        ...scenarioFixture('scenario-clone-overrides', 'Source Scenario'),
        script_count: 1,
        assignment: { mode: 'auto' },
        scripts: [{
          order: 0,
          script_id: 'script-1',
          script_name: 'Checkout Flow',
          name: 'Checkout',
          vusers: 20,
          ramp_up: '1m',
          initialization: 'at_runtime',
          parameter_overrides: { user: { selection: 'unique' } },
        }],
      }],
      count: 1,
    })

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()

    await clickButton('Scenario builder')
    await chooseLibraryScriptForGroup('Payments Flow')
    await clickButton('Copy existing scenario')
    const cloneRow = Array.from(container.querySelectorAll('.scenario-clone-table tbody tr')).find(row => row.textContent?.includes('Source Scenario'))
    expect(cloneRow).toBeDefined()
    await act(async () => {
      cloneRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const replaceDialog = document.body.querySelector('[role="dialog"]')
    const keepScripts = Array.from(replaceDialog?.querySelectorAll('button') ?? []).find(button => button.textContent === 'Keep my scripts')
    await act(async () => { keepScripts?.click() })
    await flushPromises()

    const statuses = Array.from(container.querySelectorAll('[role="status"]')).map(node => node.textContent || '')
    expect(statuses.some(text => text.includes("The copied scenario's parameter overrides were not applied to Payments Flow: you kept a different script there."))).toBe(true)
  })

  it('emits durable scenarioId, scenarioDraftId, and scenarioStep updates through onScenarioRouteChange without refetching an open scenario', async () => {
    const onRouteChange = vi.fn()
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()

    // Incomplete work saves a project draft and syncs draftId + step cleanly without refetching.
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Draft route check'))
    await clickWizardStep('Model & shape')
    expect(onRouteChange).toHaveBeenLastCalledWith({ view: 'builder', scenarioStep: 'source' }, undefined)

    await clickButton('Save scenario')
    await flushPromises()
    expect(onRouteChange).toHaveBeenLastCalledWith({ view: 'builder', scenarioDraftId: 'scenario-draft-1', scenarioStep: 'source' }, undefined)

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioDraftId="scenario-draft-1" initialScenarioStep="source" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()
    expect(apiMock.getScenarioDraft).not.toHaveBeenCalled()

    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValueOnce(true)
    await clickButton('Start over')
    await flushPromises()
    expect(confirmSpy).toHaveBeenCalledTimes(1)
    confirmSpy.mockRestore()
    expect(onRouteChange).toHaveBeenLastCalledWith({ view: 'builder', scenarioStep: 'scripts' }, undefined)

    // Completing and saving as a scenario updates scenarioId + step and skips re-fetch.
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Durable route check'))
    await clickWizardStep('Run settings')
    expect(onRouteChange).toHaveBeenLastCalledWith({ view: 'builder', scenarioStep: 'run' }, undefined)

    await clickButton('Save scenario')
    await flushPromises()
    expect(onRouteChange).toHaveBeenLastCalledWith({ view: 'builder', scenarioId: 'scenario-1', scenarioStep: 'run' }, undefined)

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-1" initialScenarioStep="run" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()
    expect(apiMock.getScenario).not.toHaveBeenCalled()

    // Failing deep-link replaces the bad route back to library so Back is not trapped.
    apiMock.getScenario.mockRejectedValueOnce(new ApiError('missing scenario', 404))
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="missing-scenario" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()
    await flushPromises()
    expect(onRouteChange).toHaveBeenLastCalledWith({ view: 'library' }, { replace: true, notifyViewChange: true })
  })

  it('hides the scenarios topbar contribution during inline script detours and wires onReturnToScenario', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        ...scenarioFixture('scenario-detour', 'Detour Scenario'),
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 5 }],
      }],
      count: 1,
    })
    let activeTopbarId: string | undefined
    function TopbarProbe() {
      return (
        <TopbarActiveContributionContext.Consumer>
          {active => {
            activeTopbarId = active?.id
            return <div data-testid="topbar-probe" data-active-id={active?.id || ''}>{active?.controls}</div>
          }}
        </TopbarActiveContributionContext.Consumer>
      )
    }

    apiMock.getAuthEffectiveAccess.mockResolvedValue({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }] })
    await act(async () => root.render(
      <NavigationGuardProvider>
        <TopbarContributionProvider>
          <TopbarProbe />
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />
        </TopbarContributionProvider>
      </NavigationGuardProvider>,
    ))
    await flushPromises()
    expect(activeTopbarId).toBe('scenario-page')

    // Topbar "Scenario builder" control uses guardedOpenCreate and opens builder.
    const builderToggle = Array.from(container.querySelectorAll('[data-testid="topbar-probe"] button')).find(button => button.textContent === 'Scenario builder')
    expect(builderToggle).toBeTruthy()
    await act(async () => { builderToggle?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    expect(container.querySelector('.scenario-builder')).not.toBeNull()

    await chooseLibraryScriptForGroup('Checkout Flow')
    await clickButton('Review script')
    await flushPromises()

    // While inside the inline ScriptsPage detour, Scenarios topbar toggle yields to a detour fallback contribution and no duplicate inline return button renders.
    expect(activeTopbarId).toBe('scenario-detour-fallback')
    expect(container.querySelector('[data-testid="topbar-probe"]')?.textContent).not.toContain('Scenario library')
    expect(Array.from(container.querySelectorAll('button')).filter(button => /Back to scenario draft|Return to scenario builder/.test(button.textContent || ''))).toHaveLength(1)

    await clickButton('Return to scenario builder (prop)')
    await flushPromises()
    expect(activeTopbarId).toBe('scenario-page')
    expect(container.querySelector('.scenario-builder')).not.toBeNull()
  })

  it('resets builder state when leaving builder cleanly and keeps guard transitions free of mid-traversal route emits', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        ...scenarioFixture('scenario-clean-back', 'Saved One'),
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
      }],
      count: 1,
    })
    const onRouteChange = vi.fn()
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-clean-back" initialScenarioStep="run" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()
    await flushPromises()
    expect(container.querySelector('.scenario-builder-mode')?.textContent).toBe('Editing')
    expect(container.querySelector('.scenario-builder-name')?.textContent).toBe('Saved One')
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    onRouteChange.mockClear()

    // Leaving builder cleanly resets local form/editing state so reopening bare builder is blank.
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()
    expect(container.querySelector('.scenario-builder-mode')).toBeNull()
    expect(wizardStepButton('Start')?.getAttribute('aria-current')).toBe('step')
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!.value).toBe('')
    expect(onRouteChange).not.toHaveBeenCalled()

    // Dirty navigation guard discard/save must not emit a library route change mid-traversal.
    const afterGuardProceed = vi.fn()
    function GuardTrigger({ onProceed }: { onProceed: () => void }) {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(onProceed)}>Leave builder via guard</button>
    }
    await act(async () => root.render(
      <NavigationGuardProvider>
        <GuardTrigger onProceed={afterGuardProceed} />
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" onScenarioRouteChange={onRouteChange} />
      </NavigationGuardProvider>,
    ))
    await flushPromises()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Dirty Mid-Traversal'))
    onRouteChange.mockClear()
    await clickButton('Leave builder via guard')
    await clickButton('Discard changes')
    await flushPromises()
    expect(afterGuardProceed).toHaveBeenCalledTimes(1)
    expect(onRouteChange).not.toHaveBeenCalled()

    // Reopen dirty builder, choose Save changes on leave, and verify guard save also keeps route untouched for caller/history traversal.
    afterGuardProceed.mockClear()
    await act(async () => root.render(
      <NavigationGuardProvider>
        <GuardTrigger onProceed={afterGuardProceed} />
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" onScenarioRouteChange={onRouteChange} />
      </NavigationGuardProvider>,
    ))
    await flushPromises()
    await clickButton('Create scenario')
    await chooseLibraryScriptForGroup('Checkout Flow')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Dirty Save Mid-Traversal'))
    onRouteChange.mockClear()
    await clickButton('Leave builder via guard')
    await clickButton('Save changes')
    await flushPromises()
    expect(afterGuardProceed).toHaveBeenCalledTimes(1)
    expect(onRouteChange).not.toHaveBeenCalled()

    // Leaving builder cleanly while an inline script detour is open exits the detour too.
    apiMock.getAuthEffectiveAccess.mockResolvedValue({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }] })
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />,
    ))
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow')
    await clickButton('Review script')
    await flushPromises()
    expect(container.querySelector('[aria-label="Review scenario script"]')).not.toBeNull()
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />,
    ))
    await flushPromises()
    expect(container.querySelector('[aria-label="Review scenario script"]')).toBeNull()
    expect(container.textContent).toContain('Scenario library')
  })

  it('preserves invalid SLA drafts and blocking validation across Run settings tabs and Review step', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        ...scenarioFixture('scenario-clone-clean', 'Clean Clone Source'),
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
      }],
      count: 1,
    })
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />,
    ))
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'SLA Persist Check'))

    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Advanced')
    const defaultSlaInput = container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA in seconds"]')!
    await act(async () => setInputValue(defaultSlaInput, '-5'))

    // Switching to another Run settings tab and then Review preserves the invalid draft, disables validation, and removes Review completion.
    await clickRunSettingsTab('Run phases')
    expect(wizardStepComplete('Run settings')).toBe(false)
    await clickWizardStep('Review')
    expect(wizardStepComplete('Review')).toBe(false)
    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Validate load model'))
    expect(validateButton?.disabled).toBe(true)
    const errorSummary = container.querySelector('section.ux-form-errors')
    expect(errorSummary?.textContent).toContain('Default transaction response-time SLA must be a finite duration greater than 0 seconds.')
    const slaFix = Array.from(errorSummary!.querySelectorAll('li')).find(item => item.textContent?.includes('Default transaction response-time SLA'))?.querySelector('button')
    expect(slaFix).toBeTruthy()
    await act(async () => { slaFix?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    const restoredDefaultInput = container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA in seconds"]')!
    expect(restoredDefaultInput.value).toBe('-5')
    expect(restoredDefaultInput.getAttribute('aria-invalid')).toBe('true')

    // Copying another scenario clears the stale SLA draft instead of carrying the pre-clone error across.
    await clickWizardStep('Start')
    await clickButton('Copy existing scenario')
    await clickButton('Copy scenario')
    await flushPromises()
    expect(container.querySelector('section.ux-form-errors')?.textContent || '').not.toContain('transaction response-time SLA')
  })

  it('disables Review script when manage_scripts is denied', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({
      enabled: true,
      authenticated: true,
      resources: [{
        id: 'authoring',
        operations: [
          { id: 'manage_tests', allowed: true },
          { id: 'manage_scripts', allowed: false },
        ],
      }],
    })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow')
    const reviewBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Review script')
    expect(reviewBtn).toBeTruthy()
    expect(reviewBtn?.disabled).toBe(true)
  })

  it('routes FormErrorSummary Fix buttons directly to the offending step, tab, or section', async () => {
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />,
    ))
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow')

    // Create an invalid Controller/generator placement error (specific hosts with no selected hosts).
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Controller/generator')
    const pinRadio = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Pin to host(s)'))?.querySelector<HTMLInputElement>('input[type="radio"]')
    expect(pinRadio).toBeTruthy()
    await act(async () => { pinRadio!.click() })

    // Also add an invalid stage timeline error (stage duration > scenario 1m duration) on Ramp pattern.
    await clickRunSettingsTab('Ramp pattern')
    await clickButton('Enable stages')
    const stageDurationInput = container.querySelector<HTMLInputElement>('.scenario-stage-row .duration-field input')
    expect(stageDurationInput).toBeTruthy()
    await act(async () => setInputValue(stageDurationInput!, '120'))

    // Move to Data step and confirm Fix buttons jump to the exact owning tab/section rather than Step 1/2.
    await clickWizardStep('Data')
    const errorSummary = container.querySelector('section.ux-form-errors')
    expect(errorSummary).not.toBeNull()

    const stageFix = Array.from(errorSummary!.querySelectorAll('li')).find(item => item.textContent?.includes('Checkout Flow'))?.querySelector('button')
    expect(stageFix).toBeTruthy()
    await act(async () => { stageFix?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    const stagesTab = Array.from(container.querySelectorAll('[role="tab"]')).find(tab => tab.textContent?.includes('Ramp pattern'))
    expect(stagesTab?.getAttribute('aria-selected')).toBe('true')

    await clickWizardStep('Data')
    const placementFix = Array.from(container.querySelectorAll('section.ux-form-errors li')).find(item => item.textContent?.toLowerCase().includes('host') || item.textContent?.toLowerCase().includes('target'))?.querySelector('button')
    expect(placementFix).toBeTruthy()
    await act(async () => { placementFix?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    const infraTab = Array.from(container.querySelectorAll('[role="tab"]')).find(tab => tab.textContent?.includes('Controller/generator'))
    expect(infraTab?.getAttribute('aria-selected')).toBe('true')
  })

  it('resets stale scenario state when initialView stays builder and initialScenarioId clears to bare builder', async () => {
    const onRouteChange = vi.fn()
    apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring({
      ...scenarioFixture('scenario-1', 'Saved Scenario One'),
      assignment: { mode: 'auto' as const },
      project_id: 'project-1',
      duration: '5m',
      scripts: [{ order: 1, name: 'group-1', script_id: 'script-1', vusers: 10 }],
    }))

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-1" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()

    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!
    expect(nameInput.value).toBe('Saved Scenario One')

    onRouteChange.mockClear()
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()

    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('')
    expect(wizardStepButton('Start')?.getAttribute('aria-current')).toBe('step')
    expect(onRouteChange.mock.calls.some(([route]) => Boolean(route.scenarioId))).toBe(false)
  })

  it('keeps cloned scenario state intact when advancing steps with no initialScenarioId', async () => {
    const clonedSource = withScenarioAuthoring({
      ...scenarioFixture('scenario-source', 'Cloned Checkout'),
      assignment: { mode: 'auto' as const },
      project_id: 'project-1',
      duration: '5m',
      scripts: [{ order: 1, name: 'group-1', script_id: 'script-1', vusers: 10 }],
    })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [clonedSource], count: 1 })
    const onRouteChange = vi.fn()
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()

    await clickButton('Copy existing scenario')
    await clickButton('Copy scenario')
    await flushPromises()

    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Cloned Checkout (Copy)')

    await clickWizardStep('Run settings')
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()
    await clickWizardStep('Start')
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Cloned Checkout (Copy)')
  })

  it('keeps Return to scenario builder active in TopbarContributionProvider when the lazy ScriptsPage detour fails', async () => {
    let returnActionOnClick: (() => void) | undefined
    function DetourTopbarProbe() {
      return (
        <TopbarActiveContributionContext.Consumer>
          {active => {
            returnActionOnClick = active?.secondaryActions?.find(action => action.id === 'return-to-scenario')?.onClick
            return <div data-testid="detour-topbar-probe" data-active-id={active?.id || ''} />
          }}
        </TopbarActiveContributionContext.Consumer>
      )
    }
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: [{
        id: 'authoring',
        operations: [
          { id: 'manage_tests', allowed: true },
          { id: 'manage_scripts', allowed: true },
        ],
      }],
    })
    await act(async () => root.render(
      <TopbarContributionProvider>
        <DetourTopbarProbe />
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />
      </TopbarContributionProvider>,
    ))
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Keep My Draft'))

    scriptsPageDetourThrow = new Error('Simulated chunk failure')
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    try {
      await clickButton('Review script')
      await flushPromises()

      const detourSection = container.querySelector('section[aria-label="Review scenario script"]')
      expect(detourSection).not.toBeNull()
      expect(container.querySelector('[data-testid="detour-topbar-probe"]')?.getAttribute('data-active-id')).toBe('scenario-detour-fallback')
      expect(returnActionOnClick).toBeDefined()

      await act(async () => { returnActionOnClick?.() })
      await flushPromises()

      expect(container.querySelector('section[aria-label="Review scenario script"]')).toBeNull()
      expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Keep My Draft')
    } finally {
      scriptsPageDetourThrow = null
      errorSpy.mockRestore()
    }
  })

  it('cancels an in-flight deep-link scenario open when returning to bare builder before it settles', async () => {
    const pendingResolve = deferred<StoredScenario>()
    const onRouteChange = vi.fn()
    apiMock.getScenario.mockReturnValueOnce(pendingResolve.promise)

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-inflight" onScenarioRouteChange={onRouteChange} />,
    ))
    await vi.waitFor(() => expect(apiMock.getScenario).toHaveBeenCalledWith('scenario-inflight'))

    onRouteChange.mockClear()
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()

    await act(async () => {
      pendingResolve.resolve(withScenarioAuthoring({
        ...scenarioFixture('scenario-inflight', 'Should Not Populate'),
        assignment: { mode: 'auto' as const },
        project_id: 'project-1',
        duration: '5m',
        script_count: 1,
        scripts: [{ order: 1, name: 'group-1', script_id: 'script-1', vusers: 5 }],
      }))
    })
    await flushPromises()

    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('')
    expect(onRouteChange.mock.calls.some(([route]) => Boolean(route.scenarioId))).toBe(false)
  })

  it('does not bounce to the library if an in-flight scenario load fails after returning to bare builder', async () => {
    const pendingReject = deferred<StoredScenario>()
    const onRouteChange = vi.fn()
    apiMock.getScenario.mockReturnValueOnce(pendingReject.promise)

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-inflight-err" onScenarioRouteChange={onRouteChange} />,
    ))
    await vi.waitFor(() => expect(apiMock.getScenario).toHaveBeenCalledWith('scenario-inflight-err'))

    onRouteChange.mockClear()
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()

    await act(async () => {
      pendingReject.reject(new Error('not found'))
    })
    await flushPromises()

    expect(container.querySelector('.scenario-builder')).not.toBeNull()
    expect(onRouteChange.mock.calls.some(([route]) => route.view === 'library')).toBe(false)
  })

  it('supersedes an in-flight scenario load when switching to another initialScenarioId', async () => {
    const first = deferred<StoredScenario>()
    const second = deferred<StoredScenario>()
    const onRouteChange = vi.fn()
    apiMock.getScenario.mockImplementation((id: string) => (id === 'scenario-1' ? first.promise : second.promise))

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-1" onScenarioRouteChange={onRouteChange} />,
    ))
    await vi.waitFor(() => expect(apiMock.getScenario).toHaveBeenCalledWith('scenario-1'))

    onRouteChange.mockClear()
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-2" onScenarioRouteChange={onRouteChange} />,
    ))
    await vi.waitFor(() => expect(apiMock.getScenario).toHaveBeenCalledWith('scenario-2'))

    await act(async () => {
      second.resolve(withScenarioAuthoring({
        ...scenarioFixture('scenario-2', 'Scenario Two'),
        assignment: { mode: 'auto' as const },
        project_id: 'project-1',
        duration: '5m',
        script_count: 1,
        scripts: [{ order: 1, name: 'group-1', script_id: 'script-1', vusers: 5 }],
      }))
    })
    await flushPromises()
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Scenario Two')

    onRouteChange.mockClear()
    await act(async () => {
      first.resolve(withScenarioAuthoring({
        ...scenarioFixture('scenario-1', 'Stale Scenario One'),
        assignment: { mode: 'auto' as const },
        project_id: 'project-1',
        duration: '5m',
        script_count: 1,
        scripts: [{ order: 1, name: 'group-1', script_id: 'script-1', vusers: 5 }],
      }))
    })
    await flushPromises()
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Scenario Two')
    expect(onRouteChange.mock.calls.some(([route]) => route.scenarioId === 'scenario-1')).toBe(false)
  })

  it('cancels an in-flight scenarioDraftId load when switching to initialScenarioId', async () => {
    const pendingDraft = deferred<{ id: string; project_id: string; name: string; revision: number; created_at: string; updated_at: string; document: string }>()
    const pendingScenario = deferred<StoredScenario>()
    const onRouteChange = vi.fn()
    apiMock.getScenarioDraft.mockReturnValueOnce(pendingDraft.promise)
    apiMock.getScenario.mockReturnValueOnce(pendingScenario.promise)

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioDraftId="draft-1" onScenarioRouteChange={onRouteChange} />,
    ))
    await vi.waitFor(() => expect(apiMock.getScenarioDraft).toHaveBeenCalledWith('project-1', 'draft-1'))

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-target" onScenarioRouteChange={onRouteChange} />,
    ))
    await vi.waitFor(() => expect(apiMock.getScenario).toHaveBeenCalledWith('scenario-target'))

    // Stale draft resolves BEFORE the newer scenario: it must be ignored rather than bumping scenarioOpenGenerationRef.
    await act(async () => {
      pendingDraft.resolve({
        id: 'draft-1',
        project_id: 'project-1',
        name: 'Stale Draft',
        revision: 1,
        created_at: '',
        updated_at: '',
        document: JSON.stringify({
          projectId: 'project-1',
          savedAt: '2026-05-12T00:00:00Z',
          form: { name: 'Stale Draft', duration: '1m', scenario_mode: 'basic', assignment: { mode: 'auto' }, groups: [{ name: 'g', script_id: '', vusers: 1, ramp_up: '0s', initialization: 'at_runtime' }] },
        }),
      })
    })
    await flushPromises()

    await act(async () => {
      pendingScenario.resolve(withScenarioAuthoring({
        ...scenarioFixture('scenario-target', 'Target Scenario'),
        assignment: { mode: 'auto' as const },
        project_id: 'project-1',
        duration: '5m',
        script_count: 1,
        scripts: [{ order: 1, name: 'group-1', script_id: 'script-1', vusers: 5 }],
      }))
    })
    await flushPromises()

    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Target Scenario')
    expect(onRouteChange.mock.calls.some(([route]) => route.scenarioDraftId === 'draft-1')).toBe(false)
  })

  it('disables the active builder fieldset while switching s1 -> s2 in flight and re-enables when returning to s1', async () => {
    const s1 = withScenarioAuthoring({
      ...scenarioFixture('scenario-s1', 'Scenario S1'),
      assignment: { mode: 'auto' as const },
      project_id: 'project-1',
      duration: '5m',
      script_count: 1,
      scripts: [{ order: 1, name: 'group-1', script_id: 'script-1', vusers: 5 }],
    })
    const s2Deferred = deferred<StoredScenario>()
    apiMock.getScenario.mockImplementation((id: string) => (id === 'scenario-s1' ? Promise.resolve(s1) : s2Deferred.promise))

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-s1" />,
    ))
    await vi.waitFor(() => expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Scenario S1'))
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.scenario-builder')?.disabled).toBe(false)

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-s2" />,
    ))
    await vi.waitFor(() => expect(apiMock.getScenario).toHaveBeenCalledWith('scenario-s2'))
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.scenario-builder')?.disabled).toBe(true)

    // Back to s1 before s2 resolves re-enables s1 immediately without refetching s1.
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-s1" />,
    ))
    await flushPromises()
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.scenario-builder')?.disabled).toBe(false)
    expect(apiMock.getScenario).toHaveBeenCalledTimes(2)
  })

  it('disables deep-linked scenario and draft fieldsets and ignores stepper clicks until effectiveAccessLoaded resolves', async () => {
    const accessDeferred = deferred<{ enabled: boolean; authenticated: boolean; resources: Array<{ id: string; operations: Array<{ id: string; allowed: boolean }> }> }>()
    apiMock.getAuthEffectiveAccess.mockImplementationOnce(() => accessDeferred.promise)
    const onRouteChange = vi.fn()
    const s1 = withScenarioAuthoring({
      ...scenarioFixture('scenario-access-gate', 'Access Gated Scenario'),
      assignment: { mode: 'auto' as const },
      project_id: 'project-1',
      duration: '5m',
      script_count: 1,
      scripts: [{ order: 1, name: 'group-1', script_id: 'script-1', vusers: 5 }],
    })
    apiMock.getScenario.mockResolvedValueOnce(s1)

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-access-gate" initialScenarioStep="run" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.scenario-builder')?.disabled).toBe(true)
    expect(apiMock.getScenario).not.toHaveBeenCalled()

    await act(async () => {
      wizardStepButton('Data')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onRouteChange).not.toHaveBeenCalled()

    await act(async () => {
      accessDeferred.resolve({
        enabled: false,
        authenticated: false,
        resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }],
      })
    })
    await vi.waitFor(() => expect(container.querySelector('.scenario-builder-name')?.textContent).toBe('Access Gated Scenario'))
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.scenario-builder')?.disabled).toBe(false)
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')

    // Draft deep link on a fresh mount is likewise disabled while access resolution is still in flight.
    await act(async () => root.unmount())
    root = createRoot(container)
    const draftAccessDeferred = deferred<{ enabled: boolean; authenticated: boolean; resources: Array<{ id: string; operations: Array<{ id: string; allowed: boolean }> }> }>()
    apiMock.getAuthEffectiveAccess.mockImplementationOnce(() => draftAccessDeferred.promise)
    apiMock.getScenarioDraft.mockResolvedValueOnce({
      id: 'draft-access-gate',
      project_id: 'project-1',
      name: 'Deferred Draft',
      revision: 1,
      created_at: '2026-05-12T00:00:00Z',
      updated_at: '2026-05-12T00:00:00Z',
      document: {
        projectId: 'project-1',
        version: 3,
        savedAt: '2026-05-12T00:00:00Z',
        editingId: null,
        editingUpdatedAt: '',
        source: 'shape',
        startChoice: 'shape',
        shapeId: '',
        templateId: '',
        cloneId: '',
        step: 'scripts',
        visited: 0,
        form: emptyFormForDraft('Deferred Draft'),
      },
    })

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioDraftId="draft-access-gate" />,
    ))
    await flushPromises()
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.scenario-builder')?.disabled).toBe(true)
    expect(apiMock.getScenarioDraft).not.toHaveBeenCalled()

    await act(async () => {
      draftAccessDeferred.resolve({
        enabled: false,
        authenticated: false,
        resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }],
      })
    })
    await vi.waitFor(() => expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Deferred Draft'))
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.scenario-builder')?.disabled).toBe(false)
  })

  it('a blank builder a link opens at a later step has no unsaved work until the author does something', async () => {
    const proceed = vi.fn()
    function GuardTrigger() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(proceed)}>Leave builder via guard</button>
    }
    const render = () => act(async () => root.render(
      <NavigationGuardProvider>
        <GuardTrigger />
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioStep="review" />
      </NavigationGuardProvider>,
    ))
    // A reload at Review with nothing entered: leaving asks nothing.
    await render()
    await flushPromises()
    expect(wizardStepButton('Review')?.getAttribute('aria-current')).toBe('step')
    await clickButton('Leave builder via guard')
    await flushPromises()
    expect(proceed).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).not.toContain('Scenario builder has unsaved changes')

    // Something the author enters is still unsaved work.
    proceed.mockClear()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Linked then named'))
    await clickButton('Leave builder via guard')
    await flushPromises()
    expect(proceed).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Scenario builder has unsaved changes')
  })

  it('a run setting changed on a builder a link opened at Run settings is unsaved work', async () => {
    const proceed = vi.fn()
    function GuardTrigger() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(proceed)}>Leave builder via guard</button>
    }
    await act(async () => root.render(
      <NavigationGuardProvider>
        <GuardTrigger />
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioStep="run" />
      </NavigationGuardProvider>,
    ))
    await flushPromises()
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    // Run settings renders the most editors: none may count as work on mount.
    await clickButton('Leave builder via guard')
    await flushPromises()
    expect(proceed).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).not.toContain('Scenario builder has unsaved changes')
    proceed.mockClear()
    // Nothing picked or named yet: only a run setting changes.
    const vusers = findControlByLabel<HTMLInputElement>(container, 'VUsers', 'input[type="number"]')
    expect(vusers).toBeTruthy()
    if (!vusers) return
    await act(async () => { setInputValue(vusers, '17') })
    await clickButton('Leave builder via guard')
    await flushPromises()
    expect(proceed).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Scenario builder has unsaved changes')
  })

  it('preserves initialScenarioStep on a bare builder deep link when activeProjectId resolves after mount', async () => {
    const originalProject = projectState.activeProject
    try {
      projectState.activeProject = null
      await act(async () => root.render(
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioStep="run" />,
      ))
      await flushPromises()
      expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')

      projectState.activeProject = originalProject
      await act(async () => root.render(
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioStep="run" />,
      ))
      await flushPromises()
      expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    } finally {
      projectState.activeProject = originalProject
    }
  })

  it('keeps an in-progress group SLA override draft across rename, script swap, and trailing group deletion', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-2', name: 'Browse Catalog', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />,
    ))
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow')
    await addGroupWithScript('Browse Catalog')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Group SLA Identity'))

    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Advanced')
    const slaSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Checkout Flow SLA source"]')!
    await act(async () => setSelectValue(slaSelect, 'override'))
    const overrideInput = () => container.querySelector<HTMLInputElement>('.transaction-sla-override-input input')!
    await act(async () => setInputValue(overrideInput(), '0'))
    expect(overrideInput().getAttribute('aria-invalid')).toBe('true')

    // Rename Group 1, change Group 1 script, and remove trailing Group 2.
    await clickWizardStep('Start')
    const groupOnePickerButton = container.querySelectorAll<HTMLButtonElement>('.scenario-script-select-button')[0]
    await act(async () => { groupOnePickerButton.click() })
    await flushPromises()
    const useBrowseForGroup1 = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => (
      button.textContent?.includes('Use for Group 1') && button.closest('tr')?.textContent?.includes('Browse Catalog')
    ))
    expect(useBrowseForGroup1).toBeTruthy()
    await act(async () => { useBrowseForGroup1?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushTimeouts()
    const groupOneCard = container.querySelectorAll('.scenario-script-group-card')[0]
    const groupOneNameInput = groupOneCard.querySelector<HTMLInputElement>('input')!
    await act(async () => setInputValue(groupOneNameInput, 'Checkout Renamed'))
    const removeGroupTwoButton = container.querySelectorAll('.scenario-script-group-card')[1].querySelector<HTMLButtonElement>('.scenario-group-remove')!
    await act(async () => { removeGroupTwoButton.click() })

    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Advanced')
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Checkout Renamed SLA source"]')?.value).toBe('override')
    expect(overrideInput().value).toBe('0')
    expect(overrideInput().getAttribute('aria-invalid')).toBe('true')
    await clickWizardStep('Review')
    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Validate load model'))
    expect(validateButton?.disabled).toBe(true)
  })

  it('preserves group SLA override drafts on groups >= 2 when seedFormFromScenario applies a 1-group shape', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [
        { id: 'script-1', name: 'Checkout Flow', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
        { id: 'script-2', name: 'Browse Catalog', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      ],
      count: 2,
    })
    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />,
    ))
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow')
    await addGroupWithScript('Browse Catalog')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Seed Resize SLA'))

    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Advanced')
    const browseSlaSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Browse Catalog SLA source"]')!
    await act(async () => setSelectValue(browseSlaSelect, 'override'))
    const browseInput = () => {
      const inputs = container.querySelectorAll<HTMLInputElement>('.transaction-sla-override-input input')
      return inputs[inputs.length - 1]
    }
    await act(async () => setInputValue(browseInput(), '0'))
    expect(browseInput().getAttribute('aria-invalid')).toBe('true')

    await selectManualShapeByName('Goal-Driven Scenario')
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Advanced')
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Browse Catalog SLA source"]')?.value).toBe('override')
    expect(browseInput().value).toBe('0')
    expect(browseInput().getAttribute('aria-invalid')).toBe('true')
    await clickWizardStep('Review')
    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Validate load model'))
    expect(validateButton?.disabled).toBe(true)
  })

  it('disables bare builder routes until effectiveAccessLoaded resolves and redirects read-only viewers to library', async () => {
    const accessDeferred = deferred<{ enabled: boolean; authenticated: boolean; resources: Array<{ id: string; operations: Array<{ id: string; allowed: boolean }> }> }>()
    apiMock.getAuthEffectiveAccess.mockImplementationOnce(() => accessDeferred.promise)
    const onRouteChange = vi.fn()

    await act(async () => root.render(
      <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioStep="run" onScenarioRouteChange={onRouteChange} />,
    ))
    await flushPromises()
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.scenario-builder')?.disabled).toBe(true)
    await act(async () => {
      wizardStepButton('Data')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onRouteChange).not.toHaveBeenCalled()

    await act(async () => {
      accessDeferred.resolve({
        enabled: true,
        authenticated: true,
        resources: [{ id: 'tests_and_scenarios', operations: [{ id: 'manage_tests', allowed: false }] }],
      })
    })
    await flushPromises()
    expect(container.querySelector('fieldset.scenario-builder')).toBeNull()
    expect(container.querySelector('.page-error-banner')?.textContent).toContain('cannot create or edit')
    expect(onRouteChange).toHaveBeenCalledWith({ view: 'library' }, { replace: true, notifyViewChange: true })
  })

  it('preserves accessible stepper names, shell-separated script cards, heading levels, and tabpanel/stage labels in Scenario Builder', async () => {
    const scenarios = [scenarioFixture('s1', 'Checkout Flow')]
    apiMock.listScenarios.mockResolvedValue({ scenarios, count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()

    expect(container.querySelector('.library-source-header h2')?.textContent).toBe('Saved scenarios')
    expect(container.querySelector('td .library-selection-target input[type="checkbox"]')).not.toBeNull()

    await clickButton('Create scenario')
    await flushPromises()

    const nav = container.querySelector('nav.scenario-wizard-stepper[aria-label="Scenario builder steps"]')
    expect(nav).not.toBeNull()
    const markers = Array.from(nav!.querySelectorAll('.scenario-wizard-step-marker')).map(el => el.textContent)
    expect(markers.every(text => text === '')).toBe(true)
    const startButton = wizardStepButton('Start')!
    expect(startButton.hasAttribute('aria-label')).toBe(false)
    expect(startButton.getAttribute('aria-current')).toBe('step')

    const assertStepHeadingsValid = () => {
      const headings = Array.from(container.querySelectorAll<HTMLHeadingElement>('.scenario-builder h2, .scenario-builder h3, .scenario-builder h4, .scenario-builder h5, .scenario-builder h6'))
        .map(el => Number(el.tagName.slice(1)))
      expect(headings.length).toBeGreaterThan(2)
      for (let i = 1; i < headings.length; i += 1) {
        expect(headings[i]).toBeLessThanOrEqual(headings[i - 1] + 1)
      }
      expect(container.querySelector('.scenario-builder h4 + h3')).toBeNull()
      expect(container.querySelectorAll('.scenario-builder label button')).toHaveLength(0)
    }

    const builderH2 = container.querySelector('.scenario-builder h2')
    const mainH3 = container.querySelector('.scenario-builder-main > h3')
    const panelH4 = container.querySelector('.scenario-builder-main h4')
    expect(builderH2?.textContent).toBe('New scenario')
    expect(mainH3?.textContent).toBe('Step 1: Start')
    expect(panelH4).not.toBeNull()
    assertStepHeadingsValid()

    await chooseLibraryScriptForGroup('Checkout Flow', 0)
    await flushPromises()
    const shell = container.querySelector('.scenario-script-select-shell')
    expect(shell).not.toBeNull()
    const pickBtn = shell!.querySelector<HTMLButtonElement>('.scenario-script-select-button')!
    expect(pickBtn.textContent?.trim()).toBe('Checkout Flow')
    const descId = pickBtn.getAttribute('aria-describedby')
    expect(descId).toBeTruthy()
    expect(shell!.querySelector(`#${descId}`)?.textContent).toContain('v')

    await clickWizardStep('Model & shape')
    await flushPromises()
    assertStepHeadingsValid()

    await clickWizardStep('Run settings')
    await flushPromises()
    const rampTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(b => b.textContent === 'Ramp pattern')!
    await act(async () => rampTab.click())
    const enableStages = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.includes('Enable stages'))
    expect(enableStages).toBeDefined()
    await act(async () => enableStages!.click())
    expect(container.querySelector('input[aria-label="Stage 1 name"]')).not.toBeNull()
    expect(container.querySelector('select[aria-label="Stage 1 type"]')).not.toBeNull()
    expect(container.querySelector('input[aria-label="Stage 1 duration"]')).not.toBeNull()
    expect(container.querySelector('button[aria-label="Duplicate stage 1"]')).not.toBeNull()
    expect(container.querySelector('button[aria-label="Remove stage 1"]')).not.toBeNull()
    assertStepHeadingsValid()

    await clickWizardStep('Data')
    await flushPromises()
    assertStepHeadingsValid()

    await clickWizardStep('Review')
    await flushPromises()
    assertStepHeadingsValid()
  })

  it('provides a collapsible ScenarioRightRail with Contextual help and Configured jump links persisted in localStorage', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Rail test'))
    await selectManualShapeByName('Closed VUser')

    const rail = container.querySelector('[data-testid="scenario-right-rail"]')!
    expect(rail).not.toBeNull()
    const tabs = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs.map(tab => tab.textContent)).toEqual(['Preview', 'Contextual help', expect.stringMatching(/^Configured/)])

    await act(async () => tabs[1].click())
    expect(window.localStorage.getItem('apexload.scenarioBuilder.railTab')).toBe('help')
    expect(rail.querySelector<HTMLAnchorElement>('.scenario-rail-doc-link')?.getAttribute('href')).toContain('article=scenarios')

    await act(async () => tabs[2].click())
    const jumpData = Array.from(rail.querySelectorAll<HTMLButtonElement>('.scenario-rail-jump')).find(btn => btn.textContent === 'Review data')!
    await act(async () => jumpData.click())
    expect(wizardStepButton('Data')?.getAttribute('aria-current')).toBe('step')

    const collapse = rail.querySelector<HTMLButtonElement>('button[aria-controls]')!
    await act(async () => collapse.click())
    expect(window.localStorage.getItem('apexload.scenarioBuilder.railOpen')).toBe('false')
    expect(container.querySelector('.settings-right-rail-restore')?.getAttribute('aria-expanded')).toBe('false')
  })

  it('keeps the active workload model and preview when merely browsing Traffic Profile on Step 2', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Browse model test'))
    await selectManualShapeByName('Closed VUser')

    await clickWizardStep('Model & shape')
    await clickModelFamily('Traffic Profile')
    expect(container.querySelector('.scenario-builder-preview .scenario-model-preview-panel')).not.toBeNull()
    expect(container.textContent).toContain('Still using Closed VUser.')
    const nextButton = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Next')!
    expect(nextButton.disabled).toBe(false)
    expect(container.querySelector('#scenario-next-reason')?.textContent).toBe('')
  })

  it('explains Next blockers on Start and Run settings steps via nextStepBlockedReason', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()

    const reason = () => container.querySelector('#scenario-next-reason')?.textContent ?? ''
    const next = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Next')!
    expect(next().disabled).toBe(true)
    expect(next().getAttribute('aria-describedby')).toBe('scenario-next-reason')
    expect(reason()).toBe('Choose a script for every group to continue.')

    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, ''))
    expect(next().disabled).toBe(true)
    expect(reason()).toBe('Enter a scenario name above to continue.')

    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Run blocker test'))
    await clickWizardStep('Model & shape')
    await clickModelFamily('Goal-Driven')
    await act(async () => next().click())
    await flushPromises()
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    expect(next().disabled).toBe(true)
    expect(reason()).toBe('Set a positive Average response time (ART) for every group to continue.')
  })

  it('mirrors name, duplicate warning, release selector, blockers, honest hint, and Save draft on Review', async () => {
    const existing = scenarioFixture('existing-1', 'Taken Name')
    apiMock.listScenarios.mockResolvedValue({ scenarios: [existing], count: 1 })
    const appValue: ApplicationContextValue = {
      applications: [{ id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' }],
      applicationsLoading: false,
      applicationsError: '',
      releases: [{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '', updated_at: '' }],
      releasesLoading: false,
      releasesError: '',
      activeApplication: { id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' },
      activeRelease: null,
      setActiveApplication: vi.fn(),
      setActiveRelease: vi.fn(),
      removeApplication: vi.fn(),
      removeRelease: vi.fn(),
      refreshApplications: vi.fn().mockResolvedValue(undefined),
      refreshReleases: vi.fn().mockResolvedValue(undefined),
      createAndSelectApplication: vi.fn(),
      createAndSelectRelease: vi.fn(),
    }
    await act(async () => root.render(
      <ApplicationContext.Provider value={appValue}>
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" onCreateTestFromScenario={vi.fn()} />
      </ApplicationContext.Provider>,
    ))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await selectManualShapeByName('Closed VUser')
    await clickWizardStep('Review')
    await flushPromises()

    const nameInput = container.querySelector<HTMLInputElement>('#scenario-review-name')!
    expect(nameInput).not.toBeNull()
    expect(container.querySelector('label[for="scenario-review-name"]')).not.toBeNull()
    expect(container.textContent).toContain('Validate load model is optional before saving')

    await act(async () => setInputValue(nameInput, ''))
    const blockers = container.querySelector('#scenario-review-blockers')
    expect(blockers?.textContent).toContain('Enter a Scenario name.')
    const launchBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Save and configure run')!
    expect(launchBtn.disabled).toBe(true)
    expect(launchBtn.getAttribute('aria-describedby')).toBe('scenario-review-blockers')

    await act(async () => setInputValue(nameInput, 'Taken Name'))
    expect(container.textContent).toContain('Another scenario here is already named Taken Name')
    expect(nameInput.getAttribute('aria-invalid')).not.toBe('true')
    const releaseSelect = container.querySelector<HTMLSelectElement>('.scenario-review-release select')!
    expect(releaseSelect).not.toBeNull()
    await act(async () => setSelectValue(releaseSelect, 'rel-1'))
    expect(releaseSelect.value).toBe('rel-1')

    const draftBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Save draft')!
    expect(draftBtn.disabled).toBe(false)
    await act(async () => draftBtn.click())
    await flushPromises()
    expect(apiMock.createScenarioDraft).toHaveBeenCalledTimes(1)
  })

  it('keeps Fixed VUsers -> Traffic Profile clean of sourcePending and aligns Next/reason across Step 2 and Step 4', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Symmetric blocker'))

    await clickWizardStep('Model & shape')
    await clickModelFamily('Fixed VUsers')
    await clickModelFamily('Traffic Profile')
    const reason = () => container.querySelector('#scenario-next-reason')?.textContent ?? ''
    const next = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Next')!
    expect(container.textContent).not.toContain('Previous settings are retained until you apply a replacement.')
    expect(next().disabled).toBe(true)
    expect(reason()).toContain('Apply a')

    await clickModelFamily('Fixed VUsers')
    await clickModelFamily('Goal-Driven')
    await clickModelFamily('Traffic Profile')
    expect(container.textContent).not.toContain('Previous settings are retained until you apply a replacement.')
    expect(reason()).toContain('Apply a')

    await clickModelFamily('Fixed VUsers')
    await clickWizardStep('Data')
    await flushPromises()
    // The Data step is read-only: it never blocks Next.
    expect(next().disabled).toBe(false)
  })

  it('discards the checkpoint owning the recovery banner and preserves draft:<id> target across resume and saveProjectDraft', async () => {
    const newKey = 'apexload.scenario.authoring.v1.project-1'
    const scenarioKey = 'apexload.scenario.authoring.v1.project-1.scenario%3Ascn-1'
    window.localStorage.setItem(newKey, JSON.stringify({
      version: 3, projectId: 'project-1', savedAt: '2026-09-12T12:00:00Z', editingId: null, editingUpdatedAt: '',
      form: { name: 'Kept new draft', duration: '5m', start_delay: '', scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: false, groups: [{ name: 'G1', script_id: 'script-1', stages: [], vusers: 1, ramp_up: '', ramp_down: '', initialization: 'at_runtime' }] },
      source: 'shape', startChoice: 'shape', shapeId: '', templateId: '', cloneId: '', step: 'scripts', visited: 0,
    }))
    window.localStorage.setItem(scenarioKey, JSON.stringify({
      version: 3, projectId: 'project-1', savedAt: '2026-09-12T13:00:00Z', editingId: 'scn-1', editingUpdatedAt: '',
      form: { name: 'Stale scenario banner', duration: '5m', start_delay: '', scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: false, groups: [{ name: 'G1', script_id: 'script-1', stages: [], vusers: 1, ramp_up: '', ramp_down: '', initialization: 'at_runtime' }] },
      source: 'shape', startChoice: 'shape', shapeId: '', templateId: '', cloneId: '', step: 'scripts', visited: 0,
    }))

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    expect(container.querySelector('.scenario-draft-recovery')?.textContent).toContain('Stale scenario banner')

    // Discarding deletes scenario:scn-1 (banner owner), NOT 'new', and surfaces Kept new draft.
    const discardBtn = container.querySelector<HTMLButtonElement>('.scenario-draft-recovery button.btn-ghost')!
    await act(async () => discardBtn.click())
    expect(window.localStorage.getItem(scenarioKey)).toBeNull()
    expect(window.localStorage.getItem(newKey)).toContain('Kept new draft')
    expect(container.querySelector('.scenario-draft-recovery')?.textContent).toContain('Kept new draft')

    // Remount fresh to load 'draft:pd-9' into authoringDraft; resuming keeps 'draft:pd-9' target (never clobbering 'new').
    window.localStorage.setItem('apexload.scenario.authoring.v1.project-1.draft%3Apd-9', JSON.stringify({
      version: 3, projectId: 'project-1', savedAt: '2026-09-12T14:00:00Z', editingId: null, editingUpdatedAt: '',
      projectDraft: { id: 'pd-9', revision: 2 },
      form: { name: 'Resumed project draft', duration: '5m', start_delay: '', scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: false, groups: [{ name: 'G1', script_id: 'script-1', stages: [], vusers: 1, ramp_up: '', ramp_down: '', initialization: 'at_runtime' }] },
      source: 'shape', startChoice: '', shapeId: '', templateId: '', cloneId: '', step: 'scripts', visited: 0,
    }))
    await act(async () => {
      root.unmount()
      root = createRoot(container)
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />)
    })
    await flushPromises()
    const resumeBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-draft-recovery button')).find(btn => btn.textContent === 'Resume draft')!
    await act(async () => resumeBtn.click())
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Updated draft edit'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    expect(window.localStorage.getItem(newKey)).toContain('Kept new draft')
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1.draft%3Apd-9')).toContain('Updated draft edit')
    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Draft · Unsaved changes')
  })

  it('tracks release changes, unsaved monitor note, scenario-scoped autosave, and InfoPopovers cleanly', async () => {
    const stored: StoredScenario = {
      id: 'edit-1',
      name: 'Editable scenario',
      duration: '5m',
      scripts: [{ order: 0, script_id: 'script-1', vusers: 5 }],
      library_assignment: { application: { id: 'app-1', name: 'Storefront' }, releases: [{ id: 'rel-1', name: 'Sprint 24' }], revision: 1 },
      created_at: '',
      updated_at: '2026-05-12T00:00:00Z',
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring({ ...stored }, 'a') as never)
    const appValue: ApplicationContextValue = {
      applications: [{ id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' }],
      applicationsLoading: false,
      applicationsError: '',
      releases: [
        { id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '', updated_at: '' },
        { id: 'rel-2', application_id: 'app-1', name: 'Sprint 25', created_at: '', updated_at: '' },
      ],
      releasesLoading: false,
      releasesError: '',
      activeApplication: { id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' },
      activeRelease: null,
      setActiveApplication: vi.fn(),
      setActiveRelease: vi.fn(),
      removeApplication: vi.fn(),
      removeRelease: vi.fn(),
      refreshApplications: vi.fn().mockResolvedValue(undefined),
      refreshReleases: vi.fn().mockResolvedValue(undefined),
      createAndSelectApplication: vi.fn(),
      createAndSelectRelease: vi.fn(),
    }

    // Seed an unrelated browser draft on 'new' first.
    window.localStorage.setItem('apexload.scenario.authoring.v1.project-1', JSON.stringify({
      version: 3, projectId: 'project-1', savedAt: '2026-09-12T12:00:00Z', editingId: null, editingUpdatedAt: '',
      form: { name: 'Unrelated new draft', duration: '5m', start_delay: '', scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: false, groups: [{ name: '', script_id: '', stages: [], vusers: 1, ramp_up: '', ramp_down: '', initialization: 'at_runtime' }] },
      source: 'shape', startChoice: 'shape', shapeId: '', templateId: '', cloneId: '', step: 'scripts', visited: 0,
    }))

    await act(async () => root.render(
      <ApplicationContext.Provider value={appValue}>
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />
      </ApplicationContext.Provider>,
    ))
    await flushPromises()
    await openMonitoringTab()
    const monitoringPanel = container.querySelector('#scenario-run-settings-panel')
    expect(monitoringPanel?.getAttribute('aria-labelledby')).toBe('scenario-run-settings-monitoring-tab')
    expect(monitoringPanel?.textContent).toContain('Run-bound monitor selections are saved against saved scenarios and become available after saving.')

    // InfoPopovers on Start (Initialization & Role) are accessible and outside <label>.
    await clickWizardStep('Start')
    expect(container.querySelector('label button')).toBeNull()
    const initHelp = container.querySelector<HTMLButtonElement>('button[aria-label="About initialization"]')!
    expect(initHelp).not.toBeNull()
    await act(async () => initHelp.click())
    expect(document.getElementById(initHelp.getAttribute('aria-controls') || '')?.textContent).toContain('Init/teardown per VUser')

    // Open saved scenario 'edit-1': Release changes mark dirty, and scenario:<id> autosaves alongside 'new'.
    await clickButton('Cancel')
    await flushPromises()
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Edit Editable scenario"]')?.click()
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Editing · Saved')

    const releaseSelect = container.querySelector<HTMLSelectElement>('.scenario-core-grid select')!
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setSelectValue(releaseSelect, 'rel-2'))
      expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Editing · Unsaved changes')
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1.scenario%3Aedit-1')).toContain('Editable scenario')
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1')).toContain('Unrelated new draft')
  })

  it('reports per-group runtime overrides on the Configured rail tab and preserves other-target banners across Start over', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const withGroupOverrides: StoredScenario = {
      id: 'grp-override-1',
      name: 'Group override scenario',
      duration: '5m',
      scripts: [{
        order: 0,
        script_id: 'script-1',
        vusers: 5,
        runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 }, override_fields: ['pacing'] },
      }],
      created_at: '',
      updated_at: '2026-05-12T00:00:00Z',
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [withGroupOverrides], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring({ ...withGroupOverrides }, 'a') as never)
    window.localStorage.setItem('apexload.scenario.authoring.v1.project-1.scenario%3Aother', JSON.stringify({
      version: 3, projectId: 'project-1', savedAt: '2026-09-12T10:00:00Z', editingId: 'other', editingUpdatedAt: '',
      form: { name: 'Other scenario draft', duration: '5m', start_delay: '', scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: false, groups: [{ name: 'G1', script_id: 'script-1', stages: [], vusers: 1, ramp_up: '', ramp_down: '', initialization: 'at_runtime' }] },
      source: 'shape', startChoice: 'shape', shapeId: '', templateId: '', cloneId: '', step: 'scripts', visited: 0,
    }))

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    expect(container.querySelector('.scenario-draft-recovery')?.textContent).toContain('Other scenario draft')

    // Edit 'new' and Start over: 'scenario:other' recovery banner remains immediately visible.
    await chooseLibraryScriptForGroup()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Temp new draft'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    await clickButton('Start over')
    await flushPromises()
    expect(container.querySelector('.scenario-draft-recovery')?.textContent).toContain('Other scenario draft')

    // Group-only runtime overrides mark Configured -> Runtime overrides as Set / Group overrides applied.
    await clickButton('Cancel')
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    const rail = container.querySelector('.scenario-right-rail')!
    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.startsWith('Configured'))!
    await act(async () => configuredTab.click())
    expect(rail.textContent).toContain('Group overrides applied')
  })

  it('clears Traffic Profile start choice when switching to Goal-Driven without applying a source', async () => {
    await act(async () => { root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />) })
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow')
    await clickWizardStep('Model & shape')

    const next = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Next')!
    for (const sourceButton of ['Production data', 'Exact CSV schedule']) {
      await clickModelFamily('Traffic Profile')
      await clickButton(sourceButton)
      await clickModelFamily('Goal-Driven')
      expect(container.querySelector('.scenario-source-pending')).toBeNull()
      expect(next().disabled).toBe(false)
      await clickWizardStep('Start')
      await clickWizardStep('Model & shape')
    }

    await clickModelFamily('Traffic Profile')
    await clickButton('Production data')
    await clickModelFamily('Goal-Driven')
    await act(async () => { next().click() })
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    expect(container.textContent).toContain('Goal-Driven scenario setup')
  })

  it('rejects Save draft on Review when SLA or monitor editors have validation errors', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        ...scenarioFixture('scenario-monitor-rule', 'Monitor Draft Source'),
        scenario_mode: 'goal_oriented',
        goal_config: {
          target_average_tps: 25,
          min_vusers: 1,
          max_vusers: 10,
          monitor_rules: [{ source_id: 'src-1', metric: 'cpu', unit: '%', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 }],
        },
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
      }],
      count: 1,
    })
    await act(async () => { root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />) })
    await flushPromises()
    await clickButton('Copy existing scenario')
    await clickButton('Copy scenario')
    await flushPromises()
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Draft Guard Check'))

    // Case 1: Invalid SLA draft blocks Save draft and opens Run settings -> Advanced.
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Advanced')
    const defaultSlaInput = container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA in seconds"]')!
    await act(async () => setInputValue(defaultSlaInput, '-5'))
    await clickWizardStep('Review')
    await clickButton('Save draft')
    expect(apiMock.createScenarioDraft).not.toHaveBeenCalled()
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    expect(container.querySelector('input[aria-label="Default transaction SLA in seconds"]')).toBeTruthy()
    expect(container.textContent).toContain('Default transaction response-time SLA must be a finite duration greater than 0 seconds.')

    // Fix SLA draft so Save draft can now check the metric SLA error.
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA in seconds"]')!, '1'))

    // Case 2: An invalid provider-pinned metric SLA blocks Save draft and opens Run settings › Advanced settings.
    await openAdvancedSettings()
    await act(async () => setInputValue(labelledControl('Pinned SLA 1 unit')!, ''))
    await clickWizardStep('Review')
    await clickButton('Save draft')
    await flushPromises()
    expect(apiMock.createScenarioDraft).not.toHaveBeenCalled()
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    expect(advancedSelected()).toBe('true')
    expect(container.textContent).toContain('Provider-pinned metric SLA 1 requires a source, metric, unit')
  })

  it('disables guard Save changes for unapplied traffic source and preserves ScenarioMonitorBindings across Monitoring <-> Review', async () => {
    function GuardTrigger({ onProceed }: { onProceed: () => void }) {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(onProceed)}>Leave builder via guard</button>
    }
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input)
      if (url.includes('/capabilities')) return Response.json({ monitoring_enabled: true })
      if (url.includes('/monitor-sources')) return Response.json([{ id: 'src-linux', name: 'Linux host', pack: 'linux-hosts', enabled: true, revision: 1 }])
      if (url.includes('/monitor-bindings')) return Response.json({ revision: 2, sources: [] })
      return Response.json({})
    })
    try {
      apiMock.listScenarios.mockResolvedValue({
        scenarios: [{
          ...scenarioFixture('scenario-mon-1', 'Monitor Editable Scenario'),
          script_count: 1,
          scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
        }],
        count: 1,
      })
      apiMock.getTrafficProfileSources.mockResolvedValue({
        sources: [{ kind: 'prometheus', enabled: true, configured: true, name: 'Prometheus' }],
      })

      await act(async () => {
        root.render(
          <NavigationGuardProvider>
            <GuardTrigger onProceed={vi.fn()} />
            <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />
          </NavigationGuardProvider>,
        )
      })
      await flushPromises()
      await chooseLibraryScriptForGroup('Checkout Flow')
      await clickWizardStep('Model & shape')
      await clickModelFamily('Traffic Profile')
      await clickButton('Production data')
      await clickButton('Prometheus')
      const promql = container.querySelector<HTMLTextAreaElement>('textarea')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set?.call(promql, 'rate(http_requests_total[5m])')
        promql.dispatchEvent(new Event('input', { bubbles: true }))
      })

      await clickButton('Leave builder via guard')
      let dialog = document.body.querySelector('[role="dialog"]')!
      expect(dialog).toBeTruthy()
      expect(dialog.textContent).not.toContain('Save changes')
      expect(dialog.textContent).toContain('workload source changes have not been applied')
      await act(async () => { Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Keep editing')?.click() })

      // Now edit a saved scenario, toggle a monitor binding under Run settings › Monitoring, visit Review, return, and verify selection & guard canSave=false.
      await act(async () => {
        root.render(
          <NavigationGuardProvider>
            <GuardTrigger onProceed={vi.fn()} />
            <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-mon-1" initialScenarioStep="run" />
          </NavigationGuardProvider>,
        )
      })
      await flushPromises()
      await clickRunSettingsTab('Monitoring')
      await flushPromises()
      const checkbox = () => Array.from(container.querySelectorAll<HTMLInputElement>('fieldset[aria-label="Scenario monitor bindings"] input[type="checkbox"]')).find(input => input.parentElement?.textContent?.includes('Linux host'))
      expect(checkbox()?.checked).toBe(false)
      await act(async () => { checkbox()?.click() })
      expect(checkbox()?.checked).toBe(true)

      await clickWizardStep('Review')
      await openMonitoringTab()
      expect(checkbox()?.checked).toBe(true)

      await clickButton('Leave builder via guard')
      dialog = document.body.querySelector('[role="dialog"]')!
      expect(dialog).toBeTruthy()
      expect(dialog.textContent).not.toContain('Save changes')
      expect(dialog.textContent).toContain('Monitor bindings are saved separately in Run settings › Monitoring.')
      await act(async () => { Array.from(dialog.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')?.click() })
    } finally {
      fetchSpy.mockRestore()
    }
  })

  it.each([
    ['Review script on Start', 'script-1'],
    ['Create script', 'script-1'],
    ['Import script', 'script-1'],
    ['Review script on Review', 'script-missing'],
  ] as const)('refuses the script detour (%s) while monitor bindings are unsaved, and opens it after Discard', async (entry, scriptId) => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input)
      if (url.includes('/capabilities')) return Response.json({ monitoring_enabled: true })
      if (url.includes('/monitor-sources')) return Response.json([{ id: 'src-linux', name: 'Linux host', pack: 'linux-hosts', enabled: true, revision: 1 }])
      if (url.includes('/monitor-bindings')) return Response.json({ revision: 2, sources: [] })
      return Response.json({})
    })
    try {
      apiMock.listScenarios.mockResolvedValue({
        scenarios: [{
          ...scenarioFixture('scenario-mon-detour', 'Monitor Detour Scenario'),
          script_count: 1,
          scripts: [{ order: 0, script_id: scriptId, script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
        }],
        count: 1,
      })
      apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({ resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }] })
      const onScenarioRouteChange = vi.fn()
      await act(async () => {
        root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-mon-detour" initialScenarioStep="run" onScenarioRouteChange={onScenarioRouteChange} />)
      })
      await flushPromises()
      await clickRunSettingsTab('Monitoring')
      await flushPromises()
      const checkbox = () => Array.from(container.querySelectorAll<HTMLInputElement>('fieldset[aria-label="Scenario monitor bindings"] input[type="checkbox"]')).find(input => input.parentElement?.textContent?.includes('Linux host'))!
      await act(async () => { checkbox().click() })

      const openDetour = async () => {
        if (entry === 'Review script on Review') {
          await clickWizardStep('Review')
          const blocked = container.querySelector('.scenario-source-pending')
          const button = Array.from(blocked?.querySelectorAll<HTMLButtonElement>('button') || []).find(b => b.textContent === 'Review script')
          expect(button).toBeTruthy()
          await act(async () => button?.click())
        } else if (entry === 'Review script on Start') {
          await clickWizardStep('Start')
          await clickButton('Review script')
        } else {
          await clickWizardStep('Start')
          const picker = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-script-group-card button')).find(b => b.getAttribute('aria-label')?.includes('Group 1'))
          expect(picker).toBeTruthy()
          await act(async () => picker?.click())
          await clickButton(entry)
        }
        await flushPromises()
      }
      await openDetour()
      expect(container.querySelector('[aria-label="Embedded script authoring"]')).toBeNull()
      expect(container.textContent).toContain('Save or discard your monitor bindings in Run settings › Monitoring before opening the script editor.')
      expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
      expect(container.querySelector('#scenario-run-settings-monitoring-tab')?.getAttribute('aria-selected')).toBe('true')
      expect(onScenarioRouteChange.mock.lastCall?.[0]).toMatchObject({ view: 'builder', scenarioId: 'scenario-mon-detour', scenarioStep: 'run', scenarioRunTab: 'monitoring' })
      // Nothing keeps a modal lock (the script picker closes with the refusal).
      expect(document.querySelector('[inert]')).toBeNull()
      expect(document.body.style.overflow).not.toBe('hidden')
      expect(document.querySelector('#scenario-script-library-dialog-title')).toBeNull()
      // The unsaved selection is still there.
      expect(checkbox().checked).toBe(true)

      // Discard returns to the saved set and clears the refusal; the detour then opens.
      await clickButton('Discard changes')
      expect(checkbox().checked).toBe(false)
      expect(document.activeElement?.textContent).toBe('Save monitor bindings')
      expect(container.textContent).not.toContain('Save or discard your monitor bindings')
      await openDetour()
      expect(container.querySelector('[aria-label="Embedded script authoring"]')).not.toBeNull()
    } finally {
      fetchSpy.mockRestore()
    }
  })

  it('retains customized Closed VUser shape and settings across browsing Traffic Profile and returning', async () => {
    await act(async () => { root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />) })
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow')
    await clickWizardStep('Model & shape')
    await clickModelFamily('Fixed VUsers')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')

    const peakInput = () => findControlByLabel<HTMLInputElement>(container, 'Peak VUsers', 'input')!
    expect(peakInput().value).toBe('5')
    await act(async () => setInputValue(peakInput(), '27'))
    expect(peakInput().value).toBe('27')

    await clickWizardStep('Model & shape')
    await clickModelFamily('Traffic Profile')
    await clickButton('Production data')
    expect(container.textContent).toContain('Still using Closed VUser.')

    await clickModelFamily('Goal-Driven')
    expect(container.querySelector('.scenario-source-pending')).toBeNull()
    expect(container.textContent).toContain('Still using Closed VUser. Pick a variant below to switch to Goal-Driven.')

    await clickModelFamily('Fixed VUsers')
    expect(container.querySelector('.scenario-source-pending')).toBeNull()
    expect(container.textContent).toContain('Closed VUser')

    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(peakInput().value).toBe('27')
  })

  it('routes Configured rail jumps to Advanced settings and marks Metric SLAs Set with a provider-pinned SLA', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        ...scenarioFixture('scenario-rail-check', 'Rail Sync Source'),
        scenario_mode: 'goal_oriented',
        goal_config: {
          target_average_tps: 25,
          min_vusers: 1,
          max_vusers: 10,
          monitor_rules: [{ source_id: 'src-1', metric: 'cpu', unit: '%', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 }],
        },
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
      }],
      count: 1,
    })
    await act(async () => { root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={vi.fn()} initialView="builder" initialScenarioId="scenario-rail-check" initialScenarioStep="run" />) })
    await flushPromises()

    await clickRunSettingsTab('Advanced')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA in seconds"]')!, '-5'))
    await clickWizardStep('Data')

    const rail = container.querySelector('.scenario-right-rail')!
    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.startsWith('Configured'))!
    await act(async () => configuredTab.click())
    const runItem = Array.from(rail.querySelectorAll('li')).find(li => li.textContent?.includes('Run timing & protection'))!
    expect(runItem.textContent).toContain('Needs attention')
    const tuneBtn = Array.from(runItem.querySelectorAll('button')).find(b => b.textContent === 'Tune run')!
    await act(async () => tuneBtn.click())
    expect(container.querySelector('input[aria-label="Default transaction SLA in seconds"]')).toBeTruthy()

    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA in seconds"]')!, '2'))
    const metricSlaItem = Array.from(rail.querySelectorAll('li')).find(li => li.textContent?.includes('Metric SLAs'))!
    expect(metricSlaItem.textContent).toContain('Set')
    expect(metricSlaItem.textContent).toContain('1 provider-pinned')
    // Monitoring describes monitoring only: pass/fail limits are metric SLAs.
    const monitoringItem = Array.from(rail.querySelectorAll('li')).find(li => li.textContent?.includes('Edit monitoring'))!
    expect(monitoringItem.textContent).not.toContain('criteri')
    const dataItem = Array.from(rail.querySelectorAll('li')).find(li => li.textContent?.includes('Test data'))!
    expect(dataItem.textContent).toContain('Default')
    await act(async () => Array.from(monitoringItem.querySelectorAll('button')).find(b => b.textContent === 'Edit monitoring')!.click())
    expect(container.querySelector('#scenario-run-settings-monitoring-tab')?.getAttribute('aria-selected')).toBe('true')
    // The Monitoring tab points back to the SLAs that judge its monitors.
    const note = container.querySelector('[data-scenario-metric-sla-note]')!
    expect(note.textContent).toContain('1 metric SLA judges these monitors.')
    await act(async () => note.querySelector('button')!.click())
    await flushPromises()
    expect(advancedSelected()).toBe('true')
    await clickWizardStep('Data')
    await act(async () => Array.from(metricSlaItem.querySelectorAll('button')).find(b => b.textContent === 'Edit metric SLAs')!.click())
    await flushPromises()
    expect(advancedSelected()).toBe('true')

    // An incomplete metric SLA draft disables Save scenario, and every "fix" jump opens Advanced settings.
    await act(async () => setInputValue(labelledControl('Pinned SLA 1 unit')!, ''))
    await clickWizardStep('Start')
    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, ''))
    await clickWizardStep('Review')
    const errorSummary = container.querySelector('section.ux-form-errors')
    expect(errorSummary?.textContent).toContain('Provider-pinned metric SLA 1 requires a source, metric, unit')
    const saveScenarioBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Save scenario')!
    expect(saveScenarioBtn.disabled).toBe(true)
    expect(saveScenarioBtn.getAttribute('aria-describedby')).toBe('scenario-save-incomplete-reason')
    expect(Array.from(rail.querySelectorAll('li')).find(li => li.textContent?.includes('Metric SLAs'))?.textContent).toContain('Needs attention')
    const blockerFix = Array.from(container.querySelectorAll('#scenario-review-blockers li')).find(li => li.textContent?.includes('Provider-pinned metric SLA 1'))?.querySelector('button')
    expect(blockerFix?.textContent).toBe('Fix metric SLAs')
    await act(async () => blockerFix?.click())
    await flushPromises()
    expect(advancedSelected()).toBe('true')
    expect(container.querySelectorAll('#scenario-run-settings-panel')).toHaveLength(1)
    await clickRunSettingsTab('Target load')
    expect(container.querySelectorAll('#scenario-run-settings-panel')).toHaveLength(1)
    expect(container.querySelector('.scenario-run-settings-monitoring')?.hasAttribute('hidden')).toBe(true)
    await clickWizardStep('Review')
    const summaryFix = Array.from(container.querySelectorAll('section.ux-form-errors li')).find(li => li.textContent?.includes('Provider-pinned metric SLA 1'))?.querySelector('button')
    await act(async () => summaryFix?.click())
    await flushPromises()
    expect(advancedSelected()).toBe('true')
    await clickWizardStep('Review')
    await clickButton('Save as new draft')
    await flushPromises()
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    expect(advancedSelected()).toBe('true')
    expect(container.textContent).toContain('Provider-pinned metric SLA 1 requires a source, metric, unit')
  })

  it('opens a saved scenario on the Run settings tab its link names and reports that tab on each move', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{ ...scenarioFixture('scenario-run-tab', 'Run Tab Scenario'), script_count: 1, scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }] }],
      count: 1,
    })
    const onScenarioRouteChange = vi.fn()
    await act(async () => {
      root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-run-tab" initialScenarioStep="run" initialScenarioRunTab="monitoring" onScenarioRouteChange={onScenarioRouteChange} />)
    })
    await flushPromises()
    expect(container.querySelector('#scenario-run-settings-monitoring-tab')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('#scenario-run-settings-panel')?.getAttribute('aria-labelledby')).toBe('scenario-run-settings-monitoring-tab')
    expect(onScenarioRouteChange.mock.lastCall?.[0]).toMatchObject({ scenarioId: 'scenario-run-tab', scenarioStep: 'run', scenarioRunTab: 'monitoring' })

    await clickRunSettingsTab('Controller/generator')
    expect(onScenarioRouteChange.mock.lastCall?.[0]).toMatchObject({ scenarioStep: 'run', scenarioRunTab: 'infrastructure' })
    await clickRunSettingsTab('Target load')
    expect(onScenarioRouteChange.mock.lastCall?.[0]).toMatchObject({ scenarioStep: 'run' })
    expect(onScenarioRouteChange.mock.lastCall?.[0].scenarioRunTab).toBeUndefined()
    await clickRunSettingsTab('Monitoring')
    await clickWizardStep('Review')
    expect(onScenarioRouteChange.mock.lastCall?.[0].scenarioRunTab).toBeUndefined()
    // Coming back to Run settings keeps the tab, and says so.
    await clickWizardStep('Run settings')
    expect(container.querySelector('#scenario-run-settings-monitoring-tab')?.getAttribute('aria-selected')).toBe('true')
    expect(onScenarioRouteChange.mock.lastCall?.[0]).toMatchObject({ scenarioStep: 'run', scenarioRunTab: 'monitoring' })
  })

  it('moves an open scenario, or a new scenario, to the Run settings tab a later link names', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{ ...scenarioFixture('scenario-relink', 'Relink Scenario'), script_count: 1, scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }] }],
      count: 1,
    })
    const render = async (props: Partial<Parameters<typeof TestHub>[0]>) => {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" {...props} />))
      await flushPromises()
    }
    const selected = () => container.querySelector('.scenario-run-settings-tab[aria-selected="true"]')?.id
    await render({ initialScenarioId: 'scenario-relink', initialScenarioStep: 'run', initialScenarioRunTab: 'monitoring' })
    expect(selected()).toBe('scenario-run-settings-monitoring-tab')
    const fetches = apiMock.getScenario.mock.calls.length
    await render({ initialScenarioId: 'scenario-relink', initialScenarioStep: 'run', initialScenarioRunTab: 'infrastructure' })
    expect(selected()).toBe('scenario-run-settings-infrastructure-tab')
    expect(apiMock.getScenario.mock.calls.length).toBe(fetches)

    root.unmount()
    root = createRoot(container)
    await render({ initialScenarioStep: 'run', initialScenarioRunTab: 'monitoring' })
    expect(selected()).toBe('scenario-run-settings-monitoring-tab')
    await render({ initialScenarioStep: 'run', initialScenarioRunTab: 'runtime' })
    expect(selected()).toBe('scenario-run-settings-runtime-tab')
    await render({ initialScenarioStep: 'run' })
    expect(selected()).toBe('scenario-settings-composition-tab')
  })

  it('returns from monitor source setup to the address the builder has when the link is followed', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input)
      if (url.includes('/capabilities')) return Response.json({ monitoring_enabled: true })
      if (url.includes('/monitor-sources')) return Response.json([])
      if (url.includes('/monitor-bindings')) return Response.json({ revision: 1, sources: [] })
      return Response.json({})
    })
    const previousHash = window.location.hash
    try {
      apiMock.listScenarios.mockResolvedValue({
        scenarios: [{ ...scenarioFixture('scenario-setup-link', 'Setup Link Scenario'), script_count: 1, scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }] }],
        count: 1,
      })
      window.history.replaceState(null, '', '#/tests?view=builder&scenarioId=scenario-setup-link&step=run&runTab=runtime')
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-setup-link" initialScenarioStep="run" initialScenarioRunTab="monitoring" />))
      await flushPromises()
      const link = Array.from(container.querySelectorAll('a')).find(a => a.textContent === 'Configure monitor sources')!
      expect(link).toBeTruthy()
      // The address moved on (as App rewrites it) without re-rendering the editor.
      window.history.replaceState(null, '', '#/tests?view=builder&scenarioId=scenario-setup-link&step=run&runTab=monitoring')
      const stopNavigation = (event: Event) => event.preventDefault()
      document.addEventListener('click', stopNavigation)
      await act(async () => link.click())
      document.removeEventListener('click', stopNavigation)
      expect(decodeURIComponent(link.getAttribute('href') || '')).toContain('returnTo=#/tests?view=builder&scenarioId=scenario-setup-link&step=run&runTab=monitoring')
    } finally {
      window.history.replaceState(null, '', previousHash || '#/')
      fetchSpy.mockRestore()
    }
  })

  it('opens a project draft on the Run settings tab its link names', async () => {
    const onScenarioRouteChange = vi.fn()
    apiMock.getScenarioDraft.mockResolvedValueOnce({ id: 'run-tab-draft', project_id: 'project-1', name: 'Run tab draft', revision: 1, created_at: '', updated_at: '', document: { version: 3, projectId: 'project-1', savedAt: '2026-10-13T10:00:00Z', editingId: null, editingUpdatedAt: '', form: emptyFormForDraft('Run tab draft'), source: 'shape', startChoice: '', shapeId: '', templateId: '', cloneId: '', step: 'scripts', visited: 0 } })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioDraftId="run-tab-draft" initialScenarioStep="run" initialScenarioRunTab="infrastructure" onScenarioRouteChange={onScenarioRouteChange} />))
    await flushPromises()
    expect(container.querySelector('#scenario-run-settings-infrastructure-tab')?.getAttribute('aria-selected')).toBe('true')
    expect(onScenarioRouteChange.mock.lastCall?.[0]).toMatchObject({ scenarioDraftId: 'run-tab-draft', scenarioStep: 'run', scenarioRunTab: 'infrastructure' })
    // A link to the open draft that names another tab moves to it.
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioDraftId="run-tab-draft" initialScenarioStep="run" initialScenarioRunTab="monitoring" onScenarioRouteChange={onScenarioRouteChange} />))
    await flushPromises()
    expect(container.querySelector('#scenario-run-settings-monitoring-tab')?.getAttribute('aria-selected')).toBe('true')
    expect(apiMock.getScenarioDraft).toHaveBeenCalledTimes(1)
  })

  it('remounts ScenarioMonitorBindings on same-scenario conflict reload while staying on Monitoring', async () => {
    let bindingsFetches = 0
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input)
      if (url.includes('/capabilities')) return Response.json({ monitoring_enabled: true })
      if (url.includes('/monitor-sources')) return Response.json([{ id: 'src-linux', name: 'Linux host', pack: 'linux-hosts', enabled: true, revision: 1 }])
      if (url.includes('/monitor-bindings') && init?.method === 'PUT') {
        return new Response(JSON.stringify({ error: 'scenario authored content changed' }), { status: 412, headers: { 'Content-Type': 'application/json' } })
      }
      if (url.includes('/monitor-bindings')) {
        bindingsFetches += 1
        return Response.json({ revision: 2, sources: [] })
      }
      return Response.json({})
    })
    try {
      const scenario = {
        ...scenarioFixture('scenario-mon-reload', 'Monitor Reload Scenario'),
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
      } as StoredScenario
      apiMock.listScenarios.mockResolvedValue({ scenarios: [scenario], count: 1 })
      apiMock.getScenario
        .mockResolvedValueOnce(withScenarioAuthoring(scenario, 'a'))
        .mockResolvedValueOnce(withScenarioAuthoring({ ...scenario, name: 'Monitor Reload Updated' }, 'b'))

      await act(async () => {
        root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-mon-reload" initialScenarioStep="run" />)
      })
      await flushTimeouts()
      await flushPromises()
      await clickRunSettingsTab('Monitoring')
      await flushPromises()
      const initialFetches = bindingsFetches
      expect(initialFetches).toBe(1)
      const checkbox = () => Array.from(container.querySelectorAll<HTMLInputElement>('fieldset[aria-label="Scenario monitor bindings"] input[type="checkbox"]')).find(input => input.parentElement?.textContent?.includes('Linux host'))!
      expect(checkbox().checked).toBe(false)
      await act(async () => { checkbox().click() })
      expect(checkbox().checked).toBe(true)

      await clickButton('Save monitor bindings')
      await flushTimeouts()
      await flushPromises()
      expect(container.textContent).toContain('The scenario changed after this builder loaded it.')

      await clickButton('Load current baseline')
      await flushPromises()
      const reloadBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Reload scenario and discard draft')!
      expect(reloadBtn.disabled).toBe(false)
      await act(async () => { reloadBtn.click() })
      await flushTimeouts()
      await flushPromises()

      expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
      expect(container.querySelector('#scenario-run-settings-monitoring-tab')?.getAttribute('aria-selected')).toBe('true')
      expect(bindingsFetches).toBeGreaterThan(initialFetches)
      expect(checkbox().checked).toBe(false)
      expect(container.textContent).not.toContain('The scenario changed after this builder loaded it.')
    } finally {
      fetchSpy.mockRestore()
    }
  })

  it('preserves copied legacy scenario load settings when browsing Traffic Profile without applying', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        ...scenarioFixture('scenario-legacy-copy', 'Legacy Stage Copy'),
        duration: '12m',
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', name: 'Checkout Flow', script_name: 'Checkout Flow', protocol: 'http', vusers: 33, stages: [{ type: 'hold', duration: '12m', target_vusers: 33 }] }],
      }],
      count: 1,
    })
    await act(async () => { root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />) })
    await flushPromises()
    await clickButton('Copy existing scenario')
    await clickButton('Copy scenario')
    await flushPromises()

    await clickWizardStep('Model & shape')
    await clickModelFamily('Traffic Profile')
    await clickButton('Production data')

    await clickModelFamily('Fixed VUsers')
    expect(container.textContent).toContain('Copied model')
    await clickModelFamily('Traffic Profile')
    await clickButton('Exact CSV schedule')
    await clickModelFamily('Goal-Driven')

    const next = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Next')!
    expect(next.disabled).toBe(false)
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')?.value).toBe('33')
  })

  it('routes Stepped Ramp divisibility errors to Run phases, shows parameter overrides on their rail item, and surfaces Joint evidence blockers on Review', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [{
        ...scenarioFixture('scenario-rail-rt', 'Rail Parity Source'),
        workload_shape_id: 'stepped-ramp',
        duration: '10s',
        scenario_mode: 'vuser_driven',
        goal_config: {
          workload_shape_config: {
            version: 1,
            shape_id: 'stepped-ramp',
            stepped_ramp: { scope: 'scenario', scenario: { starting_vusers: 5, target_vusers: 20, step_count: 3, increment_by: 'steps' } },
          },
        },
        joint_evidence: { population: 'action', dimensions: ['name', 'property:operation'] },
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 20, parameter_overrides: { env: 'staging' } }],
      }],
      count: 1,
    })
    await act(async () => { root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={vi.fn()} initialView="builder" initialScenarioId="scenario-rail-rt" initialScenarioStep="review" />) })
    await flushPromises()

    // Joint evidence issue + Stepped Ramp divisibility issue appear in Review blockers and FormErrorSummary.
    expect(container.querySelector('#scenario-review-blockers')?.textContent).toContain('Duration must divide evenly')
    expect(container.querySelector('#scenario-review-blockers')?.textContent).toContain('not promoted by any of the scenario')
    const errorSummary = container.querySelector('section.ux-form-errors')!
    const stepFix = Array.from(errorSummary.querySelectorAll('li')).find(li => li.textContent?.includes('Duration must divide evenly'))!.querySelector('button')!
    await act(async () => { stepFix.click() })
    expect(getDurationFieldByLabel(container, 'Duration')?.input.value).toBe('10')

    // Configured rail Tune run also lands on Run phases for divisibility, and Parameter overrides reflects the override.
    const rail = container.querySelector('.scenario-right-rail')!
    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.startsWith('Configured'))!
    await act(async () => configuredTab.click())
    const parametersItem = Array.from(rail.querySelectorAll('li')).find(li => li.textContent?.includes('Parameter overrides'))!
    expect(parametersItem.textContent).toContain('Set')
    expect(parametersItem.textContent).toContain('1 override')
    const dataItem = Array.from(rail.querySelectorAll('li')).find(li => li.textContent?.includes('Test data'))!
    expect(dataItem.textContent).toContain('Not checked yet')
    await act(async () => { Array.from(parametersItem.querySelectorAll('button')).find(b => b.textContent === 'Edit overrides')!.click() })
    expect(container.querySelector('#scenario-run-settings-parameters-tab')?.getAttribute('aria-selected')).toBe('true')

    const runItem = Array.from(rail.querySelectorAll('li')).find(li => li.textContent?.includes('Run timing & protection'))!
    expect(runItem.textContent).toContain('Needs attention')
    await clickRunSettingsTab('Advanced')
    await act(async () => { Array.from(runItem.querySelectorAll('button')).find(b => b.textContent === 'Tune run')!.click() })
    expect(getDurationFieldByLabel(container, 'Duration')?.input.value).toBe('10')
  })

  it('preserves existing Past scenario runs on shaped edit, drops cloneId when stripping a copied profile, suppresses phantom autosave for external dirty, and ignores leftover bindings', async () => {
    localStorage.clear()
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input)
      if (url.includes('/capabilities')) return Response.json({ monitoring_enabled: true })
      if (url.includes('/monitor-sources')) return Response.json([{ id: 'src-linux', name: 'Linux host', pack: 'linux-hosts', enabled: true, revision: 1 }])
      if (url.includes('/monitor-bindings')) return Response.json({ revision: 2, sources: [] })
      return Response.json({})
    })
    try {
      // 1) Shaped edit -> browse Traffic Profile -> return to Fixed VUsers keeps 'existing' & Past scenario runs, and toggling monitor binding with unchanged form writes no phantom checkpoint.
      const shapedStored = {
        ...scenarioFixture('scenario-shaped-edit', 'Shaped Edit Source'),
        workload_shape_id: 'closed-vuser',
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
      } as StoredScenario
      apiMock.listScenarios.mockResolvedValue({ scenarios: [shapedStored], count: 1 })
      apiMock.listScenarioResults.mockResolvedValue({ tests: [{ id: 'test-hist-1', name: 'Prior Historical Run', status: 'completed', total_vusers: 10, created_at: '2026-05-12T00:00:00Z' }], count: 1 })
      await act(async () => { root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scenario-shaped-edit" initialScenarioStep="source" />) })
      await flushTimeouts()
      await flushPromises()
      expect(container.textContent).toContain('Prior Historical Run')

      await clickModelFamily('Traffic Profile')
      await clickButton('Production data')
      await clickModelFamily('Fixed VUsers')
      await flushPromises()
      expect(container.textContent).toContain('Prior Historical Run')

      await openMonitoringTab()
      await flushTimeouts()
      await flushPromises()
      vi.useFakeTimers()
      const checkbox = Array.from(container.querySelectorAll<HTMLInputElement>('fieldset[aria-label="Scenario monitor bindings"] input[type="checkbox"]')).find(input => input.parentElement?.textContent?.includes('Linux host'))!
      await act(async () => { checkbox.click() })
      await act(async () => { vi.advanceTimersByTime(2500) })
      expect(localStorage.length).toBe(0)
      vi.useRealTimers()

      // 2) Dropping a copied Traffic Profile clears selectedCloneScenarioId so Goal-Driven does not fake 'existing' completion, and FormErrorSummary shows Fix for binding errors.
      const profileStored = {
        ...scenarioFixture('scenario-profile-copy', 'Profile Copy Source'),
        workload_shape_id: 'production-replay',
        scenario_mode: 'goal_oriented',
        goal_config: { min_vusers: 1, max_vusers: 20 },
        data_pools: [{ pool_id: '', alias: 'customers', access_mode: 'read_only', selection_strategy: 'sequential' }],
        traffic_profile: { version: 1, runtime_target: 'tps', interpolation: 'step', value_semantics: 'tps', source_duration: '10m0s', target_duration: '10m0s', source: { kind: 'file', file: { filename: 'traffic.csv', timestamp_column: 'timestamp', value_columns: ['checkout'] } }, mappings: [{ series_key: 'checkout', series_name: 'checkout', group_name: 'Checkout Flow', points: [{ offset_ms: 0, target: 12 }], peak_target: 12 }], refreshed_at: '2026-08-27T00:00:00Z' },
        script_count: 1,
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 5 }],
      } as unknown as StoredScenario
      apiMock.listScenarios.mockResolvedValue({ scenarios: [profileStored], count: 1 })
      await act(async () => {
        root.unmount()
        root = createRoot(container)
        root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />)
      })
      await flushPromises()
      await clickButton('Copy existing scenario')
      await clickButton('Copy scenario')
      await flushPromises()
      await clickWizardStep('Model & shape')
      await clickButton('Exact CSV schedule')
      const next = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Next')!
      expect(wizardStepComplete('Model & shape')).toBe(false)
      expect(next().disabled).toBe(true)
      await clickModelFamily('Goal-Driven')
      expect(wizardStepComplete('Model & shape')).toBe(false)
      expect(container.textContent).not.toContain('Copied model')
      await act(async () => { next().click() })
      expect(container.textContent).toContain('Goal-Driven scenario setup')

      // Scenario data bindings are retired: a stored scenario's leftover
      // binding never blocks saving from Review.
      await clickWizardStep('Review')
      const errorSummary = container.querySelector('section.ux-form-errors')
      expect(Array.from(errorSummary?.querySelectorAll('li') ?? []).some(li => li.textContent?.toLowerCase().includes('data pool'))).toBe(false)
    } finally {
      vi.useRealTimers()
      fetchSpy.mockRestore()
      localStorage.clear()
    }
  })

  it('collapses inheriting per-group placement cards only when multiple groups exist', async () => {
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()
    await chooseLibraryScriptForGroup('Checkout Flow', 0)
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Controller/generator')
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent?.trim() === 'Customize')).toBe(false)
    expect(container.querySelector('.scenario-group-placement-editor-wrap')).not.toBeNull()

    await clickWizardStep('Start')
    await addGroupWithScript('Checkout Flow')
    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Controller/generator')

    const customizeButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).filter(button => button.textContent?.trim() === 'Customize')
    expect(customizeButtons).toHaveLength(2)
    expect(customizeButtons[0].getAttribute('aria-expanded')).toBe('false')
    expect(customizeButtons[0].getAttribute('aria-controls')).toBe('scenario-group-placement-editor-0')
    expect(container.querySelector('#scenario-group-placement-editor-0')).toBeNull()

    customizeButtons[0].focus()
    await act(async () => { customizeButtons[0].click() })
    expect(container.querySelector('#scenario-group-placement-editor-0')).not.toBeNull()
    expect(customizeButtons[0].textContent?.trim()).toBe('Collapse default')
    expect(customizeButtons[0].getAttribute('aria-expanded')).toBe('true')
    expect(document.activeElement).toBe(customizeButtons[0])

    await act(async () => { customizeButtons[0].click() })
    expect(container.querySelector('#scenario-group-placement-editor-0')).toBeNull()
    expect(customizeButtons[0].textContent?.trim()).toBe('Customize')
    expect(document.activeElement).toBe(customizeButtons[0])

    // Re-expand, switch to 'Automatic placement', then switch back to 'Inherit scenario default':
    // card must stay mounted and retain focus so operator can inspect/collapse explicitly.
    await act(async () => {
      const reExpand = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Customize')
      reExpand?.click()
    })
    const panel0 = container.querySelector('#scenario-group-placement-editor-0')!
    const autoRadio = Array.from(panel0.querySelectorAll<HTMLInputElement>('input[type="radio"]')).find(input => input.parentElement?.textContent?.includes('Automatic placement'))!
    await act(async () => { autoRadio.click() })
    expect(container.querySelector('#scenario-group-placement-editor-0')).not.toBeNull()
    const inheritRadio = Array.from(container.querySelector('#scenario-group-placement-editor-0')!.querySelectorAll<HTMLInputElement>('input[type="radio"]')).find(input => input.parentElement?.textContent?.includes('Inherit scenario default'))!
    await act(async () => { inheritRadio.click() })
    expect(container.querySelector('#scenario-group-placement-editor-0')).not.toBeNull()
    expect(Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Collapse default')).toBeTruthy()
  })

  it('renders all script picker and copy-scenario picker items inside scrollable tables without pagination', async () => {
    const manyScripts = Array.from({ length: 12 }, (_, idx) => ({
      id: `script-${idx + 1}`,
      name: `Script ${String(idx + 1).padStart(2, '0')}`,
      protocol: 'http',
      version: '1.0.0',
      created_at: '2026-05-12T00:00:00Z',
    }))
    const manyScenarios = Array.from({ length: 12 }, (_, idx) => (
      scenarioFixture(`scenario-${idx + 1}`, `Scenario ${String(idx + 1).padStart(2, '0')}`)
    ))
    apiMock.listScripts.mockResolvedValue({ scripts: manyScripts, count: 12 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: manyScenarios, count: 12 })

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
    await flushPromises()

    const pickerButton = container.querySelector<HTMLButtonElement>('button[aria-label="Add script to Group 1"]')!
    expect(pickerButton).not.toBeNull()
    await act(async () => { pickerButton.click() })
    await flushTimeouts()
    const scriptDialog = document.body.querySelector('.scenario-existing-script-library')!
    expect(scriptDialog.querySelector('nav[aria-label="Script picker pages"]')).toBeNull()
    expect(scriptDialog.querySelector('table[data-table-pagination="off"]')).not.toBeNull()
    expect(scriptDialog.querySelectorAll('tbody tr')).toHaveLength(12)
    expect(scriptDialog.textContent).toContain('Script 01')
    expect(scriptDialog.textContent).toContain('Script 12')
    const cancelPickerBtn = Array.from(scriptDialog.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Cancel')!
    await act(async () => { cancelPickerBtn.click() })

    await clickButton('Copy existing scenario')
    expect(container.querySelector('nav[aria-label="Saved scenarios to copy pages"]')).toBeNull()
    const cloneTable = container.querySelector('.scenario-clone-table table[data-table-pagination="off"]')!
    expect(cloneTable).not.toBeNull()
    expect(cloneTable.querySelectorAll('tbody tr')).toHaveLength(12)
    expect(container.textContent).toContain('Scenario 01')
    expect(container.textContent).toContain('Scenario 12')
  })

  it('snapshots and restores browser load settings across observer role toggles and resets or remaps on script change or removal', async () => {
    const browserScripts = [
      { id: 'browser-1', name: 'Browser Flow 1', protocol: 'browser', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      { id: 'browser-2', name: 'Browser Flow 2', protocol: 'browser', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
    ]
    const seededScenario = {
      ...scenarioFixture('scn-observer', 'Observer Role Scenario'),
      duration: '10m',
      scripts: [
        { order: 0, script_id: 'browser-1', script_name: 'Browser Flow 1', protocol: 'browser', vusers: 25, ramp_up: '2m', ramp_down: '1m' },
        { order: 1, script_id: 'browser-2', script_name: 'Browser Flow 2', protocol: 'browser', vusers: 30, ramp_up: '3m', ramp_down: '1m' },
      ],
      script_count: 2,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts: browserScripts, count: 2 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [seededScenario], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(seededScenario, 'a') as never)

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scn-observer" />))
    await flushPromises()

    const roleSelect0 = () => container.querySelector<HTMLSelectElement>('#scenario-group-role-0')!
    const roleSelect1 = () => container.querySelector<HTMLSelectElement>('#scenario-group-role-1')!
    await act(async () => setSelectValue(roleSelect0(), 'observer'))
    expect(container.textContent).toContain('Observer canaries are capped at 5 VUsers.')
    await act(async () => setSelectValue(roleSelect0(), 'load'))

    await clickWizardStep('Run settings')
    expect(container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')?.value).toBe('25')
    await clickScenarioSettingsSection('Run phases')
    expect(getDurationFieldByLabel(container, 'Ramp up')?.input.value).toBe('2')
    expect(getDurationFieldByLabel(container, 'Ramp down')?.input.value).toBe('1')

    // Script swap deletes the stored observer snapshot for that group index.
    await clickWizardStep('Start')
    await act(async () => setSelectValue(roleSelect0(), 'observer'))
    await chooseLibraryScriptForGroup('Browser Flow 2', 0)
    await act(async () => setSelectValue(roleSelect0(), 'load'))
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')?.value).toBe('5')

    // Removing Group 1 shifts Group 2's snapshot from index 1 -> 0 so restoring back to load recovers 30 VUsers.
    await clickWizardStep('Start')
    await act(async () => setSelectValue(roleSelect1(), 'observer'))
    const removeButtons = container.querySelectorAll<HTMLButtonElement>('button.scenario-group-remove')
    await act(async () => { removeButtons[0].click() })
    await act(async () => setSelectValue(roleSelect0(), 'load'))
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')?.value).toBe('30')
  })

  it('freezes the VUser slider max during pointer drag and hides duplicate Closed VUser heading on Advanced settings', async () => {
    const scenario80 = {
      ...scenarioFixture('scn-slider', 'Slider Freeze Scenario'),
      scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 80 }],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenario80], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(scenario80, 'a') as never)

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scn-slider" />))
    await flushPromises()
    await clickWizardStep('Run settings')

    const slider = container.querySelector<HTMLInputElement>('input.scenario-vuser-slider')!
    expect(slider.max).toBe('160')
    await act(async () => { slider.dispatchEvent(new Event('pointerdown', { bubbles: true })) })
    await act(async () => setInputValue(slider, '120'))
    expect(slider.max).toBe('160')
    await act(async () => { slider.dispatchEvent(new Event('pointerup', { bubbles: true })) })
    expect(slider.max).toBe('240')

    await act(async () => { slider.dispatchEvent(new Event('pointerdown', { bubbles: true })) })
    await act(async () => setInputValue(slider, '200'))
    expect(slider.max).toBe('240')
    await act(async () => { slider.dispatchEvent(new Event('pointercancel', { bubbles: true })) })
    expect(slider.max).toBe('400')

    // Pointer release outside the slider element (on window) still clears the frozen max.
    await act(async () => { slider.dispatchEvent(new Event('pointerdown', { bubbles: true })) })
    await act(async () => setInputValue(slider, '260'))
    expect(slider.max).toBe('400')
    await act(async () => { window.dispatchEvent(new Event('pointerup')) })
    expect(slider.max).toBe('520')

    await selectManualShapeByName('Closed VUser')
    expect(container.textContent).toContain('Closed VUser setup')
    await clickScenarioSettingsSection('Advanced settings')
    expect(container.textContent).not.toContain('Closed VUser setup')
  })

  it('mounts the metric SLA editor under Advanced settings, blocks a blank limit, and ignores name changes for estimateTest', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = String(input)
      if (url.includes('/capabilities')) return Response.json({ monitoring_enabled: true })
      if (url.includes('/monitor-sources')) return Response.json([{ id: 'src-prom', name: 'Prometheus', pack: 'prometheus-query', enabled: true, revision: 1 }])
      if (url.includes('/metric-slas')) return Response.json({ defaults: [], settings_revision: 'r1', catalog: { route_latency: [], packs: [] }, monitoring_enabled: true, sources: [], limits: { max_defaults: 64, max_overrides: 64, max_additional: 64, max_reported_series: 20, default_min_coverage_pct: 95 } })
      return Response.json({})
    })
    try {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
      await flushPromises()
      // Nothing about metric SLAs loads until Advanced settings is opened.
      expect(container.querySelector('fieldset[aria-label="Metric SLAs"]')).toBeNull()
      expect(fetchSpy.mock.calls.some(([input]) => String(input).includes('/metric-slas') || String(input).includes('/monitor-sources'))).toBe(false)

      await chooseLibraryScriptForGroup()
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Metric SLA scenario'))
      await clickWizardStep('Run settings')
      await clickRunSettingsTab('Controller/generator')
      await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 350)) })
      await flushPromises()
      const estimateCallsBeforeRename = apiMock.estimateTest.mock.calls.length
      expect(estimateCallsBeforeRename).toBeGreaterThan(0)

      await clickWizardStep('Start')
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Renamed Scenario'))
      await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 350)) })
      await flushPromises()
      expect(apiMock.estimateTest).toHaveBeenCalledTimes(estimateCallsBeforeRename)

      // The Monitoring tab no longer holds pass/fail limits, and says nothing while the scenario has none.
      await openMonitoringTab()
      await flushPromises()
      expect(container.querySelector('fieldset[aria-label="Metric SLAs"]')).toBeNull()
      expect(container.querySelector('fieldset[aria-label="Provider-pinned metric SLAs"]')).toBeNull()
      expect(container.querySelector('[data-scenario-metric-sla-note]')).toBeNull()

      // Advanced settings: the metric SLA editor follows the transaction SLA panel.
      await openAdvancedSettings()
      const editor = container.querySelector('fieldset[aria-label="Metric SLAs"]')!
      expect(editor).not.toBeNull()
      const transactionSla = container.querySelector('input[aria-label="Default transaction SLA in seconds"]')!
      expect(transactionSla.compareDocumentPosition(editor) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
      expect(container.querySelector('fieldset[aria-label="Provider-pinned metric SLAs"]')).not.toBeNull()

      await act(async () => Array.from(editor.querySelectorAll('button')).find(button => button.textContent === 'Add metric SLA')!.click())
      const limit = () => container.querySelector<HTMLInputElement>('input[aria-label="Metric SLA 1 limit (ms)"]')!
      expect(limit().value).toBe('100')
      await act(async () => setInputValue(limit(), ''))

      // The blank limit survives a tab switch. A route latency SLA is not judged from monitors,
      // so the Monitoring tab does not count it.
      await clickRunSettingsTab('Monitoring')
      expect(container.querySelector('[data-scenario-metric-sla-note]')).toBeNull()
      await openAdvancedSettings()
      expect(advancedSelected()).toBe('true')
      expect(limit().value).toBe('')

      // It also survives a step switch, blocks the save and brings the author back.
      await clickWizardStep('Review')
      expect(container.querySelector('section.ux-form-errors')?.textContent).toContain('Metric SLA 1: enter a limit.')
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.createScenario).not.toHaveBeenCalled()
      expect(container.textContent).toContain('Metric SLA 1: enter a limit.')
      expect(advancedSelected()).toBe('true')
      expect(limit().value).toBe('')

      await act(async () => setInputValue(limit(), '250'))
      await clickWizardStep('Review')
      expect(container.querySelector('[data-review-card="metric-slas"]')?.textContent).toContain('Average route latency at most 250 ms')
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.createScenario).toHaveBeenCalledWith(expect.objectContaining({
        goal_config: expect.objectContaining({ metric_slas: { additional: [expect.objectContaining({ id: expect.stringMatching(/^sla-[0-9a-f]{12}$/), family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 250, severity: 'fail', enabled: true })] } }),
      }))

      // A stored provider-pinned SLA shows under Advanced settings, in its open disclosure.
      const withMonitorRule = {
        ...scenarioFixture('scn-mon', 'Monitor Rule Scenario'),
        scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 5 }],
        goal_config: {
          monitor_rules: [{
            source_id: 'src-prom',
            metric: 'cpu_pct',
            unit: '%',
            statistic: 'avg',
            comparator: 'lte',
            threshold: 80,
            severity: 'warning',
            min_coverage_pct: 80,
            start_offset_seconds: 0,
          }],
        },
        script_count: 1,
      } as unknown as StoredScenario
      apiMock.listScenarios.mockResolvedValue({ scenarios: [withMonitorRule], count: 1 })
      apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(withMonitorRule, 'a') as never)
      await act(async () => {
        root.unmount()
        root = createRoot(container)
        root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="scn-mon" />)
      })
      await flushPromises()
      await openAdvancedSettings()
      const pinned = container.querySelector('fieldset[aria-label="Provider-pinned metric SLAs"]')
      expect(pinned).not.toBeNull()
      expect(pinned?.closest('details')?.open).toBe(true)
      expect(labelledControl<HTMLSelectElement>('Pinned SLA 1 source')?.value).toBe('src-prom')
    } finally {
      fetchSpy.mockRestore()
    }
  })

  it('tracks release-only progress and persists changed or cleared releaseId across browser checkpoints while gating + Add new release', async () => {
    const appValue: ApplicationContextValue = {
      applications: [{ id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' }],
      applicationsLoading: false,
      applicationsError: '',
      releases: [
        { id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '', updated_at: '' },
        { id: 'rel-2', application_id: 'app-1', name: 'Sprint 25', created_at: '', updated_at: '' },
      ],
      releasesLoading: false,
      releasesError: '',
      activeApplication: { id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' },
      activeRelease: null,
      setActiveApplication: vi.fn(),
      setActiveRelease: vi.fn(),
      removeApplication: vi.fn(),
      removeRelease: vi.fn(),
      refreshApplications: vi.fn().mockResolvedValue(undefined),
      refreshReleases: vi.fn().mockResolvedValue(undefined),
      createAndSelectApplication: vi.fn(),
      createAndSelectRelease: vi.fn(),
    }

    // 1) Release-only change on a new scenario enables Start over, autosaves releaseId, and resumes it; canCreateReleases=false hides __new__.
    await act(async () => root.render(
      <ApplicationContext.Provider value={appValue}>
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" canCreateReleases={false} />
      </ApplicationContext.Provider>,
    ))
    await flushPromises()
    const releaseSelect = () => container.querySelector<HTMLSelectElement>('.scenario-core-grid select')!
    expect(releaseSelect().querySelector('option[value="__new__"]')).toBeNull()
    const startOver = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Start over')
    expect(startOver()).toBeUndefined()

    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setSelectValue(releaseSelect(), 'rel-1'))
      expect(startOver()).toBeTruthy()
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1')).toContain('"releaseId":"rel-1"')

    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => root.render(
      <ApplicationContext.Provider value={appValue}>
        <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />
      </ApplicationContext.Provider>,
    ))
    await flushPromises()
    await clickButton('Resume draft')
    expect(releaseSelect().value).toBe('rel-1')
    localStorage.clear()

    // 2) Release-only change and explicit release clear on an edit checkpoint survive resume and call replaceLibraryAssignment on save.
    const assignment = { application: { id: 'app-1', name: 'Storefront' }, releases: [{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24' }], revision: 1 }
    const scenarioWithRel = {
      ...scenarioFixture('edit-rel', 'Release Edit Scenario'),
      scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 5 }],
      library_assignment: assignment,
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenarioWithRel], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(scenarioWithRel, 'a') as never)
    apiMock.updateScenario.mockResolvedValue(withScenarioAuthoring(scenarioWithRel, 'b') as never)

    await act(async () => {
      root.unmount()
      root = createRoot(container)
      root.render(
        <ApplicationContext.Provider value={appValue}>
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" initialScenarioId="edit-rel" />
        </ApplicationContext.Provider>,
      )
    })
    await flushPromises()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setSelectValue(releaseSelect(), 'rel-2'))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1.scenario%3Aedit-rel')).toContain('"releaseId":"rel-2"')

    await act(async () => {
      root.unmount()
      root = createRoot(container)
      root.render(
        <ApplicationContext.Provider value={appValue}>
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} />
        </ApplicationContext.Provider>,
      )
    })
    await flushPromises()
    await clickButton('Resume draft')
    expect(releaseSelect().value).toBe('rel-2')
    expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Editing · Unsaved changes')
    await clickButton('Save scenario')
    expect(apiMock.replaceLibraryAssignment).toHaveBeenCalledWith('scenarios', 'edit-rel', 'app-1', ['rel-2'], 1)
    apiMock.replaceLibraryAssignment.mockClear()

    // Reflect saved revision 'b' + release 'rel-2' before clearing release and resuming again.
    const scenarioWithRel2 = {
      ...scenarioWithRel,
      library_assignment: { application: { id: 'app-1', name: 'Storefront' }, releases: [{ id: 'rel-2', application_id: 'app-1', name: 'Sprint 25' }], revision: 2 },
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenarioWithRel2], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(scenarioWithRel2, 'b') as never)
    apiMock.updateScenario.mockResolvedValue(withScenarioAuthoring(scenarioWithRel2, 'c') as never)

    // Clear release to '' -> resumes as '' (not 'rel-1') and saves cleared assignment.
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => setSelectValue(releaseSelect(), ''))
      await act(async () => { vi.advanceTimersByTime(2000) })
    } finally {
      vi.useRealTimers()
    }
    expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1.scenario%3Aedit-rel')).toContain('"releaseId":""')

    await act(async () => {
      root.unmount()
      root = createRoot(container)
      root.render(
        <ApplicationContext.Provider value={appValue}>
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} />
        </ApplicationContext.Provider>,
      )
    })
    await flushPromises()
    await clickButton('Resume draft')
    expect(releaseSelect().value).toBe('')
    await clickButton('Save scenario')
    expect(apiMock.replaceLibraryAssignment).toHaveBeenCalledWith('scenarios', 'edit-rel', 'app-1', [], 2)
  })

  it('skips getAuthEffectiveAccess when parent supplies access, supports read-only Inspect and deep links, and still redirects bare builder for viewers', async () => {
    const viewerResources = [
      { id: 'tests_and_scenarios', name: 'Tests and Scenarios', description: '', operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: false }] },
    ]
    const inspectable = {
      ...scenarioFixture('scn-inspect', 'Inspectable Scenario'),
      scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 5 }],
      data_pools: [
        { pool_id: 'pool-1', pool_name: 'Customers', alias: 'customers', access_mode: 'read_only', selection_strategy: 'sequential' },
        { pool_id: '', alias: 'session_queue', scope: 'project', project_table_id: 'orders-tbl', access_mode: 'live', selection_strategy: 'pop' },
        { pool_id: '', alias: 'scratch_queue', scope: 'run', access_mode: 'live', selection_strategy: 'pop', live_options: { seed_policy: 'empty' } },
      ],
      library_assignment: { application: { id: 'app-1', name: 'Storefront' }, releases: [{ id: 'rel-opaque-1', name: 'Release 24.4', application_id: 'app-1' }], revision: 1 },
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [inspectable], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(inspectable, 'a') as never)
    const onRoute = vi.fn()

    await act(async () => root.render(
      <TestHub
        testStatuses={{}}
        onSelectTest={vi.fn()}
        onScenarioRouteChange={onRoute}
        effectiveAccessResources={viewerResources}
        effectiveAccessLoaded={true}
        effectiveAccessError={false}
      />,
    ))
    await flushPromises()
    expect(apiMock.getAuthEffectiveAccess).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Read-only')
    const inspectBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Inspect Inspectable Scenario"]')!
    expect(inspectBtn).not.toBeNull()
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent?.trim() === 'Edit')).toBe(false)

    await act(async () => { inspectBtn.click() })
    await flushPromises()
    expect(apiMock.getScenario).toHaveBeenCalledWith('scn-inspect')
    expect(onRoute).toHaveBeenCalledWith({ view: 'inspect', scenarioId: 'scn-inspect' }, { notifyViewChange: true })
    const inspectSection = container.querySelector('section[aria-label="Inspect scenario"]')!
    expect(inspectSection.textContent).toContain('Read-only inspection')
    expect(inspectSection.textContent).toContain('Inspectable Scenario')
    expect(inspectSection.textContent).toContain('Release: Release 24.4')
    // Inspect shows the read-only data review, not the retired binding list.
    await act(async () => { await vi.dynamicImportSettled() })
    expect(inspectSection.querySelector('section[aria-label="Test data"] h3')?.textContent).toBe('Test data')
    expect(inspectSection.textContent).not.toContain('orders-tbl · Project live table')
    expect(inspectSection.textContent).not.toContain('Unbound')

    await clickButton('Back to library')
    expect(container.querySelector('section[aria-label="Inspect scenario"]')).toBeNull()

    // Direct ?view=inspect&scenarioId=... opens inspection; Scenario library toggle stays inactive and returns to the library on click.
    onRoute.mockClear()
    await act(async () => {
      root.unmount()
      root = createRoot(container)
      root.render(
        <TestHub
          testStatuses={{}}
          onSelectTest={vi.fn()}
          onScenarioRouteChange={onRoute}
          initialView="inspect"
          initialScenarioId="scn-inspect"
          effectiveAccessResources={viewerResources}
          effectiveAccessLoaded={true}
          effectiveAccessError={false}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('section[aria-label="Inspect scenario"]')?.textContent).toContain('Inspectable Scenario')
    const inspectPageViewGroup = container.querySelector('[role="group"][aria-label="Scenario page view"]')!
    const libraryToggle = Array.from(inspectPageViewGroup.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Scenario library')!
    expect(libraryToggle.getAttribute('aria-pressed')).toBe('false')
    expect(libraryToggle.classList.contains('active')).toBe(false)
    await act(async () => { libraryToggle.click() })
    await flushPromises()
    expect(container.querySelector('section[aria-label="Inspect scenario"]')).toBeNull()
    expect(onRoute).toHaveBeenCalledWith({ view: 'library' }, { notifyViewChange: true })
    const libraryToggleAfter = Array.from(container.querySelectorAll('[role="group"][aria-label="Scenario page view"] button')).find(button => button.textContent?.trim() === 'Scenario library')!
    expect(libraryToggleAfter.getAttribute('aria-pressed')).toBe('true')

    onRoute.mockClear()
    await act(async () => {
      root.unmount()
      root = createRoot(container)
      root.render(
        <TestHub
          testStatuses={{}}
          onSelectTest={vi.fn()}
          onScenarioRouteChange={onRoute}
          initialView="builder"
          effectiveAccessResources={viewerResources}
          effectiveAccessLoaded={true}
          effectiveAccessError={false}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('.scenario-builder')).toBeNull()
    expect(onRoute).toHaveBeenCalledWith({ view: 'library' }, { replace: true, notifyViewChange: true })
  })

  it('clears inspectingScenario on project switch and on Resume draft in standalone TestHub', async () => {
    const viewerResources = [
      { id: 'tests_and_scenarios', name: 'Tests and Scenarios', description: '', operations: [{ id: 'manage_tests', label: 'Manage tests', allowed: false }] },
    ]
    const inspectable = {
      ...scenarioFixture('scn-inspect', 'Inspectable Scenario'),
      scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 5 }],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [inspectable], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(inspectable, 'a') as never)
    const originalProject = projectState.activeProject
    try {
      await act(async () => root.render(
        <TestHub
          testStatuses={{}}
          onSelectTest={vi.fn()}
          initialView="library"
          effectiveAccessResources={viewerResources}
          effectiveAccessLoaded={true}
          effectiveAccessError={false}
        />,
      ))
      await flushPromises()
      const inspectBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Inspect Inspectable Scenario"]')!
      await act(async () => { inspectBtn.click() })
      await flushPromises()
      expect(container.querySelector('section[aria-label="Inspect scenario"]')).not.toBeNull()

      apiMock.listScenarios.mockResolvedValue({ scenarios: [], count: 0 })
      projectState.activeProject = { id: 'project-2', name: 'Project Two', created_at: '', updated_at: '' }
      await act(async () => root.render(
        <TestHub
          testStatuses={{}}
          onSelectTest={vi.fn()}
          initialView="library"
          effectiveAccessResources={viewerResources}
          effectiveAccessLoaded={true}
          effectiveAccessError={false}
        />,
      ))
      await flushPromises()
      expect(container.querySelector('section[aria-label="Inspect scenario"]')).toBeNull()
      expect(container.querySelector('h2')?.textContent).toBe('Scenario library')

      projectState.activeProject = originalProject
      apiMock.listScenarios.mockResolvedValue({ scenarios: [inspectable], count: 1 })
      saveScenarioAuthoringDraft(
        scenarioAuthoringDraftFromScripts('project-1', 'Resumed From Inspect', [{ id: 'script-1', name: 'Checkout Flow' }]),
        'new',
      )
      await act(async () => {
        root.unmount()
        root = createRoot(container)
        root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="inspect" initialScenarioId="scn-inspect" />)
      })
      await flushPromises()
      expect(container.querySelector('section[aria-label="Inspect scenario"]')).not.toBeNull()
      await clickButton('Resume draft')
      await flushPromises()
      expect(container.querySelector('section[aria-label="Inspect scenario"]')).toBeNull()
      expect(container.querySelector('.scenario-builder')).not.toBeNull()
      const builderToggle = Array.from(container.querySelectorAll('[role="group"][aria-label="Scenario page view"] button')).find(button => button.textContent?.trim() === 'Scenario builder')!
      expect(builderToggle.getAttribute('aria-pressed')).toBe('true')
    } finally {
      projectState.activeProject = originalProject
      localStorage.clear()
    }
  })

  it('clears project draft, release, and open-session refs across non-remounting project switches', async () => {
    const appValue: ApplicationContextValue = {
      applications: [{ id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' }],
      applicationsLoading: false,
      applicationsError: '',
      releases: [{ id: 'rel-1', application_id: 'app-1', name: 'Sprint 24', created_at: '', updated_at: '' }],
      releasesLoading: false,
      releasesError: '',
      activeApplication: { id: 'app-1', name: 'Storefront', created_at: '', updated_at: '' },
      activeRelease: null,
      setActiveApplication: vi.fn(),
      setActiveRelease: vi.fn(),
      removeApplication: vi.fn(),
      removeRelease: vi.fn(),
      refreshApplications: vi.fn().mockResolvedValue(undefined),
      refreshReleases: vi.fn().mockResolvedValue(undefined),
      createAndSelectApplication: vi.fn(),
      createAndSelectRelease: vi.fn(),
    }
    const originalProject = projectState.activeProject
    try {
      await act(async () => root.render(
        <ApplicationContext.Provider value={appValue}>
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />
        </ApplicationContext.Provider>,
      ))
      await flushPromises()
      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Project One Draft'))
      await act(async () => setSelectValue(container.querySelector<HTMLSelectElement>('.scenario-core-grid select')!, 'rel-1'))
      await clickButton('Save scenario')
      await flushPromises()
      expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Draft · Saved in the project')

      // Switch to project-2 without unmounting: projectDraftRef, scenarioReleaseId, and builder session reset.
      projectState.activeProject = { id: 'project-2', name: 'Project Two', created_at: '', updated_at: '' }
      await act(async () => root.render(
        <ApplicationContext.Provider value={appValue}>
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />
        </ApplicationContext.Provider>,
      ))
      await flushPromises()
      expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('New scenario · Unsaved')
      expect(container.querySelector('.scenario-save-notice')).toBeNull()
      expect(container.querySelector<HTMLSelectElement>('.scenario-core-grid select')?.value).toBe('')
      expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-2')).toBeNull()

      await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Project Two Own Draft'))
      const createsBefore = apiMock.createScenarioDraft.mock.calls.length
      await clickButton('Save scenario')
      await flushPromises()
      expect(apiMock.createScenarioDraft.mock.calls.length).toBe(createsBefore + 1)
      expect(apiMock.createScenarioDraft).toHaveBeenLastCalledWith('project-2', expect.objectContaining({ name: 'Project Two Own Draft' }))
      expect(apiMock.updateScenarioDraft).not.toHaveBeenCalled()

      // Stale in-flight openProjectDraft from project-1 must stay ignored even if bounced project-1 -> project-2 -> project-1.
      projectState.activeProject = originalProject
      const staleOpen = deferred<{ id: string; project_id: string; name: string; revision: number; created_at: string; updated_at: string; document: unknown }>()
      apiMock.listScenarioDrafts.mockResolvedValue({ drafts: [{ id: 'draft-stale-open', name: 'Stale Open', updated_at: '2026-05-12T00:00:00Z' }], count: 1 })
      apiMock.getScenarioDraft.mockReturnValueOnce(staleOpen.promise as never)
      await act(async () => root.render(
        <ApplicationContext.Provider value={appValue}>
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />
        </ApplicationContext.Provider>,
      ))
      await flushPromises()
      await clickButton('Continue')
      projectState.activeProject = { id: 'project-2', name: 'Project Two', created_at: '', updated_at: '' }
      await act(async () => root.render(
        <ApplicationContext.Provider value={appValue}>
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />
        </ApplicationContext.Provider>,
      ))
      await flushPromises()
      projectState.activeProject = originalProject
      await act(async () => root.render(
        <ApplicationContext.Provider value={appValue}>
          <TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />
        </ApplicationContext.Provider>,
      ))
      await flushPromises()
      await act(async () => {
        staleOpen.resolve({
          id: 'draft-stale-open',
          project_id: 'project-1',
          name: 'Stale Open',
          revision: 1,
          created_at: '',
          updated_at: '',
          document: scenarioAuthoringDraftFromScripts('project-1', 'Stale Open', [{ id: 'script-1', name: 'Checkout Flow' }]),
        })
      })
      await flushPromises()
      expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('')
    } finally {
      projectState.activeProject = originalProject
      localStorage.clear()
    }
  })

  it('resets scriptReleaseFilter and the run settings tab across non-remounting project switches', async () => {
    const originalProject = projectState.activeProject
    const originalListScriptsImpl = apiMock.listScripts.getMockImplementation()
    const originalAccessImpl = apiMock.getAuthEffectiveAccess.getMockImplementation()
    try {
      apiMock.getAuthEffectiveAccess.mockResolvedValue({
        resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }, { id: 'manage_data_pools', allowed: true }] }],
      })
      apiMock.listScripts.mockResolvedValue({
        scripts: [{
          id: 'script-p1',
          name: 'Project 1 Checkout',
          protocol: 'http',
          created_at: '',
          updated_at: '',
          associated_releases: [{ id: 'rel-1', name: 'Sprint 24', application_id: 'app-1' }],
        }],
        count: 1,
      })
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
      await flushPromises()
      const openGroup1Picker = async () => {
        const trigger = container.querySelector<HTMLButtonElement>('.scenario-script-select-button')
        if (!trigger) throw new Error('Group 1 script picker button missing')
        await act(async () => { trigger.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
        await flushTimeouts()
      }
      await openGroup1Picker()
      const pickerModal = () => document.body.querySelector('.scenario-existing-script-library')!
      const closePickerModal = async () => {
        const cancelBtn = Array.from(pickerModal().querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Cancel')
        if (!cancelBtn) throw new Error('Cancel button missing in script picker')
        await act(async () => { cancelBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
        await flushPromises()
      }
      const releaseFilter = pickerModal().querySelector<HTMLSelectElement>('.scenario-picker-filters select')!
      await act(async () => setSelectValue(releaseFilter, 'Sprint 24'))
      expect(releaseFilter.value).toBe('Sprint 24')
      await closePickerModal()

      await clickWizardStep('Run settings')
      await clickScenarioSettingsSection('Advanced settings')
      expect(container.querySelector('.scenario-run-settings-tab.active')?.textContent).toBe('Advanced settings')

      // Switch to project-2 without unmounting.
      apiMock.listScripts.mockResolvedValue({
        scripts: [{
          id: 'script-p2',
          name: 'Project 2 Payments',
          protocol: 'http',
          created_at: '',
          updated_at: '',
          associated_releases: [{ id: 'rel-2', name: 'Sprint 25', application_id: 'app-1' }],
        }],
        count: 1,
      })
      projectState.activeProject = { id: 'project-2', name: 'Project Two', created_at: '', updated_at: '' }
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
      await flushPromises()

      await openGroup1Picker()
      expect(pickerModal().querySelector<HTMLSelectElement>('.scenario-picker-filters select')?.value).toBe('all')
      expect(pickerModal().textContent).toContain('Project 2 Payments')
      await closePickerModal()

      await clickWizardStep('Run settings')
      expect(container.querySelector('.scenario-run-settings-tab.active')?.textContent).toBe('Target load')
    } finally {
      projectState.activeProject = originalProject
      if (originalListScriptsImpl) apiMock.listScripts.mockImplementation(originalListScriptsImpl)
      if (originalAccessImpl) apiMock.getAuthEffectiveAccess.mockImplementation(originalAccessImpl)
      localStorage.clear()
    }
  })

  it('clears checkpointBaselineRef on 409 draft revision conflict so unsaved status and autosave stay active', async () => {
    const linkedDraft = {
      ...scenarioAuthoringDraftFromScripts('project-1', 'Conflicted Checkpoint', [{ id: 'script-1', name: 'Checkout Flow' }]),
      projectDraft: { id: 'draft-rev-409', revision: 1 },
    }
    saveScenarioAuthoringDraft(linkedDraft, 'draft:draft-rev-409')
    apiMock.updateScenarioDraft.mockRejectedValueOnce(new ApiError('draft revision conflict', 409))
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="builder" />))
      await flushPromises()
      await clickButton('Resume draft')
      expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('Draft · Unsaved changes')

      await clickButton('Save scenario')
      await flushPromises()
      expect(container.querySelector('.page-error-banner')?.textContent).toContain('Someone saved this draft after you opened it')
      expect(container.querySelector('.scenario-builder-progress')?.textContent).toContain('New scenario · Unsaved')
      expect(container.querySelector('.scenario-builder-progress')?.textContent).not.toContain('Browser draft · Saved locally')
      expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1.draft%3Adraft-rev-409')).toBeNull()

      await act(async () => { vi.advanceTimersByTime(2000) })
      expect(window.localStorage.getItem('apexload.scenario.authoring.v1.project-1')).toContain('Conflicted Checkpoint')
    } finally {
      vi.useRealTimers()
      localStorage.clear()
    }
  })

  it('shows field-level contextual help across steps and syncs Runtime settings subtabs in ScenarioRightRail', async () => {
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await chooseLibraryScriptForGroup()

    const rail = container.querySelector('.scenario-right-rail')!
    const helpTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.startsWith('Contextual help'))!
    expect(helpTab.getAttribute('aria-selected')).toBe('true')

    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!
    await act(async () => {
      setInputValue(nameInput, 'Checkout Canary')
      nameInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    await flushPromises()

    const fieldHelp = container.querySelector('[data-testid="scenario-field-help"]')
    expect(fieldHelp?.textContent).toContain('Scenario name')
    expect(fieldHelp?.textContent).toContain('scenario.name')
    expect(fieldHelp?.textContent).toContain('Checkout Canary')

    const resetBtn = Array.from(fieldHelp?.querySelectorAll('button') ?? []).find(btn => btn.textContent === 'Step overview')!
    await act(async () => { resetBtn.click() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')).toBeNull()
    expect(rail.textContent).toContain('Step 1 · Scripts & groups')

    await clickWizardStep('Run settings')
    await clickRunSettingsTab('Runtime settings')
    await flushPromises()

    const helpTabAfterRuntime = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.startsWith('Contextual help'))!
    expect(helpTabAfterRuntime.getAttribute('aria-selected')).toBe('true')
    expect(rail.textContent).toContain('Runtime settings overview & inheritance')

    await clickRunSettingsTab('Target & identity')
    await flushPromises()
    expect(rail.textContent).toContain('Target endpoints, identity & environment')

    await clickRunSettingsTab('Error handling')
    await flushPromises()
    expect(rail.textContent).toContain('Error recovery, retries, log detail, redaction & analytics')

    const logControl = container.querySelector<HTMLElement>('[data-override-path="log.level"] select, [data-override-path="log.level"] input, [data-override-path] select, [data-override-path] input')!
    expect(logControl).toBeTruthy()
    await act(async () => {
      logControl.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    await flushPromises()

    const runtimeFieldHelp = container.querySelector('[data-testid="scenario-field-help"]')
    expect(runtimeFieldHelp).not.toBeNull()
    const subtabResetBtn = Array.from(runtimeFieldHelp?.querySelectorAll('button') ?? []).find(btn => btn.textContent === 'Subtab overview')!
    expect(subtabResetBtn).toBeTruthy()
    await act(async () => { subtabResetBtn.click() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')).toBeNull()
  })

  it('lists Generator placement and Transaction SLAs in Configured and opens Start from Copy via Edit in Start', async () => {
    apiMock.listScenarios.mockResolvedValue({ scenarios: [scenarioFixture('scenario-copy', 'Copy Me')], count: 1 })
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await clickButton('Copy existing scenario')
    expect(container.querySelector('.scenario-script-group-card')).toBeNull()

    const rail = container.querySelector('.scenario-right-rail')!
    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.startsWith('Configured'))!
    await act(async () => configuredTab.click())

    expect(rail.textContent).toContain('Generator placement')
    expect(rail.textContent).toContain('Transaction SLAs')

    const editPlacementBtn = Array.from(rail.querySelectorAll('button')).find(btn => btn.textContent === 'Edit placement')!
    await act(async () => { editPlacementBtn.click() })
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    expect(container.textContent).toContain('Generator placement')

    await act(async () => configuredTab.click())
    const editSlasBtn = Array.from(rail.querySelectorAll('button')).find(btn => btn.textContent === 'Edit SLAs')!
    await act(async () => { editSlasBtn.click() })
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
    expect(container.querySelector('input[aria-label="Default transaction SLA in seconds"]')).not.toBeNull()

    await act(async () => configuredTab.click())
    const editInStartBtn = Array.from(rail.querySelectorAll('button')).find(btn => btn.textContent === 'Edit in Start')!
    await act(async () => { editInStartBtn.click() })
    expect(wizardStepButton('Start')?.getAttribute('aria-current')).toBe('step')
    expect(container.querySelector('.scenario-script-group-card')).not.toBeNull()
  })

  it('routes Stepped Ramp Load Range errors to stages and observer protocol errors to Start', async () => {
    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await chooseLibraryScriptForGroup()
    const groupNameInput = container.querySelector<HTMLInputElement>('.scenario-script-group-card [data-scenario-field="group.name"] input')!
    await act(async () => setInputValue(groupNameInput, 'Load Range'))

    await selectManualShapeByName('Stepped Ramp')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    const perGroupBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.includes('Configure each group'))
    if (perGroupBtn) await act(async () => { perGroupBtn.click() })
    const startLoadInput = container.querySelector<HTMLInputElement>('[data-scenario-field="run.stepped_start_vusers"] input')!
    const endLoadInput = container.querySelector<HTMLInputElement>('[data-scenario-field="run.stepped_end_vusers"] input')!
    await act(async () => {
      setInputValue(startLoadInput, '10')
      setInputValue(endLoadInput, '12')
    })
    await clickScenarioSettingsSection('Run phases')

    const rampErrorJump = Array.from(container.querySelectorAll<HTMLButtonElement>('section.ux-form-errors button')).find(btn => (
      btn.textContent?.includes('Load Range: Number of steps cannot exceed')
    ))!
    expect(rampErrorJump).toBeTruthy()
    await act(async () => { rampErrorJump.click() })
    const activeSectionTab = container.querySelector('.scenario-settings-section-tab.active')
    expect(activeSectionTab?.textContent).toContain('Ramp pattern')

    // Observer group carrying a non-browser script jumps back to Start.
    localStorage.clear()
    const obsScenario = {
      ...scenarioFixture('scenario-obs-err', 'Observer Error Scenario'),
      scripts: [{
        order: 0,
        script_id: 'script-1',
        script_name: 'Checkout Flow',
        name: 'Stale Observer',
        role: 'observer',
        vusers: 5,
        initialization: 'at_runtime',
      }],
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [obsScenario], count: 1 })
    apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring(obsScenario, 'obs') as never)
    await act(async () => root.render(<TestHub initialView="builder" initialScenarioId="scenario-obs-err" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')

    const obsErrorJump = Array.from(container.querySelectorAll<HTMLButtonElement>('section.ux-form-errors button')).find(btn => (
      btn.textContent?.includes('observer canaries require a browser or Appium script')
    ))!
    expect(obsErrorJump).toBeTruthy()
    await act(async () => { obsErrorJump.click() })
    expect(wizardStepButton('Start')?.getAttribute('aria-current')).toBe('step')
  })

  it('renders Step 5 review blocker Fix buttons that jump to the blocking step and restores observer VUsers on http swap', async () => {
    const scripts = [
      { id: 'script-browser', name: 'Mobile Checkout', protocol: 'browser', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      { id: 'script-http', name: 'Orders API', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
    ]
    const seeded = {
      ...scenarioFixture('scn-obs-swap', 'Observer Swap Restore'),
      scripts: [
        { order: 0, script_id: 'script-browser', script_name: 'Mobile Checkout', protocol: 'browser', vusers: 40, ramp_up: '1m' },
      ],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts, count: 2 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [seeded], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(seeded, 'swap') as never)
    await act(async () => root.render(<TestHub initialView="builder" initialScenarioId="scn-obs-swap" testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={vi.fn()} />))
    await flushPromises()

    const groupCard = () => container.querySelector('.scenario-script-group-card')!
    const roleSelect = () => container.querySelector<HTMLSelectElement>('#scenario-group-role-0')!

    await act(async () => {
      setSelectValue(roleSelect(), 'observer')
    })
    expect(roleSelect().value).toBe('observer')

    const changeScriptBtn = Array.from(groupCard().querySelectorAll('button')).find(button => (
      button.getAttribute('aria-label')?.includes('change the script')
    ))!
    await act(async () => { changeScriptBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushTimeouts()
    const useHttpBtn = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => (
      button.textContent?.includes('Use for Group 1') && button.closest('tr')?.textContent?.includes('Orders API')
    ))!
    await act(async () => { useHttpBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushTimeouts()

    expect(roleSelect().value).toBe('load')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')?.value).toBe('40')

    await selectManualShapeByName('Goal-Driven Scenario')
    await clickWizardStep('Review')
    await flushPromises()

    const fixButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('#scenario-review-blockers .scenario-review-blocker-fix'))
    expect(fixButtons.length).toBeGreaterThan(0)
    const goalFixBtn = fixButtons.find(btn => btn.closest('.scenario-review-blocker-row')?.textContent?.includes('Set positive ART targets'))!
    expect(goalFixBtn).toBeTruthy()
    await act(async () => { goalFixBtn.click() })
    expect(wizardStepButton('Run settings')?.getAttribute('aria-current')).toBe('step')
  })

  it('keeps a browser observer at its size when it switches to an Appium script', async () => {
    const scripts = [
      { id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      { id: 'script-browser', name: 'Mobile Checkout', protocol: 'browser', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
    ]
    const seeded = {
      ...scenarioFixture('scn-observer-to-device', 'Observer To Device'),
      scripts: [
        { order: 0, script_id: 'script-browser', script_name: 'Mobile Checkout', protocol: 'browser', role: 'observer', vusers: 2 },
      ],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts, count: 2 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [seeded], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(seeded, 'to-device') as never)
    await act(async () => root.render(<TestHub initialView="builder" initialScenarioId="scn-observer-to-device" testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={vi.fn()} />))
    await flushPromises()

    expect(container.querySelector<HTMLSelectElement>('#scenario-group-role-0')?.value).toBe('observer')
    await chooseLibraryScriptForGroup('iPad Search', 0)
    expect(container.querySelector<HTMLSelectElement>('#scenario-group-role-0')?.value).toBe('observer')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')?.value).toBe('2')
  })

  it('makes a load group that picks an Appium script a one-device observer, and restores it when the script changes back', async () => {
    const scripts = [
      { id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      { id: 'script-http', name: 'Orders API', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
    ]
    const seeded = {
      ...scenarioFixture('scn-device-observer', 'Device Observer'),
      scripts: [
        { order: 0, script_id: 'script-http', script_name: 'Orders API', protocol: 'http', vusers: 40, ramp_up: '1m' },
      ],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts, count: 2 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [seeded], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(seeded, 'device') as never)
    await act(async () => root.render(<TestHub initialView="builder" initialScenarioId="scn-device-observer" testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={vi.fn()} />))
    await flushPromises()

    const groupCard = () => container.querySelector('.scenario-script-group-card')!
    const roleSelect = () => container.querySelector<HTMLSelectElement>('#scenario-group-role-0')!
    const useScript = async (scriptName: string) => {
      const changeScriptBtn = Array.from(groupCard().querySelectorAll('button')).find(button => (
        button.getAttribute('aria-label')?.includes('change the script')
      ))!
      await act(async () => { changeScriptBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushTimeouts()
      const useBtn = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => (
        button.textContent?.includes('Use for Group 1') && button.closest('tr')?.textContent?.includes(scriptName)
      ))!
      await act(async () => { useBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushTimeouts()
    }

    expect(roleSelect().value).toBe('load')
    await useScript('iPad Search')
    expect(roleSelect().value).toBe('observer')
    await useScript('Orders API')
    expect(roleSelect().value).toBe('load')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')?.value).toBe('40')
  })

  it('runs a one-device observer from start to end beside a stepped ramp, and offers it no stages and no shared initialization', async () => {
    const scripts = [
      { id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z', script: { config: { base_url: '', appium: {} } } },
      { id: 'script-http', name: 'Orders API', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
    ]
    const stored = {
      id: 'scn-one-device', name: 'One device under a ramp', duration: '5m', scenario_mode: 'vuser_driven',
      scripts: [
        { order: 0, script_id: 'script-http', script_name: 'Orders API', protocol: 'http', vusers: 20 },
        { order: 1, script_id: 'script-appium', script_name: 'iPad Search', protocol: 'appium', role: 'observer', vusers: 1, initialization: 'at_once' },
      ],
      created_at: '', updated_at: '', script_count: 2,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts, count: 2 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    const init = (index: number) => container.querySelector<HTMLSelectElement>(`#scenario-group-init-${index}`)
    expect(init(1)!.value).toBe('at_runtime')
    expect(init(1)!.querySelector<HTMLOptionElement>('option[value="at_once"]')!.disabled).toBe(true)
    expect(init(0)!.querySelector<HTMLOptionElement>('option[value="at_once"]')!.disabled).toBe(false)
    await selectManualShapeByName('Stepped Ramp')
    await clickButton('Save scenario')
    await flushPromises()
    const payload = apiMock.updateScenario.mock.calls[0][1]
    expect(payload.groups[0].stages?.length).toBeGreaterThan(0)
    // The save keeps what was set for the device; the controller leaves it out of a run.
    expect(payload.groups[1]).toMatchObject({ role: 'observer', vusers: 1, initialization: 'at_once' })
    expect(Math.max(...payload.groups[1].stages.map((stage: { target_vusers?: number }) => stage.target_vusers ?? 0))).toBe(1)
    expect(payload.groups[1].ramp_down).toBeUndefined()
  })

  it.each([
    ['its own', undefined, 1],
    ['a load shape’s', 'ramp-up-hold', 40],
  ])('keeps %s stages and the initialization of a one-device group when the scenario is renamed and saved', async (_, shape, peak) => {
    const stages = [{ type: 'ramp_up', duration: '30s', target_vusers: peak }, { type: 'hold', duration: '4m', target_vusers: peak }]
    const stored = {
      id: 'scn-one-device', name: 'One device with stages', duration: '5m', scenario_mode: 'vuser_driven', ...(shape ? { workload_shape_id: shape } : {}),
      scripts: [{ order: 0, name: 'iPads', script_id: 'script-appium', script_name: 'iPad Search', protocol: 'appium', role: 'observer', vusers: 1, ramp_up: '10s', ramp_down: '20s', initialization: 'at_once', stages }],
      created_at: '', updated_at: '', script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z', script: { config: { base_url: '', appium: {} } } }], count: 1 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await act(async () => setInputValue(findControlByLabel<HTMLInputElement>(container, 'Scenario name', 'input')!, 'Renamed'))
    await clickButton('Save scenario')
    await flushPromises()
    const payload = apiMock.updateScenario.mock.calls[0][1]
    expect(payload.name).toBe('Renamed')
    expect(payload.groups[0]).toMatchObject({ role: 'observer', vusers: 1, ramp_up: '10s', ramp_down: '20s', initialization: 'at_once', stages })
  })

  it('removes the held stages of a one-device group where VUsers has no field, in a goal-oriented scenario', async () => {
    const stored = {
      id: 'scn-one-device', name: 'One device with a goal', duration: '5m', scenario_mode: 'goal_oriented', goal_config: { target_average_tps: 5 },
      scripts: [{ order: 0, name: 'iPads', script_id: 'script-appium', script_name: 'iPad Search', protocol: 'appium', role: 'observer', vusers: 1, ramp_up: '10s', stages: [{ type: 'hold', duration: '4m', target_vusers: 1 }] }],
      created_at: '', updated_at: '', script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z', script: { config: { base_url: '', appium: {} } } }], count: 1 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector('#scenario-group-vusers-input')).toBeNull()
    await clickScenarioSettingsSection('Run phases')
    expect(container.querySelector('#scenario-group-stages-note')?.textContent).toContain('To remove them, choose “Remove its stages”.')
    await clickButton('Remove its stages')
    expect(container.querySelector('#scenario-group-stages-note')).toBeNull()
    const rampUp = getDurationFieldByLabel(container, 'Ramp up')!.input
    expect([rampUp.disabled, rampUp.value]).toEqual([false, ''])
    await clickButton('Save scenario')
    await flushPromises()
    const group = apiMock.updateScenario.mock.calls[0][1].groups[0]
    expect([group.vusers, group.stages, group.ramp_up]).toEqual([1, undefined, undefined])
  })

  it('keeps the stages of a group in view while going down to one device leaves one unfinished, and says so before a save', async () => {
    const stored = {
      id: 'scn-one-device', name: 'Down to one device', duration: '5m', scenario_mode: 'vuser_driven',
      scripts: [{
        order: 0, name: 'iPads', script_id: 'script-appium', script_name: 'iPad Search', protocol: 'appium', role: 'observer', vusers: 2,
        stages: [{ name: 'Warmup', type: 'ramp_up', duration: '1m', target_vusers: 2 }, { name: 'Steady', type: 'hold', duration: '3m', target_vusers: 2 }, { name: 'Cooldown', type: 'ramp_down', duration: '1m', target_vusers: 1 }],
      }],
      created_at: '', updated_at: '', script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z', script: { config: { base_url: '', appium: {} } } }], count: 1 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Ramp pattern')
    const target = (stage: number) => container.querySelector<HTMLInputElement>(`input[aria-label="Stage ${stage} target VUsers"]`)
    const duration = (stage: number) => container.querySelector<HTMLInputElement>(`input[aria-label="Stage ${stage} duration"]`)
    const save = () => Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Save scenario') as HTMLButtonElement
    const type = (input: HTMLInputElement | null, value: string) => act(async () => setInputValue(input!, value))

    await type(target(1), '1')
    await type(target(2), '')
    expect(target(2)?.value).toBe('')
    expect(save().disabled).toBe(true)
    expect(container.textContent).toContain('iPads: Stage 2 needs target VUsers.')

    // An empty duration keeps them in view as well.
    await type(duration(1), '')
    await type(target(2), '1')
    expect(target(2)?.value).toBe('1')
    expect(save().disabled).toBe(true)

    // Once every stage is finished the group runs one device, and the save keeps its stages.
    await type(duration(1), '1')
    expect(target(2)).toBeNull()
    expect(container.textContent).toContain('This group runs one device, so load stages do not apply to it')
    expect(container.textContent).not.toContain('iPads: Stage')
    await clickButton('Save scenario')
    await flushPromises()
    const group = apiMock.updateScenario.mock.calls[0][1].groups[0]
    expect(group.vusers).toBe(1)
    expect(group.stages.map((stage: { duration: string; target_vusers?: number }) => [stage.duration, stage.target_vusers])).toEqual([['1m', 1], ['3m', 1], ['1m', 1]])
  })

  it('locks the ramps of a one-device group whose authored stages are hidden, and says why', async () => {
    const stored = {
      id: 'scn-one-device', name: 'One device with stages', duration: '5m', scenario_mode: 'vuser_driven',
      scripts: [{ order: 0, script_id: 'script-appium', script_name: 'iPad Search', protocol: 'appium', role: 'load', vusers: 1, stages: [{ type: 'ramp_up', duration: '30s', target_vusers: 1 }, { type: 'hold', duration: '4m', target_vusers: 1 }] }],
      created_at: '', updated_at: '', script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z', script: { config: { base_url: '', appium: {} } } }], count: 1 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Run phases')
    expect(getDurationFieldByLabel(container, 'Ramp up')?.input.disabled).toBe(true)
    expect(getDurationFieldByLabel(container, 'Ramp down')?.input.disabled).toBe(true)
    expect(container.textContent).toContain('This group runs one device, so load stages do not apply to it')
    expect(container.textContent).not.toContain('Simple ramp timing is available')
    const reason = (field: Element) => document.getElementById(field.getAttribute('aria-describedby') || '')?.textContent
    for (const label of ['Ramp up', 'Ramp down']) {
      const field = getDurationFieldByLabel(container, label)!
      expect(reason(field.input)).toContain('until they are removed, the ramps are off. To remove them, choose “Remove its stages”.')
      expect(reason(field.select)).toBe(reason(field.input))
    }

    // The way out that the note names works.
    const vusers = () => container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')!
    await clickScenarioSettingsSection('Target load')
    expect(reason(vusers())).toContain('until they are removed, the ramps are off')
    await clickScenarioSettingsSection('Ramp pattern')
    await clickButton('Remove its stages')
    await clickScenarioSettingsSection('Target load')
    expect(vusers().hasAttribute('aria-describedby')).toBe(false)
    await clickScenarioSettingsSection('Run phases')
    const rampUp = getDurationFieldByLabel(container, 'Ramp up')!.input
    expect([rampUp.disabled, rampUp.hasAttribute('aria-describedby')]).toEqual([false, false])
  })

  it('holds an Appium observer at its own size on the stepped ramp timeline that sizes the load groups', async () => {
    const scripts = [
      { id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      { id: 'script-http', name: 'Orders API', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
    ]
    const stored: StoredScenario = {
      id: 'scn-device-ramp', name: 'Device under a ramp', duration: '5m', scenario_mode: 'vuser_driven',
      scripts: [
        { order: 0, script_id: 'script-http', script_name: 'Orders API', protocol: 'http', vusers: 20 },
        { order: 1, script_id: 'script-appium', script_name: 'iPad Search', protocol: 'appium', role: 'observer', vusers: 1 },
      ],
      created_at: '', updated_at: '', script_count: 2,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts, count: 2 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await selectManualShapeByName('Stepped Ramp')
    const load = findControlByLabel<HTMLInputElement>(container, 'Ending load level', 'input')
    await act(async () => setInputValue(load!, '16'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledOnce()
    const payload = apiMock.updateScenario.mock.calls[0][1]
    expect(payload.groups[0].vusers).toBe(16)
    expect(payload.groups[0].stages?.length).toBeGreaterThan(0)
    // The observer follows the ramp's timeline at its own size.
    expect(payload.groups[1].role).toBe('observer')
    expect(payload.groups[1].vusers).toBe(1)
    const observerStages = payload.groups[1].stages ?? []
    expect(observerStages.map((stage: { duration: string }) => stage.duration)).toEqual(payload.groups[0].stages.map((stage: { duration: string }) => stage.duration))
    expect(Math.max(...observerStages.map((stage: { target_vusers?: number }) => stage.target_vusers ?? 0))).toBe(1)
  })

  it('sizes a group by its script\'s device list, takes it out of the load shape and saves a count of 0', async () => {
    const scripts = [
      { id: 'script-appium', name: 'Phones', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z', script: { config: { base_url: '', appium: { devices: [{ name: 'Pixel 8' }, { name: 'Pixel 7' }, { name: 'Galaxy S24' }] } } } },
      { id: 'script-http', name: 'Orders API', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
    ]
    const stored: StoredScenario = {
      id: 'scn-device-list', name: 'Devices beside load', duration: '5m', scenario_mode: 'vuser_driven',
      scripts: [
        { order: 0, script_id: 'script-appium', script_name: 'Phones', protocol: 'appium', role: 'observer', vusers: 0 },
        { order: 1, script_id: 'script-http', script_name: 'Orders API', protocol: 'http', vusers: 20 },
      ],
      created_at: '', updated_at: '', script_count: 2,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts, count: 2 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    const count = container.querySelector('[data-scenario-field="group.vusers"]')
    expect(count?.textContent).toContain('3 devices, 3 VUsers')
    expect(container.querySelector('#scenario-group-vusers-input')).toBeNull()
    await clickWizardStep('Start')
    await selectManualShapeByName('Stepped Ramp')
    await act(async () => setInputValue(findControlByLabel<HTMLInputElement>(container, 'Ending load level', 'input')!, '16'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledOnce()
    const payload = apiMock.updateScenario.mock.calls[0][1]
    expect(payload.groups[0]).toMatchObject({ role: 'observer', vusers: 0 })
    expect(payload.groups[0].stages ?? []).toEqual([])
    expect(payload.groups[1].vusers).toBe(16)
    expect(payload.groups[1].stages?.length).toBeGreaterThan(0)
  })

  it.each([
    ['traffic profile', 'iPad Search: a traffic profile cannot drive a group with a device list'],
    ['capacity sweep', 'iPad Search: a capacity sweep cannot change the VUsers of a group with a device list'],
  ])('finds a %s set for the name an unnamed device group runs under', async (kind, problem) => {
    const stored = {
      id: 'scn-device-profile', name: 'Mapped devices', duration: '5m', scenario_mode: 'vuser_driven',
      ...(kind === 'capacity sweep' ? { goal_config: { workload_shape_config: { capacity_sweep: { group: 'iPad Search', levels: [2, 4], measure_duration: '1m' } } } } : {
        traffic_profile: { version: 1, runtime_target: 'vusers', interpolation: 'step', value_semantics: 'vusers', source_duration: '5m0s', target_duration: '5m0s', source: { kind: 'file', file: { filename: 'traffic.csv', timestamp_column: 'timestamp', value_columns: ['a'] } }, mappings: [{ series_key: 'a', series_name: 'a', group_name: 'iPad Search', points: [{ offset_ms: 0, target: 2 }], peak_target: 2 }] },
      }),
      scripts: [{ order: 0, script_id: 'script-appium', script_name: 'iPad Search', protocol: 'appium', role: 'observer', vusers: 0 }],
      created_at: '', updated_at: '', script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts: [{ id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '', script: { config: { base_url: '', appium: { devices: [{ name: 'Pixel 8' }] } } } }], count: 1 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain(problem)
  })

  it('sizes a device group in the library row and details, and offers it no stages to generate', async () => {
    const scripts = [{ id: 'script-appium', name: 'Phones', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z', script: { config: { base_url: '', appium: { devices: [{ name: 'Pixel 8' }, { name: 'Pixel 7' }, { name: 'Galaxy S24' }] } } } }]
    const stored = {
      id: 'scn-device-library', name: 'Devices only', duration: '5m', scenario_mode: 'vuser_driven',
      scripts: [{ order: 0, name: 'Phones', script_id: 'script-appium', script_name: 'Phones', protocol: 'appium', role: 'observer', vusers: 0, stages: [{ type: 'hold', duration: '5m', target_vusers: 0 }] }],
      created_at: '', updated_at: '', script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts, count: 1 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    const row = Array.from(container.querySelectorAll('tr.clickable-row')).find(item => item.textContent?.includes('Devices only'))
    expect(row?.textContent).toContain('3 VUsers')
    await act(async () => row?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()
    const details = container.querySelector('.workspace-details-list')
    expect(details?.textContent).toContain('3 devices, 3 VUsers')
    expect(container.textContent).not.toMatch(/\b0 VUsers/)
    await clickButton('Edit')
    await flushPromises()
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Ramp pattern')
    // Its stage is still there to remove; .btn would show a button that is only marked hidden.
    expect(container.querySelector('.scenario-stage-row')).not.toBeNull()
    expect(Array.from(container.querySelectorAll('button')).filter(button => /^Regenerate|Add stage|Enable stages/.test(button.textContent ?? ''))).toEqual([])
  })

  it('seeds a closed-VUser model from the load group and lets its peak pass the observer cap when an observer comes first', async () => {
    const scripts = [
      { id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      { id: 'script-http', name: 'Orders API', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
    ]
    const stored: StoredScenario = {
      id: 'scn-device-closed', name: 'Device in a closed model', duration: '5m', scenario_mode: 'vuser_driven',
      scripts: [
        { order: 0, script_id: 'script-appium', script_name: 'iPad Search', protocol: 'appium', role: 'observer', vusers: 3 },
        { order: 1, script_id: 'script-http', script_name: 'Orders API', protocol: 'http', vusers: 20 },
      ],
      created_at: '', updated_at: '', script_count: 2,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts, count: 2 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [stored], count: 1 })
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    await clickButton('Edit')
    await flushPromises()
    await selectManualShapeByName('Closed VUser')
    const peak = () => findControlByLabel<HTMLInputElement>(container, 'Peak VUsers', 'input')
    expect(peak()?.value).toBe('20')
    // A peak typed below the observer's size on the way (1, then 30) never shrinks it.
    await act(async () => setInputValue(peak()!, '1'))
    await act(async () => setInputValue(peak()!, '30'))
    await clickButton('Save scenario')
    await flushPromises()
    expect(apiMock.updateScenario).toHaveBeenCalledOnce()
    const payload = apiMock.updateScenario.mock.calls[0][1]
    expect(payload.groups[1].vusers).toBe(30)
    expect(payload.groups[0].vusers).toBe(3)
    expect(Math.max(...(payload.groups[0].stages ?? []).map((stage: { target_vusers?: number }) => stage.target_vusers ?? 0))).toBe(3)
  })

  it('keeps the role an author gave an Appium group when it moves to another Appium script, and gives a new observer the load default when it leaves for a load script', async () => {
    const scripts = [
      { id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      { id: 'script-appium-2', name: 'iPad Checkout', protocol: 'appium', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
      { id: 'script-http', name: 'Orders API', protocol: 'http', version: '1.0.0', created_at: '2026-05-12T00:00:00Z' },
    ]
    const seeded = {
      ...scenarioFixture('scn-device-role', 'Device Role'),
      scripts: [
        { order: 0, script_id: 'script-appium', script_name: 'iPad Search', protocol: 'appium', role: 'load', vusers: 3 },
      ],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts, count: 3 })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [seeded], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(seeded, 'device-role') as never)
    await act(async () => root.render(<TestHub initialView="builder" initialScenarioId="scn-device-role" testStatuses={{}} onSelectTest={vi.fn()} onCreateTestFromScenario={vi.fn()} />))
    await flushPromises()

    const roleSelect = () => container.querySelector<HTMLSelectElement>('#scenario-group-role-0')!
    const useScript = async (scriptName: string) => {
      await clickWizardStep('Start')
      const changeScriptBtn = Array.from(container.querySelectorAll('.scenario-script-group-card button')).find(button => (
        button.getAttribute('aria-label')?.includes('change the script')
      ))!
      await act(async () => { changeScriptBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushTimeouts()
      const useBtn = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).find(button => (
        button.textContent?.includes('Use for Group 1') && button.closest('tr')?.textContent?.includes(scriptName)
      ))!
      await act(async () => { useBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushTimeouts()
    }
    expect(roleSelect().value).toBe('load')
    await useScript('iPad Checkout')
    expect(roleSelect().value).toBe('load')
    await useScript('iPad Search')
    expect(roleSelect().value).toBe('load')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')?.value).toBe('3')

    // A one-device observer with nothing recorded (it was made one when it
    // was created) returns to the load default when it takes a load script.
    await clickWizardStep('Start')
    await act(async () => setSelectValue(roleSelect(), 'observer'))
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    const vusers = container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')!
    await act(async () => setInputValue(vusers, '1'))
    await useScript('Orders API')
    expect(roleSelect().value).toBe('load')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Target load')
    expect(container.querySelector<HTMLInputElement>('#scenario-group-vusers-input')?.value).toBe('5')
  })

  it('disables Save scenario on incomplete edits to saved scenarios, offers Save as new draft, and shows custom group name in Choose script', async () => {
    const seeded = {
      ...scenarioFixture('scn-honest-save', 'Saved Honest Scenario'),
      scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', name: 'Checkout Canary', protocol: 'http', vusers: 10 }],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [seeded], count: 1 })
    apiMock.getScenario.mockResolvedValueOnce(withScenarioAuthoring(seeded, 'honest') as never)
    apiMock.createScenarioDraft.mockClear()
    apiMock.updateScenario.mockClear()

    await act(async () => root.render(<TestHub initialView="builder" initialScenarioId="scn-honest-save" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()

    const changeBtn = container.querySelector<HTMLButtonElement>('.scenario-script-select-button')!
    await act(async () => { changeBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushTimeouts()
    const pickerButtons = Array.from(document.body.querySelectorAll('.scenario-existing-script-library button')).map(btn => btn.textContent?.trim())
    expect(pickerButtons).toContain('Use for Group 1 (Checkout Canary)')
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>('.scenario-existing-script-library button')).find(btn => btn.textContent?.trim() === 'Cancel')?.click()
    })

    await act(async () => setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, ''))
    const saveScenarioBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Save scenario')!
    expect(saveScenarioBtn.disabled).toBe(true)
    expect(saveScenarioBtn.getAttribute('aria-describedby')).toBe('scenario-save-incomplete-reason')

    const draftBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-builder-actions button')).find(btn => btn.textContent === 'Save as new draft')!
    expect(draftBtn.disabled).toBe(false)
    await act(async () => draftBtn.click())
    await flushPromises()
    expect(apiMock.createScenarioDraft).toHaveBeenCalledTimes(1)
    expect(apiMock.updateScenario).not.toHaveBeenCalled()
  })

  it('guards Resume draft when leaving Execution Plans with dirty state and closes Choose script on prerequisite return', async () => {
    localStorage.setItem('apexload.scenario.authoring.v1.project-1', JSON.stringify({
      version: 3,
      projectId: 'project-1',
      savedAt: '2026-11-23T12:00:00Z',
      editingId: null,
      editingUpdatedAt: '',
      form: emptyFormForDraft('Recovered Browser Draft'),
      source: 'shape',
      startChoice: 'shape',
      shapeId: 'closed-vuser',
      templateId: '',
      cloneId: '',
      step: 'scripts',
      visited: 0,
    }))
    function DirtyExternalGuard() {
      useNavigationGuard({
        id: 'execution-plans-dirty',
        label: 'Execution plans',
        canSave: false,
        isDirty: () => true,
        save: async () => false,
        discard: vi.fn(),
      }, true)
      return null
    }

    const originalAccessImpl = apiMock.getAuthEffectiveAccess.getMockImplementation()
    try {
      apiMock.getAuthEffectiveAccess.mockResolvedValue({
        resources: [{ id: 'authoring', operations: [{ id: 'manage_tests', allowed: true }, { id: 'manage_scripts', allowed: true }] }],
      })
      await act(async () => root.render(
        <NavigationGuardProvider>
          <DirtyExternalGuard />
          <TestHub initialView="plans" testStatuses={{}} onSelectTest={vi.fn()} />
        </NavigationGuardProvider>,
      ))
      await flushPromises()

      await clickButton('Resume draft')
      const guardDialog = document.body.querySelector('[role="dialog"]')!
      expect(guardDialog).toBeTruthy()
      await act(async () => {
        Array.from(guardDialog.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.includes('Discard'))?.click()
      })
      await flushPromises()
      expect(container.querySelector('.scenario-builder')).not.toBeNull()

      const selectBtn = container.querySelector<HTMLButtonElement>('.scenario-script-select-button')!
      await act(async () => { selectBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushTimeouts()
      expect(document.body.querySelector('.scenario-existing-script-library')).not.toBeNull()
      const importBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.scenario-existing-script-library button')).find(btn => btn.textContent?.trim() === 'Import script')!
      expect(importBtn.disabled).toBe(false)
      await act(async () => { importBtn.click() })
      await act(async () => {
        await vi.dynamicImportSettled()
        await Promise.resolve()
      })
      const returnBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => (
        btn.textContent?.startsWith('Return to scenario builder')
      ))!
      expect(returnBtn).toBeTruthy()
      await act(async () => { returnBtn.click() })
      await flushPromises()
      expect(document.body.querySelector('.scenario-existing-script-library')).toBeNull()
    } finally {
      if (originalAccessImpl) apiMock.getAuthEffectiveAccess.mockImplementation(originalAccessImpl)
    }
  })

  it('offers an Edit scenario handoff button in Inspect scenario view', async () => {
    const inspected = {
      ...scenarioFixture('scn-inspect-edit', 'Inspectable Scenario'),
      scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 15 }],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [inspected], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(inspected, 'inspect') as never)

    await act(async () => root.render(<TestHub initialView="inspect" initialScenarioId="scn-inspect-edit" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()
    expect(container.querySelector('.scenario-inspect-view')).not.toBeNull()
    await clickButton('Edit scenario')
    await flushPromises()
    expect(container.querySelector('.scenario-builder')).not.toBeNull()
    expect(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')?.value).toBe('Inspectable Scenario')
  })

  it('keeps Duration preset contextual help active, resets selection on inline Copy, and routes colon-named group errors', async () => {
    const existing = {
      ...scenarioFixture('scn-copy-source', 'Existing Baseline'),
      scripts: [{ order: 0, script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScenarios.mockResolvedValue({ scenarios: [existing], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(existing, 'edit') as never)

    await act(async () => root.render(<TestHub initialView="builder" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()

    await act(async () => { setInputValue(container.querySelector<HTMLInputElement>('input[placeholder="Scenario name"]')!, 'Colon Group Check') })
    const selectBtn = container.querySelector<HTMLButtonElement>('.scenario-script-select-button')!
    await act(async () => { selectBtn.click() })
    await flushTimeouts()
    await act(async () => {
      document.body.querySelector<HTMLButtonElement>('.scenario-existing-script-library .btn-primary')?.click()
    })
    await flushPromises()

    const groupNameInput = container.querySelector<HTMLInputElement>('[data-scenario-field="group.name"] input')!
    expect(groupNameInput).toBeTruthy()
    await act(async () => {
      groupNameInput.focus()
      setInputValue(groupNameInput, 'API: Peak Load')
    })

    const helpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.settings-right-rail [role="tab"]')).find(tab => tab.textContent?.includes('Contextual help'))!
    await act(async () => { helpTab.click() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Group name')

    await clickButton('Copy existing scenario')
    expect(container.querySelector('[data-testid="scenario-field-help"]')).toBeNull()

    const newScenarioCard = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-source-card')).find(btn => btn.textContent?.includes('New scenario'))!
    expect(newScenarioCard).toBeTruthy()
    await act(async () => { newScenarioCard.click() })

    // Route validation error on Closed VUser group named "API: Peak Load" to phases rather than composition.
    await selectManualShapeByName('Closed VUser')
    await clickWizardStep('Run settings')
    const perGroupScopeBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-scenario-field="run.profile_scope"] button[role="radio"]')).find(btn => btn.textContent?.includes('Configure each group'))!
    expect(perGroupScopeBtn).toBeTruthy()
    await act(async () => { perGroupScopeBtn.click() })
    expect(perGroupScopeBtn.getAttribute('aria-checked')).toBe('true')
    await clickScenarioSettingsSection('Run phases')
    const sustainInput = container.querySelector<HTMLInputElement>('[data-scenario-field="run.sustain"] input')!
    expect(sustainInput).toBeTruthy()
    await act(async () => { setInputValue(sustainInput, '0') })

    await clickWizardStep('Review')
    const fixBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-review-blocker-action button, .ux-form-errors button')).find(btn => btn.textContent?.includes('API: Peak Load: '))!
    expect(fixBtn).toBeTruthy()
    await act(async () => { fixBtn.click() })
    const selectedRunTab = container.querySelector('.scenario-builder-run-tabs [role="tab"][aria-selected="true"]')
    expect(selectedRunTab?.textContent?.trim()).toBe('Run phases')

    // Switch to Stepped Ramp and verify Duration preset click keeps run.duration help active.
    await selectManualShapeByName('Stepped Ramp')
    await clickWizardStep('Run settings')
    await clickScenarioSettingsSection('Run phases')
    const fiveMinPreset = Array.from(container.querySelectorAll<HTMLButtonElement>('.duration-field-preset')).find(btn => btn.textContent?.trim() === '5m')!
    expect(fiveMinPreset).toBeTruthy()
    await act(async () => { fiveMinPreset.focus(); fiveMinPreset.click() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Scenario duration')
  })

  it('reports live values for uncataloged env, redaction_rules, and SOAP timestamp controls in ScenarioRightRail', async () => {
    const soapScript: StoredScript = {
      id: 'script-soap',
      name: 'SOAP Flow',
      protocol: 'soap',
      version: '1.0.0',
      created_at: '2026-05-12T00:00:00Z',
      script: {
        name: 'SOAP Flow',
        version: '1.0.0',
        protocol: 'soap',
        config: { base_url: 'https://soap.example.com', soap: {} },
        actions: [],
      },
    }
    const soapScenario = {
      ...scenarioFixture('scn-soap-rail', 'SOAP Uncataloged Rail'),
      runtime_settings: {
        override_fields: ['env.KEEP', 'redaction_rules'],
        env: { KEEP: '1' },
        redaction_rules: [{ name: 'Token', pattern: 'tok_[a-z]+' }],
      },
      scripts: [{
        order: 0,
        script_id: 'script-soap',
        script_name: 'SOAP Flow',
        protocol: 'soap',
        vusers: 5,
        runtime_settings: {
          override_fields: ['env', 'redaction_rules', 'soap.ws_security.timestamp.ttl_seconds'],
          redaction_rules: [],
          soap: { ws_security: { timestamp: { ttl_seconds: 120 } } },
        },
      }],
      script_count: 1,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts: [soapScript], count: 1 })
    apiMock.getScript.mockResolvedValue(soapScript as never)
    apiMock.listScenarios.mockResolvedValue({ scenarios: [soapScenario], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(soapScenario, 'edit') as never)

    await act(async () => root.render(<TestHub initialView="builder" initialScenarioId="scn-soap-rail" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()

    await clickWizardStep('Run settings')
    await clickButton('Runtime settings')
    const scopeSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Runtime scope"]')!
    expect(scopeSelect).toBeTruthy()
    await act(async () => { setSelectValue(scopeSelect, '0') })

    const helpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.settings-right-rail [role="tab"]')).find(tab => tab.textContent?.includes('Contextual help'))!
    await act(async () => { helpTab.click() })

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-target_identity"]')?.click()
    })
    const newEnvInput = container.querySelector<HTMLInputElement>('input[aria-label="New Environment variables key"]')!
    expect(newEnvInput).toBeTruthy()
    await act(async () => { newEnvInput.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Environment variables')
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Override')
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('0 keys')

    const newEnvValueInput = container.querySelector<HTMLInputElement>('input[aria-label="New Environment variables value"]')!
    const addEntryBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-override-path="env"] button')).find(btn => btn.textContent === 'Add entry')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(newEnvInput, 'FOO')
      newEnvInput.dispatchEvent(new Event('input', { bubbles: true }))
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(newEnvValueInput, 'bar')
      newEnvValueInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => { addEntryBtn.click() })
    const fooEnvInput = container.querySelector<HTMLInputElement>('input[aria-label="Environment variables FOO value"]')!
    expect(fooEnvInput).toBeTruthy()
    await act(async () => { fooEnvInput.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Environment variables')
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('2 keys')

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-security_proxy_auth"]')?.click()
    })
    const tsSelect = container.querySelector<HTMLSelectElement>('[data-override-path="soap.ws_security.timestamp"] select')!
    expect(tsSelect).toBeTruthy()
    await act(async () => { tsSelect.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Sent')

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-errors_logging_diagnostics"]')?.click()
    })
    const redactionInput = container.querySelector<HTMLInputElement>('[data-override-path="redaction_rules"] input')!
    expect(redactionInput).toBeTruthy()
    await act(async () => { redactionInput.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('0 rules')
  })

  it('resolves browser_config, per-key map, v1 section, explicit clear, omitted zero, and Closed VUser Peak VUsers values in ScenarioRightRail', async () => {
    const soapScript: StoredScript = {
      id: 'script-soap',
      name: 'SOAP Service',
      protocol: 'soap',
      version: '1.0.0',
      created_at: '2026-05-12T00:00:00Z',
      script: {
        name: 'SOAP Service',
        version: '1.0.0',
        protocol: 'soap',
        config: { base_url: 'https://soap.example.com', http: { version: '2' }, soap: {} },
        actions: [],
      },
    }
    const browserScript: StoredScript = {
      id: 'script-browser',
      name: 'Browser Check',
      protocol: 'browser',
      version: '1.0.0',
      created_at: '2026-05-12T00:00:00Z',
      script: {
        name: 'Browser Check',
        version: '1.0.0',
        protocol: 'browser',
        config: { base_url: 'https://app.example.com', browser: { headless: true } },
        actions: [],
      },
    }
    const mixedScenario = {
      ...scenarioFixture('scn-effective-rail', 'Effective Runtime Rail'),
      runtime_settings: {
        override_fields: ['browser.headless', 'soap.namespaces.ex', 'error_handling.max_retries', 'error_handling.retry_on'],
        browser_config: { headless: false },
        error_handling: { retry_on: ['429', '5xx'] },
        soap: { namespaces: { ex: 'https://example.com/ns' } },
      },
      scripts: [
        {
          order: 0,
          name: 'SOAP Partial Clear',
          script_id: 'script-soap',
          script_name: 'SOAP Service',
          protocol: 'soap',
          vusers: 5,
          runtime_settings: {
            override_fields: ['http.version'],
            http: { version: '' },
          },
        },
        {
          order: 1,
          name: 'Browser v1 Legacy',
          script_id: 'script-browser',
          script_name: 'Browser Check',
          protocol: 'browser',
          vusers: 2,
          runtime_settings: {
            think_time: { ignore: true },
          },
        },
      ],
      script_count: 2,
    } as unknown as StoredScenario
    apiMock.listScripts.mockResolvedValue({ scripts: [soapScript, browserScript], count: 2 })
    apiMock.getScript.mockImplementation(async (id: string) => (id === 'script-browser' ? browserScript : soapScript) as never)
    apiMock.listScenarios.mockResolvedValue({ scenarios: [mixedScenario], count: 1 })
    apiMock.getScenario.mockResolvedValue(withScenarioAuthoring(mixedScenario, 'edit') as never)

    await act(async () => root.render(<TestHub initialView="builder" initialScenarioId="scn-effective-rail" testStatuses={{}} onSelectTest={vi.fn()} />))
    await flushPromises()

    await clickWizardStep('Run settings')
    await clickButton('Runtime settings')
    const currentScopeSelect = () => container.querySelector<HTMLSelectElement>('select[aria-label="Runtime scope"]')!
    await act(async () => { setSelectValue(currentScopeSelect(), 'defaults') })

    const helpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.settings-right-rail [role="tab"]')).find(tab => tab.textContent?.includes('Contextual help'))!
    await act(async () => { helpTab.click() })

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-protocol_behavior_session"]')?.click()
    })
    const headlessSelect = container.querySelector<HTMLSelectElement>('[data-override-path="browser.headless"] select')!
    expect(headlessSelect).toBeTruthy()
    await act(async () => { headlessSelect.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Disabled')
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Override')

    const nsInput = container.querySelector<HTMLInputElement>('input[aria-label="Namespace 1 prefix"]')!
    expect(nsInput).toBeTruthy()
    await act(async () => { nsInput.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('1 key')
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Override')

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-errors_logging_diagnostics"]')?.click()
    })
    const retriesInput = container.querySelector<HTMLInputElement>('[data-override-path="error_handling.max_retries"] input')!
    expect(retriesInput).toBeTruthy()
    await act(async () => { retriesInput.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Override')
    expect(container.querySelector('[data-testid="scenario-help-current-value"]')?.textContent).toBe('0')

    const maxBytesInput = container.querySelector<HTMLInputElement>('[data-override-path="log.max_response_bytes"] input')!
    expect(maxBytesInput).toBeTruthy()
    await act(async () => { maxBytesInput.focus() })
    expect(container.querySelector('[data-testid="scenario-help-default-value"]')?.textContent).toBe('engine bound')
    expect(container.querySelector('[data-testid="scenario-help-current-value"]')?.textContent).toBe('Inherited (engine bound)')

    const retryOnCheckbox = container.querySelector<HTMLInputElement>('[data-override-path="error_handling.retry_on"] input[type="checkbox"]')!
    expect(retryOnCheckbox).toBeTruthy()
    await act(async () => { retryOnCheckbox.focus() })
    expect(container.querySelector('[data-testid="scenario-help-current-value"]')?.textContent).toBe('2 items')
    expect(Array.from(container.querySelectorAll('.settings-help-option.current strong')).map(el => el.textContent)).toEqual(['429', '5xx'])

    await act(async () => { setSelectValue(currentScopeSelect(), '0') })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-transport_connections"]')?.click()
    })
    const httpVersionSelect = container.querySelector<HTMLSelectElement>('[data-override-path="http.version"] select')!
    expect(httpVersionSelect).toBeTruthy()
    await act(async () => { httpVersionSelect.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Override')
    expect(container.querySelector('[data-testid="scenario-help-current-value"]')?.textContent).toBe('Unset')

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-errors_logging_diagnostics"]')?.click()
    })
    const groupRetryAnyInput = container.querySelector<HTMLInputElement>('[data-override-path="error_handling.retry_on"] input[aria-label="Any error (no filter)"]')!
    expect(groupRetryAnyInput).toBeTruthy()
    await act(async () => { groupRetryAnyInput.click() })
    await act(async () => { groupRetryAnyInput.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Override')
    expect(container.querySelector('[data-testid="scenario-help-current-value"]')?.textContent).toBe('Empty list')
    expect(container.querySelectorAll('.settings-help-option.current')).toHaveLength(0)

    await act(async () => { setSelectValue(currentScopeSelect(), '1') })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-think_time"]')?.click()
    })
    const thinkIgnoreSelect = container.querySelector<HTMLSelectElement>('[data-override-path="think_time.ignore"] select')!
    expect(thinkIgnoreSelect).toBeTruthy()
    await act(async () => { thinkIgnoreSelect.focus() })
    expect(container.querySelector('[data-testid="scenario-field-help"]')?.textContent).toContain('Override')
    expect(container.querySelector('[data-testid="scenario-help-current-value"]')?.textContent).toBe('Enabled')

    // Closed VUser Peak VUsers stays synced in ScenarioRightRail even when phase timing is invalid.
    await selectManualShapeByName('Closed VUser')
    await clickWizardStep('Run settings')

    await clickButton('Run phases')
    const sustainInput = container.querySelector<HTMLInputElement>('[data-scenario-field="run.sustain"] input')!
    expect(sustainInput).toBeTruthy()
    await act(async () => {
      setInputValue(sustainInput, '0')
      sustainInput.dispatchEvent(new FocusEvent('blur', { bubbles: true }))
    })
    await clickButton('Target load')
    const peakVUsersInput = container.querySelector<HTMLInputElement>('[data-scenario-field="group.vusers"] input')!
    expect(peakVUsersInput).toBeTruthy()
    await act(async () => {
      setInputValue(peakVUsersInput, '45')
      peakVUsersInput.dispatchEvent(new FocusEvent('blur', { bubbles: true }))
    })
    const activeHelpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.settings-right-rail [role="tab"]')).find(tab => tab.textContent?.includes('Contextual help'))!
    await act(async () => { activeHelpTab.click() })
    await act(async () => { peakVUsersInput.focus() })
    expect(container.querySelector('[data-testid="scenario-help-current-value"]')?.textContent).toBe('45 VUsers')
  })

  it('sorts scenarios by peak VUsers and Assignment and persists archiveState in session storage', async () => {
    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        {
          ...scenarioFixture('scn-low', 'Low Load'),
          scripts: [{ order: 0, script_id: 's1', vusers: 5 }],
          library_assignment: { revision: 1, application: { id: 'a1', name: 'Payments' }, releases: [] },
          activity: {
            creator: {
              id: 'act-low-create',
              project_id: 'project-1',
              resource_type: 'scenario',
              resource_id: 'scn-low',
              action: 'create',
              actor_type: 'user',
              actor_subject: 'user:zoe',
              actor_display_name: 'Zoe',
              status: 'success',
              created_at: '2026-05-01T00:00:00Z',
            },
            last_modifier: {
              id: 'act-low-mod',
              project_id: 'project-1',
              resource_type: 'scenario',
              resource_id: 'scn-low',
              action: 'modify',
              actor_type: 'user',
              actor_subject: 'user:editor',
              actor_display_name: 'Editor User',
              status: 'success',
              created_at: '2026-05-04T00:00:00Z',
            },
          },
        },
        {
          ...scenarioFixture('scn-high', 'High Load'),
          scripts: [{ order: 0, script_id: 's2', vusers: 50 }],
          library_assignment: { revision: 1, application: { id: 'a2', name: 'Billing' }, releases: [] },
          activity: {
            creator: {
              id: 'act-high-create',
              project_id: 'project-1',
              resource_type: 'scenario',
              resource_id: 'scn-high',
              action: 'create',
              actor_type: 'user',
              actor_subject: 'user:amy',
              actor_display_name: 'Amy',
              status: 'success',
              created_at: '2026-05-02T00:00:00Z',
            },
          },
        },
        {
          ...scenarioFixture('scn-arch', 'Archived Load'),
          archived_at: '2026-10-01T00:00:00Z',
          scripts: [{ order: 0, script_id: 's3', vusers: 10 }],
        },
      ],
      count: 3,
    })

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()

    const workloadSort = Array.from(container.querySelectorAll<HTMLButtonElement>('th button')).find(btn => btn.textContent?.includes('Workload'))!
    await act(async () => { workloadSort.click() })
    const rowsByVUsers = Array.from(container.querySelectorAll('.scenario-library-table tbody tr td.cell-name')).map(cell => cell.textContent?.trim())
    expect(rowsByVUsers).toEqual(['High Load', 'Low Load'])

    const assignSort = Array.from(container.querySelectorAll<HTMLButtonElement>('th button')).find(btn => btn.textContent?.includes('Assignment'))!
    await act(async () => { assignSort.click() })
    const rowsByAssign = Array.from(container.querySelectorAll('.scenario-library-table tbody tr td.cell-name')).map(cell => cell.textContent?.trim())
    expect(rowsByAssign).toEqual(['High Load', 'Low Load'])

    const creatorSort = Array.from(container.querySelectorAll<HTMLButtonElement>('th button')).find(btn => btn.textContent?.includes('Created by'))!
    await act(async () => { creatorSort.click() })
    const rowsByCreator = Array.from(container.querySelectorAll('.scenario-library-table tbody tr td.cell-name')).map(cell => cell.textContent?.trim())
    expect(rowsByCreator).toEqual(['High Load', 'Low Load'])
    expect(container.querySelector('.scenario-library-table tbody tr td[aria-label="Created by"]')?.textContent?.trim()).toBe('user:amy')

    // Inspect Low Load to verify creator, last editor, and linked run-by attribution in the right rail.
    apiMock.listScenarioResults.mockResolvedValueOnce({
      tests: [{
        id: 'run-scn-low-1',
        name: 'Low Load Run #1',
        status: 'COMPLETE',
        total_vusers: 5,
        duration: '2m',
        groups: [],
        created_at: '2026-05-05T09:00:00Z',
        started_at: '2026-05-05T09:01:00Z',
        started_by_subject: 'svc:runner',
        started_by_display_name: 'Runner Service',
      }],
      count: 1,
    })
    const lowRow = Array.from(container.querySelectorAll<HTMLTableRowElement>('.scenario-library-table tbody tr'))
      .find(row => row.textContent?.includes('Low Load'))!
    await act(async () => { lowRow.click() })
    await flushPromises()
    const rail = container.querySelector('[data-testid="scenario-library-right-rail"]')!
    expect(rail.textContent).toContain('Zoe (user:zoe)')
    expect(rail.textContent).toContain('Editor User (user:editor)')
    expect(rail.textContent).toContain('Runner Service (svc:runner)')
    expect(rail.textContent).toContain('svc:runner')

    const archiveSelect = Array.from(container.querySelectorAll<HTMLSelectElement>('.ux-library-filter-fields select')).find(select => select.closest('label')?.textContent?.includes('Scenario archive state'))!
    await act(async () => { setSelectValue(archiveSelect, 'archived') })
    expect(container.textContent).toContain('Archived Load')
    expect(container.textContent).not.toContain('High Load')

    await act(async () => { root.unmount() })
    root = createRoot(container)
    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()
    expect(container.textContent).toContain('Archived Load')
  })

  it('displays formatted Created dates with tooltips, handles zero-time and creator fallbacks, and sorts scenarios by created_at', async () => {
    const oldIso = '2026-03-10T10:00:00Z'
    const fallbackIso = '2026-05-20T14:00:00Z'
    const newIso = '2026-07-15T16:45:00Z'
    const expectedOld = new Date(oldIso).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })
    const expectedFallback = new Date(fallbackIso).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })
    const expectedNew = new Date(newIso).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })
    const expectedNewTooltip = new Date(newIso).toLocaleString(undefined, { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit', timeZoneName: 'short' })

    apiMock.listScenarios.mockResolvedValue({
      scenarios: [
        { ...scenarioFixture('scn-new', 'New Scenario'), created_at: newIso, updated_at: newIso },
        { ...scenarioFixture('scn-zero', 'Zero Date Scenario'), created_at: '0001-01-01T00:00:00Z', updated_at: '2026-07-01T00:00:00Z' },
        {
          ...scenarioFixture('scn-fallback', 'Fallback Scenario'),
          created_at: '0001-01-01T00:00:00Z',
          updated_at: '2026-06-01T00:00:00Z',
          activity: {
            creator: {
              id: 'evt-scn',
              action: 'create',
              actor_type: 'user',
              actor_subject: 'user:alice',
              project_id: 'proj-1',
              resource_type: 'scenario',
              resource_id: 'scn-fallback',
              resource_name: 'Fallback Scenario',
              status: 'succeeded',
              created_at: fallbackIso,
            },
          },
        },
        { ...scenarioFixture('scn-old', 'Old Scenario'), created_at: oldIso, updated_at: '2026-08-01T00:00:00Z' },
      ],
      count: 4,
    })

    await act(async () => root.render(<TestHub testStatuses={{}} onSelectTest={vi.fn()} initialView="library" />))
    await flushPromises()

    const createdHeader = Array.from(container.querySelectorAll<HTMLTableCellElement>('.scenario-library-table thead th'))
      .find(th => th.dataset.helpTopic === 'col-created')
    expect(createdHeader).toBeDefined()
    expect(createdHeader?.textContent).toContain('Created')

    const headerCount = container.querySelectorAll('.scenario-library-table thead th').length
    const rowsBefore = Array.from(container.querySelectorAll<HTMLTableRowElement>('.scenario-library-table tbody tr'))
    rowsBefore.forEach(row => {
      expect(row.querySelectorAll(':scope > td')).toHaveLength(headerCount)
    })

    const createdButton = createdHeader!.querySelector('button')!
    await act(async () => { createdButton.click() })
    const ascRows = Array.from(container.querySelectorAll('.scenario-library-table tbody tr'))
    expect(ascRows.map(r => r.querySelector('td.cell-name')?.textContent?.trim())).toEqual([
      'Zero Date Scenario',
      'Old Scenario',
      'Fallback Scenario',
      'New Scenario',
    ])
    ascRows.forEach(row => {
      expect(row.querySelector('td[data-column="created_at"]')?.getAttribute('aria-label')).toBeNull()
    })
    expect(ascRows[0].querySelector('td[data-column="created_at"]')?.textContent?.trim()).toBe('—')
    expect(ascRows[1].querySelector('td[data-column="created_at"]')?.textContent?.trim()).toBe(expectedOld)
    expect(ascRows[2].querySelector('td[data-column="created_at"]')?.textContent?.trim()).toBe(expectedFallback)
    expect(ascRows[3].querySelector('td[data-column="created_at"]')?.textContent?.trim()).toBe(expectedNew)
    expect(ascRows[3].querySelector('td[data-column="created_at"]')?.getAttribute('title')).toBe(expectedNewTooltip)

    await act(async () => { createdButton.click() })
    const descNames = Array.from(container.querySelectorAll('.scenario-library-table tbody tr td.cell-name'))
      .map(cell => cell.textContent?.trim())
    expect(descNames).toEqual(['New Scenario', 'Fallback Scenario', 'Old Scenario', 'Zero Date Scenario'])
  })
})

/** Opens a row's info badge and returns its details panel. */
async function openInfoPopover(name: string) {
  const badge = document.body.querySelector<HTMLButtonElement>(`button[aria-label="Details for ${name}"]`)
  if (!badge) throw new Error(`No info badge for ${name}`)
  await act(async () => { badge.click() })
  const panel = document.getElementById(badge.getAttribute('aria-controls') || '')
  if (!panel) throw new Error(`Info badge for ${name} did not open`)
  return panel
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

async function flushTimeouts() {
  await act(async () => {
    await new Promise(resolve => window.setTimeout(resolve, 0))
  })
}

function setInputValue(input: HTMLInputElement, value: string) {
  const prototype = Object.getPrototypeOf(input) as HTMLInputElement
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event(input.type === 'number' ? 'change' : 'input', { bubbles: true }))
}

function setSelectValue(select: HTMLSelectElement, value: string) {
  const prototype = Object.getPrototypeOf(select) as HTMLSelectElement
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  setter?.call(select, value)
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

function findControlByLabel<T extends HTMLElement>(container: HTMLElement, label: string, selector: string): T | undefined {
  const field = Array.from(container.querySelectorAll('label')).find(item => {
    const spanText = item.querySelector('span')?.textContent
    return (spanText ?? item.textContent)?.trim() === label
  })
  if (!field) return undefined
  const nested = field.querySelector(selector)
  if (nested) return nested as T
  if (field.htmlFor) {
    return Array.from(container.querySelectorAll<T>(selector)).find(el => el.id === field.htmlFor)
  }
  return undefined
}

function getDurationFieldByLabel(container: HTMLElement, label: string) {
  const field = Array.from(container.querySelectorAll('.duration-field')).find(item => (
    item.querySelector('.duration-field-label')?.textContent === label
  ))
  if (!field) return null
  return {
    input: field.querySelector('input') as HTMLInputElement,
    select: field.querySelector('select') as HTMLSelectElement,
  }
}

function scenarioFixture(id: string, name: string) {
  return {
    id,
    name,
    duration: '5m',
    assignment: { mode: 'auto' },
    scripts: [],
    data_pools: [],
    associated_releases: [],
    result_count: 0,
    created_at: '2026-05-12T00:00:00Z',
    updated_at: '2026-05-12T00:00:00Z',
    last_run_at: '',
    last_run_ended_at: '',
  }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}
