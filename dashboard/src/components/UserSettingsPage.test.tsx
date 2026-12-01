// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import UserSettingsPage from './UserSettingsPage'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
describe('UserSettingsPage', () => {
  let host: HTMLDivElement
  let root: Root
  beforeEach(() => { localStorage.clear(); host = document.createElement('div'); document.body.append(host); root = createRoot(host) })
  afterEach(() => { act(() => root.unmount()); host.remove(); localStorage.clear() })
  it('falls back to appearance for administrative destinations and exposes only personal navigation', () => {
    const change = vi.fn()
    act(() => root.render(<UserSettingsPage theme="dark" onThemeChange={change} destinationId="authentication" onDestinationChange={vi.fn()} />))
    const nav = host.querySelector('nav#personal-settings-navigation')!
    expect(nav.classList.contains('section-nav')).toBe(true)
    expect(nav.classList.contains('settings-task-navigation')).toBe(false)
    expect(nav.querySelector(':scope > div > h3')?.textContent).toBe('Personal')
    expect([...host.querySelectorAll('nav > div button')].map(button => button.textContent)).toEqual(['Appearance', 'Tables & editor', 'Notifications', 'Account'])
    const select = host.querySelector<HTMLSelectElement>('#personal-theme')!
    expect(select.labels?.[0]?.textContent).toBe('Dashboard Theme')
    act(() => { select.value = 'solarized-dark'; select.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(change).toHaveBeenCalledWith('solarized-dark')
    expect(host.textContent).not.toContain('Authentication')
    expect(host.querySelector('[role=note]')?.textContent).toContain('requires administrator access')
    // Same non-collapsible section list as administrator Settings, and the top bar's theme names.
    expect([...host.querySelectorAll('button')].some(button => /Collapse|Settings navigation/.test(button.textContent || '') || /Settings navigation/.test(button.getAttribute('aria-label') || ''))).toBe(false)
    expect([...select.options].map(option => option.textContent)).toEqual(['System (Auto)', 'Dark Theme', 'Light Theme', 'Solarized Dark', 'Solarized Light', 'Monokai Dimmed'])
  })
  it('links sections and presents the signed-in account without editable identity fields', () => {
    const navigate = vi.fn()
    act(() => root.render(<UserSettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="personal-account" onDestinationChange={navigate} authStatus={{ enabled: true, mode: 'local', authenticated: true, user: { subject: 'local:operator', display_name: 'Operator', email: 'operator@example.test', global_roles: [] } }} />))
    expect(host.querySelector('[aria-label="Your account"]')?.textContent).toContain('operator@example.test')
    expect(host.querySelector('input')).toBeNull()
    act(() => host.querySelector<HTMLButtonElement>('nav button')!.click())
    expect(navigate).toHaveBeenCalledWith('personal-appearance')
  })
  it('renders a personal-only right companion rail without deployment settings or search inputs', () => {
    const navigate = vi.fn()
    act(() => root.render(
      <UserSettingsPage
        theme="solarized-dark"
        onThemeChange={vi.fn()}
        destinationId="personal-appearance"
        onDestinationChange={navigate}
        authStatus={{
          enabled: true,
          mode: 'local',
          authenticated: true,
          user: { subject: 'local:viewer', display_name: 'Viewer User', email: 'viewer@example.test', global_roles: [] },
        }}
      />,
    ))

    const rail = host.querySelector('[data-testid="settings-right-rail"]')!
    expect(rail).toBeTruthy()
    expect(rail.textContent).toContain('Appearance')
    expect(rail.querySelector('input')).toBeNull()
    expect(rail.textContent).not.toContain('Authentication')

    const select = host.querySelector<HTMLSelectElement>('#personal-theme')!
    act(() => {
      select.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('Dashboard Theme')
    expect(rail.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('Solarized Dark')

    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    act(() => configuredTab.click())
    expect(rail.textContent).toContain('Viewer User')
    expect(rail.textContent).not.toContain('Controller & runtime')

    const wrapJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="personal.word_wrap"] button.settings-configured-jump')!
    act(() => wrapJump.click())
    expect(navigate).toHaveBeenCalledWith('personal-workspace')

    const collapseBtn = rail.querySelector<HTMLButtonElement>('button[aria-label="Collapse right sidebar"]')!
    act(() => collapseBtn.click())
    expect(host.querySelector('[data-testid="settings-right-rail"]')).toBeNull()
    const expandBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Expand right sidebar"]')!
    expect(expandBtn.textContent).toContain('Help & configured')
    act(() => expandBtn.click())
    expect(host.querySelector('[data-testid="settings-right-rail"]')).toBeTruthy()
  })

  it('reads returnTo from props instead of window.location.hash and forwards section changes', () => {
    window.location.hash = '#/settings?setting=personal-appearance'
    const navigate = vi.fn()
    act(() => root.render(
      <UserSettingsPage
        theme="dark"
        onThemeChange={vi.fn()}
        destinationId="personal-appearance"
        returnTo="#/monitoring"
        onDestinationChange={navigate}
      />,
    ))
    const returnLink = host.querySelector<HTMLAnchorElement>('.ux-return-banner a')
    expect(returnLink?.textContent).toContain('Return to Monitoring')
    act(() => host.querySelector<HTMLButtonElement>('nav#personal-settings-navigation button:nth-of-type(2)')!.click())
    expect(navigate).toHaveBeenCalledWith('personal-workspace')
  })
})
