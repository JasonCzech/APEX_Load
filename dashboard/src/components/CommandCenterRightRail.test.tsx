// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
import CommandCenterRightRail, {
  type CommandCenterRightRailProps,
} from './CommandCenterRightRail'
import {
  COMMAND_CENTER_RIGHT_RAIL_COLLAPSED_KEY,
  COMMAND_CENTER_RIGHT_RAIL_TAB_KEY,
  isDistinctChartZoomSpan,
  readStoredCommandCenterRightRailCollapsed,
  readStoredCommandCenterRightRailTab,
} from './commandCenterRightRailState'

function makeProps(overrides: Partial<CommandCenterRightRailProps> = {}): CommandCenterRightRailProps {
  return {
    variant: 'grafana',
    activeTab: 'details',
    onSelectTab: vi.fn(),
    collapsed: false,
    onToggleCollapsed: vi.fn(),
    visibleGroupCount: 2,
    totalGroupCount: 3,
    errorCount: 0,
    groupsSlot: <div>Group selection content</div>,
    helpContext: {
      variant: 'grafana',
      activeTableTab: 'groups',
      activeGraphGroupTab: 'test_results',
      underLoadDisplayMode: 'graphs',
      targetMode: 'vusers',
    },
    currentHash: '#/command-center/run-1?projectId=proj-1',
    ...overrides,
  }
}

