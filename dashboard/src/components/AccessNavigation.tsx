import './Access.css'
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { useSectionListKeys } from './ux/useSectionListKeys'
import { SETTINGS_DESTINATIONS, destinationTitle, settingsHref, settingsOwner } from './settingsNavigation'
import { sharedAssetsHrefWithReturn } from './sharedAssetsNavigation'
import { accessHref, type AccessView } from './accessDestinations'

export interface AccessNavigationCounts {
  /** Totals only, never filtered or loaded-page counts. */
  users?: number
  accounts?: number
  reviewAttention?: number
}

// Access review is a sub-tab of Audit & review, so it is not repeated here.
const PEOPLE_ITEMS: ReadonlyArray<{ id: 'users' | 'accounts' | 'activity' | 'directory-mappings'; label: string; view: AccessView }> = [
  { id: 'users', label: 'Users', view: 'users' },
  { id: 'directory-mappings', label: 'Directory mappings', view: 'directory-mappings' },
  { id: 'accounts', label: 'Service accounts', view: 'accounts' },
  { id: 'activity', label: 'Audit & review', view: 'events' },
]

// The same names the Settings list and each page card use, defined once.
const POLICY_ITEMS = SETTINGS_DESTINATIONS
  .filter(item => item.group === 'Access & Security')
  .map(item => [item.id, item.title, item.scope] as const)

const SCOPE_BADGE_LABELS: Record<'deployment' | 'domain' | 'project' | 'browser', string> = {
  deployment: 'Deployment',
  domain: 'Domain',
  project: 'Project',
  browser: 'Browser',
}

function peopleItemFor(view: AccessView | undefined): (typeof PEOPLE_ITEMS)[number]['id'] {
  if (view === 'directory-mappings') return view
  if (view === 'accounts' || view === 'create-account') return 'accounts'
  if (view === 'events' || view === 'usage' || view === 'review') return 'activity'
  return 'users'
}

/**
 * Section list for the Access page, shared by its identity views and the
 * security-policy settings it owns. Entries and their order never change; the
 * current one is marked, the same way the Settings section list works.
 */
