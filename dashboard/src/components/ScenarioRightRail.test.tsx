// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ScenarioRightRail, { type ScenarioRightRailProps } from './ScenarioRightRail'
import {
  defaultScenarioRightRailTab,
  getScenarioStepHelp,
  readExplicitScenarioRightRailTab,
  readStoredScenarioRightRailOpen,
  readStoredScenarioRightRailTab,
  resolveScenarioFieldFromEventTarget,
  RUNTIME_CONFIG_EXTRA_NOTES,
  RUNTIME_UNCATALOGED_FIELD_HELP,
  SCENARIO_BUILDER_RAIL_OPEN_KEY,
  SCENARIO_BUILDER_RAIL_TAB_KEY,
  SCENARIO_FIELD_HELP,
} from './scenarioContextualHelp'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { resetCachedDslHelpCatalogForTests, setCachedDslHelpCatalogForTests } from './dslHelpCatalog'
import { CANONICAL_RUNTIME_GROUP_IDS } from './runtime-settings/canonicalRuntimeTaxonomy'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function makeProps(overrides: Partial<ScenarioRightRailProps> = {}): ScenarioRightRailProps {
  return {
    open: true,
    activeTab: 'preview',
    onToggleOpen: vi.fn(),
    onSelectTab: vi.fn(),
    step: 'run',
    runSection: 'composition',
    sourceMode: 'shape',
    isGoalDriven: false,
    showModelPreview: true,
    sourcePending: false,
    previewNode: <section className="scenario-model-preview-panel"><h4>Live scenario preview</h4></section>,
    configuredItems: [
      {
        id: 'name',
        label: 'Name & release',
        value: 'Checkout load · Spring Release',
        status: 'configured',
        step: 'scripts',
        jumpLabel: 'Edit in Start',
      },
      {
        id: 'validation',
        label: 'Load model check',
        value: 'Not run yet',
        status: 'attention',
        step: 'review',
        jumpLabel: 'Review',
      },
    ],
    onJumpToStep: vi.fn(),
    ...overrides,
  }
}