describe('CommandCenterRightRail', () => {
  let container: HTMLDivElement
  let root: Root
  const originalScrollIntoView = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollIntoView')

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    window.localStorage.clear()
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    if (originalScrollIntoView) {
      Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', originalScrollIntoView)
    } else {
      delete (HTMLElement.prototype as { scrollIntoView?: unknown }).scrollIntoView
    }
    vi.restoreAllMocks()
    container.remove()
  })

  it('defaults stored state to expanded Details tab and validates stored keys', () => {
    expect(readStoredCommandCenterRightRailCollapsed()).toBe(false)
    expect(readStoredCommandCenterRightRailTab()).toBe('details')

    window.localStorage.setItem(COMMAND_CENTER_RIGHT_RAIL_COLLAPSED_KEY, 'true')
    window.localStorage.setItem(COMMAND_CENTER_RIGHT_RAIL_TAB_KEY, 'options')
    expect(readStoredCommandCenterRightRailCollapsed()).toBe(true)
    expect(readStoredCommandCenterRightRailTab()).toBe('options')

    window.localStorage.setItem(COMMAND_CENTER_RIGHT_RAIL_TAB_KEY, 'invalid')
    expect(readStoredCommandCenterRightRailTab()).toBe('details')
  })

  it('renders Details, Groups, Options, and Help in Graph Wall and only Details and Help in OPS View', async () => {
    await act(async () => {
      root.render(<CommandCenterRightRail {...makeProps()} />)
    })

    const tabs = () => Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs().map(tab => tab.textContent?.trim())).toEqual(['Details', 'Groups2/3', 'Options', 'Help'])
    expect(tabs()[0].getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('[data-testid="command-center-panel-details"]')).not.toBeNull()
    expect(container.querySelector('.command-graph-details-slot')).not.toBeNull()
    expect(container.querySelector('.command-graph-options-slot')).not.toBeNull()

    await act(async () => {
      root.render(
        <CommandCenterRightRail
          {...makeProps({
            variant: 'ops',
            activeTab: 'groups',
            errorCount: 2,
            detailsSlot: <div>OPS details content</div>,
            helpContext: {
              variant: 'ops',
              activeTableTab: 'errors',
              targetMode: 'vusers',
            },
          })}
        />,
      )
    })

    expect(tabs().map(tab => tab.textContent?.trim())).toEqual(['Details2', 'Help'])
    // Stored Graph Wall tab ('groups') resolves to Details in OPS View without failing or mounting Groups.
    expect(tabs()[0].getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('[data-testid="command-center-panel-details"]')?.textContent).toContain('OPS details content')
  })

  it('supports keyboard ArrowRight, ArrowLeft, Home, and End navigation across tabs', async () => {
    const onSelectTab = vi.fn()
    await act(async () => {
      root.render(<CommandCenterRightRail {...makeProps({ activeTab: 'details', onSelectTab })} />)
    })

    const tabs = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    await act(async () => {
      tabs[0].focus()
      tabs[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(document.activeElement).toBe(tabs[1])

    await act(async () => {
      tabs[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    })
    expect(document.activeElement).toBe(tabs[3])

    await act(async () => {
      tabs[3].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
    })
    expect(document.activeElement).toBe(tabs[2])

    await act(async () => {
      tabs[2].dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    })
    expect(document.activeElement).toBe(tabs[0])

    await act(async () => {
      tabs[1].click()
    })
    expect(onSelectTab).toHaveBeenCalledWith('groups')
  })

  it('keeps Graph Options portal host mounted when collapsed and restores via PanelToggle', async () => {
    const onToggleCollapsed = vi.fn()
    const onGraphOptionsTargetChange = vi.fn()

    await act(async () => {
      root.render(
        <CommandCenterRightRail
          {...makeProps({
            collapsed: true,
            onToggleCollapsed,
            onGraphOptionsTargetChange,
          })}
        />,
      )
    })

    const restore = container.querySelector<HTMLButtonElement>('.settings-right-rail-restore')
    expect(restore).not.toBeNull()
    expect(restore?.textContent).toContain('Details, groups & options')
    const hiddenOptionsSlot = container.querySelector<HTMLElement>('.command-graph-options-slot')
    expect(hiddenOptionsSlot).not.toBeNull()
    expect(hiddenOptionsSlot?.hidden).toBe(true)
    expect(onGraphOptionsTargetChange).toHaveBeenCalledWith(hiddenOptionsSlot)

    await act(async () => {
      restore?.click()
    })
    expect(onToggleCollapsed).toHaveBeenCalledTimes(1)
  })

  it('renders contextual Help for active view/tab, validates badge ARIA labels, and never triggers scrollIntoView on tab switches', async () => {
    const scrollIntoViewSpy = vi.fn()
    HTMLElement.prototype.scrollIntoView = scrollIntoViewSpy

    await act(async () => {
      root.render(
        <CommandCenterRightRail
          {...makeProps({
            activeTab: 'help',
            errorCount: 1,
            helpContext: {
              variant: 'ops',
              activeTableTab: 'groups',
              targetMode: 'tps',
            },
          })}
        />,
      )
    })

    const helpPanel = container.querySelector('[data-testid="command-center-panel-help"]')
    expect(helpPanel?.textContent).toContain('Target TPS')
    expect(helpPanel?.querySelector('p.settings-companion-eyebrow')?.textContent).toContain('OPS View')
    expect(helpPanel?.querySelector('h3.settings-companion-title')?.textContent?.trim()).not.toBe('')
    expect(helpPanel?.querySelector('h3.settings-companion-eyebrow')).toBeNull()
    const docLink = helpPanel?.querySelector<HTMLAnchorElement>('a.related-link')
    expect(docLink?.getAttribute('href')).toContain('projectId=proj-1')
    expect(container.querySelector('[aria-label="1 active error signature"]')).not.toBeNull()
    expect(container.querySelector('[aria-label="2 of 3 groups visible"]')).not.toBeNull()
    expect(scrollIntoViewSpy).not.toHaveBeenCalled()

    await act(async () => {
      root.render(
        <CommandCenterRightRail
          {...makeProps({
            activeTab: 'help',
            errorCount: 3,
            helpContext: {
              variant: 'grafana',
              activeTableTab: 'groups',
              activeGraphGroupTab: 'under_load',
              underLoadDisplayMode: 'heatmap',
              targetMode: 'vusers',
            },
          })}
        />,
      )
    })

    expect(container.querySelector('[aria-label="3 active error signatures"]')).not.toBeNull()
    expect(helpPanel?.textContent).toContain('Correlate performance with active VUser load')
    expect(helpPanel?.textContent).toContain('Heatmap mode displays a full-width Load Impact view.')
    expect(scrollIntoViewSpy).not.toHaveBeenCalled()
  })

  it('navigates rail tabs via keyboard without calling scrollIntoView, ignores modified shortcuts, and scrolls horizontally using bounding boxes', async () => {
    const scrollIntoViewSpy = vi.fn()
    HTMLElement.prototype.scrollIntoView = scrollIntoViewSpy
    const onSelectTab = vi.fn()

    await act(async () => {
      root.render(<CommandCenterRightRail {...makeProps({ activeTab: 'details', onSelectTab })} />)
    })

    const tabList = container.querySelector<HTMLElement>('[role="tablist"]')!
    const detailsTab = container.querySelector<HTMLButtonElement>('[role="tab"]')!
    const groupsTab = container.querySelectorAll<HTMLButtonElement>('[role="tab"]')[1]!
    const helpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).pop()!
    const focusSpy = vi.spyOn(helpTab, 'focus')
    Object.defineProperty(tabList, 'scrollWidth', { configurable: true, value: 400 })
    Object.defineProperty(tabList, 'clientWidth', { configurable: true, value: 260 })
    tabList.scrollLeft = 0
    vi.spyOn(tabList, 'getBoundingClientRect').mockReturnValue({
      left: 100, right: 360, top: 0, bottom: 32, width: 260, height: 32, x: 100, y: 0, toJSON: () => ({}),
    } as DOMRect)
    vi.spyOn(helpTab, 'getBoundingClientRect').mockReturnValue({
      left: 390, right: 440, top: 0, bottom: 32, width: 50, height: 32, x: 390, y: 0, toJSON: () => ({}),
    } as DOMRect)

    // Modifier shortcuts (Alt+ArrowRight / Meta+ArrowLeft) must pass through untouched.
    await act(async () => {
      detailsTab.focus()
      detailsTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', altKey: true, bubbles: true }))
      detailsTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', metaKey: true, bubbles: true }))
    })
    expect(onSelectTab).not.toHaveBeenCalled()
    expect(groupsTab).toBeDefined()

    await act(async () => {
      detailsTab.focus()
      detailsTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    })
    expect(onSelectTab).toHaveBeenCalledWith('help')
    expect(focusSpy).toHaveBeenCalledWith({ preventScroll: true })

    await act(async () => {
      root.render(<CommandCenterRightRail {...makeProps({ activeTab: 'help', onSelectTab })} />)
    })
    // Overflow right edge (440 - 360 = 80) scrolls tabList horizontally by exact bounding-box delta.
    expect(tabList.scrollLeft).toBe(80)
    expect(scrollIntoViewSpy).not.toHaveBeenCalled()
  })

  it('distinguishes real drag zoom spans from plain non-drag chart clicks', () => {
    expect(isDistinctChartZoomSpan({})).toBe(false)
    expect(isDistinctChartZoomSpan({ startMs: 1_000, endMs: undefined })).toBe(false)
    expect(isDistinctChartZoomSpan({ startMs: undefined, endMs: 6_000 })).toBe(false)
    expect(isDistinctChartZoomSpan({ startMs: Number.NaN, endMs: 6_000 })).toBe(false)
    expect(isDistinctChartZoomSpan({ startMs: 1_000, endMs: 1_000 })).toBe(false)
    expect(isDistinctChartZoomSpan({ startMs: 1_000, endMs: 6_000 })).toBe(true)
  })
})
