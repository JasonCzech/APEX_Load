// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ScenarioRightRail, { type ScenarioRightRailProps } from './ScenarioRightRail'
import {
  readStoredScenarioRightRailOpen,
  readStoredScenarioRightRailTab,
  SCENARIO_BUILDER_RAIL_OPEN_KEY,
  SCENARIO_BUILDER_RAIL_TAB_KEY,
} from './scenarioContextualHelp'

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
})
