// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SettingsRightRail from './SettingsRightRail'
import { DEFAULT_SETTINGS, normalizeDashboardSystemSettings } from './settingsPageModel'
import { setDesktopNotificationsEnabled } from '../hooks/useDesktopNotifications'
import type { WailsDesktopBridge } from '../desktop/desktopBridge'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('SettingsRightRail', () => {
  let host: HTMLDivElement
  let root: Root
  type BridgeWindow = typeof window & { go?: { main?: { App?: WailsDesktopBridge } } }

  beforeEach(() => {
    window.localStorage.clear()
    delete (window as BridgeWindow).go
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
  })

  afterEach(() => {
    act(() => root.unmount())
    host.remove()
    window.localStorage.clear()
    delete (window as BridgeWindow).go
  })

  it('implements WAI-ARIA tabs without aria-controls, keyboard tab navigation, and collapse/restore', () => {
    const onToggleCollapsed = vi.fn()
    const renderRail = (collapsed: boolean) => {
      act(() => {
        root.render(
          <SettingsRightRail
            mode="workspace"
            destinationId="platform"
            scopeLabel="Entire deployment"
            persistenceText="Saved on server"
            accessText="Editable (system admin)"
            selectedField={null}
            onClearSelection={vi.fn()}
            onJumpToSetting={vi.fn()}
            collapsed={collapsed}
            onToggleCollapsed={onToggleCollapsed}
            theme="dark"
            settings={DEFAULT_SETTINGS}
            savedSettings={DEFAULT_SETTINGS}
          />,
        )
      })
    }

    renderRail(false)
    const tabs = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs).toHaveLength(2)
    expect(tabs[0].getAttribute('aria-selected')).toBe('true')
    expect(tabs[1].getAttribute('aria-selected')).toBe('false')
    expect(tabs[0].hasAttribute('aria-controls')).toBe(false)
    expect(tabs[1].hasAttribute('aria-controls')).toBe(false)

    const panels = Array.from(host.querySelectorAll<HTMLElement>('[role="tabpanel"]'))
    expect(panels).toHaveLength(2)
    expect(panels[0].hidden).toBe(false)
    expect(panels[1].hidden).toBe(true)

    expect(host.querySelector('[data-testid="settings-panel-help"]')?.textContent).toContain('Controller & runtime')

    act(() => {
      tabs[0].focus()
      tabs[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(tabs[1].getAttribute('aria-selected')).toBe('true')
    expect(panels[0].hidden).toBe(true)
    expect(panels[1].hidden).toBe(false)
    expect(window.localStorage.getItem('apexload.settings.rightRailTab')).toBe('configured')

    act(() => {
      tabs[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    })
    expect(tabs[0].getAttribute('aria-selected')).toBe('true')

    const collapseBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Collapse right sidebar"]')!
    expect(collapseBtn.getAttribute('aria-expanded')).toBe('true')
    act(() => collapseBtn.click())
    expect(onToggleCollapsed).toHaveBeenCalledTimes(1)

    renderRail(true)
    const expandBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Expand right sidebar"]')!
    expect(expandBtn.getAttribute('aria-expanded')).toBe('false')
    expect(expandBtn.textContent).toContain('Help & configured')
    act(() => expandBtn.click())
    expect(onToggleCollapsed).toHaveBeenCalledTimes(2)
  })

  it('shows field help details with active option highlighting and resets via Panel overview', () => {
    const onClearSelection = vi.fn()
    const draft = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      general: { ...DEFAULT_SETTINGS.general, max_concurrent_tests: 25 },
      auth: { ...DEFAULT_SETTINGS.auth, mode: 'oidc' },
    })

    act(() => {
      root.render(
        <SettingsRightRail
          mode="workspace"
          destinationId="platform"
          scopeLabel="Entire deployment"
          persistenceText="Saved on server"
          accessText="Editable (system admin)"
          selectedField={{ key: 'general.max_concurrent_tests' }}
          onClearSelection={onClearSelection}
          onJumpToSetting={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          theme="dark"
          settings={draft}
          savedSettings={DEFAULT_SETTINGS}
        />,
      )
    })

    const fieldHelp = host.querySelector('[data-testid="settings-field-help"]')!
    expect(fieldHelp.textContent).toContain('Max Concurrent Tests')
    expect(host.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('25')
    expect(host.querySelector('[data-testid="settings-help-saved-value"]')?.textContent).toBe('10')
    expect(host.querySelector('[data-testid="settings-help-default-value"]')?.textContent).toBe('10')
    expect(fieldHelp.textContent).toContain('Unsaved')

    act(() => {
      fieldHelp.querySelector<HTMLButtonElement>('button')?.click()
    })
    expect(onClearSelection).toHaveBeenCalledTimes(1)

    act(() => {
      root.render(
        <SettingsRightRail
          mode="workspace"
          destinationId="authentication"
          scopeLabel="Entire deployment"
          persistenceText="Saved on server"
          accessText="Editable (system admin)"
          selectedField={{ key: 'auth.mode' }}
          onClearSelection={onClearSelection}
          onJumpToSetting={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          theme="dark"
          settings={draft}
          savedSettings={DEFAULT_SETTINGS}
        />,
      )
    })

    const currentOption = host.querySelector('.settings-help-option.current')
    expect(currentOption?.textContent).toContain('Native OIDC')
    expect(currentOption?.textContent).toContain('Active')
  })

  it('filters configured settings, clears empty search state, and dispatches jump requests', () => {
    window.localStorage.setItem('apexload.settings.rightRailTab', 'configured')
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    try {
      const onJump = vi.fn()
      const draft = normalizeDashboardSystemSettings({
        ...DEFAULT_SETTINGS,
        general: { ...DEFAULT_SETTINGS.general, max_concurrent_tests: 44 },
      })

      act(() => {
        root.render(
          <SettingsRightRail
            mode="workspace"
            destinationId="platform"
            scopeLabel="Entire deployment"
            persistenceText="Saved on server"
            accessText="Editable (system admin)"
            selectedField={{ key: 'general.max_concurrent_tests' }}
            onClearSelection={vi.fn()}
            onJumpToSetting={onJump}
            collapsed={false}
            onToggleCollapsed={vi.fn()}
            theme="dark"
            settings={draft}
            savedSettings={DEFAULT_SETTINGS}
          />,
        )
      })

      expect(host.querySelector('[role="search"]')).toBeTruthy()
      expect(host.querySelector('search')).toBeNull()
      expect(errorSpy.mock.calls.flat().join(' ')).not.toContain('unrecognized in this browser')

      const selectedEntry = host.querySelector('[data-setting-entry="general.max_concurrent_tests"]')
      expect(selectedEntry?.classList.contains('selected')).toBe(true)

      const unsavedBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('.settings-configured-filter-btn'))
        .find(btn => btn.textContent?.startsWith('Unsaved'))!
      expect(unsavedBtn).toBeTruthy()
      act(() => unsavedBtn.click())
      expect(host.querySelectorAll('.settings-configured-entry')).toHaveLength(1)

      const searchInput = host.querySelector<HTMLInputElement>('[role="search"] input[type="search"]')!
      act(() => {
        const proto = Object.getPrototypeOf(searchInput)
        Object.getOwnPropertyDescriptor(proto, 'value')?.set?.call(searchInput, 'zzz-no-match')
        searchInput.dispatchEvent(new Event('input', { bubbles: true }))
      })
      expect(host.textContent).toContain('No configured settings match.')

      const clearBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Clear search')!
      act(() => clearBtn.click())

      const jumpBtn = host.querySelector<HTMLButtonElement>('[data-setting-entry="general.max_concurrent_tests"] button.settings-configured-jump')!
      act(() => jumpBtn.click())
      expect(onJump).toHaveBeenCalledWith(expect.objectContaining({
        key: 'general.max_concurrent_tests',
        destinationId: 'platform',
      }))
    } finally {
      errorSpy.mockRestore()
    }
  })

  it('omits search/admin data in personal mode and updates reactively when desktop notifications change', () => {
    ;(window as BridgeWindow).go = { main: { App: {} as WailsDesktopBridge } }
    window.localStorage.setItem('apexload.settings.rightRailTab', 'configured')

    act(() => {
      root.render(
        <SettingsRightRail
          mode="personal"
          destinationId="personal-notifications"
          scopeLabel="This browser only"
          persistenceText="Saves in this browser"
          accessText="Editable in this browser"
          selectedField={{ key: 'personal.desktop_notifications' }}
          onClearSelection={vi.fn()}
          onJumpToSetting={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          theme="dark"
        />,
      )
    })

    expect(host.querySelector('input')).toBeNull()
    expect(host.querySelector('[role="search"]')).toBeNull()
    expect(host.querySelector('search')).toBeNull()
    expect(host.querySelector('[data-setting-entry="personal.account.summary"] button')).toBeNull()
    const desktopEntry = host.querySelector('[data-setting-entry="personal.desktop_notifications"]')!
    expect(desktopEntry.textContent).toContain('Enabled')
    expect(desktopEntry.textContent).not.toContain('Changed')

    const helpTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(t => t.textContent?.includes('Help'))!
    act(() => { helpTab.click() })
    const helpCard = host.querySelector('[data-testid="settings-field-help"]')!
    expect(helpCard.textContent).toContain('Default')
    expect(helpCard.textContent).not.toContain('Changed')
    expect(host.querySelector('[data-testid="settings-help-default-value"]')?.textContent).toBe('Enabled')

    act(() => {
      setDesktopNotificationsEnabled(false)
    })
    expect(host.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('Disabled')
    expect(host.querySelector('[data-testid="settings-help-default-value"]')?.textContent).toBe('Enabled')
    expect(helpCard.textContent).toContain('Changed')

    const configuredTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(t => t.textContent?.includes('Configured'))!
    act(() => { configuredTab.click() })
    const updatedDesktopEntry = host.querySelector('[data-setting-entry="personal.desktop_notifications"]')!
    expect(updatedDesktopEntry.textContent).toContain('Disabled')
    expect(updatedDesktopEntry.textContent).toContain('Changed')
  })

  it('shows Loading/Unavailable in Help tab without active option highlight when system settings cannot be read and syncs poolQuotaDraftDirty', () => {
    window.localStorage.setItem('apexload.settings.rightRailTab', 'help')
    act(() => {
      root.render(
        <SettingsRightRail
          mode="workspace"
          destinationId="authentication"
          scopeLabel="Entire deployment"
          persistenceText="Saved on server"
          accessText="Editable (system admin)"
          selectedField={{ key: 'auth.mode' }}
          onClearSelection={vi.fn()}
          onJumpToSetting={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          theme="dark"
          loading={true}
        />,
      )
    })
    expect(host.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('Loading…')
    expect(host.querySelector('.settings-help-option.current')).toBeNull()

    act(() => {
      root.render(
        <SettingsRightRail
          mode="workspace"
          destinationId="limits"
          scopeLabel="Active project"
          persistenceText="Saved in panel"
          accessText="Editable (project manager)"
          selectedField={{ key: 'project.pool_quotas' }}
          onClearSelection={vi.fn()}
          onJumpToSetting={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          theme="dark"
          loadFailed={true}
          poolQuotaDraftDirty={true}
        />,
      )
    })
    expect(host.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('Unsaved')
    expect(host.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('Pending edits')

    const configuredTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    act(() => configuredTab.click())
    expect(host.querySelector('[data-testid="settings-configured-panel"]')?.textContent).toContain('visible below.')
  })

  it('resets Unsaved filter back to All settings once unsavedCount clears to 0', () => {
    window.localStorage.setItem('apexload.settings.rightRailTab', 'configured')
    const saved = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    const dirty1 = normalizeDashboardSystemSettings({
      ...saved,
      general: { ...saved.general, max_concurrent_tests: 25 },
    })
    const dirty2 = normalizeDashboardSystemSettings({
      ...saved,
      general: { ...saved.general, max_concurrent_tests: 30 },
    })

    const renderWith = (current: typeof saved) => {
      act(() => {
        root.render(
          <SettingsRightRail
            mode="workspace"
            destinationId="platform"
            scopeLabel="Entire deployment"
            persistenceText="Saved on server"
            accessText="Editable (system admin)"
            selectedField={null}
            onClearSelection={vi.fn()}
            onJumpToSetting={vi.fn()}
            collapsed={false}
            onToggleCollapsed={vi.fn()}
            theme="dark"
            settings={current}
            savedSettings={saved}
          />,
        )
      })
    }

    renderWith(dirty1)
    const getFilterBtn = (prefix: string) =>
      Array.from(host.querySelectorAll<HTMLButtonElement>('.settings-configured-filter-btn')).find(btn =>
        btn.textContent?.startsWith(prefix),
      )

    const unsavedBtn = getFilterBtn('Unsaved')!
    expect(unsavedBtn).toBeTruthy()
    act(() => unsavedBtn.click())
    expect(getFilterBtn('Unsaved')?.getAttribute('aria-pressed')).toBe('true')
    expect(host.querySelector('[data-setting-entry="general.api_endpoint"]')).toBeNull()

    // Save/discard clears unsavedCount to 0 and resets filter state to All settings.
    renderWith(saved)
    expect(getFilterBtn('Unsaved')).toBeUndefined()
    expect(getFilterBtn('All settings')?.getAttribute('aria-pressed')).toBe('true')

    // A later edit must keep All settings active instead of silently snapping back to Unsaved.
    renderWith(dirty2)
    expect(getFilterBtn('All settings')?.getAttribute('aria-pressed')).toBe('true')
    expect(getFilterBtn('Unsaved')?.getAttribute('aria-pressed')).toBe('false')
    expect(host.querySelector('[data-setting-entry="general.api_endpoint"]')).toBeTruthy()
  })

  it('omits deployment groups and shows Restricted in Help when system settings are restricted for non-sysadmin', () => {
    window.localStorage.setItem('apexload.settings.rightRailTab', 'help')
    act(() => {
      root.render(
        <SettingsRightRail
          mode="workspace"
          destinationId="limits"
          scopeLabel="Project: Checkout"
          persistenceText="Saved in panel"
          accessText="Editable (project manager)"
          selectedField={{ key: 'auth.mode' }}
          onClearSelection={vi.fn()}
          onJumpToSetting={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          theme="dark"
          canManageSystem={false}
          loading={false}
          loadFailed={false}
        />,
      )
    })

    expect(host.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('Restricted')
    expect(host.querySelector('.settings-help-option.current')).toBeNull()

    const configuredTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    act(() => configuredTab.click())

    const configuredPanel = host.querySelector('[data-testid="settings-configured-panel"]')!
    expect(configuredPanel.textContent).toContain('Deployment settings require global read access')
    expect(configuredPanel.querySelector('[data-setting-entry="general.api_endpoint"]')).toBeNull()
    expect(configuredPanel.querySelector('[data-setting-entry="auth.mode"]')).toBeNull()
  })
})
