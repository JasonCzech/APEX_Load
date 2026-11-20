// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import AccessNavigation from './AccessNavigation'
import { accessHref } from './accessDestinations'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const EXPECTED = ['Users', 'Service accounts', 'Audit & review', 'Authentication', 'Domain feature policy', 'Import credential policy', 'Roles & access matrix', 'Project redaction rules', 'Project secrets']

describe('AccessNavigation', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    window.location.hash = ''
  })

  const entries = () => Array.from(container.querySelectorAll('nav[aria-label="Access administration"] :is(a, button)'))
  const labels = () => entries().map(entry => entry.querySelector('span')?.textContent)
  const current = () => entries().filter(entry => entry.getAttribute('aria-current') === 'page').map(entry => entry.querySelector('span')?.textContent)

  it('keeps the same entries in the same order whichever section is current', async () => {
    await act(async () => root.render(<AccessNavigation currentView="users" />))
    expect(labels()).toEqual(EXPECTED)
    expect(current()).toEqual(['Users'])

    await act(async () => root.render(<AccessNavigation currentSetting="audit" />))
    expect(labels()).toEqual(EXPECTED)
    expect(current()).toEqual(['Audit & review'])

    await act(async () => root.render(<AccessNavigation currentView="create-account" />))
    expect(labels()).toEqual(EXPECTED)
    expect(current()).toEqual(['Service accounts'])

    await act(async () => root.render(<AccessNavigation currentView="review" />))
    expect(current()).toEqual(['Audit & review'])
  })

  it('links identity views from policy pages and switches them in place on the Access page', async () => {
    await act(async () => root.render(<AccessNavigation currentSetting="redaction" />))
    const users = entries().find(entry => entry.textContent?.startsWith('Users'))
    expect(users?.tagName).toBe('A')
    expect(users?.getAttribute('href')).toContain('accessView=users')

    const onSelectView = vi.fn()
    await act(async () => root.render(<AccessNavigation currentView="users" onSelectView={onSelectView} counts={{ users: 2, accounts: 1, reviewAttention: 3 }} />))
    // Access review lives under Audit & review; its attention count shows on the Audit & review entry.
    const activity = entries().find(entry => entry.textContent?.startsWith('Audit & review'))
    expect(activity?.tagName).toBe('BUTTON')
    const badge = activity?.querySelector('.access-attention-badge')
    expect(badge?.querySelector('[aria-hidden="true"]')?.textContent).toBe('3')
    expect(badge?.querySelector('.sr-only')?.textContent).toBe('3 access review items need attention')
    // Audit & review shows no row count: loaded pages are not a total.
    expect(activity?.querySelector('strong')).toBeNull()
    await act(async () => activity?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(onSelectView).toHaveBeenCalledWith('events')
    expect(entries().find(entry => entry.textContent?.startsWith('Authentication'))?.tagName).toBe('A')
  })

  it('says which policy entry leaves Access for Shared assets and prefers authoritative currentHash over stale window hash', async () => {
    window.location.hash = '#/dashboard?projectId=stale-proj'
    await act(async () => root.render(<AccessNavigation currentView="accounts" currentHash="#/access?accessView=accounts&projectId=p-1" />))
    const secrets = entries().find(entry => entry.textContent?.startsWith('Project secrets'))
    expect(secrets?.getAttribute('href')).toMatch(/^#\/shared-assets\?section=secrets/)
    expect(secrets?.getAttribute('href')).toContain('returnTo=%23%2Faccess%3FaccessView%3Daccounts%26projectId%3Dp-1')
    expect(secrets?.getAttribute('href')).toContain('projectId=p-1')
    expect(secrets?.querySelector('.settings-nav-elsewhere')?.textContent).toBe('Opens Shared assets')
    expect(entries().filter(entry => entry.querySelector('.settings-nav-elsewhere')).map(entry => entry.querySelector('span')?.textContent)).toEqual(['Project secrets'])
  })

  it('hides the People group when canViewPeople is false while keeping Security policy and Governance audit fallback', async () => {
    await act(async () => root.render(<AccessNavigation currentSetting="redaction" canViewPeople={false} />))
    expect(labels()).toEqual(['Authentication', 'Domain feature policy', 'Import credential policy', 'Roles & access matrix', 'Project redaction rules', 'Project secrets'])
    expect(labels()).not.toContain('Users')
    expect(labels()).not.toContain('Service accounts')
    expect(labels()).not.toContain('Audit & review')

    await act(async () => root.render(<AccessNavigation currentSetting="audit" canViewPeople={false} canViewAudit={true} />))
    expect(labels()).toEqual(['Authentication', 'Domain feature policy', 'Import credential policy', 'Roles & access matrix', 'Project redaction rules', 'Project secrets', 'Governance audit'])
    expect(current()).toEqual(['Governance audit'])
  })

  it('hides settings-owned Security policy entries when canAccessSecurityPolicies is false', async () => {
    await act(async () => root.render(<AccessNavigation currentView="users" canAccessSecurityPolicies={false} />))
    expect(labels()).not.toContain('Authentication')
    expect(labels()).not.toContain('Domain feature policy')
    expect(labels()).not.toContain('Import credential policy')
    expect(labels()).not.toContain('Roles & access matrix')
    expect(labels()).not.toContain('Project redaction rules')
    expect(labels()).toContain('Project secrets')

    await act(async () => root.render(<AccessNavigation currentSetting="audit" canAccessSecurityPolicies={false} canViewPeople={false} canViewAudit={true} />))
    expect(labels()).toEqual(['Project secrets', 'Governance audit'])
    expect(current()).toEqual(['Governance audit'])
  })

  it('hides Domain feature policy when canManageDomainFeatures is false unless active', async () => {
    await act(async () => root.render(<AccessNavigation currentView="users" canManageDomainFeatures={false} />))
    expect(labels()).not.toContain('Domain feature policy')

    await act(async () => root.render(<AccessNavigation currentSetting="features" canManageDomainFeatures={false} />))
    expect(labels()).toContain('Domain feature policy')
  })

  it('uses authoritative currentHash for People links when onSelectView is omitted and stays SSR-safe in accessHref', async () => {
    window.location.hash = '#/settings?setting=platform&projectId=stale-proj&applicationId=stale-app'
    await act(async () => root.render(
      <AccessNavigation
        currentSetting="redaction"
        currentHash="#/access?setting=redaction&projectId=p-new&applicationId=app-new"
      />,
    ))
    const users = entries().find(entry => entry.textContent?.startsWith('Users'))
    expect(users?.tagName).toBe('A')
    expect(users?.getAttribute('href')).toBe('#/access?accessView=users&projectId=p-new&applicationId=app-new')

    // Simulate SSR absence of window cleanly for accessHref.
    vi.stubGlobal('window', undefined)
    try {
      expect(accessHref('accounts')).toBe('#/access?accessView=accounts')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('filters People entries by per-view capabilities and falls back to Governance audit when activity is hidden', async () => {
    await act(async () => root.render(
      <AccessNavigation
        currentView="users"
        canViewPeople={true}
        canUseUsers={true}
        canManageServiceAccounts={false}
        canViewUserActivity={true}
      />,
    ))
    expect(labels()).toContain('Users')
    expect(labels()).not.toContain('Service accounts')
    expect(labels()).toContain('Audit & review')

    await act(async () => root.render(
      <AccessNavigation
        currentSetting="redaction"
        canViewPeople={true}
        canUseUsers={true}
        canManageServiceAccounts={false}
        canViewUserActivity={false}
        canViewAudit={true}
      />,
    ))
    expect(labels()).toContain('Users')
    expect(labels()).not.toContain('Service accounts')
    expect(labels()).not.toContain('Audit & review')
    expect(labels()).toContain('Governance audit')
  })

  it('renders scope pills on Security policy links via aria-labelledby/aria-describedby and manages mobile disclosure state', async () => {
    const heading = document.createElement('h3')
    heading.setAttribute('data-access-section-heading', 'accounts')
    heading.tabIndex = -1
    document.body.appendChild(heading)
    try {
      const onSelectView = vi.fn()
      await act(async () => root.render(
        <AccessNavigation
          currentView="users"
          onSelectView={onSelectView}
        />,
      ))

      const authLink = entries().find(entry => entry.querySelector('span')?.textContent === 'Authentication')
      expect(authLink?.getAttribute('aria-labelledby')).toBeTruthy()
      const labelledEl = document.getElementById(authLink!.getAttribute('aria-labelledby')!)
      expect(labelledEl?.textContent).toBe('Authentication')
      const describedEl = document.getElementById(authLink!.getAttribute('aria-describedby')!)
      expect(describedEl?.querySelector('.access-nav-scope')?.textContent).toBe('Deployment')

      const featureLink = entries().find(entry => entry.querySelector('span')?.textContent === 'Domain feature policy')
      expect(document.getElementById(featureLink!.getAttribute('aria-describedby')!)?.querySelector('.access-nav-scope')?.textContent).toBe('Domain')
      const redactionLink = entries().find(entry => entry.querySelector('span')?.textContent === 'Project redaction rules')
      expect(document.getElementById(redactionLink!.getAttribute('aria-describedby')!)?.querySelector('.access-nav-scope')?.textContent).toBe('Project')

      const toggle = container.querySelector<HTMLButtonElement>('.access-browse-button')!
      const nav = container.querySelector<HTMLElement>('#access-task-navigation')!
      expect(toggle).toBeTruthy()
      expect(toggle.getAttribute('aria-expanded')).toBe('false')
      expect(toggle.getAttribute('aria-controls')).toBe('access-task-navigation')
      expect(toggle.getAttribute('aria-label')).toBe('Expand Access navigation')
      expect(nav.classList.contains('is-open')).toBe(false)

      await act(async () => toggle.click())
      expect(toggle.getAttribute('aria-expanded')).toBe('true')
      expect(toggle.getAttribute('aria-label')).toBe('Collapse Access navigation')
      expect(nav.classList.contains('is-open')).toBe(true)

      // Dirty guard canceling view change keeps currentView unchanged and keeps the disclosure drawer open.
      const accountsBtn = entries().find(entry => entry.querySelector('span')?.textContent === 'Service accounts') as HTMLButtonElement
      await act(async () => {
        accountsBtn.focus()
        accountsBtn.click()
      })
      expect(onSelectView).toHaveBeenCalledWith('accounts')
      expect(nav.classList.contains('is-open')).toBe(true)

      // Escape closes the disclosure drawer and returns focus to the toggle button.
      await act(async () => {
        accountsBtn.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      })
      expect(nav.classList.contains('is-open')).toBe(false)
      expect(document.activeElement).toBe(toggle)

      // Opening and switching to a different view closes the drawer and focuses the destination heading.
      await act(async () => toggle.click())
      await act(async () => {
        accountsBtn.focus()
        root.render(<AccessNavigation currentView="accounts" onSelectView={onSelectView} />)
      })
      await act(async () => {
        await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
      })
      expect(nav.classList.contains('is-open')).toBe(false)
      expect(document.activeElement).toBe(heading)

      // Clicking Users while on the "onboard" subview triggers navigation without closing prematurely before dirty guard check.
      const subviewSelect = vi.fn()
      await act(async () => root.render(<AccessNavigation currentView="onboard" onSelectView={subviewSelect} />))
      await act(async () => toggle.click())
      const usersBtn = entries().find(entry => entry.querySelector('span')?.textContent === 'Users') as HTMLButtonElement
      expect(usersBtn.getAttribute('aria-current')).toBe('page')
      await act(async () => {
        usersBtn.focus()
        usersBtn.click()
      })
      expect(subviewSelect).toHaveBeenCalledWith('users')
      // Because currentView remained "onboard" (e.g., guard canceled), the drawer stays open and focused.
      expect(nav.classList.contains('is-open')).toBe(true)

      // Clicking the already-active view with no dirty guard collapses the drawer and focuses the section heading.
      await act(async () => root.render(<AccessNavigation currentView="users" onSelectView={subviewSelect} />))
      await act(async () => toggle.click())
      expect(nav.classList.contains('is-open')).toBe(true)
      const activeUsersBtn = entries().find(entry => entry.querySelector('span')?.textContent === 'Users') as HTMLButtonElement
      await act(async () => {
        activeUsersBtn.focus()
        activeUsersBtn.click()
      })
      await act(async () => {
        await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
      })
      expect(nav.classList.contains('is-open')).toBe(false)
      expect(document.activeElement).toBe(heading)
    } finally {
      heading.remove()
    }
  })
})