describe('ScenarioRightRail', () => {
  let container: HTMLDivElement
  let root: Root | null = null

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    resetCachedDslHelpCatalogForTests()
    await act(async () => {
      root?.unmount()
    })
    container.remove()
    vi.restoreAllMocks()
  })

  it('defaults storage state to open on Preview and persists rail settings', () => {
    expect(readStoredScenarioRightRailOpen()).toBe(true)
    expect(readStoredScenarioRightRailTab()).toBe('preview')
    window.localStorage.setItem(SCENARIO_BUILDER_RAIL_OPEN_KEY, 'false')
    window.localStorage.setItem(SCENARIO_BUILDER_RAIL_TAB_KEY, 'configured')
    expect(readStoredScenarioRightRailOpen()).toBe(false)
    expect(readStoredScenarioRightRailTab()).toBe('configured')
  })

  it('keeps .scenario-builder-preview only when showModelPreview is true and shows EmptyState otherwise', async () => {
    await act(async () => {
      root!.render(<ScenarioRightRail {...makeProps()} />)
    })
    expect(container.querySelector('.scenario-builder-preview .scenario-model-preview-panel')).not.toBeNull()

    await act(async () => {
      root!.render(<ScenarioRightRail {...makeProps({ showModelPreview: false, previewNode: undefined })} />)
    })
    expect(container.querySelector('.scenario-builder-preview')).toBeNull()
    expect(container.textContent).not.toContain('Model preview')
    expect(container.textContent).toContain('Preview waiting on scripts and load shape')

    await act(async () => {
      root!.render(<ScenarioRightRail {...makeProps({ showModelPreview: false, sourcePending: true, sourceMode: 'traffic_profile', previewNode: undefined })} />)
    })
    expect(container.textContent).toContain('Apply a workload source to preview')
    expect(container.textContent).toContain('Previous load settings stay active')

    await act(async () => {
      root!.render(<ScenarioRightRail {...makeProps({ showModelPreview: false, sourcePending: true, sourceMode: 'existing', previewNode: undefined })} />)
    })
    expect(container.textContent).toContain('Select a scenario to copy')
  })

  it('renders Contextual help and Configured jump actions and supports collapsing', async () => {
    const onSelectTab = vi.fn()
    const onJumpToStep = vi.fn()
    const onToggleOpen = vi.fn()
    await act(async () => {
      root!.render(
        <ScenarioRightRail
          {...makeProps({
            activeTab: 'help',
            step: 'run',
            runSection: 'advanced',
            onSelectTab,
            onJumpToStep,
            onToggleOpen,
          })}
        />,
      )
    })

    expect(container.querySelector('[data-testid="scenario-rail-help-panel"]')?.textContent).toContain('Run protection, guardrails, and SLAs')
    const docsLink = container.querySelector<HTMLAnchorElement>('.scenario-rail-doc-link')
    expect(docsLink?.getAttribute('href')).toBe('#/docs?guide=user-guide&article=execution&section=launching-a-test')

    const tabs = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs.map(tab => tab.textContent)).toEqual(['Preview', 'Contextual help', 'Configured1'])
    await act(async () => {
      tabs[2].click()
    })
    expect(onSelectTab).toHaveBeenCalledWith('configured')

    await act(async () => {
      root!.render(<ScenarioRightRail {...makeProps({ activeTab: 'configured', onJumpToStep, onToggleOpen })} />)
    })
    const jump = Array.from(container.querySelectorAll<HTMLButtonElement>('.scenario-rail-jump')).find(btn => btn.textContent === 'Edit in Start')!
    await act(async () => {
      jump.click()
    })
    expect(onJumpToStep).toHaveBeenCalledWith('scripts', undefined)

    await act(async () => {
      root!.render(<ScenarioRightRail {...makeProps({ open: false, onToggleOpen })} />)
    })
    const restore = container.querySelector<HTMLButtonElement>('.settings-right-rail-restore')
    expect(restore?.getAttribute('aria-expanded')).toBe('false')
    await act(async () => {
      restore?.click()
    })
    expect(onToggleOpen).toHaveBeenCalledTimes(1)
  })

  it('chooses smart step default rail tabs unless the user explicitly stored a rail tab', () => {
    expect(readExplicitScenarioRightRailTab()).toBeNull()
    expect(defaultScenarioRightRailTab('scripts', undefined, false)).toBe('help')
    expect(defaultScenarioRightRailTab('source', undefined, true)).toBe('preview')
    expect(defaultScenarioRightRailTab('run', 'runtime', true)).toBe('help')
    expect(defaultScenarioRightRailTab('run', 'infrastructure', true)).toBe('help')
    expect(defaultScenarioRightRailTab('run', 'monitoring', true)).toBe('help')
    expect(defaultScenarioRightRailTab('run', 'composition', true)).toBe('preview')
    expect(defaultScenarioRightRailTab('data', undefined, true)).toBe('help')
    expect(defaultScenarioRightRailTab('review', undefined, true)).toBe('preview')

    window.localStorage.setItem(SCENARIO_BUILDER_RAIL_TAB_KEY, 'configured')
    expect(readExplicitScenarioRightRailTab()).toBe('configured')
  })

  it('gives Run settings › Monitoring its own help topic and run-scoped field help', () => {
    const help = getScenarioStepHelp('run', { runSection: 'monitoring' })
    expect(help.eyebrow).toBe('Step 3 · Monitoring')
    expect(help.title).toBe('Monitor sources for this scenario')
    expect(getScenarioStepHelp('data').title).toBe('Review the data your scripts read')
    expect(SCENARIO_FIELD_HELP['run.monitor_bindings']?.scopeLabel).toBe('Saved scenario · Run settings')
    expect(SCENARIO_FIELD_HELP['run.monitor_rules']?.scopeLabel).toBe('Scenario · Run settings')
    expect(SCENARIO_FIELD_HELP['run.monitor_rules']?.label).toBe('Provider-pinned metric SLAs')
    expect(SCENARIO_FIELD_HELP['run.metric_slas']?.label).toBe('Metric SLAs')
    expect(SCENARIO_FIELD_HELP['run.metric_slas']?.scopeLabel).toBe('Scenario · Run settings')
    expect(SCENARIO_FIELD_HELP['data.monitor_bindings']).toBeUndefined()
    expect(SCENARIO_FIELD_HELP['data.monitor_rules']).toBeUndefined()
  })

  it('returns tailored subtab overviews for all 8 Runtime settings views and scopes', () => {
    for (const view of ['summary', ...CANONICAL_RUNTIME_GROUP_IDS] as const) {
      const defaultsHelp = getScenarioStepHelp('run', { runSection: 'runtime', runtimeView: view, runtimeScope: 'defaults' })
      const groupHelp = getScenarioStepHelp('run', { runSection: 'runtime', runtimeView: view, runtimeScope: 'group' })
      expect(defaultsHelp.points.join(' ')).toContain('Scenario defaults')
      expect(groupHelp.points.join(' ')).toContain('Group override')
    }
  })

  it('renders Settings-parity field contextual help for wizard fields, runtime-config fields, and Field indicator pill', async () => {
    const onClearSelection = vi.fn()
    await act(async () => {
      root!.render(
        <ScenarioRightRail
          {...makeProps({
            activeTab: 'preview',
            step: 'scripts',
            selectedField: { key: 'group.role', rowIndex: 0 },
            describeFieldValue: () => ({
              currentValueText: 'Observer canary',
              statusBadge: 'Configured',
              activeOptionValue: 'observer',
            }),
            onClearSelection,
          })}
        />,
      )
    })

    expect(container.querySelector('[data-testid="scenario-field-help-indicator"]')?.textContent).toBe('Field')

    await act(async () => {
      root!.render(
        <ScenarioRightRail
          {...makeProps({
            activeTab: 'help',
            step: 'scripts',
            selectedField: { key: 'group.role', rowIndex: 0 },
            describeFieldValue: () => ({
              currentValueText: 'Observer canary',
              statusBadge: 'Configured',
              activeOptionValue: 'observer',
            }),
            onClearSelection,
          })}
        />,
      )
    })

    const card = container.querySelector('[data-testid="scenario-field-help"]')!
    expect(card.textContent).toContain('Group role')
    expect(card.textContent).toContain('group.role #1')
    expect(container.querySelector('[data-testid="scenario-help-current-value"]')?.textContent).toBe('Observer canary')
    const activeOption = Array.from(card.querySelectorAll('.settings-help-option')).find(el => el.classList.contains('current'))
    expect(activeOption?.textContent).toContain('Observer canary')
    expect(activeOption?.textContent).toContain('Active')

    const resetBtn = Array.from(card.querySelectorAll('button')).find(btn => btn.textContent === 'Step overview')!
    await act(async () => resetBtn.click())
    expect(onClearSelection).toHaveBeenCalledTimes(1)

    setCachedDslHelpCatalogForTests({
      config_fields: [
        { path: 'config.error_handling.retry_on', what_it_does: 'Filters which step errors are retried.', implications: 'Empty retries every failed step.' },
      ],
      keywords: [],
      templates: [],
    })

    await act(async () => {
      root!.render(
        <ScenarioRightRail
          {...makeProps({
            activeTab: 'help',
            step: 'run',
            runSection: 'runtime',
            runtimeView: 'errors_logging_diagnostics',
            runtimeScope: 'group',
            selectedField: { key: 'runtime-config:error_handling.retry_on' },
            describeFieldValue: () => ({
              currentValueText: 'network_error',
              statusBadge: 'Override',
              scopeLabelOverride: 'Group override · Buyers',
            }),
            onClearSelection,
          })}
        />,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const runtimeCard = container.querySelector('[data-testid="scenario-field-help"]')!
    expect(runtimeCard.textContent).toContain('error_handling.retry_on')
    expect(runtimeCard.textContent).toContain(RUNTIME_CONFIG_EXTRA_NOTES['error_handling.retry_on'])
    expect(runtimeCard.textContent).toContain('Empty retries every failed step.')
    expect(Array.from(runtimeCard.querySelectorAll('button')).some(btn => btn.textContent === 'Subtab overview')).toBe(true)
  })

  it('resolves Layer A runtime attributes, Layer B scenario fields, row indexes, and ignores plain buttons', () => {
    const host = document.createElement('div')
    host.innerHTML = `
      <div data-scenario-row-index="1">
        <label data-scenario-field="group.name"><input id="g-name" /></label>
      </div>
      <div data-scenario-field="model.family">
        <button id="pressed-chip" type="button" aria-pressed="true">Stepped Ramp</button>
      </div>
      <div data-override-path="http.version"><select id="http-ver"></select></div>
      <div data-catalog-path="config.think_time.max_ms"><input id="tt-max" /></div>
      <button id="plain-next" type="button">Next</button>
      <details><summary id="sum-toggle">Advanced</summary></details>
    `
    expect(resolveScenarioFieldFromEventTarget(host.querySelector('#g-name'))).toEqual({ key: 'group.name', rowIndex: 1 })
    expect(resolveScenarioFieldFromEventTarget(host.querySelector('#pressed-chip'))).toEqual({ key: 'model.family' })
    expect(resolveScenarioFieldFromEventTarget(host.querySelector('#http-ver'))).toEqual({ key: 'runtime-config:http.version' })
    expect(resolveScenarioFieldFromEventTarget(host.querySelector('#tt-max'))).toEqual({ key: 'runtime-config:think_time.max_ms' })
    expect(resolveScenarioFieldFromEventTarget(host.querySelector('#plain-next'))).toBeNull()
    expect(resolveScenarioFieldFromEventTarget(host.querySelector('#sum-toggle'))).toBeNull()

    const kvWrapper = document.createElement('div')
    kvWrapper.setAttribute('data-override-path', 'env')
    kvWrapper.innerHTML = '<div class="runtime-override-kv-row" data-override-path="env.KEEP"><input id="env-keep" /></div>'
    host.appendChild(kvWrapper)
    expect(resolveScenarioFieldFromEventTarget(host.querySelector('#env-keep'))).toEqual({ key: 'runtime-config:env' })
  })

  it('keeps every RUNTIME_CONFIG_EXTRA_NOTES key in runtimeConfigCatalog and resolves uncataloged runtime controls', async () => {
    for (const key of Object.keys(RUNTIME_CONFIG_EXTRA_NOTES)) {
      expect(runtimeConfigField(`config.${key}`), `RUNTIME_CONFIG_EXTRA_NOTES key config.${key}`).toBeDefined()
    }

    for (const key of ['env', 'redaction_rules', 'soap.ws_security.timestamp'] as const) {
      expect(RUNTIME_UNCATALOGED_FIELD_HELP[key]).toBeDefined()
      await act(async () => {
        root!.render(
          <ScenarioRightRail
            {...makeProps({
              activeTab: 'preview',
              step: 'run',
              runSection: 'runtime',
              runtimeView: key === 'env' ? 'target_identity' : key === 'redaction_rules' ? 'errors_logging_diagnostics' : 'security_proxy_auth',
              runtimeScope: 'group',
              selectedField: { key: `runtime-config:${key}` },
              describeFieldValue: () => ({
                currentValueText: key === 'soap.ws_security.timestamp' ? 'Not sent' : 'Configured',
                statusBadge: 'Override',
                scopeLabelOverride: 'Group override · Buyers',
                activeOptionValue: key === 'soap.ws_security.timestamp' ? 'false' : undefined,
              }),
            })}
          />,
        )
      })
      expect(container.querySelector('[data-testid="scenario-field-help-indicator"]')?.textContent).toBe('Field')

      await act(async () => {
        root!.render(
          <ScenarioRightRail
            {...makeProps({
              activeTab: 'help',
              step: 'run',
              runSection: 'runtime',
              runtimeView: key === 'env' ? 'target_identity' : key === 'redaction_rules' ? 'errors_logging_diagnostics' : 'security_proxy_auth',
              runtimeScope: 'group',
              selectedField: { key: `runtime-config:${key}` },
              describeFieldValue: () => ({
                currentValueText: key === 'soap.ws_security.timestamp' ? 'Not sent' : 'Configured',
                statusBadge: 'Override',
                scopeLabelOverride: 'Group override · Buyers',
                activeOptionValue: key === 'soap.ws_security.timestamp' ? 'false' : undefined,
              }),
            })}
          />,
        )
        await Promise.resolve()
        await Promise.resolve()
      })
      const card = container.querySelector('[data-testid="scenario-field-help"]')!
      expect(card).toBeTruthy()
      expect(card.textContent).toContain(RUNTIME_UNCATALOGED_FIELD_HELP[key].label)
      expect(card.textContent).toContain(key)
    }

    await act(async () => {
      root!.render(
        <ScenarioRightRail
          {...makeProps({
            activeTab: 'help',
            step: 'run',
            runSection: 'runtime',
            runtimeView: 'errors_logging_diagnostics',
            runtimeScope: 'defaults',
            selectedField: { key: 'runtime-config:log.max_response_bytes' },
          })}
        />,
      )
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(container.querySelector('[data-testid="scenario-help-default-value"]')?.textContent).toBe('engine bound')
    expect(container.querySelector('[data-testid="scenario-help-current-value"]')?.textContent).toBe('Inherited (engine bound)')

    await act(async () => {
      root!.render(
        <ScenarioRightRail
          {...makeProps({
            activeTab: 'help',
            step: 'run',
            runSection: 'runtime',
            runtimeView: 'errors_logging_diagnostics',
            runtimeScope: 'defaults',
            selectedField: { key: 'runtime-config:error_handling.retry_on' },
            describeFieldValue: () => ({
              currentValueText: '2 items',
              defaultValueText: 'Empty list',
              statusBadge: 'Override',
              scopeLabelOverride: 'Scenario runtime defaults',
              activeOptionValues: ['429', '5xx'],
            }),
          })}
        />,
      )
      await Promise.resolve()
      await Promise.resolve()
    })
    const activeLabels = Array.from(container.querySelectorAll('.settings-help-option.current strong')).map(el => el.textContent)
    expect(activeLabels).toEqual(['429', '5xx'])
  })
})
