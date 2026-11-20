import './Access.css'
import { useSectionListKeys } from './ux/useSectionListKeys'
import { SETTINGS_DESTINATIONS, settingsHref, settingsOwner } from './settingsNavigation'
import { sharedAssetsHrefWithReturn } from './sharedAssetsNavigation'
import { accessHref, type AccessView } from './accessDestinations'

export interface AccessNavigationCounts {
  /** Totals only, never filtered or loaded-page counts. */
  users?: number
  accounts?: number
  reviewAttention?: number
}

// Access review is a sub-tab of Audit & review, so it is not repeated here.
const PEOPLE_ITEMS: ReadonlyArray<{ id: 'users' | 'accounts' | 'activity'; label: string; view: AccessView }> = [
  { id: 'users', label: 'Users', view: 'users' },
  { id: 'accounts', label: 'Service accounts', view: 'accounts' },
  { id: 'activity', label: 'Audit & review', view: 'events' },
]

// The same names the Settings list and each page card use, defined once.
const POLICY_ITEMS = SETTINGS_DESTINATIONS.filter(item => item.group === 'Access & Security').map(item => [item.id, item.title] as const)

function peopleItemFor(view: AccessView | undefined): (typeof PEOPLE_ITEMS)[number]['id'] {
  if (view === 'accounts' || view === 'create-account') return 'accounts'
  if (view === 'events' || view === 'usage' || view === 'review') return 'activity'
  return 'users'
}

/**
 * Section list for the Access page, shared by its identity views and the
 * security-policy settings it owns. Entries and their order never change; the
 * current one is marked, the same way the Settings section list works.
 */
export default function AccessNavigation({ currentSetting, currentView, currentHash, counts = {}, onSelectView, canViewPeople = true, canUseUsers = canViewPeople, canManageServiceAccounts = canViewPeople, canViewUserActivity = canViewPeople, canManageDomainFeatures = true, canViewAudit = false, canAccessSecurityPolicies = true }: {
  currentSetting?: string
  currentView?: AccessView
  /** Authoritative route hash from React router state (used before async window.location.hash sync). */
  currentHash?: string
  counts?: AccessNavigationCounts
  /** On the Access page the identity views switch in place (keeping the unsaved-changes guard). */
  onSelectView?: (view: AccessView) => void
  canViewPeople?: boolean
  canUseUsers?: boolean
  canManageServiceAccounts?: boolean
  canViewUserActivity?: boolean
  /** Hides Domain feature policy when the active session cannot manage system configuration. */
  canManageDomainFeatures?: boolean
  /** Shows Governance audit fallback link when People is unavailable and the session holds view_audit. */
  canViewAudit?: boolean
  /** Hides settings-owned Security policy entries when the session cannot open SettingsPage policy views. */
  canAccessSecurityPolicies?: boolean
}) {
  const navRef = useSectionListKeys()
  const currentPeople = currentSetting === 'audit' && canViewPeople && canViewUserActivity
    ? 'activity'
    : currentSetting
      ? undefined
      : peopleItemFor(currentView)
  const peopleItems = canViewPeople
    ? PEOPLE_ITEMS.filter(item => (
      item.id === 'users'
        ? canUseUsers
        : item.id === 'accounts'
          ? canManageServiceAccounts
          : canViewUserActivity
    ))
    : []
  const hasActivityPeopleItem = peopleItems.some(item => item.id === 'activity')
  const countFor = (id: (typeof PEOPLE_ITEMS)[number]['id']) => id === 'users' ? counts.users : id === 'accounts' ? counts.accounts : undefined
  const policyItems = POLICY_ITEMS.filter(([id]) => (
    (canAccessSecurityPolicies || id === currentSetting || (id === 'audit' && canViewAudit) || settingsOwner(id) !== 'access')
    && (id !== 'features' || canManageDomainFeatures || currentSetting === 'features')
    && (id !== 'audit' || (!hasActivityPeopleItem && (canViewAudit || currentSetting === 'audit')))
  ))
  return (
    <nav ref={navRef} className="section-nav access-navigation" aria-label="Access administration">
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
            return onSelectView
              ? <button key={item.id} type="button" aria-current={current} onClick={() => onSelectView(item.view)}>{content}</button>
              : <a key={item.id} href={accessHref(item.view, currentHash)} aria-current={current}>{content}</a>
          })}
        </div>
      )}
      {policyItems.length > 0 && (
        <div>
          <h3>Security policy</h3>
          {policyItems.map(([id, label]) => {
            const isSharedAssets = settingsOwner(id) === 'shared-assets'
            const href = isSharedAssets ? sharedAssetsHrefWithReturn('secrets', currentHash) : settingsHref(id, currentHash)
            return (
              <a key={id} href={href} aria-current={currentSetting === id ? 'page' : undefined}>
                <span>{label}</span>
                {isSharedAssets && <span className="settings-nav-elsewhere">Opens Shared assets</span>}
              </a>
            )
          })}
        </div>
      )}
    </nav>
  )
}