export default function AccessNavigation({ currentSetting, currentView, currentHash, counts = {}, onSelectView, canViewPeople = true, canUseUsers = canViewPeople, canManageDirectory = false, canManageServiceAccounts = canViewPeople, canViewUserActivity = canViewPeople, canManageDomainFeatures = true, canViewAudit = false, canAccessSecurityPolicies = true }: {
  currentSetting?: string
  currentView?: AccessView
  /** Authoritative route hash from React router state (used before async window.location.hash sync). */
  currentHash?: string
  counts?: AccessNavigationCounts
  /** On the Access page the identity views switch in place (keeping the unsaved-changes guard). */
  onSelectView?: (view: AccessView) => void
  canViewPeople?: boolean
  canUseUsers?: boolean
  canManageDirectory?: boolean
  canManageServiceAccounts?: boolean
  canViewUserActivity?: boolean
  /** Hides Domain feature policy when the active session cannot manage system configuration. */
  canManageDomainFeatures?: boolean
  /** Shows Governance audit fallback link when People is unavailable and the session holds view_audit. */
  canViewAudit?: boolean
  /** Hides settings-owned Security policy entries when the session cannot open SettingsPage policy views. */
  canAccessSecurityPolicies?: boolean
}) {
  const { hasDirtyGuard } = useNavigationGuardRunner()
  const navRef = useSectionListKeys()
  const navElementRef = useRef<HTMLElement | null>(null)
  const browseButtonRef = useRef<HTMLButtonElement | null>(null)
  const idBase = useId().replace(/:/g, '')
  const [mobileNavOpen, setMobileNavOpen] = useState(false)
  const setNavRef = useCallback((element: HTMLElement | null) => {
    navElementRef.current = element
    navRef(element)
  }, [navRef])

  const focusSectionHeadingOrToggle = useCallback(() => {
    requestAnimationFrame(() => {
      const target = document.querySelector<HTMLElement>('[data-access-section-heading], #settings-destination-title')
      if (target) {
        target.focus({ preventScroll: true })
      } else {
        browseButtonRef.current?.focus({ preventScroll: true })
      }
    })
  }, [])

  const activeSectionKey = `${currentSetting || ''}:${currentView || ''}`
  const previousSectionKeyRef = useRef(activeSectionKey)
  useEffect(() => {
    if (!mobileNavOpen) return undefined
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      const navEl = navElementRef.current
      const active = document.activeElement
      if (active === browseButtonRef.current || (navEl && active instanceof Node && navEl.contains(active))) {
        event.preventDefault()
        event.stopPropagation()
        setMobileNavOpen(false)
        browseButtonRef.current?.focus()
      }
    }
    document.addEventListener('keydown', handleKeyDown)
    return () => document.removeEventListener('keydown', handleKeyDown)
  }, [mobileNavOpen])

  useEffect(() => {
    if (previousSectionKeyRef.current === activeSectionKey) return
    const wasOpen = mobileNavOpen
    const focusInsideNav = Boolean(
      navElementRef.current
      && document.activeElement instanceof Node
      && navElementRef.current.contains(document.activeElement),
    )
    previousSectionKeyRef.current = activeSectionKey
    setMobileNavOpen(false)
    if (wasOpen && focusInsideNav) {
      focusSectionHeadingOrToggle()
    }
  }, [activeSectionKey, focusSectionHeadingOrToggle, mobileNavOpen])

  const currentPeople = currentSetting === 'audit' && canViewPeople && canViewUserActivity
    ? 'activity'
    : currentSetting
      ? undefined
      : peopleItemFor(currentView)
  const peopleItems = canViewPeople
    ? PEOPLE_ITEMS.filter(item => (
      item.id === 'users' ? canUseUsers
        : item.id === 'accounts' ? canManageServiceAccounts
          : item.id === 'directory-mappings' ? canManageDirectory : canViewUserActivity
    ))
    : []
  const hasActivityPeopleItem = peopleItems.some(item => item.id === 'activity')
  const countFor = (id: (typeof PEOPLE_ITEMS)[number]['id']) => id === 'users' ? counts.users : id === 'accounts' ? counts.accounts : undefined
  const policyItems = POLICY_ITEMS.filter(([id]) => (
    (canAccessSecurityPolicies || id === currentSetting || (id === 'audit' && canViewAudit) || settingsOwner(id) !== 'access')
    && (id !== 'features' || canManageDomainFeatures || currentSetting === 'features')
    && (id !== 'audit' || (!hasActivityPeopleItem && (canViewAudit || currentSetting === 'audit')))
  ))
  const currentTitle = PEOPLE_ITEMS.find(item => item.id === currentPeople)?.label
    ?? POLICY_ITEMS.find(([id]) => id === currentSetting)?.[1]
    ?? (currentSetting ? destinationTitle(currentSetting) : 'Access sections')

  return (
    <>
      <button
        ref={browseButtonRef}
        type="button"
        className="btn btn-secondary access-browse-button"
        aria-expanded={mobileNavOpen}
        aria-controls="access-task-navigation"
        aria-label={mobileNavOpen ? 'Collapse Access navigation' : 'Expand Access navigation'}
        onClick={() => setMobileNavOpen(open => !open)}
      >
        <span>{currentTitle}</span>
        <span aria-hidden="true">{mobileNavOpen ? 'Hide sections' : 'All sections'}</span>
      </button>
      <nav
        ref={setNavRef}
        id="access-task-navigation"
        className={`section-nav access-navigation${mobileNavOpen ? ' is-open' : ''}`}
        aria-label="Access administration"
      >
        {peopleItems.length > 0 && (
          <div>
            <h3>People</h3>
            {peopleItems.map(item => {
              const count = countFor(item.id)
              const content = (
                <>
                  <span>{item.label}</span>
                  {count !== undefined && <strong>{count}</strong>}
                  {item.id === 'activity' && Boolean(counts.reviewAttention) && (
                    <span className="access-attention-badge" title={`${counts.reviewAttention} access review item${counts.reviewAttention === 1 ? '' : 's'} need attention (Audit & review › Access review)`}>
                      <span aria-hidden="true">{counts.reviewAttention}</span>
                      <span className="sr-only">{counts.reviewAttention} access review item{counts.reviewAttention === 1 ? '' : 's'} need attention</span>
                    </span>
                  )}
                </>
              )
              const current = currentPeople === item.id ? 'page' : undefined
              const isExactCurrentView = current === 'page' && (!currentView || currentView === item.view)
              return onSelectView
                ? (
                  <button
                    key={item.id}
                    type="button"
                    aria-current={current}
                    onClick={() => {
                      const focusInside = Boolean(
                        navElementRef.current
                        && document.activeElement instanceof Node
                        && navElementRef.current.contains(document.activeElement),
                      )
                      if (isExactCurrentView && mobileNavOpen && !hasDirtyGuard()) {
                        setMobileNavOpen(false)
                        if (focusInside) focusSectionHeadingOrToggle()
                      }
                      onSelectView(item.view)
                    }}
                  >
                    {content}
                  </button>
                  )
                : (
                  <a
                    key={item.id}
                    href={accessHref(item.view, currentHash)}
                    aria-current={current}
                    onClick={event => {
                      if (!isExactCurrentView || !mobileNavOpen || hasDirtyGuard()) return
                      event.preventDefault()
                      const focusInside = Boolean(
                        navElementRef.current
                        && document.activeElement instanceof Node
                        && navElementRef.current.contains(document.activeElement),
                      )
                      setMobileNavOpen(false)
                      if (focusInside) focusSectionHeadingOrToggle()
                    }}
                  >
                    {content}
                  </a>
                  )
            })}
          </div>
        )}
        {policyItems.length > 0 && (
          <div>
            <h3>Security policy</h3>
            {policyItems.map(([id, label, scope]) => {
              const isSharedAssets = settingsOwner(id) === 'shared-assets'
              const href = isSharedAssets ? sharedAssetsHrefWithReturn('secrets', currentHash) : settingsHref(id, currentHash)
              const labelId = `${idBase}-policy-${id}-label`
              const metaId = `${idBase}-policy-${id}-meta`
              return (
                <a
                  key={id}
                  href={href}
                  aria-current={currentSetting === id ? 'page' : undefined}
                  aria-labelledby={labelId}
                  aria-describedby={metaId}
                  onClick={event => {
                    if (currentSetting !== id || !mobileNavOpen || hasDirtyGuard()) return
                    event.preventDefault()
                    const focusInside = Boolean(
                      navElementRef.current
                      && document.activeElement instanceof Node
                      && navElementRef.current.contains(document.activeElement),
                    )
                    setMobileNavOpen(false)
                    if (focusInside) focusSectionHeadingOrToggle()
                  }}
                >
                  <span id={labelId} className="access-nav-label">{label}</span>
                  <span id={metaId} className="access-nav-meta">
                    <span className="access-nav-scope">{SCOPE_BADGE_LABELS[scope]}</span>
                    {isSharedAssets && <span className="settings-nav-elsewhere">Opens Shared assets</span>}
                  </span>
                </a>
              )
            })}
          </div>
        )}
      </nav>
    </>
  )
}
