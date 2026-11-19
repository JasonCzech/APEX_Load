// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AccessRightRail, {
  ACCESS_RIGHT_RAIL_TAB_KEY,
} from './AccessRightRail'
import { DEFAULT_SETTINGS } from './settingsPageModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('AccessRightRail', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
  })

  afterEach(() => {
    act(() => root.unmount())
    host.remove()
    window.localStorage.clear()
  })

  it('renders Details | Help | Configured when hasDetailsTab is true and auto-switches between Details and Help', () => {
    const onClearSelection = vi.fn()
    const renderRail = (props: {
      selectedField?: { key: string } | null
      detailsFocusTrigger?: number
      detailsSlot?: JSX.Element | null
    } = {}) => {
      act(() => {
        root.render(
          <AccessRightRail
            hasDetailsTab={true}
            detailsSlot={props.detailsSlot ?? <div className="sample-details">Alice Details</div>}
            detailsFocusTrigger={props.detailsFocusTrigger ?? 0}
            destinationId="users"
            scopeLabel="Global, domain & project roles"
            persistenceText="Saved immediately per action"
            accessText="Editable (system admin)"
            selectedField={props.selectedField ?? null}
            onClearSelection={onClearSelection}
            onJumpToSetting={vi.fn()}
            collapsed={false}
            onToggleCollapsed={vi.fn()}
            canManageSystem={true}
            canUseUsers={true}
            accessCounts={{ users: 3 }}
            settings={DEFAULT_SETTINGS}
            savedSettings={DEFAULT_SETTINGS}
            userFilters={{ query: 'alice', status: '', role: '', domainID: '', projectID: '' }}
          />,
        )
      })
    }

    renderRail()
    const tabs = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs.map(t => t.textContent?.replace(/\d+$/, '').trim())).toEqual(['Details', 'Help', 'Configured'])
    expect(tabs[0].getAttribute('aria-selected')).toBe('true')
    expect(tabs[0].hasAttribute('aria-controls')).toBe(false)
    expect(host.querySelector('[data-testid="settings-panel-details"]')?.textContent).toContain('Alice Details')

    // Focusing a center field while Details is active switches synchronously to Help.
    renderRail({ selectedField: { key: 'access.users.filters' } })
    expect(tabs[1].getAttribute('aria-selected')).toBe('true')
    expect(host.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('User Directory Filters')
    expect(host.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('1 filter active')

    // Panel overview button triggers onClearSelection.
    act(() => {
      host.querySelector<HTMLButtonElement>('[data-testid="settings-field-help"] button')?.click()
    })
    expect(onClearSelection).toHaveBeenCalledTimes(1)

    // Bumping detailsFocusTrigger synchronously switches back to Details.
    renderRail({ selectedField: null, detailsFocusTrigger: 1 })
    expect(tabs[0].getAttribute('aria-selected')).toBe('true')
    expect(host.querySelector('[data-testid="settings-panel-details"]')?.closest('section')?.hidden).toBe(false)
  })

  it('omits Details tab when hasDetailsTab is false without overwriting stored Details preference', () => {
    window.localStorage.setItem(ACCESS_RIGHT_RAIL_TAB_KEY, 'details')
    const onToggleCollapsed = vi.fn()

    const renderSettingsHost = (
      collapsed = false,
      selectedField: { key: string; rowIndex?: number } | null = null,
      hasDetailsTab = false,
    ) => {
      act(() => {
        root.render(
          <AccessRightRail
            hasDetailsTab={hasDetailsTab}
            destinationId={hasDetailsTab ? 'users' : 'authentication'}
            scopeLabel="Entire deployment"
            persistenceText="Saved on server"
            accessText="Editable (system admin)"
            selectedField={selectedField}
            onClearSelection={vi.fn()}
            onJumpToSetting={vi.fn()}
            collapsed={collapsed}
            onToggleCollapsed={onToggleCollapsed}
            canManageSystem={true}
            settings={DEFAULT_SETTINGS}
            savedSettings={DEFAULT_SETTINGS}
          />,
        )
      })
    }

    renderSettingsHost(false)
    const tabs = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs).toHaveLength(2)
    expect(tabs[0].textContent).toBe('Help')
    expect(tabs[0].getAttribute('aria-selected')).toBe('true')
    expect(window.localStorage.getItem(ACCESS_RIGHT_RAIL_TAB_KEY)).toBe('details')

    // Selecting a field while Details is unavailable shows Help without clobbering the stored Details tab.
    renderSettingsHost(false, { key: 'auth.mode' }, false)
    const tabsWithField = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabsWithField[0].getAttribute('aria-selected')).toBe('true')
    expect(host.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('auth.mode')
    expect(window.localStorage.getItem(ACCESS_RIGHT_RAIL_TAB_KEY)).toBe('details')

    // Returning to a Details-capable view restores Details immediately.
    renderSettingsHost(false, null, true)
    const restoredTabs = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(restoredTabs[0].textContent).toBe('Details')
    expect(restoredTabs[0].getAttribute('aria-selected')).toBe('true')

    // Go back to a non-Details view and verify keyboard navigation + collapse behavior.
    renderSettingsHost(false, null, false)
    const nonDetailsTabs = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]'))

    // Keyboard tab navigation (ArrowRight -> Configured, Home -> Help).
    act(() => {
      nonDetailsTabs[0].focus()
      nonDetailsTabs[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(nonDetailsTabs[1].getAttribute('aria-selected')).toBe('true')
    expect(window.localStorage.getItem(ACCESS_RIGHT_RAIL_TAB_KEY)).toBe('configured')

    act(() => {
      nonDetailsTabs[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    })
    expect(nonDetailsTabs[0].getAttribute('aria-selected')).toBe('true')

    const collapseBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Collapse right sidebar"]')!
    act(() => collapseBtn.click())
    expect(onToggleCollapsed).toHaveBeenCalledTimes(1)

    renderSettingsHost(true)
    const expandBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Expand right sidebar"]')!
    expect(expandBtn.textContent).toContain('Help & configured')
  })

  it('renders empty details hint, filters Configured entries without <search>, and dispatches jumps', () => {
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    const onJump = vi.fn()
    try {
      act(() => {
        root.render(
          <AccessRightRail
            hasDetailsTab={true}
            detailsSlot={null}
            detailsEmptyTitle="No user selected"
            detailsEmptyHint="Pick a row to inspect."
            destinationId="users"
            scopeLabel="Global, domain & project roles"
            persistenceText="Saved immediately per action"
            accessText="Editable (system admin)"
            selectedField={null}
            onClearSelection={vi.fn()}
            onJumpToSetting={onJump}
            collapsed={false}
            onToggleCollapsed={vi.fn()}
            canManageSystem={true}
            canUseUsers={true}
            canManageServiceAccounts={true}
            accessCounts={{ users: 5, accounts: 2 }}
            settings={DEFAULT_SETTINGS}
            savedSettings={DEFAULT_SETTINGS}
            userDraftDirty={true}
          />,
        )
      })

      expect(host.querySelector('[data-testid="settings-panel-details"]')?.textContent).toContain('No user selected')

      const configuredTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
        .find(tab => tab.textContent?.includes('Configured'))!
      act(() => configuredTab.click())

      expect(host.querySelector('[role="search"]')).toBeTruthy()
      expect(host.querySelector('search')).toBeNull()
      expect(errorSpy.mock.calls.flat().join(' ')).not.toContain('unrecognized in this browser')

      const jumpBtn = host.querySelector<HTMLButtonElement>('[data-setting-entry="access.identity.users"] button.settings-configured-jump')!
      act(() => jumpBtn.click())
      expect(onJump).toHaveBeenCalledWith(expect.objectContaining({
        key: 'access.identity.users',
        destinationId: 'users',
      }))
    } finally {
      errorSpy.mockRestore()
    }
  })
})
